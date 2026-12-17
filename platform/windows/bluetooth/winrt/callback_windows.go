//go:build windows

//nolint:gosec // The COM objects of the package are Go structures that Windows addresses through function pointers.
package winrt

import (
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"
)

// Interface identifiers of a callback object.
// System interfaces that a delegate object must not answer.
var (
	iidIMarshal          = GUID{0x00000003, 0x0000, 0x0000, [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	iidINoMarshal        = GUID{0xECC8691B, 0xC1DB, 0x4DC0, [8]byte{0x85, 0x5E, 0x65, 0xF6, 0xC5, 0x51, 0xAF, 0x49}}
	iidIAgileReference   = GUID{0xC03F6A43, 0x65A4, 0x9818, [8]byte{0x98, 0x7E, 0xE0, 0xB8, 0x10, 0xD2, 0xA6, 0xF2}}
	iidICallFactory      = GUID{0x1C733A30, 0x2A1C, 0x11CE, [8]byte{0xAD, 0xE5, 0x00, 0xAA, 0x00, 0x44, 0x77, 0x3D}}
	iidISupportErrorInfo = GUID{0xDF0B3D60, 0x548F, 0x101B, [8]byte{0x8E, 0x65, 0x08, 0x00, 0x2B, 0x2B, 0xD1, 0x19}}
	iidIProvideClassInfo = GUID{0xB196B283, 0xBAB4, 0x101A, [8]byte{0xB6, 0x9C, 0x00, 0xAA, 0x00, 0x34, 0x1D, 0x07}}
	iidIContextCallback  = GUID{0x000001DA, 0x0000, 0x0000, [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
)

// Interface identifiers of a callback object.
var (
	// iidIUnknown is IUnknown.
	iidIUnknown = GUID{0x00000000, 0x0000, 0x0000, [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	// iidIAgileObject is IAgileObject. A callback object answers it to declare
	// that it is free threaded.
	iidIAgileObject = GUID{0x94EA2B94, 0xE9CC, 0x49E0, [8]byte{0xC0, 0xFF, 0xEE, 0x64, 0xCA, 0x8F, 0x5B, 0x90}}
)

// callbackKind selects what a Go-owned COM object forwards a delivery to.
type callbackKind uint8

// Receivers of a callback object.
const (
	kindEvent callbackKind = iota + 1
	kindCompleted
)

// callbackHandle is the reference that Go keeps to one callback object.
type callbackHandle struct {
	ptr uintptr
}

// callbackObject is a Go-owned COM object. Windows reads the vtable from the
// first word, so the vtable has to stay first.
type callbackObject struct {
	vtbl    unsafe.Pointer
	kind    callbackKind
	iid     GUID
	gen     uint64
	rt      *Runtime
	state   *asyncState
	sub     *eventSubscription
	sink    Sink
	refs    atomic.Int32
	live    atomic.Bool
	goOwned atomic.Bool
	// learn reports that the object answers the delegate identifier that the
	// first QueryInterface asks for. A parameterized delegate identifier
	// cannot be derived from an erased type, so the request is authoritative.
	learn bool
	// learned holds the identifier that the object answered that way.
	learned atomic.Pointer[GUID]
}

// callbackVtable is the vtable of every callback object of the package. A
// WinRT delegate derives from IUnknown, not from IInspectable, so the delegate
// method is the fourth slot:
//
//	0 QueryInterface, 1 AddRef, 2 Release, 3 Invoke
var callbackVtable = [4]uintptr{
	syscall.NewCallback(callbackQueryInterface),
	syscall.NewCallback(callbackAddRef),
	syscall.NewCallback(callbackRelease),
	syscall.NewCallback(callbackInvoke),
}

// callbackRegistry owns the callback objects of one runtime. The memory of an
// object stays allocated after it is released, because a COM caller may still
// hold a late reference to it; a delivery that arrives then is dropped.
type callbackRegistry struct {
	mu   sync.Mutex
	live map[uintptr]*callbackObject
}

// add exposes one callback object to COM.
func (c *callbackRegistry) add(object *callbackObject) callbackHandle {
	object.vtbl = unsafe.Pointer(&callbackVtable[0])
	object.refs.Store(1)
	object.live.Store(true)
	object.goOwned.Store(true)
	handle := callbackHandle{ptr: uintptr(unsafe.Pointer(object))}

	c.mu.Lock()
	if c.live == nil {
		c.live = make(map[uintptr]*callbackObject)
	}
	c.live[handle.ptr] = object
	c.mu.Unlock()
	return handle
}

// get returns the tracked object of a handle, or nil when it is gone.
func (c *callbackRegistry) get(ptr uintptr) *callbackObject {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.live[ptr]
}

// forget drops the record of an object without references left. No COM caller
// can reach it after its last reference is gone.
func (c *callbackRegistry) forget(ptr uintptr) {
	c.mu.Lock()
	delete(c.live, ptr)
	c.mu.Unlock()
}

// newEvent returns a callback object that forwards to sub.
func (c *callbackRegistry) newEvent(rt *Runtime, iid GUID, sub *eventSubscription, sink Sink, generation uint64) callbackHandle {
	return c.add(&callbackObject{
		kind:  kindEvent,
		iid:   iid,
		gen:   generation,
		rt:    rt,
		sub:   sub,
		sink:  sink,
		learn: iid.IsZero(),
	})
}

// newCompleted returns a callback object that records the completion of an
// operation.
func (c *callbackRegistry) newCompleted(rt *Runtime, state *asyncState, generation uint64) callbackHandle {
	return c.add(&callbackObject{
		kind:  kindCompleted,
		gen:   generation,
		rt:    rt,
		state: state,
		learn: true,
	})
}

// drop releases the reference that Go holds to a callback object.
func (c *callbackRegistry) drop(handle callbackHandle) {
	if handle.ptr == 0 {
		return
	}
	object := c.get(handle.ptr)
	if object == nil {
		return
	}
	// Only the reference that the registry took is dropped here. A reference
	// that a COM caller still holds stays counted.
	if object.goOwned.CompareAndSwap(true, false) {
		_ = interfaceCall(handle.ptr, slotRelease, nil)
	}
}

// closeAll drops every callback object of the runtime on the apartment
// thread. Objects whose Go reference was already dropped keep their COM
// references untouched.
func (c *callbackRegistry) closeAll() error {
	c.mu.Lock()
	objects := make([]*callbackObject, 0, len(c.live))
	for _, object := range c.live {
		objects = append(objects, object)
	}
	c.mu.Unlock()

	for _, object := range objects {
		object.live.Store(false)
		if object.goOwned.CompareAndSwap(true, false) {
			_ = interfaceCall(uintptr(unsafe.Pointer(object)), slotRelease, nil)
		}
	}
	return nil
}

// callbackQueryInterface answers the interfaces of a callback object.
func callbackQueryInterface(this, riid, out uintptr) uintptr {
	if this == 0 || riid == 0 || out == 0 {
		return uintptr(HResultInvalidArg)
	}
	object := (*callbackObject)(pointerOf(this))
	iid := *(*GUID)(pointerOf(riid))
	answer := object.answers(iid)
	if object.rt != nil {
		object.rt.logQuery(iid, answer)
	}
	if !answer {
		return uintptr(HResultNoInterface)
	}
	callbackAddRef(this)
	*(*uintptr)(pointerOf(out)) = this
	return uintptr(HResultOK)
}

// answers reports whether the object implements one interface. A delegate
// identifier is a parameterized identifier that the caller cannot name ahead of
// time, so the first request for an unknown non-system interface is taken as the
// delegate. Every later unknown interface is refused, because answering an
// interface that the vtable does not implement makes the caller invoke a method
// through the wrong slot.
func (o *callbackObject) answers(iid GUID) bool {
	if reservedInterface(iid) {
		return false
	}
	switch iid {
	case iidIUnknown, iidIAgileObject, o.iid:
		return true
	}
	if learned := o.learned.Load(); learned != nil {
		return *learned == iid
	}
	if !o.learn || isSystemIID(iid) {
		return false
	}
	if o.learned.CompareAndSwap(nil, &iid) {
		return true
	}
	learned := o.learned.Load()
	return learned != nil && *learned == iid
}

// isSystemIID reports a COM infrastructure identifier in the standard
// 0000xxxx-0000-0000-C000-000000000046 form. A parameterized delegate has a
// random identifier, so a system identifier is never the delegate.
func isSystemIID(iid GUID) bool {
	return iid.Data1 < 0x10000 && iid.Data2 == 0 && iid.Data3 == 0 &&
		iid.Data4 == [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}
}

// reservedInterface reports an interface that a callback object must never
// answer without implementing it, because Windows would call its methods
// through the delegate vtable.
func reservedInterface(iid GUID) bool {
	switch iid {
	case iidIMarshal, iidINoMarshal, iidIAgileReference, iidICallFactory,
		iidISupportErrorInfo, iidIProvideClassInfo, iidIContextCallback, iidIInspectable:
		return true
	}
	return false
}

// callbackAddRef adds one reference to a callback object.
func callbackAddRef(this uintptr) uintptr {
	if this == 0 {
		return 0
	}
	object := (*callbackObject)(pointerOf(this))
	return uintptr(uint32(object.refs.Add(1)))
}

// callbackRelease drops one reference of a callback object.
func callbackRelease(this uintptr) uintptr {
	if this == 0 {
		return 0
	}
	object := (*callbackObject)(pointerOf(this))
	left := object.refs.Add(-1)
	if left <= 0 {
		object.live.Store(false)
	}
	if left < 0 {
		object.refs.Store(0)
		return 0
	}
	if left == 0 && object.rt != nil {
		object.rt.callbacks.forget(this)
	}
	return uintptr(uint32(left))
}

// callbackInvoke forwards one delivery. It runs on a COM thread, so it only
// records the delivery: a late delivery of a closed runtime is dropped.
func callbackInvoke(this, first, second uintptr) (code uintptr) {
	defer func() {
		if recover() != nil {
			code = uintptr(HResultFail)
		}
	}()
	if this == 0 {
		return uintptr(HResultInvalidArg)
	}
	object := (*callbackObject)(pointerOf(this))
	if !object.live.Load() || object.rt == nil || object.rt.Generation() != object.gen {
		if object.rt != nil {
			object.rt.noteDrop("delivery after close")
		}
		return uintptr(HResultOK)
	}
	switch object.kind {
	case kindCompleted:
		if object.state != nil {
			object.state.complete(AsyncStatus(uint32(second)))
		}
	case kindEvent:
		if object.sub == nil || !object.sub.matches(object.gen) || object.sink == nil {
			object.rt.noteDrop("delivery of a removed registration")
			return uintptr(HResultOK)
		}
		// The sink runs on the COM thread and copies what it needs into its
		// own bounded queue with a non-blocking send. It must not call the
		// runtime, because the apartment thread may be waiting for this
		// delivery to return.
		object.sink(Object{borrowed: first}, Object{borrowed: second})
	}
	return uintptr(HResultOK)
}
