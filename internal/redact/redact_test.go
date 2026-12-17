package redact

import "testing"

// TestIdentifiers checks that the hardware and protocol identifiers of a text
// are replaced.
func TestIdentifiers(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"mac colons", "peer at a4:c1:38:9f:12:6b answered", "peer at [mac] answered"},
		{"mac hyphens", "peer at A4-C1-38-9F-12-6B answered", "peer at [mac] answered"},
		{"os uuid", "peripheral 6ba7b810-9dad-11d1-80b4-00c04fd430c8 connected", "peripheral [uuid] connected"},
		{"upper uuid", "peripheral 6BA7B810-9DAD-11D1-80B4-00C04FD430C8 connected", "peripheral [uuid] connected"},
		{"peer handle", "opened peer-17", "opened [handle]"},
		{"link handle", "opened link-1a2b3c4d", "opened [handle]"},
		{"gatt handle", "closed gatt-4", "closed [handle]"},
		{"ble handle", "closed ble-3", "closed [handle]"},
		{"discovery tag", "tag 9f3a1c0b2d4e5f60 matched", "tag [bytes] matched"},
		{"pairing locator", "locator 0123456789abcdef", "locator [bytes]"},
		{"fingerprint with colons", "fingerprint 9f:3a:1c:0b:2d:4e:5f:60:71:82:93:a4:b5:c6:d7:e8:f9:0a:1b:2c:3d:4e:5f:60:71:82:93:a4:b5:c6:d7:e8 pinned", "fingerprint [fingerprint] pinned"},
		{"sha256 fingerprint hex", "fingerprint 9f3a1c0b2d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8 pinned", "fingerprint [bytes] pinned"},
		{"hex bytes", "fragment 0x0102030405", "fragment [bytes]"},
		{"base64 payload", "payload c2VjcmV0IHRleHQgYnl0ZXMgaGVyZSBhbmQgbW9yZQ==", "payload [bytes]"},
		{"plain text", "the peer is offline, retrying in 2s", "the peer is offline, retrying in 2s"},
		{"numbers", "sent 1452 bytes in 3 attempts", "sent 1452 bytes in 3 attempts"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Identifiers(tc.in); got != tc.want {
				t.Errorf("Identifiers(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestText checks that a text loses both the paths and the identifiers.
func TestText(t *testing.T) {
	in := "peer a4:c1:38:9f:12:6b wrote /Users/alice/notes.txt"
	want := "peer [mac] wrote [path]"
	if got := Text(in); got != want {
		t.Errorf("Text(%q) = %q, want %q", in, got, want)
	}
}
