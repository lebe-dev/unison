//go:build windows

package clipboard

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"testing"
	"unsafe"

	"github.com/lebe-dev/unison/core/ports"
)

// The Win32 structures are mirrored by hand, so their layout is checked against
// the documented sizes.
func TestStructLayout(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("the adapter targets 64 bit Windows")
	}
	if got, want := unsafe.Sizeof(msg{}), uintptr(48); got != want {
		t.Fatalf("msg is %d bytes, Win32 MSG is %d", got, want)
	}
	if got, want := unsafe.Sizeof(wndClassEx{}), uintptr(80); got != want {
		t.Fatalf("wndClassEx is %d bytes, Win32 WNDCLASSEXW is %d", got, want)
	}
}

func TestRegisteredFormats(t *testing.T) {
	ids := registeredFormats()
	tests := map[string]uint32{
		formatPNG:     ids.png,
		formatHTML:    ids.html,
		MarkerFormat:  ids.origin,
		formatExclude: ids.exclude,
		formatHistory: ids.history,
		formatCloud:   ids.cloud,
	}
	seen := make(map[uint32]string, len(tests))
	for name, id := range tests {
		if id == 0 {
			t.Fatalf("format %q was not registered", name)
		}
		if other, ok := seen[id]; ok {
			t.Fatalf("formats %q and %q share the identifier %d", name, other, id)
		}
		seen[id] = name
	}
}

func TestWriteRejectsCanceledContext(t *testing.T) {
	c, err := New(Options{})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	content := ports.Content{Representations: []ports.Representation{{MIME: MIMETextPlain, Data: []byte("hello")}}}
	if err := c.Write(ctx, content); !errors.Is(err, context.Canceled) {
		t.Fatalf("Write error = %v, want context.Canceled", err)
	}
	if err := c.WriteExcluded(ctx, content); !errors.Is(err, context.Canceled) {
		t.Fatalf("WriteExcluded error = %v, want context.Canceled", err)
	}
}

func TestPrepareImage(t *testing.T) {
	source := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	source.SetNRGBA(0, 0, color.NRGBA{R: 0xFF, A: 0xFF})
	source.SetNRGBA(1, 0, color.NRGBA{B: 0xFF, A: 0xFF})
	encoded, err := encodePNG(source)
	if err != nil {
		t.Fatalf("encodePNG: %v", err)
	}

	prepared, err := prepare(ports.Content{Representations: []ports.Representation{
		{MIME: MIMEImagePNG, Data: encoded},
	}})
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if !bytes.Equal(prepared.png, encoded) {
		t.Fatal("prepare did not keep the PNG payload")
	}
	decoded, err := decodeDIB(prepared.dib)
	if err != nil {
		t.Fatalf("decodeDIB: %v", err)
	}
	if got := decoded.Bounds(); got != image.Rect(0, 0, 2, 1) {
		t.Fatalf("bitmap bounds = %v, want 2x1", got)
	}
	if got := decoded.NRGBAAt(0, 0); got != (color.NRGBA{R: 0xFF, A: 0xFF}) {
		t.Fatalf("first bitmap pixel = %+v, want red", got)
	}
}

func TestPrepareRejectsBrokenImage(t *testing.T) {
	_, err := prepare(ports.Content{Representations: []ports.Representation{
		{MIME: MIMEImagePNG, Data: []byte("not a png")},
	}})
	if !errors.Is(err, ErrUnsupportedContent) {
		t.Fatalf("prepare error = %v, want ErrUnsupportedContent", err)
	}
}

func TestPrepareFiles(t *testing.T) {
	prepared, err := prepare(ports.Content{Representations: []ports.Representation{
		{MIME: "application/x-unison-file", FilePath: `C:\Users\a\report.pdf`},
	}})
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	paths, err := decodeDropFiles(prepared.dropFiles)
	if err != nil {
		t.Fatalf("decodeDropFiles: %v", err)
	}
	if len(paths) != 1 || paths[0] != `C:\Users\a\report.pdf` {
		t.Fatalf("prepared paths = %v", paths)
	}
}

func TestRawSnapshotScreenshotRequiresValidImage(t *testing.T) {
	snap, ok := (rawSnapshot{
		text:       encodeText([]byte("hello")),
		image:      []byte("not a png"),
		screenshot: true,
	}).content()
	if !ok {
		t.Fatal("expected text snapshot")
	}
	if snap.Content.Screenshot {
		t.Fatal("broken image must not mark a text snapshot as a screenshot")
	}
}

func TestRawSnapshotSensitiveDropsPayload(t *testing.T) {
	snap, ok := (rawSnapshot{
		ownedByUs: true,
		sensitive: true,
		text:      encodeText([]byte("secret")),
		files:     encodeDropFilesForTest(t, `C:\secret.txt`),
	}).content()
	if !ok {
		t.Fatal("sensitive snapshot was reported as empty")
	}
	if !snap.Sensitive || !snap.OwnedByUs {
		t.Fatalf("snapshot flags = sensitive %t owned %t, want true and true", snap.Sensitive, snap.OwnedByUs)
	}
	if len(snap.Content.Representations) != 0 || snap.Content.Screenshot {
		t.Fatalf("sensitive snapshot kept content: %+v", snap.Content)
	}
}

func TestRawSnapshotEmptyContent(t *testing.T) {
	if _, ok := (rawSnapshot{}).content(); ok {
		t.Fatal("empty clipboard content produced a snapshot")
	}
	if _, ok := (rawSnapshot{files: []byte("broken")}).content(); ok {
		t.Fatal("malformed file list produced a snapshot")
	}
}

func TestRawSnapshotContentRepresentations(t *testing.T) {
	html, err := buildCFHTML([]byte("<b>hi</b>"))
	if err != nil {
		t.Fatalf("buildCFHTML: %v", err)
	}
	validPNG, err := encodePNG(image.NewNRGBA(image.Rect(0, 0, 1, 1)))
	if err != nil {
		t.Fatalf("encodePNG: %v", err)
	}
	dib, err := encodeDIB(image.NewNRGBA(image.Rect(0, 0, 1, 1)))
	if err != nil {
		t.Fatalf("encodeDIB: %v", err)
	}
	files := encodeDropFilesForTest(t, `C:\a.txt`, `C:\b.txt`)

	tests := []struct {
		name      string
		raw       rawSnapshot
		wantOK    bool
		wantMIMEs []string
		wantShot  bool
		wantOwned bool
	}{
		{
			name: "text and html",
			raw: rawSnapshot{
				ownedByUs: true,
				text:      encodeText([]byte("hello")),
				html:      html,
			},
			wantOK:    true,
			wantMIMEs: []string{MIMETextPlain, MIMETextHTML},
			wantOwned: true,
		},
		{
			name:      "png",
			raw:       rawSnapshot{image: validPNG, screenshot: true},
			wantOK:    true,
			wantMIMEs: []string{MIMEImagePNG},
			wantShot:  true,
		},
		{
			name:      "bitmap converts to png",
			raw:       rawSnapshot{image: dib, bitmap: true},
			wantOK:    true,
			wantMIMEs: []string{MIMEImagePNG},
		},
		{
			name:      "broken png is ignored",
			raw:       rawSnapshot{image: []byte("not a png"), screenshot: true},
			wantOK:    false,
			wantMIMEs: nil,
		},
		{
			name:      "files",
			raw:       rawSnapshot{files: files},
			wantOK:    true,
			wantMIMEs: []string{MIMEUnisonFile, MIMEUnisonFile},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			snap, ok := test.raw.content()
			if ok != test.wantOK {
				t.Fatalf("content ok = %t, want %t", ok, test.wantOK)
			}
			if !test.wantOK {
				return
			}
			if snap.Content.Screenshot != test.wantShot {
				t.Fatalf("screenshot = %t, want %t", snap.Content.Screenshot, test.wantShot)
			}
			if snap.OwnedByUs != test.wantOwned {
				t.Fatalf("owned = %t, want %t", snap.OwnedByUs, test.wantOwned)
			}
			if len(snap.Content.Representations) != len(test.wantMIMEs) {
				t.Fatalf("representations = %d, want %d", len(snap.Content.Representations), len(test.wantMIMEs))
			}
			for i, mime := range test.wantMIMEs {
				if snap.Content.Representations[i].MIME != mime {
					t.Fatalf("representation %d = %s, want %s", i, snap.Content.Representations[i].MIME, mime)
				}
			}
		})
	}
}

func encodeDropFilesForTest(t *testing.T, paths ...string) []byte {
	t.Helper()
	payload, err := encodeDropFiles(paths)
	if err != nil {
		t.Fatalf("encodeDropFiles: %v", err)
	}
	return payload
}
