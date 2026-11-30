//go:build darwin && cgo && btspike

package btspike

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

// TestDarwinCentral measures the central path against an external peripheral of
// the shared service. It runs only when BTSPIKE_HARDWARE is set and a peer is
// available.
func TestDarwinCentral(t *testing.T) {
	enabled, cleanup := hardwareEnabled()
	if !enabled {
		t.Skip("set BTSPIKE_HARDWARE=1 to run against the local controller")
	}
	defer cleanup()
	opts := DefaultCentralOptions()
	// The whole hardware test has a bounded budget, so an absent peer ends the
	// run instead of the Go test timeout.
	budget := 60 * time.Second
	if value := os.Getenv("BTSPIKE_PEER_WAIT"); value != "" {
		wait, err := time.ParseDuration(value)
		if err != nil {
			t.Fatalf("BTSPIKE_PEER_WAIT: %v", err)
		}
		budget = wait
	}
	opts.PeerWait = budget
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()

	report, err := RunCentral(ctx, opts, t.Logf)
	if errors.Is(err, ErrNoPeer) {
		t.Skipf("no peer: %v", err)
	}
	path := os.Getenv("BTSPIKE_RESULT")
	if path == "" {
		path = "/tmp/unison-t04-central.json"
	}
	if writeErr := report.WriteFile(path); writeErr != nil {
		t.Errorf("write report: %v", writeErr)
	} else {
		t.Logf("btspike: wrote %s", path)
	}
	if err != nil {
		t.Fatalf("central run: %v", err)
	}
	if report.Uplink.Fragments == 0 || report.Downlink.Fragments == 0 {
		t.Fatalf("uplink %d fragments, downlink %d fragments", report.Uplink.Fragments, report.Downlink.Fragments)
	}
	if !report.Downlink.Intact {
		t.Errorf("downlink is not intact: %d bytes, sha256 %s, want %s",
			report.Downlink.PayloadBytes, report.Downlink.SHA256, report.Downlink.ExpectedSHA256)
	}
}
