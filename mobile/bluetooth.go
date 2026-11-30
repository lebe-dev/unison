package mobile

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"sync/atomic"

	"google.golang.org/protobuf/proto"

	"github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/internal/observability"
	localv1 "github.com/lebe-dev/unison/proto/unison/local/v1"
	mobilev1 "github.com/lebe-dev/unison/proto/unison/mobile/v1"
)

// Limits of the Bluetooth bridge. Every value is checked before a message is
// used, so a host cannot make the core allocate from its own lengths.
const (
	// btMaxMessageBytes bounds one serialized bridge message.
	btMaxMessageBytes = 4 << 10
	// btMaxIDBytes bounds a link, scan or candidate ID.
	btMaxIDBytes = 64
	// btMaxDetailBytes bounds a detail string of the host.
	btMaxDetailBytes = 256
	// btCandidateQueue is the queue of one discovery burst.
	btCandidateQueue = 16
	// btInboundFragments is the queue of fragments one link may hold for its
	// reader. A full queue drops the fragment and never blocks the host.
	btInboundFragments = 256
	// btAcceptQueue bounds the links waiting for the node to accept them.
	btAcceptQueue = 8
	// btMaxInflightSends bounds the sends waiting for a host completion. The
	// link credits keep the normal number at two.
	btMaxInflightSends = 8
	// btLocalAddr is the redacted local address of a link.
	btLocalAddr = "local"
)

// bluetoothBridge implements the Bluetooth port over the mobile platform. The
// host performs the radio and GATT work; the bridge turns its callbacks into a
// bounded ports.Bluetooth backend and never blocks a host thread.
type bluetoothBridge struct {
	platform Platform
	clock    ports.Clock
	log      *slog.Logger

	// platformMu orders host commands across session replacement.
	platformMu sync.Mutex
	mu         sync.Mutex
	state      ports.BluetoothState
	stateCh    chan struct{}
	session    *btSession
	nextID     uint64
	metrics    *bluetooth.Metrics
}

var (
	_ ports.Bluetooth              = (*bluetoothBridge)(nil)
	_ ports.BluetoothStateNotifier = (*bluetoothBridge)(nil)
)

// btSession is one radio session. Its maps are guarded by the bridge mutex.
type btSession struct {
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	accept chan *bridgeLink

	scans map[string]*btScan
	links map[string]*bridgeLink

	finishOnce sync.Once
}

// btScan is one discovery burst.
type btScan struct {
	id string
	ch chan ports.BluetoothCandidate

	mu        sync.Mutex
	closed    bool
	closeOnce sync.Once
}

// newBluetoothBridge creates a bridge without a session.
func newBluetoothBridge(platform Platform, clock ports.Clock, log *slog.Logger) *bluetoothBridge {
	if clock == nil {
		clock = ports.SystemClock
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &bluetoothBridge{
		platform: platform,
		clock:    clock,
		log:      log,
		stateCh:  make(chan struct{}, 1),
		metrics:  bluetooth.NewMetrics(),
	}
}

// StateChanged returns a channel signaled when the host reports a state change.
func (b *bluetoothBridge) StateChanged() <-chan struct{} { return b.stateCh }

// notifyState signals listeners that the radio state changed.
func (b *bluetoothBridge) notifyState() {
	select {
	case b.stateCh <- struct{}{}:
	default:
	}
}

// Start starts one radio session. The session ends when ctx is done or Stop is
// called.
func (b *bluetoothBridge) Start(ctx context.Context, cfg ports.BluetoothConfig) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(cfg.Metadata) > bluetooth.MaxMetadataSize {
		return fmt.Errorf("mobile: bluetooth metadata is too large")
	}

	b.platformMu.Lock()
	defer b.platformMu.Unlock()
	b.mu.Lock()
	if b.session != nil {
		b.mu.Unlock()
		return ports.ErrBluetoothBusy
	}
	switch state := b.state; {
	case !state.Supported:
		b.mu.Unlock()
		return ports.ErrBluetoothUnsupported
	case state.Permission == ports.PermissionDenied:
		b.mu.Unlock()
		return ports.ErrBluetoothPermission
	case state.Adapter == ports.AdapterOff:
		b.mu.Unlock()
		return ports.ErrBluetoothOff
	}

	sessionCtx, cancel := context.WithCancel(ctx)
	s := &btSession{
		ctx:    sessionCtx,
		cancel: cancel,
		done:   make(chan struct{}),
		accept: make(chan *bridgeLink, btAcceptQueue),
		scans:  make(map[string]*btScan),
		links:  make(map[string]*bridgeLink),
	}
	b.state.Detail = ""
	b.session = s
	b.mu.Unlock()

	// The callback runs without a bridge lock, so a host that reports a state
	// or a link synchronously cannot deadlock.
	if !b.call("start", func(data []byte) { b.platform.BluetoothStart(data) }, &mobilev1.BluetoothStart{
		Metadata:  append([]byte(nil), cfg.Metadata...),
		Advertise: cfg.Advertise,
	}) {
		s.finishOnce.Do(func() {
			s.cancel()
			close(s.done)
			b.mu.Lock()
			if b.session == s {
				b.session = nil
			}
			b.mu.Unlock()
		})
		return errors.New("mobile: the bluetooth start callback failed")
	}
	b.metrics.SessionStarted()
	b.log.Debug("bluetooth session started", "advertise", cfg.Advertise, "metadata_bytes", len(cfg.Metadata))
	go b.watchSession(s)
	return nil
}

// Counters returns the bounded counters of the bridge.
func (b *bluetoothBridge) Counters() bluetooth.Counters { return b.metrics.Snapshot() }

// UpdateMetadata replaces the metadata of the running session.
func (b *bluetoothBridge) UpdateMetadata(metadata []byte) error {
	if len(metadata) > bluetooth.MaxMetadataSize {
		return fmt.Errorf("mobile: bluetooth metadata is too large")
	}
	b.mu.Lock()
	s := b.session
	b.mu.Unlock()
	if s == nil {
		return net.ErrClosed
	}
	if !b.sessionCall(s, "metadata", func(data []byte) { b.platform.BluetoothUpdateMetadata(data) },
		&mobilev1.BluetoothMetadata{Metadata: append([]byte(nil), metadata...)}) {
		return errors.New("mobile: the bluetooth metadata callback failed")
	}
	return nil
}

// Scan starts one discovery burst bounded by ctx. The channel closes when the
// burst ends.
func (b *bluetoothBridge) Scan(ctx context.Context) (<-chan ports.BluetoothCandidate, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	b.mu.Lock()
	s := b.session
	if s == nil {
		b.mu.Unlock()
		return nil, net.ErrClosed
	}
	sc := &btScan{id: b.newIDLocked("scan"), ch: make(chan ports.BluetoothCandidate, btCandidateQueue)}
	s.scans[sc.id] = sc
	b.mu.Unlock()

	if !b.sessionCall(s, "scan start", func(data []byte) { b.platform.BluetoothScan(data) },
		&mobilev1.BluetoothScan{ScanId: sc.id, Active: true}) {
		b.finishScan(s, sc, false)
		return nil, errors.New("mobile: the bluetooth scan callback failed")
	}
	go b.watchScan(ctx, s, sc)
	return sc.ch, nil
}

// Connect opens one outgoing link to a candidate.
func (b *bluetoothBridge) Connect(ctx context.Context, candidate ports.BluetoothCandidate) (ports.BluetoothLink, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if candidate.ID == "" || len(candidate.ID) > btMaxIDBytes {
		return nil, errors.New("mobile: invalid bluetooth candidate")
	}
	if len(candidate.Metadata) > bluetooth.MaxMetadataSize {
		return nil, errors.New("mobile: bluetooth candidate metadata is too large")
	}

	b.mu.Lock()
	s := b.session
	if s == nil {
		b.mu.Unlock()
		return nil, net.ErrClosed
	}
	id := b.newIDLocked("link")
	l := newBridgeLink(b, s, id, bluetooth.NewAddr(candidate.ID))
	l.ready = make(chan error, 1)
	s.links[id] = l
	b.mu.Unlock()

	b.metrics.DialStarted()
	if !b.sessionCall(s, "connect", func(data []byte) { b.platform.BluetoothConnect(data) },
		&mobilev1.BluetoothConnect{LinkId: id, CandidateId: candidate.ID}) {
		b.metrics.DialFailed()
		l.teardown(ports.ErrBluetoothBusy, false)
		return nil, ports.ErrBluetoothBusy
	}

	select {
	case err := <-l.ready:
		if err != nil {
			b.metrics.DialFailed()
			l.teardown(err, false)
			return nil, err
		}
		if l.isClosed() {
			return nil, l.stopErr()
		}
		return l, nil
	case <-ctx.Done():
		l.teardown(ctx.Err(), true)
		return nil, ctx.Err()
	case <-s.done:
		l.teardown(net.ErrClosed, false)
		return nil, net.ErrClosed
	}
}

// Accept returns the next incoming link as soon as the host reports it.
func (b *bluetoothBridge) Accept(ctx context.Context) (ports.BluetoothLink, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	b.mu.Lock()
	s := b.session
	b.mu.Unlock()
	if s == nil {
		return nil, net.ErrClosed
	}

	for {
		select {
		case l := <-s.accept:
			if l == nil || l.isClosed() {
				continue
			}
			return l, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-s.done:
			return nil, net.ErrClosed
		}
	}
}

// State returns the last state reported by the host.
func (b *bluetoothBridge) State() ports.BluetoothState {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.state
}

// Stop stops the session and closes every scan and link. It is idempotent.
func (b *bluetoothBridge) Stop() error {
	b.mu.Lock()
	s := b.session
	b.mu.Unlock()
	if s == nil {
		return nil
	}
	b.finishSession(s, bluetooth.CloseLocal)
	return nil
}

// newIDLocked returns the next ID of the bridge. A caller holds the bridge
// mutex.
func (b *bluetoothBridge) newIDLocked(kind string) string {
	b.nextID++
	return fmt.Sprintf("%s-%d", kind, b.nextID)
}

// watchSession ends the session when its context ends.
func (b *bluetoothBridge) watchSession(s *btSession) {
	select {
	case <-s.ctx.Done():
	case <-s.done:
	}
	b.finishSession(s, bluetooth.CloseContext)
}

// finishSession closes the scans and links of a session and tells the host to
// stop. It runs once per session.
func (b *bluetoothBridge) finishSession(s *btSession, reason bluetooth.CloseReason) {
	s.finishOnce.Do(func() {
		s.cancel()
		close(s.done)

		b.platformMu.Lock()
		defer b.platformMu.Unlock()
		b.mu.Lock()
		if b.session == s {
			b.session = nil
		}
		links := make([]*bridgeLink, 0, len(s.links))
		for _, l := range s.links {
			links = append(links, l)
		}
		scans := make([]*btScan, 0, len(s.scans))
		for _, sc := range s.scans {
			scans = append(scans, sc)
		}
		clear(s.links)
		clear(s.scans)
		b.mu.Unlock()

		for _, sc := range scans {
			b.finishScan(s, sc, false)
		}
		for _, l := range links {
			l.teardown(net.ErrClosed, false)
		}
		b.call("stop", func(data []byte) { b.platform.BluetoothStop(data) },
			&mobilev1.BluetoothStop{Reason: reason.String()})
		b.metrics.SessionStopped()
		b.log.Debug("bluetooth session stopped",
			"reason", reason.String(), "links", len(links), "scans", len(scans))
		b.log.Debug("bluetooth counters", b.metrics.Snapshot().LogAttrs()...)
	})
}

// watchScan closes a burst when its context or the session ends.
func (b *bluetoothBridge) watchScan(ctx context.Context, s *btSession, sc *btScan) {
	select {
	case <-ctx.Done():
	case <-s.done:
	}
	b.finishScan(s, sc, true)
}

// finishScan closes one burst and its channel.
func (b *bluetoothBridge) finishScan(s *btSession, sc *btScan, notify bool) {
	first := false
	sc.closeOnce.Do(func() {
		first = true
		sc.mu.Lock()
		sc.closed = true
		close(sc.ch)
		sc.mu.Unlock()

		b.mu.Lock()
		if s.scans[sc.id] == sc {
			delete(s.scans, sc.id)
		}
		b.mu.Unlock()
	})
	if first && notify {
		b.sessionCall(s, "scan stop", func(data []byte) { b.platform.BluetoothScan(data) },
			&mobilev1.BluetoothScan{ScanId: sc.id, Active: false})
	}
}

// addCandidate delivers a candidate to its burst. A stale burst or a full queue
// drops it.
func (b *bluetoothBridge) addCandidate(msg *mobilev1.BluetoothCandidate) {
	if msg == nil || msg.GetScanId() == "" || len(msg.GetScanId()) > btMaxIDBytes {
		return
	}
	if msg.GetCandidateId() == "" || len(msg.GetCandidateId()) > btMaxIDBytes {
		return
	}
	if len(msg.GetMetadata()) > bluetooth.MaxMetadataSize {
		return
	}

	b.mu.Lock()
	s := b.session
	var sc *btScan
	if s != nil {
		sc = s.scans[msg.GetScanId()]
	}
	b.mu.Unlock()
	if sc == nil {
		return
	}

	candidate := ports.BluetoothCandidate{
		ID:       msg.GetCandidateId(),
		Addr:     bluetooth.NewAddr(msg.GetCandidateId()),
		Metadata: append([]byte(nil), msg.GetMetadata()...),
	}
	if !sc.offer(candidate) {
		b.log.Debug("dropped a bluetooth candidate, the scan queue is full")
	}
}

// offer queues a candidate unless the burst ended. It never blocks.
func (s *btScan) offer(candidate ports.BluetoothCandidate) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	select {
	case s.ch <- candidate:
		return true
	default:
		return false
	}
}

// connectResult completes an outgoing link.
func (b *bluetoothBridge) connectResult(msg *mobilev1.BluetoothConnectResult) {
	l := b.link(msg.GetLinkId())
	if l == nil || l.ready == nil || l.isClosed() || !l.takeConnectResult() {
		return
	}
	if !msg.GetOk() {
		err := bluetoothError(msg.GetError(), msg.GetDetail())
		l.signalReady(err)
		l.teardown(err, false)
		return
	}

	mtu := int(msg.GetMtu())
	if mtu < bluetooth.MinMTU || mtu > bluetooth.MaxMTU {
		err := fmt.Errorf("mobile: invalid bluetooth MTU %d", mtu)
		l.signalReady(err)
		l.teardown(err, true)
		return
	}
	if err := l.open(mtu); err != nil {
		l.signalReady(err)
		l.teardown(err, true)
		return
	}
	b.metrics.LinkOpened()
	b.metrics.NegotiatedMTU(mtu)
	b.log.Debug("bluetooth link opened", "mtu", bluetooth.MTUBucket(mtu))
	l.signalReady(nil)
}

// incomingLink registers a link a peer opened and returns its ID. It never
// blocks.
func (b *bluetoothBridge) incomingLink(msg *mobilev1.BluetoothIncomingLink) string {
	if msg == nil {
		return ""
	}
	mtu := int(msg.GetMtu())
	if mtu < bluetooth.MinMTU || mtu > bluetooth.MaxMTU {
		return ""
	}

	b.mu.Lock()
	s := b.session
	if s == nil {
		b.mu.Unlock()
		return ""
	}
	id := b.newIDLocked("link")
	l := newBridgeLink(b, s, id, bluetooth.NewAddr(limitText(msg.GetPeer(), btMaxIDBytes)))
	s.links[id] = l
	b.mu.Unlock()

	if err := l.open(mtu); err != nil {
		l.teardown(err, false)
		return ""
	}
	b.metrics.LinkOpened()
	b.metrics.NegotiatedMTU(mtu)
	b.log.Debug("bluetooth link opened", "mtu", bluetooth.MTUBucket(mtu), "incoming", true)

	select {
	case <-s.done:
		l.teardown(net.ErrClosed, false)
		return ""
	default:
	}
	select {
	case s.accept <- l:
		if l.isClosed() {
			return ""
		}
		return id
	default:
		l.teardown(ports.ErrBluetoothBusy, true)
		return ""
	}
}

// linkClosed applies a close reported by the host.
func (b *bluetoothBridge) linkClosed(msg *mobilev1.BluetoothLinkClosed) {
	l := b.link(msg.GetLinkId())
	if l == nil {
		return
	}
	l.teardown(bluetoothError(msg.GetError(), msg.GetDetail()), false)
}

// fragment delivers one received fragment. A full queue drops it without
// blocking the host.
func (b *bluetoothBridge) fragment(msg *mobilev1.BluetoothFragment) {
	if msg == nil {
		return
	}
	l := b.link(msg.GetLinkId())
	if l == nil {
		return
	}
	data := msg.GetData()
	mtu := l.attMTU()
	if mtu == 0 || len(data) == 0 || len(data) > mtu {
		l.dropped.Add(1)
		b.metrics.FragmentsDropped(1)
		return
	}
	l.push(append([]byte(nil), data...))
}

// sendResult completes one send of a link.
func (b *bluetoothBridge) sendResult(msg *mobilev1.BluetoothSendResult) {
	if msg == nil {
		return
	}
	l := b.link(msg.GetLinkId())
	if l == nil {
		return
	}
	var err error
	if !msg.GetOk() {
		err = sendError(msg.GetError())
	}
	l.fulfillSend(msg.GetSeq(), err)
}

// link returns the live link with the ID, or nil.
func (b *bluetoothBridge) link(id string) *bridgeLink {
	if id == "" || len(id) > btMaxIDBytes {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.session == nil {
		return nil
	}
	return b.session.links[id]
}

// removeLink drops a closed link from its session.
func (b *bluetoothBridge) removeLink(l *bridgeLink) {
	b.mu.Lock()
	if b.session == l.session && l.session.links[l.id] == l {
		delete(l.session.links, l.id)
	}
	b.mu.Unlock()
}

// applyState records the state reported by the host. A session ends when the
// radio goes away, which returns the accept loop to the node.
func (b *bluetoothBridge) applyState(msg *mobilev1.BluetoothRadioState) {
	if msg == nil {
		return
	}
	state := ports.BluetoothState{
		Supported:  msg.GetSupported(),
		Permission: permissionFromLocal(msg.GetPermission()),
		Adapter:    adapterFromLocal(msg.GetAdapter()),
		Detail:     limitText(msg.GetDetail(), btMaxDetailBytes),
	}

	b.mu.Lock()
	changed := b.state != state
	b.state = state
	s := b.session
	b.mu.Unlock()

	if changed {
		b.notifyState()
	}
	if s != nil && radioUnavailable(state) {
		// The host callback must not wait for the session teardown.
		go b.finishSession(s, bluetooth.CloseLinkLost)
	}
}

// sessionFailed ends a session the host could not start and records the reason
// for the status.
func (b *bluetoothBridge) sessionFailed(msg *mobilev1.BluetoothSessionFailed) {
	if msg == nil {
		return
	}
	detail := limitText(msg.GetDetail(), btMaxDetailBytes)
	if detail == "" {
		detail = bluetoothError(msg.GetError(), "").Error()
	}

	b.mu.Lock()
	b.state.Detail = limitText(detail, btMaxDetailBytes)
	s := b.session
	b.mu.Unlock()

	b.notifyState()
	if s != nil {
		go b.finishSession(s, bluetooth.CloseFailed)
	}
}

// radioUnavailable reports a state that cannot carry a session.
func radioUnavailable(state ports.BluetoothState) bool {
	return !state.Supported ||
		state.Permission == ports.PermissionDenied ||
		state.Adapter == ports.AdapterOff
}

// call serializes one message and invokes a platform callback. It never holds a
// bridge lock and turns a host panic into a logged failure.
// sessionCall serializes a host command and drops it after its session ended.
func (b *bluetoothBridge) sessionCall(s *btSession, what string, fn func([]byte), msg proto.Message) bool {
	b.platformMu.Lock()
	defer b.platformMu.Unlock()
	b.mu.Lock()
	active := b.session == s
	b.mu.Unlock()
	if !active {
		return false
	}
	return b.call(what, fn, msg)
}

func (b *bluetoothBridge) call(what string, fn func([]byte), msg proto.Message) (ok bool) {
	data, err := proto.Marshal(msg)
	if err != nil {
		b.log.Warn("encoding a bluetooth message failed", "message", what, "error", err)
		return false
	}
	if len(data) > btMaxMessageBytes {
		b.log.Warn("encoding a bluetooth message exceeded the limit", "message", what)
		return false
	}
	defer func() {
		if value := recover(); value != nil {
			observability.CapturePanic(value)
			b.log.Warn("the bluetooth platform callback panicked", "message", what)
			ok = false
		}
	}()
	fn(data)
	return true
}

// closeCallback asks the host to close a link.
func (b *bluetoothBridge) closeCallback(l *bridgeLink) {
	b.sessionCall(l.session, "close", func(data []byte) { b.platform.BluetoothClose(data) },
		&mobilev1.BluetoothClose{LinkId: l.id})
}

// decode reads one bounded bridge message.
func (b *bluetoothBridge) decode(data []byte, msg proto.Message) bool {
	if len(data) == 0 || len(data) > btMaxMessageBytes {
		b.log.Debug("ignored a bluetooth message with an invalid size")
		return false
	}
	if err := proto.Unmarshal(data, msg); err != nil {
		b.log.Debug("ignored an invalid bluetooth message", "error", err)
		return false
	}
	return true
}

// bridgeLink is one physical link. It is the bearer of a core bluetooth Link
// and the ports.BluetoothLink the node opens its channels on.
type bridgeLink struct {
	bridge  *bluetoothBridge
	session *btSession
	id      string
	peer    bluetooth.Addr

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	mu      sync.Mutex
	mtu     int
	err     error
	closed  bool
	opened  bool
	core    *bluetooth.Link
	dropped atomic.Uint64

	inbound chan []byte

	sendMu  sync.Mutex
	sends   map[uint64]chan error
	nextSeq uint64

	ready      chan error
	resultOnce sync.Once
	readyOnce  sync.Once
	closeOnce  sync.Once
}

var _ ports.BluetoothLink = (*bridgeLink)(nil)

// btBearer adapts a bridge link to the core bearer contract. A separate type
// keeps the bearer close apart from the ports link close.
type btBearer struct {
	l *bridgeLink
}

var _ bluetooth.Bearer = btBearer{}

// MTU returns the ATT payload size of the link.
func (b btBearer) MTU() int { return b.l.attMTU() }

// ReadFragment returns the next fragment the host delivered.
func (b btBearer) ReadFragment(ctx context.Context) ([]byte, error) {
	return b.l.ReadFragment(ctx)
}

// WriteFragment sends one fragment and waits for the host completion.
func (b btBearer) WriteFragment(ctx context.Context, fragment []byte) error {
	return b.l.WriteFragment(ctx, fragment)
}

// Close releases the host link. The core calls it when the link fails.
func (b btBearer) Close() error {
	b.l.teardown(bluetooth.ErrLinkLost, true)
	return nil
}

// newBridgeLink creates a link before it has an MTU or a core link.
func newBridgeLink(b *bluetoothBridge, s *btSession, id string, peer bluetooth.Addr) *bridgeLink {
	ctx, cancel := context.WithCancel(s.ctx)
	return &bridgeLink{
		bridge:  b,
		session: s,
		id:      id,
		peer:    peer,
		ctx:     ctx,
		cancel:  cancel,
		done:    make(chan struct{}),
		inbound: make(chan []byte, btInboundFragments),
		sends:   make(map[uint64]chan error),
	}
}

// open creates the core link once the MTU is known.
func (l *bridgeLink) open(mtu int) error {
	l.mu.Lock()
	if l.core != nil {
		l.mu.Unlock()
		return nil
	}
	if l.closed {
		l.mu.Unlock()
		return net.ErrClosed
	}
	l.mtu = mtu
	l.mu.Unlock()

	core, err := bluetooth.NewLink(l.ctx, btBearer{l: l}, bluetooth.LinkConfig{
		Local: bluetooth.NewAddr(btLocalAddr),
		Peer:  l.peer,
		Now:   l.bridge.clock.Now,
	})
	if err != nil {
		return err
	}
	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		_ = core.Close()
		return net.ErrClosed
	}
	l.core = core
	l.opened = true
	l.mu.Unlock()
	return nil
}

// Peer returns the redacted peer address.
func (l *bridgeLink) Peer() net.Addr { return l.peer }

// MTU returns the negotiated ATT payload size.
func (l *bridgeLink) MTU() int { return l.attMTU() }

// OpenMain returns the main packet channel.
func (l *bridgeLink) OpenMain() (net.PacketConn, error) {
	return l.openChannel(bluetooth.ChannelMain)
}

// OpenPairing returns the pairing packet channel.
func (l *bridgeLink) OpenPairing() (net.PacketConn, error) {
	return l.openChannel(bluetooth.ChannelPairing)
}

// openChannel opens one logical channel of the core link.
func (l *bridgeLink) openChannel(channel bluetooth.Channel) (net.PacketConn, error) {
	l.mu.Lock()
	core := l.core
	l.mu.Unlock()
	if core == nil {
		return nil, net.ErrClosed
	}
	return core.Open(channel)
}

// Close closes the link, its channels and the host link.
func (l *bridgeLink) Close() error {
	l.teardown(net.ErrClosed, true)
	return nil
}

// ReadFragment returns the next fragment the host delivered.
func (l *bridgeLink) ReadFragment(ctx context.Context) ([]byte, error) {
	if err := l.stopErr(); err != nil {
		return nil, err
	}
	select {
	case data := <-l.inbound:
		if err := l.stopErr(); err != nil {
			return nil, err
		}
		return data, nil
	case <-l.done:
		return nil, l.stopErr()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// WriteFragment sends one fragment and waits for the host completion.
func (l *bridgeLink) WriteFragment(ctx context.Context, fragment []byte) error {
	if err := l.stopErr(); err != nil {
		return err
	}
	mtu := l.attMTU()
	if mtu == 0 {
		return net.ErrClosed
	}
	if len(fragment) == 0 || len(fragment) > mtu {
		return fmt.Errorf("mobile: bluetooth fragment of %d bytes does not fit MTU %d", len(fragment), mtu)
	}

	seq, waiter, err := l.addSend()
	if err != nil {
		return err
	}
	if err := l.stopErr(); err != nil {
		l.dropSend(seq)
		return err
	}
	msg := &mobilev1.BluetoothSend{
		LinkId: l.id,
		Seq:    seq,
		Data:   append([]byte(nil), fragment...),
	}
	if !l.bridge.sessionCall(l.session, "send", func(data []byte) { l.bridge.platform.BluetoothSend(data) }, msg) {
		l.dropSend(seq)
		return errors.New("mobile: the bluetooth send callback failed")
	}

	select {
	case err := <-waiter:
		return err
	case <-ctx.Done():
		l.dropSend(seq)
		return ctx.Err()
	case <-l.done:
		l.dropSend(seq)
		return l.stopErr()
	}
}

// push queues one fragment without blocking the host.
func (l *bridgeLink) push(data []byte) {
	if l.isClosed() {
		return
	}
	select {
	case <-l.done:
		return
	case l.inbound <- data:
	default:
		l.dropped.Add(1)
		l.bridge.metrics.FragmentsDropped(1)
	}
}

// attMTU returns the negotiated MTU.
func (l *bridgeLink) attMTU() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.mtu
}

// isClosed reports whether the link ended.
func (l *bridgeLink) isClosed() bool {
	select {
	case <-l.done:
		return true
	default:
		return false
	}
}

// stopErr returns why the link ended, or nil while it runs.
func (l *bridgeLink) stopErr() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err != nil {
		return l.err
	}
	if l.closed {
		return net.ErrClosed
	}
	return nil
}

// addSend registers one send and its completion channel.
func (l *bridgeLink) addSend() (uint64, chan error, error) {
	l.sendMu.Lock()
	defer l.sendMu.Unlock()
	if l.isClosed() {
		return 0, nil, net.ErrClosed
	}
	if len(l.sends) >= btMaxInflightSends {
		return 0, nil, bluetooth.ErrQueueFull
	}
	seq := l.nextSeq
	l.nextSeq++
	waiter := make(chan error, 1)
	l.sends[seq] = waiter
	return seq, waiter, nil
}

// dropSend removes one send that will not be completed.
func (l *bridgeLink) dropSend(seq uint64) {
	l.sendMu.Lock()
	delete(l.sends, seq)
	l.sendMu.Unlock()
}

// fulfillSend completes one send.
func (l *bridgeLink) fulfillSend(seq uint64, err error) {
	l.sendMu.Lock()
	waiter, ok := l.sends[seq]
	if ok {
		delete(l.sends, seq)
	}
	l.sendMu.Unlock()
	if !ok {
		return
	}
	select {
	case waiter <- err:
	default:
	}
}

// failSends releases every waiter of the link.
func (l *bridgeLink) failSends(err error) {
	l.sendMu.Lock()
	waiters := l.sends
	l.sends = make(map[uint64]chan error)
	l.sendMu.Unlock()
	for _, waiter := range waiters {
		select {
		case waiter <- err:
		default:
		}
	}
}

// takeConnectResult reports whether this is the first host result of the dial.
func (l *bridgeLink) takeConnectResult() bool {
	first := false
	l.resultOnce.Do(func() { first = true })
	return first
}

// signalReady completes a pending connect.
func (l *bridgeLink) signalReady(err error) {
	if l.ready == nil {
		return
	}
	l.readyOnce.Do(func() {
		l.ready <- err
	})
}

// teardown releases the link once and tells the host to close it.
func (l *bridgeLink) teardown(err error, notify bool) {
	if err == nil {
		err = net.ErrClosed
	}
	first := false
	l.closeOnce.Do(func() {
		first = true
		l.mu.Lock()
		if l.err == nil {
			l.err = err
		}
		l.closed = true
		opened := l.opened
		mtu := l.mtu
		core := l.core
		l.mu.Unlock()
		var stats bluetooth.LinkStats
		if core != nil {
			stats = core.Stats()
		}

		l.cancel()
		close(l.done)
		l.failSends(l.stopErr())
		l.signalReady(err)
		l.bridge.removeLink(l)
		if opened {
			reason := bluetooth.CloseReasonOf(err)
			l.bridge.metrics.LinkClosed(reason)
			l.bridge.metrics.FragmentsSent(stats.FragmentsSent)
			l.bridge.metrics.FragmentsReceived(stats.FragmentsReceived)
			l.bridge.metrics.FragmentsDropped(stats.DroppedFragments)
			l.bridge.metrics.DatagramsSent(stats.DatagramsSent)
			l.bridge.metrics.DatagramsReceived(stats.DatagramsReceived)
			l.bridge.metrics.DatagramsDropped(stats.DroppedDatagrams)
			l.bridge.metrics.DatagramsTimedOut(stats.TimedOutDatagrams)
			stats.CloseReason = reason
			if stats.MTUBucket == "" {
				stats.MTUBucket = bluetooth.MTUBucket(mtu)
			}
			l.bridge.log.Debug("bluetooth link closed", stats.LogAttrs()...)
		}
	})
	if first && notify {
		l.bridge.closeCallback(l)
	}
}

// BluetoothStateChanged records the adapter and permission state of the host.
// state is a serialized unison.mobile.v1.BluetoothRadioState.
func BluetoothStateChanged(state []byte) {
	defer observability.HandlePanic()

	b := bluetoothCore()
	if b == nil {
		return
	}
	msg := &mobilev1.BluetoothRadioState{}
	if !b.decode(state, msg) {
		return
	}
	b.applyState(msg)
}

// BluetoothCandidateFound delivers a candidate of a discovery burst. candidate
// is a serialized unison.mobile.v1.BluetoothCandidate.
func BluetoothCandidateFound(candidate []byte) {
	defer observability.HandlePanic()

	b := bluetoothCore()
	if b == nil {
		return
	}
	msg := &mobilev1.BluetoothCandidate{}
	if !b.decode(candidate, msg) {
		return
	}
	b.addCandidate(msg)
}

// BluetoothIncomingLink registers a link a peer opened and returns its ID, or
// an empty string when the core refuses the link. info is a serialized
// unison.mobile.v1.BluetoothIncomingLink.
func BluetoothIncomingLink(info []byte) (id string) {
	defer func() {
		if value := recover(); value != nil {
			observability.CapturePanic(value)
			id = ""
		}
	}()

	b := bluetoothCore()
	if b == nil {
		return ""
	}
	msg := &mobilev1.BluetoothIncomingLink{}
	if !b.decode(info, msg) {
		return ""
	}
	return b.incomingLink(msg)
}

// BluetoothSessionFailed ends a radio session the host could not start. info is
// a serialized unison.mobile.v1.BluetoothSessionFailed.
func BluetoothSessionFailed(info []byte) {
	defer observability.HandlePanic()

	b := bluetoothCore()
	if b == nil {
		return
	}
	msg := &mobilev1.BluetoothSessionFailed{}
	if !b.decode(info, msg) {
		return
	}
	b.sessionFailed(msg)
}

// BluetoothConnectResult completes an outgoing link. info is a serialized
// unison.mobile.v1.BluetoothConnectResult.
func BluetoothConnectResult(info []byte) {
	defer observability.HandlePanic()

	b := bluetoothCore()
	if b == nil {
		return
	}
	msg := &mobilev1.BluetoothConnectResult{}
	if !b.decode(info, msg) {
		return
	}
	b.connectResult(msg)
}

// BluetoothLinkClosed reports a link the host closed. info is a serialized
// unison.mobile.v1.BluetoothLinkClosed.
func BluetoothLinkClosed(info []byte) {
	defer observability.HandlePanic()

	b := bluetoothCore()
	if b == nil {
		return
	}
	msg := &mobilev1.BluetoothLinkClosed{}
	if !b.decode(info, msg) {
		return
	}
	b.linkClosed(msg)
}

// BluetoothFragment delivers one received fragment. info is a serialized
// unison.mobile.v1.BluetoothFragment.
func BluetoothFragment(info []byte) {
	defer observability.HandlePanic()

	b := bluetoothCore()
	if b == nil {
		return
	}
	msg := &mobilev1.BluetoothFragment{}
	if !b.decode(info, msg) {
		return
	}
	b.fragment(msg)
}

// BluetoothSendResult completes one send. info is a serialized
// unison.mobile.v1.BluetoothSendResult.
func BluetoothSendResult(info []byte) {
	defer observability.HandlePanic()

	b := bluetoothCore()
	if b == nil {
		return
	}
	msg := &mobilev1.BluetoothSendResult{}
	if !b.decode(info, msg) {
		return
	}
	b.sendResult(msg)
}

// bluetoothCore returns the bridge of the running core, or nil.
func bluetoothCore() *bluetoothBridge {
	c := runningCore()
	if c == nil {
		return nil
	}
	return c.bt
}

// permissionFromLocal maps the local API permission to the port.
func permissionFromLocal(value localv1.BluetoothPermission) ports.BluetoothPermission {
	switch value {
	case localv1.BluetoothPermission_BLUETOOTH_PERMISSION_GRANTED:
		return ports.PermissionGranted
	case localv1.BluetoothPermission_BLUETOOTH_PERMISSION_DENIED:
		return ports.PermissionDenied
	default:
		return ports.PermissionUnknown
	}
}

// adapterFromLocal maps the local API adapter state to the port.
func adapterFromLocal(value localv1.BluetoothAdapter) ports.BluetoothAdapter {
	switch value {
	case localv1.BluetoothAdapter_BLUETOOTH_ADAPTER_ON:
		return ports.AdapterOn
	case localv1.BluetoothAdapter_BLUETOOTH_ADAPTER_OFF:
		return ports.AdapterOff
	default:
		return ports.AdapterUnknown
	}
}

// bluetoothError maps a host error of a connect or a close to the port.
func bluetoothError(value mobilev1.BluetoothError, detail string) error {
	switch value {
	case mobilev1.BluetoothError_BLUETOOTH_ERROR_UNSUPPORTED:
		return ports.ErrBluetoothUnsupported
	case mobilev1.BluetoothError_BLUETOOTH_ERROR_PERMISSION:
		return ports.ErrBluetoothPermission
	case mobilev1.BluetoothError_BLUETOOTH_ERROR_ADAPTER_OFF:
		return ports.ErrBluetoothOff
	case mobilev1.BluetoothError_BLUETOOTH_ERROR_BUSY:
		return ports.ErrBluetoothBusy
	case mobilev1.BluetoothError_BLUETOOTH_ERROR_LINK_LOST:
		return bluetooth.ErrLinkLost
	case mobilev1.BluetoothError_BLUETOOTH_ERROR_TIMEOUT:
		return context.DeadlineExceeded
	default:
		if detail == "" {
			return errors.New("mobile: bluetooth operation failed")
		}
		return fmt.Errorf("mobile: bluetooth operation failed: %s", limitText(detail, btMaxDetailBytes))
	}
}

// sendError maps a host error of a send to the bearer contract.
func sendError(value mobilev1.BluetoothError) error {
	switch value {
	case mobilev1.BluetoothError_BLUETOOTH_ERROR_BUSY:
		return bluetooth.ErrQueueFull
	case mobilev1.BluetoothError_BLUETOOTH_ERROR_TIMEOUT:
		return context.DeadlineExceeded
	default:
		return bluetooth.ErrLinkLost
	}
}

// limitText truncates a host string to a byte budget without a broken rune.
func limitText(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return strings.ToValidUTF8(value[:limit], "")
}
