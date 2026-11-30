//go:build !btspike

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

// Conn is the packet connection of one logical channel of a link. It
// implements net.PacketConn and keeps QUIC unaware of the bearer below it.
type Conn struct {
	link    *Link
	channel Channel
	local   Addr
	peer    Addr

	reassembler *Reassembler
	in          chan []byte

	ctx       context.Context
	cancel    context.CancelFunc
	closed    chan struct{}
	closeOnce sync.Once

	mu            sync.Mutex
	readDeadline  time.Time
	writeDeadline time.Time
	// deadlineCh is closed and replaced whenever the read deadline changes, so
	// a blocked read recomputes its wait.
	deadlineCh chan struct{}

	nextID            atomic.Uint32
	fragmentsSent     atomic.Uint64
	fragmentsReceived atomic.Uint64
	datagramsSent     atomic.Uint64
	datagramsReceived atomic.Uint64
}

// Conn implements net.PacketConn.
var _ net.PacketConn = (*Conn)(nil)

// ConnStats reports the work of one channel.
type ConnStats struct {
	// FragmentsSent is the number of fragments written to the link.
	FragmentsSent uint64
	// FragmentsReceived is the number of fragments of this channel.
	FragmentsReceived uint64
	// DatagramsSent is the number of datagrams written by the transport.
	DatagramsSent uint64
	// DatagramsReceived is the number of reassembled datagrams read by the
	// transport.
	DatagramsReceived uint64
	// Reassembly holds the counters of the reassembler.
	Reassembly ReassemblyStats
}

// ReadFrom returns the next datagram. A datagram larger than p is truncated,
// like a UDP datagram read into a small buffer.
func (c *Conn) ReadFrom(p []byte) (int, net.Addr, error) {
	for {
		c.mu.Lock()
		deadline := c.readDeadline
		changed := c.deadlineCh
		c.mu.Unlock()

		if err := c.stopErr(); err != nil {
			return 0, nil, err
		}
		if !deadline.IsZero() && !time.Now().Before(deadline) {
			return 0, nil, os.ErrDeadlineExceeded
		}

		select {
		case datagram := <-c.in:
			if err := c.stopErr(); err != nil {
				return 0, nil, err
			}
			c.datagramsReceived.Add(1)
			return copy(p, datagram), c.peer, nil
		default:
		}

		var timer *time.Timer
		var expiry <-chan time.Time
		if !deadline.IsZero() {
			timer = time.NewTimer(time.Until(deadline))
			expiry = timer.C
		}

		select {
		case datagram := <-c.in:
			stopTimer(timer)
			if err := c.stopErr(); err != nil {
				return 0, nil, err
			}
			c.datagramsReceived.Add(1)
			return copy(p, datagram), c.peer, nil
		case <-c.ctx.Done():
			stopTimer(timer)
			return 0, nil, c.waitStopErr()
		case <-changed:
			stopTimer(timer)
		case <-expiry:
			return 0, nil, os.ErrDeadlineExceeded
		}
	}
}

// WriteTo fragments a datagram and writes it to the link. The address is
// ignored because a link has exactly one peer.
func (c *Conn) WriteTo(p []byte, _ net.Addr) (int, error) {
	if err := c.stopErr(); err != nil {
		return 0, err
	}
	switch {
	case len(p) == 0:
		return 0, ErrEmptyDatagram
	case len(p) > MaxDatagramSize:
		return 0, fmt.Errorf("%w: %d bytes", ErrDatagramTooLarge, len(p))
	}

	fragments, err := Split(p, c.channel, c.nextID.Add(1), c.link.mtu)
	if err != nil {
		return 0, err
	}
	ctx, cancel := c.writeContext()
	defer cancel()
	for _, fragment := range fragments {
		if err := c.link.acquire(ctx); err != nil {
			return 0, c.writeError(err)
		}
		err := c.link.bearer.WriteFragment(ctx, fragment)
		c.link.release()
		if err != nil {
			return 0, c.writeError(err)
		}
		c.fragmentsSent.Add(1)
		c.link.fragmentsSent.Add(1)
	}
	c.datagramsSent.Add(1)
	c.link.datagramsSent.Add(1)
	return len(p), nil
}

// Close closes the channel. The physical link and its other channel stay open.
func (c *Conn) Close() error {
	c.closeOnce.Do(func() {
		close(c.closed)
		c.cancel()
		c.reassembler.Reset()
	})
	return nil
}

// LocalAddr returns the local address of the link.
func (c *Conn) LocalAddr() net.Addr { return c.local }

// Peer returns the address of the other end of the link.
func (c *Conn) Peer() net.Addr { return c.peer }

// MTU returns the ATT payload size of the link.
func (c *Conn) MTU() int { return c.link.mtu }

// SetDeadline sets the read and the write deadline.
func (c *Conn) SetDeadline(t time.Time) error {
	if err := c.SetReadDeadline(t); err != nil {
		return err
	}
	return c.SetWriteDeadline(t)
}

// SetReadDeadline sets the time after which a blocked read returns
// os.ErrDeadlineExceeded. The zero value removes the deadline.
func (c *Conn) SetReadDeadline(t time.Time) error {
	c.mu.Lock()
	c.readDeadline = t
	close(c.deadlineCh)
	c.deadlineCh = make(chan struct{})
	c.mu.Unlock()
	return nil
}

// SetWriteDeadline sets the time after which a write fails with
// os.ErrDeadlineExceeded. The zero value removes the deadline.
func (c *Conn) SetWriteDeadline(t time.Time) error {
	c.mu.Lock()
	c.writeDeadline = t
	c.mu.Unlock()
	return nil
}

// SetReadBuffer is part of the interface QUIC uses to size the socket buffer.
// A link has no kernel buffer, so the call does nothing.
func (c *Conn) SetReadBuffer(int) error { return nil }

// SetWriteBuffer is part of the interface QUIC uses to size the socket buffer.
// A link has no kernel buffer, so the call does nothing.
func (c *Conn) SetWriteBuffer(int) error { return nil }

// Stats returns a snapshot of the channel.
func (c *Conn) Stats() ConnStats {
	return ConnStats{
		FragmentsSent:     c.fragmentsSent.Load(),
		FragmentsReceived: c.fragmentsReceived.Load(),
		DatagramsSent:     c.datagramsSent.Load(),
		DatagramsReceived: c.datagramsReceived.Load(),
		Reassembly:        c.reassembler.Stats(),
	}
}

// deliver queues one complete datagram for the reader. It returns false when
// the link stopped.
func (c *Conn) deliver(datagram []byte) bool {
	select {
	case c.in <- datagram:
		c.link.raiseQueued(len(c.in))
		return true
	case <-c.closed:
		return true
	case <-c.link.done:
		return false
	}
}

// stopErr returns why the channel stopped, or nil while it runs.
func (c *Conn) stopErr() error {
	select {
	case <-c.closed:
		return ErrClosed
	default:
	}
	return c.link.Err()
}

// waitStopErr returns why the channel stopped after its context ended. The link
// records the error of a cancelled context in its own goroutine, so a reader
// waits for that record instead of reporting a close that did not happen.
func (c *Conn) waitStopErr() error {
	if err := c.stopErr(); err != nil {
		return err
	}
	select {
	case <-c.link.done:
	case <-time.After(time.Second):
		return ErrClosed
	}
	if err := c.stopErr(); err != nil {
		return err
	}
	return ErrClosed
}

// isClosed reports whether the channel was closed.
func (c *Conn) isClosed() bool {
	select {
	case <-c.closed:
		return true
	default:
		return false
	}
}

// writeContext returns the context of one write.
func (c *Conn) writeContext() (context.Context, context.CancelFunc) {
	c.mu.Lock()
	deadline := c.writeDeadline
	c.mu.Unlock()
	if deadline.IsZero() {
		return context.WithCancel(c.ctx)
	}
	return context.WithDeadline(c.ctx, deadline)
}

// writeError maps an error of the write path to the net.PacketConn form.
func (c *Conn) writeError(err error) error {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return os.ErrDeadlineExceeded
	case errors.Is(err, context.Canceled):
		if c.isClosed() {
			return ErrClosed
		}
		select {
		case <-c.link.done:
		case <-time.After(time.Second):
		}
		if linkErr := c.link.Err(); linkErr != nil {
			return linkErr
		}
		return context.Canceled
	default:
		return err
	}
}

// stopTimer stops timer when it is set.
func stopTimer(timer *time.Timer) {
	if timer != nil {
		timer.Stop()
	}
}
