//go:build !windows

package bluetooth

import (
	"context"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// TestBusSignalQueueIsBounded proves that a flood of bus signals is drained
// into a bounded state queue instead of blocking the bus daemon.
func TestBusSignalQueueIsBounded(t *testing.T) {
	fake := newFakeBlueZ()
	dropped := make(chan struct{}, 1)
	queue := newSignalQueue(fake, func() {
		select {
		case dropped <- struct{}{}:
		default:
		}
	})

	done := make(chan struct{})
	go func() {
		for i := 0; i < 500; i++ {
			fake.emit(pathDBus, signalOwnerChanged, []any{serviceName, "1", "2"})
		}
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("signal delivery blocked on a full queue")
	}

	select {
	case <-dropped:
	default:
		t.Fatal("a full state queue dropped no signal")
	}

	queue.close()
	queue.close()
	if count := fake.signalCount(); count != 0 {
		t.Fatalf("signal channels left: %d", count)
	}
}

// TestBusSubscriptionsRemoved proves that Start registers every rule and Close
// removes the signal channel and the rules.
func TestBusSubscriptionsRemoved(t *testing.T) {
	fake := newFakeBlueZ()
	fake.addAdapter("hci0", true)
	radio := newTestRadio(t, fake, Config{})

	if err := radio.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	if count := fake.matchCount(); count != len(matchRules) {
		t.Fatalf("match rules: got %d, want %d", count, len(matchRules))
	}
	if count := fake.signalCount(); count != 1 {
		t.Fatalf("signal channels: got %d, want 1", count)
	}

	if err := radio.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := radio.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	if count := fake.matchCount(); count != 0 {
		t.Fatalf("match rules left: %d", count)
	}
	if count := fake.signalCount(); count != 0 {
		t.Fatalf("signal channels left: %d", count)
	}
	if !fake.isClosed() {
		t.Fatal("the bus was not closed")
	}
}

// TestBusWithoutBus reports an unsupported radio instead of failing.
func TestBusWithoutBus(t *testing.T) {
	radio := newTestRadio(t, nil, Config{})
	if err := radio.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	state := radio.State()
	if state.Supported {
		t.Fatalf("state: %+v", state)
	}
	if state.Detail != detailNoBus {
		t.Fatalf("detail: %q", state.Detail)
	}
}

// TestBusMatchDenied keeps a denied match rule from starting a subscription.
func TestBusMatchDenied(t *testing.T) {
	fake := newFakeBlueZ()
	fake.failMatch("org.freedesktop.DBus.Error.AccessDenied")
	radio := newTestRadio(t, fake, Config{})

	if err := radio.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	if count := fake.matchCount(); count != 0 {
		t.Fatalf("match rules left: %d", count)
	}
	if count := fake.signalCount(); count != 0 {
		t.Fatalf("signal channels left: %d", count)
	}
}

// TestBusPermissionError maps the denied D-Bus errors of the bus and BlueZ.
func TestBusPermissionError(t *testing.T) {
	for _, name := range []string{
		"org.freedesktop.DBus.Error.AccessDenied",
		"org.freedesktop.DBus.Error.AuthFailed",
		"org.bluez.Error.NotAuthorized",
	} {
		if !permissionError(dbus.NewError(name, nil)) {
			t.Fatalf("%s is not a permission error", name)
		}
	}
	if permissionError(dbus.NewError("org.freedesktop.DBus.Error.Failed", nil)) {
		t.Fatal("a generic failure is a permission error")
	}
}
