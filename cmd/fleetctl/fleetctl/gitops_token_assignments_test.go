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
		held    []string
	}{
		{"replaced fleet is kept", []fleet.TeamTuple{a, b}, []any{"New", "B"}, []any{"B", "A"}, []string{"A"}},
		{"existing fleet added in the same run", []fleet.TeamTuple{a}, []any{"New", "B"}, []any{"B", "A"}, []string{"A"}},
		{"Unassigned is kept", []fleet.TeamTuple{unassigned}, []any{"New"}, []any{"Unassigned"}, []string{"Unassigned"}},
		{"Unassigned stays in any letter case", []fleet.TeamTuple{unassigned}, []any{"New", "unassigned"}, []any{"unassigned"}, nil},
		{"All fleets is kept alone", []fleet.TeamTuple{}, []any{"New", "B"}, []any{"All fleets"}, []string{"All fleets"}},
		{"token without fleets", nil, []any{"New", "B"}, []any{"B"}, nil},
		{"no missing fleet applies as written", []fleet.TeamTuple{a, b}, []any{"B"}, []any{"B"}, nil},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			settings := []any{map[string]any{"location": "Cafe\u0301", "fleets": tt.fleets}}
			got, held := vppConfigWithoutMissingFleets(settings, []string{"New"}, []*fleet.VPPTokenDB{{Location: "Caf\u00e9", Teams: tt.current}})
			assert.Equal(t, tt.held, held)
			assert.Equal(t, []any{map[string]any{"location": "Cafe\u0301", "fleets": tt.want}}, got)
		})
	}

	t.Run("unknown token", func(t *testing.T) {
		settings := []any{map[string]any{"location": "Mars", "fleets": []any{"New", "B"}}}
		got, held := vppConfigWithoutMissingFleets(settings, []string{"New"}, nil)
		assert.Empty(t, held)
		assert.Equal(t, []any{map[string]any{"location": "Mars", "fleets": []any{"B"}}}, got)
	})
}

func TestVPPFleetsCover(t *testing.T) {
	names := []string{"unassigned", "Cafe\u0301", "workstations"}
	assert.True(t, vppFleetsCover(names, "Unassigned"))
	assert.True(t, vppFleetsCover(names, "Caf\u00e9"))
	assert.False(t, vppFleetsCover(names, "Workstations"), "the server rejects a fleet name in the wrong letter case")
	assert.True(t, vppFleetsCover([]string{"All fleets"}, "Workstations"))
	assert.False(t, vppFleetsCover(nil, "Workstations"))
}

func TestHasAppleAppStoreApp(t *testing.T) {
	for platform, want := range map[string]bool{"": true, "darwin": true, "ios": true, "ipados": true, "tvos": true, "windows": false, "android": false} {
		assert.Equal(t, want, hasAppleAppStoreApp([]*fleet.TeamSpecAppStoreApp{{Platform: "windows"}, {Platform: platform}}), platform)
	}
	assert.False(t, hasAppleAppStoreApp(nil))
}
