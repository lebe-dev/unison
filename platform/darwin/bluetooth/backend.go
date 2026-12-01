//go:build !btspike

package bluetooth

import "github.com/lebe-dev/unison/internal/platformbluetooth"

// Backend is the Bluetooth backend over the CoreBluetooth radio of the process.
type Backend = platformbluetooth.Backend

// New returns a backend over the CoreBluetooth radio of the process.
func New() *Backend {
	return platformbluetooth.New(newPlatform())
}
