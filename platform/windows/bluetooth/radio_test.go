package bluetooth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lebe-dev/unison/core/ports"
)

// TestRadioStateBeforeStart reads the platform without subscribing or asking
// for access.
func TestRadioStateBeforeStart(t *testing.T) {
	wantRoles := fullRoles()
	device, _ := newFakeDevice(&wantRoles, RadioStateOn)
	source := &fakeSource{devices: []Device{device}}
	radio := newTestRadio(t, source)

	state := radio.State()
	if !state.Supported || state.Adapter != ports.AdapterOn {
		t.Fatalf("state: %+v", state)
	}
	if got := radio.Roles(); got != wantRoles {
		t.Fatalf("roles: %+v", got)
	}
	reads, watches, requests, _, _ := source.stats()
	if reads != 2 || watches != 0 || requests != 0 {
		t.Fatalf("reads %d watches %d requests %d", reads, watches, requests)
	}
}

// TestRadioStartAndRoles starts the radio and checks the state and roles.
func TestRadioStartAndRoles(t *testing.T) {
	roles := fullRoles()
	device, _ := newFakeDevice(&roles, RadioStateOn)
	source := &fakeSource{devices: []Device{device}, access: AccessAllowed}
	radio := newTestRadio(t, source)

	if err := radio.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	state := radio.State()
	if !state.Supported || state.Adapter != ports.AdapterOn || state.Permission != ports.PermissionGranted {
		t.Fatalf("state: %+v", state)
	}
	if got := radio.Roles(); got != roles {
		t.Fatalf("roles: %+v", got)
	}
	_, watches, requests, _, _ := source.stats()
	if watches != 1 || requests != 1 {
		t.Fatalf("watches %d requests %d", watches, requests)
	}
}

// TestRadioStartRadioOff maps an off radio to the port error.
func TestRadioStartRadioOff(t *testing.T) {
	roles := fullRoles()
	device, _ := newFakeDevice(&roles, RadioStateOff)
	source := &fakeSource{devices: []Device{device}, access: AccessAllowed}
	radio := newTestRadio(t, source)

	err := radio.Start(context.Background())
	if !errors.Is(err, ports.ErrBluetoothOff) {
		t.Fatalf("start error = %v", err)
	}
	if state := radio.State(); state.Adapter != ports.AdapterOff {
		t.Fatalf("state: %+v", state)
	}
}

// TestRadioStartUnsupported maps a missing radio to the port error.
func TestRadioStartUnsupported(t *testing.T) {
	roles := fullRoles()
	device, _ := newFakeDevice(&roles)
	source := &fakeSource{devices: []Device{device}, access: AccessAllowed}
	radio := newTestRadio(t, source)

	err := radio.Start(context.Background())
	if !errors.Is(err, ports.ErrBluetoothUnsupported) {
		t.Fatalf("start error = %v", err)
	}
	if state := radio.Capability(); state.Supported {
		t.Fatalf("state: %+v", state)
	}
}

// TestRadioStartPermissionDenied maps both denial kinds to the port error.
func TestRadioStartPermissionDenied(t *testing.T) {
	for _, access := range []Access{AccessDeniedByUser, AccessDeniedBySystem} {
		t.Run(fmt.Sprintf("access-%d", access), func(t *testing.T) {
			roles := fullRoles()
			device, _ := newFakeDevice(&roles, RadioStateOn)
			source := &fakeSource{devices: []Device{device}, access: access}
			radio := newTestRadio(t, source)

			err := radio.Start(context.Background())
			if !errors.Is(err, ports.ErrBluetoothPermission) {
				t.Fatalf("start error = %v", err)
			}
			state := radio.State()
			if state.Permission != ports.PermissionDenied || state.Detail != detailPermission {
				t.Fatalf("state: %+v", state)
			}
		})
	}
}

// TestRadioStartAccessError returns a failed access request.
func TestRadioStartAccessError(t *testing.T) {
	roles := fullRoles()
	device, _ := newFakeDevice(&roles, RadioStateOn)
	source := &fakeSource{devices: []Device{device}, accessErr: ports.ErrBluetoothPermission}
	radio := newTestRadio(t, source)

	err := radio.Start(context.Background())
	if !errors.Is(err, ports.ErrBluetoothPermission) {
		t.Fatalf("start error = %v", err)
	}
}

// TestRadioStartWatchError returns a failed subscription.
func TestRadioStartWatchError(t *testing.T) {
	roles := fullRoles()
	device, _ := newFakeDevice(&roles, RadioStateOn)
	source := &fakeSource{devices: []Device{device}, watchErr: ports.ErrBluetoothUnsupported}
	radio := newTestRadio(t, source)

	err := radio.Start(context.Background())
	if !errors.Is(err, ports.ErrBluetoothUnsupported) {
		t.Fatalf("start error = %v", err)
	}
	_, watches, requests, _, _ := source.stats()
	if watches != 1 || requests != 0 {
		t.Fatalf("watches %d requests %d", watches, requests)
	}
}

// TestRadioStateChange follows a radio that turns off and on again.
func TestRadioStateChange(t *testing.T) {
	roles := fullRoles()
	device, _ := newFakeDevice(&roles, RadioStateOn)
	source := &fakeSource{devices: []Device{device}, access: AccessAllowed}
	radio := newTestRadio(t, source)

	if err := radio.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	drainSignal(radio.StateChanged())

	source.setRadioState(0, RadioStateOff)
	source.fire()
	state := waitRadioState(t, radio, func(state ports.BluetoothState) bool {
		return state.Adapter == ports.AdapterOff
	})
	if state.Detail != detailOff {
		t.Fatalf("detail: %q", state.Detail)
	}
	waitSignal(t, radio.StateChanged())

	source.setRadioState(0, RadioStateOn)
	source.fire()
	state = waitRadioState(t, radio, func(state ports.BluetoothState) bool {
		return state.Adapter == ports.AdapterOn
	})
	if state.Detail != "" {
		t.Fatalf("detail: %q", state.Detail)
	}
}

// TestRadioAdapterRemoval follows an adapter that disappears.
func TestRadioAdapterRemoval(t *testing.T) {
	roles := fullRoles()
	device, _ := newFakeDevice(&roles, RadioStateOn)
	source := &fakeSource{devices: []Device{device}, access: AccessAllowed}
	radio := newTestRadio(t, source)

	if err := radio.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	drainSignal(radio.StateChanged())

	source.setDevices()
	source.fire()
	state := waitRadioState(t, radio, func(state ports.BluetoothState) bool {
		return !state.Supported
	})
	if state.Detail != detailNoRadio {
		t.Fatalf("detail: %q", state.Detail)
	}
	if roles := radio.Roles(); roles != (Roles{}) {
		t.Fatalf("roles after removal: %+v", roles)
	}
}

// TestRadioStateChangedCoalesced floods notifications without reading them, so
// the platform callback must never block.
func TestRadioStateChangedCoalesced(t *testing.T) {
	roles := fullRoles()
	device, _ := newFakeDevice(&roles, RadioStateOn)
	source := &fakeSource{devices: []Device{device}, access: AccessAllowed}
	radio := newTestRadio(t, source)

	if err := radio.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	drainSignal(radio.StateChanged())

	done := make(chan struct{})
	go func() {
		for i := 0; i < 500; i++ {
			source.fire()
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("a notification blocked")
	}

	source.setRadioState(0, RadioStateOff)
	source.fire()
	waitRadioState(t, radio, func(state ports.BluetoothState) bool {
		return state.Adapter == ports.AdapterOff
	})
	if pending := len(radio.StateChanged()); pending > 1 {
		t.Fatalf("pending notifications: %d", pending)
	}
}

// TestRadioCloseStopsTheLoop proves that no callback reaches a closed radio.
func TestRadioCloseStopsTheLoop(t *testing.T) {
	roles := fullRoles()
	device, _ := newFakeDevice(&roles, RadioStateOn)
	source := &fakeSource{devices: []Device{device}, access: AccessAllowed}
	radio := newRadio(source)

	if err := radio.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := radio.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	_, _, _, closes, stops := source.stats()
	if closes != 1 || stops != 1 {
		t.Fatalf("closes %d stops %d", closes, stops)
	}
	readsBefore, _, _, _, _ := source.stats()

	source.fire()
	time.Sleep(20 * time.Millisecond)
	readsAfter, _, _, _, _ := source.stats()
	if readsAfter != readsBefore {
		t.Fatalf("reads after close: %d, before %d", readsAfter, readsBefore)
	}
	if state := radio.State(); !state.Supported || state.Adapter != ports.AdapterOn {
		t.Fatalf("closed state: %+v", state)
	}
}

// TestRadioRedaction proves that a native failure never reaches the state or
// the error text.
func TestRadioRedaction(t *testing.T) {
	source := &fakeSource{readErr: fmt.Errorf("AA:BB:CC:DD:EE:FF handle=0xdeadbeef: %w", errRadioWinRT)}
	radio := newTestRadio(t, source)

	state := radio.State()
	text := fmt.Sprintf("%+v", state)
	for _, secret := range []string{"AA:BB", "0xdeadbeef", "handle"} {
		if strings.Contains(text, secret) {
			t.Fatalf("state %q contains %q", text, secret)
		}
	}
	if state.Detail != detailFailure {
		t.Fatalf("detail: %q", state.Detail)
	}
}
