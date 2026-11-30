//go:build !btspike

package bluetooth

import (
	"bytes"
	"errors"
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

func TestReassemblyFrozenLimits(t *testing.T) {
	if DefaultMaxDatagrams != 8 {
		t.Fatalf("in-flight limit %d", DefaultMaxDatagrams)
	}
	if DefaultMaxBytes != 64*1024 {
		t.Fatalf("byte limit %d", DefaultMaxBytes)
	}
	if DefaultReassemblyTimeout != 10*time.Second {
		t.Fatalf("timeout %s", DefaultReassemblyTimeout)
	}
}

func TestReassemblySingleFragment(t *testing.T) {
	for _, channel := range []Channel{ChannelMain, ChannelPairing} {
		fragments := requestFragments(t, []byte("single"), channel, 1, MinMTU)
		reassembler := newTestReassembler(t, MinMTU)
		datagram, complete, err := reassembler.Push(fragments[0])
		if err != nil || !complete {
			t.Fatalf("channel %d: complete %v error %v", channel, complete, err)
		}
		if !bytes.Equal(datagram, []byte("single")) {
			t.Fatalf("channel %d: datagram %q", channel, datagram)
		}
	}
}

func TestReassemblyReorderAndDuplicates(t *testing.T) {
	datagram := randomBytes(rand.New(rand.NewPCG(5, 6)), 500)
	fragments := requestFragments(t, datagram, ChannelMain, 3, 64)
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
		result, complete, err := reassembler.Push(fragments[number])
		if err != nil {
			t.Fatalf("push fragment %d: %v", number, err)
		}
		if complete {
			got = result
		}
	}
	if !bytes.Equal(got, datagram) {
		t.Fatal("reassembled datagram mismatch")
	}
	stats := reassembler.Stats()
	if stats.Duplicates != len(fragments)-1 || stats.Orphans != 0 || stats.InFlight != 0 || stats.Bytes != 0 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
	if stats.Datagrams != 1 || stats.PeakBytes < len(datagram) || stats.PeakBytes > DefaultMaxBytes {
		t.Fatalf("unexpected stats: %+v", stats)
	}
}

func TestReassemblyOrphanThenFirst(t *testing.T) {
	datagram := randomBytes(rand.New(rand.NewPCG(7, 8)), 100)
	fragments := requestFragments(t, datagram, ChannelMain, 9, 64)
	if len(fragments) != 2 {
		t.Fatalf("%d fragments, want 2", len(fragments))
	}
	reassembler := newTestReassembler(t, 64)

	if _, complete, err := reassembler.Push(fragments[1]); err != nil || complete {
		t.Fatalf("orphan: complete %v error %v", complete, err)
	}
	if stats := reassembler.Stats(); stats.Orphans != 1 || stats.InFlight != 0 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
	if _, complete, err := reassembler.Push(fragments[0]); err != nil || complete {
		t.Fatalf("first: complete %v error %v", complete, err)
	}
	result, complete, err := reassembler.Push(fragments[1])
	if err != nil {
		t.Fatalf("push the last fragment: %v", err)
	}
	if !complete || !bytes.Equal(result, datagram) {
		t.Fatal("the last fragment did not complete the datagram")
	}
}

func TestReassemblyTimeout(t *testing.T) {
	clock := &reassemblyClock{now: time.Unix(0, 0)}
	reassembler, err := NewReassembler(ReassemblyConfig{MTU: 64, Timeout: 5 * time.Second, Now: clock.Now})
	if err != nil {
		t.Fatalf("reassembler: %v", err)
	}
	datagram := randomBytes(rand.New(rand.NewPCG(9, 10)), 200)
	fragments := requestFragments(t, datagram, ChannelMain, 9, 64)

	if _, complete, err := reassembler.Push(fragments[0]); err != nil || complete {
		t.Fatalf("first: complete %v error %v", complete, err)
	}
	clock.now = clock.now.Add(6 * time.Second)
	for _, fragment := range fragments[1:] {
		if _, complete, err := reassembler.Push(fragment); err != nil || complete {
			t.Fatalf("after the timeout: complete %v error %v", complete, err)
		}
	}
	stats := reassembler.Stats()
	if stats.InFlight != 0 || stats.Bytes != 0 || stats.Expired != 1 || stats.Orphans != len(fragments)-1 {
		t.Fatalf("unexpected stats: %+v", stats)
	}

	fresh, err := NewReassembler(ReassemblyConfig{MTU: 64, Timeout: 5 * time.Second, Now: clock.Now})
	if err != nil {
		t.Fatalf("reassembler: %v", err)
	}
	if _, _, err := fresh.Push(fragments[0]); err != nil {
		t.Fatalf("push: %v", err)
	}
	clock.now = clock.now.Add(time.Second)
	if dropped := fresh.Expire(); dropped != 0 {
		t.Fatalf("expired %d datagrams before the timeout", dropped)
	}
	clock.now = clock.now.Add(5 * time.Second)
	if dropped := fresh.Expire(); dropped != 1 {
		t.Fatalf("expired %d datagrams, want 1", dropped)
	}
}

func TestReassemblyEvictsOldest(t *testing.T) {
	reassembler, err := NewReassembler(ReassemblyConfig{MTU: 64, MaxDatagrams: 2})
	if err != nil {
		t.Fatalf("reassembler: %v", err)
	}
	for id := range uint32(3) {
		fragments := requestFragments(t, randomBytes(rand.New(rand.NewPCG(11, uint64(id))), 200), ChannelMain, id, 64)
		if _, _, err := reassembler.Push(fragments[0]); err != nil {
			t.Fatalf("push %d: %v", id, err)
		}
	}
	stats := reassembler.Stats()
	if stats.InFlight != 2 || stats.Evicted != 1 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
}

func TestReassemblyByteLimit(t *testing.T) {
	reassembler, err := NewReassembler(ReassemblyConfig{MTU: 64, MaxBytes: 2 * MaxDatagramSize})
	if err != nil {
		t.Fatalf("reassembler: %v", err)
	}
	for id := range uint32(3) {
		fragments := requestFragments(t, randomBytes(rand.New(rand.NewPCG(13, uint64(id))), MaxDatagramSize), ChannelMain, id, 64)
		if _, _, err := reassembler.Push(fragments[0]); err != nil {
			t.Fatalf("push %d: %v", id, err)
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
	fragments := requestFragments(t, randomBytes(rand.New(rand.NewPCG(15, 16)), 200), ChannelMain, 1, 64)
	if _, _, err := small.Push(fragments[0]); !errors.Is(err, ErrReassemblyFull) {
		t.Fatalf("datagram above the limit: %v", err)
	}
}

func TestReassemblyBoundedMemory(t *testing.T) {
	reassembler := newTestReassembler(t, MinMTU)
	for id := range uint32(100) {
		fragments := requestFragments(t, randomBytes(rand.New(rand.NewPCG(17, uint64(id))), MaxDatagramSize), ChannelMain, id, MinMTU)
		if _, _, err := reassembler.Push(fragments[0]); err != nil {
			t.Fatalf("push %d: %v", id, err)
		}
		stats := reassembler.Stats()
		if stats.InFlight > DefaultMaxDatagrams {
			t.Fatalf("push %d: %d datagrams in flight", id, stats.InFlight)
		}
		if stats.Bytes > DefaultMaxBytes || stats.PeakBytes > DefaultMaxBytes {
			t.Fatalf("push %d: %d bytes, peak %d", id, stats.Bytes, stats.PeakBytes)
		}
	}
	if stats := reassembler.Stats(); stats.InFlight != DefaultMaxDatagrams || stats.Evicted == 0 {
		t.Fatalf("unexpected stats: %+v", stats)
	}

	small, err := NewReassembler(ReassemblyConfig{MTU: 64, MaxBytes: 5000})
	if err != nil {
		t.Fatalf("reassembler: %v", err)
	}
	for id := range uint32(10) {
		fragments := requestFragments(t, randomBytes(rand.New(rand.NewPCG(19, uint64(id))), MaxDatagramSize), ChannelMain, id, 64)
		if _, _, err := small.Push(fragments[0]); err != nil {
			t.Fatalf("push %d: %v", id, err)
		}
		if stats := small.Stats(); stats.Bytes > 5000 || stats.PeakBytes > 5000 {
			t.Fatalf("push %d: %d bytes, peak %d", id, stats.Bytes, stats.PeakBytes)
		}
	}
}

func TestReassemblyRejectsInconsistent(t *testing.T) {
	datagram := randomBytes(rand.New(rand.NewPCG(21, 22)), 300)
	fragments := requestFragments(t, datagram, ChannelMain, 5, 64)
	raw, err := Split(datagram, ChannelMain, 5, 64)
	if err != nil {
		t.Fatalf("split: %v", err)
	}

	tests := map[string]func(t *testing.T, reassembler *Reassembler){
		"short fragment": func(t *testing.T, reassembler *Reassembler) {
			t.Helper()
			pushFragment(t, reassembler, fragments[0])
			trimmed := slices.Clone(raw[1])
			trimmed = trimmed[:len(trimmed)-1]
			fragment := mustParse(t, trimmed)
			if _, _, err := reassembler.Push(fragment); !errors.Is(err, ErrInconsistent) {
				t.Fatalf("short fragment: %v", err)
			}
		},
		"fragment above the count": func(t *testing.T, reassembler *Reassembler) {
			t.Helper()
			pushFragment(t, reassembler, fragments[0])
			changed := slices.Clone(raw[1])
			putUint16(changed[8:], 200)
			fragment := mustParse(t, changed)
			if _, _, err := reassembler.Push(fragment); !errors.Is(err, ErrInconsistent) {
				t.Fatalf("fragment above the count: %v", err)
			}
		},
		"last flag": func(t *testing.T, reassembler *Reassembler) {
			t.Helper()
			pushFragment(t, reassembler, fragments[0])
			changed := slices.Clone(raw[len(raw)-1])
			changed[10] &^= FlagLast
			fragment := mustParse(t, changed)
			if _, _, err := reassembler.Push(fragment); !errors.Is(err, ErrInconsistent) {
				t.Fatalf("last flag: %v", err)
			}
		},
		"channel": func(t *testing.T, reassembler *Reassembler) {
			t.Helper()
			pushFragment(t, reassembler, fragments[0])
			changed := slices.Clone(raw[1])
			changed[1] = byte(ChannelPairing)
			fragment := mustParse(t, changed)
			if _, _, err := reassembler.Push(fragment); !errors.Is(err, ErrInconsistent) {
				t.Fatalf("channel: %v", err)
			}
		},
		"duplicate first channel": func(t *testing.T, reassembler *Reassembler) {
			t.Helper()
			pushFragment(t, reassembler, fragments[0])
			changed := slices.Clone(raw[0])
			changed[1] = byte(ChannelPairing)
			fragment := mustParse(t, changed)
			if _, _, err := reassembler.Push(fragment); !errors.Is(err, ErrInconsistent) {
				t.Fatalf("duplicate first channel: %v", err)
			}
		},
		"duplicate first length": func(t *testing.T, reassembler *Reassembler) {
			t.Helper()
			pushFragment(t, reassembler, fragments[0])
			changed := slices.Clone(raw[0])
			putUint16(changed[6:], 301)
			fragment := mustParse(t, changed)
			if _, _, err := reassembler.Push(fragment); !errors.Is(err, ErrInconsistent) {
				t.Fatalf("duplicate first length: %v", err)
			}
		},
		"short first fragment": func(t *testing.T, reassembler *Reassembler) {
			t.Helper()
			changed := slices.Clone(raw[0])
			changed = changed[:len(changed)-1]
			fragment := mustParse(t, changed)
			if _, _, err := reassembler.Push(fragment); !errors.Is(err, ErrInconsistent) {
				t.Fatalf("short first fragment: %v", err)
			}
			if stats := reassembler.Stats(); stats.InFlight != 0 {
				t.Fatalf("inconsistent first fragment left state: %+v", stats)
			}
		},
	}
	for name, run := range tests {
		t.Run(name, func(t *testing.T) {
			run(t, newTestReassembler(t, 64))
		})
	}
}

func TestReassemblyRejectsInvalidFragment(t *testing.T) {
	reassembler := newTestReassembler(t, 64)
	tests := map[string]struct {
		fragment Fragment
		want     error
	}{
		"channel": {
			Fragment{Channel: Channel(9), Flags: FlagFirst | FlagLast, PacketLen: 1, Payload: []byte{1}},
			ErrChannel,
		},
		"flags": {
			Fragment{Channel: ChannelMain, Flags: FlagFirst | FlagLast | 0x80, PacketLen: 1, Payload: []byte{1}},
			ErrFlags,
		},
		"negative number": {
			Fragment{Channel: ChannelMain, Flags: FlagLast, Number: -1, Payload: []byte{1}},
			ErrFlags,
		},
		"no payload": {
			Fragment{Channel: ChannelMain, Flags: FlagFirst | FlagLast, PacketLen: 1},
			ErrShortFragment,
		},
		"length above limit": {
			Fragment{Channel: ChannelMain, Flags: FlagFirst, PacketLen: MaxDatagramSize + 1, Payload: []byte{1}},
			ErrInconsistent,
		},
		"length in later fragment": {
			Fragment{Channel: ChannelMain, Flags: FlagLast, Number: 1, PacketLen: 1, Payload: []byte{1}},
			ErrInconsistent,
		},
		"payload above length": {
			Fragment{Channel: ChannelMain, Flags: FlagFirst, PacketLen: 1, Payload: []byte{1, 2}},
			ErrInconsistent,
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if _, _, err := reassembler.Push(test.fragment); !errors.Is(err, test.want) {
				t.Fatalf("error %v, want %v", err, test.want)
			}
		})
	}
	if stats := reassembler.Stats(); stats.InFlight != 0 || stats.Bytes != 0 {
		t.Fatalf("invalid fragments left state: %+v", stats)
	}
}

func TestReassemblyInvalidFirstPreservesExisting(t *testing.T) {
	reassembler, err := NewReassembler(ReassemblyConfig{MTU: 64, MaxDatagrams: 1})
	if err != nil {
		t.Fatalf("new reassembler: %v", err)
	}
	want := randomBytes(rand.New(rand.NewPCG(31, 32)), 100)
	fragments := requestFragments(t, want, ChannelMain, 1, 64)
	pushFragment(t, reassembler, fragments[0])

	malformed := Fragment{
		Channel: ChannelMain, PacketID: 2, PacketLen: 1, Flags: FlagFirst, Payload: []byte{1},
	}
	if _, _, err := reassembler.Push(malformed); !errors.Is(err, ErrInconsistent) {
		t.Fatalf("malformed first fragment: %v", err)
	}
	if stats := reassembler.Stats(); stats.InFlight != 1 || stats.Bytes != len(want) || stats.Evicted != 0 {
		t.Fatalf("malformed first fragment changed state: %+v", stats)
	}

	var got []byte
	for _, fragment := range fragments[1:] {
		datagram, complete, err := reassembler.Push(fragment)
		if err != nil {
			t.Fatalf("complete original datagram: %v", err)
		}
		if complete {
			got = datagram
		}
	}
	if !bytes.Equal(got, want) {
		t.Fatal("the original datagram was evicted by malformed input")
	}
}

func TestReassemblyReset(t *testing.T) {
	reassembler := newTestReassembler(t, 64)
	fragments := requestFragments(t, randomBytes(rand.New(rand.NewPCG(23, 24)), 300), ChannelMain, 4, 64)
	pushFragment(t, reassembler, fragments[0])
	reset := fragments[0]
	reset.PacketLen = 1
	reset.Flags |= FlagReset
	reset.Payload = []byte{0}
	if _, complete, err := reassembler.Push(reset); err != nil || complete {
		t.Fatalf("reset: complete %v error %v", complete, err)
	}
	if stats := reassembler.Stats(); stats.InFlight != 0 || stats.Bytes != 0 || stats.Resets != 1 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
}

func TestReassemblyConfigLimits(t *testing.T) {
	tests := map[string]struct {
		cfg  ReassemblyConfig
		want error
	}{
		"small mtu": {
			ReassemblyConfig{MTU: MinMTU - 1},
			ErrMTU,
		},
		"large mtu": {
			ReassemblyConfig{MTU: MaxMTU + 1},
			ErrMTU,
		},
		"datagrams": {
			ReassemblyConfig{MTU: 64, MaxDatagrams: DefaultMaxDatagrams + 1},
			ErrReassemblyConfig,
		},
		"bytes": {
			ReassemblyConfig{MTU: 64, MaxBytes: DefaultMaxBytes + 1},
			ErrReassemblyConfig,
		},
		"timeout": {
			ReassemblyConfig{MTU: 64, Timeout: DefaultReassemblyTimeout + time.Second},
			ErrReassemblyConfig,
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := NewReassembler(test.cfg); !errors.Is(err, test.want) {
				t.Fatalf("error %v, want %v", err, test.want)
			}
		})
	}

	lowered, err := NewReassembler(ReassemblyConfig{
		MTU:          64,
		MaxDatagrams: 1,
		MaxBytes:     100,
		Timeout:      time.Second,
	})
	if err != nil {
		t.Fatalf("lowered limits: %v", err)
	}
	if lowered == nil {
		t.Fatal("no reassembler")
	}
}

// reassemblyClock is a manually advanced clock.
type reassemblyClock struct {
	now time.Time
}

// Now returns the current time of the clock.
func (c *reassemblyClock) Now() time.Time { return c.now }

// newTestReassembler returns a reassembler with the frozen limits.
func newTestReassembler(t *testing.T, mtu int) *Reassembler {
	t.Helper()
	reassembler, err := NewReassembler(ReassemblyConfig{MTU: mtu})
	if err != nil {
		t.Fatalf("reassembler: %v", err)
	}
	return reassembler
}

// pushFragment pushes a fragment that must be accepted.
func pushFragment(t *testing.T, reassembler *Reassembler, fragment Fragment) {
	t.Helper()
	if _, _, err := reassembler.Push(fragment); err != nil {
		t.Fatalf("push: %v", err)
	}
}

// mustParse parses a fragment of a 64-byte ATT payload that must be valid.
func mustParse(t *testing.T, raw []byte) Fragment {
	t.Helper()
	fragment, err := Parse(raw, 64)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	return fragment
}

// putUint16 stores a big-endian value in b.
func putUint16(b []byte, value int) {
	b[0] = byte(value >> 8)
	b[1] = byte(value)
}
