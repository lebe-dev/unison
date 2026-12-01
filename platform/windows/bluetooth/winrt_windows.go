//go:build windows

// Package bluetooth provides the Windows Bluetooth backend on the WinRT
// runtime of the winrt subpackage. The adapter, the GATT server and the GATT
// client build on that runtime, so the package builds on every host.
package bluetooth

import "github.com/lebe-dev/unison/platform/windows/bluetooth/winrt"

// NewWinRTRuntime starts the WinRT apartment that the Bluetooth bindings use.
// The caller owns the runtime, runs the adapter, the GATT server and the GATT
// client on it, and closes it on shutdown.
func NewWinRTRuntime() (*winrt.Runtime, error) {
	return winrt.New()
}
