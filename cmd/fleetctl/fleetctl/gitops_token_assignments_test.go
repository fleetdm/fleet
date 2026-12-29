package fleetctl

import (
	"testing"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/stretchr/testify/assert"
)

func TestABMConfigWithoutMissingFleets(t *testing.T) {
	tokens := []*fleet.ABMToken{{
		OrganizationName: "Caf\u00e9",
		MacOSTeam:        fleet.ABMTokenTeam{ID: 1, Name: "Mac"},
		IOSTeam:          fleet.ABMTokenTeam{ID: 2, Name: "iPhone"},
		IPadOSTeam:       fleet.ABMTokenTeam{ID: 3, Name: "iPad"},
		TvOSTeam:         fleet.ABMTokenTeam{ID: 4, Name: "TV"},
		BYODTeam:         fleet.ABMTokenTeam{ID: 0, Name: fleet.DisplayNameNoTeam},
	}}
	settings := []any{
		map[string]any{
			"organization_name": "Cafe\u0301", // decomposed
			"macos_fleet":       "New",
			"ios_fleet":         "Other",
			"ipados_fleet":      "New",
			"tvos_fleet":        "New",
			"byod_fleet":        "New",
		},
		map[string]any{"organization_name": "Unknown", "macos_fleet": "New"},
	}

	got := abmConfigWithoutMissingFleets(settings, []string{"New"}, tokens)

	assert.Equal(t, []any{
		map[string]any{
			"organization_name": "Cafe\u0301",
			"macos_fleet":       "Mac",
			"ios_fleet":         "Other",
			"ipados_fleet":      "iPad",
			"tvos_fleet":        "TV",
			"byod_fleet":        "",
		},
		map[string]any{"organization_name": "Unknown", "macos_fleet": ""},
	}, got)
	assert.Equal(t, "New", settings[0].(map[string]any)["macos_fleet"], "the original config is applied at the end of the run")
}

func TestVPPConfigWithoutMissingFleets(t *testing.T) {
	a, b := fleet.TeamTuple{ID: 1, Name: "A"}, fleet.TeamTuple{ID: 2, Name: "B"}
	unassigned := fleet.TeamTuple{ID: 0, Name: fleet.DisplayNameNoTeam}

	cases := []struct {
		name    string
		current []fleet.TeamTuple
		fleets  []any
		want    []any
	}{
		{"replaced fleet is kept", []fleet.TeamTuple{a, b}, []any{"New", "B"}, []any{"B", "A"}},
		{"existing fleet added in the same run", []fleet.TeamTuple{a}, []any{"New", "B"}, []any{"B", "A"}},
		{"Unassigned is kept", []fleet.TeamTuple{unassigned}, []any{"New"}, []any{"Unassigned"}},
		{"All fleets is kept alone", []fleet.TeamTuple{}, []any{"New", "B"}, []any{"All fleets"}},
		{"token without fleets", nil, []any{"New", "B"}, []any{"B"}},
		{"no missing fleet applies as written", []fleet.TeamTuple{a, b}, []any{"B"}, []any{"B"}},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			settings := []any{map[string]any{"location": "Cafe\u0301", "fleets": tt.fleets}}
			got := vppConfigWithoutMissingFleets(settings, []string{"New"}, []*fleet.VPPTokenDB{{Location: "Caf\u00e9", Teams: tt.current}})
			assert.Equal(t, []any{map[string]any{"location": "Cafe\u0301", "fleets": tt.want}}, got)
		})
	}

	t.Run("unknown token", func(t *testing.T) {
		settings := []any{map[string]any{"location": "Mars", "fleets": []any{"New", "B"}}}
		got := vppConfigWithoutMissingFleets(settings, []string{"New"}, nil)
		assert.Equal(t, []any{map[string]any{"location": "Mars", "fleets": []any{"B"}}}, got)
	})
}
