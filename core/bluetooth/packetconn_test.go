//go:build !btspike

package bluetooth_test

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"errors"
	"io"
	"math/big"
	"net"
	"os"
	"testing"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/core/ports/fake"
)

const testALPN = "unison-bluetooth-test"

// pair is one connected pair of fake adapters.
type pair struct {
	radio  *fake.Radio
	client *fake.Bluetooth
	server *fake.Bluetooth
	from   *fake.BluetoothLink
	to     *fake.BluetoothLink
	ctx    context.Context
}

// newPair starts two adapters and connects a link between them.
func newPair(t *testing.T, profile fake.Profile) *pair {
	t.Helper()
	radio := fake.NewRadio()
	if err := radio.SetProfile(profile); err != nil {
		t.Fatalf("set profile: %v", err)
	}
	client := radio.Adapter()
	server := radio.Adapter()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	t.Cleanup(func() { _ = radio.Close() })

	if err := server.Start(ctx, ports.BluetoothConfig{Metadata: []byte{1}, Advertise: true}); err != nil {
		t.Fatalf("start server: %v", err)
	}
	if err := client.Start(ctx, ports.BluetoothConfig{}); err != nil {
		t.Fatalf("start client: %v", err)
	}
	from, to := connect(ctx, t, client, server)
	return &pair{radio: radio, client: client, server: server, from: from, to: to, ctx: ctx}
}

// connect connects a client adapter to a server adapter.
func connect(ctx context.Context, t *testing.T, client, server *fake.Bluetooth) (*fake.BluetoothLink, *fake.BluetoothLink) {
	t.Helper()
	candidates, err := client.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	var candidate ports.BluetoothCandidate
	select {
	case candidate = <-candidates:
	case <-time.After(2 * time.Second):
		t.Fatal("no candidate within the timeout")
	}
	link, err := client.Connect(ctx, candidate)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	accepted, err := server.Accept(ctx)
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	return link.(*fake.BluetoothLink), accepted.(*fake.BluetoothLink)
}

// openMain opens the main channel of both ends.
func (p *pair) openMain(t *testing.T) (net.PacketConn, net.PacketConn) {
	t.Helper()
	from, err := p.from.OpenMain()
	if err != nil {
		t.Fatalf("open main of the client link: %v", err)
	}
	t.Cleanup(func() { _ = from.Close() })
	to, err := p.to.OpenMain()
	if err != nil {
		t.Fatalf("open main of the server link: %v", err)
	}
	t.Cleanup(func() { _ = to.Close() })
	return from, to
}

// tlsConfigs returns a server and a client configuration with a fresh
// certificate.
func tlsConfigs(t *testing.T) (*tls.Config, *tls.Config) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "unison-bluetooth"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	certificate := tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
	return &tls.Config{
		Certificates: []tls.Certificate{certificate},
		NextProtos:   []string{testALPN},
		MinVersion:   tls.VersionTLS13,
	}, &tls.Config{
		InsecureSkipVerify: true, // The handshake of the data plane is what this test proves.
		NextProtos:         []string{testALPN},
		MinVersion:         tls.VersionTLS13,
	}
}

// dial opens a QUIC connection over a packet connection.
func dial(ctx context.Context, t *testing.T, conn net.PacketConn, peer net.Addr, tlsConfig *tls.Config) *quic.Conn {
	t.Helper()
	client, err := quic.Dial(ctx, conn, peer, tlsConfig, &quic.Config{MaxIdleTimeout: 30 * time.Second})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = client.CloseWithError(0, "") })
	if !client.ConnectionState().TLS.HandshakeComplete {
		t.Fatal("the QUIC handshake did not complete")
	}
	return client
}

// serve accepts one stream, reads a length-prefixed payload and answers with
// its size and digest.
func serve(ctx context.Context, t *testing.T, listener *quic.Listener) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		conn, err := listener.Accept(ctx)
		if err != nil {
			done <- err
			return
		}
		stream, err := conn.AcceptStream(ctx)
		if err != nil {
			done <- err
			return
		}
		if err := stream.SetReadDeadline(time.Now().Add(2 * time.Minute)); err != nil {
			done <- err
			return
		}
		var header [4]byte
		if _, err := io.ReadFull(stream, header[:]); err != nil {
			done <- err
			return
		}
		size := int(binary.BigEndian.Uint32(header[:]))
		if size < 0 || size > 8<<20 {
			done <- errors.New("unexpected payload size")
			return
		}
		data := make([]byte, size)
		if _, err := io.ReadFull(stream, data); err != nil {
			done <- err
			return
		}
		digest := sha256.Sum256(data)
		answer := make([]byte, 4+len(digest))
		binary.BigEndian.PutUint32(answer, uint32(size))
		copy(answer[4:], digest[:])
		if _, err := stream.Write(answer); err != nil {
			done <- err
			return
		}
		if err := stream.Close(); err != nil {
			done <- err
			return
		}
		done <- nil
	}()
	return done
}

// echo sends a payload over a QUIC stream and checks the answer of the server.
func echo(ctx context.Context, t *testing.T, conn *quic.Conn, data []byte) {
	t.Helper()
	stream, err := conn.OpenStreamSync(ctx)
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	if err := stream.SetWriteDeadline(time.Now().Add(2 * time.Minute)); err != nil {
		t.Fatalf("set write deadline: %v", err)
	}
	header := make([]byte, 4)
	binary.BigEndian.PutUint32(header, uint32(len(data)))
	if err := writeAll(stream, header); err != nil {
		t.Fatalf("write header: %v", err)
	}
	if err := writeAll(stream, data); err != nil {
		t.Fatalf("write payload: %v", err)
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("close stream: %v", err)
	}
	if err := stream.SetReadDeadline(time.Now().Add(2 * time.Minute)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	answer := make([]byte, 4+sha256.Size)
	if _, err := io.ReadFull(stream, answer); err != nil {
		t.Fatalf("read answer: %v", err)
	}
	if got := binary.BigEndian.Uint32(answer[:4]); int(got) != len(data) {
		t.Fatalf("server received %d bytes, want %d", got, len(data))
	}
	want := sha256.Sum256(data)
	if !bytes.Equal(answer[4:], want[:]) {
		t.Fatal("the payload digest does not match")
	}
}

// writeAll writes the whole slice.
func writeAll(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}

func TestQUICHandshakeAndTransferAtMinimumMTU(t *testing.T) {
	p := newPair(t, fake.Profile{MTU: bluetooth.MinMTU})
	clientConn, serverConn := p.openMain(t)
	serverTLS, clientTLS := tlsConfigs(t)

	ctx, cancel := context.WithTimeout(p.ctx, 2*time.Minute)
	defer cancel()
	listener, err := quic.Listen(serverConn, serverTLS, &quic.Config{MaxIdleTimeout: 30 * time.Second})
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = listener.Close() }()
	served := serve(ctx, t, listener)

	conn := dial(ctx, t, clientConn, p.from.Peer(), clientTLS)
	data := make([]byte, 1<<20)
	for i := range data {
		data[i] = byte(i*31 + 7)
	}
	start := time.Now()
	echo(ctx, t, conn, data)
	if err := <-served; err != nil {
		t.Fatalf("server: %v", err)
	}
	elapsed := time.Since(start)
	stats := p.from.Stats()
	t.Logf("1 MiB at %d-byte ATT payload in %s, %d fragments, peak fragment queue %d",
		bluetooth.MinMTU, elapsed, stats.Sent, stats.PeakQueuedFragments)

	if stats.Sent == 0 {
		t.Fatal("the link carried no fragment")
	}
}

func TestQUICTwoPeers(t *testing.T) {
	radio := fake.NewRadio()
	defer func() { _ = radio.Close() }()
	if err := radio.SetProfile(fake.Profile{MTU: bluetooth.MinMTU}); err != nil {
		t.Fatalf("set profile: %v", err)
	}
	server := radio.Adapter()
	first := radio.Adapter()
	second := radio.Adapter()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := server.Start(ctx, ports.BluetoothConfig{Advertise: true}); err != nil {
		t.Fatalf("start server: %v", err)
	}
	for name, adapter := range map[string]*fake.Bluetooth{"first": first, "second": second} {
		if err := adapter.Start(ctx, ports.BluetoothConfig{}); err != nil {
			t.Fatalf("start %s peer: %v", name, err)
		}
	}
	firstLink, firstAccepted := connect(ctx, t, first, server)
	secondLink, secondAccepted := connect(ctx, t, second, server)

	serverTLS, clientTLS := tlsConfigs(t)
	type listener struct {
		name string
		pc   net.PacketConn
		conn *fake.BluetoothLink
	}
	listeners := []listener{}
	for _, item := range []struct {
		name string
		link *fake.BluetoothLink
	}{{"first", firstAccepted}, {"second", secondAccepted}} {
		pc, err := item.link.OpenMain()
		if err != nil {
			t.Fatalf("open server main: %v", err)
		}
		defer func() { _ = pc.Close() }()
		listeners = append(listeners, listener{name: item.name, pc: pc, conn: item.link})
	}

	served := make([]<-chan error, 0, len(listeners))
	for _, item := range listeners {
		quicListener, err := quic.Listen(item.pc, serverTLS, &quic.Config{MaxIdleTimeout: 30 * time.Second})
		if err != nil {
			t.Fatalf("listen %s: %v", item.name, err)
		}
		defer func() { _ = quicListener.Close() }()
		served = append(served, serve(ctx, t, quicListener))
	}

	for _, item := range []struct {
		name string
		link *fake.BluetoothLink
	}{{"first", firstLink}, {"second", secondLink}} {
		pc, err := item.link.OpenMain()
		if err != nil {
			t.Fatalf("open client main: %v", err)
		}
		defer func() { _ = pc.Close() }()
		conn := dial(ctx, t, pc, item.link.Peer(), clientTLS)
		echo(ctx, t, conn, bytes.Repeat([]byte(item.name), 4096))
	}
	for i, done := range served {
		if err := <-done; err != nil {
			t.Fatalf("server %d: %v", i, err)
		}
	}
}

func TestWriteBackpressureAndClose(t *testing.T) {
	p := newPair(t, fake.Profile{MTU: 64, QueueFragments: 16, QueueDatagrams: 8})
	from, _ := p.openMain(t)

	payload := make([]byte, 400)
	for i := range payload {
		payload[i] = byte(i)
	}
	if err := from.SetWriteDeadline(time.Now().Add(200 * time.Millisecond)); err != nil {
		t.Fatalf("set write deadline: %v", err)
	}
	var err error
	for i := 0; i < 64; i++ {
		if _, err = from.WriteTo(payload, nil); err != nil {
			break
		}
	}
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("write to a stalled peer = %v, want a deadline", err)
	}
	if err := from.SetWriteDeadline(time.Time{}); err != nil {
		t.Fatalf("clear write deadline: %v", err)
	}

	blocked := make(chan error, 1)
	go func() {
		_, err := from.WriteTo(payload, nil)
		blocked <- err
	}()
	select {
	case err := <-blocked:
		t.Fatalf("the write did not block: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	if err := p.from.Close(); err != nil {
		t.Fatalf("close link: %v", err)
	}
	select {
	case err := <-blocked:
		if !errors.Is(err, bluetooth.ErrClosed) {
			t.Fatalf("blocked write after close = %v, want ErrClosed", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the blocked write did not return after close")
	}
}

func TestContextCancellationUnblocksWrites(t *testing.T) {
	radio := fake.NewRadio()
	defer func() { _ = radio.Close() }()
	if err := radio.SetProfile(fake.Profile{MTU: 64, QueueFragments: 16, QueueDatagrams: 8}); err != nil {
		t.Fatalf("set profile: %v", err)
	}
	client := radio.Adapter()
	server := radio.Adapter()
	ctx, cancel := context.WithCancel(context.Background())
	if err := server.Start(ctx, ports.BluetoothConfig{Advertise: true}); err != nil {
		t.Fatalf("start server: %v", err)
	}
	if err := client.Start(ctx, ports.BluetoothConfig{}); err != nil {
		t.Fatalf("start client: %v", err)
	}
	from, to := connect(ctx, t, client, server)
	fromConn, err := from.OpenMain()
	if err != nil {
		t.Fatalf("open client main: %v", err)
	}
	defer func() { _ = fromConn.Close() }()
	if _, err := to.OpenMain(); err != nil {
		t.Fatalf("open server main: %v", err)
	}

	payload := make([]byte, 400)
	for i := 0; i < 64; i++ {
		if err := fromConn.SetWriteDeadline(time.Now().Add(20 * time.Millisecond)); err != nil {
			t.Fatalf("set write deadline: %v", err)
		}
		if _, err := fromConn.WriteTo(payload, nil); err != nil {
			break
		}
	}
	if err := fromConn.SetWriteDeadline(time.Time{}); err != nil {
		t.Fatalf("clear write deadline: %v", err)
	}

	blocked := make(chan error, 1)
	go func() {
		_, err := fromConn.WriteTo(payload, nil)
		blocked <- err
	}()
	select {
	case err := <-blocked:
		t.Fatalf("the write did not block: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	cancel()
	select {
	case err := <-blocked:
		if !errors.Is(err, context.Canceled) && !errors.Is(err, bluetooth.ErrClosed) {
			t.Fatalf("blocked write after cancellation = %v, want a closed link", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the blocked write did not return after cancellation")
	}
}
