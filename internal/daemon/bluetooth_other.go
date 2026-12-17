//go:build !darwin && !windows && !linux

package daemon

import "github.com/lebe-dev/unison/core/ports"

// NewBluetooth returns no radio on this platform.
func NewBluetooth() ports.Bluetooth {
	return nil
}
