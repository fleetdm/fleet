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
		assert.Contains(t, []profilegenerator.ProfileType{mobileconfig, ddm, csp, android}, c.ProfileType, c.ID)
		require.NoError(t, c.validate())
		if c.Fleet != nil {
			assert.Contains(t, []profilegenerator.ProfileType{"", mobileconfig, ddm, RouteDecline}, c.Fleet.RoutesTo, c.ID)
		}
	}
}

func TestValidate(t *testing.T) {
	routesElsewhere := Case{ID: "x", ProfileType: mobileconfig, Fleet: &FleetRequest{RoutesTo: ddm}}
	require.EqualError(t, routesElsewhere.validate(), "the case x routes to ddm as a Fleet request, so it needs a Fleet.Expect for that format")

	routesElsewhere.Fleet.Expect = &Expect{}
	require.NoError(t, routesElsewhere.validate())
	require.NoError(t, Case{ProfileType: mobileconfig, Fleet: &FleetRequest{RoutesTo: mobileconfig}}.validate())
	require.NoError(t, Case{ProfileType: mobileconfig, Fleet: &FleetRequest{RoutesTo: RouteDecline}}.validate())
}

func TestFleetExpectations(t *testing.T) {
	own := Expect{MustContain: []string{"own"}}
	fleet := &Expect{MustContain: []string{"fleet"}}
	cases := []struct {
		name      string
		c         Case
		wantRoute profilegenerator.ProfileType
		want      Expect
	}{
		{"Apple case routes to its own type", Case{ProfileType: ddm, Expect: own}, ddm, own},
		{"Apple case expecting a decline leaves the route unchecked", Case{ProfileType: mobileconfig, Expect: Expect{ExpectFailure: true}}, "", Expect{ExpectFailure: true}},
		{"routes elsewhere", Case{ProfileType: mobileconfig, Expect: own, Fleet: &FleetRequest{RoutesTo: ddm, Expect: fleet}}, ddm, *fleet},
		{"declines at routing", Case{ProfileType: mobileconfig, Expect: own, Fleet: &FleetRequest{RoutesTo: RouteDecline}}, RouteDecline, Expect{ExpectFailure: true}},
		{"declines at generation", Case{ProfileType: mobileconfig, Expect: own, Fleet: &FleetRequest{Expect: &Expect{ExpectFailure: true}}}, mobileconfig, Expect{ExpectFailure: true}},
		{"not Apple", Case{ProfileType: csp, Expect: own}, "", own},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			route, expect := c.c.FleetExpectations()
			assert.Equal(t, c.wantRoute, route)
			assert.Equal(t, c.want, expect)
		})
	}
}
