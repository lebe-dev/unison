package bluetooth

import (
	"context"
	"errors"
	"strings"
	"sync"

	"github.com/godbus/dbus/v5"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/internal/platformbluetooth"
)

// centralMatchRules are the extra subscriptions of a discovery session. The
// radio keeps its own subscriptions for the adapter state.
var centralMatchRules = []string{
	"type='signal',sender='org.bluez',interface='org.freedesktop.DBus.ObjectManager',member='InterfacesAdded'",
	"type='signal',sender='org.bluez',interface='org.freedesktop.DBus.ObjectManager',member='InterfacesRemoved'",
	"type='signal',sender='org.bluez',interface='org.freedesktop.DBus.Properties',member='PropertiesChanged'",
	"type='signal',sender='org.freedesktop.DBus',interface='org.freedesktop.DBus',member='NameOwnerChanged',path='/org/freedesktop/DBus',arg0='org.bluez'",
}

// discoveryFilter restricts discovery to LE peers that advertise the Unison
// service.
func discoveryFilter() map[string]dbus.Variant {
	return map[string]dbus.Variant{
		"Transport":     dbus.MakeVariant("le"),
		"UUIDs":         dbus.MakeVariant([]string{corebt.ServiceUUID.String()}),
		"DuplicateData": dbus.MakeVariant(false),
	}
}

// discoveryGroup is one running discovery session shared by every burst. The
// session owns the subscription, the discovery filter and the probe workers.
type discoveryGroup struct {
	central *Central
	bus     Bus
	adapter dbus.ObjectPath
	queue   *signalQueue

	ctx    context.Context
	cancel context.CancelFunc

	stopCh   chan struct{}
	stopOnce sync.Once
	done     chan struct{}
	wg       sync.WaitGroup
	sem      chan struct{}

	mu      sync.Mutex
	closed  bool
	bursts  map[*scanBurst]struct{}
	probing map[dbus.ObjectPath]struct{}
	devices map[dbus.ObjectPath]struct{}
}

// openGroup subscribes, sets the discovery filter and starts discovery.
func (c *Central) openGroup(bus Bus, adapter Adapter) (*discoveryGroup, error) {
	queue := newSignalQueue(bus, nil)
	for _, rule := range centralMatchRules {
		if err := queue.addMatch(rule); err != nil {
			queue.close()
			return nil, discoveryFailure(centralFailure(err))
		}
	}

	ctx, cancel := context.WithCancel(context.Background())
	group := &discoveryGroup{
		central: c,
		bus:     bus,
		adapter: adapter.Path(),
		queue:   queue,
		ctx:     ctx,
		cancel:  cancel,
		stopCh:  make(chan struct{}),
		done:    make(chan struct{}),
		sem:     make(chan struct{}, maxProbes),
		bursts:  make(map[*scanBurst]struct{}),
		probing: make(map[dbus.ObjectPath]struct{}),
		devices: make(map[dbus.ObjectPath]struct{}),
	}

	callCtx, callCancel := context.WithTimeout(ctx, callTimeout)
	err := callAdapter(callCtx, bus, group.adapter, ifaceAdapter+".SetDiscoveryFilter", discoveryFilter())
	if err == nil {
		err = callAdapter(callCtx, bus, group.adapter, ifaceAdapter+".StartDiscovery")
	}
	callCancel()
	if err != nil {
		releaseCtx, releaseCancel := context.WithTimeout(context.Background(), callTimeout)
		_ = callAdapter(releaseCtx, bus, group.adapter, ifaceAdapter+".SetDiscoveryFilter", map[string]dbus.Variant{})
		releaseCancel()
		cancel()
		queue.close()
		return nil, discoveryFailure(err)
	}

	go group.run()
	return group, nil
}

// attach adds one burst to the session. It returns nil when the session ended
// before the burst started.
func (g *discoveryGroup) attach(ctx context.Context) *scanBurst {
	burst := &scanBurst{
		events:  make(chan ports.BluetoothCandidate, scanQueue),
		ctx:     ctx,
		pending: make(map[dbus.ObjectPath]bool),
	}

	g.mu.Lock()
	if g.closed {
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
	g.enumerate(burst)
	return burst
}

// enumerate offers the devices that are already known when a burst starts.
func (g *discoveryGroup) enumerate(burst *scanBurst) {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return
	}
	g.wg.Add(1)
	g.mu.Unlock()

	go func() {
		defer g.wg.Done()
		ctx, cancel := context.WithTimeout(g.ctx, callTimeout)
		defer cancel()
		objects, err := managedObjects(ctx, g.bus)
		if err != nil {
			if g.ctx.Err() == nil {
				g.central.log.Debug("bluetooth scan enumeration failed", "error", centralFailure(err))
			}
			return
		}
		for path, interfaces := range objects {
			props, ok := interfaces[bluezDevice]
			if !ok || !deviceRelevant(props, g.adapter) {
				continue
			}
			g.remember(path)
			g.schedule(burst, path)
		}
	}()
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
		g.central.log.Debug("bluetooth scan ended")
	}
	burst.close()
}

// stop asks the session for its cleanup. It is safe to call it more than once.
func (g *discoveryGroup) stop() {
	g.stopOnce.Do(func() { close(g.stopCh) })
}

// run handles the bus signals until the session stops.
func (g *discoveryGroup) run() {
	defer close(g.done)
	defer g.cleanup()

	for {
		select {
		case <-g.stopCh:
			return
		case <-g.ctx.Done():
			return
		case signal, ok := <-g.queue.events():
			if !ok {
				return
			}
			g.handleSignal(signal)
		}
	}
}

// cleanup releases the discovery session, the subscription and the candidates.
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

	g.queue.close()
	releaseCtx, cancel := context.WithTimeout(context.Background(), callTimeout)
	_ = callAdapter(releaseCtx, g.bus, g.adapter, ifaceAdapter+".StopDiscovery")
	_ = callAdapter(releaseCtx, g.bus, g.adapter, ifaceAdapter+".SetDiscoveryFilter", map[string]dbus.Variant{})
	cancel()

	for _, burst := range bursts {
		burst.close()
	}
	g.wg.Wait()
	g.central.clearCandidates()
	g.central.forgetGroup(g)
}

// handleSignal applies one bus signal of the session.
func (g *discoveryGroup) handleSignal(signal *dbus.Signal) {
	if signal == nil {
		return
	}
	switch signal.Name {
	case signalOwnerChanged:
		if len(signal.Body) < 3 {
			return
		}
		name, _ := signal.Body[0].(string)
		owner, _ := signal.Body[2].(string)
		if name == serviceName && owner == "" {
			g.stop()
		}
	case signalInterfacesAdded:
		if len(signal.Body) < 2 {
			return
		}
		path, ok := signal.Body[0].(dbus.ObjectPath)
		if !ok || path == g.adapter {
			return
		}
		interfaces, _ := signal.Body[1].(map[string]map[string]dbus.Variant)
		if props, ok := interfaces[bluezDevice]; ok && deviceRelevant(props, g.adapter) {
			g.remember(path)
			g.scheduleAll(path)
		}
	case signalInterfacesRemoved:
		if len(signal.Body) < 2 {
			return
		}
		path, _ := signal.Body[0].(dbus.ObjectPath)
		if path == g.adapter {
			g.stop()
			return
		}
		names, _ := signal.Body[1].([]string)
		for _, name := range names {
			if name == bluezDevice {
				g.forget(path)
				g.central.dropCandidate(path)
			}
		}
	case signalPropertiesChanged:
		g.handleProperties(signal)
	}
}

// handleProperties applies a relevant property change of the session.
func (g *discoveryGroup) handleProperties(signal *dbus.Signal) {
	if len(signal.Body) < 3 {
		return
	}
	iface, _ := signal.Body[0].(string)
	changed, _ := signal.Body[1].(map[string]dbus.Variant)
	switch iface {
	case ifaceAdapter:
		if signal.Path != g.adapter {
			return
		}
		if variant, ok := changed[propPowered]; ok {
			if powered, ok := variant.Value().(bool); ok && !powered {
				g.stop()
			}
		}
	case bluezDevice:
		if signal.Path == g.adapter {
			return
		}
		if variant, ok := changed[bluezPropServicesResolved]; ok {
			if resolved, _ := variant.Value().(bool); resolved && g.known(signal.Path) {
				g.scheduleAll(signal.Path)
			}
		}
		if variant, ok := changed[bluezPropUUIDs]; ok && variantHasService(variant) {
			g.remember(signal.Path)
			g.scheduleAll(signal.Path)
		}
	}
}

// remember marks a device as a relevant peer of the session.
func (g *discoveryGroup) remember(path dbus.ObjectPath) {
	g.mu.Lock()
	g.devices[path] = struct{}{}
	g.mu.Unlock()
}

// forget drops a removed device of the session.
func (g *discoveryGroup) forget(path dbus.ObjectPath) {
	g.mu.Lock()
	delete(g.devices, path)
	g.mu.Unlock()
}

// known reports whether a device was already seen as a relevant peer.
func (g *discoveryGroup) known(path dbus.ObjectPath) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	_, ok := g.devices[path]
	return ok
}

// scheduleAll offers one device to every running burst.
func (g *discoveryGroup) scheduleAll(path dbus.ObjectPath) {
	g.mu.Lock()
	bursts := make([]*scanBurst, 0, len(g.bursts))
	for burst := range g.bursts {
		bursts = append(bursts, burst)
	}
	g.mu.Unlock()
	for _, burst := range bursts {
		g.schedule(burst, path)
	}
}

// schedule claims the device for one burst and starts a probe when the cache
// does not hold it yet.
func (g *discoveryGroup) schedule(burst *scanBurst, path dbus.ObjectPath) {
	if !burst.claim(path) {
		return
	}
	if entry := g.central.candidateByPath(path); entry != nil {
		burst.deliver(path, entry.candidate())
		return
	}
	g.startProbe(path)
}

// startProbe runs one metadata probe in the bounded worker set.
func (g *discoveryGroup) startProbe(path dbus.ObjectPath) {
	g.mu.Lock()
	if g.closed {
		g.mu.Unlock()
		return
	}
	if _, ok := g.probing[path]; ok {
		g.mu.Unlock()
		return
	}
	g.probing[path] = struct{}{}
	bus := g.bus
	// The counter is raised under the lock: cleanup sets closed and then waits
	// for the group, so a worker never outlives it.
	g.wg.Add(1)
	g.mu.Unlock()

	go func() {
		defer g.wg.Done()
		select {
		case g.sem <- struct{}{}:
		case <-g.ctx.Done():
			g.finishProbe(path, nil, g.ctx.Err())
			return
		}
		raw, err := g.central.probeDevice(g.ctx, bus, path)
		<-g.sem
		g.finishProbe(path, raw, err)
	}()
}

// finishProbe stores a validated probe and offers it to every waiting burst.
func (g *discoveryGroup) finishProbe(path dbus.ObjectPath, raw []byte, err error) {
	g.mu.Lock()
	delete(g.probing, path)
	closed := g.closed
	bursts := make([]*scanBurst, 0, len(g.bursts))
	for burst := range g.bursts {
		bursts = append(bursts, burst)
	}
	g.mu.Unlock()

	if err != nil {
		if !closed && g.ctx.Err() == nil {
			g.central.log.Debug("bluetooth metadata probe failed", "error", err)
		}
		return
	}
	if closed {
		return
	}
	entry := g.central.storeCandidate(path, raw)
	for _, burst := range bursts {
		burst.deliver(path, entry.candidate())
	}
}

// scanBurst is one caller of the discovery session.
type scanBurst struct {
	events chan ports.BluetoothCandidate
	ctx    context.Context

	mu      sync.Mutex
	closed  bool
	pending map[dbus.ObjectPath]bool
}

// claim marks a device as handled by the burst. It reports false when the burst
// already saw the device or ended.
func (b *scanBurst) claim(path dbus.ObjectPath) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return false
	}
	if _, ok := b.pending[path]; ok {
		return false
	}
	b.pending[path] = false
	return true
}

// deliver offers a candidate to the burst exactly once.
func (b *scanBurst) deliver(path dbus.ObjectPath, candidate ports.BluetoothCandidate) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	state, ok := b.pending[path]
	if !ok || state {
		return
	}
	b.pending[path] = true
	select {
	case b.events <- candidate:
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

// callAdapter calls one method of the adapter object.
func callAdapter(ctx context.Context, bus Bus, path dbus.ObjectPath, method string, args ...any) error {
	if bus == nil {
		return ports.ErrBluetoothUnsupported
	}
	return centralFailure(bus.Object(serviceName, path).CallWithContext(ctx, method, 0, args...).Err)
}

// discoveryFailure reports a session that cannot start as a radio failure.
func discoveryFailure(err error) error {
	if errors.Is(err, platformbluetooth.ErrCandidate) {
		return ports.ErrBluetoothUnsupported
	}
	return err
}

// deviceRelevant reports whether a device belongs to the adapter and
// advertises the Unison service.
func deviceRelevant(props map[string]dbus.Variant, adapter dbus.ObjectPath) bool {
	if variantPath(props[bluezPropAdapter]) != adapter {
		return false
	}
	return variantHasService(props[bluezPropUUIDs])
}

// variantHasService reports whether a UUID list carries the Unison service.
func variantHasService(variant dbus.Variant) bool {
	values, ok := variant.Value().([]string)
	if !ok {
		return false
	}
	serviceUUID := corebt.ServiceUUID.String()
	for _, name := range values {
		if strings.EqualFold(name, serviceUUID) {
			return true
		}
	}
	return false
}
