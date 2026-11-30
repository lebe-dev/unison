package fake_test

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/core/ports/fake"
)

// session is one radio with two started adapters.
type session struct {
	radio *fake.Radio
	from  *fake.Bluetooth
	to    *fake.Bluetooth
	ctx   context.Context
}

func newSession(t *testing.T, profile fake.Profile) *session {
	t.Helper()
	radio := fake.NewRadio()
	if err := radio.SetProfile(profile); err != nil {
		t.Fatalf("set profile: %v", err)
	}
	from := radio.Adapter()
	to := radio.Adapter()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	t.Cleanup(func() { _ = radio.Close() })

	if err := to.Start(ctx, ports.BluetoothConfig{Metadata: []byte{0x01, 0x02}, Advertise: true}); err != nil {
		t.Fatalf("start advertising adapter: %v", err)
	}
	if err := from.Start(ctx, ports.BluetoothConfig{Advertise: false}); err != nil {
		t.Fatalf("start scanning adapter: %v", err)
	}
	return &session{radio: radio, from: from, to: to, ctx: ctx}
}

// pair connects the two adapters and returns both ends of the link.
func (s *session) pair(t *testing.T) (*fake.BluetoothLink, *fake.BluetoothLink) {
	t.Helper()
	candidates, err := s.from.Scan(s.ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	var candidate ports.BluetoothCandidate
	select {
	case candidate = <-candidates:
	case <-time.After(2 * time.Second):
		t.Fatal("no candidate within the timeout")
	}
	if candidate.ID != s.to.ID() {
		t.Fatalf("candidate ID = %q, want %q", candidate.ID, s.to.ID())
	}
	if candidate.Addr == nil || candidate.Addr.Network() != "bluetooth" {
		t.Fatalf("candidate address = %v, want a bluetooth address", candidate.Addr)
	}
	if !bytes.Equal(candidate.Metadata, []byte{0x01, 0x02}) {
		t.Fatalf("candidate metadata = %v", candidate.Metadata)
	}

	link, err := s.from.Connect(s.ctx, candidate)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	accepted, err := s.to.Accept(s.ctx)
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	return link.(*fake.BluetoothLink), accepted.(*fake.BluetoothLink)
}

// datagram returns a deterministic payload.
func datagram(size int) []byte {
	payload := make([]byte, size)
	for i := range payload {
		payload[i] = byte(i*7 + 3)
	}
	return payload
}

func writeDatagram(t *testing.T, conn net.PacketConn, payload []byte) {
	t.Helper()
	if err := conn.SetWriteDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("set write deadline: %v", err)
	}
	n, err := conn.WriteTo(payload, nil)
	if err != nil {
		t.Fatalf("write: %v", err)
	}
	if n != len(payload) {
		t.Fatalf("write %d bytes, want %d", n, len(payload))
	}
}

func readDatagram(t *testing.T, conn net.PacketConn) []byte {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	buf := make([]byte, 2048)
	n, addr, err := conn.ReadFrom(buf)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if addr == nil || addr.Network() != "bluetooth" {
		t.Fatalf("read address = %v, want a bluetooth address", addr)
	}
	return buf[:n]
}

func TestScanConnectAndTransfer(t *testing.T) {
	s := newSession(t, fake.Profile{MTU: bluetooth.MinMTU})
	fromLink, toLink := s.pair(t)
	if got := fromLink.MTU(); got != bluetooth.MinMTU {
		t.Fatalf("link MTU = %d, want %d", got, bluetooth.MinMTU)
	}

	fromConn, err := fromLink.OpenMain()
	if err != nil {
		t.Fatalf("open main: %v", err)
	}
	defer func() { _ = fromConn.Close() }()
	toConn, err := toLink.OpenMain()
	if err != nil {
		t.Fatalf("open main: %v", err)
	}
	defer func() { _ = toConn.Close() }()

	payload := datagram(300)
	writeDatagram(t, fromConn, payload)
	if got := readDatagram(t, toConn); !bytes.Equal(got, payload) {
		t.Fatalf("payload of %d bytes did not survive the link", len(got))
	}
	if stats := fromLink.Stats(); stats.Sent == 0 {
		t.Fatal("link sent no fragments")
	}
}

func TestChannelsAreSeparate(t *testing.T) {
	s := newSession(t, fake.Profile{MTU: 64})
	fromLink, toLink := s.pair(t)
	fromMain, err := fromLink.OpenMain()
	if err != nil {
		t.Fatalf("open main: %v", err)
	}
	defer func() { _ = fromMain.Close() }()
	toMain, err := toLink.OpenMain()
	if err != nil {
		t.Fatalf("open main: %v", err)
	}
	defer func() { _ = toMain.Close() }()
	fromPairing, err := fromLink.OpenPairing()
	if err != nil {
		t.Fatalf("open pairing: %v", err)
	}
	defer func() { _ = fromPairing.Close() }()
	toPairing, err := toLink.OpenPairing()
	if err != nil {
		t.Fatalf("open pairing: %v", err)
	}
	defer func() { _ = toPairing.Close() }()

	mainPayload := datagram(100)
	pairingPayload := datagram(150)
	writeDatagram(t, fromMain, mainPayload)
	writeDatagram(t, fromPairing, pairingPayload)

	if got := readDatagram(t, toMain); !bytes.Equal(got, mainPayload) {
		t.Fatalf("main channel got %d bytes", len(got))
	}
	if got := readDatagram(t, toPairing); !bytes.Equal(got, pairingPayload) {
		t.Fatalf("pairing channel got %d bytes", len(got))
	}
}

func TestForcedDisconnect(t *testing.T) {
	s := newSession(t, fake.Profile{MTU: 64})
	fromLink, toLink := s.pair(t)
	fromConn, err := fromLink.OpenMain()
	if err != nil {
		t.Fatalf("open main: %v", err)
	}
	defer func() { _ = fromConn.Close() }()
	toConn, err := toLink.OpenMain()
	if err != nil {
		t.Fatalf("open main: %v", err)
	}
	defer func() { _ = toConn.Close() }()

	fromLink.Disconnect()

	for name, conn := range map[string]net.PacketConn{"from": fromConn, "to": toConn} {
		if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
			t.Fatalf("set read deadline: %v", err)
		}
		_, _, err := conn.ReadFrom(make([]byte, 64))
		if !errors.Is(err, bluetooth.ErrLinkLost) {
			t.Fatalf("%s read after disconnect = %v, want ErrLinkLost", name, err)
		}
	}
}

func TestLossDropsEveryFragment(t *testing.T) {
	s := newSession(t, fake.Profile{MTU: 64, Loss: 1})
	fromLink, toLink := s.pair(t)
	fromConn, err := fromLink.OpenMain()
	if err != nil {
		t.Fatalf("open main: %v", err)
	}
	defer func() { _ = fromConn.Close() }()
	toConn, err := toLink.OpenMain()
	if err != nil {
		t.Fatalf("open main: %v", err)
	}
	defer func() { _ = toConn.Close() }()

	writeDatagram(t, fromConn, datagram(100))

	if err := toConn.SetReadDeadline(time.Now().Add(100 * time.Millisecond)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	if _, _, err := toConn.ReadFrom(make([]byte, 2048)); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("read of a lossy link = %v, want a deadline", err)
	}
	if stats := fromLink.Stats(); stats.Dropped == 0 {
		t.Fatal("the loss control dropped no fragment")
	}
}

func TestDuplicateAndReorderKeepTheDatagram(t *testing.T) {
	s := newSession(t, fake.Profile{MTU: 64, Duplicate: 1, Reorder: 1, Seed: 7})
	fromLink, toLink := s.pair(t)
	fromConn, err := fromLink.OpenMain()
	if err != nil {
		t.Fatalf("open main: %v", err)
	}
	defer func() { _ = fromConn.Close() }()
	toConn, err := toLink.OpenMain()
	if err != nil {
		t.Fatalf("open main: %v", err)
	}
	defer func() { _ = toConn.Close() }()

	payload := datagram(400)
	writeDatagram(t, fromConn, payload)
	if got := readDatagram(t, toConn); !bytes.Equal(got, payload) {
		t.Fatalf("payload of %d bytes did not survive duplicates and reorder", len(got))
	}
	stats := fromLink.Stats()
	if stats.Duplicated == 0 {
		t.Fatal("the duplicate control added no fragment")
	}
	if stats.Reordered == 0 {
		t.Fatal("the reorder control swapped no fragment")
	}
}

func TestLatencyDelaysFragments(t *testing.T) {
	const latency = 20 * time.Millisecond
	s := newSession(t, fake.Profile{MTU: 64, Latency: latency})
	fromLink, toLink := s.pair(t)
	fromConn, err := fromLink.OpenMain()
	if err != nil {
		t.Fatalf("open main: %v", err)
	}
	defer func() { _ = fromConn.Close() }()
	toConn, err := toLink.OpenMain()
	if err != nil {
		t.Fatalf("open main: %v", err)
	}
	defer func() { _ = toConn.Close() }()

	start := time.Now()
	writeDatagram(t, fromConn, datagram(40))
	_ = readDatagram(t, toConn)
	if elapsed := time.Since(start); elapsed < latency {
		t.Fatalf("round trip took %s, want at least %s", elapsed, latency)
	}
}

func TestQueueBoundAppliesBackpressure(t *testing.T) {
	s := newSession(t, fake.Profile{MTU: 64, QueueFragments: 1, QueueDatagrams: 1})
	fromLink, toLink := s.pair(t)
	fromConn, err := fromLink.OpenMain()
	if err != nil {
		t.Fatalf("open main: %v", err)
	}
	defer func() { _ = fromConn.Close() }()
	toConn, err := toLink.OpenMain()
	if err != nil {
		t.Fatalf("open main: %v", err)
	}
	defer func() { _ = toConn.Close() }()

	payload := datagram(200)
	writeDatagram(t, fromConn, payload)

	if err := fromConn.SetWriteDeadline(time.Now().Add(200 * time.Millisecond)); err != nil {
		t.Fatalf("set write deadline: %v", err)
	}
	var writeErr error
	for i := 0; i < 8; i++ {
		if _, writeErr = fromConn.WriteTo(payload, nil); writeErr != nil {
			break
		}
	}
	if !errors.Is(writeErr, os.ErrDeadlineExceeded) {
		t.Fatalf("write to a stalled peer = %v, want a deadline", writeErr)
	}
	if peak := fromLink.Stats().PeakQueuedFragments; peak > 1 {
		t.Fatalf("fragment queue peaked at %d, want at most 1", peak)
	}

	_ = fromLink.Close()
	if _, _, err := fromConn.ReadFrom(make([]byte, 64)); !errors.Is(err, bluetooth.ErrClosed) {
		t.Fatalf("read after close = %v, want ErrClosed", err)
	}
}

func TestProfileRejectsNegativeFragmentQueue(t *testing.T) {
	radio := fake.NewRadio()
	if err := radio.SetProfile(fake.Profile{QueueFragments: -1}); err == nil {
		t.Fatal("negative fragment queue was accepted")
	}
}

func TestClosedAcceptedLinksDoNotConsumeCapacity(t *testing.T) {
	s := newSession(t, fake.Profile{})
	candidates, err := s.from.Scan(s.ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	candidate := <-candidates
	for i := 0; i < fake.DefaultAcceptedLinks+1; i++ {
		link, err := s.from.Connect(s.ctx, candidate)
		if err != nil {
			t.Fatalf("connect %d: %v", i, err)
		}
		if err := link.Close(); err != nil {
			t.Fatalf("close %d: %v", i, err)
		}
	}
}

func TestAdapterState(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	radio := fake.NewRadio()
	defer func() { _ = radio.Close() }()

	unsupported := radio.Adapter()
	unsupported.SetSupported(false)
	if err := unsupported.Start(ctx, ports.BluetoothConfig{}); !errors.Is(err, ports.ErrBluetoothUnsupported) {
		t.Fatalf("start of an unsupported adapter = %v", err)
	}

	off := radio.Adapter()
	off.SetAdapter(false)
	if state := off.State(); state.Adapter != ports.AdapterOff {
		t.Fatalf("adapter state = %v, want off", state.Adapter)
	}
	if err := off.Start(ctx, ports.BluetoothConfig{}); !errors.Is(err, ports.ErrBluetoothOff) {
		t.Fatalf("start of an off adapter = %v", err)
	}

	denied := radio.Adapter()
	denied.SetPermission(ports.PermissionDenied)
	if err := denied.Start(ctx, ports.BluetoothConfig{}); !errors.Is(err, ports.ErrBluetoothPermission) {
		t.Fatalf("start without permission = %v", err)
	}

	working := radio.Adapter()
	working.SetDetail("ready")
	if err := working.Start(ctx, ports.BluetoothConfig{Metadata: []byte{1}, Advertise: true}); err != nil {
		t.Fatalf("start: %v", err)
	}
	if state := working.State(); !state.Supported || state.Adapter != ports.AdapterOn || state.Permission != ports.PermissionGranted {
		t.Fatalf("state = %+v", state)
	}
	if err := working.Start(ctx, ports.BluetoothConfig{}); !errors.Is(err, fake.ErrStarted) {
		t.Fatalf("second start = %v", err)
	}
}

func TestStopClosesLinks(t *testing.T) {
	s := newSession(t, fake.Profile{MTU: 64})
	fromLink, _ := s.pair(t)
	fromConn, err := fromLink.OpenMain()
	if err != nil {
		t.Fatalf("open main: %v", err)
	}
	defer func() { _ = fromConn.Close() }()

	if err := s.from.Stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if got := s.from.LinkCount(); got != 0 {
		t.Fatalf("%d links after stop, want 0", got)
	}
	if err := fromConn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	if _, _, err := fromConn.ReadFrom(make([]byte, 64)); !errors.Is(err, bluetooth.ErrClosed) {
		t.Fatalf("read after stop = %v, want ErrClosed", err)
	}
	if _, err := s.from.Accept(s.ctx); !errors.Is(err, fake.ErrNotStarted) {
		t.Fatalf("accept after stop = %v, want ErrNotStarted", err)
	}
}

func TestContextCancellationStopsTheSession(t *testing.T) {
	radio := fake.NewRadio()
	defer func() { _ = radio.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	adapter := radio.Adapter()
	if err := adapter.Start(ctx, ports.BluetoothConfig{Advertise: true}); err != nil {
		t.Fatalf("start: %v", err)
	}
	cancel()

	deadline := time.Now().Add(2 * time.Second)
	for {
		scanCtx, scanCancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		_, err := adapter.Scan(scanCtx)
		scanCancel()
		if errors.Is(err, fake.ErrNotStarted) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the session did not stop after cancellation, scan = %v", err)
		}
		time.Sleep(time.Millisecond)
	}
}
