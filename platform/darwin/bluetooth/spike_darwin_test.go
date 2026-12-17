//go:build darwin && cgo && btspike

package bluetooth

import (
	"bytes"
	"context"
	"os"
	"slices"
	"testing"
	"time"
)

// TestLinkRoundTrip opens one loopback link on the local controller and moves
// one fragment in both directions. It needs a machine with Bluetooth and runs
// only when BTSPIKE_HARDWARE is set.
func TestLinkRoundTrip(t *testing.T) {
	if os.Getenv("BTSPIKE_HARDWARE") != "1" && !slices.Contains(os.Args, "-btspike-hardware") {
		t.Skip("set BTSPIKE_HARDWARE=1 or pass -btspike-hardware to run against the local controller")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	start := time.Now()
	link, err := Open(ctx)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = link.Close() }()
	t.Logf("link: mtu %d, central write length %d, setup %s, open took %s",
		link.MTU(), link.MaxWrite(), link.Setup(), time.Since(start).Round(time.Millisecond))

	central := link.Central()
	peripheral := link.Peripheral()
	payload := bytes.Repeat([]byte{0x5a}, link.MTU())

	for _, direction := range []struct {
		name string
		from interface {
			WriteFragment(context.Context, []byte) error
		}
		to interface {
			ReadFragment(context.Context) ([]byte, error)
		}
	}{{name: "central to peripheral", from: central, to: peripheral}, {name: "peripheral to central", from: peripheral, to: central}} {
		if err := direction.from.WriteFragment(ctx, payload); err != nil {
			t.Fatalf("%s: write: %v", direction.name, err)
		}
		got, err := direction.to.ReadFragment(ctx)
		if err != nil {
			t.Fatalf("%s: read: %v", direction.name, err)
		}
		if !bytes.Equal(got, payload) {
			t.Fatalf("%s: %d bytes, want %d", direction.name, len(got), len(payload))
		}
	}
	t.Logf("both directions carried a %d-byte fragment", len(payload))
}
