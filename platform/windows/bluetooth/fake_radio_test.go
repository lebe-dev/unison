package bluetooth

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/lebe-dev/unison/core/ports"
)

// fakeAdapter is one adapter of the fake graph.
type fakeAdapter struct {
	roles  Roles
	closes int
}

// Roles returns the configured roles.
func (a *fakeAdapter) Roles() Roles { return a.roles }

// Close counts the release.
func (a *fakeAdapter) Close() error {
	a.closes++
	return nil
}

// fakeRadio is one radio of the fake graph.
type fakeRadio struct {
	state  RadioState
	closes int
}

// State returns the configured state.
func (r *fakeRadio) State() RadioState { return r.state }

// Close counts the release.
func (r *fakeRadio) Close() error {
	r.closes++
	return nil
}

// fakeDevice is one adapter graph of the fake.
type fakeDevice struct {
	adapter Adapter
	radios  []RadioDevice
	label   string
	closes  int
}

// Adapter returns the configured adapter.
func (d *fakeDevice) Adapter() Adapter { return d.adapter }

// Radios returns the configured radios.
func (d *fakeDevice) Radios() []RadioDevice { return d.radios }

// Close counts the release.
func (d *fakeDevice) Close() error {
	d.closes++
	return nil
}

// fakeSource drives the radio layer with plain values.
type fakeSource struct {
	mu sync.Mutex

	devices   []Device
	access    Access
	accessErr error
	readErr   error
	watchErr  error

	reads    int
	watches  int
	requests int
	closes   int
	stops    int

	notify func()
}

// Read returns the snapshot of the current fake graph.
func (f *fakeSource) Read(context.Context) (snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	if f.readErr != nil {
		return snapshot{}, f.readErr
	}
	snapshot, _ := snapshotDevices(f.devices)
	return snapshot, nil
}

// Watch records the notify function.
func (f *fakeSource) Watch(_ context.Context, notify func()) (func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.watches++
	if f.watchErr != nil {
		return nil, f.watchErr
	}
	f.notify = notify
	return f.stop, nil
}

// stop forgets the notify function.
func (f *fakeSource) stop() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stops++
	f.notify = nil
}

// RequestAccess returns the configured access state.
func (f *fakeSource) RequestAccess(context.Context) (Access, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests++
	return f.access, f.accessErr
}

// Close counts the release.
func (f *fakeSource) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closes++
	return nil
}

// setDevices replaces the fake graph.
func (f *fakeSource) setDevices(devices ...Device) {
	f.mu.Lock()
	f.devices = devices
	f.mu.Unlock()
}

// setRadioState changes one radio of the graph.
func (f *fakeSource) setRadioState(index int, state RadioState) {
	f.mu.Lock()
	defer f.mu.Unlock()
	position := 0
	for _, device := range f.devices {
		if device == nil {
			continue
		}
		for _, radio := range device.Radios() {
			if position == index {
				if value, ok := radio.(*fakeRadio); ok {
					value.state = state
				}
				return
			}
			position++
		}
	}
}

// fire delivers one state notification.
func (f *fakeSource) fire() {
	f.mu.Lock()
	notify := f.notify
	f.mu.Unlock()
	if notify != nil {
		notify()
	}
}

// stats returns the call counters.
func (f *fakeSource) stats() (reads, watches, requests, closes, stops int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads, f.watches, f.requests, f.closes, f.stops
}

// fullRoles returns an adapter with both protocol roles.
func fullRoles() Roles {
	return Roles{LowEnergy: true, Central: true, Peripheral: true}
}

// newFakeDevice builds one graph. A nil roles value leaves the adapter absent.
func newFakeDevice(roles *Roles, states ...RadioState) (*fakeDevice, []*fakeRadio) {
	device := &fakeDevice{}
	if roles != nil {
		device.adapter = &fakeAdapter{roles: *roles}
	}
	radios := make([]*fakeRadio, 0, len(states))
	for _, state := range states {
		radio := &fakeRadio{state: state}
		radios = append(radios, radio)
		device.radios = append(device.radios, radio)
	}
	return device, radios
}

// newTestRadio returns a radio over the fake source.
func newTestRadio(t *testing.T, source source) *Radio {
	t.Helper()
	radio := newRadio(source)
	t.Cleanup(func() { _ = radio.Close() })
	return radio
}

// waitRadioState waits until the cached state satisfies want.
func waitRadioState(t *testing.T, radio *Radio, want func(ports.BluetoothState) bool) ports.BluetoothState {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if state := radio.State(); want(state) {
			return state
		}
		time.Sleep(5 * time.Millisecond)
	}
	state := radio.State()
	t.Fatalf("state did not arrive: %+v", state)
	return state
}

// waitSignal waits for one state change notification.
func waitSignal(t *testing.T, changed <-chan struct{}) {
	t.Helper()
	select {
	case <-changed:
	case <-time.After(2 * time.Second):
		t.Fatal("no state change notification")
	}
}

// drainSignal drops a pending state change notification.
func drainSignal(changed <-chan struct{}) {
	for {
		select {
		case <-changed:
		default:
			return
		}
	}
}
