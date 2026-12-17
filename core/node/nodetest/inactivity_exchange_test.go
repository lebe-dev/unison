package nodetest

import (
	"context"
	"testing"
	"time"

	"github.com/lebe-dev/unison/core/clip"
	"github.com/lebe-dev/unison/core/history"
)

// historyHasText reports whether the history of n holds a text item.
func historyHasText(t *testing.T, n *Node, want string) bool {
	t.Helper()

	items, err := n.History().List(context.Background(), history.ListFilter{Limit: history.MaxListLimit})
	if err != nil {
		t.Fatalf("list the history of %s: %v", n.name, err)
	}
	for _, item := range items {
		for _, rep := range item.Representations {
			if rep.MIME == clip.MIMETextPlain && string(rep.Inline) == want {
				return true
			}
		}
	}
	return false
}

// TestRestrictedPeerSkipsAutomaticClipboard checks that a Personal peer that
// reconnects after the inactivity threshold receives no automatic clipboard
// announcement, including history-only delivery, while another Personal peer
// keeps receiving them and an explicit submission still reaches the restricted
// peer.
func TestRestrictedPeerSkipsAutomaticClipboard(t *testing.T) {
	h := New(t)
	alpha := h.NewNode("alpha")
	beta := h.NewNode("beta")
	gamma := h.NewNode("gamma")
	h.Pair(alpha, beta)
	h.Pair(alpha, gamma)

	h.Offline(beta, alpha)
	h.Advance(7*24*time.Hour + time.Hour)
	h.Online(beta, alpha)
	waitPeerRestricted(t, alpha, beta, true)

	ctx := context.Background()
	if _, err := beta.Trust().RestoreTrust(ctx, alpha.DeviceID(), h.Now()); err != nil {
		t.Fatalf("restore beta trust: %v", err)
	}
	waitPeerRestricted(t, beta, alpha, false)
	if err := alpha.SetAutomaticClipboardUpdate(ctx, beta.DeviceID(), false); err != nil {
		t.Fatalf("disable automatic updates for beta: %v", err)
	}

	alpha.Emit("automatic to peers")
	gamma.WaitText("automatic to peers")
	beta.NoClipboardText("automatic to peers", 500*time.Millisecond)
	if historyHasText(t, beta, "automatic to peers") {
		t.Fatal("the restricted peer received the history-only announcement live")
	}
	waitPeerRestricted(t, alpha, beta, true)

	alpha.Submit("explicit to restricted")
	beta.WaitText("explicit to restricted")
	waitPeerRestricted(t, alpha, beta, true)
}
