package node

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/core/ports/fake"
	"github.com/lebe-dev/unison/core/transport"
	"github.com/lebe-dev/unison/core/transport/vnet"
)

// fastTransport makes a lost connection end within a second.
func fastTransport(cfg *Config) {
	cfg.Transport = transport.Config{
		KeepAlive:        100 * time.Millisecond,
		IdleTimeout:      time.Second,
		HandshakeTimeout: time.Second,
	}
	cfg.Limits.DialTimeout = time.Second
}

func TestPeerUnreachableWhenTheNetworkDropsIt(t *testing.T) {
	network := vnet.NewNetwork()
	bus := fake.NewBus()
	a := newTestNodeWith(t, network, bus, 23000, t.TempDir(), fake.NewKeystore(), fastTransport)
	b := newTestNodeWith(t, network, bus, 23004, t.TempDir(), fake.NewKeystore(), fastTransport)
	a.start(t)
	b.start(t)
	events := a.subscribe(t)
	a.pair(t, b)
	b.pair(t, a)
	waitEvent(t, events, EventPeerOnline, b.DeviceID())

	// Every datagram of b is lost: a still knows its address, but b never
	// answers, as on a network that keeps its clients apart.
	b.sockets.disconnect()
	unreachable := waitEvent(t, events, EventPeerUnreachable, b.DeviceID())
	if unreachable.Err == nil || !mentionsAny(unreachable.Err.Error(), b.sockets.boundAddrs()) {
		t.Errorf("unreachable error = %v, want an address of %v", unreachable.Err, b.sockets.boundAddrs())
	}

	state, err := a.Peer(ctxOf(t), b.DeviceID())
	if err != nil {
		t.Fatalf("peer state: %v", err)
	}
	if state.Online || !state.Unreachable || state.UnreachableSince.IsZero() {
		t.Fatalf("state = %+v, want an unreachable offline peer", state)
	}
	if !mentionsAny(state.UnreachableDetail, b.sockets.boundAddrs()) {
		t.Errorf("detail = %q, want an address of %v", state.UnreachableDetail, b.sockets.boundAddrs())
	}

	b.sockets.reconnect()
	waitEvent(t, events, EventPeerOnline, b.DeviceID())
	state, err = a.Peer(ctxOf(t), b.DeviceID())
	if err != nil {
		t.Fatalf("peer state: %v", err)
	}
	if !state.Online || state.Unreachable || state.UnreachableDetail != "" {
		t.Errorf("state after the network came back = %+v, want an online peer", state)
	}
}

// mentionsAny reports whether text names one of the addresses.
func mentionsAny(text string, addrs []string) bool {
	for _, addr := range addrs {
		if strings.Contains(text, addr) {
			return true
		}
	}
	return false
}

// TestReachabilityBluetoothFailureKeepsTheRelay checks that a failed Bluetooth
// attempt never marks the peer unreachable while the relay carries the session.
// A Bluetooth failure is not a reachability result.
func TestReachabilityBluetoothFailureKeepsTheRelay(t *testing.T) {
	pair := startBluetoothRelayPair(t, 25700)
	bID := pair.b.DeviceID()
	events := recordEvents(t, pair.a)
	generation := pair.a.generation(bID)

	for _, id := range []string{"link-901", "link-902"} {
		candidate := ports.BluetoothCandidate{ID: id, Addr: bluetooth.NewAddr(id)}
		pair.a.tryBluetoothCandidate(context.Background(), bID, model.ClipItem{}, candidate)
	}

	if got := pair.a.generation(bID); got != generation {
		t.Fatalf("a failed Bluetooth attempt replaced the relay session: generation %d, want %d", got, generation)
	}
	state, err := pair.a.Peer(context.Background(), bID)
	if err != nil {
		t.Fatalf("peer state: %v", err)
	}
	if !state.Online || state.Unreachable || state.Path != model.PathRelay {
		t.Fatalf("state after failed Bluetooth attempts = %+v, want an online relay peer", state)
	}
	if count := events.count(EventPeerUnreachable, bID); count != 0 {
		t.Fatalf("%d unreachable events after failed Bluetooth attempts", count)
	}
	if count := events.count(EventPeerOffline, bID); count != 0 {
		t.Fatalf("%d offline events after failed Bluetooth attempts", count)
	}
}

// TestReachabilityLANFailureWithRadio checks that the local network still marks
// a silent peer unreachable when a radio is available but no item started a
// Bluetooth search.
func TestReachabilityLANFailureWithRadio(t *testing.T) {
	network := vnet.NewNetwork()
	bus := fake.NewBus()
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })

	a := newBluetoothNode(t, network, bus, radio, 25720)
	b := newTestNode(t, network, bus, 25724)
	for _, n := range []*testNode{a, b} {
		n.start(t)
	}
	enableBluetooth(t, a)
	events := recordEvents(t, a)
	a.pair(t, b)
	b.pair(t, a)
	waitPath(t, a, b.DeviceID(), model.PathLAN)

	// Every datagram of b is lost: a still knows its address, but b never
	// answers, as on a network that keeps its clients apart.
	b.sockets.disconnect()
	events.waitCount(t, EventPeerUnreachable, b.DeviceID(), 1)

	state, err := a.Peer(context.Background(), b.DeviceID())
	if err != nil {
		t.Fatalf("peer state: %v", err)
	}
	if state.Online || !state.Unreachable {
		t.Fatalf("state = %+v, want an unreachable offline peer", state)
	}
	// The radio must not have turned the outage into a Bluetooth session.
	if a.pathIsFor(b.DeviceID(), model.PathBluetooth) {
		t.Fatal("the peer moved to Bluetooth without a text item")
	}
}

// pathIsFor reports whether the live session with the peer uses the path.
func (n *testNode) pathIsFor(peer model.DeviceID, path model.Path) bool {
	l := n.lookup(peer)
	return l != nil && l.pathIs(path)
}
