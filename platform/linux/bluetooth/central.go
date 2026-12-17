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
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/internal/platformbluetooth"
)

// Limits of the central role. A burst probes at most maxProbes peers at once
// and the cache remembers at most maxCandidates peers for candidateLifetime.
const (
	maxProbes         = 8
	maxCandidates     = 32
	candidateLifetime = 10 * time.Minute
	scanQueue         = 16
)

// candidateEntry is one remembered candidate. The entry holds the opaque token
// of the peer inside this process and the validated metadata record; it never
// holds an address, an alias or a BlueZ object path beyond the internal lookup.
type candidateEntry struct {
	token    string
	path     dbus.ObjectPath
	metadata []byte
	seen     time.Time
}

// candidate returns the port value of the entry. The identity is the opaque
// token, which also becomes the redacted peer label.
func (e *candidateEntry) candidate() ports.BluetoothCandidate {
	return ports.BluetoothCandidate{
		ID:       e.token,
		Addr:     corebt.NewAddr(e.token),
		Metadata: bytes.Clone(e.metadata),
	}
}

// Central discovers Unison peers over BlueZ and opens a GATT connection to a
// candidate.
//
// The central starts discovery only for the lifetime of a burst and reads the
// metadata of a peer through a short GATT connection. Candidate identities are
// process-local tokens; the layer never logs, returns or persists a Bluetooth
// address, an alias or an object path.
type Central struct {
	radio *Radio
	log   *slog.Logger
	now   func() time.Time

	startMu sync.Mutex
	mu      sync.Mutex
	group   *discoveryGroup
	closed  bool

	cacheMu  sync.Mutex
	cache    map[dbus.ObjectPath]*candidateEntry
	tokens   map[string]*candidateEntry
	nextPeer uint64
}

// NewCentral returns a central over the adapter of the radio.
func NewCentral(radio *Radio) *Central {
	return &Central{
		radio:  radio,
		log:    slog.New(slog.DiscardHandler),
		now:    time.Now,
		cache:  make(map[dbus.ObjectPath]*candidateEntry),
		tokens: make(map[string]*candidateEntry),
	}
}

// SetLogger sets the logger of the central. Call it before the first scan.
func (c *Central) SetLogger(log *slog.Logger) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	c.log = log
}

// Scan starts one discovery burst and returns the candidates found until ctx is
// done. Concurrent bursts share one discovery session: the first caller starts
// it and the last caller stops it. The channel is closed when the burst ends.
//
// Every candidate of a session is dropped when its last burst ends, when the
// adapter goes away or when the central closes.
func (c *Central) Scan(ctx context.Context) (<-chan ports.BluetoothCandidate, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	for attempt := 0; attempt < 2; attempt++ {
		bus, adapter, err := c.link()
		if err != nil {
			c.log.Debug("bluetooth scan failed", "error", err)
			return nil, err
		}
		group, err := c.startGroup(bus, adapter)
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

// Connect resolves the token of a candidate and opens its GATT service.
//
// The call revalidates the token, connects only when the device is not already
// connected, waits for the services of the peer and returns the validated
// metadata with the resolved characteristics. A token of a dropped candidate
// reports a missing candidate.
func (c *Central) Connect(ctx context.Context, token string) (*Peer, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return nil, errClosed
	}
	entry := c.candidateByToken(token)
	if entry == nil {
		return nil, platformbluetooth.ErrCandidate
	}
	bus, _, err := c.link()
	if err != nil {
		c.log.Debug("bluetooth connect failed", "error", err)
		return nil, err
	}

	wasConnected, err := connectDevice(ctx, bus, entry.path)
	if err != nil {
		if !isTransient(err) {
			c.dropCandidate(entry.path)
		}
		c.log.Debug("bluetooth connect failed", "error", err)
		return nil, err
	}
	connected := false
	if !wasConnected {
		// The device was idle before the call, so every failure path releases
		// the connection this call opened.
		defer func() {
			if !connected {
				disconnectDevice(bus, entry.path)
			}
		}()
	}
	if err := waitReady(ctx, bus, entry.path, wasConnected); err != nil {
		if errors.Is(err, corebt.ErrLinkLost) {
			c.dropCandidate(entry.path)
		}
		c.log.Debug("bluetooth connect failed", "error", err)
		return nil, err
	}
	chars, err := resolveCharacteristics(ctx, bus, entry.path)
	if err != nil {
		if errors.Is(err, platformbluetooth.ErrCandidate) {
			c.dropCandidate(entry.path)
		}
		c.log.Debug("bluetooth connect failed", "error", err)
		return nil, err
	}
	raw, err := readCharacteristic(ctx, bus, chars.metadata)
	if err != nil {
		c.log.Debug("bluetooth connect failed", "error", err)
		return nil, err
	}
	metadata, err := corebt.DecodeMetadata(raw)
	if err != nil {
		c.dropCandidate(entry.path)
		c.log.Debug("bluetooth connect failed", "error", platformbluetooth.ErrCandidate)
		return nil, platformbluetooth.ErrCandidate
	}
	connected = true

	return &Peer{
		central:  c,
		bus:      bus,
		token:    entry.token,
		path:     entry.path,
		chars:    chars,
		metadata: metadata,
	}, nil
}

// Close stops every burst, drops the candidates and releases the discovery
// session. The radio and its bus stay open.
func (c *Central) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil
	}
	c.closed = true
	group := c.group
	c.group = nil
	c.mu.Unlock()

	if group != nil {
		group.stop()
		<-group.done
	}
	c.clearCandidates()
	return nil
}

// link returns the bus, the selected adapter and the state failure of the
// radio.
func (c *Central) link() (Bus, Adapter, error) {
	if c.radio == nil {
		return nil, Adapter{}, ports.ErrBluetoothUnsupported
	}
	adapter, ok := c.radio.Adapter()
	bus := c.radio.Bus()
	if bus == nil || !ok {
		return nil, Adapter{}, radioFailure(c.radio.State())
	}
	if !adapter.Powered() {
		return nil, Adapter{}, ports.ErrBluetoothOff
	}
	return bus, adapter, nil
}

// radioFailure maps an unusable radio state to the port error.
func radioFailure(state ports.BluetoothState) error {
	switch {
	case state.Permission == ports.PermissionDenied:
		return ports.ErrBluetoothPermission
	case state.Adapter == ports.AdapterOff:
		return ports.ErrBluetoothOff
	default:
		return ports.ErrBluetoothUnsupported
	}
}

// startGroup returns the running discovery session, opening it on first use.
func (c *Central) startGroup(bus Bus, adapter Adapter) (*discoveryGroup, error) {
	c.startMu.Lock()
	defer c.startMu.Unlock()

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, errClosed
	}
	if c.group != nil {
		group := c.group
		c.mu.Unlock()
		return group, nil
	}
	c.mu.Unlock()

	group, err := c.openGroup(bus, adapter)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		group.stop()
		<-group.done
		return nil, errClosed
	}
	c.group = group
	c.mu.Unlock()
	return group, nil
}

// forgetGroup clears the running session after its cleanup.
func (c *Central) forgetGroup(group *discoveryGroup) {
	c.mu.Lock()
	if c.group == group {
		c.group = nil
	}
	c.mu.Unlock()
}

// candidateByPath returns the fresh cache entry of a device.
func (c *Central) candidateByPath(path dbus.ObjectPath) *candidateEntry {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	entry, ok := c.cache[path]
	if !ok {
		return nil
	}
	if c.now().Sub(entry.seen) > candidateLifetime {
		c.removeLocked(path)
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

// storeCandidate remembers a validated peer and returns its entry. A device
// keeps its token while it stays in the cache.
func (c *Central) storeCandidate(path dbus.ObjectPath, metadata []byte) *candidateEntry {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()

	now := c.now()
	token := ""
	if previous, ok := c.cache[path]; ok {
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
		token:    token,
		path:     path,
		metadata: bytes.Clone(metadata),
		seen:     now,
	}
	c.cache[path] = entry
	c.tokens[token] = entry
	c.evictLocked()
	return entry
}

// dropCandidate forgets one device and its token.
func (c *Central) dropCandidate(path dbus.ObjectPath) {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	c.removeLocked(path)
}

// clearCandidates forgets every device of the session.
func (c *Central) clearCandidates() {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	c.cache = make(map[dbus.ObjectPath]*candidateEntry)
	c.tokens = make(map[string]*candidateEntry)
}

// evictLocked keeps the cache inside its limits. The caller holds the lock.
func (c *Central) evictLocked() {
	now := c.now()
	for path, entry := range c.cache {
		if now.Sub(entry.seen) > candidateLifetime {
			c.removeLocked(path)
		}
	}
	for len(c.cache) > maxCandidates {
		var oldest dbus.ObjectPath
		var seen time.Time
		for path, entry := range c.cache {
			if oldest == "" || entry.seen.Before(seen) {
				oldest = path
				seen = entry.seen
			}
		}
		c.removeLocked(oldest)
	}
}

// removeLocked drops one entry. The caller holds the lock.
func (c *Central) removeLocked(path dbus.ObjectPath) {
	if entry, ok := c.cache[path]; ok {
		c.removeEntryLocked(entry)
	}
}

// removeEntryLocked drops one entry and its token. The caller holds the lock.
func (c *Central) removeEntryLocked(entry *candidateEntry) {
	if current, ok := c.cache[entry.path]; ok && current == entry {
		delete(c.cache, entry.path)
	}
	if current, ok := c.tokens[entry.token]; ok && current == entry {
		delete(c.tokens, entry.token)
	}
}
