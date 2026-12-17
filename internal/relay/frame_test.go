package relay

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"testing"

	relayv1 "github.com/lebe-dev/unison/proto/unison/relay/v1"
)

// TestParseFrameBounds checks the empty, oversized and malformed frames.
func TestParseFrameBounds(t *testing.T) {
	if _, err := parseFrame(nil, 100); !errors.Is(err, errMalformedFrame) {
		t.Fatalf("empty frame: got %v, want %v", err, errMalformedFrame)
	}
	if _, err := parseFrame([]byte("frame"), 2); !errors.Is(err, errFrameTooLarge) {
		t.Fatalf("oversized frame: got %v, want %v", err, errFrameTooLarge)
	}
	if _, err := parseFrame([]byte{0x0a, 0x10, 0x01}, 100); !errors.Is(err, errMalformedFrame) {
		t.Fatalf("malformed frame: got %v, want %v", err, errMalformedFrame)
	}

	data, err := marshalFrame(&relayv1.Frame{Body: &relayv1.Frame_Close{
		Close: &relayv1.Close{Status: relayv1.RelayStatus_RELAY_STATUS_UNAUTHORIZED},
	}})
	if err != nil {
		t.Fatalf("marshal frame: %v", err)
	}
	frame, err := parseFrame(data, len(data))
	if err != nil {
		t.Fatalf("parse frame: %v", err)
	}
	if got := frame.GetClose().GetStatus(); got != relayv1.RelayStatus_RELAY_STATUS_UNAUTHORIZED {
		t.Fatalf("close status: got %v, want unauthorized", got)
	}
}

// TestReadStreamFrameRejectsOversizedLength checks that a declared length above
// the limit is refused before the payload is read or allocated.
func TestReadStreamFrameRejectsOversizedLength(t *testing.T) {
	var head [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(head[:], uint64(maxRegisterBytes)+1)
	reader := bufio.NewReader(bytes.NewReader(head[:n]))

	if _, err := readStreamFrame(reader, maxRegisterBytes); !errors.Is(err, errFrameTooLarge) {
		t.Fatalf("oversized length: got %v, want %v", err, errFrameTooLarge)
	}

	malformed := bytes.Repeat([]byte{0x80}, 10)
	if _, err := readStreamFrame(bufio.NewReader(bytes.NewReader(malformed)), maxRegisterBytes); err == nil {
		t.Fatal("accepted a varint above 64 bits")
	}

	truncated := bytes.NewBuffer([]byte{0x04, 0x01})
	if _, err := readStreamFrame(bufio.NewReader(truncated), maxRegisterBytes); err == nil {
		t.Fatal("accepted a truncated stream frame")
	}
}
