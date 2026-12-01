//go:build windows

//nolint:gosec // The WinRT ABI passes the callback pointer and the token pointer to syscall.SyscallN.
package winrt

import (
	"sync"
	"unsafe"
)

// eventSubscription is one registered handler of the runtime.
type eventSubscription struct {
	rt     *Runtime
	target Object
	event  Event
	cb     callbackHandle
	token  EventToken
	gen    uint64

	mu       sync.Mutex
	released bool
}

// subscribeEvent registers sink for one event and returns its registration.
// It runs on the apartment thread.
func subscribeEvent(rt *Runtime, target Object, event Event, sink Sink, generation uint64) (*eventSubscription, error) {
	sub := &eventSubscription{rt: rt, target: target, event: event, gen: generation}
	handle := rt.callbacks.newEvent(rt, event.IID, sub, sink, generation)
	sub.cb = handle

	ptr := target.ptr()
	if ptr == 0 {
		rt.callbacks.drop(handle)
		return nil, ErrReleased
	}
	// The registration holds its own reference, so the caller may release the
	// object while the handler stays registered.
	addRefInterface(ptr)

	var token EventToken
	code := interfaceCall(ptr, event.Add, []uintptr{
		handle.ptr,
		uintptr(unsafe.Pointer(&token.Value)),
	})
	if err := errorFor(code); err != nil {
		releaseInterface(ptr)
		rt.callbacks.drop(handle)
		return nil, err
	}
	sub.token = token
	return sub, nil
}

// unsubscribeCallback removes a handler and drops the callback object.
func unsubscribeCallback(rt *Runtime, sub *eventSubscription) error {
	if sub == nil {
		return nil
	}
	var first error
	ptr := sub.target.ptr()
	if ptr != 0 {
		first = errorFor(interfaceCall(ptr, sub.event.Remove, []uintptr{uintptr(sub.token.Value)}))
		releaseInterface(ptr)
	}
	rt.callbacks.drop(sub.cb)
	return first
}
