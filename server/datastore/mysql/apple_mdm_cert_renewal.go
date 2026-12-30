package mysql

// Renewal of Apple MDM enrollment certificates in the datastore.
//
// Belongs here: excluding certificates from renewal, resetting or deactivating pending renewals,
// and telling whether a command is a renewal.
//
// Does not belong here: finding the certificates that are due for renewal, and managed certificates
// delivered by profiles (both in mdm.go), and SCEP challenges (apple_mdm_challenges.go).

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"

	"github.com/jmoiron/sqlx"
)

func (ds *Datastore) DeactivateMDMAppleHostSCEPRenewCommands(ctx context.Context, hostUUID string) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var cmdUUIDs []string

		selectStmt := `SELECT renew_command_uuid FROM nano_cert_auth_associations WHERE id = ? AND renew_command_uuid IS NOT NULL`
		if err := sqlx.SelectContext(ctx, tx, &cmdUUIDs, selectStmt, hostUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "get mdm apple host scep renew commands info")
		}
		if len(cmdUUIDs) == 0 {
			ds.logger.InfoContext(ctx, "no active scep renew commands to deactivate for host", "host_uuid", hostUUID)
			return nil
		}

		ds.logger.InfoContext(ctx, "deactivating scep renew commands for host", "host_uuid", hostUUID, "command_uuids", fmt.Sprintf("%v", cmdUUIDs))

		clearStmt := `UPDATE nano_cert_auth_associations SET renew_command_uuid = NULL WHERE id = ?`
		if _, err := tx.ExecContext(ctx, clearStmt, hostUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "deactivate mdm apple host scep renew commands: clear renew_command_uuid")
		}

		deactivateStmt, args, err := sqlx.In(`UPDATE nano_enrollment_queue SET active = 0 WHERE id = ? AND command_uuid IN(?)`, hostUUID, cmdUUIDs)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "deactivate mdm apple host scep renew commands: build query")
		}
		if _, err := tx.ExecContext(ctx, deactivateStmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "deactivate mdm apple host scep renew commands: deactivate in enrollment queue")
		}

		return nil
	})
}

func (ds *Datastore) IsAppleEnrollmentRenewalCommand(ctx context.Context, commandUUID, hostUUID string) (bool, error) {
	const stmt = `SELECT EXISTS(SELECT 1 FROM nano_cert_auth_associations WHERE renew_command_uuid = ? AND id = ? ORDER BY created_at DESC LIMIT 1)`

	var exists bool
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &exists, stmt, commandUUID, hostUUID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, ctxerr.Wrap(ctx, err, "check if command is apple enrollment renewal")
	}

	return exists, nil
}

func (ds *Datastore) ExcludeHostCertAssociationsFromRenewal(ctx context.Context, assocs []fleet.SCEPIdentityAssociation) error {
	if len(assocs) == 0 {
		return nil
	}

	args := make([]any, 0, len(assocs)*2)
	for _, assoc := range assocs {
		args = append(args, assoc.HostUUID, assoc.SHA256)
	}

	stmt := fmt.Sprintf(`
		UPDATE nano_cert_auth_associations
		SET renewal_excluded_at = NOW()
		WHERE (id, sha256) IN (%s)`, strings.TrimSuffix(strings.Repeat("(?,?),", len(assocs)), ","))

	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "excluding host cert associations from renewal")
	}
	return nil
}

func (ds *Datastore) ClearCertRenewalExclusions(ctx context.Context) error {
	const stmt = `
		UPDATE nano_cert_auth_associations
		SET renewal_excluded_at = NULL
		WHERE renewal_excluded_at IS NOT NULL`

	if _, err := ds.writer(ctx).ExecContext(ctx, stmt); err != nil {
		return ctxerr.Wrap(ctx, err, "clearing cert renewal exclusions")
	}
	return nil
}

func (ds *Datastore) ResetPendingCertRenewals(ctx context.Context) error {
	const batchSize = 1000
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		for {
			var cmdUUIDs []string
			if err := sqlx.SelectContext(ctx, tx, &cmdUUIDs, `SELECT renew_command_uuid FROM nano_cert_auth_associations
        		WHERE renew_command_uuid IS NOT NULL LIMIT ?`, batchSize); err != nil {
				return ctxerr.Wrap(ctx, err, "selecting pending cert renewals")
			}

			if len(cmdUUIDs) == 0 {
				return nil
			}

			// deactivate batched renewal commands in the queue
			stmt, args, err := sqlx.In(`UPDATE nano_enrollment_queue q
				SET q.active = 0 WHERE command_uuid IN (?)`, cmdUUIDs)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "building query for deactivating active cert renewal commands in nano_enrollment_queue")
			}
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "deactivating active cert renewal commands in nano_enrollment_queue")
			}

			stmt, args, err = sqlx.In(`UPDATE nano_cert_auth_associations
				SET renew_command_uuid = NULL
				WHERE renew_command_uuid IN (?)`, cmdUUIDs)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "building query for resetting pending cert renewals")
			}

			// reset all pending cert renewals
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "resetting pending cert renewals")
			}
		}
	})
}
