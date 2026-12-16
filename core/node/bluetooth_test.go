package node

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/clip"
	"github.com/lebe-dev/unison/core/discovery"
	"github.com/lebe-dev/unison/core/history"
	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/policy"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/core/ports/fake"
	"github.com/lebe-dev/unison/core/relay"
	"github.com/lebe-dev/unison/core/transport"
	"github.com/lebe-dev/unison/core/transport/vnet"
)

// bluetoothPair is a group of two devices that share one emulated radio.
type bluetoothPair struct {
	radio    *fake.Radio
	a, b     *testNode
	aAdapter *fake.Bluetooth
	bAdapter *fake.Bluetooth
}

// newBluetoothNode creates a node with an adapter of the radio and short
// connection timeouts, so a blocked local network is noticed quickly.
func newBluetoothNode(t *testing.T, network *vnet.Network, bus *fake.Bus, radio *fake.Radio, base int) *testNode {
	t.Helper()

	return newBluetoothNodeWith(t, network, bus, radio.Adapter(), base, nil)
}

// newBluetoothNodeWith creates a node with the given adapter and lets the test
// change its settings.
func newBluetoothNodeWith(t *testing.T, network *vnet.Network, bus *fake.Bus, adapter ports.Bluetooth, base int, tune func(*Config)) *testNode {
	t.Helper()

	return newTestNodeWith(t, network, bus, base, t.TempDir(), fake.NewKeystore(), func(cfg *Config) {
		fastTransport(cfg)
		cfg.Transport = transport.Config{
			KeepAlive:        100 * time.Millisecond,
			IdleTimeout:      2 * time.Second,
			HandshakeTimeout: 2 * time.Second,
		}
		cfg.Limits.DialTimeout = 2 * time.Second
		cfg.Bluetooth = adapter
		if tune != nil {
			tune(cfg)
		}
	})
}

// startBluetoothPair starts two paired devices with the local network up.
func startBluetoothPair(t *testing.T, base int) bluetoothPair {
	t.Helper()

	network := vnet.NewNetwork()
	bus := fake.NewBus()
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })

	aAdapter := radio.Adapter()
	bAdapter := radio.Adapter()
	pair := bluetoothPair{
		radio:    radio,
		a:        newBluetoothNodeWith(t, network, bus, aAdapter, base, nil),
		b:        newBluetoothNodeWith(t, network, bus, bAdapter, base+4, nil),
		aAdapter: aAdapter,
		bAdapter: bAdapter,
	}
	for _, n := range []*testNode{pair.a, pair.b} {
		n.start(t)
	}
	pair.a.pair(t, pair.b)
	pair.b.pair(t, pair.a)
	waitPath(t, pair.a, pair.b.DeviceID(), model.PathLAN)
	return pair
}

// enableBluetooth turns the Bluetooth path on and waits until the radio runs.
func enableBluetooth(t *testing.T, nodes ...*testNode) {
	t.Helper()

	for _, n := range nodes {
		if err := n.SetBluetoothEnabled(context.Background(), true); err != nil {
			t.Fatalf("enable bluetooth: %v", err)
		}
		waitBluetoothRunning(t, n)
	}
}

// waitBluetoothRunning waits until the node runs a radio session.
func waitBluetoothRunning(t *testing.T, n *testNode) {
	t.Helper()

	deadline := time.Now().Add(testTimeout)
	for time.Now().Before(deadline) {
		if n.bluetoothRunning() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	state, running := n.BluetoothState()
	t.Fatalf("the Bluetooth radio did not start within %v (running %v, state %+v)", testTimeout, running, state)
}

// blockLocalNetwork drops every datagram of the local network of the nodes.
func blockLocalNetwork(t *testing.T, nodes ...*testNode) {
	t.Helper()

	for _, n := range nodes {
		n.sockets.disconnect()
	}
}

// connectBluetoothText moves the pair to the Bluetooth path with a first text
// item and returns once both sides report the path.
func connectBluetoothText(t *testing.T, pair bluetoothPair) {
	t.Helper()

	blockLocalNetwork(t, pair.a, pair.b)
	waitOffline(t, pair.a, pair.b.DeviceID())
	waitOffline(t, pair.b, pair.a.DeviceID())

	submitText(t, pair.a, "hi")
	waitPath(t, pair.a, pair.b.DeviceID(), model.PathBluetooth)
	waitPath(t, pair.b, pair.a.DeviceID(), model.PathBluetooth)
}

// waitBluetoothEvent waits until a Bluetooth state event matches want.
func waitBluetoothEvent(t *testing.T, sub *Subscriber, want func(*BluetoothStatus) bool) Event {
	t.Helper()

	timeout := time.After(testTimeout)
	for {
		select {
		case event, ok := <-sub.Events():
			if !ok {
				t.Fatal("subscription closed while waiting for a Bluetooth state")
			}
			if event.Kind == EventBluetoothState && event.Bluetooth != nil && want(event.Bluetooth) {
				return event
			}
		case <-timeout:
			t.Fatalf("no Bluetooth state event within %v", testTimeout)
		}
	}
}

// TestBluetoothStatus checks the reported state of the path and the events that
// follow a change.
func TestBluetoothStatus(t *testing.T) {
	network := vnet.NewNetwork()
	bus := fake.NewBus()
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })
	adapter := radio.Adapter()
	n := newBluetoothNodeWith(t, network, bus, adapter, 3900, nil)
	n.start(t)

	status, err := n.BluetoothStatus(ctxOf(t))
	if err != nil {
		t.Fatalf("read the Bluetooth status: %v", err)
	}
	if !status.Supported || status.Enabled || !status.PreferText {
		t.Fatalf("initial status is %+v", status)
	}
	if status.Permission != ports.PermissionGranted || status.Adapter != ports.AdapterOn {
		t.Fatalf("initial radio state is %+v", status)
	}

	events := n.subscribe(t)
	if err := n.SetBluetoothEnabled(ctxOf(t), true); err != nil {
		t.Fatalf("enable bluetooth: %v", err)
	}
	event := waitBluetoothEvent(t, events, func(s *BluetoothStatus) bool { return s.Enabled })
	if !event.Bluetooth.PreferText {
		t.Error("the event lost the text preference")
	}

	if err := n.SetBluetoothPreferText(ctxOf(t), false); err != nil {
		t.Fatalf("set the text preference: %v", err)
	}
	waitBluetoothEvent(t, events, func(s *BluetoothStatus) bool { return !s.PreferText })

	waitBluetoothRunning(t, n)
	adapter.SetAdapter(false)
	waitBluetoothEvent(t, events, func(s *BluetoothStatus) bool { return s.Adapter == ports.AdapterOff })
}

// capabilityBluetooth counts radio reads and reports a static capability.
type capabilityBluetooth struct {
	*fake.Bluetooth
	states atomic.Int32
	scans  atomic.Int32
}

// State counts a read of the live radio state.
func (b *capabilityBluetooth) State() ports.BluetoothState {
	b.states.Add(1)
	return b.Bluetooth.State()
}

// Capability reports the platform without touching the radio.
func (b *capabilityBluetooth) Capability() ports.BluetoothState {
	return ports.BluetoothState{Supported: true}
}

// Scan counts a discovery burst.
func (b *capabilityBluetooth) Scan(ctx context.Context) (<-chan ports.BluetoothCandidate, error) {
	b.scans.Add(1)
	return b.Bluetooth.Scan(ctx)
}

// TestBluetoothStatusKeepsTheRadioClosedWhileDisabled checks that a disabled
// path reads only the backend capability, so it never opens the radio or asks
// for the system permission.
func TestBluetoothStatusKeepsTheRadioClosedWhileDisabled(t *testing.T) {
	network := vnet.NewNetwork()
	bus := fake.NewBus()
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })
	adapter := &capabilityBluetooth{Bluetooth: radio.Adapter()}
	n := newBluetoothNodeWith(t, network, bus, adapter, 3908, nil)
	n.start(t)

	status, err := n.BluetoothStatus(ctxOf(t))
	if err != nil {
		t.Fatalf("read the Bluetooth status: %v", err)
	}
	if !status.Supported || status.Enabled {
		t.Fatalf("status of a disabled path is %+v", status)
	}
	if got := adapter.states.Load(); got != 0 {
		t.Fatalf("the disabled path read the radio state %d times", got)
	}

	enableBluetooth(t, n)
	waitBluetoothRunning(t, n)
	deadline := time.Now().Add(testTimeout)
	for adapter.states.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if adapter.states.Load() == 0 {
		t.Fatal("an enabled path never read the radio state")
	}
}

// TestBluetoothStatusWithoutRadio checks the state of a platform without a
// Bluetooth backend.
func TestBluetoothStatusWithoutRadio(t *testing.T) {
	n := newTestNode(t, vnet.NewNetwork(), fake.NewBus(), 3904)
	n.start(t)

	status, err := n.BluetoothStatus(ctxOf(t))
	if err != nil {
		t.Fatalf("read the Bluetooth status: %v", err)
	}
	if status.Supported {
		t.Fatal("a node without a radio reports Bluetooth support")
	}
	if status.Enabled || !status.PreferText {
		t.Fatalf("defaults of a node without a radio are %+v", status)
	}
}

// TestBluetoothTextSync checks that a text item reaches the peer over Bluetooth
// when the local network is gone.
func TestBluetoothTextSync(t *testing.T) {
	pair := startBluetoothPair(t, 24000)
	enableBluetooth(t, pair.a, pair.b)
	connectBluetoothText(t, pair)

	submitText(t, pair.a, "second text over bluetooth")
	waitClipboard(t, pair.b.clipboard, "second text over bluetooth")
}

// TestBluetoothTextLimitKeepsMetadata checks that text above the Bluetooth limit
// is recorded as metadata and never applied.
func TestBluetoothTextLimitKeepsMetadata(t *testing.T) {
	pair := startBluetoothPair(t, 24100)
	enableBluetooth(t, pair.a, pair.b)
	connectBluetoothText(t, pair)

	if err := pair.b.Store().Settings().SetInt(context.Background(), policy.BluetoothMaxSizeKey, 16); err != nil {
		t.Fatalf("set the bluetooth limit: %v", err)
	}
	if err := pair.b.ReloadPolicy(context.Background()); err != nil {
		t.Fatalf("reload the policy: %v", err)
	}

	const long = "this text is longer than sixteen bytes"
	submitText(t, pair.a, long)

	deadline := time.Now().Add(testTimeout)
	for time.Now().Before(deadline) {
		items, err := pair.b.History().List(context.Background(), history.ListFilter{})
		if err != nil {
			t.Fatalf("list the history: %v", err)
		}
		if len(items) < 2 {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		content, ok := pair.b.clipboard.LastWrite()
		if ok {
			for _, representation := range content.Representations {
				if string(representation.Data) == long {
					t.Fatal("the peer applied text above the Bluetooth limit")
				}
			}
		}
		return
	}
	t.Fatalf("the peer did not record the item within %v", testTimeout)
}

// TestBluetoothImageNeedsRelay checks that an image announced while the peer is
// reachable over Bluetooth moves the session back to the relay.
func TestBluetoothImageNeedsRelay(t *testing.T) {
	network := vnet.NewNetwork()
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
	a := newBluetoothNodeWith(t, network, bus, radio.Adapter(), 24200, tune)
	b := newBluetoothNodeWith(t, network, bus, radio.Adapter(), 24204, tune)
	for _, n := range []*testNode{a, b} {
		n.start(t)
	}
	a.pair(t, b)
	b.pair(t, a)

	for _, n := range []*testNode{a, b} {
		setRelay(t, n, server.url)
	}
	blockLocalNetwork(t, a, b)
	waitPath(t, a, b.DeviceID(), model.PathRelay)
	waitPath(t, b, a.DeviceID(), model.PathRelay)

	enableBluetooth(t, a, b)
	submitText(t, a, "text moves the session to bluetooth")
	waitPath(t, a, b.DeviceID(), model.PathBluetooth)
	waitPath(t, b, a.DeviceID(), model.PathBluetooth)

	// An image cannot travel over Bluetooth, so the session returns to the
	// relay on both sides.
	item := model.ClipItem{Kind: model.KindImage}
	if err := a.Announce(context.Background(), item, clip.AnnouncementSubmit); err != nil {
		t.Fatalf("announce an image: %v", err)
	}
	waitPath(t, a, b.DeviceID(), model.PathRelay)
	waitPath(t, b, a.DeviceID(), model.PathRelay)
}

// TestBluetoothFailureKeepsPeerReachable checks that a failed Bluetooth attempt
// never marks a peer unreachable while the relay session is alive.
func TestBluetoothFailureKeepsPeerReachable(t *testing.T) {
	network := vnet.NewNetwork()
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
	a := newBluetoothNodeWith(t, network, bus, radio.Adapter(), 24240, tune)
	b := newBluetoothNodeWith(t, network, bus, radio.Adapter(), 24244, tune)
	for _, n := range []*testNode{a, b} {
		n.start(t)
	}
	a.pair(t, b)
	b.pair(t, a)
	for _, n := range []*testNode{a, b} {
		setRelay(t, n, server.url)
	}
	a.sockets.disconnect()
	b.sockets.disconnect()
	waitPath(t, a, b.DeviceID(), model.PathRelay)
	enableBluetooth(t, a, b)

	events := a.subscribe(t)
	candidate := ports.BluetoothCandidate{
		ID:   "link-404",
		Addr: bluetooth.NewAddr("link-404"),
	}
	a.tryBluetoothCandidate(context.Background(), b.DeviceID(), model.ClipItem{}, candidate)

	state, err := a.Peer(context.Background(), b.DeviceID())
	if err != nil {
		t.Fatalf("peer state: %v", err)
	}
	if !state.Online || state.Unreachable || state.Path != model.PathRelay {
		t.Fatalf("state after a failed Bluetooth attempt = %+v, want an online relay peer", state)
	}
	select {
	case event := <-events.Events():
		if event.Kind == EventPeerUnreachable {
			t.Fatalf("a failed Bluetooth attempt marked the peer unreachable: %v", event.Err)
		}
	case <-time.After(200 * time.Millisecond):
	}
}

// TestBluetoothPathPriority checks the bearer order of every content kind.
func TestBluetoothPathPriority(t *testing.T) {
	cases := []struct {
		kind      model.Kind
		winner    model.Path
		loser     model.Path
		wantWin   bool
		statement string
	}{
		{model.KindText, model.PathBluetooth, model.PathRelay, true, "text prefers bluetooth over the relay"},
		{model.KindText, model.PathRelay, model.PathBluetooth, false, "the relay does not take text from bluetooth"},
		{model.KindText, model.PathBluetooth, model.PathLAN, false, "bluetooth does not take text from the local network"},
		{model.KindText, model.PathLAN, model.PathBluetooth, true, "the local network takes text from bluetooth"},
		{model.KindImage, model.PathRelay, model.PathBluetooth, true, "the relay takes an image from bluetooth"},
		{model.KindImage, model.PathBluetooth, model.PathRelay, false, "bluetooth never takes an image"},
		{model.KindFiles, model.PathRelay, model.PathBluetooth, true, "the relay takes files from bluetooth"},
		{model.KindFiles, model.PathLAN, model.PathRelay, true, "the local network takes files from the relay"},
	}
	for _, c := range cases {
		got := pathRank(c.winner, c.kind) > pathRank(c.loser, c.kind)
		if got != c.wantWin {
			t.Errorf("%s: rank(%s)=%d, rank(%s)=%d", c.statement, c.winner, pathRank(c.winner, c.kind), c.loser, pathRank(c.loser, c.kind))
		}
	}
	if pathRank(model.PathUnknown, model.KindText) != -1 {
		t.Fatal("an unknown path is ranked above nothing")
	}
}

// TestBluetoothFilesRefusedOnBluetooth checks that an explicit file offer over
// Bluetooth is refused with the typed text-only reason.
func TestBluetoothFilesRefusedOnBluetooth(t *testing.T) {
	pair := startBluetoothPair(t, 24300)
	enableBluetooth(t, pair.a, pair.b)
	connectBluetoothText(t, pair)

	path := filepath.Join(t.TempDir(), "note.txt")
	if err := os.WriteFile(path, []byte("a file that bluetooth cannot carry"), 0o600); err != nil {
		t.Fatalf("write the file: %v", err)
	}
	_, err := pair.a.Share().SendPaths(context.Background(), []string{path}, []model.DeviceID{pair.b.DeviceID()})
	var refusal policy.BluetoothKindError
	if !errors.As(err, &refusal) {
		t.Fatalf("send over bluetooth = %v, want a Bluetooth refusal", err)
	}
	if refusal.Kind != model.KindFiles {
		t.Fatalf("refused kind = %s, want files", refusal.Kind)
	}
	if transfers := pair.a.Share().Transfers(); len(transfers) != 0 {
		t.Fatalf("%d transfers were offered over bluetooth", len(transfers))
	}
}

// TestBluetoothUnknownPeerRefused checks that a device the peer does not trust
// never opens a session, even when it finds the peer over Bluetooth.
func TestBluetoothUnknownPeerRefused(t *testing.T) {
	network := vnet.NewNetwork()
	bus := fake.NewBus()
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })

	a := newBluetoothNode(t, network, bus, radio, 24400)
	b := newBluetoothNode(t, network, bus, radio, 24404)
	for _, n := range []*testNode{a, b} {
		n.start(t)
	}
	// Only a knows b: b refuses the certificate of a.
	a.pair(t, b)
	enableBluetooth(t, a, b)
	blockLocalNetwork(t, a, b)

	submitText(t, a, "a text that never arrives")
	time.Sleep(1500 * time.Millisecond)

	if a.online(b.DeviceID()) {
		t.Fatalf("a opened a session with a device that does not trust it (%s)", a.linkState(b.DeviceID()))
	}
	if b.lookup(a.DeviceID()) != nil {
		t.Fatal("b created a link for an untrusted device")
	}
}

// TestBluetoothRevokedPeerRefused checks that a revoked device is closed before
// a session opens.
func TestBluetoothRevokedPeerRefused(t *testing.T) {
	pair := startBluetoothPair(t, 24500)
	enableBluetooth(t, pair.a, pair.b)

	if err := pair.b.RevokePeer(context.Background(), pair.a.DeviceID()); err != nil {
		t.Fatalf("revoke the peer: %v", err)
	}
	blockLocalNetwork(t, pair.a, pair.b)
	waitOffline(t, pair.a, pair.b.DeviceID())

	submitText(t, pair.a, "a text from a revoked device")
	time.Sleep(1500 * time.Millisecond)

	if pair.b.online(pair.a.DeviceID()) {
		t.Fatal("the revoked device opened a session")
	}
}

// TestBluetoothTrustedReconnect checks that the peer comes back over Bluetooth
// after the radio session was cycled.
func TestBluetoothTrustedReconnect(t *testing.T) {
	pair := startBluetoothPair(t, 24600)
	enableBluetooth(t, pair.a, pair.b)
	connectBluetoothText(t, pair)

	// The adapter goes away and comes back, which drops every link.
	pair.aAdapter.SetAdapter(false)
	waitOffline(t, pair.a, pair.b.DeviceID())
	pair.aAdapter.SetAdapter(true)
	waitBluetoothRunning(t, pair.a)

	submitText(t, pair.a, "back over bluetooth")
	waitPath(t, pair.a, pair.b.DeviceID(), model.PathBluetooth)
	waitClipboard(t, pair.b.clipboard, "back over bluetooth")
}

// TestBluetoothDisabledKeepsLAN checks that the Bluetooth setting stays inert
// when it is off: the radio never runs, no link opens and the local network
// keeps carrying text.
func TestBluetoothDisabledKeepsLAN(t *testing.T) {
	pair := startBluetoothPair(t, 24700)

	submitText(t, pair.a, "text on the local network")
	waitClipboard(t, pair.b.clipboard, "text on the local network")

	if pair.a.bluetoothRunning() {
		t.Fatal("the radio runs while the Bluetooth setting is off")
	}
	if _, running := pair.a.BluetoothState(); running {
		t.Fatal("the Bluetooth state reports a running path")
	}
	for _, n := range []*testNode{pair.a, pair.b} {
		if adapter, ok := n.bt.(*fake.Bluetooth); ok && adapter.LinkCount() != 0 {
			t.Fatalf("%s has %d Bluetooth links while the path is off", n.DeviceID(), adapter.LinkCount())
		}
	}
}

// TestBluetoothNilKeepsRelay checks that a node without a radio keeps the relay
// path and never fails on the Bluetooth setting.
func TestBluetoothNilKeepsRelay(t *testing.T) {
	network := vnet.NewNetwork()
	bus := fake.NewBus()
	server := startNodeTestRelay(t)
	trusted := relay.Config{TLS: &tls.Config{InsecureSkipVerify: true}}

	a := newRelayNode(t, network, bus, 24800, Config{Relay: trusted})
	b := newRelayNode(t, network, bus, 24804, Config{Relay: trusted})
	for _, n := range []*testNode{a, b} {
		n.start(t)
	}
	a.pair(t, b)
	b.pair(t, a)
	for _, n := range []*testNode{a, b} {
		setRelay(t, n, server.url)
	}
	a.sockets.disconnect()
	b.sockets.disconnect()
	waitPath(t, a, b.DeviceID(), model.PathRelay)

	if err := a.SetBluetoothEnabled(context.Background(), true); err != nil {
		t.Fatalf("enable bluetooth without a radio: %v", err)
	}
	submitText(t, a, "text over the relay")
	waitClipboard(t, b.clipboard, "text over the relay")
	waitPath(t, a, b.DeviceID(), model.PathRelay)
}

// TestBluetoothUnsupportedKeepsLAN checks that an unsupported radio does not
// fail the node and does not disturb the local network.
func TestBluetoothUnsupportedKeepsLAN(t *testing.T) {
	network := vnet.NewNetwork()
	bus := fake.NewBus()
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })

	unsupported := radio.Adapter()
	unsupported.SetSupported(false)
	a := newTestNodeWith(t, network, bus, 24900, t.TempDir(), fake.NewKeystore(), func(cfg *Config) {
		fastTransport(cfg)
		cfg.Bluetooth = unsupported
	})
	b := newTestNode(t, network, bus, 24904)
	for _, n := range []*testNode{a, b} {
		n.start(t)
	}
	a.pair(t, b)
	b.pair(t, a)
	if err := a.SetBluetoothEnabled(context.Background(), true); err != nil {
		t.Fatalf("enable bluetooth without support: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if a.bluetoothRunning() {
		t.Fatal("an unsupported radio started a session")
	}

	submitText(t, a, "text without a radio")
	waitClipboard(t, b.clipboard, "text without a radio")
}

// TestBluetoothDiscoveryDeduplicated checks that a metadata update of the same
// candidate does not add a second entry.
func TestBluetoothDiscoveryDeduplicated(t *testing.T) {
	n := newTestNode(t, vnet.NewNetwork(), fake.NewBus(), 25000)
	candidate := ports.BluetoothCandidate{
		ID:       "link-7",
		Addr:     bluetooth.NewAddr("link-7"),
		Metadata: []byte{bluetooth.MetadataVersion, 0, 0, 0},
	}
	n.rememberBluetoothCandidate(candidate)
	candidate.Metadata = []byte{bluetooth.MetadataVersion, 0, 0, 0, 0}
	n.rememberBluetoothCandidate(candidate)

	candidates := n.bluetoothCandidates()
	if len(candidates) != 1 {
		t.Fatalf("%d candidates after one device announced twice", len(candidates))
	}
	endpoint, ok := candidates["link-7"]
	if !ok || endpoint.Kind != EndpointBluetooth {
		t.Fatalf("candidate = %+v, want one bluetooth endpoint", endpoint)
	}
}

// TestBluetoothMetadataTags checks that the advertised metadata carries the
// group discovery tag of the current epoch.
func TestBluetoothDiscoveryExpiresWithoutAnotherCandidate(t *testing.T) {
	n := newTestNode(t, vnet.NewNetwork(), fake.NewBus(), 25004)
	clock := fake.NewClock(time.Now())
	n.clock = clock
	n.rememberBluetoothCandidate(ports.BluetoothCandidate{
		ID: "link-8", Addr: bluetooth.NewAddr("link-8"),
	})
	clock.Advance(bluetoothCandidateTTL + time.Second)
	if candidates := n.bluetoothCandidates(); len(candidates) != 0 {
		t.Fatalf("%d expired candidates remained", len(candidates))
	}
}

func TestBluetoothMetadataTags(t *testing.T) {
	n := newTestNode(t, vnet.NewNetwork(), fake.NewBus(), 25100)
	n.start(t)

	key := []byte("0123456789abcdef0123456789abcdef")
	if err := n.Trust().SetDiscoveryKey(context.Background(), key); err != nil {
		t.Fatalf("set the discovery key: %v", err)
	}
	raw, err := n.bluetoothMetadata(context.Background())
	if err != nil {
		t.Fatalf("build the metadata: %v", err)
	}
	metadata, err := bluetooth.DecodeMetadata(raw)
	if err != nil {
		t.Fatalf("decode the metadata: %v", err)
	}
	if metadata.Flags&bluetooth.MetadataFlagMain == 0 || len(metadata.MainTags) != 1 {
		t.Fatalf("metadata = %+v, want one main tag", metadata)
	}
	if !bytes.Equal(metadata.MainTags[0][:], discovery.TagBytes(key, n.clock.Now())) {
		t.Fatal("the main tag does not match the discovery tag of the group key")
	}
}

// TestBluetoothNeverTakesOverLAN checks that a live local network session stays
// when the peer is also reachable over Bluetooth.
func TestBluetoothNeverTakesOverLAN(t *testing.T) {
	pair := startBluetoothPair(t, 25200)
	enableBluetooth(t, pair.a, pair.b)

	submitText(t, pair.a, "text on the local network")
	waitClipboard(t, pair.b.clipboard, "text on the local network")

	// Even a direct candidate must not replace the live session.
	candidate := ports.BluetoothCandidate{
		ID:   pair.bAdapter.ID(),
		Addr: bluetooth.NewAddr(pair.bAdapter.ID()),
	}
	pair.a.tryBluetoothCandidate(context.Background(), pair.b.DeviceID(), model.ClipItem{}, candidate)
	time.Sleep(300 * time.Millisecond)

	waitPath(t, pair.a, pair.b.DeviceID(), model.PathLAN)
	waitPath(t, pair.b, pair.a.DeviceID(), model.PathLAN)
}

// TestBluetoothBackoffIsSeparate checks that a failed Bluetooth attempt backs
// off its own path and does not block the local network attempt.
func TestBluetoothBackoffIsSeparate(t *testing.T) {
	l := newLink(model.DeviceID{1}, time.Unix(1_700_000_000, 0))
	now := time.Now()

	l.bluetoothFailed(now, 50*time.Millisecond, time.Second)
	if l.beginBluetoothDial(now.Add(10 * time.Millisecond)) {
		t.Fatal("a Bluetooth attempt started inside the backoff")
	}
	if !l.beginDial(dialConnect) {
		t.Fatal("the local network attempt was blocked by the Bluetooth backoff")
	}
	l.endDial()
	if !l.beginBluetoothDial(now.Add(100 * time.Millisecond)) {
		t.Fatal("the Bluetooth attempt stayed blocked after the backoff")
	}
	l.endBluetoothDial()

	l.noteTraffic(model.KindImage)
	if l.beginBluetoothDial(now.Add(time.Minute)) {
		t.Fatal("a Bluetooth attempt started for an image")
	}
}
