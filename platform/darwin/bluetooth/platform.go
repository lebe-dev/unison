//go:build !btspike

package bluetooth

import (
	"fmt"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/internal/platformbluetooth"
)

// Bridge status codes. They are the values of the C bridge header.
const (
	statusOK          = 0
	statusClosed      = -1
	statusTimeout     = -2
	statusBusy        = -3
	statusOff         = -4
	statusPermission  = -5
	statusUnsupported = -6
	statusLink        = -7
)

// Bridge radio states. They are the values of the C bridge header.
const (
	bridgeUnknown      = 0
	bridgeOff          = 1
	bridgeOn           = 2
	bridgeUnsupported  = 3
	bridgeUnauthorized = 4
	bridgeResetting    = 5
)

// statusError maps a bridge status to the error of the port.
func statusError(status int) error {
	switch status {
	case statusOK:
		return nil
	case statusClosed:
		return corebt.ErrClosed
	case statusTimeout:
		return platformbluetooth.ErrTimeout
	case statusBusy:
		return ports.ErrBluetoothBusy
	case statusOff:
		return ports.ErrBluetoothOff
	case statusPermission:
		return ports.ErrBluetoothPermission
	case statusUnsupported:
		return ports.ErrBluetoothUnsupported
	case statusLink:
		return corebt.ErrLinkLost
	default:
		return fmt.Errorf("darwin/bluetooth: radio status %d", status)
	}
}

// stateFromBridge combines the two manager states into the port state. The
// peripheral role is mandatory for the bearer, so an adapter that provides only
// one of the roles is not usable.
func stateFromBridge(central, peripheral int) ports.BluetoothState {
	switch {
	case central == bridgeUnsupported || peripheral == bridgeUnsupported:
		return ports.BluetoothState{Detail: "bluetooth is not supported"}
	case central == bridgeUnauthorized || peripheral == bridgeUnauthorized:
		return ports.BluetoothState{
			Supported:  true,
			Permission: ports.PermissionDenied,
			Detail:     "bluetooth permission is denied",
		}
	}
	state := ports.BluetoothState{Supported: true, Permission: ports.PermissionGranted}
	switch {
	case central == bridgeOn && peripheral == bridgeOn:
		state.Adapter = ports.AdapterOn
	case central == bridgeOff || peripheral == bridgeOff:
		state.Adapter = ports.AdapterOff
		state.Detail = "bluetooth is off"
	}
	return state
}
