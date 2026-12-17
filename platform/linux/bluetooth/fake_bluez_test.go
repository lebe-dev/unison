//go:build !windows

package bluetooth

import (
	"context"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/lebe-dev/unison/core/ports"
)

// fakeBlueZ is a private BlueZ object graph shared by the bus, adapter and
// state tests.
type fakeBlueZ struct {
	mu sync.Mutex

	owner   bool
	objects map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	signals []chan<- *dbus.Signal
	matches []string
	calls   []string
	closed  bool

	objectsErr string
	ownerErr   string
	matchErr   string
}

// newFakeBlueZ returns an object graph with the BlueZ owner and no adapters.
func newFakeBlueZ() *fakeBlueZ {
	return &fakeBlueZ{
		owner:   true,
		objects: make(map[dbus.ObjectPath]map[string]map[string]dbus.Variant),
	}
}

// fakeAdapterPath returns the object path of the adapter with the given name.
func fakeAdapterPath(name string) dbus.ObjectPath { return dbus.ObjectPath("/org/bluez/" + name) }

// Object returns the fake object at path.
func (f *fakeBlueZ) Object(_ string, path dbus.ObjectPath) Object {
	return &fakeObject{bus: f, path: path}
}

// AddMatch records a match rule.
func (f *fakeBlueZ) AddMatch(rule string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return dbus.NewError("org.freedesktop.DBus.Error.Disconnected", []any{"fake bus is closed"})
	}
	if f.matchErr != "" {
		return dbus.NewError(f.matchErr, []any{"fake match failure"})
	}
	f.matches = append(f.matches, rule)
	return nil
}

// RemoveMatch removes one match rule.
func (f *fakeBlueZ) RemoveMatch(rule string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, registered := range f.matches {
		if registered == rule {
			f.matches = append(f.matches[:i], f.matches[i+1:]...)
			return nil
		}
	}
	return nil
}

// Signal registers a channel that receives the emitted signals.
func (f *fakeBlueZ) Signal(ch chan<- *dbus.Signal) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return
	}
	f.signals = append(f.signals, ch)
}

// RemoveSignal unregisters a channel.
func (f *fakeBlueZ) RemoveSignal(ch chan<- *dbus.Signal) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, registered := range f.signals {
		if registered == ch {
			f.signals = append(f.signals[:i], f.signals[i+1:]...)
			return
		}
	}
}

// Close closes the bus and every registered signal channel.
func (f *fakeBlueZ) Close() error {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return nil
	}
	f.closed = true
	chans := f.signals
	f.signals = nil
	f.mu.Unlock()
	for _, ch := range chans {
		close(ch)
	}
	return nil
}

// addAdapter adds a complete adapter and emits InterfacesAdded.
func (f *fakeBlueZ) addAdapter(name string, powered bool) {
	f.addAdapterRoles(name, powered, true, true)
}

// addAdapterRoles adds an adapter with the requested managers.
func (f *fakeBlueZ) addAdapterRoles(name string, powered, gatt, advertising bool) {
	path := fakeAdapterPath(name)
	interfaces := map[string]map[string]dbus.Variant{
		ifaceAdapter: {
			"Address":      dbus.MakeVariant("AA:BB:CC:DD:EE:FF"),
			"AddressType":  dbus.MakeVariant("public"),
			"Alias":        dbus.MakeVariant("fake " + name),
			"Discoverable": dbus.MakeVariant(false),
			propPowered:    dbus.MakeVariant(powered),
		},
	}
	if gatt {
		interfaces[ifaceGattManager] = map[string]dbus.Variant{}
	}
	if advertising {
		interfaces[ifaceAdvertisingManager] = map[string]dbus.Variant{}
	}

	f.mu.Lock()
	f.objects[path] = interfaces
	added := copyInterfaces(interfaces)
	f.mu.Unlock()

	f.emit(path, signalInterfacesAdded, []any{path, added})
}

// addPartialAdapter adds an adapter without the GATT and advertising managers.
func (f *fakeBlueZ) addPartialAdapter(name string, powered bool) {
	f.addAdapterRoles(name, powered, false, false)
}

// removeAdapter deletes an adapter and emits InterfacesRemoved.
func (f *fakeBlueZ) removeAdapter(name string) {
	path := fakeAdapterPath(name)
	f.mu.Lock()
	interfaces := f.objects[path]
	delete(f.objects, path)
	names := make([]string, 0, len(interfaces))
	for iface := range interfaces {
		names = append(names, iface)
	}
	f.mu.Unlock()
	sort.Strings(names)
	f.emit(path, signalInterfacesRemoved, []any{path, names})
}

// setOwner changes the owner of org.bluez and emits NameOwnerChanged.
func (f *fakeBlueZ) setOwner(owner bool) {
	f.mu.Lock()
	previous := f.owner
	f.owner = owner
	f.mu.Unlock()
	if previous == owner {
		return
	}
	oldOwner, newOwner := "1", ""
	if owner {
		oldOwner, newOwner = "", "1"
	}
	f.emit(pathDBus, signalOwnerChanged, []any{serviceName, oldOwner, newOwner})
}

// setPowered changes the power state of the default adapter and emits
// PropertiesChanged.
func (f *fakeBlueZ) setPowered(powered bool) {
	path := fakeAdapterPath("hci0")
	f.mu.Lock()
	interfaces := f.objects[path]
	if interfaces == nil {
		interfaces = map[string]map[string]dbus.Variant{ifaceAdapter: {}}
		f.objects[path] = interfaces
	}
	if interfaces[ifaceAdapter] == nil {
		interfaces[ifaceAdapter] = map[string]dbus.Variant{}
	}
	interfaces[ifaceAdapter][propPowered] = dbus.MakeVariant(powered)
	f.mu.Unlock()

	f.emit(path, signalPropertiesChanged, []any{
		ifaceAdapter,
		map[string]dbus.Variant{propPowered: dbus.MakeVariant(powered)},
		[]string{},
	})
}

// failObjects makes GetManagedObjects fail with the given D-Bus error name.
func (f *fakeBlueZ) failObjects(name string) {
	f.mu.Lock()
	f.objectsErr = name
	f.mu.Unlock()
}

// failOwner makes NameHasOwner fail with the given D-Bus error name.
func (f *fakeBlueZ) failOwner(name string) {
	f.mu.Lock()
	f.ownerErr = name
	f.mu.Unlock()
}

// failMatch makes AddMatch fail with the given D-Bus error name.
func (f *fakeBlueZ) failMatch(name string) {
	f.mu.Lock()
	f.matchErr = name
	f.mu.Unlock()
}

// emit sends a signal to every registered channel.
func (f *fakeBlueZ) emit(path dbus.ObjectPath, name string, body []any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.closed {
		return
	}
	signal := &dbus.Signal{Path: path, Name: name, Body: body}
	for _, ch := range f.signals {
		ch <- signal
	}
}

// matchCount returns the number of registered match rules.
func (f *fakeBlueZ) matchCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.matches)
}

// signalCount returns the number of registered signal channels.
func (f *fakeBlueZ) signalCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.signals)
}

// callCount returns how often a method was called.
func (f *fakeBlueZ) callCount(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, called := range f.calls {
		if called == method {
			count++
		}
	}
	return count
}

// writeCount returns how often a property write was attempted.
func (f *fakeBlueZ) writeCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, called := range f.calls {
		if strings.HasSuffix(called, ".Set") {
			count++
		}
	}
	return count
}

// isClosed reports whether the bus was closed.
func (f *fakeBlueZ) isClosed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.closed
}

// call answers a method call.
func (f *fakeBlueZ) call(path dbus.ObjectPath, method string, args []any) ([]any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, method)

	if f.closed {
		return nil, dbus.NewError("org.freedesktop.DBus.Error.Disconnected", []any{"fake bus is closed"})
	}
	switch method {
	case ifaceBus + ".NameHasOwner":
		if f.ownerErr != "" {
			return nil, dbus.NewError(f.ownerErr, []any{"fake owner failure"})
		}
		name, _ := args[0].(string)
		return []any{f.owner && name == serviceName}, nil
	case ifaceObjectManager + ".GetManagedObjects":
		if f.objectsErr != "" {
			return nil, dbus.NewError(f.objectsErr, []any{"Object does not exist at path /org/bluez/hci0"})
		}
		if !f.owner {
			return nil, dbus.NewError("org.freedesktop.DBus.Error.ServiceUnknown", []any{"org.bluez has no owner"})
		}
		return []any{f.copyObjects()}, nil
	case ifaceProperties + ".Get":
		return f.getProperty(path, args)
	}
	return nil, dbus.NewError("org.freedesktop.DBus.Error.UnknownMethod", []any{"fake BlueZ: unknown method " + method})
}

// getProperty answers Properties.Get.
func (f *fakeBlueZ) getProperty(path dbus.ObjectPath, args []any) ([]any, error) {
	if len(args) < 2 {
		return nil, dbus.NewError("org.freedesktop.DBus.Error.InvalidArgs", []any{"missing property"})
	}
	iface, _ := args[0].(string)
	name, _ := args[1].(string)
	variant, ok := f.objects[path][iface][name]
	if !ok {
		return nil, dbus.NewError("org.freedesktop.DBus.Error.UnknownProperty", []any{"fake BlueZ: no such property"})
	}
	return []any{variant}, nil
}

// property answers a property read of one object.
func (f *fakeBlueZ) property(path dbus.ObjectPath, name string) (dbus.Variant, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	interfaces, ok := f.objects[path]
	if !ok {
		return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.UnknownObject", []any{"fake BlueZ: no such object"})
	}
	index := strings.LastIndexByte(name, '.')
	if index < 0 {
		return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.InvalidArgs", []any{"property has no interface"})
	}
	iface, prop := name[:index], name[index+1:]
	props, ok := interfaces[iface]
	if !ok {
		return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.UnknownInterface", []any{"fake BlueZ: no such interface"})
	}
	variant, ok := props[prop]
	if !ok {
		return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.UnknownProperty", []any{"fake BlueZ: no such property"})
	}
	return variant, nil
}

// copyObjects returns a deep copy of the object graph.
func (f *fakeBlueZ) copyObjects() map[dbus.ObjectPath]map[string]map[string]dbus.Variant {
	objects := make(map[dbus.ObjectPath]map[string]map[string]dbus.Variant, len(f.objects))
	for path, interfaces := range f.objects {
		objects[path] = copyInterfaces(interfaces)
	}
	return objects
}

// copyInterfaces returns a deep copy of an interface map.
func copyInterfaces(interfaces map[string]map[string]dbus.Variant) map[string]map[string]dbus.Variant {
	copied := make(map[string]map[string]dbus.Variant, len(interfaces))
	for name, props := range interfaces {
		copiedProps := make(map[string]dbus.Variant, len(props))
		for key, value := range props {
			copiedProps[key] = value
		}
		copied[name] = copiedProps
	}
	return copied
}

// fakeObject is one remote object of the fake bus.
type fakeObject struct {
	bus  *fakeBlueZ
	path dbus.ObjectPath
}

// CallWithContext runs a method of the fake bus.
func (o *fakeObject) CallWithContext(ctx context.Context, method string, _ dbus.Flags, args ...any) *dbus.Call {
	call := &dbus.Call{
		Path:   o.path,
		Method: method,
		Args:   args,
		Done:   make(chan *dbus.Call, 1),
	}
	if err := ctx.Err(); err != nil {
		call.Err = err
	} else {
		call.Body, call.Err = o.bus.call(o.path, method, args)
	}
	call.Done <- call
	close(call.Done)
	return call
}

// GetProperty returns a property of the fake object.
func (o *fakeObject) GetProperty(name string) (dbus.Variant, error) {
	return o.bus.property(o.path, name)
}

// newTestRadio returns a radio over the fake bus and closes it with the test.
func newTestRadio(t *testing.T, bus *fakeBlueZ, cfg Config) *Radio {
	t.Helper()
	var conn Bus
	if bus != nil {
		conn = bus
	}
	radio := NewWithBus(conn, cfg)
	t.Cleanup(func() { _ = radio.Close() })
	return radio
}

// waitState waits until check accepts the radio state.
func waitState(t *testing.T, radio *Radio, check func(ports.BluetoothState) bool) ports.BluetoothState {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		state := radio.State()
		if check(state) {
			return state
		}
		time.Sleep(5 * time.Millisecond)
	}
	state := radio.State()
	t.Fatalf("state did not match: %+v", state)
	return state
}

// waitChanged waits for one state change notification.
func waitChanged(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("no state change notification")
	}
}

// drainChanged removes a pending state change notification.
func drainChanged(ch <-chan struct{}) {
	select {
	case <-ch:
	default:
	}
}
