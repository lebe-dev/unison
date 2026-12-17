package relay

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
	"testing"

	relayv1 "github.com/lebe-dev/unison/proto/unison/relay/v1"
)

// TestLimitsOfValidatesTheRelayAnswer checks the limits of a registration and
// the refusal error.
func TestLimitsOfValidatesTheRelayAnswer(t *testing.T) {
	rejected := &rejectedError{status: relayv1.RelayStatus_RELAY_STATUS_QUOTA_EXCEEDED}
	if _, err := limitsOf(&relayv1.RegisterResult{Status: relayv1.RelayStatus_RELAY_STATUS_QUOTA_EXCEEDED}); !errors.Is(err, ErrRejected) {
		t.Fatalf("rejected registration: got %v, want %v", err, ErrRejected)
	} else if !strings.Contains(err.Error(), statusName(rejected.status)) {
		t.Fatalf("refusal error does not name the status: %v", err)
	}
	if !errors.Is(rejected, ErrRejected) {
		t.Fatal("a refusal does not match ErrRejected")
	}

	bad := []struct {
		name   string
		result *relayv1.RegisterResult
	}{
		{
			name: "missing limits",
			result: &relayv1.RegisterResult{
				Status: relayv1.RelayStatus_RELAY_STATUS_OK,
			},
		},
		{
			name:   "zero datagrams",
			result: okResult(&relayv1.Limits{MaxDatagramBytes: 0, MaxMailboxes: 8}),
		},
		{
			name:   "datagrams above bound",
			result: okResult(&relayv1.Limits{MaxDatagramBytes: maxRelayDatagrams + 1, MaxMailboxes: 8}),
		},
		{
			name:   "zero mailboxes",
			result: okResult(&relayv1.Limits{MaxDatagramBytes: 1400, MaxMailboxes: 0}),
		},
		{
			name:   "mailboxes above bound",
			result: okResult(&relayv1.Limits{MaxDatagramBytes: 1400, MaxMailboxes: maxMailboxes + 1}),
		},
	}
	for _, test := range bad {
		t.Run(test.name, func(t *testing.T) {
			if _, err := limitsOf(test.result); !errors.Is(err, errMalformedFrame) {
				t.Fatalf("got %v, want %v", err, errMalformedFrame)
			}
		})
	}

	reg, err := registrationOf(okResult(&relayv1.Limits{
		MaxDatagramBytes: 1400,
		MaxMailboxes:     16,
		RatePerSecond:    200,
		RateBurst:        400,
		MailboxUpdates:   true,
	}))
	if err != nil {
		t.Fatalf("valid registration: %v", err)
	}
	if !reg.Limits.Updates || reg.Limits.MaxMailboxes != 16 || reg.Limits.MaxDatagramBytes != 1400 {
		t.Fatalf("limits: got %+v", reg.Limits)
	}
	if reg.ProtocolVersion != unsetProtocolVersion {
		t.Fatalf("unset protocol version: got %d, want %d", reg.ProtocolVersion, unsetProtocolVersion)
	}

	reg, err = registrationOf(&relayv1.RegisterResult{
		Status:          relayv1.RelayStatus_RELAY_STATUS_OK,
		Limits:          &relayv1.Limits{MaxDatagramBytes: 1400, MaxMailboxes: 8},
		ProtocolVersion: 7,
	})
	if err != nil {
		t.Fatalf("versioned registration: %v", err)
	}
	if reg.ProtocolVersion != 7 {
		t.Fatalf("protocol version: got %d, want 7", reg.ProtocolVersion)
	}
}

// okResult returns a successful registration result with the given limits.
func okResult(limits *relayv1.Limits) *relayv1.RegisterResult {
	return &relayv1.RegisterResult{
		Status: relayv1.RelayStatus_RELAY_STATUS_OK,
		Limits: limits,
	}
}

// TestReadStreamFrameChecksTheLength checks the stream framing of the client
// before it allocates a payload.
func TestReadStreamFrameChecksTheLength(t *testing.T) {
	data, err := marshalFrame(registerFrame("token", []ID{{1}}))
	if err != nil {
		t.Fatalf("marshal registration: %v", err)
	}
	var stream bytes.Buffer
	if err := writeStreamFrame(&stream, data); err != nil {
		t.Fatalf("write registration: %v", err)
	}
	frame, err := readStreamFrame(&stream, maxRegisterBytes)
	if err != nil {
		t.Fatalf("read registration: %v", err)
	}
	if string(frame.GetRegister().GetToken()) != "token" {
		t.Fatal("the registration frame did not round trip")
	}

	var head [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(head[:], uint64(maxRegisterBytes)+1)
	if _, err := readStreamFrame(bytes.NewReader(head[:n]), maxRegisterBytes); !errors.Is(err, errFrameTooLarge) {
		t.Fatalf("oversized length: got %v, want %v", err, errFrameTooLarge)
	}

	malformed := bytes.Repeat([]byte{0x80}, 10)
	if _, err := readStreamFrame(bytes.NewReader(malformed), maxRegisterBytes); !errors.Is(err, errMalformedFrame) {
		t.Fatalf("malformed varint: got %v, want %v", err, errMalformedFrame)
	}

	if _, err := readStreamFrame(bytes.NewReader([]byte{0x04, 0x01}), maxRegisterBytes); err == nil {
		t.Fatal("accepted a truncated stream frame")
	}
}
