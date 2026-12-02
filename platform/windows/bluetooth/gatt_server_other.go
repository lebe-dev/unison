//go:build !windows && !btspike

package bluetooth

import (
	"context"

	"github.com/lebe-dev/unison/platform/windows/bluetooth/winrt"
)

// unsupportedPlatform is the GATT server of a host without WinRT.
type unsupportedPlatform struct{}

// newServerPlatform returns the unsupported platform.
func newServerPlatform(*winrt.Runtime) serverPlatform { return unsupportedPlatform{} }

// Start reports ErrUnsupported.
func (unsupportedPlatform) Start(context.Context, serviceModel, serverEvents) error {
	return winrt.ErrUnsupported
}

// Notify reports ErrUnsupported.
func (unsupportedPlatform) Notify(clientRef, Characteristic, []byte, func(error)) error {
	return winrt.ErrUnsupported
}

// StartAdvertising reports ErrUnsupported.
func (unsupportedPlatform) StartAdvertising(context.Context, advertisementMode) error {
	return winrt.ErrUnsupported
}

// StopAdvertising has nothing to stop.
func (unsupportedPlatform) StopAdvertising() error { return nil }

// AdvertisementStatus reports a stopped advertisement.
func (unsupportedPlatform) AdvertisementStatus() advertisementStatus {
	return advertisementStopped
}

// AdvertisementChanged returns no channel.
func (unsupportedPlatform) AdvertisementChanged() <-chan struct{} { return nil }

// Close has nothing to release.
func (unsupportedPlatform) Close() error { return nil }
