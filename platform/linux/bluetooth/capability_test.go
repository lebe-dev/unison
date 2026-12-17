//go:build !windows

package bluetooth

import (
	"testing"

	"github.com/lebe-dev/unison/core/ports"
)

// TestCapabilityNoBus reports an unsupported radio without a system bus.
func TestCapabilityNoBus(t *testing.T) {
	radio := newTestRadio(t, nil, Config{})
	state := radio.Capability()
	if state.Supported || state.Detail != detailNoBus {
		t.Fatalf("state: %+v", state)
	}
}

// TestCapabilityOwnerAbsent reports an unsupported radio while BlueZ is not
// running.
func TestCapabilityOwnerAbsent(t *testing.T) {
	fake := newFakeBlueZ()
	fake.addAdapter("hci0", true)
	fake.setOwner(false)
	radio := newTestRadio(t, fake, Config{})

	state := radio.Capability()
	if state.Supported || state.Detail != detailNoOwner {
		t.Fatalf("state: %+v", state)
	}
}

// TestCapabilityOffAdapter reports a complete adapter that is switched off and
// leaves it off.
func TestCapabilityOffAdapter(t *testing.T) {
	fake := newFakeBlueZ()
	fake.addAdapter("hci0", false)
	radio := newTestRadio(t, fake, Config{})

	state := radio.Capability()
	if !state.Supported || state.Permission != ports.PermissionGranted {
		t.Fatalf("state: %+v", state)
	}
	if state.Adapter != ports.AdapterOff || state.Detail != detailOff {
		t.Fatalf("state: %+v", state)
	}
	if writes := fake.writeCount(); writes != 0 {
		t.Fatalf("property writes: %d", writes)
	}
}

// TestCapabilityDoesNotSubscribe proves that a capability read touches the bus
// without a signal subscription or an adapter change.
func TestCapabilityDoesNotSubscribe(t *testing.T) {
	fake := newFakeBlueZ()
	fake.addAdapter("hci0", true)
	radio := newTestRadio(t, fake, Config{})

	for i := 0; i < 3; i++ {
		state := radio.Capability()
		if !state.Supported || state.Adapter != ports.AdapterOn {
			t.Fatalf("state: %+v", state)
		}
	}
	if count := fake.matchCount(); count != 0 {
		t.Fatalf("match rules: %d", count)
	}
	if count := fake.signalCount(); count != 0 {
		t.Fatalf("signal channels: %d", count)
	}
	if writes := fake.writeCount(); writes != 0 {
		t.Fatalf("property writes: %d", writes)
	}
	if count := fake.callCount(ifaceObjectManager + ".GetManagedObjects"); count != 3 {
		t.Fatalf("managed object reads: %d", count)
	}
}

// TestCapabilityPartialManagers reports an adapter without the needed
// managers as unsupported.
func TestCapabilityPartialManagers(t *testing.T) {
	fake := newFakeBlueZ()
	fake.addPartialAdapter("hci0", true)
	radio := newTestRadio(t, fake, Config{})

	state := radio.Capability()
	if state.Supported || state.Detail != detailNoAdapter {
		t.Fatalf("state: %+v", state)
	}
}

// TestCapabilityPreferredAdapter checks the configured adapter preference.
func TestCapabilityPreferredAdapter(t *testing.T) {
	fake := newFakeBlueZ()
	fake.addAdapter("hci0", true)
	fake.addAdapter("hci1", true)
	radio := newTestRadio(t, fake, Config{Adapter: "hci1"})

	if state := radio.Capability(); !state.Supported || state.Adapter != ports.AdapterOn {
		t.Fatalf("state: %+v", state)
	}
	adapter, ok := radio.Adapter()
	if !ok || adapterName(adapter.Path()) != "hci1" {
		t.Fatalf("adapter: %+v, ok %t", adapter, ok)
	}
}
