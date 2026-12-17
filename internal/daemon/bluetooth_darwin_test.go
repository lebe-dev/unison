//go:build darwin

package daemon

import (
	"testing"

	"github.com/lebe-dev/unison/platform/darwin/bluetooth"
)

// TestNewBluetoothReturnsBackend checks that the daemon has a backend on macOS.
// The first state poll opens the managers and may ask for permission, so the
// test does not call into the radio.
func TestNewBluetoothReturnsBackend(t *testing.T) {
	backend := NewBluetooth()
	if backend == nil {
		t.Fatal("the daemon has no Bluetooth backend")
	}
	if _, ok := backend.(*bluetooth.Backend); !ok {
		t.Fatalf("backend is %T, want the CoreBluetooth backend", backend)
	}
}
