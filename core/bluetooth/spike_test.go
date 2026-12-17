//go:build btspike

package bluetooth

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"math/rand/v2"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/lebe-dev/unison/core/transport"
)

// spikeMTUs is the fragment matrix of the spike.
var spikeMTUs = []int{20, 64, 182, 244, 512}

func TestLimitsMatchTransport(t *testing.T) {
	if MaxDatagramSize != transport.MaxPacketSize {
		t.Fatalf("max datagram %d, transport maximum %d", MaxDatagramSize, transport.MaxPacketSize)
	}
	if transport.MinPacketSize < MaxDatagramSize/2 {
		t.Fatalf("initial packet size %d is small for a datagram of %d", transport.MinPacketSize, MaxDatagramSize)
	}
}

func TestSplitParseRoundTrip(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	sizes := []int{1, HeaderSize, HeaderSize + 1, MaxDatagramSize}
	for _, mtu := range spikeMTUs {
		for _, size := range sizes {
			datagram := randomBytes(rng, size)
			fragments, err := Split(datagram, ChannelMain, 7, mtu)
			if err != nil {
				t.Fatalf("mtu %d size %d: split: %v", mtu, size, err)
			}
			if want := (size + mtu - HeaderSize - 1) / (mtu - HeaderSize); len(fragments) != want {
				t.Fatalf("mtu %d size %d: %d fragments, want %d", mtu, size, len(fragments), want)
			}
			reassembler := newTestReassembler(t, mtu)
			var got []byte
			for number, raw := range fragments {
				if len(raw) > mtu {
					t.Fatalf("mtu %d size %d: fragment %d has %d bytes", mtu, size, number, len(raw))
				}
				fragment, err := Parse(raw, mtu)
				if err != nil {
					t.Fatalf("mtu %d size %d: parse fragment %d: %v", mtu, size, number, err)
				}
				if fragment.PacketID != 7 || fragment.Channel != ChannelMain {
					t.Fatalf("mtu %d size %d: fragment %d: id %d channel %d", mtu, size, number, fragment.PacketID, fragment.Channel)
				}
				if fragment.First() != (number == 0) {
					t.Fatalf("mtu %d size %d: fragment %d: first flag %v", mtu, size, number, fragment.First())
				}
				if fragment.Last() != (number == len(fragments)-1) {
					t.Fatalf("mtu %d size %d: fragment %d: last flag %v", mtu, size, number, fragment.Last())
				}
				datagram, complete, err := reassembler.Push(fragment)
				if err != nil {
					t.Fatalf("mtu %d size %d: reassemble fragment %d: %v", mtu, size, number, err)
				}
				if complete {
					got = datagram
				}
			}
			if !bytes.Equal(got, datagram) {
				t.Fatalf("mtu %d size %d: datagram mismatch", mtu, size)
			}
		}
	}
}

func TestParseRejectsMalformed(t *testing.T) {
	datagram := randomBytes(rand.New(rand.NewPCG(3, 4)), 100)
	fragments, err := Split(datagram, ChannelMain, 1, 64)
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	first := slices.Clone(fragments[0])
	second := slices.Clone(fragments[1])

	version := slices.Clone(first)
	version[0] = Version + 1
	channel := slices.Clone(first)
	channel[1] = 9
	flags := slices.Clone(first)
	flags[10] |= 0x80
	number := slices.Clone(second)
	binary.BigEndian.PutUint16(number[8:], 0)
	length := slices.Clone(second)
	binary.BigEndian.PutUint16(length[6:], 10)
	empty := slices.Clone(first)[:HeaderSize]

	tests := map[string][]byte{
		"short":         first[:HeaderSize-1],
		"version":       version,
		"channel":       channel,
		"flags":         flags,
		"fragment zero": number,
		"length later":  length,
		"no payload":    empty,
		"above the mtu": append(slices.Clone(first), 1),
	}
	for name, raw := range tests {
		if _, err := Parse(raw, 64); err == nil {
			t.Fatalf("%s: parsed a malformed fragment", name)
		}
	}
	for _, mtu := range []int{MinMTU - 1, MaxMTU + 1} {
		if _, err := Parse(first, mtu); err == nil {
			t.Fatalf("mtu %d: parsed a fragment of an unsupported mtu", mtu)
		}
	}
}

func TestSplitRejectsInvalidInput(t *testing.T) {
	if _, err := Split(nil, ChannelMain, 1, 64); !errors.Is(err, ErrEmptyDatagram) {
		t.Fatalf("empty datagram: %v", err)
	}
	big := make([]byte, MaxDatagramSize+1)
	if _, err := Split(big, ChannelMain, 1, 64); !errors.Is(err, ErrDatagramTooLarge) {
		t.Fatalf("large datagram: %v", err)
	}
	if _, err := Split([]byte{1}, Channel(9), 1, 64); !errors.Is(err, ErrChannel) {
		t.Fatalf("channel: %v", err)
	}
	if _, err := Split([]byte{1}, ChannelMain, 1, MaxMTU+1); !errors.Is(err, ErrMTU) {
		t.Fatalf("mtu: %v", err)
	}
}

func TestReassemblerReorderDuplicate(t *testing.T) {
	datagram := randomBytes(rand.New(rand.NewPCG(5, 6)), 500)
	fragments, err := Split(datagram, ChannelMain, 3, 64)
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	reassembler := newTestReassembler(t, 64)

	order := make([]int, 0, len(fragments)*2-1)
	order = append(order, 0, 0)
	for number := len(fragments) - 1; number >= 1; number-- {
		order = append(order, number)
		if number != 1 {
			order = append(order, number)
		}
	}
	var got []byte
	for _, number := range order {
		fragment, err := Parse(fragments[number], 64)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		datagram, complete, err := reassembler.Push(fragment)
		if err != nil {
			t.Fatalf("push fragment %d: %v", number, err)
		}
		if complete {
			got = datagram
		}
	}
	if !bytes.Equal(got, datagram) {
		t.Fatal("reassembled datagram mismatch")
	}
	stats := reassembler.Stats()
	if stats.Duplicates != len(fragments)-1 || stats.Orphans != 0 || stats.InFlight != 0 || stats.Bytes != 0 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
}

func TestReassemblerTimeout(t *testing.T) {
	clock := &fakeClock{now: time.Unix(0, 0)}
	reassembler, err := NewReassembler(ReassemblyConfig{MTU: 64, Timeout: 5 * time.Second, Now: clock.Now})
	if err != nil {
		t.Fatalf("reassembler: %v", err)
	}
	fragments, err := Split(randomBytes(rand.New(rand.NewPCG(7, 8)), 200), ChannelMain, 9, 64)
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	push := func(raw []byte) ([]byte, bool) {
		t.Helper()
		fragment, err := Parse(raw, 64)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		datagram, complete, err := reassembler.Push(fragment)
		if err != nil {
			t.Fatalf("push: %v", err)
		}
		return datagram, complete
	}

	push(fragments[0])
	clock.now = clock.now.Add(6 * time.Second)
	for _, raw := range fragments[1:] {
		if _, complete := push(raw); complete {
			t.Fatal("reassembled a datagram after the timeout")
		}
	}
	stats := reassembler.Stats()
	if stats.InFlight != 0 || stats.Bytes != 0 || stats.Expired != 1 || stats.Orphans != len(fragments)-1 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
}

func TestReassemblerEvictsOldest(t *testing.T) {
	reassembler, err := NewReassembler(ReassemblyConfig{MTU: 64, MaxDatagrams: 2})
	if err != nil {
		t.Fatalf("reassembler: %v", err)
	}
	for id := range uint32(3) {
		fragments, err := Split(randomBytes(rand.New(rand.NewPCG(9, uint64(id))), 200), ChannelMain, id, 64)
		if err != nil {
			t.Fatalf("split: %v", err)
		}
		fragment, err := Parse(fragments[0], 64)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if _, _, err := reassembler.Push(fragment); err != nil {
			t.Fatalf("push: %v", err)
		}
	}
	stats := reassembler.Stats()
	if stats.InFlight != 2 || stats.Evicted != 1 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
}

func TestReassemblerLimits(t *testing.T) {
	reassembler, err := NewReassembler(ReassemblyConfig{MTU: 64, MaxBytes: 2 * MaxDatagramSize})
	if err != nil {
		t.Fatalf("reassembler: %v", err)
	}
	for id := range uint32(3) {
		fragments, err := Split(randomBytes(rand.New(rand.NewPCG(11, uint64(id))), MaxDatagramSize), ChannelMain, id, 64)
		if err != nil {
			t.Fatalf("split: %v", err)
		}
		fragment, err := Parse(fragments[0], 64)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if _, _, err := reassembler.Push(fragment); err != nil {
			t.Fatalf("push: %v", err)
		}
	}
	stats := reassembler.Stats()
	if stats.Bytes > 2*MaxDatagramSize || stats.PeakBytes > 2*MaxDatagramSize || stats.Evicted != 1 {
		t.Fatalf("unexpected stats: %+v", stats)
	}

	small, err := NewReassembler(ReassemblyConfig{MTU: 64, MaxBytes: 100})
	if err != nil {
		t.Fatalf("reassembler: %v", err)
	}
	fragments, err := Split(randomBytes(rand.New(rand.NewPCG(13, 14)), 200), ChannelMain, 1, 64)
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	fragment, err := Parse(fragments[0], 64)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if _, _, err := small.Push(fragment); !errors.Is(err, ErrReassemblyFull) {
		t.Fatalf("datagram above the limit: %v", err)
	}
}

func TestReassemblerRejectsInconsistent(t *testing.T) {
	datagram := randomBytes(rand.New(rand.NewPCG(15, 16)), 300)
	fragments, err := Split(datagram, ChannelMain, 5, 64)
	if err != nil {
		t.Fatalf("split: %v", err)
	}

	t.Run("short fragment", func(t *testing.T) {
		reassembler := newTestReassembler(t, 64)
		pushFirst(t, reassembler, fragments[0])
		raw := slices.Clone(fragments[1])
		raw = raw[:len(raw)-1]
		fragment, err := Parse(raw, 64)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if _, _, err := reassembler.Push(fragment); !errors.Is(err, ErrInconsistent) {
			t.Fatalf("short fragment: %v", err)
		}
	})

	t.Run("fragment above the count", func(t *testing.T) {
		reassembler := newTestReassembler(t, 64)
		pushFirst(t, reassembler, fragments[0])
		raw := slices.Clone(fragments[1])
		binary.BigEndian.PutUint16(raw[8:], 200)
		fragment, err := Parse(raw, 64)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if _, _, err := reassembler.Push(fragment); !errors.Is(err, ErrInconsistent) {
			t.Fatalf("fragment above the count: %v", err)
		}
	})

	t.Run("last flag", func(t *testing.T) {
		reassembler := newTestReassembler(t, 64)
		pushFirst(t, reassembler, fragments[0])
		raw := slices.Clone(fragments[len(fragments)-1])
		raw[10] &^= FlagLast
		fragment, err := Parse(raw, 64)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if _, _, err := reassembler.Push(fragment); !errors.Is(err, ErrInconsistent) {
			t.Fatalf("last flag: %v", err)
		}
	})

	t.Run("channel", func(t *testing.T) {
		reassembler := newTestReassembler(t, 64)
		pushFirst(t, reassembler, fragments[0])
		raw := slices.Clone(fragments[1])
		raw[1] = byte(ChannelPairing)
		fragment, err := Parse(raw, 64)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if _, _, err := reassembler.Push(fragment); !errors.Is(err, ErrInconsistent) {
			t.Fatalf("channel: %v", err)
		}
	})

	t.Run("duplicate first channel", func(t *testing.T) {
		reassembler := newTestReassembler(t, 64)
		pushFirst(t, reassembler, fragments[0])
		raw := slices.Clone(fragments[0])
		raw[1] = byte(ChannelPairing)
		fragment, err := Parse(raw, 64)
		if err != nil {
			t.Fatalf("parse: %v", err)
		}
		if _, _, err := reassembler.Push(fragment); !errors.Is(err, ErrInconsistent) {
			t.Fatalf("duplicate first channel: %v", err)
		}
	})
}

func TestReassemblerReset(t *testing.T) {
	reassembler := newTestReassembler(t, 64)
	fragments, err := Split(randomBytes(rand.New(rand.NewPCG(17, 18)), 300), ChannelMain, 4, 64)
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	pushFirst(t, reassembler, fragments[0])
	reset, err := Split([]byte{0}, ChannelMain, 4, 64)
	if err != nil {
		t.Fatalf("split reset: %v", err)
	}
	fragment, err := Parse(reset[0], 64)
	if err != nil {
		t.Fatalf("parse reset: %v", err)
	}
	fragment.Flags |= FlagReset
	if _, complete, err := reassembler.Push(fragment); err != nil || complete {
		t.Fatalf("reset: complete %v error %v", complete, err)
	}
	if stats := reassembler.Stats(); stats.InFlight != 0 || stats.Resets != 1 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
}

func TestConnRoundTrip(t *testing.T) {
	client, server := newTestBearers(64)
	defer func() { _ = client.Close() }()
	clientConn := newTestConn(t, client)
	serverConn := newTestConn(t, server)

	datagram := randomBytes(rand.New(rand.NewPCG(19, 20)), MaxDatagramSize)
	if _, err := clientConn.WriteTo(datagram, serverConn.LocalAddr()); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := serverConn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("deadline: %v", err)
	}
	buf := make([]byte, MaxDatagramSize)
	n, addr, err := serverConn.ReadFrom(buf)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(buf[:n], datagram) {
		t.Fatal("datagram mismatch")
	}
	if addr.String() != "server" {
		t.Fatalf("address %q", addr)
	}
	if stats := clientConn.Stats(); stats.FragmentsSent == 0 || stats.DatagramsSent != 1 {
		t.Fatalf("client stats: %+v", stats)
	}
	if stats := serverConn.Stats(); stats.DatagramsReceived != 1 || stats.Reassembly.PeakBytes != MaxDatagramSize {
		t.Fatalf("server stats: %+v", stats)
	}
}

func TestConnIgnoresOtherChannel(t *testing.T) {
	client, server := newTestBearers(64)
	defer func() { _ = client.Close() }()
	newTestConn(t, client)
	serverConn := newTestConn(t, server)

	if err := writeDatagram(client, ChannelPairing, 1, []byte("pairing")); err != nil {
		t.Fatalf("write pairing: %v", err)
	}
	if err := writeDatagram(client, ChannelMain, 2, []byte("main")); err != nil {
		t.Fatalf("write main: %v", err)
	}
	if err := serverConn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("deadline: %v", err)
	}
	buf := make([]byte, 64)
	n, _, err := serverConn.ReadFrom(buf)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(buf[:n]) != "main" {
		t.Fatalf("read %q", buf[:n])
	}
	if stats := serverConn.Stats(); stats.SkippedFragments == 0 {
		t.Fatalf("server stats: %+v", stats)
	}
}

func TestConnRejectsOversizedDatagram(t *testing.T) {
	client, _ := newTestBearers(64)
	defer func() { _ = client.Close() }()
	conn := newTestConn(t, client)
	if _, err := conn.WriteTo(make([]byte, MaxDatagramSize+1), nil); !errors.Is(err, ErrDatagramTooLarge) {
		t.Fatalf("oversized datagram: %v", err)
	}
}

func TestConnPropagatesQueueError(t *testing.T) {
	conn, err := NewConn(newBlockedBearer(), Addr{ID: "client"}, ConnConfig{Peer: Addr{ID: "server"}})
	if err != nil {
		t.Fatalf("conn: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.WriteTo([]byte("datagram"), nil); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("queue error: %v", err)
	}
}

// blockedBearer refuses every fragment.
type blockedBearer struct {
	closed chan struct{}
	once   sync.Once
}

// newBlockedBearer returns a bearer that refuses every fragment.
func newBlockedBearer() *blockedBearer { return &blockedBearer{closed: make(chan struct{})} }

// MTU returns the smallest supported ATT payload.
func (*blockedBearer) MTU() int { return MinMTU }

// WriteFragment reports a full queue.
func (*blockedBearer) WriteFragment(context.Context, []byte) error { return ErrQueueFull }

// ReadFragment blocks until the bearer is closed.
func (b *blockedBearer) ReadFragment(context.Context) ([]byte, error) {
	<-b.closed
	return nil, ErrClosed
}

// Close stops ReadFragment. It is safe to call it more than once.
func (b *blockedBearer) Close() error {
	b.once.Do(func() { close(b.closed) })
	return nil
}

// fakeClock is a clock that the test moves.
type fakeClock struct {
	now time.Time
}

// Now returns the current test time.
func (c *fakeClock) Now() time.Time { return c.now }

// newTestReassembler returns a reassembler with the package limits.
func newTestReassembler(t testing.TB, mtu int) *Reassembler {
	t.Helper()
	reassembler, err := NewReassembler(ReassemblyConfig{MTU: mtu})
	if err != nil {
		t.Fatalf("reassembler: %v", err)
	}
	return reassembler
}

// newTestConn returns a packet connection over a test bearer.
func newTestConn(t testing.TB, bearer Bearer) *Conn {
	t.Helper()
	conn, err := NewConn(bearer, Addr{ID: "self"}, ConnConfig{Peer: Addr{ID: "server"}})
	if err != nil {
		t.Fatalf("conn: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// pushFirst pushes the first fragment of a datagram.
func pushFirst(t testing.TB, reassembler *Reassembler, raw []byte) {
	t.Helper()
	fragment, err := Parse(raw, 64)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if _, complete, err := reassembler.Push(fragment); err != nil || complete {
		t.Fatalf("push first: complete %v error %v", complete, err)
	}
}

// writeDatagram fragments one datagram and writes it to a test bearer.
func writeDatagram(bearer Bearer, channel Channel, id uint32, datagram []byte) error {
	fragments, err := Split(datagram, channel, id, bearer.MTU())
	if err != nil {
		return err
	}
	for _, fragment := range fragments {
		if err := bearer.WriteFragment(context.Background(), fragment); err != nil {
			return err
		}
	}
	return nil
}

// testBearer is one end of an in-memory fragment pipe.
type testBearer struct {
	mtu    int
	in     chan []byte
	closed chan struct{}
	once   sync.Once
	peer   *testBearer
}

// newTestBearers returns the two ends of an in-memory fragment pipe.
func newTestBearers(mtu int) (*testBearer, *testBearer) {
	first := &testBearer{mtu: mtu, in: make(chan []byte, 1024), closed: make(chan struct{})}
	second := &testBearer{mtu: mtu, in: make(chan []byte, 1024), closed: make(chan struct{})}
	first.peer = second
	second.peer = first
	return first, second
}

// MTU returns the ATT payload size of the pipe.
func (b *testBearer) MTU() int { return b.mtu }

// WriteFragment copies one fragment to the other end.
func (b *testBearer) WriteFragment(ctx context.Context, fragment []byte) error {
	select {
	case b.peer.in <- slices.Clone(fragment):
		return nil
	case <-b.closed:
		return ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ReadFragment returns one fragment of the pipe.
func (b *testBearer) ReadFragment(ctx context.Context) ([]byte, error) {
	select {
	case fragment := <-b.in:
		return fragment, nil
	case <-b.closed:
		return nil, ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// Close closes both ends.
func (b *testBearer) Close() error {
	b.once.Do(func() { close(b.closed) })
	b.peer.once.Do(func() { close(b.peer.closed) })
	return nil
}

// randomBytes returns size random bytes of the generator.
func randomBytes(rng *rand.Rand, size int) []byte {
	buf := make([]byte, size)
	for i := range buf {
		buf[i] = byte(rng.Uint32())
	}
	return buf
}
