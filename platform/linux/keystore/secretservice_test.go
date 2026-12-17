package keystore

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/lebe-dev/unison/core/ports"
)

// testService is the service of the test secrets.
const testService = "app.unison.test.keystore"

// newTestSecretService returns a backend on the fake keyring.
func newTestSecretService(t *testing.T, ring *fakeKeyring, timeout time.Duration) *secretService {
	t.Helper()
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	s, err := newSecretService(ring, timeout, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("newSecretService: %v", err)
	}
	return s
}

// TestSecretServiceRoundTrip stores, reads and deletes a secret.
func TestSecretServiceRoundTrip(t *testing.T) {
	ring := newFakeKeyring()
	s := newTestSecretService(t, ring, 0)
	ctx := context.Background()
	name := "identity/ed25519-seed"

	if err := s.store(ctx, testService, name, []byte("seed material")); err != nil {
		t.Fatalf("store: %v", err)
	}
	if got := string(ring.lastValue); got != "seed material" {
		t.Fatalf("stored secret is %q, want %q", got, "seed material")
	}
	secret, err := s.load(ctx, testService, name)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if string(secret) != "seed material" {
		t.Fatalf("loaded secret is %q, want %q", secret, "seed material")
	}
	if err := s.remove(ctx, testService, name); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := s.load(ctx, testService, name); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("load after delete = %v, want ErrNotFound", err)
	}
	if err := s.remove(ctx, testService, name); err != nil {
		t.Fatalf("delete of a missing secret: %v", err)
	}
}

// TestSecretServiceSingleSearchAnswer reads the items when the service answers
// SearchItems with the unlocked list only, as GNOME Keyring does.
func TestSecretServiceSingleSearchAnswer(t *testing.T) {
	ring := newFakeKeyring()
	ring.singleSearch = true
	s := newTestSecretService(t, ring, 0)

	if err := s.store(context.Background(), testService, "store.dek", []byte("key")); err != nil {
		t.Fatalf("store: %v", err)
	}
	secret, err := s.load(context.Background(), testService, "store.dek")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if string(secret) != "key" {
		t.Fatalf("secret = %q, want %q", secret, "key")
	}
}

// TestSecretServiceHidesSecretOnTheBus checks that the stored value is
// encrypted when the session uses the key exchange.
func TestSecretServiceHidesSecretOnTheBus(t *testing.T) {
	ring := newFakeKeyring()
	s := newTestSecretService(t, ring, 0)

	if err := s.store(context.Background(), testService, "store.dek", []byte("data key")); err != nil {
		t.Fatalf("store: %v", err)
	}
	if string(ring.lastRaw) == "data key" {
		t.Fatal("the secret crossed the bus in plain text")
	}
	if len(ring.key) != aesKeyLen {
		t.Fatalf("session key is %d bytes, want %d", len(ring.key), aesKeyLen)
	}
}

// TestSecretServicePlainFallback stores through a plain session when the
// service rejects the key exchange.
func TestSecretServicePlainFallback(t *testing.T) {
	ring := newFakeKeyring()
	ring.rejectDH = true
	var log bytes.Buffer
	s, err := newSecretService(ring, 5*time.Second, slog.New(slog.NewJSONHandler(&log, nil)))
	if err != nil {
		t.Fatalf("newSecretService: %v", err)
	}
	if !ring.plain {
		t.Fatal("the service got no plain session")
	}
	if err := s.store(context.Background(), testService, "store.dek", []byte("data key")); err != nil {
		t.Fatalf("store: %v", err)
	}
	secret, err := s.load(context.Background(), testService, "store.dek")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if string(secret) != "data key" {
		t.Fatalf("loaded secret is %q, want %q", secret, "data key")
	}
	if !strings.Contains(log.String(), "unencrypted") {
		t.Fatalf("log does not warn about the plain session: %s", log.String())
	}
}

// TestSecretServiceItemProperties checks the label and the attributes the item
// is created with.
func TestSecretServiceItemProperties(t *testing.T) {
	ring := newFakeKeyring()
	s := newTestSecretService(t, ring, 0)
	name := "identity/mldsa65-seed"

	if err := s.store(context.Background(), testService, name, []byte("seed")); err != nil {
		t.Fatalf("store: %v", err)
	}
	if got, want := stringProp(ring.lastProps, propLabel), "Unison "+name; got != want {
		t.Fatalf("label is %q, want %q", got, want)
	}
	attrs := attrsProp(ring.lastProps)
	want := map[string]string{attrApplication: applicationName, attrService: testService, attrAccount: name}
	for key, value := range want {
		if attrs[key] != value {
			t.Fatalf("attribute %q is %q, want %q", key, attrs[key], value)
		}
	}
}

// TestSecretServiceLoginCollection stores into the login collection when the
// default collection is missing.
func TestSecretServiceLoginCollection(t *testing.T) {
	ring := newFakeKeyring()
	ring.defaultAlias = ""
	s := newTestSecretService(t, ring, 0)

	if err := s.store(context.Background(), testService, "store.dek", []byte("key")); err != nil {
		t.Fatalf("store: %v", err)
	}
	if ring.lastCollection != ring.loginAlias {
		t.Fatalf("created the item in %q, want the login collection %q", ring.lastCollection, ring.loginAlias)
	}
}

// TestSecretServiceNoCollection reports a keyring without a collection.
func TestSecretServiceNoCollection(t *testing.T) {
	ring := newFakeKeyring()
	ring.defaultAlias = ""
	ring.loginAlias = ""

	if _, err := newSecretService(ring, 0, slog.New(slog.DiscardHandler)); !errors.Is(err, ErrKeyringUnavailable) {
		t.Fatalf("newSecretService = %v, want ErrKeyringUnavailable", err)
	}
}

// TestSecretServiceUnlocksCollection unlocks a locked collection through the
// prompt before storing.
func TestSecretServiceUnlocksCollection(t *testing.T) {
	ring := newFakeKeyring()
	ring.collectionLocked = true
	s := newTestSecretService(t, ring, 0)

	if err := s.store(context.Background(), testService, "store.dek", []byte("key")); err != nil {
		t.Fatalf("store: %v", err)
	}
	if ring.collectionLocked {
		t.Fatal("the collection is still locked")
	}
	if ring.created != 1 {
		t.Fatalf("created %d items, want 1", ring.created)
	}
}

// TestSecretServiceRefusesLockedCollection reports a dismissed prompt.
func TestSecretServiceRefusesLockedCollection(t *testing.T) {
	ring := newFakeKeyring()
	ring.collectionLocked = true
	ring.dismissPrompt = true
	s := newTestSecretService(t, ring, 0)

	err := s.store(context.Background(), testService, "store.dek", []byte("key"))
	if !errors.Is(err, ErrKeyringLocked) {
		t.Fatalf("store = %v, want ErrKeyringLocked", err)
	}
	if ring.created != 0 {
		t.Fatalf("created %d items, want none", ring.created)
	}
}

// TestSecretServicePromptTimeout reports a prompt nobody answers.
func TestSecretServicePromptTimeout(t *testing.T) {
	ring := newFakeKeyring()
	ring.collectionLocked = true
	ring.silentPrompt = true
	s := newTestSecretService(t, ring, 20*time.Millisecond)

	err := s.store(context.Background(), testService, "store.dek", []byte("key"))
	if !errors.Is(err, ErrKeyringLocked) {
		t.Fatalf("store = %v, want ErrKeyringLocked", err)
	}
}

// TestSecretServicePromptCallBlocks keeps the wait bounded when the call that
// shows the prompt does not return until the user answers it.
func TestSecretServicePromptCallBlocks(t *testing.T) {
	ring := newFakeKeyring()
	ring.collectionLocked = true
	ring.promptWait = make(chan struct{})
	t.Cleanup(func() { close(ring.promptWait) })
	s := newTestSecretService(t, ring, 20*time.Millisecond)

	started := time.Now()
	err := s.store(context.Background(), testService, "store.dek", []byte("key"))
	if !errors.Is(err, ErrKeyringLocked) {
		t.Fatalf("store = %v, want ErrKeyringLocked", err)
	}
	if waited := time.Since(started); waited > 2*time.Second {
		t.Fatalf("the wait took %s", waited)
	}
}

// TestSecretServiceUnlocksItem unlocks a locked item before reading it.
func TestSecretServiceUnlocksItem(t *testing.T) {
	ring := newFakeKeyring()
	ring.items[fakeItemOne] = &fakeItem{attrs: attributes(testService, "store.dek"), secret: []byte("key")}
	ring.itemLocked = true
	s := newTestSecretService(t, ring, 0)

	secret, err := s.load(context.Background(), testService, "store.dek")
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if string(secret) != "key" {
		t.Fatalf("loaded secret is %q, want %q", secret, "key")
	}
	if ring.itemLocked {
		t.Fatal("the item is still locked")
	}
}

// TestSecretServiceCanceledContext stops before touching the keyring.
func TestSecretServiceCanceledContext(t *testing.T) {
	ring := newFakeKeyring()
	s := newTestSecretService(t, ring, 0)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := s.load(ctx, testService, "store.dek"); !errors.Is(err, context.Canceled) {
		t.Fatalf("load = %v, want context.Canceled", err)
	}
	if err := s.store(ctx, testService, "store.dek", []byte("key")); !errors.Is(err, context.Canceled) {
		t.Fatalf("store = %v, want context.Canceled", err)
	}
	if ring.created != 0 {
		t.Fatalf("created %d items, want none", ring.created)
	}
}

// TestSecretServiceRejectsBadSessionAnswer reports a service that answers the
// key exchange with a value that is not a public key.
func TestSecretServiceRejectsBadSessionAnswer(t *testing.T) {
	ring := newFakeKeyring()
	ring.badPublicKey = true
	_, err := newSecretService(ring, 0, slog.New(slog.DiscardHandler))
	if err == nil || !strings.Contains(err.Error(), "public key") {
		t.Fatalf("newSecretService = %v, want an unexpected public key error", err)
	}
	if ring.created != 0 {
		t.Fatalf("created %d items, want none", ring.created)
	}
}

// TestSecretServicePlainSessionFailure reports a service that supports neither
// session algorithm.
func TestSecretServicePlainSessionFailure(t *testing.T) {
	ring := newFakeKeyring()
	ring.rejectDH = true
	ring.plainFail = true
	_, err := newSecretService(ring, 0, slog.New(slog.DiscardHandler))
	if err == nil || !strings.Contains(err.Error(), "open a session") {
		t.Fatalf("newSecretService = %v, want a session error", err)
	}
}

// TestSecretServiceRejectsNonBooleanLock checks the type of the Locked
// property read from the service.
func TestSecretServiceRejectsNonBooleanLock(t *testing.T) {
	ring := newFakeKeyring()
	ring.nonBoolLocked = true
	_, err := newSecretService(ring, 0, slog.New(slog.DiscardHandler))
	if !errors.Is(err, ErrKeyringUnavailable) || !strings.Contains(err.Error(), "not a boolean") {
		t.Fatalf("newSecretService = %v, want a lock state type error", err)
	}
}

// TestSecretServiceSealAndUnseal checks the session cipher and the malformed
// values rejected before decryption.
func TestSecretServiceSealAndUnseal(t *testing.T) {
	s := &secretService{key: bytes.Repeat([]byte{0x42}, aesKeyLen)}
	iv, sealed, err := s.seal([]byte("store key"))
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	if len(iv) != aes.BlockSize || len(sealed) != aes.BlockSize || bytes.Contains(sealed, []byte("store key")) {
		t.Fatalf("sealed value has iv %d bytes and %d bytes of ciphertext", len(iv), len(sealed))
	}
	opened, err := s.unseal(iv, sealed)
	if err != nil {
		t.Fatalf("unseal: %v", err)
	}
	if string(opened) != "store key" {
		t.Fatalf("unseal = %q, want %q", opened, "store key")
	}

	block, err := aes.NewCipher(s.key)
	if err != nil {
		t.Fatalf("aes: %v", err)
	}
	plain := pkcs7Pad([]byte("zero iv"), aes.BlockSize)
	zeroIV := make([]byte, aes.BlockSize)
	cipher.NewCBCEncrypter(block, zeroIV).CryptBlocks(plain, plain)
	opened, err = s.unseal(nil, plain)
	if err != nil || string(opened) != "zero iv" {
		t.Fatalf("unseal with the zero iv = %q, %v", opened, err)
	}

	badBlock := make([]byte, aes.BlockSize)
	copy(badBlock, "bad")
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(badBlock, badBlock)

	cases := []struct {
		name string
		iv   []byte
		data []byte
	}{
		{name: "empty", iv: iv, data: nil},
		{name: "partial block", iv: iv, data: []byte("short")},
		{name: "short iv", iv: []byte{1, 2, 3}, data: sealed},
		{name: "long iv", iv: make([]byte, aes.BlockSize+1), data: sealed},
		{name: "bad padding", iv: iv, data: badBlock},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := s.unseal(tc.iv, tc.data); err == nil {
				t.Fatal("unseal accepted a malformed value")
			}
		})
	}
}

// TestSearchAnswerValidation checks the shapes of the SearchItems reply.
func TestSearchAnswerValidation(t *testing.T) {
	one := []dbus.ObjectPath{fakeItemOne}
	two := []dbus.ObjectPath{fakeItemTwo}
	unlocked, locked, err := searchAnswer([]any{one})
	if err != nil || len(unlocked) != 1 || unlocked[0] != fakeItemOne || len(locked) != 0 {
		t.Fatalf("one list = %v, %v, %v", unlocked, locked, err)
	}
	unlocked, locked, err = searchAnswer([]any{one, two})
	if err != nil || len(unlocked) != 1 || len(locked) != 1 || locked[0] != fakeItemTwo {
		t.Fatalf("two lists = %v, %v, %v", unlocked, locked, err)
	}
	for _, body := range [][]any{nil, {one, two, one}, {"not paths"}} {
		if _, _, err := searchAnswer(body); err == nil {
			t.Fatalf("searchAnswer(%v) accepted a malformed reply", body)
		}
	}
}

// TestSecretServicePromptFormats checks the Completed signal of a prompt and
// that unrelated signals are skipped.
func TestSecretServicePromptFormats(t *testing.T) {
	for _, body := range [][]any{{}, {"yes"}} {
		ring := newFakeKeyring()
		ring.collectionLocked = true
		ring.promptBody = body
		s := newTestSecretService(t, ring, 0)
		err := s.store(context.Background(), testService, "store.dek", []byte("key"))
		if err == nil {
			t.Fatalf("store with prompt body %v succeeded", body)
		}
		if ring.created != 0 {
			t.Fatalf("created %d items with prompt body %v, want none", ring.created, body)
		}
	}

	ring := newFakeKeyring()
	ring.collectionLocked = true
	ring.promptNoise = true
	s := newTestSecretService(t, ring, 0)
	if err := s.store(context.Background(), testService, "store.dek", []byte("key")); err != nil {
		t.Fatalf("store after unrelated signals: %v", err)
	}
}

// TestSecretServicePromptCanceled stops the wait and dismisses the dialog when
// the context ends.
func TestSecretServicePromptCanceled(t *testing.T) {
	ring := newFakeKeyring()
	ring.collectionLocked = true
	ring.silentPrompt = true
	s := newTestSecretService(t, ring, time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	err := s.store(ctx, testService, "store.dek", []byte("key"))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("store = %v, want context.DeadlineExceeded", err)
	}
	deadline := time.Now().Add(time.Second)
	for ring.dismissCount() == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if ring.dismissCount() == 0 {
		t.Fatal("the canceled prompt was not dismissed")
	}
}

// TestSessionHidesDH checks that the shared key of the two sides matches.
func TestSessionHidesDH(t *testing.T) {
	clientPrivate, clientPublic, err := dhKeyPair()
	if err != nil {
		t.Fatalf("dhKeyPair: %v", err)
	}
	serverPrivate, serverPublic, err := dhKeyPair()
	if err != nil {
		t.Fatalf("dhKeyPair: %v", err)
	}
	clientKey := dhSharedKey(clientPrivate, serverPublic)
	serverKey := dhSharedKey(serverPrivate, clientPublic)
	if !bytes.Equal(clientKey, serverKey) {
		t.Fatal("the two sides computed different keys")
	}
	if len(clientKey) != aesKeyLen {
		t.Fatalf("key is %d bytes, want %d", len(clientKey), aesKeyLen)
	}
}

// TestDHSharedKey checks the key derivation of the session against a vector
// computed with HKDF-SHA256 without salt and info, as the specification says.
func TestDHSharedKey(t *testing.T) {
	secret := make([]byte, 128)
	for i := range secret {
		secret[i] = byte(i)
	}
	if got, want := hex.EncodeToString(dhKeyFromSecret(secret)), "d030a065c4f99245756b6fc30d00a294"; got != want {
		t.Fatalf("key = %s, want %s", got, want)
	}
	padded := make([]byte, 128)
	padded[127] = 1
	if got, want := hex.EncodeToString(dhKeyFromSecret(padded)), "e9dd7e345fdb5e13c15dc2f3d9b6294f"; got != want {
		t.Fatalf("key of a small secret = %s, want %s", got, want)
	}
}

// TestDHPrime checks the group of the key exchange.
func TestDHPrime(t *testing.T) {
	if got := dhPrime.BitLen(); got != 1024 {
		t.Fatalf("prime is %d bits, want 1024", got)
	}
}

// TestPKCS7 checks the padding of the session encryption.
func TestPKCS7(t *testing.T) {
	cases := [][]byte{nil, []byte("a"), bytes.Repeat([]byte("x"), 15), bytes.Repeat([]byte("x"), 16)}
	for _, data := range cases {
		padded := pkcs7Pad(data, 16)
		if len(padded)%16 != 0 {
			t.Fatalf("padded %d bytes to %d", len(data), len(padded))
		}
		got, err := pkcs7Unpad(padded, 16)
		if err != nil {
			t.Fatalf("pkcs7Unpad: %v", err)
		}
		if !bytes.Equal(got, data) {
			t.Fatalf("unpad returned %q, want %q", got, data)
		}
	}
	if _, err := pkcs7Unpad([]byte("short"), 16); err == nil {
		t.Fatal("pkcs7Unpad accepted a short block")
	}
	if _, err := pkcs7Unpad(bytes.Repeat([]byte{0}, 16), 16); err == nil {
		t.Fatal("pkcs7Unpad accepted an invalid padding")
	}
}
