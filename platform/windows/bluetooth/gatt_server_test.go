//go:build !btspike

package bluetooth

import (
	"bytes"
	"testing"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
)

// TestGATTServerServiceTree pins the service UUID, the characteristic UUIDs
// and the GATT properties of the frozen schema.
func TestGATTServerServiceTree(t *testing.T) {
	_, fake := newServer(t, PeripheralConfig{Advertise: false})

	fake.mu.Lock()
	model := fake.model
	fake.mu.Unlock()

	if model.UUID != corebt.ServiceUUID {
		t.Fatalf("service uuid = %s, want %s", model.UUID, corebt.ServiceUUID)
	}
	want := []struct {
		kind       Characteristic
		uuid       [16]byte
		properties uint32
	}{
		{CharacteristicMetadata, corebt.MetadataUUID, propertyRead | propertyIndicate},
		{CharacteristicUplink, corebt.UplinkUUID, propertyWriteWithoutResp},
		{CharacteristicDownlink, corebt.DownlinkUUID, propertyNotify},
		{CharacteristicControl, corebt.ControlUUID, propertyWrite | propertyIndicate},
	}
	if len(model.Characteristics) != len(want) {
		t.Fatalf("characteristics = %d, want %d", len(model.Characteristics), len(want))
	}
	for index, entry := range want {
		spec := model.Characteristics[index]
		if spec.ID != entry.kind {
			t.Fatalf("characteristic %d id = %s, want %s", index, spec.ID, entry.kind)
		}
		if spec.UUID != entry.uuid {
			t.Fatalf("characteristic %s uuid = %s, want %s", spec.ID, spec.UUID, entry.uuid)
		}
		if spec.Properties != entry.properties {
			t.Fatalf("characteristic %s properties = %#x, want %#x", spec.ID, spec.Properties, entry.properties)
		}
	}
}

// TestGATTServerReadMetadata serves the current metadata record with the
// requested offset and length.
func TestGATTServerReadMetadata(t *testing.T) {
	metadata := []byte{1, 0, 0, 0}
	_, fake := newServer(t, PeripheralConfig{Metadata: metadata, Advertise: false})
	ref := testRef("device-read", 1)

	got, err := fake.raiseRead(ref, 0, 0)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(got, metadata) {
		t.Fatalf("read = %v, want %v", got, metadata)
	}

	got, err = fake.raiseRead(ref, 1, 2)
	if err != nil {
		t.Fatalf("offset read: %v", err)
	}
	if !bytes.Equal(got, metadata[1:3]) {
		t.Fatalf("offset read = %v, want %v", got, metadata[1:3])
	}

	if _, err := fake.raiseRead(ref, len(metadata)+1, 0); err == nil {
		t.Fatal("offset past the record was accepted")
	}
	if _, err := fake.raiseRead(ref, -1, 0); err == nil {
		t.Fatal("negative offset was accepted")
	}
}

// TestGATTServerWriteWithoutResponse accepts a write without answering it.
func TestGATTServerWriteWithoutResponse(t *testing.T) {
	peripheral, fake := newServer(t, PeripheralConfig{Advertise: false})
	ref := testRef("device-write", 1)

	outcome := fake.raiseWrite(ref, CharacteristicUplink, []byte("fragment"), 0, false)
	if outcome.status != writeAccepted {
		t.Fatalf("write status = %d, want accepted", outcome.status)
	}
	if outcome.respond {
		t.Fatal("a write without response would be answered")
	}

	link, err := peripheral.Accept(0)
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	write, err := link.Next(0)
	if err != nil {
		t.Fatalf("next: %v", err)
	}
	if !bytes.Equal(write.Value, []byte("fragment")) || write.Characteristic != CharacteristicUplink {
		t.Fatalf("write = %s %q", write.Characteristic, write.Value)
	}
}

// TestGATTServerWriteWithResponse accepts a control write and answers it.
func TestGATTServerWriteWithResponse(t *testing.T) {
	peripheral, fake := newServer(t, PeripheralConfig{Advertise: false})
	ref := testRef("device-control", 1)

	report, err := corebt.EncodeMTUReport(200)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	outcome := fake.raiseWrite(ref, CharacteristicControl, report, 0, true)
	if outcome.status != writeAccepted || !outcome.respond {
		t.Fatalf("write = %+v, want accepted and answered", outcome)
	}

	link, err := peripheral.Accept(0)
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	if got := link.MTU(); got != 200 {
		t.Fatalf("mtu = %d, want 200", got)
	}
	write, err := link.Next(0)
	if err != nil {
		t.Fatalf("next: %v", err)
	}
	if write.Characteristic != CharacteristicControl {
		t.Fatalf("characteristic = %s, want control", write.Characteristic)
	}
}

// TestGATTServerRejectsMalformedWrites rejects oversize, empty, offset and
// malformed control writes with a protocol error.
func TestGATTServerRejectsMalformedWrites(t *testing.T) {
	_, fake := newServer(t, PeripheralConfig{Advertise: false})
	ref := testRef("device-bad", 1)

	cases := []struct {
		name  string
		kind  Characteristic
		value []byte
		off   int
	}{
		{"empty", CharacteristicUplink, nil, 0},
		{"oversize", CharacteristicUplink, make([]byte, corebt.MaxMTU+1), 0},
		{"offset", CharacteristicUplink, []byte{1}, 1},
		{"wrong characteristic", CharacteristicMetadata, []byte{1}, 0},
		{"bad control", CharacteristicControl, []byte{0x05, 0, 20}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			outcome := fake.raiseWrite(ref, tc.kind, tc.value, tc.off, true)
			if outcome.status != writeRejected || !outcome.respond {
				t.Fatalf("write = %+v, want rejected and answered", outcome)
			}
		})
	}
}

// TestGATTServerMetadataUpdate applies a metadata record atomically and
// rejects a record above the frozen limit.
func TestGATTServerMetadataUpdate(t *testing.T) {
	first := []byte{1, 0, 0}
	second := []byte{1, 0, 1, 8, 1, 2, 3, 4, 5, 6, 7, 8}
	peripheral, fake := newServer(t, PeripheralConfig{Metadata: first, Advertise: false})
	ref := testRef("device-metadata", 1)

	if err := peripheral.SetMetadata(second); err != nil {
		t.Fatalf("set metadata: %v", err)
	}
	got, err := fake.raiseRead(ref, 0, 0)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if !bytes.Equal(got, second) {
		t.Fatalf("metadata = %v, want %v", got, second)
	}
	if err := peripheral.SetMetadata(make([]byte, corebt.MaxMetadataSize+1)); err == nil {
		t.Fatal("oversize metadata was accepted")
	}
}

// TestGATTServerMetadataAtomic checks that a concurrent update is never torn.
func TestGATTServerMetadataAtomic(t *testing.T) {
	maxMetadata := make([]byte, 200)
	for i := range maxMetadata {
		maxMetadata[i] = 'A'
	}
	peripheral, fake := newServer(t, PeripheralConfig{Metadata: maxMetadata, Advertise: false})
	ref := testRef("device-atomic", 1)

	next := make([]byte, 200)
	for i := range next {
		next[i] = 'B'
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 200 {
			if i%2 == 0 {
				_ = peripheral.SetMetadata(maxMetadata)
			} else {
				_ = peripheral.SetMetadata(next)
			}
		}
	}()
	for range 200 {
		value, err := fake.raiseRead(ref, 0, 0)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if !bytes.Equal(value, maxMetadata) && !bytes.Equal(value, next) {
			t.Fatal("read returned a torn metadata record")
		}
	}
	<-done
}
