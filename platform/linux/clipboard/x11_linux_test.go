//go:build linux && !x11clipboardtest

package clipboard

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/jezek/xgb/xproto"
)

func TestNewX11NoDisplay(t *testing.T) {
	t.Setenv("DISPLAY", "")
	clipboard, err := NewX11(X11Options{})
	if !errors.Is(err, ErrNoDisplay) {
		t.Fatalf("NewX11 error = %v, want ErrNoDisplay", err)
	}
	if clipboard != nil {
		t.Fatalf("NewX11 returned %v, want nil", clipboard)
	}
}

func TestNewX11ExplicitDisplay(t *testing.T) {
	t.Setenv("DISPLAY", "")
	clipboard, err := NewX11(X11Options{Display: ":99"})
	if err != nil {
		t.Fatalf("NewX11: %v", err)
	}
	if clipboard.display != ":99" {
		t.Fatalf("display = %q, want %q", clipboard.display, ":99")
	}
}

// TestPropertyAdvance checks the offset advance of a chunked property read.
func TestPropertyAdvance(t *testing.T) {
	cases := []struct {
		name   string
		items  uint32
		format byte
		want   uint32
	}{
		{name: "bytes", items: 16384, format: 8, want: 4096},
		{name: "half words", items: 8192, format: 16, want: 4096},
		{name: "longs", items: 3, format: 32, want: 3},
		{name: "unknown format", items: 4, format: 0, want: 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := propertyAdvance(tc.items, tc.format); got != tc.want {
				t.Fatalf("propertyAdvance(%d, %d) = %d, want %d", tc.items, tc.format, got, tc.want)
			}
		})
	}
}

// TestExpireTransfers drops the transfers whose requestor stopped reading.
func TestExpireTransfers(t *testing.T) {
	abandoned := incrKey{requestor: 7, property: 9}
	live := incrKey{requestor: 1, property: 2}
	srv := &server{transfers: map[incrKey]*incrTransfer{
		abandoned: {data: []byte("value"), active: time.Now().Add(-2 * maxTransferTime)},
		live:      {data: []byte("value"), active: time.Now()},
	}}

	srv.expireTransfers()

	if _, ok := srv.transfers[abandoned]; ok {
		t.Fatal("the abandoned transfer is still held")
	}
	if _, ok := srv.transfers[live]; !ok {
		t.Fatal("the running transfer was dropped")
	}
}

// testAtoms returns atoms with every identifier set for protocol tests.
func testAtoms() atomSet {
	return atomSet{
		clipboard:        1,
		targets:          2,
		timestamp:        3,
		integer:          4,
		utf8String:       5,
		textPlain:        6,
		textPlainUTF8:    7,
		textHTML:         8,
		imagePNG:         9,
		uriList:          10,
		gnomeFiles:       11,
		stringAtom:       12,
		text:             13,
		multiple:         14,
		atomType:         15,
		marker:           16,
		passwordHint:     17,
		passwordHintMIME: 18,
	}
}

// TestX11ValueForTarget checks the type, format and payload of every target.
func TestX11ValueForTarget(t *testing.T) {
	atoms := testAtoms()
	srv := &server{conn: &x11Conn{atoms: atoms}}
	srv.conn.lastTi.Store(123)
	plain := []byte("café €")
	content := &payload{
		plain:  plain,
		html:   []byte("<b>hi</b>"),
		png:    []byte("png"),
		files:  []string{"/tmp/a.txt"},
		itemID: "item-1",
	}

	cases := []struct {
		name     string
		target   atom
		wantType atom
		wantFmt  byte
		wantData []byte
	}{
		{name: "timestamp", target: atom(atoms.timestamp), wantType: atom(atoms.integer), wantFmt: 32, wantData: encodeUint32(123)},
		{name: "utf8", target: atom(atoms.utf8String), wantType: atom(atoms.utf8String), wantFmt: 8, wantData: plain},
		{name: "charset", target: atom(atoms.textPlainUTF8), wantType: atom(atoms.textPlainUTF8), wantFmt: 8, wantData: plain},
		{name: "plain", target: atom(atoms.textPlain), wantType: atom(atoms.textPlain), wantFmt: 8, wantData: plain},
		{name: "string latin1", target: atom(atoms.stringAtom), wantType: atom(atoms.stringAtom), wantFmt: 8, wantData: encodeLatin1(plain)},
		{name: "text legacy", target: atom(atoms.text), wantType: atom(atoms.stringAtom), wantFmt: 8, wantData: encodeLatin1(plain)},
		{name: "html", target: atom(atoms.textHTML), wantType: atom(atoms.textHTML), wantFmt: 8, wantData: content.html},
		{name: "png", target: atom(atoms.imagePNG), wantType: atom(atoms.imagePNG), wantFmt: 8, wantData: content.png},
		{name: "gnome files", target: atom(atoms.gnomeFiles), wantType: atom(atoms.gnomeFiles), wantFmt: 8, wantData: encodeGNOMECopiedFiles(content.files)},
		{name: "uri list", target: atom(atoms.uriList), wantType: atom(atoms.uriList), wantFmt: 8, wantData: encodeURIList(content.files)},
		{name: "marker", target: atom(atoms.marker), wantType: atom(atoms.marker), wantFmt: 8, wantData: []byte("item-1")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			typ, format, data, ok := srv.valueFor(content, tc.target)
			if !ok {
				t.Fatal("target is missing")
			}
			if typ != tc.wantType || format != tc.wantFmt || !reflect.DeepEqual(data, tc.wantData) {
				t.Fatalf("valueFor = %#x, %d, %q; want %#x, %d, %q", typ, format, data, tc.wantType, tc.wantFmt, tc.wantData)
			}
		})
	}

	typ, format, data, ok := srv.valueFor(content, atom(atoms.targets))
	if !ok || typ != atom(atoms.atomType) || format != 32 {
		t.Fatalf("targets = %#x, %d, %v", typ, format, ok)
	}
	if got := parseAtomList(data); !reflect.DeepEqual(got, srv.advertisedTargets(content)) {
		t.Fatalf("targets list = %v, want %v", got, srv.advertisedTargets(content))
	}
	if _, _, _, ok := srv.valueFor(content, 999); ok {
		t.Fatal("an unknown target has a value")
	}

	empty := &payload{}
	for _, target := range []atom{atom(atoms.utf8String), atom(atoms.stringAtom), atom(atoms.textHTML), atom(atoms.imagePNG), atom(atoms.uriList), atom(atoms.gnomeFiles)} {
		if _, _, _, ok := srv.valueFor(empty, target); ok {
			t.Fatalf("target %d has a value for empty content", target)
		}
	}
}

// TestX11AdvertisedTargets lists only the targets of the content that exists.
func TestX11AdvertisedTargets(t *testing.T) {
	atoms := testAtoms()
	srv := &server{conn: &x11Conn{atoms: atoms}}
	wantBase := []atom{
		atom(atoms.targets),
		atom(atoms.timestamp),
		atom(atoms.multiple),
		atom(atoms.marker),
	}
	if got := srv.advertisedTargets(&payload{itemID: "item-1"}); !reflect.DeepEqual(got, wantBase) {
		t.Fatalf("empty targets = %v, want %v", got, wantBase)
	}
	full := srv.advertisedTargets(&payload{
		plain: []byte("text"),
		html:  []byte("<b>text</b>"),
		png:   []byte("png"),
		files: []string{"/tmp/a.txt"},
	})
	wantFull := append(append([]atom(nil), wantBase...),
		atom(atoms.utf8String), atom(atoms.textPlainUTF8), atom(atoms.textPlain),
		atom(atoms.stringAtom), atom(atoms.text), atom(atoms.textHTML),
		atom(atoms.imagePNG), atom(atoms.gnomeFiles), atom(atoms.uriList),
	)
	if !reflect.DeepEqual(full, wantFull) {
		t.Fatalf("full targets = %v, want %v", full, wantFull)
	}
}

// TestX11ParseFileList picks the parser of the target.
func TestX11ParseFileList(t *testing.T) {
	dir := t.TempDir()
	path := touch(t, dir, "a.txt")
	uri := pathToURI(path)
	gnome := append([]byte("copy\n"), []byte(uri+"\n")...)
	if got := parseFileList(MIMEGNOMECopiedFiles, gnome); !reflect.DeepEqual(got, []string{path}) {
		t.Fatalf("gnome list = %v", got)
	}
	if got := parseFileList(MIMEURIList, []byte(uri+"\n")); !reflect.DeepEqual(got, []string{path}) {
		t.Fatalf("uri list = %v", got)
	}
	if got := parseFileList(MIMETextPlain, []byte(uri)); got != nil {
		t.Fatalf("plain target returned %v", got)
	}
}

// TestX11ConsumedTimestamps checks the property delete timestamps of an INCR
// transfer, including the wrap of the server clock.
func TestX11ConsumedTimestamps(t *testing.T) {
	srv := &server{}
	key := incrKey{requestor: 7, property: 9}
	if srv.consumed(key, xprotoEventTime(10), 0) {
		t.Fatal("a transfer without a write was consumed")
	}
	if srv.consumed(key, xprotoEventTime(9), 10) {
		t.Fatal("a delete older than the write was consumed")
	}
	if !srv.consumed(key, xprotoEventTime(11), 10) {
		t.Fatal("a delete newer than the write was not consumed")
	}
	if !srv.consumed(key, xprotoEventTime(0), ^uint32(0)-1) {
		t.Fatal("a delete after the clock wrapped was not consumed")
	}
	if srv.consumed(key, xprotoEventTime(0), 0x80000000) {
		t.Fatal("a delete before the clock wrap was consumed")
	}
}

// TestX11DataLen checks the item count of a property value.
func TestX11DataLen(t *testing.T) {
	if got := dataLen(make([]byte, 8), 32); got != 2 {
		t.Fatalf("dataLen of 32 bit values = %d, want 2", got)
	}
	if got := dataLen(make([]byte, 8), 8); got != 8 {
		t.Fatalf("dataLen of 8 bit values = %d, want 8", got)
	}
}

// TestX11Lookup checks the atom lookup of a protocol name.
func TestX11Lookup(t *testing.T) {
	conn := &x11Conn{names: map[atom]string{5: atomUTF8String}}
	if got := conn.lookup(atomUTF8String); got != 5 {
		t.Fatalf("lookup = %d, want 5", got)
	}
	if got := conn.lookup("TARGETS"); got != 0 {
		t.Fatalf("lookup of an unknown target = %d, want 0", got)
	}
}

// xprotoEventTime builds the time field of a property event.
func xprotoEventTime(value uint32) xproto.PropertyNotifyEvent {
	return xproto.PropertyNotifyEvent{Time: xproto.Timestamp(value)}
}
