package execuser

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var procWTSQuerySessionInformationW = modwtsapi32.NewProc("WTSQuerySessionInformationW")

// LoginUser returns the name of the user that Run runs applications as, or "" if nobody is logged in.
func LoginUser() (string, error) {
	session, err := getCurrentUserSessionId()
	if err != nil {
		return "", err
	}
	const wtsUserName = 5
	var name *uint16
	var size uint32
	r, _, err := procWTSQuerySessionInformationW.Call(WTS_CURRENT_SERVER_HANDLE, uintptr(session), wtsUserName,
		uintptr(unsafe.Pointer(&name)), uintptr(unsafe.Pointer(&size)))
	if r == 0 {
		return "", fmt.Errorf("get user name of session %d: %w", session, err)
	}
	if name == nil {
		return "", nil
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(name)))
	return windows.UTF16PtrToString(name), nil
}
