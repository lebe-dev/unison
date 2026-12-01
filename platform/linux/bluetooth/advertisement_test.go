package bluetooth

import (
	"testing"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
)

// TestAdvertisementRegistration asserts the advertised properties and the
// registration call.
func TestAdvertisementRegistration(t *testing.T) {
	bus := newFakeGATTBus()
	newTestPeripheral(t, bus, testEmptyMetadata(t), true)

	object := bus.exported(peripheralAdvertisementPath, ifaceProperties)
	properties, ok := object.(*peripheralProperties)
	if !ok {
		t.Fatalf("advertisement properties are not exported: %T", object)
	}
	all, dbusErr := properties.GetAll(peripheralIfaceAdvertisement)
	if dbusErr != nil {
		t.Fatalf("get advertisement properties: %v", dbusErr)
	}
	if len(all) != 2 {
		t.Fatalf("advertisement carries %d properties: %v", len(all), all)
	}
	if got := valueOf(t, all, peripheralPropType); got != peripheralAdvertisementType {
		t.Fatalf("advertisement type = %v", got)
	}
	if got := valueOf(t, all, peripheralPropServiceUUIDs); len(got.([]string)) != 1 || got.([]string)[0] != corebt.ServiceUUID.String() {
		t.Fatalf("advertisement service UUIDs = %v", got)
	}
	for _, forbidden := range []string{
		"LocalName", "ManufacturerData", "TxPower", "ServiceData",
		"Appearance", "Discoverable", "Includes", "SolicitUUIDs",
		"Duration", "Timeout", "SecondaryChannel",
	} {
		if _, ok := all[forbidden]; ok {
			t.Fatalf("advertisement carries %s", forbidden)
		}
	}

	advertisement, ok := bus.exported(peripheralAdvertisementPath, peripheralIfaceAdvertisement).(*peripheralAdvertisement)
	if !ok {
		t.Fatal("advertisement object is not exported")
	}
	if advertisement.isReleased() {
		t.Fatal("advertisement is released before BlueZ asked")
	}
	if err := advertisement.Release(); err != nil {
		t.Fatalf("release advertisement: %v", err)
	}
	if !advertisement.isReleased() {
		t.Fatal("advertisement did not record the release")
	}

	calls := bus.managerCalls(ifaceAdvertisingManager + ".RegisterAdvertisement")
	if len(calls) != 1 {
		t.Fatalf("advertisement registered %d times", len(calls))
	}
	if calls[0].path != peripheralAdvertisementPath {
		t.Fatalf("registered path = %s", calls[0].path)
	}
	if len(calls[0].options) != 0 {
		t.Fatalf("registration options = %v", calls[0].options)
	}
}

// TestAdvertisementAbsent asserts a peripheral without advertising.
func TestAdvertisementAbsent(t *testing.T) {
	bus := newFakeGATTBus()
	peripheral := newTestPeripheral(t, bus, testEmptyMetadata(t), false)

	if object := bus.exported(peripheralAdvertisementPath, peripheralIfaceAdvertisement); object != nil {
		t.Fatalf("advertisement object is exported without advertising: %T", object)
	}
	if calls := bus.managerCalls(ifaceAdvertisingManager + ".RegisterAdvertisement"); len(calls) != 0 {
		t.Fatalf("advertisement registered %d times", len(calls))
	}
	if err := peripheral.Close(); err != nil {
		t.Fatalf("close peripheral: %v", err)
	}
	if calls := bus.managerCalls(ifaceAdvertisingManager + ".UnregisterAdvertisement"); len(calls) != 0 {
		t.Fatalf("advertisement unregistered %d times", len(calls))
	}
}
