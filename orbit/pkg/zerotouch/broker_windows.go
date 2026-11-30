//go:build windows

package zerotouch

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"
	"unsafe"

	"github.com/rs/zerolog/log"
	"golang.org/x/sys/windows"
)

var (
	moduser32 = windows.NewLazySystemDLL("user32.dll")
	modntdll  = windows.NewLazySystemDLL("ntdll.dll")

	procOpenWindowStationW    = moduser32.NewProc("OpenWindowStationW")
	procCloseWindowStation    = moduser32.NewProc("CloseWindowStation")
	procOpenDesktopW          = moduser32.NewProc("OpenDesktopW")
	procCreateDesktopW        = moduser32.NewProc("CreateDesktopW")
	procCloseDesktop          = moduser32.NewProc("CloseDesktop")
	procSendInput             = moduser32.NewProc("SendInput")
	procNtOpenDirectoryObject = modntdll.NewProc("NtOpenDirectoryObject")
)

// What the view's logon session may do on the window station and the sign-in desktop: the minimum WebView2 runs with.
// Window station: read attributes, global atoms and exit Windows (without WINSTA_EXITWINDOWS user32 fails to initialize in
// the process). Desktop: create and use windows and menus, enumerate; no hooks or journaling (keyloggers), no switching
// desktops.
const (
	viewWinstaRights  windows.ACCESS_MASK = 0x2 | 0x20 | 0x40 | windows.READ_CONTROL
	viewDesktopRights windows.ACCESS_MASK = 0x1 | 0x2 | 0x4 | 0x40 | 0x80 | windows.READ_CONTROL
	// Query, traverse, create object, create subdirectory: kernel32 opens the session's named-object directory with this
	// much, and Chromium needs a named mutex for its profile lock.
	viewSessionObjectRights windows.ACCESS_MASK = 0xF | windows.READ_CONTROL

	prewarmDesktopName = "FleetSignIn"
	maxViewLaunches    = 5
	prewarmTimeout     = 4 * time.Minute
	maxViewLogSize     = 1 << 20
)

// RunBroker runs the sign-in screen's web view as the hidden view account, on the sign-in desktop of the session it was
// started in, until fleetd's sign-in state leaves the phases that show it. fleetd starts it as SYSTEM in the console
// session (see startOnSignInDesktop).
func RunBroker(opts BrokerOptions) error {
	runtime.LockOSThread() // window station, desktop and input calls act on this thread
	enablePrivileges("SeAssignPrimaryTokenPrivilege", "SeIncreaseQuotaPrivilege", "SeBackupPrivilege", "SeRestorePrivilege",
		"SeTcbPrivilege")
	dir := filepath.Join(opts.RootDir, dirName)

	// A broker left from before fleetd restarted may still run the view; the new one waits for it rather than showing a
	// second view and resetting the view account's password under it.
	unlock, err := lockBroker(func() bool { return opts.Prewarm || brokerShowsView(dir) })
	if err != nil || unlock == nil {
		return err
	}
	defer unlock()

	var session uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session); err != nil {
		return fmt.Errorf("get session: %w", err)
	}

	password, err := newViewPassword()
	if err != nil {
		return err
	}
	if err := ensureViewAccount(password); err != nil {
		return err
	}
	token, err := logonViewAccount(password)
	if err != nil {
		return err
	}
	defer token.Close()
	if err := windows.SetTokenInformation(token, windows.TokenSessionId, (*byte)(unsafe.Pointer(&session)), 4); err != nil {
		return fmt.Errorf("set view token session: %w", err)
	}
	profile, err := loadViewProfile(token)
	if err != nil {
		return err
	}
	defer unloadViewProfile(token, profile)
	var env *uint16
	if err := windows.CreateEnvironmentBlock(&env, token, false); err != nil {
		return fmt.Errorf("CreateEnvironmentBlock: %w", err)
	}
	defer windows.DestroyEnvironmentBlock(env) //nolint:errcheck
	logonSID, err := tokenLogonSID(token)
	if err != nil {
		return err
	}

	// Each grant goes to this logon session only and is revoked when the broker exits.
	viewDir := filepath.Join(dir, ViewDir)
	if err := secureDir(viewDir, logonSID); err != nil {
		return fmt.Errorf("secure view directory: %w", err)
	}
	winsta, err := openObject(procOpenWindowStationW, "winsta0")
	if err != nil {
		return err
	}
	defer procCloseWindowStation.Call(uintptr(winsta)) //nolint:errcheck
	revokeWinsta, err := grant(winsta, windows.SE_WINDOW_OBJECT, logonSID, viewWinstaRights)
	if err != nil {
		return fmt.Errorf("grant window station: %w", err)
	}
	defer revokeWinsta()
	objects, err := openSessionObjects(session)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(objects) //nolint:errcheck
	revokeObjects, err := grant(objects, windows.SE_KERNEL_OBJECT, logonSID, viewSessionObjectRights)
	if err != nil {
		return fmt.Errorf("grant session objects: %w", err)
	}
	defer revokeObjects()

	// The prewarm runs at normal priority: below normal, creating WebView2 timed out during busy Windows setup. At the sign-in
	// screen the view runs below normal, or on a machine without a GPU its software rendering starves setup itself.
	job, err := newViewJob(!opts.Prewarm)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(job) //nolint:errcheck // closing it ends every process of the view

	stderr := filepath.Join(dir, "view.log")
	if fi, err := os.Stat(stderr); err == nil && fi.Size() > maxViewLogSize {
		_ = os.Remove(stderr)
	}
	if opts.Prewarm {
		desktop, err := createPrewarmDesktop(logonSID)
		if err != nil {
			return err
		}
		defer procCloseDesktop.Call(uintptr(desktop)) //nolint:errcheck
		proc, err := launchView(token, env, `winsta0\`+prewarmDesktopName, job, stderr, opts.ViewPath, "--prewarm", opts.PrewarmURL)
		if err != nil {
			return err
		}
		defer windows.CloseHandle(proc) //nolint:errcheck
		ev, _ := windows.WaitForSingleObject(proc, uint32(prewarmTimeout.Milliseconds()))
		if ev != windows.WAIT_OBJECT_0 {
			// Its browser processes hold the view's profile, which is unloaded on return.
			_ = windows.TerminateJobObject(job, 0)
			_, _ = windows.WaitForSingleObject(proc, 5000)
		}
		var code uint32
		_ = windows.GetExitCodeProcess(proc, &code)
		// Best effort: a failed prewarm only makes the sign-in page show up later.
		log.Info().Uint32("wait_result", ev).Uint32("exit_code", code).Msg("windows zero-touch: view prewarmed")
		return nil
	}

	desktop, err := openObject(procOpenDesktopW, "Winlogon")
	if err != nil {
		return err
	}
	defer procCloseDesktop.Call(uintptr(desktop)) //nolint:errcheck
	revokeDesktop, err := grant(desktop, windows.SE_WINDOW_OBJECT, logonSID, viewDesktopRights)
	if err != nil {
		return fmt.Errorf("grant sign-in desktop: %w", err)
	}
	defer revokeDesktop()

	viewConfig := filepath.Join(viewDir, ViewConfigFile)
	launch := func() (windows.Handle, error) {
		return launchView(token, env, `winsta0\Winlogon`, job, stderr, opts.ViewPath, "--config", viewConfig)
	}
	proc, err := launch()
	if err != nil {
		return err
	}
	launches := 1
	for brokerShowsView(dir) {
		if ev, _ := windows.WaitForSingleObject(proc, 500); ev != windows.WAIT_OBJECT_0 {
			continue
		}
		var code uint32
		_ = windows.GetExitCodeProcess(proc, &code)
		windows.CloseHandle(proc) //nolint:errcheck
		proc = 0
		// It exited because fleetd asked it to close: not a failure to restart from.
		if !brokerShowsView(dir) {
			break
		}
		if launches >= maxViewLaunches {
			return fmt.Errorf("view exited with %d, giving up", code)
		}
		log.Info().Uint32("exit_code", code).Msg("windows zero-touch: view exited, starting it again")
		if proc, err = launch(); err != nil {
			return err
		}
		launches++
	}
	_ = windows.TerminateJobObject(job, 0)
	if proc != 0 {
		_, _ = windows.WaitForSingleObject(proc, 5000)
		windows.CloseHandle(proc) //nolint:errcheck
	}

	// LogonUI goes back to its lock screen while the view covers it. Lift it, so the end user lands on the password
	// fields rather than on a clock.
	if readSignInPhase(dir) == PhaseReady {
		if err := pressCtrl(); err != nil {
			log.Error().Err(err).Msg("windows zero-touch: lift the lock screen")
		}
	}
	return nil
}

// lockBroker takes the machine-wide broker lock, waiting while wait returns true. It returns a nil unlock function if
// it stopped waiting. It must be called on a locked OS thread: a mutex belongs to the thread that took it.
func lockBroker(wait func() bool) (func(), error) {
	name, err := windows.UTF16PtrFromString(`Global\FleetWindowsSignInBroker`)
	if err != nil {
		return nil, err
	}
	m, err := windows.CreateMutex(nil, false, name)
	if err != nil && !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return nil, fmt.Errorf("create broker lock: %w", err)
	}
	for {
		ev, err := windows.WaitForSingleObject(m, 1000)
		switch {
		case err != nil:
			windows.CloseHandle(m) //nolint:errcheck
			return nil, fmt.Errorf("wait for broker lock: %w", err)
		case ev == windows.WAIT_OBJECT_0 || ev == windows.WAIT_ABANDONED:
			return func() {
				windows.ReleaseMutex(m) //nolint:errcheck
				windows.CloseHandle(m)  //nolint:errcheck
			}, nil
		case !wait():
			windows.CloseHandle(m) //nolint:errcheck
			return nil, nil
		}
		log.Debug().Msg("windows zero-touch: waiting for the previous sign-in broker")
	}
}

// brokerShowsView reports whether fleetd still wants the view on the sign-in screen.
func brokerShowsView(dir string) bool {
	switch readSignInPhase(dir) {
	case PhaseSignIn, PhaseSetup, PhaseSetupFailed:
		var c ViewConfig
		if b, err := os.ReadFile(filepath.Join(dir, ViewDir, ViewConfigFile)); err == nil && json.Unmarshal(b, &c) == nil {
			return !c.Close
		}
		return true
	}
	return false
}

func readSignInPhase(dir string) Phase {
	var st SignInState
	if b, err := os.ReadFile(filepath.Join(dir, SignInStateFile)); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	return st.Phase
}

func tokenLogonSID(t windows.Token) (*windows.SID, error) {
	groups, err := t.GetTokenGroups()
	if err != nil {
		return nil, err
	}
	for _, g := range groups.AllGroups() {
		if g.Attributes&windows.SE_GROUP_LOGON_ID == windows.SE_GROUP_LOGON_ID {
			return g.Sid.Copy()
		}
	}
	return nil, errors.New("no logon SID in view token")
}

// grant gives one SID access to an object, and returns a function that revokes it.
func grant(h windows.Handle, typ windows.SE_OBJECT_TYPE, sid *windows.SID, mask windows.ACCESS_MASK) (func(), error) {
	if err := setObjectAccess(h, typ, sid, mask, windows.GRANT_ACCESS); err != nil {
		return nil, err
	}
	return func() {
		if err := setObjectAccess(h, typ, sid, 0, windows.REVOKE_ACCESS); err != nil {
			log.Error().Err(err).Msg("windows zero-touch: revoke view access")
		}
	}, nil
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
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: mask, AccessMode: mode, Inheritance: windows.NO_INHERITANCE,
		Trustee: windows.TRUSTEE{
			TrusteeForm: windows.TRUSTEE_IS_SID, TrusteeType: windows.TRUSTEE_IS_WELL_KNOWN_GROUP,
			TrusteeValue: windows.TrusteeValueFromSID(sid),
		},
	}}, dacl)
	if err != nil {
		return fmt.Errorf("ACLFromEntries: %w", err)
	}
	return windows.SetSecurityInfo(h, typ, windows.DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
}

// secureDir makes dir readable and writable by SYSTEM and Administrators only, plus read access for reader if set.
func secureDir(dir string, reader *windows.SID) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	sddl := "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"
	if reader != nil {
		sddl += fmt.Sprintf("(A;OICI;FR;;;%s)", reader.String())
	}
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

func openObject(proc *windows.LazyProc, name string) (windows.Handle, error) {
	var r uintptr
	var e error
	if proc == procOpenWindowStationW {
		r, _, e = proc.Call(uintptr(unsafe.Pointer(utf16Ptr(name))), 0, windows.READ_CONTROL|windows.WRITE_DAC)
	} else {
		r, _, e = proc.Call(uintptr(unsafe.Pointer(utf16Ptr(name))), 0, 0, windows.READ_CONTROL|windows.WRITE_DAC)
	}
	if r == 0 {
		return 0, fmt.Errorf("open %s: %w", name, e)
	}
	return windows.Handle(r), nil
}

// openSessionObjects opens the session's named-object directory (where "Local\" names live). Until a user signs in to
// the session, only SYSTEM can create objects there.
func openSessionObjects(session uint32) (windows.Handle, error) {
	name, err := windows.NewNTUnicodeString(fmt.Sprintf(`\Sessions\%d\BaseNamedObjects`, session))
	if err != nil {
		return 0, err
	}
	oa := windows.OBJECT_ATTRIBUTES{ObjectName: name}
	oa.Length = uint32(unsafe.Sizeof(oa))
	var h windows.Handle
	if st, _, _ := procNtOpenDirectoryObject.Call(uintptr(unsafe.Pointer(&h)), windows.READ_CONTROL|windows.WRITE_DAC, uintptr(unsafe.Pointer(&oa))); st != 0 {
		return 0, fmt.Errorf("NtOpenDirectoryObject: 0x%x", st)
	}
	return h, nil
}

func createPrewarmDesktop(sid *windows.SID) (windows.Handle, error) {
	sd, err := windows.SecurityDescriptorFromString(fmt.Sprintf("D:P(A;;GA;;;SY)(A;;0x%x;;;%s)", viewDesktopRights, sid.String()))
	if err != nil {
		return 0, err
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	r, _, e := procCreateDesktopW.Call(uintptr(unsafe.Pointer(utf16Ptr(prewarmDesktopName))), 0, 0, 0, windows.GENERIC_ALL, uintptr(unsafe.Pointer(&sa)))
	if r == 0 {
		return 0, fmt.Errorf("CreateDesktop: %w", e)
	}
	return windows.Handle(r), nil
}

// newViewJob holds every process of the view (WebView2's browser, GPU and renderer processes too) and ends them all when
// the broker closes it. It has no UI restrictions: any of them makes WebView2's renderers exit, and Chromium's sandbox
// already restricts each renderer.
func newViewJob(belowNormal bool) (windows.Handle, error) {
	j, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	var ext windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	ext.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if belowNormal {
		ext.BasicLimitInformation.LimitFlags |= windows.JOB_OBJECT_LIMIT_PRIORITY_CLASS
		ext.BasicLimitInformation.PriorityClass = windows.BELOW_NORMAL_PRIORITY_CLASS
	}
	if _, err := windows.SetInformationJobObject(j, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&ext)), uint32(unsafe.Sizeof(ext))); err != nil {
		windows.CloseHandle(j) //nolint:errcheck
		return 0, fmt.Errorf("view job limits: %w", err)
	}
	return j, nil
}

func launchView(token windows.Token, env *uint16, desktop string, job windows.Handle, stderrPath, viewPath string, args ...string) (windows.Handle, error) {
	si := &windows.StartupInfo{Desktop: utf16Ptr(desktop)}
	si.Cb = uint32(unsafe.Sizeof(*si))
	// The view's output goes to a file only SYSTEM and Administrators can read.
	sa := windows.SecurityAttributes{InheritHandle: 1}
	sa.Length = uint32(unsafe.Sizeof(sa))
	out, err := windows.CreateFile(utf16Ptr(stderrPath), windows.FILE_APPEND_DATA, windows.FILE_SHARE_READ, &sa,
		windows.OPEN_ALWAYS, windows.FILE_ATTRIBUTE_NORMAL, 0)
	inherit := err == nil
	if inherit {
		defer windows.CloseHandle(out) //nolint:errcheck
		si.Flags, si.StdOutput, si.StdErr = windows.STARTF_USESTDHANDLES, out, out
	}
	cmdline := windows.ComposeCommandLine(append([]string{viewPath}, args...))
	pi := &windows.ProcessInformation{}
	if err := windows.CreateProcessAsUser(token, nil, utf16Ptr(cmdline), nil, nil, inherit,
		windows.CREATE_SUSPENDED|windows.CREATE_UNICODE_ENVIRONMENT|windows.CREATE_NO_WINDOW, env, nil, si, pi); err != nil {
		return 0, fmt.Errorf("start view: %w", err)
	}
	defer windows.CloseHandle(pi.Thread) //nolint:errcheck
	if err := windows.AssignProcessToJobObject(job, pi.Process); err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		windows.CloseHandle(pi.Process) //nolint:errcheck
		return 0, fmt.Errorf("assign view to job: %w", err)
	}
	if _, err := windows.ResumeThread(pi.Thread); err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		windows.CloseHandle(pi.Process) //nolint:errcheck
		return 0, fmt.Errorf("resume view: %w", err)
	}
	log.Info().Uint32("pid", pi.ProcessId).Str("desktop", desktop).Msg("windows zero-touch: view started")
	return pi.Process, nil
}

// keybdInput mirrors INPUT with a KEYBDINPUT (64-bit layout, 40 bytes).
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

// pressCtrl sends one Ctrl key press to the sign-in desktop: it lifts LogonUI's lock screen without typing anything
// (LogonUI ignores Shift).
func pressCtrl() error {
	const vkControl, inputKeyboard, keyEventKeyUp = 0x11, 1, 0x2
	in := []keybdInput{{typ: inputKeyboard, vk: vkControl}, {typ: inputKeyboard, vk: vkControl, flags: keyEventKeyUp}}
	n, _, e := procSendInput.Call(uintptr(len(in)), uintptr(unsafe.Pointer(&in[0])), unsafe.Sizeof(in[0]))
	if n == 0 {
		return fmt.Errorf("SendInput: %w", e)
	}
	return nil
}

// viewPathIn returns the view executable in the extracted components directory.
func viewPathIn(componentsDir string) string {
	return filepath.Join(componentsDir, ViewExecutable)
}
