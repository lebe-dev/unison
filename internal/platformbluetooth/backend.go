package platformbluetooth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
)

// Backend implements ports.Bluetooth over a platform radio.
//
// One backend owns one radio session. The session starts with a context and
// stops when that context ends or Stop is called; both paths close the platform
// session and every link and scan it created, so a callback of a stopped
// session has nowhere to go.
type Backend struct {
	radio   Platform
	log     *slog.Logger
	metrics *corebt.Metrics

	// startMu serializes Start and Stop, which open and close one session.
	startMu sync.Mutex
	// poll is how often a running session checks the radio state.
	poll time.Duration

	mu      sync.Mutex
	session Session
	ctx     context.Context
	cancel  context.CancelFunc
	links   map[*link]struct{}
	scans   map[*scan]struct{}
	pumping bool
	pumpGen uint64
}

// Interfaces provided by the backend.
var (
	_ ports.Bluetooth           = (*Backend)(nil)
	_ ports.BluetoothCapability = (*Backend)(nil)
	_ corebt.Reporter           = (*Backend)(nil)
)

// New returns a backend over the given platform.
func New(radio Platform) *Backend {
	return &Backend{
		radio:   radio,
		log:     slog.New(slog.DiscardHandler),
		metrics: corebt.NewMetrics(),
		poll:    stateInterval,
		links:   make(map[*link]struct{}),
		scans:   make(map[*scan]struct{}),
	}
}

// SetLogger sets the logger of the backend. Call it before Start.
func (b *Backend) SetLogger(log *slog.Logger) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	b.log = log
}

// Counters returns the bounded counters of the backend.
func (b *Backend) Counters() corebt.Counters { return b.metrics.Snapshot() }

// Start starts a radio session with the given metadata and advertisement.
func (b *Backend) Start(ctx context.Context, cfg ports.BluetoothConfig) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(cfg.Metadata) > corebt.MaxMetadataSize {
		return fmt.Errorf("%w: metadata of %d bytes", ErrConfig, len(cfg.Metadata))
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := availability(b.radio.State()); err != nil {
		b.log.Debug("bluetooth session start failed",
			"reason", corebt.CloseReasonOf(err).String())
		return err
	}
	metadata := bytes.Clone(cfg.Metadata)

	b.startMu.Lock()
	defer b.startMu.Unlock()

	b.mu.Lock()
	if b.session != nil {
		b.mu.Unlock()
		return ports.ErrBluetoothBusy
	}
	b.mu.Unlock()

	session, err := b.radio.Open(ctx, Config{Metadata: metadata, Advertise: cfg.Advertise})
	if err != nil {
		b.log.Debug("bluetooth session start failed",
			"reason", corebt.CloseReasonOf(err).String(), "error", err)
		return err
	}
	b.metrics.SessionStarted()
	b.log.Debug("bluetooth session started", "advertise", cfg.Advertise, "metadata_bytes", len(metadata))

	sessionCtx, cancel := context.WithCancel(ctx) //nolint:gosec // Stop calls the cancel function.
	b.mu.Lock()
	b.session = session
	b.ctx = sessionCtx
	b.cancel = cancel
	b.mu.Unlock()

	go b.watch(sessionCtx, session)
	return nil
}

// watch stops the session when its context ends or the radio becomes unusable.
func (b *Backend) watch(ctx context.Context, session Session) {
	interval := b.poll
	if interval <= 0 {
		interval = stateInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			b.startMu.Lock()
			b.stop(session)
			b.startMu.Unlock()
			return
		case <-ticker.C:
			if availability(b.radio.State()) == nil {
				continue
			}
			b.startMu.Lock()
			b.stop(session)
			b.startMu.Unlock()
			return
		}
	}
}

// UpdateMetadata replaces the metadata record of the running session.
func (b *Backend) UpdateMetadata(metadata []byte) error {
	if len(metadata) > corebt.MaxMetadataSize {
		return fmt.Errorf("%w: metadata of %d bytes", ErrConfig, len(metadata))
	}
	b.startMu.Lock()
	defer b.startMu.Unlock()
	b.mu.Lock()
	session := b.session
	b.mu.Unlock()
	if session == nil {
		return ErrSession
	}
	return session.SetMetadata(bytes.Clone(metadata))
}

// Scan runs one discovery burst until ctx is done.
func (b *Backend) Scan(ctx context.Context) (<-chan ports.BluetoothCandidate, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s := newScan()
	if err := availability(b.radio.State()); err != nil {
		return nil, err
	}

	b.mu.Lock()
	session := b.session
	if session == nil {
		b.mu.Unlock()
		return nil, ErrSession
	}
	if len(b.scans) == 0 {
		if err := session.StartScan(); err != nil {
			b.mu.Unlock()
			b.metrics.ScanBurstFailed()
			b.log.Debug("bluetooth scan burst failed", "error", err)
			return nil, err
		}
	}
	b.scans[s] = struct{}{}
	b.metrics.ScanBurstStarted()
	pump := !b.pumping
	b.pumping = true
	if pump {
		b.pumpGen++
	}
	gen := b.pumpGen
	b.mu.Unlock()

	if pump {
		go b.pump(session, gen)
	}
	go func() {
		<-ctx.Done()
		b.endScan(s)
	}()
	return s.events, nil
}

// pump delivers the candidates of the session to every running burst.
func (b *Backend) pump(session Session, gen uint64) {
	for {
		b.mu.Lock()
		if b.pumpGen != gen || b.session != session {
			b.mu.Unlock()
			return
		}
		if len(b.scans) == 0 {
			b.pumping = false
			b.pumpGen++
			b.mu.Unlock()
			return
		}
		targets := make([]*scan, 0, len(b.scans))
		for s := range b.scans {
			targets = append(targets, s)
		}
		b.mu.Unlock()

		found, err := session.NextCandidate(candidateWait)
		switch {
		case errors.Is(err, ErrTimeout):
			continue
		case errors.Is(err, corebt.ErrClosed):
			// The platform ended discovery on its own. The bursts cannot see
			// new peers, so end them without reporting a failure.
			b.log.Debug("bluetooth scan ended by the platform")
			b.endAllScans()
			return
		case err != nil:
			b.metrics.ScanBurstFailed()
			b.log.Debug("bluetooth scan burst ended with an error", "error", err)
			b.endAllScans()
			return
		}
		b.metrics.ScanCandidate()
		for _, s := range targets {
			s.offer(found)
		}
	}
}

// endScan removes one burst and stops discovery with the last one.
func (b *Backend) endScan(s *scan) {
	b.mu.Lock()
	if _, ok := b.scans[s]; !ok {
		b.mu.Unlock()
		s.close()
		return
	}
	delete(b.scans, s)
	last := len(b.scans) == 0
	session := b.session
	if last && session != nil {
		_ = session.StopScan()
	}
	b.mu.Unlock()

	b.metrics.ScanBurstFinished()
	b.log.Debug("bluetooth scan burst ended")
	s.close()
}

// endAllScans closes every burst after the session stopped.
func (b *Backend) endAllScans() {
	b.mu.Lock()
	scans := make([]*scan, 0, len(b.scans))
	for s := range b.scans {
		scans = append(scans, s)
	}
	b.scans = make(map[*scan]struct{})
	b.pumping = false
	b.pumpGen++
	b.mu.Unlock()

	b.closeScans(scans)
}

// closeScans closes bursts that were already removed from the session and
// counts their end.
func (b *Backend) closeScans(scans []*scan) {
	for _, s := range scans {
		s.close()
	}
	for range scans {
		b.metrics.ScanBurstFinished()
	}
}

// Connect opens a link to a candidate.
func (b *Backend) Connect(ctx context.Context, c ports.BluetoothCandidate) (ports.BluetoothLink, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if c.ID == "" {
		return nil, fmt.Errorf("%w: empty candidate ID", ErrCandidate)
	}
	if strings.IndexByte(c.ID, 0) >= 0 {
		return nil, fmt.Errorf("%w: candidate ID contains NUL", ErrCandidate)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.mu.Lock()
	session := b.session
	b.mu.Unlock()
	if session == nil {
		return nil, ErrSession
	}

	bearer, err := session.Connect(ctx, c.ID)
	if err != nil {
		b.log.Debug("bluetooth connect failed", "reason", corebt.CloseReasonOf(err).String())
		return nil, err
	}
	return b.adopt(session, bearer)
}

// Accept returns the next link a peer opened.
func (b *Backend) Accept(ctx context.Context) (ports.BluetoothLink, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		b.mu.Lock()
		session := b.session
		b.mu.Unlock()
		if session == nil {
			return nil, ErrSession
		}

		bearer, err := session.Accept(acceptWait)
		switch {
		case errors.Is(err, ErrTimeout):
			continue
		case err != nil:
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, err
		}
		return b.adopt(session, bearer)
	}
}

// State returns the state of the radio.
func (b *Backend) State() ports.BluetoothState {
	return b.radio.State()
}

// Capability reports whether the platform provides a radio without opening it.
func (b *Backend) Capability() ports.BluetoothState {
	return b.radio.Capability()
}

// Stop stops the session and closes every link and scan.
func (b *Backend) Stop() error {
	b.startMu.Lock()
	defer b.startMu.Unlock()

	b.mu.Lock()
	session := b.session
	b.mu.Unlock()
	if session != nil {
		b.log.Debug("bluetooth session stop requested")
		b.stop(session)
	}
	return nil
}

// stop closes one session exactly once. It runs after the session was removed,
// so a concurrent Stop finds nothing to close.
func (b *Backend) stop(session Session) {
	b.mu.Lock()
	if b.session != session {
		b.mu.Unlock()
		return
	}
	b.session = nil
	cancel := b.cancel
	b.cancel = nil
	b.ctx = nil

	links := make([]*link, 0, len(b.links))
	for l := range b.links {
		links = append(links, l)
	}
	b.links = make(map[*link]struct{})
	scans := make([]*scan, 0, len(b.scans))
	for s := range b.scans {
		scans = append(scans, s)
	}
	b.scans = make(map[*scan]struct{})
	b.pumping = false
	b.pumpGen++
	b.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	_ = session.Close()
	for _, l := range links {
		l.closeWith(corebt.CloseSessionEnded)
	}
	b.closeScans(scans)
	b.metrics.SessionStopped()
	b.log.Debug("bluetooth session stopped", "links", len(links), "scans", len(scans))
	b.log.Debug("bluetooth counters", b.metrics.Snapshot().LogAttrs()...)
}

// adopt wraps a platform link and registers it with the session.
func (b *Backend) adopt(session Session, bearer Link) (ports.BluetoothLink, error) {
	if bearer == nil {
		return nil, corebt.ErrLinkLost
	}

	b.mu.Lock()
	parent := b.ctx
	current := b.session == session && parent != nil
	b.mu.Unlock()
	if !current {
		_ = bearer.Close()
		return nil, corebt.ErrClosed
	}

	ctx, cancel := context.WithCancel(parent) //nolint:gosec // Close calls the cancel function.
	mtu := clampMTU(bearer.MTU())
	l := &link{
		backend: b,
		bearer:  boundedBearer{Link: bearer, mtu: mtu},
		peer:    corebt.NewAddr(bearer.ID()),
		mtu:     mtu,
		ctx:     ctx,
		cancel:  cancel,
	}

	b.mu.Lock()
	if b.session != session {
		b.mu.Unlock()
		cancel()
		_ = bearer.Close()
		return nil, corebt.ErrClosed
	}
	b.links[l] = struct{}{}
	b.mu.Unlock()
	b.metrics.LinkOpened()
	b.metrics.NegotiatedMTU(mtu)
	b.log.Debug("bluetooth link opened", "mtu", corebt.MTUBucket(mtu))
	return l, nil
}

// forget removes a link that was closed by its owner.
func (b *Backend) forget(l *link) {
	b.mu.Lock()
	delete(b.links, l)
	b.mu.Unlock()
}

// scan is one discovery burst. A candidate is offered once per burst until its
// metadata changes.
type scan struct {
	events chan ports.BluetoothCandidate

	mu     sync.Mutex
	seen   map[string][]byte
	closed bool
}

// newScan returns an empty burst.
func newScan() *scan {
	return &scan{
		events: make(chan ports.BluetoothCandidate, scanBuffer),
		seen:   make(map[string][]byte),
	}
}

// offer delivers a candidate without blocking the pump.
func (s *scan) offer(c Candidate) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if previous, ok := s.seen[c.ID]; ok && bytes.Equal(previous, c.Metadata) {
		return
	}
	s.seen[c.ID] = bytes.Clone(c.Metadata)
	select {
	case s.events <- ports.BluetoothCandidate{
		ID:       c.ID,
		Addr:     corebt.NewAddr(c.ID),
		Metadata: bytes.Clone(c.Metadata),
	}:
	default:
	}
}

// close closes the candidate channel.
func (s *scan) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	close(s.events)
}

// boundedBearer reports the clamped ATT payload to the packet layer, so a
// platform that negotiates more than the fragment format accepts still works.
type boundedBearer struct {
	Link
	mtu int
}

// MTU returns the clamped ATT payload.
func (b boundedBearer) MTU() int { return b.mtu }

// link is one physical link of the session. It owns the packet layer of the
// bearer and the two logical channels of the port.
type link struct {
	backend *Backend
	bearer  boundedBearer
	peer    corebt.Addr
	mtu     int

	ctx    context.Context
	cancel context.CancelFunc

	mu        sync.Mutex
	packet    *corebt.Link
	closed    bool
	closeOnce sync.Once
}

// link implements ports.BluetoothLink.
var _ ports.BluetoothLink = (*link)(nil)

// Peer returns the redacted address of the peer.
func (l *link) Peer() net.Addr { return l.peer }

// MTU returns the ATT payload size of the link.
func (l *link) MTU() int { return l.mtu }

// OpenMain returns the main packet channel.
func (l *link) OpenMain() (net.PacketConn, error) { return l.open(corebt.ChannelMain) }

// OpenPairing returns the pairing packet channel.
func (l *link) OpenPairing() (net.PacketConn, error) { return l.open(corebt.ChannelPairing) }

// open returns the packet connection of one logical channel.
func (l *link) open(channel corebt.Channel) (net.PacketConn, error) {
	packet, err := l.packetConn()
	if err != nil {
		return nil, err
	}
	return packet.Open(channel)
}

// packetConn returns the packet layer of the link, opened on first use.
func (l *link) packetConn() (*corebt.Link, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil, corebt.ErrClosed
	}
	if l.packet != nil {
		return l.packet, nil
	}
	packet, err := corebt.NewLink(l.ctx, l.bearer, corebt.LinkConfig{
		Local: corebt.NewAddr("local"),
		Peer:  l.peer,
	})
	if err != nil {
		return nil, err
	}
	l.packet = packet
	return packet, nil
}

// Close closes the link and both of its channels.
func (l *link) Close() error {
	l.closeWith(corebt.CloseLocal)
	return nil
}

// closeWith closes the link and reports why it ended.
func (l *link) closeWith(reason corebt.CloseReason) {
	l.closeOnce.Do(func() {
		l.mu.Lock()
		l.closed = true
		packet := l.packet
		l.mu.Unlock()
		var stats corebt.LinkStats
		if packet != nil {
			stats = packet.Stats()
		}

		l.cancel()
		if packet != nil {
			_ = packet.Close()
		}
		_ = l.bearer.Close()
		l.backend.forget(l)
		l.backend.metrics.LinkClosed(reason)
		l.backend.metrics.FragmentsSent(stats.FragmentsSent)
		l.backend.metrics.FragmentsReceived(stats.FragmentsReceived)
		l.backend.metrics.FragmentsDropped(stats.DroppedFragments)
		l.backend.metrics.DatagramsSent(stats.DatagramsSent)
		l.backend.metrics.DatagramsReceived(stats.DatagramsReceived)
		l.backend.metrics.DatagramsDropped(stats.DroppedDatagrams)
		l.backend.metrics.DatagramsTimedOut(stats.TimedOutDatagrams)
		stats.CloseReason = reason
		l.backend.log.Debug("bluetooth link closed", stats.LogAttrs()...)
	})
}
