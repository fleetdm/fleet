//go:build windows

//nolint:gosec // G103: unsafe required for Windows API calls.
package keepawake

import (
	"fmt"
	"unsafe"

	"github.com/rs/zerolog/log"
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
	release = func() {
		// Clearing a request that was never set fails, which is fine.
		_, _, _ = procPowerClearRequest.Call(handle, powerRequestSystemRequired)
		_, _, _ = procPowerClearRequest.Call(handle, powerRequestDisplayRequired)
		_ = windows.CloseHandle(windows.Handle(handle))
	}
	if ok, _, err := procPowerSetRequest.Call(handle, powerRequestSystemRequired); ok == 0 {
		release()
		return nil, fmt.Errorf("PowerSetRequest: %w", err)
	}
	// Microsoft: the display stays on only with a system request next to the display request.
	if display {
		if ok, _, err := procPowerSetRequest.Call(handle, powerRequestDisplayRequired); ok == 0 {
			// The computer still stays awake without it, so the system request is kept.
			log.Error().Err(err).Str("reason", reason).Msg("keep the display on")
		}
	}
	return release, nil
}
