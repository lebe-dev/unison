package bluetooth

import (
	"context"
	"sync"
	"time"

	"github.com/lebe-dev/unison/core/ports"
)

// callTimeout bounds one read-only probe that has no caller deadline.
const callTimeout = 5 * time.Second

// source is the platform side of the radio. The Windows implementation owns
// every WinRT handle; a fake implements it with plain values.
type source interface {
	// Read returns one plain snapshot of the adapter and the radio.
	Read(ctx context.Context) (snapshot, error)
	// Watch subscribes to radio state and adapter changes and calls notify
	// from the platform callback. notify must not block.
	Watch(ctx context.Context, notify func()) (stop func(), err error)
	// RequestAccess asks the system for radio access.
	RequestAccess(ctx context.Context) (Access, error)
	// Close releases the platform resources.
	Close() error
}

// Radio tracks the local adapter and radio state.
//
// The radio reads the platform only. Start subscribes to radio and adapter
// changes and asks for access once the user turns the path on; State and
// Capability may be called before it starts and perform a read-only probe
// instead. Close removes every subscription and releases the platform.
type Radio struct {
	source source

	lifecycle sync.Mutex
	closeOnce sync.Once

	ctx    context.Context
	cancel context.CancelFunc

	mu        sync.Mutex
	started   bool
	closed    bool
	access    Access
	state     ports.BluetoothState
	roles     Roles
	stopWatch func()
	loopDone  chan struct{}

	reload  chan struct{}
	changed chan struct{}
}

// Interfaces provided by the radio.
var (
	_ ports.BluetoothCapability    = (*Radio)(nil)
	_ ports.BluetoothStateNotifier = (*Radio)(nil)
)

// New returns a radio over the platform.
func New(cfg Config) *Radio { return newRadio(newSource(cfg)) }

// newRadio returns a radio over the given platform source.
func newRadio(src source) *Radio {
	ctx, cancel := context.WithCancel(context.Background())
	return &Radio{
		source:  src,
		ctx:     ctx,
		cancel:  cancel,
		reload:  make(chan struct{}, 1),
		changed: make(chan struct{}, 1),
	}
}

// Start subscribes to the platform and reads the initial state. Start is the
// point at which the user turned the path on, so it also requests access. A
// missing radio, an off radio or a denied permission is returned as the port
// error while the state stays readable.
func (r *Radio) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	r.lifecycle.Lock()
	defer r.lifecycle.Unlock()

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return errRadioClosed
	}
	started := r.started
	r.mu.Unlock()

	if !started {
		stop, err := r.source.Watch(ctx, r.requestRefresh)
		if err != nil {
			r.setErrorState(stateFromError(err))
			return err
		}
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			if stop != nil {
				stop()
			}
			return errRadioClosed
		}
		r.started = true
		r.stopWatch = stop
		r.loopDone = make(chan struct{})
		done := r.loopDone
		r.mu.Unlock()
		go r.loop(done)
	}

	access, err := r.source.RequestAccess(ctx)
	if err != nil {
		r.setErrorState(stateFromError(err))
		return err
	}
	r.mu.Lock()
	r.access = access
	r.mu.Unlock()

	snap, err := r.source.Read(ctx)
	if err != nil {
		r.setErrorState(stateFromError(err))
		return err
	}
	snap.access = access
	state := stateFromSnapshot(snap)
	r.setState(state, snap)
	return availability(state)
}

// State returns the radio state. A stopped radio reads the platform first, so
// a caller that polls it sees a later adapter.
func (r *Radio) State() ports.BluetoothState {
	r.mu.Lock()
	if r.closed || r.started {
		state := r.state
		r.mu.Unlock()
		return state
	}
	access := r.access
	r.mu.Unlock()

	snap, err := r.source.Read(r.ctx)
	if err != nil {
		state := stateFromError(err)
		r.setErrorState(state)
		return state
	}
	snap.access = access
	state := stateFromSnapshot(snap)
	r.setState(state, snap)
	return state
}

// Capability reports whether the platform provides a usable radio. It reads the
// adapter and the radio without subscribing and never starts a session, a scan
// or an advertisement.
func (r *Radio) Capability() ports.BluetoothState {
	r.mu.Lock()
	if r.closed {
		state := r.state
		r.mu.Unlock()
		return state
	}
	access := r.access
	r.mu.Unlock()

	ctx, cancel := context.WithTimeout(r.ctx, callTimeout)
	defer cancel()
	snap, err := r.source.Read(ctx)
	if err != nil {
		return stateFromError(err)
	}
	snap.access = access
	return stateFromSnapshot(snap)
}

// Roles returns the roles of the selected adapter from the last read.
func (r *Radio) Roles() Roles {
	r.mu.Lock()
	started, closed := r.started, r.closed
	r.mu.Unlock()
	if !started && !closed {
		_ = r.State()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.roles
}

// StateChanged returns a channel signaled when State may have changed. A
// pending notification is coalesced into one, so the channel never blocks the
// platform callback.
func (r *Radio) StateChanged() <-chan struct{} { return r.changed }

// Close stops the state loop and releases the platform.
func (r *Radio) Close() error {
	r.lifecycle.Lock()
	defer r.lifecycle.Unlock()
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		stop := r.stopWatch
		r.stopWatch = nil
		done := r.loopDone
		r.loopDone = nil
		r.mu.Unlock()

		if done != nil {
			<-done
		}
		if stop != nil {
			stop()
		}
		_ = r.source.Close()
	})
	return nil
}

// loop reloads the state after a platform change.
func (r *Radio) loop(done chan struct{}) {
	defer close(done)
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-r.reload:
			r.refresh()
		}
	}
}

// refresh reads the platform and stores the new state.
func (r *Radio) refresh() {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	access := r.access
	r.mu.Unlock()

	snap, err := r.source.Read(r.ctx)
	if err != nil {
		r.setErrorState(stateFromError(err))
		return
	}
	snap.access = access
	r.setState(stateFromSnapshot(snap), snap)
}

// setErrorState stores a failed read without discarding the roles of the last
// successful adapter read.
func (r *Radio) setErrorState(state ports.BluetoothState) {
	r.mu.Lock()
	changed := r.state != state
	r.state = state
	r.mu.Unlock()
	if changed {
		r.notify()
	}
}

// setState stores a snapshot and notifies on a change.
func (r *Radio) setState(state ports.BluetoothState, snapshot snapshot) {
	r.mu.Lock()
	changed := r.state != state || r.roles != snapshot.adapter.roles
	r.state = state
	r.roles = snapshot.adapter.roles
	r.mu.Unlock()
	if changed {
		r.notify()
	}
}

// notify coalesces a state change notification.
func (r *Radio) notify() {
	select {
	case r.changed <- struct{}{}:
	default:
	}
}

// requestRefresh asks the loop for a full read. It never blocks a platform
// callback.
func (r *Radio) requestRefresh() {
	select {
	case r.reload <- struct{}{}:
	default:
	}
}
