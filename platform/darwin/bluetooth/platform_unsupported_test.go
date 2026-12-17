//go:build !btspike && (!darwin || !cgo)

package bluetooth

import (
	"context"
	"errors"
	"testing"

	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/internal/platformbluetooth"
)

// TestUnsupportedPlatformReportsNoRadio checks the build without CoreBluetooth.
func TestUnsupportedPlatformReportsNoRadio(t *testing.T) {
	radio := newPlatform()
	if _, ok := radio.(unsupportedPlatform); !ok {
		t.Fatalf("platform: %T", radio)
	}
	if state := New().Capability(); state.Supported {
		t.Fatalf("capability: %+v", state)
	}
	if _, err := radio.Open(context.Background(), platformbluetooth.Config{}); !errors.Is(err, ports.ErrBluetoothUnsupported) {
		t.Fatalf("Open: %v", err)
	}
}
