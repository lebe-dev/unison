//go:build windows && !btspike

//nolint:gosec // The WinRT ABI passes interface pointers through syscall.SyscallN.
package bluetooth

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lebe-dev/unison/platform/windows/bluetooth/winrt"
)

// protocolErrorCode is the ATT error that a rejected read or write reports.
const protocolErrorCode uint8 = 0x0d

// Runtime classes used by the GATT server.
const (
	gattClassProvider          = "Windows.Devices.Bluetooth.GenericAttributeProfile.GattServiceProvider"
	gattClassParameters        = "Windows.Devices.Bluetooth.GenericAttributeProfile.GattLocalCharacteristicParameters"
	gattClassAdvertisingParams = "Windows.Devices.Bluetooth.GenericAttributeProfile.GattServiceProviderAdvertisingParameters"
	gattClassDataWriter        = "Windows.Storage.Streams.DataWriter"
	gattClassDataReader        = "Windows.Storage.Streams.DataReader"
)

// Interface identifiers of the WinRT GATT server interfaces.
var (
	gattIIDProviderStatics   = gattGUID("31794063-5256-4054-a4f4-7bbe7755a57e")
	gattIIDProvider          = gattGUID("7822b3cd-2889-4f86-a051-3f0aed1c2760")
	gattIIDProviderResult    = gattGUID("764696d8-c53e-428c-8a48-67afe02c3ae6")
	gattIIDLocalService      = gattGUID("f513e258-f7f7-4902-b803-57fcc7d6fe83")
	gattIIDLocalChar         = gattGUID("aede376d-5412-4d74-92a8-8deb8526829c")
	gattIIDLocalCharResult   = gattGUID("7975de9b-0170-4397-9666-92f863f12ee6")
	gattIIDCharParameters    = gattGUID("faf73db4-4cff-44c7-8445-040e6ead0063")
	gattIIDAdvertising       = gattGUID("e2ce31ab-6315-4c22-9bd7-781dbc3d8d82")
	gattIIDReadRequest       = gattGUID("f1dd6535-6acd-42a6-a4bb-d789dae0043e")
	gattIIDWriteRequest      = gattGUID("aeb6a9ed-de2f-4fc2-a9a8-94ea7844f13d")
	gattIIDSubscribedClient  = gattGUID("736e9001-15a4-4ec2-9248-e3f20d463be9")
	gattIIDNotification      = gattGUID("506d5599-0112-419a-8e3b-ae21afabd2c2")
	gattIIDSession           = gattGUID("d23b5143-e04e-4c24-999c-9c256f9856b1")
	gattIIDDeviceID          = gattGUID("c17949af-57c1-4642-bcce-e6c06b20ae76")
	gattIIDVectorView        = gattGUID("bbe1fa4c-b0e3-4583-baef-1f1b2e483e56")
	gattIIDDataWriter        = gattGUID("64b89265-d341-4922-b38a-dd4af8808c4e")
	gattIIDDataReaderStatics = gattGUID("11fcbfc8-f93a-471b-b121-f379e349313c")
	gattIIDDataReader        = gattGUID("e2b50029-b4c1-4314-a4b8-fb813a2f275e")
	gattIIDBuffer            = gattGUID("905a0fe0-bc53-11df-8c49-001e4fc686da")
)

// Vtable slots of the WinRT GATT server interfaces. The layout is IUnknown
// 0-2, IInspectable 3-5, then the interface methods from slot 6.
const (
	gattSlotProviderCreate          = 6
	gattSlotProviderResultError     = 6
	gattSlotProviderResultProvider  = 7
	gattSlotProviderService         = 6
	gattSlotProviderAdvertisement   = 7
	gattSlotProviderStatusChanged   = 8
	gattSlotProviderRemoveStatus    = 9
	gattSlotProviderStartWithParams = 11
	gattSlotProviderStopAdvertising = 12

	gattSlotAdvertisingSetConnectable  = 6
	gattSlotAdvertisingSetDiscoverable = 8

	gattSlotLocalServiceCreateChar = 7
	gattSlotLocalCharResultChar    = 6
	gattSlotLocalCharResultError   = 7
	gattSlotParametersProperties   = 8
	gattSlotLocalCharClients       = 15
	gattSlotLocalCharSubscribed    = 16
	gattSlotLocalCharRemoveChanged = 17
	gattSlotLocalCharRead          = 18
	gattSlotLocalCharRemoveRead    = 19
	gattSlotLocalCharWrite         = 20
	gattSlotLocalCharRemoveWrite   = 21
	gattSlotLocalCharNotify        = 23

	gattSlotReadArgsSession     = 6
	gattSlotReadArgsRequest     = 8
	gattSlotReadRequestOffset   = 6
	gattSlotReadRequestLength   = 7
	gattSlotReadRespondValue    = 11
	gattSlotReadRespondProtocol = 12

	gattSlotWriteArgsSession    = 6
	gattSlotWriteArgsDeferral   = 7
	gattSlotWriteArgsRequest    = 8
	gattSlotWriteRequestValue   = 6
	gattSlotWriteRequestOffset  = 7
	gattSlotWriteRequestOption  = 8
	gattSlotWriteRequestRespond = 12
	gattSlotWriteRespProtocol   = 13

	gattSlotClientSession     = 6
	gattSlotClientMaxSize     = 7
	gattSlotClientSizeChanged = 8
	gattSlotClientRemoveSize  = 9

	gattSlotSessionDeviceID      = 6
	gattSlotSessionStatusChanged = 14
	gattSlotSessionRemoveStatus  = 15

	gattSlotDeviceIDId = 6

	gattSlotNotificationStatus = 7
	gattSlotAdvertStatusArg    = 7

	gattSlotVectorGetAt = 6
	gattSlotVectorSize  = 7

	gattSlotDeferralComplete = 6

	gattSlotDataWriterWriteByte = 11
	gattSlotDataWriterDetach    = 31
	gattSlotDataReaderRemaining = 6
	gattSlotDataReaderReadByte  = 13
	gattSlotDataReaderReadWord  = 22
	gattSlotDataReaderStatics   = 6
)

// Enumeration values read by the GATT server.
const (
	gattStatusSuccess     int32 = 0
	gattWriteWithResponse int32 = 0
)

// gattNotifyTimeout bounds one notification operation.
const gattNotifyTimeout = 20 * time.Second

// winServerPlatform is the WinRT GATT service and advertisement of one peripheral.
type winServerPlatform struct {
	rt *winrt.Runtime

	mu       sync.Mutex
	events   serverEvents
	started  bool
	closed   bool
	provider winrt.Object
	service  winrt.Object
	chars    map[Characteristic]winrt.Object
	handles  []winrt.Handle

	writer *winDataWriter
	reader *winDataReader

	clients     map[string]*winClient
	generations map[string]uint64

	readQueue  chan readJob
	writeQueue chan writeJob
	refresh    chan Characteristic
	sizeQueue  chan clientRef
	sessionQ   chan clientRef
	dropQueue  chan dropJob

	writeMu sync.Mutex
	status  atomic.Int32
	changed chan struct{}

	workerCancel context.CancelFunc
	workers      sync.WaitGroup
}

// winClient is one subscribed downlink client of the platform.
type winClient struct {
	ref     clientRef
	object  winrt.Object
	size    int
	sizeSub winrt.Handle
	statSub winrt.Handle
}

// readJob is one deferred read request.
type readJob struct {
	kind     Characteristic
	args     winrt.Object
	deferral winrt.Object
}

// writeJob is one deferred write request.
type writeJob struct {
	kind     Characteristic
	args     winrt.Object
	deferral winrt.Object
}

// dropJob releases a request that the bounded queue refused.
type dropJob struct {
	args     winrt.Object
	deferral winrt.Object
}

// newServerPlatform returns the Windows GATT platform.
func newServerPlatform(rt *winrt.Runtime) serverPlatform {
	p := &winServerPlatform{
		rt:          rt,
		chars:       make(map[Characteristic]winrt.Object),
		clients:     make(map[string]*winClient),
		generations: make(map[string]uint64),
		status:      atomic.Int32{},
	}
	p.status.Store(int32(advertisementStopped))
	return p
}

// Start creates the provider, the service tree and every handler.
func (p *winServerPlatform) Start(ctx context.Context, model serviceModel, events serverEvents) error {
	p.mu.Lock()
	if p.started {
		p.mu.Unlock()
		return errPeripheralBusy
	}
	p.resetLocked()
	p.events = events
	p.mu.Unlock()

	workerCtx, cancel := context.WithCancel(ctx)
	p.mu.Lock()
	p.workerCancel = cancel
	p.mu.Unlock()

	p.startWorkers(workerCtx)
	if err := p.publish(workerCtx, model); err != nil {
		_ = p.Close()
		return err
	}
	p.mu.Lock()
	p.started = true
	p.mu.Unlock()
	return nil
}

// resetLocked returns the platform to a fresh state.
func (p *winServerPlatform) resetLocked() {
	p.closed = false
	p.started = false
	p.provider = winrt.Object{}
	p.service = winrt.Object{}
	p.chars = make(map[Characteristic]winrt.Object)
	p.handles = nil
	p.writer = nil
	p.reader = nil
	p.clients = make(map[string]*winClient)
	p.generations = make(map[string]uint64)
	p.readQueue = make(chan readJob, peripheralInbound)
	p.writeQueue = make(chan writeJob, peripheralInbound)
	p.refresh = make(chan Characteristic, 1)
	p.sizeQueue = make(chan clientRef, peripheralInbound)
	p.sessionQ = make(chan clientRef, peripheralInbound)
	p.dropQueue = make(chan dropJob, peripheralInbound)
	p.changed = make(chan struct{}, 1)
	p.status.Store(int32(advertisementStopped))
}

// publish creates the provider, the service, the characteristics and the
// handlers.
func (p *winServerPlatform) publish(ctx context.Context, model serviceModel) error {
	statics, err := winActivate(p.rt, gattClassProvider, gattIIDProviderStatics)
	if err != nil {
		return winError("activate provider", err)
	}
	defer winClose(statics)

	operation, err := winInvokeObject(statics, gattSlotProviderCreate, gattIIDProviderResult, winrt.GUIDArg(gattGUID(model.UUID.String())))
	if err != nil {
		return winError("create provider", err)
	}
	result, err := winAwaitObject(ctx, operation, gattIIDProviderResult)
	if err != nil {
		return winError("create provider", err)
	}
	defer winClose(result)

	if code, codeErr := winPropInt32(result, gattSlotProviderResultError); codeErr == nil && code != 0 {
		return fmt.Errorf("bluetooth: create provider: %s", gattBluetoothError(code))
	}
	provider, err := winPropObject(result, gattSlotProviderResultProvider, gattIIDProvider)
	if err != nil {
		return winError("provider", err)
	}
	service, err := winPropObject(provider, gattSlotProviderService, gattIIDLocalService)
	if err != nil {
		winClose(provider)
		return winError("service", err)
	}
	writer, err := winOpenWriter(p.rt)
	if err != nil {
		winClose(service)
		winClose(provider)
		return winError("writer", err)
	}
	reader, err := winOpenReader(p.rt)
	if err != nil {
		writer.close()
		winClose(service)
		winClose(provider)
		return winError("reader", err)
	}

	p.mu.Lock()
	p.provider = provider
	p.service = service
	p.writer = writer
	p.reader = reader
	p.mu.Unlock()

	if err := p.watchAdvertisement(provider); err != nil {
		return err
	}
	for _, spec := range model.Characteristics {
		if err := p.createCharacteristic(ctx, service, spec); err != nil {
			return err
		}
	}
	return p.registerHandlers()
}

// createCharacteristic adds one characteristic to the service.
func (p *winServerPlatform) createCharacteristic(ctx context.Context, service winrt.Object, spec characteristicSpec) error {
	parameters, err := p.rt.Instance(gattClassParameters, gattIIDCharParameters)
	if err != nil {
		return winError("characteristic parameters", err)
	}
	params, err := winObjectOf(parameters)
	if err != nil {
		winClose(parameters)
		return winError("characteristic parameters", err)
	}
	defer winClose(params)

	if err := winInvoke(params, gattSlotParametersProperties, winrt.Uint32Arg(spec.Properties)); err != nil {
		return winError("characteristic properties", err)
	}
	operation, err := winInvokeObject(service, gattSlotLocalServiceCreateChar, gattIIDLocalCharResult,
		winrt.GUIDArg(gattGUID(spec.UUID.String())), winrt.ObjectArg(params))
	if err != nil {
		return winError("create characteristic", err)
	}
	result, err := winAwaitObject(ctx, operation, gattIIDLocalCharResult)
	if err != nil {
		return winError("create characteristic", err)
	}
	defer winClose(result)

	if code, codeErr := winPropInt32(result, gattSlotLocalCharResultError); codeErr == nil && code != 0 {
		return fmt.Errorf("bluetooth: create characteristic: %s", gattBluetoothError(code))
	}
	characteristic, err := winPropObject(result, gattSlotLocalCharResultChar, gattIIDLocalChar)
	if err != nil {
		return winError("characteristic", err)
	}
	p.mu.Lock()
	p.chars[spec.ID] = characteristic
	p.mu.Unlock()
	return nil
}

// registerHandlers subscribes every request handler of the service tree.
func (p *winServerPlatform) registerHandlers() error {
	for _, entry := range []struct {
		kind  Characteristic
		event winrt.Event
		sink  winrt.Sink
	}{
		{CharacteristicMetadata, winrt.Event{Add: gattSlotLocalCharRead, Remove: gattSlotLocalCharRemoveRead}, p.readSink(CharacteristicMetadata)},
		{CharacteristicUplink, winrt.Event{Add: gattSlotLocalCharWrite, Remove: gattSlotLocalCharRemoveWrite}, p.writeSink(CharacteristicUplink)},
		{CharacteristicControl, winrt.Event{Add: gattSlotLocalCharWrite, Remove: gattSlotLocalCharRemoveWrite}, p.writeSink(CharacteristicControl)},
		{CharacteristicDownlink, winrt.Event{Add: gattSlotLocalCharSubscribed, Remove: gattSlotLocalCharRemoveChanged}, p.refreshSink(CharacteristicDownlink)},
	} {
		p.mu.Lock()
		characteristic, ok := p.chars[entry.kind]
		p.mu.Unlock()
		if !ok {
			return ErrPeripheralProtocol
		}
		handle, err := characteristic.Subscribe(entry.event, entry.sink)
		if err != nil {
			return winError("register handler", err)
		}
		p.mu.Lock()
		p.handles = append(p.handles, handle)
		p.mu.Unlock()
	}
	return nil
}

// readSink queues one read request after taking its deferral.
func (p *winServerPlatform) readSink(kind Characteristic) winrt.Sink {
	return func(_, args winrt.Object) {
		if len(p.readQueue) >= cap(p.readQueue) {
			return
		}
		deferral, ok := p.takeDeferral(args)
		if !ok {
			return
		}
		owned, err := p.rt.Own(args)
		if err != nil {
			p.drop(deferral, winrt.Object{})
			return
		}
		object, ok := owned.(winrt.Object)
		if !ok {
			p.drop(deferral, winrt.Object{})
			return
		}
		select {
		case p.readQueue <- readJob{kind: kind, args: object, deferral: deferral}:
		default:
			p.drop(deferral, object)
		}
	}
}

// writeSink queues one write request after taking its deferral.
func (p *winServerPlatform) writeSink(kind Characteristic) winrt.Sink {
	return func(_, args winrt.Object) {
		if len(p.writeQueue) >= cap(p.writeQueue) {
			return
		}
		deferral, ok := p.takeDeferral(args)
		if !ok {
			return
		}
		owned, err := p.rt.Own(args)
		if err != nil {
			p.drop(deferral, winrt.Object{})
			return
		}
		object, ok := owned.(winrt.Object)
		if !ok {
			p.drop(deferral, winrt.Object{})
			return
		}
		select {
		case p.writeQueue <- writeJob{kind: kind, args: object, deferral: deferral}:
		default:
			p.drop(deferral, object)
		}
	}
}

// refreshSink queues a subscription refresh.
func (p *winServerPlatform) refreshSink(kind Characteristic) winrt.Sink {
	return func(_, _ winrt.Object) {
		select {
		case p.refresh <- kind:
		default:
		}
	}
}

// takeDeferral returns the deferral of a request argument.
func (p *winServerPlatform) takeDeferral(args winrt.Object) (winrt.Object, bool) {
	out := &winrt.ObjectOut{IID: winrt.IInspectable()}
	if err := p.rt.CallBorrowed(args, gattSlotWriteArgsDeferral, out); err != nil {
		return winrt.Object{}, false
	}
	object, ok := out.Value().(winrt.Object)
	if !ok {
		return winrt.Object{}, false
	}
	return object, true
}

// drop queues a request that the bounded queue refused, so a worker completes
// its deferral without a response. A full drop queue completes the deferral on
// its own goroutine, because the sink runs on a callback thread that must not
// wait for the apartment.
func (p *winServerPlatform) drop(deferral, args winrt.Object) {
	select {
	case p.dropQueue <- dropJob{args: args, deferral: deferral}:
	default:
		go p.complete(deferral, args)
	}
}

// startWorkers starts the request and event workers.
func (p *winServerPlatform) startWorkers(ctx context.Context) {
	for _, worker := range []func(context.Context){
		p.readWorker,
		p.writeWorker,
		p.refreshWorker,
		p.sizeWorker,
		p.sessionWorker,
		p.dropWorker,
	} {
		p.workers.Go(func() { worker(ctx) })
	}
}

// readWorker answers the deferred read requests.
func (p *winServerPlatform) readWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-p.readQueue:
			p.handleRead(ctx, job)
		}
	}
}

// handleRead answers one deferred read request.
func (p *winServerPlatform) handleRead(ctx context.Context, job readJob) {
	defer p.complete(job.deferral, job.args)

	operation, err := winInvokeObject(job.args, gattSlotReadArgsRequest, gattIIDReadRequest)
	if err != nil {
		return
	}
	request, err := winAwaitObject(ctx, operation, gattIIDReadRequest)
	if err != nil {
		return
	}
	defer winClose(request)

	ref, err := p.clientRef(ctx, job.args, gattSlotReadArgsSession)
	if err != nil {
		p.respondReadProtocol(request)
		return
	}
	offset, _ := winPropUint32(request, gattSlotReadRequestOffset)
	length, _ := winPropUint32(request, gattSlotReadRequestLength)
	value, readErr := p.events.Read(ref, int(offset), int(length))
	if readErr != nil {
		p.respondReadProtocol(request)
		return
	}
	buffer, err := p.bufferValue(value)
	if err != nil {
		p.respondReadProtocol(request)
		return
	}
	defer winClose(buffer)
	_ = winInvoke(request, gattSlotReadRespondValue, winrt.ObjectArg(buffer))
}

// writeWorker answers the deferred write requests.
func (p *winServerPlatform) writeWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-p.writeQueue:
			p.handleWrite(ctx, job)
		}
	}
}

// handleWrite answers one deferred write request.
func (p *winServerPlatform) handleWrite(ctx context.Context, job writeJob) {
	defer p.complete(job.deferral, job.args)

	operation, err := winInvokeObject(job.args, gattSlotWriteArgsRequest, gattIIDWriteRequest)
	if err != nil {
		return
	}
	request, err := winAwaitObject(ctx, operation, gattIIDWriteRequest)
	if err != nil {
		return
	}
	defer winClose(request)

	ref, err := p.clientRef(ctx, job.args, gattSlotWriteArgsSession)
	if err != nil {
		p.respondWriteProtocol(request)
		return
	}
	buffer, err := winPropObject(request, gattSlotWriteRequestValue, gattIIDBuffer)
	if err != nil {
		p.respondWriteProtocol(request)
		return
	}
	p.mu.Lock()
	reader := p.reader
	p.mu.Unlock()
	if reader == nil {
		winClose(buffer)
		p.respondWriteProtocol(request)
		return
	}
	value, err := reader.bytes(buffer)
	winClose(buffer)
	if err != nil {
		p.respondWriteProtocol(request)
		return
	}
	offset, _ := winPropUint32(request, gattSlotWriteRequestOffset)
	option, _ := winPropInt32(request, gattSlotWriteRequestOption)
	withResponse := option == gattWriteWithResponse
	outcome := p.events.Write(ref, job.kind, value, int(offset), withResponse)
	if !outcome.respond {
		return
	}
	if outcome.status == writeAccepted {
		_ = winInvoke(request, gattSlotWriteRequestRespond)
		return
	}
	p.respondWriteProtocol(request)
}

// refreshWorker reconciles the subscribed downlink clients.
func (p *winServerPlatform) refreshWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case kind := <-p.refresh:
			p.refreshClients(kind)
		}
	}
}

// refreshClients reads the subscribed clients of a characteristic and reports
// every change to the core.
func (p *winServerPlatform) refreshClients(kind Characteristic) {
	p.mu.Lock()
	characteristic, ok := p.chars[kind]
	p.mu.Unlock()
	if !ok {
		return
	}
	clients, err := winPropObject(characteristic, gattSlotLocalCharClients, gattIIDVectorView)
	if err != nil {
		return
	}
	defer winClose(clients)

	count, err := winPropUint32(clients, gattSlotVectorSize)
	if err != nil {
		return
	}

	seen := make(map[string]winClient, count)
	for index := range count {
		object, err := winInvokeObject(clients, gattSlotVectorGetAt, gattIIDSubscribedClient, winrt.Uint32Arg(index))
		if err != nil {
			continue
		}
		ref, size, err := p.subscribed(object)
		if err != nil {
			winClose(object)
			continue
		}
		seen[ref.id] = winClient{ref: ref, object: object, size: size}
	}
	p.applyClients(seen)
}

// subscribed reads the reference and the notification size of a client.
func (p *winServerPlatform) subscribed(object winrt.Object) (clientRef, int, error) {
	session, err := winPropObject(object, gattSlotClientSession, gattIIDSession)
	if err != nil {
		return clientRef{}, 0, err
	}
	defer winClose(session)
	ref, err := p.refForSession(session)
	if err != nil {
		return clientRef{}, 0, err
	}
	size, err := winPropUint16(object, gattSlotClientMaxSize)
	if err != nil {
		return clientRef{}, 0, err
	}
	return ref, int(size), nil
}

// applyClients reports the additions, updates and removals of the downlink.
// The size and session handlers are rebuilt on every change, so a removed
// client cannot keep a stale handler alive.
func (p *winServerPlatform) applyClients(seen map[string]winClient) {
	p.mu.Lock()
	existing := p.clients
	p.clients = make(map[string]*winClient, len(seen))
	p.mu.Unlock()

	for id, current := range seen {
		next := current
		previous, had := existing[id]
		if had {
			p.releaseClient(*previous)
		}
		// Finish building the client before it becomes visible in the map.
		p.watchClient(&next)
		p.mu.Lock()
		p.clients[id] = &next
		p.mu.Unlock()

		switch {
		case !had || previous.ref != current.ref:
			if had {
				p.events.Subscribed(previous.ref, false, 0)
			}
			p.events.Subscribed(next.ref, true, next.size)
		case previous.size != current.size:
			p.events.NotificationSizeChanged(next.ref, next.size)
		}
	}
	for id, previous := range existing {
		if _, ok := seen[id]; ok {
			continue
		}
		p.releaseClient(*previous)
		p.events.Subscribed(previous.ref, false, 0)
	}
}

// watchClient subscribes the notification size and the session status of one
// client.
func (p *winServerPlatform) watchClient(client *winClient) {
	ref := client.ref
	client.sizeSub = p.subscribeObject(client.object, winrt.Event{
		Add:    gattSlotClientSizeChanged,
		Remove: gattSlotClientRemoveSize,
	}, func(_, _ winrt.Object) {
		select {
		case p.sizeQueue <- ref:
		default:
		}
	})
	session, err := winPropObject(client.object, gattSlotClientSession, gattIIDSession)
	if err != nil {
		return
	}
	client.statSub = p.subscribeObject(session, winrt.Event{
		Add:    gattSlotSessionStatusChanged,
		Remove: gattSlotSessionRemoveStatus,
	}, func(_, _ winrt.Object) {
		select {
		case p.sessionQ <- ref:
		default:
		}
	})
	winClose(session)
}

// subscribeObject registers one handler and returns it, ignoring an error.
func (p *winServerPlatform) subscribeObject(object winrt.Object, event winrt.Event, sink winrt.Sink) winrt.Handle {
	handle, err := object.Subscribe(event, sink)
	if err != nil {
		return nil
	}
	return handle
}

// releaseClient removes the handlers and the object of a client.
func (p *winServerPlatform) releaseClient(client winClient) {
	if client.sizeSub != nil {
		_ = client.sizeSub.Release()
	}
	if client.statSub != nil {
		_ = client.statSub.Release()
	}
	winClose(client.object)
}

// sizeWorker applies lower notification sizes.
func (p *winServerPlatform) sizeWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case ref := <-p.sizeQueue:
			p.applySize(ref)
		}
	}
}

// applySize reads the current limit and reports it to the core.
func (p *winServerPlatform) applySize(ref clientRef) {
	p.mu.Lock()
	client, ok := p.clients[ref.id]
	p.mu.Unlock()
	if !ok || client.ref != ref {
		return
	}
	size, err := winPropUint16(client.object, gattSlotClientMaxSize)
	if err != nil {
		return
	}
	p.events.NotificationSizeChanged(ref, int(size))
}

// sessionWorker handles closed sessions.
func (p *winServerPlatform) sessionWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case ref := <-p.sessionQ:
			p.applySession(ref)
		}
	}
}

// applySession closes a client whose session ended. A late event of a closed
// generation leaves the current client and its generation alone.
func (p *winServerPlatform) applySession(ref clientRef) {
	p.mu.Lock()
	client, ok := p.clients[ref.id]
	matched := ok && client.ref == ref
	if matched {
		delete(p.clients, ref.id)
		p.generations[ref.id]++
	}
	p.mu.Unlock()

	if !matched {
		return
	}
	p.releaseClient(*client)
	p.events.Subscribed(ref, false, 0)
	p.events.SessionClosed(ref)
}

// drainQueues completes the requests that were queued when the workers stopped.
func (p *winServerPlatform) drainQueues() {
	for {
		select {
		case job := <-p.readQueue:
			p.complete(job.deferral, job.args)
			continue
		default:
		}
		select {
		case job := <-p.writeQueue:
			p.complete(job.deferral, job.args)
			continue
		default:
		}
		select {
		case job := <-p.dropQueue:
			p.complete(job.deferral, job.args)
			continue
		default:
			return
		}
	}
}

// dropWorker completes requests that the bounded queue refused.
func (p *winServerPlatform) dropWorker(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case job := <-p.dropQueue:
			p.complete(job.deferral, job.args)
		}
	}
}

// complete finishes one deferral and releases its objects.
func (p *winServerPlatform) complete(deferral, args winrt.Object) {
	_ = winInvoke(deferral, gattSlotDeferralComplete)
	winClose(deferral)
	winClose(args)
}

// respondReadProtocol answers a read with a protocol error.
func (p *winServerPlatform) respondReadProtocol(request winrt.Object) {
	_ = winInvoke(request, gattSlotReadRespondProtocol, winrt.Int32Arg(int32(protocolErrorCode)))
}

// respondWriteProtocol answers a write with a protocol error.
func (p *winServerPlatform) respondWriteProtocol(request winrt.Object) {
	_ = winInvoke(request, gattSlotWriteRespProtocol, winrt.Int32Arg(int32(protocolErrorCode)))
}

// clientRef reads the device identifier of a request argument.
func (p *winServerPlatform) clientRef(_ context.Context, args winrt.Object, slot uint16) (clientRef, error) {
	session, err := winInvokeObject(args, slot, gattIIDSession)
	if err != nil {
		return clientRef{}, err
	}
	defer winClose(session)
	return p.refForSession(session)
}

// refForSession reads the device identifier of one session.
func (p *winServerPlatform) refForSession(session winrt.Object) (clientRef, error) {
	device, err := winPropObject(session, gattSlotSessionDeviceID, gattIIDDeviceID)
	if err != nil {
		return clientRef{}, err
	}
	defer winClose(device)
	out := &winrt.StringOut{}
	if err := device.Call(gattSlotDeviceIDId, out); err != nil {
		return clientRef{}, err
	}
	id := out.String()
	if id == "" {
		return clientRef{}, ErrPeripheralProtocol
	}
	p.mu.Lock()
	generation := p.generations[id]
	if generation == 0 {
		generation = 1
		p.generations[id] = generation
	}
	p.mu.Unlock()
	return clientRef{id: id, gen: generation}, nil
}

// Notify sends one value to one subscribed client.
func (p *winServerPlatform) Notify(ref clientRef, kind Characteristic, value []byte, done func(error)) error {
	p.mu.Lock()
	client, ok := p.clients[ref.id]
	characteristic, charOK := p.chars[kind]
	p.mu.Unlock()
	if !ok || client.ref != ref || !charOK || !kind.notifiable() {
		return ErrPeripheralNotSubscribed
	}

	buffer, err := p.bufferValue(value)
	if err != nil {
		return err
	}
	operation, err := winInvokeObject(characteristic, gattSlotLocalCharNotify, gattIIDNotification,
		winrt.ObjectArg(buffer), winrt.ObjectArg(client.object))
	winClose(buffer)
	if err != nil {
		return err
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), gattNotifyTimeout)
		defer cancel()
		result, err := winAwaitObject(ctx, operation, gattIIDNotification)
		if err == nil {
			if status, statusErr := winPropInt32(result, gattSlotNotificationStatus); statusErr != nil || status != gattStatusSuccess {
				err = fmt.Errorf("bluetooth: notification failed")
			}
			winClose(result)
		}
		if done != nil {
			done(err)
		}
	}()
	return nil
}

// StartAdvertising publishes the service with the given parameters.
func (p *winServerPlatform) StartAdvertising(_ context.Context, mode advertisementMode) error {
	p.mu.Lock()
	provider := p.provider
	p.mu.Unlock()
	if !provider.Valid() {
		return ErrPeripheralClosed
	}

	parameters, err := p.rt.Instance(gattClassAdvertisingParams, gattIIDAdvertising)
	if err != nil {
		return winError("advertising parameters", err)
	}
	params, err := winObjectOf(parameters)
	if err != nil {
		winClose(parameters)
		return winError("advertising parameters", err)
	}
	defer winClose(params)

	if err := winInvoke(params, gattSlotAdvertisingSetConnectable, winrt.BoolArg(mode.Connectable)); err != nil {
		return winError("connectable", err)
	}
	if err := winInvoke(params, gattSlotAdvertisingSetDiscoverable, winrt.BoolArg(mode.Discoverable)); err != nil {
		return winError("discoverable", err)
	}
	if err := winInvoke(provider, gattSlotProviderStartWithParams, winrt.ObjectArg(params)); err != nil {
		return winError("start advertising", err)
	}
	if status, statusErr := winPropInt32(provider, gattSlotProviderAdvertisement); statusErr == nil {
		p.status.Store(status)
	}
	return nil
}

// StopAdvertising stops the current advertisement.
func (p *winServerPlatform) StopAdvertising() error {
	p.mu.Lock()
	provider := p.provider
	p.mu.Unlock()
	if !provider.Valid() {
		return nil
	}
	return winInvoke(provider, gattSlotProviderStopAdvertising)
}

// AdvertisementStatus returns the last advertisement status.
func (p *winServerPlatform) AdvertisementStatus() advertisementStatus {
	return advertisementStatus(p.status.Load())
}

// AdvertisementChanged reports a status change.
func (p *winServerPlatform) AdvertisementChanged() <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.changed
}

// watchAdvertisement subscribes the provider status changes.
func (p *winServerPlatform) watchAdvertisement(provider winrt.Object) error {
	handle, err := provider.Subscribe(winrt.Event{
		Add:    gattSlotProviderStatusChanged,
		Remove: gattSlotProviderRemoveStatus,
	}, func(_, args winrt.Object) {
		out := &winrt.Int32Out{}
		if err := p.rt.CallBorrowed(args, gattSlotAdvertStatusArg, out); err == nil {
			p.status.Store(out.Value())
		}
		p.mu.Lock()
		changed := p.changed
		p.mu.Unlock()
		if changed != nil {
			select {
			case changed <- struct{}{}:
			default:
			}
		}
	})
	if err != nil {
		return winError("advertisement status", err)
	}
	p.mu.Lock()
	p.handles = append(p.handles, handle)
	p.mu.Unlock()
	return nil
}

// bufferValue builds one IBuffer from bytes.
func (p *winServerPlatform) bufferValue(value []byte) (winrt.Object, error) {
	p.mu.Lock()
	writer := p.writer
	p.mu.Unlock()
	if writer == nil {
		return winrt.Object{}, ErrPeripheralClosed
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	return writer.bufferValue(value)
}

// Close removes every handler and releases every object.
func (p *winServerPlatform) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	p.started = false
	cancel := p.workerCancel
	p.workerCancel = nil
	handles := p.handles
	p.handles = nil
	chars := p.chars
	p.chars = make(map[Characteristic]winrt.Object)
	provider := p.provider
	service := p.service
	writer := p.writer
	reader := p.reader
	clients := p.clients
	p.clients = make(map[string]*winClient)
	p.provider = winrt.Object{}
	p.service = winrt.Object{}
	p.writer = nil
	p.reader = nil
	p.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	for _, handle := range handles {
		if handle != nil {
			_ = handle.Release()
		}
	}
	p.workers.Wait()
	p.drainQueues()

	if provider.Valid() {
		_ = winInvoke(provider, gattSlotProviderStopAdvertising)
	}
	for _, client := range clients {
		p.releaseClient(*client)
	}
	for _, characteristic := range chars {
		winClose(characteristic)
	}
	winClose(service)
	winClose(provider)
	if writer != nil {
		writer.close()
	}
	if reader != nil {
		winClose(reader.statics)
	}
	return nil
}

// winDataWriter builds GATT values through a DataWriter.
type winDataWriter struct {
	object winrt.Object
}

// winOpenWriter starts one DataWriter.
func winOpenWriter(rt *winrt.Runtime) (*winDataWriter, error) {
	value, err := rt.Instance(gattClassDataWriter, gattIIDDataWriter)
	if err != nil {
		return nil, err
	}
	object, err := winObjectOf(value)
	if err != nil {
		winClose(value)
		return nil, err
	}
	return &winDataWriter{object: object}, nil
}

// bufferValue writes bytes and detaches them as one IBuffer.
func (w *winDataWriter) bufferValue(value []byte) (winrt.Object, error) {
	for _, b := range value {
		if err := winInvoke(w.object, gattSlotDataWriterWriteByte, winrt.Int32Arg(int32(b))); err != nil {
			return winrt.Object{}, err
		}
	}
	return winInvokeObject(w.object, gattSlotDataWriterDetach, gattIIDBuffer)
}

// close releases the writer.
func (w *winDataWriter) close() { winClose(w.object) }

// winDataReader reads the bytes of an IBuffer.
type winDataReader struct {
	statics winrt.Object
}

// winOpenReader activates the DataReader factory.
func winOpenReader(rt *winrt.Runtime) (*winDataReader, error) {
	value, err := rt.Activate(gattClassDataReader, gattIIDDataReaderStatics)
	if err != nil {
		return nil, err
	}
	object, err := winObjectOf(value)
	if err != nil {
		winClose(value)
		return nil, err
	}
	return &winDataReader{statics: object}, nil
}

// bytes reads the content of one IBuffer.
func (r *winDataReader) bytes(buffer winrt.Object) ([]byte, error) {
	reader, err := winInvokeObject(r.statics, gattSlotDataReaderStatics, gattIIDDataReader, winrt.ObjectArg(buffer))
	if err != nil {
		return nil, err
	}
	defer winClose(reader)

	remaining, err := winPropUint32(reader, gattSlotDataReaderRemaining)
	if err != nil {
		return nil, err
	}
	value := make([]byte, remaining)
	offset := 0
	for offset+4 <= len(value) {
		word, err := winPropUint32(reader, gattSlotDataReaderReadWord)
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
		word, err := winPropUint32(reader, gattSlotDataReaderReadByte)
		if err != nil {
			return nil, err
		}
		value[offset] = byte(word)
		offset++
	}
	return value, nil
}

// gattUUID parses a UUID literal.
func gattGUID(text string) winrt.GUID {
	guid, err := winrt.ParseGUID(text)
	if err != nil {
		panic(err)
	}
	return guid
}

// winObjectOf returns the object behind an interface result.
func winObjectOf(value winrt.Interface) (winrt.Object, error) {
	if value == nil {
		return winrt.Object{}, ErrPeripheralProtocol
	}
	object, ok := value.(winrt.Object)
	if !ok {
		return winrt.Object{}, ErrPeripheralProtocol
	}
	return object, nil
}

// winActivate returns the activation factory of one runtime class.
func winActivate(rt *winrt.Runtime, class string, iid winrt.GUID) (winrt.Object, error) {
	value, err := rt.Activate(class, iid)
	if err != nil {
		return winrt.Object{}, err
	}
	return winObjectOf(value)
}

// winInvoke calls a method without an out-parameter.
func winInvoke(object winrt.Interface, slot uint16, args ...winrt.Arg) error {
	return object.Call(slot, nil, args...)
}

// winInvokeObject calls a method with an interface result.
func winInvokeObject(object winrt.Interface, slot uint16, iid winrt.GUID, args ...winrt.Arg) (winrt.Object, error) {
	out := &winrt.ObjectOut{IID: iid}
	if err := object.Call(slot, out, args...); err != nil {
		return winrt.Object{}, err
	}
	return winObjectOf(out.Value())
}

// winPropObject reads an interface property.
func winPropObject(object winrt.Interface, slot uint16, iid winrt.GUID) (winrt.Object, error) {
	return winInvokeObject(object, slot, iid)
}

// winPropInt32 reads an enumeration or a 32-bit property.
func winPropInt32(object winrt.Interface, slot uint16) (int32, error) {
	out := &winrt.Int32Out{}
	if err := object.Call(slot, out); err != nil {
		return 0, err
	}
	return out.Value(), nil
}

// winPropUint32 reads a 32-bit property.
func winPropUint32(object winrt.Interface, slot uint16) (uint32, error) {
	out := &winrt.Uint32Out{}
	if err := object.Call(slot, out); err != nil {
		return 0, err
	}
	return out.Value(), nil
}

// winPropUint16 reads a 16-bit property.
func winPropUint16(object winrt.Interface, slot uint16) (uint16, error) {
	out := &winrt.Uint16Out{}
	if err := object.Call(slot, out); err != nil {
		return 0, err
	}
	return out.Value(), nil
}

// winAwaitObject waits for an operation that returns an interface.
func winAwaitObject(ctx context.Context, operation winrt.Object, iid winrt.GUID) (winrt.Object, error) {
	handle, err := operation.Operation()
	if err != nil {
		return winrt.Object{}, err
	}
	out := &winrt.ObjectOut{IID: iid}
	if err := handle.Await(ctx, out); err != nil {
		return winrt.Object{}, err
	}
	return winObjectOf(out.Value())
}

// winClose releases an interface and ignores a reference that is gone.
func winClose(object winrt.Interface) {
	if object == nil {
		return
	}
	_ = object.Release()
}

// winError wraps a WinRT failure without native text.
func winError(step string, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, winrt.ErrClosed):
		return ErrPeripheralClosed
	default:
		return fmt.Errorf("bluetooth: %s failed", step)
	}
}

// gattBluetoothError names a BluetoothError value.
func gattBluetoothError(code int32) string {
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
	default:
		return fmt.Sprintf("bluetooth_error_%d", code)
	}
}

// errPeripheralBusy reports a second Start of one platform.
var errPeripheralBusy = errors.New("bluetooth: the peripheral is busy")
