//go:build btspike

package bluetooth

import (
	"bytes"
	"fmt"
	"sync"
	"time"
)

// Default limits of the reassembler.
const (
	// DefaultMaxDatagrams is the number of datagrams that may be incomplete at
	// once on one link.
	DefaultMaxDatagrams = 8
	// DefaultMaxBytes is the payload memory of the incomplete datagrams of one
	// link.
	DefaultMaxBytes = 64 * 1024
	// DefaultReassemblyTimeout drops a datagram that stays incomplete for this
	// long.
	DefaultReassemblyTimeout = 10 * time.Second
)

// ReassemblyConfig bounds the incomplete datagrams of one link.
type ReassemblyConfig struct {
	// MTU is the ATT payload size of the link.
	MTU int
	// MaxDatagrams is the number of datagrams that may be incomplete at once.
	// A zero value keeps the package default.
	MaxDatagrams int
	// MaxBytes is the payload memory of the incomplete datagrams. A zero value
	// keeps the package default.
	MaxBytes int
	// Timeout drops a datagram that stays incomplete for this long. A zero
	// value keeps the package default.
	Timeout time.Duration
	// Now reads the clock of the link. A nil value reads the wall clock.
	Now func() time.Time
}

// ReassemblyStats reports the work and the peaks of a reassembler.
type ReassemblyStats struct {
	// InFlight is the number of datagrams that are incomplete now.
	InFlight int
	// Bytes is the payload memory of the incomplete datagrams now.
	Bytes int
	// PeakBytes is the largest payload memory of incomplete datagrams.
	PeakBytes int
	// Datagrams is the number of reassembled datagrams.
	Datagrams int
	// Duplicates is the number of fragments of a datagram that arrived twice.
	Duplicates int
	// Evicted is the number of datagrams dropped for a newer one.
	Evicted int
	// Expired is the number of datagrams dropped by the timeout.
	Expired int
	// Orphans is the number of fragments without a first fragment.
	Orphans int
	// Resets is the number of partial datagrams dropped by a reset flag.
	Resets int
}

// Reassembler collects fragments into datagrams under fixed limits. An
// incomplete datagram that would exceed the limits is evicted oldest first,
// because the sender retransmits it; a fragment that disagrees with its
// datagram is a protocol error.
type Reassembler struct {
	cfg ReassemblyConfig

	mu      sync.Mutex
	entries map[uint32]*reassembly
	bytes   int
	seq     uint64
	stats   ReassemblyStats
}

// reassembly is one incomplete datagram.
type reassembly struct {
	channel    Channel
	packetLen  int
	total      int
	maxPayload int
	fragments  [][]byte
	received   int
	started    time.Time
	seq        uint64
}

// NewReassembler returns a reassembler for a link of the given ATT payload
// size.
func NewReassembler(cfg ReassemblyConfig) (*Reassembler, error) {
	if err := checkMTU(cfg.MTU); err != nil {
		return nil, err
	}
	if cfg.MaxDatagrams <= 0 {
		cfg.MaxDatagrams = DefaultMaxDatagrams
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = DefaultMaxBytes
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultReassemblyTimeout
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Reassembler{cfg: cfg, entries: make(map[uint32]*reassembly)}, nil
}

// Push adds one fragment. It returns the datagram when the fragment completes
// it, and reports false while the datagram is incomplete. A duplicate fragment
// is ignored.
func (r *Reassembler) Push(f Fragment) ([]byte, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.expireLocked()

	if f.Flags&FlagReset != 0 {
		r.dropLocked(f.PacketID, &r.stats.Resets)
		return nil, false, nil
	}

	if f.First() {
		if entry := r.entries[f.PacketID]; entry != nil {
			// A repeated first fragment is a duplicate; a different channel or
			// length is a protocol error.
			if entry.channel != f.Channel {
				return nil, false, fmt.Errorf("%w: channel %d of %d", ErrInconsistent, f.Channel, entry.channel)
			}
			if entry.packetLen != f.PacketLen {
				return nil, false, fmt.Errorf("%w: datagram length %d of %d", ErrInconsistent, f.PacketLen, entry.packetLen)
			}
			r.stats.Duplicates++
			return nil, false, nil
		}
		if f.PacketLen > r.cfg.MaxBytes {
			return nil, false, fmt.Errorf("%w: datagram of %d bytes", ErrReassemblyFull, f.PacketLen)
		}
		if err := r.makeRoomLocked(f.PacketLen); err != nil {
			return nil, false, err
		}
		total := (f.PacketLen + r.payloadLen() - 1) / r.payloadLen()
		r.seq++
		r.entries[f.PacketID] = &reassembly{
			channel:    f.Channel,
			packetLen:  f.PacketLen,
			total:      total,
			maxPayload: r.payloadLen(),
			fragments:  make([][]byte, total),
			started:    r.cfg.Now(),
			seq:        r.seq,
		}
		r.bytes += f.PacketLen
		r.stats.PeakBytes = max(r.stats.PeakBytes, r.bytes)
	}

	entry := r.entries[f.PacketID]
	if entry == nil {
		r.stats.Orphans++
		return nil, false, nil
	}
	if entry.channel != f.Channel {
		return nil, false, fmt.Errorf("%w: channel %d of %d", ErrInconsistent, f.Channel, entry.channel)
	}
	if f.Number >= entry.total {
		return nil, false, fmt.Errorf("%w: fragment %d of %d", ErrInconsistent, f.Number, entry.total)
	}
	if entry.fragments[f.Number] != nil {
		r.stats.Duplicates++
		return nil, false, nil
	}
	if want := entry.payloadLen(f.Number); len(f.Payload) != want {
		return nil, false, fmt.Errorf("%w: fragment %d has %d bytes, want %d", ErrInconsistent, f.Number, len(f.Payload), want)
	}
	if f.Last() != (f.Number == entry.total-1) {
		return nil, false, fmt.Errorf("%w: last flag of fragment %d", ErrInconsistent, f.Number)
	}

	entry.fragments[f.Number] = bytes.Clone(f.Payload)
	entry.received++
	if entry.received < entry.total {
		return nil, false, nil
	}

	datagram := make([]byte, 0, entry.packetLen)
	for _, part := range entry.fragments {
		datagram = append(datagram, part...)
	}
	delete(r.entries, f.PacketID)
	r.bytes -= entry.packetLen
	r.stats.Datagrams++
	return datagram, true, nil
}

// Stats returns a snapshot of the reassembler.
func (r *Reassembler) Stats() ReassemblyStats {
	r.mu.Lock()
	defer r.mu.Unlock()
	stats := r.stats
	stats.InFlight = len(r.entries)
	stats.Bytes = r.bytes
	return stats
}

// Reset drops every incomplete datagram.
func (r *Reassembler) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = make(map[uint32]*reassembly)
	r.bytes = 0
}

// Expire drops the datagrams that stayed incomplete for longer than the
// timeout and returns how many it dropped.
func (r *Reassembler) Expire() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.expireLocked()
}

// payloadLen returns the payload of a full fragment.
func (r *Reassembler) payloadLen() int { return r.cfg.MTU - HeaderSize }

// payloadLen returns the payload that fragment number must carry.
func (e *reassembly) payloadLen(number int) int {
	if number < e.total-1 {
		return e.maxPayload
	}
	return e.packetLen - (e.total-1)*e.maxPayload
}

// expireLocked drops the expired datagrams.
func (r *Reassembler) expireLocked() int {
	now := r.cfg.Now()
	dropped := 0
	for id, entry := range r.entries {
		if now.Sub(entry.started) < r.cfg.Timeout {
			continue
		}
		delete(r.entries, id)
		r.bytes -= entry.packetLen
		r.stats.Expired++
		dropped++
	}
	return dropped
}

// makeRoomLocked evicts incomplete datagrams until size bytes fit the limits.
func (r *Reassembler) makeRoomLocked(size int) error {
	for len(r.entries) >= r.cfg.MaxDatagrams || r.bytes+size > r.cfg.MaxBytes {
		if !r.evictOldestLocked() {
			return fmt.Errorf("%w: no room for %d bytes", ErrReassemblyFull, size)
		}
	}
	return nil
}

// evictOldestLocked drops the oldest incomplete datagram.
func (r *Reassembler) evictOldestLocked() bool {
	var oldest *reassembly
	for _, entry := range r.entries {
		if oldest == nil || entry.seq < oldest.seq {
			oldest = entry
		}
	}
	if oldest == nil {
		return false
	}
	for id, entry := range r.entries {
		if entry == oldest {
			delete(r.entries, id)
			break
		}
	}
	r.bytes -= oldest.packetLen
	r.stats.Evicted++
	return true
}

// dropLocked drops the incomplete datagram of id and counts it in counter.
func (r *Reassembler) dropLocked(id uint32, counter *int) {
	entry := r.entries[id]
	if entry == nil {
		return
	}
	delete(r.entries, id)
	r.bytes -= entry.packetLen
	*counter++
}
