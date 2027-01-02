package mysql

// Tests for apple_mdm_enrollment.go. See that file for what belongs here.

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/nanodep/godep"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMDMAppleEnrollment(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"RotateMDMAppleAutomaticEnrollmentToken", testRotateMDMAppleAutomaticEnrollmentToken},
		{"TestDeleteMDMAppleProfilesForHost", testDeleteMDMAppleProfilesForHost},
		{"TestMDMAppleEnrollmentProfile", testMDMAppleEnrollmentProfile},
		{"TestMDMAppleResetEnrollment", testMDMAppleResetEnrollment},
		{"TestMDMAppleResetEnrollmentScimLink", testMDMAppleResetEnrollmentScimLink},
		{"TestMDMAppleResetOnReenrollment", testMDMAppleResetOnReenrollment},
		{"MDMAppleUpsertHostTvOS", testMDMAppleUpsertHostTvOS},
		{"MDMAppleUpsertHostMacToTvOS", testMDMAppleUpsertHostMacToTvOS},
		{"MDMAppleUpsertHostIOSiPadOS", testMDMAppleUpsertHostIOSIPadOS},
		{"MDMAppleUpsertHostPersonalEnrollment", testMDMAppleUpsertHostPersonalEnrollment},
		{"MDMAppleUpsertHostPersonalEnrollmentClearsStaleVitals", testMDMAppleUpsertHostPersonalEnrollmentClearsStaleVitals},
		{"MDMAppleUpsertHostEnrolledSerial", testMDMAppleUpsertHostEnrolledSerial},
		{"RejectAppleMDMCheckin", testRejectAppleMDMCheckin},
		{"CheckinTakesHostFromAgent", testAppleMDMCheckinTakesHostFromAgent},
		{"MDMAppleUpsertHostPersonalEnrollmentClearsStaleVitalsUUIDChange", testMDMAppleUpsertHostPersonalEnrollmentClearsStaleVitalsUUIDChange},
		{"MDMAppleUpsertHostEnrollmentTypeOnReenrollment", testMDMAppleUpsertHostEnrollmentTypeOnReenrollment},
		{"IngestMDMAppleDeviceFromOTAEnrollment", testIngestMDMAppleDeviceFromOTAEnrollment},
		{"IngestMDMAppleDeviceFromOTAEnrollmentEnrolledSerial", testIngestMDMAppleDeviceFromOTAEnrollmentEnrolledSerial},
		{"IngestMDMAppleDeviceFromOTAEnrollmentPersonal", testIngestMDMAppleDeviceFromOTAEnrollmentPersonal},
		{"IngestMDMAppleDeviceFromOTAEnrollmentSCIMMapping", testIngestMDMAppleDeviceFromOTAEnrollmentSCIMMapping},
		{"GetMDMAppleEnrolledDeviceDeletedFromFleet", testGetMDMAppleEnrolledDeviceDeletedFromFleet},
		{"GetNanoMDMEnrollmentDetails", testGetNanoMDMEnrollmentDetails},
		{"GetNanoMDMUserEnrollment", testGetNanoMDMUserEnrollment},
		{"GetAppleStoredAuthenticate", testGetAppleStoredAuthenticate},
		{"TestUpdateNanoMDMUserEnrollmentUsername", testUpdateNanoMDMUserEnrollmentUsername},
		{"MDMTurnOffSoftDeletesMDMCertificates", testMDMTurnOffSoftDeletesMDMCertificates},
	}

	for _, c := range cases {
		t.Helper()
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)

			c.fn(t, ds)
		})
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
		OsqueryHostID:   new("1337"),
		NodeKey:         new("1337"),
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
		OsqueryHostID:   new("1337"),
		NodeKey:         new("1337"),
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
		OsqueryHostID:   new("osquery-id"),
		NodeKey:         new("node-key"),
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
	require.Empty(t, hosts[0].UUID)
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

func testDeleteMDMAppleProfilesForHost(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	h, err := ds.NewHost(ctx, &fleet.Host{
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

func testMDMAppleResetEnrollment(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host1-name",
		OsqueryHostID: new("1337"),
		NodeKey:       new("1337"),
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
	require.NotNil(t, enrollment)
	require.Equal(t, 1, enrollment.TokenUpdateTally)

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

func testMDMAppleResetOnReenrollment(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	createBuiltinLabels(t, ds)

	newHost := func(uuidSuffix, platform string) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:      "reset-host-" + uuidSuffix,
			OsqueryHostID: new("reset-osq-" + uuidSuffix),
			NodeKey:       new("reset-key-" + uuidSuffix),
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
	require.True(t, h.RefetchRequested)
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

func testIngestMDMAppleDeviceFromOTAEnrollment(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	createBuiltinLabels(t, ds)

	for i := range 10 {
		_, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:        fmt.Sprintf("hostname_%d", i),
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-time.Duration(i) * time.Minute),
			OsqueryHostID:   new(fmt.Sprintf("osquery-host-id_%d", i)),
			NodeKey:         new(fmt.Sprintf("node-key_%d", i)),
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

func testGetNanoMDMEnrollmentDetails(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	host, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:      "test-host1-name",
		OsqueryHostID: new("1337"),
		NodeKey:       new("1337"),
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
		OsqueryHostID: new("1338"),
		NodeKey:       new("1338"),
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
		OsqueryHostID: new("1337"),
		NodeKey:       new("1337"),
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
			OsqueryHostID:   new(fmt.Sprintf("osquery-host-id_%d", i)),
			NodeKey:         new(fmt.Sprintf("node-key_%d", i)),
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
			OsqueryHostID:   new(fmt.Sprintf("osquery-host-id-byod_%d", i)),
			NodeKey:         new(fmt.Sprintf("node-key-byod_%d", i)),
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
		require.ErrorIs(t, err, sql.ErrNoRows)
	}
	ids, err := ds.ListMDMAppleEnrolledIPhoneIpadDeletedFromFleet(ctx, 10)
	require.NoError(t, err)
	require.Empty(t, ids)

	require.NotEmpty(t, hosts)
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
		require.ErrorIs(t, err, sql.ErrNoRows)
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

func testUpdateNanoMDMUserEnrollmentUsername(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	host0, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   new("host0-osquery-id"),
		NodeKey:         new("host0-node-key"),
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
		OsqueryHostID:   new("host1-osquery-id"),
		NodeKey:         new("host1-node-key"),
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
		_, err := ds.CreateHostConditionalAccessStatus(ctx, agent.ID, uuid.NewString(), "user@example.com", true)
		require.NoError(t, err)
		// what an agent request in flight, or a cached host, holds when the device takes the host
		stale, err := ds.Host(ctx, agent.ID)
		require.NoError(t, err)
		require.NotNil(t, stale.OrbitNodeKey)

		mdmCheckin(t, udid, serial)
		row := load(t, agent.ID)
		requireTaken(t, row, udid)
		require.Equal(t, &agentFleet.ID, row.TeamID, "manual enrollment keeps the host's fleet")
		_, err = ds.LoadHostConditionalAccessStatus(ctx, agent.ID)
		require.True(t, fleet.IsNotFound(err), "the agent's Entra device ID is cleared")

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

func testGetAppleStoredAuthenticate(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	authenticate := func(idKey, id, serial string) string {
		var serialEntry string
		if serial != "" {
			serialEntry = `<key>SerialNumber</key><string>` + serial + `</string>`
		}
		return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>MessageType</key><string>Authenticate</string>
<key>Topic</key><string>com.apple.mgmt.test</string>
<key>` + idKey + `</key><string>` + id + `</string>` + serialEntry + `
</dict></plist>`
	}
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		// the undecodable row's serial_number isn't returned, as only a decoded Authenticate is trusted
		_, err := q.ExecContext(ctx, `INSERT INTO nano_devices (id, serial_number, authenticate) VALUES (?, ?, ?), (?, NULL, ?), (?, ?, ?)`,
			"device-udid", "C02SERIAL", authenticate("UDID", "device-udid", "C02SERIAL"),
			"user-enrollment-id", authenticate("EnrollmentID", "user-enrollment-id", ""),
			"undecodable", "C02OTHER", "test",
		)
		return err
	})

	type stored struct {
		enrollType mdm.EnrollType
		serial     string
	}
	for id, want := range map[string]stored{
		"device-udid":        {mdm.Device, "C02SERIAL"},
		"user-enrollment-id": {mdm.UserEnrollmentDevice, ""},
		"undecodable":        {},
		"unknown":            {},
	} {
		enrollType, serial, err := ds.GetAppleStoredAuthenticate(ctx, id)
		require.NoError(t, err)
		assert.Equal(t, want, stored{enrollType, serial}, id)
	}
}
