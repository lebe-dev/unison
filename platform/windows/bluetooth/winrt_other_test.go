//go:build !windows

package bluetooth

import (
	"errors"
	"testing"

	"github.com/lebe-dev/unison/platform/windows/bluetooth/winrt"
)

// TestNewWinRTRuntimeUnsupported covers the stub that lets the Windows
// Bluetooth tests run on another host.
func TestNewWinRTRuntimeUnsupported(t *testing.T) {
	runtime, err := NewWinRTRuntime()
	if runtime != nil {
		t.Fatalf("NewWinRTRuntime returned a runtime: %v", runtime)
	}
	if !errors.Is(err, winrt.ErrUnsupported) {
		t.Fatalf("NewWinRTRuntime error = %v, want ErrUnsupported", err)
	}
}
