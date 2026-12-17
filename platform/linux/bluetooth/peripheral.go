package bluetooth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
)

// Limits of the peripheral. The queues hold complete characteristic values; a
// full queue refuses the call instead of growing.
const (
	peripheralIncomingBuffer = 8
	peripheralInboundBuffer  = 64
	peripheralOutboundBuffer = 64
	peripheralMaxLinks       = 8
	peripheralCallTimeout    = 5 * time.Second
)

// Errors of the peripheral and its links.
var (
	// ErrPeripheralTimeout reports an accept or read without an event.
	ErrPeripheralTimeout = errors.New("bluetooth: no peripheral event in time")
	// ErrPeripheralClosed reports a peripheral or link that ended.
	ErrPeripheralClosed = errors.New("bluetooth: the peripheral link is closed")
	// ErrPeripheralNotStarted reports a call before Start.
	ErrPeripheralNotStarted = errors.New("bluetooth: the peripheral is not started")
	// ErrPeripheralNotSubscribed reports a notification without a central
	// subscription.
	ErrPeripheralNotSubscribed = errors.New("bluetooth: the characteristic is not subscribed")
	// ErrPeripheralQueueFull reports a value refused by a full queue.
	ErrPeripheralQueueFull = errors.New("bluetooth: the peripheral queue is full")
	// ErrPeripheralValue reports an empty or oversize characteristic value.
	ErrPeripheralValue = errors.New("bluetooth: invalid characteristic value")
	// ErrPeripheralMetadata reports a metadata record above the frozen limit.
	ErrPeripheralMetadata = errors.New("bluetooth: invalid metadata record")
	// ErrPeripheralAdapter reports a peripheral without an adapter.
	ErrPeripheralAdapter = errors.New("bluetooth: no adapter for the peripheral")
	// ErrPeripheralBus reports a peripheral without a bus.
	ErrPeripheralBus = errors.New("bluetooth: no bus for the peripheral")
)

// Match rules of the peripheral. They observe the connection state of every
// device that talks to the local application.
var peripheralMatchRules = []string{
	"type='signal',sender='org.bluez',interface='org.freedesktop.DBus.Properties',member='PropertiesChanged'",
	"type='signal',sender='org.bluez',interface='org.freedesktop.DBus.ObjectManager',member='InterfacesRemoved'",
}

// PeripheralBus is the bus of a peripheral. A real system bus serves objects
// owned by this process and emits their signals, so it provides export and
// emit; the fake bus of the tests provides them too.
type PeripheralBus interface {
	Bus
	ExportAll(object any, path dbus.ObjectPath, iface string) error
	Emit(path dbus.ObjectPath, name string, values ...any) error
}

// PeripheralConfig configures the local GATT application.
type PeripheralConfig struct {
	// Adapter is the object path of the adapter that registers the
	// application and the advertisement.
	Adapter dbus.ObjectPath
	// Metadata is the initial metadata record of the metadata characteristic.
	Metadata []byte
	// Advertise publishes the service UUID while the peripheral runs.
	Advertise bool
}

// Peripheral is the local GATT application of one adapter.
//
// Start exports the application, registers it with GattManager1 and optionally
// registers the LE advertisement with LEAdvertisingManager1. A central that
// reads the metadata or writes the uplink creates one link generation; a
// disconnect or a device removal closes that generation. Close removes every
// registration and every exported object.
type Peripheral struct {
	bus       PeripheralBus
	adapter   dbus.ObjectPath
	advertise bool
	server    *peripheralServer

	lifecycle sync.Mutex
	closeOnce sync.Once

	mu       sync.Mutex
	ctx      context.Context
	cancel   context.CancelFunc
	queue    *signalQueue
	started  bool
	closed   bool
	loopDone chan struct{}

	applicationRegistered   bool
	advertisementRegistered bool

	devices  map[dbus.ObjectPath]*PeripheralLink
	incoming chan *PeripheralLink
	nextLink uint64

	done chan struct{}
}

// NewPeripheral returns a peripheral for one adapter. The peripheral owns no
// bus and never closes it.
func NewPeripheral(bus PeripheralBus, cfg PeripheralConfig) *Peripheral {
	peripheral := &Peripheral{
		bus:       bus,
		adapter:   cfg.Adapter,
		advertise: cfg.Advertise,
		server:    newPeripheralServer(bus, cfg.Metadata),
		devices:   make(map[dbus.ObjectPath]*PeripheralLink),
		incoming:  make(chan *PeripheralLink, peripheralIncomingBuffer),
		done:      make(chan struct{}),
	}
	peripheral.server.onWrite = peripheral.characteristicWrite
	return peripheral
}

// String returns a short name of the peripheral.
func (p *Peripheral) String() string { return "bluetooth peripheral" }

// LogValue returns the short name of the peripheral.
func (p *Peripheral) LogValue() slog.Value { return slog.StringValue(p.String()) }

// Format writes the short name for every format verb.
func (p *Peripheral) Format(state fmt.State, _ rune) {
	_, _ = fmt.Fprint(state, p.String())
}

// Start exports and registers the application. It is idempotent, so a second
// call while the peripheral runs does nothing.
func (p *Peripheral) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}

	p.lifecycle.Lock()
	defer p.lifecycle.Unlock()

	p.mu.Lock()
	switch {
	case p.closed:
		p.mu.Unlock()
		return errClosed
	case p.started:
		p.mu.Unlock()
		return nil
	case p.bus == nil:
		p.mu.Unlock()
		return ErrPeripheralBus
	case p.adapter == "":
		p.mu.Unlock()
		return ErrPeripheralAdapter
	}
	p.mu.Unlock()

	if metadata := p.server.metadataValue(); len(metadata) > corebt.MaxMetadataSize {
		return fmt.Errorf("%w: metadata of %d bytes", ErrPeripheralMetadata, len(metadata))
	}

	if err := p.server.export(); err != nil {
		p.unexportAll()
		return peripheralDBusError(err)
	}
	if err := p.registerApplication(ctx); err != nil {
		p.unexportAll()
		return err
	}
	if p.advertise {
		if err := p.registerAdvertisement(ctx); err != nil {
			p.unexportAll()
			return err
		}
	}

	queue := newSignalQueue(p.bus, nil)
	for _, rule := range peripheralMatchRules {
		if err := queue.addMatch(rule); err != nil {
			queue.close()
			p.unexportAll()
			return peripheralDBusError(err)
		}
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		queue.close()
		p.unexportAll()
		return errClosed
	}
	p.ctx, p.cancel = context.WithCancel(ctx)
	p.queue = queue
	p.started = true
	p.loopDone = make(chan struct{})
	loopDone := p.loopDone
	running := p.ctx
	p.mu.Unlock()

	go p.watch(queue, loopDone)
	go p.watchContext(running)
	return nil
}

// Close unregisters the application and the advertisement and releases every
// object and link. It is idempotent and ignores a BlueZ service that is gone.
func (p *Peripheral) Close() error {
	p.lifecycle.Lock()
	defer p.lifecycle.Unlock()
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		p.started = false
		cancel := p.cancel
		p.cancel = nil
		queue := p.queue
		p.queue = nil
		loopDone := p.loopDone
		p.loopDone = nil
		links := make([]*PeripheralLink, 0, len(p.devices))
		for _, link := range p.devices {
			links = append(links, link)
		}
		p.devices = make(map[dbus.ObjectPath]*PeripheralLink)
		p.mu.Unlock()

		if cancel != nil {
			cancel()
		}
		close(p.done)
		if queue != nil {
			queue.close()
		}
		if loopDone != nil {
			<-loopDone
		}
		for _, link := range links {
			link.close()
		}
		p.unexportAll()
	})
	return nil
}

// SetMetadata replaces the metadata record without re-registering the
// application. The value is limited to MaxMetadataSize bytes.
func (p *Peripheral) SetMetadata(metadata []byte) error {
	if len(metadata) > corebt.MaxMetadataSize {
		return fmt.Errorf("%w: metadata of %d bytes", ErrPeripheralMetadata, len(metadata))
	}

	p.mu.Lock()
	started := p.started && !p.closed
	p.mu.Unlock()
	if !started {
		return ErrPeripheralNotStarted
	}
	return p.server.setMetadata(metadata)
}

// Accept returns the next link a central opened. A link that ended before it
// was accepted is skipped. A wait of zero or less polls once.
func (p *Peripheral) Accept(wait time.Duration) (*PeripheralLink, error) {
	if wait <= 0 {
		for {
			select {
			case link := <-p.incoming:
				if link.isClosed() {
					continue
				}
				return link, nil
			case <-p.done:
				return nil, ErrPeripheralClosed
			default:
				return nil, ErrPeripheralTimeout
			}
		}
	}

	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		select {
		case link := <-p.incoming:
			if link.isClosed() {
				continue
			}
			return link, nil
		case <-p.done:
			return nil, ErrPeripheralClosed
		case <-timer.C:
			return nil, ErrPeripheralTimeout
		}
	}
}

// characteristicWrite delivers one central write to the generation of its
// device. The call creates the generation on the first write.
func (p *Peripheral) characteristicWrite(kind PeripheralCharacteristic, value []byte, mtu int, device dbus.ObjectPath) *dbus.Error {
	link, dbusErr := p.deviceLink(device)
	if dbusErr != nil {
		return dbusErr
	}
	link.setMTU(mtu)
	err := link.deliver(PeripheralWrite{Characteristic: kind, Value: value, MTU: link.MTU()})
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrPeripheralQueueFull):
		return peripheralError(peripheralErrFailed, "the inbound queue is full")
	default:
		return peripheralError(peripheralErrFailed, "the link is closed")
	}
}

// deviceLink returns the generation of a device, creating it on first use.
func (p *Peripheral) deviceLink(device dbus.ObjectPath) (*PeripheralLink, *dbus.Error) {
	p.mu.Lock()
	if p.closed || !p.started {
		p.mu.Unlock()
		return nil, peripheralError(peripheralErrFailed, "the peripheral is not running")
	}
	if link, ok := p.devices[device]; ok {
		p.mu.Unlock()
		return link, nil
	}
	if len(p.devices) >= peripheralMaxLinks {
		p.mu.Unlock()
		return nil, peripheralError(peripheralErrFailed, "too many connected devices")
	}
	p.nextLink++
	link := newPeripheralLink(p, fmt.Sprintf("peer-%d", p.nextLink))
	p.devices[device] = link
	p.mu.Unlock()

	link.start()
	select {
	case p.incoming <- link:
		return link, nil
	default:
		link.close()
		return nil, peripheralError(peripheralErrFailed, "too many incoming links")
	}
}

// closeDevice closes the generation of a removed or disconnected device.
func (p *Peripheral) closeDevice(device dbus.ObjectPath) {
	p.mu.Lock()
	link := p.devices[device]
	p.mu.Unlock()
	if link != nil {
		link.close()
	}
}

// closeDevices closes every generation after the bus or the owner ended.
func (p *Peripheral) closeDevices() {
	p.mu.Lock()
	links := make([]*PeripheralLink, 0, len(p.devices))
	for _, link := range p.devices {
		links = append(links, link)
	}
	p.mu.Unlock()
	for _, link := range links {
		link.close()
	}
}

// forgetLink removes a link that ended.
func (p *Peripheral) forgetLink(link *PeripheralLink) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for device, current := range p.devices {
		if current == link {
			delete(p.devices, device)
			return
		}
	}
}

// unexportAll removes the application, the advertisement and the exported
// objects. A registration that never happened is skipped.
func (p *Peripheral) unexportAll() {
	p.unregisterAdvertisement()
	p.unregisterApplication()
	p.server.unexport()
}

// registerApplication registers the exported tree with GattManager1.
func (p *Peripheral) registerApplication(ctx context.Context) error {
	callCtx, cancel := context.WithTimeout(ctx, peripheralCallTimeout)
	defer cancel()
	err := p.bus.Object(serviceName, p.adapter).CallWithContext(
		callCtx, ifaceGattManager+".RegisterApplication", 0,
		peripheralRootPath, map[string]dbus.Variant{}).Err
	if err != nil {
		return peripheralDBusError(err)
	}
	p.mu.Lock()
	p.applicationRegistered = true
	p.mu.Unlock()
	return nil
}

// unregisterApplication removes the registration. A service that is gone is
// not an error.
func (p *Peripheral) unregisterApplication() {
	p.mu.Lock()
	registered := p.applicationRegistered
	p.applicationRegistered = false
	p.mu.Unlock()
	if !registered {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), peripheralCallTimeout)
	defer cancel()
	_ = p.bus.Object(serviceName, p.adapter).CallWithContext(
		ctx, ifaceGattManager+".UnregisterApplication", 0, peripheralRootPath).Err
}

// watch observes device connections and closes the generation that ended.
func (p *Peripheral) watch(queue *signalQueue, done chan struct{}) {
	defer close(done)
	for {
		select {
		case <-p.done:
			return
		case <-queue.done:
			p.closeDevices()
			return
		case signal, ok := <-queue.events():
			if !ok {
				p.closeDevices()
				return
			}
			p.handleSignal(signal)
		}
	}
}

// handleSignal applies one device signal.
func (p *Peripheral) handleSignal(signal *dbus.Signal) {
	if signal == nil {
		return
	}
	switch signal.Name {
	case signalPropertiesChanged:
		if len(signal.Body) < 2 {
			return
		}
		if iface, _ := signal.Body[0].(string); iface != peripheralIfaceDevice {
			return
		}
		changed, _ := signal.Body[1].(map[string]dbus.Variant)
		variant, ok := changed[peripheralPropConnected]
		if !ok {
			return
		}
		connected, ok := variant.Value().(bool)
		if ok && !connected {
			// A late signal of a previous connection must not close the
			// generation of a device that connected again.
			if p.stillConnected(signal.Path) {
				return
			}
			p.closeDevice(signal.Path)
		}
	case signalInterfacesRemoved:
		if len(signal.Body) < 2 {
			return
		}
		device, ok := signal.Body[0].(dbus.ObjectPath)
		if !ok {
			return
		}
		ifaces, _ := signal.Body[1].([]string)
		for _, iface := range ifaces {
			if iface == peripheralIfaceDevice {
				p.closeDevice(device)
				return
			}
		}
	}
}

// stillConnected reports whether a device that reported a disconnect is
// connected again, so a late signal does not close a newer generation.
func (p *Peripheral) stillConnected(device dbus.ObjectPath) bool {
	ctx, cancel := context.WithTimeout(context.Background(), peripheralCallTimeout)
	defer cancel()
	connected, err := deviceBool(ctx, p.bus, device, peripheralPropConnected)
	return err == nil && connected
}

// watchContext closes the peripheral when its context ends.
func (p *Peripheral) watchContext(ctx context.Context) {
	select {
	case <-ctx.Done():
		_ = p.Close()
	case <-p.done:
	}
}

// PeripheralWrite is one value a central wrote to the uplink or the control
// characteristic.
type PeripheralWrite struct {
	// Characteristic is the characteristic the central wrote.
	Characteristic PeripheralCharacteristic
	// Value is the written value.
	Value []byte
	// MTU is the ATT payload derived from the mtu option.
	MTU int
}

// PeripheralLink is one connected central generation of the local service.
//
// The device path stays inside the peripheral. The link carries only a process
// local peer-N label, which is safe to log.
type PeripheralLink struct {
	peripheral *Peripheral
	label      string

	done      chan struct{}
	closeOnce sync.Once
	inbound   chan PeripheralWrite
	outbound  chan peripheralValue

	mu     sync.Mutex
	mtu    int
	closed bool
}

// peripheralValue is one queued notification of a link.
type peripheralValue struct {
	characteristic PeripheralCharacteristic
	value          []byte
}

// newPeripheralLink returns a link with empty queues.
func newPeripheralLink(peripheral *Peripheral, label string) *PeripheralLink {
	return &PeripheralLink{
		peripheral: peripheral,
		label:      label,
		done:       make(chan struct{}),
		inbound:    make(chan PeripheralWrite, peripheralInboundBuffer),
		outbound:   make(chan peripheralValue, peripheralOutboundBuffer),
		mtu:        corebt.MinMTU,
	}
}

// start starts the writer of the link.
func (l *PeripheralLink) start() { go l.writeLoop() }

// ID returns the process local label of the central, for example peer-1.
func (l *PeripheralLink) ID() string { return l.label }

// String returns the process local label.
func (l *PeripheralLink) String() string { return l.label }

// LogValue returns the label, so a log never carries the device path.
func (l *PeripheralLink) LogValue() slog.Value { return slog.StringValue(l.label) }

// Format writes the label for every format verb.
func (l *PeripheralLink) Format(state fmt.State, _ rune) {
	_, _ = fmt.Fprint(state, l.label)
}

// MTU returns the ATT payload of the link.
func (l *PeripheralLink) MTU() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.mtu
}

// setMTU stores the negotiated ATT payload.
func (l *PeripheralLink) setMTU(mtu int) {
	mtu = peripheralClampMTU(mtu)
	l.mu.Lock()
	l.mtu = mtu
	l.mu.Unlock()
}

// Next returns the next write of the central or ErrPeripheralTimeout. A wait
// of zero or less polls once.
func (l *PeripheralLink) Next(wait time.Duration) (PeripheralWrite, error) {
	if l.isClosed() {
		return PeripheralWrite{}, ErrPeripheralClosed
	}
	if wait <= 0 {
		select {
		case write := <-l.inbound:
			return write, nil
		case <-l.done:
			return PeripheralWrite{}, ErrPeripheralClosed
		default:
			return PeripheralWrite{}, ErrPeripheralTimeout
		}
	}

	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case write := <-l.inbound:
		return write, nil
	case <-l.done:
		return PeripheralWrite{}, ErrPeripheralClosed
	case <-timer.C:
		return PeripheralWrite{}, ErrPeripheralTimeout
	}
}

// Send notifies the downlink or indicates the control characteristic. A full
// outbound queue returns ErrPeripheralQueueFull.
func (l *PeripheralLink) Send(kind PeripheralCharacteristic, value []byte) error {
	if kind != PeripheralDownlink && kind != PeripheralControl {
		return fmt.Errorf("%w: the characteristic does not notify", ErrPeripheralValue)
	}
	if len(value) == 0 || len(value) > corebt.MaxMTU {
		return fmt.Errorf("%w: value of %d bytes", ErrPeripheralValue, len(value))
	}
	if l.isClosed() {
		return ErrPeripheralClosed
	}
	if !l.peripheral.server.subscribed(kind) {
		return ErrPeripheralNotSubscribed
	}
	select {
	case l.outbound <- peripheralValue{characteristic: kind, value: bytes.Clone(value)}:
		return nil
	default:
		return ErrPeripheralQueueFull
	}
}

// Close closes the link generation. The physical connection belongs to BlueZ.
func (l *PeripheralLink) Close() error {
	l.close()
	return nil
}

// deliver queues one inbound write.
func (l *PeripheralLink) deliver(write PeripheralWrite) error {
	if l.isClosed() {
		return ErrPeripheralClosed
	}
	select {
	case l.inbound <- write:
		return nil
	default:
		return ErrPeripheralQueueFull
	}
}

// isClosed reports whether the generation ended.
func (l *PeripheralLink) isClosed() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.closed
}

// close ends the generation once.
func (l *PeripheralLink) close() {
	l.closeOnce.Do(func() {
		l.mu.Lock()
		l.closed = true
		l.mu.Unlock()
		close(l.done)
		l.peripheral.forgetLink(l)
	})
}

// writeLoop emits the queued notifications of the link.
func (l *PeripheralLink) writeLoop() {
	for {
		select {
		case <-l.done:
			return
		case value := <-l.outbound:
			if err := l.peripheral.server.send(value.characteristic, value.value); err != nil {
				if errors.Is(err, ErrPeripheralNotSubscribed) {
					continue
				}
				l.close()
				return
			}
		}
	}
}
