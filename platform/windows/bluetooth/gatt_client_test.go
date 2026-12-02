//go:build !btspike

package bluetooth

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
)

// requireReport checks that the first control write reports the payload.
func requireReport(t *testing.T, control [][]byte, want int) {
	t.Helper()
	if len(control) != 1 {
		t.Fatalf("control writes = %d, want 1", len(control))
	}
	got, err := corebt.DecodeMTUReport(control[0])
	if err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if got != want {
		t.Fatalf("report payload = %d, want %d", got, want)
	}
}

func TestGATTClientMTU23(t *testing.T) {
	link := newFakeClientLink(23)
	client, err := newGATTClient(context.Background(), link, "peer-1")
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	defer func() { _ = client.Close() }()

	if got := client.MTU(); got != 20 {
		t.Fatalf("payload = %d, want 20", got)
	}
	_, control := link.written()
	requireReport(t, control, 20)
}

func TestGATTClientMTU517(t *testing.T) {
	link := newFakeClientLink(517)
	client, err := newGATTClient(context.Background(), link, "peer-1")
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	defer func() { _ = client.Close() }()

	if got := client.MTU(); got != 512 {
		t.Fatalf("payload = %d, want 512", got)
	}
	_, control := link.written()
	requireReport(t, control, 512)
}

func TestGATTClientMTUChange(t *testing.T) {
	link := newFakeClientLink(517)
	client, err := newGATTClient(context.Background(), link, "peer-1")
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	defer func() { _ = client.Close() }()

	if got := client.MTU(); got != 512 {
		t.Fatalf("payload = %d, want 512", got)
	}

	link.setMTU(100)
	pollUntil(t, func() bool { return client.MTU() == 97 })

	link.setMTU(517)
	time.Sleep(50 * time.Millisecond)
	if got := client.MTU(); got != 97 {
		t.Fatalf("payload after a larger MTU = %d, want 97", got)
	}
}

func TestGATTClientMissingService(t *testing.T) {
	central, platform := newFakeCentral(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	platform.watcher.emit(advertisement{address: 0x7001, service: true})
	candidate := awaitCandidate(t, events)

	platform.mu.Lock()
	platform.connectErr = errServiceMissing
	platform.mu.Unlock()

	if _, err := central.Connect(context.Background(), candidate.ID); !errors.Is(err, corebt.ErrLinkLost) {
		t.Fatalf("missing service error = %v", err)
	}
	if entry := central.candidateByToken(candidate.ID); entry != nil {
		t.Fatal("candidate survived a missing service")
	}

	cancel()
	awaitScanClosed(t, events)
}

func TestGATTClientConnectTimeout(t *testing.T) {
	central, platform := newFakeCentral(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	platform.watcher.emit(advertisement{address: 0x7002, service: true})
	candidate := awaitCandidate(t, events)

	platform.mu.Lock()
	platform.connectBlock = true
	platform.mu.Unlock()

	connectCtx, connectCancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer connectCancel()
	if _, err := central.Connect(connectCtx, candidate.ID); !errors.Is(err, ports.ErrBluetoothBusy) {
		t.Fatalf("connect timeout error = %v", err)
	}

	cancel()
	awaitScanClosed(t, events)
}

func TestGATTClientLateNotificationAfterClose(t *testing.T) {
	link := newFakeClientLink(517)
	client, err := newGATTClient(context.Background(), link, "peer-1")
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	link.downlink <- []byte{0x01}
	value, err := client.ReadFragment(context.Background())
	if value != nil {
		t.Fatalf("late value = %x", value)
	}
	if !errors.Is(err, corebt.ErrClosed) {
		t.Fatalf("late notification error = %v", err)
	}
}

func TestGATTClientFragments(t *testing.T) {
	link := newFakeClientLink(100)
	client, err := newGATTClient(context.Background(), link, "peer-1")
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	defer func() { _ = client.Close() }()

	if got := client.MTU(); got != 97 {
		t.Fatalf("payload = %d, want 97", got)
	}

	fragment := bytes.Repeat([]byte{0xA5}, 64)
	if err := client.WriteFragment(context.Background(), fragment); err != nil {
		t.Fatalf("write fragment: %v", err)
	}
	uplink, _ := link.written()
	if len(uplink) != 1 || !bytes.Equal(uplink[0], fragment) {
		t.Fatalf("uplink = %x", uplink)
	}

	inbound := bytes.Repeat([]byte{0x5A}, 40)
	link.downlink <- inbound
	value, err := client.ReadFragment(context.Background())
	if err != nil {
		t.Fatalf("read fragment: %v", err)
	}
	if !bytes.Equal(value, inbound) {
		t.Fatalf("downlink = %x", value)
	}

	if err := client.WriteFragment(context.Background(), bytes.Repeat([]byte{0}, 98)); !errors.Is(err, corebt.ErrFragmentTooLarge) {
		t.Fatalf("oversize fragment error = %v", err)
	}
}

func TestGATTClientLinkLost(t *testing.T) {
	link := newFakeClientLink(517)
	client, err := newGATTClient(context.Background(), link, "peer-1")
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	defer func() { _ = client.Close() }()

	link.lose()
	pollUntil(t, func() bool {
		_, err := client.ReadFragment(context.Background())
		return errors.Is(err, corebt.ErrLinkLost)
	})
}
