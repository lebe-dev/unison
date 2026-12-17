//go:build !btspike

package bluetooth

import (
	"context"
	"sync"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
)

// Bounds of one discovery session.
const (
	// advertisementQueue bounds the advertisements waiting for the session.
	advertisementQueue = 64
	// maxProbes bounds the concurrent metadata probes of one session.
	maxProbes = 4
)

// advertisement is one received advertisement reduced to plain values. The
// address never leaves the platform and the candidate cache.
type advertisement struct {
	// address is the hardware address of the advertiser.
	address uint64
	// service reports that the main or the scan response carries the service.
	service bool
}

// watcher is one running BLE advertisement watcher.
type watcher interface {
	// Start starts the watcher. deliver runs off the platform callback and must
	// not block.
	Start(ctx context.Context, deliver func(advertisement)) error
	// Stop stops the watcher and releases its registration.
	Stop()
}

// discoveryGroup is one watcher session shared by every burst. The first burst
// starts the session and the last burst stops it.
type discoveryGroup struct {
	central  *Central
	platform clientPlatform
	watcher  watcher

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	stopCh   chan struct{}
	stopOnce sync.Once

	adverts chan advertisement

	mu       sync.Mutex
	stopping bool
	closed   bool
	bursts   map[*scanBurst]struct{}
	probing  map[uint64]struct{}

	wg  sync.WaitGroup
	sem chan struct{}
}

// openGroup starts one watcher session.
func openGroup(c *Central, p clientPlatform) (*discoveryGroup, error) {
	w, err := p.NewWatcher()
	if err != nil {
		return nil, mapClientError(err)
	}
	ctx, cancel := context.WithCancel(c.ctx)
	group := &discoveryGroup{
		central:  c,
		platform: p,
		watcher:  w,
		ctx:      ctx,
		cancel:   cancel,
		done:     make(chan struct{}),
		stopCh:   make(chan struct{}),
		adverts:  make(chan advertisement, advertisementQueue),
		bursts:   make(map[*scanBurst]struct{}),
		probing:  make(map[uint64]struct{}),
		sem:      make(chan struct{}, maxProbes),
	}
	if err := w.Start(ctx, group.offer); err != nil {
		w.Stop()
		cancel()
		return nil, mapClientError(err)
	}
	go group.run()
	return group, nil
}

// offer queues one advertisement without blocking the watcher.
func (g *discoveryGroup) offer(ad advertisement) {
	select {
	case g.adverts <- ad:
	default:
	}
}

// attach adds one burst to the session and returns it.
func (g *discoveryGroup) attach(ctx context.Context) *scanBurst {
	burst := &scanBurst{
		events:  make(chan ports.BluetoothCandidate, advertisementQueue),
		pending: make(map[uint64]bool),
	}

	g.mu.Lock()
	if g.closed || g.stopping {
		g.mu.Unlock()
		burst.close()
		return nil
	}
	g.bursts[burst] = struct{}{}
	g.mu.Unlock()

	go func() {
		select {
		case <-ctx.Done():
			g.endBurst(burst)
		case <-g.done:
		}
	}()
	return burst
}

// endBurst removes one burst and stops the session with the last one.
func (g *discoveryGroup) endBurst(burst *scanBurst) {
	g.mu.Lock()
	if _, ok := g.bursts[burst]; !ok {
		g.mu.Unlock()
		burst.close()
		return
	}
	delete(g.bursts, burst)
	last := len(g.bursts) == 0
	g.mu.Unlock()

	if last {
		g.stop()
		<-g.done
	}
	burst.close()
}

// stop asks the session for its cleanup. It is safe to call it more than once.
func (g *discoveryGroup) stop() {
	g.stopOnce.Do(func() {
		g.mu.Lock()
		g.stopping = true
		g.mu.Unlock()
		close(g.stopCh)
	})
}

// isStopped reports whether the session is stopping or already closed.
func (g *discoveryGroup) isStopped() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.closed || g.stopping
}

// run handles advertisements until the session stops.
func (g *discoveryGroup) run() {
	defer close(g.done)
	defer g.cleanup()

	for {
		select {
		case <-g.stopCh:
			return
		case <-g.ctx.Done():
			return
		case ad := <-g.adverts:
			g.handle(ad)
		}
	}
}

// cleanup stops the watcher, releases the bursts and waits for the probes.
func (g *discoveryGroup) cleanup() {
	g.cancel()

	g.mu.Lock()
	g.closed = true
	bursts := make([]*scanBurst, 0, len(g.bursts))
	for burst := range g.bursts {
		bursts = append(bursts, burst)
	}
	g.bursts = nil
	g.mu.Unlock()

	if g.watcher != nil {
		g.watcher.Stop()
	}
	for _, burst := range bursts {
		burst.close()
	}
	g.wg.Wait()
	g.central.forgetGroup(g)
}

// handle applies one advertisement of the session.
func (g *discoveryGroup) handle(ad advertisement) {
	if !ad.service {
		return
	}
	if ad.address == 0 {
		return
	}
	if g.central.isDialed(ad.address) {
		return
	}
	if local := g.central.localAddress(g.ctx); local != 0 && ad.address == local {
		return
	}
	if entry := g.central.candidateByAddress(ad.address); entry != nil {
		g.central.touchCandidate(entry)
		g.deliverAll(entry)
		return
	}
	if !g.beginProbe(ad.address) {
		return
	}
	g.startProbe(ad.address)
}

// beginProbe claims one peer for a metadata probe.
func (g *discoveryGroup) beginProbe(address uint64) bool {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return false
	}
	if _, ok := g.probing[address]; ok {
		g.mu.Unlock()
		return false
	}
	if !g.central.probeAllowed(address) {
		g.mu.Unlock()
		return false
	}
	g.probing[address] = struct{}{}
	// The counter is raised under the lock, so cleanup never misses a probe.
	g.wg.Add(1)
	g.mu.Unlock()
	return true
}

// startProbe runs one metadata probe in the bounded worker set.
func (g *discoveryGroup) startProbe(address uint64) {
	go func() {
		defer g.wg.Done()

		select {
		case g.sem <- struct{}{}:
		case <-g.ctx.Done():
			g.finishProbe(address, nil, g.ctx.Err())
			return
		}
		raw, err := g.platform.Probe(g.ctx, address)
		<-g.sem
		g.finishProbe(address, raw, err)
	}()
}

// finishProbe stores a validated probe and offers it to every waiting burst.
func (g *discoveryGroup) finishProbe(address uint64, raw []byte, err error) {
	g.mu.Lock()
	delete(g.probing, address)
	closed := g.closed
	bursts := make([]*scanBurst, 0, len(g.bursts))
	for burst := range g.bursts {
		bursts = append(bursts, burst)
	}
	g.mu.Unlock()

	if closed {
		return
	}
	if err != nil {
		if g.ctx.Err() == nil {
			g.central.logger().Debug("bluetooth metadata probe failed", "error", mapClientError(err))
		}
		return
	}
	if _, err := corebt.DecodeMetadata(raw); err != nil {
		g.central.logger().Debug("bluetooth metadata probe failed", "error", "invalid metadata")
		return
	}
	entry := g.central.storeCandidate(address, raw)
	if entry == nil {
		return
	}
	for _, burst := range bursts {
		burst.deliver(entry)
	}
}

// deliverAll offers an existing candidate to every running burst.
func (g *discoveryGroup) deliverAll(entry *candidateEntry) {
	g.mu.Lock()
	bursts := make([]*scanBurst, 0, len(g.bursts))
	for burst := range g.bursts {
		bursts = append(bursts, burst)
	}
	g.mu.Unlock()

	for _, burst := range bursts {
		burst.deliver(entry)
	}
}

// scanBurst is one caller of the watcher session.
type scanBurst struct {
	events chan ports.BluetoothCandidate

	mu      sync.Mutex
	closed  bool
	pending map[uint64]bool
}

// maxBurstPending bounds the addresses one burst remembers, so rotating peer
// addresses cannot grow the map without limit.
const maxBurstPending = 4096

// deliver offers a candidate to the burst exactly once.
func (b *scanBurst) deliver(entry *candidateEntry) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	if delivered, ok := b.pending[entry.address]; ok && delivered {
		return
	}
	if len(b.pending) >= maxBurstPending {
		clear(b.pending)
	}
	b.pending[entry.address] = true
	select {
	case b.events <- entry.candidate():
	default:
	}
}

// close closes the candidate channel once.
func (b *scanBurst) close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	b.closed = true
	close(b.events)
}
