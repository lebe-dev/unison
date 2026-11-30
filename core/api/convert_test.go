package api

import (
	"testing"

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
