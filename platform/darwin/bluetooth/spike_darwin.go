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

// Control opcodes of the shared contract.
const (
	controlHello     = 0x01
	controlHelloAck  = 0x81
	controlMTUReport = 0x04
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

// OpenCentral opens the central of a link to a peripheral that advertises the
// service and finishes the handshake that reports the ATT payload of the peer.
func OpenCentral(ctx context.Context) (*Link, error) {
	id := nextID.Add(1)
	timeout := openTimeout
	if deadline, ok := ctx.Deadline(); ok {
		timeout = min(timeout, time.Until(deadline))
	}
	if timeout <= 0 {
		return nil, ctx.Err()
	}
	var setup C.int64_t
	var maxWrite C.int
	switch rc := C.unbt_central_open(C.int(id), timeoutMillis(timeout), &setup, &maxWrite); rc {
	case C.UNBT_OK:
	case C.UNBT_ERR_TIMEOUT:
		return nil, fmt.Errorf("%w: no peripheral found within %s", ErrUnsupported, timeout)
	default:
		return nil, fmt.Errorf("%w: open failed with %d", ErrUnsupported, int(rc))
	}
	link := &Link{
		id:       id,
		maxWrite: int(maxWrite),
		setup:    time.Duration(setup) * time.Microsecond,
		closed:   make(chan struct{}),
	}
	link.central = &side{link: link, end: C.UNBT_SIDE_CENTRAL}
	// The handshake only confirms the payload of the peripheral. The link still
	// works when the peer does not answer, so the central keeps the payload it
	// reported.
	peer, err := link.handshake(ctx)
	if err != nil {
		peer = 0
	}
	link.peerPayload = peer
	if peer <= 0 {
		peer = min(link.maxWrite, corebt.MaxMTU)
	}
	mtu := min(link.maxWrite, peer)
	if mtu > corebt.MaxMTU {
		mtu = corebt.MaxMTU
	}
	if mtu < corebt.MinMTU {
		_ = link.Close()
		return nil, fmt.Errorf("%w: the link carries %d bytes", ErrUnsupported, mtu)
	}
	link.mtu = mtu
	return link, nil
}

// handshake reports the ATT payload the central negotiated, then probes the
// peripheral and returns the payload it reports. The peripheral may still be
// registering the control subscription when the first message arrives, so the
// probe is repeated.
func (l *Link) handshake(ctx context.Context) (int, error) {
	local := min(l.maxWrite, corebt.MaxMTU)
	mtuReport := []byte{controlMTUReport, byte(local >> 8), byte(local & 0xff)}
	if err := l.WriteControl(ctx, mtuReport); err != nil {
		return 0, fmt.Errorf("mtu report: %w", err)
	}
	time.Sleep(200 * time.Millisecond)

	deadline := time.Now().Add(8 * time.Second)
	nextHello := time.Now()
	for time.Now().Before(deadline) {
		if !time.Now().Before(nextHello) {
			if err := l.WriteControl(ctx, []byte{controlHello}); err != nil {
				return 0, fmt.Errorf("hello: %w", err)
			}
			nextHello = time.Now().Add(700 * time.Millisecond)
		}
		value, err := l.ReadControl(ctx, 200*time.Millisecond)
		if err != nil {
			continue
		}
		if len(value) >= 6 && value[0] == controlHelloAck {
			return int(value[2])<<8 | int(value[3]), nil
		}
	}
	return 0, errors.New("darwin/bluetooth: the peripheral did not answer the handshake")
}

// WriteControl writes one control message with a response.
func (l *Link) WriteControl(ctx context.Context, value []byte) error {
	if len(value) == 0 {
		return errors.New("darwin/bluetooth: empty control message")
	}
	timeout := 5 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		if left := time.Until(deadline); left < timeout {
			timeout = left
		}
	}
	if timeout <= 0 {
		return context.DeadlineExceeded
	}
	rc := C.unbt_central_control(C.int(l.id), unsafe.Pointer(&value[0]), C.int(len(value)),
		timeoutMillis(timeout))
	switch rc {
	case C.UNBT_OK:
		return nil
	case C.UNBT_ERR_CLOSED:
		return corebt.ErrClosed
	case C.UNBT_ERR_TIMEOUT:
		return context.DeadlineExceeded
	default:
		return fmt.Errorf("darwin/bluetooth: control write failed with %d", int(rc))
	}
}

// ReadControl returns the next indication of the control characteristic.
func (l *Link) ReadControl(ctx context.Context, timeout time.Duration) ([]byte, error) {
	buf := make([]byte, 64)
	deadline := time.Now().Add(timeout)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		left := time.Until(deadline)
		if left <= 0 {
			return nil, context.DeadlineExceeded
		}
		slice := left
		if slice > readSlice {
			slice = readSlice
		}
		rc := C.unbt_link_read(C.int(l.id), C.UNBT_SIDE_CONTROL, unsafe.Pointer(&buf[0]),
			C.int(len(buf)), timeoutMillis(slice))
		switch {
		case rc > 0:
			return buf[:rc], nil
		case rc == C.UNBT_ERR_TIMEOUT:
			continue
		case rc == C.UNBT_ERR_CLOSED:
			return nil, corebt.ErrClosed
		default:
			return nil, fmt.Errorf("darwin/bluetooth: control read failed with %d", int(rc))
		}
	}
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
		var buf [256]byte
		n := C.unbt_link_reason(C.int(l.id), (*C.char)(unsafe.Pointer(&buf[0])), C.int(len(buf)))
		reason := string(buf[:max(int(n), 0)])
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
		timeoutMillis(timeout))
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
			C.int(len(s.buf)), timeoutMillis(readSlice))
		switch {
		case rc > 0:
			return bytes.Clone(s.buf[:rc]), nil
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

// timeoutMillis converts a positive duration to milliseconds, rounding up to
// at least 1 ms so short remaining deadlines do not truncate to zero.
func timeoutMillis(d time.Duration) C.int {
	ms := (d + time.Millisecond - 1) / time.Millisecond
	if ms < 1 {
		return 1
	}
	return C.int(ms)
}
