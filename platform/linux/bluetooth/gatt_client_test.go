//go:build !windows

package bluetooth

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	corebt "github.com/lebe-dev/unison/core/bluetooth"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/internal/platformbluetooth"
)

// storedToken remembers a device without a running scan and returns its token.
func storedToken(central *Central, device *centralDevice, metadata []byte) string {
	return central.storeCandidate(device.path, metadata).token
}

func TestGATTClientReusesConnection(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	metadata := centralMetadata(t)
	device := bus.addDevice(centralDevicePath("A0:00:00:00:00:01"), metadata)
	device.setConnected(true)
	central := newCentralPair(t, bus)

	token := storedToken(central, device, metadata)
	peer, err := central.Connect(context.Background(), token)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if peer.Token() != token {
		t.Fatalf("peer token = %q", peer.Token())
	}
	if count := bus.callCount(bluezDevice + ".Connect"); count != 0 {
		t.Fatalf("Device1.Connect calls = %d, want 0", count)
	}
	if peer.path != device.path || peer.chars.service != device.service {
		t.Fatal("peer paths were not resolved")
	}
	for _, charUUID := range fakeCharacteristicUUIDs {
		want := device.chars[charUUID]
		got := peer.chars.metadata
		switch charUUID {
		case corebt.UplinkUUID:
			got = peer.chars.uplink
		case corebt.DownlinkUUID:
			got = peer.chars.downlink
		case corebt.ControlUUID:
			got = peer.chars.control
		}
		if got != want {
			t.Fatalf("characteristic %s path = %q, want %q", charUUID, got, want)
		}
	}
	if peer.Metadata().Flags != corebt.MetadataFlagMain {
		t.Fatalf("metadata flags = %d", peer.Metadata().Flags)
	}
	if len(peer.Metadata().MainTags) != 1 {
		t.Fatalf("main tags = %d", len(peer.Metadata().MainTags))
	}

	if err := peer.Disconnect(context.Background()); err != nil {
		t.Fatalf("disconnect: %v", err)
	}
	if count := bus.callCount(bluezDevice + ".Disconnect"); count != 1 {
		t.Fatalf("Device1.Disconnect calls = %d", count)
	}
	if _, err := central.Connect(context.Background(), token); !errors.Is(err, platformbluetooth.ErrCandidate) {
		t.Fatalf("token after disconnect = %v", err)
	}
}

func TestGATTClientConnectsNewDevice(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	metadata := centralMetadata(t)
	device := bus.addDevice(centralDevicePath("A1:00:00:00:00:01"), metadata)
	central := newCentralPair(t, bus)

	token := storedToken(central, device, metadata)
	peer, err := central.Connect(context.Background(), token)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	if count := bus.callCount(bluezDevice + ".Connect"); count != 1 {
		t.Fatalf("Device1.Connect calls = %d, want 1", count)
	}
	if !bytes.Equal(metadata, metadataOf(peer)) {
		t.Fatal("metadata does not match the peer record")
	}
}

// metadataOf returns the raw metadata of a peer.
func metadataOf(peer *Peer) []byte {
	raw, _ := corebt.EncodeMetadata(peer.Metadata())
	return raw
}

func TestGATTClientWaitsForServices(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	metadata := centralMetadata(t)
	device := bus.addDevice(centralDevicePath("A2:00:00:00:00:01"), metadata)
	device.setAutoResolve(false)
	central := newCentralPair(t, bus)

	token := storedToken(central, device, metadata)
	done := make(chan error, 1)
	go func() {
		_, err := central.Connect(context.Background(), token)
		done <- err
	}()
	pollCentral(t, func() bool { return bus.callCount(bluezDevice+".Connect") == 1 })
	device.setResolved(true)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("connect did not wait for the resolved services")
	}
}

// TestGATTClientDisconnectsAfterFailedSetup checks that a connection opened
// for a peer is closed again when the service or metadata cannot be read.
func TestGATTClientDisconnectsAfterFailedSetup(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	metadata := centralMetadata(t)
	device := bus.addDevice(centralDevicePath("A7:00:00:00:00:01"), metadata)
	device.dropCharacteristic(corebt.UplinkUUID)
	central := newCentralPair(t, bus)

	token := storedToken(central, device, metadata)
	if _, err := central.Connect(context.Background(), token); err == nil {
		t.Fatal("connect of a device without the service succeeded")
	}
	if device.isConnected() {
		t.Fatal("the failed connection stays open")
	}
	if count := bus.callCount(bluezDevice + ".Disconnect"); count != 1 {
		t.Fatalf("Device1.Disconnect calls = %d, want 1", count)
	}
}

func TestGATTClientConnectTimeout(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	metadata := centralMetadata(t)
	device := bus.addDevice(centralDevicePath("A3:00:00:00:00:01"), metadata)
	device.setAutoResolve(false)
	central := newCentralPair(t, bus)

	token := storedToken(central, device, metadata)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := central.Connect(ctx, token); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout error = %v", err)
	}
}

func TestGATTClientConnectFailures(t *testing.T) {
	cases := []struct {
		name   string
		reason string
		want   error
	}{
		{"does-not-exist", "org.bluez.Error.DoesNotExist", platformbluetooth.ErrCandidate},
		{"in-progress", "org.bluez.Error.InProgress", ports.ErrBluetoothBusy},
		{"not-ready", "org.bluez.Error.NotReady", ports.ErrBluetoothOff},
		{"not-authorized", "org.bluez.Error.NotAuthorized", ports.ErrBluetoothPermission},
		{"failed", "org.bluez.Error.Failed", corebt.ErrLinkLost},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			bus := newFakeCentral()
			bus.addAdapter("hci0", true)
			metadata := centralMetadata(t)
			device := bus.addDevice(centralDevicePath("A4:00:00:00:00:01"), metadata)
			bus.fail(bluezDevice+".Connect", testCase.reason)
			central := newCentralPair(t, bus)

			token := storedToken(central, device, metadata)
			_, err := central.Connect(context.Background(), token)
			if !errors.Is(err, testCase.want) {
				t.Fatalf("error = %v, want %v", err, testCase.want)
			}
		})
	}
}

func TestGATTClientRejectsBadService(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(device *centralDevice)
	}{
		{"missing-metadata", func(device *centralDevice) { device.dropCharacteristic(corebt.MetadataUUID) }},
		{"missing-uplink", func(device *centralDevice) { device.dropCharacteristic(corebt.UplinkUUID) }},
		{"missing-downlink", func(device *centralDevice) { device.dropCharacteristic(corebt.DownlinkUUID) }},
		{"missing-control", func(device *centralDevice) { device.dropCharacteristic(corebt.ControlUUID) }},
		{"foreign-service", func(device *centralDevice) { device.setServiceUUID("0000180d-0000-1000-8000-00805f9b34fb") }},
		{"invalid-metadata", func(device *centralDevice) {
			device.setMetadata([]byte{corebt.MetadataVersion, 0, 0})
		}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			bus := newFakeCentral()
			bus.addAdapter("hci0", true)
			metadata := centralMetadata(t)
			device := bus.addDevice(centralDevicePath("A5:00:00:00:00:01"), metadata)
			device.setConnected(true)
			testCase.mutate(device)
			central := newCentralPair(t, bus)

			token := storedToken(central, device, metadata)
			_, err := central.Connect(context.Background(), token)
			if !errors.Is(err, platformbluetooth.ErrCandidate) {
				t.Fatalf("error = %v, want a missing candidate", err)
			}
		})
	}
}

func TestGATTClientDeviceRemoved(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	metadata := centralMetadata(t)
	device := bus.addDevice(centralDevicePath("A6:00:00:00:00:01"), metadata)
	central := newCentralPair(t, bus)

	token := storedToken(central, device, metadata)
	device.remove()
	if _, err := central.Connect(context.Background(), token); !errors.Is(err, platformbluetooth.ErrCandidate) {
		t.Fatalf("removed device error = %v", err)
	}
}

func TestGATTClientConnectUnknownToken(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	central := newCentralPair(t, bus)

	if _, err := central.Connect(context.Background(), "peer-404"); !errors.Is(err, platformbluetooth.ErrCandidate) {
		t.Fatalf("unknown token error = %v", err)
	}
}

func TestGATTClientDisconnectIsLinkLost(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	metadata := centralMetadata(t)
	device := bus.addDevice(centralDevicePath("A7:00:00:00:00:01"), metadata)
	device.setAutoResolve(false)
	device.setConnected(true)
	device.setResolved(false)
	central := newCentralPair(t, bus)

	token := storedToken(central, device, metadata)
	done := make(chan error, 1)
	go func() {
		_, err := central.Connect(context.Background(), token)
		done <- err
	}()
	time.Sleep(30 * time.Millisecond)
	device.setConnected(false)
	select {
	case err := <-done:
		if !errors.Is(err, corebt.ErrLinkLost) {
			t.Fatalf("error = %v, want a lost link", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("connect did not report the disconnect")
	}
}

func TestGATTClientConnectDuringScan(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	metadata := centralMetadata(t)
	bus.addDevice(centralDevicePath("A8:00:00:00:00:01"), metadata)
	central := newCentralPair(t, bus)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	candidate := awaitCandidate(t, events)

	peer, err := central.Connect(context.Background(), candidate.ID)
	if err != nil {
		t.Fatalf("connect during scan: %v", err)
	}
	if peer.Token() != candidate.ID {
		t.Fatalf("peer token = %q", peer.Token())
	}
}

func TestGATTClientTokenAfterScanStop(t *testing.T) {
	bus := newFakeCentral()
	bus.addAdapter("hci0", true)
	bus.addDevice(centralDevicePath("A9:00:00:00:00:01"), centralMetadata(t))
	central := newCentralPair(t, bus)

	ctx, cancel := context.WithCancel(context.Background())
	events, err := central.Scan(ctx)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	candidate := awaitCandidate(t, events)
	cancel()
	awaitScanClosed(t, events)

	if _, err := central.Connect(context.Background(), candidate.ID); !errors.Is(err, platformbluetooth.ErrCandidate) {
		t.Fatalf("token after scan stop = %v", err)
	}
}
