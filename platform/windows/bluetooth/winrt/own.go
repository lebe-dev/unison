package winrt

import "errors"

// ErrNotBorrowed reports a call that expects a reference handed to a callback.
var ErrNotBorrowed = errors.New("winrt: reference is not borrowed")

// addRef increments a borrowed interface. A test replaces it, because a fake
// pointer cannot travel through the Windows ABI.
var addRef = addRefInterface

// Own turns a reference that an event callback received into an owned
// reference. A borrowed reference lives only for the duration of the callback,
// so a sink copies it here and hands the owned reference to a queue for the
// goroutine that does the work.
//
// The call runs on the callback thread and never waits for the apartment
// thread, because a callback must not block on it.
func (r *Runtime) Own(o Object) (Interface, error) {
	return r.OwnAs(o, GUID{})
}

// OwnAs is Own with the interface identifier the caller expects. The
// identifier is informational: a caller queries another interface of the
// object with QueryInterface.
func (r *Runtime) OwnAs(o Object, iid GUID) (Interface, error) {
	if o.borrowed == 0 {
		if o.ref == nil {
			return nil, ErrReleased
		}
		return o, nil
	}
	if r == nil || r.Closed() {
		return nil, ErrClosed
	}
	addRef(o.borrowed)
	owned, ok := r.retainOpen(o.borrowed, iid)
	if !ok {
		// The runtime closed after the check, so the reference is dropped on
		// the callback thread that took it.
		releaseInterface(o.borrowed)
		return nil, ErrClosed
	}
	return owned, nil
}

// CallBorrowed invokes a method of a reference that a callback received. It
// runs on the callback thread without marshalling, which is the only way a
// sink can answer a GATT request or take a deferral: the object is valid only
// until the callback returns.
//
// A sink uses the result to take a deferral or to start an asynchronous
// operation, then hands the owned references to a queue. Calling a method that
// blocks until the apartment thread answers would deadlock, so only the
// non-blocking members of a callback argument belong here.
func (r *Runtime) CallBorrowed(o Object, slot uint16, out Out, args ...Arg) error {
	if o.borrowed == 0 {
		return ErrNotBorrowed
	}
	if r == nil || r.Closed() {
		return ErrClosed
	}
	return callInterface(r, o.borrowed, slot, out, args)
}
