//go:build darwin && cgo && btspike

package btspike

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/lebe-dev/unison/core/bluetooth"
)

// MarkerFile enables a hardware run for a bundle that launchd starts without
// the environment of the shell.
const MarkerFile = "/tmp/unison-btspike-hardware"

// MarkerTTL bounds the age of the marker. A stale marker must not enable a
// hardware run on an unattended machine.
const MarkerTTL = 15 * time.Minute

// hardwareEnabled reports whether the run may touch the local controller, and
// returns a cleanup that consumes the marker when it was used.
func hardwareEnabled() (bool, func()) {
	if os.Getenv("BTSPIKE_HARDWARE") == "1" || slices.Contains(os.Args, "-btspike-hardware") {
		return true, func() {}
	}
	info, err := os.Stat(MarkerFile)
	if err != nil || time.Since(info.ModTime()) > MarkerTTL {
		return false, func() {}
	}
	value, err := os.ReadFile(MarkerFile)
	if err != nil || strings.TrimSpace(string(value)) != "btspike-hardware" {
		return false, func() {}
	}
	return true, func() { _ = os.Remove(MarkerFile) }
}

// TestDarwinHarness measures a real CoreBluetooth link. It needs a local
// controller whose peer is reachable, and it runs only when BTSPIKE_HARDWARE is
// set.
func TestDarwinHarness(t *testing.T) {
	enabled, cleanup := hardwareEnabled()
	if !enabled {
		t.Skip("set BTSPIKE_HARDWARE=1 or pass -btspike-hardware to run against the local controller")
	}
	defer cleanup()

	measure, err := MeasureDarwinLink()
	if err != nil {
		t.Fatalf("measure link: %v", err)
	}
	t.Logf("link: att payload %d, central write length %d, peer payload %d, setup %s",
		measure.MTU, measure.MaxWrite, measure.PeerPayload, measure.Setup)

	harness := DefaultHarness()
	harness.Matrix = []int{measure.MTU}
	report := harness.RunLinks(t, DarwinFactory(measure.MTU))

	if len(report.Scenarios) != 1 {
		t.Fatalf("%d scenarios, want 1", len(report.Scenarios))
	}
	scenario := report.Scenarios[0]
	t.Logf("btspike: mtu %d: connect p50 %.3f ms p95 %.3f ms, %.3f KiB/s, %d fragments, peak reassembly %d bytes",
		scenario.ATTMtu, scenario.Connect.P50MS, scenario.Connect.P95MS, scenario.Transfer.ThroughputKiBS,
		scenario.Transfer.Fragments, scenario.PeakReassemblyBytes)
	if scenario.Corrupted {
		t.Errorf("mtu %d: corrupted payload", scenario.ATTMtu)
	}
	if scenario.Transfer.PayloadBytes != harness.PayloadBytes {
		t.Errorf("%d bytes arrived, want %d", scenario.Transfer.PayloadBytes, harness.PayloadBytes)
	}
	if scenario.PeakReassemblyBytes > bluetooth.DefaultMaxBytes {
		t.Errorf("reassembly %d bytes above the limit", scenario.PeakReassemblyBytes)
	}
	if report.TwoPeers.NotMeasured == "" && len(report.TwoPeers.Peers) != 2 {
		t.Errorf("two peers: %d rows and no reason", len(report.TwoPeers.Peers))
	}

	path := os.Getenv("BTSPIKE_RESULT")
	if path == "" {
		path = filepath.Join(t.TempDir(), "btspike-darwin.json")
	}
	if err := report.WriteFile(path); err != nil {
		t.Fatalf("write report: %v", err)
	}
	t.Logf("btspike: wrote %s", path)
}

// TestDarwinFactoryRejectsAnotherPayload checks that a link is opened only for
// the ATT payload the controller negotiated.
func TestDarwinFactoryRejectsAnotherPayload(t *testing.T) {
	factory := DarwinFactory(244)
	if _, err := factory(20); !errors.Is(err, ErrLinkUnavailable) {
		t.Fatalf("open 20 bytes on a 244-byte link: %v", err)
	}
}

// TestHarnessRecordsUnavailablePeer checks that the two-peer phase records a
// scenario a factory cannot open instead of failing the run.
func TestHarnessRecordsUnavailablePeer(t *testing.T) {
	harness := DefaultHarness()
	harness.Matrix = []int{20}
	harness.ConnectRuns = 1
	harness.PayloadBytes = 4096
	report := harness.RunLinks(t, func(mtu int) (Pair, error) {
		if mtu != 20 {
			return Pair{}, ErrLinkUnavailable
		}
		return harness.InMemory()(mtu)
	})
	if report.TwoPeers.NotMeasured == "" {
		t.Fatal("two peers: no reason for the missing measurement")
	}
	if len(report.TwoPeers.Peers) != 0 {
		t.Fatalf("two peers: %d rows", len(report.TwoPeers.Peers))
	}
	if len(report.Scenarios) != 1 || report.Scenarios[0].Corrupted {
		t.Fatalf("scenarios: %+v", report.Scenarios)
	}
}

// TestWallClockFollowsTheHost checks that a hardware run reports wall time.
func TestWallClockFollowsTheHost(t *testing.T) {
	clock, stop := wallClock()
	start := clock.Now()
	time.Sleep(20 * time.Millisecond)
	elapsed := clock.Since(start)
	stop()
	if elapsed < 15*time.Millisecond || elapsed > 500*time.Millisecond {
		t.Fatalf("clock advanced by %s", elapsed)
	}
}

// TestHardwareMarker checks that only a fresh marker with the explicit intent
// enables a hardware run, and that the run consumes it.
func TestHardwareMarker(t *testing.T) {
	t.Setenv("BTSPIKE_HARDWARE", "")
	_ = os.Remove(MarkerFile)
	defer func() { _ = os.Remove(MarkerFile) }()

	if enabled, _ := hardwareEnabled(); enabled {
		t.Fatal("no marker: hardware is enabled")
	}
	if err := os.WriteFile(MarkerFile, []byte("something-else\n"), 0o600); err != nil {
		t.Fatalf("write marker: %v", err)
	}
	if enabled, _ := hardwareEnabled(); enabled {
		t.Fatal("marker without the intent: hardware is enabled")
	}
	if err := os.WriteFile(MarkerFile, []byte("btspike-hardware\n"), 0o600); err != nil {
		t.Fatalf("write marker: %v", err)
	}
	old := time.Now().Add(-MarkerTTL - time.Minute)
	if err := os.Chtimes(MarkerFile, old, old); err != nil {
		t.Fatalf("age marker: %v", err)
	}
	if enabled, _ := hardwareEnabled(); enabled {
		t.Fatal("stale marker: hardware is enabled")
	}
	if err := os.WriteFile(MarkerFile, []byte("btspike-hardware\n"), 0o600); err != nil {
		t.Fatalf("write marker: %v", err)
	}
	enabled, cleanup := hardwareEnabled()
	if !enabled {
		t.Fatal("fresh marker: hardware is disabled")
	}
	cleanup()
	if _, err := os.Stat(MarkerFile); !os.IsNotExist(err) {
		t.Fatalf("marker was not consumed: %v", err)
	}
}
