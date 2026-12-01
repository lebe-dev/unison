package platformbluetooth

import (
	"context"
	"errors"
	"time"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
)

// Timeouts of the shared lifecycle. They bound one call into the platform
// layer, never a whole operation: the caller deadline is applied on top.
const (
	// candidateWait is how long one discovery pump waits for a candidate.
	candidateWait = 250 * time.Millisecond
	// acceptWait is how long one accept waits for an incoming link.
	acceptWait = 250 * time.Millisecond
	// stateInterval is how often a running session checks the radio state.
	stateInterval = time.Second
	// scanBuffer bounds the candidates waiting for one reader.
	scanBuffer = 16
)

// Errors of the shared backend.
var (
	// ErrTimeout reports a platform call that saw no event within its slice.
	// A Session returns it from NextCandidate and Accept when the wait expires
	// without an event.
	ErrTimeout = errors.New("platformbluetooth: no event in time")
	// ErrSession reports an operation without a radio session.
	ErrSession = errors.New("platformbluetooth: the radio session is not started")
	// ErrCandidate reports a candidate that is missing or gone.
	ErrCandidate = errors.New("platformbluetooth: the candidate is gone")
	// ErrConfig reports an argument above a frozen limit.
	ErrConfig = errors.New("platformbluetooth: invalid argument")
)

// Config configures one radio session.
type Config struct {
	// Metadata is the initial metadata record of the peripheral.
	Metadata []byte
	// Advertise publishes the service UUID on the peripheral.
	Advertise bool
}

// Candidate is one peer found by a discovery burst.
type Candidate struct {
	// ID identifies the candidate inside the backend. It is not a hardware
	// address and is not persisted.
	ID string
	// Metadata is the raw metadata record read from the peer.
	Metadata []byte
}

// Platform is the radio of a build. It reports the radio state without opening
// it and starts one session on demand.
type Platform interface {
	// State returns the radio state snapshot.
	State() ports.BluetoothState
	// Capability reports whether the platform provides a radio without
	// opening it.
	Capability() ports.BluetoothState
	// Open starts a radio session and publishes the service. It is bounded by
	// ctx.
	Open(ctx context.Context, cfg Config) (Session, error)
}

// Session is one radio session. Every call into it is synchronous, so the
// implementation owns the queues between the framework callbacks and Go.
type Session interface {
	// SetMetadata replaces the advertised metadata record.
	SetMetadata(metadata []byte) error
	// StartScan starts the central discovery of the service.
	StartScan() error
	// StopScan stops the central discovery.
	StopScan() error
	// NextCandidate returns one candidate or ErrTimeout.
	NextCandidate(wait time.Duration) (Candidate, error)
	// Connect opens a link to the peer with the given backend ID.
	Connect(ctx context.Context, id string) (Link, error)
	// Accept returns one link a peer opened or ErrTimeout.
	Accept(wait time.Duration) (Link, error)
	// Close stops the session and closes every link.
	Close() error
}

// Link is one open GATT connection. It is the bearer of one link.
type Link interface {
	corebt.Bearer
	// ID returns the stable in-process identity of the peer.
	ID() string
}

// availability reports why the state cannot serve a session.
func availability(state ports.BluetoothState) error {
	switch {
	case !state.Supported:
		return ports.ErrBluetoothUnsupported
	case state.Permission == ports.PermissionDenied:
		return ports.ErrBluetoothPermission
	case state.Adapter == ports.AdapterOff:
		return ports.ErrBluetoothOff
	default:
		return nil
	}
}

// clampMTU keeps the negotiated ATT payload inside the frozen range.
func clampMTU(mtu int) int {
	switch {
	case mtu < corebt.MinMTU:
		return corebt.MinMTU
	case mtu > corebt.MaxMTU:
		return corebt.MaxMTU
	default:
		return mtu
	}
}
