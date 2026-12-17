package node

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/pairing"
	"github.com/lebe-dev/unison/core/ports/fake"
	"github.com/lebe-dev/unison/core/transport/vnet"
)

// waitPairingCandidate waits until the node discovers a candidate on the bearer.
func waitPairingCandidate(t *testing.T, n *testNode, kind EndpointKind) PairingCandidate {
	t.Helper()

	deadline := time.Now().Add(testTimeout)
	for time.Now().Before(deadline) {
		for _, candidate := range n.PairingCandidates() {
			if candidate.Endpoint.Kind == kind {
				return candidate
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s did not discover a %s pairing candidate within %v: %+v",
		n.DeviceID(), kind, testTimeout, n.PairingCandidates())
	return PairingCandidate{}
}

// TestPairingOverBluetooth checks the short-code flow on the Bluetooth bearer
// while the local network is gone.
func TestPairingOverBluetooth(t *testing.T) {
	network := vnet.NewNetwork()
	bus := fake.NewBus()
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })

	a := newBluetoothNodeWith(t, network, bus, radio.Adapter(), 26000, nil)
	b := newBluetoothNodeWith(t, network, bus, radio.Adapter(), 26004, nil)
	a.start(t)
	b.start(t)
	enableBluetooth(t, a, b)

	subA := a.Subscribe()
	defer subA.Close()
	subB := b.Subscribe()
	defer subB.Close()

	if err := a.OpenPairing(model.RolePersonal); err != nil {
		t.Fatalf("open pairing on %s: %v", a.DeviceID(), err)
	}
	defer func() { _ = a.ClosePairing() }()
	if err := b.OpenPairing(model.RolePersonal); err != nil {
		t.Fatalf("open pairing on %s: %v", b.DeviceID(), err)
	}
	defer func() { _ = b.ClosePairing() }()

	// Only the Bluetooth bearer stays: the local network drops every datagram,
	// including the pairing listeners that were just bound.
	blockLocalNetwork(t, a, b)

	candidate := waitPairingCandidate(t, a, EndpointBluetooth)
	if candidate.Addr == "" {
		t.Fatal("the Bluetooth pairing candidate has no address")
	}
	if candidate.Endpoint.Path() != model.PathBluetooth {
		t.Fatalf("candidate path = %s, want bluetooth", candidate.Endpoint.Path())
	}

	if err := a.StartPairing(candidate.Addr); err != nil {
		t.Fatalf("start pairing: %v", err)
	}
	requestA := waitNodeEvent(t, subA.Events(), EventPairingRequest)
	requestB := waitNodeEvent(t, subB.Events(), EventPairingRequest)
	if requestA.Peer != b.DeviceID() || requestB.Peer != a.DeviceID() {
		t.Fatalf("the devices paired with the wrong peers: %s and %s", requestA.Peer, requestB.Peer)
	}
	if requestA.SAS.String() != requestB.SAS.String() || requestA.SAS.IsZero() {
		t.Fatalf("SAS differs: %q and %q", requestA.SAS, requestB.SAS)
	}

	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	if err := a.ConfirmPairing(ctx, requestA.Peer); err != nil {
		t.Fatalf("confirm on %s: %v", a.DeviceID(), err)
	}
	if err := b.ConfirmPairing(ctx, requestB.Peer); err != nil {
		t.Fatalf("confirm on %s: %v", b.DeviceID(), err)
	}
	waitNodeEvent(t, subA.Events(), EventPairingPaired)
	waitNodeEvent(t, subB.Events(), EventPairingPaired)

	if _, err := a.Trust().Get(ctx, b.DeviceID()); err != nil {
		t.Fatalf("%s did not store %s: %v", a.DeviceID(), b.DeviceID(), err)
	}
	if _, err := b.Trust().Get(ctx, a.DeviceID()); err != nil {
		t.Fatalf("%s did not store %s: %v", b.DeviceID(), a.DeviceID(), err)
	}
}

// TestPairingWindowSkipsBluetoothWhileDisabled checks that a window opened
// while the path is off attaches no Bluetooth bearer, so pairing starts no scan
// or advertisement.
func TestPairingWindowSkipsBluetoothWhileDisabled(t *testing.T) {
	network := vnet.NewNetwork()
	bus := fake.NewBus()
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })

	n := newBluetoothNodeWith(t, network, bus, radio.Adapter(), 26050, nil)
	n.start(t)

	if err := n.OpenPairing(model.RolePersonal); err != nil {
		t.Fatalf("open pairing: %v", err)
	}
	pw := n.pairingWindow()
	if pw == nil {
		t.Fatal("the pairing window is not open")
	}
	if pw.bluetooth != nil {
		t.Fatal("a disabled path attached the Bluetooth bearer")
	}
	code, err := n.PairingQR()
	if err != nil {
		t.Fatalf("pairing code: %v", err)
	}
	if code.Locator != nil {
		t.Fatal("the code of a disabled path carries a Bluetooth locator")
	}
	if err := n.ClosePairing(); err != nil {
		t.Fatalf("close pairing: %v", err)
	}

	enableBluetooth(t, n)
	if err := n.OpenPairing(model.RolePersonal); err != nil {
		t.Fatalf("open pairing on an enabled path: %v", err)
	}
	defer func() { _ = n.ClosePairing() }()
	if pw := n.pairingWindow(); pw == nil || pw.bluetooth == nil {
		t.Fatal("an enabled path did not attach the Bluetooth bearer")
	}
}

// TestScanPairingQRSkipsBluetoothWhileDisabled checks that a code from another
// device starts no Bluetooth discovery while the path is off.
func TestScanPairingQRSkipsBluetoothWhileDisabled(t *testing.T) {
	network := vnet.NewNetwork()
	bus := fake.NewBus()
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })

	adapter := &capabilityBluetooth{Bluetooth: radio.Adapter()}
	n := newBluetoothNodeWith(t, network, bus, adapter, 26060, nil)
	n.start(t)
	enableBluetooth(t, n)

	if err := n.OpenPairing(model.RolePersonal); err != nil {
		t.Fatalf("open pairing: %v", err)
	}
	code, err := n.PairingQR()
	if err != nil {
		t.Fatalf("pairing code: %v", err)
	}
	if len(code.Locator) == 0 {
		t.Fatal("the code of an enabled path has no locator")
	}
	if err := n.ClosePairing(); err != nil {
		t.Fatalf("close pairing: %v", err)
	}
	if err := n.SetBluetoothEnabled(context.Background(), false); err != nil {
		t.Fatalf("disable bluetooth: %v", err)
	}

	code.Addrs = nil
	uri, err := code.URI()
	if err != nil {
		t.Fatalf("build the pairing code: %v", err)
	}
	before := adapter.scans.Load()
	if err := n.ScanPairingQR(uri); err != nil {
		t.Fatalf("scan the code: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	if got := adapter.scans.Load(); got != before {
		t.Fatalf("a disabled path started %d Bluetooth scans", got-before)
	}
}

// TestPairingMetadataLifecycle checks that the advertised metadata carries the
// locator while a window is open and loses it as soon as the window closes or
// expires.
func TestPairingMetadataLifecycle(t *testing.T) {
	network := vnet.NewNetwork()
	bus := fake.NewBus()
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })

	clock := fake.NewClock(time.Now())
	n := newBluetoothNodeWith(t, network, bus, radio.Adapter(), 26100, func(cfg *Config) {
		cfg.Clock = clock
	})
	n.start(t)
	enableBluetooth(t, n)

	read := func() bluetooth.Metadata {
		t.Helper()
		raw, err := n.bluetoothMetadata(context.Background())
		if err != nil {
			t.Fatalf("build the metadata: %v", err)
		}
		metadata, err := bluetooth.DecodeMetadata(raw)
		if err != nil {
			t.Fatalf("decode the metadata: %v", err)
		}
		return metadata
	}

	if metadata := read(); metadata.Flags&bluetooth.MetadataFlagPairing != 0 || metadata.PairingLocator != nil {
		t.Fatalf("metadata of a closed window carries a locator: %+v", metadata)
	}

	if err := n.OpenPairing(model.RolePersonal); err != nil {
		t.Fatalf("open the pairing window: %v", err)
	}
	window := n.pairingWindow()
	if window == nil {
		t.Fatal("the pairing window is not open")
	}
	locator, ok := window.window.Locator()
	if !ok {
		t.Fatal("the open window has no locator")
	}
	metadata := read()
	if metadata.Flags&bluetooth.MetadataFlagPairing == 0 || metadata.PairingLocator == nil {
		t.Fatalf("metadata of an open window has no locator: %+v", metadata)
	}
	if !bytes.Equal(metadata.PairingLocator[:], locator[:]) {
		t.Fatal("the advertised locator differs from the window locator")
	}

	if err := n.ClosePairing(); err != nil {
		t.Fatalf("close the pairing window: %v", err)
	}
	if metadata := read(); metadata.Flags&bluetooth.MetadataFlagPairing != 0 || metadata.PairingLocator != nil {
		t.Fatalf("metadata of a closed window still carries a locator: %+v", metadata)
	}

	if err := n.OpenPairing(model.RolePersonal); err != nil {
		t.Fatalf("reopen the pairing window: %v", err)
	}
	reopened := n.pairingWindow()
	if reopened == nil {
		t.Fatal("the reopened pairing window is not open")
	}
	second, ok := reopened.window.Locator()
	if !ok {
		t.Fatal("the reopened window has no locator")
	}
	if bytes.Equal(locator[:], second[:]) {
		t.Fatal("two windows share a locator")
	}

	// The window timer is registered by a goroutine after OpenPairing returns.
	// Advance repeatedly so a late registration is caught by the next step
	// instead of relying on a fixed sleep.
	deadline := time.Now().Add(testTimeout)
	for n.pairingWindow() != nil && time.Now().Before(deadline) {
		clock.Advance(pairing.DefaultWindow + time.Second)
		time.Sleep(10 * time.Millisecond)
	}
	if n.pairingWindow() != nil {
		t.Fatal("the pairing window did not expire")
	}
	if metadata := read(); metadata.Flags&bluetooth.MetadataFlagPairing != 0 || metadata.PairingLocator != nil {
		t.Fatalf("metadata of an expired window still carries a locator: %+v", metadata)
	}
}
