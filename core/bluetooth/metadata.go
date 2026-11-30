//go:build !btspike

package bluetooth

import (
	"errors"
	"fmt"
)

// Metadata v1 constants.
const (
	// MetadataVersion is the metadata format version.
	MetadataVersion = 1

	// MaxMetadataSize is the largest metadata record.
	MaxMetadataSize = 256
	// MaxMainTags is the largest number of main discovery tags.
	MaxMainTags = 3
	// MaxFriendTags is the largest number of friend discovery tags.
	MaxFriendTags = 16

	// TagSize is the length of one discovery tag.
	TagSize = 8
	// LocatorSize is the length of the pairing locator.
	LocatorSize = 8

	// metadataHeaderSize is the version, the flags and the main tag count.
	metadataHeaderSize = 3
)

// Metadata flags. Unknown bits are preserved and ignored inside a known major
// version.
const (
	// MetadataFlagMain reports that the record carries main discovery tags.
	MetadataFlagMain = 1 << 0
	// MetadataFlagPairing reports that the record carries a pairing locator.
	MetadataFlagPairing = 1 << 1
	// MetadataFlagFriends reports that the record carries friend discovery
	// tags.
	MetadataFlagFriends = 1 << 2
)

// Errors reported by the metadata codec.
var (
	// ErrMetadataTooLarge reports a record above MaxMetadataSize.
	ErrMetadataTooLarge = errors.New("bluetooth: metadata too large")
	// ErrMetadataShort reports a record that ends before its declared fields.
	ErrMetadataShort = errors.New("bluetooth: short metadata")
	// ErrMetadataLimit reports a tag count above the v1 limit.
	ErrMetadataLimit = errors.New("bluetooth: metadata limit exceeded")
)

// Tag is one fixed-size rotating discovery tag. The bytes are a truncated
// discovery HMAC and carry no identity by themselves.
type Tag [TagSize]byte

// Locator is the pairing locator of one pairing window. It is regenerated for
// every window and is not an identity.
type Locator [LocatorSize]byte

// Metadata is the bounded metadata record of the GATT service.
//
// The flags and the fields must agree: MetadataFlagMain requires at least one
// main tag, MetadataFlagFriends requires at least one friend tag, and
// MetadataFlagPairing requires a pairing locator. The reverse holds as well, so
// every record has exactly one encoding.
type Metadata struct {
	// Flags holds the MetadataFlag values and preserves unknown bits.
	Flags uint8
	// MainTags holds at most MaxMainTags main discovery tags.
	MainTags []Tag
	// FriendTags holds at most MaxFriendTags friend discovery tags.
	FriendTags []Tag
	// PairingLocator is set exactly when MetadataFlagPairing is set.
	PairingLocator *Locator
}

// EncodeMetadata returns the canonical v1 encoding of m.
func EncodeMetadata(m Metadata) ([]byte, error) {
	if len(m.MainTags) > MaxMainTags {
		return nil, fmt.Errorf("%w: %d main tags", ErrMetadataLimit, len(m.MainTags))
	}
	if len(m.FriendTags) > MaxFriendTags {
		return nil, fmt.Errorf("%w: %d friend tags", ErrMetadataLimit, len(m.FriendTags))
	}
	if err := checkMetadataFlags(m.Flags, len(m.MainTags), len(m.FriendTags), m.PairingLocator != nil); err != nil {
		return nil, err
	}

	size := metadataHeaderSize + len(m.MainTags)*TagSize + 1 + len(m.FriendTags)*TagSize
	if m.PairingLocator != nil {
		size += LocatorSize
	}
	if size > MaxMetadataSize {
		return nil, fmt.Errorf("%w: %d bytes", ErrMetadataTooLarge, size)
	}

	raw := make([]byte, 0, size)
	raw = append(raw, MetadataVersion, m.Flags, byte(len(m.MainTags)))
	for _, tag := range m.MainTags {
		raw = append(raw, tag[:]...)
	}
	raw = append(raw, byte(len(m.FriendTags)))
	for _, tag := range m.FriendTags {
		raw = append(raw, tag[:]...)
	}
	if m.PairingLocator != nil {
		raw = append(raw, m.PairingLocator[:]...)
	}
	return raw, nil
}

// DecodeMetadata reads a canonical v1 metadata record. It never allocates from
// a count or a length before that value passed its limit check.
func DecodeMetadata(raw []byte) (Metadata, error) {
	if len(raw) > MaxMetadataSize {
		return Metadata{}, fmt.Errorf("%w: %d bytes", ErrMetadataTooLarge, len(raw))
	}
	if len(raw) < metadataHeaderSize {
		return Metadata{}, fmt.Errorf("%w: %d bytes", ErrMetadataShort, len(raw))
	}
	if raw[0] != MetadataVersion {
		return Metadata{}, fmt.Errorf("%w: metadata version %d", ErrVersion, raw[0])
	}

	mainCount := int(raw[2])
	if mainCount > MaxMainTags {
		return Metadata{}, fmt.Errorf("%w: %d main tags", ErrMetadataLimit, mainCount)
	}
	if len(raw) < metadataHeaderSize+mainCount*TagSize+1 {
		return Metadata{}, fmt.Errorf("%w: %d bytes", ErrMetadataShort, len(raw))
	}
	off := metadataHeaderSize
	m := Metadata{
		Flags:    raw[1],
		MainTags: make([]Tag, mainCount),
	}
	for i := range m.MainTags {
		copy(m.MainTags[i][:], raw[off:])
		off += TagSize
	}

	friendCount := int(raw[off])
	off++
	if friendCount > MaxFriendTags {
		return Metadata{}, fmt.Errorf("%w: %d friend tags", ErrMetadataLimit, friendCount)
	}
	if len(raw) < off+friendCount*TagSize {
		return Metadata{}, fmt.Errorf("%w: %d bytes", ErrMetadataShort, len(raw))
	}
	m.FriendTags = make([]Tag, friendCount)
	for i := range m.FriendTags {
		copy(m.FriendTags[i][:], raw[off:])
		off += TagSize
	}

	hasLocator := m.Flags&MetadataFlagPairing != 0
	if hasLocator {
		if len(raw) < off+LocatorSize {
			return Metadata{}, fmt.Errorf("%w: %d bytes", ErrMetadataShort, len(raw))
		}
		locator := new(Locator)
		copy(locator[:], raw[off:])
		m.PairingLocator = locator
		off += LocatorSize
	}
	if off != len(raw) {
		return Metadata{}, fmt.Errorf("%w: %d trailing bytes", ErrInconsistent, len(raw)-off)
	}
	if err := checkMetadataFlags(m.Flags, len(m.MainTags), len(m.FriendTags), hasLocator); err != nil {
		return Metadata{}, err
	}
	return m, nil
}

// checkMetadataFlags reports whether the known flags agree with the fields.
func checkMetadataFlags(flags uint8, mainTags, friendTags int, hasLocator bool) error {
	switch {
	case flags&MetadataFlagMain != 0 && mainTags == 0:
		return fmt.Errorf("%w: main flag without a main tag", ErrInconsistent)
	case flags&MetadataFlagMain == 0 && mainTags > 0:
		return fmt.Errorf("%w: main tag without the main flag", ErrInconsistent)
	case flags&MetadataFlagFriends != 0 && friendTags == 0:
		return fmt.Errorf("%w: friends flag without a friend tag", ErrInconsistent)
	case flags&MetadataFlagFriends == 0 && friendTags > 0:
		return fmt.Errorf("%w: friend tag without the friends flag", ErrInconsistent)
	case flags&MetadataFlagPairing != 0 && !hasLocator:
		return fmt.Errorf("%w: pairing flag without a locator", ErrInconsistent)
	case flags&MetadataFlagPairing == 0 && hasLocator:
		return fmt.Errorf("%w: locator without the pairing flag", ErrInconsistent)
	}
	return nil
}
