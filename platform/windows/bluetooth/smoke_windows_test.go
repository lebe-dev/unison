//go:build windows && btwindows

package bluetooth

import (
	"context"
	"runtime"
	"testing"
	"time"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
)

// Time bounds of the host-only smoke. The advertisement may report aborted for
// a few seconds before Windows publishes it, so the session needs a wider bound
// than a single call.
const (
	smokeSessionTimeout = 30 * time.Second
	smokeScanWindow     = 2 * time.Second
	smokeCloseTimeout   = 10 * time.Second
)

// TestWindowsSmoke runs the integrated backend against the local adapter. It
// reads the capability and the state, opens one session with the GATT service
// and the advertisement, starts the discovery watcher, and closes everything
// again. It never pairs, toggles the radio, changes settings or prints an
// address, a device identifier, a name or a payload.
func TestWindowsSmoke(t *testing.T) {
	baseline := runtime.NumGoroutine()

	backend := NewBackend(Config{})
	if backend == nil {
		t.Fatal("NewBackend returned nil")
	}
	closed := false
	t.Cleanup(func() {
		if !closed {
			_ = backend.Close()
		}
	})

	capabilityAt := time.Now()
	capability := backend.Capability()
	assertOnAdapter(t, "capability", capability)
	t.Logf("capability read in %s: adapter=%s permission=%s",
		time.Since(capabilityAt).Round(time.Millisecond), capability.Adapter, capability.Permission)

	stateAt := time.Now()
	state := backend.State()
	assertOnAdapter(t, "state", state)
	t.Logf("state read in %s: adapter=%s", time.Since(stateAt).Round(time.Millisecond), state.Adapter)

	roles := backend.radio.Roles()
	if !roles.LowEnergy || !roles.Central || !roles.Peripheral {
		t.Fatalf("roles = %+v, want low energy, central and peripheral", roles)
	}
	t.Logf("roles: low energy=%t central=%t peripheral=%t", roles.LowEnergy, roles.Central, roles.Peripheral)

	metadata, err := corebt.EncodeMetadata(corebt.Metadata{
		Flags:    corebt.MetadataFlagMain,
		MainTags: []corebt.Tag{{1, 2, 3, 4, 5, 6, 7, 8}},
	})
	if err != nil {
		t.Fatalf("encode metadata: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), smokeSessionTimeout)
	defer cancel()
	startAt := time.Now()
	if err := backend.Start(ctx, ports.BluetoothConfig{Metadata: metadata, Advertise: true}); err != nil {
		t.Fatalf("start session: %v", err)
	}
	t.Logf("session started in %s with the GATT service and the advertisement", time.Since(startAt).Round(time.Millisecond))
	if state := backend.State(); !state.Supported || state.Adapter != ports.AdapterOn {
		t.Fatalf("session state = %+v, want supported with the adapter on", state)
	}

	scanCtx, stopScan := context.WithTimeout(ctx, smokeScanWindow)
	events, err := backend.Scan(scanCtx)
	if err != nil {
		stopScan()
		t.Fatalf("start discovery: %v", err)
	}
	scanAt := time.Now()
	candidates := 0
	scanDeadline := time.NewTimer(smokeScanWindow)
scanLoop:
	for {
		select {
		case _, ok := <-events:
			if !ok {
				break scanLoop
			}
			candidates++
		case <-scanDeadline.C:
			break scanLoop
		}
	}
	scanDeadline.Stop()
	stopScan()
	awaitScanEnd(t, events)
	t.Logf("discovery ran %s, candidates=%d", time.Since(scanAt).Round(time.Millisecond), candidates)

	stopAt := time.Now()
	if err := backend.Stop(); err != nil {
		t.Fatalf("stop session: %v", err)
	}
	t.Logf("session stopped in %s", time.Since(stopAt).Round(time.Millisecond))

	source := backend.radio.source
	runtimeHandle := winSourceRuntime(t, source)

	closeAt := time.Now()
	if err := backend.Close(); err != nil {
		t.Fatalf("close backend: %v", err)
	}
	closed = true
	if err := backend.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	t.Logf("backend closed in %s", time.Since(closeAt).Round(time.Millisecond))

	if runtimeHandle != nil && !runtimeHandle.Closed() {
		t.Fatal("the WinRT runtime is still open after Close")
	}
	assertSourceReleased(t, source)
	assertGoroutines(t, baseline)
	t.Logf("goroutines settled from %d to %d", baseline, runtime.NumGoroutine())
}

// assertOnAdapter checks the host-only state expectations.
func assertOnAdapter(t *testing.T, what string, state ports.BluetoothState) {
	t.Helper()
	if !state.Supported {
		t.Fatalf("%s supported = false, detail %q", what, state.Detail)
	}
	if state.Adapter != ports.AdapterOn {
		t.Fatalf("%s adapter = %s, detail %q", what, state.Adapter, state.Detail)
	}
}

// winSourceRuntime returns the WinRT runtime of the radio source, if it exists.
func winSourceRuntime(t *testing.T, source source) interface{ Closed() bool } {
	t.Helper()
	instance, ok := source.(*winSource)
	if !ok {
		t.Fatalf("radio source = %T, want the Windows source", source)
	}
	instance.mu.Lock()
	defer instance.mu.Unlock()
	if instance.rt == nil {
		return nil
	}
	return instance.rt
}

// assertSourceReleased checks that Close removed the runtime and the watcher.
func assertSourceReleased(t *testing.T, source source) {
	t.Helper()
	instance, ok := source.(*winSource)
	if !ok {
		t.Fatalf("radio source = %T, want the Windows source", source)
	}
	instance.mu.Lock()
	defer instance.mu.Unlock()
	if !instance.closed || instance.rt != nil || instance.watching || instance.watcher.Valid() {
		t.Fatal("the radio source is not released after Close")
	}
}

// awaitScanEnd waits for the discovery channel to close after the burst ends.
func awaitScanEnd(t *testing.T, events <-chan ports.BluetoothCandidate) {
	t.Helper()
	deadline := time.NewTimer(smokeCloseTimeout)
	defer deadline.Stop()
	for {
		select {
		case _, ok := <-events:
			if !ok {
				return
			}
		case <-deadline.C:
			t.Fatal("the discovery channel did not close after StopScan")
		}
	}
}

// assertGoroutines waits for the goroutine count to settle near the baseline.
func assertGoroutines(t *testing.T, baseline int) {
	t.Helper()
	deadline := time.Now().Add(smokeCloseTimeout)
	for {
		runtime.GC()
		if runtime.NumGoroutine() <= baseline+5 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("goroutines grew from %d to %d after Close", baseline, runtime.NumGoroutine())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// skipPeerScenario documents one scenario that needs hardware this host-only
// run cannot provide.
func skipPeerScenario(t *testing.T, scenario, reason string) {
	t.Helper()
	t.Skipf("%s: %s", scenario, reason)
}

// TestT49ShortCodePairing needs a live peer for the shared six digit flow.
func TestT49ShortCodePairing(t *testing.T) {
	skipPeerScenario(t, "short-code pairing", "no Android or macOS peer is attached to this host")
}

// TestT49QRV2 needs a peer that shows a version 2 code with the bt locator.
func TestT49QRV2(t *testing.T) {
	skipPeerScenario(t, "QR version 2", "no peer application is available to show the code")
}

// TestT49Bulk64KiB needs a peer that receives and verifies 64 KiB in both
// directions.
func TestT49Bulk64KiB(t *testing.T) {
	skipPeerScenario(t, "64 KiB both ways", "no peer is attached to measure received bytes")
}

// TestT49Throughput needs a peer to measure the sustained text rate.
func TestT49Throughput(t *testing.T) {
	skipPeerScenario(t, "throughput", "no peer is attached to count received bytes")
}

// TestT49Reconnect needs a peer and an established link to drop and restore.
func TestT49Reconnect(t *testing.T) {
	skipPeerScenario(t, "reconnect", "no peer is attached to reconnect to")
}

// TestT49AdapterCycle needs the owner at the keyboard to switch the radio off
// and on.
func TestT49AdapterCycle(t *testing.T) {
	skipPeerScenario(t, "adapter off and on", "the run must not toggle the radio and needs a peer")
}

// TestT49SleepResume needs the owner to suspend and resume the workstation.
func TestT49SleepResume(t *testing.T) {
	skipPeerScenario(t, "sleep and resume", "the run does not suspend the owner workstation and needs a peer")
}

// TestT49LockScreen needs the owner to lock and unlock the workstation.
func TestT49LockScreen(t *testing.T) {
	skipPeerScenario(t, "lock screen", "the run does not lock the owner workstation and needs a peer")
}

// TestT49TwoPeers needs two peers and one free radio.
func TestT49TwoPeers(t *testing.T) {
	skipPeerScenario(t, "two peers", "no peer is attached and a second radio is not available")
}

// TestT49PackagedApp needs the built NSIS installer and an installed build.
func TestT49PackagedApp(t *testing.T) {
	skipPeerScenario(t, "packaged NSIS app", "the installer toolchain and an installed build are not present")
}

// TestT49PairingRecords needs the owner to observe and restore system bonds.
func TestT49PairingRecords(t *testing.T) {
	skipPeerScenario(t, "pairing records", "the run must not change the owner pairing records")
}
