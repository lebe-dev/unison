package relay

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestValidateURL checks the accepted relay addresses and the rejected ones.
func TestValidateURL(t *testing.T) {
	valid := []string{
		"relay.example.com",
		"relay.example.com:443",
		"relay.example.com:8443",
		"https://relay.example.com",
		"https://relay.example.com:8443/",
		"wss://relay.example.com:443",
		"127.0.0.1:443",
		"::1",
		"[::1]:8443",
		"https://[2001:db8::1]:443/",
	}
	for _, raw := range valid {
		if err := ValidateURL(raw); err != nil {
			t.Errorf("ValidateURL(%q) = %v, want nil", raw, err)
		}
	}

	invalid := []string{
		"",
		"   ",
		"http://relay.example.com",
		"ws://relay.example.com:443",
		"ftp://relay.example.com:443",
		"https://relay.example.com/path",
		"https://relay.example.com?query=1",
		"https://user@relay.example.com",
		"https://relay.example.com#fragment",
		"https://:443",
		":443",
		"relay example.com",
		"relay.example.com:http",
		"relay.example.com:0",
		"relay.example.com:65536",
	}
	for _, raw := range invalid {
		if err := ValidateURL(raw); err == nil {
			t.Errorf("ValidateURL(%q) = nil, want an error", raw)
		}
	}
}

// TestNewDialerConfig checks the validation and the derived endpoints.
func TestNewDialerConfig(t *testing.T) {
	if _, err := NewDialer(Config{Token: testToken}); err == nil {
		t.Fatal("accepted a client without a relay address")
	}
	if _, err := NewDialer(Config{URL: "relay.example.com:443"}); err == nil {
		t.Fatal("accepted a client without an access token")
	}
	if _, err := NewDialer(Config{
		URL:      "relay.example.com:443",
		QUICAddr: "no-port",
		Token:    testToken,
	}); err == nil {
		t.Fatal("accepted a malformed QUIC address override")
	}

	dialer, err := NewDialer(Config{
		URL:   "https://relay.example.com:9443/",
		Token: testToken,
	})
	if err != nil {
		t.Fatalf("new dialer: %v", err)
	}
	if dialer.eps.quic != "relay.example.com:9443" {
		t.Errorf("QUIC endpoint: got %q", dialer.eps.quic)
	}
	if dialer.eps.webSocket != "wss://relay.example.com:9443"+WSPath {
		t.Errorf("WebSocket endpoint: got %q", dialer.eps.webSocket)
	}
	if dialer.eps.serverName != "relay.example.com" {
		t.Errorf("server name: got %q", dialer.eps.serverName)
	}
	if dialer.cfg.DialTimeout != DefaultDialTimeout ||
		dialer.cfg.ReconnectDelay != DefaultReconnectDelay ||
		dialer.cfg.ReconnectLimit != DefaultReconnectLimit ||
		dialer.cfg.Queue != DefaultQueue ||
		dialer.cfg.Rollover != DefaultRollover {
		t.Errorf("defaults were not applied: %+v", dialer.cfg)
	}
}

// TestOpenRejectsInvalidKey checks the bounds of the rendezvous key and a
// closed client.
func TestOpenRejectsInvalidKey(t *testing.T) {
	dialer, err := NewDialer(Config{URL: "relay.example.com:443", Token: testToken})
	if err != nil {
		t.Fatalf("new dialer: %v", err)
	}

	for _, key := range [][]byte{nil, make([]byte, maxKeyBytes+1)} {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		if _, err := dialer.Open(ctx, key); err == nil {
			cancel()
			t.Fatalf("Open accepted a key of %d bytes", len(key))
		}
		cancel()
	}

	if err := dialer.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := dialer.Open(ctx, []byte("key")); !errors.Is(err, ErrClosed) {
		t.Fatalf("Open on a closed client: got %v, want %v", err, ErrClosed)
	}
}
