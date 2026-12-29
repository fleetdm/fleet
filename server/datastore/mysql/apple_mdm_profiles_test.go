package mysql

// Tests for apple_mdm_profiles.go. See that file for what belongs here.

import (
	"bytes"
	"context"
	"crypto/md5" // nolint:gosec // used only to hash for efficient comparisons
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	fleetmdm "github.com/fleetdm/fleet/v4/server/mdm"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/mobileconfig"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/fleetdm/fleet/v4/server/service"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMDMAppleProfiles(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"TestNewMDMAppleConfigProfileDuplicateName", testNewMDMAppleConfigProfileDuplicateName},
		{"GetHostMDMAppleProfilesOrphanedRows", testGetHostMDMAppleProfilesOrphanedRows},
		{"QueueHostMDMAppleProfileInstallAndRemoval", testQueueHostMDMAppleProfileInstallAndRemoval},
		{"TestNewMDMAppleConfigProfileLabels", testNewMDMAppleConfigProfileLabels},
		{"TestNewMDMAppleConfigProfileDuplicateIdentifier", testNewMDMAppleConfigProfileDuplicateIdentifier},
		{"TestUpdateMDMAppleConfigProfile", testUpdateMDMAppleConfigProfile},
		{"TestVerifyAppleConfigProfileScopesDoNotConflict", testVerifyAppleConfigProfileScopesDoNotConflict},
		{"TestDeleteMDMAppleConfigProfile", testDeleteMDMAppleConfigProfile},
		{"TestBulkUpsertMDMAppleHostProfilesRemoveIgnoreError", testBulkUpsertMDMAppleHostProfilesRemoveIgnoreError},
		{"TestDeleteMDMAppleConfigProfileWithPendingInstalls", testDeleteMDMAppleConfigProfileWithPendingInstalls},
		{"TestDeleteMDMAppleConfigProfileCleansUpOptIns", testDeleteMDMAppleConfigProfileCleansUpOptIns},
		{"TestDeleteMDMAppleConfigProfileByTeamAndIdentifier", testDeleteMDMAppleConfigProfileByTeamAndIdentifier},
		{"TestListMDMAppleConfigProfiles", testListMDMAppleConfigProfiles},
		{"TestHostDetailsMDMProfiles", testHostDetailsMDMProfiles},
		{"TestHostDetailsMDMProfilesIOSIPadOS", testHostDetailsMDMProfilesIOSIPadOS},
		{"TestBatchSetMDMAppleProfiles", testBatchSetMDMAppleProfiles},
		{"TestBatchSetMDMAppleProfilesRenameChainAndSwap", testBatchSetMDMAppleProfilesRenameChainAndSwap},
		{"TestBatchSetMDMAppleProfilesClearsStaleBrokenLabels", testBatchSetMDMAppleProfilesClearsStaleBrokenLabels},
		{"TestGetMDMAppleProfilesContents", testGetMDMAppleProfilesContents},
		{"TestIgnoreMDMClientError", testDoNotIgnoreMDMClientError},
		{"TestBulkUpsertMDMAppleConfigProfiles", testBulkUpsertMDMAppleConfigProfile},
		{"TestSetVerifiedMacOSProfiles", testSetVerifiedMacOSProfiles},
		{"TestMDMAppleConfigProfileHash", testMDMAppleConfigProfileHash},
		{"TestUpsertMDMAppleFleetConfigProfile", testUpsertMDMAppleFleetConfigProfile},
		{"MDMAppleProfilesOnIOSIPadOS", testMDMAppleProfilesOnIOSIPadOS},
		{"MDMManagedSCEPCertificates", testMDMManagedSCEPCertificates},
		{"MDMManagedDigicertCertificates", testMDMManagedDigicertCertificates},
		{"MDMManagedCertificatesFollowAdoptedProfile", testMDMManagedCertificatesFollowAdoptedProfile},
		{"SetMDMAppleProfilesWithVariables", testSetMDMAppleProfilesWithVariables},
		{"DeleteMDMAppleConfigProfileWithPolicyAutomation", testDeleteMDMAppleConfigProfileWithPolicyAutomation},
		{"HostMDMProfileOptIns", testHostMDMProfileOptIns},
	}

	for _, c := range cases {
		t.Helper()
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)

			c.fn(t, ds)
		})
	}
}

func testNewMDMAppleConfigProfileDuplicateName(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// create a couple Apple profiles for no-team
	profA, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("a", "a", 0), nil)
	require.NoError(t, err)
	require.NotZero(t, profA.ProfileID) //nolint:staticcheck // legacy ID is still stored
	require.NotEmpty(t, profA.ProfileUUID)
	require.Equal(t, "a", string(profA.ProfileUUID[0]))
	profB, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("b", "b", 0), nil)
	require.NoError(t, err)
	require.NotZero(t, profB.ProfileID) //nolint:staticcheck // legacy ID is still stored
	require.NotEmpty(t, profB.ProfileUUID)
	require.Equal(t, "a", string(profB.ProfileUUID[0]))
	// create a Windows profile for no-team
	profC, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{Name: "c", TeamID: nil, SyncML: []byte("<Replace></Replace>")}, nil)
	require.NoError(t, err)
	require.NotEmpty(t, profC.ProfileUUID)
	require.Equal(t, "w", string(profC.ProfileUUID[0]))

	// create the same name for team 1 as Apple profile
	profATm, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("a", "a", 1), nil)
	require.NoError(t, err)
	require.NotZero(t, profATm.ProfileID) //nolint:staticcheck // legacy ID is still stored
	require.NotEmpty(t, profATm.ProfileUUID)
	require.Equal(t, "a", string(profATm.ProfileUUID[0]))
	require.NotNil(t, profATm.TeamID)
	require.Equal(t, uint(1), *profATm.TeamID)
	// create the same B profile for team 1 as Windows profile
	profBTm, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{Name: "b", TeamID: new(uint(1)), SyncML: []byte("<Replace></Replace>")}, nil)
	require.NoError(t, err)
	require.NotEmpty(t, profBTm.ProfileUUID)

	var existsErr *existsError
	// create a duplicate of Apple for no-team
	_, err = ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("b", "b", 0), nil)
	require.Error(t, err)
	require.ErrorAs(t, err, &existsErr)
	// create a duplicate of Windows for no-team
	_, err = ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("c", "c", 0), nil)
	require.Error(t, err)
	require.ErrorAs(t, err, &existsErr)
	// create a duplicate of Apple for team
	_, err = ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("a", "a", 1), nil)
	require.Error(t, err)
	require.ErrorAs(t, err, &existsErr)
	// create a duplicate of Windows for team
	_, err = ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("b", "b", 1), nil)
	require.Error(t, err)
	require.ErrorAs(t, err, &existsErr)
	// create a duplicate name with a Windows profile for no-team
	_, err = ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{Name: "a", TeamID: nil, SyncML: []byte("<Replace></Replace>")}, nil)
	require.Error(t, err)
	require.ErrorAs(t, err, &existsErr)
	// create a duplicate name with a Windows profile for team
	_, err = ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{Name: "a", TeamID: new(uint(1)), SyncML: []byte("<Replace></Replace>")}, nil)
	require.Error(t, err)
	require.ErrorAs(t, err, &existsErr)
}

func testNewMDMAppleConfigProfileLabels(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	dummyMC := mobileconfig.Mobileconfig([]byte("DummyTestMobileconfigBytes"))
	cp := fleet.MDMAppleConfigProfile{
		Name:         "DummyTestName",
		Identifier:   "DummyTestIdentifier",
		Mobileconfig: dummyMC,
		TeamID:       nil,
		LabelsIncludeAll: []fleet.ConfigurationProfileLabel{
			{LabelName: "foo", LabelID: 1},
		},
	}
	_, err := ds.NewMDMAppleConfigProfile(ctx, cp, nil)
	require.Error(t, err)
	require.True(t, fleet.IsForeignKey(err))

	label := &fleet.Label{
		Name:        "my label",
		Description: "a label",
		Query:       "select 1 from processes;",
		Platform:    "darwin",
	}
	label, err = ds.NewLabel(ctx, label)
	require.NoError(t, err)
	cp.LabelsIncludeAll = []fleet.ConfigurationProfileLabel{
		{LabelName: label.Name, LabelID: label.ID},
	}
	prof, err := ds.NewMDMAppleConfigProfile(ctx, cp, nil)
	require.NoError(t, err)
	require.NotEmpty(t, prof.ProfileUUID)
}

func testNewMDMAppleConfigProfileDuplicateIdentifier(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	initialCP := storeDummyConfigProfilesForTest(t, ds, 1)[0]

	// cannot create another profile with the same identifier if it is on the same team
	duplicateCP := fleet.MDMAppleConfigProfile{
		Name:         "DifferentNameDoesNotMatter",
		Identifier:   initialCP.Identifier,
		TeamID:       initialCP.TeamID,
		Mobileconfig: initialCP.Mobileconfig,
	}
	_, err := ds.NewMDMAppleConfigProfile(ctx, duplicateCP, nil)
	expectedErr := &existsError{ResourceType: "MDMAppleConfigProfile.PayloadIdentifier", Identifier: initialCP.Identifier, TeamID: initialCP.TeamID}
	require.ErrorContains(t, err, expectedErr.Error())

	// can create another profile with the same name if it is on a different team
	duplicateCP.TeamID = new(*duplicateCP.TeamID + 1)
	newCP, err := ds.NewMDMAppleConfigProfile(ctx, duplicateCP, nil)
	require.NoError(t, err)
	checkConfigProfile(t, duplicateCP, *newCP)

	storedCP, err := ds.GetMDMAppleConfigProfile(ctx, newCP.ProfileUUID)
	require.NoError(t, err)
	checkConfigProfile(t, *newCP, *storedCP)
	require.Nil(t, storedCP.LabelsIncludeAll)

	// create a label-based profile
	lbl, err := ds.NewLabel(ctx, &fleet.Label{Name: "lbl", Query: "select 1"})
	require.NoError(t, err)

	labelCP := fleet.MDMAppleConfigProfile{
		Name:         "label-based",
		Identifier:   "label-based",
		Mobileconfig: mobileconfig.Mobileconfig([]byte("LabelTestMobileconfigBytes")),
		LabelsIncludeAll: []fleet.ConfigurationProfileLabel{
			{LabelName: lbl.Name, LabelID: lbl.ID},
		},
	}
	labelProf, err := ds.NewMDMAppleConfigProfile(ctx, labelCP, nil)
	require.NoError(t, err)

	prof, err := ds.GetMDMAppleConfigProfile(ctx, labelProf.ProfileUUID)
	require.NoError(t, err)
	require.Len(t, prof.LabelsIncludeAll, 1)
	require.Equal(t, lbl.Name, prof.LabelsIncludeAll[0].LabelName)
	require.False(t, prof.LabelsIncludeAll[0].Broken)

	// simulate a broken label by nullifying its id in the join table
	// (direct DeleteLabel is now blocked when referenced by a profile)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE mdm_configuration_profile_labels SET label_id = NULL WHERE apple_profile_uuid = ? AND label_id = ?`, labelProf.ProfileUUID, lbl.ID)
		return err
	})

	prof, err = ds.GetMDMAppleConfigProfile(ctx, labelProf.ProfileUUID)
	require.NoError(t, err)
	require.Len(t, prof.LabelsIncludeAll, 1)
	require.Empty(t, prof.LabelsIncludeAll[0].LabelName)
	require.True(t, prof.LabelsIncludeAll[0].Broken)
}

func testUpdateMDMAppleConfigProfile(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// profile content update in place preserves the ProfileUUID and updates the checksum
	initialCP := storeDummyConfigProfilesForTest(t, ds, 1)[0]
	newMobileconfig := mobileconfig.Mobileconfig([]byte("UpdatedTestMobileconfigBytes"))
	updated, err := ds.UpdateMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		ProfileUUID:  initialCP.ProfileUUID,
		Identifier:   initialCP.Identifier,
		Name:         initialCP.Name,
		TeamID:       initialCP.TeamID,
		Mobileconfig: newMobileconfig,
	}, nil)
	require.NoError(t, err)
	require.Equal(t, initialCP.ProfileUUID, updated.ProfileUUID)
	require.Equal(t, newMobileconfig, updated.Mobileconfig)
	// proves the real UNHEX(MD5(mobileconfig)) SQL actually recomputed the
	// checksum, rather than leaving the old one in place
	require.NotEqual(t, initialCP.Checksum, updated.Checksum)

	// confirms values actually stored in the DB match what was returned from the update call
	storedCP, err := ds.GetMDMAppleConfigProfile(ctx, initialCP.ProfileUUID)
	require.NoError(t, err)
	require.Equal(t, newMobileconfig, storedCP.Mobileconfig)
	require.Equal(t, updated.Checksum, storedCP.Checksum)

	// the display name may change along with the profile content, matching the
	// same identifier-keyed upsert convention GitOps uses
	renamed, err := ds.UpdateMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		ProfileUUID:  initialCP.ProfileUUID,
		Identifier:   initialCP.Identifier,
		Name:         "A Brand New Name",
		TeamID:       initialCP.TeamID,
		Mobileconfig: newMobileconfig,
	}, nil)
	require.NoError(t, err)
	require.Equal(t, "A Brand New Name", renamed.Name)
	// checksum is derived from the mobileconfig bytes alone -- unchanged content
	// means unchanged checksum, even though the name (and thus this UPDATE's
	// SET name = ? clause) did change
	require.Equal(t, updated.Checksum, renamed.Checksum)

	// mismatched identifier is rejected
	_, err = ds.UpdateMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		ProfileUUID:  initialCP.ProfileUUID,
		Identifier:   "com.fleetdm.a-different-identifier",
		Name:         "A Brand New Name",
		TeamID:       initialCP.TeamID,
		Mobileconfig: newMobileconfig,
	}, nil)
	require.ErrorContains(t, err, "PayloadIdentifier must match")

	// updating a nonexistent profile returns a not-found error
	_, err = ds.UpdateMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		ProfileUUID: "a" + uuid.NewString(),
		Identifier:  "com.fleetdm.does-not-exist",
		Name:        "Does Not Exist",
		TeamID:      initialCP.TeamID,
	}, nil)
	require.True(t, fleet.IsNotFound(err))

	// renaming to a name that collides with a DIFFERENT existing profile in the
	// same team is a real duplicate-key conflict, not just a validation rule
	otherCP, err := ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		Name:         "SomeOtherDummyName",
		Identifier:   "com.fleetdm.some-other-identifier",
		Mobileconfig: mobileconfig.Mobileconfig([]byte("SomeOtherDummyMobileconfigBytes")),
	}, nil)
	require.NoError(t, err)
	_, err = ds.UpdateMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		ProfileUUID:  initialCP.ProfileUUID,
		Identifier:   initialCP.Identifier,
		Name:         otherCP.Name,
		TeamID:       initialCP.TeamID,
		Mobileconfig: newMobileconfig,
	}, nil)
	expectedErr := &existsError{ResourceType: "MDMAppleConfigProfile.PayloadDisplayName", Identifier: otherCP.Name, TeamID: initialCP.TeamID}
	require.ErrorContains(t, err, expectedErr.Error())

	// renaming to a name already used by a DIFFERENT team's profile succeeds --
	// the unique index is scoped to (team_id, name), not name alone
	otherTeamID := *initialCP.TeamID + 1
	crossTeamName := "CrossTeamDummyName"
	_, err = ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		Name:         crossTeamName,
		Identifier:   "com.fleetdm.cross-team-identifier",
		TeamID:       &otherTeamID,
		Mobileconfig: mobileconfig.Mobileconfig([]byte("CrossTeamMobileconfigBytes")),
	}, nil)
	require.NoError(t, err)
	renamedAcrossTeam, err := ds.UpdateMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		ProfileUUID:  initialCP.ProfileUUID,
		Identifier:   initialCP.Identifier,
		Name:         crossTeamName,
		TeamID:       initialCP.TeamID,
		Mobileconfig: newMobileconfig,
	}, nil)
	require.NoError(t, err)
	require.Equal(t, crossTeamName, renamedAcrossTeam.Name)

	// labels replace the previous set entirely rather than merging with it
	label1, err := ds.NewLabel(ctx, &fleet.Label{Name: "update-label-1", Query: "select 1"})
	require.NoError(t, err)
	label2, err := ds.NewLabel(ctx, &fleet.Label{Name: "update-label-2", Query: "select 1"})
	require.NoError(t, err)
	storedCP, err = ds.GetMDMAppleConfigProfile(ctx, initialCP.ProfileUUID)
	require.NoError(t, err)
	checksumBeforeLabelChanges := storedCP.Checksum
	// a labels-only update must NOT touch the checksum -- the profile-manager
	// cron diffs on checksum, so a bump here would cause needless redelivery.
	// Name is omitted: it's only read in the content-update branch.
	_, err = ds.UpdateMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		ProfileUUID: initialCP.ProfileUUID,
		Identifier:  initialCP.Identifier,
		TeamID:      initialCP.TeamID,
		LabelsIncludeAll: []fleet.ConfigurationProfileLabel{
			{LabelName: label1.Name, LabelID: label1.ID},
		},
	}, nil)
	require.NoError(t, err)

	storedCP, err = ds.GetMDMAppleConfigProfile(ctx, initialCP.ProfileUUID)
	require.NoError(t, err)
	require.Len(t, storedCP.LabelsIncludeAll, 1)
	require.Equal(t, label1.Name, storedCP.LabelsIncludeAll[0].LabelName)
	require.Equal(t, checksumBeforeLabelChanges, storedCP.Checksum)

	_, err = ds.UpdateMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		ProfileUUID: initialCP.ProfileUUID,
		Identifier:  initialCP.Identifier,
		TeamID:      initialCP.TeamID,
		LabelsIncludeAny: []fleet.ConfigurationProfileLabel{
			{LabelName: label2.Name, LabelID: label2.ID},
		},
	}, nil)
	require.NoError(t, err)

	storedCP, err = ds.GetMDMAppleConfigProfile(ctx, initialCP.ProfileUUID)
	require.NoError(t, err)
	require.Empty(t, storedCP.LabelsIncludeAll)
	require.Equal(t, checksumBeforeLabelChanges, storedCP.Checksum)
	require.Len(t, storedCP.LabelsIncludeAny, 1)
	require.Equal(t, label2.Name, storedCP.LabelsIncludeAny[0].LabelName)

	// labels_exclude_any can be combined with an include mode in the same call
	label3, err := ds.NewLabel(ctx, &fleet.Label{Name: "update-label-3", Query: "select 1"})
	require.NoError(t, err)

	_, err = ds.UpdateMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		ProfileUUID: initialCP.ProfileUUID,
		Identifier:  initialCP.Identifier,
		TeamID:      initialCP.TeamID,
		LabelsIncludeAny: []fleet.ConfigurationProfileLabel{
			{LabelName: label2.Name, LabelID: label2.ID},
		},
		LabelsExcludeAny: []fleet.ConfigurationProfileLabel{
			{LabelName: label3.Name, LabelID: label3.ID},
		},
	}, nil)
	require.NoError(t, err)

	storedCP, err = ds.GetMDMAppleConfigProfile(ctx, initialCP.ProfileUUID)
	require.NoError(t, err)
	require.Equal(t, checksumBeforeLabelChanges, storedCP.Checksum)
	require.Len(t, storedCP.LabelsIncludeAny, 1)
	require.Equal(t, label2.Name, storedCP.LabelsIncludeAny[0].LabelName)
	require.Len(t, storedCP.LabelsExcludeAny, 1)
	require.Equal(t, label3.Name, storedCP.LabelsExcludeAny[0].LabelName)

	// clearing labels entirely removes all associations
	_, err = ds.UpdateMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		ProfileUUID: initialCP.ProfileUUID,
		Identifier:  initialCP.Identifier,
		TeamID:      initialCP.TeamID,
	}, nil)
	require.NoError(t, err)

	storedCP, err = ds.GetMDMAppleConfigProfile(ctx, initialCP.ProfileUUID)
	require.NoError(t, err)
	require.Empty(t, storedCP.LabelsIncludeAny)
	require.Empty(t, storedCP.LabelsExcludeAny)
	require.Equal(t, checksumBeforeLabelChanges, storedCP.Checksum)

	// a labels-only edit (no new content) must NOT touch variable associations:
	// the content didn't change, so its variables didn't either, and wiping
	// them would break variable-driven redelivery (e.g. IdP email changes).
	// A content edit, in contrast, rebuilds them (cleared here by passing nil).
	varNamesStmt := `
		SELECT fv.name
		FROM mdm_configuration_profile_variables mcpv
		JOIN fleet_variables fv ON mcpv.fleet_variable_id = fv.id
		WHERE mcpv.apple_profile_uuid = ?
		ORDER BY fv.name
	`
	varProfile, err := ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		Name:         "Labels-Only Fleet Vars Profile",
		Identifier:   "com.fleetdm.labels-only-vars",
		Mobileconfig: mobileconfig.Mobileconfig([]byte("VarsMobileconfigBytes $FLEET_VAR_HOST_UUID")),
	}, []fleet.FleetVarName{fleet.FleetVarHostUUID})
	require.NoError(t, err)
	varLabel, err := ds.NewLabel(ctx, &fleet.Label{Name: "apple-labels-only-vars-label", Query: "select 1"})
	require.NoError(t, err)
	_, err = ds.UpdateMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		ProfileUUID: varProfile.ProfileUUID,
		Identifier:  varProfile.Identifier,
		TeamID:      varProfile.TeamID,
		LabelsIncludeAll: []fleet.ConfigurationProfileLabel{
			{LabelName: varLabel.Name, LabelID: varLabel.ID},
		},
	}, nil)
	require.NoError(t, err)
	var varNames []string
	err = ds.writer(ctx).SelectContext(ctx, &varNames, varNamesStmt, varProfile.ProfileUUID)
	require.NoError(t, err)
	require.Equal(t, []string{"FLEET_VAR_" + string(fleet.FleetVarHostUUID)}, varNames,
		"a labels-only edit must preserve the profile's variable associations")

	_, err = ds.UpdateMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		ProfileUUID:  varProfile.ProfileUUID,
		Identifier:   varProfile.Identifier,
		Name:         varProfile.Name,
		TeamID:       varProfile.TeamID,
		Mobileconfig: mobileconfig.Mobileconfig([]byte("VarsMobileconfigBytes no vars anymore")),
	}, nil)
	require.NoError(t, err)
	err = ds.writer(ctx).SelectContext(ctx, &varNames, varNamesStmt, varProfile.ProfileUUID)
	require.NoError(t, err)
	require.Empty(t, varNames, "a content edit that drops the last Fleet variable must clear the stale association")

	// a content edit that changes the PayloadScope is rejected the same way the
	// create/GitOps paths reject it, before anything is written -- the scope
	// column and stored XML must not diverge
	mcWithScope := func(name, identifier, uuid string, scope fleet.PayloadScope) []byte {
		return fmt.Appendf(nil, `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadContent</key>
	<array/>
	<key>PayloadDisplayName</key>
	<string>%s</string>
	<key>PayloadIdentifier</key>
	<string>%s</string>
	<key>PayloadType</key>
	<string>Configuration</string>
	<key>PayloadUUID</key>
	<string>%s</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
	<key>PayloadScope</key>
	<string>%s</string>
</dict>
</plist>
`, name, identifier, uuid, scope)
	}
	systemMC := mcWithScope("Scoped Profile", "com.fleetdm.scoped", "u-scoped", fleet.PayloadScopeSystem)
	scopedProfile, err := ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		Name:         "Scoped Profile",
		Identifier:   "com.fleetdm.scoped",
		Mobileconfig: mobileconfig.Mobileconfig(systemMC),
		Scope:        fleet.PayloadScopeSystem,
	}, nil)
	require.NoError(t, err)
	_, err = ds.UpdateMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		ProfileUUID:  scopedProfile.ProfileUUID,
		Identifier:   scopedProfile.Identifier,
		Name:         scopedProfile.Name,
		TeamID:       scopedProfile.TeamID,
		Mobileconfig: mobileconfig.Mobileconfig(mcWithScope("Scoped Profile", "com.fleetdm.scoped", "u-scoped", fleet.PayloadScopeUser)),
		Scope:        fleet.PayloadScopeUser,
	}, nil)
	require.ErrorContains(t, err, "PayloadScope")
	storedScoped, err := ds.GetMDMAppleConfigProfile(ctx, scopedProfile.ProfileUUID)
	require.NoError(t, err)
	require.Equal(t, fleet.PayloadScopeSystem, storedScoped.Scope)
	require.Equal(t, systemMC, []byte(storedScoped.Mobileconfig), "a rejected scope change must leave the stored content untouched")

	// an omitted PayloadScope means System, matching the create path -- editing
	// a System profile with content that has no explicit PayloadScope key is
	// not a scope change
	_, err = ds.UpdateMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		ProfileUUID:  scopedProfile.ProfileUUID,
		Identifier:   scopedProfile.Identifier,
		Name:         scopedProfile.Name,
		TeamID:       scopedProfile.TeamID,
		Mobileconfig: mobileconfig.Mobileconfig([]byte("NoExplicitScopeBytes")),
	}, nil)
	require.NoError(t, err)

	// renaming via a content edit must respect the same cross-platform name
	// uniqueness the create path enforces via its NOT EXISTS guards -- an
	// Apple rename that collides with a Windows/Android/DDM profile name in
	// the same team is rejected, in a different team it is allowed
	winProfile, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "Taken By Windows",
		SyncML: []byte("<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Test/CrossPlatform</LocURI></Target></Item></Replace>"),
	}, nil)
	require.NoError(t, err)
	_, err = ds.UpdateMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		ProfileUUID:  varProfile.ProfileUUID,
		Identifier:   varProfile.Identifier,
		Name:         winProfile.Name,
		TeamID:       varProfile.TeamID,
		Mobileconfig: mobileconfig.Mobileconfig([]byte("CrossPlatformRenameBytes")),
	}, nil)
	crossPlatformErr := &existsError{ResourceType: "MDMAppleConfigProfile.PayloadDisplayName", Identifier: winProfile.Name, TeamID: varProfile.TeamID}
	require.ErrorContains(t, err, crossPlatformErr.Error())

	otherPlatformTeamID := uint(99)
	_, err = ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "Taken By Windows Elsewhere",
		TeamID: &otherPlatformTeamID,
		SyncML: []byte("<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Test/CrossPlatformOtherTeam</LocURI></Target></Item></Replace>"),
	}, nil)
	require.NoError(t, err)
	renamedCrossPlatform, err := ds.UpdateMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		ProfileUUID:  varProfile.ProfileUUID,
		Identifier:   varProfile.Identifier,
		Name:         "Taken By Windows Elsewhere",
		TeamID:       varProfile.TeamID,
		Mobileconfig: mobileconfig.Mobileconfig([]byte("CrossPlatformRenameBytes")),
	}, nil)
	require.NoError(t, err)
	require.Equal(t, "Taken By Windows Elsewhere", renamedCrossPlatform.Name)

	// uploaded_at is preserved on a no-op edit (identical content and name)
	// and bumped when either changes, matching the batch upsert's convention
	uploadedAtProfile, err := ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		Name:         "Uploaded At Profile",
		Identifier:   "com.fleetdm.uploaded-at",
		Mobileconfig: mobileconfig.Mobileconfig([]byte("UploadedAtBytes")),
	}, nil)
	require.NoError(t, err)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE mdm_apple_configuration_profiles SET uploaded_at = '2020-01-01 00:00:00' WHERE profile_uuid = ?`, uploadedAtProfile.ProfileUUID)
		return err
	})

	noOp, err := ds.UpdateMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		ProfileUUID:  uploadedAtProfile.ProfileUUID,
		Identifier:   uploadedAtProfile.Identifier,
		Name:         uploadedAtProfile.Name,
		TeamID:       uploadedAtProfile.TeamID,
		Mobileconfig: mobileconfig.Mobileconfig([]byte("UploadedAtBytes")),
	}, nil)
	require.NoError(t, err)
	require.Equal(t, 2020, noOp.UploadedAt.Year(), "a no-op edit must not bump uploaded_at")

	renamedOnly, err := ds.UpdateMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		ProfileUUID:  uploadedAtProfile.ProfileUUID,
		Identifier:   uploadedAtProfile.Identifier,
		Name:         "Uploaded At Profile Renamed",
		TeamID:       uploadedAtProfile.TeamID,
		Mobileconfig: mobileconfig.Mobileconfig([]byte("UploadedAtBytes")),
	}, nil)
	require.NoError(t, err)
	require.Equal(t, 2020, renamedOnly.UploadedAt.Year(), "a rename isn't resent, so it must not bump uploaded_at")

	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE mdm_apple_configuration_profiles SET uploaded_at = '2020-01-01 00:00:00' WHERE profile_uuid = ?`, uploadedAtProfile.ProfileUUID)
		return err
	})
	contentChangedProf, err := ds.UpdateMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		ProfileUUID:  uploadedAtProfile.ProfileUUID,
		Identifier:   uploadedAtProfile.Identifier,
		Name:         "Uploaded At Profile Renamed",
		TeamID:       uploadedAtProfile.TeamID,
		Mobileconfig: mobileconfig.Mobileconfig([]byte("UploadedAtBytes v2")),
	}, nil)
	require.NoError(t, err)
	require.Greater(t, contentChangedProf.UploadedAt.Year(), 2020, "a content change must bump uploaded_at")

	// the description isn't part of the checksum, so changing it alone must
	// not bump uploaded_at, while it is still written with a content change
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE mdm_apple_configuration_profiles SET uploaded_at = '2020-01-01 00:00:00' WHERE profile_uuid = ?`, uploadedAtProfile.ProfileUUID)
		return err
	})
	// the repeat covers the skipped write when the description is unchanged
	for _, desc := range []string{"new description", "new description"} {
		_, err = ds.UpdateMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
			ProfileUUID: uploadedAtProfile.ProfileUUID,
			Identifier:  uploadedAtProfile.Identifier,
			TeamID:      uploadedAtProfile.TeamID,
			Description: desc,
		}, nil)
		require.NoError(t, err)
		storedCP, err = ds.GetMDMAppleConfigProfile(ctx, uploadedAtProfile.ProfileUUID)
		require.NoError(t, err)
		require.Equal(t, desc, storedCP.Description)
		require.Equal(t, 2020, storedCP.UploadedAt.Year(), "a description-only edit must not bump uploaded_at")
		require.Equal(t, contentChangedProf.Checksum, storedCP.Checksum)
	}

	_, err = ds.UpdateMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		ProfileUUID:  uploadedAtProfile.ProfileUUID,
		Identifier:   uploadedAtProfile.Identifier,
		Name:         "Uploaded At Profile Renamed",
		TeamID:       uploadedAtProfile.TeamID,
		Description:  "description with content",
		Mobileconfig: mobileconfig.Mobileconfig([]byte("UploadedAtBytes v3")),
	}, nil)
	require.NoError(t, err)
	storedCP, err = ds.GetMDMAppleConfigProfile(ctx, uploadedAtProfile.ProfileUUID)
	require.NoError(t, err)
	require.Equal(t, "description with content", storedCP.Description)
	require.Greater(t, storedCP.UploadedAt.Year(), 2020)
}

func testVerifyAppleConfigProfileScopesDoNotConflict(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Build a mobileconfig with an explicit PayloadScope key, so that the
	// "implicit scope change" detection (which compares the parsed XML scope to
	// the DB scope) can be exercised in both directions.
	mcWithScope := func(name, identifier, uuid string, scope fleet.PayloadScope) []byte {
		return fmt.Appendf(nil, `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadContent</key>
	<array/>
	<key>PayloadDisplayName</key>
	<string>%s</string>
	<key>PayloadIdentifier</key>
	<string>%s</string>
	<key>PayloadType</key>
	<string>Configuration</string>
	<key>PayloadUUID</key>
	<string>%s</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
	<key>PayloadScope</key>
	<string>%s</string>
</dict>
</plist>
`, name, identifier, uuid, scope)
	}

	t.Run("empty input returns nil", func(t *testing.T) {
		require.NoError(t, ds.VerifyAppleConfigProfileScopesDoNotConflict(ctx, nil))
		require.NoError(t, ds.VerifyAppleConfigProfileScopesDoNotConflict(ctx, []*fleet.MDMAppleConfigProfile{}))
	})

	t.Run("no existing profile with matching identifier returns nil", func(t *testing.T) {
		cp := &fleet.MDMAppleConfigProfile{
			Name:         "no-match",
			Identifier:   "id-no-match",
			Mobileconfig: configProfileBytesForTest("no-match", "id-no-match", "u-no-match"),
			Scope:        fleet.PayloadScopeSystem,
		}
		require.NoError(t, ds.VerifyAppleConfigProfileScopesDoNotConflict(ctx, []*fleet.MDMAppleConfigProfile{cp}))
	})

	t.Run("same identifier same scope across teams returns nil", func(t *testing.T) {
		existing := fleet.MDMAppleConfigProfile{
			Name:         "same-scope",
			Identifier:   "id-same-scope",
			TeamID:       new(uint(1)),
			Mobileconfig: configProfileBytesForTest("same-scope", "id-same-scope", "u-same-scope"),
			Scope:        fleet.PayloadScopeSystem,
		}
		_, err := ds.NewMDMAppleConfigProfile(ctx, existing, nil)
		require.NoError(t, err)

		// Incoming profile for a different team with the same scope: no conflict.
		incoming := existing
		incoming.TeamID = new(uint(2))
		require.NoError(t, ds.VerifyAppleConfigProfileScopesDoNotConflict(ctx, []*fleet.MDMAppleConfigProfile{&incoming}))
	})

	t.Run("edit within same team with same scope returns nil", func(t *testing.T) {
		existing := fleet.MDMAppleConfigProfile{
			Name:         "edit-same-scope",
			Identifier:   "id-edit-same-scope",
			Mobileconfig: configProfileBytesForTest("edit-same-scope", "id-edit-same-scope", "u-edit-same-scope"),
			Scope:        fleet.PayloadScopeSystem,
		}
		_, err := ds.NewMDMAppleConfigProfile(ctx, existing, nil)
		require.NoError(t, err)

		// Re-submitting the same profile (no-team -> no-team) with the same scope is not a conflict.
		incoming := existing
		require.NoError(t, ds.VerifyAppleConfigProfileScopesDoNotConflict(ctx, []*fleet.MDMAppleConfigProfile{&incoming}))
	})

	t.Run("add conflict: same identifier different team different scope", func(t *testing.T) {
		existing := fleet.MDMAppleConfigProfile{
			Name:         "add-conflict",
			Identifier:   "id-add-conflict",
			TeamID:       new(uint(10)),
			Mobileconfig: configProfileBytesForTest("add-conflict", "id-add-conflict", "u-add-conflict"),
			Scope:        fleet.PayloadScopeSystem,
		}
		_, err := ds.NewMDMAppleConfigProfile(ctx, existing, nil)
		require.NoError(t, err)

		// Adding the same identifier under a different team with a different scope is a conflict.
		incoming := &fleet.MDMAppleConfigProfile{
			Name:         "add-conflict",
			Identifier:   "id-add-conflict",
			TeamID:       new(uint(11)),
			Mobileconfig: configProfileBytesForTest("add-conflict", "id-add-conflict", "u-add-conflict-different"),
			Scope:        fleet.PayloadScopeUser,
		}
		err = ds.VerifyAppleConfigProfileScopesDoNotConflict(ctx, []*fleet.MDMAppleConfigProfile{incoming})
		require.Error(t, err)
		var bre *fleet.BadRequestError
		require.ErrorAs(t, err, &bre)
		require.Contains(t, bre.Message, `Couldn't add configuration profile`)
		require.Contains(t, bre.Message, `same "PayloadIdentifier" but a different "PayloadScope"`)
	})

	t.Run("edit conflict: same team scope change", func(t *testing.T) {
		// Existing profile has an explicit XML PayloadScope=System matching its DB scope,
		// so the conflict path should not be classified as an "implicit" scope change.
		existing := fleet.MDMAppleConfigProfile{
			Name:         "edit-conflict",
			Identifier:   "id-edit-conflict",
			TeamID:       new(uint(20)),
			Mobileconfig: mcWithScope("edit-conflict", "id-edit-conflict", "u-edit-conflict", fleet.PayloadScopeSystem),
			Scope:        fleet.PayloadScopeSystem,
		}
		_, err := ds.NewMDMAppleConfigProfile(ctx, existing, nil)
		require.NoError(t, err)

		// Same team, different scope, different mobileconfig contents (so the legacy-migration shortcut does not apply).
		incoming := &fleet.MDMAppleConfigProfile{
			Name:         "edit-conflict",
			Identifier:   "id-edit-conflict",
			TeamID:       new(uint(20)),
			Mobileconfig: mcWithScope("edit-conflict", "id-edit-conflict", "u-edit-conflict-new", fleet.PayloadScopeUser),
			Scope:        fleet.PayloadScopeUser,
		}
		err = ds.VerifyAppleConfigProfileScopesDoNotConflict(ctx, []*fleet.MDMAppleConfigProfile{incoming})
		require.Error(t, err)
		var bre *fleet.BadRequestError
		require.ErrorAs(t, err, &bre)
		require.Contains(t, bre.Message, `Couldn't edit configuration profile (id-edit-conflict)`)
		require.Contains(t, bre.Message, `the profile's "PayloadScope" has changed`)
	})

	t.Run("edit conflict: implicit scope change", func(t *testing.T) {
		// The existing profile's XML has no PayloadScope (parses as "System"), but its DB scope is User.
		// This simulates a profile uploaded before user-channel support was added and then migrated.
		existing := fleet.MDMAppleConfigProfile{
			Name:         "implicit-scope-change",
			Identifier:   "id-implicit-scope-change",
			TeamID:       new(uint(30)),
			Mobileconfig: configProfileBytesForTest("implicit-scope-change", "id-implicit-scope-change", "u-implicit"),
			Scope:        fleet.PayloadScopeUser,
		}
		_, err := ds.NewMDMAppleConfigProfile(ctx, existing, nil)
		require.NoError(t, err)

		// Incoming has a different scope and different content, so the legacy-migration shortcut does not apply.
		incoming := &fleet.MDMAppleConfigProfile{
			Name:         "implicit-scope-change",
			Identifier:   "id-implicit-scope-change",
			TeamID:       new(uint(30)),
			Mobileconfig: configProfileBytesForTest("implicit-scope-change", "id-implicit-scope-change", "u-implicit-different"),
			Scope:        fleet.PayloadScopeSystem,
		}
		err = ds.VerifyAppleConfigProfileScopesDoNotConflict(ctx, []*fleet.MDMAppleConfigProfile{incoming})
		require.Error(t, err)
		var bre *fleet.BadRequestError
		require.ErrorAs(t, err, &bre)
		require.Contains(t, bre.Message, `Couldn't edit configuration profile (id-implicit-scope-change)`)
		require.Contains(t, bre.Message, `previously delivered to some hosts on the device channel`)
	})

	t.Run("legacy migration: System existing with matching checksum coerces incoming User to System", func(t *testing.T) {
		mc := configProfileBytesForTest("legacy", "id-legacy", "u-legacy")
		existing := fleet.MDMAppleConfigProfile{
			Name:         "legacy",
			Identifier:   "id-legacy",
			Mobileconfig: mc,
			Scope:        fleet.PayloadScopeSystem,
		}
		_, err := ds.NewMDMAppleConfigProfile(ctx, existing, nil)
		require.NoError(t, err)

		// Incoming uses the exact same mobileconfig bytes but declares User scope; this is the
		// pre-user-channel compatibility case and must not error. The verifier coerces cp.Scope
		// back to System so the caller writes the same scope as the existing row.
		incoming := &fleet.MDMAppleConfigProfile{
			Name:         "legacy",
			Identifier:   "id-legacy",
			Mobileconfig: mc,
			Scope:        fleet.PayloadScopeUser,
		}
		require.NoError(t, ds.VerifyAppleConfigProfileScopesDoNotConflict(ctx, []*fleet.MDMAppleConfigProfile{incoming}))
		require.Equal(t, fleet.PayloadScopeSystem, incoming.Scope)
	})
}

func testListMDMAppleConfigProfiles(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	expectedTeam0 := []*fleet.MDMAppleConfigProfile{}
	expectedTeam1 := []*fleet.MDMAppleConfigProfile{}

	// add profile with team id zero (i.e. profile is not associated with any team)
	cp, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("name0", "identifier0", 0), nil)
	require.NoError(t, err)
	expectedTeam0 = append(expectedTeam0, cp)
	cps, err := ds.ListMDMAppleConfigProfiles(ctx, nil)
	require.NoError(t, err)
	require.Len(t, cps, 1)
	checkConfigProfileWithChecksum(t, *expectedTeam0[0], *cps[0])

	// add fleet-managed profiles for the team and globally
	for idf := range mobileconfig.FleetPayloadIdentifiers() {
		_, err = ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("name_"+idf, idf, 1), nil)
		require.NoError(t, err)
		_, err = ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("name_"+idf, idf, 0), nil)
		require.NoError(t, err)
	}

	// add profile with team id 1
	cp, err = ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("name1", "identifier1", 1), nil)
	require.NoError(t, err)
	expectedTeam1 = append(expectedTeam1, cp)
	// list profiles for team id 1
	cps, err = ds.ListMDMAppleConfigProfiles(ctx, new(uint(1)))
	require.NoError(t, err)
	require.Len(t, cps, 1)
	checkConfigProfileWithChecksum(t, *expectedTeam1[0], *cps[0])

	// add another profile with team id 1
	cp, err = ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("another_name1", "another_identifier1", 1), nil)
	require.NoError(t, err)
	expectedTeam1 = append(expectedTeam1, cp)
	// list profiles for team id 1
	cps, err = ds.ListMDMAppleConfigProfiles(ctx, new(uint(1)))
	require.NoError(t, err)
	require.Len(t, cps, 2)
	for _, cp := range cps {
		switch cp.Name {
		case "name1":
			checkConfigProfileWithChecksum(t, *expectedTeam1[0], *cp)
		case "another_name1":
			checkConfigProfileWithChecksum(t, *expectedTeam1[1], *cp)
		default:
			t.FailNow()
		}
	}

	// try to list profiles for non-existent team id
	cps, err = ds.ListMDMAppleConfigProfiles(ctx, new(uint(42)))
	require.NoError(t, err)
	require.Empty(t, cps)
}

func testBulkUpsertMDMAppleHostProfilesRemoveIgnoreError(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	profUUID := "a" + uuid.NewString()[:8]
	put := func(op fleet.MDMOperationType, status *fleet.MDMDeliveryStatus, ignoreErr bool) {
		require.NoError(t, ds.BulkUpsertMDMAppleHostProfiles(ctx, []*fleet.MDMAppleBulkUpsertHostProfilePayload{{
			ProfileUUID: profUUID, ProfileIdentifier: "com.example.p", ProfileName: "P",
			HostUUID: "host-1", Status: status, OperationType: op, CommandUUID: uuid.NewString(),
			Checksum: []byte("csum"), Scope: fleet.PayloadScopeSystem, IgnoreError: ignoreErr,
		}}))
	}
	ignoreError := func() bool {
		var v bool
		require.NoError(t, sqlx.GetContext(ctx, ds.writer(ctx), &v,
			`SELECT ignore_error FROM host_mdm_apple_profiles WHERE host_uuid = 'host-1' AND profile_uuid = ?`, profUUID))
		return v
	}

	// install -> remove converts the row in place and must be able to raise the flag
	put(fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryPending, false)
	require.False(t, ignoreError())
	put(fleet.MDMOperationTypeRemove, &fleet.MDMDeliveryPending, true)
	require.True(t, ignoreError())

	// a later remove upsert must not lower it
	put(fleet.MDMOperationTypeRemove, &fleet.MDMDeliveryPending, false)
	require.True(t, ignoreError())

	// a fresh install resets it
	put(fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryPending, false)
	require.False(t, ignoreError())
}

func testDeleteMDMAppleConfigProfile(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	initialCP := storeDummyConfigProfilesForTest(t, ds, 1)[0]
	err := ds.DeleteMDMAppleConfigProfile(ctx, initialCP.ProfileUUID)
	require.NoError(t, err)
	_, err = ds.GetMDMAppleConfigProfile(ctx, initialCP.ProfileUUID)
	require.ErrorIs(t, err, sql.ErrNoRows)

	err = ds.DeleteMDMAppleConfigProfile(ctx, initialCP.ProfileUUID)
	require.ErrorIs(t, err, sql.ErrNoRows)

	// delete by name via a non-existing name is not an error
	err = ds.DeleteMDMAppleDeclarationByName(ctx, nil, "test")
	require.NoError(t, err)

	testDecl := declForTest("D1", "D1", "{}")
	dbDecl, err := ds.NewMDMAppleDeclaration(ctx, testDecl, nil)
	require.NoError(t, err)

	// delete for a non-existing team does nothing
	err = ds.DeleteMDMAppleDeclarationByName(ctx, new(uint(1)), dbDecl.Name)
	require.NoError(t, err)
	// ddm still exists
	_, err = ds.GetMDMAppleDeclaration(ctx, dbDecl.DeclarationUUID)
	require.NoError(t, err)

	// properly delete
	err = ds.DeleteMDMAppleDeclarationByName(ctx, nil, dbDecl.Name)
	require.NoError(t, err)
	_, err = ds.GetMDMAppleDeclaration(ctx, dbDecl.DeclarationUUID)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func testDeleteMDMAppleConfigProfileWithPendingInstalls(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	var hosts []*fleet.Host
	var userEnrollmentIDs []string
	var deviceProfiles []*fleet.MDMAppleConfigProfile
	var userProfiles []*fleet.MDMAppleConfigProfile
	numHosts := 2
	profiles := storeDummyConfigProfilesForTest(t, ds, numHosts*2)
	for i := range 2 {
		h := test.NewHost(t, ds, fmt.Sprintf("foo.local.%d", i), "1.1.1.1",
			fmt.Sprintf("%d", i), fmt.Sprintf("%d", i), time.Now())
		hosts = append(hosts, h)
		nanoEnroll(t, ds, h, true)
		userEnrollment, err := ds.GetNanoMDMUserEnrollment(ctx, h.UUID)
		require.NoError(t, err)
		require.NotNil(t, userEnrollment)
		require.Equal(t, h.UUID, userEnrollment.DeviceID)
		userEnrollmentIDs = append(userEnrollmentIDs, userEnrollment.ID)

		deviceProfiles = append(deviceProfiles, profiles[i*2])
		userProfiles = append(userProfiles, profiles[(i*2)+1])
	}

	ids, err := ds.GetEnrollmentIDsWithPendingMDMAppleCommands(ctx)
	require.NoError(t, err)
	require.Empty(t, ids)
	require.NotNil(t, deviceProfiles)
	require.NotNil(t, userProfiles)
	require.NotEmpty(t, hosts)
	require.NotEmpty(t, userEnrollmentIDs)

	commander, _ := createMDMAppleCommanderAndStorage(t, ds)

	for i := range numHosts {
		// insert a device channel profile install and user channel profile install for each host
		uuid1 := uuid.New().String()
		rawCmd1 := createRawAppleCmd("InstallProfile", uuid1)
		err = commander.EnqueueCommand(ctx, []string{hosts[i].UUID}, rawCmd1)
		require.NoError(t, err)

		uuid2 := uuid.New().String()
		rawCmd2 := createRawAppleCmd("InstallProfile", uuid2)
		err = commander.EnqueueCommand(ctx, []string{userEnrollmentIDs[i]}, rawCmd2)
		require.NoError(t, err)

		err = ds.BulkUpsertMDMAppleHostProfiles(
			ctx, []*fleet.MDMAppleBulkUpsertHostProfilePayload{
				{
					ProfileUUID:       deviceProfiles[i].ProfileUUID,
					ProfileIdentifier: deviceProfiles[i].Identifier,
					ProfileName:       deviceProfiles[i].Name,
					HostUUID:          hosts[i].UUID,
					Status:            &fleet.MDMDeliveryPending,
					OperationType:     fleet.MDMOperationTypeInstall,
					CommandUUID:       uuid1,
					Checksum:          []byte("csum"),
					Scope:             fleet.PayloadScopeSystem,
				},
				{
					ProfileUUID:       userProfiles[i].ProfileUUID,
					ProfileIdentifier: userProfiles[i].Identifier,
					ProfileName:       userProfiles[i].Name,
					HostUUID:          hosts[i].UUID,
					Status:            &fleet.MDMDeliveryPending,
					OperationType:     fleet.MDMOperationTypeInstall,
					CommandUUID:       uuid2,
					Checksum:          []byte("csum-user"),
					Scope:             fleet.PayloadScopeUser,
				},
			},
		)
		require.NoError(t, err)
	}

	ids, err = ds.GetEnrollmentIDsWithPendingMDMAppleCommands(ctx)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{hosts[0].UUID, hosts[1].UUID, userEnrollmentIDs[0], userEnrollmentIDs[1]}, ids)

	err = ds.DeleteMDMAppleConfigProfile(ctx, deviceProfiles[0].ProfileUUID)
	require.NoError(t, err)
	_, err = ds.GetMDMAppleConfigProfile(ctx, deviceProfiles[0].ProfileUUID)
	require.ErrorIs(t, err, sql.ErrNoRows)

	// Device ID for host 0 should be no longer in the list
	ids, err = ds.GetEnrollmentIDsWithPendingMDMAppleCommands(ctx)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{hosts[1].UUID, userEnrollmentIDs[0], userEnrollmentIDs[1]}, ids)

	err = ds.DeleteMDMAppleConfigProfile(ctx, userProfiles[0].ProfileUUID)
	require.NoError(t, err)
	_, err = ds.GetMDMAppleConfigProfile(ctx, userProfiles[0].ProfileUUID)
	require.ErrorIs(t, err, sql.ErrNoRows)

	// User enrollment ID for host 0 should be no longer in the list
	ids, err = ds.GetEnrollmentIDsWithPendingMDMAppleCommands(ctx)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{hosts[1].UUID, userEnrollmentIDs[1]}, ids)
}

func testDeleteMDMAppleConfigProfileCleansUpOptIns(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	initialCP := storeDummyConfigProfilesForTest(t, ds, 1)[0]

	// Simulate an opt-in for the profile
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, "INSERT INTO host_mdm_profile_opt_ins (profile_uuid, host_uuid) VALUES (?, ?), (?, ?)", initialCP.ProfileUUID, "dummy-host-uuid", uuid.NewString(), "dummy-host-uuid")
		return err
	})

	err := ds.DeleteMDMAppleConfigProfile(ctx, initialCP.ProfileUUID)
	require.NoError(t, err)

	// The opt-in should also be deleted
	var count int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &count, "SELECT COUNT(*) FROM host_mdm_profile_opt_ins")
	})
	require.Equal(t, 1, count, "it should only touch the profile uuid linked row")
}

func testDeleteMDMAppleConfigProfileByTeamAndIdentifier(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	initialCP := storeDummyConfigProfilesForTest(t, ds, 1)[0]

	err := ds.DeleteMDMAppleConfigProfileByTeamAndIdentifier(ctx, initialCP.TeamID, initialCP.Identifier)
	require.NoError(t, err)

	_, err = ds.GetMDMAppleConfigProfile(ctx, initialCP.ProfileUUID)
	require.ErrorIs(t, err, sql.ErrNoRows)

	err = ds.DeleteMDMAppleConfigProfileByTeamAndIdentifier(ctx, initialCP.TeamID, initialCP.Identifier)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func checkConfigProfile(t *testing.T, expected, actual fleet.MDMAppleConfigProfile) {
	require.Equal(t, expected.Name, actual.Name)
	require.Equal(t, expected.Identifier, actual.Identifier)
	require.Equal(t, expected.Mobileconfig, actual.Mobileconfig)
	if !expected.UploadedAt.IsZero() {
		require.True(t, expected.UploadedAt.Equal(actual.UploadedAt))
	}
}

func checkConfigProfileWithChecksum(t *testing.T, expected, actual fleet.MDMAppleConfigProfile) {
	checkConfigProfile(t, expected, actual)
	require.ElementsMatch(t, md5.Sum(expected.Mobileconfig), actual.Checksum) // nolint:gosec // used only to hash for efficient comparisons
}

func testHostDetailsMDMProfiles(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	p0, err := ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{Name: "Name0", Identifier: "Identifier0", Mobileconfig: []byte("profile0-bytes"), Scope: fleet.PayloadScopeSystem}, nil)
	require.NoError(t, err)

	p1, err := ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{Name: "Name1", Identifier: "Identifier1", Mobileconfig: []byte("profile1-bytes"), Scope: fleet.PayloadScopeSystem}, nil)
	require.NoError(t, err)

	p2, err := ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{Name: "Name2", Identifier: "Identifier2", Mobileconfig: []byte("profile2-bytes"), Scope: fleet.PayloadScopeSystem}, nil)
	require.NoError(t, err)

	p3, err := ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{Name: "Name3", Identifier: "Identifier3", Mobileconfig: []byte("profile3-bytes"), Scope: fleet.PayloadScopeUser}, nil)
	require.NoError(t, err)

	profiles, err := ds.ListMDMAppleConfigProfiles(ctx, new(uint(0)))
	require.NoError(t, err)
	require.Len(t, profiles, 4)

	h0, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   new("host0-osquery-id"),
		NodeKey:         new("host0-node-key"),
		UUID:            "host0-test-mdm-profiles",
		Hostname:        "hostname0",
	})
	require.NoError(t, err)

	nanoEnroll(t, ds, h0, true)

	gotHost, err := ds.Host(ctx, h0.ID)
	require.NoError(t, err)
	require.Nil(t, gotHost.MDM.Profiles)
	gotProfs, err := ds.GetHostMDMAppleProfiles(ctx, h0.UUID)
	require.NoError(t, err)
	require.Nil(t, gotProfs)

	h1, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   new("host1-osquery-id"),
		NodeKey:         new("host1-node-key"),
		UUID:            "host1-test-mdm-profiles",
		Hostname:        "hostname1",
	})
	require.NoError(t, err)

	nanoEnroll(t, ds, h1, false)

	gotHost, err = ds.Host(ctx, h1.ID)
	require.NoError(t, err)
	require.Nil(t, gotHost.MDM.Profiles)
	gotProfs, err = ds.GetHostMDMAppleProfiles(ctx, h1.UUID)
	require.NoError(t, err)
	require.Nil(t, gotProfs)

	expectedProfiles0 := map[string]fleet.HostMDMAppleProfile{
		p0.ProfileUUID: {HostUUID: h0.UUID, Name: p0.Name, ProfileUUID: p0.ProfileUUID, CommandUUID: "cmd0-uuid", Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, Detail: "", Scope: fleet.PayloadScopeSystem},
		p1.ProfileUUID: {HostUUID: h0.UUID, Name: p1.Name, ProfileUUID: p1.ProfileUUID, CommandUUID: "cmd1-uuid", Status: &fleet.MDMDeliveryVerifying, OperationType: fleet.MDMOperationTypeInstall, Detail: "", Scope: fleet.PayloadScopeSystem},
		p2.ProfileUUID: {HostUUID: h0.UUID, Name: p2.Name, ProfileUUID: p2.ProfileUUID, CommandUUID: "cmd2-uuid", Status: &fleet.MDMDeliveryFailed, OperationType: fleet.MDMOperationTypeRemove, Detail: "Error removing profile", Scope: fleet.PayloadScopeSystem},
		p3.ProfileUUID: {HostUUID: h0.UUID, Name: p3.Name, ProfileUUID: p3.ProfileUUID, CommandUUID: "cmd3-uuid", Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, Detail: "", Scope: fleet.PayloadScopeUser, ManagedLocalAccount: nanoenroll_username},
	}

	expectedProfiles1 := map[string]fleet.HostMDMAppleProfile{
		p0.ProfileUUID: {HostUUID: h1.UUID, Name: p0.Name, ProfileUUID: p0.ProfileUUID, CommandUUID: "cmd0-uuid", Status: &fleet.MDMDeliveryFailed, OperationType: fleet.MDMOperationTypeInstall, Detail: "Error installing profile", Scope: fleet.PayloadScopeSystem},
		p1.ProfileUUID: {HostUUID: h1.UUID, Name: p1.Name, ProfileUUID: p1.ProfileUUID, CommandUUID: "cmd1-uuid", Status: &fleet.MDMDeliveryVerifying, OperationType: fleet.MDMOperationTypeInstall, Detail: "", Scope: fleet.PayloadScopeSystem},
		p2.ProfileUUID: {HostUUID: h1.UUID, Name: p2.Name, ProfileUUID: p2.ProfileUUID, CommandUUID: "cmd2-uuid", Status: &fleet.MDMDeliveryFailed, OperationType: fleet.MDMOperationTypeRemove, Detail: "Error removing profile", Scope: fleet.PayloadScopeSystem},
		p3.ProfileUUID: {HostUUID: h1.UUID, Name: p3.Name, ProfileUUID: p3.ProfileUUID, CommandUUID: "cmd3-uuid", Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall, Detail: "", Scope: fleet.PayloadScopeUser},
	}

	// Add profile_identifier and checksum for each profile
	var args []any
	i := 0
	for _, p := range expectedProfiles0 {
		args = append(
			args, p.HostUUID, p.ProfileUUID, p.CommandUUID, *p.Status, p.OperationType, p.Detail, p.Name,
			"com.test.profile."+p.ProfileUUID, // profile_identifier
			test.MakeTestChecksum(byte(i)),    // checksum (16 bytes)
			p.Scope,
		)
		i++
	}
	for _, p := range expectedProfiles1 {
		args = append(
			args, p.HostUUID, p.ProfileUUID, p.CommandUUID, *p.Status, p.OperationType, p.Detail, p.Name,
			"com.test.profile."+p.ProfileUUID, // profile_identifier
			test.MakeTestChecksum(byte(i)),    // checksum (16 bytes)
			p.Scope,
		)
		i++
	}

	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(
			ctx, `
	INSERT INTO host_mdm_apple_profiles (
		host_uuid, profile_uuid, command_uuid, status, operation_type, detail, profile_name, profile_identifier, checksum, scope)
	VALUES (?,?,?,?,?,?,?,?,?,?),(?,?,?,?,?,?,?,?,?,?),(?,?,?,?,?,?,?,?,?,?),(?,?,?,?,?,?,?,?,?,?),(?,?,?,?,?,?,?,?,?,?),(?,?,?,?,?,?,?,?,?,?),(?,?,?,?,?,?,?,?,?,?),(?,?,?,?,?,?,?,?,?,?)
		`, args...,
		)
		if err != nil {
			return err
		}
		return nil
	})

	gotHost, err = ds.Host(ctx, h0.ID)
	require.NoError(t, err)
	require.Nil(t, gotHost.MDM.Profiles) // ds.Host never returns MDM profiles

	gotProfs, err = ds.GetHostMDMAppleProfiles(ctx, h0.UUID)
	require.NoError(t, err)
	require.Len(t, gotProfs, 4)
	for _, gp := range gotProfs {
		ep, ok := expectedProfiles0[gp.ProfileUUID]
		require.True(t, ok)
		require.Equal(t, ep.Name, gp.Name)
		require.Equal(t, *ep.Status, *gp.Status)
		require.Equal(t, ep.OperationType, gp.OperationType)
		require.Equal(t, ep.Detail, gp.Detail)
		require.Equal(t, ep.Scope, gp.Scope)
		require.Equal(t, ep.ManagedLocalAccount, gp.ManagedLocalAccount)
	}

	gotHost, err = ds.Host(ctx, h1.ID)
	require.NoError(t, err)
	require.Nil(t, gotHost.MDM.Profiles) // ds.Host never returns MDM profiles

	gotProfs, err = ds.GetHostMDMAppleProfiles(ctx, h1.UUID)
	require.NoError(t, err)
	require.Len(t, gotProfs, 4)
	for _, gp := range gotProfs {
		ep, ok := expectedProfiles1[gp.ProfileUUID]
		require.True(t, ok)
		require.Equal(t, ep.Name, gp.Name)
		require.Equal(t, *ep.Status, *gp.Status)
		require.Equal(t, ep.OperationType, gp.OperationType)
		require.Equal(t, ep.Detail, gp.Detail)
		require.Equal(t, ep.Scope, gp.Scope)
		require.Equal(t, ep.ManagedLocalAccount, gp.ManagedLocalAccount)
	}

	// mark h1's install+failed profile as install+pending
	h1InstallFailed := expectedProfiles1[p0.ProfileUUID]
	err = ds.UpdateOrDeleteHostMDMAppleProfile(ctx, &fleet.HostMDMAppleProfile{
		HostUUID:      h1InstallFailed.HostUUID,
		CommandUUID:   h1InstallFailed.CommandUUID,
		ProfileUUID:   h1InstallFailed.ProfileUUID,
		Name:          h1InstallFailed.Name,
		Status:        &fleet.MDMDeliveryPending,
		OperationType: fleet.MDMOperationTypeInstall,
		Detail:        "",
	})
	require.NoError(t, err)

	// mark h1's remove+failed profile as remove+verifying, deletes the host profile row
	h1RemoveFailed := expectedProfiles1[p2.ProfileUUID]
	err = ds.UpdateOrDeleteHostMDMAppleProfile(ctx, &fleet.HostMDMAppleProfile{
		HostUUID:      h1RemoveFailed.HostUUID,
		CommandUUID:   h1RemoveFailed.CommandUUID,
		ProfileUUID:   h1RemoveFailed.ProfileUUID,
		Name:          h1RemoveFailed.Name,
		Status:        &fleet.MDMDeliveryVerifying,
		OperationType: fleet.MDMOperationTypeRemove,
		Detail:        "",
	})
	require.NoError(t, err)

	// The pending profile will be NOT be cleaned up because it was updated too recently.
	err = ds.CleanupHostMDMAppleProfiles(ctx)
	require.NoError(t, err)

	gotProfs, err = ds.GetHostMDMAppleProfiles(ctx, h1.UUID)
	require.NoError(t, err)
	require.Len(t, gotProfs, 3) // remove+verifying is not there anymore

	h1InstallPending := h1InstallFailed
	h1InstallPending.Status = &fleet.MDMDeliveryPending
	h1InstallPending.Detail = ""
	expectedProfiles1[p0.ProfileUUID] = h1InstallPending
	delete(expectedProfiles1, p2.ProfileUUID)
	for _, gp := range gotProfs {
		ep, ok := expectedProfiles1[gp.ProfileUUID]
		require.True(t, ok)
		require.Equal(t, ep.Name, gp.Name)
		require.Equal(t, *ep.Status, *gp.Status)
		require.Equal(t, ep.OperationType, gp.OperationType)
		require.Equal(t, ep.Detail, gp.Detail)
		require.Equal(t, ep.Scope, gp.Scope)
		require.Equal(t, ep.ManagedLocalAccount, gp.ManagedLocalAccount)
	}

	// Update the timestamps of the profiles
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE host_mdm_apple_profiles SET updated_at = updated_at - INTERVAL 2 HOUR`)
		return err
	})

	// The pending profile will be cleaned up because we did not populate the corresponding nano table in this test.
	err = ds.CleanupHostMDMAppleProfiles(ctx)
	require.NoError(t, err)
	gotProfs, err = ds.GetHostMDMAppleProfiles(ctx, h1.UUID)
	require.NoError(t, err)
	require.Len(t, gotProfs, 1)
	assert.Equal(t, &fleet.MDMDeliveryVerifying, gotProfs[0].Status)
}

func testBatchSetMDMAppleProfiles(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	applyAndExpect := func(newSet []*fleet.MDMAppleConfigProfile, tmID *uint, want []*fleet.MDMAppleConfigProfile) map[string]string {
		_, err := ds.BatchSetMDMProfiles(ctx, tmID, newSet, nil, nil, nil, nil)
		require.NoError(t, err)
		return expectAppleProfiles(t, ds, tmID, want)
	}
	getProfileByTeamAndIdentifier := func(tmID *uint, identifier string) *fleet.MDMAppleConfigProfile {
		var prof fleet.MDMAppleConfigProfile
		var teamID uint
		if tmID != nil {
			teamID = *tmID
		}
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &prof,
				`SELECT * FROM mdm_apple_configuration_profiles WHERE team_id = ? AND identifier = ?`,
				teamID, identifier)
		})
		return &prof
	}

	withTeamID := func(p *fleet.MDMAppleConfigProfile, tmID uint) *fleet.MDMAppleConfigProfile {
		p.TeamID = &tmID
		return p
	}
	withUploadedAt := func(p *fleet.MDMAppleConfigProfile, ua time.Time) *fleet.MDMAppleConfigProfile {
		p.UploadedAt = ua
		return p
	}

	// apply empty set for no-team
	applyAndExpect(nil, nil, nil)

	// apply single profile set for tm1
	mTm1 := applyAndExpect([]*fleet.MDMAppleConfigProfile{
		configProfileForTest(t, "N1", "I1", "a"),
	}, new(uint(1)), []*fleet.MDMAppleConfigProfile{
		withTeamID(configProfileForTest(t, "N1", "I1", "a"), 1),
	})
	profTm1I1 := getProfileByTeamAndIdentifier(new(uint(1)), "I1")

	// apply single profile set for no-team
	mNoTm := applyAndExpect([]*fleet.MDMAppleConfigProfile{
		configProfileForTest(t, "N1", "I1", "b"),
	}, nil, []*fleet.MDMAppleConfigProfile{
		configProfileForTest(t, "N1", "I1", "b"),
	})
	profNoTmI1 := getProfileByTeamAndIdentifier(nil, "I1")

	// wait a second to ensure timestamps in the DB change
	time.Sleep(time.Second)

	// apply new profile set for tm1
	mTm1b := applyAndExpect([]*fleet.MDMAppleConfigProfile{
		configProfileForTest(t, "N1", "I1", "a"), // unchanged
		configProfileForTest(t, "N2", "I2", "b"),
	}, new(uint(1)), []*fleet.MDMAppleConfigProfile{
		withUploadedAt(withTeamID(configProfileForTest(t, "N1", "I1", "a"), 1), profTm1I1.UploadedAt),
		withTeamID(configProfileForTest(t, "N2", "I2", "b"), 1),
	})
	// identifier for N1-I1 is unchanged
	require.Equal(t, mTm1["I1"], mTm1b["I1"])
	profTm1I2 := getProfileByTeamAndIdentifier(new(uint(1)), "I2")

	// apply edited (by name only) profile set for no-team
	mNoTmb := applyAndExpect([]*fleet.MDMAppleConfigProfile{
		configProfileForTest(t, "N2", "I1", "b"),
	}, nil, []*fleet.MDMAppleConfigProfile{
		configProfileForTest(t, "N2", "I1", "b"), // name change implies uploaded_at change
	})
	require.Equal(t, mNoTm["I1"], mNoTmb["I1"])

	profNoTmI1b := getProfileByTeamAndIdentifier(nil, "I1")
	require.False(t, profNoTmI1.UploadedAt.Equal(profNoTmI1b.UploadedAt))

	// wait a second to ensure timestamps in the DB change
	time.Sleep(time.Second)

	// apply edited profile (by content only), unchanged profile and new profile
	// for tm1
	mTm1c := applyAndExpect([]*fleet.MDMAppleConfigProfile{
		configProfileForTest(t, "N1", "I1", "z"), // content updated
		configProfileForTest(t, "N2", "I2", "b"), // unchanged
		configProfileForTest(t, "N3", "I3", "c"), // new
	}, new(uint(1)), []*fleet.MDMAppleConfigProfile{
		withTeamID(configProfileForTest(t, "N1", "I1", "z"), 1),
		withUploadedAt(withTeamID(configProfileForTest(t, "N2", "I2", "b"), 1), profTm1I2.UploadedAt),
		withTeamID(configProfileForTest(t, "N3", "I3", "c"), 1),
	})
	// identifier for N1-I1 is unchanged
	require.Equal(t, mTm1b["I1"], mTm1c["I1"])
	// identifier for N2-I2 is unchanged
	require.Equal(t, mTm1b["I2"], mTm1c["I2"])

	profTm1I1c := getProfileByTeamAndIdentifier(new(uint(1)), "I1")
	// uploaded-at was modified because the content changed
	require.False(t, profTm1I1.UploadedAt.Equal(profTm1I1c.UploadedAt))

	// apply only new profiles to no-team
	applyAndExpect([]*fleet.MDMAppleConfigProfile{
		configProfileForTest(t, "N4", "I4", "d"),
		configProfileForTest(t, "N5", "I5", "e"),
	}, nil, []*fleet.MDMAppleConfigProfile{
		configProfileForTest(t, "N4", "I4", "d"),
		configProfileForTest(t, "N5", "I5", "e"),
	})

	// clear profiles for tm1
	applyAndExpect(nil, new(uint(1)), nil)

	// simulate profiles being added by fleet
	fleetProfiles := []*fleet.MDMAppleConfigProfile{}
	expectFleetProfiles := []*fleet.MDMAppleConfigProfile{}
	for fp := range mobileconfig.FleetPayloadIdentifiers() {
		fleetProfiles = append(fleetProfiles, configProfileForTest(t, fp, fp, fp))
		expectFleetProfiles = append(expectFleetProfiles, withTeamID(configProfileForTest(t, fp, fp, fp), 1))
	}

	applyAndExpect(fleetProfiles, nil, fleetProfiles)
	applyAndExpect(fleetProfiles, new(uint(1)), expectFleetProfiles)

	// add no-team profiles
	applyAndExpect([]*fleet.MDMAppleConfigProfile{
		configProfileForTest(t, "N1", "I1", "b"),
	}, nil, append([]*fleet.MDMAppleConfigProfile{
		configProfileForTest(t, "N1", "I1", "b"),
	}, fleetProfiles...))

	// add team profiles
	applyAndExpect([]*fleet.MDMAppleConfigProfile{
		configProfileForTest(t, "N1", "I1", "a"),
		configProfileForTest(t, "N2", "I2", "b"),
	}, new(uint(1)), append([]*fleet.MDMAppleConfigProfile{
		withTeamID(configProfileForTest(t, "N1", "I1", "a"), 1),
		withTeamID(configProfileForTest(t, "N2", "I2", "b"), 1),
	}, expectFleetProfiles...))

	// cleaning profiles still leaves the profile managed by Fleet
	applyAndExpect(nil, nil, fleetProfiles)
	applyAndExpect(nil, new(uint(1)), expectFleetProfiles)
}

// Renames within one batch can take a name another profile in the batch is
// giving up. A swap failed in any order and a chain only in the right one.
func testBatchSetMDMAppleProfilesRenameChainAndSwap(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	// same contents under a new name, as a rename through GitOps sends
	named := func(identifier, name string) *fleet.MDMAppleConfigProfile {
		p := configProfileForTest(t, "Display "+identifier, identifier, identifier)
		p.Name = name
		return p
	}
	apply := func(names map[string]string) map[string]*fleet.MDMAppleConfigProfile {
		profs := make([]*fleet.MDMAppleConfigProfile, 0, len(names))
		for identifier, name := range names {
			profs = append(profs, named(identifier, name))
		}
		_, err := ds.BatchSetMDMProfiles(ctx, nil, profs, nil, nil, nil, nil)
		require.NoError(t, err)

		var got []*fleet.MDMAppleConfigProfile
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &got,
				`SELECT profile_uuid, identifier, name, uploaded_at FROM mdm_apple_configuration_profiles WHERE team_id = 0`)
		})
		byIdent := make(map[string]*fleet.MDMAppleConfigProfile, len(got))
		for _, p := range got {
			byIdent[p.Identifier] = p
		}
		require.Len(t, byIdent, len(names))
		for identifier, name := range names {
			require.Equal(t, name, byIdent[identifier].Name, identifier)
		}
		return byIdent
	}

	before := apply(map[string]string{"I1": "A", "I2": "B", "I3": "C", "I4": "D"})

	// a chain: each profile takes the name of the next one
	afterChain := apply(map[string]string{"I1": "B", "I2": "C", "I3": "D", "I4": "E"})
	// a cycle: three profiles trade names, which no order can do one at a
	// time; the fourth keeps its name
	afterCycle := apply(map[string]string{"I1": "C", "I2": "E", "I3": "D", "I4": "B"})

	// a profile may be named like the placeholder a renamed profile is moved
	// to; neither an incoming nor an existing one may be matched by it
	i2 := before["I2"]
	require.NotNil(t, i2)
	placeholder := "fleet-renaming-" + i2.ProfileUUID
	afterIncomingClash := apply(map[string]string{"I1": placeholder, "I2": "F", "I3": "D", "I4": "B"})
	afterExistingClash := apply(map[string]string{"I1": placeholder, "I2": "G", "I3": "D", "I4": "B"})

	for identifier, p := range before {
		for _, after := range []map[string]*fleet.MDMAppleConfigProfile{
			afterChain, afterCycle, afterIncomingClash, afterExistingClash,
		} {
			got := after[identifier]
			require.NotNil(t, got, identifier)
			// still the same profiles, and a rename alone isn't a new upload
			require.Equal(t, p.ProfileUUID, got.ProfileUUID, identifier)
			require.True(t, p.UploadedAt.Equal(got.UploadedAt), identifier)
		}
	}
}

// Regression test for https://github.com/fleetdm/fleet/issues/42637.
func testBatchSetMDMAppleProfilesClearsStaleBrokenLabels(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	labelX, err := ds.NewLabel(ctx, &fleet.Label{Name: "exclude-x-42637", Query: "select 1 from osquery_info;"})
	require.NoError(t, err)
	labelY, err := ds.NewLabel(ctx, &fleet.Label{Name: "include-any-y-42637", Query: "select 1 from osquery_info;"})
	require.NoError(t, err)

	// First gitops apply: profile with labels_exclude_any: [labelX].
	prof := configProfileForTest(t, "Repro42637", "com.fleetdm.repro.42637", "u1", labelX)
	_, err = ds.BatchSetMDMProfiles(ctx, nil, []*fleet.MDMAppleConfigProfile{prof}, nil, nil, nil, nil)
	require.NoError(t, err)

	var profileUUID string
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &profileUUID,
			`SELECT profile_uuid FROM mdm_apple_configuration_profiles WHERE identifier = ?`,
			prof.Identifier)
	})
	require.NotEmpty(t, profileUUID)

	type row struct {
		LabelID   *uint  `db:"label_id"`
		LabelName string `db:"label_name"`
		Exclude   bool   `db:"exclude"`
	}
	loadRows := func() []row {
		var rows []row
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &rows,
				`SELECT mcpl.label_id, COALESCE(l.name, '') AS label_name, mcpl.exclude FROM mdm_configuration_profile_labels mcpl
				LEFT JOIN labels l ON l.id = mcpl.label_id WHERE mcpl.apple_profile_uuid = ? ORDER BY mcpl.id`,
				profileUUID)
		})
		return rows
	}

	rows := loadRows()
	require.Len(t, rows, 1)
	require.NotNil(t, rows[0].LabelID)
	require.Equal(t, labelX.ID, *rows[0].LabelID)
	require.Equal(t, labelX.Name, rows[0].LabelName)
	require.True(t, rows[0].Exclude)

	// Simulate labelX being deleted.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`UPDATE mdm_configuration_profile_labels SET label_id = NULL WHERE apple_profile_uuid = ? AND label_id = ?`,
			profileUUID, labelX.ID)
		return err
	})
	rows = loadRows()
	require.Len(t, rows, 1)
	require.Nil(t, rows[0].LabelID, "row should be in broken (NULL label_id) state")

	prof = configProfileForTest(t, "Repro42637", "com.fleetdm.repro.42637", "u1", labelY)
	_, err = ds.BatchSetMDMProfiles(ctx, nil, []*fleet.MDMAppleConfigProfile{prof}, nil, nil, nil, nil)
	require.NoError(t, err)

	rows = loadRows()
	require.Len(t, rows, 1, "stale broken row was not cleared")
	require.NotNil(t, rows[0].LabelID)
	require.Equal(t, labelY.ID, *rows[0].LabelID)
	require.Equal(t, labelY.Name, rows[0].LabelName)
	require.False(t, rows[0].Exclude)
}

func teamConfigProfileForTest(t *testing.T, name, identifier, uuid string, teamID uint) *fleet.MDMAppleConfigProfile {
	prof := configProfileBytesForTest(name, identifier, uuid)
	cp, err := fleet.NewMDMAppleConfigProfile(configProfileBytesForTest(name, identifier, uuid), &teamID)
	require.NoError(t, err)
	sum := md5.Sum(prof) // nolint:gosec // used only to hash for efficient comparisons
	cp.Checksum = sum[:]
	return cp
}

func testGetMDMAppleProfilesContents(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	profiles := []*fleet.MDMAppleConfigProfile{
		configProfileForTest(t, "N1", "I1", "z"),
		configProfileForTest(t, "N2", "I2", "b"),
		configProfileForTest(t, "N3", "I3", "c"),
	}
	_, err := ds.BatchSetMDMProfiles(ctx, nil, profiles, nil, nil, nil, nil)
	require.NoError(t, err)

	profiles, err = ds.ListMDMAppleConfigProfiles(ctx, new(uint(0)))
	require.NoError(t, err)
	require.Len(t, profiles, 3)

	cases := []struct {
		uuids []string
		want  map[string]mobileconfig.Mobileconfig
	}{
		{[]string{}, nil},
		{nil, nil},
		{[]string{profiles[0].ProfileUUID}, map[string]mobileconfig.Mobileconfig{profiles[0].ProfileUUID: profiles[0].Mobileconfig}},
		{
			[]string{profiles[0].ProfileUUID, profiles[1].ProfileUUID, profiles[2].ProfileUUID},
			map[string]mobileconfig.Mobileconfig{
				profiles[0].ProfileUUID: profiles[0].Mobileconfig,
				profiles[1].ProfileUUID: profiles[1].Mobileconfig,
				profiles[2].ProfileUUID: profiles[2].Mobileconfig,
			},
		},
	}

	for _, c := range cases {
		out, err := ds.GetMDMAppleProfilesContents(ctx, c.uuids)
		require.NoError(t, err)
		require.Equal(t, c.want, out)
	}
}

func testDoNotIgnoreMDMClientError(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// create new record for remove pending
	require.NoError(t, ds.BulkUpsertMDMAppleHostProfiles(ctx, []*fleet.MDMAppleBulkUpsertHostProfilePayload{{
		ProfileUUID:       "a" + uuid.NewString(),
		ProfileIdentifier: "p1",
		ProfileName:       "name1",
		HostUUID:          "h1",
		CommandUUID:       "c1",
		OperationType:     fleet.MDMOperationTypeRemove,
		Status:            &fleet.MDMDeliveryPending,
		Checksum:          []byte("csum"),
		Scope:             fleet.PayloadScopeSystem,
	}}))
	cps, err := ds.GetHostMDMAppleProfiles(ctx, "h1")
	require.NoError(t, err)
	require.Len(t, cps, 1)
	require.Equal(t, "name1", cps[0].Name)
	require.Equal(t, fleet.MDMOperationTypeRemove, cps[0].OperationType)
	require.NotNil(t, cps[0].Status)
	require.Equal(t, fleet.MDMDeliveryPending, *cps[0].Status)

	// simulate remove failed with client error message
	require.NoError(t, ds.UpdateOrDeleteHostMDMAppleProfile(ctx, &fleet.HostMDMAppleProfile{
		CommandUUID:   "c1",
		HostUUID:      "h1",
		Status:        &fleet.MDMDeliveryFailed,
		Detail:        "MDMClientError (89): Profile with identifier 'p1' not found.",
		OperationType: fleet.MDMOperationTypeRemove,
	}))
	cps, err = ds.GetHostMDMAppleProfiles(ctx, "h1")
	require.NoError(t, err)
	require.Len(t, cps, 1) // we no longer ignore error code 89
	require.Equal(t, "name1", cps[0].Name)
	require.Equal(t, fleet.MDMOperationTypeRemove, cps[0].OperationType)
	require.NotNil(t, cps[0].Status)
	require.Equal(t, fleet.MDMDeliveryFailed, *cps[0].Status)
	require.Equal(t, "Failed to remove: MDMClientError (89): Profile with identifier 'p1' not found.", cps[0].Detail)

	// create another new record
	require.NoError(t, ds.BulkUpsertMDMAppleHostProfiles(ctx, []*fleet.MDMAppleBulkUpsertHostProfilePayload{{
		ProfileUUID:       "a" + uuid.NewString(),
		ProfileIdentifier: "p2",
		ProfileName:       "name2",
		HostUUID:          "h2",
		CommandUUID:       "c2",
		OperationType:     fleet.MDMOperationTypeRemove,
		Status:            &fleet.MDMDeliveryPending,
		Checksum:          []byte("csum"),
		Scope:             fleet.PayloadScopeSystem,
	}}))
	cps, err = ds.GetHostMDMAppleProfiles(ctx, "h2")
	require.NoError(t, err)
	require.Len(t, cps, 1)
	require.Equal(t, "name2", cps[0].Name)
	require.Equal(t, fleet.MDMOperationTypeRemove, cps[0].OperationType)
	require.NotNil(t, cps[0].Status)
	require.Equal(t, fleet.MDMDeliveryPending, *cps[0].Status)

	// simulate remove failed with another client error message that we don't want to ignore
	require.NoError(t, ds.UpdateOrDeleteHostMDMAppleProfile(ctx, &fleet.HostMDMAppleProfile{
		CommandUUID:   "c2",
		HostUUID:      "h2",
		Status:        &fleet.MDMDeliveryFailed,
		Detail:        "MDMClientError (96): Cannot replace profile 'p2' because it was not installed by the MDM server.",
		OperationType: fleet.MDMOperationTypeRemove,
	}))
	cps, err = ds.GetHostMDMAppleProfiles(ctx, "h2")
	require.NoError(t, err)
	require.Len(t, cps, 1)
	require.Equal(t, "name2", cps[0].Name)
	require.Equal(t, fleet.MDMOperationTypeRemove, cps[0].OperationType)
	require.NotNil(t, cps[0].Status)
	require.Equal(t, fleet.MDMDeliveryFailed, *cps[0].Status)
	require.Equal(t, "Failed to remove: MDMClientError (96): Cannot replace profile 'p2' because it was not installed by the MDM server.", cps[0].Detail)
}

func testBulkUpsertMDMAppleConfigProfile(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	mc := mobileconfig.Mobileconfig([]byte("TestConfigProfile"))
	globalCP := &fleet.MDMAppleConfigProfile{
		Name:         "DummyTestName",
		Identifier:   "DummyTestIdentifier",
		Mobileconfig: mc,
		TeamID:       nil,
		Scope:        fleet.PayloadScopeSystem,
	}
	teamCP := &fleet.MDMAppleConfigProfile{
		Name:         "DummyTestName",
		Identifier:   "DummyTestIdentifier",
		Mobileconfig: mc,
		TeamID:       new(uint(1)),
		Scope:        fleet.PayloadScopeSystem,
	}
	allProfiles := []*fleet.MDMAppleConfigProfile{globalCP, teamCP}

	checkProfiles := func(uploadedAtMatch bool) {
		for _, p := range allProfiles {
			profiles, err := ds.ListMDMAppleConfigProfiles(ctx, p.TeamID)
			require.NoError(t, err)
			require.Len(t, profiles, 1)

			wantProf := *p
			if !uploadedAtMatch {
				require.True(t, profiles[0].UploadedAt.After(wantProf.UploadedAt))
				wantProf.UploadedAt = time.Time{}
			}
			checkConfigProfile(t, wantProf, *profiles[0])
		}
	}

	err := ds.BulkUpsertMDMAppleConfigProfiles(ctx, allProfiles)
	require.NoError(t, err)

	reloadUploadedAt := func() {
		// reload to get the uploaded_at timestamps
		profiles, err := ds.ListMDMAppleConfigProfiles(ctx, nil)
		require.NoError(t, err)
		require.Len(t, profiles, 1)
		globalCP.UploadedAt = profiles[0].UploadedAt
		profiles, err = ds.ListMDMAppleConfigProfiles(ctx, new(uint(1)))
		require.NoError(t, err)
		require.Len(t, profiles, 1)
		teamCP.UploadedAt = profiles[0].UploadedAt
	}
	reloadUploadedAt()

	checkProfiles(true)

	time.Sleep(time.Second) // ensure DB timestamps change

	newMc := mobileconfig.Mobileconfig([]byte("TestUpdatedConfigProfile"))
	globalCP.Mobileconfig = newMc
	teamCP.Mobileconfig = newMc
	err = ds.BulkUpsertMDMAppleConfigProfiles(ctx, allProfiles)
	require.NoError(t, err)

	// uploaded_at should be after the previously loaded timestamps
	checkProfiles(false)

	time.Sleep(time.Second) // ensure DB timestamps change

	// call it again with no changes, should not update timestamps
	reloadUploadedAt()
	err = ds.BulkUpsertMDMAppleConfigProfiles(ctx, allProfiles)
	require.NoError(t, err)
	checkProfiles(true)
}

func testSetVerifiedMacOSProfiles(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// map of host IDs to map of profile identifiers to delivery status
	expectedHostMDMStatus := make(map[uint]map[string]fleet.MDMDeliveryStatus)

	// create some config profiles for no team
	cp1, err := ds.NewMDMAppleConfigProfile(ctx, *configProfileForTest(t, "name1", "cp1", "uuid1"), nil)
	require.NoError(t, err)
	cp2, err := ds.NewMDMAppleConfigProfile(ctx, *configProfileForTest(t, "name2", "cp2", "uuid2"), nil)
	require.NoError(t, err)
	cp3, err := ds.NewMDMAppleConfigProfile(ctx, *configProfileForTest(t, "name3", "cp3", "uuid3"), nil)
	require.NoError(t, err)
	cp4, err := ds.NewMDMAppleConfigProfile(ctx, *configProfileForTest(t, "name4", "cp4", "uuid4"), nil)
	require.NoError(t, err)

	// list config profiles for no team
	cps, err := ds.ListMDMAppleConfigProfiles(ctx, nil)
	require.NoError(t, err)
	require.Len(t, cps, 4)
	storedByIdentifier := make(map[string]*fleet.MDMAppleConfigProfile)
	for _, cp := range cps {
		storedByIdentifier[cp.Identifier] = cp
	}

	// create test hosts
	var hosts []*fleet.Host
	for i := range 3 {
		h := test.NewHost(t, ds, fmt.Sprintf("foo.local.%d", i), "1.1.1.1",
			fmt.Sprintf("%d", i), fmt.Sprintf("%d", i), time.Now().Add(-1*time.Hour))
		hosts = append(hosts, h)
		expectedHostMDMStatus[h.ID] = map[string]fleet.MDMDeliveryStatus{
			cp1.Identifier: fleet.MDMDeliveryPending,
			cp2.Identifier: fleet.MDMDeliveryVerifying,
			cp3.Identifier: fleet.MDMDeliveryVerified,
			cp4.Identifier: fleet.MDMDeliveryPending,
		}
	}

	require.Len(t, hosts, 3)
	host2Status := expectedHostMDMStatus[hosts[2].ID]
	require.NotNil(t, host2Status)

	// add a team config profile with the same name and identifer as one of the no-team profiles
	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "tm"})
	require.NoError(t, err)
	_, err = ds.NewMDMAppleConfigProfile(ctx, *teamConfigProfileForTest(t, cp2.Name, cp2.Identifier, "uuid2", tm.ID), nil)
	require.NoError(t, err)

	checkHostMDMProfileStatuses := func() {
		for _, h := range hosts {
			gotProfs, err := ds.GetHostMDMAppleProfiles(ctx, h.UUID)
			require.NoError(t, err)
			require.Len(t, gotProfs, 4)
			for _, p := range gotProfs {
				s, ok := expectedHostMDMStatus[h.ID][p.Identifier]
				require.True(t, ok)
				require.NotNil(t, p.Status)
				require.Equalf(t, s, *p.Status, "profile identifier %s", p.Identifier)
			}
		}
	}

	adHocSetVerifying := func(hostUUID, profileIndentifier string) {
		ExecAdhocSQL(t, ds, func(tx sqlx.ExtContext) error {
			_, err := tx.ExecContext(ctx,
				`UPDATE host_mdm_apple_profiles SET status = ? WHERE host_uuid = ? AND profile_identifier = ?`,
				fleet.MDMDeliveryVerifying, hostUUID, profileIndentifier)
			return err
		})
	}

	// initialize the host MDM profile statuses
	upsertHostCPs(hosts, []*fleet.MDMAppleConfigProfile{storedByIdentifier[cp1.Identifier]}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryPending, ctx, ds, t)
	upsertHostCPs(hosts, []*fleet.MDMAppleConfigProfile{storedByIdentifier[cp2.Identifier]}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerifying, ctx, ds, t)
	upsertHostCPs(hosts, []*fleet.MDMAppleConfigProfile{storedByIdentifier[cp3.Identifier]}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerified, ctx, ds, t)
	upsertHostCPs(hosts, []*fleet.MDMAppleConfigProfile{storedByIdentifier[cp4.Identifier]}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryPending, ctx, ds, t)
	checkHostMDMProfileStatuses()

	// statuses don't change during the grace period if profiles are missing (i.e. not installed)
	require.NoError(t, apple_mdm.VerifyHostMDMProfiles(ctx, ds, hosts[0], map[string]*fleet.HostMacOSProfile{}))
	checkHostMDMProfileStatuses()

	// if install date is before the updated at timestamp of the profile, statuses don't change
	// during the grace period
	require.NoError(t, apple_mdm.VerifyHostMDMProfiles(ctx, ds, hosts[1], profilesByIdentifier([]*fleet.HostMacOSProfile{
		{
			Identifier:  cp1.Identifier,
			DisplayName: cp1.Name,
			InstallDate: storedByIdentifier[cp1.Identifier].UploadedAt.Add(-1 * time.Hour), //nolint:nilaway // all four profiles are stored above
		},
		{
			Identifier:  cp2.Identifier,
			DisplayName: cp2.Name,
			InstallDate: storedByIdentifier[cp2.Identifier].UploadedAt.Add(-1 * time.Hour),
		},
		{
			Identifier:  cp3.Identifier,
			DisplayName: cp3.Name,
			InstallDate: storedByIdentifier[cp3.Identifier].UploadedAt.Add(-1 * time.Hour),
		},
		{
			Identifier:  cp4.Identifier,
			DisplayName: cp4.Name,
			InstallDate: storedByIdentifier[cp4.Identifier].UploadedAt.Add(-1 * time.Hour),
		},
	})))
	checkHostMDMProfileStatuses()

	// if install date is on or after the updated at timestamp of the profile, "verifying" or "pending" status
	// changes to "verified". Any "pending" profiles not reported are not changed
	require.NoError(t, apple_mdm.VerifyHostMDMProfiles(ctx, ds, hosts[2], profilesByIdentifier([]*fleet.HostMacOSProfile{
		{
			Identifier:  cp2.Identifier,
			DisplayName: cp2.Name,
			InstallDate: storedByIdentifier[cp2.Identifier].UploadedAt,
		},
		{
			Identifier:  cp3.Identifier,
			DisplayName: cp3.Name,
			InstallDate: storedByIdentifier[cp3.Identifier].UploadedAt,
		},
		{
			Identifier:  cp4.Identifier,
			DisplayName: cp4.Name,
			InstallDate: storedByIdentifier[cp4.Identifier].UploadedAt,
		},
	})))
	host2Status[cp2.Identifier] = fleet.MDMDeliveryVerified
	host2Status[cp4.Identifier] = fleet.MDMDeliveryVerified
	checkHostMDMProfileStatuses()

	// repeated call doesn't change statuses
	require.NoError(t, apple_mdm.VerifyHostMDMProfiles(ctx, ds, hosts[2], profilesByIdentifier([]*fleet.HostMacOSProfile{
		{
			Identifier:  cp2.Identifier,
			DisplayName: cp2.Name,
			InstallDate: storedByIdentifier[cp2.Identifier].UploadedAt,
		},
		{
			Identifier:  cp3.Identifier,
			DisplayName: cp3.Name,
			InstallDate: storedByIdentifier[cp3.Identifier].UploadedAt,
		},
		{
			Identifier:  cp4.Identifier,
			DisplayName: cp4.Name,
			InstallDate: storedByIdentifier[cp4.Identifier].UploadedAt,
		},
	})))
	checkHostMDMProfileStatuses()

	// simulate expired grace period by setting uploaded_at timestamp of profiles back by 24 hours
	ExecAdhocSQL(t, ds, func(tx sqlx.ExtContext) error {
		_, err := tx.ExecContext(
			ctx,
			`UPDATE mdm_apple_configuration_profiles SET uploaded_at = ? WHERE profile_uuid IN(?, ?, ?, ?)`,
			time.Now().Add(-24*time.Hour),
			cp1.ProfileUUID, cp2.ProfileUUID, cp3.ProfileUUID, cp4.ProfileUUID,
		)
		return err
	})

	// after the grace period and max retry attempts, status changes to "failed" if a profile is missing (i.e. not installed)
	for missingRetry := range fleetmdm.MaxAppleProfileRetries {
		require.NoError(t, apple_mdm.VerifyHostMDMProfiles(ctx, ds, hosts[2], profilesByIdentifier([]*fleet.HostMacOSProfile{
			{
				Identifier:  cp1.Identifier,
				DisplayName: cp1.Name,
				InstallDate: time.Now(),
			},
			{
				Identifier:  cp2.Identifier,
				DisplayName: cp2.Name,
				InstallDate: time.Now(),
			},
		})))
		if missingRetry == 0 {
			host2Status[cp1.Identifier] = fleet.MDMDeliveryVerified // cp1 can go from pending to verified
		}
		host2Status[cp3.Identifier] = fleet.MDMDeliveryPending // retry for cp3
		host2Status[cp4.Identifier] = fleet.MDMDeliveryPending // retry for cp4
		checkHostMDMProfileStatuses()
		// simulate retry command acknowledged by setting status to "verifying"
		adHocSetVerifying(hosts[2].UUID, cp3.Identifier)
		adHocSetVerifying(hosts[2].UUID, cp4.Identifier)
	}
	// report osquery results again with cp3 and cp4 still missing after max retries
	require.NoError(t, apple_mdm.VerifyHostMDMProfiles(ctx, ds, hosts[2], profilesByIdentifier([]*fleet.HostMacOSProfile{
		{
			Identifier:  cp1.Identifier,
			DisplayName: cp1.Name,
			InstallDate: time.Now(),
		},
		{
			Identifier:  cp2.Identifier,
			DisplayName: cp2.Name,
			InstallDate: time.Now(),
		},
	})))
	host2Status[cp3.Identifier] = fleet.MDMDeliveryFailed // still missing after max retries so expect cp3 to fail
	host2Status[cp4.Identifier] = fleet.MDMDeliveryFailed // still missing after max retries so expect cp4 to fail
	checkHostMDMProfileStatuses()

	// after the grace period and max retry attempts, status changes to "failed" if a profile is outdated (i.e. installed
	// before the updated at timestamp of the profile)
	for range fleetmdm.MaxAppleProfileRetries {
		require.NoError(t, apple_mdm.VerifyHostMDMProfiles(ctx, ds, hosts[2], profilesByIdentifier([]*fleet.HostMacOSProfile{
			{
				Identifier:  cp1.Identifier,
				DisplayName: cp1.Name,
				InstallDate: time.Now(),
			},
			{
				Identifier:  cp2.Identifier,
				DisplayName: cp2.Name,
				InstallDate: time.Now().Add(-48 * time.Hour),
			},
		})))
		host2Status[cp2.Identifier] = fleet.MDMDeliveryPending // retry for cp2
		checkHostMDMProfileStatuses()
		// simulate retry command acknowledged by setting status to "verifying"
		adHocSetVerifying(hosts[2].UUID, cp2.Identifier)
	}
	// report osquery results again with cp2 still outdated after max retries
	require.NoError(t, apple_mdm.VerifyHostMDMProfiles(ctx, ds, hosts[2], profilesByIdentifier([]*fleet.HostMacOSProfile{
		{
			Identifier:  cp1.Identifier,
			DisplayName: cp1.Name,
			InstallDate: time.Now(),
		},
		{
			Identifier:  cp2.Identifier,
			DisplayName: cp2.Name,
			InstallDate: time.Now().Add(-48 * time.Hour),
		},
	})))
	host2Status[cp2.Identifier] = fleet.MDMDeliveryFailed // still outdated after max retries so expect cp2 to fail
	checkHostMDMProfileStatuses()
}

func testMDMAppleConfigProfileHash(t *testing.T, ds *Datastore) {
	// profile validation skips profiles whose Go md5 matches the stored checksum, so
	// mysql's MD5 must match Go's exactly (no corner cases with extra whitespace, etc.)
	ctx := t.Context()

	// sprintf placeholders for prefix, content and suffix
	const base = `%s<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple Inc//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
%s
</plist>%s`

	cases := []struct {
		prefix, content, suffix string
	}{
		{"", "", ""},
		{" ", "", ""},
		{"", "", " "},
		{"\t\n ", "", "\t\n "},
		{"", `<dict>
      <key>PayloadVersion</key>
      <integer>1</integer>
      <key>PayloadUUID</key>
      <string>Ignored</string>
      <key>PayloadType</key>
      <string>Configuration</string>
      <key>PayloadIdentifier</key>
      <string>Ignored</string>
</dict>`, ""},
		{" ", `<dict>
      <key>PayloadVersion</key>
      <integer>1</integer>
      <key>PayloadUUID</key>
      <string>Ignored</string>
      <key>PayloadType</key>
      <string>Configuration</string>
      <key>PayloadIdentifier</key>
      <string>Ignored</string>
</dict>`, "\r\n"},
	}
	for i, c := range cases {
		t.Run(fmt.Sprintf("%q %q %q", c.prefix, c.content, c.suffix), func(t *testing.T) {
			mc := mobileconfig.Mobileconfig(fmt.Sprintf(base, c.prefix, c.content, c.suffix))

			prof, err := ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
				Name:         fmt.Sprintf("profile-%d", i),
				Identifier:   fmt.Sprintf("profile-%d", i),
				TeamID:       nil,
				Mobileconfig: mc,
			}, nil)
			require.NoError(t, err)

			t.Cleanup(func() {
				err := ds.DeleteMDMAppleConfigProfile(ctx, prof.ProfileUUID)
				require.NoError(t, err)
			})

			goHash := md5.Sum(mc) // nolint:gosec // content comparison, not security

			var uid string
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				return sqlx.GetContext(ctx, q, &uid, `SELECT profile_uuid FROM mdm_apple_configuration_profiles WHERE checksum = ?`, goHash[:])
			})
			require.Equal(t, prof.ProfileUUID, uid)
		})
	}
}

func TestMDMAppleProfileVerification(t *testing.T) {
	ds := CreateMySQLDS(t)
	ctx := t.Context()

	now := time.Now()
	twoMinutesAgo := now.Add(-2 * time.Minute)
	twoHoursAgo := now.Add(-2 * time.Hour)
	twoDaysAgo := now.Add(-2 * 24 * time.Hour)

	type testCase struct {
		name           string
		initialStatus  fleet.MDMDeliveryStatus
		expectedStatus fleet.MDMDeliveryStatus
		expectedDetail string
	}

	setupTestProfile := func(t *testing.T, suffix string) *fleet.MDMAppleConfigProfile {
		cp, err := ds.NewMDMAppleConfigProfile(ctx, *configProfileForTest(t,
			fmt.Sprintf("name-test-profile-%s", suffix),
			fmt.Sprintf("identifier-test-profile-%s", suffix),
			fmt.Sprintf("uuid-test-profile-%s", suffix)), nil)
		require.NoError(t, err)
		return cp
	}

	setProfileUploadedAt := func(t *testing.T, cp *fleet.MDMAppleConfigProfile, ua time.Time) {
		ExecAdhocSQL(t, ds, func(tx sqlx.ExtContext) error {
			_, err := tx.ExecContext(ctx, `UPDATE mdm_apple_configuration_profiles SET uploaded_at = ? WHERE profile_uuid = ?`, ua, cp.ProfileUUID)
			return err
		})
	}

	setRetries := func(t *testing.T, hostUUID string, retries uint) {
		ExecAdhocSQL(t, ds, func(tx sqlx.ExtContext) error {
			_, err := tx.ExecContext(ctx, `UPDATE host_mdm_apple_profiles SET retries = ? WHERE host_uuid = ?`, retries, hostUUID)
			return err
		})
	}

	checkHostStatus := func(t *testing.T, h *fleet.Host, expectedStatus fleet.MDMDeliveryStatus, expectedDetail string) error {
		gotProfs, err := ds.GetHostMDMAppleProfiles(ctx, h.UUID)
		if err != nil {
			return err
		}
		if len(gotProfs) != 1 {
			return errors.New("expected exactly one profile")
		}
		if gotProfs[0].Status == nil {
			return errors.New("expected status to be non-nil")
		}
		if *gotProfs[0].Status != expectedStatus {
			return fmt.Errorf("expected status %s, got %s", expectedStatus, *gotProfs[0].Status)
		}
		if gotProfs[0].Detail != expectedDetail {
			return fmt.Errorf("expected detail %s, got %s", expectedDetail, gotProfs[0].Detail)
		}
		return nil
	}

	initializeProfile := func(t *testing.T, h *fleet.Host, cp *fleet.MDMAppleConfigProfile, status fleet.MDMDeliveryStatus, prevRetries uint) {
		upsertHostCPs([]*fleet.Host{h}, []*fleet.MDMAppleConfigProfile{cp}, fleet.MDMOperationTypeInstall, &status, ctx, ds, t)
		require.NoError(t, checkHostStatus(t, h, status, ""))
		setRetries(t, h.UUID, prevRetries)
	}

	cleanupProfiles := func(t *testing.T) {
		ExecAdhocSQL(t, ds, func(tx sqlx.ExtContext) error {
			_, err := tx.ExecContext(ctx, `DELETE FROM mdm_apple_configuration_profiles; DELETE FROM host_mdm_apple_profiles`)
			return err
		})
	}

	t.Run("MissingProfileWithRetry", func(t *testing.T) {
		defer cleanupProfiles(t)
		// missing profile, verifying and verified statuses should change to failed after the grace
		// period and max retries
		cases := []testCase{
			{
				name:           "PendingThenMissing",
				initialStatus:  fleet.MDMDeliveryPending,
				expectedStatus: fleet.MDMDeliveryPending, // no change
			},
			{
				name:           "VerifyingThenMissing",
				initialStatus:  fleet.MDMDeliveryVerifying,
				expectedStatus: fleet.MDMDeliveryFailed, // change to failed
			},
			{
				name:           "VerifiedThenMissing",
				initialStatus:  fleet.MDMDeliveryVerified,
				expectedStatus: fleet.MDMDeliveryFailed, // change to failed
			},
			{
				name:           "FailedThenMissing",
				initialStatus:  fleet.MDMDeliveryFailed,
				expectedStatus: fleet.MDMDeliveryFailed, // no change
			},
		}

		for i, tc := range cases {
			// setup
			h := test.NewHost(t, ds, tc.name, tc.name, tc.name, tc.name, twoMinutesAgo)
			cp := setupTestProfile(t, fmt.Sprintf("%s-%d", tc.name, i))
			var reportedProfiles []*fleet.HostMacOSProfile // no profiles reported for this test

			// initialize
			initializeProfile(t, h, cp, tc.initialStatus, 0)

			// within grace period
			setProfileUploadedAt(t, cp, twoMinutesAgo)
			require.NoError(t, apple_mdm.VerifyHostMDMProfiles(ctx, ds, h, profilesByIdentifier(reportedProfiles)))
			require.NoError(t, checkHostStatus(t, h, tc.initialStatus, "")) // if missing within grace period, no change

			// reinitialize
			initializeProfile(t, h, cp, tc.initialStatus, 0)

			// outside grace period
			setProfileUploadedAt(t, cp, twoHoursAgo)
			require.NoError(t, apple_mdm.VerifyHostMDMProfiles(ctx, ds, h, profilesByIdentifier(reportedProfiles)))
			if tc.expectedStatus == fleet.MDMDeliveryFailed {
				// grace period expired, first failure gets retried so status should be pending and empty detail
				require.NoError(t, checkHostStatus(t, h, fleet.MDMDeliveryPending, ""), tc.name)
			}

			if tc.initialStatus != fleet.MDMDeliveryPending {
				// simulate retry cycles up to max retries
				for retry := uint(1); retry < fleetmdm.MaxAppleProfileRetries; retry++ {
					// after retry, assume successful install profile command so status should be verifying
					upsertHostCPs([]*fleet.Host{h}, []*fleet.MDMAppleConfigProfile{cp}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerifying, ctx, ds, t)
					// report osquery results with profile still missing
					require.NoError(t, apple_mdm.VerifyHostMDMProfiles(ctx, ds, h, profilesByIdentifier(reportedProfiles)))
					// still retrying so status should be pending
					require.NoError(t, checkHostStatus(t, h, fleet.MDMDeliveryPending, ""), tc.name)
				}
				// final retry: after max retries, expect failure
				upsertHostCPs([]*fleet.Host{h}, []*fleet.MDMAppleConfigProfile{cp}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerifying, ctx, ds, t)
				require.NoError(t, apple_mdm.VerifyHostMDMProfiles(ctx, ds, h, profilesByIdentifier(reportedProfiles)))
				require.NoError(t, checkHostStatus(t, h, tc.expectedStatus, string(fleet.HostMDMProfileDetailFailedWasVerifying)), tc.name) // grace period expired, max retries so check expected status
			}
		}
	})

	t.Run("OutdatedProfile", func(t *testing.T) {
		// found profile with the expected identifier, but it's outdated (i.e. the install date is
		// before the last update date) so treat it as missing the expected profile verifying and
		// verified statuses should change to failed after the grace period)
		cases := []testCase{
			{
				name:           "PendingThenFoundOutdated",
				initialStatus:  fleet.MDMDeliveryPending,
				expectedStatus: fleet.MDMDeliveryPending, // no change
				expectedDetail: "",
			},
			{
				name:           "VerifyingThenFoundOutdated",
				initialStatus:  fleet.MDMDeliveryVerifying,
				expectedStatus: fleet.MDMDeliveryFailed, // change to failed
				expectedDetail: string(fleet.HostMDMProfileDetailFailedWasVerifying),
			},
			{
				name:           "VerifiedThenFoundOutdated",
				initialStatus:  fleet.MDMDeliveryVerified,
				expectedStatus: fleet.MDMDeliveryFailed, // change to failed
				expectedDetail: string(fleet.HostMDMProfileDetailFailedWasVerified),
			},
			{
				name:           "FailedThenFoundOutdated",
				initialStatus:  fleet.MDMDeliveryFailed,
				expectedStatus: fleet.MDMDeliveryFailed, // no change
				expectedDetail: "",
			},
		}

		for i, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				defer cleanupProfiles(t)

				// setup
				h := test.NewHost(t, ds, tc.name, tc.name, tc.name, tc.name, twoMinutesAgo)
				cp := setupTestProfile(t, fmt.Sprintf("%s-%d", tc.name, i))
				reportedProfiles := []*fleet.HostMacOSProfile{
					{
						DisplayName: cp.Name,
						Identifier:  cp.Identifier,
						InstallDate: twoDaysAgo,
					},
				}

				// initialize with no remaining retries
				initializeProfile(t, h, cp, tc.initialStatus, fleetmdm.MaxAppleProfileRetries)

				// within grace period
				setProfileUploadedAt(t, cp, twoMinutesAgo)
				require.NoError(t, apple_mdm.VerifyHostMDMProfiles(ctx, ds, h, profilesByIdentifier(reportedProfiles)))
				require.NoError(t, checkHostStatus(t, h, tc.initialStatus, "")) // outdated profiles are treated similar to missing profiles so status doesn't change if within grace period

				// reinitalize with no remaining retries
				initializeProfile(t, h, cp, tc.initialStatus, fleetmdm.MaxAppleProfileRetries)

				// outside grace period
				setProfileUploadedAt(t, cp, twoHoursAgo)
				require.NoError(t, apple_mdm.VerifyHostMDMProfiles(ctx, ds, h, profilesByIdentifier(reportedProfiles)))
				require.NoError(t, checkHostStatus(t, h, tc.expectedStatus, tc.expectedDetail)) // grace period expired, check expected status
			})
		}
	})

	t.Run("ExpectedProfile", func(t *testing.T) {
		// happy path, expected profile found so verifying should change to verified
		cases := []testCase{
			{
				name:           "PendingThenFoundExpected",
				initialStatus:  fleet.MDMDeliveryPending,
				expectedStatus: fleet.MDMDeliveryVerified, // pending can go to verified if found
				expectedDetail: "",
			},
			{
				name:           "VerifyingThenFoundExpected",
				initialStatus:  fleet.MDMDeliveryVerifying,
				expectedStatus: fleet.MDMDeliveryVerified, // change to verified
				expectedDetail: "",
			},
			{
				name:           "VerifiedThenFoundExpected",
				initialStatus:  fleet.MDMDeliveryVerified,
				expectedStatus: fleet.MDMDeliveryVerified, // no change
				expectedDetail: "",
			},
			{
				name:           "FailedThenFoundExpected",
				initialStatus:  fleet.MDMDeliveryFailed,
				expectedStatus: fleet.MDMDeliveryVerified, // failed can become verified if found later
				expectedDetail: "",
			},
		}

		for i, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				defer cleanupProfiles(t)

				// setup
				h := test.NewHost(t, ds, tc.name, tc.name, tc.name, tc.name, twoMinutesAgo)
				cp := setupTestProfile(t, fmt.Sprintf("%s-%d", tc.name, i))
				reportedProfiles := []*fleet.HostMacOSProfile{
					{
						DisplayName: cp.Name,
						Identifier:  cp.Identifier,
						InstallDate: now,
					},
				}

				// initialize with no remaining retries
				initializeProfile(t, h, cp, tc.initialStatus, fleetmdm.MaxAppleProfileRetries)

				// within grace period
				setProfileUploadedAt(t, cp, twoMinutesAgo)
				require.NoError(t, apple_mdm.VerifyHostMDMProfiles(ctx, ds, h, profilesByIdentifier(reportedProfiles)))
				require.NoError(t, checkHostStatus(t, h, tc.expectedStatus, tc.expectedDetail)) // if found within grace period, verifying status can become verified so check expected status

				// reinitializewith no remaining retries
				initializeProfile(t, h, cp, tc.initialStatus, fleetmdm.MaxAppleProfileRetries)

				// outside grace period
				setProfileUploadedAt(t, cp, twoHoursAgo)
				require.NoError(t, apple_mdm.VerifyHostMDMProfiles(ctx, ds, h, profilesByIdentifier(reportedProfiles)))
				require.NoError(t, checkHostStatus(t, h, tc.expectedStatus, tc.expectedDetail)) // grace period expired, check expected status
			})
		}
	})

	t.Run("UnexpectedProfile", func(t *testing.T) {
		// unexpected profile is ignored and doesn't change status of existing profile
		cases := []testCase{
			{
				name:           "PendingThenFoundExpectedAndUnexpected",
				initialStatus:  fleet.MDMDeliveryPending,
				expectedStatus: fleet.MDMDeliveryVerified, // profile can go from pending to verified
				expectedDetail: "",
			},
			{
				name:           "VerifyingThenFoundExpectedAndUnexpected",
				initialStatus:  fleet.MDMDeliveryVerifying,
				expectedStatus: fleet.MDMDeliveryVerified, // no change
				expectedDetail: "",
			},
			{
				name:           "VerifiedThenFounExpectedAnddUnexpected",
				initialStatus:  fleet.MDMDeliveryVerified,
				expectedStatus: fleet.MDMDeliveryVerified, // no change
				expectedDetail: "",
			},
			{
				name:           "FailedThenFoundExpectedAndUnexpected",
				initialStatus:  fleet.MDMDeliveryFailed,
				expectedStatus: fleet.MDMDeliveryVerified, // failed can become verified if found later
				expectedDetail: "",
			},
		}

		for i, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				defer cleanupProfiles(t)

				// setup
				h := test.NewHost(t, ds, tc.name, tc.name, tc.name, tc.name, twoMinutesAgo)
				cp := setupTestProfile(t, fmt.Sprintf("%s-%d", tc.name, i))
				reportedProfiles := []*fleet.HostMacOSProfile{
					{
						DisplayName: "unexpected-name",
						Identifier:  "unexpected-identifier",
						InstallDate: now,
					},
					{
						DisplayName: cp.Name,
						Identifier:  cp.Identifier,
						InstallDate: now,
					},
				}

				// initialize with no remaining retries
				initializeProfile(t, h, cp, tc.initialStatus, fleetmdm.MaxAppleProfileRetries)

				// within grace period
				setProfileUploadedAt(t, cp, twoMinutesAgo)
				require.NoError(t, apple_mdm.VerifyHostMDMProfiles(ctx, ds, h, profilesByIdentifier(reportedProfiles)))
				require.NoError(t, checkHostStatus(t, h, tc.expectedStatus, tc.expectedDetail)) // if found within grace period, verifying status can become verified so check expected status

				// reinitialize with no remaining retries
				initializeProfile(t, h, cp, tc.initialStatus, fleetmdm.MaxAppleProfileRetries)

				// outside grace period
				setProfileUploadedAt(t, cp, twoHoursAgo)
				require.NoError(t, apple_mdm.VerifyHostMDMProfiles(ctx, ds, h, profilesByIdentifier(reportedProfiles)))
				require.NoError(t, checkHostStatus(t, h, tc.expectedStatus, tc.expectedDetail)) // grace period expired, check expected status
			})
		}
	})

	t.Run("EarliestInstallDate", func(t *testing.T) {
		defer cleanupProfiles(t)

		hostString := "host-earliest-install-date"
		h := test.NewHost(t, ds, hostString, hostString, hostString, hostString, twoMinutesAgo)

		cp := configProfileForTest(t,
			fmt.Sprintf("name-test-profile-%s", hostString),
			fmt.Sprintf("identifier-test-profile-%s", hostString),
			fmt.Sprintf("uuid-test-profile-%s", hostString))

		// save the config profile to no team
		stored0, err := ds.NewMDMAppleConfigProfile(ctx, *cp, nil)
		require.NoError(t, err)

		reportedProfiles := []*fleet.HostMacOSProfile{
			{
				DisplayName: cp.Name,
				Identifier:  cp.Identifier,
				InstallDate: twoDaysAgo,
			},
		}
		initialStatus := fleet.MDMDeliveryVerifying

		// initialize with no remaining retries
		initializeProfile(t, h, stored0, initialStatus, fleetmdm.MaxAppleProfileRetries)

		// within grace period
		setProfileUploadedAt(t, stored0, twoMinutesAgo) // host is out of date but still within grace period
		require.NoError(t, apple_mdm.VerifyHostMDMProfiles(ctx, ds, h, profilesByIdentifier(reportedProfiles)))
		require.NoError(t, checkHostStatus(t, h, fleet.MDMDeliveryVerifying, "")) // no change

		// reinitialize with no remaining retries
		initializeProfile(t, h, stored0, initialStatus, fleetmdm.MaxAppleProfileRetries)

		// outside grace period
		setProfileUploadedAt(t, stored0, twoHoursAgo) // host is out of date and grace period has passed
		require.NoError(t, apple_mdm.VerifyHostMDMProfiles(ctx, ds, h, profilesByIdentifier(reportedProfiles)))
		require.NoError(t, checkHostStatus(t, h, fleet.MDMDeliveryFailed, string(fleet.HostMDMProfileDetailFailedWasVerifying))) // set to failed

		// reinitialize with no remaining retries
		initializeProfile(t, h, stored0, initialStatus, fleetmdm.MaxAppleProfileRetries)

		// save a copy of the config profile to team 1
		cp.TeamID = new(uint(1))
		stored1, err := ds.NewMDMAppleConfigProfile(ctx, *cp, nil)
		require.NoError(t, err)

		setProfileUploadedAt(t, stored0, twoHoursAgo)                  // host would be out of date based on this copy of the profile record
		setProfileUploadedAt(t, stored1, twoDaysAgo.Add(-1*time.Hour)) // BUT this record now establishes the earliest install date

		require.NoError(t, apple_mdm.VerifyHostMDMProfiles(ctx, ds, h, profilesByIdentifier(reportedProfiles)))
		require.NoError(t, checkHostStatus(t, h, fleet.MDMDeliveryVerified, "")) // set to verified based on earliest install date
	})
}

func testMDMAppleProfilesOnIOSIPadOS(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	SetTestABMAssets(t, ds, "fleet")

	// Add the Fleetd configuration and  profile that are only for macOS.
	params := mobileconfig.FleetdProfileOptions{
		EnrollSecret: t.Name(),
		ServerURL:    "https://example.com",
		PayloadType:  mobileconfig.FleetdConfigPayloadIdentifier,
		PayloadName:  fleetmdm.FleetdConfigProfileName,
	}
	var contents bytes.Buffer
	err := mobileconfig.FleetdProfileTemplate.Execute(&contents, params)
	require.NoError(t, err)
	fleetdConfigProfile, err := fleet.NewMDMAppleConfigProfile(contents.Bytes(), nil)
	require.NoError(t, err)
	_, err = ds.NewMDMAppleConfigProfile(ctx, *fleetdConfigProfile, nil)
	require.NoError(t, err)

	// For the FileVault profile we re-use the FleetdProfileTemplate
	// (because fileVaultProfileTemplate is not exported)
	var contents2 bytes.Buffer
	params.PayloadName = fleetmdm.FleetFileVaultProfileName
	params.PayloadType = mobileconfig.FleetFileVaultPayloadIdentifier
	err = mobileconfig.FleetdProfileTemplate.Execute(&contents2, params)
	require.NoError(t, err)
	fileVaultProfile, err := fleet.NewMDMAppleConfigProfile(contents2.Bytes(), nil)
	require.NoError(t, err)
	_, err = ds.NewMDMAppleConfigProfile(ctx, *fileVaultProfile, nil)
	require.NoError(t, err)

	err = ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID:           "iOS0_UUID",
		HardwareSerial: "iOS0_SERIAL",
		HardwareModel:  "iPhone14,6",
		Platform:       "ios",
		OsqueryHostID:  new("iOS0_OSQUERY_HOST_ID"),
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	iOS0, err := ds.HostByIdentifier(ctx, "iOS0_UUID")
	require.NoError(t, err)
	nanoEnroll(t, ds, iOS0, false)
	err = ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID:           "iPadOS0_UUID",
		HardwareSerial: "iPadOS0_SERIAL",
		HardwareModel:  "iPad13,18",
		Platform:       "ipados",
		OsqueryHostID:  new("iPadOS0_OSQUERY_HOST_ID"),
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	iPadOS0, err := ds.HostByIdentifier(ctx, "iPadOS0_UUID")
	require.NoError(t, err)
	nanoEnroll(t, ds, iPadOS0, false)
	err = ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID:           "iPod_UUID",
		HardwareSerial: "iPod_SERIAL",
		HardwareModel:  "iPod 7",
		Platform:       "ios",
		OsqueryHostID:  new("iPod_OSQUERY_HOST_ID"),
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	iPod, err := ds.HostByIdentifier(ctx, "iPod_UUID")
	require.NoError(t, err)
	nanoEnroll(t, ds, iPod, false)
	err = ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID:           "tvOS0_UUID",
		HardwareSerial: "tvOS0_SERIAL",
		HardwareModel:  "AppleTV14,1",
		Platform:       "tvos",
		OsqueryHostID:  new("tvOS0_OSQUERY_HOST_ID"),
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	tvOS0, err := ds.HostByIdentifier(ctx, "tvOS0_UUID")
	require.NoError(t, err)
	nanoEnroll(t, ds, tvOS0, false)

	someProfile, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("a", "a", 0), nil)
	require.NoError(t, err)

	commander, _ := createMDMAppleCommanderAndStorage(t, ds)
	mockKV := new(mock.AdvancedKVStore)
	mockKV.MGetFunc = func(ctx context.Context, keys []string) (map[string]*string, error) {
		return make(map[string]*string), nil
	}
	require.NoError(t, service.ReconcileAppleProfilesBatched(ctx, ds, commander, mockKV, ds.logger, 0, false))

	profiles, err := ds.GetHostMDMAppleProfiles(ctx, "iOS0_UUID")
	require.NoError(t, err)
	require.Len(t, profiles, 1)
	require.Equal(t, someProfile.Name, profiles[0].Name)
	profiles, err = ds.GetHostMDMAppleProfiles(ctx, "iPadOS0_UUID")
	require.NoError(t, err)
	require.Len(t, profiles, 1)
	require.Equal(t, someProfile.Name, profiles[0].Name)
	profiles, err = ds.GetHostMDMAppleProfiles(ctx, "iPod_UUID")
	require.NoError(t, err)
	require.Len(t, profiles, 1)
	require.Equal(t, someProfile.Name, profiles[0].Name)

	// Apple TVs reconcile like the other MDM-only platforms, and the macOS-only
	// profiles (fleetd config, FileVault) are filtered out for them too.
	profiles, err = ds.GetHostMDMAppleProfiles(ctx, "tvOS0_UUID")
	require.NoError(t, err)
	require.Len(t, profiles, 1)
	require.Equal(t, someProfile.Name, profiles[0].Name)

	// Without osquery there is nothing to verify with, so an install ack takes
	// the profile straight to "verified" rather than parking it in "verifying".
	var tvOSCommandUUID string
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &tvOSCommandUUID,
			`SELECT command_uuid FROM host_mdm_apple_profiles WHERE host_uuid = ?`, "tvOS0_UUID")
	})
	require.NoError(t, ds.UpdateOrDeleteHostMDMAppleProfile(ctx, &fleet.HostMDMAppleProfile{
		HostUUID:      "tvOS0_UUID",
		CommandUUID:   tvOSCommandUUID,
		ProfileUUID:   profiles[0].ProfileUUID,
		OperationType: fleet.MDMOperationTypeInstall,
		Status:        &fleet.MDMDeliveryVerifying,
	}))
	profiles, err = ds.GetHostMDMAppleProfiles(ctx, "tvOS0_UUID")
	require.NoError(t, err)
	require.Len(t, profiles, 1)
	require.NotNil(t, profiles[0].Status)
	require.Equal(t, fleet.MDMDeliveryVerified, *profiles[0].Status)
}

func testHostDetailsMDMProfilesIOSIPadOS(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	p0, err := ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		Name:         "Name0",
		Identifier:   "Identifier0",
		Mobileconfig: []byte("profile0-bytes"),
	}, nil)
	require.NoError(t, err)

	profiles, err := ds.ListMDMAppleConfigProfiles(ctx, new(uint(0)))
	require.NoError(t, err)
	require.Len(t, profiles, 1)

	iOS, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   new("host0-osquery-id"),
		NodeKey:         new("host0-node-key"),
		UUID:            "host0-test-mdm-profiles",
		Hostname:        "hostname0",
		Platform:        "ios",
	})
	require.NoError(t, err)
	iPadOS, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   new("host0-osquery-id-2"),
		NodeKey:         new("host0-node-key-2"),
		UUID:            "host0-test-mdm-profiles-2",
		Hostname:        "hostname0-2",
		Platform:        "ipados",
	})
	require.NoError(t, err)

	gotHost, err := ds.Host(ctx, iOS.ID)
	require.NoError(t, err)
	require.Nil(t, gotHost.MDM.Profiles)
	gotProfs, err := ds.GetHostMDMAppleProfiles(ctx, iOS.UUID)
	require.NoError(t, err)
	require.Nil(t, gotProfs)
	gotHost, err = ds.Host(ctx, iPadOS.ID)
	require.NoError(t, err)
	require.Nil(t, gotHost.MDM.Profiles)
	gotProfs, err = ds.GetHostMDMAppleProfiles(ctx, iPadOS.UUID)
	require.NoError(t, err)
	require.Nil(t, gotProfs)

	expectedProfilesIOS := map[string]fleet.HostMDMAppleProfile{
		p0.ProfileUUID: {
			HostUUID:      iOS.UUID,
			Name:          p0.Name,
			ProfileUUID:   p0.ProfileUUID,
			CommandUUID:   "cmd0-uuid",
			Status:        &fleet.MDMDeliveryPending,
			OperationType: fleet.MDMOperationTypeInstall,
			Detail:        "",
		},
	}
	expectedProfilesIPadOS := map[string]fleet.HostMDMAppleProfile{
		p0.ProfileUUID: {
			HostUUID:      iPadOS.UUID,
			Name:          p0.Name,
			ProfileUUID:   p0.ProfileUUID,
			CommandUUID:   "cmd0-uuid",
			Status:        &fleet.MDMDeliveryPending,
			OperationType: fleet.MDMOperationTypeInstall,
			Detail:        "",
		},
	}

	var args []any
	i := 0
	for _, p := range expectedProfilesIOS {
		args = append(
			args, p.HostUUID, p.ProfileUUID, p.CommandUUID, *p.Status, p.OperationType, p.Detail, p.Name,
			"com.test.profile."+p.ProfileUUID, // profile_identifier
			test.MakeTestChecksum(byte(i)),    // checksum (16 bytes)
		)
		i++
	}
	for _, p := range expectedProfilesIPadOS {
		args = append(
			args, p.HostUUID, p.ProfileUUID, p.CommandUUID, *p.Status, p.OperationType, p.Detail, p.Name,
			"com.test.profile."+p.ProfileUUID, // profile_identifier
			test.MakeTestChecksum(byte(i)),    // checksum (16 bytes)
		)
		i++
	}

	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(
			ctx, `
	INSERT INTO host_mdm_apple_profiles (
		host_uuid, profile_uuid, command_uuid, status, operation_type, detail, profile_name, profile_identifier, checksum)
	VALUES (?,?,?,?,?,?,?,?,?),(?,?,?,?,?,?,?,?,?)
		`, args...,
		)
		if err != nil {
			return err
		}
		return nil
	})

	for _, tc := range []struct {
		host             *fleet.Host
		expectedProfiles map[string]fleet.HostMDMAppleProfile
	}{
		{
			host:             iOS,
			expectedProfiles: expectedProfilesIOS,
		},
		{
			host:             iPadOS,
			expectedProfiles: expectedProfilesIPadOS,
		},
	} {
		gotProfs, err = ds.GetHostMDMAppleProfiles(ctx, tc.host.UUID)
		require.NoError(t, err)
		require.Len(t, gotProfs, 1)
		for _, gp := range gotProfs {
			ep, ok := expectedProfilesIOS[gp.ProfileUUID]
			require.True(t, ok)
			require.Equal(t, ep.Name, gp.Name)
			require.Equal(t, *ep.Status, *gp.Status)
			require.Equal(t, ep.OperationType, gp.OperationType)
			require.Equal(t, ep.Detail, gp.Detail)
		}

		// mark pending profile to 'verifying', which should instead set it as 'verified'.
		installPendingProfile := expectedProfilesIOS[p0.ProfileUUID]
		err = ds.UpdateOrDeleteHostMDMAppleProfile(ctx, &fleet.HostMDMAppleProfile{
			HostUUID:      installPendingProfile.HostUUID,
			CommandUUID:   installPendingProfile.CommandUUID,
			ProfileUUID:   installPendingProfile.ProfileUUID,
			Name:          installPendingProfile.Name,
			Status:        &fleet.MDMDeliveryVerifying,
			OperationType: fleet.MDMOperationTypeInstall,
			Detail:        "",
		})
		require.NoError(t, err)

		// Check that the profile is the 'verified' state.
		gotProfs, err = ds.GetHostMDMAppleProfiles(ctx, iOS.UUID)
		require.NoError(t, err)
		require.Len(t, gotProfs, 1)
		require.NotNil(t, gotProfs[0].Status)
		require.Equal(t, fleet.MDMDeliveryVerified, *gotProfs[0].Status)
	}
}

func testMDMManagedSCEPCertificates(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	testCases := []struct {
		name                 string
		caName               string
		caType               fleet.CAConfigAssetType
		challengeRetrievedAt *time.Time
	}{
		{
			name:                 "NDES",
			caName:               "ndes",
			caType:               fleet.CAConfigNDES,
			challengeRetrievedAt: new(time.Now().Add(-time.Hour).UTC().Round(time.Microsecond)),
		},
		{
			name:                 "Custom SCEP",
			caName:               "test-ca",
			caType:               fleet.CAConfigCustomSCEPProxy,
			challengeRetrievedAt: nil,
		},
		{
			name:                 "EJBCA",
			caName:               "ejbca",
			caType:               fleet.CAConfigEJBCA,
			challengeRetrievedAt: nil,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			caName := tc.caName
			caType := tc.caType
			challengeRetrievedAt := tc.challengeRetrievedAt

			dummyMC := mobileconfig.Mobileconfig([]byte("DummyTestMobileconfigBytes"))
			dummyCP := fleet.MDMAppleConfigProfile{
				Name:         tc.caName,
				Identifier:   tc.caName,
				Mobileconfig: dummyMC,
				TeamID:       nil,
			}
			initialCP, err := ds.NewMDMAppleConfigProfile(ctx, dummyCP, nil)
			require.NoError(t, err)
			checkConfigProfile(t, dummyCP, *initialCP)

			host, err := ds.NewHost(ctx, &fleet.Host{
				DetailUpdatedAt: time.Now(),
				LabelUpdatedAt:  time.Now(),
				PolicyUpdatedAt: time.Now(),
				SeenTime:        time.Now(),
				OsqueryHostID:   new("host0-osquery-id" + tc.caName),
				NodeKey:         new("host0-node-key" + tc.caName),
				UUID:            "host0-test-mdm-profiles" + tc.caName,
				Hostname:        "hostname0",
			})
			require.NoError(t, err)

			// Host and profile are not linked
			profile, err := ds.GetAppleHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
			require.NoError(t, err)
			assert.Nil(t, profile)

			err = ds.BulkUpsertMDMAppleHostProfiles(
				ctx, []*fleet.MDMAppleBulkUpsertHostProfilePayload{
					{
						ProfileUUID:       initialCP.ProfileUUID,
						ProfileIdentifier: initialCP.Identifier,
						ProfileName:       initialCP.Name,
						HostUUID:          host.UUID,
						Status:            &fleet.MDMDeliveryPending,
						OperationType:     fleet.MDMOperationTypeInstall,
						CommandUUID:       "command-uuid",
						Checksum:          []byte("checksum"),
						Scope:             fleet.PayloadScopeSystem,
					},
				},
			)
			require.NoError(t, err)

			// Host and profile do not have certificate metadata
			profile, err = ds.GetAppleHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
			require.NoError(t, err)
			assert.Nil(t, profile)

			// Initial certificate state where a host has been requested to install but we have no metadata
			err = ds.BulkUpsertMDMManagedCertificates(ctx, []*fleet.MDMManagedCertificate{
				{
					HostUUID:             host.UUID,
					ProfileUUID:          initialCP.ProfileUUID,
					ChallengeRetrievedAt: challengeRetrievedAt,
					Type:                 caType,
					CAName:               caName,
				},
			})
			require.NoError(t, err)

			// Check that the managed certificate was inserted correctly
			profile, err = ds.GetAppleHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
			require.NoError(t, err)
			require.NotNil(t, profile)
			assert.Equal(t, host.UUID, profile.HostUUID)
			assert.Equal(t, initialCP.ProfileUUID, profile.ProfileUUID)
			assert.Equal(t, challengeRetrievedAt, profile.ChallengeRetrievedAt)
			assert.Equal(t, caType, profile.Type)
			assert.Nil(t, profile.Serial)
			assert.Nil(t, profile.NotValidBefore)
			assert.Nil(t, profile.NotValidAfter)
			assert.Equal(t, caName, profile.CAName)

			// Renew should not do anything yet
			err = ds.RenewMDMManagedCertificates(ctx)
			require.NoError(t, err)
			profile, err = ds.GetAppleHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
			require.NoError(t, err)
			require.NotNil(t, profile.Status)
			assert.Equal(t, fleet.MDMDeliveryPending, *profile.Status)

			// Cleanup should do nothing
			err = ds.CleanUpMDMManagedCertificates(ctx)
			require.NoError(t, err)
			profile, err = ds.GetAppleHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
			require.NoError(t, err)
			require.NotNil(t, profile)

			serial := "8ABADCAFEF684D6348F5EC95AEFF468F237A9D75"

			t.Run("Non renewal scenario 1 - validity window > 30 days but not yet time to renew", func(t *testing.T) {
				// Set not_valid_before to 1 day in the past and not_valid_after to 31 days in the future so
				// teh validity window is 32 days of which there are 31 left which should not trigger renewal
				notValidAfter := time.Now().Add(31 * 24 * time.Hour).UTC().Round(time.Microsecond)
				notValidBefore := time.Now().Add(-1 * 24 * time.Hour).UTC().Round(time.Microsecond)
				err = ds.BulkUpsertMDMManagedCertificates(ctx, []*fleet.MDMManagedCertificate{
					{
						HostUUID:             host.UUID,
						ProfileUUID:          initialCP.ProfileUUID,
						ChallengeRetrievedAt: challengeRetrievedAt,
						NotValidBefore:       &notValidBefore,
						NotValidAfter:        &notValidAfter,
						Type:                 caType,
						CAName:               caName,
						Serial:               &serial,
					},
				})
				ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
					_, err := q.ExecContext(ctx, `
			UPDATE host_mdm_apple_profiles SET status = ? WHERE host_uuid = ? AND profile_uuid = ?
		`, fleet.MDMDeliveryVerified, host.UUID, initialCP.ProfileUUID)
					if err != nil {
						return err
					}
					return nil
				})

				// Verify the policy is not currently marked for resend and that the upsert executed correctly
				profile, err = ds.GetAppleHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
				require.NoError(t, err)
				require.NotNil(t, profile.Status)
				assert.Equal(t, fleet.MDMDeliveryVerified, *profile.Status)

				assert.Equal(t, host.UUID, profile.HostUUID)
				assert.Equal(t, initialCP.ProfileUUID, profile.ProfileUUID)
				assert.Equal(t, challengeRetrievedAt, profile.ChallengeRetrievedAt)
				assert.Equal(t, &notValidBefore, profile.NotValidBefore)
				assert.Equal(t, &notValidAfter, profile.NotValidAfter)
				assert.Equal(t, caType, profile.Type)
				require.NotNil(t, profile.Serial)
				assert.Equal(t, serial, *profile.Serial)
				assert.Equal(t, caName, profile.CAName)

				// Renew should not change the MDM delivery status
				err = ds.RenewMDMManagedCertificates(ctx)
				require.NoError(t, err)
				profile, err = ds.GetAppleHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
				require.NoError(t, err)
				require.NotNil(t, profile.Status)
				assert.Equal(t, fleet.MDMDeliveryVerified, *profile.Status)

				// Cleanup should do nothing
				err = ds.CleanUpMDMManagedCertificates(ctx)
				require.NoError(t, err)
				profile, err = ds.GetAppleHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
				require.NoError(t, err)
				require.NotNil(t, profile)
			})

			t.Run("Non renewal scenario 2 - validity window < 30 days but not yet time to renew", func(t *testing.T) {
				// Set not_valid_before to 13 days in the past and not_valid_after to 15 days in the future so
				// the validity window is 28 days of which there are 15 left which should not trigger renewal
				notValidAfter := time.Now().Add(15 * 24 * time.Hour).UTC().Round(time.Microsecond)
				notValidBefore := time.Now().Add(-13 * 24 * time.Hour).UTC().Round(time.Microsecond)
				err = ds.BulkUpsertMDMManagedCertificates(ctx, []*fleet.MDMManagedCertificate{
					{
						HostUUID:             host.UUID,
						ProfileUUID:          initialCP.ProfileUUID,
						ChallengeRetrievedAt: challengeRetrievedAt,
						NotValidBefore:       &notValidBefore,
						NotValidAfter:        &notValidAfter,
						Type:                 caType,
						CAName:               caName,
						Serial:               &serial,
					},
				})
				ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
					_, err := q.ExecContext(ctx, `
			UPDATE host_mdm_apple_profiles SET status = ? WHERE host_uuid = ? AND profile_uuid = ?
		`, fleet.MDMDeliveryVerified, host.UUID, initialCP.ProfileUUID)
					if err != nil {
						return err
					}
					return nil
				})

				// Verify the policy is not currently marked for resend and that the upsert executed correctly
				profile, err = ds.GetAppleHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
				require.NoError(t, err)
				require.NotNil(t, profile.Status)
				assert.Equal(t, fleet.MDMDeliveryVerified, *profile.Status)

				assert.Equal(t, host.UUID, profile.HostUUID)
				assert.Equal(t, initialCP.ProfileUUID, profile.ProfileUUID)
				assert.Equal(t, challengeRetrievedAt, profile.ChallengeRetrievedAt)
				assert.Equal(t, &notValidBefore, profile.NotValidBefore)
				assert.Equal(t, &notValidAfter, profile.NotValidAfter)
				assert.Equal(t, caType, profile.Type)
				require.NotNil(t, profile.Serial)
				assert.Equal(t, serial, *profile.Serial)
				assert.Equal(t, caName, profile.CAName)

				// Renew should not change the MDM delivery status
				err = ds.RenewMDMManagedCertificates(ctx)
				require.NoError(t, err)
				profile, err = ds.GetAppleHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
				require.NoError(t, err)
				require.NotNil(t, profile.Status)
				assert.Equal(t, fleet.MDMDeliveryVerified, *profile.Status)

				// Cleanup should do nothing
				err = ds.CleanUpMDMManagedCertificates(ctx)
				require.NoError(t, err)
				profile, err = ds.GetAppleHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
				require.NoError(t, err)
				require.NotNil(t, profile)
			})

			t.Run("Renew scenario 1 - validity window > 30 days", func(t *testing.T) {
				// Set not_valid_before to 31 days in the past the validity window becomes 60 days, of which there are
				// 29 left which should trigger the first renewal scenario(window > 30 days, renew when < 30
				// days left)
				notValidAfter := time.Now().Add(29 * 24 * time.Hour).UTC().Round(time.Microsecond)
				notValidBefore := time.Now().Add(-31 * 24 * time.Hour).UTC().Round(time.Microsecond)
				err = ds.BulkUpsertMDMManagedCertificates(ctx, []*fleet.MDMManagedCertificate{
					{
						HostUUID:             host.UUID,
						ProfileUUID:          initialCP.ProfileUUID,
						ChallengeRetrievedAt: challengeRetrievedAt,
						NotValidBefore:       &notValidBefore,
						NotValidAfter:        &notValidAfter,
						Type:                 caType,
						CAName:               caName,
						Serial:               &serial,
					},
				})
				ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
					_, err := q.ExecContext(ctx, `
			UPDATE host_mdm_apple_profiles SET status = ? WHERE host_uuid = ? AND profile_uuid = ?
		`, fleet.MDMDeliveryVerified, host.UUID, initialCP.ProfileUUID)
					if err != nil {
						return err
					}
					return nil
				})

				// Verify the policy is not currently marked for resend and that the upsert executed correctly
				profile, err = ds.GetAppleHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
				require.NoError(t, err)
				require.NotNil(t, profile.Status)
				assert.Equal(t, fleet.MDMDeliveryVerified, *profile.Status)

				assert.Equal(t, host.UUID, profile.HostUUID)
				assert.Equal(t, initialCP.ProfileUUID, profile.ProfileUUID)
				assert.Equal(t, challengeRetrievedAt, profile.ChallengeRetrievedAt)
				assert.Equal(t, &notValidBefore, profile.NotValidBefore)
				assert.Equal(t, &notValidAfter, profile.NotValidAfter)
				assert.Equal(t, caType, profile.Type)
				require.NotNil(t, profile.Serial)
				assert.Equal(t, serial, *profile.Serial)
				assert.Equal(t, caName, profile.CAName)

				// Renew should set the MDM delivery status to "null" so the profile gets resent and the certificate renewed
				err = ds.RenewMDMManagedCertificates(ctx)
				require.NoError(t, err)
				profile, err = ds.GetAppleHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
				require.NoError(t, err)
				require.Nil(t, profile.Status)

				// Cleanup should do nothing
				err = ds.CleanUpMDMManagedCertificates(ctx)
				require.NoError(t, err)
				profile, err = ds.GetAppleHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
				require.NoError(t, err)
				require.NotNil(t, profile)
			})

			t.Run("Renew scenario 2 - validity window < 30 days", func(t *testing.T) {
				// Set not_valid_before to 15 days in the past and not_valid_after to 14 days in the future so the
				// validity window becomes 29 days, of which there are 14 left which should trigger the second
				// renewal scenario(window < 30 days, renew when there is half that time left)
				notValidBefore := time.Now().Add(-15 * 24 * time.Hour).UTC().Round(time.Microsecond)
				notValidAfter := time.Now().Add(14 * 24 * time.Hour).UTC().Round(time.Microsecond)
				err = ds.BulkUpsertMDMManagedCertificates(ctx, []*fleet.MDMManagedCertificate{
					{
						HostUUID:             host.UUID,
						ProfileUUID:          initialCP.ProfileUUID,
						ChallengeRetrievedAt: challengeRetrievedAt,
						NotValidBefore:       &notValidBefore,
						NotValidAfter:        &notValidAfter,
						Type:                 caType,
						CAName:               caName,
						Serial:               &serial,
					},
				})
				require.NoError(t, err)

				ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
					_, err := q.ExecContext(ctx, `
		UPDATE host_mdm_apple_profiles SET status = ? WHERE host_uuid = ? AND profile_uuid = ?
	`, fleet.MDMDeliveryVerified, host.UUID, initialCP.ProfileUUID)
					if err != nil {
						return err
					}
					return nil
				})
				require.NoError(t, err)

				// Verify the policy is not currently marked for resend and that the upsert executed correctly
				profile, err = ds.GetAppleHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
				require.NoError(t, err)
				require.NotNil(t, profile.Status)
				assert.Equal(t, fleet.MDMDeliveryVerified, *profile.Status)

				assert.Equal(t, host.UUID, profile.HostUUID)
				assert.Equal(t, initialCP.ProfileUUID, profile.ProfileUUID)
				assert.Equal(t, challengeRetrievedAt, profile.ChallengeRetrievedAt)
				assert.Equal(t, &notValidBefore, profile.NotValidBefore)
				assert.Equal(t, &notValidAfter, profile.NotValidAfter)
				assert.Equal(t, caType, profile.Type)
				require.NotNil(t, profile.Serial)
				assert.Equal(t, serial, *profile.Serial)
				assert.Equal(t, caName, profile.CAName)

				// Renew should set the MDM delivery status to "null" so the profile gets resent and the certificate renewed
				err = ds.RenewMDMManagedCertificates(ctx)
				require.NoError(t, err)
				profile, err = ds.GetAppleHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
				require.NoError(t, err)
				require.Nil(t, profile.Status)

				// Cleanup should do nothing
				err = ds.CleanUpMDMManagedCertificates(ctx)
				require.NoError(t, err)
				profile, err = ds.GetAppleHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
				require.NoError(t, err)
				require.NotNil(t, profile)
			})
		})
	}
}

func testMDMManagedDigicertCertificates(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	initialCP := storeDummyConfigProfilesForTest(t, ds, 1)[0]
	host, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   new("host0-osquery-id"),
		NodeKey:         new("host0-node-key"),
		UUID:            "host0-test-mdm-profiles",
		Hostname:        "hostname0",
	})
	require.NoError(t, err)

	// Host and profile are not linked
	profile, err := ds.GetAppleHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, "test-ca")
	require.NoError(t, err)
	assert.Nil(t, profile)

	err = ds.BulkUpsertMDMAppleHostProfiles(
		ctx, []*fleet.MDMAppleBulkUpsertHostProfilePayload{
			{
				ProfileUUID:       initialCP.ProfileUUID,
				ProfileIdentifier: initialCP.Identifier,
				ProfileName:       initialCP.Name,
				HostUUID:          host.UUID,
				Status:            &fleet.MDMDeliveryVerified,
				OperationType:     fleet.MDMOperationTypeInstall,
				CommandUUID:       "command-uuid",
				Checksum:          []byte("checksum"),
				Scope:             fleet.PayloadScopeSystem,
			},
		},
	)
	require.NoError(t, err)

	// Host and profile do not have certificate metadata
	profile, err = ds.GetAppleHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, "test-ca")
	require.NoError(t, err)
	assert.Nil(t, profile)

	notValidBefore := time.Now().UTC().Round(time.Microsecond)
	notValidAfter := time.Now().Add(29 * 24 * time.Hour).UTC().Round(time.Microsecond)
	serial := "3ABADCAFEF684D6348F5EC95AEFF468F237A9D7E"
	err = ds.BulkUpsertMDMManagedCertificates(ctx, []*fleet.MDMManagedCertificate{
		{
			HostUUID:             host.UUID,
			ProfileUUID:          initialCP.ProfileUUID,
			ChallengeRetrievedAt: nil,
			NotValidBefore:       &notValidBefore,
			NotValidAfter:        &notValidAfter,
			Type:                 fleet.CAConfigDigiCert,
			CAName:               "test-ca",
			Serial:               &serial,
		},
	})
	require.NoError(t, err)

	// Check that the managed certificate was inserted correctly
	profile, err = ds.GetAppleHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, "test-ca")
	require.NoError(t, err)
	require.NotNil(t, profile)
	assert.Equal(t, host.UUID, profile.HostUUID)
	assert.Equal(t, initialCP.ProfileUUID, profile.ProfileUUID)
	assert.Nil(t, profile.ChallengeRetrievedAt)
	assert.Equal(t, &notValidBefore, profile.NotValidBefore)
	assert.Equal(t, &notValidAfter, profile.NotValidAfter)
	assert.Equal(t, fleet.CAConfigDigiCert, profile.Type)
	require.NotNil(t, profile.Serial)
	assert.Equal(t, serial, *profile.Serial)
	assert.Equal(t, "test-ca", profile.CAName)

	// Renew should not do anything yet so the MDM delivery status should stay "verified"
	err = ds.RenewMDMManagedCertificates(ctx)
	require.NoError(t, err)
	profile, err = ds.GetAppleHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, "test-ca")
	require.NoError(t, err)
	require.NotNil(t, profile)
	require.NotNil(t, profile.Status)
	assert.Equal(t, fleet.MDMDeliveryVerified, *profile.Status)

	t.Run("Renew scenario 1 - validity window > 30 days", func(t *testing.T) {
		// Set not_valid_before to 31 days in the past the validity window becomes 60 days, of which there are
		// 29 left which should trigger the first renewal scenario(window > 30 days, renew when < 30
		// days left)
		notValidBefore := time.Now().Add(-31 * 24 * time.Hour).UTC().Round(time.Microsecond)
		err = ds.BulkUpsertMDMManagedCertificates(ctx, []*fleet.MDMManagedCertificate{
			{
				HostUUID:             host.UUID,
				ProfileUUID:          initialCP.ProfileUUID,
				ChallengeRetrievedAt: nil,
				NotValidBefore:       &notValidBefore,
				NotValidAfter:        &notValidAfter,
				Type:                 fleet.CAConfigDigiCert,
				CAName:               "test-ca",
				Serial:               &serial,
			},
		})
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `
			UPDATE host_mdm_apple_profiles SET status = ? WHERE host_uuid = ? AND profile_uuid = ?
		`, fleet.MDMDeliveryVerified, host.UUID, initialCP.ProfileUUID)
			if err != nil {
				return err
			}
			return nil
		})

		// Verify the policy is not currently marked for resend and that the upsert executed correctly
		profile, err = ds.GetAppleHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, "test-ca")
		require.NoError(t, err)
		require.NotNil(t, profile.Status)
		assert.Equal(t, fleet.MDMDeliveryVerified, *profile.Status)

		assert.Equal(t, host.UUID, profile.HostUUID)
		assert.Equal(t, initialCP.ProfileUUID, profile.ProfileUUID)
		assert.Nil(t, profile.ChallengeRetrievedAt)
		assert.Equal(t, &notValidBefore, profile.NotValidBefore)
		assert.Equal(t, &notValidAfter, profile.NotValidAfter)
		assert.Equal(t, fleet.CAConfigDigiCert, profile.Type)
		require.NotNil(t, profile.Serial)
		assert.Equal(t, serial, *profile.Serial)
		assert.Equal(t, "test-ca", profile.CAName)

		// Renew should set the MDM delivery status to "null" so the profile gets resent and the certificate renewed
		err = ds.RenewMDMManagedCertificates(ctx)
		require.NoError(t, err)
		profile, err = ds.GetAppleHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, "test-ca")
		require.NoError(t, err)
		require.Nil(t, profile.Status)

		// Cleanup should do nothing
		err = ds.CleanUpMDMManagedCertificates(ctx)
		require.NoError(t, err)
		profile, err = ds.GetAppleHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, "test-ca")
		require.NoError(t, err)
		require.NotNil(t, profile)
	})

	t.Run("Renew scenario 2 - validity window < 30 days", func(t *testing.T) {
		// Set not_valid_before to 15 days in the past and not_valid_after to 14 days in the future so the
		// validity window becomes 29 days, of which there are 14 left which should trigger the second
		// renewal scenario(window < 30 days, renew when there is half that time left)
		notValidBefore := time.Now().Add(-15 * 24 * time.Hour).UTC().Round(time.Microsecond)
		notValidAfter := time.Now().Add(14 * 24 * time.Hour).UTC().Round(time.Microsecond)
		err = ds.BulkUpsertMDMManagedCertificates(ctx, []*fleet.MDMManagedCertificate{
			{
				HostUUID:             host.UUID,
				ProfileUUID:          initialCP.ProfileUUID,
				ChallengeRetrievedAt: nil,
				NotValidBefore:       &notValidBefore,
				NotValidAfter:        &notValidAfter,
				Type:                 fleet.CAConfigDigiCert,
				CAName:               "test-ca",
				Serial:               &serial,
			},
		})
		require.NoError(t, err)

		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `
		UPDATE host_mdm_apple_profiles SET status = ? WHERE host_uuid = ? AND profile_uuid = ?
	`, fleet.MDMDeliveryVerified, host.UUID, initialCP.ProfileUUID)
			if err != nil {
				return err
			}
			return nil
		})
		require.NoError(t, err)

		// Verify the policy is not currently marked for resend and that the upsert executed correctly
		profile, err = ds.GetAppleHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, "test-ca")
		require.NoError(t, err)
		require.NotNil(t, profile.Status)
		assert.Equal(t, fleet.MDMDeliveryVerified, *profile.Status)

		assert.Equal(t, host.UUID, profile.HostUUID)
		assert.Equal(t, initialCP.ProfileUUID, profile.ProfileUUID)
		assert.Nil(t, profile.ChallengeRetrievedAt)
		assert.Equal(t, &notValidBefore, profile.NotValidBefore)
		assert.Equal(t, &notValidAfter, profile.NotValidAfter)
		assert.Equal(t, fleet.CAConfigDigiCert, profile.Type)
		require.NotNil(t, profile.Serial)
		assert.Equal(t, serial, *profile.Serial)
		assert.Equal(t, "test-ca", profile.CAName)

		// Renew should set the MDM delivery status to "null" so the profile gets resent and the certificate renewed
		err = ds.RenewMDMManagedCertificates(ctx)
		require.NoError(t, err)
		profile, err = ds.GetAppleHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, "test-ca")
		require.NoError(t, err)
		require.Nil(t, profile.Status)

		// Cleanup should do nothing
		err = ds.CleanUpMDMManagedCertificates(ctx)
		require.NoError(t, err)
		profile, err = ds.GetAppleHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, "test-ca")
		require.NoError(t, err)
		require.NotNil(t, profile)
	})

	badProfileUUID := uuid.NewString()
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `
			INSERT INTO host_mdm_managed_certificates (host_uuid, profile_uuid) VALUES (?, ?)
		`, host.UUID, badProfileUUID)
		if err != nil {
			return err
		}
		return nil
	})
	var uid string
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &uid, `SELECT profile_uuid FROM host_mdm_managed_certificates WHERE profile_uuid = ?`,
			badProfileUUID)
	})
	require.Equal(t, badProfileUUID, uid)

	// Cleanup should delete the above orphaned record
	err = ds.CleanUpMDMManagedCertificates(ctx)
	require.NoError(t, err)
	err = ExecAdhocSQLWithError(ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &uid, `SELECT profile_uuid FROM host_mdm_managed_certificates WHERE profile_uuid = ?`,
			badProfileUUID)
	})
	require.ErrorIs(t, err, sql.ErrNoRows)
}

// A fleet transfer onto an identical profile adopts the old host profile row. Deleting that row
// hands its managed certificates to the adopter, or renewal could never find them again.
func testMDMManagedCertificatesFollowAdoptedProfile(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	const profA, profB = "aFleetAProfileUUID", "aFleetBProfileUUID"
	const adoptedHost, otherHost = "host-adopted", "host-other"

	notValidBefore := time.Now().Add(-24 * time.Hour).UTC().Round(time.Microsecond)
	notValidAfter := time.Now().Add(300 * 24 * time.Hour).UTC().Round(time.Microsecond)
	staleNotValidAfter := time.Now().Add(-48 * time.Hour).UTC().Round(time.Microsecond)
	challengeRetrievedAt := time.Now().Add(-time.Hour).UTC().Round(time.Microsecond)
	require.NoError(t, ds.BulkUpsertMDMManagedCertificates(ctx, []*fleet.MDMManagedCertificate{
		{
			HostUUID: adoptedHost, ProfileUUID: profA, Type: fleet.CAConfigDigiCert, CAName: "digicert",
			NotValidBefore: &notValidBefore, NotValidAfter: &notValidAfter, Serial: new("01"),
		},
		// issued but not reported by the host yet
		{
			HostUUID: adoptedHost, ProfileUUID: profA, Type: fleet.CAConfigNDES, CAName: "NDES",
			ChallengeRetrievedAt: &challengeRetrievedAt,
		},
		// left over from an earlier stint in fleet B
		{
			HostUUID: adoptedHost, ProfileUUID: profB, Type: fleet.CAConfigDigiCert, CAName: "digicert",
			NotValidBefore: &notValidBefore, NotValidAfter: &staleNotValidAfter, Serial: new("00"),
		},
		// left over from an earlier stint in fleet B, for a CA its profile no longer references
		{
			HostUUID: adoptedHost, ProfileUUID: profB, Type: fleet.CAConfigDigiCert, CAName: "retired",
			NotValidBefore: &notValidBefore, NotValidAfter: &staleNotValidAfter, Serial: new("03"),
		},
		{
			HostUUID: otherHost, ProfileUUID: profA, Type: fleet.CAConfigDigiCert, CAName: "digicert",
			NotValidBefore: &notValidBefore, NotValidAfter: &notValidAfter, Serial: new("02"),
		},
	}))

	// The second pass replays the adoption, as a reconcile tick reading a stale replica would.
	for range 2 {
		require.NoError(t, ds.BulkDeleteMDMAppleHostsConfigProfiles(ctx, []*fleet.MDMAppleProfilePayload{
			{HostUUID: adoptedHost, ProfileUUID: profA, AdoptedByProfileUUID: profB},
			{HostUUID: otherHost, ProfileUUID: profA},
		}))

		certs, err := ds.ListHostMDMManagedCertificates(ctx, adoptedHost)
		require.NoError(t, err)
		require.Len(t, certs, 2)
		certsByCA := make(map[string]*fleet.MDMManagedCertificate, len(certs))
		for _, c := range certs {
			require.Equal(t, profB, c.ProfileUUID)
			certsByCA[c.CAName] = c
		}
		digicert, ndes := certsByCA["digicert"], certsByCA["NDES"]
		require.NotNil(t, digicert)
		require.NotNil(t, ndes)
		require.Equal(t, new("01"), digicert.Serial, "the adopted certificate replaces the stale one")
		require.Equal(t, &notValidAfter, digicert.NotValidAfter)
		require.Equal(t, fleet.CAConfigDigiCert, digicert.Type)
		require.Nil(t, ndes.NotValidAfter)
		require.Equal(t, &challengeRetrievedAt, ndes.ChallengeRetrievedAt)
	}

	certs, err := ds.ListHostMDMManagedCertificates(ctx, otherHost)
	require.NoError(t, err)
	require.Len(t, certs, 1)
	require.Equal(t, profA, certs[0].ProfileUUID, "rows that were not adopted stay put")

	certs, err = ds.ListMDMManagedCertificatesForHostProfiles(ctx, []fleet.HostProfileUUID{
		{HostUUID: adoptedHost, ProfileUUID: profB},
		{HostUUID: otherHost, ProfileUUID: profA},
		{HostUUID: otherHost, ProfileUUID: profB},
	})
	require.NoError(t, err)
	listed := make([]string, 0, len(certs))
	for _, c := range certs {
		listed = append(listed, c.HostUUID+"/"+c.ProfileUUID+"/"+c.CAName)
	}
	require.ElementsMatch(t, []string{adoptedHost + "/" + profB + "/digicert", adoptedHost + "/" + profB + "/NDES", otherHost + "/" + profA + "/digicert"}, listed)
}

func testSetMDMAppleProfilesWithVariables(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	tm1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	checkProfileVariables := func(profIdent string, teamID uint, wantVars []fleet.FleetVarName) {
		var gotVars []string
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &gotVars, `
				SELECT
					fv.name
				FROM
					mdm_apple_configuration_profiles macp
					INNER JOIN mdm_configuration_profile_variables mcpv ON macp.profile_uuid = mcpv.apple_profile_uuid
					INNER JOIN fleet_variables fv ON mcpv.fleet_variable_id = fv.id
				WHERE
					macp.identifier = ? AND
					macp.team_id = ?`, profIdent, teamID)
		})
		wantVarStrings := make([]string, len(wantVars))
		for i := range wantVars {
			wantVarStrings[i] = "FLEET_VAR_" + string(wantVars[i])
		}
		require.ElementsMatch(t, wantVarStrings, gotVars)
	}

	profA := *generateAppleCP("a", "a", 0)
	profB := *generateAppleCP("b", "b", 0)
	profC := *generateAppleCP("c", "c", tm1.ID)
	profD := *generateAppleCP("d", "d", 0)
	profE := *generateAppleCP("e", "e", tm1.ID)

	_, err = ds.NewMDMAppleConfigProfile(ctx, profA, nil)
	require.NoError(t, err)
	_, err = ds.NewMDMAppleConfigProfile(ctx, profB, []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPUsername})
	require.NoError(t, err)
	_, err = ds.NewMDMAppleConfigProfile(ctx, profC, []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPGroups, fleet.FleetVarCustomSCEPChallengePrefix + "ZZZ"})
	require.NoError(t, err)

	checkProfileVariables(profA.Identifier, 0, []fleet.FleetVarName{})
	checkProfileVariables(profB.Identifier, 0, []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPUsername})
	checkProfileVariables(profC.Identifier, tm1.ID, []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPGroups, fleet.FleetVarCustomSCEPChallengePrefix})

	// batch-set no team, add a variable to profA (need to change its contents to
	// force it to be updated), leave profB unchanged
	profA.Mobileconfig = append(profA.Mobileconfig, '-')
	updates, err := ds.BatchSetMDMProfiles(ctx, nil, []*fleet.MDMAppleConfigProfile{
		&profA,
		&profB,
	}, nil, nil, nil, []fleet.MDMProfileIdentifierFleetVariables{
		{Identifier: fleet.MDMAppleProfileUUIDPrefix + profA.Identifier, FleetVariables: []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPUsernameLocalPart}},
		{Identifier: fleet.MDMAppleProfileUUIDPrefix + profB.Identifier, FleetVariables: []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPUsername}},
	})
	require.NoError(t, err)
	require.Equal(t, fleet.MDMProfilesUpdates{AppleConfigProfile: true}, updates)

	checkProfileVariables(profA.Identifier, 0, []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPUsernameLocalPart})
	checkProfileVariables(profB.Identifier, 0, []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPUsername})

	// batch-set no team, remove variable from profA, update variable of profB
	// and add profD.
	profA.Mobileconfig = append(profA.Mobileconfig, '-')
	profB.Mobileconfig = append(profB.Mobileconfig, '-')
	updates, err = ds.BatchSetMDMProfiles(ctx, nil, []*fleet.MDMAppleConfigProfile{
		&profA,
		&profB,
		&profD,
	}, nil, nil, nil, []fleet.MDMProfileIdentifierFleetVariables{
		{Identifier: fleet.MDMAppleProfileUUIDPrefix + profA.Identifier, FleetVariables: nil},
		{Identifier: fleet.MDMAppleProfileUUIDPrefix + profB.Identifier, FleetVariables: []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPGroups}},
		{Identifier: fleet.MDMAppleProfileUUIDPrefix + profD.Identifier, FleetVariables: []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPUsername, fleet.FleetVarName(string(fleet.FleetVarDigiCertDataPrefix) + "ZZZ")}},
	})
	require.NoError(t, err)
	require.Equal(t, fleet.MDMProfilesUpdates{AppleConfigProfile: true}, updates)

	checkProfileVariables(profA.Identifier, 0, nil)
	checkProfileVariables(profB.Identifier, 0, []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPGroups})
	checkProfileVariables(profD.Identifier, 0, []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPUsername, fleet.FleetVarDigiCertDataPrefix})

	// batch-set with no changes to no team, just adding Windows profile and
	// Apple declaration, does also affect variables.
	updates, err = ds.BatchSetMDMProfiles(ctx, nil,
		[]*fleet.MDMAppleConfigProfile{
			&profA,
			&profB,
			&profD,
		},
		[]*fleet.MDMWindowsConfigProfile{
			windowsConfigProfileForTest(t, "W1", "W1"),
		},
		[]*fleet.MDMAppleDeclaration{
			declForTest("D1", "D1", "foo"),
		},
		nil,
		[]fleet.MDMProfileIdentifierFleetVariables{
			{Identifier: fleet.MDMAppleProfileUUIDPrefix + profA.Identifier, FleetVariables: nil},
			{Identifier: fleet.MDMAppleProfileUUIDPrefix + profB.Identifier, FleetVariables: []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPGroups}},
			{Identifier: fleet.MDMAppleProfileUUIDPrefix + profD.Identifier, FleetVariables: []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPUsername, fleet.FleetVarName(string(fleet.FleetVarDigiCertDataPrefix) + "ZZZ")}},
		})
	require.NoError(t, err)
	require.Equal(t, fleet.MDMProfilesUpdates{AppleConfigProfile: true, AppleDeclaration: true, WindowsConfigProfile: true}, updates)

	checkProfileVariables(profA.Identifier, 0, nil)
	checkProfileVariables(profB.Identifier, 0, []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPGroups})
	checkProfileVariables(profD.Identifier, 0, []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPUsername, fleet.FleetVarDigiCertDataPrefix})

	// batch-set team 1, replace C with profile E.
	updates, err = ds.BatchSetMDMProfiles(ctx, &tm1.ID, []*fleet.MDMAppleConfigProfile{
		&profE,
	}, nil, nil, nil, []fleet.MDMProfileIdentifierFleetVariables{
		{Identifier: fleet.MDMAppleProfileUUIDPrefix + profE.Identifier, FleetVariables: []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPGroups, fleet.FleetVarName(string(fleet.FleetVarDigiCertDataPrefix) + "ZZZ")}},
	})
	require.NoError(t, err)
	require.Equal(t, fleet.MDMProfilesUpdates{AppleConfigProfile: true}, updates)

	checkProfileVariables(profC.Identifier, tm1.ID, nil)
	checkProfileVariables(profE.Identifier, tm1.ID, []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPGroups, fleet.FleetVarDigiCertDataPrefix})

	// no-team profiles are not affected
	checkProfileVariables(profA.Identifier, 0, nil)
	checkProfileVariables(profB.Identifier, 0, []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPGroups})
	checkProfileVariables(profD.Identifier, 0, []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPUsername, fleet.FleetVarDigiCertDataPrefix})
}

func testDeleteMDMAppleConfigProfileWithPolicyAutomation(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "apple-policy-automation"})
	require.NoError(t, err)

	profA, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("A", "A", tm.ID), nil)
	require.NoError(t, err)
	profB, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("B", "B", tm.ID), nil)
	require.NoError(t, err)

	pol, err := ds.NewTeamPolicy(ctx, tm.ID, nil, fleet.PolicyPayload{
		Name:        "resend A",
		Query:       "SELECT 1;",
		Platform:    "darwin",
		ProfileUUID: &profA.ProfileUUID,
	})
	require.NoError(t, err)
	// a deleted policy lets go of its profile right away, before the cleanup that removes the policy runs
	polB, err := ds.NewTeamPolicy(ctx, tm.ID, nil, fleet.PolicyPayload{
		Name:        "resend B",
		Query:       "SELECT 1;",
		Platform:    "darwin",
		ProfileUUID: &profB.ProfileUUID,
	})
	require.NoError(t, err)
	_, err = ds.DeleteTeamPolicies(ctx, tm.ID, []uint{polB.ID})
	require.NoError(t, err)

	requireConflict := func(err error, wantMsg string) {
		var conflictErr *fleet.ConflictError
		require.ErrorAs(t, err, &conflictErr)
		require.ErrorContains(t, err, wantMsg)
	}

	// deleting the profile used by the policy automation returns a conflict with a
	// user-friendly message instead of the raw foreign key error.
	requireConflict(ds.DeleteMDMAppleConfigProfile(ctx, profA.ProfileUUID),
		"Couldn't delete. Policy automations use this profile. Please disable policy automations for this profile and try again.")

	// batch-setting a new set of profiles that would delete the profile used by the
	// policy automation returns a conflict mentioning the profiles being deleted.
	_, err = ds.BatchSetMDMProfiles(ctx, &tm.ID, []*fleet.MDMAppleConfigProfile{generateAppleCP("B", "B", tm.ID)}, nil, nil, nil, nil)
	requireConflict(err,
		"Couldn't delete. Policy automations use one or more of the profiles being deleted. Please disable policy automations for the profiles being deleted and try again.")

	// profiles are still there
	_, err = ds.GetMDMAppleConfigProfile(ctx, profA.ProfileUUID)
	require.NoError(t, err)
	_, err = ds.GetMDMAppleConfigProfile(ctx, profB.ProfileUUID)
	require.NoError(t, err)

	// once the policy automation is disabled, both deletes succeed
	pol.ResendAppleProfileUUID = nil
	pol.ResendWindowsProfileUUID = nil
	require.NoError(t, ds.SavePolicy(ctx, pol, false, false))

	require.NoError(t, ds.DeleteMDMAppleConfigProfile(ctx, profA.ProfileUUID))
	_, err = ds.BatchSetMDMProfiles(ctx, &tm.ID, nil, nil, nil, nil, nil)
	require.NoError(t, err)
	_, err = ds.GetMDMAppleConfigProfile(ctx, profB.ProfileUUID)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func testUpsertMDMAppleFleetConfigProfile(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	profileFor := func(payload string) fleet.MDMAppleConfigProfile {
		return fleet.MDMAppleConfigProfile{
			Name:         fleetmdm.FleetFileVaultProfileName,
			Identifier:   mobileconfig.FleetFileVaultPayloadIdentifier,
			Mobileconfig: mobileconfig.Mobileconfig(payload),
			TeamID:       nil,
		}
	}

	type row struct {
		UUID       string    `db:"profile_uuid"`
		Checksum   []byte    `db:"checksum"`
		UploadedAt time.Time `db:"uploaded_at"`
		Mobileconf []byte    `db:"mobileconfig"`
	}
	read := func() row {
		var r row
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &r, `
SELECT profile_uuid, checksum, uploaded_at, mobileconfig
FROM mdm_apple_configuration_profiles WHERE team_id = 0 AND identifier = ?`,
				mobileconfig.FleetFileVaultPayloadIdentifier)
		})
		return r
	}

	// first write inserts
	require.NoError(t, ds.UpsertMDMAppleFleetConfigProfile(ctx, profileFor("<plist>one</plist>")))
	first := read()
	require.NotEmpty(t, first.UUID)
	require.Equal(t, "<plist>one</plist>", string(first.Mobileconf))

	// re-writing identical bytes must not touch the row: the reconciler keys on
	// the checksum, so a bump here would re-push the profile to every host
	time.Sleep(time.Second) // uploaded_at has second granularity
	require.NoError(t, ds.UpsertMDMAppleFleetConfigProfile(ctx, profileFor("<plist>one</plist>")))
	same := read()
	require.Equal(t, first.UUID, same.UUID)
	require.Equal(t, first.Checksum, same.Checksum)
	require.True(t, first.UploadedAt.Equal(same.UploadedAt),
		"uploaded_at advanced despite identical bytes: %s -> %s", first.UploadedAt, same.UploadedAt)

	// changed bytes update in place, keeping the profile_uuid so hosts see a
	// payload change rather than a different profile
	require.NoError(t, ds.UpsertMDMAppleFleetConfigProfile(ctx, profileFor("<plist>two</plist>")))
	changed := read()
	require.Equal(t, first.UUID, changed.UUID)
	require.NotEqual(t, first.Checksum, changed.Checksum)
	require.Equal(t, "<plist>two</plist>", string(changed.Mobileconf))
	require.True(t, changed.UploadedAt.After(first.UploadedAt))

	// a fleet-scoped profile is a separate row from no-team's
	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "upsert-fleet"})
	require.NoError(t, err)
	teamProfile := profileFor("<plist>fleet</plist>")
	teamProfile.TeamID = &tm.ID
	require.NoError(t, ds.UpsertMDMAppleFleetConfigProfile(ctx, teamProfile))
	require.Equal(t, "<plist>two</plist>", string(read().Mobileconf))

	var count int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &count,
			`SELECT COUNT(*) FROM mdm_apple_configuration_profiles WHERE identifier = ?`,
			mobileconfig.FleetFileVaultPayloadIdentifier)
	})
	require.Equal(t, 2, count)
}

func testHostMDMProfileOptIns(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	pair := func(hostUUID, profUUID string) fleet.HostProfileUUID {
		return fleet.HostProfileUUID{HostUUID: hostUUID, ProfileUUID: profUUID}
	}
	set := func(profUUIDs ...string) map[string]struct{} {
		out := make(map[string]struct{}, len(profUUIDs))
		for _, u := range profUUIDs {
			out[u] = struct{}{}
		}
		return out
	}
	assertOptIns := func(t *testing.T, want map[string]map[string]struct{}) {
		t.Helper()
		got, err := ds.BulkGetHostMDMProfileOptIns(ctx, []string{"host-A", "host-B", "host-C"})
		require.NoError(t, err)
		require.Equal(t, want, got)
	}

	got, err := ds.BulkGetHostMDMProfileOptIns(ctx, nil)
	require.NoError(t, err)
	require.Empty(t, got)
	require.NoError(t, ds.ApplyHostMDMProfileOptInChanges(ctx, nil))
	require.NoError(t, ds.ApplyHostMDMProfileOptInChanges(ctx, &fleet.MDMProfileOptInChanges{}))
	assertOptIns(t, map[string]map[string]struct{}{})

	// Adds across several hosts in one call.
	require.NoError(t, ds.ApplyHostMDMProfileOptInChanges(ctx, &fleet.MDMProfileOptInChanges{
		Add: []fleet.HostProfileUUID{pair("host-A", "a1"), pair("host-A", "a2"), pair("host-B", "a1"), pair("host-B", "a2")},
	}))
	assertOptIns(t, map[string]map[string]struct{}{"host-A": set("a1", "a2"), "host-B": set("a1", "a2")})

	// Re-adding an existing pair (adoption racing an install request) is a no-op, not an error.
	require.NoError(t, ds.ApplyHostMDMProfileOptInChanges(ctx, &fleet.MDMProfileOptInChanges{
		Add: []fleet.HostProfileUUID{pair("host-A", "a1"), pair("host-C", "a3")},
	}))
	assertOptIns(t, map[string]map[string]struct{}{"host-A": set("a1", "a2"), "host-B": set("a1", "a2"), "host-C": set("a3")})

	// Purge removes exactly the given pairs, not the host x profile cross product.
	require.NoError(t, ds.ApplyHostMDMProfileOptInChanges(ctx, &fleet.MDMProfileOptInChanges{
		Purge: []fleet.HostProfileUUID{pair("host-A", "a1"), pair("host-B", "a2")},
	}))
	assertOptIns(t, map[string]map[string]struct{}{"host-A": set("a2"), "host-B": set("a1"), "host-C": set("a3")})

	// Purging a pair that doesn't exist is a no-op; duplicate pairs in one call are tolerated.
	require.NoError(t, ds.ApplyHostMDMProfileOptInChanges(ctx, &fleet.MDMProfileOptInChanges{
		Purge: []fleet.HostProfileUUID{pair("host-A", "nope"), pair("host-C", "a3"), pair("host-C", "a3")},
	}))
	assertOptIns(t, map[string]map[string]struct{}{"host-A": set("a2"), "host-B": set("a1")})

	// Add and Purge together (team transfer adoption: new profile in, old profile out).
	require.NoError(t, ds.ApplyHostMDMProfileOptInChanges(ctx, &fleet.MDMProfileOptInChanges{
		Add:   []fleet.HostProfileUUID{pair("host-A", "b2")},
		Purge: []fleet.HostProfileUUID{pair("host-A", "a2")},
	}))
	assertOptIns(t, map[string]map[string]struct{}{"host-A": set("b2"), "host-B": set("a1")})

	// Bulk get only returns the requested hosts.
	got, err = ds.BulkGetHostMDMProfileOptIns(ctx, []string{"host-B"})
	require.NoError(t, err)
	require.Equal(t, map[string]map[string]struct{}{"host-B": set("a1")}, got)
}

func testGetHostMDMAppleProfilesOrphanedRows(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	hostUUID := uuid.NewString()

	// Host rows whose profile/declaration no longer exist, e.g. pending removal after deletion.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		if _, err := q.ExecContext(ctx, `INSERT INTO host_mdm_apple_profiles
			(host_uuid, profile_uuid, command_uuid, status, operation_type, profile_name, profile_identifier, checksum, scope)
			VALUES (?, ?, ?, ?, ?, 'P', 'com.p', UNHEX(REPEAT('00', 16)), 'System')`,
			hostUUID, "a"+uuid.NewString(), uuid.NewString(), fleet.MDMDeliveryPending, fleet.MDMOperationTypeRemove); err != nil {
			return err
		}
		_, err := q.ExecContext(ctx, `INSERT INTO host_mdm_apple_declarations
			(host_uuid, status, operation_type, token, declaration_identifier, declaration_uuid, declaration_name, scope)
			VALUES (?, ?, ?, UNHEX(REPEAT('00', 16)), 'com.d', ?, 'D', 'System')`,
			hostUUID, fleet.MDMDeliveryPending, fleet.MDMOperationTypeRemove, "d"+uuid.NewString())
		return err
	})

	profs, err := ds.GetHostMDMAppleProfiles(ctx, hostUUID)
	require.NoError(t, err)
	require.Len(t, profs, 2)
	for _, p := range profs {
		require.False(t, p.Hidden)
		require.False(t, p.SelfService)
	}
}

func testQueueHostMDMAppleProfileInstallAndRemoval(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	hostUUID := uuid.NewString()
	profile := &fleet.AppleProfileForReconcile{
		ProfileUUID:       "a" + uuid.NewString(),
		ProfileIdentifier: "com.ss",
		ProfileName:       "SS",
		Checksum:          []byte("0123456789abcdef"),
		Scope:             fleet.PayloadScopeSystem,
	}

	type row struct {
		OperationType fleet.MDMOperationType `db:"operation_type"`
		Status        *string                `db:"status"`
		CommandUUID   string                 `db:"command_uuid"`
		Detail        string                 `db:"detail"`
		Retries       uint                   `db:"retries"`
	}
	getRow := func() *row {
		var rows []row
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &rows, `SELECT operation_type, status, command_uuid, detail, retries
				FROM host_mdm_apple_profiles WHERE host_uuid = ? AND profile_uuid = ?`, hostUUID, profile.ProfileUUID)
		})
		if len(rows) == 0 {
			return nil
		}
		return &rows[0]
	}
	setDelivered := func(op fleet.MDMOperationType, status fleet.MDMDeliveryStatus, cmdUUID string) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE host_mdm_apple_profiles SET operation_type = ?, status = ?, command_uuid = ?, detail = 'boom', retries = 2
				WHERE host_uuid = ? AND profile_uuid = ?`, op, status, cmdUUID, hostUUID, profile.ProfileUUID)
			return err
		})
	}

	// Removal without a row is a no-op.
	require.NoError(t, ds.QueueHostMDMAppleProfileRemoval(ctx, hostUUID, profile.ProfileUUID))
	require.Nil(t, getRow())

	// Install inserts a pending (NULL status) row with no command yet.
	require.NoError(t, ds.QueueHostMDMAppleProfileInstall(ctx, hostUUID, profile))
	r := getRow()
	require.NotNil(t, r)
	require.Equal(t, fleet.MDMOperationTypeInstall, r.OperationType)
	require.Nil(t, r.Status)
	require.Empty(t, r.CommandUUID)
	profs, err := ds.GetHostMDMAppleProfiles(ctx, hostUUID)
	require.NoError(t, err)
	require.Len(t, profs, 1)
	require.Equal(t, fleet.MDMDeliveryPending, *profs[0].Status)

	// Removing an install that was never sent drops the row.
	require.NoError(t, ds.QueueHostMDMAppleProfileRemoval(ctx, hostUUID, profile.ProfileUUID))
	require.Nil(t, getRow())

	// Removing a delivered install queues a removal and keeps the command UUID.
	require.NoError(t, ds.QueueHostMDMAppleProfileInstall(ctx, hostUUID, profile))
	setDelivered(fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerified, "cmd-install")
	require.NoError(t, ds.QueueHostMDMAppleProfileRemoval(ctx, hostUUID, profile.ProfileUUID))
	r = getRow()
	require.NotNil(t, r)
	require.Equal(t, row{OperationType: fleet.MDMOperationTypeRemove, CommandUUID: "cmd-install"}, *r)

	// Re-installing over a sent removal flips it back and keeps the command UUID for cancellation.
	setDelivered(fleet.MDMOperationTypeRemove, fleet.MDMDeliveryPending, "cmd-remove")
	require.NoError(t, ds.QueueHostMDMAppleProfileInstall(ctx, hostUUID, profile))
	r = getRow()
	require.NotNil(t, r)
	require.Equal(t, row{OperationType: fleet.MDMOperationTypeInstall, CommandUUID: "cmd-remove"}, *r)

	// A queued reinstall (NULL status, previously sent) is not dropped on removal: the device may still have it.
	require.NoError(t, ds.QueueHostMDMAppleProfileRemoval(ctx, hostUUID, profile.ProfileUUID))
	r = getRow()
	require.NotNil(t, r)
	require.Equal(t, fleet.MDMOperationTypeRemove, r.OperationType)
}
