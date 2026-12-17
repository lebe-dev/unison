// Package winrt is a minimal WinRT COM binding for the Bluetooth adapter of
// the Windows daemon. It owns one multithreaded apartment on a dedicated OS
// thread, activates runtime classes, waits for asynchronous operations under a
// deadline and dispatches typed events into Go.
//
// Every interface reference, callback object and event registration the
// runtime creates belongs to it and is dropped by Close. A callback only
// records the delivery: it never calls the runtime and it never reaches a
// link that has been closed, because a generation token drops late deliveries.
//
// The package builds on every host. Outside Windows the apartment and the
// activation calls report ErrUnsupported, so the binding layer and the tests
// of the transport still build and run.
package winrt
