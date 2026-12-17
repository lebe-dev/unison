//go:build windows

//nolint:gosec // The WinRT ABI passes interface pointers to syscall.SyscallN.
package winrt

import (
	"runtime"
	"syscall"
	"unsafe"
)

// Vtable slots that every WinRT interface starts with.
const (
	slotQueryInterface = 0
	slotAddRef         = 1
	slotRelease        = 2
)

// ptr returns the interface pointer for the ABI. A released reference keeps its
// pointer so that a queued call reports ErrReleased instead of calling a
// dropped object.
func (o Object) ptr() uintptr {
	if o.borrowed != 0 {
		return o.borrowed
	}
	if o.ref == nil {
		return 0
	}
	return o.ref.ptr
}

// ReleaseCallback drops an owned reference from a COM callback thread without
// marshalling to the apartment thread, which a callback must not wait on.
func (o Object) ReleaseCallback() error {
	if o.borrowed != 0 {
		return ErrBorrowed
	}
	ref := o.ref
	if ref == nil {
		return ErrReleased
	}
	if ref.markReleased() != nil {
		return ErrReleased
	}
	releaseInterface(ref.ptr)
	ref.rt.forget(ref)
	return nil
}

// livePtr returns the interface pointer only while the reference holds it.
func (o Object) livePtr() uintptr {
	if o.borrowed != 0 {
		return o.borrowed
	}
	ref := o.ref
	if ref == nil {
		return 0
	}
	ref.mu.Lock()
	defer ref.mu.Unlock()
	if ref.released {
		return 0
	}
	return ref.ptr
}

// interfaceCall invokes one vtable method of an interface pointer. The
// arguments exclude the interface itself.
func interfaceCall(ptr uintptr, slot uint16, args []uintptr) HResult {
	vtable := *(*uintptr)(pointerOf(ptr))
	method := *(*uintptr)(pointerOf(vtable + uintptr(slot)*unsafe.Sizeof(uintptr(0))))

	all := make([]uintptr, 0, len(args)+1)
	all = append(all, ptr)
	all = append(all, args...)

	result, _, _ := syscall.SyscallN(method, all...)
	return HResult(uint32(result))
}

// queryInterface returns another interface of the same object.
func queryInterface(ptr uintptr, iid GUID) (uintptr, error) {
	if ptr == 0 {
		return 0, ErrReleased
	}
	var result uintptr
	code := interfaceCall(ptr, slotQueryInterface, []uintptr{
		uintptr(unsafe.Pointer(&iid)),
		uintptr(unsafe.Pointer(&result)),
	})
	runtime.KeepAlive(&iid)
	if err := errorFor(code); err != nil {
		return 0, err
	}
	return result, nil
}

// addRefInterface adds one reference to the interface.
func addRefInterface(ptr uintptr) {
	if ptr == 0 {
		return
	}
	_ = interfaceCall(ptr, slotAddRef, nil)
}

// releaseInterface drops one reference to the interface.
func releaseInterface(ptr uintptr) {
	if ptr == 0 {
		return
	}
	_ = interfaceCall(ptr, slotRelease, nil)
}

// activationFactory returns the activation factory of a runtime class, which
// serves the static methods of the class.
func activationFactory(class string, iid GUID) (uintptr, error) {
	name, err := newHString(class)
	if err != nil {
		return 0, err
	}
	defer name.Close()

	result, code := activationFactoryHandle(name, iid)
	if err := errorFor(code); err != nil {
		return 0, err
	}
	return result, nil
}

// activationFactoryHandle returns the activation factory of an existing class
// string and the raw result code of RoGetActivationFactory.
func activationFactoryHandle(name HString, iid GUID) (uintptr, HResult) {
	var result uintptr
	code, _, _ := procRoGetActivationFactory.Call(
		name.handle,
		uintptr(unsafe.Pointer(&iid)),
		uintptr(unsafe.Pointer(&result)),
	)
	runtime.KeepAlive(&iid)
	return result, HResult(uint32(code))
}

// activateInstance creates an instance of a runtime class through its default
// constructor.
func activateInstance(class string) (uintptr, error) {
	name, err := newHString(class)
	if err != nil {
		return 0, err
	}
	defer name.Close()

	var result uintptr
	code, _, _ := procRoActivateInstance.Call(
		name.handle,
		uintptr(unsafe.Pointer(&result)),
	)
	if err := errorFor(HResult(uint32(code))); err != nil {
		return 0, err
	}
	return result, nil
}

// callInterface invokes a method and stores its out-parameter.
func callInterface(rt *Runtime, ptr uintptr, slot uint16, out Out, args []Arg) error {
	if ptr == 0 {
		return ErrReleased
	}
	raw := make([]uintptr, 0, len(args)+1)
	strings := make([]HString, 0, len(args))
	guidRefs := make([]*GUID, 0, len(args))
	objects := make([]uintptr, 0, len(args))

	cleanup := func() {
		for _, held := range strings {
			held.Close()
		}
		for _, held := range objects {
			releaseInterface(held)
		}
	}

	for _, arg := range args {
		switch arg.kind {
		case argString:
			held, err := newHString(arg.text)
			if err != nil {
				cleanup()
				return err
			}
			strings = append(strings, held)
			raw = append(raw, held.handle)
		case argBool, argUint32, argUint16, argInt32, argUint64:
			raw = append(raw, uintptr(arg.num))
		case argGUID:
			value := arg.guid
			guidRefs = append(guidRefs, &value)
			raw = append(raw, uintptr(unsafe.Pointer(&value)))
		case argObject:
			objectPtr := arg.obj.livePtr()
			if objectPtr == 0 {
				cleanup()
				return ErrReleased
			}
			// Keep an owned argument alive for the duration of the call.
			if arg.obj.borrowed == 0 {
				addRefInterface(objectPtr)
				objects = append(objects, objectPtr)
			}
			raw = append(raw, objectPtr)
		}
	}
	if out != nil {
		raw = append(raw, uintptr(out.slot()))
	}

	code := interfaceCall(ptr, slot, raw)
	cleanup()
	runtime.KeepAlive(args)
	runtime.KeepAlive(guidRefs)

	if err := errorFor(code); err != nil {
		if out != nil {
			out.discard()
		}
		return err
	}
	if out == nil {
		return nil
	}
	out.store(rt)
	return nil
}
