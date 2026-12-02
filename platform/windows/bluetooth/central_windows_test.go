//go:build windows && !btspike

package bluetooth

import "testing"

// TestWindowsClientSlotsMatchTheLayout pins the WinRT vtable slots of the
// advertisement watcher and the GATT client. An edit that shifts them fails here
// before a hardware run.
func TestWindowsClientSlotsMatchTheLayout(t *testing.T) {
	slots := []struct {
		name string
		got  uint16
		want uint16
	}{
		{"BluetoothLEAdvertisementWatcher.put_ScanningMode", centralSlotSetScanningMode, 12},
		{"BluetoothLEAdvertisementWatcher.Start", centralSlotStart, 17},
		{"BluetoothLEAdvertisementWatcher.Stop", centralSlotStop, 18},
		{"BluetoothLEAdvertisementWatcher.add_Received", centralSlotReceived, 19},
		{"BluetoothLEAdvertisementWatcher.remove_Received", centralSlotRemoveReceived, 20},
		{"BluetoothLEAdvertisementWatcher2.put_AllowExtendedAdvertisements", centralSlotAllowExtended, 7},
		{"BluetoothLEAdvertisementReceivedEventArgs.get_BluetoothAddress", centralSlotArgsAddress, 7},
		{"BluetoothLEAdvertisementReceivedEventArgs.get_AdvertisementType", centralSlotArgsType, 8},
		{"BluetoothLEAdvertisementReceivedEventArgs.get_Advertisement", centralSlotArgsBody, 10},
		{"BluetoothLEAdvertisement.get_ServiceUuids", centralSlotAdvertisementUU, 10},
		{"BluetoothLEDeviceStatics.FromBluetoothAddressAsync", centralSlotDeviceFromAddress, 7},
		{"BluetoothLEDevice4.get_BluetoothDeviceId", centralSlotDeviceID, 6},
		{"BluetoothLEDevice3.GetGattServicesForUuidWithCacheModeAsync", centralSlotDeviceServicesForUUID, 11},
		{"BluetoothLEDevice.get_ConnectionStatus", centralSlotDeviceConnectionStatus, 9},
		{"BluetoothLEDevice.add_ConnectionStatusChanged", centralSlotDeviceAddConnection, 16},
		{"BluetoothLEDevice.remove_ConnectionStatusChanged", centralSlotDeviceRemoveConnection, 17},
		{"GattDeviceServicesResult.get_Status", centralSlotServicesStatus, 6},
		{"GattDeviceServicesResult.get_Services", centralSlotServicesList, 8},
		{"GattDeviceService3.GetCharacteristicsForUuidWithCacheModeAsync", centralSlotServiceCharsForUUID, 14},
		{"GattCharacteristicsResult.get_Status", centralSlotCharsStatus, 6},
		{"GattCharacteristicsResult.get_Characteristics", centralSlotCharsList, 8},
		{"GattCharacteristic.get_CharacteristicProperties", centralSlotCharProperties, 7},
		{"GattCharacteristic.ReadValueWithCacheModeAsync", centralSlotCharReadValue, 15},
		{"GattCharacteristic.WriteClientCharacteristicConfigurationDescriptorAsync", centralSlotCharWriteCCCD, 19},
		{"GattCharacteristic.add_ValueChanged", centralSlotCharValueChanged, 20},
		{"GattCharacteristic.remove_ValueChanged", centralSlotCharRemoveValueChanged, 21},
		{"GattCharacteristic3.WriteValueWithResultAsync", centralSlotCharWriteResult, 10},
		{"GattCharacteristic3.WriteValueWithResultAndOptionAsync", centralSlotCharWriteResultOption, 11},
		{"GattSessionStatics.FromDeviceIdAsync", centralSlotSessionFromDeviceID, 6},
		{"GattSession.put_MaintainConnection", centralSlotSessionSetMaintain, 8},
		{"GattSession.get_MaxPduSize", centralSlotSessionMaxPduSize, 10},
		{"GattSession.get_SessionStatus", centralSlotSessionStatus, 11},
		{"GattSession.add_MaxPduSizeChanged", centralSlotSessionAddPduChanged, 12},
		{"GattSession.remove_MaxPduSizeChanged", centralSlotSessionRemovePduChanged, 13},
		{"GattSession.add_SessionStatusChanged", centralSlotSessionAddStatus, 14},
		{"GattSession.remove_SessionStatusChanged", centralSlotSessionRemoveStatus, 15},
		{"GattReadResult.get_Status", centralSlotReadStatus, 6},
		{"GattReadResult.get_Value", centralSlotReadValue, 7},
		{"GattWriteResult.get_Status", centralSlotWriteStatus, 6},
		{"GattSessionStatusChangedEventArgs.get_Status", centralSlotStatusChangedStatus, 7},
		{"GattValueChangedEventArgs.get_CharacteristicValue", centralSlotValueChangedValue, 6},
		{"DataWriter.WriteByte", centralSlotWriterWriteByte, 11},
		{"DataWriter.DetachBuffer", centralSlotWriterDetach, 31},
		{"DataReaderStatics.FromBuffer", centralSlotReaderFromBuffer, 6},
		{"DataReader.get_UnconsumedBufferLength", centralSlotReaderRemaining, 6},
		{"DataReader.ReadByte", centralSlotReaderReadByte, 13},
		{"DataReader.ReadUInt32", centralSlotReaderReadUint32, 22},
		{"IVectorView.GetAt", centralSlotVectorAt, 6},
		{"IVectorView.Size", centralSlotVectorSize, 7},
	}
	for _, slot := range slots {
		if slot.got != slot.want {
			t.Errorf("%s = %d, want %d", slot.name, slot.got, slot.want)
		}
	}
}
