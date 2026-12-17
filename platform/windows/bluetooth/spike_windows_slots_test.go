//go:build windows && btspike

package bluetooth

import "testing"

// TestT43SlotsMatchTheWindowsLayout pins the vtable slots that the spike and
// the diagnostic use, so an edit cannot shift them silently. The layout is
// IUnknown 0-2, IInspectable 3-5, then the interface methods from slot 6.
func TestT43SlotsMatchTheWindowsLayout(t *testing.T) {
	if slotAdapterStaticsSelector != 6 || slotAdapterStaticsGetDefault != 8 {
		t.Fatalf("adapter statics slots = %d and %d, want 6 and 8",
			slotAdapterStaticsSelector, slotAdapterStaticsGetDefault)
	}
	if slotAdapterIsClassicSupported != 8 || slotAdapterIsLowEnergySupported != 9 ||
		slotAdapterIsPeripheralSupported != 10 || slotAdapterIsCentralSupported != 11 {
		t.Fatalf("adapter role slots = %d, %d, %d, %d, want 8, 9, 10, 11",
			slotAdapterIsClassicSupported, slotAdapterIsLowEnergySupported,
			slotAdapterIsPeripheralSupported, slotAdapterIsCentralSupported)
	}
	if slotSessionMaxPduSize != 10 || slotSessionMaxPduSizeChanged != 12 {
		t.Fatalf("session slots = %d and %d, want 10 and 12",
			slotSessionMaxPduSize, slotSessionMaxPduSizeChanged)
	}
}
