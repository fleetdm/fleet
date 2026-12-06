package mysql

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/android"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCustomHostVitals(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"CreateCustomHostVital", testCreateCustomHostVital},
		{"UpsertCustomHostVitals", testUpsertCustomHostVitals},
		{"ListCustomHostVitals", testListCustomHostVitals},
		{"UpdateCustomHostVital", testUpdateCustomHostVital},
		{"SetAndGetHostCustomHostVitals", testSetAndGetHostCustomHostVitals},
		{"GetCustomHostVitals", testGetCustomHostVitals},
		{"DeleteCustomHostVital", testDeleteCustomHostVital},
		{"DeleteUsedCustomHostVital", testDeleteUsedCustomHostVital},
		{"SetHostValueResendsReferencingProfiles", testSetHostCustomHostVitalValueResendsProfiles},
		{"SetHostValueResendsReferencingAndroidAppConfigs", testSetHostCustomHostVitalValueResendsAndroidAppConfigs},
		{"SetHostValueResendsReferencingAppleAppStoreAppConfigs", testSetHostCustomHostVitalValueResendsAppleAppStoreAppConfigs},
		{"SetHostValueResendsReferencingDeviceName", testSetHostCustomHostVitalValueResendsDeviceName},
		{"ReconcileSnapshotMarksVitalDeclarations", testReconcileSnapshotMarksVitalDeclarations},
		{"ValidateReferencedCustomHostVitalsRejectsMalformed", testValidateReferencedCustomHostVitalsRejectsMalformed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)
			c.fn(t, ds)
		})
	}
}

// createCustomHostVital is a test helper that creates a definition and returns its id.
func createCustomHostVital(t *testing.T, ds *Datastore, name string) uint {
	v, err := ds.CreateCustomHostVital(t.Context(), name)
	require.NoError(t, err)
	return v.ID
}

func testCreateCustomHostVital(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	vital, err := ds.CreateCustomHostVital(ctx, "Asset tag")
	require.NoError(t, err)
	require.NotZero(t, vital.ID)
	require.Equal(t, "Asset tag", vital.Name)
	require.NotEmpty(t, vital.CreatedAt)
	require.NotEmpty(t, vital.UpdatedAt)

	stored, err := ds.GetCustomHostVitals(ctx, []uint{vital.ID})
	require.NoError(t, err)
	require.Equal(t, []fleet.CustomHostVital{vital}, stored)

	// Duplicate name surfaces AlreadyExistsError.
	dup, err := ds.CreateCustomHostVital(ctx, "Asset tag")
	require.Error(t, err)
	var aee fleet.AlreadyExistsError
	require.ErrorAs(t, err, &aee)
	require.Zero(t, dup.ID)
}

// vitalNames is a test helper that extracts the Name of each vital, for use with require.ElementsMatch.
func vitalNames(vitals []fleet.CustomHostVital) []string {
	out := make([]string, 0, len(vitals))
	for _, v := range vitals {
		out = append(out, v.Name)
	}
	return out
}

func testUpsertCustomHostVitals(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	list := func() []fleet.CustomHostVital {
		vitals, _, _, err := ds.ListCustomHostVitals(ctx, fleet.ListOptions{})
		require.NoError(t, err)
		return vitals
	}

	// Empty incoming set against no existing definitions is a no-op.
	created, renamed, deleted, err := ds.UpsertCustomHostVitals(ctx, nil)
	require.NoError(t, err)
	require.Empty(t, created)
	require.Empty(t, renamed)
	require.Empty(t, deleted)
	require.Empty(t, list())

	// Initial apply creates all named vitals.
	created, renamed, deleted, err = ds.UpsertCustomHostVitals(ctx, []fleet.CustomHostVital{{Name: "Function"}, {Name: "Department"}})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"Function", "Department"}, vitalNames(created))
	require.Empty(t, renamed)
	require.Empty(t, deleted)
	require.ElementsMatch(t, []string{"Function", "Department"}, vitalNames(list()))

	byName := make(map[string]uint)
	for _, v := range list() {
		byName[v.Name] = v.ID
	}
	funcID := byName["Function"]

	// Re-applying the same set keeps the existing rows (matched by name), not
	// recreated, and reports no created/deleted vitals.
	created, renamed, deleted, err = ds.UpsertCustomHostVitals(ctx, []fleet.CustomHostVital{{Name: "Function"}, {Name: "Department"}})
	require.NoError(t, err)
	require.Empty(t, created)
	require.Empty(t, renamed)
	require.Empty(t, deleted)
	for _, v := range list() {
		if v.Name == "Function" {
			require.Equal(t, funcID, v.ID)
		}
	}

	// A name absent from the incoming set ("Department") is deleted; a new name
	// ("Role") is inserted.
	created, renamed, deleted, err = ds.UpsertCustomHostVitals(ctx, []fleet.CustomHostVital{{Name: "Function"}, {Name: "Role"}})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"Role"}, vitalNames(created))
	require.Empty(t, renamed)
	require.ElementsMatch(t, []string{"Department"}, vitalNames(deleted))
	require.ElementsMatch(t, []string{"Function", "Role"}, vitalNames(list()))

	// A name that differs only in letter case is the same vital: it keeps its
	// ID and host values, and takes the incoming spelling.
	host := test.NewHost(t, ds, "upsert-host", "1", "upsert-key", "upsert-uuid", time.Now())
	require.NoError(t, ds.SetHostCustomHostVitalValue(ctx, host.ID, funcID, "Engineering"))
	for _, name := range []string{"FUNCTION", "Function"} {
		created, renamed, deleted, err = ds.UpsertCustomHostVitals(ctx, []fleet.CustomHostVital{{Name: name}, {Name: "Role"}})
		require.NoError(t, err)
		require.Empty(t, created)
		require.Equal(t, []fleet.CustomHostVital{{ID: funcID, Name: name}}, renamed)
		require.Empty(t, deleted)
		hostVitals, err := ds.GetHostCustomHostVitals(ctx, host.ID)
		require.NoError(t, err)
		require.Len(t, hostVitals, 2)
		require.Equal(t, fleet.HostCustomHostVital{CustomHostVitalID: funcID, Name: name, Value: "Engineering"}, hostVitals[0])
		require.Equal(t, "Role", hostVitals[1].Name)
	}

	// One call can rename, delete and create at once.
	for _, step := range []struct{ rename, drop, add string }{{"FUNCTION", "Role", "Department"}, {"Function", "Department", "Role"}} {
		created, renamed, deleted, err = ds.UpsertCustomHostVitals(ctx, []fleet.CustomHostVital{{Name: step.rename}, {Name: step.add}})
		require.NoError(t, err)
		require.Equal(t, []string{step.add}, vitalNames(created))
		require.Equal(t, []fleet.CustomHostVital{{ID: funcID, Name: step.rename}}, renamed)
		require.Equal(t, []string{step.drop}, vitalNames(deleted))
		require.ElementsMatch(t, []string{step.rename, step.add}, vitalNames(list()))
	}

	// The collation tells U+04C0 and U+04CF apart although they lowercase alike,
	// so both can exist. Listing one of them keeps that exact vital.
	upperID := createCustomHostVital(t, ds, "Ӏ tag")
	lowerID := createCustomHostVital(t, ds, "ӏ tag")
	require.NoError(t, ds.SetHostCustomHostVitalValue(ctx, host.ID, upperID, "kept"))
	created, renamed, deleted, err = ds.UpsertCustomHostVitals(ctx, []fleet.CustomHostVital{{Name: "Function"}, {Name: "Role"}, {Name: "Ӏ tag"}})
	require.NoError(t, err)
	require.Empty(t, created)
	require.Empty(t, renamed)
	require.Equal(t, []fleet.CustomHostVital{{ID: lowerID, Name: "ӏ tag"}}, deleted)
	hostVitals, err := ds.GetHostCustomHostVitals(ctx, host.ID)
	require.NoError(t, err)
	require.Contains(t, hostVitals, fleet.HostCustomHostVital{CustomHostVitalID: upperID, Name: "Ӏ tag", Value: "kept"})
	_, _, _, err = ds.UpsertCustomHostVitals(ctx, []fleet.CustomHostVital{{Name: "Function"}, {Name: "Role"}})
	require.NoError(t, err)

	// Two renames can swap names that the collation treats as equal ("Ä" is
	// "A", "Ӏ" isn't "ӏ"), whichever runs first.
	firstID := createCustomHostVital(t, ds, "ÄӀ")
	secondID := createCustomHostVital(t, ds, "Aӏ")
	created, renamed, deleted, err = ds.UpsertCustomHostVitals(ctx,
		[]fleet.CustomHostVital{{Name: "Function"}, {Name: "Role"}, {Name: "Äӏ"}, {Name: "AӀ"}})
	require.NoError(t, err)
	require.Empty(t, created)
	require.ElementsMatch(t, []fleet.CustomHostVital{{ID: firstID, Name: "Äӏ"}, {ID: secondID, Name: "AӀ"}}, renamed)
	require.Empty(t, deleted)
	_, _, _, err = ds.UpsertCustomHostVitals(ctx, []fleet.CustomHostVital{{Name: "Function"}, {Name: "Role"}})
	require.NoError(t, err)

	// The collation ignores U+200B, so a valid name can look like "<space><id>".
	lookalike := fmt.Sprintf("\u200b %d", funcID)
	createCustomHostVital(t, ds, lookalike)
	created, renamed, deleted, err = ds.UpsertCustomHostVitals(ctx,
		[]fleet.CustomHostVital{{Name: "FUNCTION"}, {Name: "Role"}, {Name: lookalike}})
	require.NoError(t, err)
	require.Empty(t, created)
	require.Equal(t, []fleet.CustomHostVital{{ID: funcID, Name: "FUNCTION"}}, renamed)
	require.Empty(t, deleted)
	_, _, _, err = ds.UpsertCustomHostVitals(ctx, []fleet.CustomHostVital{{Name: "Function"}, {Name: "Role"}})
	require.NoError(t, err)

	// Dropping a still-referenced name errors the whole call and leaves state unchanged.
	script, err := ds.NewScript(ctx, &fleet.Script{
		Name:           "collect.sh",
		ScriptContents: fmt.Sprintf("echo $%s%d", fleet.CustomHostVitalPrefix, funcID),
	})
	require.NoError(t, err)

	_, _, _, err = ds.UpsertCustomHostVitals(ctx, []fleet.CustomHostVital{{Name: "Role"}})
	require.Error(t, err)
	var useErr *fleet.CustomHostVitalUsedError
	require.ErrorAs(t, err, &useErr)
	require.Equal(t, funcID, useErr.CustomHostVitalID)                      //nolint:nilaway // cannot be nil due to require.ErrorAs above
	require.Equal(t, "Function", useErr.CustomHostVitalName)                //nolint:nilaway // cannot be nil due to require.ErrorAs above
	require.Equal(t, fleet.CustomHostVitalEntityScript, useErr.Entity.Type) //nolint:nilaway // cannot be nil due to require.ErrorAs above
	require.ElementsMatch(t, []string{"Function", "Role"}, vitalNames(list()))

	require.NoError(t, ds.DeleteScript(ctx, script.ID))

	// An empty incoming set (the absent-key GitOps case) clears all definitions.
	created, renamed, deleted, err = ds.UpsertCustomHostVitals(ctx, nil)
	require.NoError(t, err)
	require.Empty(t, created)
	require.Empty(t, renamed)
	require.ElementsMatch(t, []string{"Function", "Role"}, vitalNames(deleted))
	require.Empty(t, list())
}

func testListCustomHostVitals(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	funcID := createCustomHostVital(t, ds, "Function")
	deptID := createCustomHostVital(t, ds, "Department")

	list := func(opt fleet.ListOptions) []fleet.CustomHostVital {
		vitals, _, _, err := ds.ListCustomHostVitals(ctx, opt)
		require.NoError(t, err)
		return vitals
	}

	names := func(vitals []fleet.CustomHostVital) []string {
		out := make([]string, 0, len(vitals))
		for _, v := range vitals {
			out = append(out, v.Name)
		}
		return out
	}

	// No filter: both definitions returned.
	require.ElementsMatch(t, []string{"Function", "Department"}, names(list(fleet.ListOptions{})))

	// Count is returned.
	_, _, count, err := ds.ListCustomHostVitals(ctx, fleet.ListOptions{})
	require.NoError(t, err)
	require.Equal(t, 2, count)

	// Search by name (case-insensitive via the collation, substring).
	require.ElementsMatch(t, []string{"Function"}, names(list(fleet.ListOptions{MatchQuery: "func"})))
	require.ElementsMatch(t, []string{"Department"}, names(list(fleet.ListOptions{MatchQuery: "depart"})))

	// Search by the derived $FLEET_HOST_VITAL_<id> variable token. The token is
	// not stored; ListCustomHostVitals matches CONCAT('$FLEET_HOST_VITAL_', id).
	funcToken := fmt.Sprintf("$%s%d", fleet.CustomHostVitalPrefix, funcID)
	require.ElementsMatch(t, []string{"Function"}, names(list(fleet.ListOptions{MatchQuery: funcToken})))
	deptToken := fmt.Sprintf("$%s%d", fleet.CustomHostVitalPrefix, deptID)
	require.ElementsMatch(t, []string{"Department"}, names(list(fleet.ListOptions{MatchQuery: deptToken})))

	// A partial token prefix (the shared namespace) matches both.
	require.ElementsMatch(t, []string{"Function", "Department"},
		names(list(fleet.ListOptions{MatchQuery: "$" + fleet.CustomHostVitalPrefix})))

	// A token for a non-existent id matches nothing.
	require.Empty(t, list(fleet.ListOptions{MatchQuery: fmt.Sprintf("$%s999999", fleet.CustomHostVitalPrefix)}))
}

func testUpdateCustomHostVital(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	id := createCustomHostVital(t, ds, "Function")
	createCustomHostVital(t, ds, "Other")

	// Rename succeeds and returns the updated definition.
	updated, err := ds.UpdateCustomHostVital(ctx, id, "Role")
	require.NoError(t, err)
	require.Equal(t, id, updated.ID)
	require.Equal(t, "Role", updated.Name)
	require.NotEmpty(t, updated.CreatedAt)
	require.NotEmpty(t, updated.UpdatedAt)
	stored, err := ds.GetCustomHostVitals(ctx, []uint{id})
	require.NoError(t, err)
	require.Equal(t, []fleet.CustomHostVital{updated}, stored)

	// No-op rename (same name) is not treated as NotFound.
	unchanged, err := ds.UpdateCustomHostVital(ctx, id, "Role")
	require.NoError(t, err)
	assert.Equal(t, updated, unchanged)

	// Renaming to an existing name surfaces AlreadyExistsError.
	_, err = ds.UpdateCustomHostVital(ctx, id, "Other")
	require.Error(t, err)
	var aee fleet.AlreadyExistsError
	require.ErrorAs(t, err, &aee)

	// Updating a non-existent id surfaces NotFoundError.
	_, err = ds.UpdateCustomHostVital(ctx, 999999, "Whatever")
	require.Error(t, err)
	var nfe fleet.NotFoundError
	require.ErrorAs(t, err, &nfe)
}

func testSetAndGetHostCustomHostVitals(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:        "chv-host",
		UUID:            "chv-host-uuid",
		OsqueryHostID:   new("chv-host-osquery-id"),
		NodeKey:         new("chv-host-node-key"),
		DetailUpdatedAt: time.Now(),
		Platform:        "darwin",
	})
	require.NoError(t, err)

	funcID := createCustomHostVital(t, ds, "Function")
	deptID := createCustomHostVital(t, ds, "Department")

	// With no per-host values set yet, every definition is still returned for
	// the host with an empty value.
	got, err := ds.GetHostCustomHostVitals(ctx, host.ID)
	require.NoError(t, err)
	require.Len(t, got, 2)
	for _, v := range got {
		require.Empty(t, v.Value)
	}

	// Insert two values.
	require.NoError(t, ds.SetHostCustomHostVitalValue(ctx, host.ID, funcID, "engineering"))
	require.NoError(t, ds.SetHostCustomHostVitalValue(ctx, host.ID, deptID, "R&D"))

	got, err = ds.GetHostCustomHostVitals(ctx, host.ID)
	require.NoError(t, err)
	byID := make(map[uint]fleet.HostCustomHostVital, len(got))
	for _, v := range got {
		byID[v.CustomHostVitalID] = v
	}
	require.Len(t, byID, 2)
	require.Equal(t, "Function", byID[funcID].Name)
	require.Equal(t, "engineering", byID[funcID].Value)
	require.Equal(t, "Department", byID[deptID].Name)
	require.Equal(t, "R&D", byID[deptID].Value)

	// Upsert overwrites the existing value for (host, vital).
	require.NoError(t, ds.SetHostCustomHostVitalValue(ctx, host.ID, funcID, "sales"))
	got, err = ds.GetHostCustomHostVitals(ctx, host.ID)
	require.NoError(t, err)
	require.Len(t, got, 2)
	for _, v := range got {
		if v.CustomHostVitalID == funcID {
			require.Equal(t, "sales", v.Value)
		}
	}
}

func testGetCustomHostVitals(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	funcID := createCustomHostVital(t, ds, "Function")
	deptID := createCustomHostVital(t, ds, "Department")

	// Known ids resolve; an unknown id is silently omitted.
	got, err := ds.GetCustomHostVitals(ctx, []uint{funcID, deptID, 999999})
	require.NoError(t, err)
	names := make([]string, 0, len(got))
	for _, v := range got {
		names = append(names, v.Name)
	}
	require.ElementsMatch(t, []string{"Function", "Department"}, names)
}

func testDeleteCustomHostVital(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:        "chv-del-host",
		UUID:            "chv-del-host-uuid",
		OsqueryHostID:   new("chv-del-host-osquery-id"),
		NodeKey:         new("chv-del-host-node-key"),
		DetailUpdatedAt: time.Now(),
		Platform:        "darwin",
	})
	require.NoError(t, err)

	id := createCustomHostVital(t, ds, "Function")
	require.NoError(t, ds.SetHostCustomHostVitalValue(ctx, host.ID, id, "engineering"))

	name, err := ds.DeleteCustomHostVital(ctx, id)
	require.NoError(t, err)
	require.Equal(t, "Function", name)

	got, err := ds.GetHostCustomHostVitals(ctx, host.ID)
	require.NoError(t, err)
	require.Empty(t, got)

	// Deleting a non-existent id surfaces NotFoundError.
	_, err = ds.DeleteCustomHostVital(ctx, 999999)
	require.Error(t, err)
	var nfe fleet.NotFoundError
	require.ErrorAs(t, err, &nfe)
}

func testDeleteUsedCustomHostVital(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	foobarTeam, err := ds.NewTeam(ctx, &fleet.Team{Name: "Foobar"})
	require.NoError(t, err)

	id := createCustomHostVital(t, ds, "FUNCTION")
	id2 := createCustomHostVital(t, ds, "OTHER")

	// $FLEET_HOST_VITAL_<id> token that references FUNCTION.
	token := fmt.Sprintf("$%s%d", fleet.CustomHostVitalPrefix, id)
	// ${FLEET_HOST_VITAL_<id>} braced form.
	bracedToken := fmt.Sprintf("${%s%d}", fleet.CustomHostVitalPrefix, id)

	t.Run("apple configuration profiles", func(t *testing.T) {
		appleProfile, err := ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
			Name:         "Name0",
			Identifier:   "Identifier0",
			Mobileconfig: []byte(token),
		}, nil)
		require.NoError(t, err)

		_, err = ds.DeleteCustomHostVital(ctx, id)
		require.Error(t, err)
		var useErr *fleet.CustomHostVitalUsedError
		require.ErrorAs(t, err, &useErr)
		require.Equal(t, id, useErr.CustomHostVitalID)
		require.Equal(t, "FUNCTION", useErr.CustomHostVitalName)
		require.Equal(t, fleet.CustomHostVitalEntityAppleProfile, useErr.Entity.Type)
		require.Equal(t, "Name0", useErr.Entity.Name)
		require.Equal(t, "Unassigned", useErr.Entity.FleetName)

		// Deleting an unreferenced vital is allowed.
		_, err = ds.DeleteCustomHostVital(ctx, id2)
		require.NoError(t, err)
		// Recreate for later subtests.
		id2 = createCustomHostVital(t, ds, "OTHER")

		require.NoError(t, ds.DeleteMDMAppleConfigProfile(ctx, appleProfile.ProfileUUID))
	})

	t.Run("apple declarations", func(t *testing.T) {
		decl, err := ds.NewMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
			Identifier: "decl-1",
			Name:       "decl-1",
			RawJSON:    json.RawMessage(fmt.Sprintf(`{"Identifier": "%s"}`, bracedToken)),
			TeamID:     &foobarTeam.ID,
		}, nil)
		require.NoError(t, err)

		_, err = ds.DeleteCustomHostVital(ctx, id)
		require.Error(t, err)
		var useErr *fleet.CustomHostVitalUsedError
		require.ErrorAs(t, err, &useErr)
		require.Equal(t, id, useErr.CustomHostVitalID)
		require.Equal(t, "FUNCTION", useErr.CustomHostVitalName)
		require.Equal(t, fleet.CustomHostVitalEntityAppleDeclaration, useErr.Entity.Type)
		require.Equal(t, "decl-1", useErr.Entity.Name)
		require.Equal(t, "Foobar", useErr.Entity.FleetName)

		require.NoError(t, ds.DeleteMDMAppleDeclaration(ctx, decl.DeclarationUUID))
	})

	t.Run("windows profiles", func(t *testing.T) {
		winProfile, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
			Name:   "zoo",
			SyncML: []byte(fmt.Sprintf("<Replace>%s</Replace>", token)),
		}, nil)
		require.NoError(t, err)

		_, err = ds.DeleteCustomHostVital(ctx, id)
		require.Error(t, err)
		var useErr *fleet.CustomHostVitalUsedError
		require.ErrorAs(t, err, &useErr)
		require.Equal(t, id, useErr.CustomHostVitalID)
		require.Equal(t, "FUNCTION", useErr.CustomHostVitalName)
		require.Equal(t, fleet.CustomHostVitalEntityWindowsProfile, useErr.Entity.Type)
		require.Equal(t, "zoo", useErr.Entity.Name)
		require.Equal(t, "Unassigned", useErr.Entity.FleetName)

		require.NoError(t, ds.DeleteMDMWindowsConfigProfile(ctx, winProfile.ProfileUUID))
	})

	t.Run("android profiles", func(t *testing.T) {
		androidProfile, err := ds.NewMDMAndroidConfigProfile(ctx, fleet.MDMAndroidConfigProfile{
			Name:    "android-zoo",
			RawJSON: json.RawMessage(fmt.Sprintf(`{"name": "%s"}`, token)),
		}, nil)
		require.NoError(t, err)

		_, err = ds.DeleteCustomHostVital(ctx, id)
		require.Error(t, err)
		var useErr *fleet.CustomHostVitalUsedError
		require.ErrorAs(t, err, &useErr)
		require.Equal(t, id, useErr.CustomHostVitalID)
		require.Equal(t, "FUNCTION", useErr.CustomHostVitalName)
		require.Equal(t, fleet.CustomHostVitalEntityAndroidProfile, useErr.Entity.Type)
		require.Equal(t, "android-zoo", useErr.Entity.Name)
		require.Equal(t, "Unassigned", useErr.Entity.FleetName)

		require.NoError(t, ds.DeleteMDMAndroidConfigProfile(ctx, androidProfile.ProfileUUID))
	})

	t.Run("android app configurations", func(t *testing.T) {
		const appID = "org.mozilla.firefox"
		var appTeamID int64
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			if _, err := q.ExecContext(ctx,
				`INSERT INTO vpp_apps (adam_id, platform, name) VALUES (?, 'android', 'Firefox')`, appID); err != nil {
				return err
			}
			res, err := q.ExecContext(ctx,
				`INSERT INTO vpp_apps_teams (adam_id, platform, team_id, global_or_team_id, name) VALUES (?, 'android', ?, ?, 'Default version')`,
				appID, foobarTeam.ID, foobarTeam.ID)
			if err != nil {
				return err
			}
			appTeamID, err = res.LastInsertId()
			return err
		})
		require.NoError(t, ds.updateAndroidAppConfigurationTx(ctx, ds.writer(ctx), uint(appTeamID), //nolint:gosec // dismiss G115
			[]byte(fmt.Sprintf(`{"managedConfiguration":{"assetTag":"%s"}}`, token))))

		_, err = ds.DeleteCustomHostVital(ctx, id)
		require.Error(t, err)
		var useErr *fleet.CustomHostVitalUsedError
		require.ErrorAs(t, err, &useErr)
		require.Equal(t, id, useErr.CustomHostVitalID)
		require.Equal(t, "FUNCTION", useErr.CustomHostVitalName)
		require.Equal(t, fleet.CustomHostVitalEntityAppConfig, useErr.Entity.Type)
		require.Equal(t, "Firefox", useErr.Entity.Name)
		require.Equal(t, "Foobar", useErr.Entity.FleetName)

		// replace the configuration with one that doesn't use the host vital, so the final delete succeeds
		require.NoError(t, ds.updateAndroidAppConfigurationTx(ctx, ds.writer(ctx), uint(appTeamID), //nolint:gosec // dismiss G115
			[]byte(`{"managedConfiguration":{"assetTag":"static"}}`)))
	})

	t.Run("apple app store app configurations", func(t *testing.T) {
		const adamID = "406284021"
		var appTeamID int64
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			if _, err := q.ExecContext(ctx,
				`INSERT INTO vpp_apps (adam_id, platform, name) VALUES (?, 'ios', 'Slack')`, adamID); err != nil {
				return err
			}
			res, err := q.ExecContext(ctx,
				`INSERT INTO vpp_apps_teams (adam_id, platform, team_id, global_or_team_id, name) VALUES (?, 'ios', ?, ?, 'Default version')`,
				adamID, foobarTeam.ID, foobarTeam.ID)
			if err != nil {
				return err
			}
			appTeamID, err = res.LastInsertId()
			return err
		})
		require.NoError(t, ds.updateVPPAppConfigurationTx(ctx, ds.writer(ctx), uint(appTeamID), //nolint:gosec // dismiss G115
			[]byte(fmt.Sprintf(`<dict><key>assetTag</key><string>%s</string></dict>`, token))))

		_, err = ds.DeleteCustomHostVital(ctx, id)
		var useErr *fleet.CustomHostVitalUsedError
		require.ErrorAs(t, err, &useErr)
		require.Equal(t, fleet.CustomHostVitalEntityAppConfig, useErr.Entity.Type)
		require.Equal(t, "Slack", useErr.Entity.Name)
		require.Equal(t, "Foobar", useErr.Entity.FleetName)

		require.NoError(t, ds.updateVPPAppConfigurationTx(ctx, ds.writer(ctx), uint(appTeamID), //nolint:gosec // dismiss G115
			[]byte(`<dict><key>assetTag</key><string>static</string></dict>`)))
	})

	t.Run("in-house app configurations", func(t *testing.T) {
		iosID, _ := setupTestInHouseApp(t, ds, "vitals.ipa")
		require.NoError(t, ds.updateInHouseAppConfigurationTx(ctx, ds.writer(ctx), iosID,
			[]byte(fmt.Sprintf(`<dict><key>assetTag</key><string>%s</string></dict>`, token))))

		_, err = ds.DeleteCustomHostVital(ctx, id)
		var useErr *fleet.CustomHostVitalUsedError
		require.ErrorAs(t, err, &useErr)
		require.Equal(t, fleet.CustomHostVitalEntityAppConfig, useErr.Entity.Type)
		require.Equal(t, "vitals.ipa", useErr.Entity.Name)
		require.Equal(t, "Unassigned", useErr.Entity.FleetName)

		require.NoError(t, ds.updateInHouseAppConfigurationTx(ctx, ds.writer(ctx), iosID,
			[]byte(`<dict><key>assetTag</key><string>static</string></dict>`)))
	})

	t.Run("scripts", func(t *testing.T) {
		script, err := ds.NewScript(ctx, &fleet.Script{
			Name:           "collect.sh",
			ScriptContents: fmt.Sprintf("echo %s", token),
			TeamID:         &foobarTeam.ID,
		})
		require.NoError(t, err)

		_, err = ds.DeleteCustomHostVital(ctx, id)
		require.Error(t, err)
		var useErr *fleet.CustomHostVitalUsedError
		require.ErrorAs(t, err, &useErr)
		require.Equal(t, id, useErr.CustomHostVitalID)
		require.Equal(t, "FUNCTION", useErr.CustomHostVitalName)
		require.Equal(t, fleet.CustomHostVitalEntityScript, useErr.Entity.Type)
		require.Equal(t, "collect.sh", useErr.Entity.Name)
		require.Equal(t, "Foobar", useErr.Entity.FleetName)

		require.NoError(t, ds.DeleteScript(ctx, script.ID))
	})

	t.Run("software installers", func(t *testing.T) {
		user := test.NewUser(t, ds, "Installer Author", "chv-del-installer@example.com", true)
		tfr, err := fleet.NewTempFileReader(strings.NewReader("hello"), t.TempDir)
		require.NoError(t, err)
		installerID, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
			InstallScript:   fmt.Sprintf("install %s", token),
			UninstallScript: "uninstall",
			InstallerFile:   tfr,
			StorageID:       "chv-del-storage",
			Filename:        "chv-del.pkg",
			Title:           "chv-del-title",
			Version:         "1.0",
			Source:          "apps",
			TeamID:          &foobarTeam.ID,
			UserID:          user.ID,
			ValidatedLabels: &fleet.LabelIdentsWithScope{},
		})
		require.NoError(t, err)

		_, err = ds.DeleteCustomHostVital(ctx, id)
		require.Error(t, err)
		var useErr *fleet.CustomHostVitalUsedError
		require.ErrorAs(t, err, &useErr)
		require.Equal(t, id, useErr.CustomHostVitalID)
		require.Equal(t, "FUNCTION", useErr.CustomHostVitalName)
		require.Equal(t, fleet.CustomHostVitalEntitySoftwareInstaller, useErr.Entity.Type)
		require.Equal(t, "chv-del-title", useErr.Entity.Name)
		require.Equal(t, "Foobar", useErr.Entity.FleetName)

		require.NoError(t, ds.DeleteSoftwareInstaller(ctx, installerID))
	})

	t.Run("setup experience scripts", func(t *testing.T) {
		_, err := ds.SetSetupExperienceScript(ctx, &fleet.Script{
			Name:           "setup.sh",
			ScriptContents: fmt.Sprintf("echo %s", token),
			TeamID:         &foobarTeam.ID,
		})
		require.NoError(t, err)

		_, err = ds.DeleteCustomHostVital(ctx, id)
		require.Error(t, err)
		var useErr *fleet.CustomHostVitalUsedError
		require.ErrorAs(t, err, &useErr)
		require.Equal(t, id, useErr.CustomHostVitalID)
		require.Equal(t, "FUNCTION", useErr.CustomHostVitalName)
		require.Equal(t, fleet.CustomHostVitalEntitySetupExperienceScript, useErr.Entity.Type)
		require.Equal(t, "setup.sh", useErr.Entity.Name)
		require.Equal(t, "Foobar", useErr.Entity.FleetName)

		require.NoError(t, ds.DeleteSetupExperienceScript(ctx, &foobarTeam.ID))
	})

	t.Run("host name templates", func(t *testing.T) {
		teamVitalID := createCustomHostVital(t, ds, "HT_TEAM")
		_, err := ds.writer(ctx).ExecContext(ctx,
			`UPDATE teams SET config = JSON_SET(config, '$.mdm.name_template', ?) WHERE id = ?`,
			fmt.Sprintf("WS-$%s%d", fleet.CustomHostVitalPrefix, teamVitalID), foobarTeam.ID)
		require.NoError(t, err)

		_, err = ds.DeleteCustomHostVital(ctx, teamVitalID)
		require.Error(t, err)
		var useErr *fleet.CustomHostVitalUsedError
		require.ErrorAs(t, err, &useErr)
		require.Equal(t, teamVitalID, useErr.CustomHostVitalID)
		require.Equal(t, "HT_TEAM", useErr.CustomHostVitalName)
		require.Equal(t, fleet.CustomHostVitalEntityHostNameTemplate, useErr.Entity.Type)
		require.Equal(t, "Foobar", useErr.Entity.FleetName)
		require.Contains(t, err.Error(), "host name template")

		// Clearing the team's template unblocks the delete.
		_, err = ds.writer(ctx).ExecContext(ctx,
			`UPDATE teams SET config = JSON_SET(config, '$.mdm.name_template', '') WHERE id = ?`, foobarTeam.ID)
		require.NoError(t, err)

		name, err := ds.DeleteCustomHostVital(ctx, teamVitalID)
		require.NoError(t, err)
		require.Equal(t, "HT_TEAM", name)

		// The "No team" (global) template blocks the delete the same way.
		noTeamVitalID := createCustomHostVital(t, ds, "HT_NOTEAM")
		_, err = ds.writer(ctx).ExecContext(ctx,
			`UPDATE app_config_json SET json_value = JSON_SET(json_value, '$.mdm.name_template', ?)`,
			fmt.Sprintf("WS-${%s%d}", fleet.CustomHostVitalPrefix, noTeamVitalID))
		require.NoError(t, err)

		_, err = ds.DeleteCustomHostVital(ctx, noTeamVitalID)
		require.Error(t, err)
		useErr = nil
		require.ErrorAs(t, err, &useErr)
		require.Equal(t, noTeamVitalID, useErr.CustomHostVitalID)
		require.Equal(t, "HT_NOTEAM", useErr.CustomHostVitalName)
		require.Equal(t, fleet.CustomHostVitalEntityHostNameTemplate, useErr.Entity.Type)
		require.Equal(t, "Unassigned", useErr.Entity.FleetName)

		// Clearing the global template as well unblocks the delete again.
		_, err = ds.writer(ctx).ExecContext(ctx,
			`UPDATE app_config_json SET json_value = JSON_SET(json_value, '$.mdm.name_template', CAST('null' AS JSON))`)
		require.NoError(t, err)

		name, err = ds.DeleteCustomHostVital(ctx, noTeamVitalID)
		require.NoError(t, err)
		require.Equal(t, "HT_NOTEAM", name)
	})

	t.Run("host vitals labels", func(t *testing.T) {
		// A host-vitals label references the vital by id in its criteria JSON,
		// not via the $FLEET_HOST_VITAL_<id> token.
		criteria, err := json.Marshal(&fleet.HostVitalCriteria{
			Vital:             new("custom_host_vital"),
			Value:             new("Engineering"),
			CustomHostVitalID: &id,
		})
		require.NoError(t, err)
		raw := json.RawMessage(criteria)
		label, err := ds.NewLabel(ctx, &fleet.Label{
			Name:                "chv-del-label",
			LabelType:           fleet.LabelTypeRegular,
			LabelMembershipType: fleet.LabelMembershipTypeHostVitals,
			HostVitalsCriteria:  &raw,
		})
		require.NoError(t, err)

		_, err = ds.DeleteCustomHostVital(ctx, id)
		require.Error(t, err)
		var useErr *fleet.CustomHostVitalUsedError
		require.ErrorAs(t, err, &useErr)
		require.Equal(t, id, useErr.CustomHostVitalID)
		require.Equal(t, "FUNCTION", useErr.CustomHostVitalName)
		require.Equal(t, fleet.CustomHostVitalEntityLabel, useErr.Entity.Type)
		require.Equal(t, "chv-del-label", useErr.Entity.Name)
		require.Empty(t, useErr.Entity.FleetName) // global label

		require.NoError(t, ds.DeleteLabel(ctx, label.ID))
	})

	// With all references removed, delete now succeeds.
	name, err := ds.DeleteCustomHostVital(ctx, id)
	require.NoError(t, err)
	require.Equal(t, "FUNCTION", name)
}

// Setting a host's value for a vital must re-queue the MDM profiles and DDM
// declarations already delivered to that host that reference the vital, so the
// reconcilers re-expand $FLEET_HOST_VITAL_<id> with the new value. Profiles
// referencing a different vital (or none), and other hosts, must be untouched.
func testSetHostCustomHostVitalValueResendsProfiles(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	host := test.NewHost(t, ds, "mac", "1", "mackey", "macuuid", time.Now())
	winHost := test.NewHost(t, ds, "win", "2", "winkey", "winuuid", time.Now(), test.WithPlatform("windows"))
	androidHost := newBareAndroidHostForTest(t, ds, "android")

	vitalID := createCustomHostVital(t, ds, "FUNCTION")
	otherID := createCustomHostVital(t, ds, "OTHER")
	token := fmt.Sprintf("$%s%d", fleet.CustomHostVitalPrefix, vitalID)
	otherToken := fmt.Sprintf("$%s%d", fleet.CustomHostVitalPrefix, otherID)

	// generateAppleCP/generateWindowsCP embed name+identifier in the profile
	// body, so passing the token there puts the reference in the content the
	// resend scan matches on.
	profVital, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("pv", token, 0), nil)
	require.NoError(t, err)
	profOther, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("po", otherToken, 0), nil)
	require.NoError(t, err)
	profNone, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("pn", "plain", 0), nil)
	require.NoError(t, err)

	profWVital, err := ds.NewMDMWindowsConfigProfile(ctx, *generateWindowsCP("wv", token, 0), nil)
	require.NoError(t, err)
	profWNone, err := ds.NewMDMWindowsConfigProfile(ctx, *generateWindowsCP("wn", "plain", 0), nil)
	require.NoError(t, err)

	profAVital, err := ds.NewMDMAndroidConfigProfile(ctx, fleet.MDMAndroidConfigProfile{
		Name:    "av",
		RawJSON: json.RawMessage(fmt.Sprintf(`{"name": "%s"}`, token)),
	}, nil)
	require.NoError(t, err)
	profANone, err := ds.NewMDMAndroidConfigProfile(ctx, fleet.MDMAndroidConfigProfile{
		Name:    "an",
		RawJSON: json.RawMessage(`{"name": "plain"}`),
	}, nil)
	require.NoError(t, err)

	forceSetAppleHostProfileStatus(t, ds, host.UUID, profVital, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host.UUID, profOther, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAppleHostProfileStatus(t, ds, host.UUID, profNone, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, winHost.UUID, profWVital, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetWindowsHostProfileStatus(t, ds, winHost.UUID, profWNone, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAndroidHostProfileStatus(t, ds, androidHost.UUID, profAVital, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	forceSetAndroidHostProfileStatus(t, ds, androidHost.UUID, profANone, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)

	// Reconcile OS status rollup to a known baseline before the resend.
	require.NoError(t, ds.ReconcileWindowsProfilesStatus(ctx))
	require.Equal(t, string(fleet.MDMDeliveryVerifying), readWindowsProfilesStatusRollup(t, ds)[winHost.UUID])

	// DDM declaration referencing the vital, delivered (verifying) to the mac host.
	bracedToken := fmt.Sprintf("${%s%d}", fleet.CustomHostVitalPrefix, vitalID)
	declVital, err := ds.NewMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "decl-vital", Name: "decl-vital",
		RawJSON: json.RawMessage(fmt.Sprintf(`{"note":"%s"}`, bracedToken)),
	}, nil)
	require.NoError(t, err)
	forceSetAppleHostDeclarationStatus(t, ds, host.UUID, declVital, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)

	// Set the value on all three hosts; only referencing entities on the same host reset.
	require.NoError(t, ds.SetHostCustomHostVitalValue(ctx, host.ID, vitalID, "Engineering"))
	require.NoError(t, ds.SetHostCustomHostVitalValue(ctx, winHost.ID, vitalID, "Engineering"))
	require.NoError(t, ds.SetHostCustomHostVitalValue(ctx, androidHost.ID, vitalID, "Engineering"))

	// A reset row has NULL status, which assertHostProfileStatus reports as
	// pending. The declaration surfaces through GetHostMDMAppleProfiles too, so
	// it's included here; it should also be reset.
	assertHostProfileStatus(t, ds, host.UUID,
		hostProfileStatus{profVital.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profOther.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{profNone.ProfileUUID, fleet.MDMDeliveryVerifying},
		hostProfileStatus{declVital.DeclarationUUID, fleet.MDMDeliveryPending})
	assertHostProfileStatus(t, ds, winHost.UUID,
		hostProfileStatus{profWVital.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profWNone.ProfileUUID, fleet.MDMDeliveryVerifying})

	// Resetting the Windows profile moved the host into the pending bucket, so the rollup has to follow on the same transaction.
	require.Equal(t, string(fleet.MDMDeliveryPending), readWindowsProfilesStatusRollup(t, ds)[winHost.UUID])
	assertHostProfileStatus(t, ds, androidHost.UUID,
		hostProfileStatus{profAVital.ProfileUUID, fleet.MDMDeliveryPending},
		hostProfileStatus{profANone.ProfileUUID, fleet.MDMDeliveryVerifying})

	var declStatus *fleet.MDMDeliveryStatus
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &declStatus,
			`SELECT status FROM host_mdm_apple_declarations WHERE host_uuid = ? AND declaration_uuid = ?`,
			host.UUID, declVital.DeclarationUUID)
	})
	require.Nil(t, declStatus, "declaration should be reset (NULL status) so the DDM reconciler re-delivers it")
}

// Setting a host's value for a vital must queue a resend of the Android
// managed app configurations delivered to that host that reference the vital.
// Unlike profiles, app configs have no per-host status row to reset: delivery
// is driven by the software worker, so the resend is a queued job scoped to
// the one affected host, not the whole fleet.
func testSetHostCustomHostVitalValueResendsAndroidAppConfigs(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	androidHost, err := ds.NewAndroidHost(ctx, createAndroidHost("chv-appcfg-host"), false)
	require.NoError(t, err)
	macHost := test.NewHost(t, ds, "chv-appcfg-mac", "9", "chv-appcfg-mackey", "chv-appcfg-macuuid", time.Now())

	otherTeam, err := ds.NewTeam(ctx, &fleet.Team{Name: "chv-appcfg-other-team"})
	require.NoError(t, err)

	vitalID := createCustomHostVital(t, ds, "FUNCTION")
	otherVitalID := createCustomHostVital(t, ds, "OTHER")
	unusedVitalID := createCustomHostVital(t, ds, "UNUSED")
	token := fmt.Sprintf("$%s%d", fleet.CustomHostVitalPrefix, vitalID)
	otherToken := fmt.Sprintf("$%s%d", fleet.CustomHostVitalPrefix, otherVitalID)

	// A different vital whose ID happens to start with vitalID's digits (1 vs 10).
	// INSTR can't tell $FLEET_HOST_VITAL_1 from $FLEET_HOST_VITAL_10, so an app
	// referencing only this one is a false-positive candidate in SQL that the Go
	// ContainsVar pass has to reject. It must resend for its own vital, never for
	// vitalID.
	lookalikeVitalID := vitalID * 10
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`INSERT INTO custom_host_vitals (id, name) VALUES (?, 'LOOKALIKE')`, lookalikeVitalID)
		return err
	})
	lookalikeToken := fmt.Sprintf("$%s%d", fleet.CustomHostVitalPrefix, lookalikeVitalID)

	// vitalApp's config references the vital; otherApp's references a different
	// vital; otherTeamApp's references the same vital but in another fleet.
	const (
		vitalAppID       = "com.example.vitalapp"
		secondVitalAppID = "com.example.secondvitalapp"
		otherAppID       = "com.example.otherapp"
		otherTeamAppID   = "com.example.otherteamapp"
		lookalikeAppID   = "com.example.lookalikeapp"
		noSigilAppID     = "com.example.nosigilapp"
	)
	appTeamIDs := map[string]uint{}
	addApp := func(appID string, teamID uint) {
		t.Helper()
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			if _, err := q.ExecContext(ctx,
				`INSERT INTO vpp_apps (adam_id, platform, name) VALUES (?, 'android', ?)`, appID, appID); err != nil {
				return err
			}
			res, err := q.ExecContext(ctx,
				`INSERT INTO vpp_apps_teams (adam_id, platform, team_id, global_or_team_id, name) VALUES (?, 'android', ?, ?, 'Default version')`,
				appID, ptr.UintOrNilIfZero(teamID), teamID)
			if err != nil {
				return err
			}
			id, err := res.LastInsertId()
			if err != nil {
				return err
			}
			appTeamIDs[appID] = uint(id) //nolint:gosec // test-only insert id
			return nil
		})
	}
	addApp(vitalAppID, 0)
	addApp(otherAppID, 0)
	addApp(otherTeamAppID, otherTeam.ID)
	addApp(lookalikeAppID, 0)
	addApp(noSigilAppID, 0)

	configWith := func(tok string) []byte {
		return []byte(fmt.Sprintf(`{"managedConfiguration":{"assetTag":"%s"}}`, tok))
	}
	require.NoError(t, ds.updateAndroidAppConfigurationTx(ctx, ds.writer(ctx), appTeamIDs[vitalAppID], configWith(token)))
	require.NoError(t, ds.updateAndroidAppConfigurationTx(ctx, ds.writer(ctx), appTeamIDs[otherAppID], configWith(otherToken)))
	require.NoError(t, ds.updateAndroidAppConfigurationTx(ctx, ds.writer(ctx), appTeamIDs[otherTeamAppID], configWith(token)))
	require.NoError(t, ds.updateAndroidAppConfigurationTx(ctx, ds.writer(ctx), appTeamIDs[lookalikeAppID], configWith(lookalikeToken)))
	// A bare mention with no '$' isn't a variable reference, but INSTR matches it.
	require.NoError(t, ds.updateAndroidAppConfigurationTx(ctx, ds.writer(ctx), appTeamIDs[noSigilAppID],
		[]byte(fmt.Sprintf(`{"managedConfiguration":{"note":"see %s%d in the runbook"}}`, fleet.CustomHostVitalPrefix, vitalID))))

	// Record the host's fleet apps as sent to the Android host. otherTeamApp is on another fleet, so the host has no row for it.
	recordedAppIDs := []string{vitalAppID, otherAppID, lookalikeAppID, noSigilAppID}
	recordInstalls := func() {
		t.Helper()
		installs := make([]fleet.HostAndroidSoftwareInstall, 0, len(recordedAppIDs))
		for _, appID := range recordedAppIDs {
			installs = append(installs, fleet.HostAndroidSoftwareInstall{
				HostID:        androidHost.Host.ID,
				AdamID:        appID,
				VPPAppTeamID:  new(appTeamIDs[appID]),
				InstallType:   android.AppStatusAvailable,
				Status:        fleet.AndroidSoftwareInstallStatusVerified,
				PolicyBuiltAt: time.Now(),
			})
		}
		require.NoError(t, ds.BulkUpsertHostAndroidSoftwareInstalls(ctx, installs, nil))
	}
	// Reads the apps flagged for resend and clears the flags, so each assertion sees only its own flags.
	drainFlaggedAppIDs := func() []string {
		t.Helper()
		var flaggedAppIDs []string
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &flaggedAppIDs,
				`SELECT adam_id FROM host_android_software_installs WHERE host_id = ? AND needs_resend = 1`, androidHost.Host.ID)
		})
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE host_android_software_installs SET needs_resend = 0`)
			return err
		})
		return flaggedAppIDs
	}
	recordInstalls()

	// Set a vital no app config references, nothing should be flagged.
	require.NoError(t, ds.SetHostCustomHostVitalValue(ctx, androidHost.Host.ID, unusedVitalID, "ignored"))
	require.Empty(t, drainFlaggedAppIDs())

	// Set the referenced vital on a non-Android host, nothing should be flagged.
	require.NoError(t, ds.SetHostCustomHostVitalValue(ctx, macHost.ID, vitalID, "Engineering"))
	require.Empty(t, drainFlaggedAppIDs())

	// Set the referenced vital, only the app whose config references it should be flagged. The lookalike and the
	// no-sigil apps match the SQL INSTR filter and are ruled out by the Go ContainsVar pass.
	require.NoError(t, ds.SetHostCustomHostVitalValue(ctx, androidHost.Host.ID, vitalID, "Engineering"))
	require.Equal(t, []string{vitalAppID}, drainFlaggedAppIDs())

	// Set the lookalike vital, the lookalike app should be flagged, so its absence above is the id boundary working.
	require.NoError(t, ds.SetHostCustomHostVitalValue(ctx, androidHost.Host.ID, lookalikeVitalID, "LOOKALIKE-VALUE"))
	require.Equal(t, []string{lookalikeAppID}, drainFlaggedAppIDs())

	// Add a second app that references the same vital and set the vital, both apps should be flagged.
	addApp(secondVitalAppID, 0)
	require.NoError(t, ds.updateAndroidAppConfigurationTx(ctx, ds.writer(ctx), appTeamIDs[secondVitalAppID], configWith(token)))
	recordedAppIDs = append(recordedAppIDs, secondVitalAppID)
	recordInstalls()
	require.NoError(t, ds.SetHostCustomHostVitalValue(ctx, androidHost.Host.ID, vitalID, "Sales"))
	require.ElementsMatch(t, []string{vitalAppID, secondVitalAppID}, drainFlaggedAppIDs())
}

func testSetHostCustomHostVitalValueResendsAppleAppStoreAppConfigs(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	team, err := ds.NewTeam(ctx, &fleet.Team{Name: t.Name()})
	require.NoError(t, err)
	vitalID := createCustomHostVital(t, ds, "Asset tag")
	otherVitalID := createCustomHostVital(t, ds, "Department")

	host := test.NewHost(t, ds, "ios-host", "", "ios-host-key", "ios-host-uuid", time.Now(), test.WithPlatform("ios"), test.WithTeamID(team.ID))
	otherHost := test.NewHost(t, ds, "ios-other", "", "ios-other-key", "ios-other-uuid", time.Now(), test.WithPlatform("ios"), test.WithTeamID(team.ID))

	addApp := func(adamID, configuration string) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			if _, err := q.ExecContext(ctx, `INSERT INTO vpp_apps (adam_id, platform, name) VALUES (?, 'ios', ?)`, adamID, adamID); err != nil {
				return err
			}
			_, err := q.ExecContext(ctx,
				`INSERT INTO vpp_apps_teams (adam_id, platform, team_id, global_or_team_id, name, configuration) VALUES (?, 'ios', ?, ?, 'Default version', ?)`,
				adamID, team.ID, team.ID, configuration)
			return err
		})
	}
	addInstall := func(hostID uint, adamID string, canceled bool) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx,
				`INSERT INTO host_vpp_software_installs (host_id, adam_id, platform, command_uuid, canceled) VALUES (?, ?, 'ios', ?, ?)`,
				hostID, adamID, uuid.NewString(), canceled)
			return err
		})
	}
	needsResend := func(hostID uint, adamID string) []bool {
		var got []bool
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &got,
				`SELECT needs_resend FROM host_vpp_software_installs WHERE host_id = ? AND adam_id = ? ORDER BY id`, hostID, adamID)
		})
		return got
	}

	addApp("with-vital", fmt.Sprintf(`<dict><key>assetTag</key><string>$%s%d</string></dict>`, fleet.CustomHostVitalPrefix, vitalID))
	addApp("with-other-vital", fmt.Sprintf(`<dict><key>dept</key><string>${%s%d}</string></dict>`, fleet.CustomHostVitalPrefix, otherVitalID))
	addApp("without-vital", `<dict><key>assetTag</key><string>static</string></dict>`)

	addInstall(host.ID, "with-vital", true)
	addInstall(host.ID, "with-vital", false)
	addInstall(host.ID, "with-other-vital", false)
	addInstall(host.ID, "without-vital", false)
	addInstall(otherHost.ID, "with-vital", false)

	require.NoError(t, ds.SetHostCustomHostVitalValue(ctx, host.ID, vitalID, "A-1"))

	require.Equal(t, []bool{false, true}, needsResend(host.ID, "with-vital"))
	require.Equal(t, []bool{false}, needsResend(host.ID, "with-other-vital"))
	require.Equal(t, []bool{false}, needsResend(host.ID, "without-vital"))
	require.Equal(t, []bool{false}, needsResend(otherHost.ID, "with-vital"))
}

// testSetHostCustomHostVitalValueResendsDeviceName covers the device-name side
// of the resend-on-value-change hook: setting the value of a vital referenced
// by the host's (team) name template re-queues its device-name enforcement
// row, but setting a vital the template doesn't reference leaves the row
// untouched, mirroring the precision of the profile-resend case above. Also
// covers the same behavior for a No-team ("Unassigned") host, whose template
// lives in the global app config rather than a team's config.
func testSetHostCustomHostVitalValueResendsDeviceName(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	vitalID := createCustomHostVital(t, ds, "FUNCTION")
	otherID := createCustomHostVital(t, ds, "OTHER")

	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "device-name-vital-team"})
	require.NoError(t, err)
	_, err = ds.writer(ctx).ExecContext(ctx,
		`UPDATE teams SET config = JSON_SET(config, '$.mdm.name_template', ?) WHERE id = ?`,
		fmt.Sprintf("WS-$%s%d", fleet.CustomHostVitalPrefix, vitalID), team.ID)
	require.NoError(t, err)

	host := enrollAppleHostForDeviceName(t, ds, "vital-mac", "darwin", team.ID, false)
	require.NoError(t, ds.BulkUpsertHostDeviceNameEnforcement(ctx, &team.ID))
	require.NoError(t, ds.SetHostDeviceNameStatus(ctx, host.UUID, fleet.MDMDeliveryVerifying, nil, "WS-Engineering", ""))

	// Setting a vital the template doesn't reference leaves the settled row alone.
	require.NoError(t, ds.SetHostCustomHostVitalValue(ctx, host.ID, otherID, "ignored"))
	require.Equal(t, fleet.MDMDeliveryVerifying, *getDeviceNameRow(t, ds, host.UUID).Status)

	// Setting the referenced vital's value re-queues the row (status reset to
	// NULL) so the cron re-resolves the name with the new value.
	require.NoError(t, ds.SetHostCustomHostVitalValue(ctx, host.ID, vitalID, "Engineering"))
	require.Nil(t, getDeviceNameRow(t, ds, host.UUID).Status)

	// Same behavior for a No-team ("Unassigned") host: its template lives in
	// app_config_json instead of a team's config.
	_, err = ds.writer(ctx).ExecContext(ctx,
		`UPDATE app_config_json SET json_value = JSON_SET(json_value, '$.mdm.name_template', ?)`,
		fmt.Sprintf("NT-$%s%d", fleet.CustomHostVitalPrefix, vitalID))
	require.NoError(t, err)
	defer func() {
		_, err := ds.writer(ctx).ExecContext(ctx,
			`UPDATE app_config_json SET json_value = JSON_SET(json_value, '$.mdm.name_template', CAST('null' AS JSON))`)
		require.NoError(t, err)
	}()

	noTeamHost := enrollAppleHostForDeviceName(t, ds, "vital-mac-noteam", "darwin", team.ID, false)
	_, err = ds.writer(ctx).ExecContext(ctx, `UPDATE hosts SET team_id = NULL WHERE id = ?`, noTeamHost.ID)
	require.NoError(t, err)
	require.NoError(t, ds.BulkUpsertHostDeviceNameEnforcement(ctx, nil))
	require.NoError(t, ds.SetHostDeviceNameStatus(ctx, noTeamHost.UUID, fleet.MDMDeliveryVerifying, nil, "NT-Engineering", ""))

	// Setting a vital the No-team template doesn't reference leaves the row alone.
	require.NoError(t, ds.SetHostCustomHostVitalValue(ctx, noTeamHost.ID, otherID, "ignored"))
	require.Equal(t, fleet.MDMDeliveryVerifying, *getDeviceNameRow(t, ds, noTeamHost.UUID).Status)

	// Setting the referenced vital's value re-queues the No-team row too.
	require.NoError(t, ds.SetHostCustomHostVitalValue(ctx, noTeamHost.ID, vitalID, "Engineering"))
	require.Nil(t, getDeviceNameRow(t, ds, noTeamHost.UUID).Status)
}

// The DDM reconcile snapshot must flag declarations that reference a custom host
// vital as HasFleetVariables, so the reconciler stamps variables_updated_at on
// the host declaration row — the signal handleDeclarationItems relies on to load
// raw_json, drop unresolvable declarations from the manifest, and cache-bust the
// DDM token. Custom host vitals aren't in mdm_configuration_profile_variables, so
// this depends on the body scan rather than the variables join.
func testReconcileSnapshotMarksVitalDeclarations(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// A macOS host must be MDM-enrolled to enter the reconcile window; otherwise
	// the snapshot skips loading declarations entirely.
	host := test.NewHost(t, ds, "macos-1", "1", "macos-1-key", "macos-1-uuid", time.Now())
	err := ds.SetOrUpdateMDMData(ctx, host.ID, false, true, "https://example.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	nanoEnroll(t, ds, host, false)

	vitalID := createCustomHostVital(t, ds, "FUNCTION")
	bracedToken := fmt.Sprintf("${%s%d}", fleet.CustomHostVitalPrefix, vitalID)

	declVital, err := ds.NewMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "decl-vital", Name: "decl-vital",
		RawJSON: json.RawMessage(fmt.Sprintf(`{"note":"%s"}`, bracedToken)),
	}, nil)
	require.NoError(t, err)
	declPlain, err := ds.NewMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "decl-plain", Name: "decl-plain",
		RawJSON: json.RawMessage(`{"note":"static"}`),
	}, nil)
	require.NoError(t, err)

	_, allDecls, _, _, _, err := ds.GetAppleDeclarationReconcileSnapshot(ctx, "", 100)
	require.NoError(t, err)

	byUUID := make(map[string]*fleet.AppleDeclarationForReconcile, len(allDecls))
	for _, d := range allDecls {
		byUUID[d.DeclarationUUID] = d
	}
	vitalDecl := byUUID[declVital.DeclarationUUID]
	plainDecl := byUUID[declPlain.DeclarationUUID]
	require.NotNil(t, vitalDecl, "vital declaration missing from reconcile snapshot")
	require.NotNil(t, plainDecl, "plain declaration missing from reconcile snapshot")
	assert.True(t, vitalDecl.HasFleetVariables, //nolint:nilaway // cannot be nil due to require.NotNil above
		"declaration referencing a custom host vital should be marked HasFleetVariables")
	assert.False(t, plainDecl.HasFleetVariables, //nolint:nilaway // cannot be nil due to require.NotNil above
		"declaration without any variables should not be marked")
}

// A $FLEET_HOST_VITAL_ token whose suffix isn't a valid vital ID must be rejected on upload
func testValidateReferencedCustomHostVitalsRejectsMalformed(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	vitalID := createCustomHostVital(t, ds, "Function")

	// Valid numeric reference to an existing vital passes.
	require.NoError(t, ds.ValidateReferencedCustomHostVitals(ctx,
		[]string{fmt.Sprintf("echo $%s%d", fleet.CustomHostVitalPrefix, vitalID)}))

	// Non-numeric suffix is a malformed reference -> InvalidCustomHostVitalRefError.
	var invalidErr *fleet.InvalidCustomHostVitalRefError
	err := ds.ValidateReferencedCustomHostVitals(ctx,
		[]string{fmt.Sprintf("echo $%sasset_tag", fleet.CustomHostVitalPrefix)})
	require.ErrorAs(t, err, &invalidErr)

	// Braced malformed form -> also InvalidCustomHostVitalRefError.
	invalidErr = nil
	err = ds.ValidateReferencedCustomHostVitals(ctx,
		[]string{fmt.Sprintf("echo ${%sFOOBAR}", fleet.CustomHostVitalPrefix)})
	require.ErrorAs(t, err, &invalidErr)

	// Numeric-but-nonexistent id -> MissingCustomHostVitalsError (distinct from malformed).
	var missingErr *fleet.MissingCustomHostVitalsError
	err = ds.ValidateReferencedCustomHostVitals(ctx,
		[]string{fmt.Sprintf("echo $%s999999", fleet.CustomHostVitalPrefix)})
	require.ErrorAs(t, err, &missingErr)

	// No token at all -> no error.
	require.NoError(t, ds.ValidateReferencedCustomHostVitals(ctx, []string{"echo hello"}))
}
