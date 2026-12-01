package node

import (
	"context"
	"errors"
	"net"
	"slices"
	"sync"

	"github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/pairing"
	"github.com/lebe-dev/unison/core/ports"
)

// Bluetooth pairing limits.
const (
	// pairingScanBuffer bounds the Bluetooth candidates waiting for the window.
	pairingScanBuffer = 16
	// maxPairingLinks bounds the incoming links that wait for the pairing
	// window, so a scan burst cannot fill the process with idle probes.
	maxPairingLinks = 8
)

// errPairingCandidate reports a Bluetooth candidate that the window no longer
// knows.
var errPairingCandidate = errors.New("node: pairing candidate is gone")

// closeBluetoothPairing releases the Bluetooth bearer of the open pairing
// window. The local network bearer of the window stays.
func (n *Node) closeBluetoothPairing() {
	n.mu.Lock()
	pw := n.pairing
	n.mu.Unlock()
	if pw != nil && pw.bluetooth != nil {
		pw.bluetooth.close()
	}
}

// bluetoothPairing hands the pairing channel of Bluetooth links to one pairing
// window and supplies its Bluetooth candidates. The channels are the pairing
// channels of physical links that the trusted path uses for the main channel,
// so both bearers share one link without sharing a listener or a verifier.
type bluetoothPairing struct {
	n *Node
	// incoming carries the pairing channels of incoming links that wait for the
	// window.
	incoming chan *pairingLink

	mu         sync.Mutex
	closed     bool
	candidates map[string]ports.BluetoothCandidate
}

// bluetoothPairing implements the Bluetooth bearer of a pairing window.
var _ pairing.BluetoothBearer = (*bluetoothPairing)(nil)

// newBluetoothPairing creates the Bluetooth bearer of one pairing window.
func newBluetoothPairing(n *Node) *bluetoothPairing {
	return &bluetoothPairing{
		n:          n,
		incoming:   make(chan *pairingLink, maxPairingLinks),
		candidates: make(map[string]ports.BluetoothCandidate),
	}
}

// offer hands the pairing channel of an incoming link to the window. It returns
// nil when the window cannot take another link, so the trusted path keeps the
// link alone.
func (b *bluetoothPairing) offer(link ports.BluetoothLink) *pairingLink {
	pc, err := link.OpenPairing()
	if err != nil {
		b.n.log.Debug("opening the pairing channel of a Bluetooth link failed", "error", err)
		return nil
	}
	handoff := newPairingLink(pc)

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		_ = pc.Close()
		return nil
	}
	select {
	case b.incoming <- handoff:
		return handoff
	default:
		_ = pc.Close()
		return nil
	}
}

// close stops the bearer and releases the links that nobody took.
func (b *bluetoothPairing) close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	b.mu.Unlock()

	for {
		select {
		case handoff := <-b.incoming:
			handoff.release()
		default:
			return
		}
	}
}

// isClosed reports whether the bearer was released.
func (b *bluetoothPairing) isClosed() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closed
}

// Accept returns the pairing channel of the next incoming link.
func (b *bluetoothPairing) Accept(ctx context.Context) (pairing.BluetoothConn, error) {
	for {
		select {
		case <-ctx.Done():
			return pairing.BluetoothConn{}, ctx.Err()
		case handoff := <-b.incoming:
			if !handoff.claim() {
				continue
			}
			return pairing.BluetoothConn{PacketConn: handoff.conn, Close: handoff.release}, nil
		}
	}
}

// Dial opens a link to a scanned candidate and returns its pairing channel.
func (b *bluetoothPairing) Dial(ctx context.Context, candidate pairing.Candidate) (pairing.BluetoothConn, error) {
	if b.isClosed() {
		return pairing.BluetoothConn{}, errPairingCandidate
	}
	known, ok := b.candidate(candidate.Addr)
	if !ok {
		return pairing.BluetoothConn{}, errPairingCandidate
	}
	link, err := b.n.bt.Connect(ctx, known)
	if err != nil {
		return pairing.BluetoothConn{}, err
	}
	pc, err := link.OpenPairing()
	if err != nil {
		_ = link.Close()
		return pairing.BluetoothConn{}, err
	}
	return pairing.BluetoothConn{PacketConn: pc, Close: func() { _ = link.Close() }}, nil
}

// Scan reports the Bluetooth devices that publish a pairing locator.
func (b *bluetoothPairing) Scan(ctx context.Context) (<-chan pairing.Candidate, error) {
	if b.isClosed() {
		return nil, errPairingCandidate
	}
	if b.n.bt == nil {
		return nil, ports.ErrBluetoothUnsupported
	}
	found, err := b.n.bt.Scan(ctx)
	if err != nil {
		return nil, err
	}
	out := make(chan pairing.Candidate, pairingScanBuffer)
	go func() {
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case candidate, ok := <-found:
				if !ok {
					return
				}
				locator, ok := b.remember(candidate)
				if !ok {
					continue
				}
				select {
				case out <- pairing.Candidate{
					Bearer:  pairing.BearerBluetooth,
					Addr:    candidate.Addr.String(),
					Locator: locator,
					TXT:     map[string]string{"transport": "bluetooth"},
				}:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out, nil
}

// remember caches a candidate that publishes a pairing locator and returns the
// locator the window reports with it.
func (b *bluetoothPairing) remember(candidate ports.BluetoothCandidate) ([]byte, bool) {
	if candidate.Addr == nil {
		return nil, false
	}
	metadata, err := bluetooth.DecodeMetadata(candidate.Metadata)
	if err != nil || metadata.PairingLocator == nil {
		return nil, false
	}
	locator := metadata.PairingLocator[:]
	addr := candidate.Addr.String()

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return nil, false
	}
	if _, ok := b.candidates[addr]; !ok && len(b.candidates) >= maxCandidates {
		return nil, false
	}
	b.candidates[addr] = candidate
	return slices.Clone(locator), true
}

// candidate returns a cached candidate by its link label.
func (b *bluetoothPairing) candidate(addr string) (ports.BluetoothCandidate, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ports.BluetoothCandidate{}, false
	}
	candidate, ok := b.candidates[addr]
	return candidate, ok
}

// pairingLinkState tells who keeps one incoming Bluetooth link.
type pairingLinkState uint8

// Owners of a pairing link.
const (
	// pairingLinkPending is a link that waits for the window or the trusted
	// path.
	pairingLinkPending pairingLinkState = iota
	// pairingLinkWindow is a link that the pairing window serves.
	pairingLinkWindow
	// pairingLinkTrusted is a link that the trusted path serves.
	pairingLinkTrusted
	// pairingLinkDone is a link that nobody serves any more.
	pairingLinkDone
)

// pairingLink is the pairing channel of one incoming Bluetooth link. The
// pairing window and the trusted path race for the physical link, and the first
// decision keeps it.
type pairingLink struct {
	conn net.PacketConn

	mu       sync.Mutex
	state    pairingLinkState
	decided  chan struct{}
	released chan struct{}
}

// newPairingLink creates the handoff of one pairing channel.
func newPairingLink(conn net.PacketConn) *pairingLink {
	return &pairingLink{
		conn:     conn,
		decided:  make(chan struct{}),
		released: make(chan struct{}),
	}
}

// claim gives the link to the pairing window. It reports false when the
// trusted path already took it.
func (l *pairingLink) claim() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.state != pairingLinkPending {
		return false
	}
	l.state = pairingLinkWindow
	close(l.decided)
	return true
}

// cancel gives the link to the trusted path and stops a pairing handshake on
// it. The physical link stays open for the main channel.
func (l *pairingLink) cancel() {
	l.mu.Lock()
	switch l.state {
	case pairingLinkPending:
		l.state = pairingLinkTrusted
		close(l.decided)
	case pairingLinkWindow:
		l.state = pairingLinkTrusted
	}
	l.mu.Unlock()
	_ = l.conn.Close()
}

// release ends the pairing use of the link. The physical link belongs to the
// caller afterwards.
func (l *pairingLink) release() {
	l.mu.Lock()
	previous := l.state
	if previous == pairingLinkDone {
		l.mu.Unlock()
		return
	}
	l.state = pairingLinkDone
	if previous == pairingLinkPending {
		close(l.decided)
	}
	close(l.released)
	l.mu.Unlock()
	_ = l.conn.Close()
}

// wait blocks until the trusted path took the link or, when the window took it,
// until the window released it. It reports false when ctx ended first.
func (l *pairingLink) wait(ctx context.Context) bool {
	select {
	case <-l.decided:
	case <-ctx.Done():
		return false
	}

	l.mu.Lock()
	state := l.state
	l.mu.Unlock()
	if state != pairingLinkWindow {
		return true
	}
	select {
	case <-l.released:
		return true
	case <-ctx.Done():
		return false
	}
}
