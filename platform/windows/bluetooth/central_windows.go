//go:build windows && !btspike

package bluetooth

import (
	"context"
	"errors"
	"sync"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/platform/windows/bluetooth/winrt"
)

// Runtime class and slots of the local adapter.
const (
	centralClassAdapter = "Windows.Devices.Bluetooth.BluetoothAdapter"
	centralSlotDefault  = 8
	centralSlotAddress  = 7
)

// Interface identifiers of the local adapter.
var (
	iidCentralAdapterStatics = radioGUID("8b02fb6a-ac4c-4741-8661-8eab7d17ea9f")
	iidCentralAdapter        = radioGUID("7974f04c-5f7a-4a34-9225-a855f84b1a8b")
)

// winClientPlatform is the WinRT side of the central. It shares the runtime that the
// radio owns, so the radio must outlive the central.
type winClientPlatform struct {
	rt *winrt.Runtime

	localOnce sync.Once
	local     uint64
}

// newClientPlatform returns the Windows platform over the runtime of the radio.
func newClientPlatform(radio *Radio) (clientPlatform, error) {
	if radio == nil {
		return nil, ports.ErrBluetoothUnsupported
	}
	source, ok := radio.source.(*winSource)
	if !ok {
		return nil, ports.ErrBluetoothUnsupported
	}
	source.mu.Lock()
	rt, err := source.runtimeLocked()
	source.mu.Unlock()
	if err != nil {
		return nil, mapCentralError(err)
	}
	return &winClientPlatform{rt: rt}, nil
}

// LocalAddress returns the address of the local adapter. A missing adapter is
// reported as zero.
func (p *winClientPlatform) LocalAddress(ctx context.Context) (uint64, error) {
	p.localOnce.Do(func() {
		statics, err := p.rt.Activate(centralClassAdapter, iidCentralAdapterStatics)
		if err != nil {
			return
		}
		defer centralClose(statics)

		operation, err := centralCallObject(statics, centralSlotDefault, iidCentralAdapter)
		if err != nil {
			return
		}
		adapter, err := centralAwaitObject(ctx, operation, iidCentralAdapter)
		if err != nil {
			return
		}
		defer centralClose(adapter)

		value, err := centralUint64(adapter, centralSlotAddress)
		if err != nil {
			return
		}
		p.local = value
	})
	return p.local, nil
}

// Close releases nothing, because the radio owns the runtime.
func (p *winClientPlatform) Close() error { return nil }

// mapCentralError maps a WinRT failure to the central contract.
func mapCentralError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled):
		return err
	case errors.Is(err, context.DeadlineExceeded):
		return errConnectTimeout
	case errors.Is(err, winrt.ErrClosed):
		return errCentralClosed
	case errors.Is(err, winrt.ErrAccessDenied):
		return ports.ErrBluetoothPermission
	case errors.Is(err, winrt.ErrUnsupported), errors.Is(err, winrt.ErrClassNotFound):
		return ports.ErrBluetoothUnsupported
	case errors.Is(err, winrt.ErrNoInterface), errors.Is(err, winrt.ErrNotFound):
		return errServiceMissing
	default:
		return corebt.ErrLinkLost
	}
}
