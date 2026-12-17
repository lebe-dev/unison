//go:build !btspike

package bluetooth

import (
	"bytes"
	"errors"
	"slices"
	"testing"
)

func TestMetadataFrozenLimits(t *testing.T) {
	if MetadataVersion != 1 || MaxMetadataSize != 256 || MaxMainTags != 3 || MaxFriendTags != 16 {
		t.Fatalf("metadata limits: version %d, size %d, main %d, friends %d",
			MetadataVersion, MaxMetadataSize, MaxMainTags, MaxFriendTags)
	}
	if TagSize != 8 || LocatorSize != 8 {
		t.Fatalf("tag %d bytes, locator %d bytes", TagSize, LocatorSize)
	}
	if MetadataFlagMain != 1 || MetadataFlagPairing != 2 || MetadataFlagFriends != 4 {
		t.Fatalf("metadata flags: %d %d %d", MetadataFlagMain, MetadataFlagPairing, MetadataFlagFriends)
	}
}

func TestMetadataRoundTrip(t *testing.T) {
	locator := testLocator(0x20)
	tests := map[string]Metadata{
		"empty": {},
		"one main tag": {
			Flags:    MetadataFlagMain,
			MainTags: []Tag{testTag(0)},
		},
		"three main tags": {
			Flags:    MetadataFlagMain,
			MainTags: []Tag{testTag(0), testTag(8), testTag(16)},
		},
		"friends only": {
			Flags:      MetadataFlagFriends,
			FriendTags: []Tag{testTag(0x40), testTag(0x48)},
		},
		"pairing only": {
			Flags:          MetadataFlagPairing,
			PairingLocator: &locator,
		},
		"all fields": {
			Flags:          MetadataFlagMain | MetadataFlagFriends | MetadataFlagPairing,
			MainTags:       []Tag{testTag(1)},
			FriendTags:     []Tag{testTag(2), testTag(3)},
			PairingLocator: &locator,
		},
		"largest record": {
			Flags:      MetadataFlagMain | MetadataFlagFriends,
			MainTags:   []Tag{testTag(0), testTag(8), testTag(16)},
			FriendTags: maxTestTags(),
		},
		"unknown flags": {
			Flags:    0x80 | MetadataFlagMain,
			MainTags: []Tag{testTag(0)},
		},
	}
	for name, metadata := range tests {
		t.Run(name, func(t *testing.T) {
			raw, err := EncodeMetadata(metadata)
			if err != nil {
				t.Fatalf("encode: %v", err)
			}
			if len(raw) > MaxMetadataSize {
				t.Fatalf("%d bytes above the limit", len(raw))
			}
			got, err := DecodeMetadata(raw)
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			assertMetadata(t, got, metadata)

			again, err := EncodeMetadata(got)
			if err != nil {
				t.Fatalf("re-encode: %v", err)
			}
			if !bytes.Equal(again, raw) {
				t.Fatalf("re-encoded bytes differ:\n got %x\nwant %x", again, raw)
			}
		})
	}
}

func TestMetadataCanonicalEncoding(t *testing.T) {
	locator := testLocator(0x20)
	metadata := Metadata{
		Flags:          MetadataFlagMain | MetadataFlagFriends | MetadataFlagPairing,
		MainTags:       []Tag{testTag(0)},
		FriendTags:     []Tag{testTag(0x10)},
		PairingLocator: &locator,
	}
	raw, err := EncodeMetadata(metadata)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	want := []byte{1, 0x07, 1}
	want = append(want, tagBytes(0)...)
	want = append(want, 1)
	want = append(want, tagBytes(0x10)...)
	want = append(want, locatorBytes(0x20)...)
	if !bytes.Equal(raw, want) {
		t.Fatalf("encoding\n got %x\nwant %x", raw, want)
	}
}

func TestDecodeMetadataRejects(t *testing.T) {
	tests := map[string]struct {
		raw  []byte
		want error
	}{
		"short header":         {[]byte{1, 0}, ErrMetadataShort},
		"empty":                {nil, ErrMetadataShort},
		"above limit":          {make([]byte, MaxMetadataSize+1), ErrMetadataTooLarge},
		"version":              {[]byte{2, 0, 0, 0}, ErrVersion},
		"main count":           {[]byte{1, 0, MaxMainTags + 1}, ErrMetadataLimit},
		"friend count":         {[]byte{1, 0, 0, MaxFriendTags + 1}, ErrMetadataLimit},
		"main tag cut":         {append([]byte{1, MetadataFlagMain, 1}, make([]byte, TagSize-1)...), ErrMetadataShort},
		"friend count missing": {[]byte{1, MetadataFlagMain, 1}, ErrMetadataShort},
		"friend tag cut": {
			append([]byte{1, MetadataFlagFriends, 0, 1}, make([]byte, TagSize-4)...),
			ErrMetadataShort,
		},
		"locator cut": {append([]byte{1, MetadataFlagPairing, 0, 0}, make([]byte, LocatorSize-1)...), ErrMetadataShort},
		"locator missing": {
			[]byte{1, MetadataFlagPairing, 0, 0},
			ErrMetadataShort,
		},
		"trailing byte": {
			append(mustEncodeMetadata(t, Metadata{}), 0),
			ErrInconsistent,
		},
		"main flag without tag": {
			[]byte{1, MetadataFlagMain, 0, 0},
			ErrInconsistent,
		},
		"main tag without flag": {
			append(append([]byte{1, 0, 1}, tagBytes(0)...), 0),
			ErrInconsistent,
		},
		"friends flag without tag": {
			[]byte{1, MetadataFlagFriends, 0, 0},
			ErrInconsistent,
		},
		"friend tag without flag": {
			append(append([]byte{1, 0, 0, 1}, tagBytes(0)...), 0),
			ErrInconsistent,
		},
		"locator without flag": {
			append([]byte{1, 0, 0, 0}, locatorBytes(0)...),
			ErrInconsistent,
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := DecodeMetadata(test.raw); !errors.Is(err, test.want) {
				t.Fatalf("error %v, want %v", err, test.want)
			}
		})
	}
}

func TestEncodeMetadataRejects(t *testing.T) {
	locator := testLocator(0)
	tooManyMain := make([]Tag, MaxMainTags+1)
	tooManyFriends := make([]Tag, MaxFriendTags+1)

	tests := map[string]struct {
		metadata Metadata
		want     error
	}{
		"main count": {
			Metadata{Flags: MetadataFlagMain, MainTags: tooManyMain},
			ErrMetadataLimit,
		},
		"friend count": {
			Metadata{Flags: MetadataFlagFriends, FriendTags: tooManyFriends},
			ErrMetadataLimit,
		},
		"main flag without tag": {
			Metadata{Flags: MetadataFlagMain},
			ErrInconsistent,
		},
		"main tag without flag": {
			Metadata{MainTags: []Tag{testTag(0)}},
			ErrInconsistent,
		},
		"friends flag without tag": {
			Metadata{Flags: MetadataFlagFriends},
			ErrInconsistent,
		},
		"friend tag without flag": {
			Metadata{FriendTags: []Tag{testTag(0)}},
			ErrInconsistent,
		},
		"pairing flag without locator": {
			Metadata{Flags: MetadataFlagPairing},
			ErrInconsistent,
		},
		"locator without pairing flag": {
			Metadata{PairingLocator: &locator},
			ErrInconsistent,
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if _, err := EncodeMetadata(test.metadata); !errors.Is(err, test.want) {
				t.Fatalf("error %v, want %v", err, test.want)
			}
		})
	}
}

func TestDecodeMetadataDoesNotAlias(t *testing.T) {
	metadata := Metadata{Flags: MetadataFlagMain, MainTags: []Tag{testTag(0)}}
	raw, err := EncodeMetadata(metadata)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	got, err := DecodeMetadata(raw)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	for i := range raw {
		raw[i] = 0xff
	}
	assertMetadata(t, got, metadata)
}

func TestMetadataUnknownFlagsPreserved(t *testing.T) {
	raw := []byte{MetadataVersion, 0x80 | MetadataFlagMain, 1}
	raw = append(raw, tagBytes(0)...)
	raw = append(raw, 0)
	got, err := DecodeMetadata(raw)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.Flags != 0x80|MetadataFlagMain {
		t.Fatalf("flags 0x%02x", got.Flags)
	}
	again, err := EncodeMetadata(got)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if !bytes.Equal(again, raw) {
		t.Fatalf("re-encoded bytes differ:\n got %x\nwant %x", again, raw)
	}
}

// assertMetadata compares the fields of two records.
func assertMetadata(t *testing.T, got, want Metadata) {
	t.Helper()
	if got.Flags != want.Flags {
		t.Fatalf("flags 0x%02x, want 0x%02x", got.Flags, want.Flags)
	}
	if !slices.Equal(got.MainTags, want.MainTags) {
		t.Fatalf("main tags %x, want %x", got.MainTags, want.MainTags)
	}
	if !slices.Equal(got.FriendTags, want.FriendTags) {
		t.Fatalf("friend tags %x, want %x", got.FriendTags, want.FriendTags)
	}
	switch {
	case got.PairingLocator == nil && want.PairingLocator == nil:
	case got.PairingLocator == nil || want.PairingLocator == nil:
		t.Fatalf("locator presence differs")
	case *got.PairingLocator != *want.PairingLocator:
		t.Fatalf("locator %x, want %x", *got.PairingLocator, *want.PairingLocator)
	}
}

// testTag returns a deterministic tag that starts with start.
func testTag(start byte) Tag {
	var tag Tag
	for i := range tag {
		tag[i] = start + byte(i)
	}
	return tag
}

// testLocator returns a deterministic locator that starts with start.
func testLocator(start byte) Locator {
	var locator Locator
	for i := range locator {
		locator[i] = start + byte(i)
	}
	return locator
}

// tagBytes returns the bytes of the test tag that starts with start.
func tagBytes(start byte) []byte {
	tag := testTag(start)
	return tag[:]
}

// locatorBytes returns the bytes of the test locator that starts with start.
func locatorBytes(start byte) []byte {
	locator := testLocator(start)
	return locator[:]
}

// maxTestTags returns the largest allowed friend tag list.
func maxTestTags() []Tag {
	tags := make([]Tag, MaxFriendTags)
	for i := range tags {
		tags[i] = testTag(byte(i * TagSize))
	}
	return tags
}

// mustEncodeMetadata encodes metadata that must be canonical.
func mustEncodeMetadata(t *testing.T, metadata Metadata) []byte {
	t.Helper()
	raw, err := EncodeMetadata(metadata)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	return raw
}
