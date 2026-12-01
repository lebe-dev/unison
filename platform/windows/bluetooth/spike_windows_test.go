//go:build windows && btspike

package bluetooth

import (
	"context"
	"os"
	"testing"
	"time"
)

// itemRun measures one gate item and returns its result document.
type itemRun func(context.Context, options, func(string, ...any)) (document, error)

// runItem runs one item, writes its result file and reports the outcome. The
// file is written even when the item fails, so a partial run still carries the
// numbers that the host produced.
func runItem(t *testing.T, item string, run itemRun, budget time.Duration) {
	t.Helper()
	if os.Getenv("BTSPIKE_HARDWARE") != "1" {
		t.Skip("set BTSPIKE_HARDWARE=1 to run against the local adapter")
	}
	opts := loadOptions()
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()

	doc, err := run(ctx, opts, t.Logf)
	path, writeErr := writeDocument(opts.resultDir, "T43-"+item+".json", doc)
	if writeErr != nil {
		t.Errorf("write result: %v", writeErr)
	} else {
		t.Logf("btspike: wrote %s", path)
	}
	if err != nil {
		t.Fatalf("%s: %v", item, err)
	}
}

// TestT43Environment records the OS build, the adapter and the role flags.
func TestT43Environment(t *testing.T) {
	runItem(t, "environment", runEnvironment, time.Minute)
}

// TestT43Advertise starts the advertisement and reports what the local watcher
// receives of it.
func TestT43Advertise(t *testing.T) {
	runItem(t, "advertise", runAdvertise, 2*time.Minute)
}

// TestT43PeripheralServe serves a central peer that connects to the Windows
// peripheral. The peer must scan, connect and run both transfers itself.
func TestT43PeripheralServe(t *testing.T) {
	runItem(t, "peripheral-serve", runPeripheralServe, 30*time.Minute)
}

// TestT43Central measures the Windows central role: the scan, five connect
// cycles, 64 KiB of text in both directions and three reconnects.
func TestT43Central(t *testing.T) {
	runItem(t, "central", runCentral, 20*time.Minute)
}

// TestT43Bulk measures the informational 1 MiB transfer.
func TestT43Bulk(t *testing.T) {
	runItem(t, "bulk-1mib", runBulk, 25*time.Minute)
}

// TestT43AdapterCycle measures the reconnect after the owner cycles the radio.
func TestT43AdapterCycle(t *testing.T) {
	runItem(t, "adapter-cycle", runAdapterCycle, 10*time.Minute)
}

// TestT43LockScreen measures whether the link survives a workstation lock.
func TestT43LockScreen(t *testing.T) {
	runItem(t, "lock-screen", runLockScreen, 10*time.Minute)
}

// TestT43Packaging proves the unpackaged path of the provider, the watcher and
// the advertisement.
func TestT43Packaging(t *testing.T) {
	runItem(t, "packaging", runPackaging, 3*time.Minute)
}
