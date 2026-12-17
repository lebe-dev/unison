//go:build linux && bluetoothsmoke

package bluetooth

import (
	"context"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/lebe-dev/unison/core/ports"
)

// TestHardwareBlueZSession is the manual Linux smoke test. Run it as an
// ordinary user with bluetoothd running and a powered adapter. It registers the
// GATT application, does not advertise, scan or connect, and never powers the
// adapter on.
func TestHardwareBlueZSession(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Fatal("run this smoke test as an ordinary user, not as root")
	}

	backend := NewBackend(Config{})
	t.Cleanup(func() { _ = backend.Close() })
	backend.SetLogger(slog.New(slog.DiscardHandler))

	before := backend.Capability()
	if !before.Supported {
		t.Skipf("no usable BlueZ adapter: %s", before.Detail)
	}
	if before.Permission != ports.PermissionGranted {
		t.Skipf("system bus access is denied: %s", before.Detail)
	}
	if before.Adapter != ports.AdapterOn {
		t.Skipf("the adapter is off, power it on first: %s", before.Detail)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := backend.Start(ctx, ports.BluetoothConfig{Advertise: false}); err != nil {
		t.Fatalf("start the session: %v", err)
	}
	if err := backend.Stop(); err != nil {
		t.Fatalf("stop the session: %v", err)
	}

	after := backend.State()
	if !after.Supported || after.Permission != ports.PermissionGranted || after.Adapter != ports.AdapterOn {
		t.Fatalf("radio state after the session is %+v", after)
	}
}
