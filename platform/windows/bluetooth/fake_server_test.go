//go:build !btspike

package bluetooth

import (
	"context"
	"sync"
	"testing"
	"time"
)

// fakeNotify is one notification the fake platform accepted.
type fakeNotify struct {
	ref   clientRef
	kind  Characteristic
	value []byte
	done  func(error)
}

// fakeServerPlatform drives the peripheral with plain values.
type fakeServerPlatform struct {
	mu sync.Mutex

	model   serviceModel
	events  serverEvents
	started bool
	closed  bool

	startErr     error
	advertiseErr error
	modes        []advertisementMode
	status       advertisementStatus
	changed      chan struct{}

	modeStatus   func(advertisementMode) advertisementStatus
	intermediate []advertisementStatus

	pending     []fakeNotify
	delivered   [][]byte
	inflight    int
	maxInflight int

	startCount int
	stopCount  int
	closeCount int
}

// newFakePlatform returns a fake with a stopped advertisement.
func newFakePlatform() *fakeServerPlatform {
	return &fakeServerPlatform{
		status:  advertisementStopped,
		changed: make(chan struct{}, 1),
	}
}

// Start records the service tree and the core callbacks.
func (f *fakeServerPlatform) Start(_ context.Context, model serviceModel, events serverEvents) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.startErr != nil {
		return f.startErr
	}
	f.model = model
	f.events = events
	f.started = true
	f.closed = false
	return nil
}

// Notify records a notification and keeps its completion for the test.
func (f *fakeServerPlatform) Notify(ref clientRef, kind Characteristic, value []byte, done func(error)) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.started || f.closed {
		return ErrPeripheralClosed
	}
	f.inflight++
	if f.inflight > f.maxInflight {
		f.maxInflight = f.inflight
	}
	f.pending = append(f.pending, fakeNotify{
		ref:   ref,
		kind:  kind,
		value: append([]byte(nil), value...),
		done:  done,
	})
	return nil
}

// StartAdvertising records one mode and applies the configured status.
func (f *fakeServerPlatform) StartAdvertising(_ context.Context, mode advertisementMode) error {
	f.mu.Lock()
	f.startCount++
	f.modes = append(f.modes, mode)
	if f.advertiseErr != nil {
		err := f.advertiseErr
		f.mu.Unlock()
		return err
	}
	status := advertisementStarted
	if f.modeStatus != nil {
		status = f.modeStatus(mode)
	}
	sequence := append([]advertisementStatus(nil), f.intermediate...)
	if len(sequence) > 0 {
		f.status = sequence[0]
		sequence = sequence[1:]
	} else {
		f.status = status
	}
	f.mu.Unlock()
	f.signal()

	if len(sequence) > 0 || f.currentStatus() != status {
		go func() {
			for _, step := range sequence {
				time.Sleep(10 * time.Millisecond)
				f.setStatus(step)
			}
			if f.currentStatus() != status {
				time.Sleep(10 * time.Millisecond)
				f.setStatus(status)
			}
		}()
	}
	return nil
}

// StopAdvertising counts a stop.
func (f *fakeServerPlatform) StopAdvertising() error {
	f.mu.Lock()
	f.stopCount++
	f.mu.Unlock()
	return nil
}

// AdvertisementStatus returns the current status.
func (f *fakeServerPlatform) AdvertisementStatus() advertisementStatus {
	return f.currentStatus()
}

// AdvertisementChanged returns the status change channel.
func (f *fakeServerPlatform) AdvertisementChanged() <-chan struct{} { return f.changed }

// Close records the release.
func (f *fakeServerPlatform) Close() error {
	f.mu.Lock()
	f.closed = true
	f.started = false
	f.closeCount++
	f.mu.Unlock()
	return nil
}

// currentStatus returns the status under the lock.
func (f *fakeServerPlatform) currentStatus() advertisementStatus {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status
}

// setStatus stores a new advertisement status and signals.
func (f *fakeServerPlatform) setStatus(status advertisementStatus) {
	f.mu.Lock()
	f.status = status
	f.mu.Unlock()
	f.signal()
}

// signal wakes the advertisement waiter.
func (f *fakeServerPlatform) signal() {
	select {
	case f.changed <- struct{}{}:
	default:
	}
}

// completeOne completes the oldest pending notification.
func (f *fakeServerPlatform) completeOne(err error) {
	f.mu.Lock()
	if len(f.pending) == 0 {
		f.mu.Unlock()
		return
	}
	notify := f.pending[0]
	f.pending = f.pending[1:]
	f.inflight--
	f.delivered = append(f.delivered, notify.value)
	f.mu.Unlock()
	if notify.done != nil {
		notify.done(err)
	}
}

// pendingCount returns the number of notifications in flight.
func (f *fakeServerPlatform) pendingCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.pending)
}

// deliveredCount returns the number of completed notifications.
func (f *fakeServerPlatform) deliveredCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.delivered)
}

// deliveredValues returns a copy of the completed notification values.
func (f *fakeServerPlatform) deliveredValues() [][]byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	values := make([][]byte, len(f.delivered))
	copy(values, f.delivered)
	return values
}

// totalNotifications returns the number of accepted notifications.
func (f *fakeServerPlatform) totalNotifications() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.pending) + len(f.delivered)
}

// maxInFlight returns the largest number of concurrent notifications.
func (f *fakeServerPlatform) maxInFlight() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.maxInflight
}

// modeList returns a copy of the advertisement modes.
func (f *fakeServerPlatform) modeList() []advertisementMode {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]advertisementMode(nil), f.modes...)
}

// raiseRead delivers one read request.
func (f *fakeServerPlatform) raiseRead(ref clientRef, offset, length int) ([]byte, error) {
	return f.events.Read(ref, offset, length)
}

// raiseWrite delivers one write request.
func (f *fakeServerPlatform) raiseWrite(ref clientRef, kind Characteristic, value []byte, offset int, withResponse bool) WriteOutcome {
	return f.events.Write(ref, kind, value, offset, withResponse)
}

// raiseSubscribed delivers one subscription change.
func (f *fakeServerPlatform) raiseSubscribed(ref clientRef, subscribed bool, size int) {
	f.events.Subscribed(ref, subscribed, size)
}

// raiseSize delivers one notification size change.
func (f *fakeServerPlatform) raiseSize(ref clientRef, size int) {
	f.events.NotificationSizeChanged(ref, size)
}

// raiseSessionClosed delivers one session close.
func (f *fakeServerPlatform) raiseSessionClosed(ref clientRef) {
	f.events.SessionClosed(ref)
}

// newServer returns a running peripheral over the fake.
func newServer(t *testing.T, cfg PeripheralConfig) (*Peripheral, *fakeServerPlatform) {
	t.Helper()
	fake := newFakePlatform()
	peripheral := newPeripheral(fake, cfg)
	t.Cleanup(func() { _ = peripheral.Close() })
	if err := peripheral.Start(context.Background()); err != nil {
		t.Fatalf("start: %v", err)
	}
	return peripheral, fake
}

// testRef returns one client reference.
func testRef(id string, gen uint64) clientRef {
	return clientRef{id: id, gen: gen}
}

// waitFor waits until condition holds.
func waitFor(t *testing.T, what string, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("condition did not hold: %s", what)
}

// fastAdvertisement shortens the advertisement timings for a test.
func fastAdvertisement(t *testing.T) {
	t.Helper()
	oldStart, oldPoll, oldRetry, oldAttempts := advertisementStartTimeout, advertisementPollInterval, advertisementRetryDelay, advertisementAttempts
	oldWatch, oldRestart := advertisementWatchInterval, advertisementRestartDelay
	advertisementStartTimeout = 300 * time.Millisecond
	advertisementPollInterval = 5 * time.Millisecond
	advertisementRetryDelay = time.Millisecond
	advertisementAttempts = 2
	advertisementWatchInterval = 10 * time.Millisecond
	advertisementRestartDelay = time.Millisecond
	t.Cleanup(func() {
		advertisementStartTimeout, advertisementPollInterval, advertisementRetryDelay, advertisementAttempts = oldStart, oldPoll, oldRetry, oldAttempts
		advertisementWatchInterval, advertisementRestartDelay = oldWatch, oldRestart
	})
}
