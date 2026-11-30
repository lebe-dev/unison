package pairing

import (
	"context"
	"testing"
	"time"

	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/ports/fake"
	"github.com/lebe-dev/unison/core/transport"
)

// TestPairingAttemptLimitCountsRelayInvites checks that the short-code attempt
// budget is one budget for every bearer: attempts spent on the local network
// also refuse a relay invite of the same window until the period ends.
func TestPairingAttemptLimitCountsRelayInvites(t *testing.T) {
	hub := newMockRelayHub()
	network, bus := testNetwork(t)
	n := newNode(t, network, bus, 11, 47000)
	clock := fake.NewClock(time.Unix(1_700_000_000, 0))
	relayClient := &countingRelayClient{mockRelayClient: &mockRelayClient{hub: hub, token: "aggregate"}}

	window, err := Open(context.Background(), Options{
		Identity:            n.identity,
		Trust:               n.trust,
		Discovery:           n.discovery,
		Name:                n.name,
		Platform:            model.PlatformMacOS,
		Role:                model.RolePersonal,
		Clock:               clock,
		ListenPacket:        n.sockets.ListenPacket,
		Config:              transport.Config{HandshakeTimeout: 2 * time.Second},
		Relay:               relayClient,
		RelayBeaconInterval: time.Hour,
	})
	if err != nil {
		t.Fatalf("open the window: %v", err)
	}
	t.Cleanup(func() { _ = window.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), testTimeout)
	defer cancel()

	// Spend the shared budget on local network connections.
	for i := 0; i < maxAttempts; i++ {
		sockets := newSockets(network, 48000+i*10)
		pc, err := sockets.ListenPacket(ctx)
		if err != nil {
			t.Fatalf("client socket %d: %v", i, err)
		}
		client := testIdentity(t, byte(60+i))
		dialer, err := transport.NewDialer(pc, client, unpairedVerifier{}, transport.Config{})
		if err != nil {
			_ = pc.Close()
			t.Fatalf("client dialer %d: %v", i, err)
		}
		t.Cleanup(func() { _ = dialer.Close() })
		conn, _ := requestPairing(ctx, t, dialer, window.Addr().String(), client)
		t.Cleanup(func() { _ = conn.Close() })
		waitEvent(t, window, EventRequest)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		window.mu.Lock()
		ready := window.relayDiscovery != nil
		window.mu.Unlock()
		if ready {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	attacker := hub.open("disc:aggregate")
	t.Cleanup(func() { _ = attacker.Close() })

	sendInvite := func(initiator [8]byte) {
		t.Helper()
		var msg [relaySignalLen]byte
		copy(msg[:4], relayMagic[:])
		msg[4] = relayMsgInvite
		copy(msg[5:13], initiator[:])
		copy(msg[13:21], window.relayID[:])
		if _, err := attacker.WriteTo(msg[:], attacker.LocalAddr()); err != nil {
			t.Fatalf("send the relay invite: %v", err)
		}
	}

	sendInvite([8]byte{0x77, 0x01})
	time.Sleep(300 * time.Millisecond)
	if got := relayClient.sessions(); got != 0 {
		t.Fatalf("a relay invite opened %d sessions after the budget was spent on the local network", got)
	}

	// The budget is a rate: the same invite is accepted after the period.
	clock.Advance(attemptWindow)
	sendInvite([8]byte{0x77, 0x02})
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && relayClient.sessions() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	if got := relayClient.sessions(); got != 1 {
		t.Fatalf("relay sessions after the period = %d, want one", got)
	}
}
