package nodetest

import (
	"context"
	"testing"
	"time"

	"github.com/lebe-dev/unison/core/node"
	"github.com/lebe-dev/unison/core/trust"
)

// waitHistoryText waits until the history of n holds a text item.
func waitHistoryText(t *testing.T, n *Node, want string) {
	t.Helper()

	deadline := time.Now().Add(n.harness.timeout)
	for time.Now().Before(deadline) {
		if historyHasText(t, n, want) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("node %s: history did not receive %q within %v", n.name, want, n.harness.timeout)
}

// TestRestoreDeviceResumesHistorySync checks that a restored Personal peer
// catches up history missed during inactivity under its saved confirmation
// flags and that the device update is published.
func TestRestoreDeviceResumesHistorySync(t *testing.T) {
	h := New(t)
	alpha := h.NewNode("alpha")
	beta := h.NewNode("beta")
	h.Pair(alpha, beta)
	ctx := context.Background()

	// Keep alpha unrestricted so the restored side is the local device.
	if err := alpha.SetInactivityThresholdDays(ctx, 365); err != nil {
		t.Fatalf("set the threshold of alpha: %v", err)
	}
	if _, err := beta.Trust().SetRequireConfirmation(ctx, alpha.DeviceID(), trust.ScopeClipboard, true); err != nil {
		t.Fatalf("set the saved confirmation flag: %v", err)
	}
	if _, err := alpha.Trust().SetRequireConfirmation(ctx, beta.DeviceID(), trust.ScopeFiles, true); err != nil {
		t.Fatalf("set the reported files flag of alpha: %v", err)
	}

	h.Offline(beta, alpha)
	h.Advance(8 * 24 * time.Hour)
	alpha.Submit("missed while beta was away")
	h.Online(beta, alpha)
	waitPeerRestricted(t, beta, alpha, true)
	if peerOf(t, alpha, beta).Restricted {
		t.Fatal("alpha restricted beta below its threshold")
	}
	deadline := time.Now().Add(h.Timeout())
	for !peerOf(t, beta, alpha).ConfirmRemote.Files {
		if time.Now().After(deadline) {
			t.Fatal("beta did not record the reported files flag of alpha")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if historyHasText(t, beta, "missed while beta was away") {
		t.Fatal("the restricted device received the missed history")
	}

	skip := beta.eventCount()
	restored, err := beta.RestoreDeviceTrust(ctx, alpha.DeviceID())
	if err != nil {
		t.Fatalf("restore device trust: %v", err)
	}
	if restored.Restricted {
		t.Fatal("the restored peer is still restricted")
	}
	record := peerOf(t, beta, alpha)
	if record.Restricted {
		t.Fatal("the stored peer is still restricted")
	}
	if !record.Confirm.Clipboard || !record.ConfirmRemote.Files {
		t.Fatalf("restoring changed the confirmation flags: %+v", record)
	}
	if event, ok := beta.waitEvent(node.EventDeviceUpdated, alpha.DeviceID(), h.Timeout(), skip); !ok {
		t.Fatal("the restore published no device update event")
	} else if event.Peer != alpha.DeviceID() {
		t.Fatalf("the device update names %s, want %s", event.Peer, alpha.DeviceID())
	}
	waitHistoryText(t, beta, "missed while beta was away")

	skip = beta.eventCount()
	alpha.Emit("after restore needs confirmation")
	event, ok := beta.waitEvent(node.EventClipApply, alpha.DeviceID(), h.Timeout(), skip)
	if !ok {
		t.Fatal("the saved confirmation flag did not hold the incoming item")
	}
	beta.NoClipboardText("after restore needs confirmation", 300*time.Millisecond)
	if err := beta.Clip().ApplyHistory(ctx, event.Item); err != nil {
		t.Fatalf("apply the held item: %v", err)
	}
	beta.WaitText("after restore needs confirmation")
}
