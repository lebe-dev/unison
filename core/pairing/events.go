package pairing

import (
	"github.com/lebe-dev/unison/core/model"
)

// EventKind classifies a pairing event.
type EventKind uint8

// Pairing events.
const (
	// EventCandidate reports a device that is open for pairing on the local
	// network. The address is passed to Dial.
	EventCandidate EventKind = iota + 1
	// EventRequest reports a device that asked to pair. The SAS is ready and
	// the user must confirm or reject it.
	EventRequest
	// EventPaired reports a completed pairing. Both devices are written to the
	// trust store.
	EventPaired
	// EventFailed reports an exchange that ended without a new peer.
	EventFailed
	// EventClosed reports that the window is closed and its listener is gone.
	EventClosed
)

// String returns the name of the event kind.
func (k EventKind) String() string {
	switch k {
	case EventCandidate:
		return "candidate"
	case EventRequest:
		return "request"
	case EventPaired:
		return "paired"
	case EventFailed:
		return "failed"
	case EventClosed:
		return "closed"
	default:
		return "unknown"
	}
}

// Method tells how a pairing exchange was started.
type Method uint8

// Pairing methods.
const (
	// MethodSAS is a pairing that both devices confirm by comparing a short
	// authentication string.
	MethodSAS Method = iota + 1
	// MethodQR is a pairing that starts with the code of one device. The
	// scanning device accepted by reading the code, so only the device that
	// shows the code asks its user.
	MethodQR
)

// String returns the name of the method.
func (m Method) String() string {
	switch m {
	case MethodSAS:
		return "sas"
	case MethodQR:
		return "qr"
	default:
		return "unknown"
	}
}

// Event is what the pairing window reports to the UI.
type Event struct {
	// Kind is the type of the event.
	Kind EventKind
	// Method tells how the exchange was started, set on the events of an
	// exchange.
	Method Method
	// Addr is the candidate address, set on EventCandidate.
	Addr string
	// Bearer is the transport of the candidate, set on EventCandidate.
	Bearer Bearer
	// TXT is the candidate service metadata, set on EventCandidate.
	TXT map[string]string
	// DeviceID identifies the peer of a request or of a result.
	DeviceID model.DeviceID
	// Name is the display name of the peer.
	Name string
	// Platform is the operating system of the peer.
	Platform model.Platform
	// Role is the role the initiating device proposed. Both devices store it.
	Role model.Role
	// SAS is the short authentication string to show, set on EventRequest.
	SAS SAS
	// ProtocolVersion is the protocol version of the peer, set on EventFailed
	// when Err is ErrIncompatibleVersion.
	ProtocolVersion uint32
	// ProtocolNewer reports that the peer speaks a newer protocol version, so
	// this device needs an update.
	ProtocolNewer bool
	// ProtocolOlder reports that the peer speaks an older protocol version, so
	// that device needs an update.
	ProtocolOlder bool
	// Err reports why an exchange failed, set on EventFailed.
	Err error
}
