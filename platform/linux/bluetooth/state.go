package bluetooth

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/lebe-dev/unison/core/ports"
)

// callTimeout bounds one read-only bus call.
const callTimeout = 2 * time.Second

// errClosed reports a radio that was closed.
var errClosed = errors.New("bluetooth: the radio is closed")

// Config configures the radio.
type Config struct {
	// Adapter is the preferred adapter name, for example hci1. An empty name
	// selects the default adapter.
	Adapter string
}

// Radio tracks the BlueZ adapter state on the system bus.
//
// The radio reads the bus only. Start adds the signal subscriptions and keeps
// the state current; State and Capability may be called before it starts and
// perform a read-only probe instead. Close removes every subscription and
// releases the bus.
type Radio struct {
	open      func() (Bus, error)
	preferred string

	lifecycle sync.Mutex
	closeOnce sync.Once

	ctx    context.Context
	cancel context.CancelFunc

	mu       sync.Mutex
	bus      Bus
	queue    *signalQueue
	started  bool
	closed   bool
	state    ports.BluetoothState
	adapter  Adapter
	loopDone chan struct{}

	changed chan struct{}
	reload  chan struct{}
}

// Interfaces provided by the radio.
var (
	_ ports.BluetoothCapability    = (*Radio)(nil)
	_ ports.BluetoothStateNotifier = (*Radio)(nil)
)

// New returns a radio over the system bus.
func New(cfg Config) *Radio {
	ctx, cancel := context.WithCancel(context.Background())
	return &Radio{
		open:      openSystemBus,
		preferred: cfg.Adapter,
		ctx:       ctx,
		cancel:    cancel,
		changed:   make(chan struct{}, 1),
		reload:    make(chan struct{}, 1),
	}
}

// NewWithBus returns a radio over the given bus. A nil bus reports the radio as
// unsupported. The radio owns the bus and closes it in Close.
func NewWithBus(bus Bus, cfg Config) *Radio {
	ctx, cancel := context.WithCancel(context.Background())
	return &Radio{
		bus:       bus,
		preferred: cfg.Adapter,
		ctx:       ctx,
		cancel:    cancel,
		changed:   make(chan struct{}, 1),
		reload:    make(chan struct{}, 1),
	}
}

// Start subscribes to the bus signals and reads the initial state. A missing
// bus or a missing adapter is a state, not an error.
func (r *Radio) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	r.lifecycle.Lock()
	defer r.lifecycle.Unlock()

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return errClosed
	}
	if r.started {
		r.mu.Unlock()
		return nil
	}
	bus := r.bus
	open := r.open
	r.mu.Unlock()

	if bus == nil && open != nil {
		opened, err := open()
		if err != nil {
			r.setState(ports.BluetoothState{Detail: detailNoBus}, Adapter{})
			return nil
		}
		bus = opened
		r.mu.Lock()
		if r.closed {
			r.mu.Unlock()
			_ = bus.Close()
			return errClosed
		}
		r.bus = bus
		r.mu.Unlock()
	}
	if bus == nil {
		r.setState(ports.BluetoothState{Detail: detailNoBus}, Adapter{})
		return nil
	}

	queue := newSignalQueue(bus, r.scheduleReload)
	for _, rule := range matchRules {
		if err := queue.addMatch(rule); err != nil {
			queue.close()
			if permissionError(err) {
				r.setState(permissionState(), Adapter{})
			} else {
				r.setState(ports.BluetoothState{Detail: detailNoBus}, Adapter{})
			}
			return nil
		}
	}

	state, adapter := queryState(ctx, bus, r.preferred)

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		queue.close()
		return errClosed
	}
	r.queue = queue
	r.started = true
	r.loopDone = make(chan struct{})
	changed := r.state != state || r.adapter.path != adapter.path
	r.state = state
	r.adapter = adapter
	loopDone := r.loopDone
	r.mu.Unlock()

	if changed {
		r.notify()
	}
	go r.loop(queue, loopDone)
	return nil
}

// Close stops the subscriptions and releases the bus.
func (r *Radio) Close() error {
	r.lifecycle.Lock()
	defer r.lifecycle.Unlock()
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.cancel()
		queue := r.queue
		loopDone := r.loopDone
		bus := r.bus
		r.queue = nil
		r.loopDone = nil
		r.started = false
		r.bus = nil
		r.mu.Unlock()

		if queue != nil {
			queue.close()
		}
		if loopDone != nil {
			<-loopDone
		}
		if bus != nil {
			_ = bus.Close()
		}
	})
	return nil
}

// State returns the radio state. A stopped radio reads the bus first, so a
// caller that polls it sees a later adapter.
func (r *Radio) State() ports.BluetoothState {
	r.mu.Lock()
	if r.closed || r.started {
		state := r.state
		r.mu.Unlock()
		return state
	}
	r.mu.Unlock()

	state, adapter := r.probe()
	r.setState(state, adapter)
	return state
}

// Capability reports whether the system provides a usable adapter. It reads
// the bus without subscribing to signals and never changes an adapter.
func (r *Radio) Capability() ports.BluetoothState {
	r.mu.Lock()
	if r.closed {
		state := r.state
		r.mu.Unlock()
		return state
	}
	r.mu.Unlock()

	state, _ := r.probe()
	return state
}

// StateChanged returns a channel signaled when State may have changed. A
// pending notification is coalesced into one, so the channel never blocks the
// signal loop.
func (r *Radio) StateChanged() <-chan struct{} { return r.changed }

// Adapter returns the selected adapter and whether one is usable. A stopped
// radio reads the bus first.
func (r *Radio) Adapter() (Adapter, bool) {
	r.mu.Lock()
	started := r.started
	closed := r.closed
	r.mu.Unlock()
	if !started && !closed {
		r.State()
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.adapter.Valid() {
		return Adapter{}, false
	}
	return r.adapter, true
}

// Bus returns the bus of the radio, or nil before the first read.
func (r *Radio) Bus() Bus {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.bus
}

// probe reads the state without keeping the result.
func (r *Radio) probe() (ports.BluetoothState, Adapter) {
	bus, ok := r.busForProbe()
	if !ok {
		return ports.BluetoothState{Detail: detailNoBus}, Adapter{}
	}
	return queryState(r.ctx, bus, r.preferred)
}

// busForProbe returns the bus, connecting it on first use.
func (r *Radio) busForProbe() (Bus, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, false
	}
	if r.bus != nil {
		return r.bus, true
	}
	if r.open == nil {
		return nil, false
	}
	bus, err := r.open()
	if err != nil {
		return nil, false
	}
	r.bus = bus
	return bus, true
}

// loop handles the bus signals and the coalesced state refreshes.
func (r *Radio) loop(queue *signalQueue, done chan struct{}) {
	defer close(done)
	for {
		select {
		case <-r.ctx.Done():
			return
		case signal, ok := <-queue.events():
			if !ok {
				r.handleBusLoss(queue)
				return
			}
			r.handleSignal(signal)
		case <-r.reload:
			r.refresh()
		case <-queue.done:
			r.handleBusLoss(queue)
			return
		}
	}
}

// handleSignal applies one bus signal.
func (r *Radio) handleSignal(signal *dbus.Signal) {
	if signal == nil {
		return
	}
	switch signal.Name {
	case signalOwnerChanged:
		if len(signal.Body) == 0 {
			return
		}
		if name, _ := signal.Body[0].(string); name == serviceName {
			r.scheduleReload()
		}
	case signalInterfacesAdded:
		if r.touchesAdapter(signal, false) {
			r.scheduleReload()
		}
	case signalInterfacesRemoved:
		if r.touchesAdapter(signal, true) {
			r.scheduleReload()
		}
	case signalPropertiesChanged:
		r.handleProperties(signal)
	}
}

// touchesAdapter reports whether an object manager signal can change the set
// of usable adapters or the selected one.
func (r *Radio) touchesAdapter(signal *dbus.Signal, removed bool) bool {
	if len(signal.Body) < 2 {
		return false
	}
	path, ok := signal.Body[0].(dbus.ObjectPath)
	if !ok {
		return false
	}
	r.mu.Lock()
	current := r.adapter.path
	r.mu.Unlock()
	if path == current {
		return true
	}
	if removed {
		names, _ := signal.Body[1].([]string)
		for _, name := range names {
			if adapterInterface(name) {
				return true
			}
		}
		return false
	}
	interfaces, _ := signal.Body[1].(map[string]map[string]dbus.Variant)
	for name := range interfaces {
		if adapterInterface(name) {
			return true
		}
	}
	return false
}

// adapterInterface reports whether an interface belongs to an adapter.
func adapterInterface(name string) bool {
	return name == ifaceAdapter || name == ifaceGattManager || name == ifaceAdvertisingManager
}

// handleProperties applies a power change of the selected adapter.
func (r *Radio) handleProperties(signal *dbus.Signal) {
	if len(signal.Body) < 3 {
		return
	}
	iface, _ := signal.Body[0].(string)
	if iface != ifaceAdapter {
		return
	}
	r.mu.Lock()
	adapter := r.adapter
	r.mu.Unlock()
	if !adapter.Valid() || signal.Path != adapter.path {
		return
	}

	changed, _ := signal.Body[1].(map[string]dbus.Variant)
	invalidated, _ := signal.Body[2].([]string)
	variant, ok := changed[propPowered]
	if !ok {
		for _, name := range invalidated {
			if name == propPowered {
				r.scheduleReload()
				return
			}
		}
		return
	}
	powered, ok := variant.Value().(bool)
	if !ok {
		r.scheduleReload()
		return
	}
	adapter.powered = powered
	r.setState(adapterState(powered), adapter)
}

// refresh reads the adapter state after an object manager or owner change.
func (r *Radio) refresh() {
	r.mu.Lock()
	bus := r.bus
	r.mu.Unlock()
	if bus == nil {
		return
	}
	state, adapter := queryState(r.ctx, bus, r.preferred)
	r.setState(state, adapter)
}

// handleBusLoss resets the radio after the bus connection ended. A later State
// call reconnects when the radio was built with New.
func (r *Radio) handleBusLoss(queue *signalQueue) {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	bus := r.bus
	r.bus = nil
	r.queue = nil
	r.started = false
	r.mu.Unlock()

	queue.close()
	if bus != nil {
		_ = bus.Close()
	}
	r.setState(ports.BluetoothState{Detail: detailNoBus}, Adapter{})
}

// scheduleReload asks the loop for a full read. One pending request is enough.
func (r *Radio) scheduleReload() {
	select {
	case r.reload <- struct{}{}:
	default:
	}
}

// setState stores a snapshot and notifies on a change.
func (r *Radio) setState(state ports.BluetoothState, adapter Adapter) {
	r.mu.Lock()
	changed := r.state != state || r.adapter.path != adapter.path
	r.state = state
	r.adapter = adapter
	r.mu.Unlock()
	if changed {
		r.notify()
	}
}

// notify coalesces a state change notification.
func (r *Radio) notify() {
	select {
	case r.changed <- struct{}{}:
	default:
	}
}

// queryState reads the owner and the managed objects of BlueZ and returns the
// radio state with the selected adapter.
func queryState(ctx context.Context, bus Bus, preferred string) (ports.BluetoothState, Adapter) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()

	var owned bool
	err := bus.Object(ifaceBus, pathDBus).CallWithContext(
		ctx, ifaceBus+".NameHasOwner", 0, serviceName).Store(&owned)
	if err != nil {
		if permissionError(err) {
			return permissionState(), Adapter{}
		}
		return ports.BluetoothState{Detail: detailNoBus}, Adapter{}
	}
	if !owned {
		return ports.BluetoothState{Detail: detailNoOwner}, Adapter{}
	}

	objects, err := objectManager{bus: bus}.ManagedObjects(ctx)
	if err != nil {
		switch {
		case permissionError(err):
			return permissionState(), Adapter{}
		case noOwnerError(err):
			return ports.BluetoothState{Detail: detailNoOwner}, Adapter{}
		default:
			return ports.BluetoothState{Supported: true, Detail: detailNoService}, Adapter{}
		}
	}

	info, ok := selectAdapter(objects, preferred)
	if !ok {
		return ports.BluetoothState{Detail: detailNoAdapter}, Adapter{}
	}
	adapter := Adapter{path: info.path, powered: info.powered}
	return adapterState(info.powered), adapter
}

// managedObjects returns the object graph of BlueZ.
func managedObjects(ctx context.Context, bus Bus) (map[dbus.ObjectPath]map[string]map[string]dbus.Variant, error) {
	var objects map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	err := bus.Object(serviceName, pathRoot).CallWithContext(
		ctx, ifaceObjectManager+".GetManagedObjects", 0).Store(&objects)
	return objects, err
}

// adapterState maps the power state of a complete adapter to the port state.
func adapterState(powered bool) ports.BluetoothState {
	state := ports.BluetoothState{
		Supported:  true,
		Permission: ports.PermissionGranted,
		Adapter:    ports.AdapterOn,
	}
	if !powered {
		state.Adapter = ports.AdapterOff
		state.Detail = detailOff
	}
	return state
}

// permissionState reports a radio whose bus access is denied.
func permissionState() ports.BluetoothState {
	return ports.BluetoothState{
		Supported:  true,
		Permission: ports.PermissionDenied,
		Detail:     detailPermission,
	}
}

// dbusErrorName returns the D-Bus error name of err.
func dbusErrorName(err error) string {
	var pointer *dbus.Error
	if errors.As(err, &pointer) {
		return pointer.Name
	}
	var value dbus.Error
	if errors.As(err, &value) {
		return value.Name
	}
	return ""
}

// permissionError reports an error caused by a denied bus operation.
func permissionError(err error) bool {
	switch dbusErrorName(err) {
	case "org.freedesktop.DBus.Error.AccessDenied",
		"org.freedesktop.DBus.Error.AuthFailed",
		"org.bluez.Error.NotAuthorized":
		return true
	}
	return false
}

// noOwnerError reports an error raised because org.bluez has no owner.
func noOwnerError(err error) bool {
	switch dbusErrorName(err) {
	case "org.freedesktop.DBus.Error.ServiceUnknown",
		"org.freedesktop.DBus.Error.NameHasNoOwner":
		return true
	}
	return false
}
