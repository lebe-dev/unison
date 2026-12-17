//go:build !windows

package bluetooth

import (
	"bytes"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
)

// testDevicePath is a fake device path of the fake bus.
const testDevicePath dbus.ObjectPath = "/org/bluez/hci0/dev_00_11_22_33_44_55"

// testMainMetadata returns a canonical metadata record with one main tag.
func testMainMetadata(t *testing.T) []byte {
	t.Helper()
	mainTags := []corebt.Tag{{1, 2, 3, 4, 5, 6, 7, 0x7a}}
	raw, err := corebt.EncodeMetadata(corebt.Metadata{Flags: corebt.MetadataFlagMain, MainTags: mainTags})
	if err != nil {
		t.Fatalf("encode metadata: %v", err)
	}
	return raw
}

// testFriendMetadata returns a canonical metadata record with one main and one
// friend tag.
func testFriendMetadata(t *testing.T) []byte {
	t.Helper()
	raw, err := corebt.EncodeMetadata(corebt.Metadata{
		Flags:      corebt.MetadataFlagMain | corebt.MetadataFlagFriends,
		MainTags:   []corebt.Tag{{1, 2, 3, 4, 5, 6, 7, 8}},
		FriendTags: []corebt.Tag{{8, 7, 6, 5, 4, 3, 2, 1}},
	})
	if err != nil {
		t.Fatalf("encode metadata: %v", err)
	}
	return raw
}

// testEmptyMetadata returns a canonical metadata record without tags.
func testEmptyMetadata(t *testing.T) []byte {
	t.Helper()
	raw, err := corebt.EncodeMetadata(corebt.Metadata{})
	if err != nil {
		t.Fatalf("encode metadata: %v", err)
	}
	return raw
}

// valueOf returns the value of a property variant.
func valueOf(t *testing.T, props map[string]dbus.Variant, name string) any {
	t.Helper()
	variant, ok := props[name]
	if !ok {
		t.Fatalf("property %s is missing", name)
	}
	return variant.Value()
}

// TestGATTServerSchema asserts the exported service tree.
func TestGATTServerSchema(t *testing.T) {
	metadata := testMainMetadata(t)
	bus := newFakeGATTBus()
	newTestPeripheral(t, bus, metadata, false)

	objects := testManagedObjects(t, bus)
	if len(objects) != 5 {
		t.Fatalf("want 5 objects, got %d", len(objects))
	}

	service, ok := objects[peripheralServicePath][peripheralIfaceService]
	if !ok {
		t.Fatal("service object is missing")
	}
	if got := valueOf(t, service, peripheralPropUUID); got != corebt.ServiceUUID.String() {
		t.Fatalf("service UUID = %v", got)
	}
	if got := valueOf(t, service, peripheralPropPrimary); got != true {
		t.Fatalf("service Primary = %v", got)
	}
	wantPaths := []dbus.ObjectPath{
		peripheralMetadataPath,
		peripheralUplinkPath,
		peripheralDownlinkPath,
		peripheralControlPath,
	}
	if got := valueOf(t, service, peripheralPropCharacteristics); !reflect.DeepEqual(got, wantPaths) {
		t.Fatalf("characteristics = %v", got)
	}

	cases := []struct {
		kind  PeripheralCharacteristic
		uuid  string
		flags []string
	}{
		{PeripheralMetadata, corebt.MetadataUUID.String(), []string{"read", "indicate"}},
		{PeripheralUplink, corebt.UplinkUUID.String(), []string{"write-without-response"}},
		{PeripheralDownlink, corebt.DownlinkUUID.String(), []string{"notify"}},
		{PeripheralControl, corebt.ControlUUID.String(), []string{"write", "indicate"}},
	}
	for _, testCase := range cases {
		props, ok := objects[testCase.kind.path()][peripheralIfaceCharacteristic]
		if !ok {
			t.Fatalf("characteristic %d is missing", testCase.kind)
		}
		if got := valueOf(t, props, peripheralPropUUID); got != testCase.uuid {
			t.Fatalf("characteristic %d UUID = %v", testCase.kind, got)
		}
		if got := valueOf(t, props, peripheralPropService); got != peripheralServicePath {
			t.Fatalf("characteristic %d Service = %v", testCase.kind, got)
		}
		if got := valueOf(t, props, peripheralPropFlags); !reflect.DeepEqual(got, testCase.flags) {
			t.Fatalf("characteristic %d flags = %v", testCase.kind, got)
		}
		if got := valueOf(t, props, peripheralPropNotifying); got != false {
			t.Fatalf("characteristic %d Notifying = %v", testCase.kind, got)
		}
		if testCase.kind == PeripheralMetadata {
			if got := valueOf(t, props, peripheralPropValue); !bytes.Equal(got.([]byte), metadata) {
				t.Fatalf("metadata value = %x", got)
			}
		}
	}

	properties, ok := bus.exported(peripheralServicePath, ifaceProperties).(*peripheralProperties)
	if !ok {
		t.Fatal("service properties object is not exported")
	}
	all, dbusErr := properties.GetAll(peripheralIfaceService)
	if dbusErr != nil {
		t.Fatalf("get all service properties: %v", dbusErr)
	}
	if len(all) != 3 {
		t.Fatalf("service properties = %v", all)
	}
}

// TestGATTServerValidation asserts option and value checks.
func TestGATTServerValidation(t *testing.T) {
	metadata := testMainMetadata(t)
	bus := newFakeGATTBus()
	newTestPeripheral(t, bus, metadata, false)

	metadataChar := characteristicObject(t, bus, PeripheralMetadata)
	uplink := characteristicObject(t, bus, PeripheralUplink)
	downlink := characteristicObject(t, bus, PeripheralDownlink)

	if _, err := metadataChar.ReadValue(map[string]dbus.Variant{}); err == nil {
		t.Fatal("read without a device succeeded")
	} else {
		wantPeripheralError(t, err, peripheralErrInvalidArguments)
	}

	value, err := metadataChar.ReadValue(testReadOptions(2))
	if err != nil {
		t.Fatalf("read with offset: %v", err)
	}
	if !bytes.Equal(value, metadata[2:]) {
		t.Fatalf("read with offset = %x", value)
	}

	_, err = metadataChar.ReadValue(testReadOptions(uint16(len(metadata) + 1)))
	wantPeripheralError(t, err, peripheralErrInvalidOffset)

	_, err = metadataChar.ReadValue(map[string]dbus.Variant{
		peripheralKeyDevice: dbus.MakeVariant(testDevicePath),
		peripheralKeyOffset: dbus.MakeVariant("2"),
	})
	wantPeripheralError(t, err, peripheralErrInvalidArguments)

	_, err = metadataChar.ReadValue(map[string]dbus.Variant{
		peripheralKeyDevice: dbus.MakeVariant(testDevicePath),
		peripheralKeyMTU:    dbus.MakeVariant("67"),
	})
	wantPeripheralError(t, err, peripheralErrInvalidArguments)

	if _, err := uplink.ReadValue(testReadOptions(0)); err == nil {
		t.Fatal("read of uplink succeeded")
	} else {
		wantPeripheralError(t, err, peripheralErrNotPermitted)
	}

	err = metadataChar.WriteValue([]byte{1}, testWriteOptions())
	wantPeripheralError(t, err, peripheralErrNotPermitted)

	err = uplink.WriteValue([]byte{1}, map[string]dbus.Variant{
		peripheralKeyDevice: dbus.MakeVariant(testDevicePath),
		peripheralKeyOffset: dbus.MakeVariant(uint16(1)),
	})
	wantPeripheralError(t, err, peripheralErrInvalidOffset)

	badType := testWriteOptions()
	badType[peripheralKeyType] = dbus.MakeVariant("bogus")
	wantPeripheralError(t, uplink.WriteValue([]byte{1}, badType), peripheralErrInvalidArguments)

	stringType := testWriteOptions()
	stringType[peripheralKeyType] = dbus.MakeVariant(1)
	wantPeripheralError(t, uplink.WriteValue([]byte{1}, stringType), peripheralErrInvalidArguments)

	noDevice := testWriteOptions()
	delete(noDevice, peripheralKeyDevice)
	wantPeripheralError(t, uplink.WriteValue([]byte{1}, noDevice), peripheralErrInvalidArguments)

	stringDevice := testWriteOptions()
	stringDevice[peripheralKeyDevice] = dbus.MakeVariant(string(testDevicePath))
	wantPeripheralError(t, uplink.WriteValue([]byte{1}, stringDevice), peripheralErrInvalidArguments)

	stringMTU := testWriteOptions()
	stringMTU[peripheralKeyMTU] = dbus.MakeVariant("67")
	wantPeripheralError(t, uplink.WriteValue([]byte{1}, stringMTU), peripheralErrInvalidArguments)

	wantPeripheralError(t, uplink.WriteValue(nil, testWriteOptions()), peripheralErrInvalidArguments)
	oversize := make([]byte, corebt.MaxMTU+1)
	wantPeripheralError(t, uplink.WriteValue(oversize, testWriteOptions()), peripheralErrInvalidArguments)

	if err := downlink.StartNotify(); err != nil {
		t.Fatalf("start notify: %v", err)
	}
	if err := downlink.StopNotify(); err != nil {
		t.Fatalf("stop notify: %v", err)
	}
	wantPeripheralError(t, metadataChar.StartNotify(), peripheralErrNotSupported)
	wantPeripheralError(t, uplink.StartNotify(), peripheralErrNotSupported)
}

// TestGATTServerProperties checks the property reads and refuses writes.
func TestGATTServerProperties(t *testing.T) {
	metadata := testMainMetadata(t)
	bus := newFakeGATTBus()
	newTestPeripheral(t, bus, metadata, false)
	properties, ok := bus.exported(peripheralMetadataPath, ifaceProperties).(*peripheralProperties)
	if !ok {
		t.Fatal("the characteristic properties are not exported")
	}
	value, dbusErr := properties.Get(peripheralIfaceCharacteristic, peripheralPropUUID)
	if dbusErr != nil || value.Value() != corebt.MetadataUUID.String() {
		t.Fatalf("Get(UUID) = %v, %v", value, dbusErr)
	}
	_, dbusErr = properties.Get(peripheralIfaceCharacteristic, "Missing")
	wantPeripheralError(t, dbusErr, "org.freedesktop.DBus.Error.UnknownProperty")
	_, dbusErr = properties.GetAll("org.example.Other")
	wantPeripheralError(t, dbusErr, "org.freedesktop.DBus.Error.UnknownInterface")
	wantPeripheralError(t, properties.Set(peripheralIfaceCharacteristic, peripheralPropValue, dbus.MakeVariant([]byte{1})), "org.freedesktop.DBus.Error.PropertyReadOnly")
}

// TestGATTServerWriteTypes checks the default and explicit write types.
func TestGATTServerWriteTypes(t *testing.T) {
	bus := newFakeGATTBus()
	peripheral := newTestPeripheral(t, bus, testEmptyMetadata(t), false)
	uplink := characteristicObject(t, bus, PeripheralUplink)

	options := testWriteOptions()
	delete(options, peripheralKeyType)
	delete(options, peripheralKeyOffset)
	if err := uplink.WriteValue([]byte{1}, options); err != nil {
		t.Fatalf("write without a type and offset: %v", err)
	}
	link, err := peripheral.Accept(200 * time.Millisecond)
	if err != nil {
		t.Fatalf("accept link: %v", err)
	}
	write, err := link.Next(200 * time.Millisecond)
	if err != nil || write.Characteristic != PeripheralUplink || len(write.Value) != 1 || write.Value[0] != 1 {
		t.Fatalf("write without a type = %+v, %v", write, err)
	}

	request := testWriteOptions()
	request[peripheralKeyType] = dbus.MakeVariant(peripheralWriteRequest)
	if err := uplink.WriteValue([]byte{2}, request); err != nil {
		t.Fatalf("write with the request type: %v", err)
	}
	write, err = link.Next(200 * time.Millisecond)
	if err != nil || write.Characteristic != PeripheralUplink || len(write.Value) != 1 || write.Value[0] != 2 {
		t.Fatalf("write with the request type = %+v, %v", write, err)
	}
}

// TestGATTServerMetadataUpdate asserts an atomic update without registration.
func TestGATTServerMetadataUpdate(t *testing.T) {
	initial := testMainMetadata(t)
	updated := testFriendMetadata(t)
	bus := newFakeGATTBus()
	peripheral := newTestPeripheral(t, bus, initial, false)

	before := testManagedObjects(t, bus)
	if err := peripheral.SetMetadata(updated); err != nil {
		t.Fatalf("set metadata: %v", err)
	}
	after := testManagedObjects(t, bus)

	if len(before) != len(after) {
		t.Fatalf("object count changed from %d to %d", len(before), len(after))
	}
	for path := range before {
		if _, ok := after[path]; !ok {
			t.Fatalf("object %s disappeared", path)
		}
	}
	metadataChar := after[peripheralMetadataPath][peripheralIfaceCharacteristic]
	if got := valueOf(t, metadataChar, peripheralPropValue); !bytes.Equal(got.([]byte), updated) {
		t.Fatalf("metadata after update = %x", got)
	}
	changes := bus.propertiesChanges(peripheralMetadataPath)
	if len(changes) != 1 {
		t.Fatalf("metadata changes = %d", len(changes))
	}
	if got, ok := changes[0][peripheralPropValue]; !ok || !bytes.Equal(got.Value().([]byte), updated) {
		t.Fatalf("metadata change = %v", changes[0])
	}
	if calls := bus.managerCalls(ifaceGattManager + ".RegisterApplication"); len(calls) != 1 {
		t.Fatalf("application registered %d times", len(calls))
	}

	oversize := make([]byte, corebt.MaxMetadataSize+1)
	err := peripheral.SetMetadata(oversize)
	if !errors.Is(err, ErrPeripheralMetadata) {
		t.Fatalf("oversize metadata error = %v", err)
	}
	metadataChar = testManagedObjects(t, bus)[peripheralMetadataPath][peripheralIfaceCharacteristic]
	if got := valueOf(t, metadataChar, peripheralPropValue); !bytes.Equal(got.([]byte), updated) {
		t.Fatalf("metadata changed after a rejected update: %x", got)
	}

	if err := peripheral.SetMetadata(updated); err != nil {
		t.Fatalf("repeat update: %v", err)
	}
	if changes := bus.propertiesChanges(peripheralMetadataPath); len(changes) != 1 {
		t.Fatalf("repeat update emitted %d changes", len(changes))
	}
}
