//go:build windows && btspike

package bluetooth

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/internal/btspike"
	"github.com/lebe-dev/unison/platform/windows/bluetooth/winrt"
)

// central is one GATT client link of the spike.
type central struct {
	rt      *winrt.Runtime
	device  winrt.Object
	service winrt.Object
	session winrt.Object
	chars   map[winrt.GUID]winrt.Object
	writer  *dataWriter
	reader  *dataReader

	mtu         int
	peerPayload int
	setup       time.Duration
	pduChanges  atomic.Int32

	downlink chan []byte
	control  chan []byte
	handles  []winrt.Handle
	workers  sync.WaitGroup
	stop     chan struct{}
	dropped  atomic.Int64
}

// advertisement is one advertisement that the local watcher received.
type advertisement struct {
	// address is the link address of the advertiser. It is never logged.
	address uint64
	// adType is the BluetoothLEAdvertisementType of the event.
	adType int32
	// service reports that a section carries the service UUID.
	service bool
	// localName reports that a section carries a local name.
	localName bool
	// sections lists the advertisement data types in order.
	sections []string
}

// scanForService watches the local adapter until an advertisement of the
// shared service arrives.
func scanForService(ctx context.Context, rt *winrt.Runtime, wait time.Duration, logf func(string, ...any)) (advertisement, error) {
	deadline := time.Now().Add(wait)
	attempts := 0
	for time.Now().Before(deadline) {
		attempts++
		found, err := watchAdvertisement(ctx, rt, min(wait, 20*time.Second), func(ad advertisement) bool {
			return ad.service
		})
		if err == nil {
			return found, nil
		}
		if ctx.Err() != nil {
			return advertisement{}, ctx.Err()
		}
		if attempts%5 == 0 {
			logf("scan attempt %d: %v", attempts, err)
		}
	}
	return advertisement{}, ErrNoPeer
}

// ownAdvertisement watches the local adapter for the advertisement of this
// process and reports what the local watcher receives, if anything.
func ownAdvertisement(ctx context.Context, rt *winrt.Runtime, wait time.Duration) (advertisement, bool) {
	found, err := watchAdvertisement(ctx, rt, wait, func(ad advertisement) bool { return ad.service })
	if err != nil {
		return advertisement{}, false
	}
	return found, true
}

// watchAdvertisement starts one watcher and returns the first advertisement
// that match accepts.
func watchAdvertisement(
	ctx context.Context,
	rt *winrt.Runtime,
	wait time.Duration,
	match func(advertisement) bool,
) (advertisement, error) {
	watcher, err := instance(rt, "Windows.Devices.Bluetooth.Advertisement.BluetoothLEAdvertisementWatcher", iidAdvertisementWatcher)
	if err != nil {
		return advertisement{}, err
	}
	defer closeObject(watcher)
	reader, err := openDataReader(rt)
	if err != nil {
		return advertisement{}, err
	}
	defer closeObject(reader.statics)

	received := make(chan winrt.Object, inboundLimit)
	handle, err := watcher.Subscribe(
		winrt.Event{Add: slotWatcherReceived, Remove: slotWatcherRemoveReceied},
		func(_, args winrt.Object) {
			owned, ownErr := rt.Own(args)
			if ownErr != nil {
				return
			}
			object, ok := owned.(winrt.Object)
			if !ok {
				return
			}
			select {
			case received <- object:
			default:
			}
		})
	if err != nil {
		return advertisement{}, err
	}
	defer func() { _ = handle.Release() }()
	if err := invoke(watcher, slotWatcherSetScanMode, winrt.Int32Arg(advertisementScanActive)); err != nil {
		return advertisement{}, err
	}
	if err := invoke(watcher, slotWatcherStart); err != nil {
		return advertisement{}, err
	}
	defer func() { _ = invoke(watcher, slotWatcherStop) }()

	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	for {
		select {
		case <-ctx.Done():
			return advertisement{}, ctx.Err()
		case <-deadline.C:
			return advertisement{}, ErrNoPeer
		case args := <-received:
			ad, parseErr := parseAdvertisement(reader, args)
			closeObject(args)
			if parseErr != nil {
				continue
			}
			if match(ad) {
				return ad, nil
			}
		}
	}
}

// parseAdvertisement reads the sections of one received advertisement.
func parseAdvertisement(reader *dataReader, args winrt.Object) (advertisement, error) {
	address, err := propUint64(args, slotAdvertisementArgsAddress)
	if err != nil {
		return advertisement{}, err
	}
	adType, err := propInt32(args, slotAdvertisementArgsType)
	if err != nil {
		return advertisement{}, err
	}
	body, err := propObject(args, slotAdvertisementArgsBody, iidAdvertisement)
	if err != nil {
		return advertisement{}, err
	}
	defer closeObject(body)

	sections, err := propObject(body, slotAdvertisementSections, iidVectorView)
	if err != nil {
		return advertisement{}, err
	}
	defer closeObject(sections)

	count, err := vectorLen(sections)
	if err != nil {
		return advertisement{}, err
	}
	ad := advertisement{address: address, adType: adType}
	for index := range count {
		section, sectionErr := vectorObject(sections, index, iidAdvertisementSection)
		if sectionErr != nil {
			return advertisement{}, sectionErr
		}
		dataType, typeErr := propUint32(section, slotAdvertisementSectionType)
		if typeErr == nil {
			ad.sections = append(ad.sections, fmt.Sprintf("0x%02x", dataType))
			if dataType == 0x06 || dataType == 0x07 {
				if value, valueErr := reader.sectionValue(section); valueErr == nil && carriesServiceUUID(value) {
					ad.service = true
				}
			}
			if dataType == 0x08 || dataType == 0x09 {
				ad.localName = true
			}
		}
		closeObject(section)
	}
	return ad, nil
}

// sectionValue returns the bytes of one advertisement data section.
func (r *dataReader) sectionValue(section winrt.Object) ([]byte, error) {
	value, err := propObject(section, slotAdvertisementSectionData, iidBuffer)
	if err != nil {
		return nil, err
	}
	defer closeObject(value)
	return r.bytes(value)
}

// carriesServiceUUID reports whether a 128-bit UUID list contains the service
// of the shared contract.
func carriesServiceUUID(value []byte) bool {
	want := littleEndian(serviceUUID)
	for offset := 0; offset+16 <= len(value); offset += 16 {
		if slices.Equal(value[offset:offset+16], want[:]) {
			return true
		}
	}
	return false
}

// littleEndian returns the wire form of a GUID as the advertisement lists it.
func littleEndian(id winrt.GUID) [16]byte {
	var value [16]byte
	value[0] = byte(id.Data1)
	value[1] = byte(id.Data1 >> 8)
	value[2] = byte(id.Data1 >> 16)
	value[3] = byte(id.Data1 >> 24)
	value[4] = byte(id.Data2)
	value[5] = byte(id.Data2 >> 8)
	value[6] = byte(id.Data3)
	value[7] = byte(id.Data3 >> 8)
	copy(value[8:], id.Data4[:])
	return value
}

// connectCentral opens the GATT client to the peripheral at address and
// measures the setup time from the first scan to the subscription.
func connectCentral(
	ctx context.Context,
	rt *winrt.Runtime,
	address uint64,
	logf func(string, ...any),
) (*central, error) {
	link := &central{
		rt:       rt,
		chars:    make(map[winrt.GUID]winrt.Object),
		downlink: make(chan []byte, inboundLimit),
		control:  make(chan []byte, inboundLimit),
		stop:     make(chan struct{}),
	}
	started := time.Now()

	statics, err := activate(rt, "Windows.Devices.Bluetooth.BluetoothLEDevice", iidBluetoothLEDeviceStatics)
	if err != nil {
		return nil, fmt.Errorf("activate device statics: %w", err)
	}
	defer closeObject(statics)

	operation, err := invokeObject(statics, slotDeviceStaticsFromAddress, iidBluetoothLEDevice, winrt.Uint64Arg(address))
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	link.device, err = awaitObject(ctx, operation, iidBluetoothLEDevice)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}

	device3, err := link.device.QueryInterface(iidBluetoothLEDevice3)
	if err != nil {
		link.close()
		return nil, fmt.Errorf("device interface: %w", err)
	}
	defer closeObject(device3)

	operation, err = invokeObject(device3, slotDevice3ServicesForUUID, iidGattDeviceServicesResult,
		winrt.GUIDArg(serviceUUID))
	if err != nil {
		link.close()
		return nil, fmt.Errorf("discover services: %w", err)
	}
	result, err := awaitObject(ctx, operation, iidGattDeviceServicesResult)
	if err != nil {
		link.close()
		return nil, fmt.Errorf("discover services: %w", err)
	}
	status, err := propInt32(result, slotServicesResultStatus)
	if err != nil {
		link.close()
		return nil, fmt.Errorf("discover services: %w", err)
	}
	if status != gattStatusSuccess {
		link.close()
		return nil, fmt.Errorf("discover services: %s", statusText(status))
	}
	services, err := propObject(result, slotServicesResultServices, iidVectorView)
	if err != nil {
		link.close()
		return nil, fmt.Errorf("discover services: %w", err)
	}
	count, err := vectorLen(services)
	if err != nil || count == 0 {
		link.close()
		return nil, fmt.Errorf("discover services: %w", ErrSpike("the service is missing"))
	}
	link.service, err = vectorObject(services, 0, iidGattDeviceService)
	if err != nil {
		link.close()
		return nil, fmt.Errorf("discover services: %w", err)
	}

	service3, err := link.service.QueryInterface(iidGattDeviceService3)
	if err != nil {
		link.close()
		return nil, fmt.Errorf("service interface: %w", err)
	}
	defer closeObject(service3)
	link.session, err = propObject(service3, slotServiceSession, iidGattSession)
	if err != nil {
		link.close()
		return nil, fmt.Errorf("session: %w", err)
	}
	if err := invoke(link.session, slotSessionSetMaintain, winrt.BoolArg(true)); err != nil {
		logf("maintain connection: %v", err)
	}

	for _, id := range []winrt.GUID{uplinkUUID, downlinkUUID, controlUUID} {
		if err := link.discoverCharacteristic(ctx, service3, id); err != nil {
			link.close()
			return nil, err
		}
	}
	if err := link.subscribe(ctx); err != nil {
		link.close()
		return nil, err
	}
	if err := link.settleMTU(ctx); err != nil {
		link.close()
		return nil, err
	}
	link.setup = time.Since(started)
	logf("link: att mtu %d, payload %d, setup %s", link.mtu, payloadFromMTU(link.mtu), link.setup.Round(time.Millisecond))
	return link, nil
}

// discoverCharacteristic finds one characteristic of the service.
func (c *central) discoverCharacteristic(ctx context.Context, service3 winrt.Interface, id winrt.GUID) error {
	operation, err := invokeObject(service3, slotServiceCharacteristicsForUUID, iidGattCharacteristicsResult, winrt.GUIDArg(id))
	if err != nil {
		return fmt.Errorf("discover characteristic: %w", err)
	}
	result, err := awaitObject(ctx, operation, iidGattCharacteristicsResult)
	if err != nil {
		return fmt.Errorf("discover characteristic: %w", err)
	}
	status, err := propInt32(result, slotCharacteristicsStatus)
	if err != nil {
		return fmt.Errorf("discover characteristic: %w", err)
	}
	if status != gattStatusSuccess {
		return fmt.Errorf("discover characteristic: %s", statusText(status))
	}
	list, err := propObject(result, slotCharacteristicsList, iidVectorView)
	if err != nil {
		return fmt.Errorf("discover characteristic: %w", err)
	}
	count, err := vectorLen(list)
	if err != nil || count == 0 {
		return fmt.Errorf("discover characteristic: %w", ErrSpike("the characteristic is missing"))
	}
	characteristic, err := vectorObject(list, 0, iidGattCharacteristic)
	if err != nil {
		return fmt.Errorf("discover characteristic: %w", err)
	}
	c.chars[id] = characteristic
	return nil
}

// subscribe enables the downlink notifications and the control indications.
func (c *central) subscribe(ctx context.Context) error {
	if c.writer == nil {
		writer, err := openDataWriter(c.rt)
		if err != nil {
			return fmt.Errorf("writer: %w", err)
		}
		c.writer = writer
	}
	if c.reader == nil {
		reader, err := openDataReader(c.rt)
		if err != nil {
			return fmt.Errorf("reader: %w", err)
		}
		c.reader = reader
	}
	for _, entry := range []struct {
		id    winrt.GUID
		queue chan []byte
	}{{downlinkUUID, c.downlink}, {controlUUID, c.control}} {
		characteristic, ok := c.chars[entry.id]
		if !ok {
			return ErrSpike("the characteristic is missing")
		}
		if err := c.configureCCCD(ctx, characteristic); err != nil {
			return err
		}
		if err := c.watch(characteristic, entry.queue); err != nil {
			return err
		}
	}
	if err := c.watchPDU(); err != nil {
		return err
	}
	return nil
}

// configureCCCD subscribes the characteristic with the value that its
// properties allow.
func (c *central) configureCCCD(ctx context.Context, characteristic winrt.Object) error {
	properties, err := propUint32(characteristic, slotCharacteristicProperties)
	if err != nil {
		return fmt.Errorf("properties: %w", err)
	}
	value := cccdNotify
	if properties&propertyIndicate != 0 {
		value = cccdIndicate
	}
	operation, err := invokeObject(characteristic, slotCharacteristicWriteCCCDAsync, winrt.GUID{}, winrt.Int32Arg(value))
	if err != nil {
		return fmt.Errorf("subscribe: %w", err)
	}
	status, err := awaitStatus(ctx, operation)
	if err != nil {
		return fmt.Errorf("subscribe: %w", err)
	}
	if status != gattStatusSuccess {
		return fmt.Errorf("subscribe: %s", statusText(status))
	}
	return nil
}

// watch forwards the value changes of one characteristic to a queue.
func (c *central) watch(characteristic winrt.Object, out chan<- []byte) error {
	queue := make(chan winrt.Object, inboundLimit)
	handle, err := characteristic.Subscribe(
		winrt.Event{Add: slotCharacteristicValueChanged, Remove: slotCharacteristicRemoveValueChanged},
		func(_, args winrt.Object) {
			owned, ownErr := c.rt.Own(args)
			if ownErr != nil {
				return
			}
			object, ok := owned.(winrt.Object)
			if !ok {
				return
			}
			select {
			case queue <- object:
			default:
				c.dropped.Add(1)
				closeObject(object)
			}
		})
	if err != nil {
		return fmt.Errorf("event: %w", err)
	}
	c.handles = append(c.handles, handle)

	c.workers.Go(func() {
		for {
			select {
			case <-c.stop:
				return
			case args := <-queue:
				value, valueErr := c.readValue(args)
				closeObject(args)
				if valueErr != nil {
					continue
				}
				select {
				case out <- value:
				default:
					c.dropped.Add(1)
				}
			}
		}
	})
	return nil
}

// readValue returns the characteristic value of one event argument.
func (c *central) readValue(args winrt.Object) ([]byte, error) {
	buffer, err := propObject(args, slotValueChangedValue, iidBuffer)
	if err != nil {
		return nil, err
	}
	defer closeObject(buffer)
	return c.reader.bytes(buffer)
}

// watchPDU counts the ATT MTU changes of the session.
func (c *central) watchPDU() error {
	handle, err := c.session.Subscribe(
		winrt.Event{Add: slotSessionMaxPduSizeChanged, Remove: slotSessionRemovePduSizeChanged},
		func(_, _ winrt.Object) { c.pduChanges.Add(1) })
	if err != nil {
		return fmt.Errorf("mtu event: %w", err)
	}
	c.handles = append(c.handles, handle)
	return nil
}

// readMTU reads the ATT MTU of the session.
func (c *central) readMTU() error {
	mtu, err := propUint16(c.session, slotSessionMaxPduSize)
	if err != nil {
		return fmt.Errorf("att mtu: %w", err)
	}
	if int(mtu) > c.mtu {
		c.mtu = int(mtu)
	}
	return nil
}

// settleMTU reads the ATT MTU again while it still reports the 23-byte
// default, because Windows may negotiate it during the connection instead of
// before the discovery. A link that already reports a larger MTU returns at
// once, so the connect measurement stays honest.
func (c *central) settleMTU(ctx context.Context) error {
	for range 10 {
		if err := c.readMTU(); err != nil {
			return err
		}
		if c.mtu > 23 {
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

// payload returns the fragment size of the link. The ATT payload that the
// peripheral reported wins, because the peripheral caps its reassembler with
// the MTU it negotiated; the local read may still report the 23-byte default.
func (c *central) payload() int {
	if c.peerPayload > 0 {
		return min(max(c.peerPayload, 20), 512)
	}
	return payloadFromMTU(c.mtu)
}

// write sends one value to a characteristic.
func (c *central) write(ctx context.Context, characteristic winrt.Object, value []byte, option int32) error {
	buffer, err := c.writer.bufferValue(value)
	if err != nil {
		return err
	}
	defer closeObject(buffer)
	operation, err := invokeObject(characteristic, slotCharacteristicWriteValueAsync, winrt.GUID{},
		winrt.ObjectArg(buffer), winrt.Int32Arg(option))
	if err != nil {
		return err
	}
	status, err := awaitStatus(ctx, operation)
	if err != nil {
		return err
	}
	if status != gattStatusSuccess {
		return fmt.Errorf("write: %s", statusText(status))
	}
	return nil
}

// handshake reports the ATT payload to the peripheral and waits for its
// answer.
func (c *central) handshake(ctx context.Context, logf func(string, ...any)) error {
	control, ok := c.chars[controlUUID]
	if !ok {
		return ErrSpike("the control characteristic is missing")
	}
	if err := c.write(ctx, control, mtuReport(payloadFromMTU(c.mtu)), writeWithResponse); err != nil {
		return fmt.Errorf("mtu report: %w", err)
	}
	deadline := time.Now().Add(8 * time.Second)
	nextProbe := time.Now()
	for time.Now().Before(deadline) {
		if !time.Now().Before(nextProbe) {
			if err := c.write(ctx, control, []byte{controlHello}, writeWithResponse); err != nil {
				return fmt.Errorf("hello: %w", err)
			}
			nextProbe = time.Now().Add(700 * time.Millisecond)
		}
		value, err := c.readControl(ctx, 700*time.Millisecond)
		if err != nil {
			continue
		}
		if payload, ok := parseHelloAck(value); ok {
			c.peerPayload = payload
			logf("peer: att payload %d", payload)
			return nil
		}
	}
	return ErrSpike("the peripheral did not answer the handshake")
}

// readControl waits for one control message.
func (c *central) readControl(ctx context.Context, wait time.Duration) ([]byte, error) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, context.DeadlineExceeded
	case value := <-c.control:
		return value, nil
	}
}

// sendUplink sends the payload over the uplink characteristic and measures
// what the link accepted.
func (c *central) sendUplink(ctx context.Context, payload []byte, logf func(string, ...any)) (transferExtra, error) {
	extra := transferExtra{Direction: "central_to_peripheral", SentBytes: len(payload)}
	uplink, ok := c.chars[uplinkUUID]
	if !ok {
		return extra, ErrSpike("the uplink characteristic is missing")
	}
	properties, err := propUint32(uplink, slotCharacteristicProperties)
	if err != nil {
		return extra, err
	}
	if err := c.readMTU(); err != nil {
		return extra, err
	}
	option := writeWithResponse
	if properties&propertyWriteWithoutResp != 0 {
		option = writeWithoutResponse
	}
	fragments, err := splitDatagrams(payload, c.payload())
	if err != nil {
		return extra, err
	}
	started := time.Now()
	for _, fragment := range fragments {
		if err := c.write(ctx, uplink, fragment, option); err != nil {
			extra.WriteFailures++
			logf("uplink: %v", err)
			break
		}
		extra.Writes++
	}
	elapsed := time.Since(started)
	sum := sha256.Sum256(payload)
	control, ok := c.chars[controlUUID]
	if ok {
		report := bulkReport(controlBulkDone, len(payload), len(fragments), elapsed, sum)
		if err := c.write(ctx, control, report, writeWithResponse); err != nil {
			logf("uplink report: %v", err)
		}
	}
	extra.Intact = extra.WriteFailures == 0
	logf("uplink: %d bytes in %d fragments, %.3f KiB/s, %d failures",
		len(payload), len(fragments), throughputKiBS(len(payload), elapsed), extra.WriteFailures)
	return extra, nil
}

// receiveDownlink asks the peripheral for the payload and measures what
// arrived.
func (c *central) receiveDownlink(ctx context.Context, size int, logf func(string, ...any)) (transferExtra, error) {
	extra := transferExtra{Direction: "peripheral_to_central"}
	control, ok := c.chars[controlUUID]
	if !ok {
		return extra, ErrSpike("the control characteristic is missing")
	}
	request := make([]byte, 5)
	request[0] = controlStartBulk
	request[1] = byte(size >> 24)
	request[2] = byte(size >> 16)
	request[3] = byte(size >> 8)
	request[4] = byte(size)
	if err := c.write(ctx, control, request, writeWithResponse); err != nil {
		return extra, fmt.Errorf("start bulk: %w", err)
	}

	var reassembler *corebt.Reassembler
	hasher := sha256.New()
	received := 0
	started := time.Now()
	deadline := time.Now().Add(max(3*time.Minute, time.Duration(size/(16*1024))*3*time.Second))
	for received < size && time.Now().Before(deadline) {
		fragment, readErr := c.readDownlink(ctx, 2*time.Second)
		if readErr != nil {
			if ctx.Err() != nil {
				break
			}
			continue
		}
		parsed, parseErr := corebt.Parse(fragment, corebt.MaxMTU)
		if parseErr != nil {
			return extra, fmt.Errorf("fragment: %w", parseErr)
		}
		if reassembler == nil {
			if parsed.Last() && parsed.Number == 0 {
				continue
			}
			created, err := corebt.NewReassembler(corebt.ReassemblyConfig{MTU: len(fragment)})
			if err != nil {
				return extra, err
			}
			reassembler = created
		}
		datagram, complete, pushErr := reassembler.Push(parsed)
		if pushErr != nil {
			return extra, fmt.Errorf("reassembly: %w", pushErr)
		}
		if !complete {
			continue
		}
		hasher.Write(datagram)
		received += len(datagram)
		extra.PeakReassembly = max(extra.PeakReassembly, reassembler.Stats().PeakBytes)
	}
	elapsed := time.Since(started)
	extra.ReceivedBytes = received
	extra.Intact = received == size && equalHash(hasher.Sum(nil), fixedPayload(size))
	logf("downlink: %d of %d bytes, %.3f KiB/s, intact %v",
		received, size, throughputKiBS(received, elapsed), extra.Intact)

	report, readErr := c.readControl(ctx, 10*time.Second)
	if readErr == nil && len(report) > 0 && report[0] == controlBulkReply {
		if length, _, ok := parseBulkReport(report); ok {
			extra.PeerReportedBytes = length
		}
	}
	return extra, nil
}

// readDownlink waits for one fragment of the downlink.
func (c *central) readDownlink(ctx context.Context, wait time.Duration) ([]byte, error) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		return nil, context.DeadlineExceeded
	case value := <-c.downlink:
		return value, nil
	}
}

// equalHash reports whether the hash of the received payload matches.
func equalHash(got []byte, payload []byte) bool {
	want := sha256.Sum256(payload)
	return slices.Equal(got, want[:])
}

// close releases the link.
func (c *central) close() {
	select {
	case <-c.stop:
	default:
		close(c.stop)
	}
	for _, handle := range c.handles {
		_ = handle.Release()
	}
	c.workers.Wait()
	for _, characteristic := range c.chars {
		closeObject(characteristic)
	}
	closeObject(c.service)
	closeObject(c.session)
	closeObject(c.device)
	if c.writer != nil {
		c.writer.closeBufferWriter()
	}
	if c.reader != nil {
		closeObject(c.reader.statics)
	}
}

// connectCycles measures the setup time of several scan and connect cycles.
func connectCycles(
	ctx context.Context,
	rt *winrt.Runtime,
	cycles int,
	logf func(string, ...any),
) (btspike.ConnectResult, []advertisement, error) {
	samples := make([]time.Duration, 0, cycles)
	found := make([]advertisement, 0, cycles)
	for cycle := range cycles {
		ad, err := scanForService(ctx, rt, 30*time.Second, logf)
		if err != nil {
			return btspike.ConnectResult{}, found, fmt.Errorf("scan cycle %d: %w", cycle+1, err)
		}
		found = append(found, ad)
		link, err := connectCentral(ctx, rt, ad.address, logf)
		if err != nil {
			return btspike.ConnectResult{}, found, fmt.Errorf("connect cycle %d: %w", cycle+1, err)
		}
		samples = append(samples, link.setup)
		link.close()
		logf("connect cycle %d: %s", cycle+1, link.setup.Round(time.Millisecond))
		time.Sleep(500 * time.Millisecond)
	}
	slices.Sort(samples)
	return btspike.ConnectResult{
		Samples: len(samples),
		P50MS:   milliseconds(nearestRank(samples, 50)),
		P95MS:   milliseconds(nearestRank(samples, 95)),
		MaxMS:   milliseconds(samples[len(samples)-1]),
	}, found, nil
}
