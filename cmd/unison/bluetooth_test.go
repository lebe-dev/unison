package main

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	"github.com/lebe-dev/unison/core/api"
	localv1 "github.com/lebe-dev/unison/proto/unison/local/v1"
)

// TestStatusBluetooth checks the Bluetooth state of the human readable status.
func TestStatusBluetooth(t *testing.T) {
	network, bus := newNetwork(t)
	device := newBluetoothDevice(t, network, bus, 300)
	device.start(t)

	code, stdout, stderr := runCommand(t, "", "--endpoint", device.endpoint, "status")
	if code != exitOK {
		t.Fatalf("status exited with %d, stderr %q", code, stderr)
	}
	if !strings.Contains(stdout, "bluetooth   off") {
		t.Errorf("the status does not report Bluetooth off:\n%s", stdout)
	}

	if code, _, stderr := runCommand(t, "", "--endpoint", device.endpoint, "settings", "bluetooth", "on"); code != exitOK {
		t.Fatalf("settings bluetooth on exited with %d, stderr %q", code, stderr)
	}

	code, stdout, stderr = runCommand(t, "", "--endpoint", device.endpoint, "status")
	if code != exitOK {
		t.Fatalf("status exited with %d, stderr %q", code, stderr)
	}
	if !strings.Contains(stdout, "bluetooth   on") {
		t.Errorf("the status does not report Bluetooth on:\n%s", stdout)
	}
}

// TestStatusBluetoothJSON checks the Bluetooth state of the machine readable
// status.
func TestStatusBluetoothJSON(t *testing.T) {
	network, bus := newNetwork(t)
	device := newBluetoothDevice(t, network, bus, 310)
	device.start(t)

	if code, _, stderr := runCommand(t, "", "--endpoint", device.endpoint, "settings", "bluetooth", "on"); code != exitOK {
		t.Fatalf("settings bluetooth on exited with %d, stderr %q", code, stderr)
	}
	code, stdout, stderr := runCommand(t, "", "--endpoint", device.endpoint, "--json", "status")
	if code != exitOK {
		t.Fatalf("status exited with %d, stderr %q", code, stderr)
	}

	var status localv1.GetStatusResponse
	if err := protojson.Unmarshal([]byte(stdout), &status); err != nil {
		t.Fatalf("decode the status %q: %v", stdout, err)
	}
	state := status.GetBluetooth()
	if !state.GetSupported() || !state.GetEnabled() || !state.GetPreferText() {
		t.Errorf("Bluetooth state is %v", state)
	}
	if state.GetPermission() != localv1.BluetoothPermission_BLUETOOTH_PERMISSION_GRANTED {
		t.Errorf("permission is %s", state.GetPermission())
	}
	if state.GetAdapter() != localv1.BluetoothAdapter_BLUETOOTH_ADAPTER_ON {
		t.Errorf("adapter is %s", state.GetAdapter())
	}
}

// TestStatusBluetoothUnsupported checks the state of a device without a radio.
func TestStatusBluetoothUnsupported(t *testing.T) {
	network, bus := newNetwork(t)
	device := newDevice(t, network, bus, 315, api.Options{})
	device.start(t)

	code, stdout, stderr := runCommand(t, "", "--endpoint", device.endpoint, "status")
	if code != exitOK {
		t.Fatalf("status exited with %d, stderr %q", code, stderr)
	}
	if !strings.Contains(stdout, "bluetooth   not supported") {
		t.Errorf("the status does not report Bluetooth as unsupported:\n%s", stdout)
	}
}

// TestSettingsBluetooth checks the Bluetooth keys of the settings.
func TestSettingsBluetooth(t *testing.T) {
	network, bus := newNetwork(t)
	device := newBluetoothDevice(t, network, bus, 320)
	device.start(t)

	code, stdout, stderr := runCommand(t, "", "--endpoint", device.endpoint, "settings", "bluetooth")
	if code != exitOK {
		t.Fatalf("settings bluetooth exited with %d, stderr %q", code, stderr)
	}
	if !strings.Contains(stdout, "bluetooth is off") {
		t.Errorf("the settings do not report Bluetooth off:\n%s", stdout)
	}

	code, stdout, stderr = runCommand(t, "", "--endpoint", device.endpoint, "settings", "bluetooth", "on")
	if code != exitOK {
		t.Fatalf("settings bluetooth on exited with %d, stderr %q", code, stderr)
	}
	if !strings.Contains(stdout, "bluetooth is on") {
		t.Errorf("the command does not report Bluetooth on:\n%s", stdout)
	}

	code, stdout, stderr = runCommand(t, "", "--endpoint", device.endpoint, "settings", "bluetooth", "prefer-text", "off")
	if code != exitOK {
		t.Fatalf("settings bluetooth prefer-text exited with %d, stderr %q", code, stderr)
	}
	if !strings.Contains(stdout, "text over relay") {
		t.Errorf("the command does not report the text preference:\n%s", stdout)
	}

	code, stdout, stderr = runCommand(t, "", "--endpoint", device.endpoint, "settings", "bluetooth", "limit", "32k")
	if code != exitOK {
		t.Fatalf("settings bluetooth limit exited with %d, stderr %q", code, stderr)
	}
	if !strings.Contains(stdout, "bluetooth limit is 32.0 KiB") {
		t.Errorf("the command does not report the limit:\n%s", stdout)
	}

	code, stdout, stderr = runCommand(t, "", "--endpoint", device.endpoint, "settings")
	if code != exitOK {
		t.Fatalf("settings exited with %d, stderr %q", code, stderr)
	}
	for _, want := range []string{"bluetooth   on", "bluetooth text relay", "bluetooth limit 32.0 KiB"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("the settings do not report %q:\n%s", want, stdout)
		}
	}

	code, stdout, stderr = runCommand(t, "", "--endpoint", device.endpoint, "--json", "settings")
	if code != exitOK {
		t.Fatalf("settings exited with %d, stderr %q", code, stderr)
	}
	var response localv1.GetSettingsResponse
	if err := protojson.Unmarshal([]byte(stdout), &response); err != nil {
		t.Fatalf("decode the settings %q: %v", stdout, err)
	}
	settings := response.GetSettings()
	if !settings.GetBluetoothEnabled() {
		t.Error("the settings do not report Bluetooth on")
	}
	if settings.GetBluetoothPreferText() {
		t.Error("the settings do not report the text preference")
	}
	if settings.GetBluetoothMaxSizeBytes() != 32<<10 {
		t.Errorf("Bluetooth limit is %d, want %d", settings.GetBluetoothMaxSizeBytes(), int64(32<<10))
	}

	if code, _, _ := runCommand(t, "", "--endpoint", device.endpoint, "settings", "bluetooth", "limit", "0"); code == exitOK {
		t.Error("a zero limit is accepted")
	}
}

// TestSettingsBluetoothJSON checks the Bluetooth state of the machine readable
// settings command.
func TestSettingsBluetoothJSON(t *testing.T) {
	network, bus := newNetwork(t)
	device := newBluetoothDevice(t, network, bus, 330)
	device.start(t)

	if code, _, stderr := runCommand(t, "", "--endpoint", device.endpoint, "settings", "bluetooth", "on"); code != exitOK {
		t.Fatalf("settings bluetooth on exited with %d, stderr %q", code, stderr)
	}
	code, stdout, stderr := runCommand(t, "", "--endpoint", device.endpoint, "--json", "settings", "bluetooth")
	if code != exitOK {
		t.Fatalf("settings bluetooth exited with %d, stderr %q", code, stderr)
	}
	var state localv1.BluetoothState
	if err := protojson.Unmarshal([]byte(stdout), &state); err != nil {
		t.Fatalf("decode the Bluetooth state %q: %v", stdout, err)
	}
	if !state.GetEnabled() || !state.GetSupported() {
		t.Errorf("Bluetooth state is %v", &state)
	}
}
