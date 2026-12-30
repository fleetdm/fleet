//go:build windows

//nolint:gosec // G103: unsafe required for Windows API calls.
package keepawake

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modkernel32            = windows.NewLazySystemDLL("kernel32.dll")
	procPowerCreateRequest = modkernel32.NewProc("PowerCreateRequest")
	procPowerSetRequest    = modkernel32.NewProc("PowerSetRequest")
	procPowerClearRequest  = modkernel32.NewProc("PowerClearRequest")
)

// POWER_REQUEST_TYPE values.
const (
	powerRequestDisplayRequired uintptr = 0
	powerRequestSystemRequired  uintptr = 1
)

// REASON_CONTEXT values.
const (
	powerRequestContextVersion      = 0
	powerRequestContextSimpleString = 0x1
)

// reasonContext is REASON_CONTEXT with a simple reason string. The padding is the rest of the union the string is in.
type reasonContext struct {
	version uint32
	flags   uint32
	reason  *uint16
	_       [2]uint32
	_       uintptr
}

// acquire holds a Windows power request until release. Windows also drops it when fleetd exits.
func acquire(reason string, display bool) (release func(), err error) {
	text, err := windows.UTF16PtrFromString(reason)
	if err != nil {
		return nil, fmt.Errorf("power request reason: %w", err)
	}
	request := reasonContext{version: powerRequestContextVersion, flags: powerRequestContextSimpleString, reason: text}
	handle, _, err := procPowerCreateRequest.Call(uintptr(unsafe.Pointer(&request)))
	if handle == 0 || windows.Handle(handle) == windows.InvalidHandle {
		return nil, fmt.Errorf("PowerCreateRequest: %w", err)
	}
	// Microsoft: the display stays on only with a system request next to the display request.
	types := []uintptr{powerRequestSystemRequired}
	if display {
		types = append(types, powerRequestDisplayRequired)
	}
	release = func() {
		for _, requestType := range types {
			_, _, _ = procPowerClearRequest.Call(handle, requestType)
		}
		_ = windows.CloseHandle(windows.Handle(handle))
	}
	for _, requestType := range types {
		if ok, _, err := procPowerSetRequest.Call(handle, requestType); ok == 0 {
			release()
			return nil, fmt.Errorf("PowerSetRequest %d: %w", requestType, err)
		}
	}
	return release, nil
}
