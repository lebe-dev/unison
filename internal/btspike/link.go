//go:build btspike

// Package btspike measures a BLE packet bearer: a real QUIC handshake and a
// 1 MiB transfer over simulated links of the fragment matrix. The links advance
// a simulated clock, so the measurements do not depend on the wall clock of the
// host.
package btspike

import (
	"bytes"
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lebe-dev/unison/core/bluetooth"
)

// Side selects one end of a link.
type Side int

// The ends of a link.
const (
	// ClientSide is the end that dials.
	ClientSide Side = iota
	// ServerSide is the end that accepts.
	ServerSide
)

// Clock is the simulated time of one link.
type Clock struct {
	mu  sync.Mutex
	now time.Duration
}

// NewClock returns a clock at zero.
func NewClock() *Clock { return &Clock{} }

// Advance moves the clock forward by d.
func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now += d
	c.mu.Unlock()
}

// Now returns the elapsed simulated time.
func (c *Clock) Now() time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Since returns the simulated time since start.
func (c *Clock) Since(start time.Duration) time.Duration {
	return c.Now() - start
}

// Time returns the simulated time as a time value, for code that expects one.
func (c *Clock) Time() time.Time {
	return time.Unix(0, 0).Add(c.Now())
}

// Model holds the timing parameters of the simulated links.
type Model struct {
	// ConnectSetup is the time before the first fragment: scan, connect and
	// service discovery.
	ConnectSetup time.Duration
	// ConnInterval is the connection interval of a link.
	ConnInterval time.Duration
	// FragmentsPerEvent is the number of fragments one connection event carries
	// in both directions.
	FragmentsPerEvent int
	// QueueBytes bounds the fragments waiting at one end of a link.
	QueueBytes int
	// QueueWait bounds how long a write waits for room before it returns
	// ErrQueueFull.
	QueueWait time.Duration
}

// DefaultModel returns the frozen timing parameters of the spike.
func DefaultModel() Model {
	return Model{
		ConnectSetup:      1500 * time.Millisecond,
		ConnInterval:      15 * time.Millisecond,
		FragmentsPerEvent: 4,
		QueueBytes:        64 * 1024,
		QueueWait:         30 * time.Second,
	}
}

// WithDefaults fills the zero fields with the package defaults.
func (m Model) WithDefaults() Model {
	defaults := DefaultModel()
	if m.ConnectSetup <= 0 {
		m.ConnectSetup = defaults.ConnectSetup
	}
	if m.ConnInterval <= 0 {
		m.ConnInterval = defaults.ConnInterval
	}
	if m.FragmentsPerEvent <= 0 {
		m.FragmentsPerEvent = defaults.FragmentsPerEvent
	}
	if m.QueueBytes <= 0 {
		m.QueueBytes = defaults.QueueBytes
	}
	if m.QueueWait <= 0 {
		m.QueueWait = defaults.QueueWait
	}
	return m
}

// Slot returns the simulated time one fragment occupies on the link.
func (m Model) Slot() time.Duration {
	m = m.WithDefaults()
	return m.ConnInterval / time.Duration(m.FragmentsPerEvent)
}

// Link is one simulated BLE link. Its ends exchange fragments through bounded
// queues and share one clock that advances by one slot per fragment.
type Link struct {
	clock *Clock
	model Model
	mtu   int
	ends  [2]*endpoint

	closed    chan struct{}
	closeOnce sync.Once
	peakQueue atomic.Int64
	fragments atomic.Uint64
}

// LinkStats reports the work and the queue peak of one link.
type LinkStats struct {
	// PeakQueueBytes is the largest number of bytes that waited at one end.
	PeakQueueBytes int
	// Fragments is the number of fragments the link carried.
	Fragments uint64
}

// endpoint is one end of a link.
type endpoint struct {
	link   *Link
	peer   *endpoint
	side   Side
	signal chan struct{}
	space  chan struct{}

	mu          sync.Mutex
	queue       [][]byte
	queuedBytes int
}

// NewLink returns a simulated link for the given ATT payload size.
func NewLink(mtu int, model Model) (*Link, error) {
	if mtu < bluetooth.MinMTU || mtu > bluetooth.MaxMTU {
		return nil, fmt.Errorf("btspike: mtu %d outside [%d, %d]", mtu, bluetooth.MinMTU, bluetooth.MaxMTU)
	}
	l := &Link{
		clock:  NewClock(),
		model:  model.WithDefaults(),
		mtu:    mtu,
		closed: make(chan struct{}),
	}
	l.ends[ClientSide] = &endpoint{link: l, side: ClientSide, signal: make(chan struct{}, 1), space: make(chan struct{}, 1)}
	l.ends[ServerSide] = &endpoint{link: l, side: ServerSide, signal: make(chan struct{}, 1), space: make(chan struct{}, 1)}
	l.ends[ClientSide].peer = l.ends[ServerSide]
	l.ends[ServerSide].peer = l.ends[ClientSide]
	return l, nil
}

// Bearer returns the bearer of one end.
func (l *Link) Bearer(side Side) bluetooth.Bearer { return l.ends[side] }

// Clock returns the shared clock of the link.
func (l *Link) Clock() *Clock { return l.clock }

// Stats returns a snapshot of the link.
func (l *Link) Stats() LinkStats {
	return LinkStats{PeakQueueBytes: int(l.peakQueue.Load()), Fragments: l.fragments.Load()}
}

// Close closes both ends. It is safe to call it more than once.
func (l *Link) Close() error {
	l.closeOnce.Do(func() { close(l.closed) })
	return nil
}

// MTU returns the ATT payload size of the link.
func (e *endpoint) MTU() int { return e.link.mtu }

// WriteFragment queues one fragment at the other end and moves the clock. A
// full queue applies backpressure: the write waits for room and returns
// ErrQueueFull only after the queue wait of the model.
func (e *endpoint) WriteFragment(ctx context.Context, fragment []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case <-e.link.closed:
		return bluetooth.ErrClosed
	default:
	}

	peer := e.peer
	var expiry <-chan time.Time
	var timer *time.Timer
	defer func() { stopTimer(timer) }()
	for {
		peer.mu.Lock()
		if peer.queuedBytes+len(fragment) <= e.link.model.QueueBytes {
			peer.queue = append(peer.queue, bytes.Clone(fragment))
			peer.queuedBytes += len(fragment)
			queued := peer.queuedBytes
			peer.mu.Unlock()

			e.link.raisePeakQueue(queued)
			e.link.fragments.Add(1)
			select {
			case peer.signal <- struct{}{}:
			default:
			}
			e.link.clock.Advance(e.link.model.Slot())
			return nil
		}
		peer.mu.Unlock()

		if timer == nil {
			timer = time.NewTimer(e.link.model.QueueWait)
			expiry = timer.C
		}
		select {
		case <-peer.space:
		case <-e.link.closed:
			return bluetooth.ErrClosed
		case <-ctx.Done():
			return ctx.Err()
		case <-expiry:
			return bluetooth.ErrQueueFull
		}
	}
}

// ReadFragment returns the next fragment of the link.
func (e *endpoint) ReadFragment(ctx context.Context) ([]byte, error) {
	for {
		e.mu.Lock()
		if len(e.queue) > 0 {
			fragment := e.queue[0]
			e.queue[0] = nil
			e.queue = e.queue[1:]
			e.queuedBytes -= len(fragment)
			e.mu.Unlock()
			select {
			case e.space <- struct{}{}:
			default:
			}
			return fragment, nil
		}
		e.mu.Unlock()

		select {
		case <-e.signal:
		case <-e.link.closed:
			return nil, bluetooth.ErrClosed
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// Close closes both ends of the link.
func (e *endpoint) Close() error { return e.link.Close() }

// raisePeakQueue records a larger queue.
func (l *Link) raisePeakQueue(n int) {
	for {
		peak := l.peakQueue.Load()
		if int64(n) <= peak || l.peakQueue.CompareAndSwap(peak, int64(n)) {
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
