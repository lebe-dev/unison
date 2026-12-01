//go:build !windows

package bluetooth

import (
	"bytes"
	"context"
	"errors"
	"net"
	"testing"
	"time"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/internal/platformbluetooth"
)

// reportState returns one supported radio state for the daemon checks.
func wantSupported(t *testing.T, backend *Backend) ports.BluetoothState {
	t.Helper()
	state := backend.Capability()
	if !state.Supported {
		t.Fatalf("capability is %+v", state)
	}
	if state.Adapter != ports.AdapterOn || state.Permission != ports.PermissionGranted {
		t.Fatalf("capability is %+v", state)
	}
	return state
}

func TestBackendContracts(t *testing.T) {
	bus := newLinkBus(t, true)
	backend := NewBackendWithBus(bus, Config{})
	t.Cleanup(func() { _ = backend.Close() })

	var port ports.Bluetooth = backend
	if _, ok := port.(ports.BluetoothCapability); !ok {
		t.Fatal("the backend has no capability")
	}
	if _, ok := port.(ports.BluetoothStateNotifier); !ok {
		t.Fatal("the backend has no state notifier")
	}
	if _, ok := port.(corebt.Reporter); !ok {
		t.Fatal("the backend reports no counters")
	}
}

func TestBackendCapabilityDoesNotSubscribe(t *testing.T) {
	bus := newLinkBus(t, true)
	backend := NewBackendWithBus(bus, Config{})
	t.Cleanup(func() { _ = backend.Close() })

	state := backend.Capability()
	if !state.Supported || state.Adapter != ports.AdapterOn {
		t.Fatalf("capability is %+v", state)
	}
	if count := bus.signalCount(); count != 0 {
		t.Fatalf("the capability opened %d subscriptions", count)
	}
	if count := bus.matchCount(); count != 0 {
		t.Fatalf("the capability added %d match rules", count)
	}
}

func TestBackendWithoutAdapter(t *testing.T) {
	bus := newFakeBridge()
	backend := NewBackendWithBus(bus, Config{})
	t.Cleanup(func() { _ = backend.Close() })

	state := backend.Capability()
	if state.Supported {
		t.Fatalf("a bus without an adapter is supported: %+v", state)
	}
	if state.Detail != detailNoAdapter {
		t.Fatalf("detail = %q", state.Detail)
	}
	err := backend.Start(context.Background(), ports.BluetoothConfig{})
	if !errors.Is(err, ports.ErrBluetoothUnsupported) {
		t.Fatalf("start without an adapter = %v", err)
	}
}

func TestBackendRefusesAnUnusableRadio(t *testing.T) {
	cases := map[string]struct {
		prepare func(*fakeBridge)
		want    error
	}{
		"adapter off": {
			prepare: func(bus *fakeBridge) { bus.setPowered(false) },
			want:    ports.ErrBluetoothOff,
		},
		"permission denied": {
			prepare: func(bus *fakeBridge) { bus.failObjects("org.freedesktop.DBus.Error.AccessDenied") },
			want:    ports.ErrBluetoothPermission,
		},
	}
	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			bus := newFakeBridge()
			bus.addAdapter("hci0", true)
			testCase.prepare(bus)
			backend := NewBackendWithBus(bus, Config{})
			t.Cleanup(func() { _ = backend.Close() })

			err := backend.Start(context.Background(), ports.BluetoothConfig{Metadata: []byte{1, 0, 0}})
			if !errors.Is(err, testCase.want) {
				t.Fatalf("start = %v, want %v", err, testCase.want)
			}
			if len(bus.managerCalls(ifaceGattManager+".RegisterApplication")) != 0 {
				t.Fatal("an unusable radio registered the application")
			}
		})
	}
}

func TestBackendStartValidatesMetadata(t *testing.T) {
	bus := newLinkBus(t, true)
	backend := NewBackendWithBus(bus, Config{})
	t.Cleanup(func() { _ = backend.Close() })

	err := backend.Start(context.Background(), ports.BluetoothConfig{
		Metadata: make([]byte, corebt.MaxMetadataSize+1),
	})
	if !errors.Is(err, platformbluetooth.ErrConfig) {
		t.Fatalf("over-limit metadata = %v", err)
	}
}

func TestBackendStartFailureIsRetryable(t *testing.T) {
	bus := newLinkBus(t, true)
	bus.setRegisterFailures("org.bluez.Error.Failed", "")
	backend := NewBackendWithBus(bus, Config{})
	t.Cleanup(func() { _ = backend.Close() })

	err := backend.Start(context.Background(), ports.BluetoothConfig{Metadata: []byte{1, 0, 0}})
	if !errors.Is(err, ports.ErrBluetoothBusy) {
		t.Fatalf("failed registration = %v", err)
	}
	if count := bus.exportCount(); count != 0 {
		t.Fatalf("a failed registration left %d exported interfaces", count)
	}

	bus.setRegisterFailures("", "")
	if err := backend.Start(context.Background(), ports.BluetoothConfig{Metadata: []byte{1, 0, 0}}); err != nil {
		t.Fatalf("retry after a failed registration: %v", err)
	}
}

func TestBackendRepeatedStartStop(t *testing.T) {
	bus := newLinkBus(t, true)
	bus.addDevice(centralDevicePath("AA:BB:CC:DD:EE:FF"), centralMetadata(t))
	backend := NewBackendWithBus(bus, Config{})
	t.Cleanup(func() { _ = backend.Close() })
	cfg := ports.BluetoothConfig{Metadata: centralMetadata(t), Advertise: true}

	for round := 0; round < 3; round++ {
		if err := backend.Start(context.Background(), cfg); err != nil {
			t.Fatalf("start %d: %v", round, err)
		}
		if err := backend.Start(context.Background(), cfg); !errors.Is(err, ports.ErrBluetoothBusy) {
			t.Fatalf("second start %d = %v", round, err)
		}
		if err := backend.UpdateMetadata(centralMetadata(t)); err != nil {
			t.Fatalf("update metadata %d: %v", round, err)
		}
		if err := backend.Stop(); err != nil {
			t.Fatalf("stop %d: %v", round, err)
		}
		if _, err := backend.Accept(context.Background()); !errors.Is(err, platformbluetooth.ErrSession) {
			t.Fatalf("accept after stop %d = %v", round, err)
		}
		if _, err := backend.Scan(context.Background()); !errors.Is(err, platformbluetooth.ErrSession) {
			t.Fatalf("scan after stop %d = %v", round, err)
		}
	}

	if got := len(bus.managerCalls(ifaceGattManager + ".RegisterApplication")); got != 3 {
		t.Fatalf("the application was registered %d times", got)
	}
	if got := len(bus.managerCalls(ifaceGattManager + ".UnregisterApplication")); got != 3 {
		t.Fatalf("the application was unregistered %d times", got)
	}
	if got := len(bus.managerCalls(ifaceAdvertisingManager + ".RegisterAdvertisement")); got != 3 {
		t.Fatalf("the advertisement was registered %d times", got)
	}
	if count := bus.signalCount(); count != 1 {
		t.Fatalf("the stopped backend left %d signal subscriptions", count)
	}
	if count := bus.matchCount(); count != len(matchRules) {
		t.Fatalf("the stopped backend left %d match rules", count)
	}
}

func TestBackendMetadataUpdateReachesTheApplication(t *testing.T) {
	bus := newLinkBus(t, true)
	backend := NewBackendWithBus(bus, Config{})
	t.Cleanup(func() { _ = backend.Close() })
	metadata := centralMetadata(t)
	if err := backend.Start(context.Background(), ports.BluetoothConfig{Metadata: metadata, Advertise: true}); err != nil {
		t.Fatalf("start: %v", err)
	}

	updated := []byte{corebt.MetadataVersion, 0, 0}
	if err := backend.UpdateMetadata(updated); err != nil {
		t.Fatalf("update metadata: %v", err)
	}
	object, ok := bus.exported(peripheralMetadataPath).(*peripheralCharacteristicObject)
	if !ok {
		t.Fatal("the metadata characteristic is not exported")
	}
	value, dbusErr := object.ReadValue(testReadOptions(0))
	if dbusErr != nil {
		t.Fatalf("read metadata: %v", dbusErr)
	}
	if !bytes.Equal(value, updated) {
		t.Fatalf("metadata value = %x, want %x", value, updated)
	}
}

func TestBackendStateNotifierReportsTheServiceLoss(t *testing.T) {
	bus := newLinkBus(t, true)
	backend := NewBackendWithBus(bus, Config{})
	t.Cleanup(func() { _ = backend.Close() })
	if err := backend.Start(context.Background(), ports.BluetoothConfig{Metadata: centralMetadata(t)}); err != nil {
		t.Fatalf("start: %v", err)
	}
	wantSupported(t, backend)

	drainChanged(backend.StateChanged())
	bus.setOwner(false)
	waitChanged(t, backend.StateChanged())

	state := backend.State()
	if state.Supported {
		t.Fatalf("the radio survived the service loss: %+v", state)
	}
	if state.Detail != detailNoOwner {
		t.Fatalf("detail = %q", state.Detail)
	}
}

func TestBackendCloseReleasesTheRadio(t *testing.T) {
	bus := newLinkBus(t, true)
	backend := NewBackendWithBus(bus, Config{})
	if err := backend.Start(context.Background(), ports.BluetoothConfig{Metadata: centralMetadata(t)}); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := backend.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := backend.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	if !bus.isClosed() {
		t.Fatal("the bus stayed open")
	}
	if count := bus.matchCount(); count != 0 {
		t.Fatalf("the closed backend left %d match rules", count)
	}
	if err := backend.Start(context.Background(), ports.BluetoothConfig{}); !errors.Is(err, corebt.ErrClosed) && !errors.Is(err, ports.ErrBluetoothUnsupported) {
		t.Fatalf("start after close = %v", err)
	}
}

// TestSessionScanEndsWhenDiscoveryStops covers a discovery session that BlueZ
// ends on its own: the wait reports the end and a later burst starts again.
func TestSessionScanEndsWhenDiscoveryStops(t *testing.T) {
	bus := newFakeBridge()
	bus.addAdapter("hci0", true)
	session := linkSession(t, bus, centralMetadata(t))

	closed := make(chan ports.BluetoothCandidate)
	close(closed)
	session.mu.Lock()
	session.scanEvents = closed
	session.scanCancel = func() {}
	session.mu.Unlock()

	if _, err := session.NextCandidate(time.Second); !errors.Is(err, corebt.ErrClosed) {
		t.Fatalf("candidate wait = %v", err)
	}
	if err := session.StartScan(); err != nil {
		t.Fatalf("restart the scan: %v", err)
	}
	session.mu.Lock()
	restarted := session.scanEvents != nil
	session.mu.Unlock()
	if !restarted {
		t.Fatal("the restarted scan has no session")
	}
}

// TestSessionScanKeepsANewerSession checks that the end of an old candidate
// channel does not clear a session that started meanwhile.
func TestSessionScanKeepsANewerSession(t *testing.T) {
	bus := newFakeBridge()
	bus.addAdapter("hci0", true)
	session := linkSession(t, bus, centralMetadata(t))

	old := make(chan ports.BluetoothCandidate)
	newer := make(chan ports.BluetoothCandidate)
	session.mu.Lock()
	session.scanEvents = newer
	session.scanCancel = func() {}
	session.mu.Unlock()

	session.endScan(old)

	session.mu.Lock()
	kept := session.scanEvents == newer
	session.mu.Unlock()
	if !kept {
		t.Fatal("the end of an old scan cleared the running session")
	}
}

func TestBackendScanDeliversTheAdvertisedPeer(t *testing.T) {
	bus := newLinkBus(t, true)
	metadata := centralMetadata(t)
	bus.addDevice(centralDevicePath("AA:BB:CC:DD:EE:FF"), metadata)
	backend := NewBackendWithBus(bus, Config{})
	t.Cleanup(func() { _ = backend.Close() })
	if err := backend.Start(context.Background(), ports.BluetoothConfig{Metadata: metadata, Advertise: true}); err != nil {
		t.Fatalf("start: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := backend.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	candidate := awaitCandidate(t, events)
	if candidate.Addr.Network() != "bluetooth" {
		t.Fatalf("candidate address = %q", candidate.Addr.Network())
	}
	if !bytes.Equal(candidate.Metadata, metadata) {
		t.Fatalf("candidate metadata = %x", candidate.Metadata)
	}
	cancel()
	awaitScanClosed(t, events)
	waitCounters(t, backend, func(counters corebt.Counters) bool {
		return counters.ScanBurstsStarted == 1 && counters.ScanBurstsFinished == 1
	})
}

func TestBackendCountersFollowTheSession(t *testing.T) {
	_, backend, _ := newLinkBackend(t, true)
	central := linkConnect(t, backend)
	defer func() { _ = central.Close() }()
	peripheral := linkAccept(t, backend)
	defer func() { _ = peripheral.Close() }()

	waitCounters(t, backend, func(counters corebt.Counters) bool {
		return counters.LinksOpened == 2
	})
	counters := backend.Counters()
	if counters.SessionsStarted != 1 {
		t.Fatalf("session counters = %+v", counters)
	}
	if counters.MTUBuckets[0] != 2 {
		t.Fatalf("the 20 byte bucket = %d, want 2", counters.MTUBuckets[0])
	}
}

// waitCounters waits until the counters match.
func waitCounters(t *testing.T, backend *Backend, ready func(corebt.Counters) bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ready(backend.Counters()) {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatalf("counters did not match: %+v", backend.Counters())
}

func TestBackendStopClosesLinks(t *testing.T) {
	_, backend, _ := newLinkBackend(t, true)
	central := linkConnect(t, backend)
	defer func() { _ = central.Close() }()
	peripheral := linkAccept(t, backend)
	defer func() { _ = peripheral.Close() }()

	centralConn := linkMain(t, central)
	peripheralConn := linkMain(t, peripheral)
	result := make(chan error, 2)
	read := func(conn net.PacketConn) {
		buf := make([]byte, 64)
		_, _, err := conn.ReadFrom(buf)
		result <- err
	}
	go read(centralConn)
	go read(peripheralConn)
	time.Sleep(20 * time.Millisecond)

	if err := backend.Stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	for index := 0; index < 2; index++ {
		select {
		case err := <-result:
			if err == nil {
				t.Fatalf("read %d returned after the session stop", index)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("read %d survived the session stop", index)
		}
	}
}
