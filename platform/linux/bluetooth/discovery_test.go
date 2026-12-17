//go:build !windows

package bluetooth

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/internal/platformbluetooth"
)

func TestDiscoveryExistingAndNewDevices(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	metadata := centralMetadata(t)
	bus.addDevice(centralDevicePath("10:00:00:00:00:01"), metadata)
	central := newCentralPair(t, bus)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	existing := awaitCandidate(t, events)

	added := bus.addDevice(centralDevicePath("10:00:00:00:00:02"), metadata)
	fresh := awaitCandidate(t, events)

	if existing.ID == fresh.ID {
		t.Fatalf("both candidates use token %q", existing.ID)
	}
	if entry := central.candidateByPath(added.path); entry == nil || entry.token != fresh.ID {
		t.Fatalf("new device token = %q", fresh.ID)
	}
}

func TestDiscoveryIgnoresUnrelatedServices(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	metadata := centralMetadata(t)
	unrelatedUUID := "0000180d-0000-1000-8000-00805f9b34fb"

	bus.addDeviceWithUUIDs(centralDevicePath("20:00:00:00:00:01"), []string{unrelatedUUID}, metadata)

	bus.adapterName = "hci1"
	foreign := bus.addDevice(centralDevicePath("20:00:00:00:00:02"), metadata)
	bus.adapterName = "hci0"

	central := newCentralPair(t, bus)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}

	bus.addDeviceWithUUIDs(centralDevicePath("20:00:00:00:00:03"), []string{unrelatedUUID}, metadata)
	expectNoCandidate(t, events)

	valid := bus.addDevice(centralDevicePath("20:00:00:00:00:04"), metadata)
	candidate := awaitCandidate(t, events)
	if entry := central.candidateByPath(valid.path); entry == nil || entry.token != candidate.ID {
		t.Fatalf("valid device token = %q", candidate.ID)
	}
	if entry := central.candidateByPath(foreign.path); entry != nil {
		t.Fatal("device of another adapter was probed")
	}
}

func TestDiscoveryRejectsInvalidMetadata(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	valid := centralMetadata(t)

	oversize := make([]byte, corebt.MaxMetadataSize+1)
	oversize[0] = corebt.MetadataVersion
	badVersion := append([]byte(nil), valid...)
	badVersion[0] = corebt.MetadataVersion + 1
	inconsistent := []byte{corebt.MetadataVersion, corebt.MetadataFlagMain, 0, 0}
	truncated := []byte{corebt.MetadataVersion, 0, 0}

	bus.addDevice(centralDevicePath("30:00:00:00:00:01"), oversize)
	bus.addDevice(centralDevicePath("30:00:00:00:00:02"), badVersion)
	bus.addDevice(centralDevicePath("30:00:00:00:00:03"), inconsistent)
	bus.addDevice(centralDevicePath("30:00:00:00:00:04"), truncated)
	good := bus.addDevice(centralDevicePath("30:00:00:00:00:05"), valid)

	central := newCentralPair(t, bus)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}

	candidate := awaitCandidate(t, events)
	if entry := central.candidateByPath(good.path); entry == nil || entry.token != candidate.ID {
		t.Fatalf("valid device token = %q", candidate.ID)
	}
	pollCentral(t, func() bool {
		reads, _ := bus.readStats()
		return reads >= 5
	})
	expectNoCandidate(t, events)

	if size := candidateCacheSize(central); size != 1 {
		t.Fatalf("cache holds %d entries, want 1", size)
	}
}

// TestDiscoveryReleasesRejectedProbe checks that a probe releases the
// connection it opened when the peer cannot be accepted.
func TestDiscoveryReleasesRejectedProbe(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	valid := centralMetadata(t)
	invalid := append([]byte(nil), valid...)
	invalid[0] = corebt.MetadataVersion + 1

	rejected := bus.addDevice(centralDevicePath("31:00:00:00:00:01"), invalid)
	good := bus.addDevice(centralDevicePath("31:00:00:00:00:02"), valid)

	central := newCentralPair(t, bus)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	candidate := awaitCandidate(t, events)
	if entry := central.candidateByPath(good.path); entry == nil || entry.token != candidate.ID {
		t.Fatalf("valid device token = %q", candidate.ID)
	}

	pollCentral(t, func() bool {
		return bus.callCount(bluezDevice+".Disconnect") >= 2
	})
	for _, device := range []*centralDevice{rejected, good} {
		if device.isConnected() {
			t.Fatalf("the probe left %s connected", device.path)
		}
	}
	if count := bus.callCount(bluezDevice + ".Disconnect"); count != 2 {
		t.Fatalf("Disconnect calls = %d, want 2", count)
	}
}

func TestDiscoveryReleasesSession(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	bus.addDevice(centralDevicePath("40:00:00:00:00:01"), centralMetadata(t))
	central := newCentralPair(t, bus)

	ctx, cancel := context.WithCancel(context.Background())
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	awaitCandidate(t, events)
	cancel()
	awaitScanClosed(t, events)

	if count := bus.callCount(ifaceAdapter + ".StopDiscovery"); count != 1 {
		t.Fatalf("StopDiscovery calls = %d", count)
	}
	if discovery, _, _ := bus.filtering(); discovery {
		t.Fatal("discovery still running")
	}
	if count := bus.matchCount(); count != len(matchRules) {
		t.Fatalf("match rules = %d, want %d", count, len(matchRules))
	}
	if count := bus.signalCount(); count != 1 {
		t.Fatalf("signal subscriptions = %d", count)
	}
	if size := candidateCacheSize(central); size != 0 {
		t.Fatalf("cache holds %d entries", size)
	}

	bus.addDevice(centralDevicePath("40:00:00:00:00:02"), centralMetadata(t))
	expectNoCandidate(t, events)
}

func TestDiscoveryOwnerRestart(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	bus.addDevice(centralDevicePath("50:00:00:00:00:01"), centralMetadata(t))
	central := newCentralPair(t, bus)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	stale := awaitCandidate(t, events)

	bus.setOwner(false)
	awaitScanClosed(t, events)
	if size := candidateCacheSize(central); size != 0 {
		t.Fatalf("cache holds %d entries after the owner left", size)
	}
	if _, err := central.Connect(context.Background(), stale.ID); !errors.Is(err, platformbluetooth.ErrCandidate) {
		t.Fatalf("stale token error = %v", err)
	}

	bus.setOwner(true)
	var restarted <-chan ports.BluetoothCandidate
	pollCentral(t, func() bool {
		restarted, err = central.Scan(ctx)
		return err == nil
	})
	fresh := awaitCandidate(t, restarted)
	if fresh.ID == stale.ID {
		t.Fatalf("restarted scan reused token %q", stale.ID)
	}
}

func TestDiscoveryAdapterLoss(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	bus.addDevice(centralDevicePath("60:00:00:00:00:01"), centralMetadata(t))
	central := newCentralPair(t, bus)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	candidate := awaitCandidate(t, events)

	bus.removeAdapter("hci0")
	awaitScanClosed(t, events)
	if size := candidateCacheSize(central); size != 0 {
		t.Fatalf("cache holds %d entries after adapter loss", size)
	}
	if _, err := central.Connect(context.Background(), candidate.ID); !errors.Is(err, platformbluetooth.ErrCandidate) {
		t.Fatalf("candidate after adapter loss = %v", err)
	}
}

func TestDiscoveryAdapterOff(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	bus.addDevice(centralDevicePath("61:00:00:00:00:01"), centralMetadata(t))
	central := newCentralPair(t, bus)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	awaitCandidate(t, events)

	bus.setPowered(false)
	awaitScanClosed(t, events)
	if size := candidateCacheSize(central); size != 0 {
		t.Fatalf("cache holds %d entries after the adapter went off", size)
	}
	if count := bus.callCount(ifaceAdapter + ".StopDiscovery"); count != 1 {
		t.Fatalf("StopDiscovery calls = %d", count)
	}
}

func TestDiscoveryDeviceRemoval(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	metadata := centralMetadata(t)
	removed := bus.addDevice(centralDevicePath("70:00:00:00:00:01"), metadata)
	kept := bus.addDevice(centralDevicePath("70:00:00:00:00:02"), metadata)
	central := newCentralPair(t, bus)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	awaitCandidate(t, events)
	awaitCandidate(t, events)

	removedCandidate := central.candidateByPath(removed.path)
	keptCandidate := central.candidateByPath(kept.path)
	if removedCandidate == nil || keptCandidate == nil {
		t.Fatal("candidates were not cached")
	}

	removed.remove()
	pollCentral(t, func() bool { return central.candidateByPath(removed.path) == nil })
	if _, err := central.Connect(context.Background(), removedCandidate.token); !errors.Is(err, platformbluetooth.ErrCandidate) {
		t.Fatalf("removed device error = %v", err)
	}
	if _, err := central.Connect(context.Background(), keptCandidate.token); err != nil {
		t.Fatalf("kept device connect: %v", err)
	}

	bus.addDevice(centralDevicePath("70:00:00:00:00:03"), metadata)
	awaitCandidate(t, events)
}

func TestDiscoveryCancelDuringProbe(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	bus.addDevice(centralDevicePath("80:00:00:00:00:01"), centralMetadata(t))
	bus.mu.Lock()
	bus.readDelay = 2 * time.Second
	bus.mu.Unlock()
	central := newCentralPair(t, bus)

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	awaitScanClosed(t, events)
	elapsed := time.Since(start)
	if elapsed > time.Second {
		t.Fatalf("cancel took %v", elapsed)
	}
	if count := bus.callCount(ifaceAdapter + ".StopDiscovery"); count != 1 {
		t.Fatalf("StopDiscovery calls = %d", count)
	}
}

func TestDiscoveryFilterShared(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	bus.addDevice(centralDevicePath("90:00:00:00:00:01"), centralMetadata(t))
	central := newCentralPair(t, bus)

	ctxA, cancelA := context.WithCancel(context.Background())
	defer cancelA()
	ctxB, cancelB := context.WithCancel(context.Background())
	defer cancelB()

	eventsA, err := central.Scan(ctxA)
	if err != nil {
		t.Fatalf("scan A: %v", err)
	}
	awaitCandidate(t, eventsA)
	eventsB, err := central.Scan(ctxB)
	if err != nil {
		t.Fatalf("scan B: %v", err)
	}
	awaitCandidate(t, eventsB)

	if _, filters, _ := bus.filtering(); filters != 1 {
		t.Fatalf("filters = %d, want 1", filters)
	}
	cancelA()
	awaitScanClosed(t, eventsA)
	if count := bus.callCount(ifaceAdapter + ".StopDiscovery"); count != 0 {
		t.Fatalf("StopDiscovery calls = %d", count)
	}
	cancelB()
	awaitScanClosed(t, eventsB)
	if count := bus.callCount(ifaceAdapter + ".StopDiscovery"); count != 1 {
		t.Fatalf("StopDiscovery calls = %d", count)
	}
}

// candidateCacheSize returns the number of cached candidates.
func candidateCacheSize(central *Central) int {
	central.cacheMu.Lock()
	defer central.cacheMu.Unlock()
	return len(central.cache)
}

// TestDiscoveryRelevantDevice checks the adapter and service filter of a
// discovered device.
func TestDiscoveryRelevantDevice(t *testing.T) {
	adapter := fakeAdapterPath("hci0")
	service := []string{corebt.ServiceUUID.String()}
	cases := []struct {
		name  string
		props map[string]dbus.Variant
		want  bool
	}{
		{
			name: "matching",
			props: map[string]dbus.Variant{
				bluezPropAdapter: dbus.MakeVariant(adapter),
				bluezPropUUIDs:   dbus.MakeVariant(service),
			},
			want: true,
		},
		{
			name: "service in upper case",
			props: map[string]dbus.Variant{
				bluezPropAdapter: dbus.MakeVariant(adapter),
				bluezPropUUIDs:   dbus.MakeVariant([]string{strings.ToUpper(corebt.ServiceUUID.String())}),
			},
			want: true,
		},
		{
			name: "other adapter",
			props: map[string]dbus.Variant{
				bluezPropAdapter: dbus.MakeVariant(fakeAdapterPath("hci1")),
				bluezPropUUIDs:   dbus.MakeVariant(service),
			},
		},
		{
			name: "other service",
			props: map[string]dbus.Variant{
				bluezPropAdapter: dbus.MakeVariant(adapter),
				bluezPropUUIDs:   dbus.MakeVariant([]string{"0000180d-0000-1000-8000-00805f9b34fb"}),
			},
		},
		{
			name: "wrong UUID type",
			props: map[string]dbus.Variant{
				bluezPropAdapter: dbus.MakeVariant(adapter),
				bluezPropUUIDs:   dbus.MakeVariant("not a list"),
			},
		},
		{name: "empty"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := deviceRelevant(tc.props, adapter); got != tc.want {
				t.Fatalf("deviceRelevant = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestDiscoveryNameOwnerSignal(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	central := newCentralPair(t, bus)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	bus.emit(pathDBus, signalOwnerChanged, []any{"org.example", "1", ""})
	expectNoCandidate(t, events)
	if count := bus.callCount(ifaceAdapter + ".StopDiscovery"); count != 0 {
		t.Fatalf("StopDiscovery calls = %d", count)
	}

	bus.emit(pathDBus, signalOwnerChanged, []any{serviceName, "1", ""})
	awaitScanClosed(t, events)
}
