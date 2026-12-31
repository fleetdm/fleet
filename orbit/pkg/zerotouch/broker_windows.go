//go:build windows

//nolint:gosec // G103: unsafe required for Windows API calls.
package zerotouch

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"
	"unsafe"

	"github.com/rs/zerolog/log"
	"golang.org/x/sys/windows"

	"github.com/fleetdm/fleet/v4/orbit/pkg/zerotouch/unattend"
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
	procRegisterHotKey        = moduser32.NewProc("RegisterHotKey")
	procGetMessageW           = moduser32.NewProc("GetMessageW")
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
	// maxLockScreenLifts bounds the Ctrl presses on the password step: one that failed is tried again, a few times.
	maxLockScreenLifts = 5
	prewarmTimeout     = 4 * time.Minute
	viewExitWait       = 5 * time.Second
	maxViewLogSize     = 1 << 20

	// A view that keeps failing is started again after a growing delay, while the broker keeps listening for Ctrl+Shift+X.
	// One that ran a while before failing starts from the shortest delay again.
	viewRetryMinDelay = 5 * time.Second
	viewRetryMaxDelay = 5 * time.Minute
	viewHealthyRun    = time.Minute

	// A broker that crashed may still hold the hotkey for a moment, while the next one takes over.
	hotkeyRegisterTimeout = 10 * time.Second
)

// RunBroker runs as SYSTEM on the sign-in desktop of the session it was started in: fleetd starts it in the console session
// (see startOnSignInDesktop). It shows the sign-in screen's web view as the hidden view account while fleetd's sign-in state
// asks for it, and listens for Ctrl+Shift+X from the moment the gate is up until the end user signs in. It exits with an
// error if it can't listen, so fleetd starts it again.
func RunBroker(opts BrokerOptions) error {
	runtime.LockOSThread() // window station, desktop and input calls act on this thread
	// SeDebugPrivilege: the view guard opens the view's processes whatever access control they set on themselves.
	enablePrivileges("SeAssignPrimaryTokenPrivilege", "SeIncreaseQuotaPrivilege", "SeBackupPrivilege", "SeRestorePrivilege",
		"SeTcbPrivilege", "SeDebugPrivilege")
	dir := filepath.Join(opts.RootDir, dirName)

	// A broker left from before fleetd restarted may still run the view; the new one waits for it rather than showing a
	// second view and resetting the view account's password under it. Only one of them can hold the hotkey too. The prewarm
	// is best effort, and doesn't wait for a broker that may run until the end user signs in.
	unlock, err := lockBroker(func() bool { return !opts.Prewarm && brokerRuns(dir) })
	if err != nil || unlock == nil {
		return err
	}
	defer unlock()

	if opts.Prewarm {
		// The prewarm holds the lock, so it listens for Ctrl+Shift+X too: the sign-in screen can come up while it runs. Without
		// the hotkey it doesn't run, so that the broker after it can listen.
		hotkey, err := listenForBreakOut(dir)
		if err != nil {
			log.Error().Err(err).Msg("windows zero-touch: listen for Ctrl+Shift+X, skipping the prewarm")
			return nil
		}
		return ignoreBreakOut(runView(dir, opts, hotkey))
	}

	hotkey, err := listenForBreakOut(dir)
	if err != nil {
		return err
	}
	var delay time.Duration
	lockScreenLifted, liftAttempts := false, 0
	for brokerRuns(dir) {
		if brokerShowsView(dir) {
			// The password step comes again after a new IdP sign-in (see heldAgain).
			lockScreenLifted, liftAttempts = false, 0
			started := time.Now()
			if err := runView(dir, opts, hotkey); err != nil {
				switch {
				case errors.Is(err, errBrokeOut):
					return nil
				case errors.Is(err, errHotkeyStopped):
					return err
				}
				if time.Since(started) > viewHealthyRun {
					delay = 0
				}
				delay = min(max(2*delay, viewRetryMinDelay), viewRetryMaxDelay)
				log.Error().Err(err).Dur("retry_in", delay).Msg("windows zero-touch: sign-in view")
				for deadline := time.Now().Add(delay); time.Now().Before(deadline) && brokerShowsView(dir); {
					if err := waitForHotkey(hotkey, 500*time.Millisecond); err != nil {
						return ignoreBreakOut(err)
					}
				}
			} else {
				delay = 0
			}
			continue
		}
		// LogonUI goes back to its lock screen while the view covers it. Lift it, so the end user lands on the password
		// fields rather than on a clock. The password step is LogonUI's, without the view.
		if !lockScreenLifted && liftAttempts < maxLockScreenLifts && readSignInPhase(dir) == PhaseReady {
			liftAttempts++
			if err := pressCtrl(); err != nil {
				log.Error().Err(err).Int("attempt", liftAttempts).Msg("windows zero-touch: lift the lock screen")
			} else {
				lockScreenLifted = true
			}
		}
		if err := waitForHotkey(hotkey, 500*time.Millisecond); err != nil {
			return ignoreBreakOut(err)
		}
	}
	return nil
}

// runView shows the view until fleetd's sign-in state stops asking for it, or runs the prewarm. It returns errBrokeOut once
// someone pressed Ctrl+Shift+X.
func runView(dir string, opts BrokerOptions, hotkey <-chan error) error {
	var session uint32
	if err := windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session); err != nil {
		return fmt.Errorf("get session: %w", err)
	}

	password, err := unattend.NewPassword()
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

	// Each grant goes to this logon session only and is revoked when the view ends.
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
	guard, err := newViewGuard(job, token)
	if err != nil {
		return err
	}
	defer guard.close()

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
		proc, err := launchView(token, env, `winsta0\`+prewarmDesktopName, job, guard, stderr, opts.ViewPath, "--prewarm", opts.PrewarmURL)
		if err != nil {
			return err
		}
		defer windows.CloseHandle(proc) //nolint:errcheck
		var ev uint32
		var hotkeyErr error
		for deadline := time.Now().Add(prewarmTimeout); ; {
			ev, _ = windows.WaitForSingleObject(proc, 500)
			guard.checkProcesses()
			// Also once fleetd took the gate down: it stops a broker that doesn't exit, and that skips the cleanup.
			if ev != uint32(windows.WAIT_TIMEOUT) || time.Now().After(deadline) || readSignInPhase(dir) == PhaseDone {
				break
			}
			select {
			case hotkeyErr = <-hotkey:
			default:
			}
			if hotkeyErr != nil {
				break
			}
		}
		endViewJob(job)
		if hotkeyErr != nil {
			// Ctrl+Shift+X, or it stopped listening: then it ends, so the broker after it gets the lock and listens again.
			return hotkeyErr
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
		return launchView(token, env, `winsta0\Winlogon`, job, guard, stderr, opts.ViewPath, "--config", viewConfig)
	}
	proc, err := launch()
	if err != nil {
		return err
	}
	defer func() {
		endViewJob(job)
		if proc != 0 {
			windows.CloseHandle(proc) //nolint:errcheck
		}
	}()
	launches := 1
	for brokerShowsView(dir) {
		select {
		case err := <-hotkey:
			return err
		default:
		}
		guard.checkProcesses()
		guard.checkWindows()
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
	return nil
}

var (
	// errBrokeOut means someone pressed Ctrl+Shift+X, and the break-out file is written.
	errBrokeOut = errors.New("Ctrl+Shift+X pressed")
	// errHotkeyStopped means the broker no longer listens for Ctrl+Shift+X, so it exits and fleetd starts it again.
	errHotkeyStopped = errors.New("stopped listening for Ctrl+Shift+X")
)

func ignoreBreakOut(err error) error {
	if errors.Is(err, errBrokeOut) {
		return nil
	}
	return err
}

// listenForBreakOut registers Ctrl+Shift+X on the sign-in desktop. When someone presses it, it writes the break-out file,
// whatever the broker's main thread is doing, and sends errBrokeOut on the returned channel. If listening stops, it sends
// that error instead. The hotkey keeps the key from reaching the view or LogonUI, from the lock screen to the password step.
func listenForBreakOut(dir string) (<-chan error, error) {
	events := make(chan error, 1)
	registered := make(chan error, 1)
	go func() {
		// The hotkey belongs to this thread, and its message comes to this thread's queue. The thread ends with the goroutine.
		runtime.LockOSThread()
		const id, modControl, modShift, modNoRepeat, vkX, wmHotkey = 1, 0x2, 0x4, 0x4000, 0x58, 0x0312
		for deadline := time.Now().Add(hotkeyRegisterTimeout); ; {
			r, _, e := procRegisterHotKey.Call(0, id, modControl|modShift|modNoRepeat, vkX)
			if r != 0 {
				break
			}
			if time.Now().After(deadline) {
				registered <- fmt.Errorf("%w: register: %w", errHotkeyStopped, e)
				return
			}
			time.Sleep(500 * time.Millisecond)
		}
		registered <- nil
		var m winMsg
		for {
			if r, _, e := procGetMessageW.Call(uintptr(unsafe.Pointer(&m)), 0, 0, 0); int32(r) <= 0 {
				events <- fmt.Errorf("%w: message loop ended: %w", errHotkeyStopped, e)
				return
			}
			if m.message == wmHotkey && m.wparam == id {
				if err := requestBreakOut(dir); !errors.Is(err, errBrokeOut) {
					events <- fmt.Errorf("%w: %w", errHotkeyStopped, err)
					return
				}
				events <- errBrokeOut
				return
			}
		}
	}()
	if err := <-registered; err != nil {
		return nil, err
	}
	return events, nil
}

// winMsg mirrors MSG (winuser.h).
type winMsg struct {
	hwnd    uintptr
	message uint32
	wparam  uintptr
	lparam  uintptr
	time    uint32
	pt      [2]int32
	private uint32
}

// waitForHotkey waits up to d for the hotkey listener. It returns errBrokeOut after Ctrl+Shift+X, or the listener's error.
func waitForHotkey(hotkey <-chan error, d time.Duration) error {
	select {
	case err := <-hotkey:
		return err
	case <-time.After(d):
		return nil
	}
}

// requestBreakOut tells fleetd that Ctrl+Shift+X was pressed. fleetd takes the gate down; nothing else is needed, so it
// works offline.
func requestBreakOut(dir string) error {
	log.Info().Msg("windows zero-touch: Ctrl+Shift+X pressed")
	if err := os.WriteFile(filepath.Join(dir, BreakOutFile), nil, 0o600); err != nil {
		return fmt.Errorf("write break-out file: %w", err)
	}
	return errBrokeOut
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

// endViewJob ends the view's processes and waits until they exited: its browser processes hold the view account's profile,
// which is unloaded next. The wait stays well under brokerExitWait, after which fleetd stops the broker without its cleanup.
func endViewJob(job windows.Handle) {
	_ = windows.TerminateJobObject(job, 0)
	var info jobAccounting
	for deadline := time.Now().Add(viewExitWait); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		err := windows.QueryInformationJobObject(job, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&info)),
			uint32(unsafe.Sizeof(info)), nil)
		if err != nil {
			log.Error().Err(err).Msg("windows zero-touch: wait for the sign-in view processes")
			return
		}
		if info.activeProcesses == 0 {
			return
		}
	}
	log.Error().Uint32("processes", info.activeProcesses).Msg("windows zero-touch: sign-in view processes still running")
}

// jobAccounting mirrors JOBOBJECT_BASIC_ACCOUNTING_INFORMATION (winnt.h).
type jobAccounting struct {
	totalUserTime, totalKernelTime, thisPeriodUserTime, thisPeriodKernelTime       int64
	totalPageFaultCount, totalProcesses, activeProcesses, totalTerminatedProcesses uint32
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

func launchView(token windows.Token, env *uint16, desktop string, job windows.Handle, guard *viewGuard, stderrPath, viewPath string,
	args ...string,
) (windows.Handle, error) {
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
	if err := guard.allowView(pi.Process); err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		windows.CloseHandle(pi.Process) //nolint:errcheck
		return 0, err
	}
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
	switch n {
	case uintptr(len(in)):
		return nil
	case 1:
		// Only the key-down went in: release Ctrl, or it stays pressed for whatever is typed next.
		_, _, _ = procSendInput.Call(1, uintptr(unsafe.Pointer(&in[1])), unsafe.Sizeof(in[1]))
	}
	return fmt.Errorf("SendInput inserted %d of %d events: %w", n, len(in), e)
}

// viewPathIn returns the view executable in the extracted components directory.
func viewPathIn(componentsDir string) string {
	return filepath.Join(componentsDir, ViewExecutable)
}
