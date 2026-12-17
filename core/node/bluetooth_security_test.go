package node

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/discovery"
	"github.com/lebe-dev/unison/core/identity"
	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/core/ports/fake"
	"github.com/lebe-dev/unison/core/transport"
	"github.com/lebe-dev/unison/core/transport/vnet"
)

// countingAdapter counts the outgoing Bluetooth connections of one adapter.
type countingAdapter struct {
	*fake.Bluetooth
	connects atomic.Int64
}

// Connect counts the attempt and delegates to the emulated radio.
func (a *countingAdapter) Connect(ctx context.Context, candidate ports.BluetoothCandidate) (ports.BluetoothLink, error) {
	a.connects.Add(1)
	return a.Bluetooth.Connect(ctx, candidate)
}

// newBluetoothNodePort creates a node with short connection timeouts and an
// arbitrary Bluetooth port, so a test can wrap the emulated adapter.
func newBluetoothNodePort(t *testing.T, network *vnet.Network, bus *fake.Bus, adapter ports.Bluetooth, base int) *testNode {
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
	})
}

// certificatePeerVerifier accepts the certificate of one known identity and
// records that it saw it.
type certificatePeerVerifier struct {
	peer  transport.Peer
	calls atomic.Int64
}

// VerifyPeer reports the configured peer when the certificate carries its key.
func (v *certificatePeerVerifier) VerifyPeer(_ context.Context, cert *x509.Certificate) (transport.Peer, error) {
	v.calls.Add(1)
	key, ok := cert.PublicKey.(ed25519.PublicKey)
	if !ok || !bytes.Equal(key, v.peer.Public.Ed25519) {
		return transport.Peer{}, errors.New("another certificate")
	}
	return v.peer, nil
}

// TestBluetoothMetadataCarriesNoIdentity checks that the advertised record
// holds only the discovery tags and the pairing locator. A device name, device
// ID, platform, role or the discovery key itself must not appear.
func TestBluetoothMetadataCarriesNoIdentity(t *testing.T) {
	network := vnet.NewNetwork()
	bus := fake.NewBus()
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })

	n := newBluetoothNode(t, network, bus, radio, 27000)
	n.start(t)

	ctx := ctxOf(t)
	key := []byte("0123456789abcdef0123456789abcdef")
	if err := n.Trust().SetDiscoveryKey(ctx, key); err != nil {
		t.Fatalf("set the discovery key: %v", err)
	}

	raw, err := n.bluetoothMetadata(ctx)
	if err != nil {
		t.Fatalf("build the metadata: %v", err)
	}
	assertNoMetadataIdentity(t, n, key, raw)

	metadata, err := bluetooth.DecodeMetadata(raw)
	if err != nil {
		t.Fatalf("decode the metadata: %v", err)
	}
	if metadata.Flags&bluetooth.MetadataFlagMain == 0 || len(metadata.MainTags) != 1 {
		t.Fatalf("metadata = %+v, want one main tag", metadata)
	}
	if !bytes.Equal(metadata.MainTags[0][:], discovery.TagBytes(key, n.clock.Now())) {
		t.Fatal("the main tag is not the discovery tag of the group key")
	}
	if metadata.PairingLocator != nil {
		t.Fatal("metadata of a closed window carries a locator")
	}

	if err := n.OpenPairing(model.RolePersonal); err != nil {
		t.Fatalf("open the pairing window: %v", err)
	}
	defer func() { _ = n.ClosePairing() }()

	window := n.pairingWindow()
	if window == nil {
		t.Fatal("the pairing window is not open")
	}
	locator, ok := window.window.Locator()
	if !ok {
		t.Fatal("the open window has no locator")
	}
	raw, err = n.bluetoothMetadata(ctx)
	if err != nil {
		t.Fatalf("build the pairing metadata: %v", err)
	}
	assertNoMetadataIdentity(t, n, key, raw)
	metadata, err = bluetooth.DecodeMetadata(raw)
	if err != nil {
		t.Fatalf("decode the pairing metadata: %v", err)
	}
	if metadata.PairingLocator == nil || !bytes.Equal(metadata.PairingLocator[:], locator[:]) {
		t.Fatal("the pairing metadata does not carry the window locator")
	}
}

// assertNoMetadataIdentity rejects a record that contains identity or domain
// data of the node.
func assertNoMetadataIdentity(t *testing.T, n *testNode, key, raw []byte) {
	t.Helper()

	if len(raw) > bluetooth.MaxMetadataSize {
		t.Fatalf("metadata is %d bytes, limit %d", len(raw), bluetooth.MaxMetadataSize)
	}
	id := n.DeviceID()
	fields := map[string][]byte{
		"device id":        id[:],
		"device name":      []byte(n.cfg.Name),
		"platform":         []byte(n.cfg.Platform.String()),
		"discovery key":    key,
		"cert fingerprint": n.Identity().CertFingerprint().Bytes(),
	}
	for name, value := range fields {
		if bytes.Contains(raw, value) {
			t.Fatalf("the metadata exposes the %s", name)
		}
	}
}

// TestBluetoothSpoofedTagIsNotDialed checks that a candidate whose tag does not
// match a discovery tag costs no connection, and that one untagged candidate
// costs at most one attempt in a burst.
func TestBluetoothSpoofedTagIsNotDialed(t *testing.T) {
	network := vnet.NewNetwork()
	bus := fake.NewBus()
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })

	aAdapter := &countingAdapter{Bluetooth: radio.Adapter()}
	bAdapter := radio.Adapter()
	a := newBluetoothNodePort(t, network, bus, aAdapter, 27100)
	b := newBluetoothNodePort(t, network, bus, bAdapter, 27104)
	for _, n := range []*testNode{a, b} {
		n.start(t)
	}
	a.pair(t, b)
	b.pair(t, a)
	waitPath(t, a, b.DeviceID(), model.PathLAN)
	waitPath(t, b, a.DeviceID(), model.PathLAN)
	enableBluetooth(t, a, b)

	ctx := ctxOf(t)
	key := []byte("fedcba9876543210fedcba9876543210")
	if err := a.Trust().SetDiscoveryKey(ctx, key); err != nil {
		t.Fatalf("set the discovery key: %v", err)
	}

	// The peer advertises a tag that no group key produced.
	spoof := bluetooth.Tag{0xde, 0xad, 0xbe, 0xef, 0x01, 0x02, 0x03, 0x04}
	spoofed, err := bluetooth.EncodeMetadata(bluetooth.Metadata{
		Flags:    bluetooth.MetadataFlagMain,
		MainTags: []bluetooth.Tag{spoof},
	})
	if err != nil {
		t.Fatalf("encode the spoofed metadata: %v", err)
	}
	if err := bAdapter.UpdateMetadata(spoofed); err != nil {
		t.Fatalf("advertise the spoofed tag: %v", err)
	}

	blockLocalNetwork(t, a, b)
	waitOffline(t, a, b.DeviceID())
	submitText(t, a, "a text for a spoofed tag")
	time.Sleep(1500 * time.Millisecond)

	if got := aAdapter.connects.Load(); got != 0 {
		t.Fatalf("%d connections for a spoofed tag, want none", got)
	}
	if candidates := a.bluetoothCandidates(); len(candidates) != 0 {
		t.Fatalf("a spoofed tag was remembered as %d candidates", len(candidates))
	}

	// The same peer with the group tag is dialed, exactly once for the burst.
	var tag bluetooth.Tag
	copy(tag[:], discovery.TagBytes(key, time.Now()))
	valid, err := bluetooth.EncodeMetadata(bluetooth.Metadata{
		Flags:    bluetooth.MetadataFlagMain,
		MainTags: []bluetooth.Tag{tag},
	})
	if err != nil {
		t.Fatalf("encode the valid metadata: %v", err)
	}
	if err := bAdapter.UpdateMetadata(valid); err != nil {
		t.Fatalf("advertise the group tag: %v", err)
	}
	waitPath(t, a, b.DeviceID(), model.PathBluetooth)
	if got := aAdapter.connects.Load(); got != 1 {
		t.Fatalf("%d connections for one candidate in one burst, want one", got)
	}
	time.Sleep(300 * time.Millisecond)
	if got := aAdapter.connects.Load(); got != 1 {
		t.Fatalf("%d connections after the burst, want one", got)
	}
}

// TestBluetoothRevokedPeerDropsLiveSession checks that revoking a device ends
// the live Bluetooth session and that the device cannot reconnect over the
// radio, exactly like on the local network.
func TestBluetoothRevokedPeerDropsLiveSession(t *testing.T) {
	pair := startBluetoothPair(t, 27300)
	enableBluetooth(t, pair.a, pair.b)
	connectBluetoothText(t, pair)

	if err := pair.b.RevokePeer(ctxOf(t), pair.a.DeviceID()); err != nil {
		t.Fatalf("revoke the peer: %v", err)
	}
	waitOffline(t, pair.a, pair.b.DeviceID())
	waitOffline(t, pair.b, pair.a.DeviceID())

	submitText(t, pair.a, "a text from a revoked device")
	time.Sleep(1500 * time.Millisecond)
	if pair.b.online(pair.a.DeviceID()) {
		t.Fatal("the revoked device reconnected over bluetooth")
	}
	if pair.a.online(pair.b.DeviceID()) {
		t.Fatal("the revoked device kept a bluetooth session")
	}
}

// TestBluetoothTagWindowCoversTheEpochChange checks that a metadata record
// built just before a tag epoch change is still accepted, while a tag further
// away is not.
func TestBluetoothTagWindowCoversTheEpochChange(t *testing.T) {
	n := newTestNode(t, vnet.NewNetwork(), fake.NewBus(), 27400)
	n.start(t)

	key := []byte("00112233445566778899aabbccddeeff")
	if err := n.Trust().SetDiscoveryKey(ctxOf(t), key); err != nil {
		t.Fatalf("set the discovery key: %v", err)
	}

	now := n.clock.Now()
	candidate := func(at time.Time) ports.BluetoothCandidate {
		var tag bluetooth.Tag
		copy(tag[:], discovery.TagBytes(key, at))
		raw, err := bluetooth.EncodeMetadata(bluetooth.Metadata{
			Flags:    bluetooth.MetadataFlagMain,
			MainTags: []bluetooth.Tag{tag},
		})
		if err != nil {
			t.Fatalf("encode the metadata: %v", err)
		}
		return ports.BluetoothCandidate{ID: "link-1", Addr: bluetooth.NewAddr("link-1"), Metadata: raw}
	}

	ctx := ctxOf(t)
	for name, at := range map[string]time.Time{
		"previous epoch": now.Add(-discovery.EpochPeriod),
		"current epoch":  now,
		"next epoch":     now.Add(discovery.EpochPeriod),
	} {
		if !n.bluetoothCandidateTrusted(ctx, candidate(at)) {
			t.Fatalf("a tag of the %s was refused", name)
		}
	}
	for name, at := range map[string]time.Time{
		"two epochs ago":   now.Add(-2 * discovery.EpochPeriod),
		"two epochs ahead": now.Add(2 * discovery.EpochPeriod),
	} {
		if n.bluetoothCandidateTrusted(ctx, candidate(at)) {
			t.Fatalf("a tag of %s was accepted", name)
		}
	}
}

// TestBluetoothUnknownPeerRejectedBeforeSession checks that a device outside the
// trust store never reaches a session over Bluetooth: the certificate is
// refused during the transport handshake, so the node sends no Hello and opens
// no session.
func TestBluetoothUnknownPeerRejectedBeforeSession(t *testing.T) {
	network := vnet.NewNetwork()
	bus := fake.NewBus()
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })

	targetAdapter := radio.Adapter()
	target := newBluetoothNodeWith(t, network, bus, targetAdapter, 27200, nil)
	target.start(t)
	enableBluetooth(t, target)

	rogueID, err := identity.FromSeeds(bytes.Repeat([]byte{0x31}, identity.SeedSize), bytes.Repeat([]byte{0x57}, identity.SeedSize))
	if err != nil {
		t.Fatalf("rogue identity: %v", err)
	}
	rogueAdapter := radio.Adapter()
	if err := rogueAdapter.Start(ctxOf(t), ports.BluetoothConfig{}); err != nil {
		t.Fatalf("start the rogue adapter: %v", err)
	}
	t.Cleanup(func() { _ = rogueAdapter.Stop() })

	link, err := rogueAdapter.Connect(ctxOf(t), ports.BluetoothCandidate{
		ID:   targetAdapter.ID(),
		Addr: bluetooth.NewAddr(targetAdapter.ID()),
	})
	if err != nil {
		t.Fatalf("connect to the target: %v", err)
	}
	pc, err := link.OpenMain()
	if err != nil {
		t.Fatalf("open the main channel: %v", err)
	}

	verifier := &certificatePeerVerifier{peer: transport.Peer{
		Public: target.Identity().Public(),
		Role:   model.RolePersonal,
	}}
	dialer, err := transport.NewDialer(pc, rogueID, verifier, target.cfg.Transport)
	if err != nil {
		t.Fatalf("rogue dialer: %v", err)
	}
	t.Cleanup(func() { _ = dialer.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := dialer.Dial(ctx, pc.LocalAddr())
	if err == nil {
		_ = conn.Close()
		t.Fatal("an unknown device completed the transport handshake")
	}
	if ctx.Err() != nil {
		t.Fatalf("the dial timed out instead of being refused: %v", err)
	}
	if verifier.calls.Load() == 0 {
		t.Fatal("the rogue never received the certificate of the target")
	}
	if target.online(rogueID.DeviceID()) {
		t.Fatal("the target opened a session with an unknown device")
	}
	if target.lookup(rogueID.DeviceID()) != nil {
		t.Fatal("the target created a link for an unknown device")
	}

	// The target releases the physical link after the refused handshake.
	deadline := time.Now().Add(2 * time.Second)
	for targetAdapter.LinkCount() != 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
}
