//go:build !windows

package bluetooth

import (
	"context"

	"github.com/lebe-dev/unison/core/ports"
)

// unsupportedSource is the source of a host without WinRT.
type unsupportedSource struct{}

// unsupportedSource implements the platform source.
var _ source = unsupportedSource{}

// newSource returns a source that reports the platform as unsupported.
func newSource(Config) source { return unsupportedSource{} }

// Read reports that the platform has no Bluetooth radio.
func (unsupportedSource) Read(context.Context) (snapshot, error) {
	return snapshot{}, ports.ErrBluetoothUnsupported
}

// Watch reports that the platform has no Bluetooth radio.
func (unsupportedSource) Watch(context.Context, func()) (func(), error) {
	return nil, ports.ErrBluetoothUnsupported
}

// RequestAccess reports that the platform has no Bluetooth radio.
func (unsupportedSource) RequestAccess(context.Context) (Access, error) {
	return AccessUnknown, ports.ErrBluetoothUnsupported
}

// Close has nothing to release.
func (unsupportedSource) Close() error { return nil }
