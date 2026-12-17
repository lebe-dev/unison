package pairing

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/identity"
	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/model/protoconv"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/core/ports/fake"
	"github.com/lebe-dev/unison/core/transport"
	wirev1 "github.com/lebe-dev/unison/proto/unison/wire/v1"
)

// disabledUDP reports that the window has no local network listener.
func disabledUDP(context.Context) (net.PacketConn, error) {
	return nil, errors.New("udp is disabled")
}

// bluetoothBearer is the Bluetooth pairing bearer of a test device. It runs on
// one adapter of the emulated radio and mirrors what the node does on the
// pairing channel of a link.
type bluetoothBearer struct {
	adapter *fake.Bluetooth
}

// Accept returns the pairing channel of the next incoming link.
func (b *bluetoothBearer) Accept(ctx context.Context) (BluetoothConn, error) {
	link, err := b.adapter.Accept(ctx)
	if err != nil {
		return BluetoothConn{}, err
	}
	pc, err := link.OpenPairing()
	if err != nil {
		_ = link.Close()
		return BluetoothConn{}, err
	}
	return BluetoothConn{PacketConn: pc, Close: func() { _ = link.Close() }}, nil
}

// Dial opens a link to the candidate and returns its pairing channel.
func (b *bluetoothBearer) Dial(ctx context.Context, candidate Candidate) (BluetoothConn, error) {
	link, err := b.adapter.Connect(ctx, ports.BluetoothCandidate{
		ID:   candidate.Addr,
		Addr: bluetooth.NewAddr(candidate.Addr),
	})
	if err != nil {
		return BluetoothConn{}, err
	}
	pc, err := link.OpenPairing()
	if err != nil {
		_ = link.Close()
		return BluetoothConn{}, err
	}
	return BluetoothConn{PacketConn: pc, Close: func() { _ = link.Close() }}, nil
}

// Scan reports the other advertising adapters of the radio.
func (b *bluetoothBearer) Scan(ctx context.Context) (<-chan Candidate, error) {
	found, err := b.adapter.Scan(ctx)
	if err != nil {
		return nil, err
	}
	out := make(chan Candidate, 8)
	go func() {
		defer close(out)
		for candidate := range found {
			var locator []byte
			if metadata, err := bluetooth.DecodeMetadata(candidate.Metadata); err == nil && metadata.PairingLocator != nil {
				locator = metadata.PairingLocator[:]
			}
			select {
			case out <- Candidate{Bearer: BearerBluetooth, Addr: candidate.Addr.String(), Locator: locator}:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

// startBluetoothBearer creates an advertising adapter of the radio.
func startBluetoothBearer(t *testing.T, radio *fake.Radio) *bluetoothBearer {
	t.Helper()
	adapter := radio.Adapter()
	if err := adapter.Start(context.Background(), ports.BluetoothConfig{Advertise: true}); err != nil {
		t.Fatalf("start the bluetooth adapter: %v", err)
	}
	t.Cleanup(func() { _ = adapter.Stop() })
	return &bluetoothBearer{adapter: adapter}
}

// advertiseLocator publishes the locator of the window in the adapter metadata.
func advertiseLocator(t *testing.T, bearer *bluetoothBearer, window *Window) {
	t.Helper()

	locator, ok := window.Locator()
	if !ok {
		t.Fatal("the window has no locator")
	}
	advertised := bluetooth.Locator(locator)
	raw, err := bluetooth.EncodeMetadata(bluetooth.Metadata{
		Flags:          bluetooth.MetadataFlagPairing,
		PairingLocator: &advertised,
	})
	if err != nil {
		t.Fatalf("encode the metadata: %v", err)
	}
	if err := bearer.adapter.UpdateMetadata(raw); err != nil {
		t.Fatalf("publish the locator: %v", err)
	}
}

// openBluetoothWindow opens a window on Bluetooth only.
func (n *testNode) openBluetooth(t *testing.T, bearer BluetoothBearer, clock ports.Clock) {
	t.Helper()

	window, err := Open(context.Background(), Options{
		Identity:     n.identity,
		Trust:        n.trust,
		Discovery:    n.discovery,
		Name:         n.name,
		Platform:     model.PlatformMacOS,
		Role:         model.RolePersonal,
		Clock:        clock,
		ListenPacket: disabledUDP,
		Bluetooth:    bearer,
	})
	if err != nil {
		t.Fatalf("open the bluetooth window: %v", err)
	}
	t.Cleanup(func() { _ = window.Close() })
	n.window = window
}

// waitBearerCandidate waits for the next candidate on the bearer.
func waitBearerCandidate(t *testing.T, window *Window, bearer Bearer) Event {
	t.Helper()
	timeout := time.After(testTimeout)
	for {
		select {
		case event, ok := <-window.Events():
			if !ok {
				t.Fatalf("window closed while waiting for a %s candidate", bearer)
			}
			if event.Kind == EventCandidate && event.Bearer == bearer {
				return event
			}
		case <-timeout:
			t.Fatalf("no %s candidate within %v", bearer, testTimeout)
		}
	}
}

// pairBluetooth runs one short-code exchange between two windows over Bluetooth.
func pairBluetooth(t *testing.T) (*testNode, *testNode, Event) {
	t.Helper()

	network, bus := testNetwork(t)
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })

	alice := newNode(t, network, bus, 1, 41000)
	bob := newNode(t, network, bus, 2, 42000)
	alice.openBluetooth(t, startBluetoothBearer(t, radio), ports.SystemClock)
	bob.openBluetooth(t, startBluetoothBearer(t, radio), ports.SystemClock)

	candidate := waitBearerCandidate(t, alice.window, BearerBluetooth)
	dialBluetoothCandidate(t, alice.window, candidate.Addr)
	return alice, bob, candidate
}

// TestWindowPairsOverBluetooth checks the short-code flow over Bluetooth with
// no local network listener at all.
func TestWindowPairsOverBluetooth(t *testing.T) {
	alice, bob, candidate := pairBluetooth(t)
	if candidate.Addr == "" {
		t.Fatal("the bluetooth candidate has no address")
	}

	requestA := waitEvent(t, alice.window, EventRequest)
	requestB := waitEvent(t, bob.window, EventRequest)
	if requestA.DeviceID != bob.deviceID() || requestB.DeviceID != alice.deviceID() {
		t.Fatalf("the devices paired with the wrong peers: %s and %s", requestA.DeviceID, requestB.DeviceID)
	}
	if requestA.SAS.String() != requestB.SAS.String() || requestA.SAS.IsZero() {
		t.Fatalf("SAS differs: %q and %q", requestA.SAS, requestB.SAS)
	}

	ctx := context.Background()
	if err := alice.window.Confirm(ctx, requestA.DeviceID); err != nil {
		t.Fatalf("confirm on alice: %v", err)
	}
	if err := bob.window.Confirm(ctx, requestB.DeviceID); err != nil {
		t.Fatalf("confirm on bob: %v", err)
	}
	waitEvent(t, alice.window, EventPaired)
	waitEvent(t, bob.window, EventPaired)

	assertPeer(t, alice.trust, bob, model.RolePersonal)
	assertPeer(t, bob.trust, alice, model.RolePersonal)
}

// TestWindowRejectedOverBluetooth checks that a refusal over Bluetooth writes
// nothing on either device.
func TestWindowRejectedOverBluetooth(t *testing.T) {
	alice, bob, _ := pairBluetooth(t)

	requestA := waitEvent(t, alice.window, EventRequest)
	requestB := waitEvent(t, bob.window, EventRequest)
	ctx := context.Background()
	if err := alice.window.Confirm(ctx, requestA.DeviceID); err != nil {
		t.Fatalf("confirm on alice: %v", err)
	}
	if err := bob.window.Reject(ctx, requestB.DeviceID); err != nil {
		t.Fatalf("reject on bob: %v", err)
	}

	failure := waitEvent(t, alice.window, EventFailed)
	if !errors.Is(failure.Err, ErrRejected) {
		t.Fatalf("failure error = %v, want %v", failure.Err, ErrRejected)
	}
	waitEvent(t, bob.window, EventFailed)
	assertNoPeer(t, alice.trust, requestB.DeviceID)
	assertNoPeer(t, bob.trust, requestA.DeviceID)
}

// TestWindowClosesOverBluetooth checks that closing the responder ends the
// exchange and that a closed window has no locator.
func TestWindowClosesOverBluetooth(t *testing.T) {
	alice, bob, _ := pairBluetooth(t)
	waitEvent(t, alice.window, EventRequest)
	waitEvent(t, bob.window, EventRequest)

	if _, ok := bob.window.Locator(); !ok {
		t.Fatal("the open window has no locator")
	}
	if err := bob.window.Close(); err != nil {
		t.Fatalf("close the window: %v", err)
	}
	if _, ok := bob.window.Locator(); ok {
		t.Fatal("the closed window still publishes a locator")
	}
	waitEvent(t, alice.window, EventFailed)
	assertNoPeer(t, alice.trust, bob.deviceID())
}

// TestWindowTimeoutOverBluetooth checks that an expired window writes nothing
// and that its locator is gone.
func TestWindowTimeoutOverBluetooth(t *testing.T) {
	network, bus := testNetwork(t)
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })

	clock := fake.NewClock(time.Now())
	alice := newNode(t, network, bus, 1, 41000)
	bob := newNode(t, network, bus, 2, 42000)
	alice.openBluetooth(t, startBluetoothBearer(t, radio), ports.SystemClock)
	bob.openBluetooth(t, startBluetoothBearer(t, radio), clock)

	candidate := waitBearerCandidate(t, alice.window, BearerBluetooth)
	dial := dialBluetoothCandidate(t, alice.window, candidate.Addr)
	waitEvent(t, alice.window, EventRequest)
	waitEvent(t, bob.window, EventRequest)

	clock.Advance(DefaultWindow)
	waitDone(t, bob.window)
	if _, ok := bob.window.Locator(); ok {
		t.Fatal("the expired window still publishes a locator")
	}
	if err := <-dial; err == nil {
		t.Fatal("the pairing succeeded on an expired window")
	}
	assertNoPeer(t, bob.trust, alice.deviceID())
	assertNoPeer(t, alice.trust, bob.deviceID())
}

// TestWindowBluetoothOnlyFallback checks that a failed Bluetooth scan does not
// close a window that still has the local network.
func TestWindowBluetoothOnlyFallback(t *testing.T) {
	network, bus := testNetwork(t)
	node := newNode(t, network, bus, 1, 41000)
	other := newNode(t, network, bus, 2, 42000)

	window, err := Open(context.Background(), Options{
		Identity:     node.identity,
		Trust:        node.trust,
		Discovery:    node.discovery,
		Name:         node.name,
		Platform:     model.PlatformMacOS,
		Role:         model.RolePersonal,
		ListenPacket: node.sockets.ListenPacket,
		Bluetooth:    brokenBluetooth{},
	})
	if err != nil {
		t.Fatalf("open the window: %v", err)
	}
	t.Cleanup(func() { _ = window.Close() })
	node.window = window
	other.open(t, ports.SystemClock, model.RolePersonal)

	addr := other.window.Addr().String()
	waitCandidate(t, window, addr)
	pairing := dial(window, addr)
	request := waitEvent(t, window, EventRequest)
	otherRequest := waitEvent(t, other.window, EventRequest)

	ctx := context.Background()
	if err := window.Confirm(ctx, request.DeviceID); err != nil {
		t.Fatalf("confirm on the first device: %v", err)
	}
	if err := other.window.Confirm(ctx, otherRequest.DeviceID); err != nil {
		t.Fatalf("confirm on the second device: %v", err)
	}
	if err := <-pairing; err != nil {
		t.Fatalf("pairing: %v", err)
	}
}

// brokenBluetooth is a Bluetooth bearer that never works.
type brokenBluetooth struct{}

// Accept reports that no radio runs.
func (brokenBluetooth) Accept(context.Context) (BluetoothConn, error) {
	return BluetoothConn{}, errors.New("no radio")
}

// Dial reports that no radio runs.
func (brokenBluetooth) Dial(context.Context, Candidate) (BluetoothConn, error) {
	return BluetoothConn{}, errors.New("no radio")
}

// Scan reports that no radio runs.
func (brokenBluetooth) Scan(context.Context) (<-chan Candidate, error) {
	return nil, errors.New("no radio")
}

// TestWindowBluetoothAttempts checks that the short-code attempt limit counts
// Bluetooth and local network connections together.
func TestWindowBluetoothAttempts(t *testing.T) {
	network, bus := testNetwork(t)
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })

	clock := fake.NewClock(time.Now())
	bob := newNode(t, network, bus, 2, 42000)
	target := startBluetoothBearer(t, radio)

	window, err := Open(context.Background(), Options{
		Identity:     bob.identity,
		Trust:        bob.trust,
		Discovery:    bob.discovery,
		Name:         bob.name,
		Platform:     model.PlatformMacOS,
		Role:         model.RolePersonal,
		Clock:        clock,
		ListenPacket: bob.sockets.ListenPacket,
		Bluetooth:    target,
	})
	if err != nil {
		t.Fatalf("open the window: %v", err)
	}
	t.Cleanup(func() { _ = window.Close() })
	bob.window = window

	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()

	// One local network attempt.
	sockets := newSockets(network, 44000)
	pc, err := sockets.ListenPacket(ctx)
	if err != nil {
		t.Fatalf("client socket: %v", err)
	}
	dialer, err := transport.NewDialer(pc, testIdentity(t, 9), unpairedVerifier{}, transport.Config{})
	if err != nil {
		_ = pc.Close()
		t.Fatalf("client dialer: %v", err)
	}
	t.Cleanup(func() { _ = dialer.Close() })
	conn, _ := requestPairing(ctx, t, dialer, window.Addr().String(), testIdentity(t, 9))
	t.Cleanup(func() { _ = conn.Close() })
	waitEvent(t, window, EventRequest)

	// Three more attempts over Bluetooth fill the shared budget.
	for i := 0; i < maxAttempts-1; i++ {
		if err := bluetoothAttempt(ctx, t, radio, target.adapter.ID(), testIdentity(t, byte(20+i))); err != nil {
			t.Fatalf("bluetooth attempt %d: %v", i, err)
		}
		waitEvent(t, window, EventRequest)
	}

	// The next Bluetooth attempt is refused and shows no request. A refused
	// connection may complete its handshake before the window closes it, so the
	// missing request is the result.
	if err := bluetoothAttempt(ctx, t, radio, target.adapter.ID(), testIdentity(t, 40)); err == nil {
		expectNoRequest(t, window, 500*time.Millisecond)
	}

	// The limit is a rate: the window accepts again after the period.
	clock.Advance(attemptWindow)
	if err := bluetoothAttempt(ctx, t, radio, target.adapter.ID(), testIdentity(t, 41)); err != nil {
		t.Fatalf("attempt after the period: %v", err)
	}
	waitEvent(t, window, EventRequest)
}

// expectNoRequest checks that the window does not report a pairing request for
// the given time.
func expectNoRequest(t *testing.T, window *Window, wait time.Duration) {
	t.Helper()
	deadline := time.After(wait)
	for {
		select {
		case event, ok := <-window.Events():
			if !ok {
				return
			}
			if event.Kind == EventRequest {
				t.Fatal("the window accepted a pairing attempt over the limit")
			}
		case <-deadline:
			return
		}
	}
}

// bluetoothAttempt opens one raw pairing connection over Bluetooth with the
// identity of the caller and sends a SAS request.
func bluetoothAttempt(ctx context.Context, t *testing.T, radio *fake.Radio, target string, client *identity.Identity) error {
	t.Helper()

	adapter := radio.Adapter()
	if err := adapter.Start(context.Background(), ports.BluetoothConfig{}); err != nil {
		t.Fatalf("start the client adapter: %v", err)
	}
	t.Cleanup(func() { _ = adapter.Stop() })

	link, err := adapter.Connect(ctx, ports.BluetoothCandidate{ID: target, Addr: bluetooth.NewAddr(target)})
	if err != nil {
		return err
	}
	pc, err := link.OpenPairing()
	if err != nil {
		_ = link.Close()
		return err
	}
	dialer, err := transport.NewDialer(pc, client, unpairedVerifier{}, transport.Config{})
	if err != nil {
		_ = link.Close()
		return err
	}
	t.Cleanup(func() { _ = dialer.Close() })
	t.Cleanup(func() { _ = link.Close() })

	conn, err := dialer.DialPairing(ctx, pc.LocalAddr(), identity.CertFingerprint{})
	if err != nil {
		return err
	}
	t.Cleanup(func() { _ = conn.Close() })

	stream, err := conn.OpenStream(ctx)
	if err != nil {
		return err
	}
	public := client.Public()
	request := &wirev1.PairRequest{
		Ed25519Pub: public.Ed25519,
		MldsaPub:   public.MLDSABytes(),
		DeviceName: "client",
		Platform:   protoconv.PlatformToProto(model.PlatformMacOS),
		Role:       protoconv.RoleToProto(model.RolePersonal),
	}
	if err := writeMessage(stream, request); err != nil {
		return err
	}
	return nil
}

// dialBluetoothCandidate starts a Bluetooth pairing exchange in the background.
func dialBluetoothCandidate(t *testing.T, window *Window, addr string) <-chan error {
	t.Helper()
	errors := make(chan error, 1)
	go func() {
		errors <- window.DialCandidate(context.Background(), Candidate{Bearer: BearerBluetooth, Addr: addr})
	}()
	return errors
}
