//go:build !btspike && (!darwin || !cgo)

package bluetooth

import (
	"context"

	"github.com/lebe-dev/unison/core/ports"
)

// unsupportedPlatform is the radio of a build without CoreBluetooth.
type unsupportedPlatform struct{}

// newPlatform returns the unsupported radio.
func newPlatform() platform { return unsupportedPlatform{} }

// State reports a host without Bluetooth.
func (unsupportedPlatform) State() ports.BluetoothState {
	return ports.BluetoothState{Detail: "bluetooth is not supported"}
}

// Capability reports a host without Bluetooth.
func (unsupportedPlatform) Capability() ports.BluetoothState {
	return ports.BluetoothState{Detail: "bluetooth is not supported"}
}

// Open reports a host without Bluetooth.
func (unsupportedPlatform) Open(context.Context, platformConfig) (platformSession, error) {
	return nil, ports.ErrBluetoothUnsupported
}
