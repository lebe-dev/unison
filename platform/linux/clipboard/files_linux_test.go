//go:build linux

package clipboard

import (
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// TestParseURIListDropsNonRegularFiles checks that a copied pipe is not taken
// for a file to read.
func TestParseURIListDropsNonRegularFiles(t *testing.T) {
	dir := t.TempDir()
	pipe := filepath.Join(dir, "pipe")
	if err := unix.Mkfifo(pipe, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}

	assertPaths(t, filePaths(parseURIList([]byte(pathToURI(pipe)+"\n"))), nil)
}
