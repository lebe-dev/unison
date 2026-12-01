//go:build !windows

package bluetooth

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/lebe-dev/unison/core/ports"
)

// adapterSpec describes one adapter of the pure selection tests.
type adapterSpec struct {
	name        string
	powered     bool
	gatt        bool
	advertising bool
}

// adapterObjects builds the managed objects of the given adapters.
func adapterObjects(specs ...adapterSpec) map[dbus.ObjectPath]map[string]map[string]dbus.Variant {
	objects := make(map[dbus.ObjectPath]map[string]map[string]dbus.Variant, len(specs))
	for _, spec := range specs {
		interfaces := map[string]map[string]dbus.Variant{
			ifaceAdapter: {propPowered: dbus.MakeVariant(spec.powered)},
		}
		if spec.gatt {
			interfaces[ifaceGattManager] = map[string]dbus.Variant{}
		}
		if spec.advertising {
			interfaces[ifaceAdvertisingManager] = map[string]dbus.Variant{}
		}
		objects[fakeAdapterPath(spec.name)] = interfaces
	}
	return objects
}

// TestAdapterSelection checks the deterministic choice of a complete adapter.
func TestAdapterSelection(t *testing.T) {
	tests := []struct {
		name        string
		preferred   string
		specs       []adapterSpec
		wantName    string
		wantPowered bool
	}{
		{
			name:      "preferred powered adapter",
			preferred: "hci1",
			specs: []adapterSpec{
				{name: "hci0", powered: true, gatt: true, advertising: true},
				{name: "hci1", powered: true, gatt: true, advertising: true},
			},
			wantName:    "hci1",
			wantPowered: true,
		},
		{
			name:      "powered adapter wins over an unpowered preference",
			preferred: "hci0",
			specs: []adapterSpec{
				{name: "hci0", gatt: true, advertising: true},
				{name: "hci1", powered: true, gatt: true, advertising: true},
			},
			wantName:    "hci1",
			wantPowered: true,
		},
		{
			name:      "preference applies when every adapter is off",
			preferred: "hci1",
			specs: []adapterSpec{
				{name: "hci0", gatt: true, advertising: true},
				{name: "hci1", gatt: true, advertising: true},
			},
			wantName: "hci1",
		},
		{
			name: "lowest index is the default",
			specs: []adapterSpec{
				{name: "hci10", powered: true, gatt: true, advertising: true},
				{name: "hci2", powered: true, gatt: true, advertising: true},
			},
			wantName:    "hci2",
			wantPowered: true,
		},
		{
			name: "partial managers are skipped",
			specs: []adapterSpec{
				{name: "hci0", powered: true},
				{name: "hci1", powered: true, gatt: true, advertising: true},
			},
			wantName:    "hci1",
			wantPowered: true,
		},
		{
			name:      "full path preference",
			preferred: string(fakeAdapterPath("hci1")),
			specs: []adapterSpec{
				{name: "hci0", powered: true, gatt: true, advertising: true},
				{name: "hci1", powered: true, gatt: true, advertising: true},
			},
			wantName:    "hci1",
			wantPowered: true,
		},
		{
			name: "no complete adapter",
			specs: []adapterSpec{
				{name: "hci0", powered: true, gatt: true},
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, ok := selectAdapter(adapterObjects(test.specs...), test.preferred)
			if test.wantName == "" {
				if ok {
					t.Fatalf("selected %q, want none", got.name)
				}
				return
			}
			if !ok {
				t.Fatal("no adapter selected")
			}
			if got.name != test.wantName || got.powered != test.wantPowered {
				t.Fatalf("got %+v, want %s powered %t", got, test.wantName, test.wantPowered)
			}
		})
	}
}

// waitAdapter waits until the radio selects the adapter with the given name.
func waitAdapter(t *testing.T, radio *Radio, name string) Adapter {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if adapter, ok := radio.Adapter(); ok && adapterName(adapter.Path()) == name {
			return adapter
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("adapter did not become %s", name)
	return Adapter{}
}

// TestAdapterFailover moves to the next adapter after the selected one is
// removed, without keeping its path.
func TestAdapterFailover(t *testing.T) {
	fake := newFakeBlueZ()
	fake.addAdapter("hci0", true)
	fake.addAdapter("hci1", true)
	radio := newTestRadio(t, fake, Config{})

	if err := radio.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	state := waitState(t, radio, func(state ports.BluetoothState) bool {
		return state.Adapter == ports.AdapterOn
	})
	if !state.Supported {
		t.Fatalf("state: %+v", state)
	}
	adapter := waitAdapter(t, radio, "hci0")

	drainChanged(radio.StateChanged())
	fake.removeAdapter("hci0")
	waitAdapter(t, radio, "hci1")
	waitChanged(t, radio.StateChanged())

	if !adapter.Powered() {
		t.Fatalf("adapter: %+v", adapter)
	}

	fake.removeAdapter("hci1")
	state = waitState(t, radio, func(state ports.BluetoothState) bool {
		return !state.Supported
	})
	if state.Detail != detailNoAdapter {
		t.Fatalf("detail: %q", state.Detail)
	}
	if _, ok := radio.Adapter(); ok {
		t.Fatal("a removed adapter is still selected")
	}
}

// TestAdapterRedaction proves that addresses, aliases and object paths never
// reach the radio state or its detail.
func TestAdapterRedaction(t *testing.T) {
	fake := newFakeBlueZ()
	fake.addAdapter("hci0", true)
	radio := newTestRadio(t, fake, Config{})

	if err := radio.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	state := radio.State()
	adapter, ok := radio.Adapter()
	if !ok {
		t.Fatal("no adapter selected")
	}
	if !adapter.Valid() {
		t.Fatal("adapter is not valid")
	}

	// The fake carries an address and an alias next to the adapter object.
	object := fake.Object(serviceName, adapter.Path())
	if _, err := object.GetProperty(ifaceAdapter + ".Address"); err != nil {
		t.Fatalf("fake address: %v", err)
	}
	if _, err := object.GetProperty(ifaceAdapter + ".Alias"); err != nil {
		t.Fatalf("fake alias: %v", err)
	}

	text := fmt.Sprintf("%+v", state)
	for _, secret := range []string{"/org/bluez", "hci0", "AA:BB", "fake hci"} {
		if strings.Contains(text, secret) {
			t.Fatalf("state %q contains %q", text, secret)
		}
	}
	if state.Detail != "" {
		t.Fatalf("detail carries an unexpected value: %q", state.Detail)
	}
}
