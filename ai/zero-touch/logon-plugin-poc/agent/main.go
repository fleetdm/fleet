//go:build ignore

// ztagent: stand-in for orbit in the logon-screen plugin POC. Runs as a SYSTEM service (Task Scheduler is unavailable in
// the specialize pass, so zt-setup.cmd registers a service).
//
// It waits for OOBE to finish and the logon screen to appear, shows the progress window on the logon screen's desktop, waits
// for the IdP sign-in, runs the setup steps, then flips state.json to "ready" so the credential provider reveals the password
// fields. After the end user signs in, it unregisters the provider.
//
// Sign-in: in web mode (ztweb.exe present) the end user signs in with the IdP in the web view, on Fleet's end user
// authentication page. By default (iteration 7) orbit and MDM enrolled during OOBE into a hold fleet, and the sign-in links
// the IdP account to that host; a server-side rig script stands in for Fleet then releasing the hold. With an eua-signin file
// (iteration 6) the fleet requires end user authentication, so orbit can't enroll until the sign-in. Without web mode (or with
// a qr-signin file) the QR page, and a host command fakes the sign-in by dropping identity.json.
//
// Build: GOOS=windows GOARCH=amd64 go build -o ztagent.exe ./ai/zero-touch/logon-plugin-poc/agent/main.go
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
)

const (
	dir          = `C:\ProgramData\FleetZT`
	clsid        = `{035f1b93-32a5-477e-86a6-3657a6f8244e}`
	orbitNodeKey = `C:\Program Files\Orbit\secret-orbit-node-key.txt`
	orbitToken   = `C:\Program Files\Orbit\identifier`
	fleetURL     = "https://fleet.example.com"
)

// webMode: show Fleet's web setup page (ztweb.exe, run by a hidden low-privilege account) instead of the native window.
var webMode = exists(filepath.Join(dir, "ztweb.exe"))

// signinMode: "hold" (IdP sign-in in the web view; orbit and MDM enrolled in OOBE), "eua" (IdP sign-in in the web view; orbit
// enrolls after it) or "qr" (QR page, faked sign-in).
var signinMode = func() string {
	switch {
	case !webMode || exists(filepath.Join(dir, "qr-signin")):
		return "qr"
	case exists(filepath.Join(dir, "eua-signin")):
		return "eua"
	}
	return "hold"
}()

// idpSignin: the end user signs in with the IdP in the web view, on Fleet's end user authentication page.
var idpSignin = signinMode != "qr"

// enrollsAfterSignin: orbit (and so MDM) enrolls only after the IdP sign-in (iteration 6).
var enrollsAfterSignin = signinMode == "eua"

// edgeBlock: rig only. With end user authentication required, orbit opens the IdP page in the console user's browser and
// reopens it every 5 minutes: during OOBE, that's Edge over OOBE as defaultuser0. zt-setup.cmd points msedge.exe's Image File
// Execution Options at a stub that logs the attempt instead (WebView2 is msedgewebview2.exe); the agent removes it at "ready".
const edgeBlock = `SOFTWARE\Microsoft\Windows NT\CurrentVersion\Image File Execution Options\msedge.exe`

// item is one row of the setup window's table, as in Fleet's SetupStatusTable.
type item struct {
	Kind   string `json:"kind"` // software, script
	Name   string `json:"name"`
	Icon   string `json:"icon"`
	State  string `json:"state"` // pending, running, done, failed
	Detail string `json:"detail,omitempty"`
}

type state struct {
	Phase    string `json:"phase"` // signin, setup, closing, ready, done
	Status   string `json:"status"`
	URL      string `json:"url,omitempty"` // web view's sign-in page (Fleet's end user authentication page)
	Name     string `json:"name,omitempty"`
	Username string `json:"username,omitempty"`
	Items    []item `json:"items,omitempty"`
}

var (
	cur        state
	window     windows.Handle
	kernel32   = windows.NewLazySystemDLL("kernel32.dll")
	procActive = kernel32.NewProc("WTSGetActiveConsoleSessionId")
)

func save() {
	b, _ := json.Marshal(cur)
	tmp := filepath.Join(dir, "state.json.tmp")
	if err := os.WriteFile(tmp, b, 0o644); err == nil {
		_ = os.Rename(tmp, filepath.Join(dir, "state.json"))
	}
}

func activeConsole() uint32 {
	r, _, _ := procActive.Call()
	return uint32(r)
}

func oobeDone() bool {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\Setup`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	oobe, _, _ := k.GetIntegerValue("OOBEInProgress")
	setup, _, _ := k.GetIntegerValue("SystemSetupInProgress")
	return oobe == 0 && setup == 0
}

// processInSession reports whether an image (e.g. LogonUI.exe) runs in the given session.
func processInSession(image string, session uint32) bool {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(snap)
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	for err = windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		if strings.EqualFold(windows.UTF16ToString(pe.ExeFile[:]), image) {
			var sid uint32
			if windows.ProcessIdToSessionId(pe.ProcessID, &sid) == nil && sid == session {
				return true
			}
		}
	}
	return false
}

func sessionUser(session uint32) string {
	wtsapi := windows.NewLazySystemDLL("wtsapi32.dll").NewProc("WTSQuerySessionInformationW")
	var buf *uint16
	var n uint32
	r, _, _ := wtsapi.Call(0, uintptr(session), 5 /* WTSUserName */, uintptr(unsafe.Pointer(&buf)), uintptr(unsafe.Pointer(&n)))
	if r == 0 || buf == nil {
		return ""
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(buf)))
	return windows.UTF16PtrToString(buf)
}

// launchOnLogonDesktop starts cmdline as SYSTEM in the console session on the logon screen's desktop, with no console.
func launchOnLogonDesktop(cmdline string) (windows.Handle, error) {
	sid := activeConsole()
	var self, tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ALL_ACCESS, &self); err != nil {
		return 0, err
	}
	defer self.Close()
	if err := windows.DuplicateTokenEx(self, windows.MAXIMUM_ALLOWED, nil, windows.SecurityImpersonation, windows.TokenPrimary, &tok); err != nil {
		return 0, err
	}
	defer tok.Close()
	if err := windows.SetTokenInformation(tok, windows.TokenSessionId, (*byte)(unsafe.Pointer(&sid)), 4); err != nil {
		return 0, err
	}
	si := &windows.StartupInfo{Desktop: windows.StringToUTF16Ptr(`winsta0\Winlogon`)}
	si.Cb = uint32(unsafe.Sizeof(*si))
	pi := &windows.ProcessInformation{}
	if err := windows.CreateProcessAsUser(tok, nil, windows.StringToUTF16Ptr(cmdline), nil, nil, false,
		windows.CREATE_NO_WINDOW|windows.CREATE_UNICODE_ENVIRONMENT, nil, nil, si, pi); err != nil {
		return 0, err
	}
	windows.CloseHandle(pi.Thread)
	log.Printf("progress window pid %d in session %d", pi.ProcessId, sid)
	return pi.Process, nil
}

func ensureWindow() {
	if window != 0 {
		if ev, _ := windows.WaitForSingleObject(window, 0); ev == uint32(windows.WAIT_TIMEOUT) {
			return
		}
		windows.CloseHandle(window)
		window = 0
	}
	cmd := filepath.Join(dir, "ztwindow.exe")
	if webMode {
		mode := "winlogon"
		if b, err := os.ReadFile(filepath.Join(dir, "web-mode.txt")); err == nil {
			mode = strings.TrimSpace(string(b))
		}
		cmd = `"` + filepath.Join(dir, "ztweb.exe") + `" broker ` + mode
	}
	h, err := launchOnLogonDesktop(cmd)
	if err != nil {
		log.Printf("launch window: %v", err)
		return
	}
	window = h
}

// tick sleeps for d while keeping the progress window alive (LogonUI can recreate its desktop, e.g. after a lock timeout).
func tick(d time.Duration) {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
		if cur.Phase == "signin" || cur.Phase == "setup" {
			ensureWindow()
		}
	}
}

// fleetEnrollmentID returns the enrollment GUID of the Fleet MDM enrollment, or "" if there is none.
func fleetEnrollmentID() string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Enrollments`, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return ""
	}
	defer k.Close()
	names, _ := k.ReadSubKeyNames(-1)
	for _, n := range names {
		sk, err := registry.OpenKey(k, n, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		provider, _, _ := sk.GetStringValue("ProviderID")
		st, _, _ := sk.GetIntegerValue("EnrollmentState")
		sk.Close()
		if provider == "Fleet" && st != 0 {
			return n
		}
	}
	return ""
}

// userInfo1 mirrors USER_INFO_1 (lmaccess.h).
type userInfo1 struct {
	name, password    *uint16
	passwordAge, priv uint32
	homeDir, comment  *uint16
	flags             uint32
	scriptPath        *uint16
}

// oobeAccountActive reports whether OOBE's defaultuser0 still exists and is enabled. OOBE disables it when it finishes.
func oobeAccountActive() bool {
	var buf *byte
	if err := windows.NetUserGetInfo(nil, windows.StringToUTF16Ptr("defaultuser0"), 1, &buf); err != nil {
		return false
	}
	defer windows.NetApiBufferFree(buf)
	return (*userInfo1)(unsafe.Pointer(buf)).flags&0x2 == 0 // UF_ACCOUNTDISABLE
}

func fleetMDMEnrolled() bool { return fleetEnrollmentID() != "" }

var lastSync time.Time

// nudgeMDMSync asks Windows to start an MDM session now instead of at the next scheduled check-in, at most every 20s.
// It works at the logon screen with nobody signed in (Run H2).
func nudgeMDMSync() {
	id := fleetEnrollmentID()
	if id == "" || time.Since(lastSync) < 20*time.Second {
		return
	}
	lastSync = time.Now()
	cmd := exec.Command(`C:\Windows\System32\DeviceEnroller.exe`, "/o", id, "/c")
	if err := cmd.Start(); err == nil {
		go func() { _ = cmd.Wait() }()
	}
}

func deviceDWORD(area, name string) (uint64, bool) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\PolicyManager\current\device\`+area, registry.QUERY_VALUE)
	if err != nil {
		return 0, false
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue(name)
	return v, err == nil
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// userScopeTargets lists the PolicyManager scopes (device or a user SID, resolved to a name) holding Start\HideRecentlyAddedApps,
// the POC's user-scoped profile, to show which account a user-scoped payload lands on.
func userScopeTargets() []string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\PolicyManager\current`, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return nil
	}
	defer k.Close()
	names, _ := k.ReadSubKeyNames(-1)
	var out []string
	for _, n := range names {
		sk, err := registry.OpenKey(k, n+`\Start`, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		if _, _, err := sk.GetIntegerValue("HideRecentlyAddedApps"); err == nil {
			who := n
			if sid, err := windows.StringToSid(n); err == nil {
				if acct, dom, _, err := sid.LookupAccount(""); err == nil {
					who = n + " (" + dom + `\` + acct + ")"
				} else {
					who = n + " (unresolved: deleted account?)"
				}
			}
			out = append(out, who)
		}
		sk.Close()
	}
	return out
}

func waitUntil(timeout time.Duration, ok func() bool) bool {
	for end := time.Now().Add(timeout); time.Now().Before(end); tick(time.Second) {
		if ok() {
			return true
		}
	}
	return ok()
}

var nonUsername = regexp.MustCompile(`[^a-z0-9._-]`)

func usernameFromEmail(email string) string {
	u := strings.ToLower(strings.SplitN(email, "@", 2)[0])
	u = nonUsername.ReplaceAllString(u, "")
	if len(u) > 20 {
		u = u[:20]
	}
	return u
}

func fleetPost(path string, body, out any) error {
	b, _ := json.Marshal(body)
	c := http.Client{Timeout: 30 * time.Second}
	resp, err := c.Post(fleetURL+path, "application/json", bytes.NewReader(b))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d", path, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func readTrimmed(p string) string { b, _ := os.ReadFile(p); return strings.TrimSpace(string(b)) }

// hardwareUUID is the SMBIOS system UUID (structure type 1), which orbit (osquery's system_info) reports as the host's hardware
// UUID. Read from the firmware table: PowerShell's Get-CimInstance took 37 s at the busy sign-in screen.
func hardwareUUID() string {
	proc := kernel32.NewProc("GetSystemFirmwareTable")
	const rsmb = 0x52534D42
	n, _, _ := proc.Call(rsmb, 0, 0, 0)
	if n == 0 {
		return ""
	}
	buf := make([]byte, n)
	_, _, _ = proc.Call(rsmb, 0, uintptr(unsafe.Pointer(&buf[0])), n)
	data := buf[8:] // RawSMBIOSData header
	for i := 0; i+0x18 <= len(data); {
		typ, length := data[i], int(data[i+1])
		if typ == 1 && length >= 0x19 {
			u := data[i+8 : i+24] // the first three fields are little-endian (SMBIOS 2.6 and later)
			return fmt.Sprintf("%02X%02X%02X%02X-%02X%02X-%02X%02X-%X-%X", u[3], u[2], u[1], u[0], u[5], u[4], u[7], u[6], u[8:10], u[10:16])
		}
		if typ == 127 || length < 4 {
			break
		}
		j := i + length // then the structure's strings, ending with two NULs
		for j+1 < len(data) && (data[j] != 0 || data[j+1] != 0) {
			j++
		}
		i = j + 2
	}
	return ""
}

func viewMarker(name string) bool {
	m, _ := filepath.Glob(`C:\Users\fleetsetup*\AppData\Local\FleetSetup\` + name)
	return len(m) > 0
}

// deviceEndUser asks Fleet, with the device token, which IdP account the host is linked to. Without SCIM, Fleet returns only
// the IdP username (the email), not the full name.
func deviceEndUser() string {
	c := http.Client{Timeout: 30 * time.Second}
	resp, err := c.Get(fleetURL + "/api/latest/fleet/device/" + readTrimmed(orbitToken) + "?exclude_software=true")
	if err != nil {
		log.Printf("device API: %v", err)
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		log.Printf("device API: HTTP %d", resp.StatusCode)
		return ""
	}
	var out struct {
		Host struct {
			EndUsers []struct {
				IdpUsername string `json:"idp_username"`
			} `json:"end_users"`
		} `json:"host"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil || len(out.Host.EndUsers) == 0 {
		return ""
	}
	return out.Host.EndUsers[0].IdpUsername
}

// nameFromEmail: jane.doe@acme.example -> Jane Doe.
func nameFromEmail(email string) string {
	parts := strings.FieldsFunc(strings.SplitN(email, "@", 2)[0], func(r rune) bool { return r == '.' || r == '_' || r == '-' })
	for i, p := range parts {
		parts[i] = strings.ToUpper(p[:1]) + p[1:]
	}
	return strings.Join(parts, " ")
}

// waitForIdPSignin waits until the end user has signed in with the IdP in the web view and orbit has enrolled, then returns
// the IdP account Fleet linked to the host. Orbit retries its blocked enrollment every 30 s (with a backoff of up to 160 s once
// it fails to open its own browser at the sign-in screen); a product orbit would learn of the sign-in directly. Restarting
// orbit instead (iteration 6, first try) cost more: the restart took a minute and broke osquery's start.
func waitForIdPSignin() (name, email string) {
	start, seen := time.Now(), false
	waitUntil(24*time.Hour, func() bool {
		if !seen && viewMarker("signed-in") {
			seen, start = true, time.Now()
			log.Printf("IdP sign-in done in the view")
		}
		return readTrimmed(orbitNodeKey) != ""
	})
	log.Printf("orbit enrolled, %v after the sign-in", time.Since(start).Round(time.Second))
	waitUntil(10*time.Minute, func() bool { email = deviceEndUser(); return email != "" })
	log.Printf("Fleet links the host to IdP account %q, %v after the sign-in", email, time.Since(start).Round(time.Second))
	return nameFromEmail(email), email
}

// waitForHoldRelease waits until the end user has signed in with the IdP in the web view, Fleet has linked the IdP account to
// this (already enrolled) host and released it from the hold fleet, then starts Fleet's setup experience there, as a product
// orbit would on that release. In the hold fleet init reports the setup experience as disabled.
func waitForHoldRelease() (name, email string) {
	start := time.Now()
	waitUntil(24*time.Hour, func() bool { return viewMarker("signed-in") })
	log.Printf("IdP sign-in done in the view, %v after the sign-in page", time.Since(start).Round(time.Second))
	start = time.Now()
	waitUntil(10*time.Minute, func() bool { email = deviceEndUser(); return email != "" })
	log.Printf("Fleet links the host to IdP account %q, %v after the sign-in", email, time.Since(start).Round(time.Second))
	waitUntil(10*time.Minute, func() bool {
		enabled, err := initSetupExperience()
		if err != nil || !enabled {
			log.Printf("setup experience init: enabled=%v err=%v", enabled, err)
		}
		return err == nil && enabled
	})
	log.Printf("hold released, setup experience started, %v after the sign-in", time.Since(start).Round(time.Second))
	return nameFromEmail(email), email
}

func unblockEdge() {
	b, _ := os.ReadFile(filepath.Join(dir, "edge-blocked.log"))
	n := strings.Count(string(b), "\n")
	err := registry.DeleteKey(registry.LOCAL_MACHINE, edgeBlock)
	log.Printf("Edge unblocked (%v); browser launches blocked while waiting for the sign-in: %d", err, n)
}

// initSetupExperience is what orbit would do once the IdP sign-in releases the hold: start Fleet's setup experience for the
// fleet the host is in now. Orbit already called it once at enrollment, in the hold fleet, where it had nothing to do.
func initSetupExperience() (bool, error) {
	var out struct {
		Result struct {
			Enabled bool `json:"enabled"`
		} `json:"result"`
	}
	err := fleetPost("/api/fleet/orbit/setup_experience/init", map[string]string{"orbit_node_key": readTrimmed(orbitNodeKey)}, &out)
	return out.Result.Enabled, err
}

// setupExperienceDone asks Fleet (as the device page does) whether every setup item finished. Polling also advances the queue.
func setupExperienceDone() (bool, string) {
	type result struct{ Name, Status string }
	var out struct {
		Results struct {
			Software []result `json:"software"`
			Scripts  []result `json:"scripts"`
		} `json:"setup_experience_results"`
	}
	if err := fleetPost("/api/latest/fleet/device/"+readTrimmed(orbitToken)+"/setup_experience/status", struct{}{}, &out); err != nil {
		return false, err.Error()
	}
	all := append(out.Results.Software, out.Results.Scripts...)
	var parts []string
	done := len(all) > 0
	for _, r := range all {
		parts = append(parts, r.Name+": "+r.Status)
		if r.Status == "pending" || r.Status == "running" {
			done = false
		}
	}
	return done, strings.Join(parts, ", ")
}

func runZtweb(arg string) {
	out, err := exec.Command(filepath.Join(dir, "ztweb.exe"), arg).CombinedOutput()
	log.Printf("ztweb %s: err=%v %s", arg, err, strings.TrimSpace(string(out)))
}

func unregisterProvider() {
	for _, p := range []string{
		`SOFTWARE\Microsoft\Windows\CurrentVersion\Authentication\Credential Providers\` + clsid,
		`SOFTWARE\Microsoft\Windows\CurrentVersion\Authentication\Credential Provider Filters\` + clsid,
		`SOFTWARE\Classes\CLSID\` + clsid + `\InprocServer32`,
		`SOFTWARE\Classes\CLSID\` + clsid,
	} {
		if err := registry.DeleteKey(registry.LOCAL_MACHINE, p); err != nil {
			log.Printf("delete %s: %v", p, err)
		}
	}
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Policies\Microsoft\Windows\System`, registry.SET_VALUE); err == nil {
		_ = k.DeleteValue("DefaultCredentialProvider")
		k.Close()
	}
	log.Printf("credential provider unregistered")
}

type service struct{}

func (service) Execute(_ []string, r <-chan svc.ChangeRequest, s chan<- svc.Status) (bool, uint32) {
	s <- svc.Status{State: svc.StartPending}
	go run()
	s <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for c := range r {
		switch c.Cmd {
		case svc.Interrogate:
			s <- c.CurrentStatus
		case svc.Stop, svc.Shutdown:
			s <- svc.Status{State: svc.StopPending}
			return false, 0
		}
	}
	return false, 0
}

func main() {
	if isService, _ := svc.IsWindowsService(); isService {
		_ = svc.Run("FleetZT", service{})
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "uuid" {
		fmt.Println(hardwareUUID())
		return
	}
	if len(os.Args) > 2 && os.Args[1] == "launch" { // rig: run a command as SYSTEM on the logon screen's desktop
		h, err := launchOnLogonDesktop(os.Args[2])
		if err == nil {
			_, _ = windows.WaitForSingleObject(h, 60000)
		}
		fmt.Println("launch:", err)
		return
	}
	run()
}

func run() {
	_ = os.MkdirAll(dir, 0o755)
	lf, _ := os.OpenFile(filepath.Join(dir, "agent.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	log.SetOutput(lf)
	log.Printf("ztagent start")

	if b, err := os.ReadFile(filepath.Join(dir, "state.json")); err == nil {
		_ = json.Unmarshal(b, &cur)
	}
	if cur.Phase == "done" {
		log.Printf("already done")
		return
	}

	prewarmed := make(chan struct{})
	if webMode && cur.Phase == "" {
		// While OOBE runs: create the hidden account and its profile, then start WebView2 once on an invisible desktop, so the
		// sign-in screen doesn't pay for a new profile or a cold browser start.
		go func() {
			defer close(prewarmed)
			runZtweb("prepare")
			start := time.Now()
			h, err := launchOnLogonDesktop(`"` + filepath.Join(dir, "ztweb.exe") + `" broker prewarm`)
			if err != nil {
				log.Printf("prewarm: %v", err)
				return
			}
			ev, _ := windows.WaitForSingleObject(h, 240000)
			windows.CloseHandle(h)
			log.Printf("prewarm finished (wait result %d) after %v", ev, time.Since(start).Round(time.Second))
		}()
	} else {
		close(prewarmed)
	}

	uuid := ""
	if idpSignin {
		uuid = hardwareUUID()
		log.Printf("hardware UUID %s", uuid)
	}
	if cur.Phase != "ready" {
		// The OOBE flags clear while OOBE's defaultuser0 session is still up, and at boot the console is briefly empty with LogonUI
		// running before defaultuser0 signs in. OOBE disables defaultuser0 when it finishes, so wait for that too.
		for !oobeDone() || oobeAccountActive() || sessionUser(activeConsole()) != "" || !processInSession("LogonUI.exe", activeConsole()) {
			time.Sleep(2 * time.Second)
		}
		log.Printf("OOBE done, logon screen up in session %d; fleet MDM enrollment: %q", activeConsole(), fleetEnrollmentID())
		select { // the prewarm's browser holds the profile lock until it exits
		case <-prewarmed:
		case <-time.After(60 * time.Second):
			log.Printf("prewarm still running")
		}

		var id struct{ Name, Email string }
		if idpSignin {
			cur = state{Phase: "signin", URL: fleetURL + "/mdm/sso?initiator=setup_experience&host_uuid=" + uuid}
			save()
			log.Printf("sign-in page (%s): %s", signinMode, cur.URL)
			if enrollsAfterSignin {
				id.Name, id.Email = waitForIdPSignin()
			} else {
				id.Name, id.Email = waitForHoldRelease()
			}
		} else {
			cur = state{Phase: "signin", Status: "Scan the code on the screen with your phone to sign in."}
			save()
			waitUntil(24*time.Hour, func() bool {
				b, err := os.ReadFile(filepath.Join(dir, "identity.json"))
				return err == nil && json.Unmarshal(b, &id) == nil && id.Email != ""
			})
		}
		log.Printf("signed in as %s <%s>", id.Name, id.Email)

		if webMode {
			webSetup(id.Name, id.Email)
		} else {
			nativeSetup(id.Name, id.Email)
		}
	}
	finish()
}

// webSetup: Fleet's own setup experience drives the rows; the web page shows them. The profiles still gate "ready".
func webSetup(name, email string) {
	if signinMode == "qr" {
		// Orbit enrolled in the hold fleet; fake-signin.sh moved it. After an IdP sign-in either orbit starts the setup experience
		// itself when it enrolls (eua) or waitForHoldRelease did (hold).
		var enabled bool
		var err error
		waitUntil(10*time.Minute, func() bool {
			enabled, err = initSetupExperience()
			log.Printf("setup experience init: enabled=%v err=%v", enabled, err)
			return err == nil
		})
	}
	cur = state{Phase: "setup", Name: name, Username: usernameFromEmail(email), Status: "Setting up this computer. This can take a few minutes."}
	save()
	profiles := []func() bool{
		func() bool { v, ok := deviceDWORD("Experience", "AllowCortana"); return ok && v == 0 },
		func() bool { v, ok := deviceDWORD("Start", "HidePowerButton"); return ok && v == 1 },
	}
	gates := []func() bool{func() bool { return exists(orbitNodeKey) }}
	if !enrollsAfterSignin {
		gates = append(append(gates, fleetMDMEnrolled), profiles...)
	}
	last, lastMDM := "", "?"
	for {
		nudgeMDMSync()
		all, summary := setupExperienceDone()
		if summary != last {
			log.Printf("setup experience: %s", summary)
			last = summary
		}
		for _, ok := range gates {
			all = all && ok()
		}
		if enrollsAfterSignin {
			// Orbit enrolled only now, and Windows refuses programmatic MDM enrollment while nobody is signed in, so the profiles
			// gate "ready" only if MDM enrolled anyway.
			if id := fleetEnrollmentID(); id != lastMDM {
				log.Printf("fleet MDM enrollment: %q", id)
				lastMDM = id
			}
			if fleetMDMEnrolled() {
				for _, ok := range profiles {
					all = all && ok()
				}
			}
		}
		if all {
			break
		}
		tick(3 * time.Second)
	}
	// Let the page show the finished rows (it polls Fleet every 5 s and says when it's complete), then close the browser, all of
	// its processes, before the password fields appear.
	complete := func() bool {
		m, _ := filepath.Glob(`C:\Users\fleetsetup*\AppData\Local\FleetSetup\complete`)
		return len(m) > 0
	}
	log.Printf("page shows complete: %v", waitUntil(30*time.Second, complete))
	tick(4 * time.Second)
	cur.Phase = "closing"
	save()
	if window != 0 {
		ev, _ := windows.WaitForSingleObject(window, 20000)
		log.Printf("web broker exited: wait result %d", ev)
	}
	if enrollsAfterSignin {
		unblockEdge()
	}
	cur.Phase, cur.Status = "ready", ""
	save()
	log.Printf("ready for %s", cur.Username)
}

func nativeSetup(name, email string) {
	{
		id := struct{ Name, Email string }{name, email}

		// Every row and gate checks a real signal. Fleet releases the profiles, script and installs only after the IdP sign-in.
		// The profiles gate "ready" but aren't listed, as in Fleet's setup table.
		type row struct {
			item
			ok     func() bool
			failed func() string // non-empty: failure detail
		}
		scriptResult := func() string {
			b, _ := os.ReadFile(filepath.Join(dir, "script-result.txt"))
			return strings.TrimSpace(string(b))
		}
		never := func() string { return "" }
		rows := []row{
			{item{Kind: "software", Name: "7-Zip", Icon: "7zip.png"}, func() bool { return exists(`C:\Program Files\7-Zip\7z.exe`) }, never},
			{item{Kind: "software", Name: "Google Chrome", Icon: "chrome.png"},
				func() bool { return exists(`C:\Program Files\Google\Chrome\Application\chrome.exe`) }, never},
			{item{Kind: "script", Name: "setup-device.ps1", Icon: "file-ps1.png"}, func() bool { return scriptResult() == "ok" },
				func() string {
					// While the user's retry is pending, show it as running again.
					if r := scriptResult(); strings.HasPrefix(r, "failed") && !exists(filepath.Join(dir, "retry-requested.txt")) {
						return strings.TrimSpace(strings.TrimPrefix(strings.TrimPrefix(r, "failed"), ":"))
					}
					return ""
				}},
		}
		gates := []func() bool{
			func() bool { return exists(orbitNodeKey) },
			fleetMDMEnrolled,
			func() bool { v, ok := deviceDWORD("Experience", "AllowCortana"); return ok && v == 0 },
			func() bool { v, ok := deviceDWORD("Start", "HidePowerButton"); return ok && v == 1 },
		}
		cur = state{Phase: "setup", Name: id.Name, Username: usernameFromEmail(id.Email)}
		for _, r := range rows {
			r.item.State = "running"
			cur.Items = append(cur.Items, r.item)
		}
		save()
		for {
			nudgeMDMSync()
			all := true
			for i, r := range rows {
				st, detail := "running", ""
				switch {
				case r.ok():
					st = "done"
				case r.failed() != "":
					st, detail = "failed", r.failed()
				}
				if st != "done" {
					all = false
				}
				if st != cur.Items[i].State || detail != cur.Items[i].Detail {
					cur.Items[i].State, cur.Items[i].Detail = st, detail
					log.Printf("%s %q: %s %s", r.Kind, r.Name, st, detail)
					save()
				}
			}
			for _, ok := range gates {
				all = all && ok()
			}
			if all {
				break
			}
			tick(time.Second)
		}
		tick(3 * time.Second)
		cur.Phase, cur.Status = "ready", ""
		save()
		log.Printf("ready for %s", cur.Username)
	}
}

func finish() {
	// After the end user signs in with their new password, the provider is no longer needed.
	waitUntil(24*time.Hour, func() bool {
		return exists(filepath.Join(dir, "account.json")) && strings.EqualFold(sessionUser(activeConsole()), cur.Username)
	})
	unregisterProvider()
	if webMode {
		runZtweb("cleanup")
	}
	cur.Phase = "done"
	save()
	log.Printf("done; user-scoped profile now at: %v", userScopeTargets())

	// Watch where the user-scoped profile lands once the end user exists.
	for end := time.Now().Add(10 * time.Minute); time.Now().Before(end); time.Sleep(15 * time.Second) {
		nudgeMDMSync()
		log.Printf("user-scoped profile at: %v; fleet MDM enrollment %q", userScopeTargets(), fleetEnrollmentID())
	}
}
