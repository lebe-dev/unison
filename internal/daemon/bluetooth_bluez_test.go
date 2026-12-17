package daemon_test

import (
	"context"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/godbus/dbus/v5"

	"github.com/lebe-dev/unison/core/api/localconn"
	"github.com/lebe-dev/unison/internal/daemon"
	"github.com/lebe-dev/unison/platform/linux/bluetooth"
	localv1 "github.com/lebe-dev/unison/proto/unison/local/v1"
)

// D-Bus names of the fake BlueZ service.
const (
	fakeBluezService = "org.bluez"
	fakeBluezAdapter = dbus.ObjectPath("/org/bluez/hci0")
	fakeBluezBusPath = dbus.ObjectPath("/org/freedesktop/DBus")
)

// Methods the BlueZ backend calls on the fake service.
const (
	fakeNameHasOwner            = "org.freedesktop.DBus.NameHasOwner"
	fakeGetManagedObjects       = "org.freedesktop.DBus.ObjectManager.GetManagedObjects"
	fakeRegisterApplication     = "org.bluez.GattManager1.RegisterApplication"
	fakeUnregisterApplication   = "org.bluez.GattManager1.UnregisterApplication"
	fakeRegisterAdvertisement   = "org.bluez.LEAdvertisingManager1.RegisterAdvertisement"
	fakeUnregisterAdvertisement = "org.bluez.LEAdvertisingManager1.UnregisterAdvertisement"
)

// Signals of the fake service.
const (
	fakeOwnerChanged      = "org.freedesktop.DBus.NameOwnerChanged"
	fakePropertiesChanged = "org.freedesktop.DBus.Properties.PropertiesChanged"
)

// fakeBluez is an in-process BlueZ service for the daemon tests. It answers the
// read-only calls of the radio and accepts the GATT and advertisement
// registrations of a session. The tests move the owner and the power state and
// emit the matching signals.
type fakeBluez struct {
	mu      sync.Mutex
	owner   bool
	adapter bool
	powered bool
	denied  bool
	matches int
	signals []chan<- *dbus.Signal
	calls   map[string]int
}

// Interfaces provided by the fake service.
var (
	_ bluetooth.Bus           = (*fakeBluez)(nil)
	_ bluetooth.PeripheralBus = (*fakeBluez)(nil)
)

// newFakeBluez returns a running BlueZ with one powered adapter.
func newFakeBluez() *fakeBluez {
	return &fakeBluez{
		owner:   true,
		adapter: true,
		powered: true,
		calls:   make(map[string]int),
	}
}

// Object returns one object of the service. The fake ignores the destination
// and the path and dispatches on the method name.
func (f *fakeBluez) Object(string, dbus.ObjectPath) bluetooth.Object {
	return fakeBluezObject{bus: f}
}

// AddMatch counts a signal subscription.
func (f *fakeBluez) AddMatch(string) error {
	f.mu.Lock()
	f.matches++
	f.mu.Unlock()
	return nil
}

// RemoveMatch removes a signal subscription.
func (f *fakeBluez) RemoveMatch(string) error {
	f.mu.Lock()
	if f.matches > 0 {
		f.matches--
	}
	f.mu.Unlock()
	return nil
}

// Signal registers a signal channel.
func (f *fakeBluez) Signal(ch chan<- *dbus.Signal) {
	f.mu.Lock()
	f.signals = append(f.signals, ch)
	f.mu.Unlock()
}

// RemoveSignal removes a signal channel.
func (f *fakeBluez) RemoveSignal(ch chan<- *dbus.Signal) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, registered := range f.signals {
		if registered == ch {
			f.signals = append(f.signals[:i], f.signals[i+1:]...)
			return
		}
	}
}

// Close marks the service closed.
func (f *fakeBluez) Close() error { return nil }

// ExportAll accepts the objects of the local GATT application.
func (f *fakeBluez) ExportAll(any, dbus.ObjectPath, string) error { return nil }

// Emit accepts the signals of the local GATT application.
func (f *fakeBluez) Emit(dbus.ObjectPath, string, ...any) error { return nil }

// setOwner changes the owner of the service and emits the owner signal.
func (f *fakeBluez) setOwner(owner bool) {
	f.mu.Lock()
	f.owner = owner
	channels := append([]chan<- *dbus.Signal(nil), f.signals...)
	f.mu.Unlock()

	broadcast(channels, &dbus.Signal{
		Path: fakeBluezBusPath,
		Name: fakeOwnerChanged,
		Body: []any{fakeBluezService, ":1.0", ":1.1"},
	})
}

// setPowered changes the adapter power and emits the property signal.
func (f *fakeBluez) setPowered(powered bool) {
	f.mu.Lock()
	f.powered = powered
	channels := append([]chan<- *dbus.Signal(nil), f.signals...)
	f.mu.Unlock()

	broadcast(channels, &dbus.Signal{
		Path: fakeBluezAdapter,
		Name: fakePropertiesChanged,
		Body: []any{
			"org.bluez.Adapter1",
			map[string]dbus.Variant{"Powered": dbus.MakeVariant(powered)},
			[]string{},
		},
	})
}

// callCount returns the calls of one method.
func (f *fakeBluez) callCount(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[method]
}

// matchCount returns the number of signal subscriptions.
func (f *fakeBluez) matchCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.matches
}

// signalCount returns the number of signal channels.
func (f *fakeBluez) signalCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.signals)
}

// broadcast delivers a signal without blocking the caller.
func broadcast(channels []chan<- *dbus.Signal, signal *dbus.Signal) {
	for _, ch := range channels {
		select {
		case ch <- signal:
		default:
		}
	}
}

// fakeBluezObject answers one call of the fake service.
type fakeBluezObject struct{ bus *fakeBluez }

// GetProperty returns a property of the fake adapter.
func (o fakeBluezObject) GetProperty(name string) (dbus.Variant, error) {
	o.bus.mu.Lock()
	defer o.bus.mu.Unlock()
	if name == "Powered" {
		return dbus.MakeVariant(o.bus.powered), nil
	}
	return dbus.Variant{}, dbus.NewError("org.freedesktop.DBus.Error.InvalidArgs", []any{name})
}

// CallWithContext answers one method call. Unknown methods fail, so a new bus
// call of the backend is visible instead of silently accepted.
func (o fakeBluezObject) CallWithContext(_ context.Context, method string, _ dbus.Flags, _ ...any) *dbus.Call {
	f := o.bus
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[method]++

	switch method {
	case fakeNameHasOwner:
		if f.denied {
			return dbusCallError("org.freedesktop.DBus.Error.AccessDenied")
		}
		return dbusCall(f.owner)
	case fakeGetManagedObjects:
		if f.denied {
			return dbusCallError("org.freedesktop.DBus.Error.AccessDenied")
		}
		return dbusCall(f.objectsLocked())
	case fakeRegisterApplication, fakeUnregisterApplication,
		fakeRegisterAdvertisement, fakeUnregisterAdvertisement:
		return &dbus.Call{}
	default:
		return dbusCallError("org.freedesktop.DBus.Error.UnknownMethod")
	}
}

// objectsLocked returns the managed objects of the fake service. The caller
// must hold the lock.
func (f *fakeBluez) objectsLocked() map[dbus.ObjectPath]map[string]map[string]dbus.Variant {
	objects := make(map[dbus.ObjectPath]map[string]map[string]dbus.Variant)
	if !f.adapter {
		return objects
	}
	objects[fakeBluezAdapter] = map[string]map[string]dbus.Variant{
		"org.bluez.Adapter1": {
			"Powered": dbus.MakeVariant(f.powered),
		},
		"org.bluez.GattManager1":          {},
		"org.bluez.LEAdvertisingManager1": {},
	}
	return objects
}

// dbusCall returns a successful call with one body value.
func dbusCall(value any) *dbus.Call {
	return &dbus.Call{Body: []any{value}}
}

// dbusCallError returns a failed call.
func dbusCallError(name string) *dbus.Call {
	return &dbus.Call{Err: dbus.NewError(name, nil)}
}

// startBluezDaemon starts a daemon with the BlueZ backend over the fake bus.
func startBluezDaemon(t *testing.T, bus *fakeBluez) *instance {
	t.Helper()

	backend := bluetooth.NewBackendWithBus(bus, bluetooth.Config{})
	t.Cleanup(func() { _ = backend.Close() })
	return startWith(t, shortDir(t), "bluez", newAdapters(), func(o *daemon.Options) {
		o.Bluetooth = backend
	})
}

// waitBluezCalls waits until the daemon called a method at least want times.
func waitBluezCalls(t *testing.T, bus *fakeBluez, method string, want int) {
	t.Helper()

	deadline := time.Now().Add(bluetoothTimeout)
	for bus.callCount(method) < want {
		if time.Now().After(deadline) {
			t.Fatalf("%s was called %d times, want at least %d", method, bus.callCount(method), want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// holdBluezIdle checks that the daemon leaves the radio alone for a while.
func holdBluezIdle(t *testing.T, bus *fakeBluez, hold time.Duration) {
	t.Helper()

	time.Sleep(hold)
	if got := bus.matchCount(); got != 0 {
		t.Errorf("signal subscriptions without an enabled path: %d", got)
	}
	if got := bus.signalCount(); got != 0 {
		t.Errorf("signal channels without an enabled path: %d", got)
	}
	if got := bus.callCount(fakeRegisterApplication); got != 0 {
		t.Errorf("GATT registrations without an enabled path: %d", got)
	}
	if got := bus.callCount(fakeRegisterAdvertisement); got != 0 {
		t.Errorf("advertisements without an enabled path: %d", got)
	}
}

// requireBluezDaemonAlive checks that the local API and the LAN listener of the
// daemon still answer.
func requireBluezDaemonAlive(t *testing.T, inst *instance) {
	t.Helper()

	response, err := status(t, inst)
	if err != nil {
		t.Fatalf("the daemon does not answer: %v", err)
	}
	if !response.GetRunning() {
		t.Fatal("the daemon reports that it stopped")
	}
	if len(response.GetAddrs()) == 0 {
		t.Fatal("the daemon reports no LAN listener")
	}

	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	client := localconn.NewClient(inst.endpoint)
	if _, err := client.GetSettings(ctx, connect.NewRequest(&localv1.GetSettingsRequest{})); err != nil {
		t.Fatalf("the local API does not serve settings: %v", err)
	}
}

// TestBluezDaemonLeavesRadioAloneWhileDisabled checks that a backend over BlueZ
// keeps the radio untouched until the setting is on.
func TestBluezDaemonLeavesRadioAloneWhileDisabled(t *testing.T) {
	bus := newFakeBluez()
	inst := startBluezDaemon(t, bus)

	state := waitBluetooth(t, inst, func(*localv1.BluetoothState) bool { return true })
	if state.GetEnabled() {
		t.Error("Bluetooth is on by default")
	}
	if !state.GetSupported() {
		t.Error("a powered adapter is not reported as supported")
	}
	if state.GetAdapter() != localv1.BluetoothAdapter_BLUETOOTH_ADAPTER_ON {
		t.Errorf("adapter is %s", state.GetAdapter())
	}

	holdBluezIdle(t, bus, 300*time.Millisecond)
	requireBluezDaemonAlive(t, inst)
}

// TestBluezDaemonWithoutService checks that a missing bluetoothd is an
// unsupported radio, not a daemon failure.
func TestBluezDaemonWithoutService(t *testing.T) {
	bus := newFakeBluez()
	bus.owner = false
	inst := startBluezDaemon(t, bus)
	updateBluetoothEnabled(t, inst, true)

	state := waitBluetooth(t, inst, func(s *localv1.BluetoothState) bool { return s.GetEnabled() })
	if state.GetSupported() {
		t.Error("a missing BlueZ service is reported as supported")
	}
	if state.GetDetail() != "the bluetooth service is not running" {
		t.Errorf("detail is %q", state.GetDetail())
	}
	if got := bus.callCount(fakeRegisterApplication); got != 0 {
		t.Errorf("GATT registrations without BlueZ: %d", got)
	}
	requireBluezDaemonAlive(t, inst)

	time.Sleep(300 * time.Millisecond)
	if got := bus.callCount(fakeRegisterApplication); got != 0 {
		t.Errorf("GATT registrations without BlueZ after a wait: %d", got)
	}
}

// TestBluezDaemonWithoutAdapter checks an owner without a usable adapter.
func TestBluezDaemonWithoutAdapter(t *testing.T) {
	bus := newFakeBluez()
	bus.adapter = false
	inst := startBluezDaemon(t, bus)
	updateBluetoothEnabled(t, inst, true)

	state := waitBluetooth(t, inst, func(s *localv1.BluetoothState) bool { return s.GetEnabled() })
	if state.GetSupported() {
		t.Error("a missing adapter is reported as supported")
	}
	if state.GetDetail() != "no bluetooth adapter with GATT and advertising" {
		t.Errorf("detail is %q", state.GetDetail())
	}
	requireBluezDaemonAlive(t, inst)
}

// TestBluezDaemonAdapterOff checks that a powered off adapter is supported with
// the adapter reported as off, and that the backend does not power it on.
func TestBluezDaemonAdapterOff(t *testing.T) {
	bus := newFakeBluez()
	bus.powered = false
	inst := startBluezDaemon(t, bus)
	updateBluetoothEnabled(t, inst, true)

	state := waitBluetooth(t, inst, func(s *localv1.BluetoothState) bool { return s.GetEnabled() })
	if !state.GetSupported() {
		t.Error("a powered off adapter is not reported as supported")
	}
	if state.GetPermission() != localv1.BluetoothPermission_BLUETOOTH_PERMISSION_GRANTED {
		t.Errorf("permission is %s", state.GetPermission())
	}
	if state.GetAdapter() != localv1.BluetoothAdapter_BLUETOOTH_ADAPTER_OFF {
		t.Errorf("adapter is %s", state.GetAdapter())
	}
	if state.GetDetail() != "bluetooth is off" {
		t.Errorf("detail is %q", state.GetDetail())
	}
	if got := bus.callCount(fakeRegisterApplication); got != 0 {
		t.Errorf("GATT registrations while the adapter is off: %d", got)
	}
	requireBluezDaemonAlive(t, inst)
}

// TestBluezDaemonPermissionDenied checks that a denied system bus access is a
// permission state, not an unsupported radio or a daemon failure.
func TestBluezDaemonPermissionDenied(t *testing.T) {
	bus := newFakeBluez()
	bus.denied = true
	inst := startBluezDaemon(t, bus)
	updateBluetoothEnabled(t, inst, true)

	state := waitBluetooth(t, inst, func(s *localv1.BluetoothState) bool {
		return s.GetPermission() == localv1.BluetoothPermission_BLUETOOTH_PERMISSION_DENIED
	})
	if !state.GetSupported() {
		t.Error("a denied access is reported as unsupported")
	}
	if !state.GetEnabled() {
		t.Error("the saved setting was reset by the denied access")
	}
	if state.GetDetail() != "bluetooth permission is denied" {
		t.Errorf("detail is %q", state.GetDetail())
	}
	if got := bus.callCount(fakeRegisterApplication); got != 0 {
		t.Errorf("GATT registrations without permission: %d", got)
	}
	requireBluezDaemonAlive(t, inst)
}

// TestBluezDaemonAdapterPowerLoss checks that switching the adapter off during a
// session reports the adapter state, stops the session and keeps the setting.
func TestBluezDaemonAdapterPowerLoss(t *testing.T) {
	bus := newFakeBluez()
	inst := startBluezDaemon(t, bus)
	updateBluetoothEnabled(t, inst, true)

	waitBluetooth(t, inst, func(s *localv1.BluetoothState) bool {
		return s.GetEnabled() && s.GetSupported() && s.GetAdapter() == localv1.BluetoothAdapter_BLUETOOTH_ADAPTER_ON
	})
	waitBluezCalls(t, bus, fakeRegisterApplication, 1)

	bus.setPowered(false)
	off := waitBluetooth(t, inst, func(s *localv1.BluetoothState) bool {
		return s.GetEnabled() && s.GetAdapter() == localv1.BluetoothAdapter_BLUETOOTH_ADAPTER_OFF
	})
	if !off.GetSupported() {
		t.Error("the adapter off state lost the support flag")
	}
	if off.GetDetail() != "bluetooth is off" {
		t.Errorf("detail is %q", off.GetDetail())
	}
	waitBluezCalls(t, bus, fakeUnregisterApplication, 1)
	waitBluezCalls(t, bus, fakeUnregisterAdvertisement, 1)
	requireBluezDaemonAlive(t, inst)
}

// TestBluezDaemonSessionOwnerLossAndRecovery checks the enabled session across a
// bluetoothd restart: the session stops when the owner is gone, the saved
// setting stays on, and a new session starts when the owner returns.
func TestBluezDaemonSessionOwnerLossAndRecovery(t *testing.T) {
	bus := newFakeBluez()
	inst := startBluezDaemon(t, bus)
	updateBluetoothEnabled(t, inst, true)

	state := waitBluetooth(t, inst, func(s *localv1.BluetoothState) bool {
		return s.GetEnabled() && s.GetSupported() && s.GetAdapter() == localv1.BluetoothAdapter_BLUETOOTH_ADAPTER_ON
	})
	if state.GetPermission() != localv1.BluetoothPermission_BLUETOOTH_PERMISSION_GRANTED {
		t.Errorf("permission is %s", state.GetPermission())
	}
	waitBluezCalls(t, bus, fakeRegisterApplication, 1)
	requireBluezDaemonAlive(t, inst)

	// The service disappears. The radio reports it and the session stops.
	bus.setOwner(false)
	lost := waitBluetooth(t, inst, func(s *localv1.BluetoothState) bool {
		return s.GetEnabled() && !s.GetSupported()
	})
	if lost.GetDetail() != "the bluetooth service is not running" {
		t.Errorf("detail is %q", lost.GetDetail())
	}
	waitBluezCalls(t, bus, fakeUnregisterApplication, 1)
	requireBluezDaemonAlive(t, inst)

	// No session starts again while the owner is gone.
	time.Sleep(300 * time.Millisecond)
	if got := bus.callCount(fakeRegisterApplication); got != 1 {
		t.Errorf("GATT registrations without BlueZ: %d, want 1", got)
	}

	// bluetoothd returns with the same powered adapter.
	bus.setOwner(true)
	recovered := waitBluetooth(t, inst, func(s *localv1.BluetoothState) bool {
		return s.GetEnabled() && s.GetSupported() && s.GetAdapter() == localv1.BluetoothAdapter_BLUETOOTH_ADAPTER_ON
	})
	if recovered.GetDetail() != "" {
		t.Errorf("detail after the recovery is %q", recovered.GetDetail())
	}
	waitBluezCalls(t, bus, fakeRegisterApplication, 2)
	requireBluezDaemonAlive(t, inst)
}
