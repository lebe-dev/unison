package nodetest

import (
	"context"
	"testing"
	"time"

	"github.com/lebe-dev/unison/core/node"
	"github.com/lebe-dev/unison/core/trust"
)

// peerOf returns the stored trust record of peer on n.
func peerOf(t *testing.T, n *Node, peer *Node) trust.Peer {
	t.Helper()
	record, err := n.Trust().Get(context.Background(), peer.DeviceID())
	if err != nil {
		t.Fatalf("node %s: read peer %s: %v", n.name, peer.name, err)
	}
	return record
}

// waitPeerContact waits until the stored contact of peer on n is after want.
func waitPeerContact(t *testing.T, n *Node, peer *Node, want time.Time) trust.Peer {
	t.Helper()
	deadline := time.Now().Add(n.harness.timeout)
	var record trust.Peer
	for time.Now().Before(deadline) {
		record = peerOf(t, n, peer)
		if record.LastContactAt.After(want) {
			return record
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("node %s: contact with %s is %v, want after %v", n.name, peer.name, record.LastContactAt, want)
	return record
}

// waitPeerRestricted waits until the stored restriction of peer on n matches
// want.
func waitPeerRestricted(t *testing.T, n *Node, peer *Node, want bool) {
	t.Helper()
	deadline := time.Now().Add(n.harness.timeout)
	var record trust.Peer
	for time.Now().Before(deadline) {
		record = peerOf(t, n, peer)
		if record.Restricted == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("node %s: restriction of %s is %t, want %t", n.name, peer.name, record.Restricted, want)
}

// TestInactivityRestrictionReconnect checks the threshold on reconnects and
// the persisted restriction on subsequent contact.
func TestInactivityRestrictionReconnect(t *testing.T) {
	h := New(t)
	a := h.NewNode("alpha")
	b := h.NewNode("beta")
	h.Pair(a, b)

	week := 7 * 24 * time.Hour

	h.Offline(b, a)
	h.Advance(week - time.Hour)
	h.Online(b, a)
	if got := peerOf(t, a, b); got.Restricted {
		t.Fatal("a peer below the threshold was restricted")
	}

	h.Offline(b, a)
	h.Advance(week + time.Hour)
	h.Online(b, a)
	waitPeerRestricted(t, a, b, true)

	// Later contact keeps the restriction.
	h.Offline(b, a)
	h.Advance(time.Minute)
	h.Online(b, a)
	waitPeerRestricted(t, a, b, true)
}

// TestLongSessionContactCheckpoint checks that a long live session does not
// count as inactivity after a brief reconnect.
func TestLongSessionContactCheckpoint(t *testing.T) {
	h := New(t)
	a := h.NewNode("alpha")
	b := h.NewNode("beta")
	h.Pair(a, b)

	initial := peerOf(t, a, b).LastContactAt
	h.Advance(8 * 24 * time.Hour)
	checkpoint := waitPeerContact(t, a, b, initial.Add(7*24*time.Hour))
	if checkpoint.Restricted {
		t.Fatal("the live session was restricted")
	}

	h.Offline(b, a)
	h.Advance(time.Minute)
	h.Online(b, a)
	if got := peerOf(t, a, b); got.Restricted {
		t.Fatal("a brief reconnect after a long session was restricted")
	}
}

// TestAdmissionStorageFailureClosesSession checks that a Personal peer that
// cannot be admitted gets no online event and no contact update.
func TestAdmissionStorageFailureClosesSession(t *testing.T) {
	h := New(t)
	a := h.NewNode("alpha")
	b := h.NewNode("beta")
	h.Pair(a, b)

	h.Offline(b, a)
	before := peerOf(t, a, b).LastContactAt
	if err := a.Store().Settings().SetInt(context.Background(), trust.InactivityThresholdKey, 0); err != nil {
		t.Fatalf("store an invalid threshold: %v", err)
	}
	skip := a.eventCount()

	b.Online()
	a.Online()
	if event, ok := a.waitEvent(node.EventPeerOnline, b.DeviceID(), 600*time.Millisecond, skip); ok {
		t.Fatalf("the invalid admission produced an online event: %+v", event)
	}
	got := peerOf(t, a, b)
	if !got.LastContactAt.Equal(before) {
		t.Fatalf("a failed admission changed contact from %v to %v", before, got.LastContactAt)
	}
	if got.Restricted {
		t.Fatal("a failed admission changed the restriction")
	}
}
