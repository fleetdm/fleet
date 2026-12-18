//go:build windows

package fsutil

import "os"

// RootControlled and SameOwner back the Unix system-directory checks; no
// Windows path reaches them.
func RootControlled(string) bool { return false }

func SameOwner(string, os.FileInfo) bool { return false }
