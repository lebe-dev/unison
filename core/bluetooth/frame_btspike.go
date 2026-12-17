//go:build btspike

// Package bluetooth carries QUIC datagrams over BLE fragments.
//
// The code behind the btspike tag is the shared part of the Bluetooth
// technology spike: the fragment format, a bounded reassembler and a
// net.PacketConn over a link of fragments. A platform spike provides the link.
package bluetooth

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// Fragment format constants.
const (
	// Version is the fragment format version.
	Version = 1

	// MaxDatagramSize is the largest datagram a link carries. It equals the
	// largest QUIC packet of core/transport.
	MaxDatagramSize = 1452

	// MinMTU is the smallest ATT payload the format works with.
	MinMTU = 20
	// MaxMTU is the largest ATT payload of the spike matrix.
	MaxMTU = 512

	// MaxFragmentBatchBytes bounds the fragment bytes of one datagram, headers
	// included.
	MaxFragmentBatchBytes = MaxDatagramSize + (MaxDatagramSize+MinMTU-HeaderSize-1)/(MinMTU-HeaderSize)*HeaderSize

	// HeaderSize is the header of every fragment: version, channel, packet id,
	// packet length, fragment number and flags. The packet length is zero in
	// every fragment except the first one.
	HeaderSize = 1 + 1 + 4 + 2 + 2 + 1
)

// Fragment flags.
const (
	// FlagFirst marks the first fragment of a datagram. It carries the length
	// of the datagram.
	FlagFirst = 1 << 0
	// FlagLast marks the last fragment of a datagram.
	FlagLast = 1 << 1
	// FlagReset drops the partial reassembly of the packet id.
	FlagReset = 1 << 2

	flagMask = FlagFirst | FlagLast | FlagReset
)

// Errors reported by the fragment format and the link.
var (
	// ErrMTU reports an ATT payload size outside the supported range.
	ErrMTU = errors.New("bluetooth: unsupported mtu")
	// ErrDatagramTooLarge reports a datagram above MaxDatagramSize.
	ErrDatagramTooLarge = errors.New("bluetooth: datagram too large")
	// ErrEmptyDatagram reports a datagram without content.
	ErrEmptyDatagram = errors.New("bluetooth: empty datagram")
	// ErrFragmentTooLarge reports a fragment above the ATT payload size.
	ErrFragmentTooLarge = errors.New("bluetooth: fragment too large")
	// ErrShortFragment reports a fragment below HeaderSize.
	ErrShortFragment = errors.New("bluetooth: short fragment")
	// ErrVersion reports an unknown fragment format version.
	ErrVersion = errors.New("bluetooth: unsupported fragment version")
	// ErrFlags reports unknown flag bits or flags that disagree with the
	// fragment number.
	ErrFlags = errors.New("bluetooth: invalid fragment flags")
	// ErrChannel reports an unknown logical channel.
	ErrChannel = errors.New("bluetooth: unknown channel")
	// ErrInconsistent reports a fragment that does not fit its datagram.
	ErrInconsistent = errors.New("bluetooth: inconsistent fragment")
	// ErrReassemblyFull reports a datagram that cannot fit the reassembly
	// limits at all.
	ErrReassemblyFull = errors.New("bluetooth: reassembly limit exceeded")
	// ErrClosed reports a link that is closed.
	ErrClosed = errors.New("bluetooth: link closed")
	// ErrQueueFull reports a link queue that cannot accept a fragment. The
	// caller backs off instead of buffering without a bound.
	ErrQueueFull = errors.New("bluetooth: link queue full")
)

// Channel is the logical packet channel of one link.
type Channel uint8

// Logical channels of a link.
const (
	// ChannelMain carries the traffic of trusted peers.
	ChannelMain Channel = 1
	// ChannelPairing carries the traffic of the pairing listener.
	ChannelPairing Channel = 2
)

// valid reports whether c is a known channel.
func (c Channel) valid() bool {
	return c == ChannelMain || c == ChannelPairing
}

// Fragment is one parsed fragment of a datagram.
type Fragment struct {
	// Channel is the logical channel of the fragment.
	Channel Channel
	// PacketID identifies the datagram of the fragment.
	PacketID uint32
	// PacketLen is the length of the datagram in the first fragment and zero in
	// the others.
	PacketLen int
	// Number is the position of the fragment in its datagram.
	Number int
	// Flags holds the Flag values of the fragment.
	Flags uint8
	// Payload is the part of the datagram carried by the fragment.
	Payload []byte
}

// First reports whether the fragment starts a datagram.
func (f Fragment) First() bool { return f.Flags&FlagFirst != 0 }

// Last reports whether the fragment ends a datagram.
func (f Fragment) Last() bool { return f.Flags&FlagLast != 0 }

// Split cuts a datagram into fragments of at most mtu bytes.
func Split(datagram []byte, channel Channel, packetID uint32, mtu int) ([][]byte, error) {
	if err := checkMTU(mtu); err != nil {
		return nil, err
	}
	if !channel.valid() {
		return nil, fmt.Errorf("%w: %d", ErrChannel, channel)
	}
	switch {
	case len(datagram) == 0:
		return nil, ErrEmptyDatagram
	case len(datagram) > MaxDatagramSize:
		return nil, fmt.Errorf("%w: %d bytes", ErrDatagramTooLarge, len(datagram))
	}

	payloadLen := mtu - HeaderSize
	count := (len(datagram) + payloadLen - 1) / payloadLen
	fragments := make([][]byte, 0, count)
	for off, number := 0, 0; off < len(datagram); number++ {
		n := min(len(datagram)-off, payloadLen)
		fragment := make([]byte, HeaderSize+n)
		fragment[0] = Version
		fragment[1] = byte(channel)
		binary.BigEndian.PutUint32(fragment[2:], packetID)
		if number == 0 {
			binary.BigEndian.PutUint16(fragment[6:], uint16(len(datagram)))
		}
		binary.BigEndian.PutUint16(fragment[8:], uint16(number))
		var flags uint8
		if number == 0 {
			flags |= FlagFirst
		}
		if off+n == len(datagram) {
			flags |= FlagLast
		}
		fragment[10] = flags
		copy(fragment[HeaderSize:], datagram[off:off+n])
		fragments = append(fragments, fragment)
		off += n
	}
	return fragments, nil
}

// Parse reads one fragment of at most mtu bytes.
func Parse(raw []byte, mtu int) (Fragment, error) {
	if err := checkMTU(mtu); err != nil {
		return Fragment{}, err
	}
	if len(raw) > mtu {
		return Fragment{}, fmt.Errorf("%w: %d > %d", ErrFragmentTooLarge, len(raw), mtu)
	}
	if len(raw) < HeaderSize {
		return Fragment{}, fmt.Errorf("%w: %d bytes", ErrShortFragment, len(raw))
	}
	if raw[0] != Version {
		return Fragment{}, fmt.Errorf("%w: %d", ErrVersion, raw[0])
	}
	f := Fragment{
		Channel:   Channel(raw[1]),
		PacketID:  binary.BigEndian.Uint32(raw[2:]),
		PacketLen: int(binary.BigEndian.Uint16(raw[6:])),
		Number:    int(binary.BigEndian.Uint16(raw[8:])),
		Flags:     raw[10],
		Payload:   raw[HeaderSize:],
	}
	if !f.Channel.valid() {
		return Fragment{}, fmt.Errorf("%w: %d", ErrChannel, f.Channel)
	}
	if f.Flags&^uint8(flagMask) != 0 {
		return Fragment{}, fmt.Errorf("%w: 0x%02x", ErrFlags, f.Flags)
	}
	switch {
	case f.First() && f.Number != 0:
		return Fragment{}, fmt.Errorf("%w: first fragment has number %d", ErrFlags, f.Number)
	case !f.First() && f.Number == 0:
		return Fragment{}, fmt.Errorf("%w: fragment 0 without the first flag", ErrFlags)
	case f.First() && (f.PacketLen < 1 || f.PacketLen > MaxDatagramSize):
		return Fragment{}, fmt.Errorf("%w: datagram length %d", ErrFlags, f.PacketLen)
	case !f.First() && f.PacketLen != 0:
		return Fragment{}, fmt.Errorf("%w: datagram length in a later fragment", ErrFlags)
	case len(f.Payload) == 0:
		return Fragment{}, fmt.Errorf("%w: no payload", ErrShortFragment)
	}
	return f, nil
}

// checkMTU validates an ATT payload size.
func checkMTU(mtu int) error {
	if mtu < MinMTU || mtu > MaxMTU {
		return fmt.Errorf("%w: %d bytes", ErrMTU, mtu)
	}
	return nil
}
