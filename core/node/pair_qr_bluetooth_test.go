package node

import (
	"context"
	"testing"

	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/pairing"
	"github.com/lebe-dev/unison/core/ports/fake"
	"github.com/lebe-dev/unison/core/transport/vnet"
)

// TestPairingQROverBluetooth checks the QR flow end to end on the Bluetooth
// bearer while the local network is gone.
func TestPairingQROverBluetooth(t *testing.T) {
	network := vnet.NewNetwork()
	bus := fake.NewBus()
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })

	showing := newBluetoothNodeWith(t, network, bus, radio.Adapter(), 26200, nil)
	scanner := newBluetoothNodeWith(t, network, bus, radio.Adapter(), 26204, nil)
	showing.start(t)
	scanner.start(t)
	enableBluetooth(t, showing, scanner)

	subShowing := showing.Subscribe()
	defer subShowing.Close()
	subScanner := scanner.Subscribe()
	defer subScanner.Close()

	if err := showing.OpenPairing(model.RolePersonal); err != nil {
		t.Fatalf("open pairing on %s: %v", showing.DeviceID(), err)
	}
	defer func() { _ = showing.ClosePairing() }()

	code, err := showing.PairingQR()
	if err != nil {
		t.Fatalf("pairing code: %v", err)
	}
	if len(code.Locator) == 0 {
		t.Fatal("the code of a Bluetooth window has no locator")
	}
	uri, err := code.URI()
	if err != nil {
		t.Fatalf("build the pairing code: %v", err)
	}
	if _, err := pairing.ParseQR(uri); err != nil {
		t.Fatalf("parse the pairing code: %v", err)
	}

	// Only the Bluetooth bearer stays: the local network drops every datagram.
	blockLocalNetwork(t, showing, scanner)

	if err := scanner.ScanPairingQR(uri); err != nil {
		t.Fatalf("scan the code: %v", err)
	}
	request := waitNodeEvent(t, subShowing.Events(), EventPairingRequest)
	if request.Method != pairing.MethodQR {
		t.Errorf("request method = %s, want qr", request.Method)
	}
	if request.Peer != scanner.DeviceID() {
		t.Fatalf("the showing device was asked by %s, want %s", request.Peer, scanner.DeviceID())
	}
	scanned := waitNodeEvent(t, subScanner.Events(), EventPairingRequest)
	if scanned.Peer != showing.DeviceID() {
		t.Fatalf("the scanner asked %s, want %s", scanned.Peer, showing.DeviceID())
	}

	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	if err := showing.ConfirmPairing(ctx, scanner.DeviceID()); err != nil {
		t.Fatalf("confirm on %s: %v", showing.DeviceID(), err)
	}
	waitNodeEvent(t, subShowing.Events(), EventPairingPaired)
	waitNodeEvent(t, subScanner.Events(), EventPairingPaired)

	if _, err := showing.Trust().Get(ctx, scanner.DeviceID()); err != nil {
		t.Fatalf("%s did not store %s: %v", showing.DeviceID(), scanner.DeviceID(), err)
	}
	if _, err := scanner.Trust().Get(ctx, showing.DeviceID()); err != nil {
		t.Fatalf("%s did not store %s: %v", scanner.DeviceID(), showing.DeviceID(), err)
	}
}

// TestPairingQRWithoutRadio checks that a code carries no Bluetooth locator
// while the radio is off.
func TestPairingQRWithoutRadio(t *testing.T) {
	network := vnet.NewNetwork()
	bus := fake.NewBus()
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })

	n := newBluetoothNodeWith(t, network, bus, radio.Adapter(), 26220, nil)
	n.start(t)

	if err := n.OpenPairing(model.RolePersonal); err != nil {
		t.Fatalf("open the pairing window: %v", err)
	}
	defer func() { _ = n.ClosePairing() }()

	code, err := n.PairingQR()
	if err != nil {
		t.Fatalf("pairing code: %v", err)
	}
	if code.Locator != nil {
		t.Fatalf("the code of a stopped radio carries locator %x", code.Locator)
	}
	if len(code.Addrs) == 0 {
		t.Fatal("the code has no address")
	}
}
