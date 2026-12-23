package tables

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUp_20261223201218(t *testing.T) {
	db := applyUpToPrev(t)

	insertEnrollment := func(hardwareID, hostUUID string) {
		execNoErr(t, db, `INSERT INTO mdm_windows_enrollments (mdm_device_id, mdm_hardware_id, device_state, device_type, device_name,
			enroll_type, enroll_user_id, enroll_proto_version, enroll_client_version, host_uuid)
			VALUES (?, ?, 'MDMDeviceEnrolledEnrolled', 'CIMClient_Windows', 'DESKTOP', 'ProgrammaticEnrollment', '', '5.0', '10.0', ?)`,
			"device-"+hardwareID, hardwareID, hostUUID)
	}
	ownerUUIDs := map[string]string{
		"one-hardware":    "uuid-one",
		"two-hardware":    "uuid-two",
		"no-enrollment":   "uuid-none",
		"apple-same-uuid": "uuid-one",
	}
	hostID := 0
	for name, hostUUID := range ownerUUIDs {
		hostID++
		platform := "windows"
		if name == "apple-same-uuid" {
			platform = "apple"
		}
		execNoErr(t, db, `INSERT INTO host_mdm_uuid_owners (host_uuid, mdm_platform, host_id, claimed_by) VALUES (?, ?, ?, 'migration')`,
			hostUUID, platform, hostID)
	}
	insertEnrollment("hw-one", "uuid-one")
	insertEnrollment("hw-two-a", "uuid-two")
	insertEnrollment("hw-two-b", "uuid-two")
	insertEnrollment("hw-unlinked", "")

	applyNext(t, db)

	var rows []struct {
		HostUUID   string `db:"host_uuid"`
		Platform   string `db:"mdm_platform"`
		HardwareID string `db:"mdm_hardware_id"`
	}
	require.NoError(t, db.Select(&rows, `SELECT host_uuid, mdm_platform, mdm_hardware_id FROM host_mdm_uuid_owners`))
	got := make(map[string]string, len(rows))
	for _, r := range rows {
		got[r.Platform+" "+r.HostUUID] = r.HardwareID
	}
	assert.Equal(t, map[string]string{
		"windows uuid-one":  "hw-one",
		"windows uuid-two":  "", // which hardware is the host's device is unknown
		"windows uuid-none": "",
		"apple uuid-one":    "",
	}, got)
}
