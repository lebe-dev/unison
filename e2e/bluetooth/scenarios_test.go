package bte2e

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"image"
	"image/color"
	"image/png"
	mathrand "math/rand/v2"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lebe-dev/unison/core/clip"
	"github.com/lebe-dev/unison/core/history"
	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/node"
	"github.com/lebe-dev/unison/core/policy"
	"github.com/lebe-dev/unison/core/share"
)

// startRelayPair starts two paired devices with a radio and relay access. The
// local network carries nothing, so they meet over the relay.
func startRelayPair(t *testing.T, env *environment, base int) (*device, *device) {
	t.Helper()

	a := env.addNode(t, base, true)
	b := env.addNode(t, base+4, true)
	start(t, a, b)
	pair(t, a, b)
	waitPath(t, a, b.DeviceID(), model.PathLAN)
	waitPath(t, b, a.DeviceID(), model.PathLAN)

	setRelay(t, env.relayURL, a, b)
	blockLocalNetwork(t, a, b)
	waitPath(t, a, b.DeviceID(), model.PathRelay)
	waitPath(t, b, a.DeviceID(), model.PathRelay)
	enableBluetooth(t, a, b)
	return a, b
}

// waitPairingCandidate waits until the device discovers a Bluetooth candidate.
func waitPairingCandidate(t *testing.T, d *device) node.PairingCandidate {
	t.Helper()

	deadline := time.Now().Add(waitTimeout)
	for time.Now().Before(deadline) {
		for _, candidate := range d.PairingCandidates() {
			if candidate.Endpoint.Kind == node.EndpointBluetooth {
				return candidate
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s did not discover a Bluetooth pairing candidate within %v: %+v",
		d.Name(), waitTimeout, d.PairingCandidates())
	return node.PairingCandidate{}
}

// TestPairingAndClipboardOverBluetooth pairs two devices over the fake radio
// while the local network is gone and moves clipboard text over the session.
func TestPairingAndClipboardOverBluetooth(t *testing.T) {
	env := newEnvironment(t, false)
	a := env.addNode(t, 27100, false)
	b := env.addNode(t, 27104, false)
	start(t, a, b)
	enableBluetooth(t, a, b)

	subA := a.Subscribe()
	defer subA.Close()
	subB := b.Subscribe()
	defer subB.Close()

	if err := a.OpenPairing(model.RolePersonal); err != nil {
		t.Fatalf("open pairing on %s: %v", a.Name(), err)
	}
	defer func() { _ = a.ClosePairing() }()
	if err := b.OpenPairing(model.RolePersonal); err != nil {
		t.Fatalf("open pairing on %s: %v", b.Name(), err)
	}
	defer func() { _ = b.ClosePairing() }()

	// Only the Bluetooth bearer stays: the local network drops every datagram,
	// including the pairing listeners that were just bound.
	blockLocalNetwork(t, a, b)

	candidate := waitPairingCandidate(t, a)
	if candidate.Addr == "" {
		t.Fatal("the Bluetooth pairing candidate has no address")
	}
	if path := candidate.Endpoint.Path(); path != model.PathBluetooth {
		t.Fatalf("candidate path = %s, want bluetooth", path)
	}
	if err := a.StartPairing(candidate.Addr); err != nil {
		t.Fatalf("start pairing on %s: %v", a.Name(), err)
	}

	requestA := waitEvent(t, subA, node.EventPairingRequest)
	requestB := waitEvent(t, subB, node.EventPairingRequest)
	if requestA.Peer != b.DeviceID() || requestB.Peer != a.DeviceID() {
		t.Fatalf("the devices paired with the wrong peers: %s and %s", requestA.Peer, requestB.Peer)
	}
	if requestA.SAS.String() != requestB.SAS.String() || requestA.SAS.IsZero() {
		t.Fatalf("the devices show different codes: %q and %q", requestA.SAS, requestB.SAS)
	}

	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	if err := a.ConfirmPairing(ctx, requestA.Peer); err != nil {
		t.Fatalf("confirm pairing on %s: %v", a.Name(), err)
	}
	if err := b.ConfirmPairing(ctx, requestB.Peer); err != nil {
		t.Fatalf("confirm pairing on %s: %v", b.Name(), err)
	}
	waitEvent(t, subA, node.EventPairingPaired)
	waitEvent(t, subB, node.EventPairingPaired)

	eventsA := recordEvents(t, a)
	eventsB := recordEvents(t, b)

	const text = "clipboard text over the fake radio"
	submitText(t, a, text)
	waitClipboard(t, b, text)
	waitPath(t, a, b.DeviceID(), model.PathBluetooth)
	waitPath(t, b, a.DeviceID(), model.PathBluetooth)
	settle(t, a, b)
	if err := eventsA.checkOneOnline(b.DeviceID(), model.PathBluetooth); err != nil {
		t.Fatalf("%s: %v", a.Name(), err)
	}
	if err := eventsB.checkOneOnline(a.DeviceID(), model.PathBluetooth); err != nil {
		t.Fatalf("%s: %v", b.Name(), err)
	}

	const second = "second text over the session"
	submitText(t, a, second)
	waitClipboard(t, b, second)
}

// TestHistoryBlobStaysOffBluetooth records an image while only Bluetooth is
// available. The payload never reaches the peer.
func TestHistoryBlobStaysOffBluetooth(t *testing.T) {
	env := newEnvironment(t, false)
	a := env.addNode(t, 27200, false)
	b := env.addNode(t, 27204, false)
	start(t, a, b)
	pair(t, a, b)
	waitPath(t, a, b.DeviceID(), model.PathLAN)
	waitPath(t, b, a.DeviceID(), model.PathLAN)
	enableBluetooth(t, a, b)

	blockLocalNetwork(t, a, b)
	waitOffline(t, a, b.DeviceID())
	waitOffline(t, b, a.DeviceID())
	submitText(t, a, "text moves the session to bluetooth")
	waitPath(t, a, b.DeviceID(), model.PathBluetooth)
	waitPath(t, b, a.DeviceID(), model.PathBluetooth)
	settle(t, a, b)

	data := noisyPNG(t, 512, 384, 1)
	if len(data) <= clip.MaxInlineText {
		t.Fatalf("the test image is %d bytes, want more than %d", len(data), clip.MaxInlineText)
	}
	submitImage(t, a, clip.MIMEImagePNG, data)

	item := waitHistoryKind(t, b, model.KindImage)
	if item.Complete {
		t.Fatal("the peer stored an image payload while only Bluetooth was available")
	}
	if peers := b.BlobPeers(); len(peers) != 0 {
		t.Fatalf("the peer offers %d blob peers over Bluetooth", len(peers))
	}
	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	if _, _, err := b.History().Fetch(ctx, item.ID, ""); !errors.Is(err, history.ErrNoSource) {
		t.Fatalf("history fetch over Bluetooth = %v, want %v", err, history.ErrNoSource)
	}
}

// TestHistoryBlobArrivesOverRelay records an image over Bluetooth, moves the
// session to the relay and verifies the downloaded payload byte for byte.
func TestHistoryBlobArrivesOverRelay(t *testing.T) {
	env := newEnvironment(t, true)
	a, b := startRelayPair(t, env, 27300)
	eventsA := recordEvents(t, a)
	eventsB := recordEvents(t, b)

	submitText(t, a, "text moves the session to bluetooth")
	waitPath(t, a, b.DeviceID(), model.PathBluetooth)
	waitPath(t, b, a.DeviceID(), model.PathBluetooth)
	settle(t, a, b)
	if err := eventsA.checkOneOnline(b.DeviceID(), model.PathBluetooth); err != nil {
		t.Fatalf("%s: %v", a.Name(), err)
	}
	if err := eventsB.checkOneOnline(a.DeviceID(), model.PathBluetooth); err != nil {
		t.Fatalf("%s: %v", b.Name(), err)
	}

	eventsA.reset()
	eventsB.reset()
	data := noisyPNG(t, 512, 384, 2)
	submitImage(t, a, clip.MIMEImagePNG, data)

	// An image cannot travel over Bluetooth, so the session returns to the
	// relay on both devices.
	waitPath(t, a, b.DeviceID(), model.PathRelay)
	waitPath(t, b, a.DeviceID(), model.PathRelay)
	settle(t, a, b)
	if err := eventsA.checkOneOnline(b.DeviceID(), model.PathRelay); err != nil {
		t.Fatalf("%s: %v", a.Name(), err)
	}
	if err := eventsB.checkOneOnline(a.DeviceID(), model.PathRelay); err != nil {
		t.Fatalf("%s: %v", b.Name(), err)
	}

	item := waitHistoryKind(t, b, model.KindImage)
	if len(item.Representations) == 0 {
		t.Fatal("the recorded image carries no representation")
	}
	hash := item.Representations[0].Hash
	if hash == ([32]byte{}) {
		t.Fatal("the recorded image carries no payload hash")
	}

	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	fetched, _, err := b.History().Fetch(ctx, item.ID, "")
	if err != nil {
		t.Fatalf("fetch the history payload over the relay: %v", err)
	}
	if !fetched.Complete {
		t.Fatal("the fetched history item is still incomplete")
	}
	reader, err := b.Blobs().Open(ctx, hash)
	if err != nil {
		t.Fatalf("open the fetched payload: %v", err)
	}
	defer func() { _ = reader.Close() }()

	got := make([]byte, reader.Size())
	if _, err := reader.ReadAt(got, 0); err != nil {
		t.Fatalf("read the fetched payload: %v", err)
	}
	if err := checkPayload(data, injectedFault(t).corrupt(got), hash); err != nil {
		t.Fatal(err)
	}
}

// TestShareCancelAndReconnect refuses a file over Bluetooth, cancels a relay
// transfer, keeps a pending offer across a radio cycle and moves text back to
// Bluetooth afterwards.
func TestShareCancelAndReconnect(t *testing.T) {
	env := newEnvironment(t, true)
	a, b := startRelayPair(t, env, 27400)
	allowLargeShares(b)

	submitText(t, a, "text moves the session to bluetooth")
	waitPath(t, a, b.DeviceID(), model.PathBluetooth)
	waitPath(t, b, a.DeviceID(), model.PathBluetooth)
	settle(t, a, b)

	ctx, cancel := context.WithTimeout(context.Background(), 2*waitTimeout)
	defer cancel()

	small, _ := writeFile(t, "note.bin", 1<<10)
	_, err := a.Share().SendPaths(ctx, []string{small}, []model.DeviceID{b.DeviceID()})
	var refusal policy.BluetoothKindError
	if !errors.As(err, &refusal) {
		t.Fatalf("send over bluetooth = %v, want a Bluetooth refusal", err)
	}
	if refusal.Kind != model.KindFiles {
		t.Fatalf("refused kind = %s, want files", refusal.Kind)
	}
	if transfers := a.Share().Transfers(); len(transfers) != 0 {
		t.Fatalf("%d transfers were offered over bluetooth", len(transfers))
	}

	// An image moves both devices to the relay, where files may travel.
	submitImage(t, a, clip.MIMEImagePNG, noisyPNG(t, 64, 48, 3))
	waitPath(t, a, b.DeviceID(), model.PathRelay)
	waitPath(t, b, a.DeviceID(), model.PathRelay)
	settle(t, a, b)

	large, _ := writeFile(t, "video.bin", 64<<20)
	ids, err := a.Share().SendPaths(ctx, []string{large}, []model.DeviceID{b.DeviceID()})
	if err != nil {
		t.Fatalf("send the large file: %v", err)
	}
	incoming := waitIncoming(t, b, a.DeviceID(), share.StatePending)
	if err := b.Share().Accept(ctx, incoming.ID); err != nil {
		t.Fatalf("accept the large file: %v", err)
	}
	incoming = waitIncoming(t, b, a.DeviceID(), share.StateTransferring)
	if err := b.Share().Cancel(ctx, incoming.ID); err != nil {
		t.Fatalf("cancel the large file: %v", err)
	}
	waitTransferState(t, b, incoming.ID, share.StateCanceled)
	waitTransferState(t, a, ids[0], share.StateCanceled)
	if names := downloadNames(t, b); len(names) != 0 {
		t.Fatalf("a canceled transfer wrote %v", names)
	}

	// A pending offer survives a radio cycle and then downloads over the relay.
	path, data := writeFile(t, "report.bin", 256<<10)
	ids, err = a.Share().SendPaths(ctx, []string{path}, []model.DeviceID{b.DeviceID()})
	if err != nil {
		t.Fatalf("send the small file: %v", err)
	}
	pending := waitIncoming(t, b, a.DeviceID(), share.StatePending)

	a.adapter.SetAdapter(false)
	a.adapter.SetAdapter(true)
	waitBluetoothRunning(t, a)
	waitPath(t, a, b.DeviceID(), model.PathRelay)
	waitPath(t, b, a.DeviceID(), model.PathRelay)

	if err := b.Share().Accept(ctx, pending.ID); err != nil {
		t.Fatalf("accept the pending file: %v", err)
	}
	done := waitTransferState(t, b, pending.ID, share.StateDone)
	waitTransferState(t, a, ids[0], share.StateDone)
	if len(done.Paths) != 1 {
		t.Fatalf("the transfer saved %d files, want one", len(done.Paths))
	}
	saved, err := os.ReadFile(done.Paths[0])
	if err != nil {
		t.Fatalf("read the saved file: %v", err)
	}
	if !bytes.Equal(saved, data) {
		t.Fatalf("the saved file differs from the source: %d bytes, want %d", len(saved), len(data))
	}

	// Text prefers Bluetooth again after the radio came back.
	submitText(t, a, "text after the radio cycle")
	waitPath(t, a, b.DeviceID(), model.PathBluetooth)
	waitPath(t, b, a.DeviceID(), model.PathBluetooth)
	waitClipboard(t, b, "text after the radio cycle")
}

// TestPathMigration moves a text session from the relay to Bluetooth and back
// to the local network, with one online event per step.
func TestPathMigration(t *testing.T) {
	env := newEnvironment(t, true)
	a, b := startRelayPair(t, env, 27500)
	aEvents := recordEvents(t, a)
	bEvents := recordEvents(t, b)

	submitText(t, a, "text moves the relay session to bluetooth")
	waitPath(t, a, b.DeviceID(), model.PathBluetooth)
	waitPath(t, b, a.DeviceID(), model.PathBluetooth)
	settle(t, a, b)
	if err := aEvents.checkOneOnline(b.DeviceID(), model.PathBluetooth); err != nil {
		t.Fatalf("%s: %v", a.Name(), err)
	}
	if err := bEvents.checkOneOnline(a.DeviceID(), model.PathBluetooth); err != nil {
		t.Fatalf("%s: %v", b.Name(), err)
	}
	waitClipboard(t, b, "text moves the relay session to bluetooth")

	aEvents.reset()
	bEvents.reset()
	a.sockets.reconnect()
	b.sockets.reconnect()
	waitPath(t, a, b.DeviceID(), model.PathLAN)
	waitPath(t, b, a.DeviceID(), model.PathLAN)
	settle(t, a, b)
	if err := aEvents.checkOneOnline(b.DeviceID(), model.PathLAN); err != nil {
		t.Fatalf("%s: %v", a.Name(), err)
	}
	if err := bEvents.checkOneOnline(a.DeviceID(), model.PathLAN); err != nil {
		t.Fatalf("%s: %v", b.Name(), err)
	}

	const text = "text over the local network"
	submitText(t, a, text)
	waitClipboard(t, b, text)
	waitPath(t, a, b.DeviceID(), model.PathLAN)
	waitPath(t, b, a.DeviceID(), model.PathLAN)
}

// allowLargeShares lifts the size limit of files that arrive over an unmetered
// network.
func allowLargeShares(d *device) {
	config := d.Policy().Config()
	config.Unmetered.Files.MaxSize = 1 << 30
	d.Policy().SetConfig(config)
}

// waitIncoming waits for the incoming transfer of the peer in the state.
func waitIncoming(t *testing.T, d *device, peer model.DeviceID, state share.State) share.Transfer {
	t.Helper()

	deadline := time.Now().Add(waitTimeout)
	for time.Now().Before(deadline) {
		for _, record := range d.Share().Transfers() {
			if record.Direction != share.DirectionIncoming || record.Peer != peer {
				continue
			}
			if record.State == state {
				return record
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no incoming transfer of %s in state %s within %v (transfers %+v)",
		d.Name(), state, waitTimeout, d.Share().Transfers())
	return share.Transfer{}
}

// waitTransferState waits for a transfer of the device to reach the state.
func waitTransferState(t *testing.T, d *device, id string, state share.State) share.Transfer {
	t.Helper()

	deadline := time.Now().Add(waitTimeout)
	var last share.Transfer
	for time.Now().Before(deadline) {
		record, err := d.Share().Transfer(id)
		if err == nil {
			last = record
			if record.State == state {
				return record
			}
			if terminal(record.State) {
				t.Fatalf("transfer %s of %s is %s (%s), want %s", id, d.Name(), record.State, record.Err, state)
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("transfer %s of %s is %s, want %s within %v", id, d.Name(), last.State, state, waitTimeout)
	return share.Transfer{}
}

// terminal reports a state that a transfer does not leave.
func terminal(state share.State) bool {
	switch state {
	case share.StateDone, share.StateDeclined, share.StateCanceled, share.StateFailed:
		return true
	default:
		return false
	}
}

// downloadNames returns the files in the downloads directory of the device.
func downloadNames(t *testing.T, d *device) []string {
	t.Helper()

	entries, err := os.ReadDir(d.downloads)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatalf("read the downloads directory of %s: %v", d.Name(), err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

// waitHistoryKind waits for the newest history item of the kind.
func waitHistoryKind(t *testing.T, d *device, kind model.Kind) history.Item {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	deadline := time.Now().Add(waitTimeout)
	for time.Now().Before(deadline) {
		items, err := d.History().List(ctx, history.ListFilter{Kind: kind, Limit: history.MaxListLimit})
		if err != nil {
			t.Fatalf("list the history of %s: %v", d.Name(), err)
		}
		if len(items) > 0 {
			return items[0]
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the history of %s holds no %s item within %v", d.Name(), kind, waitTimeout)
	return history.Item{}
}

// writeFile writes a file of the size with random content and returns its path
// and content.
func writeFile(t *testing.T, name string, size int64) (string, []byte) {
	t.Helper()

	data := make([]byte, size)
	if _, err := rand.Read(data); err != nil {
		t.Fatalf("read random bytes: %v", err)
	}
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	return path, data
}

// noisyPNG returns a PNG of the size with deterministic noise, so the payload
// never fits into the inline clipboard limit.
func noisyPNG(t *testing.T, width, height int, seed uint64) []byte {
	t.Helper()

	rng := mathrand.New(mathrand.NewPCG(seed, 0x756e69736f6e))
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	for y := range height {
		for x := range width {
			img.SetRGBA(x, y, color.RGBA{
				R: uint8(rng.UintN(256)),
				G: uint8(rng.UintN(256)),
				B: uint8(rng.UintN(256)),
				A: 0xff,
			})
		}
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode the test image: %v", err)
	}
	return buf.Bytes()
}
