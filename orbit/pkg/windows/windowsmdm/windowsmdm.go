// Package windowsmdm enrolls the device in Fleet's Windows MDM and manages that enrollment through the Windows APIs and registry.
package windowsmdm

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/fleetdm/fleet/v4/server/mdm/microsoft/syncml"
	"github.com/rs/zerolog/log"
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
	// AttemptRecordPath is a file that Enroll keeps while its enrollment attempt runs, see ResolveInterruptedAttempt. With one, the
	// attempt runs until Windows finished the enrollment. Empty for none.
	AttemptRecordPath string `json:",omitempty"`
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

// windowsEnrollmentStateLastCounted is the highest EnrollmentState that Fleet counts as an MDM enrollment, in its mdm_windows query.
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
// until about a minute after RegisterDeviceWithManagement returned.
const windowsEnrollmentStateBeingMade = 2

// interruptedAttempt is what fleetd knows of an enrollment attempt that was cut off, see ResolveInterruptedAttempt.
type interruptedAttempt struct {
	recordPath   string
	discoveryURL string
	// unenrolled are the entries that fleetd unenrolled for it. Windows takes such an entry through states that Fleet counts before
	// it leaves it in one that Fleet doesn't.
	unenrolled []string
}

// interruptedAttemptState is nil while no enrollment attempt is known to have been cut off.
var interruptedAttemptState atomic.Pointer[interruptedAttempt]

// left reports whether the entry is what the attempt left and not the device's enrollment: Windows was still making it when the
// attempt was cut off (it finishes some of those and leaves others dead, with Fleet's provider ID), or fleetd unenrolled it since.
func (c *interruptedAttempt) left(e enrollmentEntry) bool {
	if c == nil || !strings.EqualFold(e.discoveryURL, c.discoveryURL) {
		return false
	}
	return e.state == windowsEnrollmentStateBeingMade || (e.state <= windowsEnrollmentStateLastCounted &&
		slices.ContainsFunc(c.unenrolled, func(name string) bool { return strings.EqualFold(name, e.subkeyName) }))
}

// noteUnenrolling notes, before fleetd unenrolls the entry name for the interrupted attempt, that it never is the device's
// enrollment again. In the attempt's record first: fleetd may restart while Windows removes the entry.
func noteUnenrolling(name string) error {
	attempt := interruptedAttemptState.Load()
	if attempt == nil || slices.Contains(attempt.unenrolled, name) {
		return nil
	}
	noted := *attempt
	noted.unenrolled = append(slices.Clone(attempt.unenrolled), name)
	if err := writeAttemptRecord(noted.recordPath, noted.discoveryURL, noted.unenrolled...); err != nil {
		return err
	}
	interruptedAttemptState.Store(&noted)
	return nil
}

// writeAttemptRecord notes at path that an enrollment attempt for discoveryURL is about to run, or which entries fleetd unenrolled
// for one that was cut off. Flushed before it replaces the record and after: a power cut leaves the old record or the new one.
func writeAttemptRecord(path, discoveryURL string, unenrolled ...string) error {
	record := strings.Join(append([]string{discoveryURL}, unenrolled...), "\n")
	if old, err := os.ReadFile(path); err == nil && string(old) == record {
		return nil
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	_, err = f.WriteString(record)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("write %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	if f, err := os.OpenFile(path, os.O_WRONLY, 0); err == nil {
		_ = f.Sync()
		f.Close()
	}
	return nil
}

// readAttemptRecord returns the attempt noted at path: its discovery URL, empty for none, and the entries fleetd unenrolled.
func readAttemptRecord(path string) (discoveryURL string, unenrolled []string, err error) {
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", nil, fmt.Errorf("read %s: %w", path, err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	for _, line := range lines[1:] {
		if name := strings.TrimSpace(line); windowsEnrollmentGUIDRe.MatchString(name) {
			unenrolled = append(unenrolled, name)
		}
	}
	return strings.TrimSpace(lines[0]), unenrolled, nil
}

func removeAttemptRecord(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", path, err)
	}
	return nil
}

var (
	// errUnfinishedEnrollmentIsRecent is returned while an unfinished enrollment hasn't been there for unfinishedEnrollmentMinAge.
	errUnfinishedEnrollmentIsRecent = errors.New("an earlier Windows MDM enrollment is unfinished and may still be running")
	errInterruptedEnrollmentRemains = errors.New("the Windows MDM enrollment that an interrupted attempt was making is still unfinished")
	errEnrollmentStillBeingMade     = errors.New("the Windows MDM enrollment that this attempt made is still unfinished")
)

// enrollmentFinishPollInterval is how often awaitEnrollmentFinished reads the enrollment entries.
const enrollmentFinishPollInterval = 2 * time.Second

// awaitEnrollmentFinished waits, once Windows returned from an attempt at discoveryURL, until nothing is left as an interrupted
// attempt would leave it: Windows goes on making the enrollment for about a minute. It gives up after unfinishedEnrollmentMinAge.
func awaitEnrollmentFinished(discoveryURL string, readEntries func() ([]enrollmentEntry, error), sleep func(time.Duration)) error {
	attempt := &interruptedAttempt{discoveryURL: discoveryURL}
	for waited := time.Duration(0); ; waited += enrollmentFinishPollInterval {
		entries, err := readEntries()
		switch {
		case err == nil && !slices.ContainsFunc(entries, attempt.left):
			return nil
		case waited < unfinishedEnrollmentMinAge:
			sleep(enrollmentFinishPollInterval)
		case err != nil:
			return err
		default:
			return errEnrollmentStillBeingMade
		}
	}
}

// resolveInterruptedAttempt resolves an enrollment attempt that was cut off: its record at recordPath is still there, though no
// attempt runs. Until fleetd knows what became of the enrollment that Windows was making, that entry isn't the device's Fleet
// enrollment: it isn't moved to SYSTEM or asked to sync. One that Windows finished counts again. One that stays unfinished for
// unfinishedEnrollmentMinAge is removed by removeUnfinished, and Fleet then sees a device that isn't enrolled. pending reports that
// fleetd doesn't know yet, also when it can't find out.
func resolveInterruptedAttempt(recordPath string, removeUnfinished func(discoveryURL string) error,
	readEntries func() ([]enrollmentEntry, error),
) (pending bool, err error) {
	discoveryURL, unenrolled, err := readAttemptRecord(recordPath)
	if err != nil {
		// What's known of the attempt stays as it is.
		return true, err
	}
	if discoveryURL == "" {
		interruptedAttemptState.Store(nil)
		return false, nil
	}
	interruptedAttemptState.Store(&interruptedAttempt{recordPath: recordPath, discoveryURL: discoveryURL, unenrolled: unenrolled})
	switch err := removeUnfinished(discoveryURL); {
	case errors.Is(err, errUnfinishedEnrollmentIsRecent):
		return true, nil
	case err != nil:
		return true, err
	}
	// Resolved once nothing is left as the attempt left it: fleetd doesn't unenroll beside another MDM server's enrollment.
	entries, err := readEntries()
	if err != nil {
		return true, err
	}
	if slices.ContainsFunc(entries, interruptedAttemptState.Load().left) {
		return true, errInterruptedEnrollmentRemains
	}
	interruptedAttemptState.Store(nil)
	return false, removeAttemptRecord(recordPath)
}

// unfinishedEnrollment returns the entry name of the device's only MDM enrollment if Windows never finished it, as after a power
// cut: one at discoveryURL without a provider ID, or one left by the interrupted attempt. Unenrolling is for the whole device, so
// never beside another MDM server's entry.
func unfinishedEnrollment(entries []enrollmentEntry, discoveryURL string, attempt *interruptedAttempt) string {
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
		case e.providerID != "" && !attempt.left(e):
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

// restart gives the unfinished enrollment that is being watched another unfinishedEnrollmentMinAge.
func (w *unfinishedEnrollmentWatch) restart(now time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.since = now
}

// unenrollTimeout is how long fleetd waits for Windows to return from the MDM unenroll call. The call normally returns within
// seconds, but it can wait forever (#63157), and the config receivers wait for it, so fleetd stops doing anything else until the
// device is restarted. The timeout is a backstop, not the expected duration.
const unenrollTimeout = 2 * time.Minute

// unenrollCall is the Windows MDM unenroll call that is still running, if there is one.
type unenrollCall struct {
	done chan struct{}
	err  error
	// timedOut is set once fleetd stopped waiting for this call. Later attempts then return right away instead of waiting
	// for the timeout again, so a stuck call only slows down one config poll.
	timedOut bool
}

// unenrollCalls keeps track of the unenroll call in progress, so later attempts wait for it instead of starting another call
// that could hang as well.
type unenrollCalls struct {
	mu      sync.Mutex
	current *unenrollCall
}

// run calls unenroll and waits up to timeout for it to return. If it doesn't return in time, run logs that and returns an error,
// so the caller gives up and fleetd tries again later. The call itself can't be stopped, so it keeps running in the background.
// Later attempts don't start a new call and don't wait for it either: they return an error right away until it returns.
func (c *unenrollCalls) run(unenroll func() error, timeout time.Duration) error {
	c.mu.Lock()
	call := c.current
	if call != nil && call.timedOut {
		c.mu.Unlock()
		return fmt.Errorf("an earlier UnregisterDeviceWithManagement call did not return within %s and is still running", timeout)
	}
	if call == nil {
		call = &unenrollCall{done: make(chan struct{})}
		c.current = call
		go func() {
			err := unenroll()
			c.mu.Lock()
			call.err = err
			c.current = nil
			c.mu.Unlock()
			close(call.done)
		}()
	}
	c.mu.Unlock()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-call.done:
		return call.err
	case <-timer.C:
		// It may have returned right as the timer fired.
		select {
		case <-call.done:
			return call.err
		default:
		}
		c.mu.Lock()
		call.timedOut = true
		c.mu.Unlock()
		log.Error().Dur("timeout", timeout).Msg("Windows didn't return from the MDM unenroll call in time, fleetd will try again later")
		return fmt.Errorf("UnregisterDeviceWithManagement did not return within %s", timeout)
	}
}

// pending reports whether an unenroll call is still running, including one that fleetd stopped waiting for.
func (c *unenrollCalls) pending() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.current != nil
}
