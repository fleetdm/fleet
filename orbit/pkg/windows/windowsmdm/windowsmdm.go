// Package windowsmdm enrolls the device in Fleet's Windows MDM and manages that enrollment through the Windows APIs and registry.
package windowsmdm

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fleetdm/fleet/v4/server/mdm/microsoft/syncml"
)

// ErrWindowsServer is returned when enrollment is attempted on Windows Server, which Fleet MDM doesn't support.
var ErrWindowsServer = errors.New("device is a Windows Server")

// ErrNoSignedInUser is what Enroll's error matches when Windows refused the call because the caller is SYSTEM and nobody is signed
// in. Windows ties the enrollment to a user's account, and SYSTEM has none to offer.
var ErrNoSignedInUser = errors.New("nobody is signed in")

// noSignedInUserCode is ERROR_NO_SUCH_USER as an HRESULT.
const noSignedInUserCode = 0x80070525

// EnrollmentArgs are what Enroll needs to enroll the device in Fleet's Windows MDM.
type EnrollmentArgs struct {
	DiscoveryURL string
	HostUUID     string
	OrbitNodeKey string
	// CallRecordPath is a file that Enroll keeps while its call to Windows runs, see SettleInterruptedCall. Empty for none.
	CallRecordPath string `json:",omitempty"`
}

// noSignedInUserError matches ErrNoSignedInUser and keeps the API's error text, which IT searches fleetd's logs for.
type noSignedInUserError struct{ error }

func (noSignedInUserError) Is(target error) bool { return target == ErrNoSignedInUser }

// enrollError returns err, the failure of RegisterDeviceWithManagement with this code, so that callers can match it.
func enrollError(code uintptr, err error) error {
	if code == noSignedInUserCode {
		return noSignedInUserError{err}
	}
	return err
}

// windowsEnrollmentStateUnknown is the EnrollmentState value that means "unknown / not enrolled".
const windowsEnrollmentStateUnknown = 0

// windowsEnrollmentStateLastCounted is the highest EnrollmentState that Fleet counts as an enrollment, in its mdm_windows query.
// Unenrolling leaves the entry behind in a higher one, also when Windows unenrolls because the enrollment's account was deleted.
const windowsEnrollmentStateLastCounted = 3

// windowsEnrollmentGUIDRe matches a standard enrollment GUID (8-4-4-4-12 hex).
var windowsEnrollmentGUIDRe = regexp.MustCompile(`^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}$`)

// isActiveFleetEnrollment reports whether an HKLM\SOFTWARE\Microsoft\Enrollments\<subkeyName> entry is Fleet's active Windows MDM
// enrollment. It matches when the ProviderID is Fleet's, the EnrollmentState is one that Fleet counts as enrolled, and the subkey name
// is a well-formed enrollment GUID.
func isActiveFleetEnrollment(providerID string, state uint64, subkeyName string) bool {
	return providerID == syncml.DocProvisioningAppProviderID &&
		state != windowsEnrollmentStateUnknown && state <= windowsEnrollmentStateLastCounted &&
		windowsEnrollmentGUIDRe.MatchString(subkeyName)
}

// enrollmentEntry is an HKLM\SOFTWARE\Microsoft\Enrollments\<subkeyName> entry. A value it doesn't have is empty, or 0 for the state.
type enrollmentEntry struct {
	subkeyName   string
	discoveryURL string
	providerID   string
	state        uint64
}

// windowsEnrollmentStateBeingMade is the EnrollmentState while Windows makes an enrollment: from before it applies Fleet's answer
// until about a minute after the call that enrolls returned.
const windowsEnrollmentStateBeingMade = 2

// interruptedCallURL is the discovery URL of an enrollment call that never returned, see SettleInterruptedCall. Nil for none.
var interruptedCallURL atomic.Pointer[string]

func interruptedCall() string {
	if u := interruptedCallURL.Load(); u != nil {
		return *u
	}
	return ""
}

// leftByInterruptedCall reports whether Windows was still making the entry when the enrollment call for interruptedURL stopped
// before it returned. Windows finishes some of those and leaves others dead: with Fleet's provider ID, but they never leave this
// state or manage the device.
func leftByInterruptedCall(e enrollmentEntry, interruptedURL string) bool {
	return interruptedURL != "" && e.state == windowsEnrollmentStateBeingMade && strings.EqualFold(e.discoveryURL, interruptedURL)
}

// writeCallRecord notes at path that an enrollment call for discoveryURL is about to run. Flushed, so it outlives a power cut.
func writeCallRecord(path, discoveryURL string) error {
	if old, err := os.ReadFile(path); err == nil && string(old) == discoveryURL {
		return nil
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	_, err = f.WriteString(discoveryURL)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// readCallRecord returns the discovery URL of the enrollment call noted at path, empty for none.
func readCallRecord(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("read %s: %w", path, err)
	}
	return strings.TrimSpace(string(b)), nil
}

func removeCallRecord(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", path, err)
	}
	return nil
}

var (
	// errUnfinishedEnrollmentIsRecent is returned while an unfinished enrollment hasn't been there for unfinishedEnrollmentMinAge.
	errUnfinishedEnrollmentIsRecent = errors.New("an earlier Windows MDM enrollment is unfinished and may still be running")
	errInterruptedEnrollmentRemains = errors.New("the Windows MDM enrollment that an interrupted call was making is still unfinished")
)

// settleInterruptedCall looks after an enrollment call that never returned: its record at recordPath is still there, though no
// call runs. Until fleetd knows what became of the enrollment that Windows was making, that entry isn't the device's Fleet
// enrollment: it isn't moved to SYSTEM or asked to sync. One that Windows finished counts again. One that stays unfinished for
// unfinishedEnrollmentMinAge is removed by removeUnfinished, and Fleet then sees a device that isn't enrolled. pending reports that
// fleetd doesn't know yet, also when it can't find out.
func settleInterruptedCall(recordPath string, removeUnfinished func(discoveryURL string) error,
	readEntries func() ([]enrollmentEntry, error),
) (pending bool, err error) {
	discoveryURL, err := readCallRecord(recordPath)
	if err != nil {
		// What's known of the call stays as it is.
		return true, err
	}
	if discoveryURL == "" {
		interruptedCallURL.Store(nil)
		return false, nil
	}
	interruptedCallURL.Store(&discoveryURL)
	switch err := removeUnfinished(discoveryURL); {
	case errors.Is(err, errUnfinishedEnrollmentIsRecent):
		return true, nil
	case err != nil:
		return true, err
	}
	// Settled once nothing is left as the call left it: fleetd doesn't unenroll beside another MDM server's enrollment.
	entries, err := readEntries()
	if err != nil {
		return true, err
	}
	for _, e := range entries {
		if leftByInterruptedCall(e, discoveryURL) {
			return true, errInterruptedEnrollmentRemains
		}
	}
	interruptedCallURL.Store(nil)
	return false, removeCallRecord(recordPath)
}

// unfinishedEnrollment returns the entry name of the device's only MDM enrollment if Windows never finished it, as after a power
// cut: one at discoveryURL without a provider ID, or one left by the interrupted call for interruptedURL. Unenrolling is for the
// whole device, so never beside another MDM server's entry.
func unfinishedEnrollment(entries []enrollmentEntry, discoveryURL, interruptedURL string) string {
	unfinished := ""
	for _, e := range entries {
		// Windows keeps entries of its own here, some with a provider ID. An MDM server's enrollment has a discovery URL.
		if !windowsEnrollmentGUIDRe.MatchString(e.subkeyName) || e.discoveryURL == "" {
			continue
		}
		switch {
		case !strings.EqualFold(e.discoveryURL, discoveryURL):
			return ""
		case e.state > windowsEnrollmentStateLastCounted:
			// Unenrolling leaves the entry behind, in a state that Fleet doesn't count.
		case e.providerID != "" && !leftByInterruptedCall(e, interruptedURL):
			return ""
		case unfinished == "":
			unfinished = e.subkeyName
		}
	}
	return unfinished
}

// unfinishedEnrollmentMinAge is how long fleetd has to see an unfinished enrollment before it unenrolls: one that Windows is still
// making, for fleetd or for anyone else, looks the same for a moment.
const unfinishedEnrollmentMinAge = 5 * time.Minute

// unfinishedEnrollmentWatch remembers since when fleetd has seen the same unfinished enrollment.
type unfinishedEnrollmentWatch struct {
	mu    sync.Mutex
	name  string
	since time.Time
}

// seenLongEnough reports whether the unfinished enrollment name, empty for none, has been there for unfinishedEnrollmentMinAge.
func (w *unfinishedEnrollmentWatch) seenLongEnough(name string, now time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if name != w.name {
		w.name, w.since = name, now
	}
	return name != "" && now.Sub(w.since) >= unfinishedEnrollmentMinAge
}
