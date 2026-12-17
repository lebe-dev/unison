//go:build !windows

package bluetooth

import (
	"context"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
	"github.com/google/uuid"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
)

// fakeBridge emulates the BlueZ daemon between the two roles of one process: a
// write of the central reaches the exported characteristic object of the local
// GATT application, and a notification of the application reaches the
// subscribing central.
//
// The graph of the shared fake serves the adapter state and the discovery, so a
// test drives the real central and the real peripheral through one bus.
type fakeBridge struct {
	*fakeCentral

	mu         sync.Mutex
	exports    map[fakeExportKey]any
	manager    []fakeManagerCall
	writePaths []dbus.ObjectPath
	control    [][]byte
	attMTU     uint16
	gate       chan struct{}
	acquires   map[dbus.ObjectPath]*fakeAcquire
	notifying  map[dbus.ObjectPath]bool

	acquireErr     map[string]string
	registerAppErr string
	registerAdErr  string
}

// fakeAcquire is one acquired characteristic of the emulated daemon. The local
// end belongs to the daemon, the other end was handed to the central.
type fakeAcquire struct {
	path  dbus.ObjectPath
	kind  PeripheralCharacteristic
	local *os.File
	write bool
}

// newFakeBridge returns an empty graph with the BlueZ owner.
func newFakeBridge() *fakeBridge {
	return &fakeBridge{
		fakeCentral: newFakeCentral(),
		exports:     make(map[fakeExportKey]any),
		acquires:    make(map[dbus.ObjectPath]*fakeAcquire),
		notifying:   make(map[dbus.ObjectPath]bool),
		acquireErr:  make(map[string]string),
		attMTU:      23,
	}
}

// setATT changes the ATT MTU of the emulated link.
func (f *fakeBridge) setATT(att uint16) {
	f.mu.Lock()
	f.attMTU = att
	f.mu.Unlock()
}

// failAcquire makes one acquisition method fail. An empty name clears it.
func (f *fakeBridge) failAcquire(method, name string) {
	f.mu.Lock()
	f.acquireErr[method] = name
	f.mu.Unlock()
}

// setRegisterFailures makes the GATT registration methods fail.
func (f *fakeBridge) setRegisterFailures(app, advertisement string) {
	f.mu.Lock()
	f.registerAppErr = app
	f.registerAdErr = advertisement
	f.mu.Unlock()
}

// setGate blocks every uplink write until the gate is closed. A nil gate
// disables the block.
func (f *fakeBridge) setGate(gate chan struct{}) {
	f.mu.Lock()
	f.gate = gate
	f.mu.Unlock()
}

// Object returns one object of the emulated bus.
func (f *fakeBridge) Object(dest string, path dbus.ObjectPath) Object {
	return &fakeBridgeObject{bus: f, dest: dest, path: path}
}

// ExportAll records or removes an interface of the local application.
func (f *fakeBridge) ExportAll(object any, path dbus.ObjectPath, iface string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := fakeExportKey{path: path, iface: iface}
	if object == nil {
		delete(f.exports, key)
		return nil
	}
	f.exports[key] = object
	return nil
}

// Emit delivers a value change of the local application to the central.
func (f *fakeBridge) Emit(path dbus.ObjectPath, name string, values ...any) error {
	if name != signalPropertiesChanged || len(values) < 2 {
		return nil
	}
	iface, _ := values[0].(string)
	changed, _ := values[1].(map[string]dbus.Variant)
	if iface != peripheralIfaceCharacteristic {
		return nil
	}
	variant, ok := changed[peripheralPropValue]
	if !ok {
		return nil
	}
	value, _ := variant.Value().([]byte)
	kind, ok := characteristicOfPath(path)
	if !ok || !kind.notifiable() {
		return nil
	}
	remotes := f.remoteCharacteristics(kind)
	if len(remotes) == 0 {
		return nil
	}

	for _, remote := range remotes {
		f.mu.Lock()
		acquire := f.acquires[remote]
		notifying := f.notifying[remote]
		f.mu.Unlock()
		switch {
		case acquire != nil:
			if !acquire.push(value) {
				f.dropAcquire(remote, kind)
			}
		case notifying:
			f.setRemoteValue(remote, value)
			f.emit(remote, signalPropertiesChanged, []any{
				peripheralIfaceCharacteristic,
				map[string]dbus.Variant{bluezPropValue: dbus.MakeVariant(value)},
				[]string{},
			})
		}
	}
	return nil
}

// exported returns the object exported for one path and interface.
func (f *fakeBridge) exported(path dbus.ObjectPath) any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.exports[fakeExportKey{path: path, iface: peripheralIfaceCharacteristic}]
}

// exportCount returns the number of exported interfaces.
func (f *fakeBridge) exportCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.exports)
}

// managerCalls returns the recorded GATT manager calls of one method.
func (f *fakeBridge) managerCalls(method string) []fakeManagerCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var found []fakeManagerCall
	for _, call := range f.manager {
		if call.method == method {
			found = append(found, call)
		}
	}
	return found
}

// writeLog returns the characteristics written by the central in order.
func (f *fakeBridge) writeLog() []dbus.ObjectPath {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]dbus.ObjectPath(nil), f.writePaths...)
}

// push queues one value on an acquired notify file without blocking the
// peripheral. A value the central did not read in time is dropped.
func (a *fakeAcquire) push(value []byte) bool {
	if a.write {
		return false
	}
	_ = a.local.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
	if _, err := a.local.Write(value); err != nil {
		return false
	}
	return true
}

// fakeBridgeObject is one object of the emulated bus.
type fakeBridgeObject struct {
	bus  *fakeBridge
	dest string
	path dbus.ObjectPath
}

// GetProperty returns one property of the fake object.
func (o *fakeBridgeObject) GetProperty(name string) (dbus.Variant, error) {
	return o.bus.property(o.path, name)
}

// CallWithContext runs one method of the emulated bus.
func (o *fakeBridgeObject) CallWithContext(ctx context.Context, method string, flags dbus.Flags, args ...any) *dbus.Call {
	switch method {
	case ifaceGattManager + ".RegisterApplication":
		return o.bus.managerCall(method, args, o.bus.registerAppErr)
	case ifaceGattManager + ".UnregisterApplication":
		return o.bus.managerCall(method, args, "")
	case ifaceAdvertisingManager + ".RegisterAdvertisement":
		return o.bus.managerCall(method, args, o.bus.registerAdErr)
	case ifaceAdvertisingManager + ".UnregisterAdvertisement":
		return o.bus.managerCall(method, args, "")
	}
	if call, handled := o.bus.characteristicCall(ctx, o.path, method, args); handled {
		return call
	}
	return o.bus.fakeCentral.Object(o.dest, o.path).CallWithContext(ctx, method, flags, args...)
}

// managerCall records one GATT manager call.
func (f *fakeBridge) managerCall(method string, args []any, failure string) *dbus.Call {
	call := fakeManagerCall{method: method}
	if len(args) > 0 {
		call.path, _ = args[0].(dbus.ObjectPath)
	}
	if len(args) > 1 {
		call.options, _ = args[1].(map[string]dbus.Variant)
	}
	f.mu.Lock()
	f.manager = append(f.manager, call)
	f.mu.Unlock()
	if failure != "" {
		return fakeGATTCall("", method, args, nil, dbus.NewError(failure, []any{"fake manager failure"}))
	}
	return fakeGATTCall("", method, args, []any{}, nil)
}

// characteristicCall answers one call on a remote characteristic.
func (f *fakeBridge) characteristicCall(ctx context.Context, path dbus.ObjectPath, method string, args []any) (*dbus.Call, bool) {
	device := f.deviceOfCharacteristic(path)
	if device == nil {
		return nil, false
	}
	kind, ok := characteristicKindOfDevice(device, path)
	if !ok {
		return nil, false
	}
	switch method {
	case gattMethodAcquireWrite, gattMethodAcquireNotify:
		return f.acquire(path, kind, device, method), true
	case gattMethodStartNotify:
		if !device.isConnected() {
			return fakeGATTCall(path, method, args, nil, fakeFailed()), true
		}
		f.mu.Lock()
		f.notifying[path] = true
		f.mu.Unlock()
		f.startLocalNotify(kind)
		return fakeGATTCall(path, method, args, []any{}, nil), true
	case gattMethodStopNotify:
		f.mu.Lock()
		f.notifying[path] = false
		f.mu.Unlock()
		f.stopLocalNotify(kind)
		return fakeGATTCall(path, method, args, []any{}, nil), true
	case gattMethodWriteValue:
		return f.writeValue(ctx, path, kind, device, args), true
	}
	return nil, false
}

// writeValue routes one write of the central to the local characteristic.
func (f *fakeBridge) writeValue(ctx context.Context, path dbus.ObjectPath, kind PeripheralCharacteristic, device *centralDevice, args []any) *dbus.Call {
	if !device.isConnected() {
		return fakeGATTCall(path, gattMethodWriteValue, args, nil, fakeFailed())
	}
	f.mu.Lock()
	_, acquired := f.acquires[path]
	f.mu.Unlock()
	if acquired {
		return fakeGATTCall(path, gattMethodWriteValue, args, nil,
			dbus.NewError("org.bluez.Error.InProgress", []any{"the characteristic is acquired"}))
	}

	value, _ := args[0].([]byte)
	writeType := gattWriteCommand
	if len(args) > 1 {
		if options, ok := args[1].(map[string]dbus.Variant); ok {
			if variant, ok := options[gattKeyType]; ok {
				if text, _ := variant.Value().(string); text != "" {
					writeType = text
				}
			}
		}
	}

	f.mu.Lock()
	f.writePaths = append(f.writePaths, path)
	gate := f.gate
	f.mu.Unlock()
	if gate != nil && kind == PeripheralUplink {
		select {
		case <-gate:
		case <-ctx.Done():
			return fakeGATTCall(path, gattMethodWriteValue, args, nil, ctx.Err())
		}
	}
	if err := f.routeWrite(kind, device.path, value, writeType); err != nil {
		return fakeGATTCall(path, gattMethodWriteValue, args, nil, err)
	}
	return fakeGATTCall(path, gattMethodWriteValue, args, []any{}, nil)
}

// acquire takes one characteristic over a socket pair, like BlueZ does.
func (f *fakeBridge) acquire(path dbus.ObjectPath, kind PeripheralCharacteristic, device *centralDevice, method string) *dbus.Call {
	f.mu.Lock()
	failure := f.acquireErr[method]
	att := f.attMTU
	f.mu.Unlock()
	if failure != "" {
		return fakeGATTCall(path, method, nil, nil, dbus.NewError(failure, []any{"fake acquisition failure"}))
	}
	if !device.isConnected() {
		return fakeGATTCall(path, method, nil, nil, fakeFailed())
	}
	pair, err := acquirePair()
	if err != nil {
		return fakeGATTCall(path, method, nil, nil, fakeFailed())
	}
	local := os.NewFile(uintptr(pair[0]), "fake-bluez-acquire")
	acquire := &fakeAcquire{path: path, kind: kind, local: local, write: method == gattMethodAcquireWrite}

	f.mu.Lock()
	previous := f.acquires[path]
	f.acquires[path] = acquire
	if method == gattMethodAcquireNotify {
		f.notifying[path] = true
	}
	f.mu.Unlock()
	if previous != nil {
		_ = previous.local.Close()
	}
	if acquire.write {
		go f.routeAcquired(acquire, device.path)
	} else {
		f.startLocalNotify(kind)
	}
	return fakeGATTCall(path, method, nil, []any{dbus.UnixFD(pair[1]), att}, nil)
}

// routeAcquired turns the messages of an acquired uplink into writes.
func (f *fakeBridge) routeAcquired(acquire *fakeAcquire, device dbus.ObjectPath) {
	buf := make([]byte, corebt.MaxMTU)
	for {
		n, err := acquire.local.Read(buf)
		if err != nil {
			return
		}
		if n == 0 {
			continue
		}
		value := append([]byte(nil), buf[:n]...)
		_ = f.routeWrite(acquire.kind, device, value, gattWriteCommand)
	}
}

// routeWrite calls the exported characteristic of the local application.
func (f *fakeBridge) routeWrite(kind PeripheralCharacteristic, device dbus.ObjectPath, value []byte, writeType string) error {
	object, ok := f.exported(kind.path()).(*peripheralCharacteristicObject)
	if !ok {
		return dbus.NewError("org.bluez.Error.DoesNotExist", []any{"the characteristic is not exported"})
	}
	f.mu.Lock()
	att := f.attMTU
	if kind == PeripheralControl {
		f.control = append(f.control, append([]byte(nil), value...))
	}
	f.mu.Unlock()
	dbusErr := object.WriteValue(value, map[string]dbus.Variant{
		peripheralKeyOffset: dbus.MakeVariant(uint16(0)),
		peripheralKeyMTU:    dbus.MakeVariant(att),
		peripheralKeyDevice: dbus.MakeVariant(device),
		peripheralKeyType:   dbus.MakeVariant(writeType),
	})
	if dbusErr != nil {
		return dbusErr
	}
	return nil
}

// startLocalNotify subscribes the local characteristic like BlueZ does for a
// subscribing central.
func (f *fakeBridge) startLocalNotify(kind PeripheralCharacteristic) {
	if object, ok := f.exported(kind.path()).(*peripheralCharacteristicObject); ok {
		_ = object.StartNotify()
	}
}

// stopLocalNotify ends the subscription of the local characteristic.
func (f *fakeBridge) stopLocalNotify(kind PeripheralCharacteristic) {
	if object, ok := f.exported(kind.path()).(*peripheralCharacteristicObject); ok {
		_ = object.StopNotify()
	}
}

// dropAcquire releases an acquisition the central stopped reading.
func (f *fakeBridge) dropAcquire(path dbus.ObjectPath, kind PeripheralCharacteristic) {
	f.mu.Lock()
	acquire := f.acquires[path]
	delete(f.acquires, path)
	f.notifying[path] = false
	f.mu.Unlock()
	if acquire != nil {
		_ = acquire.local.Close()
	}
	f.stopLocalNotify(kind)
}

// remoteCharacteristics returns the characteristics of every connected device.
func (f *fakeBridge) remoteCharacteristics(kind PeripheralCharacteristic) []dbus.ObjectPath {
	charUUID, ok := characteristicUUID(kind)
	if !ok {
		return nil
	}
	f.fakeCentral.mu.Lock()
	devices := make([]*centralDevice, 0, len(f.devices))
	for _, device := range f.devices {
		devices = append(devices, device)
	}
	f.fakeCentral.mu.Unlock()

	remotes := make([]dbus.ObjectPath, 0, len(devices))
	for _, device := range devices {
		if !device.isConnected() {
			continue
		}
		if path, ok := device.chars[charUUID]; ok {
			remotes = append(remotes, path)
		}
	}
	return remotes
}

// setRemoteValue stores the value of a remote characteristic.
func (f *fakeBridge) setRemoteValue(path dbus.ObjectPath, value []byte) {
	f.fakeBlueZ.mu.Lock()
	if props := f.objects[path][bluezGattCharacteristic]; props != nil {
		props[bluezPropValue] = dbus.MakeVariant(value)
	}
	f.fakeBlueZ.mu.Unlock()
}

// characteristicOfPath returns the characteristic of a local object path.
func characteristicOfPath(path dbus.ObjectPath) (PeripheralCharacteristic, bool) {
	for _, kind := range peripheralCharacteristics {
		if kind.path() == path {
			return kind, true
		}
	}
	return 0, false
}

// characteristicUUID returns the UUID of one characteristic.
func characteristicUUID(kind PeripheralCharacteristic) (uuid.UUID, bool) {
	switch kind {
	case PeripheralMetadata:
		return corebt.MetadataUUID, true
	case PeripheralUplink:
		return corebt.UplinkUUID, true
	case PeripheralDownlink:
		return corebt.DownlinkUUID, true
	case PeripheralControl:
		return corebt.ControlUUID, true
	default:
		return uuid.UUID{}, false
	}
}

// characteristicKindOfDevice returns the characteristic of one device path.
func characteristicKindOfDevice(device *centralDevice, path dbus.ObjectPath) (PeripheralCharacteristic, bool) {
	for charUUID, charPath := range device.chars {
		if charPath != path {
			continue
		}
		for _, kind := range peripheralCharacteristics {
			if value, ok := characteristicUUID(kind); ok && value == charUUID {
				return kind, true
			}
		}
	}
	return 0, false
}

// fakeFailed returns the generic BlueZ failure.
func fakeFailed() error {
	return dbus.NewError("org.bluez.Error.Failed", []any{"fake operation failed"})
}

// acquirePair returns a connected pair of message oriented sockets. BlueZ uses
// a sequenced packet socket; hosts that refuse it use a datagram pair, which
// keeps the message boundaries of every write.
func acquirePair() ([2]int, error) {
	pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_SEQPACKET, 0)
	if err == nil {
		return pair, nil
	}
	return syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_DGRAM, 0)
}
