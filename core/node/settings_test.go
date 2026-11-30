package node

import (
	"testing"

	"github.com/lebe-dev/unison/core/policy"
	"github.com/lebe-dev/unison/core/ports/fake"
	"github.com/lebe-dev/unison/core/transport/vnet"
)

// TestBluetoothSettingsDefaults checks that a device that never changed the
// Bluetooth settings keeps the path off, prefers text and applies text up to
// the default limit.
func TestBluetoothSettingsDefaults(t *testing.T) {
	n := newTestNode(t, vnet.NewNetwork(), fake.NewBus(), 39000)
	n.start(t)
	ctx := ctxOf(t)

	enabled, err := n.BluetoothEnabled(ctx)
	if err != nil {
		t.Fatalf("read the Bluetooth setting: %v", err)
	}
	if enabled {
		t.Fatal("Bluetooth is enabled on a device that never turned it on")
	}
	prefer, err := n.BluetoothPreferText(ctx)
	if err != nil {
		t.Fatalf("read the Bluetooth text preference: %v", err)
	}
	if !prefer {
		t.Fatal("text does not prefer Bluetooth")
	}
	if got := n.Policy().Config().Bluetooth.MaxSize; got != policy.DefaultBluetoothMaxSize {
		t.Fatalf("Bluetooth limit: got %d, want %d", got, policy.DefaultBluetoothMaxSize)
	}
}

// TestBluetoothSettingsRoundTrip checks that the stored Bluetooth settings
// survive a restart of the device.
func TestBluetoothSettingsRoundTrip(t *testing.T) {
	network := vnet.NewNetwork()
	bus := fake.NewBus()
	keys := fake.NewKeystore()
	dir := t.TempDir()

	n := newTestNodeAt(t, network, bus, 39500, dir, keys)
	n.start(t)
	ctx := ctxOf(t)

	if err := n.SetBluetoothEnabled(ctx, true); err != nil {
		t.Fatalf("enable Bluetooth: %v", err)
	}
	if err := n.SetBluetoothPreferText(ctx, false); err != nil {
		t.Fatalf("turn the text preference off: %v", err)
	}
	if err := n.Stop(ctx); err != nil {
		t.Fatalf("stop node: %v", err)
	}

	restarted := newTestNodeAt(t, network, bus, 39600, dir, keys)
	restarted.start(t)
	if enabled, err := restarted.BluetoothEnabled(ctx); err != nil || !enabled {
		t.Fatalf("the Bluetooth setting is %t, %v", enabled, err)
	}
	if prefer, err := restarted.BluetoothPreferText(ctx); err != nil || prefer {
		t.Fatalf("the text preference is %t, %v", prefer, err)
	}
}
