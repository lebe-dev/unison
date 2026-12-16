package api_test

import (
	"context"
	"testing"

	"connectrpc.com/connect"

	"github.com/lebe-dev/unison/core/api"
	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/ports/fake"
	"github.com/lebe-dev/unison/core/transport/vnet"
	"github.com/lebe-dev/unison/core/trust"
	localv1 "github.com/lebe-dev/unison/proto/unison/local/v1"
	"github.com/lebe-dev/unison/proto/unison/local/v1/localv1connect"
)

// TestSetDeviceAutomaticClipboardUpdate checks the enabled default, changing
// the preference of an offline recipient, its persistence after a restart and
// that it stays local to the sender.
func TestSetDeviceAutomaticClipboardUpdate(t *testing.T) {
	network := vnet.NewNetwork()
	bus := fake.NewBus()
	dir := t.TempDir()
	keys := fake.NewKeystore()

	one := newNodeIn(t, network, bus, 5500, dir, keys)
	two := newNode(t, network, bus, 5510)
	one.start(t)
	two.start(t)
	one.pair(t, two)
	two.pair(t, one)
	waitPeerOnline(t, one, two.DeviceID())

	offline := offlinePeer(t, 11)
	if err := one.AddPeer(t.Context(), offline); err != nil {
		t.Fatalf("add the offline peer: %v", err)
	}

	client := newClient(t, one.Node, api.Options{DeviceName: one.name})
	ctx := callTimeout(t)
	devices := listDevicesByID(ctx, t, client)
	if len(devices) != 2 {
		t.Fatalf("the list has %d devices, want two", len(devices))
	}
	if !devices[offline.DeviceID().String()].GetAutomaticClipboardUpdateEnabled() {
		t.Fatal("automatic updates are disabled for a new peer")
	}
	if !devices[two.DeviceID().String()].GetAutomaticClipboardUpdateEnabled() {
		t.Fatal("automatic updates are disabled for a paired peer")
	}

	if _, err := client.SetDeviceAutomaticClipboardUpdate(ctx, connect.NewRequest(&localv1.SetDeviceAutomaticClipboardUpdateRequest{
		DeviceId: offline.DeviceID().String(),
		Enabled:  false,
	})); err != nil {
		t.Fatalf("disable automatic updates for the offline peer: %v", err)
	}
	if _, err := client.SetDeviceAutomaticClipboardUpdate(ctx, connect.NewRequest(&localv1.SetDeviceAutomaticClipboardUpdateRequest{
		DeviceId: offline.DeviceID().String(),
		Enabled:  false,
	})); err != nil {
		t.Fatalf("repeat the update for the offline peer: %v", err)
	}

	devices = listDevicesByID(ctx, t, client)
	if devices[offline.DeviceID().String()].GetAutomaticClipboardUpdateEnabled() {
		t.Fatal("automatic updates are still enabled for the offline peer")
	}
	if !devices[two.DeviceID().String()].GetAutomaticClipboardUpdateEnabled() {
		t.Fatal("the preference changed for another peer")
	}
	stored, err := one.Trust().Get(ctx, offline.DeviceID())
	if err != nil {
		t.Fatalf("read the offline peer: %v", err)
	}
	if !stored.ClipboardAutoApplyDisabled {
		t.Fatal("the disabled preference is not stored")
	}
	remote, err := two.Trust().Get(ctx, one.DeviceID())
	if err != nil {
		t.Fatalf("read the sender at the peer: %v", err)
	}
	if remote.ClipboardAutoApplyDisabled {
		t.Fatal("the preference traveled to the peer")
	}

	stopNode(t, one)
	restarted := newNodeIn(t, network, bus, 5520, dir, keys)
	restarted.start(t)
	client = newClient(t, restarted.Node, api.Options{DeviceName: restarted.name})
	devices = listDevicesByID(ctx, t, client)
	if devices[offline.DeviceID().String()].GetAutomaticClipboardUpdateEnabled() {
		t.Fatal("the preference did not survive the restart")
	}
	if !devices[two.DeviceID().String()].GetAutomaticClipboardUpdateEnabled() {
		t.Fatal("another peer lost automatic updates after the restart")
	}

	if _, err := client.SetDeviceAutomaticClipboardUpdate(ctx, connect.NewRequest(&localv1.SetDeviceAutomaticClipboardUpdateRequest{
		DeviceId: offline.DeviceID().String(),
		Enabled:  true,
	})); err != nil {
		t.Fatalf("enable automatic updates for the offline peer: %v", err)
	}
	devices = listDevicesByID(ctx, t, client)
	if !devices[offline.DeviceID().String()].GetAutomaticClipboardUpdateEnabled() {
		t.Fatal("automatic updates are still disabled after re-enabling")
	}
}

// TestSetDeviceAutomaticClipboardUpdateInvalid checks the refused recipients.
func TestSetDeviceAutomaticClipboardUpdateInvalid(t *testing.T) {
	n := newNode(t, vnet.NewNetwork(), fake.NewBus(), 5530)
	n.start(t)

	personal := offlinePeer(t, 12)
	friends := offlinePeer(t, 13)
	friends.Role = model.RoleFriends
	revoked := offlinePeer(t, 14)
	for _, peer := range []trust.Peer{personal, friends, revoked} {
		if err := n.AddPeer(t.Context(), peer); err != nil {
			t.Fatalf("add the peer: %v", err)
		}
	}
	if err := n.Trust().MarkRevoked(t.Context(), revoked.DeviceID()); err != nil {
		t.Fatalf("revoke the peer: %v", err)
	}

	client := newClient(t, n.Node, api.Options{DeviceName: n.name})
	ctx := callTimeout(t)
	cases := []struct {
		name string
		id   string
		code connect.Code
	}{
		{"empty id", "", connect.CodeInvalidArgument},
		{"malformed id", "not-a-device", connect.CodeInvalidArgument},
		{"self", n.DeviceID().String(), connect.CodeInvalidArgument},
		{"unknown", model.DeviceID{9}.String(), connect.CodeNotFound},
		{"friends", friends.DeviceID().String(), connect.CodeInvalidArgument},
		{"revoked", revoked.DeviceID().String(), connect.CodePermissionDenied},
	}
	for _, tc := range cases {
		_, err := client.SetDeviceAutomaticClipboardUpdate(ctx, connect.NewRequest(&localv1.SetDeviceAutomaticClipboardUpdateRequest{
			DeviceId: tc.id,
			Enabled:  false,
		}))
		requireCode(t, err, tc.code)
	}

	stored, err := n.Trust().Get(ctx, personal.DeviceID())
	if err != nil {
		t.Fatalf("read the personal peer: %v", err)
	}
	if stored.ClipboardAutoApplyDisabled {
		t.Fatal("a refused request changed the stored preference")
	}
}

// TestSetDeviceAutomaticClipboardUpdateNotRunning checks that the call needs a
// started node.
func TestSetDeviceAutomaticClipboardUpdateNotRunning(t *testing.T) {
	n := newNode(t, vnet.NewNetwork(), fake.NewBus(), 5540)
	client := newClient(t, n.Node, api.Options{DeviceName: n.name})
	_, err := client.SetDeviceAutomaticClipboardUpdate(callTimeout(t), connect.NewRequest(&localv1.SetDeviceAutomaticClipboardUpdateRequest{
		DeviceId: offlinePeer(t, 15).DeviceID().String(),
	}))
	requireCode(t, err, connect.CodeFailedPrecondition)
}

// listDevicesByID returns the listed devices keyed by their device ID.
func listDevicesByID(ctx context.Context, t *testing.T, client localv1connect.UnisonServiceClient) map[string]*localv1.Device {
	t.Helper()

	response, err := client.ListDevices(ctx, connect.NewRequest(&localv1.ListDevicesRequest{}))
	if err != nil {
		t.Fatalf("list the devices: %v", err)
	}
	devices := make(map[string]*localv1.Device, len(response.Msg.GetDevices()))
	for _, device := range response.Msg.GetDevices() {
		devices[device.GetDeviceId()] = device
	}
	return devices
}
