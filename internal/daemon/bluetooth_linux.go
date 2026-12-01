//go:build linux

package daemon

import (
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/platform/linux/bluetooth"
)

// NewBluetooth returns the BlueZ backend of the daemon. The backend opens the
// system bus on first use and reports an unsupported radio when BlueZ, an
// adapter or the access permission is missing, so the daemon always starts and
// the Bluetooth path stays off.
func NewBluetooth() ports.Bluetooth {
	return bluetooth.NewBackend(bluetooth.Config{})
}
