//go:build !btspike

package bluetooth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/lebe-dev/unison/internal/platformbluetooth"
)

func TestDiscoveryMainAdvertisement(t *testing.T) {
	central, platform := newFakeCentral(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}

	platform.watcher.emit(advertisement{address: 0x1111, service: true})
	candidate := awaitCandidate(t, events)
	if candidate.ID != "peer-1" {
		t.Fatalf("candidate ID = %q", candidate.ID)
	}
	if !bytes.Equal(candidate.Metadata, platform.metadata) {
		t.Fatalf("metadata = %x", candidate.Metadata)
	}
	if candidate.Addr.String() != candidate.ID || candidate.Addr.Network() != "bluetooth" {
		t.Fatalf("address = %q on %q", candidate.Addr.String(), candidate.Addr.Network())
	}

	cancel()
	awaitScanClosed(t, events)
}

func TestDiscoveryScanResponseOnly(t *testing.T) {
	central, platform := newFakeCentral(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}

	platform.watcher.emit(advertisement{address: 0x2222, service: false})
	expectNoCandidate(t, events)

	platform.watcher.emit(advertisement{address: 0x2222, service: true})
	candidate := awaitCandidate(t, events)
	if candidate.ID != "peer-1" {
		t.Fatalf("candidate ID = %q", candidate.ID)
	}

	cancel()
	awaitScanClosed(t, events)
}

func TestDiscoveryFilterMiss(t *testing.T) {
	central, platform := newFakeCentral(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}

	platform.watcher.emit(advertisement{address: 0x3333, service: false})
	expectNoCandidate(t, events)
	if probes := platform.probes(); probes != 0 {
		t.Fatalf("probes = %d, want 0", probes)
	}

	cancel()
	awaitScanClosed(t, events)
}

func TestDiscoveryDuplicateAdvertisements(t *testing.T) {
	central, platform := newFakeCentral(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}

	platform.watcher.emit(advertisement{address: 0x4444, service: true})
	platform.watcher.emit(advertisement{address: 0x4444, service: true})
	candidate := awaitCandidate(t, events)
	if candidate.ID != "peer-1" {
		t.Fatalf("candidate ID = %q", candidate.ID)
	}
	if probes := platform.probes(); probes != 1 {
		t.Fatalf("probes = %d, want 1", probes)
	}

	platform.watcher.emit(advertisement{address: 0x4444, service: true})
	expectNoCandidate(t, events)

	cancel()
	awaitScanClosed(t, events)
}

func TestCentralSharedBursts(t *testing.T) {
	central, platform := newFakeCentral(t)

	ctxA, cancelA := context.WithCancel(context.Background())
	defer cancelA()
	eventsA, err := central.Scan(ctxA)
	if err != nil {
		t.Fatalf("scan A: %v", err)
	}
	if starts, _ := platform.watcher.counts(); starts != 1 {
		t.Fatalf("watcher starts = %d, want 1", starts)
	}

	ctxB, cancelB := context.WithCancel(context.Background())
	defer cancelB()
	eventsB, err := central.Scan(ctxB)
	if err != nil {
		t.Fatalf("scan B: %v", err)
	}
	if starts, _ := platform.watcher.counts(); starts != 1 {
		t.Fatalf("watcher starts = %d, want 1", starts)
	}

	cancelA()
	awaitScanClosed(t, eventsA)
	if _, stops := platform.watcher.counts(); stops != 0 {
		t.Fatalf("watcher stops = %d, want 0", stops)
	}

	cancelB()
	awaitScanClosed(t, eventsB)
	if _, stops := platform.watcher.counts(); stops != 1 {
		t.Fatalf("watcher stops = %d, want 1", stops)
	}
}

func TestCentralCandidateCacheLimit(t *testing.T) {
	central, platform := newFakeCentral(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}

	for i := 0; i < 40; i++ {
		platform.watcher.emit(advertisement{address: 0x5000 + uint64(i), service: true})
	}
	pollUntil(t, func() bool {
		probes := platform.probes()
		central.cacheMu.Lock()
		size := len(central.cache)
		central.cacheMu.Unlock()
		return probes == 40 && size == maxCandidates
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
	central, platform := newFakeCentral(t)
	clock := &fakeClock{current: time.Now()}
	central.now = clock.now

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}

	platform.watcher.emit(advertisement{address: 0x6000, service: true})
	candidate := awaitCandidate(t, events)

	clock.advance(candidateLifetime + time.Minute)
	if _, err := central.Connect(context.Background(), candidate.ID); !errors.Is(err, platformbluetooth.ErrCandidate) {
		t.Fatalf("expired token error = %v", err)
	}

	cancel()
	awaitScanClosed(t, events)
}

func TestCentralRedactsIdentities(t *testing.T) {
	central, platform := newFakeCentral(t)

	logs := &bytes.Buffer{}
	central.SetLogger(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}

	address := uint64(0xAABBCCDDEEFF)
	platform.watcher.emit(advertisement{address: address, service: true})
	candidate := awaitCandidate(t, events)

	secrets := []string{
		fmt.Sprintf("%d", address),
		fmt.Sprintf("%x", address),
		fmt.Sprintf("%X", address),
		"AA:BB:CC:DD:EE:FF",
	}
	for _, secret := range secrets {
		if strings.Contains(candidate.ID, secret) || strings.Contains(candidate.Addr.String(), secret) {
			t.Fatalf("candidate leaks %q", secret)
		}
		if strings.Contains(strings.ToLower(logs.String()), strings.ToLower(secret)) {
			t.Fatalf("logs leak %q: %s", secret, logs.String())
		}
	}
	if !strings.Contains(logs.String(), "scan") {
		t.Fatalf("no scan logs: %s", logs.String())
	}

	cancel()
	awaitScanClosed(t, events)
}

func TestCentralRefusesUnknownToken(t *testing.T) {
	central, platform := newFakeCentral(t)
	if _, err := central.Connect(context.Background(), "peer-99"); !errors.Is(err, platformbluetooth.ErrCandidate) {
		t.Fatalf("connect with an unknown token = %v, want ErrCandidate", err)
	}
	platform.mu.Lock()
	connects := platform.connectCalls
	platform.mu.Unlock()
	if connects != 0 {
		t.Fatalf("an unknown token reached the platform: %d connects", connects)
	}
}

func TestCentralIgnoresZeroAddress(t *testing.T) {
	central, platform := newFakeCentral(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}

	platform.watcher.emit(advertisement{address: 0, service: true})
	expectNoCandidate(t, events)
	if probes := platform.probes(); probes != 0 {
		t.Fatalf("zero address probe = %d", probes)
	}

	cancel()
	awaitScanClosed(t, events)
}

func TestCentralDropsInvalidMetadataProbe(t *testing.T) {
	central, platform := newFakeCentral(t)
	platform.metadata = []byte("invalid metadata")
	logs := &bytes.Buffer{}
	central.SetLogger(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}

	address := uint64(0xAABBCCDDEEFF)
	platform.watcher.emit(advertisement{address: address, service: true})
	expectNoCandidate(t, events)
	pollUntil(t, func() bool { return platform.probes() == 1 })
	pollUntil(t, func() bool { return strings.Contains(logs.String(), "invalid metadata") })
	for _, secret := range []string{fmt.Sprintf("%d", address), fmt.Sprintf("%x", address), "AA:BB"} {
		if strings.Contains(strings.ToLower(logs.String()), strings.ToLower(secret)) {
			t.Fatalf("logs leak %q: %s", secret, logs.String())
		}
	}

	cancel()
	awaitScanClosed(t, events)
}

func TestCentralRetriesAFailedProbeAfterCooldown(t *testing.T) {
	central, platform := newFakeCentral(t)
	clock := &fakeClock{current: time.Now()}
	central.now = clock.now
	platform.probeErr = errors.New("probe failed")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}

	const address = uint64(0x7777)
	platform.watcher.emit(advertisement{address: address, service: true})
	expectNoCandidate(t, events)
	pollUntil(t, func() bool { return platform.probes() == 1 })

	platform.watcher.emit(advertisement{address: address, service: true})
	expectNoCandidate(t, events)
	if probes := platform.probes(); probes != 1 {
		t.Fatalf("probes during cooldown = %d, want 1", probes)
	}

	clock.advance(probeCooldown + time.Second)
	platform.mu.Lock()
	platform.probeErr = nil
	platform.mu.Unlock()
	platform.watcher.emit(advertisement{address: address, service: true})
	candidate := awaitCandidate(t, events)
	if candidate.ID != "peer-1" {
		t.Fatalf("candidate ID = %q, want peer-1", candidate.ID)
	}
	if probes := platform.probes(); probes != 2 {
		t.Fatalf("probes after cooldown = %d, want 2", probes)
	}

	cancel()
	awaitScanClosed(t, events)
}

func TestCentralLogsProbeFailureWithoutIdentity(t *testing.T) {
	central, platform := newFakeCentral(t)
	platform.probeErr = errors.New("AA:BB:CC:DD:EE:FF native failure")
	logs := &bytes.Buffer{}
	central.SetLogger(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}

	address := uint64(0xAABBCCDDEEFF)
	platform.watcher.emit(advertisement{address: address, service: true})
	expectNoCandidate(t, events)
	pollUntil(t, func() bool { return strings.Contains(logs.String(), "metadata probe failed") })
	for _, secret := range []string{"AA:BB", fmt.Sprintf("%d", address), fmt.Sprintf("%x", address)} {
		if strings.Contains(strings.ToLower(logs.String()), strings.ToLower(secret)) {
			t.Fatalf("logs leak %q: %s", secret, logs.String())
		}
	}

	cancel()
	awaitScanClosed(t, events)
}

func TestCentralIgnoresLocalAndDialed(t *testing.T) {
	central, platform := newFakeCentral(t)
	local := uint64(0x0A0B0C0D0E0F)
	platform.local = local

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}

	platform.watcher.emit(advertisement{address: local, service: true})
	expectNoCandidate(t, events)
	if probes := platform.probes(); probes != 0 {
		t.Fatalf("local adapter probe = %d", probes)
	}

	remote := uint64(0x111213141516)
	platform.watcher.emit(advertisement{address: remote, service: true})
	candidate := awaitCandidate(t, events)

	peer, err := central.Connect(context.Background(), candidate.ID)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = peer.Close() }()

	platform.watcher.emit(advertisement{address: remote, service: true})
	expectNoCandidate(t, events)

	cancel()
	awaitScanClosed(t, events)
}
