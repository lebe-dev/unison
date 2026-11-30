//go:build !btspike

package bluetooth

import (
	"context"
	"errors"
	"fmt"
	"time"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
)

// Timeouts of the bridge. They bound one call into the platform layer, never a
// whole operation: the caller deadline is applied on top.
const (
	// openTimeout bounds the start of the two managers and the first
	// advertisement.
	openTimeout = 10 * time.Second
	// connectTimeout bounds the GATT setup of one outgoing link.
	connectTimeout = 15 * time.Second
	// readSlice is how long one read waits for a fragment before the caller
	// checks its context.
	readSlice = 250 * time.Millisecond
	// writeSlice is how long one write waits for room at the controller.
	writeSlice = 500 * time.Millisecond
	// candidateWait is how long one discovery pump waits for a candidate.
	candidateWait = 250 * time.Millisecond
	// acceptWait is how long one accept waits for an incoming link.
	acceptWait = 250 * time.Millisecond
	// stateInterval is how often a running session checks the radio state.
	stateInterval = time.Second
	// scanBuffer bounds the candidates waiting for one reader.
	scanBuffer = 16
)

// Errors of the platform layer.
var (
	// errTimeout reports a bridge call that saw no event within its slice.
	errTimeout = errors.New("darwin/bluetooth: no event in time")
	// errSession reports an operation without a radio session.
	errSession = errors.New("darwin/bluetooth: the radio session is not started")
	// errCandidate reports a candidate that is missing or gone.
	errCandidate = errors.New("darwin/bluetooth: the candidate is gone")
	// errConfig reports an argument above a frozen limit.
	errConfig = errors.New("darwin/bluetooth: invalid argument")
)

// Bridge status codes. They are the values of the C bridge header.
const (
	statusOK          = 0
	statusClosed      = -1
	statusTimeout     = -2
	statusBusy        = -3
	statusOff         = -4
	statusPermission  = -5
	statusUnsupported = -6
	statusLink        = -7
)

// Bridge radio states. They are the values of the C bridge header.
const (
	bridgeUnknown      = 0
	bridgeOff          = 1
	bridgeOn           = 2
	bridgeUnsupported  = 3
	bridgeUnauthorized = 4
	bridgeResetting    = 5
)

// platformConfig configures one radio session.
type platformConfig struct {
	// Metadata is the initial metadata record of the peripheral.
	Metadata []byte
	// Advertise publishes the service UUID on the peripheral.
	Advertise bool
}

// candidate is one peer found by a discovery burst.
type candidate struct {
	id       string
	metadata []byte
}

// platform is the radio of the build. The CoreBluetooth bridge implements it on
// macOS; other builds report an unsupported radio.
type platform interface {
	// State returns the radio state snapshot.
	State() ports.BluetoothState
	// Open starts a radio session and publishes the service. It is bounded by
	// ctx.
	Open(ctx context.Context, cfg platformConfig) (platformSession, error)
}

// platformSession is one radio session. Every call into it is synchronous, so
// the implementation owns the queues between the framework callbacks and Go.
type platformSession interface {
	// SetMetadata replaces the advertised metadata record.
	SetMetadata(metadata []byte) error
	// StartScan starts the central discovery of the service.
	StartScan() error
	// StopScan stops the central discovery.
	StopScan() error
	// NextCandidate returns one candidate or errTimeout.
	NextCandidate(wait time.Duration) (candidate, error)
	// Connect opens a link to the peer with the given backend ID.
	Connect(ctx context.Context, id string) (platformLink, error)
	// Accept returns one link a peer opened or errTimeout.
	Accept(wait time.Duration) (platformLink, error)
	// Close stops the session and closes every link.
	Close() error
}

// platformLink is one open GATT connection. It is the bearer of one link.
type platformLink interface {
	corebt.Bearer
	// ID returns the stable in-process identity of the peer.
	ID() string
}

// statusError maps a bridge status to the error of the port.
func statusError(status int) error {
	switch status {
	case statusOK:
		return nil
	case statusClosed:
		return corebt.ErrClosed
	case statusTimeout:
		return errTimeout
	case statusBusy:
		return ports.ErrBluetoothBusy
	case statusOff:
		return ports.ErrBluetoothOff
	case statusPermission:
		return ports.ErrBluetoothPermission
	case statusUnsupported:
		return ports.ErrBluetoothUnsupported
	case statusLink:
		return corebt.ErrLinkLost
	default:
		return fmt.Errorf("darwin/bluetooth: radio status %d", status)
	}
}

// stateFromBridge combines the two manager states into the port state. The
// peripheral role is mandatory for the bearer, so an adapter that provides only
// one of the roles is not usable.
func stateFromBridge(central, peripheral int) ports.BluetoothState {
	switch {
	case central == bridgeUnsupported || peripheral == bridgeUnsupported:
		return ports.BluetoothState{Detail: "bluetooth is not supported"}
	case central == bridgeUnauthorized || peripheral == bridgeUnauthorized:
		return ports.BluetoothState{
			Supported:  true,
			Permission: ports.PermissionDenied,
			Detail:     "bluetooth permission is denied",
		}
	}
	state := ports.BluetoothState{Supported: true, Permission: ports.PermissionGranted}
	switch {
	case central == bridgeOn && peripheral == bridgeOn:
		state.Adapter = ports.AdapterOn
	case central == bridgeOff || peripheral == bridgeOff:
		state.Adapter = ports.AdapterOff
		state.Detail = "bluetooth is off"
	}
	return state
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

// boundedDeadline returns the call timeout for an operation, shortened by the
// caller deadline when there is one.
func boundedDeadline(ctx context.Context, limit time.Duration) time.Duration {
	if ctx != nil {
		if deadline, ok := ctx.Deadline(); ok {
			if left := time.Until(deadline); left < limit {
				limit = left
			}
		}
	}
	if limit <= 0 {
		return 0
	}
	return limit
}

// sliceMillis rounds a duration up to at least one millisecond for the bridge,
// which counts its waits in milliseconds.
func sliceMillis(d time.Duration) int {
	ms := (d + time.Millisecond - 1) / time.Millisecond
	if ms < 1 {
		return 1
	}
	return int(ms)
}
