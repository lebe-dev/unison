package relay

import (
	"errors"
	"net"
	"os"
	"testing"
	"time"
)

// TestConnBoundsQueueAndDeadlines checks the packet connection contract: the
// inbound queue is bounded, a write while disconnected is dropped, and the
// deadlines and close end blocked calls.
func TestConnBoundsQueueAndDeadlines(t *testing.T) {
	dialer, err := NewDialer(Config{URL: "relay.example.com:443", Token: testToken})
	if err != nil {
		t.Fatalf("new dialer: %v", err)
	}
	conn := newConn(dialer, []byte("pair"), Addr{name: "relay:1"}, 2)
	t.Cleanup(func() { _ = conn.Close() })

	for i := range 3 {
		conn.push([]byte{byte(i)})
	}
	if conn.LocalAddr().String() != "relay:1" || conn.RemoteAddr().Network() != "relay" {
		t.Fatalf("unexpected address %q", conn.LocalAddr())
	}

	buf := make([]byte, 1)
	for i := range 2 {
		n, addr, err := conn.ReadFrom(buf)
		if err != nil {
			t.Fatalf("read queued datagram %d: %v", i, err)
		}
		if n != 1 || buf[0] != byte(i) || addr.String() != "relay:1" {
			t.Fatalf("read datagram %d: n=%d value=%d addr=%s", i, n, buf[0], addr)
		}
	}
	if err := conn.SetReadDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	if _, _, err := conn.ReadFrom(buf); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("read past the deadline: got %v, want %v", err, os.ErrDeadlineExceeded)
	}

	if err := conn.SetWriteDeadline(time.Now().Add(-time.Second)); err != nil {
		t.Fatalf("set write deadline: %v", err)
	}
	if _, err := conn.WriteTo([]byte("x"), conn.RemoteAddr()); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("write past the deadline: got %v, want %v", err, os.ErrDeadlineExceeded)
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		t.Fatalf("clear deadlines: %v", err)
	}
	if n, err := conn.WriteTo([]byte("abc"), nil); n != 3 || err != nil {
		t.Fatalf("write while disconnected: got %d, %v", n, err)
	}

	if err := conn.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, _, err := conn.ReadFrom(buf); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("read after close: got %v, want %v", err, net.ErrClosed)
	}
	if _, err := conn.WriteTo([]byte("x"), nil); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("write after close: got %v, want %v", err, net.ErrClosed)
	}
}
