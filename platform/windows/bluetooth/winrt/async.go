package winrt

import (
	"context"
	"sync"
	"sync/atomic"
)

// AsyncStatus is the state that IAsyncInfo reports for one operation.
type AsyncStatus uint32

// The states of an asynchronous operation.
const (
	AsyncStarted   AsyncStatus = 0
	AsyncCompleted AsyncStatus = 1
	AsyncCanceled  AsyncStatus = 2
	AsyncError     AsyncStatus = 3
)

// String returns the name of the state.
func (s AsyncStatus) String() string {
	switch s {
	case AsyncStarted:
		return "started"
	case AsyncCompleted:
		return "completed"
	case AsyncCanceled:
		return "canceled"
	case AsyncError:
		return "error"
	}
	return "unknown"
}

// Operation is one asynchronous WinRT operation. The binding layer waits for
// it, and the tests can complete a fake without Windows.
type Operation interface {
	// Await waits for the completion under the deadline of ctx and stores the
	// result in out when the operation has one. It removes the completion
	// handler and releases the operation before it returns.
	Await(ctx context.Context, out Out) error
	// Release drops the operation and its completion handler.
	Release() error
}

// asyncState is the completion state of one operation. A completion handler
// runs on a COM thread, on the stack of the caller that registered it, so
// complete stores one value and closes one channel: it takes no lock that a
// waiter holds and it never marshals a call onto the apartment thread.
type asyncState struct {
	status atomic.Int32
	done   chan struct{}
	once   sync.Once
	closed atomic.Bool
}

// newAsyncState returns the state of a started operation.
func newAsyncState() *asyncState {
	return &asyncState{done: make(chan struct{})}
}

// complete records the state of the first completion. A later completion and
// a completion after close are ignored, which is how a late callback after
// Close is dropped.
func (s *asyncState) complete(status AsyncStatus) bool {
	if s.closed.Load() {
		return false
	}
	delivered := false
	s.once.Do(func() {
		s.status.Store(int32(status))
		close(s.done)
		delivered = true
	})
	return delivered
}

// close drops later completions and ends a pending wait.
func (s *asyncState) close() {
	s.closed.Store(true)
	s.once.Do(func() { close(s.done) })
}

// current returns the recorded state.
func (s *asyncState) current() AsyncStatus {
	return AsyncStatus(uint32(s.status.Load()))
}

// wait blocks until the operation completes, the deadline of ctx expires or
// the runtime closes.
func (s *asyncState) wait(ctx context.Context, closed <-chan struct{}) (AsyncStatus, error) {
	select {
	case <-s.done:
		return s.current(), nil
	case <-ctx.Done():
		return s.current(), ctx.Err()
	case <-closed:
		return s.current(), ErrClosed
	}
}

// Operation wraps the interface as an asynchronous operation.
func (o Object) Operation() (Operation, error) {
	if err := o.check(); err != nil {
		return nil, err
	}
	op := newOperation(o)
	op.rt.trackOperation(op)
	return op, nil
}
