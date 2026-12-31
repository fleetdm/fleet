package mysql

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/md5" // nolint:gosec // used only to hash for efficient comparisons
	"database/sql"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/ee/pkg/hostidentity/types"
	"github.com/fleetdm/fleet/v4/pkg/optjson"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/mobileconfig"
	microsoft_mdm "github.com/fleetdm/fleet/v4/server/mdm/microsoft"
	"github.com/fleetdm/fleet/v4/server/mdm/microsoft/syncml"
	"github.com/fleetdm/fleet/v4/server/platform/endpointer"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/service"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMDMWindows(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"TestDeleteMDMWindowsConfigProfileWithPolicyAutomation", testDeleteMDMWindowsConfigProfileWithPolicyAutomation},
		{"TestMDMWindowsEnrolledDevices", testMDMWindowsEnrolledDevice},
		{"TestMDMWindowsUnlinkedEnrollmentHardwareSerial", testMDMWindowsUnlinkedEnrollmentHardwareSerial},
		{"TestMDMWindowsEnrollmentZTDRegistrationID", testMDMWindowsEnrollmentZTDRegistrationID},
		{"TestMDMWindowsInsertCommandForHosts", testMDMWindowsInsertCommandForHosts},
		{"TestMDMWindowsBulkInsertCommands", testMDMWindowsBulkInsertCommands},
		{"TestMDMWindowsInsertCommandAndUpsertHostProfilesForHosts", testMDMWindowsInsertCommandAndUpsertHostProfilesForHosts},
		{"TestMDMWindowsGetPendingCommands", testMDMWindowsGetPendingCommands},
		{"TestMDMWindowsPendingCommandsDeliveryOrder", testMDMWindowsPendingCommandsDeliveryOrder},
		{"TestMDMWindowsGetESPReleaseAckStatus", testMDMWindowsGetESPReleaseAckStatus},
		{"TestMDMWindowsCommandResults", testMDMWindowsCommandResults},
		{"TestMDMWindowsCommandResultsWithPendingResult", testMDMWindowsCommandResultsWithPendingResult},
		{"TestMDMWindowsProfileManagement", testMDMWindowsProfileManagement},
		{"TestWindowsProfileRetryOnDeviceFailure", testWindowsProfileRetryOnDeviceFailure},
		{"TestMDMWindowsSaveResponseFailedProfileDetail", testSaveResponseFailedProfileDetail},
		{"TestMDMWindowsFailUndeliverableCommand", testMDMWindowsFailUndeliverableCommand},
		{"TestBulkOperationsMDMWindowsHostProfiles", testBulkOperationsMDMWindowsHostProfiles},
		{"TestBulkOperationsMDMWindowsHostProfilesBatch2", testBulkOperationsMDMWindowsHostProfilesBatch2},
		{"TestBulkOperationsMDMWindowsHostProfilesBatch3", testBulkOperationsMDMWindowsHostProfilesBatch3},
		{"TestGetMDMWindowsProfilesContents", testGetMDMWindowsProfilesContents},
		{"TestMDMWindowsConfigProfiles", testMDMWindowsConfigProfiles},
		{"TestMDMWindowsConfigProfilesWithFleetVars", testMDMWindowsConfigProfilesWithFleetVars},
		{"TestSetOrReplaceMDMWindowsConfigProfile", testSetOrReplaceMDMWindowsConfigProfile},
		{"TestMDMWindowsDiskEncryption", testMDMWindowsDiskEncryption},
		{"TestMDMWindowsProfilesSummary", testMDMWindowsProfilesSummary},
		{"TestMDMWindowsProfilesSummaryEnumeration", testMDMWindowsProfilesSummaryEnumeration},
		{"TestWindowsProfilesStatusRollup", testWindowsProfilesStatusRollup},
		{"TestWindowsProfilesStatusReconcileBatching", testWindowsProfilesStatusReconcileBatching},
		{"TestBatchSetMDMWindowsProfiles", testBatchSetMDMWindowsProfiles},
		{"TestMDMWindowsProfileLabels", testMDMWindowsProfileLabels},
		{"NewMDMWindowsConfigProfileSoftwareUpdateTracking", testNewMDMWindowsConfigProfileSoftwareUpdateTracking},
		{"TestUpdateMDMWindowsConfigProfile", testUpdateMDMWindowsConfigProfile},
		{"TestMDMWindowsProfileLabelsCombined", testMDMWindowsProfileLabelsCombined},
		{"TestMDMWindowsSaveResponse", testSaveResponse},
		{"TestMDMWindowsReset", testMDMWindowsReset},
		{"TestMDMWindowsUserChannelRejection", testUserChannelRejection},
		{"TestMDMWindowsEnrollmentAccountSID", testMDMWindowsEnrollmentAccountSID},
		{"TestSetMDMWindowsProfilesWithVariables", testSetMDMWindowsProfilesWithVariables},
		{"TestWindowsMDMManagedSCEPCertificates", testWindowsMDMManagedSCEPCertificates},
		{"TestGetWindowsMDMCommandsForResending", testGetWindowsMDMCommandsForResending},
		{"TestResendWindowsMDMCommand", testResendWindowsMDMCommand},
		{"TestMDMWindowsEnrollSecretPolicySentSinceDelete", testMDMWindowsEnrollSecretPolicySentSinceDelete},
		{"TestMDMWindowsGetCommandAttempts", testMDMWindowsGetCommandAttempts},
		{"TestDeleteProfileLocURIProtection", testDeleteProfileLocURIProtection},
		{"TestEditProfileDeletesRemovedLocURIs", testEditProfileDeletesRemovedLocURIs},
		{"TestWindowsMDMProfilePriorContentRetention", testWindowsMDMProfilePriorContentRetention},
		{"TestWindowsMDMProfilePriorContentFallbackAndGC", testWindowsMDMProfilePriorContentFallbackAndGC},
		{"TestBatchDeleteMultipleWindowsProfiles", testBatchDeleteMultipleWindowsProfiles},
		{"TestDeleteWindowsProfileByTeamAndNameRetainsContent", testDeleteWindowsProfileByTeamAndNameRetainsContent},
		{"TestMDMWindowsUnenrollCleansUpProfiles", testMDMWindowsUnenrollCleansUpProfiles},
		{"TestWindowsMDMGlobalDisableBlocksReconciler", testWindowsMDMGlobalDisableBlocksReconciler},
		{"TestMDMWindowsAwaitingConfigurationCAS", testMDMWindowsAwaitingConfigurationCAS},
		{"TestMDMWindowsGetHostConfigState", testMDMWindowsGetHostConfigState},
		{"TestMDMWindowsPollScheduleRelaxed", testMDMWindowsPollScheduleRelaxed},
		{"TestMDMWindowsHasSetupExperienceItems", testMDMWindowsHasSetupExperienceItems},
		{"TestMDMWindowsProfilesToRemoveSkipsOrphanedHosts", testMDMWindowsProfilesToRemoveSkipsOrphanedHosts},
		{"TestWindowsPerHostReconcileLoaders", testWindowsPerHostReconcileLoaders},
		{"TestReconcileWindowsProfilesDuplicateHostUUID", testReconcileWindowsProfilesDuplicateHostUUID},
		{"TestMDMWindowsInsertCommandSkipsUnenrolledHosts", testMDMWindowsInsertCommandSkipsUnenrolledHosts},
		{"TestCleanupWindowsMDMCommandQueue", testCleanupWindowsMDMCommandQueue},
		{"TestCleanupStaleMDMWindowsEnrollments", testCleanupStaleMDMWindowsEnrollments},
		{"TestCleanupStaleMDMWindowsEnrollmentsAfterHostDelete", testCleanupStaleMDMWindowsEnrollmentsAfterHostDelete},
		{"TestCleanupMDMWindowsCommandHistory", testCleanupMDMWindowsCommandHistory},
		{"TestMDMWindowsGetUnlinkedEnrolledDeviceWithDeviceName", testMDMWindowsGetUnlinkedEnrolledDeviceWithDeviceName},
		{"TestMDMWindowsConflictingEnrollmentHardwareID", testMDMWindowsConflictingEnrollmentHardwareID},
		{"TestWindowsHostLiteByHardwareSerial", testWindowsHostLiteByHardwareSerial},
		{"TestWindowsHostLiteByUUID", testWindowsHostLiteByUUID},
		{"TestMDMWindowsClaimEnrolledActivity", testMDMWindowsClaimEnrolledActivity},
		{"TestMDMWindowsSetEnrollmentFleetdPresent", testMDMWindowsSetEnrollmentFleetdPresent},
		{"TestUpdateMDMWindowsEnrollmentsHostUUIDLiveHostGuard", testUpdateMDMWindowsEnrollmentsHostUUIDLiveHostGuard},
		{"TestWindowsEnrollmentDefaultFleet", testWindowsEnrollmentDefaultFleet},
		{"TestMDMWindowsDeleteEnrolledDeviceOnReenrollmentReturnsHostUUID", testMDMWindowsDeleteEnrolledDeviceOnReenrollmentReturnsHostUUID},
		{"TestWindowsSCEPStatusProbeQueuedOnAck", testWindowsSCEPStatusProbeQueuedOnAck},
		{"TestWindowsSCEPStatusProbeRepeatedAck", testWindowsSCEPStatusProbeRepeatedAck},
		{"TestApplyWindowsSCEPStatusProbeResults", testApplyWindowsSCEPStatusProbeResults},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)

			c.fn(t, ds)
		})
	}
}

func testMDMWindowsEnrolledDevice(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	enrolledDevice := &fleet.MDMWindowsEnrolledDevice{
		MDMDeviceID:            uuid.New().String(),
		MDMHardwareID:          uuid.New().String() + uuid.New().String(),
		MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
		MDMDeviceType:          "CIMClient_Windows",
		MDMDeviceName:          "DESKTOP-1C3ARC1",
		MDMEnrollType:          "ProgrammaticEnrollment",
		MDMEnrollUserID:        "",
		MDMEnrollProtoVersion:  "5.0",
		MDMEnrollClientVersion: "10.0.19045.2965",
		MDMNotInOOBE:           false,
	}

	err := ds.MDMWindowsInsertEnrolledDevice(ctx, enrolledDevice)
	require.NoError(t, err)

	// inserting a device again doesn't trow an error
	err = ds.MDMWindowsInsertEnrolledDevice(ctx, enrolledDevice)
	require.NoError(t, err)

	gotEnrolledDevice, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, enrolledDevice.MDMDeviceID)
	require.NoError(t, err)
	require.NotZero(t, gotEnrolledDevice.CreatedAt)
	require.Equal(t, enrolledDevice.MDMDeviceID, gotEnrolledDevice.MDMDeviceID)
	require.Equal(t, enrolledDevice.MDMHardwareID, gotEnrolledDevice.MDMHardwareID)
	require.Equal(t, fleet.WindowsMDMAwaitingConfigurationNone, gotEnrolledDevice.AwaitingConfiguration)
	require.Nil(t, gotEnrolledDevice.AwaitingConfigurationAt)

	byHardwareID, err := ds.MDMWindowsGetEnrolledDeviceWithHardwareID(ctx, enrolledDevice.MDMHardwareID)
	require.NoError(t, err)
	require.Equal(t, gotEnrolledDevice, byHardwareID)

	// Only the first credentials write sticks, so two racing rekeys cannot both hand out a password.
	firstHash := []byte("0123456789abcdef")
	require.NoError(t, ds.MDMWindowsUpdateEnrolledDeviceCredentials(ctx, enrolledDevice.MDMDeviceID, firstHash))
	var conflict *fleet.ConflictError
	require.ErrorAs(t, ds.MDMWindowsUpdateEnrolledDeviceCredentials(ctx, enrolledDevice.MDMDeviceID, []byte("fedcba9876543210")), &conflict)
	gotEnrolledDevice, err = ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, enrolledDevice.MDMDeviceID)
	require.NoError(t, err)
	require.Equal(t, firstHash, *gotEnrolledDevice.CredentialsHash)

	_, err = ds.MDMWindowsDeleteEnrolledDeviceOnReenrollment(ctx, enrolledDevice.MDMHardwareID)
	require.NoError(t, err)

	var nfe fleet.NotFoundError
	_, err = ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, enrolledDevice.MDMDeviceID)
	require.ErrorAs(t, err, &nfe)
	_, err = ds.MDMWindowsGetEnrolledDeviceWithHardwareID(ctx, enrolledDevice.MDMHardwareID)
	require.ErrorAs(t, err, &nfe)

	_, err = ds.MDMWindowsDeleteEnrolledDeviceOnReenrollment(ctx, enrolledDevice.MDMHardwareID)
	require.ErrorAs(t, err, &nfe)

	// Test using device ID instead of hardware ID
	err = ds.MDMWindowsInsertEnrolledDevice(ctx, enrolledDevice)
	require.NoError(t, err)

	// inserting a device again doesn't trow an error
	err = ds.MDMWindowsInsertEnrolledDevice(ctx, enrolledDevice)
	require.NoError(t, err)

	gotEnrolledDevice, err = ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, enrolledDevice.MDMDeviceID)
	require.NoError(t, err)
	require.NotZero(t, gotEnrolledDevice.CreatedAt)
	require.Equal(t, enrolledDevice.MDMDeviceID, gotEnrolledDevice.MDMDeviceID)
	require.Equal(t, enrolledDevice.MDMHardwareID, gotEnrolledDevice.MDMHardwareID)
	require.Empty(t, gotEnrolledDevice.HostUUID)

	err = ds.MDMWindowsDeleteEnrolledDeviceWithDeviceID(ctx, enrolledDevice.MDMDeviceID)
	require.NoError(t, err)

	_, err = ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, enrolledDevice.MDMDeviceID)
	require.ErrorAs(t, err, &nfe)

	_, err = ds.MDMWindowsDeleteEnrolledDeviceOnReenrollment(ctx, enrolledDevice.MDMHardwareID)
	require.ErrorAs(t, err, &nfe)

	// Test that awaiting configuration is persisted and updated on upsert.
	now := time.Now().UTC()
	enrolledDevice.AwaitingConfiguration = fleet.WindowsMDMAwaitingConfigurationPending
	enrolledDevice.AwaitingConfigurationAt = &now
	err = ds.MDMWindowsInsertEnrolledDevice(ctx, enrolledDevice)
	require.NoError(t, err)

	gotEnrolledDevice, err = ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, enrolledDevice.MDMDeviceID)
	require.NoError(t, err)
	require.Equal(t, fleet.WindowsMDMAwaitingConfigurationPending, gotEnrolledDevice.AwaitingConfiguration)
	require.NotNil(t, gotEnrolledDevice.AwaitingConfigurationAt)

	// Re-enroll clears awaiting configuration via upsert.
	enrolledDevice.AwaitingConfiguration = fleet.WindowsMDMAwaitingConfigurationNone
	enrolledDevice.AwaitingConfigurationAt = nil
	err = ds.MDMWindowsInsertEnrolledDevice(ctx, enrolledDevice)
	require.NoError(t, err)

	gotEnrolledDevice, err = ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, enrolledDevice.MDMDeviceID)
	require.NoError(t, err)
	require.Equal(t, fleet.WindowsMDMAwaitingConfigurationNone, gotEnrolledDevice.AwaitingConfiguration)
	require.Nil(t, gotEnrolledDevice.AwaitingConfigurationAt)

	// Re-enrollment cleanup MUST cascade to host_mdm_windows_profiles,
	// setup_experience_status_results, and upcoming_activities for the host
	// UUID so a re-enrolled (re-Autopiloted, re-joined) device starts clean.
	host := test.NewHost(t, ds, "win-cleanup", "10.0.0.99", "win-cleanup-key", "win-cleanup-uuid", time.Now())
	host.Platform = "windows"
	require.NoError(t, ds.UpdateHost(ctx, host))

	cleanupDevice := &fleet.MDMWindowsEnrolledDevice{
		MDMDeviceID:            uuid.New().String(),
		MDMHardwareID:          uuid.New().String() + uuid.New().String(),
		MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
		MDMDeviceType:          "CIMClient_Windows",
		MDMDeviceName:          "DESKTOP-CLEANUP",
		MDMEnrollType:          "ProgrammaticEnrollment",
		MDMEnrollProtoVersion:  "5.0",
		MDMEnrollClientVersion: "10.0.19045.2965",
		MDMNotInOOBE:           false,
		HostUUID:               host.UUID,
		LinkedHostID:           &host.ID,
	}
	require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, cleanupDevice))

	// setup_experience_status_results.host_uuid is keyed by fleet.HostUUIDForSetupExperience; for Windows that's the
	// host's OsqueryHostID, NOT host.UUID. Insert with the production-shape key so this test would catch a regression
	// where cleanup deletes by host.UUID and silently misses real Windows rows.
	require.NotNil(t, host.OsqueryHostID, "test host must have OsqueryHostID set")
	seHostUUID := *host.OsqueryHostID

	profUUID := InsertWindowsProfileForTest(t, ds, 0)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		if _, err := q.ExecContext(ctx, `INSERT INTO host_mdm_windows_profiles
				(host_uuid, status, operation_type, command_uuid, profile_name, checksum, profile_uuid)
			VALUES (?, ?, ?, ?, ?, UNHEX(MD5('test')), ?)`,
			host.UUID, fleet.MDMDeliveryPending, fleet.MDMOperationTypeInstall, uuid.NewString(), "TestProfile", profUUID); err != nil {
			return err
		}
		if _, err := q.ExecContext(ctx, `INSERT INTO setup_experience_status_results
				(host_uuid, name, status) VALUES (?, ?, ?)`,
			seHostUUID, "TestApp", fleet.SetupExperienceStatusPending); err != nil {
			return err
		}
		_, err := q.ExecContext(ctx, `INSERT INTO upcoming_activities
				(host_id, activity_type, execution_id, payload) VALUES (?, ?, ?, ?)`,
			host.ID, "script", uuid.NewString(), `{}`)
		return err
	})

	// A managed local account escrowed under the outgoing enrollment. The password is kept, but the
	// per-enrollment flag must not survive, so the re-enrolled device is asked to create the account again.
	require.NoError(t, ds.SaveHostManagedLocalAccountFromEscrow(ctx, host.UUID, "WIN-PASS"))
	_, err = ds.SetMDMWindowsManagedLocalAccountEscrowed(ctx, host.UUID, true)
	require.NoError(t, err)

	// Sanity-check pre-population.
	var profCount, resultCount, activityCount int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		if err := sqlx.GetContext(ctx, q, &profCount,
			`SELECT COUNT(*) FROM host_mdm_windows_profiles WHERE host_uuid = ?`, host.UUID); err != nil {
			return err
		}
		if err := sqlx.GetContext(ctx, q, &resultCount,
			`SELECT COUNT(*) FROM setup_experience_status_results WHERE host_uuid = ?`, seHostUUID); err != nil {
			return err
		}
		return sqlx.GetContext(ctx, q, &activityCount,
			`SELECT COUNT(*) FROM upcoming_activities WHERE host_id = ?`, host.ID)
	})
	require.Equal(t, 1, profCount)
	require.Equal(t, 1, resultCount)
	require.Equal(t, 1, activityCount)

	// Run the re-enrollment cleanup.
	_, err = ds.MDMWindowsDeleteEnrolledDeviceOnReenrollment(ctx, cleanupDevice.MDMHardwareID)
	require.NoError(t, err)

	// All three related tables must be cleaned for this host.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		if err := sqlx.GetContext(ctx, q, &profCount,
			`SELECT COUNT(*) FROM host_mdm_windows_profiles WHERE host_uuid = ?`, host.UUID); err != nil {
			return err
		}
		if err := sqlx.GetContext(ctx, q, &resultCount,
			`SELECT COUNT(*) FROM setup_experience_status_results WHERE host_uuid = ?`, seHostUUID); err != nil {
			return err
		}
		return sqlx.GetContext(ctx, q, &activityCount,
			`SELECT COUNT(*) FROM upcoming_activities WHERE host_id = ?`, host.ID)
	})
	assert.Equal(t, 0, profCount, "host_mdm_windows_profiles must be cleaned on re-enrollment")
	assert.Equal(t, 0, resultCount,
		"setup_experience_status_results must be cleaned on re-enrollment, even when keyed by OsqueryHostID")
	assert.Equal(t, 0, activityCount, "upcoming_activities must be cleaned on re-enrollment via JOIN on hosts.uuid")

	// The managed-local-account flag lives on the deleted enrollment row, so the new enrollment starts
	// unprovisioned and the device is asked to create the account again. The password itself survives
	// on the host, as the only copy.
	var escrowedCount, passwordLen int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		if err := sqlx.GetContext(ctx, q, &escrowedCount,
			`SELECT COUNT(*) FROM mdm_windows_enrollments WHERE host_uuid = ? AND managed_local_account_escrowed = 1`,
			host.UUID); err != nil {
			return err
		}
		return sqlx.GetContext(ctx, q, &passwordLen,
			`SELECT LENGTH(encrypted_password) FROM host_managed_local_account_passwords WHERE host_uuid = ?`, host.UUID)
	})
	assert.Equal(t, 0, escrowedCount, "the managed local account flag must not survive re-enrollment")
	assert.Positive(t, passwordLen, "the escrowed password must survive re-enrollment")
}

func testMDMWindowsDiskEncryption(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	checkBitLockerSummary := func(t *testing.T, teamID *uint, expected fleet.MDMWindowsBitLockerSummary) {
		bls, err := ds.GetMDMWindowsBitLockerSummary(ctx, teamID)
		require.NoError(t, err)
		require.NotNil(t, bls)
		require.Equal(t, expected, *bls)
	}

	checkMDMProfilesSummary := func(t *testing.T, teamID *uint, expected fleet.MDMProfilesSummary) {
		require.NoError(t, ds.ReconcileWindowsProfilesStatus(ctx))
		ps, err := ds.GetMDMWindowsProfilesSummary(ctx, teamID)
		require.NoError(t, err)
		require.NotNil(t, ps)
		require.Equal(t, expected, *ps)
	}

	checkListHostsFilterOSSettings := func(t *testing.T, teamID *uint, status fleet.OSSettingsStatus, expectedIDs []uint) {
		gotHosts, err := ds.ListHosts(ctx, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{TeamFilter: teamID, OSSettingsFilter: status})
		require.NoError(t, err)
		require.Len(t, gotHosts, len(expectedIDs))
		for _, h := range gotHosts {
			require.Contains(t, expectedIDs, h.ID)
		}
	}

	checkListHostsFilterDiskEncryption := func(t *testing.T, teamID *uint, status fleet.DiskEncryptionStatus, expectedIDs []uint) {
		gotHosts, err := ds.ListHosts(ctx, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{TeamFilter: teamID, OSSettingsDiskEncryptionFilter: status})
		require.NoError(t, err)
		require.Len(t, gotHosts, len(expectedIDs), "status: %s", status)
		for _, h := range gotHosts {
			require.Contains(t, expectedIDs, h.ID)
		}

		count, err := ds.CountHosts(ctx, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{TeamFilter: teamID, OSSettingsDiskEncryptionFilter: status})
		require.NoError(t, err)
		require.Equal(t, len(expectedIDs), count, fmt.Sprintf("status: %s", status))
	}

	checkHostBitLockerStatus := func(t *testing.T, expected fleet.DiskEncryptionStatus, hostIDs []uint) {
		for _, id := range hostIDs {
			h, err := ds.Host(ctx, id)
			require.NoError(t, err)
			require.NotNil(t, h)
			mdmInfo, err := ds.GetHostMDM(ctx, id)
			require.NoError(t, err)
			require.NotNil(t, mdmInfo)
			bls, err := ds.GetMDMWindowsBitLockerStatus(ctx, h)
			require.NoError(t, err)
			require.NotNil(t, bls)
			require.NotNil(t, bls.Status)
			require.Equal(t, expected, *bls.Status)
		}
	}

	type hostIDsByDEStatus map[fleet.DiskEncryptionStatus][]uint
	type hostIDsByProfileStatus map[fleet.MDMDeliveryStatus][]uint

	expectedProfilesFromDE := func(expectedDE hostIDsByDEStatus) hostIDsByProfileStatus {
		expectedProfiles := make(hostIDsByProfileStatus)
		expectedProfiles[fleet.MDMDeliveryPending] = []uint{}
		for status, hostIDs := range expectedDE {
			switch status {
			case fleet.DiskEncryptionVerified:
				expectedProfiles[fleet.MDMDeliveryVerified] = hostIDs
			case fleet.DiskEncryptionVerifying:
				expectedProfiles[fleet.MDMDeliveryVerifying] = hostIDs
			case fleet.DiskEncryptionFailed:
				expectedProfiles[fleet.MDMDeliveryFailed] = hostIDs
			case fleet.DiskEncryptionEnforcing, fleet.DiskEncryptionRemovingEnforcement, fleet.DiskEncryptionActionRequired:
				expectedProfiles[fleet.MDMDeliveryPending] = append(expectedProfiles[fleet.MDMDeliveryPending], hostIDs...)
			}
		}
		return expectedProfiles
	}

	checkExpected := func(t *testing.T, teamID *uint, expectedDE hostIDsByDEStatus, expectedProfiles ...hostIDsByProfileStatus) {
		var ep hostIDsByProfileStatus
		switch len(expectedProfiles) {
		case 1:
			ep = expectedProfiles[0]
		case 0:
			ep = expectedProfilesFromDE(expectedDE)
		default:
			require.FailNow(t, "expectedProfiles must have length 0 or 1")
		}

		for _, status := range []fleet.DiskEncryptionStatus{
			fleet.DiskEncryptionVerified,
			fleet.DiskEncryptionVerifying,
			fleet.DiskEncryptionFailed,
			fleet.DiskEncryptionEnforcing,
			fleet.DiskEncryptionRemovingEnforcement,
			fleet.DiskEncryptionActionRequired,
		} {
			hostIDs, ok := expectedDE[status]
			if !ok {
				hostIDs = []uint{}
			}
			checkListHostsFilterDiskEncryption(t, teamID, status, hostIDs)
			checkHostBitLockerStatus(t, status, hostIDs)
		}

		checkBitLockerSummary(t, teamID, fleet.MDMWindowsBitLockerSummary{
			Verified:            uint(len(expectedDE[fleet.DiskEncryptionVerified])),
			Verifying:           uint(len(expectedDE[fleet.DiskEncryptionVerifying])),
			Failed:              uint(len(expectedDE[fleet.DiskEncryptionFailed])),
			Enforcing:           uint(len(expectedDE[fleet.DiskEncryptionEnforcing])),
			RemovingEnforcement: uint(len(expectedDE[fleet.DiskEncryptionRemovingEnforcement])),
			ActionRequired:      uint(len(expectedDE[fleet.DiskEncryptionActionRequired])),
		})

		checkMDMProfilesSummary(t, teamID, fleet.MDMProfilesSummary{
			Pending:   uint(len(ep[fleet.MDMDeliveryPending])),
			Failed:    uint(len(ep[fleet.MDMDeliveryFailed])),
			Verifying: uint(len(ep[fleet.MDMDeliveryVerifying])),
			Verified:  uint(len(ep[fleet.MDMDeliveryVerified])),
		})

		checkListHostsFilterOSSettings(t, teamID, fleet.OSSettingsVerified, ep[fleet.MDMDeliveryVerified])
		checkListHostsFilterOSSettings(t, teamID, fleet.OSSettingsVerifying, ep[fleet.MDMDeliveryVerifying])
		checkListHostsFilterOSSettings(t, teamID, fleet.OSSettingsFailed, ep[fleet.MDMDeliveryFailed])
		checkListHostsFilterOSSettings(t, teamID, fleet.OSSettingsPending, ep[fleet.MDMDeliveryPending])
	}

	updateHostDisks := func(t *testing.T, hostID uint, encrypted bool, updated_at time.Time) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			stmt := `UPDATE host_disks SET encrypted = ?, updated_at = ? where host_id = ?`
			_, err := q.ExecContext(ctx, stmt, encrypted, updated_at, hostID)
			return err
		})
	}

	setKeyUpdatedAt := func(t *testing.T, hostID uint, keyUpdatedAt time.Time) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			stmt := `UPDATE host_disk_encryption_keys SET updated_at = ? where host_id = ?`
			_, err := q.ExecContext(ctx, stmt, keyUpdatedAt, hostID)
			return err
		})
	}

	setProtectionStatus := func(t *testing.T, hostID uint, protectionStatus *int) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			stmt := `UPDATE host_disks SET bitlocker_protection_status = ? where host_id = ?`
			_, err := q.ExecContext(ctx, stmt, protectionStatus, hostID)
			return err
		})
	}

	upsertHostProfileStatus := func(t *testing.T, hostUUID string, profUUID string, status fleet.MDMDeliveryStatus) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			// Generate a command UUID for the profile
			commandUUID := "cmd-" + profUUID
			stmt := `INSERT INTO host_mdm_windows_profiles (host_uuid, profile_uuid, status, command_uuid) VALUES (?, ?, ?, ?) ON DUPLICATE KEY UPDATE status = ?`
			_, err := q.ExecContext(ctx, stmt, hostUUID, profUUID, status, commandUUID, status)
			return err
		})
	}

	cleanupHostProfiles := func(t *testing.T) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `DELETE FROM host_mdm_windows_profiles`)
			return err
		})
	}

	// Create some hosts
	var hosts []*fleet.Host
	for i := 0; i < 10; i++ {
		p := "windows"
		if i >= 5 {
			p = "darwin"
		}
		u := uuid.New().String()
		h, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			NodeKey:         &u,
			UUID:            u,
			Hostname:        u,
			Platform:        p,
		})
		require.NoError(t, err)
		require.NotNil(t, h)
		hosts = append(hosts, h)

		require.NoError(t, ds.SetOrUpdateMDMData(ctx, h.ID, false, true, "https://example.com", false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone))

		if p == "darwin" {
			nanoEnroll(t, ds, h, false)
		} else {
			windowsEnroll(t, ds, h)
		}
	}

	t.Run("Disk encryption disabled", func(t *testing.T) {
		ac, err := ds.AppConfig(ctx)
		require.NoError(t, err)
		setAppConfigDiskEncryptionForTest(ac, false)
		require.NoError(t, ds.SaveAppConfig(ctx, ac))
		ac, err = ds.AppConfig(ctx)
		require.NoError(t, err)
		require.False(t, ac.MDM.EnableDiskEncryption.Value)

		cleanupHostProfiles(t)

		checkExpected(t, nil, hostIDsByDEStatus{}) // no hosts are counted because disk encryption is not enabled
	})

	t.Run("Disk encryption enabled", func(t *testing.T) {
		ac, err := ds.AppConfig(ctx)
		require.NoError(t, err)
		setAppConfigDiskEncryptionForTest(ac, true)
		require.NoError(t, ds.SaveAppConfig(ctx, ac))
		ac, err = ds.AppConfig(ctx)
		require.NoError(t, err)
		require.True(t, ac.MDM.EnableDiskEncryption.Value)

		t.Run("Bitlocker enforcing-verifying-verified", func(t *testing.T) {
			// all windows hosts are counted as enforcing because they have not reported any disk encryption status yet
			checkExpected(t, nil, hostIDsByDEStatus{
				fleet.DiskEncryptionEnforcing: []uint{hosts[0].ID, hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID},
			})

			_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, hosts[0], "test-key", "", ptr.Bool(true))
			require.NoError(t, err)
			checkExpected(t, nil, hostIDsByDEStatus{
				// status is still pending because hosts_disks hasn't been updated yet
				fleet.DiskEncryptionEnforcing: []uint{hosts[0].ID, hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID},
			})

			require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, hosts[0].ID, true, nil))
			checkExpected(t, nil, hostIDsByDEStatus{
				fleet.DiskEncryptionVerified:  []uint{hosts[0].ID},
				fleet.DiskEncryptionEnforcing: []uint{hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID},
			})

			cases := []struct {
				name                       string
				hostDisksEncrypted         bool
				reportedAfterKey           bool
				expectedWithinGracePeriod  fleet.DiskEncryptionStatus
				expectedOutsideGracePeriod fleet.DiskEncryptionStatus
			}{
				{
					name:                       "encrypted reported after key",
					hostDisksEncrypted:         true,
					reportedAfterKey:           true,
					expectedWithinGracePeriod:  fleet.DiskEncryptionVerified,
					expectedOutsideGracePeriod: fleet.DiskEncryptionVerified,
				},
				{
					name:                       "encrypted reported before key",
					hostDisksEncrypted:         true,
					reportedAfterKey:           false,
					expectedWithinGracePeriod:  fleet.DiskEncryptionVerifying,
					expectedOutsideGracePeriod: fleet.DiskEncryptionVerifying,
				},
				{
					name:                       "not encrypted reported before key",
					hostDisksEncrypted:         false,
					reportedAfterKey:           false,
					expectedWithinGracePeriod:  fleet.DiskEncryptionEnforcing,
					expectedOutsideGracePeriod: fleet.DiskEncryptionEnforcing,
				},
				{
					name:                       "not encrypted reported after key",
					hostDisksEncrypted:         false,
					reportedAfterKey:           true,
					expectedWithinGracePeriod:  fleet.DiskEncryptionVerifying,
					expectedOutsideGracePeriod: fleet.DiskEncryptionEnforcing,
				},
			}

			testHostID := hosts[0].ID
			otherWindowsHostIDs := []uint{hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID}

			for _, c := range cases {
				t.Run(c.name, func(t *testing.T) {
					var keyUpdatedAt, hostDisksUpdatedAt time.Time

					t.Run("within grace period", func(t *testing.T) {
						expected := make(hostIDsByDEStatus)
						if c.expectedWithinGracePeriod == fleet.DiskEncryptionEnforcing {
							expected[fleet.DiskEncryptionEnforcing] = append([]uint{testHostID}, otherWindowsHostIDs...)
						} else {
							expected[c.expectedWithinGracePeriod] = []uint{testHostID}
							expected[fleet.DiskEncryptionEnforcing] = otherWindowsHostIDs
						}

						keyUpdatedAt = time.Now().Add(-10 * time.Minute)
						setKeyUpdatedAt(t, testHostID, keyUpdatedAt)

						if c.reportedAfterKey {
							hostDisksUpdatedAt = keyUpdatedAt.Add(5 * time.Minute)
						} else {
							hostDisksUpdatedAt = keyUpdatedAt.Add(-5 * time.Minute)
						}
						updateHostDisks(t, testHostID, c.hostDisksEncrypted, hostDisksUpdatedAt)

						checkExpected(t, nil, expected)
					})

					t.Run("outside grace period", func(t *testing.T) {
						expected := make(hostIDsByDEStatus)
						if c.expectedOutsideGracePeriod == fleet.DiskEncryptionEnforcing {
							expected[fleet.DiskEncryptionEnforcing] = append([]uint{testHostID}, otherWindowsHostIDs...)
						} else {
							expected[c.expectedOutsideGracePeriod] = []uint{testHostID}
							expected[fleet.DiskEncryptionEnforcing] = otherWindowsHostIDs
						}

						keyUpdatedAt = time.Now().Add(-2 * time.Hour)
						setKeyUpdatedAt(t, testHostID, keyUpdatedAt)

						if c.reportedAfterKey {
							hostDisksUpdatedAt = keyUpdatedAt.Add(5 * time.Minute)
						} else {
							hostDisksUpdatedAt = keyUpdatedAt.Add(-5 * time.Minute)
						}
						updateHostDisks(t, testHostID, c.hostDisksEncrypted, hostDisksUpdatedAt)

						checkExpected(t, nil, expected)
					})
				})
			}
		})

		// ensure hosts[0] is set to verified for the rest of the tests
		_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, hosts[0], "test-key", "", ptr.Bool(true))
		require.NoError(t, err)
		require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, hosts[0].ID, true, nil))
		checkExpected(t, nil, hostIDsByDEStatus{
			fleet.DiskEncryptionVerified:  []uint{hosts[0].ID},
			fleet.DiskEncryptionEnforcing: []uint{hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID},
		})

		t.Run("BitLocker failed status", func(t *testing.T) {
			// set hosts[1] to failed
			_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, hosts[1], "", "test-error", ptr.Bool(false))
			require.NoError(t, err)

			expected := hostIDsByDEStatus{
				fleet.DiskEncryptionVerified:  []uint{hosts[0].ID},
				fleet.DiskEncryptionFailed:    []uint{hosts[1].ID},
				fleet.DiskEncryptionEnforcing: []uint{hosts[2].ID, hosts[3].ID, hosts[4].ID},
			}

			checkExpected(t, nil, expected)

			// bitlocker failed status determines MDM aggregate status (profiles status is ignored)
			upsertHostProfileStatus(t, hosts[1].UUID, "some-windows-profile", fleet.MDMDeliveryFailed)
			checkExpected(t, nil, expected)
			upsertHostProfileStatus(t, hosts[1].UUID, "some-windows-profile", fleet.MDMDeliveryPending)
			checkExpected(t, nil, expected)
			upsertHostProfileStatus(t, hosts[1].UUID, "some-windows-profile", fleet.MDMDeliveryVerifying)
			checkExpected(t, nil, expected)
			upsertHostProfileStatus(t, hosts[1].UUID, "some-windows-profile", fleet.MDMDeliveryVerified)
			checkExpected(t, nil, expected)

			// profiles failed status determines MDM aggregate status (bitlocker status is ignored)
			upsertHostProfileStatus(t, hosts[0].UUID, "some-windows-profile", fleet.MDMDeliveryFailed)
			expectedProfiles := expectedProfilesFromDE(expected)
			expectedProfiles[fleet.MDMDeliveryFailed] = append(expectedProfiles[fleet.MDMDeliveryFailed], hosts[0].ID)
			expectedProfiles[fleet.MDMDeliveryVerified] = []uint{}
			checkExpected(t, nil, expected, expectedProfiles)

			cleanupHostProfiles(t)
		})

		t.Run("BitLocker profile status with PIN required", func(t *testing.T) {
			// Turn on Bitlocker requirement
			ac.MDM.RequireBitLockerPIN = optjson.SetBool(true)
			ac.MDM.WindowsSettings.RequireBitLockerPIN = optjson.SetBool(true)
			require.NoError(t, ds.SaveAppConfig(ctx, ac))
			ac, err = ds.AppConfig(ctx)
			require.NoError(t, err)
			require.True(t, ac.MDM.RequireBitLockerPIN.Value)

			// Expect that the host that would be "verified"
			// is now in "action required" status.
			// This will also verify that when filtering by profile status,
			// the "verified" host is now counted as "pending".
			expected := hostIDsByDEStatus{
				fleet.DiskEncryptionActionRequired: []uint{hosts[0].ID},
				fleet.DiskEncryptionFailed:         []uint{hosts[1].ID},
				fleet.DiskEncryptionEnforcing:      []uint{hosts[2].ID, hosts[3].ID, hosts[4].ID},
			}

			checkExpected(t, nil, expected)

			// A volume that is still encrypting has no PIN to create: Windows only offers PIN setup on a protected
			// volume, so that host is Fleet's work to finish rather than the end user's.
			keyUpdatedAt := time.Now().Add(-10 * time.Minute)
			setKeyUpdatedAt(t, hosts[0].ID, keyUpdatedAt)
			updateHostDisks(t, hosts[0].ID, false, keyUpdatedAt.Add(5*time.Minute))

			checkExpected(t, nil, hostIDsByDEStatus{
				fleet.DiskEncryptionFailed: []uint{hosts[1].ID},
				fleet.DiskEncryptionEnforcing: []uint{
					hosts[0].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID,
				},
			})

			// Back to the encrypted host the rest of this subtest was set up with, confirmed before going on.
			setKeyUpdatedAt(t, hosts[0].ID, time.Now().Add(-time.Minute))
			updateHostDisks(t, hosts[0].ID, true, time.Now())
			checkExpected(t, nil, expected)

			// Set the "tpm_pin_set" to true for the host that would be "verified"
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(ctx, `UPDATE host_disks SET tpm_pin_set = true WHERE host_id = ?`, hosts[0].ID)
				return err
			})

			expected = hostIDsByDEStatus{
				fleet.DiskEncryptionVerified:  []uint{hosts[0].ID},
				fleet.DiskEncryptionFailed:    []uint{hosts[1].ID},
				fleet.DiskEncryptionEnforcing: []uint{hosts[2].ID, hosts[3].ID, hosts[4].ID},
			}

			checkExpected(t, nil, expected)

			// Reset the "tpm_pin_set" to false for the host.
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(ctx, `UPDATE host_disks SET tpm_pin_set = false WHERE host_id = ?`, hosts[0].ID)
				return err
			})

			// Reset "RequireBitLockerPIN" to false
			ac.MDM.RequireBitLockerPIN = optjson.SetBool(false)
			ac.MDM.WindowsSettings.RequireBitLockerPIN = optjson.SetBool(false)
			require.NoError(t, ds.SaveAppConfig(ctx, ac))
			ac, err = ds.AppConfig(ctx)
			require.NoError(t, err)
			require.False(t, ac.MDM.RequireBitLockerPIN.Value)
		})

		t.Run("BitLocker team filtering", func(t *testing.T) {
			// Test team filtering
			team, err := ds.NewTeam(ctx, &fleet.Team{Name: "team"})
			require.NoError(t, err)

			tm, err := ds.TeamWithExtras(ctx, team.ID)
			require.NoError(t, err)
			require.NotNil(t, tm)
			require.False(t, tm.Config.MDM.EnableDiskEncryption) // disk encryption is not enabled for team

			// Transfer hosts[2] to the team
			require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{hosts[2].ID})))

			// Check the summary for the team
			checkExpected(t, &team.ID, hostIDsByDEStatus{}) // disk encryption is not enabled for team so hosts[2] is not counted

			// Check the summary for no team
			checkExpected(t, nil, hostIDsByDEStatus{
				fleet.DiskEncryptionVerified:  []uint{hosts[0].ID},
				fleet.DiskEncryptionFailed:    []uint{hosts[1].ID},
				fleet.DiskEncryptionEnforcing: []uint{hosts[3].ID, hosts[4].ID}, // hosts[2] is no longer included in the no team summary
			})

			// Enable disk encryption for the team
			setTeamMDMDiskEncryptionForTest(&tm.Config.MDM, true)
			tm, err = ds.SaveTeam(ctx, tm)
			require.NoError(t, err)
			require.NotNil(t, tm)
			require.True(t, tm.Config.MDM.EnableDiskEncryption)

			// Check the summary for the team
			checkExpected(t, &team.ID, hostIDsByDEStatus{
				fleet.DiskEncryptionEnforcing: []uint{hosts[2].ID}, // disk encryption is enabled for team so hosts[2] is counted
			})

			// Check the summary for no team (should be unchanged)
			checkExpected(t, nil, hostIDsByDEStatus{
				fleet.DiskEncryptionVerified:  []uint{hosts[0].ID},
				fleet.DiskEncryptionFailed:    []uint{hosts[1].ID},
				fleet.DiskEncryptionEnforcing: []uint{hosts[3].ID, hosts[4].ID},
			})
		})

		t.Run("BitLocker Windows server excluded", func(t *testing.T) {
			require.NoError(t, ds.SetOrUpdateMDMData(ctx,
				hosts[3].ID,
				true, // set is_server to true for hosts[3]
				true, "https://example.com", false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone))

			// Check Windows servers not counted
			checkExpected(t, nil, hostIDsByDEStatus{
				fleet.DiskEncryptionVerified:  []uint{hosts[0].ID},
				fleet.DiskEncryptionFailed:    []uint{hosts[1].ID},
				fleet.DiskEncryptionEnforcing: []uint{hosts[4].ID}, // hosts[3] is not counted
			})
		})

		t.Run("BitLocker host not connected to Fleet MDM has no status", func(t *testing.T) {
			h := test.NewHost(t, ds, "no-fleet-mdm", "", "no-fleet-mdm-key", uuid.NewString(), time.Now(), test.WithPlatform("windows"))
			t.Cleanup(func() { require.NoError(t, ds.DeleteHost(ctx, h.ID)) })
			requireNoStatus := func() {
				bls, err := ds.GetMDMWindowsBitLockerStatus(ctx, h)
				require.NoError(t, err)
				require.Nil(t, bls)
			}

			// no host_mdm row yet
			_, err := ds.GetHostMDM(ctx, h.ID)
			require.True(t, fleet.IsNotFound(err))
			requireNoStatus()

			// enrolled in a third-party MDM, so there is no Fleet enrollment row
			require.NoError(t, ds.SetOrUpdateMDMData(ctx, h.ID, false, true, "https://simplemdm.com", false, fleet.WellKnownMDMSimpleMDM, "",
				fleet.PersonalEnrollmentTypeNone))
			requireNoStatus()

			// the enrollment row alone is not enough when the host no longer reports an MDM
			windowsEnroll(t, ds, h)
			require.NoError(t, ds.SetOrUpdateMDMData(ctx, h.ID, false, false, "", false, "", "", fleet.PersonalEnrollmentTypeNone))
			requireNoStatus()

			require.NoError(t, ds.SetOrUpdateMDMData(ctx, h.ID, false, true, "https://example.com", false, fleet.WellKnownMDMFleet, "",
				fleet.PersonalEnrollmentTypeNone))
			checkHostBitLockerStatus(t, fleet.DiskEncryptionEnforcing, []uint{h.ID})
		})

		t.Run("OS settings filters include Windows and macOS hosts", func(t *testing.T) {
			// Make macOS host fail disk encryption
			require.NoError(t, ds.BulkUpsertMDMAppleHostProfiles(ctx, []*fleet.MDMAppleBulkUpsertHostProfilePayload{
				{
					HostUUID:          hosts[5].UUID,
					ProfileIdentifier: mobileconfig.FleetFileVaultPayloadIdentifier,
					ProfileName:       "Disk encryption",
					ProfileUUID:       "a" + uuid.NewString(),
					CommandUUID:       uuid.New().String(),
					OperationType:     fleet.MDMOperationTypeInstall,
					Status:            &fleet.MDMDeliveryFailed,
					Checksum:          []byte("checksum"),
					Scope:             fleet.PayloadScopeSystem,
				},
			}))

			// Check that BitLocker summary does not include macOS hosts
			checkBitLockerSummary(t, nil, fleet.MDMWindowsBitLockerSummary{
				Verified:            1,
				Verifying:           0,
				Failed:              1,
				Enforcing:           1,
				RemovingEnforcement: 0,
				ActionRequired:      0,
			})

			// Check that filtered lists do include macOS hosts
			checkListHostsFilterDiskEncryption(t, nil, fleet.DiskEncryptionFailed, []uint{hosts[1].ID, hosts[5].ID})
			checkListHostsFilterOSSettings(t, nil, fleet.OSSettingsFailed, []uint{hosts[1].ID, hosts[5].ID})

			// delete the macOS host profile
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(ctx, `DELETE FROM host_mdm_apple_profiles WHERE host_uuid = ? AND profile_identifier = ?`, hosts[5].UUID, mobileconfig.FleetFileVaultPayloadIdentifier)
				return err
			})
			require.NoError(t, ds.ReconcileAppleMDMStatusRollups(ctx))
		})

		t.Run("BitLocker host disks must update to transition from Verifying to Verified", func(t *testing.T) {
			// we'll use hosts[4] as the target for this test
			targetHost := hosts[4]

			// confirm our initial state is as expected from previous tests
			// hosts[2] is was transferred to a team and is not counted
			// hosts[3] is a Windows server and is not counted
			checkExpected(t, nil, hostIDsByDEStatus{
				fleet.DiskEncryptionVerified:  []uint{hosts[0].ID},
				fleet.DiskEncryptionFailed:    []uint{hosts[1].ID},
				fleet.DiskEncryptionEnforcing: []uint{targetHost.ID}, // targetHost is initially enforcing
			})

			// simulate targetHost previously reported encrypted for disk encryption detail query
			// results
			require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, targetHost.ID, true, nil))
			// manualy update host_disks for targetHost to encrypted and ensure updated_at
			// timestamp is in the past
			updateHostDisks(t, targetHost.ID, true, time.Now().Add(-3*time.Hour))

			// simulate targetHost reporting disk encryption key
			_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, targetHost, "test-key", "", ptr.Bool(true))
			require.NoError(t, err)

			// check that targetHost is now counted as verifying (not verified because host_disks still needs to be updated)
			checkExpected(t, nil, hostIDsByDEStatus{
				fleet.DiskEncryptionVerified:  []uint{hosts[0].ID},
				fleet.DiskEncryptionFailed:    []uint{hosts[1].ID},
				fleet.DiskEncryptionVerifying: []uint{targetHost.ID},
			})

			// simulate targetHost reporting detail query results for disk encryption
			require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, targetHost.ID, true, nil))
			// status for targetHost now verified because SetOrUpdateHostDisksEncryption always sets host_disks.updated_at
			// to the current timestamp even if the `encrypted` value hasn't changed
			checkExpected(t, nil, hostIDsByDEStatus{
				fleet.DiskEncryptionVerified: []uint{hosts[0].ID, targetHost.ID},
				fleet.DiskEncryptionFailed:   []uint{hosts[1].ID},
			})
		})

		t.Run("BitLocker protection status", func(t *testing.T) {
			targetHost := hosts[4]

			// Explicitly set up state so this subtest can run standalone.
			// hosts[0]: encrypted, key escrowed, verified
			require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, hosts[0].ID, true, nil))
			_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, hosts[0], "test-key", "", new(true))
			require.NoError(t, err)
			// targetHost: encrypted, key escrowed, verified
			require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, targetHost.ID, true, nil))
			_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, targetHost, "test-key", "", new(true))
			require.NoError(t, err)
			setProtectionStatus(t, targetHost.ID, nil)
			// hosts[1]: failed (has client error)
			_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, hosts[1], "", "test-error", new(false))
			require.NoError(t, err)

			// baseline check
			checkExpected(t, nil, hostIDsByDEStatus{
				fleet.DiskEncryptionVerified: []uint{hosts[0].ID, targetHost.ID},
				fleet.DiskEncryptionFailed:   []uint{hosts[1].ID},
			})

			t.Run("protection_status=1 stays verified", func(t *testing.T) {
				setProtectionStatus(t, targetHost.ID, new(fleet.BitLockerProtectionStatusOn))
				checkExpected(t, nil, hostIDsByDEStatus{
					fleet.DiskEncryptionVerified: []uint{hosts[0].ID, targetHost.ID},
					fleet.DiskEncryptionFailed:   []uint{hosts[1].ID},
				})
			})

			// Protection off on its own is Fleet's job to fix, not the end user's, so it belongs in enforcing.
			t.Run("protection_status=0 with no reported reason is enforcing", func(t *testing.T) {
				require.NoError(t, ds.SetOrUpdateHostBitLockerProtectionOutcome(ctx, targetHost.ID, fleet.DiskEncryptionProtectionRestored, ""))
				setProtectionStatus(t, targetHost.ID, new(fleet.BitLockerProtectionStatusOff))
				checkExpected(t, nil, hostIDsByDEStatus{
					fleet.DiskEncryptionVerified:  []uint{hosts[0].ID},
					fleet.DiskEncryptionEnforcing: []uint{targetHost.ID},
					fleet.DiskEncryptionFailed:    []uint{hosts[1].ID},
				})
			})

			t.Run("protection_status=0 with a reported reason becomes action_required", func(t *testing.T) {
				setProtectionStatus(t, targetHost.ID, new(fleet.BitLockerProtectionStatusOff))
				require.NoError(t, ds.SetOrUpdateHostBitLockerProtectionOutcome(ctx, targetHost.ID, fleet.DiskEncryptionProtectionFailed,
					"could not add a TPM protector, so protection was not re-enabled"))
				checkExpected(t, nil, hostIDsByDEStatus{
					fleet.DiskEncryptionVerified:       []uint{hosts[0].ID},
					fleet.DiskEncryptionActionRequired: []uint{targetHost.ID},
					fleet.DiskEncryptionFailed:         []uint{hosts[1].ID},
				})
				require.NoError(t, ds.SetOrUpdateHostBitLockerProtectionOutcome(ctx, targetHost.ID, fleet.DiskEncryptionProtectionRestored, ""))
			})

			t.Run("protection_status=NULL treated as on (backward compat)", func(t *testing.T) {
				setProtectionStatus(t, targetHost.ID, nil)
				checkExpected(t, nil, hostIDsByDEStatus{
					fleet.DiskEncryptionVerified: []uint{hosts[0].ID, targetHost.ID},
					fleet.DiskEncryptionFailed:   []uint{hosts[1].ID},
				})
			})

			t.Run("protection on with nothing able to unseal at boot is enforcing, not verified", func(t *testing.T) {
				setProtectionStatus(t, targetHost.ID, new(fleet.BitLockerProtectionStatusOn))
				require.NoError(t, ds.SetOrUpdateHostDiskBitLockerProtectors(ctx, targetHost.ID, false, false))
				checkExpected(t, nil, hostIDsByDEStatus{
					fleet.DiskEncryptionVerified:  []uint{hosts[0].ID},
					fleet.DiskEncryptionEnforcing: []uint{targetHost.ID},
					fleet.DiskEncryptionFailed:    []uint{hosts[1].ID},
				})

				// hosts[0] never reports the column at all, and stays verified throughout, which is what keeps agents
				// that do not send it from being marked broken.
				require.NoError(t, ds.SetOrUpdateHostDiskBitLockerProtectors(ctx, targetHost.ID, true, false))
				checkExpected(t, nil, hostIDsByDEStatus{
					fleet.DiskEncryptionVerified: []uint{hosts[0].ID, targetHost.ID},
					fleet.DiskEncryptionFailed:   []uint{hosts[1].ID},
				})
			})

			t.Run("protection off during encryption in progress is verifying not action_required", func(t *testing.T) {
				// Simulate: orbit escrowed key, encryption in progress, osquery reports
				// encrypted=false and protection_status=0. This is normal during encryption.
				_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, targetHost, "test-key", "", new(true))
				require.NoError(t, err)
				updateHostDisks(t, targetHost.ID, false, time.Now())
				setProtectionStatus(t, targetHost.ID, new(fleet.BitLockerProtectionStatusOff))

				checkExpected(t, nil, hostIDsByDEStatus{
					fleet.DiskEncryptionVerified:  []uint{hosts[0].ID},
					fleet.DiskEncryptionVerifying: []uint{targetHost.ID},
					fleet.DiskEncryptionFailed:    []uint{hosts[1].ID},
				})
			})

			// action_required tells the UI whether the END USER can do anything. A missing startup PIN qualifies only
			// while the volume is protected: Windows offers PIN setup through "Change how the drive is unlocked at
			// startup", which it does not show on an unprotected volume.
			t.Run("action_required names the end-user action only when there is one", func(t *testing.T) {
				require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, targetHost.ID, true, new(fleet.BitLockerProtectionStatusOff)))
				require.NoError(t, ds.SetOrUpdateHostBitLockerProtectionOutcome(ctx, targetHost.ID, fleet.DiskEncryptionProtectionFailed, "the TPM is not ready"))
				h, err := ds.Host(ctx, targetHost.ID)
				require.NoError(t, err)

				// PIN not required: nothing the end user can do about an unready TPM.
				bls, err := ds.GetMDMWindowsBitLockerStatus(ctx, h)
				require.NoError(t, err)
				require.Equal(t, fleet.DiskEncryptionActionRequired, *bls.Status)
				require.Nil(t, bls.ActionRequired)

				require.NoError(t, ds.SetOrUpdateHostBitLockerProtectionOutcome(ctx, targetHost.ID, fleet.DiskEncryptionProtectionRestored, ""))
				ac.MDM.RequireBitLockerPIN = optjson.SetBool(true)
				ac.MDM.WindowsSettings.RequireBitLockerPIN = optjson.SetBool(true)
				require.NoError(t, ds.SaveAppConfig(ctx, ac))
				defer func() {
					ac.MDM.RequireBitLockerPIN = optjson.SetBool(false)
					ac.MDM.WindowsSettings.RequireBitLockerPIN = optjson.SetBool(false)
					require.NoError(t, ds.SaveAppConfig(ctx, ac))
				}()

				// PIN required but protection is off: the end user cannot reach the PIN flow, so name no action.
				bls, err = ds.GetMDMWindowsBitLockerStatus(ctx, h)
				require.NoError(t, err)
				require.Equal(t, fleet.DiskEncryptionActionRequired, *bls.Status)
				require.Nil(t, bls.ActionRequired)

				// PIN required with protection back on: now the end user has a path, so ask them to take it.
				require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, targetHost.ID, true, new(fleet.BitLockerProtectionStatusOn)))
				bls, err = ds.GetMDMWindowsBitLockerStatus(ctx, h)
				require.NoError(t, err)
				require.Equal(t, fleet.DiskEncryptionActionRequired, *bls.Status)
				require.NotNil(t, bls.ActionRequired)
				require.Equal(t, fleet.ActionRequiredCreatePIN, *bls.ActionRequired)
			})

			// A deferred repair resolves itself once the host restarts, so the named action is the restart rather
			// than anything to do with a PIN, even on a host that is also missing one.
			t.Run("a deferred repair asks for a restart", func(t *testing.T) {
				require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, targetHost.ID, true, new(fleet.BitLockerProtectionStatusOff)))
				require.NoError(t, ds.SetOrUpdateHostBitLockerProtectionOutcome(ctx, targetHost.ID,
					fleet.DiskEncryptionProtectionDeferred, "a restart is pending on this host"))
				h, err := ds.Host(ctx, targetHost.ID)
				require.NoError(t, err)

				bls, err := ds.GetMDMWindowsBitLockerStatus(ctx, h)
				require.NoError(t, err)
				require.Equal(t, fleet.DiskEncryptionActionRequired, *bls.Status)
				require.NotNil(t, bls.ActionRequired)
				require.Equal(t, fleet.ActionRequiredRestart, *bls.ActionRequired)
				require.Contains(t, bls.Detail, "after this host restarts")
				require.NotContains(t, bls.Detail, "could not turn it back on",
					"a deliberate deferral must not read as a failure")

				require.NoError(t, ds.SetOrUpdateHostBitLockerProtectionOutcome(ctx, targetHost.ID,
					fleet.DiskEncryptionProtectionRestored, ""))
			})

			t.Run("detail message for protection off", func(t *testing.T) {
				// Restore targetHost to encrypted + protection off
				require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, targetHost.ID, true, new(fleet.BitLockerProtectionStatusOff)))

				// With no reported reason Fleet is still working on it, so this is enforcing.
				h, err := ds.Host(ctx, targetHost.ID)
				require.NoError(t, err)
				bls, err := ds.GetMDMWindowsBitLockerStatus(ctx, h)
				require.NoError(t, err)
				require.NotNil(t, bls)
				require.NotNil(t, bls.Status)
				require.Equal(t, fleet.DiskEncryptionEnforcing, *bls.Status)

				// Once the agent says it cannot be repaired, the status escalates and carries that reason verbatim.
				require.NoError(t, ds.SetOrUpdateHostBitLockerProtectionOutcome(ctx, targetHost.ID, fleet.DiskEncryptionProtectionFailed,
					"could not add a TPM protector, so protection was not re-enabled: 0x80310066"))
				bls, err = ds.GetMDMWindowsBitLockerStatus(ctx, h)
				require.NoError(t, err)
				require.NotNil(t, bls.Status)
				require.Equal(t, fleet.DiskEncryptionActionRequired, *bls.Status)
				require.Contains(t, bls.Detail, "BitLocker protection is off")
				require.Contains(t, bls.Detail, "0x80310066")

				require.NoError(t, ds.SetOrUpdateHostBitLockerProtectionOutcome(ctx, targetHost.ID, fleet.DiskEncryptionProtectionRestored, ""))
			})

			// A stored key Fleet cannot read makes the host re-escrow, which is Fleet's work, so the status is enforcing and
			// the detail says why. An agent error still takes precedence over it.
			t.Run("detail when the stored key cannot be read", func(t *testing.T) {
				require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, targetHost.ID, true, new(fleet.BitLockerProtectionStatusOn)))
				h, err := ds.Host(ctx, targetHost.ID)
				require.NoError(t, err)
				setDecryptable := func(t *testing.T, decryptable bool) {
					ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
						_, err := q.ExecContext(ctx, `UPDATE host_disk_encryption_keys SET decryptable = ? WHERE host_id = ?`, decryptable, targetHost.ID)
						return err
					})
				}
				setDecryptable(t, false)
				defer setDecryptable(t, true)

				bls, err := ds.GetMDMWindowsBitLockerStatus(ctx, h)
				require.NoError(t, err)
				require.Equal(t, fleet.DiskEncryptionEnforcing, *bls.Status)
				require.Equal(t, fleet.BitLockerKeyUndecryptableDetail, bls.Detail)

				_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, h, "", "bitlocker failed", nil)
				require.NoError(t, err)
				defer func() {
					ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
						_, err := q.ExecContext(ctx, `UPDATE host_disk_encryption_keys SET client_error = '' WHERE host_id = ?`, targetHost.ID)
						return err
					})
				}()
				bls, err = ds.GetMDMWindowsBitLockerStatus(ctx, h)
				require.NoError(t, err)
				require.Equal(t, fleet.DiskEncryptionFailed, *bls.Status)
				require.Equal(t, "bitlocker failed", bls.Detail)
			})
		})
	})
}

func testMDMWindowsProfilesSummary(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	checkMDMProfilesSummary := func(t *testing.T, teamID *uint, expected fleet.MDMProfilesSummary) {
		require.NoError(t, ds.ReconcileWindowsProfilesStatus(ctx))
		ps, err := ds.GetMDMWindowsProfilesSummary(ctx, teamID)
		require.NoError(t, err)
		require.NotNil(t, ps)
		require.Equal(t, expected, *ps)
	}

	checkListHostsFilterOSSettings := func(t *testing.T, teamID *uint, status fleet.OSSettingsStatus, expectedIDs []uint) {
		gotHosts, err := ds.ListHosts(ctx, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{TeamFilter: teamID, OSSettingsFilter: status})
		require.NoError(t, err)
		if len(expectedIDs) != len(gotHosts) {
			gotIDs := make([]uint, len(gotHosts))
			for i, h := range gotHosts {
				gotIDs[i] = h.ID
			}
			require.Len(t, gotHosts, len(expectedIDs), fmt.Sprintf("status: %s expected: %v got: %v", status, expectedIDs, gotIDs))

		}
		for _, h := range gotHosts {
			require.Contains(t, expectedIDs, h.ID)
		}

		count, err := ds.CountHosts(ctx, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{TeamFilter: teamID, OSSettingsFilter: status})
		require.NoError(t, err)
		require.Equal(t, len(expectedIDs), count, "status: %s", status)
	}

	type hostIDsByProfileStatus map[fleet.MDMDeliveryStatus][]uint

	checkExpected := func(t *testing.T, teamID *uint, ep hostIDsByProfileStatus) {
		checkMDMProfilesSummary(t, teamID, fleet.MDMProfilesSummary{
			Pending:   uint(len(ep[fleet.MDMDeliveryPending])),
			Failed:    uint(len(ep[fleet.MDMDeliveryFailed])),
			Verifying: uint(len(ep[fleet.MDMDeliveryVerifying])),
			Verified:  uint(len(ep[fleet.MDMDeliveryVerified])),
		})

		checkListHostsFilterOSSettings(t, teamID, fleet.OSSettingsVerified, ep[fleet.MDMDeliveryVerified])
		checkListHostsFilterOSSettings(t, teamID, fleet.OSSettingsVerifying, ep[fleet.MDMDeliveryVerifying])
		checkListHostsFilterOSSettings(t, teamID, fleet.OSSettingsFailed, ep[fleet.MDMDeliveryFailed])
		checkListHostsFilterOSSettings(t, teamID, fleet.OSSettingsPending, ep[fleet.MDMDeliveryPending])
	}

	upsertHostProfileStatus := func(t *testing.T, hostUUID string, profUUID string, status *fleet.MDMDeliveryStatus) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			// Generate a command UUID for the profile
			commandUUID := "cmd-" + profUUID
			stmt := `INSERT INTO host_mdm_windows_profiles (host_uuid, profile_uuid, status, command_uuid) VALUES (?, ?, ?, ?) ON DUPLICATE KEY UPDATE status = ?`
			_, err := q.ExecContext(ctx, stmt, hostUUID, profUUID, status, commandUUID, status)
			if err != nil {
				return err
			}
			stmt = `UPDATE host_mdm_windows_profiles SET operation_type = ? WHERE host_uuid = ? AND profile_uuid = ?`
			_, err = q.ExecContext(ctx, stmt, fleet.MDMOperationTypeInstall, hostUUID, profUUID)
			return err
		})
	}

	cleanupTables := func(t *testing.T) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `DELETE FROM host_mdm_windows_profiles`)
			return err
		})
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `DELETE FROM host_disk_encryption_keys`)
			return err
		})
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `DELETE FROM host_disks`)
			return err
		})
	}

	updateHostDisks := func(t *testing.T, hostID uint, encrypted bool, updated_at time.Time) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			stmt := `UPDATE host_disks SET encrypted = ?, updated_at = ? where host_id = ?`
			_, err := q.ExecContext(ctx, stmt, encrypted, updated_at, hostID)
			return err
		})
	}

	// Create some hosts
	var hosts []*fleet.Host
	uuidToDeviceID := map[string]string{}
	for i := 0; i < 10; i++ {
		p := "windows"
		if i >= 5 {
			p = "darwin"
		}
		u := uuid.New().String()
		h, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			NodeKey:         &u,
			UUID:            u,
			Hostname:        u,
			Platform:        p,
		})
		require.NoError(t, err)
		require.NotNil(t, h)
		hosts = append(hosts, h)

		require.NoError(t, ds.SetOrUpdateMDMData(ctx, h.ID, false, true, "https://example.com", false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone))
		if p == "windows" {
			uuidToDeviceID[h.UUID] = windowsEnroll(t, ds, h)
		}
	}

	t.Run("profiles summary accounts for bitlocker status", func(t *testing.T) {
		t.Run("bitlocker disabled", func(t *testing.T) {
			ac, err := ds.AppConfig(ctx)
			require.NoError(t, err)
			setAppConfigDiskEncryptionForTest(ac, false)
			require.NoError(t, ds.SaveAppConfig(ctx, ac))
			ac, err = ds.AppConfig(ctx)
			require.NoError(t, err)
			require.False(t, ac.MDM.EnableDiskEncryption.Value)

			expected := hostIDsByProfileStatus{}
			// no hosts are counted because no profiles and disk encryption is not enabled
			checkExpected(t, nil, expected)

			upsertHostProfileStatus(t, hosts[0].UUID, "some-windows-profile", &fleet.MDMDeliveryPending)
			expected[fleet.MDMDeliveryPending] = []uint{hosts[0].ID}
			checkExpected(t, nil, expected)

			upsertHostProfileStatus(t, hosts[1].UUID, "some-windows-profile", &fleet.MDMDeliveryFailed)
			expected[fleet.MDMDeliveryFailed] = []uint{hosts[1].ID}
			checkExpected(t, nil, expected)

			upsertHostProfileStatus(t, hosts[2].UUID, "some-windows-profile", &fleet.MDMDeliveryVerifying)
			expected[fleet.MDMDeliveryVerifying] = []uint{hosts[2].ID}
			checkExpected(t, nil, expected)

			upsertHostProfileStatus(t, hosts[3].UUID, "some-windows-profile", &fleet.MDMDeliveryVerified)
			expected[fleet.MDMDeliveryVerified] = []uint{hosts[3].ID}
			checkExpected(t, nil, expected)

			upsertHostProfileStatus(t, hosts[4].UUID, "some-windows-profile", nil)
			// nil status is treated as pending
			expected[fleet.MDMDeliveryPending] = append(expected[fleet.MDMDeliveryPending], hosts[4].ID)
			checkExpected(t, nil, expected)

			cleanupTables(t)
		})

		t.Run("bitlocker enabled", func(t *testing.T) {
			ac, err := ds.AppConfig(ctx)
			require.NoError(t, err)
			setAppConfigDiskEncryptionForTest(ac, true)
			require.NoError(t, ds.SaveAppConfig(ctx, ac))
			ac, err = ds.AppConfig(ctx)
			require.NoError(t, err)
			require.True(t, ac.MDM.EnableDiskEncryption.Value)

			t.Run("bitlocker pending", func(t *testing.T) {
				expected := hostIDsByProfileStatus{
					fleet.MDMDeliveryPending: []uint{hosts[0].ID, hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID},
				}
				// all hosts are pending because no profiles and disk encryption is enabled
				checkExpected(t, nil, expected)

				upsertHostProfileStatus(t, hosts[0].UUID, "some-windows-profile", &fleet.MDMDeliveryPending)
				// hosts[0] status pending because both profiles status and bitlocker status are pending
				checkExpected(t, nil, expected)

				upsertHostProfileStatus(t, hosts[1].UUID, "some-windows-profile", &fleet.MDMDeliveryFailed)
				// status for hosts[1] now failed because any failed status determines MDM aggregate status
				expected[fleet.MDMDeliveryFailed] = []uint{hosts[1].ID}
				expected[fleet.MDMDeliveryPending] = []uint{hosts[0].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID}
				checkExpected(t, nil, expected)

				upsertHostProfileStatus(t, hosts[2].UUID, "some-windows-profile", &fleet.MDMDeliveryVerifying)
				// status for hosts[2] still pending because bitlocker pending status takes precedence over
				// profiles verifying status
				checkExpected(t, nil, expected)

				upsertHostProfileStatus(t, hosts[3].UUID, "some-windows-profile", &fleet.MDMDeliveryVerified)
				// status for hosts[3] still pending because bitlocker pending status takes precedence over
				// profiles verified status
				checkExpected(t, nil, expected)

				upsertHostProfileStatus(t, hosts[4].UUID, "some-windows-profile", nil)
				// hosts[0] status pending because bitlocker status is pending and nil profile status is
				// also treated as pending
				checkExpected(t, nil, expected)

				cleanupTables(t)
			})

			t.Run("bitlocker verifying", func(t *testing.T) {
				expected := hostIDsByProfileStatus{
					fleet.MDMDeliveryPending: []uint{hosts[0].ID, hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID},
				}
				// all hosts are pending because no profiles and disk encryption is enabled
				checkExpected(t, nil, expected)

				require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, hosts[0].ID, true, nil))
				_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, hosts[0], "test-key", "", ptr.Bool(true))
				require.NoError(t, err)
				// simulate bitlocker verifying status by ensuring host_disks updated at timestamp is before host_disk_encryption_key
				updateHostDisks(t, hosts[0].ID, true, time.Now().Add(-10*time.Minute))
				// status for hosts[0] now verifying because bitlocker status is verifying and host[0] has
				// no profiles
				expected[fleet.MDMDeliveryVerifying] = []uint{hosts[0].ID}
				expected[fleet.MDMDeliveryPending] = []uint{hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID}
				checkExpected(t, nil, expected)

				upsertHostProfileStatus(t, hosts[0].UUID, "some-windows-profile", &fleet.MDMDeliveryFailed)
				// status for hosts[0] now failed because any failed status takes precedence
				expected = hostIDsByProfileStatus{
					fleet.MDMDeliveryFailed:    []uint{hosts[0].ID},
					fleet.MDMDeliveryVerifying: []uint{},
					fleet.MDMDeliveryPending:   []uint{hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID},
				}
				checkExpected(t, nil, expected)

				upsertHostProfileStatus(t, hosts[0].UUID, "some-windows-profile", &fleet.MDMDeliveryPending)
				// status for hosts[0] now pending because profiles status pendiing takes precedence over bitlocker status verifying
				expected[fleet.MDMDeliveryFailed] = []uint{}
				expected[fleet.MDMDeliveryPending] = []uint{hosts[0].ID, hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID}
				checkExpected(t, nil, expected)

				upsertHostProfileStatus(t, hosts[0].UUID, "some-windows-profile", &fleet.MDMDeliveryVerifying)
				// status for hosts[0] now verifying because both profiles status and bitlocker status are verifying
				expected[fleet.MDMDeliveryPending] = []uint{hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID}
				expected[fleet.MDMDeliveryVerifying] = []uint{hosts[0].ID}
				checkExpected(t, nil, expected)

				upsertHostProfileStatus(t, hosts[0].UUID, "some-windows-profile", &fleet.MDMDeliveryVerified)
				// status for hosts[0] still verifying because bitlocker status verifying takes
				// precedence over profile status verified
				checkExpected(t, nil, expected)

				upsertHostProfileStatus(t, hosts[0].UUID, "some-windows-profile", nil)
				// status for hosts[0] now pending because nil profile status is treated as pending and
				// pending status takes precedence over bitlocker status verifying
				expected[fleet.MDMDeliveryVerifying] = []uint{}
				expected[fleet.MDMDeliveryPending] = []uint{hosts[0].ID, hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID}
				checkExpected(t, nil, expected)

				cleanupTables(t)
			})

			t.Run("bitlocker verified", func(t *testing.T) {
				expected := hostIDsByProfileStatus{
					fleet.MDMDeliveryPending: []uint{hosts[0].ID, hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID},
				}
				// all hosts are pending because no profiles and disk encryption is enabled
				checkExpected(t, nil, expected)

				_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, hosts[0], "test-key", "", ptr.Bool(true))
				require.NoError(t, err)
				// status is still pending because hosts_disks hasn't been updated yet
				checkExpected(t, nil, expected)

				require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, hosts[0].ID, true, nil))
				// status for hosts[0] now verified because bitlocker status is verified and host[0] has
				// no profiles
				checkExpected(t, nil, hostIDsByProfileStatus{
					fleet.MDMDeliveryVerified: []uint{hosts[0].ID},
					fleet.MDMDeliveryPending:  []uint{hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID},
				})

				upsertHostProfileStatus(t, hosts[0].UUID, "some-windows-profile", &fleet.MDMDeliveryFailed)
				// status for hosts[0] now failed because any failed status takes precedence
				expected = hostIDsByProfileStatus{
					fleet.MDMDeliveryFailed:   []uint{hosts[0].ID},
					fleet.MDMDeliveryVerified: []uint{},
					fleet.MDMDeliveryPending:  []uint{hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID},
				}
				checkExpected(t, nil, expected)

				upsertHostProfileStatus(t, hosts[0].UUID, "some-windows-profile", &fleet.MDMDeliveryPending)
				// status for hosts[0] now pending because profiles status pendiing takes precedence over bitlocker status verified
				expected[fleet.MDMDeliveryFailed] = []uint{}
				expected[fleet.MDMDeliveryPending] = []uint{hosts[0].ID, hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID}
				checkExpected(t, nil, expected)

				upsertHostProfileStatus(t, hosts[0].UUID, "some-windows-profile", &fleet.MDMDeliveryVerifying)
				// status for hosts[0] now verifying because profiles status verifying takes precedence over
				// bitlocker status verified
				expected[fleet.MDMDeliveryPending] = []uint{hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID}
				expected[fleet.MDMDeliveryVerifying] = []uint{hosts[0].ID}
				checkExpected(t, nil, expected)

				upsertHostProfileStatus(t, hosts[0].UUID, "some-windows-profile", &fleet.MDMDeliveryVerified)
				// status for hosts[0] now verified because both profiles status and bitlocker status are verified
				expected[fleet.MDMDeliveryPending] = []uint{hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID}
				expected[fleet.MDMDeliveryVerified] = []uint{hosts[0].ID}
				expected[fleet.MDMDeliveryVerifying] = []uint{}
				checkExpected(t, nil, expected)

				cleanupTables(t)
			})

			t.Run("BitLocker host disks must update to transition from Verifying to Verified", func(t *testing.T) {
				// all hosts are pending because no profiles and disk encryption is enabled
				checkExpected(t, nil, hostIDsByProfileStatus{
					fleet.MDMDeliveryPending: []uint{hosts[0].ID, hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID},
				})

				// simulate host already has encrypted disks
				require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, hosts[0].ID, true, nil))
				// manualy update host_disks for hosts[0] to encrypted and ensure updated_at
				// timestamp is in the past
				updateHostDisks(t, hosts[0].ID, true, time.Now().Add(-2*time.Hour))

				_, err := ds.SetOrUpdateHostDiskEncryptionKey(ctx, hosts[0], "test-key", "", ptr.Bool(true))
				require.NoError(t, err)
				// status is verifying because hosts_disks hasn't been updated again
				checkExpected(t, nil, hostIDsByProfileStatus{
					fleet.MDMDeliveryVerifying: []uint{hosts[0].ID},
					fleet.MDMDeliveryPending:   []uint{hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID},
				})

				require.NoError(t, ds.SetOrUpdateHostDisksEncryption(ctx, hosts[0].ID, true, nil))
				// status for hosts[0] now verified because SetOrUpdateHostDisksEncryption always sets host_disks.updated_at
				// to the current timestamp even if the `encrypted` value hasn't changed
				checkExpected(t, nil, hostIDsByProfileStatus{
					fleet.MDMDeliveryVerified: []uint{hosts[0].ID},
					fleet.MDMDeliveryPending:  []uint{hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID},
				})

				cleanupTables(t)
			})

			t.Run("bitlocker failed", func(t *testing.T) {
				expected := hostIDsByProfileStatus{
					fleet.MDMDeliveryPending: []uint{hosts[0].ID, hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID},
				}
				// all hosts are pending because no profiles and disk encryption is enabled
				checkExpected(t, nil, expected)

				_, err = ds.SetOrUpdateHostDiskEncryptionKey(ctx, hosts[0], "", "some-bitlocker-error", nil)
				require.NoError(t, err)
				// status for hosts[0] now failed because any failed status takes precedence
				expected = hostIDsByProfileStatus{
					fleet.MDMDeliveryFailed:  []uint{hosts[0].ID},
					fleet.MDMDeliveryPending: []uint{hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID},
				}
				checkExpected(t, nil, expected)

				upsertHostProfileStatus(t, hosts[0].UUID, "some-windows-profile", &fleet.MDMDeliveryFailed)
				// status for hosts[0] still failed because any failed status takes precedence
				checkExpected(t, nil, expected)

				upsertHostProfileStatus(t, hosts[0].UUID, "some-windows-profile", &fleet.MDMDeliveryPending)
				// status for hosts[0] still failed because bitlocker status failed takes precedence
				// over profiles status pending
				checkExpected(t, nil, expected)

				upsertHostProfileStatus(t, hosts[0].UUID, "some-windows-profile", &fleet.MDMDeliveryVerifying)
				// status for hosts[0] still failed because bitlocker status failed takes precedence
				// over profiles status verifying
				checkExpected(t, nil, expected)

				upsertHostProfileStatus(t, hosts[0].UUID, "some-windows-profile", &fleet.MDMDeliveryVerified)
				// status for hosts[0] still failed because bitlocker status failed takes precedence
				// over profiles status verified
				checkExpected(t, nil, expected)

				cleanupTables(t)
			})

			// turn off disk encryption so that the rest of the tests can focus on profiles status
			setAppConfigDiskEncryptionForTest(ac, false)
			require.NoError(t, ds.SaveAppConfig(ctx, ac))
		})
	})

	t.Run("profiles summary accounts for host profiles with mixed statuses", func(t *testing.T) {
		for i := 0; i < 5; i++ {
			// upsert five profiles for hosts[0] with nil statuses
			upsertHostProfileStatus(t, hosts[0].UUID, fmt.Sprintf("some-windows-profile-%d", i), nil)
			// upsert five profiles for hosts[1] with pending statuses
			upsertHostProfileStatus(t, hosts[1].UUID, fmt.Sprintf("some-windows-profile-%d", i), &fleet.MDMDeliveryPending)
			// upsert five profiles for hosts[2] with verifying statuses
			upsertHostProfileStatus(t, hosts[2].UUID, fmt.Sprintf("some-windows-profile-%d", i), &fleet.MDMDeliveryVerifying)
			// upsert five profiles for hosts[3] with verified statuses
			upsertHostProfileStatus(t, hosts[3].UUID, fmt.Sprintf("some-windows-profile-%d", i), &fleet.MDMDeliveryVerified)
			// upsert five profiles for hosts[4] with failed statuses
			upsertHostProfileStatus(t, hosts[4].UUID, fmt.Sprintf("some-windows-profile-%d", i), &fleet.MDMDeliveryFailed)
		}

		expected := hostIDsByProfileStatus{
			fleet.MDMDeliveryPending:   []uint{hosts[0].ID, hosts[1].ID},
			fleet.MDMDeliveryVerifying: []uint{hosts[2].ID},
			fleet.MDMDeliveryVerified:  []uint{hosts[3].ID},
			fleet.MDMDeliveryFailed:    []uint{hosts[4].ID},
		}
		checkExpected(t, nil, expected)

		// add some other windows hosts that won't be be assigned any profiles
		otherHosts := make([]*fleet.Host, 0, 5)
		for i := 0; i < 5; i++ {
			u := uuid.New().String()
			h, err := ds.NewHost(ctx, &fleet.Host{
				DetailUpdatedAt: time.Now(),
				LabelUpdatedAt:  time.Now(),
				PolicyUpdatedAt: time.Now(),
				SeenTime:        time.Now(),
				NodeKey:         &u,
				UUID:            u,
				Hostname:        u,
				Platform:        "windows",
			})
			require.NoError(t, err)
			require.NotNil(t, h)
			otherHosts = append(otherHosts, h)

			require.NoError(t, ds.SetOrUpdateMDMData(ctx, h.ID, false, true, "https://example.com", false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone))
			windowsEnroll(t, ds, h)
		}
		checkExpected(t, nil, expected)

		// upsert some-profile-0 to failed status for hosts[0:4]
		for i := 0; i < 5; i++ {
			upsertHostProfileStatus(t, hosts[i].UUID, "some-windows-profile-0", &fleet.MDMDeliveryFailed)
		}
		expected = hostIDsByProfileStatus{
			fleet.MDMDeliveryPending:   []uint{},
			fleet.MDMDeliveryVerifying: []uint{},
			fleet.MDMDeliveryVerified:  []uint{},
			fleet.MDMDeliveryFailed:    []uint{hosts[0].ID, hosts[1].ID, hosts[2].ID, hosts[3].ID, hosts[4].ID},
		}
		checkExpected(t, nil, expected)

		// upsert some-profile-0 to pending status for hosts[0:4]
		for i := 0; i < 5; i++ {
			upsertHostProfileStatus(t, hosts[i].UUID, "some-windows-profile-0", &fleet.MDMDeliveryPending)
		}
		expected = hostIDsByProfileStatus{
			fleet.MDMDeliveryPending:   []uint{hosts[0].ID, hosts[1].ID, hosts[2].ID, hosts[3].ID},
			fleet.MDMDeliveryVerifying: []uint{},
			fleet.MDMDeliveryVerified:  []uint{},
			fleet.MDMDeliveryFailed:    []uint{hosts[4].ID},
		}
		checkExpected(t, nil, expected)

		// upsert some-profile-0 to verifying status for hosts[0:4]
		for i := 0; i < 5; i++ {
			upsertHostProfileStatus(t, hosts[i].UUID, "some-windows-profile-0", &fleet.MDMDeliveryVerifying)
		}
		expected = hostIDsByProfileStatus{
			fleet.MDMDeliveryPending:   []uint{hosts[0].ID, hosts[1].ID},
			fleet.MDMDeliveryVerifying: []uint{hosts[2].ID, hosts[3].ID},
			fleet.MDMDeliveryVerified:  []uint{},
			fleet.MDMDeliveryFailed:    []uint{hosts[4].ID},
		}
		checkExpected(t, nil, expected)

		// upsert some-profile-0 to verified status for hosts[0:4]
		for i := 0; i < 5; i++ {
			upsertHostProfileStatus(t, hosts[i].UUID, "some-windows-profile-0", &fleet.MDMDeliveryVerified)
		}
		expected = hostIDsByProfileStatus{
			fleet.MDMDeliveryPending:   []uint{hosts[0].ID, hosts[1].ID},
			fleet.MDMDeliveryVerifying: []uint{hosts[2].ID},
			fleet.MDMDeliveryVerified:  []uint{hosts[3].ID},
			fleet.MDMDeliveryFailed:    []uint{hosts[4].ID},
		}
		checkExpected(t, nil, expected)

		// turn on disk encryption
		ac, err := ds.AppConfig(ctx)
		require.NoError(t, err)
		setAppConfigDiskEncryptionForTest(ac, true)
		require.NoError(t, ds.SaveAppConfig(ctx, ac))

		// hosts[0:3] are now pending because disk encryption is enabled, hosts[4] is still failed,
		// and other hosts are now counted as pending
		expected = hostIDsByProfileStatus{
			fleet.MDMDeliveryPending:   []uint{hosts[0].ID, hosts[1].ID, hosts[2].ID, hosts[3].ID, otherHosts[0].ID, otherHosts[1].ID, otherHosts[2].ID, otherHosts[3].ID, otherHosts[4].ID},
			fleet.MDMDeliveryVerifying: []uint{},
			fleet.MDMDeliveryVerified:  []uint{},
			fleet.MDMDeliveryFailed:    []uint{hosts[4].ID},
		}
		checkExpected(t, nil, expected)

		// create a new team
		t1, err := ds.NewTeam(ctx, &fleet.Team{Name: uuid.NewString()})
		require.NoError(t, err)
		require.NotNil(t, t1)

		// transfer hosts[1:2] to the team
		require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&t1.ID, []uint{hosts[1].ID, hosts[2].ID})))

		// hosts[1:2] now counted for the team, hosts[2] is counted as verifying again because
		// disk encryption is not enabled for the team
		expectedTeam1 := hostIDsByProfileStatus{
			fleet.MDMDeliveryPending:   []uint{hosts[1].ID},
			fleet.MDMDeliveryVerifying: []uint{hosts[2].ID},
		}
		checkExpected(t, &t1.ID, expectedTeam1)
		// hosts[1:2] are not counted for no team
		expected = hostIDsByProfileStatus{
			fleet.MDMDeliveryPending: []uint{hosts[0].ID, hosts[3].ID, otherHosts[0].ID, otherHosts[1].ID, otherHosts[2].ID, otherHosts[3].ID, otherHosts[4].ID},
			fleet.MDMDeliveryFailed:  []uint{hosts[4].ID},
		}
		checkExpected(t, nil, expected)

		// report otherHosts[0] as a server
		require.NoError(t, ds.SetOrUpdateMDMData(ctx, otherHosts[0].ID, true, true, "https://example.com", false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone))
		// otherHosts[0] is no longer counted
		expected = hostIDsByProfileStatus{
			fleet.MDMDeliveryPending: []uint{hosts[0].ID, hosts[3].ID, otherHosts[1].ID, otherHosts[2].ID, otherHosts[3].ID, otherHosts[4].ID},
			fleet.MDMDeliveryFailed:  []uint{hosts[4].ID},
		}
		checkExpected(t, nil, expected)

		// report hosts[0] as a server
		require.NoError(t, ds.SetOrUpdateMDMData(ctx, hosts[0].ID, true, true, "https://example.com", false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone))
		// hosts[0] is no longer counted
		expected = hostIDsByProfileStatus{
			fleet.MDMDeliveryPending: []uint{hosts[3].ID, otherHosts[1].ID, otherHosts[2].ID, otherHosts[3].ID, otherHosts[4].ID},
			fleet.MDMDeliveryFailed:  []uint{hosts[4].ID},
		}
		checkExpected(t, nil, expected)

		// unenroll hosts[3]
		require.NoError(t, ds.MDMWindowsDeleteEnrolledDeviceWithDeviceID(ctx, uuidToDeviceID[hosts[3].UUID]))
		// hosts[3] is no longer counted
		expected = hostIDsByProfileStatus{
			fleet.MDMDeliveryPending: []uint{otherHosts[1].ID, otherHosts[2].ID, otherHosts[3].ID, otherHosts[4].ID},
			fleet.MDMDeliveryFailed:  []uint{hosts[4].ID},
		}
		checkExpected(t, nil, expected)

		// report hosts[4] as enrolled to a different MDM
		require.NoError(t, ds.SetOrUpdateMDMData(ctx, hosts[4].ID, false, true, "https://some-other-mdm.example.com", false, "some-other-mdm", "", fleet.PersonalEnrollmentTypeNone))
		require.NoError(t, ds.MDMWindowsDeleteEnrolledDeviceWithDeviceID(ctx, uuidToDeviceID[hosts[4].UUID]))
		// hosts[4] is no longer counted
		expected = hostIDsByProfileStatus{
			fleet.MDMDeliveryPending: []uint{otherHosts[1].ID, otherHosts[2].ID, otherHosts[3].ID, otherHosts[4].ID},
		}
		checkExpected(t, nil, expected)

		cleanupTables(t)

		// turn off disk encryption for future tests
		setAppConfigDiskEncryptionForTest(ac, false)
		require.NoError(t, ds.SaveAppConfig(ctx, ac))
	})
}

func testMDMWindowsInsertCommandForHosts(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	d1 := &fleet.MDMWindowsEnrolledDevice{
		MDMDeviceID:            uuid.New().String(),
		MDMHardwareID:          uuid.New().String() + uuid.New().String(),
		MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
		MDMDeviceType:          "CIMClient_Windows",
		MDMDeviceName:          "DESKTOP-1C3ARC1",
		MDMEnrollType:          "ProgrammaticEnrollment",
		MDMEnrollUserID:        "",
		MDMEnrollProtoVersion:  "5.0",
		MDMEnrollClientVersion: "10.0.19045.2965",
		MDMNotInOOBE:           false,
		HostUUID:               uuid.NewString(),
	}

	d2 := &fleet.MDMWindowsEnrolledDevice{
		MDMDeviceID:            uuid.New().String(),
		MDMHardwareID:          uuid.New().String() + uuid.New().String(),
		MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
		MDMDeviceType:          "CIMClient_Windows",
		MDMDeviceName:          "DESKTOP-1C3ARC1",
		MDMEnrollType:          "ProgrammaticEnrollment",
		MDMEnrollUserID:        "",
		MDMEnrollProtoVersion:  "5.0",
		MDMEnrollClientVersion: "10.0.19045.2965",
		MDMNotInOOBE:           false,
		HostUUID:               uuid.NewString(),
	}

	err := ds.MDMWindowsInsertEnrolledDevice(ctx, d1)
	require.NoError(t, err)

	err = ds.MDMWindowsInsertEnrolledDevice(ctx, d2)
	require.NoError(t, err)

	d1ID := mdmWindowsEnrollmentIDByHardwareID(ctx, t, ds, d1.MDMHardwareID)
	d2ID := mdmWindowsEnrollmentIDByHardwareID(ctx, t, ds, d2.MDMHardwareID)

	cmd := &fleet.MDMWindowsCommand{
		CommandUUID:  uuid.NewString(),
		RawCommand:   []byte("<Exec></Exec>"),
		TargetLocURI: "./test/uri",
	}

	err = ds.MDMWindowsInsertCommandForHosts(ctx, []string{}, cmd)
	require.NoError(t, err)
	// no commands are enqueued nor created
	cmds, err := ds.MDMWindowsGetPendingCommands(ctx, d1ID)
	require.NoError(t, err)
	require.Empty(t, cmds)
	cmds, err = ds.MDMWindowsGetPendingCommands(ctx, d2ID)
	require.NoError(t, err)
	require.Empty(t, cmds)

	err = ds.MDMWindowsInsertCommandForHosts(ctx, []string{d1.HostUUID, d2.HostUUID}, cmd)
	require.NoError(t, err)
	// command enqueued and created
	cmds, err = ds.MDMWindowsGetPendingCommands(ctx, d1ID)
	require.NoError(t, err)
	require.Len(t, cmds, 1)
	cmds, err = ds.MDMWindowsGetPendingCommands(ctx, d2ID)
	require.NoError(t, err)
	require.Len(t, cmds, 1)

	// a device ID is not a host UUID: nothing is queued
	cmd.CommandUUID = uuid.NewString()
	err = ds.MDMWindowsInsertCommandForHosts(ctx, []string{d1.MDMDeviceID, d2.MDMDeviceID}, cmd)
	require.NoError(t, err)
	cmds, err = ds.MDMWindowsGetPendingCommands(ctx, d1ID)
	require.NoError(t, err)
	require.Len(t, cmds, 1)
	cmds, err = ds.MDMWindowsGetPendingCommands(ctx, d2ID)
	require.NoError(t, err)
	require.Len(t, cmds, 1)

	newEnrollment := func(deviceID, hostUUID string) *fleet.MDMWindowsEnrolledDevice {
		return &fleet.MDMWindowsEnrolledDevice{
			MDMDeviceID:            deviceID,
			MDMHardwareID:          uuid.New().String() + uuid.New().String(),
			MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
			MDMDeviceType:          "CIMClient_Windows",
			MDMDeviceName:          "DESKTOP-1C3ARC1",
			MDMEnrollType:          "ProgrammaticEnrollment",
			MDMEnrollProtoVersion:  "5.0",
			MDMEnrollClientVersion: "10.0.19045.2965",
			HostUUID:               hostUUID,
		}
	}
	type pendingCount struct {
		name         string
		enrollmentID uint
		count        int
	}
	requirePendingCounts := func(want []pendingCount) {
		for _, w := range want {
			pending, err := ds.MDMWindowsGetPendingCommands(ctx, w.enrollmentID)
			require.NoError(t, err)
			require.Len(t, pending, w.count, w.name)
		}
	}
	// d3 re-enrolls d1's device with a different hardware id (simulates the issue in #20764).
	d3 := newEnrollment(d1.MDMDeviceID, d1.HostUUID)
	require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, d3))
	d3ID := mdmWindowsEnrollmentIDByHardwareID(ctx, t, ds, d3.MDMHardwareID)
	// spoofed is another device whose client-chosen device ID is d2's host UUID.
	spoofed := newEnrollment(d2.HostUUID, uuid.NewString())
	require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, spoofed))
	spoofedID := mdmWindowsEnrollmentIDByHardwareID(ctx, t, ds, spoofed.MDMHardwareID)

	// d1's command goes to its latest enrollment (d3), and d2's stays on d2 even though a newer enrollment has d2's UUID as its device ID
	cmd.CommandUUID = uuid.NewString()
	err = ds.MDMWindowsInsertCommandForHosts(ctx, []string{d1.HostUUID, d2.HostUUID}, cmd)
	require.NoError(t, err)
	requirePendingCounts([]pendingCount{
		{"d1", d1ID, 1},
		{"d2", d2ID, 2},
		{"d3", d3ID, 1},
		{"spoofed", spoofedID, 0},
	})

	// identifiers match case-insensitively, like the column collation does
	cmd.CommandUUID = uuid.NewString()
	err = ds.MDMWindowsInsertCommandForHosts(ctx, []string{strings.ToUpper(d2.HostUUID)}, cmd)
	require.NoError(t, err)
	cmds, err = ds.MDMWindowsGetPendingCommands(ctx, d2ID)
	require.NoError(t, err)
	require.Len(t, cmds, 3)
	cmds, err = ds.MDMWindowsGetPendingCommands(ctx, spoofedID)
	require.NoError(t, err)
	require.Empty(t, cmds)

	// MDMWindowsInsertCommandsForEnrollment targets exactly the given enrollment, even an older one sharing its host UUID, and is atomic
	newCmd := func() *fleet.MDMWindowsCommand {
		return &fleet.MDMWindowsCommand{CommandUUID: uuid.NewString(), RawCommand: []byte("<Exec></Exec>"), TargetLocURI: "./test/uri"}
	}
	commandExists := func(commandUUID string) bool {
		var exists bool
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &exists, `SELECT EXISTS (SELECT 1 FROM windows_mdm_commands WHERE command_uuid = ?)`, commandUUID)
		})
		return exists
	}
	require.NoError(t, ds.MDMWindowsInsertCommandsForEnrollment(ctx, d1ID, []*fleet.MDMWindowsCommand{newCmd(), newCmd()}))
	requirePendingCounts([]pendingCount{
		{"d1", d1ID, 3},
		{"d3", d3ID, 1},
		{"spoofed", spoofedID, 0},
	})

	missingEnrollmentCmd := newCmd()
	require.Error(t, ds.MDMWindowsInsertCommandsForEnrollment(ctx, spoofedID+1000, []*fleet.MDMWindowsCommand{missingEnrollmentCmd}))
	assert.False(t, commandExists(missingEnrollmentCmd.CommandUUID))

	rolledBackCmd := newCmd()
	err = ds.MDMWindowsInsertCommandsForEnrollment(ctx, d1ID, []*fleet.MDMWindowsCommand{rolledBackCmd, cmd})
	var existsErr fleet.AlreadyExistsError
	require.ErrorAs(t, err, &existsErr)
	assert.False(t, commandExists(rolledBackCmd.CommandUUID))
	cmds, err = ds.MDMWindowsGetPendingCommands(ctx, d1ID)
	require.NoError(t, err)
	require.Len(t, cmds, 3)

	// a host with no enrollment gets no command row
	unenrolledCmd := newCmd()
	require.NoError(t, ds.MDMWindowsInsertCommandForHosts(ctx, []string{uuid.NewString()}, unenrolledCmd))
	assert.False(t, commandExists(unenrolledCmd.CommandUUID))

	// MDMWindowsInsertCommandForHostUnlessPending also skips a host whose latest enrollment has the same command unacknowledged
	queuedUnlessPending := func(hostUUID, rawCommandFormat string) bool {
		pendingCmd := newCmd()
		pendingCmd.RawCommand = fmt.Appendf(nil, rawCommandFormat, pendingCmd.CommandUUID)
		require.NoError(t, ds.MDMWindowsInsertCommandForHostUnlessPending(ctx, hostUUID, pendingCmd))
		return commandExists(pendingCmd.CommandUUID)
	}
	const withCmdID = "<Atomic><CmdID>%[1]s</CmdID><Replace><CmdID>%[1]s-1</CmdID></Replace></Atomic>"
	assert.False(t, queuedUnlessPending(uuid.NewString(), withCmdID), "no enrollment")
	assert.True(t, queuedUnlessPending(d2.HostUUID, withCmdID), "only other commands pending")
	assert.False(t, queuedUnlessPending(d2.HostUUID, withCmdID), "same command pending under another UUID")
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE windows_mdm_command_queue SET acked_at = NOW(6) WHERE enrollment_id = ?`, d2ID)
		return err
	})
	assert.True(t, queuedUnlessPending(d2.HostUUID, withCmdID), "previous one acknowledged")
	require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, newEnrollment(uuid.NewString(), d2.HostUUID)))
	assert.True(t, queuedUnlessPending(d2.HostUUID, withCmdID), "pending only on an older enrollment")
	requirePendingCounts([]pendingCount{{"d2", d2ID, 1}})
}

// insertWindowsMDMCommandForEnrollments creates cmd and queues it for each of the given enrollments.
func insertWindowsMDMCommandForEnrollments(
	t *testing.T, ds *Datastore, cmd *fleet.MDMWindowsCommand, devs ...*fleet.MDMWindowsEnrolledDevice,
) error {
	enrollmentIDs := make([]uint, 0, len(devs))
	for _, d := range devs {
		require.NotZero(t, d.ID, "enrollment %s has no ID", d.MDMHardwareID)
		enrollmentIDs = append(enrollmentIDs, d.ID)
	}
	return ds.mdmWindowsInsertCommandForEnrollmentIDsDB(t.Context(), ds.primary, enrollmentIDs, cmd)
}

func testMDMWindowsBulkInsertCommands(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	t.Run("empty list is a noop", func(t *testing.T) {
		err := ds.MDMWindowsBulkInsertCommands(ctx, nil)
		require.NoError(t, err)
	})

	t.Run("inserts multiple commands in one query", func(t *testing.T) {
		cmds := []*fleet.MDMWindowsCommand{
			{CommandUUID: uuid.NewString(), RawCommand: []byte("<Exec>1</Exec>"), TargetLocURI: "./test/uri1"},
			{CommandUUID: uuid.NewString(), RawCommand: []byte("<Exec>2</Exec>"), TargetLocURI: "./test/uri2"},
			{CommandUUID: uuid.NewString(), RawCommand: []byte("<Exec>3</Exec>"), TargetLocURI: "./test/uri3"},
		}
		err := ds.MDMWindowsBulkInsertCommands(ctx, cmds)
		require.NoError(t, err)

		// Verify all commands were inserted
		for _, cmd := range cmds {
			var count int
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				return sqlx.GetContext(ctx, q, &count, `SELECT COUNT(*) FROM windows_mdm_commands WHERE command_uuid = ?`, cmd.CommandUUID)
			})
			require.Equal(t, 1, count, "command %s should exist", cmd.CommandUUID)
		}
	})

	t.Run("duplicates are silently ignored", func(t *testing.T) {
		cmdUUID := uuid.NewString()
		cmds := []*fleet.MDMWindowsCommand{
			{CommandUUID: cmdUUID, RawCommand: []byte("<Exec>first</Exec>"), TargetLocURI: "./test/dup"},
		}
		err := ds.MDMWindowsBulkInsertCommands(ctx, cmds)
		require.NoError(t, err)

		// Insert the same command again — should not error
		err = ds.MDMWindowsBulkInsertCommands(ctx, cmds)
		require.NoError(t, err)

		// Verify only one row exists
		var count int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &count, `SELECT COUNT(*) FROM windows_mdm_commands WHERE command_uuid = ?`, cmdUUID)
		})
		require.Equal(t, 1, count)
	})

	t.Run("works with MDMWindowsEnqueueCommandAndUpsertHostProfiles", func(t *testing.T) {
		// Enroll a device so we can enqueue commands
		d := &fleet.MDMWindowsEnrolledDevice{
			MDMDeviceID:            uuid.New().String(),
			MDMHardwareID:          uuid.New().String() + uuid.New().String(),
			MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
			MDMDeviceType:          "CIMClient_Windows",
			MDMDeviceName:          "DESKTOP-BULK",
			MDMEnrollType:          "ProgrammaticEnrollment",
			MDMEnrollUserID:        "",
			MDMEnrollProtoVersion:  "5.0",
			MDMEnrollClientVersion: "10.0.19045.2965",
			MDMNotInOOBE:           false,
			HostUUID:               uuid.NewString(),
		}
		err := ds.MDMWindowsInsertEnrolledDevice(ctx, d)
		require.NoError(t, err)

		profUUID := InsertWindowsProfileForTest(t, ds, 0)
		cmdUUID := uuid.NewString()
		cmd := &fleet.MDMWindowsCommand{
			CommandUUID:  cmdUUID,
			RawCommand:   []byte("<Exec>bulk</Exec>"),
			TargetLocURI: "./test/bulk",
		}

		// Bulk-insert the command first
		err = ds.MDMWindowsBulkInsertCommands(ctx, []*fleet.MDMWindowsCommand{cmd})
		require.NoError(t, err)

		// Then enqueue without re-inserting the command
		payload := []*fleet.MDMWindowsBulkUpsertHostProfilePayload{
			{
				ProfileUUID:   profUUID,
				ProfileName:   "bulk-prof",
				HostUUID:      d.HostUUID,
				CommandUUID:   cmdUUID,
				OperationType: fleet.MDMOperationTypeInstall,
				Status:        &fleet.MDMDeliveryPending,
				Checksum:      []byte("checksum-bulk"),
			},
		}
		err = ds.MDMWindowsEnqueueCommandAndUpsertHostProfiles(ctx, []string{d.HostUUID}, cmd, payload)
		require.NoError(t, err)

		// Verify the profile was upserted
		var hostProfiles []*fleet.MDMWindowsProfilePayload
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &hostProfiles,
				`SELECT profile_uuid, host_uuid, command_uuid FROM host_mdm_windows_profiles WHERE host_uuid = ?`, d.HostUUID)
		})
		require.Len(t, hostProfiles, 1)
		require.Equal(t, profUUID, hostProfiles[0].ProfileUUID)
		require.Equal(t, cmdUUID, hostProfiles[0].CommandUUID)

		// Verify the command was enqueued in the command queue
		var queueCount int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &queueCount,
				`SELECT COUNT(*) FROM windows_mdm_command_queue WHERE command_uuid = ?`, cmdUUID)
		})
		require.Equal(t, 1, queueCount)
	})

	t.Run("marks only the latest enrollment on re-enrollment", func(t *testing.T) {
		hostUUID := uuid.NewString()
		newDevice := func() *fleet.MDMWindowsEnrolledDevice {
			return &fleet.MDMWindowsEnrolledDevice{
				MDMDeviceID:            uuid.New().String(),
				MDMHardwareID:          uuid.New().String() + uuid.New().String(),
				MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
				MDMDeviceType:          "CIMClient_Windows",
				MDMDeviceName:          "DESKTOP-REENROLL",
				MDMEnrollType:          "ProgrammaticEnrollment",
				MDMEnrollProtoVersion:  "5.0",
				MDMEnrollClientVersion: "10.0.19045.2965",
				HostUUID:               hostUUID,
			}
		}
		// A re-enrollment: two enrollment rows share one host UUID. The queue insert targets MAX(id), so only the newer row gets the
		// command. The stale row must NOT be flagged, or it would be stranded at has_pending_commands=1 forever (the recompute-on-ack
		// only runs against the responding enrollment).
		stale := newDevice()
		require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, stale))
		newer := newDevice()
		require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, newer))

		profUUID := InsertWindowsProfileForTest(t, ds, 0)
		cmdUUID := uuid.NewString()
		cmd := &fleet.MDMWindowsCommand{CommandUUID: cmdUUID, RawCommand: []byte("<Replace>reenroll</Replace>"), TargetLocURI: "./test/reenroll"}
		// Enqueue only inserts the queue row, so the command must already exist in windows_mdm_commands (FK).
		require.NoError(t, ds.MDMWindowsBulkInsertCommands(ctx, []*fleet.MDMWindowsCommand{cmd}))
		payload := []*fleet.MDMWindowsBulkUpsertHostProfilePayload{{
			ProfileUUID: profUUID, ProfileName: "reenroll-prof", HostUUID: hostUUID, CommandUUID: cmdUUID,
			OperationType: fleet.MDMOperationTypeInstall, Status: &fleet.MDMDeliveryPending, Checksum: []byte("reenroll-chk"),
		}}
		require.NoError(t, ds.MDMWindowsEnqueueCommandAndUpsertHostProfiles(ctx, []string{hostUUID}, cmd, payload))

		flagByDeviceID := func(mdmDeviceID string) bool {
			var v bool
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				return sqlx.GetContext(ctx, q, &v, `SELECT has_pending_commands FROM mdm_windows_enrollments WHERE mdm_device_id = ?`, mdmDeviceID)
			})
			return v
		}
		require.True(t, flagByDeviceID(newer.MDMDeviceID), "the latest enrollment (where the command was queued) must be flagged")
		require.False(t, flagByDeviceID(stale.MDMDeviceID), "the stale re-enrollment row must NOT be flagged; no command points at it")
	})
}

func testMDMWindowsInsertCommandAndUpsertHostProfilesForHosts(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	newEnrolledDevice := func() *fleet.MDMWindowsEnrolledDevice {
		return &fleet.MDMWindowsEnrolledDevice{
			MDMDeviceID:            uuid.New().String(),
			MDMHardwareID:          uuid.New().String() + uuid.New().String(),
			MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
			MDMDeviceType:          "CIMClient_Windows",
			MDMDeviceName:          "DESKTOP-1C3ARC1",
			MDMEnrollType:          "ProgrammaticEnrollment",
			MDMEnrollUserID:        "",
			MDMEnrollProtoVersion:  "5.0",
			MDMEnrollClientVersion: "10.0.19045.2965",
			MDMNotInOOBE:           false,
			HostUUID:               uuid.NewString(),
		}
	}

	d1 := newEnrolledDevice()
	d2 := newEnrolledDevice()
	err := ds.MDMWindowsInsertEnrolledDevice(ctx, d1)
	require.NoError(t, err)
	err = ds.MDMWindowsInsertEnrolledDevice(ctx, d2)
	require.NoError(t, err)

	d1ID := mdmWindowsEnrollmentIDByHardwareID(ctx, t, ds, d1.MDMHardwareID)
	d2ID := mdmWindowsEnrollmentIDByHardwareID(ctx, t, ds, d2.MDMHardwareID)

	getAllHostProfiles := func() []*fleet.MDMWindowsProfilePayload {
		var hostProfiles []*fleet.MDMWindowsProfilePayload
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			stmt := `SELECT profile_uuid, host_uuid, status, operation_type, command_uuid, profile_name FROM host_mdm_windows_profiles ORDER BY host_uuid, profile_name`
			return sqlx.SelectContext(ctx, q, &hostProfiles, stmt)
		})
		return hostProfiles
	}

	t.Run("empty host list is a noop", func(t *testing.T) {
		cmd := &fleet.MDMWindowsCommand{
			CommandUUID:  uuid.NewString(),
			RawCommand:   []byte("<Exec></Exec>"),
			TargetLocURI: "./test/uri",
		}
		err := ds.MDMWindowsInsertCommandAndUpsertHostProfilesForHosts(ctx, []string{}, cmd, nil)
		require.NoError(t, err)
	})

	t.Run("inserts command and profiles for multiple hosts", func(t *testing.T) {
		profUUID1 := InsertWindowsProfileForTest(t, ds, 0)
		profUUID2 := InsertWindowsProfileForTest(t, ds, 0)

		cmdUUID := uuid.NewString()
		cmd := &fleet.MDMWindowsCommand{
			CommandUUID:  cmdUUID,
			RawCommand:   []byte("<Exec></Exec>"),
			TargetLocURI: "./test/uri",
		}

		payload := []*fleet.MDMWindowsBulkUpsertHostProfilePayload{
			{
				ProfileUUID:   profUUID1,
				ProfileName:   "prof1",
				HostUUID:      d1.HostUUID,
				CommandUUID:   cmdUUID,
				OperationType: fleet.MDMOperationTypeInstall,
				Status:        &fleet.MDMDeliveryPending,
				Checksum:      []byte("checksum1"),
			},
			{
				ProfileUUID:   profUUID2,
				ProfileName:   "prof2",
				HostUUID:      d2.HostUUID,
				CommandUUID:   cmdUUID,
				OperationType: fleet.MDMOperationTypeInstall,
				Status:        &fleet.MDMDeliveryPending,
				Checksum:      []byte("checksum2"),
			},
		}

		err := ds.MDMWindowsInsertCommandAndUpsertHostProfilesForHosts(ctx, []string{d1.HostUUID, d2.HostUUID}, cmd, payload)
		require.NoError(t, err)

		// Verify commands were enqueued
		cmds, err := ds.MDMWindowsGetPendingCommands(ctx, d1ID)
		require.NoError(t, err)
		require.Len(t, cmds, 1)
		cmds, err = ds.MDMWindowsGetPendingCommands(ctx, d2ID)
		require.NoError(t, err)
		require.Len(t, cmds, 1)

		// Verify host profiles were upserted
		hostProfs := getAllHostProfiles()
		require.Len(t, hostProfs, 2)
		// Verify both profiles are present with expected values
		for _, hp := range hostProfs {
			require.Equal(t, fleet.MDMOperationTypeInstall, hp.OperationType)
			require.Equal(t, &fleet.MDMDeliveryPending, hp.Status)
			require.Equal(t, cmdUUID, hp.CommandUUID)
		}

		// the enqueue leaves the rollup to the caller
		require.Empty(t, readWindowsProfilesStatusRollup(t, ds))
		require.NoError(t, ds.RefreshMDMWindowsProfilesStatusRollup(ctx, []string{d1.HostUUID, d2.HostUUID}))
		require.Equal(t, map[string]string{d1.HostUUID: "pending", d2.HostUUID: "pending"}, readWindowsProfilesStatusRollup(t, ds))
	})

	t.Run("duplicate command insert is silently ignored", func(t *testing.T) {
		profUUID := InsertWindowsProfileForTest(t, ds, 0)
		cmdUUID := uuid.NewString()
		cmd := &fleet.MDMWindowsCommand{
			CommandUUID:  cmdUUID,
			RawCommand:   []byte("<Exec></Exec>"),
			TargetLocURI: "./test/uri",
		}

		// Insert the command first via bulk insert
		err := ds.MDMWindowsBulkInsertCommands(ctx, []*fleet.MDMWindowsCommand{cmd})
		require.NoError(t, err)

		// Calling InsertCommandAndUpsert with the same command UUID should
		// silently skip the command INSERT (INSERT IGNORE) and proceed
		// with the queue + upsert.
		payload := []*fleet.MDMWindowsBulkUpsertHostProfilePayload{
			{
				ProfileUUID:   profUUID,
				ProfileName:   "prof-dup",
				HostUUID:      d1.HostUUID,
				CommandUUID:   cmdUUID,
				OperationType: fleet.MDMOperationTypeInstall,
				Status:        &fleet.MDMDeliveryPending,
				Checksum:      []byte("checksum-dup"),
			},
		}
		err = ds.MDMWindowsInsertCommandAndUpsertHostProfilesForHosts(ctx, []string{d1.HostUUID}, cmd, payload)
		require.NoError(t, err)
	})

	t.Run("upserts update existing host profiles", func(t *testing.T) {
		profUUID := InsertWindowsProfileForTest(t, ds, 0)
		cmdUUID1 := uuid.NewString()
		cmd1 := &fleet.MDMWindowsCommand{
			CommandUUID:  cmdUUID1,
			RawCommand:   []byte("<Exec></Exec>"),
			TargetLocURI: "./test/uri",
		}
		payload1 := []*fleet.MDMWindowsBulkUpsertHostProfilePayload{
			{
				ProfileUUID:   profUUID,
				ProfileName:   "prof-upsert",
				HostUUID:      d1.HostUUID,
				CommandUUID:   cmdUUID1,
				OperationType: fleet.MDMOperationTypeInstall,
				Status:        &fleet.MDMDeliveryPending,
				Checksum:      []byte("checksum-v1"),
			},
		}

		err := ds.MDMWindowsInsertCommandAndUpsertHostProfilesForHosts(ctx, []string{d1.HostUUID}, cmd1, payload1)
		require.NoError(t, err)

		// Now upsert with a new command and updated status
		cmdUUID2 := uuid.NewString()
		cmd2 := &fleet.MDMWindowsCommand{
			CommandUUID:  cmdUUID2,
			RawCommand:   []byte("<Exec></Exec>"),
			TargetLocURI: "./test/uri",
		}
		payload2 := []*fleet.MDMWindowsBulkUpsertHostProfilePayload{
			{
				ProfileUUID:   profUUID,
				ProfileName:   "prof-upsert-updated",
				HostUUID:      d1.HostUUID,
				CommandUUID:   cmdUUID2,
				OperationType: fleet.MDMOperationTypeRemove,
				Status:        &fleet.MDMDeliveryVerifying,
				Checksum:      []byte("checksum-v2"),
			},
		}

		err = ds.MDMWindowsInsertCommandAndUpsertHostProfilesForHosts(ctx, []string{d1.HostUUID}, cmd2, payload2)
		require.NoError(t, err)

		// Verify the profile was updated (not duplicated)
		var profiles []*fleet.MDMWindowsProfilePayload
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			stmt := `SELECT profile_uuid, host_uuid, status, operation_type, command_uuid, profile_name FROM host_mdm_windows_profiles WHERE profile_uuid = ? AND host_uuid = ?`
			return sqlx.SelectContext(ctx, q, &profiles, stmt, profUUID, d1.HostUUID)
		})
		require.Len(t, profiles, 1)
		require.Equal(t, cmdUUID2, profiles[0].CommandUUID)
		require.Equal(t, fleet.MDMOperationTypeRemove, profiles[0].OperationType)
		require.Equal(t, &fleet.MDMDeliveryVerifying, profiles[0].Status)
		require.Equal(t, "prof-upsert-updated", profiles[0].ProfileName)
	})

	t.Run("batching works correctly", func(t *testing.T) {
		// Set a small batch size to force multiple batches
		ds.testUpsertMDMDesiredProfilesBatchSize = 1

		profUUID1 := InsertWindowsProfileForTest(t, ds, 0)
		profUUID2 := InsertWindowsProfileForTest(t, ds, 0)
		cmdUUID := uuid.NewString()
		cmd := &fleet.MDMWindowsCommand{
			CommandUUID:  cmdUUID,
			RawCommand:   []byte("<Exec></Exec>"),
			TargetLocURI: "./test/uri",
		}
		payload := []*fleet.MDMWindowsBulkUpsertHostProfilePayload{
			{
				ProfileUUID:   profUUID1,
				ProfileName:   "prof-batch1",
				HostUUID:      d1.HostUUID,
				CommandUUID:   cmdUUID,
				OperationType: fleet.MDMOperationTypeInstall,
				Status:        &fleet.MDMDeliveryPending,
				Checksum:      []byte("checksum-batch1"),
			},
			{
				ProfileUUID:   profUUID2,
				ProfileName:   "prof-batch2",
				HostUUID:      d2.HostUUID,
				CommandUUID:   cmdUUID,
				OperationType: fleet.MDMOperationTypeInstall,
				Status:        &fleet.MDMDeliveryPending,
				Checksum:      []byte("checksum-batch2"),
			},
		}

		err := ds.MDMWindowsInsertCommandAndUpsertHostProfilesForHosts(ctx, []string{d1.HostUUID, d2.HostUUID}, cmd, payload)
		require.NoError(t, err)

		// Verify both hosts got their commands despite batching
		cmds, err := ds.MDMWindowsGetPendingCommands(ctx, d1ID)
		require.NoError(t, err)
		found := false
		for _, c := range cmds {
			if c.CommandUUID == cmdUUID {
				found = true
				break
			}
		}
		require.True(t, found, "expected command for d1")

		cmds, err = ds.MDMWindowsGetPendingCommands(ctx, d2ID)
		require.NoError(t, err)
		found = false
		for _, c := range cmds {
			if c.CommandUUID == cmdUUID {
				found = true
				break
			}
		}
		require.True(t, found, "expected command for d2")

		// Reset batch size
		ds.testUpsertMDMDesiredProfilesBatchSize = 0
	})
}

func testMDMWindowsGetPendingCommands(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	d := &fleet.MDMWindowsEnrolledDevice{
		MDMDeviceID:            uuid.New().String(),
		MDMHardwareID:          uuid.New().String() + uuid.New().String(),
		MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
		MDMDeviceType:          "CIMClient_Windows",
		MDMDeviceName:          "DESKTOP-1C3ARC1",
		MDMEnrollType:          "ProgrammaticEnrollment",
		MDMEnrollUserID:        "",
		MDMEnrollProtoVersion:  "5.0",
		MDMEnrollClientVersion: "10.0.19045.2965",
		MDMNotInOOBE:           false,
		HostUUID:               uuid.NewString(),
	}
	err := ds.MDMWindowsInsertEnrolledDevice(ctx, d)
	require.NoError(t, err)

	dID := mdmWindowsEnrollmentIDByHardwareID(ctx, t, ds, d.MDMHardwareID)

	// device without commands
	cmds, err := ds.MDMWindowsGetPendingCommands(ctx, dID)
	require.NoError(t, err)
	require.Empty(t, cmds)

	// device with commands
	cmd := &fleet.MDMWindowsCommand{
		CommandUUID:  uuid.NewString(),
		RawCommand:   []byte("<Exec></Exec>"),
		TargetLocURI: "./test/uri",
	}
	err = ds.MDMWindowsInsertCommandForHosts(ctx, []string{d.HostUUID}, cmd)
	require.NoError(t, err)

	cmds, err = ds.MDMWindowsGetPendingCommands(ctx, dID)
	require.NoError(t, err)
	require.Len(t, cmds, 1)

	// non-existent enrollment
	cmds, err = ds.MDMWindowsGetPendingCommands(ctx, 0)
	require.NoError(t, err)
	require.Empty(t, cmds)
}

func testMDMWindowsPendingCommandsDeliveryOrder(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	newEnrollment := func(t *testing.T) (enrollmentID uint, hostUUID string) {
		d := &fleet.MDMWindowsEnrolledDevice{
			MDMDeviceID:            uuid.New().String(),
			MDMHardwareID:          uuid.New().String() + uuid.New().String(),
			MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
			MDMDeviceType:          "CIMClient_Windows",
			MDMDeviceName:          "DESKTOP-1C3ARC1",
			MDMEnrollType:          "ProgrammaticEnrollment",
			MDMEnrollProtoVersion:  "5.0",
			MDMEnrollClientVersion: "10.0.19045.2965",
			HostUUID:               uuid.NewString(),
		}
		require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, d))
		return mdmWindowsEnrollmentIDByHardwareID(ctx, t, ds, d.MDMHardwareID), d.HostUUID
	}

	// Insert order is the reverse of command_uuid order, so a tie broken by command_uuid returns these backwards.
	newBurst := func() []*fleet.MDMWindowsCommand {
		var cmds []*fleet.MDMWindowsCommand
		for i, prefix := range []string{"zzz-", "mmm-", "aaa-"} {
			cmds = append(cmds, &fleet.MDMWindowsCommand{
				CommandUUID:  prefix + uuid.NewString(),
				RawCommand:   []byte(fmt.Sprintf("<Exec>%d</Exec>", i)),
				TargetLocURI: fmt.Sprintf("./test/uri/%d", i),
			})
		}
		return cmds
	}
	uuidsOf := func(cmds []*fleet.MDMWindowsCommand) []string {
		out := make([]string, 0, len(cmds))
		for _, cmd := range cmds {
			out = append(out, cmd.CommandUUID)
		}
		return out
	}
	// Force the tie rather than depend on the inserts landing in the same second.
	setCreatedAt := func(t *testing.T, createdAt string, cmdUUIDs []string) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			stmt, args, err := sqlx.In(`UPDATE windows_mdm_commands SET created_at = ? WHERE command_uuid IN (?)`, createdAt, cmdUUIDs)
			if err != nil {
				return err
			}
			_, err = q.ExecContext(ctx, stmt, args...)
			return err
		})
	}
	enqueue := func(t *testing.T, enrollmentID uint, cmdUUIDs []string) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			for _, cmdUUID := range cmdUUIDs {
				if _, err := q.ExecContext(ctx,
					`INSERT INTO windows_mdm_command_queue (enrollment_id, command_uuid) VALUES (?, ?)`, enrollmentID, cmdUUID); err != nil {
					return err
				}
			}
			return nil
		})
	}
	pending := func(t *testing.T, enrollmentID uint) []string {
		cmds, err := ds.MDMWindowsGetPendingCommands(ctx, enrollmentID)
		require.NoError(t, err)
		return uuidsOf(cmds)
	}
	const sameSecond = "2026-01-01 00:00:00"

	t.Run("single-row inserts", func(t *testing.T) {
		enrollmentID, hostUUID := newEnrollment(t)
		burst := newBurst()
		for _, cmd := range burst {
			require.NoError(t, ds.MDMWindowsInsertCommandForHosts(ctx, []string{hostUUID}, cmd))
		}
		setCreatedAt(t, sameSecond, uuidsOf(burst))
		require.Equal(t, uuidsOf(burst), pending(t, enrollmentID))
	})

	t.Run("multi-row insert", func(t *testing.T) {
		enrollmentID, _ := newEnrollment(t)
		burst := newBurst()
		require.NoError(t, ds.MDMWindowsBulkInsertCommands(ctx, burst))
		enqueue(t, enrollmentID, uuidsOf(burst))
		setCreatedAt(t, sameSecond, uuidsOf(burst))
		require.Equal(t, uuidsOf(burst), pending(t, enrollmentID))
	})

	t.Run("older created_at beats higher id", func(t *testing.T) {
		// Rows that predate the id column were backfilled in primary-key order, so this is the shape they can have.
		enrollmentID, hostUUID := newEnrollment(t)
		burst := newBurst()
		for _, cmd := range burst {
			require.NoError(t, ds.MDMWindowsInsertCommandForHosts(ctx, []string{hostUUID}, cmd))
		}
		setCreatedAt(t, sameSecond, uuidsOf(burst))
		last := burst[len(burst)-1].CommandUUID
		setCreatedAt(t, "2025-12-31 00:00:00", []string{last})
		want := append([]string{last}, uuidsOf(burst[:len(burst)-1])...)
		require.Equal(t, want, pending(t, enrollmentID))
	})
}

func testMDMWindowsPollScheduleRelaxed(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	d := &fleet.MDMWindowsEnrolledDevice{
		MDMDeviceID:            uuid.New().String(),
		MDMHardwareID:          uuid.New().String() + uuid.New().String(),
		MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
		MDMDeviceType:          "CIMClient_Windows",
		MDMDeviceName:          "DESKTOP-POLL",
		MDMEnrollType:          "ProgrammaticEnrollment",
		MDMEnrollProtoVersion:  "5.0",
		MDMEnrollClientVersion: "10.0.19045.2965",
		HostUUID:               uuid.NewString(),
	}
	require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, d))
	enrollmentID := mdmWindowsEnrollmentIDByHardwareID(ctx, t, ds, d.MDMHardwareID)

	// reload reads the enrollment the way the management session does (by device id); reloadState reads it the way GetOrbitConfig does (by
	// host UUID). Both must observe the persisted columns.
	reload := func() *fleet.MDMWindowsEnrolledDevice {
		got, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, d.MDMDeviceID)
		require.NoError(t, err)
		return got
	}
	reloadState := func() *fleet.MDMWindowsHostConfigState {
		state, err := ds.GetMDMWindowsHostConfigState(ctx, d.HostUUID)
		require.NoError(t, err)
		return state
	}

	// New enrollment defaults to the aggressive (not-relaxed) schedule and not-sync-capable.
	require.False(t, reload().PollScheduleRelaxed)

	// MDMWindowsEnqueuePollScheduleCommand records the intended (relaxed) schedule and queues the Replace in one transaction; the poll command
	// is excluded from has_pending_commands so tuning the poll never triggers a wake on its own.
	pollCmd := &fleet.MDMWindowsCommand{
		CommandUUID:  uuid.NewString(),
		RawCommand:   []byte("<Replace></Replace>"),
		TargetLocURI: syncml.DMClientPollIntervalLocURI,
	}
	require.NoError(t, ds.MDMWindowsEnqueuePollScheduleCommand(ctx, enrollmentID, pollCmd, true))
	require.True(t, reload().PollScheduleRelaxed, "intended schedule should be recorded as relaxed")

	pending, err := ds.MDMWindowsGetPendingCommands(ctx, enrollmentID)
	require.NoError(t, err)
	require.Len(t, pending, 1, "the poll Replace should be queued for delivery")
	require.Equal(t, pollCmd.CommandUUID, pending[0].CommandUUID)
	require.False(t, reloadState().HasPendingCommands, "internal poll Replace must not set has_pending_commands")

	// fleetd_sync_capable round-trip: default false; the orbit-config setter flips it; both the config-state getter (GetOrbitConfig) and the
	// enrolled-device getter (the management session's reconcile) must observe the persisted value.
	require.False(t, reloadState().FleetdSyncCapable, "default should be not-capable")
	require.False(t, reload().FleetdSyncCapable)

	require.NoError(t, ds.SetMDMWindowsEnrollmentFleetdSyncCapable(ctx, d.HostUUID, true))
	require.True(t, reloadState().FleetdSyncCapable)
	require.True(t, reload().FleetdSyncCapable, "management session must see the persisted capability")

	require.NoError(t, ds.SetMDMWindowsEnrollmentFleetdSyncCapable(ctx, d.HostUUID, false))
	require.False(t, reloadState().FleetdSyncCapable)
}

func testMDMWindowsGetHostConfigState(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// no enrollment for this host UUID -> NotFound
	_, err := ds.GetMDMWindowsHostConfigState(ctx, uuid.NewString())
	require.True(t, fleet.IsNotFound(err))

	d := &fleet.MDMWindowsEnrolledDevice{
		MDMDeviceID:            uuid.New().String(),
		MDMHardwareID:          uuid.New().String() + uuid.New().String(),
		MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
		MDMDeviceType:          "CIMClient_Windows",
		MDMDeviceName:          "DESKTOP-CFGSTATE",
		MDMEnrollType:          "ProgrammaticEnrollment",
		MDMEnrollProtoVersion:  "5.0",
		MDMEnrollClientVersion: "10.0.19045.2965",
		HostUUID:               uuid.NewString(),
	}
	require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, d))

	// enrolled, no commands -> awaiting None, no pending commands
	state, err := ds.GetMDMWindowsHostConfigState(ctx, d.HostUUID)
	require.NoError(t, err)
	require.Equal(t, fleet.WindowsMDMAwaitingConfigurationNone, state.AwaitingConfiguration)
	require.False(t, state.HasPendingCommands)
	require.NotZero(t, state.EnrollmentID)
	require.WithinDuration(t, time.Now(), state.EnrolledAt, time.Minute)
	require.Empty(t, state.AccountSID)
	require.NoError(t, ds.SetMDMWindowsEnrollmentAccountSID(ctx, state.EnrollmentID, d.MDMEnrollUserID, fleet.WindowsSystemAccountSID))

	// queue a command -> has pending commands
	cmd := &fleet.MDMWindowsCommand{CommandUUID: uuid.NewString(), RawCommand: []byte("<Exec></Exec>"), TargetLocURI: "./test/uri"}
	require.NoError(t, ds.MDMWindowsInsertCommandForHosts(ctx, []string{d.HostUUID}, cmd))

	state, err = ds.GetMDMWindowsHostConfigState(ctx, d.HostUUID)
	require.NoError(t, err)
	require.True(t, state.HasPendingCommands)
	require.Equal(t, fleet.WindowsSystemAccountSID, state.AccountSID)
	// The ack -> not-pending transition (SaveResponse soft-dequeue plus the per-session MDMWindowsRefreshHasPendingCommands) is covered by testSaveResponse.

	// awaiting_configuration is reflected in the combined read
	_, err = ds.SetMDMWindowsAwaitingConfiguration(ctx, d.MDMDeviceID, fleet.WindowsMDMAwaitingConfigurationNone, fleet.WindowsMDMAwaitingConfigurationPending)
	require.NoError(t, err)
	state, err = ds.GetMDMWindowsHostConfigState(ctx, d.HostUUID)
	require.NoError(t, err)
	require.Equal(t, fleet.WindowsMDMAwaitingConfigurationPending, state.AwaitingConfiguration)

	// Re-enrollment scoping: when a host has more than one enrollment row for the same UUID, the combined read must come from the latest
	// enrollment only (the query orders by created_at DESC, id DESC and takes one row). Give the now-stale enrollment a pending command, then
	// add a newer enrollment for the same host UUID with no pending commands and a distinct awaiting value, and confirm neither the stale
	// awaiting value nor its pending command leaks into the result.
	stalePending := &fleet.MDMWindowsCommand{CommandUUID: uuid.NewString(), RawCommand: []byte("<Exec></Exec>"), TargetLocURI: "./test/stale"}
	require.NoError(t, ds.MDMWindowsInsertCommandForHosts(ctx, []string{d.HostUUID}, stalePending))
	state, err = ds.GetMDMWindowsHostConfigState(ctx, d.HostUUID)
	require.NoError(t, err)
	require.True(t, state.HasPendingCommands, "sanity: the stale enrollment has a pending command before re-enrollment")

	newer := &fleet.MDMWindowsEnrolledDevice{
		MDMDeviceID:            uuid.New().String(),
		MDMHardwareID:          uuid.New().String() + uuid.New().String(),
		MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
		MDMDeviceType:          "CIMClient_Windows",
		MDMDeviceName:          "DESKTOP-CFGSTATE",
		MDMEnrollType:          "ProgrammaticEnrollment",
		MDMEnrollProtoVersion:  "5.0",
		MDMEnrollClientVersion: "10.0.19045.2965",
		HostUUID:               d.HostUUID,
	}
	require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, newer))
	_, err = ds.SetMDMWindowsAwaitingConfiguration(ctx, newer.MDMDeviceID, fleet.WindowsMDMAwaitingConfigurationNone, fleet.WindowsMDMAwaitingConfigurationActive)
	require.NoError(t, err)

	state, err = ds.GetMDMWindowsHostConfigState(ctx, d.HostUUID)
	require.NoError(t, err)
	require.Equal(t, fleet.WindowsMDMAwaitingConfigurationActive, state.AwaitingConfiguration,
		"combined read must reflect the latest enrollment, not the stale one (Pending)")
	require.False(t, state.HasPendingCommands,
		"a pending command on the stale enrollment must not leak into the latest enrollment's state")

	// Internal poll-schedule commands are excluded from the pending-command signal: a pending poll Replace on the latest enrollment must NOT
	// set HasPendingCommands (tuning the poll should not itself request a wake).
	pollCmd := &fleet.MDMWindowsCommand{CommandUUID: uuid.NewString(), RawCommand: []byte("<Replace></Replace>"), TargetLocURI: syncml.DMClientPollIntervalLocURI}
	require.NoError(t, ds.MDMWindowsInsertCommandForHosts(ctx, []string{d.HostUUID}, pollCmd))
	state, err = ds.GetMDMWindowsHostConfigState(ctx, d.HostUUID)
	require.NoError(t, err)
	require.False(t, state.HasPendingCommands, "a pending poll-schedule command must not count as a pending command")

	// A non-poll pending command on the same (latest) enrollment still sets the signal, proving the exclusion is specific to the poll LocURI
	// and not a blanket suppression.
	realCmd := &fleet.MDMWindowsCommand{CommandUUID: uuid.NewString(), RawCommand: []byte("<Exec></Exec>"), TargetLocURI: "./test/real"}
	require.NoError(t, ds.MDMWindowsInsertCommandForHosts(ctx, []string{d.HostUUID}, realCmd))
	state, err = ds.GetMDMWindowsHostConfigState(ctx, d.HostUUID)
	require.NoError(t, err)
	require.True(t, state.HasPendingCommands, "a non-poll pending command must still count")
}

func testMDMWindowsGetESPReleaseAckStatus(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	dev := createEnrolledDevice(t, ds)

	const releaseURI = "./User/Vendor/MSFT/DMClient/Provider/Fleet/FirstSyncStatus/ServerHasFinishedProvisioning"
	const attemptPrefix = "esp-release-"

	// insertCmd queues a command for dev.
	insertCmd := func(t *testing.T, cmdUUID, uri string) {
		t.Helper()
		require.NoError(t, insertWindowsMDMCommandForEnrollments(t, ds, &fleet.MDMWindowsCommand{
			CommandUUID:  cmdUUID,
			RawCommand:   []byte("<Replace/>"),
			TargetLocURI: uri,
		}, dev))
	}
	insertAttempt := func(t *testing.T, uri string) string {
		t.Helper()
		cmdUUID := attemptPrefix + uuid.NewString()
		insertCmd(t, cmdUUID, uri)
		return cmdUUID
	}
	// ackAttempt mirrors MDMWindowsSaveResponse's ack transaction (result row insert + acked_at stamp) with
	// direct inserts: the only datastore method that records results is SaveResponse itself, which needs a full
	// SyncML envelope. Same convention as testMDMWindowsCommandResults.
	ackAttempt := func(t *testing.T, cmdUUID, statusCode string) {
		t.Helper()
		compressed, err := compressWindowsMDMResponse([]byte("resp"))
		require.NoError(t, err)
		res, err := ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO windows_mdm_responses (enrollment_id, raw_response_gz) VALUES (?, ?)`, dev.ID, compressed)
		require.NoError(t, err)
		responseID, err := res.LastInsertId()
		require.NoError(t, err)
		_, err = ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO windows_mdm_command_results (enrollment_id, command_uuid, raw_result, response_id, status_code) VALUES (?, ?, '', ?, ?)`,
			dev.ID, cmdUUID, responseID, statusCode)
		require.NoError(t, err)
		_, err = ds.writer(ctx).ExecContext(ctx,
			`UPDATE windows_mdm_command_queue SET acked_at = NOW(6) WHERE enrollment_id = ? AND command_uuid = ?`,
			dev.ID, cmdUUID)
		require.NoError(t, err)
	}
	requireAck := func(t *testing.T, enrollmentID uint, want fleet.MDMWindowsESPReleaseAckStatus) {
		t.Helper()
		ack, err := ds.MDMWindowsGetESPReleaseAckStatus(ctx, enrollmentID, releaseURI, attemptPrefix)
		require.NoError(t, err)
		require.Equal(t, &want, ack)
	}

	// No attempts queued at all.
	requireAck(t, dev.ID, fleet.MDMWindowsESPReleaseAckStatus{})

	// Commands targeting other URIs don't count as attempts.
	otherURIUUID := insertAttempt(t, "./Device/Vendor/MSFT/DMClient/Provider/Fleet/FirstSyncStatus/ServerHasFinishedProvisioning")
	ackAttempt(t, otherURIUUID, "200")
	requireAck(t, dev.ID, fleet.MDMWindowsESPReleaseAckStatus{})

	// A command targeting the release URI WITHOUT the Fleet attempt prefix (e.g. an admin-enqueued raw
	// command) doesn't count either: it must neither trigger the resend phase nor complete the ESP.
	rawCmdUUID := uuid.NewString()
	insertCmd(t, rawCmdUUID, releaseURI)
	ackAttempt(t, rawCmdUUID, "200")
	requireAck(t, dev.ID, fleet.MDMWindowsESPReleaseAckStatus{})

	// One queued attempt, no response yet: in flight.
	firstAttempt := insertAttempt(t, releaseURI)
	requireAck(t, dev.ID, fleet.MDMWindowsESPReleaseAckStatus{Attempted: true, HasUnacked: true})

	// The device rejects it with 405 (user MDM context not initialized yet).
	ackAttempt(t, firstAttempt, "405")
	requireAck(t, dev.ID, fleet.MDMWindowsESPReleaseAckStatus{Attempted: true, LatestStatus: "405"})

	// A retry is queued: back in flight, latest acked status still the 405.
	retryAttempt := insertAttempt(t, releaseURI)
	requireAck(t, dev.ID, fleet.MDMWindowsESPReleaseAckStatus{Attempted: true, HasUnacked: true, LatestStatus: "405"})

	// The retry acks 200: release confirmed, and the latest status reflects the newest ack.
	ackAttempt(t, retryAttempt, "200")
	requireAck(t, dev.ID, fleet.MDMWindowsESPReleaseAckStatus{Attempted: true, Acked200: true, LatestStatus: "200"})

	// Another enrollment's attempts are invisible.
	otherDev := createEnrolledDevice(t, ds)
	requireAck(t, otherDev.ID, fleet.MDMWindowsESPReleaseAckStatus{})
}

func testMDMWindowsCommandResults(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	insertDB := func(t *testing.T, query string, args ...interface{}) (int64, error) {
		t.Helper()
		res, err := ds.writer(ctx).Exec(query, args...)
		if err != nil {
			return 0, err
		}
		return res.LastInsertId()
	}

	dev := createMDMWindowsEnrollment(ctx, t, ds)
	var enrollmentID uint
	require.NoError(t, sqlx.GetContext(ctx, ds.writer(ctx), &enrollmentID, `SELECT id FROM mdm_windows_enrollments WHERE mdm_device_id = ?`, dev.MDMDeviceID))
	_, err := ds.writer(ctx).ExecContext(ctx,
		`UPDATE mdm_windows_enrollments SET host_uuid = ? WHERE id = ?`, dev.HostUUID, enrollmentID)
	require.NoError(t, err)

	rawCmd := "some-command"
	cmdUUID := "some-uuid"
	cmdTarget := "some-target-loc-uri"
	_, err = insertDB(t, `INSERT INTO windows_mdm_commands (command_uuid, raw_command, target_loc_uri) VALUES (?, ?, ?)`, cmdUUID, rawCmd, cmdTarget)
	require.NoError(t, err)

	rawResponse := []byte("some-response")
	compressedResponse, err := compressWindowsMDMResponse(rawResponse)
	require.NoError(t, err)
	responseID, err := insertDB(t, `INSERT INTO windows_mdm_responses (enrollment_id, raw_response_gz) VALUES (?, ?)`, enrollmentID, compressedResponse)
	require.NoError(t, err)

	rawResult := []byte("some-result")
	statusCode := "200"
	_, err = insertDB(t, `INSERT INTO windows_mdm_command_results (enrollment_id, command_uuid, raw_result, response_id, status_code) VALUES (?, ?, ?, ?, ?)`, enrollmentID, cmdUUID, rawResult, responseID, statusCode)
	require.NoError(t, err)

	// Create multiple command queue entries to ensure no duplicated rows.
	dev2 := createEnrolledDevice(t, ds)
	dev3 := createEnrolledDevice(t, ds)
	var enrollmentID2 uint
	var enrollmentID3 uint
	require.NoError(t, sqlx.GetContext(ctx, ds.writer(ctx), &enrollmentID2,
		`SELECT id FROM mdm_windows_enrollments WHERE mdm_device_id = ?`, dev2.MDMDeviceID))
	require.NoError(t, sqlx.GetContext(ctx, ds.writer(ctx), &enrollmentID3,
		`SELECT id FROM mdm_windows_enrollments WHERE mdm_device_id = ?`, dev3.MDMDeviceID))

	// Insert queue entries for both enrollments that have not replied, plus the acked entry of the host that has.
	_, err = ds.writer(ctx).ExecContext(
		ctx,
		`INSERT INTO windows_mdm_command_queue (enrollment_id, command_uuid, acked_at)
         VALUES (?, ?, NOW(6)), (?, ?, NULL), (?, ?, NULL)`,
		enrollmentID, cmdUUID,
		enrollmentID2, cmdUUID,
		enrollmentID3, cmdUUID,
	)
	require.NoError(t, err)

	p, err := ds.GetMDMCommandPlatform(ctx, cmdUUID)
	require.NoError(t, err)
	require.Equal(t, "windows", p)

	// One host replied, so the other two are still pending, and none of the three is duplicated.
	results, err := ds.GetMDMWindowsCommandResults(ctx, cmdUUID, "")
	require.NoError(t, err)
	require.Len(t, results, 3)
	resultsByHost := make(map[string]fleet.MDMCommandResult, len(results))
	for _, r := range results {
		resultsByHost[r.HostUUID] = *r
	}
	require.Len(t, resultsByHost, 3)
	require.Equal(t, cmdUUID, resultsByHost[dev.HostUUID].CommandUUID)
	require.Equal(t, rawResponse, resultsByHost[dev.HostUUID].Result)
	require.Equal(t, cmdTarget, resultsByHost[dev.HostUUID].RequestType)
	require.Equal(t, statusCode, resultsByHost[dev.HostUUID].Status)
	require.Empty(t, resultsByHost[dev.HostUUID].Hostname) // populated only at the service layer
	require.Equal(t, rawCmd, string(resultsByHost[dev.HostUUID].Payload))
	require.Equal(t, "101", resultsByHost[dev2.HostUUID].Status)
	require.Equal(t, "101", resultsByHost[dev3.HostUUID].Status)

	// With a host filter, the host that replied gets its result and a host that is still queued gets a pending one.
	results, err = ds.GetMDMWindowsCommandResults(ctx, cmdUUID, dev.HostUUID)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, rawResponse, results[0].Result)
	results, err = ds.GetMDMWindowsCommandResults(ctx, cmdUUID, dev2.HostUUID)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, dev2.HostUUID, results[0].HostUUID)
	require.Equal(t, "101", results[0].Status)
	require.Empty(t, results[0].Result)

	// A command with no results yet is pending (101) on each queued host.
	const pendingCmdUUID = "some-pending-uuid"
	_, err = insertDB(t, `INSERT INTO windows_mdm_commands (command_uuid, raw_command, target_loc_uri) VALUES (?, ?, ?)`, pendingCmdUUID, rawCmd, cmdTarget)
	require.NoError(t, err)
	_, err = ds.writer(ctx).ExecContext(ctx, `INSERT INTO windows_mdm_command_queue (enrollment_id, command_uuid) VALUES (?, ?), (?, ?)`,
		enrollmentID2, pendingCmdUUID, enrollmentID3, pendingCmdUUID)
	require.NoError(t, err)
	results, err = ds.GetMDMWindowsCommandResults(ctx, pendingCmdUUID, "")
	require.NoError(t, err)
	require.Len(t, results, 2)
	results, err = ds.GetMDMWindowsCommandResults(ctx, pendingCmdUUID, dev2.HostUUID)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, dev2.HostUUID, results[0].HostUUID)
	require.Equal(t, "101", results[0].Status)

	p, err = ds.GetMDMCommandPlatform(ctx, "unknown-cmd-uuid")
	require.True(t, fleet.IsNotFound(err))
	require.Empty(t, p)

	results, err = ds.GetMDMWindowsCommandResults(ctx, "unknown-cmd-uuid", "")
	require.NoError(t, err) // expect no error here, just no results
	require.Empty(t, results)
}

// mdmWindowsEnrollmentIDByHardwareID resolves an enrollment row's auto-increment id
// from its hardware id. MDMWindowsInsertEnrolledDevice does not populate the ID field
// on the inserted struct, and hardware_id is the only identifier guaranteed unique in
// tests that exercise the duplicate device_id / host_uuid case.
func mdmWindowsEnrollmentIDByHardwareID(ctx context.Context, t *testing.T, ds *Datastore, hwID string) uint {
	t.Helper()
	var id uint
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &id, `SELECT id FROM mdm_windows_enrollments WHERE mdm_hardware_id = ?`, hwID)
	})
	return id
}

func createMDMWindowsEnrollment(ctx context.Context, t *testing.T, ds *Datastore) *fleet.MDMWindowsEnrolledDevice {
	h, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-win-host-name",
		OsqueryHostID: ptr.String("1337"),
		NodeKey:       ptr.String("1337"),
		UUID:          "test-win-host-uuid",
		Platform:      "windows",
	})
	require.NoError(t, err)

	dev := &fleet.MDMWindowsEnrolledDevice{
		MDMDeviceID:            "test-device-id",
		MDMHardwareID:          "test-hardware-id",
		MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
		MDMDeviceType:          "dt",
		MDMDeviceName:          "dn",
		MDMEnrollType:          "et",
		MDMEnrollUserID:        "euid",
		MDMEnrollProtoVersion:  "epv",
		MDMEnrollClientVersion: "ecv",
		MDMNotInOOBE:           false,
		HostUUID:               h.UUID,
		LinkedHostID:           &h.ID,
	}

	require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, dev))
	return dev
}

func testMDMWindowsCommandResultsWithPendingResult(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	insertDB := func(t *testing.T, query string, args ...interface{}) (int64, error) {
		t.Helper()
		res, err := ds.writer(ctx).Exec(query, args...)
		if err != nil {
			return 0, err
		}
		return res.LastInsertId()
	}

	h, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-win-host-name",
		OsqueryHostID: ptr.String("1337"),
		NodeKey:       ptr.String("1337"),
		UUID:          "test-win-host-uuid",
		Platform:      "windows",
	})
	require.NoError(t, err)

	dev := &fleet.MDMWindowsEnrolledDevice{
		MDMDeviceID:            "test-device-id",
		MDMHardwareID:          "test-hardware-id",
		MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
		MDMDeviceType:          "dt",
		MDMDeviceName:          "dn",
		MDMEnrollType:          "et",
		MDMEnrollUserID:        "euid",
		MDMEnrollProtoVersion:  "epv",
		MDMEnrollClientVersion: "ecv",
		MDMNotInOOBE:           false,
		HostUUID:               h.UUID,
		LinkedHostID:           &h.ID,
	}

	require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, dev))
	var enrollmentID uint
	require.NoError(t, sqlx.GetContext(ctx, ds.writer(ctx), &enrollmentID, `SELECT id FROM mdm_windows_enrollments WHERE mdm_device_id = ?`, dev.MDMDeviceID))
	_, err = ds.writer(ctx).ExecContext(ctx,
		`UPDATE mdm_windows_enrollments SET host_uuid = ? WHERE id = ?`, dev.HostUUID, enrollmentID)
	require.NoError(t, err)

	rawCmd := "some-command"
	cmdUUID := "some-uuid"
	cmdTarget := "some-target-loc-uri"
	_, err = insertDB(t, `INSERT INTO windows_mdm_commands (command_uuid, raw_command, target_loc_uri) VALUES (?, ?, ?)`, cmdUUID, rawCmd, cmdTarget)
	require.NoError(t, err)

	_, err = insertDB(t, `INSERT INTO windows_mdm_command_queue (enrollment_id, command_uuid) VALUES (?, ? )`, enrollmentID, cmdUUID)
	require.NoError(t, err)

	p, err := ds.GetMDMCommandPlatform(ctx, cmdUUID)
	require.NoError(t, err)
	require.Equal(t, "windows", p)

	results, err := ds.GetMDMWindowsCommandResults(ctx, cmdUUID, "")
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, dev.HostUUID, results[0].HostUUID)
	require.Equal(t, cmdUUID, results[0].CommandUUID)
	require.Equal(t, []byte{}, results[0].Result)
	require.Equal(t, cmdTarget, results[0].RequestType)
	require.Equal(t, "101", results[0].Status)
	require.Empty(t, results[0].Hostname) // populated only at the service layer
	require.Equal(t, rawCmd, string(results[0].Payload))

	p, err = ds.GetMDMCommandPlatform(ctx, "unknown-cmd-uuid")
	require.True(t, fleet.IsNotFound(err))
	require.Empty(t, p)

	results, err = ds.GetMDMWindowsCommandResults(ctx, "unknown-cmd-uuid", "")
	require.NoError(t, err) // expect no error here, just no results
	require.Empty(t, results)
}

// enrolls the host in Windows MDM and returns the device's enrollment ID.
func windowsEnroll(t *testing.T, ds fleet.Datastore, h *fleet.Host) string {
	ctx := context.Background()
	d1 := &fleet.MDMWindowsEnrolledDevice{
		MDMDeviceID:            uuid.New().String(),
		MDMHardwareID:          uuid.New().String() + uuid.New().String(),
		MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
		MDMDeviceType:          "CIMClient_Windows",
		MDMDeviceName:          "DESKTOP-1C3ARC1",
		MDMEnrollType:          "ProgrammaticEnrollment",
		MDMEnrollUserID:        "",
		MDMEnrollProtoVersion:  "5.0",
		MDMEnrollClientVersion: "10.0.19045.2965",
		MDMNotInOOBE:           false,
		HostUUID:               h.UUID,
		LinkedHostID:           &h.ID,
	}
	err := ds.MDMWindowsInsertEnrolledDevice(ctx, d1)
	require.NoError(t, err)
	// Mirror what osquery's directIngestMDMWindows does once it sees the device's registry: mark host_mdm.enrolled = 1.
	require.NoError(t, ds.SetOrUpdateMDMData(ctx, h.ID, false, true,
		"https://example.com", false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone))
	return d1.MDMDeviceID
}

// windowsProfileUUIDByName returns the profile_uuid of a Windows config profile
func testNewMDMWindowsConfigProfileSoftwareUpdateTracking(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	osUpdateSyncML := fmt.Appendf(nil,
		`<Replace><Item><Target><LocURI>./Device%s/Install</LocURI></Target></Item></Replace>`,
		syncml.FleetOSUpdateTargetLocURI)

	// The first OS-update profile is created and tracked.
	_, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "su1",
		SyncML: osUpdateSyncML,
	}, nil)
	require.NoError(t, err)

	configured, err := ds.HasWindowsUpdateConfigProfileConfigured(ctx, 0)
	require.NoError(t, err)
	require.True(t, configured)

	// A second OS-update profile for the same team is allowed.
	_, err = ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "su2",
		SyncML: osUpdateSyncML,
	}, nil)
	require.NoError(t, err)

	// The allowed profile must have been persisted.
	var persistedCount int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &persistedCount,
			`SELECT COUNT(*) FROM mdm_windows_configuration_profiles WHERE team_id = 0 AND name = ?`, "su2")
	})
	require.Equal(t, 1, persistedCount)

	// A non OS-update profile is unaffected by the existing tracked one.
	_, err = ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "other",
		SyncML: []byte("<Replace></Replace>"),
	}, nil)
	require.NoError(t, err)
}

func testUpdateMDMWindowsConfigProfile(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// profile content update happens in place: the ProfileUUID is preserved
	// (not a delete+recreate), and the new content is actually persisted --
	// confirmed below by re-fetching from the DB, not just trusting the
	// value UpdateMDMWindowsConfigProfile returns.
	initial, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "Update Test Profile",
		SyncML: []byte("<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Test/Original</LocURI></Target></Item></Replace>"),
	}, nil)
	require.NoError(t, err)

	newSyncML := []byte("<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Test/Updated</LocURI></Target></Item></Replace>")
	updated, err := ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		ProfileUUID: initial.ProfileUUID,
		Name:        initial.Name,
		SyncML:      newSyncML,
	}, nil)
	require.NoError(t, err)
	require.Equal(t, initial.ProfileUUID, updated.ProfileUUID)
	require.Equal(t, newSyncML, updated.SyncML)

	// confirms values actually stored in the DB match what was returned from the update call
	stored, err := ds.GetMDMWindowsConfigProfile(ctx, initial.ProfileUUID)
	require.NoError(t, err)
	require.Equal(t, newSyncML, stored.SyncML)

	// a rename is applied in place: same row, new name, and uploaded_at moves
	// because the admin uploaded a differently named file.
	// Backdate uploaded_at rather than comparing against "now": the column is
	// written with CURRENT_TIMESTAMP(), which is second-granular, so a rename in
	// the same second as the previous write would otherwise look unchanged.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`UPDATE mdm_windows_configuration_profiles SET uploaded_at = DATE_SUB(NOW(), INTERVAL 1 HOUR) WHERE profile_uuid = ?`,
			initial.ProfileUUID)
		return err
	})
	beforeRename, err := ds.GetMDMWindowsConfigProfile(ctx, initial.ProfileUUID)
	require.NoError(t, err)
	// identical content, and a rename alone isn't resent, so uploaded_at stays
	renamed, err := ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		ProfileUUID: initial.ProfileUUID,
		Name:        "A Different Name",
		SyncML:      newSyncML,
	}, nil)
	require.NoError(t, err)
	require.Equal(t, initial.ProfileUUID, renamed.ProfileUUID)
	require.Equal(t, "A Different Name", renamed.Name)
	require.True(t, renamed.UploadedAt.Equal(beforeRename.UploadedAt))

	stored, err = ds.GetMDMWindowsConfigProfile(ctx, initial.ProfileUUID)
	require.NoError(t, err)
	require.Equal(t, "A Different Name", stored.Name)

	// the old name is free again, so a new profile can claim it
	reclaimed, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "Update Test Profile",
		SyncML: newSyncML,
	}, nil)
	require.NoError(t, err)

	// renaming onto a name another profile in the team already holds is rejected
	_, err = ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		ProfileUUID: initial.ProfileUUID,
		Name:        "Update Test Profile",
		SyncML:      newSyncML,
	}, nil)
	require.Error(t, err)
	_, isExists := errors.AsType[endpointer.ExistsErrorInterface](err)
	require.True(t, isExists, "expected an exists error, got %v", err)

	require.NoError(t, ds.DeleteMDMWindowsConfigProfile(ctx, reclaimed.ProfileUUID))

	// renaming onto a name held by ANOTHER PLATFORM's profile is rejected too:
	// that collision has no index behind it, so it's the NOT EXISTS guard in the
	// UPDATE that catches it, not a duplicate-key error.
	appleProf, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("cross-platform-name", "com.example.cross", 0), nil)
	require.NoError(t, err)
	_, err = ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		ProfileUUID: initial.ProfileUUID,
		Name:        "cross-platform-name",
		SyncML:      newSyncML,
	}, nil)
	require.Error(t, err)
	_, isExists = errors.AsType[endpointer.ExistsErrorInterface](err)
	require.True(t, isExists, "expected an exists error, got %v", err)

	// the blocked rename left the profile alone
	stored, err = ds.GetMDMWindowsConfigProfile(ctx, initial.ProfileUUID)
	require.NoError(t, err)
	require.Equal(t, "A Different Name", stored.Name)
	require.NoError(t, ds.DeleteMDMAppleConfigProfile(ctx, appleProf.ProfileUUID))

	// A rename does NOT write the per-host rows: reads resolve the name from the
	// live profile, so the denormalized copy is allowed to go stale while the
	// profile exists. Renaming with identical content enqueues nothing, so if the
	// rename wrote those rows this host would be touched.
	hostUUID := uuid.NewString()
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`INSERT INTO host_mdm_windows_profiles (host_uuid, profile_uuid, profile_name, command_uuid, checksum)
			 VALUES (?, ?, ?, ?, UNHEX(MD5(?)))`,
			hostUUID, initial.ProfileUUID, "A Different Name", uuid.NewString(), newSyncML)
		return err
	})
	_, err = ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		ProfileUUID: initial.ProfileUUID,
		Name:        "Renamed Again",
		SyncML:      newSyncML, // identical content, so nothing is enqueued for the host
	}, nil)
	require.NoError(t, err)
	var hostProfileName string
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &hostProfileName,
			`SELECT profile_name FROM host_mdm_windows_profiles WHERE host_uuid = ? AND profile_uuid = ?`,
			hostUUID, initial.ProfileUUID)
	})
	require.Equal(t, "A Different Name", hostProfileName, "the rename must not write per-host rows")

	// but the host's profile list still reports the current name, resolved from the
	// live profile row rather than the stale copy above
	hostProfs, err := ds.GetHostMDMWindowsProfiles(ctx, hostUUID)
	require.NoError(t, err)
	require.Len(t, hostProfs, 1)
	require.Equal(t, "Renamed Again", hostProfs[0].Name)

	// once the profile is deleted the live name is gone, so the copy has to have been
	// snapshotted on the way out or the host would show the pre-rename name
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`UPDATE host_mdm_windows_profiles SET operation_type = ?, status = NULL WHERE profile_uuid = ?`,
			fleet.MDMOperationTypeRemove, initial.ProfileUUID)
		return err
	})
	require.NoError(t, ds.DeleteMDMWindowsConfigProfile(ctx, initial.ProfileUUID))
	hostProfs, err = ds.GetHostMDMWindowsProfiles(ctx, hostUUID)
	require.NoError(t, err)
	require.Len(t, hostProfs, 1)
	require.Equal(t, "Renamed Again", hostProfs[0].Name, "deleted profile must keep its post-rename name")

	// recreate so the assertions below keep reading as before
	initial, err = ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "Renamed Again",
		SyncML: newSyncML,
	}, nil)
	require.NoError(t, err)

	// A rename that only changes case must still be snapshotted on delete. The
	// name column is utf8mb4_unicode_ci, so the snapshot's "has it drifted" check
	// has to compare as BINARY or MySQL calls these two names equal and skips it.
	caseHostUUID := uuid.NewString()
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`INSERT INTO host_mdm_windows_profiles (host_uuid, profile_uuid, profile_name, command_uuid, checksum)
			 VALUES (?, ?, ?, ?, UNHEX(MD5(?)))`,
			caseHostUUID, initial.ProfileUUID, "Renamed Again", uuid.NewString(), newSyncML)
		return err
	})
	_, err = ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		ProfileUUID: initial.ProfileUUID,
		Name:        "RENAMED AGAIN",
		SyncML:      newSyncML,
	}, nil)
	require.NoError(t, err)
	require.NoError(t, ds.DeleteMDMWindowsConfigProfile(ctx, initial.ProfileUUID))
	var caseStoredName string
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &caseStoredName,
			`SELECT profile_name FROM host_mdm_windows_profiles WHERE host_uuid = ?`, caseHostUUID)
	})
	require.Equal(t, "RENAMED AGAIN", caseStoredName, "a case-only rename must still be snapshotted")

	// recreate again for the remaining assertions
	initial, err = ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "Renamed Again",
		SyncML: newSyncML,
	}, nil)
	require.NoError(t, err)

	// put the name back so the assertions below keep reading as before
	_, err = ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		ProfileUUID: initial.ProfileUUID,
		Name:        initial.Name,
		SyncML:      newSyncML,
	}, nil)
	require.NoError(t, err)

	// updating a nonexistent profile returns a not-found error
	_, err = ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		ProfileUUID: "w" + uuid.NewString(),
		Name:        "Does Not Exist",
		SyncML:      newSyncML,
	}, nil)
	require.True(t, fleet.IsNotFound(err))

	// labels replace the previous set entirely rather than merging with it
	label1, err := ds.NewLabel(ctx, &fleet.Label{Name: "win-update-label-1", Query: "select 1"})
	require.NoError(t, err)
	label2, err := ds.NewLabel(ctx, &fleet.Label{Name: "win-update-label-2", Query: "select 1"})
	require.NoError(t, err)
	_, err = ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		ProfileUUID: initial.ProfileUUID,
		Name:        initial.Name,
		LabelsIncludeAll: []fleet.ConfigurationProfileLabel{
			{LabelName: label1.Name, LabelID: label1.ID},
		},
	}, nil)
	require.NoError(t, err)
	stored, err = ds.GetMDMWindowsConfigProfile(ctx, initial.ProfileUUID)
	require.NoError(t, err)
	require.Len(t, stored.LabelsIncludeAll, 1)
	require.Equal(t, label1.Name, stored.LabelsIncludeAll[0].LabelName)

	_, err = ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		ProfileUUID: initial.ProfileUUID,
		Name:        initial.Name,
		LabelsIncludeAll: []fleet.ConfigurationProfileLabel{
			{LabelName: label2.Name, LabelID: label2.ID},
		},
	}, nil)
	require.NoError(t, err)
	stored, err = ds.GetMDMWindowsConfigProfile(ctx, initial.ProfileUUID)
	require.NoError(t, err)
	require.Len(t, stored.LabelsIncludeAll, 1)
	require.Equal(t, label2.Name, stored.LabelsIncludeAll[0].LabelName, "the previous label must be replaced, not merged with")

	// labels can be cleared entirely, not just replaced with a different set --
	// exercises the profsWithoutLabel branch, a distinct code path from "has
	// labels".
	_, err = ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		ProfileUUID: initial.ProfileUUID,
		Name:        initial.Name,
	}, nil)
	require.NoError(t, err)
	stored, err = ds.GetMDMWindowsConfigProfile(ctx, initial.ProfileUUID)
	require.NoError(t, err)
	require.Empty(t, stored.LabelsIncludeAll)
	require.Empty(t, stored.LabelsIncludeAny)
	require.Empty(t, stored.LabelsExcludeAny)

	// LabelsIncludeAny and LabelsExcludeAny replace the same way LabelsIncludeAll
	// does above -- each is a separate label list on the profile.
	anyExcludeProfile, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "Any Exclude Labels Profile",
		SyncML: []byte("<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Test/AnyExclude</LocURI></Target></Item></Replace>"),
	}, nil)
	require.NoError(t, err)
	includeAnyLabel, err := ds.NewLabel(ctx, &fleet.Label{Name: "win-update-include-any", Query: "select 1"})
	require.NoError(t, err)
	excludeAnyLabel, err := ds.NewLabel(ctx, &fleet.Label{Name: "win-update-exclude-any", Query: "select 1"})
	require.NoError(t, err)

	_, err = ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		ProfileUUID: anyExcludeProfile.ProfileUUID,
		Name:        anyExcludeProfile.Name,
		LabelsIncludeAny: []fleet.ConfigurationProfileLabel{
			{LabelName: includeAnyLabel.Name, LabelID: includeAnyLabel.ID},
		},
	}, nil)
	require.NoError(t, err)
	stored, err = ds.GetMDMWindowsConfigProfile(ctx, anyExcludeProfile.ProfileUUID)
	require.NoError(t, err)
	require.Len(t, stored.LabelsIncludeAny, 1)
	require.Equal(t, includeAnyLabel.Name, stored.LabelsIncludeAny[0].LabelName)
	require.Empty(t, stored.LabelsExcludeAny)

	_, err = ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		ProfileUUID: anyExcludeProfile.ProfileUUID,
		Name:        anyExcludeProfile.Name,
		LabelsExcludeAny: []fleet.ConfigurationProfileLabel{
			{LabelName: excludeAnyLabel.Name, LabelID: excludeAnyLabel.ID},
		},
	}, nil)
	require.NoError(t, err)
	stored, err = ds.GetMDMWindowsConfigProfile(ctx, anyExcludeProfile.ProfileUUID)
	require.NoError(t, err)
	require.Empty(t, stored.LabelsIncludeAny, "the previous IncludeAny label must be replaced, not kept alongside ExcludeAny")
	require.Len(t, stored.LabelsExcludeAny, 1)
	require.Equal(t, excludeAnyLabel.Name, stored.LabelsExcludeAny[0].LabelName)

	// Fleet variables used in the new content are persisted, and are cleared
	// entirely when a later edit's content no longer uses any -- proves the
	// unconditional batchSetProfileVariableAssociationsDB call actually clears
	// stale associations against a real database, not just against mocks.
	withVar, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "Update Fleet Vars Profile",
		SyncML: []byte("<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Test/$FLEET_VAR_HOST_UUID</LocURI></Target></Item></Replace>"),
	}, []fleet.FleetVarName{fleet.FleetVarHostUUID})
	require.NoError(t, err)

	varNamesStmt := `
		SELECT fv.name
		FROM mdm_configuration_profile_variables mcpv
		JOIN fleet_variables fv ON mcpv.fleet_variable_id = fv.id
		WHERE mcpv.windows_profile_uuid = ?
		ORDER BY fv.name
	`
	var varNames []string
	err = ds.writer(ctx).SelectContext(ctx, &varNames, varNamesStmt, withVar.ProfileUUID)
	require.NoError(t, err)
	require.Equal(t, []string{"FLEET_VAR_" + string(fleet.FleetVarHostUUID)}, varNames)

	_, err = ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		ProfileUUID: withVar.ProfileUUID,
		Name:        withVar.Name,
		SyncML:      []byte("<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Test/NoVarsAnymore</LocURI></Target></Item></Replace>"),
	}, nil)
	require.NoError(t, err)
	err = ds.writer(ctx).SelectContext(ctx, &varNames, varNamesStmt, withVar.ProfileUUID)
	require.NoError(t, err)
	require.Empty(t, varNames, "the last Fleet variable must be cleared, not left stale, when an edit removes it")

	// a labels-only edit (no new content) must NOT touch variable associations:
	// the content didn't change, so its variables didn't either, and wiping
	// them would break variable-driven redelivery (e.g. IdP email changes).
	labelsOnlyVarProfile, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "Labels-Only Fleet Vars Profile",
		SyncML: []byte("<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Test/$FLEET_VAR_HOST_UUID</LocURI></Target></Item></Replace>"),
	}, []fleet.FleetVarName{fleet.FleetVarHostUUID})
	require.NoError(t, err)
	labelsOnlyVarLabel, err := ds.NewLabel(ctx, &fleet.Label{Name: "win-labels-only-vars-label", Query: "select 1"})
	require.NoError(t, err)
	_, err = ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		ProfileUUID: labelsOnlyVarProfile.ProfileUUID,
		Name:        labelsOnlyVarProfile.Name,
		LabelsIncludeAll: []fleet.ConfigurationProfileLabel{
			{LabelName: labelsOnlyVarLabel.Name, LabelID: labelsOnlyVarLabel.ID},
		},
	}, nil)
	require.NoError(t, err)
	err = ds.writer(ctx).SelectContext(ctx, &varNames, varNamesStmt, labelsOnlyVarProfile.ProfileUUID)
	require.NoError(t, err)
	require.Equal(t, []string{"FLEET_VAR_" + string(fleet.FleetVarHostUUID)}, varNames,
		"a labels-only edit must preserve the profile's variable associations")

	// content, labels, and Fleet variables updated together in a single call
	// -- proves the three transactional steps compose correctly, not just
	// each dimension on its own.
	combined, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "Combined Update Profile",
		SyncML: []byte("<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Test/CombinedOriginal</LocURI></Target></Item></Replace>"),
	}, nil)
	require.NoError(t, err)
	combinedLabel, err := ds.NewLabel(ctx, &fleet.Label{Name: "win-combined-label", Query: "select 1"})
	require.NoError(t, err)

	combinedSyncML := []byte("<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Test/$FLEET_VAR_HOST_UUID</LocURI></Target></Item></Replace>")
	_, err = ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		ProfileUUID: combined.ProfileUUID,
		Name:        combined.Name,
		SyncML:      combinedSyncML,
		LabelsIncludeAll: []fleet.ConfigurationProfileLabel{
			{LabelName: combinedLabel.Name, LabelID: combinedLabel.ID},
		},
	}, []fleet.FleetVarName{fleet.FleetVarHostUUID})
	require.NoError(t, err)

	stored, err = ds.GetMDMWindowsConfigProfile(ctx, combined.ProfileUUID)
	require.NoError(t, err)
	require.Equal(t, combinedSyncML, stored.SyncML)
	require.Len(t, stored.LabelsIncludeAll, 1)
	require.Equal(t, combinedLabel.Name, stored.LabelsIncludeAll[0].LabelName)
	err = ds.writer(ctx).SelectContext(ctx, &varNames, varNamesStmt, combined.ProfileUUID)
	require.NoError(t, err)
	require.Equal(t, []string{"FLEET_VAR_" + string(fleet.FleetVarHostUUID)}, varNames)

	// OS-update tracking is reconciled on edit: editing INTO OS-update
	// content tracks the profile, editing AWAY untracks it, so the team's OS
	// updates setting isn't permanently blocked by a stale tracking row.
	osUpdateSyncML := fmt.Appendf(nil,
		`<Replace><Item><Target><LocURI>./Device%s/Install</LocURI></Target></Item></Replace>`,
		syncml.FleetOSUpdateTargetLocURI)
	trackedTeamID := uint(42)
	tracked, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "Tracking Profile",
		TeamID: &trackedTeamID,
		SyncML: []byte("<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Test/NotOSUpdate</LocURI></Target></Item></Replace>"),
	}, nil)
	require.NoError(t, err)

	configured, err := ds.HasWindowsUpdateConfigProfileConfigured(ctx, trackedTeamID)
	require.NoError(t, err)
	require.False(t, configured, "a non OS-update profile must not be tracked")

	_, err = ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		ProfileUUID: tracked.ProfileUUID,
		Name:        tracked.Name,
		TeamID:      &trackedTeamID,
		SyncML:      osUpdateSyncML,
	}, nil)
	require.NoError(t, err)
	configured, err = ds.HasWindowsUpdateConfigProfileConfigured(ctx, trackedTeamID)
	require.NoError(t, err)
	require.True(t, configured, "editing content into OS-update targeting must track it")

	// edit the same profile again, this time dropping the OS-update LocURI
	_, err = ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		ProfileUUID: tracked.ProfileUUID,
		Name:        tracked.Name,
		TeamID:      &trackedTeamID,
		SyncML:      []byte("<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Test/BackToNormal</LocURI></Target></Item></Replace>"),
	}, nil)
	require.NoError(t, err)
	configured, err = ds.HasWindowsUpdateConfigProfileConfigured(ctx, trackedTeamID)
	require.NoError(t, err)
	require.False(t, configured, "editing content away from OS-update targeting must untrack it")

	// a team can have more than one OS-update-tracked profile at once (already
	// proven on create by testNewMDMWindowsConfigProfileSoftwareUpdateTracking);
	// editing one of them away from OS-update content must remove only that
	// profile's tracking row, leaving the other profile's row untouched.
	isTracked := func(profileUUID string) bool {
		var count int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &count,
				`SELECT COUNT(*) FROM mdm_configuration_profile_update_settings WHERE windows_profile_uuid = ?`, profileUUID)
		})
		return count > 0
	}

	multiTrackTeamID := uint(43)
	trackedA, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "Tracking Profile A",
		TeamID: &multiTrackTeamID,
		SyncML: osUpdateSyncML,
	}, nil)
	require.NoError(t, err)
	trackedB, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "Tracking Profile B",
		TeamID: &multiTrackTeamID,
		SyncML: osUpdateSyncML,
	}, nil)
	require.NoError(t, err)
	require.True(t, isTracked(trackedA.ProfileUUID))
	require.True(t, isTracked(trackedB.ProfileUUID))

	_, err = ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		ProfileUUID: trackedA.ProfileUUID,
		Name:        trackedA.Name,
		TeamID:      &multiTrackTeamID,
		SyncML:      []byte("<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Test/NoLongerOSUpdate</LocURI></Target></Item></Replace>"),
	}, nil)
	require.NoError(t, err)
	require.False(t, isTracked(trackedA.ProfileUUID), "profile A's tracking row must be removed")
	require.True(t, isTracked(trackedB.ProfileUUID), "profile B's tracking row must remain untouched")

	// a labels-only edit (no SyncML) on an OS-update-tracked profile must not
	// touch its tracking row -- the track/untrack logic only runs inside the
	// len(cp.SyncML) > 0 branch, so this proves that boundary holds in
	// practice, not just by inspection.
	labelsOnlyTeamID := uint(44)
	labelsOnlyTracked, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "Labels Only OS Update Profile",
		TeamID: &labelsOnlyTeamID,
		SyncML: osUpdateSyncML,
	}, nil)
	require.NoError(t, err)
	require.True(t, isTracked(labelsOnlyTracked.ProfileUUID))

	labelsOnlyLabel, err := ds.NewLabel(ctx, &fleet.Label{Name: "win-update-labels-only", Query: "select 1"})
	require.NoError(t, err)
	_, err = ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		ProfileUUID: labelsOnlyTracked.ProfileUUID,
		Name:        labelsOnlyTracked.Name,
		TeamID:      &labelsOnlyTeamID,
		LabelsIncludeAll: []fleet.ConfigurationProfileLabel{
			{LabelName: labelsOnlyLabel.Name, LabelID: labelsOnlyLabel.ID},
		},
	}, nil)
	require.NoError(t, err)
	require.True(t, isTracked(labelsOnlyTracked.ProfileUUID), "a labels-only edit must not untrack an OS-update profile")

	// A content-changing edit must retain the outgoing version so the
	// profile-manager cron can build <Delete> commands for LocURIs the new
	// content drops (same guarantee as the GitOps edit path). Labels-only and
	// identical-content edits retain nothing.
	priorContents := func(profileUUID string) [][]byte {
		var rows [][]byte
		err := ds.writer(ctx).SelectContext(ctx, &rows,
			`SELECT syncml FROM mdm_windows_configuration_profiles_prior_content WHERE profile_uuid = ?`, profileUUID)
		require.NoError(t, err)
		return rows
	}
	retainOriginal := []byte("<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Test/RetainOriginal</LocURI></Target></Item></Replace>")
	retainProfile, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "Prior Content Retention Profile",
		SyncML: retainOriginal,
	}, nil)
	require.NoError(t, err)

	retainLabel, err := ds.NewLabel(ctx, &fleet.Label{Name: "win-update-retention-label", Query: "select 1"})
	require.NoError(t, err)
	_, err = ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		ProfileUUID: retainProfile.ProfileUUID,
		Name:        retainProfile.Name,
		LabelsIncludeAll: []fleet.ConfigurationProfileLabel{
			{LabelName: retainLabel.Name, LabelID: retainLabel.ID},
		},
	}, nil)
	require.NoError(t, err)
	require.Empty(t, priorContents(retainProfile.ProfileUUID), "a labels-only edit must not retain prior content")

	_, err = ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		ProfileUUID: retainProfile.ProfileUUID,
		Name:        retainProfile.Name,
		SyncML:      retainOriginal,
	}, nil)
	require.NoError(t, err)
	require.Empty(t, priorContents(retainProfile.ProfileUUID), "re-uploading identical content must not retain prior content")

	_, err = ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		ProfileUUID: retainProfile.ProfileUUID,
		Name:        retainProfile.Name,
		SyncML:      []byte("<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Test/RetainChanged</LocURI></Target></Item></Replace>"),
	}, nil)
	require.NoError(t, err)
	retained := priorContents(retainProfile.ProfileUUID)
	require.Len(t, retained, 1, "a content-changing edit must retain the outgoing version")
	require.Equal(t, retainOriginal, retained[0])

	// uploaded_at is preserved on a no-op edit (identical content) and bumped
	// on a real content change, matching the upsert's convention
	uploadedAtSyncML := []byte("<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Test/UploadedAt</LocURI></Target></Item></Replace>")
	uploadedAtProfile, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "Uploaded At Profile",
		SyncML: uploadedAtSyncML,
	}, nil)
	require.NoError(t, err)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE mdm_windows_configuration_profiles SET uploaded_at = '2020-01-01 00:00:00' WHERE profile_uuid = ?`, uploadedAtProfile.ProfileUUID)
		return err
	})

	noOp, err := ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		ProfileUUID: uploadedAtProfile.ProfileUUID,
		Name:        uploadedAtProfile.Name,
		SyncML:      uploadedAtSyncML,
	}, nil)
	require.NoError(t, err)
	require.Equal(t, 2020, noOp.UploadedAt.Year(), "a no-op edit must not bump uploaded_at")

	contentChangedProf, err := ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		ProfileUUID: uploadedAtProfile.ProfileUUID,
		Name:        uploadedAtProfile.Name,
		SyncML:      []byte("<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Test/UploadedAtChanged</LocURI></Target></Item></Replace>"),
	}, nil)
	require.NoError(t, err)
	require.Greater(t, contentChangedProf.UploadedAt.Year(), 2020, "a content change must bump uploaded_at")

	// the description isn't part of the checksum, so changing it alone must
	// not bump uploaded_at, while it is still written with a content change
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE mdm_windows_configuration_profiles SET uploaded_at = '2020-01-01 00:00:00' WHERE profile_uuid = ?`, uploadedAtProfile.ProfileUUID)
		return err
	})
	// the repeat covers the skipped write when the description is unchanged
	for _, desc := range []string{"new description", "new description"} {
		_, err = ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
			ProfileUUID: uploadedAtProfile.ProfileUUID,
			Name:        uploadedAtProfile.Name,
			Description: desc,
		}, nil)
		require.NoError(t, err)
		stored, err = ds.GetMDMWindowsConfigProfile(ctx, uploadedAtProfile.ProfileUUID)
		require.NoError(t, err)
		require.Equal(t, desc, stored.Description)
		require.Equal(t, 2020, stored.UploadedAt.Year(), "a description-only edit must not bump uploaded_at")
	}

	describedSyncML := []byte("<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Test/Described</LocURI></Target></Item></Replace>")
	_, err = ds.UpdateMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		ProfileUUID: uploadedAtProfile.ProfileUUID,
		Name:        uploadedAtProfile.Name,
		Description: "description with content",
		SyncML:      describedSyncML,
	}, nil)
	require.NoError(t, err)
	stored, err = ds.GetMDMWindowsConfigProfile(ctx, uploadedAtProfile.ProfileUUID)
	require.NoError(t, err)
	require.Equal(t, "description with content", stored.Description)
	require.Equal(t, describedSyncML, stored.SyncML)
	require.Greater(t, stored.UploadedAt.Year(), 2020, "a content change must bump uploaded_at")
}

// identified by its (unique) name.
func windowsProfileUUIDByName(t *testing.T, ds *Datastore, name string) string {
	t.Helper()
	var u string
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(t.Context(), q, &u,
			`SELECT profile_uuid FROM mdm_windows_configuration_profiles WHERE name = ?`, name)
	})
	return u
}

// installWindowsProfilesAsVerified simulates a successful prior install of each
// profile on each host by inserting operation_type=install, status=verified rows
// via BulkUpsertMDMWindowsHostProfiles.
func installWindowsProfilesAsVerified(t *testing.T, ds *Datastore, hostUUIDs, profileUUIDs []string) {
	t.Helper()
	verified := fleet.MDMDeliveryVerified
	var payloads []*fleet.MDMWindowsBulkUpsertHostProfilePayload
	for _, hUUID := range hostUUIDs {
		for _, pUUID := range profileUUIDs {
			payloads = append(payloads, &fleet.MDMWindowsBulkUpsertHostProfilePayload{
				ProfileUUID:   pUUID,
				ProfileName:   "test",
				HostUUID:      hUUID,
				CommandUUID:   uuid.NewString(),
				OperationType: fleet.MDMOperationTypeInstall,
				Status:        &verified,
				Checksum:      []byte{0},
			})
		}
	}
	require.NoError(t, ds.BulkUpsertMDMWindowsHostProfiles(t.Context(), payloads))
}

// rawWindowsDeleteCommandForHostProfile returns the raw SyncML of the queued
// <Delete> command for a (host, profile) pair by joining host_mdm_windows_profiles
// (operation_type=remove) to windows_mdm_commands via command_uuid. Returns nil
// if no such command is queued, so callers can assert with a descriptive message.
func rawWindowsDeleteCommandForHostProfile(t *testing.T, ds *Datastore, hostUUID, profileUUID string) []byte {
	t.Helper()
	var raws [][]byte
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(t.Context(), q, &raws,
			`SELECT wc.raw_command FROM windows_mdm_commands wc
			 JOIN host_mdm_windows_profiles hwp ON hwp.command_uuid = wc.command_uuid
			 WHERE hwp.host_uuid = ? AND hwp.profile_uuid = ? AND hwp.operation_type = ?`,
			hostUUID, profileUUID, fleet.MDMOperationTypeRemove)
	})
	if len(raws) == 0 {
		return nil
	}
	return raws[0]
}

// truncateWindowsProfileTablesOnCleanup registers a cleanup that truncates the tables the cron-reconcile subtests dirty, so
// sibling subtests can share the suite-created host and enrollment. Tables a caller additionally touched (e.g. label scoping)
// are passed as extras.
func truncateWindowsProfileTablesOnCleanup(t *testing.T, ds *Datastore, extraTables ...string) {
	t.Helper()
	t.Cleanup(func() {
		TruncateTables(t, ds, append([]string{
			"host_mdm_windows_profiles", "windows_mdm_command_queue", "windows_mdm_commands",
			"mdm_windows_configuration_profiles", "mdm_windows_configuration_profiles_prior_content",
		}, extraTables...)...)
	})
}

// rawWindowsCommandsForHost returns the raw SyncML of every command queued for the host. Edit-path supplemental <Delete>
// commands are fire-and-forget (no host_mdm_windows_profiles row), so tests inspect the queue itself rather than joining
// through host rows like rawWindowsDeleteCommandForHostProfile does.
func rawWindowsCommandsForHost(t *testing.T, ds *Datastore, hostUUID string) []string {
	t.Helper()
	var raws [][]byte
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(t.Context(), q, &raws,
			`SELECT wc.raw_command FROM windows_mdm_commands wc
			JOIN windows_mdm_command_queue cq ON cq.command_uuid = wc.command_uuid
			JOIN mdm_windows_enrollments mwe ON mwe.id = cq.enrollment_id
			WHERE mwe.host_uuid = ?`, hostUUID)
	})
	out := make([]string, len(raws))
	for i, r := range raws {
		out[i] = string(r)
	}
	return out
}

// windowsReconcileDeltasForTest computes the fleet-wide install/remove sets the way the cron does: one
// GetWindowsProfileReconcileSnapshot covering all enrolled Windows hosts, fed through ComputeWindowsReconcileDeltas. Tests use it
// to observe desired-state diffs against a real database.
func windowsReconcileDeltasForTest(t *testing.T, ds *Datastore) (toInstall, toRemove []*fleet.MDMWindowsProfilePayload) {
	t.Helper()
	hosts, allProfiles, hostLabels, currentByHost, err := ds.GetWindowsProfileReconcileSnapshot(t.Context(), "", 10_000)
	require.NoError(t, err)
	// This oracle reads a single snapshot page. Fail loudly if a test ever grows past it rather than silently undercounting deltas.
	require.Less(t, len(hosts), 10_000, "windowsReconcileDeltasForTest assumes the whole fleet fits in one snapshot page")

	profilesByTeam := make(map[uint][]*fleet.WindowsProfileForReconcile)
	profilesWithBrokenLabels := make(map[string]struct{})
	for _, p := range allProfiles {
		profilesByTeam[p.TeamID] = append(profilesByTeam[p.TeamID], p)
		if p.HasBrokenLabel() {
			profilesWithBrokenLabels[p.ProfileUUID] = struct{}{}
		}
	}
	return microsoft_mdm.ComputeWindowsReconcileDeltas(hosts, hostLabels, currentByHost, profilesByTeam, profilesWithBrokenLabels)
}

func testMDMWindowsProfileManagement(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	globalProfiles := []string{
		InsertWindowsProfileForTest(t, ds, 0),
		InsertWindowsProfileForTest(t, ds, 0),
		InsertWindowsProfileForTest(t, ds, 0),
	}

	// if there are no hosts, then no profiles need to be installed
	profiles, _ := windowsReconcileDeltasForTest(t, ds)
	require.Empty(t, profiles)

	host1, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host1-name",
		OsqueryHostID: ptr.String("1337"),
		NodeKey:       ptr.String("1337"),
		UUID:          "test-uuid-1",
		TeamID:        nil,
		Platform:      "windows",
	})
	require.NoError(t, err)
	windowsEnroll(t, ds, host1)

	// non-Windows hosts shouldn't modify any of the results below
	_, err = ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-macos-host",
		OsqueryHostID: ptr.String("4824"),
		NodeKey:       ptr.String("4824"),
		UUID:          "test-macos-host",
		TeamID:        nil,
		Platform:      "macos",
	})
	require.NoError(t, err)

	// a windows host that's not MDM enrolled into Fleet shouldn't
	// modify any of the results below
	_, err = ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-non-mdm-host",
		OsqueryHostID: ptr.String("4825"),
		NodeKey:       ptr.String("4825"),
		UUID:          "test-non-mdm-host",
		TeamID:        nil,
		Platform:      "windows",
	})
	require.NoError(t, err)

	profilesMatch := func(t *testing.T, want []string, profs []*fleet.MDMWindowsProfilePayload) {
		got := []string{}
		for _, prof := range profs {
			got = append(got, prof.ProfileUUID)
		}
		require.ElementsMatch(t, want, got)
	}

	// global profiles to install on the newly added host
	profiles, _ = windowsReconcileDeltasForTest(t, ds)
	profilesMatch(t, globalProfiles, profiles)

	// add another host, it belongs to a team
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "test team"})
	require.NoError(t, err)
	host2, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host2-name",
		OsqueryHostID: ptr.String("1338"),
		NodeKey:       ptr.String("1338"),
		UUID:          "test-uuid-2",
		TeamID:        &team.ID,
		Platform:      "windows",
	})
	require.NoError(t, err)
	windowsEnroll(t, ds, host2)

	// still the same profiles to assign as there are no profiles for team 1
	profiles, _ = windowsReconcileDeltasForTest(t, ds)
	profilesMatch(t, globalProfiles, profiles)

	// assign profiles to team 1
	teamProfiles := []string{
		InsertWindowsProfileForTest(t, ds, team.ID),
		InsertWindowsProfileForTest(t, ds, team.ID),
	}

	// new profiles, this time for the new host belonging to team 1
	profiles, _ = windowsReconcileDeltasForTest(t, ds)
	profilesMatch(t, append(globalProfiles, teamProfiles...), profiles)

	// add another global host
	host3, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host3-name",
		OsqueryHostID: ptr.String("1339"),
		NodeKey:       ptr.String("1339"),
		UUID:          "test-uuid-3",
		TeamID:        nil,
		Platform:      "windows",
	})
	require.NoError(t, err)
	windowsEnroll(t, ds, host3)

	// more profiles, this time for both global hosts and the team
	profiles, _ = windowsReconcileDeltasForTest(t, ds)
	profilesMatch(t, append(globalProfiles, append(globalProfiles, teamProfiles...)...), profiles)
	profileByUUID := make(map[string]*fleet.MDMWindowsProfilePayload, len(profiles))
	for _, prof := range profiles {
		profileByUUID[prof.ProfileUUID] = prof
	}

	// cron runs and updates the status
	err = ds.BulkUpsertMDMWindowsHostProfiles(
		ctx, []*fleet.MDMWindowsBulkUpsertHostProfilePayload{
			{
				ProfileUUID:   globalProfiles[0],
				ProfileName:   "foo",
				HostUUID:      "test-uuid-1",
				Status:        &fleet.MDMDeliveryVerifying,
				OperationType: fleet.MDMOperationTypeInstall,
				CommandUUID:   "command-uuid",
				Checksum:      profileByUUID[globalProfiles[0]].Checksum,
			},
			{
				ProfileUUID:   globalProfiles[0],
				ProfileName:   "foo",
				HostUUID:      "test-uuid-3",
				Status:        &fleet.MDMDeliveryVerifying,
				OperationType: fleet.MDMOperationTypeInstall,
				CommandUUID:   "command-uuid",
				Checksum:      profileByUUID[globalProfiles[0]].Checksum,
			},
			{
				ProfileUUID:   globalProfiles[1],
				ProfileName:   "foo",
				HostUUID:      "test-uuid-1",
				Status:        &fleet.MDMDeliveryVerifying,
				OperationType: fleet.MDMOperationTypeInstall,
				CommandUUID:   "command-uuid",
				Checksum:      profileByUUID[globalProfiles[1]].Checksum,
			},
			{
				ProfileUUID:   globalProfiles[1],
				ProfileName:   "foo",
				HostUUID:      "test-uuid-3",
				Status:        &fleet.MDMDeliveryVerifying,
				OperationType: fleet.MDMOperationTypeInstall,
				CommandUUID:   "command-uuid",
				Checksum:      profileByUUID[globalProfiles[1]].Checksum,
			},
			{
				ProfileUUID:   globalProfiles[2],
				ProfileName:   "foo",
				HostUUID:      "test-uuid-1",
				Status:        &fleet.MDMDeliveryVerifying,
				OperationType: fleet.MDMOperationTypeInstall,
				CommandUUID:   "command-uuid",
				Checksum:      profileByUUID[globalProfiles[2]].Checksum,
			},
			{
				ProfileUUID:   globalProfiles[2],
				ProfileName:   "foo",
				HostUUID:      "test-uuid-3",
				Status:        &fleet.MDMDeliveryVerifying,
				OperationType: fleet.MDMOperationTypeInstall,
				CommandUUID:   "command-uuid",
				Checksum:      profileByUUID[globalProfiles[2]].Checksum,
			},
			{
				ProfileUUID:   teamProfiles[0],
				ProfileName:   "foo",
				HostUUID:      "test-uuid-2",
				Status:        &fleet.MDMDeliveryVerifying,
				OperationType: fleet.MDMOperationTypeInstall,
				CommandUUID:   "command-uuid",
				Checksum:      profileByUUID[teamProfiles[0]].Checksum,
			},
			{
				ProfileUUID:   teamProfiles[1],
				ProfileName:   "foo",
				HostUUID:      "test-uuid-2",
				Status:        &fleet.MDMDeliveryVerifying,
				OperationType: fleet.MDMOperationTypeInstall,
				CommandUUID:   "command-uuid",
				Checksum:      profileByUUID[teamProfiles[1]].Checksum,
			},
		},
	)
	require.NoError(t, err)

	// no profiles left to install
	profiles, _ = windowsReconcileDeltasForTest(t, ds)
	require.Empty(t, profiles)

	// no profiles to remove yet
	_, toRemove := windowsReconcileDeltasForTest(t, ds)
	require.Empty(t, toRemove)

	// add host1 to team
	err = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host1.ID}))
	require.NoError(t, err)

	// profiles to be added for host1 are now related to the team
	profiles, _ = windowsReconcileDeltasForTest(t, ds)
	profilesMatch(t, teamProfiles, profiles)

	// profiles to be removed includes host1's old profiles
	_, toRemove = windowsReconcileDeltasForTest(t, ds)
	profilesMatch(t, globalProfiles, toRemove)
}

func testBulkOperationsMDMWindowsHostProfiles(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	profiles := []string{
		InsertWindowsProfileForTest(t, ds, 0),
		InsertWindowsProfileForTest(t, ds, 0),
		InsertWindowsProfileForTest(t, ds, 0),
		InsertWindowsProfileForTest(t, ds, 0),
		InsertWindowsProfileForTest(t, ds, 0),
	}

	getAllHostProfiles := func() []*fleet.MDMWindowsProfilePayload {
		var hostProfiles []*fleet.MDMWindowsProfilePayload
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			stmt := `SELECT profile_uuid, status, operation_type FROM host_mdm_windows_profiles ORDER BY profile_name ASC`
			return sqlx.SelectContext(ctx, q, &hostProfiles, stmt)
		})
		return hostProfiles
	}

	// empty payloads is a noop
	err := ds.BulkUpsertMDMWindowsHostProfiles(ctx, []*fleet.MDMWindowsBulkUpsertHostProfilePayload{})
	require.NoError(t, err)
	require.Empty(t, getAllHostProfiles())

	// valid payload inserts new records
	err = ds.BulkUpsertMDMWindowsHostProfiles(
		ctx, []*fleet.MDMWindowsBulkUpsertHostProfilePayload{
			{
				ProfileUUID:   profiles[0],
				ProfileName:   "A",
				HostUUID:      "test-uuid-1",
				Status:        &fleet.MDMDeliveryVerifying,
				OperationType: fleet.MDMOperationTypeInstall,
				CommandUUID:   "command-uuid",
				Checksum:      []byte{0},
			},
			{
				ProfileUUID:   profiles[1],
				ProfileName:   "B",
				HostUUID:      "test-uuid-3",
				Status:        &fleet.MDMDeliveryVerifying,
				OperationType: fleet.MDMOperationTypeInstall,
				CommandUUID:   "command-uuid",
				Checksum:      []byte{1},
			},
			{
				ProfileUUID:   profiles[2],
				ProfileName:   "C",
				HostUUID:      "test-uuid-1",
				Status:        &fleet.MDMDeliveryVerifying,
				OperationType: fleet.MDMOperationTypeInstall,
				CommandUUID:   "command-uuid",
				Checksum:      []byte{2},
			},
			{
				ProfileUUID:   profiles[3],
				ProfileName:   "D",
				HostUUID:      "test-uuid-1",
				Status:        &fleet.MDMDeliveryVerifying,
				OperationType: fleet.MDMOperationTypeInstall,
				CommandUUID:   "command-uuid",
				Checksum:      []byte{3},
			},
			{
				ProfileUUID:   profiles[4],
				ProfileName:   "E",
				HostUUID:      "test-uuid-1",
				Status:        &fleet.MDMDeliveryVerifying,
				OperationType: fleet.MDMOperationTypeInstall,
				CommandUUID:   "command-uuid",
				Checksum:      []byte{4},
			},
		},
	)
	require.NoError(t, err)
	hostsProfs := getAllHostProfiles()
	require.Len(t, hostsProfs, 5)
	for i, p := range hostsProfs {
		require.Equal(t, profiles[i], p.ProfileUUID)
		require.Equal(t, fleet.MDMOperationTypeInstall, p.OperationType)
		require.Equal(t, &fleet.MDMDeliveryVerifying, p.Status)
	}

	// valid payload updates existing records
	err = ds.BulkUpsertMDMWindowsHostProfiles(
		ctx, []*fleet.MDMWindowsBulkUpsertHostProfilePayload{
			{
				ProfileUUID:   profiles[0],
				ProfileName:   "A",
				HostUUID:      "test-uuid-1",
				Status:        &fleet.MDMDeliveryVerified,
				OperationType: fleet.MDMOperationTypeInstall,
				CommandUUID:   "command-uuid",
				Checksum:      []byte{0},
			},
			{
				ProfileUUID:   profiles[1],
				ProfileName:   "B",
				HostUUID:      "test-uuid-3",
				Status:        &fleet.MDMDeliveryVerified,
				OperationType: fleet.MDMOperationTypeInstall,
				CommandUUID:   "command-uuid",
				Checksum:      []byte{1},
			},
			{
				ProfileUUID:   profiles[2],
				ProfileName:   "C",
				HostUUID:      "test-uuid-1",
				Status:        &fleet.MDMDeliveryVerified,
				OperationType: fleet.MDMOperationTypeInstall,
				CommandUUID:   "command-uuid",
				Checksum:      []byte{2},
			},
			{
				ProfileUUID:   profiles[3],
				ProfileName:   "D",
				HostUUID:      "test-uuid-1",
				Status:        &fleet.MDMDeliveryVerified,
				OperationType: fleet.MDMOperationTypeInstall,
				CommandUUID:   "command-uuid",
				Checksum:      []byte{3},
			},
			{
				ProfileUUID:   profiles[4],
				ProfileName:   "E",
				HostUUID:      "test-uuid-1",
				Status:        &fleet.MDMDeliveryVerified,
				OperationType: fleet.MDMOperationTypeInstall,
				CommandUUID:   "command-uuid",
				Checksum:      []byte{4},
			},
		},
	)
	require.NoError(t, err)
	hostsProfs = getAllHostProfiles()
	require.Len(t, hostsProfs, 5)
	for i, p := range hostsProfs {
		require.Equal(t, profiles[i], p.ProfileUUID)
		require.Equal(t, fleet.MDMOperationTypeInstall, p.OperationType)
		require.Equal(t, &fleet.MDMDeliveryVerified, p.Status)
	}

	// empty payload
	err = ds.BulkDeleteMDMWindowsHostsConfigProfiles(ctx, []*fleet.MDMWindowsProfilePayload{})
	require.NoError(t, err)
	hostsProfs = getAllHostProfiles()
	require.Len(t, hostsProfs, 5)

	// partial deletes
	err = ds.BulkDeleteMDMWindowsHostsConfigProfiles(ctx, []*fleet.MDMWindowsProfilePayload{
		{
			ProfileUUID: profiles[0],
			HostUUID:    "test-uuid-1",
		},
		{
			ProfileUUID: profiles[1],
			HostUUID:    "test-uuid-3",
		},
		{
			ProfileUUID: profiles[2],
			HostUUID:    "test-uuid-1",
		},
	})
	require.NoError(t, err)
	hostsProfs = getAllHostProfiles()
	require.Len(t, hostsProfs, 2)

	// full deletes
	err = ds.BulkDeleteMDMWindowsHostsConfigProfiles(ctx, []*fleet.MDMWindowsProfilePayload{
		{
			ProfileUUID: profiles[0],
			HostUUID:    "test-uuid-1",
		},
		{
			ProfileUUID: profiles[1],
			HostUUID:    "test-uuid-3",
		},
		{
			ProfileUUID: profiles[2],
			HostUUID:    "test-uuid-1",
		},
		{
			ProfileUUID: profiles[3],
			HostUUID:    "test-uuid-1",
		},
		{
			ProfileUUID: profiles[4],
			HostUUID:    "test-uuid-1",
		},
	})
	require.NoError(t, err)
	hostsProfs = getAllHostProfiles()
	require.Len(t, hostsProfs, 0)
}

func testBulkOperationsMDMWindowsHostProfilesBatch2(t *testing.T, ds *Datastore) {
	ds.testUpsertMDMDesiredProfilesBatchSize = 2
	ds.testDeleteMDMProfilesBatchSize = 2
	t.Cleanup(func() {
		ds.testUpsertMDMDesiredProfilesBatchSize = 0
		ds.testDeleteMDMProfilesBatchSize = 0
	})
	testBulkOperationsMDMWindowsHostProfiles(t, ds)
}

func testBulkOperationsMDMWindowsHostProfilesBatch3(t *testing.T, ds *Datastore) {
	ds.testUpsertMDMDesiredProfilesBatchSize = 3
	ds.testDeleteMDMProfilesBatchSize = 3
	t.Cleanup(func() {
		ds.testUpsertMDMDesiredProfilesBatchSize = 0
		ds.testDeleteMDMProfilesBatchSize = 0
	})
	testBulkOperationsMDMWindowsHostProfiles(t, ds)
}

func testGetMDMWindowsProfilesContents(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	profileUUIDs := []string{
		InsertWindowsProfileForTest(t, ds, 0),
		InsertWindowsProfileForTest(t, ds, 0),
		InsertWindowsProfileForTest(t, ds, 0),
	}

	cases := []struct {
		ids  []string
		want map[string]fleet.MDMWindowsProfileContents
	}{
		{[]string{}, nil},
		{nil, nil},
		{
			[]string{profileUUIDs[0]},
			map[string]fleet.MDMWindowsProfileContents{profileUUIDs[0]: generateDummyWindowsProfileContents(profileUUIDs[0])},
		},
		{
			[]string{profileUUIDs[0], profileUUIDs[1], profileUUIDs[2]},
			map[string]fleet.MDMWindowsProfileContents{
				profileUUIDs[0]: generateDummyWindowsProfileContents(profileUUIDs[0]),
				profileUUIDs[1]: generateDummyWindowsProfileContents(profileUUIDs[1]),
				profileUUIDs[2]: generateDummyWindowsProfileContents(profileUUIDs[2]),
			},
		},
	}

	for _, c := range cases {
		out, err := ds.GetMDMWindowsProfilesContents(ctx, c.ids)
		require.NoError(t, err)
		require.Equal(t, c.want, out)
	}
}

func testMDMWindowsConfigProfiles(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// create a couple Windows profiles for no-team (nil and 0 means no team)
	profA, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{Name: "a", TeamID: nil, SyncML: []byte("<Replace></Replace>")}, nil)
	require.NoError(t, err)
	require.NotEmpty(t, profA.ProfileUUID)
	profB, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{Name: "b", TeamID: ptr.Uint(0), SyncML: []byte("<Replace></Replace>")}, nil)
	require.NoError(t, err)
	require.NotEmpty(t, profB.ProfileUUID)
	// create an Apple profile for no-team
	profC, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("c", "c", 0), nil)
	require.NoError(t, err)
	require.NotZero(t, profC.ProfileID)
	require.NotEmpty(t, profC.ProfileUUID)

	// create the same name for team 1 as Windows profile
	profATm, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{Name: "a", TeamID: ptr.Uint(1), SyncML: []byte("<Replace></Replace>")}, nil)
	require.NoError(t, err)
	require.NotEmpty(t, profATm.ProfileUUID)
	require.NotNil(t, profATm.TeamID)
	require.Equal(t, uint(1), *profATm.TeamID)
	// create the same B profile for team 1 as Apple profile
	profBTm, err := ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("b", "b", 1), nil)
	require.NoError(t, err)
	require.NotZero(t, profBTm.ProfileID)
	require.NotEmpty(t, profBTm.ProfileUUID)

	var existsErr *existsError
	// create a duplicate of Windows for no-team
	_, err = ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{Name: "b", TeamID: nil, SyncML: []byte("<Replace></Replace>")}, nil)
	require.Error(t, err)
	require.ErrorAs(t, err, &existsErr)
	// create a duplicate of Apple for no-team
	_, err = ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{Name: "c", TeamID: nil, SyncML: []byte("<Replace></Replace>")}, nil)
	require.Error(t, err)
	require.ErrorAs(t, err, &existsErr)
	// create a duplicate of Windows for team
	_, err = ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{Name: "a", TeamID: ptr.Uint(1), SyncML: []byte("<Replace></Replace>")}, nil)
	require.Error(t, err)
	require.ErrorAs(t, err, &existsErr)
	// create a duplicate of Apple for team
	_, err = ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{Name: "b", TeamID: ptr.Uint(1), SyncML: []byte("<Replace></Replace>")}, nil)
	require.Error(t, err)
	require.ErrorAs(t, err, &existsErr)
	// create a duplicate name with an Apple profile for no-team
	_, err = ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("a", "a", 0), nil)
	require.Error(t, err)
	require.ErrorAs(t, err, &existsErr)
	// create a duplicate name with an Apple profile for team
	_, err = ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("a", "a", 1), nil)
	require.Error(t, err)
	require.ErrorAs(t, err, &existsErr)

	// create a profile with labels that don't exist
	_, err = ds.NewMDMWindowsConfigProfile(
		ctx,
		fleet.MDMWindowsConfigProfile{
			Name:             "fake-labels",
			TeamID:           nil,
			SyncML:           []byte("<Replace></Replace>"),
			LabelsIncludeAll: []fleet.ConfigurationProfileLabel{{LabelName: "foo", LabelID: 1}},
		}, nil,
	)
	require.NotNil(t, err)
	require.True(t, fleet.IsForeignKey(err))

	label := &fleet.Label{
		Name:        "my label",
		Description: "a label",
		Query:       "select 1 from processes;",
	}
	label, err = ds.NewLabel(ctx, label)
	require.NoError(t, err)

	// create a profile with a label that exists
	profWithLabel, err := ds.NewMDMWindowsConfigProfile(
		ctx,
		fleet.MDMWindowsConfigProfile{
			Name:             "with-labels",
			TeamID:           nil,
			SyncML:           []byte("<Replace></Replace>"),
			LabelsIncludeAll: []fleet.ConfigurationProfileLabel{{LabelName: label.Name, LabelID: label.ID}},
		}, nil,
	)
	require.NoError(t, err)
	require.NotEmpty(t, profWithLabel.ProfileUUID)

	// get that profile with label
	prof, err := ds.GetMDMWindowsConfigProfile(ctx, profWithLabel.ProfileUUID)
	require.NoError(t, err)
	require.Len(t, prof.LabelsIncludeAll, 1)
	require.Equal(t, label.Name, prof.LabelsIncludeAll[0].LabelName)
	require.Equal(t, label.ID, prof.LabelsIncludeAll[0].LabelID)
	require.False(t, prof.LabelsIncludeAll[0].Broken)

	// simulate a broken label by nullifying its id in the join table
	// (direct DeleteLabel is now blocked when referenced by a profile)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE mdm_configuration_profile_labels SET label_id = NULL WHERE windows_profile_uuid = ? AND label_id = ?`, profWithLabel.ProfileUUID, label.ID)
		return err
	})

	prof, err = ds.GetMDMWindowsConfigProfile(ctx, profWithLabel.ProfileUUID)
	require.NoError(t, err)
	require.Len(t, prof.LabelsIncludeAll, 1)
	require.Empty(t, prof.LabelsIncludeAll[0].LabelName)
	require.Zero(t, prof.LabelsIncludeAll[0].LabelID)
	require.True(t, prof.LabelsIncludeAll[0].Broken)

	_, err = ds.GetMDMWindowsConfigProfile(ctx, "not-valid")
	require.Error(t, err)
	require.True(t, fleet.IsNotFound(err))

	prof, err = ds.GetMDMWindowsConfigProfile(ctx, profA.ProfileUUID)
	require.NoError(t, err)
	require.Equal(t, profA.ProfileUUID, prof.ProfileUUID)
	require.NotNil(t, prof.TeamID)
	require.Zero(t, *prof.TeamID)
	require.Equal(t, "a", prof.Name)
	require.Equal(t, "<Replace></Replace>", string(prof.SyncML))
	require.NotZero(t, prof.CreatedAt)
	require.NotZero(t, prof.UploadedAt)
	require.Nil(t, prof.LabelsIncludeAll)

	err = ds.DeleteMDMWindowsConfigProfile(ctx, "not-valid")
	require.Error(t, err)
	require.True(t, fleet.IsNotFound(err))

	err = ds.DeleteMDMWindowsConfigProfile(ctx, profA.ProfileUUID)
	require.NoError(t, err)
}

func testMDMWindowsConfigProfilesWithFleetVars(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Test that usesFleetVars parameter correctly persists variables in the database
	// Create a profile with Fleet variables
	profWithVars, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "profile_with_vars",
		TeamID: nil,
		SyncML: []byte("<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Test/$FLEET_VAR_HOST_UUID</LocURI></Target></Item></Replace>"),
	}, []fleet.FleetVarName{fleet.FleetVarHostUUID})
	require.NoError(t, err)
	require.NotEmpty(t, profWithVars.ProfileUUID)

	// Query the mdm_configuration_profile_variables table to verify the variables were persisted
	var varNames []string
	stmt := `
		SELECT fv.name
		FROM mdm_configuration_profile_variables mcpv
		JOIN fleet_variables fv ON mcpv.fleet_variable_id = fv.id
		WHERE mcpv.windows_profile_uuid = ?
		ORDER BY fv.name
	`
	err = ds.writer(ctx).SelectContext(ctx, &varNames, stmt, profWithVars.ProfileUUID)
	require.NoError(t, err)

	// Assert that the returned variable names exactly match the provided slice
	// Note: the database stores the full name with FLEET_VAR_ prefix
	expectedVarNames := []string{"FLEET_VAR_" + string(fleet.FleetVarHostUUID)}
	require.Equal(t, expectedVarNames, varNames, "Variable names in database should match the provided usesFleetVars slice")

	// Test with empty usesFleetVars slice
	profNoVars, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "profile_no_vars",
		TeamID: nil,
		SyncML: []byte("<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Test/NoVars</LocURI></Target></Item></Replace>"),
	}, []fleet.FleetVarName{})
	require.NoError(t, err)
	require.NotEmpty(t, profNoVars.ProfileUUID)

	err = ds.writer(ctx).SelectContext(ctx, &varNames, stmt, profNoVars.ProfileUUID)
	require.NoError(t, err)
	require.Empty(t, varNames, "No variables should be persisted when usesFleetVars is empty")

	// Test with nil usesFleetVars
	profNilVars, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "profile_nil_vars",
		TeamID: nil,
		SyncML: []byte("<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Test/NilVars</LocURI></Target></Item></Replace>"),
	}, nil)
	require.NoError(t, err)
	require.NotEmpty(t, profNilVars.ProfileUUID)

	err = ds.writer(ctx).SelectContext(ctx, &varNames, stmt, profNilVars.ProfileUUID)
	require.NoError(t, err)
	require.Empty(t, varNames, "No variables should be persisted when usesFleetVars is nil")

	// Test that BatchSetMDMProfiles properly clears stale variable associations
	// Create a team profile with variables
	teamProf1, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "team_profile_1",
		TeamID: ptr.Uint(1),
		SyncML: []byte("<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Test/$FLEET_VAR_HOST_UUID</LocURI></Target></Item></Replace>"),
	}, []fleet.FleetVarName{fleet.FleetVarHostUUID})
	require.NoError(t, err)

	// Verify the variable was persisted
	err = ds.writer(ctx).SelectContext(ctx, &varNames, stmt, teamProf1.ProfileUUID)
	require.NoError(t, err)
	require.Equal(t, expectedVarNames, varNames, "Team profile should have HOST_UUID variable")

	// Now update the profile via BatchSetMDMProfiles to remove the variable
	teamProf1Updated := &fleet.MDMWindowsConfigProfile{
		Name:   "team_profile_1",
		TeamID: ptr.Uint(1),
		SyncML: []byte("<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Test/NoVarsAnymore</LocURI></Target></Item></Replace>"),
	}

	// BatchSetMDMProfiles should process this profile and clear its variable associations
	// since the content no longer contains variables
	_, err = ds.BatchSetMDMProfiles(ctx, ptr.Uint(1), nil, []*fleet.MDMWindowsConfigProfile{teamProf1Updated}, nil, nil, nil)
	require.NoError(t, err)

	// Verify the variable associations were cleared
	err = ds.writer(ctx).SelectContext(ctx, &varNames, stmt, teamProf1.ProfileUUID)
	require.NoError(t, err)
	require.Empty(t, varNames, "Variables should be cleared when profile is updated without variables")

	// Create another team profile to test multiple profiles with mixed variables
	teamProf2, err := ds.NewMDMWindowsConfigProfile(ctx, fleet.MDMWindowsConfigProfile{
		Name:   "team_profile_2",
		TeamID: ptr.Uint(1),
		SyncML: []byte("<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Test/Profile2</LocURI></Target></Item></Replace>"),
	}, nil)
	require.NoError(t, err)

	// Update both profiles - one adds variables, one keeps no variables
	teamProf1WithVarsAgain := &fleet.MDMWindowsConfigProfile{
		Name:   "team_profile_1",
		TeamID: ptr.Uint(1),
		SyncML: []byte("<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Test/WithVarsAgain/$FLEET_VAR_HOST_UUID</LocURI></Target></Item></Replace>"),
	}
	teamProf2NoChange := &fleet.MDMWindowsConfigProfile{
		Name:   "team_profile_2",
		TeamID: ptr.Uint(1),
		SyncML: []byte("<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Test/Profile2Updated</LocURI></Target></Item></Replace>"),
	}

	// Mock the profilesVariablesByIdentifier that would be passed from service layer
	profilesVars := []fleet.MDMProfileIdentifierFleetVariables{
		{Identifier: fleet.MDMWindowsProfileUUIDPrefix + "team_profile_1", FleetVariables: []fleet.FleetVarName{fleet.FleetVarHostUUID}},
	}

	_, err = ds.BatchSetMDMProfiles(ctx, ptr.Uint(1), nil, []*fleet.MDMWindowsConfigProfile{teamProf1WithVarsAgain, teamProf2NoChange}, nil, nil, profilesVars)
	require.NoError(t, err)

	// Verify profile 1 has variables again
	err = ds.writer(ctx).SelectContext(ctx, &varNames, stmt, teamProf1.ProfileUUID)
	require.NoError(t, err)
	require.Equal(t, expectedVarNames, varNames, "Profile 1 should have variables again")

	// Verify profile 2 still has no variables
	err = ds.writer(ctx).SelectContext(ctx, &varNames, stmt, teamProf2.ProfileUUID)
	require.NoError(t, err)
	require.Empty(t, varNames, "Profile 2 should still have no variables")
}

func testSetOrReplaceMDMWindowsConfigProfile(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	getProfileByTeamAndName := func(tmID *uint, name string) *fleet.MDMWindowsConfigProfile {
		var prof fleet.MDMWindowsConfigProfile
		var teamID uint
		if tmID != nil {
			teamID = *tmID
		}
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &prof,
				`SELECT profile_uuid, team_id, name, syncml, created_at, uploaded_at FROM mdm_windows_configuration_profiles WHERE team_id = ? AND name = ?`,
				teamID, name)
		})
		return &prof
	}

	// nothing for no-team, nothing for team 1
	expectWindowsProfiles(t, ds, nil, nil)
	expectWindowsProfiles(t, ds, ptr.Uint(1), nil)

	// create a profile for no-team
	cp1 := *windowsConfigProfileForTest(t, "N1", "N1")
	err := ds.SetOrUpdateMDMWindowsConfigProfile(ctx, cp1)
	require.NoError(t, err)
	profNoTmN1 := getProfileByTeamAndName(nil, "N1")

	// creating the same profile for Apple / no-team fails
	_, err = ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("N1", "I1", 0), nil)
	require.Error(t, err)

	cp1.UploadedAt = profNoTmN1.UploadedAt
	profs1 := expectWindowsProfiles(t, ds, nil, []*fleet.MDMWindowsConfigProfile{&cp1})

	// wait a second to ensure timestamps in the DB change
	time.Sleep(time.Second)

	// update the profile content for no-team
	cp2 := *windowsConfigProfileForTest(t, "N1", "N1.modified")
	err = ds.SetOrUpdateMDMWindowsConfigProfile(ctx, cp2)
	require.NoError(t, err)

	profNoTmN1b := getProfileByTeamAndName(nil, "N1")
	profs2 := expectWindowsProfiles(t, ds, nil, []*fleet.MDMWindowsConfigProfile{&cp2})

	// profile UUIDs are the same
	require.Equal(t, profs1["N1"], profs2["N1"])
	// uploaded_at is not the same
	require.False(t, profNoTmN1.UploadedAt.Equal(profNoTmN1b.UploadedAt))

	// the pre-edit content was retained so the profile-manager cron can build <Delete> commands for LocURIs the edit dropped
	retainedSyncML := func(t *testing.T) [][]byte {
		t.Helper()
		var retained [][]byte
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &retained,
				`SELECT syncml FROM mdm_windows_configuration_profiles_prior_content WHERE profile_uuid = ?`, profNoTmN1.ProfileUUID)
		})
		return retained
	}
	require.Equal(t, [][]byte{profNoTmN1.SyncML}, retainedSyncML(t))

	// wait a second to ensure timestamps in the DB change
	time.Sleep(time.Second)

	// update the profile for no-team without change
	err = ds.SetOrUpdateMDMWindowsConfigProfile(ctx, cp2)
	require.NoError(t, err)
	cp2.UploadedAt = profNoTmN1b.UploadedAt
	expectWindowsProfiles(t, ds, nil, []*fleet.MDMWindowsConfigProfile{&cp2})

	// a no-change update retains nothing new
	require.Equal(t, [][]byte{profNoTmN1.SyncML}, retainedSyncML(t))

	// create a profile for Apple and team 1 with that name works
	_, err = ds.NewMDMAppleConfigProfile(ctx, *generateAppleCP("N1", "I1", 1), nil)
	require.NoError(t, err)

	// try to create that profile for Windows and team 1 fails
	cp3 := *windowsConfigProfileForTest(t, "N1", "N1")
	cp3.TeamID = ptr.Uint(1)
	err = ds.SetOrUpdateMDMWindowsConfigProfile(ctx, cp3)
	require.Error(t, err)

	expectWindowsProfiles(t, ds, ptr.Uint(1), nil)

	// create a profile with the same name for team 2 works
	cp4 := *windowsConfigProfileForTest(t, "N1", "N1")
	cp4.TeamID = ptr.Uint(2)
	err = ds.SetOrUpdateMDMWindowsConfigProfile(ctx, cp4)
	require.NoError(t, err)

	profs3 := expectWindowsProfiles(t, ds, ptr.Uint(2), []*fleet.MDMWindowsConfigProfile{&cp4})
	// profile UUIDs are not the same as for no-team
	require.NotEqual(t, profs3["N1"], profs2["N1"])

	// create a different profile for no-team
	cp5 := *windowsConfigProfileForTest(t, "N2", "N2")
	err = ds.SetOrUpdateMDMWindowsConfigProfile(ctx, cp5)
	require.NoError(t, err)

	expectWindowsProfiles(t, ds, nil, []*fleet.MDMWindowsConfigProfile{&cp2, &cp5})

	// update that profile for no-team
	cp6 := *windowsConfigProfileForTest(t, "N2", "N2.modified")
	err = ds.SetOrUpdateMDMWindowsConfigProfile(ctx, cp6)
	require.NoError(t, err)

	expectWindowsProfiles(t, ds, nil, []*fleet.MDMWindowsConfigProfile{&cp2, &cp6})
}

func testMDMWindowsProfileLabels(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	// Create a windows host
	u := uuid.New().String()
	host, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		// Set this slightly in the past to test dynamic label exclusion
		LabelUpdatedAt:  time.Now().Add(-5 * time.Second),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         &u,
		UUID:            u,
		Hostname:        u,
		Platform:        "windows",
	})
	require.NoError(t, err)
	windowsEnroll(t, ds, host)

	// "include-any" labels
	l1, err := ds.NewLabel(ctx, &fleet.Label{
		Name:        "include-any-label1",
		Description: "desc",
		Query:       "select 1;",
	})
	require.NoError(t, err)

	l2, err := ds.NewLabel(ctx, &fleet.Label{
		Name:        "include-any-label2",
		Description: "desc",
		Query:       "select 1;",
	})
	require.NoError(t, err)

	l3, err := ds.NewLabel(ctx, &fleet.Label{
		Name:        "include-any-label3",
		Description: "desc",
		Query:       "select 1;",
	})
	require.NoError(t, err)

	// include-all labels
	l4, err := ds.NewLabel(ctx, &fleet.Label{
		Name:        "include-all-label4",
		Description: "desc",
		Query:       "select 1;",
	})
	require.NoError(t, err)

	l5, err := ds.NewLabel(ctx, &fleet.Label{
		Name:        "include-all-label5",
		Description: "desc",
		Query:       "select 1;",
	})
	require.NoError(t, err)

	// exclude-any labels
	l6, err := ds.NewLabel(ctx, &fleet.Label{
		Name:        "exclude-any-label6",
		Description: "desc",
		Query:       "select 1;",
	})
	require.NoError(t, err)

	l7, err := ds.NewLabel(ctx, &fleet.Label{
		Name:                "exclude-any-label7",
		Description:         "desc",
		LabelMembershipType: fleet.LabelMembershipTypeManual,
	})
	require.NoError(t, err)

	// Create a profile with "include-any" with l1
	includeAnyProf, err := ds.NewMDMWindowsConfigProfile(
		ctx,
		*windowsConfigProfileForTest(t, "prof-include-any", "./Foo/Bar", l1, l2, l3),
		nil,
	)
	require.NoError(t, err)
	require.NotEmpty(t, includeAnyProf.ProfileUUID)
	profileChecksums := make(map[string][]byte)
	checksum := md5.Sum(includeAnyProf.SyncML) // nolint:gosec // used only to hash for efficient comparisons
	profileChecksums[includeAnyProf.ProfileUUID] = checksum[:]

	// Create a profile with "include-all" with l4 and l5
	includeAllProf, err := ds.NewMDMWindowsConfigProfile(
		ctx,
		*windowsConfigProfileForTest(t, "prof-include-all", "./Foo/Bar", l4, l5),
		nil,
	)
	require.NoError(t, err)
	require.NotEmpty(t, includeAllProf.ProfileUUID)
	checksum = md5.Sum(includeAllProf.SyncML) // nolint:gosec // used only to hash for efficient comparisons
	profileChecksums[includeAllProf.ProfileUUID] = checksum[:]

	// Create a profile with "exclude-any" with l6 and l7
	excludeAnyProf, err := ds.NewMDMWindowsConfigProfile(
		ctx,
		*windowsConfigProfileForTest(t, "prof-exclude-any", "./Foo/Bar", l6, l7),
		nil,
	)
	require.NoError(t, err)
	checksum = md5.Sum(excludeAnyProf.SyncML) // nolint:gosec // used only to hash for efficient comparisons
	profileChecksums[excludeAnyProf.ProfileUUID] = checksum[:]

	// Create a profile with "exclude-any" with l7 only since it is a manual label
	excludeAnyManualProf, err := ds.NewMDMWindowsConfigProfile(
		ctx,
		*windowsConfigProfileForTest(t, "prof-exclude-any-manual", "./Foo/Bar", l7),
		nil,
	)
	require.NoError(t, err)
	checksum = md5.Sum(excludeAnyManualProf.SyncML) // nolint:gosec // used only to hash for efficient comparisons
	profileChecksums[excludeAnyManualProf.ProfileUUID] = checksum[:]

	// Connect the host and l1, l4, l5
	err = ds.AddLabelsToHost(ctx, host.ID, []uint{l1.ID, l4.ID, l5.ID})
	require.NoError(t, err)

	// We should see 3 profiles in the "to install" list
	profilesToInstall, _ := windowsReconcileDeltasForTest(t, ds)
	require.ElementsMatch(t, []*fleet.MDMWindowsProfilePayload{
		{
			ProfileUUID: includeAllProf.ProfileUUID, ProfileName: includeAllProf.Name, HostUUID: host.UUID,
			Checksum: profileChecksums[includeAllProf.ProfileUUID],
		},
		{
			ProfileUUID: includeAnyProf.ProfileUUID, ProfileName: includeAnyProf.Name, HostUUID: host.UUID,
			Checksum: profileChecksums[includeAnyProf.ProfileUUID],
		},
		{
			ProfileUUID: excludeAnyManualProf.ProfileUUID, ProfileName: excludeAnyManualProf.Name, HostUUID: host.UUID,
			Checksum: profileChecksums[excludeAnyManualProf.ProfileUUID],
		},
	}, profilesToInstall)

	host.LabelUpdatedAt = time.Now().Add(1 * time.Second)
	err = ds.UpdateHost(ctx, host)
	require.NoError(t, err)

	// We should see all 4  profiles in the "to install" list
	profilesToInstall, _ = windowsReconcileDeltasForTest(t, ds)
	require.ElementsMatch(t, []*fleet.MDMWindowsProfilePayload{
		{
			ProfileUUID: includeAllProf.ProfileUUID, ProfileName: includeAllProf.Name, HostUUID: host.UUID,
			Checksum: profileChecksums[includeAllProf.ProfileUUID],
		},
		{
			ProfileUUID: includeAnyProf.ProfileUUID, ProfileName: includeAnyProf.Name, HostUUID: host.UUID,
			Checksum: profileChecksums[includeAnyProf.ProfileUUID],
		},
		{
			ProfileUUID: excludeAnyProf.ProfileUUID, ProfileName: excludeAnyProf.Name, HostUUID: host.UUID,
			Checksum: profileChecksums[excludeAnyProf.ProfileUUID],
		},
		{
			ProfileUUID: excludeAnyManualProf.ProfileUUID, ProfileName: excludeAnyManualProf.Name, HostUUID: host.UUID,
			Checksum: profileChecksums[excludeAnyManualProf.ProfileUUID],
		},
	}, profilesToInstall)

	// Remove the l1<->host relationship, but add l2<->labelHost. The profile should still show
	// up since it's "include any"
	err = ds.RemoveLabelsFromHost(ctx, host.ID, []uint{l1.ID})
	require.NoError(t, err)

	err = ds.AddLabelsToHost(ctx, host.ID, []uint{l2.ID})
	require.NoError(t, err)

	profilesToInstall, _ = windowsReconcileDeltasForTest(t, ds)
	require.ElementsMatch(t, []*fleet.MDMWindowsProfilePayload{
		{
			ProfileUUID: includeAllProf.ProfileUUID, ProfileName: includeAllProf.Name, HostUUID: host.UUID,
			Checksum: profileChecksums[includeAllProf.ProfileUUID],
		},
		{
			ProfileUUID: includeAnyProf.ProfileUUID, ProfileName: includeAnyProf.Name, HostUUID: host.UUID,
			Checksum: profileChecksums[includeAnyProf.ProfileUUID],
		},
		{
			ProfileUUID: excludeAnyProf.ProfileUUID, ProfileName: excludeAnyProf.Name, HostUUID: host.UUID,
			Checksum: profileChecksums[excludeAnyProf.ProfileUUID],
		},
		{
			ProfileUUID: excludeAnyManualProf.ProfileUUID, ProfileName: excludeAnyManualProf.Name, HostUUID: host.UUID,
			Checksum: profileChecksums[excludeAnyManualProf.ProfileUUID],
		},
	}, profilesToInstall)

	// Remove the l2<->host relationship. Since the profile is "include-any", it should no longer
	// show up
	err = ds.RemoveLabelsFromHost(ctx, host.ID, []uint{l2.ID})
	require.NoError(t, err)

	profilesToInstall, _ = windowsReconcileDeltasForTest(t, ds)
	require.ElementsMatch(t, []*fleet.MDMWindowsProfilePayload{
		{
			ProfileUUID: includeAllProf.ProfileUUID, ProfileName: includeAllProf.Name, HostUUID: host.UUID,
			Checksum: profileChecksums[includeAllProf.ProfileUUID],
		},
		{
			ProfileUUID: excludeAnyProf.ProfileUUID, ProfileName: excludeAnyProf.Name, HostUUID: host.UUID,
			Checksum: profileChecksums[excludeAnyProf.ProfileUUID],
		},
		{
			ProfileUUID: excludeAnyManualProf.ProfileUUID, ProfileName: excludeAnyManualProf.Name, HostUUID: host.UUID,
			Checksum: profileChecksums[excludeAnyManualProf.ProfileUUID],
		},
	}, profilesToInstall)

	// Remove the l4<->host relationship. Since the profile is "include-all", it should no longer show
	// up even though the l5<->host connection is still there.
	err = ds.RemoveLabelsFromHost(ctx, host.ID, []uint{l4.ID})
	require.NoError(t, err)

	profilesToInstall, _ = windowsReconcileDeltasForTest(t, ds)
	require.ElementsMatch(t, []*fleet.MDMWindowsProfilePayload{
		{
			ProfileUUID: excludeAnyProf.ProfileUUID, ProfileName: excludeAnyProf.Name, HostUUID: host.UUID,
			Checksum: profileChecksums[excludeAnyProf.ProfileUUID],
		},
		{
			ProfileUUID: excludeAnyManualProf.ProfileUUID, ProfileName: excludeAnyManualProf.Name, HostUUID: host.UUID,
			Checksum: profileChecksums[excludeAnyManualProf.ProfileUUID],
		},
	}, profilesToInstall)

	// Add a l6<->host relationship. The exclude-any profile with l6 and l7 should be gone now with only
	// the exclude-any-manual profile remaining.
	err = ds.AddLabelsToHost(ctx, host.ID, []uint{l6.ID})
	require.NoError(t, err)

	profilesToInstall, _ = windowsReconcileDeltasForTest(t, ds)
	require.ElementsMatch(t, []*fleet.MDMWindowsProfilePayload{
		{
			ProfileUUID: excludeAnyManualProf.ProfileUUID, ProfileName: excludeAnyManualProf.Name, HostUUID: host.UUID,
			Checksum: profileChecksums[excludeAnyManualProf.ProfileUUID],
		},
	}, profilesToInstall)
}

func testMDMWindowsProfileLabelsCombined(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// Use a dedicated team to isolate from other tests in the same suite.
	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "combined-label-test-team"})
	require.NoError(t, err)

	u := uuid.New().String()
	host, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now().Add(-5 * time.Second),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		NodeKey:         &u,
		UUID:            u,
		Hostname:        u,
		Platform:        "windows",
		TeamID:          &tm.ID,
	})
	require.NoError(t, err)
	windowsEnroll(t, ds, host)

	incLabel, err := ds.NewLabel(ctx, &fleet.Label{Name: "include-any-combined", Query: "select 1;"})
	require.NoError(t, err)
	excLabel, err := ds.NewLabel(ctx, &fleet.Label{
		Name:                "exclude-combined",
		LabelMembershipType: fleet.LabelMembershipTypeManual,
	})
	require.NoError(t, err)
	incAllLabel1, err := ds.NewLabel(ctx, &fleet.Label{Name: "include-all-combined-1", Query: "select 1;"})
	require.NoError(t, err)
	incAllLabel2, err := ds.NewLabel(ctx, &fleet.Label{Name: "include-all-combined-2", Query: "select 1;"})
	require.NoError(t, err)

	// Profile: include-any + exclude-any (scoped to the test team)
	profAnyExcl := windowsConfigProfileForTest(t, "prof-include-any-exclude", "./combined/any", incLabel, excLabel)
	profAnyExcl.TeamID = &tm.ID
	inclAnyExclProf, err := ds.NewMDMWindowsConfigProfile(ctx, *profAnyExcl, nil)
	require.NoError(t, err)
	sumAny := md5.Sum(inclAnyExclProf.SyncML) //nolint:gosec
	checksumAnyExcl := append([]byte{}, sumAny[:]...)

	// Profile: include-all + exclude-any (scoped to the test team)
	profAllExcl := windowsConfigProfileForTest(t, "prof-include-all-exclude", "./combined/all", incAllLabel1, incAllLabel2, excLabel)
	profAllExcl.TeamID = &tm.ID
	inclAllExclProf, err := ds.NewMDMWindowsConfigProfile(ctx, *profAllExcl, nil)
	require.NoError(t, err)
	sumAll := md5.Sum(inclAllExclProf.SyncML) //nolint:gosec
	checksumAllExcl := append([]byte{}, sumAll[:]...)

	// Host in include label, not in exclude -> both profiles should apply
	err = ds.AddLabelsToHost(ctx, host.ID, []uint{incLabel.ID, incAllLabel1.ID, incAllLabel2.ID})
	require.NoError(t, err)

	// Update label_updated_at so dynamic labels are considered
	host.LabelUpdatedAt = time.Now().Add(1 * time.Second)
	err = ds.UpdateHost(ctx, host)
	require.NoError(t, err)

	profilesToInstall, _ := windowsReconcileDeltasForTest(t, ds)
	require.ElementsMatch(t, []*fleet.MDMWindowsProfilePayload{
		{ProfileUUID: inclAnyExclProf.ProfileUUID, ProfileName: inclAnyExclProf.Name, HostUUID: host.UUID, Checksum: checksumAnyExcl},
		{ProfileUUID: inclAllExclProf.ProfileUUID, ProfileName: inclAllExclProf.Name, HostUUID: host.UUID, Checksum: checksumAllExcl},
	}, profilesToInstall)

	// Add host to exclude label -> neither profile should apply
	err = ds.AddLabelsToHost(ctx, host.ID, []uint{excLabel.ID})
	require.NoError(t, err)

	profilesToInstall, _ = windowsReconcileDeltasForTest(t, ds)
	require.Empty(t, profilesToInstall)

	// Remove host from exclude label -> both profiles should apply again
	err = ds.RemoveLabelsFromHost(ctx, host.ID, []uint{excLabel.ID})
	require.NoError(t, err)

	profilesToInstall, _ = windowsReconcileDeltasForTest(t, ds)
	require.ElementsMatch(t, []*fleet.MDMWindowsProfilePayload{
		{ProfileUUID: inclAnyExclProf.ProfileUUID, ProfileName: inclAnyExclProf.Name, HostUUID: host.UUID, Checksum: checksumAnyExcl},
		{ProfileUUID: inclAllExclProf.ProfileUUID, ProfileName: inclAllExclProf.Name, HostUUID: host.UUID, Checksum: checksumAllExcl},
	}, profilesToInstall)

	// Remove host from one include-all label -> include-all profile should no longer apply
	err = ds.RemoveLabelsFromHost(ctx, host.ID, []uint{incAllLabel1.ID})
	require.NoError(t, err)

	profilesToInstall, _ = windowsReconcileDeltasForTest(t, ds)
	require.ElementsMatch(t, []*fleet.MDMWindowsProfilePayload{
		{ProfileUUID: inclAnyExclProf.ProfileUUID, ProfileName: inclAnyExclProf.Name, HostUUID: host.UUID, Checksum: checksumAnyExcl},
	}, profilesToInstall)

	// Remove host from include-any label -> include-any profile should no longer apply either
	err = ds.RemoveLabelsFromHost(ctx, host.ID, []uint{incLabel.ID})
	require.NoError(t, err)

	profilesToInstall, _ = windowsReconcileDeltasForTest(t, ds)
	require.Empty(t, profilesToInstall)
}

func expectWindowsProfiles(
	t *testing.T,
	ds *Datastore,
	tmID *uint,
	want []*fleet.MDMWindowsConfigProfile,
) map[string]string {
	if tmID == nil {
		tmID = ptr.Uint(0)
	}

	var got []*fleet.MDMWindowsConfigProfile
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		ctx := context.Background()
		return sqlx.SelectContext(ctx, q, &got,
			`SELECT profile_uuid, team_id, name, syncml, created_at, uploaded_at FROM mdm_windows_configuration_profiles WHERE team_id = ?`,
			tmID)
	})

	// create map of expected profiles keyed by name
	wantMap := make(map[string]*fleet.MDMWindowsConfigProfile, len(want))
	for _, cp := range want {
		wantMap[cp.Name] = cp
	}

	// compare only the fields we care about, and build the resulting map of
	// profile name as key to profile UUID as value
	m := make(map[string]string)
	for _, gotp := range got {
		m[gotp.Name] = gotp.ProfileUUID
		if gotp.TeamID != nil && *gotp.TeamID == 0 {
			gotp.TeamID = nil
		}

		// ProfileUUID is non-empty and starts with "w", but otherwise we don't
		// care about it for test assertions.
		require.NotEmpty(t, gotp.ProfileUUID)
		require.True(t, strings.HasPrefix(gotp.ProfileUUID, "w"))
		gotp.ProfileUUID = ""

		gotp.CreatedAt = time.Time{}

		// if an expected uploaded_at timestamp is provided for this profile, keep
		// its value, otherwise clear it as we don't care about asserting its
		// value.
		if wantp := wantMap[gotp.Name]; wantp == nil || wantp.UploadedAt.IsZero() {
			gotp.UploadedAt = time.Time{}
		}
	}
	// order is not guaranteed
	require.ElementsMatch(t, want, got)

	return m
}

func testBatchSetMDMWindowsProfiles(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	applyAndExpect := func(newSet []*fleet.MDMWindowsConfigProfile, tmID *uint, want []*fleet.MDMWindowsConfigProfile,
		wantUpdated bool,
	) map[string]string {
		err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
			updatedDB, _, err := ds.batchSetMDMWindowsProfilesDB(ctx, tx, tmID, newSet, nil)
			require.NoError(t, err)
			assert.Equal(t, wantUpdated, updatedDB)
			return err
		})
		require.NoError(t, err)
		return expectWindowsProfiles(t, ds, tmID, want)
	}

	getProfileByTeamAndName := func(tmID *uint, name string) *fleet.MDMWindowsConfigProfile {
		var prof fleet.MDMWindowsConfigProfile
		var teamID uint
		if tmID != nil {
			teamID = *tmID
		}
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &prof,
				`SELECT profile_uuid, team_id, name, syncml, created_at, uploaded_at FROM mdm_windows_configuration_profiles WHERE team_id = ? AND name = ?`,
				teamID, name)
		})
		return &prof
	}

	withTeamID := func(p *fleet.MDMWindowsConfigProfile, tmID uint) *fleet.MDMWindowsConfigProfile {
		p.TeamID = &tmID
		return p
	}
	withUploadedAt := func(p *fleet.MDMWindowsConfigProfile, ua time.Time) *fleet.MDMWindowsConfigProfile {
		p.UploadedAt = ua
		return p
	}

	// apply empty set for no-team
	applyAndExpect(nil, nil, nil, false)

	// apply single profile set for tm1
	mTm1 := applyAndExpect([]*fleet.MDMWindowsConfigProfile{
		windowsConfigProfileForTest(t, "N1", "l1"),
	}, ptr.Uint(1), []*fleet.MDMWindowsConfigProfile{
		withTeamID(windowsConfigProfileForTest(t, "N1", "l1"), 1),
	}, true)
	profTm1N1 := getProfileByTeamAndName(ptr.Uint(1), "N1")

	// apply single profile set for no-team
	applyAndExpect([]*fleet.MDMWindowsConfigProfile{
		windowsConfigProfileForTest(t, "N1", "l1"),
	}, nil, []*fleet.MDMWindowsConfigProfile{
		windowsConfigProfileForTest(t, "N1", "l1"),
	}, true)

	// wait a second to ensure timestamps in the DB change
	time.Sleep(time.Second)

	// apply new profile set for tm1
	mTm1b := applyAndExpect([]*fleet.MDMWindowsConfigProfile{
		windowsConfigProfileForTest(t, "N1", "l1"), // unchanged
		windowsConfigProfileForTest(t, "N2", "l2"),
	}, ptr.Uint(1), []*fleet.MDMWindowsConfigProfile{
		withUploadedAt(withTeamID(windowsConfigProfileForTest(t, "N1", "l1"), 1), profTm1N1.UploadedAt),
		withTeamID(windowsConfigProfileForTest(t, "N2", "l2"), 1),
	}, true)
	// uuid for N1-I1 is unchanged
	require.Equal(t, mTm1["I1"], mTm1b["I1"])
	profTm1N2 := getProfileByTeamAndName(ptr.Uint(1), "N2")

	// wait a second to ensure timestamps in the DB change
	time.Sleep(time.Second)

	// apply edited profile (by content only), unchanged profile and new profile
	// for tm1
	mTm1c := applyAndExpect([]*fleet.MDMWindowsConfigProfile{
		windowsConfigProfileForTest(t, "N1", "l1b"), // content updated
		windowsConfigProfileForTest(t, "N2", "l2"),  // unchanged
		windowsConfigProfileForTest(t, "N3", "l3"),  // new
	}, ptr.Uint(1), []*fleet.MDMWindowsConfigProfile{
		withTeamID(windowsConfigProfileForTest(t, "N1", "l1b"), 1),
		withUploadedAt(withTeamID(windowsConfigProfileForTest(t, "N2", "l2"), 1), profTm1N2.UploadedAt),
		withTeamID(windowsConfigProfileForTest(t, "N3", "l3"), 1),
	}, true)
	// uuid for N1-I1 is unchanged
	require.Equal(t, mTm1b["I1"], mTm1c["I1"])
	// uuid for N2-I2 is unchanged
	require.Equal(t, mTm1b["I2"], mTm1c["I2"])

	profTm1N1c := getProfileByTeamAndName(ptr.Uint(1), "N1")
	// uploaded-at was modified because the content changed
	require.False(t, profTm1N1.UploadedAt.Equal(profTm1N1c.UploadedAt))

	// apply only new profiles to no-team
	applyAndExpect([]*fleet.MDMWindowsConfigProfile{
		windowsConfigProfileForTest(t, "N4", "l4"),
		windowsConfigProfileForTest(t, "N5", "l5"),
	}, nil, []*fleet.MDMWindowsConfigProfile{
		windowsConfigProfileForTest(t, "N4", "l4"),
		windowsConfigProfileForTest(t, "N5", "l5"),
	}, true)

	// apply the same thing again -- nothing updated
	applyAndExpect([]*fleet.MDMWindowsConfigProfile{
		windowsConfigProfileForTest(t, "N4", "l4"),
		windowsConfigProfileForTest(t, "N5", "l5"),
	}, nil, []*fleet.MDMWindowsConfigProfile{
		windowsConfigProfileForTest(t, "N4", "l4"),
		windowsConfigProfileForTest(t, "N5", "l5"),
	}, false)

	// Change the content of one profile -- update expected
	applyAndExpect([]*fleet.MDMWindowsConfigProfile{
		windowsConfigProfileForTest(t, "N4", "l4b"),
		windowsConfigProfileForTest(t, "N5", "l5"),
	}, nil, []*fleet.MDMWindowsConfigProfile{
		windowsConfigProfileForTest(t, "N4", "l4b"),
		windowsConfigProfileForTest(t, "N5", "l5"),
	}, true)

	// clear profiles for tm1
	applyAndExpect(nil, ptr.Uint(1), nil, true)
}

// if the label name starts with "exclude-", the label is considered an "exclude-any", otherwise
// it is an "include-all".
func windowsConfigProfileForTest(t *testing.T, name, locURI string, labels ...*fleet.Label) *fleet.MDMWindowsConfigProfile {
	prof := &fleet.MDMWindowsConfigProfile{
		Name: name,
		SyncML: []byte(fmt.Sprintf(`
			<Replace>
				<Item>
				  <Target>
					  <LocURI>%s</LocURI>
				  </Target>
				</Item>
			</Replace>
		`, locURI)),
	}

	for _, lbl := range labels {
		switch {
		case strings.HasPrefix(lbl.Name, "exclude-"):
			prof.LabelsExcludeAny = append(prof.LabelsExcludeAny, fleet.ConfigurationProfileLabel{LabelName: lbl.Name, LabelID: lbl.ID})
		case strings.HasPrefix(lbl.Name, "include-any-"):
			prof.LabelsIncludeAny = append(prof.LabelsIncludeAny, fleet.ConfigurationProfileLabel{LabelName: lbl.Name, LabelID: lbl.ID})
		default:
			prof.LabelsIncludeAll = append(prof.LabelsIncludeAll, fleet.ConfigurationProfileLabel{LabelName: lbl.Name, LabelID: lbl.ID})
		}
	}

	return prof
}

func TestCompressWindowsMDMResponse(t *testing.T) {
	// A representative SyncML envelope: highly compressible XML with repeated structure. Reused by the round-trip and shrink cases.
	realisticEnvelope := []byte(`<SyncML xmlns="SYNCML:SYNCML1.2"><SyncHdr><VerDTD>1.2</VerDTD></SyncHdr><SyncBody>` +
		strings.Repeat(`<Status><CmdID>1</CmdID><MsgRef>1</MsgRef><CmdRef>2</CmdRef><Cmd>Replace</Cmd><Data>200</Data></Status>`, 200) +
		`</SyncBody></SyncML>`)

	t.Run("round-trip restores the input", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			input []byte
		}{
			{"realistic envelope", realisticEnvelope},
			{"small envelope", []byte(`<SyncML/>`)},
			{"empty", []byte("")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				compressed, err := compressWindowsMDMResponse(tc.input)
				require.NoError(t, err)

				decompressed, err := decompressWindowsMDMResponse(compressed)
				require.NoError(t, err)
				require.Equal(t, tc.input, decompressed)
			})
		}
	})

	t.Run("compression shrinks a realistic envelope", func(t *testing.T) {
		compressed, err := compressWindowsMDMResponse(realisticEnvelope)
		require.NoError(t, err)
		require.Less(t, len(compressed), len(realisticEnvelope), "compressed value must be smaller than the original envelope")
	})

	t.Run("decompress passes through empty stored bytes", func(t *testing.T) {
		out, err := decompressWindowsMDMResponse([]byte{})
		require.NoError(t, err)
		require.Empty(t, out)
	})

	t.Run("decompress rejects non-gzip data", func(t *testing.T) {
		_, err := decompressWindowsMDMResponse([]byte("not-gzip-data"))
		require.Error(t, err)
	})
}

// TestTruncateMDMWindowsProfileDetail covers the one thing specific to this wrapper: the cap is the TEXT column's budget in
// bytes. str.TruncateBytes owns rune-boundary safety, the marker, and the edge cases, and pkg/str tests those.
//
// Multi-byte input is what makes this a real check. Capping the same number of multi-byte runes by character count would
// return several times the byte budget and still overflow the column, so an ASCII-only case would not catch that mistake.
func TestTruncateMDMWindowsProfileDetail(t *testing.T) {
	t.Parallel()

	got := truncateMDMWindowsProfileDetail(strings.Repeat("é", maxMDMWindowsProfileDetailLen))
	require.LessOrEqual(t, len(got), maxMDMWindowsProfileDetailLen)
}

// testUserChannelRejection covers what the ack path does when the device rejects a user-channel write while Fleet is still
// waiting for a user context that can arrive. An install must not spend its retry budget, and a removal must not be recorded as
// complete. Both become real once the user is actually signed in.
func testUserChannelRejection(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// An Entra-style enrollment: a real UPN binds a user identity, so a user context can still arrive.
	enrolledDevice := createEnrolledDevice(t, ds)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE mdm_windows_enrollments SET enroll_user_id = ? WHERE id = ?`,
			"victor@example.com", enrolledDevice.ID)
		return err
	})
	enrolledDevice.MDMEnrollUserID = "victor@example.com"

	profileUUID := "w" + uuid.NewString()

	// sendUserChannelFailure queues a user-scoped command, points the host profile row at it, and acks it with a 500 on
	// the user-channel LocURI: the signature measured on hardware.
	sendUserChannelFailure := func(t *testing.T) {
		t.Helper()
		commandUUID := uuid.NewString()
		replaceUUID := uuid.NewString()
		cmd := &fleet.MDMWindowsCommand{
			CommandUUID: commandUUID,
			RawCommand: []byte(fmt.Sprintf(
				`<Atomic><CmdID>%s</CmdID><Replace><CmdID>%s</CmdID><Item><Target>`+
					`<LocURI>./User/Vendor/MSFT/Policy/Config/Experience/AllowTailoredExperiencesWithDiagnosticData</LocURI>`+
					`</Target><Data>0</Data></Item></Replace></Atomic>`, commandUUID, replaceUUID,
			)),
		}
		require.NoError(t, insertWindowsMDMCommandForEnrollments(t, ds, cmd, enrolledDevice))

		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `
INSERT INTO host_mdm_windows_profiles (host_uuid, status, operation_type, command_uuid, profile_name, profile_uuid)
VALUES (?, 'pending', 'install', ?, 'user-scoped', ?)
ON DUPLICATE KEY UPDATE status = 'pending', command_uuid = VALUES(command_uuid)`,
				enrolledDevice.HostUUID, commandUUID, profileUUID)
			return err
		})

		enriched := createResponseAsEnrichedSyncML(t, enrolledDevice, []enrichResponseEntry{
			{Type: "Atomic", StatusCode: 507, UUID: commandUUID},
			{Type: "Replace", StatusCode: 500, UUID: replaceUUID},
		})
		_, err := ds.MDMWindowsSaveResponse(ctx, enrolledDevice, enriched, []string{})
		require.NoError(t, err)
	}

	// sendUserChannelRemoveRejection queues a user-scoped <Delete>, points a remove row at it, and acks it with a 405: what
	// Windows returns for a user-channel node it cannot reach. Removal is best-effort, so this reads as a completed removal
	// and drops the row unless the user-context exemption catches it first.
	sendUserChannelRemoveRejection := func(t *testing.T, removeProfileUUID string) {
		t.Helper()
		commandUUID := uuid.NewString()
		cmd := &fleet.MDMWindowsCommand{
			CommandUUID: commandUUID,
			RawCommand: []byte(fmt.Sprintf(
				`<Delete><CmdID>%s</CmdID><Item><Target>`+
					`<LocURI>./User/Vendor/MSFT/Policy/Config/Experience/AllowTailoredExperiencesWithDiagnosticData</LocURI>`+
					`</Target></Item></Delete>`, commandUUID,
			)),
		}
		require.NoError(t, insertWindowsMDMCommandForEnrollments(t, ds, cmd, enrolledDevice))

		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `
INSERT INTO host_mdm_windows_profiles (host_uuid, status, operation_type, command_uuid, profile_name, profile_uuid)
VALUES (?, 'pending', 'remove', ?, 'user-scoped', ?)
ON DUPLICATE KEY UPDATE status = 'pending', operation_type = 'remove', command_uuid = VALUES(command_uuid)`,
				enrolledDevice.HostUUID, commandUUID, removeProfileUUID)
			return err
		})

		enriched := createResponseAsEnrichedSyncML(t, enrolledDevice, []enrichResponseEntry{
			{Type: "Delete", StatusCode: 405, UUID: commandUUID},
		})
		_, err := ds.MDMWindowsSaveResponse(ctx, enrolledDevice, enriched, []string{})
		require.NoError(t, err)
	}

	type profileRow struct {
		Status  *string `db:"status"`
		Retries int     `db:"retries"`
		Detail  string  `db:"detail"`
	}
	// readRow reports whether the row still exists as well as its contents: a resolved removal deletes its row outright.
	readRow := func(t *testing.T, wantProfileUUID string) (profileRow, bool) {
		t.Helper()
		var rows []profileRow
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &rows, `SELECT status, retries, detail FROM host_mdm_windows_profiles
				WHERE host_uuid = ? AND profile_uuid = ?`, enrolledDevice.HostUUID, wantProfileUUID)
		})
		if len(rows) == 0 {
			return profileRow{}, false
		}
		return rows[0], true
	}
	setLoginStatus := func(t *testing.T, status fleet.WindowsMDMLoginStatus) {
		t.Helper()
		require.NoError(t, ds.SetMDMWindowsEnrollmentLoginStatus(ctx, enrolledDevice.ID, &status))
		enrolledDevice.LastLoginStatus = &status
	}

	t.Run("no retry is spent while the user context can still arrive", func(t *testing.T) {
		sendUserChannelFailure(t)

		row, found := readRow(t, profileUUID)
		require.True(t, found)
		require.Nil(t, row.Status, "the row returns to pending so the reconciler revisits it")
		require.Zero(t, row.Retries, "a write Fleet sent too early must not consume the retry budget")
		require.Equal(t, fleet.WindowsUserScopeHoldDetail, row.Detail)
	})

	t.Run("the exemption does not repeat once the user is signed in", func(t *testing.T) {
		// The device now reports a signed-in MDM user, so the same rejection is a real failure.
		setLoginStatus(t, fleet.WindowsMDMLoginStatusUser)

		sendUserChannelFailure(t)

		row, found := readRow(t, profileUUID)
		require.True(t, found)
		require.Equal(t, 1, row.Retries, "normal retry accounting applies once the user context is present")
	})

	// A rejected removal is the dangerous direction: 405 maps to verified, which deletes the row and reports the profile gone
	// while its setting is still applied in a signed-out user's hive. This is the sign-out race, the one case the reconciler's
	// gate cannot catch, since the user context was present when the <Delete> was sent.
	t.Run("a rejected user-scoped removal is held rather than reported as removed", func(t *testing.T) {
		setLoginStatus(t, fleet.WindowsMDMLoginStatusOthers)
		removeProfileUUID := "w" + uuid.NewString()

		sendUserChannelRemoveRejection(t, removeProfileUUID)

		row, found := readRow(t, removeProfileUUID)
		require.True(t, found, "the row must survive: the setting may still be applied in a signed-out user's hive")
		require.Nil(t, row.Status, "a NULL status returns the removal to the reconciler, which holds it until a user signs in")
		require.Equal(t, fleet.WindowsUserScopeRemoveHoldDetail, row.Detail)
		require.Zero(t, row.Retries, "a removal Fleet sent too early must not consume the retry budget either")
	})

	t.Run("a rejected user-scoped removal resolves once the user is signed in", func(t *testing.T) {
		// With a user signed in, 405 means what it says: the node is read-only, so the removal is as done as it will get.
		setLoginStatus(t, fleet.WindowsMDMLoginStatusUser)
		removeProfileUUID := "w" + uuid.NewString()

		sendUserChannelRemoveRejection(t, removeProfileUUID)

		_, found := readRow(t, removeProfileUUID)
		require.False(t, found, "a terminal removal deletes its row rather than leaving it pending forever")
	})

	// These were sent just before fleetd moved the enrollment. The login status still says "user", which is now SYSTEM.
	t.Run("rejections on an enrollment bound to SYSTEM are held", func(t *testing.T) {
		setWindowsAccountSID(t, ds, enrolledDevice.HostUUID, fleet.WindowsSystemAccountSID)
		enrolledDevice.AccountSID = fleet.WindowsSystemAccountSID
		t.Cleanup(func() {
			require.NoError(t, ds.SetMDMWindowsEnrollmentAccountSID(ctx, enrolledDevice.ID, enrolledDevice.MDMEnrollUserID, ""))
			enrolledDevice.AccountSID = ""
		})
		before, found := readRow(t, profileUUID)
		require.True(t, found)

		sendUserChannelFailure(t)
		row, found := readRow(t, profileUUID)
		require.True(t, found)
		require.Nil(t, row.Status)
		require.Equal(t, before.Retries, row.Retries)
		require.Equal(t, fleet.WindowsUserScopeHoldDetailSystem, row.Detail)

		removeProfileUUID := "w" + uuid.NewString()
		sendUserChannelRemoveRejection(t, removeProfileUUID)
		row, found = readRow(t, removeProfileUUID)
		require.True(t, found, "the setting may still be applied in the hive of the user it was delivered to")
		require.Nil(t, row.Status)
		require.Equal(t, fleet.WindowsUserScopeRemoveHoldDetailSystem, row.Detail)
	})
}

// setWindowsAccountSID reports an account for the host's newest enrollment, as the service does.
func setWindowsAccountSID(t *testing.T, ds *Datastore, hostUUID, accountSID string) {
	t.Helper()
	device, err := ds.MDMWindowsGetEnrolledDeviceWithHostUUID(t.Context(), hostUUID)
	require.NoError(t, err)
	require.NoError(t, ds.SetMDMWindowsEnrollmentAccountSID(t.Context(), device.ID, device.MDMEnrollUserID, accountSID))
}

func testMDMWindowsEnrollmentAccountSID(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	const userSID = "S-1-5-21-3465137791-141957962-587370870-1001"

	newHost := func(t *testing.T, name string) *fleet.Host {
		t.Helper()
		return test.NewHost(t, ds, name, "", name+"-key", uuid.NewString(), time.Now(), test.WithPlatform("windows"))
	}
	// requireAccountSID reads the SID every way Fleet does: by device ID in a management session, by host UUID in osquery
	// ingestion, and by host UUID in the reconciler.
	requireAccountSID := func(t *testing.T, hostUUID, deviceID, want string) {
		t.Helper()
		device, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, deviceID)
		require.NoError(t, err)
		require.Equal(t, want, device.AccountSID)
		newest, err := ds.MDMWindowsGetEnrolledDeviceWithHostUUID(ctx, hostUUID)
		require.NoError(t, err)
		if newest.MDMDeviceID == deviceID {
			require.Equal(t, want, newest.AccountSID)
		}
		contexts, err := ds.GetMDMWindowsUserContextByHostUUID(ctx, []string{hostUUID})
		require.NoError(t, err)
		require.Equal(t, want, contexts[hostUUID].AccountSID)
	}

	t.Run("records the account for that host only, and accepts the same report again", func(t *testing.T) {
		host, otherHost := newHost(t, "account-sid"), newHost(t, "account-sid-other")
		deviceID, otherDeviceID := windowsEnroll(t, ds, host), windowsEnroll(t, ds, otherHost)
		requireAccountSID(t, host.UUID, deviceID, "")

		// fleetd reports again after a restart; an unchanged row must still count as found. Then the account changes.
		for _, accountSID := range []string{fleet.WindowsSystemAccountSID, fleet.WindowsSystemAccountSID, userSID} {
			setWindowsAccountSID(t, ds, host.UUID, accountSID)
			requireAccountSID(t, host.UUID, deviceID, accountSID)
		}
		requireAccountSID(t, otherHost.UUID, otherDeviceID, "")
	})

	t.Run("the host's newest enrollment decides", func(t *testing.T) {
		host := newHost(t, "account-sid-two-enrollments")
		olderDeviceID := windowsEnroll(t, ds, host)
		setWindowsAccountSID(t, ds, host.UUID, fleet.WindowsSystemAccountSID)

		newerDeviceID := windowsEnroll(t, ds, host)
		requireAccountSID(t, host.UUID, newerDeviceID, "")
		older, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, olderDeviceID)
		require.NoError(t, err)
		require.Equal(t, fleet.WindowsSystemAccountSID, older.AccountSID)
	})

	t.Run("enrolling the same hardware again clears it", func(t *testing.T) {
		host := newHost(t, "account-sid-reenrolled")
		deviceID := windowsEnroll(t, ds, host)
		setWindowsAccountSID(t, ds, host.UUID, fleet.WindowsSystemAccountSID)

		device, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, deviceID)
		require.NoError(t, err)
		device.MDMDeviceID = uuid.NewString()
		require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, device))
		requireAccountSID(t, host.UUID, device.MDMDeviceID, "")
	})

	t.Run("refused when the enrollment changed or is gone", func(t *testing.T) {
		host := newHost(t, "account-sid-user-changed")
		deviceID := windowsEnroll(t, ds, host)
		device, err := ds.MDMWindowsGetEnrolledDeviceWithHostUUID(ctx, host.UUID)
		require.NoError(t, err)

		// The service checks the enrollment, then writes. If the device enrolls again in between, the same row gets a new enrolled
		// user (maybe an Entra ID one the service would refuse) and an empty account_sid. A write by ID alone would stamp SYSTEM on
		// that unchecked enrollment, so the write also matches the enrolled user that was checked, and fleetd reports again.
		err = ds.SetMDMWindowsEnrollmentAccountSID(ctx, device.ID, "jane@example.com", fleet.WindowsSystemAccountSID)
		require.True(t, fleet.IsNotFound(err), "the enrolled user changed after the check")
		requireAccountSID(t, host.UUID, deviceID, "")
		require.True(t, fleet.IsNotFound(ds.SetMDMWindowsEnrollmentAccountSID(ctx, 1<<31, "", fleet.WindowsSystemAccountSID)))
	})
}

func testSaveResponse(t *testing.T, ds *Datastore) {
	// Set up: 3 devices, 1 command, 1 response for 1 device
	enrolledDevice1 := createEnrolledDevice(t, ds)
	enrolledDevice2 := createEnrolledDevice(t, ds)
	enrolledDevice3 := createEnrolledDevice(t, ds)

	atomicCommandUUID := uuid.NewString()
	replaceCommandUUID := uuid.NewString()
	cmd := &fleet.MDMWindowsCommand{
		CommandUUID: atomicCommandUUID,
		RawCommand: []byte(fmt.Sprintf(`
<Atomic>
	<!-- CmdID generated by Fleet -->
	<CmdID>%s</CmdID>
	<Replace>
		<!-- CmdID generated by Fleet -->
		<CmdID>%s</CmdID>
		<Item>
			<Target>
				<LocURI>./Device/Vendor/MSFT/Policy/Config/System/DisableOneDriveFileSync</LocURI>
			</Target>
			<Meta>
				<Format
					xmlns="syncml:metinf">int
				</Format>
			</Meta>
			<Data>1</Data>
		</Item>
	</Replace>
</Atomic>
`, atomicCommandUUID, replaceCommandUUID)),
		TargetLocURI: "",
	}
	cmdEntries := []enrichResponseEntry{
		{Type: "Atomic", StatusCode: 200, UUID: atomicCommandUUID},
		{Type: "Replace", StatusCode: 200, UUID: replaceCommandUUID},
	}
	err := insertWindowsMDMCommandForEnrollments(t, ds, cmd, enrolledDevice1, enrolledDevice2, enrolledDevice3)
	require.NoError(t, err)

	// has_pending_commands is a denormalized flag: queuing a non-poll command marks it; MDMWindowsSaveResponse soft-dequeues
	// the acked rows (stamps acked_at); and MDMWindowsRefreshHasPendingCommands - called by the service once per session,
	// when the pending fetch comes back empty - recomputes it to false. hasPending reads the flag through the same getter
	// the orbit-config check-in uses.
	hasPending := func(d *fleet.MDMWindowsEnrolledDevice) bool {
		st, err := ds.GetMDMWindowsHostConfigState(context.Background(), d.HostUUID)
		require.NoError(t, err)
		return st.HasPendingCommands
	}
	require.True(t, hasPending(enrolledDevice1), "queuing a non-poll command should mark the enrollment as having pending commands")

	// We only found a batch update method, so we are using a single statement here to insert host profile, for simplicity.
	ExecAdhocSQL(t, ds, func(t sqlx.ExtContext) error {
		_, err := t.ExecContext(context.Background(), `
INSERT INTO host_mdm_windows_profiles (host_uuid, status, operation_type, command_uuid, profile_name, profile_uuid)
VALUES (?, 'pending', 'install', ?, 'disable-onedrive', ?)`, enrolledDevice1.HostUUID, atomicCommandUUID, uuid.NewString())
		return err
	})

	enrichedSyncML := createResponseAsEnrichedSyncML(t, enrolledDevice1, cmdEntries)

	// Do test
	_, err = ds.MDMWindowsSaveResponse(context.Background(), enrolledDevice1, enrichedSyncML, []string{})
	require.NoError(t, err)

	// SaveResponse soft-dequeues the acked rows (acked_at stamped), so the pending fetch is empty
	pendingCmds, err := ds.MDMWindowsGetPendingCommands(context.Background(), enrolledDevice1.ID)
	require.NoError(t, err)
	require.Empty(t, pendingCmds, "acked commands must be soft-dequeued from the pending fetch")
	require.True(t, hasPending(enrolledDevice1), "MDMWindowsSaveResponse must not recompute the flag mid-session")

	// The service calls the refresh when the pending fetch comes back empty (session drained); the flag flips to false.
	require.NoError(t, ds.MDMWindowsRefreshHasPendingCommands(context.Background(), enrolledDevice1.ID))
	require.False(t, hasPending(enrolledDevice1), "refresh must recompute has_pending_commands to false after the ack")

	// Verify results
	results, err := ds.GetMDMWindowsCommandResults(context.Background(), cmd.CommandUUID, "")
	require.NoError(t, err)
	// Only the first device replied, the other two are still pending.
	require.Len(t, results, 3)
	resultsByHost := make(map[string]fleet.MDMCommandResult, len(results))
	for _, res := range results {
		resultsByHost[res.HostUUID] = *res
	}
	require.Len(t, resultsByHost, 3)
	assert.Equal(t, cmd.CommandUUID, resultsByHost[enrolledDevice1.HostUUID].CommandUUID)
	assert.Equal(t, "200", resultsByHost[enrolledDevice1.HostUUID].Status)
	assert.Equal(t, enrichedSyncML.Raw, resultsByHost[enrolledDevice1.HostUUID].Result)
	assert.Equal(t, "101", resultsByHost[enrolledDevice2.HostUUID].Status)
	assert.Equal(t, "101", resultsByHost[enrolledDevice3.HostUUID].Status)

	// And the row on disk must actually be gzip-compressed, not the raw envelope.
	var storedResp []byte
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(context.Background(), q, &storedResp,
			`SELECT raw_response_gz FROM windows_mdm_responses WHERE enrollment_id = ?`, enrolledDevice1.ID)
	})
	assert.NotContains(t, string(storedResp), "<SyncML", "stored raw_response_gz must not contain the plaintext envelope")
	gr, err := gzip.NewReader(bytes.NewReader(storedResp))
	require.NoError(t, err, "stored raw_response_gz must be valid gzip")
	roundTripped, err := io.ReadAll(gr)
	require.NoError(t, err)
	require.NoError(t, gr.Close())
	assert.Equal(t, enrichedSyncML.Raw, roundTripped, "stored raw_response_gz must gunzip back to the original envelope")

	var count int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(context.Background(), q, &count, "SELECT COUNT(*) FROM windows_mdm_command_queue WHERE command_uuid = ?",
			atomicCommandUUID)
	})
	assert.Equal(t, 3, count, "Queue rows are no longer deleted on ACK; all three devices should still be in the queue")

	// The check-in path (updateMDMWindowsHostProfileStatusFromResponseDB) must maintain the per-host profile status rollup in the
	// same transaction. After processing the response, the rollup row must already exist and equal what a full reconcile would
	// compute (reconcile is a no-op), proving the hot check-in path keeps host_mdm_windows_profiles_status current without a
	// reconcile.
	rollupAfterCheckin := readWindowsProfilesStatusRollup(t, ds)[enrolledDevice1.HostUUID]
	require.NotEmpty(t, rollupAfterCheckin, "check-in must materialize the host's profile status rollup")
	require.NoError(t, ds.ReconcileWindowsProfilesStatus(context.Background()))
	rollupAfterReconcile := readWindowsProfilesStatusRollup(t, ds)[enrolledDevice1.HostUUID]
	require.Equal(t, rollupAfterCheckin, rollupAfterReconcile, "check-in path must keep the rollup in sync without a reconcile")

	// Finish setting up the second device for testing
	ExecAdhocSQL(t, ds, func(t sqlx.ExtContext) error {
		_, err := t.ExecContext(context.Background(), `
INSERT INTO host_mdm_windows_profiles (host_uuid, status, operation_type, command_uuid, profile_name, profile_uuid)
VALUES (?, 'pending', 'install', ?, 'disable-onedrive', ?)`, enrolledDevice2.HostUUID, atomicCommandUUID, uuid.NewString())
		return err
	})
	enrichedSyncML2 := createResponseAsEnrichedSyncML(t, enrolledDevice2, cmdEntries)

	// Do test on the second device
	_, err = ds.MDMWindowsSaveResponse(context.Background(), enrolledDevice2, enrichedSyncML2, []string{})
	require.NoError(t, err)

	// Verify results for the second device
	results, err = ds.GetMDMWindowsCommandResults(context.Background(), cmd.CommandUUID, "")
	require.NoError(t, err)
	require.Len(t, results, 3) // two replied, the third is still pending
	pendingCount := 0
	for _, res := range results {
		if res.Status == "101" {
			pendingCount++
		}
	}
	require.Equal(t, 1, pendingCount)

	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(context.Background(), q, &count, "SELECT COUNT(*) FROM windows_mdm_command_queue WHERE command_uuid = ?",
			atomicCommandUUID)
	})
	assert.Equal(t, 3, count, "Queue rows are no longer deleted on ACK; all three devices should still be in the queue")

	// Third device, which in our test case failed and will have it's command resent
	ExecAdhocSQL(t, ds, func(t sqlx.ExtContext) error {
		_, err := t.ExecContext(context.Background(), `
INSERT INTO host_mdm_windows_profiles (host_uuid, status, operation_type, command_uuid, profile_name, profile_uuid)
VALUES (?, 'pending', 'install', ?, 'disable-onedrive', ?)`, enrolledDevice3.HostUUID, atomicCommandUUID, uuid.NewString())
		return err
	})
	enrichedSyncML3 := createResponseAsEnrichedSyncML(t, enrolledDevice3, cmdEntries)

	// Do test on the third device
	_, err = ds.MDMWindowsSaveResponse(context.Background(), enrolledDevice3, enrichedSyncML3, []string{atomicCommandUUID})
	require.NoError(t, err)

	// Verify results does not exist for the third device
	results, err = ds.GetMDMWindowsCommandResults(context.Background(), cmd.CommandUUID, "")
	require.NoError(t, err)
	require.Len(t, results, 3) // still two replies plus the third host, which is pending
	for _, res := range results {
		if res.HostUUID == enrolledDevice3.HostUUID {
			assert.Equal(t, "101", res.Status, "Host 3 should not have a result recorded")
			assert.Empty(t, res.Result)
		}
	}

	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(context.Background(), q, &count, "SELECT COUNT(*) FROM windows_mdm_command_queue WHERE command_uuid = ?",
			atomicCommandUUID)
	})
	// Queue rows persist after ACK; device 3's command was excluded from processing (being resent),
	// so all three queue rows remain.
	assert.Equal(t, 3, count, "Queue rows are no longer deleted on ACK; all three devices should still be in the queue")

	t.Run("non-atomic command saves and verifies correctly", func(t *testing.T) {
		replaceCommandUUID := uuid.NewString()
		cmd := &fleet.MDMWindowsCommand{
			CommandUUID: replaceCommandUUID,
			RawCommand: fmt.Appendf([]byte{}, `

	<Replace>
		<!-- CmdID generated by Fleet -->
		<CmdID>%s</CmdID>
		<Item>
			<Target>
				<LocURI>./Device/Vendor/MSFT/Policy/Config/System/DisableOneDriveFileSync</LocURI>
			</Target>
			<Meta>
				<Format
					xmlns="syncml:metinf">int
				</Format>
			</Meta>
			<Data>1</Data>
		</Item>
	</Replace>
`, replaceCommandUUID),
			TargetLocURI: "",
		}
		cmdEntries := []enrichResponseEntry{
			{Type: "Replace", StatusCode: 200, UUID: replaceCommandUUID},
		}
		err := insertWindowsMDMCommandForEnrollments(t, ds, cmd, enrolledDevice1)
		require.NoError(t, err)

		// We only found a batch update method, so we are using a single statement here to insert host profile, for simplicity.
		ExecAdhocSQL(t, ds, func(t sqlx.ExtContext) error {
			_, err := t.ExecContext(context.Background(), `
INSERT INTO host_mdm_windows_profiles (host_uuid, status, operation_type, command_uuid, profile_name, profile_uuid)
VALUES (?, 'pending', 'install', ?, 'disable-onedrive', ?)`, enrolledDevice1.HostUUID, replaceCommandUUID, uuid.NewString())
			return err
		})

		enrichedSyncML := createResponseAsEnrichedSyncML(t, enrolledDevice1, cmdEntries)
		// Do test
		_, err = ds.MDMWindowsSaveResponse(t.Context(), enrolledDevice1, enrichedSyncML, []string{})
		require.NoError(t, err)

		// Verify results
		results, err := ds.GetMDMWindowsCommandResults(t.Context(), cmd.CommandUUID, "")
		require.NoError(t, err)
		require.Len(t, results, 1)
		assert.Equal(t, enrolledDevice1.HostUUID, results[0].HostUUID)
		assert.Equal(t, cmd.CommandUUID, results[0].CommandUUID)
		assert.Equal(t, "200", results[0].Status)
	})

	t.Run("combined atomic and non-atomic profiles", func(t *testing.T) {
		getAtomicAndReplaceCommands := func() (string, string, *fleet.MDMWindowsCommand, *fleet.MDMWindowsCommand) {
			atomicCommandUUID := uuid.NewString()
			replaceCommandUUID := uuid.NewString()
			atomicCmd := &fleet.MDMWindowsCommand{
				CommandUUID: atomicCommandUUID,
				RawCommand: fmt.Appendf([]byte{}, `
	<Atomic>
		<!-- CmdID generated by Fleet -->
		<CmdID>%s</CmdID>
		<Replace>
			<!-- CmdID generated by Fleet -->
			<CmdID>%s</CmdID>
			<Item>
				<Target>
					<LocURI>./Device/Vendor/MSFT/Policy/Config/System/DisableOneDriveFileSync</LocURI>
				</Target>
				<Meta>
					<Format
						xmlns="syncml:metinf">int
					</Format>
				</Meta>
				<Data>1</Data>
			</Item>
		</Replace>
	</Atomic>
`, atomicCommandUUID, uuid.NewString()),
				TargetLocURI: "",
			}
			replaceCommand := &fleet.MDMWindowsCommand{
				CommandUUID: replaceCommandUUID,
				RawCommand: fmt.Appendf([]byte{}, `
	<Replace>
		<!-- CmdID generated by Fleet -->
		<CmdID>%s</CmdID>
		<Item>
			<Target>
				<LocURI>./Device/Vendor/MSFT/Policy/Config/System/DisableOneDriveFileSync</LocURI>
			</Target>
			<Meta>
				<Format
					xmlns="syncml:metinf">int
				</Format>
			</Meta>
			<Data>1</Data>
		</Item>
	</Replace>
`, replaceCommandUUID),
				TargetLocURI: "",
			}
			return atomicCommandUUID, replaceCommandUUID, atomicCmd, replaceCommand
		}

		t.Run("saves correctly", func(t *testing.T) {
			atomicCommandUUID, replaceCommandUUID, atomicCmd, replaceCmd := getAtomicAndReplaceCommands()
			cmdEntries := []enrichResponseEntry{
				{Type: "Atomic", StatusCode: 200, UUID: atomicCommandUUID},
				{Type: "Replace", StatusCode: 200, UUID: replaceCommandUUID},
			}
			err := insertWindowsMDMCommandForEnrollments(t, ds, atomicCmd, enrolledDevice1)
			require.NoError(t, err)
			err = insertWindowsMDMCommandForEnrollments(t, ds, replaceCmd, enrolledDevice1)
			require.NoError(t, err)

			// We only found a batch update method, so we are using a single statement here to insert host profile, for simplicity.
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(context.Background(), `
INSERT INTO host_mdm_windows_profiles (host_uuid, status, operation_type, command_uuid, profile_name, profile_uuid)
VALUES (?, 'pending', 'install', ?, 'disable-onedrive-atomic-success', ?)`, enrolledDevice1.HostUUID, atomicCommandUUID, uuid.NewString())
				require.NoError(t, err)
				_, err = q.ExecContext(context.Background(), `
INSERT INTO host_mdm_windows_profiles (host_uuid, status, operation_type, command_uuid, profile_name, profile_uuid)
VALUES (?, 'pending', 'install', ?, 'disable-onedrive-replace-success', ?)`, enrolledDevice1.HostUUID, replaceCommandUUID, uuid.NewString())
				return err
			})

			enrichedSyncML := createResponseAsEnrichedSyncML(t, enrolledDevice1, cmdEntries)
			// Do test
			_, err = ds.MDMWindowsSaveResponse(t.Context(), enrolledDevice1, enrichedSyncML, []string{})
			require.NoError(t, err)

			// Verify results
			results, err := ds.GetMDMWindowsCommandResults(t.Context(), atomicCmd.CommandUUID, "")
			require.NoError(t, err)
			require.Len(t, results, 1)
			assert.Equal(t, enrolledDevice1.HostUUID, results[0].HostUUID)
			assert.Equal(t, atomicCmd.CommandUUID, results[0].CommandUUID)
			assert.Equal(t, "200", results[0].Status)

			results, err = ds.GetMDMWindowsCommandResults(t.Context(), replaceCmd.CommandUUID, "")
			require.NoError(t, err)
			require.Len(t, results, 1)
			assert.Equal(t, enrolledDevice1.HostUUID, results[0].HostUUID)
			assert.Equal(t, replaceCmd.CommandUUID, results[0].CommandUUID)
			assert.Equal(t, "200", results[0].Status)

			// Query the profile status for the host profiles where the atomic and replace commands were assigned
			var atomicProfileStatus, replaceProfileStatus string
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				return sqlx.GetContext(t.Context(), q, &atomicProfileStatus, `
SELECT status FROM host_mdm_windows_profiles
WHERE host_uuid = ? AND command_uuid = ?`, enrolledDevice1.HostUUID, atomicCmd.CommandUUID)
			})
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				return sqlx.GetContext(t.Context(), q, &replaceProfileStatus, `
SELECT status FROM host_mdm_windows_profiles
WHERE host_uuid = ? AND command_uuid = ?`, enrolledDevice1.HostUUID, replaceCmd.CommandUUID)
			})
			assert.Equal(t, "verified", atomicProfileStatus)
			assert.Equal(t, "verified", replaceProfileStatus)
		})

		t.Run("fails only for the failed profile", func(t *testing.T) {
			atomicCommandUUID, replaceCommandUUID, atomicCmd, replaceCmd := getAtomicAndReplaceCommands()
			cmdEntries := []enrichResponseEntry{
				{Type: "Atomic", StatusCode: 200, UUID: atomicCommandUUID},
				{Type: "Replace", StatusCode: 405, UUID: replaceCommandUUID},
			}
			err := insertWindowsMDMCommandForEnrollments(t, ds, atomicCmd, enrolledDevice1)
			require.NoError(t, err)
			err = insertWindowsMDMCommandForEnrollments(t, ds, replaceCmd, enrolledDevice1)
			require.NoError(t, err)

			// We only found a batch update method, so we are using a single statement here to insert host profile, for simplicity.
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(context.Background(), `
INSERT INTO host_mdm_windows_profiles (host_uuid, status, operation_type, command_uuid, profile_name, profile_uuid)
VALUES (?, 'pending', 'install', ?, 'disable-onedrive-atomic-failure', ?)`, enrolledDevice1.HostUUID, atomicCommandUUID, uuid.NewString())
				require.NoError(t, err)
				_, err = q.ExecContext(context.Background(), `
INSERT INTO host_mdm_windows_profiles (host_uuid, status, operation_type, command_uuid, profile_name, profile_uuid)
VALUES (?, 'pending', 'install', ?, 'disable-onedrive-replace-failure', ?)`, enrolledDevice1.HostUUID, replaceCommandUUID, uuid.NewString())
				return err
			})

			enrichedSyncML := createResponseAsEnrichedSyncML(t, enrolledDevice1, cmdEntries)
			// Do test
			_, err = ds.MDMWindowsSaveResponse(t.Context(), enrolledDevice1, enrichedSyncML, []string{})
			require.NoError(t, err)

			// Verify results
			results, err := ds.GetMDMWindowsCommandResults(t.Context(), atomicCmd.CommandUUID, "")
			require.NoError(t, err)
			require.Len(t, results, 1)
			assert.Equal(t, enrolledDevice1.HostUUID, results[0].HostUUID)
			assert.Equal(t, atomicCmd.CommandUUID, results[0].CommandUUID)
			assert.Equal(t, "200", results[0].Status)

			results, err = ds.GetMDMWindowsCommandResults(t.Context(), replaceCmd.CommandUUID, "")
			require.NoError(t, err)
			require.Len(t, results, 1)
			assert.Equal(t, enrolledDevice1.HostUUID, results[0].HostUUID)
			assert.Equal(t, replaceCmd.CommandUUID, results[0].CommandUUID)
			assert.Equal(t, "405", results[0].Status)

			// Query the profile status for the host profiles where the atomic and replace commands were assigned
			var atomicProfileStatus, replaceProfileStatus *string
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				return sqlx.GetContext(t.Context(), q, &atomicProfileStatus, `
SELECT status FROM host_mdm_windows_profiles
WHERE host_uuid = ? AND command_uuid = ?`, enrolledDevice1.HostUUID, atomicCmd.CommandUUID)
			})
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				return sqlx.GetContext(t.Context(), q, &replaceProfileStatus, `
SELECT status FROM host_mdm_windows_profiles
WHERE host_uuid = ? AND command_uuid = ?`, enrolledDevice1.HostUUID, replaceCmd.CommandUUID)
			})
			assert.Equal(t, "verified", *atomicProfileStatus)
			assert.Nil(t, replaceProfileStatus) // We want nil here, as the retry kicks in on failures
		})
	})

	t.Run("remove status outcomes", func(t *testing.T) {
		// Both verified and failed removes are terminal (best-effort removal)
		// and should be deleted from host_mdm_windows_profiles.
		cases := []struct {
			name       string
			statusCode int
		}{
			{"verified remove deletes row", 200},
			{"failed remove deletes row", 418}, // not in the "treated as success" list, maps to Failed
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				deleteCommandUUID := uuid.NewString()
				cmd := &fleet.MDMWindowsCommand{
					CommandUUID: deleteCommandUUID,
					RawCommand: fmt.Appendf([]byte{}, `
	<Delete>
		<CmdID>%s</CmdID>
		<Item>
			<Target>
				<LocURI>./Device/Vendor/MSFT/Policy/Config/System/DisableOneDriveFileSync</LocURI>
			</Target>
		</Item>
	</Delete>
`, deleteCommandUUID),
				}
				err := insertWindowsMDMCommandForEnrollments(t, ds, cmd, enrolledDevice1)
				require.NoError(t, err)

				profileUUID := uuid.NewString()
				ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
					_, err := q.ExecContext(t.Context(), `
INSERT INTO host_mdm_windows_profiles (host_uuid, status, operation_type, command_uuid, profile_name, profile_uuid)
VALUES (?, 'verifying', 'remove', ?, 'disable-onedrive', ?)`, enrolledDevice1.HostUUID, deleteCommandUUID, profileUUID)
					return err
				})

				enrichedSyncML := createResponseAsEnrichedSyncML(t, enrolledDevice1, []enrichResponseEntry{
					{Type: "Delete", StatusCode: tc.statusCode, UUID: deleteCommandUUID},
				})
				_, err = ds.MDMWindowsSaveResponse(t.Context(), enrolledDevice1, enrichedSyncML, []string{})
				require.NoError(t, err)

				var count int
				ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
					return sqlx.GetContext(t.Context(), q, &count, `
SELECT COUNT(*) FROM host_mdm_windows_profiles
WHERE host_uuid = ? AND command_uuid = ?`, enrolledDevice1.HostUUID, deleteCommandUUID)
				})
				assert.Equal(t, 0, count, "terminal remove row should be deleted")
			})
		}

		t.Run("terminal remove of the last profile row drops the rollup row", func(t *testing.T) {
			// The check-in path skips the rollup orphan-delete only when it deleted no profile rows. When a terminal remove deletes the
			// host's LAST profile row, the orphan-delete must run in the same call and remove the host's rollup row, with no reconcile.
			dev := createEnrolledDevice(t, ds)
			deleteCommandUUID := uuid.NewString()
			cmd := &fleet.MDMWindowsCommand{
				CommandUUID: deleteCommandUUID,
				RawCommand: fmt.Appendf([]byte{}, `
	<Delete>
		<CmdID>%s</CmdID>
		<Item>
			<Target>
				<LocURI>./Device/Vendor/MSFT/Policy/Config/System/DisableOneDriveFileSync</LocURI>
			</Target>
		</Item>
	</Delete>
`, deleteCommandUUID),
			}
			err := insertWindowsMDMCommandForEnrollments(t, ds, cmd, dev)
			require.NoError(t, err)

			// The host's ONLY profile row is the in-flight remove. Removes are created as pending and stay pending until the terminal
			// response deletes the row. The raw insert bypasses the write paths that maintain the rollup, so seed the rollup row it would
			// have (a pending remove resolves to the pending bucket).
			profileUUID := uuid.NewString()
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(t.Context(), `
INSERT INTO host_mdm_windows_profiles (host_uuid, status, operation_type, command_uuid, profile_name, profile_uuid)
VALUES (?, 'pending', 'remove', ?, 'disable-onedrive', ?)`, dev.HostUUID, deleteCommandUUID, profileUUID)
				return err
			})
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(t.Context(),
					`INSERT INTO host_mdm_windows_profiles_status (host_uuid, status) VALUES (?, 'pending')`, dev.HostUUID)
				return err
			})

			enrichedSyncML := createResponseAsEnrichedSyncML(t, dev, []enrichResponseEntry{
				{Type: "Delete", StatusCode: 200, UUID: deleteCommandUUID},
			})
			_, err = ds.MDMWindowsSaveResponse(t.Context(), dev, enrichedSyncML, []string{})
			require.NoError(t, err)

			var count int
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				return sqlx.GetContext(t.Context(), q, &count, `
SELECT COUNT(*) FROM host_mdm_windows_profiles WHERE host_uuid = ?`, dev.HostUUID)
			})
			require.Equal(t, 0, count, "the host's last profile row should be deleted")
			_, ok := readWindowsProfilesStatusRollup(t, ds)[dev.HostUUID]
			require.False(t, ok, "orphan-delete must remove the rollup row in the check-in call, without a reconcile")
		})
	})

	t.Run("mixed install and remove in same batch", func(t *testing.T) {
		// Install profile (Replace command, status 200) + Remove profile (Delete command, status 200).
		replaceCommandUUID := uuid.NewString()
		replaceCmd := &fleet.MDMWindowsCommand{
			CommandUUID: replaceCommandUUID,
			RawCommand: fmt.Appendf([]byte{}, `
	<Replace>
		<CmdID>%s</CmdID>
		<Item>
			<Target>
				<LocURI>./Device/Vendor/MSFT/Policy/Config/System/DisableOneDriveFileSync</LocURI>
			</Target>
			<Meta><Format xmlns="syncml:metinf">int</Format></Meta>
			<Data>1</Data>
		</Item>
	</Replace>
`, replaceCommandUUID),
			TargetLocURI: "",
		}
		deleteCommandUUID := uuid.NewString()
		deleteCmd := &fleet.MDMWindowsCommand{
			CommandUUID: deleteCommandUUID,
			RawCommand: fmt.Appendf([]byte{}, `
	<Delete>
		<CmdID>%s</CmdID>
		<Item>
			<Target>
				<LocURI>./Device/Vendor/MSFT/Policy/Config/System/SomeOtherSetting</LocURI>
			</Target>
		</Item>
	</Delete>
`, deleteCommandUUID),
			TargetLocURI: "",
		}

		err := insertWindowsMDMCommandForEnrollments(t, ds, replaceCmd, enrolledDevice1)
		require.NoError(t, err)
		err = insertWindowsMDMCommandForEnrollments(t, ds, deleteCmd, enrolledDevice1)
		require.NoError(t, err)

		installProfileUUID := uuid.NewString()
		removeProfileUUID := uuid.NewString()
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(t.Context(), `
INSERT INTO host_mdm_windows_profiles (host_uuid, status, operation_type, command_uuid, profile_name, profile_uuid)
VALUES (?, 'pending', 'install', ?, 'install-profile', ?)`, enrolledDevice1.HostUUID, replaceCommandUUID, installProfileUUID)
			require.NoError(t, err)
			_, err = q.ExecContext(t.Context(), `
INSERT INTO host_mdm_windows_profiles (host_uuid, status, operation_type, command_uuid, profile_name, profile_uuid)
VALUES (?, 'verifying', 'remove', ?, 'remove-profile', ?)`, enrolledDevice1.HostUUID, deleteCommandUUID, removeProfileUUID)
			return err
		})

		cmdEntries := []enrichResponseEntry{
			{Type: "Replace", StatusCode: 200, UUID: replaceCommandUUID},
			{Type: "Delete", StatusCode: 200, UUID: deleteCommandUUID},
		}
		enrichedSyncML := createResponseAsEnrichedSyncML(t, enrolledDevice1, cmdEntries)
		_, err = ds.MDMWindowsSaveResponse(t.Context(), enrolledDevice1, enrichedSyncML, []string{})
		require.NoError(t, err)

		// Install profile should be upserted with verified status.
		var installStatus string
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(t.Context(), q, &installStatus, `
SELECT status FROM host_mdm_windows_profiles
WHERE host_uuid = ? AND command_uuid = ?`, enrolledDevice1.HostUUID, replaceCommandUUID)
		})
		assert.Equal(t, "verified", installStatus, "install profile should be verified")

		// Remove profile should be deleted.
		var removeCount int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(t.Context(), q, &removeCount, `
SELECT COUNT(*) FROM host_mdm_windows_profiles
WHERE host_uuid = ? AND command_uuid = ?`, enrolledDevice1.HostUUID, deleteCommandUUID)
		})
		assert.Equal(t, 0, removeCount, "verified remove row should be deleted")
	})

	t.Run("remove then reinstall same profile", func(t *testing.T) {
		// Validates that deleting a verified-remove row by command_uuid does not
		// interfere with a fresh install of the same (host_uuid, profile_uuid) pair.
		profileUUID := uuid.NewString()

		// Step 1: create a remove row and ACK it as verified → row deleted.
		removeCommandUUID := uuid.NewString()
		removeCmd := &fleet.MDMWindowsCommand{
			CommandUUID: removeCommandUUID,
			RawCommand: fmt.Appendf([]byte{}, `
	<Delete>
		<CmdID>%s</CmdID>
		<Item>
			<Target>
				<LocURI>./Device/Vendor/MSFT/Policy/Config/System/ReinstallTest</LocURI>
			</Target>
		</Item>
	</Delete>
`, removeCommandUUID),
		}
		err := insertWindowsMDMCommandForEnrollments(t, ds, removeCmd, enrolledDevice1)
		require.NoError(t, err)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(t.Context(), `
INSERT INTO host_mdm_windows_profiles (host_uuid, status, operation_type, command_uuid, profile_name, profile_uuid)
VALUES (?, 'verifying', 'remove', ?, 'reinstall-test', ?)`, enrolledDevice1.HostUUID, removeCommandUUID, profileUUID)
			return err
		})
		enrichedSyncML := createResponseAsEnrichedSyncML(t, enrolledDevice1, []enrichResponseEntry{
			{Type: "Delete", StatusCode: 200, UUID: removeCommandUUID},
		})
		_, err = ds.MDMWindowsSaveResponse(t.Context(), enrolledDevice1, enrichedSyncML, []string{})
		require.NoError(t, err)

		var count int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(t.Context(), q, &count, `
SELECT COUNT(*) FROM host_mdm_windows_profiles
WHERE host_uuid = ? AND profile_uuid = ?`, enrolledDevice1.HostUUID, profileUUID)
		})
		require.Equal(t, 0, count, "remove row should be deleted after verified ACK")

		// Step 2: fresh install of the same profile with a new command UUID.
		installCommandUUID := uuid.NewString()
		installCmd := &fleet.MDMWindowsCommand{
			CommandUUID: installCommandUUID,
			RawCommand: fmt.Appendf([]byte{}, `
	<Replace>
		<CmdID>%s</CmdID>
		<Item>
			<Target>
				<LocURI>./Device/Vendor/MSFT/Policy/Config/System/ReinstallTest</LocURI>
			</Target>
			<Meta><Format xmlns="syncml:metinf">int</Format></Meta>
			<Data>1</Data>
		</Item>
	</Replace>
`, installCommandUUID),
		}
		err = insertWindowsMDMCommandForEnrollments(t, ds, installCmd, enrolledDevice1)
		require.NoError(t, err)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(t.Context(), `
INSERT INTO host_mdm_windows_profiles (host_uuid, status, operation_type, command_uuid, profile_name, profile_uuid)
VALUES (?, 'pending', 'install', ?, 'reinstall-test', ?)`, enrolledDevice1.HostUUID, installCommandUUID, profileUUID)
			return err
		})
		enrichedSyncML = createResponseAsEnrichedSyncML(t, enrolledDevice1, []enrichResponseEntry{
			{Type: "Replace", StatusCode: 200, UUID: installCommandUUID},
		})
		_, err = ds.MDMWindowsSaveResponse(t.Context(), enrolledDevice1, enrichedSyncML, []string{})
		require.NoError(t, err)

		// The reinstalled profile should land as verified.
		var status string
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(t.Context(), q, &status, `
SELECT status FROM host_mdm_windows_profiles
WHERE host_uuid = ? AND profile_uuid = ?`, enrolledDevice1.HostUUID, profileUUID)
		})
		assert.Equal(t, "verified", status, "reinstalled profile should be verified")
	})

	t.Run("wipe failure returns WipeFailed result", func(t *testing.T) {
		ctx := t.Context()

		// Create a real host and enroll it in Windows MDM.
		host, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:        "test-wipe-host",
			OsqueryHostID:   ptr.String("osquery-wipe-" + uuid.NewString()),
			NodeKey:         ptr.String("nodekey-wipe-" + uuid.NewString()),
			UUID:            uuid.NewString(),
			Platform:        "windows",
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
		})
		require.NoError(t, err)
		deviceID := windowsEnroll(t, ds, host)
		enrolled, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, deviceID)
		require.NoError(t, err)

		t.Run("status 500 signals wipe failure", func(t *testing.T) {
			wipeCmdUUID := uuid.NewString()
			err := ds.WipeHostViaWindowsMDM(ctx, host, &fleet.MDMWindowsCommand{
				CommandUUID:  wipeCmdUUID,
				RawCommand:   []byte(`<Exec></Exec>`),
				TargetLocURI: "./Device/Vendor/MSFT/RemoteWipe/doWipeProtected",
			})
			require.NoError(t, err)

			result, err := ds.MDMWindowsSaveResponse(ctx, enrolled, buildWipeResponse(t, enrolled, wipeCmdUUID, "500"), []string{})
			require.NoError(t, err)
			require.NotNil(t, result)
			require.NotNil(t, result.WipeFailed)
			assert.Equal(t, host.UUID, result.WipeFailed.HostUUID)
		})

		t.Run("duplicate response does not signal wipe failure again", func(t *testing.T) {
			wipeCmdUUID := uuid.NewString()
			err := ds.WipeHostViaWindowsMDM(ctx, host, &fleet.MDMWindowsCommand{
				CommandUUID:  wipeCmdUUID,
				RawCommand:   []byte(`<Exec></Exec>`),
				TargetLocURI: "./Device/Vendor/MSFT/RemoteWipe/doWipeProtected",
			})
			require.NoError(t, err)

			// First response — failure, clears wipe_ref.
			resp := buildWipeResponse(t, enrolled, wipeCmdUUID, "500")
			result, err := ds.MDMWindowsSaveResponse(ctx, enrolled, resp, []string{})
			require.NoError(t, err)
			require.NotNil(t, result)
			require.NotNil(t, result.WipeFailed)

			// Queue row persists after ACK (no longer deleted), so no
			// re-insert is needed. Do NOT restore wipe_ref — it was
			// cleared by the first failure.

			// Second response — wipe_ref is already NULL, so 0 rows affected.
			resp2 := buildWipeResponse(t, enrolled, wipeCmdUUID, "500")
			result, err = ds.MDMWindowsSaveResponse(ctx, enrolled, resp2, []string{})
			require.NoError(t, err)
			if result != nil {
				assert.Nil(t, result.WipeFailed)
			}
		})

		t.Run("status 200 does not signal wipe failure", func(t *testing.T) {
			wipeCmdUUID := uuid.NewString()
			err := ds.WipeHostViaWindowsMDM(ctx, host, &fleet.MDMWindowsCommand{
				CommandUUID:  wipeCmdUUID,
				RawCommand:   []byte(`<Exec></Exec>`),
				TargetLocURI: "./Device/Vendor/MSFT/RemoteWipe/doWipeProtected",
			})
			require.NoError(t, err)

			result, err := ds.MDMWindowsSaveResponse(ctx, enrolled, buildWipeResponse(t, enrolled, wipeCmdUUID, "200"), []string{})
			require.NoError(t, err)
			if result != nil {
				assert.Nil(t, result.WipeFailed)
			}
		})

		t.Run("empty status does not signal wipe failure", func(t *testing.T) {
			wipeCmdUUID := uuid.NewString()
			err := ds.WipeHostViaWindowsMDM(ctx, host, &fleet.MDMWindowsCommand{
				CommandUUID:  wipeCmdUUID,
				RawCommand:   []byte(`<Exec></Exec>`),
				TargetLocURI: "./Device/Vendor/MSFT/RemoteWipe/doWipeProtected",
			})
			require.NoError(t, err)

			// Pass empty status — the command UUID is in CmdRefUUIDs but has
			// no entry in CmdRefUUIDToStatus, so statusCode stays "".
			result, err := ds.MDMWindowsSaveResponse(ctx, enrolled, buildWipeResponse(t, enrolled, wipeCmdUUID, ""), []string{})
			require.NoError(t, err)
			if result != nil {
				assert.Nil(t, result.WipeFailed)
			}
		})
	})
}

// buildWipeResponse constructs an EnrichedSyncML that contains a status entry for the given wipe command UUID. It sets Cmd
// to nil so that the profile-payload builder is not triggered (wipe commands are not profiles).
func buildWipeResponse(t *testing.T, enrolled *fleet.MDMWindowsEnrolledDevice, cmdUUID string, statusCode string) fleet.EnrichedSyncML {
	t.Helper()

	// Start from a minimal valid response (the helper gives us the SyncHdr ack).
	resp := createResponseAsEnrichedSyncML(t, enrolled, []enrichResponseEntry{})
	// Add the wipe command UUID with the desired status but without Cmd
	// so BuildMDMWindowsProfilePayloadFromMDMResponse is not invoked.
	resp.CmdRefUUIDs = append(resp.CmdRefUUIDs, cmdUUID)
	if statusCode != "" {
		resp.CmdRefUUIDToStatus[cmdUUID] = fleet.SyncMLCmd{
			Data: &statusCode,
			// Cmd intentionally nil: wipe is not a profile command.
		}
	}
	return resp
}

func testMDMWindowsReset(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	resetLocURI := fleet.WindowsRemoteWipeLocURI(fleet.WindowsRemoteWipePersistProvisionedData)
	wipeLocURI := fleet.WindowsRemoteWipeLocURI(fleet.WindowsRemoteWipeProtected)

	newEnrolledHost := func(t *testing.T) (*fleet.Host, *fleet.MDMWindowsEnrolledDevice) {
		host, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:        "reset-" + uuid.NewString(),
			OsqueryHostID:   new(uuid.NewString()),
			NodeKey:         new(uuid.NewString()),
			UUID:            uuid.NewString(),
			Platform:        "windows",
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
		})
		require.NoError(t, err)
		enrolled, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, windowsEnroll(t, ds, host))
		require.NoError(t, err)
		return host, enrolled
	}
	enqueue := func(t *testing.T, host *fleet.Host, locURI string) (string, error) {
		cmdUUID := uuid.NewString()
		return cmdUUID, ds.WipeHostViaWindowsMDM(ctx, host, &fleet.MDMWindowsCommand{
			CommandUUID: cmdUUID, RawCommand: []byte(`<Exec></Exec>`), TargetLocURI: locURI,
		})
	}
	ack := func(t *testing.T, enrolled *fleet.MDMWindowsEnrolledDevice, cmdUUID, statusCode string) *fleet.MDMWindowsSaveResponseResult {
		result, err := ds.MDMWindowsSaveResponse(ctx, enrolled, buildWipeResponse(t, enrolled, cmdUUID, statusCode), []string{})
		require.NoError(t, err)
		return result
	}
	// Moves the reset's acknowledgment past the restart window.
	ageAck := func(t *testing.T, cmdUUID string) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			aged := time.Now().Add(-fleet.WindowsResetRestartWindow - time.Minute)
			_, err := q.ExecContext(ctx, `UPDATE windows_mdm_command_results SET created_at = ?, updated_at = ? WHERE command_uuid = ?`,
				aged, aged, cmdUUID)
			return err
		})
	}
	// Checks both status loaders.
	requireStatus := func(t *testing.T, host *fleet.Host, device fleet.DeviceStatus, pending fleet.PendingDeviceAction) {
		t.Helper()
		single, err := ds.GetHostLockWipeStatus(ctx, host)
		require.NoError(t, err)
		batch, err := ds.GetHostsLockWipeStatusBatch(ctx, []*fleet.Host{host})
		require.NoError(t, err)
		for _, status := range []*fleet.HostLockWipeStatus{single, batch[host.ID]} {
			assert.Equal(t, device, status.DeviceStatus())
			assert.Equal(t, pending, status.PendingAction())
		}
	}
	remoteWipeInProgress := func(t *testing.T, enrolled *fleet.MDMWindowsEnrolledDevice, host *fleet.Host) bool {
		inProgress, err := ds.MDMWindowsRemoteWipeInProgress(ctx, enrolled.ID, host.ID)
		require.NoError(t, err)
		return inProgress
	}
	pendingRemoteWipes := func(t *testing.T, enrolled *fleet.MDMWindowsEnrolledDevice) []string {
		cmds, err := ds.MDMWindowsGetPendingCommands(ctx, enrolled.ID)
		require.NoError(t, err)
		var uuids []string
		for _, cmd := range cmds {
			if strings.Contains(cmd.TargetLocURI, "/RemoteWipe/") {
				uuids = append(uuids, cmd.CommandUUID)
			}
		}
		return uuids
	}

	t.Run("reset reports its own states", func(t *testing.T) {
		host, enrolled := newEnrolledHost(t)
		resetUUID, err := enqueue(t, host, resetLocURI)
		require.NoError(t, err)
		requireStatus(t, host, fleet.DeviceStatusUnlocked, fleet.PendingActionReset)

		result := ack(t, enrolled, resetUUID, "200")
		require.NotNil(t, result)
		require.NotNil(t, result.WipeSucceeded)
		assert.True(t, result.WipeSucceeded.Reset)
		requireStatus(t, host, fleet.DeviceStatusReset, fleet.PendingActionNone)
	})

	t.Run("failed reset clears the status", func(t *testing.T) {
		host, enrolled := newEnrolledHost(t)
		resetUUID, err := enqueue(t, host, resetLocURI)
		require.NoError(t, err)

		result := ack(t, enrolled, resetUUID, "500")
		require.NotNil(t, result)
		require.NotNil(t, result.WipeFailed)
		assert.True(t, result.WipeFailed.Reset)
		requireStatus(t, host, fleet.DeviceStatusUnlocked, fleet.PendingActionNone)

		// A later status for the failed reset doesn't take over the next one.
		_, err = enqueue(t, host, resetLocURI)
		require.NoError(t, err)
		ack(t, enrolled, resetUUID, "200")
		requireStatus(t, host, fleet.DeviceStatusUnlocked, fleet.PendingActionReset)

		// Nor does a first status for a reset that left the queue before the next one was requested.
		otherHost, otherEnrolled := newEnrolledHost(t)
		earlierUUID, err := enqueue(t, otherHost, resetLocURI)
		require.NoError(t, err)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `DELETE FROM windows_mdm_command_queue WHERE command_uuid = ?`, earlierUUID)
			return err
		})
		_, err = enqueue(t, otherHost, resetLocURI)
		require.NoError(t, err)
		ack(t, otherEnrolled, earlierUUID, "200")
		requireStatus(t, otherHost, fleet.DeviceStatusUnlocked, fleet.PendingActionReset)
	})

	t.Run("wipe replaces a pending reset", func(t *testing.T) {
		host, enrolled := newEnrolledHost(t)
		resetUUID, err := enqueue(t, host, resetLocURI)
		require.NoError(t, err)

		wipeUUID, err := enqueue(t, host, wipeLocURI)
		require.NoError(t, err)
		assert.Equal(t, []string{wipeUUID}, pendingRemoteWipes(t, enrolled))
		requireStatus(t, host, fleet.DeviceStatusUnlocked, fleet.PendingActionWipe)

		_, err = enqueue(t, host, wipeLocURI)
		require.ErrorContains(t, err, "Host has pending wipe request")
		assert.Equal(t, []string{wipeUUID}, pendingRemoteWipes(t, enrolled))
		assert.False(t, remoteWipeInProgress(t, enrolled, host))

		// The host picked the reset up before the wipe dropped it, and acknowledges it: the reset is tracked again, with the
		// wipe waiting behind it.
		result := ack(t, enrolled, resetUUID, "200")
		require.NotNil(t, result)
		require.NotNil(t, result.WipeSucceeded)
		assert.True(t, result.WipeSucceeded.Reset)
		requireStatus(t, host, fleet.DeviceStatusReset, fleet.PendingActionWipe)
		assert.True(t, remoteWipeInProgress(t, enrolled, host))
		ageAck(t, resetUUID)
		assert.True(t, remoteWipeInProgress(t, enrolled, host), "until the reset is found interrupted")
		failed, err := ds.MDMWindowsFailInterruptedReset(ctx, enrolled.ID, host.ID)
		require.NoError(t, err)
		assert.True(t, failed)
		requireStatus(t, host, fleet.DeviceStatusUnlocked, fleet.PendingActionWipe)
		assert.False(t, remoteWipeInProgress(t, enrolled, host))

		// A replaced reset that the host reports as failed leaves the wipe as it is.
		otherHost, otherEnrolled := newEnrolledHost(t)
		otherResetUUID, err := enqueue(t, otherHost, resetLocURI)
		require.NoError(t, err)
		_, err = enqueue(t, otherHost, wipeLocURI)
		require.NoError(t, err)
		ack(t, otherEnrolled, otherResetUUID, "500")
		requireStatus(t, otherHost, fleet.DeviceStatusUnlocked, fleet.PendingActionWipe)
	})

	t.Run("no reset or wipe while another RemoteWipe is pending", func(t *testing.T) {
		// Sent with POST /commands/run, so not tracked in host_mdm_actions. It takes the LocURI with or without "./".
		for _, otherLocURI := range []string{"./Vendor/MSFT/RemoteWipe/doWipe", "Vendor/MSFT/RemoteWipe/doWipe"} {
			host, enrolled := newEnrolledHost(t)
			require.NoError(t, ds.mdmWindowsInsertCommandForHostUUIDsDB(ctx, ds.writer(ctx), []string{host.UUID}, &fleet.MDMWindowsCommand{
				CommandUUID: uuid.NewString(), RawCommand: []byte(`<Exec></Exec>`), TargetLocURI: otherLocURI,
			}))
			for _, locURI := range []string{resetLocURI, wipeLocURI} {
				_, err := enqueue(t, host, locURI)
				require.ErrorContains(t, err, "Host has pending wipe request", otherLocURI)
			}
			assert.Len(t, pendingRemoteWipes(t, enrolled), 1)
		}
	})

	t.Run("wipe replaces a reset that is no longer queued", func(t *testing.T) {
		host, _ := newEnrolledHost(t)
		resetUUID, err := enqueue(t, host, resetLocURI)
		require.NoError(t, err)
		// As when the enrollment, and its queue, is deleted before the host picks up the reset.
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `DELETE FROM windows_mdm_command_queue WHERE command_uuid = ?`, resetUUID)
			return err
		})

		_, err = enqueue(t, host, wipeLocURI)
		require.NoError(t, err)
		requireStatus(t, host, fleet.DeviceStatusUnlocked, fleet.PendingActionWipe)
	})

	t.Run("wipe waits behind an acknowledged reset and goes out if the reset is interrupted", func(t *testing.T) {
		host, enrolled := newEnrolledHost(t)
		otherHost, otherEnrolled := newEnrolledHost(t)
		resetUUID, err := enqueue(t, host, resetLocURI)
		require.NoError(t, err)
		ack(t, enrolled, resetUUID, "200")
		assert.True(t, remoteWipeInProgress(t, enrolled, host))
		assert.False(t, remoteWipeInProgress(t, otherEnrolled, otherHost))

		wipeUUID, err := enqueue(t, host, wipeLocURI)
		require.NoError(t, err)
		assert.Equal(t, []string{wipeUUID}, pendingRemoteWipes(t, enrolled))
		requireStatus(t, host, fleet.DeviceStatusReset, fleet.PendingActionWipe)
		_, err = enqueue(t, host, wipeLocURI)
		require.ErrorContains(t, err, "Host has pending wipe request")

		// Within the restart window the host may still be going down.
		failed, err := ds.MDMWindowsFailInterruptedReset(ctx, enrolled.ID, host.ID)
		require.NoError(t, err)
		assert.False(t, failed)

		ageAck(t, resetUUID)
		assert.True(t, remoteWipeInProgress(t, enrolled, host), "until the reset is found interrupted")
		assert.False(t, remoteWipeInProgress(t, enrolled, otherHost))
		failed, err = ds.MDMWindowsFailInterruptedReset(ctx, otherEnrolled.ID, host.ID)
		require.NoError(t, err)
		assert.False(t, failed, "only the enrollment that acknowledged the reset")

		failed, err = ds.MDMWindowsFailInterruptedReset(ctx, enrolled.ID, host.ID)
		require.NoError(t, err)
		assert.True(t, failed)
		requireStatus(t, host, fleet.DeviceStatusUnlocked, fleet.PendingActionWipe)
		assert.False(t, remoteWipeInProgress(t, enrolled, host))

		failed, err = ds.MDMWindowsFailInterruptedReset(ctx, enrolled.ID, host.ID)
		require.NoError(t, err)
		assert.False(t, failed, "reported once")

		// The device repeats the reset's status: nothing moves, and the hold doesn't start again.
		ack(t, enrolled, resetUUID, "200")
		requireStatus(t, host, fleet.DeviceStatusUnlocked, fleet.PendingActionWipe)
		assert.False(t, remoteWipeInProgress(t, enrolled, host))

		result := ack(t, enrolled, wipeUUID, "200")
		require.NotNil(t, result)
		require.NotNil(t, result.WipeSucceeded)
		assert.False(t, result.WipeSucceeded.Reset)
		requireStatus(t, host, fleet.DeviceStatusWiped, fleet.PendingActionNone)
	})

	t.Run("interrupted reset without a queued wipe", func(t *testing.T) {
		host, enrolled := newEnrolledHost(t)
		resetUUID, err := enqueue(t, host, resetLocURI)
		require.NoError(t, err)
		ack(t, enrolled, resetUUID, "200")
		ageAck(t, resetUUID)

		failed, err := ds.MDMWindowsFailInterruptedReset(ctx, enrolled.ID, host.ID)
		require.NoError(t, err)
		assert.True(t, failed)
		requireStatus(t, host, fleet.DeviceStatusUnlocked, fleet.PendingActionNone)
	})

	t.Run("only the host's own enrollments acknowledge its reset", func(t *testing.T) {
		host, _ := newEnrolledHost(t)
		_, otherEnrolled := newEnrolledHost(t)
		resetUUID, err := enqueue(t, host, resetLocURI)
		require.NoError(t, err)
		ack(t, otherEnrolled, resetUUID, "200")

		requireStatus(t, host, fleet.DeviceStatusUnlocked, fleet.PendingActionReset)
		reset, err := ds.ClearEndUserAfterWindowsReset(ctx, fleet.WithEnrollOrbitMDMEnabled(true), fleet.WithEnrollOrbitHostInfo(
			fleet.OrbitHostInfo{HardwareUUID: host.UUID, OsqueryIdentifier: *host.OsqueryHostID, Platform: "windows"},
		))
		require.NoError(t, err)
		assert.False(t, reset)
	})

	t.Run("an end user touched in the second the host acknowledged the reset is cleared too", func(t *testing.T) {
		host, enrolled := newEnrolledHost(t)
		acct := &fleet.MDMIdPAccount{Username: "previous", Email: "previous-" + host.UUID + "@example.com"}
		require.NoError(t, ds.InsertMDMIdPAccount(ctx, acct))
		acct, err := ds.GetMDMIdPAccountByEmail(ctx, acct.Email)
		require.NoError(t, err)
		_, err = ds.AssociateHostMDMIdPAccount(ctx, host.UUID, acct.UUID)
		require.NoError(t, err)
		resetUUID, err := enqueue(t, host, resetLocURI)
		require.NoError(t, err)
		ack(t, enrolled, resetUUID, "200")
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			var ackedAt time.Time
			if err := sqlx.GetContext(ctx, q, &ackedAt, `SELECT created_at FROM windows_mdm_command_results WHERE command_uuid = ?`,
				resetUUID); err != nil {
				return err
			}
			_, err := q.ExecContext(ctx, `UPDATE host_mdm_idp_accounts SET updated_at = ? WHERE host_uuid = ?`,
				ackedAt.Add(500*time.Millisecond), host.UUID)
			return err
		})

		reset, err := ds.ClearEndUserAfterWindowsReset(ctx, fleet.WithEnrollOrbitMDMEnabled(true), fleet.WithEnrollOrbitHostInfo(
			fleet.OrbitHostInfo{HardwareUUID: host.UUID, OsqueryIdentifier: *host.OsqueryHostID, Platform: "windows"},
		))
		require.NoError(t, err)
		assert.True(t, reset)
		got, err := ds.GetMDMIdPAccountByHostUUID(ctx, host.UUID)
		require.NoError(t, err)
		assert.Nil(t, got)
	})

	t.Run("end user is cleared when the host comes back from a reset", func(t *testing.T) {
		host, enrolled := newEnrolledHost(t)
		scimUserID, err := ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: "previous-" + host.UUID})
		require.NoError(t, err)
		acct := &fleet.MDMIdPAccount{Username: "previous", Email: "previous-" + host.UUID + "@example.com"}
		require.NoError(t, ds.InsertMDMIdPAccount(ctx, acct))
		acct, err = ds.GetMDMIdPAccountByEmail(ctx, acct.Email)
		require.NoError(t, err)

		setPreviousEndUser := func(t *testing.T, customSource string) {
			_, err := ds.SetOrUpdateIDPHostDeviceMapping(ctx, host.ID, "admin-set@example.com")
			require.NoError(t, err)
			_, err = ds.SetOrUpdateCustomHostDeviceMapping(ctx, host.ID, "previous-custom@example.com", customSource)
			require.NoError(t, err)
			_, err = ds.AssociateHostMDMIdPAccount(ctx, host.UUID, acct.UUID)
			require.NoError(t, err)
			_, err = ds.SetOrUpdateHostSCIMUserMapping(ctx, host.ID, scimUserID)
			require.NoError(t, err)
			hourAgo := time.Now().Add(-time.Hour)
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				if _, err := q.ExecContext(ctx, `UPDATE host_emails SET created_at = ?, updated_at = ? WHERE host_id = ?`, hourAgo, hourAgo, host.ID); err != nil {
					return err
				}
				if _, err := q.ExecContext(ctx, `UPDATE host_mdm_idp_accounts SET updated_at = ? WHERE host_uuid = ?`, hourAgo, host.UUID); err != nil {
					return err
				}
				_, err := q.ExecContext(ctx, `UPDATE host_scim_user SET created_at = ? WHERE host_id = ?`, hourAgo, host.ID)
				return err
			})
		}
		endUserRows := func(t *testing.T) (emails, idpAccounts, scim int) {
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				if err := sqlx.GetContext(ctx, q, &emails, `SELECT COUNT(*) FROM host_emails WHERE host_id = ?`, host.ID); err != nil {
					return err
				}
				if err := sqlx.GetContext(ctx, q, &idpAccounts, `SELECT COUNT(*) FROM host_mdm_idp_accounts WHERE host_uuid = ?`, host.UUID); err != nil {
					return err
				}
				return sqlx.GetContext(ctx, q, &scim, `SELECT COUNT(*) FROM host_scim_user WHERE host_id = ?`, host.ID)
			})
			return emails, idpAccounts, scim
		}

		hostInfo := fleet.OrbitHostInfo{HardwareUUID: host.UUID, OsqueryIdentifier: *host.OsqueryHostID, Platform: "windows"}
		orbitOpts := func(extra ...fleet.DatastoreEnrollOrbitOption) []fleet.DatastoreEnrollOrbitOption {
			return append([]fleet.DatastoreEnrollOrbitOption{fleet.WithEnrollOrbitMDMEnabled(true), fleet.WithEnrollOrbitHostInfo(hostInfo)},
				extra...)
		}

		setPreviousEndUser(t, fleet.DeviceMappingCustomOverride)
		resetUUID, err := enqueue(t, host, resetLocURI)
		require.NoError(t, err)
		reset, err := ds.ClearEndUserAfterWindowsReset(ctx, orbitOpts()...)
		require.NoError(t, err)
		assert.False(t, reset, "not acknowledged yet")
		emails, idpAccounts, scim := endUserRows(t)
		assert.Equal(t, []int{2, 1, 1}, []int{emails, idpAccounts, scim})

		ack(t, enrolled, resetUUID, "200")
		// The device acknowledged a while before the next user signs in.
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE windows_mdm_command_results SET created_at = ? WHERE command_uuid = ?`,
				time.Now().Add(-time.Minute), resetUUID)
			return err
		})

		// Enrollments that EnrollOrbit refuses leave the end user alone.
		otherHost, otherEnrolled := newEnrolledHost(t)
		require.NoError(t, ds.MintWindowsMDMOneTimeEnrollSecret(ctx, otherEnrolled.ID))
		otherSecret, err := ds.GetLiveWindowsMDMOneTimeEnrollSecret(ctx, otherEnrolled.ID)
		require.NoError(t, err)
		otherSecretRow, err := ds.GetHostOneTimeEnrollSecret(ctx, otherSecret)
		require.NoError(t, err)
		androidHost := newOneTimeSecretAndroidHost(t, ds, nil)
		androidSecret, err := ds.MintAndroidOneTimeEnrollSecret(ctx, androidHost.ID)
		require.NoError(t, err)
		androidSecretRow, err := ds.GetHostOneTimeEnrollSecret(ctx, androidSecret)
		require.NoError(t, err)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE android_devices SET enterprise_specific_id = ? WHERE host_id = ?`, host.UUID, androidHost.ID)
			return err
		})
		for name, opts := range map[string][]fleet.DatastoreEnrollOrbitOption{
			"another enrollment's one-time secret": orbitOpts(fleet.WithEnrollOrbitOneTimeEnrollSecret(otherSecretRow.ID)),
			"another host's identity certificate": orbitOpts(fleet.WithEnrollOrbitIdentityCert(
				&types.HostIdentityCertificate{SerialNumber: 1, HostID: &otherHost.ID},
			)),
			"an Android device's one-time secret": orbitOpts(fleet.WithEnrollOrbitOneTimeEnrollSecret(androidSecretRow.ID)),
			"an Android device's identifier":      orbitOpts(fleet.WithEnrollOrbitRejectSharedSecretForAndroidMDMHosts(true)),
		} {
			reset, err = ds.ClearEndUserAfterWindowsReset(ctx, opts...)
			require.NoError(t, err, name)
			assert.False(t, reset, name)
		}
		emails, idpAccounts, scim = endUserRows(t)
		assert.Equal(t, []int{2, 1, 1}, []int{emails, idpAccounts, scim})

		// The device comes back with a shared secret, which the acknowledged reset lets in.
		reset, err = ds.ClearEndUserAfterWindowsReset(ctx, orbitOpts(fleet.WithEnrollOrbitRejectSharedSecretForWindowsMDMHosts(true))...)
		require.NoError(t, err)
		assert.True(t, reset)
		emails, idpAccounts, scim = endUserRows(t)
		assert.Equal(t, []int{0, 0, 0}, []int{emails, idpAccounts, scim})

		// The next user signs in, and fleetd reports its end user email, while the reset is still recorded: both stay.
		_, err = ds.AssociateHostMDMIdPAccount(ctx, host.UUID, acct.UUID)
		require.NoError(t, err)
		_, err = ds.SetOrUpdateCustomHostDeviceMapping(ctx, host.ID, "next-custom@example.com", fleet.DeviceMappingCustomInstaller)
		require.NoError(t, err)
		reset, err = ds.ClearEndUserAfterWindowsReset(ctx, orbitOpts()...)
		require.NoError(t, err)
		assert.True(t, reset)
		emails, idpAccounts, _ = endUserRows(t)
		assert.Equal(t, []int{2, 1}, []int{emails, idpAccounts})

		// MDM re-enrollment of the same device clears the end user along with the reset status, and fleetd enrolling after it
		// counts as a first enrollment. Without a reset, fleetd's enrollment stays.
		setPreviousEndUser(t, fleet.DeviceMappingCustomInstaller)
		reEnroll := func(t *testing.T, h *fleet.Host, e *fleet.MDMWindowsEnrolledDevice) (previouslyOrbitEnrolled bool) {
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(ctx, `UPDATE hosts SET orbit_node_key = ? WHERE id = ?`, uuid.NewString(), h.ID)
				return err
			})
			_, err := ds.MDMWindowsDeleteEnrolledDeviceOnReenrollment(ctx, e.MDMHardwareID)
			require.NoError(t, err)
			previouslyOrbitEnrolled, err = ds.HostPreviouslyOrbitEnrolled(ctx,
				fleet.OrbitHostInfo{HardwareUUID: h.UUID, OsqueryIdentifier: *h.OsqueryHostID, Platform: "windows"}, true)
			require.NoError(t, err)
			return previouslyOrbitEnrolled
		}
		// fleetd sends the same email again after the acknowledgment: it belongs to the next user.
		_, err = ds.SetOrUpdateCustomHostDeviceMapping(ctx, host.ID, "previous-custom@example.com", fleet.DeviceMappingCustomInstaller)
		require.NoError(t, err)
		assert.False(t, reEnroll(t, host, enrolled))
		emails, idpAccounts, scim = endUserRows(t)
		assert.Equal(t, []int{1, 0, 0}, []int{emails, idpAccounts, scim})
		requireStatus(t, host, fleet.DeviceStatusUnlocked, fleet.PendingActionNone)
		assert.True(t, reEnroll(t, otherHost, otherEnrolled))
	})

	t.Run("re-enrollment after an acknowledged wipe or reset forgets the agent and the end user", func(t *testing.T) {
		// The device comes back without its agent or end user, so it can claim its host again by the identifiers it reports.
		for _, tc := range []struct {
			name              string
			locURI            string
			statusCode        string
			wantAgentEnrolled bool
		}{
			{name: "acknowledged wipe", locURI: wipeLocURI, statusCode: "200"},
			{name: "acknowledged reset", locURI: resetLocURI, statusCode: "200"},
			{name: "failed wipe", locURI: wipeLocURI, statusCode: "500", wantAgentEnrolled: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				host, enrolled := newEnrolledHost(t)
				ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
					_, err := q.ExecContext(ctx, `UPDATE hosts SET orbit_node_key = ? WHERE id = ?`, uuid.NewString(), host.ID)
					return err
				})
				_, err := ds.SetOrUpdateIDPHostDeviceMapping(ctx, host.ID, "previous@example.com")
				require.NoError(t, err)
				cmdUUID, err := enqueue(t, host, tc.locURI)
				require.NoError(t, err)
				ack(t, enrolled, cmdUUID, tc.statusCode)

				agentEnrolled, err := ds.HostAgentEnrolled(ctx, host.ID)
				require.NoError(t, err)
				require.True(t, agentEnrolled, "the agent is forgotten only when the device re-enrolls")
				_, err = ds.MDMWindowsDeleteEnrolledDeviceOnReenrollment(ctx, enrolled.MDMHardwareID)
				require.NoError(t, err)
				agentEnrolled, err = ds.HostAgentEnrolled(ctx, host.ID)
				require.NoError(t, err)
				assert.Equal(t, tc.wantAgentEnrolled, agentEnrolled)
				emails, err := ds.GetHostEmails(ctx, host.UUID, fleet.DeviceMappingIDP)
				require.NoError(t, err)
				assert.Equal(t, tc.wantAgentEnrolled, len(emails) == 1, "the end user is cleared with the agent")
			})
		}
	})
}

type enrichResponseEntry struct {
	Type       string
	StatusCode int
	UUID       string
}

// createResponseAsEnrichedSyncML builds a device message that acks the given commands. extraBody is appended to the
// SyncBody as is, for elements such as <Results>.
func createResponseAsEnrichedSyncML(t *testing.T, enrolledDevice *fleet.MDMWindowsEnrolledDevice, entries []enrichResponseEntry,
	extraBody ...string,
) fleet.EnrichedSyncML {
	rawResponse := fmt.Sprintf(`
<SyncML
    xmlns="SYNCML:SYNCML1.2">
    <SyncHdr>
        <VerDTD>1.2</VerDTD>
        <VerProto>DM/1.2</VerProto>
        <SessionID>81</SessionID>
        <MsgID>2</MsgID>
        <Target>
            <LocURI>https://example.com/api/mdm/microsoft/management</LocURI>
        </Target>
        <Source>
            <LocURI>%s</LocURI>
        </Source>
    </SyncHdr>
    <SyncBody>
        <Status>
            <CmdID>1</CmdID>
            <MsgRef>1</MsgRef>
            <CmdRef>0</CmdRef>
            <Cmd>SyncHdr</Cmd>
            <Data>200</Data>
        </Status>`, enrolledDevice.MDMDeviceID)

	for i, entry := range entries {
		rawResponse += fmt.Sprintf(`
		<Status>
			<CmdID>%d</CmdID>
			<MsgRef>1</MsgRef>
			<CmdRef>%s</CmdRef>
			<Cmd>%s</Cmd>
			<Data>%d</Data>
		</Status>`, i+2, entry.UUID, entry.Type, entry.StatusCode)
	}
	rawResponse += strings.Join(extraBody, "")
	rawResponse += `
        <Final/>
    </SyncBody>
</SyncML>
`
	syncML := &fleet.SyncML{}
	err := xml.Unmarshal([]byte(rawResponse), syncML)
	require.NoError(t, err)
	syncML.Raw = []byte(rawResponse)
	enrichedSyncML := fleet.NewEnrichedSyncML(syncML)
	return enrichedSyncML
}

func createEnrolledDevice(t *testing.T, ds *Datastore) *fleet.MDMWindowsEnrolledDevice {
	enrolledDevice := &fleet.MDMWindowsEnrolledDevice{
		MDMDeviceID:            uuid.New().String(),
		MDMHardwareID:          uuid.New().String() + uuid.New().String(),
		MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
		MDMDeviceType:          "CIMClient_Windows",
		MDMDeviceName:          "DESKTOP-1C3ARC1",
		MDMEnrollType:          "ProgrammaticEnrollment",
		MDMEnrollUserID:        "",
		MDMEnrollProtoVersion:  "5.0",
		MDMEnrollClientVersion: "10.0.19045.2965",
		MDMNotInOOBE:           false,
		HostUUID:               uuid.NewString(),
	}
	err := ds.MDMWindowsInsertEnrolledDevice(context.Background(), enrolledDevice)
	require.NoError(t, err)
	enrolledDevice.ID = mdmWindowsEnrollmentIDByHardwareID(context.Background(), t, ds, enrolledDevice.MDMHardwareID)
	return enrolledDevice
}

func testSetMDMWindowsProfilesWithVariables(t *testing.T, ds *Datastore) {
	// NOTE: as of this code being written, Fleet variables are not yet supported
	// in Windows profiles, but the profile-variable batch-association function
	// is already implemented as platform-independent (as it was not
	// harder/longer to do this way). This just sanity-checks that the function
	// works as expected for Windows.

	ctx := context.Background()

	checkProfileVariables := func(profUUID string, teamID uint, wantVars []fleet.FleetVarName) {
		var gotVars []string
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &gotVars, `
				SELECT
					fv.name
				FROM
					mdm_windows_configuration_profiles mwcp
					INNER JOIN mdm_configuration_profile_variables mcpv ON mwcp.profile_uuid = mcpv.windows_profile_uuid
					INNER JOIN fleet_variables fv ON mcpv.fleet_variable_id = fv.id
				WHERE
					mwcp.name = ? AND
					mwcp.team_id = ?`, "name-"+profUUID, teamID) // test profiles are created with a name = "name-" + uuid
		})
		wantVarStrings := make([]string, len(wantVars))
		for i := range wantVars {
			wantVarStrings[i] = "FLEET_VAR_" + string(wantVars[i])
		}
		require.ElementsMatch(t, wantVarStrings, gotVars)
	}

	globalProfiles := []string{
		InsertWindowsProfileForTest(t, ds, 0),
		InsertWindowsProfileForTest(t, ds, 0),
	}

	// both profiles have no variable
	_, err := batchSetProfileVariableAssociationsDB(ctx, ds.writer(ctx), []fleet.MDMProfileUUIDFleetVariables{
		{ProfileUUID: globalProfiles[0], FleetVariables: nil},
		{ProfileUUID: globalProfiles[1], FleetVariables: nil},
	}, "windows", false)
	require.NoError(t, err)

	checkProfileVariables(globalProfiles[0], 0, nil)
	checkProfileVariables(globalProfiles[1], 0, nil)

	// add some variables
	_, err = batchSetProfileVariableAssociationsDB(ctx, ds.writer(ctx), []fleet.MDMProfileUUIDFleetVariables{
		{ProfileUUID: globalProfiles[0], FleetVariables: []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPUsername, fleet.FleetVarName(string(fleet.FleetVarDigiCertDataPrefix) + "ZZZ")}},
		{ProfileUUID: globalProfiles[1], FleetVariables: []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPGroups}},
	}, "windows", false)
	require.NoError(t, err)

	checkProfileVariables(globalProfiles[0], 0, []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPUsername, fleet.FleetVarDigiCertDataPrefix})
	checkProfileVariables(globalProfiles[1], 0, []fleet.FleetVarName{fleet.FleetVarHostEndUserIDPGroups})
}

func testWindowsMDMManagedSCEPCertificates(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	testCases := []struct {
		name                 string
		caName               string
		caType               fleet.CAConfigAssetType
		challengeRetrievedAt *time.Time
	}{
		/* 		{
			name:                 "NDES",
			caName:               "ndes",
			caType:               fleet.CAConfigNDES,
			challengeRetrievedAt: ptr.Time(time.Now().Add(-time.Hour).UTC().Round(time.Microsecond)),
		}, */
		{
			name:                 "Custom SCEP",
			caName:               "test-ca",
			caType:               fleet.CAConfigCustomSCEPProxy,
			challengeRetrievedAt: nil,
		},
		{
			name:                 "Conditional access",
			caName:               fleet.ConditionalAccessManagedCertificateCAName,
			caType:               fleet.CAConfigConditionalAccess,
			challengeRetrievedAt: new(time.Now().Add(-time.Hour).UTC().Round(time.Microsecond)),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			caName := tc.caName
			caType := tc.caType
			challengeRetrievedAt := tc.challengeRetrievedAt

			profileUUID := uuid.NewString()
			dummySyncML := generateDummyWindowsProfile(profileUUID)
			dummyCP := fleet.MDMWindowsConfigProfile{
				Name:   tc.caName,
				SyncML: dummySyncML,
			}
			initialCP, err := ds.NewMDMWindowsConfigProfile(ctx, dummyCP, nil)
			require.NoError(t, err)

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
			profile, err := ds.GetWindowsHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
			require.NoError(t, err)
			assert.Nil(t, profile)

			err = ds.BulkUpsertMDMWindowsHostProfiles(
				ctx, []*fleet.MDMWindowsBulkUpsertHostProfilePayload{
					{
						ProfileUUID:   initialCP.ProfileUUID,
						ProfileName:   initialCP.Name,
						HostUUID:      host.UUID,
						Status:        &fleet.MDMDeliveryPending,
						OperationType: fleet.MDMOperationTypeInstall,
						CommandUUID:   "command-uuid",
						Checksum:      []byte("checksum"),
					},
				},
			)
			require.NoError(t, err)

			// Host and profile do not have certificate metadata
			profile, err = ds.GetWindowsHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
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
			profile, err = ds.GetWindowsHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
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
			assert.Equal(t, "command-uuid", profile.CommandUUID)

			// Renew should not do anything yet
			err = ds.RenewMDMManagedCertificates(ctx)
			require.NoError(t, err)
			profile, err = ds.GetWindowsHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
			require.NoError(t, err)
			require.NotNil(t, profile.Status)
			assert.Equal(t, fleet.MDMDeliveryPending, *profile.Status)

			// Cleanup should do nothing
			err = ds.CleanUpMDMManagedCertificates(ctx)
			require.NoError(t, err)
			profile, err = ds.GetWindowsHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
			require.NoError(t, err)
			require.NotNil(t, profile)

			// A profile being removed must no longer resolve, so its identifier can't be replayed against the unauthenticated SCEP proxy.
			t.Run("profile being removed is not returned", func(t *testing.T) {
				upsertOperationType := func(operationType fleet.MDMOperationType) {
					err := ds.BulkUpsertMDMWindowsHostProfiles(ctx, []*fleet.MDMWindowsBulkUpsertHostProfilePayload{
						{
							ProfileUUID:   initialCP.ProfileUUID,
							ProfileName:   initialCP.Name,
							HostUUID:      host.UUID,
							Status:        &fleet.MDMDeliveryPending,
							OperationType: operationType,
							CommandUUID:   "command-uuid",
							Checksum:      []byte("checksum"),
						},
					})
					require.NoError(t, err)
				}
				// Restore the install operation so the subtests that follow see the original state.
				defer upsertOperationType(fleet.MDMOperationTypeInstall)

				upsertOperationType(fleet.MDMOperationTypeRemove)
				removedProfile, err := ds.GetWindowsHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
				require.NoError(t, err)
				assert.Nil(t, removedProfile)
			})

			serial := "8ABADCAFEF684D6348F5EC95AEFF468F237A9D75"

			t.Run("Non renewal scenario 1 - validity window > 30 days but not yet time to renew", func(t *testing.T) {
				// Set not_valid_before to 1 day in the past and not_valid_after to 31 days in the future so
				// the validity window is 32 days of which there are 31 left which should not trigger renewal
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
						UPDATE host_mdm_windows_profiles SET status = ? WHERE host_uuid = ? AND profile_uuid = ?
					`, fleet.MDMDeliveryVerified, host.UUID, initialCP.ProfileUUID)
					if err != nil {
						return err
					}
					return nil
				})

				// Verify the policy is not currently marked for resend and that the upsert executed correctly
				profile, err = ds.GetWindowsHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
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
				profile, err = ds.GetWindowsHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
				require.NoError(t, err)
				require.NotNil(t, profile.Status)
				assert.Equal(t, fleet.MDMDeliveryVerified, *profile.Status)

				// Cleanup should do nothing
				err = ds.CleanUpMDMManagedCertificates(ctx)
				require.NoError(t, err)
				profile, err = ds.GetWindowsHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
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
						UPDATE host_mdm_windows_profiles SET status = ? WHERE host_uuid = ? AND profile_uuid = ?
					`, fleet.MDMDeliveryVerified, host.UUID, initialCP.ProfileUUID)
					if err != nil {
						return err
					}
					return nil
				})

				// Verify the policy is not currently marked for resend and that the upsert executed correctly
				profile, err = ds.GetWindowsHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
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
				profile, err = ds.GetWindowsHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
				require.NoError(t, err)
				require.NotNil(t, profile.Status)
				assert.Equal(t, fleet.MDMDeliveryVerified, *profile.Status)

				// Cleanup should do nothing
				err = ds.CleanUpMDMManagedCertificates(ctx)
				require.NoError(t, err)
				profile, err = ds.GetWindowsHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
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
						UPDATE host_mdm_windows_profiles SET status = ? WHERE host_uuid = ? AND profile_uuid = ?
					`, fleet.MDMDeliveryVerified, host.UUID, initialCP.ProfileUUID)
					if err != nil {
						return err
					}
					return nil
				})

				// Verify the policy is not currently marked for resend and that the upsert executed correctly
				profile, err = ds.GetWindowsHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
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
				profile, err = ds.GetWindowsHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
				require.NoError(t, err)
				require.Nil(t, profile.Status)

				// Cleanup should do nothing
				err = ds.CleanUpMDMManagedCertificates(ctx)
				require.NoError(t, err)
				profile, err = ds.GetWindowsHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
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
					UPDATE host_mdm_windows_profiles SET status = ? WHERE host_uuid = ? AND profile_uuid = ?
				`, fleet.MDMDeliveryVerified, host.UUID, initialCP.ProfileUUID)
					if err != nil {
						return err
					}
					return nil
				})
				require.NoError(t, err)

				// Verify the policy is not currently marked for resend and that the upsert executed correctly
				profile, err = ds.GetWindowsHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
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
				profile, err = ds.GetWindowsHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
				require.NoError(t, err)
				require.Nil(t, profile.Status)

				// Cleanup should do nothing
				err = ds.CleanUpMDMManagedCertificates(ctx)
				require.NoError(t, err)
				profile, err = ds.GetWindowsHostMDMCertificateProfile(ctx, host.UUID, initialCP.ProfileUUID, caName)
				require.NoError(t, err)
				require.NotNil(t, profile)
			})
		})
	}
}

func testGetWindowsMDMCommandsForResending(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	topLevelCmdUUID := uuid.NewString()
	cmdUUID := uuid.NewString()

	// Create entry in mdm_windows_enrollments table for command queue
	dev := createMDMWindowsEnrollment(ctx, t, ds)
	dev.ID = mdmWindowsEnrollmentIDByHardwareID(ctx, t, ds, dev.MDMHardwareID)

	// No commands in windows_mdm_commands so doesn't matter what we put in
	commands, err := ds.GetWindowsMDMCommandsForResending(ctx, dev.ID, []string{cmdUUID})
	require.NoError(t, err)
	require.Empty(t, commands)

	// Insert a command
	rawCommand := fmt.Appendf(nil, "<CmdID>%s</CmdID>", cmdUUID)
	err = ds.mdmWindowsInsertCommandForHostUUIDsDB(ctx, ds.writer(ctx), []string{dev.HostUUID}, &fleet.MDMWindowsCommand{
		CommandUUID: topLevelCmdUUID,
		RawCommand:  rawCommand,
	})
	require.NoError(t, err)

	// A newer enrollment with the same device ID doesn't hide the session enrollment's queue, and has none of its own.
	newer := newerEnrollmentWithDeviceID(ctx, t, ds, dev.MDMDeviceID)

	// Fetch command for resending
	commands, err = ds.GetWindowsMDMCommandsForResending(ctx, dev.ID, []string{cmdUUID})
	require.NoError(t, err)
	require.Len(t, commands, 1)
	assert.Equal(t, topLevelCmdUUID, commands[0].CommandUUID)
	assert.Equal(t, rawCommand, commands[0].RawCommand)
	commands, err = ds.GetWindowsMDMCommandsForResending(ctx, newer.ID, []string{cmdUUID})
	require.NoError(t, err)
	require.Empty(t, commands)

	// Check that we search raw body and not match on command_uuid
	commands, err = ds.GetWindowsMDMCommandsForResending(ctx, dev.ID, []string{topLevelCmdUUID})
	require.NoError(t, err)
	require.Empty(t, commands)
}

// newerEnrollmentWithDeviceID inserts an unlinked enrollment that reuses deviceID, as a device choosing that ID would.
func newerEnrollmentWithDeviceID(ctx context.Context, t *testing.T, ds *Datastore, deviceID string) *fleet.MDMWindowsEnrolledDevice {
	dev := &fleet.MDMWindowsEnrolledDevice{
		MDMDeviceID:            deviceID,
		MDMHardwareID:          uuid.NewString() + uuid.NewString(),
		MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
		MDMDeviceType:          "CIMClient_Windows",
		MDMEnrollType:          "ProgrammaticEnrollment",
		MDMEnrollProtoVersion:  "5.0",
		MDMEnrollClientVersion: "10.0.19045.2965",
	}
	require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, dev))
	dev.ID = mdmWindowsEnrollmentIDByHardwareID(ctx, t, ds, dev.MDMHardwareID)
	return dev
}

func testResendWindowsMDMCommand(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	dev := createMDMWindowsEnrollment(ctx, t, ds)
	dev.ID = mdmWindowsEnrollmentIDByHardwareID(ctx, t, ds, dev.MDMHardwareID)
	enrollmentID := dev.ID
	cmdUUID := uuid.NewString()

	// Insert host profile entry
	err := ds.BulkUpsertMDMWindowsHostProfiles(ctx, []*fleet.MDMWindowsBulkUpsertHostProfilePayload{
		{
			HostUUID:      dev.HostUUID,
			ProfileUUID:   uuid.NewString(),
			ProfileName:   "test-profile",
			Status:        &fleet.MDMDeliveryFailed,
			OperationType: fleet.MDMOperationTypeInstall,
			CommandUUID:   cmdUUID,
			Checksum:      []byte("checksum"),
			Detail:        "fake detail we expect to be cleared on resend",
		},
	})
	require.NoError(t, err)

	// Insert a command for the original profile
	cmdBody := []byte(`<Add></Add>`)
	cmd := &fleet.MDMWindowsCommand{
		CommandUUID: cmdUUID,
		RawCommand:  cmdBody,
	}
	err = ds.mdmWindowsInsertCommandForHostUUIDsDB(ctx, ds.writer(ctx), []string{dev.HostUUID}, cmd)
	require.NoError(t, err)

	// Verify we have a windows_mdm_command_queue entry
	var count int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &count, "SELECT COUNT(*) FROM windows_mdm_command_queue WHERE command_uuid = ? AND enrollment_id = ?",
			cmd.CommandUUID, enrollmentID)
	})
	assert.Equal(t, 1, count, "Command queue entry should exist before resend")

	// A newer enrollment with the same device ID must not receive the resend.
	newer := newerEnrollmentWithDeviceID(ctx, t, ds, dev.MDMDeviceID)

	// Resend command
	// We manually do replacement here
	newCmdUUID := uuid.NewString()
	newBody := []byte(`<Replace></Replace>`)
	newCmd := &fleet.MDMWindowsCommand{
		CommandUUID: newCmdUUID,
		RawCommand:  newBody,
	}
	err = ds.ResendWindowsMDMCommand(ctx, dev, newCmd, cmd)
	require.NoError(t, err)

	// Verify we have a windows_mdm_command_queue entry for the new command, on the session's enrollment only
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &count, "SELECT COUNT(*) FROM windows_mdm_command_queue WHERE command_uuid = ? AND enrollment_id = ?",
			newCmd.CommandUUID, enrollmentID)
	})
	assert.Equal(t, 1, count, "New command queue entry should exist after resend")
	pending, err := ds.MDMWindowsGetPendingCommands(ctx, newer.ID)
	require.NoError(t, err)
	assert.Empty(t, pending, "The newer enrollment sharing the device ID should not get the resend")

	// verify we don't have a windows_mdm_command_queue entry for the old command
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &count, "SELECT COUNT(*) FROM windows_mdm_command_queue WHERE command_uuid = ? AND enrollment_id = ?",
			cmd.CommandUUID, enrollmentID)
	})
	assert.Equal(t, 0, count, "Old command queue entry should not exist after resend")

	// Verify host profile status is reset and detail cleared
	var status string
	var detail sql.NullString
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &status, "SELECT status FROM host_mdm_windows_profiles WHERE command_uuid = ? AND host_uuid = ?",
			newCmd.CommandUUID, dev.HostUUID)
	})
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &detail, "SELECT detail FROM host_mdm_windows_profiles WHERE command_uuid = ? AND host_uuid = ?",
			newCmd.CommandUUID, dev.HostUUID)
	})
	assert.Equal(t, string(fleet.MDMDeliveryPending), status, "Host profile status should be reset to pending on resend")
	require.True(t, detail.Valid, "Host profile detail should be cleared on resend")
	assert.Empty(t, detail.String, "Host profile detail should be cleared on resend")
}

func testMDMWindowsEnrollSecretPolicySentSinceDelete(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	const (
		installURI = "./Device/Vendor/MSFT/EnterpriseDesktopAppManagement/MSI/fleetd/DownloadInstall"
		policyURI  = "./Device/Vendor/MSFT/Policy/Config/Area~Policy~category/EnrollSecret"
	)
	device := insertWindowsEnrollment(t, ds, "policy-sent", "")
	other := insertWindowsEnrollment(t, ds, "policy-other", "")

	queue := func(d *fleet.MDMWindowsEnrolledDevice, target, raw string) string {
		t.Helper()
		cmdUUID := uuid.NewString()
		require.NoError(t, insertWindowsMDMCommandForEnrollments(t, ds, &fleet.MDMWindowsCommand{
			CommandUUID: cmdUUID, RawCommand: []byte(raw), TargetLocURI: target,
		}, d))
		return cmdUUID
	}
	// answerWith records a result for a command and drops its queue row, as happens to acked commands eventually.
	answerWith := func(d *fleet.MDMWindowsEnrolledDevice, cmdUUID, statusCode string) {
		t.Helper()
		compressed, err := compressWindowsMDMResponse([]byte("resp"))
		require.NoError(t, err)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			res, err := q.ExecContext(ctx, `INSERT INTO windows_mdm_responses (enrollment_id, raw_response_gz) VALUES (?, ?)`, d.ID, compressed)
			if err != nil {
				return err
			}
			responseID, err := res.LastInsertId()
			if err != nil {
				return err
			}
			if _, err := q.ExecContext(ctx, `INSERT INTO windows_mdm_command_results (enrollment_id, command_uuid, raw_result, response_id, status_code)
				VALUES (?, ?, '', ?, ?)`, d.ID, cmdUUID, responseID, statusCode); err != nil {
				return err
			}
			_, err = q.ExecContext(ctx, `DELETE FROM windows_mdm_command_queue WHERE enrollment_id = ? AND command_uuid = ?`, d.ID, cmdUUID)
			return err
		})
	}
	answer := func(d *fleet.MDMWindowsEnrolledDevice, cmdUUID string) { answerWith(d, cmdUUID, "200") }
	sent := func(d *fleet.MDMWindowsEnrolledDevice) bool {
		t.Helper()
		got, err := ds.MDMWindowsEnrollSecretPolicySentSinceDelete(ctx, d.ID, installURI, policyURI)
		require.NoError(t, err)
		return got
	}
	routedInstall := func(policy string) string {
		return `<Add>ADMX</Add><Replace><Item><Target><LocURI>` + policy + `</LocURI></Target></Item></Replace><Exec>MSI</Exec>`
	}

	require.False(t, sent(device), "nothing sent")
	answer(device, queue(device, installURI, `<Add>MSI</Add><Exec>MSI</Exec>`))
	require.False(t, sent(device), "an install without the policy")
	answer(device, queue(device, installURI, routedInstall("./Device/Vendor/MSFT/Policy/Config/Other~Policy~category/Value")))
	require.False(t, sent(device), "an install with another policy")
	answer(other, queue(other, installURI, routedInstall(policyURI)))
	require.False(t, sent(device), "another enrollment's install")
	require.True(t, sent(other))

	answerWith(device, queue(device, installURI, routedInstall(policyURI)), "500")
	require.False(t, sent(device), "an install the device rejected")
	require.NoError(t, ds.MDMWindowsFailUndeliverableCommand(ctx, device, queue(device, installURI, routedInstall(policyURI)), "unparseable"))
	require.False(t, sent(device), "an install Fleet failed as undeliverable")

	// The session that first sees fleetd can carry the install's result, which is saved after the session is handled.
	installUUID := queue(device, installURI, routedInstall(policyURI))
	require.True(t, sent(device), "an install still in the queue")
	answer(device, installUUID)
	require.True(t, sent(device))

	queue(device, policyURI, `<Delete><Item><Target><LocURI>`+policyURI+`</LocURI></Target></Item></Delete>`)
	require.False(t, sent(device), "the policy delete is queued")
	require.True(t, sent(other), "a delete for one enrollment doesn't count for another")

	answer(device, queue(device, installURI, routedInstall(policyURI)))
	require.True(t, sent(device), "sent again after the delete")
}

func testMDMWindowsGetCommandAttempts(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	const targetURI = "./Device/Vendor/MSFT/EnterpriseDesktopAppManagement/MSI/fleetd/DownloadInstall"
	device := insertWindowsEnrollment(t, ds, "attempts", "")
	other := insertWindowsEnrollment(t, ds, "attempts-other", "")

	queue := func(d *fleet.MDMWindowsEnrolledDevice, target string) string {
		t.Helper()
		cmdUUID := uuid.NewString()
		require.NoError(t, insertWindowsMDMCommandForEnrollments(t, ds, &fleet.MDMWindowsCommand{
			CommandUUID: cmdUUID, RawCommand: []byte(`<Exec><CmdID>` + cmdUUID + `</CmdID></Exec>`), TargetLocURI: target,
		}, d))
		return cmdUUID
	}
	// answer saves the device's response, then backdates the command and its result.
	answer := func(cmdUUID string, statusCode int, queuedAt, answeredAt time.Time) {
		t.Helper()
		_, err := ds.MDMWindowsSaveResponse(ctx, device, createResponseAsEnrichedSyncML(t, device, []enrichResponseEntry{
			{Type: "Exec", StatusCode: statusCode, UUID: cmdUUID},
		}), nil)
		require.NoError(t, err)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `
				UPDATE windows_mdm_commands c
				JOIN windows_mdm_command_results r ON r.command_uuid = c.command_uuid
				JOIN windows_mdm_command_queue q ON q.command_uuid = c.command_uuid
				SET c.created_at = ?, r.created_at = ?, q.acked_at = ?
				WHERE c.command_uuid = ?`, queuedAt, answeredAt, answeredAt, cmdUUID)
			return err
		})
	}
	requireAttempts := func(d *fleet.MDMWindowsEnrolledDevice, want fleet.MDMWindowsCommandAttempts) {
		t.Helper()
		got, err := ds.MDMWindowsGetCommandAttempts(ctx, d.ID, targetURI)
		require.NoError(t, err)
		if want.HasPending {
			require.NotNil(t, got.LastAttemptAt)
			got.LastAttemptAt = nil // a pending command was queued just now
		}
		require.Equal(t, want, *got)
	}

	queue(device, "./Device/Other")
	queue(other, targetURI)
	requireAttempts(device, fleet.MDMWindowsCommandAttempts{})

	firstUUID := queue(device, targetURI)
	requireAttempts(device, fleet.MDMWindowsCommandAttempts{Count: 1, HasPending: true})

	// A device that was offline answers long after the command was queued.
	start := time.Now().UTC().Truncate(time.Second).Add(-72 * time.Hour)
	firstAnsweredAt := start.Add(24 * time.Hour)
	answer(firstUUID, 500, start, firstAnsweredAt)
	firstAnswered := fleet.MDMWindowsCommandAttempts{Count: 1, LastAttemptAt: &firstAnsweredAt, LastStatus: "500"}
	requireAttempts(device, firstAnswered)
	require.NoError(t, ds.CleanupWindowsMDMCommandQueue(ctx))
	requireAttempts(device, firstAnswered)

	secondUUID := queue(device, targetURI)
	requireAttempts(device, fleet.MDMWindowsCommandAttempts{Count: 2, HasPending: true, LastStatus: "500"})
	secondAnsweredAt := start.Add(48 * time.Hour)
	answer(secondUUID, 200, secondAnsweredAt, secondAnsweredAt)
	requireAttempts(device, fleet.MDMWindowsCommandAttempts{Count: 2, LastAttemptAt: &secondAnsweredAt, LastStatus: "200"})

	requireAttempts(other, fleet.MDMWindowsCommandAttempts{Count: 1, HasPending: true})
}

func testDeleteProfileLocURIProtection(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	h1 := test.NewHost(t, ds, "host1", "10.0.0.1", uuid.NewString(), uuid.NewString(), time.Now(), test.WithPlatform("windows"))
	windowsEnroll(t, ds, h1)

	h2 := test.NewHost(t, ds, "host2", "10.0.0.2", uuid.NewString(), uuid.NewString(), time.Now(), test.WithPlatform("windows"))
	windowsEnroll(t, ds, h2)

	// Deleting Windows profiles is async: the request retains content and the profile-manager cron generates the <Delete> commands.
	// Enable Windows MDM so ReconcileWindowsProfiles does work, and drive it after each delete below.
	enableWindowsMDMForReconcileTest(ctx, t, ds)

	// Profile A: LocURIs X, Y. Profile B: LocURI Y (shared with A).
	profA := &fleet.MDMWindowsConfigProfile{Name: "profA", SyncML: []byte(`<Replace><Item><Target><LocURI>./Device/X</LocURI></Target><Data>1</Data></Item></Replace><Replace><Item><Target><LocURI>./Device/Y</LocURI></Target><Data>1</Data></Item></Replace>`)}
	profB := &fleet.MDMWindowsConfigProfile{Name: "profB", SyncML: []byte(`<Replace><Item><Target><LocURI>./Device/Y</LocURI></Target><Data>2</Data></Item></Replace>`)}

	// Insert both profiles.
	err := ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		_, _, err := ds.batchSetMDMWindowsProfilesDB(ctx, tx, nil, []*fleet.MDMWindowsConfigProfile{profA, profB}, nil)
		return err
	})
	require.NoError(t, err)
	profAUUID := windowsProfileUUIDByName(t, ds, "profA")
	profBUUID := windowsProfileUUIDByName(t, ds, "profB")

	// Simulate both profiles installed on both hosts.
	installWindowsProfilesAsVerified(t, ds, []string{h1.UUID, h2.UUID}, []string{profAUUID, profBUUID})

	t.Run("shared LocURI not deleted when other profile uses it", func(t *testing.T) {
		truncateWindowsProfileTablesOnCleanup(t, ds, "mdm_configuration_profile_labels", "label_membership")

		// Delete profile A. LocURI Y is shared with B, so only X should be deleted.
		err = ds.withTx(ctx, func(tx sqlx.ExtContext) error {
			_, _, err := ds.batchSetMDMWindowsProfilesDB(ctx, tx, nil, []*fleet.MDMWindowsConfigProfile{profB}, nil)
			return err
		})
		require.NoError(t, err)

		// Drive the cron: it classifies profA's surviving rows as removes and generates the protected <Delete> commands.
		require.NoError(t, service.ReconcileWindowsProfiles(ctx, ds, ds.logger, false))

		// Verify the delete command on BOTH hosts.
		for _, h := range []*fleet.Host{h1, h2} {
			rawCmd := rawWindowsDeleteCommandForHostProfile(t, ds, h.UUID, profAUUID)
			require.NotEmpty(t, rawCmd, "host %s should have a delete command", h.Hostname)
			rawStr := string(rawCmd)
			assert.Contains(t, rawStr, "./Device/X", "host %s: should delete LocURI X", h.Hostname)
			assert.NotContains(t, rawStr, "./Device/Y", "host %s: should NOT delete LocURI Y (protected by profB)", h.Hostname)
		}
	})

	t.Run("label-scoped protector only protects hosts in scope", func(t *testing.T) {
		truncateWindowsProfileTablesOnCleanup(t, ds, "mdm_configuration_profile_labels", "label_membership")

		// Profile A: LocURIs X, Y. Profile B: LocURI Y (shared), label-scoped to h1 only.
		// When A is deleted:
		//   - h1: Y is protected (B applies), only X is deleted
		//   - h2: Y is NOT protected (B doesn't apply), both X and Y are deleted
		profA2 := &fleet.MDMWindowsConfigProfile{Name: "ls-profA", SyncML: []byte(`<Replace><Item><Target><LocURI>./Device/X</LocURI></Target><Data>1</Data></Item></Replace><Replace><Item><Target><LocURI>./Device/Y</LocURI></Target><Data>1</Data></Item></Replace>`)}
		profB2 := &fleet.MDMWindowsConfigProfile{Name: "ls-profB", SyncML: []byte(`<Replace><Item><Target><LocURI>./Device/Y</LocURI></Target><Data>2</Data></Item></Replace>`)}

		// Insert both profiles.
		err = ds.withTx(ctx, func(tx sqlx.ExtContext) error {
			_, _, err := ds.batchSetMDMWindowsProfilesDB(ctx, tx, nil, []*fleet.MDMWindowsConfigProfile{profA2, profB2}, nil)
			return err
		})
		require.NoError(t, err)

		profA2UUID := windowsProfileUUIDByName(t, ds, "ls-profA")
		profB2UUID := windowsProfileUUIDByName(t, ds, "ls-profB")

		// Create a label and make profB label-scoped to it.
		scopeLabel, err := ds.NewLabel(ctx, &fleet.Label{Name: "locuri-scope-label", Query: ""})
		require.NoError(t, err)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx,
				`INSERT INTO mdm_configuration_profile_labels (windows_profile_uuid, label_id) VALUES (?, ?)`,
				profB2UUID, scopeLabel.ID)
			return err
		})

		// Only h1 is a member of the label. Insert membership synchronously (the async path may not be visible to the reconciler
		// snapshot) and bump both hosts' label_updated_at so the snapshot reflects current membership.
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			if _, err := q.ExecContext(ctx, `INSERT INTO label_membership (label_id, host_id) VALUES (?, ?)`, scopeLabel.ID, h1.ID); err != nil {
				return err
			}
			_, err := q.ExecContext(ctx, `UPDATE hosts SET label_updated_at = NOW() WHERE id IN (?, ?)`, h1.ID, h2.ID)
			return err
		})

		// Simulate both profiles installed on both hosts. For profB, also add
		// an install row for h1 (simulating the reconciler assigned it based on
		// label membership).
		verified := fleet.MDMDeliveryVerified
		err = ds.BulkUpsertMDMWindowsHostProfiles(ctx, []*fleet.MDMWindowsBulkUpsertHostProfilePayload{
			{ProfileUUID: profA2UUID, ProfileName: "ls-profA", HostUUID: h1.UUID, CommandUUID: uuid.NewString(), OperationType: fleet.MDMOperationTypeInstall, Status: &verified, Checksum: []byte{0}},
			{ProfileUUID: profA2UUID, ProfileName: "ls-profA", HostUUID: h2.UUID, CommandUUID: uuid.NewString(), OperationType: fleet.MDMOperationTypeInstall, Status: &verified, Checksum: []byte{0}},
			// profB only installed on h1 (label-scoped, reconciler only assigned it to h1).
			{ProfileUUID: profB2UUID, ProfileName: "ls-profB", HostUUID: h1.UUID, CommandUUID: uuid.NewString(), OperationType: fleet.MDMOperationTypeInstall, Status: &verified, Checksum: []byte{0}},
		})
		require.NoError(t, err)

		// Delete profA directly (a batch-set submitting only profB would re-sync profB's labels from the struct and drop its
		// manually-inserted label scope). profB and its label scope are preserved.
		require.NoError(t, ds.DeleteMDMWindowsConfigProfile(ctx, profA2UUID))

		// Drive the cron: it computes per-host applicability, so profB protects Y only on h1 (in the label), not h2.
		require.NoError(t, service.ReconcileWindowsProfiles(ctx, ds, ds.logger, false))

		// h1: profB applies (label-scoped, h1 is in the label).
		// Y is protected, only X should be deleted.
		h1Cmds := rawWindowsCommandsForHost(t, ds, h1.UUID)
		require.NotEmpty(t, h1Cmds, "h1 should have delete commands")
		for _, s := range h1Cmds {
			if strings.Contains(s, "<Delete") {
				assert.Contains(t, s, "./Device/X", "h1: should delete X")
				assert.NotContains(t, s, "./Device/Y", "h1: should NOT delete Y (protected by label-scoped profB)")
			}
		}

		// h2: profB does NOT apply (h2 not in label).
		// Y is NOT protected, both X and Y should be deleted.
		h2Cmds := rawWindowsCommandsForHost(t, ds, h2.UUID)
		require.NotEmpty(t, h2Cmds, "h2 should have delete commands")
		h2HasX, h2HasY := false, false
		for _, s := range h2Cmds {
			if strings.Contains(s, "<Delete") {
				if strings.Contains(s, "./Device/X") {
					h2HasX = true
				}
				if strings.Contains(s, "./Device/Y") {
					h2HasY = true
				}
			}
		}
		assert.True(t, h2HasX, "h2: should delete X")
		assert.True(t, h2HasY, "h2: should delete Y (profB doesn't apply, not in label scope)")
	})

	// Reproduces the regression where deleting a no-team profile failed with
	// "expected profiles from 1 team, got 2" because some hosts that once had
	// the profile had since been moved to a different team.
	t.Run("stale rows from moved host do not block delete", func(t *testing.T) {
		truncateWindowsProfileTablesOnCleanup(t, ds)

		prof := &fleet.MDMWindowsConfigProfile{Name: "no-team-prof", SyncML: []byte(`<Replace><Item><Target><LocURI>./Device/Z</LocURI></Target><Data>1</Data></Item></Replace>`)}
		err := ds.withTx(ctx, func(tx sqlx.ExtContext) error {
			_, _, err := ds.batchSetMDMWindowsProfilesDB(ctx, tx, nil, []*fleet.MDMWindowsConfigProfile{prof}, nil)
			return err
		})
		require.NoError(t, err)
		profUUID := windowsProfileUUIDByName(t, ds, "no-team-prof")

		// Both hosts start with the profile installed and verified.
		installWindowsProfilesAsVerified(t, ds, []string{h1.UUID, h2.UUID}, []string{profUUID})

		// Move h2 out of no-team; replicate the post-move reconciliation the
		// service layer does so h2's row flips to operation=remove, status=NULL.
		team, err := ds.NewTeam(ctx, &fleet.Team{Name: "moved-host-destination"})
		require.NoError(t, err)
		require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{h2.ID})))
		// Run cron to simulate time passing and reconciler doing the work.
		require.NoError(t, service.ReconcileWindowsProfiles(ctx, ds, ds.logger, false))
		// Restore h2 to no-team at the end so the next subtest starts clean.
		t.Cleanup(func() {
			_ = ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(nil, []uint{h2.ID}))
		})

		// Insert a destination-team profile with the same LocURI. If LocURI
		// protection ever leaks across teams, this would be treated as a
		// protector for the no-team delete and the <Delete> would be empty.
		destTeamProf := &fleet.MDMWindowsConfigProfile{Name: "dest-team-prof", SyncML: []byte(`<Replace><Item><Target><LocURI>./Device/Z</LocURI></Target><Data>2</Data></Item></Replace>`)}
		err = ds.withTx(ctx, func(tx sqlx.ExtContext) error {
			_, _, err := ds.batchSetMDMWindowsProfilesDB(ctx, tx, &team.ID, []*fleet.MDMWindowsConfigProfile{destTeamProf}, nil)
			return err
		})
		require.NoError(t, err)

		// GitOps path: submit an empty profile set for no-team, which deletes
		// the remaining profile.
		err = ds.withTx(ctx, func(tx sqlx.ExtContext) error {
			_, _, err := ds.batchSetMDMWindowsProfilesDB(ctx, tx, nil, []*fleet.MDMWindowsConfigProfile{}, nil)
			return err
		})
		require.NoError(t, err)

		// Drive the cron: it generates the <Delete> for the no-team profile across both hosts.
		require.NoError(t, service.ReconcileWindowsProfiles(ctx, ds, ds.logger, false))

		// Both hosts should now have a queued <Delete>: h1 as the direct
		// consequence of the deletion, h2 because phase 2 upgrades the
		// already remove+NULL row to a concrete command. This also proves
		// offline moved hosts still receive the removal on next check-in,
		// and that the destination-team profile with the same LocURI did
		// not spuriously protect ./Device/Z from the no-team deletion.
		for _, h := range []*fleet.Host{h1, h2} {
			rawCmd := rawWindowsDeleteCommandForHostProfile(t, ds, h.UUID, profUUID)
			require.NotEmpty(t, rawCmd, "host %s should have a queued <Delete>", h.Hostname)
			assert.Contains(t, string(rawCmd), "./Device/Z")
		}
	})

	t.Run("stale-version host gets delete built from its own version", func(t *testing.T) {
		truncateWindowsProfileTablesOnCleanup(t, ds)

		// v1 has X and Y; v2 drops Y. h1 applied v1 and went offline; h2 applied v2. Deleting the profile must build h1's
		// <Delete> from v1 (X and Y) and h2's from v2 (X only): building both from the newest retained version would leave Y
		// enforced on h1 forever.
		syncMLv1 := []byte(`<Replace><Item><Target><LocURI>./Device/X</LocURI></Target><Data>1</Data></Item></Replace><Replace><Item><Target><LocURI>./Device/Y</LocURI></Target><Data>1</Data></Item></Replace>`)
		syncMLv2 := []byte(`<Replace><Item><Target><LocURI>./Device/X</LocURI></Target><Data>1</Data></Item></Replace>`)

		setProfile := func(t *testing.T, syncML []byte) {
			t.Helper()
			prof := &fleet.MDMWindowsConfigProfile{Name: "stale-prof", SyncML: syncML}
			require.NoError(t, ds.withTx(ctx, func(tx sqlx.ExtContext) error {
				_, _, err := ds.batchSetMDMWindowsProfilesDB(ctx, tx, nil, []*fleet.MDMWindowsConfigProfile{prof}, nil)
				return err
			}))
		}
		installVerified := func(t *testing.T, profUUID, hostUUID string, syncML []byte) {
			t.Helper()
			verified := fleet.MDMDeliveryVerified
			checksum := md5.Sum(syncML) // nolint:gosec // checksum for comparison, not security
			require.NoError(t, ds.BulkUpsertMDMWindowsHostProfiles(ctx, []*fleet.MDMWindowsBulkUpsertHostProfilePayload{
				{ProfileUUID: profUUID, ProfileName: "stale-prof", HostUUID: hostUUID, CommandUUID: uuid.NewString(), OperationType: fleet.MDMOperationTypeInstall, Status: &verified, Checksum: checksum[:]},
			}))
		}

		setProfile(t, syncMLv1)
		profUUID := windowsProfileUUIDByName(t, ds, "stale-prof")
		installVerified(t, profUUID, h1.UUID, syncMLv1) // h1 applied v1, then went offline
		setProfile(t, syncMLv2)                         // the edit retains v1; h1 never applies v2
		installVerified(t, profUUID, h2.UUID, syncMLv2) // h2 applied v2

		// Delete the profile (retains v2) and run the cron.
		err := ds.withTx(ctx, func(tx sqlx.ExtContext) error {
			_, _, err := ds.batchSetMDMWindowsProfilesDB(ctx, tx, nil, []*fleet.MDMWindowsConfigProfile{}, nil)
			return err
		})
		require.NoError(t, err)
		require.NoError(t, service.ReconcileWindowsProfiles(ctx, ds, ds.logger, false))

		h1Cmd := string(rawWindowsDeleteCommandForHostProfile(t, ds, h1.UUID, profUUID))
		require.NotEmpty(t, h1Cmd, "h1 should have a queued <Delete>")
		assert.Contains(t, h1Cmd, "./Device/X", "h1: X was in its installed version")
		assert.Contains(t, h1Cmd, "./Device/Y", "h1: Y was in its installed version (v1) even though the newest version dropped it")

		h2Cmd := string(rawWindowsDeleteCommandForHostProfile(t, ds, h2.UUID, profUUID))
		require.NotEmpty(t, h2Cmd, "h2 should have a queued <Delete>")
		assert.Contains(t, h2Cmd, "./Device/X", "h2: X was in its installed version")
		assert.NotContains(t, h2Cmd, "./Device/Y", "h2: its installed version (v2) never had Y")
	})
}

// testEditProfileDeletesRemovedLocURIs verifies the deferred removed-LocURI revert path; the request retains the removed LocURIs
// keyed by the version they were removed from, and the profile-manager cron enqueues the <Delete> commands (with per-host
// protection) when it re-installs the modified profile.
func testEditProfileDeletesRemovedLocURIs(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	enableWindowsMDMForReconcileTest(ctx, t, ds)

	h1 := test.NewHost(t, ds, "host-edit-1", "10.0.0.3", uuid.NewString(), uuid.NewString(), time.Now(), test.WithPlatform("windows"))
	windowsEnroll(t, ds, h1)

	// installAsVerified marks the profile installed-and-verified on h1 with the checksum of the version it currently has, so the cron
	// sees a content change (modify) and tags the install with that previous checksum.
	installAsVerified := func(t *testing.T, profUUID, profName string, syncML []byte) {
		t.Helper()
		verified := fleet.MDMDeliveryVerified
		checksum := md5.Sum(syncML) // nolint:gosec // checksum for comparison, not security
		require.NoError(t, ds.BulkUpsertMDMWindowsHostProfiles(ctx, []*fleet.MDMWindowsBulkUpsertHostProfilePayload{
			{ProfileUUID: profUUID, ProfileName: profName, HostUUID: h1.UUID, CommandUUID: uuid.NewString(), OperationType: fleet.MDMOperationTypeInstall, Status: &verified, Checksum: checksum[:]},
		}))
	}

	t.Run("removed LocURI generates delete via cron", func(t *testing.T) {
		truncateWindowsProfileTablesOnCleanup(t, ds)

		// Profile with two LocURIs.
		oldSyncML := []byte(`<Atomic><Replace><Item><Target><LocURI>./Device/Keep</LocURI></Target><Data>1</Data></Item></Replace><Replace><Item><Target><LocURI>./Device/Remove</LocURI></Target><Data>1</Data></Item></Replace></Atomic>`)
		prof := &fleet.MDMWindowsConfigProfile{Name: "edit-test", SyncML: oldSyncML}

		require.NoError(t, ds.withTx(ctx, func(tx sqlx.ExtContext) error {
			_, _, err := ds.batchSetMDMWindowsProfilesDB(ctx, tx, nil, []*fleet.MDMWindowsConfigProfile{prof}, nil)
			return err
		}))
		profUUID := windowsProfileUUIDByName(t, ds, "edit-test")

		// Simulate the original version installed on the host.
		installAsVerified(t, profUUID, "edit-test", oldSyncML)

		// Edit profile: remove ./Device/Remove.
		profEdited := &fleet.MDMWindowsConfigProfile{Name: "edit-test", SyncML: []byte(`<Replace><Item><Target><LocURI>./Device/Keep</LocURI></Target><Data>1</Data></Item></Replace>`)}
		require.NoError(t, ds.withTx(ctx, func(tx sqlx.ExtContext) error {
			_, _, err := ds.batchSetMDMWindowsProfilesDB(ctx, tx, nil, []*fleet.MDMWindowsConfigProfile{profEdited}, nil)
			return err
		}))

		// The request itself must NOT have fanned out any command: the work is deferred to the cron.
		require.Empty(t, rawWindowsCommandsForHost(t, ds, h1.UUID), "batch-set must not enqueue commands; the cron does")

		// The prior (pre-edit) version's content is retained, keyed by its checksum, so the cron can diff it against the new content.
		var retained [][]byte
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &retained,
				`SELECT syncml FROM mdm_windows_configuration_profiles_prior_content WHERE profile_uuid = ?`, profUUID)
		})
		require.Len(t, retained, 1)
		require.Equal(t, oldSyncML, retained[0])

		// Run the cron: it re-installs the edited profile AND enqueues the <Delete> for ./Device/Remove.
		require.NoError(t, service.ReconcileWindowsProfiles(ctx, ds, ds.logger, false))

		foundDelete := false
		for _, s := range rawWindowsCommandsForHost(t, ds, h1.UUID) {
			if strings.Contains(s, "<Delete") && strings.Contains(s, "./Device/Remove") {
				foundDelete = true
				assert.NotContains(t, s, "./Device/Keep", "should not delete the kept LocURI")
			}
		}
		assert.True(t, foundDelete, "expected the cron to enqueue a <Delete> command for ./Device/Remove")
	})

	t.Run("shared LocURI not deleted when editing", func(t *testing.T) {
		truncateWindowsProfileTablesOnCleanup(t, ds)

		// Profile A has LocURIs P, Q. Profile B has LocURI Q (shared) and is still desired on the host.
		oldSyncMLA := []byte(`<Replace><Item><Target><LocURI>./Device/P</LocURI></Target><Data>1</Data></Item></Replace><Replace><Item><Target><LocURI>./Device/Q</LocURI></Target><Data>1</Data></Item></Replace>`)
		profA := &fleet.MDMWindowsConfigProfile{Name: "edit-shared-A", SyncML: oldSyncMLA}
		profBShared := &fleet.MDMWindowsConfigProfile{Name: "edit-shared-B", SyncML: []byte(`<Replace><Item><Target><LocURI>./Device/Q</LocURI></Target><Data>2</Data></Item></Replace>`)}

		require.NoError(t, ds.withTx(ctx, func(tx sqlx.ExtContext) error {
			_, _, err := ds.batchSetMDMWindowsProfilesDB(ctx, tx, nil, []*fleet.MDMWindowsConfigProfile{profA, profBShared}, nil)
			return err
		}))
		profAUUID := windowsProfileUUIDByName(t, ds, "edit-shared-A")

		// Simulate profile A installed on the host (B applies but assume not yet installed; it is still desired, which is what protects Q).
		installAsVerified(t, profAUUID, "edit-shared-A", oldSyncMLA)

		// Edit A to remove Q (shared with B), keep only P.
		profAEdited := &fleet.MDMWindowsConfigProfile{Name: "edit-shared-A", SyncML: []byte(`<Replace><Item><Target><LocURI>./Device/P</LocURI></Target><Data>1</Data></Item></Replace>`)}
		require.NoError(t, ds.withTx(ctx, func(tx sqlx.ExtContext) error {
			_, _, err := ds.batchSetMDMWindowsProfilesDB(ctx, tx, nil, []*fleet.MDMWindowsConfigProfile{profAEdited, profBShared}, nil)
			return err
		}))

		// Run the cron and confirm no <Delete> was generated for Q (protected by B, still desired) nor for P (still in edited A).
		require.NoError(t, service.ReconcileWindowsProfiles(ctx, ds, ds.logger, false))

		for _, s := range rawWindowsCommandsForHost(t, ds, h1.UUID) {
			if strings.Contains(s, "<Delete") {
				assert.NotContains(t, s, "./Device/Q", "should NOT delete Q (protected by edit-shared-B)")
				assert.NotContains(t, s, "./Device/P", "should NOT delete P (still in edited profile)")
			}
		}
	})

	t.Run("value-only edit reinstalls without any delete", func(t *testing.T) {
		truncateWindowsProfileTablesOnCleanup(t, ds)

		oldSyncML := []byte(`<Replace><Item><Target><LocURI>./Device/Flip</LocURI></Target><Data>1</Data></Item></Replace>`)
		prof := &fleet.MDMWindowsConfigProfile{Name: "edit-value-only", SyncML: oldSyncML}
		require.NoError(t, ds.withTx(ctx, func(tx sqlx.ExtContext) error {
			_, _, err := ds.batchSetMDMWindowsProfilesDB(ctx, tx, nil, []*fleet.MDMWindowsConfigProfile{prof}, nil)
			return err
		}))
		profUUID := windowsProfileUUIDByName(t, ds, "edit-value-only")
		installAsVerified(t, profUUID, "edit-value-only", oldSyncML)

		// The edit flips the Data value only; the LocURI set is unchanged, so the re-install alone corrects the device.
		profEdited := &fleet.MDMWindowsConfigProfile{Name: "edit-value-only", SyncML: []byte(`<Replace><Item><Target><LocURI>./Device/Flip</LocURI></Target><Data>2</Data></Item></Replace>`)}
		require.NoError(t, ds.withTx(ctx, func(tx sqlx.ExtContext) error {
			_, _, err := ds.batchSetMDMWindowsProfilesDB(ctx, tx, nil, []*fleet.MDMWindowsConfigProfile{profEdited}, nil)
			return err
		}))

		require.NoError(t, service.ReconcileWindowsProfiles(ctx, ds, ds.logger, false))

		foundReinstall := false
		for _, s := range rawWindowsCommandsForHost(t, ds, h1.UUID) {
			require.NotContains(t, s, "<Delete", "a value-only edit must not generate any <Delete>")
			if strings.Contains(s, "./Device/Flip") && strings.Contains(s, "<Data>2</Data>") {
				foundReinstall = true
			}
		}
		require.True(t, foundReinstall, "expected the cron to enqueue the re-install carrying the new value")
	})

	t.Run("scope-prefix respelling is not a removal", func(t *testing.T) {
		truncateWindowsProfileTablesOnCleanup(t, ds)

		// Windows treats "./Device/Vendor/X", "./Vendor/X", "Device/Vendor/X" and "Vendor/X" as the same device-scoped node. v1
		// spells Keep and Shared with the explicit "./Device/" scope and Drop without it; v2 keeps the Keep node under its implicit
		// spelling and drops Shared and Drop. Only Drop may be deleted: Keep was respelled, not removed, and Shared is protected by
		// edit-scope-B, which enforces the same node under yet another spelling.
		oldSyncML := []byte(`<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Keep</LocURI></Target><Data>1</Data></Item></Replace><Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Shared</LocURI></Target><Data>1</Data></Item></Replace><Replace><Item><Target><LocURI>./Vendor/MSFT/Drop</LocURI></Target><Data>1</Data></Item></Replace>`)
		profA := &fleet.MDMWindowsConfigProfile{Name: "edit-scope-A", SyncML: oldSyncML}
		profBShared := &fleet.MDMWindowsConfigProfile{Name: "edit-scope-B", SyncML: []byte(`<Replace><Item><Target><LocURI>Vendor/MSFT/Shared</LocURI></Target><Data>2</Data></Item></Replace>`)}
		require.NoError(t, ds.withTx(ctx, func(tx sqlx.ExtContext) error {
			_, _, err := ds.batchSetMDMWindowsProfilesDB(ctx, tx, nil, []*fleet.MDMWindowsConfigProfile{profA, profBShared}, nil)
			return err
		}))
		profAUUID := windowsProfileUUIDByName(t, ds, "edit-scope-A")
		installAsVerified(t, profAUUID, "edit-scope-A", oldSyncML)

		profAEdited := &fleet.MDMWindowsConfigProfile{Name: "edit-scope-A", SyncML: []byte(`<Replace><Item><Target><LocURI>./Vendor/MSFT/Keep</LocURI></Target><Data>1</Data></Item></Replace>`)}
		require.NoError(t, ds.withTx(ctx, func(tx sqlx.ExtContext) error {
			_, _, err := ds.batchSetMDMWindowsProfilesDB(ctx, tx, nil, []*fleet.MDMWindowsConfigProfile{profAEdited, profBShared}, nil)
			return err
		}))

		require.NoError(t, service.ReconcileWindowsProfiles(ctx, ds, ds.logger, false))

		foundDelete := false
		for _, s := range rawWindowsCommandsForHost(t, ds, h1.UUID) {
			if strings.Contains(s, "<Delete") {
				foundDelete = true
				assert.Contains(t, s, "./Vendor/MSFT/Drop", "Drop is a real removal, sent in its original spelling")
				assert.NotContains(t, s, "Keep", "Keep was respelled, not removed")
				assert.NotContains(t, s, "Shared", "Shared is protected by edit-scope-B under a different spelling")
			}
		}
		assert.True(t, foundDelete, "expected a <Delete> for the dropped LocURI")
	})

	t.Run("host that skipped a version diffs against its own installed version", func(t *testing.T) {
		truncateWindowsProfileTablesOnCleanup(t, ds)

		// v1 has A, B, C. v2 drops B and C. v3 re-adds B. The host stays on v1 the whole time (both edits land before it checks
		// in), so the delete must be diff(v1, live v3) = {C}: B is back in v3 and must survive, A never left. Diffing v1 against
		// v2's retained content instead would wrongly delete B.
		syncMLv1 := []byte(`<Replace><Item><Target><LocURI>./Device/A</LocURI></Target><Data>1</Data></Item></Replace><Replace><Item><Target><LocURI>./Device/B</LocURI></Target><Data>1</Data></Item></Replace><Replace><Item><Target><LocURI>./Device/C</LocURI></Target><Data>1</Data></Item></Replace>`)
		syncMLv2 := []byte(`<Replace><Item><Target><LocURI>./Device/A</LocURI></Target><Data>1</Data></Item></Replace>`)
		syncMLv3 := []byte(`<Replace><Item><Target><LocURI>./Device/A</LocURI></Target><Data>1</Data></Item></Replace><Replace><Item><Target><LocURI>./Device/B</LocURI></Target><Data>1</Data></Item></Replace>`)

		setProfile := func(t *testing.T, syncML []byte) {
			t.Helper()
			prof := &fleet.MDMWindowsConfigProfile{Name: "edit-skip-version", SyncML: syncML}
			require.NoError(t, ds.withTx(ctx, func(tx sqlx.ExtContext) error {
				_, _, err := ds.batchSetMDMWindowsProfilesDB(ctx, tx, nil, []*fleet.MDMWindowsConfigProfile{prof}, nil)
				return err
			}))
		}

		setProfile(t, syncMLv1)
		installAsVerified(t, windowsProfileUUIDByName(t, ds, "edit-skip-version"), "edit-skip-version", syncMLv1)
		setProfile(t, syncMLv2)
		setProfile(t, syncMLv3)

		require.NoError(t, service.ReconcileWindowsProfiles(ctx, ds, ds.logger, false))

		foundDelete := false
		for _, s := range rawWindowsCommandsForHost(t, ds, h1.UUID) {
			if strings.Contains(s, "<Delete") {
				foundDelete = true
				assert.Contains(t, s, "./Device/C", "C was dropped by v2 and never re-added")
				assert.NotContains(t, s, "./Device/B", "B was re-added by v3; deleting it would revert a live setting")
				assert.NotContains(t, s, "./Device/A", "A is present in every version")
			}
		}
		assert.True(t, foundDelete, "expected a <Delete> for ./Device/C")
	})
}

// testWindowsMDMProfilePriorContentRetention covers the unified prior-content retention used by both the delete and edit paths:
// retaining live content keyed by (profile_uuid, checksum), the keyed lookup the cron uses, and the reference-counted GC.
// retainWindowsProfilePriorContentDB is normally called inside batchSetMDMWindowsProfilesDB before content is deleted/overwritten.
func testWindowsMDMProfilePriorContentRetention(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// retain reads from the live table, so create a real profile first, then retain its current content.
	syncMLv1 := []byte(`<Replace><Item><Target><LocURI>./Device/V1</LocURI></Target><Data>1</Data></Item></Replace>`)
	prof := &fleet.MDMWindowsConfigProfile{Name: "prior-content-1", SyncML: syncMLv1}
	require.NoError(t, ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		_, _, err := ds.batchSetMDMWindowsProfilesDB(ctx, tx, nil, []*fleet.MDMWindowsConfigProfile{prof}, nil)
		return err
	}))
	profUUID := windowsProfileUUIDByName(t, ds, "prior-content-1")
	checksumV1 := md5.Sum(syncMLv1) //nolint:gosec // checksum for comparison, not security

	require.NoError(t, ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		return ds.retainWindowsProfilePriorContentDB(ctx, tx, []string{profUUID})
	}))

	// Simulate a second retained version directly (e.g. a later edit retained v1 then v2 was overwritten).
	checksumV2 := make([]byte, 16)
	checksumV2[0] = 0x02
	syncMLv2 := []byte(`<Replace><Item><Target><LocURI>./Device/V2</LocURI></Target><Data>1</Data></Item></Replace>`)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO mdm_windows_configuration_profiles_prior_content (profile_uuid, checksum, syncml) VALUES (?, ?, ?)`,
			profUUID, checksumV2, syncMLv2)
		return err
	})

	// Keyed lookup returns the exact requested versions; a missing key is simply absent.
	got, err := ds.GetWindowsMDMProfilePriorContents(ctx, []fleet.MDMWindowsProfileVersionKey{
		{ProfileUUID: profUUID, Checksum: checksumV1[:]},
		{ProfileUUID: profUUID, Checksum: checksumV2},
		{ProfileUUID: profUUID, Checksum: make([]byte, 16)}, // never stored
	})
	require.NoError(t, err)
	byChecksum := make(map[string][]byte, len(got))
	for _, g := range got {
		require.Equal(t, profUUID, g.ProfileUUID)
		byChecksum[string(g.Checksum)] = g.SyncML
	}
	require.Len(t, byChecksum, 2)
	require.Equal(t, syncMLv1, byChecksum[string(checksumV1[:])])
	require.Equal(t, syncMLv2, byChecksum[string(checksumV2)])

	// Reference-counted GC: a host still on v1 keeps that row; v2 (no host) is collected.
	h := test.NewHost(t, ds, "host-retention", "10.0.0.99", uuid.NewString(), uuid.NewString(), time.Now(), test.WithPlatform("windows"))
	windowsEnroll(t, ds, h)
	verified := fleet.MDMDeliveryVerified
	require.NoError(t, ds.BulkUpsertMDMWindowsHostProfiles(ctx, []*fleet.MDMWindowsBulkUpsertHostProfilePayload{
		{ProfileUUID: profUUID, ProfileName: "prior-content-1", HostUUID: h.UUID, CommandUUID: uuid.NewString(), OperationType: fleet.MDMOperationTypeInstall, Status: &verified, Checksum: checksumV1[:]},
	}))

	require.NoError(t, ds.CleanupWindowsMDMProfilePriorContent(ctx))

	var remaining [][]byte
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(ctx, q, &remaining,
			`SELECT checksum FROM mdm_windows_configuration_profiles_prior_content WHERE profile_uuid = ?`, profUUID)
	})
	require.Equal(t, [][]byte{checksumV1[:]}, remaining, "v1 retained (host still on it), v2 collected")
}

// testBatchDeleteMultipleWindowsProfiles exercises the multi-profile delete path in
// cancelWindowsHostInstallsForDeletedMDMProfiles via a single batchSetMDMWindowsProfilesDB
// call that removes several profiles at once. This hits the CASE-mapped multi-profile
// UPDATE on host_mdm_windows_profiles (one statement, many profiles, one command_uuid
// per profile) and verifies that each profile's rows receive the correct, distinct
// command_uuid.
func testBatchDeleteMultipleWindowsProfiles(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	h1 := test.NewHost(t, ds, "host-multi-del-1", "10.0.0.10", uuid.NewString(), uuid.NewString(), time.Now(), test.WithPlatform("windows"))
	windowsEnroll(t, ds, h1)
	h2 := test.NewHost(t, ds, "host-multi-del-2", "10.0.0.11", uuid.NewString(), uuid.NewString(), time.Now(), test.WithPlatform("windows"))
	windowsEnroll(t, ds, h2)

	// Deleting profiles is async: the cron generates the <Delete> commands. Enable Windows MDM so it does work.
	enableWindowsMDMForReconcileTest(ctx, t, ds)

	profA := &fleet.MDMWindowsConfigProfile{Name: "multi-del-A", SyncML: []byte(`<Replace><Item><Target><LocURI>./Device/A</LocURI></Target><Data>1</Data></Item></Replace>`)}
	profB := &fleet.MDMWindowsConfigProfile{Name: "multi-del-B", SyncML: []byte(`<Replace><Item><Target><LocURI>./Device/B</LocURI></Target><Data>1</Data></Item></Replace>`)}
	profC := &fleet.MDMWindowsConfigProfile{Name: "multi-del-C", SyncML: []byte(`<Replace><Item><Target><LocURI>./Device/C</LocURI></Target><Data>1</Data></Item></Replace>`)}

	err := ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		_, _, err := ds.batchSetMDMWindowsProfilesDB(ctx, tx, nil, []*fleet.MDMWindowsConfigProfile{profA, profB, profC}, nil)
		return err
	})
	require.NoError(t, err)

	profAUUID := windowsProfileUUIDByName(t, ds, "multi-del-A")
	profBUUID := windowsProfileUUIDByName(t, ds, "multi-del-B")
	profCUUID := windowsProfileUUIDByName(t, ds, "multi-del-C")

	// Mark all three profiles as verified-installed on both hosts, so phase-2
	// cleanup has to generate <Delete> commands and flip the rows to remove+pending.
	installWindowsProfilesAsVerified(t, ds,
		[]string{h1.UUID, h2.UUID},
		[]string{profAUUID, profBUUID, profCUUID})

	// Delete ALL THREE profiles in a single batch-set call by passing an empty new set.
	// This drives cancelWindowsHostInstallsForDeletedMDMProfiles with >1 profile, which
	// is precisely the code path the new multi-profile batched UPDATE targets.
	err = ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		_, _, err := ds.batchSetMDMWindowsProfilesDB(ctx, tx, nil, []*fleet.MDMWindowsConfigProfile{}, nil)
		return err
	})
	require.NoError(t, err)

	// Drive the cron: it classifies each deleted profile's verified rows as removes and enqueues a distinct <Delete> per profile.
	require.NoError(t, service.ReconcileWindowsProfiles(ctx, ds, ds.logger, false))

	// 2 hosts × 3 profiles = 6 rows, each flipped to remove+pending with a
	// non-empty command_uuid and empty detail.
	type row struct {
		OperationType string `db:"operation_type"`
		Status        string `db:"status"`
		Detail        string `db:"detail"`
		CommandUUID   string `db:"command_uuid"`
	}
	var rows []row
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(ctx, q, &rows,
			`SELECT operation_type, status, detail, command_uuid
			 FROM host_mdm_windows_profiles
			 WHERE host_uuid IN (?, ?)
			 ORDER BY host_uuid, profile_uuid`, h1.UUID, h2.UUID)
	})
	require.Len(t, rows, 6)
	for _, r := range rows {
		assert.Equal(t, string(fleet.MDMOperationTypeRemove), r.OperationType)
		assert.Equal(t, string(fleet.MDMDeliveryPending), r.Status)
		assert.Empty(t, r.Detail)
		assert.NotEmpty(t, r.CommandUUID)
	}

	// For every (host, profile), follow the command_uuid on the flipped row
	// through to windows_mdm_commands and assert the raw SyncML targets THAT
	// profile's specific LocURI. This catches CASE mis-assignment (profA's
	// command_uuid cross-wired to profB's Delete command) and an unintended
	// ELSE-clause fire (command_uuid unchanged, not in windows_mdm_commands).
	profLocURIs := map[string]string{
		profAUUID: "./Device/A",
		profBUUID: "./Device/B",
		profCUUID: "./Device/C",
	}
	for _, hUUID := range []string{h1.UUID, h2.UUID} {
		for profUUID, wantLocURI := range profLocURIs {
			raw := rawWindowsDeleteCommandForHostProfile(t, ds, hUUID, profUUID)
			require.NotEmpty(t, raw, "host %s profile %s: no Delete command queued", hUUID, profUUID)
			assert.Contains(t, string(raw), wantLocURI,
				"host %s profile %s: command should target %s, not another profile's LocURI",
				hUUID, profUUID, wantLocURI)
		}
	}
}

// testDeleteWindowsProfileByTeamAndNameRetainsContent covers the DeleteMDMWindowsConfigProfileByTeamAndName entry point (used by the
// EE OS-updates settings flow), which is the one delete path not exercised by the other delete tests. It asserts the same async
// contract as the rest: the profile's content is retained in the pending-delete table, and the cron then builds a <Delete> from it.
func testDeleteWindowsProfileByTeamAndNameRetainsContent(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	h := test.NewHost(t, ds, "host-byname-del", "10.0.0.20", uuid.NewString(), uuid.NewString(), time.Now(), test.WithPlatform("windows"))
	windowsEnroll(t, ds, h)

	// Deleting profiles is async: the cron generates the <Delete> command. Enable Windows MDM so it does work.
	enableWindowsMDMForReconcileTest(ctx, t, ds)

	const profName = "by-team-and-name-del"
	prof := &fleet.MDMWindowsConfigProfile{
		Name:   profName,
		SyncML: []byte(`<Replace><Item><Target><LocURI>./Device/TN</LocURI></Target><Data>1</Data></Item></Replace>`),
	}
	require.NoError(t, ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		_, _, err := ds.batchSetMDMWindowsProfilesDB(ctx, tx, nil, []*fleet.MDMWindowsConfigProfile{prof}, nil)
		return err
	}))
	profUUID := windowsProfileUUIDByName(t, ds, profName)

	// Mark the profile as verified-installed so the reconciler classifies its surviving row as a remove after the delete.
	installWindowsProfilesAsVerified(t, ds, []string{h.UUID}, []string{profUUID})

	// Delete via the team+name entry point (no-team => nil teamID).
	require.NoError(t, ds.DeleteMDMWindowsConfigProfileByTeamAndName(ctx, nil, profName))

	// The definition row is gone, but its content must have been retained so the cron can still build the <Delete>.
	var retained []byte
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &retained,
			`SELECT syncml FROM mdm_windows_configuration_profiles_prior_content WHERE profile_uuid = ?`, profUUID)
	})
	require.Contains(t, string(retained), "./Device/TN", "deleted profile content should be retained for the reconciler")

	// Drive the cron: it flips the surviving row to remove+pending and enqueues a <Delete> built from the retained content.
	require.NoError(t, service.ReconcileWindowsProfiles(ctx, ds, ds.logger, false))

	raw := rawWindowsDeleteCommandForHostProfile(t, ds, h.UUID, profUUID)
	require.NotEmpty(t, raw, "host should have a queued <Delete> after the team+name delete")
	assert.Contains(t, string(raw), "./Device/TN", "delete command should target the deleted profile's LocURI")
}

// testMDMWindowsUnenrollCleansUpProfiles verifies that pending profile rows are cleaned up when a
// Windows host unenrolls from MDM (issue #42427, scenario B).
func testMDMWindowsUnenrollCleansUpProfiles(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// create a Windows host and enroll it
	host := test.NewHost(t, ds, "win-unenroll", "10.0.0.1", "win-key", "win-unenroll-uuid", time.Now())
	host.Platform = "windows"
	require.NoError(t, ds.UpdateHost(ctx, host))
	deviceID := windowsEnroll(t, ds, host)

	// create a Windows profile and set it as pending install on the host
	profUUID := InsertWindowsProfileForTest(t, ds, 0)

	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO host_mdm_windows_profiles
				(host_uuid, status, operation_type, command_uuid, profile_name, checksum, profile_uuid)
			VALUES (?, ?, ?, ?, ?, UNHEX(MD5('test')), ?)`,
			host.UUID, fleet.MDMDeliveryPending, fleet.MDMOperationTypeInstall, uuid.NewString(), "TestProfile", profUUID)
		return err
	})

	// verify the profile row exists
	winProfs, err := ds.GetHostMDMWindowsProfiles(ctx, host.UUID)
	require.NoError(t, err)
	require.Len(t, winProfs, 1)
	require.Equal(t, profUUID, winProfs[0].ProfileUUID)

	// unenroll the device
	err = ds.MDMWindowsDeleteEnrolledDeviceWithDeviceID(ctx, deviceID)
	require.NoError(t, err)

	// verify the profile row has been cleaned up
	winProfs, err = ds.GetHostMDMWindowsProfiles(ctx, host.UUID)
	require.NoError(t, err)
	require.Empty(t, winProfs)
}

// testWindowsMDMGlobalDisableBlocksReconciler exercises Windows fix for issue #42427:
// The reconciler's host_mdm.enrolled = 1 join ensures that once a host genuinely unenrolls (via the orbit-driven flow,
// or because osquery reports the registry has no MDM), the reconciler skips it, preventing stale pending rows from
// being recreated after Windows MDM is re-enabled.
func testWindowsMDMGlobalDisableBlocksReconciler(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	host := test.NewHost(t, ds, "win-disable", "10.0.0.50", "win-disable-key", "win-disable-uuid", time.Now())
	host.Platform = "windows"
	require.NoError(t, ds.UpdateHost(ctx, host))
	windowsEnroll(t, ds, host)

	profUUID := InsertWindowsProfileForTest(t, ds, 0)

	// Reconciler should see this host as needing the profile installed.
	toInstall, _ := windowsReconcileDeltasForTest(t, ds)
	var foundBefore bool
	for _, p := range toInstall {
		if p.HostUUID == host.UUID && p.ProfileUUID == profUUID {
			foundBefore = true
			break
		}
	}
	require.True(t, foundBefore, "reconciler must see host before global disable")

	// Globally disable Windows MDM.
	require.NoError(t, ds.CleanupAllHostMDMProfilesForPlatform(ctx, "windows"))

	// mdm_windows_enrollments row must remain: the device is still enrolled at the OS level until it processes an
	// unenrollment alert, and isWindowsHostConnectedToFleetMDM needs this row + host_mdm.enrolled = 1 for orbit to be
	// able to send the programmatic-unenrollment notification.
	var enrollmentCount int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &enrollmentCount,
			`SELECT COUNT(*) FROM mdm_windows_enrollments WHERE host_uuid = ?`, host.UUID)
	})
	require.Equal(t, 1, enrollmentCount, "mdm_windows_enrollments row must remain after global disable")

	// host_mdm.enrolled must NOT be touched by CleanupAllHostMDMProfilesForPlatform.
	// Flipping it would break orbit's programmatic-unenrollment notification.
	var hostMDMEnrolled bool
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &hostMDMEnrolled,
			`SELECT enrolled FROM host_mdm WHERE host_id = ?`, host.ID)
	})
	require.True(t, hostMDMEnrolled,
		"host_mdm.enrolled must be preserved so orbit can issue the programmatic-unenrollment notification")

	// The host_mdm_windows_profiles rows must be gone.
	winProfs, err := ds.GetHostMDMWindowsProfiles(ctx, host.UUID)
	require.NoError(t, err)
	require.Empty(t, winProfs, "host_mdm_windows_profiles must be empty after global disable")

	// Simulate the orbit-driven unenroll completing: osquery reports the registry no longer has MDM, so
	// host_mdm.enrolled flips to 0.
	require.NoError(t, ds.SetOrUpdateMDMData(ctx, host.ID,
		false, // is_server
		false, // enrolled - device has unenrolled
		"", false, "", "", fleet.PersonalEnrollmentTypeNone))

	toInstall, _ = windowsReconcileDeltasForTest(t, ds)
	for _, p := range toInstall {
		if p.HostUUID == host.UUID {
			t.Fatalf("reconciler must not return host %s after device unenrolled, got profile %s",
				host.UUID, p.ProfileUUID)
		}
	}

	// If osquery later reports the device IS back on Fleet MDM (e.g., it re-enrolled after Windows MDM was turned back
	// on), the reconciler must resume for that host.
	require.NoError(t, ds.SetOrUpdateMDMData(ctx, host.ID, false, true,
		"https://example.com", false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone))

	toInstall, _ = windowsReconcileDeltasForTest(t, ds)
	var foundAfter bool
	for _, p := range toInstall {
		if p.HostUUID == host.UUID && p.ProfileUUID == profUUID {
			foundAfter = true
			break
		}
	}
	require.True(t, foundAfter, "reconciler must resume for host after osquery confirms it is enrolled again")
}

// testMDMWindowsProfilesToRemoveSkipsOrphanedHosts verifies that the reconcile snapshot+compute path does not produce removals
// for hosts whose mdm_windows_enrollments row has been deleted (issue #44369).
func testMDMWindowsProfilesToRemoveSkipsOrphanedHosts(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Create two Windows hosts and enroll both.
	host1 := test.NewHost(t, ds, "win-orphan1", "10.0.0.1", "k1", "uuid-orphan1", time.Now())
	host1.Platform = "windows"
	require.NoError(t, ds.UpdateHost(ctx, host1))
	windowsEnroll(t, ds, host1)

	host2 := test.NewHost(t, ds, "win-orphan2", "10.0.0.2", "k2", "uuid-orphan2", time.Now())
	host2.Platform = "windows"
	require.NoError(t, ds.UpdateHost(ctx, host2))
	windowsEnroll(t, ds, host2)

	// Create a global profile and mark it as installed+verified on both hosts.
	profUUID := InsertWindowsProfileForTest(t, ds, 0)
	installWindowsProfilesAsVerified(t, ds, []string{host1.UUID, host2.UUID}, []string{profUUID})

	// Delete the profile definition via raw SQL so that host_mdm_windows_profiles
	// rows become orphaned removal candidates (bypassing the cascade cleanup in
	// DeleteMDMWindowsConfigProfile).
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `DELETE FROM mdm_windows_configuration_profiles WHERE profile_uuid = ?`, profUUID)
		return err
	})

	// Sanity check: both hosts should be removal candidates while enrolled.
	_, toRemove := windowsReconcileDeltasForTest(t, ds)
	require.Len(t, toRemove, 2)

	// Now delete host1's enrollment to simulate the orphan condition.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `DELETE FROM mdm_windows_enrollments WHERE host_uuid = ?`, host1.UUID)
		return err
	})

	// Only host2 (still enrolled) should be returned; host1 is orphaned (the snapshot's host listing
	// only walks enrolled hosts, so the orphaned row is never considered for removal).
	_, toRemove = windowsReconcileDeltasForTest(t, ds)
	require.Len(t, toRemove, 1)
	require.Equal(t, host2.UUID, toRemove[0].HostUUID)
}

// testMDMWindowsInsertCommandSkipsUnenrolledHosts verifies that
// MDMWindowsInsertCommandAndUpsertHostProfilesForHosts gracefully skips hosts
// without an enrollment instead of failing the batch (issue #44369).
func testMDMWindowsInsertCommandSkipsUnenrolledHosts(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Create and enroll two devices.
	d1 := &fleet.MDMWindowsEnrolledDevice{
		MDMDeviceID:            uuid.New().String(),
		MDMHardwareID:          uuid.New().String() + uuid.New().String(),
		MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
		MDMDeviceType:          "CIMClient_Windows",
		MDMDeviceName:          "DESKTOP-1C3ARC1",
		MDMEnrollType:          "ProgrammaticEnrollment",
		MDMEnrollUserID:        "",
		MDMEnrollProtoVersion:  "5.0",
		MDMEnrollClientVersion: "10.0.19045.2965",
		MDMNotInOOBE:           false,
		HostUUID:               uuid.NewString(),
	}
	d2 := &fleet.MDMWindowsEnrolledDevice{
		MDMDeviceID:            uuid.New().String(),
		MDMHardwareID:          uuid.New().String() + uuid.New().String(),
		MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
		MDMDeviceType:          "CIMClient_Windows",
		MDMDeviceName:          "DESKTOP-2C3ARC2",
		MDMEnrollType:          "ProgrammaticEnrollment",
		MDMEnrollUserID:        "",
		MDMEnrollProtoVersion:  "5.0",
		MDMEnrollClientVersion: "10.0.19045.2965",
		MDMNotInOOBE:           false,
		HostUUID:               uuid.NewString(),
	}
	require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, d1))
	require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, d2))

	d1EnrollID := mdmWindowsEnrollmentIDByHardwareID(ctx, t, ds, d1.MDMHardwareID)

	// Delete d2's enrollment to simulate an orphan.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `DELETE FROM mdm_windows_enrollments WHERE host_uuid = ?`, d2.HostUUID)
		return err
	})

	profUUID := InsertWindowsProfileForTest(t, ds, 0)
	cmdUUID := uuid.NewString()
	cmd := &fleet.MDMWindowsCommand{
		CommandUUID:  cmdUUID,
		RawCommand:   []byte("<Exec></Exec>"),
		TargetLocURI: "./test/uri",
	}
	payload := []*fleet.MDMWindowsBulkUpsertHostProfilePayload{
		{
			ProfileUUID:   profUUID,
			ProfileName:   "prof1",
			HostUUID:      d1.HostUUID,
			CommandUUID:   cmdUUID,
			OperationType: fleet.MDMOperationTypeInstall,
			Status:        &fleet.MDMDeliveryPending,
			Checksum:      []byte("checksum1"),
		},
		{
			ProfileUUID:   profUUID,
			ProfileName:   "prof1",
			HostUUID:      d2.HostUUID,
			CommandUUID:   cmdUUID,
			OperationType: fleet.MDMOperationTypeInstall,
			Status:        &fleet.MDMDeliveryPending,
			Checksum:      []byte("checksum2"),
		},
	}

	// Should succeed — d2 is skipped, d1 is processed.
	err := ds.MDMWindowsInsertCommandAndUpsertHostProfilesForHosts(ctx, []string{d1.HostUUID, d2.HostUUID}, cmd, payload)
	require.NoError(t, err)

	// d1 (enrolled) should have a queued command.
	cmds, err := ds.MDMWindowsGetPendingCommands(ctx, d1EnrollID)
	require.NoError(t, err)
	require.Len(t, cmds, 1)

	// There should be exactly 1 command queue entry (d1 only); d2 was
	// silently skipped by the INSERT ... SELECT because its enrollment
	// no longer exists.
	var queueCount int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &queueCount,
			`SELECT COUNT(*) FROM windows_mdm_command_queue WHERE command_uuid = ?`, cmdUUID)
	})
	require.Equal(t, 1, queueCount)

	// Both hosts get profile rows upserted — d2's profile row is intentionally kept. It's harmless dead data: the reconcile snapshot
	// only walks hosts with an active enrollment, so the row is never selected for removal on later cron cycles.
	var profileCount int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &profileCount,
			`SELECT COUNT(*) FROM host_mdm_windows_profiles WHERE command_uuid = ?`, cmdUUID)
	})
	require.Equal(t, 2, profileCount)
}

func testCleanupWindowsMDMCommandQueue(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	dev := createEnrolledDevice(t, ds)

	// Insert two commands queued for the device.
	cmd1 := &fleet.MDMWindowsCommand{
		CommandUUID:  uuid.NewString(),
		RawCommand:   []byte(`<Atomic><CmdID>` + uuid.NewString() + `</CmdID></Atomic>`),
		TargetLocURI: "./Device/Test1",
	}
	cmd2 := &fleet.MDMWindowsCommand{
		CommandUUID:  uuid.NewString(),
		RawCommand:   []byte(`<Atomic><CmdID>` + uuid.NewString() + `</CmdID></Atomic>`),
		TargetLocURI: "./Device/Test2",
	}
	cmd3 := &fleet.MDMWindowsCommand{
		CommandUUID:  uuid.NewString(),
		RawCommand:   []byte(`<Atomic><CmdID>` + uuid.NewString() + `</CmdID></Atomic>`),
		TargetLocURI: "./Device/Test3",
	}
	err := insertWindowsMDMCommandForEnrollments(t, ds, cmd1, dev)
	require.NoError(t, err)
	err = insertWindowsMDMCommandForEnrollments(t, ds, cmd2, dev)
	require.NoError(t, err)
	err = insertWindowsMDMCommandForEnrollments(t, ds, cmd3, dev)
	require.NoError(t, err)

	// All three should be in the queue.
	var count int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &count, "SELECT COUNT(*) FROM windows_mdm_command_queue WHERE enrollment_id = ?", dev.ID)
	})
	require.Equal(t, 3, count)

	// Insert a response row (required FK for command results).
	compressedSyncML, err := compressWindowsMDMResponse([]byte("<SyncML/>"))
	require.NoError(t, err)
	var responseID int64
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		res, err := q.ExecContext(ctx, `INSERT INTO windows_mdm_responses (enrollment_id, raw_response_gz) VALUES (?, ?)`, dev.ID, compressedSyncML)
		if err != nil {
			return err
		}
		responseID, err = res.LastInsertId()
		if err != nil {
			return err
		}
		return nil
	})

	// Insert a result for cmd1 acked >1 hour ago (eligible for GC). The ack transaction stamps acked_at alongside the
	// results insert (soft dequeue), so the direct-SQL setup mirrors both writes.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `
			INSERT INTO windows_mdm_command_results (enrollment_id, command_uuid, raw_result, status_code, response_id, created_at)
			VALUES (?, ?, '<Status/>', '200', ?, NOW() - INTERVAL 2 HOUR)`,
			dev.ID, cmd1.CommandUUID, responseID)
		if err != nil {
			return err
		}
		_, err = q.ExecContext(ctx, `UPDATE windows_mdm_command_queue SET acked_at = NOW() - INTERVAL 2 HOUR WHERE enrollment_id = ? AND command_uuid = ?`,
			dev.ID, cmd1.CommandUUID)
		return err
	})

	// Insert a result for cmd2 acked just now (not yet eligible for GC).
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `
			INSERT INTO windows_mdm_command_results (enrollment_id, command_uuid, raw_result, status_code, response_id, created_at)
			VALUES (?, ?, '<Status/>', '200', ?, NOW())`,
			dev.ID, cmd2.CommandUUID, responseID)
		if err != nil {
			return err
		}
		_, err = q.ExecContext(ctx, `UPDATE windows_mdm_command_queue SET acked_at = NOW() WHERE enrollment_id = ? AND command_uuid = ?`,
			dev.ID, cmd2.CommandUUID)
		return err
	})

	// Run cleanup.
	err = ds.CleanupWindowsMDMCommandQueue(ctx)
	require.NoError(t, err)

	// cmd1's queue row should be deleted (result is >1 hour old).
	var cmd1Count int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &cmd1Count, "SELECT COUNT(*) FROM windows_mdm_command_queue WHERE enrollment_id = ? AND command_uuid = ?",
			dev.ID, cmd1.CommandUUID)
	})
	assert.Equal(t, 0, cmd1Count, "Queue row for cmd1 should be cleaned up (result >1 hour old)")

	// cmd2's queue row should still exist (result is recent).
	var cmd2Count int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &cmd2Count, "SELECT COUNT(*) FROM windows_mdm_command_queue WHERE enrollment_id = ? AND command_uuid = ?",
			dev.ID, cmd2.CommandUUID)
	})
	assert.Equal(t, 1, cmd2Count, "Queue row for cmd2 should remain (result <1 hour old)")

	// cmd3's queue row should still exist (no result at all — still pending).
	var cmd3Count int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &cmd3Count, "SELECT COUNT(*) FROM windows_mdm_command_queue WHERE enrollment_id = ? AND command_uuid = ?",
			dev.ID, cmd3.CommandUUID)
	})
	assert.Equal(t, 1, cmd3Count, "Queue row for cmd3 should remain (pending, no result)")
}

func testCleanupStaleMDMWindowsEnrollments(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	newEnrollment := func(hostUUID string) *fleet.MDMWindowsEnrolledDevice {
		d := &fleet.MDMWindowsEnrolledDevice{
			MDMDeviceID:            uuid.NewString(),
			MDMHardwareID:          uuid.NewString() + uuid.NewString(),
			MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
			MDMDeviceType:          "CIMClient_Windows",
			MDMDeviceName:          "DESKTOP-1C3ARC1",
			MDMEnrollType:          "ProgrammaticEnrollment",
			MDMEnrollProtoVersion:  "5.0",
			MDMEnrollClientVersion: "10.0.19045.2965",
			HostUUID:               hostUUID,
		}
		require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, d))
		d.ID = mdmWindowsEnrollmentIDByHardwareID(ctx, t, ds, d.MDMHardwareID)
		return d
	}
	// Set directly: the columns default to NOW() and updated_at auto-updates.
	setTimes := func(id uint, createdAt, updatedAt time.Time) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE mdm_windows_enrollments SET created_at = ?, updated_at = ? WHERE id = ?`, createdAt, updatedAt, id)
			return err
		})
	}
	enrollmentExists := func(id uint) bool {
		var n int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &n, `SELECT COUNT(*) FROM mdm_windows_enrollments WHERE id = ?`, id)
		})
		return n == 1
	}

	now := time.Now().UTC()
	old := now.Add(-48 * time.Hour)
	recent := now.Add(-1 * time.Hour)
	cutoff := now.Add(-24 * time.Hour)

	host := test.NewHost(t, ds, "win-live", "10.0.0.1", uuid.NewString(), uuid.NewString(), now, test.WithPlatform("windows"))

	// Linked to a live host: never deleted.
	linkedOld := newEnrollment(host.UUID)
	setTimes(linkedOld.ID, old, old)

	// Orphaned and old: deleted, queued command cascades. Enqueue before
	// backdating since flipping has_pending_commands bumps updated_at.
	orphanOld := newEnrollment(uuid.NewString())
	cmd := &fleet.MDMWindowsCommand{
		CommandUUID:  uuid.NewString(),
		RawCommand:   []byte(`<Atomic><CmdID>` + uuid.NewString() + `</CmdID></Atomic>`),
		TargetLocURI: "./Device/Test",
	}
	require.NoError(t, insertWindowsMDMCommandForEnrollments(t, ds, cmd, orphanOld))
	setTimes(orphanOld.ID, old, old)

	// Orphaned but recent: kept, the device may still relink.
	orphanRecent := newEnrollment(uuid.NewString())
	setTimes(orphanRecent.ID, recent, recent)

	// Never linked (empty host_uuid) and old: deleted.
	unlinkedOld := newEnrollment("")
	setTimes(unlinkedOld.ID, old, old)

	// Never linked but recent: kept, osquery may not have linked it yet.
	unlinkedRecent := newEnrollment("")
	setTimes(unlinkedRecent.ID, recent, recent)

	// Superseded: the older of two enrollments for a live host is deleted, the
	// newer one is kept even though it is also older than the cutoff.
	host2 := test.NewHost(t, ds, "win-reenrolled", "10.0.0.2", uuid.NewString(), uuid.NewString(), now, test.WithPlatform("windows"))
	supersededOld := newEnrollment(host2.UUID)
	setTimes(supersededOld.ID, old.Add(-time.Hour), old)
	supersedingOld := newEnrollment(host2.UUID)
	setTimes(supersedingOld.ID, old, old)

	// Superseded but recently updated: kept until it ages out.
	host3 := test.NewHost(t, ds, "win-reenrolled-recent", "10.0.0.3", uuid.NewString(), uuid.NewString(), now, test.WithPlatform("windows"))
	supersededRecent := newEnrollment(host3.UUID)
	setTimes(supersededRecent.ID, old, recent)
	supersedingRecent := newEnrollment(host3.UUID)
	setTimes(supersedingRecent.ID, recent, recent)

	deleted, err := ds.CleanupStaleMDMWindowsEnrollments(ctx, cutoff)
	require.NoError(t, err)
	require.EqualValues(t, 3, deleted)

	assert.True(t, enrollmentExists(linkedOld.ID), "linked to a live host")
	assert.False(t, enrollmentExists(orphanOld.ID), "orphaned and old")
	assert.True(t, enrollmentExists(orphanRecent.ID), "orphaned but recent")
	assert.False(t, enrollmentExists(unlinkedOld.ID), "never linked and old")
	assert.True(t, enrollmentExists(unlinkedRecent.ID), "never linked but recent")
	assert.False(t, enrollmentExists(supersededOld.ID), "superseded and old")
	assert.True(t, enrollmentExists(supersedingOld.ID), "newest enrollment for its host")
	assert.True(t, enrollmentExists(supersededRecent.ID), "superseded but recent")
	assert.True(t, enrollmentExists(supersedingRecent.ID), "newest enrollment for its host")

	var queued int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &queued, `SELECT COUNT(*) FROM windows_mdm_command_queue WHERE enrollment_id = ?`, orphanOld.ID)
	})
	assert.Equal(t, 0, queued, "queued commands cascade with the enrollment")

	// Idempotent: a second pass finds nothing.
	deleted, err = ds.CleanupStaleMDMWindowsEnrollments(ctx, cutoff)
	require.NoError(t, err)
	require.Zero(t, deleted)

	// Batching: a live enrollment sits between stale orphans so the id cursor
	// has to skip a kept row; the batch size and cap cannot cover them in one
	// pass.
	host4 := test.NewHost(t, ds, "win-live-2", "10.0.0.4", uuid.NewString(), uuid.NewString(), now, test.WithPlatform("windows"))
	staleIDs := make([]uint, 0, 5)
	addStale := func() {
		d := newEnrollment(uuid.NewString())
		setTimes(d.ID, old, old)
		staleIDs = append(staleIDs, d.ID)
	}
	addStale()
	addStale()
	keep := newEnrollment(host4.UUID)
	setTimes(keep.ID, old, old)
	addStale()
	addStale()
	addStale()
	deleted, err = cleanupStaleMDMWindowsEnrollmentsDB(ctx, ds, cutoff, 2, 1)
	require.NoError(t, err)
	require.EqualValues(t, 2, deleted, "one batch of two, then the cap stops the run")
	assert.False(t, enrollmentExists(staleIDs[0]))
	assert.False(t, enrollmentExists(staleIDs[1]))
	assert.True(t, enrollmentExists(staleIDs[2]), "left for the next run")

	deleted, err = cleanupStaleMDMWindowsEnrollmentsDB(ctx, ds, cutoff, 2, 10)
	require.NoError(t, err)
	require.EqualValues(t, 3, deleted, "remaining stale rows drain across batches")
	for _, id := range staleIDs {
		assert.False(t, enrollmentExists(id))
	}
	assert.True(t, enrollmentExists(keep.ID), "live enrollment skipped by the cursor")
	assert.True(t, enrollmentExists(linkedOld.ID))

	// Relinking between the id selection and the delete bumps updated_at, so
	// the row must survive.
	relinked := newEnrollment(uuid.NewString())
	setTimes(relinked.ID, old, old)
	gone := newEnrollment(uuid.NewString())
	setTimes(gone.ID, old, old)
	host5 := test.NewHost(t, ds, "win-relinked", "10.0.0.5", uuid.NewString(), uuid.NewString(), now, test.WithPlatform("windows"))
	_, err = ds.UpdateMDMWindowsEnrollmentsHostUUID(ctx, host5.ID, host5.UUID, relinked.MDMDeviceID)
	require.NoError(t, err)
	deleted, err = deleteStaleMDMWindowsEnrollmentsByIDs(ctx, ds.writer(ctx), []uint{relinked.ID, gone.ID}, cutoff)
	require.NoError(t, err)
	require.EqualValues(t, 1, deleted)
	assert.True(t, enrollmentExists(relinked.ID), "relinked between select and delete")
	assert.False(t, enrollmentExists(gone.ID))

	// Recreating the host with the same UUID makes the relink a no-op, so
	// updated_at stays old; the delete must re-check the host itself.
	recreated := newEnrollment(uuid.NewString())
	setTimes(recreated.ID, old, old)
	recreatedHost := test.NewHost(t, ds, "win-recreated", "10.0.0.6", uuid.NewString(), recreated.HostUUID, now, test.WithPlatform("windows"))
	_, err = ds.UpdateMDMWindowsEnrollmentsHostUUID(ctx, recreatedHost.ID, recreated.HostUUID, recreated.MDMDeviceID)
	require.NoError(t, err)
	deleted, err = deleteStaleMDMWindowsEnrollmentsByIDs(ctx, ds.writer(ctx), []uint{recreated.ID}, cutoff)
	require.NoError(t, err)
	require.Zero(t, deleted)
	assert.True(t, enrollmentExists(recreated.ID), "host recreated between select and delete")

	// Deleting the newer enrollment after selection makes the older one current
	// again, so it must survive too.
	host6 := test.NewHost(t, ds, "win-reenrolled-then-reverted", "10.0.0.7", uuid.NewString(), uuid.NewString(), now, test.WithPlatform("windows"))
	older := newEnrollment(host6.UUID)
	setTimes(older.ID, old.Add(-time.Hour), old)
	newer := newEnrollment(host6.UUID)
	setTimes(newer.ID, old, old)
	require.NoError(t, ds.MDMWindowsDeleteEnrolledDeviceWithDeviceID(ctx, newer.MDMDeviceID))
	deleted, err = deleteStaleMDMWindowsEnrollmentsByIDs(ctx, ds.writer(ctx), []uint{older.ID}, cutoff)
	require.NoError(t, err)
	require.Zero(t, deleted)
	assert.True(t, enrollmentExists(older.ID), "newer enrollment removed between select and delete")
}

func testCleanupMDMWindowsCommandHistory(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	now := time.Now().UTC()
	old := now.Add(-48 * time.Hour)
	// Two hours, not one: the queue GC drops acked rows older than an hour,
	// and the ack helper relies on that.
	recent := now.Add(-2 * time.Hour)
	cutoff := now.Add(-24 * time.Hour)

	// Two enrolled devices with hosts, so a command fanned out to both (the
	// profile install shape) can have one stale and one live result.
	devA := createEnrolledDevice(t, ds)
	hostA := test.NewHost(t, ds, "win-a", "10.0.0.1", uuid.NewString(), devA.HostUUID, now, test.WithPlatform("windows"))
	devB := createEnrolledDevice(t, ds)
	test.NewHost(t, ds, "win-b", "10.0.0.2", uuid.NewString(), devB.HostUUID, now, test.WithPlatform("windows"))

	newCommand := func() *fleet.MDMWindowsCommand {
		return &fleet.MDMWindowsCommand{
			CommandUUID:  uuid.NewString(),
			RawCommand:   []byte(`<Atomic><CmdID>` + uuid.NewString() + `</CmdID></Atomic>`),
			TargetLocURI: "./Device/Test",
		}
	}
	// The insert paths stamp created_at with NOW() and the sweep keys on it.
	backdateCommand := func(cmd *fleet.MDMWindowsCommand, createdAt time.Time) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE windows_mdm_commands SET created_at = ? WHERE command_uuid = ?`, createdAt, cmd.CommandUUID)
			return err
		})
	}
	enqueue := func(createdAt time.Time, devs ...*fleet.MDMWindowsEnrolledDevice) *fleet.MDMWindowsCommand {
		cmd := newCommand()
		require.NoError(t, insertWindowsMDMCommandForEnrollments(t, ds, cmd, devs...))
		backdateCommand(cmd, createdAt)
		return cmd
	}
	// ack runs the real check-in path, then backdates what it wrote and lets
	// the queue GC drop the acked row the way it would an hour later.
	ack := func(dev *fleet.MDMWindowsEnrolledDevice, cmd *fleet.MDMWindowsCommand, at time.Time) int64 {
		_, err := ds.MDMWindowsSaveResponse(ctx, dev, createResponseAsEnrichedSyncML(t, dev, []enrichResponseEntry{
			{Type: "Atomic", StatusCode: 200, UUID: cmd.CommandUUID},
		}), nil)
		require.NoError(t, err)
		var responseID int64
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			if err := sqlx.GetContext(ctx, q, &responseID,
				`SELECT response_id FROM windows_mdm_command_results WHERE enrollment_id = ? AND command_uuid = ?`,
				dev.ID, cmd.CommandUUID); err != nil {
				return err
			}
			if _, err := q.ExecContext(ctx, `UPDATE windows_mdm_responses SET created_at = ? WHERE id = ?`, at, responseID); err != nil {
				return err
			}
			if _, err := q.ExecContext(ctx,
				`UPDATE windows_mdm_command_results SET created_at = ?, updated_at = ? WHERE enrollment_id = ? AND command_uuid = ?`,
				at, at, dev.ID, cmd.CommandUUID); err != nil {
				return err
			}
			_, err := q.ExecContext(ctx, `UPDATE windows_mdm_command_queue SET acked_at = ? WHERE enrollment_id = ? AND command_uuid = ?`,
				at, dev.ID, cmd.CommandUUID)
			return err
		})
		require.NoError(t, ds.CleanupWindowsMDMCommandQueue(ctx))
		return responseID
	}
	count := func(stmt string, args ...any) int {
		var n int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &n, stmt, args...)
		})
		return n
	}
	commandExists := func(cmd *fleet.MDMWindowsCommand) bool {
		return count(`SELECT COUNT(*) FROM windows_mdm_commands WHERE command_uuid = ?`, cmd.CommandUUID) == 1
	}
	resultExists := func(dev *fleet.MDMWindowsEnrolledDevice, cmd *fleet.MDMWindowsCommand) bool {
		return count(`SELECT COUNT(*) FROM windows_mdm_command_results WHERE enrollment_id = ? AND command_uuid = ?`,
			dev.ID, cmd.CommandUUID) == 1
	}
	responseExists := func(id int64) bool {
		return count(`SELECT COUNT(*) FROM windows_mdm_responses WHERE id = ?`, id) == 1
	}

	// Acknowledged before the cutoff: the whole chain goes.
	oldAcked := enqueue(old, devA)
	oldAckedResponse := ack(devA, oldAcked, old)

	// Acknowledged after the cutoff: kept.
	recentAcked := enqueue(recent, devA)
	recentAckedResponse := ack(devA, recentAcked, recent)

	// Old but still queued: the command is pending, so it stays no matter its age.
	oldPending := enqueue(old, devA)

	// Old response whose result the device re-acknowledged recently: kept.
	oldReacked := enqueue(old, devA)
	oldReackedResponse := ack(devA, oldReacked, old)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE windows_mdm_command_results SET updated_at = ? WHERE command_uuid = ?`,
			recent, oldReacked.CommandUUID)
		return err
	})

	// Old wipe hostA's status still depends on: command, result and the
	// response carrying it all stay.
	oldWipe := newCommand()
	require.NoError(t, ds.WipeHostViaWindowsMDM(ctx, hostA, oldWipe))
	backdateCommand(oldWipe, old)
	oldWipeResponse := ack(devA, oldWipe, old)

	// One command fanned out to both devices: A's result is old and goes, B's
	// is recent and keeps the command alive, and nothing of B's is touched.
	shared := enqueue(old, devA, devB)
	sharedAResponse := ack(devA, shared, old)
	sharedBResponse := ack(devB, shared, recent)

	// B's own old chain goes too; the sweep is per row, not per host.
	oldAckedB := enqueue(old, devB)
	oldAckedBResponse := ack(devB, oldAckedB, old)

	counts, err := ds.CleanupMDMWindowsCommandHistory(ctx, cutoff)
	require.NoError(t, err)
	assert.EqualValues(t, 3, counts.Responses, "oldAcked, shared on A, oldAckedB")
	assert.EqualValues(t, 3, counts.Results)
	assert.EqualValues(t, 2, counts.Commands, "oldAcked and oldAckedB; shared is still referenced by B")

	assert.False(t, commandExists(oldAcked), "acknowledged before the cutoff")
	assert.False(t, resultExists(devA, oldAcked))
	assert.False(t, responseExists(oldAckedResponse))

	assert.True(t, commandExists(recentAcked), "acknowledged after the cutoff")
	assert.True(t, resultExists(devA, recentAcked))
	assert.True(t, responseExists(recentAckedResponse))

	assert.True(t, commandExists(oldPending), "old but still queued")
	assert.Equal(t, 1, count(`SELECT COUNT(*) FROM windows_mdm_command_queue WHERE command_uuid = ?`, oldPending.CommandUUID))

	assert.True(t, commandExists(oldReacked), "result re-acknowledged recently")
	assert.True(t, resultExists(devA, oldReacked))
	assert.True(t, responseExists(oldReackedResponse))

	assert.True(t, commandExists(oldWipe), "wipe the host's status depends on")
	assert.True(t, resultExists(devA, oldWipe))
	assert.True(t, responseExists(oldWipeResponse))

	assert.True(t, commandExists(shared), "still referenced by B's result")
	assert.False(t, resultExists(devA, shared))
	assert.False(t, responseExists(sharedAResponse))
	assert.True(t, resultExists(devB, shared))
	assert.True(t, responseExists(sharedBResponse))

	assert.False(t, commandExists(oldAckedB))
	assert.False(t, resultExists(devB, oldAckedB))
	assert.False(t, responseExists(oldAckedBResponse))

	// Idempotent: a second pass finds nothing.
	counts, err = ds.CleanupMDMWindowsCommandHistory(ctx, cutoff)
	require.NoError(t, err)
	assert.Zero(t, counts.Total())

	// Batching: the cap stops a run partway and the next one drains the rest.
	var staleCmds []*fleet.MDMWindowsCommand
	for range 3 {
		cmd := enqueue(old, devA)
		ack(devA, cmd, old)
		staleCmds = append(staleCmds, cmd)
	}
	counts, err = cleanupMDMWindowsCommandHistoryDB(ctx, ds, cutoff, 1, 1)
	require.NoError(t, err)
	assert.EqualValues(t, 1, counts.Responses)
	assert.EqualValues(t, 1, counts.Results)
	assert.EqualValues(t, 1, counts.Commands, "the command whose result this run deleted")

	counts, err = cleanupMDMWindowsCommandHistoryDB(ctx, ds, cutoff, 1, 10)
	require.NoError(t, err)
	assert.EqualValues(t, 2, counts.Responses)
	assert.EqualValues(t, 2, counts.Results)
	assert.EqualValues(t, 2, counts.Commands)
	for _, cmd := range staleCmds {
		assert.False(t, commandExists(cmd))
		assert.False(t, resultExists(devA, cmd))
	}

	// The deletes re-check on the primary what the select saw on the reader:
	// a result re-acknowledged since then survives with its response, and so
	// does a command that is still queued or pinned by a wipe.
	pinned := enqueue(old, devA)
	pinnedResponse := ack(devA, pinned, old)
	gone := enqueue(old, devA)
	goneResponse := ack(devA, gone, old)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE windows_mdm_command_results SET updated_at = ? WHERE command_uuid = ?`,
			recent, pinned.CommandUUID)
		return err
	})
	results, responses, err := deleteMDMWindowsResponsesByIDs(ctx, ds.writer(ctx),
		[]uint{uint(pinnedResponse), uint(goneResponse)}, cutoff) //nolint:gosec // small test ids
	require.NoError(t, err)
	assert.EqualValues(t, 1, results)
	assert.EqualValues(t, 1, responses)
	assert.True(t, resultExists(devA, pinned), "re-acknowledged between select and delete")
	assert.True(t, responseExists(pinnedResponse))
	assert.False(t, resultExists(devA, gone))
	assert.False(t, responseExists(goneResponse))

	free := enqueue(old, devA)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `DELETE FROM windows_mdm_command_queue WHERE command_uuid = ?`, free.CommandUUID)
		return err
	})
	n, err := deleteMDMWindowsCommandsByUUIDs(ctx, ds.writer(ctx),
		[]string{free.CommandUUID, gone.CommandUUID, oldPending.CommandUUID, oldWipe.CommandUUID, shared.CommandUUID})
	require.NoError(t, err)
	assert.EqualValues(t, 2, n, "only the two nothing references any more")
	assert.False(t, commandExists(free))
	assert.False(t, commandExists(gone))
	assert.True(t, commandExists(oldPending), "still queued")
	assert.True(t, commandExists(oldWipe), "pinned by wipe_ref")
	assert.True(t, commandExists(shared), "pinned by B's result")

	// A byte-identical re-ack through the real ack path changes no column, so
	// only the explicit updated_at in its ON DUPLICATE KEY UPDATE keeps the
	// sweep from deleting a result the device confirmed today.
	reacked := enqueue(old, devA)
	ack(devA, reacked, old)
	_, err = ds.MDMWindowsSaveResponse(ctx, devA, createResponseAsEnrichedSyncML(t, devA, []enrichResponseEntry{
		{Type: "Atomic", StatusCode: 200, UUID: reacked.CommandUUID},
	}), nil)
	require.NoError(t, err)
	counts, err = ds.CleanupMDMWindowsCommandHistory(ctx, cutoff)
	require.NoError(t, err)
	assert.Zero(t, counts.Total())
	assert.True(t, resultExists(devA, reacked), "identical re-ack today extends retention")
	assert.True(t, commandExists(reacked))
}

func testCleanupStaleMDMWindowsEnrollmentsAfterHostDelete(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	now := time.Now().UTC()
	old := now.Add(-90 * 24 * time.Hour)
	cutoff := now.Add(-30 * 24 * time.Hour)

	deviceIDs := make(map[uint]string)
	enrollIdle := func(name string) (*fleet.Host, uint) {
		h := test.NewHost(t, ds, name, "10.0.0.1", uuid.NewString(), uuid.NewString(), now, test.WithPlatform("windows"))
		deviceID := windowsEnroll(t, ds, h)
		var id uint
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			if err := sqlx.GetContext(ctx, q, &id, `SELECT id FROM mdm_windows_enrollments WHERE host_uuid = ?`, h.UUID); err != nil {
				return err
			}
			_, err := q.ExecContext(ctx, `UPDATE mdm_windows_enrollments SET created_at = ?, updated_at = ? WHERE id = ?`, old, old, id)
			return err
		})
		require.NoError(t, ds.MDMWindowsSetEnrollmentFleetdPresent(ctx, id, h.UUID))
		deviceIDs[id] = deviceID
		return h, id
	}
	fleetdPresent := func(id uint) bool {
		device, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, deviceIDs[id])
		require.NoError(t, err)
		return device.FleetdPresentAt != nil
	}
	exists := func(id uint) bool {
		var n int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &n, `SELECT COUNT(*) FROM mdm_windows_enrollments WHERE id = ?`, id)
		})
		return n == 1
	}

	// An idle enrollment whose host was just deleted must get the full
	// retention window, whichever deletion path removed the host.
	single, singleID := enrollIdle("win-single-delete")
	batch, batchID := enrollIdle("win-batch-delete")
	require.NoError(t, ds.DeleteHost(ctx, single.ID))
	require.NoError(t, ds.DeleteHosts(ctx, []uint{batch.ID}))
	assert.False(t, fleetdPresent(singleID), "DeleteHost must clear fleetd presence")
	assert.False(t, fleetdPresent(batchID), "DeleteHosts must clear fleetd presence")
	// A presence check that read the host before it was deleted must not restore the flag.
	require.NoError(t, ds.MDMWindowsSetEnrollmentFleetdPresent(ctx, singleID, single.UUID))
	assert.False(t, fleetdPresent(singleID))

	deleted, err := ds.CleanupStaleMDMWindowsEnrollments(ctx, cutoff)
	require.NoError(t, err)
	require.Zero(t, deleted)
	assert.True(t, exists(singleID), "host deleted with DeleteHost")
	assert.True(t, exists(batchID), "host deleted with DeleteHosts")

	// Incoming-host cleanup deletes hosts without deleteHosts, so it needs its
	// own coverage. Such a host has no hostname, osquery version or serial.
	incoming, incomingID := enrollIdle("win-incoming")
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE hosts SET hostname = '', osquery_version = '', hardware_serial = '',
			created_at = ? WHERE id = ?`, now.Add(-time.Hour), incoming.ID)
		return err
	})
	removed, err := ds.CleanupIncomingHosts(ctx, now)
	require.NoError(t, err)
	require.Contains(t, removed, incoming.ID)
	assert.False(t, fleetdPresent(incomingID), "incoming-host cleanup must clear fleetd presence")

	deleted, err = ds.CleanupStaleMDMWindowsEnrollments(ctx, cutoff)
	require.NoError(t, err)
	require.Zero(t, deleted)
	assert.True(t, exists(incomingID), "host removed by incoming-host cleanup")

	// Once the retention window has passed since deletion, all are reaped. The
	// generous cutoff absorbs clock drift between Go and the MySQL server.
	deleted, err = ds.CleanupStaleMDMWindowsEnrollments(ctx, now.Add(24*time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 3, deleted)
}

// readWindowsHostProfile returns a host profile's status, detail and retry count straight from the table.
func readWindowsHostProfile(t *testing.T, ds *Datastore, hostUUID, profileUUID string) (fleet.MDMDeliveryStatus, string, int) {
	t.Helper()
	var row struct {
		Status  fleet.MDMDeliveryStatus `db:"status"`
		Detail  string                  `db:"detail"`
		Retries int                     `db:"retries"`
	}
	require.NoError(t, sqlx.GetContext(context.Background(), ds.reader(context.Background()), &row,
		`SELECT COALESCE(status, '') AS status, COALESCE(detail, '') AS detail, retries
		 FROM host_mdm_windows_profiles WHERE host_uuid = ? AND profile_uuid = ?`,
		hostUUID, profileUUID))
	return row.Status, row.Detail, row.Retries
}

// readWindowsProfilesStatusRollup returns every host_mdm_windows_profiles_status row keyed by host
// UUID, read directly from the table (no reconcile).
func readWindowsProfilesStatusRollup(t *testing.T, ds *Datastore) map[string]string {
	rollup := map[string]string{}
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		rows := []struct {
			HostUUID string `db:"host_uuid"`
			Status   string `db:"status"`
		}{}
		if err := sqlx.SelectContext(context.Background(), q, &rows,
			`SELECT host_uuid, status FROM host_mdm_windows_profiles_status`); err != nil {
			return err
		}
		for _, row := range rows {
			rollup[row.HostUUID] = row.Status
		}
		return nil
	})
	return rollup
}

// testWindowsProfilesStatusRollup verifies that the per-host profile status rollup (host_mdm_windows_profiles_status) that backs
// GetMDMWindowsProfilesSummary is maintained INCREMENTALLY by the real write paths, with no reconcile.
func testWindowsProfilesStatusRollup(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Bulk write paths dispatch the rollup refresh asynchronously in production; run it synchronously so this test can keep asserting
	// rollup state immediately after each operation.
	ds.testSynchronousWindowsRollupDispatch = true
	t.Cleanup(func() { ds.testSynchronousWindowsRollupDispatch = false })

	// Use the profiles-only summary path (disk encryption disabled).
	ac, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	setAppConfigDiskEncryptionForTest(ac, false)
	require.NoError(t, ds.SaveAppConfig(ctx, ac))

	newEnrolledWindowsHost := func(t *testing.T) (*fleet.Host, string) {
		u := uuid.New().String()
		h := test.NewHost(t, ds, "rollup-host-"+u, "10.0.0.1", u, u, time.Now(), test.WithPlatform("windows"))
		deviceID := windowsEnroll(t, ds, h)
		return h, deviceID
	}

	// rollupStatus reads the materialized rollup row directly (no reconcile).
	rollupStatus := func(t *testing.T, hostUUID string) (string, bool) {
		status, ok := readWindowsProfilesStatusRollup(t, ds)[hostUUID]
		return status, ok
	}

	// assertSummary asserts the summary WITHOUT reconciling first, proving incremental maintenance.
	assertSummary := func(t *testing.T, expected fleet.MDMProfilesSummary) {
		ps, err := ds.GetMDMWindowsProfilesSummary(ctx, nil)
		require.NoError(t, err)
		require.NotNil(t, ps)
		require.Equal(t, expected, *ps)
	}

	installPayload := func(h *fleet.Host, profUUID, name string, status fleet.MDMDeliveryStatus) *fleet.MDMWindowsBulkUpsertHostProfilePayload {
		return &fleet.MDMWindowsBulkUpsertHostProfilePayload{
			ProfileUUID:   profUUID,
			ProfileName:   name,
			HostUUID:      h.UUID,
			CommandUUID:   "cmd-" + profUUID + "-" + h.UUID,
			OperationType: fleet.MDMOperationTypeInstall,
			Status:        &status,
			Checksum:      []byte("csum"),
		}
	}

	hostA, deviceA := newEnrolledWindowsHost(t)
	hostB, _ := newEnrolledWindowsHost(t)

	// 1) BulkUpsert install: hostA pending, hostB verified.
	require.NoError(t, ds.BulkUpsertMDMWindowsHostProfiles(ctx, []*fleet.MDMWindowsBulkUpsertHostProfilePayload{
		installPayload(hostA, "wp1", "Profile 1", fleet.MDMDeliveryPending),
		installPayload(hostB, "wp1", "Profile 1", fleet.MDMDeliveryVerified),
	}))
	gotA, okA := rollupStatus(t, hostA.UUID)
	require.True(t, okA)
	require.Equal(t, string(fleet.MDMDeliveryPending), gotA)
	gotB, okB := rollupStatus(t, hostB.UUID)
	require.True(t, okB)
	require.Equal(t, string(fleet.MDMDeliveryVerified), gotB)
	assertSummary(t, fleet.MDMProfilesSummary{Pending: 1, Verified: 1})

	// 2) Transition hostA to verified.
	require.NoError(t, ds.BulkUpsertMDMWindowsHostProfiles(ctx, []*fleet.MDMWindowsBulkUpsertHostProfilePayload{
		installPayload(hostA, "wp1", "Profile 1", fleet.MDMDeliveryVerified),
	}))
	gotA, _ = rollupStatus(t, hostA.UUID)
	require.Equal(t, string(fleet.MDMDeliveryVerified), gotA)
	assertSummary(t, fleet.MDMProfilesSummary{Verified: 2})

	// 3) Add a failed profile to hostA: failed wins over verified.
	require.NoError(t, ds.BulkUpsertMDMWindowsHostProfiles(ctx, []*fleet.MDMWindowsBulkUpsertHostProfilePayload{
		installPayload(hostA, "wp2", "Profile 2", fleet.MDMDeliveryFailed),
	}))
	gotA, _ = rollupStatus(t, hostA.UUID)
	require.Equal(t, string(fleet.MDMDeliveryFailed), gotA)
	assertSummary(t, fleet.MDMProfilesSummary{Failed: 1, Verified: 1})

	// 4) Delete the failed profile via BulkDelete: hostA recomputes back to verified (wp1 remains).
	require.NoError(t, ds.BulkDeleteMDMWindowsHostsConfigProfiles(ctx, []*fleet.MDMWindowsProfilePayload{
		{HostUUID: hostA.UUID, ProfileUUID: "wp2"},
	}))
	gotA, _ = rollupStatus(t, hostA.UUID)
	require.Equal(t, string(fleet.MDMDeliveryVerified), gotA)
	assertSummary(t, fleet.MDMProfilesSummary{Verified: 2})

	// 5) A reserved profile ("Windows OS Updates") is excluded: hostB stays verified.
	require.NoError(t, ds.BulkUpsertMDMWindowsHostProfiles(ctx, []*fleet.MDMWindowsBulkUpsertHostProfilePayload{
		installPayload(hostB, "wpR", mdm.FleetWindowsOSUpdatesProfileName, fleet.MDMDeliveryFailed),
	}))
	gotB, _ = rollupStatus(t, hostB.UUID)
	require.Equal(t, string(fleet.MDMDeliveryVerified), gotB)
	assertSummary(t, fleet.MDMProfilesSummary{Verified: 2})

	// 6) Single-profile resend (ResendHostMDMProfile) sets the row's status to NULL, which counts as
	// pending: hostA flips without a reconcile. Then restore hostA to verified.
	require.NoError(t, ds.ResendHostMDMProfile(ctx, hostA.UUID, "wp1"))
	gotA, _ = rollupStatus(t, hostA.UUID)
	require.Equal(t, string(fleet.MDMDeliveryPending), gotA)
	assertSummary(t, fleet.MDMProfilesSummary{Pending: 1, Verified: 1})
	require.NoError(t, ds.BulkUpsertMDMWindowsHostProfiles(ctx, []*fleet.MDMWindowsBulkUpsertHostProfilePayload{
		installPayload(hostA, "wp1", "Profile 1", fleet.MDMDeliveryVerified),
	}))
	assertSummary(t, fleet.MDMProfilesSummary{Verified: 2})

	// 7) Batch resend (BatchResendMDMProfileToHosts) flips every matching host's row to NULL: give both
	// hosts a failed wp2, batch-resend it, and both hosts move to pending. Then clean wp2 back out.
	require.NoError(t, ds.BulkUpsertMDMWindowsHostProfiles(ctx, []*fleet.MDMWindowsBulkUpsertHostProfilePayload{
		installPayload(hostA, "wp2", "Profile 2", fleet.MDMDeliveryFailed),
		installPayload(hostB, "wp2", "Profile 2", fleet.MDMDeliveryFailed),
	}))
	assertSummary(t, fleet.MDMProfilesSummary{Failed: 2})
	resent, err := ds.BatchResendMDMProfileToHosts(ctx, "wp2", fleet.BatchResendMDMProfileFilters{ProfileStatus: fleet.MDMDeliveryFailed})
	require.NoError(t, err)
	require.EqualValues(t, 2, resent)
	assertSummary(t, fleet.MDMProfilesSummary{Pending: 2})
	require.NoError(t, ds.BulkDeleteMDMWindowsHostsConfigProfiles(ctx, []*fleet.MDMWindowsProfilePayload{
		{HostUUID: hostA.UUID, ProfileUUID: "wp2"},
		{HostUUID: hostB.UUID, ProfileUUID: "wp2"},
	}))
	assertSummary(t, fleet.MDMProfilesSummary{Verified: 2})

	// 8) Turning MDM off (MDMTurnOff -> deleteMDMOSCustomSettingsForHost) removes the host's profile
	// rows and its rollup row; the host is excluded from the summary via host_mdm.enrolled = 0.
	hostC, _ := newEnrolledWindowsHost(t)
	require.NoError(t, ds.BulkUpsertMDMWindowsHostProfiles(ctx, []*fleet.MDMWindowsBulkUpsertHostProfilePayload{
		installPayload(hostC, "wp1", "Profile 1", fleet.MDMDeliveryVerified),
	}))
	assertSummary(t, fleet.MDMProfilesSummary{Verified: 3})
	_, _, err = ds.MDMTurnOff(ctx, hostC.UUID)
	require.NoError(t, err)
	_, okC := rollupStatus(t, hostC.UUID)
	require.False(t, okC, "rollup row should be removed when MDM is turned off")
	assertSummary(t, fleet.MDMProfilesSummary{Verified: 2})

	// 9) Unenroll hostA: rollup row removed, host no longer counted.
	require.NoError(t, ds.MDMWindowsDeleteEnrolledDeviceWithDeviceID(ctx, deviceA))
	_, okA = rollupStatus(t, hostA.UUID)
	require.False(t, okA, "rollup row should be removed on unenrollment")
	assertSummary(t, fleet.MDMProfilesSummary{Verified: 1})

	// 10) Delete hostB: rollup row removed via host-deletion cleanup.
	require.NoError(t, ds.DeleteHost(ctx, hostB.ID))
	_, okB = rollupStatus(t, hostB.UUID)
	require.False(t, okB, "rollup row should be removed on host deletion")
	assertSummary(t, fleet.MDMProfilesSummary{})

	// 11) A reconcile on the resulting clean state is a no-op and resurrects nothing.
	require.NoError(t, ds.ReconcileWindowsProfilesStatus(ctx))
	assertSummary(t, fleet.MDMProfilesSummary{})

	// 12) The PRODUCTION async dispatch path (goroutine, detached context) converges. This step turns the flag off and verifies a
	// bulk operation's rollup refresh lands on its own.
	ds.testSynchronousWindowsRollupDispatch = false
	hostD, _ := newEnrolledWindowsHost(t)
	require.NoError(t, ds.BulkUpsertMDMWindowsHostProfiles(ctx, []*fleet.MDMWindowsBulkUpsertHostProfilePayload{
		installPayload(hostD, "wp1", "Profile 1", fleet.MDMDeliveryFailed),
	}))
	resent, err = ds.BatchResendMDMProfileToHosts(ctx, "wp1", fleet.BatchResendMDMProfileFilters{ProfileStatus: fleet.MDMDeliveryFailed})
	require.NoError(t, err)
	require.EqualValues(t, 1, resent)
	require.Eventually(t, func() bool {
		status, ok := rollupStatus(t, hostD.UUID)
		return ok && status == string(fleet.MDMDeliveryPending)
	}, 10*time.Second, 100*time.Millisecond, "async rollup dispatch should converge without a reconcile")
}

// testWindowsProfilesStatusReconcileBatching verifies that ReconcileWindowsProfilesStatus pages its work correctly: with a page
// size smaller than the host count, every host with profile rows still resolves to the right rollup bucket and every orphan
// rollup row is removed.
func testWindowsProfilesStatusReconcileBatching(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	ds.testWindowsProfilesStatusReconcileBatchSize = 2
	t.Cleanup(func() { ds.testWindowsProfilesStatusReconcileBatchSize = 0 })

	// Seed profile rows directly (bypassing the write paths that maintain the rollup) for five hosts
	// whose statuses resolve to different buckets.
	insertProfile := func(hostUUID string, status *fleet.MDMDeliveryStatus) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `
				INSERT INTO host_mdm_windows_profiles
					(host_uuid, profile_uuid, profile_name, command_uuid, operation_type, status)
				VALUES (?, 'wp1', 'Profile 1', ?, 'install', ?)`,
				hostUUID, "cmd-"+hostUUID, status)
			return err
		})
	}
	want := map[string]string{
		"batch-host-a": string(fleet.MDMDeliveryFailed),
		"batch-host-b": string(fleet.MDMDeliveryPending), // NULL status counts as pending
		"batch-host-c": string(fleet.MDMDeliveryVerifying),
		"batch-host-d": string(fleet.MDMDeliveryVerified),
		"batch-host-e": string(fleet.MDMDeliveryPending),
	}
	insertProfile("batch-host-a", new(fleet.MDMDeliveryFailed))
	insertProfile("batch-host-b", nil)
	insertProfile("batch-host-c", new(fleet.MDMDeliveryVerifying))
	insertProfile("batch-host-d", new(fleet.MDMDeliveryVerified))
	insertProfile("batch-host-e", new(fleet.MDMDeliveryPending))

	// Seed orphan rollup rows: hosts with a rollup row but no profile rows.
	for _, orphanHostUUID := range []string{"batch-orphan-a", "batch-orphan-b", "batch-orphan-c", "batch-orphan-d", "batch-orphan-e"} {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx,
				`INSERT INTO host_mdm_windows_profiles_status (host_uuid, status) VALUES (?, 'verified')`, orphanHostUUID)
			return err
		})
	}

	// Both passes need three pages each (2 + 2 + 1) at batch size 2.
	require.NoError(t, ds.ReconcileWindowsProfilesStatus(ctx))
	require.Equal(t, want, readWindowsProfilesStatusRollup(t, ds))

	// A second reconcile over the already-correct state must not rewrite any row, not merely converge to
	// the same values: ON DUPLICATE KEY UPDATE with an unchanged status leaves the row untouched, so each
	// row's updated_at (DATETIME(6), bumped ON UPDATE) is the observable.
	readUpdatedAtStamps := func(t *testing.T) map[string]string {
		stamps := map[string]string{}
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			rows := []struct {
				HostUUID  string `db:"host_uuid"`
				UpdatedAt string `db:"updated_at"`
			}{}
			if err := sqlx.SelectContext(ctx, q, &rows,
				`SELECT host_uuid, CAST(updated_at AS CHAR) AS updated_at FROM host_mdm_windows_profiles_status`); err != nil {
				return err
			}
			for _, row := range rows {
				stamps[row.HostUUID] = row.UpdatedAt
			}
			return nil
		})
		return stamps
	}
	stampsBeforeSecondReconcile := readUpdatedAtStamps(t)
	require.NoError(t, ds.ReconcileWindowsProfilesStatus(ctx))
	require.Equal(t, want, readWindowsProfilesStatusRollup(t, ds))
	require.Equal(t, stampsBeforeSecondReconcile, readUpdatedAtStamps(t), "a drift-free reconcile must not rewrite any rollup row")
}

// testMDMWindowsProfilesSummaryEnumeration exhaustively enumerates every possible (status, operation_type, reserved) shape a
// host_mdm_windows_profiles row can take and exercises every 0-, 1-, and 2-profile host configuration through
// GetMDMWindowsProfilesSummary.
func testMDMWindowsProfilesSummaryEnumeration(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Keep us on the profiles-only summary path (no BitLocker branches).
	ac, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	setAppConfigDiskEncryptionForTest(ac, false)
	require.NoError(t, ds.SaveAppConfig(ctx, ac))

	type profileShape struct {
		status        *fleet.MDMDeliveryStatus
		operationType *fleet.MDMOperationType
		reserved      bool
	}

	var shapes []profileShape
	statuses := []*fleet.MDMDeliveryStatus{
		nil,
		&fleet.MDMDeliveryFailed,
		&fleet.MDMDeliveryPending,
		&fleet.MDMDeliveryVerifying,
		&fleet.MDMDeliveryVerified,
	}
	// MDMOperationType constants are untyped until bound to a local var, so we
	// materialize pointers here.
	opInstall := fleet.MDMOperationTypeInstall
	opRemove := fleet.MDMOperationTypeRemove
	opTypes := []*fleet.MDMOperationType{
		nil,
		&opInstall,
		&opRemove,
	}
	for _, s := range statuses {
		for _, o := range opTypes {
			for _, r := range []bool{false, true} {
				shapes = append(shapes, profileShape{status: s, operationType: o, reserved: r})
			}
		}
	}
	require.Len(t, shapes, len(statuses)*len(opTypes)*2)

	// expectedFinalStatus implements the pre-refactor EXISTS/NOT-EXISTS logic
	// literally so we can validate the new aggregation-based query against it.
	expectedFinalStatus := func(profiles []profileShape) string {
		isNonReserved := func(p profileShape) bool { return !p.reserved }
		isNonReservedInstall := func(p profileShape) bool {
			return !p.reserved && p.operationType != nil && *p.operationType == fleet.MDMOperationTypeInstall
		}

		// EXISTS(non-reserved row with status='failed')
		if slices.ContainsFunc(profiles, func(p profileShape) bool {
			return isNonReserved(p) && p.status != nil && *p.status == fleet.MDMDeliveryFailed
		}) {
			return "failed"
		}
		// EXISTS(non-reserved row with status IS NULL OR status='pending')
		if slices.ContainsFunc(profiles, func(p profileShape) bool {
			return isNonReserved(p) && (p.status == nil || *p.status == fleet.MDMDeliveryPending)
		}) {
			return "pending"
		}
		// EXISTS(non-reserved install row with status='verifying')
		// AND NOT EXISTS(non-reserved install row with status NULL or status NOT IN (verifying, verified))
		hasVerifying := slices.ContainsFunc(profiles, func(p profileShape) bool {
			return isNonReservedInstall(p) && p.status != nil && *p.status == fleet.MDMDeliveryVerifying
		})
		verifyingBlocker := slices.ContainsFunc(profiles, func(p profileShape) bool {
			return isNonReservedInstall(p) && (p.status == nil ||
				(*p.status != fleet.MDMDeliveryVerifying && *p.status != fleet.MDMDeliveryVerified))
		})
		if hasVerifying && !verifyingBlocker {
			return "verifying"
		}
		// EXISTS(non-reserved install row with status='verified')
		// AND NOT EXISTS(non-reserved install row with status NULL or status != 'verified')
		hasVerified := slices.ContainsFunc(profiles, func(p profileShape) bool {
			return isNonReservedInstall(p) && p.status != nil && *p.status == fleet.MDMDeliveryVerified
		})
		verifiedBlocker := slices.ContainsFunc(profiles, func(p profileShape) bool {
			return isNonReservedInstall(p) && (p.status == nil || *p.status != fleet.MDMDeliveryVerified)
		})
		if hasVerified && !verifiedBlocker {
			return "verified"
		}
		return ""
	}

	// Build every configuration: 0-, 1-, and 2-profile.
	var cases [][]profileShape
	cases = append(cases, nil)
	for _, a := range shapes {
		cases = append(cases, []profileShape{a})
	}
	for _, a := range shapes {
		for _, b := range shapes {
			cases = append(cases, []profileShape{a, b})
		}
	}
	require.Len(t, cases, 1+len(shapes)+len(shapes)*len(shapes))

	// Map "<bucket>" -> OSSettingsFilter for the per-host membership check.
	bucketFilter := map[string]fleet.OSSettingsStatus{
		"failed":    fleet.OSSettingsFailed,
		"pending":   fleet.OSSettingsPending,
		"verifying": fleet.OSSettingsVerifying,
		"verified":  fleet.OSSettingsVerified,
	}

	// Tally expected bucket counts (for the summary assertion) and expected
	// host membership per bucket (for the filter assertion). The membership
	// check defends against regressions that swap two configurations between
	// buckets while preserving aggregate counts.
	var expected fleet.MDMProfilesSummary
	expectedHostsByBucket := map[fleet.OSSettingsStatus][]uint{}
	expectedBucketByCase := make([]string, len(cases))
	for i, c := range cases {
		bucket := expectedFinalStatus(c)
		expectedBucketByCase[i] = bucket
		switch bucket {
		case "failed":
			expected.Failed++
		case "pending":
			expected.Pending++
		case "verifying":
			expected.Verifying++
		case "verified":
			expected.Verified++
		}
	}

	// Insert one Windows host per case (all on the global "no team" scope so
	// the summary query's `h.team_id IS NULL` branch covers them), then insert
	// its profile rows. Track each host's expected bucket by ID for the
	// per-host membership assertion below.
	const nonReservedName = "enum-test-profile"
	reservedName := mdm.FleetWindowsOSUpdatesProfileName
	now := time.Now()
	var (
		probeHostID   uint
		probeHostUUID string
	)
	for caseIdx, c := range cases {
		hostUUID := fmt.Sprintf("enum-host-%04d", caseIdx)
		h := test.NewHost(t, ds, hostUUID, "1.1.1.1", hostUUID, hostUUID, now, test.WithPlatform("windows"))
		require.NoError(t, ds.SetOrUpdateMDMData(ctx, h.ID, false, true, "https://example.com", false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone))
		windowsEnroll(t, ds, h)

		if filter, ok := bucketFilter[expectedBucketByCase[caseIdx]]; ok {
			expectedHostsByBucket[filter] = append(expectedHostsByBucket[filter], h.ID)
		}

		// Remember one verified host for the rollup divergence probe below.
		if probeHostUUID == "" && expectedBucketByCase[caseIdx] == "verified" {
			probeHostID, probeHostUUID = h.ID, hostUUID
		}

		for i, p := range c {
			profUUID := fmt.Sprintf("%s-p%d", hostUUID, i)
			commandUUID := fmt.Sprintf("cmd-%s", profUUID)
			name := nonReservedName
			if p.reserved {
				name = reservedName
			}
			var statusArg any
			if p.status != nil {
				statusArg = string(*p.status)
			}
			var opTypeArg any
			if p.operationType != nil {
				opTypeArg = string(*p.operationType)
			}
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(ctx,
					`INSERT INTO host_mdm_windows_profiles (host_uuid, profile_uuid, profile_name, status, operation_type, command_uuid) VALUES (?, ?, ?, ?, ?, ?)`,
					hostUUID, profUUID, name, statusArg, opTypeArg, commandUUID)
				return err
			})
		}
	}

	// The rows above were seeded directly into host_mdm_windows_profiles, bypassing the write paths that maintain
	// host_mdm_windows_profiles_status, so reconcile the rollup before reading.
	require.NoError(t, ds.ReconcileWindowsProfilesStatus(ctx))

	// 1) Aggregate bucket counts via GetMDMWindowsProfilesSummary.
	got, err := ds.GetMDMWindowsProfilesSummary(ctx, nil)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equalf(t, expected, *got,
		"aggregate bucket counts diverged from reference implementation over %d enumerated configurations", len(cases))

	// 2) Per-host membership via ListHosts with OSSettingsFilter. This
	//    catches regressions that preserve aggregate counts but swap two
	//    hosts between buckets, and also exercises filterHostsByOSSettingsStatus
	//    (the host-list path reads the same host_mdm_windows_profiles_status
	//    rollup but wraps it in a different outer query).
	teamFilter := fleet.TeamFilter{User: test.UserAdmin}
	listHostIDs := func(filter fleet.OSSettingsStatus) []uint {
		gotHosts, err := ds.ListHosts(ctx, teamFilter, fleet.HostListOptions{OSSettingsFilter: filter})
		require.NoError(t, err)
		gotIDs := make([]uint, 0, len(gotHosts))
		for _, h := range gotHosts {
			gotIDs = append(gotIDs, h.ID)
		}
		return gotIDs
	}
	for _, filter := range []fleet.OSSettingsStatus{
		fleet.OSSettingsFailed,
		fleet.OSSettingsPending,
		fleet.OSSettingsVerifying,
		fleet.OSSettingsVerified,
	} {
		require.ElementsMatchf(t, expectedHostsByBucket[filter], listHostIDs(filter),
			"per-host membership mismatch for OSSettingsFilter=%s", filter)
	}

	// 3) Both checks above reconciled the rollup first, so neither can tell a rollup read apart from a recompute over
	//    host_mdm_windows_profiles. Diverge the two on one host: only a rollup-backed filter follows the rollup.
	require.NotEmpty(t, probeHostUUID, "expected at least one verified host to probe")
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE host_mdm_windows_profiles_status SET status = ? WHERE host_uuid = ?`,
			fleet.MDMDeliveryFailed, probeHostUUID)
		return err
	})
	require.Contains(t, listHostIDs(fleet.OSSettingsFailed), probeHostID)
	require.NotContains(t, listHostIDs(fleet.OSSettingsVerified), probeHostID)
}

// windowsEnrollmentFixture describes a Windows MDM enrollment row for tests. The non-zero fields below are the
// only ones tests in this file vary; everything else gets sensible defaults via insertWindowsEnrolledDevice.
type windowsEnrollmentFixture struct {
	mdmDeviceID           string // defaulted to a fresh UUID if empty
	hardwareID            string // defaulted to a fresh value if empty; set it to share one across enrollments
	deviceNameSuffix      string // appended to "DESKTOP-" for MDMDeviceName; defaulted to "TEST"
	hostUUID              string // optional, links the enrollment to a host row
	awaitingConfiguration fleet.WindowsMDMAwaitingConfiguration
	awaitingAt            *time.Time
	ztdRegistrationID     string // optional, the Autopilot ZTDID the device supplied at enrollment
}

// insertWindowsEnrolledDevice inserts an MDM-enrollment row with sensible defaults for every field tests don't care
// about. Returns the mdm_device_id used (caller-supplied or generated). Use this in test setup so the
// 11-line struct literal doesn't duplicate across every subtest.
func insertWindowsEnrolledDevice(t *testing.T, ctx context.Context, ds *Datastore, f windowsEnrollmentFixture) string {
	t.Helper()
	if f.mdmDeviceID == "" {
		f.mdmDeviceID = uuid.NewString()
	}
	if f.deviceNameSuffix == "" {
		f.deviceNameSuffix = "TEST"
	}
	if f.hardwareID == "" {
		f.hardwareID = uuid.NewString() + uuid.NewString()
	}
	require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, &fleet.MDMWindowsEnrolledDevice{
		MDMDeviceID:             f.mdmDeviceID,
		MDMHardwareID:           f.hardwareID,
		MDMDeviceState:          microsoft_mdm.MDMDeviceStateEnrolled,
		MDMDeviceType:           "CIMClient_Windows",
		MDMDeviceName:           "DESKTOP-" + strings.ToUpper(f.deviceNameSuffix),
		MDMEnrollType:           "ProgrammaticEnrollment",
		MDMEnrollProtoVersion:   "5.0",
		MDMEnrollClientVersion:  "10.0.19045.2965",
		MDMNotInOOBE:            false,
		HostUUID:                f.hostUUID,
		AwaitingConfiguration:   f.awaitingConfiguration,
		AwaitingConfigurationAt: f.awaitingAt,
		ZTDRegistrationID:       f.ztdRegistrationID,
	}))
	return f.mdmDeviceID
}

// testMDMWindowsAwaitingConfigurationCAS verifies the compare-and-swap
// semantics of SetMDMWindowsAwaitingConfiguration: a mismatched expectFrom
// must not transition the row, and concurrent callers must produce exactly
// one winner. This is the critical primitive that prevents two management
// sessions from both running the cancel/persist work at finalization.
func testMDMWindowsAwaitingConfigurationCAS(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Transition matrix: every meaningfully-distinct (currentState, expectFrom, to) combination, with the expected
	// (transitioned, finalState) outcome. Three matched transitions exercise the success cases; three mismatched
	// cases exercise idempotency-on-mismatch (no error, no state change). Reverse / weird transitions like
	// Active->Pending are deliberately omitted -- they're not valid in the production state machine.
	cases := []struct {
		name             string
		currentState     fleet.WindowsMDMAwaitingConfiguration
		expectFrom       fleet.WindowsMDMAwaitingConfiguration
		to               fleet.WindowsMDMAwaitingConfiguration
		wantTransitioned bool
		wantFinalState   fleet.WindowsMDMAwaitingConfiguration
	}{
		{
			name:             "Pending->Active matched",
			currentState:     fleet.WindowsMDMAwaitingConfigurationPending,
			expectFrom:       fleet.WindowsMDMAwaitingConfigurationPending,
			to:               fleet.WindowsMDMAwaitingConfigurationActive,
			wantTransitioned: true,
			wantFinalState:   fleet.WindowsMDMAwaitingConfigurationActive,
		},
		{
			name:             "Active->None matched",
			currentState:     fleet.WindowsMDMAwaitingConfigurationActive,
			expectFrom:       fleet.WindowsMDMAwaitingConfigurationActive,
			to:               fleet.WindowsMDMAwaitingConfigurationNone,
			wantTransitioned: true,
			wantFinalState:   fleet.WindowsMDMAwaitingConfigurationNone,
		},
		{
			name:             "Pending->None matched (timeout-during-pending shortcut)",
			currentState:     fleet.WindowsMDMAwaitingConfigurationPending,
			expectFrom:       fleet.WindowsMDMAwaitingConfigurationPending,
			to:               fleet.WindowsMDMAwaitingConfigurationNone,
			wantTransitioned: true,
			wantFinalState:   fleet.WindowsMDMAwaitingConfigurationNone,
		},
		{
			name:             "Pending row with expectFrom=Active is no-op (mismatched)",
			currentState:     fleet.WindowsMDMAwaitingConfigurationPending,
			expectFrom:       fleet.WindowsMDMAwaitingConfigurationActive,
			to:               fleet.WindowsMDMAwaitingConfigurationNone,
			wantTransitioned: false,
			wantFinalState:   fleet.WindowsMDMAwaitingConfigurationPending,
		},
		{
			name:             "None row with expectFrom=Pending is no-op (idempotent retry)",
			currentState:     fleet.WindowsMDMAwaitingConfigurationNone,
			expectFrom:       fleet.WindowsMDMAwaitingConfigurationPending,
			to:               fleet.WindowsMDMAwaitingConfigurationActive,
			wantTransitioned: false,
			wantFinalState:   fleet.WindowsMDMAwaitingConfigurationNone,
		},
		{
			name:             "Active row with expectFrom=Pending is no-op (mismatched)",
			currentState:     fleet.WindowsMDMAwaitingConfigurationActive,
			expectFrom:       fleet.WindowsMDMAwaitingConfigurationPending,
			to:               fleet.WindowsMDMAwaitingConfigurationNone,
			wantTransitioned: false,
			wantFinalState:   fleet.WindowsMDMAwaitingConfigurationActive,
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			deviceID := insertWindowsEnrolledDevice(t, ctx, ds, windowsEnrollmentFixture{
				deviceNameSuffix:      "CAS",
				awaitingConfiguration: tt.currentState,
			})
			transitioned, err := ds.SetMDMWindowsAwaitingConfiguration(ctx, deviceID, tt.expectFrom, tt.to)
			require.NoError(t, err)
			require.Equal(t, tt.wantTransitioned, transitioned)

			got, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, deviceID)
			require.NoError(t, err)
			require.Equal(t, tt.wantFinalState, got.AwaitingConfiguration)
		})
	}

	t.Run("concurrent CAS yields exactly one winner", func(t *testing.T) {
		// Defends the row-level atomicity contract that handleESPRelease relies on: when two checkins race
		// past the wait gate, at most one finalize commits.
		deviceID := insertWindowsEnrolledDevice(t, ctx, ds, windowsEnrollmentFixture{
			deviceNameSuffix:      "CAS-CONCURRENT",
			awaitingConfiguration: fleet.WindowsMDMAwaitingConfigurationActive,
		})
		const goroutines = 10
		var wg sync.WaitGroup
		var winners atomic.Int32
		for range goroutines {
			wg.Go(func() {
				tr, err := ds.SetMDMWindowsAwaitingConfiguration(ctx, deviceID,
					fleet.WindowsMDMAwaitingConfigurationActive,
					fleet.WindowsMDMAwaitingConfigurationNone)
				// nolint:testifylint // require.NoError calls t.FailNow which is unsafe in goroutines; assert is correct here.
				assert.NoError(t, err)
				if tr {
					winners.Add(1)
				}
			})
		}
		wg.Wait()
		require.Equal(t, int32(1), winners.Load(),
			"exactly one concurrent CAS should win the Active->None transition")

		got, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, deviceID)
		require.NoError(t, err)
		require.Equal(t, fleet.WindowsMDMAwaitingConfigurationNone, got.AwaitingConfiguration)
	})

	t.Run("unknown device id returns false without error", func(t *testing.T) {
		transitioned, err := ds.SetMDMWindowsAwaitingConfiguration(ctx, "nonexistent-"+uuid.NewString(),
			fleet.WindowsMDMAwaitingConfigurationPending,
			fleet.WindowsMDMAwaitingConfigurationActive)
		require.NoError(t, err)
		require.False(t, transitioned)
	})

	t.Run("awaiting_configuration_at preserved across transitions", func(t *testing.T) {
		// The 3-hour ESP timeout in handleESPRelease consumes this timestamp. SetMDMWindowsAwaitingConfiguration
		// must NOT touch awaiting_configuration_at on transition; the value set at enrollment time is the source
		// of truth for "when did the device start awaiting configuration." If a regression caused the timestamp
		// to be reset on Pending->Active, the timeout window would extend by the time spent in Pending.
		now := time.Now().UTC().Truncate(time.Microsecond)
		deviceID := insertWindowsEnrolledDevice(t, ctx, ds, windowsEnrollmentFixture{
			deviceNameSuffix:      "CAS-TIMESTAMP",
			awaitingConfiguration: fleet.WindowsMDMAwaitingConfigurationPending,
			awaitingAt:            &now,
		})
		original, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, deviceID)
		require.NoError(t, err)
		require.NotNil(t, original.AwaitingConfigurationAt)
		originalTS := *original.AwaitingConfigurationAt

		// Pending -> Active.
		_, err = ds.SetMDMWindowsAwaitingConfiguration(ctx, deviceID,
			fleet.WindowsMDMAwaitingConfigurationPending,
			fleet.WindowsMDMAwaitingConfigurationActive)
		require.NoError(t, err)
		afterFirst, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, deviceID)
		require.NoError(t, err)
		require.NotNil(t, afterFirst.AwaitingConfigurationAt)
		require.True(t, afterFirst.AwaitingConfigurationAt.Equal(originalTS),
			"timestamp must be preserved across Pending->Active (got %v, want %v)",
			*afterFirst.AwaitingConfigurationAt, originalTS)

		// Active -> None.
		_, err = ds.SetMDMWindowsAwaitingConfiguration(ctx, deviceID,
			fleet.WindowsMDMAwaitingConfigurationActive,
			fleet.WindowsMDMAwaitingConfigurationNone)
		require.NoError(t, err)
		afterSecond, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, deviceID)
		require.NoError(t, err)
		require.NotNil(t, afterSecond.AwaitingConfigurationAt)
		require.True(t, afterSecond.AwaitingConfigurationAt.Equal(originalTS),
			"timestamp must be preserved across Active->None (got %v, want %v)",
			*afterSecond.AwaitingConfigurationAt, originalTS)
	})
}

// testMDMWindowsHasSetupExperienceItems verifies HasWindowsSetupExperienceItemsForTeam counts only Windows
// software installers and only when active + install_during_setup.
func testMDMWindowsHasSetupExperienceItems(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := test.NewUser(t, ds, "esp-test-user", "esp-test@example.com", true)

	// makeInstaller creates a fresh software installer via the production datastore method, with the requested
	// team scope and platform. Each subtest uses this to build its own isolated fixtures rather than mutating a
	// single shared row -- both for clearer per-subtest failure diagnostics and because the row mutations between
	// cases are also what we're testing.
	makeInstaller := func(t *testing.T, teamID *uint, platform string, installDuringSetup bool, titleSuffix string) uint {
		t.Helper()
		tfr, err := fleet.NewTempFileReader(strings.NewReader("hello"), t.TempDir)
		require.NoError(t, err)
		title := "esp-test-" + titleSuffix
		installerID, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
			TeamID:          teamID,
			UserID:          user.ID,
			InstallScript:   "echo install",
			InstallerFile:   tfr,
			StorageID:       uuid.NewString(),
			Filename:        title + ".msi",
			Title:           title,
			Version:         "1.0",
			Source:          "apps",
			Platform:        platform,
			ValidatedLabels: &fleet.LabelIdentsWithScope{},
		})
		require.NoError(t, err)
		if installDuringSetup {
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(ctx,
					"UPDATE software_installers SET install_during_setup = 1 WHERE id = ?", installerID)
				return err
			})
		}
		return installerID
	}

	t.Run("no installers configured returns false", func(t *testing.T) {
		team, err := ds.NewTeam(ctx, &fleet.Team{Name: "esp-empty-" + uuid.NewString()})
		require.NoError(t, err)

		hasItems, err := ds.HasWindowsSetupExperienceItemsForTeam(ctx, team.ID)
		require.NoError(t, err)
		require.False(t, hasItems)
	})

	t.Run("Windows installer without install_during_setup returns false", func(t *testing.T) {
		team, err := ds.NewTeam(ctx, &fleet.Team{Name: "esp-noflag-" + uuid.NewString()})
		require.NoError(t, err)
		makeInstaller(t, &team.ID, "windows", false, "no-flag")

		hasItems, err := ds.HasWindowsSetupExperienceItemsForTeam(ctx, team.ID)
		require.NoError(t, err)
		require.False(t, hasItems, "Windows installer without install_during_setup must not count")
	})

	t.Run("Windows installer with install_during_setup returns true", func(t *testing.T) {
		team, err := ds.NewTeam(ctx, &fleet.Team{Name: "esp-flag-" + uuid.NewString()})
		require.NoError(t, err)
		makeInstaller(t, &team.ID, "windows", true, "critical")

		hasItems, err := ds.HasWindowsSetupExperienceItemsForTeam(ctx, team.ID)
		require.NoError(t, err)
		require.True(t, hasItems)
	})

	t.Run("non-Windows installer is filtered out", func(t *testing.T) {
		team, err := ds.NewTeam(ctx, &fleet.Team{Name: "esp-darwin-" + uuid.NewString()})
		require.NoError(t, err)
		makeInstaller(t, &team.ID, "darwin", true, "macos-app")

		hasItems, err := ds.HasWindowsSetupExperienceItemsForTeam(ctx, team.ID)
		require.NoError(t, err)
		require.False(t, hasItems, "darwin installer must not match the windows-only filter")
	})

	t.Run("inactive Windows installer is filtered out", func(t *testing.T) {
		// `is_active` is internal versioning state with no public datastore toggle; it is flipped to 0 by the
		// upload-versioning flow when a newer installer for the same title supersedes the previous one. Here
		// we simulate that end state by flipping it via raw UPDATE and verify the function's WHERE clause
		// honors it.
		team, err := ds.NewTeam(ctx, &fleet.Team{Name: "esp-inactive-" + uuid.NewString()})
		require.NoError(t, err)
		installerID := makeInstaller(t, &team.ID, "windows", true, "inactive")

		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx,
				"UPDATE software_installers SET is_active = 0 WHERE id = ?", installerID)
			return err
		})

		hasItems, err := ds.HasWindowsSetupExperienceItemsForTeam(ctx, team.ID)
		require.NoError(t, err)
		require.False(t, hasItems, "is_active=0 installer must not count")
	})

	t.Run("setup_experience_scripts is filtered out (script-exclusion invariant)", func(t *testing.T) {
		// Most important non-obvious invariant. The setup_experience_scripts table is platform-agnostic at the
		// schema level, but enqueueSetupExperienceItems only enqueues scripts when fleetPlatform=="darwin", so a
		// script on a Windows team is never actually enqueued. If HasWindowsSetupExperienceItemsForTeam counted
		// scripts, the wait gate would block waiting for an item that will never arrive -- the device hangs
		// until the 3-hour ESP timeout. We add the script via SetSetupExperienceScript (the production caller
		// path) rather than raw INSERT so a future migration that adds required columns to that table doesn't
		// silently leave this test passing.
		team, err := ds.NewTeam(ctx, &fleet.Team{Name: "esp-script-" + uuid.NewString()})
		require.NoError(t, err)
		_, err = ds.SetSetupExperienceScript(ctx, &fleet.Script{
			TeamID:         &team.ID,
			Name:           "setup.sh",
			ScriptContents: "echo setup",
		})
		require.NoError(t, err)

		hasItems, err := ds.HasWindowsSetupExperienceItemsForTeam(ctx, team.ID)
		require.NoError(t, err)
		require.False(t, hasItems, "setup_experience_scripts must not count for Windows ESP (scripts are only enqueued for darwin)")
	})

	t.Run("global teamID=0 finds global installers", func(t *testing.T) {
		// teamID=0 is the no-team / global value. Real production case: hosts on no team -- the service caller
		// passes 0 directly when host.TeamID is nil. The global path is structurally distinct from the
		// team-scoped path (TeamID=nil in the payload maps to global_or_team_id=0 in the table), so it warrants
		// dedicated coverage.
		hasItems, err := ds.HasWindowsSetupExperienceItemsForTeam(ctx, 0)
		require.NoError(t, err)
		require.False(t, hasItems, "global must start empty before we add a global installer")

		makeInstaller(t, nil, "windows", true, "global-critical-"+uuid.NewString())

		hasItems, err = ds.HasWindowsSetupExperienceItemsForTeam(ctx, 0)
		require.NoError(t, err)
		require.True(t, hasItems, "teamID=0 must surface installers with global_or_team_id=0")
	})

	t.Run("does not cross-leak between teams", func(t *testing.T) {
		// Negative case for the global_or_team_id WHERE clause. Without this subtest, dropping the clause would
		// silently pass the other subtests because each uses a single team -- the regression would only show up
		// in production when a host on team B inherited team A's setup experience.
		teamA, err := ds.NewTeam(ctx, &fleet.Team{Name: "esp-iso-A-" + uuid.NewString()})
		require.NoError(t, err)
		teamB, err := ds.NewTeam(ctx, &fleet.Team{Name: "esp-iso-B-" + uuid.NewString()})
		require.NoError(t, err)
		makeInstaller(t, &teamA.ID, "windows", true, "team-a-app-"+uuid.NewString())

		hasItemsA, err := ds.HasWindowsSetupExperienceItemsForTeam(ctx, teamA.ID)
		require.NoError(t, err)
		require.True(t, hasItemsA)

		hasItemsB, err := ds.HasWindowsSetupExperienceItemsForTeam(ctx, teamB.ID)
		require.NoError(t, err)
		require.False(t, hasItemsB, "team-A installer must not appear for team-B")
	})
}

func testMDMWindowsGetUnlinkedEnrolledDeviceWithDeviceName(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// 1. Empty device name → NotFound.
	_, err := ds.MDMWindowsGetUnlinkedEnrolledDeviceWithDeviceName(ctx, "")
	require.Error(t, err)
	require.True(t, fleet.IsNotFound(err), "empty device name should return NotFound")

	// 2. No matching row → NotFound.
	_, err = ds.MDMWindowsGetUnlinkedEnrolledDeviceWithDeviceName(ctx, "DESKTOP-NONE")
	require.Error(t, err)
	require.True(t, fleet.IsNotFound(err))

	// 3. Insert an unlinked enrollment (host_uuid="") with a known device_name; method returns it.
	deviceName := "DESKTOP-RACE-1"
	unlinked := &fleet.MDMWindowsEnrolledDevice{
		MDMDeviceID:            uuid.New().String(),
		MDMHardwareID:          uuid.New().String() + uuid.New().String(),
		MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
		MDMDeviceType:          "CIMClient_Windows",
		MDMDeviceName:          deviceName,
		MDMEnrollType:          "AzureADJoin",
		MDMEnrollProtoVersion:  "5.0",
		MDMEnrollClientVersion: "10.0.19045.2965",
		MDMNotInOOBE:           true,
		HostUUID:               "",
	}
	require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, unlinked))

	got, err := ds.MDMWindowsGetUnlinkedEnrolledDeviceWithDeviceName(ctx, deviceName)
	require.NoError(t, err)
	require.Equal(t, unlinked.MDMDeviceID, got.MDMDeviceID)
	require.Empty(t, got.HostUUID)
	require.True(t, got.MDMNotInOOBE)

	// 4. Linked enrollment with the same name (host_uuid populated) must be excluded.
	linked := &fleet.MDMWindowsEnrolledDevice{
		MDMDeviceID:            uuid.New().String(),
		MDMHardwareID:          uuid.New().String() + uuid.New().String(),
		MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
		MDMDeviceType:          "CIMClient_Windows",
		MDMDeviceName:          deviceName,
		MDMEnrollType:          "AzureADJoin",
		MDMEnrollProtoVersion:  "5.0",
		MDMEnrollClientVersion: "10.0.19045.2965",
		MDMNotInOOBE:           true,
		HostUUID:               "11111111-1111-1111-1111-111111111111",
	}
	require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, linked))

	got, err = ds.MDMWindowsGetUnlinkedEnrolledDeviceWithDeviceName(ctx, deviceName)
	require.NoError(t, err)
	require.Equal(t, unlinked.MDMDeviceID, got.MDMDeviceID,
		"must return the unlinked row even when another row with the same device_name is linked")

	// 5. After linking the original row too, no unlinked row remains → NotFound.
	_, err = ds.writer(ctx).ExecContext(ctx,
		`UPDATE mdm_windows_enrollments SET host_uuid = ? WHERE mdm_device_id = ?`,
		"22222222-2222-2222-2222-222222222222", unlinked.MDMDeviceID)
	require.NoError(t, err)

	_, err = ds.MDMWindowsGetUnlinkedEnrolledDeviceWithDeviceName(ctx, deviceName)
	require.Error(t, err)
	require.True(t, fleet.IsNotFound(err),
		"all matching rows now linked; method must return NotFound")
}

func testWindowsHostLiteByUUID(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	newHost := func(name, platform, hostUUID string) *fleet.Host {
		return test.NewHost(t, ds, name, "", name+"-key", hostUUID, time.Now(), test.WithPlatform(platform))
	}

	_, err := ds.WindowsHostLiteByUUID(ctx, "uuid-does-not-exist")
	require.True(t, fleet.IsNotFound(err))

	newHost("mac-first", "darwin", "shared-uuid")
	_, err = ds.WindowsHostLiteByUUID(ctx, "shared-uuid")
	require.True(t, fleet.IsNotFound(err), "a non-Windows host must not match")

	// A Mac created last shares the UUID, so the highest id overall is not the answer.
	newHost("win-first", "windows", "shared-uuid")
	second := newHost("win-second", "windows", "shared-uuid")
	newHost("mac-last", "darwin", "shared-uuid")
	got, err := ds.WindowsHostLiteByUUID(ctx, "shared-uuid")
	require.NoError(t, err)
	require.Equal(t, second.ID, got.ID, "duplicates resolve to the highest id, like linked_host_id")
}

func testWindowsHostLiteByHardwareSerial(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// 1. Empty serial → NotFound.
	_, err := ds.WindowsHostLiteByHardwareSerial(ctx, "")
	require.Error(t, err)
	require.True(t, fleet.IsNotFound(err))

	// 2. No matching host → NotFound.
	_, err = ds.WindowsHostLiteByHardwareSerial(ctx, "SERIAL-DOES-NOT-EXIST")
	require.Error(t, err)
	require.True(t, fleet.IsNotFound(err))

	// 3. Single matching Windows host → returns it.
	winHost := test.NewHost(t, ds, "win-by-serial", "10.0.0.50", "win-by-serial-key", "win-by-serial-uuid", time.Now())
	winHost.Platform = "windows"
	winHost.HardwareSerial = "SERIAL-WIN-1"
	require.NoError(t, ds.UpdateHost(ctx, winHost))

	got, err := ds.WindowsHostLiteByHardwareSerial(ctx, "SERIAL-WIN-1")
	require.NoError(t, err)
	require.Equal(t, winHost.ID, got.ID)
	require.Equal(t, winHost.UUID, got.UUID)

	// 4. Non-Windows host with the same serial must not match (platform filter prevents cross-platform mis-linkage).
	macHost := test.NewHost(t, ds, "mac-same-serial", "10.0.0.51", "mac-same-serial-key", "mac-same-serial-uuid", time.Now())
	macHost.Platform = "darwin"
	macHost.HardwareSerial = "SERIAL-WIN-1"
	require.NoError(t, ds.UpdateHost(ctx, macHost))

	got, err = ds.WindowsHostLiteByHardwareSerial(ctx, "SERIAL-WIN-1")
	require.NoError(t, err)
	require.Equal(t, winHost.ID, got.ID, "must return the Windows host even when a darwin host shares the serial")

	// 5. Two Windows hosts sharing the same serial → NotFound (linkage would be ambiguous).
	winHostDup := test.NewHost(t, ds, "win-by-serial-dup", "10.0.0.52", "win-by-serial-dup-key", "win-by-serial-dup-uuid", time.Now())
	winHostDup.Platform = "windows"
	winHostDup.HardwareSerial = "SERIAL-WIN-1"
	require.NoError(t, ds.UpdateHost(ctx, winHostDup))

	_, err = ds.WindowsHostLiteByHardwareSerial(ctx, "SERIAL-WIN-1")
	require.Error(t, err)
	require.True(t, fleet.IsNotFound(err), "two Windows hosts share the serial; method must refuse to pick")
}

// testWindowsMDMProfilePriorContentFallbackAndGC covers the unified prior-content retention table: GetMDMWindowsProfilesContents falls
// back to retained content for deleted profiles, and CleanupWindowsMDMProfilePriorContent garbage-collects reference-counted on
// (profile_uuid, checksum) (a version is removed only once no host_mdm_windows_profiles row still has it installed).
func testWindowsMDMProfilePriorContentFallbackAndGC(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	refChecksum := make([]byte, 16)
	refChecksum[0] = 0x01
	orphanChecksum := make([]byte, 16)
	orphanChecksum[0] = 0x02

	// w-ref's version is still installed on a host that has not yet received its <Delete>; w-orphan's is installed nowhere.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO mdm_windows_configuration_profiles_prior_content
			(profile_uuid, checksum, syncml) VALUES (?, ?, '<Replace/>'), (?, ?, '<Replace/>')`,
			"w-ref", refChecksum, "w-orphan", orphanChecksum)
		return err
	})
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO host_mdm_windows_profiles
			(host_uuid, profile_uuid, command_uuid, profile_name, checksum) VALUES
			('host-still-pending', 'w-ref', 'cmd-1', 'ref', ?)`, refChecksum)
		return err
	})

	// Content fallback: contents resolve from the retention table for deleted (not-live) UUIDs.
	contents, err := ds.GetMDMWindowsProfilesContents(ctx, []string{"w-ref", "w-orphan"})
	require.NoError(t, err)
	require.Len(t, contents, 2)
	require.Equal(t, []byte("<Replace/>"), contents["w-ref"].SyncML)
	require.Equal(t, refChecksum, contents["w-ref"].Checksum)

	// Reference-counted GC removes only the orphan version; w-ref survives because a host still has it installed.
	require.NoError(t, ds.CleanupWindowsMDMProfilePriorContent(ctx))

	var remaining []string
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(ctx, q, &remaining,
			`SELECT profile_uuid FROM mdm_windows_configuration_profiles_prior_content ORDER BY profile_uuid`)
	})
	require.Equal(t, []string{"w-ref"}, remaining)

	// Once the host's row is gone (it received its <Delete>), the next GC pass reclaims the retained content.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `DELETE FROM host_mdm_windows_profiles WHERE profile_uuid = 'w-ref'`)
		return err
	})
	require.NoError(t, ds.CleanupWindowsMDMProfilePriorContent(ctx))
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(ctx, q, &remaining,
			`SELECT profile_uuid FROM mdm_windows_configuration_profiles_prior_content ORDER BY profile_uuid`)
	})
	require.Empty(t, remaining)
}

// testWindowsPerHostReconcileLoaders covers the three loaders the per-host enrollment reconcile uses:
// GetWindowsMDMHostForReconcile (same enrollment predicates as the batch host listing), ListWindowsProfilesForReconcileByTeam
// (team_id is its own scope; no global inheritance), and BulkGetHostMDMWindowsProfilesByUUIDs (current rows grouped by host).
func testWindowsPerHostReconcileLoaders(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// A Windows host without an MDM enrollment must not be eligible.
	host := test.NewHost(t, ds, "per-host-loader", "10.0.0.99", "phl-key", "phl-uuid", time.Now())
	host.Platform = "windows"
	require.NoError(t, ds.UpdateHost(ctx, host))
	got, err := ds.GetWindowsMDMHostForReconcile(ctx, host.UUID)
	require.NoError(t, err)
	require.Nil(t, got, "host without Windows MDM enrollment must not be eligible")

	windowsEnroll(t, ds, host)
	got, err = ds.GetWindowsMDMHostForReconcile(ctx, host.UUID)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, host.ID, got.HostID)
	require.Equal(t, host.UUID, got.UUID)
	require.Equal(t, uint(0), got.EffectiveTeamID())
	// LabelUpdatedAt feeds the exclude-any freshness gate in the compute; a broken column mapping here would silently change label
	// semantics.
	require.False(t, got.LabelUpdatedAt.IsZero(), "LabelUpdatedAt must be loaded")

	// host_mdm.enrolled = 0 must make the host ineligible even with the MDM enrollment row present (the
	// global-disable / device-unenrolled cycle), and flipping it back restores eligibility.
	require.NoError(t, ds.SetOrUpdateMDMData(ctx, host.ID, false, false, "", false, "", "", fleet.PersonalEnrollmentTypeNone))
	got, err = ds.GetWindowsMDMHostForReconcile(ctx, host.UUID)
	require.NoError(t, err)
	require.Nil(t, got, "host with host_mdm.enrolled=0 must not be eligible")
	require.NoError(t, ds.SetOrUpdateMDMData(ctx, host.ID, false, true, "https://example.com", false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone))
	got, err = ds.GetWindowsMDMHostForReconcile(ctx, host.UUID)
	require.NoError(t, err)
	require.NotNil(t, got, "host must be eligible again after re-enrolling")

	// Unknown UUID returns nil, not an error.
	missing, err := ds.GetWindowsMDMHostForReconcile(ctx, "no-such-uuid")
	require.NoError(t, err)
	require.Nil(t, missing)

	// Team scoping: team_id=0 and a real team are disjoint scopes.
	globalProfile := InsertWindowsProfileForTest(t, ds, 0)
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "per-host-loader-team"})
	require.NoError(t, err)
	teamProfile := InsertWindowsProfileForTest(t, ds, team.ID)

	globalProfiles, err := ds.ListWindowsProfilesForReconcileByTeam(ctx, 0)
	require.NoError(t, err)
	require.Len(t, globalProfiles, 1)
	require.Equal(t, globalProfile, globalProfiles[0].ProfileUUID)

	teamProfiles, err := ds.ListWindowsProfilesForReconcileByTeam(ctx, team.ID)
	require.NoError(t, err)
	require.Len(t, teamProfiles, 1)
	require.Equal(t, teamProfile, teamProfiles[0].ProfileUUID)

	// Label metadata must come back on the team-filtered path (the per-host label query is restricted to the
	// team-scoped profiles) and must not leak into the global scope.
	label, err := ds.NewLabel(ctx, &fleet.Label{Name: "include-any-per-host-loader", Description: "desc", Query: "select 1;"})
	require.NoError(t, err)
	labeledProf := windowsConfigProfileForTest(t, "per-host-loader-labeled", "./Labeled/LocURI", label)
	labeledProf.TeamID = &team.ID
	createdLabeledProf, err := ds.NewMDMWindowsConfigProfile(ctx, *labeledProf, nil)
	require.NoError(t, err)

	teamProfiles, err = ds.ListWindowsProfilesForReconcileByTeam(ctx, team.ID)
	require.NoError(t, err)
	require.Len(t, teamProfiles, 2)
	var labeled *fleet.WindowsProfileForReconcile
	for _, p := range teamProfiles {
		if p.ProfileUUID == createdLabeledProf.ProfileUUID {
			labeled = p
		}
	}
	require.NotNil(t, labeled, "team-filtered listing must include the labeled profile")
	require.Equal(t, fleet.MDMProfileIncludeAny, labeled.IncludeMode)
	require.Len(t, labeled.IncludeLabels, 1)
	require.NotNil(t, labeled.IncludeLabels[0].LabelID)
	require.Equal(t, label.ID, *labeled.IncludeLabels[0].LabelID)

	globalProfiles, err = ds.ListWindowsProfilesForReconcileByTeam(ctx, 0)
	require.NoError(t, err)
	require.Len(t, globalProfiles, 1)
	require.Empty(t, globalProfiles[0].IncludeLabels, "global scope must not pick up the team profile's labels")

	// Current rows grouped by host UUID. Assert the fields ComputeWindowsReconcileDeltas consumes (Status,
	// OperationType, Checksum); a broken column mapping here would silently re-install or skip profiles. The
	// unknown UUID in the same call pins the grouping: no empty entry is created for hosts without rows.
	installWindowsProfilesAsVerified(t, ds, []string{host.UUID}, []string{globalProfile})
	current, err := ds.BulkGetHostMDMWindowsProfilesByUUIDs(ctx, []string{host.UUID, "no-such-uuid"})
	require.NoError(t, err)
	require.Len(t, current, 1)
	require.Len(t, current[host.UUID], 1)
	row := current[host.UUID][0]
	require.Equal(t, globalProfile, row.ProfileUUID)
	require.Equal(t, fleet.MDMOperationTypeInstall, row.OperationType)
	require.NotNil(t, row.Status)
	require.Equal(t, fleet.MDMDeliveryVerified, *row.Status)
	require.NotEmpty(t, row.Checksum)
}

func testReconcileWindowsProfilesDuplicateHostUUID(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	enableWindowsMDMForReconcileTest(ctx, t, ds)

	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "dup-uuid-fleet-a"})
	require.NoError(t, err)
	profUUID := InsertWindowsProfileForTest(t, ds, team.ID)

	newHost := func(name, hostUUID string, teamID *uint) *fleet.Host {
		opts := []test.NewHostOption{test.WithPlatform("windows")}
		if teamID != nil {
			opts = append(opts, test.WithTeamID(*teamID))
		}
		return test.NewHost(t, ds, name, "10.0.0.1", name+"-key", hostUUID, time.Now(), opts...)
	}
	setMDMEnrolled := func(h *fleet.Host, enrolled bool) {
		serverURL, name := "https://example.com", fleet.WellKnownMDMFleet
		if !enrolled {
			serverURL, name = "", ""
		}
		require.NoError(t, ds.SetOrUpdateMDMData(ctx, h.ID, false, enrolled, serverURL, false, name, "",
			fleet.PersonalEnrollmentTypeNone))
	}

	requireReconcilesRow := func(t *testing.T, hostUUID string, want *fleet.Host) {
		hosts, _, _, _, err := ds.GetWindowsProfileReconcileSnapshot(ctx, "", 10_000)
		require.NoError(t, err)
		var batchIDs []uint
		for _, h := range hosts {
			if h.UUID == hostUUID {
				batchIDs = append(batchIDs, h.HostID)
			}
		}
		assert.Equal(t, []uint{want.ID}, batchIDs, "full batch")

		var pagedIDs []uint
		cursor := ""
		for range 1000 {
			page, _, _, _, err := ds.GetWindowsProfileReconcileSnapshot(ctx, cursor, 1)
			require.NoError(t, err)
			if len(page) == 0 {
				break
			}
			if page[0].UUID == hostUUID {
				pagedIDs = append(pagedIDs, page[0].HostID)
			}
			cursor = page[0].UUID
		}
		assert.Equal(t, []uint{want.ID}, pagedIDs, "pages of one host")

		perHost, err := ds.GetWindowsMDMHostForReconcile(ctx, hostUUID)
		require.NoError(t, err)
		require.NotNil(t, perHost)
		assert.Equal(t, want.ID, perHost.HostID, "per-host loader")
	}

	verbs := func(hostUUID string) []string {
		var out []string
		for _, raw := range rawWindowsCommandsForHost(t, ds, hostUUID) {
			if strings.Contains(raw, "<Delete>") {
				out = append(out, "Delete")
			} else {
				out = append(out, "Install")
			}
		}
		slices.Sort(out)
		return out
	}
	// Mirrors what a device ack of every sent command leaves behind: an install becomes verified and a remove's row is deleted.
	ack := func() {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			if _, err := q.ExecContext(ctx, `DELETE FROM host_mdm_windows_profiles WHERE operation_type = ? AND status = ?`,
				fleet.MDMOperationTypeRemove, fleet.MDMDeliveryPending); err != nil {
				return err
			}
			_, err := q.ExecContext(ctx, `UPDATE host_mdm_windows_profiles SET status = ? WHERE status = ?`,
				fleet.MDMDeliveryVerified, fleet.MDMDeliveryPending)
			return err
		})
	}
	requireOneDelivery := func(t *testing.T, hostUUID string, wantFirst []string) {
		require.NoError(t, service.ReconcileWindowsProfiles(ctx, ds, ds.logger, false))
		ack()
		require.Equal(t, wantFirst, verbs(hostUUID), "tick 1")
		for tick := 2; tick <= 4; tick++ {
			require.NoError(t, service.ReconcileWindowsProfiles(ctx, ds, ds.logger, false))
			ack()
			assert.Equal(t, wantFirst, verbs(hostUUID), "tick %d enqueued a command after the first delivery was acked", tick)
		}
	}

	t.Run("newer row on the fleet with the profile", func(t *testing.T) {
		sharedUUID := strings.ToUpper(uuid.NewString())
		hNoTeam := newHost("dup-a-no-team", sharedUUID, nil)
		windowsEnroll(t, ds, hNoTeam)
		hTeam := newHost("dup-a-fleet-a", sharedUUID, &team.ID)
		setMDMEnrolled(hTeam, true)
		other := newHost("dup-a-other", strings.ToUpper(uuid.NewString()), &team.ID)
		windowsEnroll(t, ds, other)

		requireReconcilesRow(t, sharedUUID, hNoTeam)
		requireOneDelivery(t, sharedUUID, nil)
		assert.Equal(t, []string{"Install"}, verbs(other.UUID), "a host with its own UUID gets the profile once")
	})

	t.Run("newer row on a fleet without the profile", func(t *testing.T) {
		sharedUUID := strings.ToUpper(uuid.NewString())
		hTeam := newHost("dup-b-fleet-a", sharedUUID, &team.ID)
		windowsEnroll(t, ds, hTeam)
		installWindowsProfilesAsVerified(t, ds, []string{sharedUUID}, []string{profUUID})
		hNoTeam := newHost("dup-b-no-team", sharedUUID, nil)
		setMDMEnrolled(hNoTeam, true)

		requireReconcilesRow(t, sharedUUID, hTeam)
		requireOneDelivery(t, sharedUUID, []string{"Install"})
	})

	t.Run("newest row not enrolled in MDM", func(t *testing.T) {
		sharedUUID := strings.ToUpper(uuid.NewString())
		hTeam := newHost("dup-c-fleet-a", sharedUUID, &team.ID)
		windowsEnroll(t, ds, hTeam)
		hNoTeam := newHost("dup-c-no-team", sharedUUID, nil)
		setMDMEnrolled(hNoTeam, false)

		requireReconcilesRow(t, sharedUUID, hTeam)
		requireOneDelivery(t, sharedUUID, []string{"Install"})
	})

	t.Run("older row with the fleetd host identifier", func(t *testing.T) {
		sharedUUID := strings.ToUpper(uuid.NewString())
		hFleetd := newHost("dup-g-fleetd", sharedUUID, &team.ID)
		windowsEnroll(t, ds, hFleetd)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE hosts SET osquery_host_id = uuid WHERE id = ?`, hFleetd.ID)
			return err
		})
		hNewer := newHost("dup-g-newer", sharedUUID, nil)
		setMDMEnrolled(hNewer, true)

		requireReconcilesRow(t, sharedUUID, hFleetd)
		requireOneDelivery(t, sharedUUID, []string{"Install"})
	})

	t.Run("older row without a host identifier", func(t *testing.T) {
		sharedUUID := strings.ToUpper(uuid.NewString())
		hOld := newHost("dup-h-old", sharedUUID, nil)
		windowsEnroll(t, ds, hOld)
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE hosts SET osquery_host_id = NULL WHERE id = ?`, hOld.ID)
			return err
		})
		hNew := newHost("dup-h-new", sharedUUID, &team.ID)
		setMDMEnrolled(hNew, true)

		requireReconcilesRow(t, sharedUUID, hOld)
		requireOneDelivery(t, sharedUUID, nil)
	})

	t.Run("rows whose UUIDs differ only in letter case", func(t *testing.T) {
		for _, olderLower := range []bool{true, false} {
			hostUUID := strings.ToUpper(uuid.NewString())
			olderUUID, newerUUID := strings.ToLower(hostUUID), hostUUID
			if !olderLower {
				olderUUID, newerUUID = newerUUID, olderUUID
			}
			hOld := newHost(fmt.Sprintf("dup-e-old-%t", olderLower), olderUUID, &team.ID)
			windowsEnroll(t, ds, hOld)
			installWindowsProfilesAsVerified(t, ds, []string{olderUUID}, []string{profUUID})
			hNew := newHost(fmt.Sprintf("dup-e-new-%t", olderLower), newerUUID, &team.ID)
			setMDMEnrolled(hNew, true)

			requireReconcilesRow(t, olderUUID, hOld)
			requireOneDelivery(t, olderUUID, []string{"Install"})
		}
	})

	t.Run("newest row on another platform", func(t *testing.T) {
		sharedUUID := strings.ToUpper(uuid.NewString())
		hTeam := newHost("dup-d-fleet-a", sharedUUID, &team.ID)
		windowsEnroll(t, ds, hTeam)
		hMac := test.NewHost(t, ds, "dup-d-mac", "10.0.0.1", "dup-d-mac-key", sharedUUID, time.Now(), test.WithPlatform("darwin"))
		setMDMEnrolled(hMac, true)

		requireReconcilesRow(t, sharedUUID, hTeam)
		requireOneDelivery(t, sharedUUID, []string{"Install"})
	})
}

func testMDMWindowsSetEnrollmentFleetdPresent(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	fleetdPresent := func(t *testing.T, device *fleet.MDMWindowsEnrolledDevice) bool {
		loaded, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, device.MDMDeviceID)
		require.NoError(t, err)
		return loaded.FleetdPresentAt != nil
	}

	t.Run("a re-enrollment or upsert starts unset", func(t *testing.T) {
		device := insertWindowsEnrollment(t, ds, "hw-fleetd-reenroll", "")
		require.NoError(t, ds.MDMWindowsSetEnrollmentFleetdPresent(ctx, device.ID, ""))
		require.True(t, fleetdPresent(t, device))
		// A racing duplicate enrollment request clears the flag.
		require.False(t, fleetdPresent(t, insertWindowsEnrollment(t, ds, device.MDMHardwareID, "")))
		_, err := ds.MDMWindowsDeleteEnrolledDeviceOnReenrollment(ctx, device.MDMHardwareID)
		require.NoError(t, err)
		require.False(t, fleetdPresent(t, insertWindowsEnrollment(t, ds, device.MDMHardwareID, "")))
	})

	t.Run("cleared when the enrollment is relinked", func(t *testing.T) {
		previous := newOneTimeSecretTestHost(t, ds, "windows", nil)
		next := newOneTimeSecretTestHost(t, ds, "windows", nil)
		device := insertWindowsEnrollment(t, ds, "hw-fleetd-relink", previous.UUID)
		require.NoError(t, ds.MDMWindowsSetEnrollmentFleetdPresent(ctx, device.ID, previous.UUID))
		require.True(t, fleetdPresent(t, device))

		// Delete the previous host so the live-host guard allows the relink (simulates a re-image
		// where the admin deleted the old host record first).
		require.NoError(t, ds.DeleteHost(ctx, previous.ID))

		linkWindowsEnrollment(t, ds, device, next)
		require.False(t, fleetdPresent(t, device), "presence on the previous host says nothing about the next one")

		require.NoError(t, ds.MDMWindowsSetEnrollmentFleetdPresent(ctx, device.ID, previous.UUID))
		require.False(t, fleetdPresent(t, device), "a check of the previous host that raced the relink must not set it")

		require.NoError(t, ds.MDMWindowsSetEnrollmentFleetdPresent(ctx, device.ID, next.UUID))
		require.True(t, fleetdPresent(t, device))
	})
}

func testUpdateMDMWindowsEnrollmentsHostUUIDLiveHostGuard(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	newEnrollment := func(t *testing.T, hostUUID string) *fleet.MDMWindowsEnrolledDevice {
		t.Helper()
		d := &fleet.MDMWindowsEnrolledDevice{
			MDMDeviceID:            uuid.New().String(),
			MDMHardwareID:          uuid.New().String() + uuid.New().String(),
			MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
			MDMDeviceType:          "CIMClient_Windows",
			MDMDeviceName:          "DESKTOP-GUARD",
			MDMEnrollType:          "Device",
			MDMEnrollUserID:        "user@example.com",
			MDMEnrollProtoVersion:  "5.0",
			MDMEnrollClientVersion: "10.0.22621",
			HostUUID:               hostUUID,
		}
		require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, d))
		return d
	}

	t.Run("unlinked enrollment can be claimed by any host", func(t *testing.T) {
		host := newOneTimeSecretTestHost(t, ds, "windows", nil)
		device := newEnrollment(t, "")
		updated, err := ds.UpdateMDMWindowsEnrollmentsHostUUID(ctx, host.ID, host.UUID, device.MDMDeviceID)
		require.NoError(t, err)
		require.True(t, updated)
	})

	t.Run("relink refused when current host is live", func(t *testing.T) {
		victim := newOneTimeSecretTestHost(t, ds, "windows", nil)
		attacker := newOneTimeSecretTestHost(t, ds, "windows", nil)
		device := newEnrollment(t, victim.UUID)

		updated, err := ds.UpdateMDMWindowsEnrollmentsHostUUID(ctx, attacker.ID, attacker.UUID, device.MDMDeviceID)
		require.NoError(t, err)
		require.False(t, updated, "relink to a different host must be refused when the current host is live")
		ownerID, err := ds.GetWindowsMDMUUIDOwner(ctx, attacker.UUID)
		require.NoError(t, err)
		require.Zero(t, ownerID, "a refused link must not claim the UUID")

		// Verify enrollment still belongs to victim.
		got, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, device.MDMDeviceID)
		require.NoError(t, err)
		require.Equal(t, victim.UUID, got.HostUUID)
	})

	t.Run("relink allowed when current host is deleted", func(t *testing.T) {
		victim := newOneTimeSecretTestHost(t, ds, "windows", nil)
		replacement := newOneTimeSecretTestHost(t, ds, "windows", nil)
		device := newEnrollment(t, victim.UUID)

		require.NoError(t, ds.DeleteHost(ctx, victim.ID))

		updated, err := ds.UpdateMDMWindowsEnrollmentsHostUUID(ctx, replacement.ID, replacement.UUID, device.MDMDeviceID)
		require.NoError(t, err)
		require.True(t, updated, "relink must succeed when the current host was deleted")

		got, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, device.MDMDeviceID)
		require.NoError(t, err)
		require.Equal(t, replacement.UUID, got.HostUUID)
	})

	t.Run("deleted-host marker does not let another live host take the enrollment", func(t *testing.T) {
		victim := newOneTimeSecretTestHost(t, ds, "windows", nil)
		attacker := newOneTimeSecretTestHost(t, ds, "windows", nil)
		device := newEnrollment(t, victim.UUID)

		// Set the deleted-host marker while the host is still live (edge case: two host rows
		// sharing a UUID, stale one deleted, marker lands on the live enrollment).
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx,
				`UPDATE mdm_windows_enrollments SET deleted_host_team_id = 1 WHERE mdm_device_id = ?`,
				device.MDMDeviceID)
			return err
		})

		updated, err := ds.UpdateMDMWindowsEnrollmentsHostUUID(ctx, attacker.ID, attacker.UUID, device.MDMDeviceID)
		require.NoError(t, err)
		require.False(t, updated, "another host must not take the enrollment even with the deleted-host marker")

		// But the same host can still re-link (the marker triggers the first WHERE condition).
		updated, err = ds.UpdateMDMWindowsEnrollmentsHostUUID(ctx, victim.ID, victim.UUID, device.MDMDeviceID)
		require.NoError(t, err)
		require.True(t, updated, "same host must be able to re-link when the deleted-host marker is set")
	})

	t.Run("same host re-reports unchanged", func(t *testing.T) {
		host := newOneTimeSecretTestHost(t, ds, "windows", nil)
		device := newEnrollment(t, host.UUID)

		updated, err := ds.UpdateMDMWindowsEnrollmentsHostUUID(ctx, host.ID, host.UUID, device.MDMDeviceID)
		require.NoError(t, err)
		require.False(t, updated, "same host re-reporting should be a no-op")
	})
}

func testMDMWindowsClaimEnrolledActivity(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	newEnrollment := func() *fleet.MDMWindowsEnrolledDevice {
		d := &fleet.MDMWindowsEnrolledDevice{
			MDMDeviceID:            uuid.New().String(),
			MDMHardwareID:          uuid.New().String() + uuid.New().String(),
			MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
			MDMDeviceType:          "CIMClient_Windows",
			MDMDeviceName:          "DESKTOP-CLAIM",
			MDMEnrollType:          "AzureADJoin",
			MDMEnrollUserID:        "user@example.com",
			MDMEnrollProtoVersion:  "5.0",
			MDMEnrollClientVersion: "10.0.19045.2965",
		}
		require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, d))
		return d
	}

	now := time.Now().UTC().Truncate(time.Microsecond)

	t.Run("first caller wins and later callers do not", func(t *testing.T) {
		device := newEnrollment()

		loaded, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, device.MDMDeviceID)
		require.NoError(t, err)
		require.Nil(t, loaded.EnrolledActivityAt, "a new enrollment starts unclaimed")

		claimed, err := ds.MDMWindowsClaimEnrolledActivity(ctx, device.MDMHardwareID, now)
		require.NoError(t, err)
		require.True(t, claimed)

		claimed, err = ds.MDMWindowsClaimEnrolledActivity(ctx, device.MDMHardwareID, now.Add(time.Second))
		require.NoError(t, err)
		require.False(t, claimed, "a second caller must not record a duplicate activity")

		loaded, err = ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, device.MDMDeviceID)
		require.NoError(t, err)
		require.NotNil(t, loaded.EnrolledActivityAt, "the claim is what marks the enrollment as announced")
	})

	t.Run("unknown hardware id claims nothing", func(t *testing.T) {
		claimed, err := ds.MDMWindowsClaimEnrolledActivity(ctx, uuid.New().String(), now)
		require.NoError(t, err)
		require.False(t, claimed)
	})

	t.Run("release restores claimability, and only for the timestamp claimed", func(t *testing.T) {
		device := newEnrollment()
		claimed, err := ds.MDMWindowsClaimEnrolledActivity(ctx, device.MDMHardwareID, now)
		require.NoError(t, err)
		require.True(t, claimed)

		// A release carrying a different timestamp belongs to some other claim and must not clear this one.
		require.NoError(t, ds.MDMWindowsReleaseEnrolledActivityClaim(ctx, device.MDMHardwareID, now.Add(time.Hour)))
		claimed, err = ds.MDMWindowsClaimEnrolledActivity(ctx, device.MDMHardwareID, now)
		require.NoError(t, err)
		require.False(t, claimed, "a mismatched release must leave the claim in place")

		require.NoError(t, ds.MDMWindowsReleaseEnrolledActivityClaim(ctx, device.MDMHardwareID, now))
		claimed, err = ds.MDMWindowsClaimEnrolledActivity(ctx, device.MDMHardwareID, now)
		require.NoError(t, err)
		require.True(t, claimed, "releasing a failed activity write must let a later session retry")
	})

	t.Run("re-enrollment is claimable again", func(t *testing.T) {
		device := newEnrollment()
		claimed, err := ds.MDMWindowsClaimEnrolledActivity(ctx, device.MDMHardwareID, now)
		require.NoError(t, err)
		require.True(t, claimed)

		_, err = ds.MDMWindowsDeleteEnrolledDeviceOnReenrollment(ctx, device.MDMHardwareID)
		require.NoError(t, err)
		reEnrolled := &fleet.MDMWindowsEnrolledDevice{
			MDMDeviceID:            uuid.New().String(),
			MDMHardwareID:          device.MDMHardwareID,
			MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
			MDMDeviceType:          "CIMClient_Windows",
			MDMDeviceName:          "DESKTOP-CLAIM",
			MDMEnrollType:          "AzureADJoin",
			MDMEnrollUserID:        "user@example.com",
			MDMEnrollProtoVersion:  "5.0",
			MDMEnrollClientVersion: "10.0.19045.2965",
		}
		require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, reEnrolled))

		claimed, err = ds.MDMWindowsClaimEnrolledActivity(ctx, reEnrolled.MDMHardwareID, now)
		require.NoError(t, err)
		require.True(t, claimed, "a re-enrollment must get its own mdm_enrolled activity")
	})

	t.Run("upsert over an existing row keeps the claim", func(t *testing.T) {
		// Same hardware id, so the insert takes the ON DUPLICATE KEY UPDATE branch. That branch is only reachable when
		// two enrollment requests race (a real re-enrollment deletes the row first), and clearing the claim there
		// would let the enrollment be announced a second time.
		device := newEnrollment()
		claimed, err := ds.MDMWindowsClaimEnrolledActivity(ctx, device.MDMHardwareID, now)
		require.NoError(t, err)
		require.True(t, claimed)

		require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, device))

		claimed, err = ds.MDMWindowsClaimEnrolledActivity(ctx, device.MDMHardwareID, now)
		require.NoError(t, err)
		require.False(t, claimed, "a racing duplicate enrollment request must not re-announce the enrollment")
	})
}

func testMDMWindowsUnlinkedEnrollmentHardwareSerial(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	newEnrollment := func(hostUUID string) *fleet.MDMWindowsEnrolledDevice {
		d := &fleet.MDMWindowsEnrolledDevice{
			MDMDeviceID:            uuid.New().String(),
			MDMHardwareID:          uuid.New().String() + uuid.New().String(),
			MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
			MDMDeviceType:          "CIMClient_Windows",
			MDMDeviceName:          "DESKTOP-SERIAL",
			MDMEnrollType:          "AzureADJoin",
			MDMEnrollUserID:        "user@example.com",
			MDMEnrollProtoVersion:  "5.0",
			MDMEnrollClientVersion: "10.0.19045.2965",
			HostUUID:               hostUUID,
		}
		require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, d))
		return d
	}
	serialOf := func(mdmDeviceID string) *string {
		got, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, mdmDeviceID)
		require.NoError(t, err)
		return got.HardwareSerial
	}

	unlinked := newEnrollment("")
	require.NoError(t, ds.MDMWindowsSaveUnlinkedEnrollmentHardwareSerial(ctx, unlinked.MDMDeviceID, "SER-1"))
	require.NotNil(t, serialOf(unlinked.MDMDeviceID))
	require.Equal(t, "SER-1", *serialOf(unlinked.MDMDeviceID))

	// Saving against a linked enrollment is a no-op: the serial stays nil.
	linked := newEnrollment("11111111-1111-1111-1111-111111111111")
	require.NoError(t, ds.MDMWindowsSaveUnlinkedEnrollmentHardwareSerial(ctx, linked.MDMDeviceID, "SER-2"))
	require.Nil(t, serialOf(linked.MDMDeviceID))
	require.Equal(t, "SER-1", *serialOf(unlinked.MDMDeviceID))
}

func testWindowsEnrollmentDefaultFleet(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Unset: nil team id, empty name.
	teamID, teamName, err := ds.GetWindowsEnrollmentDefaultFleet(ctx)
	require.NoError(t, err)
	require.Nil(t, teamID)
	require.Empty(t, teamName)

	// Set to an existing team.
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "Windows Workstations"})
	require.NoError(t, err)
	require.NoError(t, ds.SetWindowsEnrollmentDefaultFleet(ctx, &team.ID))
	teamID, teamName, err = ds.GetWindowsEnrollmentDefaultFleet(ctx)
	require.NoError(t, err)
	require.NotNil(t, teamID)
	require.Equal(t, team.ID, *teamID)
	require.Equal(t, "Windows Workstations", teamName)

	// The name is resolved at read time via the join, so a rename shows up without touching the setting.
	team.Name = "Windows Laptops"
	_, err = ds.SaveTeam(ctx, team)
	require.NoError(t, err)
	teamID, teamName, err = ds.GetWindowsEnrollmentDefaultFleet(ctx)
	require.NoError(t, err)
	require.NotNil(t, teamID)
	require.Equal(t, team.ID, *teamID)
	require.Equal(t, "Windows Laptops", teamName)

	// Clear with nil.
	require.NoError(t, ds.SetWindowsEnrollmentDefaultFleet(ctx, nil))
	teamID, teamName, err = ds.GetWindowsEnrollmentDefaultFleet(ctx)
	require.NoError(t, err)
	require.Nil(t, teamID)
	require.Empty(t, teamName)

	// Set again, then delete the team: the FK nulls the reference.
	require.NoError(t, ds.SetWindowsEnrollmentDefaultFleet(ctx, &team.ID))
	require.NoError(t, ds.DeleteTeam(ctx, team.ID))
	teamID, teamName, err = ds.GetWindowsEnrollmentDefaultFleet(ctx)
	require.NoError(t, err)
	require.Nil(t, teamID)
	require.Empty(t, teamName)
}

// The ZTDID is the exact key that links an Autopilot pending host to its MDM enrollment.
func testMDMWindowsEnrollmentZTDRegistrationID(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	const ztdID = "efdb13f9-44d6-4f99-a93f-08833fccef82"

	hostUUID := uuid.NewString()
	deviceID := insertWindowsEnrolledDevice(t, ctx, ds, windowsEnrollmentFixture{
		deviceNameSuffix:  "ZTD",
		hostUUID:          hostUUID,
		ztdRegistrationID: ztdID,
	})

	insertWindowsEnrolledDevice(t, ctx, ds, windowsEnrollmentFixture{
		deviceNameSuffix:  "ZTD-UNLINKED",
		ztdRegistrationID: ztdID,
	})

	cases := []struct {
		name string
		load func() (*fleet.MDMWindowsEnrolledDevice, error)
	}{
		{"by device id", func() (*fleet.MDMWindowsEnrolledDevice, error) {
			return ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, deviceID)
		}},
		{"by host uuid", func() (*fleet.MDMWindowsEnrolledDevice, error) {
			return ds.MDMWindowsGetEnrolledDeviceWithHostUUID(ctx, hostUUID)
		}},
		{"unlinked by device name", func() (*fleet.MDMWindowsEnrolledDevice, error) {
			return ds.MDMWindowsGetUnlinkedEnrolledDeviceWithDeviceName(ctx, "DESKTOP-ZTD-UNLINKED")
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := c.load()
			require.NoError(t, err)
			require.Equal(t, ztdID, got.ZTDRegistrationID)
		})
	}

	// A re-enrollment that carries no ZTDID must not erase the one already captured. Re-enrolling means upserting the
	// same mdm_hardware_id, which is the table's unique key.
	enrolled, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, deviceID)
	require.NoError(t, err)
	require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, &fleet.MDMWindowsEnrolledDevice{
		MDMDeviceID:            deviceID,
		MDMHardwareID:          enrolled.MDMHardwareID,
		MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
		MDMDeviceType:          "CIMClient_Windows",
		MDMDeviceName:          "DESKTOP-ZTD",
		MDMEnrollType:          "ProgrammaticEnrollment",
		MDMEnrollProtoVersion:  "5.0",
		MDMEnrollClientVersion: "10.0.19045.2965",
		HostUUID:               hostUUID,
	}))
	got, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, deviceID)
	require.NoError(t, err)
	require.Equal(t, ztdID, got.ZTDRegistrationID, "a re-enrollment without a ZTDID keeps the stored one")
}

func testDeleteMDMWindowsConfigProfileWithPolicyAutomation(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "windows-policy-automation"})
	require.NoError(t, err)

	newProfile := func(name, locURI string) *fleet.MDMWindowsConfigProfile {
		p := windowsConfigProfileForTest(t, name, locURI)
		p.TeamID = &tm.ID
		return p
	}

	profA, err := ds.NewMDMWindowsConfigProfile(ctx, *newProfile("A", "./Device/A"), nil)
	require.NoError(t, err)
	profB, err := ds.NewMDMWindowsConfigProfile(ctx, *newProfile("B", "./Device/B"), nil)
	require.NoError(t, err)

	pol, err := ds.NewTeamPolicy(ctx, tm.ID, nil, fleet.PolicyPayload{
		Name:        "resend A",
		Query:       "SELECT 1;",
		Platform:    "windows",
		ProfileUUID: &profA.ProfileUUID,
	})
	require.NoError(t, err)
	// a deleted policy lets go of its profile right away, before the cleanup that removes the policy runs
	polB, err := ds.NewTeamPolicy(ctx, tm.ID, nil, fleet.PolicyPayload{
		Name:        "resend B",
		Query:       "SELECT 1;",
		Platform:    "windows",
		ProfileUUID: &profB.ProfileUUID,
	})
	require.NoError(t, err)
	_, err = ds.DeleteTeamPolicies(ctx, tm.ID, []uint{polB.ID})
	require.NoError(t, err)

	batchSet := func(profiles []*fleet.MDMWindowsConfigProfile) error {
		return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
			_, _, err := ds.batchSetMDMWindowsProfilesDB(ctx, tx, &tm.ID, profiles, nil)
			return err
		})
	}

	requireConflict := func(err error, wantMsg string) {
		var conflictErr *fleet.ConflictError
		require.ErrorAs(t, err, &conflictErr)
		require.ErrorContains(t, err, wantMsg)
	}
	const batchConflictMsg = "Couldn't delete. Policy automations use one or more of the profiles being deleted. " +
		"Please disable policy automations for the profiles being deleted and try again."

	// deleting the profile used by the policy automation returns a conflict with a
	// user-friendly message instead of the raw foreign key error.
	requireConflict(ds.DeleteMDMWindowsConfigProfile(ctx, profA.ProfileUUID),
		"Couldn't delete. Policy automations use this profile. Please disable policy automations for this profile and try again.")

	// batch-setting a new set of profiles that would delete the profile used by the
	// policy automation returns a conflict mentioning the profiles being deleted.
	requireConflict(batchSet([]*fleet.MDMWindowsConfigProfile{newProfile("B", "./Device/B")}), batchConflictMsg)

	// the same applies when the batch deletes every profile of the team
	requireConflict(batchSet(nil), batchConflictMsg)

	// profiles are still there
	_, err = ds.GetMDMWindowsConfigProfile(ctx, profA.ProfileUUID)
	require.NoError(t, err)
	_, err = ds.GetMDMWindowsConfigProfile(ctx, profB.ProfileUUID)
	require.NoError(t, err)

	// once the policy automation is disabled, both deletes succeed
	pol.ResendAppleProfileUUID = nil
	pol.ResendWindowsProfileUUID = nil
	require.NoError(t, ds.SavePolicy(ctx, pol, false, false))

	require.NoError(t, ds.DeleteMDMWindowsConfigProfile(ctx, profA.ProfileUUID))
	require.NoError(t, batchSet(nil))
	_, err = ds.GetMDMWindowsConfigProfile(ctx, profB.ProfileUUID)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

// testWindowsProfileRetryOnDeviceFailure covers the device-reported failure path. An install profile the host rejects
// goes back to "pending" (NULL status) and consumes one retry per attempt; only once the budget is gone does the
// failure become terminal and surface the device's error.
func testWindowsProfileRetryOnDeviceFailure(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	host := test.NewHost(t, ds, "wretry", "10.0.0.42", "wretry-key", "wretry-uuid", time.Now())

	const (
		profileUUID = "w-retry-prof"
		commandUUID = "cmd-retry"
		deviceError = "./Device/Vendor/MSFT/Policy/Config/L1: status 400"
	)

	pending := fleet.MDMDeliveryPending
	require.NoError(t, ds.BulkUpsertMDMWindowsHostProfiles(ctx, []*fleet.MDMWindowsBulkUpsertHostProfilePayload{{
		ProfileUUID:   profileUUID,
		ProfileName:   "retry-profile",
		HostUUID:      host.UUID,
		CommandUUID:   commandUUID,
		OperationType: fleet.MDMOperationTypeInstall,
		Status:        &pending,
		Checksum:      []byte{1},
	}}))

	reportFailure := func(t *testing.T) {
		t.Helper()
		failed := fleet.MDMDeliveryFailed
		_, err := updateMDMWindowsHostProfileStatusFromResponseDB(ctx, ds.writer(ctx),
			[]*fleet.MDMWindowsProfilePayload{{
				HostUUID:    host.UUID,
				CommandUUID: commandUUID,
				Status:      &failed,
				Detail:      deviceError,
			}},
			fleet.WindowsUserContextPresent, true)
		require.NoError(t, err)
	}

	for attempt := 1; attempt <= mdm.MaxWindowsProfileRetries; attempt++ {
		reportFailure(t)
		status, detail, retries := readWindowsHostProfile(t, ds, host.UUID, profileUUID)
		require.Empty(t, status, "attempt %d must leave the profile queued for another try", attempt)
		require.Empty(t, detail, "attempt %d must not leave the failed attempt's error on a pending profile", attempt)
		require.Equal(t, attempt, retries)
	}

	// Budget exhausted: the next device failure is terminal and the device's error is surfaced to the admin.
	reportFailure(t)
	status, detail, retries := readWindowsHostProfile(t, ds, host.UUID, profileUUID)
	require.Equal(t, fleet.MDMDeliveryFailed, status)
	require.Equal(t, deviceError, detail)
	require.Equal(t, mdm.MaxWindowsProfileRetries, retries)

	// Terminal failures must reach the rollup that GetMDMWindowsProfilesSummary reads.
	require.Equal(t, string(fleet.MDMDeliveryFailed), readWindowsProfilesStatusRollup(t, ds)[host.UUID])
}

// testSaveResponseFailedProfileDetail covers the detail recorded when a device rejects a profile for good: each command's
// LocURI as the profile wrote it, followed by the device's status.
func testSaveResponseFailedProfileDetail(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	_, _, err := ds.UpsertSecretVariables(ctx, []fleet.SecretVariable{{Name: "WIFI_SSID", Value: "corp-net"}})
	require.NoError(t, err)

	cases := []struct {
		name   string
		locURI string
	}{
		{"literal LocURI", "./Device/Vendor/MSFT/WiFi/Profile/guest/WlanXml"},
		{"custom variable", "./Device/Vendor/MSFT/WiFi/Profile/$FLEET_SECRET_WIFI_SSID/WlanXml"},
		{"custom variable that no longer exists", "./Device/Vendor/MSFT/WiFi/Profile/$FLEET_SECRET_DELETED/WlanXml"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			device := createEnrolledDevice(t, ds)
			commandUUID := uuid.NewString()
			require.NoError(t, insertWindowsMDMCommandForEnrollments(t, ds, &fleet.MDMWindowsCommand{
				CommandUUID: commandUUID,
				RawCommand: fmt.Appendf(nil,
					`<Replace><CmdID>%s</CmdID><Item><Target><LocURI>%s</LocURI></Target><Data>x</Data></Item></Replace>`,
					commandUUID, tc.locURI),
			}, device))

			// No retries left, so the rejection is terminal and its detail is kept.
			profileUUID := "w" + uuid.NewString()
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(ctx, `
INSERT INTO host_mdm_windows_profiles (host_uuid, status, operation_type, command_uuid, profile_name, profile_uuid, retries)
VALUES (?, 'pending', 'install', ?, 'wifi', ?, ?)`, device.HostUUID, commandUUID, profileUUID, mdm.MaxWindowsProfileRetries)
				return err
			})

			_, err := ds.MDMWindowsSaveResponse(ctx, device, createResponseAsEnrichedSyncML(t, device, []enrichResponseEntry{
				{Type: "Replace", StatusCode: 400, UUID: commandUUID},
			}), nil)
			require.NoError(t, err)

			status, detail, _ := readWindowsHostProfile(t, ds, device.HostUUID, profileUUID)
			require.Equal(t, fleet.MDMDeliveryFailed, status)
			require.Equal(t, tc.locURI+": status 400", detail)
		})
	}
}

func testMDMWindowsFailUndeliverableCommand(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	device := createEnrolledDevice(t, ds)
	// The same command and profile are pending for another host, which must be left alone.
	other := createEnrolledDevice(t, ds)

	cmd := &fleet.MDMWindowsCommand{
		CommandUUID:  uuid.NewString(),
		RawCommand:   []byte(`<Replace><CmdID>c</CmdID><Item><Target><LocURI>./Device/A</LocURI></Target></Item></Replace>`),
		TargetLocURI: "./Device/A",
	}
	require.NoError(t, insertWindowsMDMCommandForEnrollments(t, ds, cmd, device, other))

	const profileUUID = "w-undeliverable"
	pending := fleet.MDMDeliveryPending
	var profiles []*fleet.MDMWindowsBulkUpsertHostProfilePayload
	for _, d := range []*fleet.MDMWindowsEnrolledDevice{device, other} {
		profiles = append(profiles, &fleet.MDMWindowsBulkUpsertHostProfilePayload{
			ProfileUUID:   profileUUID,
			ProfileName:   "undeliverable",
			HostUUID:      d.HostUUID,
			CommandUUID:   cmd.CommandUUID,
			OperationType: fleet.MDMOperationTypeInstall,
			Status:        &pending,
			Checksum:      []byte{1},
		})
	}
	require.NoError(t, ds.BulkUpsertMDMWindowsHostProfiles(ctx, profiles))

	const reason = `Fleet couldn't deliver the command: <a> & "b"`
	require.NoError(t, ds.MDMWindowsFailUndeliverableCommand(ctx, device, cmd.CommandUUID, reason))

	pendingCmds, err := ds.MDMWindowsGetPendingCommands(ctx, device.ID)
	require.NoError(t, err)
	require.Empty(t, pendingCmds)
	pendingCmds, err = ds.MDMWindowsGetPendingCommands(ctx, other.ID)
	require.NoError(t, err)
	require.Len(t, pendingCmds, 1)

	results, err := ds.GetMDMWindowsCommandResults(ctx, cmd.CommandUUID, device.HostUUID)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Equal(t, syncml.CmdStatusBadRequest, results[0].Status)
	var resp struct {
		Status struct {
			CmdRef string `xml:"CmdRef"`
			Data   string `xml:"Data"`
			Reason string `xml:"Item>Data"`
		} `xml:"SyncBody>Status"`
	}
	require.NoError(t, xml.Unmarshal(results[0].Result, &resp), "the response must be valid SyncML: %s", results[0].Result)
	require.Equal(t, cmd.CommandUUID, resp.Status.CmdRef)
	require.Equal(t, syncml.CmdStatusBadRequest, resp.Status.Data)
	require.Equal(t, reason, resp.Status.Reason)
	// The UI shows the raw response, so only what XML requires is escaped.
	require.Contains(t, string(results[0].Result), `couldn't deliver the command: &lt;a&gt; &amp; "b"`)

	// The profile goes back for another try, like one the device rejected.
	status, detail, retries := readWindowsHostProfile(t, ds, device.HostUUID, profileUUID)
	require.Empty(t, status)
	require.Empty(t, detail)
	require.Equal(t, 1, retries)
	status, _, retries = readWindowsHostProfile(t, ds, other.HostUUID, profileUUID)
	require.Equal(t, fleet.MDMDeliveryPending, status)
	require.Zero(t, retries)

	// A command that's no longer pending is left alone.
	require.NoError(t, ds.MDMWindowsFailUndeliverableCommand(ctx, device, cmd.CommandUUID, "a later reason"))
	var responses int
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &responses,
		`SELECT COUNT(*) FROM windows_mdm_responses WHERE enrollment_id = ?`, device.ID))
	require.Equal(t, 1, responses)
}

func testMDMWindowsConflictingEnrollmentHardwareID(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	newEnrollment := func(hostUUID string) *fleet.MDMWindowsEnrolledDevice {
		return &fleet.MDMWindowsEnrolledDevice{
			MDMDeviceID:            uuid.New().String(),
			MDMHardwareID:          uuid.New().String() + uuid.New().String(),
			MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
			MDMDeviceType:          "CIMClient_Windows",
			MDMDeviceName:          "DESKTOP-CONFLICT",
			MDMEnrollType:          "AzureADJoin",
			MDMEnrollProtoVersion:  "5.0",
			MDMEnrollClientVersion: "10.0.19045.2965",
			HostUUID:               hostUUID,
		}
	}

	hostUUID := uuid.New().String()

	t.Run("an unclaimed host has no conflict", func(t *testing.T) {
		conflicted, conflict, err := ds.MDMWindowsConflictingEnrollmentHardwareID(ctx, hostUUID, "some-hardware-id")
		require.NoError(t, err)
		assert.False(t, conflicted)
		assert.Empty(t, conflict)
	})

	t.Run("an empty host uuid has no conflict", func(t *testing.T) {
		// Every enrollment starts unlinked, so an empty UUID must never be reported as claimed by all of them.
		conflicted, conflict, err := ds.MDMWindowsConflictingEnrollmentHardwareID(ctx, "", "some-hardware-id")
		require.NoError(t, err)
		assert.False(t, conflicted)
		assert.Empty(t, conflict)
	})

	incumbent := newEnrollment(hostUUID)
	require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, incumbent))

	t.Run("the same hardware re-enrolling is not a conflict", func(t *testing.T) {
		conflicted, conflict, err := ds.MDMWindowsConflictingEnrollmentHardwareID(ctx, hostUUID, incumbent.MDMHardwareID)
		require.NoError(t, err)
		assert.False(t, conflicted, "a device must always be able to reclaim the host it already holds")
		assert.Empty(t, conflict)
	})

	t.Run("different hardware claiming the same host conflicts", func(t *testing.T) {
		claimant := newEnrollment("")
		require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, claimant))

		conflicted, conflict, err := ds.MDMWindowsConflictingEnrollmentHardwareID(ctx, hostUUID, claimant.MDMHardwareID)
		require.NoError(t, err)
		assert.True(t, conflicted)
		assert.Equal(t, incumbent.MDMHardwareID, conflict, "the incumbent's hardware id is reported so it can be logged")
	})

	t.Run("re-enrolling the same hardware clears the claim", func(t *testing.T) {
		// This is what keeps legitimate re-enrollment from ever colliding with the guard, so it exercises the path
		// production actually takes: a re-enrolling device is deleted by hardware ID first
		// (MDMWindowsDeleteEnrolledDeviceOnReenrollment) and then inserted fresh, rather than upserting in place.
		rowIDForHardware := func() uint {
			var id uint
			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				return sqlx.GetContext(ctx, q, &id,
					`SELECT id FROM mdm_windows_enrollments WHERE mdm_hardware_id = ?`, incumbent.MDMHardwareID)
			})
			return id
		}
		beforeID := rowIDForHardware()

		deletedHostUUID, err := ds.MDMWindowsDeleteEnrolledDeviceOnReenrollment(ctx, incumbent.MDMHardwareID)
		require.NoError(t, err)
		require.Equal(t, hostUUID, deletedHostUUID, "the incumbent was linked, so the delete reports the host it released")
		reEnroll := newEnrollment("")
		reEnroll.MDMHardwareID = incumbent.MDMHardwareID
		require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, reEnroll))

		// The row is replaced rather than updated in place, which is what a real wiped device produced.
		assert.NotEqual(t, beforeID, rowIDForHardware(), "re-enrollment replaces the row instead of reusing it")

		conflicted, conflict, err := ds.MDMWindowsConflictingEnrollmentHardwareID(ctx, hostUUID, "brand-new-hardware-id")
		require.NoError(t, err)
		assert.False(t, conflicted, "the incumbent released the host when it re-enrolled")
		assert.Empty(t, conflict)
	})

	t.Run("an incumbent with an empty hardware id still conflicts", func(t *testing.T) {
		emptyHWHostUUID := uuid.New().String()
		emptyHWIncumbent := newEnrollment(emptyHWHostUUID)
		emptyHWIncumbent.MDMHardwareID = ""
		require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, emptyHWIncumbent))

		conflicted, conflict, err := ds.MDMWindowsConflictingEnrollmentHardwareID(ctx, emptyHWHostUUID, "claimant-hardware-id")
		require.NoError(t, err)
		assert.True(t, conflicted, "an empty-hardware-id incumbent must still block the claim")
		assert.Empty(t, conflict, "there is no id to log, which is why conflicted is the answer and not this string")
	})
}

// testMDMWindowsDeleteEnrolledDeviceOnReenrollmentReturnsHostUUID covers the host UUID the re-enrollment delete
// reports back, which is what the duplicate hardware ID warning (#50612) compares against the enrolling host. It walks
// the three states the warning has to tell apart: no enrollment for the hardware ID, an enrollment that is not linked
// to a host yet, and an enrollment linked to a host.
func testMDMWindowsDeleteEnrolledDeviceOnReenrollmentReturnsHostUUID(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	hwID := uuid.NewString() + uuid.NewString()

	_, err := ds.MDMWindowsDeleteEnrolledDeviceOnReenrollment(ctx, hwID)
	var nfe fleet.NotFoundError
	require.ErrorAs(t, err, &nfe, "a hardware ID with no enrollment must not look like a collision")

	// Enrolled, but not linked to a host yet, which is where an Entra automatic enrollment sits until serial-based
	// linking runs. Reports empty so the caller cannot mistake it for a collision.
	insertWindowsEnrolledDevice(t, ctx, ds, windowsEnrollmentFixture{hardwareID: hwID})
	got, err := ds.MDMWindowsDeleteEnrolledDeviceOnReenrollment(ctx, hwID)
	require.NoError(t, err)
	require.Empty(t, got, "an unlinked enrollment has no host to name")

	// Once linked, the host is reported. That is the only state the warning fires on.
	host := test.NewHost(t, ds, "hwid-enrolled", "10.0.0.31", "hwid-enrolled-key", "hwid-enrolled-uuid", time.Now())
	deviceID := insertWindowsEnrolledDevice(t, ctx, ds, windowsEnrollmentFixture{hardwareID: hwID})
	_, err = ds.UpdateMDMWindowsEnrollmentsHostUUID(ctx, host.ID, host.UUID, deviceID)
	require.NoError(t, err)
	got, err = ds.MDMWindowsDeleteEnrolledDeviceOnReenrollment(ctx, hwID)
	require.NoError(t, err)
	require.Equal(t, host.UUID, got)
}
