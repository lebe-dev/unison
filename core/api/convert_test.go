package api

import (
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/lebe-dev/unison/core/model"
	localv1 "github.com/lebe-dev/unison/proto/unison/local/v1"
)

// TestPlatformToProto checks that every platform has a local API value.
func TestPlatformToProto(t *testing.T) {
	cases := map[model.Platform]localv1.Platform{
		model.PlatformUnknown: localv1.Platform_PLATFORM_UNSPECIFIED,
		model.PlatformMacOS:   localv1.Platform_PLATFORM_MACOS,
		model.PlatformWindows: localv1.Platform_PLATFORM_WINDOWS,
		model.PlatformAndroid: localv1.Platform_PLATFORM_ANDROID,
		model.PlatformLinux:   localv1.Platform_PLATFORM_LINUX,
	}
	for platform, want := range cases {
		if got := platformToProto(platform); got != want {
			t.Errorf("platform %s: got %s, want %s", platform, got, want)
		}
	}
}

// TestPathToProto checks that every path has a local API value.
func TestPathToProto(t *testing.T) {
	cases := map[model.Path]localv1.Path{
		model.PathUnknown:   localv1.Path_PATH_UNSPECIFIED,
		model.PathLAN:       localv1.Path_PATH_LAN,
		model.PathRelay:     localv1.Path_PATH_RELAY,
		model.PathBluetooth: localv1.Path_PATH_BLUETOOTH,
	}
	for path, want := range cases {
		if got := pathToProto(path); got != want {
			t.Errorf("path %s: got %s, want %s", path, got, want)
		}
	}
}

// TestBluetoothProtoValues keeps the numbers of the Bluetooth fields stable: a
// client of an older version ignores them and nothing is renumbered.
func TestBluetoothProtoValues(t *testing.T) {
	fields := []struct {
		message proto.Message
		name    string
		number  int32
	}{
		{&localv1.Settings{}, "bluetooth_enabled", 18},
		{&localv1.Settings{}, "bluetooth_prefer_text", 19},
		{&localv1.Settings{}, "bluetooth_max_size_bytes", 20},
		{&localv1.Settings{}, "inactivity_threshold_days", 21},
		{&localv1.Device{}, "restricted", 25},
		{&localv1.UpdateSettingsRequest{}, "bluetooth_enabled", 20},
		{&localv1.UpdateSettingsRequest{}, "bluetooth_prefer_text", 21},
		{&localv1.UpdateSettingsRequest{}, "bluetooth_max_size_bytes", 22},
		{&localv1.UpdateSettingsRequest{}, "inactivity_threshold_days", 23},
		{&localv1.GetStatusResponse{}, "bluetooth", 15},
		{&localv1.Event{}, "bluetooth", 20},
		{&localv1.BluetoothState{}, "supported", 1},
		{&localv1.BluetoothState{}, "enabled", 2},
		{&localv1.BluetoothState{}, "prefer_text", 3},
		{&localv1.BluetoothState{}, "permission", 4},
		{&localv1.BluetoothState{}, "adapter", 5},
		{&localv1.BluetoothState{}, "detail", 6},
	}
	for _, field := range fields {
		descriptor := field.message.ProtoReflect().Descriptor().Fields().ByName(protoreflect.Name(field.name))
		if descriptor == nil {
			t.Fatalf("%T has no field %q", field.message, field.name)
		}
		if got := int32(descriptor.Number()); got != field.number {
			t.Errorf("%T.%s is %d, want %d", field.message, field.name, got, field.number)
		}
	}

	values := map[int32]string{
		0: "BLUETOOTH_PERMISSION_UNSPECIFIED",
		1: "BLUETOOTH_PERMISSION_GRANTED",
		2: "BLUETOOTH_PERMISSION_DENIED",
	}
	for value, name := range values {
		if got := localv1.BluetoothPermission(value).String(); got != name {
			t.Errorf("permission %d is %s, want %s", value, got, name)
		}
	}
	adapters := map[int32]string{
		0: "BLUETOOTH_ADAPTER_UNSPECIFIED",
		1: "BLUETOOTH_ADAPTER_OFF",
		2: "BLUETOOTH_ADAPTER_ON",
	}
	for value, name := range adapters {
		if got := localv1.BluetoothAdapter(value).String(); got != name {
			t.Errorf("adapter %d is %s, want %s", value, got, name)
		}
	}
	if int32(localv1.EventKind_EVENT_KIND_BLUETOOTH) != 20 {
		t.Errorf("the Bluetooth event is %d, want 20", localv1.EventKind_EVENT_KIND_BLUETOOTH)
	}
}

// TestPathProtoValues keeps the numbers of the local API paths stable: the
// Bluetooth path is appended and the stored values of the older paths stay.
func TestPathProtoValues(t *testing.T) {
	cases := map[localv1.Path]int32{
		localv1.Path_PATH_UNSPECIFIED: 0,
		localv1.Path_PATH_LAN:         1,
		localv1.Path_PATH_RELAY:       2,
		localv1.Path_PATH_BLUETOOTH:   3,
	}
	for path, want := range cases {
		if got := int32(path); got != want {
			t.Errorf("path %s has value %d, want %d", path, got, want)
		}
	}
}
