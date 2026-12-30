package mysql

import (
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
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

func TestGetAppleProfileReconcileSnapshotResetsPendingInstallWithoutQueuedCommand(t *testing.T) {
	ds := CreateMySQLDS(t)
	ctx := t.Context()

	h, err := ds.NewHost(ctx, &fleet.Host{
		OsqueryHostID: new("osquery-orphan"), NodeKey: new("nodekey-orphan"), UUID: "uuid-orphan",
		Hostname: "hostname-orphan", Platform: "darwin",
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, h, false)
	require.NoError(t, ds.SetOrUpdateMDMData(ctx, h.ID, false, true, "https://example.com", true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone))

	_, err = ds.writer(ctx).ExecContext(ctx, `INSERT INTO nano_commands (command_uuid, request_type, command) VALUES ('cmd-queued', 'InstallProfile', '<?xml')`)
	require.NoError(t, err)

	insertRow := func(hostUUID, profUUID, cmdUUID string, age time.Duration) {
		_, err := ds.writer(ctx).ExecContext(ctx, `
			INSERT INTO host_mdm_apple_profiles
				(profile_uuid, profile_identifier, profile_name, host_uuid, status, operation_type, command_uuid, checksum, updated_at)
			VALUES (?, ?, ?, ?, 'pending', 'install', ?, UNHEX(MD5(?)), NOW(6) - INTERVAL ? SECOND)`,
			profUUID, "id-"+profUUID, "name-"+profUUID, hostUUID, cmdUUID, profUUID, int(age.Seconds()))
		require.NoError(t, err)
	}
	// The pending row was written but the process died before the command was queued.
	insertRow(h.UUID, "a-orphan", "cmd-never-queued", time.Hour)
	// The command is queued, so the row is tracking it.
	insertRow(h.UUID, "a-queued", "cmd-queued", time.Hour)
	// Recently written, the enqueue may still be in flight.
	insertRow(h.UUID, "a-recent", "cmd-in-flight", 0)

	_, _, _, currentByHost, _, _, err := ds.GetAppleProfileReconcileSnapshot(ctx, "", 100)
	require.NoError(t, err)

	byProfile := make(map[string]fleet.MDMAppleProfilePayload)
	for _, p := range currentByHost[h.UUID] {
		byProfile[p.ProfileUUID] = *p
	}
	require.Len(t, byProfile, 3)
	require.Nil(t, byProfile["a-orphan"].Status)
	queuedStatus, recentStatus := byProfile["a-queued"].Status, byProfile["a-recent"].Status
	require.NotNil(t, queuedStatus)
	require.Equal(t, fleet.MDMDeliveryPending, *queuedStatus)
	require.NotNil(t, recentStatus)
	require.Equal(t, fleet.MDMDeliveryPending, *recentStatus)

	// The first snapshot claimed the orphaned row, so a concurrent reconciler leaves it pending.
	_, _, _, currentByHost, _, _, err = ds.GetAppleProfileReconcileSnapshot(ctx, "", 100)
	require.NoError(t, err)
	require.Len(t, currentByHost[h.UUID], 3)
	for _, p := range currentByHost[h.UUID] {
		require.NotNil(t, p.Status, p.ProfileUUID)
		require.Equal(t, fleet.MDMDeliveryPending, *p.Status, p.ProfileUUID)
	}

	// Another host has an orphaned row with the same profile and command, it must not reset this host's entry.
	insertRow("uuid-orphan-other", "a-orphan", "cmd-old", time.Hour)

	// A stale read still shows an old command that the primary row no longer tracks, so it is left as is.
	staleRow := &fleet.MDMAppleProfilePayload{
		ProfileUUID: "a-orphan", HostUUID: h.UUID, CommandUUID: "cmd-old",
		Status: &fleet.MDMDeliveryPending, OperationType: fleet.MDMOperationTypeInstall,
	}
	stale := map[string][]*fleet.MDMAppleProfilePayload{h.UUID: {staleRow}}
	require.NoError(t, ds.resetOrphanedPendingAppleProfileInstalls(ctx, stale))
	require.NotNil(t, staleRow.Status)
	require.Equal(t, fleet.MDMDeliveryPending, *staleRow.Status)

	// A worker that found the row before another one claimed it cannot claim it again.
	claimed, err := ds.claimOrphanedPendingAppleProfileInstalls(ctx, map[orphanedAppleProfileKey]struct{}{
		{h.UUID, "a-orphan", "cmd-never-queued"}: {},
	})
	require.NoError(t, err)
	require.Empty(t, claimed)

	// A row whose command is queued is not orphaned, so it is never claimed.
	claimed, err = ds.claimOrphanedPendingAppleProfileInstalls(ctx, map[orphanedAppleProfileKey]struct{}{
		{h.UUID, "a-queued", "cmd-queued"}: {},
	})
	require.NoError(t, err)
	require.Empty(t, claimed)

	// The claim only matches the command the row still tracks.
	insertRow(h.UUID, "b-orphan", "cmd-b-new", time.Hour)
	claimed, err = ds.claimOrphanedPendingAppleProfileInstalls(ctx, map[orphanedAppleProfileKey]struct{}{
		{h.UUID, "b-orphan", "cmd-b-old"}: {},
	})
	require.NoError(t, err)
	require.Empty(t, claimed)

	// The shared profile getter also serves read-only callers, so it reports the row as is and does not claim it.
	byUUID, err := ds.BulkGetHostMDMAppleProfilesByUUIDs(ctx, []string{h.UUID})
	require.NoError(t, err)
	for _, p := range byUUID[h.UUID] {
		require.NotNil(t, p.Status, p.ProfileUUID)
	}

	// Of two workers racing for the same orphaned row, only the first claims it.
	key := orphanedAppleProfileKey{h.UUID, "b-orphan", "cmd-b-new"}
	claimed, err = ds.claimOrphanedPendingAppleProfileInstalls(ctx, map[orphanedAppleProfileKey]struct{}{key: {}})
	require.NoError(t, err)
	require.Contains(t, claimed, key)
	claimed, err = ds.claimOrphanedPendingAppleProfileInstalls(ctx, map[orphanedAppleProfileKey]struct{}{key: {}})
	require.NoError(t, err)
	require.Empty(t, claimed)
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
