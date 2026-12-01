//go:build windows

package winrt

import (
	"testing"
	"time"
	"unsafe"
)

// newTestCallback returns a live callback object of one kind.
func newTestCallback(kind callbackKind, state *asyncState, sink Sink) (*callbackObject, *Runtime) {
	rt := newTestRuntime()
	object := &callbackObject{
		kind:  kind,
		rt:    rt,
		state: state,
		sink:  sink,
		gen:   rt.Generation(),
	}
	handle := rt.callbacks.add(object)
	return (*callbackObject)(pointerOf(handle.ptr)), rt
}

// TestCallbackInvokeReturnsAtOnce covers the rule that a delivery never blocks
// the caller: the runtime invokes the handler on the same thread that
// registered it, so a blocking handler would deadlock the registration.
func TestCallbackInvokeReturnsAtOnce(t *testing.T) {
	state := newAsyncState()
	object, _ := newTestCallback(kindCompleted, state, nil)

	returned := make(chan struct{})
	go func() {
		defer close(returned)
		_ = callbackInvoke(uintptr(unsafe.Pointer(object)), 0, uintptr(AsyncCompleted))
	}()
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("the completion delivery blocked the caller")
	}
	if state.current() != AsyncCompleted {
		t.Fatalf("status = %v, want completed", state.current())
	}
}

// TestEventDeliveryDropsInsteadOfBlocking covers an event sink with a full
// queue: the delivery must return at once and the runtime must count the drop.
func TestEventDeliveryDropsInsteadOfBlocking(t *testing.T) {
	queue := make(chan struct{}, 1)
	queue <- struct{}{}
	object, rt := newTestCallback(kindEvent, nil, nil)
	object.sink = func(_, _ Object) {
		select {
		case queue <- struct{}{}:
		default:
			rt.noteDrop("sink queue full")
		}
	}
	object.sub = &eventSubscription{rt: rt, gen: rt.Generation()}

	returned := make(chan struct{})
	go func() {
		defer close(returned)
		_ = callbackInvoke(uintptr(unsafe.Pointer(object)), 0, 0)
	}()
	select {
	case <-returned:
	case <-time.After(time.Second):
		t.Fatal("the event delivery blocked the caller")
	}
	if _, reason := rt.CallbackStats(); reason != "sink queue full" {
		t.Fatalf("drop reason = %q", reason)
	}
}

// TestCallbackAnswersTheDelegateIdentifier covers the parameterized delegate
// gap that T42 recorded: a completion handler must answer the identifier that
// Windows asks for, which the caller cannot name ahead of time, while a system
// interface must stay refused.
func TestCallbackAnswersTheDelegateIdentifier(t *testing.T) {
	rt := newTestRuntime()
	delegate := GUID{Data1: 0x4A458732, Data2: 0x527E, Data3: 0x5C73, Data4: [8]byte{0x9A, 0x68, 0xA7, 0x3D, 0xA3, 0x70, 0xF7, 0x82}}
	object := &callbackObject{kind: kindCompleted, rt: rt, gen: rt.Generation(), learn: true}

	if object.answers(iidIMarshal) {
		t.Fatal("a callback object answered IMarshal")
	}
	if !object.answers(delegate) {
		t.Fatal("the delegate identifier was refused")
	}
	if !object.answers(delegate) {
		t.Fatal("the remembered delegate identifier was refused")
	}
	if !object.answers(iidIUnknown) {
		t.Fatal("IUnknown was refused")
	}

	strict := &callbackObject{kind: kindEvent, rt: rt, gen: rt.Generation(), iid: GUID{Data1: 1}}
	if strict.answers(delegate) {
		t.Fatal("an object without learning answered an unknown identifier")
	}
}

// TestCallbackVtableMatchesADelegate pins the layout of a WinRT delegate: the
// three IInspectable methods follow IUnknown and Invoke is slot 6. A shorter
// table sends GetIids into Invoke and an Invoke call past the table, which
// faults the host instead of returning an error.
func TestCallbackVtableMatchesADelegate(t *testing.T) {
	if len(callbackVtable) != 7 {
		t.Fatalf("callback vtable has %d entries, want 7", len(callbackVtable))
	}
	if callbackVtable[3] == callbackVtable[6] || callbackVtable[6] == 0 {
		t.Fatal("Invoke is not at slot 6 of the callback vtable")
	}
}

// TestCallbackInspectableAnswers covers the three IInspectable methods that the
// object answers: an empty interface list, an empty class name and BaseTrust.
func TestCallbackInspectableAnswers(t *testing.T) {
	object, _ := newTestCallback(kindCompleted, nil, nil)
	pointer := uintptr(unsafe.Pointer(object))

	var count uint32 = 7
	var iids uintptr = 1
	if code := callbackGetIids(pointer, uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&iids))); code != 0 {
		t.Fatalf("GetIids = 0x%08x", uint32(code))
	}
	if count != 0 || iids != 0 {
		t.Fatalf("GetIids reported %d identifiers at %x", count, iids)
	}

	var name uintptr = 1
	if code := callbackGetRuntimeClassName(pointer, uintptr(unsafe.Pointer(&name))); code != 0 {
		t.Fatalf("GetRuntimeClassName = 0x%08x", uint32(code))
	}
	if name != 0 {
		t.Fatalf("GetRuntimeClassName reported %x", name)
	}

	var level int32 = -1
	if code := callbackGetTrustLevel(pointer, uintptr(unsafe.Pointer(&level))); code != 0 {
		t.Fatalf("GetTrustLevel = 0x%08x", uint32(code))
	}
	if level != 0 {
		t.Fatalf("GetTrustLevel reported %d", level)
	}
}
