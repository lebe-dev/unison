//go:build !windows && !btspike

package bluetooth

import "github.com/lebe-dev/unison/core/ports"

// newClientPlatform reports that WinRT exists only on Windows.
func newClientPlatform(*Radio) (clientPlatform, error) {
	return nil, ports.ErrBluetoothUnsupported
}
