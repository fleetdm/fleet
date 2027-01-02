package mysql

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

func TestConditionalAccess(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"Setup", testConditionalAccessSetup},
		{"Hosts", testConditionalAccessHosts},
		{"DeviceIDOneHost", testConditionalAccessDeviceIDOneHost},
		{"AppleMobile", testAppleMobileConditionalAccess},
		{"AppleMobileTransfer", testAppleMobileConditionalAccessTransfer},
		{"AppleMobileDeleteHosts", testAppleMobileConditionalAccessDeleteHosts},
		{"AppleMobileState", testAppleMobileConditionalAccessState},
		{"MicrosoftRegistration", testMicrosoftConditionalAccessRegistration},
		{"EntraSignInSecret", testEntraSignInSecret},
	}

	for _, c := range cases {
		t.Helper()
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)

			c.fn(t, ds)
		})
	}
}

func testAppleMobileConditionalAccessTransfer(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	cfg, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	cfg.ServerSettings.ServerURL = "https://fleet.example.com"
	cfg.Integrations.EntraConditionalAccess.EnableIOSIPadOS = true
	require.NoError(t, ds.SaveAppConfig(ctx, cfg))
	newTeam := func(name string) *uint {
		team, err := ds.NewTeam(ctx, &fleet.Team{Name: name})
		require.NoError(t, err)
		return &team.ID
	}
	src, dst := newTeam("source"), newTeam("destination")
	addEnrolled := func(name, platform string, teamID *uint, verified bool, enroll func(h *fleet.Host)) *fleet.Host {
		h := newTestHostWithPlatform(t, ds, name, platform, teamID)
		enroll(h)
		_, err := ds.CreateHostConditionalAccessStatus(ctx, h.ID, h.UUID, "test@example.com", verified)
		require.NoError(t, err)
		return h
	}
	add := func(name, platform string, teamID *uint, verified bool) *fleet.Host {
		return addEnrolled(name, platform, teamID, verified, func(h *fleet.Host) { nanoEnrollAndSetHostMDMData(t, ds, h, false) })
	}
	phone := add("phone", "ios", src, true)
	tablet := add("tablet", "ipados", nil, true)
	mac := add("mac", "darwin", src, true)
	unverified := add("unverified", "ios", src, false)
	disconnected := add("disconnected", "ipados", src, true)
	accountDriven := addEnrolled("account-driven", "ios", src, true, func(h *fleet.Host) { nanoEnrollUserDeviceAndSetHostMDMData(t, ds, h) })
	for _, h := range []*fleet.Host{phone, disconnected} {
		require.NoError(t, ds.SetHostConditionalAccessStatus(ctx, h.ID, true, true))
	}
	_, err = ds.writer(ctx).ExecContext(ctx, "UPDATE nano_enrollments SET enabled = 0 WHERE id = ?", disconnected.UUID)
	require.NoError(t, err)
	_, _, err = ds.MDMTurnOff(ctx, disconnected.UUID)
	require.NoError(t, err)
	before, err := ds.ListAppleMobileConditionalAccessHosts(ctx, disconnected.ID-1, 1)
	require.NoError(t, err)
	require.Len(t, before, 1)

	ids := []uint{phone.ID, tablet.ID, mac.ID, unverified.ID, disconnected.ID, accountDriven.ID}
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(dst, ids).WithBatchSize(2)))
	var retained []uint
	require.NoError(t, sqlx.SelectContext(ctx, ds.reader(ctx), &retained, "SELECT host_id FROM microsoft_compliance_partner_host_statuses ORDER BY host_id"))
	require.Equal(t, []uint{phone.ID, tablet.ID, disconnected.ID, accountDriven.ID}, retained)

	// Keep the last report for the phone and the pending registration for the iPad.
	rows, err := ds.ListAppleMobileConditionalAccessHosts(ctx, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 4)
	require.True(t, *rows[0].Compliant)
	require.Nil(t, rows[1].Compliant)
	require.Equal(t, tablet.UUID, rows[1].DeviceID)
	require.Equal(t, dst, rows[1].TeamID)
	require.True(t, rows[3].ConnectedToFleet)
	require.True(t, rows[3].AccountDriven)
	require.False(t, rows[0].AccountDriven)

	// Entra keeps the last report, so a host that stops being managed keeps its registration until
	// the sync withdraws its access. A report sent before the transfer can still be confirmed.
	require.False(t, rows[2].ConnectedToFleet)
	require.True(t, *rows[2].Compliant)
	require.NoError(t, ds.ConfirmAppleMobileConditionalAccess(ctx, &before[0].HostConditionalAccessStatus, false, false))
	rows, err = ds.ListAppleMobileConditionalAccessHosts(ctx, disconnected.ID-1, 1)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.False(t, *rows[0].Managed)
	require.False(t, *rows[0].Compliant)

	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(nil, []uint{phone.ID})))
	_, err = ds.writer(ctx).ExecContext(ctx, "UPDATE nano_enrollments SET enabled = 0 WHERE id = ?", phone.UUID)
	require.NoError(t, err)
	cfg.Integrations.EntraConditionalAccess.EnableIOSIPadOS = false
	require.NoError(t, ds.SaveAppConfig(ctx, cfg))
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(src, []uint{tablet.ID, disconnected.ID, accountDriven.ID})))
	for _, h := range []*fleet.Host{tablet, disconnected, accountDriven} {
		_, err = ds.LoadHostConditionalAccessStatus(ctx, h.ID)
		require.True(t, fleet.IsNotFound(err))
	}
	rows, err = ds.ListAppleMobileConditionalAccessHosts(ctx, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, phone.UUID, rows[0].DeviceID)
	require.Nil(t, rows[0].TeamID)
	require.False(t, rows[0].ConnectedToFleet)
}

func testAppleMobileConditionalAccessDeleteHosts(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	setReporting := func(enabled bool) {
		cfg, err := ds.AppConfig(ctx)
		require.NoError(t, err)
		cfg.ServerSettings.ServerURL = "https://fleet.example.com"
		cfg.Integrations.EntraConditionalAccess.EnableIOSIPadOS = enabled
		require.NoError(t, ds.SaveAppConfig(ctx, cfg))
	}
	setReporting(true)
	add := func(name, platform string, verified bool) *fleet.Host {
		h := newTestHostWithPlatform(t, ds, name, platform, nil)
		nanoEnrollAndSetHostMDMData(t, ds, h, false)
		_, err := ds.CreateHostConditionalAccessStatus(ctx, h.ID, "entra-"+name, name+"@example.com", verified)
		require.NoError(t, err)
		return h
	}
	list := func() []fleet.AppleMobileConditionalAccessHost {
		rows, err := ds.ListAppleMobileConditionalAccessHosts(ctx, 0, 100)
		require.NoError(t, err)
		return rows
	}
	rowHostIDs := func() []uint {
		var ids []uint
		require.NoError(t, sqlx.SelectContext(ctx, ds.reader(ctx), &ids, "SELECT host_id FROM microsoft_compliance_partner_host_statuses ORDER BY host_id"))
		return ids
	}

	phone := add("phone", "ios", true)
	tablet := add("tablet", "ipados", true)
	mac := add("mac", "darwin", true)
	unverified := add("unverified", "ios", false)
	kept := add("kept", "ios", true)
	notCompliant := add("not-compliant", "ios", true)
	neverReported := add("never-reported", "ios", true)
	other := newTestHostWithPlatform(t, ds, "other", "darwin", nil)
	checkIn := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	setNanoSeenTime(t, ds, phone.UUID, checkIn)
	for _, h := range []*fleet.Host{phone, tablet, mac, unverified, kept} {
		require.NoError(t, ds.SetHostConditionalAccessStatus(ctx, h.ID, true, true))
	}
	require.NoError(t, ds.SetHostConditionalAccessStatus(ctx, notCompliant.ID, true, false))
	before := list()
	require.Len(t, before, 5)
	require.False(t, before[0].HostDeleted)

	phone, err := ds.Host(ctx, phone.ID)
	require.NoError(t, err)
	require.NoError(t, ds.DeleteHost(ctx, phone.ID))
	require.NoError(t, ds.DeleteHosts(ctx, []uint{tablet.ID, mac.ID, unverified.ID, notCompliant.ID, neverReported.ID}))
	// Deleting them again, alone or along with other hosts, keeps their rows until they are reported.
	require.NoError(t, ds.DeleteHosts(ctx, []uint{phone.ID}))
	require.NoError(t, ds.DeleteHosts(ctx, []uint{tablet.ID, other.ID}))
	require.Equal(t, []uint{phone.ID, tablet.ID, kept.ID, neverReported.ID}, rowHostIDs(), "devices Entra may consider compliant are kept")
	after := list()
	require.Len(t, after, 4)
	require.True(t, after[3].HostDeleted)
	require.Nil(t, after[3].Compliant)
	require.NoError(t, ds.ConfirmAppleMobileConditionalAccess(ctx, &after[3].HostConditionalAccessStatus, false, false))
	require.True(t, after[0].HostDeleted)
	require.False(t, after[0].ConnectedToFleet)
	require.Equal(t, new(true), after[0].Compliant)
	require.Equal(t, "entra-phone", after[0].DeviceID)
	require.Equal(t, "phone@example.com", after[0].UserPrincipalName)
	require.Equal(t, "ios", after[0].Platform)
	require.Equal(t, before[0].OSVersion, after[0].OSVersion)
	require.Equal(t, before[0].DisplayName, after[0].DisplayName)
	require.True(t, checkIn.Equal(after[0].LastCheckInTime))
	require.Equal(t, "ipados", after[1].Platform)
	require.Equal(t, new(true), after[1].Compliant)
	require.False(t, after[2].HostDeleted)

	// A report prepared before the deletion must not be sent, nor settle the row if it already was.
	current, err := ds.ClearAppleMobileConditionalAccessReport(ctx, &before[1].HostConditionalAccessStatus)
	require.NoError(t, err)
	require.False(t, current)
	require.NoError(t, ds.ConfirmAppleMobileConditionalAccess(ctx, &before[1].HostConditionalAccessStatus, false, false))
	require.NoError(t, ds.ConfirmAppleMobileConditionalAccess(ctx, &before[1].HostConditionalAccessStatus, true, true))
	require.Equal(t, new(true), list()[1].Compliant)
	require.NoError(t, ds.ConfirmAppleMobileConditionalAccess(ctx, &after[1].HostConditionalAccessStatus, false, false))
	require.NoError(t, ds.ConfirmAppleMobileConditionalAccess(ctx, &after[2].HostConditionalAccessStatus, false, false))
	require.Equal(t, []uint{phone.ID, kept.ID}, rowHostIDs(), "only the reported deleted host's row is removed")

	// A sign-in that finishes after the host is deleted doesn't bring the registration back.
	_, err = ds.CreateHostConditionalAccessStatus(ctx, phone.ID, "entra-new", "phone@example.com", true)
	require.True(t, fleet.IsNotFound(err), "err: %v", err)

	// Deleting a host assigned to Fleet in Apple Business restores it as pending, with no OS version.
	// Entra must still be told with the last known one, even if the pending host is deleted too.
	require.NotEmpty(t, before[0].OSVersion)
	for range 2 {
		require.NoError(t, ds.RestoreMDMApplePendingDEPHost(ctx, phone))
		pending := list()[0]
		require.Equal(t, phone.ID, pending.HostID)
		require.False(t, pending.HostDeleted)
		require.False(t, pending.ConnectedToFleet)
		require.Equal(t, before[0].OSVersion, pending.OSVersion)
		require.NoError(t, ds.DeleteHost(ctx, phone.ID))
		require.Equal(t, before[0].OSVersion, list()[0].OSVersion)
	}

	setReporting(false)
	require.NoError(t, ds.DeleteHost(ctx, kept.ID))
	require.Equal(t, []uint{phone.ID}, rowHostIDs())
}

func testAppleMobileConditionalAccess(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	const upn = "test@example.com"
	add := func(name, platform, user string, verified bool) *fleet.Host {
		h := newTestHostWithPlatform(t, ds, name, platform, nil)
		_, err := ds.CreateHostConditionalAccessStatus(ctx, h.ID, h.UUID, user, verified)
		require.NoError(t, err)
		return h
	}
	phone := add("phone", "ios", upn, true)
	tablet := add("tablet", "ipados", upn, true)
	add("unverified", "ios", upn, false)
	add("no-user", "ios", "", true)
	add("mac", "darwin", upn, true)
	add("pc", "windows", upn, true)
	add("tv", "tvos", upn, true)

	nanoEnroll(t, ds, phone, false)
	checkIn := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	setNanoSeenTime(t, ds, phone.UUID, checkIn)
	require.NoError(t, ds.SetOrUpdateHostMDMAppleDeviceVitals(ctx, phone.UUID, fleet.MDMAppleDeviceVitals{IsMDMLostModeEnabled: new(false)}))
	for _, h := range []*fleet.Host{phone, tablet} {
		require.NoError(t, ds.SetOrUpdateMDMData(ctx, h.ID, false, true, "https://mdm.example.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone))
	}
	list := func(after uint, limit int) []fleet.AppleMobileConditionalAccessHost {
		rows, err := ds.ListAppleMobileConditionalAccessHosts(ctx, after, limit)
		require.NoError(t, err)
		return rows
	}
	_, err := ds.writer(ctx).ExecContext(ctx, "UPDATE hosts SET hardware_model = 'iPhone17,1' WHERE id = ?", phone.ID)
	require.NoError(t, err)
	first := list(0, 1)
	require.Len(t, first, 1)
	require.Equal(t, phone.ID, first[0].HostID)
	require.Equal(t, "iPhone17,1", first[0].HardwareModel)
	require.True(t, checkIn.Equal(first[0].LastCheckInTime))
	require.Equal(t, &checkIn, first[0].LastMDMCheckIn)
	require.Equal(t, new(false), first[0].LostModeEnabled)
	require.True(t, first[0].ConnectedToFleet)
	require.Nil(t, first[0].Compliant)
	require.NoError(t, ds.ConfirmAppleMobileConditionalAccess(ctx, &first[0].HostConditionalAccessStatus, true, true))

	// host_mdm.enrolled alone is insufficient without an active Fleet enrollment.
	next := list(phone.ID, 10)
	require.Len(t, next, 1)
	require.Equal(t, tablet.ID, next[0].HostID)
	require.False(t, next[0].ConnectedToFleet)
	require.NoError(t, ds.ConfirmAppleMobileConditionalAccess(ctx, &next[0].HostConditionalAccessStatus, false, false))
	reported := list(0, 10)
	require.Len(t, reported, 2)
	require.False(t, *reported[1].Managed)
	require.False(t, *reported[1].Compliant)
	require.Nil(t, reported[1].LastMDMCheckIn)

	_, err = ds.writer(ctx).ExecContext(ctx, "UPDATE nano_enrollments SET enabled = 0 WHERE id = ?", phone.UUID)
	require.NoError(t, err)
	revoked := list(0, 10)
	require.Len(t, revoked, 2)
	require.False(t, revoked[0].ConnectedToFleet)
	require.True(t, *revoked[0].Compliant)

	// Clearing the report before an upload doesn't stop that upload from being confirmed.
	for range 2 {
		current, err := ds.ClearAppleMobileConditionalAccessReport(ctx, &revoked[0].HostConditionalAccessStatus)
		require.NoError(t, err)
		require.True(t, current)
		cleared := list(0, 1)
		require.Nil(t, cleared[0].Managed)
		require.Nil(t, cleared[0].Compliant)
		require.Equal(t, revoked[0].UpdatedAt, cleared[0].UpdatedAt)
	}
	require.NoError(t, ds.ConfirmAppleMobileConditionalAccess(ctx, &revoked[0].HostConditionalAccessStatus, true, true))
	require.True(t, *list(0, 1)[0].Compliant)
	revoked = list(0, 10)

	// An in-flight response must not settle a new registration after a wipe.
	_, err = ds.CreateHostConditionalAccessStatus(ctx, phone.ID, "new-id", upn, true)
	require.NoError(t, err)
	current, err := ds.ClearAppleMobileConditionalAccessReport(ctx, &revoked[0].HostConditionalAccessStatus)
	require.NoError(t, err)
	require.False(t, current)
	require.NoError(t, ds.ConfirmAppleMobileConditionalAccess(ctx, &revoked[0].HostConditionalAccessStatus, false, false))
	latest := list(0, 10)
	require.Len(t, latest, 2)
	require.Equal(t, "new-id", latest[0].DeviceID)
	require.Nil(t, latest[0].Compliant)

	// A wipe can be acknowledged without a checkout. The iPad's old enrollment
	// still looks active in both host_mdm and nano_enrollments.
	nanoEnroll(t, ds, tablet, false)
	active := list(phone.ID, 10)
	require.Len(t, active, 1)
	require.True(t, active[0].ConnectedToFleet)
	require.NoError(t, ds.ConfirmAppleMobileConditionalAccess(ctx, &active[0].HostConditionalAccessStatus, true, true))
	_, err = ds.writer(ctx).ExecContext(ctx, "INSERT INTO nano_commands (command_uuid, request_type, command) VALUES ('wipe-ipad', 'EraseDevice', '<?xml />')")
	require.NoError(t, err)
	_, err = ds.writer(ctx).ExecContext(ctx, "INSERT INTO host_mdm_actions (host_id, wipe_ref) VALUES (?, 'wipe-ipad')", tablet.ID)
	require.NoError(t, err)
	require.True(t, list(phone.ID, 10)[0].ConnectedToFleet, "a pending command has not wiped the device")
	_, err = ds.writer(ctx).ExecContext(ctx, "INSERT INTO nano_command_results (id, command_uuid, status, result) VALUES (?, 'wipe-ipad', ?, '<?xml />')", tablet.UUID, fleet.MDMAppleStatusAcknowledged)
	require.NoError(t, err)
	wiped := list(phone.ID, 10)
	require.Len(t, wiped, 1)
	require.Equal(t, tablet.ID, wiped[0].HostID)
	require.False(t, wiped[0].ConnectedToFleet)
	require.NoError(t, ds.ConfirmAppleMobileConditionalAccess(ctx, &wiped[0].HostConditionalAccessStatus, false, false))
	reported = list(phone.ID, 10)
	require.False(t, *reported[0].Managed)
	require.False(t, *reported[0].Compliant)
}

func testConditionalAccessSetup(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	_, err := ds.ConditionalAccessMicrosoftGet(ctx)
	require.Error(t, err)
	require.True(t, fleet.IsNotFound(err))

	err = ds.ConditionalAccessMicrosoftCreateIntegration(ctx, "foobar", "insecure")
	require.NoError(t, err)
	ca, err := ds.ConditionalAccessMicrosoftGet(ctx)
	require.NoError(t, err)
	require.NotNil(t, ca)
	require.False(t, ca.SetupDone)
	require.Equal(t, "insecure", ca.ProxyServerSecret)
	require.Equal(t, "foobar", ca.TenantID)

	// ConditionalAccessMicrosoftCreateIntegration replaces the existing one.
	err = ds.ConditionalAccessMicrosoftCreateIntegration(ctx, "foobar2", "insecure2")
	require.NoError(t, err)
	ca, err = ds.ConditionalAccessMicrosoftGet(ctx)
	require.NoError(t, err)
	require.NotNil(t, ca)
	require.False(t, ca.SetupDone)
	require.Equal(t, "insecure2", ca.ProxyServerSecret)
	require.Equal(t, "foobar2", ca.TenantID)

	err = ds.ConditionalAccessMicrosoftMarkSetupDone(ctx)
	require.NoError(t, err)

	ca, err = ds.ConditionalAccessMicrosoftGet(ctx)
	require.NoError(t, err)
	require.NotNil(t, ca)
	require.True(t, ca.SetupDone)
	require.Equal(t, "insecure2", ca.ProxyServerSecret)
	require.Equal(t, "foobar2", ca.TenantID)

	err = ds.ConditionalAccessMicrosoftDelete(ctx)
	require.NoError(t, err)

	_, err = ds.ConditionalAccessMicrosoftGet(ctx)
	require.Error(t, err)
	require.True(t, fleet.IsNotFound(err))

	// Create a new one after deleting the existing.
	err = ds.ConditionalAccessMicrosoftCreateIntegration(ctx, "foobar3", "insecure3")
	require.NoError(t, err)
	ca, err = ds.ConditionalAccessMicrosoftGet(ctx)
	require.NoError(t, err)
	require.NotNil(t, ca)
	require.False(t, ca.SetupDone)
	require.Equal(t, "insecure3", ca.ProxyServerSecret)
	require.Equal(t, "foobar3", ca.TenantID)
}

func testConditionalAccessHosts(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	err := ds.ConditionalAccessMicrosoftCreateIntegration(ctx, "foobar", "insecure")
	require.NoError(t, err)

	// Test with non-existent host.
	_, err = ds.LoadHostConditionalAccessStatus(ctx, 999_999)
	require.Error(t, err)
	require.True(t, fleet.IsNotFound(err))

	noTeamHost := newTestHostWithPlatform(t, ds, "host1", "darwin", nil)

	// Test with an existent host but no status yet.
	_, err = ds.LoadHostConditionalAccessStatus(ctx, noTeamHost.ID)
	require.Error(t, err)
	require.True(t, fleet.IsNotFound(err))

	// Nothing happens if the host doesn't have an entry yet.
	err = ds.SetHostConditionalAccessStatus(ctx, noTeamHost.ID, false, false)
	require.NoError(t, err)
	_, err = ds.LoadHostConditionalAccessStatus(ctx, noTeamHost.ID)
	require.Error(t, err)
	require.True(t, fleet.IsNotFound(err))

	changed, err := ds.CreateHostConditionalAccessStatus(ctx, noTeamHost.ID, "entraDeviceID", "foobar@example.onmicrosoft.com", true)
	require.NoError(t, err)
	require.True(t, changed)

	s, err := ds.LoadHostConditionalAccessStatus(ctx, noTeamHost.ID)
	require.NoError(t, err)
	require.Equal(t, noTeamHost.ID, s.HostID)
	require.Equal(t, "entraDeviceID", s.DeviceID)
	require.Equal(t, "foobar@example.onmicrosoft.com", s.UserPrincipalName)
	require.Equal(t, "host1", s.DisplayName)
	require.Equal(t, "15.4.1", s.OSVersion)
	require.NotZero(t, s.CreatedAt)
	require.NotZero(t, s.UpdatedAt)
	// When the status entry is created, these are not set yet.
	// These values are updated during detail query ingestion.
	require.Nil(t, s.Managed)
	require.Nil(t, s.Compliant)

	// Execute with same values should do nothing.
	changed, err = ds.CreateHostConditionalAccessStatus(ctx, noTeamHost.ID, "entraDeviceID", "foobar@example.onmicrosoft.com", true)
	require.NoError(t, err)
	require.False(t, changed)
	s, err = ds.LoadHostConditionalAccessStatus(ctx, noTeamHost.ID)
	require.NoError(t, err)
	require.Equal(t, noTeamHost.ID, s.HostID)
	require.Equal(t, "entraDeviceID", s.DeviceID)
	require.Equal(t, "foobar@example.onmicrosoft.com", s.UserPrincipalName)
	require.Equal(t, "host1", s.DisplayName)
	require.Equal(t, "15.4.1", s.OSVersion)
	require.NotZero(t, s.CreatedAt)
	require.NotZero(t, s.UpdatedAt)
	// These values are updated during detail query ingestion.
	require.Nil(t, s.Managed)
	require.Nil(t, s.Compliant)

	err = ds.SetHostConditionalAccessStatus(ctx, noTeamHost.ID, true, false)
	require.NoError(t, err)

	s, err = ds.LoadHostConditionalAccessStatus(ctx, noTeamHost.ID)
	require.NoError(t, err)
	require.Equal(t, noTeamHost.ID, s.HostID)
	require.Equal(t, "entraDeviceID", s.DeviceID)
	require.Equal(t, "foobar@example.onmicrosoft.com", s.UserPrincipalName)
	require.Equal(t, "host1", s.DisplayName)
	require.Equal(t, "15.4.1", s.OSVersion)
	require.NotZero(t, s.CreatedAt)
	require.NotZero(t, s.UpdatedAt)
	require.NotNil(t, s.Managed)
	require.True(t, *s.Managed)
	require.NotNil(t, s.Compliant)
	require.False(t, *s.Compliant)

	err = ds.SetHostConditionalAccessStatus(ctx, noTeamHost.ID, false, true)
	require.NoError(t, err)

	s, err = ds.LoadHostConditionalAccessStatus(ctx, noTeamHost.ID)
	require.NoError(t, err)
	require.NotNil(t, s.Managed)
	require.False(t, *s.Managed)
	require.NotNil(t, s.Compliant)
	require.True(t, *s.Compliant)

	// Simulate a device changing its device ID and user principal name
	// (e.g. log out from Entra on device and log in again).
	// We should update its data and clear its statuses.
	changed, err = ds.CreateHostConditionalAccessStatus(ctx, noTeamHost.ID, "entraDeviceID2", "foobar2@example.onmicrosoft.com", true)
	require.NoError(t, err)
	require.True(t, changed)
	s, err = ds.LoadHostConditionalAccessStatus(ctx, noTeamHost.ID)
	require.NoError(t, err)
	require.Equal(t, noTeamHost.ID, s.HostID)
	require.Equal(t, "entraDeviceID2", s.DeviceID)
	require.Equal(t, "foobar2@example.onmicrosoft.com", s.UserPrincipalName)
	require.Equal(t, "host1", s.DisplayName)
	require.Equal(t, "15.4.1", s.OSVersion)
	require.NotZero(t, s.CreatedAt)
	require.NotZero(t, s.UpdatedAt)
	require.Nil(t, s.Managed)
	require.Nil(t, s.Compliant)

	err = ds.SetHostConditionalAccessStatus(ctx, noTeamHost.ID, false, true)
	require.NoError(t, err)

	// Simulate a device with same device ID but empty username.
	// This can happen on workstations with two user macOS accounts where one is registered and another one is not.
	changed, err = ds.CreateHostConditionalAccessStatus(ctx, noTeamHost.ID, "entraDeviceID2", "", true)
	require.NoError(t, err)
	require.True(t, changed)
	s, err = ds.LoadHostConditionalAccessStatus(ctx, noTeamHost.ID)
	require.NoError(t, err)
	require.Equal(t, noTeamHost.ID, s.HostID)
	require.Equal(t, "entraDeviceID2", s.DeviceID)
	require.Equal(t, "", s.UserPrincipalName)
	require.Equal(t, "host1", s.DisplayName)
	require.Equal(t, "15.4.1", s.OSVersion)
	require.NotZero(t, s.CreatedAt)
	require.NotZero(t, s.UpdatedAt)
	require.Nil(t, s.Managed)
	require.Nil(t, s.Compliant)

	err = ds.SetHostConditionalAccessStatus(ctx, noTeamHost.ID, false, true)
	require.NoError(t, err)

	// Simulate now that the second user has logged in to Entra.
	changed, err = ds.CreateHostConditionalAccessStatus(ctx, noTeamHost.ID, "entraDeviceID2", "foobar3@example.onmicrosoft.com", true)
	require.NoError(t, err)
	require.True(t, changed)
	s, err = ds.LoadHostConditionalAccessStatus(ctx, noTeamHost.ID)
	require.NoError(t, err)
	require.Equal(t, noTeamHost.ID, s.HostID)
	require.Equal(t, "entraDeviceID2", s.DeviceID)
	require.Equal(t, "foobar3@example.onmicrosoft.com", s.UserPrincipalName)
	require.Equal(t, "host1", s.DisplayName)
	require.Equal(t, "15.4.1", s.OSVersion)
	require.NotZero(t, s.CreatedAt)
	require.NotZero(t, s.UpdatedAt)
	require.Nil(t, s.Managed)
	require.Nil(t, s.Compliant)

	err = ds.SetHostConditionalAccessStatus(ctx, noTeamHost.ID, false, true)
	require.NoError(t, err)

	// Simulate that the first user has logged in again to the workstation.
	changed, err = ds.CreateHostConditionalAccessStatus(ctx, noTeamHost.ID, "entraDeviceID2", "foobar@example.onmicrosoft.com", true)
	require.NoError(t, err)
	require.True(t, changed)
	s, err = ds.LoadHostConditionalAccessStatus(ctx, noTeamHost.ID)
	require.NoError(t, err)
	require.Equal(t, noTeamHost.ID, s.HostID)
	require.Equal(t, "entraDeviceID2", s.DeviceID)
	require.Equal(t, "foobar@example.onmicrosoft.com", s.UserPrincipalName)
	require.Equal(t, "host1", s.DisplayName)
	require.Equal(t, "15.4.1", s.OSVersion)
	require.NotZero(t, s.CreatedAt)
	require.NotZero(t, s.UpdatedAt)
	require.Nil(t, s.Managed)
	require.Nil(t, s.Compliant)
}

func TestExtractWindowsBuildVersion(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "Windows 10 Pro",
			input:    "Windows 10 Pro 22H2 10.0.19045.6456",
			expected: "10.0.19045.6456",
		},
		{
			name:     "Windows Server 2025 Datacenter",
			input:    "Windows Server 2025 Datacenter 24H2 10.0.26100.32230",
			expected: "10.0.26100.32230",
		},
		{
			name:     "no spaces",
			input:    "10.0.19045.6456",
			expected: "10.0.19045.6456",
		},
		{
			name:     "empty string",
			input:    "",
			expected: "",
		},
		{
			name:     "single word",
			input:    "Windows",
			expected: "Windows",
		},
		{
			name:     "trailing whitespace",
			input:    "Windows 10 Pro 22H2 10.0.19045.6456  ",
			expected: "10.0.19045.6456",
		},
		{
			name:     "leading whitespace",
			input:    "  Windows 10 Pro 22H2 10.0.19045.6456",
			expected: "10.0.19045.6456",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := extractWindowsBuildVersion(tt.input)
			require.Equal(t, tt.expected, result)
		})
	}
}

func testConditionalAccessDeviceIDOneHost(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	mac1 := newTestHostWithPlatform(t, ds, "mac1", "darwin", nil)
	mac2 := newTestHostWithPlatform(t, ds, "mac2", "darwin", nil)
	win1 := newTestHostWithPlatform(t, ds, "win1", "windows", nil)
	win2 := newTestHostWithPlatform(t, ds, "win2", "windows", nil)
	var conflictErr *fleet.ConflictError
	// Reads the table directly, since unverified device IDs don't load.
	assertDeviceID := func(hostID uint, deviceID string) {
		var got []string
		require.NoError(t, sqlx.SelectContext(ctx, ds.writer(ctx), &got,
			`SELECT device_id FROM microsoft_compliance_partner_host_statuses WHERE host_id = ?`, hostID))
		if deviceID == "" {
			require.Empty(t, got)
			return
		}
		require.Equal(t, []string{deviceID}, got)
	}

	changed, err := ds.CreateHostConditionalAccessStatus(ctx, mac1.ID, "macDeviceID", "user1@example.com", true)
	require.NoError(t, err)
	require.True(t, changed)

	// Another host can't take a verified device ID, verified or not.
	_, err = ds.CreateHostConditionalAccessStatus(ctx, win1.ID, "macDeviceID", "", false)
	require.ErrorAs(t, err, &conflictErr)
	_, err = ds.CreateHostConditionalAccessStatus(ctx, mac2.ID, "macDeviceID", "user2@example.com", true)
	require.ErrorAs(t, err, &conflictErr)
	assertDeviceID(win1.ID, "")
	assertDeviceID(mac2.ID, "")

	// The host that has it can still change its user.
	changed, err = ds.CreateHostConditionalAccessStatus(ctx, mac1.ID, "macDeviceID", "user2@example.com", true)
	require.NoError(t, err)
	require.True(t, changed)

	// An unverified device ID can't be taken by another unverified claim.
	changed, err = ds.CreateHostConditionalAccessStatus(ctx, win1.ID, "winDeviceID", "", false)
	require.NoError(t, err)
	require.True(t, changed)
	// Fleet only reports verified device IDs, so an unverified one (e.g. written by an older Fleet
	// server against an upgraded database) loads as no status.
	_, err = ds.LoadHostConditionalAccessStatus(ctx, win1.ID)
	require.True(t, fleet.IsNotFound(err), err)
	_, err = ds.CreateHostConditionalAccessStatus(ctx, win2.ID, "winDeviceID", "", false)
	require.ErrorAs(t, err, &conflictErr)
	assertDeviceID(win2.ID, "")

	// A verified claim takes it from the unverified one.
	changed, err = ds.CreateHostConditionalAccessStatus(ctx, mac2.ID, "winDeviceID", "user3@example.com", true)
	require.NoError(t, err)
	require.True(t, changed)
	assertDeviceID(mac2.ID, "winDeviceID")
	assertDeviceID(win1.ID, "")

	// An unverified claimant that later reports itself as macOS still can't block a verified claim.
	changed, err = ds.CreateHostConditionalAccessStatus(ctx, win2.ID, "spoofedDeviceID", "", false)
	require.NoError(t, err)
	require.True(t, changed)
	_, err = ds.writer(ctx).ExecContext(ctx, `UPDATE hosts SET platform = 'darwin' WHERE id = ?`, win2.ID)
	require.NoError(t, err)
	changed, err = ds.CreateHostConditionalAccessStatus(ctx, mac2.ID, "spoofedDeviceID", "user3@example.com", true)
	require.NoError(t, err)
	require.True(t, changed)
	assertDeviceID(mac2.ID, "spoofedDeviceID")
	assertDeviceID(win2.ID, "")

	// After the host is deleted, the device ID can move to another host.
	require.NoError(t, ds.DeleteHost(ctx, mac1.ID))
	changed, err = ds.CreateHostConditionalAccessStatus(ctx, win2.ID, "macDeviceID", "", false)
	require.NoError(t, err)
	require.True(t, changed)
	assertDeviceID(win2.ID, "macDeviceID")

	// The registration of a deleted iPhone is kept until Entra is told, but the device can come back
	// as a new host before that. Only a verified claim takes its device ID.
	cfg, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	cfg.Integrations.EntraConditionalAccess.EnableIOSIPadOS = true
	require.NoError(t, ds.SaveAppConfig(ctx, cfg))
	phone := newTestHostWithPlatform(t, ds, "phone", "ios", nil)
	_, err = ds.CreateHostConditionalAccessStatus(ctx, phone.ID, "phoneDeviceID", "user4@example.com", true)
	require.NoError(t, err)
	require.NoError(t, ds.DeleteHost(ctx, phone.ID))
	assertDeviceID(phone.ID, "phoneDeviceID")
	recreated := newTestHostWithPlatform(t, ds, "recreated", "ios", nil)
	_, err = ds.CreateHostConditionalAccessStatus(ctx, recreated.ID, "phoneDeviceID", "user4@example.com", false)
	require.ErrorAs(t, err, &conflictErr)
	changed, err = ds.CreateHostConditionalAccessStatus(ctx, recreated.ID, "phoneDeviceID", "user4@example.com", true)
	require.NoError(t, err)
	require.True(t, changed)
	assertDeviceID(recreated.ID, "phoneDeviceID")
	assertDeviceID(phone.ID, "")
}

func testAppleMobileConditionalAccessState(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	state := func(h *fleet.Host) fleet.AppleMobileConditionalAccessState {
		st, err := ds.GetAppleMobileConditionalAccessState(ctx, h.ID)
		require.NoError(t, err)
		return *st
	}

	phone := newTestHostWithPlatform(t, ds, "phone", "ios", nil)
	require.Equal(t, fleet.AppleMobileConditionalAccessState{}, state(phone))
	nanoEnrollAndSetHostMDMData(t, ds, phone, false)
	require.Equal(t, fleet.AppleMobileConditionalAccessState{Enrolled: true}, state(phone))

	// An unverified claim doesn't count as registered.
	_, err := ds.CreateHostConditionalAccessStatus(ctx, phone.ID, "device-1", "user@example.com", false)
	require.NoError(t, err)
	require.Equal(t, fleet.AppleMobileConditionalAccessState{Enrolled: true}, state(phone))
	_, err = ds.CreateHostConditionalAccessStatus(ctx, phone.ID, "device-1", "user@example.com", true)
	require.NoError(t, err)
	require.Equal(t, fleet.AppleMobileConditionalAccessState{Enrolled: true, Registered: true}, state(phone))

	_, err = ds.writer(ctx).ExecContext(ctx, "UPDATE nano_enrollments SET enabled = 0 WHERE id = ?", phone.UUID)
	require.NoError(t, err)
	require.Equal(t, fleet.AppleMobileConditionalAccessState{Registered: true}, state(phone))
	_, err = ds.writer(ctx).ExecContext(ctx, "UPDATE nano_enrollments SET enabled = 1 WHERE id = ?", phone.UUID)
	require.NoError(t, err)

	// Only a non-compliant report counts, and only for the current registration.
	reported := func(compliant bool) {
		_, err := ds.writer(ctx).ExecContext(ctx, "UPDATE microsoft_compliance_partner_host_statuses SET compliant = ? WHERE host_id = ?", compliant, phone.ID)
		require.NoError(t, err)
	}
	reported(true)
	require.Equal(t, fleet.AppleMobileConditionalAccessState{Enrolled: true, Registered: true}, state(phone))
	reported(false)
	require.Equal(t, fleet.AppleMobileConditionalAccessState{Enrolled: true, Registered: true, NonCompliant: true}, state(phone))

	// A certificate renewal keeps the registration current.
	_, err = ds.writer(ctx).ExecContext(ctx, `UPDATE microsoft_compliance_partner_host_statuses
		SET created_at = NOW(6) - INTERVAL 1 HOUR WHERE host_id = ?`, phone.ID)
	require.NoError(t, err)
	_, err = ds.writer(ctx).ExecContext(ctx, "UPDATE hosts SET last_enrolled_at = NOW() - INTERVAL 2 HOUR WHERE id = ?", phone.ID)
	require.NoError(t, err)
	require.NoError(t, ds.MDMResetEnrollment(ctx, phone.UUID, true))
	require.Equal(t, fleet.AppleMobileConditionalAccessState{Enrolled: true, Registered: true, NonCompliant: true}, state(phone))

	// Enrolling again without a checkout doesn't, but the sync still reports the old device ID.
	phoneID := phone.ID
	phone.HardwareSerial = "serial-" + phone.UUID
	_, err = ds.writer(ctx).ExecContext(ctx, "UPDATE hosts SET hardware_serial = ?, osquery_host_id = uuid WHERE id = ?", phone.HardwareSerial, phone.ID)
	require.NoError(t, err)
	require.NoError(t, ds.MDMAppleUpsertHost(ctx, phone, fleet.PersonalEnrollmentTypeNone))
	require.Equal(t, phoneID, phone.ID)
	require.Equal(t, fleet.AppleMobileConditionalAccessState{Enrolled: true}, state(phone))
	hosts, err := ds.ListAppleMobileConditionalAccessHosts(ctx, 0, 10)
	require.NoError(t, err)
	require.Len(t, hosts, 1)
	require.Equal(t, "device-1", hosts[0].DeviceID)
	require.True(t, hosts[0].ConnectedToFleet)

	// Another sign-in makes it current again, even with the same device ID.
	// last_enrolled_at is rounded to the second, so it can be ahead of an immediate sign-in.
	_, err = ds.writer(ctx).ExecContext(ctx, "UPDATE hosts SET last_enrolled_at = last_enrolled_at - INTERVAL 1 MINUTE WHERE id = ?", phone.ID)
	require.NoError(t, err)
	changed, err := ds.CreateHostConditionalAccessStatus(ctx, phone.ID, "device-1", "user@example.com", true)
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, fleet.AppleMobileConditionalAccessState{Enrolled: true, Registered: true}, state(phone))
	changed, err = ds.CreateHostConditionalAccessStatus(ctx, phone.ID, "device-1", "user@example.com", true)
	require.NoError(t, err)
	require.False(t, changed)

	// A Mac reports its device ID on its own, so enrolling again doesn't renew it.
	mac := newTestHostWithPlatform(t, ds, "mac", "darwin", nil)
	_, err = ds.CreateHostConditionalAccessStatus(ctx, mac.ID, "device-2", "user@example.com", true)
	require.NoError(t, err)
	_, err = ds.writer(ctx).ExecContext(ctx, "UPDATE hosts SET last_enrolled_at = NOW() + INTERVAL 1 HOUR WHERE id = ?", mac.ID)
	require.NoError(t, err)
	changed, err = ds.CreateHostConditionalAccessStatus(ctx, mac.ID, "device-2", "user@example.com", true)
	require.NoError(t, err)
	require.False(t, changed)

	_, err = ds.GetAppleMobileConditionalAccessState(ctx, phone.ID+1000)
	require.True(t, fleet.IsNotFound(err))
}

func testMicrosoftConditionalAccessRegistration(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	const tenant = "tenant-1"
	hash := func(b byte) []byte {
		h := make([]byte, 32)
		h[0] = b
		return h
	}
	start := func(hostUUID string, tokenHash []byte, ttl time.Duration) bool {
		started, err := ds.StartMicrosoftConditionalAccessRegistration(ctx, hostUUID, tenant, tokenHash, ttl)
		require.NoError(t, err)
		return started
	}
	consume := func(tenantID string, tokenHash []byte) (string, bool) {
		hostUUID, err := ds.ConsumeMicrosoftConditionalAccessRegistrationToken(ctx, tenantID, tokenHash)
		if fleet.IsNotFound(err) {
			return "", false
		}
		require.NoError(t, err)
		return hostUUID, true
	}
	attempts := func(hostUUID string) uint {
		var n uint
		require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &n,
			"SELECT registration_attempts FROM microsoft_conditional_access_registrations WHERE host_uuid = ?", hostUUID))
		return n
	}

	_, ok := consume(tenant, hash(1))
	require.False(t, ok, "unknown token")

	// A token is good once, and a newer one replaces the older.
	require.True(t, start("host-a", hash(1), time.Minute))
	require.True(t, start("host-a", hash(2), time.Minute))
	_, ok = consume(tenant, hash(1))
	require.False(t, ok, "replaced token")
	hostUUID, ok := consume(tenant, hash(2))
	require.True(t, ok)
	require.Equal(t, "host-a", hostUUID)
	require.Zero(t, attempts("host-a"))
	_, ok = consume(tenant, hash(2))
	require.False(t, ok, "used token")

	// Two hosts don't affect each other.
	require.True(t, start("host-a", hash(3), time.Minute))
	require.True(t, start("host-b", hash(4), time.Minute))
	hostUUID, ok = consume(tenant, hash(4))
	require.True(t, ok)
	require.Equal(t, "host-b", hostUUID)
	require.EqualValues(t, 1, attempts("host-a"))
	hostUUID, ok = consume(tenant, hash(3))
	require.True(t, ok)
	require.Equal(t, "host-a", hostUUID)

	// An expired token, or one from another tenant, is used up too.
	require.True(t, start("host-a", hash(5), -time.Second))
	_, ok = consume(tenant, hash(5))
	require.False(t, ok, "expired token")
	require.Zero(t, attempts("host-a"))
	require.True(t, start("host-a", hash(6), time.Minute))
	_, ok = consume("tenant-2", hash(6))
	require.False(t, ok, "other tenant")
	_, ok = consume(tenant, hash(6))
	require.False(t, ok, "token used by the other tenant's call")

	// The attempt cap, and its window.
	for i := range fleet.MicrosoftConditionalAccessMaxRegistrationAttempts {
		require.True(t, start("host-c", hash(byte(10+i)), time.Minute))
	}
	require.False(t, start("host-c", hash(20), time.Minute))
	_, ok = consume(tenant, hash(20))
	require.False(t, ok, "a blocked start stores no token")
	require.True(t, start("host-d", hash(21), time.Minute), "another host isn't blocked")
	_, err := ds.writer(ctx).ExecContext(ctx, `UPDATE microsoft_conditional_access_registrations
		SET first_registration_attempt_at = NOW(6) - INTERVAL 25 HOUR WHERE host_uuid = 'host-c'`)
	require.NoError(t, err)
	require.True(t, start("host-c", hash(22), time.Minute))
	require.EqualValues(t, 1, attempts("host-c"))

	// A row goes with its host, and disconnecting the integration resets the others.
	phone := newTestHostWithPlatform(t, ds, "phone", "ios", nil)
	require.True(t, start(phone.UUID, hash(30), time.Minute))
	require.NoError(t, ds.DeleteHost(ctx, phone.ID))
	_, ok = consume(tenant, hash(30))
	require.False(t, ok, "host deleted")
	require.EqualValues(t, 1, attempts("host-c"))
	require.NoError(t, ds.ConditionalAccessMicrosoftDelete(ctx))
	require.Zero(t, attempts("host-c"))
	_, ok = consume(tenant, hash(22))
	require.False(t, ok, "integration disconnected")
}

func testEntraSignInSecret(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	// deliver expands the profile the way the phone gets it, and returns the secret in the link.
	deliver := func(h *fleet.Host) string {
		doc, err := ds.ExpandHostSecrets(ctx, `<string>https://fleet.example.com/device/x/self-service#entra_sign_in_secret=`+
			fleet.HostSecretPlaceholder(fleet.HostSecretEntraSignInSecret)+`</string>`, h.UUID)
		require.NoError(t, err)
		_, secret, ok := strings.Cut(strings.TrimSuffix(doc, "</string>"), "#entra_sign_in_secret=")
		require.True(t, ok)
		require.NotContains(t, secret, "FLEET_")
		return secret
	}
	valid := func(h *fleet.Host, secret string) bool {
		ok, err := ds.VerifyEntraSignInSecret(ctx, h.UUID, secret)
		require.NoError(t, err)
		return ok
	}

	phone := newTestHostWithPlatform(t, ds, "phone", "ios", nil)
	other := newTestHostWithPlatform(t, ds, "other", "ipados", nil)
	require.False(t, valid(phone, ""), "no secret delivered yet")

	secret, otherSecret := deliver(phone), deliver(other)
	require.Len(t, secret, 43)
	require.NotEqual(t, secret, otherSecret)
	require.True(t, valid(phone, secret))
	require.False(t, valid(phone, ""))
	require.False(t, valid(phone, otherSecret))
	require.False(t, valid(other, secret))

	// It's stored encrypted.
	var encrypted []byte
	require.NoError(t, sqlx.GetContext(ctx, ds.reader(ctx), &encrypted,
		`SELECT web_clip_secret_encrypted FROM microsoft_conditional_access_registrations WHERE host_uuid = ?`, phone.UUID))
	require.NotEmpty(t, encrypted)
	require.NotContains(t, string(encrypted), secret)

	// A resend, a certificate renewal and reconnecting Entra keep it, since the installed web clip still has it.
	require.Equal(t, secret, deliver(phone))
	require.NoError(t, ds.MDMResetEnrollment(ctx, phone.UUID, true))
	require.NoError(t, ds.ConditionalAccessMicrosoftDelete(ctx))
	require.True(t, valid(phone, secret))
	require.Equal(t, secret, deliver(phone))

	// Enrolling again replaces it, and drops a sign-in started with the old one.
	tokenHash := make([]byte, 32)
	started, err := ds.StartMicrosoftConditionalAccessRegistration(ctx, phone.UUID, "tenant", tokenHash, time.Minute)
	require.NoError(t, err)
	require.True(t, started)
	require.NoError(t, ds.MDMResetEnrollment(ctx, phone.UUID, false))
	require.False(t, valid(phone, secret))
	_, err = ds.ConsumeMicrosoftConditionalAccessRegistrationToken(ctx, "tenant", tokenHash)
	require.True(t, fleet.IsNotFound(err))

	// A row without a secret accepts nothing.
	started, err = ds.StartMicrosoftConditionalAccessRegistration(ctx, phone.UUID, "tenant", tokenHash, time.Minute)
	require.NoError(t, err)
	require.True(t, started)
	require.False(t, valid(phone, secret))
	require.False(t, valid(phone, ""))

	newSecret := deliver(phone)
	require.NotEqual(t, secret, newSecret)
	require.True(t, valid(phone, newSecret))
	require.False(t, valid(phone, secret))
	require.True(t, valid(other, otherSecret))

	// It goes with the host.
	require.NoError(t, ds.DeleteHost(ctx, phone.ID))
	require.False(t, valid(phone, newSecret))
}
