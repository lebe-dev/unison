package node

import (
	"context"
	"crypto/tls"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/lebe-dev/unison/core/clip"
	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/core/ports/fake"
	"github.com/lebe-dev/unison/core/relay"
	"github.com/lebe-dev/unison/core/transport/vnet"
	"github.com/lebe-dev/unison/core/trust"
)

// mixedGroup is a group of three devices: phone and mac share a local network,
// remote reaches both only through the relay.
type mixedGroup struct {
	phone, mac, remote *testNode
}

// startMixedGroup starts the three devices, pairs every one with the others and
// waits until each pair runs over its expected path.
func startMixedGroup(t *testing.T, base int) mixedGroup {
	t.Helper()

	network := vnet.NewNetwork()
	bus := fake.NewBus()
	server := startNodeTestRelay(t)

	trusted := relay.Config{TLS: &tls.Config{InsecureSkipVerify: true}}
	g := mixedGroup{
		phone:  newRelayNode(t, network, bus, base, Config{Relay: trusted}),
		mac:    newRelayNode(t, network, bus, base+4, Config{Relay: trusted}),
		remote: newRelayNode(t, network, bus, base+8, Config{Relay: trusted}),
	}
	all := []*testNode{g.phone, g.mac, g.remote}
	for _, n := range all {
		n.start(t)
	}
	// The remote device is in another network: its local sockets carry nothing.
	g.remote.sockets.disconnect()

	for _, n := range all {
		setRelay(t, n, server.url)
	}
	for _, n := range all {
		for _, other := range all {
			if n != other {
				n.pair(t, other)
			}
		}
	}

	waitPath(t, g.phone, g.mac.DeviceID(), model.PathLAN)
	waitPath(t, g.mac, g.phone.DeviceID(), model.PathLAN)
	waitPath(t, g.phone, g.remote.DeviceID(), model.PathRelay)
	waitPath(t, g.remote, g.phone.DeviceID(), model.PathRelay)
	waitPath(t, g.mac, g.remote.DeviceID(), model.PathRelay)
	waitPath(t, g.remote, g.mac.DeviceID(), model.PathRelay)
	settle(t, g.phone, g.mac)
	settle(t, g.phone, g.remote)
	settle(t, g.mac, g.remote)
	return g
}

// TestMixedPathsServeEveryPeer keeps a local network session and relay sessions
// side by side, and a clipboard item reaches every device over its own path.
func TestMixedPathsServeEveryPeer(t *testing.T) {
	g := startMixedGroup(t, 23100)

	lanGen := g.phone.generation(g.mac.DeviceID())

	submitText(t, g.remote, "hello from the remote device")
	waitClipboard(t, g.phone.clipboard, "hello from the remote device")
	waitClipboard(t, g.mac.clipboard, "hello from the remote device")

	submitText(t, g.phone, "hello from the phone")
	waitClipboard(t, g.remote.clipboard, "hello from the phone")
	waitClipboard(t, g.mac.clipboard, "hello from the phone")

	// Looking for the remote device in the local network must not disturb the
	// session with the mac.
	time.Sleep(500 * time.Millisecond)
	if got := g.phone.generation(g.mac.DeviceID()); got != lanGen {
		t.Fatalf("the local network session was replaced while the relay ran: generation %d, want %d", got, lanGen)
	}
	waitPath(t, g.phone, g.mac.DeviceID(), model.PathLAN)
}

// TestRelayPeerSkipsAddressesOfOnlinePeers checks that the search for a relay
// peer in the local network does not dial the address of a device that is
// already online there: the handshake would only find that device again.
func TestRelayPeerSkipsAddressesOfOnlinePeers(t *testing.T) {
	g := startMixedGroup(t, 23120)

	macAddr := g.mac.listenAddr()
	addrs := g.phone.dialAddrs(ctxOf(t), g.remote.DeviceID())
	if slices.Contains(addrs, macAddr) {
		t.Fatalf("addresses for the remote device include the mac at %s: %v", macAddr, addrs)
	}

	// The mac itself is still dialed on its own address.
	if addrs := g.phone.dialAddrs(ctxOf(t), g.mac.DeviceID()); !slices.Contains(addrs, macAddr) {
		t.Fatalf("addresses for the mac miss %s: %v", macAddr, addrs)
	}
}

// TestIntroducedRemoteDeviceUsesTheRelay pairs the remote device with the mac
// only. The phone learns it from the mac, gets the relay access of the group and
// reaches it through the relay, with the mailbox derived from the group token.
func TestIntroducedRemoteDeviceUsesTheRelay(t *testing.T) {
	network := vnet.NewNetwork()
	bus := fake.NewBus()
	server := startNodeTestRelay(t)

	trusted := relay.Config{TLS: &tls.Config{InsecureSkipVerify: true}}
	phone := newRelayNode(t, network, bus, 23160, Config{Relay: trusted})
	mac := newRelayNode(t, network, bus, 23164, Config{Relay: trusted})
	remote := newRelayNode(t, network, bus, 23168, Config{Relay: trusted})
	for _, n := range []*testNode{phone, mac, remote} {
		n.start(t)
	}

	phone.pair(t, mac)
	mac.pair(t, phone)
	waitPath(t, phone, mac.DeviceID(), model.PathLAN)
	setRelay(t, phone, server.url)
	waitGroupRelay(t, mac, trust.RelaySettings{URL: server.url, Token: relayTestToken})

	// The remote device pairs with the mac while it is in the same network,
	// then leaves for another one.
	pairThroughWindow(t, remote, mac)
	waitTrusted(t, phone, remote.DeviceID())
	waitTrusted(t, remote, phone.DeviceID())
	waitGroupRelay(t, remote, trust.RelaySettings{URL: server.url, Token: relayTestToken})
	remote.sockets.disconnect()
	for _, peer := range []*testNode{phone, mac} {
		if l := remote.lookup(peer.DeviceID()); l != nil {
			l.close()
		}
		if l := peer.lookup(remote.DeviceID()); l != nil {
			l.close()
		}
	}

	waitPath(t, phone, remote.DeviceID(), model.PathRelay)
	waitPath(t, remote, phone.DeviceID(), model.PathRelay)
	waitPath(t, mac, remote.DeviceID(), model.PathRelay)
	waitPath(t, phone, mac.DeviceID(), model.PathLAN)
	settle(t, phone, remote)

	submitText(t, remote, "hello from the introduced device")
	waitClipboard(t, phone.clipboard, "hello from the introduced device")
}

// TestWakeRelayReachesEveryLink wakes every relay path that waits before its
// next attempt, not only one of them.
func TestWakeRelayReachesEveryLink(t *testing.T) {
	network := vnet.NewNetwork()
	bus := fake.NewBus()
	n := newRelayNode(t, network, bus, 23140, Config{})
	n.start(t)

	const waiters = 3
	done := make(chan bool, waiters)
	for range waiters {
		go func() { done <- n.pauseRelay(ctxOf(t), time.Hour) }()
	}
	// Let every waiter reach the select.
	time.Sleep(50 * time.Millisecond)
	n.wakeRelay()

	for i := range waiters {
		select {
		case ok := <-done:
			if !ok {
				t.Fatalf("waiter %d gave up instead of waking", i)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("only %d of %d relay waiters woke up", i, waiters)
		}
	}
}

// TestTakeoverMatrix covers the whole bearer matrix for each content kind in
// both dial directions: the local network always wins, text prefers Bluetooth
// over the relay and images and files never move to Bluetooth.
func TestTakeoverMatrix(t *testing.T) {
	orders := []struct {
		kind  model.Kind
		paths []model.Path // strongest first
	}{
		{model.KindText, []model.Path{model.PathLAN, model.PathBluetooth, model.PathRelay}},
		{model.KindImage, []model.Path{model.PathLAN, model.PathRelay, model.PathBluetooth}},
		{model.KindFiles, []model.Path{model.PathLAN, model.PathRelay, model.PathBluetooth}},
	}
	directions := []struct {
		name            string
		incoming        bool
		currentIncoming bool
	}{
		{"outgoing after outgoing", false, false},
		{"outgoing after incoming", false, true},
		{"incoming after outgoing", true, false},
		{"incoming after incoming", true, true},
	}
	low := model.DeviceID{1}
	high := model.DeviceID{2}

	for _, order := range orders {
		for currentRank, current := range order.paths {
			for nextRank, next := range order.paths {
				if current == next {
					// A connection in the direction of the current one
					// replaces nothing; the other direction is the tie-break
					// covered below.
					for _, direction := range directions {
						if direction.incoming != direction.currentIncoming {
							continue
						}
						if takesOver(low, high, direction.incoming, direction.currentIncoming, current, next, order.kind) {
							t.Errorf("%s: %s replaces the same %s path for %s", direction.name, next, current, order.kind)
						}
					}
					continue
				}
				want := nextRank < currentRank
				for _, direction := range directions {
					got := takesOver(low, high, direction.incoming, direction.currentIncoming, current, next, order.kind)
					if got != want {
						t.Errorf("%s: %s -> %s for %s is %v, want %v", direction.name, current, next, order.kind, got, want)
					}
				}
			}
		}
	}

	// A simultaneous dial on one path keeps the connection of the lower device.
	if takesOver(low, high, true, false, model.PathLAN, model.PathLAN, model.KindText) {
		t.Error("the lower device accepted the connection of the higher device")
	}
	if !takesOver(high, low, true, false, model.PathLAN, model.PathLAN, model.KindText) {
		t.Error("the higher device kept its outgoing connection instead of accepting the lower one")
	}
	if !takesOver(low, high, false, true, model.PathLAN, model.PathLAN, model.KindText) {
		t.Error("the lower device did not replace the connection the higher device opened")
	}
	if takesOver(high, low, false, true, model.PathLAN, model.PathLAN, model.KindText) {
		t.Error("the higher device replaced the connection of the lower device")
	}
}

// eventRecorder collects the events of a node, so a test can count them.
type eventRecorder struct {
	mu     sync.Mutex
	events []Event
	done   chan struct{}
}

// recordEvents subscribes to the node and records its events until the test
// ends.
func recordEvents(t *testing.T, n *testNode) *eventRecorder {
	t.Helper()

	sub := n.Subscribe()
	recorder := &eventRecorder{done: make(chan struct{})}
	go func() {
		defer close(recorder.done)
		for event := range sub.Events() {
			recorder.mu.Lock()
			recorder.events = append(recorder.events, event)
			recorder.mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		sub.Close()
		<-recorder.done
	})
	return recorder
}

// count returns the number of events of the kind about the peer.
func (r *eventRecorder) count(kind EventKind, peer model.DeviceID) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	count := 0
	for _, event := range r.events {
		if event.Kind == kind && event.Peer == peer {
			count++
		}
	}
	return count
}

// onlinePaths returns the paths of the peer-online events about the peer.
func (r *eventRecorder) onlinePaths(peer model.DeviceID) []model.Path {
	r.mu.Lock()
	defer r.mu.Unlock()
	paths := make([]model.Path, 0, 2)
	for _, event := range r.events {
		if event.Kind == EventPeerOnline && event.Peer == peer {
			paths = append(paths, event.Path)
		}
	}
	return paths
}

// reset forgets the events recorded so far.
func (r *eventRecorder) reset() {
	r.mu.Lock()
	r.events = nil
	r.mu.Unlock()
}

// describe returns a short list of the recorded events for a failure.
func (r *eventRecorder) describe() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	parts := make([]string, 0, len(r.events))
	for _, event := range r.events {
		if event.Kind == EventTransfer {
			parts = append(parts, "transfer/"+event.Transfer.ID+"/"+event.Transfer.State.String())
			continue
		}
		parts = append(parts, event.Kind.String()+"/"+event.Path.String())
	}
	return fmt.Sprint(parts)
}

// waitCount waits until the recorder holds at least want events of the kind
// about the peer.
func (r *eventRecorder) waitCount(t *testing.T, kind EventKind, peer model.DeviceID, want int) {
	t.Helper()

	deadline := time.Now().Add(testTimeout)
	for time.Now().Before(deadline) {
		if r.count(kind, peer) >= want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("%d of %d %s events for %s within %v", r.count(kind, peer), want, kind, peer, testTimeout)
}

// checkSingleSession checks that the node keeps exactly one live session with
// the peer.
func checkSingleSession(t *testing.T, n *testNode, peer model.DeviceID) {
	t.Helper()

	links := n.linkList()
	if len(links) != 1 || links[0].id != peer {
		t.Fatalf("%s keeps %d links (%s), want one with %s", n.DeviceID(), len(links), n.linkState(peer), peer)
	}
	if online, _ := links[0].status(); !online {
		t.Fatalf("%s has no live session with %s (%s)", n.DeviceID(), peer, n.linkState(peer))
	}
}

// checkMigration checks the domain effects of one path change: one session with
// the peer and exactly one peer-online event for the new path.
func checkMigration(t *testing.T, n *testNode, events *eventRecorder, peer model.DeviceID, path model.Path) {
	t.Helper()

	checkSingleSession(t, n, peer)
	paths := events.onlinePaths(peer)
	if len(paths) != 1 || paths[0] != path {
		t.Fatalf("%s reported the online paths %v for %s, want [%s] (events %s)", n.DeviceID(), paths, peer, path, events.describe())
	}
}

// waitLinkCount waits until the adapter holds the wanted number of links.
func waitLinkCount(t *testing.T, adapter *fake.Bluetooth, want int) {
	t.Helper()

	deadline := time.Now().Add(testTimeout)
	for time.Now().Before(deadline) {
		if adapter.LinkCount() == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the adapter holds %d Bluetooth links within %v, want %d", adapter.LinkCount(), testTimeout, want)
}

// startBluetoothRelayPair starts two paired devices with a radio and relay
// access. The local network carries nothing, so they meet over the relay.
func startBluetoothRelayPair(t *testing.T, base int) bluetoothPair {
	t.Helper()

	network := vnet.NewNetwork()
	t.Cleanup(func() { _ = network.Close() })
	bus := fake.NewBus()
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })
	server := startNodeTestRelay(t)

	trusted := relay.Config{TLS: &tls.Config{InsecureSkipVerify: true}}
	tune := func(cfg *Config) {
		cfg.Relay = trusted
		cfg.Limits.RelayDelay = 300 * time.Millisecond
		cfg.Limits.RelayGrace = time.Second
	}
	pair := bluetoothPair{
		radio:    radio,
		aAdapter: radio.Adapter(),
		bAdapter: radio.Adapter(),
	}
	pair.a = newBluetoothNodeWith(t, network, bus, pair.aAdapter, base, tune)
	pair.b = newBluetoothNodeWith(t, network, bus, pair.bAdapter, base+4, tune)
	for _, n := range []*testNode{pair.a, pair.b} {
		n.start(t)
	}
	pair.a.pair(t, pair.b)
	pair.b.pair(t, pair.a)
	waitPath(t, pair.a, pair.b.DeviceID(), model.PathLAN)
	for _, n := range []*testNode{pair.a, pair.b} {
		setRelay(t, n, server.url)
	}
	blockLocalNetwork(t, pair.a, pair.b)
	waitPath(t, pair.a, pair.b.DeviceID(), model.PathRelay)
	waitPath(t, pair.b, pair.a.DeviceID(), model.PathRelay)
	enableBluetooth(t, pair.a, pair.b)
	return pair
}

// submitTextAsync puts text into the clipboard and returns the error, so several
// devices can announce at the same time.
func submitTextAsync(n *testNode, text string) error {
	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	_, err := n.Clip().Submit(ctx, ports.Content{
		Representations: []ports.Representation{{MIME: clip.MIMETextPlain, Data: []byte(text)}},
	})
	return err
}

// TestMigrationRelayToBluetoothToLAN moves one text session over both direct
// bearers and checks a single session and a single online event per step.
func TestMigrationRelayToBluetoothToLAN(t *testing.T) {
	pair := startBluetoothRelayPair(t, 25400)
	aID, bID := pair.a.DeviceID(), pair.b.DeviceID()
	aEvents := recordEvents(t, pair.a)
	bEvents := recordEvents(t, pair.b)

	// A text item on the relay path starts the bounded discovery burst on both
	// devices.
	submitText(t, pair.a, "text moves the relay session to bluetooth")
	waitPath(t, pair.a, bID, model.PathBluetooth)
	waitPath(t, pair.b, aID, model.PathBluetooth)
	settle(t, pair.a, pair.b)
	checkMigration(t, pair.a, aEvents, bID, model.PathBluetooth)
	checkMigration(t, pair.b, bEvents, aID, model.PathBluetooth)
	waitLinkCount(t, pair.aAdapter, 1)
	waitLinkCount(t, pair.bAdapter, 1)
	waitClipboard(t, pair.b.clipboard, "text moves the relay session to bluetooth")

	// The next text travels over Bluetooth.
	aEvents.reset()
	bEvents.reset()
	submitText(t, pair.a, "text over bluetooth")
	waitClipboard(t, pair.b.clipboard, "text over bluetooth")
	waitPath(t, pair.a, bID, model.PathBluetooth)
	if paths := aEvents.onlinePaths(bID); len(paths) != 0 {
		t.Fatalf("a text over bluetooth reported the online paths %v", paths)
	}

	// The local network comes back and replaces Bluetooth on both devices.
	aEvents.reset()
	bEvents.reset()
	pair.a.sockets.reconnect()
	pair.b.sockets.reconnect()
	waitPath(t, pair.a, bID, model.PathLAN)
	waitPath(t, pair.b, aID, model.PathLAN)
	settle(t, pair.a, pair.b)
	checkMigration(t, pair.a, aEvents, bID, model.PathLAN)
	checkMigration(t, pair.b, bEvents, aID, model.PathLAN)
	waitLinkCount(t, pair.aAdapter, 0)
	waitLinkCount(t, pair.bAdapter, 0)

	submitText(t, pair.a, "text over the local network")
	waitClipboard(t, pair.b.clipboard, "text over the local network")
	waitPath(t, pair.a, bID, model.PathLAN)
	waitPath(t, pair.b, aID, model.PathLAN)
}

// TestMigrationSimultaneousCandidates has both devices announce text at once, so
// each starts a burst and dials the candidate of the other one. One session and
// one online event remain per device.
func TestMigrationSimultaneousCandidates(t *testing.T) {
	pair := startBluetoothRelayPair(t, 25500)
	aID, bID := pair.a.DeviceID(), pair.b.DeviceID()
	aEvents := recordEvents(t, pair.a)
	bEvents := recordEvents(t, pair.b)

	start := make(chan struct{})
	results := make(chan error, 2)
	announce := func(n *testNode, text string) {
		<-start
		results <- submitTextAsync(n, text)
	}
	go announce(pair.a, "simultaneous text from the first device")
	go announce(pair.b, "simultaneous text from the second device")
	close(start)
	for range 2 {
		if err := <-results; err != nil {
			t.Fatalf("submit text: %v", err)
		}
	}

	waitPath(t, pair.a, bID, model.PathBluetooth)
	waitPath(t, pair.b, aID, model.PathBluetooth)
	settle(t, pair.a, pair.b)
	checkMigration(t, pair.a, aEvents, bID, model.PathBluetooth)
	checkMigration(t, pair.b, bEvents, aID, model.PathBluetooth)
	waitLinkCount(t, pair.aAdapter, 1)
	waitLinkCount(t, pair.bAdapter, 1)
	waitClipboard(t, pair.a.clipboard, "simultaneous text from the second device")
	waitClipboard(t, pair.b.clipboard, "simultaneous text from the first device")

	// Both devices return to the local network at once, another simultaneous
	// dial on one path.
	aEvents.reset()
	bEvents.reset()
	pair.a.sockets.reconnect()
	pair.b.sockets.reconnect()
	waitPath(t, pair.a, bID, model.PathLAN)
	waitPath(t, pair.b, aID, model.PathLAN)
	settle(t, pair.a, pair.b)
	checkMigration(t, pair.a, aEvents, bID, model.PathLAN)
	checkMigration(t, pair.b, bEvents, aID, model.PathLAN)
	waitLinkCount(t, pair.aAdapter, 0)
	waitLinkCount(t, pair.bAdapter, 0)
}

// TestMigrationBluetoothFallsBackToRelay drops the radio of one device while a
// text session runs. A new text falls back to the relay, and Bluetooth takes
// over again when the radio returns.
func TestMigrationBluetoothFallsBackToRelay(t *testing.T) {
	pair := startBluetoothRelayPair(t, 25600)
	aID, bID := pair.a.DeviceID(), pair.b.DeviceID()

	submitText(t, pair.a, "text moves the session to bluetooth")
	waitPath(t, pair.a, bID, model.PathBluetooth)
	waitPath(t, pair.b, aID, model.PathBluetooth)
	settle(t, pair.a, pair.b)

	// The radio of the first device goes away and takes the session with it.
	aEvents := recordEvents(t, pair.a)
	bEvents := recordEvents(t, pair.b)
	pair.aAdapter.SetAdapter(false)
	aEvents.waitCount(t, EventPeerOffline, bID, 1)
	bEvents.waitCount(t, EventPeerOffline, aID, 1)
	waitOffline(t, pair.a, bID)
	waitOffline(t, pair.b, aID)

	// The text path falls back to the relay without a new item. The next text
	// then travels over it.
	waitPath(t, pair.a, bID, model.PathRelay)
	waitPath(t, pair.b, aID, model.PathRelay)
	settle(t, pair.a, pair.b)
	checkMigration(t, pair.a, aEvents, bID, model.PathRelay)
	checkMigration(t, pair.b, bEvents, aID, model.PathRelay)
	submitText(t, pair.a, "text after the radio went away")
	waitClipboard(t, pair.b.clipboard, "text after the radio went away")

	// The radio returns and text prefers Bluetooth again.
	pair.aAdapter.SetAdapter(true)
	waitBluetoothRunning(t, pair.a)
	aEvents.reset()
	bEvents.reset()
	submitText(t, pair.a, "text after the radio came back")
	waitPath(t, pair.a, bID, model.PathBluetooth)
	waitPath(t, pair.b, aID, model.PathBluetooth)
	settle(t, pair.a, pair.b)
	checkMigration(t, pair.a, aEvents, bID, model.PathBluetooth)
	checkMigration(t, pair.b, bEvents, aID, model.PathBluetooth)
	waitClipboard(t, pair.b.clipboard, "text after the radio came back")
}
