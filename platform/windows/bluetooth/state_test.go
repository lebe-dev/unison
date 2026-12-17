package bluetooth

import (
	"fmt"
	"strings"
	"testing"

	"github.com/lebe-dev/unison/core/ports"
)

// TestStateMapping checks the port state of every radio situation.
func TestStateMapping(t *testing.T) {
	full := fullRoles()
	noPeripheral := Roles{LowEnergy: true, Central: true}
	tests := []struct {
		name string
		snap snapshot
		want ports.BluetoothState
	}{
		{
			name: "no radio",
			snap: snapshot{adapter: adapterInfo{present: true, roles: full}},
			want: ports.BluetoothState{Detail: detailNoRadio},
		},
		{
			name: "no adapter",
			snap: snapshot{radio: radioInfo{present: true, state: RadioStateOn}},
			want: ports.BluetoothState{Detail: detailNoAdapter},
		},
		{
			name: "no low energy",
			snap: snapshot{
				adapter: adapterInfo{present: true, roles: rolesWithoutLowEnergy()},
				radio:   radioInfo{present: true, state: RadioStateOn},
			},
			want: ports.BluetoothState{Detail: detailNoLowEnergy},
		},
		{
			name: "radio off",
			snap: snapshot{
				adapter: adapterInfo{present: true, roles: full},
				radio:   radioInfo{present: true, state: RadioStateOff},
				access:  AccessAllowed,
			},
			want: ports.BluetoothState{
				Supported:  true,
				Permission: ports.PermissionGranted,
				Adapter:    ports.AdapterOff,
				Detail:     detailOff,
			},
		},
		{
			name: "radio disabled",
			snap: snapshot{
				adapter: adapterInfo{present: true, roles: full},
				radio:   radioInfo{present: true, state: RadioStateDisabled},
				access:  AccessAllowed,
			},
			want: ports.BluetoothState{
				Supported:  true,
				Permission: ports.PermissionGranted,
				Adapter:    ports.AdapterOff,
				Detail:     detailDisabled,
			},
		},
		{
			name: "radio on",
			snap: snapshot{
				adapter: adapterInfo{present: true, roles: full},
				radio:   radioInfo{present: true, state: RadioStateOn},
				access:  AccessAllowed,
			},
			want: ports.BluetoothState{
				Supported:  true,
				Permission: ports.PermissionGranted,
				Adapter:    ports.AdapterOn,
			},
		},
		{
			name: "radio on with unknown access",
			snap: snapshot{
				adapter: adapterInfo{present: true, roles: full},
				radio:   radioInfo{present: true, state: RadioStateOn},
			},
			want: ports.BluetoothState{
				Supported:  true,
				Permission: ports.PermissionUnknown,
				Adapter:    ports.AdapterOn,
			},
		},
		{
			name: "missing peripheral role",
			snap: snapshot{
				adapter: adapterInfo{present: true, roles: noPeripheral},
				radio:   radioInfo{present: true, state: RadioStateOn},
				access:  AccessAllowed,
			},
			want: ports.BluetoothState{
				Supported:  true,
				Permission: ports.PermissionGranted,
				Adapter:    ports.AdapterOn,
				Detail:     detailNoPeripheral,
			},
		},
		{
			name: "denied by user",
			snap: snapshot{
				adapter: adapterInfo{present: true, roles: full},
				radio:   radioInfo{present: true, state: RadioStateOn},
				access:  AccessDeniedByUser,
			},
			want: ports.BluetoothState{
				Supported:  true,
				Permission: ports.PermissionDenied,
				Adapter:    ports.AdapterOn,
				Detail:     detailPermission,
			},
		},
		{
			name: "denied by system",
			snap: snapshot{
				adapter: adapterInfo{present: true, roles: full},
				radio:   radioInfo{present: true, state: RadioStateOn},
				access:  AccessDeniedBySystem,
			},
			want: ports.BluetoothState{
				Supported:  true,
				Permission: ports.PermissionDenied,
				Adapter:    ports.AdapterOn,
				Detail:     detailPermission,
			},
		},
		{
			name: "permission denied while the radio is off",
			snap: snapshot{
				adapter: adapterInfo{present: true, roles: full},
				radio:   radioInfo{present: true, state: RadioStateOff},
				access:  AccessDeniedByUser,
			},
			want: ports.BluetoothState{
				Supported:  true,
				Permission: ports.PermissionDenied,
				Adapter:    ports.AdapterOff,
				Detail:     detailPermission,
			},
		},
		{
			name: "unknown radio state",
			snap: snapshot{
				adapter: adapterInfo{present: true, roles: full},
				radio:   radioInfo{present: true, state: RadioStateUnknown},
				access:  AccessAllowed,
			},
			want: ports.BluetoothState{
				Supported:  true,
				Permission: ports.PermissionGranted,
				Adapter:    ports.AdapterOff,
				Detail:     detailFailure,
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := stateFromSnapshot(test.snap)
			if got != test.want {
				t.Fatalf("state:\n got %+v\nwant %+v", got, test.want)
			}
		})
	}
}

// TestStateFromError checks the port state of a failed read.
func TestStateFromError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want ports.BluetoothState
	}{
		{
			name: "unsupported",
			err:  ports.ErrBluetoothUnsupported,
			want: ports.BluetoothState{Detail: detailUnsupported},
		},
		{
			name: "permission",
			err:  ports.ErrBluetoothPermission,
			want: ports.BluetoothState{
				Supported:  true,
				Permission: ports.PermissionDenied,
				Detail:     detailPermission,
			},
		},
		{
			name: "unknown",
			err:  errRadioWinRT,
			want: ports.BluetoothState{Supported: true, Detail: detailFailure},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := stateFromError(test.err); got != test.want {
				t.Fatalf("state:\n got %+v\nwant %+v", got, test.want)
			}
		})
	}
}

// TestStateRedaction proves that a native failure and the state detail never
// carry an address, a device name, a handle or an adapter path.
func TestStateRedaction(t *testing.T) {
	secrets := []string{"AA:BB:CC:DD:EE:FF", "BluetoothDeviceId", "device name", "0xdeadbeef", "/device/path"}
	native := fmt.Errorf("AA:BB:CC:DD:EE:FF BluetoothDeviceId device name 0xdeadbeef /device/path: %w", errRadioWinRT)

	state := stateFromError(native)
	text := fmt.Sprintf("%+v", state)
	for _, secret := range secrets {
		if strings.Contains(text, secret) {
			t.Fatalf("state %q contains %q", text, secret)
		}
	}
	if state.Detail != detailFailure {
		t.Fatalf("detail: %q", state.Detail)
	}
}

// rolesWithoutLowEnergy returns an adapter without Bluetooth Low Energy.
func rolesWithoutLowEnergy() Roles {
	return Roles{Central: true, Peripheral: true}
}
