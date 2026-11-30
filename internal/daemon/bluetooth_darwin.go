//go:build darwin

package daemon

import (
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/platform/darwin/bluetooth"
)

// NewBluetooth returns the CoreBluetooth backend of the daemon. The backend
// reports an unsupported radio when the build has no cgo, so the daemon always
// starts and the Bluetooth path stays off.
func NewBluetooth() ports.Bluetooth {
	return bluetooth.New()
}
