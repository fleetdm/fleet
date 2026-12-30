package mysql

import (
	"context"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/fleetdm/fleet/v4/server/service"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

func TestGetAppleProfileReconcileSnapshotChecksMDMStatus(t *testing.T) {
	ds := CreateMySQLDS(t)
	ctx := t.Context()

	// Both hosts are darwin and fully nano-enrolled (Device enrollment +
	// nano_devices row), so the only thing that differs between them is their
	// host_mdm.enrolled flag. This isolates the EXISTS(host_mdm ... enrolled = 1)
	// filter in the reconcile query.
	newEnrolledHost := func(suffix string, enrolled bool) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			OsqueryHostID:   new("osquery-" + suffix),
			NodeKey:         new("nodekey-" + suffix),
			UUID:            "uuid-" + suffix,
			Hostname:        "hostname-" + suffix,
			HardwareSerial:  "serial-" + suffix,
			Platform:        "darwin",
		})
		require.NoError(t, err)

		nanoEnroll(t, ds, h, false)
		err = ds.SetOrUpdateMDMData(ctx, h.ID, false, enrolled, "https://example.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
		require.NoError(t, err)

		return h
	}

	// host_mdm.enrolled = 1 -> should be returned.
	enrolledHost := newEnrolledHost("enrolled", true)
	// host_mdm.enrolled = 0 -> should NOT be returned.
	notEnrolledHost := newEnrolledHost("not-enrolled", false)

	hosts, _, _, _, _, _, err := ds.GetAppleProfileReconcileSnapshot(ctx, "", 100)
	require.NoError(t, err)

	gotUUIDs := make(map[string]struct{}, len(hosts))
	for _, h := range hosts {
		gotUUIDs[h.UUID] = struct{}{}
	}

	require.Contains(t, gotUUIDs, enrolledHost.UUID, "host with host_mdm.enrolled = 1 should be returned")
	require.NotContains(t, gotUUIDs, notEnrolledHost.UUID, "host with host_mdm.enrolled = 0 should not be returned")
}

func TestGetAppleProfileReconcileSnapshotIncludesOptIns(t *testing.T) {
	ds := CreateMySQLDS(t)
	ctx := t.Context()

	h, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID: new("osquery-optin"), NodeKey: new("nodekey-optin"), UUID: "uuid-optin",
		Hostname: "hostname-optin", Platform: "darwin",
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, h, false)
	require.NoError(t, ds.SetOrUpdateMDMData(ctx, h.ID, false, true, "https://example.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone))
	require.NoError(t, ds.ApplyHostMDMProfileOptInChanges(ctx, &fleet.MDMProfileOptInChanges{
		Add: []fleet.HostProfileUUID{{HostUUID: h.UUID, ProfileUUID: "a1"}, {HostUUID: "uuid-not-in-window", ProfileUUID: "a2"}},
	}))

	hosts, _, _, _, optIns, _, err := ds.GetAppleProfileReconcileSnapshot(ctx, "", 100)
	require.NoError(t, err)
	require.Len(t, hosts, 1)
	require.Equal(t, map[string]map[string]struct{}{h.UUID: {"a1": {}}}, optIns)
}

func TestGetAppleProfileReconcileSnapshotPageFullWithDuplicateUUIDs(t *testing.T) {
	ds := CreateMySQLDS(t)
	ctx := t.Context()

	newHost := func(suffix, uuid string) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			OsqueryHostID:   new("osquery-" + suffix),
			NodeKey:         new("nodekey-" + suffix),
			UUID:            uuid,
			Hostname:        "hostname-" + suffix,
			HardwareSerial:  "serial-" + suffix,
			Platform:        "darwin",
		})
		require.NoError(t, err)
		err = ds.SetOrUpdateMDMData(ctx, h.ID, false, true, "https://example.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
		require.NoError(t, err)
		return h
	}

	// Three UUIDs in cursor order; the middle one has two hosts rows — the
	// duplicate-enrollment state DEP re-enrollment can leave behind. The single
	// nano enrollment for the shared UUID joins both rows, so the window query
	// yields four raw rows: uuid-a, uuid-b (x2), uuid-c.
	hA := newHost("a", "uuid-a")
	nanoEnroll(t, ds, hA, false)
	newHost("b1", "uuid-b")
	hB2 := newHost("b2", "uuid-b")
	nanoEnroll(t, ds, hB2, false)
	hC := newHost("c", "uuid-c")
	nanoEnroll(t, ds, hC, false)

	// batchSize 3 fills the raw page with [uuid-a, uuid-b, uuid-b], which
	// dedupes down to two hosts. pageFull must still report true: deciding
	// end-of-universe from the deduped length wraps the cursor early and
	// permanently starves every host past this page (here, uuid-c).
	hosts, _, _, _, _, pageFull, err := ds.GetAppleProfileReconcileSnapshot(ctx, "", 3)
	require.NoError(t, err)
	require.Len(t, hosts, 2)
	require.Equal(t, "uuid-a", hosts[0].UUID)
	require.Equal(t, "uuid-b", hosts[1].UUID)
	require.Equal(t, hB2.ID, hosts[1].HostID, "dedupe keeps the highest host id")
	require.True(t, pageFull, "raw page hit the SQL limit, more hosts may remain")

	// Resuming from the last deduped host reaches the previously-starved host.
	hosts, _, _, _, _, pageFull, err = ds.GetAppleProfileReconcileSnapshot(ctx, hosts[len(hosts)-1].UUID, 3)
	require.NoError(t, err)
	require.Len(t, hosts, 1)
	require.Equal(t, hC.UUID, hosts[0].UUID)
	require.False(t, pageFull)

	// The DDM snapshot shares the same host window; verify the same semantics.
	dHosts, _, _, _, dPageFull, err := ds.GetAppleDeclarationReconcileSnapshot(ctx, "", 3)
	require.NoError(t, err)
	require.Len(t, dHosts, 2)
	require.True(t, dPageFull, "raw page hit the SQL limit, more hosts may remain")

	// A raw page made up entirely of one duplicated UUID still makes progress:
	// pageFull is true, and the strict uuid > cursor pagination moves past
	// every row sharing that UUID on the next call.
	hosts, _, _, _, _, pageFull, err = ds.GetAppleProfileReconcileSnapshot(ctx, "uuid-a", 2)
	require.NoError(t, err)
	require.Len(t, hosts, 1)
	require.Equal(t, "uuid-b", hosts[0].UUID)
	require.True(t, pageFull, "raw page hit the SQL limit, more hosts may remain")
	hosts, _, _, _, _, _, err = ds.GetAppleProfileReconcileSnapshot(ctx, hosts[0].UUID, 2)
	require.NoError(t, err)
	require.Len(t, hosts, 1)
	require.Equal(t, hC.UUID, hosts[0].UUID)
}

func TestGetAppleMDMHostForReconcileIgnoresHostMDMStatus(t *testing.T) {
	ds := CreateMySQLDS(t)
	ctx := t.Context()

	// Both hosts are darwin and fully nano-enrolled (Device enrollment +
	// nano_devices row), so the only thing that differs between them is their
	// host_mdm.enrolled flag.
	newEnrolledHost := func(suffix string, enrolled bool) *fleet.Host {
		h, err := ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			OsqueryHostID:   new("osquery-" + suffix),
			NodeKey:         new("nodekey-" + suffix),
			UUID:            "uuid-" + suffix,
			Hostname:        "hostname-" + suffix,
			HardwareSerial:  "serial-" + suffix,
			Platform:        "darwin",
		})
		require.NoError(t, err)

		nanoEnroll(t, ds, h, false)
		err = ds.SetOrUpdateMDMData(ctx, h.ID, false, enrolled, "https://example.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
		require.NoError(t, err)

		return h
	}

	// host_mdm.enrolled = 1 -> should be returned.
	enrolledHost := newEnrolledHost("enrolled", true)

	info, err := ds.GetAppleMDMHostForReconcile(ctx, enrolledHost.UUID)
	require.NoError(t, err)

	require.NotNil(t, info)
	require.Equal(t, enrolledHost.UUID, info.UUID)

	// host_mdm.enrolled = 0 -> should also be returned for enrolling hosts
	notEnrolledHost := newEnrolledHost("not-enrolled", false)
	info, err = ds.GetAppleMDMHostForReconcile(ctx, notEnrolledHost.UUID)
	require.NoError(t, err)

	require.NotNil(t, info)
	require.Equal(t, notEnrolledHost.UUID, info.UUID)
}

func TestMDMAppleBatched(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"ReconcileAppleProfilesDuplicateHostUUID", testReconcileAppleProfilesDuplicateHostUUID},
	}

	for _, c := range cases {
		t.Helper()
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)

			c.fn(t, ds)
		})
	}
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
