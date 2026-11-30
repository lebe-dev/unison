//go:build darwin && cgo && !btspike && bluetoothhw

package bluetooth

import (
	"bytes"
	"context"
	"fmt"
	"math/rand/v2"
	"net"
	"testing"
	"time"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
)

// Defaults of the hardware smoke.
const (
	// smokeBytes is the amount of text each direction carries.
	smokeBytes = 64 << 10
	// smokeDatagram is the datagram size of the transfer, so every datagram is
	// fragmented at the ATT payload of the link.
	smokeDatagram = corebt.MaxDatagramSize
	// smokeTimeout bounds the whole run.
	smokeTimeout = 3 * time.Minute
)

// TestHardwareLoopback transfers 64 KiB of text in both directions over one
// link of the production backend. The central and the peripheral role of the
// run are the two ends of one loopback connection, which is how macOS pairs a
// process with itself.
//
// The test needs a Bluetooth grant for the signing identity of the test
// bundle, so it runs only through a signed bundle:
//
//	go test -c -tags bluetoothhw -o bin/bluetoothhw.test ./platform/darwin/bluetooth
//
// Copy the binary into a signed app bundle with an
// NSBluetoothAlwaysUsageDescription, sign it, and run the test with
// -test.run TestHardwareLoopback.
func TestHardwareLoopback(t *testing.T) {
	backend := New()
	ctx, cancel := context.WithTimeout(context.Background(), smokeTimeout)
	defer cancel()

	if err := backend.Start(ctx, ports.BluetoothConfig{
		Metadata:  []byte{1, 0, 0},
		Advertise: true,
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer func() { _ = backend.Stop() }()
	t.Logf("radio: %+v", backend.State())

	candidates, err := backend.Scan(ctx)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	candidate, ok := waitForCandidate(t, candidates, []byte{1, 0, 0}, 30*time.Second)
	if !ok {
		t.Fatal("the peripheral did not find itself")
	}
	t.Logf("candidate %s", candidate.Addr)

	central, err := backend.Connect(ctx, candidate)
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer func() { _ = central.Close() }()

	acceptCtx, acceptCancel := context.WithTimeout(ctx, 10*time.Second)
	defer acceptCancel()
	peripheral, err := backend.Accept(acceptCtx)
	if err != nil {
		t.Fatalf("Accept: %v", err)
	}
	defer func() { _ = peripheral.Close() }()

	if central.MTU() != peripheral.MTU() {
		t.Fatalf("mtu: central %d, peripheral %d", central.MTU(), peripheral.MTU())
	}
	if central.MTU() < corebt.MinMTU || central.MTU() > corebt.MaxMTU {
		t.Fatalf("mtu %d outside the frozen range", central.MTU())
	}
	t.Logf("att payload %d", central.MTU())

	centralConn, err := central.OpenMain()
	if err != nil {
		t.Fatalf("central OpenMain: %v", err)
	}
	peripheralConn, err := peripheral.OpenMain()
	if err != nil {
		t.Fatalf("peripheral OpenMain: %v", err)
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = centralConn.SetReadDeadline(deadline)
		_ = peripheralConn.SetReadDeadline(deadline)
	}

	up := smokePayload(1)
	down := smokePayload(2)
	results := make(chan error, 2)
	go func() { results <- smokeTransfer(centralConn, peripheralConn, up) }()
	go func() { results <- smokeTransfer(peripheralConn, centralConn, down) }()
	for i := 0; i < 2; i++ {
		if err := <-results; err != nil {
			t.Fatalf("transfer: %v", err)
		}
	}
	t.Logf("transferred %d bytes in both directions", 2*smokeBytes)
}

// smokeTransfer writes a payload on one channel and reads it on the other.
func smokeTransfer(from, to net.PacketConn, payload []byte) error {
	done := make(chan error, 1)
	go func() {
		for offset := 0; offset < len(payload); offset += smokeDatagram {
			end := min(offset+smokeDatagram, len(payload))
			if _, err := from.WriteTo(payload[offset:end], nil); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()

	received := make([]byte, 0, len(payload))
	buf := make([]byte, smokeDatagram)
	for len(received) < len(payload) {
		n, _, err := to.ReadFrom(buf)
		if err != nil {
			return err
		}
		received = append(received, buf[:n]...)
	}
	if err := <-done; err != nil {
		return err
	}
	if !bytes.Equal(received, payload) {
		return fmt.Errorf("payload mismatch: %d bytes received", len(received))
	}
	return nil
}

// waitForCandidate returns the first candidate with the given metadata.
func waitForCandidate(t *testing.T, events <-chan ports.BluetoothCandidate, metadata []byte, wait time.Duration) (ports.BluetoothCandidate, bool) {
	t.Helper()
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		select {
		case candidate, ok := <-events:
			if !ok {
				return ports.BluetoothCandidate{}, false
			}
			if bytes.Equal(candidate.Metadata, metadata) {
				return candidate, true
			}
		case <-timer.C:
			return ports.BluetoothCandidate{}, false
		}
	}
}

// smokePayload returns a deterministic printable payload.
func smokePayload(seed uint64) []byte {
	payload := make([]byte, smokeBytes)
	random := rand.New(rand.NewPCG(seed, 1)) //nolint:gosec // A printable test payload.
	for i := range payload {
		payload[i] = byte('a' + random.IntN(26))
	}
	return payload
}
