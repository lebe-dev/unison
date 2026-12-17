package node

import (
	"bytes"
	"context"
	"errors"
	"net"
	"time"

	"github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/clip"
	"github.com/lebe-dev/unison/core/discovery"
	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/core/session"
	"github.com/lebe-dev/unison/core/transport"
)

// Bluetooth path parameters.
const (
	// BluetoothScanWindow bounds one discovery burst. A burst starts with a
	// text item that has no local network path and never runs in a loop.
	BluetoothScanWindow = 5 * time.Second
	// bluetoothStatePoll is the initial interval for checking a stopped radio
	// session when the backend does not push state changes.
	bluetoothStatePoll = 2 * time.Second
	// bluetoothStateMaxPoll caps the backoff when the radio stays unavailable.
	bluetoothStateMaxPoll = 30 * time.Second
	// bluetoothMetadataInterval refreshes the advertised discovery tags, so a
	// tag epoch change reaches the peers without a radio restart.
	bluetoothMetadataInterval = 5 * time.Minute
	// maxBluetoothCandidates bounds the in-memory candidates.
	maxBluetoothCandidates = 32
	// bluetoothCandidateTTL is how long a remembered candidate stays usable.
	bluetoothCandidateTTL = 10 * time.Minute
)

// bluetoothCandidate is one discovered Bluetooth device. It lives in memory
// only and never leaves the process.
type bluetoothCandidate struct {
	endpoint Endpoint
	metadata []byte
	seen     time.Time
}

// bluetoothPending is a clipboard item waiting for a Bluetooth session.
type bluetoothPending struct {
	item model.ClipItem
	kind clip.AnnouncementKind
}

// bluetoothBurst is one bounded discovery burst. It serves every peer that
// needs a Bluetooth text path when it started.
type bluetoothBurst struct {
	cancel context.CancelFunc
	// want holds the peers the burst looks for.
	want map[model.DeviceID]struct{}
	// pending holds the text items that had no bearer and are announced again
	// once a session opens.
	pending map[model.DeviceID]bluetoothPending
	// tried holds the peer and candidate pairs already dialed by the burst.
	tried map[string]struct{}
}

// bluetoothLoop keeps the Bluetooth path in step with the setting and the radio
// state until the node stops. A radio that is unsupported, switched off or not
// permitted is retried later and never fails the node.
func (n *Node) bluetoothLoop(ctx context.Context) {
	var stateCh <-chan struct{}
	if notifier, ok := n.bt.(ports.BluetoothStateNotifier); ok {
		stateCh = notifier.StateChanged()
	}
	pollDelay := bluetoothStatePoll
	for {
		if ctx.Err() != nil {
			return
		}
		enabled := n.reportBluetooth(ctx)
		if !enabled {
			pollDelay = bluetoothStatePoll
			n.stopBluetoothSession()
			if !n.waitBluetooth(ctx, stateCh, 0) {
				return
			}
			continue
		}
		if state := n.bt.State(); !bluetoothUsable(state) {
			n.log.Debug("bluetooth path is unavailable",
				"supported", state.Supported,
				"permission", state.Permission.String(),
				"adapter", state.Adapter.String(),
			)
			delay := time.Duration(0)
			if stateCh == nil {
				delay = pollDelay
				pollDelay = min(pollDelay*2, bluetoothStateMaxPoll)
			}
			if !n.waitBluetooth(ctx, stateCh, delay) {
				return
			}
			continue
		}
		pollDelay = bluetoothStatePoll
		if err := n.serveBluetoothSession(ctx); err != nil && ctx.Err() == nil {
			n.log.Debug("bluetooth session ended", "error", err)
		}
		if !n.waitBluetooth(ctx, stateCh, bluetoothStatePoll) {
			return
		}
	}
}

// serveBluetoothSession starts one radio session and serves its incoming links
// until the session or the node ends.
func (n *Node) serveBluetoothSession(ctx context.Context) error {
	metadata, err := n.bluetoothMetadata(ctx)
	if err != nil {
		n.log.Warn("building the Bluetooth metadata failed", "error", err)
		metadata = nil
	}
	if metadata == nil {
		metadata, _ = bluetooth.EncodeMetadata(bluetooth.Metadata{})
	}

	sessionCtx, cancel := context.WithCancel(ctx)
	if err := n.bt.Start(sessionCtx, ports.BluetoothConfig{Metadata: metadata, Advertise: true}); err != nil {
		cancel()
		n.log.Debug("bluetooth session start failed",
			"reason", bluetooth.CloseReasonOf(err).String(), "error", err)
		return err
	}
	n.bluetoothSessionStarted()

	n.btMu.Lock()
	n.btRun = true
	n.btCtx = sessionCtx
	n.btCancel = cancel
	n.btLastMeta = bytes.Clone(metadata)
	n.btMu.Unlock()

	// A pairing window that opened while the session started is not in the
	// metadata that was built before it.
	n.updateBluetoothMetadata(sessionCtx)
	n.spawn(func() { n.bluetoothMetadataLoop(sessionCtx) })
	err = n.bluetoothAcceptLoop(sessionCtx)

	n.btMu.Lock()
	wasRun := n.btRun
	n.btRun = false
	n.btCtx = nil
	n.btCancel = nil
	n.btLastMeta = nil
	n.btMu.Unlock()
	cancel()
	if wasRun {
		_ = n.bt.Stop()
		n.bluetoothSessionStopped(bluetooth.CloseReasonOf(err))
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

// bluetoothAcceptLoop serves the links a peer opens. Each link carries one
// authenticated session and is closed with it.
func (n *Node) bluetoothAcceptLoop(ctx context.Context) error {
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		link, err := n.bt.Accept(ctx)
		if err != nil {
			return err
		}
		if link == nil {
			continue
		}
		n.spawn(func() { n.serveBluetoothLink(ctx, link) })
	}
}

// serveBluetoothLink serves an incoming link. The pairing channel goes to an
// open pairing window and the main channel waits for the trusted peer
// connection; the first owner of the physical link keeps it. The trusted peer
// goes through the same verifier as every other bearer, so an unknown or
// revoked device is closed before the session Hello.
func (n *Node) serveBluetoothLink(ctx context.Context, link ports.BluetoothLink) {
	handoff := n.offerPairingLink(link)

	bearer, err := openBluetoothBearer(link, n.identity, n.bluetoothVerifier(), n.cfg.Transport, true)
	if err != nil {
		if handoff != nil {
			handoff.release()
		}
		n.log.Debug("opening an incoming Bluetooth link failed", "error", err)
		return
	}
	n.bluetoothLinkOpened(link.MTU(), true)

	acceptCtx, cancel := context.WithTimeout(ctx, n.limits.DialTimeout)
	conn, err := bearer.listener.Accept(acceptCtx)
	cancel()
	if err != nil {
		if handoff != nil {
			// The pairing window may hold the link until its exchange ends.
			handoff.wait(ctx)
		} else {
			n.log.Debug("incoming Bluetooth connection was refused", "error", err)
		}
		bearer.close()
		return
	}
	if handoff != nil {
		handoff.cancel()
	}
	if _, err := n.attachRelease(ctx, conn, true, bearer.release()); err != nil && !errors.Is(err, errSuperseded) {
		n.log.Debug("incoming Bluetooth connection dropped", "error", err)
	}
}

// offerPairingLink gives the pairing channel of an incoming link to an open
// pairing window. It returns nil when no window runs.
func (n *Node) offerPairingLink(link ports.BluetoothLink) *pairingLink {
	n.mu.Lock()
	pw := n.pairing
	n.mu.Unlock()
	if pw == nil || pw.bluetooth == nil {
		return nil
	}
	return pw.bluetooth.offer(link)
}

// dialBluetooth opens a link to a candidate and returns an authenticated
// connection with the release of its bearer.
func (n *Node) dialBluetooth(ctx context.Context, candidate ports.BluetoothCandidate) (*transport.Conn, func(), error) {
	if candidate.Addr == nil {
		return nil, nil, errors.New("node: bluetooth candidate has no address")
	}
	ctx, cancel := context.WithTimeout(ctx, n.limits.DialTimeout)
	defer cancel()

	link, err := n.bt.Connect(ctx, candidate)
	if err != nil {
		return nil, nil, err
	}
	bearer, err := openBluetoothBearer(link, n.identity, n.bluetoothVerifier(), n.cfg.Transport, false)
	if err != nil {
		return nil, nil, err
	}
	n.bluetoothLinkOpened(link.MTU(), false)
	conn, err := bearer.dialer.Dial(ctx, candidate.Addr)
	if err != nil {
		bearer.close()
		return nil, nil, err
	}
	return conn, bearer.release(), nil
}

// bluetoothVerifier returns the verifier every Bluetooth connection uses.
func (n *Node) bluetoothVerifier() peerVerifier {
	return peerVerifier{trust: n.trust, friendsOn: n.friendsOn}
}

// bluetoothMetadata builds the metadata record of the radio session: the group
// discovery tags and, while the friends mode is on, the friend tags.
func (n *Node) bluetoothMetadata(ctx context.Context) ([]byte, error) {
	now := n.clock.Now()
	metadata := bluetooth.Metadata{}

	keys, err := n.trust.DiscoveryKeys(ctx)
	if err != nil {
		return nil, err
	}
	for _, key := range keys {
		if len(metadata.MainTags) >= bluetooth.MaxMainTags {
			break
		}
		var tag bluetooth.Tag
		copy(tag[:], discovery.TagBytes(key, now))
		metadata.MainTags = append(metadata.MainTags, tag)
	}
	if len(metadata.MainTags) > 0 {
		metadata.Flags |= bluetooth.MetadataFlagMain
	}

	if n.friendsOn() {
		keys, err := n.trust.FriendsDiscoveryKeys(ctx)
		if err != nil {
			return nil, err
		}
		for _, key := range keys {
			if len(metadata.FriendTags) >= bluetooth.MaxFriendTags {
				break
			}
			var tag bluetooth.Tag
			copy(tag[:], discovery.TagBytes(key, now))
			metadata.FriendTags = append(metadata.FriendTags, tag)
		}
		if len(metadata.FriendTags) > 0 {
			metadata.Flags |= bluetooth.MetadataFlagFriends
		}
	}

	if pw := n.pairingWindow(); pw != nil {
		if locator, ok := pw.window.Locator(); ok {
			tag := bluetooth.Locator(locator)
			metadata.Flags |= bluetooth.MetadataFlagPairing
			metadata.PairingLocator = &tag
		}
	}

	return bluetooth.EncodeMetadata(metadata)
}

// updateBluetoothMetadata replaces the advertised metadata after the discovery
// key, the friends mode or the pairing window changed.
func (n *Node) updateBluetoothMetadata(ctx context.Context) {
	if !n.bluetoothRunning() {
		return
	}
	metadata, err := n.bluetoothMetadata(ctx)
	if err != nil {
		n.log.Debug("building the Bluetooth metadata failed", "error", err)
		return
	}
	n.btMu.Lock()
	unchanged := n.btRun && bytes.Equal(n.btLastMeta, metadata)
	n.btMu.Unlock()
	if unchanged {
		return
	}
	if err := n.bt.UpdateMetadata(metadata); err != nil {
		n.log.Debug("updating the Bluetooth metadata failed", "error", err)
		return
	}
	n.btMu.Lock()
	if n.btRun {
		n.btLastMeta = bytes.Clone(metadata)
	}
	n.btMu.Unlock()
}

// bluetoothMetadataLoop refreshes the advertised tags at the epoch change.
func (n *Node) bluetoothMetadataLoop(ctx context.Context) {
	ticker := time.NewTicker(bluetoothMetadataInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			n.updateBluetoothMetadata(ctx)
		}
	}
}

// noteTraffic records the kind of item the link has to carry and moves the
// session towards the bearer that serves it: a text item without a local
// network starts a bounded discovery burst, and a non-text item on a Bluetooth
// session asks for the relay.
func (n *Node) noteTraffic(ctx context.Context, l *link, item model.ClipItem, kind clip.AnnouncementKind, delivered bool) {
	l.noteTraffic(item.Kind)
	l.noteBluetoothText(textBytes(item))
	if l.pathIs(model.PathLAN) {
		return
	}
	if item.Kind != model.KindText {
		if l.pathIs(model.PathBluetooth) {
			// The link loop sees the new kind and opens the relay path.
			l.wake()
		}
		return
	}
	if l.pathIs(model.PathBluetooth) {
		return
	}
	if n.bt == nil {
		return
	}
	prefer, err := n.BluetoothPreferText(ctx)
	if err != nil {
		n.log.Debug("reading the Bluetooth text preference failed", "error", err)
		return
	}
	if !prefer || !n.bluetoothRunning() {
		return
	}
	n.startBluetoothBurst(l.id, bluetoothPending{item: item, kind: kind}, !delivered)
}

// retryBluetooth starts a bounded discovery burst when the user explicitly
// retries a peer that has no local network or Bluetooth session.
func (n *Node) retryBluetooth(ctx context.Context, l *link) {
	if l == nil || n.bt == nil || l.pathIs(model.PathLAN) || l.pathIs(model.PathBluetooth) {
		return
	}
	prefer, err := n.BluetoothPreferText(ctx)
	if err != nil || !prefer || !n.bluetoothRunning() {
		return
	}
	n.startBluetoothBurst(l.id, bluetoothPending{}, false)
}

// startBluetoothBurst looks for the peer over Bluetooth. One burst serves every
// peer that needs a text path when it starts, so a second item does not start a
// second scan.
func (n *Node) startBluetoothBurst(peer model.DeviceID, pending bluetoothPending, resend bool) {
	runCtx := n.runContext()
	if runCtx == nil {
		return
	}

	n.btMu.Lock()
	if !n.btRun {
		n.btMu.Unlock()
		return
	}
	if burst := n.btBurst; burst != nil {
		burst.want[peer] = struct{}{}
		if resend {
			burst.pending[peer] = pending
		}
		n.btMu.Unlock()
		return
	}

	ctx, cancel := context.WithCancel(runCtx)
	burst := &bluetoothBurst{
		cancel:  cancel,
		want:    map[model.DeviceID]struct{}{peer: {}},
		pending: make(map[model.DeviceID]bluetoothPending),
		tried:   make(map[string]struct{}),
	}
	if resend {
		burst.pending[peer] = pending
	}
	n.btBurst = burst
	n.btMu.Unlock()

	n.btMetrics.ScanBurstStarted()
	n.logBluetoothMetrics("bluetooth discovery burst started", "peers", len(burst.want))
	n.spawn(func() { n.runBluetoothBurst(ctx, burst) })
}

// runBluetoothBurst scans for the peers of the burst until the window ends, the
// node stops, or every peer found a session.
func (n *Node) runBluetoothBurst(ctx context.Context, burst *bluetoothBurst) {
	defer n.finishBluetoothBurst(burst)

	scanCtx, cancel := context.WithTimeout(ctx, BluetoothScanWindow)
	defer cancel()

	candidates, err := n.bt.Scan(scanCtx)
	if err != nil {
		n.btMetrics.ScanBurstFailed()
		n.log.Debug("Bluetooth discovery burst failed", "error", err)
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case candidate, ok := <-candidates:
			if !ok {
				return
			}
			n.handleBluetoothCandidate(scanCtx, burst, candidate)
		}
	}
}

// handleBluetoothCandidate filters one candidate and dials it for every peer of
// the burst that has not tried it yet.
func (n *Node) handleBluetoothCandidate(ctx context.Context, burst *bluetoothBurst, candidate ports.BluetoothCandidate) {
	if candidate.ID == "" || candidate.Addr == nil {
		return
	}
	if !n.bluetoothCandidateTrusted(ctx, candidate) {
		return
	}
	n.btMetrics.ScanCandidate()
	n.rememberBluetoothCandidate(candidate)

	n.btMu.Lock()
	peers := make([]model.DeviceID, 0, len(burst.want))
	items := make(map[model.DeviceID]bluetoothPending, len(burst.want))
	for peer := range burst.want {
		key := peer.String() + "\x00" + candidate.ID
		if _, ok := burst.tried[key]; ok {
			continue
		}
		burst.tried[key] = struct{}{}
		peers = append(peers, peer)
		if pending, ok := burst.pending[peer]; ok {
			items[peer] = pending
		}
	}
	n.btMu.Unlock()

	for _, peer := range peers {
		pending := items[peer]
		dialCtx := n.bluetoothSessionContext()
		if dialCtx == nil {
			continue
		}
		n.spawn(func() { n.tryBluetoothPending(dialCtx, peer, pending, candidate) })
	}
}

// tryBluetoothCandidate dials one candidate for one peer with an explicitly
// supplied item.
func (n *Node) tryBluetoothCandidate(ctx context.Context, peer model.DeviceID, item model.ClipItem, candidate ports.BluetoothCandidate) {
	n.tryBluetoothPending(ctx, peer, bluetoothPending{item: item, kind: clip.AnnouncementSubmit}, candidate)
}

// tryBluetoothPending dials one candidate for one peer. A failed attempt backs
// off the Bluetooth path only and never marks the peer unreachable. The dial
// outlives the discovery burst under the radio session and DialTimeout, so a
// candidate found near the end of the scan still has time to finish the GATT
// setup and QUIC handshake.
func (n *Node) tryBluetoothPending(ctx context.Context, peer model.DeviceID, pending bluetoothPending, candidate ports.BluetoothCandidate) {
	if ctx.Err() != nil || !n.bluetoothRunning() {
		return
	}
	l := n.lookup(peer)
	if l == nil || l.pathIs(model.PathLAN) || l.pathIs(model.PathBluetooth) {
		return
	}
	if !l.beginBluetoothDial(n.clock.Now()) {
		return
	}
	defer l.endBluetoothDial()

	n.btMetrics.DialStarted()
	conn, release, err := n.dialBluetooth(ctx, candidate)
	if err != nil {
		if ctx.Err() == nil {
			n.btMetrics.DialFailed()
			l.bluetoothFailed(n.clock.Now(), n.limits.ReconnectDelay, n.limits.ReconnectMaxDelay)
			n.log.Debug("Bluetooth peer did not answer",
				"endpoint", EndpointFromAddr(candidate.Addr).String(), "error", err)
		}
		return
	}

	runCtx := n.runContext()
	if runCtx == nil {
		_ = conn.Close()
		release()
		return
	}
	sess, err := n.attachRelease(runCtx, conn, false, release)
	if err != nil {
		n.log.Debug("Bluetooth connection refused",
			"endpoint", EndpointFromAddr(candidate.Addr).String(), "superseded", errors.Is(err, errSuperseded), "error", err)
		return
	}
	if sess == nil || sess.DeviceID() != peer {
		return
	}
	l.bluetoothConnected()
	if pending.item.ID.IsZero() {
		return
	}
	if err := n.announceClip(runCtx, sess, pending.item, pending.kind); err != nil {
		n.log.Debug("clipboard announcement over Bluetooth failed", "peer", peer, "error", err)
	}
}

// bluetoothCandidateTrusted reports whether the metadata of a candidate names
// this group. A device without any tag is dialed, like an untagged local network
// announcement: the handshake still decides whether it is a paired peer.
func (n *Node) bluetoothCandidateTrusted(ctx context.Context, candidate ports.BluetoothCandidate) bool {
	metadata, err := bluetooth.DecodeMetadata(candidate.Metadata)
	if err != nil {
		return false
	}
	if len(metadata.MainTags) == 0 && len(metadata.FriendTags) == 0 {
		return true
	}

	now := n.clock.Now()
	if len(metadata.MainTags) > 0 {
		keys, err := n.trust.DiscoveryKeys(ctx)
		if err != nil {
			n.log.Debug("reading the discovery keys failed", "error", err)
		}
		for _, tag := range metadata.MainTags {
			if bluetoothTagMatches(keys, tag[:], now) {
				return true
			}
		}
	}
	if n.friendsOn() && len(metadata.FriendTags) > 0 {
		keys, err := n.trust.FriendsDiscoveryKeys(ctx)
		if err != nil {
			n.log.Debug("reading the friends keys failed", "error", err)
		}
		for _, tag := range metadata.FriendTags {
			if bluetoothTagMatches(keys, tag[:], now) {
				return true
			}
		}
	}
	return false
}

// bluetoothTagMatches reports whether a raw discovery tag matches one of the
// keys in the epoch of now, the epoch before or the epoch after. The window
// covers a metadata record that was built shortly before a tag epoch change,
// like the local network announcement matching.
func bluetoothTagMatches(keys [][]byte, tag []byte, now time.Time) bool {
	epochs := [...]time.Time{now.Add(-discovery.EpochPeriod), now, now.Add(discovery.EpochPeriod)}
	for _, key := range keys {
		for _, at := range epochs {
			if bytes.Equal(tag, discovery.TagBytes(key, at)) {
				return true
			}
		}
	}
	return false
}

// rememberBluetoothCandidate caches a candidate by its ID, so a metadata update
// of the same device does not make a second entry.
func (n *Node) rememberBluetoothCandidate(candidate ports.BluetoothCandidate) {
	if candidate.ID == "" || candidate.Addr == nil {
		return
	}
	endpoint := EndpointFromAddr(candidate.Addr)
	if endpoint.Kind != EndpointBluetooth {
		return
	}

	now := n.clock.Now()
	n.btMu.Lock()
	defer n.btMu.Unlock()
	for id, known := range n.btSeen {
		if now.Sub(known.seen) > bluetoothCandidateTTL {
			delete(n.btSeen, id)
		}
	}
	if _, ok := n.btSeen[candidate.ID]; !ok && len(n.btSeen) >= maxBluetoothCandidates {
		n.evictBluetoothCandidateLocked()
	}
	n.btSeen[candidate.ID] = bluetoothCandidate{
		endpoint: endpoint,
		metadata: bytes.Clone(candidate.Metadata),
		seen:     now,
	}
}

// evictBluetoothCandidateLocked drops the oldest candidate. The caller must
// hold btMu.
func (n *Node) evictBluetoothCandidateLocked() {
	oldest := ""
	var seen time.Time
	for id, known := range n.btSeen {
		if oldest == "" || known.seen.Before(seen) {
			oldest, seen = id, known.seen
		}
	}
	delete(n.btSeen, oldest)
}

// bluetoothCandidates returns a snapshot of the cached candidates.
func (n *Node) bluetoothCandidates() map[string]Endpoint {
	now := n.clock.Now()
	n.btMu.Lock()
	defer n.btMu.Unlock()
	candidates := make(map[string]Endpoint, len(n.btSeen))
	for id, known := range n.btSeen {
		if now.Sub(known.seen) > bluetoothCandidateTTL {
			delete(n.btSeen, id)
			continue
		}
		candidates[id] = known.endpoint
	}
	return candidates
}

// bluetoothAttached settles the text need of a peer that opened a session and
// stops a burst that has nothing left to find.
func (n *Node) bluetoothAttached(id model.DeviceID) {
	n.btMu.Lock()
	burst := n.btBurst
	if burst == nil {
		n.btMu.Unlock()
		return
	}
	delete(burst.want, id)
	delete(burst.pending, id)
	if len(burst.want) == 0 {
		n.btBurst = nil
		burst.cancel()
	}
	n.btMu.Unlock()
}

// finishBluetoothBurst clears the burst after its goroutine ends.
func (n *Node) finishBluetoothBurst(burst *bluetoothBurst) {
	n.btMu.Lock()
	if n.btBurst == burst {
		n.btBurst = nil
	}
	n.btMu.Unlock()
	burst.cancel()
	n.bluetoothBurstEnded(burst)
}

// bluetoothRunning reports whether a radio session runs.
func (n *Node) bluetoothRunning() bool {
	n.btMu.Lock()
	defer n.btMu.Unlock()
	return n.btRun
}

// bluetoothSessionContext returns the context of the running radio session, or
// nil when no session runs.
func (n *Node) bluetoothSessionContext() context.Context {
	n.btMu.Lock()
	defer n.btMu.Unlock()
	if !n.btRun {
		return nil
	}
	return n.btCtx
}

// stopBluetoothSession stops the radio session and everything it carries.
func (n *Node) stopBluetoothSession() {
	n.btMu.Lock()
	running := n.btRun
	cancel := n.btCancel
	n.btRun = false
	n.btCtx = nil
	n.btCancel = nil
	n.btMu.Unlock()

	if cancel != nil {
		cancel()
	}
	if running && n.bt != nil {
		_ = n.bt.Stop()
		n.bluetoothSessionStopped(bluetooth.CloseLocal)
	}
}

// stopBluetooth releases every Bluetooth resource of the node.
func (n *Node) stopBluetooth() {
	n.stopBluetoothSession()

	n.btMu.Lock()
	if burst := n.btBurst; burst != nil {
		n.btBurst = nil
		burst.cancel()
	}
	clear(n.btSeen)
	n.btMu.Unlock()

	if n.bt == nil {
		return
	}
	if err := n.bt.Stop(); err != nil && !errors.Is(err, net.ErrClosed) {
		n.log.Debug("stopping the Bluetooth radio failed", "error", err)
	}
	n.logBluetoothMetrics("bluetooth counters at stop")
}

// BluetoothState returns the state of the radio and whether the path is
// running. A node without a radio reports an empty state.
func (n *Node) BluetoothState() (ports.BluetoothState, bool) {
	if n.bt == nil {
		return ports.BluetoothState{}, false
	}
	return n.bt.State(), n.bluetoothRunning()
}

// bluetoothState returns the state of the radio for the given setting. A
// disabled path reads only the capability of the backend, so a radio that would
// ask for a system permission stays untouched until the user turns it on.
func (n *Node) bluetoothState(enabled bool) (ports.BluetoothState, bool) {
	if n.bt == nil {
		return ports.BluetoothState{}, false
	}
	if !enabled {
		if capability, ok := n.bt.(ports.BluetoothCapability); ok {
			return capability.Capability(), false
		}
	}
	return n.bt.State(), n.bluetoothRunning()
}

// BluetoothStatus is the state of the Bluetooth path reported to the clients.
type BluetoothStatus struct {
	// Supported reports whether the platform provides a Bluetooth backend.
	Supported bool
	// Enabled reports the stored setting.
	Enabled bool
	// PreferText reports whether text uses Bluetooth instead of the relay.
	PreferText bool
	// Permission is the state of the system permission.
	Permission ports.BluetoothPermission
	// Adapter is the state of the local adapter.
	Adapter ports.BluetoothAdapter
	// Detail explains an unavailable state.
	Detail string
}

// BluetoothStatus returns the state of the Bluetooth path: the stored settings
// and the radio state.
func (n *Node) BluetoothStatus(ctx context.Context) (BluetoothStatus, error) {
	enabled, err := n.BluetoothEnabled(ctx)
	if err != nil {
		return BluetoothStatus{}, err
	}
	prefer, err := n.BluetoothPreferText(ctx)
	if err != nil {
		return BluetoothStatus{}, err
	}
	state, _ := n.bluetoothState(enabled)
	return BluetoothStatus{
		Supported:  state.Supported,
		Enabled:    enabled,
		PreferText: prefer,
		Permission: state.Permission,
		Adapter:    state.Adapter,
		Detail:     state.Detail,
	}, nil
}

// reportBluetooth publishes the Bluetooth state when it changed and reports
// whether the stored setting enables the path. A client keeps its switches in
// step with the radio without polling.
func (n *Node) reportBluetooth(ctx context.Context) bool {
	status, err := n.BluetoothStatus(ctx)
	if err != nil {
		n.log.Debug("reading the Bluetooth state failed", "error", err)
		return false
	}

	n.btMu.Lock()
	changed := n.btLast == nil || *n.btLast != status
	if changed {
		n.btLast = &status
	}
	n.btMu.Unlock()
	if changed {
		n.publish(Event{Kind: EventBluetoothState, Bluetooth: &status})
	}
	return status.Enabled
}

// wakeBluetooth tells the Bluetooth loop to look at the setting again.
func (n *Node) wakeBluetooth() {
	select {
	case n.btSig <- struct{}{}:
	default:
	}
}

// waitBluetooth waits for the delay, a setting or radio state change, or the
// end of the node. A zero delay waits for a signal only.
func (n *Node) waitBluetooth(ctx context.Context, stateCh <-chan struct{}, delay time.Duration) bool {
	var timer *time.Timer
	var expiry <-chan time.Time
	if delay > 0 {
		timer = time.NewTimer(delay)
		defer timer.Stop()
		expiry = timer.C
	}
	select {
	case <-ctx.Done():
		return false
	case <-n.btSig:
		return true
	case <-stateCh:
		return true
	case <-expiry:
		return true
	}
}

// runContext returns the lifecycle context of the node, or nil before it runs.
func (n *Node) runContext() context.Context {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.state != stateRunning || n.ctx == nil {
		return nil
	}
	return n.ctx
}

// bluetoothUsable reports whether the radio can run a session.
func bluetoothUsable(state ports.BluetoothState) bool {
	return state.Supported && state.Permission == ports.PermissionGranted && state.Adapter == ports.AdapterOn
}

// announceClip sends one item on one session after applying the same
// delivery rules as the regular clipboard path.
func (n *Node) announceClip(ctx context.Context, sess *session.Session, item model.ClipItem, kind clip.AnnouncementKind) error {
	send, historyOnly := n.clipDelivery(ctx, sess, sess.DeviceID(), kind)
	if !send {
		return nil
	}
	return sess.Send(ctx, clipMessage(item, historyOnly))
}
