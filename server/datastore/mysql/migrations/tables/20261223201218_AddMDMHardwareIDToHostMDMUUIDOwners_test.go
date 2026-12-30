package tables

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestUp_20261223201218(t *testing.T) {
	db := applyUpToPrev(t)

	for hardwareID, hostUUID := range map[string]string{"hw-one": "uuid-one", "hw-two-a": "uuid-two", "hw-two-b": "uuid-two"} {
		execNoErr(t, db, `INSERT INTO mdm_windows_enrollments (mdm_device_id, mdm_hardware_id, device_state, device_type, device_name,
			enroll_type, enroll_user_id, enroll_proto_version, enroll_client_version, host_uuid)
			VALUES (?, ?, 'MDMDeviceEnrolledEnrolled', 'CIMClient_Windows', 'DESKTOP', 'ProgrammaticEnrollment', '', '5.0', '10.0', ?)`,
			"device-"+hardwareID, hardwareID, hostUUID)
	}
	execNoErr(t, db, `INSERT INTO host_mdm_uuid_owners (host_uuid, mdm_platform, host_id, claimed_by) VALUES
		('uuid-one', 'windows', 1, 'migration'), ('uuid-two', 'windows', 2, 'migration'), ('uuid-none', 'windows', 3, 'migration'),
		('uuid-one', 'apple', 4, 'migration')`)

	applyNext(t, db)

	var owners []string
	require.NoError(t, db.Select(&owners, `SELECT CONCAT(mdm_platform, ' ', host_uuid, ': ', mdm_hardware_id) FROM host_mdm_uuid_owners
		ORDER BY mdm_platform, host_uuid`))
	// Enrollments from two hardware IDs leave which is the host's device unknown.
	assert.Equal(t, []string{"apple uuid-one: ", "windows uuid-none: ", "windows uuid-one: hw-one", "windows uuid-two: "}, owners)
}
