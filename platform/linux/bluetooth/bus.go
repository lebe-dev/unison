package bluetooth

import (
	"context"
	"sync"

	"github.com/godbus/dbus/v5"
)

// Capacities of the signal queues. The bus channel is drained by its own
// goroutine, so the state loop never blocks the bus daemon; a full state queue
// drops its oldest signal and asks for a resync.
const (
	busSignalBuffer   = 64
	stateSignalBuffer = 32
)

// Properties is the part of an object that reads a property.
type Properties interface {
	GetProperty(name string) (dbus.Variant, error)
}

// Object is the part of a remote D-Bus object the layer calls.
type Object interface {
	Properties
	CallWithContext(ctx context.Context, method string, flags dbus.Flags, args ...any) *dbus.Call
}

// ObjectManager reads the object graph of BlueZ.
type ObjectManager interface {
	ManagedObjects(ctx context.Context) (map[dbus.ObjectPath]map[string]map[string]dbus.Variant, error)
}

// objectManager reads the object graph over a bus.
type objectManager struct{ bus Bus }

// ManagedObjects returns the object graph of BlueZ.
func (m objectManager) ManagedObjects(ctx context.Context) (map[dbus.ObjectPath]map[string]map[string]dbus.Variant, error) {
	return managedObjects(ctx, m.bus)
}

// Bus is the part of the system bus the layer uses. Tests replace it with a
// fake BlueZ object graph.
type Bus interface {
	Object(dest string, path dbus.ObjectPath) Object
	AddMatch(rule string) error
	RemoveMatch(rule string) error
	Signal(ch chan<- *dbus.Signal)
	RemoveSignal(ch chan<- *dbus.Signal)
	Close() error
}

// signalQueue is one bounded subscription to the bus signals. A goroutine
// drains the bus channel into the state queue, so neither a slow state loop
// nor a burst of signals blocks the bus daemon.
type signalQueue struct {
	bus    Bus
	in     chan *dbus.Signal
	out    chan *dbus.Signal
	stop   chan struct{}
	done   chan struct{}
	once   sync.Once
	onDrop func()

	mu    sync.Mutex
	rules []string
}

// newSignalQueue subscribes to the bus signals. onDrop is called when the
// state queue is full and a signal is lost.
func newSignalQueue(bus Bus, onDrop func()) *signalQueue {
	q := &signalQueue{
		bus:    bus,
		in:     make(chan *dbus.Signal, busSignalBuffer),
		out:    make(chan *dbus.Signal, stateSignalBuffer),
		stop:   make(chan struct{}),
		done:   make(chan struct{}),
		onDrop: onDrop,
	}
	bus.Signal(q.in)
	go q.forward()
	return q
}

// addMatch registers one match rule and remembers it for Close.
func (q *signalQueue) addMatch(rule string) error {
	if err := q.bus.AddMatch(rule); err != nil {
		return err
	}
	q.mu.Lock()
	q.rules = append(q.rules, rule)
	q.mu.Unlock()
	return nil
}

// events returns the signals waiting for the state loop.
func (q *signalQueue) events() <-chan *dbus.Signal { return q.out }

// forward drains the bus channel into the state queue. The oldest signal is
// dropped when the state queue is full.
func (q *signalQueue) forward() {
	defer close(q.done)
	for {
		select {
		case <-q.stop:
			return
		case signal, ok := <-q.in:
			if !ok {
				return
			}
			if signal == nil {
				continue
			}
			dropped := false
			select {
			case q.out <- signal:
			default:
				dropped = true
				select {
				case <-q.out:
				default:
				}
				select {
				case q.out <- signal:
				default:
				}
			}
			if dropped && q.onDrop != nil {
				q.onDrop()
			}
		}
	}
}

// close stops the goroutine and removes the subscription and its match rules.
func (q *signalQueue) close() {
	q.once.Do(func() {
		close(q.stop)
		<-q.done
		q.bus.RemoveSignal(q.in)
		q.mu.Lock()
		rules := q.rules
		q.rules = nil
		q.mu.Unlock()
		for i := len(rules) - 1; i >= 0; i-- {
			_ = q.bus.RemoveMatch(rules[i])
		}
	})
}
