package mysql

import (
	"context"
	"errors"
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
		{"AppleMobileTransferUnenrolled", testAppleMobileConditionalAccessTransferUnenrolled},
		{"AppleMobileDeleteHosts", testAppleMobileConditionalAccessDeleteHosts},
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
	add := func(name, platform string, teamID *uint, verified bool) *fleet.Host {
		h := newTestHostWithPlatform(t, ds, name, platform, teamID)
		nanoEnrollAndSetHostMDMData(t, ds, h, false)
		_, err := ds.CreateHostConditionalAccessStatus(ctx, h.ID, h.UUID, "test@example.com", verified)
		require.NoError(t, err)
		return h
	}
	phone := add("phone", "ios", src, true)
	tablet := add("tablet", "ipados", nil, true)
	mac := add("mac", "darwin", src, true)
	unverified := add("unverified", "ios", src, false)
	disconnected := add("disconnected", "ipados", src, true)
	_, err = ds.writer(ctx).ExecContext(ctx, "UPDATE nano_enrollments SET enabled = 0 WHERE id = ?", disconnected.UUID)
	require.NoError(t, err)
	require.NoError(t, ds.SetHostConditionalAccessStatus(ctx, phone.ID, true, true))

	ids := []uint{phone.ID, tablet.ID, mac.ID, unverified.ID, disconnected.ID}
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(dst, ids).WithBatchSize(2)))
	var retained []uint
	require.NoError(t, sqlx.SelectContext(ctx, ds.reader(ctx), &retained, "SELECT host_id FROM microsoft_compliance_partner_host_statuses ORDER BY host_id"))
	require.Equal(t, []uint{phone.ID, tablet.ID, disconnected.ID}, retained)

	// Keep the last report for the phone and the pending registration for the iPad.
	rows, err := ds.ListAppleMobileConditionalAccessHosts(ctx, 0, 10)
	require.NoError(t, err)
	require.Len(t, rows, 3)
	require.True(t, *rows[0].Compliant)
	require.Nil(t, rows[1].Compliant)
	require.Equal(t, tablet.UUID, rows[1].DeviceID)
	require.Equal(t, dst, rows[1].TeamID)

	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(nil, []uint{phone.ID})))
	_, err = ds.writer(ctx).ExecContext(ctx, "UPDATE nano_enrollments SET enabled = 0 WHERE id = ?", phone.UUID)
	require.NoError(t, err)
	cfg.Integrations.EntraConditionalAccess.EnableIOSIPadOS = false
	require.NoError(t, ds.SaveAppConfig(ctx, cfg))
	require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(src, []uint{tablet.ID, disconnected.ID})))
	for _, h := range []*fleet.Host{tablet, disconnected} {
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

// Entra keeps the last report, so a host that stops being managed must stay
// registered through a transfer until the sync withdraws its access.
func testAppleMobileConditionalAccessTransferUnenrolled(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	cfg, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	cfg.ServerSettings.ServerURL = "https://fleet.example.com"
	cfg.Integrations.EntraConditionalAccess.EnableIOSIPadOS = true
	require.NoError(t, ds.SaveAppConfig(ctx, cfg))
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "destination"})
	require.NoError(t, err)

	exec := func(t *testing.T, stmt string, args ...any) {
		_, err := ds.writer(t.Context()).ExecContext(t.Context(), stmt, args...)
		require.NoError(t, err)
	}
	setEnabled := func(t *testing.T, h *fleet.Host, enabled bool) {
		exec(t, "UPDATE nano_enrollments SET enabled = ? WHERE id = ?", enabled, h.UUID)
	}
	turnOff := func(t *testing.T, h *fleet.Host) {
		setEnabled(t, h, false)
		_, _, err := ds.MDMTurnOff(t.Context(), h.UUID)
		require.NoError(t, err)
	}
	get := func(t *testing.T, h *fleet.Host) fleet.AppleMobileConditionalAccessHost {
		rows, err := ds.ListAppleMobileConditionalAccessHosts(t.Context(), h.ID-1, 1)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, h.ID, rows[0].HostID)
		return rows[0]
	}
	move := func(t *testing.T, h *fleet.Host) {
		require.NoError(t, ds.AddHostsToTeam(t.Context(), fleet.NewAddHostsToTeamParams(&team.ID, []uint{h.ID})))
	}

	cases := []struct {
		name         string
		platform     string
		userEnrolled bool
		neverSynced  bool
		unenroll     func(t *testing.T, h *fleet.Host)
	}{
		{name: "mdm-off", platform: "ios", unenroll: turnOff},
		{name: "account-driven", platform: "ios", userEnrolled: true, unenroll: turnOff},
		{name: "never-synced", platform: "ipados", neverSynced: true, unenroll: turnOff},
		{name: "wiped", platform: "ipados", unenroll: func(t *testing.T, h *fleet.Host) {
			exec(t, "INSERT INTO nano_commands (command_uuid, request_type, command) VALUES ('wipe', 'EraseDevice', '<?xml />')")
			exec(t, "INSERT INTO host_mdm_actions (host_id, wipe_ref) VALUES (?, 'wipe')", h.ID)
			exec(t, "INSERT INTO nano_command_results (id, command_uuid, status, result) VALUES (?, 'wipe', ?, '<?xml />')", h.UUID, fleet.MDMAppleStatusAcknowledged)
		}},
		{name: "mdm-off-for-organization", platform: "ios", unenroll: func(t *testing.T, h *fleet.Host) {
			require.NoError(t, ds.CleanupAllHostMDMProfilesForPlatform(t.Context(), "ios"))
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx := t.Context()
			h := newTestHostWithPlatform(t, ds, c.name, c.platform, nil)
			if c.userEnrolled {
				nanoEnrollUserDeviceAndSetHostMDMData(t, ds, h)
			} else {
				nanoEnrollAndSetHostMDMData(t, ds, h, false)
			}
			_, err := ds.CreateHostConditionalAccessStatus(ctx, h.ID, h.UUID, "test@example.com", true)
			require.NoError(t, err)
			if !c.neverSynced {
				require.NoError(t, ds.SetHostConditionalAccessStatus(ctx, h.ID, true, true))
			}
			require.True(t, get(t, h).ConnectedToFleet)

			c.unenroll(t, h)
			before := get(t, h)
			move(t, h)

			after := get(t, h)
			require.False(t, after.ConnectedToFleet)
			require.Equal(t, before.Managed, after.Managed, "the move must not look like a completed report")
			require.Equal(t, before.Compliant, after.Compliant)

			// A report sent before the move can still be confirmed after it.
			require.NoError(t, ds.ConfirmAppleMobileConditionalAccess(ctx, &before.HostConditionalAccessStatus, false, false))
			withdrawn := get(t, h)
			require.Equal(t, new(false), withdrawn.Managed)
			require.Equal(t, new(false), withdrawn.Compliant)
		})
	}

	// A certificate renewal disables the enrollment until the next token update.
	t.Run("certificate renewal", func(t *testing.T) {
		h := newTestHostWithPlatform(t, ds, "renewal", "ios", nil)
		nanoEnrollAndSetHostMDMData(t, ds, h, false)
		_, err := ds.CreateHostConditionalAccessStatus(t.Context(), h.ID, h.UUID, "test@example.com", true)
		require.NoError(t, err)
		setEnabled(t, h, false)
		move(t, h)
		setEnabled(t, h, true)
		require.True(t, get(t, h).ConnectedToFleet)
	})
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
	checkIn := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	setNanoSeenTime(t, ds, phone.UUID, checkIn)
	for _, h := range []*fleet.Host{phone, tablet, mac, unverified, kept} {
		require.NoError(t, ds.SetHostConditionalAccessStatus(ctx, h.ID, true, true))
	}
	require.NoError(t, ds.SetHostConditionalAccessStatus(ctx, notCompliant.ID, true, false))
	before := list()
	require.Len(t, before, 5)
	require.False(t, before[0].HostDeleted)

	require.NoError(t, ds.DeleteHost(ctx, phone.ID))
	require.NoError(t, ds.DeleteHosts(ctx, []uint{tablet.ID, mac.ID, unverified.ID, notCompliant.ID, neverReported.ID}))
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

	// A device still enrolled when its host was deleted comes back as a new host. Only a verified
	// registration replaces the deleted host's, which the old report must not settle.
	recreated := newTestHostWithPlatform(t, ds, "recreated", "ios", nil)
	_, err = ds.CreateHostConditionalAccessStatus(ctx, recreated.ID, "entra-phone", "phone@example.com", false)
	_, isConflict := errors.AsType[*fleet.ConflictError](err)
	require.True(t, isConflict, "err: %v", err)
	changed, err := ds.CreateHostConditionalAccessStatus(ctx, recreated.ID, "entra-phone", "phone@example.com", true)
	require.NoError(t, err)
	require.True(t, changed)
	require.NoError(t, ds.ConfirmAppleMobileConditionalAccess(ctx, &after[0].HostConditionalAccessStatus, false, false))
	require.Equal(t, []uint{kept.ID, recreated.ID}, rowHostIDs())

	setReporting(false)
	require.NoError(t, ds.DeleteHost(ctx, kept.ID))
	require.Equal(t, []uint{recreated.ID}, rowHostIDs())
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
	first := list(0, 1)
	require.Len(t, first, 1)
	require.Equal(t, phone.ID, first[0].HostID)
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

	_, err := ds.writer(ctx).ExecContext(ctx, "UPDATE nano_enrollments SET enabled = 0 WHERE id = ?", phone.UUID)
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
}
