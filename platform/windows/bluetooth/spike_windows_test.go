//go:build windows && btspike

package bluetooth

import (
	"os"
	"testing"
)

// runItem runs one shared gate item and reports its result file. The item
// table, the budget and the measurement live in the package, so the command
// front end runs exactly the same code.
func runItem(t *testing.T, name string) {
	t.Helper()
	if os.Getenv("BTSPIKE_HARDWARE") != "1" {
		t.Skip("set BTSPIKE_HARDWARE=1 to run against the local adapter")
	}
	path, err := RunItem(t.Context(), name, t.Logf)
	if path != "" {
		t.Logf("btspike: wrote %s", path)
	}
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

// TestT43Diag prints the ABI steps of the adapter activation. It runs without
// the hardware gate, because it reads no device data and starts no radio.
func TestT43Diag(t *testing.T) {
	if err := RunDiag(t.Context(), t.Logf); err != nil {
		t.Fatalf("diag: %v", err)
	}
}

// TestT43Environment records the OS build, the adapter and the role flags.
func TestT43Environment(t *testing.T) {
	runItem(t, "environment")
}

// TestT43Advertise starts the advertisement and reports what the local watcher
// receives of it.
func TestT43Advertise(t *testing.T) {
	runItem(t, "advertise")
}

// TestT43Packaging proves the unpackaged path of the provider, the watcher and
// the advertisement.
func TestT43Packaging(t *testing.T) {
	runItem(t, "packaging")
}

// TestT43Central measures the Windows central role: the scan, five connect
// cycles, 64 KiB of text in both directions and three reconnects.
func TestT43Central(t *testing.T) {
	runItem(t, "central")
}

// TestT43Bulk measures the informational 1 MiB transfer.
func TestT43Bulk(t *testing.T) {
	runItem(t, "bulk")
}

// TestT43PeripheralServe serves a central peer that connects to the Windows
// peripheral. The peer must scan, connect and run both transfers itself.
func TestT43PeripheralServe(t *testing.T) {
	runItem(t, "peripheral-serve")
}

// TestT43AdapterCycle measures the reconnect after the owner cycles the radio.
func TestT43AdapterCycle(t *testing.T) {
	runItem(t, "adapter-cycle")
}

// TestT43LockScreen measures whether the link survives a workstation lock.
func TestT43LockScreen(t *testing.T) {
	runItem(t, "lock-screen")
}
