package pairing

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/identity"
	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/core/ports/fake"
	"github.com/lebe-dev/unison/core/transport"
)

// bluetoothScanOptions returns the options of a scanner with a Bluetooth
// bearer.
func bluetoothScanOptions(scanner *testNode, bearer BluetoothBearer, timeout time.Duration) Options {
	return Options{
		Identity:             scanner.identity,
		Trust:                scanner.trust,
		Name:                 scanner.name,
		Platform:             model.PlatformMacOS,
		ListenPacket:         scanner.sockets.ListenPacket,
		Config:               scanConfig(),
		Bluetooth:            bearer,
		BluetoothScanTimeout: timeout,
	}
}

// TestScanQROverBluetooth checks a code of a window that runs on Bluetooth only.
func TestScanQROverBluetooth(t *testing.T) {
	network, bus := testNetwork(t)
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })

	showing := newNode(t, network, bus, 2, 42000)
	showingBearer := startBluetoothBearer(t, radio)
	showing.openBluetooth(t, showingBearer, ports.SystemClock)
	advertiseLocator(t, showingBearer, showing.window)

	scanner := newNode(t, network, bus, 1, 41000)
	scannerBearer := startBluetoothBearer(t, radio)

	code, err := showing.window.QR()
	if err != nil {
		t.Fatalf("code of the window: %v", err)
	}
	if len(code.Addrs) != 0 {
		t.Fatalf("code of a Bluetooth window carries addresses %v", code.Addrs)
	}
	if len(code.Locator) != locatorSize {
		t.Fatalf("code locator = %x, want %d bytes", code.Locator, locatorSize)
	}

	results := runTestScan(t, bluetoothScanOptions(scanner, scannerBearer, 5*time.Second), code)
	request := waitEvent(t, showing.window, EventRequest)
	if request.Method != MethodQR {
		t.Errorf("request method = %s, want qr", request.Method)
	}
	if request.DeviceID != scanner.deviceID() {
		t.Fatalf("request device = %s, want %s", request.DeviceID, scanner.deviceID())
	}
	if !request.SAS.IsZero() {
		t.Errorf("QR request shows the short code %q", request.SAS)
	}

	if err := showing.window.Confirm(context.Background(), scanner.deviceID()); err != nil {
		t.Fatalf("confirm the request: %v", err)
	}
	if result := waitScan(t, results); result.err != nil {
		t.Fatalf("scan: %v", result.err)
	}
	waitEvent(t, showing.window, EventPaired)

	assertPeer(t, showing.trust, scanner, model.RolePersonal)
	assertPeer(t, scanner.trust, showing, model.RolePersonal)
}

// TestScanQRWrongLocator checks that a code whose locator no device publishes
// pairs with nobody.
func TestScanQRWrongLocator(t *testing.T) {
	network, bus := testNetwork(t)
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })

	showing := newNode(t, network, bus, 2, 42000)
	showingBearer := startBluetoothBearer(t, radio)
	showing.openBluetooth(t, showingBearer, ports.SystemClock)
	advertiseLocator(t, showingBearer, showing.window)

	scanner := newNode(t, network, bus, 1, 41000)
	scannerBearer := startBluetoothBearer(t, radio)

	code, err := showing.window.QR()
	if err != nil {
		t.Fatalf("code of the window: %v", err)
	}
	code.Locator[0] ^= 0xff

	result := waitScan(t, runTestScan(t, bluetoothScanOptions(scanner, scannerBearer, 300*time.Millisecond), code))
	if result.err == nil {
		t.Fatal("the scan of a code with another locator succeeded")
	}
	if !errors.Is(result.err, ErrUnreachable) {
		t.Errorf("scan error = %v, want %v", result.err, ErrUnreachable)
	}
	if len(result.events) != 1 || result.events[0].Kind != EventFailed {
		t.Fatalf("events of the scan = %v, want one failure", result.events)
	}
	if result.events[0].DeviceID != showing.deviceID() {
		t.Errorf("failure device = %s, want %s", result.events[0].DeviceID, showing.deviceID())
	}
	assertNoPeer(t, showing.trust, scanner.deviceID())
	assertNoPeer(t, scanner.trust, showing.deviceID())
}

// TestScanQRWrongPin checks that a code with another certificate writes no trust
// record, even when the locator matches.
func TestScanQRWrongPin(t *testing.T) {
	network, bus := testNetwork(t)
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })

	showing := newNode(t, network, bus, 2, 42000)
	showingBearer := startBluetoothBearer(t, radio)
	showing.openBluetooth(t, showingBearer, ports.SystemClock)
	advertiseLocator(t, showingBearer, showing.window)

	scanner := newNode(t, network, bus, 1, 41000)
	scannerBearer := startBluetoothBearer(t, radio)

	code, err := showing.window.QR()
	if err != nil {
		t.Fatalf("code of the window: %v", err)
	}
	code.Fingerprint[0] ^= 0xff

	results := runTestScan(t, bluetoothScanOptions(scanner, scannerBearer, time.Second), code)
	expectNoRequest(t, showing.window, 500*time.Millisecond)
	if result := waitScan(t, results); result.err == nil {
		t.Fatal("the scan of a code with another fingerprint succeeded")
	}
	assertNoPeer(t, showing.trust, scanner.deviceID())
	assertNoPeer(t, scanner.trust, showing.deviceID())
}

// TestScanQRCancelsBluetooth checks that the first transport that passes the
// pinned certificate check stops the Bluetooth search of the code.
func TestScanQRCancelsBluetooth(t *testing.T) {
	network, bus := testNetwork(t)
	scanner := newNode(t, network, bus, 1, 41000)
	showing := newNode(t, network, bus, 2, 42000)
	showing.open(t, ports.SystemClock, model.RolePersonal)

	code, err := showing.window.QR()
	if err != nil {
		t.Fatalf("code of the window: %v", err)
	}
	code.Locator = testLocator()

	bearer := &blockingBluetooth{done: make(chan struct{})}
	results := runTestScan(t, bluetoothScanOptions(scanner, bearer, 30*time.Second), code)
	waitEvent(t, showing.window, EventRequest)
	if err := showing.window.Confirm(context.Background(), scanner.deviceID()); err != nil {
		t.Fatalf("confirm the request: %v", err)
	}
	if result := waitScan(t, results); result.err != nil {
		t.Fatalf("scan: %v", result.err)
	}
	select {
	case <-bearer.done:
	case <-time.After(testTimeout):
		t.Fatal("the Bluetooth search was not cancelled after the pair")
	}
	assertPeer(t, scanner.trust, showing, model.RolePersonal)
}

// blockingBluetooth is a Bluetooth bearer that never finds a candidate and
// reports when its search is cancelled.
type blockingBluetooth struct {
	done chan struct{}
}

// Accept reports that no radio runs.
func (b *blockingBluetooth) Accept(context.Context) (BluetoothConn, error) {
	return BluetoothConn{}, errors.New("no radio")
}

// Dial reports that no radio runs.
func (b *blockingBluetooth) Dial(context.Context, Candidate) (BluetoothConn, error) {
	return BluetoothConn{}, errors.New("no radio")
}

// Scan waits until the search is cancelled.
func (b *blockingBluetooth) Scan(ctx context.Context) (<-chan Candidate, error) {
	go func() {
		<-ctx.Done()
		close(b.done)
	}()
	return make(chan Candidate), nil
}

// TestScanQRSkipsSpoofedLocator checks that a device that publishes the locator
// of the code without its certificate is skipped, and that only the device of
// the code is trusted.
func TestScanQRSkipsSpoofedLocator(t *testing.T) {
	network, bus := testNetwork(t)
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })

	// The spoofed adapter is created first, so the scan reports it before the
	// real device.
	spoofAdapter := radio.Adapter()
	showing := newNode(t, network, bus, 2, 42000)
	showingBearer := startBluetoothBearer(t, radio)
	showing.openBluetooth(t, showingBearer, ports.SystemClock)
	locator, ok := showing.window.Locator()
	if !ok {
		t.Fatal("the window has no locator")
	}
	spoof := testIdentity(t, 7)
	startSpoof(t, spoofAdapter, spoof, locator)
	advertiseLocator(t, showingBearer, showing.window)

	scanner := newNode(t, network, bus, 1, 41000)
	scannerBearer := startBluetoothBearer(t, radio)

	code, err := showing.window.QR()
	if err != nil {
		t.Fatalf("code of the window: %v", err)
	}
	results := runTestScan(t, bluetoothScanOptions(scanner, scannerBearer, 5*time.Second), code)
	request := waitEvent(t, showing.window, EventRequest)
	if request.DeviceID != scanner.deviceID() {
		t.Fatalf("request device = %s, want %s", request.DeviceID, scanner.deviceID())
	}
	if request.DeviceID == spoof.DeviceID() {
		t.Fatal("the scan paired with the spoofed device")
	}
	if err := showing.window.Confirm(context.Background(), scanner.deviceID()); err != nil {
		t.Fatalf("confirm the request: %v", err)
	}
	if result := waitScan(t, results); result.err != nil {
		t.Fatalf("scan: %v", result.err)
	}

	assertPeer(t, scanner.trust, showing, model.RolePersonal)
	assertNoPeer(t, scanner.trust, spoof.DeviceID())
	assertNoPeer(t, showing.trust, spoof.DeviceID())
}

// startSpoof starts an adapter that publishes the locator and answers a pairing
// connection with another identity.
func startSpoof(t *testing.T, adapter *fake.Bluetooth, id *identity.Identity, locator [locatorSize]byte) {
	t.Helper()

	advertised := bluetooth.Locator(locator)
	raw, err := bluetooth.EncodeMetadata(bluetooth.Metadata{
		Flags:          bluetooth.MetadataFlagPairing,
		PairingLocator: &advertised,
	})
	if err != nil {
		t.Fatalf("encode the metadata: %v", err)
	}
	if err := adapter.Start(context.Background(), ports.BluetoothConfig{Metadata: raw, Advertise: true}); err != nil {
		t.Fatalf("start the spoofed adapter: %v", err)
	}
	t.Cleanup(func() { _ = adapter.Stop() })

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		link, err := adapter.Accept(ctx)
		if err != nil {
			return
		}
		defer func() { _ = link.Close() }()
		pc, err := link.OpenPairing()
		if err != nil {
			return
		}
		listener, err := transport.NewPairingListener(pc, id, transport.AcceptPairingPeer, transport.Config{})
		if err != nil {
			_ = pc.Close()
			return
		}
		defer func() { _ = listener.Close() }()
		conn, err := listener.Accept(ctx)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		<-ctx.Done()
	}()
}
