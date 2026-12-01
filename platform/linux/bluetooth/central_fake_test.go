package bluetooth

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/google/uuid"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
)

// fakeCentral extends the shared fake BlueZ graph with the discovery, device
// and GATT objects of the central tests. It is a separate bus type because the
// common fake only answers the calls of the adapter state layer.
type fakeCentral struct {
	*fakeBlueZ

	mu          sync.Mutex
	discovery   bool
	filters     int
	filter      map[string]dbus.Variant
	failures    map[string]string
	devices     map[dbus.ObjectPath]*centralDevice
	adapterName string

	readDelay time.Duration
	reads     int
	readPeak  int
	completed int
}

// newFakeCentral returns an empty graph with the BlueZ owner.
func newFakeCentral() *fakeCentral {
	return &fakeCentral{
		fakeBlueZ:   newFakeBlueZ(),
		failures:    make(map[string]string),
		devices:     make(map[dbus.ObjectPath]*centralDevice),
		adapterName: "hci0",
	}
}

// Object returns the fake object at path.
func (f *fakeCentral) Object(_ string, path dbus.ObjectPath) Object {
	return &fakeCentralObject{bus: f, path: path}
}

// fail makes one method fail with the given D-Bus error name.
func (f *fakeCentral) fail(method, name string) {
	f.mu.Lock()
	f.failures[method] = name
	f.mu.Unlock()
}

// clearFailures removes every injected failure.
func (f *fakeCentral) clearFailures() {
	f.mu.Lock()
	f.failures = make(map[string]string)
	f.mu.Unlock()
}

// filtering returns the active discovery state and its filter.
func (f *fakeCentral) filtering() (bool, int, map[string]dbus.Variant) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.discovery, f.filters, f.filter
}

// readStats returns the number of completed reads and the peak concurrency.
func (f *fakeCentral) readStats() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.completed, f.readPeak
}

// call answers one method call of the central.
func (f *fakeCentral) call(ctx context.Context, path dbus.ObjectPath, method string, args []any) ([]any, error) {
	f.fakeBlueZ.mu.Lock()
	f.fakeBlueZ.calls = append(f.fakeBlueZ.calls, method)
	closed := f.fakeBlueZ.closed
	f.fakeBlueZ.mu.Unlock()
	if closed {
		return nil, dbus.NewError("org.freedesktop.DBus.Error.Disconnected", []any{"fake bus is closed"})
	}

	f.mu.Lock()
	failure := f.failures[method]
	f.mu.Unlock()
	if failure != "" {
		return nil, dbus.NewError(failure, []any{"fake central failure"})
	}

	switch method {
	case ifaceBus + ".NameHasOwner", ifaceObjectManager + ".GetManagedObjects":
		return f.fakeBlueZ.call(path, method, args)
	case ifaceProperties + ".Get":
		f.fakeBlueZ.mu.Lock()
		defer f.fakeBlueZ.mu.Unlock()
		return f.fakeBlueZ.getProperty(path, args)
	case ifaceAdapter + ".SetDiscoveryFilter":
		if !f.ownerStatus() {
			return nil, fakeServiceUnknown()
		}
		if !f.adapterExists(path) {
			return nil, fakeDoesNotExist()
		}
		filter, _ := args[0].(map[string]dbus.Variant)
		f.mu.Lock()
		f.filter = filter
		f.filters++
		f.mu.Unlock()
		return nil, nil
	case ifaceAdapter + ".StartDiscovery":
		if !f.ownerStatus() {
			return nil, fakeServiceUnknown()
		}
		if !f.adapterExists(path) {
			return nil, fakeDoesNotExist()
		}
		f.mu.Lock()
		f.discovery = true
		f.mu.Unlock()
		return nil, nil
	case ifaceAdapter + ".StopDiscovery":
		if !f.ownerStatus() {
			return nil, fakeServiceUnknown()
		}
		f.mu.Lock()
		f.discovery = false
		f.mu.Unlock()
		return nil, nil
	case bluezDevice + ".Connect":
		device := f.device(path)
		if device == nil {
			return nil, fakeDoesNotExist()
		}
		device.connect()
		return nil, nil
	case bluezDevice + ".Disconnect":
		device := f.device(path)
		if device == nil {
			return nil, fakeDoesNotExist()
		}
		device.setConnected(false)
		return nil, nil
	case bluezGattCharacteristic + ".ReadValue":
		return f.readValue(ctx, path)
	}
	return nil, dbus.NewError("org.freedesktop.DBus.Error.UnknownMethod", []any{"fake central: unknown method " + method})
}

// adapterExists reports whether the graph holds the adapter.
func (f *fakeCentral) adapterExists(path dbus.ObjectPath) bool {
	f.fakeBlueZ.mu.Lock()
	defer f.fakeBlueZ.mu.Unlock()
	_, ok := f.fakeBlueZ.objects[path][ifaceAdapter]
	return ok
}

// ownerStatus reports whether org.bluez owns its bus name.
func (f *fakeCentral) ownerStatus() bool {
	f.fakeBlueZ.mu.Lock()
	defer f.fakeBlueZ.mu.Unlock()
	return f.fakeBlueZ.owner
}

// device returns the device of a path.
func (f *fakeCentral) device(path dbus.ObjectPath) *centralDevice {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.devices[path]
}

// readValue answers GattCharacteristic1.ReadValue for one characteristic.
func (f *fakeCentral) readValue(ctx context.Context, path dbus.ObjectPath) ([]any, error) {
	device := f.deviceOfCharacteristic(path)
	if device == nil {
		return nil, fakeDoesNotExist()
	}
	if !device.isConnected() {
		return nil, dbus.NewError("org.bluez.Error.Failed", []any{"not connected"})
	}

	f.mu.Lock()
	f.reads++
	if f.reads > f.readPeak {
		f.readPeak = f.reads
	}
	delay := f.readDelay
	f.mu.Unlock()

	if delay > 0 && !fakeSleep(ctx, delay) {
		f.mu.Lock()
		f.reads--
		f.mu.Unlock()
		return nil, ctx.Err()
	}

	f.mu.Lock()
	f.reads--
	f.completed++
	f.mu.Unlock()

	f.fakeBlueZ.mu.Lock()
	props, ok := f.fakeBlueZ.objects[path][bluezGattCharacteristic]
	f.fakeBlueZ.mu.Unlock()
	if !ok {
		return nil, fakeDoesNotExist()
	}
	value, ok := props[bluezPropValue]
	if !ok {
		return nil, dbus.NewError("org.freedesktop.DBus.Error.UnknownProperty", []any{"no value"})
	}
	raw, _ := value.Value().([]byte)
	return []any{raw}, nil
}

// deviceOfCharacteristic returns the device that owns a characteristic.
func (f *fakeCentral) deviceOfCharacteristic(path dbus.ObjectPath) *centralDevice {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, device := range f.devices {
		for _, charPath := range device.chars {
			if charPath == path {
				return device
			}
		}
	}
	return nil
}

// addDevice adds a discovered device with the full Unison GATT service.
func (f *fakeCentral) addDevice(path dbus.ObjectPath, metadata []byte) *centralDevice {
	return f.addDeviceWithUUIDs(path, []string{corebt.ServiceUUID.String()}, metadata)
}

// addDeviceWithUUIDs adds a discovered device that advertises the given UUIDs.
func (f *fakeCentral) addDeviceWithUUIDs(path dbus.ObjectPath, uuids []string, metadata []byte) *centralDevice {
	device := &centralDevice{
		bus:         f,
		path:        path,
		service:     dbus.ObjectPath(string(path) + "/service0028"),
		uuids:       uuids,
		metadata:    metadata,
		autoResolve: true,
		chars:       make(map[uuid.UUID]dbus.ObjectPath),
	}
	for index, charUUID := range fakeCharacteristicUUIDs {
		device.chars[charUUID] = dbus.ObjectPath(fmt.Sprintf("%s/char%04x", device.service, 0x29+index))
	}
	f.mu.Lock()
	f.devices[path] = device
	f.mu.Unlock()
	device.publish()
	return device
}

// fakeCharacteristicUUIDs is the order of the characteristics of a fake service.
var fakeCharacteristicUUIDs = []uuid.UUID{
	corebt.MetadataUUID,
	corebt.UplinkUUID,
	corebt.DownlinkUUID,
	corebt.ControlUUID,
}

// centralDevice is one remote device of the fake graph.
type centralDevice struct {
	bus      *fakeCentral
	path     dbus.ObjectPath
	service  dbus.ObjectPath
	chars    map[uuid.UUID]dbus.ObjectPath
	uuids    []string
	metadata []byte

	connected   bool
	resolved    bool
	autoResolve bool
}

// connect answers Device1.Connect of the fake.
func (d *centralDevice) connect() {
	d.bus.fakeBlueZ.mu.Lock()
	auto := d.autoResolve
	d.bus.fakeBlueZ.mu.Unlock()
	d.setFlags(true, auto)
}

// setConnected changes the connection state and resolves the services of an
// automatic device.
func (d *centralDevice) setConnected(connected bool) {
	d.bus.fakeBlueZ.mu.Lock()
	auto := d.autoResolve
	d.bus.fakeBlueZ.mu.Unlock()
	d.setFlags(connected, connected && auto)
}

// setResolved changes the resolution state of a connected device.
func (d *centralDevice) setResolved(resolved bool) {
	d.setFlags(d.isConnected(), resolved)
}

// isConnected reports the connection state of the device.
func (d *centralDevice) isConnected() bool {
	d.bus.fakeBlueZ.mu.Lock()
	defer d.bus.fakeBlueZ.mu.Unlock()
	return d.connected
}

// setAutoResolve controls whether Connect resolves the services.
func (d *centralDevice) setAutoResolve(auto bool) {
	d.bus.fakeBlueZ.mu.Lock()
	d.autoResolve = auto
	d.bus.fakeBlueZ.mu.Unlock()
}

// setFlags writes the connection state and emits one property change.
func (d *centralDevice) setFlags(connected, resolved bool) {
	d.bus.fakeBlueZ.mu.Lock()
	d.connected = connected
	d.resolved = resolved
	props := d.bus.fakeBlueZ.objects[d.path][bluezDevice]
	if props != nil {
		props[bluezPropConnected] = dbus.MakeVariant(connected)
		props[bluezPropServicesResolved] = dbus.MakeVariant(resolved)
	}
	d.bus.fakeBlueZ.mu.Unlock()

	d.bus.emit(d.path, signalPropertiesChanged, []any{
		bluezDevice,
		map[string]dbus.Variant{
			bluezPropConnected:        dbus.MakeVariant(connected),
			bluezPropServicesResolved: dbus.MakeVariant(resolved),
		},
		[]string{},
	})
}

// setMetadata replaces the value of the metadata characteristic.
func (d *centralDevice) setMetadata(metadata []byte) {
	d.bus.fakeBlueZ.mu.Lock()
	d.metadata = metadata
	if props := d.bus.fakeBlueZ.objects[d.chars[corebt.MetadataUUID]][bluezGattCharacteristic]; props != nil {
		props[bluezPropValue] = dbus.MakeVariant(metadata)
	}
	d.bus.fakeBlueZ.mu.Unlock()
}

// setUUIDs replaces the advertised UUIDs of the device.
func (d *centralDevice) setUUIDs(uuids []string) {
	d.bus.fakeBlueZ.mu.Lock()
	d.uuids = uuids
	if props := d.bus.fakeBlueZ.objects[d.path][bluezDevice]; props != nil {
		props[bluezPropUUIDs] = dbus.MakeVariant(uuids)
	}
	d.bus.fakeBlueZ.mu.Unlock()

	d.bus.emit(d.path, signalPropertiesChanged, []any{
		bluezDevice,
		map[string]dbus.Variant{bluezPropUUIDs: dbus.MakeVariant(uuids)},
		[]string{},
	})
}

// setServiceUUID replaces the UUID of the GATT service.
func (d *centralDevice) setServiceUUID(name string) {
	d.bus.fakeBlueZ.mu.Lock()
	if props := d.bus.fakeBlueZ.objects[d.service][bluezGattService]; props != nil {
		props[bluezPropUUID] = dbus.MakeVariant(name)
	}
	d.bus.fakeBlueZ.mu.Unlock()
}

// dropCharacteristic removes one characteristic of the service.
func (d *centralDevice) dropCharacteristic(charUUID uuid.UUID) {
	charPath, ok := d.chars[charUUID]
	if !ok {
		return
	}
	d.bus.fakeBlueZ.mu.Lock()
	delete(d.chars, charUUID)
	delete(d.bus.fakeBlueZ.objects, charPath)
	if props := d.bus.fakeBlueZ.objects[d.service][bluezGattService]; props != nil {
		props[bluezPropCharacteristics] = dbus.MakeVariant(d.characteristicPaths())
	}
	d.bus.fakeBlueZ.mu.Unlock()

	d.bus.emit(charPath, signalInterfacesRemoved, []any{charPath, []string{bluezGattCharacteristic}})
}

// remove deletes the device and its service from the graph.
func (d *centralDevice) remove() {
	paths := append([]dbus.ObjectPath{d.path, d.service}, d.characteristicPaths()...)

	d.bus.fakeBlueZ.mu.Lock()
	for _, path := range paths {
		delete(d.bus.fakeBlueZ.objects, path)
	}
	d.bus.fakeBlueZ.mu.Unlock()

	d.bus.mu.Lock()
	delete(d.bus.devices, d.path)
	d.bus.mu.Unlock()

	d.bus.emit(d.path, signalInterfacesRemoved, []any{d.path, []string{bluezDevice}})
}

// publish writes the whole object tree of the device and announces it.
func (d *centralDevice) publish() {
	deviceProps := map[string]dbus.Variant{
		"Address":                 dbus.MakeVariant("AA:BB:CC:DD:EE:FF"),
		"AddressType":             dbus.MakeVariant("public"),
		"Alias":                   dbus.MakeVariant("fake central peer"),
		bluezPropAdapter:          dbus.MakeVariant(fakeAdapterPath(d.bus.adapterName)),
		bluezPropConnected:        dbus.MakeVariant(d.connected),
		bluezPropServicesResolved: dbus.MakeVariant(d.resolved),
		bluezPropUUIDs:            dbus.MakeVariant(append([]string(nil), d.uuids...)),
		"RSSI":                    dbus.MakeVariant(int16(-48)),
	}
	serviceProps := map[string]dbus.Variant{
		bluezPropUUID:            dbus.MakeVariant(corebt.ServiceUUID.String()),
		"Primary":                dbus.MakeVariant(true),
		bluezPropDevice:          dbus.MakeVariant(d.path),
		bluezPropCharacteristics: dbus.MakeVariant(d.characteristicPaths()),
	}

	d.bus.fakeBlueZ.mu.Lock()
	d.bus.fakeBlueZ.objects[d.path] = map[string]map[string]dbus.Variant{bluezDevice: deviceProps}
	d.bus.fakeBlueZ.objects[d.service] = map[string]map[string]dbus.Variant{bluezGattService: serviceProps}
	for charUUID, charPath := range d.chars {
		d.bus.fakeBlueZ.objects[charPath] = map[string]map[string]dbus.Variant{
			bluezGattCharacteristic: {
				bluezPropUUID:    dbus.MakeVariant(charUUID.String()),
				"Service":        dbus.MakeVariant(d.service),
				bluezPropValue:   dbus.MakeVariant(fakeCharacteristicValue(charUUID, d.metadata)),
				"Flags":          dbus.MakeVariant(fakeCharacteristicFlags(charUUID)),
				"Notifying":      dbus.MakeVariant(false),
				"Notifications":  dbus.MakeVariant(false),
				"WriteAcquired":  dbus.MakeVariant(false),
				"NotifyAcquired": dbus.MakeVariant(false),
			},
		}
	}
	announced := copyInterfaces(map[string]map[string]dbus.Variant{bluezDevice: deviceProps})
	d.bus.fakeBlueZ.mu.Unlock()

	d.bus.emit(d.path, signalInterfacesAdded, []any{d.path, announced})
}

// characteristicPaths returns the service paths in a stable order.
func (d *centralDevice) characteristicPaths() []dbus.ObjectPath {
	paths := make([]dbus.ObjectPath, 0, len(d.chars))
	for _, charUUID := range fakeCharacteristicUUIDs {
		if path, ok := d.chars[charUUID]; ok {
			paths = append(paths, path)
		}
	}
	return paths
}

// characteristicValue returns the initial value of one characteristic.
func fakeCharacteristicValue(charUUID uuid.UUID, metadata []byte) []byte {
	if charUUID == corebt.MetadataUUID {
		return metadata
	}
	return []byte{}
}

// characteristicFlags returns the flags of one characteristic.
func fakeCharacteristicFlags(charUUID uuid.UUID) []string {
	switch charUUID {
	case corebt.MetadataUUID:
		return []string{"read", "indicate"}
	case corebt.UplinkUUID:
		return []string{"write-without-response"}
	case corebt.DownlinkUUID:
		return []string{"notify"}
	default:
		return []string{"write", "indicate"}
	}
}

// fakeCentralObject is one remote object of the central fake.
type fakeCentralObject struct {
	bus  *fakeCentral
	path dbus.ObjectPath
}

// CallWithContext runs a method of the fake bus.
func (o *fakeCentralObject) CallWithContext(ctx context.Context, method string, _ dbus.Flags, args ...any) *dbus.Call {
	call := &dbus.Call{
		Path:   o.path,
		Method: method,
		Args:   args,
		Done:   make(chan *dbus.Call, 1),
	}
	if err := ctx.Err(); err != nil {
		call.Err = err
	} else {
		call.Body, call.Err = o.bus.call(ctx, o.path, method, args)
	}
	call.Done <- call
	close(call.Done)
	return call
}

// GetProperty returns a property of the fake object.
func (o *fakeCentralObject) GetProperty(name string) (dbus.Variant, error) {
	return o.bus.fakeBlueZ.property(o.path, name)
}

// fakeDevicePath returns the object path of a device with the given suffix.
func centralDevicePath(suffix string) dbus.ObjectPath {
	return dbus.ObjectPath("/org/bluez/hci0/dev_" + strings.ReplaceAll(suffix, ":", "_"))
}

// doesNotExist returns the BlueZ error of a missing object.
func fakeDoesNotExist() error {
	return dbus.NewError("org.bluez.Error.DoesNotExist", []any{"Object does not exist"})
}

// serviceUnknown returns the bus error of a missing BlueZ owner.
func fakeServiceUnknown() error {
	return dbus.NewError("org.freedesktop.DBus.Error.ServiceUnknown", []any{"org.bluez has no owner"})
}

// sleepContext waits for d while ctx is live.
func fakeSleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
