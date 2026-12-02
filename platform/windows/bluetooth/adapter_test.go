package bluetooth

import (
	"fmt"
	"strings"
	"testing"
)

// TestAdapterSelection checks the deterministic choice of the selected radio.
func TestAdapterSelection(t *testing.T) {
	roles := fullRoles()
	tests := []struct {
		name       string
		roles      *Roles
		states     []RadioState
		wantRadio  int
		wantState  RadioState
		wantAbsent bool
	}{
		{
			name:      "working radio wins over an off radio",
			roles:     &roles,
			states:    []RadioState{RadioStateOff, RadioStateOn},
			wantRadio: 1,
			wantState: RadioStateOn,
		},
		{
			name:      "the first working radio wins",
			roles:     &roles,
			states:    []RadioState{RadioStateOn, RadioStateOn},
			wantRadio: 0,
			wantState: RadioStateOn,
		},
		{
			name:      "a disabled radio ranks with an off radio",
			roles:     &roles,
			states:    []RadioState{RadioStateDisabled, RadioStateOff},
			wantRadio: 0,
			wantState: RadioStateDisabled,
		},
		{
			name:       "no radio",
			roles:      &roles,
			wantAbsent: true,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			device, _ := newFakeDevice(test.roles, test.states...)
			snap, selected := snapshotDevices([]Device{device})
			if test.wantAbsent {
				if snap.radio.present || selected != nil {
					t.Fatalf("snapshot: %+v selected: %v", snap, selected)
				}
				return
			}
			if !snap.radio.present || snap.radio.index != test.wantRadio || snap.radio.state != test.wantState {
				t.Fatalf("radio: %+v", snap.radio)
			}
			if selected == nil {
				t.Fatal("no radio selected")
			}
		})
	}
}

// TestAdapterRoles checks that the adapter roles reach the snapshot.
func TestAdapterRoles(t *testing.T) {
	roles := Roles{LowEnergy: true, Central: true}
	device, _ := newFakeDevice(&roles, RadioStateOn)
	snap, _ := snapshotDevices([]Device{device})
	if !snap.adapter.present || snap.adapter.roles != roles {
		t.Fatalf("adapter: %+v", snap.adapter)
	}

	noAdapter, _ := newFakeDevice(nil, RadioStateOn)
	snap, _ = snapshotDevices([]Device{noAdapter})
	if snap.adapter.present {
		t.Fatalf("adapter: %+v", snap.adapter)
	}
}

// TestAdapterFailover checks the choice across two adapter graphs and after a
// removal.
func TestAdapterFailover(t *testing.T) {
	roles := fullRoles()
	first, _ := newFakeDevice(&roles, RadioStateOff)
	second, _ := newFakeDevice(&roles, RadioStateOn)
	devices := []Device{first, second}

	snap, selected := snapshotDevices(devices)
	if !snap.radio.present || snap.radio.index != 1 || snap.radio.state != RadioStateOn {
		t.Fatalf("radio: %+v", snap.radio)
	}
	if selected == nil {
		t.Fatal("no radio selected")
	}

	// The working adapter disappears; the first adapter is still present but
	// its radio is off, so the state follows the remaining radio.
	snap, selected = snapshotDevices(devices[:1])
	if !snap.radio.present || snap.radio.index != 0 || snap.radio.state != RadioStateOff {
		t.Fatalf("radio after removal: %+v", snap.radio)
	}
	if selected == nil {
		t.Fatal("no radio selected after removal")
	}

	snap, selected = snapshotDevices(nil)
	if snap.radio.present || selected != nil {
		t.Fatalf("snapshot: %+v selected: %v", snap, selected)
	}
}

// TestAdapterRedaction proves that labels and handles of the fake graph never
// reach the plain snapshot.
func TestAdapterRedaction(t *testing.T) {
	roles := fullRoles()
	device, _ := newFakeDevice(&roles, RadioStateOn)
	device.label = "AA:BB:CC:DD:EE:FF handle=0xdeadbeef"

	snap, _ := snapshotDevices([]Device{device})
	text := fmt.Sprintf("%+v", snap)
	for _, secret := range []string{"AA:BB", "0xdeadbeef", "handle"} {
		if strings.Contains(text, secret) {
			t.Fatalf("snapshot %q contains %q", text, secret)
		}
	}
}
