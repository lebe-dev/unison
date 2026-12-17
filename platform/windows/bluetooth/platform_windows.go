//go:build windows && !btspike

package bluetooth

import (
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/platform/windows/bluetooth/winrt"
)

// radioRuntime returns the WinRT runtime that the radio owns, so the peripheral
// shares the apartment of the adapter and the central.
func radioRuntime(radio *Radio) (*winrt.Runtime, error) {
	if radio == nil {
		return nil, ports.ErrBluetoothUnsupported
	}
	source, ok := radio.source.(*winSource)
	if !ok {
		return nil, ports.ErrBluetoothUnsupported
	}
	source.mu.Lock()
	defer source.mu.Unlock()
	if source.closed {
		return nil, errRadioClosed
	}
	rt, err := source.runtimeLocked()
	if err != nil {
		return nil, mapRadioError(err)
	}
	return rt, nil
}
