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
	vtbl  unsafe.Pointer
	kind  callbackKind
	iid   GUID
	gen   uint64
	rt    *Runtime
	state *asyncState
	sub   *eventSubscription
	sink  Sink
	refs  atomic.Int32
	live  atomic.Bool
	// learn reports that the object answers the delegate identifier that the
	// first QueryInterface asks for. A parameterized delegate identifier
	// cannot be derived from an erased type, so the request is authoritative.
	learn bool
	// learned holds the identifier that the object answered that way.
	learned atomic.Pointer[GUID]
}

// callbackVtable is the vtable of every callback object of the package. A
// WinRT delegate is a WinRT object, so the three methods of IInspectable follow
// IUnknown and the delegate method is slot 6:
//
//	0 QueryInterface, 1 AddRef, 2 Release,
//	3 GetIids, 4 GetRuntimeClassName, 5 GetTrustLevel,
//	6 Invoke
//
// The object answers IInspectable in QueryInterface, so those slots must exist.
// While the entry was missing, a GetIids call landed in Invoke and an Invoke
// call ran past the table, which is a stack fault rather than an error.
var callbackVtable = [7]uintptr{
	syscall.NewCallback(callbackQueryInterface),
	syscall.NewCallback(callbackAddRef),
	syscall.NewCallback(callbackRelease),
	syscall.NewCallback(callbackGetIids),
	syscall.NewCallback(callbackGetRuntimeClassName),
	syscall.NewCallback(callbackGetTrustLevel),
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
	handle := callbackHandle{ptr: uintptr(unsafe.Pointer(object))}

	c.mu.Lock()
	if c.live == nil {
		c.live = make(map[uintptr]*callbackObject)
	}
	c.live[handle.ptr] = object
	c.mu.Unlock()
	return handle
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
	_ = interfaceCall(handle.ptr, slotRelease, nil)
}

// closeAll drops every callback object of the runtime on the apartment
// thread. The memory stays allocated, so a late delivery reads a valid object
// that reports nothing.
func (c *callbackRegistry) closeAll() error {
	c.mu.Lock()
	objects := make([]*callbackObject, 0, len(c.live))
	for _, object := range c.live {
		objects = append(objects, object)
	}
	c.mu.Unlock()

	for _, object := range objects {
		object.live.Store(false)
		if object.refs.Load() > 0 {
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
// time, so the first request for an unknown interface is taken as the delegate,
// unless it names a system interface that must never be faked.
func (o *callbackObject) answers(iid GUID) bool {
	switch iid {
	case iidIUnknown, iidIInspectable, iidIAgileObject, o.iid:
		return true
	}
	if learned := o.learned.Load(); learned != nil && *learned == iid {
		return true
	}
	if !o.learn || reservedInterface(iid) {
		return false
	}
	o.learned.Store(&iid)
	return true
}

// reservedInterface reports an interface that a callback object must never
// answer without implementing it, because Windows would call its methods
// through the delegate vtable.
func reservedInterface(iid GUID) bool {
	switch iid {
	case iidIMarshal, iidINoMarshal, iidIAgileReference, iidICallFactory,
		iidISupportErrorInfo, iidIProvideClassInfo, iidIContextCallback:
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
	return uintptr(uint32(left))
}

// callbackGetIids reports no interface identifiers. A delegate aggregates no
// interfaces, so an empty list is the correct answer.
func callbackGetIids(this, count, iids uintptr) uintptr {
	if this == 0 || count == 0 || iids == 0 {
		return uintptr(HResultInvalidArg)
	}
	*(*uint32)(pointerOf(count)) = 0
	*(*uintptr)(pointerOf(iids)) = 0
	return uintptr(HResultOK)
}

// callbackGetRuntimeClassName reports an empty class name. A delegate has no
// runtime class of its own.
func callbackGetRuntimeClassName(this, name uintptr) uintptr {
	if this == 0 || name == 0 {
		return uintptr(HResultInvalidArg)
	}
	*(*uintptr)(pointerOf(name)) = 0
	return uintptr(HResultOK)
}

// callbackGetTrustLevel reports BaseTrust, which every Go-owned callback has.
func callbackGetTrustLevel(this, level uintptr) uintptr {
	if this == 0 || level == 0 {
		return uintptr(HResultInvalidArg)
	}
	*(*int32)(pointerOf(level)) = 0
	return uintptr(HResultOK)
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
