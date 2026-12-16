package nodetest

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/lebe-dev/unison/core/blob/transfer"
	"github.com/lebe-dev/unison/core/clip"
	"github.com/lebe-dev/unison/core/history"
	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/node"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/core/share"
	"github.com/lebe-dev/unison/core/trust"
)

// scenarioThresholdDays is the custom inactivity threshold of the scenario.
const scenarioThresholdDays = 3

// TestInactivityReconnectScenario covers the complete reconnect flow of an
// inactive Personal peer: the custom threshold, a restart of the local device,
// restricted clipboard, files and history, explicit sends, restoration under
// saved settings, and unaffected Personal and Friends peers.
func TestInactivityReconnectScenario(t *testing.T) {
	h := New(t)
	alpha := h.NewNode("alpha")
	beta := h.NewNode("beta")
	h.Pair(alpha, beta)

	ctx, cancel := context.WithTimeout(context.Background(), 4*h.Timeout())
	defer cancel()

	if err := beta.SetInactivityThresholdDays(ctx, scenarioThresholdDays); err != nil {
		t.Fatalf("set the inactivity threshold: %v", err)
	}
	if days, err := beta.InactivityThresholdDays(ctx); err != nil || days != scenarioThresholdDays {
		t.Fatalf("inactivity threshold = %d (%v), want %d", days, err, scenarioThresholdDays)
	}

	// A reconnect below the custom threshold stays unrestricted.
	h.Offline(beta, alpha)
	h.Advance(2 * 24 * time.Hour)
	h.Online(beta, alpha)
	if peerOf(t, beta, alpha).Restricted {
		t.Fatal("beta restricted alpha below its custom threshold")
	}
	if peerOf(t, alpha, beta).Restricted {
		t.Fatal("alpha restricted beta below its default threshold")
	}

	// Save the local settings and seed history-only payloads in both
	// directions. Each side records the metadata of the image without its
	// payload.
	if err := alpha.SetAutomaticClipboardUpdate(ctx, beta.DeviceID(), false); err != nil {
		t.Fatalf("disable automatic updates from alpha to beta: %v", err)
	}
	if err := beta.SetAutomaticClipboardUpdate(ctx, alpha.DeviceID(), false); err != nil {
		t.Fatalf("disable automatic updates from beta to alpha: %v", err)
	}
	for _, scope := range []trust.Scope{trust.ScopeClipboard, trust.ScopeFiles} {
		if _, err := beta.Trust().SetRequireConfirmation(ctx, alpha.DeviceID(), scope, true); err != nil {
			t.Fatalf("set the saved %s confirmation flag: %v", scope, err)
		}
	}
	emitImage(alpha, scenarioPNG(t, 1))
	payloadFromAlpha := waitHistoryIncompleteKind(t, beta, model.KindImage)
	emitImage(beta, scenarioPNG(t, 2))
	payloadFromBeta := waitHistoryIncompleteKind(t, alpha, model.KindImage)
	if err := alpha.SetAutomaticClipboardUpdate(ctx, beta.DeviceID(), true); err != nil {
		t.Fatalf("enable automatic updates from alpha to beta: %v", err)
	}

	// Beta stays away past the custom threshold while alpha records history.
	h.Offline(beta, alpha)
	h.Advance(scenarioThresholdDays * 24 * time.Hour)
	const missedText = "missed during inactivity"
	alpha.Submit(missedText)
	h.Advance(time.Hour)
	h.Online(beta, alpha)
	waitPeerRestricted(t, beta, alpha, true)
	if peerOf(t, alpha, beta).Restricted {
		t.Fatal("alpha restricted beta before its default threshold")
	}
	if historyHasText(t, beta, missedText) {
		t.Fatal("the restricted device received the missed history")
	}

	// Another Personal peer and a Friends peer are unaffected.
	gamma := h.NewNode("gamma")
	h.Pair(beta, gamma)
	friend := h.NewNode("friend")
	pairFriends(t, beta, friend)
	if peerOf(t, beta, gamma).Restricted {
		t.Fatal("the other Personal peer was restricted")
	}
	if got := peerOf(t, beta, friend); got.Restricted || got.Role != model.RoleFriends {
		t.Fatalf("the Friends peer changed state: %+v", got)
	}

	// Restart the local device with the same data directory and keystore.
	betaID := beta.DeviceID()
	contactBeforeRestart := peerOf(t, beta, alpha).LastContactAt
	beta = h.Restart(beta)
	if beta.DeviceID() != betaID {
		t.Fatalf("the restarted device changed identity from %s to %s", betaID, beta.DeviceID())
	}
	if days, err := beta.InactivityThresholdDays(ctx); err != nil || days != scenarioThresholdDays {
		t.Fatalf("inactivity threshold after restart = %d (%v), want %d", days, err, scenarioThresholdDays)
	}
	if !peerOf(t, beta, alpha).Restricted {
		t.Fatal("the restriction did not persist across the restart")
	}
	beta.WaitOnline(alpha)
	alpha.WaitOnline(beta)
	beta.WaitOnline(gamma)
	gamma.WaitOnline(beta)
	beta.WaitOnline(friend)
	friend.WaitOnline(beta)
	waitPeerRestricted(t, beta, alpha, true)
	waitPeerContact(t, beta, alpha, contactBeforeRestart)

	// Later contact keeps the persisted restriction in force.
	contact := peerOf(t, beta, alpha).LastContactAt
	h.Offline(alpha, beta)
	h.Advance(time.Minute)
	h.Online(alpha, beta)
	waitPeerRestricted(t, beta, alpha, true)
	waitPeerContact(t, beta, alpha, contact)
	if historyHasText(t, beta, missedText) {
		t.Fatal("the persisted restriction delivered the missed history")
	}

	// Automatic clipboard captures, including history-only delivery, are
	// suppressed for the restricted peer while gamma keeps automatic exchange.
	if err := beta.SetAutomaticClipboardUpdate(ctx, alpha.DeviceID(), true); err != nil {
		t.Fatalf("enable automatic updates from beta to alpha: %v", err)
	}
	const automaticText = "automatic for gamma only"
	beta.Emit(automaticText)
	gamma.WaitText(automaticText)
	alpha.NoClipboardText(automaticText, 400*time.Millisecond)
	friend.NoClipboardText(automaticText, 300*time.Millisecond)
	if historyHasText(t, alpha, automaticText) {
		t.Fatal("the restricted peer received the automatic capture")
	}

	if err := beta.SetAutomaticClipboardUpdate(ctx, alpha.DeviceID(), false); err != nil {
		t.Fatalf("disable automatic updates from beta to alpha: %v", err)
	}
	const historyOnlyText = "history only for gamma"
	beta.Emit(historyOnlyText)
	gamma.WaitText(historyOnlyText)
	alpha.NoClipboardText(historyOnlyText, 400*time.Millisecond)
	if historyHasText(t, alpha, historyOnlyText) {
		t.Fatal("the restricted peer received the history-only announcement")
	}

	// Incoming items of the restricted peer wait for the user one by one and
	// approving them leaves the peer restricted.
	skip := beta.eventCount()
	const firstIncoming = "restricted incoming one"
	alpha.Emit(firstIncoming)
	first, ok := beta.waitEvent(node.EventClipApply, alpha.DeviceID(), h.Timeout(), skip)
	if !ok {
		t.Fatal("the first restricted clipboard item did not wait for confirmation")
	}
	if text, set := beta.Text(); set && text == firstIncoming {
		t.Fatal("the first restricted clipboard item reached the clipboard")
	}
	skip = beta.eventCount()
	const secondIncoming = "restricted incoming two"
	alpha.Emit(secondIncoming)
	second, ok := beta.waitEvent(node.EventClipApply, alpha.DeviceID(), h.Timeout(), skip)
	if !ok {
		t.Fatal("the second restricted clipboard item did not wait for confirmation")
	}
	if second.Item.ID == first.Item.ID {
		t.Fatal("the second restricted item reused the first item")
	}
	if text, set := beta.Text(); set && (text == firstIncoming || text == secondIncoming) {
		t.Fatal("a restricted clipboard item reached the clipboard before approval")
	}
	if err := beta.Clip().ApplyHistory(ctx, first.Item); err != nil {
		t.Fatalf("apply the first restricted item: %v", err)
	}
	beta.WaitText(firstIncoming)
	if text, set := beta.Text(); set && text == secondIncoming {
		t.Fatal("approving the first item applied the second one")
	}
	if err := beta.Clip().ApplyHistory(ctx, second.Item); err != nil {
		t.Fatalf("apply the second restricted item: %v", err)
	}
	beta.WaitText(secondIncoming)
	if !peerOf(t, beta, alpha).Restricted {
		t.Fatal("approving clipboard items restored trust")
	}

	// An explicit local submission still reaches the restricted peer.
	const explicitText = "explicit to restricted alpha"
	beta.Submit(explicitText)
	alpha.WaitText(explicitText)
	if !peerOf(t, beta, alpha).Restricted {
		t.Fatal("the explicit clipboard submission restored trust")
	}

	// An incoming file offer of the restricted peer waits for Accept.
	offerData := []byte("file offered by the restricted peer")
	offerPath := writeShareFile(t, "restricted-offer.bin", offerData)
	ids, err := alpha.Share().SendPaths(ctx, []string{offerPath}, []model.DeviceID{beta.DeviceID()})
	if err != nil {
		t.Fatalf("offer the file from the restricted peer: %v", err)
	}
	requests := waitShareRequestsFrom(t, beta, alpha.DeviceID(), 1)
	if hasDownloadedName(t, beta, "restricted-offer.bin") {
		t.Fatal("an undecided restricted offer wrote the file")
	}
	if err := beta.Share().Accept(ctx, requests[0].ID); err != nil {
		t.Fatalf("accept the restricted file offer: %v", err)
	}
	done := waitTransferDone(t, beta, requests[0].ID)
	if got := readDownloadedFile(t, beta, filepath.Base(done.Paths[0])); !bytes.Equal(got, offerData) {
		t.Fatal("the accepted file differs from the source")
	}
	waitTransferDone(t, alpha, ids[0])
	if !peerOf(t, beta, alpha).Restricted {
		t.Fatal("accepting a file offer restored trust")
	}

	// An explicit file transfer to the restricted peer still completes.
	explicitData := []byte("file sent to the restricted peer")
	explicitPath := writeShareFile(t, "explicit-to-restricted.bin", explicitData)
	ids, err = beta.Share().SendPaths(ctx, []string{explicitPath}, []model.DeviceID{alpha.DeviceID()})
	if err != nil {
		t.Fatalf("send the file to the restricted peer: %v", err)
	}
	waitTransferDone(t, beta, ids[0])
	incoming := waitIncomingDone(t, alpha, beta.DeviceID())
	if got := readDownloadedFile(t, alpha, filepath.Base(incoming.Paths[0])); !bytes.Equal(got, explicitData) {
		t.Fatal("the explicit file differs from the source")
	}
	if !peerOf(t, beta, alpha).Restricted {
		t.Fatal("the explicit file transfer restored trust")
	}

	// A Friends peer keeps its own policy: files still wait for Accept.
	friendData := []byte("file from friend")
	friendPath := writeShareFile(t, "friend-offer.bin", friendData)
	ids, err = friend.Share().SendPaths(ctx, []string{friendPath}, []model.DeviceID{beta.DeviceID()})
	if err != nil {
		t.Fatalf("offer the file from the friend: %v", err)
	}
	requests = waitShareRequestsFrom(t, beta, friend.DeviceID(), 1)
	if hasDownloadedName(t, beta, "friend-offer.bin") {
		t.Fatal("an undecided Friends offer wrote the file")
	}
	if err := beta.Share().Accept(ctx, requests[0].ID); err != nil {
		t.Fatalf("accept the Friends file offer: %v", err)
	}
	done = waitTransferDone(t, beta, requests[0].ID)
	if got := readDownloadedFile(t, beta, filepath.Base(done.Paths[0])); !bytes.Equal(got, friendData) {
		t.Fatal("the Friends file differs from the source")
	}
	waitTransferDone(t, friend, ids[0])

	// The restriction cannot be lifted through the Friends peer.
	if _, err := beta.RestoreDeviceTrust(ctx, friend.DeviceID()); err == nil {
		t.Fatal("restoring a Friends peer succeeded")
	}

	// Shared history stays paused and history payloads stay unavailable while
	// the restriction is in force.
	if _, _, err := beta.History().Fetch(ctx, payloadFromAlpha.ID, ""); !errors.Is(err, history.ErrNoSource) {
		t.Fatalf("fetching a history payload from the restricted peer = %v, want %v", err, history.ErrNoSource)
	}
	if _, _, err := alpha.History().Fetch(ctx, payloadFromBeta.ID, ""); !errors.Is(err, history.ErrNoSource) && !errors.Is(err, transfer.ErrDenied) {
		t.Fatalf("the restricted requester fetched a history payload: %v", err)
	}
	if historyHasText(t, beta, missedText) {
		t.Fatal("the restricted device received the missed history")
	}

	// Restore trust under the saved settings and check the published state.
	saved := peerOf(t, beta, alpha)
	if !saved.Restricted || !saved.Confirm.Clipboard || !saved.Confirm.Files || !saved.ClipboardAutoApplyDisabled {
		t.Fatalf("saved state before the restore = %+v", saved)
	}
	skip = beta.eventCount()
	restored, err := beta.RestoreDeviceTrust(ctx, alpha.DeviceID())
	if err != nil {
		t.Fatalf("restore trust: %v", err)
	}
	if restored.Restricted {
		t.Fatal("the restored peer is still restricted")
	}
	stored := peerOf(t, beta, alpha)
	if stored.Restricted {
		t.Fatal("the stored peer is still restricted")
	}
	if !stored.Confirm.Clipboard || !stored.Confirm.Files || !stored.ClipboardAutoApplyDisabled {
		t.Fatalf("restoring changed the saved settings: %+v", stored)
	}
	event, ok := beta.waitEvent(node.EventDeviceUpdated, alpha.DeviceID(), h.Timeout(), skip)
	if !ok {
		t.Fatal("the restore published no device update event")
	}
	if event.Peer != alpha.DeviceID() || event.Role != model.RolePersonal {
		t.Fatalf("the device update event is %+v, want alpha as a Personal peer", event)
	}

	// History catches up with entries from the inactive period.
	waitHistoryText(t, beta, missedText)

	// The saved confirmation flag still holds incoming items after restore.
	skip = beta.eventCount()
	const heldText = "held after restoration"
	alpha.Emit(heldText)
	held, ok := beta.waitEvent(node.EventClipApply, alpha.DeviceID(), h.Timeout(), skip)
	if !ok {
		t.Fatal("the saved confirmation flag did not hold the incoming item")
	}
	if text, set := beta.Text(); set && text == heldText {
		t.Fatal("the item reached the clipboard without confirmation")
	}
	if err := beta.Clip().ApplyHistory(ctx, held.Item); err != nil {
		t.Fatalf("apply the held item: %v", err)
	}
	beta.WaitText(heldText)

	// The saved disabled automatic update still delivers history-only.
	const restoredHistoryOnly = "history only after restoration"
	beta.Emit(restoredHistoryOnly)
	waitHistoryText(t, alpha, restoredHistoryOnly)
	if text, set := alpha.Text(); set && text == restoredHistoryOnly {
		t.Fatal("the saved disabled automatic update reached the clipboard")
	}

	// History payloads are available again in both directions.
	item, _, err := beta.History().Fetch(ctx, payloadFromAlpha.ID, "")
	if err != nil {
		t.Fatalf("fetch the history payload after restore: %v", err)
	}
	if !item.Complete {
		t.Fatal("the fetched history payload is incomplete")
	}
	item, _, err = alpha.History().Fetch(ctx, payloadFromBeta.ID, "")
	if err != nil {
		t.Fatalf("fetch the history payload from the restored peer: %v", err)
	}
	if !item.Complete {
		t.Fatal("the fetched history payload from the restored peer is incomplete")
	}

	if peerOf(t, beta, alpha).Restricted {
		t.Fatal("the peer was restricted again after restoration")
	}
	if got := peerOf(t, beta, friend); got.Restricted || got.Role != model.RoleFriends {
		t.Fatalf("the Friends peer changed state: %+v", got)
	}
	if peerOf(t, beta, gamma).Restricted {
		t.Fatal("the other Personal peer was restricted")
	}
}

// emitImage puts a clipboard image on the device, as if the user copied it.
func emitImage(n *Node, data []byte) {
	n.Clipboard().Emit(ports.Snapshot{Content: ports.Content{
		Representations: []ports.Representation{{MIME: clip.MIMEImagePNG, Data: data}},
	}})
}

// scenarioPNG encodes an image whose payload exceeds the inline limit, so a
// history-only announcement records metadata without the payload.
func scenarioPNG(t *testing.T, seed int64) []byte {
	t.Helper()

	const width, height = 320, 240
	source := image.NewNRGBA(image.Rect(0, 0, width, height))
	rng := rand.New(rand.NewSource(seed))
	for y := range height {
		for x := range width {
			source.SetNRGBA(x, y, color.NRGBA{
				R: uint8(rng.Intn(256)),
				G: uint8(rng.Intn(256)),
				B: uint8(rng.Intn(256)),
				A: 0xff,
			})
		}
	}
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, source); err != nil {
		t.Fatalf("encode the scenario image: %v", err)
	}
	if buffer.Len() <= clip.MaxInlineText {
		t.Fatalf("the scenario image is %d bytes, want more than %d", buffer.Len(), clip.MaxInlineText)
	}
	return buffer.Bytes()
}

// waitHistoryIncompleteKind waits until the history of n holds an item of the
// kind whose payload is not stored on the device.
func waitHistoryIncompleteKind(t *testing.T, n *Node, kind model.Kind) history.Item {
	t.Helper()

	deadline := time.Now().Add(n.harness.timeout)
	for time.Now().Before(deadline) {
		items, err := n.History().List(context.Background(), history.ListFilter{
			Kind:  kind,
			Limit: history.MaxListLimit,
		})
		if err != nil {
			t.Fatalf("list the history of %s: %v", n.name, err)
		}
		for _, item := range items {
			if !item.Complete && len(item.Representations) > 0 && item.Representations[0].Hash != ([32]byte{}) {
				return item
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	items, _ := n.History().List(context.Background(), history.ListFilter{
		Kind:  kind,
		Limit: history.MaxListLimit,
	})
	var summary []string
	for _, item := range items {
		state := "incomplete"
		if item.Complete {
			state = "complete"
		}
		summary = append(summary, item.ID.String()+" "+state)
	}
	t.Fatalf("node %s: no incomplete %s item in the history within %v (items: %v; events: %s)",
		n.name, kind, n.harness.timeout, summary, n.summary())
	return history.Item{}
}

// writeShareFile writes content under name and returns its path.
func writeShareFile(t *testing.T, name string, content []byte) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("write the shared file: %v", err)
	}
	return path
}

// waitShareRequestsFrom waits until the node holds want pending incoming offers
// of the peer.
func waitShareRequestsFrom(t *testing.T, n *Node, peer model.DeviceID, want int) []share.Transfer {
	t.Helper()

	deadline := time.Now().Add(n.harness.timeout)
	for time.Now().Before(deadline) {
		var requests []share.Transfer
		for _, record := range n.Share().Requests() {
			if record.Peer == peer {
				requests = append(requests, record)
			}
		}
		if len(requests) == want {
			return requests
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("node %s: pending offers from %s did not reach %d within %v",
		n.name, peerLabel(peer), want, n.harness.timeout)
	return nil
}

// waitTransferDone waits until the transfer of the node completes.
func waitTransferDone(t *testing.T, n *Node, id string) share.Transfer {
	t.Helper()

	deadline := time.Now().Add(n.harness.timeout)
	for time.Now().Before(deadline) {
		record, err := n.Share().Transfer(id)
		if err == nil && record.State == share.StateDone {
			return record
		}
		if err == nil {
			switch record.State {
			case share.StateDeclined, share.StateCanceled, share.StateFailed:
				t.Fatalf("node %s: transfer %s is %s, want %s", n.name, id, record.State, share.StateDone)
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	record, err := n.Share().Transfer(id)
	t.Fatalf("node %s: transfer %s is %s (%v), want %s within %v",
		n.name, id, record.State, err, share.StateDone, n.harness.timeout)
	return share.Transfer{}
}

// downloadedNames returns the names in the downloads directory of the node.
func downloadedNames(t *testing.T, n *Node) []string {
	t.Helper()

	entries, err := os.ReadDir(n.shareDownloads)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatalf("node %s: read the downloads directory: %v", n.name, err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

// hasDownloadedName reports whether the downloads directory of the node holds
// the name.
func hasDownloadedName(t *testing.T, n *Node, name string) bool {
	t.Helper()
	return slices.Contains(downloadedNames(t, n), name)
}

// readDownloadedFile reads the file from the downloads directory of the node.
func readDownloadedFile(t *testing.T, n *Node, name string) []byte {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(n.shareDownloads, name))
	if err != nil {
		t.Fatalf("node %s: read the downloaded file: %v", n.name, err)
	}
	return data
}
