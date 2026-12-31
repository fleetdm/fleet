package mysql

// Shared helpers for the Apple MDM datastore tests.
//
// Belongs here: helpers shared across test files, such as building profiles and declarations,
// enrolling hosts in nanoMDM, and creating commands.
//
// Does not belong here: helpers that only one test file needs. Keep those next to their tests.

import (
	"context"
	"crypto/md5" // nolint:gosec // used only to hash for efficient comparisons
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/optjson"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/mobileconfig"
	"github.com/fleetdm/fleet/v4/server/mdm/microsoft/syncml"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/push"
	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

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

func expectAppleProfiles(
	t *testing.T,
	ds *Datastore,
	tmID *uint,
	want []*fleet.MDMAppleConfigProfile,
) map[string]string {
	if tmID == nil {
		tmID = new(uint(0))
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
		require.NotZero(t, gotp.ProfileID) //nolint:staticcheck // legacy ID is still stored
		gotp.ProfileID = 0                 //nolint:staticcheck // legacy ID is still stored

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
		tmID = new(uint(0))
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
		var ifce any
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
		require.NotNil(t, wantD)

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
	require.NoError(t, err)
	cp.Identifier = identifier
	cp.Name = name
	cp.Scope = scope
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

func createDiskEncryptionRecord(ctx context.Context, ds *Datastore, t *testing.T, host *fleet.Host, key string, decryptable bool,
	threshold time.Time,
) {
	_, err := ds.SetOrUpdateHostDiskEncryptionKey(ctx, host, key, "", nil)
	require.NoError(t, err)
	err = ds.SetHostsDiskEncryptionKeyStatus(ctx, []uint{host.ID}, decryptable, threshold)
	require.NoError(t, err)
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

func profilesByIdentifier(profiles []*fleet.HostMacOSProfile) map[string]*fleet.HostMacOSProfile {
	byIdentifier := map[string]*fleet.HostMacOSProfile{}
	for _, p := range profiles {
		byIdentifier[p.Identifier] = p
	}
	return byIdentifier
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

func manualProfileIf(personal bool) fleet.PersonalEnrollmentType {
	if personal {
		return fleet.PersonalEnrollmentTypeManualProfile
	}
	return fleet.PersonalEnrollmentTypeNone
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
