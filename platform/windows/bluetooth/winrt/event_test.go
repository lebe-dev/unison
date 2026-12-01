package winrt

import (
	"errors"
	"testing"
)

// TestEventTokenValid covers the empty token.
func TestEventTokenValid(t *testing.T) {
	if (EventToken{}).Valid() {
		t.Fatal("the zero token is valid")
	}
	if !(EventToken{Value: 7}).Valid() {
		t.Fatal("a token with a value is not valid")
	}
}

// TestSubscriptionMatchesGeneration covers the generation token that drops a
// delivery of a closed runtime or of a removed handler.
func TestSubscriptionMatchesGeneration(t *testing.T) {
	instance, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = instance.Close() }()

	sub := &eventSubscription{rt: instance, gen: instance.Generation()}
	if !sub.matches(instance.Generation()) {
		t.Fatal("a fresh registration does not match its generation")
	}
	if sub.matches(instance.Generation() + 1) {
		t.Fatal("a registration matched another generation")
	}
	if !sub.markReleased() {
		t.Fatal("the first release was refused")
	}
	if sub.matches(instance.Generation()) {
		t.Fatal("a removed registration still matches")
	}
	if sub.markReleased() {
		t.Fatal("the second release was accepted")
	}
}

// TestSubscriptionReleaseIsIdempotent covers the release of a registration.
func TestSubscriptionReleaseIsIdempotent(t *testing.T) {
	instance, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = instance.Close() }()

	sub := &eventSubscription{rt: instance, gen: instance.Generation()}
	instance.trackSub(sub)

	if err := sub.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if !sub.Released() {
		t.Fatal("the registration is not released")
	}
	if err := sub.Release(); !errors.Is(err, ErrReleased) {
		t.Fatalf("second Release error = %v, want ErrReleased", err)
	}
	instance.mu.Lock()
	tracked := len(instance.subs)
	instance.mu.Unlock()
	if tracked != 0 {
		t.Fatalf("%d registrations survived Release", tracked)
	}
}

// TestSubscribeNeedsSink covers an empty callback.
func TestSubscribeNeedsSink(t *testing.T) {
	instance, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = instance.Close() }()

	object := instance.retain(0, iidIInspectable)
	if _, err := object.Subscribe(Event{}, nil); !errors.Is(err, ErrNilSink) {
		t.Fatalf("Subscribe error = %v, want ErrNilSink", err)
	}
}

// TestSubscribeWithoutPlatform covers the registration off Windows and with an
// interface that has no platform object.
func TestSubscribeWithoutPlatform(t *testing.T) {
	instance, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	defer func() { _ = instance.Close() }()

	object := instance.retain(0, iidIInspectable)
	event := Event{IID: iidIInspectable, Add: 10, Remove: 11}
	_, err = object.Subscribe(event, func(_, _ Object) {})
	if !errors.Is(err, ErrUnsupported) && !errors.Is(err, ErrReleased) {
		t.Fatalf("Subscribe error = %v, want ErrUnsupported", err)
	}
}

// TestBorrowedObjectIsReadOnly covers the rule that a callback receives
// borrowed interfaces that it can neither release nor call.
func TestBorrowedObjectIsReadOnly(t *testing.T) {
	borrowed := Object{borrowed: 0x1000}
	if !borrowed.Valid() {
		t.Fatal("a borrowed interface is not valid")
	}
	if err := borrowed.Release(); !errors.Is(err, ErrBorrowed) {
		t.Fatalf("Release error = %v, want ErrBorrowed", err)
	}
	if err := borrowed.Call(6, nil); !errors.Is(err, ErrCallbackCall) {
		t.Fatalf("Call error = %v, want ErrCallbackCall", err)
	}
	if _, err := borrowed.Subscribe(Event{}, func(_, _ Object) {}); !errors.Is(err, ErrCallbackCall) {
		t.Fatalf("Subscribe error = %v, want ErrCallbackCall", err)
	}
	if _, err := borrowed.Operation(); !errors.Is(err, ErrCallbackCall) {
		t.Fatalf("Operation error = %v, want ErrCallbackCall", err)
	}
}

// TestCloseDropsRegistrations covers the guarantee that no event registration
// survives Close.
func TestCloseDropsRegistrations(t *testing.T) {
	instance, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	sub := &eventSubscription{rt: instance, gen: instance.Generation()}
	instance.trackSub(sub)

	if err := instance.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if !sub.Released() {
		t.Fatal("the registration survived Close")
	}
	if err := sub.Release(); !errors.Is(err, ErrReleased) {
		t.Fatalf("Release after Close error = %v, want ErrReleased", err)
	}
}
