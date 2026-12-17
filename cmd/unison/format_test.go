package main

import (
	"strings"
	"testing"
	"time"

	localv1 "github.com/lebe-dev/unison/proto/unison/local/v1"
)

func TestDeviceState(t *testing.T) {
	tests := map[string]struct {
		device *localv1.Device
		want   string
	}{
		"offline":     {device: &localv1.Device{}, want: "offline"},
		"unreachable": {device: &localv1.Device{Unreachable: true}, want: "unreachable"},
		"online":      {device: &localv1.Device{Online: true, Unreachable: true}, want: "online"},
		"revoked":     {device: &localv1.Device{Revoked: true, Unreachable: true}, want: "revoked"},
		"lan":         {device: &localv1.Device{Online: true, Path: localv1.Path_PATH_LAN}, want: "online lan"},
		"relay":       {device: &localv1.Device{Online: true, Path: localv1.Path_PATH_RELAY}, want: "online relay"},
		"bluetooth":   {device: &localv1.Device{Online: true, Path: localv1.Path_PATH_BLUETOOTH}, want: "online bluetooth"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if got := deviceState(test.device); got != test.want {
				t.Fatalf("deviceState = %q, want %q", got, test.want)
			}
		})
	}
}

func TestPauseStateText(t *testing.T) {
	until := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	tests := map[string]struct {
		pause *localv1.Pause
		want  string
	}{
		"off":   {pause: &localv1.Pause{}, want: "off"},
		"on":    {pause: &localv1.Pause{Paused: true, Indefinite: true}, want: "on"},
		"until": {pause: &localv1.Pause{Paused: true, UntilUnixMs: until.UnixMilli()}, want: "until " + formatTime(until.UnixMilli())},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if got := pauseStateText(test.pause); got != test.want {
				t.Fatalf("pauseStateText = %q, want %q", got, test.want)
			}
		})
	}
}

func TestBluetoothStateText(t *testing.T) {
	tests := map[string]struct {
		state *localv1.BluetoothState
		want  string
	}{
		"absent":     {state: nil, want: "unknown"},
		"no radio":   {state: &localv1.BluetoothState{}, want: "not supported"},
		"off":        {state: &localv1.BluetoothState{Supported: true}, want: "off"},
		"denied":     {state: &localv1.BluetoothState{Supported: true, Enabled: true, Permission: localv1.BluetoothPermission_BLUETOOTH_PERMISSION_DENIED}, want: "on, permission denied"},
		"adapter":    {state: &localv1.BluetoothState{Supported: true, Enabled: true, Permission: localv1.BluetoothPermission_BLUETOOTH_PERMISSION_GRANTED, Adapter: localv1.BluetoothAdapter_BLUETOOTH_ADAPTER_OFF}, want: "on, adapter off"},
		"relay text": {state: &localv1.BluetoothState{Supported: true, Enabled: true, Permission: localv1.BluetoothPermission_BLUETOOTH_PERMISSION_GRANTED, Adapter: localv1.BluetoothAdapter_BLUETOOTH_ADAPTER_ON}, want: "on, text over relay"},
		"on": {state: &localv1.BluetoothState{
			Supported: true, Enabled: true, PreferText: true,
			Permission: localv1.BluetoothPermission_BLUETOOTH_PERMISSION_GRANTED,
			Adapter:    localv1.BluetoothAdapter_BLUETOOTH_ADAPTER_ON,
		}, want: "on"},
		"detail": {state: &localv1.BluetoothState{
			Supported: true, Enabled: true, PreferText: true,
			Permission: localv1.BluetoothPermission_BLUETOOTH_PERMISSION_GRANTED,
			Adapter:    localv1.BluetoothAdapter_BLUETOOTH_ADAPTER_ON,
			Detail:     "the backend is unavailable",
		}, want: "on: the backend is unavailable"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if got := bluetoothStateText(test.state); got != test.want {
				t.Fatalf("bluetoothStateText = %q, want %q", got, test.want)
			}
		})
	}
}

func TestWriteStatusBluetoothPeer(t *testing.T) {
	var out safeBuffer
	a := &app{stdout: &out}
	a.writeStatus(&localv1.GetStatusResponse{
		Version:    "1.2.3",
		DeviceName: "one",
		Running:    true,
		Network:    &localv1.NetworkState{Online: true, Wifi: true},
		Bluetooth: &localv1.BluetoothState{
			Supported:  true,
			Enabled:    true,
			PreferText: true,
			Permission: localv1.BluetoothPermission_BLUETOOTH_PERMISSION_GRANTED,
			Adapter:    localv1.BluetoothAdapter_BLUETOOTH_ADAPTER_ON,
		},
		Devices: []*localv1.Device{{
			DeviceId: "peer",
			Name:     "two",
			Online:   true,
			Path:     localv1.Path_PATH_BLUETOOTH,
		}},
	})

	output := out.String()
	for _, want := range []string{"bluetooth   on", "peer        two online bluetooth"} {
		if !strings.Contains(output, want) {
			t.Errorf("the status does not report %q:\n%s", want, output)
		}
	}
}

// TestWriteRowsAlignsUnicode checks that cells with multibyte characters align
// the columns by their readable width.
func TestWriteRowsAlignsUnicode(t *testing.T) {
	var out safeBuffer
	a := &app{stdout: &out}
	err := a.writeRows([][]string{
		{"NAME", "STATE"},
		{"café", "online"},
		{"naïve", "offline"},
	})
	if err != nil {
		t.Fatalf("write rows: %v", err)
	}
	want := "NAME   STATE\ncafé   online\nnaïve  offline\n"
	if got := out.String(); got != want {
		t.Errorf("the table is %q, want %q", got, want)
	}
}

func TestPlatformText(t *testing.T) {
	tests := map[string]struct {
		platform localv1.Platform
		want     string
	}{
		"macos":   {platform: localv1.Platform_PLATFORM_MACOS, want: "macos"},
		"windows": {platform: localv1.Platform_PLATFORM_WINDOWS, want: "windows"},
		"android": {platform: localv1.Platform_PLATFORM_ANDROID, want: "android"},
		"linux":   {platform: localv1.Platform_PLATFORM_LINUX, want: "linux"},
		"unknown": {platform: localv1.Platform_PLATFORM_UNSPECIFIED, want: "unknown"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			if got := platformText(test.platform); got != test.want {
				t.Fatalf("platformText = %q, want %q", got, test.want)
			}
		})
	}
}

func TestWriteStatusRestrictedPeer(t *testing.T) {
	var out safeBuffer
	a := &app{stdout: &out}
	a.writeStatus(&localv1.GetStatusResponse{
		Running: true,
		Devices: []*localv1.Device{{
			DeviceId:   "peer",
			Name:       "two",
			Online:     true,
			Path:       localv1.Path_PATH_LAN,
			Restricted: true,
		}},
	})
	if got := out.String(); !strings.Contains(got, "peer        two online lan restricted") {
		t.Errorf("the status does not report the restricted peer:\n%s", got)
	}
}
