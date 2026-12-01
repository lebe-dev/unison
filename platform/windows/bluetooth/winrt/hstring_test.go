package winrt

import (
	"errors"
	"strings"
	"testing"
)

// TestEncodeText covers the UTF-16 conversion of the string layer.
func TestEncodeText(t *testing.T) {
	tests := []struct {
		name string
		text string
		want []uint16
	}{
		{name: "empty", text: ""},
		{name: "ascii", text: "BLE", want: []uint16{'B', 'L', 'E'}},
		{name: "latin accent", text: "caf\u00e9", want: []uint16{'c', 'a', 'f', 0x00E9}},
		{name: "non bmp", text: "\U0001F4F6", want: []uint16{0xD83D, 0xDCF6}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			units, err := encodeText(test.text)
			if err != nil {
				t.Fatalf("encodeText: %v", err)
			}
			if len(units) != len(test.want) {
				t.Fatalf("units = %v, want %v", units, test.want)
			}
			for i := range units {
				if units[i] != test.want[i] {
					t.Fatalf("units = %v, want %v", units, test.want)
				}
			}
		})
	}
}

// TestEncodeTextRejectsNUL covers a string whose text would be cut short.
func TestEncodeTextRejectsNUL(t *testing.T) {
	if _, err := encodeText("service\x00name"); !errors.Is(err, ErrEmbeddedNUL) {
		t.Fatalf("encodeText error = %v, want ErrEmbeddedNUL", err)
	}
	if _, err := newHString("a\x00b"); !errors.Is(err, ErrEmbeddedNUL) {
		t.Fatalf("newHString error = %v, want ErrEmbeddedNUL", err)
	}
}

// TestEncodeTextRejectsLongText covers the length limit.
func TestEncodeTextRejectsLongText(t *testing.T) {
	long := strings.Repeat("a", maxTextUnits+1)
	if _, err := encodeText(long); !errors.Is(err, ErrLongText) {
		t.Fatalf("encodeText error = %v, want ErrLongText", err)
	}
}

// TestDecodeText covers the reverse conversion.
func TestDecodeText(t *testing.T) {
	if got := decodeText([]uint16{'B', 'L', 'E'}); got != "BLE" {
		t.Fatalf("decodeText = %q", got)
	}
	if got := decodeText([]uint16{0xD83D, 0xDCF6}); got != "\U0001F4F6" {
		t.Fatalf("decodeText = %q", got)
	}
	// An unpaired surrogate becomes the replacement character.
	if got := decodeText([]uint16{0xD83D}); got != "\uFFFD" {
		t.Fatalf("decodeText = %q", got)
	}
}

// TestHStringRoundTrip covers the string type of the current platform.
func TestHStringRoundTrip(t *testing.T) {
	text := "Bluetooth \u00e9\u00e8"
	value, err := newHString(text)
	if err != nil {
		t.Fatalf("newHString: %v", err)
	}
	if !value.valid() {
		t.Fatal("the string is not valid")
	}
	if got := value.String(); got != text {
		t.Fatalf("String() = %q, want %q", got, text)
	}
	value.Close()
	value.Close()
}

// TestHStringEmpty covers the empty string.
func TestHStringEmpty(t *testing.T) {
	value, err := newHString("")
	if err != nil {
		t.Fatalf("newHString: %v", err)
	}
	if got := value.String(); got != "" {
		t.Fatalf("String() = %q", got)
	}
	value.Close()
}

// TestStringOutStoresValue covers the decoding of an out-parameter.
func TestStringOutStoresValue(t *testing.T) {
	value, err := newHString("peripheral")
	if err != nil {
		t.Fatalf("newHString: %v", err)
	}
	out := &StringOut{hstr: value}
	if out.Set() {
		t.Fatal("a new out-parameter reports a value")
	}
	out.store(nil)
	if !out.Set() {
		t.Fatal("the out-parameter did not record the value")
	}
	if got := out.String(); got != "peripheral" {
		t.Fatalf("String() = %q", got)
	}
}
