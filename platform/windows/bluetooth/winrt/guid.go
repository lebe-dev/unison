package winrt

import (
	"errors"
	"fmt"
	"strings"
)

// ErrBadGUID reports a malformed interface identifier.
var ErrBadGUID = errors.New("winrt: malformed guid")

// GUID is a COM or WinRT interface identifier.
type GUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

// iidIInspectable is IInspectable, the base of every WinRT interface.
var iidIInspectable = GUID{0xAF86E2E0, 0xB12D, 0x4C6A, [8]byte{0x9C, 0x5A, 0xD7, 0xAA, 0x65, 0x10, 0x1E, 0x90}}

// IInspectable returns the identifier of the base interface, which every
// runtime class and every activation factory implements.
func IInspectable() GUID { return iidIInspectable }

// IsZero reports whether the identifier is empty.
func (g GUID) IsZero() bool { return g == GUID{} }

// String returns the identifier in the registry form without braces.
func (g GUID) String() string {
	return fmt.Sprintf("%08X-%04X-%04X-%02X%02X-%02X%02X%02X%02X%02X%02X",
		g.Data1, g.Data2, g.Data3,
		g.Data4[0], g.Data4[1], g.Data4[2], g.Data4[3],
		g.Data4[4], g.Data4[5], g.Data4[6], g.Data4[7])
}

// ParseGUID reads the registry form of an identifier. Braces are optional and
// the hexadecimal digits may be lower case.
func ParseGUID(text string) (GUID, error) {
	trimmed := strings.TrimSpace(text)
	switch {
	case strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}"):
		trimmed = trimmed[1 : len(trimmed)-1]
	case strings.HasPrefix(trimmed, "{"), strings.HasSuffix(trimmed, "}"):
		return GUID{}, fmt.Errorf("%w: %q", ErrBadGUID, text)
	}
	if len(trimmed) != 36 {
		return GUID{}, fmt.Errorf("%w: %q", ErrBadGUID, text)
	}
	if trimmed[8] != '-' || trimmed[13] != '-' || trimmed[18] != '-' || trimmed[23] != '-' {
		return GUID{}, fmt.Errorf("%w: %q", ErrBadGUID, text)
	}

	var (
		guid GUID
		err  error
	)
	if guid.Data1, err = parseHex32(trimmed[0:8]); err != nil {
		return GUID{}, fmt.Errorf("%w: %q", ErrBadGUID, text)
	}
	if guid.Data2, err = parseHex16(trimmed[9:13]); err != nil {
		return GUID{}, fmt.Errorf("%w: %q", ErrBadGUID, text)
	}
	if guid.Data3, err = parseHex16(trimmed[14:18]); err != nil {
		return GUID{}, fmt.Errorf("%w: %q", ErrBadGUID, text)
	}
	for i := range guid.Data4 {
		from := 19 + 2*i
		if i >= 2 {
			from++
		}
		value, err := parseHex8(trimmed[from : from+2])
		if err != nil {
			return GUID{}, fmt.Errorf("%w: %q", ErrBadGUID, text)
		}
		guid.Data4[i] = value
	}
	return guid, nil
}

// parseHex32 reads eight hexadecimal digits.
func parseHex32(text string) (uint32, error) {
	var value uint32
	for _, digit := range text {
		nibble, err := hexDigit(digit)
		if err != nil {
			return 0, err
		}
		value = value<<4 | uint32(nibble)
	}
	return value, nil
}

// parseHex16 reads four hexadecimal digits.
func parseHex16(text string) (uint16, error) {
	value, err := parseHex32(text)
	return uint16(value), err
}

// parseHex8 reads two hexadecimal digits.
func parseHex8(text string) (byte, error) {
	value, err := parseHex32(text)
	return byte(value), err
}

// hexDigit converts one hexadecimal character.
func hexDigit(char rune) (byte, error) {
	switch {
	case char >= '0' && char <= '9':
		return byte(char - '0'), nil
	case char >= 'a' && char <= 'f':
		return byte(char-'a') + 10, nil
	case char >= 'A' && char <= 'F':
		return byte(char-'A') + 10, nil
	}
	return 0, ErrBadGUID
}
