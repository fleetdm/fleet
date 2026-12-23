package mysql

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	microsoft_mdm "github.com/fleetdm/fleet/v4/server/mdm/microsoft"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWindowsMDMUUIDOwners(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"Owners", testWindowsMDMUUIDOwners},
		{"EmptyUUIDNeverMatchesUnlinkedEnrollment", testWindowsMDMEmptyUUIDNeverMatchesUnlinkedEnrollment},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)
			c.fn(t, ds)
		})
	}
}

func testWindowsMDMUUIDOwners(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	newHost := func(hostUUID string, opts ...test.NewHostOption) *fleet.Host {
		name := "uuid-owner-" + uuid.NewString()
		return test.NewHost(t, ds, name, "10.0.0.1", name, hostUUID, time.Now(), append(opts, test.WithPlatform("windows"))...)
	}
	ownerOf := func(t *testing.T, hostUUID string) uint {
		ownerID, err := ds.GetWindowsMDMUUIDOwner(ctx, hostUUID)
		require.NoError(t, err)
		return ownerID
	}
	link := func(h *fleet.Host, device *fleet.MDMWindowsEnrolledDevice) (bool, error) {
		return ds.UpdateMDMWindowsEnrollmentsHostUUID(ctx, h.ID, h.UUID, device.MDMDeviceID)
	}
	requireOwnedByOther := func(t *testing.T, err error, owner *fleet.Host) {
		ownedErr, ok := errors.AsType[*fleet.WindowsMDMUUIDOwnedByOtherHostError](err)
		require.True(t, ok, "got %v", err)
		assert.Equal(t, owner.ID, ownedErr.OwnerHostID)
	}
	loadDevice := func(t *testing.T, deviceID string) *fleet.MDMWindowsEnrolledDevice {
		loaded, err := ds.MDMWindowsGetEnrolledDeviceWithDeviceID(ctx, deviceID)
		require.NoError(t, err)
		return loaded
	}
	execSQL := func(t *testing.T, stmt string, args ...any) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, stmt, args...)
			return err
		})
	}
	newTeam := func(t *testing.T) *fleet.Team {
		team, err := ds.NewTeam(ctx, &fleet.Team{Name: "uuid-owner-" + uuid.NewString()})
		require.NoError(t, err)
		return team
	}
	setMDMEnrolled := func(t *testing.T, h *fleet.Host) {
		require.NoError(t, ds.SetOrUpdateMDMData(ctx, h.ID, false, true, "https://example.com", false, fleet.WellKnownMDMFleet, "",
			fleet.PersonalEnrollmentTypeNone))
	}

	t.Run("a link claims an unowned UUID and the owner keeps it", func(t *testing.T) {
		sharedUUID := uuid.NewString()
		first, second := newHost(sharedUUID), newHost(sharedUUID)
		device := insertWindowsEnrollment(t, ds, uuid.NewString(), "")

		updated, err := link(first, device)
		require.NoError(t, err)
		assert.True(t, updated)
		assert.Equal(t, first.ID, ownerOf(t, sharedUUID))

		_, err = link(second, device)
		requireOwnedByOther(t, err, first)
		assert.Equal(t, first.ID, ownerOf(t, sharedUUID))

		updated, err = link(first, device)
		require.NoError(t, err)
		assert.False(t, updated)

		// Other hardware reporting the same UUID, such as a cloned VM, is not linked.
		clone := insertWindowsEnrollment(t, ds, uuid.NewString(), "")
		_, err = link(second, clone)
		requireOwnedByOther(t, err, first)
		assert.Empty(t, loadDevice(t, clone.MDMDeviceID).HostUUID)
	})

	t.Run("an unchanged link claims an unowned UUID regardless of case", func(t *testing.T) {
		host := newHost(strings.ToUpper(uuid.NewString()))
		device := insertWindowsEnrollment(t, ds, uuid.NewString(), strings.ToLower(host.UUID))
		execSQL(t, `DELETE FROM host_mdm_uuid_owners WHERE host_uuid = ?`, host.UUID)

		updated, err := link(host, device)
		require.NoError(t, err)
		assert.False(t, updated)
		assert.Equal(t, host.ID, ownerOf(t, host.UUID))
	})

	t.Run("a fleetd enrollment claims for the enrolling host", func(t *testing.T) {
		sharedUUID := uuid.NewString()
		first, second := newHost(sharedUUID), newHost(sharedUUID)
		enrollment := func(h *fleet.Host) *fleet.MDMWindowsEnrolledDevice {
			return &fleet.MDMWindowsEnrolledDevice{
				MDMDeviceID:            uuid.NewString(),
				MDMHardwareID:          uuid.NewString(),
				MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
				MDMDeviceType:          "CIMClient_Windows",
				MDMDeviceName:          "DESKTOP",
				MDMEnrollType:          "ProgrammaticEnrollment",
				MDMEnrollProtoVersion:  "5.0",
				MDMEnrollClientVersion: "10.0",
				HostUUID:               h.UUID,
				LinkedHostID:           &h.ID,
			}
		}

		require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, enrollment(first)))
		assert.Equal(t, first.ID, ownerOf(t, sharedUUID))

		refused := enrollment(second)
		requireOwnedByOther(t, ds.MDMWindowsInsertEnrolledDevice(ctx, refused), first)
		_, err := ds.MDMWindowsGetEnrolledDeviceWithHardwareID(ctx, refused.MDMHardwareID)
		require.True(t, fleet.IsNotFound(err), "the refused enrollment is not stored")
	})

	t.Run("the owner records the hardware ID of its enrollment", func(t *testing.T) {
		hardwareOf := func(t *testing.T, h *fleet.Host) string {
			hardwareID, err := ds.GetWindowsMDMUUIDOwnerHardwareID(ctx, h.ID, h.UUID)
			require.NoError(t, err)
			return hardwareID
		}
		sharedUUID := uuid.NewString()
		owner, other := newHost(sharedUUID), newHost(sharedUUID)
		device := insertWindowsEnrollment(t, ds, uuid.NewString(), "")
		_, err := link(owner, device)
		require.NoError(t, err)
		assert.Equal(t, device.MDMHardwareID, hardwareOf(t, owner))
		assert.Empty(t, hardwareOf(t, other), "only the owner has one")

		// Re-enrolling after a wipe deletes the enrollment, and the owner keeps its hardware ID.
		_, err = ds.MDMWindowsDeleteEnrolledDeviceOnReenrollment(ctx, device.MDMHardwareID)
		require.NoError(t, err)
		assert.Equal(t, device.MDMHardwareID, hardwareOf(t, owner))

		replacement := insertWindowsEnrollment(t, ds, uuid.NewString(), "")
		_, err = link(owner, replacement)
		require.NoError(t, err)
		assert.Equal(t, replacement.MDMHardwareID, hardwareOf(t, owner))

		// An owner without one, as the migration leaves a UUID linked from two devices, gets it from an unchanged link.
		execSQL(t, `UPDATE host_mdm_uuid_owners SET mdm_hardware_id = '' WHERE host_id = ?`, owner.ID)
		updated, err := link(owner, replacement)
		require.NoError(t, err)
		assert.False(t, updated)
		assert.Equal(t, replacement.MDMHardwareID, hardwareOf(t, owner))

		// Linked enrollments of the device ID from two hardware IDs leave it unknown which is the host's device, newly linked or not.
		execSQL(t, `UPDATE host_mdm_uuid_owners SET mdm_hardware_id = '' WHERE host_id = ?`, owner.ID)
		overlapping := *replacement
		overlapping.MDMHardwareID, overlapping.HostUUID = uuid.NewString(), ""
		require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, &overlapping))
		for _, wantUpdated := range []bool{true, false} {
			updated, err = link(owner, replacement)
			require.NoError(t, err)
			assert.Equal(t, wantUpdated, updated)
			assert.Empty(t, hardwareOf(t, owner))
		}

		enrolled := newHost(uuid.NewString())
		fleetdEnrollment := &fleet.MDMWindowsEnrolledDevice{
			MDMDeviceID:            uuid.NewString(),
			MDMHardwareID:          uuid.NewString(),
			MDMDeviceState:         microsoft_mdm.MDMDeviceStateEnrolled,
			MDMDeviceType:          "CIMClient_Windows",
			MDMDeviceName:          "DESKTOP",
			MDMEnrollType:          "ProgrammaticEnrollment",
			MDMEnrollProtoVersion:  "5.0",
			MDMEnrollClientVersion: "10.0",
			HostUUID:               enrolled.UUID,
			LinkedHostID:           &enrolled.ID,
		}
		require.NoError(t, ds.MDMWindowsInsertEnrolledDevice(ctx, fleetdEnrollment))
		assert.Equal(t, fleetdEnrollment.MDMHardwareID, hardwareOf(t, enrolled))
	})

	t.Run("only an owner whose host is gone is replaced", func(t *testing.T) {
		// Losing its enrollment, as between the two steps of a re-enrollment, doesn't end ownership.
		unenrolledUUID := uuid.NewString()
		unenrolled, next := newHost(unenrolledUUID), newHost(unenrolledUUID)
		device := insertWindowsEnrollment(t, ds, uuid.NewString(), "")
		_, err := link(unenrolled, device)
		require.NoError(t, err)
		require.NoError(t, ds.MDMWindowsDeleteEnrolledDeviceWithDeviceID(ctx, device.MDMDeviceID))
		assert.Equal(t, unenrolled.ID, ownerOf(t, unenrolledUUID))
		_, err = link(next, insertWindowsEnrollment(t, ds, uuid.NewString(), ""))
		requireOwnedByOther(t, err, unenrolled)
		reenrolled := insertWindowsEnrollment(t, ds, uuid.NewString(), "")
		updated, err := link(unenrolled, reenrolled)
		require.NoError(t, err)
		assert.True(t, updated)

		// A device ID that matches no enrollment claims nothing.
		unclaimedUUID := uuid.NewString()
		unclaimed := newHost(unclaimedUUID)
		updated, err = ds.UpdateMDMWindowsEnrollmentsHostUUID(ctx, unclaimed.ID, unclaimedUUID, uuid.NewString())
		require.NoError(t, err)
		assert.False(t, updated)
		assert.Zero(t, ownerOf(t, unclaimedUUID))

		// Its host row is gone without deleteHosts.
		goneUUID := uuid.NewString()
		gone, replacement := newHost(goneUUID), newHost(goneUUID)
		device = insertWindowsEnrollment(t, ds, uuid.NewString(), "")
		_, err = link(gone, device)
		require.NoError(t, err)
		execSQL(t, `DELETE FROM hosts WHERE id = ?`, gone.ID)
		assert.Zero(t, ownerOf(t, goneUUID))
		replacementDevice := insertWindowsEnrollment(t, ds, uuid.NewString(), "")
		_, err = link(replacement, replacementDevice)
		require.NoError(t, err)
		assert.Equal(t, replacement.ID, ownerOf(t, goneUUID))
		hardwareID, err := ds.GetWindowsMDMUUIDOwnerHardwareID(ctx, replacement.ID, goneUUID)
		require.NoError(t, err)
		assert.Equal(t, replacementDevice.MDMHardwareID, hardwareID, "not the gone host's")
		_, err = link(replacement, device)
		require.NoError(t, err)
	})

	t.Run("only the owner is the device's MDM host", func(t *testing.T) {
		teamA, teamB := newTeam(t), newTeam(t)
		sharedUUID := uuid.NewString()
		// The stale host has the higher id, which lookups fall back to without an owner.
		owner := newHost(sharedUUID, test.WithTeamID(teamA.ID))
		stale := newHost(sharedUUID, test.WithTeamID(teamB.ID))
		setMDMEnrolled(t, stale)
		deviceID := windowsEnroll(t, ds, owner)

		for _, tc := range []struct {
			host      *fleet.Host
			connected bool
		}{{owner, true}, {stale, false}} {
			connected, err := ds.IsHostConnectedToFleetMDM(ctx, tc.host)
			require.NoError(t, err)
			assert.Equal(t, tc.connected, connected, "host %d", tc.host.ID)
			hostMDM, err := ds.GetHostMDM(ctx, tc.host.ID)
			require.NoError(t, err)
			assert.Equal(t, tc.connected, hostMDM.ConnectedToFleet, "host %d", tc.host.ID)
		}
		connected, err := ds.AreHostsConnectedToFleetMDM(ctx, []*fleet.Host{stale})
		require.NoError(t, err)
		assert.True(t, connected[sharedUUID], "the UUID's owner is connected")

		listed, err := ds.ListHosts(ctx, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{ConnectedToFleetFilter: new(true)})
		require.NoError(t, err)
		listedIDs := make([]uint, 0, len(listed))
		for _, h := range listed {
			listedIDs = append(listedIDs, h.ID)
		}
		assert.Contains(t, listedIDs, owner.ID)
		assert.NotContains(t, listedIDs, stale.ID)

		profileUUID := InsertWindowsProfileForTest(t, ds, 0)
		installWindowsProfilesAsVerified(t, ds, []string{sharedUUID}, []string{profileUUID})
		listed, err = ds.ListHosts(ctx, fleet.TeamFilter{User: test.UserAdmin}, fleet.HostListOptions{
			ProfileUUIDFilter: &profileUUID, ProfileStatusFilter: new(fleet.OSSettingsVerified),
		})
		require.NoError(t, err)
		require.Len(t, listed, 1)
		assert.Equal(t, owner.ID, listed[0].ID)

		lite, err := ds.WindowsHostLiteByUUID(ctx, sharedUUID)
		require.NoError(t, err)
		assert.Equal(t, owner.ID, lite.ID)
		assert.Equal(t, new(owner.ID), loadDevice(t, deviceID).LinkedHostID)
	})

	t.Run("deleting a host that isn't the owner keeps the device's MDM state", func(t *testing.T) {
		profileUUID := InsertWindowsProfileForTest(t, ds, 0)
		sharedUUID := uuid.NewString()
		stale := newHost(sharedUUID)
		owner := newHost(sharedUUID)
		deviceID := windowsEnroll(t, ds, owner)
		installWindowsProfilesAsVerified(t, ds, []string{sharedUUID}, []string{profileUUID})
		profileRows := func(t *testing.T) int {
			profiles, err := ds.GetHostMDMWindowsProfiles(ctx, sharedUUID)
			require.NoError(t, err)
			return len(profiles)
		}

		require.NoError(t, ds.DeleteHost(ctx, stale.ID))
		assert.Equal(t, 1, profileRows(t))
		assert.Nil(t, loadDevice(t, deviceID).DeletedHostTeamID)
		assert.Equal(t, owner.ID, ownerOf(t, sharedUUID))

		// Nor does deleting it along with a host of another platform.
		stale = newHost(sharedUUID)
		mac := test.NewHost(t, ds, "uuid-owner-mac-"+uuid.NewString(), "10.0.0.2", "mac-"+uuid.NewString(), sharedUUID, time.Now(),
			test.WithPlatform("darwin"))
		require.NoError(t, ds.DeleteHosts(ctx, []uint{stale.ID, mac.ID}))
		assert.Equal(t, 1, profileRows(t), "the owner's Windows profiles stay")
		assert.Nil(t, loadDevice(t, deviceID).DeletedHostTeamID)
		assert.Equal(t, owner.ID, ownerOf(t, sharedUUID))

		next := newHost(sharedUUID)
		later := newHost(sharedUUID, test.WithTeamID(newTeam(t).ID))
		require.NoError(t, ds.DeleteHost(ctx, owner.ID))
		assert.Zero(t, profileRows(t))
		assert.Equal(t, new(uint(0)), loadDevice(t, deviceID).DeletedHostTeamID)
		assert.Zero(t, ownerOf(t, sharedUUID))

		// A host deleted after the owner keeps the fleet the owner's deletion recorded, and restarts the retention window.
		execSQL(t, `UPDATE mdm_windows_enrollments SET updated_at = NOW() - INTERVAL 1 DAY WHERE mdm_device_id = ?`, deviceID)
		require.NoError(t, ds.DeleteHost(ctx, later.ID))
		assert.Equal(t, new(uint(0)), loadDevice(t, deviceID).DeletedHostTeamID)
		assert.WithinDuration(t, time.Now(), loadDevice(t, deviceID).UpdatedAt, time.Hour)

		// Deleting the owner is how an admin hands the device to the host that remains.
		updated, err := ds.UpdateMDMWindowsEnrollmentsHostUUID(ctx, next.ID, next.UUID, deviceID)
		require.NoError(t, err)
		assert.True(t, updated)
		assert.Equal(t, next.ID, ownerOf(t, sharedUUID))

		// Deleted together, the owner's fleet wins over a lower-id host that would otherwise be picked for its osquery identifier.
		ownerTeam := newTeam(t)
		batchUUID := uuid.NewString()
		identifierMatch := newHost(batchUUID)
		execSQL(t, `UPDATE hosts SET osquery_host_id = uuid WHERE id = ?`, identifierMatch.ID)
		batchOwner := newHost(batchUUID, test.WithTeamID(ownerTeam.ID))
		batchDeviceID := windowsEnroll(t, ds, batchOwner)
		require.Equal(t, batchOwner.ID, ownerOf(t, batchUUID))
		require.NoError(t, ds.DeleteHosts(ctx, []uint{identifierMatch.ID, batchOwner.ID}))
		assert.Equal(t, new(ownerTeam.ID), loadDevice(t, batchDeviceID).DeletedHostTeamID)

		// Incoming-host cleanup leaves the device alone when another host owns its UUID.
		incomingUUID := uuid.NewString()
		incomingOwner := newHost(incomingUUID)
		incomingDeviceID := windowsEnroll(t, ds, incomingOwner)
		incoming := newHost(incomingUUID)
		execSQL(t, `UPDATE hosts SET hostname = '', osquery_version = '', hardware_serial = '', created_at = NOW() - INTERVAL 1 HOUR
			WHERE id = ?`, incoming.ID)
		removed, err := ds.CleanupIncomingHosts(ctx, time.Now())
		require.NoError(t, err)
		require.Contains(t, removed, incoming.ID)
		assert.Nil(t, loadDevice(t, incomingDeviceID).DeletedHostTeamID)
		assert.Equal(t, incomingOwner.ID, ownerOf(t, incomingUUID))

		// An owner whose UUID changed no longer owns the old one, so deleting a host with the old UUID records its fleet.
		execSQL(t, `UPDATE hosts SET uuid = ? WHERE id = ?`, uuid.NewString(), incomingOwner.ID)
		formerTeam := newTeam(t)
		former := newHost(incomingUUID, test.WithTeamID(formerTeam.ID))
		require.NoError(t, ds.DeleteHost(ctx, former.ID))
		assert.Equal(t, new(formerTeam.ID), loadDevice(t, incomingDeviceID).DeletedHostTeamID)

		// Nor does it keep incoming-host cleanup from recording the fleet.
		execSQL(t, `UPDATE mdm_windows_enrollments SET deleted_host_team_id = NULL WHERE mdm_device_id = ?`, incomingDeviceID)
		incoming = newHost(incomingUUID, test.WithTeamID(formerTeam.ID))
		execSQL(t, `UPDATE hosts SET hostname = '', osquery_version = '', hardware_serial = '', created_at = NOW() - INTERVAL 1 HOUR
			WHERE id = ?`, incoming.ID)
		removed, err = ds.CleanupIncomingHosts(ctx, time.Now())
		require.NoError(t, err)
		require.Contains(t, removed, incoming.ID)
		assert.Equal(t, new(formerTeam.ID), loadDevice(t, incomingDeviceID).DeletedHostTeamID)
	})
}

// An unlinked enrollment has an empty host_uuid, so a host reporting an empty UUID must never be routed to it, for writes or reads.
func testWindowsMDMEmptyUUIDNeverMatchesUnlinkedEnrollment(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// UUID columns ignore trailing spaces, so MySQL matches a whitespace-only UUID to the unlinked enrollment too.
	blankHostUUIDs := []string{"", "   "}
	hosts := make([]*fleet.Host, 0, len(blankHostUUIDs))
	for _, hostUUID := range blankHostUUIDs {
		name := "blank-uuid-" + uuid.NewString()
		h := test.NewHost(t, ds, name, "10.0.0.1", name, hostUUID, time.Now(), test.WithPlatform("windows"))
		require.NoError(t, ds.SetOrUpdateMDMData(ctx, h.ID, false, true, "https://example.com", false, fleet.WellKnownMDMFleet, "",
			fleet.PersonalEnrollmentTypeNone))
		hosts = append(hosts, h)
	}
	unlinkedDevice := insertWindowsEnrollment(t, ds, uuid.NewString(), "")

	// The owner table never records an empty UUID; add one anyway so the checks below don't rely on that alone.
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		if _, err := q.ExecContext(ctx, `UPDATE mdm_windows_enrollments SET device_state = ? WHERE id = ?`,
			microsoft_mdm.MDMDeviceStateEnrolled, unlinkedDevice.ID); err != nil {
			return err
		}
		_, err := q.ExecContext(ctx, `INSERT INTO host_mdm_uuid_owners (host_uuid, mdm_platform, host_id, claimed_by)
			VALUES ('', 'windows', ?, 'windows_link')`, hosts[0].ID)
		return err
	})

	t.Run("MDM checks and enrollment lookup", func(t *testing.T) {
		connectedByUUID, err := ds.AreHostsConnectedToFleetMDM(ctx, hosts)
		require.NoError(t, err)
		for _, h := range hosts {
			connected, err := ds.IsHostConnectedToFleetMDM(ctx, h)
			require.NoError(t, err)
			assert.False(t, connected, "host UUID %q", h.UUID)
			assert.False(t, connectedByUUID[h.UUID], "host UUID %q", h.UUID)

			ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				return claimWindowsMDMUUIDOwnerDB(ctx, q, h.UUID, h.ID, "", windowsMDMOwnerClaimedByLink)
			})
			ownerID, err := ds.GetWindowsMDMUUIDOwner(ctx, h.UUID)
			require.NoError(t, err)
			assert.Zero(t, ownerID, "host UUID %q", h.UUID)

			_, err = ds.MDMWindowsGetEnrolledDeviceWithHostUUID(ctx, h.UUID)
			assert.True(t, fleet.IsNotFound(err), "host UUID %q: %v", h.UUID, err)
			// The query doesn't rely on the check before it.
			_, err = mdmWindowsGetEnrolledDeviceWithHostUUIDDB(ctx, ds.writer(ctx), h.UUID)
			assert.True(t, fleet.IsNotFound(err), "host UUID %q: %v", h.UUID, err)
		}

		// MySQL doesn't see a tab as empty, but it is no more a UUID than a space.
		insertWindowsEnrollment(t, ds, uuid.NewString(), "\t")
		_, err = ds.MDMWindowsGetEnrolledDeviceWithHostUUID(ctx, "\t")
		assert.True(t, fleet.IsNotFound(err), "%v", err)
	})

	t.Run("commands", func(t *testing.T) {
		newCmd := func(locURI string) *fleet.MDMWindowsCommand {
			return &fleet.MDMWindowsCommand{CommandUUID: uuid.NewString(), RawCommand: []byte("<Exec></Exec>"), TargetLocURI: locURI}
		}
		require.NoError(t, ds.MDMWindowsInsertCommandForHosts(ctx, blankHostUUIDs, newCmd("./test/uri")))
		require.NoError(t, ds.MDMWindowsInsertCommandForHostUUIDs(ctx, blankHostUUIDs, newCmd("./test/uri")))
		pending, err := ds.MDMWindowsGetPendingCommands(ctx, unlinkedDevice.ID)
		require.NoError(t, err)
		require.Empty(t, pending)

		// Queued for the enrollment, as a management session does before the enrollment is linked.
		wipeCmd := newCmd(fleet.WindowsRemoteWipeLocURI(fleet.WindowsRemoteWipeProtected))
		require.NoError(t, insertWindowsMDMCommandForEnrollments(t, ds, wipeCmd, unlinkedDevice))
		pendingWipes, err := windowsHostsWithPendingRemoteWipeDB(ctx, ds.reader(ctx), blankHostUUIDs)
		require.NoError(t, err)
		assert.Empty(t, pendingWipes)
		for _, h := range hosts {
			cmds, _, meta, err := ds.ListMDMCommands(ctx, fleet.TeamFilter{User: test.UserAdmin}, &fleet.MDMCommandListOptions{
				PerPage:         100,
				IncludeMetadata: true,
				Filters:         fleet.MDMCommandFilters{HostIdentifier: h.Hostname},
			})
			require.NoError(t, err)
			assert.Empty(t, cmds, "host UUID %q", h.UUID)
			assert.Equal(t, &fleet.PaginationMetadata{}, meta, "host UUID %q", h.UUID)
		}
	})
}
