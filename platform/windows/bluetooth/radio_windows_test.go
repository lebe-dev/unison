//go:build windows

package bluetooth

import "testing"

// TestRadioSlotsMatchTheWindowsLayout pins the vtable slots of the radio,
// adapter and device watcher interfaces. An edit that shifts them fails here
// before a hardware run.
func TestRadioSlotsMatchTheWindowsLayout(t *testing.T) {
	slots := []struct {
		name string
		got  uint16
		want uint16
	}{
		{"Radio.SetStateAsync", radioSlotSetState, 6},
		{"Radio.add_StateChanged", radioSlotAddStateChange, 7},
		{"Radio.remove_StateChanged", radioSlotRemoveState, 8},
		{"Radio.get_State", radioSlotRadioState, 9},
		{"Radio.get_Name", radioSlotRadioName, 10},
		{"Radio.get_Kind", radioSlotRadioKind, 11},
		{"RadioStatics.GetRadiosAsync", radioSlotGetRadios, 6},
		{"RadioStatics.RequestAccessAsync", radioSlotRequestAccess, 9},
		{"BluetoothAdapterStatics.GetDeviceSelector", radioSlotAdapterSelector, 6},
		{"BluetoothAdapterStatics.GetDefaultAsync", radioSlotAdapterGetDefault, 8},
		{"BluetoothAdapter.IsLowEnergySupported", radioSlotAdapterLowEnergy, 9},
		{"BluetoothAdapter.IsPeripheralRoleSupported", radioSlotAdapterPeripheral, 10},
		{"BluetoothAdapter.IsCentralRoleSupported", radioSlotAdapterCentral, 11},
		{"IVectorView.GetAt", radioSlotVectorAt, 6},
		{"IVectorView.Size", radioSlotVectorSize, 7},
		{"DeviceInformationStatics.CreateWatcherAqsFilter", radioSlotCreateWatcher, 14},
		{"DeviceWatcher.add_Added", radioSlotAddAdded, 6},
		{"DeviceWatcher.remove_Added", radioSlotRemoveAdded, 7},
		{"DeviceWatcher.add_Removed", radioSlotAddRemoved, 10},
		{"DeviceWatcher.remove_Removed", radioSlotRemoveRemoved, 11},
		{"DeviceWatcher.Start", radioSlotWatcherStart, 17},
		{"DeviceWatcher.Stop", radioSlotWatcherStop, 18},
	}
	for _, slot := range slots {
		if slot.got != slot.want {
			t.Errorf("%s = %d, want %d", slot.name, slot.got, slot.want)
		}
	}
}
