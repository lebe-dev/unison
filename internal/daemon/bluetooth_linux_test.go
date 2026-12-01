//go:build linux

package daemon_test

import (
	"testing"

	"github.com/lebe-dev/unison/internal/daemon"
	"github.com/lebe-dev/unison/platform/linux/bluetooth"
)

// TestNewBluetoothReturnsBackend checks that the production daemon on Linux
// wires the BlueZ backend. The constructor does not open the system bus, so the
// test does not need a running bluetoothd.
func TestNewBluetoothReturnsBackend(t *testing.T) {
	radio := daemon.NewBluetooth()
	backend, ok := radio.(*bluetooth.Backend)
	if !ok {
		t.Fatalf("the daemon has no BlueZ backend: %T", radio)
	}
	if err := backend.Close(); err != nil {
		t.Fatalf("close the backend: %v", err)
	}
}
