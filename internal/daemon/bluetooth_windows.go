//go:build windows

package daemon

import (
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/platform/windows/bluetooth"
)

// NewBluetooth returns the WinRT backend of the daemon. The backend starts its
// runtime on first use and reports a missing radio as a state, so the daemon
// always starts and the Bluetooth path stays off.
func NewBluetooth() ports.Bluetooth {
	return bluetooth.NewBackend(bluetooth.Config{})
}
