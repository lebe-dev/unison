//go:build !windows

package bluetooth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
)

// TestPeripheralIncomingLink asserts generation creation, queues and
// notifications.
func TestPeripheralIncomingLink(t *testing.T) {
	bus := newFakeGATTBus()
	peripheral := newTestPeripheral(t, bus, testMainMetadata(t), false)
	uplink := characteristicObject(t, bus, PeripheralUplink)
	downlink := characteristicObject(t, bus, PeripheralDownlink)
	control := characteristicObject(t, bus, PeripheralControl)

	value := []byte{1, 2, 3, 4, 5}
	options := testWriteOptions()
	if err := uplink.WriteValue(value, options); err != nil {
		t.Fatalf("write uplink: %v", err)
	}

	link, err := peripheral.Accept(200 * time.Millisecond)
	if err != nil {
		t.Fatalf("accept link: %v", err)
	}
	if link.ID() != "peer-1" {
		t.Fatalf("link ID = %s", link.ID())
	}
	if link.MTU() != 64 {
		t.Fatalf("link MTU = %d", link.MTU())
	}

	write, err := link.Next(200 * time.Millisecond)
	if err != nil {
		t.Fatalf("next write: %v", err)
	}
	if write.Characteristic != PeripheralUplink || !bytes.Equal(write.Value, value) || write.MTU != 64 {
		t.Fatalf("write = %+v", write)
	}

	if err := uplink.WriteValue([]byte{9}, options); err != nil {
		t.Fatalf("second write: %v", err)
	}
	if _, err := peripheral.Accept(50 * time.Millisecond); !errors.Is(err, ErrPeripheralTimeout) {
		t.Fatalf("second write created a generation: %v", err)
	}
	write, err = link.Next(200 * time.Millisecond)
	if err != nil || !bytes.Equal(write.Value, []byte{9}) {
		t.Fatalf("second write = %+v, %v", write, err)
	}

	if err := control.WriteValue([]byte{0x04, 0, 20}, options); err != nil {
		t.Fatalf("write control: %v", err)
	}
	write, err = link.Next(200 * time.Millisecond)
	if err != nil || write.Characteristic != PeripheralControl {
		t.Fatalf("control write = %+v, %v", write, err)
	}

	if err := link.Send(PeripheralDownlink, []byte{1}); !errors.Is(err, ErrPeripheralNotSubscribed) {
		t.Fatalf("send without a subscription = %v", err)
	}
	if err := downlink.StartNotify(); err != nil {
		t.Fatalf("start notify: %v", err)
	}
	if err := link.Send(PeripheralDownlink, []byte{1, 2, 3}); err != nil {
		t.Fatalf("send downlink: %v", err)
	}
	waitPeripheral(t, func() bool {
		changes := bus.propertiesChanges(peripheralDownlinkPath)
		return len(changes) == 1 && bytes.Equal(changes[0][peripheralPropValue].Value().([]byte), []byte{1, 2, 3})
	})

	if err := control.StartNotify(); err != nil {
		t.Fatalf("start control notify: %v", err)
	}
	if err := link.Send(PeripheralControl, []byte{0x04, 0, 20}); err != nil {
		t.Fatalf("send control: %v", err)
	}
	waitPeripheral(t, func() bool {
		return len(bus.propertiesChanges(peripheralControlPath)) == 1
	})

	if err := link.Send(PeripheralMetadata, []byte{1}); !errors.Is(err, ErrPeripheralValue) {
		t.Fatalf("send metadata = %v", err)
	}
	if err := link.Send(PeripheralDownlink, nil); !errors.Is(err, ErrPeripheralValue) {
		t.Fatalf("send empty = %v", err)
	}
	if err := link.Send(PeripheralDownlink, make([]byte, corebt.MaxMTU+1)); !errors.Is(err, ErrPeripheralValue) {
		t.Fatalf("send oversize = %v", err)
	}
}

// TestPeripheralInboundQueue asserts the bounded inbound queue.
func TestPeripheralInboundQueue(t *testing.T) {
	bus := newFakeGATTBus()
	peripheral := newTestPeripheral(t, bus, testEmptyMetadata(t), false)
	uplink := characteristicObject(t, bus, PeripheralUplink)

	options := testWriteOptions()
	for i := 0; i < peripheralInboundBuffer; i++ {
		if err := uplink.WriteValue([]byte{byte(i)}, options); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}
	wantPeripheralError(t, uplink.WriteValue([]byte{0xff}, options), peripheralErrFailed)
	if _, err := peripheral.Accept(time.Millisecond); err != nil {
		t.Fatalf("accept link: %v", err)
	}
}

// TestPeripheralDeviceDisconnect asserts that a disconnected generation is
// closed and that late calls cannot reach it.
func TestPeripheralDeviceDisconnect(t *testing.T) {
	bus := newFakeGATTBus()
	peripheral := newTestPeripheral(t, bus, testEmptyMetadata(t), false)
	uplink := characteristicObject(t, bus, PeripheralUplink)

	options := testWriteOptions()
	if err := uplink.WriteValue([]byte{1}, options); err != nil {
		t.Fatalf("write uplink: %v", err)
	}
	link, err := peripheral.Accept(200 * time.Millisecond)
	if err != nil {
		t.Fatalf("accept link: %v", err)
	}

	bus.emit(testDevicePath, signalPropertiesChanged, []any{
		peripheralIfaceDevice,
		map[string]dbus.Variant{peripheralPropConnected: dbus.MakeVariant(false)},
		[]string{},
	})
	waitPeripheral(t, link.isClosed)

	if _, err := link.Next(0); !errors.Is(err, ErrPeripheralClosed) {
		t.Fatalf("next after disconnect = %v", err)
	}
	if err := link.Send(PeripheralDownlink, []byte{1}); !errors.Is(err, ErrPeripheralClosed) {
		t.Fatalf("send after disconnect = %v", err)
	}
	if err := uplink.WriteValue([]byte{2}, options); err != nil {
		t.Fatalf("write after disconnect: %v", err)
	}
	next, err := peripheral.Accept(200 * time.Millisecond)
	if err != nil {
		t.Fatalf("accept second generation: %v", err)
	}
	if next.ID() != "peer-2" {
		t.Fatalf("second generation = %s", next.ID())
	}
	write, err := next.Next(200 * time.Millisecond)
	if err != nil || !bytes.Equal(write.Value, []byte{2}) {
		t.Fatalf("second generation write = %+v, %v", write, err)
	}

	bus.emit(testDevicePath, signalInterfacesRemoved, []any{
		testDevicePath,
		[]string{peripheralIfaceDevice},
	})
	waitPeripheral(t, next.isClosed)
	if _, err := next.Next(0); !errors.Is(err, ErrPeripheralClosed) {
		t.Fatalf("next after removal = %v", err)
	}
}

// TestPeripheralRegistrationCleanup asserts idempotent best-effort cleanup.
func TestPeripheralRegistrationCleanup(t *testing.T) {
	bus := newFakeGATTBus()
	peripheral := NewPeripheral(bus, PeripheralConfig{
		Adapter:   fakeAdapterPath("hci0"),
		Metadata:  testEmptyMetadata(t),
		Advertise: true,
	})
	if err := peripheral.Start(context.Background()); err != nil {
		t.Fatalf("start peripheral: %v", err)
	}
	uplink := characteristicObject(t, bus, PeripheralUplink)
	if err := uplink.WriteValue([]byte{1}, testWriteOptions()); err != nil {
		t.Fatalf("write uplink: %v", err)
	}
	link, err := peripheral.Accept(200 * time.Millisecond)
	if err != nil {
		t.Fatalf("accept link: %v", err)
	}

	if err := peripheral.Start(context.Background()); err != nil {
		t.Fatalf("second start: %v", err)
	}
	if calls := bus.managerCalls(ifaceGattManager + ".RegisterApplication"); len(calls) != 1 {
		t.Fatalf("application registered %d times", len(calls))
	}

	if err := peripheral.Close(); err != nil {
		t.Fatalf("close peripheral: %v", err)
	}
	if !link.isClosed() {
		t.Fatal("link survived the close")
	}
	if calls := bus.managerCalls(ifaceAdvertisingManager + ".UnregisterAdvertisement"); len(calls) != 1 {
		t.Fatalf("advertisement unregistered %d times", len(calls))
	}
	if calls := bus.managerCalls(ifaceGattManager + ".UnregisterApplication"); len(calls) != 1 {
		t.Fatalf("application unregistered %d times", len(calls))
	}
	order := bus.managerCallOrder()
	advertisementIndex, applicationIndex := -1, -1
	for i, method := range order {
		switch method {
		case ifaceAdvertisingManager + ".UnregisterAdvertisement":
			if advertisementIndex < 0 {
				advertisementIndex = i
			}
		case ifaceGattManager + ".UnregisterApplication":
			if applicationIndex < 0 {
				applicationIndex = i
			}
		}
	}
	if advertisementIndex < 0 || applicationIndex < 0 || advertisementIndex > applicationIndex {
		t.Fatalf("cleanup order = %v", order)
	}
	if count := bus.exportCount(); count != 0 {
		t.Fatalf("%d objects survived the close", count)
	}

	if err := peripheral.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	if calls := bus.managerCalls(ifaceGattManager + ".UnregisterApplication"); len(calls) != 1 {
		t.Fatalf("application unregistered %d times after a second close", len(calls))
	}
}

// TestPeripheralContextCancel asserts cleanup when the context ends.
func TestPeripheralContextCancel(t *testing.T) {
	bus := newFakeGATTBus()
	ctx, cancel := context.WithCancel(context.Background())
	peripheral := NewPeripheral(bus, PeripheralConfig{
		Adapter:   fakeAdapterPath("hci0"),
		Metadata:  testEmptyMetadata(t),
		Advertise: true,
	})
	if err := peripheral.Start(ctx); err != nil {
		t.Fatalf("start peripheral: %v", err)
	}
	t.Cleanup(func() { _ = peripheral.Close() })

	cancel()
	waitPeripheral(t, func() bool {
		return len(bus.managerCalls(ifaceGattManager+".UnregisterApplication")) == 1 &&
			len(bus.managerCalls(ifaceAdvertisingManager+".UnregisterAdvertisement")) == 1
	})
	waitPeripheral(t, func() bool { return bus.exportCount() == 0 })
}

// TestPeripheralOwnerLoss asserts cleanup when BlueZ already lost the owner.
func TestPeripheralOwnerLoss(t *testing.T) {
	bus := newFakeGATTBus()
	peripheral := newTestPeripheral(t, bus, testEmptyMetadata(t), true)
	bus.setManagerFailures("", "", "org.freedesktop.DBus.Error.ServiceUnknown", "org.freedesktop.DBus.Error.ServiceUnknown")

	if err := peripheral.Close(); err != nil {
		t.Fatalf("close peripheral: %v", err)
	}
	if calls := bus.managerCalls(ifaceGattManager + ".UnregisterApplication"); len(calls) != 1 {
		t.Fatalf("application unregistered %d times", len(calls))
	}
	if calls := bus.managerCalls(ifaceAdvertisingManager + ".UnregisterAdvertisement"); len(calls) != 1 {
		t.Fatalf("advertisement unregistered %d times", len(calls))
	}
}

// TestPeripheralBusLoss asserts that links end when the bus connection ends.
func TestPeripheralBusLoss(t *testing.T) {
	bus := newFakeGATTBus()
	peripheral := newTestPeripheral(t, bus, testEmptyMetadata(t), false)
	uplink := characteristicObject(t, bus, PeripheralUplink)
	if err := uplink.WriteValue([]byte{1}, testWriteOptions()); err != nil {
		t.Fatalf("write uplink: %v", err)
	}
	link, err := peripheral.Accept(200 * time.Millisecond)
	if err != nil {
		t.Fatalf("accept link: %v", err)
	}

	if err := bus.Close(); err != nil {
		t.Fatalf("close bus: %v", err)
	}
	waitPeripheral(t, link.isClosed)
}

// TestPeripheralAdvertisementFailureCleansUp checks that a rejected
// advertisement unregisters the application and removes every object.
func TestPeripheralAdvertisementFailureCleansUp(t *testing.T) {
	bus := newFakeGATTBus()
	bus.setManagerFailures("", peripheralErrFailed, "", "")
	peripheral := NewPeripheral(bus, PeripheralConfig{
		Adapter:   fakeAdapterPath("hci0"),
		Metadata:  testEmptyMetadata(t),
		Advertise: true,
	})
	err := peripheral.Start(context.Background())
	if err == nil || !strings.Contains(err.Error(), peripheralErrFailed) {
		t.Fatalf("start error = %v, want the advertisement failure", err)
	}
	if calls := bus.managerCalls(ifaceGattManager + ".RegisterApplication"); len(calls) != 1 {
		t.Fatalf("application registrations = %d, want 1", len(calls))
	}
	if calls := bus.managerCalls(ifaceGattManager + ".UnregisterApplication"); len(calls) != 1 {
		t.Fatalf("application unregistrations = %d, want 1", len(calls))
	}
	if count := bus.exportCount(); count != 0 {
		t.Fatalf("%d objects survived a failed advertisement", count)
	}
	if err := peripheral.Close(); err != nil {
		t.Fatalf("close peripheral: %v", err)
	}
}

// setFakeDeviceConnected stores the connection property of a device in the
// fake graph, so the late disconnect check can read it.
func setFakeDeviceConnected(bus *fakeGATTBus, device dbus.ObjectPath, connected bool) {
	bus.fakeBlueZ.mu.Lock()
	defer bus.fakeBlueZ.mu.Unlock()
	interfaces := bus.objects[device]
	if interfaces == nil {
		interfaces = make(map[string]map[string]dbus.Variant)
		bus.objects[device] = interfaces
	}
	props := interfaces[bluezDevice]
	if props == nil {
		props = make(map[string]dbus.Variant)
		interfaces[bluezDevice] = props
	}
	props[bluezPropConnected] = dbus.MakeVariant(connected)
}

// TestPeripheralIgnoresLateDisconnect keeps a newer generation alive when a
// late disconnect signal of an earlier connection arrives.
func TestPeripheralIgnoresLateDisconnect(t *testing.T) {
	bus := newFakeGATTBus()
	peripheral := newTestPeripheral(t, bus, testEmptyMetadata(t), false)
	uplink := characteristicObject(t, bus, PeripheralUplink)
	if err := uplink.WriteValue([]byte{1}, testWriteOptions()); err != nil {
		t.Fatalf("write uplink: %v", err)
	}
	link, err := peripheral.Accept(200 * time.Millisecond)
	if err != nil {
		t.Fatalf("accept link: %v", err)
	}

	setFakeDeviceConnected(bus, testDevicePath, true)
	bus.emit(testDevicePath, signalPropertiesChanged, []any{
		peripheralIfaceDevice,
		map[string]dbus.Variant{peripheralPropConnected: dbus.MakeVariant(false)},
		[]string{},
	})
	bus.emit(testDevicePath, signalPropertiesChanged, []any{
		peripheralIfaceDevice,
		map[string]dbus.Variant{peripheralPropConnected: dbus.MakeVariant("not a bool")},
		[]string{},
	})
	bus.emit(testDevicePath, signalPropertiesChanged, []any{
		"org.example.Other",
		map[string]dbus.Variant{peripheralPropConnected: dbus.MakeVariant(false)},
		[]string{},
	})
	bus.emit(testDevicePath, signalInterfacesRemoved, []any{
		testDevicePath,
		[]string{"org.example.Other"},
	})
	time.Sleep(30 * time.Millisecond)
	if link.isClosed() {
		t.Fatal("a late disconnect closed the newer generation")
	}

	setFakeDeviceConnected(bus, testDevicePath, false)
	bus.emit(testDevicePath, signalPropertiesChanged, []any{
		peripheralIfaceDevice,
		map[string]dbus.Variant{peripheralPropConnected: dbus.MakeVariant(false)},
		[]string{},
	})
	waitPeripheral(t, link.isClosed)
}

// TestPeripheralDeviceLimit bounds the number of connected devices.
func TestPeripheralDeviceLimit(t *testing.T) {
	bus := newFakeGATTBus()
	newTestPeripheral(t, bus, testEmptyMetadata(t), false)
	uplink := characteristicObject(t, bus, PeripheralUplink)
	for i := 0; i < peripheralMaxLinks; i++ {
		options := testWriteOptions()
		options[peripheralKeyDevice] = dbus.MakeVariant(dbus.ObjectPath(fmt.Sprintf("/org/bluez/hci0/dev_%02d", i)))
		if err := uplink.WriteValue([]byte{byte(i + 1)}, options); err != nil {
			t.Fatalf("write of device %d: %v", i, err)
		}
	}
	options := testWriteOptions()
	options[peripheralKeyDevice] = dbus.MakeVariant(dbus.ObjectPath("/org/bluez/hci0/dev_overflow"))
	wantPeripheralError(t, uplink.WriteValue([]byte{1}, options), peripheralErrFailed)
}

// TestPeripheralStartValidation asserts the arguments of Start.
func TestPeripheralStartValidation(t *testing.T) {
	bus := newFakeGATTBus()
	peripheral := NewPeripheral(bus, PeripheralConfig{Metadata: testEmptyMetadata(t)})
	if err := peripheral.Start(context.Background()); !errors.Is(err, ErrPeripheralAdapter) {
		t.Fatalf("start without an adapter = %v", err)
	}
	if count := bus.exportCount(); count != 0 {
		t.Fatalf("%d objects exported after a rejected start", count)
	}

	oversize := NewPeripheral(bus, PeripheralConfig{
		Adapter:  fakeAdapterPath("hci0"),
		Metadata: make([]byte, corebt.MaxMetadataSize+1),
	})
	if err := oversize.Start(context.Background()); !errors.Is(err, ErrPeripheralMetadata) {
		t.Fatalf("start with oversize metadata = %v", err)
	}

	noBus := NewPeripheral(nil, PeripheralConfig{Adapter: fakeAdapterPath("hci0"), Metadata: testEmptyMetadata(t)})
	if err := noBus.Start(context.Background()); !errors.Is(err, ErrPeripheralBus) {
		t.Fatalf("start without a bus = %v", err)
	}

	if err := peripheral.Close(); err != nil {
		t.Fatalf("close peripheral: %v", err)
	}
	if err := peripheral.Start(context.Background()); !errors.Is(err, errClosed) {
		t.Fatalf("start after close = %v", err)
	}
}

// TestPeripheralFailedRegistration asserts that a rejected registration leaves
// no exported object behind.
func TestPeripheralFailedRegistration(t *testing.T) {
	bus := newFakeGATTBus()
	bus.setManagerFailures(peripheralErrNotAuthorized, peripheralErrNotAuthorized, "", "")
	peripheral := NewPeripheral(bus, PeripheralConfig{
		Adapter:   fakeAdapterPath("hci0"),
		Metadata:  testEmptyMetadata(t),
		Advertise: true,
	})
	err := peripheral.Start(context.Background())
	if err == nil || !strings.Contains(err.Error(), peripheralErrNotAuthorized) {
		t.Fatalf("start error = %v", err)
	}
	if count := bus.exportCount(); count != 0 {
		t.Fatalf("%d objects exported after a failed registration", count)
	}
	if !strings.Contains(err.Error(), "bus call failed") {
		t.Fatalf("start error does not name a bus call: %v", err)
	}
	_ = peripheral.Close()
}

// TestPeripheralRedaction asserts that no identity leaves the peripheral.
func TestPeripheralRedaction(t *testing.T) {
	bus := newFakeGATTBus()
	peripheral := newTestPeripheral(t, bus, testEmptyMetadata(t), false)
	uplink := characteristicObject(t, bus, PeripheralUplink)
	if err := uplink.WriteValue([]byte{1}, testWriteOptions()); err != nil {
		t.Fatalf("write uplink: %v", err)
	}
	link, err := peripheral.Accept(200 * time.Millisecond)
	if err != nil {
		t.Fatalf("accept link: %v", err)
	}

	metadataChar := characteristicObject(t, bus, PeripheralMetadata)
	_, readErr := metadataChar.ReadValue(map[string]dbus.Variant{})
	if readErr == nil {
		t.Fatal("read without a device succeeded")
	}
	oversize := make([]byte, corebt.MaxMTU+1)
	writeErr := uplink.WriteValue(oversize, testWriteOptions())
	if writeErr == nil {
		t.Fatal("oversize write succeeded")
	}

	outputs := []string{
		link.ID(),
		link.String(),
		fmt.Sprint(link),
		fmt.Sprintf("%v|%+v|%#v", link, link, link),
		link.LogValue().String(),
		fmt.Sprint(peripheral),
		fmt.Sprintf("%+v|%#v", peripheral, peripheral),
		peripheral.LogValue().String(),
		fmt.Sprint(readErr),
		fmt.Sprint(writeErr),
		fmt.Sprintf("%+v", testManagedObjects(t, bus)),
	}
	secrets := []string{
		string(testDevicePath),
		"dev_00_11_22_33_44_55",
		"00:11:22:33:44:55",
		"fake hci0",
		"/org/bluez",
	}
	for _, output := range outputs {
		for _, secret := range secrets {
			if strings.Contains(output, secret) {
				t.Fatalf("identity %q leaked in %q", secret, output)
			}
		}
	}
}
