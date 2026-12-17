package ports

import (
	"context"
	"errors"
	"net"
)

// Errors of the Bluetooth port.
var (
	// ErrBluetoothUnsupported reports a platform without a Bluetooth backend.
	ErrBluetoothUnsupported = errors.New("ports: bluetooth is not supported")
	// ErrBluetoothOff reports a radio session that cannot start because the
	// adapter is off.
	ErrBluetoothOff = errors.New("ports: bluetooth is off")
	// ErrBluetoothPermission reports a radio session that cannot start because
	// the operating system did not grant the permission.
	ErrBluetoothPermission = errors.New("ports: bluetooth permission is denied")
	// ErrBluetoothBusy reports a radio session that cannot accept another link.
	ErrBluetoothBusy = errors.New("ports: bluetooth is busy")
)

// BluetoothPermission is the state of the system permission for Bluetooth.
type BluetoothPermission uint8

// Permission states.
const (
	// PermissionUnknown is a state the backend did not report yet.
	PermissionUnknown BluetoothPermission = iota
	// PermissionGranted is the state that allows scanning and advertising.
	PermissionGranted
	// PermissionDenied is the state that stops scanning and advertising.
	PermissionDenied
)

// String returns the lower case name of the state.
func (p BluetoothPermission) String() string {
	switch p {
	case PermissionGranted:
		return "granted"
	case PermissionDenied:
		return "denied"
	default:
		return "unknown"
	}
}

// BluetoothAdapter is the state of the local Bluetooth adapter.
type BluetoothAdapter uint8

// Adapter states.
const (
	// AdapterUnknown is a state the backend did not report yet.
	AdapterUnknown BluetoothAdapter = iota
	// AdapterOff is an adapter that is switched off.
	AdapterOff
	// AdapterOn is a working adapter.
	AdapterOn
)

// String returns the lower case name of the state.
func (a BluetoothAdapter) String() string {
	switch a {
	case AdapterOff:
		return "off"
	case AdapterOn:
		return "on"
	default:
		return "unknown"
	}
}

// BluetoothState is the state of the local radio. It carries no hardware
// identifiers, so it is safe to log and to show in the interface.
type BluetoothState struct {
	// Supported reports whether the platform can provide Bluetooth.
	Supported bool
	// Permission is the state of the system permission.
	Permission BluetoothPermission
	// Adapter is the state of the local adapter.
	Adapter BluetoothAdapter
	// Detail is a short explanation of an unavailable state.
	Detail string
}

// BluetoothConfig configures a radio session.
type BluetoothConfig struct {
	// Metadata is the initial metadata record the session publishes.
	Metadata []byte
	// Advertise publishes the service UUID while the session runs.
	Advertise bool
}

// BluetoothCandidate is a peer found by a scan. It lives only while the radio
// session runs.
type BluetoothCandidate struct {
	// ID identifies the candidate inside the backend. It is not a hardware
	// address and is not persisted.
	ID string
	// Addr is the redacted address of the candidate. Its Network is
	// "bluetooth" and its String returns only the link ID.
	Addr net.Addr
	// Metadata is the raw metadata record read from the peer.
	Metadata []byte
}

// BluetoothLink is one open physical link to a peer. A link carries two
// logical packet channels, main and pairing, so the pairing listener never
// shares a QUIC listener with the trusted one.
type BluetoothLink interface {
	// Peer returns the redacted address of the peer.
	Peer() net.Addr
	// MTU returns the ATT payload size negotiated with the peer.
	MTU() int
	// OpenMain returns the main packet channel. It may be called once.
	OpenMain() (net.PacketConn, error)
	// OpenPairing returns the pairing packet channel. It may be called once.
	OpenPairing() (net.PacketConn, error)
	// Close closes the link and both of its channels.
	Close() error
}

// Bluetooth is the BLE radio port. A backend reports events through the
// channels of Scan and Accept; a link delivers its fragments through the
// packet connections it opens.
//
// Start is bounded by its context. A Connect context bounds link establishment;
// after Connect returns, the link lives until Close or the radio session stops.
// Callbacks that arrive after the owning session or link ended are ignored.
type Bluetooth interface {
	// Start starts a radio session. The session stops when ctx is done or Stop
	// is called.
	Start(ctx context.Context, cfg BluetoothConfig) error
	// UpdateMetadata replaces the metadata record without restarting the
	// session.
	UpdateMetadata(metadata []byte) error
	// Scan starts a discovery burst and returns the candidates found until ctx
	// is done. The channel is closed when the burst ends. Discovery is
	// event-driven, so a backend must not keep scanning outside a burst.
	Scan(ctx context.Context) (<-chan BluetoothCandidate, error)
	// Connect opens a link to a candidate.
	Connect(ctx context.Context, candidate BluetoothCandidate) (BluetoothLink, error)
	// Accept returns the next link a peer opened. The returned link lives
	// until it is closed or the radio session stops.
	Accept(ctx context.Context) (BluetoothLink, error)
	// State returns the state of the radio.
	State() BluetoothState
	// Stop stops the session and closes every link and scan.
	Stop() error
}

// BluetoothStateNotifier is an optional interface for Bluetooth backends that
// push radio state changes instead of relying on periodic polling.
type BluetoothStateNotifier interface {
	// StateChanged returns a channel signaled whenever State() may have changed.
	StateChanged() <-chan struct{}
}

// BluetoothCapability is an optional interface for Bluetooth backends that can
// report whether the platform provides a radio without opening it. A caller
// reads it while the path is off, so a backend must not touch the radio.
type BluetoothCapability interface {
	Capability() BluetoothState
}
