//go:build !windows

package winrt

import "sync"

// eventSubscription is one registered handler of the runtime. The stub holds no
// callback object, because it has no COM.
type eventSubscription struct {
	rt    *Runtime
	token EventToken
	gen   uint64

	mu       sync.Mutex
	released bool
}

// subscribeEvent reports ErrUnsupported.
func subscribeEvent(_ *Runtime, _ Object, _ Event, _ Sink, _ uint64) (*eventSubscription, error) {
	return nil, ErrUnsupported
}

// unsubscribeCallback has nothing to remove without COM.
func unsubscribeCallback(_ *Runtime, _ *eventSubscription) error { return nil }
