//go:build !btspike && (!darwin || !cgo)

package bluetooth

import (
	"context"

	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/internal/platformbluetooth"
)

// unsupportedPlatform is the radio of a build without CoreBluetooth.
type unsupportedPlatform struct{}

// unsupportedPlatform implements the platform seam.
var _ platformbluetooth.Platform = unsupportedPlatform{}

// newPlatform returns the unsupported radio.
func newPlatform() platformbluetooth.Platform { return unsupportedPlatform{} }

// State reports a host without Bluetooth.
func (unsupportedPlatform) State() ports.BluetoothState {
	return ports.BluetoothState{Detail: "bluetooth is not supported"}
}

// Capability reports a host without Bluetooth.
func (unsupportedPlatform) Capability() ports.BluetoothState {
	return ports.BluetoothState{Detail: "bluetooth is not supported"}
}

// Open reports a host without Bluetooth.
func (unsupportedPlatform) Open(context.Context, platformbluetooth.Config) (platformbluetooth.Session, error) {
	return nil, ports.ErrBluetoothUnsupported
}
