//go:build !btspike

package bluetooth

import (
	"bytes"
	"math/rand/v2"
	"testing"
)

func FuzzDecodeMetadata(f *testing.F) {
	locator := testLocator(0x20)
	seeds := []Metadata{
		{},
		{Flags: MetadataFlagMain, MainTags: []Tag{testTag(0)}},
		{Flags: MetadataFlagFriends, FriendTags: maxTestTags()},
		{Flags: MetadataFlagPairing, PairingLocator: &locator},
		{
			Flags:          MetadataFlagMain | MetadataFlagFriends | MetadataFlagPairing,
			MainTags:       []Tag{testTag(0), testTag(8), testTag(16)},
			FriendTags:     []Tag{testTag(0x40)},
			PairingLocator: &locator,
		},
		{Flags: 0x80 | MetadataFlagMain, MainTags: []Tag{testTag(0)}},
	}
	for _, seed := range seeds {
		raw, err := EncodeMetadata(seed)
		if err != nil {
			f.Fatalf("seed: %v", err)
		}
		f.Add(raw)
	}
	f.Add([]byte{MetadataVersion, MetadataFlagMain, 0, 0})
	f.Add([]byte{MetadataVersion + 1, 0, 0, 0})
	f.Add([]byte{MetadataVersion, 0, MaxMainTags + 1})
	f.Add(make([]byte, MaxMetadataSize+1))

	f.Fuzz(func(t *testing.T, raw []byte) {
		metadata, err := DecodeMetadata(raw)
		if err != nil {
			return
		}
		encoded, err := EncodeMetadata(metadata)
		if err != nil {
			t.Fatalf("decoded metadata does not encode: %v", err)
		}
		if !bytes.Equal(encoded, raw) {
			t.Fatalf("metadata is not canonical:\n got %x\nwant %x", encoded, raw)
		}
		again, err := DecodeMetadata(encoded)
		if err != nil {
			t.Fatalf("re-decode: %v", err)
		}
		assertMetadata(t, again, metadata)
	})
}

func FuzzParseFragment(f *testing.F) {
	rng := rand.New(rand.NewPCG(25, 26))
	for _, mtu := range fragmentMTUs {
		for _, size := range datagramSizes {
			raw, err := Split(randomBytes(rng, size), ChannelMain, 1, mtu)
			if err != nil {
				f.Fatalf("seed: %v", err)
			}
			for _, fragment := range raw {
				f.Add(fragment, mtu)
			}
		}
	}
	f.Add([]byte{}, 64)
	f.Add([]byte{Version}, 0)
	f.Add(make([]byte, HeaderSize), MaxMTU+1)

	f.Fuzz(func(t *testing.T, raw []byte, mtu int) {
		fragment, err := Parse(raw, mtu)
		if err != nil {
			return
		}
		if len(raw) < HeaderSize || len(raw) > mtu {
			t.Fatalf("parsed %d bytes at mtu %d", len(raw), mtu)
		}
		if err := fragment.validate(); err != nil {
			t.Fatalf("parsed fragment is not canonical: %v", err)
		}
		if !bytes.Equal(fragment.Payload, raw[HeaderSize:]) {
			t.Fatal("the payload does not cover the bytes after the header")
		}
		if fragment.First() && fragment.PacketLen < 1 {
			t.Fatalf("first fragment with datagram length %d", fragment.PacketLen)
		}
		if !fragment.First() && fragment.PacketLen != 0 {
			t.Fatalf("later fragment with datagram length %d", fragment.PacketLen)
		}
	})
}
