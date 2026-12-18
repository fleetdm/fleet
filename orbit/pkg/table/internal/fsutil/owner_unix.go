//go:build !windows

package fsutil

import (
	"os"
	"path/filepath"
	"syscall"
)

// RootControlled reports whether only root can replace the file at p: p and
// every directory above it belong to root, and no directory is writable by its
// group or by others. Homebrew, for example, gives /opt/homebrew to the user
// who installed it, so nothing in that tree is root-controlled.
func RootControlled(p string) bool {
	for {
		fi, err := os.Lstat(p)
		if err != nil {
			return false
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok || st.Uid != 0 {
			return false
		}
		if fi.IsDir() && fi.Mode().Perm()&0o022 != 0 {
			return false
		}
		parent := filepath.Dir(p)
		if parent == p {
			return true
		}
		p = parent
	}
}

// SameOwner reports whether the file described by fi belongs to the account
// that owns the path at link (not followed). A scanner running as root uses it
// to read through a user's link only what that user already owns.
func SameOwner(link string, fi os.FileInfo) bool {
	lfi, err := os.Lstat(link)
	if err != nil {
		return false
	}
	l, ok := lfi.Sys().(*syscall.Stat_t)
	t, ok2 := fi.Sys().(*syscall.Stat_t)
	return ok && ok2 && l.Uid == t.Uid
}
