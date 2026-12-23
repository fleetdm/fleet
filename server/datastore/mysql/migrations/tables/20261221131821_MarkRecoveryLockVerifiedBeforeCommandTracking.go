package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Mark Recovery Lock passwords verified before command tracking", Up_20261221131821)
}

// recoveryLockVerifiedBeforeCommandTracking stands in for the verify command of passwords verified before
// 20260902091843 added verify_command_uuid; that command is no longer known. Without it, a rotation hides
// the password the device still holds, and a failed rotation hides it for good. It never matches a real
// command UUID, so the command cleanup's reference guard ignores it.
const recoveryLockVerifiedBeforeCommandTracking = "verified-before-command-tracking"

// Up_20261221131821 marks those passwords as verified on the current enrollment. Since 20260902091843 a
// password only becomes verified through a verify that records its command, so a verified row without one
// was verified before then.
func Up_20261221131821(tx *sql.Tx) error {
	if _, err := tx.Exec(`
		UPDATE host_recovery_key_passwords
		SET verify_command_uuid = ?, updated_at = updated_at
		WHERE deleted = 0
		  AND operation_type = 'install'
		  AND status = 'verified'
		  AND encrypted_password IS NOT NULL
		  AND verify_command_uuid IS NULL`,
		recoveryLockVerifiedBeforeCommandTracking); err != nil {
		return fmt.Errorf("mark recovery lock passwords verified before command tracking: %w", err)
	}
	return nil
}
