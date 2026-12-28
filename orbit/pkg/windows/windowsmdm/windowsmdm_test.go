package windowsmdm

import (
	"errors"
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
	// What a power cut a few seconds later leaves, and what a healthy enrollment looks like while its call runs.
	beingMade := enrollmentEntry{subkeyName: guid, discoveryURL: discoveryURL, providerID: "Fleet", state: 2}

	testCases := []struct {
		name    string
		entries []enrollmentEntry
		// want is the entry to unenroll from, empty for none.
		// interruptedURL is the discovery URL of an enrollment call that never returned.
		interruptedURL string
		want           string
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
		// Windows had applied Fleet's answer when the call stopped, and never finished the enrollment.
		{name: "left by the interrupted call", entries: []enrollmentEntry{beingMade}, interruptedURL: strings.ToUpper(discoveryURL), want: guid},
		{name: "being made while no call was interrupted", entries: []enrollmentEntry{beingMade}},
		{name: "being made for another server's interrupted call", entries: []enrollmentEntry{beingMade},
			interruptedURL: "https://other.example.com/api/mdm/microsoft/discovery"},
		{name: "finished after the call was interrupted", entries: []enrollmentEntry{
			{subkeyName: guid, discoveryURL: discoveryURL, providerID: "Fleet", state: 1},
		}, interruptedURL: discoveryURL},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, unfinishedEnrollment(tc.entries, discoveryURL, tc.interruptedURL))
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
	})
}

func TestSettleInterruptedCall(t *testing.T) {
	const discoveryURL = "https://fleet.example.com/api/mdm/microsoft/discovery"
	path := filepath.Join(t.TempDir(), "mdm-enroll-call")
	t.Cleanup(func() { interruptedCallURL.Store(nil) })
	beingMade := enrollmentEntry{discoveryURL: discoveryURL, providerID: "Fleet", state: 2}
	var removeErr error
	var removeCalls int
	settle := func() (bool, error) {
		return settleInterruptedCall(path, func(url string) error {
			removeCalls++
			assert.Equal(t, discoveryURL, url)
			return removeErr
		})
	}

	// No call was noted: every call that ran returned.
	pending, err := settle()
	require.NoError(t, err)
	assert.False(t, pending)
	assert.Zero(t, removeCalls)
	assert.False(t, leftByInterruptedCall(beingMade, interruptedCall()), "an enrollment that a running call is making counts")
	assert.False(t, leftByInterruptedCall(enrollmentEntry{state: 2}, interruptedCall()), "an entry without a discovery URL")

	// The call's record is still there. What Windows was making isn't trusted while it may still finish it, or while removing it fails.
	require.NoError(t, writeCallRecord(path, discoveryURL))
	require.NoError(t, writeCallRecord(path, discoveryURL), "the same call again")
	for _, removeErr = range []error{errUnfinishedEnrollmentIsRecent, errors.New("access denied")} {
		pending, err = settle()
		assert.Equal(t, !errors.Is(removeErr, errUnfinishedEnrollmentIsRecent), err != nil)
		assert.True(t, pending)
		assert.True(t, leftByInterruptedCall(beingMade, interruptedCall()))
	}

	// Windows finished it, or fleetd removed it.
	removeErr = nil
	pending, err = settle()
	require.NoError(t, err)
	assert.False(t, pending)
	assert.Empty(t, interruptedCall())
	got, err := readCallRecord(path)
	require.NoError(t, err)
	assert.Empty(t, got, "the record is gone")
	require.NoError(t, removeCallRecord(path), "already gone")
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
