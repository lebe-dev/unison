package node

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
	"testing"
	"time"

	"golang.org/x/image/tiff"
	"lukechampine.com/blake3"

	"github.com/lebe-dev/unison/core/clip"
	"github.com/lebe-dev/unison/core/history"
	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/model/protoconv"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/core/ports/fake"
	"github.com/lebe-dev/unison/core/transport/vnet"
	"github.com/lebe-dev/unison/core/trust"
	wirev1 "github.com/lebe-dev/unison/proto/unison/wire/v1"
)

// clipNodes starts two paired nodes of the virtual network.
func clipNodes(t *testing.T, base int) (*testNode, *testNode) {
	t.Helper()
	return clipNodesTuned(t, base, nil)
}

// clipNodesTuned starts two paired nodes and lets the test adjust each before
// start.
func clipNodesTuned(t *testing.T, base int, tune func(a, b *testNode)) (*testNode, *testNode) {
	t.Helper()

	network := vnet.NewNetwork()
	t.Cleanup(func() { _ = network.Close() })
	bus := fake.NewBus()

	a := newTestNode(t, network, bus, base)
	b := newTestNode(t, network, bus, base+1000)
	if tune != nil {
		tune(a, b)
	}
	a.start(t)
	b.start(t)

	a.pair(t, b)
	b.pair(t, a)
	waitOnline(t, a, b.DeviceID())
	waitOnline(t, b, a.DeviceID())
	small, large := smaller(a, b)
	waitSingleConnection(t, small, large)
	return a, b
}

// withoutClipCapability removes clip.Capability from a node so it behaves like
// a device that does not accept history-only announcements.
func withoutClipCapability(n *testNode) {
	capabilities := make([]string, 0, len(n.cfg.Capabilities))
	for _, capability := range n.cfg.Capabilities {
		if capability != clip.Capability {
			capabilities = append(capabilities, capability)
		}
	}
	n.cfg.Capabilities = capabilities
}

// testImage draws a small test image.
func testImage(width, height int) image.Image {
	source := image.NewRGBA(image.Rect(0, 0, width, height))
	for x := range width {
		for y := range height {
			source.Set(x, y, color.RGBA{R: uint8(x * 6), G: uint8(y * 6), B: 0x30, A: 0xff})
		}
	}
	return source
}

// pngBytes encodes a test image as PNG.
func pngBytes(t *testing.T, width, height int) []byte {
	t.Helper()

	var buffer bytes.Buffer
	if err := png.Encode(&buffer, testImage(width, height)); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buffer.Bytes()
}

// tiffBytes encodes a test image as TIFF.
func tiffBytes(t *testing.T, width, height int) []byte {
	t.Helper()

	var buffer bytes.Buffer
	if err := tiff.Encode(&buffer, testImage(width, height), nil); err != nil {
		t.Fatalf("encode tiff: %v", err)
	}
	return buffer.Bytes()
}

// noisyImage draws an image that does not compress.
func noisyImage(width, height int) image.Image {
	source := image.NewNRGBA(image.Rect(0, 0, width, height))
	seed := rand.New(rand.NewSource(1))
	for y := range height {
		for x := range width {
			source.SetNRGBA(x, y, color.NRGBA{
				R: uint8(seed.Intn(256)),
				G: uint8(seed.Intn(256)),
				B: uint8(seed.Intn(256)),
				A: 0xff,
			})
		}
	}
	return source
}

// imageSnapshot returns clipboard content with one image.
func imageSnapshot(mime string, data []byte) ports.Snapshot {
	return ports.Snapshot{Content: ports.Content{
		Representations: []ports.Representation{{MIME: mime, Data: data}},
	}}
}

// waitClipboardImage waits until the clipboard holds an image of the given size.
func waitClipboardImage(t *testing.T, clipboard *fake.Clipboard, width, height int) []byte {
	t.Helper()

	deadline := time.Now().Add(testTimeout)
	for time.Now().Before(deadline) {
		if content, ok := clipboard.LastWrite(); ok {
			for _, rep := range content.Representations {
				if rep.MIME != clip.MIMEImagePNG {
					continue
				}
				decoded, err := png.Decode(bytes.NewReader(rep.Data))
				if err != nil {
					continue
				}
				if decoded.Bounds() == image.Rect(0, 0, width, height) {
					return rep.Data
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the clipboard did not receive a %dx%d image within %v", width, height, testTimeout)
	return nil
}

// TestNodesClipImage moves an image from one device to the other.
func TestNodesClipImage(t *testing.T) {
	a, b := clipNodes(t, 40000)
	events := b.subscribe(t)

	data := pngBytes(t, 24, 18)
	a.clipboard.Emit(imageSnapshot(clip.MIMEImagePNG, data))
	waitClipboardImage(t, b.clipboard, 24, 18)

	event := waitEvent(t, events, EventClipboard, a.DeviceID())
	if event.Local {
		t.Fatal("an incoming item is marked as local")
	}
	if event.Item.Kind != model.KindImage {
		t.Fatalf("item kind is %s, want image", event.Item.Kind)
	}
	if len(event.Item.Representations) == 0 || event.Item.Representations[0].MIME != clip.MIMEImagePNG {
		t.Fatal("the applied item carries no png representation")
	}
}

// TestNodesClipBlobImage checks that an image above the inline limit arrives.
// The payload travels through the blob store, so the announcement handler must
// not fetch it while it holds the control stream of the session.
func TestNodesClipBlobImage(t *testing.T) {
	a, b := clipNodes(t, 54000)
	events := b.subscribe(t)

	var buffer bytes.Buffer
	if err := png.Encode(&buffer, noisyImage(320, 240)); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	data := buffer.Bytes()
	if len(data) <= clip.MaxInlineText {
		t.Fatalf("the test image is %d bytes, want more than %d", len(data), clip.MaxInlineText)
	}

	a.clipboard.Emit(imageSnapshot(clip.MIMEImagePNG, data))
	if applied := waitClipboardImage(t, b.clipboard, 320, 240); !bytes.Equal(applied, data) {
		t.Fatal("the applied image differs from the announced one")
	}

	event := waitEvent(t, events, EventClipboard, a.DeviceID())
	if event.Item.Kind != model.KindImage {
		t.Fatalf("item kind is %s, want image", event.Item.Kind)
	}
}

// TestNodesClipTIFF checks that a TIFF image arrives as PNG.
func TestNodesClipTIFF(t *testing.T) {
	a, b := clipNodes(t, 42000)
	events := b.subscribe(t)

	a.clipboard.Emit(imageSnapshot("image/tiff", tiffBytes(t, 20, 12)))
	pngData := waitClipboardImage(t, b.clipboard, 20, 12)

	event := waitEvent(t, events, EventClipboard, a.DeviceID())
	reps := event.Item.Representations
	if len(reps) == 0 || reps[0].MIME != clip.MIMEImagePNG {
		t.Fatalf("the item holds %d representations", len(reps))
	}
	if reps[0].Hash != blake3.Sum256(pngData) {
		t.Fatal("the png of the item differs from the applied image")
	}
}

// TestNodesClipFileKeepsMetadata checks that a file above the inline limit
// travels as metadata and is fetched on request.
func TestNodesClipFileKeepsMetadata(t *testing.T) {
	a, b := clipNodes(t, 44000)
	events := b.subscribe(t)

	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()

	data := bytes.Repeat([]byte("unison file content "), 12*1024)
	path := filepath.Join(t.TempDir(), "report.bin")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}

	item, err := a.Clip().Submit(ctx, ports.Content{Representations: []ports.Representation{
		{MIME: clip.MIMEUnisonFile, FilePath: path},
	}})
	if err != nil {
		t.Fatalf("submit file: %v", err)
	}

	event := waitEvent(t, events, EventClipDownload, a.DeviceID())
	if event.Item.ID != item.ID {
		t.Fatalf("event is for %s, want %s", event.Item.ID, item.ID)
	}
	if content, ok := b.clipboard.LastWrite(); ok {
		t.Fatalf("a metadata item reached the clipboard: %v", content)
	}

	stored, err := b.History().Get(ctx, item.ID)
	if err != nil {
		t.Fatalf("read the history item: %v", err)
	}
	if stored.Complete {
		t.Fatal("the payload of the item is reported as stored")
	}
	if len(stored.Representations) != 1 {
		t.Fatalf("got %d representations, want one", len(stored.Representations))
	}
	rep := stored.Representations[0]
	if rep.MIME != clip.MIMEUnisonFile || rep.FileName != "report.bin" {
		t.Fatalf("representation is %s %q", rep.MIME, rep.FileName)
	}
	if rep.Size != uint64(len(data)) || len(rep.Inline) != 0 {
		t.Fatalf("representation is %d bytes with %d bytes inline", rep.Size, len(rep.Inline))
	}
	if rep.MTime.IsZero() {
		t.Fatal("the file modification time is lost")
	}

	dir := t.TempDir()
	downloaded, paths, err := b.History().Fetch(ctx, item.ID, dir)
	if err != nil {
		t.Fatalf("fetch the payload: %v", err)
	}
	if !downloaded.Complete {
		t.Fatal("the fetched item is incomplete")
	}
	if len(paths) != 1 {
		t.Fatalf("fetch wrote %d paths", len(paths))
	}
	saved, err := os.ReadFile(paths[0])
	if err != nil {
		t.Fatalf("read the downloaded file: %v", err)
	}
	if !bytes.Equal(saved, data) {
		t.Fatal("the downloaded file differs from the original")
	}
}

// TestNodesClipFileBelowLimit checks that a small file travels inline.
func TestNodesClipFileBelowLimit(t *testing.T) {
	a, b := clipNodes(t, 46000)
	events := b.subscribe(t)

	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()

	data := []byte("a small attachment")
	path := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}

	item, err := a.Clip().Submit(ctx, ports.Content{Representations: []ports.Representation{
		{MIME: clip.MIMEUnisonFile, FilePath: path},
	}})
	if err != nil {
		t.Fatalf("submit file: %v", err)
	}

	waitEvent(t, events, EventClipDownload, a.DeviceID())
	stored, err := b.History().Get(ctx, item.ID)
	if err != nil {
		t.Fatalf("read the history item: %v", err)
	}
	if len(stored.Representations) != 1 || !bytes.Equal(stored.Representations[0].Inline, data) {
		t.Fatal("the small file does not travel inline")
	}
}

// TestNodesClipConfirm checks that a peer with the confirmation flag produces a
// pending item.
func TestNodesClipConfirm(t *testing.T) {
	a, b := clipNodes(t, 48000)
	events := b.subscribe(t)

	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	if _, err := b.Trust().SetRequireConfirmation(ctx, a.DeviceID(), trust.ScopeClipboard, true); err != nil {
		t.Fatalf("require confirmation: %v", err)
	}

	a.clipboard.Emit(textSnapshot("confirm me"))
	event := waitEvent(t, events, EventClipApply, a.DeviceID())
	if event.Item.Kind != model.KindText {
		t.Fatalf("item kind is %s", event.Item.Kind)
	}
	if _, ok := b.clipboard.LastWrite(); ok {
		t.Fatal("the item reached the clipboard without confirmation")
	}
	if _, err := b.History().Get(ctx, event.Item.ID); err != nil {
		t.Fatalf("the pending item is not in the history: %v", err)
	}
}

// sendHistoryOnlyAnnounce sends a history-only clipboard announcement from one
// node to the other.
func sendHistoryOnlyAnnounce(t *testing.T, from, to *testNode, item model.ClipItem) {
	t.Helper()

	l := from.lookup(to.DeviceID())
	if l == nil {
		t.Fatalf("no link from %s to %s", from.DeviceID(), to.DeviceID())
	}
	sess, _, ok := l.onlineSession()
	if !ok {
		t.Fatalf("no session from %s to %s", from.DeviceID(), to.DeviceID())
	}
	msg := &wirev1.ControlMessage{
		Body: &wirev1.ControlMessage_ClipAnnounce{
			ClipAnnounce: &wirev1.ClipAnnounce{
				Item:        protoconv.ClipItemToProto(item),
				HistoryOnly: true,
			},
		},
	}
	if err := sess.Send(context.Background(), msg); err != nil {
		t.Fatalf("send the clip announcement: %v", err)
	}
}

// announcedItem builds a clipboard item as a peer would announce it.
func announcedItem(
	origin model.DeviceID,
	id model.ClipID,
	seq uint64,
	kind model.Kind,
	ttl time.Duration,
	reps []model.Representation,
) model.ClipItem {
	created := time.Now().Truncate(time.Millisecond)
	return model.ClipItem{
		ID:              id,
		Origin:          origin,
		Seq:             seq,
		CreatedAt:       created,
		ExpiresAt:       created.Add(ttl),
		Kind:            kind,
		Source:          model.SourceClipboard,
		Representations: reps,
	}
}

// inlineTextRep builds an inline plain text representation.
func inlineTextRep(text string) model.Representation {
	data := []byte(text)
	return model.Representation{
		MIME:   clip.MIMETextPlain,
		Size:   uint64(len(data)),
		Hash:   blake3.Sum256(data),
		Inline: data,
	}
}

// requireClipboardText checks the plain text the clipboard holds now.
func requireClipboardText(t *testing.T, clipboard *fake.Clipboard, want string) {
	t.Helper()

	content, ok := clipboard.LastWrite()
	if !ok {
		t.Fatalf("the clipboard is empty, want %q", want)
	}
	for _, rep := range content.Representations {
		if rep.MIME == clip.MIMETextPlain {
			if got := string(rep.Data); got != want {
				t.Fatalf("clipboard holds %q, want %q", got, want)
			}
			return
		}
	}
	t.Fatalf("the clipboard holds no plain text, want %q", want)
}

// expectNoClipEvent fails when a clipboard event arrives within the window.
func expectNoClipEvent(t *testing.T, sub *Subscriber, window time.Duration) {
	t.Helper()

	timeout := time.After(window)
	for {
		select {
		case event, ok := <-sub.Events():
			if !ok {
				return
			}
			switch event.Kind {
			case EventClipboard, EventClipDownload, EventClipApply:
				t.Fatalf("unexpected %s event for %s", event.Kind, event.Item.ID)
			}
		case <-timeout:
			return
		}
	}
}

// TestNodesAdvertiseClipHistoryOnly checks that new nodes announce support for
// history-only announcements in the session handshake.
func TestNodesAdvertiseClipHistoryOnly(t *testing.T) {
	a, b := clipNodes(t, 63000)

	for _, pair := range [][2]*testNode{{a, b}, {b, a}} {
		l := pair[0].lookup(pair[1].DeviceID())
		if l == nil {
			t.Fatalf("no link from %s to %s", pair[0].DeviceID(), pair[1].DeviceID())
		}
		sess, _, ok := l.onlineSession()
		if !ok {
			t.Fatalf("no session from %s to %s", pair[0].DeviceID(), pair[1].DeviceID())
		}
		if !sess.HasCapability(clip.Capability) {
			t.Fatalf("%s did not announce %s", pair[1].DeviceID(), clip.Capability)
		}
	}
}

// TestNodesReceiveHistoryOnlyAnnouncements checks that allowed history-only
// items reach the history without touching the clipboard or prompting, and that
// manual copy applies them normally.
func TestNodesReceiveHistoryOnlyAnnouncements(t *testing.T) {
	a, b := clipNodes(t, 64000)
	events := b.subscribe(t)
	ctx := ctxOf(t)

	keep := []byte("keep me")
	if err := b.clipboard.Write(ctx, ports.Content{
		Representations: []ports.Representation{{MIME: clip.MIMETextPlain, Data: keep}},
	}); err != nil {
		t.Fatalf("seed the clipboard: %v", err)
	}

	text := "history only text"
	textID := clipID(71)
	sendHistoryOnlyAnnounce(t, a, b, announcedItem(
		a.DeviceID(), textID, 100, model.KindText, clip.DefaultTextTTL,
		[]model.Representation{inlineTextRep(text)},
	))
	waitHistoryItem(t, b, textID)
	requireClipboardText(t, b.clipboard, "keep me")

	imageData := pngBytes(t, 12, 10)
	imageID := clipID(72)
	sendHistoryOnlyAnnounce(t, a, b, announcedItem(
		a.DeviceID(), imageID, 101, model.KindImage, clip.DefaultImageTTL,
		[]model.Representation{{
			MIME:   clip.MIMEImagePNG,
			Size:   uint64(len(imageData)),
			Hash:   blake3.Sum256(imageData),
			Inline: imageData,
		}},
	))
	waitHistoryItem(t, b, imageID)
	requireClipboardText(t, b.clipboard, "keep me")

	fileData := bytes.Repeat([]byte("file data "), 128)
	fileID := clipID(73)
	sendHistoryOnlyAnnounce(t, a, b, announcedItem(
		a.DeviceID(), fileID, 102, model.KindFiles, clip.DefaultFilesTTL,
		[]model.Representation{{
			MIME:     clip.MIMEUnisonFile,
			FileName: "report.bin",
			Size:     uint64(len(fileData)),
			Hash:     blake3.Sum256(fileData),
			MTime:    time.Now().Truncate(time.Millisecond),
		}},
	))
	waitHistoryItem(t, b, fileID)
	requireClipboardText(t, b.clipboard, "keep me")
	file, err := b.History().Get(ctx, fileID)
	if err != nil {
		t.Fatalf("read the history file item: %v", err)
	}
	if file.Complete {
		t.Fatal("the history-only file item downloaded its payload")
	}
	expectNoClipEvent(t, events, 200*time.Millisecond)

	stored, err := b.History().Get(ctx, textID)
	if err != nil {
		t.Fatalf("read the history text item: %v", err)
	}
	if err := b.Clip().ApplyHistory(ctx, stored.ClipItem); err != nil {
		t.Fatalf("copy the history item: %v", err)
	}
	waitClipboard(t, b.clipboard, text)
	content, ok := b.clipboard.LastWrite()
	if !ok || content.ItemID != textID.String() {
		t.Fatalf("the copied clipboard names %q, want %q", content.ItemID, textID.String())
	}

	if err := b.Clip().Pause(ctx, time.Time{}); err != nil {
		t.Fatalf("pause the pipeline: %v", err)
	}
	pausedID := clipID(74)
	sendHistoryOnlyAnnounce(t, a, b, announcedItem(
		a.DeviceID(), pausedID, 103, model.KindText, clip.DefaultTextTTL,
		[]model.Representation{inlineTextRep("held while paused")},
	))
	time.Sleep(300 * time.Millisecond)
	if _, err := b.History().Get(ctx, pausedID); !errors.Is(err, history.ErrNotFound) {
		t.Fatalf("the paused history-only item is in the history: %v", err)
	}
	if err := b.Clip().Resume(ctx); err != nil {
		t.Fatalf("resume the pipeline: %v", err)
	}
}

// TestNodesAutomaticCapturePreferenceHistoryOnly checks that a disabled
// preference turns an automatic capture into a history-only announcement for a
// supported recipient.
func TestNodesAutomaticCapturePreferenceHistoryOnly(t *testing.T) {
	a, b := clipNodes(t, 36000)
	ctx := ctxOf(t)
	events := b.subscribe(t)

	if err := a.SetAutomaticClipboardUpdate(ctx, b.DeviceID(), false); err != nil {
		t.Fatalf("disable automatic updates: %v", err)
	}

	a.clipboard.Emit(textSnapshot("history only capture"))
	waitHistoryText(t, b, "history only capture")
	if _, ok := b.clipboard.LastWrite(); ok {
		t.Fatal("a disabled capture reached the recipient clipboard")
	}
	expectNoClipEvent(t, events, 300*time.Millisecond)
}

// TestNodesExplicitSubmitIgnoresDisabledPreference checks that an explicit
// clipboard submission keeps normal delivery and confirmation behavior.
func TestNodesExplicitSubmitIgnoresDisabledPreference(t *testing.T) {
	a, b := clipNodes(t, 37000)
	ctx := ctxOf(t)

	if err := a.SetAutomaticClipboardUpdate(ctx, b.DeviceID(), false); err != nil {
		t.Fatalf("disable automatic updates: %v", err)
	}
	submitText(t, a, "explicit submission applies")
	waitClipboard(t, b.clipboard, "explicit submission applies")
	waitHistoryText(t, b, "explicit submission applies")

	// A file offer submitted explicitly stays a normal metadata item.
	path := filepath.Join(t.TempDir(), "explicit.bin")
	data := bytes.Repeat([]byte("explicit file "), 128)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	events := b.subscribe(t)
	item, err := a.Clip().Submit(ctx, ports.Content{Representations: []ports.Representation{
		{MIME: clip.MIMEUnisonFile, FilePath: path},
	}})
	if err != nil {
		t.Fatalf("submit explicit file: %v", err)
	}
	event := waitEvent(t, events, EventClipDownload, a.DeviceID())
	if event.Item.ID != item.ID {
		t.Fatalf("download event is for %s, want %s", event.Item.ID, item.ID)
	}
}

// TestNodesDisabledPreferenceLeavesOtherRecipientsNormal checks that a
// disabled preference targets one recipient only.
func TestNodesDisabledPreferenceLeavesOtherRecipientsNormal(t *testing.T) {
	network := vnet.NewNetwork()
	t.Cleanup(func() { _ = network.Close() })
	bus := fake.NewBus()
	a := newTestNode(t, network, bus, 38000)
	b := newTestNode(t, network, bus, 39000)
	c := newTestNode(t, network, bus, 40000)
	for _, n := range []*testNode{a, b, c} {
		n.start(t)
	}
	mesh(t, a, b, c)

	ctx := ctxOf(t)
	if err := a.SetAutomaticClipboardUpdate(ctx, b.DeviceID(), false); err != nil {
		t.Fatalf("disable automatic updates: %v", err)
	}
	events := b.subscribe(t)

	a.clipboard.Emit(textSnapshot("to every recipient"))
	waitClipboard(t, c.clipboard, "to every recipient")
	waitHistoryText(t, b, "to every recipient")
	if _, ok := b.clipboard.LastWrite(); ok {
		t.Fatal("the disabled recipient received the capture on its clipboard")
	}
	expectNoClipEvent(t, events, 300*time.Millisecond)
}

// TestNodesDisabledCaptureWithholdsAnnouncementToOlderRecipient checks that a
// disabled capture sends no live announcement to a recipient without the
// history-only capability.
func TestNodesDisabledCaptureWithholdsAnnouncementToOlderRecipient(t *testing.T) {
	a, b := clipNodesTuned(t, 41000, func(_, b *testNode) {
		withoutClipCapability(b)
	})
	ctx := ctxOf(t)
	l := a.lookup(b.DeviceID())
	if l == nil {
		t.Fatalf("no link from %s to %s", a.DeviceID(), b.DeviceID())
	}
	sess, _, ok := l.onlineSession()
	if !ok {
		t.Fatalf("no session from %s to %s", a.DeviceID(), b.DeviceID())
	}
	if sess.HasCapability(clip.Capability) {
		t.Fatalf("the older recipient still advertises %s", clip.Capability)
	}
	// Let the initial history exchange finish so only a live announcement
	// could record the item on the recipient.
	time.Sleep(300 * time.Millisecond)

	if err := a.SetAutomaticClipboardUpdate(ctx, b.DeviceID(), false); err != nil {
		t.Fatalf("disable automatic updates: %v", err)
	}
	events := b.subscribe(t)

	a.clipboard.Emit(textSnapshot("withheld from older"))
	id := waitHistoryText(t, a, "withheld from older")
	expectNoClipEvent(t, events, 300*time.Millisecond)
	if _, ok := b.clipboard.LastWrite(); ok {
		t.Fatal("the older recipient received the disabled capture on its clipboard")
	}
	if _, err := b.History().Get(ctx, id); !errors.Is(err, history.ErrNotFound) {
		t.Fatalf("the older recipient received the disabled live announcement: %v", err)
	}
}

// TestNodesAutomaticCapturePreferenceAppliesLive checks that the preference is
// read at announcement time: changing it affects subsequent captures without a
// reconnect and does not apply earlier history entries retroactively.
func TestNodesAutomaticCapturePreferenceAppliesLive(t *testing.T) {
	a, b := clipNodes(t, 42000)
	ctx := ctxOf(t)
	events := b.subscribe(t)

	if err := a.SetAutomaticClipboardUpdate(ctx, b.DeviceID(), false); err != nil {
		t.Fatalf("disable automatic updates: %v", err)
	}
	a.clipboard.Emit(textSnapshot("before enabling"))
	waitHistoryText(t, b, "before enabling")
	if _, ok := b.clipboard.LastWrite(); ok {
		t.Fatal("the disabled capture reached the clipboard")
	}
	expectNoClipEvent(t, events, 250*time.Millisecond)

	generation := a.generation(b.DeviceID())
	if err := a.SetAutomaticClipboardUpdate(ctx, b.DeviceID(), true); err != nil {
		t.Fatalf("enable automatic updates: %v", err)
	}
	expectNoClipEvent(t, events, 200*time.Millisecond)
	a.clipboard.Emit(textSnapshot("after enabling"))
	waitClipboard(t, b.clipboard, "after enabling")
	waitHistoryText(t, b, "after enabling")
	if got := a.generation(b.DeviceID()); got != generation {
		t.Fatalf("the session was replaced from %d to %d", generation, got)
	}
}

// TestNodesOfflineDisabledRecipientCatchesUpWithoutApply checks that an
// offline recipient with disabled automatic updates receives missed captures
// through history reconciliation without changing its clipboard.
func TestNodesOfflineDisabledRecipientCatchesUpWithoutApply(t *testing.T) {
	network := vnet.NewNetwork()
	t.Cleanup(func() { _ = network.Close() })
	bus := fake.NewBus()
	a := newTestNodeWith(t, network, bus, 60500, t.TempDir(), fake.NewKeystore(), fastTransport)
	b := newTestNodeWith(t, network, bus, 61500, t.TempDir(), fake.NewKeystore(), fastTransport)
	for _, n := range []*testNode{a, b} {
		n.start(t)
	}
	a.pair(t, b)
	b.pair(t, a)
	waitOnline(t, a, b.DeviceID())
	waitOnline(t, b, a.DeviceID())
	small, large := smaller(a, b)
	waitSingleConnection(t, small, large)
	ctx := ctxOf(t)

	if err := a.SetAutomaticClipboardUpdate(ctx, b.DeviceID(), false); err != nil {
		t.Fatalf("disable automatic updates: %v", err)
	}
	if err := b.clipboard.Write(ctx, ports.Content{
		Representations: []ports.Representation{{MIME: clip.MIMETextPlain, Data: []byte("keep me")}},
	}); err != nil {
		t.Fatalf("seed the clipboard: %v", err)
	}

	b.sockets.disconnect()
	waitOffline(t, a, b.DeviceID())
	waitOffline(t, b, a.DeviceID())

	a.clipboard.Emit(textSnapshot("missed while offline"))
	missedID := waitHistoryText(t, a, "missed while offline")

	b.sockets.reconnect()
	waitOnline(t, a, b.DeviceID())
	waitOnline(t, b, a.DeviceID())
	waitHistoryItem(t, b, missedID)
	requireClipboardText(t, b.clipboard, "keep me")
}

// TestNodesOlderRecipientDisabledCaptureCatchesUp checks that a disabled
// capture is not announced live to a recipient without history-only support
// and reaches its history through reconciliation on reconnect.
func TestNodesOlderRecipientDisabledCaptureCatchesUp(t *testing.T) {
	a, b := clipNodesTuned(t, 60600, func(_, b *testNode) {
		withoutClipCapability(b)
	})
	ctx := ctxOf(t)
	events := b.subscribe(t)

	if err := a.SetAutomaticClipboardUpdate(ctx, b.DeviceID(), false); err != nil {
		t.Fatalf("disable automatic updates: %v", err)
	}
	if err := b.clipboard.Write(ctx, ports.Content{
		Representations: []ports.Representation{{MIME: clip.MIMETextPlain, Data: []byte("keep me")}},
	}); err != nil {
		t.Fatalf("seed the clipboard: %v", err)
	}

	a.clipboard.Emit(textSnapshot("missed from older"))
	missedID := waitHistoryText(t, a, "missed from older")
	expectNoClipEvent(t, events, 300*time.Millisecond)
	if _, err := b.History().Get(ctx, missedID); !errors.Is(err, history.ErrNotFound) {
		t.Fatalf("the older recipient received the live announcement: %v", err)
	}
	requireClipboardText(t, b.clipboard, "keep me")

	resync(t, a, b)
	waitHistoryItem(t, b, missedID)
	requireClipboardText(t, b.clipboard, "keep me")
	expectNoClipEvent(t, events, 300*time.Millisecond)
}

// TestNodesOlderRecipientCatchUpSurvivesLiveCapture checks that a live entry
// delivered after re-enabling automatic updates does not hide the missed
// disabled capture from reconciliation, and that catch-up does not apply the
// missed entry retroactively.
func TestNodesOlderRecipientCatchUpSurvivesLiveCapture(t *testing.T) {
	a, b := clipNodesTuned(t, 60700, func(_, b *testNode) {
		withoutClipCapability(b)
	})
	ctx := ctxOf(t)

	if err := a.SetAutomaticClipboardUpdate(ctx, b.DeviceID(), false); err != nil {
		t.Fatalf("disable automatic updates: %v", err)
	}
	a.clipboard.Emit(textSnapshot("missed from older"))
	missedID := waitHistoryText(t, a, "missed from older")

	if err := a.SetAutomaticClipboardUpdate(ctx, b.DeviceID(), true); err != nil {
		t.Fatalf("enable automatic updates: %v", err)
	}
	a.clipboard.Emit(textSnapshot("live after enabling"))
	liveID := waitHistoryText(t, a, "live after enabling")
	waitClipboard(t, b.clipboard, "live after enabling")
	if _, err := b.History().Get(ctx, missedID); !errors.Is(err, history.ErrNotFound) {
		t.Fatalf("the older recipient received the disabled capture live: %v", err)
	}

	events := b.subscribe(t)
	resync(t, a, b)
	waitHistoryItem(t, b, missedID)
	waitHistoryItem(t, b, liveID)
	requireClipboardText(t, b.clipboard, "live after enabling")
	expectNoClipEvent(t, events, 300*time.Millisecond)
}

// TestNodesHistoryOnlySkipsConfirmationPrompt checks that a history-only item
// from a peer that requires confirmation is recorded without an apply prompt.
func TestNodesHistoryOnlySkipsConfirmationPrompt(t *testing.T) {
	a, b := clipNodes(t, 62900)
	events := b.subscribe(t)
	ctx := ctxOf(t)

	if _, err := b.Trust().SetRequireConfirmation(ctx, a.DeviceID(), trust.ScopeClipboard, true); err != nil {
		t.Fatalf("require confirmation: %v", err)
	}

	id := clipID(75)
	sendHistoryOnlyAnnounce(t, a, b, announcedItem(
		a.DeviceID(), id, 100, model.KindText, clip.DefaultTextTTL,
		[]model.Representation{inlineTextRep("held for history")},
	))
	waitHistoryItem(t, b, id)
	if _, ok := b.clipboard.LastWrite(); ok {
		t.Fatal("the item reached the clipboard")
	}
	expectNoClipEvent(t, events, 200*time.Millisecond)
}
