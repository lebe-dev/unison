package clip

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"lukechampine.com/blake3"

	"github.com/lebe-dev/unison/core/model"
)

// imageItem builds an image item as a peer would announce it.
func imageItem(data []byte) model.ClipItem {
	created := time.Date(2026, 11, 15, 11, 0, 0, 0, time.UTC)
	return model.ClipItem{
		ID:        model.ClipID{0x08},
		Origin:    testPeer,
		Seq:       4,
		CreatedAt: created,
		ExpiresAt: created.Add(DefaultImageTTL),
		Kind:      model.KindImage,
		Source:    model.SourceClipboard,
		Representations: []model.Representation{
			inlineRepresentation(MIMEImagePNG, string(data)),
		},
	}
}

// fileItem builds a file item as a peer would announce it. A non-inline file
// carries only its hash and size.
func fileItem(data []byte, inline bool) model.ClipItem {
	created := time.Date(2026, 11, 15, 11, 0, 0, 0, time.UTC)
	rep := model.Representation{
		MIME:     MIMEUnisonFile,
		FileName: "report.txt",
		Size:     uint64(len(data)),
		Hash:     blake3.Sum256(data),
		MTime:    created,
	}
	if inline {
		rep.Inline = append([]byte(nil), data...)
	}
	return model.ClipItem{
		ID:              model.ClipID{0x09},
		Origin:          testPeer,
		Seq:             5,
		CreatedAt:       created,
		ExpiresAt:       created.Add(DefaultFilesTTL),
		Kind:            model.KindFiles,
		Source:          model.SourceClipboard,
		Representations: []model.Representation{rep},
	}
}

// expectNoEvent fails when the recorder receives an event.
func expectNoEvent(t *testing.T, recorder *eventRecorder) {
	t.Helper()

	select {
	case event := <-recorder.events:
		t.Fatalf("unexpected %s event for %s", event.Kind, event.Item.ID)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestApplyHistoryOnlyRecordsTextAndImage(t *testing.T) {
	image := imageBytes(t, "png", 8, 8)
	tests := []struct {
		name string
		item model.ClipItem
		kind model.Kind
	}{
		{name: "text", item: textItem("kept in history", "<b>kept in history</b>"), kind: model.KindText},
		{name: "image", item: imageItem(image), kind: model.KindImage},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			events := newEventRecorder()
			f := newFixtureWith(t, func(opts *Options) {
				opts.Events = events
			})

			if err := f.pipe.ApplyDelivery(t.Context(), testPeer, test.item, DeliveryHistoryOnly); err != nil {
				t.Fatalf("handle item: %v", err)
			}
			if _, ok := f.board.LastWrite(); ok {
				t.Fatal("the clipboard was written")
			}
			last, ok := f.pipe.Last()
			if !ok || last.ID != test.item.ID || last.Kind != test.kind {
				t.Fatalf("the history holds %s %s, want %s %s", last.ID, last.Kind, test.item.ID, test.kind)
			}
			expectNoEvent(t, events)
		})
	}
}

func TestApplyHistoryOnlySuppressesConfirmAndMetadataEvents(t *testing.T) {
	tests := []struct {
		name    string
		outcome Outcome
	}{
		{name: "confirm", outcome: Outcome{Action: ActionConfirm}},
		{name: "metadata", outcome: Outcome{Action: ActionMetadata}},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			events := newEventRecorder()
			f := newFixtureWith(t, func(opts *Options) {
				opts.Events = events
				opts.Planner = fixedPlanner{outcome: test.outcome}
			})

			item := textItem("not prompted", "")
			if err := f.pipe.ApplyDelivery(t.Context(), testPeer, item, DeliveryHistoryOnly); err != nil {
				t.Fatalf("handle item: %v", err)
			}
			if _, ok := f.board.LastWrite(); ok {
				t.Fatal("the clipboard was written")
			}
			last, ok := f.pipe.Last()
			if !ok || last.ID != item.ID {
				t.Fatal("the item is not in the history")
			}
			expectNoEvent(t, events)
		})
	}
}

func TestApplyHistoryOnlyDoesNotDownloadFiles(t *testing.T) {
	tests := []struct {
		name   string
		inline bool
	}{
		{name: "inline", inline: true},
		{name: "stored payload", inline: false},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			events := newEventRecorder()
			downloads := t.TempDir()
			f := newFixtureWith(t, func(opts *Options) {
				opts.Events = events
				opts.DownloadsDir = downloads
				opts.Planner = fixedPlanner{outcome: Outcome{Action: ActionApply, Eager: true}}
				opts.Fetch = FetchFunc(func(context.Context, [32]byte, uint64) error {
					t.Fatal("the payload was fetched")
					return nil
				})
			})

			item := fileItem([]byte("small file"), test.inline)
			if err := f.pipe.ApplyDelivery(t.Context(), testPeer, item, DeliveryHistoryOnly); err != nil {
				t.Fatalf("handle item: %v", err)
			}
			if _, ok := f.board.LastWrite(); ok {
				t.Fatal("the clipboard was written")
			}
			last, ok := f.pipe.Last()
			if !ok || last.ID != item.ID || last.Kind != model.KindFiles {
				t.Fatal("the file item is not in the history")
			}
			entries, err := os.ReadDir(downloads)
			if err != nil {
				t.Fatalf("read downloads directory: %v", err)
			}
			if len(entries) != 0 {
				t.Fatalf("downloads directory holds %d entries", len(entries))
			}
			expectNoEvent(t, events)
		})
	}
}

func TestApplyHistoryOnlyManualCopyWritesClipboard(t *testing.T) {
	f := newFixture(t)

	item := textItem("copy me", "")
	if err := f.pipe.ApplyDelivery(t.Context(), testPeer, item, DeliveryHistoryOnly); err != nil {
		t.Fatalf("handle item: %v", err)
	}
	if _, ok := f.board.LastWrite(); ok {
		t.Fatal("the clipboard was written before the manual copy")
	}

	if err := f.pipe.ApplyHistory(t.Context(), item); err != nil {
		t.Fatalf("apply the history item: %v", err)
	}
	content, ok := f.board.LastWrite()
	if !ok {
		t.Fatal("the clipboard was not written")
	}
	if len(content.Representations) != 1 || string(content.Representations[0].Data) != "copy me" {
		t.Fatal("the clipboard does not hold the item")
	}
	if content.ItemID != item.ID.String() {
		t.Fatalf("clipboard names item %q, want %q", content.ItemID, item.ID.String())
	}
}

func TestApplyHistoryOnlyFollowsPause(t *testing.T) {
	f := newFixture(t)

	if err := f.pipe.Pause(t.Context(), time.Time{}); err != nil {
		t.Fatalf("pause: %v", err)
	}
	if err := f.pipe.ApplyDelivery(t.Context(), testPeer, textItem("held", ""), DeliveryHistoryOnly); err != nil {
		t.Fatalf("handle item: %v", err)
	}
	if _, ok := f.board.LastWrite(); ok {
		t.Fatal("the clipboard was written while paused")
	}
	if _, ok := f.pipe.Last(); ok {
		t.Fatal("the paused item reached the history")
	}
}

func TestApplyHistoryOnlyFollowsPolicyRejection(t *testing.T) {
	f := newFixtureWith(t, func(opts *Options) {
		opts.Policy = fixedPolicy{decision: DecisionSkip}
	})

	if err := f.pipe.ApplyDelivery(t.Context(), testPeer, textItem("rejected", ""), DeliveryHistoryOnly); err != nil {
		t.Fatalf("handle item: %v", err)
	}
	if _, ok := f.board.LastWrite(); ok {
		t.Fatal("the clipboard was written for a rejected item")
	}
	if _, ok := f.pipe.Last(); ok {
		t.Fatal("the rejected item reached the history")
	}
}

func TestApplyHistoryOnlyReportsPolicyError(t *testing.T) {
	want := errors.New("policy failed")
	f := newFixtureWith(t, func(opts *Options) {
		opts.Policy = fixedPolicy{err: want}
	})

	err := f.pipe.ApplyDelivery(t.Context(), testPeer, textItem("error", ""), DeliveryHistoryOnly)
	if !errors.Is(err, want) {
		t.Fatalf("got error %v, want %v", err, want)
	}
	if _, ok := f.pipe.Last(); ok {
		t.Fatal("the item reached the history after a policy error")
	}
}

func TestApplyDeliveryRejectsUnknownMode(t *testing.T) {
	f := newFixture(t)

	err := f.pipe.ApplyDelivery(t.Context(), testPeer, textItem("unknown", ""), Delivery(42))
	if err == nil {
		t.Fatal("an unknown delivery mode was accepted")
	}
	if _, ok := f.pipe.Last(); ok {
		t.Fatal("the item reached the history")
	}
}
