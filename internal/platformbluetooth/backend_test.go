package platformbluetooth

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
)

// fakePlatform is an emulated radio of the platform seam.
type fakePlatform struct {
	mu       sync.Mutex
	state    ports.BluetoothState
	openErr  error
	sessions []*fakeSession
}

// newFakePlatform returns a ready radio.
func newFakePlatform() *fakePlatform {
	return &fakePlatform{state: ports.BluetoothState{
		Supported:  true,
		Permission: ports.PermissionGranted,
		Adapter:    ports.AdapterOn,
	}}
}

func (p *fakePlatform) State() ports.BluetoothState {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.state
}

func (p *fakePlatform) Capability() ports.BluetoothState {
	p.mu.Lock()
	defer p.mu.Unlock()
	return ports.BluetoothState{Supported: p.state.Supported, Detail: p.state.Detail}
}

func (p *fakePlatform) setState(state ports.BluetoothState) {
	p.mu.Lock()
	p.state = state
	p.mu.Unlock()
}

func (p *fakePlatform) Open(_ context.Context, cfg Config) (Session, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.openErr != nil {
		return nil, p.openErr
	}
	session := &fakeSession{
		cfg:        cfg,
		candidates: make(chan Candidate, 8),
		accepted:   make(chan Link, 8),
		scans:      make(chan bool, 16),
		closed:     make(chan struct{}),
	}
	p.sessions = append(p.sessions, session)
	return session, nil
}

func (p *fakePlatform) last() *fakeSession {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.sessions) == 0 {
		return nil
	}
	return p.sessions[len(p.sessions)-1]
}

func (p *fakePlatform) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.sessions)
}

// fakeSession is an emulated radio session.
type fakeSession struct {
	cfg        Config
	candidates chan Candidate
	accepted   chan Link
	scans      chan bool
	closed     chan struct{}
	closeOnce  sync.Once

	connectFn func(context.Context, string) (Link, error)
	stopErr   error
	nextErr   error

	mu        sync.Mutex
	scanning  int
	started   int
	stopped   int
	metadata  [][]byte
	closeCall int
}

func (s *fakeSession) SetMetadata(metadata []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.metadata = append(s.metadata, bytes.Clone(metadata))
	return nil
}

func (s *fakeSession) metadataCalls() [][]byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([][]byte(nil), s.metadata...)
}

func (s *fakeSession) StartScan() error {
	s.mu.Lock()
	s.scanning++
	s.started++
	s.mu.Unlock()
	s.scans <- true
	return nil
}

func (s *fakeSession) StopScan() error {
	s.mu.Lock()
	s.scanning--
	s.stopped++
	err := s.stopErr
	s.mu.Unlock()
	s.scans <- false
	return err
}

func (s *fakeSession) scanCounts() (started, stopped int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.started, s.stopped
}

func (s *fakeSession) NextCandidate(wait time.Duration) (Candidate, error) {
	s.mu.Lock()
	err := s.nextErr
	s.mu.Unlock()
	if err != nil {
		return Candidate{}, err
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case c := <-s.candidates:
		return c, nil
	case <-timer.C:
		return Candidate{}, ErrTimeout
	case <-s.closed:
		return Candidate{}, corebt.ErrClosed
	}
}

func (s *fakeSession) Connect(ctx context.Context, id string) (Link, error) {
	if s.connectFn != nil {
		return s.connectFn(ctx, id)
	}
	return nil, ErrCandidate
}

func (s *fakeSession) Accept(wait time.Duration) (Link, error) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case link := <-s.accepted:
		return link, nil
	case <-timer.C:
		return nil, ErrTimeout
	case <-s.closed:
		return nil, corebt.ErrClosed
	}
}

func (s *fakeSession) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closeCall++
		s.mu.Unlock()
		close(s.closed)
	})
	return nil
}

func (s *fakeSession) closedCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closeCall
}

// fakeLink is an emulated bearer with one outbound and one inbound direction.
type fakeLink struct {
	id  string
	mtu int

	in     chan []byte
	writes chan []byte
	gate   chan struct{}
	closed chan struct{}
	once   sync.Once

	readErr   error
	readDelay time.Duration
	writeErr  error
}

// newFakeLink returns a link with the given ATT payload.
func newFakeLink(id string, mtu int) *fakeLink {
	return &fakeLink{
		id:     id,
		mtu:    mtu,
		in:     make(chan []byte, 16),
		writes: make(chan []byte, 64),
		closed: make(chan struct{}),
	}
}

func (l *fakeLink) ID() string { return l.id }

func (l *fakeLink) MTU() int { return l.mtu }

func (l *fakeLink) ReadFragment(ctx context.Context) ([]byte, error) {
	select {
	case <-l.closed:
		return nil, corebt.ErrClosed
	default:
	}
	if l.readErr != nil {
		if l.readDelay > 0 {
			timer := time.NewTimer(l.readDelay)
			defer timer.Stop()
			select {
			case <-timer.C:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return nil, l.readErr
	}
	select {
	case fragment := <-l.in:
		return fragment, nil
	case <-l.closed:
		return nil, corebt.ErrClosed
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (l *fakeLink) WriteFragment(ctx context.Context, fragment []byte) error {
	select {
	case <-l.closed:
		return corebt.ErrClosed
	default:
	}
	if l.writeErr != nil {
		return l.writeErr
	}
	if l.gate != nil {
		select {
		case <-l.gate:
		case <-l.closed:
			return corebt.ErrClosed
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	select {
	case l.writes <- bytes.Clone(fragment):
	default:
	}
	return nil
}

func (l *fakeLink) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

// startedBackend returns a backend with a running session.
func startedBackend(t *testing.T) (*Backend, *fakeSession) {
	t.Helper()
	platform := newFakePlatform()
	backend := New(platform)
	if err := backend.Start(context.Background(), ports.BluetoothConfig{
		Metadata:  []byte{1, 0, 0},
		Advertise: true,
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = backend.Stop() })
	session := platform.last()
	if session == nil {
		t.Fatal("no session opened")
	}
	return backend, session
}

func TestClampMTU(t *testing.T) {
	tests := map[int]int{
		-1:  corebt.MinMTU,
		0:   corebt.MinMTU,
		19:  corebt.MinMTU,
		20:  20,
		64:  64,
		512: 512,
		513: corebt.MaxMTU,
		900: corebt.MaxMTU,
	}
	for input, want := range tests {
		if got := clampMTU(input); got != want {
			t.Fatalf("clampMTU(%d) = %d, want %d", input, got, want)
		}
	}
}

func TestNewReportsTheRadioState(t *testing.T) {
	platform := newFakePlatform()
	platform.setState(ports.BluetoothState{Detail: "bluetooth is not supported"})
	backend := New(platform)
	if got := backend.State(); got.Supported {
		t.Fatalf("State: %+v", got)
	}
}

func TestStartRejectsUnusableRadio(t *testing.T) {
	tests := map[string]ports.BluetoothState{
		"unsupported": {Detail: "bluetooth is not supported"},
		"denied":      {Supported: true, Permission: ports.PermissionDenied, Adapter: ports.AdapterOn},
		"off":         {Supported: true, Permission: ports.PermissionGranted, Adapter: ports.AdapterOff},
	}
	for name, state := range tests {
		t.Run(name, func(t *testing.T) {
			platform := newFakePlatform()
			platform.setState(state)
			backend := New(platform)
			err := backend.Start(context.Background(), ports.BluetoothConfig{})
			if err == nil {
				t.Fatal("Start succeeded on an unusable radio")
			}
			if platform.count() != 0 {
				t.Fatal("the platform was opened")
			}
		})
	}
}

func TestStartAndStopAreIdempotent(t *testing.T) {
	platform := newFakePlatform()
	backend := New(platform)
	ctx := context.Background()

	if err := backend.UpdateMetadata([]byte{1}); !errors.Is(err, ErrSession) {
		t.Fatalf("UpdateMetadata before Start: %v", err)
	}
	if err := backend.Start(ctx, ports.BluetoothConfig{Metadata: []byte{1, 0, 0}, Advertise: true}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if err := backend.Start(ctx, ports.BluetoothConfig{}); !errors.Is(err, ports.ErrBluetoothBusy) {
		t.Fatalf("second Start: %v", err)
	}
	if err := backend.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := backend.Stop(); err != nil {
		t.Fatalf("second Stop: %v", err)
	}
	if got := platform.last().closedCount(); got != 1 {
		t.Fatalf("session closed %d times", got)
	}
	if _, err := backend.Scan(ctx); !errors.Is(err, ErrSession) {
		t.Fatalf("Scan after Stop: %v", err)
	}
	if _, err := backend.Accept(ctx); !errors.Is(err, ErrSession) {
		t.Fatalf("Accept after Stop: %v", err)
	}
}

func TestStartValidatesMetadata(t *testing.T) {
	platform := newFakePlatform()
	backend := New(platform)
	err := backend.Start(context.Background(), ports.BluetoothConfig{
		Metadata: make([]byte, corebt.MaxMetadataSize+1),
	})
	if !errors.Is(err, ErrConfig) {
		t.Fatalf("Start: %v", err)
	}
	if platform.count() != 0 {
		t.Fatal("the platform was opened")
	}
}

func TestUpdateMetadataReachesTheSession(t *testing.T) {
	backend, session := startedBackend(t)
	if err := backend.UpdateMetadata([]byte{1, 1, 2}); err != nil {
		t.Fatalf("UpdateMetadata: %v", err)
	}
	calls := session.metadataCalls()
	if len(calls) != 1 || !bytes.Equal(calls[0], []byte{1, 1, 2}) {
		t.Fatalf("metadata calls: %v", calls)
	}
	if err := backend.UpdateMetadata(make([]byte, corebt.MaxMetadataSize+1)); !errors.Is(err, ErrConfig) {
		t.Fatalf("over-limit UpdateMetadata: %v", err)
	}
}

func TestStartContextStopsTheSession(t *testing.T) {
	platform := newFakePlatform()
	backend := New(platform)
	ctx, cancel := context.WithCancel(context.Background())
	if err := backend.Start(ctx, ports.BluetoothConfig{}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	cancel()
	session := platform.last()
	deadline := time.Now().Add(2 * time.Second)
	for session.closedCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if session.closedCount() != 1 {
		t.Fatal("the session was not closed with its context")
	}
	if err := backend.UpdateMetadata(nil); !errors.Is(err, ErrSession) {
		t.Fatalf("UpdateMetadata after ctx cancel: %v", err)
	}
}

func TestAdapterOffStopsTheSession(t *testing.T) {
	backend, platform, session := startFastPoll(t)
	platform.setState(ports.BluetoothState{
		Supported:  true,
		Permission: ports.PermissionGranted,
		Adapter:    ports.AdapterOff,
	})

	deadline := time.Now().Add(2 * time.Second)
	for session.closedCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if session.closedCount() != 1 {
		t.Fatal("the session survived an adapter loss")
	}
	if _, err := backend.Accept(context.Background()); !errors.Is(err, ErrSession) {
		t.Fatalf("Accept after the adapter went off: %v", err)
	}
}

func TestScanDeliversDeduplicatedCandidates(t *testing.T) {
	backend, session := startedBackend(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	events, err := backend.Scan(ctx)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	first := Candidate{ID: "peer-1", Metadata: []byte{1, 0, 1}}
	session.candidates <- first
	session.candidates <- Candidate{ID: "peer-1", Metadata: []byte{1, 0, 1}}
	session.candidates <- Candidate{ID: "peer-2", Metadata: []byte{1, 0, 2}}

	got := receiveCandidates(t, events, 2)
	if got[0].ID != "peer-1" || got[1].ID != "peer-2" {
		t.Fatalf("candidates: %+v", got)
	}
	if got[0].Addr.Network() != "bluetooth" || got[0].Addr.String() != "peer-1" {
		t.Fatalf("address: %v %s", got[0].Addr.Network(), got[0].Addr)
	}

	// A changed metadata record is delivered again, an unchanged one is not.
	session.candidates <- Candidate{ID: "peer-1", Metadata: []byte{1, 0, 9}}
	again := receiveCandidates(t, events, 1)
	if !bytes.Equal(again[0].Metadata, []byte{1, 0, 9}) {
		t.Fatalf("metadata: %v", again[0].Metadata)
	}

	cancel()
	waitClosed(t, events)
	started, stopped := session.scanCounts()
	if started != 1 || stopped != 1 {
		t.Fatalf("scan calls: started %d, stopped %d", started, stopped)
	}
	if _, ok := <-events; ok {
		t.Fatal("the burst channel stayed open")
	}
}

func TestScanSharesOneBurstBetweenReaders(t *testing.T) {
	backend, session := startedBackend(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	first, err := backend.Scan(ctx)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	second, err := backend.Scan(ctx)
	if err != nil {
		t.Fatalf("second Scan: %v", err)
	}
	session.candidates <- Candidate{ID: "peer-1", Metadata: []byte{1}}

	for i, events := range []<-chan ports.BluetoothCandidate{first, second} {
		got := receiveCandidates(t, events, 1)
		if got[0].ID != "peer-1" {
			t.Fatalf("reader %d: %+v", i, got[0])
		}
	}

	cancel()
	waitClosed(t, first)
	waitClosed(t, second)
	if started, stopped := session.scanCounts(); started != 1 || stopped != 1 {
		t.Fatalf("scan calls: started %d, stopped %d", started, stopped)
	}
}

// TestScanEndedByThePlatformClosesBursts checks that discovery ended by the
// platform closes the bursts without counting a failure.
func TestScanEndedByThePlatformClosesBursts(t *testing.T) {
	backend, session := startedBackend(t)
	session.mu.Lock()
	session.nextErr = corebt.ErrClosed
	session.mu.Unlock()

	events, err := backend.Scan(context.Background())
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	waitClosed(t, events)

	counters := backend.Counters()
	if counters.ScanBurstsStarted != 1 || counters.ScanBurstsFinished != 1 {
		t.Fatalf("scan burst counters are %+v", counters)
	}
	if counters.ScanBurstsFailed != 0 {
		t.Fatalf("a platform end counted as a failure: %+v", counters)
	}
}

func TestScanRefusesWithoutSession(t *testing.T) {
	platform := newFakePlatform()
	backend := New(platform)
	if _, err := backend.Scan(context.Background()); !errors.Is(err, ErrSession) {
		t.Fatalf("Scan: %v", err)
	}
}

func TestCandidateAddressRedactsHardwareIdentifiers(t *testing.T) {
	backend, session := startedBackend(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := backend.Scan(ctx)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	session.candidates <- Candidate{ID: "AA:BB:CC:DD:EE:FF", Metadata: []byte{1}}
	got := receiveCandidates(t, events, 1)
	if got[0].Addr.String() == "AA:BB:CC:DD:EE:FF" {
		t.Fatal("the candidate address leaked a hardware identifier")
	}
}

func TestConnectWrapsTheBearer(t *testing.T) {
	backend, session := startedBackend(t)
	link := newFakeLink("peer-7", 4096)
	session.connectFn = func(_ context.Context, id string) (Link, error) {
		if id != "peer-7" {
			return nil, ErrCandidate
		}
		return link, nil
	}

	got, err := backend.Connect(context.Background(), ports.BluetoothCandidate{ID: "peer-7"})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer func() { _ = got.Close() }()

	if got.MTU() != corebt.MaxMTU {
		t.Fatalf("MTU: %d", got.MTU())
	}
	if got.Peer().String() != "peer-7" || got.Peer().Network() != "bluetooth" {
		t.Fatalf("peer: %v", got.Peer())
	}

	conn, err := got.OpenMain()
	if err != nil {
		t.Fatalf("OpenMain: %v", err)
	}
	payload := []byte("hello")
	if _, err := conn.WriteTo(payload, nil); err != nil {
		t.Fatalf("WriteTo: %v", err)
	}
	select {
	case fragment := <-link.writes:
		if !bytes.HasPrefix(fragment, []byte{corebt.Version, byte(corebt.ChannelMain)}) {
			t.Fatalf("fragment header: %v", fragment)
		}
	case <-time.After(time.Second):
		t.Fatal("no fragment reached the bearer")
	}

	fragments, err := corebt.Split([]byte("inbound"), corebt.ChannelMain, 9, got.MTU())
	if err != nil {
		t.Fatalf("Split: %v", err)
	}
	for _, fragment := range fragments {
		link.in <- fragment
	}
	buf := make([]byte, 64)
	n, _, err := conn.ReadFrom(buf)
	if err != nil {
		t.Fatalf("ReadFrom: %v", err)
	}
	if string(buf[:n]) != "inbound" {
		t.Fatalf("datagram: %q", buf[:n])
	}
}

func TestConnectValidatesTheCandidate(t *testing.T) {
	backend, _ := startedBackend(t)
	if _, err := backend.Connect(context.Background(), ports.BluetoothCandidate{}); !errors.Is(err, ErrCandidate) {
		t.Fatalf("empty candidate: %v", err)
	}
	if _, err := backend.Connect(context.Background(), ports.BluetoothCandidate{ID: "peer\x00other"}); !errors.Is(err, ErrCandidate) {
		t.Fatalf("candidate with NUL: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := backend.Connect(ctx, ports.BluetoothCandidate{ID: "peer-1"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled context: %v", err)
	}
}

func TestConnectReportsAGoneCandidate(t *testing.T) {
	backend, session := startedBackend(t)
	session.connectFn = func(context.Context, string) (Link, error) {
		return nil, corebt.ErrLinkLost
	}
	if _, err := backend.Connect(context.Background(), ports.BluetoothCandidate{ID: "peer-1"}); !errors.Is(err, corebt.ErrLinkLost) {
		t.Fatalf("Connect: %v", err)
	}
}

func TestWriteBlocksWhenTheBearerIsFull(t *testing.T) {
	backend, session := startedBackend(t)
	link := newFakeLink("peer-1", corebt.MaxMTU)
	link.gate = make(chan struct{})
	session.connectFn = func(context.Context, string) (Link, error) { return link, nil }

	got, err := backend.Connect(context.Background(), ports.BluetoothCandidate{ID: "peer-1"})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer func() { _ = got.Close() }()
	conn, err := got.OpenMain()
	if err != nil {
		t.Fatalf("OpenMain: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := conn.WriteTo(make([]byte, 1024), nil)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("WriteTo returned with a full bearer: %v", err)
	case <-time.After(50 * time.Millisecond):
	}

	close(link.gate)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("WriteTo: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("WriteTo did not resume")
	}
}

func TestReadReportsALostLink(t *testing.T) {
	backend, session := startedBackend(t)
	link := newFakeLink("peer-1", corebt.MaxMTU)
	link.readErr = corebt.ErrLinkLost
	link.readDelay = 20 * time.Millisecond
	session.connectFn = func(context.Context, string) (Link, error) { return link, nil }

	got, err := backend.Connect(context.Background(), ports.BluetoothCandidate{ID: "peer-1"})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer func() { _ = got.Close() }()
	conn, err := got.OpenMain()
	if err != nil {
		t.Fatalf("OpenMain: %v", err)
	}
	if _, _, err := conn.ReadFrom(make([]byte, 64)); !errors.Is(err, corebt.ErrLinkLost) {
		t.Fatalf("ReadFrom: %v", err)
	}
}

func TestAcceptReturnsALink(t *testing.T) {
	backend, session := startedBackend(t)
	link := newFakeLink("peer-3", 100)
	session.accepted <- link

	got, err := backend.Accept(context.Background())
	if err != nil {
		t.Fatalf("Accept: %v", err)
	}
	defer func() { _ = got.Close() }()
	if got.MTU() != 100 {
		t.Fatalf("MTU: %d", got.MTU())
	}
	if got.Peer().String() != "peer-3" {
		t.Fatalf("peer: %v", got.Peer())
	}
	if _, err := got.OpenPairing(); err != nil {
		t.Fatalf("OpenPairing: %v", err)
	}
}

func TestAcceptClosesOnStop(t *testing.T) {
	backend, _, _ := startFastPoll(t)
	result := make(chan error, 1)
	go func() {
		_, err := backend.Accept(context.Background())
		result <- err
	}()
	time.Sleep(20 * time.Millisecond)
	if err := backend.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("Accept returned a link after Stop")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Accept did not return after Stop")
	}
}

func TestStopClosesEveryLink(t *testing.T) {
	backend, session := startedBackend(t)
	link := newFakeLink("peer-1", corebt.MaxMTU)
	session.connectFn = func(context.Context, string) (Link, error) { return link, nil }
	got, err := backend.Connect(context.Background(), ports.BluetoothCandidate{ID: "peer-1"})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	conn, err := got.OpenMain()
	if err != nil {
		t.Fatalf("OpenMain: %v", err)
	}
	if err := backend.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if _, err := conn.WriteTo([]byte("late"), nil); err == nil {
		t.Fatal("a channel of a stopped session accepted a write")
	}
	if err := got.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := got.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestReconnectAfterALinkLoss(t *testing.T) {
	backend, session := startedBackend(t)
	lost := newFakeLink("peer-1", corebt.MaxMTU)
	lost.readErr = corebt.ErrLinkLost
	lost.readDelay = 20 * time.Millisecond
	session.connectFn = func(context.Context, string) (Link, error) { return lost, nil }

	first, err := backend.Connect(context.Background(), ports.BluetoothCandidate{ID: "peer-1"})
	if err != nil {
		t.Fatalf("first Connect: %v", err)
	}
	conn, err := first.OpenMain()
	if err != nil {
		t.Fatalf("first OpenMain: %v", err)
	}
	if _, _, err := conn.ReadFrom(make([]byte, 32)); !errors.Is(err, corebt.ErrLinkLost) {
		t.Fatalf("read of the lost link: %v", err)
	}
	if err := first.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	fresh := newFakeLink("peer-1", corebt.MaxMTU)
	session.connectFn = func(context.Context, string) (Link, error) { return fresh, nil }
	second, err := backend.Connect(context.Background(), ports.BluetoothCandidate{ID: "peer-1"})
	if err != nil {
		t.Fatalf("second Connect: %v", err)
	}
	defer func() { _ = second.Close() }()
	if _, err := second.OpenMain(); err != nil {
		t.Fatalf("second OpenMain: %v", err)
	}
}

func TestStopClosesARunningBurst(t *testing.T) {
	backend, _ := startedBackend(t)
	events, err := backend.Scan(context.Background())
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if err := backend.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	waitClosed(t, events)
}

func TestChannelsAreIndependent(t *testing.T) {
	backend, session := startedBackend(t)
	link := newFakeLink("peer-1", corebt.MaxMTU)
	session.connectFn = func(context.Context, string) (Link, error) { return link, nil }
	got, err := backend.Connect(context.Background(), ports.BluetoothCandidate{ID: "peer-1"})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer func() { _ = got.Close() }()

	main, err := got.OpenMain()
	if err != nil {
		t.Fatalf("OpenMain: %v", err)
	}
	pairing, err := got.OpenPairing()
	if err != nil {
		t.Fatalf("OpenPairing: %v", err)
	}

	fragments, err := corebt.Split([]byte("pair me"), corebt.ChannelPairing, 11, got.MTU())
	if err != nil {
		t.Fatalf("Split: %v", err)
	}
	for _, fragment := range fragments {
		link.in <- fragment
	}
	buf := make([]byte, 64)
	n, _, err := pairing.ReadFrom(buf)
	if err != nil {
		t.Fatalf("pairing ReadFrom: %v", err)
	}
	if string(buf[:n]) != "pair me" {
		t.Fatalf("pairing datagram: %q", buf[:n])
	}
	if _, err := main.WriteTo([]byte("main"), nil); err != nil {
		t.Fatalf("main WriteTo: %v", err)
	}
	select {
	case fragment := <-link.writes:
		if fragment[1] != byte(corebt.ChannelMain) {
			t.Fatalf("main channel marked as %d", fragment[1])
		}
	case <-time.After(time.Second):
		t.Fatal("no fragment reached the bearer")
	}
}

func TestLinkCloseIsIndependentOfTheSession(t *testing.T) {
	backend, session := startedBackend(t)
	link := newFakeLink("peer-1", corebt.MaxMTU)
	session.connectFn = func(context.Context, string) (Link, error) { return link, nil }
	got, err := backend.Connect(context.Background(), ports.BluetoothCandidate{ID: "peer-1"})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	if err := got.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	select {
	case <-link.closed:
	default:
		t.Fatal("the bearer stayed open")
	}
	if err := backend.Stop(); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

// startFastPoll returns a running backend that checks the radio state often.
func startFastPoll(t *testing.T) (*Backend, *fakePlatform, *fakeSession) {
	t.Helper()
	platform := newFakePlatform()
	backend := New(platform)
	backend.poll = 5 * time.Millisecond
	if err := backend.Start(context.Background(), ports.BluetoothConfig{}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = backend.Stop() })
	return backend, platform, platform.last()
}

// receiveCandidates reads n candidates from a burst.
func receiveCandidates(t *testing.T, events <-chan ports.BluetoothCandidate, n int) []ports.BluetoothCandidate {
	t.Helper()
	got := make([]ports.BluetoothCandidate, 0, n)
	deadline := time.After(2 * time.Second)
	for len(got) < n {
		select {
		case c, ok := <-events:
			if !ok {
				t.Fatalf("the burst closed after %d of %d candidates", len(got), n)
			}
			got = append(got, c)
		case <-deadline:
			t.Fatalf("received %d of %d candidates", len(got), n)
		}
	}
	return got
}

// waitClosed waits until a burst channel is closed.
func waitClosed(t *testing.T, events <-chan ports.BluetoothCandidate) {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case _, ok := <-events:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("the burst channel stayed open")
		}
	}
}

// TestCountersAndLogsStayBounded checks the counters of one link and the
// journal lines of the backend.
func TestCountersAndLogsStayBounded(t *testing.T) {
	platform := newFakePlatform()
	backend := New(platform)
	var out bytes.Buffer
	backend.SetLogger(slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelDebug})))

	if err := backend.Start(context.Background(), ports.BluetoothConfig{
		Metadata:  []byte{1, 0, 0},
		Advertise: true,
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = backend.Stop() })
	session := platform.last()
	if session == nil {
		t.Fatal("no session opened")
	}

	scanCtx, cancelScan := context.WithCancel(context.Background())
	events, err := backend.Scan(scanCtx)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	session.candidates <- Candidate{ID: "a4:c1:38:9f:12:6b", Metadata: []byte{1, 0, 0}}
	select {
	case <-events:
	case <-time.After(2 * time.Second):
		t.Fatal("no candidate within the burst")
	}
	cancelScan()
	deadline := time.Now().Add(2 * time.Second)
	for backend.Counters().ScanBurstsFinished == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}

	session.mu.Lock()
	session.connectFn = func(context.Context, string) (Link, error) {
		return newFakeLink("6ba7b810-9dad-11d1-80b4-00c04fd430c8", 244), nil
	}
	session.mu.Unlock()

	link, err := backend.Connect(context.Background(), ports.BluetoothCandidate{ID: "candidate-17"})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	_ = link.Close()

	counters := backend.Counters()
	if counters.ScanBurstsStarted != 1 || counters.ScanBurstsFinished != 1 {
		t.Errorf("scan burst counters are %+v", counters)
	}
	if counters.ScanCandidates != 1 {
		t.Errorf("candidate counter is %+v", counters)
	}
	if counters.SessionsStarted != 1 || counters.SessionsStopped != 0 {
		t.Errorf("session counters are %+v", counters)
	}
	if counters.LinksOpened != 1 || counters.LinksClosedLocal != 1 {
		t.Errorf("link counters are %+v", counters)
	}
	if counters.MTUBuckets[4] != 1 {
		t.Errorf("the 183..244 MTU bucket is %d, want 1", counters.MTUBuckets[4])
	}

	text := strings.ToLower(out.String())
	for _, value := range []string{
		"a4:c1:38:9f:12:6b",
		"6ba7b810-9dad-11d1-80b4-00c04fd430c8",
		"candidate-17",
	} {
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
