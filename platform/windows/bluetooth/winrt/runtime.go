package winrt

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
)

// generationStart is the generation of a runtime that is still open.
const generationStart = 1

// Runtime owns one WinRT apartment on a dedicated OS thread. Every COM call
// runs on that thread, so callers from other goroutines are marshalled to it
// by Do.
//
// Do must not be called from an event callback and must not be called from a
// function that Do itself runs: the apartment thread is busy in both cases.
type Runtime struct {
	requests chan *request
	quit     chan struct{}
	stopped  chan struct{}
	started  chan struct{}
	startErr error
	initCode HResult

	generation atomic.Uint64
	closed     atomic.Bool
	closeOnce  sync.Once

	mu      sync.Mutex
	objects map[*objectRef]struct{}
	subs    map[*eventSubscription]struct{}
	ops     map[*AsyncOperation]struct{}

	callbacks callbackRegistry

	trace atomic.Pointer[func(string)]

	dropped    atomic.Int64
	dropReason atomic.Pointer[string]

	queryMu sync.Mutex
	queries []QueryAnswer
}

// request is one function that runs on the apartment thread.
type request struct {
	fn   func() error
	done chan error
}

// New starts the apartment on a new OS thread. The caller closes the runtime
// before the process exits.
func New() (*Runtime, error) {
	instance := &Runtime{
		requests: make(chan *request),
		quit:     make(chan struct{}),
		stopped:  make(chan struct{}),
		started:  make(chan struct{}),
		objects:  make(map[*objectRef]struct{}),
		subs:     make(map[*eventSubscription]struct{}),
		ops:      make(map[*AsyncOperation]struct{}),
	}
	instance.generation.Store(generationStart)
	go instance.loop()

	<-instance.started
	if instance.startErr != nil {
		return nil, instance.startErr
	}
	return instance, nil
}

// loop runs on the apartment thread for the whole life of the runtime.
func (r *Runtime) loop() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	r.initCode = apartmentInitCode()
	if err := errorFor(r.initCode); err != nil {
		r.startErr = err
		close(r.started)
		close(r.stopped)
		return
	}
	close(r.started)
	defer func() {
		apartmentUninit()
		close(r.stopped)
	}()

	for {
		select {
		case req := <-r.requests:
			req.done <- r.invoke(req.fn)
		case <-r.quit:
			return
		}
	}
}

// invoke runs one function of the apartment thread and turns a panic into an
// error, because an unrecovered panic would end the daemon.
func (r *Runtime) invoke(fn func() error) (err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			err = fmt.Errorf("winrt: runtime call panicked: %v", recovered)
		}
	}()
	return fn()
}

// Do runs fn on the apartment thread and waits for it. The call fails with
// ErrClosed once the runtime is closed, even if the function never ran.
func (r *Runtime) Do(fn func() error) error {
	if fn == nil {
		return ErrNilCall
	}
	if r.closed.Load() {
		return ErrClosed
	}
	return r.run(func() error {
		// Close may have run while the request was queued.
		if r.closed.Load() {
			return ErrClosed
		}
		return fn()
	})
}

// run submits fn without the closed check, so Close can still release the
// resources of a runtime that it has just marked closed.
func (r *Runtime) run(fn func() error) error {
	req := &request{fn: fn, done: make(chan error, 1)}
	select {
	case r.requests <- req:
	case <-r.stopped:
		return ErrClosed
	}
	select {
	case err := <-req.done:
		return err
	case <-r.stopped:
		select {
		case err := <-req.done:
			return err
		default:
			return ErrClosed
		}
	}
}

// SetTrace installs a receiver for one line per asynchronous ABI step. A nil
// receiver stops the trace. The trace is for diagnostics: it never changes a
// return value and it never waits for another thread.
func (r *Runtime) SetTrace(trace func(line string)) {
	if trace == nil {
		r.trace.Store(nil)
		return
	}
	r.trace.Store(&trace)
}

// tracef passes one line to the installed receiver.
func (r *Runtime) tracef(format string, args ...any) {
	receiver := r.trace.Load()
	if receiver == nil {
		return
	}
	(*receiver)(fmt.Sprintf(format, args...))
}

// noteDrop records one delivery that the runtime did not hand to anyone. It
// runs on the COM thread that delivered the event, so it only bumps a counter
// and stores a reason.
func (r *Runtime) noteDrop(reason string) {
	r.dropped.Add(1)
	r.dropReason.Store(&reason)
}

// QueryAnswer is one interface identifier that a COM caller asked a callback
// object for, and whether the object answered it.
type QueryAnswer struct {
	// IID is the requested identifier.
	IID GUID
	// OK reports that the object answered the request.
	OK bool
}

// queryLogLimit bounds the recorded requests, so a chatty caller cannot grow
// the log without a bound.
const queryLogLimit = 32

// logQuery records one QueryInterface answer of a callback object. It runs on
// the COM thread that asked, so it only appends to a bounded slice.
func (r *Runtime) logQuery(iid GUID, ok bool) {
	r.queryMu.Lock()
	defer r.queryMu.Unlock()
	if len(r.queries) >= queryLogLimit {
		r.queries = r.queries[len(r.queries)-queryLogLimit+1:]
	}
	r.queries = append(r.queries, QueryAnswer{IID: iid, OK: ok})
}

// CallbackQueries returns the recorded QueryInterface answers.
func (r *Runtime) CallbackQueries() []QueryAnswer {
	r.queryMu.Lock()
	defer r.queryMu.Unlock()
	return append([]QueryAnswer(nil), r.queries...)
}

// ResetCallbackQueries drops the recorded QueryInterface answers.
func (r *Runtime) ResetCallbackQueries() {
	r.queryMu.Lock()
	r.queries = nil
	r.queryMu.Unlock()
}

// CallbackStats returns the number of deliveries the runtime dropped and the
// reason of the last one. A dropped delivery never blocks a callback.
func (r *Runtime) CallbackStats() (int64, string) {
	reason := r.dropReason.Load()
	if reason == nil {
		return r.dropped.Load(), ""
	}
	return r.dropped.Load(), *reason
}

// Closed reports whether Close has been called.
func (r *Runtime) Closed() bool { return r.closed.Load() }

// Generation identifies the current life of the runtime. A callback compares
// the generation it was registered with against this value and drops its
// delivery when they differ, which is how a late callback after Close is
// ignored.
func (r *Runtime) Generation() uint64 { return r.generation.Load() }

// Close drops every interface, callback and event registration of the
// runtime, leaves the apartment and ends the OS thread. It is idempotent.
func (r *Runtime) Close() error {
	var err error
	r.closeOnce.Do(func() {
		r.generation.Add(1)
		r.closed.Store(true)
		if r.startErr == nil {
			err = r.run(r.releaseAll)
		}
		close(r.quit)
		<-r.stopped
	})
	return err
}

// releaseAll drops the resources of the runtime on the apartment thread.
func (r *Runtime) releaseAll() error {
	r.mu.Lock()
	ops := make([]*AsyncOperation, 0, len(r.ops))
	for op := range r.ops {
		ops = append(ops, op)
	}
	subs := make([]*eventSubscription, 0, len(r.subs))
	for sub := range r.subs {
		subs = append(subs, sub)
	}
	objects := make([]*objectRef, 0, len(r.objects))
	for ref := range r.objects {
		objects = append(objects, ref)
	}
	r.ops = make(map[*AsyncOperation]struct{})
	r.subs = make(map[*eventSubscription]struct{})
	r.objects = make(map[*objectRef]struct{})
	r.mu.Unlock()

	var first error
	for _, op := range ops {
		if err := op.detach(); err != nil && first == nil {
			first = err
		}
	}
	for _, sub := range subs {
		sub.markReleased()
		if err := sub.removeTracked(); err != nil && first == nil {
			first = err
		}
	}
	for _, ref := range objects {
		ref.release()
	}
	if err := r.callbacks.closeAll(); err != nil && first == nil {
		first = err
	}
	return first
}

// retain records a new reference of the runtime.
func (r *Runtime) retain(ptr uintptr, iid GUID) Object {
	ref := &objectRef{rt: r, ptr: ptr, iid: iid}
	r.mu.Lock()
	r.objects[ref] = struct{}{}
	r.mu.Unlock()
	return Object{ref: ref}
}

// forget drops the record of a released reference.
func (r *Runtime) forget(ref *objectRef) {
	r.mu.Lock()
	delete(r.objects, ref)
	r.mu.Unlock()
}

// trackSub records an event registration.
func (r *Runtime) trackSub(sub *eventSubscription) {
	r.mu.Lock()
	r.subs[sub] = struct{}{}
	r.mu.Unlock()
}

// forgetSub drops the record of a released event registration.
func (r *Runtime) forgetSub(sub *eventSubscription) {
	r.mu.Lock()
	delete(r.subs, sub)
	r.mu.Unlock()
}

// trackOperation records an asynchronous operation.
func (r *Runtime) trackOperation(op *AsyncOperation) {
	r.mu.Lock()
	r.ops[op] = struct{}{}
	r.mu.Unlock()
}

// forgetOperation drops the record of a released operation.
func (r *Runtime) forgetOperation(op *AsyncOperation) {
	r.mu.Lock()
	delete(r.ops, op)
	r.mu.Unlock()
}
