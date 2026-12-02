//go:build !btspike

package bluetooth

import (
	"log/slog"
	"sync"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/internal/platformbluetooth"
)

// Backend is the Windows Bluetooth backend. It owns one radio and implements
// the port, the capability and the state notifier over the shared lifecycle.
type Backend struct {
	*platformbluetooth.Backend
	radio     *Radio
	platform  *windowsPlatform
	closeOnce sync.Once
}

// Interfaces provided by the backend.
var (
	_ ports.Bluetooth              = (*Backend)(nil)
	_ ports.BluetoothCapability    = (*Backend)(nil)
	_ ports.BluetoothStateNotifier = (*Backend)(nil)
	_ corebt.Reporter              = (*Backend)(nil)
)

// NewBackend returns the Windows backend of the process. The radio starts its
// WinRT runtime on first use.
func NewBackend(cfg Config) *Backend { return newBackend(New(cfg)) }

// newBackend wraps one radio in the shared backend.
func newBackend(radio *Radio) *Backend {
	platform := newWindowsPlatform(radio)
	return &Backend{
		Backend:  platformbluetooth.New(platform),
		radio:    radio,
		platform: platform,
	}
}

// SetLogger sets the logger of the backend, the radio sessions and the central.
func (b *Backend) SetLogger(log *slog.Logger) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	b.Backend.SetLogger(log)
	b.platform.setLogger(log)
}

// StateChanged returns the channel of the radio state changes.
func (b *Backend) StateChanged() <-chan struct{} { return b.radio.StateChanged() }

// Close stops the session and releases the radio and its subscriptions. A
// closed backend cannot start again.
func (b *Backend) Close() error {
	b.closeOnce.Do(func() {
		_ = b.Stop()
		_ = b.radio.Close()
	})
	return nil
}
