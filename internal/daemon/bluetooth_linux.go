//go:build linux

package daemon

import (
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/platform/linux/bluetooth"
)

// NewBluetooth returns the BlueZ backend of the daemon. The backend opens the
// system bus on first use and reports the missing piece as a radio state, so
// the daemon always starts and the Bluetooth path stays off.
func NewBluetooth() ports.Bluetooth {
	return bluetooth.NewBackend(bluetooth.Config{})
}
