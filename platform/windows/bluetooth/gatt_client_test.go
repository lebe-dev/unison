//go:build !btspike

package bluetooth

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
)

func TestGATTClientRejectsNilLink(t *testing.T) {
	if _, err := newGATTClient(context.Background(), nil, "peer-1"); !errors.Is(err, corebt.ErrLinkLost) {
		t.Fatalf("new client with nil link = %v, want ErrLinkLost", err)
	}
}

func TestGATTClientControlFailureClosesTheLink(t *testing.T) {
	link := newFakeClientLink(517)
	link.setWriteError(errors.New("AA:BB:CC:DD:EE:FF native failure"))

	_, err := newGATTClient(context.Background(), link, "peer-1")
	if !errors.Is(err, corebt.ErrLinkLost) {
		t.Fatalf("new client error = %v, want ErrLinkLost", err)
	}
	if errors.Is(err, context.Canceled) {
		t.Fatalf("native failure was mapped to context cancellation: %v", err)
	}
	for _, secret := range []string{"AA:BB", "native failure"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error %q carries %q", err, secret)
		}
	}
	select {
	case <-link.LinkLost():
	default:
		t.Fatal("the link was not closed after the failed control report")
	}
}

func TestGATTClientWriteFailureStopsTheLink(t *testing.T) {
	link := newFakeClientLink(517)
	client, err := newGATTClient(context.Background(), link, "peer-1")
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	defer func() { _ = client.Close() }()

	link.setWriteError(errors.New("AA:BB:CC:DD:EE:FF native failure"))
	err = client.WriteFragment(context.Background(), []byte{0x01})
	if !errors.Is(err, corebt.ErrLinkLost) {
		t.Fatalf("write error = %v, want ErrLinkLost", err)
	}
	for _, secret := range []string{"AA:BB", "native failure"} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error %q carries %q", err, secret)
		}
	}
	if _, err := client.ReadFragment(context.Background()); !errors.Is(err, corebt.ErrLinkLost) {
		t.Fatalf("read after failed write = %v, want ErrLinkLost", err)
	}
}

func TestGATTClientMapsErrors(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want error
	}{
		{name: "nil", err: nil, want: nil},
		{name: "canceled", err: context.Canceled, want: context.Canceled},
		{name: "connect timeout", err: errConnectTimeout, want: ports.ErrBluetoothBusy},
		{name: "peer busy", err: errPeerBusy, want: ports.ErrBluetoothBusy},
		{name: "missing service", err: errServiceMissing, want: corebt.ErrLinkLost},
		{name: "missing characteristic", err: errCharacteristicMissing, want: corebt.ErrLinkLost},
		{name: "gatt status", err: errGATTStatus, want: corebt.ErrLinkLost},
		{name: "unknown native failure", err: errors.New("native failure"), want: corebt.ErrLinkLost},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := mapClientError(test.err)
			if test.want == nil {
				if got != nil {
					t.Fatalf("mapClientError = %v, want nil", got)
				}
				return
			}
			if !errors.Is(got, test.want) {
				t.Fatalf("mapClientError = %v, want %v", got, test.want)
			}
			if strings.Contains(got.Error(), "native failure") {
				t.Fatalf("mapped error %q exposes the native error", got)
			}
		})
	}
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

func TestGATTClientReadStopsOnContext(t *testing.T) {
	link := newFakeClientLink(517)
	client, err := newGATTClient(context.Background(), link, "peer-1")
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	defer func() { _ = client.Close() }()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.ReadFragment(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled read error = %v, want context.Canceled", err)
	}

	link.downlink <- []byte{0x42}
	value, err := client.ReadFragment(context.Background())
	if err != nil {
		t.Fatalf("read after canceled read: %v", err)
	}
	if !bytes.Equal(value, []byte{0x42}) {
		t.Fatalf("read value = %x, want 42", value)
	}
}

func TestGATTClientClosedDownlinkIsLinkLost(t *testing.T) {
	link := newFakeClientLink(517)
	client, err := newGATTClient(context.Background(), link, "peer-1")
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	defer func() { _ = client.Close() }()

	close(link.downlink)
	if _, err := client.ReadFragment(context.Background()); !errors.Is(err, corebt.ErrLinkLost) {
		t.Fatalf("read of a closed downlink = %v, want ErrLinkLost", err)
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
