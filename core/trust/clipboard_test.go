package trust

import (
	"context"
	"errors"
	"testing"

	"github.com/lebe-dev/unison/core/model"
)

// TestClipboardAutoApplyPreference checks the per-peer automatic clipboard
// preference, its enabled default and the rejected peers.
func TestClipboardAutoApplyPreference(t *testing.T) {
	ctx := context.Background()
	ts := openTestStore(t)

	peer := testPeer(t, 31, model.RolePersonal)
	other := testPeer(t, 32, model.RolePersonal)
	friends := testPeer(t, 33, model.RoleFriends)
	revoked := testPeer(t, 34, model.RolePersonal)
	for _, p := range []Peer{peer, other, friends, revoked} {
		if err := ts.Add(ctx, p); err != nil {
			t.Fatalf("add peer: %v", err)
		}
	}
	if err := ts.MarkRevoked(ctx, revoked.DeviceID()); err != nil {
		t.Fatalf("revoke peer: %v", err)
	}
	id := peer.DeviceID()

	stored, err := ts.Get(ctx, id)
	if err != nil {
		t.Fatalf("get peer: %v", err)
	}
	if stored.ClipboardAutoApplyDisabled {
		t.Fatal("automatic clipboard updates are disabled by default")
	}

	changed, err := ts.SetClipboardAutoApplyDisabled(ctx, id, true)
	if err != nil || !changed {
		t.Fatalf("disable automatic updates: changed %t, %v", changed, err)
	}
	if changed, err := ts.SetClipboardAutoApplyDisabled(ctx, id, true); err != nil || changed {
		t.Fatalf("disable automatic updates again: changed %t, %v", changed, err)
	}
	stored, err = ts.Get(ctx, id)
	if err != nil {
		t.Fatalf("get peer: %v", err)
	}
	if !stored.ClipboardAutoApplyDisabled {
		t.Fatal("automatic clipboard updates are still enabled")
	}
	otherStored, err := ts.Get(ctx, other.DeviceID())
	if err != nil {
		t.Fatalf("get the other peer: %v", err)
	}
	if otherStored.ClipboardAutoApplyDisabled {
		t.Fatal("the preference changed for another peer")
	}

	changed, err = ts.SetClipboardAutoApplyDisabled(ctx, id, false)
	if err != nil || !changed {
		t.Fatalf("enable automatic updates: changed %t, %v", changed, err)
	}
	stored, err = ts.Get(ctx, id)
	if err != nil {
		t.Fatalf("get peer: %v", err)
	}
	if stored.ClipboardAutoApplyDisabled {
		t.Fatal("automatic clipboard updates are still disabled")
	}

	if _, err := ts.SetClipboardAutoApplyDisabled(ctx, friends.DeviceID(), true); !errors.Is(err, ErrInvalidPeer) {
		t.Fatalf("change the preference of a friends peer: got %v, want ErrInvalidPeer", err)
	}
	if _, err := ts.SetClipboardAutoApplyDisabled(ctx, revoked.DeviceID(), true); !errors.Is(err, ErrPeerRevoked) {
		t.Fatalf("change the preference of a revoked peer: got %v, want ErrPeerRevoked", err)
	}
	unknown := testPeer(t, 35, model.RolePersonal).DeviceID()
	if _, err := ts.SetClipboardAutoApplyDisabled(ctx, unknown, true); !errors.Is(err, ErrPeerNotFound) {
		t.Fatalf("change the preference of an unknown peer: got %v, want ErrPeerNotFound", err)
	}
	if _, err := ts.SetClipboardAutoApplyDisabled(ctx, model.DeviceID{}, true); !errors.Is(err, ErrInvalidPeer) {
		t.Fatalf("change the preference of a zero id: got %v, want ErrInvalidPeer", err)
	}
}
