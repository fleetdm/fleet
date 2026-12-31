//go:build windows

//nolint:gosec // G103: unsafe required for Windows API calls.
package zerotouch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"debug/pe"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/fleetdm/fleet/v4/orbit/pkg/constant"
	"github.com/fleetdm/fleet/v4/orbit/pkg/keepawake"
	"github.com/fleetdm/fleet/v4/orbit/pkg/windows/windowsmdm"
	"github.com/rs/zerolog/log"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc/mgr"
)

// CredentialProviderCLSID is the COM class of Fleet's credential provider and its filter (one class, both interfaces).
const CredentialProviderCLSID = constant.WindowsCredentialProviderCLSID

const (
	credentialProvidersKey       = `SOFTWARE\Microsoft\Windows\CurrentVersion\Authentication\Credential Providers\`
	credentialProviderFiltersKey = `SOFTWARE\Microsoft\Windows\CurrentVersion\Authentication\Credential Provider Filters\`
	clsidKey                     = `SOFTWARE\Classes\CLSID\`
	credentialProviderName       = "Fleet sign-in"
	// The OOBE account Windows signs in with during setup. Windows disables it when setup finishes.
	oobeAccountName = "defaultuser0"
	imageStateKey   = `SOFTWARE\Microsoft\Windows\CurrentVersion\Setup\State`
)

var (
	modkernel32                      = windows.NewLazySystemDLL("kernel32.dll")
	modwtsapi32                      = windows.NewLazySystemDLL("wtsapi32.dll")
	procWTSGetActiveConsoleSessionId = modkernel32.NewProc("WTSGetActiveConsoleSessionId")
	procWTSQuerySessionInformationW  = modwtsapi32.NewProc("WTSQuerySessionInformationW")
)

// WindowsSystem is the System on Windows.
type WindowsSystem struct {
	// RootDir is fleetd's root directory.
	RootDir string
	// OrbitPath is fleetd's executable, started as the broker.
	OrbitPath string
	// ComponentsDir returns the extracted TUF target directory.
	ComponentsDir func() (string, error)
	// PrewarmURL is loaded once by the view during Windows setup.
	PrewarmURL string

	// staleLogonUI holds the console's LogonUI processes that were already running when this process registered the credential
	// provider. Only they may have missed it. Kept by process ID and start time, so no clock is compared.
	staleLogonUI map[uint32]*staleLogonUI
	// registeredDLL is the file name of the credential provider copy this process registered.
	registeredDLL string
	// mdmEnrollJob ends an MDM enrollment as the setup account when fleetd exits.
	mdmEnrollJob windows.Handle
}

func (s *WindowsSystem) KeepAwake(limit time.Duration) (stop func()) {
	return keepawake.Start("Fleet zero-touch setup is in progress", limit)
}

type staleLogonUI struct {
	created windows.Filetime
	// notLoaded counts the checks in a row that found the credential provider not loaded.
	notLoaded int
}

// staleLogonUIChecks is how many checks in a row must find the credential provider not loaded before LogonUI is ended: one that
// started just before the provider was registered may still load it.
const staleLogonUIChecks = 3

// profilesLogged is per process: fleetd's start decides and runs with separate WindowsSystem values.
var profilesLogged atomic.Bool

var _ System = (*WindowsSystem)(nil)

// webView2ClientKey is the WebView2 runtime's EdgeUpdate registration (Microsoft's documented way to detect it).
const webView2ClientKey = `SOFTWARE\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`

func (s *WindowsSystem) WebViewRuntimeVersion() string {
	var versions []string
	for _, view := range []uint32{registry.WOW64_32KEY, registry.WOW64_64KEY} {
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, webView2ClientKey, registry.QUERY_VALUE|view)
		if err != nil {
			continue
		}
		if pv, _, err := k.GetStringValue("pv"); err == nil {
			versions = append(versions, pv)
		}
		k.Close()
	}
	return newestWebViewVersion(versions)
}

func (s *WindowsSystem) RunsEmulated() (bool, error) {
	if runtime.GOARCH != "amd64" {
		return false, nil
	}
	// An x64 process on Arm isn't WOW64, but the native machine is still reported.
	var processMachine, nativeMachine uint16
	if err := windows.IsWow64Process2(windows.CurrentProcess(), &processMachine, &nativeMachine); err != nil {
		return false, fmt.Errorf("IsWow64Process2: %w", err)
	}
	return nativeMachine == pe.IMAGE_FILE_MACHINE_ARM64, nil
}

func (s *WindowsSystem) KeptUser() (bool, error) {
	return keptUser(!profilesLogged.Swap(true))
}

func (s *WindowsSystem) ResetArmed() (bool, error) {
	b, err := os.ReadFile(filepath.Join(resetDir, resetAnswerName))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil && bytes.Contains(b, []byte(resetMarker)), err
}

func (s *WindowsSystem) ResetPending() (bool, error) {
	if armed, err := s.ResetArmed(); err != nil || !armed {
		return false, err
	}
	return s.SetupAccountExists()
}

func (s *WindowsSystem) SetupAccountExists() (bool, error) {
	return ownAccountExists(SetupAccountName, SetupAccountDescription)
}

func (s *WindowsSystem) ViewAccountExists() (bool, error) {
	return ownAccountExists(ViewAccountName, constant.WindowsSignInViewAccountComment)
}

// ownAccountExists reports whether a local account with this name exists and has the description Fleet gives it.
func ownAccountExists(name, comment string) (bool, error) {
	exists, err := localAccountExists(name)
	if err != nil || !exists {
		return false, err
	}
	return isOwnAccount(name, comment)
}

func (s *WindowsSystem) SetupInProgress() (bool, error) {
	var imageState string
	if sk, err := registry.OpenKey(registry.LOCAL_MACHINE, imageStateKey, registry.QUERY_VALUE); err == nil {
		imageState, _, _ = sk.GetStringValue("ImageState")
		sk.Close()
	}
	return setupInProgress(imageState, setupFlagSet, func() (bool, error) { return localAccountEnabled(oobeAccountName) })
}

// setupFlagSet reports whether one of the registry's Windows setup flags is set.
func setupFlagSet() (bool, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\Setup`, registry.QUERY_VALUE)
	if err != nil {
		return false, err
	}
	defer k.Close()
	for _, name := range []string{"OOBEInProgress", "SystemSetupInProgress"} {
		v, _, err := k.GetIntegerValue(name)
		if err != nil && !errors.Is(err, registry.ErrNotExist) {
			return false, fmt.Errorf("read %s: %w", name, err)
		}
		if v != 0 {
			return true, nil
		}
	}
	return false, nil
}

func (s *WindowsSystem) SignInScreenUp() bool {
	// The setup flags clear while OOBE's own session is still up, and at boot the console is briefly empty with LogonUI
	// running before OOBE signs in. OOBE disables its account when it finishes, so wait for that too.
	if inSetup, err := s.SetupInProgress(); err != nil || inSetup {
		return false
	}
	if enabled, err := localAccountEnabled(oobeAccountName); err != nil || enabled {
		return false
	}
	session := activeConsoleSession()
	return sessionUser(session) == "" && processInSession("LogonUI.exe", session)
}

func (s *WindowsSystem) ConsoleUser() string {
	return sessionUser(activeConsoleSession())
}

func (s *WindowsSystem) InstallCredentialProvider(componentsDir, dir string) error {
	if err := secureDir(dir, nil); err != nil {
		return fmt.Errorf("secure %s: %w", dir, err)
	}
	if err := secureDir(filepath.Join(dir, ViewDir), nil); err != nil {
		return fmt.Errorf("secure view directory: %w", err)
	}
	// LogonUI keeps the DLL loaded, so a copy named after its content is registered: a fleetd update of the TUF target
	// never touches the loaded file.
	src := filepath.Join(componentsDir, CredentialProviderDLL)
	sum, err := fileSHA256(src)
	if err != nil {
		return err
	}
	dll := filepath.Join(dir, strings.TrimSuffix(CredentialProviderDLL, ".dll")+"-"+sum[:12]+".dll")
	switch _, err := os.Stat(dll); {
	case errors.Is(err, os.ErrNotExist):
		if err := copyFile(src, dll); err != nil {
			return fmt.Errorf("copy credential provider: %w", err)
		}
	case err != nil:
		return fmt.Errorf("check credential provider copy: %w", err)
	}

	if err := setDefaultValue(clsidKey+CredentialProviderCLSID, credentialProviderName); err != nil {
		return err
	}
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, clsidKey+CredentialProviderCLSID+`\InprocServer32`, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("register credential provider class: %w", err)
	}
	defer k.Close()
	if err := k.SetStringValue("", dll); err != nil {
		return err
	}
	if err := k.SetStringValue("ThreadingModel", "Apartment"); err != nil {
		return err
	}
	// The filter goes in first: once the provider is registered, nothing else may be offered at the sign-in screen.
	if err := setDefaultValue(credentialProviderFiltersKey+CredentialProviderCLSID, credentialProviderName); err != nil {
		return err
	}
	if err := setDefaultValue(credentialProvidersKey+CredentialProviderCLSID, credentialProviderName); err != nil {
		return err
	}
	pids, err := processesInSession("LogonUI.exe", activeConsoleSession())
	if err != nil {
		return err // registered again on the next step, which lists them again
	}
	s.registeredDLL = filepath.Base(dll)
	s.staleLogonUI = make(map[uint32]*staleLogonUI)
	var startErr error
	for _, pid := range pids {
		// Without its start time it's still checked: a LogonUI that reused its process ID loads the provider anyway.
		created, err := processStartTime(pid)
		if err != nil {
			startErr = err
		}
		s.staleLogonUI[pid] = &staleLogonUI{created: created}
	}
	log.Info().Int("running", len(s.staleLogonUI)).Err(startErr).
		Msg("windows zero-touch: registered the credential provider, noted the sign-in screens already running")
	return nil
}

func (s *WindowsSystem) ReloadSignInScreen() (SignInScreenCheck, error) {
	session := activeConsoleSession()
	if sessionUser(session) != "" {
		return SignInScreenReady, nil
	}
	pids, err := processesInSession("LogonUI.exe", session)
	if err != nil {
		for _, stale := range s.staleLogonUI {
			stale.notLoaded = 0 // only checks in a row count
		}
		return SignInScreenReady, err
	}
	result := SignInScreenReady
	for _, pid := range pids {
		stale := s.staleLogonUI[pid]
		if stale == nil {
			// It started after the credential provider was registered, so it loads it.
			continue
		}
		check, err := reloadLogonUI(pid, session, stale, s.registeredDLL)
		log.Info().Uint32("pid", pid).Int("not_loaded", stale.notLoaded).Int("check", int(check)).Err(err).
			Msg("windows zero-touch: checked a sign-in screen that started before the credential provider was registered")
		if err != nil {
			stale.notLoaded = 0 // only checks in a row count
			return result, err
		}
		if check != SignInScreenStarting {
			delete(s.staleLogonUI, pid)
		}
		result = max(result, check)
	}
	return result, nil
}

func processStartTime(pid uint32) (windows.Filetime, error) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return windows.Filetime{}, err
	}
	defer windows.CloseHandle(h) //nolint:errcheck
	var created, exited, kernel, user windows.Filetime
	err = windows.GetProcessTimes(h, &created, &exited, &kernel, &user)
	return created, err
}

func reloadLogonUI(pid, session uint32, stale *staleLogonUI, registeredDLL string) (SignInScreenCheck, error) {
	// The handle keeps the process ID from being reused until the checks below are done.
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return SignInScreenReady, fmt.Errorf("open LogonUI: %w", err)
	}
	defer windows.CloseHandle(h) //nolint:errcheck
	name, err := processImageName(h)
	if err != nil {
		return SignInScreenReady, err
	}
	var sid uint32
	if !strings.EqualFold(filepath.Base(name), "LogonUI.exe") || windows.ProcessIdToSessionId(pid, &sid) != nil || sid != session {
		return SignInScreenReady, nil
	}
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &created, &exited, &kernel, &user); err != nil {
		return SignInScreenReady, fmt.Errorf("read LogonUI start time: %w", err)
	}
	if stale.created != (windows.Filetime{}) && created != stale.created {
		// The process ID was reused by a LogonUI that started after the credential provider was registered.
		return SignInScreenReady, nil
	}
	// The registered copy, not any copy: after a fleetd update, LogonUI may still have the earlier credential provider loaded.
	loaded, err := moduleLoaded(pid, registeredDLL)
	if err != nil {
		return SignInScreenReady, err
	}
	if loaded {
		return SignInScreenReady, nil
	}
	if stale.notLoaded++; stale.notLoaded < staleLogonUIChecks {
		return SignInScreenStarting, nil
	}
	if sessionUser(session) != "" {
		return SignInScreenReady, nil
	}
	if err := windows.TerminateProcess(h, 1); err != nil {
		return SignInScreenReady, fmt.Errorf("end LogonUI: %w", err)
	}
	return SignInScreenReloaded, nil
}

func processImageName(h windows.Handle) (string, error) {
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return "", fmt.Errorf("read process image name: %w", err)
	}
	return windows.UTF16ToString(buf[:n]), nil
}

func (s *WindowsSystem) RemoveCredentialProvider() error {
	// The provider goes first: with it gone, the filter has nothing to keep the sign-in screen for.
	for _, path := range []string{
		credentialProvidersKey + CredentialProviderCLSID,
		credentialProviderFiltersKey + CredentialProviderCLSID,
		clsidKey + CredentialProviderCLSID + `\InprocServer32`,
		clsidKey + CredentialProviderCLSID,
	} {
		if err := registry.DeleteKey(registry.LOCAL_MACHINE, path); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return fmt.Errorf("delete %s: %w", path, err)
		}
	}
	// LogonUI may still hold the DLL loaded: then Windows deletes it at the next restart.
	// Not filepath.Glob: the root directory can contain characters Glob treats as a pattern.
	dir := filepath.Join(s.RootDir, dirName)
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("list %s: %w", dir, err)
	}
	prefix := strings.ToLower(strings.TrimSuffix(CredentialProviderDLL, ".dll") + "-")
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(strings.ToLower(name), prefix) || !strings.EqualFold(filepath.Ext(name), ".dll") {
			continue
		}
		m := filepath.Join(dir, name)
		if err := os.Remove(m); err == nil || errors.Is(err, os.ErrNotExist) {
			continue
		}
		path, err := windows.UTF16PtrFromString(m)
		if err != nil {
			return err
		}
		if err := windows.MoveFileEx(path, nil, windows.MOVEFILE_DELAY_UNTIL_REBOOT); err != nil {
			return fmt.Errorf("delete %s at restart: %w", m, err)
		}
	}
	return nil
}

func (s *WindowsSystem) PrepareViewAccount() error { return prepareViewAccount() }

func (s *WindowsSystem) DeleteViewAccount() error { return deleteViewAccount() }

func (s *WindowsSystem) ChangeSetupAccountPassword() (bool, error) {
	return changeSetupAccountPassword()
}

func (s *WindowsSystem) DeleteSetupAccount() error {
	return deleteOwnAccount(SetupAccountName, SetupAccountDescription)
}

func (s *WindowsSystem) NameTaken(name string) (bool, error) {
	if _, _, _, err := windows.LookupSID("", name); err != nil {
		if errors.Is(err, windows.ERROR_NONE_MAPPED) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func (s *WindowsSystem) SignInAccountExists() (bool, error) { return signInAccountExists() }

func (s *WindowsSystem) BindMDMEnrollmentToSystem() (string, error) {
	return windowsmdm.BindFleetEnrollmentToSystem()
}

func (s *WindowsSystem) AllowShiftF10() error {
	windir, err := windows.GetWindowsDirectory()
	if err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(windir, disableCmdRequestTag)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s *WindowsSystem) StartBroker(prewarm bool) (Process, error) {
	componentsDir, err := s.ComponentsDir()
	if err != nil {
		return nil, err
	}
	args := []string{s.OrbitPath, BrokerCommand, "--root-dir", s.RootDir, "--view", viewPathIn(componentsDir)}
	if prewarm {
		args = append(args, "--prewarm", "--prewarm-url", s.PrewarmURL)
	}
	h, err := startOnSignInDesktop(windows.ComposeCommandLine(args))
	if err != nil {
		return nil, err
	}
	return &windowsProcess{h: h}, nil
}

func (s *WindowsSystem) StartWebViewInstall() (Process, error) {
	// A new folder each time, so nothing an earlier attempt or anyone else left sits beside the bootstrapper. Removing it
	// fails while a bootstrapper started from it still runs, so two don't run at once.
	dir := filepath.Join(s.RootDir, dirName, webViewDir)
	if err := checkResetDirs(dir, s); err != nil {
		return nil, err
	}
	if err := os.RemoveAll(dir); err != nil {
		return nil, err
	}
	if err := s.CreateProtectedDir(dir); err != nil {
		return nil, fmt.Errorf("create %s: %w", dir, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	p := &webViewInstallProcess{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(p.done)
		defer cancel()
		if err := runWebViewBootstrapper(ctx, dir); err != nil {
			l := log.Error()
			if ctx.Err() != nil {
				l = log.Info() // stopped on purpose
			}
			l.Err(err).Msg("windows zero-touch: install the WebView2 runtime")
		}
	}()
	return p, nil
}

// runWebViewBootstrapper downloads the bootstrapper into dir, which only SYSTEM and Administrators can write, so nobody
// else can swap the file between the check and the start. The file is removed when the bootstrapper exits or is stopped.
func runWebViewBootstrapper(ctx context.Context, dir string) error {
	downloadCtx, cancel := context.WithTimeout(ctx, webViewDownloadTimeout)
	path, err := downloadWebViewBootstrapper(downloadCtx, webViewHTTPClient(), webViewBootstrapperURL, dir)
	cancel()
	if err != nil {
		return err
	}
	defer os.Remove(path)
	f, err := openVerifiedWebViewBootstrapper(path)
	if err != nil {
		return fmt.Errorf("check the WebView2 bootstrapper: %w", err)
	}
	cmd := exec.CommandContext(ctx, path, "/silent", "/install")
	err = cmd.Start()
	f.Close()
	if err != nil {
		return fmt.Errorf("start the WebView2 bootstrapper: %w", err)
	}
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("the WebView2 bootstrapper exited with code %d: %w", cmd.ProcessState.ExitCode(), err)
	}
	log.Info().Msg("windows zero-touch: the WebView2 bootstrapper finished")
	return nil
}

// webViewInstallProcess is a WebView2 install running in the background. Stopping it cancels the download or kills the
// bootstrapper.
type webViewInstallProcess struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (p *webViewInstallProcess) Exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

// webViewInstallStopWait is how long Stop waits for the install to end and its file to be removed.
const webViewInstallStopWait = 10 * time.Second

func (p *webViewInstallProcess) Stop() error {
	p.cancel()
	select {
	case <-p.done:
		return nil
	case <-time.After(webViewInstallStopWait):
		return errors.New("the WebView2 install didn't stop")
	}
}

// windowsProcess is a broker process. Its handle is closed once the process is seen to have exited.
type windowsProcess struct {
	h windows.Handle
}

func (p *windowsProcess) Exited() bool {
	if p.h == 0 {
		return true
	}
	if ev, err := windows.WaitForSingleObject(p.h, 0); err == nil && ev == uint32(windows.WAIT_TIMEOUT) {
		return false
	}
	windows.CloseHandle(p.h) //nolint:errcheck
	p.h = 0
	return true
}

// brokerStopTimeout is how long Stop waits for a terminated broker to exit, so the view account's profile is free.
const brokerStopTimeout = 10 * time.Second

func (p *windowsProcess) Stop() error {
	if p.Exited() {
		return nil
	}
	if err := windows.TerminateProcess(p.h, 1); err != nil {
		return err
	}
	if ev, err := windows.WaitForSingleObject(p.h, uint32(brokerStopTimeout.Milliseconds())); err != nil || ev != windows.WAIT_OBJECT_0 {
		return fmt.Errorf("broker didn't exit: %v %w", ev, err)
	}
	p.Exited()
	return nil
}

// startOnSignInDesktop starts cmdline as SYSTEM in the console session, on the sign-in desktop (winsta0\Winlogon),
// without a console window. The broker has to run there: window stations belong to a session, and the view's window and
// the key press that lifts the lock screen go to that desktop.
func startOnSignInDesktop(cmdline string) (windows.Handle, error) {
	session := activeConsoleSession()
	var self, token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ALL_ACCESS, &self); err != nil {
		return 0, err
	}
	defer self.Close()
	if err := windows.DuplicateTokenEx(self, windows.MAXIMUM_ALLOWED, nil, windows.SecurityImpersonation, windows.TokenPrimary, &token); err != nil {
		return 0, err
	}
	defer token.Close()
	if err := windows.SetTokenInformation(token, windows.TokenSessionId, (*byte)(unsafe.Pointer(&session)), 4); err != nil {
		return 0, fmt.Errorf("set broker token session: %w", err)
	}
	si := &windows.StartupInfo{Desktop: utf16Ptr(`winsta0\Winlogon`)}
	si.Cb = uint32(unsafe.Sizeof(*si))
	pi := &windows.ProcessInformation{}
	if err := windows.CreateProcessAsUser(token, nil, utf16Ptr(cmdline), nil, nil, false,
		windows.CREATE_NO_WINDOW|windows.CREATE_UNICODE_ENVIRONMENT, nil, nil, si, pi); err != nil {
		return 0, fmt.Errorf("start broker: %w", err)
	}
	windows.CloseHandle(pi.Thread) //nolint:errcheck
	log.Info().Uint32("pid", pi.ProcessId).Uint32("session", session).Msg("windows zero-touch: broker started")
	return pi.Process, nil
}

func activeConsoleSession() uint32 {
	r, _, _ := procWTSGetActiveConsoleSessionId.Call()
	return uint32(r)
}

// sessionUser returns the user signed in to the session, or "".
func sessionUser(session uint32) string {
	const wtsUserName = 5
	var buf *uint16
	var n uint32
	r, _, _ := procWTSQuerySessionInformationW.Call(0, uintptr(session), wtsUserName, uintptr(unsafe.Pointer(&buf)), uintptr(unsafe.Pointer(&n)))
	if r == 0 || buf == nil {
		return ""
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(buf)))
	return windows.UTF16PtrToString(buf)
}

// processInSession reports whether a process with this image name runs in the session.
func processInSession(image string, session uint32) bool {
	pids, err := processesInSession(image, session)
	return err == nil && len(pids) > 0
}

func processesInSession(image string, session uint32) ([]uint32, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, fmt.Errorf("list processes: %w", err)
	}
	defer windows.CloseHandle(snap) //nolint:errcheck
	var pids []uint32
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	for err = windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		if strings.EqualFold(windows.UTF16ToString(pe.ExeFile[:]), image) {
			var sid uint32
			if windows.ProcessIdToSessionId(pe.ProcessID, &sid) == nil && sid == session {
				pids = append(pids, pe.ProcessID)
			}
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return nil, fmt.Errorf("list processes: %w", err)
	}
	return pids, nil
}

// moduleLoaded reports whether process pid has a module whose file name starts with prefix.
func moduleLoaded(pid uint32, prefix string) (bool, error) {
	var snap windows.Handle
	var err error
	// Microsoft documents ERROR_BAD_LENGTH from a module snapshot as "call again".
	for range 3 {
		if snap, err = windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPMODULE|windows.TH32CS_SNAPMODULE32, pid); !errors.Is(err,
			windows.ERROR_BAD_LENGTH) {
			break
		}
	}
	if err != nil {
		return false, fmt.Errorf("list modules of process %d: %w", pid, err)
	}
	defer windows.CloseHandle(snap) //nolint:errcheck
	var me windows.ModuleEntry32
	me.Size = uint32(unsafe.Sizeof(me))
	for err = windows.Module32First(snap, &me); err == nil; err = windows.Module32Next(snap, &me) {
		if strings.HasPrefix(strings.ToLower(windows.UTF16ToString(me.Module[:])), strings.ToLower(prefix)) {
			return true, nil
		}
	}
	if !errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return false, fmt.Errorf("list modules of process %d: %w", pid, err)
	}
	return false, nil
}

func setDefaultValue(path, value string) error {
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, path, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("create %s: %w", path, err)
	}
	defer k.Close()
	return k.SetStringValue("", value)
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

var (
	msiDLL                      = windows.NewLazySystemDLL("msi.dll")
	procMsiEnumRelatedProductsW = msiDLL.NewProc("MsiEnumRelatedProductsW")
	procMsiGetProductInfoW      = msiDLL.NewProc("MsiGetProductInfoW")
)

// InstallerPackage returns the copy of fleetd's MSI that Windows Installer keeps (LocalPackage). It's the whole package, the same
// bytes as the MSI that installed fleetd.
func (s *WindowsSystem) InstallerPackage() (string, error) {
	upgradeCode, err := windows.UTF16PtrFromString("{" + constant.WindowsMSIUpgradeCode + "}")
	if err != nil {
		return "", err
	}
	var product [39]uint16
	if rc, _, _ := procMsiEnumRelatedProductsW.Call(uintptr(unsafe.Pointer(upgradeCode)), 0, 0,
		uintptr(unsafe.Pointer(&product[0]))); rc != 0 {
		return "", fmt.Errorf("find fleetd's product: %w", windows.Errno(rc))
	}
	attr, err := windows.UTF16PtrFromString("LocalPackage")
	if err != nil {
		return "", err
	}
	size := uint32(windows.MAX_PATH)
	for range 2 {
		buf := make([]uint16, size+1)
		n := size + 1
		rc, _, _ := procMsiGetProductInfoW.Call(uintptr(unsafe.Pointer(&product[0])), uintptr(unsafe.Pointer(attr)),
			uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)))
		switch windows.Errno(rc) {
		case 0:
			path := windows.UTF16ToString(buf[:n])
			if path == "" {
				return "", errors.New("windows installer keeps no copy of fleetd's MSI")
			}
			return path, nil
		case windows.ERROR_MORE_DATA:
			size = n
		default:
			return "", fmt.Errorf("read fleetd's installer package: %w", windows.Errno(rc))
		}
	}
	return "", errors.New("read fleetd's installer package: path kept growing")
}

func (s *WindowsSystem) RemoveResetInstaller() error {
	m, err := mgr.Connect()
	if err != nil {
		return fmt.Errorf("connect to the service manager: %w", err)
	}
	defer m.Disconnect() //nolint:errcheck
	svc, err := m.OpenService(constant.WindowsZeroTouchResetService)
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return nil
	}
	if err != nil {
		return err
	}
	defer svc.Close() //nolint:errcheck
	if err := svc.Delete(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_MARKED_FOR_DELETE) {
		return err
	}
	return nil
}

// protectedDirSDDL is owned by Administrators, with full access for SYSTEM and Administrators only, not inherited from the parent.
const protectedDirSDDL = "O:BAD:PAI(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)"

// trustedInstallerSID is NT SERVICE\TrustedInstaller, which owns most of the folders Windows installs.
const trustedInstallerSID = "S-1-5-80-956008885-3418522649-1831038044-1853292631-2271478464"

// ProtectDir sets protectedDirSDDL's owner and DACL on dir.
func (s *WindowsSystem) ProtectDir(dir string) error {
	sd, err := windows.SecurityDescriptorFromString(protectedDirSDDL)
	if err != nil {
		return err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		owner, nil, dacl, nil)
}

func (s *WindowsSystem) CreateProtectedDir(dir string) error {
	sd, err := windows.SecurityDescriptorFromString(protectedDirSDDL)
	if err != nil {
		return err
	}
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	sa := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}
	return windows.CreateDirectory(p, &sa)
}

func (s *WindowsSystem) TrustedOwner(path string) (bool, error) {
	sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false, err
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return false, err
	}
	for _, known := range []windows.WELL_KNOWN_SID_TYPE{windows.WinLocalSystemSid, windows.WinBuiltinAdministratorsSid} {
		sid, err := windows.CreateWellKnownSid(known)
		if err != nil {
			return false, err
		}
		if owner.Equals(sid) {
			return true, nil
		}
	}
	trustedInstaller, err := windows.StringToSid(trustedInstallerSID)
	if err != nil {
		return false, err
	}
	return owner.Equals(trustedInstaller), nil
}
