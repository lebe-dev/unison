package bluetooth

import (
	"context"
	"sync"

	"github.com/godbus/dbus/v5"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
)

// peripheralAdvertisementType is the advertisement type of the peripheral.
const peripheralAdvertisementType = "peripheral"

// peripheralAdvertisement is the exported LEAdvertisement1 object. It carries
// the service UUID and the peripheral type only.
type peripheralAdvertisement struct {
	mu       sync.Mutex
	released bool
}

// properties returns the advertised properties.
func (a *peripheralAdvertisement) properties() map[string]dbus.Variant {
	return map[string]dbus.Variant{
		peripheralPropType:         dbus.MakeVariant(peripheralAdvertisementType),
		peripheralPropServiceUUIDs: dbus.MakeVariant([]string{corebt.ServiceUUID.String()}),
	}
}

// Release is called by BlueZ when the advertisement is removed.
func (a *peripheralAdvertisement) Release() *dbus.Error {
	a.mu.Lock()
	a.released = true
	a.mu.Unlock()
	return nil
}

// isReleased reports whether BlueZ released the advertisement.
func (a *peripheralAdvertisement) isReleased() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.released
}

// registerAdvertisement exports and registers the LE advertisement.
func (p *Peripheral) registerAdvertisement(ctx context.Context) error {
	advertisement := &peripheralAdvertisement{}
	properties := &peripheralProperties{iface: peripheralIfaceAdvertisement, get: advertisement.properties}
	if err := p.bus.ExportAll(properties, peripheralAdvertisementPath, ifaceProperties); err != nil {
		return peripheralDBusError(err)
	}
	if err := p.bus.ExportAll(advertisement, peripheralAdvertisementPath, peripheralIfaceAdvertisement); err != nil {
		p.unexportAdvertisement()
		return peripheralDBusError(err)
	}

	callCtx, cancel := context.WithTimeout(ctx, peripheralCallTimeout)
	defer cancel()
	err := p.bus.Object(serviceName, p.adapter).CallWithContext(
		callCtx, ifaceAdvertisingManager+".RegisterAdvertisement", 0,
		peripheralAdvertisementPath, map[string]dbus.Variant{}).Err
	if err != nil {
		p.unexportAdvertisement()
		return peripheralDBusError(err)
	}

	p.mu.Lock()
	p.advertisementRegistered = true
	p.mu.Unlock()
	return nil
}

// unregisterAdvertisement removes the registration and the exported object. A
// service that is gone is not an error.
func (p *Peripheral) unregisterAdvertisement() {
	p.mu.Lock()
	registered := p.advertisementRegistered
	p.advertisementRegistered = false
	p.mu.Unlock()

	if registered {
		ctx, cancel := context.WithTimeout(context.Background(), peripheralCallTimeout)
		_ = p.bus.Object(serviceName, p.adapter).CallWithContext(
			ctx, ifaceAdvertisingManager+".UnregisterAdvertisement", 0, peripheralAdvertisementPath).Err
		cancel()
	}
	p.unexportAdvertisement()
}

// unexportAdvertisement removes the advertisement object from the bus.
func (p *Peripheral) unexportAdvertisement() {
	if p.bus == nil {
		return
	}
	_ = p.bus.ExportAll(nil, peripheralAdvertisementPath, peripheralIfaceAdvertisement)
	_ = p.bus.ExportAll(nil, peripheralAdvertisementPath, ifaceProperties)
}
