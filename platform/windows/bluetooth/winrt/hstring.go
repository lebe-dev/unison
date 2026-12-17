package winrt

import (
	"errors"
	"strings"
	"unicode/utf16"
)

// maxTextUnits is the longest string the runtime creates, matching the limit
// of WindowsCreateString.
const maxTextUnits = 0xFFFFFFFE

// Errors of the text conversion.
var (
	// ErrEmbeddedNUL reports a string with a NUL character.
	ErrEmbeddedNUL = errors.New("winrt: string contains a NUL character")
	// ErrLongText reports a string above the length limit.
	ErrLongText = errors.New("winrt: string is too long")
)

// encodeText converts a Go string to UTF-16 code units. An empty string yields
// no units. A NUL character is rejected because the consumers of a WinRT
// string treat it as the end of the text.
func encodeText(text string) ([]uint16, error) {
	if strings.IndexByte(text, 0) >= 0 {
		return nil, ErrEmbeddedNUL
	}
	if len(text) > maxTextUnits {
		return nil, ErrLongText
	}
	units := utf16.Encode([]rune(text))
	if len(units) > maxTextUnits {
		return nil, ErrLongText
	}
	return units, nil
}

// decodeText converts UTF-16 code units to a Go string. An unpaired surrogate
// becomes the replacement character.
func decodeText(units []uint16) string {
	return string(utf16.Decode(units))
}
