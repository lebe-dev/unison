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
