package eval

import (
	"slices"
	"testing"

	"github.com/fleetdm/fleet/v4/pkg/profilegenerator"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCases(t *testing.T) {
	require.NotEmpty(t, Cases())
	ids := map[string]struct{}{}
	for _, c := range Cases() {
		assert.NotContains(t, ids, c.ID, "repeated case ID")
		ids[c.ID] = struct{}{}
		assert.NotEmpty(t, c.Instructions, c.ID)
		assert.Contains(t, []profilegenerator.Platform{apple, windows, android}, c.Platform, c.ID)
		if c.Platform == apple {
			assert.Contains(t, []profilegenerator.ProfileType{"", mobileconfig, ddm, RouteDecline}, c.RoutesTo, c.ID)
		} else {
			assert.Empty(t, c.RoutesTo, c.ID)
		}
		// A request the router declines is never generated, and one routed nowhere in particular is declined at
		// generation.
		if c.RoutesTo == RouteDecline || c.Platform == apple && c.RoutesTo == "" {
			assert.True(t, c.Expect.ExpectFailure, c.ID)
		}
	}
}

func TestInactivityZeroMinutesCaseAcceptsHoweverTheReasonIsWorded(t *testing.T) {
	i := slices.IndexFunc(Cases(), func(c Case) bool { return c.ID == "csp-device-lock-inactivity-zero-minutes" })
	require.NotEqual(t, -1, i)
	expect := Cases()[i].Expect
	for _, reason := range []string{
		"DeviceLock/MaxInactivityTimeDeviceLock treats 0 as no inactivity timeout, not an immediate lock. The shortest locking timeout for this setting is 1 minute.",
		"A value of 0 means no timeout, so the device never locks. Use 1 for the shortest one.",
	} {
		assert.Empty(t, CheckDeclineReason(reason, expect), reason)
	}
	assert.NotEmpty(t, CheckDeclineReason("0 is not a valid timeout. The shortest is 1 minute.", expect))
}
