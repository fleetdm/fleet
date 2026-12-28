package windowsmdm

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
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
		{name: "unfinished without a state", entries: []enrollmentEntry{{subkeyName: guid, discoveryURL: discoveryURL}}, want: guid},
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
		{name: "unfinished in another server", entries: []enrollmentEntry{
			unfinished, {subkeyName: otherGUID, discoveryURL: "https://other.example.com/api/mdm/microsoft/discovery", state: 2},
		}},
		{name: "entry that isn't named as an enrollment", entries: []enrollmentEntry{
			{subkeyName: "Status", discoveryURL: discoveryURL, state: 2},
		}},
		{name: "no enrollments"},
		// Windows had applied Fleet's answer when the attempt was cut off, and never finished the enrollment.
		{name: "left by the interrupted attempt", entries: []enrollmentEntry{beingMade},
			interrupted: &interruptedAttempt{discoveryURL: strings.ToUpper(discoveryURL)}, want: guid},
		{name: "being made while no attempt was interrupted", entries: []enrollmentEntry{beingMade}},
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
		assert.False(t, watch.seenLongEnough(otherGUID, start.Add(unfinishedEnrollmentMinAge)), "another enrollment starts over")
		assert.False(t, watch.seenLongEnough("", start.Add(2*unfinishedEnrollmentMinAge)), "none")
		assert.False(t, watch.seenLongEnough(guid, start.Add(2*unfinishedEnrollmentMinAge)), "back after it was gone")
		assert.True(t, watch.seenLongEnough(guid, start.Add(3*unfinishedEnrollmentMinAge)))
		watch.restart(start.Add(3 * unfinishedEnrollmentMinAge))
		assert.False(t, watch.seenLongEnough(guid, start.Add(4*unfinishedEnrollmentMinAge-time.Second)), "unenrolled, and still there")
	})
}

func TestSettleInterruptedAttempt(t *testing.T) {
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
	var removeCalls int
	// unenrolls is the entry that fleetd unenrolls as unfinished, empty for none.
	var unenrolls string
	settle := func() (bool, error) {
		return settleInterruptedAttempt(path, func(url string) error {
			removeCalls++
			assert.Equal(t, discoveryURL, url)
			if unenrolls != "" {
				require.NoError(t, noteUnenrolling(unenrolls))
			}
			return removeErr
		}, func() ([]enrollmentEntry, error) { return entries, readErr })
	}
	requirePending := func(wantErr bool) {
		t.Helper()
		pending, err := settle()
		assert.Equal(t, wantErr, err != nil, "%v", err)
		assert.True(t, pending)
		assert.True(t, interruptedAttemptState.Load().left(beingMade), "what Windows was making isn't trusted")
	}
	requireSettled := func() {
		t.Helper()
		pending, err := settle()
		require.NoError(t, err)
		assert.False(t, pending)
		assert.Nil(t, interruptedAttemptState.Load())
		got, _, err := readAttemptRecord(path)
		require.NoError(t, err)
		assert.Empty(t, got, "the record is gone")
	}

	// No attempt was noted: every attempt that ran ended.
	requireSettled()
	assert.Zero(t, removeCalls)
	assert.False(t, interruptedAttemptState.Load().left(beingMade), "an enrollment that a running attempt is making counts")

	// The attempt's record is still there, and Windows may still finish what it was making.
	require.NoError(t, writeAttemptRecord(path, discoveryURL))
	require.NoError(t, writeAttemptRecord(path, discoveryURL), "the same attempt again")
	removeErr = errUnfinishedEnrollmentIsRecent
	requirePending(false)
	assert.False(t, interruptedAttemptState.Load().left(enrollmentEntry{state: 2}), "an entry without a discovery URL")
	// Nothing settles it while fleetd can't tell: removing it fails, it's still there (fleetd leaves it beside another MDM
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
	requireSettled()
	require.NoError(t, removeAttemptRecord(path), "already gone")

	// Another attempt is cut off, and fleetd unenrolls what it left. While Windows removes that entry it shows a state that counts,
	// and it still isn't the device's enrollment, not after fleetd restarts either.
	require.NoError(t, writeAttemptRecord(path, discoveryURL))
	entries, removeErr = []enrollmentEntry{beingMade}, errUnfinishedEnrollmentIsRecent
	requirePending(false)
	// Noting the entry in the record fails: the record is kept and the entry isn't noted, so fleetd tries again.
	require.NoError(t, os.Mkdir(path+".tmp", 0o700))
	require.Error(t, noteUnenrolling(guid))
	require.NoError(t, os.Remove(path+".tmp"))
	assert.False(t, interruptedAttemptState.Load().left(finished))
	kept, _, err := readAttemptRecord(path)
	require.NoError(t, err)
	require.Equal(t, discoveryURL, kept)
	entries, removeErr, unenrolls = []enrollmentEntry{finished}, nil, guid
	for _, forget := range []func(){
		func() {},
		func() { interruptedAttemptState.Store(nil) },
	} {
		forget()
		pending, err := settle()
		require.ErrorIs(t, err, errInterruptedEnrollmentRemains)
		assert.True(t, pending)
		assert.True(t, interruptedAttemptState.Load().left(finished))
		unenrolls = ""
	}
	// Windows removed it, and left the entry in the state that doesn't count.
	entries = []enrollmentEntry{{subkeyName: guid, discoveryURL: discoveryURL, providerID: "Fleet", state: 4}}
	requireSettled()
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
