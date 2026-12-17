package mobile

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
	localv1 "github.com/lebe-dev/unison/proto/unison/local/v1"
	mobilev1 "github.com/lebe-dev/unison/proto/unison/mobile/v1"
)

// bridgePlatform records the Bluetooth callbacks of the bridge.
type bridgePlatform struct {
	*fakePlatform
	starts   chan *mobilev1.BluetoothStart
	metadata chan *mobilev1.BluetoothMetadata
	scans    chan *mobilev1.BluetoothScan
	connects chan *mobilev1.BluetoothConnect
	sends    chan *mobilev1.BluetoothSend
	closes   chan *mobilev1.BluetoothClose
	stops    chan *mobilev1.BluetoothStop
}

// newBridgePlatform creates a platform with buffered callback queues.
func newBridgePlatform() *bridgePlatform {
	return &bridgePlatform{
		fakePlatform: newFakePlatform(),
		starts:       make(chan *mobilev1.BluetoothStart, 8),
		metadata:     make(chan *mobilev1.BluetoothMetadata, 8),
		scans:        make(chan *mobilev1.BluetoothScan, 16),
		connects:     make(chan *mobilev1.BluetoothConnect, 8),
		sends:        make(chan *mobilev1.BluetoothSend, 64),
		closes:       make(chan *mobilev1.BluetoothClose, 16),
		stops:        make(chan *mobilev1.BluetoothStop, 8),
	}
}

func (p *bridgePlatform) BluetoothStart(info []byte) {
	msg := &mobilev1.BluetoothStart{}
	_ = proto.Unmarshal(info, msg)
	p.starts <- msg
}

func (p *bridgePlatform) BluetoothUpdateMetadata(info []byte) {
	msg := &mobilev1.BluetoothMetadata{}
	_ = proto.Unmarshal(info, msg)
	p.metadata <- msg
}

func (p *bridgePlatform) BluetoothScan(info []byte) {
	msg := &mobilev1.BluetoothScan{}
	_ = proto.Unmarshal(info, msg)
	p.scans <- msg
}

func (p *bridgePlatform) BluetoothConnect(info []byte) {
	msg := &mobilev1.BluetoothConnect{}
	_ = proto.Unmarshal(info, msg)
	p.connects <- msg
}

func (p *bridgePlatform) BluetoothSend(info []byte) {
	msg := &mobilev1.BluetoothSend{}
	_ = proto.Unmarshal(info, msg)
	p.sends <- msg
}

func (p *bridgePlatform) BluetoothClose(info []byte) {
	msg := &mobilev1.BluetoothClose{}
	_ = proto.Unmarshal(info, msg)
	p.closes <- msg
}

func (p *bridgePlatform) BluetoothStop(info []byte) {
	msg := &mobilev1.BluetoothStop{}
	_ = proto.Unmarshal(info, msg)
	p.stops <- msg
}

type panicStartPlatform struct {
	*bridgePlatform
}

func (p *panicStartPlatform) BluetoothStart([]byte) { panic("start failed") }

// nextBridgeMessage returns the next callback of a queue.
func nextBridgeMessage[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case msg := <-ch:
		return msg
	case <-time.After(testTimeout):
		var zero T
		t.Fatal("no Bluetooth callback")
		return zero
	}
}

// newBridgeForTest creates a started-capable bridge with a usable radio.
func newBridgeForTest(t *testing.T) (*bluetoothBridge, *bridgePlatform) {
	t.Helper()
	platform := newBridgePlatform()
	b := newBluetoothBridge(platform, ports.SystemClock, discardLogger())
	t.Cleanup(func() { _ = b.Stop() })
	b.applyState(usableRadio())
	return b, platform
}

// usableRadio returns a state that allows a session.
func usableRadio() *mobilev1.BluetoothRadioState {
	return &mobilev1.BluetoothRadioState{
		Supported:  true,
		Permission: localv1.BluetoothPermission_BLUETOOTH_PERMISSION_GRANTED,
		Adapter:    localv1.BluetoothAdapter_BLUETOOTH_ADAPTER_ON,
	}
}

func TestBluetoothBridgeSession(t *testing.T) {
	b, platform := newBridgeForTest(t)

	metadata := []byte{1, 2, 3}
	if err := b.Start(t.Context(), ports.BluetoothConfig{Metadata: metadata, Advertise: true}); err != nil {
		t.Fatalf("start: %v", err)
	}
	start := nextBridgeMessage(t, platform.starts)
	if string(start.GetMetadata()) != string(metadata) || !start.GetAdvertise() {
		t.Fatalf("start message %v", start)
	}
	if err := b.Start(t.Context(), ports.BluetoothConfig{}); !errors.Is(err, ports.ErrBluetoothBusy) {
		t.Fatalf("second start returned %v", err)
	}

	if err := b.UpdateMetadata([]byte{4}); err != nil {
		t.Fatalf("update metadata: %v", err)
	}
	if got := nextBridgeMessage(t, platform.metadata).GetMetadata(); len(got) != 1 || got[0] != 4 {
		t.Fatalf("metadata %v", got)
	}
	if err := b.UpdateMetadata(make([]byte, bluetooth.MaxMetadataSize+1)); err == nil {
		t.Fatal("oversized metadata was accepted")
	}

	state := b.State()
	if !state.Supported || state.Permission != ports.PermissionGranted || state.Adapter != ports.AdapterOn {
		t.Fatalf("state %+v", state)
	}

	if err := b.Stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if reason := nextBridgeMessage(t, platform.stops).GetReason(); reason != "local" {
		t.Fatalf("stop reason %q", reason)
	}
	if err := b.Stop(); err != nil {
		t.Fatalf("second stop: %v", err)
	}

	// A stopped bridge can serve a new session.
	if err := b.Start(t.Context(), ports.BluetoothConfig{}); err != nil {
		t.Fatalf("restart: %v", err)
	}
	nextBridgeMessage(t, platform.starts)
	_ = b.Stop()
	nextBridgeMessage(t, platform.stops)
}

func TestBluetoothBridgeStartErrors(t *testing.T) {
	platform := newBridgePlatform()
	clock := ports.SystemClock
	log := discardLogger()

	unsupported := newBluetoothBridge(platform, clock, log)
	if err := unsupported.Start(t.Context(), ports.BluetoothConfig{}); !errors.Is(err, ports.ErrBluetoothUnsupported) {
		t.Fatalf("unsupported radio returned %v", err)
	}

	denied := newBluetoothBridge(platform, clock, log)
	denied.applyState(&mobilev1.BluetoothRadioState{
		Supported:  true,
		Permission: localv1.BluetoothPermission_BLUETOOTH_PERMISSION_DENIED,
		Adapter:    localv1.BluetoothAdapter_BLUETOOTH_ADAPTER_ON,
	})
	if err := denied.Start(t.Context(), ports.BluetoothConfig{}); !errors.Is(err, ports.ErrBluetoothPermission) {
		t.Fatalf("denied radio returned %v", err)
	}

	off := newBluetoothBridge(platform, clock, log)
	off.applyState(&mobilev1.BluetoothRadioState{
		Supported:  true,
		Permission: localv1.BluetoothPermission_BLUETOOTH_PERMISSION_GRANTED,
		Adapter:    localv1.BluetoothAdapter_BLUETOOTH_ADAPTER_OFF,
	})
	if err := off.Start(t.Context(), ports.BluetoothConfig{}); !errors.Is(err, ports.ErrBluetoothOff) {
		t.Fatalf("adapter off returned %v", err)
	}

	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := unsupported.Start(cancelled, ports.BluetoothConfig{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled start returned %v", err)
	}
}

func TestBluetoothBridgeStartCallbackFailureReleasesSession(t *testing.T) {
	platform := &panicStartPlatform{bridgePlatform: newBridgePlatform()}
	b := newBluetoothBridge(platform, ports.SystemClock, discardLogger())
	b.applyState(usableRadio())
	if err := b.Start(t.Context(), ports.BluetoothConfig{}); err == nil {
		t.Fatal("panicking start callback was accepted")
	}
	b.mu.Lock()
	session := b.session
	b.mu.Unlock()
	if session != nil {
		t.Fatal("failed start kept the session busy")
	}
	if got := b.Counters(); got.DialsStarted != 0 || got.DialsFailed != 0 {
		t.Fatalf("failed start changed dial counters: %+v", got)
	}
}

func TestBluetoothBridgeStateEndsSession(t *testing.T) {
	b, platform := newBridgeForTest(t)
	if err := b.Start(t.Context(), ports.BluetoothConfig{}); err != nil {
		t.Fatalf("start: %v", err)
	}
	nextBridgeMessage(t, platform.starts)

	b.applyState(&mobilev1.BluetoothRadioState{
		Supported:  true,
		Permission: localv1.BluetoothPermission_BLUETOOTH_PERMISSION_GRANTED,
		Adapter:    localv1.BluetoothAdapter_BLUETOOTH_ADAPTER_OFF,
	})
	nextBridgeMessage(t, platform.stops)
	if b.State().Adapter != ports.AdapterOff {
		t.Fatalf("state %+v", b.State())
	}
	if _, err := b.Accept(t.Context()); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("accept after the radio went away returned %v", err)
	}
}

func TestBluetoothBridgeSessionFailure(t *testing.T) {
	b, platform := newBridgeForTest(t)
	if err := b.Start(t.Context(), ports.BluetoothConfig{}); err != nil {
		t.Fatalf("start: %v", err)
	}
	nextBridgeMessage(t, platform.starts)

	b.sessionFailed(&mobilev1.BluetoothSessionFailed{
		Error:  mobilev1.BluetoothError_BLUETOOTH_ERROR_BUSY,
		Detail: "the adapter is busy",
	})
	nextBridgeMessage(t, platform.stops)
	if detail := b.State().Detail; detail != "the adapter is busy" {
		t.Fatalf("detail %q", detail)
	}

	// A later session clears the failure detail.
	if err := b.Start(t.Context(), ports.BluetoothConfig{}); err != nil {
		t.Fatalf("restart: %v", err)
	}
	nextBridgeMessage(t, platform.starts)
	if detail := b.State().Detail; detail != "" {
		t.Fatalf("detail after a new session %q", detail)
	}
}

func TestBluetoothBridgeScanBurst(t *testing.T) {
	b, platform := newBridgeForTest(t)
	if err := b.Start(t.Context(), ports.BluetoothConfig{}); err != nil {
		t.Fatalf("start: %v", err)
	}
	nextBridgeMessage(t, platform.starts)

	ctx, cancel := context.WithCancel(t.Context())
	ch, err := b.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	start := nextBridgeMessage(t, platform.scans)
	if !start.GetActive() || start.GetScanId() == "" {
		t.Fatalf("scan message %v", start)
	}

	b.addCandidate(&mobilev1.BluetoothCandidate{
		ScanId:      start.GetScanId(),
		CandidateId: "peer-1",
		Metadata:    []byte{1},
	})
	select {
	case candidate := <-ch:
		if candidate.ID != "peer-1" || candidate.Addr.String() != "peer-1" || len(candidate.Metadata) != 1 {
			t.Fatalf("candidate %+v", candidate)
		}
	case <-time.After(testTimeout):
		t.Fatal("no candidate")
	}

	b.addCandidate(&mobilev1.BluetoothCandidate{
		ScanId:      "scan-stale",
		CandidateId: "peer-2",
	})
	select {
	case candidate := <-ch:
		t.Fatalf("stale candidate delivered: %+v", candidate)
	default:
	}

	// A full burst drops candidates instead of blocking the host.
	for i := 0; i < btCandidateQueue+8; i++ {
		b.addCandidate(&mobilev1.BluetoothCandidate{
			ScanId:      start.GetScanId(),
			CandidateId: "peer",
		})
	}
	queued := 0
	for {
		select {
		case <-ch:
			queued++
		default:
			if queued != btCandidateQueue {
				t.Fatalf("queue holds %d candidates", queued)
			}
			goto drained
		}
	}
drained:

	cancel()
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("scan channel stayed open")
		}
	case <-time.After(testTimeout):
		t.Fatal("scan channel did not close")
	}
	stop := nextBridgeMessage(t, platform.scans)
	if stop.GetActive() || stop.GetScanId() != start.GetScanId() {
		t.Fatalf("scan stop %v", stop)
	}
}

func TestBluetoothBridgeConnect(t *testing.T) {
	b, platform := newBridgeForTest(t)
	if err := b.Start(t.Context(), ports.BluetoothConfig{}); err != nil {
		t.Fatalf("start: %v", err)
	}
	nextBridgeMessage(t, platform.starts)

	ctx, cancel := context.WithCancel(t.Context())
	result := make(chan error, 1)
	go func() {
		_, err := b.Connect(ctx, ports.BluetoothCandidate{ID: "peer-1"})
		result <- err
	}()
	connect := nextBridgeMessage(t, platform.connects)
	if connect.GetCandidateId() != "peer-1" || connect.GetLinkId() == "" {
		t.Fatalf("connect message %v", connect)
	}
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled connect returned %v", err)
	}
	if closed := nextBridgeMessage(t, platform.closes); closed.GetLinkId() != connect.GetLinkId() {
		t.Fatalf("close message %v", closed)
	}
	// A result of a cancelled connect is harmless.
	b.connectResult(&mobilev1.BluetoothConnectResult{LinkId: connect.GetLinkId(), Ok: true, Mtu: 64})
	if b.link(connect.GetLinkId()) != nil {
		t.Fatal("cancelled link is still registered")
	}

	result = make(chan error, 1)
	var link ports.BluetoothLink
	go func() {
		l, err := b.Connect(t.Context(), ports.BluetoothCandidate{ID: "peer-2"})
		link = l
		result <- err
	}()
	connect = nextBridgeMessage(t, platform.connects)
	b.connectResult(&mobilev1.BluetoothConnectResult{
		LinkId: connect.GetLinkId(),
		Ok:     true,
		Mtu:    64,
	})
	if err := <-result; err != nil {
		t.Fatalf("connect: %v", err)
	}
	if link == nil || link.MTU() != 64 || link.Peer().String() != "peer-2" {
		t.Fatalf("link %v", link)
	}
	conn, err := link.OpenMain()
	if err != nil {
		t.Fatalf("open main: %v", err)
	}
	_ = conn.Close()
	b.connectResult(&mobilev1.BluetoothConnectResult{
		LinkId: connect.GetLinkId(), Ok: false, Error: mobilev1.BluetoothError_BLUETOOTH_ERROR_FAILED,
	})
	if b.link(connect.GetLinkId()) == nil {
		t.Fatal("a duplicate connect result closed the established link")
	}
	if err := link.Close(); err != nil {
		t.Fatalf("close link: %v", err)
	}
	if closed := nextBridgeMessage(t, platform.closes); closed.GetLinkId() != connect.GetLinkId() {
		t.Fatalf("link close %v", closed)
	}

	// A host close of a removed link is harmless.
	b.linkClosed(&mobilev1.BluetoothLinkClosed{LinkId: connect.GetLinkId()})

	// An invalid MTU refuses the link.
	result = make(chan error, 1)
	go func() {
		_, err := b.Connect(t.Context(), ports.BluetoothCandidate{ID: "peer-3"})
		result <- err
	}()
	connect = nextBridgeMessage(t, platform.connects)
	b.connectResult(&mobilev1.BluetoothConnectResult{LinkId: connect.GetLinkId(), Ok: true, Mtu: 8})
	if err := <-result; err == nil {
		t.Fatal("invalid MTU was accepted")
	}
	if got := b.Counters().DialsFailed; got != 1 {
		t.Fatalf("failed dial count = %d, want 1", got)
	}
}

func TestBluetoothBridgeIncomingLink(t *testing.T) {
	b, platform := newBridgeForTest(t)
	if err := b.Start(t.Context(), ports.BluetoothConfig{}); err != nil {
		t.Fatalf("start: %v", err)
	}
	nextBridgeMessage(t, platform.starts)

	id := b.incomingLink(&mobilev1.BluetoothIncomingLink{Peer: "peer-1", Mtu: 64})
	if id == "" {
		t.Fatal("incoming link was refused")
	}
	accepted, err := b.Accept(t.Context())
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	if accepted.MTU() != 64 || accepted.Peer().String() != "peer-1" {
		t.Fatalf("accepted link has MTU %d and peer %s", accepted.MTU(), accepted.Peer())
	}

	conn, err := accepted.OpenMain()
	if err != nil {
		t.Fatalf("open main: %v", err)
	}
	fragments, err := bluetooth.Split([]byte("hello"), bluetooth.ChannelMain, 1, 64)
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	b.fragment(&mobilev1.BluetoothFragment{LinkId: id, Data: fragments[0]})
	if err := conn.SetReadDeadline(time.Now().Add(testTimeout)); err != nil {
		t.Fatalf("set deadline: %v", err)
	}
	buf := make([]byte, 64)
	n, _, err := conn.ReadFrom(buf)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(buf[:n]) != "hello" {
		t.Fatalf("read %q", buf[:n])
	}

	link := b.link(id)
	dropped := link.dropped.Load()
	b.fragment(&mobilev1.BluetoothFragment{LinkId: id, Data: make([]byte, 65)})
	if link.dropped.Load() != dropped+1 {
		t.Fatal("fragment above the MTU was not dropped")
	}
	_ = accepted.Close()

	if id := b.incomingLink(&mobilev1.BluetoothIncomingLink{Peer: "peer-2", Mtu: 8}); id != "" {
		t.Fatal("link with an invalid MTU was accepted")
	}
}

func TestBluetoothBridgeInboundQueuePressure(t *testing.T) {
	b, platform := newBridgeForTest(t)
	if err := b.Start(t.Context(), ports.BluetoothConfig{}); err != nil {
		t.Fatalf("start: %v", err)
	}
	nextBridgeMessage(t, platform.starts)

	l := manualLink(t, b)
	for i := 0; i < btInboundFragments+32; i++ {
		b.fragment(&mobilev1.BluetoothFragment{LinkId: l.id, Data: make([]byte, 20)})
	}
	if dropped := l.dropped.Load(); dropped != 32 {
		t.Fatalf("dropped %d fragments", dropped)
	}

	ctx, cancel := context.WithTimeout(t.Context(), testTimeout)
	defer cancel()
	for i := 0; i < btInboundFragments; i++ {
		if _, err := l.ReadFragment(ctx); err != nil {
			t.Fatalf("read %d: %v", i, err)
		}
	}
	empty, cancelEmpty := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancelEmpty()
	if _, err := l.ReadFragment(empty); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("empty queue returned %v", err)
	}
}

func TestBluetoothBridgeClosedLinkRejectsQueuedFragments(t *testing.T) {
	b, platform := newBridgeForTest(t)
	if err := b.Start(t.Context(), ports.BluetoothConfig{}); err != nil {
		t.Fatalf("start: %v", err)
	}
	nextBridgeMessage(t, platform.starts)
	l := manualLink(t, b)
	l.push(make([]byte, 20))
	l.teardown(net.ErrClosed, false)
	if _, err := l.ReadFragment(t.Context()); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("read after teardown = %v, want closed", err)
	}
	l.push(make([]byte, 20))
	if len(l.inbound) != 1 {
		t.Fatalf("closed link queued another fragment: %d", len(l.inbound))
	}
}

func TestBluetoothBridgeSendPressureAndCancellation(t *testing.T) {
	b, platform := newBridgeForTest(t)
	if err := b.Start(t.Context(), ports.BluetoothConfig{}); err != nil {
		t.Fatalf("start: %v", err)
	}
	nextBridgeMessage(t, platform.starts)

	l := manualLink(t, b)
	fragment := make([]byte, 20)

	results := make(chan error, btMaxInflightSends)
	for i := 0; i < btMaxInflightSends; i++ {
		go func() { results <- l.WriteFragment(context.Background(), fragment) }()
	}
	sends := make([]*mobilev1.BluetoothSend, 0, btMaxInflightSends)
	for len(sends) < btMaxInflightSends {
		sends = append(sends, nextBridgeMessage(t, platform.sends))
	}
	if err := l.WriteFragment(context.Background(), fragment); !errors.Is(err, bluetooth.ErrQueueFull) {
		t.Fatalf("full send window returned %v", err)
	}
	for _, send := range sends {
		b.sendResult(&mobilev1.BluetoothSendResult{LinkId: send.GetLinkId(), Seq: send.GetSeq(), Ok: true})
	}
	for i := 0; i < btMaxInflightSends; i++ {
		if err := <-results; err != nil {
			t.Fatalf("send %d returned %v", i, err)
		}
	}

	if err := l.WriteFragment(context.Background(), make([]byte, 21)); err == nil {
		t.Fatal("fragment above the MTU was sent")
	}

	ctx, cancel := context.WithCancel(t.Context())
	waiter := make(chan error, 1)
	go func() { waiter <- l.WriteFragment(ctx, fragment) }()
	send := nextBridgeMessage(t, platform.sends)
	cancel()
	if err := <-waiter; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled send returned %v", err)
	}
	// A late completion of a cancelled send is harmless.
	b.sendResult(&mobilev1.BluetoothSendResult{LinkId: send.GetLinkId(), Seq: send.GetSeq(), Ok: true})
}

func TestBluetoothBridgeRestartDropsLateCallbacks(t *testing.T) {
	b, platform := newBridgeForTest(t)
	if err := b.Start(t.Context(), ports.BluetoothConfig{}); err != nil {
		t.Fatalf("start: %v", err)
	}
	nextBridgeMessage(t, platform.starts)

	linkID := b.incomingLink(&mobilev1.BluetoothIncomingLink{Peer: "peer-1", Mtu: 64})
	scanCtx, cancelScan := context.WithCancel(t.Context())
	scan, err := b.Scan(scanCtx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	scanMessage := nextBridgeMessage(t, platform.scans)
	cancelScan()
	select {
	case _, ok := <-scan:
		if ok {
			t.Fatal("cancelled scan stayed open")
		}
	case <-time.After(testTimeout):
		t.Fatal("cancelled scan did not close")
	}
	nextBridgeMessage(t, platform.scans)

	if err := b.Stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	nextBridgeMessage(t, platform.stops)
	if b.link(linkID) != nil {
		t.Fatal("stopped session kept a link")
	}

	// Late callbacks of the stopped session do nothing.
	b.fragment(&mobilev1.BluetoothFragment{LinkId: linkID, Data: make([]byte, 20)})
	b.sendResult(&mobilev1.BluetoothSendResult{LinkId: linkID, Seq: 1, Ok: true})
	b.connectResult(&mobilev1.BluetoothConnectResult{LinkId: linkID, Ok: true, Mtu: 64})
	b.linkClosed(&mobilev1.BluetoothLinkClosed{LinkId: linkID})
	b.addCandidate(&mobilev1.BluetoothCandidate{ScanId: scanMessage.GetScanId(), CandidateId: "peer-2"})
	if id := b.incomingLink(&mobilev1.BluetoothIncomingLink{Peer: "peer-3", Mtu: 64}); id != "" {
		t.Fatal("incoming link was accepted while stopped")
	}

	// A new session works and never reuses the old IDs.
	if err := b.Start(t.Context(), ports.BluetoothConfig{}); err != nil {
		t.Fatalf("restart: %v", err)
	}
	nextBridgeMessage(t, platform.starts)
	newID := b.incomingLink(&mobilev1.BluetoothIncomingLink{Peer: "peer-4", Mtu: 64})
	if newID == "" || newID == linkID {
		t.Fatalf("restarted link id %q", newID)
	}
	accepted, err := b.Accept(t.Context())
	if err != nil {
		t.Fatalf("accept after restart: %v", err)
	}
	if accepted.Peer().String() != "peer-4" {
		t.Fatalf("accepted %s", accepted.Peer())
	}
	if _, err := accepted.OpenMain(); err != nil {
		t.Fatalf("open main: %v", err)
	}

	// The stale scan ID finds no burst after the restart.
	newScanCtx, cancelNewScan := context.WithCancel(t.Context())
	newScan, err := b.Scan(newScanCtx)
	if err != nil {
		t.Fatalf("scan after restart: %v", err)
	}
	newScanMessage := nextBridgeMessage(t, platform.scans)
	b.addCandidate(&mobilev1.BluetoothCandidate{ScanId: scanMessage.GetScanId(), CandidateId: "stale"})
	select {
	case candidate := <-newScan:
		t.Fatalf("stale scan delivered %+v", candidate)
	default:
	}
	b.addCandidate(&mobilev1.BluetoothCandidate{ScanId: newScanMessage.GetScanId(), CandidateId: "fresh"})
	select {
	case candidate := <-newScan:
		if candidate.ID != "fresh" {
			t.Fatalf("candidate %+v", candidate)
		}
	case <-time.After(testTimeout):
		t.Fatal("no candidate after restart")
	}
	cancelNewScan()
}

func TestBluetoothBridgeEmptyReceiveBeforeStart(t *testing.T) {
	platform := newBridgePlatform()
	b := newBluetoothBridge(platform, ports.SystemClock, discardLogger())

	if _, err := b.Accept(t.Context()); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("accept without a session returned %v", err)
	}
	if _, err := b.Scan(t.Context()); err == nil {
		t.Fatal("scan without a session succeeded")
	}
	if _, err := b.Connect(t.Context(), ports.BluetoothCandidate{ID: "peer"}); err == nil {
		t.Fatal("connect without a session succeeded")
	}
	if err := b.UpdateMetadata(nil); err == nil {
		t.Fatal("metadata without a session succeeded")
	}
	if err := b.Stop(); err != nil {
		t.Fatalf("stop without a session: %v", err)
	}
}

func TestBluetoothBridgeRejectsOversizedMessages(t *testing.T) {
	b, platform := newBridgeForTest(t)
	if err := b.Start(t.Context(), ports.BluetoothConfig{}); err != nil {
		t.Fatalf("start: %v", err)
	}
	nextBridgeMessage(t, platform.starts)

	if b.decode(make([]byte, btMaxMessageBytes+1), &mobilev1.BluetoothFragment{}) {
		t.Fatal("oversized message was decoded")
	}
	if b.decode(nil, &mobilev1.BluetoothFragment{}) {
		t.Fatal("empty message was decoded")
	}
	if _, err := b.Connect(t.Context(), ports.BluetoothCandidate{ID: string(make([]byte, btMaxIDBytes+1))}); err == nil {
		t.Fatal("oversized candidate ID was accepted")
	}
	if _, err := b.Connect(t.Context(), ports.BluetoothCandidate{ID: "peer", Metadata: make([]byte, bluetooth.MaxMetadataSize+1)}); err == nil {
		t.Fatal("oversized candidate metadata was accepted")
	}
	if b.incomingLink(&mobilev1.BluetoothIncomingLink{Peer: "peer", Mtu: bluetooth.MaxMTU + 1}) != "" {
		t.Fatal("incoming link above the maximum MTU was accepted")
	}
}

func TestBluetoothEntryPointsWithoutCore(t *testing.T) {
	_ = Stop()

	BluetoothStateChanged(nil)
	BluetoothStateChanged([]byte{0xff})
	BluetoothCandidateFound([]byte{0xff})
	BluetoothConnectResult([]byte{0xff})
	BluetoothSessionFailed([]byte{0xff})
	BluetoothLinkClosed([]byte{0xff})
	BluetoothFragment([]byte{0xff})
	BluetoothSendResult([]byte{0xff})
	if id := BluetoothIncomingLink(nil); id != "" {
		t.Fatalf("incoming link without a core returned %q", id)
	}
}

func TestCoreWiresBluetoothBridge(t *testing.T) {
	platform := newBridgePlatform()
	core := startTestCore(t, platform)

	core.bt.applyState(usableRadio())
	status := &localv1.GetStatusResponse{}
	decode(t, core.call(t.Context(), &mobilev1.CallRequest{Method: "GetStatus"}), status)
	if !status.GetBluetooth().GetSupported() ||
		status.GetBluetooth().GetPermission() != localv1.BluetoothPermission_BLUETOOTH_PERMISSION_GRANTED ||
		status.GetBluetooth().GetAdapter() != localv1.BluetoothAdapter_BLUETOOTH_ADAPTER_ON {
		t.Fatalf("status bluetooth %v", status.GetBluetooth())
	}

	enabled := true
	decode(t, core.call(t.Context(), &mobilev1.CallRequest{
		Method: "UpdateSettings",
		Payload: marshal(t, &localv1.UpdateSettingsRequest{
			BluetoothEnabled: proto.Bool(enabled),
		}),
	}), &localv1.UpdateSettingsResponse{})
	start := nextBridgeMessage(t, platform.starts)
	if len(start.GetMetadata()) == 0 || !start.GetAdvertise() {
		t.Fatalf("start message %v", start)
	}

	decode(t, core.call(t.Context(), &mobilev1.CallRequest{Method: "GetStatus"}), status)
	if !status.GetBluetooth().GetEnabled() {
		t.Fatalf("status after enabling %v", status.GetBluetooth())
	}

	enabled = false
	decode(t, core.call(t.Context(), &mobilev1.CallRequest{
		Method: "UpdateSettings",
		Payload: marshal(t, &localv1.UpdateSettingsRequest{
			BluetoothEnabled: proto.Bool(enabled),
		}),
	}), &localv1.UpdateSettingsResponse{})
	nextBridgeMessage(t, platform.stops)
}

// manualLink creates a link outside the accept path for the queue tests.
func manualLink(t *testing.T, b *bluetoothBridge) *bridgeLink {
	t.Helper()

	b.mu.Lock()
	s := b.session
	if s == nil {
		b.mu.Unlock()
		t.Fatal("no session")
	}
	id := b.newIDLocked("link")
	l := newBridgeLink(b, s, id, bluetooth.NewAddr("peer"))
	l.mu.Lock()
	l.mtu = 20
	l.mu.Unlock()
	s.links[id] = l
	b.mu.Unlock()

	t.Cleanup(func() { l.teardown(net.ErrClosed, false) })
	return l
}

// TestBluetoothBridgeCountersAndLogs checks the bounded counters and the
// redaction of the bridge.
func TestBluetoothBridgeCountersAndLogs(t *testing.T) {
	platform := newBridgePlatform()
	var out bytes.Buffer
	log := slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelDebug}))
	b := newBluetoothBridge(platform, ports.SystemClock, log)
	b.applyState(usableRadio())

	if err := b.Start(t.Context(), ports.BluetoothConfig{Metadata: []byte{1, 0, 0}, Advertise: true}); err != nil {
		t.Fatalf("start: %v", err)
	}
	nextBridgeMessage(t, platform.starts)

	id := b.incomingLink(&mobilev1.BluetoothIncomingLink{
		Peer: "a4:c1:38:9f:12:6b",
		Mtu:  244,
	})
	if id == "" {
		t.Fatal("the incoming link was refused")
	}
	link := b.link(id)
	if link == nil {
		t.Fatal("the incoming link is not registered")
	}
	_ = link.Close()

	if err := b.Stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	nextBridgeMessage(t, platform.stops)

	counters := b.Counters()
	if counters.SessionsStarted != 1 || counters.SessionsStopped != 1 {
		t.Errorf("session counters are %+v", counters)
	}
	if counters.LinksOpened != 1 || counters.LinksClosedLocal != 1 {
		t.Errorf("link counters are %+v", counters)
	}
	if counters.MTUBuckets[4] != 1 {
		t.Errorf("the 183..244 MTU bucket is %d, want 1", counters.MTUBuckets[4])
	}

	text := strings.ToLower(out.String())
	for _, value := range []string{"a4:c1:38:9f:12:6b", "6ba7b810-9dad-11d1-80b4-00c04fd430c8"} {
		if strings.Contains(text, value) {
			t.Errorf("the log carries %q: %s", value, text)
		}
	}
	for _, want := range []string{"bluetooth session started", "bluetooth link opened", "mtu=183_244", "bluetooth link closed", "reason=local"} {
		if !strings.Contains(text, want) {
			t.Errorf("the log lost %q: %s", want, text)
		}
	}
}
