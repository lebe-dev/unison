package node

import (
	"net"
	"strings"
	"testing"

	"github.com/lebe-dev/unison/core/model"
)

// testAddr is a net.Addr of one network name.
type testAddr struct {
	network string
	text    string
}

// Network returns the network name of the address.
func (a testAddr) Network() string { return a.network }

// String returns the text of the address.
func (a testAddr) String() string { return a.text }

// TestEndpointFromAddr checks that the bearer of an address selects the kind
// and the path of a live endpoint.
func TestEndpointFromAddr(t *testing.T) {
	cases := []struct {
		name string
		addr net.Addr
		kind EndpointKind
		path model.Path
	}{
		{
			name: "udp",
			addr: &net.UDPAddr{IP: net.IPv4(192, 0, 2, 10), Port: 41000},
			kind: EndpointUDP,
			path: model.PathLAN,
		},
		{
			name: "bluetooth",
			addr: testAddr{network: "bluetooth", text: "link-1"},
			kind: EndpointBluetooth,
			path: model.PathBluetooth,
		},
		{
			name: "relay",
			addr: testAddr{network: "relay", text: "mailbox-1"},
			kind: EndpointRelay,
			path: model.PathRelay,
		},
		{
			name: "nil",
			kind: EndpointUnknown,
			path: model.PathLAN,
		},
	}
	for _, c := range cases {
		endpoint := EndpointFromAddr(c.addr)
		if endpoint.Kind != c.kind {
			t.Errorf("%s: kind = %s, want %s", c.name, endpoint.Kind, c.kind)
		}
		if got := endpoint.Path(); got != c.path {
			t.Errorf("%s: path = %s, want %s", c.name, got, c.path)
		}
	}
}

// TestEndpointString checks that the string form of an endpoint names the
// bearer and keeps a Bluetooth link label, so logs can correlate the link.
func TestEndpointString(t *testing.T) {
	cases := []struct {
		endpoint Endpoint
		want     string
	}{
		{
			endpoint: EndpointFromAddr(testAddr{network: "bluetooth", text: "link-1"}),
			want:     "bluetooth:link-1",
		},
		{
			endpoint: EndpointFromAddr(testAddr{network: "relay", text: "mailbox-1"}),
			want:     "relay:mailbox-1",
		},
		{
			endpoint: EndpointFromAddr(&net.UDPAddr{IP: net.IPv4(192, 0, 2, 10), Port: 41000}),
			want:     "udp:192.0.2.10:41000",
		},
		{
			endpoint: Endpoint{Kind: EndpointUnknown},
			want:     "unknown",
		},
	}
	for _, c := range cases {
		if got := c.endpoint.String(); got != c.want {
			t.Errorf("endpoint %s: got %q, want %q", c.endpoint.Kind, got, c.want)
		}
	}
}

// TestEndpointRedaction checks that a Bluetooth label that looks like a
// hardware address never reaches a log, while a stable digest still allows
// correlation.
func TestEndpointRedaction(t *testing.T) {
	hardware := testAddr{network: "bluetooth", text: "AA:BB:CC:DD:EE:FF"}
	endpoint := EndpointFromAddr(hardware)
	text := endpoint.String()

	if strings.Contains(strings.ToUpper(text), strings.ToUpper(hardware.text)) {
		t.Fatalf("endpoint text %q holds the hardware address", text)
	}
	if !strings.HasPrefix(text, "bluetooth:link-") {
		t.Fatalf("endpoint text %q is not a redacted link label", text)
	}
	if again := endpoint.String(); again != text {
		t.Fatalf("endpoint text changed from %q to %q", text, again)
	}
}
