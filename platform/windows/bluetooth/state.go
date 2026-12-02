package bluetooth

import (
	"errors"

	"github.com/lebe-dev/unison/core/ports"
)

// Short details of an unavailable or degraded radio. They never carry an
// address, a device name, a handle or an adapter path.
const (
	detailUnsupported  = "bluetooth is not supported on this system"
	detailNoRadio      = "no bluetooth radio"
	detailNoAdapter    = "no bluetooth low energy adapter"
	detailNoLowEnergy  = "bluetooth low energy is not supported"
	detailOff          = "bluetooth is off"
	detailDisabled     = "bluetooth is disabled"
	detailPermission   = "bluetooth permission is denied"
	detailNoPeripheral = "the peripheral role is not available"
	detailFailure      = "the bluetooth radio did not answer"
)

// Errors of the radio layer.
var (
	// errRadioClosed reports a radio that was closed.
	errRadioClosed = errors.New("bluetooth: the radio is closed")
	// errRadioWinRT reports a Windows radio call that did not map to a port
	// error. Its text never carries a native value.
	errRadioWinRT = errors.New("bluetooth: a Windows radio call failed")
	// errRadioNoResult reports a radio call without a result.
	errRadioNoResult = errors.New("bluetooth: the radio call returned no result")
)

// stateFromSnapshot maps one plain read to the port state. The check order is
// fixed: hardware, then permission, then the radio, then the optional
// peripheral role.
func stateFromSnapshot(snapshot snapshot) ports.BluetoothState {
	if !snapshot.radio.present {
		return ports.BluetoothState{Detail: detailNoRadio}
	}
	if !snapshot.adapter.present {
		return ports.BluetoothState{Detail: detailNoAdapter}
	}
	if !snapshot.adapter.roles.LowEnergy {
		return ports.BluetoothState{Detail: detailNoLowEnergy}
	}

	state := ports.BluetoothState{
		Supported:  true,
		Permission: permissionFromAccess(snapshot.access),
	}
	switch snapshot.radio.state {
	case RadioStateOn:
		state.Adapter = ports.AdapterOn
	case RadioStateOff:
		state.Adapter = ports.AdapterOff
		state.Detail = detailOff
	case RadioStateDisabled:
		state.Adapter = ports.AdapterOff
		state.Detail = detailDisabled
	default:
		state.Adapter = ports.AdapterOff
		state.Detail = detailFailure
	}
	if state.Permission == ports.PermissionDenied {
		state.Detail = detailPermission
	} else if state.Adapter == ports.AdapterOn && !snapshot.adapter.roles.Peripheral {
		// The full symmetric bearer needs the peripheral role. A missing role
		// is a detail here, not an unsupported radio.
		state.Detail = detailNoPeripheral
	}
	return state
}

// permissionFromAccess maps the system access state to the port state.
func permissionFromAccess(access Access) ports.BluetoothPermission {
	switch access {
	case AccessAllowed:
		return ports.PermissionGranted
	case AccessDeniedByUser, AccessDeniedBySystem:
		return ports.PermissionDenied
	default:
		return ports.PermissionUnknown
	}
}

// stateFromError reports a failed read as a port state.
func stateFromError(err error) ports.BluetoothState {
	switch {
	case errors.Is(err, ports.ErrBluetoothUnsupported):
		return ports.BluetoothState{Detail: detailUnsupported}
	case errors.Is(err, ports.ErrBluetoothPermission):
		return ports.BluetoothState{
			Supported:  true,
			Permission: ports.PermissionDenied,
			Detail:     detailPermission,
		}
	default:
		return ports.BluetoothState{Supported: true, Detail: detailFailure}
	}
}

// availability reports why a state cannot serve a session.
func availability(state ports.BluetoothState) error {
	switch {
	case !state.Supported:
		return ports.ErrBluetoothUnsupported
	case state.Permission == ports.PermissionDenied:
		return ports.ErrBluetoothPermission
	case state.Adapter == ports.AdapterOff:
		return ports.ErrBluetoothOff
	default:
		return nil
	}
}
