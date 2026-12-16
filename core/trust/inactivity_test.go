package trust

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/ports/fake"
	"github.com/lebe-dev/unison/core/store"
)

// openTrustAt opens a trust store over dir with the complete migration set.
func openTrustAt(t *testing.T, dir string, keys *fake.Keystore) (*Store, *store.Store) {
	t.Helper()
	migrations, err := Migrations()
	if err != nil {
		t.Fatalf("load migrations: %v", err)
	}
	db, err := store.Open(context.Background(), store.Options{
		Dir:        dir,
		Keystore:   keys,
		Migrations: migrations,
	})
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	ts, err := Open(db)
	if err != nil {
		_ = db.Close()
		t.Fatalf("open trust store: %v", err)
	}
	return ts, db
}

// TestInactivityThreshold checks the default, custom values across a restart
// and invalid input.
func TestInactivityThreshold(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	keys := fake.NewKeystore()
	ts, db := openTrustAt(t, dir, keys)

	days, err := ts.InactivityThresholdDays(ctx)
	if err != nil {
		t.Fatalf("read the default threshold: %v", err)
	}
	if DefaultInactivityThresholdDays != 7 {
		t.Fatalf("default threshold constant = %d days, want 7", DefaultInactivityThresholdDays)
	}
	if days != 7 {
		t.Fatalf("default threshold = %d days, want 7", days)
	}
	threshold, err := ts.InactivityThreshold(ctx)
	if err != nil {
		t.Fatalf("read the default threshold duration: %v", err)
	}
	if threshold != DefaultInactivityThreshold {
		t.Fatalf("default threshold duration = %v, want %v", threshold, DefaultInactivityThreshold)
	}

	for _, invalid := range []int{0, -1, -7, MaxInactivityThresholdDays + 1} {
		if err := ts.SetInactivityThresholdDays(ctx, invalid); !errors.Is(err, ErrInvalidThreshold) {
			t.Fatalf("set %d days: got %v, want ErrInvalidThreshold", invalid, err)
		}
	}
	if err := ts.SetInactivityThresholdDays(ctx, 14); err != nil {
		t.Fatalf("set a custom threshold: %v", err)
	}
	days, err = ts.InactivityThresholdDays(ctx)
	if err != nil || days != 14 {
		t.Fatalf("custom threshold = %d days (error %v), want 14", days, err)
	}
	if err := ts.SetInactivityThresholdDays(ctx, 0); !errors.Is(err, ErrInvalidThreshold) {
		t.Fatalf("clear the threshold: got %v, want ErrInvalidThreshold", err)
	}
	if days, err = ts.InactivityThresholdDays(ctx); err != nil || days != 14 {
		t.Fatalf("the invalid change altered the threshold: %d days, %v", days, err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close database: %v", err)
	}

	ts, db = openTrustAt(t, dir, keys)
	t.Cleanup(func() { _ = db.Close() })
	days, err = ts.InactivityThresholdDays(ctx)
	if err != nil || days != 14 {
		t.Fatalf("threshold after restart = %d days (error %v), want 14", days, err)
	}
}

// TestInactivityMigrationSeedsExistingPeers checks that the migration fills
// contact from LastSeenAt and leaves existing peers unrestricted.
func TestInactivityMigrationSeedsExistingPeers(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	keys := fake.NewKeystore()

	all, err := Migrations()
	if err != nil {
		t.Fatalf("load migrations: %v", err)
	}
	before := make([]store.Migration, 0, len(all))
	for _, migration := range all {
		if migration.Version < migrationsBase+4 {
			before = append(before, migration)
		}
	}
	if len(before) != 3 {
		t.Fatalf("loaded %d migrations before inactivity, want 3", len(before))
	}

	db, err := store.Open(ctx, store.Options{Dir: dir, Keystore: keys, Migrations: before})
	if err != nil {
		t.Fatalf("open old database: %v", err)
	}
	peer := testPeer(t, 41, model.RolePersonal)
	peer.AddedAt = time.UnixMilli(1_700_000_000_000)
	peer.LastSeenAt = time.UnixMilli(1_700_000_500_000)
	sealedProfile, err := sealPeerProfile(db.Sealer(), peer)
	if err != nil {
		t.Fatalf("seal profile: %v", err)
	}
	sealedAddrs, err := sealPeerAddrs(db.Sealer(), peer)
	if err != nil {
		t.Fatalf("seal addresses: %v", err)
	}
	if err := db.WithTx(ctx, func(tx *sql.Tx) error {
		const query = `INSERT INTO peers
			(device_id, ed25519_pub, mldsa_pub, role, revoked, added_at, last_seen_at, profile, addrs)
			VALUES (?, ?, ?, ?, 0, ?, ?, ?, ?)`
		_, err := tx.ExecContext(ctx, query,
			peer.Public.DeviceID.Bytes(),
			peer.Public.Ed25519,
			peer.Public.MLDSABytes(),
			int(peer.Role),
			unixMilli(peer.AddedAt),
			unixMilli(peer.LastSeenAt),
			sealedProfile,
			sealedAddrs,
		)
		return err
	}); err != nil {
		t.Fatalf("insert old peer: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close old database: %v", err)
	}

	ts, db := openTrustAt(t, dir, keys)
	t.Cleanup(func() { _ = db.Close() })

	got, err := ts.Get(ctx, peer.Public.DeviceID)
	if err != nil {
		t.Fatalf("get migrated peer: %v", err)
	}
	if got.LastContactAt.UnixMilli() != peer.LastSeenAt.UnixMilli() {
		t.Fatalf("migrated contact = %v, want last seen %v", got.LastContactAt, peer.LastSeenAt)
	}
	if got.Restricted {
		t.Fatal("the migration restricted an existing peer")
	}

	paired := testPeer(t, 42, model.RolePersonal)
	paired.AddedAt = time.UnixMilli(1_700_001_000_000)
	paired.LastSeenAt = time.UnixMilli(1_700_001_100_000)
	if err := ts.Add(ctx, paired); err != nil {
		t.Fatalf("add a newly paired peer: %v", err)
	}
	got, err = ts.Get(ctx, paired.Public.DeviceID)
	if err != nil {
		t.Fatalf("get the new peer: %v", err)
	}
	if got.LastContactAt.UnixMilli() != paired.LastSeenAt.UnixMilli() {
		t.Fatalf("new peer contact = %v, want last seen %v", got.LastContactAt, paired.LastSeenAt)
	}
	if got.Restricted {
		t.Fatal("a newly paired peer starts restricted")
	}

	fresh := testPeer(t, 43, model.RolePersonal)
	if err := ts.Add(ctx, fresh); err != nil {
		t.Fatalf("add a peer without timestamps: %v", err)
	}
	got, err = ts.Get(ctx, fresh.Public.DeviceID)
	if err != nil {
		t.Fatalf("get the fresh peer: %v", err)
	}
	if got.LastContactAt.IsZero() || got.LastContactAt.UnixMilli() != got.AddedAt.UnixMilli() {
		t.Fatalf("fresh peer contact = %v, want added time %v", got.LastContactAt, got.AddedAt)
	}
	if got.Restricted {
		t.Fatal("a freshly paired peer starts restricted")
	}
}

// addContactPeer adds a peer with the given contact time.
func addContactPeer(t *testing.T, ts *Store, seed byte, role model.Role, contact time.Time) Peer {
	t.Helper()
	peer := testPeer(t, seed, role)
	peer.AddedAt = contact
	peer.LastSeenAt = contact
	peer.LastContactAt = contact
	if err := ts.Add(context.Background(), peer); err != nil {
		t.Fatalf("add peer: %v", err)
	}
	return peer
}

// TestAdmitThreshold checks the exact boundary, unusable contact, handover
// continuity, custom thresholds and fail-closed storage reads.
func TestAdmitThreshold(t *testing.T) {
	ctx := context.Background()
	ts, db := openTestStoreWithDB(t)
	t0 := time.UnixMilli(1_700_000_000_000)
	week := 7 * 24 * time.Hour

	t.Run("below the threshold", func(t *testing.T) {
		peer := addContactPeer(t, ts, 51, model.RolePersonal, t0)
		at := t0.Add(week - time.Millisecond)
		got, err := ts.Admit(ctx, peer.DeviceID(), at, false)
		if err != nil {
			t.Fatalf("admit: %v", err)
		}
		if got.Restricted {
			t.Fatal("the peer was restricted below the threshold")
		}
		if !got.LastContactAt.Equal(at) {
			t.Fatalf("contact = %v, want %v", got.LastContactAt, at)
		}
		stored, err := ts.Get(ctx, peer.DeviceID())
		if err != nil {
			t.Fatalf("get peer: %v", err)
		}
		if stored.Restricted || !stored.LastContactAt.Equal(at) {
			t.Fatalf("stored peer = %+v, want unrestricted contact at %v", stored, at)
		}
	})

	t.Run("at the threshold", func(t *testing.T) {
		peer := addContactPeer(t, ts, 52, model.RolePersonal, t0)
		at := t0.Add(week)
		got, err := ts.Admit(ctx, peer.DeviceID(), at, false)
		if err != nil {
			t.Fatalf("admit: %v", err)
		}
		if !got.Restricted {
			t.Fatal("the peer was not restricted at the exact threshold")
		}
		stored, err := ts.Get(ctx, peer.DeviceID())
		if err != nil {
			t.Fatalf("get peer: %v", err)
		}
		if !stored.Restricted || !stored.LastContactAt.Equal(at) {
			t.Fatalf("stored peer = %+v, want restricted contact at %v", stored, at)
		}

		later := at.Add(time.Minute)
		again, err := ts.Admit(ctx, peer.DeviceID(), later, false)
		if err != nil {
			t.Fatalf("admit the restricted peer: %v", err)
		}
		if !again.Restricted {
			t.Fatal("later contact removed the restriction")
		}
		if !again.LastContactAt.Equal(later) {
			t.Fatalf("later contact = %v, want %v", again.LastContactAt, later)
		}
	})

	t.Run("future contact", func(t *testing.T) {
		peer := addContactPeer(t, ts, 54, model.RolePersonal, t0)
		got, err := ts.Admit(ctx, peer.DeviceID(), t0.Add(-time.Minute), false)
		if err != nil {
			t.Fatalf("admit with future contact: %v", err)
		}
		if !got.Restricted {
			t.Fatal("a future contact timestamp did not restrict the peer")
		}
	})

	t.Run("unusable zero contact", func(t *testing.T) {
		peer := addContactPeer(t, ts, 55, model.RolePersonal, t0)
		if err := db.WithTx(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, "UPDATE peers SET last_contact_at = 0 WHERE device_id = ?", peer.DeviceID().Bytes())
			return err
		}); err != nil {
			t.Fatalf("clear contact: %v", err)
		}
		got, err := ts.Admit(ctx, peer.DeviceID(), t0.Add(time.Hour), false)
		if err != nil {
			t.Fatalf("admit with zero contact: %v", err)
		}
		if !got.Restricted {
			t.Fatal("an unusable contact did not restrict the peer")
		}
	})

	t.Run("handover continuity", func(t *testing.T) {
		peer := addContactPeer(t, ts, 56, model.RolePersonal, t0)
		at := t0.Add(week + time.Hour)
		got, err := ts.Admit(ctx, peer.DeviceID(), at, true)
		if err != nil {
			t.Fatalf("admit during handover: %v", err)
		}
		if got.Restricted {
			t.Fatal("a live session handover was counted as inactivity")
		}
		if !got.LastContactAt.Equal(at) {
			t.Fatalf("contact = %v, want %v", got.LastContactAt, at)
		}

		restricted := peer
		restricted.Restricted = true
		restricted.Public, restricted.Role = testPeer(t, 57, model.RolePersonal).Public, model.RolePersonal
		restricted.Name = "restricted"
		if err := ts.Add(ctx, restricted); err != nil {
			t.Fatalf("add restricted peer: %v", err)
		}
		again, err := ts.Admit(ctx, restricted.DeviceID(), at, true)
		if err != nil {
			t.Fatalf("admit the restricted peer during handover: %v", err)
		}
		if !again.Restricted {
			t.Fatal("handover continuity removed the restriction")
		}
	})

	t.Run("friends are never restricted", func(t *testing.T) {
		peer := addContactPeer(t, ts, 58, model.RoleFriends, t0)
		got, err := ts.Admit(ctx, peer.DeviceID(), t0.Add(30*24*time.Hour), false)
		if err != nil {
			t.Fatalf("admit a friend: %v", err)
		}
		if got.Restricted {
			t.Fatal("a Friends device was restricted")
		}
	})

	t.Run("custom threshold", func(t *testing.T) {
		if err := ts.SetInactivityThresholdDays(ctx, 14); err != nil {
			t.Fatalf("set the threshold: %v", err)
		}
		below := addContactPeer(t, ts, 59, model.RolePersonal, t0)
		got, err := ts.Admit(ctx, below.DeviceID(), t0.Add(7*24*time.Hour), false)
		if err != nil {
			t.Fatalf("admit below the custom threshold: %v", err)
		}
		if got.Restricted {
			t.Fatal("the old threshold still applied")
		}
		atThreshold := addContactPeer(t, ts, 60, model.RolePersonal, t0)
		got, err = ts.Admit(ctx, atThreshold.DeviceID(), t0.Add(14*24*time.Hour), false)
		if err != nil {
			t.Fatalf("admit at the custom threshold: %v", err)
		}
		if !got.Restricted {
			t.Fatal("the custom threshold did not restrict the peer")
		}

		if err := ts.SetInactivityThresholdDays(ctx, 30); err != nil {
			t.Fatalf("change the threshold: %v", err)
		}
		stored, err := ts.Get(ctx, atThreshold.DeviceID())
		if err != nil {
			t.Fatalf("get the restricted peer: %v", err)
		}
		if !stored.Restricted {
			t.Fatal("changing the threshold removed the existing restriction")
		}
		if got, err = ts.Admit(ctx, atThreshold.DeviceID(), t0.Add(15*24*time.Hour), false); err != nil || !got.Restricted {
			t.Fatalf("admit below the new threshold: restricted %t, error %v, want restricted", got.Restricted, err)
		}
	})

	t.Run("invalid threshold fails closed", func(t *testing.T) {
		if err := db.Settings().SetInt(ctx, InactivityThresholdKey, 0); err != nil {
			t.Fatalf("store an invalid threshold: %v", err)
		}
		peer := addContactPeer(t, ts, 61, model.RolePersonal, t0)
		if _, err := ts.Admit(ctx, peer.DeviceID(), t0.Add(time.Minute), false); !errors.Is(err, ErrInvalidThreshold) {
			t.Fatalf("admit with an invalid threshold: got %v, want ErrInvalidThreshold", err)
		}
		stored, err := ts.Get(ctx, peer.DeviceID())
		if err != nil {
			t.Fatalf("get peer: %v", err)
		}
		if !stored.LastContactAt.Equal(t0) {
			t.Fatalf("the failed admission changed contact to %v", stored.LastContactAt)
		}
		if err := ts.SetInactivityThresholdDays(ctx, DefaultInactivityThresholdDays); err != nil {
			t.Fatalf("restore the threshold: %v", err)
		}
	})

	t.Run("unknown and revoked peers", func(t *testing.T) {
		unknown := testPeer(t, 62, model.RolePersonal)
		if _, err := ts.Admit(ctx, unknown.DeviceID(), t0, false); !errors.Is(err, ErrPeerNotFound) {
			t.Fatalf("admit unknown peer: got %v, want ErrPeerNotFound", err)
		}
		revoked := addContactPeer(t, ts, 63, model.RolePersonal, t0)
		if err := ts.MarkRevoked(ctx, revoked.DeviceID()); err != nil {
			t.Fatalf("revoke peer: %v", err)
		}
		if _, err := ts.Admit(ctx, revoked.DeviceID(), t0, false); !errors.Is(err, ErrPeerRevoked) {
			t.Fatalf("admit revoked peer: got %v, want ErrPeerRevoked", err)
		}
		if _, err := ts.Admit(ctx, model.DeviceID{}, t0, false); !errors.Is(err, ErrInvalidPeer) {
			t.Fatalf("admit zero id: got %v, want ErrInvalidPeer", err)
		}
		if _, err := ts.Admit(ctx, addContactPeer(t, ts, 64, model.RolePersonal, t0).DeviceID(), time.Time{}, false); !errors.Is(err, ErrInvalidPeer) {
			t.Fatalf("admit without a time: got %v, want ErrInvalidPeer", err)
		}
	})
}

// TestCheckpointAndRestoreTrust checks contact checkpoints, closure of the
// restriction and independence from confirmation flags.
func TestCheckpointAndRestoreTrust(t *testing.T) {
	ctx := context.Background()
	ts := openTestStore(t)
	t0 := time.UnixMilli(1_700_000_000_000)

	peer := testPeer(t, 71, model.RolePersonal)
	peer.AddedAt = t0
	peer.LastSeenAt = t0
	peer.LastContactAt = t0
	peer.Restricted = true
	if err := ts.Add(ctx, peer); err != nil {
		t.Fatalf("add peer: %v", err)
	}
	id := peer.DeviceID()

	later := t0.Add(time.Hour)
	if err := ts.CheckpointContact(ctx, id, later); err != nil {
		t.Fatalf("checkpoint contact: %v", err)
	}
	stored, err := ts.Get(ctx, id)
	if err != nil {
		t.Fatalf("get peer: %v", err)
	}
	if !stored.LastContactAt.Equal(later) {
		t.Fatalf("contact = %v, want %v", stored.LastContactAt, later)
	}
	if !stored.Restricted {
		t.Fatal("a contact checkpoint removed the restriction")
	}
	if err := ts.CheckpointContact(ctx, id, t0.Add(30*time.Minute)); err != nil {
		t.Fatalf("checkpoint older contact: %v", err)
	}
	stored, err = ts.Get(ctx, id)
	if err != nil {
		t.Fatalf("get peer: %v", err)
	}
	if !stored.LastContactAt.Equal(later) {
		t.Fatalf("an older checkpoint moved contact back to %v", stored.LastContactAt)
	}

	if changed, err := ts.SetConfirmRemote(ctx, id, Confirmations{Clipboard: true, Files: true}); err != nil || !changed {
		t.Fatalf("update remote flags: changed %t, err %v", changed, err)
	}
	if _, err := ts.SetRequireConfirmation(ctx, id, ScopeClipboard, true); err != nil {
		t.Fatalf("update local flags: %v", err)
	}
	stored, err = ts.Get(ctx, id)
	if err != nil {
		t.Fatalf("get peer after flag changes: %v", err)
	}
	if !stored.Restricted {
		t.Fatal("a confirmation flag change removed the restriction")
	}

	restoredAt := t0.Add(2 * time.Hour)
	restored, err := ts.RestoreTrust(ctx, id, restoredAt)
	if err != nil {
		t.Fatalf("restore trust: %v", err)
	}
	if restored.Restricted {
		t.Fatal("restore trust kept the restriction")
	}
	if !restored.LastContactAt.Equal(restoredAt) {
		t.Fatalf("restored contact = %v, want %v", restored.LastContactAt, restoredAt)
	}
	stored, err = ts.Get(ctx, id)
	if err != nil {
		t.Fatalf("get restored peer: %v", err)
	}
	if stored.Restricted || !stored.LastContactAt.Equal(restoredAt) {
		t.Fatalf("stored restored peer = %+v", stored)
	}
	if !stored.Confirm.Clipboard || !stored.ConfirmRemote.Clipboard {
		t.Fatal("restore trust changed the confirmation flags")
	}

	friend := addContactPeer(t, ts, 72, model.RoleFriends, t0)
	if err := ts.CheckpointContact(ctx, friend.DeviceID(), later); err != nil {
		t.Fatalf("checkpoint a friend: %v", err)
	}
	gotFriend, err := ts.Get(ctx, friend.DeviceID())
	if err != nil {
		t.Fatalf("get friend: %v", err)
	}
	if gotFriend.LastContactAt.UnixMilli() != t0.UnixMilli() {
		t.Fatalf("checkpointing a friend changed contact to %v", gotFriend.LastContactAt)
	}
	if _, err := ts.RestoreTrust(ctx, friend.DeviceID(), later); !errors.Is(err, ErrInvalidPeer) {
		t.Fatalf("restore trust for a friend: got %v, want ErrInvalidPeer", err)
	}

	revoked := addContactPeer(t, ts, 73, model.RolePersonal, t0)
	if err := ts.MarkRevoked(ctx, revoked.DeviceID()); err != nil {
		t.Fatalf("revoke peer: %v", err)
	}
	if err := ts.CheckpointContact(ctx, revoked.DeviceID(), later); !errors.Is(err, ErrPeerRevoked) {
		t.Fatalf("checkpoint a revoked peer: got %v, want ErrPeerRevoked", err)
	}
	if _, err := ts.RestoreTrust(ctx, revoked.DeviceID(), later); !errors.Is(err, ErrPeerRevoked) {
		t.Fatalf("restore trust for a revoked peer: got %v, want ErrPeerRevoked", err)
	}
	if _, err := ts.RestoreTrust(ctx, model.DeviceID{}, later); !errors.Is(err, ErrInvalidPeer) {
		t.Fatalf("restore trust for zero id: got %v, want ErrInvalidPeer", err)
	}
	if err := ts.CheckpointContact(ctx, id, time.Time{}); !errors.Is(err, ErrInvalidPeer) {
		t.Fatalf("checkpoint without a time: got %v, want ErrInvalidPeer", err)
	}
}

// TestRemoteConfirmationsKeepRestriction checks that signed policy updates,
// reported peer flags and local flag changes do not remove an inactivity
// restriction.
func TestRemoteConfirmationsKeepRestriction(t *testing.T) {
	ctx := context.Background()
	ts := openTestStore(t)
	local, issuer := policyPeers(t)
	t0 := time.UnixMilli(1_700_000_000_000)

	peer := Peer{
		Public:        issuer.Public(),
		Name:          "issuer",
		Platform:      model.PlatformMacOS,
		Role:          model.RolePersonal,
		Restricted:    true,
		AddedAt:       t0,
		LastSeenAt:    t0,
		LastContactAt: t0,
	}
	if err := ts.Add(ctx, peer); err != nil {
		t.Fatalf("add restricted peer: %v", err)
	}
	id := peer.DeviceID()

	if changed, err := ts.SetConfirmRemote(ctx, id, Confirmations{Clipboard: true, Files: true}); err != nil || !changed {
		t.Fatalf("update the reported flags: changed %t, error %v", changed, err)
	}
	at := time.Now().Add(-time.Minute).Truncate(time.Millisecond)
	policy, err := NewSetPeerPolicy(issuer, local.DeviceID(), ScopeClipboard, true, at)
	if err != nil {
		t.Fatalf("create policy: %v", err)
	}
	if changed, err := ts.ApplySetPeerPolicy(ctx, local.DeviceID(), id, policy); err != nil || !changed {
		t.Fatalf("apply the signed policy: changed %t, error %v", changed, err)
	}
	if changed, err := ts.SetRequireConfirmation(ctx, id, ScopeFiles, true); err != nil || !changed {
		t.Fatalf("update the local flags: changed %t, error %v", changed, err)
	}

	stored, err := ts.Get(ctx, id)
	if err != nil {
		t.Fatalf("get the peer: %v", err)
	}
	if !stored.Restricted {
		t.Fatal("a confirmation update removed the restriction")
	}
	if !stored.Confirm.Clipboard || !stored.Confirm.Files || !stored.ConfirmRemote.Clipboard || !stored.ConfirmRemote.Files {
		t.Fatalf("the confirmation updates were not kept: %+v", stored)
	}
}

// TestContactPersistsAcrossRestart checks that admitted contact and
// restriction state survive reopening the store.
func TestContactPersistsAcrossRestart(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	keys := fake.NewKeystore()
	t0 := time.UnixMilli(1_700_000_000_000)
	week := 7 * 24 * time.Hour

	ts, db := openTrustAt(t, dir, keys)
	peer := addContactPeer(t, ts, 91, model.RolePersonal, t0)
	first := t0.Add(week - time.Hour)
	got, err := ts.Admit(ctx, peer.DeviceID(), first, false)
	if err != nil {
		t.Fatalf("admit: %v", err)
	}
	if got.Restricted {
		t.Fatal("the peer was restricted below the threshold")
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close database: %v", err)
	}

	ts, db = openTrustAt(t, dir, keys)
	t.Cleanup(func() { _ = db.Close() })
	stored, err := ts.Get(ctx, peer.DeviceID())
	if err != nil {
		t.Fatalf("get peer after restart: %v", err)
	}
	if !stored.LastContactAt.Equal(first) {
		t.Fatalf("contact after restart = %v, want %v", stored.LastContactAt, first)
	}
	second := first.Add(2 * time.Hour)
	got, err = ts.Admit(ctx, peer.DeviceID(), second, false)
	if err != nil {
		t.Fatalf("admit after restart: %v", err)
	}
	if got.Restricted {
		t.Fatal("the restart lost the saved contact")
	}
	got, err = ts.Admit(ctx, peer.DeviceID(), second.Add(week), false)
	if err != nil {
		t.Fatalf("admit at the threshold after restart: %v", err)
	}
	if !got.Restricted {
		t.Fatal("the threshold did not apply after restart")
	}
}

// TestConcurrentAdmissions checks that concurrent handshakes serialize and
// persist one consistent restriction and contact state.
func TestConcurrentAdmissions(t *testing.T) {
	ctx := context.Background()
	ts := openTestStore(t)
	t0 := time.UnixMilli(1_700_000_000_000)
	peer := addContactPeer(t, ts, 92, model.RolePersonal, t0)
	at := t0.Add(7 * 24 * time.Hour)

	const workers = 8
	results := make(chan Peer, workers)
	errs := make(chan error, workers)
	for range workers {
		go func() {
			got, err := ts.Admit(ctx, peer.DeviceID(), at, false)
			if err != nil {
				errs <- err
				return
			}
			results <- got
		}()
	}
	for range workers {
		select {
		case err := <-errs:
			t.Fatalf("concurrent admit: %v", err)
		case got := <-results:
			if !got.Restricted {
				t.Fatal("a concurrent admission admitted the peer unrestricted")
			}
			if !got.LastContactAt.Equal(at) {
				t.Fatalf("concurrent contact = %v, want %v", got.LastContactAt, at)
			}
		}
	}
	stored, err := ts.Get(ctx, peer.DeviceID())
	if err != nil {
		t.Fatalf("get peer: %v", err)
	}
	if !stored.Restricted || !stored.LastContactAt.Equal(at) {
		t.Fatalf("stored peer = %+v, want restricted at %v", stored, at)
	}
}

// TestFriendsRestrictionRejected checks that a Friends record cannot carry the
// Personal inactivity restriction.
func TestFriendsRestrictionRejected(t *testing.T) {
	ctx := context.Background()
	ts := openTestStore(t)
	peer := testPeer(t, 81, model.RoleFriends)
	peer.Restricted = true
	if err := ts.Add(ctx, peer); !errors.Is(err, ErrInvalidPeer) {
		t.Fatalf("add restricted friend: got %v, want ErrInvalidPeer", err)
	}
}
