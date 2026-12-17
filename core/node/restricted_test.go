package node

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/lebe-dev/unison/core/blob"
	"github.com/lebe-dev/unison/core/blob/transfer"
	"github.com/lebe-dev/unison/core/clip"
	"github.com/lebe-dev/unison/core/history"
	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/model/protoconv"
	"github.com/lebe-dev/unison/core/policy"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/core/session"
	"github.com/lebe-dev/unison/core/share"
	"github.com/lebe-dev/unison/core/trust"
	wirev1 "github.com/lebe-dev/unison/proto/unison/wire/v1"
)

// restrictPeer stores an inactivity restriction for peer on n.
func restrictPeer(t *testing.T, n *testNode, peer model.DeviceID) {
	t.Helper()

	ctx := context.Background()
	if _, err := n.Trust().Admit(ctx, peer, time.Now().Add(8*24*time.Hour), false); err != nil {
		t.Fatalf("restrict peer: %v", err)
	}
	record, err := n.Trust().Get(ctx, peer)
	if err != nil {
		t.Fatalf("read the restricted peer: %v", err)
	}
	if !record.Restricted {
		t.Fatal("the peer is not restricted")
	}
}

// TestNodesRestrictedClipRequiresApply checks that a restricted Personal peer
// needs the Apply flow for every incoming clipboard item, that explicit
// submissions keep their path, that policy denials still apply and that
// approving an item leaves the peer restricted.
func TestNodesRestrictedClipRequiresApply(t *testing.T) {
	a, b := clipNodes(t, 33000)
	ctx := ctxOf(t)
	events := b.subscribe(t)
	restrictPeer(t, b, a.DeviceID())

	a.clipboard.Emit(textSnapshot("restricted automatic"))
	first := waitEvent(t, events, EventClipApply, a.DeviceID())
	if _, ok := b.clipboard.LastWrite(); ok {
		t.Fatal("a restricted automatic item reached the clipboard")
	}
	if _, err := b.History().Get(ctx, first.Item.ID); err != nil {
		t.Fatalf("the held item is not in the history: %v", err)
	}

	submitText(t, a, "restricted explicit")
	second := waitEvent(t, events, EventClipApply, a.DeviceID())
	if second.Item.ID == first.Item.ID {
		t.Fatal("the explicit submission reused the held item")
	}
	if err := b.Clip().ApplyHistory(ctx, first.Item); err != nil {
		t.Fatalf("apply the first item: %v", err)
	}
	waitClipboard(t, b.clipboard, "restricted automatic")
	requireClipboardText(t, b.clipboard, "restricted automatic")
	if err := b.Clip().ApplyHistory(ctx, second.Item); err != nil {
		t.Fatalf("apply the second item: %v", err)
	}
	waitClipboard(t, b.clipboard, "restricted explicit")

	record, err := b.Trust().Get(ctx, a.DeviceID())
	if err != nil {
		t.Fatalf("read the restricted peer: %v", err)
	}
	if !record.Restricted {
		t.Fatal("approving an item restored the peer")
	}

	config := b.Policy().Config()
	config.Unmetered.Text = policy.Cell{Action: policy.ActionReject}
	b.Policy().SetConfig(config)
	live := b.subscribe(t)
	a.clipboard.Emit(textSnapshot("restricted rejected"))
	waitHistoryText(t, a, "restricted rejected")
	expectNoClipEvent(t, live, 300*time.Millisecond)
	if texts := historyTexts(t, b); containsText(texts, "restricted rejected") {
		t.Fatalf("a rejected restricted item reached the history: %v", texts)
	}
}

// containsText reports whether texts holds want.
func containsText(texts []string, want string) bool {
	for _, text := range texts {
		if text == want {
			return true
		}
	}
	return false
}

// TestNodesRestrictedHistoryOnlyDeferred checks that a restricted peer cannot
// deliver a live history-only announcement and that history catch-up after
// restoration records it without applying it.
func TestNodesRestrictedHistoryOnlyDeferred(t *testing.T) {
	a, b := clipNodes(t, 34000)
	ctx := ctxOf(t)
	events := b.subscribe(t)
	if err := b.clipboard.Write(ctx, ports.Content{
		Representations: []ports.Representation{{MIME: clip.MIMETextPlain, Data: []byte("keep me")}},
	}); err != nil {
		t.Fatalf("seed the clipboard: %v", err)
	}
	restrictPeer(t, b, a.DeviceID())

	item := announcedItem(
		a.DeviceID(), clipID(91), 100, model.KindText, clip.DefaultTextTTL,
		[]model.Representation{inlineTextRep("deferred history")},
	)
	if err := a.History().Append(ctx, item); err != nil {
		t.Fatalf("record the sender history item: %v", err)
	}
	sendHistoryOnlyAnnounce(t, a, b, item)
	time.Sleep(300 * time.Millisecond)
	if _, err := b.History().Get(ctx, item.ID); !errors.Is(err, history.ErrNotFound) {
		t.Fatalf("the restricted peer recorded the live history-only item: %v", err)
	}
	expectNoClipEvent(t, events, 100*time.Millisecond)

	if _, err := b.Trust().RestoreTrust(ctx, a.DeviceID(), time.Now()); err != nil {
		t.Fatalf("restore trust: %v", err)
	}
	resync(t, a, b)
	waitHistoryItem(t, b, item.ID)
	requireClipboardText(t, b.clipboard, "keep me")
	expectNoClipEvent(t, events, 300*time.Millisecond)

	stored, err := b.History().Get(ctx, item.ID)
	if err != nil {
		t.Fatalf("read the caught-up item: %v", err)
	}
	if err := b.Clip().ApplyHistory(ctx, stored.ClipItem); err != nil {
		t.Fatalf("apply the caught-up item: %v", err)
	}
	waitClipboard(t, b.clipboard, "deferred history")
}

// TestBluetoothRestrictedSkipsDeferredClipboard checks that a restricted peer
// gets no automatic clipboard item through the deferred Bluetooth path or a
// live Bluetooth session, while an explicit submission still uses that path.
func TestBluetoothRestrictedSkipsDeferredClipboard(t *testing.T) {
	pair := startBluetoothPair(t, 25400)
	enableBluetooth(t, pair.a, pair.b)
	blockLocalNetwork(t, pair.a, pair.b)
	waitOffline(t, pair.a, pair.b.DeviceID())
	waitOffline(t, pair.b, pair.a.DeviceID())
	restrictPeer(t, pair.a, pair.b.DeviceID())

	pair.a.clipboard.Emit(textSnapshot("suppressed deferred"))
	waitHistoryText(t, pair.a, "suppressed deferred")
	time.Sleep(400 * time.Millisecond)
	pair.a.btMu.Lock()
	burst := pair.a.btBurst
	pair.a.btMu.Unlock()
	if burst != nil {
		t.Fatal("the restricted automatic capture started a Bluetooth burst")
	}
	if pair.b.online(pair.a.DeviceID()) {
		t.Fatal("the restricted automatic capture opened a Bluetooth session")
	}
	if _, ok := pair.b.clipboard.LastWrite(); ok {
		t.Fatal("the restricted automatic capture reached the clipboard")
	}

	submitText(t, pair.a, "explicit deferred")
	waitPath(t, pair.a, pair.b.DeviceID(), model.PathBluetooth)
	waitPath(t, pair.b, pair.a.DeviceID(), model.PathBluetooth)
	waitClipboard(t, pair.b.clipboard, "explicit deferred")

	live := pair.b.subscribe(t)
	pair.a.clipboard.Emit(textSnapshot("suppressed live"))
	waitHistoryText(t, pair.a, "suppressed live")
	expectNoClipEvent(t, live, 400*time.Millisecond)
	requireClipboardText(t, pair.b.clipboard, "explicit deferred")
}

// waitShareRequests waits until the node holds want pending incoming offers.
func waitShareRequests(t *testing.T, n *testNode, want int) []share.Transfer {
	t.Helper()

	deadline := time.Now().Add(testTimeout)
	for time.Now().Before(deadline) {
		requests := n.Share().Requests()
		if len(requests) == want {
			return requests
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the node holds %d pending offers within %v, want %d", len(n.Share().Requests()), testTimeout, want)
	return nil
}

// TestShareRestrictedPeerWaitsForAccept checks that every file offer of a
// restricted Personal peer waits for its own Accept action, that accepting one
// offer does not approve another and that the peer stays restricted.
func TestShareRestrictedPeerWaitsForAccept(t *testing.T) {
	a, b := shareNodes(t, 35000, model.RolePersonal)
	ctx := ctxOf(t)
	restrictPeer(t, b, a.DeviceID())

	path1, data1 := shareFile(t, "first.bin", 1<<20)
	path2, data2 := shareFile(t, "second.bin", 2<<20)
	ids1, err := a.Share().SendPaths(ctx, []string{path1}, []model.DeviceID{b.DeviceID()})
	if err != nil {
		t.Fatalf("send the first file: %v", err)
	}
	requests := waitShareRequests(t, b, 1)
	firstID := requests[0].ID
	ids2, err := a.Share().SendPaths(ctx, []string{path2}, []model.DeviceID{b.DeviceID()})
	if err != nil {
		t.Fatalf("send the second file: %v", err)
	}
	requests = waitShareRequests(t, b, 2)
	var secondID string
	for _, request := range requests {
		if request.ID != firstID {
			secondID = request.ID
		}
	}
	if secondID == "" {
		t.Fatalf("the second offer is missing from %+v", requests)
	}
	if names := downloads(t, b); len(names) != 0 {
		t.Fatalf("undecided restricted offers wrote %v", names)
	}

	if err := b.Share().Accept(ctx, firstID); err != nil {
		t.Fatalf("accept the first offer: %v", err)
	}
	done1 := waitTransfer(t, b, firstID, share.StateDone)
	if got := readSaved(t, b, filepath.Base(done1.Paths[0])); !bytes.Equal(got, data1) {
		t.Fatal("the first saved file differs from the source")
	}
	waitTransfer(t, a, ids1[0], share.StateDone)
	if state, err := b.Share().Transfer(secondID); err != nil || state.State != share.StatePending {
		t.Fatalf("the second offer is %s (%v), want pending", state.State, err)
	}

	if err := b.Share().Accept(ctx, secondID); err != nil {
		t.Fatalf("accept the second offer: %v", err)
	}
	done2 := waitTransfer(t, b, secondID, share.StateDone)
	if got := readSaved(t, b, filepath.Base(done2.Paths[0])); !bytes.Equal(got, data2) {
		t.Fatal("the second saved file differs from the source")
	}
	waitTransfer(t, a, ids2[0], share.StateDone)

	record, err := b.Trust().Get(ctx, a.DeviceID())
	if err != nil {
		t.Fatalf("read the restricted peer: %v", err)
	}
	if !record.Restricted {
		t.Fatal("accepting an offer restored the peer")
	}
}

// TestShareRestrictedStillAppliesDenials checks that the inactivity restriction
// does not bypass a policy rejection or the blob size limit.
func TestShareRestrictedStillAppliesDenials(t *testing.T) {
	a, b := shareNodes(t, 36000, model.RolePersonal)
	ctx := ctxOf(t)
	restrictPeer(t, b, a.DeviceID())

	config := b.Policy().Config()
	config.Unmetered.Files.Action = policy.ActionReject
	b.Policy().SetConfig(config)

	path, _ := shareFile(t, "refused.bin", 1<<10)
	ids, err := a.Share().SendPaths(ctx, []string{path}, []model.DeviceID{b.DeviceID()})
	if err != nil {
		t.Fatalf("send the refused file: %v", err)
	}
	waitTransfer(t, a, ids[0], share.StateDeclined)
	if requests := b.Share().Requests(); len(requests) != 0 {
		t.Fatalf("a refused restricted offer waits for a decision: %+v", requests)
	}
	if names := downloads(t, b); len(names) != 0 {
		t.Fatalf("a refused restricted offer wrote %v", names)
	}

	config = b.Policy().Config()
	config.Unmetered.Files.Action = policy.ActionAutoApply
	b.Policy().SetConfig(config)
	if err := b.Store().Settings().SetInt(ctx, blob.SettingMaxSize, 1<<20); err != nil {
		t.Fatalf("set the blob limit: %v", err)
	}
	huge, _ := shareFile(t, "huge.bin", 1<<20+1)
	ids, err = a.Share().SendPaths(ctx, []string{huge}, []model.DeviceID{b.DeviceID()})
	if err != nil {
		t.Fatalf("send the oversized file: %v", err)
	}
	waitTransfer(t, a, ids[0], share.StateDeclined)
	if requests := b.Share().Requests(); len(requests) != 0 {
		t.Fatalf("an oversized restricted offer waits for a decision: %+v", requests)
	}
	if names := downloads(t, b); len(names) != 0 {
		t.Fatalf("an oversized restricted offer wrote %v", names)
	}

	record, err := b.Trust().Get(ctx, a.DeviceID())
	if err != nil {
		t.Fatalf("read the restricted peer: %v", err)
	}
	if !record.Restricted {
		t.Fatal("a decision changed the restriction")
	}
}

// onlineSessionOf returns the live session of n with peer.
func onlineSessionOf(t *testing.T, n *testNode, peer model.DeviceID) *session.Session {
	t.Helper()

	l := n.lookup(peer)
	if l == nil {
		t.Fatalf("the node has no link to %s", peer)
	}
	sess, _, ok := l.onlineSession()
	if !ok {
		t.Fatalf("the node has no session with %s", peer)
	}
	return sess
}

// TestNodesRestrictedHistoryPaused checks that a restricted peer neither
// starts a history exchange nor answers a version vector nor accepts a batch,
// while its entries and version vector stay intact. Clearing the restriction
// resumes the exchange on the live session.
func TestNodesRestrictedHistoryPaused(t *testing.T) {
	a, b := clipNodes(t, 37000)
	ctx := ctxOf(t)
	restrictPeer(t, b, a.DeviceID())

	own := announcedItem(
		b.DeviceID(), clipID(201), 1, model.KindText, clip.DefaultTextTTL,
		[]model.Representation{inlineTextRep("kept on b")},
	)
	if err := b.History().Append(ctx, own); err != nil {
		t.Fatalf("record the item of b: %v", err)
	}
	blocked := announcedItem(
		a.DeviceID(), clipID(202), 100, model.KindText, clip.DefaultTextTTL,
		[]model.Representation{inlineTextRep("paused history")},
	)
	if err := a.History().Append(ctx, blocked); err != nil {
		t.Fatalf("record the item of a: %v", err)
	}
	unsolicited := announcedItem(
		a.DeviceID(), clipID(203), 101, model.KindText, clip.DefaultTextTTL,
		[]model.Representation{inlineTextRep("unsolicited batch")},
	)

	beforeVector, err := b.History().Vector(ctx)
	if err != nil {
		t.Fatalf("vector of b: %v", err)
	}

	// The incoming version vector and batch from a are ignored by b.
	toB := onlineSessionOf(t, a, b.DeviceID())
	if err := a.History().Sync(ctx, toB); err != nil {
		t.Fatalf("send the version vector: %v", err)
	}
	batch := &wirev1.ControlMessage{Body: &wirev1.ControlMessage_HistoryBatch{
		HistoryBatch: &wirev1.HistoryBatch{Items: []*wirev1.ClipItem{protoconv.ClipItemToProto(unsolicited)}},
	}}
	if err := toB.Send(ctx, batch); err != nil {
		t.Fatalf("send the history batch: %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	if _, err := b.History().Get(ctx, blocked.ID); !errors.Is(err, history.ErrNotFound) {
		t.Fatalf("the restricted node recorded the incoming item: %v", err)
	}
	if _, err := b.History().Get(ctx, unsolicited.ID); !errors.Is(err, history.ErrNotFound) {
		t.Fatalf("the restricted node recorded the unsolicited batch: %v", err)
	}

	// A reconnect starts no exchange with the restricted peer in either
	// direction, and the entries and vector of b stay intact.
	resync(t, a, b)
	time.Sleep(400 * time.Millisecond)
	if _, err := b.History().Get(ctx, blocked.ID); !errors.Is(err, history.ErrNotFound) {
		t.Fatalf("a reconnect delivered the history item to the restricted peer: %v", err)
	}
	if _, err := a.History().Get(ctx, own.ID); !errors.Is(err, history.ErrNotFound) {
		t.Fatalf("the restricted peer started a sync on reconnect: %v", err)
	}
	afterVector, err := b.History().Vector(ctx)
	if err != nil {
		t.Fatalf("vector of b after the pause: %v", err)
	}
	if len(afterVector) != len(beforeVector) {
		t.Fatalf("vector of b changed from %v to %v", beforeVector, afterVector)
	}
	for origin, seq := range beforeVector {
		if afterVector[origin] != seq {
			t.Fatalf("vector of b changed from %v to %v", beforeVector, afterVector)
		}
	}
	if _, err := b.History().Get(ctx, own.ID); err != nil {
		t.Fatalf("the entry of b was lost: %v", err)
	}

	// Clearing the restriction resumes the exchange on the connected session.
	if _, err := b.Trust().RestoreTrust(ctx, a.DeviceID(), time.Now()); err != nil {
		t.Fatalf("restore trust: %v", err)
	}
	b.startHistorySync(onlineSessionOf(t, b, a.DeviceID()))
	waitHistoryItem(t, b, blocked.ID)
	a.startHistorySync(onlineSessionOf(t, a, b.DeviceID()))
	waitHistoryItem(t, a, own.ID)
}

// TestNodesRestrictedBlobAccess checks that a restricted peer is excluded as
// a payload source and that a restricted requester gets no availability or
// history payload.
func TestNodesRestrictedBlobAccess(t *testing.T) {
	a, b := clipNodes(t, 38000)
	ctx := ctxOf(t)

	data := []byte("history payload that stays unavailable")
	info, err := a.Blobs().Put(ctx, bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("put the payload on a: %v", err)
	}

	restrictPeer(t, b, a.DeviceID())
	if peers := b.BlobPeers(); len(peers) != 0 {
		t.Fatalf("b offers %d blob peers while a is restricted", len(peers))
	}
	item := announcedItem(
		a.DeviceID(), clipID(210), 1, model.KindImage, clip.DefaultImageTTL,
		[]model.Representation{{MIME: clip.MIMEImagePNG, Size: uint64(len(data)), Hash: info.Hash}},
	)
	if err := b.History().Append(ctx, item); err != nil {
		t.Fatalf("record the history item on b: %v", err)
	}
	if _, _, err := b.History().Fetch(ctx, item.ID, ""); !errors.Is(err, history.ErrNoSource) {
		t.Fatalf("fetch from a restricted source = %v, want %v", err, history.ErrNoSource)
	}

	if _, err := b.Trust().RestoreTrust(ctx, a.DeviceID(), time.Now()); err != nil {
		t.Fatalf("restore trust on b: %v", err)
	}
	restrictPeer(t, a, b.DeviceID())
	if peers := waitBlobPeers(t, b, 1); len(peers) != 1 {
		t.Fatalf("b reports %d blob peers, want 1", len(peers))
	}

	if _, _, err := b.History().Fetch(ctx, item.ID, ""); !errors.Is(err, history.ErrNoSource) {
		t.Fatalf("fetch from a denying source = %v, want %v", err, history.ErrNoSource)
	}
	sess := onlineSessionOf(t, b, a.DeviceID())
	if _, err := b.Fetcher().Fetch(ctx, transfer.FetchRequest{
		Hash:    info.Hash,
		Peers:   []transfer.Peer{sess},
		Trusted: true,
	}); !errors.Is(err, transfer.ErrDenied) {
		t.Fatalf("history payload request = %v, want %v", err, transfer.ErrDenied)
	}
	if has, err := b.Blobs().Has(ctx, info.Hash); err != nil || has {
		t.Fatalf("the denied payload reached the blob store of b: %v, %v", has, err)
	}
}

// TestShareRestrictedPeerExplicitSendCompletes checks that an explicit file
// send from a restricted peer still completes while the peer stays restricted.
func TestShareRestrictedPeerExplicitSendCompletes(t *testing.T) {
	a, b := shareNodes(t, 39000, model.RolePersonal)
	ctx := ctxOf(t)
	restrictPeer(t, b, a.DeviceID())
	if err := a.SetConfirmation(ctx, b.DeviceID(), trust.ScopeFiles, true); err != nil {
		t.Fatalf("require confirmation for the files: %v", err)
	}

	path, data := shareFile(t, "explicit.bin", 2<<20)
	ids, err := b.Share().SendPaths(ctx, []string{path}, []model.DeviceID{a.DeviceID()})
	if err != nil {
		t.Fatalf("send the file: %v", err)
	}
	requests := waitShareRequests(t, a, 1)
	if err := a.Share().Accept(ctx, requests[0].ID); err != nil {
		t.Fatalf("accept the offer: %v", err)
	}
	done := waitTransfer(t, a, requests[0].ID, share.StateDone)
	if got := readSaved(t, a, filepath.Base(done.Paths[0])); !bytes.Equal(got, data) {
		t.Fatal("the saved file differs from the source")
	}
	waitTransfer(t, b, ids[0], share.StateDone)

	record, err := b.Trust().Get(ctx, a.DeviceID())
	if err != nil {
		t.Fatalf("read the restricted peer: %v", err)
	}
	if !record.Restricted {
		t.Fatal("the explicit send restored the peer")
	}
}

// TestNodesRestoreResumesHistoryAndPublishesState checks that restoring trust
// clears the restriction, keeps the saved confirmation flags, publishes the
// device update, resumes history sync on the connected session and applies the
// saved confirmation flag to later clipboard items.
func TestNodesRestoreResumesHistoryAndPublishesState(t *testing.T) {
	a, b := clipNodes(t, 45500)
	ctx := ctxOf(t)
	if _, err := b.Trust().SetRequireConfirmation(ctx, a.DeviceID(), trust.ScopeClipboard, true); err != nil {
		t.Fatalf("set the saved confirmation flag: %v", err)
	}
	if _, err := b.Trust().SetConfirmRemote(ctx, a.DeviceID(), trust.Confirmations{Files: true}); err != nil {
		t.Fatalf("set the saved reported flag: %v", err)
	}
	restrictPeer(t, b, a.DeviceID())
	restricted, err := b.Trust().Get(ctx, a.DeviceID())
	if err != nil {
		t.Fatalf("read the restricted peer: %v", err)
	}
	if l := b.lookup(a.DeviceID()); l != nil {
		l.setPeer(restricted)
	}

	item := announcedItem(
		a.DeviceID(), clipID(220), 1, model.KindText, clip.DefaultTextTTL,
		[]model.Representation{inlineTextRep("history from the inactive period")},
	)
	if err := a.History().Append(ctx, item); err != nil {
		t.Fatalf("record the missed history item: %v", err)
	}
	if _, err := b.History().Get(ctx, item.ID); !errors.Is(err, history.ErrNotFound) {
		t.Fatalf("the restricted peer already holds the item: %v", err)
	}

	events := b.subscribe(t)
	restored, err := b.RestoreDeviceTrust(ctx, a.DeviceID())
	if err != nil {
		t.Fatalf("restore trust: %v", err)
	}
	if restored.Restricted {
		t.Fatal("the restored peer is still restricted")
	}
	stored, err := b.Trust().Get(ctx, a.DeviceID())
	if err != nil {
		t.Fatalf("read the restored peer: %v", err)
	}
	if stored.Restricted {
		t.Fatal("the stored peer is still restricted")
	}
	if !stored.Confirm.Clipboard || !stored.ConfirmRemote.Files {
		t.Fatalf("restoring changed the confirmation flags: %+v", stored)
	}
	l := b.lookup(a.DeviceID())
	if l == nil {
		t.Fatal("the node has no link to the restored peer")
	}
	l.mu.Lock()
	linkPeer := l.peer
	l.mu.Unlock()
	if linkPeer.Restricted {
		t.Fatal("the link kept the restriction")
	}

	event := waitEvent(t, events, EventDeviceUpdated, a.DeviceID())
	if event.Peer != a.DeviceID() {
		t.Fatalf("the device event names %s, want %s", event.Peer, a.DeviceID())
	}
	waitHistoryItem(t, b, item.ID)

	// The saved confirmation flag still holds incoming clipboard items.
	a.clipboard.Emit(textSnapshot("held after restoration"))
	held := waitEvent(t, events, EventClipApply, a.DeviceID())
	if content, ok := b.clipboard.LastWrite(); ok {
		for _, rep := range content.Representations {
			if rep.MIME == clip.MIMETextPlain && string(rep.Data) == "held after restoration" {
				t.Fatal("the item of the restored peer reached the clipboard without confirmation")
			}
		}
	}
	if err := b.Clip().ApplyHistory(ctx, held.Item); err != nil {
		t.Fatalf("apply the held item: %v", err)
	}
	waitClipboard(t, b.clipboard, "held after restoration")
	stored, err = b.Trust().Get(ctx, a.DeviceID())
	if err != nil {
		t.Fatalf("read the restored peer after apply: %v", err)
	}
	if !stored.Confirm.Clipboard || !stored.ConfirmRemote.Files || stored.Restricted {
		t.Fatalf("the saved flags or restriction changed after apply: %+v", stored)
	}
}

// TestNodesRestoreDuringSessionChangeResumesHistory checks that a transport
// change during restoration does not keep the restriction and that the next
// admitted session starts the history exchange with the committed state.
func TestNodesRestoreDuringSessionChangeResumesHistory(t *testing.T) {
	a, b := clipNodes(t, 47500)
	ctx := ctxOf(t)
	restrictPeer(t, b, a.DeviceID())

	item := announcedItem(
		a.DeviceID(), clipID(221), 2, model.KindText, clip.DefaultTextTTL,
		[]model.Representation{inlineTextRep("history across the transport change")},
	)
	if err := a.History().Append(ctx, item); err != nil {
		t.Fatalf("record the missed history item: %v", err)
	}

	before := b.generation(a.DeviceID())
	events := b.subscribe(t)
	unlock := b.lockPeer(a.DeviceID())
	type restoreResult struct {
		peer trust.Peer
		err  error
	}
	result := make(chan restoreResult, 1)
	go func() {
		peer, err := b.RestoreDeviceTrust(ctx, a.DeviceID())
		result <- restoreResult{peer: peer, err: err}
	}()
	time.Sleep(20 * time.Millisecond)
	b.closeSessions()
	unlock()

	restored := <-result
	if restored.err != nil {
		t.Fatalf("restore trust during the session change: %v", restored.err)
	}
	if restored.peer.Restricted {
		t.Fatal("the restored peer is still restricted")
	}
	waitNewSession(t, b, a.DeviceID(), before)
	waitHistoryItem(t, b, item.ID)
	waitEvent(t, events, EventDeviceUpdated, a.DeviceID())

	stored, err := b.Trust().Get(ctx, a.DeviceID())
	if err != nil {
		t.Fatalf("read the restored peer: %v", err)
	}
	if stored.Restricted {
		t.Fatal("the new session restricted the peer again")
	}
	l := b.lookup(a.DeviceID())
	if l == nil {
		t.Fatal("the node has no link to the restored peer")
	}
	l.mu.Lock()
	linkPeer := l.peer
	l.mu.Unlock()
	if linkPeer.Restricted {
		t.Fatal("the new session kept the restriction")
	}
}

// TestNodesRemoteConfirmationsKeepRestriction checks that signed confirmation
// requests and reported peer flags cannot remove an inactivity restriction.
func TestNodesRemoteConfirmationsKeepRestriction(t *testing.T) {
	a, b := clipNodes(t, 48500)
	ctx := ctxOf(t)
	restrictPeer(t, b, a.DeviceID())

	if err := a.RequestPeerConfirmation(ctx, b.DeviceID(), trust.ScopeClipboard, true); err != nil {
		t.Fatalf("request the confirmation flag: %v", err)
	}
	waitPeerFlags(t, b, a.DeviceID(), false, trust.Confirmations{Clipboard: true})
	if err := a.SetConfirmation(ctx, b.DeviceID(), trust.ScopeFiles, true); err != nil {
		t.Fatalf("set and report the files flag: %v", err)
	}
	waitPeerFlags(t, b, a.DeviceID(), true, trust.Confirmations{Files: true})

	stored, err := b.Trust().Get(ctx, a.DeviceID())
	if err != nil {
		t.Fatalf("read the restricted peer: %v", err)
	}
	if !stored.Restricted {
		t.Fatal("a confirmation update removed the restriction")
	}
	if !stored.Confirm.Clipboard || !stored.ConfirmRemote.Files {
		t.Fatalf("the confirmation updates were not recorded: %+v", stored)
	}
}
