package windowsmdm

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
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
