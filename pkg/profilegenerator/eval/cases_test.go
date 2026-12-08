package eval

import (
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
