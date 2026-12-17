//go:build !btspike

package bluetooth

import (
	"encoding/binary"
	"errors"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/lebe-dev/unison/core/transport"
)

// fragmentMTUs is the ATT payload matrix of the plan.
var fragmentMTUs = []int{20, 64, 182, 244, 512}

// datagramSizes covers the payload sizes of the plan and the limits.
var datagramSizes = []int{1, 20, 64, 182, 244, 512, MaxDatagramSize}

func TestFrameFrozenParameters(t *testing.T) {
	if Version != 1 {
		t.Fatalf("fragment version %d", Version)
	}
	if HeaderSize != 11 {
		t.Fatalf("header %d bytes", HeaderSize)
	}
	if MaxDatagramSize != 1452 {
		t.Fatalf("datagram limit %d", MaxDatagramSize)
	}
	if MinMTU != 20 || MaxMTU != 512 {
		t.Fatalf("mtu range %d..%d", MinMTU, MaxMTU)
	}
	if ControlMTUReport != 0x04 {
		t.Fatalf("mtu report type 0x%02x", ControlMTUReport)
	}
	if ControlMTUReportSize != 3 {
		t.Fatalf("mtu report size %d", ControlMTUReportSize)
	}
	if FlagFirst != 1 || FlagLast != 2 || FlagReset != 4 {
		t.Fatalf("fragment flags %d %d %d", FlagFirst, FlagLast, FlagReset)
	}
	if ChannelMain != 1 || ChannelPairing != 2 {
		t.Fatalf("channels %d %d", ChannelMain, ChannelPairing)
	}
}

func TestFrameLimitsMatchTransport(t *testing.T) {
	if MaxDatagramSize != transport.MaxPacketSize {
		t.Fatalf("datagram limit %d, transport maximum %d", MaxDatagramSize, transport.MaxPacketSize)
	}
	if transport.MinPacketSize > MaxDatagramSize {
		t.Fatalf("transport minimum %d above the datagram limit %d", transport.MinPacketSize, MaxDatagramSize)
	}
}

func TestFragmentHeaderLayout(t *testing.T) {
	fragments, err := Split([]byte("abc"), ChannelPairing, 0x01020304, 20)
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	if len(fragments) != 1 {
		t.Fatalf("%d fragments", len(fragments))
	}
	raw := fragments[0]
	if len(raw) != HeaderSize+3 {
		t.Fatalf("%d bytes", len(raw))
	}
	if raw[0] != Version || raw[1] != byte(ChannelPairing) {
		t.Fatalf("version %d channel %d", raw[0], raw[1])
	}
	if id := binary.BigEndian.Uint32(raw[2:]); id != 0x01020304 {
		t.Fatalf("packet id %#x", id)
	}
	if length := binary.BigEndian.Uint16(raw[6:]); length != 3 {
		t.Fatalf("packet length %d", length)
	}
	if number := binary.BigEndian.Uint16(raw[8:]); number != 0 {
		t.Fatalf("fragment number %d", number)
	}
	if raw[10] != FlagFirst|FlagLast {
		t.Fatalf("flags 0x%02x", raw[10])
	}
}

func TestSplitParseRoundTrip(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for _, mtu := range fragmentMTUs {
		for _, size := range datagramSizes {
			datagram := randomBytes(rng, size)
			fragments, err := Split(datagram, ChannelMain, 42, mtu)
			if err != nil {
				t.Fatalf("mtu %d size %d: split: %v", mtu, size, err)
			}
			payloadLen := mtu - HeaderSize
			if want := (size + payloadLen - 1) / payloadLen; len(fragments) != want {
				t.Fatalf("mtu %d size %d: %d fragments, want %d", mtu, size, len(fragments), want)
			}
			batch := 0
			for number, raw := range fragments {
				batch += len(raw)
				if len(raw) > mtu {
					t.Fatalf("mtu %d size %d: fragment %d has %d bytes", mtu, size, number, len(raw))
				}
				fragment, err := Parse(raw, mtu)
				if err != nil {
					t.Fatalf("mtu %d size %d: parse fragment %d: %v", mtu, size, number, err)
				}
				if fragment.Channel != ChannelMain || fragment.PacketID != 42 || fragment.Number != number {
					t.Fatalf("mtu %d size %d: fragment %d: %+v", mtu, size, number, fragment)
				}
				if fragment.First() != (number == 0) || fragment.Last() != (number == len(fragments)-1) {
					t.Fatalf("mtu %d size %d: fragment %d: flags 0x%02x", mtu, size, number, fragment.Flags)
				}
				if number == 0 {
					if fragment.PacketLen != size {
						t.Fatalf("mtu %d size %d: packet length %d", mtu, size, fragment.PacketLen)
					}
				} else if fragment.PacketLen != 0 {
					t.Fatalf("mtu %d size %d: later fragment %d carries a length", mtu, size, number)
				}
				if number < len(fragments)-1 && len(fragment.Payload) != payloadLen {
					t.Fatalf("mtu %d size %d: fragment %d has %d bytes", mtu, size, number, len(fragment.Payload))
				}
			}
			if batch > MaxFragmentBatchBytes {
				t.Fatalf("mtu %d size %d: batch of %d bytes above %d", mtu, size, batch, MaxFragmentBatchBytes)
			}
		}
	}
}

func TestSplitRejectsInvalidInput(t *testing.T) {
	tests := map[string]struct {
		datagram []byte
		channel  Channel
		mtu      int
		want     error
	}{
		"empty":        {nil, ChannelMain, 64, ErrEmptyDatagram},
		"too large":    {make([]byte, MaxDatagramSize+1), ChannelMain, 64, ErrDatagramTooLarge},
		"channel":      {[]byte{1}, Channel(9), 64, ErrChannel},
		"small mtu":    {[]byte{1}, ChannelMain, MinMTU - 1, ErrMTU},
		"large mtu":    {[]byte{1}, ChannelMain, MaxMTU + 1, ErrMTU},
		"zero mtu":     {[]byte{1}, ChannelMain, 0, ErrMTU},
		"pairing ok":   {[]byte{1}, ChannelPairing, MinMTU, nil},
		"max datagram": {make([]byte, MaxDatagramSize), ChannelMain, MinMTU, nil},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := Split(test.datagram, test.channel, 1, test.mtu)
			if test.want == nil {
				if err != nil {
					t.Fatalf("split: %v", err)
				}
				return
			}
			if !errors.Is(err, test.want) {
				t.Fatalf("error %v, want %v", err, test.want)
			}
		})
	}
}

func TestParseRejectsMalformed(t *testing.T) {
	fragments, err := Split(randomBytes(rand.New(rand.NewPCG(3, 4)), 100), ChannelPairing, 1, 64)
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	first := slices.Clone(fragments[0])
	second := slices.Clone(fragments[1])

	version := slices.Clone(first)
	version[0] = Version + 1
	channel := slices.Clone(first)
	channel[1] = 9
	unknownFlag := slices.Clone(first)
	unknownFlag[10] |= 0x80
	zeroNumber := slices.Clone(second)
	binary.BigEndian.PutUint16(zeroNumber[8:], 0)
	lengthLater := slices.Clone(second)
	binary.BigEndian.PutUint16(lengthLater[6:], 10)
	zeroLength := slices.Clone(first)
	binary.BigEndian.PutUint16(zeroLength[6:], 0)
	hugeLength := slices.Clone(first)
	binary.BigEndian.PutUint16(hugeLength[6:], MaxDatagramSize+1)

	tests := map[string]struct {
		raw  []byte
		want error
	}{
		"short":                 {first[:HeaderSize-1], ErrShortFragment},
		"empty":                 {nil, ErrShortFragment},
		"version":               {version, ErrVersion},
		"channel":               {channel, ErrChannel},
		"unknown flag":          {unknownFlag, ErrFlags},
		"fragment zero":         {zeroNumber, ErrFlags},
		"length in later":       {lengthLater, ErrInconsistent},
		"zero length":           {zeroLength, ErrInconsistent},
		"length above limit":    {hugeLength, ErrInconsistent},
		"no payload":            {first[:HeaderSize], ErrShortFragment},
		"above the mtu":         {append(slices.Clone(first), 1), ErrFragmentTooLarge},
		"payload above length":  {rawFragment(5, 0, FlagFirst, 10), ErrInconsistent},
		"short single fragment": {rawFragment(10, 0, FlagFirst|FlagLast, 5), ErrInconsistent},
		"first number":          {rawFragment(10, 3, FlagFirst, 10), ErrFlags},
		"no first flag":         {rawFragment(0, 0, FlagLast, 10), ErrFlags},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse(test.raw, 64); !errors.Is(err, test.want) {
				t.Fatalf("error %v, want %v", err, test.want)
			}
		})
	}
	for _, mtu := range []int{MinMTU - 1, MaxMTU + 1} {
		t.Run("mtu", func(t *testing.T) {
			if _, err := Parse(first, mtu); !errors.Is(err, ErrMTU) {
				t.Fatalf("error %v, want %v", err, ErrMTU)
			}
		})
	}
}

func TestParseAliasesPayload(t *testing.T) {
	raw, err := Split([]byte{1, 2, 3}, ChannelMain, 1, 20)
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	fragment, err := Parse(raw[0], 20)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	raw[0][HeaderSize] = 9
	if fragment.Payload[0] != 9 {
		t.Fatal("the payload does not alias the input buffer")
	}
}

func TestMTUReport(t *testing.T) {
	for _, mtu := range []int{MinMTU, 64, 182, 244, MaxMTU} {
		raw, err := EncodeMTUReport(mtu)
		if err != nil {
			t.Fatalf("mtu %d: encode: %v", mtu, err)
		}
		if len(raw) != ControlMTUReportSize || raw[0] != ControlMTUReport {
			t.Fatalf("mtu %d: raw %x", mtu, raw)
		}
		got, err := DecodeMTUReport(raw)
		if err != nil {
			t.Fatalf("mtu %d: decode: %v", mtu, err)
		}
		if got != mtu {
			t.Fatalf("mtu %d: got %d", mtu, got)
		}
	}

	if _, err := EncodeMTUReport(MinMTU - 1); !errors.Is(err, ErrMTU) {
		t.Fatalf("encode below the range: %v", err)
	}
	if _, err := EncodeMTUReport(MaxMTU + 1); !errors.Is(err, ErrMTU) {
		t.Fatalf("encode above the range: %v", err)
	}

	valid, err := EncodeMTUReport(64)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	short := valid[:ControlMTUReportSize-1]
	extra := append(slices.Clone(valid), 0)
	wrongType := slices.Clone(valid)
	wrongType[0] = 0x05
	belowRange := slices.Clone(valid)
	binary.BigEndian.PutUint16(belowRange[1:], MinMTU-1)
	aboveRange := slices.Clone(valid)
	binary.BigEndian.PutUint16(aboveRange[1:], MaxMTU+1)

	tests := map[string]struct {
		raw  []byte
		want error
	}{
		"short":       {short, ErrControl},
		"extra":       {extra, ErrControl},
		"wrong type":  {wrongType, ErrControl},
		"below range": {belowRange, ErrMTU},
		"above range": {aboveRange, ErrMTU},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := DecodeMTUReport(test.raw); !errors.Is(err, test.want) {
				t.Fatalf("error %v, want %v", err, test.want)
			}
		})
	}
}

// rawFragment builds an unframed fragment for the malformed cases.
func rawFragment(packetLen int, number int, flags uint8, payload int) []byte {
	raw := make([]byte, HeaderSize+payload)
	raw[0] = Version
	raw[1] = byte(ChannelMain)
	binary.BigEndian.PutUint32(raw[2:], 1)
	binary.BigEndian.PutUint16(raw[6:], uint16(packetLen))
	binary.BigEndian.PutUint16(raw[8:], uint16(number))
	raw[10] = flags
	return raw
}

// randomBytes returns n deterministic pseudo-random bytes.
func randomBytes(rng *rand.Rand, n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(rng.Uint32())
	}
	return b
}

// requestFragments splits a datagram and parses every fragment.
func requestFragments(t *testing.T, datagram []byte, channel Channel, id uint32, mtu int) []Fragment {
	t.Helper()
	raw, err := Split(datagram, channel, id, mtu)
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	fragments := make([]Fragment, len(raw))
	for i, fragment := range raw {
		parsed, err := Parse(fragment, mtu)
		if err != nil {
			t.Fatalf("parse fragment %d: %v", i, err)
		}
		fragments[i] = parsed
	}
	return fragments
}
