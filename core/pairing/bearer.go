package pairing

import (
	"context"
	"net"
)

// Bearer names the transport a pairing candidate was found on.
type Bearer uint8

// Pairing bearers.
const (
	// BearerUnknown marks a candidate without a known bearer.
	BearerUnknown Bearer = iota
	// BearerUDP is the local network.
	BearerUDP
	// BearerBluetooth is one Bluetooth link.
	BearerBluetooth
	// BearerRelay is a relay mailbox.
	BearerRelay
)

// String returns the lower case name of the bearer.
func (b Bearer) String() string {
	switch b {
	case BearerUDP:
		return "udp"
	case BearerBluetooth:
		return "bluetooth"
	case BearerRelay:
		return "relay"
	default:
		return "unknown"
	}
}

// Candidate is a device that is open for pairing on one bearer.
type Candidate struct {
	// Bearer is the transport the device was found on.
	Bearer Bearer
	// Addr is the address of the device on that bearer: a host and port on the
	// local network, a relay address or a Bluetooth link label.
	Addr string
	// Locator is the Bluetooth pairing locator the device publishes, set on a
	// Bluetooth candidate. It is not an identity and must not be logged or
	// stored.
	Locator []byte
	// TXT is the service metadata of the candidate.
	TXT map[string]string
}

// BluetoothConn is the pairing channel of one Bluetooth link. The channel is
// one logical packet connection of a physical link that also carries the
// trusted session of the peer.
type BluetoothConn struct {
	// PacketConn carries the pairing connection.
	PacketConn net.PacketConn
	// Close closes the channel and the physical link. It must be called once
	// when the window is done with the link.
	Close func()
}

// BluetoothBearer supplies the Bluetooth bearer of a window. The window opens
// its own pairing listener on every channel, so the pairing protocol keeps its
// own application protocol and verifier.
type BluetoothBearer interface {
	// Accept waits for the pairing channel of an incoming link.
	Accept(ctx context.Context) (BluetoothConn, error)
	// Dial opens a link to the candidate and returns its pairing channel.
	Dial(ctx context.Context, candidate Candidate) (BluetoothConn, error)
	// Scan reports the Bluetooth devices that publish a pairing locator until
	// ctx ends. The channel is closed when the scan stops.
	Scan(ctx context.Context) (<-chan Candidate, error)
}
