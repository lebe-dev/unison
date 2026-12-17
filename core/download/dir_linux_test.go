//go:build linux

package download

import (
	"os"
	"path/filepath"
	"testing"
)

// TestUserDirsDownloadDir reads the download folder of the session from
// XDG_CONFIG_HOME.
func TestUserDirsDownloadDir(t *testing.T) {
	config := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	home := t.TempDir()
	dirs := filepath.Join(config, "user-dirs.dirs")
	if err := os.WriteFile(dirs, []byte("XDG_DOWNLOAD_DIR=\"$HOME/Загрузки\"\n"), 0o600); err != nil {
		t.Fatalf("write user-dirs.dirs: %v", err)
	}
	want := filepath.Join(home, "Загрузки")
	if got := userDirsDownloadDir(home); got != want {
		t.Fatalf("userDirsDownloadDir = %q, want %q", got, want)
	}

	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if got := userDirsDownloadDir(home); got != "" {
		t.Fatalf("userDirsDownloadDir without a file = %q, want empty", got)
	}
}
