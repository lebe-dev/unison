//go:build !btspike

package bluetooth

import (
	"context"
	"errors"
	"testing"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
)

// startAdvertisement starts a peripheral over a configured fake.
func startAdvertisement(t *testing.T, cfg PeripheralConfig, configure func(*fakeServerPlatform)) (*Peripheral, *fakeServerPlatform) {
	t.Helper()
	fake := newFakePlatform()
	if configure != nil {
		configure(fake)
	}
	peripheral := newPeripheral(fake, cfg)
	t.Cleanup(func() { _ = peripheral.Close() })
	if err := peripheral.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	return peripheral, fake
}

// TestAdvertisementPayload publishes the service in a discoverable and
// connectable advertisement.
func TestAdvertisementPayload(t *testing.T) {
	fastAdvertisement(t)
	peripheral, fake := startAdvertisement(t, PeripheralConfig{Advertise: true}, nil)

	result := peripheral.advertisementResult()
	if result.mode != defaultAdvertisementMode {
		t.Fatalf("mode = %+v, want %+v", result.mode, defaultAdvertisementMode)
	}
	if result.status != advertisementStarted || result.fallback {
		t.Fatalf("advertisement = %+v, want started without fallback", result)
	}
	modes := fake.modeList()
	if len(modes) != 1 || modes[0] != defaultAdvertisementMode {
		t.Fatalf("advertised modes = %+v, want the default", modes)
	}
	fake.mu.Lock()
	model := fake.model
	fake.mu.Unlock()
	if model.UUID != corebt.ServiceUUID {
		t.Fatalf("advertised service = %s, want %s", model.UUID, corebt.ServiceUUID)
	}
}

// TestAdvertisementWaitsForStarted ignores an immediate aborted status and
// waits for the later started status.
func TestAdvertisementWaitsForStarted(t *testing.T) {
	fastAdvertisement(t)
	peripheral, _ := startAdvertisement(t, PeripheralConfig{Advertise: true}, func(fake *fakeServerPlatform) {
		fake.intermediate = []advertisementStatus{advertisementAborted}
	})
	if result := peripheral.advertisementResult(); result.status != advertisementStarted {
		t.Fatalf("advertisement = %+v, want started after the abort", result)
	}
}

// TestAdvertisementFallsBackWithoutName retries without discoverable data when
// the default advertisement drops data.
func TestAdvertisementFallsBackWithoutName(t *testing.T) {
	fastAdvertisement(t)
	peripheral, fake := startAdvertisement(t, PeripheralConfig{Advertise: true}, func(fake *fakeServerPlatform) {
		fake.modeStatus = func(mode advertisementMode) advertisementStatus {
			if mode.Discoverable {
				return advertisementStartedWithoutData
			}
			return advertisementStarted
		}
	})

	result := peripheral.advertisementResult()
	if result.mode != fallbackAdvertisementMode || !result.fallback {
		t.Fatalf("advertisement = %+v, want the fallback mode", result)
	}
	modes := fake.modeList()
	if len(modes) != 2 || modes[0] != defaultAdvertisementMode || modes[1] != fallbackAdvertisementMode {
		t.Fatalf("advertised modes = %+v, want default then fallback", modes)
	}
}

// TestPeripheralStartFailureAllowsRetry reports a service registration that
// fails, then accepts a later retry.
func TestPeripheralStartFailureAllowsRetry(t *testing.T) {
	fastAdvertisement(t)
	fake := newFakePlatform()
	fake.startErr = errors.New("no radio")
	peripheral := newPeripheral(fake, PeripheralConfig{Advertise: true})
	t.Cleanup(func() { _ = peripheral.Close() })

	if err := peripheral.Start(context.Background()); err == nil {
		t.Fatal("a failed advertisement start was accepted")
	}
	fake.mu.Lock()
	fake.startErr = nil
	fake.mu.Unlock()
	if err := peripheral.Start(context.Background()); err != nil {
		t.Fatalf("retry start: %v", err)
	}
}

// TestAdvertisementStartFailureTriesEveryMode checks that a failing
// StartAdvertising is retried for both modes and that the peripheral is not
// marked live.
func TestAdvertisementStartFailureTriesEveryMode(t *testing.T) {
	fastAdvertisement(t)
	fake := newFakePlatform()
	fake.advertiseErr = errors.New("advertising failed")
	peripheral := newPeripheral(fake, PeripheralConfig{Advertise: true})
	t.Cleanup(func() { _ = peripheral.Close() })

	if err := peripheral.Start(context.Background()); err == nil {
		t.Fatal("a failing advertisement start was accepted")
	}
	fake.mu.Lock()
	attempts := fake.startCount
	modes := append([]advertisementMode(nil), fake.modes...)
	fake.mu.Unlock()
	if attempts != 2*advertisementAttempts {
		t.Fatalf("advertising attempts = %d, want %d", attempts, 2*advertisementAttempts)
	}
	if len(modes) == 0 || modes[0] != defaultAdvertisementMode || modes[len(modes)-1] != fallbackAdvertisementMode {
		t.Fatalf("advertised modes = %+v", modes)
	}
	if peripheral.live.Load() {
		t.Fatal("a failed advertisement was marked live")
	}
}

// TestAdvertisementRestartsAfterStop republishes the service after the
// platform stops the advertisement.
func TestAdvertisementRestartsAfterStop(t *testing.T) {
	fastAdvertisement(t)
	_, fake := startAdvertisement(t, PeripheralConfig{Advertise: true}, nil)
	waitFor(t, "first start", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return fake.startCount == 1
	})
	fake.setStatus(advertisementStopped)
	waitFor(t, "restart", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return fake.startCount >= 2
	})
}

// TestAdvertisementRestartsAfterSession closes the link and restarts the
// advertisement when a session ends.
func TestAdvertisementRestartsAfterSession(t *testing.T) {
	fastAdvertisement(t)
	_, fake := startAdvertisement(t, PeripheralConfig{Advertise: true}, nil)
	fake.raiseSessionClosed(testRef("device-restart", 1))
	waitFor(t, "restart after session", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return fake.startCount >= 2
	})
}

// TestAdvertisementDisabledDoesNotStart leaves the radio untouched when the
// advertisement is off.
func TestAdvertisementDisabledDoesNotStart(t *testing.T) {
	_, fake := newServer(t, PeripheralConfig{Advertise: false})
	if modes := fake.modeList(); len(modes) != 0 {
		t.Fatalf("advertised modes = %+v, want none", modes)
	}
}
