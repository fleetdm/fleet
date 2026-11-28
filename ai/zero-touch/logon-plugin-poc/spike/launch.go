//go:build ignore

// ztprobe: rig-only instrumentation for #58692. Run as SYSTEM (QEMU guest agent).
//
//	ztprobe sessions                 list WTS sessions with user names and the active console session
//	ztprobe launch user <cmdline>    run cmdline in the active console session as that session's user (WTSQueryUserToken)
//	ztprobe launch system <cmdline>  run cmdline in the active console session as SYSTEM (session id swapped on our token)
//	ZT_DESKTOP=winsta0\Winlogon targets the logon screen desktop instead of winsta0\default
package main

import (
	"fmt"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	wtsapi32                   = windows.NewLazySystemDLL("wtsapi32.dll")
	procWTSQuerySessionInfo    = wtsapi32.NewProc("WTSQuerySessionInformationW")
	kernel32                   = windows.NewLazySystemDLL("kernel32.dll")
	procWTSGetActiveConsoleSID = kernel32.NewProc("WTSGetActiveConsoleSessionId")
)

const (
	wtsUserName   = 5
	wtsDomainName = 7
)

func sessionString(id uint32, class int) string {
	var buf *uint16
	var n uint32
	r, _, _ := procWTSQuerySessionInfo.Call(0, uintptr(id), uintptr(class), uintptr(unsafe.Pointer(&buf)), uintptr(unsafe.Pointer(&n)))
	if r == 0 || buf == nil {
		return ""
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(buf)))
	return windows.UTF16PtrToString(buf)
}

func activeConsole() uint32 {
	r, _, _ := procWTSGetActiveConsoleSID.Call()
	return uint32(r)
}

func sessions() {
	var p *windows.WTS_SESSION_INFO
	var n uint32
	if err := windows.WTSEnumerateSessions(0, 0, 1, &p, &n); err != nil {
		fmt.Println("enumerate:", err)
		return
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(p)))
	list := unsafe.Slice(p, n)
	fmt.Printf("active console session: %d\n", activeConsole())
	for _, s := range list {
		fmt.Printf("session %d station=%q state=%d user=%q domain=%q\n", s.SessionID, windows.UTF16PtrToString(s.WindowStationName), s.State,
			sessionString(s.SessionID, wtsUserName), sessionString(s.SessionID, wtsDomainName))
	}
}

func launch(mode, cmdline string) error {
	sid := activeConsole()
	var tok windows.Token
	switch mode {
	case "user":
		if err := windows.WTSQueryUserToken(sid, &tok); err != nil {
			return fmt.Errorf("WTSQueryUserToken(%d): %w", sid, err)
		}
	case "system":
		var self windows.Token
		if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ALL_ACCESS, &self); err != nil {
			return fmt.Errorf("open self token: %w", err)
		}
		if err := windows.DuplicateTokenEx(self, windows.MAXIMUM_ALLOWED, nil, windows.SecurityImpersonation, windows.TokenPrimary, &tok); err != nil {
			return fmt.Errorf("duplicate: %w", err)
		}
		if err := windows.SetTokenInformation(tok, windows.TokenSessionId, (*byte)(unsafe.Pointer(&sid)), 4); err != nil {
			return fmt.Errorf("set session id: %w", err)
		}
	default:
		return fmt.Errorf("unknown mode %q", mode)
	}
	defer tok.Close()
	var env *uint16
	desk := os.Getenv("ZT_DESKTOP")
	if desk == "" {
		desk = `winsta0\default`
	}
	si := &windows.StartupInfo{Desktop: windows.StringToUTF16Ptr(desk), ShowWindow: windows.SW_SHOW, Flags: windows.STARTF_USESHOWWINDOW}
	si.Cb = uint32(unsafe.Sizeof(*si))
	pi := &windows.ProcessInformation{}
	if err := windows.CreateProcessAsUser(tok, nil, windows.StringToUTF16Ptr(cmdline), nil, nil, false,
		windows.CREATE_NEW_CONSOLE|windows.CREATE_UNICODE_ENVIRONMENT, env, nil, si, pi); err != nil {
		return fmt.Errorf("CreateProcessAsUser in session %d: %w", sid, err)
	}
	fmt.Printf("launched pid %d in session %d as %s\n", pi.ProcessId, sid, mode)
	windows.CloseHandle(pi.Process)
	windows.CloseHandle(pi.Thread)
	return nil
}

func main() {
	if len(os.Args) < 2 {
		fmt.Println("usage: ztprobe sessions | launch user|system <cmdline>")
		os.Exit(2)
	}
	switch os.Args[1] {
	case "sessions":
		sessions()
	case "launch":
		if err := launch(os.Args[2], strings.Join(os.Args[3:], " ")); err != nil {
			fmt.Println("error:", err)
			os.Exit(1)
		}
	}
}
