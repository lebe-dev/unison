//go:build windows

package daemon_test

import (
	"testing"

	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/core/ports/fake"
	"github.com/lebe-dev/unison/internal/daemon"
	windowsbluetooth "github.com/lebe-dev/unison/platform/windows/bluetooth"
	localv1 "github.com/lebe-dev/unison/proto/unison/local/v1"
)

// The daemon must use the Windows package as its backend, so a cross-build
// compiles the WinRT package.
var _ ports.Bluetooth = (*windowsbluetooth.Backend)(nil)

// TestNewBluetoothReturnsWindowsBackend checks that the Windows daemon wires
// the WinRT backend. The radio starts its runtime on first use, so the
// constructor does not touch WinRT.
func TestNewBluetoothReturnsWindowsBackend(t *testing.T) {
	radio := daemon.NewBluetooth()
	if radio == nil {
		t.Fatal("the daemon has no Bluetooth backend")
	}
	backend, ok := radio.(*windowsbluetooth.Backend)
	if !ok {
		t.Fatalf("the daemon has %T, want the WinRT backend", radio)
	}
	if err := backend.Close(); err != nil {
		t.Fatalf("close the backend: %v", err)
	}
}

// TestRunWithWindowsBluetoothBackend checks that the daemon starts and keeps
// serving while the production backend reports its radio state.
func TestRunWithWindowsBluetoothBackend(t *testing.T) {
	inst := startWith(t, shortDir(t), "windows-backend", newAdapters(), func(o *daemon.Options) {
		o.Bluetooth = daemon.NewBluetooth()
	})

	state := waitBluetooth(t, inst, func(*localv1.BluetoothState) bool { return true })
	if state.GetEnabled() {
		t.Error("Bluetooth is on by default")
	}
	if _, err := status(t, inst); err != nil {
		t.Fatalf("the daemon stopped with the Windows backend: %v", err)
	}
}

// TestRunWithUnsupportedWindowsBluetoothRadio checks that an unsupported adapter
// reports Supported=false and the node still starts.
func TestRunWithUnsupportedWindowsBluetoothRadio(t *testing.T) {
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })
	adapter := radio.Adapter()
	adapter.SetSupported(false)
	adapter.SetDetail("no bluetooth hardware")

	inst := startWith(t, shortDir(t), "windows-unsupported", newAdapters(), func(o *daemon.Options) {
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
		t.Fatalf("the daemon stopped with an unsupported radio: %v", err)
	}
}
