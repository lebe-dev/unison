// Package fake provides deterministic in-memory implementations of the
// platform ports.
//
// Bluetooth is an emulated radio shared by every adapter the same Radio
// creates. Links carry the production fragment frames, so a test exercises the
// real codecs and packet connection above the emulated bearer.
package fake

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
)

// Defaults of the emulated radio.
const (
	// DefaultMTU is the ATT payload of a new link.
	DefaultMTU = bluetooth.MaxMTU
	// DefaultQueueFragments bounds the fragments waiting at one end of a link.
	DefaultQueueFragments = 256
	// DefaultAcceptedLinks bounds the inbound links waiting for Accept.
	DefaultAcceptedLinks = 8

	scanBuffer   = 16
	reorderDelay = time.Millisecond
)

// Errors of the fake radio.
var (
	// ErrStarted reports a radio that is already started.
	ErrStarted = errors.New("fake bluetooth: radio session is started")
	// ErrNotStarted reports an operation without a radio session.
	ErrNotStarted = errors.New("fake bluetooth: radio session is not started")
	// ErrCandidate reports a candidate that is gone.
	ErrCandidate = errors.New("fake bluetooth: candidate is gone")
)

// Profile controls the links a radio creates. Every field is applied to new
// links only.
type Profile struct {
	// MTU is the ATT payload size of a link.
	MTU int
	// Latency delays every fragment.
	Latency time.Duration
	// Loss drops a fragment with this probability.
	Loss float64
	// Duplicate delivers a fragment twice with this probability.
	Duplicate float64
	// Reorder holds a fragment for the next one with this probability.
	Reorder float64
	// QueueFragments bounds the fragments waiting at one end of a link.
	QueueFragments int
	// QueueDatagrams bounds the complete datagrams waiting for a reader. Zero
	// keeps the link default.
	QueueDatagrams int
	// Credits bounds the fragments a link hands to the bearer at once. Zero
	// keeps the link default.
	Credits int
	// Seed selects the fragment generator, which makes a run reproducible.
	Seed uint64
}

// DefaultProfile returns a lossless link with the largest ATT payload.
func DefaultProfile() Profile {
	return Profile{
		MTU:            DefaultMTU,
		QueueFragments: DefaultQueueFragments,
	}
}

// withDefaults fills the zero fields with the package defaults.
func (p Profile) withDefaults() Profile {
	if p.MTU == 0 {
		p.MTU = DefaultMTU
	}
	if p.QueueFragments == 0 {
		p.QueueFragments = DefaultQueueFragments
	}
	return p
}

// validate reports whether the profile is inside the supported range.
func (p Profile) validate() error {
	if p.MTU < bluetooth.MinMTU || p.MTU > bluetooth.MaxMTU {
		return fmt.Errorf("fake bluetooth: mtu %d outside [%d, %d]", p.MTU, bluetooth.MinMTU, bluetooth.MaxMTU)
	}
	if p.Latency < 0 {
		return fmt.Errorf("fake bluetooth: negative latency %s", p.Latency)
	}
	for name, value := range map[string]float64{"loss": p.Loss, "duplicate": p.Duplicate, "reorder": p.Reorder} {
		if value < 0 || value > 1 {
			return fmt.Errorf("fake bluetooth: %s %v outside [0, 1]", name, value)
		}
	}
	if p.QueueFragments < 0 {
		return fmt.Errorf("fake bluetooth: negative queue %d", p.QueueFragments)
	}
	if p.QueueDatagrams < 0 || p.QueueDatagrams > bluetooth.DefaultQueueDatagrams {
		return fmt.Errorf("fake bluetooth: queue of %d datagrams outside [0, %d]", p.QueueDatagrams, bluetooth.DefaultQueueDatagrams)
	}
	if p.Credits < 0 || p.Credits > bluetooth.DefaultCredits {
		return fmt.Errorf("fake bluetooth: %d credits outside [0, %d]", p.Credits, bluetooth.DefaultCredits)
	}
	return nil
}

// Radio is the in-memory Bluetooth medium. Adapters of one radio discover and
// connect to each other in one process.
type Radio struct {
	mu       sync.Mutex
	profile  Profile
	adapters []*Bluetooth
	next     int
	closed   bool
}

// NewRadio returns an empty radio with the default profile.
func NewRadio() *Radio {
	return &Radio{profile: DefaultProfile()}
}

// SetProfile sets the profile of the links created after the call.
func (r *Radio) SetProfile(profile Profile) error {
	profile = profile.withDefaults()
	if err := profile.validate(); err != nil {
		return err
	}
	r.mu.Lock()
	r.profile = profile
	r.mu.Unlock()
	return nil
}

// Profile returns the current profile.
func (r *Radio) Profile() Profile {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.profile
}

// Adapter creates an adapter attached to the radio. Adapter IDs come from the
// creation order, so a test is reproducible.
func (r *Radio) Adapter() *Bluetooth {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.next++
	b := &Bluetooth{
		radio:      r,
		id:         fmt.Sprintf("link-%d", r.next),
		supported:  true,
		adapter:    ports.AdapterOn,
		permission: ports.PermissionGranted,
		scans:      make(map[*scan]struct{}),
		links:      make(map[*BluetoothLink]struct{}),
		signal:     make(chan struct{}, 1),
		stateCh:    make(chan struct{}, 1),
	}
	r.adapters = append(r.adapters, b)
	return b
}

// Close stops every adapter of the radio.
func (r *Radio) Close() error {
	r.mu.Lock()
	r.closed = true
	adapters := r.adapters
	r.mu.Unlock()
	for _, adapter := range adapters {
		_ = adapter.Stop()
	}
	return nil
}

// Bluetooth is an emulated adapter and implements ports.Bluetooth.
type Bluetooth struct {
	radio *Radio
	id    string

	// All fields below are guarded by radio.mu.
	started    bool
	advertise  bool
	metadata   []byte
	supported  bool
	adapter    ports.BluetoothAdapter
	permission ports.BluetoothPermission
	detail     string
	session    context.Context
	stop       context.CancelFunc
	scans      map[*scan]struct{}
	accepted   []*BluetoothLink
	links      map[*BluetoothLink]struct{}
	signal     chan struct{}
	stateCh    chan struct{}
}

// Bluetooth implements ports.Bluetooth and ports.BluetoothStateNotifier.
var (
	_ ports.Bluetooth              = (*Bluetooth)(nil)
	_ ports.BluetoothStateNotifier = (*Bluetooth)(nil)
)

// StateChanged returns a channel signaled when the emulated radio state changes.
func (b *Bluetooth) StateChanged() <-chan struct{} { return b.stateCh }

// notifyState signals listeners that the emulated radio state changed.
func (b *Bluetooth) notifyState() {
	select {
	case b.stateCh <- struct{}{}:
	default:
	}
}

// Start starts a radio session.
func (b *Bluetooth) Start(ctx context.Context, cfg ports.BluetoothConfig) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(cfg.Metadata) > bluetooth.MaxMetadataSize {
		return fmt.Errorf("fake bluetooth: metadata of %d bytes", len(cfg.Metadata))
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	r := b.radio
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return net.ErrClosed
	}
	if err := b.unavailableLocked(); err != nil {
		r.mu.Unlock()
		return err
	}
	if b.started {
		r.mu.Unlock()
		return ErrStarted
	}
	session, stop := context.WithCancel(ctx) //nolint:gosec // Stop calls the cancel function.
	b.session = session
	b.stop = stop
	b.started = true
	b.advertise = cfg.Advertise
	b.metadata = bytes.Clone(cfg.Metadata)
	r.notifyLocked()
	r.mu.Unlock()

	go func() {
		<-session.Done()
		b.stopForSession(&session)
	}()
	return nil
}

// UpdateMetadata replaces the metadata record of the session.
func (b *Bluetooth) UpdateMetadata(metadata []byte) error {
	if len(metadata) > bluetooth.MaxMetadataSize {
		return fmt.Errorf("fake bluetooth: metadata of %d bytes", len(metadata))
	}
	r := b.radio
	r.mu.Lock()
	defer r.mu.Unlock()
	if !b.started {
		return ErrNotStarted
	}
	b.metadata = bytes.Clone(metadata)
	r.notifyLocked()
	return nil
}

// Scan starts a discovery burst and returns the candidates found until ctx is
// done.
func (b *Bluetooth) Scan(ctx context.Context) (<-chan ports.BluetoothCandidate, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	r := b.radio
	r.mu.Lock()
	if !b.started {
		r.mu.Unlock()
		return nil, ErrNotStarted
	}
	if err := b.unavailableLocked(); err != nil {
		r.mu.Unlock()
		return nil, err
	}
	s := &scan{
		ch:   make(chan ports.BluetoothCandidate, scanBuffer),
		seen: make(map[string][]byte),
	}
	b.scans[s] = struct{}{}
	for _, adapter := range r.adapters {
		if adapter == b || !adapter.advertisingLocked() {
			continue
		}
		s.offer(adapter.candidateLocked())
	}
	r.mu.Unlock()

	go func() {
		<-ctx.Done()
		r.mu.Lock()
		delete(b.scans, s)
		r.mu.Unlock()
		s.close()
	}()
	return s.ch, nil
}

// Connect opens a link to a candidate found by a scan.
func (b *Bluetooth) Connect(ctx context.Context, candidate ports.BluetoothCandidate) (ports.BluetoothLink, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	r := b.radio
	r.mu.Lock()
	defer r.mu.Unlock()
	if !b.started {
		return nil, ErrNotStarted
	}
	if err := b.unavailableLocked(); err != nil {
		return nil, err
	}
	peer := r.findLocked(candidate.ID)
	if peer == nil || peer == b || !peer.advertisingLocked() {
		return nil, ErrCandidate
	}
	peer.pruneAcceptedLocked()
	if len(peer.accepted) >= DefaultAcceptedLinks {
		return nil, ports.ErrBluetoothBusy
	}

	from, to := newLinkPair(b, peer, r.profile)
	from.ctx, to.ctx = b.session, peer.session
	b.links[from] = struct{}{}
	peer.links[to] = struct{}{}
	peer.accepted = append(peer.accepted, to)
	signal(peer.signal)
	return from, nil
}

// pruneAcceptedLocked removes links that closed before Accept observed them. The
// caller holds radio.mu.
func (b *Bluetooth) pruneAcceptedLocked() {
	open := b.accepted[:0]
	for _, link := range b.accepted {
		if !link.medium.isClosed() {
			open = append(open, link)
		}
	}
	clear(b.accepted[len(open):])
	b.accepted = open
}

// Accept returns the next link a peer opened.
func (b *Bluetooth) Accept(ctx context.Context) (ports.BluetoothLink, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		r := b.radio
		r.mu.Lock()
		if !b.started {
			r.mu.Unlock()
			return nil, ErrNotStarted
		}
		for len(b.accepted) > 0 {
			link := b.accepted[0]
			b.accepted[0] = nil
			b.accepted = b.accepted[1:]
			if link.medium.isClosed() {
				continue
			}
			r.mu.Unlock()
			return link, nil
		}
		signalCh := b.signal
		r.mu.Unlock()

		select {
		case <-signalCh:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// State returns the state of the adapter.
func (b *Bluetooth) State() ports.BluetoothState {
	b.radio.mu.Lock()
	defer b.radio.mu.Unlock()
	return ports.BluetoothState{
		Supported:  b.supported,
		Permission: b.permission,
		Adapter:    b.adapter,
		Detail:     b.detail,
	}
}

// Stop stops the session and closes every link and scan.
func (b *Bluetooth) Stop() error {
	b.stopForSession(nil)
	return nil
}

// stopForSession releases one session. When expected is non-nil, a replacement
// session is left running. A nil expected releases the running session.
func (b *Bluetooth) stopForSession(expected *context.Context) {
	links, accepted, scans, stop := b.stopSession(expected)
	for _, link := range links {
		_ = link.Close()
	}
	for _, link := range accepted {
		_ = link.Close()
	}
	for _, s := range scans {
		s.close()
	}
	if stop != nil {
		stop()
	}
}

// SetAdapter switches the emulated adapter on or off. Turning it off stops the
// session.
func (b *Bluetooth) SetAdapter(on bool) {
	state := ports.AdapterOff
	if on {
		state = ports.AdapterOn
	}
	b.radio.mu.Lock()
	if b.adapter == state {
		b.radio.mu.Unlock()
		return
	}
	b.adapter = state
	b.radio.mu.Unlock()
	b.notifyState()
	if !on {
		_ = b.Stop()
	}
}

// SetPermission sets the permission state. A denied permission stops the
// session.
func (b *Bluetooth) SetPermission(permission ports.BluetoothPermission) {
	b.radio.mu.Lock()
	b.permission = permission
	b.radio.mu.Unlock()
	b.notifyState()
	if permission != ports.PermissionGranted {
		_ = b.Stop()
	}
}

// SetSupported marks the adapter as supported or not. An unsupported adapter
// stops the session.
func (b *Bluetooth) SetSupported(supported bool) {
	b.radio.mu.Lock()
	b.supported = supported
	b.radio.mu.Unlock()
	b.notifyState()
	if !supported {
		_ = b.Stop()
	}
}

// SetDetail sets the explanation reported in the radio state.
func (b *Bluetooth) SetDetail(detail string) {
	b.radio.mu.Lock()
	b.detail = detail
	b.radio.mu.Unlock()
	b.notifyState()
}

// LinkCount returns the number of open links of the adapter.
func (b *Bluetooth) LinkCount() int {
	b.radio.mu.Lock()
	defer b.radio.mu.Unlock()
	return len(b.links)
}

// ID returns the identifier the radio assigned to the adapter.
func (b *Bluetooth) ID() string { return b.id }

// stopSession removes the session state under radio.mu. When expected is
// non-nil the session only stops if it matches.
func (b *Bluetooth) stopSession(expected *context.Context) (links, accepted []*BluetoothLink, scans []*scan, stop context.CancelFunc) {
	r := b.radio
	r.mu.Lock()
	defer r.mu.Unlock()
	if !b.started || (expected != nil && b.session != *expected) {
		return nil, nil, nil, nil
	}
	b.started = false
	b.advertise = false
	stop = b.stop
	b.stop = nil
	b.session = nil
	for link := range b.links {
		links = append(links, link)
	}
	b.links = make(map[*BluetoothLink]struct{})
	accepted = b.accepted
	b.accepted = nil
	for s := range b.scans {
		scans = append(scans, s)
	}
	b.scans = make(map[*scan]struct{})
	signal(b.signal)
	return links, accepted, scans, stop
}

// unavailableLocked reports why the adapter cannot start a session.
func (b *Bluetooth) unavailableLocked() error {
	switch {
	case !b.supported:
		return ports.ErrBluetoothUnsupported
	case b.adapter != ports.AdapterOn:
		return ports.ErrBluetoothOff
	case b.permission != ports.PermissionGranted:
		return ports.ErrBluetoothPermission
	default:
		return nil
	}
}

// advertisingLocked reports whether the adapter publishes its service.
func (b *Bluetooth) advertisingLocked() bool {
	return b.started && b.advertise && b.unavailableLocked() == nil
}

// candidateLocked returns the candidate of the adapter.
func (b *Bluetooth) candidateLocked() ports.BluetoothCandidate {
	return ports.BluetoothCandidate{
		ID:       b.id,
		Addr:     bluetooth.NewAddr(b.id),
		Metadata: bytes.Clone(b.metadata),
	}
}

// findLocked returns the adapter with the candidate ID.
func (r *Radio) findLocked(id string) *Bluetooth {
	for _, adapter := range r.adapters {
		if adapter.id == id {
			return adapter
		}
	}
	return nil
}

// notifyLocked offers every advertising adapter to every scan.
func (r *Radio) notifyLocked() {
	for _, watcher := range r.adapters {
		for s := range watcher.scans {
			for _, advertiser := range r.adapters {
				if advertiser == watcher || !advertiser.advertisingLocked() {
					continue
				}
				s.offer(advertiser.candidateLocked())
			}
		}
	}
}

// scan is one discovery burst.
type scan struct {
	ch chan ports.BluetoothCandidate

	mu     sync.Mutex
	seen   map[string][]byte
	closed bool
}

// offer sends a candidate once until its metadata changes.
func (s *scan) offer(candidate ports.BluetoothCandidate) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if previous, ok := s.seen[candidate.ID]; ok && bytes.Equal(previous, candidate.Metadata) {
		return
	}
	s.seen[candidate.ID] = bytes.Clone(candidate.Metadata)
	select {
	case s.ch <- candidate:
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
	close(s.ch)
}

// BluetoothLink is an emulated link and implements ports.BluetoothLink.
type BluetoothLink struct {
	owner   *Bluetooth
	peer    *Bluetooth
	medium  *linkMedium
	end     *linkEnd
	profile Profile
	ctx     context.Context

	mu   sync.Mutex
	link *bluetooth.Link
}

// BluetoothLink implements ports.BluetoothLink.
var _ ports.BluetoothLink = (*BluetoothLink)(nil)

// Peer returns the redacted address of the peer.
func (l *BluetoothLink) Peer() net.Addr { return bluetooth.NewAddr(l.peer.id) }

// MTU returns the ATT payload size of the link.
func (l *BluetoothLink) MTU() int { return l.profile.MTU }

// OpenMain returns the main packet channel.
func (l *BluetoothLink) OpenMain() (net.PacketConn, error) {
	link, err := l.ensureLink()
	if err != nil {
		return nil, err
	}
	return link.Open(bluetooth.ChannelMain)
}

// OpenPairing returns the pairing packet channel.
func (l *BluetoothLink) OpenPairing() (net.PacketConn, error) {
	link, err := l.ensureLink()
	if err != nil {
		return nil, err
	}
	return link.Open(bluetooth.ChannelPairing)
}

// Close closes the link and both of its channels.
func (l *BluetoothLink) Close() error {
	l.medium.close(false)
	return nil
}

// Disconnect drops the link as a lost connection, so both ends report
// bluetooth.ErrLinkLost.
func (l *BluetoothLink) Disconnect() {
	l.medium.close(true)
}

// Stats returns a snapshot of the link.
func (l *BluetoothLink) Stats() LinkStats { return l.medium.stats() }

// ensureLink creates the production packet layer of the link.
func (l *BluetoothLink) ensureLink() (*bluetooth.Link, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.link != nil {
		return l.link, nil
	}
	if err := l.medium.err(); err != nil {
		return nil, err
	}
	link, err := bluetooth.NewLink(l.ctx, l.end, bluetooth.LinkConfig{
		Local:          bluetooth.NewAddr(l.owner.id),
		Peer:           bluetooth.NewAddr(l.peer.id),
		QueueDatagrams: l.profile.QueueDatagrams,
		Credits:        l.profile.Credits,
	})
	if err != nil {
		return nil, err
	}
	l.link = link
	return link, nil
}

// LinkStats reports the work of an emulated link.
type LinkStats struct {
	// Sent is the number of fragments the link carried.
	Sent uint64
	// Dropped is the number of fragments the loss control removed.
	Dropped uint64
	// Duplicated is the number of fragments the duplicate control added.
	Duplicated uint64
	// Reordered is the number of fragment pairs the reorder control swapped.
	Reordered uint64
	// PeakQueuedFragments is the largest fragment queue at one end.
	PeakQueuedFragments int
}

// linkMedium is the shared state of the two ends of an emulated link.
type linkMedium struct {
	done    chan struct{}
	profile Profile

	mu     sync.Mutex
	closed bool
	lost   bool
	sides  [2]*BluetoothLink

	sent       atomic.Uint64
	dropped    atomic.Uint64
	duplicated atomic.Uint64
	reordered  atomic.Uint64
	peakQueued atomic.Int64
}

// newLinkPair creates the two ends of a link in one radio.
func newLinkPair(from, to *Bluetooth, profile Profile) (*BluetoothLink, *BluetoothLink) {
	profile = profile.withDefaults()
	medium := &linkMedium{done: make(chan struct{}), profile: profile}

	ends := [2]*linkEnd{
		{medium: medium, direction: 0, profile: profile, in: make(chan []byte, profile.QueueFragments)},
		{medium: medium, direction: 1, profile: profile, in: make(chan []byte, profile.QueueFragments)},
	}
	ends[0].peer = ends[1]
	ends[1].peer = ends[0]
	ends[0].rng = rand.New(rand.NewPCG(profile.Seed, 1)) //nolint:gosec // Reproducible fragment loss for tests.
	ends[1].rng = rand.New(rand.NewPCG(profile.Seed, 2)) //nolint:gosec // Reproducible fragment loss for tests.

	sides := [2]*BluetoothLink{
		{owner: from, peer: to, medium: medium, end: ends[0], profile: profile},
		{owner: to, peer: from, medium: medium, end: ends[1], profile: profile},
	}
	medium.sides = sides
	return sides[0], sides[1]
}

// close stops the medium once. A lost link reports ErrLinkLost instead of
// ErrClosed.
func (m *linkMedium) close(lost bool) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	m.lost = lost
	close(m.done)
	sides := m.sides
	m.mu.Unlock()

	for _, side := range sides {
		side.detach(lost)
	}
}

// detach closes the packet layer after the medium stopped. A lost medium leaves
// the packet layer to its read loop, so the readers report ErrLinkLost.
func (l *BluetoothLink) detach(lost bool) {
	l.mu.Lock()
	link := l.link
	l.mu.Unlock()
	if link != nil && !lost {
		_ = link.Close()
	}
	l.owner.radio.mu.Lock()
	delete(l.owner.links, l)
	l.owner.radio.mu.Unlock()
}

// err reports why the medium stopped.
func (m *linkMedium) err() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.closed {
		return nil
	}
	if m.lost {
		return bluetooth.ErrLinkLost
	}
	return bluetooth.ErrClosed
}

// isClosed reports whether the medium stopped.
func (m *linkMedium) isClosed() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closed
}

// raiseQueued records a larger fragment queue.
func (m *linkMedium) raiseQueued(n int) {
	for {
		peak := m.peakQueued.Load()
		if int64(n) <= peak || m.peakQueued.CompareAndSwap(peak, int64(n)) {
			return
		}
	}
}

// stats returns a snapshot of the medium.
func (m *linkMedium) stats() LinkStats {
	return LinkStats{
		Sent:                m.sent.Load(),
		Dropped:             m.dropped.Load(),
		Duplicated:          m.duplicated.Load(),
		Reordered:           m.reordered.Load(),
		PeakQueuedFragments: int(m.peakQueued.Load()),
	}
}

// linkEnd is one end of an emulated link and implements bluetooth.Bearer.
type linkEnd struct {
	medium    *linkMedium
	peer      *linkEnd
	direction int
	profile   Profile
	in        chan []byte
	rng       *rand.Rand

	mu         sync.Mutex
	pending    []byte
	flushTimer *time.Timer
}

// linkEnd implements bluetooth.Bearer.
var _ bluetooth.Bearer = (*linkEnd)(nil)

// MTU returns the ATT payload size of the link.
func (e *linkEnd) MTU() int { return e.profile.MTU }

// ReadFragment returns the next fragment of the link.
func (e *linkEnd) ReadFragment(ctx context.Context) ([]byte, error) {
	select {
	case fragment := <-e.in:
		return fragment, nil
	default:
	}
	select {
	case fragment := <-e.in:
		return fragment, nil
	case <-e.medium.done:
		return nil, e.medium.err()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// WriteFragment applies the loss, duplicate and reorder controls and queues the
// fragment at the other end. A full queue blocks the write.
func (e *linkEnd) WriteFragment(ctx context.Context, fragment []byte) error {
	if err := e.medium.err(); err != nil {
		return err
	}
	if err := e.wait(ctx, e.profile.Latency); err != nil {
		return err
	}

	drop, duplicate, hold := e.decide()
	// Fragment zero must establish the reassembly before a later fragment can
	// arrive out of order; the receiver intentionally drops orphan fragments.
	if len(fragment) > bluetooth.HeaderSize && fragment[bluetooth.HeaderSize-1]&bluetooth.FlagFirst != 0 {
		hold = false
	}

	e.mu.Lock()
	pending := e.pending
	e.pending = nil
	if hold && pending == nil {
		e.pending = bytes.Clone(fragment)
		e.stopFlushLocked()
		delay := e.profile.Latency
		if delay <= 0 {
			delay = reorderDelay
		}
		e.flushTimer = time.AfterFunc(delay, e.flush)
		e.mu.Unlock()
		return nil
	}
	e.stopFlushLocked()
	e.mu.Unlock()

	if drop {
		e.medium.dropped.Add(1)
		if pending != nil {
			return e.deliver(ctx, pending)
		}
		return nil
	}
	payload := bytes.Clone(fragment)
	if err := e.deliver(ctx, payload); err != nil {
		return err
	}
	if duplicate {
		if err := e.deliver(ctx, bytes.Clone(payload)); err != nil {
			return err
		}
		e.medium.duplicated.Add(1)
	}
	if pending != nil {
		if err := e.deliver(ctx, pending); err != nil {
			return err
		}
		e.medium.reordered.Add(1)
	}
	return nil
}

// Close closes the link.
func (e *linkEnd) Close() error {
	e.medium.close(false)
	return nil
}

// decide applies the loss, duplicate and reorder probabilities.
func (e *linkEnd) decide() (drop, duplicate, hold bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.profile.Loss > 0 && e.rng.Float64() < e.profile.Loss {
		drop = true
	}
	if e.profile.Duplicate > 0 && e.rng.Float64() < e.profile.Duplicate {
		duplicate = true
	}
	if e.profile.Reorder > 0 && e.rng.Float64() < e.profile.Reorder {
		hold = true
	}
	return drop, duplicate, hold
}

// wait delays one fragment.
func (e *linkEnd) wait(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-e.medium.done:
		return e.medium.err()
	}
}

// deliver queues one fragment at the other end.
func (e *linkEnd) deliver(ctx context.Context, fragment []byte) error {
	if err := e.medium.err(); err != nil {
		return err
	}
	peer := e.peer
	select {
	case peer.in <- fragment:
		e.medium.sent.Add(1)
		e.medium.raiseQueued(len(peer.in))
		return nil
	default:
	}
	select {
	case peer.in <- fragment:
		e.medium.sent.Add(1)
		e.medium.raiseQueued(len(peer.in))
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-e.medium.done:
		return e.medium.err()
	}
}

// flush delivers a held fragment after the reorder delay. A full queue drops
// it, like a fragment lost on a busy link.
func (e *linkEnd) flush() {
	e.mu.Lock()
	fragment := e.pending
	e.pending = nil
	e.flushTimer = nil
	e.mu.Unlock()
	if fragment == nil {
		return
	}
	if err := e.medium.err(); err != nil {
		return
	}
	select {
	case e.peer.in <- fragment:
		e.medium.sent.Add(1)
		e.medium.raiseQueued(len(e.peer.in))
	default:
		e.medium.dropped.Add(1)
	}
}

// stopFlushLocked stops a scheduled flush.
func (e *linkEnd) stopFlushLocked() {
	if e.flushTimer != nil {
		e.flushTimer.Stop()
		e.flushTimer = nil
	}
}

// signal wakes one waiter without blocking.
func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}
