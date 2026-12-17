//go:build windows && btspike

package bluetooth

import (
	"context"
	"crypto/sha256"
	"fmt"
	"hash"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/platform/windows/bluetooth/winrt"
)

// writeRequest is one deferred write of the peripheral.
type writeRequest struct {
	// kind is the characteristic that the peer wrote.
	kind winrt.GUID
	// args is the owned event argument of the request.
	args winrt.Object
	// deferral keeps the request valid while the worker reads it.
	deferral winrt.Object
}

// pendingNotification is one notification that the stack has not answered.
type pendingNotification struct {
	operation winrt.Object
	buffer    winrt.Object
}

// peripheral is the GATT server of the spike.
type peripheral struct {
	rt       *winrt.Runtime
	provider winrt.Object
	service  winrt.Object
	chars    map[winrt.GUID]winrt.Object
	writer   *dataWriter
	reader   *dataReader
	logf     func(string, ...any)

	window int
	stop   chan struct{}

	uplink   chan []byte
	control  chan []byte
	requests chan writeRequest
	handles  []winrt.Handle
	workers  sync.WaitGroup

	mu               sync.Mutex
	maxPdu           int
	peerPayload      int
	maxNotification  int
	subscribed       int
	notificationSize []int
	receivedBytes    int
	receivedSum      [sha256.Size]byte
	receivedHash     hash.Hash
	peerUplinkBytes  int
	peerUplinkSum    [sha256.Size]byte

	notifications  atomic.Int64
	notifyFailures atomic.Int64
	statusChanges  atomic.Int32
	advertised     atomic.Bool
	handshakes     atomic.Int32
	bulkSent       atomic.Int32
	lastBulkBytes  int
}

// startPeripheral publishes the service and starts advertising it.
func startPeripheral(ctx context.Context, rt *winrt.Runtime, window int, logf func(string, ...any)) (*peripheral, error) {
	server := &peripheral{
		rt:           rt,
		chars:        make(map[winrt.GUID]winrt.Object),
		logf:         logf,
		window:       window,
		stop:         make(chan struct{}),
		uplink:       make(chan []byte, inboundLimit),
		control:      make(chan []byte, inboundLimit),
		requests:     make(chan writeRequest, inboundLimit),
		receivedHash: sha256.New(),
	}
	if err := server.publish(ctx); err != nil {
		server.close()
		return nil, err
	}
	started := time.Now()
	if err := server.advertise(); err != nil {
		server.close()
		return nil, err
	}
	logf("advertising the service after %s with window %d",
		time.Since(started).Round(time.Millisecond), window)
	return server, nil
}

// publish creates the provider, the service and the characteristics.
func (p *peripheral) publish(ctx context.Context) error {
	statics, err := activate(p.rt, "Windows.Devices.Bluetooth.GenericAttributeProfile.GattServiceProvider", iidGattServiceProviderStatics)
	if err != nil {
		return fmt.Errorf("activate provider: %w", err)
	}
	defer closeObject(statics)

	operation, err := invokeObject(statics, slotProviderStaticsCreate, iidGattServiceProviderResult, winrt.GUIDArg(serviceUUID))
	if err != nil {
		return fmt.Errorf("create provider: %w", err)
	}
	result, err := awaitObject(ctx, operation, iidGattServiceProviderResult)
	if err != nil {
		return fmt.Errorf("create provider: %w", err)
	}
	if code, codeErr := propInt32(result, slotProviderResultError); codeErr == nil && code != 0 {
		return fmt.Errorf("create provider: %s", bluetoothErrorText(code))
	}
	p.provider, err = propObject(result, slotProviderResultProvider, iidGattServiceProvider)
	if err != nil {
		return fmt.Errorf("create provider: %w", err)
	}
	p.service, err = propObject(p.provider, slotProviderService, iidGattLocalService)
	if err != nil {
		return fmt.Errorf("service: %w", err)
	}
	if p.writer, err = openDataWriter(p.rt); err != nil {
		return fmt.Errorf("writer: %w", err)
	}
	if p.reader, err = openDataReader(p.rt); err != nil {
		return fmt.Errorf("reader: %w", err)
	}
	if err := p.watchStatus(); err != nil {
		return err
	}
	for _, entry := range []struct {
		id         winrt.GUID
		properties uint32
		static     bool
	}{
		{metadataUUID, propertyRead, true},
		{uplinkUUID, propertyWrite | propertyWriteWithoutResp, false},
		{downlinkUUID, propertyNotify, false},
		{controlUUID, propertyWrite | propertyIndicate, false},
	} {
		if err := p.createCharacteristic(ctx, entry.id, entry.properties, entry.static); err != nil {
			return err
		}
	}
	if err := p.watchWrites(); err != nil {
		return err
	}
	p.workers.Go(func() { p.serveWrites(ctx) })
	p.workers.Go(func() { p.serveControl(ctx) })
	p.workers.Go(func() { p.receiveUplink(ctx) })
	return nil
}

// createCharacteristic adds one characteristic to the service.
func (p *peripheral) createCharacteristic(ctx context.Context, id winrt.GUID, properties uint32, static bool) error {
	parameters, err := instance(p.rt, "Windows.Devices.Bluetooth.GenericAttributeProfile.GattLocalCharacteristicParameters", iidGattLocalCharacteristicPar)
	if err != nil {
		return fmt.Errorf("parameters: %w", err)
	}
	defer closeObject(parameters)
	if err := invoke(parameters, slotParametersSetProperties, winrt.Uint32Arg(properties)); err != nil {
		return fmt.Errorf("properties: %w", err)
	}
	if static {
		buffer, bufferErr := p.writer.bufferValue(metadataValue())
		if bufferErr != nil {
			return fmt.Errorf("metadata value: %w", bufferErr)
		}
		defer closeObject(buffer)
		if err := invoke(parameters, slotParametersSetStaticValue, winrt.ObjectArg(buffer)); err != nil {
			return fmt.Errorf("metadata value: %w", err)
		}
	}
	operation, err := invokeObject(p.service, slotLocalServiceCreateCharacteristic, iidGattLocalCharacteristicRes,
		winrt.GUIDArg(id), winrt.ObjectArg(parameters))
	if err != nil {
		return fmt.Errorf("create characteristic: %w", err)
	}
	result, err := awaitObject(ctx, operation, iidGattLocalCharacteristicRes)
	if err != nil {
		return fmt.Errorf("create characteristic: %w", err)
	}
	if code, codeErr := propInt32(result, slotLocalCharacteristicResultError); codeErr == nil && code != 0 {
		return fmt.Errorf("create characteristic: %s", bluetoothErrorText(code))
	}
	characteristic, err := propObject(result, slotLocalCharacteristicResultChar, iidGattLocalCharacteristic)
	if err != nil {
		return fmt.Errorf("create characteristic: %w", err)
	}
	p.chars[id] = characteristic
	return nil
}

// watchStatus records the advertisement status changes of the provider.
func (p *peripheral) watchStatus() error {
	handle, err := p.provider.Subscribe(
		winrt.Event{Add: slotProviderStatusChanged, Remove: slotProviderRemoveStatus},
		func(_, _ winrt.Object) { p.statusChanges.Add(1) })
	if err != nil {
		return fmt.Errorf("status event: %w", err)
	}
	p.handles = append(p.handles, handle)
	return nil
}

// watchWrites registers the write handlers of the uplink and the control
// characteristic.
func (p *peripheral) watchWrites() error {
	for _, id := range []winrt.GUID{uplinkUUID, controlUUID} {
		characteristic, ok := p.chars[id]
		if !ok {
			return ErrSpike("the characteristic is missing")
		}
		kind := id
		handle, err := characteristic.Subscribe(
			winrt.Event{Add: slotLocalCharacteristicWriteRequested, Remove: slotLocalCharacteristicWriteRequested + 1},
			func(_, args winrt.Object) { p.deferWrite(kind, args) })
		if err != nil {
			return fmt.Errorf("write event: %w", err)
		}
		p.handles = append(p.handles, handle)
	}
	return nil
}

// deferWrite takes a deferral for one write request so that the worker answers
// it after the callback returned.
func (p *peripheral) deferWrite(id winrt.GUID, args winrt.Object) {
	out := &winrt.ObjectOut{}
	if err := p.rt.CallBorrowed(args, slotWriteArgsGetDeferral, out); err != nil {
		return
	}
	deferral, err := objectOf(out.Value())
	if err != nil {
		return
	}
	owned, err := p.rt.Own(args)
	if err != nil {
		closeObject(deferral)
		return
	}
	object, ok := owned.(winrt.Object)
	if !ok {
		closeObject(deferral)
		return
	}
	select {
	case p.requests <- writeRequest{kind: id, args: object, deferral: deferral}:
	default:
		closeObject(deferral)
		closeObject(object)
	}
}

// serveWrites answers the deferred write requests.
func (p *peripheral) serveWrites(ctx context.Context) {
	for {
		select {
		case <-p.stop:
			return
		case request := <-p.requests:
			value, err := p.readWrite(ctx, request)
			_ = invoke(request.deferral, slotDeferralComplete)
			closeObject(request.deferral)
			closeObject(request.args)
			if err != nil || len(value) == 0 {
				continue
			}
			queue := p.uplink
			if request.kind == controlUUID {
				queue = p.control
			}
			select {
			case queue <- value:
			default:
			}
		}
	}
}

// readWrite reads one value of a write request and answers it.
func (p *peripheral) readWrite(ctx context.Context, request writeRequest) ([]byte, error) {
	operation, err := invokeObject(request.args, slotWriteArgsGetRequestAsync, iidGattWriteRequest)
	if err != nil {
		return nil, err
	}
	write, err := awaitObject(ctx, operation, iidGattWriteRequest)
	if err != nil {
		return nil, err
	}
	defer closeObject(write)

	buffer, err := propObject(write, slotWriteRequestValue, iidBuffer)
	if err != nil {
		return nil, err
	}
	defer closeObject(buffer)
	value, err := p.reader.bytes(buffer)
	if err != nil {
		return nil, err
	}
	if err := invoke(write, slotWriteRequestRespond); err != nil {
		return nil, err
	}
	return value, nil
}

// serveControl answers the handshake and the bulk requests of the peer.
func (p *peripheral) serveControl(ctx context.Context) {
	for {
		select {
		case <-p.stop:
			return
		case value := <-p.control:
			p.handleControl(ctx, value)
		}
	}
}

// handleControl runs one control message.
func (p *peripheral) handleControl(ctx context.Context, value []byte) {
	switch value[0] {
	case controlMTUReport:
		if payload, ok := parseMTUReport(value); ok {
			p.setPeerPayload(payload)
		}
	case controlHello:
		p.refreshClients()
		p.handshakes.Add(1)
		if err := p.notifyCharacteristic(ctx, controlUUID, helloAck(p.payload())); err != nil {
			p.logf("handshake answer: %v", err)
		}
	case controlBulkDone:
		if length, sum, ok := parseBulkReport(value); ok {
			p.mu.Lock()
			p.peerUplinkBytes = length
			p.peerUplinkSum = sum
			p.mu.Unlock()
		}
	case controlStartBulk:
		if len(value) < 5 {
			return
		}
		size := int(value[1])<<24 | int(value[2])<<16 | int(value[3])<<8 | int(value[4])
		p.sendBulk(ctx, size)
	}
}

// setPeerPayload records the ATT payload that the central reported.
func (p *peripheral) setPeerPayload(payload int) {
	p.mu.Lock()
	p.peerPayload = payload
	p.mu.Unlock()
}

// sendBulk sends the fixed payload over the downlink within the notification
// window of the server.
func (p *peripheral) sendBulk(ctx context.Context, size int) {
	p.refreshClients()
	payload := fixedPayload(size)
	fragments, err := splitDatagrams(payload, p.payload())
	if err != nil {
		p.logf("downlink split: %v", err)
		return
	}
	started := time.Now()
	pending := make([]pendingNotification, 0, p.window)
	for _, fragment := range fragments {
		if len(pending) >= p.window {
			p.drain(ctx, pending[:1])
			pending = append(pending[:0], pending[1:]...)
		}
		notification, notifyErr := p.startNotification(fragment)
		if notifyErr != nil {
			p.notifyFailures.Add(1)
			continue
		}
		pending = append(pending, notification)
	}
	for len(pending) > 0 {
		p.drain(ctx, pending[:1])
		pending = append(pending[:0], pending[1:]...)
	}
	elapsed := time.Since(started)
	p.logf("downlink: %d bytes in %d fragments, %.3f KiB/s, %d failures",
		len(payload), len(fragments), throughputKiBS(len(payload), elapsed), p.notifyFailures.Load())
	p.mu.Lock()
	p.lastBulkBytes = len(payload)
	p.mu.Unlock()
	p.bulkSent.Add(1)
	sum := sha256.Sum256(payload)
	report := bulkReport(controlBulkReply, len(payload), len(fragments), elapsed, sum)
	if err := p.notifyCharacteristic(ctx, controlUUID, report); err != nil {
		p.notifyFailures.Add(1)
	}
}

// startNotification hands one fragment to the stack.
func (p *peripheral) startNotification(value []byte) (pendingNotification, error) {
	characteristic, ok := p.chars[downlinkUUID]
	if !ok {
		return pendingNotification{}, ErrSpike("the downlink characteristic is missing")
	}
	buffer, err := p.writer.bufferValue(value)
	if err != nil {
		return pendingNotification{}, err
	}
	operation, err := invokeObject(characteristic, slotLocalCharacteristicNotify, iidGattClientNotification, winrt.ObjectArg(buffer))
	if err != nil {
		closeObject(buffer)
		return pendingNotification{}, err
	}
	return pendingNotification{operation: operation, buffer: buffer}, nil
}

// drain waits for the oldest notification and records its result.
func (p *peripheral) drain(ctx context.Context, pending []pendingNotification) {
	for _, notification := range pending {
		waitCtx, cancel := context.WithTimeout(ctx, writeTimeout)
		result, err := awaitObject(waitCtx, notification.operation, iidGattClientNotification)
		cancel()
		p.notifications.Add(1)
		if err != nil {
			p.notifyFailures.Add(1)
		} else if status, statusErr := propInt32(result, slotNotificationResultStatus); statusErr != nil || status != gattStatusSuccess {
			p.notifyFailures.Add(1)
		}
		if result.Valid() {
			closeObject(result)
		}
		closeObject(notification.buffer)
	}
}

// notifyCharacteristic sends one value over a characteristic of the service.
func (p *peripheral) notifyCharacteristic(ctx context.Context, id winrt.GUID, value []byte) error {
	characteristic, ok := p.chars[id]
	if !ok {
		return ErrSpike("the characteristic is missing")
	}
	buffer, err := p.writer.bufferValue(value)
	if err != nil {
		return err
	}
	defer closeObject(buffer)
	operation, err := invokeObject(characteristic, slotLocalCharacteristicNotify, iidGattClientNotification, winrt.ObjectArg(buffer))
	if err != nil {
		return err
	}
	waitCtx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	result, err := awaitObject(waitCtx, operation, iidGattClientNotification)
	if err != nil {
		return err
	}
	defer closeObject(result)
	status, err := propInt32(result, slotNotificationResultStatus)
	if err != nil {
		return err
	}
	p.notifications.Add(1)
	if status != gattStatusSuccess {
		p.notifyFailures.Add(1)
		return fmt.Errorf("notify: %s", statusText(status))
	}
	return nil
}

// advertise starts advertising the service.
func (p *peripheral) advertise() error {
	parameters, err := instance(p.rt, "Windows.Devices.Bluetooth.GenericAttributeProfile.GattServiceProviderAdvertisingParameters", iidGattAdvertisingParameters)
	if err != nil {
		return fmt.Errorf("advertising parameters: %w", err)
	}
	defer closeObject(parameters)
	if err := invoke(parameters, slotAdvertisingSetIsConnectable, winrt.BoolArg(true)); err != nil {
		return fmt.Errorf("connectable: %w", err)
	}
	if err := invoke(parameters, slotAdvertisingSetIsDiscoverable, winrt.BoolArg(true)); err != nil {
		return fmt.Errorf("discoverable: %w", err)
	}
	if err := invoke(p.provider, slotProviderStartWithParams, winrt.ObjectArg(parameters)); err != nil {
		return fmt.Errorf("start advertising: %w", err)
	}
	p.advertised.Store(true)
	return nil
}

// advertisementResult returns what the OS reported about the advertisement.
func (p *peripheral) advertisementResult() advertisementResult {
	result := advertisementResult{
		IsDiscoverable: true,
		IsConnectable:  true,
		StatusChanges:  int(p.statusChanges.Load()),
	}
	if status, err := propInt32(p.provider, slotProviderAdvertisement); err == nil {
		result.Status = advertisementStatusText(status)
		result.StartedWithoutAllData = status == advertisementStatusNoData
	}
	return result
}

// refreshClients reads the ATT MTU and the notification size of the clients
// that subscribed to the downlink or wrote to the control characteristic.
func (p *peripheral) refreshClients() {
	var (
		mtu         int
		limit       int
		sizes       []int
		clientCount int
	)
	for _, id := range []winrt.GUID{downlinkUUID, controlUUID} {
		characteristic, ok := p.chars[id]
		if !ok {
			continue
		}
		clients, err := propObject(characteristic, slotLocalCharacteristicClients, iidVectorView)
		if err != nil {
			continue
		}
		length, lengthErr := vectorLen(clients)
		if lengthErr == nil {
			clientCount = max(clientCount, int(length))
		}
		for index := range length {
			client, clientErr := vectorObject(clients, index, iidGattSubscribedClient)
			if clientErr != nil {
				continue
			}
			if size, sizeErr := propUint16(client, slotSubscribedClientMaxNotificationSize); sizeErr == nil {
				sizes = append(sizes, int(size))
				if limit == 0 || int(size) < limit {
					limit = int(size)
				}
			}
			if session, sessionErr := propObject(client, slotSubscribedClientSession, iidGattSession); sessionErr == nil {
				if value, valueErr := propUint16(session, slotSessionMaxPduSize); valueErr == nil && value > 0 {
					if mtu == 0 || int(value) < mtu {
						mtu = int(value)
					}
				}
				closeObject(session)
			}
			closeObject(client)
		}
		closeObject(clients)
	}
	slices.Sort(sizes)
	p.mu.Lock()
	p.subscribed = clientCount
	p.maxNotification = limit
	p.notificationSize = sizes
	if mtu > 0 {
		p.maxPdu = mtu
	}
	p.mu.Unlock()
}

// payload returns the fragment size that the peripheral sends. The peer's
// reported ATT payload bounds it, because the peripheral may not notify above
// what the central can receive; the local MTU and the notification size lower
// it further.
func (p *peripheral) payload() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.payloadLocked()
}

// payloadLocked returns the fragment size while the caller holds the mutex.
// The ATT payload that the central reported wins, because the central caps its
// reassembler with the MTU it negotiated; the local session may still report
// the 23-byte default. The notification size caps what the client accepts.
func (p *peripheral) payloadLocked() int {
	limit := p.peerPayload
	if limit <= 0 {
		limit = payloadFromMTU(p.maxPdu)
	}
	if p.maxNotification > 0 {
		limit = min(limit, p.maxNotification)
	}
	return min(max(limit, corebt.MinMTU), corebt.MaxMTU)
}

// uplinkResult returns what the peer sent and what arrived.
func (p *peripheral) uplinkResult() transferExtra {
	p.mu.Lock()
	defer p.mu.Unlock()
	extra := transferExtra{
		Direction:         "central_to_peripheral",
		ReceivedBytes:     p.receivedBytes,
		PeerReportedBytes: p.peerUplinkBytes,
	}
	extra.Intact = p.peerUplinkBytes > 0 &&
		p.receivedBytes == p.peerUplinkBytes &&
		p.receivedSum == p.peerUplinkSum
	return extra
}

// downlinkResult returns the notification counters of the peer transfer.
func (p *peripheral) downlinkResult(sent int) transferExtra {
	extra := transferExtra{
		Direction:      "peripheral_to_central",
		SentBytes:      sent,
		Notifications:  int(p.notifications.Load()),
		NotifyFailures: int(p.notifyFailures.Load()),
	}
	extra.Intact = extra.NotifyFailures == 0 && sent > 0
	return extra
}

// close releases the server.
func (p *peripheral) close() {
	select {
	case <-p.stop:
	default:
		close(p.stop)
	}
	for _, handle := range p.handles {
		_ = handle.Release()
	}
	if p.provider.Valid() {
		_ = invoke(p.provider, slotProviderStopAdvertising)
	}
	p.workers.Wait()
	for _, characteristic := range p.chars {
		closeObject(characteristic)
	}
	closeObject(p.service)
	closeObject(p.provider)
	if p.writer != nil {
		p.writer.closeBufferWriter()
	}
	if p.reader != nil {
		closeObject(p.reader.statics)
	}
}

// receiveUplink collects the fragments of the peer into datagrams. The
// fragment size of the sender is inferred from the first full fragment,
// because a peer splits with the ATT MTU it negotiated, which may differ from
// the value the peripheral reported.
func (p *peripheral) receiveUplink(ctx context.Context) {
	var reassembler *corebt.Reassembler
	for {
		select {
		case <-p.stop:
			return
		case <-ctx.Done():
			return
		case value := <-p.uplink:
			fragment, parseErr := corebt.Parse(value, corebt.MaxMTU)
			if parseErr != nil {
				continue
			}
			if reassembler == nil {
				if fragment.Last() && fragment.Number == 0 {
					continue
				}
				created, err := corebt.NewReassembler(corebt.ReassemblyConfig{MTU: len(value)})
				if err != nil {
					continue
				}
				reassembler = created
			}
			datagram, complete, pushErr := reassembler.Push(fragment)
			if pushErr != nil || !complete {
				continue
			}
			p.mu.Lock()
			p.receivedBytes += len(datagram)
			_, _ = p.receivedHash.Write(datagram)
			copy(p.receivedSum[:], p.receivedHash.Sum(nil))
			p.mu.Unlock()
		}
	}
}

// metadataValue returns the eight metadata bytes of the shared contract.
func metadataValue() []byte {
	return []byte{1, 0, 0, 20, 0x05, 0xAC, 8, 10}
}

// bluetoothErrorText names a BluetoothError value.
func bluetoothErrorText(code int32) string {
	switch code {
	case 0:
		return "success"
	case 1:
		return "radio_not_available"
	case 2:
		return "resource_in_use"
	case 3:
		return "device_not_connected"
	case 5:
		return "disabled_by_policy"
	case 6:
		return "not_supported"
	case 7:
		return "disabled_by_user"
	case 8:
		return "consent_required"
	case 9:
		return "transport_not_supported"
	}
	return fmt.Sprintf("bluetooth_error_%d", code)
}

// advertisementStatusText names a GattServiceProviderAdvertisementStatus.
func advertisementStatusText(status int32) string {
	switch status {
	case 0:
		return "created"
	case 1:
		return "stopped"
	case advertisementStatusStarted:
		return "started"
	case 3:
		return "aborted"
	case advertisementStatusNoData:
		return "started_without_all_advertisement_data"
	}
	return fmt.Sprintf("advertisement_status_%d", status)
}
