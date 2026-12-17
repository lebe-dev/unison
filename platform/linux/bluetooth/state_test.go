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

// TestStateMapping checks the port state of every backend situation.
func TestStateMapping(t *testing.T) {
	tests := []struct {
		name  string
		setup func(*fakeBlueZ, *testing.T) *Radio
		want  ports.BluetoothState
	}{
		{
			name: "no bus",
			setup: func(_ *fakeBlueZ, t *testing.T) *Radio {
				return newTestRadio(t, nil, Config{})
			},
			want: ports.BluetoothState{Detail: detailNoBus},
		},
		{
			name: "no bluez owner",
			setup: func(fake *fakeBlueZ, t *testing.T) *Radio {
				fake.addAdapter("hci0", true)
				fake.setOwner(false)
				return newTestRadio(t, fake, Config{})
			},
			want: ports.BluetoothState{Detail: detailNoOwner},
		},
		{
			name: "no adapter",
			setup: func(fake *fakeBlueZ, t *testing.T) *Radio {
				return newTestRadio(t, fake, Config{})
			},
			want: ports.BluetoothState{Detail: detailNoAdapter},
		},
		{
			name: "partial manager",
			setup: func(fake *fakeBlueZ, t *testing.T) *Radio {
				fake.addPartialAdapter("hci0", true)
				return newTestRadio(t, fake, Config{})
			},
			want: ports.BluetoothState{Detail: detailNoAdapter},
		},
		{
			name: "adapter off",
			setup: func(fake *fakeBlueZ, t *testing.T) *Radio {
				fake.addAdapter("hci0", false)
				return newTestRadio(t, fake, Config{})
			},
			want: ports.BluetoothState{
				Supported:  true,
				Permission: ports.PermissionGranted,
				Adapter:    ports.AdapterOff,
				Detail:     detailOff,
			},
		},
		{
			name: "adapter on",
			setup: func(fake *fakeBlueZ, t *testing.T) *Radio {
				fake.addAdapter("hci0", true)
				return newTestRadio(t, fake, Config{})
			},
			want: ports.BluetoothState{
				Supported:  true,
				Permission: ports.PermissionGranted,
				Adapter:    ports.AdapterOn,
			},
		},
		{
			name: "objects access denied",
			setup: func(fake *fakeBlueZ, t *testing.T) *Radio {
				fake.failObjects("org.freedesktop.DBus.Error.AccessDenied")
				return newTestRadio(t, fake, Config{})
			},
			want: ports.BluetoothState{
				Supported:  true,
				Permission: ports.PermissionDenied,
				Detail:     detailPermission,
			},
		},
		{
			name: "bluez not authorized",
			setup: func(fake *fakeBlueZ, t *testing.T) *Radio {
				fake.failObjects("org.bluez.Error.NotAuthorized")
				return newTestRadio(t, fake, Config{})
			},
			want: ports.BluetoothState{
				Supported:  true,
				Permission: ports.PermissionDenied,
				Detail:     detailPermission,
			},
		},
		{
			name: "owner access denied",
			setup: func(fake *fakeBlueZ, t *testing.T) *Radio {
				fake.failOwner("org.freedesktop.DBus.Error.AccessDenied")
				return newTestRadio(t, fake, Config{})
			},
			want: ports.BluetoothState{
				Supported:  true,
				Permission: ports.PermissionDenied,
				Detail:     detailPermission,
			},
		},
		{
			name: "owner auth failed",
			setup: func(fake *fakeBlueZ, t *testing.T) *Radio {
				fake.failOwner("org.freedesktop.DBus.Error.AuthFailed")
				return newTestRadio(t, fake, Config{})
			},
			want: ports.BluetoothState{
				Supported:  true,
				Permission: ports.PermissionDenied,
				Detail:     detailPermission,
			},
		},
		{
			name: "objects service gone",
			setup: func(fake *fakeBlueZ, t *testing.T) *Radio {
				fake.failObjects("org.freedesktop.DBus.Error.ServiceUnknown")
				return newTestRadio(t, fake, Config{})
			},
			want: ports.BluetoothState{Detail: detailNoOwner},
		},
		{
			name: "objects name gone",
			setup: func(fake *fakeBlueZ, t *testing.T) *Radio {
				fake.failObjects("org.freedesktop.DBus.Error.NameHasNoOwner")
				return newTestRadio(t, fake, Config{})
			},
			want: ports.BluetoothState{Detail: detailNoOwner},
		},
		{
			name: "service error",
			setup: func(fake *fakeBlueZ, t *testing.T) *Radio {
				fake.failObjects("org.freedesktop.DBus.Error.Failed")
				return newTestRadio(t, fake, Config{})
			},
			want: ports.BluetoothState{
				Supported: true,
				Detail:    detailNoService,
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			radio := test.setup(newFakeBlueZ(), t)
			if err := radio.Start(context.Background()); err != nil {
				t.Fatalf("start: %v", err)
			}
			got := radio.State()
			if got != test.want {
				t.Fatalf("state:\n got %+v\nwant %+v", got, test.want)
			}
		})
	}
}

// TestStateOwnerRestart keeps the radio alive across a BlueZ restart.
func TestStateOwnerRestart(t *testing.T) {
	fake := newFakeBlueZ()
	fake.addAdapter("hci0", true)
	radio := newTestRadio(t, fake, Config{})

	if err := radio.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitState(t, radio, func(state ports.BluetoothState) bool {
		return state.Adapter == ports.AdapterOn
	})
	drainChanged(radio.StateChanged())

	fake.setOwner(false)
	state := waitState(t, radio, func(state ports.BluetoothState) bool {
		return !state.Supported
	})
	if state.Detail != detailNoOwner {
		t.Fatalf("detail: %q", state.Detail)
	}
	waitChanged(t, radio.StateChanged())

	fake.setOwner(true)
	state = waitState(t, radio, func(state ports.BluetoothState) bool {
		return state.Adapter == ports.AdapterOn
	})
	if !state.Supported || state.Permission != ports.PermissionGranted {
		t.Fatalf("state: %+v", state)
	}
	waitAdapter(t, radio, "hci0")
}

// TestStatePermissionAfterStart reports a permission loss that arrives with a
// later object manager signal.
func TestStatePermissionAfterStart(t *testing.T) {
	fake := newFakeBlueZ()
	fake.addAdapter("hci0", true)
	radio := newTestRadio(t, fake, Config{})

	if err := radio.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitState(t, radio, func(state ports.BluetoothState) bool {
		return state.Adapter == ports.AdapterOn
	})

	fake.failObjects("org.freedesktop.DBus.Error.AccessDenied")
	fake.addAdapter("hci1", true)
	state := waitState(t, radio, func(state ports.BluetoothState) bool {
		return state.Permission == ports.PermissionDenied
	})
	if !state.Supported || state.Detail != detailPermission {
		t.Fatalf("state: %+v", state)
	}
}

// TestStateChangedCoalesced floods power changes without reading the change
// channel, so the signal loop must never block on it.
func TestStateChangedCoalesced(t *testing.T) {
	fake := newFakeBlueZ()
	fake.addAdapter("hci0", true)
	radio := newTestRadio(t, fake, Config{})

	if err := radio.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	waitState(t, radio, func(state ports.BluetoothState) bool {
		return state.Adapter == ports.AdapterOn
	})
	drainChanged(radio.StateChanged())

	done := make(chan struct{})
	go func() {
		for i := 0; i < 500; i++ {
			fake.setPowered(i%2 == 0)
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the state loop blocked on a change notification")
	}

	waitState(t, radio, func(state ports.BluetoothState) bool {
		return state.Adapter == ports.AdapterOff
	})
	if pending := len(radio.StateChanged()); pending > 1 {
		t.Fatalf("pending notifications: %d", pending)
	}
	drainChanged(radio.StateChanged())
}

// TestStateRedaction proves that a failed bus call does not leak the object
// path carried by the D-Bus error.
func TestStateRedaction(t *testing.T) {
	fake := newFakeBlueZ()
	fake.failObjects("org.freedesktop.DBus.Error.Failed")
	radio := newTestRadio(t, fake, Config{})

	if err := radio.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	state := radio.State()
	text := fmt.Sprintf("%+v", state)
	for _, secret := range []string{"/org/bluez", "hci0", "AA:BB", "fake hci"} {
		if strings.Contains(text, secret) {
			t.Fatalf("state %q contains %q", text, secret)
		}
	}
	if state.Detail != detailNoService {
		t.Fatalf("detail: %q", state.Detail)
	}
}

// TestStateIgnoresMalformedSignals keeps the state loop robust against
// truncated or foreign bus signals.
func TestStateIgnoresMalformedSignals(t *testing.T) {
	radio := NewWithBus(nil, Config{})
	t.Cleanup(func() { _ = radio.Close() })
	radio.mu.Lock()
	radio.started = true
	radio.mu.Unlock()
	adapter := Adapter{path: fakeAdapterPath("hci0"), powered: true}
	radio.setState(adapterState(true), adapter)
	drainChanged(radio.StateChanged())

	signals := []*dbus.Signal{
		nil,
		{Name: signalOwnerChanged},
		{Name: signalOwnerChanged, Body: []any{123}},
		{Name: signalInterfacesAdded},
		{Name: signalInterfacesAdded, Body: []any{"not a path", map[string]map[string]dbus.Variant{}}},
		{Name: signalInterfacesAdded, Body: []any{fakeAdapterPath("hci1"), "not interfaces"}},
		{Name: signalInterfacesRemoved},
		{Name: signalInterfacesRemoved, Body: []any{fakeAdapterPath("hci1"), "not a list"}},
		{Name: signalPropertiesChanged, Body: []any{ifaceAdapter, map[string]dbus.Variant{propPowered: dbus.MakeVariant(false)}}},
		{Name: signalPropertiesChanged, Path: fakeAdapterPath("hci1"), Body: []any{ifaceAdapter, map[string]dbus.Variant{propPowered: dbus.MakeVariant(false)}, []string{}}},
		{Name: signalPropertiesChanged, Path: adapter.path, Body: []any{"org.example.Other", map[string]dbus.Variant{propPowered: dbus.MakeVariant(false)}, []string{}}},
		{Name: signalPropertiesChanged, Path: adapter.path, Body: []any{ifaceAdapter, map[string]dbus.Variant{"Other": dbus.MakeVariant(true)}, []string{}}},
	}
	for _, signal := range signals {
		radio.handleSignal(signal)
	}
	if got := len(radio.reload); got != 0 {
		t.Fatalf("malformed signals scheduled %d reloads", got)
	}
	if state := radio.State(); state.Adapter != ports.AdapterOn || state.Detail != "" {
		t.Fatalf("state changed by malformed signals: %+v", state)
	}
}

// TestStatePowerAndReloadSignals checks the signals that update or reload the
// adapter state.
func TestStatePowerAndReloadSignals(t *testing.T) {
	radio := NewWithBus(nil, Config{})
	t.Cleanup(func() { _ = radio.Close() })
	radio.mu.Lock()
	radio.started = true
	radio.mu.Unlock()
	adapter := Adapter{path: fakeAdapterPath("hci0"), powered: true}
	radio.setState(adapterState(true), adapter)
	drainChanged(radio.StateChanged())
	drainReload := func() {
		for len(radio.reload) > 0 {
			<-radio.reload
		}
	}

	radio.handleSignal(&dbus.Signal{
		Path: adapter.path,
		Name: signalPropertiesChanged,
		Body: []any{ifaceAdapter, map[string]dbus.Variant{propPowered: dbus.MakeVariant(false)}, []string{}},
	})
	if state := radio.State(); state.Adapter != ports.AdapterOff || state.Detail != detailOff {
		t.Fatalf("state after the power off signal = %+v", state)
	}

	reloads := []*dbus.Signal{
		{Name: signalOwnerChanged, Body: []any{serviceName, "1", "2"}},
		{Name: signalInterfacesAdded, Body: []any{fakeAdapterPath("hci1"), map[string]map[string]dbus.Variant{ifaceGattManager: {}}}},
		{Name: signalInterfacesRemoved, Body: []any{fakeAdapterPath("hci1"), []string{ifaceAdvertisingManager}}},
		{Name: signalInterfacesRemoved, Path: adapter.path, Body: []any{adapter.path, []string{bluezDevice}}},
		{Path: adapter.path, Name: signalPropertiesChanged, Body: []any{ifaceAdapter, map[string]dbus.Variant{}, []string{propPowered}}},
		{Path: adapter.path, Name: signalPropertiesChanged, Body: []any{ifaceAdapter, map[string]dbus.Variant{propPowered: dbus.MakeVariant("off")}, []string{}}},
	}
	for _, signal := range reloads {
		drainReload()
		radio.handleSignal(signal)
		if got := len(radio.reload); got != 1 {
			t.Fatalf("signal %s scheduled %d reloads, want 1", signal.Name, got)
		}
	}
}
