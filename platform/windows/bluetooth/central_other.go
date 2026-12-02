//go:build !windows && !btspike

package bluetooth

import "github.com/lebe-dev/unison/core/ports"

// newPlatform reports that WinRT exists only on Windows.
func newPlatform(*Radio) (platform, error) {
	return nil, ports.ErrBluetoothUnsupported
}
