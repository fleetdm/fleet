package mysql

// Tests for apple_mdm_os_updates.go. See that file for what belongs here.

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	fleetmdm "github.com/fleetdm/fleet/v4/server/mdm"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/nanodep/godep"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

func TestMDMAppleOSUpdates(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"NewMDMAppleDeclarationSoftwareUpdateTracking", testNewMDMAppleDeclarationSoftwareUpdateTracking},
		{"SetOrUpdateMDMAppleDeclarationSoftwareUpdateTracking", testSetOrUpdateMDMAppleDeclarationSoftwareUpdateTracking},
		{"AppleOSUpdatesReconcile", testAppleOSUpdatesReconcile},
		{"AppleOSUpdateAssets", testAppleOSUpdateAssets},
	}

	for _, c := range cases {
		t.Helper()
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)

			c.fn(t, ds)
		})
	}
}

func testNewMDMAppleDeclarationSoftwareUpdateTracking(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	suDecl := func(name, identifier string) *fleet.MDMAppleDeclaration {
		return &fleet.MDMAppleDeclaration{
			Identifier: identifier,
			Name:       name,
			RawJSON: json.RawMessage(fmt.Sprintf(`{
				"Type": %q,
				"Identifier": %q,
				"Payload": {"TargetOSVersion": "14.0", "TargetLocalDateTime": "2025-01-01T12:00:00"}
			}`, apple_mdm.DeclarationTypeSoftwareUpdate, identifier)),
		}
	}

	// The first OS-update declaration is created and tracked.
	_, err := ds.NewMDMAppleDeclaration(ctx, suDecl("su1", "com.fleet.su1"), nil)
	require.NoError(t, err)

	configured, err := ds.HasAppleUpdateConfigProfileConfigured(ctx, 0)
	require.NoError(t, err)
	require.True(t, configured)

	// A second OS-update declaration for the same team is allowed.
	_, err = ds.NewMDMAppleDeclaration(ctx, suDecl("su2", "com.fleet.su2"), nil)
	require.NoError(t, err)

	// The allowed declaration must have been persisted.
	var persistedCount int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &persistedCount,
			`SELECT COUNT(*) FROM mdm_apple_declarations WHERE team_id = 0 AND identifier = ?`, "com.fleet.su2")
	})
	require.Equal(t, 1, persistedCount)

	// A non OS-update declaration is unaffected by the existing tracked one.
	_, err = ds.NewMDMAppleDeclaration(ctx, declForTest("other", "other", ""), nil)
	require.NoError(t, err)
}

func testSetOrUpdateMDMAppleDeclarationSoftwareUpdateTracking(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "su-tracking"})
	require.NoError(t, err)

	suJSON := func(identifier, deadline string) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{
			"Type": %q,
			"Identifier": %q,
			"Payload": {"TargetOSVersion": "14.0", "TargetLocalDateTime": %q}
		}`, apple_mdm.DeclarationTypeSoftwareUpdate, identifier, deadline))
	}
	otherJSON := func(identifier string) json.RawMessage {
		return json.RawMessage(fmt.Sprintf(`{
			"Type": "com.apple.configuration.test",
			"Identifier": %q,
			"Payload": {"Echo": "test"}
		}`, identifier))
	}

	configured := func() bool {
		c, err := ds.HasAppleUpdateConfigProfileConfigured(ctx, tm.ID)
		require.NoError(t, err)
		return c
	}

	// a custom OS-update declaration is tracked on create
	decl, err := ds.NewMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "com.fleet.su",
		Name:       "su",
		TeamID:     &tm.ID,
		RawJSON:    suJSON("com.fleet.su", "2025-01-01T12:00:00"),
	}, nil)
	require.NoError(t, err)
	require.True(t, configured())

	// an edit that keeps OS-update content stays tracked
	updated, err := ds.SetOrUpdateMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "com.fleet.su",
		Name:       "su",
		TeamID:     &tm.ID,
		RawJSON:    suJSON("com.fleet.su", "2026-06-01T12:00:00"),
	}, nil, fleet.MDMAppleActivationApply)
	require.NoError(t, err)
	require.Equal(t, decl.DeclarationUUID, updated.DeclarationUUID)
	require.True(t, configured())

	// an edit away from OS-update content clears the tracking row, so the
	// team's OS updates settings are no longer blocked
	_, err = ds.SetOrUpdateMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "com.fleet.su",
		Name:       "su",
		TeamID:     &tm.ID,
		RawJSON:    otherJSON("com.fleet.su"),
	}, nil, fleet.MDMAppleActivationApply)
	require.NoError(t, err)
	require.False(t, configured())

	// an edit back into OS-update content re-tracks
	_, err = ds.SetOrUpdateMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "com.fleet.su",
		Name:       "su",
		TeamID:     &tm.ID,
		RawJSON:    suJSON("com.fleet.su", "2027-01-01T12:00:00"),
	}, nil, fleet.MDMAppleActivationApply)
	require.NoError(t, err)
	require.True(t, configured())

	// the settings-managed (Fleet-reserved name) OS-update declaration is
	// never tracked -- tracking it would block the settings that created it
	tm2, err := ds.NewTeam(ctx, &fleet.Team{Name: "su-tracking-reserved"})
	require.NoError(t, err)
	_, err = ds.SetOrUpdateMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "com.fleetdm.fleet.mdm.apple.osupdates",
		Name:       fleetmdm.FleetMacOSUpdatesProfileName,
		TeamID:     &tm2.ID,
		RawJSON:    suJSON("com.fleetdm.fleet.mdm.apple.osupdates", "2027-01-01T12:00:00"),
	}, nil, fleet.MDMAppleActivationApply)
	require.NoError(t, err)
	reservedConfigured, err := ds.HasAppleUpdateConfigProfileConfigured(ctx, tm2.ID)
	require.NoError(t, err)
	require.False(t, reservedConfigured)
}

func TestGetMDMAppleOSUpdatesSettingsByHostSerial(t *testing.T) {
	ds := CreateMySQLDS(t)
	defer ds.Close()

	keys := []string{"ios", "ipados", "macos"}
	devicesByKey := map[string]godep.Device{
		"ios":    {SerialNumber: "dep-serial-ios-updates", DeviceFamily: "iPhone"},
		"ipados": {SerialNumber: "dep-serial-ipados-updates", DeviceFamily: "iPad"},
		"macos":  {SerialNumber: "dep-serial-macos-updates", DeviceFamily: "Mac"},
	}

	getConfigSettings := func(teamID uint, key string) *fleet.AppleOSUpdateSettings {
		var settings fleet.AppleOSUpdateSettings
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			stmt := fmt.Sprintf(`SELECT json_value->'$.mdm.%s_updates' FROM app_config_json`, key)
			if teamID > 0 {
				stmt = fmt.Sprintf(`SELECT config->'$.mdm.%s_updates' FROM teams WHERE id = %d`, key, teamID)
			}
			var raw json.RawMessage
			if err := sqlx.GetContext(context.Background(), q, &raw, stmt); err != nil {
				return err
			}
			if err := json.Unmarshal(raw, &settings); err != nil {
				return err
			}
			return nil
		})
		return &settings
	}

	setConfigSettings := func(teamID uint, key string, minVersion string) {
		var mv *string
		if minVersion != "" {
			mv = &minVersion
		}
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			stmt := fmt.Sprintf(`UPDATE app_config_json SET json_value = JSON_SET(json_value, '$.mdm.%s_updates.minimum_version', ?)`, key)
			if teamID > 0 {
				stmt = fmt.Sprintf(`UPDATE teams SET config = JSON_SET(config, '$.mdm.%s_updates.minimum_version', ?) WHERE id = %d`, key, teamID)
			}
			if _, err := q.ExecContext(context.Background(), stmt, mv); err != nil {
				return err
			}
			return nil
		})
	}

	checkExpectedVersion := func(t *testing.T, gotSettings *fleet.AppleOSUpdateSettings, expectedVersion string) {
		if expectedVersion == "" {
			require.True(t, gotSettings.MinimumVersion.Set)
			require.False(t, gotSettings.MinimumVersion.Valid)
			require.Empty(t, gotSettings.MinimumVersion.Value)
		} else {
			require.True(t, gotSettings.MinimumVersion.Set)
			require.True(t, gotSettings.MinimumVersion.Valid)
			require.Equal(t, expectedVersion, gotSettings.MinimumVersion.Value)
		}
	}

	checkDevice := func(t *testing.T, teamID uint, key string, wantVersion string) {
		checkExpectedVersion(t, getConfigSettings(teamID, key), wantVersion)
		platform, gotSettings, err := ds.GetMDMAppleOSUpdatesSettingsByHostSerial(context.Background(), devicesByKey[key].SerialNumber)
		require.NoError(t, err)
		checkExpectedVersion(t, gotSettings, wantVersion)
		if key == "macos" {
			require.Equal(t, "darwin", platform)
		} else {
			require.Equal(t, platform, key)
		}
	}

	// empty global settings to start
	for _, key := range keys {
		checkExpectedVersion(t, getConfigSettings(0, key), "")
	}

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(context.Background(), &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, abmToken.ID)

	// ingest some test devices
	n, err := ds.IngestMDMAppleDevicesFromDEPSync(context.Background(), []godep.Device{devicesByKey["ios"], devicesByKey["ipados"], devicesByKey["macos"]}, abmToken.ID, fleet.ABDefaultTeams{})
	require.NoError(t, err)
	require.Equal(t, int64(3), n)
	hostIDsByKey := map[string]uint{}
	for key, device := range devicesByKey {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			var hid uint
			err = sqlx.GetContext(context.Background(), q, &hid, "SELECT id FROM hosts WHERE hardware_serial = ?", device.SerialNumber)
			require.NoError(t, err)
			hostIDsByKey[key] = hid
			return nil
		})
	}

	// not set in global config, so devics should return empty
	checkDevice(t, 0, "ios", "")
	checkDevice(t, 0, "ipados", "")
	checkDevice(t, 0, "macos", "")

	// set the minimum version for ios
	setConfigSettings(0, "ios", "17.1")
	checkDevice(t, 0, "ios", "17.1")
	checkDevice(t, 0, "ipados", "") // no change
	checkDevice(t, 0, "macos", "")  // no change

	// set the minimum version for ipados
	setConfigSettings(0, "ipados", "17.2")
	checkDevice(t, 0, "ios", "17.1") // no change
	checkDevice(t, 0, "ipados", "17.2")
	checkDevice(t, 0, "macos", "") // no change

	// set the minimum version for macos
	setConfigSettings(0, "macos", "14.5")
	checkDevice(t, 0, "ios", "17.1")    // no change
	checkDevice(t, 0, "ipados", "17.2") // no change
	checkDevice(t, 0, "macos", "14.5")

	// create a team
	team, err := ds.NewTeam(context.Background(), &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	// empty team settings to start
	for _, key := range keys {
		checkExpectedVersion(t, getConfigSettings(team.ID, key), "")
	}

	// transfer ios and ipados to the team
	err = ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team.ID, []uint{hostIDsByKey["ios"], hostIDsByKey["ipados"]}))
	require.NoError(t, err)

	checkDevice(t, team.ID, "ios", "")    // team settings are empty to start
	checkDevice(t, team.ID, "ipados", "") // team settings are empty to start
	checkDevice(t, 0, "macos", "14.5")    // no change, still global

	setConfigSettings(team.ID, "ios", "17.3")
	checkDevice(t, team.ID, "ios", "17.3") // team settings are set for ios
	checkDevice(t, team.ID, "ipados", "")  // team settings are empty for ipados
	checkDevice(t, 0, "macos", "14.5")     // no change, still global

	setConfigSettings(team.ID, "ipados", "17.4")
	checkDevice(t, team.ID, "ios", "17.3")    // no change in team settings for ios
	checkDevice(t, team.ID, "ipados", "17.4") // team settings are set for ipados
	checkDevice(t, 0, "macos", "14.5")        // no change, still global

	// transfer macos to the team
	err = ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team.ID, []uint{hostIDsByKey["macos"]}))
	require.NoError(t, err)
	checkDevice(t, team.ID, "macos", "") // team settings are empty for macos

	setConfigSettings(team.ID, "macos", "14.6")
	checkDevice(t, team.ID, "macos", "14.6") // team settings are set for macos

	// create a non-DEP host
	_, err = ds.NewHost(context.Background(), &fleet.Host{
		OsqueryHostID:  new("non-dep-osquery-id"),
		NodeKey:        new("non-dep-node-key"),
		UUID:           "non-dep-uuid",
		Hostname:       "non-dep-hostname",
		Platform:       "macos",
		HardwareSerial: "non-dep-serial",
	})
	require.NoError(t, err)

	// non-DEP host should return a not-found error (so callers can skip the
	// OS updates check and allow enrollment to proceed)
	_, _, err = ds.GetMDMAppleOSUpdatesSettingsByHostSerial(context.Background(), "non-dep-serial")
	require.True(t, fleet.IsNotFound(err), "expected not found error, got %v", err)

	// deleted DEP host should return a not-found error
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(context.Background(), "UPDATE host_dep_assignments SET deleted_at = NOW() WHERE host_id = ?", hostIDsByKey["macos"])
		return err
	})
	_, _, err = ds.GetMDMAppleOSUpdatesSettingsByHostSerial(context.Background(), devicesByKey["macos"].SerialNumber)
	require.True(t, fleet.IsNotFound(err), "expected not found error, got %v", err)

	// a DEP host on a platform without Apple OS update settings is also not
	// found, rather than a server error
	unsupportedHost, err := ds.NewHost(context.Background(), &fleet.Host{
		OsqueryHostID:  new("unsupported-platform-osquery-id"),
		NodeKey:        new("unsupported-platform-node-key"),
		UUID:           "unsupported-platform-uuid",
		Hostname:       "unsupported-platform-hostname",
		Platform:       "windows",
		HardwareSerial: "unsupported-platform-serial",
	})
	require.NoError(t, err)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(context.Background(),
			"INSERT INTO host_dep_assignments (host_id, hardware_serial) VALUES (?, ?)",
			unsupportedHost.ID, unsupportedHost.HardwareSerial)
		return err
	})
	_, _, err = ds.GetMDMAppleOSUpdatesSettingsByHostSerial(context.Background(), unsupportedHost.HardwareSerial)
	require.True(t, fleet.IsNotFound(err), "expected not found error, got %v", err)
}

func testAppleOSUpdatesReconcile(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "os-updates-team"})
	require.NoError(t, err)

	newHost := func(hostUUID, platform, deviceID string) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			OsqueryHostID:   new(hostUUID),
			NodeKey:         new(hostUUID),
			UUID:            hostUUID,
			Hostname:        hostUUID,
			Platform:        platform,
		})
		require.NoError(t, err)
		require.NoError(t, ds.InsertAppleSoftwareUpdateDeviceID(ctx, hostUUID, deviceID))
		return h
	}

	// UUIDs are chosen so that lexical host_uuid order is mac-team, mac-noteam, ios-noteam.
	hMacTeam := newHost("aaa-mac-team", "darwin", "Mac14,2")
	hMacNoTeam := newHost("bbb-mac-noteam", "darwin", "Mac14,2")
	hIOSNoTeam := newHost("ccc-ios-noteam", "ios", "iPhone15,2")
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{hMacTeam.ID})))

	latest := func(darwin, ios, ipados map[uint]int) map[string]map[uint]int {
		return map[string]map[uint]int{"darwin": darwin, "ios": ios, "ipados": ipados}
	}
	uuidsOf := func(hosts []*fleet.AppleSoftwareUpdateHost) []string {
		out := make([]string, len(hosts))
		for i, h := range hosts {
			out[i] = h.HostUUID
		}
		return out
	}

	t.Run("ListForReconcile filters by team and platform", func(t *testing.T) {
		got, err := ds.ListAppleOSUpdateHostsForReconcile(ctx, "", 100, latest(map[uint]int{team.ID: 2}, nil, nil))
		require.NoError(t, err)
		require.Equal(t, []string{hMacTeam.UUID}, uuidsOf(got))
		require.Equal(t, "darwin", got[0].Platform)
		require.Equal(t, team.ID, got[0].TeamID)
	})

	t.Run("ListForReconcile matches no-team hosts via team_id 0", func(t *testing.T) {
		got, err := ds.ListAppleOSUpdateHostsForReconcile(ctx, "", 100, latest(map[uint]int{0: 2}, nil, nil))
		require.NoError(t, err)
		require.Equal(t, []string{hMacNoTeam.UUID}, uuidsOf(got))
		require.Equal(t, uint(0), got[0].TeamID)
	})

	t.Run("ListForReconcile returns hosts with an existing target even without a latest team", func(t *testing.T) {
		deadline := time.Now().UTC().Truncate(time.Microsecond)
		require.NoError(t, ds.SetAppleOSUpdateTargetsAndResend(ctx, []*fleet.ComputedAppleSoftwareUpdateHost{{
			HostUUID: hIOSNoTeam.UUID, TargetOSVersion: "18.1", TargetDeadline: &deadline,
		}}))
		// No teams have latest configured, but the iOS host now has a target set,
		// so the reconciler must still revisit it (to potentially clear it).
		got, err := ds.ListAppleOSUpdateHostsForReconcile(ctx, "", 100, latest(nil, nil, nil))
		require.NoError(t, err)
		require.Equal(t, []string{hIOSNoTeam.UUID}, uuidsOf(got))
		require.Equal(t, "18.1", got[0].TargetOSVersion)
		require.NotNil(t, got[0].TargetDeadline)
		require.True(t, deadline.Equal(*got[0].TargetDeadline))
	})

	t.Run("ListForReconcile paginates by host_uuid cursor", func(t *testing.T) {
		all := latest(map[uint]int{team.ID: 2, 0: 2}, map[uint]int{0: 2}, nil)
		page1, err := ds.ListAppleOSUpdateHostsForReconcile(ctx, "", 2, all)
		require.NoError(t, err)
		require.Equal(t, []string{hMacTeam.UUID, hMacNoTeam.UUID}, uuidsOf(page1))

		page2, err := ds.ListAppleOSUpdateHostsForReconcile(ctx, page1[len(page1)-1].HostUUID, 2, all)
		require.NoError(t, err)
		require.Equal(t, []string{hIOSNoTeam.UUID}, uuidsOf(page2))
	})

	t.Run("SetTargetsAndResend upserts targets and resets only the OS-update declaration", func(t *testing.T) {
		// Seed two declarations on the mac team host: one OS-update declaration
		// (status should be reset for resend) and one unrelated declaration
		// (must be left untouched).
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			for _, d := range []struct{ ident, name string }{
				{"os-updates", fleetmdm.FleetMacOSUpdatesProfileName},
				{"other", "Some Other Profile"},
			} {
				if _, err := q.ExecContext(ctx,
					`INSERT INTO host_mdm_apple_declarations (host_uuid, status, operation_type, token, declaration_identifier, declaration_uuid, declaration_name, scope) VALUES (?, ?, ?, UNHEX(REPEAT('00', 16)), ?, ?, ?, 'System')`,
					hMacTeam.UUID, fleet.MDMDeliveryVerified, fleet.MDMOperationTypeInstall, d.ident, uuid.NewString(), d.name); err != nil {
					return err
				}
			}
			return nil
		})

		resolvedAt := time.Now().UTC().Truncate(time.Microsecond)
		deadline := resolvedAt.Add(48 * time.Hour)
		require.NoError(t, ds.SetAppleOSUpdateTargetsAndResend(ctx, []*fleet.ComputedAppleSoftwareUpdateHost{{
			HostUUID: hMacTeam.UUID, TargetOSVersion: "15.1", TargetDeadline: &deadline, ResolvedAt: &resolvedAt,
			Resend: true,
		}}))

		var row fleet.AppleSoftwareUpdateHost
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &row,
				`SELECT host_uuid, target_os_version, target_deadline, resolved_at FROM host_mdm_apple_os_updates WHERE host_uuid = ?`, hMacTeam.UUID)
		})
		require.Equal(t, "15.1", row.TargetOSVersion)
		require.NotNil(t, row.TargetDeadline)
		require.True(t, deadline.Equal(*row.TargetDeadline))
		require.NotNil(t, row.ResolvedAt)
		require.True(t, resolvedAt.Equal(*row.ResolvedAt))

		var decls []struct {
			Name   string  `db:"declaration_name"`
			Status *string `db:"status"`
		}
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &decls,
				`SELECT declaration_name, status FROM host_mdm_apple_declarations WHERE host_uuid = ? ORDER BY declaration_name`, hMacTeam.UUID)
		})
		byName := map[string]*string{}
		for _, d := range decls {
			byName[d.Name] = d.Status
		}
		require.Contains(t, byName, fleetmdm.FleetMacOSUpdatesProfileName)
		require.Nil(t, byName[fleetmdm.FleetMacOSUpdatesProfileName], "OS-update declaration status should be reset to NULL for resend")
		require.Contains(t, byName, "Some Other Profile")
		require.NotNil(t, byName["Some Other Profile"], "unrelated declaration should be untouched")
	})
}

func testAppleOSUpdateAssets(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	asset := func(version, build string) fleet.OSUpdateAsset {
		return fleet.OSUpdateAsset{
			ProductVersion:   version,
			Build:            build,
			PostingDate:      "2024-10-28",
			ExpirationDate:   "2025-10-28",
			SupportedDevices: []string{"Mac14,2"},
		}
	}
	versionsOf := func(assets []fleet.AppleSoftwareUpdateAsset) []string {
		out := make([]string, len(assets))
		for i, a := range assets {
			out[i] = a.ProductVersion
		}
		sort.Strings(out)
		return out
	}
	listed := func() map[string][]fleet.AppleSoftwareUpdateAsset {
		got, err := ds.ListAppleOSUpdateAssets(ctx)
		require.NoError(t, err)
		return got
	}

	require.NoError(t, ds.UpsertAppleOSUpdates(ctx, map[string][]fleet.OSUpdateAsset{
		"macos": {asset("15.1", "24B83"), asset("14.7.1", "23H222"), asset("13.7.1", "22H221")},
		"ios":   {asset("18.1", "22B83"), asset("17.7.1", "21H221")},
	}))

	t.Run("List returns the upserted assets per class", func(t *testing.T) {
		got := listed()
		require.Equal(t, []string{"13.7.1", "14.7.1", "15.1"}, versionsOf(got["macos"]))
		require.Equal(t, []string{"17.7.1", "18.1"}, versionsOf(got["ios"]))
		require.Equal(t, "2024-10-28", got["macos"][0].PostingDate.Format(time.DateOnly))
		require.Equal(t, "2025-10-28", got["macos"][0].ExpirationDate.Format(time.DateOnly))
		require.Equal(t, fleet.SliceString{"Mac14,2"}, got["macos"][0].SupportedDevices)
		require.False(t, got["macos"][0].FirstSeenAt.IsZero())

		// upserting without any changes, still updates updated_at
		prev := got
		require.NoError(t, ds.UpsertAppleOSUpdates(ctx, map[string][]fleet.OSUpdateAsset{
			"macos": {asset("15.1", "24B83"), asset("14.7.1", "23H222"), asset("13.7.1", "22H221")},
			"ios":   {asset("18.1", "22B83"), asset("17.7.1", "21H221")},
		}))
		// check that updated_at was updated
		got = listed()
		for class, assets := range got {
			for i, a := range assets {
				require.True(t, a.UpdatedAt.After(prev[class][i].UpdatedAt), "updated_at should be updated on upsert even if no changes")
			}
		}
	})

	t.Run("DeleteStale removes the assets missing from the new set", func(t *testing.T) {
		// 13.7.1 expired out of the macOS set and 17.7.1 out of the iOS set
		deleted, err := ds.DeleteStaleAppleOSUpdates(ctx, map[string][]fleet.OSUpdateAsset{
			"macos": {asset("15.1", "24B83"), asset("14.7.1", "23H222")},
			"ios":   {asset("18.1", "22B83")},
		})
		require.NoError(t, err)
		require.EqualValues(t, 2, deleted)

		got := listed()
		require.Equal(t, []string{"14.7.1", "15.1"}, versionsOf(got["macos"]))
		require.Equal(t, []string{"18.1"}, versionsOf(got["ios"]))
	})

	t.Run("DeleteStale matches on build so a rebuilt version is replaced", func(t *testing.T) {
		require.NoError(t, ds.UpsertAppleOSUpdates(ctx, map[string][]fleet.OSUpdateAsset{
			"macos": {asset("15.1", "24B2083")},
		}))
		require.Len(t, listed()["macos"], 3)

		deleted, err := ds.DeleteStaleAppleOSUpdates(ctx, map[string][]fleet.OSUpdateAsset{
			"macos": {asset("15.1", "24B2083"), asset("14.7.1", "23H222")},
		})
		require.NoError(t, err)
		require.EqualValues(t, 1, deleted, "the 15.1 asset with the superseded build is deleted")

		var builds []string
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &builds,
				`SELECT build FROM apple_software_update_assets WHERE class = 'macos' AND product_version = '15.1'`)
		})
		require.Equal(t, []string{"24B2083"}, builds)
	})

	t.Run("DeleteStale keeps the cached assets of a class with no reported assets", func(t *testing.T) {
		deleted, err := ds.DeleteStaleAppleOSUpdates(ctx, map[string][]fleet.OSUpdateAsset{
			"macos": {},
			"ios":   nil,
		})
		require.NoError(t, err)
		require.EqualValues(t, 0, deleted)

		got := listed()
		require.Len(t, got["macos"], 2)
		require.Len(t, got["ios"], 1)
	})

	t.Run("DeleteStale leaves the classes missing from the set untouched", func(t *testing.T) {
		deleted, err := ds.DeleteStaleAppleOSUpdates(ctx, map[string][]fleet.OSUpdateAsset{
			"macos": {asset("15.1", "24B2083"), asset("14.7.1", "23H222")},
		})
		require.NoError(t, err)
		require.EqualValues(t, 0, deleted)
		require.Len(t, listed()["ios"], 1)
	})
}
