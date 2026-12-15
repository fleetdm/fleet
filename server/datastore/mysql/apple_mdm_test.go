package mysql

import (
	"bytes"
	"context"
	"crypto/md5" // nolint:gosec // used only to hash for efficient comparisons
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/VividCortex/mysqlerr"
	"github.com/fleetdm/fleet/v4/pkg/optjson"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/datastore/s3/s3test"
	"github.com/fleetdm/fleet/v4/server/fleet"
	fleetmdm "github.com/fleetdm/fleet/v4/server/mdm"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/mobileconfig"
	"github.com/fleetdm/fleet/v4/server/mdm/microsoft/syncml"
	"github.com/fleetdm/fleet/v4/server/mdm/nanodep/godep"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/push"
	"github.com/fleetdm/fleet/v4/server/mock"
	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"
	"github.com/fleetdm/fleet/v4/server/platform/logging"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/service"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMDMApple(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"GetABMTokenByUniqueToken", testGetABMTokenByUniqueToken},
		{"InsertADUEEnrollmentChallenge", testInsertADUEEnrollmentChallenge},
		{"ConsumeADUEEnrollmentChallenge", testConsumeADUEEnrollmentChallenge},
		{"CleanupExpiredADUEEnrollmentChallenges", testCleanupExpiredADUEEnrollmentChallenges},
		{"MDMAppleDEPEnrollmentChallenges", testMDMAppleDEPEnrollmentChallenges},
		{"NewAppleSCEPChallenge", testNewAppleSCEPChallenge},
		{"RotateMDMAppleAutomaticEnrollmentToken", testRotateMDMAppleAutomaticEnrollmentToken},
		{"ConsumeAppleSCEPChallenge", testConsumeAppleSCEPChallenge},
		{"SetAppleSCEPChallengeIssuedCert", testSetAppleSCEPChallengeIssuedCert},
		{"CleanupAppleSCEPChallenges", testCleanupAppleSCEPChallenges},
		{"GetABMOrganizationNamesAssociatedByDefaultTeams", testGetABMOrganizationNamesAssociatedByDefaultTeams},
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
		{"TestExpandHostSecretsSCEPRenewalChallenge", testExpandHostSecretsSCEPRenewalChallenge},
		{"TestHostDetailsMDMProfiles", testHostDetailsMDMProfiles},
		{"TestHostDetailsMDMProfilesIOSIPadOS", testHostDetailsMDMProfilesIOSIPadOS},
		{"TestBatchSetMDMAppleProfiles", testBatchSetMDMAppleProfiles},
		{"TestBatchSetMDMAppleProfilesRenameChainAndSwap", testBatchSetMDMAppleProfilesRenameChainAndSwap},
		{"TestBatchSetMDMAppleProfilesClearsStaleBrokenLabels", testBatchSetMDMAppleProfilesClearsStaleBrokenLabels},
		{"TestGetMDMAppleProfilesContents", testGetMDMAppleProfilesContents},
		{"TestAggregateMacOSSettingsStatusWithFileVault", testAggregateMacOSSettingsStatusWithFileVault},
		{"TestMDMAppleHostsProfilesStatus", testMDMAppleHostsProfilesStatus},
		{"TestMDMAppleHostsDiskEncryption", testMDMAppleHostsDiskEncryption},
		{"TestMDMAppleIdPAccount", testMDMAppleIdPAccount},
		{"TestAssociateHostMDMIdPAccountFromSSO", testAssociateHostMDMIdPAccountFromSSO},
		{"TestHostMDMIdPAccountWritesReturnPrevious", testHostMDMIdPAccountWritesReturnPrevious},
		{"TestIgnoreMDMClientError", testDoNotIgnoreMDMClientError},
		{"TestDeleteMDMAppleProfilesForHost", testDeleteMDMAppleProfilesForHost},
		{"TestGetMDMAppleCommandResults", testGetMDMAppleCommandResults},
		{"TestBulkUpsertMDMAppleConfigProfiles", testBulkUpsertMDMAppleConfigProfile},
		{"TestMDMAppleBootstrapPackageCRUD", testMDMAppleBootstrapPackageCRUD},
		{"TestListMDMAppleCommands", testListMDMAppleCommands},
		{"TestMDMAppleSetupAssistant", testMDMAppleSetupAssistant},
		{"TestMDMAppleEnrollmentProfile", testMDMAppleEnrollmentProfile},
		{"TestListMDMAppleSerials", testListMDMAppleSerials},
		{"TestReconcileDuplicateDEPHostOnDelete", testReconcileDuplicateDEPHostOnDelete},
		{"TestMDMAppleDefaultSetupAssistant", testMDMAppleDefaultSetupAssistant},
		{"TestSetVerifiedMacOSProfiles", testSetVerifiedMacOSProfiles},
		{"TestMDMAppleConfigProfileHash", testMDMAppleConfigProfileHash},
		{"TestUpsertMDMAppleFleetConfigProfile", testUpsertMDMAppleFleetConfigProfile},
		{"TestMDMAppleResetEnrollment", testMDMAppleResetEnrollment},
		{"TestBootstrapPackageStatusManuallyEnrolledHosts", testBootstrapPackageStatusManuallyEnrolledHosts},
		{"TestBootstrapPackageStatusPendingMigration", testBootstrapPackageStatusPendingMigration},
		{"TestMDMAppleResetEnrollmentScimLink", testMDMAppleResetEnrollmentScimLink},
		{"TestMDMAppleResetOnReenrollment", testMDMAppleResetOnReenrollment},
		{"TestMDMAppleDeleteHostDEPAssignments", testMDMAppleDeleteHostDEPAssignments},
		{"LockUnlockWipeMacOS", testLockUnlockWipeMacOS},
		{"ScreenDEPAssignProfileSerialsForCooldown", testScreenDEPAssignProfileSerialsForCooldown},
		{"MDMAppleDDMDeclarationsToken", testMDMAppleDDMDeclarationsToken},
		{"MDMAppleCustomActivations", testMDMAppleCustomActivations},
		{"MDMAppleActivationKeepLeavesItUntouched", testMDMAppleActivationKeepLeavesItUntouched},
		{"MDMAppleBatchCustomActivations", testMDMAppleBatchCustomActivations},
		{"NewMDMAppleDeclarationSoftwareUpdateTracking", testNewMDMAppleDeclarationSoftwareUpdateTracking},
		{"SetOrUpdateMDMAppleDeclarationSoftwareUpdateTracking", testSetOrUpdateMDMAppleDeclarationSoftwareUpdateTracking},
		{"MDMAppleSetPendingDeclarationsAs", testMDMAppleSetPendingDeclarationsAs},
		{"SetOrUpdateMDMAppleDeclaration", testSetOrUpdateMDMAppleDDMDeclaration},
		{"DEPAssignmentUpdates", testMDMAppleDEPAssignmentUpdates},
		{"MDMMigrationCompletedIsSticky", testMDMMigrationCompletedIsSticky},
		{"GetHostDEPAssignmentsByHostIDs", testGetHostDEPAssignmentsByHostIDs},
		{"TestMDMConfigAsset", testMDMConfigAsset},
		{"TestMDMConfigAssetAIProviderKey", testMDMConfigAssetAIProviderKey},
		{"ListIOSAndIPadOSToRefetch", testListIOSAndIPadOSToRefetch},
		{"ListIOSAndIPadOSToRefetchBatching", testListIOSAndIPadOSToRefetchBatching},
		{"ListAppleMDMOnlyDevicesToRefetchIncludesTvOS", testListAppleMDMOnlyDevicesToRefetchIncludesTvOS},
		{"MDMAppleUpsertHostTvOS", testMDMAppleUpsertHostTvOS},
		{"HostDEPAssignmentsDeviceFamily", testHostDEPAssignmentsDeviceFamily},
		{"MDMAppleSetupAssistantTvOSProfileUUID", testMDMAppleSetupAssistantTvOSProfileUUID},
		{"MDMAppleUpsertHostMacToTvOS", testMDMAppleUpsertHostMacToTvOS},
		{"IngestMDMAppleDevicesFromDEPSyncTvOSTeam", testIngestMDMAppleDevicesFromDEPSyncTvOSTeam},
		{"ABMTokenTvOSDefaultTeam", testABMTokenTvOSDefaultTeam},
		{"MDMAppleUpsertHostIOSiPadOS", testMDMAppleUpsertHostIOSIPadOS},
		{"MDMAppleUpsertHostPersonalEnrollment", testMDMAppleUpsertHostPersonalEnrollment},
		{"MDMAppleUpsertHostPersonalEnrollmentClearsStaleVitals", testMDMAppleUpsertHostPersonalEnrollmentClearsStaleVitals},
		{"MDMAppleUpsertHostEnrolledSerial", testMDMAppleUpsertHostEnrolledSerial},
		{"NewAppleSCEPChallengeEnrolledSerial", testNewAppleSCEPChallengeEnrolledSerial},
		{"RejectAppleMDMCheckin", testRejectAppleMDMCheckin},
		{"CheckinTakesHostFromAgent", testAppleMDMCheckinTakesHostFromAgent},
		{"MDMAppleUpsertHostPersonalEnrollmentClearsStaleVitalsUUIDChange", testMDMAppleUpsertHostPersonalEnrollmentClearsStaleVitalsUUIDChange},
		{"MDMAppleUpsertHostEnrollmentTypeOnReenrollment", testMDMAppleUpsertHostEnrollmentTypeOnReenrollment},
		{"IngestMDMAppleDevicesFromDEPSyncIOSIPadOS", testIngestMDMAppleDevicesFromDEPSyncIOSIPadOS},
		{"MDMAppleProfilesOnIOSIPadOS", testMDMAppleProfilesOnIOSIPadOS},
		{"ReconcileAppleProfilesDuplicateHostUUID", testReconcileAppleProfilesDuplicateHostUUID},
		{"AppleOSUpdatesReconcile", testAppleOSUpdatesReconcile},
		{"AppleOSUpdateAssets", testAppleOSUpdateAssets},
		{"GetEnrollmentIDsWithPendingMDMAppleCommands", testGetEnrollmentIDsWithPendingMDMAppleCommands},
		{"MDMAppleBootstrapPackageWithS3", testMDMAppleBootstrapPackageWithS3},
		{"GetAndUpdateABMToken", testMDMAppleGetAndUpdateABMToken},
		{"ABMTokensTermsExpired", testMDMAppleABMTokensTermsExpired},
		{"ABMTokensTokenInvalid", testMDMAppleABMTokensTokenInvalid},
		{"TestMDMGetABMTokenOrgNamesAssociatedWithTeam", testMDMGetABMTokenOrgNamesAssociatedWithTeam},
		{"HostMDMCommands", testHostMDMCommands},
		{"HostMDMCommandsUUID", testHostMDMCommandsUUID},
		{"CleanupHostMDMCommandsQueueAware", testCleanupHostMDMCommandsQueueAware},
		{"IngestMDMAppleDeviceFromOTAEnrollment", testIngestMDMAppleDeviceFromOTAEnrollment},
		{"IngestMDMAppleDeviceFromOTAEnrollmentEnrolledSerial", testIngestMDMAppleDeviceFromOTAEnrollmentEnrolledSerial},
		{"IngestMDMAppleDeviceFromOTAEnrollmentPersonal", testIngestMDMAppleDeviceFromOTAEnrollmentPersonal},
		{"IngestMDMAppleDeviceFromOTAEnrollmentSCIMMapping", testIngestMDMAppleDeviceFromOTAEnrollmentSCIMMapping},
		{"MDMManagedSCEPCertificates", testMDMManagedSCEPCertificates},
		{"MDMManagedDigicertCertificates", testMDMManagedDigicertCertificates},
		{"MDMManagedCertificatesFollowAdoptedProfile", testMDMManagedCertificatesFollowAdoptedProfile},
		{"AppleMDMSetBatchAsyncLastSeenAt", testAppleMDMSetBatchAsyncLastSeenAt},
		{"AggregateMacOSSettingsAllPlatforms", testAggregateMacOSSettingsAllPlatforms},
		{"GetMDMAppleEnrolledDeviceDeletedFromFleet", testGetMDMAppleEnrolledDeviceDeletedFromFleet},
		{"IsMDMAppleCommandQueuedForEnrollment", testIsMDMAppleCommandQueuedForEnrollment},
		{"SetMDMAppleProfilesWithVariables", testSetMDMAppleProfilesWithVariables},
		{"GetNanoMDMEnrollmentDetails", testGetNanoMDMEnrollmentDetails},
		{"GetNanoMDMUserEnrollment", testGetNanoMDMUserEnrollment},
		{"TestDeleteMDMAppleDeclarationWithPendingInstalls", testDeleteMDMAppleDeclarationWithPendingInstalls},
		{"TestUpdateNanoMDMUserEnrollmentUsername", testUpdateNanoMDMUserEnrollmentUsername},
		{"TestLockUnlockWipeIphone", testLockUnlockWipeIphone},
		{"CancelHostMDMCommand", testCancelHostMDMCommand},
		{"RestoreCanceledLockWipeOnAck", testRestoreCanceledLockWipeOnAck},
		{"TestOrphanMDMCommandRef", testOrphanMDMCommandRef},
		{"TestGetLatestAppleMDMCommandOfType", testGetLatestAppleMDMCommandOfType},
		{"TestSetLockCommandForLostModeCheckin", testSetLockCommandForLostModeCheckin},
		{"DeviceLocation", testDeviceLocation},
		{"TestGetDEPAssignProfileExpiredCooldowns", testGetDEPAssignProfileExpiredCooldowns},
		{"TestDEPAssignProfileThrottledRetryAfter", testDEPAssignProfileThrottledRetryAfter},
		{"DeleteMDMAppleDeclarationByNameCancelsInstalls", testDeleteMDMAppleDeclarationByNameCancelsInstalls},
		{"DeleteMDMAppleConfigProfileWithPolicyAutomation", testDeleteMDMAppleConfigProfileWithPolicyAutomation},
		{"BatchSetMDMAppleDeclarationsCaseChange", testBatchSetMDMAppleDeclarationsCaseChange},
		{"CleanupStaleNanoRefetchCommands", testCleanupStaleNanoRefetchCommands},
		{"MDMTurnOffSoftDeletesMDMCertificates", testMDMTurnOffSoftDeletesMDMCertificates},
		{"HostMDMProfileOptIns", testHostMDMProfileOptIns},
		{"AppleMDMStatusRollups", testAppleMDMStatusRollups},
		{"AppleStatusRollupReconcileBatching", testAppleStatusRollupReconcileBatching},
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
	require.NotZero(t, profA.ProfileID)
	require.NotEmpty(t, profA.ProfileUUID)
	require.Equal(t, "a", string(profA.ProfileUUID[0]))
	profB, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("b", "b", 0), nil)
	require.NoError(t, err)
	require.NotZero(t, profB.ProfileID)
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
	require.NotZero(t, profATm.ProfileID)
	require.NotEmpty(t, profATm.ProfileUUID)
	require.Equal(t, "a", string(profATm.ProfileUUID[0]))
	require.NotNil(t, profATm.TeamID)
	require.Equal(t, uint(1), *profATm.TeamID)
	// create the same B profile for team 1 as Windows profile
	profBTm, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{Name: "b", TeamID: ptr.Uint(1), SyncML: []byte("<Replace></Replace>")}, nil)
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
	_, err = ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{Name: "a", TeamID: ptr.Uint(1), SyncML: []byte("<Replace></Replace>")}, nil)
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
	require.NotNil(t, err)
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
	duplicateCP.TeamID = ptr.Uint(*duplicateCP.TeamID + 1)
	newCP, err := ds.NewMDMAppleConfigProfile(ctx, duplicateCP, nil)
	require.NoError(t, err)
	checkConfigProfile(t, duplicateCP, *newCP)

	// get it back from both the deprecated ID and the uuid methods
	storedCP, err := ds.GetMDMAppleConfigProfileByDeprecatedID(ctx, newCP.ProfileID)
	require.NoError(t, err)
	checkConfigProfile(t, *newCP, *storedCP)
	require.Nil(t, storedCP.LabelsIncludeAll)
	storedCP, err = ds.GetMDMAppleConfigProfile(ctx, newCP.ProfileUUID)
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

	// get it back from both the deprecated ID and the uuid methods, labels are
	// only included in the uuid one
	prof, err := ds.GetMDMAppleConfigProfileByDeprecatedID(ctx, labelProf.ProfileID)
	require.NoError(t, err)
	require.Nil(t, prof.LabelsIncludeAll)
	prof, err = ds.GetMDMAppleConfigProfile(ctx, labelProf.ProfileUUID)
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

func generateAppleCP(name string, identifier string, teamID uint) *fleet.MDMAppleConfigProfile {
	mc := mobileconfig.Mobileconfig([]byte(name + identifier))
	return &fleet.MDMAppleConfigProfile{
		Name:         name,
		Identifier:   identifier,
		TeamID:       &teamID,
		Mobileconfig: mc,
		Scope:        fleet.PayloadScopeSystem,
	}
}

func generateWindowsCP(name string, identifier string, teamID uint) *fleet.MDMWindowsConfigProfile {
	mc := syncml.ForTestWithData([]syncml.TestCommand{
		{
			Verb:   "Add",
			LocURI: "Test/Loc/URI",
			Data:   (name + identifier),
		},
	})
	return &fleet.MDMWindowsConfigProfile{
		Name: name,

		TeamID: &teamID,
		SyncML: mc,
	}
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
	cps, err = ds.ListMDMAppleConfigProfiles(ctx, ptr.Uint(1))
	require.NoError(t, err)
	require.Len(t, cps, 1)
	checkConfigProfileWithChecksum(t, *expectedTeam1[0], *cps[0])

	// add another profile with team id 1
	cp, err = ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("another_name1", "another_identifier1", 1), nil)
	require.NoError(t, err)
	expectedTeam1 = append(expectedTeam1, cp)
	// list profiles for team id 1
	cps, err = ds.ListMDMAppleConfigProfiles(ctx, ptr.Uint(1))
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
	cps, err = ds.ListMDMAppleConfigProfiles(ctx, ptr.Uint(42))
	require.NoError(t, err)
	require.Len(t, cps, 0)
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

	// first via the deprecated ID
	initialCP := storeDummyConfigProfilesForTest(t, ds, 1)[0]
	err := ds.DeleteMDMAppleConfigProfileByDeprecatedID(ctx, initialCP.ProfileID)
	require.NoError(t, err)
	_, err = ds.GetMDMAppleConfigProfileByDeprecatedID(ctx, initialCP.ProfileID)
	require.ErrorIs(t, err, sql.ErrNoRows)

	err = ds.DeleteMDMAppleConfigProfileByDeprecatedID(ctx, initialCP.ProfileID)
	require.ErrorIs(t, err, sql.ErrNoRows)

	// next via the uuid
	initialCP = storeDummyConfigProfilesForTest(t, ds, 1)[0]
	err = ds.DeleteMDMAppleConfigProfile(ctx, initialCP.ProfileUUID)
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
	err = ds.DeleteMDMAppleDeclarationByName(ctx, ptr.Uint(1), dbDecl.Name)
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
	for i := 0; i < 2; i++ {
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

	commander, _ := createMDMAppleCommanderAndStorage(t, ds)

	for i := 0; i < numHosts; i++ {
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

func storeDummyConfigProfilesForTest(t *testing.T, ds *Datastore, howMany int) []*fleet.MDMAppleConfigProfile {
	storedCPs := make([]*fleet.MDMAppleConfigProfile, howMany)
	for i := range howMany {
		dummyMC := mobileconfig.Mobileconfig([]byte(fmt.Sprintf("DummyTestMobileconfigBytes-%d", i)))
		dummyCP := fleet.MDMAppleConfigProfile{
			Name:         fmt.Sprintf("DummyTestName-%d", i),
			Identifier:   fmt.Sprintf("DummyTestIdentifier-%d", i),
			Mobileconfig: dummyMC,
			TeamID:       nil,
		}

		ctx := t.Context()

		newCP, err := ds.NewMDMAppleConfigProfile(ctx, dummyCP, nil)
		require.NoError(t, err)
		checkConfigProfile(t, dummyCP, *newCP)
		storedCP, err := ds.GetMDMAppleConfigProfile(ctx, newCP.ProfileUUID)
		require.NoError(t, err)
		checkConfigProfile(t, *newCP, *storedCP)
		storedCPs[i] = storedCP
	}

	return storedCPs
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

	profiles, err := ds.ListMDMAppleConfigProfiles(ctx, ptr.Uint(0))
	require.NoError(t, err)
	require.Len(t, profiles, 4)

	h0, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("host0-osquery-id"),
		NodeKey:         ptr.String("host0-node-key"),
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
		OsqueryHostID:   ptr.String("host1-osquery-id"),
		NodeKey:         ptr.String("host1-node-key"),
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
	var args []interface{}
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

func TestIngestMDMAppleDevicesFromDEPSync(t *testing.T) {
	ds := CreateMySQLDS(t)
	ctx := t.Context()
	createBuiltinLabels(t, ds)

	for i := 0; i < 10; i++ {
		_, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:        fmt.Sprintf("hostname_%d", i),
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-time.Duration(i) * time.Minute),
			OsqueryHostID:   ptr.String(fmt.Sprintf("osquery-host-id_%d", i)),
			NodeKey:         ptr.String(fmt.Sprintf("node-key_%d", i)),
			UUID:            fmt.Sprintf("uuid_%d", i),
			HardwareSerial:  fmt.Sprintf("serial_%d", i),
		})
		require.NoError(t, err)
	}

	hosts := listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{}, 10)
	wantSerials := []string{}
	for _, h := range hosts {
		wantSerials = append(wantSerials, h.HardwareSerial)
	}

	// mock results incoming from depsync.Syncer
	depDevices := []godep.Device{
		{SerialNumber: "abc", Model: "MacBook Pro", OS: "OSX", OpType: "added"},                      // ingested; new serial, macOS, "added" op type
		{SerialNumber: "abc", Model: "MacBook Pro", OS: "OSX", OpType: "added"},                      // not ingested; duplicate serial
		{SerialNumber: hosts[0].HardwareSerial, Model: "MacBook Pro", OS: "OSX", OpType: "added"},    // not ingested; existing serial
		{SerialNumber: "ijk", Model: "MacBook Pro", OS: "", OpType: "added"},                         // ingested; empty OS
		{SerialNumber: "tuv", Model: "MacBook Pro", OS: "OSX", OpType: "modified"},                   // ingested; op type "modified", but new serial
		{SerialNumber: hosts[1].HardwareSerial, Model: "MacBook Pro", OS: "OSX", OpType: "modified"}, // not ingested; op type "modified", existing serial
		{SerialNumber: "xyz", Model: "MacBook Pro", OS: "OSX", OpType: "updated"},                    // not ingested; op type "updated"
		{SerialNumber: "xyz", Model: "MacBook Pro", OS: "OSX", OpType: "deleted"},                    // not ingested; op type "deleted"
		{SerialNumber: "xyz", Model: "MacBook Pro", OS: "OSX", OpType: "added"},                      // ingested; new serial, macOS, "added" op type
	}
	wantSerials = append(wantSerials, "abc", "xyz", "ijk", "tuv")

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, abmToken.ID)

	n, err := ds.IngestMDMAppleDevicesFromDEPSync(ctx, depDevices, abmToken.ID, fleet.ABDefaultTeams{})
	require.NoError(t, err)
	require.EqualValues(t, 4, n) // 4 new hosts ("abc", "xyz", "ijk", "tuv")

	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{}, len(wantSerials))
	gotSerials := []string{}
	for _, h := range hosts {
		gotSerials = append(gotSerials, h.HardwareSerial)
		if hs := h.HardwareSerial; hs == "abc" || hs == "xyz" {
			checkMDMHostRelatedTables(t, ds, h.ID, hs, "MacBook Pro")
		}
	}
	require.ElementsMatch(t, wantSerials, gotSerials)
}

func TestDEPSyncTeamAssignment(t *testing.T) {
	ds := CreateMySQLDS(t)
	ctx := t.Context()
	createBuiltinLabels(t, ds)

	depDevices := []godep.Device{
		{SerialNumber: "abc", Model: "MacBook Pro", OS: "OSX", OpType: "added"},
		{SerialNumber: "def", Model: "MacBook Pro", OS: "OSX", OpType: "added"},
	}

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, abmToken.ID)

	n, err := ds.IngestMDMAppleDevicesFromDEPSync(ctx, depDevices, abmToken.ID, fleet.ABDefaultTeams{})
	require.NoError(t, err)
	require.Equal(t, int64(2), n)

	hosts := listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{}, 2)
	for _, h := range hosts {
		require.Nil(t, h.TeamID)
	}

	// create a team
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "test team"})
	require.NoError(t, err)

	// assign the team as the default team for DEP devices
	ac, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	ac.MDM.DeprecatedAppleBMDefaultTeam = team.Name
	err = ds.SaveAppConfig(ctx, ac)
	require.NoError(t, err)

	depDevices = []godep.Device{
		{SerialNumber: "abc", Model: "MacBook Pro", OS: "OSX", OpType: "added"},
		{SerialNumber: "xyz", Model: "MacBook Pro", OS: "OSX", OpType: "added"},
	}

	n, err = ds.IngestMDMAppleDevicesFromDEPSync(ctx, depDevices, abmToken.ID, fleet.ABDefaultTeams{MacOS: team, IOS: team, IPadOS: team, TvOS: team})
	require.NoError(t, err)
	require.Equal(t, int64(1), n)

	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{}, 3)
	for _, h := range hosts {
		if h.HardwareSerial == "xyz" {
			require.EqualValues(t, team.ID, *h.TeamID)
		} else {
			require.Nil(t, h.TeamID)
		}
	}

	nonExistentTeam := &fleet.Team{ID: 8888}
	depDevices = []godep.Device{
		{SerialNumber: "jqk", Model: "MacBook Pro", OS: "OSX", OpType: "added"},
	}

	n, err = ds.IngestMDMAppleDevicesFromDEPSync(ctx, depDevices, abmToken.ID, fleet.ABDefaultTeams{MacOS: nonExistentTeam, IOS: nonExistentTeam, IPadOS: nonExistentTeam, TvOS: nonExistentTeam})
	require.NoError(t, err)
	require.EqualValues(t, n, 1)

	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{}, 4)
	for _, h := range hosts {
		if h.HardwareSerial == "jqk" {
			require.Nil(t, h.TeamID)
		}
	}
}

func TestMDMEnrollment(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"TestHostAlreadyExistsInFleet", testIngestMDMAppleHostAlreadyExistsInFleet},
		{"TestIngestAfterDEPSync", testIngestMDMAppleIngestAfterDEPSync},
		{"TestBeforeDEPSync", testIngestMDMAppleCheckinBeforeDEPSync},
		{"TestMultipleIngest", testIngestMDMAppleCheckinMultipleIngest},
		{"TestCheckOut", testUpdateHostTablesOnMDMUnenroll},
		{"TestNonDarwinHostAlreadyExistsInFleet", testIngestMDMNonDarwinHostAlreadyExistsInFleet},
		{"TestPreserveDisplayNameAfterFleetdEnroll", testPreserveDisplayNameAfterFleetdEnroll},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)
			createBuiltinLabels(t, ds)

			c.fn(t, ds)
		})
	}
}

func testIngestMDMAppleHostAlreadyExistsInFleet(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	testSerial := "test-serial"
	testUUID := "test-uuid"

	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:        "test-host-name",
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("1337"),
		NodeKey:         ptr.String("1337"),
		UUID:            testUUID,
		HardwareSerial:  testSerial,
		Platform:        "darwin",
	})
	require.NoError(t, err)
	err = ds.SetOrUpdateMDMData(ctx, host.ID, false, false, "https://fleetdm.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	hosts := listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{}, 1)
	require.Equal(t, testSerial, hosts[0].HardwareSerial)
	require.Equal(t, testUUID, hosts[0].UUID)

	err = ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID:           testUUID,
		HardwareSerial: testSerial,
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{}, 1)
	require.Equal(t, testSerial, hosts[0].HardwareSerial)
	require.Equal(t, testUUID, hosts[0].UUID)
}

func testIngestMDMNonDarwinHostAlreadyExistsInFleet(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	testSerial := "test-serial"
	testUUID := "test-uuid"

	// this cannot happen for real, but it tests the host-matching logic in that
	// even if the host does match on serial number, it is not used as matching
	// host because it is not a macOS (darwin) platform host.
	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:        "test-host-name",
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("1337"),
		NodeKey:         ptr.String("1337"),
		UUID:            testUUID,
		HardwareSerial:  testSerial,
		Platform:        "linux",
	})
	require.NoError(t, err)
	err = ds.SetOrUpdateMDMData(ctx, host.ID, false, false, "https://fleetdm.com", true, "Fleet MDM", "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	hosts := listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{}, 1)
	require.Equal(t, testSerial, hosts[0].HardwareSerial)
	require.Equal(t, testUUID, hosts[0].UUID)

	err = ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID:           testUUID,
		HardwareSerial: testSerial,
		Platform:       "darwin",
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{}, 2)
	// a new host was created with the provided uuid/serial and darwin as platform
	require.Equal(t, testSerial, hosts[0].HardwareSerial)
	require.Equal(t, testUUID, hosts[0].UUID)
	require.Equal(t, testSerial, hosts[1].HardwareSerial)
	require.Equal(t, testUUID, hosts[1].UUID)
	id0, id1 := hosts[0].ID, hosts[1].ID
	platform0, platform1 := hosts[0].Platform, hosts[1].Platform
	require.NotEqual(t, id0, id1)
	require.NotEqual(t, platform0, platform1)
	require.ElementsMatch(t, []string{"darwin", "linux"}, []string{platform0, platform1})
}

// testPreserveDisplayNameAfterFleetdEnroll verifies that when a host has
// already enrolled via fleetd (and host_display_names was populated with the
// accurate computer/host name), a subsequent MDM enrollment does NOT overwrite
// the existing display name. This ensures the mdm_enrolled and fleet_enrolled
// activities show the same name for the same host.
func testPreserveDisplayNameAfterFleetdEnroll(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	testSerial := "test-serial"
	testUUID := "test-uuid"
	fleetdDisplayName := "Foobar's MacBook Pro"

	// Simulate fleetd enrollment: host exists with an accurate computer_name
	// and host_display_names has the corresponding good display name.
	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:        "foobar.local",
		ComputerName:    fleetdDisplayName,
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("osquery-id"),
		NodeKey:         ptr.String("node-key"),
		UUID:            testUUID,
		HardwareSerial:  testSerial,
		HardwareModel:   "MacBookPro18,1",
		Platform:        "darwin",
	})
	require.NoError(t, err)

	var displayName string
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &displayName,
		`SELECT display_name FROM host_display_names WHERE host_id = ?`, host.ID))
	require.Equal(t, fleetdDisplayName, displayName)

	// Now the host enrolls via MDM (e.g., manual MDM enrollment via downloaded
	// profile). MDMAppleUpsertHost is called via the Apple Authenticate flow.
	// The mdmHost struct from the MDM checkin does not carry computer_name, so
	// without preservation the display name would be overwritten with
	// "model (serial)" or similar.
	err = ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID:           testUUID,
		HardwareSerial: testSerial,
		HardwareModel:  "MacBookPro18,1",
		Platform:       "darwin",
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &displayName,
		`SELECT display_name FROM host_display_names WHERE host_id = ?`, host.ID))
	require.Equal(t, fleetdDisplayName, displayName,
		"MDM enrollment must not overwrite a display name previously set by fleetd")

	// Repeat for the OTA enrollment path which goes through createHostFromMDMDB.
	_, err = ds.IngestMDMAppleDeviceFromOTAEnrollment(ctx, nil, "",
		fleet.MDMAppleMachineInfo{Serial: testSerial, UDID: testUUID, Product: "MacBookPro18,1"}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &displayName,
		`SELECT display_name FROM host_display_names WHERE host_id = ?`, host.ID))
	require.Equal(t, fleetdDisplayName, displayName,
		"OTA MDM enrollment must not overwrite a display name previously set by fleetd")
}

func testIngestMDMAppleIngestAfterDEPSync(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	testSerial := "test-serial"
	testUUID := "test-uuid"
	testModel := "MacBook Pro"

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, abmToken.ID)

	// simulate a host that is first ingested via DEP (e.g., the device was added via Apple Business)
	n, err := ds.IngestMDMAppleDevicesFromDEPSync(ctx, []godep.Device{
		{SerialNumber: testSerial, Model: testModel, OS: "OSX", OpType: "added"},
	}, abmToken.ID, fleet.ABDefaultTeams{})
	require.NoError(t, err)
	require.Equal(t, int64(1), n)

	hosts := listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{}, 1)
	// hosts that are first ingested via DEP will have a serial number but not a UUID because UUID
	// is not available from the DEP sync endpoint
	require.Equal(t, testSerial, hosts[0].HardwareSerial)
	require.Equal(t, "", hosts[0].UUID)
	checkMDMHostRelatedTables(t, ds, hosts[0].ID, testSerial, testModel)

	// now simulate the initial MDM checkin by that same host
	err = ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID:           testUUID,
		HardwareSerial: testSerial,
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{}, 1)
	require.Equal(t, testSerial, hosts[0].HardwareSerial)
	require.Equal(t, testUUID, hosts[0].UUID)
	checkMDMHostRelatedTables(t, ds, hosts[0].ID, testSerial, testModel)
}

func testIngestMDMAppleCheckinBeforeDEPSync(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	testSerial := "test-serial"
	testUUID := "test-uuid"
	testModel := "MacBook Pro"

	// ingest host on initial mdm checkin
	err := ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID:           testUUID,
		HardwareSerial: testSerial,
		HardwareModel:  testModel,
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	hosts := listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{}, 1)
	require.Equal(t, testSerial, hosts[0].HardwareSerial)
	require.Equal(t, testUUID, hosts[0].UUID)
	checkMDMHostRelatedTables(t, ds, hosts[0].ID, testSerial, testModel)

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, abmToken.ID)

	// no effect if same host appears in DEP sync
	n, err := ds.IngestMDMAppleDevicesFromDEPSync(ctx, []godep.Device{
		{SerialNumber: testSerial, Model: testModel, OS: "OSX", OpType: "added"},
	}, abmToken.ID, fleet.ABDefaultTeams{})
	require.NoError(t, err)
	require.Equal(t, int64(0), n)

	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{}, 1)
	require.Equal(t, testSerial, hosts[0].HardwareSerial)
	require.Equal(t, testUUID, hosts[0].UUID)
	checkMDMHostRelatedTables(t, ds, hosts[0].ID, testSerial, testModel)
}

func testIngestMDMAppleCheckinMultipleIngest(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	testSerial := "test-serial"
	testUUID := "test-uuid"

	err := ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID:           testUUID,
		HardwareSerial: testSerial,
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	hosts := listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{}, 1)
	require.Equal(t, testSerial, hosts[0].HardwareSerial)
	require.Equal(t, testUUID, hosts[0].UUID)

	// duplicate Authenticate request has no effect
	err = ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID:           testUUID,
		HardwareSerial: testSerial,
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{}, 1)
	require.Equal(t, testSerial, hosts[0].HardwareSerial)
	require.Equal(t, testUUID, hosts[0].UUID)
}

func testUpdateHostTablesOnMDMUnenroll(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	testSerial := "test-serial"
	testUUID := "test-uuid"
	err := ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID:           testUUID,
		HardwareSerial: testSerial,
		Platform:       "darwin",
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	profiles := []*fleet.MDMAppleConfigProfile{
		configProfileForTest(t, "N1", "I1", "z"),
	}

	err = ds.BulkUpsertMDMAppleHostProfiles(
		ctx, []*fleet.MDMAppleBulkUpsertHostProfilePayload{
			{
				ProfileUUID:       profiles[0].ProfileUUID,
				ProfileIdentifier: profiles[0].Identifier,
				ProfileName:       profiles[0].Name,
				HostUUID:          testUUID,
				Status:            &fleet.MDMDeliveryVerifying,
				OperationType:     fleet.MDMOperationTypeInstall,
				CommandUUID:       "command-uuid",
				Checksum:          []byte("csum"),
				Scope:             fleet.PayloadScopeSystem,
			},
		},
	)
	require.NoError(t, err)

	hostProfs, err := ds.GetHostMDMAppleProfiles(ctx, testUUID)
	require.NoError(t, err)
	require.Len(t, hostProfs, len(profiles))

	var hostID uint
	err = sqlx.GetContext(ctx, ds.reader(ctx), &hostID, `SELECT id  FROM hosts WHERE uuid = ?`, testUUID)
	require.NoError(t, err)
	_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, &fleet.Host{ID: hostID}, "asdf", "", nil)
	require.NoError(t, err)

	key, err := ds.GetHostDiskEncryptionKey(ctx, hostID)
	require.NoError(t, err)
	require.NotNil(t, key)

	// check that an entry in host_mdm exists
	var count int
	err = sqlx.GetContext(ctx, ds.reader(ctx), &count, `SELECT COUNT(*) FROM host_mdm WHERE host_id = (SELECT id FROM hosts WHERE uuid = ?)`, testUUID)
	require.NoError(t, err)
	require.Equal(t, 1, count)

	_, _, err = ds.MDMTurnOff(ctx, testUUID)
	require.NoError(t, err)

	err = sqlx.GetContext(ctx, ds.reader(ctx), &count, `SELECT COUNT(*) FROM host_mdm WHERE host_id = ?`, testUUID)
	require.NoError(t, err)
	require.Equal(t, 0, count)

	hostProfs, err = ds.GetHostMDMAppleProfiles(ctx, testUUID)
	require.NoError(t, err)
	require.Empty(t, hostProfs)
	key, err = ds.GetHostDiskEncryptionKey(ctx, hostID)
	require.NoError(t, err)
	require.NotNil(t, key)

	// A mobile host's Google names are queued for unmark.
	iosUUID, googleName := "test-ios-uuid", "devices/d1/deviceUsers/a"
	require.NoError(t, ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID:           iosUUID,
		HardwareSerial: "test-ios-serial",
		Platform:       "ios",
	}, fleet.PersonalEnrollmentTypeNone))
	require.NoError(t, ds.RecordGoogleConditionalAccessRegistration(ctx, iosUUID, "C02cajzvg", []string{googleName}))
	_, _, err = ds.MDMTurnOff(ctx, iosUUID)
	require.NoError(t, err)
	require.Equal(t, map[string]fleet.GoogleConditionalAccessDeviceUserState{
		googleName: fleet.GoogleConditionalAccessDeviceUserUnmanaging,
	}, googleDeviceUserStates(t, ds, iosUUID))
}

func expectAppleProfiles(
	t *testing.T,
	ds *Datastore,
	tmID *uint,
	want []*fleet.MDMAppleConfigProfile,
) map[string]string {
	if tmID == nil {
		tmID = ptr.Uint(0)
	}
	// don't use ds.ListMDMAppleConfigProfiles as it leaves out
	// fleet-managed profiles.
	var got []*fleet.MDMAppleConfigProfile
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		ctx := t.Context()
		return sqlx.SelectContext(ctx, q, &got, `SELECT * FROM mdm_apple_configuration_profiles WHERE team_id = ?`, tmID)
	})

	// create map of expected profiles keyed by identifier
	wantMap := make(map[string]*fleet.MDMAppleConfigProfile, len(want))
	for _, cp := range want {
		wantMap[cp.Identifier] = cp
	}

	// compare only the fields we care about, and build the resulting map of
	// profile identifier as key to profile UUID as value
	m := make(map[string]string)
	for _, gotp := range got {
		m[gotp.Identifier] = gotp.ProfileUUID
		if gotp.TeamID != nil && *gotp.TeamID == 0 {
			gotp.TeamID = nil
		}

		// ProfileID is non-zero (auto-increment), but otherwise we don't care
		// about it for test assertions.
		require.NotZero(t, gotp.ProfileID)
		gotp.ProfileID = 0

		// ProfileUUID is non-empty and starts with "a", but otherwise we don't
		// care about it for test assertions.
		require.NotEmpty(t, gotp.ProfileUUID)
		require.True(t, strings.HasPrefix(gotp.ProfileUUID, "a"))
		gotp.ProfileUUID = ""

		gotp.CreatedAt = time.Time{}
		gotp.SecretsUpdatedAt = nil

		// if an expected uploaded_at timestamp is provided for this profile, keep
		// its value, otherwise clear it as we don't care about asserting its
		// value.
		if wantp := wantMap[gotp.Identifier]; wantp == nil || wantp.UploadedAt.IsZero() {
			gotp.UploadedAt = time.Time{}
		}
	}
	// order is not guaranteed
	require.ElementsMatch(t, want, got)
	return m
}

func expectAppleDeclarations(
	t *testing.T,
	ds *Datastore,
	tmID *uint,
	want []*fleet.MDMAppleDeclaration,
) map[string]string {
	if tmID == nil {
		tmID = ptr.Uint(0)
	}

	ctx := t.Context()
	var gotUUIDs []string
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(ctx, q, &gotUUIDs,
			`SELECT declaration_uuid FROM mdm_apple_declarations WHERE team_id = ?`,
			tmID)
	})

	// load each declaration, this will also load its labels
	var got []*fleet.MDMAppleDeclaration
	for _, declUUID := range gotUUIDs {
		decl, err := ds.GetMDMAppleDeclaration(ctx, declUUID)
		require.NoError(t, err)
		got = append(got, decl)
	}
	// create map of expected declarations keyed by identifier
	wantMap := make(map[string]*fleet.MDMAppleDeclaration, len(want))
	for _, cp := range want {
		wantMap[cp.Identifier] = cp
	}

	JSONRemarshal := func(bytes []byte) ([]byte, error) {
		var ifce interface{}
		err := json.Unmarshal(bytes, &ifce)
		if err != nil {
			return nil, err
		}
		return json.Marshal(ifce)
	}

	jsonMustMarshal := func(v any) string {
		b, err := json.Marshal(v)
		require.NoError(t, err)
		return string(b)
	}

	// compare only the fields we care about, and build the resulting map of
	// declaration identifier as key to declaration UUID as value
	m := make(map[string]string)
	for _, gotD := range got {

		wantD := wantMap[gotD.Identifier]

		m[gotD.Identifier] = gotD.DeclarationUUID
		if gotD.TeamID != nil && *gotD.TeamID == 0 {
			gotD.TeamID = nil
		}

		// DeclarationUUID is non-empty and starts with "d", but otherwise we don't
		// care about it for test assertions.
		require.NotEmpty(t, gotD.DeclarationUUID)
		require.True(t, strings.HasPrefix(gotD.DeclarationUUID, fleet.MDMAppleDeclarationUUIDPrefix))
		gotD.DeclarationUUID = ""
		gotD.Token = "" // don't care about md5checksum here

		gotD.CreatedAt = time.Time{}

		gotBytes, err := JSONRemarshal(gotD.RawJSON)
		require.NoError(t, err)

		wantBytes, err := JSONRemarshal(wantD.RawJSON)
		require.NoError(t, err)

		require.Equal(t, wantBytes, gotBytes)

		// if an expected uploaded_at timestamp is provided for this declaration, keep
		// its value, otherwise clear it as we don't care about asserting its
		// value.
		if wantD.UploadedAt.IsZero() {
			gotD.UploadedAt = time.Time{}
		}

		require.Equal(t, wantD.Name, gotD.Name)
		require.Equal(t, wantD.Identifier, gotD.Identifier)

		// for labels, only care about ID and Name (the exclude, require all
		// fields, etc. are reflected by the field that contains the label)
		require.Equal(t, jsonMustMarshal(wantD.LabelsIncludeAll), jsonMustMarshal(gotD.LabelsIncludeAll))
		require.Equal(t, jsonMustMarshal(wantD.LabelsIncludeAny), jsonMustMarshal(gotD.LabelsIncludeAny))
		require.Equal(t, jsonMustMarshal(wantD.LabelsExcludeAny), jsonMustMarshal(gotD.LabelsExcludeAny))
	}
	return m
}

func testBatchSetMDMAppleProfiles(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	applyAndExpect := func(newSet []*fleet.MDMAppleConfigProfile, tmID *uint, want []*fleet.MDMAppleConfigProfile) map[string]string {
		err := ds.BatchSetMDMAppleProfiles(ctx, tmID, newSet)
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
	}, ptr.Uint(1), []*fleet.MDMAppleConfigProfile{
		withTeamID(configProfileForTest(t, "N1", "I1", "a"), 1),
	})
	profTm1I1 := getProfileByTeamAndIdentifier(ptr.Uint(1), "I1")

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
	}, ptr.Uint(1), []*fleet.MDMAppleConfigProfile{
		withUploadedAt(withTeamID(configProfileForTest(t, "N1", "I1", "a"), 1), profTm1I1.UploadedAt),
		withTeamID(configProfileForTest(t, "N2", "I2", "b"), 1),
	})
	// identifier for N1-I1 is unchanged
	require.Equal(t, mTm1["I1"], mTm1b["I1"])
	profTm1I2 := getProfileByTeamAndIdentifier(ptr.Uint(1), "I2")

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
	}, ptr.Uint(1), []*fleet.MDMAppleConfigProfile{
		withTeamID(configProfileForTest(t, "N1", "I1", "z"), 1),
		withUploadedAt(withTeamID(configProfileForTest(t, "N2", "I2", "b"), 1), profTm1I2.UploadedAt),
		withTeamID(configProfileForTest(t, "N3", "I3", "c"), 1),
	})
	// identifier for N1-I1 is unchanged
	require.Equal(t, mTm1b["I1"], mTm1c["I1"])
	// identifier for N2-I2 is unchanged
	require.Equal(t, mTm1b["I2"], mTm1c["I2"])

	profTm1I1c := getProfileByTeamAndIdentifier(ptr.Uint(1), "I1")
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
	applyAndExpect(nil, ptr.Uint(1), nil)

	// simulate profiles being added by fleet
	fleetProfiles := []*fleet.MDMAppleConfigProfile{}
	expectFleetProfiles := []*fleet.MDMAppleConfigProfile{}
	for fp := range mobileconfig.FleetPayloadIdentifiers() {
		fleetProfiles = append(fleetProfiles, configProfileForTest(t, fp, fp, fp))
		expectFleetProfiles = append(expectFleetProfiles, withTeamID(configProfileForTest(t, fp, fp, fp), 1))
	}

	applyAndExpect(fleetProfiles, nil, fleetProfiles)
	applyAndExpect(fleetProfiles, ptr.Uint(1), expectFleetProfiles)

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
	}, ptr.Uint(1), append([]*fleet.MDMAppleConfigProfile{
		withTeamID(configProfileForTest(t, "N1", "I1", "a"), 1),
		withTeamID(configProfileForTest(t, "N2", "I2", "b"), 1),
	}, expectFleetProfiles...))

	// cleaning profiles still leaves the profile managed by Fleet
	applyAndExpect(nil, nil, fleetProfiles)
	applyAndExpect(nil, ptr.Uint(1), expectFleetProfiles)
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
		require.NoError(t, ds.BatchSetMDMAppleProfiles(ctx, nil, profs))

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
	require.NoError(t, ds.BatchSetMDMAppleProfiles(ctx, nil, []*fleet.MDMAppleConfigProfile{prof}))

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
	require.NoError(t, ds.BatchSetMDMAppleProfiles(ctx, nil, []*fleet.MDMAppleConfigProfile{prof}))

	rows = loadRows()
	require.Len(t, rows, 1, "stale broken row was not cleared")
	require.NotNil(t, rows[0].LabelID)
	require.Equal(t, labelY.ID, *rows[0].LabelID)
	require.Equal(t, labelY.Name, rows[0].LabelName)
	require.False(t, rows[0].Exclude)
}

func configProfileBytesForTest(name, identifier, uuid string) []byte {
	return []byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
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
</dict>
</plist>
`, name, identifier, uuid))
}

// If the label name starts with "exclude-", the label is considered an "exclude-any". If it starts
// with "include-any", it is considered an "include-any". Otherwise it is an "include-all".
func configProfileForTest(t *testing.T, name, identifier, uuid string, labels ...*fleet.Label) *fleet.MDMAppleConfigProfile {
	return scopedConfigProfileForTest(t, name, identifier, uuid, fleet.PayloadScopeSystem, labels...)
}

func scopedConfigProfileForTest(t *testing.T, name, identifier, uuid string, scope fleet.PayloadScope, labels ...*fleet.Label) *fleet.MDMAppleConfigProfile {
	prof := configProfileBytesForTest(name, identifier, uuid)
	cp, err := fleet.NewMDMAppleConfigProfile(prof, nil)
	cp.Identifier = identifier
	cp.Name = name
	cp.Scope = scope
	require.NoError(t, err)
	sum := md5.Sum(prof) // nolint:gosec // used only to hash for efficient comparisons
	cp.Checksum = sum[:]

	for _, lbl := range labels {
		switch {
		case strings.HasPrefix(lbl.Name, "exclude-"):
			cp.LabelsExcludeAny = append(cp.LabelsExcludeAny, fleet.ConfigurationProfileLabel{LabelName: lbl.Name, LabelID: lbl.ID})
		case strings.HasPrefix(lbl.Name, "include-any-"):
			cp.LabelsIncludeAny = append(cp.LabelsIncludeAny, fleet.ConfigurationProfileLabel{LabelName: lbl.Name, LabelID: lbl.ID})
		default:
			cp.LabelsIncludeAll = append(cp.LabelsIncludeAll, fleet.ConfigurationProfileLabel{LabelName: lbl.Name, LabelID: lbl.ID})
		}
	}

	return cp
}

// if the label name starts with "exclude-", the label is considered an "exclude-any", otherwise
// it is an "include-all".
func declForTest(name, identifier, payloadContent string, labels ...*fleet.Label) *fleet.MDMAppleDeclaration {
	tmpl := `{
		"Type": "com.apple.configuration.decl%s",
		"Identifier": "com.fleet.config%s",
		"Payload": {
			"ServiceType": "com.apple.service%s"
		}
	}`

	declBytes := []byte(fmt.Sprintf(tmpl, identifier, identifier, payloadContent))

	decl := &fleet.MDMAppleDeclaration{
		RawJSON:    declBytes,
		Identifier: fmt.Sprintf("com.fleet.config%s", identifier),
		Name:       name,
	}

	for _, l := range labels {
		switch {
		case strings.HasPrefix(l.Name, "exclude-"):
			decl.LabelsExcludeAny = append(decl.LabelsExcludeAny, fleet.ConfigurationProfileLabel{LabelName: l.Name, LabelID: l.ID})
		case strings.HasPrefix(l.Name, "inclany-"):
			decl.LabelsIncludeAny = append(decl.LabelsIncludeAny, fleet.ConfigurationProfileLabel{LabelName: l.Name, LabelID: l.ID})
		default:
			decl.LabelsIncludeAll = append(decl.LabelsIncludeAll, fleet.ConfigurationProfileLabel{LabelName: l.Name, LabelID: l.ID})
		}
	}

	return decl
}

func teamConfigProfileForTest(t *testing.T, name, identifier, uuid string, teamID uint) *fleet.MDMAppleConfigProfile {
	prof := configProfileBytesForTest(name, identifier, uuid)
	cp, err := fleet.NewMDMAppleConfigProfile(configProfileBytesForTest(name, identifier, uuid), &teamID)
	require.NoError(t, err)
	sum := md5.Sum(prof) // nolint:gosec // used only to hash for efficient comparisons
	cp.Checksum = sum[:]
	return cp
}

// checkMDMHostRelatedTables checks that rows are inserted for new MDM hosts in
// each of host_display_names, host_seen_times, and label_membership. Note that
// related tables records for pre-existing hosts are created outside of the MDM
// enrollment flows so they are not checked in some tests above (e.g.,
// testIngestMDMAppleHostAlreadyExistsInFleet)
func checkMDMHostRelatedTables(t *testing.T, ds *Datastore, hostID uint, expectedSerial string, expectedModel string) {
	var displayName string
	err := sqlx.GetContext(t.Context(), ds.reader(t.Context()), &displayName, `SELECT display_name FROM host_display_names WHERE host_id = ?`, hostID)
	require.NoError(t, err)
	require.Equal(t, fmt.Sprintf("%s (%s)", expectedModel, expectedSerial), displayName)

	var labelsOK []bool
	err = sqlx.SelectContext(t.Context(), ds.reader(t.Context()), &labelsOK, `SELECT 1 FROM label_membership WHERE host_id = ?`, hostID)
	require.NoError(t, err)
	require.Len(t, labelsOK, 2)
	require.True(t, labelsOK[0])
	require.True(t, labelsOK[1])

	appCfg, err := ds.AppConfig(t.Context())
	require.NoError(t, err)
	var hmdm fleet.HostMDM
	err = sqlx.GetContext(t.Context(), ds.reader(t.Context()), &hmdm, `SELECT host_id, server_url, mdm_id FROM host_mdm WHERE host_id = ?`, hostID)
	require.NoError(t, err)
	require.Equal(t, hostID, hmdm.HostID)
	serverURL, err := apple_mdm.ResolveAppleMDMURL(appCfg.ServerSettings.ServerURL)
	require.NoError(t, err)
	require.Equal(t, serverURL, hmdm.ServerURL)
	require.NotEmpty(t, hmdm.MDMID)

	var mdmSolution fleet.MDMSolution
	err = sqlx.GetContext(t.Context(), ds.reader(t.Context()), &mdmSolution, `SELECT name, server_url FROM mobile_device_management_solutions WHERE id = ?`, hmdm.MDMID)
	require.NoError(t, err)
	require.Equal(t, fleet.WellKnownMDMFleet, mdmSolution.Name)
	require.Equal(t, serverURL, mdmSolution.ServerURL)
}

func testGetMDMAppleProfilesContents(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	profiles := []*fleet.MDMAppleConfigProfile{
		configProfileForTest(t, "N1", "I1", "z"),
		configProfileForTest(t, "N2", "I2", "b"),
		configProfileForTest(t, "N3", "I3", "c"),
	}
	err := ds.BatchSetMDMAppleProfiles(ctx, nil, profiles)
	require.NoError(t, err)

	profiles, err = ds.ListMDMAppleConfigProfiles(ctx, ptr.Uint(0))
	require.NoError(t, err)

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

// createBuiltinLabels creates entries for "All Hosts" and "macOS" labels, which are assumed to be
// extant for MDM flows
func createBuiltinLabels(t *testing.T, ds *Datastore) {
	// Labels are deleted when truncating tables in between tests.
	// We need to delete the iOS/iPadOS/tvOS labels because these are created on a table migration,
	// and also we want to keep their indexes higher than "All Hosts" and "macOS" (to not break existing tests).
	_, err := ds.writer(t.Context()).Exec(`
		DELETE FROM labels WHERE name IN ('iOS', 'iPadOS', 'tvOS')`,
	)
	require.NoError(t, err)

	for _, name := range []string{"All Hosts", "macOS", fleet.BuiltinLabelIOS, fleet.BuiltinLabelIPadOS, fleet.BuiltinLabelTvOS} {
		_, err = ds.writer(t.Context()).Exec(`
			INSERT INTO labels (name, description, query, platform, label_type)
			VALUES (?, '', '', '', ?)`,
			name, fleet.LabelTypeBuiltIn,
		)
		require.NoError(t, err)
	}
}

func nanoEnrollAndSetHostMDMData(t *testing.T, ds *Datastore, host *fleet.Host, withUser bool) {
	ctx := t.Context()
	ac, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	expectedMDMServerURL, err := apple_mdm.ResolveAppleEnrollMDMURL(ac.ServerSettings.ServerURL)
	require.NoError(t, err)
	nanoEnroll(t, ds, host, withUser)
	err = ds.SetOrUpdateMDMData(ctx, host.ID, false, true, expectedMDMServerURL, true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
}

func nanoEnrollUserDeviceAndSetHostMDMData(t *testing.T, ds *Datastore, host *fleet.Host) {
	ctx := t.Context()
	ac, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	expectedMDMServerURL, err := apple_mdm.ResolveAppleEnrollMDMURL(ac.ServerSettings.ServerURL)
	require.NoError(t, err)
	nanoEnrollUserDevice(t, ds, host)
	err = ds.SetOrUpdateMDMData(ctx, host.ID, false, true, expectedMDMServerURL, true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
}

// Creates a "User Enrollment (Device)" enrollment for a given host simulating a BYOD account-driven
// user enrollment device.
func nanoEnrollUserDevice(t *testing.T, ds *Datastore, host *fleet.Host) {
	_, err := ds.writer(t.Context()).Exec(`INSERT INTO nano_devices (id, serial_number, authenticate, platform, enroll_team_id) VALUES (?, NULLIF(?, ''), 'test', ?, ?)`, host.UUID, host.UUID, host.Platform, host.TeamID)
	require.NoError(t, err)

	_, err = ds.writer(t.Context()).Exec(
		`
INSERT INTO nano_enrollments
	(id, device_id, user_id, type, topic, push_magic, token_hex, token_update_tally)
VALUES
	(?, ?, ?, ?, ?, ?, ?, ?)`,
		host.UUID,
		host.UUID,
		nil,
		"User Enrollment (Device)",
		host.UUID+".topic",
		host.UUID+".magic",
		host.UUID,
		1,
	)
	require.NoError(t, err)

	setNanoSeenTime(t, ds, host.UUID, time.Now().Add(-2*time.Second).Truncate(time.Second))
}

// setNanoSeenTime upserts the MDM check-in seen time for an enrollment id.
func setNanoSeenTime(t *testing.T, ds *Datastore, enrollmentID string, seenTime time.Time) {
	_, err := ds.writer(t.Context()).Exec(
		`INSERT INTO nano_seen_times (id, seen_time) VALUES (?, ?) ON DUPLICATE KEY UPDATE seen_time = VALUES(seen_time)`,
		enrollmentID, seenTime,
	)
	require.NoError(t, err)
}

func nanoEnroll(t *testing.T, ds *Datastore, host *fleet.Host, withUser bool) {
	_, err := ds.writer(t.Context()).Exec(`INSERT INTO nano_devices (id, serial_number, authenticate, platform, enroll_team_id) VALUES (?, NULLIF(?, ''), 'test', ?, ?)`, host.UUID, host.HardwareSerial, host.Platform, host.TeamID)
	require.NoError(t, err)

	_, err = ds.writer(t.Context()).Exec(
		`
INSERT INTO nano_enrollments
	(id, device_id, user_id, type, topic, push_magic, token_hex, token_update_tally)
VALUES
	(?, ?, ?, ?, ?, ?, ?, ?)`,
		host.UUID,
		host.UUID,
		nil,
		"Device",
		host.UUID+".topic",
		host.UUID+".magic",
		host.UUID,
		1,
	)
	require.NoError(t, err)

	setNanoSeenTime(t, ds, host.UUID, time.Now().Add(-2*time.Second).Truncate(time.Second))

	if withUser {
		nanoEnrollUserOnly(t, ds, host)
	}
}

const (
	nanoenroll_username        = "alice"
	nanoenroll_useruuid_prefix = "useruuid-"
)

func nanoEnrollUserOnly(t *testing.T, ds *Datastore, host *fleet.Host) {
	// Nano userIDs are a combination of the host UUID and a user UUID from the system. We will set
	// it to something predictable here so tests can assert on the behavior
	userID := host.UUID + ":" + nanoenroll_useruuid_prefix + host.UUID

	_, err := ds.writer(t.Context()).Exec(
		`
INSERT INTO nano_users
	(id, device_id, user_short_name, user_long_name)
VALUES
	(?, ?, ?, ?)`,
		userID,
		host.UUID,
		"alice",
		"alice "+userID,
	)
	require.NoError(t, err)

	_, err = ds.writer(t.Context()).Exec(
		`
INSERT INTO nano_enrollments
	(id, device_id, user_id, type, topic, push_magic, token_hex)
VALUES
	(?, ?, ?, ?, ?, ?, ?)`,
		userID,
		host.UUID,
		userID,
		"User",
		host.UUID+".topic",
		host.UUID+".magic",
		host.UUID,
	)
	require.NoError(t, err)

	setNanoSeenTime(t, ds, userID, time.Now().Add(-2*time.Second).Truncate(time.Second))
}

func upsertHostCPs(
	hosts []*fleet.Host,
	profiles []*fleet.MDMAppleConfigProfile,
	opType fleet.MDMOperationType,
	status *fleet.MDMDeliveryStatus,
	ctx context.Context,
	ds *Datastore,
	t *testing.T,
) {
	upserts := []*fleet.MDMAppleBulkUpsertHostProfilePayload{}
	for _, h := range hosts {
		for _, cp := range profiles {
			csum := []byte("csum")
			if cp.Checksum != nil {
				csum = cp.Checksum
			}
			payload := fleet.MDMAppleBulkUpsertHostProfilePayload{
				ProfileUUID:       cp.ProfileUUID,
				ProfileIdentifier: cp.Identifier,
				ProfileName:       cp.Name,
				HostUUID:          h.UUID,
				CommandUUID:       "",
				OperationType:     opType,
				Status:            status,
				Checksum:          csum,
				Scope:             fleet.PayloadScopeSystem,
			}
			upserts = append(upserts, &payload)
		}
	}
	err := ds.BulkUpsertMDMAppleHostProfiles(ctx, upserts)
	require.NoError(t, err)
}

func testAggregateMacOSSettingsStatusWithFileVault(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	enableMacOSDiskEncryptionForTest(t, ds, nil)

	checkListHosts := func(status fleet.OSSettingsStatus, teamID *uint, expected []*fleet.Host) bool {
		expectedIDs := []uint{}
		for _, h := range expected {
			expectedIDs = append(expectedIDs, h.ID)
		}

		gotHosts, err := ds.ListHosts(
			ctx,
			fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String("admin")}},
			fleet.HostListOptions{MacOSSettingsFilter: status, TeamFilter: teamID},
		)
		gotIDs := []uint{}
		for _, h := range gotHosts {
			gotIDs = append(gotIDs, h.ID)
		}

		return assert.NoError(t, err) &&
			assert.Len(t, gotHosts, len(expected)) &&
			assert.ElementsMatch(t, expectedIDs, gotIDs)
	}

	var hosts []*fleet.Host
	for i := 0; i < 10; i++ {
		h := test.NewHost(t, ds, fmt.Sprintf("foo.local.%d", i), "1.1.1.1",
			fmt.Sprintf("%d", i), fmt.Sprintf("%d", i), time.Now())
		hosts = append(hosts, h)
		nanoEnrollAndSetHostMDMData(t, ds, h, false)
	}

	// create somes config profiles for no team
	var noTeamCPs []*fleet.MDMAppleConfigProfile
	for i := 0; i < 10; i++ {
		cp, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP(fmt.Sprintf("name%d", i), fmt.Sprintf("identifier%d", i), 0), nil)
		require.NoError(t, err)
		noTeamCPs = append(noTeamCPs, cp)
	}
	// add filevault profile for no team
	fvNoTeam, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("filevault", "com.fleetdm.fleet.mdm.filevault", 0), nil)
	require.NoError(t, err)

	// upsert all host profiles with nil status, counts all as pending
	upsertHostCPs(hosts, append(noTeamCPs, fvNoTeam), fleet.MDMOperationTypeInstall, nil, ctx, ds, t)
	res, err := ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts), res.Pending)
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(0), res.Verified)

	// upsert all but filevault to verifying
	upsertHostCPs(hosts, noTeamCPs, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerifying, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts), res.Pending) // still pending because filevault not installed
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(0), res.Verified)

	// upsert all but filevault to verified
	upsertHostCPs(hosts, noTeamCPs, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerified, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts), res.Pending) // still pending because filevault not installed
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(0), res.Verified)

	// upsert filevault to pending
	upsertHostCPs(hosts, []*fleet.MDMAppleConfigProfile{fvNoTeam}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryPending, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts), res.Pending) // still pending because filevault pending
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(0), res.Verified)

	upsertHostCPs(hosts, []*fleet.MDMAppleConfigProfile{fvNoTeam}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerifying, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts), res.Pending) // still pending because no disk encryption key
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(0), res.Verified)

	_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, hosts[0], "foo", "", nil)
	require.NoError(t, err)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	// hosts still pending because disk encryption key decryptable is not set
	require.EqualValues(t, len(hosts)-1, res.Pending)
	require.Equal(t, uint(0), res.Failed)
	// one host is verifying because the disk is encrypted and we're verifying the key
	require.Equal(t, uint(1), res.Verifying)
	require.Equal(t, uint(0), res.Verified)

	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{hosts[0].ID}, false, time.Now().Add(1*time.Hour))
	require.NoError(t, err)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts), res.Pending) // still pending because disk encryption key decryptable is false
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(0), res.Verified)

	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{hosts[0].ID}, true, time.Now().Add(1*time.Hour))
	require.NoError(t, err)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts)-1, res.Pending)
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(1), res.Verifying) // hosts[0] now has filevault fully enforced but not verified
	require.Equal(t, uint(0), res.Verified)

	// upsert hosts[0] filevault to verified
	require.NoError(t, apple_mdm.VerifyHostMDMProfiles(ctx, ds, hosts[0], profilesByIdentifier([]*fleet.HostMacOSProfile{{Identifier: fvNoTeam.Identifier, DisplayName: fvNoTeam.Name, InstallDate: time.Now()}})))
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts)-1, res.Pending)
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(1), res.Verified) // hosts[0] now has filevault fully enforced and verified

	_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, hosts[1], "bar", "", nil)
	require.NoError(t, err)
	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{hosts[1].ID}, false, time.Now().Add(1*time.Hour))
	require.NoError(t, err)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts)-1, res.Pending) // hosts[1] still pending because disk encryption key decryptable is false
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(1), res.Verified)

	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{hosts[1].ID}, true, time.Now().Add(1*time.Hour))
	require.NoError(t, err)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts)-2, res.Pending)
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(1), res.Verifying) // hosts[1] now has filevault fully enforced
	require.Equal(t, uint(1), res.Verified)

	// check that list hosts by status matches summary
	require.True(t, checkListHosts(fleet.OSSettingsPending, nil, hosts[2:]))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, nil, hosts[1:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, nil, hosts[0:1]))

	// create a team
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "test"})
	require.NoError(t, err)
	enableMacOSDiskEncryptionForTest(t, ds, &team.ID)

	// add hosts[9] to team
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{hosts[9].ID}))
	require.NoError(t, err)

	// remove profiles from hosts[9]
	upsertHostCPs(hosts[9:10], append(noTeamCPs, fvNoTeam), fleet.MDMOperationTypeRemove, &fleet.MDMDeliveryVerifying, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, &team.ID)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, uint(0), res.Pending)
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying) // remove operations aren't currently subject to verification and only pending/failed removals are counted in summary
	require.Equal(t, uint(0), res.Verified)

	// create somes config profiles for team
	var teamCPs []*fleet.MDMAppleConfigProfile
	for i := 0; i < 2; i++ {
		cp, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP(fmt.Sprintf("name%d", i), fmt.Sprintf("identifier%d", i), team.ID), nil)
		require.NoError(t, err)
		teamCPs = append(teamCPs, cp)
	}
	// add filevault profile for team
	fvTeam, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP(fleetmdm.FleetFileVaultProfileName, mobileconfig.FleetFileVaultPayloadIdentifier, team.ID), nil)
	require.NoError(t, err)

	upsertHostCPs(hosts[9:10], append(teamCPs, fvTeam), fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerifying, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, &team.ID)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, uint(1), res.Pending) // hosts[9] is pending because it has no disk encryption key
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(0), res.Verified)

	_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, hosts[9], "baz", "", nil)
	require.NoError(t, err)
	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{hosts[9].ID}, true, time.Now().Add(1*time.Hour))
	require.NoError(t, err)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, &team.ID)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, uint(0), res.Pending)
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(1), res.Verifying) // hosts[9] now has filevault fully enforced but still verifying
	require.Equal(t, uint(0), res.Verified)

	// check that list hosts by status matches summary
	require.True(t, checkListHosts(fleet.OSSettingsPending, &team.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, &team.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, &team.ID, hosts[9:10]))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, &team.ID, []*fleet.Host{}))

	upsertHostCPs(hosts[9:10], append(teamCPs, fvTeam), fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerified, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, &team.ID)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, uint(0), res.Pending)
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(1), res.Verified) // hosts[9] now has filevault fully enforced and verified

	// set decryptable to false for hosts[9]
	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{hosts[9].ID}, false, time.Now().Add(1*time.Hour))
	require.NoError(t, err)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, &team.ID)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, uint(1), res.Pending) // hosts[9] is pending because it has no disk encryption key even though it was previously verified
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(0), res.Verified)

	// check that list hosts by status matches summary
	require.True(t, checkListHosts(fleet.OSSettingsPending, &team.ID, hosts[9:10]))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, &team.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, &team.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, &team.ID, []*fleet.Host{}))

	// set decryptable back to true for hosts[9]
	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{hosts[9].ID}, true, time.Now().Add(1*time.Hour))
	require.NoError(t, err)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, &team.ID)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, uint(0), res.Pending)
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(1), res.Verified) // hosts[9] goes back to verified

	// check that list hosts by status matches summary
	require.True(t, checkListHosts(fleet.OSSettingsPending, &team.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, &team.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, &team.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, &team.ID, hosts[9:10]))
}

func testMDMAppleHostsProfilesStatus(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	checkFilterHostsByMacOSSettings := func(status fleet.OSSettingsStatus, teamID *uint, expected []*fleet.Host) bool {
		expectedIDs := []uint{}
		for _, h := range expected {
			expectedIDs = append(expectedIDs, h.ID)
		}

		// check that list hosts by macos settings status matches summary
		gotHosts, err := ds.ListHosts(ctx, fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String("admin")}}, fleet.HostListOptions{MacOSSettingsFilter: status, TeamFilter: teamID})
		gotIDs := []uint{}
		for _, h := range gotHosts {
			gotIDs = append(gotIDs, h.ID)
		}

		return assert.NoError(t, err) && assert.Len(t, gotHosts, len(expected)) && assert.ElementsMatch(t, expectedIDs, gotIDs)
	}

	// check that list hosts by os settings status matches summary
	checkFilterHostsByOSSettings := func(status fleet.OSSettingsStatus, teamID *uint, expected []*fleet.Host) bool {
		expectedIDs := []uint{}
		for _, h := range expected {
			expectedIDs = append(expectedIDs, h.ID)
		}

		gotHosts, err := ds.ListHosts(ctx, fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String("admin")}}, fleet.HostListOptions{OSSettingsFilter: status, TeamFilter: teamID})
		gotIDs := []uint{}
		for _, h := range gotHosts {
			gotIDs = append(gotIDs, h.ID)
		}

		return assert.NoError(t, err) && assert.Len(t, gotHosts, len(expected)) && assert.ElementsMatch(t, expectedIDs, gotIDs)
	}

	checkListHosts := func(status fleet.OSSettingsStatus, teamID *uint, expected []*fleet.Host) bool {
		return checkFilterHostsByMacOSSettings(status, teamID, expected) && checkFilterHostsByOSSettings(status, teamID, expected)
	}

	var hosts []*fleet.Host
	for i := 0; i < 10; i++ {
		h := test.NewHost(t, ds, fmt.Sprintf("foo.local.%d", i), "1.1.1.1",
			fmt.Sprintf("%d", i), fmt.Sprintf("%d", i), time.Now())
		hosts = append(hosts, h)
		nanoEnrollAndSetHostMDMData(t, ds, h, false)
	}

	// create somes config profiles for no team
	var noTeamCPs []*fleet.MDMAppleConfigProfile
	for i := 0; i < 10; i++ {
		cp, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP(fmt.Sprintf("name%d", i), fmt.Sprintf("identifier%d", i), 0), nil)
		require.NoError(t, err)
		noTeamCPs = append(noTeamCPs, cp)
	}

	// all hosts nil status (pending install) for all profiles
	upsertHostCPs(hosts, noTeamCPs, fleet.MDMOperationTypeInstall, nil, ctx, ds, t)
	res, err := ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts), res.Pending) // each host only counts once
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(0), res.Verified)
	require.True(t, checkListHosts(fleet.OSSettingsPending, nil, hosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsPending, ptr.Uint(0), hosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, ptr.Uint(0), []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, ptr.Uint(0), []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, ptr.Uint(0), []*fleet.Host{}))

	// all hosts pending install of all profiles
	upsertHostCPs(hosts, noTeamCPs, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryPending, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts), res.Pending) // each host only counts once
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(0), res.Verified)
	require.True(t, checkListHosts(fleet.OSSettingsPending, nil, hosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsPending, ptr.Uint(0), hosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, ptr.Uint(0), []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, ptr.Uint(0), []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, ptr.Uint(0), []*fleet.Host{}))

	// hosts[0] and hosts[1] failed one profile
	upsertHostCPs(hosts[0:2], noTeamCPs[0:1], fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryFailed, ctx, ds, t)
	// hosts[0] and hosts[1] have one profile pending as nil
	upsertHostCPs(hosts[0:2], noTeamCPs[3:4], fleet.MDMOperationTypeInstall, nil, ctx, ds, t)
	// hosts[0] also failed another profile
	upsertHostCPs(hosts[0:1], noTeamCPs[1:2], fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryFailed, ctx, ds, t)
	// hosts[4] has all profiles reported as nil (pending)
	upsertHostCPs(hosts[4:5], noTeamCPs, fleet.MDMOperationTypeInstall, nil, ctx, ds, t)
	// hosts[5] has one profile reported as nil (pending)
	upsertHostCPs(hosts[5:6], noTeamCPs[0:1], fleet.MDMOperationTypeInstall, nil, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil) // get summary for profiles with no team
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts)-2, res.Pending) // two hosts are failing at least one profile (hosts[0] and hosts[1])
	require.Equal(t, uint(2), res.Failed)             // only count one failure per host (hosts[0] failed two profiles but only counts once)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(0), res.Verified)
	require.True(t, checkListHosts(fleet.OSSettingsPending, nil, hosts[2:]))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, nil, hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsPending, ptr.Uint(0), hosts[2:]))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, ptr.Uint(0), hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, ptr.Uint(0), []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, ptr.Uint(0), []*fleet.Host{}))

	// hosts[0:3] installed a third profile
	upsertHostCPs(hosts[0:3], noTeamCPs[2:3], fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerifying, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil) // get summary for profiles with no team
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts)-2, res.Pending) // no change
	require.Equal(t, uint(2), res.Failed)             // no change
	require.Equal(t, uint(0), res.Verifying)          // no change, host must apply all profiles count as latest
	require.Equal(t, uint(0), res.Verified)
	require.True(t, checkListHosts(fleet.OSSettingsPending, nil, hosts[2:]))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, nil, hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsPending, ptr.Uint(0), hosts[2:]))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, ptr.Uint(0), hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, ptr.Uint(0), []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, ptr.Uint(0), []*fleet.Host{}))

	// hosts[6] deletes all its profiles
	tx, err := ds.writer(ctx).BeginTxx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, ds.deleteMDMOSCustomSettingsForHost(ctx, tx, hosts[6].UUID, "darwin"))
	require.NoError(t, tx.Commit())
	pendingHosts := hosts[2:6:6]
	pendingHosts = append(pendingHosts, hosts[7:]...)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil) // get summary for profiles with no team
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts)-3, res.Pending) // hosts[6] not reported here anymore
	require.Equal(t, uint(2), res.Failed)             // no change
	require.Equal(t, uint(0), res.Verifying)          // no change, host must apply all profiles count as latest
	require.Equal(t, uint(0), res.Verified)
	require.True(t, checkListHosts(fleet.OSSettingsPending, nil, pendingHosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, nil, hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsPending, ptr.Uint(0), pendingHosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, ptr.Uint(0), hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, ptr.Uint(0), []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, ptr.Uint(0), []*fleet.Host{}))

	// hosts[9] installed all profiles but one is with status nil (pending)
	upsertHostCPs(hosts[9:10], noTeamCPs[:9], fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerifying, ctx, ds, t)
	upsertHostCPs(hosts[9:10], noTeamCPs[9:10], fleet.MDMOperationTypeInstall, nil, ctx, ds, t)
	pendingHosts = hosts[2:6:6]
	pendingHosts = append(pendingHosts, hosts[7:]...)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil) // get summary for profiles with no team
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts)-3, res.Pending) // hosts[6] not reported here anymore, hosts[9] still pending
	require.Equal(t, uint(2), res.Failed)             // no change
	require.Equal(t, uint(0), res.Verifying)          // no change, host must apply all profiles count as latest
	require.Equal(t, uint(0), res.Verified)
	require.True(t, checkListHosts(fleet.OSSettingsPending, nil, pendingHosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, nil, hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsPending, ptr.Uint(0), pendingHosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, ptr.Uint(0), hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, ptr.Uint(0), []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, ptr.Uint(0), []*fleet.Host{}))

	// hosts[9] installed all profiles
	upsertHostCPs(hosts[9:10], noTeamCPs, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerifying, ctx, ds, t)
	pendingHosts = hosts[2:6:6]
	pendingHosts = append(pendingHosts, hosts[7:9]...)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil) // get summary for profiles with no team
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts)-4, res.Pending) // subtract hosts[6 and 9] from pending
	require.Equal(t, uint(2), res.Failed)             // no change
	require.Equal(t, uint(1), res.Verifying)          // add one host that has installed all profiles
	require.Equal(t, uint(0), res.Verified)
	require.True(t, checkListHosts(fleet.OSSettingsPending, nil, pendingHosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, nil, hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, nil, hosts[9:10]))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsPending, ptr.Uint(0), pendingHosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, ptr.Uint(0), hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, ptr.Uint(0), hosts[9:10]))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, ptr.Uint(0), []*fleet.Host{}))

	// create a team
	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "rocket"})
	require.NoError(t, err)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, &tm.ID) // get summary new team
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, uint(0), res.Pending)   // no profiles yet
	require.Equal(t, uint(0), res.Failed)    // no profiles yet
	require.Equal(t, uint(0), res.Verifying) // no profiles yet
	require.Equal(t, uint(0), res.Verified)  // no profiles yet
	require.True(t, checkListHosts(fleet.OSSettingsPending, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, &tm.ID, []*fleet.Host{}))

	// transfer hosts[9] to new team
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&tm.ID, []uint{hosts[9].ID}))
	require.NoError(t, err)
	// remove all no team profiles from hosts[9]
	upsertHostCPs(hosts[9:10], noTeamCPs, fleet.MDMOperationTypeRemove, &fleet.MDMDeliveryPending, ctx, ds, t)

	res, err = ds.GetMDMAppleProfilesSummary(ctx, nil) // get summary for profiles with no team
	require.NoError(t, err)
	require.NotNil(t, res)
	pendingHosts = hosts[2:6:6]
	pendingHosts = append(pendingHosts, hosts[7:9]...)
	require.EqualValues(t, len(hosts)-4, res.Pending) // hosts[9] is still not pending, transferred to team
	require.Equal(t, uint(2), res.Failed)             // no change
	require.Equal(t, uint(0), res.Verifying)          // hosts[9] was transferred so this is now zero
	require.True(t, checkListHosts(fleet.OSSettingsPending, nil, pendingHosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, nil, hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsPending, ptr.Uint(0), pendingHosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, ptr.Uint(0), hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, ptr.Uint(0), []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, ptr.Uint(0), []*fleet.Host{}))

	res, err = ds.GetMDMAppleProfilesSummary(ctx, &tm.ID) // get summary for new team
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, uint(1), res.Pending) // hosts[9] is pending removal of old profiles
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(0), res.Verified)
	require.True(t, checkListHosts(fleet.OSSettingsPending, &tm.ID, hosts[9:10]))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, &tm.ID, []*fleet.Host{}))

	// create somes config profiles for the new team
	var teamCPs []*fleet.MDMAppleConfigProfile
	for i := 0; i < 10; i++ {
		cp, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP(fmt.Sprintf("name%d", i), fmt.Sprintf("identifier%d", i), tm.ID), nil)
		require.NoError(t, err)
		teamCPs = append(teamCPs, cp)
	}

	// install all team profiles on hosts[9]
	upsertHostCPs(hosts[9:10], teamCPs, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerifying, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, &tm.ID)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, uint(1), res.Pending) // hosts[9] is still pending removal of old profiles
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(0), res.Verified)
	require.True(t, checkListHosts(fleet.OSSettingsPending, &tm.ID, hosts[9:10]))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, &tm.ID, []*fleet.Host{}))

	// hosts[9] successfully removed old profiles
	upsertHostCPs(hosts[9:10], noTeamCPs, fleet.MDMOperationTypeRemove, &fleet.MDMDeliveryVerifying, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, &tm.ID)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, uint(0), res.Pending)
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(1), res.Verifying) // hosts[9] is verifying all new profiles
	require.Equal(t, uint(0), res.Verified)
	require.True(t, checkListHosts(fleet.OSSettingsPending, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, &tm.ID, hosts[9:10]))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, &tm.ID, []*fleet.Host{}))

	// verify one profile on hosts[9]
	upsertHostCPs(hosts[9:10], teamCPs[0:1], fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerified, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, &tm.ID)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, uint(0), res.Pending)
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(1), res.Verifying) // hosts[9] is still verifying other profiles
	require.Equal(t, uint(0), res.Verified)
	require.True(t, checkListHosts(fleet.OSSettingsPending, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, &tm.ID, hosts[9:10]))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, &tm.ID, []*fleet.Host{}))

	// verify the other profiles on hosts[9]
	upsertHostCPs(hosts[9:10], teamCPs[1:], fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerified, ctx, ds, t)
	res, err = ds.GetMDMAppleProfilesSummary(ctx, &tm.ID)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, uint(0), res.Pending)
	require.Equal(t, uint(0), res.Failed)
	require.Equal(t, uint(0), res.Verifying)
	require.Equal(t, uint(1), res.Verified) // hosts[9] is all verified
	require.True(t, checkListHosts(fleet.OSSettingsPending, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, &tm.ID, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, &tm.ID, hosts[9:10]))

	// confirm no changes in summary for profiles with no team
	res, err = ds.GetMDMAppleProfilesSummary(ctx, ptr.Uint(0)) // team id zero represents no team
	require.NoError(t, err)
	require.NotNil(t, res)
	pendingHosts = hosts[2:6:6]
	pendingHosts = append(pendingHosts, hosts[7:9]...)
	require.EqualValues(t, len(hosts)-4, res.Pending) // subtract two failed hosts, one without profiles and hosts[9] transferred
	require.Equal(t, uint(2), res.Failed)             // two failed hosts
	require.Equal(t, uint(0), res.Verifying)          // hosts[9] transferred to new team so is not counted under no team
	require.Equal(t, uint(0), res.Verified)
	require.True(t, checkListHosts(fleet.OSSettingsPending, nil, pendingHosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, nil, hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, nil, []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsPending, ptr.Uint(0), pendingHosts))
	require.True(t, checkListHosts(fleet.OSSettingsFailed, ptr.Uint(0), hosts[0:2]))
	require.True(t, checkListHosts(fleet.OSSettingsVerifying, ptr.Uint(0), []*fleet.Host{}))
	require.True(t, checkListHosts(fleet.OSSettingsVerified, ptr.Uint(0), []*fleet.Host{}))
}

func testMDMAppleIdPAccount(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	acc1 := &fleet.MDMIdPAccount{
		Username: "email1@example.com",
		Email:    "email1@example.com",
		Fullname: "John Doe",
	}

	acc2 := &fleet.MDMIdPAccount{
		Username: "email2@example.com",
		Email:    "email2@example.com",
		Fullname: "Jane Doe",
	}

	err := ds.InsertMDMIdPAccount(ctx, acc1)
	require.NoError(t, err)

	// try to instert the same account
	err = ds.InsertMDMIdPAccount(ctx, acc1)
	require.NoError(t, err)

	out, err := ds.GetMDMIdPAccountByEmail(ctx, acc1.Email)
	require.NoError(t, err)
	// update the acc UUID
	acc1.UUID = out.UUID
	require.Equal(t, acc1, out)

	err = ds.InsertMDMIdPAccount(ctx, acc2)
	require.NoError(t, err)

	out, err = ds.GetMDMIdPAccountByEmail(ctx, acc2.Email)
	require.NoError(t, err)
	// update the acc UUID
	acc2.UUID = out.UUID
	require.Equal(t, acc2, out)

	var nfe fleet.NotFoundError
	out, err = ds.GetMDMIdPAccountByEmail(ctx, "bad@email.com")
	require.ErrorAs(t, err, &nfe)
	require.Nil(t, out)

	out, err = ds.GetMDMIdPAccountByUUID(ctx, acc1.UUID)
	require.NoError(t, err)
	require.Equal(t, acc1, out)

	out, err = ds.GetMDMIdPAccountByUUID(ctx, "BAD-TOKEN")
	require.ErrorAs(t, err, &nfe)
	require.Nil(t, out)

	host1, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("host1-osquery-id"),
		NodeKey:         ptr.String("host1-node-key"),
		UUID:            "host1-test-mdm-profiles",
		Hostname:        "hostname1",
	})
	require.NoError(t, err)

	host2, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("host2-osquery-id"),
		NodeKey:         ptr.String("host2-node-key"),
		UUID:            "host2-test-mdm-profiles",
		Hostname:        "hostname2",
	})
	require.NoError(t, err)

	idpAccounts, err := ds.GetMDMIdPAccountsByHostUUIDs(ctx, []string{host1.UUID, host2.UUID})
	require.NoError(t, err)
	require.Len(t, idpAccounts, 0)

	// Get account by UUID should also return nothing
	idpAccount, err := ds.GetMDMIdPAccountByHostUUID(ctx, host1.UUID)
	require.NoError(t, err)
	require.Nil(t, idpAccount)

	_, err = ds.AssociateHostMDMIdPAccount(ctx, host1.UUID, acc1.UUID)
	require.NoError(t, err)

	_, err = ds.AssociateHostMDMIdPAccount(ctx, host2.UUID, acc2.UUID)
	require.NoError(t, err)

	idpAccounts, err = ds.GetMDMIdPAccountsByHostUUIDs(ctx, []string{host1.UUID, host2.UUID})
	require.NoError(t, err)
	require.Len(t, idpAccounts, 2)
	require.Equal(t, *acc1, *idpAccounts[host1.UUID])
	require.Equal(t, *acc2, *idpAccounts[host2.UUID])

	idpAccount, err = ds.GetMDMIdPAccountByHostUUID(ctx, host1.UUID)
	require.NoError(t, err)
	require.NotNil(t, idpAccount)
	require.Equal(t, *acc1, *idpAccount)
}

func testAssociateHostMDMIdPAccountFromSSO(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	acc1 := &fleet.MDMIdPAccount{Username: "sso1@example.com", Email: "sso1@example.com", Fullname: "One"}
	acc2 := &fleet.MDMIdPAccount{Username: "sso2@example.com", Email: "sso2@example.com", Fullname: "Two"}
	require.NoError(t, ds.InsertMDMIdPAccount(ctx, acc1))
	require.NoError(t, ds.InsertMDMIdPAccount(ctx, acc2))
	acc1, err := ds.GetMDMIdPAccountByEmail(ctx, acc1.Email)
	require.NoError(t, err)
	acc2, err = ds.GetMDMIdPAccountByEmail(ctx, acc2.Email)
	require.NoError(t, err)

	host := newTestHostWithPlatform(t, ds, "sso-binding-host", "ubuntu", nil)

	// First binding: nothing to report as replaced.
	previous, err := ds.AssociateHostMDMIdPAccountFromSSO(ctx, host.UUID, acc1.UUID, true)
	require.NoError(t, err)
	require.Empty(t, previous)

	bound, err := ds.GetMDMIdPAccountByHostUUID(ctx, host.UUID)
	require.NoError(t, err)
	require.NotNil(t, bound)
	require.Equal(t, acc1.UUID, bound.UUID)

	// Insert-if-absent leaves the existing binding alone and reports it.
	previous, err = ds.AssociateHostMDMIdPAccountFromSSO(ctx, host.UUID, acc2.UUID, false)
	require.NoError(t, err)
	require.Equal(t, acc1.UUID, previous)

	bound, err = ds.GetMDMIdPAccountByHostUUID(ctx, host.UUID)
	require.NoError(t, err)
	require.NotNil(t, bound)
	require.Equal(t, acc1.UUID, bound.UUID)

	// Replacing does overwrite, and still reports what it replaced.
	previous, err = ds.AssociateHostMDMIdPAccountFromSSO(ctx, host.UUID, acc2.UUID, true)
	require.NoError(t, err)
	require.Equal(t, acc1.UUID, previous)

	bound, err = ds.GetMDMIdPAccountByHostUUID(ctx, host.UUID)
	require.NoError(t, err)
	require.NotNil(t, bound)
	require.Equal(t, acc2.UUID, bound.UUID)

	// Insert-if-absent on a host with no binding still writes one.
	other := newTestHostWithPlatform(t, ds, "sso-binding-host-2", "ubuntu", nil)
	previous, err = ds.AssociateHostMDMIdPAccountFromSSO(ctx, other.UUID, acc1.UUID, false)
	require.NoError(t, err)
	require.Empty(t, previous)

	bound, err = ds.GetMDMIdPAccountByHostUUID(ctx, other.UUID)
	require.NoError(t, err)
	require.NotNil(t, bound)
	require.Equal(t, acc1.UUID, bound.UUID)
}

func testHostMDMIdPAccountWritesReturnPrevious(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	newAcct := func(email string) *fleet.MDMIdPAccount {
		require.NoError(t, ds.InsertMDMIdPAccount(ctx, &fleet.MDMIdPAccount{Username: email, Email: email}))
		acct, err := ds.GetMDMIdPAccountByEmail(ctx, email)
		require.NoError(t, err)
		return acct
	}
	acc1, acc2 := newAcct("prev1@example.com"), newAcct("prev2@example.com")

	requireLinked := func(hostUUID, want string) {
		t.Helper()
		got, err := ds.GetMDMIdPAccountByHostUUID(ctx, hostUUID)
		require.NoError(t, err)
		if want == "" {
			require.Nil(t, got)
			return
		}
		require.NotNil(t, got)
		require.Equal(t, want, got.UUID)
	}

	t.Run("enroll ref", func(t *testing.T) {
		mi := &fleet.MDMAppleMachineInfo{UDID: uuid.NewString()}
		for _, step := range []struct {
			ref, wantPrevious string
		}{
			{"", ""},               // nothing to remove
			{acc1.UUID, ""},        // first link
			{acc1.UUID, acc1.UUID}, // same account again
			{acc2.UUID, acc1.UUID}, // replaced
			{"", acc2.UUID},        // removed
			{"", ""},               // already removed
		} {
			_, previous, err := ds.ReconcileMDMAppleEnrollRef(ctx, step.ref, mi)
			require.NoError(t, err)
			require.Equal(t, step.wantPrevious, previous, "ref %q", step.ref)
			requireLinked(mi.UDID, step.ref)
		}
	})

	t.Run("associate", func(t *testing.T) {
		hostUUID := newTestHostWithPlatform(t, ds, "prev-associate-host", "android", nil).UUID
		previous, err := ds.AssociateHostMDMIdPAccount(ctx, hostUUID, acc1.UUID)
		require.NoError(t, err)
		require.Empty(t, previous)
		previous, err = ds.AssociateHostMDMIdPAccount(ctx, hostUUID, acc2.UUID)
		require.NoError(t, err)
		require.Equal(t, acc1.UUID, previous)
		requireLinked(hostUUID, acc2.UUID)
	})

	t.Run("ota", func(t *testing.T) {
		mi := fleet.MDMAppleMachineInfo{UDID: uuid.NewString(), Serial: "OTA-PREV-1", Product: "MacBookPro16,1"}
		previous, err := ds.IngestMDMAppleDeviceFromOTAEnrollment(ctx, nil, acc1.UUID, mi, fleet.PersonalEnrollmentTypeNone)
		require.NoError(t, err)
		require.Empty(t, previous)
		previous, err = ds.IngestMDMAppleDeviceFromOTAEnrollment(ctx, nil, acc2.UUID, mi, fleet.PersonalEnrollmentTypeNone)
		require.NoError(t, err)
		require.Equal(t, acc1.UUID, previous)
		previous, err = ds.IngestMDMAppleDeviceFromOTAEnrollment(ctx, nil, "", mi, fleet.PersonalEnrollmentTypeNone)
		require.NoError(t, err)
		require.Equal(t, acc2.UUID, previous)
		requireLinked(mi.UDID, "")
	})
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

func testDeleteMDMAppleProfilesForHost(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	h, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("host0-osquery-id"),
		NodeKey:         ptr.String("host0-node-key"),
		UUID:            "host0-test-mdm-profiles",
		Hostname:        "hostname0",
	})
	require.NoError(t, err)

	require.NoError(t, ds.BulkUpsertMDMAppleHostProfiles(ctx, []*fleet.MDMAppleBulkUpsertHostProfilePayload{{
		ProfileUUID:       "a" + uuid.NewString(),
		ProfileIdentifier: "p1",
		ProfileName:       "name1",
		HostUUID:          h.UUID,
		CommandUUID:       "c1",
		OperationType:     fleet.MDMOperationTypeRemove,
		Status:            &fleet.MDMDeliveryPending,
		Checksum:          []byte("csum"),
		Scope:             fleet.PayloadScopeSystem,
	}}))

	gotProfs, err := ds.GetHostMDMAppleProfiles(ctx, h.UUID)
	require.NoError(t, err)
	require.Len(t, gotProfs, 1)

	tx, err := ds.writer(ctx).BeginTxx(ctx, nil)
	require.NoError(t, err)
	require.NoError(t, ds.deleteMDMOSCustomSettingsForHost(ctx, tx, h.UUID, "darwin"))
	require.NoError(t, tx.Commit())
	require.NoError(t, err)
	gotProfs, err = ds.GetHostMDMAppleProfiles(ctx, h.UUID)
	require.NoError(t, err)
	require.Nil(t, gotProfs)
}

func createDiskEncryptionRecord(ctx context.Context, ds *Datastore, t *testing.T, host *fleet.Host, key string, decryptable bool,
	threshold time.Time,
) {
	_, err := ds.SetOrUpdateHostDiskEncryptionKey(ctx, host, key, "", nil)
	require.NoError(t, err)
	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{host.ID}, decryptable, threshold)
	require.NoError(t, err)
}

func TestInsertABMTokenDuplicateOrg(t *testing.T) {
	ds := CreateMySQLDS(t)
	ctx := t.Context()

	_, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "Acme", EncryptedToken: []byte(uuid.NewString()), RenewAt: time.Now().Add(24 * time.Hour)})
	require.NoError(t, err)

	// a duplicate org surfaces as a typed conflict, not the raw driver error
	_, err = ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "Acme", EncryptedToken: []byte(uuid.NewString()), RenewAt: time.Now().Add(24 * time.Hour)})
	require.Error(t, err)
	var conflict *fleet.ConflictError
	require.ErrorAs(t, err, &conflict)
	require.Contains(t, err.Error(), "Acme")
	require.NotContains(t, err.Error(), "Duplicate entry")

	var mysqlErr *mysql.MySQLError
	require.NotErrorAs(t, err, &mysqlErr, "raw driver error must not reach the caller")
}

// enableMacOSDiskEncryptionForTest turns on both macOS disk encryption settings
// for no team (teamID nil) or the given fleet. A FileVault profile is only
// delivered while one is on; without them a delivered one is awaiting removal.
func enableMacOSDiskEncryptionForTest(t *testing.T, ds *Datastore, teamID *uint) {
	ctx := context.Background()
	if teamID != nil {
		tm, err := ds.TeamWithExtras(ctx, *teamID)
		require.NoError(t, err)
		tm.Config.MDM.MacOSSettings.EnableDiskEncryption = optjson.SetBool(true)
		tm.Config.MDM.MacOSSettings.EnableEscrowDiskEncryptionKey = optjson.SetBool(true)
		_, err = ds.SaveTeam(ctx, tm)
		require.NoError(t, err)
		return
	}

	ac, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	prev := ac.MDM.MacOSSettings
	ac.MDM.MacOSSettings.EnableDiskEncryption = optjson.SetBool(true)
	ac.MDM.MacOSSettings.EnableEscrowDiskEncryptionKey = optjson.SetBool(true)
	require.NoError(t, ds.SaveAppConfig(ctx, ac))
	t.Cleanup(func() {
		ac, err := ds.AppConfig(ctx)
		require.NoError(t, err)
		ac.MDM.MacOSSettings = prev
		require.NoError(t, ds.SaveAppConfig(ctx, ac))
	})
}

func TestMDMAppleFileVaultSummary(t *testing.T) {
	ds := CreateMySQLDS(t)
	ctx := t.Context()
	enableMacOSDiskEncryptionForTest(t, ds, nil)

	// 10 new hosts
	var hosts []*fleet.Host
	for i := 0; i < 7; i++ {
		h := test.NewHost(t, ds, fmt.Sprintf("foo.local.%d", i), "1.1.1.1",
			fmt.Sprintf("%d", i), fmt.Sprintf("%d", i), time.Now())
		nanoEnrollUserDeviceAndSetHostMDMData(t, ds, h)
		hosts = append(hosts, h)
	}

	hostCountEncryptionStatus := func(status fleet.DiskEncryptionStatus, teamID *uint) int {
		gotHosts, err := ds.ListHosts(
			ctx,
			fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}},
			fleet.HostListOptions{OSSettingsDiskEncryptionFilter: status, TeamFilter: teamID},
		)
		require.NoError(t, err)
		return len(gotHosts)
	}

	// no teams tests =====
	noTeamFVProfile, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP(fleetmdm.FleetFileVaultProfileName, mobileconfig.FleetFileVaultPayloadIdentifier, 0), nil)
	require.NoError(t, err)

	// verifying status
	verifyingHost := hosts[0]
	upsertHostCPs(
		[]*fleet.Host{verifyingHost},
		[]*fleet.MDMAppleConfigProfile{noTeamFVProfile},
		fleet.MDMOperationTypeInstall,
		&fleet.MDMDeliveryVerifying,
		ctx, ds, t,
	)
	oneMinuteAfterThreshold := time.Now().Add(+1 * time.Minute)
	createDiskEncryptionRecord(ctx, ds, t, verifyingHost, "key-1", true, oneMinuteAfterThreshold)

	fvProfileSummary, err := ds.GetMDMAppleFileVaultSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(1), fvProfileSummary.Verifying)
	require.Equal(t, uint(0), fvProfileSummary.Verified)
	require.Equal(t, uint(0), fvProfileSummary.ActionRequired)
	require.Equal(t, uint(0), fvProfileSummary.Enforcing)
	require.Equal(t, uint(0), fvProfileSummary.Failed)
	require.Equal(t, uint(0), fvProfileSummary.RemovingEnforcement)
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionVerifying, nil))

	allProfilesSummary, err := ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(0), allProfilesSummary.Pending)
	require.Equal(t, uint(0), allProfilesSummary.Failed)
	require.Equal(t, uint(1), allProfilesSummary.Verifying)
	require.Equal(t, uint(0), allProfilesSummary.Verified)
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionVerifying, nil))

	// action required status
	requiredActionHost := hosts[1]
	upsertHostCPs(
		[]*fleet.Host{requiredActionHost},
		[]*fleet.MDMAppleConfigProfile{noTeamFVProfile},
		fleet.MDMOperationTypeInstall,
		&fleet.MDMDeliveryVerifying, ctx, ds, t,
	)
	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{requiredActionHost.ID}, false, oneMinuteAfterThreshold)
	require.NoError(t, err)

	fvProfileSummary, err = ds.GetMDMAppleFileVaultSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(1), fvProfileSummary.Verifying)
	require.Equal(t, uint(0), fvProfileSummary.Verified)
	require.Equal(t, uint(1), fvProfileSummary.ActionRequired)
	require.Equal(t, uint(0), fvProfileSummary.Enforcing)
	require.Equal(t, uint(0), fvProfileSummary.Failed)
	require.Equal(t, uint(0), fvProfileSummary.RemovingEnforcement)
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionVerifying, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionActionRequired, nil))

	allProfilesSummary, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(1), allProfilesSummary.Pending)
	require.Equal(t, uint(0), allProfilesSummary.Failed)
	require.Equal(t, uint(1), allProfilesSummary.Verifying)
	require.Equal(t, uint(0), allProfilesSummary.Verified)

	// enforcing status
	enforcingHost := hosts[2]

	// host profile status is `pending`
	upsertHostCPs(
		[]*fleet.Host{enforcingHost},
		[]*fleet.MDMAppleConfigProfile{noTeamFVProfile},
		fleet.MDMOperationTypeInstall,
		&fleet.MDMDeliveryPending, ctx, ds, t,
	)

	fvProfileSummary, err = ds.GetMDMAppleFileVaultSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(1), fvProfileSummary.Verifying)
	require.Equal(t, uint(0), fvProfileSummary.Verified)
	require.Equal(t, uint(1), fvProfileSummary.ActionRequired)
	require.Equal(t, uint(1), fvProfileSummary.Enforcing)
	require.Equal(t, uint(0), fvProfileSummary.Failed)
	require.Equal(t, uint(0), fvProfileSummary.RemovingEnforcement)
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionVerifying, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionActionRequired, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionEnforcing, nil))

	allProfilesSummary, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, allProfilesSummary)
	require.Equal(t, uint(2), allProfilesSummary.Pending)
	require.Equal(t, uint(0), allProfilesSummary.Failed)
	require.Equal(t, uint(1), allProfilesSummary.Verifying)
	require.Equal(t, uint(0), allProfilesSummary.Verified)

	// host profile status does not exist
	upsertHostCPs(
		[]*fleet.Host{enforcingHost},
		[]*fleet.MDMAppleConfigProfile{noTeamFVProfile},
		fleet.MDMOperationTypeInstall,
		nil, ctx, ds, t,
	)

	fvProfileSummary, err = ds.GetMDMAppleFileVaultSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(1), fvProfileSummary.Verifying)
	require.Equal(t, uint(0), fvProfileSummary.Verified)
	require.Equal(t, uint(1), fvProfileSummary.ActionRequired)
	require.Equal(t, uint(1), fvProfileSummary.Enforcing)
	require.Equal(t, uint(0), fvProfileSummary.Failed)
	require.Equal(t, uint(0), fvProfileSummary.RemovingEnforcement)
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionVerifying, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionActionRequired, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionEnforcing, nil))

	allProfilesSummary, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, allProfilesSummary)
	require.Equal(t, uint(2), allProfilesSummary.Pending)
	require.Equal(t, uint(0), allProfilesSummary.Failed)
	require.Equal(t, uint(1), allProfilesSummary.Verifying)
	require.Equal(t, uint(0), allProfilesSummary.Verified)

	// host profile status is verifying but decryptable key field does not exist
	upsertHostCPs(
		[]*fleet.Host{enforcingHost},
		[]*fleet.MDMAppleConfigProfile{noTeamFVProfile},
		fleet.MDMOperationTypeInstall,
		&fleet.MDMDeliveryPending, ctx, ds, t,
	)
	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{enforcingHost.ID}, false, oneMinuteAfterThreshold)
	require.NoError(t, err)

	fvProfileSummary, err = ds.GetMDMAppleFileVaultSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(1), fvProfileSummary.Verifying)
	require.Equal(t, uint(0), fvProfileSummary.Verified)
	require.Equal(t, uint(1), fvProfileSummary.ActionRequired)
	require.Equal(t, uint(1), fvProfileSummary.Enforcing)
	require.Equal(t, uint(0), fvProfileSummary.Failed)
	require.Equal(t, uint(0), fvProfileSummary.RemovingEnforcement)
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionVerifying, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionActionRequired, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionEnforcing, nil))

	allProfilesSummary, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, allProfilesSummary)
	require.Equal(t, uint(2), allProfilesSummary.Pending)
	require.Equal(t, uint(0), allProfilesSummary.Failed)
	require.Equal(t, uint(1), allProfilesSummary.Verifying)
	require.Equal(t, uint(0), allProfilesSummary.Verified)

	// failed status
	failedHost := hosts[3]
	upsertHostCPs([]*fleet.Host{failedHost}, []*fleet.MDMAppleConfigProfile{noTeamFVProfile}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryFailed, ctx, ds, t)

	fvProfileSummary, err = ds.GetMDMAppleFileVaultSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(1), fvProfileSummary.Verifying)
	require.Equal(t, uint(0), fvProfileSummary.Verified)
	require.Equal(t, uint(1), fvProfileSummary.ActionRequired)
	require.Equal(t, uint(1), fvProfileSummary.Enforcing)
	require.Equal(t, uint(1), fvProfileSummary.Failed)
	require.Equal(t, uint(0), fvProfileSummary.RemovingEnforcement)
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionVerifying, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionActionRequired, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionEnforcing, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionFailed, nil))

	allProfilesSummary, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, allProfilesSummary)
	require.Equal(t, uint(2), allProfilesSummary.Pending)
	require.Equal(t, uint(1), allProfilesSummary.Failed)
	require.Equal(t, uint(1), allProfilesSummary.Verifying)
	require.Equal(t, uint(0), allProfilesSummary.Verified)

	// removing enforcement status
	removingEnforcementHost := hosts[4]
	upsertHostCPs([]*fleet.Host{removingEnforcementHost}, []*fleet.MDMAppleConfigProfile{noTeamFVProfile}, fleet.MDMOperationTypeRemove, &fleet.MDMDeliveryPending, ctx, ds, t)
	fvProfileSummary, err = ds.GetMDMAppleFileVaultSummary(ctx, nil)

	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(1), fvProfileSummary.Verifying)
	require.Equal(t, uint(0), fvProfileSummary.Verified)
	require.Equal(t, uint(1), fvProfileSummary.ActionRequired)
	require.Equal(t, uint(1), fvProfileSummary.Enforcing)
	require.Equal(t, uint(1), fvProfileSummary.Failed)
	require.Equal(t, uint(1), fvProfileSummary.RemovingEnforcement)
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionVerifying, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionActionRequired, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionEnforcing, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionFailed, nil))
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionRemovingEnforcement, nil))

	allProfilesSummary, err = ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, allProfilesSummary)
	require.Equal(t, uint(3), allProfilesSummary.Pending)
	require.Equal(t, uint(1), allProfilesSummary.Failed)
	require.Equal(t, uint(1), allProfilesSummary.Verifying)
	require.Equal(t, uint(0), allProfilesSummary.Verified)

	// teams filter tests =====
	verifyingTeam1Host := hosts[6]
	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "team-1"})
	require.NoError(t, err)
	enableMacOSDiskEncryptionForTest(t, ds, &tm.ID)
	team1FVProfile, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP(fleetmdm.FleetFileVaultProfileName, mobileconfig.FleetFileVaultPayloadIdentifier, tm.ID), nil)
	require.NoError(t, err)
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&tm.ID, []uint{verifyingTeam1Host.ID}))
	require.NoError(t, err)

	upsertHostCPs([]*fleet.Host{verifyingTeam1Host}, []*fleet.MDMAppleConfigProfile{team1FVProfile}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerifying, ctx, ds, t)
	createDiskEncryptionRecord(ctx, ds, t, verifyingTeam1Host, "key-2", true, oneMinuteAfterThreshold)

	fvProfileSummary, err = ds.GetMDMAppleFileVaultSummary(ctx, &tm.ID)
	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(1), fvProfileSummary.Verifying)
	require.Equal(t, uint(0), fvProfileSummary.Verified)
	require.Equal(t, uint(0), fvProfileSummary.ActionRequired)
	require.Equal(t, uint(0), fvProfileSummary.Enforcing)
	require.Equal(t, uint(0), fvProfileSummary.Failed)
	require.Equal(t, uint(0), fvProfileSummary.RemovingEnforcement)
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionVerifying, &tm.ID))

	allProfilesSummary, err = ds.GetMDMAppleProfilesSummary(ctx, &tm.ID)
	require.NoError(t, err)
	require.NotNil(t, allProfilesSummary)
	require.Equal(t, uint(0), allProfilesSummary.Pending)
	require.Equal(t, uint(0), allProfilesSummary.Failed)
	require.Equal(t, uint(1), allProfilesSummary.Verifying)
	require.Equal(t, uint(0), allProfilesSummary.Verified)

	// verified status
	upsertHostCPs(
		[]*fleet.Host{verifyingTeam1Host},
		[]*fleet.MDMAppleConfigProfile{team1FVProfile},
		fleet.MDMOperationTypeInstall,
		&fleet.MDMDeliveryVerified,
		ctx, ds, t,
	)
	fvProfileSummary, err = ds.GetMDMAppleFileVaultSummary(ctx, &tm.ID)
	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(0), fvProfileSummary.Verifying)
	require.Equal(t, uint(1), fvProfileSummary.Verified)
	require.Equal(t, uint(0), fvProfileSummary.ActionRequired)
	require.Equal(t, uint(0), fvProfileSummary.Enforcing)
	require.Equal(t, uint(0), fvProfileSummary.Failed)
	require.Equal(t, uint(0), fvProfileSummary.RemovingEnforcement)
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionVerified, &tm.ID))

	allProfilesSummary, err = ds.GetMDMAppleProfilesSummary(ctx, &tm.ID)
	require.NoError(t, err)
	require.NotNil(t, allProfilesSummary)
	require.Equal(t, uint(0), allProfilesSummary.Pending)
	require.Equal(t, uint(0), allProfilesSummary.Failed)
	require.Equal(t, uint(0), allProfilesSummary.Verifying)
	require.Equal(t, uint(1), allProfilesSummary.Verified)
}

func testGetMDMAppleCommandResults(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// no enrolled host, unknown command
	res, err := ds.GetMDMAppleCommandResults(ctx, uuid.New().String(), "")
	require.NoError(t, err)
	require.Empty(t, res)

	p, err := ds.GetMDMCommandPlatform(ctx, uuid.New().String())
	require.True(t, fleet.IsNotFound(err))
	require.Empty(t, p)

	// create some hosts, all enrolled
	enrolledHosts := make([]*fleet.Host, 3)
	for i := 0; i < 3; i++ {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:      fmt.Sprintf("test-host%d-name", i),
			OsqueryHostID: ptr.String(fmt.Sprintf("osquery-%d", i)),
			NodeKey:       ptr.String(fmt.Sprintf("nodekey-%d", i)),
			UUID:          fmt.Sprintf("test-uuid-%d", i),
			Platform:      "darwin",
		})
		require.NoError(t, err)
		nanoEnroll(t, ds, h, false)
		enrolledHosts[i] = h
		t.Logf("enrolled host [%d]: %s", i, h.UUID)
	}

	// create a non-enrolled host
	i := 3
	unenrolledHost, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      fmt.Sprintf("test-host%d-name", i),
		OsqueryHostID: ptr.String(fmt.Sprintf("osquery-%d", i)),
		NodeKey:       ptr.String(fmt.Sprintf("nodekey-%d", i)),
		UUID:          fmt.Sprintf("test-uuid-%d", i),
		Platform:      "darwin",
	})
	require.NoError(t, err)

	commander, storage := createMDMAppleCommanderAndStorage(t, ds)

	// enqueue a command for an unenrolled host fails with a foreign key error (no enrollment)
	uuid1 := uuid.New().String()
	err = commander.EnqueueCommand(ctx, []string{unenrolledHost.UUID}, createRawAppleCmd("ProfileList", uuid1))
	require.Error(t, err)
	var mysqlErr *mysql.MySQLError
	require.ErrorAs(t, err, &mysqlErr)
	require.Equal(t, uint16(mysqlerr.ER_NO_REFERENCED_ROW_2), mysqlErr.Number)

	// command has no results
	res, err = ds.GetMDMAppleCommandResults(ctx, uuid1, "")
	require.NoError(t, err)
	require.Empty(t, res)

	p, err = ds.GetMDMCommandPlatform(ctx, uuid1)
	require.True(t, fleet.IsNotFound(err))
	require.Empty(t, p)

	// enqueue a command for a couple of enrolled hosts
	uuid2 := uuid.New().String()
	rawCmd2 := createRawAppleCmd("ProfileList", uuid2)
	err = commander.EnqueueCommand(ctx, []string{enrolledHosts[0].UUID, enrolledHosts[1].UUID}, rawCmd2)
	require.NoError(t, err)

	// command has no results yet
	res, err = ds.GetMDMAppleCommandResults(ctx, uuid2, "")
	require.NoError(t, err)
	require.Len(t, res, 2)
	for _, r := range res {
		require.Equal(t, r.CommandUUID, uuid2)
		require.Equal(t, r.Status, "Pending")
		require.Equal(t, r.RequestType, "ProfileList")
		require.Empty(t, r.Result)
		require.Equal(t, []byte(rawCmd2), r.Payload)
	}
	p, err = ds.GetMDMCommandPlatform(ctx, uuid2)
	require.NoError(t, err)
	require.Equal(t, "darwin", p)

	// simulate a result for enrolledHosts[0]
	err = storage.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: enrolledHosts[0].UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: uuid2,
		Status:      "Acknowledged",
		Raw:         []byte(rawCmd2),
	})
	require.NoError(t, err)

	// command has a result for [0]
	res, err = ds.GetMDMAppleCommandResults(ctx, uuid2, "")
	require.NoError(t, err)
	require.Len(t, res, 2)
	for _, r := range res {
		require.Equal(t, r.CommandUUID, uuid2)
		require.Equal(t, r.RequestType, "ProfileList")
		require.Equal(t, []byte(rawCmd2), r.Payload)
		if r.HostUUID == enrolledHosts[0].UUID {
			require.Equal(t, r.Status, "Acknowledged")
			require.Equal(t, r.Result, []byte(rawCmd2))
		} else {
			require.Equal(t, r.HostUUID, enrolledHosts[1].UUID)
			require.Equal(t, r.Status, "Pending")
			require.Empty(t, r.Result)
		}
	}
	p, err = ds.GetMDMCommandPlatform(ctx, uuid2)
	require.NoError(t, err)
	require.Equal(t, "darwin", p)

	// simulate a result for enrolledHosts[1]
	err = storage.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: enrolledHosts[1].UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: uuid2,
		Status:      "Error",
		Raw:         []byte(rawCmd2),
	})
	require.NoError(t, err)

	// command has both results
	res, err = ds.GetMDMAppleCommandResults(ctx, uuid2, "")
	require.NoError(t, err)
	require.Len(t, res, 2)

	require.NotZero(t, res[0].UpdatedAt)
	res[0].UpdatedAt = time.Time{}
	require.NotZero(t, res[1].UpdatedAt)
	res[1].UpdatedAt = time.Time{}

	require.ElementsMatch(t, res, []*fleet.MDMCommandResult{
		{
			HostUUID:    enrolledHosts[0].UUID,
			CommandUUID: uuid2,
			Status:      "Acknowledged",
			RequestType: "ProfileList",
			Result:      []byte(rawCmd2),
			Payload:     []byte(rawCmd2),
		},
		{
			HostUUID:    enrolledHosts[1].UUID,
			CommandUUID: uuid2,
			Status:      "Error",
			RequestType: "ProfileList",
			Result:      []byte(rawCmd2),
			Payload:     []byte(rawCmd2),
		},
	})

	p, err = ds.GetMDMCommandPlatform(ctx, uuid2)
	require.NoError(t, err)
	require.Equal(t, "darwin", p)

	// delete host [0] and verify that it didn't delete its command results
	err = ds.DeleteHost(ctx, enrolledHosts[0].ID)
	require.NoError(t, err)

	res, err = ds.GetMDMAppleCommandResults(ctx, uuid2, "")
	require.NoError(t, err)
	require.Len(t, res, 2)

	require.NotZero(t, res[0].UpdatedAt)
	res[0].UpdatedAt = time.Time{}
	require.NotZero(t, res[1].UpdatedAt)
	res[1].UpdatedAt = time.Time{}
	require.ElementsMatch(t, res, []*fleet.MDMCommandResult{
		{
			HostUUID:    enrolledHosts[0].UUID,
			CommandUUID: uuid2,
			Status:      "Acknowledged",
			RequestType: "ProfileList",
			Result:      []byte(rawCmd2),
			Payload:     []byte(rawCmd2),
		},
		{
			HostUUID:    enrolledHosts[1].UUID,
			CommandUUID: uuid2,
			Status:      "Error",
			RequestType: "ProfileList",
			Result:      []byte(rawCmd2),
			Payload:     []byte(rawCmd2),
		},
	})

	p, err = ds.GetMDMCommandPlatform(ctx, uuid2)
	require.NoError(t, err)
	require.Equal(t, "darwin", p)
}

func createMDMAppleCommanderAndStorage(t *testing.T, ds *Datastore) (*apple_mdm.MDMAppleCommander, *NanoMDMStorage) {
	mdmStorage, err := ds.NewMDMAppleMDMStorage()
	require.NoError(t, err)

	return apple_mdm.NewMDMAppleCommander(mdmStorage, pusherFunc(okPusherFunc)), mdmStorage
}

func okPusherFunc(ctx context.Context, ids []string) (map[string]*push.Response, error) {
	m := make(map[string]*push.Response, len(ids))
	for _, id := range ids {
		m[id] = &push.Response{Id: id}
	}
	return m, nil
}

type pusherFunc func(context.Context, []string) (map[string]*push.Response, error)

func (f pusherFunc) Push(ctx context.Context, ids []string) (map[string]*push.Response, error) {
	return f(ctx, ids)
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
		TeamID:       ptr.Uint(1),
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
		profiles, err = ds.ListMDMAppleConfigProfiles(ctx, ptr.Uint(1))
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

func testMDMAppleBootstrapPackageCRUD(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	var nfe fleet.NotFoundError

	err := ds.InsertMDMAppleBootstrapPackage(ctx, &fleet.MDMAppleBootstrapPackage{}, nil)
	require.Error(t, err)

	content1 := []byte("content")
	hasher1 := sha256.New()
	hasher1.Write(content1)
	bp1 := &fleet.MDMAppleBootstrapPackage{
		TeamID: uint(0),
		Name:   t.Name(),
		Sha256: hasher1.Sum(nil),
		Bytes:  content1,
		Token:  uuid.New().String(),
	}
	err = ds.InsertMDMAppleBootstrapPackage(ctx, bp1, nil)
	require.NoError(t, err)

	// inserting for a fleet that already has a package replaces it in place
	err = ds.InsertMDMAppleBootstrapPackage(ctx, bp1, nil)
	require.NoError(t, err)

	content2 := []byte("content")
	hasher2 := sha256.New()
	hasher2.Write(content2)
	bp2 := &fleet.MDMAppleBootstrapPackage{
		TeamID: uint(2),
		Name:   t.Name(),
		Sha256: hasher2.Sum(nil),
		Bytes:  content2,
		Token:  uuid.New().String(),
	}
	err = ds.InsertMDMAppleBootstrapPackage(ctx, bp2, nil)
	require.NoError(t, err)

	meta, err := ds.GetMDMAppleBootstrapPackageMeta(ctx, 0)
	require.NoError(t, err)
	require.Equal(t, bp1.TeamID, meta.TeamID)
	require.Equal(t, bp1.Name, meta.Name)
	require.Equal(t, bp1.Sha256, meta.Sha256)
	require.Equal(t, bp1.Token, meta.Token)

	meta, err = ds.GetMDMAppleBootstrapPackageMeta(ctx, 3)
	require.ErrorAs(t, err, &nfe)
	require.Nil(t, meta)

	bytes, err := ds.GetMDMAppleBootstrapPackageBytes(ctx, bp1.Token, nil)
	require.NoError(t, err)
	require.Equal(t, bp1.Bytes, bytes.Bytes)

	bytes, err = ds.GetMDMAppleBootstrapPackageBytes(ctx, "fake", nil)
	require.ErrorAs(t, err, &nfe)
	require.Nil(t, bytes)

	// replacing with a different package swaps the metadata, content, and token
	content3 := []byte("new content")
	hasher3 := sha256.New()
	hasher3.Write(content3)
	bp1New := &fleet.MDMAppleBootstrapPackage{
		TeamID: uint(0),
		Name:   t.Name() + "-new",
		Sha256: hasher3.Sum(nil),
		Bytes:  content3,
		Token:  uuid.New().String(),
	}
	err = ds.InsertMDMAppleBootstrapPackage(ctx, bp1New, nil)
	require.NoError(t, err)
	meta, err = ds.GetMDMAppleBootstrapPackageMeta(ctx, 0)
	require.NoError(t, err)
	require.Equal(t, bp1New.Name, meta.Name)
	require.Equal(t, bp1New.Sha256, meta.Sha256)
	require.Equal(t, bp1New.Token, meta.Token)
	bytes, err = ds.GetMDMAppleBootstrapPackageBytes(ctx, bp1New.Token, nil)
	require.NoError(t, err)
	require.Equal(t, content3, bytes.Bytes)
	_, err = ds.GetMDMAppleBootstrapPackageBytes(ctx, bp1.Token, nil)
	require.ErrorAs(t, err, &nfe)
	// other fleets are untouched
	meta, err = ds.GetMDMAppleBootstrapPackageMeta(ctx, 2)
	require.NoError(t, err)
	require.Equal(t, bp2.Token, meta.Token)

	err = ds.DeleteMDMAppleBootstrapPackage(ctx, 0)
	require.NoError(t, err)

	meta, err = ds.GetMDMAppleBootstrapPackageMeta(ctx, 0)
	require.ErrorAs(t, err, &nfe)
	require.Nil(t, meta)

	err = ds.DeleteMDMAppleBootstrapPackage(ctx, 0)
	require.ErrorAs(t, err, &nfe)
	require.Nil(t, meta)
}

func testListMDMAppleCommands(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// create some enrolled hosts
	enrolledHosts := make([]*fleet.Host, 4)
	for i := 0; i < 3; i++ {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:      fmt.Sprintf("test-host%d-name", i),
			OsqueryHostID: ptr.String(fmt.Sprintf("osquery-%d", i)),
			NodeKey:       ptr.String(fmt.Sprintf("nodekey-%d", i)),
			UUID:          fmt.Sprintf("test-uuid-%d", i),
			Platform:      "darwin",
		})
		require.NoError(t, err)
		nanoEnroll(t, ds, h, false)
		enrolledHosts[i] = h
		t.Logf("enrolled host [%d]: %s", i, h.UUID)
	}

	h, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host3-byod-name",
		OsqueryHostID: ptr.String("osquery-3"),
		NodeKey:       ptr.String("nodekey-3"),
		UUID:          "test-uuid-byod-3",
		Platform:      "ios",
	})
	require.NoError(t, err)
	nanoEnrollUserDevice(t, ds, h)
	enrolledHosts[3] = h
	t.Logf("enrolled BYOD host [%d]: %s", 3, h.UUID)

	// create a team
	tm1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	// assign enrolledHosts[2] to tm1
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&tm1.ID, []uint{enrolledHosts[2].ID}))
	require.NoError(t, err)

	commander, storage := createMDMAppleCommanderAndStorage(t, ds)

	// no commands yet
	res, err := ds.ListMDMAppleCommands(ctx, fleet.TeamFilter{User: test.UserAdmin}, &fleet.MDMCommandListOptions{})
	require.NoError(t, err)
	require.Empty(t, res)

	// enqueue a command for enrolled hosts [0], [1] and [3]
	uuid1 := uuid.New().String()
	rawCmd1 := createRawAppleCmd("ListApps", uuid1)
	err = commander.EnqueueCommand(ctx, []string{enrolledHosts[0].UUID, enrolledHosts[1].UUID, enrolledHosts[3].UUID}, rawCmd1)
	require.NoError(t, err)

	// command has no results yet, so the status is empty
	res, err = ds.ListMDMAppleCommands(ctx, fleet.TeamFilter{User: test.UserAdmin}, &fleet.MDMCommandListOptions{})
	require.NoError(t, err)
	require.Len(t, res, 3)

	require.NotZero(t, res[0].UpdatedAt)
	res[0].UpdatedAt = time.Time{}
	require.NotZero(t, res[1].UpdatedAt)
	res[1].UpdatedAt = time.Time{}
	require.NotZero(t, res[2].UpdatedAt)
	res[2].UpdatedAt = time.Time{}

	require.ElementsMatch(t, res, []*fleet.MDMAppleCommand{
		{
			DeviceID:    enrolledHosts[0].UUID,
			CommandUUID: uuid1,
			Status:      "Pending",
			RequestType: "ListApps",
			Hostname:    enrolledHosts[0].Hostname,
			TeamID:      nil,
		},
		{
			DeviceID:    enrolledHosts[1].UUID,
			CommandUUID: uuid1,
			Status:      "Pending",
			RequestType: "ListApps",
			Hostname:    enrolledHosts[1].Hostname,
			TeamID:      nil,
		},
		{
			DeviceID:    enrolledHosts[3].UUID,
			CommandUUID: uuid1,
			Status:      "Pending",
			RequestType: "ListApps",
			Hostname:    enrolledHosts[3].Hostname,
			TeamID:      nil,
		},
	})

	// simulate a result for enrolledHosts[0]
	err = storage.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: enrolledHosts[0].UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: uuid1,
		Status:      "Acknowledged",
		Raw:         []byte(rawCmd1),
	})
	require.NoError(t, err)

	// command is now listed with a status for this result
	res, err = ds.ListMDMAppleCommands(ctx, fleet.TeamFilter{User: test.UserAdmin}, &fleet.MDMCommandListOptions{})
	require.NoError(t, err)
	require.Len(t, res, 3)

	require.NotZero(t, res[0].UpdatedAt)
	res[0].UpdatedAt = time.Time{}
	require.NotZero(t, res[1].UpdatedAt)
	res[1].UpdatedAt = time.Time{}
	require.NotZero(t, res[2].UpdatedAt)
	res[2].UpdatedAt = time.Time{}

	require.ElementsMatch(t, res, []*fleet.MDMAppleCommand{
		{
			DeviceID:    enrolledHosts[0].UUID,
			CommandUUID: uuid1,
			Status:      "Acknowledged",
			RequestType: "ListApps",
			Hostname:    enrolledHosts[0].Hostname,
			TeamID:      nil,
		},
		{
			DeviceID:    enrolledHosts[1].UUID,
			CommandUUID: uuid1,
			Status:      "Pending",
			RequestType: "ListApps",
			Hostname:    enrolledHosts[1].Hostname,
			TeamID:      nil,
		},
		{
			DeviceID:    enrolledHosts[3].UUID,
			CommandUUID: uuid1,
			Status:      "Pending",
			RequestType: "ListApps",
			Hostname:    enrolledHosts[3].Hostname,
			TeamID:      nil,
		},
	})

	// simulate a result for enrolledHosts[1] and enrolledHosts[3]
	err = storage.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: enrolledHosts[1].UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: uuid1,
		Status:      "Error",
		Raw:         []byte(rawCmd1),
	})
	require.NoError(t, err)

	err = storage.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: enrolledHosts[3].UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: uuid1,
		Status:      "Acknowledged",
		Raw:         []byte(rawCmd1),
	})
	require.NoError(t, err)

	// both results are now listed
	res, err = ds.ListMDMAppleCommands(ctx, fleet.TeamFilter{User: test.UserAdmin}, &fleet.MDMCommandListOptions{})
	require.NoError(t, err)
	require.Len(t, res, 3)

	require.NotZero(t, res[0].UpdatedAt)
	res[0].UpdatedAt = time.Time{}
	require.NotZero(t, res[1].UpdatedAt)
	res[1].UpdatedAt = time.Time{}
	require.NotZero(t, res[2].UpdatedAt)
	res[2].UpdatedAt = time.Time{}

	require.ElementsMatch(t, res, []*fleet.MDMAppleCommand{
		{
			DeviceID:    enrolledHosts[0].UUID,
			CommandUUID: uuid1,
			Status:      "Acknowledged",
			RequestType: "ListApps",
			Hostname:    enrolledHosts[0].Hostname,
			TeamID:      nil,
		},
		{
			DeviceID:    enrolledHosts[1].UUID,
			CommandUUID: uuid1,
			Status:      "Error",
			RequestType: "ListApps",
			Hostname:    enrolledHosts[1].Hostname,
			TeamID:      nil,
		},
		{
			DeviceID:    enrolledHosts[3].UUID,
			CommandUUID: uuid1,
			Status:      "Acknowledged",
			RequestType: "ListApps",
			Hostname:    enrolledHosts[3].Hostname,
			TeamID:      nil,
		},
	})

	// enqueue another command for enrolled hosts [1] and [2]
	uuid2 := uuid.New().String()
	rawCmd2 := createRawAppleCmd("InstallApp", uuid2)
	err = commander.EnqueueCommand(ctx, []string{enrolledHosts[1].UUID, enrolledHosts[2].UUID}, rawCmd2)
	require.NoError(t, err)

	// simulate a result for enrolledHosts[1] and [2]
	err = storage.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: enrolledHosts[1].UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: uuid2,
		Status:      "Acknowledged",
		Raw:         []byte(rawCmd2),
	})
	require.NoError(t, err)
	err = storage.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: enrolledHosts[2].UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: uuid2,
		Status:      "Acknowledged",
		Raw:         []byte(rawCmd2),
	})
	require.NoError(t, err)

	// results are listed
	res, err = ds.ListMDMAppleCommands(ctx, fleet.TeamFilter{User: test.UserAdmin}, &fleet.MDMCommandListOptions{})
	require.NoError(t, err)
	require.Len(t, res, 5)

	// page-by-page: first page
	res, err = ds.ListMDMAppleCommands(ctx, fleet.TeamFilter{User: test.UserAdmin}, &fleet.MDMCommandListOptions{
		ListOptions: fleet.ListOptions{Page: 0, PerPage: 3, OrderKey: "device_id", OrderDirection: fleet.OrderDescending},
	})
	require.NoError(t, err)
	require.Len(t, res, 3)

	// page-by-page: second page
	res, err = ds.ListMDMAppleCommands(ctx, fleet.TeamFilter{User: test.UserAdmin}, &fleet.MDMCommandListOptions{
		ListOptions: fleet.ListOptions{Page: 1, PerPage: 3, OrderKey: "device_id", OrderDirection: fleet.OrderDescending},
	})
	require.NoError(t, err)
	require.Len(t, res, 2)

	// filter by a user from team tm1, can only see that team's host
	u1, err := ds.NewUser(ctx, &fleet.User{
		Password:   []byte("garbage"),
		Salt:       "garbage",
		Name:       "user1",
		Email:      "user1@example.com",
		GlobalRole: nil,
		Teams: []fleet.UserTeam{
			{Team: *tm1, Role: fleet.RoleObserver},
		},
	})
	require.NoError(t, err)
	u1, err = ds.UserByID(ctx, u1.ID)
	require.NoError(t, err)

	// u1 is an observer, so if IncludeObserver is not set, returns nothing
	res, err = ds.ListMDMAppleCommands(ctx, fleet.TeamFilter{User: u1}, &fleet.MDMCommandListOptions{
		ListOptions: fleet.ListOptions{PerPage: 3},
	})
	require.NoError(t, err)
	require.Len(t, res, 0)

	// now with IncludeObserver set to true
	res, err = ds.ListMDMAppleCommands(ctx, fleet.TeamFilter{User: u1, IncludeObserver: true}, &fleet.MDMCommandListOptions{
		ListOptions: fleet.ListOptions{PerPage: 3, OrderKey: "updated_at", OrderDirection: fleet.OrderDescending},
	})
	require.NoError(t, err)
	require.Len(t, res, 1)
	require.NotZero(t, res[0].UpdatedAt)
	res[0].UpdatedAt = time.Time{}
	require.ElementsMatch(t, res, []*fleet.MDMAppleCommand{
		{
			DeviceID:    enrolledHosts[2].UUID,
			CommandUUID: uuid2,
			Status:      "Acknowledged",
			RequestType: "InstallApp",
			Hostname:    enrolledHosts[2].Hostname,
			TeamID:      &tm1.ID,
		},
	})

	// randomly set two commadns as inactive
	ExecAdhocSQL(t, ds, func(tx sqlx.ExtContext) error {
		_, err := tx.ExecContext(ctx, `UPDATE nano_enrollment_queue SET active = 0 LIMIT 2`)
		return err
	})
	// only three results are listed
	res, err = ds.ListMDMAppleCommands(ctx, fleet.TeamFilter{User: test.UserAdmin}, &fleet.MDMCommandListOptions{})
	require.NoError(t, err)
	require.Len(t, res, 3)
}

func testMDMAppleSetupAssistant(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// get non-existing
	_, err := ds.GetMDMAppleSetupAssistant(ctx, nil)
	require.Error(t, err)
	require.ErrorIs(t, err, sql.ErrNoRows)
	require.True(t, fleet.IsNotFound(err))
	_, _, err = ds.GetMDMAppleSetupAssistantProfileForABMToken(ctx, nil, "no-such-token")
	require.Error(t, err)
	require.ErrorIs(t, err, sql.ErrNoRows)
	require.True(t, fleet.IsNotFound(err))

	// create for no team
	noTeamAsst, err := ds.SetOrUpdateMDMAppleSetupAssistant(ctx, &fleet.MDMAppleSetupAssistant{Name: "test", Profile: json.RawMessage("{}")})
	require.NoError(t, err)
	require.NotZero(t, noTeamAsst.ID)
	require.NotZero(t, noTeamAsst.UploadedAt)
	require.Nil(t, noTeamAsst.TeamID)
	require.Equal(t, "test", noTeamAsst.Name)
	require.Equal(t, "{}", string(noTeamAsst.Profile))

	// get for no team returns the same data
	getAsst, err := ds.GetMDMAppleSetupAssistant(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, noTeamAsst, getAsst)

	// create for non-existing team fails
	_, err = ds.SetOrUpdateMDMAppleSetupAssistant(ctx, &fleet.MDMAppleSetupAssistant{TeamID: ptr.Uint(123), Name: "test", Profile: json.RawMessage("{}")})
	require.Error(t, err)
	require.ErrorContains(t, err, "foreign key constraint fails")

	// create a team
	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "tm"})
	require.NoError(t, err)

	// create for existing team
	tmAsst, err := ds.SetOrUpdateMDMAppleSetupAssistant(ctx, &fleet.MDMAppleSetupAssistant{TeamID: &tm.ID, Name: "test", Profile: json.RawMessage("{}")})
	require.NoError(t, err)
	require.NotZero(t, tmAsst.ID)
	require.NotZero(t, tmAsst.UploadedAt)
	require.NotNil(t, tmAsst.TeamID)
	require.Equal(t, tm.ID, *tmAsst.TeamID)
	require.Equal(t, "test", tmAsst.Name)
	require.Equal(t, "{}", string(tmAsst.Profile))

	// get for team returns the same data
	getAsst, err = ds.GetMDMAppleSetupAssistant(ctx, &tm.ID)
	require.NoError(t, err)
	require.Equal(t, tmAsst, getAsst)

	// create an ABM token and set a profile uuid for no team
	tok1, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "o1", EncryptedToken: []byte(uuid.NewString()), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotZero(t, tok1.ID)
	profUUID1 := uuid.NewString()
	err = ds.SetMDMAppleSetupAssistantProfileUUID(ctx, nil, profUUID1, "o1")
	require.NoError(t, err)
	gotProf, gotTs, err := ds.GetMDMAppleSetupAssistantProfileForABMToken(ctx, nil, "o1")
	require.NoError(t, err)
	require.Equal(t, profUUID1, gotProf)
	require.NotZero(t, gotTs)

	// set a profile uuid for an unknown token, no error but nothing inserted
	err = ds.SetMDMAppleSetupAssistantProfileUUID(ctx, nil, profUUID1, "no-such-token")
	require.NoError(t, err)
	_, _, err = ds.GetMDMAppleSetupAssistantProfileForABMToken(ctx, nil, "no-such-token")
	require.Error(t, err)
	require.ErrorIs(t, err, sql.ErrNoRows)
	require.True(t, fleet.IsNotFound(err))

	// create another ABM token and set a profile uuid for the team assistant
	// with both tokens
	tok2, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "o2", EncryptedToken: []byte(uuid.NewString()), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotZero(t, tok2.ID)
	profUUID2 := uuid.NewString()
	err = ds.SetMDMAppleSetupAssistantProfileUUID(ctx, &tm.ID, profUUID1, "o1")
	require.NoError(t, err)
	err = ds.SetMDMAppleSetupAssistantProfileUUID(ctx, &tm.ID, profUUID2, "o2")
	require.NoError(t, err)
	gotProf, gotTs, err = ds.GetMDMAppleSetupAssistantProfileForABMToken(ctx, &tm.ID, "o1")
	require.NoError(t, err)
	require.Equal(t, profUUID1, gotProf)
	require.NotZero(t, gotTs)
	gotProf, gotTs, err = ds.GetMDMAppleSetupAssistantProfileForABMToken(ctx, &tm.ID, "o2")
	require.NoError(t, err)
	require.Equal(t, profUUID2, gotProf)
	require.NotZero(t, gotTs)

	// update the profile uuid for o2 only
	profUUID3 := uuid.NewString()
	err = ds.SetMDMAppleSetupAssistantProfileUUID(ctx, &tm.ID, profUUID3, "o2")
	require.NoError(t, err)
	gotProf, gotTs, err = ds.GetMDMAppleSetupAssistantProfileForABMToken(ctx, &tm.ID, "o1")
	require.NoError(t, err)
	require.Equal(t, profUUID1, gotProf)
	require.NotZero(t, gotTs)
	gotProf, gotTs, err = ds.GetMDMAppleSetupAssistantProfileForABMToken(ctx, &tm.ID, "o2")
	require.NoError(t, err)
	require.Equal(t, profUUID3, gotProf)
	require.NotZero(t, gotTs)

	// upsert team assistant
	tmAsst2, err := ds.SetOrUpdateMDMAppleSetupAssistant(ctx, &fleet.MDMAppleSetupAssistant{TeamID: &tm.ID, Name: "test2", Profile: json.RawMessage(`{"x":2}`)})
	require.NoError(t, err)
	require.Equal(t, tmAsst2.ID, tmAsst.ID)
	require.False(t, tmAsst2.UploadedAt.Before(tmAsst.UploadedAt)) // after or equal
	require.Equal(t, tmAsst.TeamID, tmAsst2.TeamID)
	require.Equal(t, "test2", tmAsst2.Name)
	require.JSONEq(t, `{"x": 2}`, string(tmAsst2.Profile))

	// profile uuids have been cleared
	_, _, err = ds.GetMDMAppleSetupAssistantProfileForABMToken(ctx, &tm.ID, "o1")
	require.ErrorIs(t, err, sql.ErrNoRows)
	_, _, err = ds.GetMDMAppleSetupAssistantProfileForABMToken(ctx, &tm.ID, "o2")
	require.ErrorIs(t, err, sql.ErrNoRows)

	// upsert no team assistant
	noTeamAsst2, err := ds.SetOrUpdateMDMAppleSetupAssistant(ctx, &fleet.MDMAppleSetupAssistant{Name: "test3", Profile: json.RawMessage(`{"x": 3}`)})
	require.NoError(t, err)
	require.Equal(t, noTeamAsst2.ID, noTeamAsst.ID)
	require.False(t, noTeamAsst2.UploadedAt.Before(noTeamAsst.UploadedAt)) // after or equal
	require.Nil(t, noTeamAsst2.TeamID)
	require.Equal(t, "test3", noTeamAsst2.Name)
	require.JSONEq(t, `{"x": 3}`, string(noTeamAsst2.Profile))

	// profile uuid has been cleared
	_, _, err = ds.GetMDMAppleSetupAssistantProfileForABMToken(ctx, nil, "o1")
	require.ErrorIs(t, err, sql.ErrNoRows)

	time.Sleep(time.Second) // ensures the timestamp checks are not by chance

	// set profile uuids for team and no team (one each)
	err = ds.SetMDMAppleSetupAssistantProfileUUID(ctx, nil, profUUID1, "o1")
	require.NoError(t, err)
	err = ds.SetMDMAppleSetupAssistantProfileUUID(ctx, &tm.ID, profUUID2, "o2")
	require.NoError(t, err)

	// upsert team no change, uploaded at timestamp does not change
	tmAsst3, err := ds.SetOrUpdateMDMAppleSetupAssistant(ctx, &fleet.MDMAppleSetupAssistant{TeamID: &tm.ID, Name: "test2", Profile: json.RawMessage(`{"x":2}`)})
	require.NoError(t, err)
	require.Equal(t, tmAsst2, tmAsst3)

	// TODO(mna): ideally the profiles would not be cleared when the profile
	// stayed the same, but does not work at the moment and we're pressed by
	// time.
	// gotProf, gotTs, err = ds.GetMDMAppleSetupAssistantProfileForABMToken(ctx, &tm.ID, "o2")
	// require.NoError(t, err)
	// require.Equal(t, profUUID2, gotProf)
	// require.Equal(t, tmAsst3.UploadedAt, gotTs)

	time.Sleep(time.Second) // ensures the timestamp checks are not by chance

	// upsert team with a change, clears the profile uuid and updates the uploaded at timestamp
	tmAsst4, err := ds.SetOrUpdateMDMAppleSetupAssistant(ctx, &fleet.MDMAppleSetupAssistant{TeamID: &tm.ID, Name: "test2", Profile: json.RawMessage(`{"x":3}`)})
	require.NoError(t, err)
	require.Equal(t, tmAsst3.ID, tmAsst4.ID)
	require.True(t, tmAsst4.UploadedAt.After(tmAsst3.UploadedAt))
	require.Equal(t, tmAsst3.TeamID, tmAsst4.TeamID)
	require.Equal(t, "test2", tmAsst4.Name)
	require.JSONEq(t, `{"x": 3}`, string(tmAsst4.Profile))

	_, _, err = ds.GetMDMAppleSetupAssistantProfileForABMToken(ctx, &tm.ID, "o2")
	require.ErrorIs(t, err, sql.ErrNoRows)

	// delete no team
	err = ds.DeleteMDMAppleSetupAssistant(ctx, nil)
	require.NoError(t, err)

	_, _, err = ds.GetMDMAppleSetupAssistantProfileForABMToken(ctx, nil, "o1")
	require.ErrorIs(t, err, sql.ErrNoRows)

	// delete the team, which will cascade delete the setup assistant
	err = ds.DeleteTeam(ctx, tm.ID)
	require.NoError(t, err)

	// get the team assistant
	_, err = ds.GetMDMAppleSetupAssistant(ctx, &tm.ID)
	require.Error(t, err)
	require.ErrorIs(t, err, sql.ErrNoRows)

	// delete the team assistant, no error if it doesn't exist
	err = ds.DeleteMDMAppleSetupAssistant(ctx, &tm.ID)
	require.NoError(t, err)
}

func testMDMAppleEnrollmentProfile(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	_, err := ds.GetMDMAppleEnrollmentProfileByType(ctx, fleet.MDMAppleEnrollmentTypeAutomatic)
	require.Error(t, err)
	require.ErrorIs(t, err, sql.ErrNoRows)

	_, err = ds.GetMDMAppleEnrollmentProfileByToken(ctx, "abcd")
	require.Error(t, err)
	require.ErrorIs(t, err, sql.ErrNoRows)

	// add a new automatic enrollment profile
	rawMsg := json.RawMessage(`{"allow_pairing": true}`)
	profAuto, err := ds.NewMDMAppleEnrollmentProfile(ctx, fleet.MDMAppleEnrollmentProfilePayload{
		Type:       "automatic",
		DEPProfile: &rawMsg,
		Token:      "abcd",
	})
	require.NoError(t, err)
	require.NotZero(t, profAuto.ID)

	// add a new manual enrollment profile
	profMan, err := ds.NewMDMAppleEnrollmentProfile(ctx, fleet.MDMAppleEnrollmentProfilePayload{
		Type:       "manual",
		DEPProfile: &rawMsg,
		Token:      "efgh",
	})
	require.NoError(t, err)
	require.NotZero(t, profMan.ID)

	// get the automatic profile by type
	getProf, err := ds.GetMDMAppleEnrollmentProfileByType(ctx, fleet.MDMAppleEnrollmentTypeAutomatic)
	require.NoError(t, err)
	getProf.UpdateCreateTimestamps = fleet.UpdateCreateTimestamps{}
	require.Equal(t, profAuto, getProf)

	// get the manual profile by token
	getProf, err = ds.GetMDMAppleEnrollmentProfileByToken(ctx, "efgh")
	require.NoError(t, err)
	getProf.UpdateCreateTimestamps = fleet.UpdateCreateTimestamps{}
	require.Equal(t, profMan, getProf)
}

func testReconcileDuplicateDEPHostOnDelete(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)

	newHostPlatform := func(name, serial, platform string) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:       name,
			OsqueryHostID:  ptr.String("osquery-" + name),
			NodeKey:        ptr.String("nodekey-" + name),
			UUID:           "uuid-" + name,
			Platform:       platform,
			HardwareSerial: serial,
		})
		require.NoError(t, err)
		return h
	}
	newHost := func(name, serial string) *fleet.Host {
		return newHostPlatform(name, serial, "darwin")
	}
	assignDEP := func(h *fleet.Host) {
		require.NoError(t, ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*h}, abmToken.ID, make(map[uint]time.Time)))
	}
	hasAssignment := func(hostID uint) bool {
		_, err := ds.GetHostDEPAssignment(ctx, hostID)
		if err != nil {
			require.True(t, fleet.IsNotFound(err))
			return false
		}
		return true
	}

	t.Run("no duplicate, assignment untouched", func(t *testing.T) {
		serial := "solo-serial"
		deleted := newHost("solo-deleted", serial)
		assignDEP(deleted)

		dup, err := ds.ReconcileDuplicateDEPHostOnDelete(ctx, serial, "darwin", deleted.ID)
		require.NoError(t, err)
		require.False(t, dup)
		require.True(t, hasAssignment(deleted.ID))
	})

	t.Run("survivor already assigned, no transfer", func(t *testing.T) {
		serial := "dup-serial"
		deleted := newHost("dup-deleted", serial)
		survivor := newHost("dup-survivor", serial)
		assignDEP(deleted)
		assignDEP(survivor)

		dup, err := ds.ReconcileDuplicateDEPHostOnDelete(ctx, serial, "darwin", deleted.ID)
		require.NoError(t, err)
		require.True(t, dup)
		// Both rows remain in place; the deleted host's row becomes a phantom.
		require.True(t, hasAssignment(deleted.ID))
		require.True(t, hasAssignment(survivor.ID))
	})

	t.Run("survivor unassigned, assignment transferred", func(t *testing.T) {
		serial := "xfer-serial"
		deleted := newHost("xfer-deleted", serial)
		survivor := newHost("xfer-survivor", serial)
		assignDEP(deleted)

		dup, err := ds.ReconcileDuplicateDEPHostOnDelete(ctx, serial, "darwin", deleted.ID)
		require.NoError(t, err)
		require.True(t, dup)
		// The deleted host's assignment moved to the surviving host.
		require.False(t, hasAssignment(deleted.ID))
		require.True(t, hasAssignment(survivor.ID))

		transferred, err := ds.GetHostDEPAssignment(ctx, survivor.ID)
		require.NoError(t, err)
		require.Equal(t, survivor.ID, transferred.HostID)
	})

	t.Run("survivor has soft-deleted assignment, no transfer", func(t *testing.T) {
		serial := "softdel-serial"
		deleted := newHost("softdel-deleted", serial)
		survivor := newHost("softdel-survivor", serial)
		assignDEP(deleted)
		assignDEP(survivor)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE host_dep_assignments SET deleted_at = NOW() WHERE host_id = ?`, survivor.ID)
			return err
		})

		dup, err := ds.ReconcileDuplicateDEPHostOnDelete(ctx, serial, "darwin", deleted.ID)
		require.NoError(t, err)
		require.True(t, dup)
		// No transfer: the survivor already has a (soft-deleted) row, so moving
		// the deleted host's row would collide on the primary key.
		require.True(t, hasAssignment(deleted.ID))
		require.True(t, hasAssignment(survivor.ID))
	})

	t.Run("survivor assignment serial mismatch, no transfer", func(t *testing.T) {
		serial := "mismatch-serial"
		deleted := newHost("mm-deleted", serial)
		assignDEP(deleted)
		// Survivor's host row has the serial, but its assignment row carries a
		// stale serial, so it is neither an active match nor a transfer target.
		survivor := newHost("mm-survivor", "mm-temp-serial")
		assignDEP(survivor)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE hosts SET hardware_serial = ? WHERE id = ?`, serial, survivor.ID)
			return err
		})

		dup, err := ds.ReconcileDuplicateDEPHostOnDelete(ctx, serial, "darwin", deleted.ID)
		require.NoError(t, err)
		require.True(t, dup)
		require.True(t, hasAssignment(deleted.ID))
	})

	t.Run("same serial different platform is not a duplicate", func(t *testing.T) {
		serial := "platform-serial"
		deleted := newHost("plat-deleted", serial)
		assignDEP(deleted)
		// Same serial but a different platform (e.g. a stale iOS record) must not
		// be treated as a duplicate of the darwin host being deleted.
		other := newHostPlatform("plat-other", serial, "ios")
		assignDEP(other)

		dup, err := ds.ReconcileDuplicateDEPHostOnDelete(ctx, serial, "darwin", deleted.ID)
		require.NoError(t, err)
		require.False(t, dup)
		require.True(t, hasAssignment(deleted.ID))
		require.True(t, hasAssignment(other.ID))
	})
}

func testListMDMAppleSerials(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, abmToken.ID)

	// create a mix of DEP-enrolled hosts, non-Fleet-MDM, pending DEP-enrollment
	hosts := make([]*fleet.Host, 7)
	for i := 0; i < len(hosts); i++ {
		serial := fmt.Sprintf("serial-%d", i)
		if i == 6 {
			serial = ""
		}
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:       fmt.Sprintf("test-host%d-name", i),
			OsqueryHostID:  ptr.String(fmt.Sprintf("osquery-%d", i)),
			NodeKey:        ptr.String(fmt.Sprintf("nodekey-%d", i)),
			UUID:           fmt.Sprintf("test-uuid-%d", i),
			Platform:       "darwin",
			HardwareSerial: serial,
		})
		require.NoError(t, err)
		switch {
		case i <= 3:
			// assigned in ABM to Fleet
			err = ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*h}, abmToken.ID, make(map[uint]time.Time))
			require.NoError(t, err)
		case i == 4:
			// not ABM assigned
		case i == 5:
			// ABM assignment was deleted
			err = ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*h}, abmToken.ID, make(map[uint]time.Time))
			require.NoError(t, err)
			err = ds.DeleteHostDEPAssignments(ctx, abmToken.ID, []string{h.HardwareSerial})
			require.NoError(t, err)
		case i == 6:
			// assigned in ABM, but we don't have a serial
			err = ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*h}, abmToken.ID, make(map[uint]time.Time))
			require.NoError(t, err)
		}
		hosts[i] = h
		t.Logf("host [%d]: %s - %s", i, h.UUID, h.HardwareSerial)
	}

	// create teams
	tm1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	tm2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)

	// assign hosts[2,4,5] to tm1
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&tm1.ID, []uint{hosts[2].ID, hosts[4].ID, hosts[5].ID}))
	require.NoError(t, err)

	// list serials in team 2, has none
	serials, err := ds.ListMDMAppleDEPSerialsInTeam(ctx, &tm2.ID)
	require.NoError(t, err)
	require.Empty(t, serials)

	// list serials in team 1, has one (hosts[2])
	serials, err = ds.ListMDMAppleDEPSerialsInTeam(ctx, &tm1.ID)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"serial-2"}, serials)

	// list serials in no-team, has 3 (hosts[0,1,3]), hosts[6] doesn't have a serial number
	serials, err = ds.ListMDMAppleDEPSerialsInTeam(ctx, nil)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"serial-0", "serial-1", "serial-3"}, serials)

	// list serials with no host IDs returns empty
	serials, err = ds.ListMDMAppleDEPSerialsInHostIDs(ctx, nil)
	require.NoError(t, err)
	require.Empty(t, serials)

	// list serials in hosts[0,1,2,3] returns all of them
	serials, err = ds.ListMDMAppleDEPSerialsInHostIDs(ctx, []uint{hosts[0].ID, hosts[1].ID, hosts[2].ID, hosts[3].ID})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"serial-0", "serial-1", "serial-2", "serial-3"}, serials)

	// list serials in hosts[4,5,6] returns none
	serials, err = ds.ListMDMAppleDEPSerialsInHostIDs(ctx, []uint{hosts[4].ID, hosts[5].ID, hosts[6].ID})
	require.NoError(t, err)
	require.Empty(t, serials)

	// list serials in all hosts returns [0-3]
	serials, err = ds.ListMDMAppleDEPSerialsInHostIDs(ctx, []uint{
		hosts[0].ID, hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID,
		hosts[5].ID, hosts[6].ID,
	})
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"serial-0", "serial-1", "serial-2", "serial-3"}, serials)
}

func testMDMAppleDefaultSetupAssistant(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// create a couple ABM tokens
	tok1, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "o1", EncryptedToken: []byte(uuid.NewString()), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, tok1.ID)
	tok2, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "o2", EncryptedToken: []byte(uuid.NewString()), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, tok2.ID)

	// get non-existing
	_, _, err = ds.GetMDMAppleDefaultSetupAssistant(ctx, nil, "no-such-token")
	require.ErrorIs(t, err, sql.ErrNoRows)
	require.True(t, fleet.IsNotFound(err))

	// set for no team
	err = ds.SetMDMAppleDefaultSetupAssistantProfileUUID(ctx, nil, "no-team", "o1")
	require.NoError(t, err)

	// get for no team returns the same data
	uuid, ts, err := ds.GetMDMAppleDefaultSetupAssistant(ctx, nil, "o1")
	require.NoError(t, err)
	require.Equal(t, "no-team", uuid)
	require.NotZero(t, ts)

	// set for non-existing team fails
	err = ds.SetMDMAppleDefaultSetupAssistantProfileUUID(ctx, ptr.Uint(123), "xyz", "o2")
	require.Error(t, err)
	require.ErrorContains(t, err, "foreign key constraint fails")

	// get for non-existing team fails
	_, _, err = ds.GetMDMAppleDefaultSetupAssistant(ctx, ptr.Uint(123), "o2")
	require.ErrorIs(t, err, sql.ErrNoRows)
	require.True(t, fleet.IsNotFound(err))

	// create a team
	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "tm"})
	require.NoError(t, err)

	// set a couple profiles for existing team
	err = ds.SetMDMAppleDefaultSetupAssistantProfileUUID(ctx, &tm.ID, "tm1", "o1")
	require.NoError(t, err)
	err = ds.SetMDMAppleDefaultSetupAssistantProfileUUID(ctx, &tm.ID, "tm2", "o2")
	require.NoError(t, err)

	// get for existing team
	uuid, ts, err = ds.GetMDMAppleDefaultSetupAssistant(ctx, &tm.ID, "o1")
	require.NoError(t, err)
	require.Equal(t, "tm1", uuid)
	require.NotZero(t, ts)
	uuid, ts, err = ds.GetMDMAppleDefaultSetupAssistant(ctx, &tm.ID, "o2")
	require.NoError(t, err)
	require.Equal(t, "tm2", uuid)
	require.NotZero(t, ts)
	// get for unknown abm token
	_, _, err = ds.GetMDMAppleDefaultSetupAssistant(ctx, &tm.ID, "no-such-token")
	require.ErrorIs(t, err, sql.ErrNoRows)
	require.True(t, fleet.IsNotFound(err))

	// clear all profiles for team
	err = ds.SetMDMAppleDefaultSetupAssistantProfileUUID(ctx, &tm.ID, "", "")
	require.NoError(t, err)
	_, _, err = ds.GetMDMAppleDefaultSetupAssistant(ctx, &tm.ID, "o1")
	require.ErrorIs(t, err, sql.ErrNoRows)
	require.True(t, fleet.IsNotFound(err))
	_, _, err = ds.GetMDMAppleDefaultSetupAssistant(ctx, &tm.ID, "o2")
	require.ErrorIs(t, err, sql.ErrNoRows)
	require.True(t, fleet.IsNotFound(err))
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
	for i := 0; i < 3; i++ {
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
			InstallDate: storedByIdentifier[cp1.Identifier].UploadedAt.Add(-1 * time.Hour),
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
	expectedHostMDMStatus[hosts[2].ID][cp2.Identifier] = fleet.MDMDeliveryVerified
	expectedHostMDMStatus[hosts[2].ID][cp4.Identifier] = fleet.MDMDeliveryVerified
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
			expectedHostMDMStatus[hosts[2].ID][cp1.Identifier] = fleet.MDMDeliveryVerified // cp1 can go from pending to verified
		}
		expectedHostMDMStatus[hosts[2].ID][cp3.Identifier] = fleet.MDMDeliveryPending // retry for cp3
		expectedHostMDMStatus[hosts[2].ID][cp4.Identifier] = fleet.MDMDeliveryPending // retry for cp4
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
	expectedHostMDMStatus[hosts[2].ID][cp3.Identifier] = fleet.MDMDeliveryFailed // still missing after max retries so expect cp3 to fail
	expectedHostMDMStatus[hosts[2].ID][cp4.Identifier] = fleet.MDMDeliveryFailed // still missing after max retries so expect cp4 to fail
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
		expectedHostMDMStatus[hosts[2].ID][cp2.Identifier] = fleet.MDMDeliveryPending // retry for cp2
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
	expectedHostMDMStatus[hosts[2].ID][cp2.Identifier] = fleet.MDMDeliveryFailed // still outdated after max retries so expect cp2 to fail
	checkHostMDMProfileStatuses()
}

// TestMDMAppleFileVaultSummary_NullDecryptableKey is a regression test for the
// SQL aggregate gap surfaced while investigating
// https://github.com/fleetdm/fleet/issues/45369. When a host has a key row in
// host_disk_encryption_keys with decryptable=NULL (the host reported its key but
// the decryption-verifier hasn't run yet) and the FileVault profile is verifying
// or verified, PopulateOSSettingsAndMacOSSettings (server/fleet/hosts.go) classifies
// the host as Verifying. The previous subqueryFileVaultVerifying only matched the
// Verified-status case, so dashboard aggregates miscounted a Verifying-status host
// in this state.
func TestMDMAppleFileVaultSummary_NullDecryptableKey(t *testing.T) {
	ds := CreateMySQLDS(t)
	ctx := t.Context()
	enableMacOSDiskEncryptionForTest(t, ds, nil)

	fvProfile, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP(fleetmdm.FleetFileVaultProfileName, mobileconfig.FleetFileVaultPayloadIdentifier, 0), nil)
	require.NoError(t, err)

	// Two hosts: one with profile in Verifying status, one in Verified. Both have
	// a key row with NULL decryptable. Both should be classified as Verifying.
	verifyingHost := test.NewHost(t, ds, "fv-verifying.local", "1.1.1.1", "fv-verifying-key", "fv-verifying-uuid", time.Now())
	verifiedHost := test.NewHost(t, ds, "fv-verified.local", "1.1.1.2", "fv-verified-key", "fv-verified-uuid", time.Now())
	nanoEnrollUserDeviceAndSetHostMDMData(t, ds, verifyingHost)
	nanoEnrollUserDeviceAndSetHostMDMData(t, ds, verifiedHost)

	upsertHostCPs([]*fleet.Host{verifyingHost}, []*fleet.MDMAppleConfigProfile{fvProfile}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerifying, ctx, ds, t)
	upsertHostCPs([]*fleet.Host{verifiedHost}, []*fleet.MDMAppleConfigProfile{fvProfile}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerified, ctx, ds, t)
	// Key rows exist, decryptability has not been confirmed (nil → NULL).
	_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, verifyingHost, "key-a", "", nil)
	require.NoError(t, err)
	_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, verifiedHost, "key-b", "", nil)
	require.NoError(t, err)

	summary, err := ds.GetMDMAppleFileVaultSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, summary)
	assert.Equal(t, uint(2), summary.Verifying, "both hosts must count as verifying")
	assert.Equal(t, uint(0), summary.ActionRequired)
	assert.Equal(t, uint(0), summary.Verified)
	assert.Equal(t, uint(0), summary.Enforcing)
	assert.Equal(t, uint(0), summary.Failed)

	gotVerifying, err := ds.ListHosts(
		ctx,
		fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}},
		fleet.HostListOptions{OSSettingsDiskEncryptionFilter: fleet.DiskEncryptionVerifying},
	)
	require.NoError(t, err)
	assert.Len(t, gotVerifying, 2)

	// Host-details classification agrees for both hosts.
	for _, h := range []*fleet.Host{verifyingHost, verifiedHost} {
		profs, err := ds.GetHostMDMAppleProfiles(ctx, h.UUID)
		require.NoError(t, err)
		mdmData := fleet.MDMHostData{}
		mdmData.PopulateOSSettingsAndMacOSSettings(profs, mobileconfig.FleetFileVaultPayloadIdentifier, fleet.DiskEncryptionConfig{MacOSEnabled: true, MacOSEscrowEnabled: true}, nil)
		require.NotNil(t, mdmData.MacOSSettings)
		require.NotNil(t, mdmData.MacOSSettings.DiskEncryption)
		assert.Equal(t, fleet.DiskEncryptionVerifying, *mdmData.MacOSSettings.DiskEncryption,
			"host %s details must report verifying", h.Hostname)
	}
}

func TestHostDEPAssignments(t *testing.T) {
	ds := CreateMySQLDS(t)
	defer ds.Close()

	ctx := t.Context()
	ac, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	expectedMDMServerURL, err := apple_mdm.ResolveAppleEnrollMDMURL(ac.ServerSettings.ServerURL)
	require.NoError(t, err)

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, abmToken.ID)

	t.Run("DEP enrollment", func(t *testing.T) {
		depSerial := "dep-serial"
		depUUID := "dep-uuid"
		depOrbitNodeKey := "dep-orbit-node-key"
		depDeviceTok := "dep-device-token"

		n, err := ds.IngestMDMAppleDevicesFromDEPSync(ctx, []godep.Device{{SerialNumber: depSerial}}, abmToken.ID, fleet.ABDefaultTeams{})
		require.NoError(t, err)
		require.Equal(t, int64(1), n)

		var depHostID uint
		err = sqlx.GetContext(ctx, ds.reader(ctx), &depHostID, "SELECT id FROM hosts WHERE hardware_serial = ?", depSerial)
		require.NoError(t, err)

		// host MDM row is created when DEP device is ingested
		getHostResp, err := ds.Host(ctx, depHostID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, depHostID, getHostResp.ID)
		require.Equal(t, "Pending", *getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, fleet.WellKnownMDMFleet, getHostResp.MDM.Name)

		// host DEP assignment is created when DEP device is ingested
		depAssignment, err := ds.GetHostDEPAssignment(ctx, depHostID)
		require.NoError(t, err)
		require.Equal(t, depHostID, depAssignment.HostID)
		require.Nil(t, depAssignment.DeletedAt)
		require.WithinDuration(t, time.Now(), depAssignment.AddedAt, 5*time.Second)
		require.NotNil(t, depAssignment.ABMTokenID)
		require.Equal(t, *depAssignment.ABMTokenID, abmToken.ID)

		// simulate initial osquery enrollment via Orbit
		testHost, err := ds.EnrollOrbit(
			ctx,
			fleet.WithEnrollOrbitMDMEnabled(true),
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{HardwareSerial: depSerial, Platform: "darwin", HardwareUUID: depUUID, Hostname: "dep-host"}),
			fleet.WithEnrollOrbitNodeKey(depOrbitNodeKey),
		)
		require.NoError(t, err)
		require.NotNil(t, testHost)

		// create device auth token for host
		err = ds.SetOrUpdateDeviceAuthToken(ctx, depHostID, depDeviceTok)
		require.NoError(t, err)

		// host MDM doesn't change upon Orbit enrollment
		getHostResp, err = ds.Host(ctx, testHost.ID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, testHost.ID, getHostResp.ID)
		require.Equal(t, "Pending", *getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, fleet.WellKnownMDMFleet, getHostResp.MDM.Name)

		// host DEP assignment is reported for load host by Orbit node key and by device token
		h, err := ds.LoadHostByOrbitNodeKey(ctx, depOrbitNodeKey)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)
		h, err = ds.LoadHostByDeviceAuthToken(ctx, depDeviceTok, 1*time.Hour)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)

		// simulate osquery report of MDM detail query
		err = ds.SetOrUpdateMDMData(ctx, testHost.ID, false, true, expectedMDMServerURL, true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
		require.NoError(t, err)

		// enrollment status changes to "On (automatic)"
		getHostResp, err = ds.Host(ctx, testHost.ID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, testHost.ID, getHostResp.ID)
		require.Equal(t, "On (automatic)", *getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, fleet.WellKnownMDMFleet, getHostResp.MDM.Name)

		// host DEP assignment doesn't change
		h, err = ds.LoadHostByOrbitNodeKey(ctx, depOrbitNodeKey)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)
		h, err = ds.LoadHostByDeviceAuthToken(ctx, depDeviceTok, 1*time.Hour)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)

		// Host should not be marked as migrating
		checkinInfo, err := ds.GetHostMDMCheckinInfo(ctx, depUUID)
		require.NoError(t, err)
		// Migration is complete
		require.False(t, checkinInfo.MigrationInProgress)

		// simulate MDM unenroll
		_, _, err = ds.MDMTurnOff(ctx, depUUID)
		require.NoError(t, err)

		// host MDM row is set to defaults on unenrollment
		getHostResp, err = ds.Host(ctx, testHost.ID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, testHost.ID, getHostResp.ID)
		require.NotNil(t, getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, "Off", *getHostResp.MDM.EnrollmentStatus)
		require.Empty(t, getHostResp.MDM.ServerURL)
		require.Empty(t, getHostResp.MDM.Name)

		// host DEP assignment doesn't change
		h, err = ds.LoadHostByOrbitNodeKey(ctx, depOrbitNodeKey)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)
		h, err = ds.LoadHostByDeviceAuthToken(ctx, depDeviceTok, 1*time.Hour)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)

		// simulate osquery report of MDM detail query reflecting re-enrollment to MDM
		err = ds.SetOrUpdateMDMData(ctx, testHost.ID, false, true, expectedMDMServerURL, true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
		require.NoError(t, err)

		// host MDM row is re-created when osquery reports MDM detail query
		getHostResp, err = ds.Host(ctx, testHost.ID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, testHost.ID, getHostResp.ID)
		require.Equal(t, "On (automatic)", *getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, fleet.WellKnownMDMFleet, getHostResp.MDM.Name)

		// DEP assignment doesn't change
		h, err = ds.LoadHostByOrbitNodeKey(ctx, depOrbitNodeKey)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)
		h, err = ds.LoadHostByDeviceAuthToken(ctx, depDeviceTok, 1*time.Hour)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)

		// simulate osquery report of MDM detail query with empty server URL (signals unenrollment
		// from MDM)
		err = ds.SetOrUpdateMDMData(ctx, testHost.ID, false, false, "", false, "", "", fleet.PersonalEnrollmentTypeNone)
		require.NoError(t, err)

		// host MDM row is reset to defaults when osquery reports MDM detail query with empty server URL
		getHostResp, err = ds.Host(ctx, testHost.ID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, testHost.ID, getHostResp.ID)
		require.NotNil(t, getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, "Off", *getHostResp.MDM.EnrollmentStatus)
		require.Empty(t, getHostResp.MDM.ServerURL)
		require.Empty(t, getHostResp.MDM.Name)

		// DEP assignment doesn't change
		h, err = ds.LoadHostByOrbitNodeKey(ctx, depOrbitNodeKey)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)
		h, err = ds.LoadHostByDeviceAuthToken(ctx, depDeviceTok, 1*time.Hour)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)

		hdepa, err := ds.GetHostDEPAssignment(ctx, depHostID)
		require.NoError(t, err)
		require.Equal(t, depHostID, hdepa.HostID)
		require.Nil(t, hdepa.DeletedAt)
		require.Equal(t, depAssignment.AddedAt, hdepa.AddedAt)
	})

	t.Run("DEP enrollment with migration", func(t *testing.T) {
		depSerial := "dep-migration-serial"
		depUUID := "dep-migration-uuid"
		depOrbitNodeKey := "dep-migration-orbit-node-key"
		depDeviceTok := "dep-migration-device-token"

		migrationDeadline := time.Now().Add(24 * time.Hour).UTC().Truncate(time.Millisecond)

		n, err := ds.IngestMDMAppleDevicesFromDEPSync(ctx, []godep.Device{{SerialNumber: depSerial, MDMMigrationDeadline: &migrationDeadline}}, abmToken.ID, fleet.ABDefaultTeams{})
		require.NoError(t, err)
		require.Equal(t, int64(1), n)

		var depHostID uint
		err = sqlx.GetContext(ctx, ds.reader(ctx), &depHostID, "SELECT id FROM hosts WHERE hardware_serial = ?", depSerial)
		require.NoError(t, err)

		// host MDM row is created when DEP device is ingested
		getHostResp, err := ds.Host(ctx, depHostID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, depHostID, getHostResp.ID)
		require.Equal(t, "Pending", *getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, fleet.WellKnownMDMFleet, getHostResp.MDM.Name)

		// host DEP assignment is created when DEP device is ingested
		depAssignment, err := ds.GetHostDEPAssignment(ctx, depHostID)
		require.NoError(t, err)
		require.Equal(t, depHostID, depAssignment.HostID)
		require.Nil(t, depAssignment.DeletedAt)
		require.WithinDuration(t, time.Now(), depAssignment.AddedAt, 5*time.Second)
		require.NotNil(t, depAssignment.ABMTokenID)
		require.Equal(t, *depAssignment.ABMTokenID, abmToken.ID)

		// simulate initial osquery enrollment via Orbit
		testHost, err := ds.EnrollOrbit(
			ctx,
			fleet.WithEnrollOrbitMDMEnabled(true),
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{HardwareSerial: depSerial, Platform: "darwin", HardwareUUID: depUUID, Hostname: "dep-host"}),
			fleet.WithEnrollOrbitNodeKey(depOrbitNodeKey),
		)
		require.NoError(t, err)
		require.NotNil(t, testHost)

		// create device auth token for host
		err = ds.SetOrUpdateDeviceAuthToken(ctx, depHostID, depDeviceTok)
		require.NoError(t, err)

		// host MDM doesn't change upon Orbit enrollment
		getHostResp, err = ds.Host(ctx, testHost.ID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, testHost.ID, getHostResp.ID)
		require.Equal(t, "Pending", *getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, fleet.WellKnownMDMFleet, getHostResp.MDM.Name)

		// host DEP assignment is reported for load host by Orbit node key and by device token
		h, err := ds.LoadHostByOrbitNodeKey(ctx, depOrbitNodeKey)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)
		h, err = ds.LoadHostByDeviceAuthToken(ctx, depDeviceTok, 1*time.Hour)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)

		// simulate osquery report of MDM detail query
		err = ds.SetOrUpdateMDMData(ctx, testHost.ID, false, true, expectedMDMServerURL, true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
		require.NoError(t, err)

		// enrollment status changes to "On (automatic)"
		getHostResp, err = ds.Host(ctx, testHost.ID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, testHost.ID, getHostResp.ID)
		require.Equal(t, "On (automatic)", *getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, fleet.WellKnownMDMFleet, getHostResp.MDM.Name)

		// host DEP assignment doesn't change
		h, err = ds.LoadHostByOrbitNodeKey(ctx, depOrbitNodeKey)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)
		h, err = ds.LoadHostByDeviceAuthToken(ctx, depDeviceTok, 1*time.Hour)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)

		checkinInfo, err := ds.GetHostMDMCheckinInfo(ctx, depUUID)
		require.NoError(t, err)
		require.NotNil(t, checkinInfo)
		require.Equal(t, testHost.ID, checkinInfo.HostID)
		require.True(t, checkinInfo.DEPAssignedToFleet)
		require.True(t, checkinInfo.MigrationInProgress)

		err = ds.SetHostMDMMigrationCompleted(ctx, testHost.ID)
		require.NoError(t, err)

		checkinInfo, err = ds.GetHostMDMCheckinInfo(ctx, depUUID)
		require.NoError(t, err)
		// Migration is complete
		require.False(t, checkinInfo.MigrationInProgress)

		// simulate MDM unenroll
		_, _, err = ds.MDMTurnOff(ctx, depUUID)
		require.NoError(t, err)

		// host MDM row is set to defaults on unenrollment
		getHostResp, err = ds.Host(ctx, testHost.ID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, testHost.ID, getHostResp.ID)
		require.NotNil(t, getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, "Off", *getHostResp.MDM.EnrollmentStatus)
		require.Empty(t, getHostResp.MDM.ServerURL)
		require.Empty(t, getHostResp.MDM.Name)

		// host DEP assignment doesn't change
		h, err = ds.LoadHostByOrbitNodeKey(ctx, depOrbitNodeKey)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)
		h, err = ds.LoadHostByDeviceAuthToken(ctx, depDeviceTok, 1*time.Hour)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)

		// simulate osquery report of MDM detail query reflecting re-enrollment to MDM
		err = ds.SetOrUpdateMDMData(ctx, testHost.ID, false, true, expectedMDMServerURL, true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
		require.NoError(t, err)

		// host MDM row is re-created when osquery reports MDM detail query
		getHostResp, err = ds.Host(ctx, testHost.ID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, testHost.ID, getHostResp.ID)
		require.Equal(t, "On (automatic)", *getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, fleet.WellKnownMDMFleet, getHostResp.MDM.Name)

		// DEP assignment doesn't change
		h, err = ds.LoadHostByOrbitNodeKey(ctx, depOrbitNodeKey)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)
		h, err = ds.LoadHostByDeviceAuthToken(ctx, depDeviceTok, 1*time.Hour)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)

		// simulate osquery report of MDM detail query with empty server URL (signals unenrollment
		// from MDM)
		err = ds.SetOrUpdateMDMData(ctx, testHost.ID, false, false, "", false, "", "", fleet.PersonalEnrollmentTypeNone)
		require.NoError(t, err)

		// host MDM row is reset to defaults when osquery reports MDM detail query with empty server URL
		getHostResp, err = ds.Host(ctx, testHost.ID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, testHost.ID, getHostResp.ID)
		require.NotNil(t, getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, "Off", *getHostResp.MDM.EnrollmentStatus)
		require.Empty(t, getHostResp.MDM.ServerURL)
		require.Empty(t, getHostResp.MDM.Name)

		// DEP assignment doesn't change
		h, err = ds.LoadHostByOrbitNodeKey(ctx, depOrbitNodeKey)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)
		h, err = ds.LoadHostByDeviceAuthToken(ctx, depDeviceTok, 1*time.Hour)
		require.NoError(t, err)
		require.True(t, *h.DEPAssignedToFleet)

		hdepa, err := ds.GetHostDEPAssignment(ctx, depHostID)
		require.NoError(t, err)
		require.Equal(t, depHostID, hdepa.HostID)
		require.Nil(t, hdepa.DeletedAt)
		require.Equal(t, depAssignment.AddedAt, hdepa.AddedAt)
	})

	t.Run("manual enrollment", func(t *testing.T) {
		// create a non-DEP host
		manualSerial := "manual-serial"
		manualUUID := "manual-uuid"
		manualOrbitNodeKey := "manual-orbit-node-key"
		manualDeviceToken := "manual-device-token"

		err = ds.MDMAppleUpsertHost(ctx, &fleet.Host{HardwareSerial: manualSerial, UUID: manualUUID}, fleet.PersonalEnrollmentTypeNone)
		require.NoError(t, err)

		var manualHostID uint
		err = sqlx.GetContext(ctx, ds.reader(ctx), &manualHostID, "SELECT id FROM hosts WHERE hardware_serial = ?", manualSerial)
		require.NoError(t, err)

		// host MDM is "On (manual)"
		getHostResp, err := ds.Host(ctx, manualHostID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, manualHostID, getHostResp.ID)
		require.Equal(t, "On (manual)", *getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, fleet.WellKnownMDMFleet, getHostResp.MDM.Name)

		// check host DEP assignment not created for non-DEP host
		hdepa, err := ds.GetHostDEPAssignment(ctx, manualHostID)
		require.ErrorIs(t, err, sql.ErrNoRows)
		require.Nil(t, hdepa)

		// simulate initial osquery enrollment via Orbit
		manualHost, err := ds.EnrollOrbit(
			ctx,
			fleet.WithEnrollOrbitMDMEnabled(true),
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{HardwareSerial: manualSerial, Platform: "darwin", HardwareUUID: manualUUID, Hostname: "maunual-host"}),
			fleet.WithEnrollOrbitNodeKey(manualOrbitNodeKey),
		)
		require.NoError(t, err)
		require.Equal(t, manualHostID, manualHost.ID)

		// create device auth token for host
		err = ds.SetOrUpdateDeviceAuthToken(ctx, manualHostID, manualDeviceToken)
		require.NoError(t, err)

		// host MDM doesn't change upon Orbit enrollment
		getHostResp, err = ds.Host(ctx, manualHostID)
		require.NoError(t, err)
		require.NotNil(t, getHostResp)
		require.Equal(t, manualHostID, getHostResp.ID)
		require.Equal(t, "On (manual)", *getHostResp.MDM.EnrollmentStatus)
		require.Equal(t, fleet.WellKnownMDMFleet, getHostResp.MDM.Name)

		h, err := ds.LoadHostByOrbitNodeKey(ctx, manualOrbitNodeKey)
		require.NoError(t, err)
		require.False(t, *h.DEPAssignedToFleet)
		h, err = ds.LoadHostByDeviceAuthToken(ctx, manualDeviceToken, 1*time.Hour)
		require.NoError(t, err)
		require.False(t, *h.DEPAssignedToFleet)
	})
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

func testMDMAppleResetEnrollment(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host1-name",
		OsqueryHostID: ptr.String("1337"),
		NodeKey:       ptr.String("1337"),
		UUID:          "test-uuid-1",
		TeamID:        nil,
		Platform:      "darwin",
	})
	require.NoError(t, err)

	// try with a host that doesn't have a matching entry
	// in nano_enrollments
	err = ds.MDMResetEnrollment(ctx, host.UUID, false)
	require.NoError(t, err)

	// add a matching entry in the nano table
	nanoEnroll(t, ds, host, false)

	enrollment, err := ds.GetNanoMDMEnrollment(ctx, host.UUID)
	require.NoError(t, err)
	require.Equal(t, enrollment.TokenUpdateTally, 1)

	// add configuration profiles
	cp, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("name0", "identifier0", 0), nil)
	require.NoError(t, err)
	upsertHostCPs([]*fleet.Host{host}, []*fleet.MDMAppleConfigProfile{cp}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerified, ctx, ds, t)

	gotProfs, err := ds.GetHostMDMAppleProfiles(ctx, host.UUID)
	require.NoError(t, err)
	require.Len(t, gotProfs, 1)

	// add a record of the bootstrap package being installed
	_, err = ds.writer(ctx).Exec(`
          INSERT INTO nano_commands (command_uuid, request_type, command)
          VALUES ('command-uuid', 'foo', '<?xml')
	`)
	require.NoError(t, err)
	_, err = ds.writer(ctx).Exec(`
          INSERT INTO nano_command_results (id, command_uuid, status, result)
          VALUES (?, 'command-uuid', 'Acknowledged', '<?xml')
	`, host.UUID)
	require.NoError(t, err)
	packageContent := []byte("content")
	packageHasher := sha256.New()
	packageHasher.Write(packageContent)
	err = ds.InsertMDMAppleBootstrapPackage(ctx, &fleet.MDMAppleBootstrapPackage{
		TeamID: uint(0),
		Name:   t.Name(),
		Sha256: packageHasher.Sum(nil),
		Bytes:  packageContent,
		Token:  uuid.New().String(),
	}, nil)
	require.NoError(t, err)

	// Fake the hardware attested flag to true
	_, err = ds.writer(ctx).Exec(`
		  UPDATE nano_enrollments SET hardware_attested = true
		  WHERE id = ?
	`, host.UUID)
	require.NoError(t, err)

	details, err := ds.GetNanoMDMEnrollmentDetails(ctx, host.UUID)
	require.NoError(t, err)
	require.True(t, details.HardwareAttested)

	// host has no boostrap package command yet
	_, err = ds.GetHostBootstrapPackageCommand(ctx, host.UUID)
	require.Error(t, err)
	nfe := &common_mysql.NotFoundError{}
	require.ErrorAs(t, err, &nfe)

	err = ds.RecordHostBootstrapPackage(ctx, "command-uuid", host.UUID)
	require.NoError(t, err)
	// add a record of the host DEP assignment
	_, err = ds.writer(ctx).Exec(`
		INSERT INTO host_dep_assignments (host_id, hardware_serial)
		VALUES (?, ?)
		ON DUPLICATE KEY UPDATE added_at = CURRENT_TIMESTAMP, deleted_at = NULL
	`, host.ID, host.HardwareSerial)
	require.NoError(t, err)
	cmd, err := ds.GetHostBootstrapPackageCommand(ctx, host.UUID)
	require.NoError(t, err)
	require.Equal(t, "command-uuid", cmd)
	err = ds.SetOrUpdateMDMData(ctx, host.ID, false, true, "foo.mdm.example.com", true, "", "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	sum, err := ds.GetMDMAppleBootstrapPackageSummary(ctx, uint(0))
	require.NoError(t, err)
	require.Zero(t, sum.Failed)
	require.Zero(t, sum.Pending)
	require.EqualValues(t, 1, sum.Installed)

	// Add an opt in profile record
	_, err = ds.writer(ctx).Exec(`
		INSERT INTO host_mdm_profile_opt_ins (host_uuid, profile_uuid)
		VALUES (?, ?)
	`, host.UUID, "profile-uuid")
	require.NoError(t, err)

	// reset the enrollment
	err = ds.MDMResetEnrollment(ctx, host.UUID, false)
	require.NoError(t, err)

	gotProfs, err = ds.GetHostMDMAppleProfiles(ctx, host.UUID)
	require.NoError(t, err)
	require.Empty(t, gotProfs)

	sum, err = ds.GetMDMAppleBootstrapPackageSummary(ctx, uint(0))
	require.NoError(t, err)
	require.Zero(t, sum.Failed)
	require.Zero(t, sum.Installed)
	require.EqualValues(t, 1, sum.Pending)

	// Mark the host as if it skipped the bootstrap package installation
	err = ds.RecordSkippedHostBootstrapPackage(ctx, host.UUID)
	require.NoError(t, err)

	sum, err = ds.GetMDMAppleBootstrapPackageSummary(ctx, uint(0))
	require.NoError(t, err)
	require.Zero(t, sum.Failed)
	require.Zero(t, sum.Installed)
	require.Zero(t, sum.Pending)

	details, err = ds.GetNanoMDMEnrollmentDetails(ctx, host.UUID)
	require.NoError(t, err)
	require.False(t, details.HardwareAttested)

	var optInCount int
	require.NoError(t, sqlx.GetContext(ctx, ds.writer(ctx), &optInCount,
		`SELECT COUNT(*) FROM host_mdm_profile_opt_ins WHERE host_uuid = ?`, host.UUID))
	require.Zero(t, optInCount)
}

func testBootstrapPackageStatusManuallyEnrolledHosts(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	err := ds.InsertMDMAppleBootstrapPackage(ctx, &fleet.MDMAppleBootstrapPackage{
		TeamID: uint(0),
		Name:   t.Name(),
		Sha256: []byte("sha"),
		Bytes:  []byte("content"),
		Token:  uuid.New().String(),
	}, nil)
	require.NoError(t, err)

	// manually enrolled hosts (installed_from_dep = 0)
	newManualHost := func(i int) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:      fmt.Sprintf("manual-host-%d", i),
			OsqueryHostID: new(fmt.Sprintf("manual-osq-%d", i)),
			NodeKey:       new(fmt.Sprintf("manual-key-%d", i)),
			UUID:          fmt.Sprintf("manual-uuid-%d", i),
			Platform:      "darwin",
		})
		require.NoError(t, err)
		nanoEnroll(t, ds, h, false)
		require.NoError(t, ds.SetOrUpdateMDMData(ctx, h.ID, false, true, "foo.mdm.example.com", false, "", "", fleet.PersonalEnrollmentTypeNone))
		return h
	}
	hostNoPackage, hostPending, hostInstalled, hostFailed := newManualHost(1), newManualHost(2), newManualHost(3), newManualHost(4)

	for i, h := range []*fleet.Host{hostPending, hostInstalled, hostFailed} {
		cmdUUID := fmt.Sprintf("manual-cmd-%d", i)
		_, err := ds.writer(ctx).Exec(`INSERT INTO nano_commands (command_uuid, request_type, command) VALUES (?, 'InstallEnterpriseApplication', '<?xml')`, cmdUUID)
		require.NoError(t, err)
		require.NoError(t, ds.RecordHostBootstrapPackage(ctx, cmdUUID, h.UUID))
	}
	for _, res := range []struct {
		host   *fleet.Host
		cmd    string
		status string
	}{
		{hostInstalled, "manual-cmd-1", "Acknowledged"},
		{hostFailed, "manual-cmd-2", "Error"},
	} {
		_, err := ds.writer(ctx).Exec(`INSERT INTO nano_command_results (id, command_uuid, status, result) VALUES (?, ?, ?, '<?xml')`, res.host.UUID, res.cmd, res.status)
		require.NoError(t, err)
	}

	sum, err := ds.GetMDMAppleBootstrapPackageSummary(ctx, 0)
	require.NoError(t, err)
	require.EqualValues(t, 1, sum.Installed)
	require.EqualValues(t, 1, sum.Failed)
	require.EqualValues(t, 1, sum.Pending)

	// the host that was never sent the package has no status
	_, err = ds.GetHostMDMMacOSSetup(ctx, hostNoPackage.ID)
	require.True(t, fleet.IsNotFound(err))
	for host, want := range map[*fleet.Host]fleet.MDMBootstrapPackageStatus{
		hostPending:   fleet.MDMBootstrapPackagePending,
		hostInstalled: fleet.MDMBootstrapPackageInstalled,
		hostFailed:    fleet.MDMBootstrapPackageFailed,
	} {
		setup, err := ds.GetHostMDMMacOSSetup(ctx, host.ID)
		require.NoError(t, err)
		require.Equal(t, want, setup.BootstrapPackageStatus)
	}

	listWithStatus := func(status fleet.MDMBootstrapPackageStatus) []uint {
		hosts, err := ds.ListHosts(ctx, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{MDMBootstrapPackageFilter: &status})
		require.NoError(t, err)
		var ids []uint
		for _, h := range hosts {
			ids = append(ids, h.ID)
		}
		return ids
	}
	require.Equal(t, []uint{hostPending.ID}, listWithStatus(fleet.MDMBootstrapPackagePending))
	require.Equal(t, []uint{hostInstalled.ID}, listWithStatus(fleet.MDMBootstrapPackageInstalled))
	require.Equal(t, []uint{hostFailed.ID}, listWithStatus(fleet.MDMBootstrapPackageFailed))
}

func testMDMAppleResetOnReenrollment(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	createBuiltinLabels(t, ds)

	newHost := func(uuidSuffix, platform string) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:      "reset-host-" + uuidSuffix,
			OsqueryHostID: ptr.String("reset-osq-" + uuidSuffix),
			NodeKey:       ptr.String("reset-key-" + uuidSuffix),
			UUID:          "reset-uuid-" + uuidSuffix,
			Platform:      platform,
		})
		require.NoError(t, err)
		require.NoError(t, upsertMDMAppleHostLabelMembershipDB(ctx, ds.writer(ctx), ds.logger, *h))
		return h
	}

	// seedHostData inserts one row for the host into each of the tables that
	// MDMAppleResetOnReenrollment is responsible for clearing. Returns counters
	// so the assertions can be expressed as "host A had N rows; host A should
	// have 0; host B should still have its N rows".
	seedHostData := func(t *testing.T, h *fleet.Host) {
		// label_membership (host_id ref - covered by appleHostRefsForMDMReset)
		_, err := ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO labels (name, description, query, platform) VALUES (?, '', ?, '')`,
			"label-"+h.UUID, "select 1")
		require.NoError(t, err)
		var labelID uint
		require.NoError(t, sqlx.GetContext(ctx, ds.writer(ctx), &labelID,
			`SELECT id FROM labels WHERE name = ?`, "label-"+h.UUID))
		_, err = ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO label_membership (host_id, label_id) VALUES (?, ?)`,
			h.ID, labelID)
		require.NoError(t, err)

		// upcoming_activities (cleared via batchCancelAllHostUpcomingActivities).
		// 'script' rows require a paired row in script_upcoming_activities for the
		// cancel path's INNER JOIN; a row with all-NULL refs is enough.
		res, err := ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO upcoming_activities (host_id, priority, activity_type, execution_id, payload) VALUES (?, 1, 'script', ?, JSON_OBJECT())`,
			h.ID, uuid.NewString())
		require.NoError(t, err)
		uaID, err := res.LastInsertId()
		require.NoError(t, err)
		_, err = ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO script_upcoming_activities (upcoming_activity_id) VALUES (?)`, uaID)
		require.NoError(t, err)

		// PSSO registration (host_uuid ref - device row plus a cascading key)
		require.NoError(t, ds.SetOrUpdatePSSODevice(ctx, h.UUID, []fleet.PSSOKey{
			{KID: "kid-" + h.UUID, KeyType: fleet.PSSOKeyTypeSigning, PEM: "pem-" + h.UUID},
		}))
	}

	type counts struct {
		label      int
		upcoming   int
		pssoDevice int
		pssoKey    int
	}
	countRows := func(t *testing.T, h *fleet.Host) counts {
		var c counts
		require.NoError(t, sqlx.GetContext(ctx, ds.writer(ctx), &c.label,
			`SELECT COUNT(*) FROM label_membership WHERE host_id = ?`, h.ID))
		require.NoError(t, sqlx.GetContext(ctx, ds.writer(ctx), &c.upcoming,
			`SELECT COUNT(*) FROM upcoming_activities WHERE host_id = ?`, h.ID))
		require.NoError(t, sqlx.GetContext(ctx, ds.writer(ctx), &c.pssoDevice,
			`SELECT COUNT(*) FROM mdm_apple_psso_devices WHERE host_uuid = ?`, h.UUID))
		require.NoError(t, sqlx.GetContext(ctx, ds.writer(ctx), &c.pssoKey,
			`SELECT COUNT(*) FROM mdm_apple_psso_keys WHERE host_uuid = ?`, h.UUID))
		return c
	}
	labelNames := func(t *testing.T, h *fleet.Host) []string {
		labels, err := ds.ListLabelsForHost(ctx, h.ID)
		require.NoError(t, err)
		names := make([]string, 0, len(labels))
		for _, label := range labels {
			names = append(names, label.Name)
		}
		return names
	}
	labelUpdatedAt := func(t *testing.T, h *fleet.Host) time.Time {
		var ts time.Time
		require.NoError(t, sqlx.GetContext(ctx, ds.writer(ctx), &ts,
			`SELECT label_updated_at FROM hosts WHERE id = ?`, h.ID))
		return ts
	}
	neverSentinel := common_mysql.GetDefaultNonZeroTime()
	seeded := counts{label: 3, upcoming: 1, pssoDevice: 1, pssoKey: 1}

	t.Run("clears expected tables and leaves other hosts untouched", func(t *testing.T) {
		hostA := newHost("clear-A", "ipados")
		hostB := newHost("clear-B", "darwin")
		seedHostData(t, hostA)
		seedHostData(t, hostB)

		// sanity: both hosts start fully seeded, with label_updated_at set by
		// NewHost to a real (non-sentinel) time.
		require.Equal(t, seeded, countRows(t, hostA))
		require.Equal(t, seeded, countRows(t, hostB))
		require.False(t, labelUpdatedAt(t, hostA).Equal(neverSentinel))
		hostBLabelUpdatedAt := labelUpdatedAt(t, hostB)
		require.False(t, hostBLabelUpdatedAt.Equal(neverSentinel))

		require.NoError(t, ds.MDMAppleResetOnReenrollment(ctx, hostA.UUID, true))

		// Host A keeps only its built-in memberships, and its label_updated_at
		// is reset to the "never" sentinel since its label results are gone.
		assert.Equal(t, counts{label: 2}, countRows(t, hostA))
		assert.ElementsMatch(t, []string{fleet.BuiltinLabelNameAllHosts, fleet.BuiltinLabelIPadOS}, labelNames(t, hostA))
		assert.True(t, labelUpdatedAt(t, hostA).Equal(neverSentinel))

		// Host B is untouched, including its custom membership and timestamp.
		assert.Equal(t, seeded, countRows(t, hostB))
		assert.ElementsMatch(t, []string{fleet.BuiltinLabelNameAllHosts, fleet.BuiltinLabelNameMacOS, "label-" + hostB.UUID}, labelNames(t, hostB))
		assert.True(t, labelUpdatedAt(t, hostB).Equal(hostBLabelUpdatedAt))
	})

	t.Run("returns error and changes nothing when host UUID does not exist", func(t *testing.T) {
		hostA := newHost("err-A", "ipados")
		seedHostData(t, hostA)

		err := ds.MDMAppleResetOnReenrollment(ctx, "nonexistent-uuid-xyz", true)
		require.Error(t, err)
		var nfe fleet.NotFoundError
		require.ErrorAs(t, err, &nfe)

		// host A's seeded data must still be present - the failed call must
		// not have any side effects.
		assert.Equal(t, seeded, countRows(t, hostA))
		assert.False(t, labelUpdatedAt(t, hostA).Equal(neverSentinel))
	})

	// seedHostActivityData seeds the rows whose deletion is gated by the
	// preserveHostActivities flag: a past activity (activity_host_past) and a
	// pair of MDM commands - one still active in nano_enrollment_queue and one
	// already acknowledged (active=0 in the queue, with a corresponding
	// nano_command_results row).
	seedHostActivityData := func(t *testing.T, h *fleet.Host) {
		res, err := ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO activity_past (user_id, activity_type, details, host_only, streamed)
			 VALUES (NULL, 'ran_script', JSON_OBJECT(), 1, 0)`)
		require.NoError(t, err)
		actID, err := res.LastInsertId()
		require.NoError(t, err)
		_, err = ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO activity_host_past (host_id, activity_id) VALUES (?, ?)`,
			h.ID, actID)
		require.NoError(t, err)

		nanoEnroll(t, ds, h, false)

		// active (pending) MDM command: queue entry with active=1, no result yet.
		activeCmdUUID := uuid.NewString()
		_, err = ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO nano_commands (command_uuid, request_type, command) VALUES (?, 'ProfileList', '<?xml ?>')`,
			activeCmdUUID)
		require.NoError(t, err)
		_, err = ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO nano_enrollment_queue (id, command_uuid, active) VALUES (?, ?, 1)`,
			h.UUID, activeCmdUUID)
		require.NoError(t, err)

		// acknowledged MDM command: queue entry already inactive, result stored.
		ackedCmdUUID := uuid.NewString()
		_, err = ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO nano_commands (command_uuid, request_type, command) VALUES (?, 'ProfileList', '<?xml ?>')`,
			ackedCmdUUID)
		require.NoError(t, err)
		_, err = ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO nano_enrollment_queue (id, command_uuid, active) VALUES (?, ?, 0)`,
			h.UUID, ackedCmdUUID)
		require.NoError(t, err)
		_, err = ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO nano_command_results (id, command_uuid, status, result) VALUES (?, ?, 'Acknowledged', '<?xml />')`,
			h.UUID, ackedCmdUUID)
		require.NoError(t, err)
	}

	type activityCounts struct {
		pastActivity  int
		activeQueue   int
		inactiveQueue int
		ackedCommand  int
	}
	countActivityRows := func(t *testing.T, h *fleet.Host) activityCounts {
		var c activityCounts
		require.NoError(t, sqlx.GetContext(ctx, ds.writer(ctx), &c.pastActivity,
			`SELECT COUNT(*) FROM activity_host_past WHERE host_id = ?`, h.ID))
		require.NoError(t, sqlx.GetContext(ctx, ds.writer(ctx), &c.activeQueue,
			`SELECT COUNT(*) FROM nano_enrollment_queue WHERE id = ? AND active = 1`, h.UUID))
		require.NoError(t, sqlx.GetContext(ctx, ds.writer(ctx), &c.inactiveQueue,
			`SELECT COUNT(*) FROM nano_enrollment_queue WHERE id = ? AND active = 0`, h.UUID))
		require.NoError(t, sqlx.GetContext(ctx, ds.writer(ctx), &c.ackedCommand,
			`SELECT COUNT(*) FROM nano_command_results WHERE id = ? AND status = 'Acknowledged'`,
			h.UUID))
		return c
	}

	t.Run("preserveHostActivities flag controls past activity history", func(t *testing.T) {
		hostA := newHost("preserve-A", "ipados")
		hostB := newHost("preserve-B", "ipados")
		seedHostActivityData(t, hostA)
		seedHostActivityData(t, hostB)

		seededAct := activityCounts{pastActivity: 1, activeQueue: 1, inactiveQueue: 1, ackedCommand: 1}
		require.Equal(t, seededAct, countActivityRows(t, hostA))
		require.Equal(t, seededAct, countActivityRows(t, hostB))

		// preserveHostActivities=true: past activities, acked commands, and the
		// active queue entry are all left alone.
		require.NoError(t, ds.MDMAppleResetOnReenrollment(ctx, hostA.UUID, true))
		assert.Equal(t, seededAct, countActivityRows(t, hostA))

		// preserveHostActivities=false: past activities are deleted and the
		// previously-active queue entry is flipped to active=0 (so the host has
		// two inactive queue rows now). The acknowledged command result row
		// itself lives in nano_command_results, which the reset does not touch.
		require.NoError(t, ds.MDMAppleResetOnReenrollment(ctx, hostB.UUID, false))
		assert.Equal(t,
			activityCounts{pastActivity: 0, activeQueue: 0, inactiveQueue: 2, ackedCommand: 1},
			countActivityRows(t, hostB))
	})

	t.Run("hides install and script results but keeps the rows", func(t *testing.T) {
		_, err := ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO vpp_apps (adam_id, platform, name, latest_version) VALUES ('reset-adam', 'ios', 'App', '1.0')`)
		require.NoError(t, err)
		res, err := ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO in_house_apps (storage_id, platform) VALUES ('reset-storage', 'ios')`)
		require.NoError(t, err)
		inHouseAppID, err := res.LastInsertId()
		require.NoError(t, err)
		script, err := ds.NewScript(ctx, &fleet.Script{Name: "reset.sh", ScriptContents: "echo reset"})
		require.NoError(t, err)

		seedResults := func(t *testing.T, h *fleet.Host) {
			for _, stmt := range []struct {
				sql  string
				args []any
			}{
				{`INSERT INTO host_software_installs (execution_id, host_id, install_script_exit_code) VALUES (?, ?, 0)`, []any{uuid.NewString(), h.ID}},
				{`INSERT INTO host_vpp_software_installs (host_id, adam_id, platform, command_uuid) VALUES (?, 'reset-adam', 'ios', ?)`, []any{h.ID, uuid.NewString()}},
				{`INSERT INTO host_in_house_software_installs (host_id, in_house_app_id, command_uuid, platform) VALUES (?, ?, ?, 'ios')`, []any{h.ID, inHouseAppID, uuid.NewString()}},
				{`INSERT INTO host_script_results (host_id, execution_id, output, exit_code, script_id) VALUES (?, ?, 'ok', 0, ?)`, []any{h.ID, uuid.NewString(), script.ID}},
			} {
				_, err := ds.writer(ctx).ExecContext(ctx, stmt.sql, stmt.args...)
				require.NoError(t, err)
			}
		}
		removedFlags := func(t *testing.T, h *fleet.Host) []bool {
			var flags []bool
			for _, table := range []string{"host_software_installs", "host_vpp_software_installs", "host_in_house_software_installs", "host_script_results"} {
				var removed bool
				require.NoError(t, sqlx.GetContext(ctx, ds.writer(ctx), &removed,
					fmt.Sprintf(`SELECT removed FROM %s WHERE host_id = ?`, table), h.ID))
				flags = append(flags, removed)
			}
			return flags
		}
		lastScriptExecution := func(t *testing.T, h *fleet.Host) *fleet.HostScriptExecution {
			details, _, err := ds.GetHostScriptDetails(ctx, h.ID, nil, fleet.ListOptions{}, h.Platform)
			require.NoError(t, err)
			require.Len(t, details, 1)
			return details[0].LastExecution
		}

		hostA := newHost("results-A", "darwin")
		hostB := newHost("results-B", "darwin")
		seedResults(t, hostA)
		seedResults(t, hostB)
		require.NotNil(t, lastScriptExecution(t, hostA))

		require.NoError(t, ds.MDMAppleResetOnReenrollment(ctx, hostA.UUID, true))

		assert.Equal(t, []bool{true, true, true, true}, removedFlags(t, hostA))
		assert.Nil(t, lastScriptExecution(t, hostA))
		assert.Equal(t, []bool{false, false, false, false}, removedFlags(t, hostB))
		assert.NotNil(t, lastScriptExecution(t, hostB))
	})
}

func testMDMAppleDeleteHostDEPAssignments(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, abmToken.ID)

	cases := []struct {
		name string
		in   []string
		want []string
		err  string
	}{
		{"no serials provided", []string{}, []string{"foo", "bar", "baz"}, ""},
		{"no matching serials", []string{"oof", "rab"}, []string{"foo", "bar", "baz"}, ""},
		{"partial matches", []string{"foo", "rab"}, []string{"bar", "baz"}, ""},
		{"all matching", []string{"foo", "bar", "baz"}, []string{}, ""},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			devices := []godep.Device{
				{SerialNumber: "foo"},
				{SerialNumber: "bar"},
				{SerialNumber: "baz"},
			}
			_, err := ds.IngestMDMAppleDevicesFromDEPSync(ctx, devices, abmToken.ID, fleet.ABDefaultTeams{})
			require.NoError(t, err)

			err = ds.DeleteHostDEPAssignments(ctx, abmToken.ID, tt.in)
			if tt.err == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tt.err)
			}
			var got []string
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				return sqlx.SelectContext(
					ctx, q, &got,
					`SELECT h.hardware_serial FROM hosts h
                                         JOIN host_dep_assignments hda ON hda.host_id = h.id
                                         WHERE hda.deleted_at IS NULL`,
				)
			})
			require.ElementsMatch(t, tt.want, got)
		})
	}
}

// deviceLockPlist builds a realistic DeviceLock command payload so tests
// exercise the PIN recovery parse in restoreCanceledLockWipeRef.
func deviceLockPlist(cmdUUID, pin string) []byte {
	return fmt.Appendf(nil, `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Command</key>
	<dict>
		<key>PIN</key>
		<string>%s</string>
		<key>RequestType</key>
		<string>DeviceLock</string>
	</dict>
	<key>CommandUUID</key>
	<string>%s</string>
</dict>
</plist>`, pin, cmdUUID)
}

func testCancelHostMDMCommand(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	newEnrolledHost := func(t *testing.T, id, platform string) *fleet.Host {
		host, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:      "host-" + id,
			OsqueryHostID: new("osq-" + id),
			NodeKey:       new("nk-" + id),
			UUID:          "uuid-" + id,
			Platform:      platform,
		})
		require.NoError(t, err)
		nanoEnroll(t, ds, host, false)
		return host
	}

	appleStore, err := ds.NewMDMAppleMDMStorage()
	require.NoError(t, err)

	queueActive := func(t *testing.T, hostUUID, cmdUUID string) bool {
		var active bool
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &active,
				`SELECT active FROM nano_enrollment_queue WHERE id = ? AND command_uuid = ?`, hostUUID, cmdUUID)
		})
		return active
	}
	hostMDMActions := func(t *testing.T, hostID uint) (lockRef, wipeRef, unlockPin *string) {
		var row struct {
			LockRef   *string `db:"lock_ref"`
			WipeRef   *string `db:"wipe_ref"`
			UnlockPin *string `db:"unlock_pin"`
		}
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &row,
				`SELECT lock_ref, wipe_ref, unlock_pin FROM host_mdm_actions WHERE host_id = ?`, hostID)
		})
		return row.LockRef, row.WipeRef, row.UnlockPin
	}

	t.Run("pending DeviceLock", func(t *testing.T) {
		host := newEnrolledHost(t, "lock", "darwin")
		cmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		cmd.Command.RequestType = "DeviceLock"
		require.NoError(t, appleStore.EnqueueDeviceLockCommand(ctx, host, cmd, "123456"))

		reqType, err := ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.NoError(t, err)
		require.Equal(t, "DeviceLock", reqType)

		require.False(t, queueActive(t, host.UUID, cmd.CommandUUID))
		lockRef, _, pin := hostMDMActions(t, host.ID)
		require.Nil(t, lockRef)
		require.Nil(t, pin)

		status, err := ds.GetHostLockWipeStatus(ctx, host)
		require.NoError(t, err)
		checkLockWipeState(t, status, true, false, false, false, false, false)

		// second cancel of the same command is a not-found
		_, err = ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.Error(t, err)
		require.True(t, fleet.IsNotFound(err))

		// a fresh lock can be issued with a new PIN
		relock := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		relock.Command.RequestType = "DeviceLock"
		require.NoError(t, appleStore.EnqueueDeviceLockCommand(ctx, host, relock, "654321"))
		status, err = ds.GetHostLockWipeStatus(ctx, host)
		require.NoError(t, err)
		checkLockWipeState(t, status, true, false, false, false, true, false)
	})

	t.Run("pending EnableLostMode", func(t *testing.T) {
		host := newEnrolledHost(t, "lostmode", "ios")
		cmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		cmd.Command.RequestType = "EnableLostMode"
		require.NoError(t, appleStore.EnqueueDeviceLockCommand(ctx, host, cmd, ""))

		reqType, err := ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.NoError(t, err)
		require.Equal(t, "EnableLostMode", reqType)

		require.False(t, queueActive(t, host.UUID, cmd.CommandUUID))
		lockRef, _, _ := hostMDMActions(t, host.ID)
		require.Nil(t, lockRef)
	})

	t.Run("pending EraseDevice", func(t *testing.T) {
		host := newEnrolledHost(t, "wipe", "darwin")
		cmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		cmd.Command.RequestType = "EraseDevice"
		require.NoError(t, appleStore.EnqueueDeviceWipeCommand(ctx, host, cmd))

		reqType, err := ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.NoError(t, err)
		require.Equal(t, "EraseDevice", reqType)

		require.False(t, queueActive(t, host.UUID, cmd.CommandUUID))
		_, wipeRef, _ := hostMDMActions(t, host.ID)
		require.Nil(t, wipeRef)

		status, err := ds.GetHostLockWipeStatus(ctx, host)
		require.NoError(t, err)
		checkLockWipeState(t, status, true, false, false, false, false, false)
	})

	t.Run("pending ClearPasscode leaves host_mdm_actions untouched", func(t *testing.T) {
		host := newEnrolledHost(t, "clearpass", "ios")
		lostMode := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		lostMode.Command.RequestType = "EnableLostMode"
		require.NoError(t, appleStore.EnqueueDeviceLockCommand(ctx, host, lostMode, ""))

		clearCmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		clearCmd.Command.RequestType = "ClearPasscode"
		_, err := appleStore.EnqueueCommand(ctx, []string{host.UUID}, &mdm.CommandWithSubtype{Command: *clearCmd, Subtype: mdm.CommandSubtypeNone})
		require.NoError(t, err)

		reqType, err := ds.CancelHostMDMCommand(ctx, host, clearCmd.CommandUUID)
		require.NoError(t, err)
		require.Equal(t, "ClearPasscode", reqType)

		require.False(t, queueActive(t, host.UUID, clearCmd.CommandUUID))
		require.True(t, queueActive(t, host.UUID, lostMode.CommandUUID))
		lockRef, _, _ := hostMDMActions(t, host.ID)
		require.NotNil(t, lockRef)
		require.Equal(t, lostMode.CommandUUID, *lockRef)
	})

	t.Run("not found", func(t *testing.T) {
		host := newEnrolledHost(t, "notfound", "darwin")
		other := newEnrolledHost(t, "notfound-other", "darwin")

		_, err := ds.CancelHostMDMCommand(ctx, host, "no-such-command")
		require.Error(t, err)
		require.True(t, fleet.IsNotFound(err))

		// a command enqueued for another host is a not-found too
		cmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		cmd.Command.RequestType = "DeviceLock"
		require.NoError(t, appleStore.EnqueueDeviceLockCommand(ctx, other, cmd, "123456"))
		_, err = ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.Error(t, err)
		require.True(t, fleet.IsNotFound(err))
		require.True(t, queueActive(t, other.UUID, cmd.CommandUUID))
	})

	t.Run("non-cancelable request type", func(t *testing.T) {
		host := newEnrolledHost(t, "profile", "darwin")
		cmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		cmd.Command.RequestType = "InstallProfile"
		_, err := appleStore.EnqueueCommand(ctx, []string{host.UUID}, &mdm.CommandWithSubtype{Command: *cmd, Subtype: mdm.CommandSubtypeNone})
		require.NoError(t, err)

		_, err = ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.Error(t, err)
		require.ErrorContains(t, err, "Only lock, wipe, and clear passcode commands can be canceled")
		require.True(t, queueActive(t, host.UUID, cmd.CommandUUID))
	})

	t.Run("already ran", func(t *testing.T) {
		host := newEnrolledHost(t, "ran", "darwin")
		cmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		cmd.Command.RequestType = "DeviceLock"
		require.NoError(t, appleStore.EnqueueDeviceLockCommand(ctx, host, cmd, "123456"))
		require.NoError(t, appleStore.StoreCommandReport(&mdm.Request{
			EnrollID: &mdm.EnrollID{ID: host.UUID},
			Context:  ctx,
		}, &mdm.CommandResults{CommandUUID: cmd.CommandUUID, Status: "Acknowledged", Raw: cmd.Raw}))

		_, err := ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.Error(t, err)
		require.ErrorContains(t, err, "The command has already run on the host")

		// nothing was touched
		require.True(t, queueActive(t, host.UUID, cmd.CommandUUID))
		lockRef, _, pin := hostMDMActions(t, host.ID)
		require.NotNil(t, lockRef)
		require.Equal(t, cmd.CommandUUID, *lockRef)
		require.NotNil(t, pin)
		require.Equal(t, "123456", *pin)
	})

	t.Run("NotNow result does not block the cancel", func(t *testing.T) {
		host := newEnrolledHost(t, "notnow", "darwin")
		cmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		cmd.Command.RequestType = "DeviceLock"
		require.NoError(t, appleStore.EnqueueDeviceLockCommand(ctx, host, cmd, "123456"))
		require.NoError(t, appleStore.StoreCommandReport(&mdm.Request{
			EnrollID: &mdm.EnrollID{ID: host.UUID},
			Context:  ctx,
		}, &mdm.CommandResults{CommandUUID: cmd.CommandUUID, Status: "NotNow", Raw: cmd.Raw}))

		reqType, err := ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.NoError(t, err)
		require.Equal(t, "DeviceLock", reqType)
		require.False(t, queueActive(t, host.UUID, cmd.CommandUUID))
	})

	t.Run("raw command without host_mdm_actions bookkeeping", func(t *testing.T) {
		host := newEnrolledHost(t, "raw", "darwin")
		cmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		cmd.Command.RequestType = "DeviceLock"
		_, err := appleStore.EnqueueCommand(ctx, []string{host.UUID}, &mdm.CommandWithSubtype{Command: *cmd, Subtype: mdm.CommandSubtypeNone})
		require.NoError(t, err)

		reqType, err := ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.NoError(t, err)
		require.Equal(t, "DeviceLock", reqType)
		require.False(t, queueActive(t, host.UUID, cmd.CommandUUID))

		var count int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &count, `SELECT COUNT(*) FROM host_mdm_actions WHERE host_id = ?`, host.ID)
		})
		require.Zero(t, count)
	})
}

func testRestoreCanceledLockWipeOnAck(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	newEnrolledHost := func(t *testing.T, id, platform string) *fleet.Host {
		host, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:      "host-" + id,
			OsqueryHostID: new("osq-" + id),
			NodeKey:       new("nk-" + id),
			UUID:          "uuid-" + id,
			Platform:      platform,
		})
		require.NoError(t, err)
		nanoEnroll(t, ds, host, false)
		return host
	}

	appleStore, err := ds.NewMDMAppleMDMStorage()
	require.NoError(t, err)

	ack := func(t *testing.T, host *fleet.Host, cmd *mdm.Command, status string) {
		require.NoError(t, appleStore.StoreCommandReport(&mdm.Request{
			EnrollID: &mdm.EnrollID{ID: host.UUID},
			Context:  ctx,
		}, &mdm.CommandResults{CommandUUID: cmd.CommandUUID, Status: status, Raw: []byte("<?xml")}))
	}
	queueActive := func(t *testing.T, hostUUID, cmdUUID string) bool {
		var active bool
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &active,
				`SELECT active FROM nano_enrollment_queue WHERE id = ? AND command_uuid = ?`, hostUUID, cmdUUID)
		})
		return active
	}

	t.Run("canceled DeviceLock acked by the device restores the lock and PIN", func(t *testing.T) {
		host := newEnrolledHost(t, "heal-lock", "darwin")
		cmd := &mdm.Command{CommandUUID: uuid.NewString()}
		cmd.Command.RequestType = "DeviceLock"
		cmd.Raw = deviceLockPlist(cmd.CommandUUID, "123456")
		require.NoError(t, appleStore.EnqueueDeviceLockCommand(ctx, host, cmd, "123456"))

		_, err := ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.NoError(t, err)

		// the device had already fetched the command and executes it anyway
		ack(t, host, cmd, "Acknowledged")
		require.NoError(t, ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmd.CommandUUID, "DeviceLock", true))

		status, err := ds.GetHostLockWipeStatus(ctx, host)
		require.NoError(t, err)
		checkLockWipeState(t, status, false, true, false, false, false, false)
		require.Equal(t, "123456", status.UnlockPIN)
		require.True(t, queueActive(t, host.UUID, cmd.CommandUUID))
	})

	t.Run("canceled EraseDevice acked by the device restores the wiped state", func(t *testing.T) {
		host := newEnrolledHost(t, "heal-wipe", "darwin")
		cmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		cmd.Command.RequestType = "EraseDevice"
		require.NoError(t, appleStore.EnqueueDeviceWipeCommand(ctx, host, cmd))

		_, err := ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.NoError(t, err)

		ack(t, host, cmd, "Acknowledged")
		require.NoError(t, ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmd.CommandUUID, "EraseDevice", true))

		status, err := ds.GetHostLockWipeStatus(ctx, host)
		require.NoError(t, err)
		checkLockWipeState(t, status, false, false, true, false, false, false)
	})

	t.Run("canceled EnableLostMode acked by the device restores the lock", func(t *testing.T) {
		host := newEnrolledHost(t, "heal-lostmode", "ios")
		cmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		cmd.Command.RequestType = "EnableLostMode"
		require.NoError(t, appleStore.EnqueueDeviceLockCommand(ctx, host, cmd, ""))

		_, err := ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.NoError(t, err)

		ack(t, host, cmd, "Acknowledged")
		require.NoError(t, ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmd.CommandUUID, "EnableLostMode", true))
		require.NoError(t, ds.InsertHostLocationData(ctx, fleet.HostLocationData{HostID: host.ID, Latitude: 42.42, Longitude: -42.42}))

		status, err := ds.GetHostLockWipeStatus(ctx, host)
		require.NoError(t, err)
		checkLockWipeState(t, status, false, true, false, false, false, false)
	})

	t.Run("Error result does not restore anything", func(t *testing.T) {
		host := newEnrolledHost(t, "heal-error", "darwin")
		cmd := &mdm.Command{CommandUUID: uuid.NewString()}
		cmd.Command.RequestType = "DeviceLock"
		cmd.Raw = deviceLockPlist(cmd.CommandUUID, "123456")
		require.NoError(t, appleStore.EnqueueDeviceLockCommand(ctx, host, cmd, "123456"))

		_, err := ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.NoError(t, err)

		ack(t, host, cmd, "Error")
		require.NoError(t, ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmd.CommandUUID, "DeviceLock", false))

		status, err := ds.GetHostLockWipeStatus(ctx, host)
		require.NoError(t, err)
		checkLockWipeState(t, status, true, false, false, false, false, false)
		require.False(t, queueActive(t, host.UUID, cmd.CommandUUID))
	})

	t.Run("never-canceled raw command ack stays a no-op", func(t *testing.T) {
		host := newEnrolledHost(t, "heal-raw", "darwin")
		cmd := &mdm.Command{CommandUUID: uuid.NewString()}
		cmd.Command.RequestType = "DeviceLock"
		cmd.Raw = deviceLockPlist(cmd.CommandUUID, "123456")
		_, err := appleStore.EnqueueCommand(ctx, []string{host.UUID}, &mdm.CommandWithSubtype{Command: *cmd, Subtype: mdm.CommandSubtypeNone})
		require.NoError(t, err)

		ack(t, host, cmd, "Acknowledged")
		require.NoError(t, ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmd.CommandUUID, "DeviceLock", true))

		var count int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &count, `SELECT COUNT(*) FROM host_mdm_actions WHERE host_id = ?`, host.ID)
		})
		require.Zero(t, count)
	})

	t.Run("canceled PIN-less raw lock ack skips the restore without failing", func(t *testing.T) {
		// A raw DeviceLock via POST /commands/run carries no PIN; failing here
		// would poison every re-delivery of the device's report.
		host := newEnrolledHost(t, "heal-raw-nopin", "darwin")
		cmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		cmd.Command.RequestType = "DeviceLock"
		_, err := appleStore.EnqueueCommand(ctx, []string{host.UUID}, &mdm.CommandWithSubtype{Command: *cmd, Subtype: mdm.CommandSubtypeNone})
		require.NoError(t, err)

		_, err = ds.CancelHostMDMCommand(ctx, host, cmd.CommandUUID)
		require.NoError(t, err)

		ack(t, host, cmd, "Acknowledged")
		require.NoError(t, ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmd.CommandUUID, "DeviceLock", true))

		var count int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &count, `SELECT COUNT(*) FROM host_mdm_actions WHERE host_id = ?`, host.ID)
		})
		require.Zero(t, count)
	})

	t.Run("late wipe ack wins over a newer pending lock", func(t *testing.T) {
		// Mirrors the normal wipe-ack semantics: a successful wipe always
		// clears any lock state, restored or not — the device is gone.
		host := newEnrolledHost(t, "heal-wipe-wins", "darwin")
		wipeCmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		wipeCmd.Command.RequestType = "EraseDevice"
		require.NoError(t, appleStore.EnqueueDeviceWipeCommand(ctx, host, wipeCmd))

		_, err := ds.CancelHostMDMCommand(ctx, host, wipeCmd.CommandUUID)
		require.NoError(t, err)

		lockCmd := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		lockCmd.Command.RequestType = "DeviceLock"
		require.NoError(t, appleStore.EnqueueDeviceLockCommand(ctx, host, lockCmd, "222222"))

		ack(t, host, wipeCmd, "Acknowledged")
		require.NoError(t, ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, wipeCmd.CommandUUID, "EraseDevice", true))

		status, err := ds.GetHostLockWipeStatus(ctx, host)
		require.NoError(t, err)
		checkLockWipeState(t, status, false, false, true, false, false, false)
		require.Empty(t, status.UnlockPIN)
	})

	t.Run("late ack never clobbers a newer lock's ref and PIN", func(t *testing.T) {
		host := newEnrolledHost(t, "heal-noclobber", "darwin")
		cmdA := &mdm.Command{CommandUUID: uuid.NewString()}
		cmdA.Command.RequestType = "DeviceLock"
		cmdA.Raw = deviceLockPlist(cmdA.CommandUUID, "111111")
		require.NoError(t, appleStore.EnqueueDeviceLockCommand(ctx, host, cmdA, "111111"))

		_, err := ds.CancelHostMDMCommand(ctx, host, cmdA.CommandUUID)
		require.NoError(t, err)

		cmdB := &mdm.Command{CommandUUID: uuid.NewString(), Raw: []byte("<?xml")}
		cmdB.Command.RequestType = "DeviceLock"
		require.NoError(t, appleStore.EnqueueDeviceLockCommand(ctx, host, cmdB, "222222"))

		ack(t, host, cmdA, "Acknowledged")
		require.NoError(t, ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmdA.CommandUUID, "DeviceLock", true))

		// B's pending lock is untouched; A's lifecycle resolves via B's
		status, err := ds.GetHostLockWipeStatus(ctx, host)
		require.NoError(t, err)
		checkLockWipeState(t, status, true, false, false, false, true, false)
		require.Equal(t, "222222", status.UnlockPIN)
	})
}

func testLockUnlockWipeMacOS(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host1-name",
		OsqueryHostID: ptr.String("1337"),
		NodeKey:       ptr.String("1337"),
		UUID:          "test-uuid-1",
		TeamID:        nil,
		Platform:      "darwin",
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, host, false)

	status, err := ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)

	// default state
	checkLockWipeState(t, status, true, false, false, false, false, false)

	appleStore, err := ds.NewMDMAppleMDMStorage()
	require.NoError(t, err)

	// record a request to lock the host
	cmd := &mdm.Command{
		CommandUUID: "command-uuid",
		Raw:         []byte("<?xml"),
	}
	cmd.Command.RequestType = "DeviceLock"
	err = appleStore.EnqueueDeviceLockCommand(ctx, host, cmd, "123456")
	require.NoError(t, err)

	// it is now pending lock
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, true, false, false, false, true, false)

	// record a command result to simulate locked state
	err = appleStore.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: host.UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: cmd.CommandUUID,
		Status:      "Acknowledged",
		Raw:         cmd.Raw,
	})
	require.NoError(t, err)

	err = ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmd.CommandUUID, "DeviceLock", true)
	require.NoError(t, err)

	// it is now locked
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, false, true, false, false, false, false)

	// request an unlock. This is a NOOP for Apple MDM.
	err = ds.UnlockHostManually(ctx, host.ID, host.FleetPlatform(), time.Now().UTC())
	require.NoError(t, err)

	// it is still locked
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, false, true, false, false, false, false)

	err = ds.CleanAppleMDMLock(ctx, host.UUID)
	require.NoError(t, err)
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, false, true, false, false, false, false)

	// backdate unlock_ref to simulate the device having been locked for more than the MDMLockCleanupMinutes
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			fmt.Sprintf(`UPDATE host_mdm_actions hma JOIN hosts h ON hma.host_id = h.id
			SET hma.unlock_ref = DATE_FORMAT(UTC_TIMESTAMP() - INTERVAL %d MINUTE, '%%Y-%%m-%%d %%H:%%i:%%s')
			WHERE h.uuid = ?`, MDMLockCleanupMinutes+1), host.UUID)
		return err
	})

	// execute CleanAppleMDMLock to simulate successful unlock
	err = ds.CleanAppleMDMLock(ctx, host.UUID)
	require.NoError(t, err)

	// it is back to unlocked state
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, true, false, false, false, false, false)
	require.Empty(t, status.UnlockPIN)

	// record a request to wipe the host
	cmd = &mdm.Command{
		CommandUUID: uuid.NewString(),
		Raw:         []byte("<?xml"),
	}
	cmd.Command.RequestType = "EraseDevice"
	err = appleStore.EnqueueDeviceWipeCommand(ctx, host, cmd)
	require.NoError(t, err)

	// it is now pending wipe
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, true, false, false, false, false, true)

	// record a command result failure to simulate failed wipe (back to unlocked)
	err = appleStore.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: host.UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: cmd.CommandUUID,
		Status:      "Error",
		Raw:         cmd.Raw,
	})
	require.NoError(t, err)

	err = ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmd.CommandUUID, cmd.Command.RequestType, false)
	require.NoError(t, err)

	// it is back to unlocked
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, true, false, false, false, false, false)

	// record a new request to wipe the host
	cmd = &mdm.Command{
		CommandUUID: uuid.NewString(),
		Raw:         []byte("<?xml"),
	}
	cmd.Command.RequestType = "EraseDevice"
	err = appleStore.EnqueueDeviceWipeCommand(ctx, host, cmd)
	require.NoError(t, err)

	// it is back to pending wipe
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, true, false, false, false, false, true)

	// record a command result success to simulate wipe
	err = appleStore.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: host.UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: cmd.CommandUUID,
		Status:      "Acknowledged",
		Raw:         cmd.Raw,
	})
	require.NoError(t, err)

	err = ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmd.CommandUUID, cmd.Command.RequestType, true)
	require.NoError(t, err)

	// it is wiped
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, false, false, true, false, false, false)
}

func testLockUnlockWipeIphone(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host1-name",
		OsqueryHostID: ptr.String("1337"),
		NodeKey:       ptr.String("1337"),
		UUID:          "test-uuid-1",
		TeamID:        nil,
		Platform:      "ios",
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, host, false)

	status, err := ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)

	// default state
	checkLockWipeState(t, status, true, false, false, false, false, false)

	appleStore, err := ds.NewMDMAppleMDMStorage()
	require.NoError(t, err)

	// record a request to enable lost mode on the host
	cmd := &mdm.Command{
		CommandUUID: uuid.NewString(),
		Raw:         []byte("<?xml"),
	}
	cmd.Command.RequestType = "EnableLostMode"
	err = appleStore.EnqueueDeviceLockCommand(ctx, host, cmd, "")
	require.NoError(t, err)

	// it is now pending lock
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, true, false, false, false, true, false)

	// record a command result to simulate locked state
	err = appleStore.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: host.UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: cmd.CommandUUID,
		Status:      "Acknowledged",
		Raw:         cmd.Raw,
	})
	require.NoError(t, err)

	err = ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmd.CommandUUID, "EnableLostMode", true)
	require.NoError(t, err)

	// Record a location from the DeviceLocation command
	err = ds.InsertHostLocationData(ctx, fleet.HostLocationData{HostID: host.ID, Latitude: 42.42, Longitude: -42.42})
	require.NoError(t, err)

	// it is now locked
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, false, true, false, false, false, false)

	// record a request to disable lost mode on the host
	cmd = &mdm.Command{
		CommandUUID: uuid.NewString(),
		Raw:         []byte("<?xml"),
	}
	cmd.Command.RequestType = "DisableLostMode"
	err = appleStore.EnqueueDeviceUnlockCommand(ctx, host, cmd)
	require.NoError(t, err)

	// it is now pending unlock
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, false, true, false, true, false, false)

	// record a command result to simulate unlocked state
	err = appleStore.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: host.UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: cmd.CommandUUID,
		Status:      "Acknowledged",
		Raw:         cmd.Raw,
	})
	require.NoError(t, err)

	err = ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmd.CommandUUID, "DisableLostMode", true)
	require.NoError(t, err)

	// it is now unlocked
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, true, false, false, false, false, false)

	// record a request to wipe the host
	cmd = &mdm.Command{
		CommandUUID: uuid.NewString(),
		Raw:         []byte("<?xml"),
	}
	cmd.Command.RequestType = "EraseDevice"
	err = appleStore.EnqueueDeviceWipeCommand(ctx, host, cmd)
	require.NoError(t, err)

	// it is now pending wipe
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, true, false, false, false, false, true)

	// record a command result failure to simulate failed wipe (back to unlocked)
	err = appleStore.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: host.UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: cmd.CommandUUID,
		Status:      "Error",
		Raw:         cmd.Raw,
	})
	require.NoError(t, err)

	err = ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmd.CommandUUID, cmd.Command.RequestType, false)
	require.NoError(t, err)

	// it is back to unlocked
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, true, false, false, false, false, false)

	// record a new request to wipe the host
	cmd = &mdm.Command{
		CommandUUID: uuid.NewString(),
		Raw:         []byte("<?xml"),
	}
	cmd.Command.RequestType = "EraseDevice"
	err = appleStore.EnqueueDeviceWipeCommand(ctx, host, cmd)
	require.NoError(t, err)

	// it is back to pending wipe
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, true, false, false, false, false, true)

	// record a command result success to simulate wipe
	err = appleStore.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: host.UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: cmd.CommandUUID,
		Status:      "Acknowledged",
		Raw:         cmd.Raw,
	})
	require.NoError(t, err)

	err = ds.UpdateHostLockWipeStatusFromAppleMDMResult(ctx, host.UUID, cmd.CommandUUID, cmd.Command.RequestType, true)
	require.NoError(t, err)

	// it is wiped
	status, err = ds.GetHostLockWipeStatus(ctx, host)
	require.NoError(t, err)
	checkLockWipeState(t, status, false, false, true, false, false, false)
}

func testOrphanMDMCommandRef(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	const orphanUUID = "orphan-command-uuid"

	oldLogger := ds.logger
	t.Cleanup(func() { ds.logger = oldLogger })
	buf := &bytes.Buffer{}
	ds.logger = logging.NewSlogLogger(logging.Options{Output: buf, Debug: true})

	t.Run("darwin orphan lock_ref", func(t *testing.T) {
		host, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:      "orphan-lock-darwin",
			OsqueryHostID: ptr.String("orphan-lock-darwin"),
			NodeKey:       ptr.String("orphan-lock-darwin"),
			UUID:          "orphan-lock-darwin-uuid",
			Platform:      "darwin",
		})
		require.NoError(t, err)

		// insert a lock_ref pointing to a non-existent MDM command (orphan reference)
		_, err = ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO host_mdm_actions (host_id, lock_ref, fleet_platform) VALUES (?, ?, ?)`,
			host.ID, orphanUUID, "darwin")
		require.NoError(t, err)

		buf.Reset()
		// should return no error and appear unlocked (not pending lock, not locked)
		status, err := ds.GetHostLockWipeStatus(ctx, host)
		require.NoError(t, err)
		checkLockWipeState(t, status, true, false, false, false, false, false)
		require.Nil(t, status.LockMDMCommand)
		require.Contains(t, buf.String(), "orphan lock MDM command reference")
	})

	t.Run("darwin orphan wipe_ref", func(t *testing.T) {
		host, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:      "orphan-wipe-darwin",
			OsqueryHostID: ptr.String("orphan-wipe-darwin"),
			NodeKey:       ptr.String("orphan-wipe-darwin"),
			UUID:          "orphan-wipe-darwin-uuid",
			Platform:      "darwin",
		})
		require.NoError(t, err)

		_, err = ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO host_mdm_actions (host_id, wipe_ref, fleet_platform) VALUES (?, ?, ?)`,
			host.ID, orphanUUID, "darwin")
		require.NoError(t, err)

		buf.Reset()
		status, err := ds.GetHostLockWipeStatus(ctx, host)
		require.NoError(t, err)
		checkLockWipeState(t, status, true, false, false, false, false, false)
		require.Nil(t, status.WipeMDMCommand)
		require.Contains(t, buf.String(), "orphan wipe MDM command reference")
	})

	t.Run("ios orphan lock_ref", func(t *testing.T) {
		host, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:      "orphan-lock-ios",
			OsqueryHostID: ptr.String("orphan-lock-ios"),
			NodeKey:       ptr.String("orphan-lock-ios"),
			UUID:          "orphan-lock-ios-uuid",
			Platform:      "ios",
		})
		require.NoError(t, err)

		_, err = ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO host_mdm_actions (host_id, lock_ref, fleet_platform) VALUES (?, ?, ?)`,
			host.ID, orphanUUID, "ios")
		require.NoError(t, err)

		buf.Reset()
		status, err := ds.GetHostLockWipeStatus(ctx, host)
		require.NoError(t, err)
		checkLockWipeState(t, status, true, false, false, false, false, false)
		require.Nil(t, status.LockMDMCommand)
		require.Contains(t, buf.String(), "orphan lock MDM command reference")
	})

	t.Run("ios orphan unlock_ref", func(t *testing.T) {
		host, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:      "orphan-unlock-ios",
			OsqueryHostID: ptr.String("orphan-unlock-ios"),
			NodeKey:       ptr.String("orphan-unlock-ios"),
			UUID:          "orphan-unlock-ios-uuid",
			Platform:      "ios",
		})
		require.NoError(t, err)

		_, err = ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO host_mdm_actions (host_id, unlock_ref, fleet_platform) VALUES (?, ?, ?)`,
			host.ID, orphanUUID, "ios")
		require.NoError(t, err)

		buf.Reset()
		status, err := ds.GetHostLockWipeStatus(ctx, host)
		require.NoError(t, err)
		checkLockWipeState(t, status, true, false, false, false, false, false)
		require.Nil(t, status.UnlockMDMCommand)
		require.Contains(t, buf.String(), "orphan unlock MDM command reference")
	})
}

func testScreenDEPAssignProfileSerialsForCooldown(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	skip, assign, err := ds.ScreenDEPAssignProfileSerialsForCooldown(ctx, []string{})
	require.NoError(t, err)
	require.Empty(t, skip)
	require.Empty(t, assign)
}

func testMDMAppleDDMDeclarationsToken(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	SetTestABMAssets(t, ds, "fleet")

	toks, err := ds.MDMAppleDDMDeclarationsToken(ctx, "not-exists", fleet.PayloadScopeSystem)
	require.NoError(t, err)
	require.Empty(t, toks.DeclarationsToken)

	decl, err := ds.NewMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "decl-1",
		Name:       "decl-1",
		RawJSON:    json.RawMessage(`{"Identifier": "decl-1"}`),
	}, nil)
	require.NoError(t, err)
	commander, _ := createMDMAppleCommanderAndStorage(t, ds)
	require.NoError(t, service.ReconcileAppleDeclarationsBatched(ctx, ds, commander, ds.logger))

	toks, err = ds.MDMAppleDDMDeclarationsToken(ctx, "not-exists", fleet.PayloadScopeSystem)
	require.NoError(t, err)
	require.Empty(t, toks.DeclarationsToken)
	require.NotZero(t, toks.Timestamp)

	host1, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host1-name",
		OsqueryHostID: ptr.String("1337"),
		NodeKey:       ptr.String("1337"),
		UUID:          "test-uuid-1",
		TeamID:        nil,
		Platform:      "darwin",
	})
	require.NoError(t, err)
	err = ds.SetOrUpdateMDMData(ctx, host1.ID, false, true, "https://example.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	nanoEnroll(t, ds, host1, true)

	require.NoError(t, service.ReconcileAppleDeclarationsBatched(ctx, ds, commander, ds.logger))

	toks, err = ds.MDMAppleDDMDeclarationsToken(ctx, host1.UUID, fleet.PayloadScopeSystem)
	require.NoError(t, err)
	require.NotEmpty(t, toks.DeclarationsToken)
	require.NotZero(t, toks.Timestamp)
	oldTok := toks.DeclarationsToken

	_, err = ds.NewMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "decl-2",
		Name:       "decl-2",
		RawJSON:    json.RawMessage(`{"Identifier": "decl-2"}`),
	}, nil)
	require.NoError(t, err)
	require.NoError(t, service.ReconcileAppleDeclarationsBatched(ctx, ds, commander, ds.logger))

	toks, err = ds.MDMAppleDDMDeclarationsToken(ctx, host1.UUID, fleet.PayloadScopeSystem)
	require.NoError(t, err)
	require.NotEmpty(t, toks.DeclarationsToken)
	require.NotZero(t, toks.Timestamp)
	require.NotEqual(t, oldTok, toks.DeclarationsToken)
	oldTok = toks.DeclarationsToken

	err = ds.DeleteMDMAppleDeclaration(ctx, decl.DeclarationUUID)
	require.NoError(t, err)
	require.NoError(t, service.ReconcileAppleDeclarationsBatched(ctx, ds, commander, ds.logger))

	toks, err = ds.MDMAppleDDMDeclarationsToken(ctx, host1.UUID, fleet.PayloadScopeSystem)
	require.NoError(t, err)
	require.NotEmpty(t, toks.DeclarationsToken)
	require.NotZero(t, toks.Timestamp)
	require.NotEqual(t, oldTok, toks.DeclarationsToken)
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

func testMDMAppleSetPendingDeclarationsAs(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	for i := 0; i < 10; i++ {
		_, err := ds.NewMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
			Identifier: fmt.Sprintf("decl-%d", i),
			Name:       fmt.Sprintf("decl-%d", i),
			RawJSON:    json.RawMessage(fmt.Sprintf(`{"Identifier": "decl-%d"}`, i)),
		}, nil)
		require.NoError(t, err)
	}

	checkStatus := func(declarations []fleet.HostMDMAppleProfile, wantStatus fleet.MDMDeliveryStatus, wantDetail string) {
		for _, d := range declarations {
			require.Equal(t, &wantStatus, d.Status)
			require.Equal(t, wantDetail, d.Detail)
		}
	}

	h, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host1-name",
		OsqueryHostID: ptr.String("1337"),
		NodeKey:       ptr.String("1337"),
		UUID:          "test-uuid-1",
		TeamID:        nil,
		Platform:      "darwin",
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, h, true)

	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		for i := range 10 {
			_, err := q.ExecContext(ctx,
				`INSERT INTO host_mdm_apple_declarations (host_uuid, status, operation_type, token, declaration_identifier, declaration_uuid, declaration_name, scope) VALUES (?, ?, ?, UNHEX(REPEAT('00', 16)), ?, ?, ?, ?)`,
				h.UUID, fleet.MDMDeliveryPending, fleet.MDMOperationTypeInstall, fmt.Sprintf("decl-%d", i), uuid.NewString(), fmt.Sprintf("decl-%d", i), "System")
			if err != nil {
				return err
			}
		}
		return err
	})

	profs, err := ds.GetHostMDMAppleProfiles(ctx, h.UUID)
	require.NoError(t, err)
	require.Len(t, profs, 10)
	checkStatus(profs, fleet.MDMDeliveryPending, "")

	err = ds.MDMAppleSetPendingDeclarationsAs(ctx, h.UUID, fleet.PayloadScopeSystem, &fleet.MDMDeliveryFailed, "mock error")
	require.NoError(t, err)
	profs, err = ds.GetHostMDMAppleProfiles(ctx, h.UUID)
	require.NoError(t, err)
	checkStatus(profs, fleet.MDMDeliveryFailed, "mock error")
}

func testSetOrUpdateMDMAppleDDMDeclaration(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	l1, err := ds.NewLabel(ctx, &fleet.Label{Name: "l1", Query: "select 1"})
	require.NoError(t, err)
	l2, err := ds.NewLabel(ctx, &fleet.Label{Name: "l2", Query: "select 2"})
	require.NoError(t, err)
	tm1, err := ds.NewTeam(ctx, &fleet.Team{Name: "tm1"})
	require.NoError(t, err)

	d1, err := ds.NewMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "i1",
		Name:       "d1",
		RawJSON:    json.RawMessage(`{"Identifier": "i1"}`),
	}, nil)
	require.NoError(t, err)

	// try to create same name, different identifier fails
	_, err = ds.NewMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "i1b",
		Name:       "d1",
		RawJSON:    json.RawMessage(`{"Identifier": "i1b"}`),
	}, nil)
	require.Error(t, err)
	var existsErr *existsError
	require.ErrorAs(t, err, &existsErr)

	// try to create different name, same identifier fails
	_, err = ds.NewMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "i1",
		Name:       "d1b",
		RawJSON:    json.RawMessage(`{"Identifier": "i1"}`),
	}, nil)
	require.Error(t, err)
	require.ErrorAs(t, err, &existsErr)

	// create same declaration for a different team works
	d1tm1, err := ds.SetOrUpdateMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "i1",
		Name:       "d1",
		TeamID:     &tm1.ID,
		RawJSON:    json.RawMessage(`{"Identifier": "i1"}`),
	}, nil, fleet.MDMAppleActivationApply)
	require.NoError(t, err)
	require.NotEqual(t, d1.DeclarationUUID, d1tm1.DeclarationUUID)

	d1Ori, err := ds.GetMDMAppleDeclaration(ctx, d1.DeclarationUUID)
	require.NoError(t, err)
	require.Empty(t, d1Ori.LabelsIncludeAll)

	// update d1 with different identifier and labels
	d1, err = ds.SetOrUpdateMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier:       "i1b",
		Name:             "d1",
		RawJSON:          json.RawMessage(`{"Identifier": "i1b"}`),
		LabelsIncludeAll: []fleet.ConfigurationProfileLabel{{LabelName: l1.Name, LabelID: l1.ID}},
	}, nil, fleet.MDMAppleActivationApply)
	require.NoError(t, err)
	require.Equal(t, d1.DeclarationUUID, d1Ori.DeclarationUUID)
	require.NotEqual(t, d1.DeclarationUUID, d1tm1.DeclarationUUID)

	d1B, err := ds.GetMDMAppleDeclaration(ctx, d1.DeclarationUUID)
	require.NoError(t, err)
	require.Len(t, d1B.LabelsIncludeAll, 1)
	require.Equal(t, l1.ID, d1B.LabelsIncludeAll[0].LabelID)

	// update d1 with different label
	d1, err = ds.SetOrUpdateMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier:       "i1b",
		Name:             "d1",
		RawJSON:          json.RawMessage(`{"Identifier": "i1b"}`),
		LabelsIncludeAll: []fleet.ConfigurationProfileLabel{{LabelName: l2.Name, LabelID: l2.ID}},
	}, nil, fleet.MDMAppleActivationApply)
	require.NoError(t, err)
	require.Equal(t, d1.DeclarationUUID, d1Ori.DeclarationUUID)

	d1C, err := ds.GetMDMAppleDeclaration(ctx, d1.DeclarationUUID)
	require.NoError(t, err)
	require.Len(t, d1C.LabelsIncludeAll, 1)
	require.Equal(t, l2.ID, d1C.LabelsIncludeAll[0].LabelID)

	// update d1tm1 with different identifier and label
	d1tm1B, err := ds.SetOrUpdateMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier:       "i1b",
		Name:             "d1",
		TeamID:           &tm1.ID,
		RawJSON:          json.RawMessage(`{"Identifier": "i1b"}`),
		LabelsIncludeAll: []fleet.ConfigurationProfileLabel{{LabelName: l1.Name, LabelID: l1.ID}},
	}, nil, fleet.MDMAppleActivationApply)
	require.NoError(t, err)
	require.Equal(t, d1tm1B.DeclarationUUID, d1tm1.DeclarationUUID)

	d1tm1B, err = ds.GetMDMAppleDeclaration(ctx, d1tm1B.DeclarationUUID)
	require.NoError(t, err)
	require.Len(t, d1tm1B.LabelsIncludeAll, 1)
	require.Equal(t, l1.ID, d1tm1B.LabelsIncludeAll[0].LabelID)

	// delete no-team d1
	err = ds.DeleteMDMAppleDeclarationByName(ctx, nil, "d1")
	require.NoError(t, err)

	// it does not exist anymore, but the tm1 one still does
	_, err = ds.GetMDMAppleDeclaration(ctx, d1.DeclarationUUID)
	require.Error(t, err)

	d1tm1B, err = ds.GetMDMAppleDeclaration(ctx, d1tm1B.DeclarationUUID)
	require.NoError(t, err)
	require.Equal(t, d1tm1B.DeclarationUUID, d1tm1.DeclarationUUID)

	// the description isn't part of the token, so changing it alone must not
	// bump uploaded_at or the token, which would make hosts re-sync
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE mdm_apple_declarations SET uploaded_at = '2020-01-01 00:00:00' WHERE declaration_uuid = ?`, d1tm1B.DeclarationUUID)
		return err
	})
	before, err := ds.GetMDMAppleDeclaration(ctx, d1tm1B.DeclarationUUID)
	require.NoError(t, err)
	before.Description = "new description"
	_, err = ds.SetOrUpdateMDMAppleDeclaration(ctx, before, nil, fleet.MDMAppleActivationKeep)
	require.NoError(t, err)
	described, err := ds.GetMDMAppleDeclaration(ctx, d1tm1B.DeclarationUUID)
	require.NoError(t, err)
	require.Equal(t, "new description", described.Description)
	require.Equal(t, 2020, described.UploadedAt.Year(), "a description-only edit must not bump uploaded_at")
	require.Equal(t, before.Token, described.Token)
}

func testDeleteMDMAppleDeclarationWithPendingInstalls(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	SetTestABMAssets(t, ds, "fleet")

	decl, err := ds.NewMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "decl-1",
		Name:       "decl-1",
		RawJSON:    json.RawMessage(`{"Identifier": "decl-1"}`),
	}, nil)
	require.NoError(t, err)

	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host1-name",
		OsqueryHostID: ptr.String("1337"),
		NodeKey:       ptr.String("1337"),
		UUID:          "test-uuid-1",
		TeamID:        nil,
		Platform:      "darwin",
	})
	require.NoError(t, err)
	err = ds.SetOrUpdateMDMData(ctx, host.ID, false, true, "https://example.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	nanoEnroll(t, ds, host, true)

	commander, _ := createMDMAppleCommanderAndStorage(t, ds)
	require.NoError(t, service.ReconcileAppleDeclarationsBatched(ctx, ds, commander, ds.logger))

	// verify the correct state of the declaration for the host
	profs, err := ds.GetHostMDMAppleProfiles(ctx, host.UUID)
	require.NoError(t, err)
	require.Len(t, profs, 1)
	require.Equal(t, decl.DeclarationUUID, profs[0].ProfileUUID)
	require.Equal(t, fleet.MDMDeliveryPending, *profs[0].Status)
	require.Equal(t, fleet.MDMOperationTypeInstall, profs[0].OperationType)

	err = ds.DeleteMDMAppleDeclaration(ctx, decl.DeclarationUUID)
	require.NoError(t, err)

	profs, err = ds.GetHostMDMAppleProfiles(ctx, host.UUID)
	require.NoError(t, err)
	require.Len(t, profs, 0)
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
		cp.TeamID = ptr.Uint(1)
		stored1, err := ds.NewMDMAppleConfigProfile(ctx, *cp, nil)
		require.NoError(t, err)

		setProfileUploadedAt(t, stored0, twoHoursAgo)                  // host would be out of date based on this copy of the profile record
		setProfileUploadedAt(t, stored1, twoDaysAgo.Add(-1*time.Hour)) // BUT this record now establishes the earliest install date

		require.NoError(t, apple_mdm.VerifyHostMDMProfiles(ctx, ds, h, profilesByIdentifier(reportedProfiles)))
		require.NoError(t, checkHostStatus(t, h, fleet.MDMDeliveryVerified, "")) // set to verified based on earliest install date
	})
}

func profilesByIdentifier(profiles []*fleet.HostMacOSProfile) map[string]*fleet.HostMacOSProfile {
	byIdentifier := map[string]*fleet.HostMacOSProfile{}
	for _, p := range profiles {
		byIdentifier[p.Identifier] = p
	}
	return byIdentifier
}

func TestRestorePendingDEPHost(t *testing.T) {
	ds := CreateMySQLDS(t)
	defer ds.Close()

	ctx := t.Context()
	ac, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	expectedMDMServerURL, err := apple_mdm.ResolveAppleEnrollMDMURL(ac.ServerSettings.ServerURL)
	require.NoError(t, err)

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, abmToken.ID)

	t.Run("DEP enrollment", func(t *testing.T) {
		checkHostExistsInTable := func(t *testing.T, tableName string, hostID uint, expected bool, where ...string) {
			stmt := "SELECT 1 FROM " + tableName + " WHERE host_id = ?"
			if len(where) != 0 {
				stmt += " AND " + strings.Join(where, " AND ")
			}
			var exists bool
			err := sqlx.GetContext(ctx, ds.primary, &exists, stmt, hostID)
			if expected {
				require.NoError(t, err, tableName)
				require.True(t, exists, tableName)
			} else {
				require.ErrorIs(t, err, sql.ErrNoRows, tableName)
				require.False(t, exists, tableName)
			}
		}

		checkStoredHost := func(t *testing.T, hostID uint, expectedHost *fleet.Host) {
			h, err := ds.Host(ctx, hostID)
			if expectedHost != nil {
				require.NoError(t, err)
				require.NotNil(t, h)
				require.Equal(t, expectedHost.ID, h.ID)
				require.Equal(t, expectedHost.OrbitNodeKey, h.OrbitNodeKey)
				require.Equal(t, expectedHost.HardwareModel, h.HardwareModel)
				require.Equal(t, expectedHost.HardwareSerial, h.HardwareSerial)
				require.Equal(t, expectedHost.UUID, h.UUID)
				require.Equal(t, expectedHost.Platform, h.Platform)
				require.Equal(t, expectedHost.TeamID, h.TeamID)
			} else {
				nfe := &common_mysql.NotFoundError{}
				require.ErrorAs(t, err, &nfe)
			}

			for _, table := range []string{
				"host_mdm",
				"host_display_names",
				// "label_membership", // TODO: uncomment this if/when we add the builtin labels to the mysql test setup
			} {
				checkHostExistsInTable(t, table, hostID, expectedHost != nil)
			}

			// host DEP assignment row is NEVER deleted
			checkHostExistsInTable(t, "host_dep_assignments", hostID, true, "deleted_at IS NULL")
		}

		setupTestHost := func(t *testing.T) (pendingHost, mdmEnrolledHost *fleet.Host) {
			depSerial := "dep-serial"
			depUUID := "dep-uuid"
			depOrbitNodeKey := "dep-orbit-node-key"

			n, err := ds.IngestMDMAppleDevicesFromDEPSync(ctx, []godep.Device{{SerialNumber: depSerial}}, abmToken.ID, fleet.ABDefaultTeams{})
			require.NoError(t, err)
			require.Equal(t, int64(1), n)

			var depHostID uint
			err = sqlx.GetContext(ctx, ds.reader(ctx), &depHostID, "SELECT id FROM hosts WHERE hardware_serial = ?", depSerial)
			require.NoError(t, err)

			// host MDM row is created when DEP device is ingested
			pendingHost, err = ds.Host(ctx, depHostID)
			require.NoError(t, err)
			require.NotNil(t, pendingHost)
			require.Equal(t, depHostID, pendingHost.ID)
			require.Equal(t, "Pending", *pendingHost.MDM.EnrollmentStatus)
			require.Equal(t, fleet.WellKnownMDMFleet, pendingHost.MDM.Name)
			require.Nil(t, pendingHost.OsqueryHostID)

			// host DEP assignment is created when DEP device is ingested
			depAssignment, err := ds.GetHostDEPAssignment(ctx, depHostID)
			require.NoError(t, err)
			require.Equal(t, depHostID, depAssignment.HostID)
			require.Nil(t, depAssignment.DeletedAt)
			require.WithinDuration(t, time.Now(), depAssignment.AddedAt, 5*time.Second)

			// simulate initial osquery enrollment via Orbit
			h, err := ds.EnrollOrbit(
				ctx,
				fleet.WithEnrollOrbitMDMEnabled(true),
				fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
					HardwareSerial: depSerial,
					Platform:       "darwin",
					HardwareUUID:   depUUID,
					Hostname:       "dep-host",
				}),
				fleet.WithEnrollOrbitNodeKey(depOrbitNodeKey),
			)
			require.NoError(t, err)
			require.NotNil(t, h)
			require.Equal(t, depHostID, h.ID)

			// simulate osquery report of MDM detail query
			err = ds.SetOrUpdateMDMData(ctx, depHostID, false, true, expectedMDMServerURL, true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
			require.NoError(t, err)

			// enrollment status changes to "On (automatic)"
			mdmEnrolledHost, err = ds.Host(ctx, depHostID)
			require.NoError(t, err)
			require.Equal(t, "On (automatic)", *mdmEnrolledHost.MDM.EnrollmentStatus)
			require.Equal(t, fleet.WellKnownMDMFleet, mdmEnrolledHost.MDM.Name)
			require.Equal(t, depUUID, *mdmEnrolledHost.OsqueryHostID)

			return pendingHost, mdmEnrolledHost
		}

		pendingHost, mdmEnrolledHost := setupTestHost(t)
		require.Equal(t, pendingHost.ID, mdmEnrolledHost.ID)
		checkStoredHost(t, mdmEnrolledHost.ID, mdmEnrolledHost)

		// delete the host from Fleet
		err = ds.DeleteHost(ctx, mdmEnrolledHost.ID)
		require.NoError(t, err)
		checkStoredHost(t, mdmEnrolledHost.ID, nil)

		// host is restored
		err = ds.RestoreMDMApplePendingDEPHost(ctx, mdmEnrolledHost)
		require.NoError(t, err)
		expectedHost := *pendingHost
		// host uuid is preserved for restored hosts. It isn't available via DEP so the original
		// pending host record did not include it so we add it to our expected host here.
		expectedHost.UUID = mdmEnrolledHost.UUID
		checkStoredHost(t, mdmEnrolledHost.ID, &expectedHost)
	})
}

func testMDMAppleDEPAssignmentUpdates(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	n := t.Name()
	h, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       fmt.Sprintf("test-host%s-name", n),
		OsqueryHostID:  ptr.String(fmt.Sprintf("osquery-%s", n)),
		NodeKey:        ptr.String(fmt.Sprintf("nodekey-%s", n)),
		UUID:           fmt.Sprintf("test-uuid-%s", n),
		Platform:       "darwin",
		HardwareSerial: n,
	})
	require.NoError(t, err)

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, abmToken.ID)

	_, err = ds.GetHostDEPAssignment(ctx, h.ID)
	require.ErrorIs(t, err, sql.ErrNoRows)

	err = ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*h}, abmToken.ID, make(map[uint]time.Time))
	require.NoError(t, err)

	assignment, err := ds.GetHostDEPAssignment(ctx, h.ID)
	require.NoError(t, err)
	require.Equal(t, h.ID, assignment.HostID)
	require.Nil(t, assignment.DeletedAt)
	// profile fields are nil before any assignment response has been recorded
	require.Nil(t, assignment.ProfileUUID)
	require.Nil(t, assignment.AssignProfileResponse)
	require.Nil(t, assignment.ResponseUpdatedAt)

	// simulate a successful profile assignment response from Apple
	profileUUID := uuid.NewString()
	err = ds.UpdateHostDEPAssignProfileResponses(ctx, &godep.ProfileResponse{
		ProfileUUID: profileUUID,
		Devices:     map[string]string{h.HardwareSerial: string(fleet.DEPAssignProfileResponseSuccess)},
	}, abmToken.ID)
	require.NoError(t, err)

	beforeDelete, err := ds.GetHostDEPAssignment(ctx, h.ID)
	require.NoError(t, err)
	require.Equal(t, h.ID, beforeDelete.HostID)
	require.Nil(t, beforeDelete.DeletedAt)
	// profile fields are now populated
	require.NotNil(t, beforeDelete.ProfileUUID)
	require.Equal(t, profileUUID, *beforeDelete.ProfileUUID)
	require.NotNil(t, beforeDelete.AssignProfileResponse)
	require.Equal(t, fleet.DEPAssignProfileResponseSuccess, *beforeDelete.AssignProfileResponse)
	require.NotNil(t, beforeDelete.ResponseUpdatedAt)
	require.WithinDuration(t, time.Now(), *beforeDelete.ResponseUpdatedAt, 5*time.Second)

	// simulate a failed profile assignment response — fields should be updated
	profileUUID2 := uuid.NewString()
	err = ds.UpdateHostDEPAssignProfileResponses(ctx, &godep.ProfileResponse{
		ProfileUUID: profileUUID2,
		Devices:     map[string]string{h.HardwareSerial: string(fleet.DEPAssignProfileResponseFailed)},
	}, abmToken.ID)
	require.NoError(t, err)

	afterFail, err := ds.GetHostDEPAssignment(ctx, h.ID)
	require.NoError(t, err)
	require.NotNil(t, afterFail.ProfileUUID)
	require.Equal(t, profileUUID2, *afterFail.ProfileUUID)
	require.NotNil(t, afterFail.AssignProfileResponse)
	require.Equal(t, fleet.DEPAssignProfileResponseFailed, *afterFail.AssignProfileResponse)
	require.NotNil(t, afterFail.ResponseUpdatedAt)

	err = ds.DeleteHostDEPAssignments(ctx, abmToken.ID, []string{h.HardwareSerial})
	require.NoError(t, err)

	assignment, err = ds.GetHostDEPAssignment(ctx, h.ID)
	require.NoError(t, err)
	require.Equal(t, h.ID, assignment.HostID)
	require.NotNil(t, assignment.DeletedAt)

	err = ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*h}, abmToken.ID, make(map[uint]time.Time))
	require.NoError(t, err)
	assignment, err = ds.GetHostDEPAssignment(ctx, h.ID)
	require.NoError(t, err)
	require.Equal(t, h.ID, assignment.HostID)
	require.Nil(t, assignment.DeletedAt)
	// profile fields survive an upsert (the upsert only resets added_at/deleted_at)
	require.NotNil(t, assignment.ProfileUUID)
	require.Equal(t, profileUUID2, *assignment.ProfileUUID)
	require.NotNil(t, assignment.AssignProfileResponse)
	require.Equal(t, fleet.DEPAssignProfileResponseFailed, *assignment.AssignProfileResponse)
}

func testMDMMigrationCompletedIsSticky(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(uuid.NewString()), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)

	newHost := func(name string) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:       name,
			OsqueryHostID:  new("osquery-" + name),
			NodeKey:        new("nodekey-" + name),
			UUID:           "uuid-" + name,
			Platform:       "darwin",
			HardwareSerial: "serial-" + name,
		})
		require.NoError(t, err)
		return h
	}
	firstDeadline := time.Date(2026, 10, 31, 0, 0, 0, 0, time.UTC)
	secondDeadline := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)

	upsertWithDeadline := func(h *fleet.Host, deadline time.Time) {
		err := ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*h}, abmToken.ID, map[uint]time.Time{h.ID: deadline})
		require.NoError(t, err)
	}
	checkinInfo := func(h *fleet.Host) *fleet.HostMDMCheckinInfo {
		info, err := ds.GetHostMDMCheckinInfo(ctx, h.UUID)
		require.NoError(t, err)
		return info
	}
	requireTime := func(want time.Time, got *time.Time) {
		require.NotNil(t, got)
		require.True(t, want.Equal(*got), "want %s, got %s", want, *got)
	}

	migrated := newHost("migrated")
	upsertWithDeadline(migrated, firstDeadline)
	info := checkinInfo(migrated)
	require.True(t, info.MigrationInProgress)
	requireTime(firstDeadline, info.MDMMigrationDeadline)
	require.Nil(t, info.MDMMigrationCompleted)

	require.NoError(t, ds.SetHostMDMMigrationCompleted(ctx, migrated.ID))
	info = checkinInfo(migrated)
	require.False(t, info.MigrationInProgress)
	requireTime(firstDeadline, info.MDMMigrationCompleted)

	// ABM reports a new deadline for an already-migrated host
	upsertWithDeadline(migrated, secondDeadline)
	info = checkinInfo(migrated)
	require.False(t, info.MigrationInProgress)
	requireTime(secondDeadline, info.MDMMigrationDeadline)
	requireTime(firstDeadline, info.MDMMigrationCompleted)

	// removing the ABM assignment clears the marker: ABM drops the deadline when a device leaves this
	// server, so a deadline it comes back with is a new migration
	removals := map[string]func() error{
		"DeleteHostDEPAssignments": func() error {
			return ds.DeleteHostDEPAssignments(ctx, abmToken.ID, []string{migrated.HardwareSerial})
		},
		"MarkHostDEPAssignmentDeleted": func() error { return ds.MarkHostDEPAssignmentDeleted(ctx, migrated.ID) },
		"MarkHostDEPAssignmentsDeleted": func() error {
			return ds.MarkHostDEPAssignmentsDeleted(ctx, []uint{migrated.ID})
		},
	}
	for name, remove := range removals {
		upsertWithDeadline(migrated, firstDeadline)
		require.NoError(t, ds.SetHostMDMMigrationCompleted(ctx, migrated.ID), name)
		require.False(t, checkinInfo(migrated).MigrationInProgress, name)

		require.NoError(t, remove(), name)
		info = checkinInfo(migrated)
		require.False(t, info.DEPAssignedToFleet, name)
		require.Nil(t, info.MDMMigrationDeadline, name)
		require.Nil(t, info.MDMMigrationCompleted, name)

		upsertWithDeadline(migrated, secondDeadline)
		info = checkinInfo(migrated)
		require.True(t, info.DEPAssignedToFleet, name)
		require.True(t, info.MigrationInProgress, name)
	}
}

func testGetHostDEPAssignmentsByHostIDs(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	n := t.Name()

	newHost := func(suffix string) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:       fmt.Sprintf("%s-%s", n, suffix),
			OsqueryHostID:  new(fmt.Sprintf("osquery-%s-%s", n, suffix)),
			NodeKey:        new(fmt.Sprintf("nodekey-%s-%s", n, suffix)),
			UUID:           fmt.Sprintf("uuid-%s-%s", n, suffix),
			Platform:       "darwin",
			HardwareSerial: fmt.Sprintf("serial-%s-%s", n, suffix),
		})
		require.NoError(t, err)
		return h
	}

	assigned := newHost("assigned")
	deleted := newHost("deleted")
	unassigned := newHost("unassigned")

	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: n, EncryptedToken: []byte(uuid.NewString()), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)

	require.NoError(t, ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*assigned, *deleted}, abmToken.ID, make(map[uint]time.Time)))
	// Soft-delete one assignment so we can confirm it is excluded.
	require.NoError(t, ds.DeleteHostDEPAssignments(ctx, abmToken.ID, []string{deleted.HardwareSerial}))

	// No matching host IDs returns an empty result, not an error.
	res, err := ds.GetHostDEPAssignmentsByHostIDs(ctx, []uint{unassigned.ID})
	require.NoError(t, err)
	require.Empty(t, res)

	// Only the live assignment is returned, with its token and serial populated.
	res, err = ds.GetHostDEPAssignmentsByHostIDs(ctx, []uint{assigned.ID, deleted.ID, unassigned.ID})
	require.NoError(t, err)
	require.Len(t, res, 1)
	require.Equal(t, assigned.ID, res[0].HostID)
	require.Equal(t, assigned.HardwareSerial, res[0].HardwareSerial)
	require.NotNil(t, res[0].ABMTokenID)
	require.Equal(t, abmToken.ID, *res[0].ABMTokenID)
	require.Nil(t, res[0].DeletedAt)
}

func createRawAppleCmd(reqType, cmdUUID string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
    <key>Command</key>
    <dict>
        <key>ManagedOnly</key>
        <false/>
        <key>RequestType</key>
        <string>%s</string>
    </dict>
    <key>CommandUUID</key>
    <string>%s</string>
</dict>
</plist>`, reqType, cmdUUID)
}

func testMDMConfigAsset(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	assets := []fleet.MDMConfigAsset{
		{
			Name:  fleet.MDMAssetCACert,
			Value: []byte("a"),
		},
		{
			Name:  fleet.MDMAssetCAKey,
			Value: []byte("b"),
		},
	}
	wantAssets := map[fleet.MDMAssetName]fleet.MDMConfigAsset{}
	for _, a := range assets {
		wantAssets[a.Name] = a
	}
	err := ds.InsertMDMConfigAssets(ctx, assets, nil)
	require.NoError(t, err)

	a, err := ds.GetAllMDMConfigAssetsByName(ctx, []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetCAKey}, nil)
	require.NoError(t, err)
	for key, asset := range a {
		asset.MD5Checksum = ""
		a[key] = asset
	}
	require.Equal(t, wantAssets, a)

	h, err := ds.GetAllMDMConfigAssetsHashes(ctx, []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetCAKey})
	require.NoError(t, err)
	require.Len(t, h, 2)
	require.NotEmpty(t, h[fleet.MDMAssetCACert])
	require.NotEmpty(t, h[fleet.MDMAssetCAKey])

	// try to fetch an asset that doesn't exist
	var nfe fleet.NotFoundError
	a, err = ds.GetAllMDMConfigAssetsByName(ctx, []fleet.MDMAssetName{fleet.MDMAssetABMCert}, ds.writer(ctx))
	require.ErrorAs(t, err, &nfe)
	require.Nil(t, a)

	h, err = ds.GetAllMDMConfigAssetsHashes(ctx, []fleet.MDMAssetName{fleet.MDMAssetABMCert})
	require.ErrorAs(t, err, &nfe)
	require.Nil(t, h)

	// try to fetch a mix of assets that exist and doesn't exist
	a, err = ds.GetAllMDMConfigAssetsByName(ctx, []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetABMCert}, nil)
	require.ErrorIs(t, err, ErrPartialResult)
	require.Len(t, a, 1)

	h, err = ds.GetAllMDMConfigAssetsHashes(ctx, []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetABMCert})
	require.ErrorIs(t, err, ErrPartialResult)
	require.Len(t, h, 1)
	require.NotEmpty(t, h[fleet.MDMAssetCACert])

	// Replace the assets

	newAssets := []fleet.MDMConfigAsset{
		{
			Name:  fleet.MDMAssetCACert,
			Value: []byte("c"),
		},
		{
			Name:  fleet.MDMAssetCAKey,
			Value: []byte("d"),
		},
	}

	wantNewAssets := map[fleet.MDMAssetName]fleet.MDMConfigAsset{}
	for _, a := range newAssets {
		wantNewAssets[a.Name] = a
	}

	err = ds.ReplaceMDMConfigAssets(ctx, newAssets, nil)
	require.NoError(t, err)

	a, err = ds.GetAllMDMConfigAssetsByName(ctx, []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetCAKey}, ds.reader(ctx))
	require.NoError(t, err)
	for key, asset := range a {
		asset.MD5Checksum = ""
		a[key] = asset
	}
	require.Equal(t, wantNewAssets, a)

	h, err = ds.GetAllMDMConfigAssetsHashes(ctx, []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetCAKey})
	require.NoError(t, err)
	require.Len(t, h, 2)
	require.NotEmpty(t, h[fleet.MDMAssetCACert])
	require.NotEmpty(t, h[fleet.MDMAssetCAKey])

	// Soft delete the assets

	err = ds.DeleteMDMConfigAssetsByName(ctx, []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetCAKey})
	require.NoError(t, err)

	a, err = ds.GetAllMDMConfigAssetsByName(ctx, []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetCAKey}, nil)
	require.ErrorAs(t, err, &nfe)
	require.Nil(t, a)

	h, err = ds.GetAllMDMConfigAssetsHashes(ctx, []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetCAKey})
	require.ErrorAs(t, err, &nfe)
	require.Nil(t, h)

	// GetAllMDMConfigAssetsByNameIncludingDeleted returns soft-deleted rows,
	// newest first, with decrypted values. Both ca_cert rows ("a", then its
	// replacement "c") are now soft-deleted.
	deleted, err := ds.GetAllMDMConfigAssetsByNameIncludingDeleted(ctx, []fleet.MDMAssetName{fleet.MDMAssetCACert})
	require.NoError(t, err)
	require.Len(t, deleted, 2)
	require.Equal(t, fleet.MDMAssetCACert, deleted[0].Name)
	require.Equal(t, []byte("c"), deleted[0].Value)
	require.Equal(t, []byte("a"), deleted[1].Value)

	// Verify that they're still in the DB. Values should be encrypted.

	type assetRow struct {
		Name         string    `db:"name"`
		Value        []byte    `db:"value"`
		DeletionUUID string    `db:"deletion_uuid"`
		DeletedAt    time.Time `db:"deleted_at"`
	}

	var ar []assetRow

	err = sqlx.SelectContext(ctx, ds.reader(ctx), &ar, "SELECT name, value, deletion_uuid, deleted_at FROM mdm_config_assets")
	require.NoError(t, err)

	require.Len(t, ar, 4)

	expected := make(map[string]fleet.MDMConfigAsset)

	for _, a := range append(assets, newAssets...) {
		expected[string(a.Value)] = a
	}

	for _, got := range ar {
		d, err := decrypt(got.Value, ds.serverPrivateKey)
		require.NoError(t, err)
		require.Equal(t, expected[string(d)].Name, fleet.MDMAssetName(got.Name))
		require.NotEmpty(t, got.Value)
		require.Equal(t, expected[string(d)].Value, d)
		require.NotEmpty(t, got.DeletionUUID)
		require.NotEmpty(t, got.DeletedAt)
	}

	// Hard delete
	err = ds.HardDeleteMDMConfigAsset(ctx, fleet.MDMAssetCACert)
	require.NoError(t, err)
	a, err = ds.GetAllMDMConfigAssetsByName(ctx, []fleet.MDMAssetName{fleet.MDMAssetCACert, fleet.MDMAssetCAKey}, nil)
	require.ErrorAs(t, err, &nfe)
	require.Nil(t, a)

	var result bool
	err = sqlx.GetContext(ctx, ds.reader(ctx), &result, "SELECT 1 FROM mdm_config_assets WHERE name = ?", fleet.MDMAssetCACert)
	assert.ErrorIs(t, err, sql.ErrNoRows)

	// other (non-hard deleted asset still present)
	err = sqlx.GetContext(ctx, ds.reader(ctx), &result, "SELECT 1 FROM mdm_config_assets WHERE name = ?", fleet.MDMAssetCAKey)
	assert.NoError(t, err)
	assert.True(t, result)
}

func testMDMConfigAssetAIProviderKey(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	names := []fleet.MDMAssetName{fleet.MDMAssetAIProviderAPIKey}
	getKey := func() (string, error) {
		assets, err := ds.GetAllMDMConfigAssetsByName(ctx, names, nil)
		if err != nil {
			return "", err
		}
		return string(assets[fleet.MDMAssetAIProviderAPIKey].Value), nil
	}
	countRows := func(deleted bool) int {
		var n int
		where := "deleted_at IS NULL"
		if deleted {
			where = "deleted_at IS NOT NULL"
		}
		require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &n, "SELECT COUNT(*) FROM mdm_config_assets WHERE name = ? AND "+where, fleet.MDMAssetAIProviderAPIKey))
		return n
	}

	require.NoError(t, ds.InsertOrReplaceMDMConfigAsset(ctx, fleet.MDMConfigAsset{Name: fleet.MDMAssetAIProviderAPIKey, Value: []byte("key-1")}))
	key, err := getKey()
	require.NoError(t, err)
	require.Equal(t, "key-1", key)

	// Stored encrypted.
	var raw []byte
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &raw, "SELECT value FROM mdm_config_assets WHERE name = ? AND deleted_at IS NULL", fleet.MDMAssetAIProviderAPIKey))
	require.NotContains(t, string(raw), "key-1")

	// Replacing soft-deletes the old key.
	require.NoError(t, ds.InsertOrReplaceMDMConfigAsset(ctx, fleet.MDMConfigAsset{Name: fleet.MDMAssetAIProviderAPIKey, Value: []byte("key-2")}))
	key, err = getKey()
	require.NoError(t, err)
	require.Equal(t, "key-2", key)
	require.Equal(t, 1, countRows(false))
	require.Equal(t, 1, countRows(true))

	// After a private key change, the key can't be decrypted, which is told apart from other failures.
	privateKey := ds.serverPrivateKey
	ds.serverPrivateKey = strings.Repeat("x", len(privateKey))
	_, err = getKey()
	require.ErrorIs(t, err, fleet.ErrMDMConfigAssetUndecryptable)
	ds.serverPrivateKey = privateKey

	// Clearing soft-deletes it.
	require.NoError(t, ds.DeleteMDMConfigAssetsByName(ctx, names))
	_, err = getKey()
	require.True(t, fleet.IsNotFound(err))
	require.Equal(t, 0, countRows(false))
	require.Equal(t, 2, countRows(true))
}

func testListIOSAndIPadOSToRefetch(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	refetchInterval := 1 * time.Hour
	hostCount := 0
	newHost := func(platform string) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:       fmt.Sprintf("foobar%d", hostCount),
			OsqueryHostID:  ptr.String(fmt.Sprintf("foobar-%d", hostCount)),
			NodeKey:        ptr.String(fmt.Sprintf("foobar-%d", hostCount)),
			UUID:           fmt.Sprintf("foobar-%d", hostCount),
			Platform:       platform,
			HardwareSerial: fmt.Sprintf("foobar-%d", hostCount),
		})
		require.NoError(t, err)
		hostCount++
		return h
	}

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, abmToken.ID)

	// Test with no hosts.
	devices, err := ds.ListIOSAndIPadOSToRefetch(ctx, refetchInterval, 100)
	require.NoError(t, err)
	require.Empty(t, devices)

	// Create a placeholder macOS host.
	_ = newHost("darwin")

	// Mock results incoming from depsync.Syncer
	depDevices := []godep.Device{
		{SerialNumber: "iOS0_SERIAL", DeviceFamily: "iPhone", OpType: "added"},
		{SerialNumber: "iPadOS0_SERIAL", DeviceFamily: "iPad", OpType: "added"},
		{SerialNumber: "iPod_SERIAL", DeviceFamily: "iPod", OpType: "added"},
	}
	n, err := ds.IngestMDMAppleDevicesFromDEPSync(ctx, depDevices, abmToken.ID, fleet.ABDefaultTeams{})
	require.NoError(t, err)
	require.Equal(t, int64(3), n)

	// Hosts are not enrolled yet (e.g. DEP enrolled)
	devices, err = ds.ListIOSAndIPadOSToRefetch(ctx, refetchInterval, 100)
	require.NoError(t, err)
	require.Empty(t, devices)

	// Now simulate the initial MDM checkin of the devices.
	err = ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID:           "iOS0_UUID",
		HardwareSerial: "iOS0_SERIAL",
		HardwareModel:  "iPhone14,6",
		Platform:       "ios",
		OsqueryHostID:  ptr.String("iOS0_OSQUERY_HOST_ID"),
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	iOS0, err := ds.HostByIdentifier(ctx, "iOS0_SERIAL")
	require.NoError(t, err)
	nanoEnroll(t, ds, iOS0, false)
	err = ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID:           "iPadOS0_UUID",
		HardwareSerial: "iPadOS0_SERIAL",
		HardwareModel:  "iPad13,18",
		Platform:       "ipados",
		OsqueryHostID:  ptr.String("iPadOS0_OSQUERY_HOST_ID"),
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	iPadOS0, err := ds.HostByIdentifier(ctx, "iPadOS0_SERIAL")
	require.NoError(t, err)
	nanoEnroll(t, ds, iPadOS0, false)

	err = ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID:           "iPod_UUID",
		HardwareSerial: "iPod_SERIAL",
		HardwareModel:  "iPod 7",
		Platform:       "ios",
		OsqueryHostID:  ptr.String("iPod_OSQUERY_HOST_ID"),
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	iPod, err := ds.HostByIdentifier(ctx, "iPod_SERIAL")
	require.NoError(t, err)
	nanoEnroll(t, ds, iPod, false)

	// Test with hosts but empty state in nanomdm command tables.
	devices, err = ds.ListIOSAndIPadOSToRefetch(ctx, refetchInterval, 100)
	require.NoError(t, err)
	require.Len(t, devices, 3)
	uuids := []string{devices[0].UUID, devices[1].UUID, devices[2].UUID}
	sort.Slice(uuids, func(i, j int) bool {
		return uuids[i] < uuids[j]
	})
	assert.Equal(t, uuids, []string{"iOS0_UUID", "iPadOS0_UUID", "iPod_UUID"})
	assert.Empty(t, devices[0].CommandsAlreadySent)
	assert.Empty(t, devices[1].CommandsAlreadySent)
	assert.Empty(t, devices[2].CommandsAlreadySent)

	// Simulate the DeviceInformation ack handler clearing refetch_requested on
	// all three devices: from now on, only the staleness check (or a new
	// manual refetch) drives them back into the list.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE hosts SET refetch_requested = 0 WHERE id IN (?, ?, ?)`,
			iOS0.ID, iPadOS0.ID, iPod.ID)
		return err
	})

	// Set iOS detail_updated_at as 30 minutes in the past.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE hosts SET detail_updated_at = DATE_SUB(NOW(), INTERVAL 30 MINUTE) WHERE id = ?`, iOS0.ID)
		return err
	})

	// iOS device should not be returned because it was refetched recently
	devices, err = ds.ListIOSAndIPadOSToRefetch(ctx, refetchInterval, 100)
	require.NoError(t, err)
	require.Len(t, devices, 2)
	require.Equal(t, devices[0].UUID, "iPadOS0_UUID")
	require.Equal(t, devices[1].UUID, "iPod_UUID")

	// Set iPadOS detail_updated_at as 30 minutes in the past.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE hosts SET detail_updated_at = DATE_SUB(NOW(), INTERVAL 30 MINUTE) WHERE id = ?`, iPadOS0.ID)
		return err
	})

	// two devices are up to date now, only iPod should be returned
	devices, err = ds.ListIOSAndIPadOSToRefetch(ctx, refetchInterval, 100)
	require.NoError(t, err)
	require.Len(t, devices, 1)
	require.Equal(t, devices[0].UUID, "iPod_UUID")

	// set iPod device detail_updated_at as 30 minutes in the past.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE hosts SET detail_updated_at = DATE_SUB(NOW(), INTERVAL 30 MINUTE) WHERE id = ?`, iPod.ID)
		return err
	})

	// all devices are up to date now, none should be returned
	devices, err = ds.ListIOSAndIPadOSToRefetch(ctx, refetchInterval, 100)
	require.NoError(t, err)
	require.Empty(t, devices)

	// Set iOS detail_updated_at as 2 hours in the past.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE hosts SET detail_updated_at = DATE_SUB(NOW(), INTERVAL 2 HOUR) WHERE id = ?`, iOS0.ID)
		return err
	})

	// iOS device be returned because it is out of date.
	devices, err = ds.ListIOSAndIPadOSToRefetch(ctx, refetchInterval, 100)
	require.NoError(t, err)
	require.Len(t, devices, 1)
	require.Equal(t, devices[0].UUID, "iOS0_UUID")
	assert.Empty(t, devices[0].CommandsAlreadySent)

	// Update commands already sent to the devices and check that they are returned.
	require.NoError(t, ds.AddHostMDMCommands(ctx, []fleet.HostMDMCommand{{
		HostID:      iOS0.ID,
		CommandType: fleet.RefetchAppsCommandUUIDPrefix,
	}}))
	devices, err = ds.ListIOSAndIPadOSToRefetch(ctx, refetchInterval, 100)
	require.NoError(t, err)
	require.Len(t, devices, 1)
	require.Equal(t, devices[0].UUID, "iOS0_UUID")
	require.Len(t, devices[0].CommandsAlreadySent, 1)
	assert.Equal(t, fleet.RefetchAppsCommandUUIDPrefix, devices[0].CommandsAlreadySent[0])

	// set iOS device to not be enabled in fleet MDM. No devices should be returned.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE nano_enrollments SET enabled = 0 WHERE id = ?`, iOS0.UUID)
		return err
	})
	devices, err = ds.ListIOSAndIPadOSToRefetch(ctx, refetchInterval, 100)
	require.NoError(t, err)
	require.Empty(t, devices)
}

func testListIOSAndIPadOSToRefetchBatching(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	newMobileHost := func(name, platform string, detailAge time.Duration, refetchRequested bool) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:         name,
			UUID:             name + "-uuid",
			HardwareSerial:   name + "-serial",
			Platform:         platform,
			DetailUpdatedAt:  time.Now().Add(-detailAge),
			RefetchRequested: refetchRequested,
		})
		require.NoError(t, err)
		nanoEnroll(t, ds, h, false)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO host_mdm (host_id, enrolled, server_url) VALUES (?, 1, '')`, h.ID)
			return err
		})
		return h
	}
	trackAll := func(h *fleet.Host) {
		require.NoError(t, ds.AddHostMDMCommands(ctx, []fleet.HostMDMCommand{
			{HostID: h.ID, CommandType: fleet.RefetchAppsCommandUUIDPrefix},
			{HostID: h.ID, CommandType: fleet.RefetchCertsCommandUUIDPrefix},
			{HostID: h.ID, CommandType: fleet.RefetchDeviceCommandUUIDPrefix},
		}))
	}
	uuids := func(devices []fleet.AppleDevicesToRefetch) []string {
		var out []string
		for _, d := range devices {
			out = append(out, d.UUID)
		}
		return out
	}

	// Offline hosts: stalest of all, every refetch command still outstanding.
	for i := range 3 {
		trackAll(newMobileHost(fmt.Sprintf("offline%d", i), "ios", 48*time.Hour, false))
	}
	stale5h := newMobileHost("stale5h", "ipados", 5*time.Hour, false)
	newMobileHost("stale3h", "ios", 3*time.Hour, false)
	newMobileHost("stale2h", "ipados", 2*time.Hour, false)
	newMobileHost("fresh", "ios", 10*time.Minute, false)
	newMobileHost("requested", "ipados", 10*time.Minute, true)
	newMobileHost("mac", "darwin", 5*time.Hour, false)

	// Requested hosts come first, then stalest; offline hosts don't take slots.
	devices, err := ds.ListIOSAndIPadOSToRefetch(ctx, time.Hour, 3)
	require.NoError(t, err)
	require.Equal(t, []string{"requested-uuid", "stale5h-uuid", "stale3h-uuid"}, uuids(devices))

	devices, err = ds.ListIOSAndIPadOSToRefetch(ctx, time.Hour, 10)
	require.NoError(t, err)
	require.Equal(t, []string{"requested-uuid", "stale5h-uuid", "stale3h-uuid", "stale2h-uuid"}, uuids(devices))

	// A host with only some commands outstanding still needs the rest.
	require.NoError(t, ds.AddHostMDMCommands(ctx, []fleet.HostMDMCommand{
		{HostID: stale5h.ID, CommandType: fleet.RefetchCertsCommandUUIDPrefix},
	}))
	devices, err = ds.ListIOSAndIPadOSToRefetch(ctx, time.Hour, 2)
	require.NoError(t, err)
	require.Len(t, devices, 2)
	require.Equal(t, []string{"requested-uuid", "stale5h-uuid"}, uuids(devices))
	require.Equal(t, fleet.MDMCommandsAlreadySent{fleet.RefetchCertsCommandUUIDPrefix}, devices[1].CommandsAlreadySent)
	require.Empty(t, devices[0].CommandsAlreadySent)
}

func testListAppleMDMOnlyDevicesToRefetchIncludesTvOS(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	createBuiltinLabels(t, ds)

	// Apple TVs must be picked up by the same refetcher as iPhones/iPads: they
	// have no osquery, so this cron is the only source of their inventory.
	err := ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID:           "tvOS0_UUID",
		HardwareSerial: "tvOS0_SERIAL",
		HardwareModel:  "AppleTV14,1",
		Platform:       "tvos",
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	tvOS0, err := ds.HostByIdentifier(ctx, "tvOS0_SERIAL")
	require.NoError(t, err)
	nanoEnroll(t, ds, tvOS0, false)

	// Freshly enrolled: refetch_requested carries it into the very next tick
	// rather than waiting out the staleness window.
	require.True(t, tvOS0.RefetchRequested)

	devices, err := ds.ListIOSAndIPadOSToRefetch(ctx, 1*time.Hour, 10)
	require.NoError(t, err)
	require.Len(t, devices, 1)
	require.Equal(t, "tvOS0_UUID", devices[0].UUID)
	// The refetcher buckets by platform to pick the right DeviceInformation
	// query keys, so the platform has to come back with the row.
	require.Equal(t, "tvos", devices[0].Platform)

	// Once the DeviceInformation ack clears the flag, only staleness brings it back.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`UPDATE hosts SET refetch_requested = 0, detail_updated_at = DATE_SUB(NOW(), INTERVAL 30 MINUTE) WHERE id = ?`, tvOS0.ID)
		return err
	})
	devices, err = ds.ListIOSAndIPadOSToRefetch(ctx, 1*time.Hour, 10)
	require.NoError(t, err)
	require.Empty(t, devices)

	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`UPDATE hosts SET detail_updated_at = DATE_SUB(NOW(), INTERVAL 2 HOUR) WHERE id = ?`, tvOS0.ID)
		return err
	})
	devices, err = ds.ListIOSAndIPadOSToRefetch(ctx, 1*time.Hour, 10)
	require.NoError(t, err)
	require.Len(t, devices, 1)
	require.Equal(t, "tvOS0_UUID", devices[0].UUID)

	// The reviver re-creates Apple TVs that check in after being deleted from
	// Fleet, same as iPhones/iPads.
	ids, err := ds.ListMDMAppleEnrolledIPhoneIpadDeletedFromFleet(ctx, 10)
	require.NoError(t, err)
	require.Empty(t, ids)

	require.NoError(t, ds.DeleteHost(ctx, tvOS0.ID))

	ids, err = ds.ListMDMAppleEnrolledIPhoneIpadDeletedFromFleet(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, []string{"tvOS0_UUID"}, ids)
}

func testMDMAppleUpsertHostTvOS(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	createBuiltinLabels(t, ds)

	tvOSHost := &fleet.Host{
		UUID:           "tvos-uuid",
		HardwareSerial: "tvos-serial",
		HardwareModel:  "AppleTV14,1",
		Platform:       "tvos",
	}

	// Insert path.
	require.NoError(t, ds.MDMAppleUpsertHost(ctx, tvOSHost, fleet.PersonalEnrollmentTypeNone))
	host, err := ds.HostByIdentifier(ctx, "tvos-serial")
	require.NoError(t, err)
	require.Equal(t, "tvos", host.Platform)
	require.Equal(t, "AppleTV14,1", host.HardwareModel)
	require.True(t, host.RefetchRequested)
	// MDM-only devices get last_enrolled_at from the MDM enroll, not osquery.
	require.NotEqual(t, "2000-01-01 00:00:00 +0000 UTC", host.LastEnrolledAt.String())

	// The host lands in the tvOS builtin label, not macOS.
	labels, err := ds.ListLabelsForHost(ctx, host.ID)
	require.NoError(t, err)
	labelNames := make([]string, 0, len(labels))
	for _, l := range labels {
		labelNames = append(labelNames, l.Name)
	}
	require.ElementsMatch(t, []string{"All Hosts", fleet.BuiltinLabelTvOS}, labelNames)

	// Update path.
	require.NoError(t, ds.MDMAppleUpsertHost(ctx, tvOSHost, fleet.PersonalEnrollmentTypeNone))
	host, err = ds.HostByIdentifier(ctx, "tvos-serial")
	require.NoError(t, err)
	require.Equal(t, "tvos", host.Platform)
	require.True(t, host.RefetchRequested)
}

func testIngestMDMAppleDevicesFromDEPSyncTvOSTeam(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	tvOSTeam, err := ds.NewTeam(ctx, &fleet.Team{Name: "Apple TVs"})
	require.NoError(t, err)
	macOSTeam, err := ds.NewTeam(ctx, &fleet.Team{Name: "Workstations"})
	require.NoError(t, err)

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{
		OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour),
	})
	require.NoError(t, err)

	depDevices := []godep.Device{
		{SerialNumber: "tvOS0_SERIAL", DeviceFamily: "AppleTV", OpType: "added"},
		{SerialNumber: "mac0_SERIAL", DeviceFamily: "Mac", OpType: "added"},
	}
	n, err := ds.IngestMDMAppleDevicesFromDEPSync(ctx, depDevices, abmToken.ID, fleet.ABDefaultTeams{
		MacOS: macOSTeam,
		TvOS:  tvOSTeam,
	})
	require.NoError(t, err)
	require.Equal(t, int64(2), n)

	// Before tvOS had its own default team, Apple TVs fell through to the macOS
	// team; they must now land in the tvOS team instead.
	tvOSHost, err := ds.HostByIdentifier(ctx, "tvOS0_SERIAL")
	require.NoError(t, err)
	require.Equal(t, "tvos", tvOSHost.Platform)
	require.NotNil(t, tvOSHost.TeamID)
	require.Equal(t, tvOSTeam.ID, *tvOSHost.TeamID)

	macHost, err := ds.HostByIdentifier(ctx, "mac0_SERIAL")
	require.NoError(t, err)
	require.NotNil(t, macHost.TeamID)
	require.Equal(t, macOSTeam.ID, *macHost.TeamID)
}

func testABMTokenTvOSDefaultTeam(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "Apple TVs"})
	require.NoError(t, err)

	encTok := uuid.NewString()
	tok, err := ds.InsertABMToken(ctx, &fleet.ABMToken{
		OrganizationName:  "org",
		EncryptedToken:    []byte(encTok),
		RenewAt:           time.Now().Add(365 * 24 * time.Hour),
		TvOSDefaultTeamID: &team.ID,
	})
	require.NoError(t, err)

	// Round-trips through both read paths, including the composed team object
	// the API returns.
	byID, err := ds.GetABMTokenByID(ctx, tok.ID)
	require.NoError(t, err)
	require.NotNil(t, byID.TvOSDefaultTeamID)
	require.Equal(t, team.ID, *byID.TvOSDefaultTeamID)
	require.Equal(t, team.Name, byID.TvOSTeam.Name)
	require.Equal(t, team.ID, byID.TvOSTeam.ID)

	listed, err := ds.ListABMTokens(ctx)
	require.NoError(t, err)
	require.Len(t, listed, 1)
	require.NotNil(t, listed[0].TvOSDefaultTeamID)
	require.Equal(t, team.ID, *listed[0].TvOSDefaultTeamID)
	require.Equal(t, team.Name, listed[0].TvOSTeam.Name)

	// The token shows up when looking for tokens tied to the team.
	orgNames, err := ds.GetABMTokenOrgNamesAssociatedWithTeam(ctx, &team.ID)
	require.NoError(t, err)
	require.Contains(t, orgNames, "org")

	// Clearing it back to "Unassigned" persists and reads back as such.
	byID.TvOSDefaultTeamID = nil
	require.NoError(t, ds.SaveABMToken(ctx, byID))

	cleared, err := ds.GetABMTokenByID(ctx, tok.ID)
	require.NoError(t, err)
	require.Nil(t, cleared.TvOSDefaultTeamID)
	require.Equal(t, fleet.DisplayNameNoTeam, cleared.TvOSTeam.Name)
	require.Zero(t, cleared.TvOSTeam.ID)
}

func testMDMAppleUpsertHostIOSIPadOS(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	createBuiltinLabels(t, ds)

	for i, platform := range []string{"ios", "ipados"} {
		// Upsert first to test insertMDMAppleHostDB.
		err := ds.MDMAppleUpsertHost(ctx, &fleet.Host{
			UUID:           fmt.Sprintf("test-uuid-%d", i),
			HardwareSerial: fmt.Sprintf("test-serial-%d", i),
			HardwareModel:  "test-hw-model",
			Platform:       platform,
		}, fleet.PersonalEnrollmentTypeNone)
		require.NoError(t, err)
		h, err := ds.HostByIdentifier(ctx, fmt.Sprintf("test-uuid-%d", i))
		require.NoError(t, err)
		// iOS/iPadOS hosts are enrolled with refetch_requested=true so the
		// iphone_ipad_refetcher cron picks them up on its next tick (the
		// flag is cleared by the DeviceInformation ack handler).
		require.True(t, h.RefetchRequested)
		require.Less(t, time.Since(h.LastEnrolledAt), 1*time.Hour) // check it's not in the date in the 2000 we use as "Never".
		require.Equal(t, "test-hw-model", h.HardwareModel)

		labels, err := ds.ListLabelsForHost(ctx, h.ID)
		require.NoError(t, err)
		require.Len(t, labels, 2)
		sort.Slice(labels, func(i, j int) bool {
			return labels[i].ID < labels[j].ID
		})
		require.Equal(t, "All Hosts", labels[0].Name)
		if i == 0 {
			require.Equal(t, "iOS", labels[1].Name)
		} else {
			require.Equal(t, "iPadOS", labels[1].Name)
		}

		// Insert again to test updateMDMAppleHostDB.
		err = ds.MDMAppleUpsertHost(ctx, &fleet.Host{
			UUID:           fmt.Sprintf("test-uuid-%d", i),
			HardwareSerial: fmt.Sprintf("test-serial-%d", i),
			HardwareModel:  "test-hw-model-2",
			Platform:       platform,
		}, fleet.PersonalEnrollmentTypeNone)
		require.NoError(t, err)
		h, err = ds.HostByIdentifier(ctx, fmt.Sprintf("test-uuid-%d", i))
		require.NoError(t, err)
		// updateMDMAppleHostDB also sets refetch_requested=true for iOS/iPadOS
		// on re-enrollment, so the cron picks up re-enrolled BYOD devices too.
		require.True(t, h.RefetchRequested)
		require.Less(t, time.Since(h.LastEnrolledAt), 1*time.Hour) // check it's not in the date in the 2000 we use as "Never".
		require.Equal(t, "test-hw-model-2", h.HardwareModel)

		labels, err = ds.ListLabelsForHost(ctx, h.ID)
		require.NoError(t, err)
		require.Len(t, labels, 2)
		sort.Slice(labels, func(i, j int) bool {
			return labels[i].ID < labels[j].ID
		})
		require.Equal(t, "All Hosts", labels[0].Name)
		if i == 0 {
			require.Equal(t, "iOS", labels[1].Name)
		} else {
			require.Equal(t, "iPadOS", labels[1].Name)
		}
	}

	err := ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID:           "test-uuid-2",
		HardwareSerial: "test-serial-2",
		HardwareModel:  "test-hw-model",
		Platform:       "darwin",
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	h, err := ds.HostByIdentifier(ctx, "test-uuid-2")
	require.NoError(t, err)
	require.Equal(t, true, h.RefetchRequested)
	require.Less(t, 1*time.Hour, time.Since(h.LastEnrolledAt)) // check it's in the date in the 2000 we use as "Never".
	labels, err := ds.ListLabelsForHost(ctx, h.ID)
	require.NoError(t, err)
	require.Len(t, labels, 2)
	require.Equal(t, "All Hosts", labels[0].Name)
	require.Equal(t, "macOS", labels[1].Name)
}

// testMDMAppleUpsertHostPersonalEnrollment guards the BYOD signal through the
// Apple Authenticate flow: host_mdm.is_personal_enrollment must track the
// fromPersonalEnrollment flag on every upsert, including when a host_mdm row
// already exists. Regression test for the upsert dropping the flag on conflict
// (ON DUPLICATE KEY UPDATE only rewrote `enrolled`), which left re-enrolling
// devices stuck at their previous value.
func testMDMAppleUpsertHostPersonalEnrollment(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	createBuiltinLabels(t, ds)

	readPersonalEnrollment := func(hostID uint) bool {
		var isPersonal bool
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &isPersonal,
				`SELECT is_personal_enrollment FROM host_mdm WHERE host_id = ?`, hostID)
		})
		return isPersonal
	}

	upsert := func(uuid string, personal bool) uint {
		err := ds.MDMAppleUpsertHost(ctx, &fleet.Host{
			UUID:           uuid,
			HardwareSerial: "serial-" + uuid,
			HardwareModel:  "iPad13,1",
			Platform:       "ipados",
		}, manualProfileIf(personal))
		require.NoError(t, err)
		h, err := ds.HostByIdentifier(ctx, uuid)
		require.NoError(t, err)
		return h.ID
	}

	// Company-owned device that later re-enrolls as BYOD. The second upsert hits
	// updateMDMAppleHostDB with an existing host_mdm row, so the flag must flip.
	hostID := upsert("company-then-byod", false)
	require.False(t, readPersonalEnrollment(hostID), "initial company-owned enrollment should not be personal")

	require.Equal(t, hostID, upsert("company-then-byod", true))
	require.True(t, readPersonalEnrollment(hostID), "re-enrolling as BYOD must set is_personal_enrollment")

	// Re-enrolling the same device as company-owned again must clear the flag,
	// matching the ABM/DEP resync path (fromPersonalEnrollment=false).
	require.Equal(t, hostID, upsert("company-then-byod", false))
	require.False(t, readPersonalEnrollment(hostID), "re-enrolling as company-owned must clear is_personal_enrollment")

	// A brand-new host inserted directly as BYOD (insertMDMAppleHostDB path).
	byodID := upsert("byod-first", true)
	require.True(t, readPersonalEnrollment(byodID), "fresh BYOD enrollment should be personal")
}

// testMDMAppleUpsertHostPersonalEnrollmentClearsStaleVitals is a regression
// test for stale PII (service subscription phone numbers, push token, etc.)
// persisting under a host_uuid after it transitions from company-owned to
// personal (BYOD): matchHostDuringEnrollment reuses the same host row, and
// the command-level BYOD gating in commander.go only prevents *new* fields
// from being requested/stored going forward -- it doesn't clear whatever was
// already stored under the prior, non-personal enrollment.
func testMDMAppleUpsertHostPersonalEnrollmentClearsStaleVitals(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	createBuiltinLabels(t, ds)

	const hostUUID = "company-then-byod-vitals"

	upsert := func(personal bool) {
		err := ds.MDMAppleUpsertHost(ctx, &fleet.Host{
			UUID:           hostUUID,
			HardwareSerial: "serial-" + hostUUID,
			HardwareModel:  "iPad13,1",
			Platform:       "ipados",
		}, manualProfileIf(personal))
		require.NoError(t, err)
	}

	countRows := func(table string) int {
		var n int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &n, fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE host_uuid = ?`, table), hostUUID) //nolint:gosec // table is a fixed literal at each call site, not user input
		})
		return n
	}

	upsert(false) // company-owned enrollment

	// Simulate a company-owned refetch populating the fuller vitals set,
	// including PII that must not survive a switch to BYOD.
	vitals := fleet.MDMAppleDeviceVitals{
		UDID:         new(hostUUID),
		BatteryLevel: new(0.87),
		ServiceSubscriptions: []fleet.MDMAppleServiceSubscription{
			{Slot: "CTSubscriptionSlotOne", PhoneNumber: new("+15555550100")},
		},
	}
	require.NoError(t, ds.SetOrUpdateHostMDMAppleDeviceVitals(ctx, hostUUID, vitals))
	require.Equal(t, 1, countRows("host_mdm_apple_device_vitals"))
	require.Equal(t, 1, countRows("host_mdm_apple_service_subscriptions"))

	// Re-enrolling the same device as BYOD must clear the vitals collected
	// under the prior company-owned enrollment.
	upsert(true)
	require.Equal(t, 0, countRows("host_mdm_apple_device_vitals"),
		"vitals from the prior company-owned enrollment must be cleared on transition to BYOD")
	require.Equal(t, 0, countRows("host_mdm_apple_service_subscriptions"),
		"service subscriptions from the prior company-owned enrollment must be cleared on transition to BYOD")

	// A subsequent BYOD-safe refetch does insert a row here: WiFiMAC and
	// IsMDMLostModeEnabled are among the pre-existing 9 keys Fleet requests
	// regardless of enrollment type (see byodDeviceInformationQueryKeys in
	// server/mdm/apple/commander.go) and happen to also be columns on this
	// table -- but never any of the 26 new, PII-bearing fields (UDID,
	// BatteryLevel, ServiceSubscriptions, etc. all stay nil/absent).
	require.NoError(t, ds.SetOrUpdateHostMDMAppleDeviceVitals(ctx, hostUUID, fleet.MDMAppleDeviceVitals{
		WiFiMAC:              new("a4:83:e7:12:34:57"),
		IsMDMLostModeEnabled: new(false),
	}))
	require.Equal(t, 1, countRows("host_mdm_apple_device_vitals"))

	// Re-enrolling again as BYOD (no change in classification) must not wipe
	// the vitals collected since the transition.
	upsert(true)
	require.Equal(t, 1, countRows("host_mdm_apple_device_vitals"),
		"re-enrolling as BYOD again with no classification change must not clear existing vitals")
}

// testMDMAppleUpsertHostPersonalEnrollmentClearsStaleVitalsUUIDChange is a
// regression test for a variant of the above: matchHostDuringEnrollment can
// match an existing host by hardware serial even when the incoming UUID
// differs from what's currently stored (e.g. a device re-enrolling with a
// new UDID). updateMDMAppleHostDB's UPDATE hosts SET ... uuid = ? changes
// hosts.uuid to the new value -- the BYOD cleanup must delete rows keyed by
// the host's *previous* UUID (which is what the stale vitals are actually
// stored under), not the new one the checkin reports.
func testMDMAppleUpsertHostPersonalEnrollmentClearsStaleVitalsUUIDChange(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	createBuiltinLabels(t, ds)

	const (
		serial  = "serial-uuid-change"
		oldUUID = "old-uuid-company-owned"
		newUUID = "new-uuid-byod"
	)

	countRows := func(table, uuid string) int {
		var n int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &n, fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE host_uuid = ?`, table), uuid) //nolint:gosec // table is a fixed literal at each call site, not user input
		})
		return n
	}

	err := ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID:           oldUUID,
		HardwareSerial: serial,
		HardwareModel:  "iPad13,1",
		Platform:       "ipados",
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	// Simulate a company-owned refetch populating PII that must not survive
	// a switch to BYOD.
	require.NoError(t, ds.SetOrUpdateHostMDMAppleDeviceVitals(ctx, oldUUID, fleet.MDMAppleDeviceVitals{
		ServiceSubscriptions: []fleet.MDMAppleServiceSubscription{
			{Slot: "CTSubscriptionSlotOne", PhoneNumber: new("+15555550100")},
		},
	}))
	require.Equal(t, 1, countRows("host_mdm_apple_device_vitals", oldUUID))
	require.Equal(t, 1, countRows("host_mdm_apple_service_subscriptions", oldUUID))

	// Re-enroll the same hardware serial as BYOD, but with a different
	// incoming UUID -- matched via hardware_serial, not uuid.
	err = ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID:           newUUID,
		HardwareSerial: serial,
		HardwareModel:  "iPad13,1",
		Platform:       "ipados",
	}, fleet.PersonalEnrollmentTypeManualProfile)
	require.NoError(t, err)

	require.Equal(t, 0, countRows("host_mdm_apple_device_vitals", oldUUID),
		"vitals keyed by the host's previous UUID must be cleared on transition to BYOD")
	require.Equal(t, 0, countRows("host_mdm_apple_service_subscriptions", oldUUID),
		"service subscriptions keyed by the host's previous UUID must be cleared on transition to BYOD")
}

// Tests that we upsert the correct enrollment type on re-enrollment sync etc. Check-in becomes an authoritative source
// of truth to set all values, and sets installed_from_dep to true if a host_dep_assignment row exists.
func testMDMAppleUpsertHostEnrollmentTypeOnReenrollment(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	createBuiltinLabels(t, ds)

	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{
		OrganizationName: "unused",
		EncryptedToken:   []byte(uuid.NewString()),
		RenewAt:          time.Now().Add(365 * 24 * time.Hour),
	})
	require.NoError(t, err)

	enrollmentStatus := func(t *testing.T, hostID uint) *string {
		t.Helper()
		var status *string
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &status,
				`SELECT enrollment_status FROM host_mdm WHERE host_id = ?`, hostID)
		})
		return status
	}

	requireEnrollment := func(t *testing.T, hostID uint, wantFromDEP, wantPersonal bool, wantStatus string) {
		t.Helper()
		hmdm, err := ds.GetHostMDM(ctx, hostID)
		require.NoError(t, err)
		require.True(t, hmdm.Enrolled, "host should be enrolled")
		require.Equal(t, wantFromDEP, hmdm.InstalledFromDep, "installed_from_dep")
		require.Equal(t, wantPersonal, hmdm.IsPersonalEnrollment, "is_personal_enrollment")
		status := enrollmentStatus(t, hostID)
		require.NotNil(t, status, "enrollment_status must not be NULL")
		require.Equal(t, wantStatus, *status)
	}

	// checkin simulates the Apple Authenticate flow
	// (resetApple -> MDMAppleUpsertHost) for the device with this serial.
	checkin := func(t *testing.T, serial, hostUUID string, personal bool) uint {
		t.Helper()
		require.NoError(t, ds.MDMAppleUpsertHost(ctx, &fleet.Host{
			UUID:           hostUUID,
			HardwareSerial: serial,
			HardwareModel:  "iPhone14,2",
			Platform:       "ios",
		}, manualProfileIf(personal)))
		h, err := ds.HostByIdentifier(ctx, hostUUID)
		require.NoError(t, err)
		return h.ID
	}

	// assignInABM is the "existing host newly assigned in ABM" path that
	// DEPService.RunAssigner takes for serials Fleet already knows about.
	assignInABM := func(t *testing.T, hostID uint, serial string) {
		t.Helper()
		require.NoError(t, ds.UpsertMDMAppleHostDEPAssignments(ctx,
			[]fleet.Host{{ID: hostID, HardwareSerial: serial}},
			abmToken.ID, make(map[uint]time.Time)))
	}

	// depSync is the "serial appeared in ABM for the first time" path, which
	// creates the host row up front in the Pending state.
	depSync := func(t *testing.T, serial string) uint {
		t.Helper()
		_, err := ds.IngestMDMAppleDevicesFromDEPSync(ctx,
			[]godep.Device{{SerialNumber: serial, DeviceFamily: "iPhone", OpType: "added"}},
			abmToken.ID, fleet.ABDefaultTeams{})
		require.NoError(t, err)
		h, err := ds.HostByIdentifier(ctx, serial)
		require.NoError(t, err)
		return h.ID
	}

	t.Run("manual enrollment then ADE after a wipe", func(t *testing.T) {
		const serial = "REENROLL-MANUAL-TO-ADE"

		hostID := checkin(t, serial, "uuid-manual-to-ade", false)
		requireEnrollment(t, hostID, false, false, fleet.MDMEnrollmentStatusManual)

		// Device is wiped locally: Fleet gets no CheckOut, so host_mdm keeps
		// saying "enrolled, manual". IT then assigns it in ABM.
		assignInABM(t, hostID, serial)

		// It comes back through Setup Assistant as an ADE device.
		require.Equal(t, hostID, checkin(t, serial, "uuid-manual-to-ade", false))
		requireEnrollment(t, hostID, true, false, fleet.MDMEnrollmentStatusAutomatic)
	})

	t.Run("ADE enrollment then removed from AB then manual", func(t *testing.T) {
		// The reverse transition: once the AB assignment is gone the host is
		// no longer company-owned and must stop reporting as such.
		// Side note: only happens if released in AB (and we don't get the op_type=removed), not via the new release from AB in fleet as that deletes the host_dep_assignment row.
		const serial = "REENROLL-ADE-TO-MANUAL"

		hostID := depSync(t, serial)
		pending := enrollmentStatus(t, hostID)
		require.NotNil(t, pending)
		require.Equal(t, fleet.MDMEnrollmentStatusPending, *pending)

		require.Equal(t, hostID, checkin(t, serial, "uuid-ade-to-manual", false))
		requireEnrollment(t, hostID, true, false, fleet.MDMEnrollmentStatusAutomatic)

		require.NoError(t, ds.DeleteHostDEPAssignments(ctx, abmToken.ID, []string{serial}))

		require.Equal(t, hostID, checkin(t, serial, "uuid-ade-to-manual", false))
		requireEnrollment(t, hostID, false, false, fleet.MDMEnrollmentStatusManual)
	})

	t.Run("ADE enrollment then personal re-enrollment", func(t *testing.T) {
		// installed_from_dep and is_personal_enrollment must never both be set:
		// the generated column has no CASE arm for that pair, so the host would
		// drop out of every enrollment-status filter with a NULL status.
		const serial = "REENROLL-ADE-TO-PERSONAL"

		hostID := depSync(t, serial)
		require.Equal(t, hostID, checkin(t, serial, "uuid-ade-to-personal", false))
		requireEnrollment(t, hostID, true, false, fleet.MDMEnrollmentStatusAutomatic)

		// Re-enrolls as BYOD while the ABM assignment is still live. Personal
		// wins over the DEP assignment.
		require.Equal(t, hostID, checkin(t, serial, "uuid-ade-to-personal", true))
		requireEnrollment(t, hostID, false, true, fleet.MDMEnrollmentStatusManualPersonal)
	})

	t.Run("ADE check-in lands before the AB sync records the assignment", func(t *testing.T) {
		// Opposite ordering, same wrong outcome: the check-in creates the host
		// row before host_dep_assignments exists, and the later sync skips it
		// because unmanagedHostIDs only covers hosts with enrolled = 0.
		const serial = "REENROLL-CHECKIN-FIRST"

		hostID := checkin(t, serial, "uuid-checkin-first", false)
		requireEnrollment(t, hostID, false, false, fleet.MDMEnrollmentStatusManual)

		assignInABM(t, hostID, serial)
		requireEnrollment(t, hostID, true, false, fleet.MDMEnrollmentStatusAutomatic)
	})

	t.Run("Fleet-enrolled host whose serial first appears in a full ABM sync", func(t *testing.T) {
		// Same promote step as the subtest above, reached through the other
		// caller: IngestMDMAppleDevicesFromDEPSync rather than
		// UpsertMDMAppleHostDEPAssignments. createHostFromMDMDB skips the host
		// (unmanagedHostIDs excludes enrolled = 1), so only the assignment
		// upsert can put it right.
		const serial = "REENROLL-SYNC-AFTER-MANUAL"

		hostID := checkin(t, serial, "uuid-sync-after-manual", false)
		requireEnrollment(t, hostID, false, false, fleet.MDMEnrollmentStatusManual)

		require.Equal(t, hostID, depSync(t, serial))
		requireEnrollment(t, hostID, true, false, fleet.MDMEnrollmentStatusAutomatic)
	})

	t.Run("host enrolled in a third-party MDM is left alone", func(t *testing.T) {
		// Guards the reason the narrow ON DUPLICATE existed in the first place:
		// a host being migrated from another MDM shows up in ABM before it ever
		// talks to Fleet, and neither the sync nor the assignment upsert may
		// rewrite its MDM info.
		const serial = "REENROLL-THIRD-PARTY"

		host, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:       "third-party-mdm-host",
			OsqueryHostID:  new(serial),
			NodeKey:        new(serial),
			UUID:           "uuid-third-party",
			HardwareSerial: serial,
			Platform:       "darwin",
		})
		require.NoError(t, err)

		require.NoError(t, ds.SetOrUpdateMDMData(
			ctx, host.ID,
			false, // isServer
			true,  // enrolled
			"https://test.jamfcloud.com/mdm",
			false, // installedFromDep
			fleet.WellKnownMDMJamf,
			"",                               // fleetEnrollmentRef
			fleet.PersonalEnrollmentTypeNone, // isPersonalEnrollment
		))

		assignInABM(t, host.ID, serial)
		_, err = ds.IngestMDMAppleDevicesFromDEPSync(ctx,
			[]godep.Device{{SerialNumber: serial, DeviceFamily: "Mac", OpType: "added"}},
			abmToken.ID, fleet.ABDefaultTeams{})
		require.NoError(t, err)

		hmdm, err := ds.GetHostMDM(ctx, host.ID)
		require.NoError(t, err)
		require.Equal(t, fleet.WellKnownMDMJamf, hmdm.Name, "third-party MDM solution must not be rewritten to Fleet")
		require.Equal(t, "https://test.jamfcloud.com/mdm", hmdm.ServerURL)
		require.False(t, hmdm.InstalledFromDep, "ABM assignment alone must not mark a third-party-enrolled host as ADE")
	})
}

func testIngestMDMAppleDevicesFromDEPSyncIOSIPadOS(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Mock results incoming from depsync.Syncer
	depDevices := []godep.Device{
		{SerialNumber: "iOS0_SERIAL", DeviceFamily: "iPhone", OpType: "added"},
		{SerialNumber: "iPadOS0_SERIAL", DeviceFamily: "iPad", OpType: "added"},
		{SerialNumber: "iPod_SERIAL", DeviceFamily: "iPod", OpType: "added"},
		{SerialNumber: "tvOS0_SERIAL", DeviceFamily: "AppleTV", OpType: "added"},
		{SerialNumber: "mac0_SERIAL", DeviceFamily: "Mac", OpType: "added"},
	}

	encTok := uuid.NewString()
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, abmToken.ID)

	n, err := ds.IngestMDMAppleDevicesFromDEPSync(ctx, depDevices, abmToken.ID, fleet.ABDefaultTeams{})
	require.NoError(t, err)
	require.Equal(t, int64(5), n)

	hosts, err := ds.ListHosts(ctx, fleet.TeamFilter{
		User: &fleet.User{
			GlobalRole: ptr.String(fleet.RoleAdmin),
		},
	}, fleet.HostListOptions{})
	require.NoError(t, err)
	require.Len(t, hosts, 5)

	platformsBySerial := map[string]string{}
	for _, h := range hosts {
		platformsBySerial[h.HardwareSerial] = h.Platform
		// Apple MDM devices are only flagged for refetch once they actually
		// enroll, not while they are still DEP-pending. macOS refetches via
		// osquery instead.
		require.Equal(t, h.Platform == "darwin", h.RefetchRequested, h.HardwareSerial)
	}
	require.Equal(t, map[string]string{
		"iOS0_SERIAL":    "ios",
		"iPadOS0_SERIAL": "ipados",
		"iPod_SERIAL":    "ios",
		"tvOS0_SERIAL":   "tvos",
		"mac0_SERIAL":    "darwin",
	}, platformsBySerial)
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
		OsqueryHostID:  ptr.String("iOS0_OSQUERY_HOST_ID"),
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
		OsqueryHostID:  ptr.String("iPadOS0_OSQUERY_HOST_ID"),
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
		OsqueryHostID:  ptr.String("iPod_OSQUERY_HOST_ID"),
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

func testReconcileAppleProfilesDuplicateHostUUID(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	SetTestABMAssets(t, ds, "fleet")

	// Two hosts rows that share one hardware UUID — the duplicate-enrollment
	// state Fleet can land in (e.g. DEP re-enrollment) that the reconciler must
	// tolerate. There is a single nano enrollment for the shared UUID.
	const sharedUUID = "DUP-UUID-SHARED"
	now := time.Now()
	hLow := test.NewHost(t, ds, "dup-low", "1.1.1.1", "dup-key-low", sharedUUID, now)
	hHigh := test.NewHost(t, ds, "dup-high", "1.1.1.2", "dup-key-high", sharedUUID, now)
	require.Greater(t, hHigh.ID, hLow.ID)
	err := ds.SetOrUpdateMDMData(ctx, hHigh.ID, false, true, "https://example.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	nanoEnroll(t, ds, hHigh, false)

	// Source dedup: the reconcile snapshot must surface the UUID exactly once,
	// keeping the highest host id.
	hosts, _, _, _, _, _, err := ds.GetAppleProfileReconcileSnapshot(ctx, "", 5000)
	require.NoError(t, err)
	var forUUID []*fleet.AppleHostReconcileInfo
	for _, h := range hosts {
		if h.UUID == sharedUUID {
			forUUID = append(forUUID, h)
		}
	}
	require.Len(t, forUUID, 1)
	require.Equal(t, hHigh.ID, forUUID[0].HostID)

	// Force the duplicate group across a batch boundary: with batchSize=1 the
	// query returns a single row, and the h.id DESC tiebreak must make it the
	// highest-id host rather than an arbitrary one.
	boundaryHosts, _, _, _, _, _, err := ds.GetAppleProfileReconcileSnapshot(ctx, "", 1)
	require.NoError(t, err)
	require.Len(t, boundaryHosts, 1)
	require.Equal(t, hHigh.ID, boundaryHosts[0].HostID)

	// The per-host reconcile path resolves the same duplicate the same way:
	// highest id wins, and multiple enrollment relationships don't multiply.
	perHost, err := ds.GetAppleMDMHostForReconcile(ctx, sharedUUID)
	require.NoError(t, err)
	require.NotNil(t, perHost)
	require.Equal(t, hHigh.ID, perHost.HostID)

	// End to end: a global profile reconciles into a single clean enqueue. With
	// the pre-fix behavior the duplicate host produced EnrollmentIDs=[uuid,
	// uuid], the per-command INSERT collided on the nano_enrollment_queue PK,
	// and the profile was reverted to a NULL status instead of Pending.
	prof, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("dup-profile", "com.dup.profile", 0), nil)
	require.NoError(t, err)

	commander, _ := createMDMAppleCommanderAndStorage(t, ds)
	mockKV := new(mock.AdvancedKVStore)
	mockKV.MGetFunc = func(ctx context.Context, keys []string) (map[string]*string, error) {
		return make(map[string]*string), nil
	}
	require.NoError(t, service.ReconcileAppleProfilesBatched(ctx, ds, commander, mockKV, ds.logger, 0, false))

	var hostProf struct {
		Status      *fleet.MDMDeliveryStatus `db:"status"`
		CommandUUID string                   `db:"command_uuid"`
	}
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &hostProf,
		`SELECT status, command_uuid FROM host_mdm_apple_profiles WHERE host_uuid = ? AND profile_uuid = ?`,
		sharedUUID, prof.ProfileUUID))
	require.NotNil(t, hostProf.Status, "profile should not have been reverted to a NULL status by a failed enqueue")
	require.Equal(t, fleet.MDMDeliveryPending, *hostProf.Status)
	require.NotEmpty(t, hostProf.CommandUUID)

	// The command enqueued to exactly one queue row for the shared UUID (not
	// zero from a failed insert, not two from a duplicate insert).
	var queueRowsForCmd int
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &queueRowsForCmd,
		`SELECT COUNT(*) FROM nano_enrollment_queue WHERE id = ? AND command_uuid = ?`, sharedUUID, hostProf.CommandUUID))
	require.Equal(t, 1, queueRowsForCmd)
}

func testGetEnrollmentIDsWithPendingMDMAppleCommands(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	ids, err := ds.GetEnrollmentIDsWithPendingMDMAppleCommands(ctx)
	require.NoError(t, err)
	require.Empty(t, ids)

	var hosts []*fleet.Host
	hostUUIDToUserEnrollmentID := make(map[string]string)
	for i := 0; i < 10; i++ {
		h := test.NewHost(t, ds, fmt.Sprintf("foo.local.%d", i), "1.1.1.1",
			fmt.Sprintf("%d", i), fmt.Sprintf("%d", i), time.Now())
		hosts = append(hosts, h)
		nanoEnroll(t, ds, h, true)
		userEnrollment, err := ds.GetNanoMDMUserEnrollment(ctx, h.UUID)
		require.NoError(t, err)
		require.NotNil(t, userEnrollment)
		require.Equal(t, h.UUID, userEnrollment.DeviceID)
		hostUUIDToUserEnrollmentID[h.UUID] = userEnrollment.ID
	}

	ids, err = ds.GetEnrollmentIDsWithPendingMDMAppleCommands(ctx)
	require.NoError(t, err)
	require.Empty(t, ids)

	commander, storage := createMDMAppleCommanderAndStorage(t, ds)
	// insert a command for three hosts
	uuid1 := uuid.New().String()
	rawCmd1 := createRawAppleCmd("ListApps", uuid1)
	err = commander.EnqueueCommand(ctx, []string{hosts[0].UUID, hosts[1].UUID, hosts[2].UUID}, rawCmd1)
	require.NoError(t, err)

	ids, err = ds.GetEnrollmentIDsWithPendingMDMAppleCommands(ctx)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{hosts[0].UUID, hosts[1].UUID, hosts[2].UUID}, ids)

	err = storage.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: hosts[0].UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: uuid1,
		Status:      "Acknowledged",
		Raw:         []byte(rawCmd1),
	})
	require.NoError(t, err)

	// only hosts[1] and hosts[2] are returned now
	ids, err = ds.GetEnrollmentIDsWithPendingMDMAppleCommands(ctx)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{hosts[1].UUID, hosts[2].UUID}, ids)

	// Enqueue some user channel commands
	// insert a command for three hosts
	uuid2 := uuid.New().String()
	rawCmd2 := createRawAppleCmd("InstallProfile", uuid2)
	err = commander.EnqueueCommand(ctx, []string{hostUUIDToUserEnrollmentID[hosts[3].UUID], hostUUIDToUserEnrollmentID[hosts[4].UUID], hostUUIDToUserEnrollmentID[hosts[5].UUID]}, rawCmd2)
	require.NoError(t, err)

	firstIds, err := ds.GetEnrollmentIDsWithPendingMDMAppleCommands(ctx)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{hosts[1].UUID, hosts[2].UUID, hostUUIDToUserEnrollmentID[hosts[3].UUID], hostUUIDToUserEnrollmentID[hosts[4].UUID], hostUUIDToUserEnrollmentID[hosts[5].UUID]}, firstIds)

	// Get a list of pending ID's 3 times and match against the first list, to avoid test flakiness.
	// In a real world scenario it's okay for it to be the same as we will fetch it again later.
	allAttemptsWereEqual := true
	for range 3 {
		secondIds, err := ds.GetEnrollmentIDsWithPendingMDMAppleCommands(ctx)
		require.NoError(t, err)
		isIdsEqual := assert.ObjectsAreEqualValues(firstIds, secondIds)
		if !isIdsEqual {
			allAttemptsWereEqual = false
			break
		}
	}
	require.False(t, allAttemptsWereEqual, "GetEnrollmentIDsWithPendingMDMAppleCommands returned the same result 3 times in a row")

	err = storage.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: hostUUIDToUserEnrollmentID[hosts[3].UUID]},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: uuid2,
		Status:      "Acknowledged",
		Raw:         []byte(rawCmd2),
	})
	require.NoError(t, err)

	ids, err = ds.GetEnrollmentIDsWithPendingMDMAppleCommands(ctx)
	require.NoError(t, err)
	require.ElementsMatch(t, []string{hosts[1].UUID, hosts[2].UUID, hostUUIDToUserEnrollmentID[hosts[4].UUID], hostUUIDToUserEnrollmentID[hosts[5].UUID]}, ids)
}

func testHostDetailsMDMProfilesIOSIPadOS(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	p0, err := ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
		Name:         "Name0",
		Identifier:   "Identifier0",
		Mobileconfig: []byte("profile0-bytes"),
	}, nil)
	require.NoError(t, err)

	profiles, err := ds.ListMDMAppleConfigProfiles(ctx, ptr.Uint(0))
	require.NoError(t, err)
	require.Len(t, profiles, 1)

	iOS, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("host0-osquery-id"),
		NodeKey:         ptr.String("host0-node-key"),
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
		OsqueryHostID:   ptr.String("host0-osquery-id-2"),
		NodeKey:         ptr.String("host0-node-key-2"),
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

	var args []interface{}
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

func testMDMAppleBootstrapPackageWithS3(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	var nfe fleet.NotFoundError

	hashContent := func(content string) []byte {
		h := sha256.New()
		_, err := h.Write([]byte(content))
		require.NoError(t, err)
		return h.Sum(nil)
	}

	bpMatchesWithoutContent := func(want, got *fleet.MDMAppleBootstrapPackage) {
		// make local copies so we don't alter the caller's structs
		w, g := *want, *got
		w.Bytes, g.Bytes = nil, nil
		w.CreatedAt, g.CreatedAt = time.Time{}, time.Time{}
		w.UpdatedAt, g.UpdatedAt = time.Time{}, time.Time{}
		require.Equal(t, w, g)
	}

	pkgStore := s3test.SetupBootstrapPackageStore(t, "mdm-apple-bootstrap-package-test", "")

	err := ds.InsertMDMAppleBootstrapPackage(ctx, &fleet.MDMAppleBootstrapPackage{}, pkgStore)
	require.Error(t, err)

	// associate bp1 with no team
	bp1 := &fleet.MDMAppleBootstrapPackage{
		TeamID: uint(0),
		Name:   "bp1",
		Sha256: hashContent("bp1"),
		Bytes:  []byte("bp1"),
		Token:  uuid.New().String(),
	}
	err = ds.InsertMDMAppleBootstrapPackage(ctx, bp1, pkgStore)
	require.NoError(t, err)

	// storing bp1 again replaces it in place
	err = ds.InsertMDMAppleBootstrapPackage(ctx, bp1, pkgStore)
	require.NoError(t, err)

	// associate bp2 with team id 2
	bp2 := &fleet.MDMAppleBootstrapPackage{
		TeamID: uint(2),
		Name:   "bp2",
		Sha256: hashContent("bp2"),
		Bytes:  []byte("bp2"),
		Token:  uuid.New().String(),
	}
	err = ds.InsertMDMAppleBootstrapPackage(ctx, bp2, pkgStore)
	require.NoError(t, err)

	// associate the same content as bp1 with team id 1, so both share one stored object
	bp1b := *bp1
	bp1b.TeamID = 1
	bp1b.Token = uuid.New().String()
	err = ds.InsertMDMAppleBootstrapPackage(ctx, &bp1b, pkgStore)
	require.NoError(t, err)

	// get bp for no team
	meta, err := ds.GetMDMAppleBootstrapPackageMeta(ctx, 0)
	require.NoError(t, err)
	bpMatchesWithoutContent(bp1, meta)

	// get for team 1
	meta, err = ds.GetMDMAppleBootstrapPackageMeta(ctx, 1)
	require.NoError(t, err)
	bpMatchesWithoutContent(&bp1b, meta)

	// get for team 2
	meta, err = ds.GetMDMAppleBootstrapPackageMeta(ctx, 2)
	require.NoError(t, err)
	bpMatchesWithoutContent(bp2, meta)

	// get for team 3, does not exist
	meta, err = ds.GetMDMAppleBootstrapPackageMeta(ctx, 3)
	require.ErrorAs(t, err, &nfe)
	require.Nil(t, meta)

	// get content for no team
	bpContent, err := ds.GetMDMAppleBootstrapPackageBytes(ctx, bp1.Token, pkgStore)
	require.NoError(t, err)
	require.Equal(t, bp1.Bytes, bpContent.Bytes)

	// get content for team 1 (shares bp1's stored object)
	bpContent, err = ds.GetMDMAppleBootstrapPackageBytes(ctx, bp1b.Token, pkgStore)
	require.NoError(t, err)
	require.Equal(t, bp1b.Bytes, bpContent.Bytes)
	require.Equal(t, bp1.Bytes, bpContent.Bytes)

	// get content for team 2
	bpContent, err = ds.GetMDMAppleBootstrapPackageBytes(ctx, bp2.Token, pkgStore)
	require.NoError(t, err)
	require.Equal(t, bp2.Bytes, bpContent.Bytes)

	// get content with invalid token
	bpContent, err = ds.GetMDMAppleBootstrapPackageBytes(ctx, "no-such-token", pkgStore)
	require.ErrorAs(t, err, &nfe)
	require.Nil(t, bpContent)

	// PackageFile is stored in place of Bytes
	bpFile := &fleet.MDMAppleBootstrapPackage{
		TeamID:      uint(4),
		Name:        "bp-file",
		Sha256:      hashContent("bp-file"),
		PackageFile: bytes.NewReader([]byte("bp-file")),
		Token:       uuid.New().String(),
	}
	err = ds.InsertMDMAppleBootstrapPackage(ctx, bpFile, pkgStore)
	require.NoError(t, err)
	bpContent, err = ds.GetMDMAppleBootstrapPackageBytes(ctx, bpFile.Token, pkgStore)
	require.NoError(t, err)
	require.Equal(t, []byte("bp-file"), bpContent.Bytes)
	require.NoError(t, ds.DeleteMDMAppleBootstrapPackage(ctx, 4))

	// delete bp for no team and team 2
	err = ds.DeleteMDMAppleBootstrapPackage(ctx, 0)
	require.NoError(t, err)
	err = ds.DeleteMDMAppleBootstrapPackage(ctx, 2)
	require.NoError(t, err)

	// run the cleanup job
	err = ds.CleanupUnusedBootstrapPackages(ctx, pkgStore, time.Now())
	require.NoError(t, err)

	// team 1 can still be retrieved (it shares the same contents)
	bpContent, err = ds.GetMDMAppleBootstrapPackageBytes(ctx, bp1b.Token, pkgStore)
	require.NoError(t, err)
	require.Equal(t, bp1b.Bytes, bpContent.Bytes)

	// team 0 and 2 don't exist anymore
	meta, err = ds.GetMDMAppleBootstrapPackageMeta(ctx, 0)
	require.ErrorAs(t, err, &nfe)
	require.Nil(t, meta)
	meta, err = ds.GetMDMAppleBootstrapPackageMeta(ctx, 2)
	require.ErrorAs(t, err, &nfe)
	require.Nil(t, meta)

	ok, err := pkgStore.Exists(ctx, hex.EncodeToString(bp1.Sha256))
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = pkgStore.Exists(ctx, hex.EncodeToString(bp2.Sha256))
	require.NoError(t, err)
	require.False(t, ok)

	// delete team 1
	err = ds.DeleteMDMAppleBootstrapPackage(ctx, 1)
	require.NoError(t, err)

	// force a team 3 bp to be saved in the DB (simulates upgrading to the new
	// S3-based storage with already-saved bps in the DB)
	bp3 := &fleet.MDMAppleBootstrapPackage{
		TeamID: uint(3),
		Name:   "bp3",
		Sha256: hashContent("bp3"),
		Bytes:  []byte("bp3"),
		Token:  uuid.New().String(),
	}
	err = ds.InsertMDMAppleBootstrapPackage(ctx, bp3, nil) // passing a nil pkgStore to force save in the DB
	require.NoError(t, err)

	// metadata can be read
	meta, err = ds.GetMDMAppleBootstrapPackageMeta(ctx, 3)
	require.NoError(t, err)
	bpMatchesWithoutContent(bp3, meta)

	// content will be retrieved correctly from the DB even if we pass a pkgStore
	bpContent, err = ds.GetMDMAppleBootstrapPackageBytes(ctx, bp3.Token, pkgStore)
	require.NoError(t, err)
	require.Equal(t, bp3.Bytes, bpContent.Bytes)

	// run the cleanup job
	err = ds.CleanupUnusedBootstrapPackages(ctx, pkgStore, time.Now())
	require.NoError(t, err)

	ok, err = pkgStore.Exists(ctx, hex.EncodeToString(bp1.Sha256))
	require.NoError(t, err)
	require.False(t, ok)
	ok, err = pkgStore.Exists(ctx, hex.EncodeToString(bp2.Sha256))
	require.NoError(t, err)
	require.False(t, ok)
	// bp3 does not exist in the S3 store
	ok, err = pkgStore.Exists(ctx, hex.EncodeToString(bp3.Sha256))
	require.NoError(t, err)
	require.False(t, ok)

	// so it can still be retrieved from the DB
	bpContent, err = ds.GetMDMAppleBootstrapPackageBytes(ctx, bp3.Token, pkgStore)
	require.NoError(t, err)
	require.Equal(t, bp3.Bytes, bpContent.Bytes)

	// replacing the DB-stored package with one on S3 clears the DB content
	bp4 := &fleet.MDMAppleBootstrapPackage{
		TeamID: uint(3),
		Name:   "bp4",
		Sha256: hashContent("bp4"),
		Bytes:  []byte("bp4"),
		Token:  uuid.New().String(),
	}
	err = ds.InsertMDMAppleBootstrapPackage(ctx, bp4, pkgStore)
	require.NoError(t, err)
	meta, err = ds.GetMDMAppleBootstrapPackageMeta(ctx, 3)
	require.NoError(t, err)
	bpMatchesWithoutContent(bp4, meta)
	var dbBytesLen int
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &dbBytesLen,
		`SELECT COALESCE(LENGTH(bytes), 0) FROM mdm_apple_bootstrap_packages WHERE team_id = 3`))
	require.Zero(t, dbBytesLen)
	bpContent, err = ds.GetMDMAppleBootstrapPackageBytes(ctx, bp4.Token, pkgStore)
	require.NoError(t, err)
	require.Equal(t, bp4.Bytes, bpContent.Bytes)
	_, err = ds.GetMDMAppleBootstrapPackageBytes(ctx, bp3.Token, pkgStore)
	require.ErrorAs(t, err, &nfe)

	// it can be deleted without problem
	err = ds.DeleteMDMAppleBootstrapPackage(ctx, 3)
	require.NoError(t, err)

	bpContent, err = ds.GetMDMAppleBootstrapPackageBytes(ctx, bp4.Token, pkgStore)
	require.ErrorAs(t, err, &nfe)
	require.Nil(t, bpContent)
}

func testMDMAppleGetAndUpdateABMToken(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// get a non-existing token
	tok, err := ds.GetABMTokenByOrgName(ctx, "no-such-token")
	var nfe fleet.NotFoundError
	require.ErrorAs(t, err, &nfe)
	require.Nil(t, tok)

	// create some teams
	tm1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)
	tm2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)
	tm3, err := ds.NewTeam(ctx, &fleet.Team{Name: "team3"})
	require.NoError(t, err)
	tm4, err := ds.NewTeam(ctx, &fleet.Team{Name: "team4"})
	require.NoError(t, err)

	toks, err := ds.ListABMTokens(ctx)
	require.NoError(t, err)
	require.Empty(t, toks)

	tokCount, err := ds.GetABMTokenCount(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 0, tokCount)

	// create a token with an empty name and no team set, and another that will be unused
	encTok := uuid.NewString()

	t1, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "unused", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, t1.ID)
	t2, err := ds.InsertABMToken(ctx, &fleet.ABMToken{EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, t2.ID)

	toks, err = ds.ListABMTokens(ctx)
	require.NoError(t, err)
	require.Len(t, toks, 2)

	tokCount, err = ds.GetABMTokenCount(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 2, tokCount)

	// get that token
	tok, err = ds.GetABMTokenByOrgName(ctx, "")
	require.NoError(t, err)
	require.NotZero(t, tok.ID)
	require.Equal(t, encTok, string(tok.EncryptedToken))
	require.Empty(t, tok.OrganizationName)
	require.Empty(t, tok.AppleID)
	require.Equal(t, fleet.DisplayNameNoTeam, tok.MacOSTeamName)
	require.Equal(t, fleet.DisplayNameNoTeam, tok.IOSTeamName)
	require.Equal(t, fleet.DisplayNameNoTeam, tok.IPadOSTeamName)
	require.Equal(t, fleet.DisplayNameNoTeam, tok.BYODTeamName)

	// update the token with a name and teams
	tok.OrganizationName = "org-name"
	tok.AppleID = "name@example.com"
	tok.MacOSDefaultTeamID = &tm1.ID
	tok.IOSDefaultTeamID = &tm2.ID
	tok.BYODDefaultTeamID = &tm4.ID
	err = ds.SaveABMToken(ctx, tok)
	require.NoError(t, err)

	// reload that token
	tokReload, err := ds.GetABMTokenByOrgName(ctx, "org-name")
	require.NoError(t, err)
	require.Equal(t, tok.ID, tokReload.ID)
	require.Equal(t, encTok, string(tokReload.EncryptedToken))
	require.Equal(t, "org-name", tokReload.OrganizationName)
	require.Equal(t, "name@example.com", tokReload.AppleID)
	require.Equal(t, tm1.Name, tokReload.MacOSTeamName)
	require.Equal(t, tm1.Name, tokReload.MacOSTeam.Name)
	require.Equal(t, tm1.ID, tokReload.MacOSTeam.ID)
	require.Equal(t, tm2.Name, tokReload.IOSTeamName)
	require.Equal(t, tm2.Name, tokReload.IOSTeam.Name)
	require.Equal(t, tm2.ID, tokReload.IOSTeam.ID)
	require.Equal(t, fleet.DisplayNameNoTeam, tokReload.IPadOSTeamName)
	require.Equal(t, fleet.DisplayNameNoTeam, tokReload.IPadOSTeam.Name)
	require.Equal(t, uint(0), tokReload.IPadOSTeam.ID)
	require.Equal(t, tm4.Name, tokReload.BYODTeamName)
	require.Equal(t, tm4.Name, tokReload.BYODTeam.Name)
	require.Equal(t, tm4.ID, tokReload.BYODTeam.ID)

	// empty name token now doesn't exist
	_, err = ds.GetABMTokenByOrgName(ctx, "")
	require.ErrorAs(t, err, &nfe)

	// update some teams
	tok.MacOSDefaultTeamID = nil
	tok.IPadOSDefaultTeamID = &tm3.ID
	err = ds.SaveABMToken(ctx, tok)
	require.NoError(t, err)

	// reload that token
	tokReload, err = ds.GetABMTokenByOrgName(ctx, "org-name")
	require.NoError(t, err)
	require.Equal(t, tok.ID, tokReload.ID)
	require.Equal(t, encTok, string(tokReload.EncryptedToken))
	require.Equal(t, "org-name", tokReload.OrganizationName)
	require.Equal(t, "name@example.com", tokReload.AppleID)
	require.Equal(t, fleet.DisplayNameNoTeam, tokReload.MacOSTeamName)
	require.Equal(t, fleet.DisplayNameNoTeam, tokReload.MacOSTeam.Name)
	require.Equal(t, uint(0), tokReload.MacOSTeam.ID)
	require.Equal(t, tm2.Name, tokReload.IOSTeamName)
	require.Equal(t, tm3.Name, tokReload.IPadOSTeamName)
	require.Equal(t, tm4.Name, tokReload.BYODTeamName)

	// change just the encrypted token
	encTok2 := uuid.NewString()
	tok.EncryptedToken = []byte(encTok2)
	err = ds.SaveABMToken(ctx, tok)
	require.NoError(t, err)

	tokReload, err = ds.GetABMTokenByOrgName(ctx, "org-name")
	require.NoError(t, err)
	require.Equal(t, tok.ID, tokReload.ID)
	require.Equal(t, encTok2, string(tokReload.EncryptedToken))
	require.Equal(t, "org-name", tokReload.OrganizationName)
	require.Equal(t, "name@example.com", tokReload.AppleID)
	require.Equal(t, fleet.DisplayNameNoTeam, tokReload.MacOSTeamName)
	require.Equal(t, fleet.DisplayNameNoTeam, tokReload.MacOSTeam.Name)
	require.Equal(t, uint(0), tokReload.MacOSTeam.ID)
	require.Equal(t, tm2.Name, tokReload.IOSTeamName)
	require.Equal(t, tm2.Name, tokReload.IOSTeam.Name)
	require.Equal(t, tm2.ID, tokReload.IOSTeam.ID)
	require.Equal(t, tm3.Name, tokReload.IPadOSTeamName)
	require.Equal(t, tm3.Name, tokReload.IPadOSTeam.Name)
	require.Equal(t, tm3.ID, tokReload.IPadOSTeam.ID)
	require.Equal(t, tm4.Name, tokReload.BYODTeamName)
	require.Equal(t, tm4.Name, tokReload.BYODTeam.Name)
	require.Equal(t, tm4.ID, tokReload.BYODTeam.ID)

	// Remove unused token
	require.NoError(t, ds.DeleteABMToken(ctx, t1.ID))

	toks, err = ds.ListABMTokens(ctx)
	require.NoError(t, err)
	require.Len(t, toks, 1)
	expTok := toks[0]
	require.Equal(t, "org-name", expTok.OrganizationName)
	require.Equal(t, "name@example.com", expTok.AppleID)
	require.Equal(t, fleet.DisplayNameNoTeam, expTok.MacOSTeamName)
	require.Equal(t, fleet.DisplayNameNoTeam, expTok.MacOSTeam.Name)
	require.Equal(t, uint(0), expTok.MacOSTeam.ID)
	require.Equal(t, tm2.Name, expTok.IOSTeamName)
	require.Equal(t, tm3.Name, expTok.IPadOSTeamName)
	require.Equal(t, tm4.Name, expTok.BYODTeamName) // nolint:testifylint // tm4 is the actual value.

	tokCount, err = ds.GetABMTokenCount(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 1, tokCount)
}

func testMDMAppleABMTokensTermsExpired(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// count works with no token
	count, err := ds.CountABMTokensWithTermsExpired(ctx)
	require.NoError(t, err)
	require.Zero(t, count)

	// create a few tokens
	encTok1 := uuid.NewString()
	t1, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "abm1", EncryptedToken: []byte(encTok1), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, t1.ID)
	encTok2 := uuid.NewString()
	t2, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "abm2", EncryptedToken: []byte(encTok2), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, t2.ID)
	// this one simulates a mirated token - empty name
	encTok3 := uuid.NewString()
	t3, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "", EncryptedToken: []byte(encTok3), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, t3.ID)

	// none have terms expired yet
	count, err = ds.CountABMTokensWithTermsExpired(ctx)
	require.NoError(t, err)
	require.Zero(t, count)

	// set t1 terms expired
	was, err := ds.SetABMTokenTermsExpiredForOrgName(ctx, t1.OrganizationName, true)
	require.NoError(t, err)
	require.False(t, was)

	// set t2 terms not expired, no-op
	was, err = ds.SetABMTokenTermsExpiredForOrgName(ctx, t2.OrganizationName, false)
	require.NoError(t, err)
	require.False(t, was)

	// set t3 terms expired
	was, err = ds.SetABMTokenTermsExpiredForOrgName(ctx, t3.OrganizationName, true)
	require.NoError(t, err)
	require.False(t, was)

	// count is now 2
	count, err = ds.CountABMTokensWithTermsExpired(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 2, count)

	// set t1 terms not expired
	was, err = ds.SetABMTokenTermsExpiredForOrgName(ctx, t1.OrganizationName, false)
	require.NoError(t, err)
	require.True(t, was)

	// set t3 terms still expired
	was, err = ds.SetABMTokenTermsExpiredForOrgName(ctx, t3.OrganizationName, true)
	require.NoError(t, err)
	require.True(t, was)

	// count is now 1
	count, err = ds.CountABMTokensWithTermsExpired(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 1, count)

	// setting the expired flag of a non-existing token always returns as if it
	// did not update (which is fine, it will only be called after a DEP API call
	// that used this token, so if the token does not exist it would fail the
	// call).
	was, err = ds.SetABMTokenTermsExpiredForOrgName(ctx, "no-such-token", false)
	require.NoError(t, err)
	require.False(t, was)
	was, err = ds.SetABMTokenTermsExpiredForOrgName(ctx, "no-such-token", true)
	require.NoError(t, err)
	require.True(t, was)

	// count is unaffected
	count, err = ds.CountABMTokensWithTermsExpired(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 1, count)
}

func testMDMAppleABMTokensTokenInvalid(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// create a couple of tokens
	encTok1 := uuid.NewString()
	t1, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "abm1", EncryptedToken: []byte(encTok1), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, t1.ID)
	encTok2 := uuid.NewString()
	t2, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "abm2", EncryptedToken: []byte(encTok2), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, t2.ID)

	// neither token is invalid yet
	got, err := ds.GetABMTokenByOrgName(ctx, t1.OrganizationName)
	require.NoError(t, err)
	require.False(t, got.TokenInvalid)

	invalid, err := ds.IsABMTokenInvalidForOrgName(ctx, t1.OrganizationName)
	require.NoError(t, err)
	require.False(t, invalid)

	// set t1 invalid
	was, err := ds.SetABMTokenInvalidForOrgName(ctx, t1.OrganizationName, true)
	require.NoError(t, err)
	require.False(t, was) // previous value was false

	got, err = ds.GetABMTokenByOrgName(ctx, t1.OrganizationName)
	require.NoError(t, err)
	require.True(t, got.TokenInvalid)

	invalid, err = ds.IsABMTokenInvalidForOrgName(ctx, t1.OrganizationName)
	require.NoError(t, err)
	require.True(t, invalid)

	// t2 is unaffected
	got, err = ds.GetABMTokenByOrgName(ctx, t2.OrganizationName)
	require.NoError(t, err)
	require.False(t, got.TokenInvalid)

	invalid, err = ds.IsABMTokenInvalidForOrgName(ctx, t2.OrganizationName)
	require.NoError(t, err)
	require.False(t, invalid)

	// setting t1 invalid again is a no-op, previous value was already true
	was, err = ds.SetABMTokenInvalidForOrgName(ctx, t1.OrganizationName, true)
	require.NoError(t, err)
	require.True(t, was)

	// clear t1
	was, err = ds.SetABMTokenInvalidForOrgName(ctx, t1.OrganizationName, false)
	require.NoError(t, err)
	require.True(t, was) // previous value was true

	got, err = ds.GetABMTokenByOrgName(ctx, t1.OrganizationName)
	require.NoError(t, err)
	require.False(t, got.TokenInvalid)

	invalid, err = ds.IsABMTokenInvalidForOrgName(ctx, t1.OrganizationName)
	require.NoError(t, err)
	require.False(t, invalid)

	// setting the invalid flag of a non-existing token always returns as if it
	// did not update (which is fine, it will only be called after a DEP API
	// call that used this token, so if the token does not exist it would fail
	// the call).
	was, err = ds.SetABMTokenInvalidForOrgName(ctx, "no-such-token", false)
	require.NoError(t, err)
	require.False(t, was)
	was, err = ds.SetABMTokenInvalidForOrgName(ctx, "no-such-token", true)
	require.NoError(t, err)
	require.True(t, was)

	// reading the invalid flag of a non-existing token is a not-found error
	_, err = ds.IsABMTokenInvalidForOrgName(ctx, "no-such-token")
	require.Error(t, err)
	require.True(t, fleet.IsNotFound(err))
}

func testMDMGetABMTokenOrgNamesAssociatedWithTeam(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Create some teams
	tm1, err := ds.NewTeam(ctx, &fleet.Team{Name: "team1"})
	require.NoError(t, err)

	tm2, err := ds.NewTeam(ctx, &fleet.Team{Name: "team2"})
	require.NoError(t, err)

	encTok := uuid.NewString()

	tok1, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "org1", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, tok1.ID)

	tok2, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "org2", EncryptedToken: []byte(encTok), RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, tok1.ID)

	tok3, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "org3", EncryptedToken: []byte(encTok), MacOSDefaultTeamID: &tm2.ID, RenewAt: time.Now().Add(365 * 24 * time.Hour)})
	require.NoError(t, err)
	require.NotEmpty(t, tok1.ID)

	// Create some hosts and add to teams (and one for no team)
	h1, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host1-name",
		OsqueryHostID: ptr.String("1"),
		NodeKey:       ptr.String("1"),
		UUID:          "test-uuid-1",
		TeamID:        &tm1.ID,
		Platform:      "darwin",
	})
	require.NoError(t, err)

	h2, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host2-name",
		OsqueryHostID: ptr.String("2"),
		NodeKey:       ptr.String("2"),
		UUID:          "test-uuid-2",
		TeamID:        &tm1.ID,
		Platform:      "darwin",
	})
	require.NoError(t, err)

	h3, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host3-name",
		OsqueryHostID: ptr.String("3"),
		NodeKey:       ptr.String("3"),
		UUID:          "test-uuid-3",
		TeamID:        nil,
		Platform:      "darwin",
	})
	require.NoError(t, err)

	h4, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host4-name",
		OsqueryHostID: ptr.String("4"),
		NodeKey:       ptr.String("4"),
		UUID:          "test-uuid-4",
		TeamID:        &tm1.ID,
		Platform:      "darwin",
	})
	require.NoError(t, err)

	// Insert host DEP assignment
	require.NoError(t, ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*h1, *h4}, tok1.ID, make(map[uint]time.Time)))
	require.NoError(t, ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*h2}, tok3.ID, make(map[uint]time.Time)))
	require.NoError(t, ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*h3}, tok2.ID, make(map[uint]time.Time)))

	// Should return the 2 unique org names [org1, org3]
	orgNames, err := ds.GetABMTokenOrgNamesAssociatedWithTeam(ctx, &tm1.ID)
	require.NoError(t, err)
	sort.Strings(orgNames)
	require.Len(t, orgNames, 2)
	require.Equal(t, orgNames[0], "org1")
	require.Equal(t, orgNames[1], "org3")

	// all tokens default to no team in one way or another
	orgNames, err = ds.GetABMTokenOrgNamesAssociatedWithTeam(ctx, nil)
	require.NoError(t, err)
	sort.Strings(orgNames)
	require.Len(t, orgNames, 3)
	require.Equal(t, orgNames[0], "org1")
	require.Equal(t, orgNames[1], "org2")
	require.Equal(t, orgNames[2], "org3")

	// No orgs for this team except org3 which uses it as a default team
	orgNames, err = ds.GetABMTokenOrgNamesAssociatedWithTeam(ctx, &tm2.ID)
	require.NoError(t, err)
	sort.Strings(orgNames)
	require.Len(t, orgNames, 1)
	require.Equal(t, orgNames[0], "org3")
}

func testCleanupHostMDMCommandsQueueAware(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// small batches so the stale rows below span more than one delete
	hostMDMCommandsBatchSizeOrig := hostMDMCommandsBatchSize
	hostMDMCommandsBatchSize = 2
	t.Cleanup(func() {
		hostMDMCommandsBatchSize = hostMDMCommandsBatchSizeOrig
	})
	host := test.NewHost(t, ds, "cleanup-queue-aware.local", "1.1.1.1", "cqa-osquery-id", "cqa-node-key", time.Now())
	nanoEnroll(t, ds, host, true)
	userEnrollment, err := ds.GetNanoMDMUserEnrollment(ctx, host.UUID)
	require.NoError(t, err)
	require.NotNil(t, userEnrollment)
	commander, _ := createMDMAppleCommanderAndStorage(t, ds)

	track := func(commandType, commandUUID string, age time.Duration) {
		require.NoError(t, ds.AddHostMDMCommands(ctx, []fleet.HostMDMCommand{
			{HostID: host.ID, CommandType: commandType, CommandUUID: commandUUID},
		}))
		// updated_at auto-updates on write, so set the age explicitly after
		_, err := ds.writer(ctx).ExecContext(ctx,
			`UPDATE host_mdm_commands SET updated_at = NOW() - INTERVAL ? SECOND WHERE host_id = ? AND command_type = ?`,
			int(age.Seconds()), host.ID, commandType)
		require.NoError(t, err)
	}
	enqueue := func(enrollmentID string) string {
		cmdUUID := uuid.NewString()
		require.NoError(t, commander.EnqueueCommand(ctx, []string{enrollmentID}, createRawAppleCmd("DeviceInformation", cmdUUID)))
		return cmdUUID
	}
	report := func(enrollmentID, cmdUUID, status string) {
		// the table requires a plist-looking result body
		_, err := ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO nano_command_results (id, command_uuid, status, result) VALUES (?, ?, ?, '<?xml version="1.0"?><plist/>')`,
			enrollmentID, cmdUUID, status)
		require.NoError(t, err)
	}

	const day = 24 * time.Hour

	// the command still waits in the queue: the row survives well past the
	// old 24h wipe, which is what stops the daily duplicate enqueues
	track("live", enqueue(host.UUID), 2*day)
	// a NotNow is not an answer, the command is still outstanding
	notNow := enqueue(host.UUID)
	report(host.UUID, notNow, "NotNow")
	track("not-now", notNow, 2*day)
	// a command queued on the user channel is found through the device
	track("user-channel", enqueue(userEnrollment.ID), 2*day)
	// answered: the ack handler normally clears this, the cleanup is the backstop
	acked := enqueue(host.UUID)
	report(host.UUID, acked, "Acknowledged")
	track("acked", acked, 2*time.Hour)
	// cleared from the queue (re-enrollment, SCEP renewal, wipe)
	cleared := enqueue(host.UUID)
	_, err = ds.writer(ctx).ExecContext(ctx, `UPDATE nano_enrollment_queue SET active = 0 WHERE command_uuid = ?`, cleared)
	require.NoError(t, err)
	track("cleared", cleared, 2*time.Hour)
	// never made it into the queue: orphaned only once past the grace window
	track("orphan-fresh", "REFETCH-never-queued-1", 0)
	track("orphan-old", "REFETCH-never-queued-2", 2*time.Hour)
	// pre-UUID rows keep the day-based rule
	track("legacy-fresh", "", 0)
	track("legacy-old", "", 2*day)

	require.NoError(t, ds.CleanupHostMDMCommands(ctx))

	commands, err := ds.GetHostMDMCommands(ctx, host.ID)
	require.NoError(t, err)
	remaining := make([]string, 0, len(commands))
	for _, c := range commands {
		remaining = append(remaining, c.CommandType)
	}
	require.ElementsMatch(t, []string{"live", "not-now", "user-channel", "orphan-fresh", "legacy-fresh"}, remaining)
}

func testHostMDMCommandsUUID(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	h, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   new("host-mdm-cmd-uuid-osquery-id"),
		NodeKey:         new("host-mdm-cmd-uuid-node-key"),
		UUID:            "host-mdm-cmd-uuid",
		Hostname:        "host-mdm-cmd-uuid",
	})
	require.NoError(t, err)

	get := func() []fleet.HostMDMCommand {
		commands, err := ds.GetHostMDMCommands(ctx, h.ID)
		require.NoError(t, err)
		return commands
	}

	tracked := fleet.HostMDMCommand{HostID: h.ID, CommandType: "refetch-t", CommandUUID: "refetch-t-uuid-new"}
	require.NoError(t, ds.AddHostMDMCommands(ctx, []fleet.HostMDMCommand{tracked}))
	require.ElementsMatch(t, []fleet.HostMDMCommand{tracked}, get())

	// an ack of a stale duplicate must not clear the tracking row
	stale := tracked
	stale.CommandUUID = "refetch-t-uuid-old"
	require.NoError(t, ds.RemoveHostMDMCommand(ctx, stale))
	require.ElementsMatch(t, []fleet.HostMDMCommand{tracked}, get())

	// the ack of the tracked command clears it
	require.NoError(t, ds.RemoveHostMDMCommand(ctx, tracked))
	require.Empty(t, get())

	// a pre-UUID row (no recorded UUID) is cleared by any ack of its type
	legacy := fleet.HostMDMCommand{HostID: h.ID, CommandType: "refetch-t"}
	require.NoError(t, ds.AddHostMDMCommands(ctx, []fleet.HostMDMCommand{legacy}))
	require.NoError(t, ds.RemoveHostMDMCommand(ctx, fleet.HostMDMCommand{
		HostID: h.ID, CommandType: "refetch-t", CommandUUID: "any-uuid",
	}))
	require.Empty(t, get())

	// a UUID-less remove keeps the pre-UUID semantics: the row goes regardless
	require.NoError(t, ds.AddHostMDMCommands(ctx, []fleet.HostMDMCommand{tracked}))
	require.NoError(t, ds.RemoveHostMDMCommand(ctx, fleet.HostMDMCommand{HostID: h.ID, CommandType: "refetch-t"}))
	require.Empty(t, get())

	// re-tracking an existing row updates its UUID to the newest command
	require.NoError(t, ds.AddHostMDMCommands(ctx, []fleet.HostMDMCommand{legacy}))
	require.NoError(t, ds.AddHostMDMCommands(ctx, []fleet.HostMDMCommand{tracked}))
	require.ElementsMatch(t, []fleet.HostMDMCommand{tracked}, get())

	// a UUID-less re-track must not downgrade a recorded UUID: that would
	// strip the row of its ack-matching protection
	require.NoError(t, ds.AddHostMDMCommands(ctx, []fleet.HostMDMCommand{legacy}))
	require.ElementsMatch(t, []fleet.HostMDMCommand{tracked}, get())

	// batch remove with a UUID only clears rows tracking that command...
	require.NoError(t, ds.RemoveHostMDMCommands(ctx, []uint{h.ID}, "refetch-t", "some-other-uuid"))
	require.ElementsMatch(t, []fleet.HostMDMCommand{tracked}, get())
	require.NoError(t, ds.RemoveHostMDMCommands(ctx, []uint{h.ID}, "refetch-t", tracked.CommandUUID))
	require.Empty(t, get())

	// ...and pre-UUID rows, which any batch remove clears
	require.NoError(t, ds.AddHostMDMCommands(ctx, []fleet.HostMDMCommand{legacy}))
	require.NoError(t, ds.RemoveHostMDMCommands(ctx, []uint{h.ID}, "refetch-t", "any-uuid"))
	require.Empty(t, get())
}

func testHostMDMCommands(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	hostMDMCommandsBatchSizeOrig := hostMDMCommandsBatchSize
	hostMDMCommandsBatchSize = 2
	t.Cleanup(func() {
		hostMDMCommandsBatchSize = hostMDMCommandsBatchSizeOrig
	})

	// create a host
	h, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("host0-osquery-id"),
		NodeKey:         ptr.String("host0-node-key"),
		UUID:            "host0-test-mdm-profiles",
		Hostname:        "hostname0",
	})
	require.NoError(t, err)

	hostCommands := []fleet.HostMDMCommand{
		{
			HostID:      h.ID,
			CommandType: "command-1",
		},
		{
			HostID:      h.ID,
			CommandType: "command-2",
		},
		{
			HostID:      h.ID,
			CommandType: "command-3",
		},
	}

	badHostID := h.ID + 1
	allCommands := hostCommands
	allCommands = append(allCommands, fleet.HostMDMCommand{
		HostID:      badHostID,
		CommandType: "command-1",
	})
	err = ds.AddHostMDMCommands(ctx, allCommands)
	require.NoError(t, err)

	commands, err := ds.GetHostMDMCommands(ctx, h.ID)
	require.NoError(t, err)
	assert.ElementsMatch(t, hostCommands, commands)

	// Remove a command
	require.NoError(t, ds.RemoveHostMDMCommand(ctx, hostCommands[0]))

	commands, err = ds.GetHostMDMCommands(ctx, h.ID)
	require.NoError(t, err)
	assert.ElementsMatch(t, hostCommands[1:], commands)

	// Clean up commands, and make sure badHost commands have been removed, but others remain.
	commands, err = ds.GetHostMDMCommands(ctx, badHostID)
	require.NoError(t, err)
	assert.Len(t, commands, 1)

	require.NoError(t, ds.CleanupHostMDMCommands(ctx))
	commands, err = ds.GetHostMDMCommands(ctx, badHostID)
	require.NoError(t, err)
	assert.Empty(t, commands)

	commands, err = ds.GetHostMDMCommands(ctx, h.ID)
	require.NoError(t, err)
	assert.ElementsMatch(t, hostCommands[1:], commands)

	// Batch-remove one command type across multiple hosts.
	h2, err := ds.NewHost(ctx, &fleet.Host{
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
	err = ds.AddHostMDMCommands(ctx, []fleet.HostMDMCommand{
		{HostID: h2.ID, CommandType: "command-2"},
		{HostID: h2.ID, CommandType: "command-3"},
	})
	require.NoError(t, err)

	// No-op on an empty host list.
	require.NoError(t, ds.RemoveHostMDMCommands(ctx, nil, "command-2", ""))
	commands, err = ds.GetHostMDMCommands(ctx, h.ID)
	require.NoError(t, err)
	assert.ElementsMatch(t, hostCommands[1:], commands)

	require.NoError(t, ds.RemoveHostMDMCommands(ctx, []uint{h.ID, h2.ID, badHostID}, "command-2", ""))

	commands, err = ds.GetHostMDMCommands(ctx, h.ID)
	require.NoError(t, err)
	assert.ElementsMatch(t, []fleet.HostMDMCommand{{HostID: h.ID, CommandType: "command-3"}}, commands)

	commands, err = ds.GetHostMDMCommands(ctx, h2.ID)
	require.NoError(t, err)
	assert.ElementsMatch(t, []fleet.HostMDMCommand{{HostID: h2.ID, CommandType: "command-3"}}, commands)

	// RemoveHostMDMCommandByHostUUID has to tolerate two hosts sharing a UUID, which hosts.uuid
	// permits: it carries only a non-unique index, and cloned VMs and double-enrolled devices do
	// collide. Resolving the host with a scalar subselect would fail with ER_SUBQUERY_NO_1_ROW on
	// exactly those hosts, and its caller propagates that error rather than swallowing it.
	const sharedUUID = "shared-uuid-across-two-hosts"
	twinA, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(), LabelUpdatedAt: time.Now(), PolicyUpdatedAt: time.Now(), SeenTime: time.Now(),
		OsqueryHostID: new("twin-a-osquery-id"), NodeKey: new("twin-a-node-key"),
		UUID: sharedUUID, Hostname: "twin-a.local",
	})
	require.NoError(t, err)
	twinB, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(), LabelUpdatedAt: time.Now(), PolicyUpdatedAt: time.Now(), SeenTime: time.Now(),
		OsqueryHostID: new("twin-b-osquery-id"), NodeKey: new("twin-b-node-key"),
		UUID: sharedUUID, Hostname: "twin-b.local",
	})
	require.NoError(t, err)

	require.NoError(t, ds.AddHostMDMCommands(ctx, []fleet.HostMDMCommand{
		{HostID: twinA.ID, CommandType: fleet.VerifySoftwareInstallVPPPrefix},
		{HostID: twinB.ID, CommandType: fleet.VerifySoftwareInstallVPPPrefix},
	}))

	require.NoError(t, ds.RemoveHostMDMCommandByHostUUID(ctx, sharedUUID, fleet.VerifySoftwareInstallVPPPrefix))

	for _, twin := range []*fleet.Host{twinA, twinB} {
		commands, err = ds.GetHostMDMCommands(ctx, twin.ID)
		require.NoError(t, err)
		assert.Empty(t, commands, "host %d", twin.ID)
	}

	// an unknown UUID is a no-op rather than an error
	require.NoError(t, ds.RemoveHostMDMCommandByHostUUID(ctx, "no-such-uuid", fleet.VerifySoftwareInstallVPPPrefix))
}

func testIngestMDMAppleDeviceFromOTAEnrollment(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	createBuiltinLabels(t, ds)

	for i := 0; i < 10; i++ {
		_, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:        fmt.Sprintf("hostname_%d", i),
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-time.Duration(i) * time.Minute),
			OsqueryHostID:   ptr.String(fmt.Sprintf("osquery-host-id_%d", i)),
			NodeKey:         ptr.String(fmt.Sprintf("node-key_%d", i)),
			UUID:            fmt.Sprintf("uuid_%d", i),
			HardwareSerial:  fmt.Sprintf("serial_%d", i),
		})
		require.NoError(t, err)
	}

	hosts := listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{}, 10)
	wantSerials := []string{}
	for _, h := range hosts {
		wantSerials = append(wantSerials, h.HardwareSerial)
	}

	// mock results incoming from OTA enrollments
	otaDevices := []fleet.MDMAppleMachineInfo{
		{Serial: "abc", Product: "MacBook Pro"},
		{Serial: "abc", Product: "MacBook Pro"},
		{Serial: hosts[0].HardwareSerial, Product: "MacBook Pro"},
		{Serial: "ijk", Product: "iPad13,16"},
		{Serial: "tuv", Product: "iPhone14,6"},
		{Serial: hosts[1].HardwareSerial, Product: "MacBook Pro"},
		{Serial: "xyz", Product: "MacBook Pro"},
		{Serial: "xyz", Product: "MacBook Pro"},
		{Serial: "xyz", Product: "MacBook Pro"},
	}
	wantSerials = append(wantSerials, "abc", "xyz", "ijk", "tuv")

	for _, d := range otaDevices {
		_, err := ds.IngestMDMAppleDeviceFromOTAEnrollment(ctx, nil, "", d, fleet.PersonalEnrollmentTypeNone)
		require.NoError(t, err)
	}

	hosts = listHostsCheckCount(t, ds, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{}, len(wantSerials))
	gotSerials := []string{}
	for _, h := range hosts {
		gotSerials = append(gotSerials, h.HardwareSerial)

		switch h.HardwareSerial {
		case "abc", "xyz":
			checkMDMHostRelatedTables(t, ds, h.ID, h.HardwareSerial, "MacBook Pro")
		case "ijk":
			checkMDMHostRelatedTables(t, ds, h.ID, h.HardwareSerial, "iPad13,16")
		case "tuv":
			checkMDMHostRelatedTables(t, ds, h.ID, h.HardwareSerial, "iPhone14,6")

		}
	}
	require.ElementsMatch(t, wantSerials, gotSerials)
}

func testIngestMDMAppleDeviceFromOTAEnrollmentPersonal(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	createBuiltinLabels(t, ds)

	ingest := func(serial, udid string, personalType fleet.PersonalEnrollmentType) *fleet.HostMDMCheckinInfo {
		_, err := ds.IngestMDMAppleDeviceFromOTAEnrollment(ctx, nil, "", fleet.MDMAppleMachineInfo{Serial: serial, UDID: udid, Product: "MacBook Pro"}, personalType)
		require.NoError(t, err)
		info, err := ds.GetHostMDMCheckinInfo(ctx, udid)
		require.NoError(t, err)
		return info
	}

	// a new host records the enrollment's ownership until its Authenticate arrives
	info := ingest("personal-serial", "personal-uuid", fleet.PersonalEnrollmentTypeManualProfile)
	require.False(t, info.FleetEnrolledCorporate)
	hostMDM, err := ds.GetHostMDM(ctx, info.HostID)
	require.NoError(t, err)
	require.True(t, hostMDM.IsPersonalEnrollment)
	require.Equal(t, fleet.PersonalEnrollmentTypeManualProfile, hostMDM.PersonalEnrollmentType)

	require.True(t, ingest("corporate-serial", "corporate-uuid", fleet.PersonalEnrollmentTypeNone).FleetEnrolledCorporate)

	// an enrolled host keeps its ownership
	require.True(t, ingest("corporate-serial", "corporate-uuid", fleet.PersonalEnrollmentTypeManualProfile).FleetEnrolledCorporate)
}

func testIngestMDMAppleDeviceFromOTAEnrollmentEnrolledSerial(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	createBuiltinLabels(t, ds)

	enrolled, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       "enrolled",
		OsqueryHostID:  new("enrolled"),
		NodeKey:        new("enrolled"),
		UUID:           "enrolled-uuid",
		HardwareSerial: "enrolled-serial",
		Platform:       "darwin",
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, enrolled, false)

	// a different UUID claiming the enrolled host's serial is refused, and the host keeps its UUID
	_, err = ds.IngestMDMAppleDeviceFromOTAEnrollment(ctx, nil, "", fleet.MDMAppleMachineInfo{
		Serial: enrolled.HardwareSerial, UDID: "new-uuid", Product: "MacBook Pro",
	}, fleet.PersonalEnrollmentTypeNone)
	var conflict *fleet.ConflictError
	require.ErrorAs(t, err, &conflict)
	host, err := ds.HostLite(ctx, enrolled.ID)
	require.NoError(t, err)
	require.Equal(t, enrolled.UUID, host.UUID)

	// the enrolled device itself can re-enroll
	_, err = ds.IngestMDMAppleDeviceFromOTAEnrollment(ctx, nil, "", fleet.MDMAppleMachineInfo{
		Serial: enrolled.HardwareSerial, UDID: enrolled.UUID, Product: "MacBook Pro",
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	// once MDM is turned off, the serial can be claimed by a new UUID
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE nano_enrollments SET enabled = 0 WHERE device_id = ?`, enrolled.UUID)
		return err
	})
	_, err = ds.IngestMDMAppleDeviceFromOTAEnrollment(ctx, nil, "", fleet.MDMAppleMachineInfo{
		Serial: enrolled.HardwareSerial, UDID: "new-uuid", Product: "MacBook Pro",
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	host, err = ds.HostLite(ctx, enrolled.ID)
	require.NoError(t, err)
	require.Equal(t, "new-uuid", host.UUID)

	// so can the serial of a deleted host
	deleted, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       "deleted",
		OsqueryHostID:  new("deleted"),
		NodeKey:        new("deleted"),
		UUID:           "deleted-uuid",
		HardwareSerial: "deleted-serial",
		Platform:       "darwin",
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, deleted, false)
	require.NoError(t, ds.DeleteHost(ctx, deleted.ID))
	_, err = ds.IngestMDMAppleDeviceFromOTAEnrollment(ctx, nil, "", fleet.MDMAppleMachineInfo{
		Serial: deleted.HardwareSerial, UDID: "replacement-uuid", Product: "MacBook Pro",
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	// and a device that was never enrolled
	_, err = ds.IngestMDMAppleDeviceFromOTAEnrollment(ctx, nil, "", fleet.MDMAppleMachineInfo{
		Serial: "never-enrolled-serial", UDID: "never-enrolled-uuid", Product: "MacBook Pro",
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
}

func testIngestMDMAppleDeviceFromOTAEnrollmentSCIMMapping(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	createBuiltinLabels(t, ds)

	const (
		email      = "migrated.user@example.com"
		username   = "migrated.user"
		fullname   = "Migrated User"
		idpUUID    = "test-idp-account-uuid"
		hostUDID   = "TAHOE-MIGRATED-UDID"
		hostSerial = "TAHOEMIGRATED01"
	)

	// Seed a SCIM user matching the IdP email — represents the user already
	// provisioned in Fleet via SCIM before the device migrated.
	scimUser := fleet.ScimUser{
		UserName:   username,
		ExternalID: new("ext-tahoe-1"),
		GivenName:  new("Migrated"),
		FamilyName: new("User"),
		Active:     new(true),
		Emails: []fleet.ScimUserEmail{
			{
				Email:   email,
				Primary: new(true),
				Type:    new("work"),
			},
		},
		Department: new("Engineering"),
	}
	var err error
	scimUser.ID, err = ds.CreateScimUser(ctx, &scimUser)
	require.NoError(t, err)

	// Seed the IdP account row that the SSO callback writes before the host
	// is enrolled.
	err = ds.InsertMDMIdPAccount(ctx, &fleet.MDMIdPAccount{
		UUID:     idpUUID,
		Username: username,
		Fullname: fullname,
		Email:    email,
	})
	require.NoError(t, err)

	// Simulate the device hitting OTA enrollment with the idp_uuid that the
	// SSO callback returned.
	deviceInfo := fleet.MDMAppleMachineInfo{
		Serial:  hostSerial,
		Product: "MacBook Pro",
		UDID:    hostUDID,
	}
	_, err = ds.IngestMDMAppleDeviceFromOTAEnrollment(ctx, nil, idpUUID, deviceInfo, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)

	host, err := ds.HostByIdentifier(ctx, hostSerial)
	require.NoError(t, err)
	require.NotZero(t, host.ID)

	// Existing behavior: host→IdP account link by UUID.
	var idpAcctUUID string
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &idpAcctUUID,
			"SELECT account_uuid FROM host_mdm_idp_accounts WHERE host_uuid = ?", host.UUID)
	})
	require.Equal(t, idpUUID, idpAcctUUID)

	// Regression for #41985: the host_scim_user mapping must also exist so
	// fullname/department/groups surface on the host details page.
	var mappingCount int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &mappingCount,
			"SELECT COUNT(*) FROM host_scim_user WHERE host_id = ?", host.ID)
	})
	require.Equal(t, 1, mappingCount, "expected host_scim_user mapping to be created for migrated host (issue #41985)")

	var gotScimUserID uint
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &gotScimUserID,
			"SELECT scim_user_id FROM host_scim_user WHERE host_id = ?", host.ID)
	})
	require.Equal(t, scimUser.ID, gotScimUserID)

	// Re-enrollment of the same hardware must be idempotent: no duplicate
	// key error, exactly one mapping row, no stale change. host_scim_user
	// has host_id as the PK, so a raw re-INSERT would fail.
	_, err = ds.IngestMDMAppleDeviceFromOTAEnrollment(ctx, nil, idpUUID, deviceInfo, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	var hostCount int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &hostCount,
			"SELECT COUNT(*) FROM hosts WHERE uuid = ?", host.UUID)
	})
	require.Equal(t, 1, hostCount)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &mappingCount,
			"SELECT COUNT(*) FROM host_scim_user WHERE host_id = ?", host.ID)
	})
	require.Equal(t, 1, mappingCount)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &gotScimUserID,
			"SELECT scim_user_id FROM host_scim_user WHERE host_id = ?", host.ID)
	})
	require.Equal(t, scimUser.ID, gotScimUserID)

	// No SCIM user → no mapping created, ingest still succeeds.
	const (
		unmatchedIdpUUID    = "test-idp-account-uuid-no-scim"
		unmatchedHostUDID   = "TAHOE-MIGRATED-UDID-NOMATCH"
		unmatchedHostSerial = "TAHOEMIGRATED02"
	)
	err = ds.InsertMDMIdPAccount(ctx, &fleet.MDMIdPAccount{
		UUID:     unmatchedIdpUUID,
		Username: "no.scim",
		Fullname: "No Scim",
		Email:    "no.scim@example.com",
	})
	require.NoError(t, err)
	_, err = ds.IngestMDMAppleDeviceFromOTAEnrollment(ctx, nil, unmatchedIdpUUID, fleet.MDMAppleMachineInfo{
		Serial:  unmatchedHostSerial,
		Product: "MacBook Pro",
		UDID:    unmatchedHostUDID,
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	unmatchedHost, err := ds.HostByIdentifier(ctx, unmatchedHostSerial)
	require.NoError(t, err)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &mappingCount,
			"SELECT COUNT(*) FROM host_scim_user WHERE host_id = ?", unmatchedHost.ID)
	})
	require.Equal(t, 0, mappingCount)

	// Empty idpUUID → no IdP or SCIM mapping created (existing else-branch behavior).
	const emptyIdpHostSerial = "TAHOEMIGRATED03"
	_, err = ds.IngestMDMAppleDeviceFromOTAEnrollment(ctx, nil, "", fleet.MDMAppleMachineInfo{
		Serial:  emptyIdpHostSerial,
		Product: "MacBook Pro",
		UDID:    "TAHOE-MIGRATED-UDID-EMPTY",
	}, fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	emptyIdpHost, err := ds.HostByIdentifier(ctx, emptyIdpHostSerial)
	require.NoError(t, err)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &mappingCount,
			"SELECT COUNT(*) FROM host_scim_user WHERE host_id = ?", emptyIdpHost.ID)
	})
	require.Equal(t, 0, mappingCount)
	var idpLinkCount int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &idpLinkCount,
			"SELECT COUNT(*) FROM host_mdm_idp_accounts WHERE host_uuid = ?", emptyIdpHost.UUID)
	})
	require.Equal(t, 0, idpLinkCount)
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
		OsqueryHostID:  ptr.String("non-dep-osquery-id"),
		NodeKey:        ptr.String("non-dep-node-key"),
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
			challengeRetrievedAt: ptr.Time(time.Now().Add(-time.Hour).UTC().Round(time.Microsecond)),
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
				OsqueryHostID:   ptr.String("host0-osquery-id" + tc.caName),
				NodeKey:         ptr.String("host0-node-key" + tc.caName),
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
		OsqueryHostID:   ptr.String("host0-osquery-id"),
		NodeKey:         ptr.String("host0-node-key"),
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

func testAppleMDMSetBatchAsyncLastSeenAt(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// create some hosts, all enrolled
	enrolledHosts := make([]*fleet.Host, 2)
	for i := 0; i < len(enrolledHosts); i++ {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:      fmt.Sprintf("test-host%d-name", i),
			OsqueryHostID: ptr.String(fmt.Sprintf("osquery-%d", i)),
			NodeKey:       ptr.String(fmt.Sprintf("nodekey-%d", i)),
			UUID:          fmt.Sprintf("test-uuid-%d", i),
			Platform:      "darwin",
		})
		require.NoError(t, err)
		nanoEnroll(t, ds, h, false)
		enrolledHosts[i] = h
		t.Logf("enrolled host [%d]: %s", i, h.UUID)
	}

	getHostLastSeenAt := func(h *fleet.Host) time.Time {
		var lastSeenAt time.Time
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &lastSeenAt,
				`SELECT nst.seen_time FROM nano_seen_times nst JOIN nano_enrollments ne ON ne.id = nst.id WHERE ne.device_id = ?`, h.UUID)
		})
		return lastSeenAt
	}

	storage, err := ds.NewTestMDMAppleMDMStorage(2, 5*time.Second)
	require.NoError(t, err)
	commander := apple_mdm.NewMDMAppleCommander(storage, pusherFunc(okPusherFunc))

	// enqueue a command for a couple of enrolled hosts
	uuid1 := uuid.NewString()
	rawCmd1 := createRawAppleCmd("ProfileList", uuid1)
	err = commander.EnqueueCommand(ctx, []string{enrolledHosts[0].UUID, enrolledHosts[1].UUID}, rawCmd1)
	require.NoError(t, err)

	// at this point, the seen time is still the original value
	ts1, ts2 := getHostLastSeenAt(enrolledHosts[0]), getHostLastSeenAt(enrolledHosts[1])

	time.Sleep(time.Second + time.Millisecond) // ensure a distinct mysql timestamp

	// simulate a result for enrolledHosts[0]
	err = storage.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: enrolledHosts[0].UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: uuid1,
		Status:      "Acknowledged",
		Raw:         []byte(rawCmd1),
	})
	require.NoError(t, err)

	// simulate a result for enrolledHosts[1]
	err = storage.StoreCommandReport(&mdm.Request{
		EnrollID: &mdm.EnrollID{ID: enrolledHosts[1].UUID},
		Context:  ctx,
	}, &mdm.CommandResults{
		CommandUUID: uuid1,
		Status:      "Error",
		Raw:         []byte(rawCmd1),
	})
	require.NoError(t, err)

	// timestamps should've been updated
	ts1b, ts2b := getHostLastSeenAt(enrolledHosts[0]), getHostLastSeenAt(enrolledHosts[1])
	require.True(t, ts1b.After(ts1))
	require.True(t, ts2b.After(ts2))
}

func testGetNanoMDMEnrollmentDetails(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host1-name",
		OsqueryHostID: ptr.String("1337"),
		NodeKey:       ptr.String("1337"),
		UUID:          "test-uuid-1",
		TeamID:        nil,
		Platform:      "darwin",
	})
	require.NoError(t, err)

	details, err := ds.GetNanoMDMEnrollmentDetails(ctx, host.UUID)
	require.NoError(t, err)
	require.Nil(t, details.LastMDMEnrollmentTime)
	require.Nil(t, details.LastMDMSeenTime)

	// add user and device enrollment for this device. Timestamps should not be updated so nothing
	// returned yet
	nanoEnroll(t, ds, host, true)

	details, err = ds.GetNanoMDMEnrollmentDetails(ctx, host.UUID)
	require.NoError(t, err)
	require.NotNil(t, details.LastMDMEnrollmentTime) // defaults to current time on creation
	require.NotNil(t, details.LastMDMSeenTime)       // defaults to time 0 value

	// Add a BYOD host
	byodHost, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-byod-host1-name",
		OsqueryHostID: ptr.String("1338"),
		NodeKey:       ptr.String("1338"),
		UUID:          "test-byod-uuid-2",
		TeamID:        nil,
		Platform:      "ios",
	})
	require.NoError(t, err)
	nanoEnrollUserDevice(t, ds, byodHost)

	details, err = ds.GetNanoMDMEnrollmentDetails(ctx, byodHost.UUID)
	require.NoError(t, err)
	require.NotNil(t, details.LastMDMEnrollmentTime) // defaults to current time on creation
	require.NotNil(t, details.LastMDMSeenTime)       // defaults to time 0 value

	authenticateTime := time.Now().Add(-1 * time.Hour).UTC().Round(time.Second)
	deviceEnrollTime := time.Now().Add(-2 * time.Hour).UTC().Round(time.Second)
	userEnrollTime := time.Now().Add(-3 * time.Hour).UTC().Round(time.Second)

	byodDeviceAuthenticateTime := time.Now().Add(-4 * time.Hour).UTC().Round(time.Second)
	byodDeviceEnrollTime := time.Now().Add(-5 * time.Hour).UTC().Round(time.Second)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE nano_devices SET authenticate_at=? WHERE id = ?`, authenticateTime, host.UUID)
		if err != nil {
			return err
		}
		_, err = q.ExecContext(ctx, `UPDATE nano_seen_times nst JOIN nano_enrollments ne ON ne.id = nst.id SET nst.seen_time=? WHERE ne.type='Device' AND ne.device_id = ?`, deviceEnrollTime, host.UUID)
		if err != nil {
			return err
		}
		_, err = q.ExecContext(ctx, `UPDATE nano_seen_times nst JOIN nano_enrollments ne ON ne.id = nst.id SET nst.seen_time=? WHERE ne.type='User' AND ne.device_id = ?`, userEnrollTime, host.UUID)
		if err != nil {
			return err
		}

		_, err = q.ExecContext(ctx, `UPDATE nano_devices SET authenticate_at=? WHERE id = ?`, byodDeviceAuthenticateTime, byodHost.UUID)
		if err != nil {
			return err
		}
		_, err = q.ExecContext(ctx, `UPDATE nano_seen_times nst JOIN nano_enrollments ne ON ne.id = nst.id SET nst.seen_time=? WHERE ne.device_id = ?`, byodDeviceEnrollTime, byodHost.UUID)
		if err != nil {
			return err
		}
		return nil
	})

	details, err = ds.GetNanoMDMEnrollmentDetails(ctx, host.UUID)
	require.NoError(t, err)
	require.NotNil(t, details)
	assert.Equal(t, authenticateTime, *details.LastMDMEnrollmentTime)
	require.NotNil(t, details.LastMDMSeenTime)
	assert.Equal(t, deviceEnrollTime, *details.LastMDMSeenTime)

	details, err = ds.GetNanoMDMEnrollmentDetails(ctx, byodHost.UUID)
	require.NoError(t, err)
	require.NotNil(t, details)
	assert.Equal(t, byodDeviceAuthenticateTime, *details.LastMDMEnrollmentTime)
	require.NotNil(t, details.LastMDMSeenTime)
	assert.Equal(t, byodDeviceEnrollTime, *details.LastMDMSeenTime)

	// bootstrap token is not escrowed by default
	assert.False(t, details.BootstrapTokenEscrowed)

	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE nano_devices SET bootstrap_token_b64=? WHERE id = ?`, "dGVzdC10b2tlbg==", host.UUID)
		return err
	})

	details, err = ds.GetNanoMDMEnrollmentDetails(ctx, host.UUID)
	require.NoError(t, err)
	require.NotNil(t, details)
	assert.True(t, details.BootstrapTokenEscrowed)

	// unlock token: not set by default
	assert.Nil(t, details.UnlockToken)

	// set an unlock token and verify it round-trips
	unlockTokenValue := "test-unlock-token-bytes"
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE nano_devices SET unlock_token=?, unlock_token_at=CURRENT_TIMESTAMP WHERE id = ?`, []byte(unlockTokenValue), host.UUID)
		return err
	})

	details, err = ds.GetNanoMDMEnrollmentDetails(ctx, host.UUID)
	require.NoError(t, err)
	require.NotNil(t, details)
	require.NotNil(t, details.UnlockToken)
	assert.Equal(t, unlockTokenValue, *details.UnlockToken)

	// NULL unlock token returns nil
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE nano_devices SET unlock_token=NULL WHERE id = ?`, host.UUID)
		return err
	})

	details, err = ds.GetNanoMDMEnrollmentDetails(ctx, host.UUID)
	require.NoError(t, err)
	require.NotNil(t, details)
	assert.Nil(t, details.UnlockToken)
}

func testGetNanoMDMUserEnrollment(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// unknown host uuid
	userEnrollment, err := ds.GetNanoMDMUserEnrollment(ctx, "no-such-host")
	require.NoError(t, err)
	require.Nil(t, userEnrollment)

	username, uuid, err := ds.GetNanoMDMUserEnrollmentUsernameAndUUID(ctx, "no-such-host")
	require.NoError(t, err)
	require.Empty(t, username)
	require.Empty(t, uuid)

	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host1-name",
		OsqueryHostID: ptr.String("1337"),
		NodeKey:       ptr.String("1337"),
		UUID:          "test-uuid-1",
		TeamID:        nil,
		Platform:      "darwin",
	})
	require.NoError(t, err)

	details, err := ds.GetNanoMDMEnrollmentDetails(ctx, host.UUID)
	require.NoError(t, err)
	require.Nil(t, details.LastMDMEnrollmentTime)
	require.Nil(t, details.LastMDMSeenTime)

	userEnrollment, err = ds.GetNanoMDMUserEnrollment(ctx, host.UUID)
	require.NoError(t, err)
	require.Nil(t, userEnrollment)
	username, uuid, err = ds.GetNanoMDMUserEnrollmentUsernameAndUUID(ctx, host.UUID)
	require.NoError(t, err)
	require.Empty(t, username)
	require.Empty(t, uuid)

	// add user and device enrollment for this device. Timestamps should not be updated so nothing
	// returned yet
	nanoEnroll(t, ds, host, true)

	userEnrollment, err = ds.GetNanoMDMUserEnrollment(ctx, host.UUID)
	require.NoError(t, err)
	require.NotNil(t, userEnrollment)
	require.Equal(t, host.UUID, userEnrollment.DeviceID)
	require.True(t, userEnrollment.Enabled)
	require.Equal(t, "User", userEnrollment.Type)

	username, uuid, err = ds.GetNanoMDMUserEnrollmentUsernameAndUUID(ctx, host.UUID)
	require.NoError(t, err)
	require.Equal(t, nanoenroll_username, username)
	require.Equal(t, nanoenroll_useruuid_prefix+host.UUID, uuid)
}

func testAggregateMacOSSettingsAllPlatforms(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Create macOS/iOS/iPadOS devices on "No team".
	var hosts []*fleet.Host
	for i, platform := range []string{"darwin", "ios", "ipados"} {
		host, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:        fmt.Sprintf("hostname_%d", i),
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-time.Duration(i) * time.Minute),
			OsqueryHostID:   ptr.String(fmt.Sprintf("osquery-host-id_%d", i)),
			NodeKey:         ptr.String(fmt.Sprintf("node-key_%d", i)),
			UUID:            fmt.Sprintf("uuid_%d", i),
			HardwareSerial:  fmt.Sprintf("serial_%d", i),
			Platform:        platform,
		})
		require.NoError(t, err)
		nanoEnrollAndSetHostMDMData(t, ds, host, false)
		hosts = append(hosts, host)
	}

	// Create a profile for "No team".
	cp, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("foobar", "barfoo", 0), nil)
	require.NoError(t, err)

	// Upsert the profile with nil status, should be counted as pending.
	upsertHostCPs(hosts, []*fleet.MDMAppleConfigProfile{cp}, fleet.MDMOperationTypeInstall, nil, ctx, ds, t)
	res, err := ds.GetMDMAppleProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.EqualValues(t, len(hosts), res.Pending)
	require.EqualValues(t, 0, res.Failed)
	require.EqualValues(t, 0, res.Verifying)
	require.EqualValues(t, 0, res.Verified)
}

func testIsMDMAppleCommandQueuedForEnrollment(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	h1 := test.NewHost(t, ds, "h1", "1", "h1key", "h1uuid", time.Now())
	h2 := test.NewHost(t, ds, "h2", "2", "h2key", "h2uuid", time.Now())
	nanoEnroll(t, ds, h1, false)
	nanoEnroll(t, ds, h2, false)

	commander, _ := createMDMAppleCommanderAndStorage(t, ds)
	cmdUUID := uuid.NewString()
	require.NoError(t, commander.EnqueueCommand(ctx, []string{h1.UUID}, createRawAppleCmd("ProfileList", cmdUUID)))

	queued, err := ds.IsMDMAppleCommandQueuedForEnrollment(ctx, h1.UUID, cmdUUID)
	require.NoError(t, err)
	require.True(t, queued)

	queued, err = ds.IsMDMAppleCommandQueuedForEnrollment(ctx, h2.UUID, cmdUUID)
	require.NoError(t, err)
	require.False(t, queued)

	queued, err = ds.IsMDMAppleCommandQueuedForEnrollment(ctx, h1.UUID, uuid.NewString())
	require.NoError(t, err)
	require.False(t, queued)
}

func testGetMDMAppleEnrolledDeviceDeletedFromFleet(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// create macOS/iOS/iPadOS enrolled devices and an unenrolled one
	var hosts []*fleet.Host
	for i, platform := range []string{"darwin", "ios", "ipados", "linux"} {
		host, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:        fmt.Sprintf("hostname_%d", i),
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-time.Duration(i) * time.Minute),
			OsqueryHostID:   ptr.String(fmt.Sprintf("osquery-host-id_%d", i)),
			NodeKey:         ptr.String(fmt.Sprintf("node-key_%d", i)),
			UUID:            fmt.Sprintf("uuid_%d", i),
			HardwareSerial:  fmt.Sprintf("serial_%d", i),
			Platform:        platform,
		})
		require.NoError(t, err)

		if platform != "linux" {
			nanoEnrollAndSetHostMDMData(t, ds, host, false)
		}
		hosts = append(hosts, host)
	}

	// Create BYOD Personal enrollments for iOS and iPadOS devices
	for i, platform := range []string{"ios", "ipados"} {
		host, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:        fmt.Sprintf("byod_hostname_%d", i),
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-time.Duration(i) * time.Minute),
			OsqueryHostID:   ptr.String(fmt.Sprintf("osquery-host-id-byod_%d", i)),
			NodeKey:         ptr.String(fmt.Sprintf("node-key-byod_%d", i)),
			UUID:            fmt.Sprintf("byod_uuid_%d", i),
			HardwareSerial:  fmt.Sprintf("byod_uuid_%d", i),
			Platform:        platform,
		})
		require.NoError(t, err)
		nanoEnrollUserDeviceAndSetHostMDMData(t, ds, host)

		hosts = append(hosts, host)
	}

	// get for any of those hosts returns not found because the host entry still exists
	for _, h := range hosts {
		_, err := ds.GetMDMAppleEnrolledDeviceDeletedFromFleet(ctx, h.UUID)
		require.Error(t, err)
		require.True(t, errors.Is(err, sql.ErrNoRows))
	}
	ids, err := ds.ListMDMAppleEnrolledIPhoneIpadDeletedFromFleet(ctx, 10)
	require.NoError(t, err)
	require.Len(t, ids, 0)

	// delete the darwin and ios hosts
	err = ds.DeleteHost(ctx, hosts[0].ID)
	require.NoError(t, err)
	err = ds.DeleteHost(ctx, hosts[1].ID)
	require.NoError(t, err)

	// darwin device info can be retrieved
	info, err := ds.GetMDMAppleEnrolledDeviceDeletedFromFleet(ctx, hosts[0].UUID)
	require.NoError(t, err)
	require.Equal(t, hosts[0].UUID, info.ID)
	require.Equal(t, hosts[0].HardwareSerial, info.SerialNumber)
	require.Equal(t, hosts[0].Platform, info.Platform)
	require.NotEmpty(t, info.Authenticate)

	// ios device info can be retrieved
	info, err = ds.GetMDMAppleEnrolledDeviceDeletedFromFleet(ctx, hosts[1].UUID)
	require.NoError(t, err)
	require.Equal(t, hosts[1].UUID, info.ID)
	require.Equal(t, hosts[1].HardwareSerial, info.SerialNumber)
	require.Equal(t, hosts[1].Platform, info.Platform)
	require.NotEmpty(t, info.Authenticate)

	// the others still cannot be retrieved (add an invalid host uuid for good measure)
	for _, huuid := range []string{hosts[2].UUID, hosts[3].UUID, hosts[4].UUID, hosts[5].UUID, uuid.NewString()} {
		_, err := ds.GetMDMAppleEnrolledDeviceDeletedFromFleet(ctx, huuid)
		require.Error(t, err)
		require.True(t, errors.Is(err, sql.ErrNoRows))
	}

	// list returns only 1 because it ignores macOS
	ids, err = ds.ListMDMAppleEnrolledIPhoneIpadDeletedFromFleet(ctx, 10)
	require.NoError(t, err)
	require.Len(t, ids, 1)
	require.ElementsMatch(t, []string{hosts[1].UUID}, ids)

	// delete the darwin and ios BYOD hosts
	err = ds.DeleteHost(ctx, hosts[4].ID)
	require.NoError(t, err)
	err = ds.DeleteHost(ctx, hosts[5].ID)
	require.NoError(t, err)

	// ios device info can be retrieved
	info, err = ds.GetMDMAppleEnrolledDeviceDeletedFromFleet(ctx, hosts[4].UUID)
	require.NoError(t, err)
	require.Equal(t, hosts[4].UUID, info.ID)
	require.Equal(t, hosts[4].HardwareSerial, info.SerialNumber)
	require.Equal(t, hosts[4].Platform, info.Platform)
	require.NotEmpty(t, info.Authenticate)

	// iPadOS device info can be retrieved
	info, err = ds.GetMDMAppleEnrolledDeviceDeletedFromFleet(ctx, hosts[5].UUID)
	require.NoError(t, err)
	require.Equal(t, hosts[5].UUID, info.ID)
	require.Equal(t, hosts[5].HardwareSerial, info.SerialNumber)
	require.Equal(t, hosts[5].Platform, info.Platform)
	require.NotEmpty(t, info.Authenticate)

	// list returns only 3 because it ignores macOS
	ids, err = ds.ListMDMAppleEnrolledIPhoneIpadDeletedFromFleet(ctx, 10)
	require.NoError(t, err)
	require.Len(t, ids, 3)
	require.ElementsMatch(t, []string{hosts[1].UUID, hosts[4].UUID, hosts[5].UUID}, ids)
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

func testUpdateNanoMDMUserEnrollmentUsername(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	host0, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("host0-osquery-id"),
		NodeKey:         ptr.String("host0-node-key"),
		UUID:            "host0-test-uuid",
		Hostname:        "hostname0",
	})
	require.NoError(t, err)

	// Another user-enrolled host to verify isolation
	host1, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   ptr.String("host1-osquery-id"),
		NodeKey:         ptr.String("host1-node-key"),
		UUID:            "host1-test-uuid",
		Hostname:        "hostname1",
	})
	require.NoError(t, err)

	nanoEnroll(t, ds, host0, true)
	nanoEnroll(t, ds, host1, true)

	user0, userUUID0, err := ds.GetNanoMDMUserEnrollmentUsernameAndUUID(ctx, host0.UUID)
	require.NoError(t, err)
	require.Equal(t, nanoenroll_username, user0)

	user1, userUUID1, err := ds.GetNanoMDMUserEnrollmentUsernameAndUUID(ctx, host1.UUID)
	require.NoError(t, err)
	require.Equal(t, nanoenroll_username, user1)

	err = ds.UpdateNanoMDMUserEnrollmentUsername(ctx, host0.UUID, userUUID0, "newfleetie")
	require.NoError(t, err)

	user0, fetchedUserUUID0, err := ds.GetNanoMDMUserEnrollmentUsernameAndUUID(ctx, host0.UUID)
	require.NoError(t, err)
	require.Equal(t, "newfleetie", user0)
	require.Equal(t, userUUID0, fetchedUserUUID0)

	user1, fetchedUserUUID1, err := ds.GetNanoMDMUserEnrollmentUsernameAndUUID(ctx, host1.UUID)
	require.NoError(t, err)
	require.Equal(t, nanoenroll_username, user1)
	require.Equal(t, userUUID1, fetchedUserUUID1)
}

func testGetLatestAppleMDMCommandOfType(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Fails if host does not have a record
	_, err := ds.GetLatestAppleMDMCommandOfType(ctx, "non-existing-uuid", "DeviceLock")
	require.Error(t, err)
	require.True(t, errors.Is(err, sql.ErrNoRows))

	// Nano enroll a single device
	realHostUUID := uuid.NewString()
	host := &fleet.Host{
		UUID:           realHostUUID,
		HardwareSerial: "serial",
		Platform:       "darwin",
		TeamID:         nil,
	}
	nanoEnroll(t, ds, host, false)

	// Insert one record
	deviceLockCommandUUID := uuid.NewString()
	requestType := "DeviceLock"
	insertIntoNanoViewQueue(t, ds, host.UUID, deviceLockCommandUUID, requestType)

	// Fails if host does exist but not request type
	_, err = ds.GetLatestAppleMDMCommandOfType(ctx, host.UUID, "EnableLostMode")
	require.Error(t, err)
	require.True(t, errors.Is(err, sql.ErrNoRows))

	// Succeeds if host and request type exist
	cmd, err := ds.GetLatestAppleMDMCommandOfType(ctx, host.UUID, requestType)
	require.NoError(t, err)
	require.Equal(t, deviceLockCommandUUID, cmd.CommandUUID)
	require.Equal(t, requestType, cmd.RequestType)
}

// insertIntoNanoViewQueue is a helper function that populates the entries that nano_view_queue is made up of.
func insertIntoNanoViewQueue(t *testing.T, ds *Datastore, hostUUID, commandUUID, requestType string) {
	ctx := t.Context()
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		// Insert into nano_commands
		_, err := q.ExecContext(ctx, `INSERT INTO nano_commands (command_uuid, request_type, command, subtype) VALUES (?, ?, '<?xml', 'None')`, commandUUID, requestType)
		require.NoError(t, err)

		// Insert into nano_enrollment_queue
		_, err = q.ExecContext(ctx, `INSERT INTO nano_enrollment_queue (id, command_uuid, active, priority) VALUES (?, ?, 1, 0)`, hostUUID, commandUUID)
		require.NoError(t, err)

		// Insert into nano_command_results
		_, err = q.ExecContext(ctx, `INSERT INTO nano_command_results (id, command_uuid, status, result, not_now_tally) VALUES (?, ?, 'Acknowledged', '<?xml', 0)`, hostUUID, commandUUID)
		return err
	})
}

func testSetLockCommandForLostModeCheckin(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	hostID := uint(1)
	commandUUID := uuid.NewString()

	// Insert successfully
	err := ds.SetLockCommandForLostModeCheckin(ctx, hostID, commandUUID)
	require.NoError(t, err)

	// Fails if trying to insert on existing row
	err = ds.SetLockCommandForLostModeCheckin(ctx, hostID, commandUUID)
	require.Error(t, err)
}

func testDeviceLocation(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	iOSHost := newTestHostWithPlatform(t, ds, "iphone_"+t.Name(), string(fleet.IOSPlatform), nil)

	expected := fleet.HostLocationData{HostID: iOSHost.ID, Latitude: 42.42, Longitude: -42.42}
	err := ds.InsertHostLocationData(ctx, expected)
	require.NoError(t, err)

	locData, err := ds.GetHostLocationData(ctx, iOSHost.ID)
	require.NoError(t, err)

	assert.Equal(t, expected, *locData)

	// Update data
	expected = fleet.HostLocationData{HostID: iOSHost.ID, Latitude: 20.25, Longitude: 20.25}
	err = ds.InsertHostLocationData(ctx, expected)
	require.NoError(t, err)

	locData, err = ds.GetHostLocationData(ctx, iOSHost.ID)
	require.NoError(t, err)

	assert.Equal(t, expected, *locData)

	err = ds.DeleteHostLocationData(ctx, iOSHost.ID)
	require.NoError(t, err)

	_, err = ds.GetHostLocationData(ctx, iOSHost.ID)
	require.True(t, fleet.IsNotFound(err))
}

func testGetDEPAssignProfileExpiredCooldowns(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	host := newTestHostWithPlatform(t, ds, "macos", "macos", nil)

	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO host_dep_assignments (host_id, profile_uuid, hardware_serial) VALUES (?, ?, ?)`, host.ID, uuid.NewString(), host.HardwareSerial)
		return err
	})

	cooldowns, err := ds.GetDEPAssignProfileExpiredCooldowns(ctx)
	require.NoError(t, err)
	require.Len(t, cooldowns, 0, "no failed assign response")

	// Set failed and assigned response within the last minute
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE host_dep_assignments SET assign_profile_response = ?, retry_job_id = 0, response_updated_at = NOW() WHERE host_id = ?`, fleet.DEPAssignProfileResponseFailed, host.ID)
		return err
	})
	cooldowns, err = ds.GetDEPAssignProfileExpiredCooldowns(ctx)
	require.NoError(t, err)
	require.Len(t, cooldowns, 0, "failed but still in cooldown")

	// Set response_updated_at to be dep cooldown + 10 seconds to avoid timing issues
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE host_dep_assignments SET response_updated_at = DATE_SUB(NOW(), INTERVAL ? SECOND) WHERE host_id = ?`, depFailedCooldownPeriod.Seconds()+10, host.ID)
		return err
	})
	cooldowns, err = ds.GetDEPAssignProfileExpiredCooldowns(ctx)
	require.NoError(t, err)
	require.Len(t, cooldowns, 1, "failed and cooldown expired")

	// Generate 200 entries to test limit and order by
	for i := range 200 {
		h := newTestHostWithPlatform(t, ds, fmt.Sprintf("host-%d", i), "macos", nil)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO host_dep_assignments (host_id, profile_uuid, assign_profile_response, response_updated_at, retry_job_id, hardware_serial) VALUES (?, ?, ?, DATE_SUB(NOW(), INTERVAL ? SECOND), 0, ?)`, h.ID, uuid.NewString(), fleet.DEPAssignProfileResponseFailed, depFailedCooldownPeriod.Seconds()+10, h.HardwareSerial)
			return err
		})
	}

	cooldowns, err = ds.GetDEPAssignProfileExpiredCooldowns(ctx)
	require.NoError(t, err)
	require.Len(t, cooldowns, 1, "only expect no team ID")
	allSerials := []string{}
	for _, cd := range cooldowns {
		allSerials = append(allSerials, cd...)
	}
	require.Len(t, allSerials, apple_mdm.DEPSyncLimit, "limit process cooldowns to sync limit")
	require.LessOrEqual(t, len(allSerials), 1000, "never go above 1000 devices as per Apple's recommendations")
}

func testDEPAssignProfileThrottledRetryAfter(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "org", EncryptedToken: []byte(uuid.NewString()), RenewAt: time.Now().Add(24 * time.Hour)})
	require.NoError(t, err)
	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname: "throttled", OsqueryHostID: new("throttled"), NodeKey: new("throttled"),
		UUID: "throttled-uuid", HardwareSerial: "throttled-serial", Platform: "darwin",
	})
	require.NoError(t, err)
	require.NoError(t, ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*host}, abmToken.ID, make(map[uint]time.Time)))

	respond := func(status fleet.DEPAssignProfileResponseStatus, retryAfterSeconds int) {
		require.NoError(t, ds.UpdateHostDEPAssignProfileResponses(ctx, &godep.ProfileResponse{
			ProfileUUID:       "profile",
			Devices:           map[string]string{host.HardwareSerial: string(status)},
			RetryAfterSeconds: retryAfterSeconds,
		}, abmToken.ID))
	}
	retryAfter := func() *time.Time {
		a, err := ds.GetHostDEPAssignment(ctx, host.ID)
		require.NoError(t, err)
		return a.ThrottledRetryAfter
	}
	// ageResponse moves the stored times back as if the response arrived d ago.
	ageResponse := func(d time.Duration) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE host_dep_assignments SET
				response_updated_at = DATE_SUB(response_updated_at, INTERVAL ? SECOND),
				throttled_retry_after = DATE_SUB(throttled_retry_after, INTERVAL ? SECOND)
				WHERE host_id = ?`, d.Seconds(), d.Seconds(), host.ID)
			return err
		})
	}
	requireCooldown := func(want bool) {
		t.Helper()
		skip, assign, err := ds.ScreenDEPAssignProfileSerialsForCooldown(ctx, []string{host.HardwareSerial})
		require.NoError(t, err)
		expired, err := ds.GetDEPAssignProfileExpiredCooldowns(ctx)
		require.NoError(t, err)
		if want {
			require.Equal(t, []string{host.HardwareSerial}, skip["org"])
			require.Empty(t, assign)
			require.Empty(t, expired)
		} else {
			require.Empty(t, skip)
			require.Equal(t, []string{host.HardwareSerial}, assign["org"])
			require.Equal(t, map[uint][]string{0: {host.HardwareSerial}}, expired)
		}
	}

	// Apple's wait shorter than the fixed cooldown is honored
	respond(fleet.DEPAssignProfileResponseThrottled, 7200)
	require.NotNil(t, retryAfter())
	require.WithinDuration(t, time.Now().Add(2*time.Hour), *retryAfter(), time.Minute)
	requireCooldown(true)
	ageResponse(2*time.Hour + time.Minute)
	requireCooldown(false)

	// and so is a wait longer than the fixed cooldown
	respond(fleet.DEPAssignProfileResponseThrottled, int((30 * time.Hour).Seconds()))
	ageResponse(depThrottledCooldownPeriod + time.Hour)
	requireCooldown(true)
	ageResponse(6 * time.Hour)
	requireCooldown(false)

	// but it's capped
	respond(fleet.DEPAssignProfileResponseThrottled, int((30 * 24 * time.Hour).Seconds()))
	require.WithinDuration(t, time.Now().Add(depThrottledMaxRetryAfter), *retryAfter(), time.Minute)

	// without Apple's wait, the fixed cooldown applies
	for _, seconds := range []int{0, -1} {
		respond(fleet.DEPAssignProfileResponseThrottled, seconds)
		require.Nil(t, retryAfter())
		requireCooldown(true)
		ageResponse(depThrottledCooldownPeriod - time.Hour)
		requireCooldown(true)
		ageResponse(time.Hour + time.Minute)
		requireCooldown(false)
	}

	// any other response clears it, even when Apple throttled other devices in the same request
	respond(fleet.DEPAssignProfileResponseThrottled, 7200)
	require.NotNil(t, retryAfter())
	respond(fleet.DEPAssignProfileResponseSuccess, 7200)
	require.Nil(t, retryAfter())
}

func testMDMAppleHostsDiskEncryption(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	enableMacOSDiskEncryptionForTest(t, ds, nil)

	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "test team"})
	require.NoError(t, err)
	enableMacOSDiskEncryptionForTest(t, ds, &team.ID)

	hostCountEncryptionStatus := func(status fleet.DiskEncryptionStatus, teamID *uint) int {
		gotHosts, err := ds.ListHosts(
			ctx,
			fleet.TeamFilter{User: &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}},
			fleet.HostListOptions{OSSettingsDiskEncryptionFilter: status, TeamFilter: teamID},
		)
		require.NoError(t, err)
		return len(gotHosts)
	}

	hostUnenrolled := test.NewHost(t, ds, "host-unenrolled", "", "key-1", "uuid-1", time.Now())
	hostEnrolled := test.NewHost(t, ds, "host-enrolled", "", "key-2", "uuid-2", time.Now())
	nanoEnrollUserDeviceAndSetHostMDMData(t, ds, hostEnrolled)

	FVProfile, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP(fleetmdm.FleetFileVaultProfileName, mobileconfig.FleetFileVaultPayloadIdentifier, team.ID), nil)
	require.NoError(t, err)

	upsertHostCPs(
		[]*fleet.Host{hostUnenrolled},
		[]*fleet.MDMAppleConfigProfile{FVProfile},
		fleet.MDMOperationTypeInstall,
		&fleet.MDMDeliveryVerifying,
		ctx, ds, t,
	)
	oneMinuteAfterThreshold := time.Now().Add(+1 * time.Minute)
	createDiskEncryptionRecord(ctx, ds, t, hostUnenrolled, "key-1", true, oneMinuteAfterThreshold)

	fvProfileSummary, err := ds.GetMDMAppleFileVaultSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(0), fvProfileSummary.Verifying)
	require.Equal(t, 0, hostCountEncryptionStatus(fleet.DiskEncryptionVerifying, nil))

	upsertHostCPs(
		[]*fleet.Host{hostEnrolled},
		[]*fleet.MDMAppleConfigProfile{FVProfile},
		fleet.MDMOperationTypeInstall,
		&fleet.MDMDeliveryVerifying,
		ctx, ds, t,
	)
	oneMinuteAfterThreshold = time.Now().Add(+1 * time.Minute)
	createDiskEncryptionRecord(ctx, ds, t, hostEnrolled, "key-2", true, oneMinuteAfterThreshold)

	fvProfileSummary, err = ds.GetMDMAppleFileVaultSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(1), fvProfileSummary.Verifying)
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionVerifying, nil))

	upsertHostCPs(
		[]*fleet.Host{hostEnrolled},
		[]*fleet.MDMAppleConfigProfile{FVProfile},
		fleet.MDMOperationTypeInstall,
		&fleet.MDMDeliveryPending,
		ctx, ds, t,
	)

	fvProfileSummary, err = ds.GetMDMAppleFileVaultSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, fvProfileSummary)
	require.Equal(t, uint(1), fvProfileSummary.Enforcing)
	require.Equal(t, 1, hostCountEncryptionStatus(fleet.DiskEncryptionEnforcing, nil))
}

func testDeleteMDMAppleDeclarationByNameCancelsInstalls(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	SetTestABMAssets(t, ds, "fleet")

	runTest := func(t *testing.T, teamID *uint) {
		// Create two declarations.
		appleDecls := []*fleet.MDMAppleDeclaration{
			declForTest("D1", "D1", "{}"),
			declForTest("D2", "D2", "{}"),
		}
		_, err := ds.BatchSetMDMProfiles(ctx, teamID, nil, nil, appleDecls, nil, nil)
		require.NoError(t, err)
		declNameToDeclarations := make(map[string]*fleet.MDMConfigProfilePayload)
		profs, _, err := ds.ListMDMConfigProfiles(ctx, teamID, fleet.MDMConfigProfileLabelFilter{}, fleet.ListOptions{})
		require.NoError(t, err)
		for _, prof := range profs {
			declNameToDeclarations[prof.Name] = prof
		}

		// Delete declaration D1.
		err = ds.DeleteMDMAppleDeclarationByName(ctx, teamID, "D1")
		require.NoError(t, err)

		// Create two hosts.
		var opts []test.NewHostOption
		if teamID != nil {
			opts = append(opts, test.WithTeamID(*teamID))
		}
		host1 := test.NewHost(t, ds, "host1", "1"+t.Name(), "h1key"+t.Name(), "host1uuid"+t.Name(), time.Now(), opts...)
		host2 := test.NewHost(t, ds, "host2", "2"+t.Name(), "h2key"+t.Name(), "host2uuid"+t.Name(), time.Now(), opts...)
		nanoEnroll(t, ds, host1, false)
		nanoEnroll(t, ds, host2, false)

		for _, h := range []*fleet.Host{host1, host2} {
			err = ds.SetOrUpdateMDMData(ctx, h.ID, false, true, "https://fleetdm.com", false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
			require.NoError(t, err)
		}

		// Set the D2 declaration as pending install on host1, installed on host2
		forceSetAppleHostDeclarationStatus(t, ds, host1.UUID, test.ToMDMAppleDecl(declNameToDeclarations["D2"]), fleet.MDMOperationTypeInstall, "")
		forceSetAppleHostDeclarationStatus(t, ds, host2.UUID, test.ToMDMAppleDecl(declNameToDeclarations["D2"]), fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerified)
		assertHostProfileOpStatus(t, ds, host1.UUID,
			hostProfileOpStatus{declNameToDeclarations["D2"].ProfileUUID, fleet.MDMDeliveryPending, fleet.MDMOperationTypeInstall})
		assertHostProfileOpStatus(t, ds, host2.UUID,
			hostProfileOpStatus{declNameToDeclarations["D2"].ProfileUUID, fleet.MDMDeliveryVerified, fleet.MDMOperationTypeInstall})

		// Delete declaration D2.
		err = ds.DeleteMDMAppleDeclarationByName(ctx, teamID, "D2")
		require.NoError(t, err)

		assertHostProfileOpStatus(t, ds, host1.UUID)
		assertHostProfileOpStatus(t, ds, host2.UUID,
			hostProfileOpStatus{declNameToDeclarations["D2"].ProfileUUID, fleet.MDMDeliveryPending, fleet.MDMOperationTypeRemove})

		// Deleting unexisting declaration should not fail.
		err = ds.DeleteMDMAppleDeclarationByName(ctx, teamID, "D3")
		require.NoError(t, err)
	}

	t.Run("No team", func(t *testing.T) {
		runTest(t, nil)
	})

	t.Run("Team", func(t *testing.T) {
		team, err := ds.NewTeam(t.Context(), &fleet.Team{
			Name: t.Name(),
		})
		require.NoError(t, err)
		runTest(t, &team.ID)
	})
}

func testBatchSetMDMAppleDeclarationsCaseChange(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	SetTestABMAssets(t, ds, "fleet")

	runTest := func(t *testing.T, teamID *uint) {
		// Create a declaration with mixed-case name.
		appleDecls := []*fleet.MDMAppleDeclaration{
			declForTest("Software Update Settings", "SUS", "{}"),
		}
		_, err := ds.BatchSetMDMProfiles(ctx, teamID, nil, nil, appleDecls, nil, nil)
		require.NoError(t, err)

		// Read back and capture the declaration UUID.
		profs, _, err := ds.ListMDMConfigProfiles(ctx, teamID, fleet.MDMConfigProfileLabelFilter{}, fleet.ListOptions{})
		require.NoError(t, err)
		require.Len(t, profs, 1)
		origUUID := profs[0].ProfileUUID
		require.Equal(t, "Software Update Settings", profs[0].Name)
		origIdentifier := profs[0].Identifier

		// Create two hosts and enroll them.
		var opts []test.NewHostOption
		if teamID != nil {
			opts = append(opts, test.WithTeamID(*teamID))
		}
		host1 := test.NewHost(t, ds, "host1", "1"+t.Name(), "h1key"+t.Name(), "host1uuid"+t.Name(), time.Now(), opts...)
		host2 := test.NewHost(t, ds, "host2", "2"+t.Name(), "h2key"+t.Name(), "host2uuid"+t.Name(), time.Now(), opts...)
		nanoEnroll(t, ds, host1, false)
		nanoEnroll(t, ds, host2, false)
		for _, h := range []*fleet.Host{host1, host2} {
			err = ds.SetOrUpdateMDMData(ctx, h.ID, false, true, "https://fleetdm.com", false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
			require.NoError(t, err)
		}

		// Force host1 to have a verified install, host2 to have a pending install.
		forceSetAppleHostDeclarationStatus(t, ds, host1.UUID, test.ToMDMAppleDecl(profs[0]), fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerified)
		forceSetAppleHostDeclarationStatus(t, ds, host2.UUID, test.ToMDMAppleDecl(profs[0]), fleet.MDMOperationTypeInstall, "")

		// Batch-set again with only the name case changed (lowercase).
		appleDecls = []*fleet.MDMAppleDeclaration{
			declForTest("software update settings", "SUS", "{}"),
		}
		_, err = ds.BatchSetMDMProfiles(ctx, teamID, nil, nil, appleDecls, nil, nil)
		require.NoError(t, err)

		// Sub-test 1: case change preserves declaration UUID and updates name.
		t.Run("preserves declaration UUID", func(t *testing.T) {
			profs, _, err := ds.ListMDMConfigProfiles(ctx, teamID, fleet.MDMConfigProfileLabelFilter{}, fleet.ListOptions{})
			require.NoError(t, err)
			require.Len(t, profs, 1, "expected exactly 1 declaration, got %d (duplicate created)", len(profs))
			require.Equal(t, origUUID, profs[0].ProfileUUID, "declaration UUID should not change on name case change")
			require.Equal(t, "software update settings", profs[0].Name, "name should be updated to new case")
			require.Equal(t, origIdentifier, profs[0].Identifier, "identifier should be unchanged")
		})

		// Sub-test 2: verified install is NOT turned into a remove+reinstall.
		t.Run("verified install not disrupted", func(t *testing.T) {
			assertHostProfileOpStatus(t, ds, host1.UUID,
				hostProfileOpStatus{origUUID, fleet.MDMDeliveryVerified, fleet.MDMOperationTypeInstall})
		})

		// Sub-test 3: pending install is NOT turned into a remove.
		t.Run("pending install not disrupted", func(t *testing.T) {
			assertHostProfileOpStatus(t, ds, host2.UUID,
				hostProfileOpStatus{origUUID, fleet.MDMDeliveryPending, fleet.MDMOperationTypeInstall})
		})

		// Sub-test 4: host profile has updated name for the declaration.
		t.Run("host profile reflects name change", func(t *testing.T) {
			profs, err := ds.GetHostMDMAppleProfiles(ctx, host1.UUID)
			require.NoError(t, err)
			require.Len(t, profs, 1)
			require.Equal(t, "software update settings", profs[0].Name, "host profile should reflect declaration name change")
		})
	}

	t.Run("No team", func(t *testing.T) {
		runTest(t, nil)
	})

	t.Run("Team", func(t *testing.T) {
		team, err := ds.NewTeam(t.Context(), &fleet.Team{
			Name: t.Name(),
		})
		require.NoError(t, err)
		runTest(t, &team.ID)
	})
}

func testCleanupStaleNanoRefetchCommands(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Create a host and enroll it in nano MDM.
	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:        "test-cleanup-host",
		OsqueryHostID:   new("cleanup-osquery-id"),
		NodeKey:         new("cleanup-node-key"),
		UUID:            "cleanup-test-uuid",
		Platform:        "ios",
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, host, false)

	enrollmentID := host.UUID

	// Helper to insert a nano command with a specific created_at.
	insertNanoCmd := func(cmdUUID, reqType string, createdAt time.Time) {
		_, err := ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO nano_commands (command_uuid, request_type, command, created_at) VALUES (?, ?, '<?xml', ?)`,
			cmdUUID, reqType, createdAt)
		require.NoError(t, err)
	}

	// Helper to insert a nano_enrollment_queue entry.
	insertNEQ := func(id, cmdUUID string, createdAt time.Time) {
		_, err := ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO nano_enrollment_queue (id, command_uuid, active, priority, created_at) VALUES (?, ?, 0, 0, ?)`,
			id, cmdUUID, createdAt)
		require.NoError(t, err)
	}

	// Helper to insert a nano_command_results entry.
	insertNCR := func(id, cmdUUID, status string, updatedAt time.Time) {
		_, err := ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO nano_command_results (id, command_uuid, status, result, updated_at) VALUES (?, ?, ?, '<?xml', ?)`,
			id, cmdUUID, status, updatedAt)
		require.NoError(t, err)
	}

	now := time.Now()
	oldTime := now.Add(-31 * 24 * time.Hour)   // 31 days ago
	recentTime := now.Add(-1 * 24 * time.Hour) // 1 day ago

	// Create old REFETCH-APPS- command (should be cleaned up).
	cmdUUID := "REFETCH-APPS-old-acknowledged"
	insertNanoCmd(cmdUUID, "InstalledApplicationList", oldTime)
	insertNEQ(enrollmentID, cmdUUID, oldTime)
	insertNCR(enrollmentID, cmdUUID, "Acknowledged", oldTime)

	// Create an old REFETCH-APPS- command that has Error status (should also be cleaned up).
	insertNanoCmd("REFETCH-APPS-old-error", "InstalledApplicationList", oldTime)
	insertNEQ(enrollmentID, "REFETCH-APPS-old-error", oldTime)
	insertNCR(enrollmentID, "REFETCH-APPS-old-error", "Error", oldTime)

	// Create an old REFETCH-APPS- command with no result (should NOT be cleaned up).
	insertNanoCmd("REFETCH-APPS-old-noresult", "InstalledApplicationList", oldTime)
	insertNEQ(enrollmentID, "REFETCH-APPS-old-noresult", oldTime)

	// Create a recent REFETCH-APPS- command (should NOT be cleaned up).
	insertNanoCmd("REFETCH-APPS-recent", "InstalledApplicationList", recentTime)
	insertNEQ(enrollmentID, "REFETCH-APPS-recent", recentTime)
	insertNCR(enrollmentID, "REFETCH-APPS-recent", "Acknowledged", recentTime)

	// Create old REFETCH-DEVICE- commands (different prefix, should NOT be affected by APPS cleanup).
	insertNanoCmd("REFETCH-DEVICE-old-0", "DeviceInformation", oldTime)
	insertNEQ(enrollmentID, "REFETCH-DEVICE-old-0", oldTime)
	insertNCR(enrollmentID, "REFETCH-DEVICE-old-0", "Acknowledged", oldTime)

	// The "current" command that triggered the cleanup.
	currentCmdUUID := "REFETCH-APPS-current"
	insertNanoCmd(currentCmdUUID, "InstalledApplicationList", now)
	insertNEQ(enrollmentID, currentCmdUUID, now)
	insertNCR(enrollmentID, currentCmdUUID, "Acknowledged", now)

	// Run cleanup for REFETCH-APPS- prefix, scoped to this enrollment.
	err = ds.CleanupStaleNanoRefetchCommands(ctx, enrollmentID, fleet.RefetchAppsCommandUUIDPrefix, currentCmdUUID, 30*24*time.Hour)
	require.NoError(t, err)

	// Verify: old acknowledged/errored REFETCH-APPS- entries should be deleted from neq and ncr.
	var neqCount int
	err = sqlx.GetContext(ctx, ds.reader(ctx), &neqCount,
		`SELECT COUNT(*) FROM nano_enrollment_queue WHERE command_uuid LIKE 'REFETCH-APPS-old-%'`)
	require.NoError(t, err)
	// Only the one with no result should remain.
	assert.Equal(t, 1, neqCount, "only the no-result entry should remain in neq")

	var ncrCount int
	err = sqlx.GetContext(ctx, ds.reader(ctx), &ncrCount,
		`SELECT COUNT(*) FROM nano_command_results WHERE command_uuid LIKE 'REFETCH-APPS-old-%'`)
	require.NoError(t, err)
	assert.Equal(t, 0, ncrCount, "all old acknowledged/errored ncr entries should be deleted")

	// Verify: recent command should still exist.
	err = sqlx.GetContext(ctx, ds.reader(ctx), &neqCount,
		`SELECT COUNT(*) FROM nano_enrollment_queue WHERE command_uuid = 'REFETCH-APPS-recent'`)
	require.NoError(t, err)
	assert.Equal(t, 1, neqCount, "recent command should not be deleted")

	// Verify: current command should still exist.
	err = sqlx.GetContext(ctx, ds.reader(ctx), &neqCount,
		`SELECT COUNT(*) FROM nano_enrollment_queue WHERE command_uuid = ?`, currentCmdUUID)
	require.NoError(t, err)
	assert.Equal(t, 1, neqCount, "current command should not be deleted")

	// Verify: REFETCH-DEVICE- command should not be affected.
	err = sqlx.GetContext(ctx, ds.reader(ctx), &neqCount,
		`SELECT COUNT(*) FROM nano_enrollment_queue WHERE command_uuid = 'REFETCH-DEVICE-old-0'`)
	require.NoError(t, err)
	assert.Equal(t, 1, neqCount, "different prefix should not be affected")

	// An old command answered just now: the queue slip is old but the result is fresh, so it is kept.
	insertNanoCmd("REFETCH-APPS-old-late", "InstalledApplicationList", oldTime)
	insertNEQ(enrollmentID, "REFETCH-APPS-old-late", oldTime)
	insertNCR(enrollmentID, "REFETCH-APPS-old-late", "Acknowledged", now)
	err = ds.CleanupStaleNanoRefetchCommands(ctx, enrollmentID, fleet.RefetchAppsCommandUUIDPrefix, currentCmdUUID, 30*24*time.Hour)
	require.NoError(t, err)
	err = sqlx.GetContext(ctx, ds.reader(ctx), &ncrCount,
		`SELECT COUNT(*) FROM nano_command_results WHERE command_uuid = 'REFETCH-APPS-old-late'`)
	require.NoError(t, err)
	assert.Equal(t, 1, ncrCount, "a fresh result on an old command is kept")

	// A shorter window reaches the day-old command too, but still not the fresh late answer.
	err = ds.CleanupStaleNanoRefetchCommands(ctx, enrollmentID, fleet.RefetchAppsCommandUUIDPrefix, currentCmdUUID, 12*time.Hour)
	require.NoError(t, err)
	err = sqlx.GetContext(ctx, ds.reader(ctx), &neqCount,
		`SELECT COUNT(*) FROM nano_enrollment_queue WHERE command_uuid = 'REFETCH-APPS-recent'`)
	require.NoError(t, err)
	assert.Equal(t, 0, neqCount, "the window is the configured one, not a fixed 30 days")
	err = sqlx.GetContext(ctx, ds.reader(ctx), &neqCount,
		`SELECT COUNT(*) FROM nano_enrollment_queue WHERE command_uuid = 'REFETCH-APPS-old-late'`)
	require.NoError(t, err)
	assert.Equal(t, 1, neqCount, "a fresh result on an old command is kept")
}

func testGetABMTokenByUniqueToken(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Insert an ABM token.
	encTok := uuid.NewString()
	inserted, err := ds.InsertABMToken(ctx, &fleet.ABMToken{
		OrganizationName: "unique-token-org",
		EncryptedToken:   []byte(encTok),
		RenewAt:          time.Now().Add(365 * 24 * time.Hour),
	})
	require.NoError(t, err)
	require.NotZero(t, inserted.ID)

	// Fetch the enrollment_url_token that was generated during insert.
	var urlToken string
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &urlToken, `SELECT enrollment_url_token FROM abm_tokens WHERE id = ?`, inserted.ID)
	})
	require.NotEmpty(t, urlToken)

	// Fetch by the unique token – should succeed and return the correct token.
	tok, err := ds.GetABMTokenByUniqueToken(ctx, urlToken)
	require.NoError(t, err)
	require.NotNil(t, tok)
	require.Equal(t, inserted.ID, tok.ID)
	require.Equal(t, "unique-token-org", tok.OrganizationName)

	// Fetch with a non-existent unique token – should return a not-found error.
	_, err = ds.GetABMTokenByUniqueToken(ctx, "no-such-token")
	require.Error(t, err)
	require.True(t, fleet.IsNotFound(err))
}

func testInsertADUEEnrollmentChallenge(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	abmTok, err := ds.InsertABMToken(ctx, &fleet.ABMToken{
		OrganizationName: "adue-org",
		EncryptedToken:   []byte(uuid.NewString()),
		RenewAt:          time.Now().Add(365 * 24 * time.Hour),
	})
	require.NoError(t, err)

	idpUUID := uuid.NewString()
	err = ds.InsertMDMIdPAccount(ctx, &fleet.MDMIdPAccount{
		UUID:     idpUUID,
		Username: "adue-user",
		Fullname: "ADUE User",
		Email:    "adue-user@example.com",
	})
	require.NoError(t, err)

	challenge, err := ds.InsertADUEEnrollmentChallenge(ctx, &abmTok.ID, idpUUID, time.Hour)
	require.NoError(t, err)
	require.NotEmpty(t, challenge)

	var row struct {
		ABMTokenID   *uint     `db:"abm_token_id"`
		IDPAccountID string    `db:"idp_account_uuid"`
		ExpiresAt    time.Time `db:"expires_at"`
	}
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &row, `
			SELECT abm_token_id, idp_account_uuid, expires_at
			FROM mdm_adue_enrollment_challenges
			WHERE challenge_hash = ?
		`, fleetcrypto.HashToken(challenge))
	})
	require.Equal(t, &abmTok.ID, row.ABMTokenID)
	require.Equal(t, idpUUID, row.IDPAccountID)
	require.True(t, row.ExpiresAt.After(time.Now()))

	// Fails with empty expiration duration
	_, err = ds.InsertADUEEnrollmentChallenge(ctx, &abmTok.ID, idpUUID, 0)
	require.Error(t, err)

	// Fails with invalid abm token
	invalidABMTokenID := uint(9999)
	_, err = ds.InsertADUEEnrollmentChallenge(ctx, &invalidABMTokenID, idpUUID, time.Hour)
	require.Error(t, err)

	// Fails with empty/invalid idpUUID
	_, err = ds.InsertADUEEnrollmentChallenge(ctx, &abmTok.ID, "", time.Hour)
	require.Error(t, err)
	_, err = ds.InsertADUEEnrollmentChallenge(ctx, &abmTok.ID, "invalid-uuid", time.Hour)
	require.Error(t, err)

	// Succeeds with nil abmTokenID
	_, err = ds.InsertADUEEnrollmentChallenge(ctx, nil, idpUUID, time.Hour)
	require.NoError(t, err)
}

func testConsumeADUEEnrollmentChallenge(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Shared prerequisites.
	abmTok, err := ds.InsertABMToken(ctx, &fleet.ABMToken{
		OrganizationName: "adue-consume-org",
		EncryptedToken:   []byte(uuid.NewString()),
		RenewAt:          time.Now().Add(365 * 24 * time.Hour),
	})
	require.NoError(t, err)

	idpUUID := uuid.NewString()
	err = ds.InsertMDMIdPAccount(ctx, &fleet.MDMIdPAccount{
		UUID:     idpUUID,
		Username: "adue-consume-user",
		Fullname: "ADUE Consume User",
		Email:    "adue-consume-user@example.com",
	})
	require.NoError(t, err)

	// insertExpiredChallenge bypasses InsertADUEEnrollmentChallenge's positive-duration guard
	// to create a challenge that is already past its expires_at.
	insertExpiredChallenge := func(t *testing.T) string {
		t.Helper()
		challenge := uuid.NewString()
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx,
				`INSERT INTO mdm_adue_enrollment_challenges (challenge_hash, abm_token_id, idp_account_uuid, expires_at) VALUES (?, ?, ?, ?)`,
				fleetcrypto.HashToken(challenge), abmTok.ID, idpUUID, time.Now().Add(-time.Hour))
			return err
		})
		return challenge
	}

	t.Run("happy path: marks used_at and returns challenge", func(t *testing.T) {
		challenge, err := ds.InsertADUEEnrollmentChallenge(ctx, &abmTok.ID, idpUUID, time.Hour)
		require.NoError(t, err)

		before, err := ds.GetADUEEnrollmentChallenge(ctx, challenge)
		require.NoError(t, err)
		require.Nil(t, before.UsedAt)

		got, err := ds.ConsumeADUEEnrollmentChallenge(ctx, challenge)
		require.NoError(t, err)
		require.NotNil(t, got)
		require.Equal(t, before.ID, got.ID)

		after, err := ds.GetADUEEnrollmentChallenge(ctx, challenge)
		require.NoError(t, err)
		require.NotNil(t, after.UsedAt)
	})

	t.Run("already used: returns BadRequestError", func(t *testing.T) {
		challenge, err := ds.InsertADUEEnrollmentChallenge(ctx, &abmTok.ID, idpUUID, time.Hour)
		require.NoError(t, err)

		// First consume succeeds.
		_, err = ds.ConsumeADUEEnrollmentChallenge(ctx, challenge)
		require.NoError(t, err)

		// Second consume must fail because used_at is now set.
		_, err = ds.ConsumeADUEEnrollmentChallenge(ctx, challenge)
		require.Error(t, err)
		var badReqErr *fleet.BadRequestError
		require.ErrorAs(t, err, &badReqErr)
		require.Contains(t, badReqErr.Message, "can only be used once")
	})

	t.Run("expired: returns BadRequestError", func(t *testing.T) {
		challenge := insertExpiredChallenge(t)

		_, err := ds.ConsumeADUEEnrollmentChallenge(ctx, challenge)
		require.Error(t, err)
		var badReqErr *fleet.BadRequestError
		require.ErrorAs(t, err, &badReqErr)
		require.Contains(t, badReqErr.Message, "has expired")
	})

	t.Run("unknown challenge: returns not-found error", func(t *testing.T) {
		_, err := ds.ConsumeADUEEnrollmentChallenge(ctx, "no-such-challenge-string")
		require.Error(t, err)
		require.True(t, fleet.IsNotFound(err))
	})
}

func testCleanupExpiredADUEEnrollmentChallenges(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	abmTok, err := ds.InsertABMToken(ctx, &fleet.ABMToken{
		OrganizationName: "adue-cleanup-org",
		EncryptedToken:   []byte(uuid.NewString()),
		RenewAt:          time.Now().Add(365 * 24 * time.Hour),
	})
	require.NoError(t, err)

	idpUUID := uuid.NewString()
	err = ds.InsertMDMIdPAccount(ctx, &fleet.MDMIdPAccount{
		UUID:     idpUUID,
		Username: "adue-cleanup-user",
		Fullname: "ADUE Cleanup User",
		Email:    "adue-cleanup-user@example.com",
	})
	require.NoError(t, err)

	now := time.Now()
	pastUsedAt := now.Add(-26 * time.Hour)

	insertChallenge := func(t *testing.T, challenge string, expiresAt time.Time, usedAt *time.Time) {
		t.Helper()
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			if usedAt != nil {
				_, err := q.ExecContext(ctx,
					`INSERT INTO mdm_adue_enrollment_challenges (challenge_hash, abm_token_id, idp_account_uuid, expires_at, used_at) VALUES (?, ?, ?, ?, ?)`,
					fleetcrypto.HashToken(challenge), abmTok.ID, idpUUID, expiresAt, usedAt)
				return err
			}
			_, err := q.ExecContext(ctx,
				`INSERT INTO mdm_adue_enrollment_challenges (challenge_hash, abm_token_id, idp_account_uuid, expires_at) VALUES (?, ?, ?, ?)`,
				fleetcrypto.HashToken(challenge), abmTok.ID, idpUUID, expiresAt)
			return err
		})
	}

	countChallenge := func(t *testing.T, challenge string) int {
		t.Helper()
		var count int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &count,
				`SELECT COUNT(*) FROM mdm_adue_enrollment_challenges WHERE challenge_hash = ?`, fleetcrypto.HashToken(challenge))
		})
		return count
	}

	// Non-expired, no used_at — must NOT be deleted.
	insertChallenge(t, "non-expired-no-used", now.Add(2*time.Hour), nil)

	// Non-expired, has used_at — must NOT be deleted.
	insertChallenge(t, "non-expired-with-used", now.Add(2*time.Hour), &pastUsedAt)

	// Expired more than 24 hours ago, no used_at — must be deleted.
	insertChallenge(t, "expired-no-used", now.Add(-25*time.Hour), nil)

	// Expired more than 24 hours ago, has used_at — must be deleted.
	insertChallenge(t, "expired-with-used", now.Add(-25*time.Hour), &pastUsedAt)

	require.NoError(t, ds.CleanupExpiredADUEEnrollmentChallenges(ctx))

	assert.Equal(t, 1, countChallenge(t, "non-expired-no-used"), "non-expired challenge without used_at should not be deleted")
	assert.Equal(t, 1, countChallenge(t, "non-expired-with-used"), "non-expired challenge with used_at should not be deleted")
	assert.Equal(t, 0, countChallenge(t, "expired-no-used"), "challenge expired >24h ago without used_at should be deleted")
	assert.Equal(t, 0, countChallenge(t, "expired-with-used"), "challenge expired >24h ago with used_at should be deleted")
}

func testGetABMOrganizationNamesAssociatedByDefaultTeams(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	newTeam := func(name string) uint {
		t.Helper()
		tm, err := ds.NewTeam(ctx, &fleet.Team{Name: name})
		require.NoError(t, err)
		return tm.ID
	}
	insertToken := func(org string, teamSetter func(*fleet.ABMToken)) {
		t.Helper()
		tok := &fleet.ABMToken{
			OrganizationName: org,
			EncryptedToken:   []byte(uuid.NewString()),
			RenewAt:          time.Now().Add(365 * 24 * time.Hour),
		}
		if teamSetter != nil {
			teamSetter(tok)
		}
		_, err := ds.InsertABMToken(ctx, tok)
		require.NoError(t, err)
	}
	assertOrgNames := func(teamID *uint, want []string) {
		t.Helper()
		got, err := ds.GetABMTokenOrgNamesAssociatedByDefaultTeams(ctx, teamID)
		require.NoError(t, err)
		sort.Strings(got)
		require.Equal(t, want, got)
	}

	tm1 := newTeam("abm-default-team-1")
	tm2 := newTeam("abm-default-team-2")
	tm3 := newTeam("abm-default-team-3")

	insertToken("org-macos", func(tok *fleet.ABMToken) { tok.MacOSDefaultTeamID = &tm1 })
	insertToken("org-ios", func(tok *fleet.ABMToken) { tok.IOSDefaultTeamID = &tm1 })
	insertToken("org-ipados", func(tok *fleet.ABMToken) { tok.IPadOSDefaultTeamID = &tm2 })
	insertToken("org-byod", func(tok *fleet.ABMToken) { tok.BYODDefaultTeamID = &tm1 })
	insertToken("org-unassigned", nil)

	assertOrgNames(&tm1, []string{"org-byod", "org-ios", "org-macos"})
	assertOrgNames(&tm2, []string{"org-ipados"})
	assertOrgNames(&tm3, nil)

	_, err := ds.GetABMTokenOrgNamesAssociatedByDefaultTeams(ctx, nil)
	require.Error(t, err)
}

func testMDMAppleCustomActivations(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	declRaw := []byte(`{"Type":"com.apple.configuration.passcode.settings","Identifier":"com.fleet.act-test","Payload":{"Echo":"foo"}}`)
	actRaw := []byte(`{"Type":"com.apple.activation.simple","Identifier":"com.fleet.act-test.custom","Payload":{"StandardConfigurations":["com.fleet.act-test"],"Predicate":"@status(os.version.major) >= 15"}}`)

	newDecl := func(activation *fleet.MDMAppleCustomActivation) *fleet.MDMAppleDeclaration {
		return &fleet.MDMAppleDeclaration{
			Identifier: "com.fleet.act-test",
			Name:       "act-test",
			RawJSON:    declRaw,
			Activation: activation,
		}
	}

	// A declaration uploaded with an activation stores it, linked by UUID.
	decl, err := ds.NewMDMAppleDeclaration(ctx, newDecl(&fleet.MDMAppleCustomActivation{
		Identifier:              "com.fleet.act-test.custom",
		RawJSON:                 actRaw,
		ConfigurationIdentifier: "com.fleet.act-test",
	}), nil)
	require.NoError(t, err)

	var stored struct {
		ActivationUUID          string `db:"activation_uuid"`
		Identifier              string `db:"identifier"`
		RawJSON                 []byte `db:"raw_json"`
		DeclarationUUID         string `db:"declaration_uuid"`
		ConfigurationIdentifier string `db:"configuration_identifier"`
	}
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &stored,
		`SELECT activation_uuid, identifier, raw_json, declaration_uuid, configuration_identifier
		 FROM mdm_apple_ddm_activations WHERE declaration_uuid = ?`, decl.DeclarationUUID))
	require.Equal(t, "com.fleet.act-test.custom", stored.Identifier)
	require.JSONEq(t, string(actRaw), string(stored.RawJSON))
	require.Equal(t, decl.DeclarationUUID, stored.DeclarationUUID)
	require.Equal(t, "com.fleet.act-test", stored.ConfigurationIdentifier)
	require.NotEmpty(t, stored.ActivationUUID)

	// It comes back on the list endpoint, base64 is applied at the JSON layer.
	profs, _, err := ds.ListMDMConfigProfiles(ctx, nil, fleet.MDMConfigProfileLabelFilter{}, fleet.ListOptions{})
	require.NoError(t, err)
	var found bool
	for _, p := range profs {
		if p.ProfileUUID == decl.DeclarationUUID {
			found = true
			require.JSONEq(t, string(actRaw), string(p.Activation))
		}
	}
	require.True(t, found, "declaration missing from list")

	// Editing the activation keeps the same row rather than creating a second.
	editedAct := []byte(`{"Type":"com.apple.activation.simple","Identifier":"com.fleet.act-test.custom","Payload":{"StandardConfigurations":["com.fleet.act-test"],"Predicate":"@status(os.version.major) >= 26"}}`)
	_, err = ds.SetOrUpdateMDMAppleDeclaration(ctx, newDecl(&fleet.MDMAppleCustomActivation{
		Identifier:              "com.fleet.act-test.custom",
		RawJSON:                 editedAct,
		ConfigurationIdentifier: "com.fleet.act-test",
	}), nil, fleet.MDMAppleActivationApply)
	require.NoError(t, err)

	var count int
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &count,
		`SELECT COUNT(*) FROM mdm_apple_ddm_activations WHERE declaration_uuid = ?`, decl.DeclarationUUID))
	require.Equal(t, 1, count)

	var rawAfterEdit []byte
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &rawAfterEdit,
		`SELECT raw_json FROM mdm_apple_ddm_activations WHERE declaration_uuid = ?`, decl.DeclarationUUID))
	require.JSONEq(t, string(editedAct), string(rawAfterEdit))

	// The single-profile read returns it too.
	fetched, err := ds.GetMDMAppleDeclaration(ctx, decl.DeclarationUUID)
	require.NoError(t, err)
	require.NotNil(t, fetched.Activation)
	require.JSONEq(t, string(editedAct), string(fetched.Activation.RawJSON))
	require.Equal(t, "com.fleet.act-test.custom", fetched.Activation.Identifier)

	// Fleet variables in the activation are associated with it, not with the
	// declaration, and satisfy the exactly-one-owner check constraint.
	varAct := []byte(`{"Type":"com.apple.activation.simple","Identifier":"com.fleet.act-test.custom","Payload":{"StandardConfigurations":["com.fleet.act-test"],"Predicate":"$FLEET_VAR_HOST_UUID"}}`)
	_, err = ds.SetOrUpdateMDMAppleDeclaration(ctx, newDecl(&fleet.MDMAppleCustomActivation{
		Identifier:              "com.fleet.act-test.custom",
		RawJSON:                 varAct,
		ConfigurationIdentifier: "com.fleet.act-test",
		FleetVariables:          []fleet.FleetVarName{fleet.FleetVarHostUUID},
	}), nil, fleet.MDMAppleActivationApply)
	require.NoError(t, err)

	var activationUUID string
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &activationUUID,
		`SELECT activation_uuid FROM mdm_apple_ddm_activations WHERE declaration_uuid = ?`, decl.DeclarationUUID))

	var varCount int
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &varCount,
		`SELECT COUNT(*) FROM mdm_configuration_profile_variables WHERE apple_ddm_activation_uuid = ?`, activationUUID))
	require.Equal(t, 1, varCount)

	// An identifier already used by another declaration's activation is
	// rejected rather than silently overwriting that declaration's row.
	_, err = ds.NewMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "com.fleet.act-test.other",
		Name:       "act-test-other",
		RawJSON:    []byte(`{"Type":"com.apple.configuration.passcode.settings","Identifier":"com.fleet.act-test.other","Payload":{"Echo":"bar"}}`),
	}, nil)
	require.NoError(t, err)

	_, err = ds.SetOrUpdateMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "com.fleet.act-test.other",
		Name:       "act-test-other",
		RawJSON:    []byte(`{"Type":"com.apple.configuration.passcode.settings","Identifier":"com.fleet.act-test.other","Payload":{"Echo":"bar"}}`),
		Activation: &fleet.MDMAppleCustomActivation{
			// same identifier as the first declaration's activation
			Identifier:              "com.fleet.act-test.custom",
			RawJSON:                 actRaw,
			ConfigurationIdentifier: "com.fleet.act-test.other",
		},
	}, nil, fleet.MDMAppleActivationApply)
	require.Error(t, err)
	// A conflict rather than an exists error, so callers don't report it as a
	// clash on the configuration profile's identifier.
	var conflictErr *fleet.ConflictError
	require.ErrorAs(t, err, &conflictErr, "expected a conflict error, got %v", err)
	require.ErrorContains(t, err, "An activation with this identifier already exists.")

	// the first declaration's activation is untouched
	var stillOwned string
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &stillOwned,
		`SELECT declaration_uuid FROM mdm_apple_ddm_activations WHERE identifier = 'com.fleet.act-test.custom'`))
	require.Equal(t, decl.DeclarationUUID, stillOwned)

	// Deleting a declaration through the datastore removes its activation.
	// The migration test proves the FK cascade with raw SQL; this proves the
	// path the delete endpoint actually takes.
	otherActDecl, err := ds.SetOrUpdateMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "com.fleet.act-test.other",
		Name:       "act-test-other",
		RawJSON:    []byte(`{"Type":"com.apple.configuration.passcode.settings","Identifier":"com.fleet.act-test.other","Payload":{"Echo":"bar"}}`),
		Activation: &fleet.MDMAppleCustomActivation{
			Identifier:              "com.fleet.act-test.other.custom",
			RawJSON:                 []byte(`{"Type":"com.apple.activation.simple","Identifier":"com.fleet.act-test.other.custom","Payload":{"StandardConfigurations":["com.fleet.act-test.other"]}}`),
			ConfigurationIdentifier: "com.fleet.act-test.other",
		},
	}, nil, fleet.MDMAppleActivationApply)
	require.NoError(t, err)

	require.NoError(t, ds.DeleteMDMAppleDeclaration(ctx, otherActDecl.DeclarationUUID))

	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &count,
		`SELECT COUNT(*) FROM mdm_apple_ddm_activations WHERE declaration_uuid = ?`, otherActDecl.DeclarationUUID))
	require.Zero(t, count, "deleting a declaration must remove its activation")

	// A write that carries the activation forward without restating its
	// variables must not drop the associations. This is the shape a
	// labels-only edit produces, since the service reuses the activation
	// returned by GetMDMAppleDeclaration, which doesn't load them.
	carried, err := ds.GetMDMAppleDeclaration(ctx, decl.DeclarationUUID)
	require.NoError(t, err)
	require.NotNil(t, carried.Activation)
	require.Empty(t, carried.Activation.FleetVariables, "loaded activation carries no variables")

	carriedAct := *carried.Activation
	carriedAct.FleetVariables = []fleet.FleetVarName{fleet.FleetVarHostUUID}
	_, err = ds.SetOrUpdateMDMAppleDeclaration(ctx, newDecl(&carriedAct), nil, fleet.MDMAppleActivationApply)
	require.NoError(t, err)

	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &varCount,
		`SELECT COUNT(*) FROM mdm_configuration_profile_variables WHERE apple_ddm_activation_uuid = ?`, activationUUID))
	require.Equal(t, 1, varCount)

	// Re-uploading the declaration without an activation removes it, and the
	// FK cascade takes the variable association with it.
	_, err = ds.SetOrUpdateMDMAppleDeclaration(ctx, newDecl(nil), nil, fleet.MDMAppleActivationApply)
	require.NoError(t, err)

	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &count,
		`SELECT COUNT(*) FROM mdm_apple_ddm_activations WHERE declaration_uuid = ?`, decl.DeclarationUUID))
	require.Zero(t, count)

	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &varCount,
		`SELECT COUNT(*) FROM mdm_configuration_profile_variables WHERE apple_ddm_activation_uuid = ?`, activationUUID))
	require.Zero(t, varCount)
}

func testMDMAppleActivationKeepLeavesItUntouched(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	declRaw := []byte(`{"Type":"com.apple.configuration.passcode.settings","Identifier":"com.fleet.leave-test","Payload":{"Echo":"foo"}}`)
	actRaw := []byte(`{"Type":"com.apple.activation.simple","Identifier":"com.fleet.leave-test.custom","Payload":{"StandardConfigurations":["com.fleet.leave-test"],"Predicate":"$FLEET_VAR_HOST_HARDWARE_SERIAL == 'x'"}}`)

	decl, err := ds.NewMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "com.fleet.leave-test",
		Name:       "leave-test",
		RawJSON:    declRaw,
		Activation: &fleet.MDMAppleCustomActivation{
			Identifier:              "com.fleet.leave-test.custom",
			RawJSON:                 actRaw,
			ConfigurationIdentifier: "com.fleet.leave-test",
			FleetVariables:          []fleet.FleetVarName{fleet.FleetVarHostHardwareSerial},
		},
	}, nil)
	require.NoError(t, err)

	var before struct {
		ActivationUUID string    `db:"activation_uuid"`
		UploadedAt     time.Time `db:"uploaded_at"`
	}
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &before,
		`SELECT activation_uuid, uploaded_at FROM mdm_apple_ddm_activations WHERE declaration_uuid = ?`, decl.DeclarationUUID))

	countVars := func() (n int) {
		require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &n,
			`SELECT COUNT(*) FROM mdm_configuration_profile_variables WHERE apple_ddm_activation_uuid = ?`, before.ActivationUUID))
		return n
	}
	require.Equal(t, 1, countVars(), "the activation's variable association should exist")

	// A write that leaves the activation alone must not touch the row or its
	// variable associations, even though the declaration itself is rewritten and
	// the incoming struct carries no activation at all.
	_, err = ds.SetOrUpdateMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "com.fleet.leave-test",
		Name:       "leave-test",
		RawJSON:    []byte(`{"Type":"com.apple.configuration.passcode.settings","Identifier":"com.fleet.leave-test","Payload":{"Echo":"bar"}}`),
	}, nil, fleet.MDMAppleActivationKeep)
	require.NoError(t, err)

	var after struct {
		ActivationUUID string    `db:"activation_uuid"`
		UploadedAt     time.Time `db:"uploaded_at"`
		RawJSON        []byte    `db:"raw_json"`
	}
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &after,
		`SELECT activation_uuid, uploaded_at, raw_json FROM mdm_apple_ddm_activations WHERE declaration_uuid = ?`, decl.DeclarationUUID))
	require.Equal(t, before.ActivationUUID, after.ActivationUUID)
	require.True(t, before.UploadedAt.Equal(after.UploadedAt), "uploaded_at must not move")
	require.JSONEq(t, string(actRaw), string(after.RawJSON))
	require.Equal(t, 1, countVars(), "variable associations must survive")

	// Apply with a nil activation is how removal is expressed.
	_, err = ds.SetOrUpdateMDMAppleDeclaration(ctx, &fleet.MDMAppleDeclaration{
		Identifier: "com.fleet.leave-test",
		Name:       "leave-test",
		RawJSON:    declRaw,
	}, nil, fleet.MDMAppleActivationApply)
	require.NoError(t, err)

	var remaining int
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &remaining,
		`SELECT COUNT(*) FROM mdm_apple_ddm_activations WHERE declaration_uuid = ?`, decl.DeclarationUUID))
	require.Zero(t, remaining)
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
			AppleSoftwareUpdateHost: fleet.AppleSoftwareUpdateHost{HostUUID: hIOSNoTeam.UUID, TargetOSVersion: "18.1", TargetDeadline: &deadline},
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
			AppleSoftwareUpdateHost: fleet.AppleSoftwareUpdateHost{
				HostUUID: hMacTeam.UUID, TargetOSVersion: "15.1", TargetDeadline: &deadline, ResolvedAt: &resolvedAt,
			},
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

func testMDMAppleBatchCustomActivations(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	declRaw := []byte(`{"Type":"com.apple.configuration.passcode.settings","Identifier":"com.fleet.batch.cfg","Payload":{"Echo":"foo"}}`)
	actRaw := []byte(`{"Type":"com.apple.activation.simple","Identifier":"com.fleet.batch.act","Payload":{"StandardConfigurations":["com.fleet.batch.cfg"],"Predicate":"TRUEPREDICATE"}}`)

	decl := func(activation *fleet.MDMAppleCustomActivation) *fleet.MDMAppleDeclaration {
		return &fleet.MDMAppleDeclaration{
			Identifier: "com.fleet.batch.cfg",
			Name:       "batch-cfg",
			RawJSON:    declRaw,
			Activation: activation,
		}
	}
	withActivation := func(raw []byte) *fleet.MDMAppleCustomActivation {
		return &fleet.MDMAppleCustomActivation{
			Identifier:              "com.fleet.batch.act",
			RawJSON:                 raw,
			ConfigurationIdentifier: "com.fleet.batch.cfg",
		}
	}

	countActivations := func() int {
		var n int
		require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &n, `SELECT COUNT(*) FROM mdm_apple_ddm_activations`))
		return n
	}

	updates, err := ds.BatchSetMDMProfiles(ctx, nil, nil, nil,
		[]*fleet.MDMAppleDeclaration{decl(withActivation(actRaw))}, nil, nil)
	require.NoError(t, err)
	require.True(t, updates.AppleDeclaration)
	require.Equal(t, 1, countActivations())

	var stored []byte
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &stored,
		`SELECT raw_json FROM mdm_apple_ddm_activations WHERE identifier = 'com.fleet.batch.act'`))
	require.JSONEq(t, string(actRaw), string(stored))

	// Changing only the activation must report an update, or the batch path
	// won't emit an edited-declaration activity.
	editedAct := []byte(`{"Type":"com.apple.activation.simple","Identifier":"com.fleet.batch.act","Payload":{"StandardConfigurations":["com.fleet.batch.cfg"],"Predicate":"FALSEPREDICATE"}}`)
	updates, err = ds.BatchSetMDMProfiles(ctx, nil, nil, nil,
		[]*fleet.MDMAppleDeclaration{decl(withActivation(editedAct))}, nil, nil)
	require.NoError(t, err)
	require.True(t, updates.AppleDeclaration, "an activation-only change must count as an update")

	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &stored,
		`SELECT raw_json FROM mdm_apple_ddm_activations WHERE identifier = 'com.fleet.batch.act'`))
	require.JSONEq(t, string(editedAct), string(stored))
	require.Equal(t, 1, countActivations(), "editing must reuse the row, not add one")

	// Re-applying identical content must report no change, or every gitops run
	// would emit an edited-declaration activity.
	updates, err = ds.BatchSetMDMProfiles(ctx, nil, nil, nil,
		[]*fleet.MDMAppleDeclaration{decl(withActivation(editedAct))}, nil, nil)
	require.NoError(t, err)
	require.False(t, updates.AppleDeclaration, "an unchanged re-apply must not count as an update")

	// Dropping the activation key from GitOps YAML removes the stored one.
	updates, err = ds.BatchSetMDMProfiles(ctx, nil, nil, nil,
		[]*fleet.MDMAppleDeclaration{decl(nil)}, nil, nil)
	require.NoError(t, err)
	require.True(t, updates.AppleDeclaration)
	require.Zero(t, countActivations())

	// And removing the declaration entirely cascades.
	_, err = ds.BatchSetMDMProfiles(ctx, nil, nil, nil,
		[]*fleet.MDMAppleDeclaration{decl(withActivation(actRaw))}, nil, nil)
	require.NoError(t, err)
	require.Equal(t, 1, countActivations())

	_, err = ds.BatchSetMDMProfiles(ctx, nil, nil, nil, []*fleet.MDMAppleDeclaration{}, nil, nil)
	require.NoError(t, err)
	require.Zero(t, countActivations())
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
	requireConflict(ds.BatchSetMDMAppleProfiles(ctx, &tm.ID, []*fleet.MDMAppleConfigProfile{generateAppleCP("B", "B", tm.ID)}),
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
	require.NoError(t, ds.BatchSetMDMAppleProfiles(ctx, &tm.ID, nil))
	_, err = ds.GetMDMAppleConfigProfile(ctx, profB.ProfileUUID)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

// Matrix over the four enforce/escrow combinations: FileVault summary, OS
// settings aggregate, host-list filters (new and legacy params) and per-host
// derivation must agree.
func TestMDMAppleFileVaultSummaryPerPlatformSettings(t *testing.T) {
	ds := CreateMySQLDS(t)
	ctx := t.Context()

	setGlobalMacOSSettings := func(enforce, escrow bool) {
		ac, err := ds.AppConfig(ctx)
		require.NoError(t, err)
		ac.MDM.MacOSSettings.EnableDiskEncryption = optjson.SetBool(enforce)
		ac.MDM.MacOSSettings.EnableEscrowDiskEncryptionKey = optjson.SetBool(escrow)
		require.NoError(t, ds.SaveAppConfig(ctx, ac))
	}

	fvProfile, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP(fleetmdm.FleetFileVaultProfileName, mobileconfig.FleetFileVaultPayloadIdentifier, 0), nil)
	require.NoError(t, err)

	setProfile := func(h *fleet.Host, op fleet.MDMOperationType, status fleet.MDMDeliveryStatus) {
		upsertHostCPs([]*fleet.Host{h}, []*fleet.MDMAppleConfigProfile{fvProfile}, op, &status, ctx, ds, t)
	}
	// nil decryptable: key stored, not yet checked by the cron
	setKey := func(h *fleet.Host, decryptable *bool) {
		_, err := ds.SetOrUpdateHostDiskEncryptionKey(ctx, h, "key-"+h.UUID, "", nil)
		require.NoError(t, err)
		if decryptable != nil {
			require.NoError(t, ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{h.ID}, *decryptable, time.Now().Add(time.Minute)))
		}
	}
	setDisk := func(h *fleet.Host, encrypted bool) {
		require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, h.ID, encrypted, nil))
	}

	hosts := make([]*fleet.Host, 13)
	for i := range hosts {
		h := test.NewHost(t, ds, fmt.Sprintf("host-%d", i), "1.1.1.1", fmt.Sprintf("%d", i), fmt.Sprintf("%d", i), time.Now())
		nanoEnrollUserDeviceAndSetHostMDMData(t, ds, h)
		hosts[i] = h
	}

	// host states: profile × key (none / undecryptable / unknown / decryptable) × disk (unknown / unencrypted / encrypted)
	setProfile(hosts[0], fleet.MDMOperationTypeInstall, fleet.MDMDeliveryPending)
	setProfile(hosts[1], fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying) // no key, disk unknown
	setProfile(hosts[2], fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	setKey(hosts[2], nil) // key unknown, disk unknown
	setProfile(hosts[3], fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	setKey(hosts[3], new(true))
	setDisk(hosts[3], false)
	setProfile(hosts[4], fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerified)
	setKey(hosts[4], new(true))
	setDisk(hosts[4], true)
	setProfile(hosts[5], fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerified)
	setKey(hosts[5], new(false))
	setDisk(hosts[5], true)
	setProfile(hosts[6], fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerified) // no key
	setDisk(hosts[6], false)
	setProfile(hosts[7], fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerified)
	setKey(hosts[7], nil)
	setDisk(hosts[7], true)
	setProfile(hosts[8], fleet.MDMOperationTypeInstall, fleet.MDMDeliveryFailed)
	setProfile(hosts[9], fleet.MDMOperationTypeRemove, fleet.MDMDeliveryPending)
	setProfile(hosts[10], fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	setKey(hosts[10], new(true))
	setDisk(hosts[10], true)
	setProfile(hosts[11], fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerified)
	setKey(hosts[11], new(false)) // disk unknown
	// hosts[12] has no FileVault profile and is never counted

	ids := func(idx ...int) []uint {
		out := make([]uint, 0, len(idx))
		for _, i := range idx {
			out = append(out, hosts[i].ID)
		}
		return out
	}
	type expected map[fleet.DiskEncryptionStatus][]uint
	keyBased := expected{
		fleet.DiskEncryptionEnforcing:           ids(0),
		fleet.DiskEncryptionVerifying:           ids(2, 3, 7, 10),
		fleet.DiskEncryptionVerified:            ids(4),
		fleet.DiskEncryptionActionRequired:      ids(1, 5, 6, 11),
		fleet.DiskEncryptionFailed:              ids(8),
		fleet.DiskEncryptionRemovingEnforcement: ids(9),
	}
	diskBased := expected{
		fleet.DiskEncryptionEnforcing:           ids(0),
		fleet.DiskEncryptionVerifying:           ids(1, 2, 10, 11),
		fleet.DiskEncryptionVerified:            ids(4, 5, 7),
		fleet.DiskEncryptionActionRequired:      ids(3, 6),
		fleet.DiskEncryptionFailed:              ids(8),
		fleet.DiskEncryptionRemovingEnforcement: ids(9),
	}
	// with both settings off the fleet delivers no FileVault profile, so every
	// delivered one is awaiting removal whatever the key or disk say
	fileVaultOff := expected{
		fleet.DiskEncryptionEnforcing:           ids(0),
		fleet.DiskEncryptionVerifying:           ids(),
		fleet.DiskEncryptionVerified:            ids(),
		fleet.DiskEncryptionActionRequired:      ids(),
		fleet.DiskEncryptionFailed:              ids(8),
		fleet.DiskEncryptionRemovingEnforcement: ids(1, 2, 3, 4, 5, 6, 7, 9, 10, 11),
	}
	// OS settings aggregate: enforcing, action required and removing enforcement
	// all report as pending.
	osSettingsStatus := map[fleet.DiskEncryptionStatus]fleet.OSSettingsStatus{
		fleet.DiskEncryptionEnforcing:           fleet.OSSettingsPending,
		fleet.DiskEncryptionActionRequired:      fleet.OSSettingsPending,
		fleet.DiskEncryptionRemovingEnforcement: fleet.OSSettingsPending,
		fleet.DiskEncryptionVerifying:           fleet.OSSettingsVerifying,
		fleet.DiskEncryptionVerified:            fleet.OSSettingsVerified,
		fleet.DiskEncryptionFailed:              fleet.OSSettingsFailed,
	}

	adminFilter := fleet.TeamFilter{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}}
	listIDs := func(opt fleet.HostListOptions) []uint {
		got, err := ds.ListHosts(ctx, adminFilter, opt)
		require.NoError(t, err)
		out := make([]uint, 0, len(got))
		for _, h := range got {
			out = append(out, h.ID)
		}
		return out
	}

	checkMatrix := func(t *testing.T, teamID *uint, cfg fleet.DiskEncryptionConfig, exp expected) {
		count := func(s fleet.DiskEncryptionStatus) uint { return uint(len(exp[s])) }

		fvSummary, err := ds.GetMDMAppleFileVaultSummary(ctx, teamID)
		require.NoError(t, err)
		require.Equal(t, &fleet.MDMAppleFileVaultSummary{
			Verified:            count(fleet.DiskEncryptionVerified),
			Verifying:           count(fleet.DiskEncryptionVerifying),
			ActionRequired:      count(fleet.DiskEncryptionActionRequired),
			Enforcing:           count(fleet.DiskEncryptionEnforcing),
			Failed:              count(fleet.DiskEncryptionFailed),
			RemovingEnforcement: count(fleet.DiskEncryptionRemovingEnforcement),
		}, fvSummary)

		wantOSSettings := map[fleet.OSSettingsStatus][]uint{}
		for status, hostIDs := range exp {
			wantOSSettings[osSettingsStatus[status]] = append(wantOSSettings[osSettingsStatus[status]], hostIDs...)
		}
		profSummary, err := ds.GetMDMAppleProfilesSummary(ctx, teamID)
		require.NoError(t, err)
		require.Equal(t, &fleet.MDMProfilesSummary{
			Pending:   uint(len(wantOSSettings[fleet.OSSettingsPending])),
			Verifying: uint(len(wantOSSettings[fleet.OSSettingsVerifying])),
			Verified:  uint(len(wantOSSettings[fleet.OSSettingsVerified])),
			Failed:    uint(len(wantOSSettings[fleet.OSSettingsFailed])),
		}, profSummary)

		for status, hostIDs := range exp {
			require.ElementsMatch(t, hostIDs, listIDs(fleet.HostListOptions{OSSettingsDiskEncryptionFilter: status, TeamFilter: teamID}), "os_settings_disk_encryption=%s", status)
			require.ElementsMatch(t, hostIDs, listIDs(fleet.HostListOptions{MacOSSettingsDiskEncryptionFilter: status, TeamFilter: teamID}), "macos_settings.disk_encryption=%s", status)
		}
		for status, hostIDs := range wantOSSettings {
			require.ElementsMatch(t, hostIDs, listIDs(fleet.HostListOptions{OSSettingsFilter: status, TeamFilter: teamID}), "os_settings=%s", status)
			require.ElementsMatch(t, hostIDs, listIDs(fleet.HostListOptions{MacOSSettingsFilter: status, TeamFilter: teamID}), "macos_settings=%s", status)
		}

		for status, hostIDs := range exp {
			for _, id := range hostIDs {
				h, err := ds.Host(ctx, id)
				require.NoError(t, err)
				profs, err := ds.GetHostMDMAppleProfiles(ctx, h.UUID)
				require.NoError(t, err)
				h.MDM.PopulateOSSettingsAndMacOSSettings(profs, mobileconfig.FleetFileVaultPayloadIdentifier, cfg, h.DiskEncryptionEnabled)
				require.NotNil(t, h.MDM.MacOSSettings.DiskEncryption, "host %d", id)
				require.Equal(t, status, *h.MDM.MacOSSettings.DiskEncryption, "host %d", id)
			}
		}
	}

	for _, combo := range []struct {
		name            string
		enforce, escrow bool
		exp             expected
	}{
		{"enforce on, escrow on", true, true, keyBased},
		{"enforce off, escrow on", false, true, keyBased},
		{"enforce off, escrow off", false, false, fileVaultOff},
		{"enforce on, escrow off", true, false, diskBased},
	} {
		t.Run(combo.name, func(t *testing.T) {
			setGlobalMacOSSettings(combo.enforce, combo.escrow)
			checkMatrix(t, nil, fleet.DiskEncryptionConfig{MacOSEnabled: combo.enforce, MacOSEscrowEnabled: combo.escrow}, combo.exp)
		})
	}

	t.Run("fleet-level settings override the global ones", func(t *testing.T) {
		setGlobalMacOSSettings(true, true)
		team, err := ds.NewTeam(ctx, &fleet.Team{Name: "enforce-only", Config: fleet.TeamConfig{MDM: fleet.TeamMDM{MacOSSettings: fleet.MacOSSettings{
			EnableDiskEncryption:          optjson.SetBool(true),
			EnableEscrowDiskEncryptionKey: optjson.SetBool(false),
		}}}})
		require.NoError(t, err)
		// host 5 (verified profile, undecryptable key, encrypted disk) is action
		// required key-based, verified enforce-only
		require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, ids(5))))

		teamEnforceOnly := fleet.DiskEncryptionConfig{MacOSEnabled: true}
		checkMatrix(t, &team.ID, teamEnforceOnly, expected{fleet.DiskEncryptionVerified: ids(5)})
		noTeamKeyBased := expected{}
		maps.Copy(noTeamKeyBased, keyBased)
		noTeamKeyBased[fleet.DiskEncryptionActionRequired] = ids(1, 6, 11)
		checkMatrix(t, nil, fleet.DiskEncryptionConfig{MacOSEnabled: true, MacOSEscrowEnabled: true}, noTeamKeyBased)

		team.Config.MDM.MacOSSettings.EnableEscrowDiskEncryptionKey = optjson.SetBool(true)
		_, err = ds.SaveTeam(ctx, team)
		require.NoError(t, err)
		checkMatrix(t, &team.ID, fleet.DiskEncryptionConfig{MacOSEnabled: true, MacOSEscrowEnabled: true}, expected{fleet.DiskEncryptionActionRequired: ids(5)})
	})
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

func testMDMAppleResetEnrollmentScimLink(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	newDarwinHost := func(t *testing.T, uuid string) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:      uuid + "-hostname",
			UUID:          uuid,
			Platform:      "darwin",
			NodeKey:       new(uuid + "-key"),
			OsqueryHostID: new(uuid + "-osquery"),
		})
		require.NoError(t, err)
		nanoEnroll(t, ds, h, false)
		return h
	}

	newScimUser := func(t *testing.T, userName string) uint {
		id, err := ds.CreateScimUser(ctx, &fleet.ScimUser{
			UserName:   userName,
			GivenName:  new("Given"),
			FamilyName: new("Family"),
			Active:     new(true),
			Emails:     []fleet.ScimUserEmail{{Email: userName, Primary: new(true), Type: new("work")}},
		})
		require.NoError(t, err)
		return id
	}

	// Datastore-level equivalent of the SSO callback plus Authenticate: the IdP account
	// is stored and attached to the host. The real flow is covered by the MDM integration
	// suite (TestSSOWithSCIM, TestReenrollKeepsManuallyMappedIdPUser).
	associateIdPAccount := func(t *testing.T, host *fleet.Host, email string) {
		require.NoError(t, ds.InsertMDMIdPAccount(ctx, &fleet.MDMIdPAccount{Username: email, Fullname: "Given Family", Email: email}))
		acct, err := ds.GetMDMIdPAccountByEmail(ctx, email)
		require.NoError(t, err)
		_, err = ds.AssociateHostMDMIdPAccount(ctx, host.UUID, acct.UUID)
		require.NoError(t, err)

		attached, err := ds.GetMDMIdPAccountByHostUUID(ctx, host.UUID)
		require.NoError(t, err)
		require.NotNil(t, attached)
		require.Equal(t, email, attached.Email)
	}

	requireNoIdPAccount := func(t *testing.T, host *fleet.Host) {
		acct, err := ds.GetMDMIdPAccountByHostUUID(ctx, host.UUID)
		require.NoError(t, err)
		require.Nil(t, acct, "manual mapping must not create an IdP account")
	}

	requireLinkedTo := func(t *testing.T, host *fleet.Host, scimUserID uint) {
		linked, err := ds.ScimUserByHostID(ctx, host.ID)
		require.NoError(t, err)
		require.Equal(t, scimUserID, linked.ID)
	}

	for _, scepRenewal := range []bool{true, false} {
		name := "re-enrollment"
		if scepRenewal {
			name = "SCEP renewal"
		}

		t.Run("manual IdP mapping survives "+name, func(t *testing.T) {
			email := fmt.Sprintf("manual-%v@example.com", scepRenewal)
			host := newDarwinHost(t, "uuid-manual-"+name)
			scimUserID := newScimUser(t, email)

			// What PUT /hosts/:id/device_mapping {source: idp} does at the datastore layer.
			_, err := ds.SetOrUpdateIDPHostDeviceMapping(ctx, host.ID, email)
			require.NoError(t, err)
			_, err = ds.SetOrUpdateHostSCIMUserMapping(ctx, host.ID, scimUserID)
			require.NoError(t, err)
			requireLinkedTo(t, host, scimUserID)
			requireNoIdPAccount(t, host)

			require.NoError(t, ds.MDMResetEnrollment(ctx, host.UUID, scepRenewal))
			requireLinkedTo(t, host, scimUserID)
		})

		t.Run("ADE IdP mapping is rebuilt on "+name, func(t *testing.T) {
			email := fmt.Sprintf("ade-%v@example.com", scepRenewal)
			host := newDarwinHost(t, "uuid-ade-"+name)
			scimUserID := newScimUser(t, email)

			associateIdPAccount(t, host, email)
			require.NoError(t, ds.MaybeAssociateHostWithScimUser(ctx, host.ID))
			requireLinkedTo(t, host, scimUserID)

			require.NoError(t, ds.MDMResetEnrollment(ctx, host.UUID, scepRenewal))
			requireLinkedTo(t, host, scimUserID)
		})
	}

	t.Run("ADE host re-enrolled without SSO drops the link", func(t *testing.T) {
		host := newDarwinHost(t, "uuid-ade-then-manual")
		scimUserID := newScimUser(t, "gone@example.com")

		associateIdPAccount(t, host, "gone@example.com")
		require.NoError(t, ds.MaybeAssociateHostWithScimUser(ctx, host.ID))
		requireLinkedTo(t, host, scimUserID)

		// OTA/manual enrollment without an IdP reference clears the association before the reset.
		_, err := ds.writer(ctx).ExecContext(ctx, `DELETE FROM host_mdm_idp_accounts WHERE host_uuid = ?`, host.UUID)
		require.NoError(t, err)

		require.NoError(t, ds.MDMResetEnrollment(ctx, host.UUID, false))
		_, err = ds.ScimUserByHostID(ctx, host.ID)
		require.True(t, fleet.IsNotFound(err), "no IdP account and no manual mapping: link must not survive")
	})

	t.Run("manual IdP mapping over an ADE account survives SCEP renewal only", func(t *testing.T) {
		for _, scepRenewal := range []bool{true, false} {
			host := newDarwinHost(t, fmt.Sprintf("uuid-ade-override-%v", scepRenewal))
			associateIdPAccount(t, host, fmt.Sprintf("staging-%v@example.com", scepRenewal))
			realUser := fmt.Sprintf("real-%v@example.com", scepRenewal)
			_, err := ds.SetOrUpdateIDPHostDeviceMapping(ctx, host.ID, realUser)
			require.NoError(t, err)

			require.NoError(t, ds.MDMResetEnrollment(ctx, host.UUID, scepRenewal))

			var emails []fleet.HostDeviceMapping
			require.NoError(t, sqlx.SelectContext(ctx, ds.reader(ctx), &emails,
				`SELECT email, source FROM host_emails WHERE host_id = ?`, host.ID))
			require.Len(t, emails, 1)
			if scepRenewal {
				require.Equal(t, fleet.HostDeviceMapping{Email: realUser, Source: fleet.DeviceMappingIDP}, emails[0])
			} else {
				// a real re-enrollment re-authenticates, so the IdP account replaces the manual mapping
				require.Equal(t, fleet.HostDeviceMapping{
					Email:  fmt.Sprintf("staging-%v@example.com", scepRenewal),
					Source: fleet.DeviceMappingMDMIdpAccounts,
				}, emails[0])
			}
		}
	})

	t.Run("ADE re-enrollment by a different user re-points the link", func(t *testing.T) {
		host := newDarwinHost(t, "uuid-ade-handoff")
		firstUserID := newScimUser(t, "first@example.com")
		secondUserID := newScimUser(t, "second@example.com")

		associateIdPAccount(t, host, "first@example.com")
		require.NoError(t, ds.MaybeAssociateHostWithScimUser(ctx, host.ID))
		requireLinkedTo(t, host, firstUserID)

		associateIdPAccount(t, host, "second@example.com")
		require.NoError(t, ds.MDMResetEnrollment(ctx, host.UUID, false))
		requireLinkedTo(t, host, secondUserID)
	})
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

func manualProfileIf(personal bool) fleet.PersonalEnrollmentType {
	if personal {
		return fleet.PersonalEnrollmentTypeManualProfile
	}
	return fleet.PersonalEnrollmentTypeNone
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

func testMDMAppleDEPEnrollmentChallenges(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	idpUUID := uuid.NewString()
	require.NoError(t, ds.InsertMDMIdPAccount(ctx, &fleet.MDMIdPAccount{
		UUID:     idpUUID,
		Username: "dep-user",
		Email:    "dep-user@example.com",
	}))
	const serial, udid = "DEPSERIAL1", "dep-udid-1"

	setExpiresAt := func(challenge string, expiresAt time.Time) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE mdm_apple_dep_enrollment_challenges SET expires_at = ? WHERE challenge_hash = ?`, expiresAt, fleetcrypto.HashToken(challenge))
			return err
		})
	}

	t.Run("insert validates its input", func(t *testing.T) {
		_, err := ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, idpUUID, serial, udid, 0)
		require.Error(t, err)
		_, err = ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, "", serial, udid, time.Hour)
		require.Error(t, err)
		_, err = ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, idpUUID, "", udid, time.Hour)
		require.Error(t, err)
		_, err = ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, idpUUID, serial, "", time.Hour)
		require.Error(t, err)
		_, err = ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, "no-such-account", serial, udid, time.Hour)
		require.Error(t, err)
	})

	t.Run("insert and get", func(t *testing.T) {
		challenge, err := ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, idpUUID, serial, udid, time.Hour)
		require.NoError(t, err)
		require.NotEmpty(t, challenge)

		other, err := ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, idpUUID, serial, udid, time.Hour)
		require.NoError(t, err)
		require.NotEqual(t, challenge, other)

		got, err := ds.GetMDMAppleDEPEnrollmentChallenge(ctx, challenge)
		require.NoError(t, err)
		require.Equal(t, idpUUID, got.IdPAccountUUID)
		require.Equal(t, serial, got.HardwareSerial)
		require.Equal(t, udid, got.HostUUID)
		require.Nil(t, got.UsedAt)
		require.WithinDuration(t, time.Now().Add(time.Hour), got.ExpiresAt, time.Minute)

		_, err = ds.GetMDMAppleDEPEnrollmentChallenge(ctx, strings.ToUpper(challenge))
		require.True(t, fleet.IsNotFound(err))
	})

	t.Run("consume once", func(t *testing.T) {
		challenge, err := ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, idpUUID, serial, udid, time.Hour)
		require.NoError(t, err)

		got, err := ds.ConsumeMDMAppleDEPEnrollmentChallenge(ctx, challenge)
		require.NoError(t, err)
		require.Equal(t, idpUUID, got.IdPAccountUUID)
		require.Equal(t, serial, got.HardwareSerial)
		require.Equal(t, udid, got.HostUUID)
		require.NotNil(t, got.UsedAt)

		_, err = ds.ConsumeMDMAppleDEPEnrollmentChallenge(ctx, challenge)
		require.True(t, fleet.IsNotFound(err))
		require.ErrorContains(t, err, "already used")
	})

	t.Run("concurrent consumes succeed exactly once", func(t *testing.T) {
		challenge, err := ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, idpUUID, serial, udid, time.Hour)
		require.NoError(t, err)

		const attempts = 10
		var wg sync.WaitGroup
		var succeeded atomic.Int32
		for range attempts {
			wg.Go(func() {
				if _, err := ds.ConsumeMDMAppleDEPEnrollmentChallenge(ctx, challenge); err == nil {
					succeeded.Add(1)
				} else {
					assert.True(t, fleet.IsNotFound(err), err)
				}
			})
		}
		wg.Wait()
		require.EqualValues(t, 1, succeeded.Load())
	})

	t.Run("consume expired", func(t *testing.T) {
		challenge, err := ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, idpUUID, serial, udid, time.Hour)
		require.NoError(t, err)
		setExpiresAt(challenge, time.Now().Add(-time.Second))

		_, err = ds.ConsumeMDMAppleDEPEnrollmentChallenge(ctx, challenge)
		require.True(t, fleet.IsNotFound(err))
		require.ErrorContains(t, err, "expired")
	})

	t.Run("consume unknown", func(t *testing.T) {
		_, err := ds.ConsumeMDMAppleDEPEnrollmentChallenge(ctx, "no-such-challenge")
		require.True(t, fleet.IsNotFound(err))
	})

	t.Run("cleanup deletes challenges expired more than a day ago", func(t *testing.T) {
		old, err := ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, idpUUID, serial, udid, time.Hour)
		require.NoError(t, err)
		setExpiresAt(old, time.Now().Add(-25*time.Hour))
		recent, err := ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, idpUUID, serial, udid, time.Hour)
		require.NoError(t, err)
		setExpiresAt(recent, time.Now().Add(-23*time.Hour))
		live, err := ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, idpUUID, serial, udid, time.Hour)
		require.NoError(t, err)

		require.NoError(t, ds.CleanupExpiredMDMAppleDEPEnrollmentChallenges(ctx))

		_, err = ds.GetMDMAppleDEPEnrollmentChallenge(ctx, old)
		require.True(t, fleet.IsNotFound(err))
		_, err = ds.GetMDMAppleDEPEnrollmentChallenge(ctx, recent)
		require.NoError(t, err)
		_, err = ds.GetMDMAppleDEPEnrollmentChallenge(ctx, live)
		require.NoError(t, err)
	})

	t.Run("deleting the IdP account deletes its challenges", func(t *testing.T) {
		otherIdP := uuid.NewString()
		require.NoError(t, ds.InsertMDMIdPAccount(ctx, &fleet.MDMIdPAccount{
			UUID:     otherIdP,
			Username: "dep-user-2",
			Email:    "dep-user-2@example.com",
		}))
		challenge, err := ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, otherIdP, serial, udid, time.Hour)
		require.NoError(t, err)

		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `DELETE FROM mdm_idp_accounts WHERE uuid = ?`, otherIdP)
			return err
		})
		_, err = ds.GetMDMAppleDEPEnrollmentChallenge(ctx, challenge)
		require.True(t, fleet.IsNotFound(err))
	})
}

func testRotateMDMAppleAutomaticEnrollmentToken(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	const jobName = "test_profile_update"
	newJob := func() *fleet.Job {
		args := json.RawMessage(`{"task":"update_all_profiles"}`)
		return &fleet.Job{Name: jobName, Args: &args, State: fleet.JobStateQueued}
	}
	queuedJobs := func() int {
		t.Helper()
		var n int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &n, `SELECT COUNT(*) FROM jobs WHERE name = ?`, jobName)
		})
		return n
	}

	// a failed rotation queues no job
	_, err := ds.RotateMDMAppleAutomaticEnrollmentToken(ctx, "token-1", time.Hour, newJob())
	require.True(t, fleet.IsNotFound(err), err)
	require.Zero(t, queuedJobs())

	_, err = ds.NewMDMAppleEnrollmentProfile(ctx, fleet.MDMAppleEnrollmentProfilePayload{
		Token: "token-0",
		Type:  fleet.MDMAppleEnrollmentTypeAutomatic,
	})
	require.NoError(t, err)
	manual, err := ds.NewMDMAppleEnrollmentProfile(ctx, fleet.MDMAppleEnrollmentProfilePayload{
		Token: "manual-token",
		Type:  fleet.MDMAppleEnrollmentTypeManual,
	})
	require.NoError(t, err)

	requireTokenValid := func(token string, valid bool) {
		t.Helper()
		prof, err := ds.GetMDMAppleEnrollmentProfileByToken(ctx, token)
		if !valid {
			require.True(t, fleet.IsNotFound(err), "token %s: %v", token, err)
			return
		}
		require.NoError(t, err, "token %s", token)
		require.Equal(t, fleet.MDMAppleEnrollmentTypeAutomatic, prof.Type)
	}
	previousToken := func() (*string, *time.Time) {
		var row struct {
			PreviousToken          *string    `db:"previous_token"`
			PreviousTokenExpiresAt *time.Time `db:"previous_token_expires_at"`
		}
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &row, `SELECT previous_token, previous_token_expires_at FROM mdm_apple_enrollment_profiles WHERE type = ?`, fleet.MDMAppleEnrollmentTypeAutomatic)
		})
		return row.PreviousToken, row.PreviousTokenExpiresAt
	}

	_, err = ds.RotateMDMAppleAutomaticEnrollmentToken(ctx, "", time.Hour, newJob())
	require.Error(t, err)
	_, err = ds.RotateMDMAppleAutomaticEnrollmentToken(ctx, "token-1", -time.Hour, newJob())
	require.Error(t, err)
	_, err = ds.RotateMDMAppleAutomaticEnrollmentToken(ctx, "token-1", time.Hour, nil)
	require.Error(t, err)
	require.Zero(t, queuedJobs())
	requireTokenValid("token-0", true)

	// rotate with a grace period
	expiresAt, err := ds.RotateMDMAppleAutomaticEnrollmentToken(ctx, "token-1", 24*time.Hour, newJob())
	require.NoError(t, err)
	require.Equal(t, 1, queuedJobs())
	require.NotNil(t, expiresAt)
	require.WithinDuration(t, time.Now().Add(24*time.Hour), *expiresAt, time.Minute)
	prev, prevExpiresAt := previousToken()
	require.NotNil(t, prev)
	require.NotNil(t, prevExpiresAt)
	require.Equal(t, "token-0", *prev)
	require.Equal(t, *expiresAt, *prevExpiresAt)
	requireTokenValid("token-1", true)
	requireTokenValid("token-0", true)
	// binary collation still applies to the previous token
	requireTokenValid("TOKEN-0", false)

	// the manual profile's token is untouched
	gotManual, err := ds.GetMDMAppleEnrollmentProfileByToken(ctx, "manual-token")
	require.NoError(t, err)
	require.Equal(t, manual.Type, gotManual.Type)

	// the previous token stops working once it expires
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE mdm_apple_enrollment_profiles SET previous_token_expires_at = NOW(6) - INTERVAL 1 SECOND WHERE type = ?`, fleet.MDMAppleEnrollmentTypeAutomatic)
		return err
	})
	requireTokenValid("token-0", false)
	requireTokenValid("token-1", true)

	// rotating again during a grace period replaces the previous token
	_, err = ds.RotateMDMAppleAutomaticEnrollmentToken(ctx, "token-2", 24*time.Hour, newJob())
	require.NoError(t, err)
	_, err = ds.RotateMDMAppleAutomaticEnrollmentToken(ctx, "token-3", 24*time.Hour, newJob())
	require.NoError(t, err)
	requireTokenValid("token-3", true)
	requireTokenValid("token-2", true)
	requireTokenValid("token-1", false)

	// no grace period revokes the previous token immediately
	expiresAt, err = ds.RotateMDMAppleAutomaticEnrollmentToken(ctx, "token-4", 0, newJob())
	require.NoError(t, err)
	require.Nil(t, expiresAt)
	prev, prevExpiresAt = previousToken()
	require.Nil(t, prev)
	require.Nil(t, prevExpiresAt)
	requireTokenValid("token-4", true)
	requireTokenValid("token-3", false)

	// re-creating the automatic profile leaves the previous token alone
	_, err = ds.RotateMDMAppleAutomaticEnrollmentToken(ctx, "token-5", time.Hour, newJob())
	require.NoError(t, err)
	_, err = ds.NewMDMAppleEnrollmentProfile(ctx, fleet.MDMAppleEnrollmentProfilePayload{
		Token: "token-6",
		Type:  fleet.MDMAppleEnrollmentTypeAutomatic,
	})
	require.NoError(t, err)
	prev, _ = previousToken()
	require.NotNil(t, prev)
	require.Equal(t, "token-4", *prev)
	requireTokenValid("token-6", true)
	requireTokenValid("token-4", true)
}

// insertAppleSCEPChallenge inserts a row whose expires_at and consumed_at are offsets from the DB's NOW(6),
// so tests don't depend on the client and server clocks agreeing. A nil consumedOffset leaves the row unconsumed.
func insertAppleSCEPChallenge(t *testing.T, ds *Datastore, challenge string, purpose fleet.AppleMDMCertPurpose, expiresOffset time.Duration, consumedOffset *time.Duration) {
	t.Helper()
	var consumed any
	if consumedOffset != nil {
		consumed = int64(*consumedOffset / time.Second)
	}
	encrypted, err := fleetcrypto.Encrypt([]byte(challenge), ds.serverPrivateKey)
	require.NoError(t, err)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(t.Context(), `INSERT INTO mdm_apple_scep_challenges
			(challenge_hash, challenge_encrypted, purpose, host_uuid, hardware_serial, idp_account_uuid, expires_at, consumed_at)
			VALUES (?, ?, ?, ?, ?, ?, NOW(6) + INTERVAL ? SECOND, IF(? IS NULL, NULL, NOW(6) + INTERVAL ? SECOND))`,
			fleetcrypto.HashToken(challenge), encrypted, purpose, "uuid-"+challenge, "serial-"+challenge, "idp-"+challenge,
			int64(expiresOffset/time.Second), consumed, consumed)
		return err
	})
}

func testExpandHostSecretsSCEPRenewalChallenge(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	doc := `<string>` + fleet.HostSecretPlaceholder(fleet.HostSecretSCEPChallenge) + `</string>`
	expand := func(t *testing.T, enrollmentID string) string {
		t.Helper()
		expanded, err := ds.ExpandHostSecrets(ctx, doc, enrollmentID)
		require.NoError(t, err)
		challenge := strings.TrimSuffix(strings.TrimPrefix(expanded, "<string>"), "</string>")
		require.NotEmpty(t, challenge)
		require.NotContains(t, challenge, fleet.HostSecretPrefix)
		return challenge
	}
	enroll := func(t *testing.T, enrollmentID string) {
		t.Helper()
		nanoEnroll(t, ds, &fleet.Host{UUID: enrollmentID, Platform: "darwin"}, false)
	}
	setRow := func(t *testing.T, challenge, set string) {
		t.Helper()
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE mdm_apple_scep_challenges SET `+set+` WHERE challenge_hash = ?`, fleetcrypto.HashToken(challenge))
			return err
		})
	}

	// the device channel ID is the UDID for device enrollments and the EnrollmentID for ADUE
	for _, enrollmentID := range []string{"device-udid", "adue-enrollment-id"} {
		enroll(t, enrollmentID)
		challenge := expand(t, enrollmentID)

		// re-deliveries return the same challenge
		require.Equal(t, challenge, expand(t, enrollmentID))

		var row struct {
			fleet.AppleSCEPChallengeInfo
			SecondsLeft int64 `db:"seconds_left"`
		}
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &row, `SELECT purpose, host_uuid, hardware_serial, idp_account_uuid,
				TIMESTAMPDIFF(SECOND, NOW(6), expires_at) AS seconds_left FROM mdm_apple_scep_challenges WHERE challenge_hash = ?`, fleetcrypto.HashToken(challenge))
		})
		require.Equal(t, fleet.AppleSCEPChallengeInfo{Purpose: fleet.AppleMDMCertPurposeSCEPRenewal, UUID: new(enrollmentID)}, row.AppleSCEPChallengeInfo)
		require.InDelta(t, fleet.AppleSCEPRenewalChallengeTTL.Seconds(), row.SecondsLeft, 5)

		// a consumed challenge is replaced
		info, err := ds.ConsumeAppleSCEPChallenge(ctx, challenge)
		require.NoError(t, err)
		require.Equal(t, fleet.AppleMDMCertPurposeSCEPRenewal, info.Purpose)
		next := expand(t, enrollmentID)
		require.NotEqual(t, challenge, next)

		// so is an expired one
		setRow(t, next, "expires_at = NOW(6) - INTERVAL 1 SECOND")
		require.NotEqual(t, next, expand(t, enrollmentID))
	}

	// a challenge isn't shared between enrollments
	enroll(t, "other-udid")
	require.NotEqual(t, expand(t, "device-udid"), expand(t, "other-udid"))

	// an enrollment Fleet doesn't know isn't given a challenge
	_, err := ds.ExpandHostSecrets(ctx, doc, "unknown-enrollment")
	require.Error(t, err)

	// a stored challenge that won't decrypt fails the delivery rather than minting a second live one
	enroll(t, "corrupt-udid")
	corrupt := expand(t, "corrupt-udid")
	setRow(t, corrupt, "challenge_encrypted = 'corrupt'")
	_, err = ds.ExpandHostSecrets(ctx, doc, "corrupt-udid")
	require.Error(t, err)
	var live int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &live, `SELECT COUNT(*) FROM mdm_apple_scep_challenges WHERE host_uuid = 'corrupt-udid'`)
	})
	require.Equal(t, 1, live)

	// concurrent deliveries to the same enrollment create a single challenge
	enroll(t, "concurrent-udid")
	const workers = 10
	results := make([]string, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			expanded, err := ds.ExpandHostSecrets(ctx, doc, "concurrent-udid")
			assert.NoError(t, err)
			results[i] = expanded
		})
	}
	wg.Wait()
	for _, r := range results {
		require.Equal(t, results[0], r)
	}
	var count int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &count, `SELECT COUNT(*) FROM mdm_apple_scep_challenges WHERE host_uuid = ?`, "concurrent-udid")
	})
	require.Equal(t, 1, count)
}

func testNewAppleSCEPChallenge(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	_, err := ds.NewAppleSCEPChallenge(ctx, fleet.AppleSCEPChallengeInfo{Purpose: fleet.AppleMDMCertPurposeADE}, 0)
	require.Error(t, err)

	device := fleet.AppleSCEPChallengeInfo{Purpose: fleet.AppleMDMCertPurposeADE, UUID: new("udid"), Serial: new("serial")}
	first, err := ds.NewAppleSCEPChallenge(ctx, device, time.Hour)
	require.NoError(t, err)
	second, err := ds.NewAppleSCEPChallenge(ctx, device, time.Hour)
	require.NoError(t, err)
	require.NotEmpty(t, first)
	require.NotEqual(t, first, second)

	var secondsLeft int64
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &secondsLeft,
			`SELECT TIMESTAMPDIFF(SECOND, NOW(6), expires_at) FROM mdm_apple_scep_challenges WHERE challenge_hash = ?`, fleetcrypto.HashToken(first))
	})
	require.InDelta(t, time.Hour.Seconds(), secondsLeft, 5)

	info, err := ds.ConsumeAppleSCEPChallenge(ctx, first)
	require.NoError(t, err)
	require.Equal(t, device, *info)

	adue := fleet.AppleSCEPChallengeInfo{Purpose: fleet.AppleMDMCertPurposeADUE, IDPAccountUUID: new("idp-account")}
	challenge, err := ds.NewAppleSCEPChallenge(ctx, adue, time.Hour)
	require.NoError(t, err)
	info, err = ds.ConsumeAppleSCEPChallenge(ctx, challenge)
	require.NoError(t, err)
	require.Equal(t, adue, *info)
}

func testConsumeAppleSCEPChallenge(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	_, err := ds.ConsumeAppleSCEPChallenge(ctx, "")
	require.Error(t, err)

	_, err = ds.ConsumeAppleSCEPChallenge(ctx, "does-not-exist")
	require.True(t, fleet.IsNotFound(err), err)

	insertAppleSCEPChallenge(t, ds, "valid", fleet.AppleMDMCertPurposeADE, time.Hour, nil)
	info, err := ds.ConsumeAppleSCEPChallenge(ctx, "valid")
	require.NoError(t, err)
	require.Equal(t, &fleet.AppleSCEPChallengeInfo{
		Purpose:        fleet.AppleMDMCertPurposeADE,
		UUID:           new("uuid-valid"),
		Serial:         new("serial-valid"),
		IDPAccountUUID: new("idp-valid"),
	}, info)

	// single use
	_, err = ds.ConsumeAppleSCEPChallenge(ctx, "valid")
	require.True(t, fleet.IsNotFound(err), err)

	insertAppleSCEPChallenge(t, ds, "expired", fleet.AppleMDMCertPurposeADE, -time.Second, nil)
	_, err = ds.ConsumeAppleSCEPChallenge(ctx, "expired")
	require.True(t, fleet.IsNotFound(err), err)
	var consumedAt *time.Time
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &consumedAt, `SELECT consumed_at FROM mdm_apple_scep_challenges WHERE challenge_hash = ?`, fleetcrypto.HashToken("expired"))
	})
	require.Nil(t, consumedAt)

	// concurrent consumers of the same challenge: exactly one wins
	insertAppleSCEPChallenge(t, ds, "race", fleet.AppleMDMCertPurposeSCEPRenewal, time.Hour, nil)
	const workers = 10
	var wins, losses atomic.Int32
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			_, err := ds.ConsumeAppleSCEPChallenge(ctx, "race")
			switch {
			case err == nil:
				wins.Add(1)
			case fleet.IsNotFound(err):
				losses.Add(1)
			default:
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
	wg.Wait()
	require.EqualValues(t, 1, wins.Load())
	require.EqualValues(t, workers-1, losses.Load())
}

func testSetAppleSCEPChallengeIssuedCert(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	getSerial := func(challenge string) *int64 {
		var serial *int64
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &serial, `SELECT issued_cert_serial FROM mdm_apple_scep_challenges WHERE challenge_hash = ?`, fleetcrypto.HashToken(challenge))
		})
		return serial
	}

	insertAppleSCEPChallenge(t, ds, "unconsumed", fleet.AppleMDMCertPurposeADE, time.Hour, nil)
	require.NoError(t, ds.SetAppleSCEPChallengeIssuedCert(ctx, "unconsumed", 41))
	require.Nil(t, getSerial("unconsumed"))

	insertAppleSCEPChallenge(t, ds, "consumed", fleet.AppleMDMCertPurposeADE, time.Hour, nil)
	_, err := ds.ConsumeAppleSCEPChallenge(ctx, "consumed")
	require.NoError(t, err)
	require.NoError(t, ds.SetAppleSCEPChallengeIssuedCert(ctx, "consumed", 42))
	require.Equal(t, new(int64(42)), getSerial("consumed"))

	// first serial sticks
	require.NoError(t, ds.SetAppleSCEPChallengeIssuedCert(ctx, "consumed", 43))
	require.Equal(t, new(int64(42)), getSerial("consumed"))
}

func testCleanupAppleSCEPChallenges(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	day := 24 * time.Hour
	ago := func(d time.Duration) *time.Duration { d = -d; return &d }

	insertAppleSCEPChallenge(t, ds, "consumed-8d", fleet.AppleMDMCertPurposeADE, -7*day, ago(8*day))
	insertAppleSCEPChallenge(t, ds, "consumed-6d", fleet.AppleMDMCertPurposeADE, -5*day, ago(6*day))
	// consumed recently: age is measured from consumption, not expiry
	insertAppleSCEPChallenge(t, ds, "consumed-1d-expired-8d", fleet.AppleMDMCertPurposeADE, -8*day, ago(day))
	insertAppleSCEPChallenge(t, ds, "unconsumed-expired-8d", fleet.AppleMDMCertPurposeADE, -8*day, nil)
	insertAppleSCEPChallenge(t, ds, "unconsumed-expired-6d", fleet.AppleMDMCertPurposeADE, -6*day, nil)
	insertAppleSCEPChallenge(t, ds, "unconsumed-active", fleet.AppleMDMCertPurposeADE, time.Hour, nil)

	require.NoError(t, ds.CleanupAppleSCEPChallenges(ctx))

	var remaining []string
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		// insertAppleSCEPChallenge sets host_uuid to "uuid-" + the challenge.
		return sqlx.SelectContext(ctx, q, &remaining, `SELECT SUBSTRING(host_uuid, 6) FROM mdm_apple_scep_challenges WHERE host_uuid IN (?, ?, ?, ?, ?, ?)`,
			"uuid-consumed-8d", "uuid-consumed-6d", "uuid-consumed-1d-expired-8d", "uuid-unconsumed-expired-8d", "uuid-unconsumed-expired-6d", "uuid-unconsumed-active")
	})
	require.ElementsMatch(t, []string{"consumed-6d", "consumed-1d-expired-8d", "unconsumed-expired-6d", "unconsumed-active"}, remaining)
}

func testBootstrapPackageStatusPendingMigration(t *testing.T, ds *Datastore) {
	// the migration setting only applies with a premium license
	ctx := license.NewContext(t.Context(), &fleet.LicenseInfo{Tier: fleet.TierPremium})

	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: t.Name()})
	require.NoError(t, err)
	abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "org", EncryptedToken: []byte("token"), RenewAt: time.Now().Add(24 * time.Hour)})
	require.NoError(t, err)

	// DEP hosts that haven't enrolled yet, one of them with a migration in progress
	newDEPHost := func(name string, teamID *uint, migrating bool) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:       name,
			OsqueryHostID:  new(name),
			NodeKey:        new(name),
			UUID:           name,
			HardwareSerial: name,
			Platform:       "darwin",
			TeamID:         teamID,
		})
		require.NoError(t, err)
		deadlines := map[uint]time.Time{}
		if migrating {
			deadlines[h.ID] = time.Now().Add(24 * time.Hour)
		}
		require.NoError(t, ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*h}, abmToken.ID, deadlines))
		require.NoError(t, ds.SetOrUpdateMDMData(ctx, h.ID, false, false, "foo.mdm.example.com", true, "", "", fleet.PersonalEnrollmentTypeNone))
		return h
	}
	noTeamHost, noTeamMigrating := newDEPHost("no-team", nil, false), newDEPHost("no-team-migrating", nil, true)
	teamHost, teamMigrating := newDEPHost("team", &tm.ID, false), newDEPHost("team-migrating", &tm.ID, true)

	listPending := func(teamID *uint) []uint {
		status := fleet.MDMBootstrapPackagePending
		hosts, err := ds.ListHosts(ctx, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{TeamFilter: teamID, MDMBootstrapPackageFilter: &status})
		require.NoError(t, err)
		var ids []uint
		for _, h := range hosts {
			ids = append(ids, h.ID)
		}
		return ids
	}
	requirePending := func(teamID *uint, want ...*fleet.Host) {
		sum, err := ds.GetMDMAppleBootstrapPackageSummary(ctx, ptr.ValOrZero(teamID))
		require.NoError(t, err)
		require.EqualValues(t, len(want), sum.Pending)
		var wantIDs []uint
		for _, h := range want {
			wantIDs = append(wantIDs, h.ID)
		}
		require.ElementsMatch(t, wantIDs, listPending(teamID))
	}

	// by default, migrating hosts will skip the package so they aren't pending
	requirePending(nil, noTeamHost)
	requirePending(&tm.ID, teamHost)

	// enabled for no team only
	ac, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	ac.MDM.MacOSSetup.MacOSEnableBootstrapPackageDuringMigration = true
	require.NoError(t, ds.SaveAppConfig(ctx, ac))
	t.Cleanup(func() {
		ac, err := ds.AppConfig(context.Background())
		require.NoError(t, err)
		ac.MDM.MacOSSetup.MacOSEnableBootstrapPackageDuringMigration = false
		require.NoError(t, ds.SaveAppConfig(context.Background(), ac))
	})
	requirePending(nil, noTeamHost, noTeamMigrating)
	requirePending(&tm.ID, teamHost)

	// enabled for the team as well
	tm.Config.MDM.MacOSSetup.MacOSEnableBootstrapPackageDuringMigration = true
	_, err = ds.SaveTeam(ctx, tm)
	require.NoError(t, err)
	requirePending(&tm.ID, teamHost, teamMigrating)

	// once the migrating host enrolls and gets skipped, it's no longer pending even if enabled
	require.NoError(t, ds.RecordSkippedHostBootstrapPackage(ctx, teamMigrating.UUID))
	requirePending(&tm.ID, teamHost)
}

func testMDMAppleUpsertHostEnrolledSerial(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	createBuiltinLabels(t, ds)

	enrolled, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       "enrolled",
		OsqueryHostID:  new("enrolled"),
		NodeKey:        new("enrolled"),
		UUID:           "enrolled-uuid",
		HardwareSerial: "enrolled-serial",
		HardwareModel:  "MacBookPro16,1",
		Platform:       "darwin",
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, enrolled, false)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO host_mdm_actions (host_id, lock_ref, fleet_platform) VALUES (?, 'lock-ref', 'darwin')`, enrolled.ID)
		return err
	})
	lockRef := func() *string {
		var ref *string
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			err := sqlx.GetContext(ctx, q, &ref, `SELECT lock_ref FROM host_mdm_actions WHERE host_id = ?`, enrolled.ID)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			return err
		})
		return ref
	}

	// a check-in from a different UUID claiming the enrolled host's serial leaves the host and its pending lock alone
	err = ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID: "other-uuid", HardwareSerial: enrolled.HardwareSerial, HardwareModel: "iPhone14,5", Platform: "ios",
	}, fleet.PersonalEnrollmentTypeNone)
	var conflictErr *fleet.ConflictError
	require.ErrorAs(t, err, &conflictErr)
	host, err := ds.HostLite(ctx, enrolled.ID)
	require.NoError(t, err)
	assert.Equal(t, enrolled.UUID, host.UUID)
	assert.Equal(t, enrolled.HardwareSerial, host.HardwareSerial)
	assert.Equal(t, "darwin", host.Platform)
	assert.Equal(t, new("lock-ref"), lockRef())

	// the enrolled device itself can still check in
	require.NoError(t, ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID: enrolled.UUID, HardwareSerial: enrolled.HardwareSerial, HardwareModel: "MacBookPro16,1", Platform: "darwin",
	}, fleet.PersonalEnrollmentTypeNone))
	host, err = ds.HostLite(ctx, enrolled.ID)
	require.NoError(t, err)
	assert.Equal(t, enrolled.UUID, host.UUID)

	// once MDM is turned off, the serial can be claimed by a new UUID
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE nano_enrollments SET enabled = 0 WHERE device_id = ?`, enrolled.UUID)
		return err
	})
	require.NoError(t, ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID: "new-uuid", HardwareSerial: enrolled.HardwareSerial, HardwareModel: "MacBookPro16,1", Platform: "darwin",
	}, fleet.PersonalEnrollmentTypeNone))
	host, err = ds.HostLite(ctx, enrolled.ID)
	require.NoError(t, err)
	assert.Equal(t, "new-uuid", host.UUID)

	newHost := func(name, uuid, serial string) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname: name, OsqueryHostID: new(name), NodeKey: new(name),
			UUID: uuid, HardwareSerial: serial, HardwareModel: "MacBookPro16,1", Platform: "darwin",
		})
		require.NoError(t, err)
		return h
	}

	// the serial match picks the lowest ID, so an older host with the serial that isn't enrolled doesn't hide the
	// enrolled one
	stale := newHost("stale", "stale-uuid", "shared-serial")
	nanoEnroll(t, ds, newHost("shared-enrolled", "shared-enrolled-uuid", "shared-serial"), false)
	err = ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID: "claiming-uuid", HardwareSerial: "shared-serial", HardwareModel: "MacBookPro16,1", Platform: "darwin",
	}, fleet.PersonalEnrollmentTypeNone)
	require.ErrorAs(t, err, &conflictErr)
	host, err = ds.HostLite(ctx, stale.ID)
	require.NoError(t, err)
	assert.Equal(t, "stale-uuid", host.UUID)

	// a device matched by its own UUID checks in even if another host with its serial is enrolled
	own := newHost("own", "own-uuid", "own-serial")
	nanoEnroll(t, ds, newHost("own-duplicate", "own-duplicate-uuid", "own-serial"), false)
	require.NoError(t, ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID: own.UUID, HardwareSerial: "own-serial", HardwareModel: "MacBookPro16,1", Platform: "darwin",
	}, fleet.PersonalEnrollmentTypeNone))
	host, err = ds.HostLite(ctx, own.ID)
	require.NoError(t, err)
	assert.Equal(t, own.UUID, host.UUID)

	// an account-driven user enrollment isn't matched by serial, even to a host that isn't enrolled yet
	pending := newHost("pending", "pending-uuid", "enrollment-id")
	adue := &fleet.Host{UUID: "enrollment-id", HardwareSerial: "enrollment-id", HardwareModel: "iPhone14,5", Platform: "ios"}
	require.NoError(t, ds.MDMAppleUpsertHost(ctx, adue, fleet.PersonalEnrollmentTypeAccountDriven))
	host, err = ds.HostLite(ctx, pending.ID)
	require.NoError(t, err)
	assert.Equal(t, "pending-uuid", host.UUID)
	assert.Equal(t, "darwin", host.Platform)
	countByUUID := func(uuid string) int {
		var n int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &n, `SELECT COUNT(*) FROM hosts WHERE uuid = ?`, uuid)
		})
		return n
	}
	require.Equal(t, 1, countByUUID("enrollment-id"))
	// and it finds its own host again on the next check-in
	require.NoError(t, ds.MDMAppleUpsertHost(ctx, adue, fleet.PersonalEnrollmentTypeAccountDriven))
	require.Equal(t, 1, countByUUID("enrollment-id"))

	// nor matched by UUID to another device's host, e.g. a Windows host not enrolled in Apple MDM
	windows, err := ds.NewHost(ctx, &fleet.Host{
		Hostname: "windows", OsqueryHostID: new("windows-uuid"), NodeKey: new("windows"),
		UUID: "windows-uuid", HardwareSerial: "windows-serial", HardwareModel: "Surface", Platform: "windows",
	})
	require.NoError(t, err)
	err = ds.MDMAppleUpsertHost(ctx, &fleet.Host{
		UUID: windows.UUID, HardwareSerial: windows.UUID, HardwareModel: "iPhone14,5", Platform: "ios",
	}, fleet.PersonalEnrollmentTypeAccountDriven)
	require.ErrorAs(t, err, &conflictErr)
	host, err = ds.HostLite(ctx, windows.ID)
	require.NoError(t, err)
	assert.Equal(t, "windows", host.Platform)
	assert.Equal(t, "windows-serial", host.HardwareSerial)
	require.Equal(t, 1, countByUUID(windows.UUID))
}

func testNewAppleSCEPChallengeEnrolledSerial(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	enrolled, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       "enrolled",
		OsqueryHostID:  new("enrolled"),
		NodeKey:        new("enrolled"),
		UUID:           "enrolled-uuid",
		HardwareSerial: "enrolled-serial",
		HardwareModel:  "MacBookPro16,1",
		Platform:       "darwin",
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, enrolled, false)
	// pre-created from Apple Business, not enrolled yet
	_, err = ds.NewHost(ctx, &fleet.Host{
		Hostname:       "pending",
		OsqueryHostID:  new("pending"),
		NodeKey:        new("pending"),
		UUID:           "pending-uuid",
		HardwareSerial: "pending-serial",
		Platform:       "darwin",
	})
	require.NoError(t, err)

	challengeCount := func() int {
		var n int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &n, `SELECT COUNT(*) FROM mdm_apple_scep_challenges`)
		})
		return n
	}
	newChallenge := func(uuid, serial string) error {
		_, err := ds.NewAppleSCEPChallenge(ctx, fleet.AppleSCEPChallengeInfo{
			Purpose: fleet.AppleMDMCertPurposeADE, UUID: &uuid, Serial: &serial,
		}, time.Hour)
		return err
	}

	// another UUID claiming the enrolled host's serial gets no challenge
	var conflictErr *fleet.ConflictError
	require.ErrorAs(t, newChallenge("other-uuid", enrolled.HardwareSerial), &conflictErr)
	require.Zero(t, challengeCount())

	require.NoError(t, newChallenge(enrolled.UUID, enrolled.HardwareSerial))
	require.NoError(t, newChallenge("new-uuid", "pending-serial"))
	_, err = ds.NewAppleSCEPChallenge(ctx, fleet.AppleSCEPChallengeInfo{
		Purpose: fleet.AppleMDMCertPurposeADUE, IDPAccountUUID: new(uuid.NewString()),
	}, time.Hour)
	require.NoError(t, err)
	require.Equal(t, 3, challengeCount())

	// once MDM is turned off, a new UUID can get one
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE nano_enrollments SET enabled = 0 WHERE device_id = ?`, enrolled.UUID)
		return err
	})
	require.NoError(t, newChallenge("other-uuid", enrolled.HardwareSerial))
}

func testRejectAppleMDMCheckin(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	requireConflict := func(err error) {
		t.Helper()
		_, ok := errors.AsType[*fleet.ConflictError](err)
		require.True(t, ok, err)
	}

	t.Run("serial enrolled under another UUID", func(t *testing.T) {
		enrolled, err := ds.NewHost(ctx, &fleet.Host{
			Hostname: "enrolled", OsqueryHostID: new("enrolled-uuid"), NodeKey: new("enrolled"),
			UUID: "enrolled-uuid", HardwareSerial: "enrolled-serial", Platform: "darwin",
		})
		require.NoError(t, err)
		nanoEnroll(t, ds, enrolled, false)

		requireConflict(ds.RejectAppleMDMCheckin(ctx, "other-uuid", "enrolled-serial", false, false))

		// the enrolled device itself, a serial nobody has, and a check-in without a serial
		require.NoError(t, ds.RejectAppleMDMCheckin(ctx, "enrolled-uuid", "enrolled-serial", false, false))
		require.NoError(t, ds.RejectAppleMDMCheckin(ctx, "other-uuid", "unknown-serial", false, false))
		require.NoError(t, ds.RejectAppleMDMCheckin(ctx, "other-uuid", "", false, false))

		// a device with a host of its own is matched by its UUID
		_, err = ds.NewHost(ctx, &fleet.Host{
			Hostname: "own", OsqueryHostID: new("own-uuid"), NodeKey: new("own"),
			UUID: "own-uuid", HardwareSerial: "enrolled-serial", Platform: "darwin",
		})
		require.NoError(t, err)
		require.NoError(t, ds.RejectAppleMDMCheckin(ctx, "own-uuid", "enrolled-serial", false, false))

		// once MDM is turned off, the serial is free
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE nano_enrollments SET enabled = 0 WHERE device_id = ?`, enrolled.UUID)
			return err
		})
		require.NoError(t, ds.RejectAppleMDMCheckin(ctx, "other-uuid", "enrolled-serial", false, false))
	})

	t.Run("account-driven enrollment ID", func(t *testing.T) {
		_, err := ds.NewHost(ctx, &fleet.Host{
			Hostname: "windows", OsqueryHostID: new("windows-uuid"), NodeKey: new("windows"),
			UUID: "windows-uuid", HardwareSerial: "windows-serial", Platform: "windows",
		})
		require.NoError(t, err)
		require.NoError(t, ds.MDMAppleUpsertHost(ctx, &fleet.Host{
			UUID: "enrollment-id", HardwareSerial: "enrollment-id", HardwareModel: "iPhone14,5", Platform: "ios",
		}, fleet.PersonalEnrollmentTypeAccountDriven))
		// same UUID-equals-serial shape, but not an account-driven enrollment
		require.NoError(t, ds.MDMAppleUpsertHost(ctx, &fleet.Host{
			UUID: "lookalike-id", HardwareSerial: "lookalike-id", HardwareModel: "iPhone14,5", Platform: "ios",
		}, fleet.PersonalEnrollmentTypeManualProfile))

		for id, taken := range map[string]bool{
			"windows-uuid": true, "enrollment-id": false, "lookalike-id": true, "unknown-id": false,
		} {
			// the serial an account-driven enrollment claims is never matched
			err := ds.RejectAppleMDMCheckin(ctx, id, "windows-serial", true, false)
			if taken {
				requireConflict(err)
			} else {
				require.NoError(t, err, id)
			}
		}
	})
}

func testAppleMDMCheckinTakesHostFromAgent(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	createBuiltinLabels(t, ds)
	agentFleet, err := ds.NewTeam(ctx, &fleet.Team{Name: "agent fleet"})
	require.NoError(t, err)
	abFleet, err := ds.NewTeam(ctx, &fleet.Team{Name: "apple business fleet"})
	require.NoError(t, err)

	agentEnroll := func(t *testing.T, hardwareUUID, osqueryIdentifier, serial string) *fleet.Host {
		h, err := ds.EnrollOrbit(ctx,
			fleet.WithEnrollOrbitMDMEnabled(true),
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{
				HardwareUUID: hardwareUUID, OsqueryIdentifier: osqueryIdentifier, HardwareSerial: serial, Platform: "darwin",
			}),
			fleet.WithEnrollOrbitNodeKey(uuid.NewString()),
			fleet.WithEnrollOrbitTeamID(&agentFleet.ID),
		)
		require.NoError(t, err)
		return h
	}
	// Taking a host from an agent needs the device's serial to be Apple-attested, as an ADE or OTA enrollment's is.
	attested := fleet.WithMDMAppleSerialAttested(true)
	mdmCheckin := func(t *testing.T, udid, serial string) {
		require.NoError(t, ds.MDMAppleUpsertHost(ctx, &fleet.Host{
			UUID: udid, HardwareSerial: serial, HardwareModel: "MacBookPro18,3", Platform: "darwin",
		}, fleet.PersonalEnrollmentTypeNone, attested))
	}
	type hostRow struct {
		UUID          string  `db:"uuid"`
		OsqueryHostID *string `db:"osquery_host_id"`
		OrbitNodeKey  *string `db:"orbit_node_key"`
		NodeKey       *string `db:"node_key"`
		TeamID        *uint   `db:"team_id"`
		DeviceTokens  int     `db:"device_tokens"`
	}
	load := func(t *testing.T, hostID uint) hostRow {
		var row hostRow
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &row, `
				SELECT uuid, osquery_host_id, orbit_node_key, node_key, team_id,
					(SELECT COUNT(*) FROM host_device_auth WHERE host_id = h.id) AS device_tokens
				FROM hosts h WHERE id = ?`, hostID)
		})
		return row
	}
	requireTaken := func(t *testing.T, row hostRow, udid string) {
		t.Helper()
		require.Equal(t, udid, row.UUID)
		require.Equal(t, &udid, row.OsqueryHostID)
		require.Nil(t, row.OrbitNodeKey)
		require.Nil(t, row.NodeKey)
		require.Zero(t, row.DeviceTokens)
	}

	t.Run("agent enrolled with the device's serial and another UUID", func(t *testing.T) {
		serial, agentUUID, udid := "SERIAL-"+uuid.NewString()[:8], uuid.NewString(), uuid.NewString()
		agent := agentEnroll(t, agentUUID, "", serial)
		require.NoError(t, ds.SetOrUpdateDeviceAuthToken(ctx, agent.ID, uuid.NewString()))
		// what an agent request in flight, or a cached host, holds when the device takes the host
		stale, err := ds.Host(ctx, agent.ID)
		require.NoError(t, err)
		require.NotNil(t, stale.OrbitNodeKey)

		mdmCheckin(t, udid, serial)
		row := load(t, agent.ID)
		requireTaken(t, row, udid)
		require.Equal(t, &agentFleet.ID, row.TeamID, "manual enrollment keeps the host's fleet")

		// Saving it afterwards doesn't bring back the agent's UUID or node keys.
		stale.Hostname = "stale-save"
		require.NoError(t, ds.UpdateHost(ctx, stale))
		requireTaken(t, load(t, agent.ID), udid)
		saved, err := ds.Host(ctx, agent.ID)
		require.NoError(t, err)
		require.NotEqual(t, "stale-save", saved.Hostname)

		// The agent enrolling again gets a host of its own and leaves the device's alone.
		again := agentEnroll(t, agentUUID, "", serial)
		require.NotEqual(t, agent.ID, again.ID)
		requireTaken(t, load(t, agent.ID), udid)
	})

	t.Run("agent enrolled with the device's UUID as its osquery identifier", func(t *testing.T) {
		serial, agentUUID, udid := "SERIAL-"+uuid.NewString()[:8], uuid.NewString(), uuid.NewString()
		agent := agentEnroll(t, agentUUID, udid, "")
		require.NoError(t, ds.SetOrUpdateDeviceAuthToken(ctx, agent.ID, uuid.NewString()))

		mdmCheckin(t, udid, serial)
		row := load(t, agent.ID)
		requireTaken(t, row, udid)
		require.Equal(t, &agentFleet.ID, row.TeamID, "manual enrollment keeps the host's fleet")

		// Once the device enrolls in MDM, the agent can't get the host back with the same identifier.
		host, err := ds.Host(ctx, agent.ID)
		require.NoError(t, err)
		nanoEnroll(t, ds, host, false)
		_, err = ds.EnrollOrbit(ctx,
			fleet.WithEnrollOrbitMDMEnabled(true),
			fleet.WithEnrollOrbitHostInfo(fleet.OrbitHostInfo{HardwareUUID: agentUUID, OsqueryIdentifier: udid, Platform: "darwin"}),
			fleet.WithEnrollOrbitNodeKey(uuid.NewString()),
		)
		var rejected *fleet.EnrollmentRejectedError
		require.ErrorAs(t, err, &rejected)
		require.Equal(t, fleet.EnrollmentRejectedUUIDOfAnotherMDMHost, rejected.Reason)
		require.Equal(t, &agent.ID, rejected.HostID)
		_, err = ds.EnrollOsquery(ctx,
			fleet.WithEnrollOsqueryMDMEnabled(true),
			fleet.WithEnrollOsqueryHostID(udid),
			fleet.WithEnrollOsqueryHardwareUUID(agentUUID),
			fleet.WithEnrollOsqueryNodeKey(uuid.NewString()),
		)
		require.ErrorAs(t, err, &rejected)
		requireTaken(t, load(t, agent.ID), udid)

		// the device's own fleetd still enrolls
		own := agentEnroll(t, udid, "", serial)
		require.Equal(t, agent.ID, own.ID)
	})

	t.Run("what the agent reported is cleared", func(t *testing.T) {
		serial, udid := "SERIAL-"+uuid.NewString()[:8], uuid.NewString()
		agent := agentEnroll(t, uuid.NewString(), "", serial)
		dynamic, err := ds.NewLabel(ctx, &fleet.Label{Name: "dynamic-" + uuid.NewString()[:8], Query: "SELECT 1"})
		require.NoError(t, err)
		reported := time.Now().UTC().Truncate(time.Second)
		agentHost, err := ds.Host(ctx, agent.ID)
		require.NoError(t, err)
		require.NoError(t, ds.RecordLabelQueryExecutions(ctx, agentHost, map[uint]*bool{dynamic.ID: new(true)}, reported, false))
		_, err = ds.UpdateHostSoftware(ctx, agent.ID, []fleet.Software{{Name: "agent-app", Version: "1.0", Source: "apps"}})
		require.NoError(t, err)
		_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, &fleet.Host{ID: agent.ID, Platform: "darwin"}, "agent-key", "", nil)
		require.NoError(t, err)
		report, err := ds.NewQuery(ctx, &fleet.Query{Name: "report-" + uuid.NewString()[:8], Query: "SELECT 1", Saved: true, Logging: fleet.LoggingSnapshot})
		require.NoError(t, err)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO query_results (query_id, host_id, last_fetched) VALUES (?, ?, NOW())`, report.ID, agent.ID)
			return err
		})

		// the device is an iPhone, whatever platform the agent reported
		require.NoError(t, ds.MDMAppleUpsertHost(ctx, &fleet.Host{
			UUID: udid, HardwareSerial: serial, HardwareModel: "iPhone14,5", Platform: "ios",
		}, fleet.PersonalEnrollmentTypeNone, attested))
		requireTaken(t, load(t, agent.ID), udid)

		count := func(stmt string) int {
			var n int
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error { return sqlx.GetContext(ctx, q, &n, stmt, agent.ID) })
			return n
		}
		require.Zero(t, count(`SELECT COUNT(*) FROM host_software WHERE host_id = ?`))
		require.Zero(t, count(`SELECT COUNT(*) FROM host_disk_encryption_keys WHERE host_id = ?`))
		require.Zero(t, count(`SELECT COUNT(*) FROM query_results WHERE host_id = ?`))
		var labels []string
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &labels,
				`SELECT l.name FROM label_membership lm JOIN labels l ON l.id = lm.label_id WHERE lm.host_id = ? ORDER BY l.name`, agent.ID)
		})
		require.Equal(t, []string{fleet.BuiltinLabelNameAllHosts, fleet.BuiltinLabelIOS}, labels)
		host, err := ds.Host(ctx, agent.ID)
		require.NoError(t, err)
		require.True(t, host.LabelUpdatedAt.Before(reported))
		require.True(t, host.PolicyUpdatedAt.Before(reported))
	})

	t.Run("agent with a host identity certificate", func(t *testing.T) {
		serial, agentUUID, udid := "SERIAL-"+uuid.NewString()[:8], uuid.NewString(), uuid.NewString()
		agent := agentEnroll(t, agentUUID, "", serial)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			res, err := q.ExecContext(ctx, `INSERT INTO host_identity_scep_serials () VALUES ()`)
			if err != nil {
				return err
			}
			certSerial, err := res.LastInsertId()
			if err != nil {
				return err
			}
			_, err = q.ExecContext(ctx, `
				INSERT INTO host_identity_scep_certificates (serial, host_id, name, not_valid_before, not_valid_after, certificate_pem, public_key_raw)
				VALUES (?, ?, ?, ?, ?, ?, ?)`,
				certSerial, agent.ID, agentUUID, time.Now().Add(-time.Hour), time.Now().Add(24*time.Hour), "-----BEGIN CERTIFICATE-----", []byte{0x04})
			return err
		})

		mdmCheckin(t, udid, serial)
		requireTaken(t, load(t, agent.ID), udid)
		var unrevoked int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &unrevoked,
				`SELECT COUNT(*) FROM host_identity_scep_certificates WHERE host_id = ? AND revoked = 0`, agent.ID)
		})
		require.Zero(t, unrevoked)

		// the device's own fleetd enrolls without the agent's certificate
		own := agentEnroll(t, udid, "", serial)
		require.Equal(t, agent.ID, own.ID)
	})

	t.Run("device presenting another machine's osquery identifier", func(t *testing.T) {
		// fleetd that uses an instance ID as its osquery identifier, on another machine
		instanceID, victimSerial := uuid.NewString(), "SERIAL-"+uuid.NewString()[:8]
		victim := agentEnroll(t, uuid.NewString(), instanceID, victimSerial)
		before := load(t, victim.ID)
		var conflict *fleet.ConflictError

		// an attested device with its own serial presents the instance ID as its UDID
		deviceSerial := "SERIAL-" + uuid.NewString()[:8]
		require.ErrorAs(t, ds.RejectAppleMDMCheckin(ctx, instanceID, deviceSerial, false, true), &conflict)
		err := ds.MDMAppleUpsertHost(ctx, &fleet.Host{
			UUID: instanceID, HardwareSerial: deviceSerial, HardwareModel: "MacBookPro18,3", Platform: "darwin",
		}, fleet.PersonalEnrollmentTypeNone, attested)
		require.ErrorAs(t, err, &conflict)
		_, err = ds.IngestMDMAppleDeviceFromOTAEnrollment(ctx, &abFleet.ID, "",
			fleet.MDMAppleMachineInfo{UDID: instanceID, Serial: deviceSerial, Product: "MacBookPro18,3"}, fleet.PersonalEnrollmentTypeNone, attested)
		require.ErrorAs(t, err, &conflict)
		require.Equal(t, before, load(t, victim.ID))
	})

	t.Run("device whose serial isn't attested", func(t *testing.T) {
		serial, agentUUID, udid := "SERIAL-"+uuid.NewString()[:8], uuid.NewString(), uuid.NewString()
		agent := agentEnroll(t, agentUUID, "", serial)
		before := load(t, agent.ID)
		var conflict *fleet.ConflictError

		require.ErrorAs(t, ds.RejectAppleMDMCheckin(ctx, udid, serial, false, false), &conflict)
		require.NoError(t, ds.RejectAppleMDMCheckin(ctx, udid, serial, false, true))
		err := ds.MDMAppleUpsertHost(ctx, &fleet.Host{
			UUID: udid, HardwareSerial: serial, HardwareModel: "MacBookPro18,3", Platform: "darwin",
		}, fleet.PersonalEnrollmentTypeNone)
		require.ErrorAs(t, err, &conflict)
		_, err = ds.IngestMDMAppleDeviceFromOTAEnrollment(ctx, &abFleet.ID, "",
			fleet.MDMAppleMachineInfo{UDID: udid, Serial: serial, Product: "MacBookPro18,3"}, fleet.PersonalEnrollmentTypeNone)
		require.ErrorAs(t, err, &conflict)
		require.Equal(t, before, load(t, agent.ID))
	})

	t.Run("assigned in Apple Business", func(t *testing.T) {
		serial, udid := "SERIAL-"+uuid.NewString()[:8], uuid.NewString()
		agent := agentEnroll(t, uuid.NewString(), "", serial)
		tok, err := ds.InsertABMToken(ctx, &fleet.ABMToken{
			OrganizationName: uuid.NewString(), EncryptedToken: []byte(uuid.NewString()), RenewAt: time.Now().Add(24 * time.Hour),
			MacOSDefaultTeamID: &abFleet.ID,
		})
		require.NoError(t, err)
		require.NoError(t, ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*agent}, tok.ID, map[uint]time.Time{}))

		mdmCheckin(t, udid, serial)
		row := load(t, agent.ID)
		requireTaken(t, row, udid)
		require.Equal(t, &abFleet.ID, row.TeamID)
	})

	t.Run("agent enrolled without a UUID", func(t *testing.T) {
		serial, udid := "SERIAL-"+uuid.NewString()[:8], uuid.NewString()
		agent, err := ds.EnrollOsquery(ctx,
			fleet.WithEnrollOsqueryMDMEnabled(true),
			fleet.WithEnrollOsqueryHostID(uuid.NewString()),
			fleet.WithEnrollOsqueryHardwareSerial(serial),
			fleet.WithEnrollOsqueryNodeKey(uuid.NewString()),
		)
		require.NoError(t, err)
		require.Empty(t, agent.UUID)
		// as osquery's first detail results report it
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE hosts SET platform = 'darwin' WHERE id = ?`, agent.ID)
			return err
		})

		mdmCheckin(t, udid, serial)
		requireTaken(t, load(t, agent.ID), udid)
	})

	otaEnroll := func(t *testing.T, udid, serial string, teamID *uint) {
		_, err := ds.IngestMDMAppleDeviceFromOTAEnrollment(ctx, teamID, "",
			fleet.MDMAppleMachineInfo{UDID: udid, Serial: serial, Product: "MacBookPro18,3"}, fleet.PersonalEnrollmentTypeNone, attested)
		require.NoError(t, err)
	}

	t.Run("profile-based enrollment over an agent matched by identifier", func(t *testing.T) {
		// the agent reported the device's UDID as its osquery identifier, and no serial
		serial, udid := "SERIAL-"+uuid.NewString()[:8], uuid.NewString()
		agent := agentEnroll(t, uuid.NewString(), udid, "")

		otaEnroll(t, udid, serial, &abFleet.ID)
		mdmCheckin(t, udid, serial)
		row := load(t, agent.ID)
		requireTaken(t, row, udid)
		require.Equal(t, &abFleet.ID, row.TeamID)
		var hosts []uint
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &hosts, `SELECT id FROM hosts WHERE uuid = ? OR hardware_serial = ?`, udid, serial)
		})
		require.Equal(t, []uint{agent.ID}, hosts, "one host for the device")
	})

	t.Run("profile-based enrollment", func(t *testing.T) {
		serial, agentUUID, udid := "SERIAL-"+uuid.NewString()[:8], uuid.NewString(), uuid.NewString()
		agent := agentEnroll(t, agentUUID, "", serial)
		require.NoError(t, ds.SetOrUpdateDeviceAuthToken(ctx, agent.ID, uuid.NewString()))

		otaEnroll(t, udid, serial, &abFleet.ID)
		row := load(t, agent.ID)
		requireTaken(t, row, udid)
		require.Equal(t, &abFleet.ID, row.TeamID, "the enroll secret's fleet")

		// the device's first check-in after it lands on the same host
		mdmCheckin(t, udid, serial)
		requireTaken(t, load(t, agent.ID), udid)
	})

	t.Run("fleetd that enrolled first on the device keeps the host", func(t *testing.T) {
		for name, osqueryIdentifier := range map[string]string{"hardware UUID": "", "instance ID": uuid.NewString()} {
			t.Run(name, func(t *testing.T) {
				serial, udid := "SERIAL-"+uuid.NewString()[:8], uuid.NewString()
				agent := agentEnroll(t, udid, osqueryIdentifier, serial)
				before := load(t, agent.ID)

				otaEnroll(t, udid, serial, &abFleet.ID)
				mdmCheckin(t, udid, serial)
				after := load(t, agent.ID)
				require.Equal(t, before.OsqueryHostID, after.OsqueryHostID)
				require.Equal(t, before.OrbitNodeKey, after.OrbitNodeKey)
				require.Equal(t, before.NodeKey, after.NodeKey)
				require.Equal(t, &agentFleet.ID, after.TeamID)
			})
		}

		// matched by serial, since the instance ID isn't the UDID, and only the letter case of the UUID differs
		t.Run("UUID in another letter case", func(t *testing.T) {
			serial, udid := "SERIAL-"+uuid.NewString()[:8], strings.ToUpper(uuid.NewString())
			agent := agentEnroll(t, strings.ToLower(udid), uuid.NewString(), serial)
			before := load(t, agent.ID)

			otaEnroll(t, udid, serial, &abFleet.ID)
			mdmCheckin(t, udid, serial)
			after := load(t, agent.ID)
			require.Equal(t, before.OsqueryHostID, after.OsqueryHostID)
			require.Equal(t, before.OrbitNodeKey, after.OrbitNodeKey)
			require.Equal(t, before.NodeKey, after.NodeKey)
			require.Equal(t, &agentFleet.ID, after.TeamID)
		})
	})
}

func testHostDEPAssignmentsDeviceFamily(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	tok, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "org1", EncryptedToken: []byte("token"), RenewAt: time.Now()})
	require.NoError(t, err)
	otherTok, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "org2", EncryptedToken: []byte("token"), RenewAt: time.Now()})
	require.NoError(t, err)

	newDEPHost := func(serial string, tokenID uint) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:       serial,
			HardwareSerial: serial,
			UUID:           "uuid-" + serial,
			OsqueryHostID:  new("osquery-" + serial),
			NodeKey:        new("nodekey-" + serial),
			Platform:       "darwin",
		})
		require.NoError(t, err)
		require.NoError(t, ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*h}, tokenID, nil))
		return h
	}
	tv := newDEPHost("tv1", tok.ID)
	mac := newDEPHost("mac1", tok.ID)
	otherTokenTV := newDEPHost("tv2", otherTok.ID)

	family := func(h *fleet.Host) *string {
		assignments, err := ds.GetHostDEPAssignmentsBySerial(ctx, h.HardwareSerial)
		require.NoError(t, err)
		require.Len(t, assignments, 1)
		byID, err := ds.GetHostDEPAssignment(ctx, h.ID)
		require.NoError(t, err)
		require.Equal(t, assignments[0].DeviceFamily, byID.DeviceFamily)
		require.Equal(t, assignments[0].DeviceFamily != nil && *assignments[0].DeviceFamily == fleet.DEPDeviceFamilyAppleTV, assignments[0].IsAppleTV())
		return assignments[0].DeviceFamily
	}
	require.Nil(t, family(tv))

	// only the token's own assignments are updated
	require.NoError(t, ds.SetHostDEPAssignmentsDeviceFamily(ctx, tok.ID, fleet.DEPDeviceFamilyAppleTV, []string{"tv1", "tv2", "unknown"}))
	require.NoError(t, ds.SetHostDEPAssignmentsDeviceFamily(ctx, tok.ID, "Mac", []string{"mac1"}))
	require.NoError(t, ds.SetHostDEPAssignmentsDeviceFamily(ctx, tok.ID, "Mac", nil))
	require.Equal(t, new(fleet.DEPDeviceFamilyAppleTV), family(tv))
	require.Equal(t, new("Mac"), family(mac))
	require.Nil(t, family(otherTokenTV))

	serials, err := ds.ListDEPSerialsWithDeviceFamily(ctx, fleet.DEPDeviceFamilyAppleTV, []string{"tv1", "tv2", "mac1", "unknown"})
	require.NoError(t, err)
	require.Equal(t, []string{"tv1"}, serials)
	serials, err = ds.ListDEPSerialsWithDeviceFamily(ctx, fleet.DEPDeviceFamilyAppleTV, nil)
	require.NoError(t, err)
	require.Empty(t, serials)

	// a later sync that re-creates the assignment keeps the device family
	require.NoError(t, ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*tv}, tok.ID, nil))
	require.Equal(t, new(fleet.DEPDeviceFamilyAppleTV), family(tv))

	// a device removed from Apple Business is no longer listed
	require.NoError(t, ds.DeleteHostDEPAssignments(ctx, tok.ID, []string{"tv1"}))
	serials, err = ds.ListDEPSerialsWithDeviceFamily(ctx, fleet.DEPDeviceFamilyAppleTV, []string{"tv1"})
	require.NoError(t, err)
	require.Empty(t, serials)
}

func testMDMAppleSetupAssistantTvOSProfileUUID(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	const org = "org1"
	_, err := ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: org, EncryptedToken: []byte("token"), RenewAt: time.Now()})
	require.NoError(t, err)
	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "tvos-profile-team"})
	require.NoError(t, err)

	for _, custom := range []bool{false, true} {
		for _, teamID := range []*uint{nil, &tm.ID} {
			t.Run(fmt.Sprintf("custom=%t team=%t", custom, teamID != nil), func(t *testing.T) {
				setMain := func(profileUUID string) {
					if custom {
						require.NoError(t, ds.SetMDMAppleSetupAssistantProfileUUID(ctx, teamID, profileUUID, org))
						return
					}
					require.NoError(t, ds.SetMDMAppleDefaultSetupAssistantProfileUUID(ctx, teamID, profileUUID, org))
				}

				// nothing registered for the token yet
				_, err := ds.GetMDMAppleSetupAssistantTvOSProfileUUID(ctx, teamID, custom, org)
				require.True(t, fleet.IsNotFound(err), err)

				if custom {
					_, err := ds.SetOrUpdateMDMAppleSetupAssistant(ctx, &fleet.MDMAppleSetupAssistant{
						TeamID: teamID, Name: "asst", Profile: json.RawMessage(`{"profile_name": "asst"}`),
					})
					require.NoError(t, err)
				}
				setMain("main-1")

				got, err := ds.GetMDMAppleSetupAssistantTvOSProfileUUID(ctx, teamID, custom, org)
				require.NoError(t, err)
				require.Nil(t, got)

				require.NoError(t, ds.SetMDMAppleSetupAssistantTvOSProfileUUID(ctx, teamID, custom, "main-1", "tvos-1", org))
				got, err = ds.GetMDMAppleSetupAssistantTvOSProfileUUID(ctx, teamID, custom, org)
				require.NoError(t, err)
				require.Equal(t, new("tvos-1"), got)

				// "same profile as everyone else" is distinct from "not worked out yet"
				require.NoError(t, ds.SetMDMAppleSetupAssistantTvOSProfileUUID(ctx, teamID, custom, "main-1", "", org))
				got, err = ds.GetMDMAppleSetupAssistantTvOSProfileUUID(ctx, teamID, custom, org)
				require.NoError(t, err)
				require.Equal(t, new(""), got)

				// re-registering the profile discards it
				setMain("main-2")
				got, err = ds.GetMDMAppleSetupAssistantTvOSProfileUUID(ctx, teamID, custom, org)
				require.NoError(t, err)
				require.Nil(t, got)

				// a value worked out from the replaced profile isn't stored
				for _, stale := range []string{"", "tvos-1"} {
					require.NoError(t, ds.SetMDMAppleSetupAssistantTvOSProfileUUID(ctx, teamID, custom, "main-1", stale, org))
					got, err = ds.GetMDMAppleSetupAssistantTvOSProfileUUID(ctx, teamID, custom, org)
					require.NoError(t, err)
					require.Nil(t, got)
				}

				require.NoError(t, ds.SetMDMAppleSetupAssistantTvOSProfileUUID(ctx, teamID, custom, "main-2", "tvos-2", org))
				got, err = ds.GetMDMAppleSetupAssistantTvOSProfileUUID(ctx, teamID, custom, org)
				require.NoError(t, err)
				require.Equal(t, new("tvos-2"), got)
			})
		}
	}
}

func testMDMAppleUpsertHostMacToTvOS(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	createBuiltinLabels(t, ds)

	labelNames := func(hostID uint) []string {
		labels, err := ds.ListLabelsForHost(ctx, hostID)
		require.NoError(t, err)
		names := make([]string, 0, len(labels))
		for _, l := range labels {
			names = append(names, l.Name)
		}
		return names
	}

	host := &fleet.Host{UUID: "tv-uuid", HardwareSerial: "tv-serial", HardwareModel: "AppleTV14,1", Platform: "darwin"}
	require.NoError(t, ds.MDMAppleUpsertHost(ctx, host, fleet.PersonalEnrollmentTypeNone))
	stored, err := ds.HostByIdentifier(ctx, "tv-serial")
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"All Hosts", "macOS"}, labelNames(stored.ID))

	host.Platform = "tvos"
	require.NoError(t, ds.MDMAppleUpsertHost(ctx, host, fleet.PersonalEnrollmentTypeNone))
	stored, err = ds.HostByIdentifier(ctx, "tv-serial")
	require.NoError(t, err)
	require.Equal(t, "tvos", stored.Platform)
	require.ElementsMatch(t, []string{"All Hosts", fleet.BuiltinLabelTvOS}, labelNames(stored.ID))
}

type appleStatusRollupRow struct {
	Status    string `db:"status"`
	FileVault string `db:"filevault_status"`
}

// readAppleStatusRollups returns the host_mdm_apple_profiles_status and host_mdm_apple_declarations_status rows keyed by host
// UUID, read directly from the tables (no reconcile).
func readAppleStatusRollups(t *testing.T, ds *Datastore) (profiles map[string]appleStatusRollupRow, decls map[string]string) {
	profiles, decls = map[string]appleStatusRollupRow{}, map[string]string{}
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		var profRows []struct {
			HostUUID string `db:"host_uuid"`
			appleStatusRollupRow
		}
		if err := sqlx.SelectContext(t.Context(), q, &profRows,
			`SELECT host_uuid, status, filevault_status FROM host_mdm_apple_profiles_status`); err != nil {
			return err
		}
		for _, r := range profRows {
			profiles[r.HostUUID] = r.appleStatusRollupRow
		}
		var declRows []struct {
			HostUUID string `db:"host_uuid"`
			Status   string `db:"status"`
		}
		if err := sqlx.SelectContext(t.Context(), q, &declRows,
			`SELECT host_uuid, status FROM host_mdm_apple_declarations_status`); err != nil {
			return err
		}
		for _, r := range declRows {
			decls[r.HostUUID] = r.Status
		}
		return nil
	})
	return profiles, decls
}

// testAppleMDMStatusRollups verifies that the per-host Apple profile and declaration status rollups are maintained
// INCREMENTALLY by the real write paths, with no reconcile.
func testAppleMDMStatusRollups(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	ds.testSynchronousAppleRollupDispatch = true
	t.Cleanup(func() { ds.testSynchronousAppleRollupDispatch = false })

	ac, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	setAppConfigDiskEncryptionForTest(ac, false)
	require.NoError(t, ds.SaveAppConfig(ctx, ac))

	newEnrolledMacHost := func(t *testing.T, name string) *fleet.Host {
		h := newTestHostWithPlatform(t, ds, name, "darwin", nil)
		nanoEnrollAndSetHostMDMData(t, ds, h, false)
		return h
	}
	profileStatus := func(t *testing.T, hostUUID string) (appleStatusRollupRow, bool) {
		profs, _ := readAppleStatusRollups(t, ds)
		r, ok := profs[hostUUID]
		return r, ok
	}
	declStatus := func(t *testing.T, hostUUID string) (string, bool) {
		_, decls := readAppleStatusRollups(t, ds)
		s, ok := decls[hostUUID]
		return s, ok
	}
	requireProfileStatus := func(t *testing.T, hostUUID string, status, filevault fleet.MDMDeliveryStatus) {
		t.Helper()
		got, ok := profileStatus(t, hostUUID)
		require.True(t, ok, "missing profiles rollup row")
		require.Equal(t, appleStatusRollupRow{Status: string(status), FileVault: string(filevault)}, got)
	}
	requireDeclStatus := func(t *testing.T, hostUUID string, status fleet.MDMDeliveryStatus) {
		t.Helper()
		got, ok := declStatus(t, hostUUID)
		require.True(t, ok, "missing declarations rollup row")
		require.Equal(t, string(status), got)
	}
	assertSummary := func(t *testing.T, expected fleet.MDMProfilesSummary) {
		t.Helper()
		ps, err := ds.GetMDMAppleProfilesSummary(ctx, nil)
		require.NoError(t, err)
		require.Equal(t, expected, *ps)
	}
	newProfile := func(t *testing.T, name string) *fleet.MDMAppleConfigProfile {
		p, err := ds.NewMDMAppleConfigProfile(ctx, *configProfileForTest(t, name, "com.test."+name, uuid.NewString()), nil)
		require.NoError(t, err)
		return p
	}
	ack := func(t *testing.T, h *fleet.Host, p *fleet.MDMAppleConfigProfile, op fleet.MDMOperationType, status fleet.MDMDeliveryStatus) {
		// upsertHostCPs stores an empty command_uuid, which is what the ack matches on.
		require.NoError(t, ds.UpdateOrDeleteHostMDMAppleProfile(ctx, &fleet.HostMDMAppleProfile{
			HostUUID: h.UUID, ProfileUUID: p.ProfileUUID, OperationType: op, Status: &status,
		}))
	}

	hostA := newEnrolledMacHost(t, "rollup-a")
	hostB := newEnrolledMacHost(t, "rollup-b")
	p1 := newProfile(t, "p1")
	p2 := newProfile(t, "p2")
	const none = fleet.MDMDeliveryStatus("")

	// 1) BulkUpsertMDMAppleHostProfiles: hostA pending, hostB verified.
	upsertHostCPs([]*fleet.Host{hostA}, []*fleet.MDMAppleConfigProfile{p1}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryPending, ctx, ds, t)
	upsertHostCPs([]*fleet.Host{hostB}, []*fleet.MDMAppleConfigProfile{p1}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryVerified, ctx, ds, t)
	requireProfileStatus(t, hostA.UUID, fleet.MDMDeliveryPending, none)
	requireProfileStatus(t, hostB.UUID, fleet.MDMDeliveryVerified, none)
	assertSummary(t, fleet.MDMProfilesSummary{Pending: 1, Verified: 1})

	// 2) Device ack (UpdateOrDeleteHostMDMAppleProfile) moves hostA to verifying.
	ack(t, hostA, p1, fleet.MDMOperationTypeInstall, fleet.MDMDeliveryVerifying)
	requireProfileStatus(t, hostA.UUID, fleet.MDMDeliveryVerifying, none)
	assertSummary(t, fleet.MDMProfilesSummary{Verifying: 1, Verified: 1})

	// 3) The FileVault profile lands in its own bucket and leaves the other-profiles bucket alone.
	fv := &fleet.MDMAppleConfigProfile{ProfileUUID: "a" + uuid.NewString(), Identifier: mobileconfig.FleetFileVaultPayloadIdentifier, Name: "FileVault"}
	upsertHostCPs([]*fleet.Host{hostB}, []*fleet.MDMAppleConfigProfile{fv}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryFailed, ctx, ds, t)
	requireProfileStatus(t, hostB.UUID, fleet.MDMDeliveryVerified, fleet.MDMDeliveryFailed)

	// 4) Single resend (ResendHostMDMProfile) sets status NULL, which counts as pending.
	require.NoError(t, ds.ResendHostMDMProfile(ctx, hostB.UUID, p1.ProfileUUID))
	requireProfileStatus(t, hostB.UUID, fleet.MDMDeliveryPending, fleet.MDMDeliveryFailed)

	// 5) Batch resend (BatchResendMDMProfileToHosts, async dispatch): both hosts' failed p2 goes back to pending.
	upsertHostCPs([]*fleet.Host{hostA, hostB}, []*fleet.MDMAppleConfigProfile{p2}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryFailed, ctx, ds, t)
	requireProfileStatus(t, hostA.UUID, fleet.MDMDeliveryFailed, none)
	resent, err := ds.BatchResendMDMProfileToHosts(ctx, p2.ProfileUUID, fleet.BatchResendMDMProfileFilters{ProfileStatus: fleet.MDMDeliveryFailed})
	require.NoError(t, err)
	require.EqualValues(t, 2, resent)
	requireProfileStatus(t, hostA.UUID, fleet.MDMDeliveryPending, none)
	requireProfileStatus(t, hostB.UUID, fleet.MDMDeliveryPending, fleet.MDMDeliveryFailed)

	// 6) Deleting p2 (DeleteMDMAppleConfigProfile, async dispatch) drops its unsent rows: hostA recomputes back to verifying.
	require.NoError(t, ds.DeleteMDMAppleConfigProfile(ctx, p2.ProfileUUID))
	requireProfileStatus(t, hostA.UUID, fleet.MDMDeliveryVerifying, none)

	// 7) Queued removal (QueueHostMDMAppleProfileRemoval) is pending; acking it deletes hostA's last row and its rollup row.
	require.NoError(t, ds.QueueHostMDMAppleProfileRemoval(ctx, hostA.UUID, p1.ProfileUUID))
	requireProfileStatus(t, hostA.UUID, fleet.MDMDeliveryPending, none)
	ack(t, hostA, p1, fleet.MDMOperationTypeRemove, fleet.MDMDeliveryVerified)
	_, ok := profileStatus(t, hostA.UUID)
	require.False(t, ok, "profiles rollup row should be removed with the host's last profile")

	// 8) Declarations (BulkUpsertMDMAppleHostDeclarations); the reserved OS updates declaration is excluded.
	decl, err := ds.NewMDMAppleDeclaration(ctx, declForTest("D1", "D1", "foo"), nil)
	require.NoError(t, err)
	declRow := func(h *fleet.Host, declUUID, name string, status fleet.MDMDeliveryStatus) *fleet.MDMAppleHostDeclaration {
		sum := md5.Sum([]byte(declUUID)) // nolint:gosec // test token only
		return &fleet.MDMAppleHostDeclaration{
			HostUUID: h.UUID, DeclarationUUID: declUUID, Name: name, Identifier: "id-" + name,
			Status: &status, OperationType: fleet.MDMOperationTypeInstall, Token: string(sum[:]),
		}
	}
	require.NoError(t, ds.BulkUpsertMDMAppleHostDeclarations(ctx, []*fleet.MDMAppleHostDeclaration{
		declRow(hostA, decl.DeclarationUUID, decl.Name, fleet.MDMDeliveryVerified),
		declRow(hostB, decl.DeclarationUUID, decl.Name, fleet.MDMDeliveryPending),
		declRow(hostB, "d"+uuid.NewString(), fleetmdm.FleetMacOSUpdatesProfileName, fleet.MDMDeliveryFailed),
	}))
	requireDeclStatus(t, hostA.UUID, fleet.MDMDeliveryVerified)
	requireDeclStatus(t, hostB.UUID, fleet.MDMDeliveryPending)

	// 9) SetHostMDMAppleDeclarationStatus and the declaration resend path.
	require.NoError(t, ds.SetHostMDMAppleDeclarationStatus(ctx, hostB.UUID, decl.DeclarationUUID, &fleet.MDMDeliveryVerified, "", nil))
	requireDeclStatus(t, hostB.UUID, fleet.MDMDeliveryVerified)
	require.NoError(t, ds.ResendHostMDMProfile(ctx, hostB.UUID, decl.DeclarationUUID))
	requireDeclStatus(t, hostB.UUID, fleet.MDMDeliveryPending)

	// 10) Deleting the declaration (DeleteMDMAppleDeclaration, async dispatch): hostA's verified row flips to a pending remove;
	// hostB's unsent (NULL) row is updated too, and the reserved declaration still doesn't count.
	require.NoError(t, ds.DeleteMDMAppleDeclaration(ctx, decl.DeclarationUUID))
	requireDeclStatus(t, hostA.UUID, fleet.MDMDeliveryPending)

	// 11) MDMTurnOff and DeleteHost remove both rollup rows.
	_, _, err = ds.MDMTurnOff(ctx, hostA.UUID)
	require.NoError(t, err)
	require.NoError(t, ds.DeleteHost(ctx, hostB.ID))
	profs, decls := readAppleStatusRollups(t, ds)
	for _, h := range []*fleet.Host{hostA, hostB} {
		require.NotContains(t, profs, h.UUID)
		require.NotContains(t, decls, h.UUID)
	}

	// 12) A reconcile over the incrementally maintained state changes nothing.
	hostC := newEnrolledMacHost(t, "rollup-c")
	upsertHostCPs([]*fleet.Host{hostC}, []*fleet.MDMAppleConfigProfile{p1}, fleet.MDMOperationTypeInstall, &fleet.MDMDeliveryFailed, ctx, ds, t)
	profsBefore, declsBefore := readAppleStatusRollups(t, ds)
	require.NoError(t, ds.ReconcileAppleMDMStatusRollups(ctx))
	profsAfter, declsAfter := readAppleStatusRollups(t, ds)
	require.Equal(t, profsBefore, profsAfter)
	require.Equal(t, declsBefore, declsAfter)

	// 13) The production async dispatch (goroutine, detached context) converges on its own.
	ds.testSynchronousAppleRollupDispatch = false
	resent, err = ds.BatchResendMDMProfileToHosts(ctx, p1.ProfileUUID, fleet.BatchResendMDMProfileFilters{ProfileStatus: fleet.MDMDeliveryFailed})
	require.NoError(t, err)
	require.EqualValues(t, 1, resent)
	require.Eventually(t, func() bool {
		r, ok := profileStatus(t, hostC.UUID)
		return ok && r.Status == string(fleet.MDMDeliveryPending)
	}, 10*time.Second, 100*time.Millisecond, "async rollup dispatch should converge without a reconcile")
}

// testAppleStatusRollupReconcileBatching verifies that ReconcileAppleMDMStatusRollups pages correctly: with a page size smaller
// than the host count, every host resolves to the right bucket and every orphan rollup row is removed.
func testAppleStatusRollupReconcileBatching(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	ds.testAppleStatusRollupReconcileBatchSize = 2
	t.Cleanup(func() { ds.testAppleStatusRollupReconcileBatchSize = 0 })

	// Seed source rows directly, bypassing the write paths that maintain the rollups.
	insertProfile := func(hostUUID, identifier string, status *fleet.MDMDeliveryStatus) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `
				INSERT INTO host_mdm_apple_profiles
					(host_uuid, profile_uuid, profile_identifier, command_uuid, checksum, operation_type, status)
				VALUES (?, ?, ?, ?, UNHEX(MD5(?)), 'install', ?)`,
				hostUUID, "a"+identifier, identifier, "cmd-"+hostUUID+identifier, identifier, status)
			return err
		})
	}
	insertDecl := func(hostUUID string, status *fleet.MDMDeliveryStatus) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `
				INSERT INTO host_mdm_apple_declarations
					(host_uuid, declaration_uuid, declaration_identifier, declaration_name, token, operation_type, status)
				VALUES (?, 'd1', 'id-d1', 'D1', UNHEX(MD5(?)), 'install', ?)`,
				hostUUID, hostUUID, status)
			return err
		})
	}
	fv := mobileconfig.FleetFileVaultPayloadIdentifier
	insertProfile("batch-host-a", "com.a", new(fleet.MDMDeliveryFailed))
	insertProfile("batch-host-b", "com.a", nil)
	insertProfile("batch-host-c", "com.a", new(fleet.MDMDeliveryVerifying))
	insertProfile("batch-host-c", fv, new(fleet.MDMDeliveryVerified))
	insertProfile("batch-host-d", "com.a", new(fleet.MDMDeliveryVerified))
	insertProfile("batch-host-e", fv, new(fleet.MDMDeliveryPending))
	insertDecl("batch-host-a", new(fleet.MDMDeliveryVerified))
	insertDecl("batch-host-b", new(fleet.MDMDeliveryFailed))
	insertDecl("batch-host-c", nil)

	// Seed orphan rollup rows: hosts with a rollup row but no source rows.
	for _, orphan := range []string{"batch-orphan-a", "batch-orphan-b", "batch-orphan-c"} {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			if _, err := q.ExecContext(ctx, `INSERT INTO host_mdm_apple_profiles_status (host_uuid, status) VALUES (?, 'verified')`, orphan); err != nil {
				return err
			}
			_, err := q.ExecContext(ctx, `INSERT INTO host_mdm_apple_declarations_status (host_uuid, status) VALUES (?, 'verified')`, orphan)
			return err
		})
	}

	require.NoError(t, ds.ReconcileAppleMDMStatusRollups(ctx))
	profs, decls := readAppleStatusRollups(t, ds)
	require.Equal(t, map[string]appleStatusRollupRow{
		"batch-host-a": {Status: "failed"},
		"batch-host-b": {Status: "pending"},
		"batch-host-c": {Status: "verifying", FileVault: "verified"},
		"batch-host-d": {Status: "verified"},
		"batch-host-e": {FileVault: "pending"},
	}, profs)
	require.Equal(t, map[string]string{
		"batch-host-a": "verified",
		"batch-host-b": "failed",
		"batch-host-c": "pending",
	}, decls)
}
