package winrt

import (
	"errors"
	"strings"
	"testing"
)

// TestGUIDRoundTrip covers the text form of an interface identifier.
func TestGUIDRoundTrip(t *testing.T) {
	const text = "AF86E2E0-B12D-4C6A-9C5A-D7AA65101E90"
	guid, err := ParseGUID(text)
	if err != nil {
		t.Fatalf("ParseGUID: %v", err)
	}
	if got := guid.String(); got != text {
		t.Fatalf("String() = %q, want %q", got, text)
	}
	if guid.IsZero() {
		t.Fatal("a parsed identifier is zero")
	}
}

// TestParseGUIDAcceptsVariants covers braces and lower case digits.
func TestParseGUIDAcceptsVariants(t *testing.T) {
	plain, err := ParseGUID("94ea2b94-e9cc-49e0-c0ff-ee64ca8f5b90")
	if err != nil {
		t.Fatalf("ParseGUID: %v", err)
	}
	braced, err := ParseGUID("{94EA2B94-E9CC-49E0-C0FF-EE64CA8F5B90}")
	if err != nil {
		t.Fatalf("ParseGUID: %v", err)
	}
	if plain != braced {
		t.Fatalf("the forms differ: %v and %v", plain, braced)
	}
	const canonical = "{94EA2B94-E9CC-49E0-C0FF-EE64CA8F5B90}"
	if plain.String() != strings.Trim(canonical, "{}") {
		t.Fatalf("parsed identifier = %v, want the canonical form", plain)
	}
}

// TestParseGUIDRejectsBadText covers malformed identifiers.
func TestParseGUIDRejectsBadText(t *testing.T) {
	for _, text := range []string{
		"",
		"AF86E2E0-B12D-4C6A-9C5A-D7AA65101E9",
		"AF86E2E0B12D4C6A9C5AD7AA65101E90",
		"AF86E2E0-B12D-4C6A-9C5A-D7AA65101E9Z",
		"AF86E2E0_B12D-4C6A-9C5A-D7AA65101E90",
		"{AF86E2E0-B12D-4C6A-9C5A-D7AA65101E90",
	} {
		if _, err := ParseGUID(text); !errors.Is(err, ErrBadGUID) {
			t.Fatalf("ParseGUID(%q) error = %v, want ErrBadGUID", text, err)
		}
	}
}

// TestGUIDZero covers the empty identifier.
func TestGUIDZero(t *testing.T) {
	var guid GUID
	if !guid.IsZero() {
		t.Fatal("the zero value is not zero")
	}
	if got := guid.String(); got != "00000000-0000-0000-0000-000000000000" {
		t.Fatalf("String() = %q", got)
	}
	if iidIInspectable.IsZero() {
		t.Fatal("IInspectable is zero")
	}
}
