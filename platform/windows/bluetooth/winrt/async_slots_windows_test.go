//go:build windows

package winrt

import "testing"

// TestAsyncSlotsMatchTheWindowsLayout pins the ABI slots of IAsyncInfo and
// IAsyncOperation, so an edit cannot shift them silently. The layout is
// IUnknown 0-2, IInspectable 3-5, IAsyncInfo 6-10 and IAsyncOperation 11-13.
func TestAsyncSlotsMatchTheWindowsLayout(t *testing.T) {
	if slotAsyncStatus != 7 {
		t.Fatalf("get_Status slot = %d, want 7", slotAsyncStatus)
	}
	if slotAsyncErrorCode != 8 {
		t.Fatalf("get_ErrorCode slot = %d, want 8", slotAsyncErrorCode)
	}
	if slotAsyncCancel != 9 {
		t.Fatalf("Cancel slot = %d, want 9", slotAsyncCancel)
	}
	if slotAsyncPutCompleted != 11 {
		t.Fatalf("put_Completed slot = %d, want 11", slotAsyncPutCompleted)
	}
	if slotAsyncGetCompleted != 12 {
		t.Fatalf("get_Completed slot = %d, want 12", slotAsyncGetCompleted)
	}
	if slotAsyncGetResults != 13 {
		t.Fatalf("GetResults slot = %d, want 13", slotAsyncGetResults)
	}
}
