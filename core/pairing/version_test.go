package pairing

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/lebe-dev/unison/core/identity"
	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/model/protoconv"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/core/protocol"
	"github.com/lebe-dev/unison/core/transport"
	"github.com/lebe-dev/unison/core/transport/vnet"
	wirev1 "github.com/lebe-dev/unison/proto/unison/wire/v1"
)

// TestWindowRejectsNewerProtocolVersion checks that a window refuses a pairing
// request with a newer protocol version, sends its response first so the peer
// learns its version, emits EventFailed with ProtocolNewer and logs a warning.
func TestWindowRejectsNewerProtocolVersion(t *testing.T) {
	network, bus := testNetwork(t)
	node := newNode(t, network, bus, 1, 41100)
	logs := newWarnCapture()
	node.openWithLogger(t, ports.SystemClock, model.RolePersonal, slog.New(logs))

	client := testIdentity(t, 9)
	dialer, closeDialer := newTestDialer(t, network, "127.0.0.1:43100")
	defer closeDialer()

	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	conn, err := dialer.DialPairing(ctx, vnet.NewAddr(node.window.Addr().String()), identity.CertFingerprint{})
	if err != nil {
		t.Fatalf("dial pairing: %v", err)
	}
	defer func() { _ = conn.Close() }()

	stream, err := conn.OpenStream(ctx)
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	public := client.Public()
	request := &wirev1.PairRequest{
		Ed25519Pub:      public.Ed25519,
		MldsaPub:        public.MLDSABytes(),
		DeviceName:      "newer-client",
		Platform:        protoconv.PlatformToProto(model.PlatformMacOS),
		Role:            protoconv.RoleToProto(model.RolePersonal),
		ProtocolVersion: protocol.Version + 1,
	}
	if err := writeMessage(stream, request); err != nil {
		t.Fatalf("send request: %v", err)
	}

	// The responder still sends PairResponse so the initiator sees its version.
	response := &wirev1.PairResponse{}
	if err := newFrameReader(stream).readMessage(response); err != nil {
		t.Fatalf("read response: %v", err)
	}
	if response.GetProtocolVersion() != protocol.Version {
		t.Errorf("response protocol version = %d, want %d", response.GetProtocolVersion(), protocol.Version)
	}

	failed := waitEvent(t, node.window, EventFailed)
	if !errors.Is(failed.Err, ErrIncompatibleVersion) {
		t.Fatalf("failed err = %v, want %v", failed.Err, ErrIncompatibleVersion)
	}
	if failed.ProtocolVersion != protocol.Version+1 || !failed.ProtocolNewer || failed.ProtocolOlder {
		t.Fatalf("failed event = %+v, want newer version %d", failed, protocol.Version+1)
	}
	logs.expect(t, slog.LevelWarn, "pairing peer runs a newer protocol version, this device needs an update")
	assertNoPeer(t, node.trust, client.DeviceID())
}

// TestDialRejectsNewerProtocolVersion checks that the initiating side refuses a
// responder with a newer protocol version, emits EventFailed with ProtocolNewer
// and logs a warning.
func TestDialRejectsNewerProtocolVersion(t *testing.T) {
	network, bus := testNetwork(t)
	node := newNode(t, network, bus, 1, 41110)
	logs := newWarnCapture()
	node.openWithLogger(t, ports.SystemClock, model.RolePersonal, slog.New(logs))

	responder := testIdentity(t, 9)
	pc, err := network.ListenPacket("127.0.0.1:43110")
	if err != nil {
		t.Fatalf("packet connection: %v", err)
	}
	defer func() { _ = pc.Close() }()
	listener, err := transport.NewPairingListener(pc, responder, transport.AcceptPairingPeer, transport.Config{})
	if err != nil {
		t.Fatalf("pairing listener: %v", err)
	}
	defer func() { _ = listener.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	go func() {
		conn, acceptErr := listener.Accept(ctx)
		if acceptErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		stream, streamErr := conn.AcceptStream(ctx)
		if streamErr != nil {
			return
		}
		request := &wirev1.PairRequest{}
		if readErr := newFrameReader(stream).readMessage(request); readErr != nil {
			return
		}
		public := responder.Public()
		_ = writeMessage(stream, &wirev1.PairResponse{
			Ed25519Pub:      public.Ed25519,
			MldsaPub:        public.MLDSABytes(),
			DeviceName:      "newer-responder",
			Platform:        protoconv.PlatformToProto(model.PlatformMacOS),
			Role:            request.Role,
			ProtocolVersion: protocol.Version + 1,
		})
		_ = stream.SetReadDeadline(time.Now().Add(testTimeout))
		_, _ = stream.Read(make([]byte, 1))
	}()

	err = node.window.Dial(ctx, listener.Addr().String())
	if !errors.Is(err, ErrIncompatibleVersion) {
		t.Fatalf("dial err = %v, want %v", err, ErrIncompatibleVersion)
	}
	failed := waitEvent(t, node.window, EventFailed)
	if !errors.Is(failed.Err, ErrIncompatibleVersion) {
		t.Fatalf("failed err = %v, want %v", failed.Err, ErrIncompatibleVersion)
	}
	if failed.ProtocolVersion != protocol.Version+1 || !failed.ProtocolNewer || failed.ProtocolOlder {
		t.Fatalf("failed event = %+v, want newer version %d", failed, protocol.Version+1)
	}
	logs.expect(t, slog.LevelWarn, "pairing peer runs a newer protocol version, this device needs an update")
	assertNoPeer(t, node.trust, responder.DeviceID())
}

// TestCheckProtocolOlderLogsWarn checks that an older peer version is rejected
// with a warning naming the direction.
func TestCheckProtocolOlderLogsWarn(t *testing.T) {
	logs := newWarnCapture()
	w := &Window{log: slog.New(logs)}
	err := w.checkProtocol(peerInfo{
		id:              model.DeviceID{5},
		protocolVersion: protocol.Version - 1,
	})
	if !errors.Is(err, ErrIncompatibleVersion) {
		t.Fatalf("checkProtocol err = %v, want %v", err, ErrIncompatibleVersion)
	}
	logs.expect(t, slog.LevelWarn, "pairing peer runs an older protocol version and needs an update")
}

// openWithLogger opens the pairing window of a test node with a custom logger.
func (n *testNode) openWithLogger(t *testing.T, clock ports.Clock, role model.Role, log *slog.Logger) {
	t.Helper()
	window, err := Open(context.Background(), Options{
		Identity:     n.identity,
		Trust:        n.trust,
		Discovery:    n.discovery,
		ListenPacket: n.sockets.ListenPacket,
		Clock:        clock,
		Logger:       log,
		Name:         n.name,
		Platform:     model.PlatformMacOS,
		Role:         role,
	})
	if err != nil {
		t.Fatalf("open window: %v", err)
	}
	t.Cleanup(func() { _ = window.Close() })
	n.window = window
}

type logEntry struct {
	level   slog.Level
	message string
}

type warnCapture struct {
	entries chan logEntry
}

func newWarnCapture() *warnCapture {
	return &warnCapture{entries: make(chan logEntry, 16)}
}

func (c *warnCapture) Enabled(context.Context, slog.Level) bool { return true }

func (c *warnCapture) Handle(_ context.Context, record slog.Record) error {
	select {
	case c.entries <- logEntry{level: record.Level, message: record.Message}:
	default:
	}
	return nil
}

func (c *warnCapture) WithAttrs([]slog.Attr) slog.Handler { return c }
func (c *warnCapture) WithGroup(string) slog.Handler      { return c }

func (c *warnCapture) expect(t *testing.T, level slog.Level, want string) {
	t.Helper()
	deadline := time.After(testTimeout)
	for {
		select {
		case got := <-c.entries:
			if got.level == level && got.message == want {
				return
			}
		case <-deadline:
			t.Fatalf("did not log %s %q", level, want)
		}
	}
}
