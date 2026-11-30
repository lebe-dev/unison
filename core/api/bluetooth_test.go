package api_test

import (
	"testing"
	"time"

	"connectrpc.com/connect"

	"github.com/lebe-dev/unison/core/api"
	"github.com/lebe-dev/unison/core/ports"
	"github.com/lebe-dev/unison/core/ports/fake"
	"github.com/lebe-dev/unison/core/transport/vnet"
	localv1 "github.com/lebe-dev/unison/proto/unison/local/v1"
	"github.com/lebe-dev/unison/proto/unison/local/v1/localv1connect"
)

// waitBluetoothEvent waits until a Bluetooth state event matches want.
func waitBluetoothEvent(t *testing.T, items <-chan streamEvent, want func(*localv1.BluetoothState) bool) *localv1.Event {
	t.Helper()

	timeout := time.After(testTimeout)
	for {
		select {
		case item, ok := <-items:
			if !ok {
				t.Fatal("the event stream closed while waiting for a Bluetooth state")
			}
			if item.err != nil {
				t.Fatalf("the event stream failed: %v", item.err)
			}
			event := item.event
			if event.GetKind() == localv1.EventKind_EVENT_KIND_BLUETOOTH && want(event.GetBluetooth()) {
				return event
			}
		case <-timeout:
			t.Fatalf("no Bluetooth state event within %v", testTimeout)
		}
	}
}

// waitBluetoothSession waits until the node serves a radio session.
func waitBluetoothSession(t *testing.T, n *testNode) {
	t.Helper()

	deadline := time.Now().Add(testTimeout)
	for time.Now().Before(deadline) {
		if _, running := n.BluetoothState(); running {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("the Bluetooth radio did not start within %v", testTimeout)
}

// TestBluetoothStatus checks the Bluetooth state of the status and the
// Bluetooth settings of a device with a radio.
func TestBluetoothStatus(t *testing.T) {
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })
	n := newBluetoothNode(t, vnet.NewNetwork(), fake.NewBus(), 2600, radio.Adapter())
	n.start(t)
	client := newClient(t, n.Node, api.Options{DeviceName: "one"})
	ctx := callTimeout(t)

	status, err := client.GetStatus(ctx, connect.NewRequest(&localv1.GetStatusRequest{}))
	if err != nil {
		t.Fatalf("get status: %v", err)
	}
	state := status.Msg.GetBluetooth()
	if !state.GetSupported() {
		t.Error("the status does not report the radio")
	}
	if state.GetEnabled() {
		t.Error("Bluetooth is on by default")
	}
	if !state.GetPreferText() {
		t.Error("text does not prefer Bluetooth by default")
	}
	if state.GetPermission() != localv1.BluetoothPermission_BLUETOOTH_PERMISSION_GRANTED {
		t.Errorf("permission is %s", state.GetPermission())
	}
	if state.GetAdapter() != localv1.BluetoothAdapter_BLUETOOTH_ADAPTER_ON {
		t.Errorf("adapter is %s", state.GetAdapter())
	}

	settings, err := client.GetSettings(ctx, connect.NewRequest(&localv1.GetSettingsRequest{}))
	if err != nil {
		t.Fatalf("get settings: %v", err)
	}
	if settings.Msg.GetSettings().GetBluetoothEnabled() {
		t.Error("the settings report Bluetooth on")
	}
	if settings.Msg.GetSettings().GetBluetoothMaxSizeBytes() != 64<<10 {
		t.Errorf("Bluetooth limit is %d, want %d", settings.Msg.GetSettings().GetBluetoothMaxSizeBytes(), int64(64<<10))
	}
}

// TestUpdateBluetoothSettings checks that the Bluetooth keys of the settings
// are stored and that the policy reset returns the limit to its default.
func TestUpdateBluetoothSettings(t *testing.T) {
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })
	n := newBluetoothNode(t, vnet.NewNetwork(), fake.NewBus(), 2610, radio.Adapter())
	n.start(t)
	client := newClient(t, n.Node, api.Options{DeviceName: "one"})
	ctx := callTimeout(t)

	response, err := client.UpdateSettings(ctx, connect.NewRequest(&localv1.UpdateSettingsRequest{
		BluetoothEnabled:      ptr(true),
		BluetoothPreferText:   ptr(false),
		BluetoothMaxSizeBytes: ptr(int64(32 << 10)),
	}))
	if err != nil {
		t.Fatalf("update settings: %v", err)
	}
	settings := response.Msg.GetSettings()
	if !settings.GetBluetoothEnabled() {
		t.Error("the enabled flag is not reported")
	}
	if settings.GetBluetoothPreferText() {
		t.Error("the text preference is not reported")
	}
	if settings.GetBluetoothMaxSizeBytes() != 32<<10 {
		t.Errorf("Bluetooth limit is %d, want %d", settings.GetBluetoothMaxSizeBytes(), int64(32<<10))
	}

	// A later call changes one key only.
	partial, err := client.UpdateSettings(ctx, connect.NewRequest(&localv1.UpdateSettingsRequest{
		BluetoothMaxSizeBytes: ptr(int64(16 << 10)),
	}))
	if err != nil {
		t.Fatalf("update settings: %v", err)
	}
	if !partial.Msg.GetSettings().GetBluetoothEnabled() {
		t.Error("a partial update turned Bluetooth off")
	}
	if partial.Msg.GetSettings().GetBluetoothMaxSizeBytes() != 16<<10 {
		t.Errorf("Bluetooth limit is %d, want %d", partial.Msg.GetSettings().GetBluetoothMaxSizeBytes(), int64(16<<10))
	}

	// The limit is a policy key, so a reset returns it to its default.
	reset, err := client.UpdateSettings(ctx, connect.NewRequest(&localv1.UpdateSettingsRequest{
		ResetPolicy: true,
	}))
	if err != nil {
		t.Fatalf("reset the policy: %v", err)
	}
	if reset.Msg.GetSettings().GetBluetoothMaxSizeBytes() != 64<<10 {
		t.Errorf("Bluetooth limit after the reset is %d, want %d", reset.Msg.GetSettings().GetBluetoothMaxSizeBytes(), int64(64<<10))
	}

	if _, err := client.UpdateSettings(ctx, connect.NewRequest(&localv1.UpdateSettingsRequest{
		BluetoothMaxSizeBytes: ptr(int64(0)),
	})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Errorf("a zero limit is accepted: %v", err)
	}
}

// bluetoothEventWithin waits for a Bluetooth state event that matches want for
// a limited time.
func bluetoothEventWithin(events <-chan streamEvent, timeout time.Duration, want func(*localv1.BluetoothState) bool) (*localv1.Event, bool) {
	timer := time.After(timeout)
	for {
		select {
		case item, ok := <-events:
			if !ok || item.err != nil {
				return nil, false
			}
			if item.event.GetKind() == localv1.EventKind_EVENT_KIND_BLUETOOTH && want(item.event.GetBluetooth()) {
				return item.event, true
			}
		case <-timer:
			return nil, false
		}
	}
}

// waitBluetoothSetting changes a Bluetooth setting until the stream delivers
// the matching event. The stream subscribes on its own goroutine, so the first
// change of a test can happen before the subscription.
func waitBluetoothSetting(t *testing.T, client localv1connect.UnisonServiceClient, events <-chan streamEvent, set func(*localv1.UpdateSettingsRequest, bool), want func(*localv1.BluetoothState) bool) *localv1.Event {
	t.Helper()

	value := true
	for attempt := 0; attempt < 10; attempt++ {
		request := &localv1.UpdateSettingsRequest{}
		set(request, value)
		if _, err := client.UpdateSettings(t.Context(), connect.NewRequest(request)); err != nil {
			t.Fatalf("change a Bluetooth setting: %v", err)
		}
		if event, ok := bluetoothEventWithin(events, 500*time.Millisecond, want); ok {
			return event
		}
		value = !value
	}
	t.Fatal("no Bluetooth state event within 5s")
	return nil
}

// TestBluetoothStateEvents checks that a change of the path reaches the event
// stream without polling.
func TestBluetoothStateEvents(t *testing.T) {
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })
	adapter := radio.Adapter()
	n := newBluetoothNode(t, vnet.NewNetwork(), fake.NewBus(), 2620, adapter)
	n.start(t)
	client := newClient(t, n.Node, api.Options{DeviceName: "one"})
	events := watch(t, client)

	event := waitBluetoothSetting(t, client, events,
		func(request *localv1.UpdateSettingsRequest, value bool) { request.BluetoothEnabled = &value },
		func(state *localv1.BluetoothState) bool { return state.GetEnabled() },
	)
	if event.GetBluetooth().GetAdapter() != localv1.BluetoothAdapter_BLUETOOTH_ADAPTER_ON {
		t.Errorf("the enabled event reports the adapter %s", event.GetBluetooth().GetAdapter())
	}

	waitBluetoothSetting(t, client, events,
		func(request *localv1.UpdateSettingsRequest, value bool) { request.BluetoothPreferText = &value },
		func(state *localv1.BluetoothState) bool { return state.GetEnabled() && !state.GetPreferText() },
	)

	waitBluetoothSession(t, n)
	adapter.SetAdapter(false)
	waitBluetoothEvent(t, events, func(state *localv1.BluetoothState) bool {
		return state.GetAdapter() == localv1.BluetoothAdapter_BLUETOOTH_ADAPTER_OFF
	})
}

// TestBluetoothWithoutRadio checks that the settings keep the preference of a
// platform without a Bluetooth backend and the status says so.
func TestBluetoothWithoutRadio(t *testing.T) {
	n := newNode(t, vnet.NewNetwork(), fake.NewBus(), 2630)
	n.start(t)
	client := newClient(t, n.Node, api.Options{DeviceName: "one"})
	ctx := callTimeout(t)

	response, err := client.UpdateSettings(ctx, connect.NewRequest(&localv1.UpdateSettingsRequest{
		BluetoothEnabled: ptr(true),
	}))
	if err != nil {
		t.Fatalf("update settings: %v", err)
	}
	if !response.Msg.GetSettings().GetBluetoothEnabled() {
		t.Error("the preference of a platform without a radio is lost")
	}

	status, err := client.GetStatus(ctx, connect.NewRequest(&localv1.GetStatusRequest{}))
	if err != nil {
		t.Fatalf("get status: %v", err)
	}
	if status.Msg.GetBluetooth().GetSupported() {
		t.Error("the status reports Bluetooth support without a radio")
	}
	if !status.Msg.GetBluetooth().GetEnabled() {
		t.Error("the status does not report the stored preference")
	}
	if status.Msg.GetBluetooth().GetPermission() != localv1.BluetoothPermission_BLUETOOTH_PERMISSION_UNSPECIFIED {
		t.Errorf("permission without a radio is %s", status.Msg.GetBluetooth().GetPermission())
	}
}

// TestBluetoothPermission checks that the radio permission reaches the status.
func TestBluetoothPermission(t *testing.T) {
	radio := fake.NewRadio()
	t.Cleanup(func() { _ = radio.Close() })
	adapter := radio.Adapter()
	adapter.SetPermission(ports.PermissionDenied)
	n := newBluetoothNode(t, vnet.NewNetwork(), fake.NewBus(), 2640, adapter)
	n.start(t)
	client := newClient(t, n.Node, api.Options{DeviceName: "one"})
	ctx := callTimeout(t)

	status, err := client.GetStatus(ctx, connect.NewRequest(&localv1.GetStatusRequest{}))
	if err != nil {
		t.Fatalf("get status: %v", err)
	}
	if status.Msg.GetBluetooth().GetPermission() != localv1.BluetoothPermission_BLUETOOTH_PERMISSION_DENIED {
		t.Errorf("permission is %s", status.Msg.GetBluetooth().GetPermission())
	}
}
