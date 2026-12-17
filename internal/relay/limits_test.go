package relay

import (
	"bytes"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/quic-go/quic-go"

	relayv1 "github.com/lebe-dev/unison/proto/unison/relay/v1"
)

// TestTokenBucketRefillsAndCaps checks the datagram rate accounting of one
// token.
func TestTokenBucketRefillsAndCaps(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	bucket := newTokenBucket(2, 2, now)

	for range 2 {
		if !bucket.take(now) {
			t.Fatal("a full bucket refused a datagram within its burst")
		}
	}
	if bucket.take(now) {
		t.Fatal("a bucket accepted a datagram above its burst")
	}
	half := now.Add(500 * time.Millisecond)
	if !bucket.take(half) {
		t.Fatal("a bucket did not refill after half a second")
	}
	if bucket.take(half) {
		t.Fatal("a bucket accepted more than its refill")
	}
	long := now.Add(10 * time.Second)
	for range 2 {
		if !bucket.take(long) {
			t.Fatal("a bucket did not refill to its burst")
		}
	}
	if bucket.take(long) {
		t.Fatal("a bucket refilled above its burst")
	}
}

// TestTokenStateQuotaAndRate checks that rejected datagrams count neither as
// traffic nor as quota, and that the quota opens again after its window.
func TestTokenStateQuotaAndRate(t *testing.T) {
	cfg := DefaultConfig()
	cfg.QuotaBytes = 100
	cfg.QuotaWindow = time.Hour
	cfg.RatePerSecond = 10
	cfg.RateBurst = 2
	now := time.Unix(1_700_000_000, 0)
	state := newTokenState("token", cfg, now)

	if err := state.take(now, 40); err != nil {
		t.Fatalf("first datagram: %v", err)
	}
	if err := state.take(now, 40); err != nil {
		t.Fatalf("second datagram: %v", err)
	}
	if err := state.take(now, 10); !errors.Is(err, errRateLimited) {
		t.Fatalf("rate limited datagram: got %v, want %v", err, errRateLimited)
	}

	later := now.Add(time.Second)
	if err := state.take(later, 20); err != nil {
		t.Fatalf("datagram after refill: %v", err)
	}
	if err := state.take(later, 1); !errors.Is(err, errQuotaExceeded) {
		t.Fatalf("datagram over quota: got %v, want %v", err, errQuotaExceeded)
	}
	if err := state.take(later.Add(time.Hour), 60); err != nil {
		t.Fatalf("datagram after the quota window: %v", err)
	}
}

// TestTokenSetFindKeepsTokensApart checks that every configured token has its
// own accounting and that an unknown token matches none.
func TestTokenSetFindKeepsTokensApart(t *testing.T) {
	cfg := DefaultConfig()
	now := time.Unix(1_700_000_000, 0)
	set := newTokenSet([]string{"first", "second"}, cfg, now)

	first := set.find([]byte("first"))
	second := set.find([]byte("second"))
	if first == nil || second == nil {
		t.Fatal("a configured token was not found")
	}
	if first == second || first.tenant == second.tenant {
		t.Fatal("two tokens share their accounting")
	}
	if first.tenant != newTokenState("first", cfg, now).tenant {
		t.Fatal("the tenant is not the hash of the token")
	}
	for _, unknown := range [][]byte{nil, []byte(""), []byte("third")} {
		if got := set.find(unknown); got != nil {
			t.Fatalf("unknown token %q matched a configured token", unknown)
		}
	}
}

// TestQuotaExceeded closes the connection of a token that used its quota.
func TestQuotaExceeded(t *testing.T) {
	cfg := testConfig(t)
	cfg.QuotaBytes = 2000
	server := startServer(t, cfg)
	box := newMailboxID("pair")

	sender := dialQUIC(t, server, testToken, box)
	receiver := dialWS(t, server, testToken, box)

	payload := bytes.Repeat([]byte{0x7f}, 900)
	for i := range 3 {
		if err := sender.send(box, payload); err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
	}

	if delivered := len(receiver.drain()); delivered != 2 {
		t.Fatalf("delivered datagrams: got %d, want 2", delivered)
	}
	sender.expectClosed()
	waitFor(t, "the connection is gone", func() bool {
		return server.metrics.connections[transportQUIC].Load() == 0
	})
}

// TestQuotaSharedByToken counts the traffic of every connection of a token.
func TestQuotaSharedByToken(t *testing.T) {
	cfg := testConfig(t)
	cfg.QuotaBytes = 1000
	server := startServer(t, cfg)
	box := newMailboxID("pair")

	first := dialQUIC(t, server, testToken, box)
	second := dialQUIC(t, server, testToken, box)
	receiver := dialWS(t, server, testToken, box)

	payload := bytes.Repeat([]byte{0x11}, 400)
	if err := first.send(box, payload); err != nil {
		t.Fatalf("send from the first: %v", err)
	}
	if err := second.send(box, payload); err != nil {
		t.Fatalf("send from the second: %v", err)
	}
	receiver.expectDatagram(box, payload)
	receiver.expectDatagram(box, payload)

	if err := second.send(box, payload); err != nil {
		t.Fatalf("send over the quota: %v", err)
	}
	second.expectClosed()
}

// TestRateLimit drops the datagrams above the rate of a token.
func TestRateLimit(t *testing.T) {
	cfg := testConfig(t)
	cfg.RatePerSecond = 1
	cfg.RateBurst = 2
	server := startServer(t, cfg)
	box := newMailboxID("pair")

	sender := dialQUIC(t, server, testToken, box)
	receiver := dialWS(t, server, testToken, box)

	payload := []byte("rate limited")
	for range 5 {
		if err := sender.send(box, payload); err != nil {
			t.Fatalf("send: %v", err)
		}
	}

	if delivered := len(receiver.drain()); delivered > 2 {
		t.Fatalf("delivered datagrams: got %d, want at most 2", delivered)
	}
	if dropped := server.metrics.drops[dropRateLimit].Load(); dropped < 1 {
		t.Fatalf("rate limited datagrams: got %d, want at least 1", dropped)
	}
}

// TestMalformedDatagramDropped drops bytes that are not a datagram frame and a
// datagram with an empty payload.
func TestMalformedDatagramDropped(t *testing.T) {
	server := startServer(t, testConfig(t))
	box := newMailboxID("pair")

	sender := dialQUIC(t, server, testToken, box)
	receiver := dialWS(t, server, testToken, box)

	if err := sender.sendRaw([]byte("not a frame")); err != nil {
		t.Fatalf("send malformed frame: %v", err)
	}
	receiver.expectNothing()
	waitFor(t, "the malformed frame is dropped", func() bool {
		return server.metrics.drops[dropMalformed].Load() == 1
	})

	if err := sender.send(box, nil); err != nil {
		t.Fatalf("send empty payload: %v", err)
	}
	receiver.expectNothing()
	waitFor(t, "the empty datagram is dropped", func() bool {
		return server.metrics.drops[dropMalformed].Load() == 2
	})
}

// TestOversizedDatagram drops a payload above the limit.
func TestOversizedDatagram(t *testing.T) {
	cfg := testConfig(t)
	cfg.MaxDatagramBytes = 64
	server := startServer(t, cfg)
	box := newMailboxID("pair")

	sender := dialQUIC(t, server, testToken, box)
	receiver := dialWS(t, server, testToken, box)

	if err := sender.send(box, bytes.Repeat([]byte{0x01}, 200)); err != nil {
		t.Fatalf("send: %v", err)
	}
	receiver.expectNothing()
	if dropped := server.metrics.drops[dropTooLarge].Load(); dropped != 1 {
		t.Fatalf("oversized datagrams: got %d, want 1", dropped)
	}
}

// TestUnregisteredMailbox drops a datagram of a mailbox the client did not join.
func TestUnregisteredMailbox(t *testing.T) {
	server := startServer(t, testConfig(t))
	own := newMailboxID("own")
	foreign := newMailboxID("foreign")

	sender := dialQUIC(t, server, testToken, own)
	receiver := dialWS(t, server, testToken, foreign)

	if err := sender.send(foreign, []byte("spoofed")); err != nil {
		t.Fatalf("send: %v", err)
	}
	receiver.expectNothing()
	if dropped := server.metrics.drops[dropNotMember].Load(); dropped != 1 {
		t.Fatalf("datagrams of a foreign mailbox: got %d, want 1", dropped)
	}
}

// TestInvalidMailboxID refuses mailbox ids of the wrong size.
func TestInvalidMailboxID(t *testing.T) {
	server := startServer(t, testConfig(t))

	client := dialQUICIDs(t, server, testToken, [][]byte{[]byte("short")})
	client.expectStatus(relayv1.RelayStatus_RELAY_STATUS_INVALID_ARGUMENT)

	wsClient := dialWSIDs(t, server, testToken, [][]byte{bytes.Repeat([]byte{0x02}, 20)})
	wsClient.expectStatus(relayv1.RelayStatus_RELAY_STATUS_INVALID_ARGUMENT)

	empty := dialQUICIDs(t, server, testToken, nil)
	empty.expectStatus(relayv1.RelayStatus_RELAY_STATUS_INVALID_ARGUMENT)
}

// TestTooManyMailboxes refuses a registration above the mailbox limit.
func TestTooManyMailboxes(t *testing.T) {
	cfg := testConfig(t)
	cfg.MaxMailboxes = 1
	server := startServer(t, cfg)

	client := dialQUIC(t, server, testToken, newMailboxID("one"), newMailboxID("two"))
	client.expectStatus(relayv1.RelayStatus_RELAY_STATUS_INVALID_ARGUMENT)
}

// TestMailboxEviction drops the oldest member of a full mailbox.
func TestMailboxEviction(t *testing.T) {
	server := startServer(t, testConfig(t))
	box := newMailboxID("crowded")

	clients := make([]*testClient, 0, maxMailboxMembers+1)
	for range maxMailboxMembers + 1 {
		clients = append(clients, dialQUIC(t, server, testToken, box))
	}
	oldest, sender := clients[0], clients[1]

	if err := sender.send(box, []byte("newest wins")); err != nil {
		t.Fatalf("send: %v", err)
	}
	for _, client := range clients[2:] {
		client.expectDatagram(box, []byte("newest wins"))
	}
	oldest.expectNothing()
}

// TestMailboxRegistryLimit refuses a registration when the server is full.
func TestMailboxRegistryLimit(t *testing.T) {
	cfg := testConfig(t)
	cfg.MaxMailboxesTotal = 1
	server := startServer(t, cfg)

	first := dialQUIC(t, server, testToken, newMailboxID("one"))
	first.expectStatus(relayv1.RelayStatus_RELAY_STATUS_OK)

	second := dialWS(t, server, testToken, newMailboxID("two"))
	second.expectStatus(relayv1.RelayStatus_RELAY_STATUS_UNAVAILABLE)
}

// TestConnectionLimit refuses connections above the limit.
func TestConnectionLimit(t *testing.T) {
	cfg := testConfig(t)
	cfg.MaxConnections = 1
	server := startServer(t, cfg)

	first := dialQUIC(t, server, testToken, newMailboxID("one"))
	first.expectStatus(relayv1.RelayStatus_RELAY_STATUS_OK)

	conn := dialRawQUIC(t, server, &quic.Config{EnableDatagrams: true})
	select {
	case <-conn.Context().Done():
	case <-time.After(testTimeout):
		t.Fatal("server kept a connection above the limit")
	}
	waitFor(t, "the refused connection is counted", func() bool {
		return server.metrics.registrations[relayv1.RelayStatus_RELAY_STATUS_UNAVAILABLE].Load() == 1
	})
}

// TestFirstFrameNotRegister refuses a connection that opens with another frame.
func TestFirstFrameNotRegister(t *testing.T) {
	server := startServer(t, testConfig(t))
	conn := dialRawQUIC(t, server, &quic.Config{EnableDatagrams: true})

	box := newMailboxID("pair")
	frame := &relayv1.Frame{Body: &relayv1.Frame_Datagram{Datagram: &relayv1.Datagram{
		MailboxId: box[:],
		Payload:   []byte("before registration"),
	}}}
	reply := registerStream(t, conn, frame)
	if got := reply.GetStatus(); got != relayv1.RelayStatus_RELAY_STATUS_INVALID_ARGUMENT {
		t.Fatalf("status: got %v, want %v", got, relayv1.RelayStatus_RELAY_STATUS_INVALID_ARGUMENT)
	}
}

// TestUnregisteredBufferBound keeps the data a connection may push before it
// registers small. The first stream holds the server in the middle of a length
// prefix, and the other streams are never read, so everything they carry would
// stay in the memory of the server.
func TestUnregisteredBufferBound(t *testing.T) {
	server := startServer(t, testConfig(t))
	conn := dialRawQUIC(t, server, &quic.Config{EnableDatagrams: true})

	first, err := conn.OpenStream()
	if err != nil {
		t.Fatalf("open stream: %v", err)
	}
	if _, err := first.Write([]byte{0x80}); err != nil {
		t.Fatalf("write length prefix: %v", err)
	}

	pushed := 0
	for range 8 {
		stream, err := conn.OpenStream()
		if err != nil {
			break
		}
		if err := stream.SetWriteDeadline(time.Now().Add(300 * time.Millisecond)); err != nil {
			t.Fatalf("set deadline: %v", err)
		}
		n, _ := stream.Write(make([]byte, 1<<20))
		pushed += n
	}

	const limit = 4 * maxRegisterBytes
	if pushed > limit {
		t.Fatalf("an unregistered connection pushed %d bytes, limit %d", pushed, limit)
	}
}

// TestRegisterWithinStreamWindow still accepts a registration of the largest
// size after the windows were reduced.
func TestRegisterWithinStreamWindow(t *testing.T) {
	cfg := testConfig(t)
	cfg.MaxMailboxes = maxLimitsMailboxes
	server := startServer(t, cfg)

	boxes := make([]mailboxID, 0, maxLimitsMailboxes)
	for i := range maxLimitsMailboxes {
		boxes = append(boxes, newMailboxID(fmt.Sprintf("box-%d", i)))
	}
	client := dialQUIC(t, server, testToken, boxes...)
	client.expectStatus(relayv1.RelayStatus_RELAY_STATUS_OK)
}
