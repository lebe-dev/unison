package daemon_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/lebe-dev/unison/core/api/localconn"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/core/ports/fake"
	"github.com/lebe-dev/unison/internal/daemon"
	localv1 "github.com/lebe-dev/unison/proto/unison/local/v1"
)

// bluetoothTimeout bounds the waits on a Bluetooth state change.
const bluetoothTimeout = 15 * time.Second

// recordingRadio counts the radio sessions of a fake adapter. The daemon owns
// the session lifecycle, so the counters show that the setting reaches the
// backend.
type recordingRadio struct {
	*fake.Bluetooth
	running atomic.Bool
	starts  atomic.Int32
	stops   atomic.Int32
}

// Start starts the fake session and records it.
func (r *recordingRadio) Start(ctx context.Context, cfg ports.BluetoothConfig) error {
	if err := r.Bluetooth.Start(ctx, cfg); err != nil {
		return err
	}
	r.starts.Add(1)
	r.running.Store(true)
	return nil
}

// Stop stops the fake session and records it.
func (r *recordingRadio) Stop() error {
	r.running.Store(false)
	r.stops.Add(1)
	return r.Bluetooth.Stop()
}

// updateBluetoothEnabled stores the Bluetooth setting through the local API.
func updateBluetoothEnabled(t *testing.T, inst *instance, enabled bool) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	client := localconn.NewClient(inst.endpoint)
	_, err := client.UpdateSettings(ctx, connect.NewRequest(&localv1.UpdateSettingsRequest{
		BluetoothEnabled: &enabled,
	}))
	if err != nil {
		t.Fatalf("update the Bluetooth setting: %v", err)
	}
}

// waitBluetooth waits until the reported Bluetooth state matches want.
func waitBluetooth(t *testing.T, inst *instance, want func(*localv1.BluetoothState) bool) *localv1.BluetoothState {
	t.Helper()

	deadline := time.Now().Add(bluetoothTimeout)
	for {
		response, err := status(t, inst)
		if err == nil {
			if state := response.GetBluetooth(); want(state) {
				return state
			}
		}
		if time.Now().After(deadline) {
			last, _ := status(t, inst)
			t.Fatalf("the Bluetooth state did not change, last %+v", last.GetBluetooth())
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// waitRadioRunning waits until the recording radio runs or stops.
func waitRadioRunning(t *testing.T, radio *recordingRadio, running bool) {
	t.Helper()

	deadline := time.Now().Add(bluetoothTimeout)
	for radio.running.Load() != running {
		if time.Now().After(deadline) {
			t.Fatalf("the radio is running %v, want %v", radio.running.Load(), running)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// holdRadioRunning checks that the radio keeps running for the given time.
func holdRadioRunning(t *testing.T, radio *recordingRadio, hold time.Duration) {
	t.Helper()

	deadline := time.Now().Add(hold)
	for time.Now().Before(deadline) {
		if !radio.running.Load() {
			t.Fatal("the radio stopped while the setting was on")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestRunWithoutBluetoothRadio checks that a daemon without a backend starts and
// reports an unsupported radio.
func TestRunWithoutBluetoothRadio(t *testing.T) {
	inst := start(t, shortDir(t), "no-radio", newAdapters())

	state := waitBluetooth(t, inst, func(*localv1.BluetoothState) bool { return true })
	if state.GetSupported() {
		t.Error("a daemon without a backend reports a supported radio")
	}
	if state.GetEnabled() {
		t.Error("Bluetooth is on by default")
	}
	if _, err := status(t, inst); err != nil {
		t.Fatalf("the daemon does not answer: %v", err)
	}
}

// TestRunWithUnsupportedBluetoothRadio checks that a radio the platform cannot
// provide never stops the daemon, even when the setting is on.
func TestRunWithUnsupportedBluetoothRadio(t *testing.T) {
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })
	adapter := radio.Adapter()
	adapter.SetSupported(false)
	adapter.SetDetail("no bluetooth hardware")

	inst := startWith(t, shortDir(t), "unsupported-radio", newAdapters(), func(o *daemon.Options) {
		o.Bluetooth = adapter
	})
	updateBluetoothEnabled(t, inst, true)

	state := waitBluetooth(t, inst, func(s *localv1.BluetoothState) bool { return s.GetEnabled() })
	if state.GetSupported() {
		t.Error("an unsupported radio reports support")
	}
	if state.GetDetail() != "no bluetooth hardware" {
		t.Errorf("detail is %q", state.GetDetail())
	}
	if _, err := status(t, inst); err != nil {
		t.Fatalf("the daemon stopped after the Bluetooth setting changed: %v", err)
	}
}

// TestRunWithBluetoothRadio checks the session lifecycle of a fake radio: the
// setting starts and stops it, a denied permission ends it without stopping the
// daemon, and the granted permission starts it again.
func TestRunWithBluetoothRadio(t *testing.T) {
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })
	adapter := &recordingRadio{Bluetooth: radio.Adapter()}

	inst := startWith(t, shortDir(t), "fake-radio", newAdapters(), func(o *daemon.Options) {
		o.Bluetooth = adapter
	})

	updateBluetoothEnabled(t, inst, true)
	waitRadioRunning(t, adapter, true)
	holdRadioRunning(t, adapter, 200*time.Millisecond)
	state := waitBluetooth(t, inst, func(s *localv1.BluetoothState) bool { return s.GetEnabled() })
	if !state.GetSupported() {
		t.Error("the fake radio is not reported as supported")
	}
	if state.GetPermission() != localv1.BluetoothPermission_BLUETOOTH_PERMISSION_GRANTED {
		t.Errorf("permission is %v", state.GetPermission())
	}
	if state.GetAdapter() != localv1.BluetoothAdapter_BLUETOOTH_ADAPTER_ON {
		t.Errorf("adapter is %v", state.GetAdapter())
	}

	// A denied permission ends the session and must leave the daemon and the
	// LAN path working.
	adapter.SetPermission(ports.PermissionDenied)
	waitRadioRunning(t, adapter, false)
	denied := waitBluetooth(t, inst, func(s *localv1.BluetoothState) bool {
		return s.GetPermission() == localv1.BluetoothPermission_BLUETOOTH_PERMISSION_DENIED
	})
	if !denied.GetEnabled() {
		t.Error("the setting was reset by the denied permission")
	}
	if _, err := status(t, inst); err != nil {
		t.Fatalf("the daemon stopped after the permission was denied: %v", err)
	}

	// The permission is granted again in the system settings, and the session
	// comes back without a restart.
	adapter.SetPermission(ports.PermissionGranted)
	waitRadioRunning(t, adapter, true)
	holdRadioRunning(t, adapter, 200*time.Millisecond)

	updateBluetoothEnabled(t, inst, false)
	waitRadioRunning(t, adapter, false)
	if starts, stops := adapter.starts.Load(), adapter.stops.Load(); starts < 2 || stops < 2 {
		t.Errorf("the radio started %d times and stopped %d times, want at least 2 each", starts, stops)
	}
	if _, err := status(t, inst); err != nil {
		t.Fatalf("the daemon stopped after the Bluetooth setting changed: %v", err)
	}
}
