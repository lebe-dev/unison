//go:build windows

package daemon

import "github.com/lebe-dev/unison/core/ports"

// NewBluetooth returns no radio on this platform. The Windows backend is not
// wired yet, so the Bluetooth path stays off.
func NewBluetooth() ports.Bluetooth {
	return nil
}
