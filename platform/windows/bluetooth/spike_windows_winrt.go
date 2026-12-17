//go:build windows && btspike

package bluetooth

import (
	"context"
	"errors"
	"fmt"

	"github.com/lebe-dev/unison/platform/windows/bluetooth/winrt"
)

// Interface identifiers of the WinRT interfaces and factories that the spike
// binds. The local runtime takes raw identifiers, so every interface that the
// code queries is listed here. The values are the Windows metadata identifiers.
var (
	iidBluetoothAdapter           = mustGUID("7974f04c-5f7a-4a34-9225-a855f84b1a8b")
	iidBluetoothAdapterStatics    = mustGUID("8b02fb6a-ac4c-4741-8661-8eab7d17ea9f")
	iidBluetoothAdapter3          = mustGUID("8f8624e0-cba9-5211-9f89-3aac62b4c6b8")
	iidBluetoothLEDeviceStatics   = mustGUID("c8cf1a19-f0b6-4bf0-8689-41303de2d9f4")
	iidBluetoothLEDevice          = mustGUID("b5ee2f7b-4ad8-4642-ac48-80a0b500e887")
	iidBluetoothLEDevice3         = mustGUID("aee9e493-44ac-40dc-af33-b2c13c01ca46")
	iidGattDeviceServicesResult   = mustGUID("171dd3ee-016d-419d-838a-576cf475a3d8")
	iidGattDeviceService          = mustGUID("ac7b7c05-b33c-47cf-990f-6b8f5577df71")
	iidGattDeviceService3         = mustGUID("b293a950-0c53-437c-a9b3-5c3210c6e569")
	iidGattCharacteristicsResult  = mustGUID("1194945c-b257-4f3e-9db7-f68bc9a9aef2")
	iidGattCharacteristic         = mustGUID("59cb50c1-5934-4f68-a198-eb864fa44e6b")
	iidGattSession                = mustGUID("d23b5143-e04e-4c24-999c-9c256f9856b1")
	iidGattServiceProviderStatics = mustGUID("31794063-5256-4054-a4f4-7bbe7755a57e")
	iidGattServiceProvider        = mustGUID("7822b3cd-2889-4f86-a051-3f0aed1c2760")
	iidGattServiceProviderResult  = mustGUID("764696d8-c53e-428c-8a48-67afe02c3ae6")
	iidGattLocalService           = mustGUID("f513e258-f7f7-4902-b803-57fcc7d6fe83")
	iidGattLocalCharacteristic    = mustGUID("aede376d-5412-4d74-92a8-8deb8526829c")
	iidGattLocalCharacteristicRes = mustGUID("7975de9b-0170-4397-9666-92f863f12ee6")
	iidGattLocalCharacteristicPar = mustGUID("faf73db4-4cff-44c7-8445-040e6ead0063")
	iidGattAdvertisingParameters  = mustGUID("e2ce31ab-6315-4c22-9bd7-781dbc3d8d82")
	iidGattWriteRequest           = mustGUID("aeb6a9ed-de2f-4fc2-a9a8-94ea7844f13d")
	iidGattSubscribedClient       = mustGUID("736e9001-15a4-4ec2-9248-e3f20d463be9")
	iidGattClientNotification     = mustGUID("506d5599-0112-419a-8e3b-ae21afabd2c2")
	iidAdvertisementWatcher       = mustGUID("a6ac336f-f3d3-4297-8d6c-c81ea6623f40")
	iidAdvertisement              = mustGUID("066fb2b7-33d1-4e7d-8367-cf81d0f79653")
	iidAdvertisementSection       = mustGUID("d7213314-3a43-40f9-b6f0-92bfefc34ae3")
	iidDataWriter                 = mustGUID("64b89265-d341-4922-b38a-dd4af8808c4e")
	iidDataReaderStatics          = mustGUID("11fcbfc8-f93a-471b-b121-f379e349313c")
	iidDataReader                 = mustGUID("e2b50029-b4c1-4314-a4b8-fb813a2f275e")
	iidBuffer                     = mustGUID("905a0fe0-bc53-11df-8c49-001e4fc686da")
	iidRadioStatics               = mustGUID("5fb6a12e-67cb-46ae-aae9-65919f86eff4")
	iidRadio                      = mustGUID("252118df-b33e-416a-875f-1cf38ae2d83e")
	iidVectorView                 = mustGUID("bbe1fa4c-b0e3-4583-baef-1f1b2e483e56")
)

// Vtable slots of the WinRT interfaces. The numbers follow the Windows
// metadata order after the three IInspectable methods of every interface.
const (
	slotAdapterDeviceID              = 6
	slotAdapterBluetoothAddress      = 7
	slotAdapterIsClassicSupported    = 8
	slotAdapterIsLowEnergySupported  = 9
	slotAdapterIsPeripheralSupported = 10
	slotAdapterIsCentralSupported    = 11
	slotAdapterIsOffloadSupported    = 12
	slotAdapterGetRadioAsync         = 13
	slotAdapter3ExtendedAdvertising  = 6
	slotAdapter3MaxAdvertisementSize = 7

	slotAdapterStaticsSelector   = 6
	slotAdapterStaticsGetDefault = 8

	slotDeviceStaticsFromAddress = 7
	slotDeviceConnectionStatus   = 9
	slotDevice3ServicesForUUID   = 10

	slotServicesResultStatus   = 6
	slotServicesResultServices = 8
	slotCharacteristicsStatus  = 6
	slotCharacteristicsList    = 8

	slotServiceSession                   = 7
	slotServiceCharacteristicsForUUID    = 13
	slotServiceUUID                      = 9
	slotCharacteristicProperties         = 7
	slotCharacteristicUUID               = 11
	slotCharacteristicReadValueAsync     = 14
	slotCharacteristicWriteValueAsync    = 17
	slotCharacteristicWriteCCCDAsync     = 19
	slotCharacteristicValueChanged       = 20
	slotCharacteristicRemoveValueChanged = 21

	slotSessionCanMaintain          = 7
	slotSessionSetMaintain          = 8
	slotSessionMaintain             = 9
	slotSessionMaxPduSize           = 10
	slotSessionStatus               = 11
	slotSessionMaxPduSizeChanged    = 12
	slotSessionRemovePduSizeChanged = 13

	slotProviderStaticsCreate    = 6
	slotProviderResultError      = 6
	slotProviderResultProvider   = 7
	slotProviderService          = 6
	slotProviderAdvertisement    = 7
	slotProviderStatusChanged    = 8
	slotProviderRemoveStatus     = 9
	slotProviderStartAdvertising = 10
	slotProviderStartWithParams  = 11
	slotProviderStopAdvertising  = 12

	slotAdvertisingSetIsConnectable  = 6
	slotAdvertisingSetIsDiscoverable = 8

	slotLocalServiceCreateCharacteristic  = 7
	slotLocalCharacteristicUUID           = 6
	slotLocalCharacteristicResultChar     = 6
	slotLocalCharacteristicResultError    = 7
	slotLocalCharacteristicProperties     = 8
	slotLocalCharacteristicClients        = 15
	slotLocalCharacteristicNotify         = 22
	slotLocalCharacteristicWriteRequested = 20

	slotParametersSetStaticValue = 6
	slotParametersSetProperties  = 8
	slotParametersSetWriteLevel  = 12

	slotSubscribedClientSession             = 6
	slotSubscribedClientMaxNotificationSize = 7

	slotWriteArgsGetDeferral     = 7
	slotWriteArgsGetRequestAsync = 8
	slotWriteRequestValue        = 6
	slotWriteRequestRespond      = 12

	slotValueChangedValue = 6

	slotNotificationResultStatus = 7

	slotWatcherStatus        = 10
	slotWatcherScanningMode  = 11
	slotWatcherSetScanMode   = 12
	slotWatcherStart         = 17
	slotWatcherStop          = 18
	slotWatcherReceived      = 19
	slotWatcherRemoveReceied = 20

	slotAdvertisementArgsAddress = 7
	slotAdvertisementArgsType    = 8
	slotAdvertisementArgsBody    = 10
	slotAdvertisementLocalName   = 8
	slotAdvertisementSections    = 12
	slotAdvertisementSectionType = 6
	slotAdvertisementSectionData = 8

	slotDataWriterWriteByte     = 11
	slotDataWriterDetach        = 31
	slotDataReaderRemaining     = 6
	slotDataReaderReadByte      = 13
	slotDataReaderReadUint32    = 22
	slotDataReaderStaticsBuffer = 6
	slotBufferLength            = 7

	slotRadioStaticsGetRadios = 6
	slotRadioState            = 9
	slotRadioKind             = 11

	slotVectorGetAt = 6
	slotVectorSize  = 7

	slotDeferralComplete = 6
	slotClosableClose    = 6
)

// Values of the WinRT enumerations that the spike reads.
const (
	gattStatusSuccess       int32 = 0
	gattStatusUnreachable   int32 = 1
	gattStatusProtocolError int32 = 2
	gattStatusAccessDenied  int32 = 3
)

// GattCharacteristicProperties flags of the shared characteristics.
const (
	propertyRead               uint32 = 0x02
	propertyWriteWithoutResp   uint32 = 0x04
	propertyWrite              uint32 = 0x08
	propertyNotify             uint32 = 0x10
	propertyIndicate           uint32 = 0x20
	cccdNotify                 int32  = 1
	cccdIndicate               int32  = 2
	writeWithResponse          int32  = 0
	writeWithoutResponse       int32  = 1
	cacheModeUncached          int32  = 1
	advertisementScanActive    int32  = 1
	radioKindBluetooth         int32  = 3
	radioStateOn               int32  = 1
	radioStateOff              int32  = 2
	advertisementStatusStarted int32  = 2
	advertisementStatusNoData  int32  = 4
)

// errNoResult reports an asynchronous operation without a result.
var errNoResult = errors.New("windows/bluetooth: the operation returned no result")

// invoke calls one method without an out-parameter.
func invoke(obj winrt.Interface, slot uint16, args ...winrt.Arg) error {
	return obj.Call(slot, nil, args...)
}

// invokeObject calls one method with an interface result.
func invokeObject(obj winrt.Interface, slot uint16, iid winrt.GUID, args ...winrt.Arg) (winrt.Object, error) {
	out := &winrt.ObjectOut{IID: iid}
	if err := obj.Call(slot, out, args...); err != nil {
		return winrt.Object{}, err
	}
	return objectOf(out.Value())
}

// instance creates one runtime class instance with the default constructor.
func instance(rt *winrt.Runtime, class string, iid winrt.GUID) (winrt.Object, error) {
	value, err := rt.Instance(class, iid)
	if err != nil {
		return winrt.Object{}, err
	}
	return objectOf(value)
}

// activate returns the activation factory of a runtime class.
func activate(rt *winrt.Runtime, class string, iid winrt.GUID) (winrt.Object, error) {
	value, err := rt.Activate(class, iid)
	if err != nil {
		return winrt.Object{}, err
	}
	return objectOf(value)
}

// objectOf returns the reference of an interface result.
func objectOf(value winrt.Interface) (winrt.Object, error) {
	if value == nil {
		return winrt.Object{}, errNoResult
	}
	object, ok := value.(winrt.Object)
	if !ok {
		return winrt.Object{}, errNoResult
	}
	return object, nil
}

// propBool reads a boolean property.
func propBool(obj winrt.Interface, slot uint16) (bool, error) {
	out := &winrt.BoolOut{}
	if err := obj.Call(slot, out); err != nil {
		return false, err
	}
	return out.Bool(), nil
}

// propUint16 reads an unsigned 16-bit property.
func propUint16(obj winrt.Interface, slot uint16) (uint16, error) {
	out := &winrt.Uint16Out{}
	if err := obj.Call(slot, out); err != nil {
		return 0, err
	}
	return out.Value(), nil
}

// propUint32 reads an unsigned 32-bit property.
func propUint32(obj winrt.Interface, slot uint16) (uint32, error) {
	out := &winrt.Uint32Out{}
	if err := obj.Call(slot, out); err != nil {
		return 0, err
	}
	return out.Value(), nil
}

// propInt32 reads a 32-bit property or an enumeration value.
func propInt32(obj winrt.Interface, slot uint16) (int32, error) {
	out := &winrt.Int32Out{}
	if err := obj.Call(slot, out); err != nil {
		return 0, err
	}
	return out.Value(), nil
}

// propUint64 reads an unsigned 64-bit property.
func propUint64(obj winrt.Interface, slot uint16) (uint64, error) {
	out := &winrt.Uint64Out{}
	if err := obj.Call(slot, out); err != nil {
		return 0, err
	}
	return out.Value(), nil
}

// propObject reads an interface property.
func propObject(obj winrt.Interface, slot uint16, iid winrt.GUID) (winrt.Object, error) {
	return invokeObject(obj, slot, iid)
}

// awaitObject waits for an operation that returns an interface. The operation
// interface is released by the wait and must not be used afterwards.
func awaitObject(ctx context.Context, operation winrt.Interface, iid winrt.GUID) (winrt.Object, error) {
	handle, err := operation.Operation()
	if err != nil {
		return winrt.Object{}, err
	}
	out := &winrt.ObjectOut{IID: iid}
	if err := handle.Await(ctx, out); err != nil {
		return winrt.Object{}, err
	}
	return objectOf(out.Value())
}

// awaitStatus waits for an operation that returns a GATT status.
func awaitStatus(ctx context.Context, operation winrt.Interface) (int32, error) {
	handle, err := operation.Operation()
	if err != nil {
		return gattStatusUnreachable, err
	}
	out := &winrt.Int32Out{}
	err = handle.Await(ctx, out)
	return out.Value(), err
}

// vectorLen returns the number of items of a vector or a vector view.
func vectorLen(vector winrt.Interface) (uint32, error) {
	return propUint32(vector, slotVectorSize)
}

// vectorObject returns one interface item of a vector or a vector view.
func vectorObject(vector winrt.Interface, index uint32, iid winrt.GUID) (winrt.Object, error) {
	return invokeObject(vector, slotVectorGetAt, iid, winrt.Uint32Arg(index))
}

// closeObject releases an interface and ignores a reference that is gone.
func closeObject(obj winrt.Interface) {
	if obj == nil {
		return
	}
	if err := obj.Release(); err != nil && !errors.Is(err, winrt.ErrReleased) {
		return
	}
}

// statusText names a GATT status for the report.
func statusText(status int32) string {
	switch status {
	case gattStatusSuccess:
		return "success"
	case gattStatusUnreachable:
		return "unreachable"
	case gattStatusProtocolError:
		return "protocol_error"
	case gattStatusAccessDenied:
		return "access_denied"
	}
	return fmt.Sprintf("status_%d", status)
}

// dataWriter builds GATT values through a DataWriter, which is the only way to
// create an IBuffer with the bound interface set.
type dataWriter struct {
	object winrt.Interface
}

// openDataWriter creates one DataWriter.
func openDataWriter(rt *winrt.Runtime) (*dataWriter, error) {
	object, err := rt.Instance("Windows.Storage.Streams.DataWriter", iidDataWriter)
	if err != nil {
		return nil, err
	}
	return &dataWriter{object: object}, nil
}

// write appends bytes to the writer.
func (w *dataWriter) write(value []byte) error {
	for _, b := range value {
		// A WinRT byte argument travels in the low byte of a register, which
		// is the same rule the runtime uses for a boolean.
		if err := invoke(w.object, slotDataWriterWriteByte, winrt.Int32Arg(int32(b))); err != nil {
			return err
		}
	}
	return nil
}

// buffer detaches the bytes of the writer as one IBuffer and leaves the writer
// empty for the next value.
func (w *dataWriter) buffer() (winrt.Object, error) {
	return invokeObject(w.object, slotDataWriterDetach, iidBuffer)
}

// closeBufferWriter drops the writer.
func (w *dataWriter) closeBufferWriter() { closeObject(w.object) }

// bufferValue writes bytes into one detached IBuffer.
func (w *dataWriter) bufferValue(value []byte) (winrt.Object, error) {
	if err := w.write(value); err != nil {
		return winrt.Object{}, err
	}
	return w.buffer()
}

// dataReader reads the bytes of an IBuffer.
type dataReader struct {
	statics winrt.Interface
}

// openDataReader activates the DataReader factory.
func openDataReader(rt *winrt.Runtime) (*dataReader, error) {
	statics, err := rt.Activate("Windows.Storage.Streams.DataReader", iidDataReaderStatics)
	if err != nil {
		return nil, err
	}
	return &dataReader{statics: statics}, nil
}

// bytes returns the content of one IBuffer.
func (r *dataReader) bytes(buffer winrt.Object) ([]byte, error) {
	reader, err := invokeObject(r.statics, slotDataReaderStaticsBuffer, iidDataReader, winrt.ObjectArg(buffer))
	if err != nil {
		return nil, err
	}
	defer closeObject(reader)

	remaining, err := propUint32(reader, slotDataReaderRemaining)
	if err != nil {
		return nil, err
	}
	value := make([]byte, remaining)
	offset := 0
	for offset+4 <= len(value) {
		word, err := propUint32(reader, slotDataReaderReadUint32)
		if err != nil {
			return nil, err
		}
		value[offset] = byte(word)
		value[offset+1] = byte(word >> 8)
		value[offset+2] = byte(word >> 16)
		value[offset+3] = byte(word >> 24)
		offset += 4
	}
	for offset < len(value) {
		word, err := propUint32(reader, slotDataReaderReadByte)
		if err != nil {
			return nil, err
		}
		value[offset] = byte(word)
		offset++
	}
	return value, nil
}
