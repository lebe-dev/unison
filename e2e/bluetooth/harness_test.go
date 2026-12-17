package bte2e

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/node"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/core/ports/fake"
	"github.com/lebe-dev/unison/core/relay"
	"github.com/lebe-dev/unison/core/transport"
	"github.com/lebe-dev/unison/core/transport/vnet"
	"github.com/lebe-dev/unison/core/trust"
	relayserver "github.com/lebe-dev/unison/internal/relay"
)

const (
	// waitTimeout bounds one wait for a path, an event or a transfer.
	waitTimeout = 30 * time.Second
	// settleWindow is how long a pair has to keep its paths before a check
	// reads the events of a migration.
	settleWindow = 400 * time.Millisecond
	// relayToken is the access token of the relay of the scenarios.
	relayToken = "e2e-token"
)

// environment owns the virtual network, the fake radio and the optional relay
// of one scenario.
type environment struct {
	network  *vnet.Network
	bus      *fake.Bus
	radio    *fake.Radio
	relayURL string
}

// newEnvironment creates the shared services of one scenario.
func newEnvironment(t *testing.T, withRelay bool) *environment {
	t.Helper()

	network := vnet.NewNetwork()
	t.Cleanup(func() { _ = network.Close() })

	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })

	env := &environment{
		network: network,
		bus:     fake.NewBus(),
		radio:   radio,
	}
	if withRelay {
		env.relayURL = startRelay(t)
	}
	return env
}

// addNode creates one device of the scenario on a virtual address range.
func (e *environment) addNode(t *testing.T, base int, withRelay bool) *device {
	t.Helper()

	clipboard := fake.NewClipboard()
	sockets := newSockets(e.network, base)
	adapter := e.radio.Adapter()
	dir := t.TempDir()
	downloads := filepath.Join(dir, "downloads")
	cfg := node.Config{
		DataDir:        dir,
		Name:           fmt.Sprintf("e2e-%d", base),
		Platform:       model.PlatformMacOS,
		Keystore:       fake.NewKeystore(),
		Clipboard:      clipboard,
		Discovery:      e.bus.Discovery(),
		Bluetooth:      adapter,
		ShareDownloads: downloads,
		Limits: node.Limits{
			DialTimeout:       3 * time.Second,
			ReconnectDelay:    50 * time.Millisecond,
			ReconnectMaxDelay: 500 * time.Millisecond,
			RelayDelay:        300 * time.Millisecond,
			RelayGrace:        time.Second,
		},
		Transport: transport.Config{
			KeepAlive:        100 * time.Millisecond,
			IdleTimeout:      2 * time.Second,
			HandshakeTimeout: 2 * time.Second,
		},
		ListenPacket: sockets.listenPacket,
	}
	if withRelay {
		cfg.Relay = relay.Config{TLS: &tls.Config{InsecureSkipVerify: true}}
	}

	created, err := node.New(cfg)
	if err != nil {
		t.Fatalf("create node: %v", err)
	}
	d := &device{Node: created, clipboard: clipboard, sockets: sockets, adapter: adapter, downloads: downloads}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
		defer cancel()
		if err := d.Stop(ctx); err != nil {
			t.Errorf("stop node: %v", err)
		}
	})
	return d
}

// device is one node of a scenario with its platform ports.
type device struct {
	*node.Node
	clipboard *fake.Clipboard
	adapter   *fake.Bluetooth
	sockets   *sockets
	downloads string
}

// sockets binds the virtual packet connections of one node on consecutive
// addresses and can cut them for a scenario.
type sockets struct {
	network *vnet.Network

	mu    sync.Mutex
	next  int
	conns []*vnet.Conn
}

// newSockets returns a factory that starts at base.
func newSockets(network *vnet.Network, base int) *sockets {
	return &sockets{network: network, next: base}
}

// listenPacket binds the next virtual address.
func (s *sockets) listenPacket(ctx context.Context, _ int) (net.PacketConn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.next > 65535 {
		return nil, fmt.Errorf("socket factory: port %d is out of range", s.next)
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(s.next))
	s.next++
	conn, err := s.network.ListenPacket(addr)
	if err != nil {
		return nil, err
	}
	s.conns = append(s.conns, conn)
	return conn, nil
}

// disconnect drops every datagram the node sends.
func (s *sockets) disconnect() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, conn := range s.conns {
		conn.Disconnect()
	}
}

// reconnect ends the outage of disconnect.
func (s *sockets) reconnect() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, conn := range s.conns {
		conn.Reconnect()
	}
}

// start starts the devices.
func start(t *testing.T, devices ...*device) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	for _, d := range devices {
		if err := d.Start(ctx); err != nil {
			t.Fatalf("start %s: %v", d.Name(), err)
		}
	}
}

// pair stores every device as a Personal peer of the others.
func pair(t *testing.T, devices ...*device) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	for _, d := range devices {
		for _, other := range devices {
			if d == other {
				continue
			}
			err := d.AddPeer(ctx, trust.Peer{
				Public:   other.Identity().Public(),
				Name:     other.Name(),
				Platform: model.PlatformMacOS,
				Role:     model.RolePersonal,
			})
			if err != nil {
				t.Fatalf("add %s to %s: %v", other.Name(), d.Name(), err)
			}
		}
	}
}

// setRelay gives every device the relay of the scenario.
func setRelay(t *testing.T, url string, devices ...*device) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	for _, d := range devices {
		if err := d.SetRelay(ctx, trust.RelaySettings{URL: url, Token: relayToken}); err != nil {
			t.Fatalf("set relay on %s: %v", d.Name(), err)
		}
	}
}

// enableBluetooth turns the Bluetooth path on and waits for the radio session.
func enableBluetooth(t *testing.T, devices ...*device) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	for _, d := range devices {
		if err := d.SetBluetoothEnabled(ctx, true); err != nil {
			t.Fatalf("enable bluetooth on %s: %v", d.Name(), err)
		}
		waitBluetoothRunning(t, d)
	}
}

// waitBluetoothRunning waits until the node runs a radio session.
func waitBluetoothRunning(t *testing.T, d *device) {
	t.Helper()

	deadline := time.Now().Add(waitTimeout)
	for time.Now().Before(deadline) {
		state, running := d.BluetoothState()
		if running && state.Adapter == ports.AdapterOn {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	state, running := d.BluetoothState()
	t.Fatalf("the radio of %s did not start within %v (running %v, state %+v)", d.Name(), waitTimeout, running, state)
}

// waitPath waits until the device has a session with the peer on the path.
func waitPath(t *testing.T, d *device, peer model.DeviceID, path model.Path) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	deadline := time.Now().Add(waitTimeout)
	var last model.PeerState
	for time.Now().Before(deadline) {
		state, err := d.Peer(ctx, peer)
		if err == nil {
			last = state
			if state.Online && state.Path == path {
				return
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no %s connection of %s with %s within %v (last state %+v)", path, d.Name(), peer, waitTimeout, last)
}

// waitOffline waits until the device has no session with the peer.
func waitOffline(t *testing.T, d *device, peer model.DeviceID) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	deadline := time.Now().Add(waitTimeout)
	for time.Now().Before(deadline) {
		state, err := d.Peer(ctx, peer)
		if err == nil && !state.Online {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s kept a session with %s beyond %v", d.Name(), peer, waitTimeout)
}

// settle waits until both devices keep their paths for a moment, so an event
// check is not read while a migration is still in progress.
func settle(t *testing.T, a, b *device) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	deadline := time.Now().Add(waitTimeout)
	var current string
	since := time.Now()
	for time.Now().Before(deadline) {
		aState, aErr := a.Peer(ctx, b.DeviceID())
		bState, bErr := b.Peer(ctx, a.DeviceID())
		next := fmt.Sprintf("%v/%v", aState.Path, bState.Path)
		if aErr != nil || bErr != nil {
			next = "error"
		}
		if next != current {
			current = next
			since = time.Now()
		}
		if aErr == nil && bErr == nil && aState.Online && bState.Online && time.Since(since) >= settleWindow {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the paths did not settle within %v (last %s)", waitTimeout, current)
}

// submitText puts text on the clipboard of the device.
func submitText(t *testing.T, d *device, text string) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	if _, err := d.Clip().Submit(ctx, ports.Content{
		Representations: []ports.Representation{{MIME: mimeTextPlain, Data: []byte(text)}},
	}); err != nil {
		t.Fatalf("submit text on %s: %v", d.Name(), err)
	}
}

// submitImage puts an image on the clipboard of the device.
func submitImage(t *testing.T, d *device, mime string, data []byte) {
	t.Helper()

	d.clipboard.Emit(ports.Snapshot{Content: ports.Content{
		Representations: []ports.Representation{{MIME: mime, Data: data}},
	}})
}

// waitClipboard waits until the clipboard of the device holds the text.
func waitClipboard(t *testing.T, d *device, want string) {
	t.Helper()

	deadline := time.Now().Add(waitTimeout)
	for time.Now().Before(deadline) {
		if content, ok := d.clipboard.LastWrite(); ok {
			for _, representation := range content.Representations {
				if representation.MIME == mimeTextPlain && string(representation.Data) == want {
					return
				}
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("the clipboard of %s did not receive %q within %v", d.Name(), want, waitTimeout)
}

// waitEvent waits for an event of the kind.
func waitEvent(t *testing.T, sub *node.Subscriber, kind node.EventKind) node.Event {
	t.Helper()

	timeout := time.After(waitTimeout)
	for {
		select {
		case event, ok := <-sub.Events():
			if !ok {
				t.Fatalf("the subscription closed while waiting for a %s event", kind)
			}
			if event.Kind == kind {
				return event
			}
		case <-timeout:
			t.Fatalf("no %s event within %v", kind, waitTimeout)
		}
	}
}

// blockLocalNetwork drops every datagram of the local network of the devices.
func blockLocalNetwork(t *testing.T, devices ...*device) {
	t.Helper()

	for _, d := range devices {
		d.sockets.disconnect()
	}
}

// startRelay runs a relay server on a free loopback port and returns its URL.
func startRelay(t *testing.T) string {
	t.Helper()

	certFile, keyFile := relayCertificate(t)
	address := fmt.Sprintf("127.0.0.1:%d", freeRelayPort(t))

	cfg := relayserver.DefaultConfig()
	cfg.QUICAddr = address
	cfg.WSAddr = address
	cfg.HTTPAddr = "127.0.0.1:0"
	cfg.TLSCertFile = certFile
	cfg.TLSKeyFile = keyFile
	cfg.Tokens = []string{relayToken}
	cfg.MaxDatagramBytes = 1400
	cfg.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))

	server, err := relayserver.New(cfg)
	if err != nil {
		t.Fatalf("new relay: %v", err)
	}
	if err := server.Start(); err != nil {
		t.Fatalf("start relay: %v", err)
	}
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Errorf("close relay: %v", err)
		}
	})
	return address
}

// freeRelayPort returns a port that is free for TCP and UDP on the loopback
// address.
func freeRelayPort(t *testing.T) int {
	t.Helper()

	for range 20 {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen TCP: %v", err)
		}
		port := listener.Addr().(*net.TCPAddr).Port
		_ = listener.Close()

		packet, err := net.ListenPacket("udp", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			continue
		}
		_ = packet.Close()
		return port
	}
	t.Fatalf("no free port for both transports")
	return 0
}

// relayCertificate writes a self-signed certificate for the loopback address.
func relayCertificate(t *testing.T) (certFile, keyFile string) {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 64))
	if err != nil {
		t.Fatalf("serial: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "relay e2e"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1"), net.IPv6loopback},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}

	dir := t.TempDir()
	certFile = filepath.Join(dir, "cert.pem")
	keyFile = filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatalf("write certificate: %v", err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	return certFile, keyFile
}
