//go:build !btspike

package bluetooth

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// manualBearer is a bearer a test drives by hand. It records the fragments the
// link writes and delivers the fragments a test pushes.
type manualBearer struct {
	mtu int

	in      chan []byte
	written chan []byte
	done    chan struct{}
	once    sync.Once
	signal  chan struct{}

	blockWrites bool

	active atomic.Int64
	peak   atomic.Int64
}

// manualBearer implements Bearer.
var _ Bearer = (*manualBearer)(nil)

func newManualBearer(mtu int) *manualBearer {
	return &manualBearer{
		mtu:     mtu,
		in:      make(chan []byte, 64),
		written: make(chan []byte, 4096),
		done:    make(chan struct{}),
		signal:  make(chan struct{}, 1),
	}
}

func (b *manualBearer) MTU() int { return b.mtu }

func (b *manualBearer) ReadFragment(ctx context.Context) ([]byte, error) {
	select {
	case fragment := <-b.in:
		return fragment, nil
	default:
	}
	select {
	case fragment := <-b.in:
		return fragment, nil
	case <-b.done:
		return nil, ErrLinkLost
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (b *manualBearer) WriteFragment(ctx context.Context, fragment []byte) error {
	current := b.active.Add(1)
	for {
		peak := b.peak.Load()
		if current <= peak || b.peak.CompareAndSwap(peak, current) {
			break
		}
	}
	defer b.active.Add(-1)

	select {
	case b.signal <- struct{}{}:
	default:
	}
	if b.blockWrites {
		select {
		case <-b.done:
			return ErrLinkLost
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	select {
	case b.written <- bytes.Clone(fragment):
		return nil
	case <-b.done:
		return ErrLinkLost
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (b *manualBearer) Close() error {
	b.once.Do(func() { close(b.done) })
	return nil
}

// push delivers one fragment to the link.
func (b *manualBearer) push(fragment []byte) {
	select {
	case b.in <- fragment:
	case <-b.done:
	}
}

// testLink is a link with a manual bearer and its main channel.
type testLink struct {
	link   *Link
	bearer *manualBearer
	conn   *Conn
}

// newTestLink creates a link and opens its main channel.
func newTestLink(ctx context.Context, t *testing.T, mtu int, cfg LinkConfig) *testLink {
	t.Helper()
	bearer := newManualBearer(mtu)
	link, err := NewLink(ctx, bearer, cfg)
	if err != nil {
		t.Fatalf("new link: %v", err)
	}
	conn, err := link.Open(ChannelMain)
	if err != nil {
		t.Fatalf("open main: %v", err)
	}
	t.Cleanup(func() {
		_ = conn.Close()
		_ = link.Close()
	})
	return &testLink{link: link, bearer: bearer, conn: conn}
}

// sent returns the fragments the link wrote for one datagram.
func (l *testLink) sent(t *testing.T, mtu int) []byte {
	t.Helper()
	reassembler, err := NewReassembler(ReassemblyConfig{MTU: mtu})
	if err != nil {
		t.Fatalf("new reassembler: %v", err)
	}
	for {
		select {
		case raw := <-l.bearer.written:
			fragment, err := Parse(raw, mtu)
			if err != nil {
				t.Fatalf("parse sent fragment: %v", err)
			}
			datagram, complete, err := reassembler.Push(fragment)
			if err != nil {
				t.Fatalf("reassemble sent fragment: %v", err)
			}
			if complete {
				return datagram
			}
		case <-time.After(2 * time.Second):
			t.Fatal("the link wrote no complete datagram")
		}
	}
}

// payload returns a deterministic datagram.
func payload(size int) []byte {
	data := make([]byte, size)
	for i := range data {
		data[i] = byte(i*11 + 5)
	}
	return data
}

func TestLinkTransfersDatagrams(t *testing.T) {
	link := newTestLink(context.Background(), t, MinMTU, LinkConfig{})

	for _, size := range []int{1, MinMTU - HeaderSize, MinMTU - HeaderSize + 1, 600, MaxDatagramSize} {
		data := payload(size)
		n, err := link.conn.WriteTo(data, nil)
		if err != nil {
			t.Fatalf("write %d bytes: %v", size, err)
		}
		if n != size {
			t.Fatalf("write %d bytes, reported %d", size, n)
		}
		if got := link.sent(t, MinMTU); !bytes.Equal(got, data) {
			t.Fatalf("datagram of %d bytes did not survive the link", size)
		}

		fragments, err := Split(data, ChannelMain, 500, MinMTU)
		if err != nil {
			t.Fatalf("split %d bytes: %v", size, err)
		}
		for _, fragment := range fragments {
			link.bearer.push(fragment)
		}
		if err := link.conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
			t.Fatalf("set read deadline: %v", err)
		}
		buf := make([]byte, MaxDatagramSize+16)
		n, addr, err := link.conn.ReadFrom(buf)
		if err != nil {
			t.Fatalf("read %d bytes: %v", size, err)
		}
		if n != size || !bytes.Equal(buf[:n], data) {
			t.Fatalf("read %d bytes, want %d", n, size)
		}
		if addr.Network() != "bluetooth" {
			t.Fatalf("read address %v is not a bluetooth address", addr)
		}
	}
}

func TestLinkIgnoresDuplicateFragments(t *testing.T) {
	link := newTestLink(context.Background(), t, MinMTU, LinkConfig{})
	data := payload(80)
	fragments, err := Split(data, ChannelMain, 1, MinMTU)
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	for _, fragment := range fragments {
		link.bearer.push(fragment)
		link.bearer.push(fragment)
	}

	if err := link.conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	buf := make([]byte, MaxDatagramSize)
	n, _, err := link.conn.ReadFrom(buf)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(buf[:n], data) {
		t.Fatalf("duplicate fragments broke the datagram")
	}
	if duplicates := link.conn.Stats().Reassembly.Duplicates; duplicates == 0 {
		t.Fatal("the link counted no duplicate fragment")
	}
	if err := link.conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	if _, _, err := link.conn.ReadFrom(buf); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("second read = %v, want a deadline", err)
	}
}

func TestLinkRejectsMalformedFragment(t *testing.T) {
	link := newTestLink(context.Background(), t, MinMTU, LinkConfig{})
	bad := []byte{Version + 1, byte(ChannelMain), 0, 0, 0, 1, 0, 1, 0, 0, FlagFirst}
	link.bearer.push(bad)

	if err := link.conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	if _, _, err := link.conn.ReadFrom(make([]byte, 64)); !errors.Is(err, ErrVersion) {
		t.Fatalf("read after malformed fragment = %v, want ErrVersion", err)
	}
	if _, err := link.conn.WriteTo(payload(10), nil); !errors.Is(err, ErrVersion) {
		t.Fatalf("write after malformed fragment = %v, want ErrVersion", err)
	}
}

func TestLinkCloseUnblocksReadAndWrite(t *testing.T) {
	ctx := context.Background()
	bearer := newManualBearer(MinMTU)
	bearer.blockWrites = true
	link, err := NewLink(ctx, bearer, LinkConfig{})
	if err != nil {
		t.Fatalf("new link: %v", err)
	}
	conn, err := link.Open(ChannelMain)
	if err != nil {
		t.Fatalf("open main: %v", err)
	}

	readErr := make(chan error, 1)
	go func() {
		_, _, err := conn.ReadFrom(make([]byte, 64))
		readErr <- err
	}()
	writeErr := make(chan error, 1)
	go func() {
		_, err := conn.WriteTo(payload(40), nil)
		writeErr <- err
	}()

	select {
	case <-bearer.signal:
	case <-time.After(2 * time.Second):
		t.Fatal("the write did not reach the bearer")
	}
	if err := link.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	for name, ch := range map[string]chan error{"read": readErr, "write": writeErr} {
		select {
		case err := <-ch:
			if !errors.Is(err, ErrClosed) {
				t.Fatalf("%s after close = %v, want ErrClosed", name, err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s did not return after close", name)
		}
	}
}

func TestLinkContextCancellationClosesLink(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	bearer := newManualBearer(MinMTU)
	bearer.blockWrites = true
	link, err := NewLink(ctx, bearer, LinkConfig{})
	if err != nil {
		t.Fatalf("new link: %v", err)
	}
	conn, err := link.Open(ChannelMain)
	if err != nil {
		t.Fatalf("open main: %v", err)
	}

	cancelled := make(chan error, 1)
	go func() {
		_, _, err := conn.ReadFrom(make([]byte, 64))
		cancelled <- err
	}()
	time.Sleep(10 * time.Millisecond)
	cancel()

	select {
	case err := <-cancelled:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("read after cancellation = %v, want context.Canceled", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the read did not return after cancellation")
	}
	if !errors.Is(link.Err(), context.Canceled) {
		t.Fatalf("link error = %v, want context.Canceled", link.Err())
	}
}

func TestLinkWriteDeadline(t *testing.T) {
	link := newTestLink(context.Background(), t, MinMTU, LinkConfig{})
	link.bearer.blockWrites = true
	if err := link.conn.SetWriteDeadline(time.Now().Add(50 * time.Millisecond)); err != nil {
		t.Fatalf("set write deadline: %v", err)
	}
	start := time.Now()
	if _, err := link.conn.WriteTo(payload(40), nil); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("write = %v, want os.ErrDeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("write deadline took %s", elapsed)
	}
}

func TestLinkReadDeadline(t *testing.T) {
	link := newTestLink(context.Background(), t, MinMTU, LinkConfig{})
	if err := link.conn.SetReadDeadline(time.Now().Add(20 * time.Millisecond)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	if _, _, err := link.conn.ReadFrom(make([]byte, 64)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("read = %v, want os.ErrDeadlineExceeded", err)
	}

	// A deadline change wakes a blocked read.
	_ = link.conn.SetReadDeadline(time.Now().Add(time.Second))
	done := make(chan error, 1)
	go func() {
		_, _, err := link.conn.ReadFrom(make([]byte, 64))
		done <- err
	}()
	time.Sleep(10 * time.Millisecond)
	if err := link.conn.SetReadDeadline(time.Time{}); err != nil {
		t.Fatalf("clear read deadline: %v", err)
	}
	fragments, err := Split(payload(20), ChannelMain, 9, MinMTU)
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	for _, fragment := range fragments {
		link.bearer.push(fragment)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("read after deadline change: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("read after deadline change did not return")
	}
}

func TestLinkBufferedDatagramRespectsState(t *testing.T) {
	link := newTestLink(context.Background(), t, MinMTU, LinkConfig{})
	push := func(id uint32) {
		t.Helper()
		fragments, err := Split(payload(20), ChannelMain, id, MinMTU)
		if err != nil {
			t.Fatalf("split: %v", err)
		}
		for _, fragment := range fragments {
			link.bearer.push(fragment)
		}
		deadline := time.Now().Add(time.Second)
		for link.link.Stats().DatagramsReceived < uint64(id) && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
	}

	push(1)
	_ = link.conn.SetReadDeadline(time.Now().Add(-time.Second))
	if _, _, err := link.conn.ReadFrom(make([]byte, 64)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("buffered read after deadline = %v, want deadline", err)
	}
	_ = link.conn.SetReadDeadline(time.Time{})
	if _, _, err := link.conn.ReadFrom(make([]byte, 64)); err != nil {
		t.Fatalf("buffered read after clearing deadline: %v", err)
	}

	push(2)
	_ = link.conn.Close()
	if _, _, err := link.conn.ReadFrom(make([]byte, 64)); !errors.Is(err, ErrClosed) {
		t.Fatalf("buffered read after close = %v, want ErrClosed", err)
	}
	if _, err := link.link.Open(ChannelMain); !errors.Is(err, ErrChannelOpen) {
		t.Fatalf("reopen channel = %v, want ErrChannelOpen", err)
	}
}

func TestLinkChannelStatsAndEmptyDatagram(t *testing.T) {
	link := newTestLink(context.Background(), t, MinMTU, LinkConfig{})
	if _, err := link.conn.WriteTo(nil, nil); !errors.Is(err, ErrEmptyDatagram) {
		t.Fatalf("empty datagram = %v, want ErrEmptyDatagram", err)
	}
	fragments, err := Split(payload(40), ChannelMain, 1, MinMTU)
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	for _, fragment := range fragments {
		link.bearer.push(fragment)
	}
	if _, _, err := link.conn.ReadFrom(make([]byte, 64)); err != nil {
		t.Fatalf("read: %v", err)
	}
	if got := link.conn.Stats().FragmentsReceived; got != uint64(len(fragments)) {
		t.Fatalf("received fragments = %d, want %d", got, len(fragments))
	}
}

func TestLinkQueueBound(t *testing.T) {
	link := newTestLink(context.Background(), t, MinMTU, LinkConfig{QueueDatagrams: 1})
	for number := uint32(1); number <= 2; number++ {
		fragments, err := Split(payload(30), ChannelMain, number, MinMTU)
		if err != nil {
			t.Fatalf("split: %v", err)
		}
		for _, fragment := range fragments {
			link.bearer.push(fragment)
		}
	}

	if err := link.conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	buf := make([]byte, MaxDatagramSize)
	for i := 0; i < 2; i++ {
		if _, _, err := link.conn.ReadFrom(buf); err != nil {
			t.Fatalf("read %d: %v", i, err)
		}
	}
	if peak := link.link.Stats().PeakQueuedDatagrams; peak > 1 {
		t.Fatalf("queue peaked at %d datagrams, want at most 1", peak)
	}
}

func TestLinkCreditsBoundConcurrentWrites(t *testing.T) {
	link := newTestLink(context.Background(), t, 64, LinkConfig{Credits: 2})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := link.conn.WriteTo(payload(200), nil); err != nil {
				t.Errorf("write: %v", err)
			}
		}()
	}
	wg.Wait()
	if peak := link.bearer.peak.Load(); peak > 2 {
		t.Fatalf("%d concurrent fragments, want at most 2", peak)
	}
}

func TestLinkConfigLimits(t *testing.T) {
	tests := map[string]LinkConfig{
		"datagrams": {QueueDatagrams: DefaultQueueDatagrams + 1},
		"credits":   {Credits: DefaultCredits + 1},
	}
	for name, cfg := range tests {
		if _, err := NewLink(context.Background(), newManualBearer(MinMTU), cfg); !errors.Is(err, ErrLinkConfig) {
			t.Fatalf("%s config = %v, want ErrLinkConfig", name, err)
		}
	}
	if _, err := NewLink(context.Background(), newManualBearer(MinMTU-1), LinkConfig{}); !errors.Is(err, ErrMTU) {
		t.Fatalf("small mtu = %v, want ErrMTU", err)
	}
}

func TestAddrRedactsHardwareIdentifiers(t *testing.T) {
	addr := NewAddr("AA:BB:CC:DD:EE:FF")
	if addr.Network() != "bluetooth" {
		t.Fatalf("network = %q", addr.Network())
	}
	if strings.Contains(strings.ToUpper(addr.String()), "AA:BB") {
		t.Fatalf("address %q leaks a hardware identifier", addr.String())
	}
	if got := NewAddr("link-7").String(); got != "link-7" {
		t.Fatalf("link ID = %q, want link-7", got)
	}
	if got := NewAddr("").String(); got != "link" {
		t.Fatalf("empty address = %q, want link", got)
	}
	var _ net.Addr = addr
}
