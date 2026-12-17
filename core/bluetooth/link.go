//go:build !btspike

package bluetooth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Limits of one link.
const (
	// DefaultQueueDatagrams is the number of complete datagrams one channel may
	// hold for its reader.
	DefaultQueueDatagrams = 64
	// DefaultCredits is the number of fragments a link may hand to its bearer
	// at once. A bearer that confirms notifications releases its own credit
	// when the platform reports the confirmation.
	DefaultCredits = 2
	// maxAddrLength bounds the link ID of an address.
	maxAddrLength = 64
)

// Errors of a link.
var (
	// ErrClosed reports an operation on a closed link or channel. It is
	// net.ErrClosed.
	ErrClosed = net.ErrClosed
	// ErrQueueFull reports a bearer that cannot accept a fragment now.
	ErrQueueFull = errors.New("bluetooth: queue full")
	// ErrLinkLost reports a link the bearer lost.
	ErrLinkLost = errors.New("bluetooth: link lost")
	// ErrChannelOpen reports a logical channel that is already open.
	ErrChannelOpen = errors.New("bluetooth: channel already open")
	// ErrLinkConfig reports a configuration above a frozen limit.
	ErrLinkConfig = errors.New("bluetooth: invalid link config")
)

// Bearer is one physical BLE link that carries fragments in both directions.
//
// A platform backend implements it over a GATT connection. ReadFragment
// returns when the link closes or the context is done. WriteFragment returns
// when the backend accepted the fragment, so a backend with a send credit
// window waits for a credit before it returns and reports ErrQueueFull when it
// cannot accept the fragment at all.
type Bearer interface {
	// MTU returns the ATT payload size of the link.
	MTU() int
	// ReadFragment returns the next fragment of the link.
	ReadFragment(ctx context.Context) ([]byte, error)
	// WriteFragment sends one fragment.
	WriteFragment(ctx context.Context, fragment []byte) error
	// Close closes the link. It is safe to call it more than once.
	Close() error
}

// Addr is the redacted address of a Bluetooth link. It carries a short-lived
// link ID and never a platform handle.
type Addr struct {
	id string
}

// Addr implements net.Addr.
var _ net.Addr = Addr{}

// NewAddr returns the address of the link with the given ID. An ID that looks
// like a hardware address, or one that is too long, is replaced by a stable
// digest, so a backend cannot leak a handle through an address.
func NewAddr(id string) Addr {
	id = strings.TrimSpace(id)
	switch {
	case id == "":
		return Addr{}
	case len(id) > maxAddrLength:
		return Addr{id: digestLabel(id)}
	}
	if _, err := net.ParseMAC(id); err == nil {
		return Addr{id: digestLabel(id)}
	}
	return Addr{id: id}
}

// Network returns the network of the address.
func (a Addr) Network() string { return "bluetooth" }

// String returns the redacted link ID.
func (a Addr) String() string {
	if a.id == "" {
		return "link"
	}
	return a.id
}

// digestLabel returns a short stable label of a value that must not be shown.
func digestLabel(value string) string {
	sum := sha256.Sum256([]byte(value))
	return "link-" + hex.EncodeToString(sum[:4])
}

// LinkConfig configures one physical link.
type LinkConfig struct {
	// Local is the address of this end of the link.
	Local Addr
	// Peer is the address of the other end of the link.
	Peer Addr
	// Now reads the clock of the link. A nil value reads the wall clock.
	Now func() time.Time
	// QueueDatagrams is the number of complete datagrams one channel may hold
	// for its reader. The value can only lower DefaultQueueDatagrams.
	QueueDatagrams int
	// Credits is the number of fragments the link may hand to the bearer at
	// once. The value can only lower DefaultCredits.
	Credits int
}

// Link carries the fragments of one physical link and demultiplexes them into
// its logical channels. It owns the bearer, the read loop and the credits of
// the write path.
//
// A channel that fills its queue stops the read loop, which applies
// backpressure to the peer instead of growing memory. Closing the link releases
// every reader and writer.
type Link struct {
	bearer Bearer
	mtu    int
	cfg    LinkConfig

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	closeOnce sync.Once
	credits   chan struct{}

	channels [3]atomic.Pointer[Conn]

	mu  sync.Mutex
	err error
	// reason is the close reason of the error, CloseNone while the link runs.
	reason CloseReason

	fragmentsSent     atomic.Uint64
	fragmentsReceived atomic.Uint64
	dropped           atomic.Uint64
	datagramsSent     atomic.Uint64
	datagramsReceived atomic.Uint64
	peakQueued        atomic.Int64
}

// LinkStats reports the work and the queue peak of one link.
type LinkStats struct {
	// FragmentsSent is the number of fragments written to the bearer.
	FragmentsSent uint64
	// FragmentsReceived is the number of fragments read from the bearer.
	FragmentsReceived uint64
	// DroppedFragments is the number of fragments of a channel that is not
	// open or already closed.
	DroppedFragments uint64
	// PeakQueuedDatagrams is the largest queue of complete datagrams.
	PeakQueuedDatagrams int
	// DatagramsSent is the number of complete datagrams written by the
	// transport.
	DatagramsSent uint64
	// DatagramsReceived is the number of complete datagrams delivered to the
	// transport.
	DatagramsReceived uint64
	// DroppedDatagrams is the number of incomplete datagrams a reassembly
	// limit evicted.
	DroppedDatagrams uint64
	// TimedOutDatagrams is the number of incomplete datagrams the reassembly
	// timeout dropped.
	TimedOutDatagrams uint64
	// MTUBucket is the bounded name of the negotiated ATT payload.
	MTUBucket string
	// CloseReason is why the link ended, CloseNone while it runs.
	CloseReason CloseReason
}

// NewLink wraps a bearer in a link and starts its read loop. The link closes
// when ctx is done or Close is called.
func NewLink(ctx context.Context, bearer Bearer, cfg LinkConfig) (*Link, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if bearer == nil {
		return nil, fmt.Errorf("%w: nil bearer", ErrLinkConfig)
	}
	mtu := bearer.MTU()
	if err := checkMTU(mtu); err != nil {
		return nil, err
	}
	if cfg.QueueDatagrams <= 0 {
		cfg.QueueDatagrams = DefaultQueueDatagrams
	}
	if cfg.QueueDatagrams > DefaultQueueDatagrams {
		return nil, fmt.Errorf("%w: %d datagrams", ErrLinkConfig, cfg.QueueDatagrams)
	}
	if cfg.Credits <= 0 {
		cfg.Credits = DefaultCredits
	}
	if cfg.Credits > DefaultCredits {
		return nil, fmt.Errorf("%w: %d credits", ErrLinkConfig, cfg.Credits)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	linkCtx, cancel := context.WithCancel(ctx)
	l := &Link{
		bearer:  bearer,
		mtu:     mtu,
		cfg:     cfg,
		ctx:     linkCtx,
		cancel:  cancel,
		done:    make(chan struct{}),
		credits: make(chan struct{}, cfg.Credits),
	}
	go l.readLoop()
	go l.watchContext(ctx)
	return l, nil
}

// Open returns the packet connection of a logical channel. A channel may be
// opened once.
func (l *Link) Open(channel Channel) (*Conn, error) {
	if !channel.valid() {
		return nil, fmt.Errorf("%w: %d", ErrChannel, channel)
	}
	if err := l.Err(); err != nil {
		return nil, err
	}
	reassembler, err := NewReassembler(ReassemblyConfig{MTU: l.mtu, Now: l.cfg.Now})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(l.ctx)
	c := &Conn{
		link:        l,
		channel:     channel,
		local:       l.cfg.Local,
		peer:        l.cfg.Peer,
		reassembler: reassembler,
		in:          make(chan []byte, l.cfg.QueueDatagrams),
		ctx:         ctx,
		cancel:      cancel,
		closed:      make(chan struct{}),
		deadlineCh:  make(chan struct{}),
	}
	if !l.channels[channel].CompareAndSwap(nil, c) {
		cancel()
		return nil, fmt.Errorf("%w: %d", ErrChannelOpen, channel)
	}
	if err := l.Err(); err != nil {
		l.channels[channel].CompareAndSwap(c, nil)
		cancel()
		return nil, err
	}
	return c, nil
}

// Close closes the link, its channels and its bearer.
func (l *Link) Close() error {
	l.fail(ErrClosed)
	return nil
}

// Err returns the error that stopped the link, or nil while it runs.
func (l *Link) Err() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.err
}

// MTU returns the ATT payload size of the link.
func (l *Link) MTU() int { return l.mtu }

// Stats returns a snapshot of the link.
func (l *Link) Stats() LinkStats {
	stats := LinkStats{
		FragmentsSent:       l.fragmentsSent.Load(),
		FragmentsReceived:   l.fragmentsReceived.Load(),
		DroppedFragments:    l.dropped.Load(),
		DatagramsSent:       l.datagramsSent.Load(),
		DatagramsReceived:   l.datagramsReceived.Load(),
		PeakQueuedDatagrams: int(l.peakQueued.Load()),
		MTUBucket:           MTUBucket(l.mtu),
	}
	for index := range l.channels {
		if conn := l.channels[index].Load(); conn != nil {
			reassembly := conn.reassembler.Stats()
			stats.DroppedDatagrams += uint64(reassembly.Evicted)
			stats.TimedOutDatagrams += uint64(reassembly.Expired)
		}
	}
	l.mu.Lock()
	stats.CloseReason = l.reason
	l.mu.Unlock()
	return stats
}

// CloseReason returns why the link ended, CloseNone while it runs.
func (l *Link) CloseReason() CloseReason {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.reason
}

// readLoop reassembles the fragments of the bearer into datagrams.
func (l *Link) readLoop() {
	for {
		raw, err := l.bearer.ReadFragment(l.ctx)
		if err != nil {
			l.fail(err)
			return
		}
		l.fragmentsReceived.Add(1)

		fragment, err := Parse(raw, l.mtu)
		if err != nil {
			l.fail(err)
			return
		}
		slot := int(fragment.Channel)
		if slot >= len(l.channels) {
			l.fail(fmt.Errorf("%w: %d", ErrChannel, fragment.Channel))
			return
		}
		conn := l.channels[slot].Load()
		if conn == nil || conn.isClosed() {
			l.dropped.Add(1)
			continue
		}
		conn.fragmentsReceived.Add(1)
		datagram, complete, err := conn.reassembler.Push(fragment)
		if err != nil {
			l.fail(err)
			return
		}
		if conn.isClosed() {
			conn.reassembler.Reset()
			l.dropped.Add(1)
			continue
		}
		if !complete {
			continue
		}
		if !conn.deliver(datagram) {
			return
		}
		l.datagramsReceived.Add(1)
	}
}

// watchContext closes the link when the caller context ends.
func (l *Link) watchContext(ctx context.Context) {
	select {
	case <-l.done:
	case <-ctx.Done():
		l.fail(ctx.Err())
	}
}

// fail stops the link with the first error and releases every waiter.
func (l *Link) fail(err error) {
	if err == nil {
		err = ErrClosed
	}
	l.mu.Lock()
	if l.err == nil {
		l.err = err
		l.reason = CloseReasonOf(err)
	}
	l.mu.Unlock()

	l.closeOnce.Do(func() {
		l.cancel()
		close(l.done)
		_ = l.bearer.Close()
	})
}

// acquire takes one fragment credit.
func (l *Link) acquire(ctx context.Context) error {
	if err := l.Err(); err != nil {
		return err
	}
	select {
	case l.credits <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-l.done:
		if err := l.Err(); err != nil {
			return err
		}
		return ErrClosed
	}
}

// release returns one fragment credit.
func (l *Link) release() {
	select {
	case <-l.credits:
	default:
	}
}

// raiseQueued records a larger queue of complete datagrams.
func (l *Link) raiseQueued(n int) {
	for {
		peak := l.peakQueued.Load()
		if int64(n) <= peak || l.peakQueued.CompareAndSwap(peak, int64(n)) {
			return
		}
	}
}
