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
	if object.answers(iidIInspectable) {
		t.Fatal("a delegate answered IInspectable")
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

	// A second unknown identifier must not replace the learned delegate,
	// because the vtable only implements the delegate methods.
	other := GUID{Data1: 0x12345678, Data2: 0x1111, Data3: 0x2222, Data4: [8]byte{1, 2, 3, 4, 5, 6, 7, 8}}
	if object.answers(other) {
		t.Fatal("a second unknown identifier was answered")
	}
	if !object.answers(delegate) {
		t.Fatal("the learned delegate identifier was forgotten")
	}

	// A COM infrastructure identifier is refused even before a delegate is
	// learned, because it is never the parameterized delegate.
	system := GUID{Data1: 0x0000001B, Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}
	fresh := &callbackObject{kind: kindCompleted, rt: rt, gen: rt.Generation(), learn: true}
	if fresh.answers(system) {
		t.Fatal("a system identifier was answered")
	}

	strict := &callbackObject{kind: kindEvent, rt: rt, gen: rt.Generation(), iid: GUID{Data1: 1}}
	if strict.answers(delegate) {
		t.Fatal("an object without learning answered an unknown identifier")
	}
}

// TestCallbackVtableMatchesADelegate pins the layout of a WinRT delegate. A
// delegate derives from IUnknown only, so Invoke is the fourth slot; the three
// IInspectable methods do not exist on this vtable.
func TestCallbackVtableMatchesADelegate(t *testing.T) {
	if len(callbackVtable) != 4 {
		t.Fatalf("callback vtable has %d entries, want 4", len(callbackVtable))
	}
	if callbackVtable[3] == 0 {
		t.Fatal("Invoke is empty at slot 3 of the callback vtable")
	}
}
