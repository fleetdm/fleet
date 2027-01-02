package fleet

import (
	"errors"
	"testing"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/stretchr/testify/require"
)

func TestFindCustomHostVitalIDs(t *testing.T) {
	t.Run("both token forms and dedupe", func(t *testing.T) {
		doc := `
#!/bin/sh
echo $FLEET_HOST_VITAL_1
echo words${FLEET_HOST_VITAL_2}words
echo $FLEET_HOST_VITAL_1 again
`
		ids := FindCustomHostVitalIDs(doc)
		require.ElementsMatch(t, []uint{1, 2}, ids)
	})

	t.Run("ignores non-numeric and zero suffixes", func(t *testing.T) {
		doc := `$FLEET_HOST_VITAL_ABC ${FLEET_HOST_VITAL_} $FLEET_HOST_VITAL_0 $FLEET_HOST_VITAL_12X $FLEET_HOST_VITAL_7`
		ids := FindCustomHostVitalIDs(doc)
		require.Equal(t, []uint{7}, ids)
	})

	t.Run("no tokens", func(t *testing.T) {
		require.Empty(t, FindCustomHostVitalIDs("no vitals here $FLEET_SECRET_FOO $FLEET_VAR_HOST_UUID"))
	})

	t.Run("does not match a longer variable that starts with the prefix name", func(t *testing.T) {
		// FLEET_VAR_ prefix should not be caught.
		require.Empty(t, FindCustomHostVitalIDs("$FLEET_VAR_HOST_VITAL_1"))
	})
}

func TestMissingCustomHostVitalsError(t *testing.T) {
	single := MissingCustomHostVitalsError{MissingIDs: []uint{5}}
	require.Contains(t, single.Error(), `"$FLEET_HOST_VITAL_5"`)
	require.Contains(t, single.Error(), "Custom host vital ")

	multi := MissingCustomHostVitalsError{MissingIDs: []uint{5, 9}}
	require.Contains(t, multi.Error(), "Custom host vitals")
	require.Contains(t, multi.Error(), `"$FLEET_HOST_VITAL_5"`)
	require.Contains(t, multi.Error(), `"$FLEET_HOST_VITAL_9"`)
}

func TestCustomHostVitalUsedInfoMessage(t *testing.T) {
	cases := []struct {
		name   string
		entity EntityUsingCustomHostVital
		want   string
	}{
		{
			name:   "host name template",
			entity: EntityUsingCustomHostVital{Type: CustomHostVitalEntityHostNameTemplate, FleetName: "Workstations"},
			want:   `Custom host vital "FUNCTION" (used as $FLEET_HOST_VITAL_5) is used by the host name template in the "Workstations" fleet. Please edit or clear the host name template and try again.`,
		},
		{
			name:   "global label",
			entity: EntityUsingCustomHostVital{Type: CustomHostVitalEntityLabel, Name: "Engineers"},
			want:   `Custom host vital "FUNCTION" (used as $FLEET_HOST_VITAL_5) is used by the "Engineers" label. Please edit the label using GitOps or delete the label and try again.`,
		},
		{
			name:   "fleet label",
			entity: EntityUsingCustomHostVital{Type: CustomHostVitalEntityLabel, Name: "Engineers", FleetName: "Workstations"},
			want:   `Custom host vital "FUNCTION" (used as $FLEET_HOST_VITAL_5) is used by the "Engineers" label in the "Workstations" fleet. Please edit the label using GitOps or delete the label and try again.`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			info := CustomHostVitalUsedInfo{CustomHostVitalID: 5, CustomHostVitalName: "FUNCTION", Entity: tc.entity}
			require.Equal(t, tc.want, info.Message())
			require.Equal(t, tc.want, (&CustomHostVitalUsedError{CustomHostVitalUsedInfo: info}).Error())
		})
	}
}

func TestMissingCustomHostVitalValueError(t *testing.T) {
	single := MissingCustomHostVitalValueError{MissingIDs: []uint{5}, MissingNames: []string{"Asset tag"}}
	require.Equal(
		t,
		"Couldn't populate the custom host vital Asset tag ($FLEET_HOST_VITAL_5) because there's no value set for this host.",
		single.Error(),
	)
	// Distinct from the upload-time "is not defined" wording.
	require.NotContains(t, single.Error(), "is not defined")

	multi := MissingCustomHostVitalValueError{MissingIDs: []uint{5, 9}, MissingNames: []string{"Asset tag", "Department"}}
	require.Contains(t, multi.Error(), "custom host vitals")
	require.Contains(t, multi.Error(), "Asset tag ($FLEET_HOST_VITAL_5)")
	require.Contains(t, multi.Error(), "Department ($FLEET_HOST_VITAL_9)")
}

// TestIsInvalidReferencedCustomHostVitalsError covers the classification
// callers of ValidateReferencedCustomHostVitals rely on to decide whether to
// report a 422 (unknown ID / malformed reference) or propagate the error as-is
// (any other error, e.g. a wrapped DB failure, which must surface as a 500).
func TestIsInvalidReferencedCustomHostVitalsError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"unknown vital id", &MissingCustomHostVitalsError{MissingIDs: []uint{5}}, true},
		{"malformed reference", &InvalidCustomHostVitalRefError{Refs: []string{"FLEET_HOST_VITAL_asset_tag"}}, true},
		{"plain infra error", errors.New("connection refused"), false},
		{"wrapped infra error", ctxerr.Wrap(t.Context(), errors.New("connection refused"), "validating custom host vitals"), false},
		{"nil", nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			require.Equal(t, c.want, IsInvalidReferencedCustomHostVitalsError(c.err))
		})
	}
}

func TestDiffCustomHostVitals(t *testing.T) {
	vitals := func(names ...string) []CustomHostVital {
		out := make([]CustomHostVital, 0, len(names))
		for i, name := range names {
			out = append(out, CustomHostVital{ID: uint(i + 1), Name: name}) //nolint:gosec // dismiss G115
		}
		return out
	}
	desired := func(names ...string) []CustomHostVital {
		out := make([]CustomHostVital, 0, len(names))
		for _, name := range names {
			out = append(out, CustomHostVital{Name: name})
		}
		return out
	}

	cases := []struct {
		name       string
		existing   []CustomHostVital
		desired    []CustomHostVital
		wantCreate []string
		wantRename []CustomHostVitalRename
		wantDelete []CustomHostVital
	}{
		{
			name:     "same names change nothing",
			existing: vitals("Asset tag", "Function"),
			desired:  desired("Function", "Asset tag"),
		},
		{
			name:       "a case-only change renames",
			existing:   vitals("Function", "Department"),
			desired:    desired("FUNCTION", "Role"),
			wantCreate: []string{"Role"},
			wantRename: []CustomHostVitalRename{{ID: 1, From: "Function", To: "FUNCTION"}},
			wantDelete: []CustomHostVital{{ID: 2, Name: "Department"}},
		},
		{
			name:       "an exact match wins over a case-only match",
			existing:   vitals("Ӏ tag", "ӏ tag"),
			desired:    desired("Ӏ tag"),
			wantDelete: []CustomHostVital{{ID: 2, Name: "ӏ tag"}},
		},
		{
			name:       "a name that matches several vitals only by case creates a new one",
			existing:   vitals("Ӏ tag", "ӏ tag"),
			desired:    desired("Ӏ TAG"),
			wantCreate: []string{"Ӏ TAG"},
			wantDelete: []CustomHostVital{{ID: 1, Name: "Ӏ tag"}, {ID: 2, Name: "ӏ tag"}},
		},
		{
			name:       "an accent-only change deletes and creates",
			existing:   vitals("Cafe"),
			desired:    desired("Café"),
			wantCreate: []string{"Café"},
			wantDelete: []CustomHostVital{{ID: 1, Name: "Cafe"}},
		},
		{
			name:       "a different Unicode normalization renames",
			existing:   vitals("Café"),
			desired:    desired("Café"),
			wantRename: []CustomHostVitalRename{{ID: 1, From: "Café", To: "Café"}},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			create, rename, del := DiffCustomHostVitals(c.existing, c.desired)
			require.Equal(t, c.wantCreate, create)
			require.Equal(t, c.wantRename, rename)
			require.Equal(t, c.wantDelete, del)
		})
	}
}
