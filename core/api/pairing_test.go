package api_test

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/lebe-dev/unison/core/api"
	"github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/node"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/core/ports/fake"
	"github.com/lebe-dev/unison/core/transport/vnet"
	localv1 "github.com/lebe-dev/unison/proto/unison/local/v1"
)

// TestPairingWindow checks the lifecycle of the pairing window.
func TestPairingWindow(t *testing.T) {
	n := newNode(t, vnet.NewNetwork(), fake.NewBus(), 2500)
	n.start(t)
	client := newClient(t, n.Node, api.Options{DeviceName: "one"})
	ctx := callTimeout(t)

	opened, err := client.OpenPairingWindow(ctx, connect.NewRequest(&localv1.OpenPairingWindowRequest{
		Role: localv1.Role_ROLE_PERSONAL,
	}))
	if err != nil {
		t.Fatalf("open pairing window: %v", err)
	}
	window := opened.Msg.GetWindow()
	if !window.GetOpen() {
		t.Fatal("the pairing window is closed")
	}
	if window.GetAddr() == "" {
		t.Error("the pairing window has no address")
	}
	if window.GetExpiresAtUnixMs() == 0 {
		t.Error("the pairing window has no deadline")
	}

	_, err = client.OpenPairingWindow(ctx, connect.NewRequest(&localv1.OpenPairingWindowRequest{
		Role: localv1.Role_ROLE_PERSONAL,
	}))
	requireCode(t, err, connect.CodeFailedPrecondition)

	candidates, err := client.ListPairingCandidates(ctx, connect.NewRequest(&localv1.ListPairingCandidatesRequest{}))
	if err != nil {
		t.Fatalf("list pairing candidates: %v", err)
	}
	if len(candidates.Msg.GetCandidates()) != 0 {
		t.Errorf("the window has %d candidates, want none", len(candidates.Msg.GetCandidates()))
	}

	extended, err := client.ExtendPairingWindow(ctx, connect.NewRequest(&localv1.ExtendPairingWindowRequest{}))
	if err != nil {
		t.Fatalf("extend pairing window: %v", err)
	}
	if !extended.Msg.GetWindow().GetOpen() {
		t.Error("the pairing window closed after the extension")
	}

	if _, err := client.ClosePairingWindow(ctx, connect.NewRequest(&localv1.ClosePairingWindowRequest{})); err != nil {
		t.Fatalf("close pairing window: %v", err)
	}

	_, err = client.ExtendPairingWindow(ctx, connect.NewRequest(&localv1.ExtendPairingWindowRequest{}))
	requireCode(t, err, connect.CodeFailedPrecondition)
}

// TestOpenPairingWindowRole checks the proposed role.
func TestOpenPairingWindowRole(t *testing.T) {
	n := newNode(t, vnet.NewNetwork(), fake.NewBus(), 2600)
	n.start(t)
	client := newClient(t, n.Node, api.Options{DeviceName: "one"})
	ctx := callTimeout(t)

	_, err := client.OpenPairingWindow(ctx, connect.NewRequest(&localv1.OpenPairingWindowRequest{}))
	requireCode(t, err, connect.CodeInvalidArgument)

	if _, err := client.OpenPairingWindow(ctx, connect.NewRequest(&localv1.OpenPairingWindowRequest{
		Role: localv1.Role_ROLE_FRIENDS,
	})); err != nil {
		t.Fatalf("open pairing window: %v", err)
	}
	if err := n.ClosePairing(); err != nil {
		t.Fatalf("close pairing window: %v", err)
	}
}

// TestPairingWindowNotRunning checks the window of a stopped node.
func TestPairingWindowNotRunning(t *testing.T) {
	n := newNode(t, vnet.NewNetwork(), fake.NewBus(), 2700)
	client := newClient(t, n.Node, api.Options{DeviceName: "one"})
	ctx := callTimeout(t)

	_, err := client.OpenPairingWindow(ctx, connect.NewRequest(&localv1.OpenPairingWindowRequest{
		Role: localv1.Role_ROLE_PERSONAL,
	}))
	requireCode(t, err, connect.CodeFailedPrecondition)
}

// TestConfirmSas checks the decisions of a closed window and of an unknown
// device.
func TestConfirmSas(t *testing.T) {
	n := newNode(t, vnet.NewNetwork(), fake.NewBus(), 2800)
	n.start(t)
	client := newClient(t, n.Node, api.Options{DeviceName: "one"})
	ctx := callTimeout(t)

	id := model.DeviceID{1}.String()

	_, err := client.ConfirmSas(ctx, connect.NewRequest(&localv1.ConfirmSasRequest{DeviceId: id}))
	requireCode(t, err, connect.CodeFailedPrecondition)

	if _, err := client.OpenPairingWindow(ctx, connect.NewRequest(&localv1.OpenPairingWindowRequest{
		Role: localv1.Role_ROLE_PERSONAL,
	})); err != nil {
		t.Fatalf("open pairing window: %v", err)
	}

	_, err = client.ConfirmSas(ctx, connect.NewRequest(&localv1.ConfirmSasRequest{DeviceId: id}))
	requireCode(t, err, connect.CodeNotFound)

	_, err = client.RejectSas(ctx, connect.NewRequest(&localv1.RejectSasRequest{DeviceId: id}))
	requireCode(t, err, connect.CodeNotFound)

	_, err = client.ConfirmSas(ctx, connect.NewRequest(&localv1.ConfirmSasRequest{DeviceId: "no-hex"}))
	requireCode(t, err, connect.CodeInvalidArgument)
}

// TestStartSas checks the refused pairing addresses.
func TestStartSas(t *testing.T) {
	n := newNode(t, vnet.NewNetwork(), fake.NewBus(), 2900)
	n.start(t)
	client := newClient(t, n.Node, api.Options{DeviceName: "one"})
	ctx := callTimeout(t)

	if _, err := client.OpenPairingWindow(ctx, connect.NewRequest(&localv1.OpenPairingWindowRequest{
		Role: localv1.Role_ROLE_PERSONAL,
	})); err != nil {
		t.Fatalf("open pairing window: %v", err)
	}

	_, err := client.StartSas(ctx, connect.NewRequest(&localv1.StartSasRequest{}))
	requireCode(t, err, connect.CodeInvalidArgument)

	_, err = client.StartSas(ctx, connect.NewRequest(&localv1.StartSasRequest{Addr: "localhost"}))
	requireCode(t, err, connect.CodeInvalidArgument)

	_, err = client.StartSas(ctx, connect.NewRequest(&localv1.StartSasRequest{Addr: strings.Repeat("a", 256)}))
	requireCode(t, err, connect.CodeInvalidArgument)

	_, err = client.StartSas(ctx, connect.NewRequest(&localv1.StartSasRequest{Addr: "relay:1234"}))
	requireCode(t, err, connect.CodeInvalidArgument)

	_, err = client.StartSas(ctx, connect.NewRequest(&localv1.StartSasRequest{Addr: "relay:0123456789ABCDEF"}))
	requireCode(t, err, connect.CodeInvalidArgument)

	if _, err := client.StartSas(ctx, connect.NewRequest(&localv1.StartSasRequest{Addr: "relay:0123456789abcdef"})); err != nil {
		t.Fatalf("StartSas with valid relay addr failed: %v", err)
	}
}

// TestStartSasBluetoothCandidate checks that StartSas forwards the label of a
// discovered Bluetooth candidate instead of reading it as a network address.
func TestStartSasBluetoothCandidate(t *testing.T) {
	network := vnet.NewNetwork()
	bus := fake.NewBus()
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })

	locator := bluetooth.Locator{0xde, 0xad, 0xbe, 0xef, 1, 2, 3, 4}
	raw, err := bluetooth.EncodeMetadata(bluetooth.Metadata{
		Flags:          bluetooth.MetadataFlagPairing,
		PairingLocator: &locator,
	})
	if err != nil {
		t.Fatalf("encode the metadata: %v", err)
	}
	peer := radio.Adapter()
	if err := peer.Start(context.Background(), ports.BluetoothConfig{Metadata: raw, Advertise: true}); err != nil {
		t.Fatalf("start the peer adapter: %v", err)
	}
	t.Cleanup(func() { _ = peer.Stop() })

	n := newRadioNode(t, network, bus, 3300, radio.Adapter())
	n.start(t)
	ctx := callTimeout(t)
	if err := n.SetBluetoothEnabled(ctx, true); err != nil {
		t.Fatalf("enable bluetooth: %v", err)
	}
	waitBluetoothRadio(t, n.Node)

	client := newClient(t, n.Node, api.Options{DeviceName: "one"})
	if _, err := client.OpenPairingWindow(ctx, connect.NewRequest(&localv1.OpenPairingWindowRequest{
		Role: localv1.Role_ROLE_PERSONAL,
	})); err != nil {
		t.Fatalf("open pairing window: %v", err)
	}

	candidate := waitBluetoothPairingCandidate(t, n.Node)
	if _, err := client.StartSas(ctx, connect.NewRequest(&localv1.StartSasRequest{
		Addr: candidate.Addr,
	})); err != nil {
		t.Fatalf("StartSas with a Bluetooth candidate failed: %v", err)
	}
}

// waitBluetoothRadio waits until the node serves a radio session.
func waitBluetoothRadio(t *testing.T, n *node.Node) {
	t.Helper()

	deadline := time.Now().Add(testTimeout)
	for time.Now().Before(deadline) {
		if _, running := n.BluetoothState(); running {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("the Bluetooth radio did not start within %v", testTimeout)
}

// waitBluetoothPairingCandidate waits for the first Bluetooth pairing candidate
// of the node.
func waitBluetoothPairingCandidate(t *testing.T, n *node.Node) node.PairingCandidate {
	t.Helper()

	deadline := time.Now().Add(testTimeout)
	for time.Now().Before(deadline) {
		for _, candidate := range n.PairingCandidates() {
			if candidate.Endpoint.Kind == node.EndpointBluetooth {
				return candidate
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no Bluetooth pairing candidate within %v", testTimeout)
	return node.PairingCandidate{}
}

// newRadioNode creates a node with an adapter of a fake radio.
func newRadioNode(t *testing.T, network *vnet.Network, bus *fake.Bus, base int, adapter *fake.Bluetooth) *testNode {
	t.Helper()

	name := fmt.Sprintf("device-%d", base)
	clipboard := fake.NewClipboard()
	clock := fake.NewClock(time.Now())
	created, err := node.New(node.Config{
		DataDir:        t.TempDir(),
		Name:           name,
		Platform:       model.PlatformMacOS,
		Keystore:       fake.NewKeystore(),
		Clipboard:      clipboard,
		Discovery:      bus.Discovery(),
		Clock:          clock,
		Logger:         testLogger(),
		ShareDownloads: filepath.Join(t.TempDir(), "Downloads"),
		Limits: node.Limits{
			DialTimeout:       3 * time.Second,
			ReconnectDelay:    50 * time.Millisecond,
			ReconnectMaxDelay: 500 * time.Millisecond,
		},
		ListenPacket: newSocketFactory(network, base).listenPacket,
		Bluetooth:    adapter,
	})
	if err != nil {
		t.Fatalf("create node: %v", err)
	}

	n := &testNode{Node: created, name: name, clipboard: clipboard, clock: clock}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
		defer cancel()
		if err := n.Stop(ctx); err != nil {
			t.Errorf("stop node: %v", err)
		}
	})
	return n
}
