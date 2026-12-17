//go:build unix

package keystore

import (
	"errors"
	"os"
	"syscall"
	"testing"
	"time"
)

// statFileInfo is an os.FileInfo backed by a stat record of a chosen owner.
type statFileInfo struct {
	mode os.FileMode
	uid  uint32
}

// Name returns a fixed name.
func (statFileInfo) Name() string { return "secret" }

// Size returns zero bytes.
func (statFileInfo) Size() int64 { return 0 }

// Mode returns the mode of the file.
func (f statFileInfo) Mode() os.FileMode { return f.mode }

// ModTime returns a fixed time.
func (statFileInfo) ModTime() time.Time { return time.Unix(0, 0) }

// IsDir reports that the file is not a directory.
func (statFileInfo) IsDir() bool { return false }

// Sys returns the stat record of the file.
func (f statFileInfo) Sys() any { return &syscall.Stat_t{Uid: f.uid} }

// TestCheckFileOwnerAndMode rejects secret files of another user and files
// other users can read.
func TestCheckFileOwnerAndMode(t *testing.T) {
	uid := uint32(os.Geteuid())
	if err := checkFile(statFileInfo{mode: 0o600, uid: uid}); err != nil {
		t.Fatalf("private file of the user = %v", err)
	}
	if err := checkFile(statFileInfo{mode: 0o640, uid: uid}); !errors.Is(err, errWidePermissions) {
		t.Fatalf("group readable file = %v, want errWidePermissions", err)
	}
	if err := checkFile(statFileInfo{mode: 0o600, uid: uid + 1}); !errors.Is(err, errForeignOwner) {
		t.Fatalf("file of another user = %v, want errForeignOwner", err)
	}
}
