package tables

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUp_20261223185610(t *testing.T) {
	db := applyUpToPrev(t)

	execNoErr(t, db, `INSERT INTO mdm_windows_enrollments (mdm_device_id, mdm_hardware_id, device_state, device_type, device_name,
		enroll_type, enroll_user_id, enroll_proto_version, enroll_client_version, host_uuid)
		VALUES ('device', 'hardware', 'MDMDeviceEnrolledEnrolled', 'CIMClient_Windows', 'DESKTOP', 'ProgrammaticEnrollment', '', '5.0',
		'10.0', 'host-uuid')`)

	applyNext(t, db)

	var replacedHostUUID string
	require.NoError(t, db.Get(&replacedHostUUID, `SELECT replaced_host_uuid FROM mdm_windows_enrollments WHERE mdm_device_id = 'device'`))
	require.Empty(t, replacedHostUUID)
}
