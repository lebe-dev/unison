//go:build !btspike

package bluetooth

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
)

// TestPeripheralSubscriptionCreatesALink creates the link on the first
// subscription and keeps its peer label stable.
func TestPeripheralSubscriptionCreatesALink(t *testing.T) {
	peripheral, fake := newServer(t, PeripheralConfig{Advertise: false})
	ref := testRef("device-subscribe", 1)

	fake.raiseSubscribed(ref, true, 100)
	link, err := peripheral.Accept(time.Second)
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	if link.ID() != "peer-1" {
		t.Fatalf("link id = %q, want peer-1", link.ID())
	}
	if got := link.MTU(); got != corebt.MinMTU {
		t.Fatalf("default mtu = %d, want %d", got, corebt.MinMTU)
	}

	// A second subscription of the same generation does not create a link.
	fake.raiseSubscribed(ref, true, 100)
	if _, err := peripheral.Accept(0); !errors.Is(err, ErrPeripheralTimeout) {
		t.Fatalf("second accept = %v, want timeout", err)
	}

	if err := link.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := link.Send(CharacteristicDownlink, []byte{1}); !errors.Is(err, ErrPeripheralClosed) {
		t.Fatalf("send after close = %v, want closed", err)
	}
}

// TestPeripheralLateCallbackIgnored ignores a callback from a closed
// generation and starts a new link for a newer generation.
func TestPeripheralLateCallbackIgnored(t *testing.T) {
	peripheral, fake := newServer(t, PeripheralConfig{Advertise: false})
	first := testRef("device-late", 1)

	fake.raiseSubscribed(first, true, 100)
	link, err := peripheral.Accept(time.Second)
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	fake.raiseSubscribed(first, false, 0)

	if _, err := fake.raiseRead(first, 0, 0); err == nil {
		t.Fatal("a read from the closed generation was served")
	}
	fake.raiseSubscribed(first, true, 100)
	if _, err := peripheral.Accept(0); !errors.Is(err, ErrPeripheralTimeout) {
		t.Fatalf("late subscription accept = %v, want timeout", err)
	}

	second := testRef("device-late", 2)
	fake.raiseSubscribed(second, true, 100)
	next, err := peripheral.Accept(time.Second)
	if err != nil {
		t.Fatalf("accept second: %v", err)
	}
	if next.ID() == link.ID() {
		t.Fatalf("new generation reused the label %q", next.ID())
	}
}

// TestPeripheralNotificationSize enforces the hard notification limit and
// lowers it when the platform reports a smaller size.
func TestPeripheralNotificationSize(t *testing.T) {
	peripheral, fake := newServer(t, PeripheralConfig{Advertise: false})
	ref := testRef("device-size", 1)
	fake.raiseSubscribed(ref, true, 50)
	link, err := peripheral.Accept(time.Second)
	if err != nil {
		t.Fatalf("accept: %v", err)
	}

	if err := link.Send(CharacteristicDownlink, make([]byte, 60)); !errors.Is(err, ErrPeripheralValue) {
		t.Fatalf("oversize notification = %v, want value error", err)
	}
	if err := link.Send(CharacteristicDownlink, make([]byte, 40)); err != nil {
		t.Fatalf("notification: %v", err)
	}

	fake.raiseSize(ref, 20)
	if err := link.Send(CharacteristicDownlink, make([]byte, 40)); !errors.Is(err, ErrPeripheralValue) {
		t.Fatalf("notification above lowered limit = %v, want value error", err)
	}
	if err := link.Send(CharacteristicDownlink, make([]byte, 20)); err != nil {
		t.Fatalf("notification at lowered limit: %v", err)
	}
}

// TestPeripheralCreditWindow keeps at most two notifications in flight and
// drops the oldest queued value on overflow.
func TestPeripheralCreditWindow(t *testing.T) {
	peripheral, fake := newServer(t, PeripheralConfig{
		Advertise:      false,
		Credits:        2,
		QueueDatagrams: 4,
	})
	ref := testRef("device-credit", 1)
	fake.raiseSubscribed(ref, true, 200)
	link, err := peripheral.Accept(time.Second)
	if err != nil {
		t.Fatalf("accept: %v", err)
	}

	values := make([][]byte, 10)
	for i := range values {
		values[i] = []byte{byte(i + 1)}
	}
	for _, value := range values[:2] {
		if err := link.Send(CharacteristicDownlink, value); err != nil {
			t.Fatalf("send: %v", err)
		}
	}
	waitFor(t, "two notifications", func() bool { return fake.totalNotifications() == 2 })

	for _, value := range values[2:] {
		if err := link.Send(CharacteristicDownlink, value); err != nil {
			t.Fatalf("send: %v", err)
		}
	}

	deadline := time.Now().Add(2 * time.Second)
	for fake.deliveredCount() < 6 && time.Now().Before(deadline) {
		if fake.pendingCount() > 0 {
			fake.completeOne(nil)
		} else {
			time.Sleep(2 * time.Millisecond)
		}
	}
	if got := fake.deliveredCount(); got != 6 {
		t.Fatalf("delivered = %d, want 6", got)
	}
	if got := fake.maxInFlight(); got > 2 {
		t.Fatalf("max in flight = %d, want at most 2", got)
	}

	delivered := fake.deliveredValues()
	want := [][]byte{
		values[0], values[1],
		values[6], values[7], values[8], values[9],
	}
	for index := range want {
		if !bytes.Equal(delivered[index], want[index]) {
			t.Fatalf("delivered[%d] = %v, want %v", index, delivered[index], want[index])
		}
	}
}

// TestPeripheralSessionClosedClosesLink closes the logical link when the
// Windows session ends.
func TestPeripheralSessionClosedClosesLink(t *testing.T) {
	peripheral, fake := newServer(t, PeripheralConfig{Advertise: false})
	ref := testRef("device-session", 1)
	fake.raiseSubscribed(ref, true, 100)
	link, err := peripheral.Accept(time.Second)
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	fake.raiseSessionClosed(ref)
	if err := link.Send(CharacteristicDownlink, []byte{1}); !errors.Is(err, ErrPeripheralClosed) {
		t.Fatalf("send after session close = %v, want closed", err)
	}
}

// TestPeripheralContextCancelCloses closes the peripheral when the caller
// context ends.
func TestPeripheralContextCancelCloses(t *testing.T) {
	fake := newFakePlatform()
	peripheral := newPeripheral(fake, PeripheralConfig{Advertise: false})
	ctx, cancel := context.WithCancel(context.Background())
	if err := peripheral.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	cancel()
	waitFor(t, "close on context", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return fake.closed
	})
	if err := peripheral.Start(context.Background()); !errors.Is(err, ErrPeripheralClosed) {
		t.Fatalf("start after cancel = %v, want closed", err)
	}
}

// TestPeripheralStartIsBusy refuses a second Start on the same backend.
func TestPeripheralStartIsBusy(t *testing.T) {
	peripheral, _ := newServer(t, PeripheralConfig{Advertise: false})
	if err := peripheral.Start(context.Background()); !errors.Is(err, ports.ErrBluetoothBusy) {
		t.Fatalf("second start = %v, want busy", err)
	}
}

// TestPeripheralCloseIdempotent releases the platform once.
func TestPeripheralCloseIdempotent(t *testing.T) {
	peripheral, fake := newServer(t, PeripheralConfig{Advertise: false})
	if err := peripheral.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if err := peripheral.Close(); err != nil {
		t.Fatalf("second close: %v", err)
	}
	fake.mu.Lock()
	closes := fake.closeCount
	fake.mu.Unlock()
	if closes != 1 {
		t.Fatalf("platform closes = %d, want 1", closes)
	}
}

// TestPeripheralRedaction keeps the device identifier and payload out of the
// link label and the error text.
func TestPeripheralRedaction(t *testing.T) {
	peripheral, fake := newServer(t, PeripheralConfig{Advertise: false})
	id := "AA:BB:CC:DD:EE:FF"
	ref := testRef(id, 1)
	fake.raiseSubscribed(ref, true, 100)
	link, err := peripheral.Accept(time.Second)
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	if link.ID() != "peer-1" || link.String() != "peer-1" {
		t.Fatalf("link label = %q/%q, want peer-1", link.ID(), link.String())
	}
	if strings.Contains(fmt.Sprint(link), id) {
		t.Fatal("the link label carries the device identifier")
	}
	if err := link.Send(CharacteristicUplink, []byte{1}); err == nil {
		t.Fatal("a non-notifying characteristic was accepted")
	} else if strings.Contains(err.Error(), id) {
		t.Fatal("the error carries the device identifier")
	}
	if err := peripheral.SetMetadata(make([]byte, 300)); err == nil {
		t.Fatal("oversize metadata was accepted")
	} else if strings.Contains(err.Error(), id) {
		t.Fatal("the metadata error carries the device identifier")
	}
}
