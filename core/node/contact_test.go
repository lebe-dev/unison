package node

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/mldsa"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/lebe-dev/unison/core/identity"
	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/ports/fake"
	"github.com/lebe-dev/unison/core/session"
	"github.com/lebe-dev/unison/core/store"
	"github.com/lebe-dev/unison/core/trust"
)

// testContactIdentity returns an identity derived from seed.
func testContactIdentity(t *testing.T, seed byte) identity.PublicIdentity {
	t.Helper()
	edSeed := bytes.Repeat([]byte{seed}, ed25519.SeedSize)
	pqSeed := bytes.Repeat([]byte{seed, seed + 1}, mldsa.PrivateKeySize/2)
	id, err := identity.FromSeeds(edSeed, pqSeed)
	if err != nil {
		t.Fatalf("identity: %v", err)
	}
	return id.Public()
}

// TestStaleSessionContactCallbackIgnored checks that a checkpoint of a
// superseded generation or session does not change contact.
func TestStaleSessionContactCallbackIgnored(t *testing.T) {
	ctx := context.Background()
	migrations, err := trust.Migrations()
	if err != nil {
		t.Fatalf("load migrations: %v", err)
	}
	db, err := store.Open(ctx, store.Options{
		Dir:        t.TempDir(),
		Keystore:   fake.NewKeystore(),
		Migrations: migrations,
	})
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	trustStore, err := trust.Open(db)
	if err != nil {
		t.Fatalf("open trust store: %v", err)
	}

	t0 := time.UnixMilli(1_700_000_000_000)
	peer := trust.Peer{
		Public:        testContactIdentity(t, 101),
		Name:          "peer",
		Platform:      model.PlatformMacOS,
		Role:          model.RolePersonal,
		AddedAt:       t0,
		LastSeenAt:    t0,
		LastContactAt: t0,
	}
	if err := trustStore.Add(ctx, peer); err != nil {
		t.Fatalf("add peer: %v", err)
	}

	clock := fake.NewClock(t0)
	n := &Node{
		clock:     clock,
		trust:     trustStore,
		log:       slog.New(slog.DiscardHandler),
		peerLocks: make(map[model.DeviceID]*sync.Mutex),
	}
	current := &session.Session{}
	old := &session.Session{}
	l := &link{id: peer.DeviceID(), online: true, gen: 2, sess: current}

	if n.checkpointContact(l, old, 1) {
		t.Fatal("a checkpoint of a superseded generation was accepted")
	}
	if n.checkpointContact(l, old, 2) {
		t.Fatal("a checkpoint of a superseded session was accepted")
	}
	stored, err := trustStore.Get(ctx, peer.DeviceID())
	if err != nil {
		t.Fatalf("get peer: %v", err)
	}
	if !stored.LastContactAt.Equal(t0) {
		t.Fatalf("a stale callback changed contact to %v", stored.LastContactAt)
	}

	clock.Advance(2 * time.Hour)
	if !n.checkpointContact(l, current, 2) {
		t.Fatal("the current session checkpoint was rejected")
	}
	stored, err = trustStore.Get(ctx, peer.DeviceID())
	if err != nil {
		t.Fatalf("get peer after checkpoint: %v", err)
	}
	if !stored.LastContactAt.Equal(t0.Add(2 * time.Hour)) {
		t.Fatalf("contact = %v, want %v", stored.LastContactAt, t0.Add(2*time.Hour))
	}

	if current, continuous := l.admissionState(1); current || continuous {
		t.Fatal("a stale generation reported a continuous admission")
	}
	if current, continuous := l.admissionState(2); !current || !continuous {
		t.Fatalf("current online gen reported current %t continuous %t", current, continuous)
	}
}
