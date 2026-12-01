//go:build darwin && cgo && !btspike

package bluetooth

import (
	"testing"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
)

// TestBridgeCodesMatchTheGoConstants pins the C result and state codes to the
// Go layer, so a header change cannot silently remap an error.
func TestBridgeCodesMatchTheGoConstants(t *testing.T) {
	statuses := bridgeStatusCodes()
	wantStatuses := [8]int{
		statusOK, statusClosed, statusTimeout, statusBusy,
		statusOff, statusPermission, statusUnsupported, statusLink,
	}
	for i, got := range statuses {
		if got != wantStatuses[i] {
			t.Fatalf("status %d: bridge %d, go %d", i, got, wantStatuses[i])
		}
	}

	states := bridgeStateCodes()
	wantStates := [6]int{
		bridgeUnknown, bridgeOff, bridgeOn, bridgeUnsupported, bridgeUnauthorized, bridgeResetting,
	}
	for i, got := range states {
		if got != wantStates[i] {
			t.Fatalf("state %d: bridge %d, go %d", i, got, wantStates[i])
		}
	}
}

// TestBridgeUUIDsMatchTheContract pins the GATT identifiers of the bridge to
// the contract package.
func TestBridgeUUIDsMatchTheContract(t *testing.T) {
	got := bridgeUUIDs()
	want := [5]string{
		corebt.ServiceUUID.String(),
		corebt.MetadataUUID.String(),
		corebt.UplinkUUID.String(),
		corebt.DownlinkUUID.String(),
		corebt.ControlUUID.String(),
	}
	for i, uuid := range got {
		if uuid != want[i] {
			t.Fatalf("UUID %d: bridge %q, contract %q", i, uuid, want[i])
		}
	}
}

// TestNewUsesTheCoreBluetoothRadio checks the build wiring without touching
// the framework.
func TestNewUsesTheCoreBluetoothRadio(t *testing.T) {
	if _, ok := newPlatform().(darwinPlatform); !ok {
		t.Fatalf("platform: %T", newPlatform())
	}
	if backend := New(); backend == nil {
		t.Fatal("New returned no backend")
	}
}
