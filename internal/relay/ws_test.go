package relay

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/hex"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/coder/websocket"

	relayv1 "github.com/lebe-dev/unison/proto/unison/relay/v1"
)

// dialRawWS opens a WebSocket connection to the relay without registering.
func dialRawWS(t *testing.T, server *Server, subprotocols []string) *websocket.Conn {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	httpClient := &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12},
	}}
	url := "wss://" + server.Addrs().WS + WSPath
	sock, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{ //nolint:bodyclose
		HTTPClient:   httpClient,
		Subprotocols: subprotocols,
	})
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	t.Cleanup(func() { _ = sock.CloseNow() })
	return sock
}

// TestWSRequiresSubprotocol closes a WebSocket that does not negotiate the
// relay subprotocol.
func TestWSRequiresSubprotocol(t *testing.T) {
	server := startServer(t, testConfig(t))
	sock := dialRawWS(t, server, nil)

	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	if _, _, err := sock.Read(ctx); err == nil {
		t.Fatal("the relay accepted a WebSocket without the relay subprotocol")
	} else if got := websocket.CloseStatus(err); got != websocket.StatusPolicyViolation {
		t.Fatalf("close status: got %v, want %v", got, websocket.StatusPolicyViolation)
	}
}

// TestWSRejectsInvalidRegistration closes a WebSocket whose first message is
// not a binary registration frame.
func TestWSRejectsInvalidRegistration(t *testing.T) {
	tests := []struct {
		name    string
		message websocket.MessageType
		data    []byte
	}{
		{name: "text", message: websocket.MessageText, data: []byte("not a frame")},
		{name: "malformed", message: websocket.MessageBinary, data: []byte("not a frame")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := startServer(t, testConfig(t))
			sock := dialRawWS(t, server, []string{WSSubprotocol})

			ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
			defer cancel()
			if err := sock.Write(ctx, test.message, test.data); err != nil {
				t.Fatalf("write registration: %v", err)
			}
			var err error
			for err == nil {
				_, _, err = sock.Read(ctx)
			}
			if got := websocket.CloseStatus(err); got != wsCloseCode(relayv1.RelayStatus_RELAY_STATUS_INVALID_ARGUMENT) {
				t.Fatalf("close status: got %v, want %v", got, wsCloseCode(relayv1.RelayStatus_RELAY_STATUS_INVALID_ARGUMENT))
			}
		})
	}
}

// TestWSConnectionLimit refuses a WebSocket above the connection limit.
func TestWSConnectionLimit(t *testing.T) {
	cfg := testConfig(t)
	cfg.MaxConnections = 1
	server := startServer(t, cfg)

	first := dialWS(t, server, testToken, newMailboxID("one"))
	first.expectStatus(relayv1.RelayStatus_RELAY_STATUS_OK)

	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()
	httpClient := &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true, MinVersion: tls.VersionTLS12},
	}}
	url := "wss://" + server.Addrs().WS + WSPath
	_, resp, err := websocket.Dial(ctx, url, &websocket.DialOptions{
		HTTPClient:   httpClient,
		Subprotocols: []string{WSSubprotocol},
	})
	if err == nil {
		t.Fatal("the relay accepted a WebSocket above the connection limit")
	}
	if resp == nil {
		t.Fatalf("no HTTP response from the refused upgrade: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("status: got %d, want %d", resp.StatusCode, http.StatusServiceUnavailable)
	}
	waitFor(t, "the refused WebSocket is counted", func() bool {
		return server.metrics.registrations[relayv1.RelayStatus_RELAY_STATUS_UNAVAILABLE].Load() == 1
	})
}

// syncBuffer is a buffer that log handlers can write from several goroutines.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

// Write appends the log bytes.
func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// String returns the logged text.
func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// TestLogsCarryNoSecrets checks that the server logs neither the access token,
// the mailbox id nor the datagram payload.
func TestLogsCarryNoSecrets(t *testing.T) {
	var logs syncBuffer
	cfg := testConfig(t)
	cfg.Logger = slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	server := startServer(t, cfg)
	box := newMailboxID("secret mailbox")
	payload := []byte("secret payload")

	sender := dialQUIC(t, server, testToken, box)
	receiver := dialWS(t, server, testToken, box)
	if err := sender.send(box, payload); err != nil {
		t.Fatalf("send: %v", err)
	}
	receiver.expectDatagram(box, payload)

	body := logs.String()
	if !strings.Contains(body, "connection registered") {
		t.Fatalf("the server did not log the registration:\n%s", body)
	}
	for _, secret := range []string{testToken, hex.EncodeToString(box[:]), string(payload)} {
		if strings.Contains(body, secret) {
			t.Errorf("logs carry %q:\n%s", secret, body)
		}
	}
}
