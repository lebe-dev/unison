package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/lebe-dev/unison/core/api"
	"github.com/lebe-dev/unison/core/model"
	"github.com/lebe-dev/unison/core/trust"
	localv1 "github.com/lebe-dev/unison/proto/unison/local/v1"
	"github.com/lebe-dev/unison/proto/unison/local/v1/localv1connect"
)

// TestDevicesRestrictedAndRestore checks the restricted status in the device
// list and the local restore action with both output forms.
func TestDevicesRestrictedAndRestore(t *testing.T) {
	network, bus := newNetwork(t)
	device := newDevice(t, network, bus, 1700, api.Options{})
	other := newDevice(t, network, bus, 1710, api.Options{})
	device.start(t)
	other.start(t)
	device.pair(t, other)
	stopDevice(t, other)
	requireOffline(t, device, other.DeviceID())

	if _, err := device.Trust().Admit(t.Context(), other.DeviceID(), device.clock.Now().Add(8*24*time.Hour), false); err != nil {
		t.Fatalf("restrict the peer: %v", err)
	}

	code, stdout, stderr := runCommand(t, "", "--endpoint", device.endpoint, "devices")
	if code != exitOK {
		t.Fatalf("devices exited with %d, stderr %q", code, stderr)
	}
	if !strings.Contains(stdout, "RESTRICTED") {
		t.Errorf("the device list has no restricted column:\n%s", stdout)
	}
	row := deviceTableRow(t, stdout, other.name)
	if len(row) <= 5 || row[5] != "yes" {
		t.Errorf("the restricted column is %q, want yes:\n%s", row[5], stdout)
	}

	code, stdout, stderr = runCommand(t, "", "--endpoint", device.endpoint, "--json", "devices")
	if code != exitOK {
		t.Fatalf("devices --json exited with %d, stderr %q", code, stderr)
	}
	var list localv1.ListDevicesResponse
	if err := protojson.Unmarshal([]byte(stdout), &list); err != nil {
		t.Fatalf("decode the devices %q: %v", stdout, err)
	}
	if len(list.GetDevices()) != 1 || !list.GetDevices()[0].GetRestricted() {
		t.Fatalf("the JSON device list does not report the restriction:\n%s", stdout)
	}

	code, stdout, stderr = runCommand(t, "", "--endpoint", device.endpoint, "devices", "restore", other.name)
	if code != exitOK {
		t.Fatalf("devices restore exited with %d, stderr %q", code, stderr)
	}
	if !strings.Contains(stdout, "restored "+other.name) || !strings.Contains(stdout, fingerprintOf(other.DeviceID().String())) {
		t.Errorf("the command does not report the restored device:\n%s", stdout)
	}
	record, err := device.Trust().Get(t.Context(), other.DeviceID())
	if err != nil {
		t.Fatalf("read the restored peer: %v", err)
	}
	if record.Restricted {
		t.Fatal("the stored peer is still restricted")
	}

	code, stdout, stderr = runCommand(t, "", "--endpoint", device.endpoint, "devices")
	if code != exitOK {
		t.Fatalf("devices exited with %d, stderr %q", code, stderr)
	}
	row = deviceTableRow(t, stdout, other.name)
	if len(row) <= 5 || row[5] != "no" {
		t.Errorf("the restricted column is %q after the restore, want no:\n%s", row[5], stdout)
	}

	if _, err := device.Trust().Admit(t.Context(), other.DeviceID(), device.clock.Now().Add(8*24*time.Hour), false); err != nil {
		t.Fatalf("restrict the peer again: %v", err)
	}
	fingerprint := fingerprintOf(other.DeviceID().String())
	prefix := strings.SplitN(fingerprint, "-", 2)[0]
	code, stdout, stderr = runCommand(t, "", "--endpoint", device.endpoint, "--json", "devices", "restore", prefix)
	if code != exitOK {
		t.Fatalf("devices restore --json exited with %d, stderr %q", code, stderr)
	}
	var response localv1.RestoreDeviceResponse
	if err := protojson.Unmarshal([]byte(stdout), &response); err != nil {
		t.Fatalf("decode the restore answer %q: %v", stdout, err)
	}
	restored := response.GetDevice()
	if restored.GetDeviceId() != other.DeviceID().String() {
		t.Errorf("the restored device is %q, want %q", restored.GetDeviceId(), other.DeviceID().String())
	}
	if restored.GetRestricted() {
		t.Errorf("the JSON answer reports a restricted device:\n%s", stdout)
	}
}

// TestDevicesRestoreFailure checks the refused restore requests.
func TestDevicesRestoreFailure(t *testing.T) {
	network, bus := newNetwork(t)
	device := newDevice(t, network, bus, 1720, api.Options{})
	friend := newDevice(t, network, bus, 1730, api.Options{})
	device.start(t)
	friend.start(t)
	if err := device.AddPeer(t.Context(), trust.Peer{
		Public:   friend.Identity().Public(),
		Name:     friend.name,
		Platform: model.PlatformMacOS,
		Role:     model.RoleFriends,
	}); err != nil {
		t.Fatalf("add the Friends device: %v", err)
	}

	cases := []struct {
		name string
		args []string
		want string
	}{
		{"friends", []string{"devices", "restore", friend.name}, "personal"},
		{"self", []string{"devices", "restore", "self"}, "not self"},
		{"unknown", []string{"devices", "restore", "no such device"}, "no device matches"},
		{"missing", []string{"devices", "restore"}, "needs one device"},
		{"extra", []string{"devices", "restore", "one", "two"}, "needs one device"},
	}
	for _, test := range cases {
		code, stdout, stderr := runCommand(t, "", append([]string{"--endpoint", device.endpoint}, test.args...)...)
		if code != exitFailure {
			t.Errorf("%s: %v exited with %d, want %d", test.name, test.args, code, exitFailure)
			continue
		}
		if !strings.Contains(stderr, test.want) {
			t.Errorf("%s: the error does not report %q:\n%s", test.name, test.want, stderr)
		}
		if strings.Contains(stdout, "restored") {
			t.Errorf("%s: the command reports a restored device:\n%s", test.name, stdout)
		}
	}
	record, err := device.Trust().Get(t.Context(), friend.DeviceID())
	if err != nil {
		t.Fatalf("read the Friends device: %v", err)
	}
	if record.Role != model.RoleFriends {
		t.Errorf("the Friends device role changed to %s", record.Role)
	}
}

// restoreFailClient lists a restricted device and refuses the restore call.
type restoreFailClient struct {
	localv1connect.UnisonServiceClient
	devices []*localv1.Device
	err     error
}

// ListDevices returns the configured devices.
func (c *restoreFailClient) ListDevices(context.Context, *connect.Request[localv1.ListDevicesRequest]) (*connect.Response[localv1.ListDevicesResponse], error) {
	return connect.NewResponse(&localv1.ListDevicesResponse{Devices: c.devices}), nil
}

// RestoreDevice reports the configured daemon failure.
func (c *restoreFailClient) RestoreDevice(context.Context, *connect.Request[localv1.RestoreDeviceRequest]) (*connect.Response[localv1.RestoreDeviceResponse], error) {
	return nil, c.err
}

// TestDevicesRestoreDaemonFailure checks that a failed daemon call does not
// report the device as restored or clear its restricted state.
func TestDevicesRestoreDaemonFailure(t *testing.T) {
	peer := &localv1.Device{
		DeviceId:   model.DeviceID{1}.String(),
		Name:       "phone",
		Role:       localv1.Role_ROLE_PERSONAL,
		Restricted: true,
	}
	client := &restoreFailClient{
		devices: []*localv1.Device{peer},
		err:     connect.NewError(connect.CodeFailedPrecondition, errors.New("the daemon is busy")),
	}
	var stdout, stderr safeBuffer
	a := &app{stdout: &stdout, stderr: &stderr, apiClient: client}
	code := a.run(context.Background(), []string{"devices", "restore", "phone"})
	if code != exitFailure {
		t.Fatalf("devices restore exited with %d, want %d, stdout %q stderr %q", code, exitFailure, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "restore the device") {
		t.Errorf("the error does not name the failed restore:\n%s", stderr.String())
	}
	if stdout.String() != "" {
		t.Errorf("the failed restore wrote to stdout: %q", stdout.String())
	}
	if !peer.GetRestricted() {
		t.Fatal("the failed restore changed the restricted state")
	}
}
