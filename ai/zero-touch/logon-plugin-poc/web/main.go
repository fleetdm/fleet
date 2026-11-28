//go:build windows

// ztweb: Fleet's web setup page on the Windows sign-in screen, run by a dedicated low-privilege account.
//
//	ztweb prepare        SYSTEM, any session (the agent runs it during OOBE): create the hidden account and its profile now,
//	                     so the sign-in screen doesn't wait for Windows to build a profile.
//	ztweb broker prewarm SYSTEM, console session, during OOBE: run the view once on an invisible desktop (see broker).
//	ztweb broker [mode]  SYSTEM, launched by the agent into the console session. Logs the account on (batch logon, password
//	                     regenerated each time and never stored), lets that one logon session use the sign-in desktop, and
//	                     runs `ztweb view` as the account in a kill-on-close job until the agent leaves the signin and setup
//	                     phases. mode winlogon (default): the sign-in desktop itself. separate: a new desktop the broker switches
//	                     to; Windows refuses the switch while the sign-in screen is up. auto: separate, falling back to winlogon.
//	ztweb view           The account's locked-down WebView2 window: the sign-in page (the agent's URL, Fleet's end user
//	                     authentication page, or the local QR page), then the URL the broker publishes in web\view.json
//	                     (Fleet's /device/<token>?setup_only=1).
//	ztweb cleanup        SYSTEM: delete the account and its profile.
//	ztweb dismiss [key]  SYSTEM, on the sign-in desktop: lift the lock screen (the broker does this when the view closes).
//
// Built in the tmp/zt/wv2 module, whose go-webview2 copy is patched (see README.md next to this file).
package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"github.com/jchv/go-webview2/pkg/edge"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	dir             = `C:\ProgramData\FleetZT`
	webDir          = dir + `\web` // view.json: readable only by SYSTEM, Administrators and the view's logon session
	uiDir           = dir + `\ui`  // the sign-in page and images, served to the view as https://fleet-setup.local/
	accountName     = "fleetsetup"
	virtualHost     = "fleet-setup.local"
	signinURL       = "https://" + virtualHost + "/signin.html"
	signedInURL     = "https://" + virtualHost + "/signed-in.html"
	defaultFleetURL = "https://fleet.example.com"
	orbitToken      = `C:\Program Files\Orbit\identifier`
	desktopName     = "FleetSetup"
)

// What the view's logon session may do on the window station and desktop, the minimum WebView2 runs with (rig: ZTWEB_WINSTA and
// ZTWEB_DESK override them). Window station: read attributes, global atoms and, oddly, exit Windows: without WINSTA_EXITWINDOWS
// user32 fails to initialize in the process. Desktop: create and use windows and menus; no hooks or journaling (keyloggers), no
// switching desktops.
var (
	winstaRights  windows.ACCESS_MASK = 0x2 | 0x20 | 0x40 | windows.READ_CONTROL
	desktopRights windows.ACCESS_MASK = 0x1 | 0x2 | 0x4 | 0x40 | 0x80 | windows.READ_CONTROL
)

func init() {
	for env, v := range map[string]*windows.ACCESS_MASK{"ZTWEB_WINSTA": &winstaRights, "ZTWEB_DESK": &desktopRights} {
		if s := os.Getenv(env); s != "" {
			_, _ = fmt.Sscanf(s, "0x%x", v)
		}
	}
}

var (
	advapi32 = windows.NewLazySystemDLL("advapi32.dll")
	netapi32 = windows.NewLazySystemDLL("netapi32.dll")
	userenv  = windows.NewLazySystemDLL("userenv.dll")
	user32   = windows.NewLazySystemDLL("user32.dll")

	procLogonUserW              = advapi32.NewProc("LogonUserW")
	procLsaOpenPolicy           = advapi32.NewProc("LsaOpenPolicy")
	procLsaAddAccountRights     = advapi32.NewProc("LsaAddAccountRights")
	procLsaClose                = advapi32.NewProc("LsaClose")
	procLsaRemoveAccountRights  = advapi32.NewProc("LsaRemoveAccountRights")
	procNtOpenDirectoryObject   = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtOpenDirectoryObject")
	procNetUserAdd              = netapi32.NewProc("NetUserAdd")
	procNetUserSetInfo          = netapi32.NewProc("NetUserSetInfo")
	procNetUserDel              = netapi32.NewProc("NetUserDel")
	procNetLocalGroupAddMembers = netapi32.NewProc("NetLocalGroupAddMembers")
	procLoadUserProfileW        = userenv.NewProc("LoadUserProfileW")
	procUnloadUserProfile       = userenv.NewProc("UnloadUserProfile")
	procDeleteProfileW          = userenv.NewProc("DeleteProfileW")
	procCreateDesktopW          = user32.NewProc("CreateDesktopW")
	procSwitchDesktop           = user32.NewProc("SwitchDesktop")
	procSetThreadDesktop        = user32.NewProc("SetThreadDesktop")
	procOpenDesktopW            = user32.NewProc("OpenDesktopW")
	procCloseDesktop            = user32.NewProc("CloseDesktop")
	procOpenInputDesktop        = user32.NewProc("OpenInputDesktop")
	procOpenWindowStationW      = user32.NewProc("OpenWindowStationW")
	procCloseWindowStation      = user32.NewProc("CloseWindowStation")
	procGetUserObjectInfo       = user32.NewProc("GetUserObjectInformationW")
	procRegisterClassExW        = user32.NewProc("RegisterClassExW")
	procCreateWindowExW         = user32.NewProc("CreateWindowExW")
	procDefWindowProcW          = user32.NewProc("DefWindowProcW")
	procGetMessageW             = user32.NewProc("GetMessageW")
	procTranslateMessage        = user32.NewProc("TranslateMessage")
	procDispatchMessageW        = user32.NewProc("DispatchMessageW")
	procPostQuitMessage         = user32.NewProc("PostQuitMessage")
	procSetTimer                = user32.NewProc("SetTimer")
	procGetSystemMetrics        = user32.NewProc("GetSystemMetrics")
	procSetForegroundWindow     = user32.NewProc("SetForegroundWindow")
	procLoadCursorW             = user32.NewProc("LoadCursorW")
	procGetKeyState             = user32.NewProc("GetKeyState")
	procPostMessageW            = user32.NewProc("PostMessageW")
	procSendInput               = user32.NewProc("SendInput")
)

func u16(s string) *uint16    { p, _ := windows.UTF16PtrFromString(s); return p }
func ptr[T any](p *T) uintptr { return uintptr(unsafe.Pointer(p)) }

func setupLog(path string) {
	if f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		log.SetOutput(f)
	}
	log.SetFlags(log.Ltime | log.Lmicroseconds)
}

func main() {
	if len(os.Args) < 2 {
		fmt.Println("usage: ztweb prepare | broker [auto|separate|winlogon|prewarm] | view | cleanup | dismiss [key]")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "prepare":
		setupLog(filepath.Join(dir, "web-broker.log"))
		err = prepare()
	case "broker":
		setupLog(filepath.Join(dir, "web-broker.log"))
		mode := "winlogon"
		if len(os.Args) > 2 {
			mode = os.Args[2]
		}
		err = broker(mode)
	case "view":
		err = view()
	case "cleanup":
		setupLog(filepath.Join(dir, "web-broker.log"))
		err = cleanup()
	case "dismiss":
		setupLog(filepath.Join(dir, "web-broker.log"))
		key := "ctrl"
		if len(os.Args) > 2 {
			key = os.Args[2]
		}
		err = dismissLockScreen(key)
	}
	if err != nil {
		log.Printf("%s: %v", os.Args[1], err)
		os.Exit(1)
	}
}

// ---------------------------------------------------------------------------------------------------------------------
// The account
// ---------------------------------------------------------------------------------------------------------------------

type userInfo1 struct {
	name, password    *uint16
	passwordAge, priv uint32
	homeDir, comment  *uint16
	flags             uint32
	scriptPath        *uint16
}

const (
	ufScript           = 0x1
	ufPasswdCantChange = 0x40
	ufDontExpirePasswd = 0x10000
	nerrUserExists     = 2224
	errMemberInAlias   = 1378
)

func newPassword() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b) + "aA1!"
}

func enablePrivileges(names ...string) {
	var t windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &t); err != nil {
		return
	}
	defer t.Close()
	for _, n := range names {
		var luid windows.LUID
		if windows.LookupPrivilegeValue(nil, u16(n), &luid) != nil {
			continue
		}
		tp := windows.Tokenprivileges{PrivilegeCount: 1}
		tp.Privileges[0] = windows.LUIDAndAttributes{Luid: luid, Attributes: windows.SE_PRIVILEGE_ENABLED}
		_ = windows.AdjustTokenPrivileges(t, false, &tp, 0, nil, nil)
	}
}

type lsaString struct {
	length, maxLength uint16
	buffer            *uint16
}

func newLsaString(s string) lsaString {
	n := uint16(len(utf16.Encode([]rune(s))) * 2)
	return lsaString{n, n + 2, u16(s)}
}

// interactiveLogon picks the logon type for the view's token. Batch (the default) means the account has no right to sign in at
// the console, over RDP or over the network at all. Rig: ZTWEB_LOGON=interactive.
var interactiveLogon = os.Getenv("ZTWEB_LOGON") == "interactive"

// grantRights limits how the account can sign in: never over RDP or the network, and in batch mode not at the console either.
func grantRights(sid *windows.SID) error {
	var attrs [48]byte // LSA_OBJECT_ATTRIBUTES, zeroed except its length
	*(*uint32)(unsafe.Pointer(&attrs[0])) = 48
	var h uintptr
	if st, _, _ := procLsaOpenPolicy.Call(0, ptr(&attrs), 0x00F0FFF, ptr(&h)); st != 0 {
		return fmt.Errorf("LsaOpenPolicy: 0x%x", st)
	}
	defer procLsaClose.Call(h)
	call := func(proc *windows.LazyProc, names ...string) uintptr {
		rights := make([]lsaString, len(names))
		for i, n := range names {
			rights[i] = newLsaString(n)
		}
		if proc == procLsaRemoveAccountRights {
			st, _, _ := proc.Call(h, uintptr(unsafe.Pointer(sid)), 0, ptr(&rights[0]), uintptr(len(rights)))
			return st
		}
		st, _, _ := proc.Call(h, uintptr(unsafe.Pointer(sid)), ptr(&rights[0]), uintptr(len(rights)))
		return st
	}
	deny := []string{"SeDenyRemoteInteractiveLogonRight", "SeDenyNetworkLogonRight"}
	if interactiveLogon {
		_ = call(procLsaRemoveAccountRights, "SeDenyInteractiveLogonRight", "SeBatchLogonRight") // left from a batch run
	} else {
		deny = append(deny, "SeDenyInteractiveLogonRight", "SeBatchLogonRight")
	}
	if st := call(procLsaAddAccountRights, deny...); st != 0 {
		return fmt.Errorf("LsaAddAccountRights: 0x%x", st)
	}
	return nil
}

func ensureAccount(pw string) error {
	info := userInfo1{name: u16(accountName), password: u16(pw), priv: 1, comment: u16("Fleet setup screen (temporary)"),
		flags: ufScript | ufPasswdCantChange | ufDontExpirePasswd}
	switch r, _, _ := procNetUserAdd.Call(0, 1, ptr(&info), 0); r {
	case 0:
		log.Printf("account %s created", accountName)
	case nerrUserExists:
		pi := struct{ password *uint16 }{u16(pw)}
		if r, _, _ := procNetUserSetInfo.Call(0, uintptr(unsafe.Pointer(u16(accountName))), 1003, ptr(&pi), 0); r != 0 {
			return fmt.Errorf("NetUserSetInfo(1003): %d", r)
		}
		fl := struct{ flags uint32 }{ufScript | ufPasswdCantChange | ufDontExpirePasswd} // also re-enables it
		_, _, _ = procNetUserSetInfo.Call(0, uintptr(unsafe.Pointer(u16(accountName))), 1008, ptr(&fl), 0)
	default:
		return fmt.Errorf("NetUserAdd: %d", r)
	}
	users, err := windows.CreateWellKnownSid(windows.WinBuiltinUsersSid)
	if err != nil {
		return err
	}
	group, _, _, err := users.LookupAccount("")
	if err != nil {
		return err
	}
	member := struct{ domainAndName *uint16 }{u16(accountName)}
	if r, _, _ := procNetLocalGroupAddMembers.Call(0, uintptr(unsafe.Pointer(u16(group))), 3, ptr(&member), 1); r != 0 && r != errMemberInAlias {
		log.Printf("add to %s: %d", group, r)
	}
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon\SpecialAccounts\UserList`,
		registry.SET_VALUE)
	if err == nil {
		_ = k.SetDWordValue(accountName, 0)
		k.Close()
	}
	sid, _, _, err := windows.LookupSID("", accountName)
	if err != nil {
		return fmt.Errorf("lookup sid: %w", err)
	}
	return grantRights(sid)
}

func logonAccount(pw string) (windows.Token, error) {
	var t windows.Token
	logonType := uintptr(4) // LOGON32_LOGON_BATCH
	if interactiveLogon {
		logonType = 2 // LOGON32_LOGON_INTERACTIVE
	}
	r, _, e := procLogonUserW.Call(uintptr(unsafe.Pointer(u16(accountName))), uintptr(unsafe.Pointer(u16("."))), uintptr(unsafe.Pointer(u16(pw))),
		logonType, 0, ptr(&t))
	if r == 0 {
		return 0, fmt.Errorf("LogonUser: %w", e)
	}
	return t, nil
}

type profileInfo struct {
	size, flags                                                uint32
	userName, profilePath, defaultPath, serverName, policyPath *uint16
	profile                                                    windows.Handle
}

func loadProfile(t windows.Token) (windows.Handle, error) {
	pi := profileInfo{flags: 1 /* PI_NOUI */, userName: u16(accountName)}
	pi.size = uint32(unsafe.Sizeof(pi))
	if r, _, e := procLoadUserProfileW.Call(uintptr(t), ptr(&pi)); r == 0 {
		return 0, fmt.Errorf("LoadUserProfile: %w", e)
	}
	return pi.profile, nil
}

func prepare() error {
	start := time.Now()
	enablePrivileges("SeBackupPrivilege", "SeRestorePrivilege")
	pw := newPassword()
	if err := ensureAccount(pw); err != nil {
		return err
	}
	t, err := logonAccount(pw)
	if err != nil {
		return err
	}
	defer t.Close()
	p, err := loadProfile(t)
	if err != nil {
		return err
	}
	_, _, _ = procUnloadUserProfile.Call(uintptr(t), uintptr(p))
	log.Printf("prepare: account and profile ready in %v", time.Since(start).Round(time.Millisecond))
	return nil
}

func cleanup() error {
	enablePrivileges("SeBackupPrivilege", "SeRestorePrivilege")
	sid, _, _, err := windows.LookupSID("", accountName)
	if err != nil {
		return fmt.Errorf("lookup sid: %w", err)
	}
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList\`+sid.String(),
		registry.QUERY_VALUE); err == nil {
		if home, _, err := k.GetStringValue("ProfileImagePath"); err == nil {
			if b, err := os.ReadFile(filepath.Join(home, `AppData\Local\FleetSetup\view.log`)); err == nil {
				_ = os.WriteFile(filepath.Join(dir, "web-view.log"), b, 0o644) // keep the view's log for the POC write-up
			}
		}
		k.Close()
	}
	if r, _, e := procDeleteProfileW.Call(uintptr(unsafe.Pointer(u16(sid.String()))), 0, 0); r == 0 {
		log.Printf("DeleteProfile: %v", e)
	}
	if r, _, _ := procNetUserDel.Call(0, uintptr(unsafe.Pointer(u16(accountName)))); r != 0 {
		return fmt.Errorf("NetUserDel: %d", r)
	}
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon\SpecialAccounts\UserList`,
		registry.SET_VALUE); err == nil {
		_ = k.DeleteValue(accountName)
		k.Close()
	}
	log.Printf("cleanup: account %s and its profile deleted", accountName)
	return nil
}

// ---------------------------------------------------------------------------------------------------------------------
// The broker
// ---------------------------------------------------------------------------------------------------------------------

func logonSID(t windows.Token) (*windows.SID, error) {
	g, err := t.GetTokenGroups()
	if err != nil {
		return nil, err
	}
	for _, a := range g.AllGroups() {
		if a.Attributes&windows.SE_GROUP_LOGON_ID == windows.SE_GROUP_LOGON_ID {
			return a.Sid.Copy()
		}
	}
	return nil, errors.New("no logon SID in token")
}

// setAccess grants or revokes one SID's access to a window station or desktop (setObjectAccess: any object type).
func setAccess(h windows.Handle, sid *windows.SID, mask windows.ACCESS_MASK, mode windows.ACCESS_MODE) error {
	return setObjectAccess(h, windows.SE_WINDOW_OBJECT, sid, mask, mode)
}

func setObjectAccess(h windows.Handle, typ windows.SE_OBJECT_TYPE, sid *windows.SID, mask windows.ACCESS_MASK, mode windows.ACCESS_MODE) error {
	sd, err := windows.GetSecurityInfo(h, typ, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		return fmt.Errorf("GetSecurityInfo: %w", err)
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{AccessPermissions: mask, AccessMode: mode, Inheritance: windows.NO_INHERITANCE,
		Trustee: windows.TRUSTEE{TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeType: windows.TRUSTEE_IS_WELL_KNOWN_GROUP,
			TrusteeValue: windows.TrusteeValueFromSID(sid)}}}, dacl)
	if err != nil {
		return fmt.Errorf("ACLFromEntries: %w", err)
	}
	return windows.SetSecurityInfo(h, typ, windows.DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
}

// openSessionObjects opens the session's named-object directory (where "Local\" names live). Until a user signs in to the
// session, only SYSTEM can create objects there, and Chromium needs a named mutex for its profile lock.
func openSessionObjects(session uint32) (windows.Handle, error) {
	name, err := windows.NewNTUnicodeString(fmt.Sprintf(`\Sessions\%d\BaseNamedObjects`, session))
	if err != nil {
		return 0, err
	}
	oa := windows.OBJECT_ATTRIBUTES{ObjectName: name}
	oa.Length = uint32(unsafe.Sizeof(oa))
	var h windows.Handle
	if st, _, _ := procNtOpenDirectoryObject.Call(ptr(&h), windows.READ_CONTROL|windows.WRITE_DAC, ptr(&oa)); st != 0 {
		return 0, fmt.Errorf("NtOpenDirectoryObject: 0x%x", st)
	}
	return h, nil
}

func openWinsta() (windows.Handle, error) {
	r, _, e := procOpenWindowStationW.Call(uintptr(unsafe.Pointer(u16("winsta0"))), 0, windows.READ_CONTROL|windows.WRITE_DAC)
	if r == 0 {
		return 0, fmt.Errorf("OpenWindowStation: %w", e)
	}
	return windows.Handle(r), nil
}

func openDesktop(name string, access uint32) (windows.Handle, error) {
	r, _, e := procOpenDesktopW.Call(uintptr(unsafe.Pointer(u16(name))), 0, 0, uintptr(access))
	if r == 0 {
		return 0, fmt.Errorf("OpenDesktop(%s): %w", name, e)
	}
	return windows.Handle(r), nil
}

func objectName(h windows.Handle) string {
	var buf [128]uint16
	var n uint32
	_, _, _ = procGetUserObjectInfo.Call(uintptr(h), 2 /* UOI_NAME */, ptr(&buf[0]), uintptr(len(buf)*2), ptr(&n))
	return windows.UTF16ToString(buf[:])
}

func inputDesktop() string {
	r, _, e := procOpenInputDesktop.Call(0, 0, 0x0001 /* DESKTOP_READOBJECTS */)
	if r == 0 {
		return "(OpenInputDesktop: " + e.Error() + ")"
	}
	defer procCloseDesktop.Call(r)
	return objectName(windows.Handle(r))
}

func createDesktop(sid *windows.SID) (windows.Handle, error) {
	sd, err := windows.SecurityDescriptorFromString(fmt.Sprintf("D:P(A;;GA;;;SY)(A;;0x%x;;;%s)", desktopRights, sid.String()))
	if err != nil {
		return 0, err
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	r, _, e := procCreateDesktopW.Call(uintptr(unsafe.Pointer(u16(desktopName))), 0, 0, 0, 0x10000000 /* GENERIC_ALL */, ptr(&sa))
	if r == 0 {
		return 0, fmt.Errorf("CreateDesktop: %w", e)
	}
	return windows.Handle(r), nil
}

// newJob holds every process of the view (WebView2's browser, GPU and renderer processes too) and kills them all when the broker
// closes it. It carries no UI restrictions: any one of them makes WebView2's renderers exit, and Chromium's own sandbox already
// puts each renderer in a job with all of them.
func newJob(belowNormal bool) (windows.Handle, error) {
	j, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	var ext windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	ext.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if belowNormal {
		// Without a GPU (VMs) Chromium renders in software, and Fleet's page animates while it waits. At normal priority the view
		// kept 4 vCPUs at 100% and starved setup itself: orbit restarted in a loop because osquery's worker took over a minute
		// to start. Not for the prewarm, though: during busy OOBE it then timed out creating WebView2 (0x800705B4). A priority
		// class isn't a UI restriction; those make the renderers exit.
		ext.BasicLimitInformation.LimitFlags |= windows.JOB_OBJECT_LIMIT_PRIORITY_CLASS
		ext.BasicLimitInformation.PriorityClass = windows.BELOW_NORMAL_PRIORITY_CLASS
	}
	if _, err := windows.SetInformationJobObject(j, windows.JobObjectExtendedLimitInformation, ptr(&ext), uint32(unsafe.Sizeof(ext))); err != nil {
		return 0, fmt.Errorf("job limits: %w", err)
	}
	return j, nil
}

type agentState struct {
	Phase string `json:"phase"`
	URL   string `json:"url"` // sign-in phase: the page to show instead of the local QR page
}

func readState() agentState {
	var s agentState
	if b, err := os.ReadFile(filepath.Join(dir, "state.json")); err == nil {
		_ = json.Unmarshal(b, &s)
	}
	return s
}

func fleetURL() string {
	if b, err := os.ReadFile(filepath.Join(dir, "fleet-url.txt")); err == nil && strings.TrimSpace(string(b)) != "" {
		return strings.TrimRight(strings.TrimSpace(string(b)), "/")
	}
	return defaultFleetURL
}

// prepareWebDir makes web\ readable by the view's logon session only (plus SYSTEM and Administrators).
func prepareWebDir(sid *windows.SID) error {
	if err := os.MkdirAll(webDir, 0o755); err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString(fmt.Sprintf("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FR;;;%s)", sid.String()))
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(webDir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

type viewState struct {
	Phase string `json:"phase"`
	URL   string `json:"url"`
}

func publish(st agentState) {
	phase := st.Phase
	vs := viewState{Phase: phase, URL: signinURL}
	if phase == "signin" && strings.HasPrefix(st.URL, fleetURL()+"/") {
		vs.URL = st.URL
	}
	if phase == "setup" {
		if b, err := os.ReadFile(orbitToken); err == nil {
			vs.URL = fleetURL() + "/device/" + strings.TrimSpace(string(b)) + "?setup_only=1"
		}
	}
	b, _ := json.Marshal(vs)
	if old, err := os.ReadFile(filepath.Join(webDir, "view.json")); err == nil && string(old) == string(b) {
		return
	}
	tmp := filepath.Join(webDir, "view.json.tmp")
	if os.WriteFile(tmp, b, 0o644) == nil {
		_ = os.Rename(tmp, filepath.Join(webDir, "view.json"))
		log.Printf("published phase %s", phase)
	}
}

func launchView(t windows.Token, env *uint16, desktop string, job windows.Handle, args ...string) (windows.Handle, error) {
	exe, _ := os.Executable()
	si := &windows.StartupInfo{Desktop: u16(desktop)}
	si.Cb = uint32(unsafe.Sizeof(*si))
	// The view's stdout and stderr (Go panics) go to a file only SYSTEM and Administrators can read.
	sa := windows.SecurityAttributes{InheritHandle: 1}
	sa.Length = uint32(unsafe.Sizeof(sa))
	out, err := windows.CreateFile(u16(filepath.Join(dir, "web-view-stderr.log")), windows.FILE_APPEND_DATA, windows.FILE_SHARE_READ, &sa,
		windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err == nil {
		defer windows.CloseHandle(out)
		si.Flags, si.StdOutput, si.StdErr = windows.STARTF_USESTDHANDLES, out, out
	}
	pi := &windows.ProcessInformation{}
	if err := windows.CreateProcessAsUser(t, nil, u16(strings.Join(append([]string{`"` + exe + `"`, "view"}, args...), " ")), nil, nil, err == nil,
		windows.CREATE_SUSPENDED|windows.CREATE_UNICODE_ENVIRONMENT|windows.CREATE_NO_WINDOW, env, nil, si, pi); err != nil {
		return 0, fmt.Errorf("CreateProcessAsUser: %w", err)
	}
	defer windows.CloseHandle(pi.Thread)
	if err := windows.AssignProcessToJobObject(job, pi.Process); err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		windows.CloseHandle(pi.Process)
		return 0, fmt.Errorf("AssignProcessToJobObject: %w", err)
	}
	_, _ = windows.ResumeThread(pi.Thread)
	log.Printf("view pid %d on %s", pi.ProcessId, desktop)
	return pi.Process, nil
}

func broker(mode string) error {
	start := time.Now()
	runtime.LockOSThread() // SetThreadDesktop and SwitchDesktop act on this thread
	enablePrivileges("SeAssignPrimaryTokenPrivilege", "SeIncreaseQuotaPrivilege", "SeBackupPrivilege", "SeRestorePrivilege", "SeTcbPrivilege")
	var session uint32
	_ = windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session)
	log.Printf("broker start, mode %s, session %d, input desktop %s, interactive logon %v, rights winsta 0x%x desktop 0x%x", mode, session,
		inputDesktop(), interactiveLogon, winstaRights, desktopRights)

	pw := newPassword()
	if err := ensureAccount(pw); err != nil {
		return err
	}
	t, err := logonAccount(pw)
	if err != nil {
		return err
	}
	defer t.Close()
	if err := windows.SetTokenInformation(t, windows.TokenSessionId, (*byte)(unsafe.Pointer(&session)), 4); err != nil {
		return fmt.Errorf("set token session: %w", err)
	}
	prof, err := loadProfile(t)
	if err != nil {
		return err
	}
	defer procUnloadUserProfile.Call(uintptr(t), uintptr(prof))
	var env *uint16
	if err := windows.CreateEnvironmentBlock(&env, t, false); err != nil {
		return fmt.Errorf("CreateEnvironmentBlock: %w", err)
	}
	defer windows.DestroyEnvironmentBlock(env)
	sid, err := logonSID(t)
	if err != nil {
		return err
	}
	log.Printf("account logged on (logon SID %s) after %v", sid, time.Since(start).Round(time.Millisecond))
	if err := prepareWebDir(sid); err != nil {
		return fmt.Errorf("web dir: %w", err)
	}
	publish(readState())

	winsta, err := openWinsta()
	if err != nil {
		return err
	}
	defer procCloseWindowStation.Call(uintptr(winsta))
	if err := setAccess(winsta, sid, winstaRights, windows.GRANT_ACCESS); err != nil {
		return fmt.Errorf("winsta0 access: %w", err)
	}
	defer func() { log.Printf("revoke winsta0: %v", setAccess(winsta, sid, 0, windows.REVOKE_ACCESS)) }()

	objects, err := openSessionObjects(session)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(objects)
	// kernel32 opens this directory once per process with DIRECTORY_ALL_ACCESS minus DELETE, WRITE_DAC and WRITE_OWNER, and
	// without all of that it can't create objects. So: query, traverse, create object, create subdirectory and read control.
	if err := setObjectAccess(objects, windows.SE_KERNEL_OBJECT, sid, 0xF|windows.READ_CONTROL, windows.GRANT_ACCESS); err != nil {
		return fmt.Errorf("session objects access: %w", err)
	}
	defer func() {
		log.Printf("revoke session objects: %v", setObjectAccess(objects, windows.SE_KERNEL_OBJECT, sid, 0, windows.REVOKE_ACCESS))
	}()

	job, err := newJob(mode != "prewarm")
	if err != nil {
		return err
	}
	defer windows.CloseHandle(job) // kill on close: ends every process of the view

	desktop := `winsta0\Winlogon`
	var winlogon windows.Handle
	useWinlogon := func() error {
		winlogon, err = openDesktop("Winlogon", windows.READ_CONTROL|windows.WRITE_DAC)
		if err != nil {
			return err
		}
		if err := setAccess(winlogon, sid, desktopRights, windows.GRANT_ACCESS); err != nil {
			return fmt.Errorf("Winlogon desktop access: %w", err)
		}
		desktop = `winsta0\Winlogon`
		return nil
	}
	defer func() {
		if winlogon != 0 {
			log.Printf("revoke Winlogon desktop: %v", setAccess(winlogon, sid, 0, windows.REVOKE_ACCESS))
			procCloseDesktop.Call(uintptr(winlogon))
		}
	}()

	var proc windows.Handle
	if mode == "prewarm" {
		// Run the view once on an invisible desktop while Windows setup is still on screen, so that at the sign-in screen the
		// WebView2 runtime's files are already read (and scanned) and the user data folder exists.
		own, err := createDesktop(sid)
		if err != nil {
			return err
		}
		defer procCloseDesktop.Call(uintptr(own))
		if proc, err = launchView(t, env, `winsta0\`+desktopName, job, "prewarm"); err != nil {
			return err
		}
		ev, _ := windows.WaitForSingleObject(proc, 180000)
		var code uint32
		_ = windows.GetExitCodeProcess(proc, &code)
		windows.CloseHandle(proc)
		log.Printf("prewarm: view exited with %d (wait result %d) after %v", code, ev, time.Since(start).Round(time.Millisecond))
		return nil
	}
	if mode == "separate" || mode == "auto" {
		own, err := createDesktop(sid)
		if err != nil {
			return err
		}
		defer procCloseDesktop.Call(uintptr(own))
		if proc, err = launchView(t, env, `winsta0\`+desktopName, job); err != nil {
			return err
		}
		// SetThreadDesktop needs a thread without windows or hooks, so switch from a new locked thread.
		var r1, r2 uintptr
		var e1, e2 error
		done := make(chan struct{})
		go func() {
			runtime.LockOSThread()
			r1, _, e1 = procSetThreadDesktop.Call(uintptr(own))
			r2, _, e2 = procSwitchDesktop.Call(uintptr(own))
			close(done)
		}()
		<-done
		log.Printf("separate desktop: SetThreadDesktop=%d (%v) SwitchDesktop=%d (%v); input desktop now %s", r1, e1, r2, e2, inputDesktop())
		if r2 != 0 {
			desktop = `winsta0\` + desktopName
			defer func() {
				if back, err := openDesktop("Winlogon", 0x100 /* DESKTOP_SWITCHDESKTOP */); err == nil {
					r, _, e := procSwitchDesktop.Call(uintptr(back))
					log.Printf("switch back to Winlogon: %d (%v)", r, e)
					procCloseDesktop.Call(uintptr(back))
				}
			}()
		}
		if r2 == 0 && mode == "auto" {
			_ = windows.TerminateJobObject(job, 1)
			windows.CloseHandle(proc)
			proc = 0
			if job, err = newJob(true); err != nil {
				return err
			}
		} else if r2 == 0 {
			return errors.New("SwitchDesktop failed")
		}
	}
	if proc == 0 {
		if err := useWinlogon(); err != nil {
			return err
		}
		if proc, err = launchView(t, env, desktop, job); err != nil {
			return err
		}
	}

	launches := 1
	for {
		st := readState()
		if st.Phase != "signin" && st.Phase != "setup" {
			log.Printf("agent phase %q: closing", st.Phase)
			break
		}
		publish(st)
		if ev, _ := windows.WaitForSingleObject(proc, 250); ev == windows.WAIT_OBJECT_0 {
			var code uint32
			_ = windows.GetExitCodeProcess(proc, &code)
			windows.CloseHandle(proc)
			if launches >= 5 {
				return fmt.Errorf("view exited with %d, giving up", code)
			}
			log.Printf("view exited with %d, relaunching", code)
			if proc, err = launchView(t, env, desktop, job); err != nil {
				return err
			}
			launches++
		}
	}
	_ = windows.TerminateJobObject(job, 0)
	_, _ = windows.WaitForSingleObject(proc, 5000)
	windows.CloseHandle(proc)
	log.Printf("view ended")
	// LogonUI drops back to its lock screen while the view covers it. Lift it, so the end user sees the password fields
	// rather than a clock they have to dismiss.
	if err := dismissLockScreen("ctrl"); err != nil {
		log.Printf("dismiss lock screen: %v", err)
	}
	return nil
}

// keybdInput mirrors INPUT with a KEYBDINPUT (64-bit layout, 40 bytes); mouseInput mirrors INPUT with a MOUSEINPUT.
type keybdInput struct {
	typ      uint32
	_        uint32
	vk, scan uint16
	flags    uint32
	time     uint32
	_        uint32
	extra    uintptr
	_        [8]byte
}

type mouseInput struct {
	typ               uint32
	_                 uint32
	dx, dy            int32
	data, flags, time uint32
	extra             uintptr
}

// dismissLockScreen sends one key press (or a click in the top left corner) to the sign-in desktop, which must be the
// caller's desktop and the input desktop. A key that types nothing and activates nothing: Ctrl by default (LogonUI ignores Shift).
func dismissLockScreen(key string) error {
	vks := map[string]uint16{"shift": 0x10, "ctrl": 0x11, "space": 0x20, "esc": 0x1B, "enter": 0x0D}
	var n uintptr
	var e error
	if key == "click" {
		const move, abs, down, up = 0x1, 0x8000, 0x2, 0x4
		in := []mouseInput{{typ: 0, dx: 300, dy: 300, flags: move | abs}, {typ: 0, flags: down}, {typ: 0, flags: up}}
		n, _, e = procSendInput.Call(uintptr(len(in)), ptr(&in[0]), unsafe.Sizeof(in[0]))
	} else {
		vk, ok := vks[key]
		if !ok {
			return fmt.Errorf("unknown key %q", key)
		}
		in := []keybdInput{{typ: 1, vk: vk}, {typ: 1, vk: vk, flags: 0x2 /* KEYEVENTF_KEYUP */}}
		n, _, e = procSendInput.Call(uintptr(len(in)), ptr(&in[0]), unsafe.Sizeof(in[0]))
	}
	log.Printf("dismiss lock screen with %s: SendInput sent %d events (%v), input desktop %s", key, n, e, inputDesktop())
	if n == 0 {
		return e
	}
	return nil
}

// ---------------------------------------------------------------------------------------------------------------------
// The view
// ---------------------------------------------------------------------------------------------------------------------

// comHandler is a minimal COM event handler (IUnknown + Invoke) for WebView2 events go-webview2 doesn't wrap.
type comHandler struct {
	vtbl *[4]uintptr
	fn   func(sender, args uintptr)
}

var (
	handlers    []*comHandler // referenced by WebView2; Go's GC doesn't move heap objects
	handlerVtbl = [4]uintptr{
		windows.NewCallback(func(this, iid, out uintptr) uintptr { *(*uintptr)(unsafe.Pointer(out)) = 0; return 0x80004002 }),
		windows.NewCallback(func(this uintptr) uintptr { return 1 }),
		windows.NewCallback(func(this uintptr) uintptr { return 1 }),
		windows.NewCallback(func(this *comHandler, sender, args uintptr) uintptr { this.fn(sender, args); return 0 }),
	}
)

func newHandler(fn func(sender, args uintptr)) uintptr {
	h := &comHandler{vtbl: &handlerVtbl, fn: fn}
	handlers = append(handlers, h)
	return uintptr(unsafe.Pointer(h))
}

func comCall(obj uintptr, index int, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(unsafe.Pointer(obj))
	fn := *(*uintptr)(unsafe.Pointer(vtbl + uintptr(index)*unsafe.Sizeof(uintptr(0))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{obj}, args...)...)
	return r
}

func comString(obj uintptr, index int) string {
	var p *uint16
	comCall(obj, index, ptr(&p))
	if p == nil {
		return ""
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(p))
	return windows.UTF16PtrToString(p)
}

// ICoreWebView2 vtable slots (WebView2.h order) and event-args slots used below.
const (
	addNavigationStarting      = 7
	addFrameNavigationStarting = 17
	addProcessFailed           = 25
	addNewWindowRequested      = 44
	addWindowCloseRequested    = 59
	addDownloadStarting        = 75 // ICoreWebView2_4
	argsURI                    = 3  // NavigationStarting and NewWindowRequested args: get_Uri
	navArgsPutCancel           = 8
	newWindowArgsPutHandled    = 6
	downloadArgsPutCancel      = 5
)

// guard runs before any page script in every frame: no print dialog, no file pickers (either could open a file dialog,
// a way out of the browser), and messages to the host when Fleet's setup component renders (timing) and when it's complete.
const guard = `(() => {
  const nothing = () => undefined;
  try { window.print = nothing; } catch (e) {}
  for (const f of ['showOpenFilePicker', 'showSaveFilePicker', 'showDirectoryPicker']) {
    try { Object.defineProperty(window, f, { value: undefined }); } catch (e) {}
  }
  try { HTMLInputElement.prototype.showPicker = nothing; } catch (e) {}
  document.addEventListener('click', (e) => {
    const t = e.target;
    if (t && t.closest && t.closest('input[type=file]')) { e.preventDefault(); e.stopImmediatePropagation(); }
  }, true);
  if (window.top === window && location.hostname !== 'fleet-setup.local') {
    new MutationObserver((_, o) => {
      const app = document.getElementById('app');
      if (app && app.querySelector('button, input, form')) { window.chrome.webview.postMessage('fleet page rendered'); o.disconnect(); }
    }).observe(document, { subtree: true, childList: true });
  }
  if (window.top === window) {
    let rendered = false;
    new MutationObserver((_, o) => {
      const page = document.querySelector('[class*="setting-up-your-device"]');
      if (!page) return;
      if (!rendered) { rendered = true; window.chrome.webview.postMessage('setup page rendered'); }
      // Fleet's page says so once every step finished; the agent waits for this before closing the window.
      if (page.innerText.includes('Configuration complete') && !page.innerText.includes('No setup steps')) {
        window.chrome.webview.postMessage('setup complete'); o.disconnect();
      }
    }).observe(document, { subtree: true, childList: true, characterData: true });
  }
})();`

var (
	chromium   *edge.Chromium
	viewHwnd   uintptr
	pendingNav string // navigated to from the message loop (WM_APP), not from inside a WebView2 event handler
	current    string
	allowed    []string
	viewStart  time.Time
	seenOrigin = map[string]bool{}
)

func isAllowed(uri string) bool {
	if uri == "about:blank" {
		return true
	}
	for _, a := range allowed {
		if strings.HasPrefix(uri, a) {
			return true
		}
	}
	return false
}

func poll() {
	var vs viewState
	b, err := os.ReadFile(filepath.Join(webDir, "view.json"))
	if err != nil || json.Unmarshal(b, &vs) != nil || vs.URL == "" || vs.URL == current {
		return
	}
	if !isAllowed(vs.URL) {
		log.Printf("refusing to open %s", vs.URL)
		return
	}
	current = vs.URL
	log.Printf("phase %s: navigate %s (t=%v)", vs.Phase, vs.URL, time.Since(viewStart).Round(time.Millisecond))
	chromium.Navigate(vs.URL)
}

func wndProc(hwnd, msg, wp, lp uintptr) uintptr {
	switch msg {
	case 0x0010: // WM_CLOSE
		log.Printf("WM_CLOSE ignored")
		return 0
	case 0x0112: // WM_SYSCOMMAND
		if wp&0xFFF0 == 0xF060 { // SC_CLOSE
			log.Printf("SC_CLOSE ignored")
			return 0
		}
	case 0x0005: // WM_SIZE
		if chromium != nil {
			chromium.Resize()
		}
	case 0x0113: // WM_TIMER
		poll()
		return 0
	case 0x8000: // WM_APP
		if pendingNav != "" {
			log.Printf("navigate %s (t=%v)", pendingNav, time.Since(viewStart).Round(time.Millisecond))
			chromium.Navigate(pendingNav)
			pendingNav = ""
		}
		return 0
	case 0x0002: // WM_DESTROY
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, msg, wp, lp)
	return r
}

type wndClassEx struct {
	size, style                        uint32
	wndProc                            uintptr
	clsExtra, wndExtra                 int32
	instance, icon, cursor, background uintptr
	menuName, className                *uint16
	iconSm                             uintptr
}

type msg struct {
	hwnd             uintptr
	message          uint32
	wParam, lParam   uintptr
	time             uint32
	ptX, ptY, unused int32
}

func view() error {
	viewStart = time.Now()
	runtime.LockOSThread()
	base := filepath.Join(os.Getenv("LOCALAPPDATA"), "FleetSetup")
	_ = os.MkdirAll(base, 0o700)
	setupLog(filepath.Join(base, "view.log"))
	prewarm := len(os.Args) > 2 && os.Args[2] == "prewarm"
	log.Printf("view start as %s (prewarm %v)", os.Getenv("USERNAME"), prewarm)
	complete := filepath.Join(base, "complete") // the agent waits for this before it closes the window
	_ = os.Remove(complete)
	signedIn := filepath.Join(base, "signed-in") // the agent restarts orbit when it sees this, so orbit enrolls now
	_ = os.Remove(signedIn)
	if prewarm {
		time.AfterFunc(150*time.Second, func() { log.Printf("prewarm: timed out"); os.Exit(4) })
	}
	allowed = []string{fleetURL() + "/", "https://" + virtualHost + "/"}

	cls := u16("FleetSetupWeb")
	cursor, _, _ := procLoadCursorW.Call(0, 32512 /* IDC_ARROW */)
	wc := wndClassEx{wndProc: windows.NewCallback(wndProc), cursor: cursor, background: 0, className: cls}
	wc.size = uint32(unsafe.Sizeof(wc))
	if r, _, e := procRegisterClassExW.Call(ptr(&wc)); r == 0 {
		return fmt.Errorf("RegisterClassEx: %w", e)
	}
	w, _, _ := procGetSystemMetrics.Call(0)
	h, _, _ := procGetSystemMetrics.Call(1)
	hwnd, _, e := procCreateWindowExW.Call(0x8 /* WS_EX_TOPMOST */, uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(u16("Fleet"))),
		0x80000000|0x10000000 /* WS_POPUP|WS_VISIBLE */, 0, 0, w, h, 0, 0, 0, 0)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowEx: %w", e)
	}
	_, _, _ = procSetForegroundWindow.Call(hwnd)
	viewHwnd = hwnd

	if b, err := os.ReadFile(filepath.Join(dir, "browser-args.txt")); err == nil { // rig only: extra Chromium flags
		_ = os.Setenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS", strings.TrimSpace(string(b)))
		log.Printf("browser args: %s", strings.TrimSpace(string(b)))
	}
	chromium = edge.NewChromium()
	chromium.DataPath = filepath.Join(base, "WebView2")
	chromium.SetGlobalPermission(edge.CoreWebView2PermissionStateDeny)
	// Browser accelerators are off (settings below). Of the keys that still reach this event, let through only what a
	// page needs to be keyboard-accessible; Ctrl and Alt combinations and function keys (F1 opens help) are dropped.
	chromium.AcceleratorKeyCallback = func(vk uint) bool {
		ctrl, _, _ := procGetKeyState.Call(0x11)
		alt, _, _ := procGetKeyState.Call(0x12)
		modified := int16(ctrl) < 0 || int16(alt) < 0
		switch {
		case !modified && (vk == 0x09 || vk == 0x0D || vk == 0x20 || (vk >= 0x25 && vk <= 0x28)): // Tab Enter Space arrows
			return false
		case !modified && (vk == 0x08 || vk == 0x2E || vk == 0x24 || vk == 0x23 || vk == 0x10 || vk == 0xA0 || vk == 0xA1 || vk == 0x14 || vk == 0x1B):
			return false // editing a sign-in form: Backspace Delete Home End Shift Caps Lock Esc
		default:
			log.Printf("key 0x%x blocked (ctrl/alt %v)", vk, modified)
			return true
		}
	}
	chromium.MessageCallback = func(m string) {
		log.Printf("page: %s (t=%v)", m, time.Since(viewStart).Round(time.Millisecond))
		switch {
		case prewarm && m == "sign-in page rendered":
			// Load Fleet's frontend once too, so its bundle is in the HTTP cache at the sign-in screen.
			pendingNav = fleetURL() + "/login"
			_, _, _ = procPostMessageW.Call(viewHwnd, 0x8000, 0, 0)
		case prewarm && m == "fleet page rendered":
			os.Exit(0)
		case m == "setup complete":
			_ = os.WriteFile(complete, nil, 0o644)
		}
	}
	chromium.NavigationCompletedCallback = func(_ *edge.ICoreWebView2, _ *edge.ICoreWebView2NavigationCompletedEventArgs) {
		log.Printf("navigation completed (t=%v)", time.Since(viewStart).Round(time.Millisecond))
	}
	chromium.WebResourceRequestedCallback = func(req *edge.ICoreWebView2WebResourceRequest, _ *edge.ICoreWebView2WebResourceRequestedEventArgs) {
		uri, _ := req.GetUri()
		if !isAllowed(uri) {
			origin := uri
			if i := strings.Index(uri[min(len(uri), 8):], "/"); i >= 0 {
				origin = uri[:8+i]
			}
			if !seenOrigin[origin] {
				seenOrigin[origin] = true
				log.Printf("page loads a resource from another origin: %s", origin)
			}
		}
	}
	if !chromium.Embed(hwnd) {
		return errors.New("WebView2 embed failed")
	}
	log.Printf("WebView2 ready (t=%v)", time.Since(viewStart).Round(time.Millisecond))
	chromium.Resize()
	if s, err := chromium.GetSettings(); err == nil {
		_ = s.PutAreDevToolsEnabled(false)
		_ = s.PutAreDefaultContextMenusEnabled(false)
		_ = s.PutIsStatusBarEnabled(false)
		_ = s.PutIsZoomControlEnabled(false)
		_ = s.PutAreDefaultScriptDialogsEnabled(false)
		_ = s.PutAreHostObjectsAllowed(false)
		_ = s.PutAreBrowserAcceleratorKeysEnabled(false)
		_ = s.PutIsPinchZoomEnabled(false)
		_ = s.PutIsSwipeNavigationEnabled(false)
	}
	wv := uintptr(unsafe.Pointer(chromium.WebView()))
	var token int64
	navFilter := func(kind string) uintptr {
		return newHandler(func(_, args uintptr) {
			uri := comString(args, argsURI)
			switch {
			case !isAllowed(uri):
				comCall(args, navArgsPutCancel, 1)
				log.Printf("%s blocked: %s", kind, uri)
			case kind == "navigation" && strings.HasPrefix(uri, fleetURL()+"/mdm/sso/callback") && !strings.Contains(uri, "error"):
				// Fleet's page says "You may now close this window". Show our own until orbit enrolls and the agent moves on.
				comCall(args, navArgsPutCancel, 1)
				log.Printf("IdP sign-in done: %s (t=%v)", uri, time.Since(viewStart).Round(time.Millisecond))
				_ = os.WriteFile(signedIn, nil, 0o644)
				pendingNav = signedInURL
				_, _, _ = procPostMessageW.Call(viewHwnd, 0x8000, 0, 0)
			default:
				log.Printf("%s: %s (t=%v)", kind, uri, time.Since(viewStart).Round(time.Millisecond))
			}
		})
	}
	comCall(wv, addNavigationStarting, navFilter("navigation"), ptr(&token))
	comCall(wv, addFrameNavigationStarting, navFilter("frame navigation"), ptr(&token))
	comCall(wv, addNewWindowRequested, newHandler(func(_, args uintptr) {
		comCall(args, newWindowArgsPutHandled, 1)
		log.Printf("new window blocked: %s", comString(args, argsURI))
	}), ptr(&token))
	comCall(wv, addWindowCloseRequested, newHandler(func(_, _ uintptr) { log.Printf("window.close() ignored") }), ptr(&token))
	comCall(wv, addProcessFailed, newHandler(func(_, args uintptr) {
		var kind int32
		comCall(args, 3, ptr(&kind))
		log.Printf("WebView2 process failed, kind %d", kind)
		if kind == 0 { // the browser process exited: let the broker relaunch the view
			os.Exit(3)
		}
	}), ptr(&token))
	iid4, _ := windows.GUIDFromString("{20D02D59-6DF2-42DC-BD06-F98A694B1302}")
	var wv4 uintptr
	if comCall(wv, 0, ptr(&iid4), ptr(&wv4)); wv4 != 0 {
		comCall(wv4, addDownloadStarting, newHandler(func(_, args uintptr) {
			comCall(args, downloadArgsPutCancel, 1)
			log.Printf("download blocked")
		}), ptr(&token))
	} else {
		log.Printf("ICoreWebView2_4 unavailable: downloads not blocked")
	}
	chromium.AddWebResourceRequestedFilter("*", edge.COREWEBVIEW2_WEB_RESOURCE_CONTEXT_ALL)
	if v3 := chromium.GetICoreWebView2_3(); v3 != nil {
		if err := v3.SetVirtualHostNameToFolderMapping(virtualHost, uiDir, edge.COREWEBVIEW2_HOST_RESOURCE_ACCESS_KIND_DENY_CORS); err != nil {
			log.Printf("virtual host: %v", err)
		}
	}
	chromium.Init(guard)
	poll()
	_, _, _ = procSetTimer.Call(hwnd, 1, 500, 0)
	chromium.Focus()

	var m msg
	for {
		r, _, _ := procGetMessageW.Call(ptr(&m), 0, 0, 0)
		if r == 0 || int32(r) == -1 {
			break
		}
		_, _, _ = procTranslateMessage.Call(ptr(&m))
		_, _, _ = procDispatchMessageW.Call(ptr(&m))
	}
	return nil
}
