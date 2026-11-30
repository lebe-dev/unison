package node

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/ports/fake"
	"github.com/lebe-dev/unison/core/transport/vnet"
	"github.com/lebe-dev/unison/internal/journal"
)

// forbiddenIdentifiers are sample hardware and protocol values that no log line
// or diagnostic export may carry.
var forbiddenIdentifiers = []string{
	"a4:c1:38:9f:12:6b",
	"peer-17",
	"6ba7b810-9dad-11d1-80b4-00c04fd430c8",
	"9f3a1c0b2d4e5f60",
	"0123456789abcdef",
	"0x0102030405",
	"c2VjcmV0IHRleHQgYnl0ZXMgaGVyZSBhbmQgbW9yZQ==",
	"9f3a1c0b2d4e5f60718293a4b5c6d7e8f90a1b2c3d4e5f60718293a4b5c6d7e8",
}

// TestBluetoothObservabilityJournal scans a journal written by a Bluetooth
// session for forbidden identifiers and checks the bounded counters.
func TestBluetoothObservabilityJournal(t *testing.T) {
	dir := t.TempDir()
	store, err := journal.Open(dir)
	if err != nil {
		t.Fatalf("open the journal: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.SetEnabled(true); err != nil {
		t.Fatalf("enable the journal: %v", err)
	}
	log := slog.New(store.Handler())

	network := vnet.NewNetwork()
	bus := fake.NewBus()
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })

	pair := bluetoothPair{
		radio: radio,
		a: newBluetoothNodeWith(t, network, bus, radio.Adapter(), 24600, func(cfg *Config) {
			cfg.Logger = log
		}),
		b: newBluetoothNodeWith(t, network, bus, radio.Adapter(), 24604, func(cfg *Config) {
			cfg.Logger = log
		}),
	}
	for _, n := range []*testNode{pair.a, pair.b} {
		n.start(t)
	}
	pair.a.pair(t, pair.b)
	pair.b.pair(t, pair.a)
	waitPath(t, pair.a, pair.b.DeviceID(), model.PathLAN)

	enableBluetooth(t, pair.a, pair.b)
	connectBluetoothText(t, pair)
	submitText(t, pair.a, "second text over bluetooth")
	waitClipboard(t, pair.b.clipboard, "second text over bluetooth")

	// A value that must be redacted even when a caller logs it directly.
	log.Debug("sample identifiers",
		"mac", forbiddenIdentifiers[0],
		"handle", forbiddenIdentifiers[1],
		"uuid", forbiddenIdentifiers[2],
		"tag", forbiddenIdentifiers[3],
		"locator", forbiddenIdentifiers[4],
		"payload", forbiddenIdentifiers[5],
		"base64", forbiddenIdentifiers[6],
		"fingerprint", forbiddenIdentifiers[7],
	)

	if err := pair.a.Stop(context.Background()); err != nil {
		t.Fatalf("stop the node: %v", err)
	}

	counters := pair.a.BluetoothMetrics()
	if counters.ScanBurstsStarted == 0 || counters.ScanBurstsFinished == 0 {
		t.Errorf("scan burst counters are %+v", counters)
	}
	if counters.ScanCandidates == 0 || counters.DialsStarted == 0 {
		t.Errorf("candidate counters are %+v", counters)
	}
	if counters.SessionsStarted == 0 || counters.SessionsStopped == 0 {
		t.Errorf("session counters are %+v", counters)
	}
	if counters.TextBytes == 0 {
		t.Errorf("text counters are %+v", counters)
	}
	transfers := uint64(0)
	for _, bucket := range counters.TextThroughputBuckets {
		transfers += bucket
	}
	if transfers == 0 {
		t.Errorf("no text throughput bucket was counted: %+v", counters)
	}

	content, err := os.ReadFile(journal.Path(dir))
	if err != nil {
		t.Fatalf("read the journal: %v", err)
	}
	text := strings.ToLower(string(content))
	for _, value := range forbiddenIdentifiers {
		if strings.Contains(text, strings.ToLower(value)) {
			t.Errorf("the journal carries the identifier %q", value)
		}
	}
	for _, placeholder := range []string{"[mac]", "[handle]", "[uuid]", "[bytes]"} {
		if !strings.Contains(text, placeholder) {
			t.Errorf("the journal lost the placeholder %q", placeholder)
		}
	}
	for _, message := range []string{
		"bluetooth discovery burst started",
		"bluetooth discovery burst ended",
		"bluetooth radio session started",
		"bluetooth radio session stopped",
		"bluetooth link opened",
	} {
		if !strings.Contains(text, message) {
			t.Errorf("the journal lost %q", message)
		}
	}
}

// TestBluetoothCounterShapesAreBounded checks the fixed shape of the snapshot
// that the journal writes.
func TestBluetoothCounterShapesAreBounded(t *testing.T) {
	attrs := bluetooth.Counters{}.LogAttrs()
	if got := len(attrs) / 2; got > 50 {
		t.Fatalf("the counter line carries %d keys", got)
	}
	for index := 0; index < len(attrs); index += 2 {
		key, ok := attrs[index].(string)
		if !ok {
			t.Fatalf("key %d is %T", index, attrs[index])
		}
		lower := strings.ToLower(key)
		for _, forbidden := range []string{
			"mac", "uuid", "address", "fingerprint", "locator", "hardware", "device",
		} {
			if strings.Contains(lower, forbidden) {
				t.Errorf("the counter key %q names %q", key, forbidden)
			}
		}
	}
}
