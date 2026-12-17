//go:build windows && !btspike

package bluetooth

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/platform/windows/bluetooth/winrt"
)

// WinRT runtime classes and interface identifiers of the GATT central.
const (
	centralClassBLEDevice = "Windows.Devices.Bluetooth.BluetoothLEDevice"
	centralClassSession   = "Windows.Devices.Bluetooth.GenericAttributeProfile.GattSession"
	centralClassWriter    = "Windows.Storage.Streams.DataWriter"
	centralClassReader    = "Windows.Storage.Streams.DataReader"
)

// Vtable slots of the GATT client interfaces.
const (
	centralSlotDeviceFromAddress       = 7
	centralSlotDeviceID                = 6
	centralSlotDeviceServicesForUUID   = 11
	centralSlotDeviceConnectionStatus  = 9
	centralSlotDeviceAddConnection     = 16
	centralSlotDeviceRemoveConnection  = 17
	centralSlotServicesStatus          = 6
	centralSlotServicesList            = 8
	centralSlotServiceCharsForUUID     = 14
	centralSlotCharsStatus             = 6
	centralSlotCharsList               = 8
	centralSlotCharProperties          = 7
	centralSlotCharReadValue           = 15
	centralSlotCharWriteCCCD           = 19
	centralSlotCharValueChanged        = 20
	centralSlotCharRemoveValueChanged  = 21
	centralSlotCharWriteResult         = 10
	centralSlotCharWriteResultOption   = 11
	centralSlotSessionFromDeviceID     = 6
	centralSlotSessionSetMaintain      = 8
	centralSlotSessionMaxPduSize       = 10
	centralSlotSessionStatus           = 11
	centralSlotSessionAddPduChanged    = 12
	centralSlotSessionRemovePduChanged = 13
	centralSlotSessionAddStatus        = 14
	centralSlotSessionRemoveStatus     = 15
	centralSlotReadStatus              = 6
	centralSlotReadValue               = 7
	centralSlotWriteStatus             = 6
	centralSlotStatusChangedStatus     = 7
	centralSlotValueChangedValue       = 6
	centralSlotWriterWriteByte         = 11
	centralSlotWriterDetach            = 31
	centralSlotReaderFromBuffer        = 6
	centralSlotReaderRemaining         = 6
	centralSlotReaderReadByte          = 13
	centralSlotReaderReadUint32        = 22
	centralSlotVectorAt                = 6
	centralSlotVectorSize              = 7
)

// Values of the WinRT enumerations of the GATT client.
const (
	centralCacheUncached       int32  = 1
	centralCCCDNotify          int32  = 1
	centralCCCDIndicate        int32  = 2
	centralWriteWithResponse   int32  = 0
	centralWriteNoResponse     int32  = 1
	centralGATTSuccess         int32  = 0
	centralConnectionConnected int32  = 1
	centralSessionActive       int32  = 1
	centralPropertyNotify      uint32 = 0x10
	centralPropertyIndicate    uint32 = 0x20
)

// probeTimeout bounds one metadata probe.
const probeTimeout = 10 * time.Second

// Interface identifiers of the GATT client.
var (
	iidCentralDeviceStatics  = radioGUID("c8cf1a19-f0b6-4bf0-8689-41303de2d9f4")
	iidCentralDevice         = radioGUID("b5ee2f7b-4ad8-4642-ac48-80a0b500e887")
	iidCentralDevice3        = radioGUID("aee9e493-44ac-40dc-af33-b2c13c01ca46")
	iidCentralDevice4        = radioGUID("2b605031-2248-4b2f-acf0-7cee36fc5870")
	iidCentralDeviceID       = radioGUID("a7884e67-3efb-4f31-bbc2-810e09977404")
	iidCentralServicesResult = radioGUID("171dd3ee-016d-419d-838a-576cf475a3d8")
	iidCentralService        = radioGUID("ac7b7c05-b33c-47cf-990f-6b8f5577df71")
	iidCentralService3       = radioGUID("b293a950-0c53-437c-a9b3-5c3210c6e569")
	iidCentralCharsResult    = radioGUID("1194945c-b257-4f3e-9db7-f68bc9a9aef2")
	iidCentralCharacteristic = radioGUID("59cb50c1-5934-4f68-a198-eb864fa44e6b")
	iidCentralChar3          = radioGUID("3f3c663e-93d4-406b-b817-db81f8ed53b3")
	iidCentralSession        = radioGUID("d23b5143-e04e-4c24-999c-9c256f9856b1")
	iidCentralSessionStatics = radioGUID("2e65b95c-539f-4db7-82a8-73bdbbf73ebf")
	iidCentralWriteResult    = radioGUID("4991ddb1-cb2b-44f7-99fc-d29a2871dc9b")
	iidCentralReadResult     = radioGUID("63a66f08-1aea-4c4c-a50f-97bae474b348")
	iidCentralBuffer         = radioGUID("905a0fe0-bc53-11df-8c49-001e4fc686da")
	iidCentralWriter         = radioGUID("64b89265-d341-4922-b38a-dd4af8808c4e")
	iidCentralReaderStatics  = radioGUID("11fcbfc8-f93a-471b-b121-f379e349313c")
	iidCentralReader         = radioGUID("e2b50029-b4c1-4314-a4b8-fb813a2f275e")
	iidCentralVectorView     = radioGUID("bbe1fa4c-b0e3-4583-baef-1f1b2e483e56")
)

// Project UUIDs of the GATT service and its characteristics.
var (
	centralUUIDService  = radioGUID(corebt.ServiceUUID.String())
	centralUUIDMetadata = radioGUID(corebt.MetadataUUID.String())
	centralUUIDUplink   = radioGUID(corebt.UplinkUUID.String())
	centralUUIDDownlink = radioGUID(corebt.DownlinkUUID.String())
	centralUUIDControl  = radioGUID(corebt.ControlUUID.String())
)

// Probe connects to the peer, reads the metadata characteristic and closes the
// device again.
func (p *winClientPlatform) Probe(ctx context.Context, address uint64) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	device, err := openBLEDevice(ctx, p.rt, address)
	if err != nil {
		return nil, err
	}
	defer centralClose(device)

	service, err := findService(ctx, device, centralUUIDService)
	if err != nil {
		return nil, err
	}
	defer centralClose(service)

	characteristic, err := findCharacteristic(ctx, service, centralUUIDMetadata)
	if err != nil {
		return nil, err
	}
	defer centralClose(characteristic)

	reader, err := openCentralReader(p.rt)
	if err != nil {
		return nil, err
	}
	defer reader.Close()

	return readCharacteristicValue(ctx, characteristic, reader)
}

// Connect opens the GATT link of the peer.
func (p *winClientPlatform) Connect(ctx context.Context, address uint64) (clientLink, error) {
	return openGATTLInk(ctx, p.rt, address)
}

// openBLEDevice creates a BluetoothLEDevice for one address.
func openBLEDevice(ctx context.Context, rt *winrt.Runtime, address uint64) (winrt.Object, error) {
	statics, err := rt.Activate(centralClassBLEDevice, iidCentralDeviceStatics)
	if err != nil {
		return winrt.Object{}, mapCentralError(err)
	}
	defer centralClose(statics)

	operation, err := centralCallObject(statics, centralSlotDeviceFromAddress, iidCentralDevice, winrt.Uint64Arg(address))
	if err != nil {
		return winrt.Object{}, mapCentralError(err)
	}
	device, err := centralAwaitObject(ctx, operation, iidCentralDevice)
	if err != nil {
		return winrt.Object{}, mapCentralError(err)
	}
	return device, nil
}

// findService returns the first service with the given UUID.
func findService(ctx context.Context, device winrt.Interface, id winrt.GUID) (winrt.Object, error) {
	device3, err := device.QueryInterface(iidCentralDevice3)
	if err != nil {
		return winrt.Object{}, mapCentralError(err)
	}
	defer centralClose(device3)

	operation, err := centralCallObject(device3, centralSlotDeviceServicesForUUID, iidCentralServicesResult,
		winrt.GUIDArg(id), winrt.Int32Arg(centralCacheUncached))
	if err != nil {
		return winrt.Object{}, mapCentralError(err)
	}
	result, err := centralAwaitObject(ctx, operation, iidCentralServicesResult)
	if err != nil {
		return winrt.Object{}, mapCentralError(err)
	}
	defer centralClose(result)

	status, err := centralInt32(result, centralSlotServicesStatus)
	if err != nil {
		return winrt.Object{}, mapCentralError(err)
	}
	if status != centralGATTSuccess {
		return winrt.Object{}, errServiceMissing
	}
	list, err := centralObject(result, centralSlotServicesList, iidCentralVectorView)
	if err != nil {
		return winrt.Object{}, mapCentralError(err)
	}
	defer centralClose(list)

	count, err := centralVectorLen(list)
	if err != nil {
		return winrt.Object{}, mapCentralError(err)
	}
	if count == 0 {
		return winrt.Object{}, errServiceMissing
	}
	service, err := centralVectorObject(list, 0, iidCentralService)
	if err != nil {
		return winrt.Object{}, mapCentralError(err)
	}
	return service, nil
}

// findCharacteristic returns the first characteristic with the given UUID.
func findCharacteristic(ctx context.Context, service winrt.Interface, id winrt.GUID) (winrt.Object, error) {
	service3, err := service.QueryInterface(iidCentralService3)
	if err != nil {
		return winrt.Object{}, mapCentralError(err)
	}
	defer centralClose(service3)

	operation, err := centralCallObject(service3, centralSlotServiceCharsForUUID, iidCentralCharsResult,
		winrt.GUIDArg(id), winrt.Int32Arg(centralCacheUncached))
	if err != nil {
		return winrt.Object{}, mapCentralError(err)
	}
	result, err := centralAwaitObject(ctx, operation, iidCentralCharsResult)
	if err != nil {
		return winrt.Object{}, mapCentralError(err)
	}
	defer centralClose(result)

	status, err := centralInt32(result, centralSlotCharsStatus)
	if err != nil {
		return winrt.Object{}, mapCentralError(err)
	}
	if status != centralGATTSuccess {
		return winrt.Object{}, errCharacteristicMissing
	}
	list, err := centralObject(result, centralSlotCharsList, iidCentralVectorView)
	if err != nil {
		return winrt.Object{}, mapCentralError(err)
	}
	defer centralClose(list)

	count, err := centralVectorLen(list)
	if err != nil {
		return winrt.Object{}, mapCentralError(err)
	}
	if count == 0 {
		return winrt.Object{}, errCharacteristicMissing
	}
	characteristic, err := centralVectorObject(list, 0, iidCentralCharacteristic)
	if err != nil {
		return winrt.Object{}, mapCentralError(err)
	}
	return characteristic, nil
}

// openSession creates the GattSession of the device and keeps it connected.
func openSession(ctx context.Context, rt *winrt.Runtime, device winrt.Interface) (winrt.Object, error) {
	device4, err := device.QueryInterface(iidCentralDevice4)
	if err != nil {
		return winrt.Object{}, mapCentralError(err)
	}
	defer centralClose(device4)

	deviceID, err := centralCallObject(device4, centralSlotDeviceID, iidCentralDeviceID)
	if err != nil {
		return winrt.Object{}, mapCentralError(err)
	}
	defer centralClose(deviceID)

	statics, err := rt.Activate(centralClassSession, iidCentralSessionStatics)
	if err != nil {
		return winrt.Object{}, mapCentralError(err)
	}
	defer centralClose(statics)

	operation, err := centralCallObject(statics, centralSlotSessionFromDeviceID, iidCentralSession, winrt.ObjectArg(deviceID))
	if err != nil {
		return winrt.Object{}, mapCentralError(err)
	}
	session, err := centralAwaitObject(ctx, operation, iidCentralSession)
	if err != nil {
		return winrt.Object{}, mapCentralError(err)
	}
	if err := session.Call(centralSlotSessionSetMaintain, nil, winrt.BoolArg(true)); err != nil {
		centralClose(session)
		return winrt.Object{}, mapCentralError(err)
	}
	return session, nil
}

// readCharacteristicValue reads one characteristic value.
func readCharacteristicValue(ctx context.Context, characteristic winrt.Interface, reader *winBufferReader) ([]byte, error) {
	operation, err := centralCallObject(characteristic, centralSlotCharReadValue, iidCentralReadResult,
		winrt.Int32Arg(centralCacheUncached))
	if err != nil {
		return nil, mapCentralError(err)
	}
	result, err := centralAwaitObject(ctx, operation, iidCentralReadResult)
	if err != nil {
		return nil, mapCentralError(err)
	}
	defer centralClose(result)

	status, err := centralInt32(result, centralSlotReadStatus)
	if err != nil {
		return nil, mapCentralError(err)
	}
	if status != centralGATTSuccess {
		return nil, errGATTStatus
	}
	value, err := centralObject(result, centralSlotReadValue, iidCentralBuffer)
	if err != nil {
		return nil, mapCentralError(err)
	}
	defer centralClose(value)
	return reader.bytes(value)
}

// valuation is one notification waiting for the link worker.
type valuation struct {
	kind uint8
	args winrt.Object
}

// Notification kinds of the link.
const (
	valueDownlink uint8 = iota + 1
	valueControl
)

// winLink is one open WinRT GATT connection.
type winLink struct {
	rt      *winrt.Runtime
	device  winrt.Object
	service winrt.Object
	session winrt.Object
	chars   map[winrt.GUID]winrt.Object
	chars3  map[winrt.GUID]winrt.Object
	writer  *winBufferWriter
	reader  *winBufferReader

	downlink   chan []byte
	control    chan []byte
	mtuChan    chan int
	lost       chan struct{}
	lostOnce   sync.Once
	values     chan valuation
	mtuSignal  chan struct{}
	connSignal chan struct{}

	handles  []winrt.Handle
	handleMu sync.Mutex

	mtu       atomic.Int32
	closed    atomic.Bool
	done      chan struct{}
	closeOnce sync.Once
	workers   sync.WaitGroup
	writeMu   sync.Mutex
}

// openGATTLInk builds the GATT client of one peer.
func openGATTLInk(ctx context.Context, rt *winrt.Runtime, address uint64) (*winLink, error) {
	link := &winLink{
		rt:         rt,
		chars:      make(map[winrt.GUID]winrt.Object),
		chars3:     make(map[winrt.GUID]winrt.Object),
		downlink:   make(chan []byte, advertisementQueue),
		control:    make(chan []byte, advertisementQueue),
		mtuChan:    make(chan int, 4),
		lost:       make(chan struct{}),
		values:     make(chan valuation, advertisementQueue),
		mtuSignal:  make(chan struct{}, 1),
		connSignal: make(chan struct{}, 1),
		done:       make(chan struct{}),
	}

	device, err := openBLEDevice(ctx, rt, address)
	if err != nil {
		return nil, err
	}
	link.device = device

	service, err := findService(ctx, device, centralUUIDService)
	if err != nil {
		_ = link.Close()
		return nil, err
	}
	link.service = service

	session, err := openSession(ctx, rt, device)
	if err != nil {
		_ = link.Close()
		return nil, err
	}
	link.session = session

	writer, err := openCentralWriter(rt)
	if err != nil {
		_ = link.Close()
		return nil, err
	}
	link.writer = writer

	reader, err := openCentralReader(rt)
	if err != nil {
		_ = link.Close()
		return nil, err
	}
	link.reader = reader

	for _, id := range []winrt.GUID{centralUUIDMetadata, centralUUIDUplink, centralUUIDDownlink, centralUUIDControl} {
		characteristic, err := findCharacteristic(ctx, service, id)
		if err != nil {
			_ = link.Close()
			return nil, err
		}
		link.chars[id] = characteristic
		char3, err := characteristic.QueryInterface(iidCentralChar3)
		if err != nil {
			_ = link.Close()
			return nil, mapCentralError(err)
		}
		object, err := centralObjectOf(char3)
		if err != nil {
			centralClose(char3)
			_ = link.Close()
			return nil, err
		}
		link.chars3[id] = object
	}

	if err := link.subscribe(ctx); err != nil {
		_ = link.Close()
		return nil, err
	}
	if err := link.watchSession(); err != nil {
		_ = link.Close()
		return nil, err
	}
	if err := link.watchDevice(); err != nil {
		_ = link.Close()
		return nil, err
	}
	if err := link.settleMTU(ctx); err != nil {
		_ = link.Close()
		return nil, err
	}

	link.start()
	return link, nil
}

// subscribe enables the downlink notifications and the control indications.
func (l *winLink) subscribe(ctx context.Context) error {
	for _, entry := range []struct {
		id   winrt.GUID
		kind uint8
	}{{centralUUIDDownlink, valueDownlink}, {centralUUIDControl, valueControl}} {
		characteristic, ok := l.chars[entry.id]
		if !ok {
			return errCharacteristicMissing
		}
		properties, err := centralUint32(characteristic, centralSlotCharProperties)
		if err != nil {
			return mapCentralError(err)
		}
		var value int32
		switch {
		case properties&centralPropertyNotify != 0:
			value = centralCCCDNotify
		case properties&centralPropertyIndicate != 0:
			value = centralCCCDIndicate
		default:
			return errCharacteristicMissing
		}
		operation, err := centralCallObject(characteristic, centralSlotCharWriteCCCD, winrt.GUID{}, winrt.Int32Arg(value))
		if err != nil {
			return mapCentralError(err)
		}
		status, err := awaitInt32(ctx, operation)
		if err != nil {
			return mapCentralError(err)
		}
		if status != centralGATTSuccess {
			return errGATTStatus
		}

		kind := entry.kind
		handle, err := characteristic.Subscribe(winrt.Event{
			Add:    centralSlotCharValueChanged,
			Remove: centralSlotCharRemoveValueChanged,
		}, func(_, args winrt.Object) {
			if l.closed.Load() {
				return
			}
			owned, err := l.rt.Own(args)
			if err != nil {
				return
			}
			object, ok := owned.(winrt.Object)
			if !ok {
				return
			}
			select {
			case <-l.done:
				_ = object.ReleaseCallback()
				return
			default:
			}
			select {
			case l.values <- valuation{kind: kind, args: object}:
			case <-l.done:
				_ = object.ReleaseCallback()
			default:
				_ = object.ReleaseCallback()
			}
		})
		if err != nil {
			return mapCentralError(err)
		}
		l.addHandle(handle)
	}
	return nil
}

// watchSession subscribes the session MTU and status events.
func (l *winLink) watchSession() error {
	mtuHandle, err := l.session.Subscribe(winrt.Event{
		Add:    centralSlotSessionAddPduChanged,
		Remove: centralSlotSessionRemovePduChanged,
	}, func(_, _ winrt.Object) {
		select {
		case l.mtuSignal <- struct{}{}:
		default:
		}
	})
	if err != nil {
		return mapCentralError(err)
	}
	l.addHandle(mtuHandle)

	statusHandle, err := l.session.Subscribe(winrt.Event{
		Add:    centralSlotSessionAddStatus,
		Remove: centralSlotSessionRemoveStatus,
	}, func(_, args winrt.Object) {
		var out winrt.Int32Out
		if err := l.rt.CallBorrowed(args, centralSlotStatusChangedStatus, &out); err != nil {
			return
		}
		if out.Value() != centralSessionActive {
			l.markLost()
		}
	})
	if err != nil {
		return mapCentralError(err)
	}
	l.addHandle(statusHandle)
	return nil
}

// watchDevice subscribes the device disconnect event.
func (l *winLink) watchDevice() error {
	handle, err := l.device.Subscribe(winrt.Event{
		Add:    centralSlotDeviceAddConnection,
		Remove: centralSlotDeviceRemoveConnection,
	}, func(_, _ winrt.Object) {
		select {
		case l.connSignal <- struct{}{}:
		default:
		}
	})
	if err != nil {
		return mapCentralError(err)
	}
	l.addHandle(handle)
	return nil
}

// settleMTU reads the ATT MTU and gives Windows a short window to negotiate it.
func (l *winLink) settleMTU(ctx context.Context) error {
	for range 10 {
		if err := l.readMTU(); err != nil {
			return err
		}
		if l.MTU() > 23 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	return nil
}

// readMTU reads the ATT MTU of the session.
func (l *winLink) readMTU() error {
	value, err := centralUint16(l.session, centralSlotSessionMaxPduSize)
	if err != nil {
		return mapCentralError(err)
	}
	l.mtu.Store(int32(value))
	return nil
}

// start runs the notification and signal workers.
func (l *winLink) start() {
	l.workers.Add(2)
	go l.runValues()
	go l.runSignals()
}

// runValues turns the queued notifications into plain values.
func (l *winLink) runValues() {
	defer l.workers.Done()
	for {
		select {
		case <-l.done:
			drainValues(l.values)
			return
		case value := <-l.values:
			buffer, err := centralObject(value.args, centralSlotValueChangedValue, iidCentralBuffer)
			_ = value.args.Release()
			if err != nil {
				continue
			}
			raw, err := l.reader.bytes(buffer)
			centralClose(buffer)
			if err != nil {
				continue
			}
			switch value.kind {
			case valueDownlink:
				select {
				case l.downlink <- raw:
				default:
				}
			case valueControl:
				select {
				case l.control <- raw:
				default:
				}
			}
		}
	}
}

// runSignals applies the MTU and connection events of the platform.
func (l *winLink) runSignals() {
	defer l.workers.Done()
	for {
		select {
		case <-l.done:
			return
		case <-l.mtuSignal:
			if err := l.readMTU(); err != nil {
				l.markLost()
				return
			}
			select {
			case l.mtuChan <- l.MTU():
			default:
			}
		case <-l.connSignal:
			status, err := centralInt32(l.device, centralSlotDeviceConnectionStatus)
			if err != nil || status != centralConnectionConnected {
				l.markLost()
				return
			}
		}
	}
}

// markLost reports a platform disconnect.
func (l *winLink) markLost() {
	l.lostOnce.Do(func() { close(l.lost) })
}

// addHandle records one event registration.
func (l *winLink) addHandle(handle winrt.Handle) {
	l.handleMu.Lock()
	l.handles = append(l.handles, handle)
	l.handleMu.Unlock()
}

// MTU returns the ATT MTU of the link.
func (l *winLink) MTU() int { return int(l.mtu.Load()) }

// MTUChanged returns the ATT MTU changes of the link.
func (l *winLink) MTUChanged() <-chan int { return l.mtuChan }

// Downlink returns the downlink values of the link.
func (l *winLink) Downlink() <-chan []byte { return l.downlink }

// Control returns the control values of the link.
func (l *winLink) Control() <-chan []byte { return l.control }

// LinkLost is closed when the platform reports a disconnect.
func (l *winLink) LinkLost() <-chan struct{} { return l.lost }

// WriteUplink writes one fragment without a response.
func (l *winLink) WriteUplink(ctx context.Context, value []byte) error {
	return l.write(ctx, centralUUIDUplink, value, centralWriteNoResponse)
}

// WriteControl writes one control value with a response.
func (l *winLink) WriteControl(ctx context.Context, value []byte) error {
	return l.write(ctx, centralUUIDControl, value, centralWriteWithResponse)
}

// write sends one value to a characteristic through its IGattCharacteristic3
// view.
func (l *winLink) write(ctx context.Context, id winrt.GUID, value []byte, option int32) error {
	l.writeMu.Lock()
	defer l.writeMu.Unlock()

	if l.closed.Load() {
		return corebt.ErrClosed
	}
	characteristic, ok := l.chars3[id]
	if !ok {
		return errCharacteristicMissing
	}
	buffer, err := l.writer.buffer(value)
	if err != nil {
		return mapCentralError(err)
	}
	defer centralClose(buffer)

	operation, err := centralCallObject(characteristic, centralSlotCharWriteResultOption, iidCentralWriteResult,
		winrt.ObjectArg(buffer), winrt.Int32Arg(option))
	if err != nil {
		return mapCentralError(err)
	}
	result, err := centralAwaitObject(ctx, operation, iidCentralWriteResult)
	if err != nil {
		return mapCentralError(err)
	}
	defer centralClose(result)

	status, err := centralInt32(result, centralSlotWriteStatus)
	if err != nil {
		return mapCentralError(err)
	}
	if status != centralGATTSuccess {
		return errGATTStatus
	}
	return nil
}

// Close releases the events, the workers and the WinRT objects of the link.
func (l *winLink) Close() error {
	l.closeOnce.Do(func() {
		l.closed.Store(true)
		l.writeMu.Lock()
		defer l.writeMu.Unlock()
		close(l.done)

		l.handleMu.Lock()
		handles := l.handles
		l.handles = nil
		l.handleMu.Unlock()
		for _, handle := range handles {
			_ = handle.Release()
		}
		l.workers.Wait()
		drainValues(l.values)

		for _, characteristic := range l.chars3 {
			centralClose(characteristic)
		}
		for _, characteristic := range l.chars {
			centralClose(characteristic)
		}
		centralClose(l.service)
		centralClose(l.session)
		centralClose(l.device)
		if l.writer != nil {
			l.writer.Close()
		}
		if l.reader != nil {
			l.reader.Close()
		}
	})
	return nil
}

// drainValues releases the notifications that arrived after the last delivery.
func drainValues(values chan valuation) {
	for {
		select {
		case value := <-values:
			_ = value.args.Release()
		default:
			return
		}
	}
}

// winBufferWriter builds GATT values through a DataWriter.
type winBufferWriter struct {
	object winrt.Object
}

// openCentralWriter creates one DataWriter.
func openCentralWriter(rt *winrt.Runtime) (*winBufferWriter, error) {
	value, err := rt.Instance(centralClassWriter, iidCentralWriter)
	if err != nil {
		return nil, mapCentralError(err)
	}
	object, err := centralObjectOf(value)
	if err != nil {
		centralClose(value)
		return nil, err
	}
	return &winBufferWriter{object: object}, nil
}

// buffer returns one detached IBuffer with the value.
func (w *winBufferWriter) buffer(value []byte) (winrt.Object, error) {
	for _, b := range value {
		if err := w.object.Call(centralSlotWriterWriteByte, nil, winrt.Int32Arg(int32(b))); err != nil {
			return winrt.Object{}, err
		}
	}
	return centralCallObject(w.object, centralSlotWriterDetach, iidCentralBuffer)
}

// Close drops the writer.
func (w *winBufferWriter) Close() {
	if w != nil {
		centralClose(w.object)
	}
}

// winBufferReader reads the bytes of one IBuffer.
type winBufferReader struct {
	statics winrt.Object
}

// openCentralReader activates the DataReader factory.
func openCentralReader(rt *winrt.Runtime) (*winBufferReader, error) {
	value, err := rt.Activate(centralClassReader, iidCentralReaderStatics)
	if err != nil {
		return nil, mapCentralError(err)
	}
	object, err := centralObjectOf(value)
	if err != nil {
		centralClose(value)
		return nil, err
	}
	return &winBufferReader{statics: object}, nil
}

// bytes returns the content of one IBuffer.
func (r *winBufferReader) bytes(buffer winrt.Object) ([]byte, error) {
	reader, err := centralCallObject(r.statics, centralSlotReaderFromBuffer, iidCentralReader, winrt.ObjectArg(buffer))
	if err != nil {
		return nil, mapCentralError(err)
	}
	defer centralClose(reader)

	remaining, err := centralUint32(reader, centralSlotReaderRemaining)
	if err != nil {
		return nil, mapCentralError(err)
	}
	value := make([]byte, remaining)
	offset := 0
	for offset+4 <= len(value) {
		word, err := centralUint32(reader, centralSlotReaderReadUint32)
		if err != nil {
			return nil, mapCentralError(err)
		}
		value[offset] = byte(word)
		value[offset+1] = byte(word >> 8)
		value[offset+2] = byte(word >> 16)
		value[offset+3] = byte(word >> 24)
		offset += 4
	}
	for offset < len(value) {
		word, err := centralUint32(reader, centralSlotReaderReadByte)
		if err != nil {
			return nil, mapCentralError(err)
		}
		value[offset] = byte(word)
		offset++
	}
	return value, nil
}

// Close drops the reader factory.
func (r *winBufferReader) Close() {
	if r != nil {
		centralClose(r.statics)
	}
}

// awaitInt32 waits for an operation that returns a status enum.
func awaitInt32(ctx context.Context, operation winrt.Object) (int32, error) {
	handle, err := operation.Operation()
	if err != nil {
		return 0, err
	}
	out := &winrt.Int32Out{}
	err = handle.Await(ctx, out)
	return out.Value(), err
}

// centralObjectOf returns the reference of an interface value.
func centralObjectOf(value winrt.Interface) (winrt.Object, error) {
	if value == nil {
		return winrt.Object{}, errGATTStatus
	}
	object, ok := value.(winrt.Object)
	if !ok {
		return winrt.Object{}, errGATTStatus
	}
	return object, nil
}

// centralCallObject invokes a method with an interface result.
func centralCallObject(object winrt.Interface, slot uint16, iid winrt.GUID, args ...winrt.Arg) (winrt.Object, error) {
	out := &winrt.ObjectOut{IID: iid}
	if err := object.Call(slot, out, args...); err != nil {
		return winrt.Object{}, err
	}
	return centralObjectOf(out.Value())
}

// centralAwaitObject waits for an operation that returns an interface.
func centralAwaitObject(ctx context.Context, operation winrt.Object, iid winrt.GUID) (winrt.Object, error) {
	handle, err := operation.Operation()
	if err != nil {
		return winrt.Object{}, err
	}
	out := &winrt.ObjectOut{IID: iid}
	if err := handle.Await(ctx, out); err != nil {
		return winrt.Object{}, err
	}
	return centralObjectOf(out.Value())
}

// centralObject reads an interface property.
func centralObject(object winrt.Interface, slot uint16, iid winrt.GUID) (winrt.Object, error) {
	return centralCallObject(object, slot, iid)
}

// centralInt32 reads a 32-bit property.
func centralInt32(object winrt.Interface, slot uint16) (int32, error) {
	out := &winrt.Int32Out{}
	if err := object.Call(slot, out); err != nil {
		return 0, err
	}
	return out.Value(), nil
}

// centralUint16 reads a 16-bit property.
func centralUint16(object winrt.Interface, slot uint16) (uint16, error) {
	out := &winrt.Uint16Out{}
	if err := object.Call(slot, out); err != nil {
		return 0, err
	}
	return out.Value(), nil
}

// centralUint32 reads a 32-bit property.
func centralUint32(object winrt.Interface, slot uint16) (uint32, error) {
	out := &winrt.Uint32Out{}
	if err := object.Call(slot, out); err != nil {
		return 0, err
	}
	return out.Value(), nil
}

// centralUint64 reads a 64-bit property.
func centralUint64(object winrt.Interface, slot uint16) (uint64, error) {
	out := &winrt.Uint64Out{}
	if err := object.Call(slot, out); err != nil {
		return 0, err
	}
	return out.Value(), nil
}

// centralVectorLen returns the number of items of a vector.
func centralVectorLen(vector winrt.Interface) (uint32, error) {
	return centralUint32(vector, centralSlotVectorSize)
}

// centralVectorObject returns one interface item of a vector.
func centralVectorObject(vector winrt.Interface, index uint32, iid winrt.GUID) (winrt.Object, error) {
	return centralCallObject(vector, centralSlotVectorAt, iid, winrt.Uint32Arg(index))
}

// centralVectorHasGUID reports whether a GUID vector carries the value.
func centralVectorHasGUID(vector winrt.Interface, want winrt.GUID) (bool, error) {
	count, err := centralVectorLen(vector)
	if err != nil {
		return false, err
	}
	for index := range count {
		out := &winrt.GUIDOut{}
		if err := vector.Call(centralSlotVectorAt, out, winrt.Uint32Arg(index)); err != nil {
			return false, err
		}
		if out.Value() == want {
			return true, nil
		}
	}
	return false, nil
}

// centralClose releases an interface and ignores a reference that is gone.
func centralClose(object winrt.Interface) {
	if object == nil {
		return
	}
	_ = object.Release()
}

// compile-time check of the client boundary.
var _ clientLink = (*winLink)(nil)
