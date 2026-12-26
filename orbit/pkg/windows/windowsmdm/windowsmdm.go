// Package windowsmdm enrolls the device in Fleet's Windows MDM and manages that enrollment through the Windows APIs and registry.
package windowsmdm

import (
	"errors"
	"regexp"
	"strings"
	"sync"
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

// windowsEnrollmentGUIDRe matches a standard enrollment GUID (8-4-4-4-12 hex).
var windowsEnrollmentGUIDRe = regexp.MustCompile(`^[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}$`)

// isActiveFleetEnrollment reports whether an HKLM\SOFTWARE\Microsoft\Enrollments\<subkeyName> entry is Fleet's active Windows MDM
// enrollment. It matches when the ProviderID is Fleet's, the EnrollmentState is a non-zero (enrolled) value, and the subkey name is a
// well-formed enrollment GUID.
func isActiveFleetEnrollment(providerID string, state uint64, subkeyName string) bool {
	return providerID == syncml.DocProvisioningAppProviderID &&
		state != windowsEnrollmentStateUnknown &&
		windowsEnrollmentGUIDRe.MatchString(subkeyName)
}

// localManagementProviderID is the provider of the entry that Windows' MDM bridge registers, which isn't an MDM server's.
const localManagementProviderID = "Local_Management"

// windowsEnrollmentStateLastCounted is the highest EnrollmentState that Fleet counts as an enrollment, in its mdm_windows query.
const windowsEnrollmentStateLastCounted = 3

// enrollmentEntry is an HKLM\SOFTWARE\Microsoft\Enrollments\<subkeyName> entry. A value it doesn't have is empty, or 0 for the state.
type enrollmentEntry struct {
	subkeyName   string
	discoveryURL string
	providerID   string
	state        uint64
}

// unfinishedEnrollment returns the entry name of the device's only MDM enrollment if it's one at discoveryURL without a provider ID:
// Windows never finished it, as after a power cut. Unenrolling is for the whole device, so never beside another MDM server's entry.
func unfinishedEnrollment(entries []enrollmentEntry, discoveryURL string) string {
	unfinished := ""
	for _, e := range entries {
		if !windowsEnrollmentGUIDRe.MatchString(e.subkeyName) {
			continue
		}
		switch {
		case e.providerID == "" && e.discoveryURL == "", e.providerID == localManagementProviderID:
			// Not an MDM server's enrollment.
		case e.providerID == "" && strings.EqualFold(e.discoveryURL, discoveryURL):
			// Unenrolling leaves the entry behind, in a state that Fleet doesn't count.
			if unfinished == "" && e.state <= windowsEnrollmentStateLastCounted {
				unfinished = e.subkeyName
			}
		default:
			return ""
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
