//go:build btspike

package btspike

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lebe-dev/unison/core/bluetooth"
)

func TestSpikeHarness(t *testing.T) {
	harness := DefaultHarness()
	report := harness.Run(t)

	if report.Schema != SchemaVersion {
		t.Fatalf("schema %d, want %d", report.Schema, SchemaVersion)
	}
	if !report.Harness.Simulated {
		t.Fatal("the harness should report simulated timings")
	}
	if len(report.Scenarios) != len(harness.Matrix) {
		t.Fatalf("%d scenarios, want %d", len(report.Scenarios), len(harness.Matrix))
	}
	for _, scenario := range report.Scenarios {
		t.Logf("btspike: mtu %d: connect p50 %.3f ms p95 %.3f ms, %.3f KiB/s, %d fragments, peak queue %d bytes, peak reassembly %d bytes, disconnect %.3f ms",
			scenario.ATTMtu, scenario.Connect.P50MS, scenario.Connect.P95MS, scenario.Transfer.ThroughputKiBS,
			scenario.Transfer.Fragments, scenario.PeakQueuedBytes, scenario.PeakReassemblyBytes, scenario.DisconnectMS)
		if scenario.Corrupted {
			t.Errorf("mtu %d: corrupted payload", scenario.ATTMtu)
		}
		if scenario.Transfer.PayloadBytes != harness.PayloadBytes {
			t.Errorf("mtu %d: %d bytes, want %d", scenario.ATTMtu, scenario.Transfer.PayloadBytes, harness.PayloadBytes)
		}
		if scenario.Transfer.ThroughputKiBS <= 0 {
			t.Errorf("mtu %d: throughput %v", scenario.ATTMtu, scenario.Transfer.ThroughputKiBS)
		}
		if scenario.Connect.Samples != harness.ConnectRuns || scenario.Connect.P95MS < scenario.Connect.P50MS {
			t.Errorf("mtu %d: connect %+v", scenario.ATTMtu, scenario.Connect)
		}
		if scenario.PeakReassemblyBytes > bluetooth.DefaultMaxBytes {
			t.Errorf("mtu %d: reassembly %d bytes above the limit", scenario.ATTMtu, scenario.PeakReassemblyBytes)
		}
		if scenario.PeakQueuedBytes > bluetooth.MaxFragmentBatchBytes {
			t.Errorf("mtu %d: queue %d bytes above the bound", scenario.ATTMtu, scenario.PeakQueuedBytes)
		}
		if scenario.PayloadSHA256 == "" {
			t.Errorf("mtu %d: no payload hash", scenario.ATTMtu)
		}
	}

	if report.TwoPeers.ATTMtu != 244 {
		t.Fatalf("two peers at mtu %d", report.TwoPeers.ATTMtu)
	}
	if len(report.TwoPeers.Peers) != 2 {
		t.Fatalf("%d peers, want 2", len(report.TwoPeers.Peers))
	}
	if report.TwoPeers.Corrupted {
		t.Error("two peers: corrupted payload")
	}
	for peer, result := range report.TwoPeers.Peers {
		if result.ThroughputKiBS <= 0 || result.Fragments == 0 {
			t.Errorf("peer %d: %+v", peer, result)
		}
	}

	path := os.Getenv("BTSPIKE_RESULT")
	if path == "" {
		path = filepath.Join(t.TempDir(), "btspike-results.json")
	}
	if err := report.WriteFile(path); err != nil {
		t.Fatalf("write report: %v", err)
	}
	t.Logf("btspike: wrote %s", path)
}

func TestLinkQueueReturnsError(t *testing.T) {
	model := DefaultModel()
	model.QueueBytes = 64
	model.QueueWait = 50 * time.Millisecond
	link, err := NewLink(bluetooth.MinMTU, model)
	if err != nil {
		t.Fatalf("link: %v", err)
	}
	defer func() { _ = link.Close() }()

	client := link.Bearer(ClientSide)
	server := link.Bearer(ServerSide)
	fragment := make([]byte, bluetooth.MinMTU)
	var writeErr error
	for range 10 {
		if writeErr = client.WriteFragment(context.Background(), fragment); writeErr != nil {
			break
		}
	}
	if !errors.Is(writeErr, bluetooth.ErrQueueFull) {
		t.Fatalf("full queue: %v", writeErr)
	}
	if stats := link.Stats(); stats.PeakQueueBytes > model.QueueBytes {
		t.Fatalf("peak queue %d bytes above the limit", stats.PeakQueueBytes)
	}

	if _, err := server.ReadFragment(context.Background()); err != nil {
		t.Fatalf("read: %v", err)
	}
	if err := client.WriteFragment(context.Background(), fragment); err != nil {
		t.Fatalf("write after a read: %v", err)
	}
}

func TestLinkCloseStopsReads(t *testing.T) {
	link, err := NewLink(244, DefaultModel())
	if err != nil {
		t.Fatalf("link: %v", err)
	}
	server := link.Bearer(ServerSide)
	if err := link.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := server.ReadFragment(ctx); !errors.Is(err, bluetooth.ErrClosed) {
		t.Fatalf("read after close: %v", err)
	}
	if err := link.Bearer(ClientSide).WriteFragment(context.Background(), make([]byte, 20)); !errors.Is(err, bluetooth.ErrClosed) {
		t.Fatalf("write after close: %v", err)
	}
}

func TestLinkRejectsUnsupportedMTU(t *testing.T) {
	for _, mtu := range []int{bluetooth.MinMTU - 1, bluetooth.MaxMTU + 1} {
		if _, err := NewLink(mtu, DefaultModel()); err == nil {
			t.Fatalf("mtu %d: accepted", mtu)
		}
	}
}

func TestClock(t *testing.T) {
	clock := NewClock()
	if clock.Now() != 0 {
		t.Fatalf("a new clock reads %v", clock.Now())
	}
	start := clock.Now()
	clock.Advance(3 * time.Millisecond)
	if got := clock.Since(start); got != 3*time.Millisecond {
		t.Fatalf("since %v", got)
	}
	if got := clock.Time().Sub(time.Unix(0, 0)); got != 3*time.Millisecond {
		t.Fatalf("time %v", got)
	}
}
