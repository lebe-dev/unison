//go:build windows

package winrt

import "testing"

// TestAsyncSlotsMatchTheWindowsLayout pins the ABI slots of the two views of an
// asynchronous operation, so an edit cannot shift them silently. The operation
// view puts put_Completed, get_Completed and GetResults at 6-8 after IUnknown
// and IInspectable. The IAsyncInfo view that QueryInterface returns puts
// get_Id, get_Status, get_ErrorCode and Cancel at 6-9.
func TestAsyncSlotsMatchTheWindowsLayout(t *testing.T) {
	if slotAsyncID != 6 {
		t.Fatalf("get_Id slot = %d, want 6", slotAsyncID)
	}
	if slotAsyncStatus != 7 {
		t.Fatalf("get_Status slot = %d, want 7", slotAsyncStatus)
	}
	if slotAsyncErrorCode != 8 {
		t.Fatalf("get_ErrorCode slot = %d, want 8", slotAsyncErrorCode)
	}
	if slotAsyncCancel != 9 {
		t.Fatalf("Cancel slot = %d, want 9", slotAsyncCancel)
	}
	if slotAsyncPutCompleted != 6 {
		t.Fatalf("put_Completed slot = %d, want 6", slotAsyncPutCompleted)
	}
	if slotAsyncGetCompleted != 7 {
		t.Fatalf("get_Completed slot = %d, want 7", slotAsyncGetCompleted)
	}
	if slotAsyncGetResults != 8 {
		t.Fatalf("GetResults slot = %d, want 8", slotAsyncGetResults)
	}
}
