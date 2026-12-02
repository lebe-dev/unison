package bluetooth

import (
	"testing"

	"github.com/lebe-dev/unison/core/ports"
)

// TestCapabilityNoRadio reports an unsupported radio without a Bluetooth radio.
func TestCapabilityNoRadio(t *testing.T) {
	roles := fullRoles()
	device, _ := newFakeDevice(&roles)
	source := &fakeSource{devices: []Device{device}}
	radio := newTestRadio(t, source)

	state := radio.Capability()
	if state.Supported || state.Detail != detailNoRadio {
		t.Fatalf("state: %+v", state)
	}
	assertNoSession(t, source, 1)
}

// TestCapabilityNoAdapter reports an unsupported radio without a BLE adapter.
func TestCapabilityNoAdapter(t *testing.T) {
	device, _ := newFakeDevice(nil, RadioStateOn)
	source := &fakeSource{devices: []Device{device}}
	radio := newTestRadio(t, source)

	state := radio.Capability()
	if state.Supported || state.Detail != detailNoAdapter {
		t.Fatalf("state: %+v", state)
	}
}

// TestCapabilityBLEAbsent reports an unsupported radio without BLE support.
func TestCapabilityBLEAbsent(t *testing.T) {
	roles := rolesWithoutLowEnergy()
	device, _ := newFakeDevice(&roles, RadioStateOn)
	source := &fakeSource{devices: []Device{device}}
	radio := newTestRadio(t, source)

	state := radio.Capability()
	if state.Supported || state.Detail != detailNoLowEnergy {
		t.Fatalf("state: %+v", state)
	}
}

// TestCapabilityOffAdapter reports a supported radio that is switched off and
// leaves it off.
func TestCapabilityOffAdapter(t *testing.T) {
	roles := fullRoles()
	device, radios := newFakeDevice(&roles, RadioStateOff)
	source := &fakeSource{devices: []Device{device}}
	radio := newTestRadio(t, source)

	state := radio.Capability()
	if !state.Supported || state.Adapter != ports.AdapterOff || state.Detail != detailOff {
		t.Fatalf("state: %+v", state)
	}
	if radios[0].state != RadioStateOff {
		t.Fatal("capability changed the radio state")
	}
	assertNoSession(t, source, 1)
}

// TestCapabilityDoesNotSubscribe proves that a capability read creates no
// watch, no access request and no session.
func TestCapabilityDoesNotSubscribe(t *testing.T) {
	roles := fullRoles()
	device, _ := newFakeDevice(&roles, RadioStateOn)
	source := &fakeSource{devices: []Device{device}, access: AccessAllowed}
	radio := newTestRadio(t, source)

	for i := 0; i < 3; i++ {
		state := radio.Capability()
		if !state.Supported || state.Adapter != ports.AdapterOn {
			t.Fatalf("state: %+v", state)
		}
	}
	assertNoSession(t, source, 3)
}

// assertNoSession checks that no watch or access request was made.
func assertNoSession(t *testing.T, source *fakeSource, reads int) {
	t.Helper()
	gotReads, watches, requests, _, _ := source.stats()
	if gotReads != reads {
		t.Fatalf("reads: %d, want %d", gotReads, reads)
	}
	if watches != 0 {
		t.Fatalf("watches: %d", watches)
	}
	if requests != 0 {
		t.Fatalf("access requests: %d", requests)
	}
}
