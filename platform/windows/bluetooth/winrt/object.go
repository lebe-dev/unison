package winrt

import (
	"sync"
)

// Object is one reference to a WinRT interface. A reference produced by the
// runtime is owned by the caller and released with Release. A reference passed
// to an event callback is borrowed: it lives for the duration of the call and
// cannot be stored or released.
type Object struct {
	ref      *objectRef
	borrowed uintptr
}

// objectRef is the shared state of one owned reference.
type objectRef struct {
	rt       *Runtime
	ptr      uintptr
	iid      GUID
	mu       sync.Mutex
	released bool
}

// IID returns the interface identifier of the reference.
func (o Object) IID() GUID {
	if o.ref == nil {
		return GUID{}
	}
	return o.ref.iid
}

// Valid reports whether the object refers to an interface.
func (o Object) Valid() bool {
	if o.borrowed != 0 {
		return true
	}
	if o.ref == nil {
		return false
	}
	o.ref.mu.Lock()
	defer o.ref.mu.Unlock()
	return !o.ref.released
}

// check reports whether the object can serve a call.
func (o Object) check() error {
	if o.borrowed != 0 {
		return ErrCallbackCall
	}
	ref := o.ref
	if ref == nil {
		return ErrReleased
	}
	ref.mu.Lock()
	released := ref.released
	ref.mu.Unlock()
	if released {
		return ErrReleased
	}
	return nil
}

// Release drops the reference. It reports ErrBorrowed for a borrowed
// reference and ErrReleased when the reference is already gone.
func (o Object) Release() error {
	if o.borrowed != 0 {
		return ErrBorrowed
	}
	ref := o.ref
	if ref == nil {
		return ErrReleased
	}
	if !ref.live() {
		return ErrReleased
	}
	// The mark and the release run on the apartment thread, so Close either
	// released the reference first or sees it as still own.
	err := ref.rt.Do(func() error {
		if ref.markReleased() != nil {
			return ErrReleased
		}
		releaseInterface(ref.ptr)
		return nil
	})
	if err != nil {
		return err
	}
	ref.rt.forget(ref)
	return nil
}

// markReleased switches the reference to released exactly once.
func (ref *objectRef) markReleased() error {
	ref.mu.Lock()
	defer ref.mu.Unlock()
	if ref.released {
		return ErrReleased
	}
	ref.released = true
	return nil
}

// live reports whether the reference still holds the interface.
func (ref *objectRef) live() bool {
	ref.mu.Lock()
	defer ref.mu.Unlock()
	return !ref.released
}

// release drops the reference on the apartment thread. A reference that is
// already gone is left alone, because Close may race with a late caller.
func (ref *objectRef) release() {
	if ref.markReleased() != nil {
		return
	}
	releaseInterface(ref.ptr)
}

// QueryInterface returns another interface of the same object.
func (o Object) QueryInterface(iid GUID) (Interface, error) {
	if err := o.check(); err != nil {
		return nil, err
	}
	ref := o.ref
	var result Object
	err := ref.rt.Do(func() error {
		if !ref.live() {
			return ErrReleased
		}
		ptr, err := queryInterface(ref.ptr, iid)
		if err != nil {
			return err
		}
		result = ref.rt.retain(ptr, iid)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// Call invokes the method at the vtable slot slot. The out parameter receives
// the trailing out-parameter of the method and may be nil for a method without
// one. The call fails with ErrCallbackCall for a borrowed interface, because a
// callback only records its delivery.
func (o Object) Call(slot uint16, out Out, args ...Arg) error {
	if err := o.check(); err != nil {
		return err
	}
	ref := o.ref
	return ref.rt.Do(func() error {
		if !ref.live() {
			return ErrReleased
		}
		return callInterface(ref.rt, ref.ptr, slot, out, args)
	})
}
