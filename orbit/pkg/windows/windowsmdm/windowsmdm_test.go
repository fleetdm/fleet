package windowsmdm

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsActiveFleetEnrollment(t *testing.T) {
	const fleetGUID = "39771ECF-778A-41BD-AD7A-C6DA11E20FC8"

	testCases := []struct {
		name       string
		providerID string
		state      uint64
		subkeyName string
		want       bool
	}{
		{name: "enrolled state 1", providerID: "Fleet", state: 1, subkeyName: fleetGUID, want: true},
		// #48760: the previous code pinned to state == 1 and rejected 3, the value seen on affected devices, so on-demand syncs failed.
		{name: "enrolled state 3", providerID: "Fleet", state: 3, subkeyName: fleetGUID, want: true},
		{name: "state 0 rejected", providerID: "Fleet", state: 0, subkeyName: fleetGUID, want: false},
		{name: "what unenrolling left behind rejected", providerID: "Fleet", state: 4, subkeyName: fleetGUID, want: false},
		{name: "non-fleet provider rejected", providerID: "MS DM Server", state: 3, subkeyName: fleetGUID, want: false},
		{name: "malformed subkey name rejected", providerID: "Fleet", state: 3, subkeyName: "not-a-guid", want: false},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, isActiveFleetEnrollment(tc.providerID, tc.state, tc.subkeyName))
		})
	}
}

func TestUnfinishedEnrollment(t *testing.T) {
	const (
		discoveryURL = "https://fleet.example.com/api/mdm/microsoft/discovery"
		guid         = "39771ECF-778A-41BD-AD7A-C6DA11E20FC8"
		otherGUID    = "1AAFDD9F-778A-41BD-AD7A-C6DA11E20FC8"
	)
	// What a power cut during the enrollment leaves: Fleet's discovery URL, no provider ID.
	unfinished := enrollmentEntry{subkeyName: guid, discoveryURL: "https://FLEET.example.com/api/mdm/microsoft/discovery", state: 2}
	// What a power cut a few seconds later leaves, and what a healthy enrollment looks like while its attempt runs.
	beingMade := enrollmentEntry{subkeyName: guid, discoveryURL: discoveryURL, providerID: "Fleet", state: 2}
	finished := enrollmentEntry{subkeyName: guid, discoveryURL: discoveryURL, providerID: "Fleet", state: 1}

	testCases := []struct {
		name    string
		entries []enrollmentEntry
		// interrupted is an enrollment attempt that was cut off.
		interrupted *interruptedAttempt
		// want is the entry to unenroll from, empty for none.
		want string
	}{
		{name: "unfinished", entries: []enrollmentEntry{unfinished}, want: guid},
		{name: "unfinished beside entries that aren't an mdm server's", entries: []enrollmentEntry{
			unfinished,
			{subkeyName: otherGUID, state: 1},
			// Windows has such entries of its own.
			{subkeyName: otherGUID, providerID: "Deploy Authority", state: 1},
			{subkeyName: "Status", discoveryURL: "https://mdm.example.com", providerID: "MS DM Server", state: 1},
		}, want: guid},
		{name: "left behind by unenrolling", entries: []enrollmentEntry{{subkeyName: guid, discoveryURL: discoveryURL, state: 4}}},
		{name: "unfinished beside what unenrolling from fleet left behind", entries: []enrollmentEntry{
			unfinished, {subkeyName: otherGUID, discoveryURL: discoveryURL, providerID: "Fleet", state: 4},
		}, want: guid},
		{name: "enrolled in fleet", entries: []enrollmentEntry{
			unfinished, {subkeyName: otherGUID, discoveryURL: discoveryURL, providerID: "Fleet", state: 1},
		}},
		{name: "another mdm's entry in a state fleet doesn't count", entries: []enrollmentEntry{
			unfinished, {subkeyName: otherGUID, discoveryURL: "https://mdm.example.com", providerID: "MS DM Server", state: 5},
		}},
		// Windows had applied Fleet's answer when the attempt was cut off, and never finished the enrollment.
		{name: "left by the interrupted attempt", entries: []enrollmentEntry{beingMade},
			interrupted: &interruptedAttempt{discoveryURL: strings.ToUpper(discoveryURL)}, want: guid},
		{name: "being made for another server's interrupted attempt", entries: []enrollmentEntry{beingMade},
			interrupted: &interruptedAttempt{discoveryURL: "https://other.example.com/api/mdm/microsoft/discovery"}},
		{name: "finished after the attempt was interrupted", entries: []enrollmentEntry{finished},
			interrupted: &interruptedAttempt{discoveryURL: discoveryURL, unenrolled: []string{otherGUID}}},
		// Windows takes an entry that is being removed through states that count.
		{name: "unenrolled for the interrupted attempt and not removed yet", entries: []enrollmentEntry{finished},
			interrupted: &interruptedAttempt{discoveryURL: discoveryURL, unenrolled: []string{strings.ToLower(guid)}}, want: guid},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, unfinishedEnrollment(tc.entries, discoveryURL, tc.interrupted))
		})
	}

	t.Run("only once it has been there long enough", func(t *testing.T) {
		// An enrollment that Windows is still making looks unfinished for a moment.
		var watch unfinishedEnrollmentWatch
		start := time.Now()
		assert.False(t, watch.seenLongEnough(guid, start))
		assert.False(t, watch.seenLongEnough(guid, start.Add(unfinishedEnrollmentMinAge-time.Second)))
		assert.True(t, watch.seenLongEnough(guid, start.Add(unfinishedEnrollmentMinAge)))
		watch.restart(start.Add(unfinishedEnrollmentMinAge))
		assert.False(t, watch.seenLongEnough(guid, start.Add(2*unfinishedEnrollmentMinAge-time.Second)), "unenrolled, and still there")
		assert.False(t, watch.seenLongEnough(otherGUID, start.Add(2*unfinishedEnrollmentMinAge)), "another enrollment starts over")
	})

	// Windows goes on making the enrollment after it returned from the attempt.
	readErr := errors.New("registry")
	for _, tc := range []struct {
		name string
		// reads are what the registry shows, one per read. The last one stays.
		reads [][]enrollmentEntry
		// readsFail is how many reads fail before those.
		readsFail  int
		wantWaited time.Duration
		wantErr    error
	}{
		{name: "finished when windows returns", reads: [][]enrollmentEntry{{finished}}},
		{name: "being made for another server", reads: [][]enrollmentEntry{{
			{subkeyName: otherGUID, discoveryURL: "https://mdm.example.com", providerID: "MS DM Server", state: 2},
		}}},
		{name: "finished later", reads: [][]enrollmentEntry{{unfinished}, {beingMade}, {finished}},
			wantWaited: 2 * enrollmentFinishPollInterval},
		{name: "finished once the registry can be read", reads: [][]enrollmentEntry{{finished}}, readsFail: 1,
			wantWaited: enrollmentFinishPollInterval},
		{name: "never finished", reads: [][]enrollmentEntry{{beingMade}}, wantWaited: unfinishedEnrollmentMinAge,
			wantErr: errEnrollmentStillBeingMade},
		{name: "registry never read", readsFail: 1 << 20, wantWaited: unfinishedEnrollmentMinAge, wantErr: readErr},
	} {
		t.Run("await finished: "+tc.name, func(t *testing.T) {
			var waited time.Duration
			err := awaitEnrollmentFinished(discoveryURL, func() ([]enrollmentEntry, error) {
				if tc.readsFail > 0 {
					tc.readsFail--
					return nil, readErr
				}
				entries := tc.reads[0]
				if len(tc.reads) > 1 {
					tc.reads = tc.reads[1:]
				}
				return entries, nil
			}, func(d time.Duration) { waited += d })
			require.ErrorIs(t, err, tc.wantErr)
			assert.Equal(t, tc.wantWaited, waited)
		})
	}
}

func TestResolveInterruptedAttempt(t *testing.T) {
	const (
		discoveryURL = "https://fleet.example.com/api/mdm/microsoft/discovery"
		guid         = "39771ECF-778A-41BD-AD7A-C6DA11E20FC8"
	)
	path := filepath.Join(t.TempDir(), "mdm-enroll-attempt")
	t.Cleanup(func() { interruptedAttemptState.Store(nil) })
	beingMade := enrollmentEntry{subkeyName: guid, discoveryURL: discoveryURL, providerID: "Fleet", state: 2}
	finished := enrollmentEntry{subkeyName: guid, discoveryURL: discoveryURL, providerID: "Fleet", state: 1}
	var removeErr, readErr error
	var entries []enrollmentEntry
	// unenrolls is the entry that fleetd unenrolls as unfinished, empty for none.
	var unenrolls string
	resolve := func() (bool, error) {
		return resolveInterruptedAttempt(path, func(url string) error {
			assert.Equal(t, discoveryURL, url)
			if unenrolls != "" {
				require.NoError(t, noteUnenrolling(unenrolls))
			}
			return removeErr
		}, func() ([]enrollmentEntry, error) { return entries, readErr })
	}
	requirePending := func(wantErr bool) {
		t.Helper()
		pending, err := resolve()
		assert.Equal(t, wantErr, err != nil, "%v", err)
		assert.True(t, pending)
		assert.True(t, interruptedAttemptState.Load().left(beingMade), "what Windows was making isn't trusted")
	}
	requireResolved := func() {
		t.Helper()
		pending, err := resolve()
		require.NoError(t, err)
		assert.False(t, pending)
		assert.Nil(t, interruptedAttemptState.Load())
		assert.NoFileExists(t, path, "the record is gone")
	}

	// No attempt was noted: every attempt that ran ended.
	requireResolved()

	// The attempt's record is still there, and Windows may still finish what it was making.
	require.NoError(t, writeAttemptRecord(path, discoveryURL))
	removeErr = errUnfinishedEnrollmentIsRecent
	requirePending(false)
	// Noting an entry in the record fails: the entry isn't noted, so fleetd tries again.
	require.NoError(t, os.Mkdir(path+".tmp", 0o700))
	require.Error(t, noteUnenrolling(guid))
	require.NoError(t, os.Remove(path+".tmp"))
	assert.False(t, interruptedAttemptState.Load().left(finished))
	// Nothing resolves it while fleetd can't tell: removing it fails, it's still there (fleetd leaves it beside another MDM
	// server's), or the registry or the record can't be read.
	removeErr = errors.New("access denied")
	requirePending(true)
	removeErr, entries = nil, []enrollmentEntry{{discoveryURL: "https://other.example.com", providerID: "Other", state: 1}, beingMade}
	requirePending(true)
	entries, readErr = nil, errors.New("registry")
	requirePending(true)
	readErr = nil
	require.NoError(t, os.Rename(path, path+".kept"))
	require.NoError(t, os.Mkdir(path, 0o700))
	requirePending(true)
	require.NoError(t, os.Remove(path))
	require.NoError(t, os.Rename(path+".kept", path))

	// Windows finished it.
	entries = []enrollmentEntry{finished}
	requireResolved()

	// Another attempt is cut off, and fleetd unenrolls what it left. While Windows removes that entry it shows a state that counts,
	// and it still isn't the device's enrollment, not after fleetd restarts either.
	require.NoError(t, writeAttemptRecord(path, discoveryURL))
	unenrolls = guid
	requirePending(true)
	unenrolls = ""
	interruptedAttemptState.Store(nil)
	requirePending(true)
	// Windows removed it, and left the entry in the state that doesn't count.
	entries = []enrollmentEntry{{subkeyName: guid, discoveryURL: discoveryURL, providerID: "Fleet", state: 4}}
	requireResolved()
}

func TestEnrollError(t *testing.T) {
	apiErr := errors.New("RegisterDeviceWithManagement failed: The specified account does not exist. (0x80070525 - 2147943717)")
	for _, tc := range []struct {
		name         string
		code         uintptr
		noSignedUser bool
	}{
		{name: "nobody is signed in", code: 0x80070525, noSignedUser: true},
		{name: "another failure", code: 0x8018002b},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := enrollError(tc.code, apiErr)
			assert.Equal(t, tc.noSignedUser, errors.Is(err, ErrNoSignedInUser))
			assert.Equal(t, apiErr.Error(), err.Error(), "the text IT searches logs for stays")
		})
	}
}

func TestUnenrollCallReturnsItsResult(t *testing.T) {
	var calls unenrollCalls
	wantErr := errors.New("unenroll failed")

	require.NoError(t, calls.run(func() error { return nil }, time.Second))
	require.ErrorIs(t, calls.run(func() error { return wantErr }, time.Second), wantErr)
	// The failed call is over, so the next attempt makes a new call.
	require.NoError(t, calls.run(func() error { return nil }, time.Second))
}

func TestUnenrollCallThatNeverReturnsTimesOut(t *testing.T) {
	var calls unenrollCalls
	release := make(chan struct{})
	defer close(release)
	var started atomic.Int32

	hung := func() error {
		started.Add(1)
		<-release
		return nil
	}

	start := time.Now()
	err := calls.run(hung, 50*time.Millisecond)
	require.ErrorContains(t, err, "did not return within")
	assert.Less(t, time.Since(start), 5*time.Second)

	// Later attempts don't start more calls, and they don't wait for the timeout again either.
	for range 3 {
		start = time.Now()
		require.ErrorContains(t, calls.run(hung, 5*time.Second), "still running")
		assert.Less(t, time.Since(start), time.Second)
	}
	assert.Equal(t, int32(1), started.Load())
}

func TestUnenrollCallThatReturnsLateIsPickedUpByTheNextAttempt(t *testing.T) {
	var calls unenrollCalls
	release := make(chan struct{})
	var started atomic.Int32

	require.ErrorContains(t, calls.run(func() error {
		started.Add(1)
		<-release
		return nil
	}, 50*time.Millisecond), "did not return within")

	// Windows returns from the stuck call after fleetd stopped waiting for it.
	close(release)
	require.Eventually(t, func() bool {
		calls.mu.Lock()
		defer calls.mu.Unlock()
		return calls.current == nil
	}, 5*time.Second, 10*time.Millisecond)

	var nextStarted atomic.Bool
	require.NoError(t, calls.run(func() error {
		nextStarted.Store(true)
		return nil
	}, 5*time.Second))
	assert.True(t, nextStarted.Load(), "the next attempt should make a new call once the stuck one returned")
	assert.Equal(t, int32(1), started.Load())
}

func TestUnenrollCallPendingWhileStuck(t *testing.T) {
	var calls unenrollCalls
	assert.False(t, calls.pending())

	release := make(chan struct{})
	require.ErrorContains(t, calls.run(func() error {
		<-release
		return nil
	}, 50*time.Millisecond), "did not return within")
	assert.True(t, calls.pending(), "a call that timed out is still running")

	close(release)
	require.Eventually(t, func() bool { return !calls.pending() }, 5*time.Second, 10*time.Millisecond)
}

func TestUnenrollTimeoutIsABackstop(t *testing.T) {
	// Long enough that a slow but working call isn't cut off, short enough that fleetd doesn't look stuck.
	assert.GreaterOrEqual(t, unenrollTimeout, time.Minute)
	assert.LessOrEqual(t, unenrollTimeout, 5*time.Minute)
}
