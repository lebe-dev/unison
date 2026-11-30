//go:build darwin && cgo && btspike

// Package bluetooth provides the CoreBluetooth link of the Bluetooth spike. One
// process advertises a GATT service and scans for it, so the peripheral and the
// central of a link run on the same controller.
package bluetooth

/*
#cgo CFLAGS: -fobjc-arc
#cgo LDFLAGS: -framework CoreBluetooth -framework Foundation
#include <stdlib.h>
#include "bridge_btspike.h"
*/
import "C"

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
)

// Timeouts of the bridge.
const (
	// openTimeout bounds the scan, the connection, the service discovery and
	// the subscription of one link.
	openTimeout = 20 * time.Second
	// writeTimeout bounds one write that waits for room at the controller.
	writeTimeout = 30 * time.Second
	// readSlice is how long one read waits for a fragment before the caller
	// checks its context.
	readSlice = 250 * time.Millisecond
)

// probeSizes are the ATT payload sizes tried for the notification direction,
// largest first. The controller reports its write length, but the notify length
// of the same link has to be measured.
var probeSizes = []int{512, 480, 400, 320, 256, 244, 218, 200, 182, 160, 128, 96, 64, 32, 20}

// ErrUnsupported reports a link that the bridge cannot open.
var ErrUnsupported = errors.New("darwin/bluetooth: the link is unavailable")

// Link is one loopback link of the spike: a peripheral side and a central side
// of the same physical connection.
type Link struct {
	id          int32
	mtu         int
	maxWrite    int
	peerPayload int
	setup       time.Duration

	central    *side
	peripheral *side

	closeOnce sync.Once
	closed    chan struct{}

	mu     sync.Mutex
	reason string
}

// side is one end of a link. It implements corebt.Bearer.
type side struct {
	link *Link
	end  C.int
	buf  []byte
}

// Open opens one loopback link and measures its effective ATT payload.
func Open(ctx context.Context) (*Link, error) {
	id := nextID.Add(1)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}
	var setup C.int64_t
	var maxWrite, peerPayload C.int
	start := time.Now()
	switch rc := C.unbt_link_open(C.int(id), C.int(openTimeout/time.Millisecond), &setup, &maxWrite, &peerPayload); rc {
	case C.UNBT_OK:
	case C.UNBT_ERR_TIMEOUT:
		return nil, fmt.Errorf("%w: no peripheral found within %s", ErrUnsupported, openTimeout)
	default:
		return nil, fmt.Errorf("%w: open failed with %d", ErrUnsupported, int(rc))
	}
	if setup <= 0 {
		setup = C.int64_t(time.Since(start).Microseconds())
	}
	link := &Link{
		id:          id,
		maxWrite:    int(maxWrite),
		peerPayload: int(peerPayload),
		setup:       time.Duration(setup) * time.Microsecond,
		closed:      make(chan struct{}),
	}
	link.central = &side{link: link, end: C.UNBT_SIDE_CENTRAL}
	link.peripheral = &side{link: link, end: C.UNBT_SIDE_PERIPHERAL}
	mtu, err := link.probe(ctx)
	if err != nil {
		_ = link.Close()
		return nil, err
	}
	link.mtu = mtu
	return link, nil
}

// nextID numbers the links of the process.
var nextID atomic.Int32

// Central returns the end that scans and writes the uplink characteristic.
func (l *Link) Central() corebt.Bearer { return l.central }

// Peripheral returns the end that advertises and notifies the downlink
// characteristic.
func (l *Link) Peripheral() corebt.Bearer { return l.peripheral }

// MTU returns the effective ATT payload of the link.
func (l *Link) MTU() int { return l.mtu }

// MaxWrite returns the write length that the central controller reported.
func (l *Link) MaxWrite() int { return l.maxWrite }

// PeerPayload returns the ATT payload that the peer announced in its handshake
// answer, or zero when the peer did not answer.
func (l *Link) PeerPayload() int { return l.peerPayload }

// Setup returns the time from the start of the scan to the subscription.
func (l *Link) Setup() time.Duration { return l.setup }

// Reason returns the failure that closed the link.
func (l *Link) Reason() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.reason
}

// Close closes both ends and releases the controllers.
func (l *Link) Close() error {
	l.closeOnce.Do(func() {
		reason := C.GoString(C.unbt_link_reason(C.int(l.id)))
		l.mu.Lock()
		l.reason = reason
		l.mu.Unlock()
		C.unbt_link_close(C.int(l.id))
		close(l.closed)
	})
	return nil
}

// probe measures the largest fragment that both directions carry.
func (l *Link) probe(ctx context.Context) (int, error) {
	limit := l.maxWrite
	if l.peerPayload > 0 && l.peerPayload < limit {
		limit = l.peerPayload
	}
	if limit > corebt.MaxMTU {
		limit = corebt.MaxMTU
	}
	for _, size := range probeSizes {
		if size > limit || size < corebt.MinMTU {
			continue
		}
		ok := l.probeSize(ctx, size)
		l.drain()
		if ok {
			return size, nil
		}
	}
	return 0, fmt.Errorf("%w: no ATT payload of at least %d bytes", ErrUnsupported, corebt.MinMTU)
}

// probeSize reports whether one fragment of the given size arrives intact in
// both directions. The fragment is a valid single-datagram fragment, so a late
// probe cannot disturb the connection of the harness later.
func (l *Link) probeSize(ctx context.Context, size int) bool {
	datagram := make([]byte, size-corebt.HeaderSize)
	fragments, err := corebt.Split(datagram, corebt.ChannelMain, 0xffffffff, size)
	if err != nil || len(fragments) != 1 {
		return false
	}
	for _, direction := range []struct {
		from C.int
		to   C.int
	}{{C.UNBT_SIDE_CENTRAL, C.UNBT_SIDE_PERIPHERAL}, {C.UNBT_SIDE_PERIPHERAL, C.UNBT_SIDE_CENTRAL}} {
		if !l.writeFragment(ctx, direction.from, fragments[0]) {
			return false
		}
		got, ok := l.readFragment(direction.to, 2*time.Second)
		if !ok {
			return false
		}
		if !bytes.Equal(got, fragments[0]) {
			return false
		}
	}
	return true
}

// drain drops the fragments that are left in both queues.
func (l *Link) drain() {
	for _, end := range []C.int{C.UNBT_SIDE_CENTRAL, C.UNBT_SIDE_PERIPHERAL} {
		for {
			if _, ok := l.readFragment(end, 20*time.Millisecond); !ok {
				break
			}
		}
	}
}

// readFragment reads one raw fragment from one end without a context.
func (l *Link) readFragment(end C.int, timeout time.Duration) ([]byte, bool) {
	buf := make([]byte, corebt.MaxMTU)
	rc := C.unbt_link_read(C.int(l.id), end, unsafe.Pointer(&buf[0]),
		C.int(len(buf)), C.int(timeout/time.Millisecond))
	if rc <= 0 {
		return nil, false
	}
	return buf[:rc], true
}

// writeFragment writes one raw fragment without a context.
func (l *Link) writeFragment(ctx context.Context, end C.int, fragment []byte) bool {
	select {
	case <-ctx.Done():
		return false
	default:
	}
	rc := C.unbt_link_write(C.int(l.id), end, unsafe.Pointer(&fragment[0]), C.int(len(fragment)),
		C.int(writeTimeout/time.Millisecond))
	return rc == C.UNBT_OK
}

// MTU returns the effective ATT payload of the end.
func (s *side) MTU() int { return s.link.mtu }

// WriteFragment sends one fragment of the link.
func (s *side) WriteFragment(ctx context.Context, fragment []byte) error {
	if len(fragment) == 0 {
		return corebt.ErrShortFragment
	}
	timeout := writeTimeout
	if deadline, ok := ctx.Deadline(); ok {
		if left := time.Until(deadline); left < timeout {
			timeout = left
		}
	}
	if timeout <= 0 {
		return corebt.ErrQueueFull
	}
	rc := C.unbt_link_write(C.int(s.link.id), s.end, unsafe.Pointer(&fragment[0]), C.int(len(fragment)),
		C.int(timeout/time.Millisecond))
	switch rc {
	case C.UNBT_OK:
		return nil
	case C.UNBT_ERR_CLOSED:
		return corebt.ErrClosed
	case C.UNBT_ERR_TIMEOUT:
		return corebt.ErrQueueFull
	default:
		return fmt.Errorf("darwin/bluetooth: write failed with %d", int(rc))
	}
}

// ReadFragment returns the next fragment of the end.
func (s *side) ReadFragment(ctx context.Context) ([]byte, error) {
	if s.buf == nil {
		s.buf = make([]byte, corebt.MaxMTU)
	}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rc := C.unbt_link_read(C.int(s.link.id), s.end, unsafe.Pointer(&s.buf[0]),
			C.int(len(s.buf)), C.int(readSlice/time.Millisecond))
		switch {
		case rc > 0:
			return s.buf[:rc], nil
		case rc == C.UNBT_ERR_TIMEOUT:
			continue
		case rc == C.UNBT_ERR_CLOSED:
			return nil, corebt.ErrClosed
		default:
			return nil, fmt.Errorf("darwin/bluetooth: read failed with %d", int(rc))
		}
	}
}

// Close closes the link of the end.
func (s *side) Close() error { return s.link.Close() }
