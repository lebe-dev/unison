//go:build !btspike

package bluetooth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/internal/platformbluetooth"
)

// Limits of the central role.
const (
	// maxCandidates is the number of peers the cache remembers.
	maxCandidates = 32
	// candidateLifetime is how long a remembered peer stays available.
	candidateLifetime = 10 * time.Minute
	// probeCooldown bounds how often the same peer is probed again.
	probeCooldown = 30 * time.Second
)

// clientPlatform is the narrow platform side of the central. The Windows
// binding owns every WinRT object; a fake implements it with plain values.
type clientPlatform interface {
	// NewWatcher returns one advertisement watcher.
	NewWatcher() (watcher, error)
	// Probe connects to the peer, reads its metadata and closes the device.
	Probe(ctx context.Context, address uint64) ([]byte, error)
	// Connect opens the GATT link of the peer.
	Connect(ctx context.Context, address uint64) (clientLink, error)
	// LocalAddress returns the address of the local adapter, or zero.
	LocalAddress(ctx context.Context) (uint64, error)
	// Close releases the platform resources.
	Close() error
}

// candidateEntry is one remembered candidate. The entry keeps the hardware
// address for the in-process lookup and never exposes it.
type candidateEntry struct {
	address  uint64
	token    string
	metadata []byte
	seen     time.Time
}

// candidate returns the port value of the entry.
func (e *candidateEntry) candidate() ports.BluetoothCandidate {
	return ports.BluetoothCandidate{
		ID:       e.token,
		Addr:     corebt.NewAddr(e.token),
		Metadata: bytes.Clone(e.metadata),
	}
}

// Central discovers Unison peers over Windows BLE and opens a GATT link to a
// candidate.
//
// A scan starts one watcher for the whole session and stops it when the last
// reader leaves. Candidate identities are process-local labels such as peer-1;
// the layer never logs, returns or persists a Bluetooth address, a device name
// or a handle.
type Central struct {
	radio    *Radio
	platform clientPlatform
	log      *slog.Logger
	now      func() time.Time

	ctx    context.Context
	cancel context.CancelFunc

	startMu sync.Mutex
	mu      sync.Mutex
	group   *discoveryGroup
	closed  bool
	local   uint64
	haveLoc bool

	cacheMu  sync.Mutex
	cache    map[uint64]*candidateEntry
	tokens   map[string]*candidateEntry
	probes   map[uint64]time.Time
	nextPeer uint64

	dialMu sync.Mutex
	dialed map[uint64]struct{}
}

// NewCentral returns a central over the radio.
func NewCentral(radio *Radio) *Central {
	return newCentral(radio, nil)
}

// newCentral returns a central over the radio and the given platform. A nil
// platform is created on the first scan.
func newCentral(radio *Radio, p clientPlatform) *Central {
	ctx, cancel := context.WithCancel(context.Background())
	return &Central{
		radio:    radio,
		platform: p,
		log:      slog.New(slog.DiscardHandler),
		now:      time.Now,
		ctx:      ctx,
		cancel:   cancel,
		cache:    make(map[uint64]*candidateEntry),
		tokens:   make(map[string]*candidateEntry),
		probes:   make(map[uint64]time.Time),
		dialed:   make(map[uint64]struct{}),
	}
}

// SetLogger sets the logger of the central. Call it before the first scan.
func (c *Central) SetLogger(log *slog.Logger) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	c.mu.Lock()
	c.log = log
	c.mu.Unlock()
}

// Scan runs one discovery burst and returns the candidates found until ctx is
// done. Concurrent bursts share one watcher: the first caller starts it and the
// last caller stops it. The channel is closed when the burst ends.
func (c *Central) Scan(ctx context.Context) (<-chan ports.BluetoothCandidate, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := c.available(); err != nil {
		return nil, err
	}
	if err := c.ensurePlatform(); err != nil {
		return nil, err
	}

	for range 2 {
		group, err := c.startGroup()
		if err != nil {
			c.log.Debug("bluetooth scan failed", "error", err)
			return nil, err
		}
		if burst := group.attach(ctx); burst != nil {
			c.log.Debug("bluetooth scan started")
			return burst.events, nil
		}
	}
	return nil, ports.ErrBluetoothBusy
}

// Connect opens the GATT link of a remembered candidate. A missing or expired
// token reports a missing candidate.
func (c *Central) Connect(ctx context.Context, token string) (*Peer, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := c.available(); err != nil {
		return nil, err
	}
	if err := c.ensurePlatform(); err != nil {
		return nil, err
	}
	entry := c.candidateByToken(token)
	if entry == nil {
		return nil, platformbluetooth.ErrCandidate
	}
	c.markDialed(entry.address)

	link, err := c.platform.Connect(ctx, entry.address)
	if err != nil {
		mapped := mapClientError(err)
		if errors.Is(mapped, corebt.ErrLinkLost) {
			c.dropCandidate(entry.address)
		}
		c.log.Debug("bluetooth connect failed", "reason", corebt.CloseReasonOf(mapped).String())
		return nil, mapped
	}
	client, err := newGATTClient(ctx, link, entry.token)
	if err != nil {
		mapped := mapClientError(err)
		if errors.Is(mapped, corebt.ErrLinkLost) {
			c.dropCandidate(entry.address)
		}
		c.log.Debug("bluetooth connect failed", "reason", corebt.CloseReasonOf(mapped).String())
		return nil, mapped
	}
	metadata, err := corebt.DecodeMetadata(entry.metadata)
	if err != nil {
		_ = client.Close()
		c.dropCandidate(entry.address)
		return nil, platformbluetooth.ErrCandidate
	}
	c.log.Debug("bluetooth link opened", "mtu", corebt.MTUBucket(client.MTU()))
	return &Peer{token: entry.token, metadata: metadata, client: client}, nil
}

// Close stops the watcher, drops the candidates and releases the platform.
func (c *Central) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	group := c.group
	c.group = nil
	source := c.platform
	c.mu.Unlock()

	c.cancel()
	if group != nil {
		group.stop()
		<-group.done
	}
	c.clearCandidates()
	if source != nil {
		_ = source.Close()
	}
	return nil
}

// available reports why the radio cannot serve the central.
func (c *Central) available() error {
	if c.radio == nil {
		return nil
	}
	return availability(c.radio.State())
}

// ensurePlatform creates the platform on first use.
func (c *Central) ensurePlatform() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errCentralClosed
	}
	if c.platform != nil {
		c.mu.Unlock()
		return nil
	}
	c.mu.Unlock()

	p, err := newClientPlatform(c.radio)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		_ = p.Close()
		return errCentralClosed
	}
	if c.platform == nil {
		c.platform = p
	} else {
		_ = p.Close()
	}
	return nil
}

// startGroup returns the running watcher session, opening it on first use.
func (c *Central) startGroup() (*discoveryGroup, error) {
	c.startMu.Lock()
	defer c.startMu.Unlock()

	for {
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			return nil, errCentralClosed
		}
		if c.group != nil {
			group := c.group
			c.mu.Unlock()
			if group.isStopped() {
				// The cleanup clears c.group before it closes done.
				<-group.done
				continue
			}
			return group, nil
		}
		p := c.platform
		c.mu.Unlock()

		group, err := openGroup(c, p)
		if err != nil {
			return nil, err
		}
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			group.stop()
			<-group.done
			return nil, errCentralClosed
		}
		c.group = group
		c.mu.Unlock()
		return group, nil
	}
}

// forgetGroup clears a watcher session after its cleanup.
func (c *Central) forgetGroup(group *discoveryGroup) {
	c.mu.Lock()
	if c.group == group {
		c.group = nil
	}
	c.mu.Unlock()
}

// logger returns the current logger.
func (c *Central) logger() *slog.Logger {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.log == nil {
		return slog.New(slog.DiscardHandler)
	}
	return c.log
}

// localAddress returns the cached local adapter address, reading it on first
// use. A failed read is not cached, so a later scan can retry it. An
// unavailable address is reported as zero.
func (c *Central) localAddress(ctx context.Context) uint64 {
	c.mu.Lock()
	if c.haveLoc && c.local != 0 {
		value := c.local
		c.mu.Unlock()
		return value
	}
	p := c.platform
	c.mu.Unlock()

	if p == nil {
		return 0
	}
	value, err := p.LocalAddress(ctx)
	if err != nil || value == 0 {
		return 0
	}
	c.mu.Lock()
	c.local = value
	c.haveLoc = true
	c.mu.Unlock()
	return value
}

// candidateByAddress returns the fresh cache entry of an address.
func (c *Central) candidateByAddress(address uint64) *candidateEntry {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	entry, ok := c.cache[address]
	if !ok {
		return nil
	}
	if c.now().Sub(entry.seen) > candidateLifetime {
		c.removeLocked(address)
		return nil
	}
	return entry
}

// candidateByToken returns the fresh cache entry of a token.
func (c *Central) candidateByToken(token string) *candidateEntry {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	entry, ok := c.tokens[token]
	if !ok {
		return nil
	}
	if c.now().Sub(entry.seen) > candidateLifetime {
		c.removeEntryLocked(entry)
		return nil
	}
	return entry
}

// touchCandidate marks a candidate as just seen.
func (c *Central) touchCandidate(entry *candidateEntry) {
	c.cacheMu.Lock()
	entry.seen = c.now()
	c.cacheMu.Unlock()
}

// maxTrackedProbes bounds the probe cooldown map, so rotating peer addresses
// cannot grow it without limit.
const maxTrackedProbes = 1024

// probeAllowed reports whether the peer may be probed now.
func (c *Central) probeAllowed(address uint64) bool {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	now := c.now()
	if len(c.probes) >= maxTrackedProbes {
		for peer, last := range c.probes {
			if now.Sub(last) >= probeCooldown {
				delete(c.probes, peer)
			}
		}
		if len(c.probes) >= maxTrackedProbes {
			for peer := range c.probes {
				delete(c.probes, peer)
				break
			}
		}
	}
	if last, ok := c.probes[address]; ok && now.Sub(last) < probeCooldown {
		return false
	}
	c.probes[address] = now
	return true
}

// storeCandidate remembers a validated peer and returns its entry. A peer keeps
// its token while it stays in the cache.
func (c *Central) storeCandidate(address uint64, metadata []byte) *candidateEntry {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()

	now := c.now()
	token := ""
	if previous, ok := c.cache[address]; ok {
		if now.Sub(previous.seen) <= candidateLifetime {
			token = previous.token
		}
		c.removeEntryLocked(previous)
	}
	if token == "" {
		c.nextPeer++
		token = fmt.Sprintf("peer-%d", c.nextPeer)
	}
	entry := &candidateEntry{
		address:  address,
		token:    token,
		metadata: bytes.Clone(metadata),
		seen:     now,
	}
	c.cache[address] = entry
	c.tokens[token] = entry
	c.evictLocked()
	return entry
}

// dropCandidate forgets one peer and its token.
func (c *Central) dropCandidate(address uint64) {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	c.removeLocked(address)
}

// clearCandidates forgets every peer of the central.
func (c *Central) clearCandidates() {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	c.cache = make(map[uint64]*candidateEntry)
	c.tokens = make(map[string]*candidateEntry)
	c.probes = make(map[uint64]time.Time)
}

// evictLocked keeps the cache inside its limits. The caller holds the lock.
func (c *Central) evictLocked() {
	now := c.now()
	for address, entry := range c.cache {
		if now.Sub(entry.seen) > candidateLifetime {
			c.removeLocked(address)
		}
	}
	for len(c.cache) > maxCandidates {
		var oldest uint64
		var seen time.Time
		first := true
		for address, entry := range c.cache {
			if first || entry.seen.Before(seen) {
				oldest = address
				seen = entry.seen
				first = false
			}
		}
		c.removeLocked(oldest)
	}
}

// removeLocked drops one entry. The caller holds the lock.
func (c *Central) removeLocked(address uint64) {
	if entry, ok := c.cache[address]; ok {
		c.removeEntryLocked(entry)
	}
}

// removeEntryLocked drops one entry and its token. The caller holds the lock.
func (c *Central) removeEntryLocked(entry *candidateEntry) {
	if current, ok := c.cache[entry.address]; ok && current == entry {
		delete(c.cache, entry.address)
	}
	if current, ok := c.tokens[entry.token]; ok && current == entry {
		delete(c.tokens, entry.token)
	}
}

// markDialed records that the peer was dialed in this session.
func (c *Central) markDialed(address uint64) {
	c.dialMu.Lock()
	c.dialed[address] = struct{}{}
	c.dialMu.Unlock()
}

// isDialed reports whether the peer was dialed in this session.
func (c *Central) isDialed(address uint64) bool {
	c.dialMu.Lock()
	defer c.dialMu.Unlock()
	_, ok := c.dialed[address]
	return ok
}

// Peer is one open GATT link with a validated metadata record.
//
// The token is the process-local identity of the peer; the object never exposes
// the hardware address, a device identifier or a handle.
type Peer struct {
	token    string
	metadata corebt.Metadata
	client   *Client
}

// Token returns the opaque identity of the peer.
func (p *Peer) Token() string { return p.token }

// Metadata returns the validated metadata record of the peer.
func (p *Peer) Metadata() corebt.Metadata {
	if p == nil {
		return corebt.Metadata{}
	}
	metadata := p.metadata
	metadata.MainTags = append([]corebt.Tag(nil), p.metadata.MainTags...)
	metadata.FriendTags = append([]corebt.Tag(nil), p.metadata.FriendTags...)
	if p.metadata.PairingLocator != nil {
		locator := *p.metadata.PairingLocator
		metadata.PairingLocator = &locator
	}
	return metadata
}

// ID returns the opaque identity of the peer.
func (p *Peer) ID() string {
	if p == nil {
		return ""
	}
	return p.token
}

// MTU returns the ATT payload size of the link.
func (p *Peer) MTU() int {
	if p == nil || p.client == nil {
		return 0
	}
	return p.client.MTU()
}

// ReadFragment returns the next downlink fragment of the peer.
func (p *Peer) ReadFragment(ctx context.Context) ([]byte, error) {
	if p == nil || p.client == nil {
		return nil, corebt.ErrLinkLost
	}
	return p.client.ReadFragment(ctx)
}

// WriteFragment sends one uplink fragment of the peer.
func (p *Peer) WriteFragment(ctx context.Context, fragment []byte) error {
	if p == nil || p.client == nil {
		return corebt.ErrLinkLost
	}
	return p.client.WriteFragment(ctx, fragment)
}

// WriteControl sends one value to the control characteristic.
func (p *Peer) WriteControl(ctx context.Context, value []byte) error {
	if p == nil || p.client == nil {
		return corebt.ErrLinkLost
	}
	return p.client.WriteControl(ctx, value)
}

// Close closes the GATT link.
func (p *Peer) Close() error {
	if p == nil || p.client == nil {
		return nil
	}
	return p.client.Close()
}

// errCentralClosed reports a central that was closed.
var errCentralClosed = errors.New("bluetooth: the central is closed")
