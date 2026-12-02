//go:build !btspike

package bluetooth

import (
	"bytes"
	"context"
	"sync"
	"testing"
	"time"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
)

// fakeWatcher is one advertisement watcher of the fake platform.
type fakeWatcher struct {
	mu      sync.Mutex
	deliver func(advertisement)
	starts  int
	stops   int
	closed  bool
}

// Start records the delivery function.
func (w *fakeWatcher) Start(_ context.Context, deliver func(advertisement)) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.deliver = deliver
	w.starts++
	w.closed = false
	return nil
}

// Stop forgets the delivery function.
func (w *fakeWatcher) Stop() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.stops++
	w.closed = true
	w.deliver = nil
}

// emit delivers one advertisement to the running watcher.
func (w *fakeWatcher) emit(ad advertisement) {
	w.mu.Lock()
	deliver := w.deliver
	closed := w.closed
	w.mu.Unlock()
	if deliver != nil && !closed {
		deliver(ad)
	}
}

// counts returns the start and stop counters.
func (w *fakeWatcher) counts() (starts, stops int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.starts, w.stops
}

// fakePlatform drives the central without WinRT.
type fakePlatform struct {
	mu sync.Mutex

	watcher  *fakeWatcher
	local    uint64
	metadata []byte
	probeErr error

	probeCalls     int
	probeAddresses []uint64

	connectCalls int
	connectErr   error
	connectBlock bool
	link         clientLink
}

// NewWatcher returns the shared fake watcher.
func (p *fakePlatform) NewWatcher() (watcher, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.watcher == nil {
		p.watcher = &fakeWatcher{}
	}
	return p.watcher, nil
}

// Probe returns the configured metadata.
func (p *fakePlatform) Probe(_ context.Context, address uint64) ([]byte, error) {
	p.mu.Lock()
	p.probeCalls++
	p.probeAddresses = append(p.probeAddresses, address)
	err := p.probeErr
	metadata := bytes.Clone(p.metadata)
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return metadata, nil
}

// Connect returns the configured link.
func (p *fakePlatform) Connect(ctx context.Context, _ uint64) (clientLink, error) {
	p.mu.Lock()
	p.connectCalls++
	err := p.connectErr
	block := p.connectBlock
	link := p.link
	p.mu.Unlock()

	if block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	if link == nil {
		return nil, corebt.ErrLinkLost
	}
	return link, nil
}

// LocalAddress returns the configured adapter address.
func (p *fakePlatform) LocalAddress(context.Context) (uint64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.local, nil
}

// Close frees nothing.
func (p *fakePlatform) Close() error { return nil }

// probes returns the number of probes and the probed addresses.
func (p *fakePlatform) probes() (int, []uint64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.probeCalls, append([]uint64(nil), p.probeAddresses...)
}

// fakeClientLink is one GATT link of the fake platform.
type fakeClientLink struct {
	mu sync.Mutex

	mtu        int
	mtuChanges chan int
	downlink   chan []byte
	control    chan []byte
	lost       chan struct{}
	lostOnce   sync.Once

	uplink        [][]byte
	controlWrites [][]byte
	writeErr      error
}

// newFakeClientLink returns a link with the given ATT MTU.
func newFakeClientLink(mtu int) *fakeClientLink {
	return &fakeClientLink{
		mtu:        mtu,
		mtuChanges: make(chan int, 4),
		downlink:   make(chan []byte, 8),
		control:    make(chan []byte, 8),
		lost:       make(chan struct{}),
	}
}

// MTU returns the configured ATT MTU.
func (l *fakeClientLink) MTU() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.mtu
}

// MTUChanged returns the MTU change channel.
func (l *fakeClientLink) MTUChanged() <-chan int { return l.mtuChanges }

// Downlink returns the downlink channel.
func (l *fakeClientLink) Downlink() <-chan []byte { return l.downlink }

// Control returns the control channel.
func (l *fakeClientLink) Control() <-chan []byte { return l.control }

// LinkLost returns the lost channel.
func (l *fakeClientLink) LinkLost() <-chan struct{} { return l.lost }

// WriteUplink records one uplink value.
func (l *fakeClientLink) WriteUplink(_ context.Context, value []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.writeErr != nil {
		return l.writeErr
	}
	l.uplink = append(l.uplink, bytes.Clone(value))
	return nil
}

// WriteControl records one control value.
func (l *fakeClientLink) WriteControl(_ context.Context, value []byte) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.writeErr != nil {
		return l.writeErr
	}
	l.controlWrites = append(l.controlWrites, bytes.Clone(value))
	return nil
}

// Close marks the link as closed.
func (l *fakeClientLink) Close() error {
	l.lose()
	return nil
}

// lose reports a disconnect.
func (l *fakeClientLink) lose() { l.lostOnce.Do(func() { close(l.lost) }) }

// setMTU changes the ATT MTU and reports it.
func (l *fakeClientLink) setMTU(mtu int) {
	l.mu.Lock()
	l.mtu = mtu
	l.mu.Unlock()
	l.mtuChanges <- mtu
}

// setWriteErr makes the next writes fail.
func (l *fakeClientLink) setWriteErr(err error) {
	l.mu.Lock()
	l.writeErr = err
	l.mu.Unlock()
}

// written returns the uplink and control values.
func (l *fakeClientLink) written() (uplink, control [][]byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([][]byte(nil), l.uplink...), append([][]byte(nil), l.controlWrites...)
}

// fakeClock is a controllable clock for the candidate lifetime.
type fakeClock struct {
	mu      sync.Mutex
	current time.Time
}

// now returns the current time.
func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.current
}

// advance moves the clock forward.
func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.current = c.current.Add(d)
	c.mu.Unlock()
}

// validMetadata returns a canonical metadata record with one main tag.
func validMetadata(t *testing.T) []byte {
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

// newFakeCentral returns a central over a fake platform with valid metadata.
func newFakeCentral(t *testing.T) (*Central, *fakePlatform) {
	t.Helper()
	platform := &fakePlatform{
		watcher:  &fakeWatcher{},
		metadata: validMetadata(t),
		link:     newFakeClientLink(517),
	}
	central := newCentral(nil, platform)
	t.Cleanup(func() { _ = central.Close() })
	return central, platform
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

// awaitScanClosed drains a burst until its channel closes.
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
func pollUntil(t *testing.T, check func() bool) {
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
