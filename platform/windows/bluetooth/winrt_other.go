//go:build !windows

// Package bluetooth provides the Windows Bluetooth backend on the WinRT
// runtime of the winrt subpackage. The adapter, the GATT server and the GATT
// client build on that runtime, so the package builds on every host.
package bluetooth

import "github.com/lebe-dev/unison/platform/windows/bluetooth/winrt"

// NewWinRTRuntime reports ErrUnsupported, because WinRT exists only on
// Windows. The package still builds, so the tests of another host cover the
// binding layer and the adapter code above it.
func NewWinRTRuntime() (*winrt.Runtime, error) {
	return nil, winrt.ErrUnsupported
}
