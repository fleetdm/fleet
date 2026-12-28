package tables

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUp_20261201230752(t *testing.T) {
	db := applyUpToPrev(t)

	type mdm struct {
		enrolled bool
		id       int64 // 0 means no host_mdm row
	}
	fleetMDMID := execNoErrLastID(t, db,
		`INSERT INTO mobile_device_management_solutions (name, server_url) VALUES ('Fleet', 'https://fleet.example.com')`)
	intuneMDMID := execNoErrLastID(t, db,
		`INSERT INTO mobile_device_management_solutions (name, server_url) VALUES ('Intune', 'https://intune.example.com')`)
	fleetOn, fleetOff, intuneOn, noMDM := mdm{true, fleetMDMID}, mdm{false, fleetMDMID}, mdm{true, intuneMDMID}, mdm{}

	var hostCount int
	newHost := func(uuid, platform string, osqueryIDIsUUID bool, hostMDM mdm) uint {
		hostCount++
		osqueryID := fmt.Sprintf("osquery-%d", hostCount)
		if osqueryIDIsUUID {
			osqueryID = uuid
		}
		id := execNoErrLastID(t, db, `INSERT INTO hosts (osquery_host_id, node_key, hostname, uuid, platform) VALUES (?, ?, ?, ?, ?)`,
			osqueryID, fmt.Sprintf("node-key-%d", hostCount), fmt.Sprintf("host-%d", hostCount), uuid, platform)
		if hostMDM.id != 0 {
			execNoErr(t, db, `INSERT INTO host_mdm (host_id, enrolled, server_url, installed_from_dep, mdm_id, is_server) VALUES (?, ?, '', 0, ?, 0)`,
				id, hostMDM.enrolled, hostMDM.id)
		}
		return uint(id) //nolint:gosec // dismiss G115
	}
	enroll := func(hostUUID string) {
		execNoErr(t, db, `INSERT INTO mdm_windows_enrollments (mdm_device_id, mdm_hardware_id, device_state, device_type, device_name,
			enroll_type, enroll_user_id, enroll_proto_version, enroll_client_version, host_uuid)
			VALUES (?, ?, 'MDMDeviceEnrolledEnrolled', 'CIMClient_Windows', 'DESKTOP', 'ProgrammaticEnrollment', '', '5.0', '10.0', ?)`,
			"device-"+hostUUID, "hardware-"+hostUUID, hostUUID)
	}

	// Each pair's first host outranks the second by one criterion: MDM enrolled, then Fleet, then the UUID as osquery identifier.
	enrolledOld, enrolledNew := newHost("enrolled", "windows", false, fleetOn), newHost("enrolled", "windows", true, fleetOff)
	enroll("enrolled")
	fleetOld, fleetNew := newHost("fleet", "windows", false, fleetOn), newHost("fleet", "windows", true, intuneOn)
	enroll("fleet")
	identifierOld, identifierNew := newHost("identifier", "windows", true, fleetOn), newHost("identifier", "windows", false, fleetOn)
	enroll("identifier")

	caseOld, caseNew := newHost("case-uuid", "windows", false, fleetOn), newHost("CASE-UUID", "windows", false, fleetOn)
	enroll("Case-Uuid")

	// A macOS host sharing a Windows device's UUID is never its Windows owner.
	newHost("bootcamp", "darwin", true, fleetOn)
	bootcampWindows := newHost("bootcamp", "windows", false, fleetOff)
	enroll("bootcamp")

	// Hosts without host_mdm rows tie on every criterion, so the newest wins. Their IDs overflow GROUP_CONCAT's default 1024 bytes.
	sharedBIOSOthers := make([]uint, 0, 299)
	for range 299 {
		sharedBIOSOthers = append(sharedBIOSOthers, newHost("shared-bios", "windows", false, noMDM))
	}
	sharedBIOS := newHost("shared-bios", "windows", false, noMDM)
	enroll("shared-bios")

	newHost("mac-only", "darwin", true, fleetOn)
	enroll("mac-only")
	newHost("unlinked", "windows", true, fleetOn)
	enroll("")

	applyNext(t, db)

	var owners []struct {
		HostID   uint   `db:"host_id"`
		HostUUID string `db:"host_uuid"`
	}
	require.NoError(t, db.Select(&owners,
		`SELECT host_id, host_uuid FROM host_mdm_uuid_owners WHERE mdm_platform = 'windows' AND claimed_by = 'migration'`))
	got := make(map[uint]string, len(owners))
	for _, o := range owners {
		got[o.HostID] = o.HostUUID
	}
	require.Equal(t, map[uint]string{
		enrolledOld:     "enrolled",
		fleetOld:        "fleet",
		identifierOld:   "identifier",
		caseNew:         "CASE-UUID",
		bootcampWindows: "bootcamp",
		sharedBIOS:      "shared-bios",
	}, got)

	tx, err := db.Begin()
	require.NoError(t, err)
	shared, err := listWindowsHostsSharingOwnedUUID20261125230914(tx, "FORCE INDEX (idx_hosts_uuid)")
	require.NoError(t, tx.Rollback())
	require.NoError(t, err)
	require.Equal(t, []windowsSharedUUID20261125230914{
		{hostUUID: "CASE-UUID", ownerID: caseNew, otherIDs: []uint{caseOld}},
		{hostUUID: "enrolled", ownerID: enrolledOld, otherIDs: []uint{enrolledNew}},
		{hostUUID: "fleet", ownerID: fleetOld, otherIDs: []uint{fleetNew}},
		{hostUUID: "identifier", ownerID: identifierOld, otherIDs: []uint{identifierNew}},
		{hostUUID: "shared-bios", ownerID: sharedBIOS, otherIDs: sharedBIOSOthers},
	}, shared)

	// The primary key compares UUIDs case-insensitively, like hosts.uuid.
	_, err = db.Exec(
		`INSERT INTO host_mdm_uuid_owners (host_uuid, mdm_platform, host_id, claimed_by) VALUES ('case-uuid', 'windows', ?, 'migration')`, caseOld)
	require.ErrorContains(t, err, "Duplicate entry")
}

func TestUp_20261201230752_WithoutHostsUUIDIndex(t *testing.T) {
	db := applyUpToPrev(t)
	execNoErr(t, db, `ALTER TABLE hosts DROP INDEX idx_hosts_uuid`)

	hostIDs := make([]uint, 0, 2)
	for i := range 2 {
		id := execNoErrLastID(t, db, `INSERT INTO hosts (osquery_host_id, node_key, hostname, uuid, platform) VALUES (?, ?, ?, 'uuid', 'windows')`,
			fmt.Sprintf("osquery-%d", i), fmt.Sprintf("node-key-%d", i), fmt.Sprintf("host-%d", i))
		hostIDs = append(hostIDs, uint(id)) //nolint:gosec // dismiss G115
	}
	execNoErr(t, db, `INSERT INTO mdm_windows_enrollments (mdm_device_id, mdm_hardware_id, device_state, device_type, device_name,
		enroll_type, enroll_user_id, enroll_proto_version, enroll_client_version, host_uuid)
		VALUES ('device', 'hardware', 'MDMDeviceEnrolledEnrolled', 'CIMClient_Windows', 'DESKTOP', 'ProgrammaticEnrollment', '', '5.0', '10.0',
		'uuid')`)

	applyNext(t, db)

	var ownerID uint
	require.NoError(t, db.Get(&ownerID, `SELECT host_id FROM host_mdm_uuid_owners WHERE host_uuid = 'uuid' AND mdm_platform = 'windows'`))
	require.Equal(t, hostIDs[1], ownerID)
}
