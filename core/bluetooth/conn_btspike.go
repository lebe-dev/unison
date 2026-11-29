//go:build btspike

package bluetooth

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

// Bearer is a BLE link that carries fragments in both directions.
//
// A platform spike implements it over a GATT connection. ReadFragment returns
// when the link closes, so closing the link stops it.
type Bearer interface {
	// MTU returns the ATT payload size of the link.
	MTU() int
	// WriteFragment sends one fragment and returns when the link accepted it.
	// It returns ErrQueueFull when the link cannot take the fragment now.
	WriteFragment(ctx context.Context, fragment []byte) error
	// ReadFragment returns the next fragment of the link.
	ReadFragment(ctx context.Context) ([]byte, error)
	// Close closes the link. It is safe to call it more than once.
	Close() error
}

// Addr is the redacted address of a spike link. It carries no platform handle.
type Addr struct {
	// ID identifies the link in logs and reports.
	ID string
}

// Network returns the network of the address.
func (a Addr) Network() string { return "bluetooth" }

// String returns the redacted link ID.
func (a Addr) String() string { return a.ID }

// DefaultQueueDatagrams is the number of complete datagrams waiting to be read
// by one connection.
const DefaultQueueDatagrams = 64

// ConnConfig configures a connection.
type ConnConfig struct {
	// Channel is the logical channel of the connection. A zero value keeps
	// ChannelMain.
	Channel Channel
	// Peer is the address of the other end of the link.
	Peer Addr
	// QueueDatagrams is the number of complete datagrams waiting to be read. A
	// zero value keeps DefaultQueueDatagrams.
	QueueDatagrams int
	// Now reads the clock of the link. A nil value reads the wall clock.
	Now func() time.Time
}

// ConnStats reports the work and the memory peaks of one connection.
type ConnStats struct {
	// FragmentsSent is the number of fragments written to the link.
	FragmentsSent uint64
	// FragmentsReceived is the number of fragments read from the link.
	FragmentsReceived uint64
	// DatagramsSent is the number of datagrams written to the link.
	DatagramsSent uint64
	// DatagramsReceived is the number of reassembled datagrams read by the
	// transport.
	DatagramsReceived uint64
	// PeakQueuedBytes is the largest fragment batch the connection held for one
	// datagram before the link accepted it.
	PeakQueuedBytes int
	// Reassembly holds the counters of the reassembler.
	Reassembly ReassemblyStats
	// SkippedFragments is the number of fragments of another channel.
	SkippedFragments uint64
}

// Conn presents a Bearer as a net.PacketConn of datagrams.
type Conn struct {
	bearer      Bearer
	mtu         int
	channel     Channel
	local       Addr
	peer        Addr
	reassembler *Reassembler

	in       chan []byte
	done     chan struct{}
	stopOnce sync.Once

	mu            sync.Mutex
	err           error
	readDeadline  time.Time
	writeDeadline time.Time
	deadlinePoke  chan struct{}

	nextID            atomic.Uint32
	fragmentsSent     atomic.Uint64
	fragmentsReceived atomic.Uint64
	datagramsSent     atomic.Uint64
	datagramsReceived atomic.Uint64
	skipped           atomic.Uint64
	peakQueued        atomic.Int64
}

// Conn implements net.PacketConn.
var _ net.PacketConn = (*Conn)(nil)

// NewConn wraps a bearer in a packet connection of the given logical channel.
func NewConn(bearer Bearer, local Addr, cfg ConnConfig) (*Conn, error) {
	if cfg.Channel == 0 {
		cfg.Channel = ChannelMain
	}
	if !cfg.Channel.valid() {
		return nil, fmt.Errorf("%w: %d", ErrChannel, cfg.Channel)
	}
	if cfg.QueueDatagrams <= 0 {
		cfg.QueueDatagrams = DefaultQueueDatagrams
	}
	reassembler, err := NewReassembler(ReassemblyConfig{MTU: bearer.MTU(), Now: cfg.Now})
	if err != nil {
		return nil, err
	}
	c := &Conn{
		bearer:       bearer,
		mtu:          bearer.MTU(),
		channel:      cfg.Channel,
		local:        local,
		peer:         cfg.Peer,
		reassembler:  reassembler,
		in:           make(chan []byte, cfg.QueueDatagrams),
		done:         make(chan struct{}),
		deadlinePoke: make(chan struct{}, 1),
	}
	go c.readLoop()
	return c, nil
}

// readLoop reassembles the fragments of the link into datagrams.
func (c *Conn) readLoop() {
	for {
		raw, err := c.bearer.ReadFragment(context.Background())
		if err != nil {
			c.fail(err)
			return
		}
		c.fragmentsReceived.Add(1)
		fragment, err := Parse(raw, c.mtu)
		if err != nil {
			c.fail(err)
			return
		}
		if fragment.Channel != c.channel {
			c.skipped.Add(1)
			continue
		}
		datagram, complete, err := c.reassembler.Push(fragment)
		if err != nil {
			c.fail(err)
			return
		}
		if !complete {
			continue
		}
		select {
		case c.in <- datagram:
		case <-c.done:
			return
		}
	}
}

// fail stops the connection with err.
func (c *Conn) fail(err error) {
	c.mu.Lock()
	if c.err == nil {
		c.err = err
	}
	c.mu.Unlock()
	c.stopOnce.Do(func() { close(c.done) })
	_ = c.bearer.Close()
}

// errValue returns the error that stopped the connection.
func (c *Conn) errValue() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// ReadFrom returns the next datagram. A datagram larger than p is truncated,
// like a UDP datagram read into a small buffer.
func (c *Conn) ReadFrom(p []byte) (int, net.Addr, error) {
	for {
		c.mu.Lock()
		deadline := c.readDeadline
		c.mu.Unlock()
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			return 0, nil, os.ErrDeadlineExceeded
		}

		var expiry <-chan time.Time
		var timer *time.Timer
		if !deadline.IsZero() {
			timer = time.NewTimer(time.Until(deadline))
			expiry = timer.C
		}

		select {
		case datagram := <-c.in:
			stopTimer(timer)
			c.datagramsReceived.Add(1)
			return copy(p, datagram), c.peer, nil
		case <-c.done:
			stopTimer(timer)
			if err := c.errValue(); err != nil {
				return 0, nil, err
			}
			return 0, nil, net.ErrClosed
		case <-expiry:
			return 0, nil, os.ErrDeadlineExceeded
		case <-c.deadlinePoke:
			stopTimer(timer)
		}
	}
}

// WriteTo fragments a datagram and writes it to the link.
func (c *Conn) WriteTo(p []byte, _ net.Addr) (int, error) {
	select {
	case <-c.done:
		return 0, net.ErrClosed
	default:
	}
	if len(p) > MaxDatagramSize {
		return 0, fmt.Errorf("%w: %d bytes", ErrDatagramTooLarge, len(p))
	}
	if len(p) == 0 {
		return 0, nil
	}
	fragments, err := Split(p, c.channel, c.nextID.Add(1), c.mtu)
	if err != nil {
		return 0, err
	}
	batch := 0
	for _, fragment := range fragments {
		batch += len(fragment)
	}
	c.raisePeakQueued(batch)

	ctx, cancel := c.writeContext()
	defer cancel()
	for _, fragment := range fragments {
		if err := c.bearer.WriteFragment(ctx, fragment); err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return 0, os.ErrDeadlineExceeded
			}
			return 0, err
		}
	}
	c.fragmentsSent.Add(uint64(len(fragments)))
	c.datagramsSent.Add(1)
	return len(p), nil
}

// Close closes the link.
func (c *Conn) Close() error {
	c.stopOnce.Do(func() { close(c.done) })
	return c.bearer.Close()
}

// LocalAddr returns the local address of the link.
func (c *Conn) LocalAddr() net.Addr { return c.local }

// SetDeadline sets the read and the write deadline.
func (c *Conn) SetDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadline = t
	c.writeDeadline = t
	c.mu.Unlock()
	c.pokeDeadline()
	return nil
}

// SetReadDeadline sets the deadline of ReadFrom.
func (c *Conn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadline = t
	c.mu.Unlock()
	c.pokeDeadline()
	return nil
}

// SetWriteDeadline sets the deadline of WriteTo.
func (c *Conn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.writeDeadline = t
	c.mu.Unlock()
	return nil
}

// Stats returns a snapshot of the connection.
func (c *Conn) Stats() ConnStats {
	return ConnStats{
		FragmentsSent:     c.fragmentsSent.Load(),
		FragmentsReceived: c.fragmentsReceived.Load(),
		DatagramsSent:     c.datagramsSent.Load(),
		DatagramsReceived: c.datagramsReceived.Load(),
		PeakQueuedBytes:   int(c.peakQueued.Load()),
		Reassembly:        c.reassembler.Stats(),
		SkippedFragments:  c.skipped.Load(),
	}
}

// MTU returns the ATT payload size of the link.
func (c *Conn) MTU() int { return c.mtu }

// writeContext returns the context of one write.
func (c *Conn) writeContext() (context.Context, context.CancelFunc) {
	c.mu.Lock()
	deadline := c.writeDeadline
	c.mu.Unlock()
	if deadline.IsZero() {
		return context.Background(), func() {}
	}
	return context.WithDeadline(context.Background(), deadline)
}

// pokeDeadline wakes a blocked ReadFrom after a deadline change.
func (c *Conn) pokeDeadline() {
	select {
	case c.deadlinePoke <- struct{}{}:
	default:
	}
}

// raisePeakQueued records a larger fragment batch.
func (c *Conn) raisePeakQueued(n int) {
	for {
		peak := c.peakQueued.Load()
		if int64(n) <= peak || c.peakQueued.CompareAndSwap(peak, int64(n)) {
			return
		}
	}
}

// stopTimer stops timer when it is set.
func stopTimer(timer *time.Timer) {
	if timer != nil {
		timer.Stop()
	}
}
