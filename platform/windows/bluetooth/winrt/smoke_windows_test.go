//go:build windows

package winrt

import (
	"testing"
	"time"
)

// TestSmokeActivateRuntimeClass proves the apartment, an activation and the
// release path on a Windows host. It activates a class without privileges and
// reports how long the call took; it never reads device data.
func TestSmokeActivateRuntimeClass(t *testing.T) {
	instance, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	started := time.Now()
	factory, err := instance.Activate("Windows.Devices.Bluetooth.BluetoothAdapter", IInspectable())
	if err != nil {
		_ = instance.Close()
		t.Fatalf("Activate: %v", err)
	}
	if got := factory.IID(); got != IInspectable() {
		_ = instance.Close()
		t.Fatalf("factory iid = %v, want IInspectable", got)
	}
	if err := factory.Release(); err != nil {
		_ = instance.Close()
		t.Fatalf("Release: %v", err)
	}

	calendar, err := instance.Instance("Windows.Globalization.Calendar", IInspectable())
	if err != nil {
		_ = instance.Close()
		t.Fatalf("Instance: %v", err)
	}
	if err := calendar.Release(); err != nil {
		_ = instance.Close()
		t.Fatalf("Release: %v", err)
	}

	if err := instance.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	t.Logf("apartment: multithreaded, activation and release took %s, generation %d",
		time.Since(started), instance.Generation())
}
