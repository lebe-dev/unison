//go:build !btspike

package bluetooth

import (
	"errors"
	"testing"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/internal/platformbluetooth"
)

func TestStatusErrorMapsBridgeCodes(t *testing.T) {
	tests := []struct {
		status int
		want   error
	}{
		{statusOK, nil},
		{statusClosed, corebt.ErrClosed},
		{statusTimeout, platformbluetooth.ErrTimeout},
		{statusBusy, ports.ErrBluetoothBusy},
		{statusOff, ports.ErrBluetoothOff},
		{statusPermission, ports.ErrBluetoothPermission},
		{statusUnsupported, ports.ErrBluetoothUnsupported},
		{statusLink, corebt.ErrLinkLost},
	}
	for _, test := range tests {
		err := statusError(test.status)
		if test.want == nil {
			if err != nil {
				t.Fatalf("status %d: %v", test.status, err)
			}
			continue
		}
		if !errors.Is(err, test.want) {
			t.Fatalf("status %d: got %v, want %v", test.status, err, test.want)
		}
	}
	if err := statusError(99); err == nil {
		t.Fatal("an unknown status must be an error")
	}
}

func TestStateFromBridge(t *testing.T) {
	tests := []struct {
		name       string
		central    int
		peripheral int
		want       ports.BluetoothState
	}{
		{
			name:       "both on",
			central:    bridgeOn,
			peripheral: bridgeOn,
			want:       ports.BluetoothState{Supported: true, Permission: ports.PermissionGranted, Adapter: ports.AdapterOn},
		},
		{
			name:       "adapter off",
			central:    bridgeOff,
			peripheral: bridgeOff,
			want:       ports.BluetoothState{Supported: true, Permission: ports.PermissionGranted, Adapter: ports.AdapterOff, Detail: "bluetooth is off"},
		},
		{
			name:       "one role off",
			central:    bridgeOn,
			peripheral: bridgeOff,
			want:       ports.BluetoothState{Supported: true, Permission: ports.PermissionGranted, Adapter: ports.AdapterOff, Detail: "bluetooth is off"},
		},
		{
			name:       "unsupported",
			central:    bridgeUnsupported,
			peripheral: bridgeUnsupported,
			want:       ports.BluetoothState{Detail: "bluetooth is not supported"},
		},
		{
			name:       "permission denied",
			central:    bridgeUnauthorized,
			peripheral: bridgeUnauthorized,
			want:       ports.BluetoothState{Supported: true, Permission: ports.PermissionDenied, Detail: "bluetooth permission is denied"},
		},
		{
			name:       "unknown",
			central:    bridgeUnknown,
			peripheral: bridgeUnknown,
			want:       ports.BluetoothState{Supported: true, Permission: ports.PermissionGranted},
		},
		{
			name:       "resetting",
			central:    bridgeResetting,
			peripheral: bridgeOn,
			want:       ports.BluetoothState{Supported: true, Permission: ports.PermissionGranted},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := stateFromBridge(test.central, test.peripheral)
			if got.Supported != test.want.Supported || got.Permission != test.want.Permission ||
				got.Adapter != test.want.Adapter || got.Detail != test.want.Detail {
				t.Fatalf("got %+v, want %+v", got, test.want)
			}
		})
	}
}
