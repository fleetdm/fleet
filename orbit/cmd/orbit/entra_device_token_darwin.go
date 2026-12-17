package main

import (
	"os"
	"runtime"
)

// AppKit needs the process's original main thread. Only pin the short-lived
// user-session command. The Orbit daemon never presents sign-in UI.
func init() {
	if len(os.Args) > 1 && os.Args[1] == entraDeviceTokenCommand.Name {
		runtime.LockOSThread()
	}
}
