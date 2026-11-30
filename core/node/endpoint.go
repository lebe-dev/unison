package node

import (
	"crypto/sha256"
	"encoding/hex"
	"net"

	"github.com/lebe-dev/unison/core/model"
)

// EndpointKind is the bearer of a live endpoint.
type EndpointKind uint8

// Live endpoint bearers.
const (
	// EndpointUnknown marks an endpoint without a bearer.
	EndpointUnknown EndpointKind = iota
	// EndpointUDP is a QUIC endpoint of the local network or the relay.
	EndpointUDP
	// EndpointBluetooth is an in-memory Bluetooth link.
	EndpointBluetooth
	// EndpointRelay is a relay packet connection.
	EndpointRelay
)

// String returns the lower case name of the kind.
func (k EndpointKind) String() string {
	switch k {
	case EndpointUDP:
		return "udp"
	case EndpointBluetooth:
		return "bluetooth"
	case EndpointRelay:
		return "relay"
	default:
		return "unknown"
	}
}

// Endpoint is a live address of a peer on one bearer. It is not persisted, and
// a Bluetooth endpoint never carries a platform handle.
type Endpoint struct {
	// Kind is the bearer of the endpoint.
	Kind EndpointKind
	// Addr is the address the bearer reported.
	Addr net.Addr
}

// EndpointFromAddr classifies an address the bearer reported. An address of no
// known bearer is a UDP endpoint.
func EndpointFromAddr(addr net.Addr) Endpoint {
	kind := EndpointUDP
	switch {
	case addr == nil:
		kind = EndpointUnknown
	case addr.Network() == "bluetooth":
		kind = EndpointBluetooth
	case addr.Network() == "relay":
		kind = EndpointRelay
	}
	return Endpoint{Kind: kind, Addr: addr}
}

// Path returns the network path of the endpoint. An endpoint without a bearer
// counts as the local network, like an address that names no other bearer.
func (e Endpoint) Path() model.Path {
	switch e.Kind {
	case EndpointBluetooth:
		return model.PathBluetooth
	case EndpointRelay:
		return model.PathRelay
	default:
		return model.PathLAN
	}
}

// String returns the endpoint in a form safe to log. A Bluetooth label that
// looks like a hardware address is replaced by a stable digest, so a platform
// handle cannot leak through an endpoint.
func (e Endpoint) String() string {
	if e.Kind == EndpointUnknown || e.Addr == nil {
		return e.Kind.String()
	}
	if e.Kind == EndpointBluetooth {
		return "bluetooth:" + redactLinkLabel(e.Addr.String())
	}
	return e.Kind.String() + ":" + e.Addr.String()
}

// redactLinkLabel hides a Bluetooth label that looks like a hardware address,
// keeping the label readable for logs otherwise.
func redactLinkLabel(label string) string {
	if _, err := net.ParseMAC(label); err != nil {
		return label
	}
	sum := sha256.Sum256([]byte(label))
	return "link-" + hex.EncodeToString(sum[:4])
}
