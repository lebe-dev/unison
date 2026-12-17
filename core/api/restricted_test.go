package api_test

import (
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/lebe-dev/unison/core/api"
	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/ports/fake"
	"github.com/lebe-dev/unison/core/transport/vnet"
	"github.com/lebe-dev/unison/core/trust"
	localv1 "github.com/lebe-dev/unison/proto/unison/local/v1"
)

// TestInactivityThresholdSettings checks the default threshold, validation,
// persistence across a restart and that changing it keeps existing
// restrictions.
func TestInactivityThresholdSettings(t *testing.T) {
	network := vnet.NewNetwork()
	bus := fake.NewBus()
	dir := t.TempDir()
	keys := fake.NewKeystore()

	one := newNodeIn(t, network, bus, 50000, dir, keys)
	one.start(t)
	client := newClient(t, one.Node, api.Options{DeviceName: one.name})
	ctx := callTimeout(t)

	settings, err := client.GetSettings(ctx, connect.NewRequest(&localv1.GetSettingsRequest{}))
	if err != nil {
		t.Fatalf("get the settings: %v", err)
	}
	if got := settings.Msg.GetSettings().GetInactivityThresholdDays(); got != 7 {
		t.Fatalf("default inactivity threshold = %d days, want 7", got)
	}

	peer := offlinePeer(t, 21)
	if err := one.AddPeer(ctx, peer); err != nil {
		t.Fatalf("add the peer: %v", err)
	}
	if _, err := one.Trust().Admit(ctx, peer.DeviceID(), one.clock.Now().Add(8*24*time.Hour), false); err != nil {
		t.Fatalf("restrict the peer: %v", err)
	}

	response, err := client.UpdateSettings(ctx, connect.NewRequest(&localv1.UpdateSettingsRequest{
		InactivityThresholdDays: ptr(int64(14)),
	}))
	if err != nil {
		t.Fatalf("update the threshold: %v", err)
	}
	if got := response.Msg.GetSettings().GetInactivityThresholdDays(); got != 14 {
		t.Fatalf("updated inactivity threshold = %d days, want 14", got)
	}
	record, err := one.Trust().Get(ctx, peer.DeviceID())
	if err != nil {
		t.Fatalf("read the restricted peer: %v", err)
	}
	if !record.Restricted {
		t.Fatal("changing the threshold removed the existing restriction")
	}

	for _, days := range []int64{0, -1, trust.MaxInactivityThresholdDays + 1} {
		_, err := client.UpdateSettings(ctx, connect.NewRequest(&localv1.UpdateSettingsRequest{
			InactivityThresholdDays: ptr(days),
		}))
		requireCode(t, err, connect.CodeInvalidArgument)
	}
	stored, err := client.GetSettings(ctx, connect.NewRequest(&localv1.GetSettingsRequest{}))
	if err != nil {
		t.Fatalf("get the settings after invalid updates: %v", err)
	}
	if got := stored.Msg.GetSettings().GetInactivityThresholdDays(); got != 14 {
		t.Fatalf("an invalid update changed the threshold to %d days", got)
	}

	stopNode(t, one)
	restarted := newNodeIn(t, network, bus, 50100, dir, keys)
	restarted.start(t)
	client = newClient(t, restarted.Node, api.Options{DeviceName: restarted.name})
	settings, err = client.GetSettings(ctx, connect.NewRequest(&localv1.GetSettingsRequest{}))
	if err != nil {
		t.Fatalf("get the settings after the restart: %v", err)
	}
	if got := settings.Msg.GetSettings().GetInactivityThresholdDays(); got != 14 {
		t.Fatalf("threshold after the restart = %d days, want 14", got)
	}
}

// TestRestoreDevice checks the restricted state of a device, the local restore
// action, its device update event and the refused inputs.
func TestRestoreDevice(t *testing.T) {
	network := vnet.NewNetwork()
	bus := fake.NewBus()
	one := newNode(t, network, bus, 50200)
	one.start(t)
	ctx := callTimeout(t)

	peer := offlinePeer(t, 22)
	if err := one.AddPeer(ctx, peer); err != nil {
		t.Fatalf("add the peer: %v", err)
	}
	if _, err := one.Trust().SetRequireConfirmation(ctx, peer.DeviceID(), trust.ScopeClipboard, true); err != nil {
		t.Fatalf("set the confirmation flag: %v", err)
	}
	if _, err := one.Trust().SetConfirmRemote(ctx, peer.DeviceID(), trust.Confirmations{Files: true}); err != nil {
		t.Fatalf("set the reported flags: %v", err)
	}
	if _, err := one.Trust().Admit(ctx, peer.DeviceID(), one.clock.Now().Add(8*24*time.Hour), false); err != nil {
		t.Fatalf("restrict the peer: %v", err)
	}

	client := newClient(t, one.Node, api.Options{DeviceName: one.name})
	devices := listDevicesByID(ctx, t, client)
	if !devices[peer.DeviceID().String()].GetRestricted() {
		t.Fatal("the restricted device is not reported as restricted")
	}

	events := watch(t, client)
	time.Sleep(50 * time.Millisecond)
	response, err := client.RestoreDevice(ctx, connect.NewRequest(&localv1.RestoreDeviceRequest{
		DeviceId: peer.DeviceID().String(),
	}))
	if err != nil {
		t.Fatalf("restore the device: %v", err)
	}
	device := response.Msg.GetDevice()
	if device.GetDeviceId() != peer.DeviceID().String() {
		t.Fatalf("the restored device is %q, want %q", device.GetDeviceId(), peer.DeviceID().String())
	}
	if device.GetRestricted() {
		t.Fatal("the response reports the device as restricted")
	}
	event := waitEvent(t, events, localv1.EventKind_EVENT_KIND_DEVICE_UPDATED)
	if event.GetDeviceId() != peer.DeviceID().String() {
		t.Fatalf("the device event names %q, want %q", event.GetDeviceId(), peer.DeviceID().String())
	}
	stored, err := one.Trust().Get(ctx, peer.DeviceID())
	if err != nil {
		t.Fatalf("read the restored peer: %v", err)
	}
	if stored.Restricted {
		t.Fatal("the stored peer is still restricted")
	}
	if !stored.Confirm.Clipboard || !stored.ConfirmRemote.Files {
		t.Fatalf("restoring changed the confirmation flags: %+v", stored)
	}
	devices = listDevicesByID(ctx, t, client)
	if devices[peer.DeviceID().String()].GetRestricted() {
		t.Fatal("the device list still reports the device as restricted")
	}

	for _, request := range []*localv1.RestoreDeviceRequest{
		{},
		{DeviceId: "no-hex"},
	} {
		_, err := client.RestoreDevice(ctx, connect.NewRequest(request))
		requireCode(t, err, connect.CodeInvalidArgument)
	}
	if _, err := client.RestoreDevice(ctx, connect.NewRequest(&localv1.RestoreDeviceRequest{
		DeviceId: one.DeviceID().String(),
	})); err == nil {
		t.Fatal("restoring the local device succeeded")
	} else {
		requireCode(t, err, connect.CodeInvalidArgument)
	}
	unknown := offlinePeer(t, 25)
	if _, err := client.RestoreDevice(ctx, connect.NewRequest(&localv1.RestoreDeviceRequest{
		DeviceId: unknown.DeviceID().String(),
	})); err == nil {
		t.Fatal("restoring an unknown device succeeded")
	} else {
		requireCode(t, err, connect.CodeNotFound)
	}

	friend := offlinePeer(t, 23)
	friend.Role = model.RoleFriends
	if err := one.AddPeer(ctx, friend); err != nil {
		t.Fatalf("add the friend: %v", err)
	}
	if _, err := client.RestoreDevice(ctx, connect.NewRequest(&localv1.RestoreDeviceRequest{
		DeviceId: friend.DeviceID().String(),
	})); err == nil {
		t.Fatal("restoring a Friends device succeeded")
	} else {
		requireCode(t, err, connect.CodeInvalidArgument)
	}

	revoked := offlinePeer(t, 24)
	if err := one.AddPeer(ctx, revoked); err != nil {
		t.Fatalf("add the revoked peer: %v", err)
	}
	if err := one.Trust().MarkRevoked(ctx, revoked.DeviceID()); err != nil {
		t.Fatalf("revoke the peer: %v", err)
	}
	if _, err := client.RestoreDevice(ctx, connect.NewRequest(&localv1.RestoreDeviceRequest{
		DeviceId: revoked.DeviceID().String(),
	})); err == nil {
		t.Fatal("restoring a revoked device succeeded")
	} else {
		requireCode(t, err, connect.CodePermissionDenied)
	}
}

// TestRestoreDeviceNotRunning checks that a stopped node refuses the restore.
func TestRestoreDeviceNotRunning(t *testing.T) {
	n := newNode(t, vnet.NewNetwork(), fake.NewBus(), 50300)
	client := newClient(t, n.Node, api.Options{DeviceName: n.name})
	_, err := client.RestoreDevice(callTimeout(t), connect.NewRequest(&localv1.RestoreDeviceRequest{
		DeviceId: model.DeviceID{1}.String(),
	}))
	requireCode(t, err, connect.CodeFailedPrecondition)
}
