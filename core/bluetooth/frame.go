//go:build !btspike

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
	// largest QUIC packet of the transport.
	MaxDatagramSize = 1452

	// MinMTU is the smallest ATT payload the format works with.
	MinMTU = 20
	// MaxMTU is the largest ATT payload the format accepts. A backend with a
	// larger negotiated payload uses MaxMTU.
	MaxMTU = 512

	// HeaderSize is the header of every fragment: version, channel, packet id,
	// packet length, fragment number and flags. The packet length is zero in
	// every fragment except the first one.
	HeaderSize = 1 + 1 + 4 + 2 + 2 + 1

	// MaxFragmentBatchBytes bounds the fragment bytes of one datagram, headers
	// included, when the link uses MinMTU.
	MaxFragmentBatchBytes = MaxDatagramSize + (MaxDatagramSize+MinMTU-HeaderSize-1)/(MinMTU-HeaderSize)*HeaderSize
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

// Control message types of the control characteristic.
const (
	// ControlMTUReport reports the ATT payload of the sender in a 16-bit big
	// endian value, so a peripheral that never receives an MTU notification
	// learns the central payload.
	ControlMTUReport = 0x04

	// ControlMTUReportSize is the size of a control MTU report: the message
	// type byte and the payload value.
	ControlMTUReportSize = 3
)

// Errors reported by the fragment format.
var (
	// ErrMTU reports an ATT payload size outside the supported range.
	ErrMTU = errors.New("bluetooth: unsupported mtu")
	// ErrDatagramTooLarge reports a datagram above MaxDatagramSize.
	ErrDatagramTooLarge = errors.New("bluetooth: datagram too large")
	// ErrEmptyDatagram reports a datagram without content.
	ErrEmptyDatagram = errors.New("bluetooth: empty datagram")
	// ErrFragmentTooLarge reports a fragment above the ATT payload size.
	ErrFragmentTooLarge = errors.New("bluetooth: fragment too large")
	// ErrShortFragment reports a fragment below HeaderSize or without payload.
	ErrShortFragment = errors.New("bluetooth: short fragment")
	// ErrVersion reports an unknown format version.
	ErrVersion = errors.New("bluetooth: unsupported version")
	// ErrFlags reports unknown flag bits or flags that disagree with the
	// fragment number.
	ErrFlags = errors.New("bluetooth: invalid fragment flags")
	// ErrChannel reports an unknown logical channel.
	ErrChannel = errors.New("bluetooth: unknown channel")
	// ErrInconsistent reports a fragment that does not fit its datagram.
	ErrInconsistent = errors.New("bluetooth: inconsistent fragment")
	// ErrControl reports a malformed control message.
	ErrControl = errors.New("bluetooth: invalid control message")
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
	// Payload is the part of the datagram carried by the fragment. It aliases
	// the buffer passed to Parse and must not be modified or retained.
	Payload []byte
}

// First reports whether the fragment starts a datagram.
func (f Fragment) First() bool { return f.Flags&FlagFirst != 0 }

// Last reports whether the fragment ends a datagram.
func (f Fragment) Last() bool { return f.Flags&FlagLast != 0 }

// validate reports whether the fields of f form a canonical fragment. It
// checks every field that does not depend on the link MTU.
func (f Fragment) validate() error {
	if !f.Channel.valid() {
		return fmt.Errorf("%w: %d", ErrChannel, f.Channel)
	}
	if f.Flags&^uint8(flagMask) != 0 {
		return fmt.Errorf("%w: 0x%02x", ErrFlags, f.Flags)
	}
	if f.Number < 0 {
		return fmt.Errorf("%w: negative fragment number %d", ErrFlags, f.Number)
	}
	switch {
	case f.First() && f.Number != 0:
		return fmt.Errorf("%w: first fragment has number %d", ErrFlags, f.Number)
	case !f.First() && f.Number == 0:
		return fmt.Errorf("%w: fragment 0 without the first flag", ErrFlags)
	case f.First() && (f.PacketLen < 1 || f.PacketLen > MaxDatagramSize):
		return fmt.Errorf("%w: datagram length %d", ErrInconsistent, f.PacketLen)
	case !f.First() && f.PacketLen != 0:
		return fmt.Errorf("%w: datagram length in a later fragment", ErrInconsistent)
	case len(f.Payload) == 0:
		return fmt.Errorf("%w: no payload", ErrShortFragment)
	case f.First() && len(f.Payload) > f.PacketLen:
		return fmt.Errorf("%w: fragment 0 carries %d of %d bytes", ErrInconsistent, len(f.Payload), f.PacketLen)
	case f.First() && f.Last() && len(f.Payload) != f.PacketLen:
		return fmt.Errorf("%w: single fragment carries %d of %d bytes", ErrInconsistent, len(f.Payload), f.PacketLen)
	}
	return nil
}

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

// Parse reads one fragment of at most mtu bytes. The payload aliases raw.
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
		return Fragment{}, fmt.Errorf("%w: fragment version %d", ErrVersion, raw[0])
	}
	f := Fragment{
		Channel:   Channel(raw[1]),
		PacketID:  binary.BigEndian.Uint32(raw[2:]),
		PacketLen: int(binary.BigEndian.Uint16(raw[6:])),
		Number:    int(binary.BigEndian.Uint16(raw[8:])),
		Flags:     raw[10],
		Payload:   raw[HeaderSize:],
	}
	if err := f.validate(); err != nil {
		return Fragment{}, err
	}
	return f, nil
}

// EncodeMTUReport returns the control message that reports an ATT payload.
func EncodeMTUReport(payload int) ([]byte, error) {
	if err := checkMTU(payload); err != nil {
		return nil, err
	}
	raw := make([]byte, ControlMTUReportSize)
	raw[0] = ControlMTUReport
	binary.BigEndian.PutUint16(raw[1:], uint16(payload))
	return raw, nil
}

// DecodeMTUReport reads the ATT payload of a control MTU report.
func DecodeMTUReport(raw []byte) (int, error) {
	if len(raw) != ControlMTUReportSize {
		return 0, fmt.Errorf("%w: %d bytes", ErrControl, len(raw))
	}
	if raw[0] != ControlMTUReport {
		return 0, fmt.Errorf("%w: message type 0x%02x", ErrControl, raw[0])
	}
	payload := int(binary.BigEndian.Uint16(raw[1:]))
	if err := checkMTU(payload); err != nil {
		return 0, err
	}
	return payload, nil
}

// checkMTU validates an ATT payload size.
func checkMTU(mtu int) error {
	if mtu < MinMTU || mtu > MaxMTU {
		return fmt.Errorf("%w: %d bytes", ErrMTU, mtu)
	}
	return nil
}
