//go:build windows

//nolint:gosec // G103: unsafe required for Windows API calls.
package windowsmdm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/rs/zerolog/log"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	dllMDMRegistration *windows.LazyDLL = windows.NewLazySystemDLL("mdmregistration.dll")

	// RegisterDeviceWithManagement registers a device with a MDM service:
	// https://learn.microsoft.com/en-us/windows/win32/api/mdmregistration/nf-mdmregistration-registerdevicewithmanagement
	procRegisterDeviceWithManagement *windows.LazyProc = dllMDMRegistration.NewProc("RegisterDeviceWithManagement")

	// UnregisterDeviceWithManagement unregisters a device from a MDM service:
	// https://learn.microsoft.com/en-us/windows/win32/api/mdmregistration/nf-mdmregistration-unregisterdevicewithmanagement
	procUnregisterDeviceWithManagement *windows.LazyProc = dllMDMRegistration.NewProc("UnregisterDeviceWithManagement")

	// RegFlushKey writes a registry key's hive to disk: https://learn.microsoft.com/en-us/windows/win32/api/winreg/nf-winreg-regflushkey
	procRegFlushKey *windows.LazyProc = windows.NewLazySystemDLL("advapi32.dll").NewProc("RegFlushKey")
)

// Enroll enrolls the device in Fleet's Windows MDM. With args.AttemptRecordPath it returns once Windows finished the enrollment.
func Enroll(args EnrollmentArgs) error {
	installType, err := readInstallationType()
	if err != nil {
		return err
	}
	if strings.ToLower(installType) == "server" {
		// do not enroll, it is a server
		return ErrWindowsServer
	}
	if args.AttemptRecordPath != "" {
		// An earlier attempt that was cut off comes first: this attempt's record would replace its record.
		switch pending, err := ResolveInterruptedAttempt(args.AttemptRecordPath); {
		case err != nil:
			return err
		case pending:
			return errUnfinishedEnrollmentIsRecent
		}
	}
	if err := removeUnfinishedEnrollment(args.DiscoveryURL); err != nil {
		return err
	}
	// An earlier unenroll call that fleetd stopped waiting for may still be running, and it could undo this enrollment.
	if pendingUnenrolls.pending() {
		return errors.New("a Windows MDM unenroll call is still running, not enrolling until it returns")
	}
	if args.AttemptRecordPath == "" {
		return enrollHostToMDM(args)
	}
	// It stays if the process is stopped or the device loses power before Windows finished the enrollment.
	if err := writeAttemptRecord(args.AttemptRecordPath, args.DiscoveryURL); err != nil {
		log.Error().Err(err).Msg("writing the record of the Windows MDM enrollment attempt failed")
	}
	err = enrollHostToMDM(args)
	if err == nil {
		log.Info().Msg("Windows returned from the MDM enrollment, waiting for it to finish the enrollment")
		if err := awaitEnrollmentFinished(args.DiscoveryURL, readEnrollments, time.Sleep); err != nil {
			return err
		}
		// After a power cut the registry can be older than fleetd's files: the entry must not come back unfinished without its record.
		if err := flushEnrollments(); err != nil {
			log.Error().Err(err).Msg("writing the Windows MDM enrollment to disk failed")
		}
	}
	if err := removeAttemptRecord(args.AttemptRecordPath); err != nil {
		log.Error().Err(err).Msg("removing the record of the Windows MDM enrollment attempt failed")
	}
	return err
}

// flushEnrollments writes the registry hive that holds the enrollment entries to disk.
func flushEnrollments() error {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Enrollments`, registry.QUERY_VALUE)
	if err != nil {
		return fmt.Errorf("open enrollments registry key: %w", err)
	}
	defer key.Close()
	if code, _, _ := procRegFlushKey.Call(uintptr(key)); code != 0 {
		return fmt.Errorf("flush enrollments registry key: %w", syscall.Errno(code))
	}
	return nil
}

// ResolveInterruptedAttempt is resolveInterruptedAttempt for this device. It must not be called while an enrollment attempt runs.
func ResolveInterruptedAttempt(recordPath string) (pending bool, err error) {
	return resolveInterruptedAttempt(recordPath, removeUnfinishedEnrollment, readEnrollments)
}

var unfinishedEnrollmentSeen unfinishedEnrollmentWatch

// removeUnfinishedEnrollment unenrolls the device from an enrollment that Windows never finished, see unfinishedEnrollment. It returns
// an error while that enrollment may still be running or is still there, so that fleetd doesn't enroll beside it.
func removeUnfinishedEnrollment(discoveryURL string) error {
	entries, err := readEnrollments()
	if err != nil {
		log.Info().Err(err).Msg("reading Windows MDM enrollments failed, not looking for an unfinished one")
		return nil
	}
	name := unfinishedEnrollment(entries, discoveryURL, interruptedAttemptState.Load())
	longEnough := unfinishedEnrollmentSeen.seenLongEnough(name, time.Now())
	switch {
	case name == "":
		return nil
	case !longEnough:
		return errUnfinishedEnrollmentIsRecent
	}
	log.Info().Str("enrollment_id", name).Msg("Windows never finished an earlier MDM enrollment, unenrolling to enroll again")
	if err := noteUnenrolling(name); err != nil {
		return fmt.Errorf("note the Windows MDM enrollment to unenroll: %w", err)
	}
	unenrollErr := unenrollHostFromMDM()
	entries, err = readEnrollments()
	switch {
	case err == nil && unfinishedEnrollment(entries, discoveryURL, interruptedAttemptState.Load()) == "":
		// The call can fail and still unenroll the device, as it does from SYSTEM while nobody is signed in.
		if unenrollErr != nil {
			log.Info().Err(unenrollErr).Msg("unenrolling failed, and the unfinished Windows MDM enrollment is gone")
		}
		return nil
	case unenrollErr != nil:
		return fmt.Errorf("unenroll from an unfinished Windows MDM enrollment: %w", unenrollErr)
	}
	// Windows is still removing it. No second call for the same entry until it had its time.
	unfinishedEnrollmentSeen.restart(time.Now())
	return errUnfinishedEnrollmentIsRecent
}

// readEnrollments returns the entries under HKLM\SOFTWARE\Microsoft\Enrollments.
func readEnrollments() ([]enrollmentEntry, error) {
	const enrollmentsPath = `SOFTWARE\Microsoft\Enrollments`
	root, err := registry.OpenKey(registry.LOCAL_MACHINE, enrollmentsPath, registry.READ)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("open enrollments registry key: %w", err)
	}
	defer root.Close()

	names, err := root.ReadSubKeyNames(-1)
	if err != nil {
		return nil, fmt.Errorf("read enrollment subkeys: %w", err)
	}
	entries := make([]enrollmentEntry, 0, len(names))
	for _, name := range names {
		entry, err := readEnrollment(enrollmentsPath+`\`+name, name)
		switch {
		case errors.Is(err, registry.ErrNotExist):
			// Removed since the names were read.
		case err != nil:
			// An entry that can't be read may be another MDM server's.
			return nil, fmt.Errorf("read enrollment %s: %w", name, err)
		default:
			entries = append(entries, entry)
		}
	}
	return entries, nil
}

func readEnrollment(path, name string) (enrollmentEntry, error) {
	entry := enrollmentEntry{subkeyName: name}
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.QUERY_VALUE)
	if err != nil {
		return entry, err
	}
	defer k.Close()
	var errURL, errProvider, errState error
	entry.discoveryURL, _, errURL = k.GetStringValue("DiscoveryServiceFullURL")
	entry.providerID, _, errProvider = k.GetStringValue("ProviderID")
	entry.state, _, errState = k.GetIntegerValue("EnrollmentState")
	for _, err := range []error{errURL, errProvider, errState} {
		// An entry doesn't have every value.
		if err != nil && !errors.Is(err, registry.ErrNotExist) {
			return entry, err
		}
	}
	return entry, nil
}

// Unenroll unenrolls the device from MDM.
func Unenroll(args EnrollmentArgs) error {
	installType, err := readInstallationType()
	if err != nil {
		return err
	}
	if strings.ToLower(installType) == "server" {
		// do not unenroll, it is a server
		return ErrWindowsServer
	}
	return unenrollHostFromMDM()
}

func readInstallationType() (string, error) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE)
	if err != nil {
		return "", err
	}
	defer k.Close()

	s, _, err := k.GetStringValue("InstallationType")
	if err != nil {
		return "", err
	}
	return s, nil
}

// Perform the host MDM enrollment process using MS-MDE protocol:
// https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-mde/5c841535-042e-489e-913c-9d783d741267
func enrollHostToMDM(args EnrollmentArgs) error {
	discoveryURLPtr, err := syscall.UTF16PtrFromString(args.DiscoveryURL)
	if err != nil {
		return fmt.Errorf("discovery URL to UTF16 pointer: %w", err)
	}

	// we use an empty user UPN, it is not a required argument
	userPtr, err := syscall.UTF16PtrFromString("")
	if err != nil {
		return fmt.Errorf("user UPN to UTF16 pointer: %w", err)
	}

	accessTok, err := generateWindowsMDMAccessTokenPayload(args)
	if err != nil {
		return fmt.Errorf("generate access token payload: %w", err)
	}
	accessTokPtr, err := syscall.UTF16PtrFromString(string(accessTok))
	if err != nil {
		return fmt.Errorf("access token to UTF16 pointer: %w", err)
	}

	// pre-load the DLL and pre-find the procedure, to return a more meaningful
	// message if those steps fail and avoid a panic (those are no-ops once
	// loaded/found).
	if err := dllMDMRegistration.Load(); err != nil {
		return fmt.Errorf("load MDM dll: %w", err)
	}
	if err := procRegisterDeviceWithManagement.Find(); err != nil {
		return fmt.Errorf("find MDM RegisterDeviceWithManagement procedure: %w", err)
	}

	code, _, err := procRegisterDeviceWithManagement.Call(
		uintptr(unsafe.Pointer(userPtr)),
		uintptr(unsafe.Pointer(discoveryURLPtr)),
		uintptr(unsafe.Pointer(accessTokPtr)),
	)
	log.Debug().Msgf("RegisterDeviceWithManagement returned code: %#x ; message: %v", code, err)
	if code != uintptr(windows.ERROR_SUCCESS) {
		return enrollError(code, improveWindowsAPIError("RegisterDeviceWithManagement", args.DiscoveryURL, code, err))
	}

	return nil
}

var pendingUnenrolls unenrollCalls

// Perform the host MDM unenrollment process using MS-MDE protocol:
// https://learn.microsoft.com/en-us/openspecs/windows_protocols/ms-mde/5c841535-042e-489e-913c-9d783d741267
func unenrollHostFromMDM() error {
	// pre-load the DLL and pre-find the procedure, to return a more meaningful
	// message if those steps fail and avoid a panic (those are no-ops once
	// loaded/found).
	if err := dllMDMRegistration.Load(); err != nil {
		return fmt.Errorf("load MDM dll: %w", err)
	}
	if err := procUnregisterDeviceWithManagement.Find(); err != nil {
		return fmt.Errorf("find MDM UnregisterDeviceWithManagement procedure: %w", err)
	}

	return pendingUnenrolls.run(unregisterDeviceWithManagement, unenrollTimeout)
}

func unregisterDeviceWithManagement() error {
	// must explicitly pass 0 here, see for details:
	// https://github.com/fleetdm/fleet/issues/12342#issuecomment-1608190367
	code, _, err := procUnregisterDeviceWithManagement.Call(0)
	log.Debug().Msgf("UnregisterDeviceWithManagement returned code: %#x ; message: %v", code, err)
	if code != uintptr(windows.ERROR_SUCCESS) {
		return improveWindowsAPIError("UnregisterDeviceWithManagement", "", code, err)
	}

	return nil
}

func improveWindowsAPIError(apiFunc, discoURL string, code uintptr, err error) error {
	// hexadecimal error code can help identify error here:
	//   https://learn.microsoft.com/en-us/windows/win32/mdmreg/mdm-registration-constants
	// decimal error code can help identify error here (look for the ERROR_xxx constants):
	//   https://pkg.go.dev/golang.org/x/sys/windows#pkg-constants
	//
	// Note that the error message may be "The operation completed
	// successfully." even though there is an error (e.g. if the discovery URL
	// results in a 404 not found, the error code will be 0x80190194 which
	// means windows.HTTP_E_STATUS_NOT_FOUND). In this case, translate the
	// message to something more useful.
	if httpCode := code - uintptr(windows.HTTP_E_STATUS_BAD_REQUEST); httpCode < 200 {
		// status bad request is 400, so if error code is between 400 and < 600.
		if discoURL != "" {
			err = fmt.Errorf("using discovery URL %q: HTTP error code %d", discoURL, http.StatusBadRequest+httpCode)
		} else {
			err = fmt.Errorf("HTTP error code %d", http.StatusBadRequest+httpCode)
		}
	}
	return fmt.Errorf("%s failed: %s (%#x - %[3]d)", apiFunc, err, code)
}

func generateWindowsMDMAccessTokenPayload(args EnrollmentArgs) ([]byte, error) {
	var pld fleet.WindowsMDMAccessTokenPayload
	pld.Type = fleet.WindowsMDMProgrammaticEnrollmentType // always programmatic for now
	pld.Payload.OrbitNodeKey = args.OrbitNodeKey
	return json.Marshal(pld)
}

// IsWindowsServer determines if the process is running on a Windows
// server.
func IsWindowsServer() (bool, error) {
	installType, err := readInstallationType()
	if err != nil {
		return false, err
	}

	if strings.ToLower(installType) == "server" {
		return true, nil
	}

	return false, nil
}

// windowsMDMSyncTriggerTimeout bounds the deviceenroller invocation. attemptSync runs it in a background goroutine that holds the receiver's
// lock, so this caps how long that goroutine (and the single-flight lock) stays tied up if deviceenroller ever hangs. `deviceenroller /o /c`
// returns within seconds in practice; the timeout is a generous backstop, not the expected duration.
const windowsMDMSyncTriggerTimeout = 2 * time.Minute

// TriggerSync starts an on-demand, client-initiated OMA-DM session with the Fleet MDM server so that queued Windows MDM commands
// are delivered without waiting for the device's next scheduled poll. It runs the OS deviceenroller for Fleet's enrollment in
// client-initiated mode: `deviceenroller.exe /o <EnrollmentGUID> /c`.
//
// Microsoft does not publicly document the deviceenroller flags; `/o <GUID> /c` was established empirically and validated end-to-end on
// Windows 11 24H2 (build 26100) and 25H2 (build 26200). On a warm device it reliably starts a session. On a just-booted or just-resumed
// device the same call can exit 0 without actually starting a session, so a nil return here is best-effort, not a guarantee of delivery.
// Delivery is ultimately guaranteed by the server continuing to request a sync while the command is queued (orbit re-fires on the next
// config poll) and by the relaxed scheduled poll as a floor.
func TriggerSync() error {
	guid, err := fleetMDMEnrollmentGUID()
	if err != nil {
		return fmt.Errorf("find Fleet MDM enrollment: %w", err)
	}

	// Resolve System32 via the Windows API rather than the process environment, so the path we execute as SYSTEM can't be redirected by a
	// tampered SystemRoot. orbit is a 64-bit process, so this is the real (64-bit) System32 that contains deviceenroller.exe; there is no
	// WOW64 redirection to account for. If the API ever fails, use the hardcoded default rather than trusting an environment variable.
	systemDir, sysDirErr := windows.GetSystemDirectory()
	if sysDirErr != nil || systemDir == "" {
		systemDir = `C:\Windows\System32`
	}
	deviceEnroller := filepath.Join(systemDir, "deviceenroller.exe")

	// Bound the call so a hung deviceenroller cannot block the config-receiver loop indefinitely.
	ctx, cancel := context.WithTimeout(context.Background(), windowsMDMSyncTriggerTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, deviceEnroller, "/o", guid, "/c")
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if out, err := cmd.CombinedOutput(); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return fmt.Errorf("run deviceenroller /o %s /c timed out after %s (output: %q)", guid, windowsMDMSyncTriggerTimeout, string(out))
		}
		return fmt.Errorf("run deviceenroller /o %s /c: %w (output: %q)", guid, err, string(out))
	}
	return nil
}

// HasActiveFleetEnrollment reports whether this host currently has an active Fleet Windows MDM enrollment. It answers "could
// Fleet deliver configuration to me?", which is what callers need before asking for something Fleet can only send over the MDM
// channel.
func HasActiveFleetEnrollment() bool {
	_, err := fleetMDMEnrollmentGUID()
	return err == nil
}

// fleetMDMEnrollmentGUID returns the enrollment GUID of the active Fleet Windows MDM enrollment by scanning
// HKLM\SOFTWARE\Microsoft\Enrollments for the subkey whose ProviderID is Fleet's and whose EnrollmentState is active (see
// isActiveFleetEnrollment). The subkey name is the enrollment GUID that deviceenroller's /o argument expects.
func fleetMDMEnrollmentGUID() (string, error) {
	const enrollmentsPath = `SOFTWARE\Microsoft\Enrollments`
	root, err := registry.OpenKey(registry.LOCAL_MACHINE, enrollmentsPath, registry.READ)
	if err != nil {
		return "", fmt.Errorf("open enrollments registry key: %w", err)
	}
	defer root.Close()

	names, err := root.ReadSubKeyNames(-1)
	if err != nil {
		return "", fmt.Errorf("read enrollment subkeys: %w", err)
	}

	for _, name := range names {
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, enrollmentsPath+`\`+name, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		providerID, _, providerErr := k.GetStringValue("ProviderID")
		state, _, stateErr := k.GetIntegerValue("EnrollmentState")
		discoveryURL, _, urlErr := k.GetStringValue("DiscoveryServiceFullURL")
		k.Close()
		if interruptedAttemptState.Load().left(enrollmentEntry{subkeyName: name, discoveryURL: discoveryURL, state: state}) {
			continue
		}
		// A malformed subkey name (not a valid GUID) makes isActiveFleetEnrollment return false, so we keep scanning for a well-formed one.
		if providerErr == nil && stateErr == nil && isActiveFleetEnrollment(providerID, state, name) {
			if urlErr != nil && !errors.Is(urlErr, registry.ErrNotExist) && interruptedAttemptState.Load() != nil {
				// It can't be told from what the interrupted attempt left.
				return "", fmt.Errorf("read the discovery URL of enrollment %s: %w", name, urlErr)
			}
			return name, nil
		}
	}
	return "", errNoFleetMDMEnrollment
}

var errNoFleetMDMEnrollment = errors.New("no active Fleet MDM enrollment found in registry")

// FleetEnrollmentAccount reports whether the device has a Fleet MDM enrollment, and whether it belongs to the account with this
// SID, see BindFleetEnrollmentToSystem. An enrollment whose move to SYSTEM stopped halfway still belongs to the account.
func FleetEnrollmentAccount(sid string) (enrolled, belongs bool, err error) {
	guid, err := fleetMDMEnrollmentGUID()
	switch {
	// Without the Enrollments key there is no enrollment either.
	case errors.Is(err, errNoFleetMDMEnrollment), errors.Is(err, registry.ErrNotExist):
		return false, false, nil
	case err != nil:
		return false, false, fmt.Errorf("find Fleet MDM enrollment: %w", err)
	}
	for path, name := range map[string]string{
		`SOFTWARE\Microsoft\Enrollments\` + guid:                                "SID",
		`SOFTWARE\Microsoft\Provisioning\OMADM\Accounts\` + guid + `\Protected`: "AcctSid",
	} {
		v, err := openEnrollmentAccountValue(path, name)
		switch {
		case errors.Is(err, registry.ErrNotExist):
			continue
		case err != nil:
			return true, false, err
		}
		v.key.Close()
		if sid != "" && v.current == sid {
			return true, true, nil
		}
	}
	return true, false, nil
}

// BindFleetEnrollmentToSystem moves Fleet's Windows MDM enrollment to the SYSTEM account. It returns the enrollment's ID, also
// when it was already there, or "" if there's nothing to move.
//
// Without Entra ID, Windows ties an enrollment to one local account. Deleting that account's profile unenrolls the device and rolls
// back its policies. SYSTEM's profile can't be deleted.
//
// Windows reads the account from the two registry values below, and changing them doesn't unenroll the device or resend anything.
// Microsoft doesn't document this. It was established empirically on Windows 11 25H2. The caller must tell Fleet about the move,
// because Windows then reports SYSTEM as a signed-in user.
func BindFleetEnrollmentToSystem() (string, error) {
	guid, err := fleetMDMEnrollmentGUID()
	switch {
	case errors.Is(err, errNoFleetMDMEnrollment):
		return "", nil
	case err != nil:
		return "", fmt.Errorf("find Fleet MDM enrollment: %w", err)
	}

	enrollment, err := openEnrollmentAccountValue(`SOFTWARE\Microsoft\Enrollments\`+guid, "SID")
	switch {
	case errors.Is(err, registry.ErrNotExist):
		// Entra ID enrollments have neither value, because Windows doesn't tie them to a local account.
		return "", nil
	case err != nil:
		return "", err
	}
	defer enrollment.key.Close()
	account, err := openEnrollmentAccountValue(`SOFTWARE\Microsoft\Provisioning\OMADM\Accounts\`+guid+`\Protected`, "AcctSid")
	if err != nil {
		return "", err
	}
	defer account.key.Close()
	// Only an enrollment tied to a local or domain account is moved. Entra ID user SIDs (S-1-12-1-...) and anything else
	// unexpected are left alone, because Fleet would refuse the report after the device was already changed.
	for _, v := range []enrollmentAccountValue{enrollment, account} {
		if v.current != fleet.WindowsSystemAccountSID && !strings.HasPrefix(v.current, "S-1-5-21-") {
			log.Debug().Str("value", v.name).Str("sid", v.current).Msg("Windows MDM enrollment isn't tied to a local account, not moving it")
			return "", nil
		}
	}

	// Both values are read before either is written, so a missing one leaves the enrollment as it was. If the second write fails,
	// the next call finishes the move.
	for _, v := range []enrollmentAccountValue{enrollment, account} {
		if err := v.setToSystem(); err != nil {
			return "", err
		}
	}
	return guid, nil
}

type enrollmentAccountValue struct {
	key     registry.Key
	path    string
	name    string
	current string
}

// openEnrollmentAccountValue opens a value that exists. It returns an error that wraps registry.ErrNotExist if the value doesn't.
func openEnrollmentAccountValue(path, name string) (enrollmentAccountValue, error) {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return enrollmentAccountValue{}, fmt.Errorf("open %s: %w", path, err)
	}
	current, _, err := key.GetStringValue(name)
	if err != nil {
		key.Close()
		return enrollmentAccountValue{}, fmt.Errorf("read %s in %s: %w", name, path, err)
	}
	return enrollmentAccountValue{key: key, path: path, name: name, current: current}, nil
}

func (v enrollmentAccountValue) setToSystem() error {
	if v.current == fleet.WindowsSystemAccountSID {
		return nil
	}
	if err := v.key.SetStringValue(v.name, fleet.WindowsSystemAccountSID); err != nil {
		return fmt.Errorf("set %s in %s: %w", v.name, v.path, err)
	}
	log.Info().Str("value", v.name).Str("previous_sid", v.current).Msg("moved Windows MDM enrollment to SYSTEM")
	return nil
}
