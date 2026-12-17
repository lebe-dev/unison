//go:build !btspike

package bluetooth

import (
	"bytes"
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/platform/windows/bluetooth/winrt"
)

// Limits of the peripheral.
const (
	// peripheralCredits is the number of notifications one client may have in
	// flight at once. It starts at the frozen window of two.
	peripheralCredits = 2
	// peripheralQueue is the number of values one client may queue for its
	// subscription. A full queue drops the oldest value.
	peripheralQueue = corebt.DefaultQueueDatagrams
	// peripheralInbound is the number of writes one link may hold for its
	// reader.
	peripheralInbound = 64
	// peripheralIncoming is the number of links waiting for Accept.
	peripheralIncoming = 8
	// peripheralMaxClients bounds the clients of one peripheral.
	peripheralMaxClients = 8
	// peripheralMaxClosed bounds the closed generations kept for late
	// callbacks.
	peripheralMaxClosed = 64
)

// PeripheralConfig configures the local GATT service.
type PeripheralConfig struct {
	// Metadata is the initial metadata record served by the metadata
	// characteristic.
	Metadata []byte
	// Advertise publishes the service UUID while the peripheral runs.
	Advertise bool
	// QueueDatagrams lowers the per-client notification queue. The value can
	// only lower the frozen default.
	QueueDatagrams int
	// Credits lowers the per-client notification window. The value can only
	// lower the frozen default.
	Credits int
}

// Peripheral is the local GATT service and advertisement of one client link
// group.
//
// Start registers the service tree and starts the advertisement. Windows has no
// peripheral connection event, so the first read, write or subscription of a
// device creates its logical link. Close removes every registration and closes
// every link; it is idempotent.
type Peripheral struct {
	platform  serverPlatform
	advertise bool

	queueSize int
	credits   int

	lifecycle sync.Mutex
	closeOnce sync.Once

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	incoming  chan *PeripheralLink
	restartCh chan struct{}

	mu         sync.Mutex
	metadata   []byte
	clients    map[string]*client
	closedGens map[string]uint64
	nextPeer   uint64
	started    bool
	closed     bool

	live atomic.Bool

	advertiseMu   sync.Mutex
	advertisement advertisementView

	workers sync.WaitGroup
}

// NewPeripheral returns a peripheral over the WinRT platform.
func NewPeripheral(rt *winrt.Runtime, cfg PeripheralConfig) *Peripheral {
	return newPeripheral(newServerPlatform(rt), cfg)
}

// newPeripheral returns a peripheral over the given platform.
func newPeripheral(platform serverPlatform, cfg PeripheralConfig) *Peripheral {
	queue := cfg.QueueDatagrams
	if queue <= 0 || queue > peripheralQueue {
		queue = peripheralQueue
	}
	credits := cfg.Credits
	if credits <= 0 || credits > peripheralCredits {
		credits = peripheralCredits
	}
	return &Peripheral{
		platform:   platform,
		advertise:  cfg.Advertise,
		queueSize:  queue,
		credits:    credits,
		metadata:   bytes.Clone(cfg.Metadata),
		done:       make(chan struct{}),
		incoming:   make(chan *PeripheralLink, peripheralIncoming),
		restartCh:  make(chan struct{}, 1),
		clients:    make(map[string]*client),
		closedGens: make(map[string]uint64),
	}
}

// Start registers the service tree and starts the advertisement. A second call
// while the peripheral runs reports that the backend is busy.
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
		return ErrPeripheralClosed
	case p.started:
		p.mu.Unlock()
		return ports.ErrBluetoothBusy
	}
	if err := validateMetadata(p.metadata); err != nil {
		p.mu.Unlock()
		return err
	}
	model := projectService()
	runCtx, cancel := context.WithCancel(ctx)
	p.ctx, p.cancel = runCtx, cancel
	p.started = true
	p.mu.Unlock()

	if err := p.platform.Start(runCtx, model, p); err != nil {
		p.failStart()
		return err
	}
	if p.advertise {
		if err := p.startAdvertising(runCtx); err != nil {
			_ = p.platform.Close()
			p.failStart()
			return err
		}
		p.workers.Go(func() { p.advertiseLoop(runCtx) })
	}
	go p.watchContext(runCtx)
	return nil
}

// Close stops the advertisement, removes every handler and closes every link.
func (p *Peripheral) Close() error {
	p.lifecycle.Lock()
	defer p.lifecycle.Unlock()

	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		p.started = false
		cancel := p.cancel
		p.cancel = nil
		clients := make([]*client, 0, len(p.clients))
		for _, c := range p.clients {
			clients = append(clients, c)
		}
		p.clients = make(map[string]*client)
		for _, c := range clients {
			p.recordClosedLocked(c)
		}
		p.mu.Unlock()

		if cancel != nil {
			cancel()
		}
		close(p.done)
		for _, c := range clients {
			c.close()
			if c.link != nil {
				c.link.finish()
			}
		}
		p.workers.Wait()
		_ = p.platform.Close()
	})
	return nil
}

// SetMetadata replaces the metadata record. The record is bounded to the
// frozen limit and is applied atomically, so a read sees one whole record.
func (p *Peripheral) SetMetadata(metadata []byte) error {
	if err := validateMetadata(metadata); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return ErrPeripheralClosed
	}
	p.metadata = bytes.Clone(metadata)
	return nil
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

// Read serves one read of the metadata characteristic.
func (p *Peripheral) Read(client clientRef, offset, length int) ([]byte, error) {
	if _, err := p.lookupClient(client, true); err != nil {
		return nil, err
	}

	p.mu.Lock()
	value := bytes.Clone(p.metadata)
	p.mu.Unlock()

	if offset < 0 || offset > len(value) {
		return nil, fmt.Errorf("%w: offset %d of %d bytes", ErrPeripheralProtocol, offset, len(value))
	}
	end := len(value)
	if length > 0 && offset+length < end {
		end = offset + length
	}
	return value[offset:end], nil
}

// Write accepts one write of the uplink or the control characteristic. A write
// supports the metadata record update and the control MTU report.
func (p *Peripheral) Write(client clientRef, kind Characteristic, value []byte, offset int, withResponse bool) WriteOutcome {
	outcome := WriteOutcome{respond: withResponse}
	c, err := p.lookupClient(client, true)
	if err != nil {
		outcome.status = writeRejected
		return outcome
	}
	if !kind.writable() || offset != 0 || len(value) == 0 || len(value) > corebt.MaxMTU {
		outcome.status = writeRejected
		return outcome
	}

	stored := bytes.Clone(value)
	if kind == CharacteristicControl {
		payload, err := corebt.DecodeMTUReport(stored)
		if err != nil {
			outcome.status = writeRejected
			return outcome
		}
		c.setPeerPayload(payload)
	}
	if !c.link.deliver(PeripheralWrite{Characteristic: kind, Value: stored, MTU: c.mtu()}) {
		outcome.status = writeRejected
		return outcome
	}
	outcome.status = writeAccepted
	return outcome
}

// Subscribed records that a client subscribed to or unsubscribed from the
// downlink characteristic.
func (p *Peripheral) Subscribed(client clientRef, subscribed bool, maxNotification int) {
	if !subscribed {
		if c, ok := p.currentClient(client); ok {
			p.closeClient(c)
		}
		return
	}
	c, err := p.lookupClient(client, true)
	if err != nil {
		return
	}
	c.setSubscribed(true, maxNotification)
}

// NotificationSizeChanged lowers the hard notification limit of a client for
// the rest of the link.
func (p *Peripheral) NotificationSizeChanged(client clientRef, size int) {
	if c, ok := p.currentClient(client); ok {
		c.lowerNotification(size)
	}
}

// SessionClosed closes the logical link of a device and asks the advertisement
// loop to republish the service.
func (p *Peripheral) SessionClosed(client clientRef) {
	if c, ok := p.currentClient(client); ok {
		p.closeClient(c)
	}
	p.requestRestart()
}

// lookupClient returns the client of the reference, creating the logical link
// on the first read, write or subscription. A late callback of a closed
// generation is ignored.
func (p *Peripheral) lookupClient(ref clientRef, create bool) (*client, error) {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed || !p.started {
		return nil, ErrPeripheralClosed
	}
	if closed, ok := p.closedGens[ref.id]; ok && ref.gen <= closed {
		return nil, ErrPeripheralClosed
	}
	if c, ok := p.clients[ref.id]; ok {
		if c.gen == ref.gen && !c.isClosed() {
			return c, nil
		}
		delete(p.clients, ref.id)
		p.recordClosedLocked(c)
		c.close()
		if c.link != nil {
			c.link.finish()
		}
	}
	if !create {
		return nil, ErrPeripheralClosed
	}
	if len(p.clients) >= peripheralMaxClients {
		return nil, ErrPeripheralQueueFull
	}
	c, err := p.createClientLocked(ref)
	if err != nil {
		return nil, err
	}
	return c, nil
}

// currentClient returns the live client of a reference without creating one.
func (p *Peripheral) currentClient(ref clientRef) (*client, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, false
	}
	c, ok := p.clients[ref.id]
	if !ok || c.gen != ref.gen || c.isClosed() {
		return nil, false
	}
	return c, true
}

// createClientLocked builds one logical link and queues it for Accept.
func (p *Peripheral) createClientLocked(ref clientRef) (*client, error) {
	p.nextPeer++
	c := newPeripheralClient(ref, fmt.Sprintf("peer-%d", p.nextPeer), p.queueSize, p.credits)
	c.link = newPeripheralLink(p, c)
	p.clients[ref.id] = c

	select {
	case p.incoming <- c.link:
	default:
		delete(p.clients, ref.id)
		p.recordClosedLocked(c)
		c.close()
		return nil, ErrPeripheralQueueFull
	}
	p.workers.Go(c.dispatch)
	return c, nil
}

// closeClient ends one logical link and ignores its later callbacks.
func (p *Peripheral) closeClient(c *client) {
	if c == nil {
		return
	}
	c.close()
	p.mu.Lock()
	if current, ok := p.clients[c.id]; ok && current == c {
		delete(p.clients, c.id)
	}
	p.recordClosedLocked(c)
	p.mu.Unlock()
	if c.link != nil {
		c.link.finish()
	}
}

// recordClosedLocked keeps the closed generation so a late callback is
// ignored. The map is bounded, because a device identifier is never logged or
// persisted.
func (p *Peripheral) recordClosedLocked(c *client) {
	if closed, ok := p.closedGens[c.id]; !ok || c.gen > closed {
		p.closedGens[c.id] = c.gen
	}
	if len(p.closedGens) > peripheralMaxClosed {
		for id := range p.closedGens {
			if id != c.id {
				delete(p.closedGens, id)
				break
			}
		}
	}
}

// failStart reverts a failed Start so a later attempt can run again.
func (p *Peripheral) failStart() {
	p.mu.Lock()
	p.started = false
	cancel := p.cancel
	p.cancel = nil
	clients := make([]*client, 0, len(p.clients))
	for _, c := range p.clients {
		clients = append(clients, c)
	}
	p.clients = make(map[string]*client)
	for _, c := range clients {
		p.recordClosedLocked(c)
	}
	p.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	for _, c := range clients {
		c.close()
		if c.link != nil {
			c.link.finish()
		}
	}
}

// watchContext closes the peripheral when the caller context ends.
func (p *Peripheral) watchContext(ctx context.Context) {
	select {
	case <-ctx.Done():
		_ = p.Close()
	case <-p.done:
	}
}

// requestRestart asks the advertisement loop to republish the service.
func (p *Peripheral) requestRestart() {
	select {
	case p.restartCh <- struct{}{}:
	default:
	}
}

// client is one device that reads, writes or subscribes to the service.
type client struct {
	id    string
	gen   uint64
	label string
	link  *PeripheralLink

	queueSize int
	credits   chan struct{}

	out       chan peripheralValue
	done      chan struct{}
	closeOnce sync.Once

	mu              sync.Mutex
	closed          bool
	subscribed      bool
	maxNotification int
	peerPayload     int
}

// peripheralValue is one queued notification of a client.
type peripheralValue struct {
	kind  Characteristic
	value []byte
}

// newPeripheralClient returns a client with an empty queue and a full credit window.
func newPeripheralClient(ref clientRef, label string, queueSize, credits int) *client {
	c := &client{
		id:        ref.id,
		gen:       ref.gen,
		label:     label,
		queueSize: queueSize,
		credits:   make(chan struct{}, credits),
		out:       make(chan peripheralValue, queueSize),
		done:      make(chan struct{}),
	}
	for range credits {
		c.credits <- struct{}{}
	}
	return c
}

// ref returns the platform reference of the client.
func (c *client) ref() clientRef { return clientRef{id: c.id, gen: c.gen} }

// isClosed reports whether the client ended.
func (c *client) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

// close ends the client and its dispatcher once.
func (c *client) close() {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		close(c.done)
	})
}

// setSubscribed records a subscription and its notification limit.
func (c *client) setSubscribed(subscribed bool, maxNotification int) {
	c.mu.Lock()
	c.subscribed = subscribed
	if maxNotification > 0 {
		c.maxNotification = maxNotification
	}
	c.mu.Unlock()
}

// setPeerPayload records the ATT payload the central reported.
func (c *client) setPeerPayload(payload int) {
	c.mu.Lock()
	c.peerPayload = payload
	c.mu.Unlock()
}

// lowerNotification lowers the hard notification limit for the rest of the
// link. A larger value never raises the limit.
func (c *client) lowerNotification(size int) {
	if size <= 0 {
		return
	}
	c.mu.Lock()
	if c.maxNotification == 0 || size < c.maxNotification {
		c.maxNotification = size
	}
	c.mu.Unlock()
}

// mtu returns the fragment size of the link. The peer report bounds it and the
// notification size lowers it further. Without a peer report the link serves
// the minimum payload.
func (c *client) mtu() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	limit := c.peerPayload
	if limit <= 0 {
		return corebt.MinMTU
	}
	if c.maxNotification > 0 && c.maxNotification < limit {
		limit = c.maxNotification
	}
	return clampMTU(limit)
}

// allowed reports whether a value fits the hard notification limit.
func (c *client) allowed(value []byte) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.maxNotification <= 0 || len(value) <= c.maxNotification
}

// enqueue queues one notification and drops the oldest value when the queue
// is full.
func (c *client) enqueue(kind Characteristic, value []byte) error {
	if !kind.notifiable() {
		return fmt.Errorf("%w: %s does not notify", ErrPeripheralValue, kind)
	}
	if len(value) == 0 || len(value) > corebt.MaxMTU {
		return fmt.Errorf("%w: value of %d bytes", ErrPeripheralValue, len(value))
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ErrPeripheralClosed
	}
	subscribed := c.subscribed
	limit := c.maxNotification
	c.mu.Unlock()
	if !subscribed {
		return ErrPeripheralNotSubscribed
	}
	if limit > 0 && len(value) > limit {
		return fmt.Errorf("%w: value of %d bytes above %d", ErrPeripheralValue, len(value), limit)
	}

	stored := peripheralValue{kind: kind, value: bytes.Clone(value)}
	select {
	case c.out <- stored:
		return nil
	default:
	}
	select {
	case <-c.out:
	default:
	}
	select {
	case c.out <- stored:
	default:
	}
	return nil
}

// dispatch sends the queued notifications within the credit window.
func (c *client) dispatch() {
	platform := c.platform()
	if platform == nil {
		return
	}
	for {
		select {
		case <-c.credits:
		case <-c.done:
			return
		}

		var value peripheralValue
		select {
		case value = <-c.out:
		case <-c.done:
			return
		}
		if !c.allowed(value.value) {
			c.release()
			continue
		}
		err := platform.Notify(c.ref(), value.kind, value.value, func(error) { c.release() })
		if err != nil {
			c.release()
		}
	}
}

// release returns one notification credit.
func (c *client) release() {
	select {
	case c.credits <- struct{}{}:
	default:
	}
}

// platform is filled by the peripheral that owns the client.
func (c *client) platform() serverPlatform {
	if c.link == nil || c.link.peripheral == nil {
		return nil
	}
	return c.link.peripheral.platform
}

// PeripheralLink is one client generation of the local service. The device
// identifier stays inside the peripheral; the link carries only a process
// local peer-N label.
type PeripheralLink struct {
	peripheral *Peripheral
	client     *client
	label      string

	inbound chan PeripheralWrite
	done    chan struct{}

	closeOnce sync.Once
	mu        sync.Mutex
	closed    bool
}

// PeripheralWrite is one value a central wrote to the uplink or the control
// characteristic.
type PeripheralWrite struct {
	// Characteristic is the characteristic the central wrote.
	Characteristic Characteristic
	// Value is the written value.
	Value []byte
	// MTU is the ATT payload of the link at the time of the write.
	MTU int
}

// newPeripheralLink returns the link of one client.
func newPeripheralLink(peripheral *Peripheral, client *client) *PeripheralLink {
	return &PeripheralLink{
		peripheral: peripheral,
		client:     client,
		label:      client.label,
		inbound:    make(chan PeripheralWrite, peripheralInbound),
		done:       make(chan struct{}),
	}
}

// ID returns the process local label of the client, for example peer-1.
func (l *PeripheralLink) ID() string { return l.label }

// String returns the process local label.
func (l *PeripheralLink) String() string { return l.label }

// MTU returns the ATT payload of the link.
func (l *PeripheralLink) MTU() int { return l.client.mtu() }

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

// Send notifies the downlink characteristic. A full queue drops the oldest
// value instead of growing.
func (l *PeripheralLink) Send(kind Characteristic, value []byte) error {
	if l.isClosed() {
		return ErrPeripheralClosed
	}
	return l.client.enqueue(kind, value)
}

// Close closes the link generation. The physical connection belongs to
// Windows.
func (l *PeripheralLink) Close() error {
	l.peripheral.closeClient(l.client)
	return nil
}

// isClosed reports whether the generation ended.
func (l *PeripheralLink) isClosed() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.closed
}

// deliver queues one inbound write.
func (l *PeripheralLink) deliver(write PeripheralWrite) bool {
	if l.isClosed() {
		return false
	}
	select {
	case l.inbound <- write:
		return true
	default:
		return false
	}
}

// finish ends the link once.
func (l *PeripheralLink) finish() {
	l.closeOnce.Do(func() {
		l.mu.Lock()
		l.closed = true
		l.mu.Unlock()
		close(l.done)
	})
}
