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
}

// callbackVtable is the vtable of every callback object of the package. The
// object answers IUnknown, IInspectable, IAgileObject and its delegate
// interface, and claims agility because a receiver only records the delivery.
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
		kind: kindEvent,
		iid:  iid,
		gen:  generation,
		rt:   rt,
		sub:  sub,
		sink: sink,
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
	switch iid {
	case iidIUnknown, iidIInspectable, iidIAgileObject, object.iid:
		callbackAddRef(this)
		*(*uintptr)(pointerOf(out)) = this
		return uintptr(HResultOK)
	}
	return uintptr(HResultNoInterface)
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
