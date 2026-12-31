package mysql

// Tests for mdm_idp_accounts.go. See that file for what belongs here.

import (
	"context"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/android"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMDMIdPAccountsReconciliation(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"AssociateHostMDMIdPAccountTriggersReconciliation", testAssociateHostMDMIdPAccountTriggersReconciliation},
		{"AndroidEnrollmentFlowWithIdP", testAndroidEnrollmentFlowWithIdP},
		{"ReconcileSupersedesManuallySetIdPMapping", testReconcileSupersedesManuallySetIdPMapping},
		{"TestMDMAppleIdPAccount", testMDMAppleIdPAccount},
		{"TestAssociateHostMDMIdPAccountFromSSO", testAssociateHostMDMIdPAccountFromSSO},
		{"TestHostMDMIdPAccountWritesReturnPrevious", testHostMDMIdPAccountWritesReturnPrevious},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)
			c.fn(t, ds)
		})
	}
}

// testAssociateHostMDMIdPAccountTriggersReconciliation verifies that calling AssociateHostMDMIdPAccount
// triggers email reconciliation for ANY platform (our change that fixes Android IdP)
func testAssociateHostMDMIdPAccountTriggersReconciliation(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// Android, macOS, Windows, and Linux to verify cross-platform
	// behavior. Windows and Linux pin down issue #45066: the Orbit Setup
	// Experience SSO callback (shared by Windows MSI / Linux Orbit enrollment
	// with End User Authentication).
	//
	// This test ensures the full AssociateHostMDMIdPAccount
	// populates host_emails on every supported platform.
	platforms := []struct {
		name     string
		platform string
		uuid     string
	}{
		{"Android", "android", "android-host-uuid"},
		{"macOS", "darwin", "macos-host-uuid"}, // Apple platforms
		{"Windows", "windows", "windows-host-uuid"},
		{"Linux", "ubuntu", "linux-host-uuid"},
	}

	// create IdP account
	idpAccount := &fleet.MDMIdPAccount{
		Username: "test.user",
		Fullname: "Test User",
		Email:    "test.user@example.com",
	}
	err := ds.InsertMDMIdPAccount(ctx, idpAccount)
	require.NoError(t, err)

	// get the generated UUID
	insertedAccount, err := ds.GetMDMIdPAccountByEmail(ctx, "test.user@example.com")
	require.NoError(t, err)
	require.NotNil(t, insertedAccount)
	idpAccount.UUID = insertedAccount.UUID

	for _, p := range platforms {
		t.Run(p.name, func(t *testing.T) {
			// Create host for this platform
			host := &fleet.Host{
				Hostname:      p.name + "-host",
				UUID:          p.uuid,
				Platform:      p.platform,
				OSVersion:     "Test OS",
				NodeKey:       ptr.String(p.uuid + "-key"),
				OsqueryHostID: ptr.String(p.uuid + "-osquery"),
			}

			h, err := ds.NewHost(ctx, host)
			require.NoError(t, err)
			require.NotZero(t, h.ID)

			// associate host with IdP account, should trigger reconciliation
			_, err = ds.AssociateHostMDMIdPAccount(ctx, p.uuid, idpAccount.UUID)
			require.NoError(t, err)

			// host_emails table has IdP email
			var emails []string
			err = ds.writer(ctx).SelectContext(ctx, &emails,
				`SELECT email FROM host_emails WHERE host_id = ? AND source = ?`,
				h.ID, fleet.DeviceMappingMDMIdpAccounts)
			require.NoError(t, err)
			require.Len(t, emails, 1, "Platform %s should have exactly one IdP email after association", p.name)
			assert.Equal(t, "test.user@example.com", emails[0])

			// calling again shouldn't create duplicates
			_, err = ds.AssociateHostMDMIdPAccount(ctx, p.uuid, idpAccount.UUID)
			require.NoError(t, err)

			emails = nil
			err = ds.writer(ctx).SelectContext(ctx, &emails,
				`SELECT email FROM host_emails WHERE host_id = ? AND source = ?`,
				h.ID, fleet.DeviceMappingMDMIdpAccounts)
			require.NoError(t, err)
			require.Len(t, emails, 1, "Platform %s should still have exactly one IdP email after re-association", p.name)
			assert.Equal(t, "test.user@example.com", emails[0])
		})
	}
}

// testReconcileSupersedesManuallySetIdPMapping verifies that reconciling a
// host's IdP association on (re-)enrollment replaces a manually set IdP
// mapping (source "idp", written by SetOrUpdateIDPHostDeviceMapping) instead
// of adding a second mapping reported under the same "mdm_idp_accounts" API
// source (issue #49914: duplicate device mapping after EACS wipe and ADE
// re-enrollment).
func testReconcileSupersedesManuallySetIdPMapping(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	idpAccount := &fleet.MDMIdPAccount{
		Username: "sso.user",
		Fullname: "SSO User",
		Email:    "sso.user@example.com",
	}
	err := ds.InsertMDMIdPAccount(ctx, idpAccount)
	require.NoError(t, err)

	insertedAccount, err := ds.GetMDMIdPAccountByEmail(ctx, "sso.user@example.com")
	require.NoError(t, err)
	require.NotNil(t, insertedAccount)
	idpAccount.UUID = insertedAccount.UUID

	newDarwinHost := func(t *testing.T, uuid string) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			Hostname:      uuid + "-hostname",
			UUID:          uuid,
			Platform:      "darwin",
			NodeKey:       new(uuid + "-key"),
			OsqueryHostID: new(uuid + "-osquery"),
		})
		require.NoError(t, err)
		require.NotZero(t, h.ID)
		return h
	}

	countRawIdpRows := func(t *testing.T, hostID uint) int {
		var count int
		err := sqlx.GetContext(ctx, ds.writer(ctx), &count,
			`SELECT COUNT(*) FROM host_emails WHERE host_id = ? AND source = ?`,
			hostID, fleet.DeviceMappingIDP)
		require.NoError(t, err)
		return count
	}

	t.Run("manual mapping with different email", func(t *testing.T) {
		host := newDarwinHost(t, "uuid-manual-diff")

		_, err := ds.SetOrUpdateIDPHostDeviceMapping(ctx, host.ID, "someone.else@example.com")
		require.NoError(t, err)

		// enrollment reconciles the association and supersedes the manual mapping
		_, err = ds.AssociateHostMDMIdPAccount(ctx, host.UUID, idpAccount.UUID)
		require.NoError(t, err)

		mappings, err := ds.ListHostDeviceMapping(ctx, host.ID)
		require.NoError(t, err)
		require.Len(t, mappings, 1)
		assert.Equal(t, "sso.user@example.com", mappings[0].Email)
		assert.Equal(t, fleet.DeviceMappingMDMIdpAccounts, mappings[0].Source)
		assert.Zero(t, countRawIdpRows(t, host.ID))
	})

	t.Run("manual mapping with same email", func(t *testing.T) {
		host := newDarwinHost(t, "uuid-manual-same")

		_, err := ds.SetOrUpdateIDPHostDeviceMapping(ctx, host.ID, "sso.user@example.com")
		require.NoError(t, err)

		_, err = ds.AssociateHostMDMIdPAccount(ctx, host.UUID, idpAccount.UUID)
		require.NoError(t, err)

		mappings, err := ds.ListHostDeviceMapping(ctx, host.ID)
		require.NoError(t, err)
		require.Len(t, mappings, 1)
		assert.Equal(t, "sso.user@example.com", mappings[0].Email)
		assert.Equal(t, fleet.DeviceMappingMDMIdpAccounts, mappings[0].Source)
		assert.Zero(t, countRawIdpRows(t, host.ID))
	})

	t.Run("correct mapping kept and stray manual mapping removed", func(t *testing.T) {
		host := newDarwinHost(t, "uuid-hit-plus-manual")

		// a correct enrollment row already exists alongside a stray manual row
		// with a different email
		_, err := ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO host_emails (host_id, email, source) VALUES (?, ?, ?), (?, ?, ?)`,
			host.ID, "sso.user@example.com", fleet.DeviceMappingMDMIdpAccounts,
			host.ID, "someone.else@example.com", fleet.DeviceMappingIDP)
		require.NoError(t, err)

		_, err = ds.AssociateHostMDMIdPAccount(ctx, host.UUID, idpAccount.UUID)
		require.NoError(t, err)

		mappings, err := ds.ListHostDeviceMapping(ctx, host.ID)
		require.NoError(t, err)
		require.Len(t, mappings, 1)
		assert.Equal(t, "sso.user@example.com", mappings[0].Email)
		assert.Equal(t, fleet.DeviceMappingMDMIdpAccounts, mappings[0].Source)
		assert.Zero(t, countRawIdpRows(t, host.ID))
	})

	t.Run("existing duplicate mapping is healed on re-enrollment", func(t *testing.T) {
		host := newDarwinHost(t, "uuid-dup")

		// manufacture the duplicate state from #49914: a manual "idp" row alongside
		// an enrollment "mdm_idp_accounts" row with the same email
		_, err := ds.writer(ctx).ExecContext(ctx,
			`INSERT INTO host_emails (host_id, email, source) VALUES (?, ?, ?), (?, ?, ?)`,
			host.ID, "sso.user@example.com", fleet.DeviceMappingIDP,
			host.ID, "sso.user@example.com", fleet.DeviceMappingMDMIdpAccounts)
		require.NoError(t, err)

		_, err = ds.AssociateHostMDMIdPAccount(ctx, host.UUID, idpAccount.UUID)
		require.NoError(t, err)

		mappings, err := ds.ListHostDeviceMapping(ctx, host.ID)
		require.NoError(t, err)
		require.Len(t, mappings, 1)
		assert.Equal(t, "sso.user@example.com", mappings[0].Email)
		assert.Equal(t, fleet.DeviceMappingMDMIdpAccounts, mappings[0].Source)
		assert.Zero(t, countRawIdpRows(t, host.ID))
	})

	t.Run("device-reported mapping superseded by enrollment", func(t *testing.T) {
		host := newDarwinHost(t, "uuid-entra-join")

		// only SCIM-provisioned users are mapped from the device; a username of its
		// own so creating it cannot link a host left behind by another subtest
		_, err := ds.CreateScimUser(ctx, &fleet.ScimUser{
			UserName:   "entra.join@example.com",
			GivenName:  new("Entra"),
			FamilyName: new("Join"),
		})
		require.NoError(t, err)

		updated, err := ds.SetOrUpdateEntraJoinHostDeviceMapping(ctx, host.ID, "entra.join@example.com")
		require.NoError(t, err)
		require.True(t, updated)

		_, err = ds.AssociateHostMDMIdPAccount(ctx, host.UUID, idpAccount.UUID)
		require.NoError(t, err)

		mappings, err := ds.ListHostDeviceMapping(ctx, host.ID)
		require.NoError(t, err)
		require.Len(t, mappings, 1)
		assert.Equal(t, "sso.user@example.com", mappings[0].Email)
		assert.Equal(t, fleet.DeviceMappingMDMIdpAccounts, mappings[0].Source)
		var entraRows int
		err = sqlx.GetContext(ctx, ds.writer(ctx), &entraRows,
			`SELECT COUNT(*) FROM host_emails WHERE host_id = ? AND source = ?`, host.ID, fleet.DeviceMappingEntraJoin)
		require.NoError(t, err)
		assert.Zero(t, entraRows)
		// the SCIM link that came with the device-reported mapping is gone too, so the
		// authenticated user can be linked instead of the stale one surviving
		_, err = ds.ScimUserByHostID(ctx, host.ID)
		require.True(t, fleet.IsNotFound(err))
	})

	t.Run("device report committed after the reconcile's snapshot is superseded too", func(t *testing.T) {
		host := newDarwinHost(t, "uuid-entra-join-race")
		_, err := ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: "entra.race@example.com"})
		require.NoError(t, err)

		tx, err := ds.writer(ctx).BeginTxx(ctx, nil)
		require.NoError(t, err)
		t.Cleanup(func() { _ = tx.Rollback() })
		// fixes this transaction's snapshot before the device report below
		var snapshotRows int
		require.NoError(t, sqlx.GetContext(ctx, tx, &snapshotRows, `SELECT COUNT(*) FROM host_emails WHERE host_id = ?`, host.ID))
		require.Zero(t, snapshotRows)

		updated, err := ds.SetOrUpdateEntraJoinHostDeviceMapping(ctx, host.ID, "entra.race@example.com")
		require.NoError(t, err)
		require.True(t, updated)

		_, err = associateHostMDMIdPAccountDB(ctx, tx, host.UUID, idpAccount.UUID)
		require.NoError(t, err)
		_, err = reconcileHostEmailsFromMdmIdpAccountsDB(ctx, tx, ds.logger, host.ID)
		require.NoError(t, err)
		require.NoError(t, tx.Commit())

		mappings, err := ds.ListHostDeviceMapping(ctx, host.ID)
		require.NoError(t, err)
		require.Len(t, mappings, 1)
		assert.Equal(t, "sso.user@example.com", mappings[0].Email)
		assert.False(t, mappings[0].DeviceReported)
		_, err = ds.ScimUserByHostID(ctx, host.ID)
		require.True(t, fleet.IsNotFound(err))
	})

	t.Run("manual mapping survives reconcile without idp account", func(t *testing.T) {
		host := newDarwinHost(t, "uuid-manual-no-idp")

		_, err := ds.SetOrUpdateIDPHostDeviceMapping(ctx, host.ID, "someone.else@example.com")
		require.NoError(t, err)

		// no host_mdm_idp_accounts association exists (e.g. re-enrollment without SSO)
		err = ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
			_, err := reconcileHostEmailsFromMdmIdpAccountsDB(ctx, tx, ds.logger, host.ID)
			return err
		})
		require.NoError(t, err)

		mappings, err := ds.ListHostDeviceMapping(ctx, host.ID)
		require.NoError(t, err)
		require.Len(t, mappings, 1)
		assert.Equal(t, "someone.else@example.com", mappings[0].Email)
		// a lone manual mapping is still reported under the translated
		// "mdm_idp_accounts" source
		assert.Equal(t, fleet.DeviceMappingMDMIdpAccounts, mappings[0].Source)
		assert.Equal(t, 1, countRawIdpRows(t, host.ID))
	})
}

// testAndroidEnrollmentFlowWithIdP tests the complete Android enrollment flow
// as it happens in production: NewAndroidHost followed by AssociateHostMDMIdPAccount
func testAndroidEnrollmentFlowWithIdP(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	// create IdP account (during SSO login)
	idpAccount := &fleet.MDMIdPAccount{
		Username: "android.user",
		Fullname: "Android User",
		Email:    "android.user@example.com",
	}
	err := ds.InsertMDMIdPAccount(ctx, idpAccount)
	require.NoError(t, err)

	insertedAccount, err := ds.GetMDMIdPAccountByEmail(ctx, "android.user@example.com")
	require.NoError(t, err)
	require.NotNil(t, insertedAccount)
	idpAccount.UUID = insertedAccount.UUID

	// simulate Android device enrollment
	const enterpriseSpecificID = "android-device-001"
	androidHost := &fleet.AndroidHost{
		Host: &fleet.Host{
			Hostname:       "Android Device",
			ComputerName:   "Pixel 8",
			Platform:       "android",
			OSVersion:      "Android 14",
			Build:          "UP1A.231005.007",
			Memory:         8192,
			HardwareSerial: "SERIAL123",
			CPUType:        "arm64",
			HardwareModel:  "Pixel 8",
			HardwareVendor: "Google",
			UUID:           "android-uuid-001",
		},
		Device: &android.Device{
			DeviceID:             "device-001",
			EnterpriseSpecificID: ptr.String(enterpriseSpecificID),
		},
	}
	androidHost.SetNodeKey(enterpriseSpecificID)

	// simulates enrollment call
	result, err := ds.NewAndroidHost(ctx, androidHost, false)
	require.NoError(t, err)
	require.NotZero(t, result.Host.ID)

	// no emails yet
	var emails []string
	err = ds.writer(ctx).SelectContext(ctx, &emails,
		`SELECT email FROM host_emails WHERE host_id = ? AND source = ?`,
		result.Host.ID, fleet.DeviceMappingMDMIdpAccounts)
	require.NoError(t, err)
	require.Empty(t, emails, "No IdP emails should exist immediately after NewAndroidHost")

	// associate with IdP account
	_, err = ds.AssociateHostMDMIdPAccount(ctx, "android-uuid-001", idpAccount.UUID)
	require.NoError(t, err)

	// verify reconciliation happened
	err = ds.writer(ctx).SelectContext(ctx, &emails,
		`SELECT email FROM host_emails WHERE host_id = ? AND source = ?`,
		result.Host.ID, fleet.DeviceMappingMDMIdpAccounts)
	require.NoError(t, err)
	require.Len(t, emails, 1)
	assert.Equal(t, "android.user@example.com", emails[0])

	// the host record (for username field in the future)
	host, err := ds.Host(ctx, result.Host.ID)
	require.NoError(t, err)
	require.NotNil(t, host)
	// N.b.: if/when username field is added to hosts table, verify it here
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
		OsqueryHostID:   new("host1-osquery-id"),
		NodeKey:         new("host1-node-key"),
		UUID:            "host1-test-mdm-profiles",
		Hostname:        "hostname1",
	})
	require.NoError(t, err)

	host2, err := ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now(),
		OsqueryHostID:   new("host2-osquery-id"),
		NodeKey:         new("host2-node-key"),
		UUID:            "host2-test-mdm-profiles",
		Hostname:        "hostname2",
	})
	require.NoError(t, err)

	idpAccounts, err := ds.GetMDMIdPAccountsByHostUUIDs(ctx, []string{host1.UUID, host2.UUID})
	require.NoError(t, err)
	require.Empty(t, idpAccounts)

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
	require.Equal(t, acc1, idpAccounts[host1.UUID])
	require.Equal(t, acc2, idpAccounts[host2.UUID])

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
