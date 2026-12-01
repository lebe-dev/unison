package bluetooth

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
	"github.com/lebe-dev/unison/internal/platformbluetooth"
)

// newCentralPair returns a started radio and a central over one fake graph.
func newCentralPair(t *testing.T, bus *fakeCentral, cfg Config) (*Radio, *Central) {
	t.Helper()
	radio := NewWithBus(bus, cfg)
	t.Cleanup(func() { _ = radio.Close() })
	if err := radio.Start(context.Background()); err != nil {
		t.Fatalf("radio start: %v", err)
	}
	central := NewCentral(radio)
	t.Cleanup(func() { _ = central.Close() })
	return radio, central
}

// validMetadata returns a canonical metadata record with one main tag.
func centralMetadata(t *testing.T) []byte {
	t.Helper()
	raw, err := corebt.EncodeMetadata(corebt.Metadata{
		Flags:    corebt.MetadataFlagMain,
		MainTags: []corebt.Tag{{1, 2, 3, 4, 5, 6, 7, 8}},
	})
	if err != nil {
		t.Fatalf("encode metadata: %v", err)
	}
	return raw
}

// awaitCandidate waits for one candidate of a burst.
func awaitCandidate(t *testing.T, events <-chan ports.BluetoothCandidate) ports.BluetoothCandidate {
	t.Helper()
	select {
	case candidate, ok := <-events:
		if !ok {
			t.Fatal("scan ended before a candidate")
		}
		return candidate
	case <-time.After(3 * time.Second):
		t.Fatal("no candidate")
		return ports.BluetoothCandidate{}
	}
}

// expectNoCandidate checks that a live burst offers nothing for a while.
func expectNoCandidate(t *testing.T, events <-chan ports.BluetoothCandidate) {
	t.Helper()
	select {
	case candidate, ok := <-events:
		if ok {
			t.Fatalf("unexpected candidate %q", candidate.ID)
		}
	case <-time.After(200 * time.Millisecond):
	}
}

// awaitClosed drains a burst until its channel closes.
func awaitScanClosed(t *testing.T, events <-chan ports.BluetoothCandidate) {
	t.Helper()
	timeout := time.After(3 * time.Second)
	for {
		select {
		case _, ok := <-events:
			if !ok {
				return
			}
		case <-timeout:
			t.Fatal("scan channel did not close")
		}
	}
}

// pollUntil waits until check accepts or the test fails.
func pollCentral(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not met")
}

// testClock is a controllable clock for the candidate lifetime.
type testClock struct {
	mu      sync.Mutex
	current time.Time
}

// now returns the current time of the clock.
func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.current
}

// advance moves the clock forward.
func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	c.current = c.current.Add(d)
	c.mu.Unlock()
}

func TestCentralScanEmitsCandidate(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	metadata := centralMetadata(t)
	device := bus.addDevice(centralDevicePath("AA:BB:CC:DD:EE:FF"), metadata)
	_, central := newCentralPair(t, bus, Config{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	candidate := awaitCandidate(t, events)
	if !bytes.Equal(candidate.Metadata, metadata) {
		t.Fatalf("metadata = %x", candidate.Metadata)
	}
	if !strings.HasPrefix(candidate.ID, "peer-") {
		t.Fatalf("candidate ID = %q", candidate.ID)
	}
	if candidate.Addr.String() != candidate.ID || candidate.Addr.Network() != "bluetooth" {
		t.Fatalf("candidate address = %q on %q", candidate.Addr.String(), candidate.Addr.Network())
	}
	for _, secret := range []string{"AA:BB", "AA_BB", "dev_", "/org/bluez"} {
		if strings.Contains(candidate.ID, secret) || strings.Contains(candidate.Addr.String(), secret) {
			t.Fatalf("candidate identity leaks %q", secret)
		}
	}

	discovery, filters, filter := bus.filtering()
	if !discovery {
		t.Fatal("discovery did not start")
	}
	if filters != 1 {
		t.Fatalf("discovery filters = %d", filters)
	}
	if transport, _ := filter["Transport"].Value().(string); transport != "le" {
		t.Fatalf("transport = %q", transport)
	}
	uuids, _ := filter["UUIDs"].Value().([]string)
	if len(uuids) != 1 || uuids[0] != corebt.ServiceUUID.String() {
		t.Fatalf("discovery UUIDs = %v", uuids)
	}
	if count := bus.callCount(ifaceAdapter + ".StartDiscovery"); count != 1 {
		t.Fatalf("StartDiscovery calls = %d", count)
	}

	cancel()
	awaitScanClosed(t, events)

	if count := bus.callCount(ifaceAdapter + ".StopDiscovery"); count != 1 {
		t.Fatalf("StopDiscovery calls = %d", count)
	}
	if discovery, filters, filter := bus.filtering(); discovery || filters != 2 || len(filter) != 0 {
		t.Fatalf("filter was not released: discovery=%v filters=%d filter=%v", discovery, filters, filter)
	}
	if count := bus.matchCount(); count != len(matchRules) {
		t.Fatalf("match rules = %d, want %d", count, len(matchRules))
	}
	if count := bus.signalCount(); count != 1 {
		t.Fatalf("signal subscriptions = %d", count)
	}
	if entry := central.candidateByPath(device.path); entry != nil {
		t.Fatalf("candidate survived the burst")
	}
}

func TestCentralScanDeduplicatesDevices(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	device := bus.addDevice(centralDevicePath("11:22:33:44:55:66"), centralMetadata(t))
	_, central := newCentralPair(t, bus, Config{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	awaitCandidate(t, events)

	device.setUUIDs([]string{corebt.ServiceUUID.String()})
	device.setResolved(true)
	device.setConnected(true)
	expectNoCandidate(t, events)

	if count := bus.callCount(bluezGattCharacteristic + ".ReadValue"); count != 1 {
		t.Fatalf("metadata reads = %d, want 1", count)
	}
}

func TestCentralSharedBursts(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	metadata := centralMetadata(t)
	bus.addDevice(centralDevicePath("00:11:22:33:44:55"), metadata)
	_, central := newCentralPair(t, bus, Config{})

	ctxA, cancelA := context.WithCancel(context.Background())
	defer cancelA()
	eventsA, err := central.Scan(ctxA)
	if err != nil {
		t.Fatalf("scan A: %v", err)
	}
	firstCandidate := awaitCandidate(t, eventsA)
	if firstCandidate.ID == "" {
		t.Fatal("empty candidate")
	}

	ctxB, cancelB := context.WithCancel(context.Background())
	defer cancelB()
	eventsB, err := central.Scan(ctxB)
	if err != nil {
		t.Fatalf("scan B: %v", err)
	}
	if shared := awaitCandidate(t, eventsB); shared.ID != firstCandidate.ID {
		t.Fatalf("second burst token = %q, want %q", shared.ID, firstCandidate.ID)
	}

	cancelA()
	awaitScanClosed(t, eventsA)
	if count := bus.callCount(ifaceAdapter + ".StopDiscovery"); count != 0 {
		t.Fatalf("StopDiscovery calls = %d, want 0", count)
	}
	if count := bus.callCount(ifaceAdapter + ".StartDiscovery"); count != 1 {
		t.Fatalf("StartDiscovery calls = %d, want 1", count)
	}

	second := bus.addDevice(centralDevicePath("00:11:22:33:44:66"), metadata)
	candidate := awaitCandidate(t, eventsB)
	if entry := central.candidateByPath(second.path); entry == nil || entry.token != candidate.ID {
		t.Fatalf("second device token = %q", candidate.ID)
	}

	cancelB()
	awaitScanClosed(t, eventsB)
	if count := bus.callCount(ifaceAdapter + ".StopDiscovery"); count != 1 {
		t.Fatalf("StopDiscovery calls = %d, want 1", count)
	}
}

func TestCentralProbeConcurrency(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	metadata := centralMetadata(t)
	for i := 0; i < 12; i++ {
		bus.addDevice(centralDevicePath("02:00:00:00:00:"+string(rune('a'+i))), metadata)
	}
	bus.mu.Lock()
	bus.readDelay = 20 * time.Millisecond
	bus.mu.Unlock()
	_, central := newCentralPair(t, bus, Config{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	pollCentral(t, func() bool {
		reads, _ := bus.readStats()
		return reads >= 12
	})
	reads, peak := bus.readStats()
	if peak > maxProbes {
		t.Fatalf("peak probes = %d, want at most %d", peak, maxProbes)
	}
	if peak < 2 {
		t.Fatalf("peak probes = %d, want concurrent probes", peak)
	}
	if reads != 12 {
		t.Fatalf("metadata reads = %d", reads)
	}
	cancel()
	awaitScanClosed(t, events)
}

func TestCentralCandidateCacheLimit(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	metadata := centralMetadata(t)
	for i := 0; i < 40; i++ {
		bus.addDevice(centralDevicePath("03:00:00:00:00:"+string(rune('a'+i))), metadata)
	}
	_, central := newCentralPair(t, bus, Config{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	pollCentral(t, func() bool {
		reads, _ := bus.readStats()
		central.cacheMu.Lock()
		size := len(central.cache)
		central.cacheMu.Unlock()
		return reads == 40 && size == maxCandidates
	})
	central.cacheMu.Lock()
	size := len(central.cache)
	tokens := len(central.tokens)
	central.cacheMu.Unlock()
	if size != maxCandidates || tokens != maxCandidates {
		t.Fatalf("cache holds %d entries and %d tokens", size, tokens)
	}
	cancel()
	awaitScanClosed(t, events)
}

func TestCentralCandidateExpiry(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	device := bus.addDevice(centralDevicePath("04:00:00:00:00:01"), centralMetadata(t))
	_, central := newCentralPair(t, bus, Config{})
	clock := &testClock{current: time.Now()}
	central.now = clock.now

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	candidate := awaitCandidate(t, events)

	clock.advance(candidateLifetime + time.Minute)
	if _, err := central.Connect(context.Background(), candidate.ID); !errors.Is(err, platformbluetooth.ErrCandidate) {
		t.Fatalf("expired token error = %v", err)
	}
	if entry := central.candidateByPath(device.path); entry != nil {
		t.Fatal("expired candidate kept")
	}
}

func TestCentralScanRedactsIdentities(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	bus.addDevice(centralDevicePath("AA:BB:CC:DD:EE:FF"), centralMetadata(t))
	_, central := newCentralPair(t, bus, Config{})

	logs := &bytes.Buffer{}
	central.SetLogger(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	candidate := awaitCandidate(t, events)
	cancel()
	awaitScanClosed(t, events)

	if !strings.Contains(logs.String(), "scan") {
		t.Fatalf("no scan logs: %s", logs.String())
	}
	for _, secret := range []string{"AA:BB", "AA_BB", "fake central peer", "/org/bluez", "dev_"} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("logs leak %q: %s", secret, logs.String())
		}
		if strings.Contains(candidate.ID, secret) {
			t.Fatalf("candidate leaks %q", secret)
		}
	}
}

func TestCentralScanUnavailable(t *testing.T) {
	ctx := context.Background()

	unsupported := newFakeCentral()
	_, central := newCentralPair(t, unsupported, Config{})
	if _, err := central.Scan(ctx); !errors.Is(err, ports.ErrBluetoothUnsupported) {
		t.Fatalf("missing adapter error = %v", err)
	}

	off := newFakeCentral()
	off.addAdapter("hci0", false)
	_, central = newCentralPair(t, off, Config{})
	if _, err := central.Scan(ctx); !errors.Is(err, ports.ErrBluetoothOff) {
		t.Fatalf("adapter off error = %v", err)
	}

	denied := newFakeCentral()
	denied.addAdapter("hci0", true)
	denied.failObjects("org.freedesktop.DBus.Error.AccessDenied")
	radio := NewWithBus(denied, Config{})
	t.Cleanup(func() { _ = radio.Close() })
	central = NewCentral(radio)
	t.Cleanup(func() { _ = central.Close() })
	if _, err := central.Scan(ctx); !errors.Is(err, ports.ErrBluetoothPermission) {
		t.Fatalf("permission error = %v", err)
	}
}

func TestCentralCancelledScan(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	_, central := newCentralPair(t, bus, Config{})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := central.Scan(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled scan error = %v", err)
	}
	if count := bus.callCount(ifaceAdapter + ".StartDiscovery"); count != 0 {
		t.Fatalf("StartDiscovery calls = %d", count)
	}
}

func TestCentralClose(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	bus.addDevice(centralDevicePath("05:00:00:00:00:01"), centralMetadata(t))
	_, central := newCentralPair(t, bus, Config{})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	awaitCandidate(t, events)

	if err := central.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	awaitScanClosed(t, events)
	if count := bus.callCount(ifaceAdapter + ".StopDiscovery"); count != 1 {
		t.Fatalf("StopDiscovery calls = %d", count)
	}
	if _, err := central.Scan(ctx); !errors.Is(err, errClosed) {
		t.Fatalf("scan after close error = %v", err)
	}
	if _, err := central.Connect(ctx, "peer-1"); !errors.Is(err, errClosed) {
		t.Fatalf("connect after close error = %v", err)
	}
}
