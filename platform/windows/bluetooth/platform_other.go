//go:build !windows && !btspike

package bluetooth

import (
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/platform/windows/bluetooth/winrt"
)

// radioRuntime reports that WinRT exists only on Windows.
func radioRuntime(*Radio) (*winrt.Runtime, error) {
	return nil, ports.ErrBluetoothUnsupported
}
