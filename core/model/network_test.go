package model_test

import (
	"testing"

	"github.com/lebe-dev/unison/core/model"
)

// TestPathString checks the names of the network paths.
func TestPathString(t *testing.T) {
	cases := map[model.Path]string{
		model.PathUnknown:   "unknown",
		model.PathLAN:       "lan",
		model.PathRelay:     "relay",
		model.PathBluetooth: "bluetooth",
	}
	for path, want := range cases {
		if got := path.String(); got != want {
			t.Errorf("path %d: got %q, want %q", path, got, want)
		}
	}
}

// TestPathValues keeps the numeric values stable: they are stored in the local
// API and must not shift when another path is added.
func TestPathValues(t *testing.T) {
	cases := map[model.Path]uint8{
		model.PathUnknown:   0,
		model.PathLAN:       1,
		model.PathRelay:     2,
		model.PathBluetooth: 3,
	}
	for path, want := range cases {
		if got := uint8(path); got != want {
			t.Errorf("path %s has value %d, want %d", path, got, want)
		}
	}
}
