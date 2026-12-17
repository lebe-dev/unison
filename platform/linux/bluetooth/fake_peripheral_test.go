//go:build !windows

package bluetooth

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// fakeGATTBus wraps the private BlueZ graph with the export and emit calls of a
// bus connection. The wrapper keeps the common fake file untouched.
type fakeGATTBus struct {
	*fakeBlueZ

	mu      sync.Mutex
	exports map[fakeExportKey]any
	emitted []*dbus.Signal
	calls   []fakeManagerCall

	exportErr        string
	registerAppErr   string
	registerAdErr    string
	unregisterAppErr string
	unregisterAdErr  string
}

// fakeExportKey identifies one exported interface of one object.
type fakeExportKey struct {
	path  dbus.ObjectPath
	iface string
}

// fakeManagerCall is one GattManager1 or LEAdvertisingManager1 call.
type fakeManagerCall struct {
	method  string
	path    dbus.ObjectPath
	options map[string]dbus.Variant
}

// newFakeGATTBus returns a fake bus that serves local objects.
func newFakeGATTBus() *fakeGATTBus {
	return &fakeGATTBus{
		fakeBlueZ: newFakeBlueZ(),
		exports:   make(map[fakeExportKey]any),
	}
}

// ExportAll records or removes an exported interface. A nil object removes it.
func (f *fakeGATTBus) ExportAll(object any, path dbus.ObjectPath, iface string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.exportErr != "" {
		return dbus.NewError(f.exportErr, []any{"fake export failure"})
	}
	key := fakeExportKey{path: path, iface: iface}
	if object == nil {
		delete(f.exports, key)
		return nil
	}
	f.exports[key] = object
	return nil
}

// Emit records a signal of a local object.
func (f *fakeGATTBus) Emit(path dbus.ObjectPath, name string, values ...any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.emitted = append(f.emitted, &dbus.Signal{Path: path, Name: name, Body: values})
	return nil
}

// Object returns an object that answers the manager calls of the peripheral.
func (f *fakeGATTBus) Object(dest string, path dbus.ObjectPath) Object {
	return &fakeGATTManagerObject{bus: f, dest: dest, path: path}
}

// exported returns the object exported for one path and interface.
func (f *fakeGATTBus) exported(path dbus.ObjectPath, iface string) any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.exports[fakeExportKey{path: path, iface: iface}]
}

// exportCount returns the number of exported interfaces.
func (f *fakeGATTBus) exportCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.exports)
}

// managerCalls returns the recorded calls of one method.
func (f *fakeGATTBus) managerCalls(method string) []fakeManagerCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var found []fakeManagerCall
	for _, call := range f.calls {
		if call.method == method {
			found = append(found, call)
		}
	}
	return found
}

// managerCallOrder returns the indices of the first call of each method.
func (f *fakeGATTBus) managerCallOrder() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	order := make([]string, 0, len(f.calls))
	for _, call := range f.calls {
		order = append(order, call.method)
	}
	return order
}

// propertiesChanges returns the value changes emitted for one object.
func (f *fakeGATTBus) propertiesChanges(path dbus.ObjectPath) []map[string]dbus.Variant {
	f.mu.Lock()
	defer f.mu.Unlock()
	var changes []map[string]dbus.Variant
	for _, signal := range f.emitted {
		if signal.Name != signalPropertiesChanged || signal.Path != path || len(signal.Body) < 2 {
			continue
		}
		if iface, _ := signal.Body[0].(string); iface != peripheralIfaceCharacteristic {
			continue
		}
		if changed, ok := signal.Body[1].(map[string]dbus.Variant); ok {
			changes = append(changes, changed)
		}
	}
	return changes
}

// setManagerFailures makes the selected manager calls fail.
func (f *fakeGATTBus) setManagerFailures(registerApp, registerAd, unregisterApp, unregisterAd string) {
	f.mu.Lock()
	f.registerAppErr = registerApp
	f.registerAdErr = registerAd
	f.unregisterAppErr = unregisterApp
	f.unregisterAdErr = unregisterAd
	f.mu.Unlock()
}

// fakeGATTManagerObject answers the manager calls of the peripheral.
type fakeGATTManagerObject struct {
	bus  *fakeGATTBus
	dest string
	path dbus.ObjectPath
}

// GetProperty delegates to the common fake object.
func (o *fakeGATTManagerObject) GetProperty(name string) (dbus.Variant, error) {
	return o.bus.fakeBlueZ.Object(o.dest, o.path).GetProperty(name)
}

// CallWithContext records and answers the manager calls.
func (o *fakeGATTManagerObject) CallWithContext(ctx context.Context, method string, flags dbus.Flags, args ...any) *dbus.Call {
	if err := ctx.Err(); err != nil {
		return fakeGATTCall(o.path, method, args, nil, err)
	}
	switch method {
	case ifaceGattManager + ".RegisterApplication":
		return o.record(method, args, o.bus.registerAppErr)
	case ifaceGattManager + ".UnregisterApplication":
		return o.record(method, args, o.bus.unregisterAppErr)
	case ifaceAdvertisingManager + ".RegisterAdvertisement":
		return o.record(method, args, o.bus.registerAdErr)
	case ifaceAdvertisingManager + ".UnregisterAdvertisement":
		return o.record(method, args, o.bus.unregisterAdErr)
	}
	return o.bus.fakeBlueZ.Object(o.dest, o.path).CallWithContext(ctx, method, flags, args...)
}

// record stores one manager call and returns its reply.
func (o *fakeGATTManagerObject) record(method string, args []any, failure string) *dbus.Call {
	call := fakeManagerCall{method: method}
	if len(args) > 0 {
		call.path, _ = args[0].(dbus.ObjectPath)
	}
	if len(args) > 1 {
		call.options, _ = args[1].(map[string]dbus.Variant)
	}
	o.bus.mu.Lock()
	o.bus.calls = append(o.bus.calls, call)
	o.bus.mu.Unlock()

	if failure != "" {
		return fakeGATTCall(o.path, method, args, nil, dbus.NewError(failure, []any{"fake manager failure"}))
	}
	return fakeGATTCall(o.path, method, args, []any{}, nil)
}

// fakeGATTCall returns a completed call.
func fakeGATTCall(path dbus.ObjectPath, method string, args, body []any, err error) *dbus.Call {
	call := &dbus.Call{Path: path, Method: method, Args: args, Body: body, Err: err}
	call.Done = make(chan *dbus.Call, 1)
	call.Done <- call
	close(call.Done)
	return call
}

// newTestPeripheral returns a started peripheral over the fake bus.
func newTestPeripheral(t *testing.T, bus *fakeGATTBus, metadata []byte, advertise bool) *Peripheral {
	t.Helper()
	peripheral := NewPeripheral(bus, PeripheralConfig{
		Adapter:   fakeAdapterPath("hci0"),
		Metadata:  metadata,
		Advertise: advertise,
	})
	if err := peripheral.Start(context.Background()); err != nil {
		t.Fatalf("start peripheral: %v", err)
	}
	t.Cleanup(func() { _ = peripheral.Close() })
	return peripheral
}

// characteristicObject returns the exported characteristic object.
func characteristicObject(t *testing.T, bus *fakeGATTBus, kind PeripheralCharacteristic) *peripheralCharacteristicObject {
	t.Helper()
	object := bus.exported(kind.path(), peripheralIfaceCharacteristic)
	characteristic, ok := object.(*peripheralCharacteristicObject)
	if !ok {
		t.Fatalf("characteristic %d is not exported: %T", kind, object)
	}
	return characteristic
}

// managedObjects reads the application tree through the exported manager.
func testManagedObjects(t *testing.T, bus *fakeGATTBus) map[dbus.ObjectPath]map[string]map[string]dbus.Variant {
	t.Helper()
	object := bus.exported(peripheralRootPath, ifaceObjectManager)
	manager, ok := object.(*peripheralObjectManager)
	if !ok {
		t.Fatalf("object manager is not exported: %T", object)
	}
	objects, dbusErr := manager.GetManagedObjects()
	if dbusErr != nil {
		t.Fatalf("get managed objects: %v", dbusErr)
	}
	return objects
}

// testWriteMTU is the ATT MTU of one characteristic write.
const testWriteMTU uint16 = 67

// testWriteOptions returns the options of one characteristic write.
func testWriteOptions() map[string]dbus.Variant {
	return map[string]dbus.Variant{
		peripheralKeyOffset: dbus.MakeVariant(uint16(0)),
		peripheralKeyMTU:    dbus.MakeVariant(testWriteMTU),
		peripheralKeyDevice: dbus.MakeVariant(testDevicePath),
		peripheralKeyType:   dbus.MakeVariant(peripheralWriteCommand),
	}
}

// testReadOptions returns the options of one characteristic read.
func testReadOptions(offset uint16) map[string]dbus.Variant {
	return map[string]dbus.Variant{
		peripheralKeyOffset: dbus.MakeVariant(offset),
		peripheralKeyMTU:    dbus.MakeVariant(testWriteMTU),
		peripheralKeyDevice: dbus.MakeVariant(testDevicePath),
	}
}

// wantPeripheralError asserts the BlueZ error name of a call.
func wantPeripheralError(t *testing.T, err *dbus.Error, name string) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected %s, got nil", name)
	}
	if err.Name != name {
		t.Fatalf("expected %s, got %s", name, err.Name)
	}
}

// waitPeripheral waits until a condition holds.
func waitPeripheral(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("condition did not hold")
}
