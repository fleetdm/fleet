package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"
	platform_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/jmoiron/sqlx"
)

// ListAndroidHostUUIDsWithDeliverableCertificateTemplates returns a batch of host UUIDs that have certificate templates to deliver
func (ds *Datastore) ListAndroidHostUUIDsWithDeliverableCertificateTemplates(ctx context.Context, offset int, limit int) ([]string, error) {
	stmt := fmt.Sprintf(`
		SELECT DISTINCT
			hosts.uuid
		FROM certificate_templates
		INNER JOIN hosts ON (hosts.team_id = certificate_templates.team_id OR (hosts.team_id IS NULL AND certificate_templates.team_id = 0))
		INNER JOIN host_mdm ON host_mdm.host_id = hosts.id
		LEFT JOIN host_certificate_templates
			ON host_certificate_templates.host_uuid = hosts.uuid
			AND host_certificate_templates.certificate_template_id = certificate_templates.id
		WHERE
			hosts.platform = '%s' AND
			host_mdm.enrolled = 1 AND
			host_certificate_templates.id IS NULL
		ORDER BY hosts.uuid
		LIMIT ? OFFSET ?
	`, fleet.AndroidPlatform)

	var hostUUIDs []string
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &hostUUIDs, stmt, limit, offset); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list android host uuids with certificate templates")
	}

	return hostUUIDs, nil
}

// ListCertificateTemplatesForHosts returns ALL certificate templates for the given host UUIDs.
// This includes:
// 1. Templates matching the host's current team (for install operations)
// 2. Templates marked for removal (which may be from a previous team after team transfer)
func (ds *Datastore) ListCertificateTemplatesForHosts(ctx context.Context, hostUUIDs []string) ([]fleet.CertificateTemplateForHost, error) {
	if len(hostUUIDs) == 0 {
		return nil, nil
	}

	// Query 1: Templates matching host's current team
	// Query 2: UNION with removal entries from host_certificate_templates
	//          (these may reference templates from a different team after team transfer)
	// UNION removes duplicates if a template appears in both result sets
	query, args, err := sqlx.In(fmt.Sprintf(`
		SELECT
			hosts.uuid AS host_uuid,
			certificate_templates.id AS certificate_template_id,
			host_certificate_templates.status AS status,
			host_certificate_templates.operation_type AS operation_type,
			COALESCE(BIN_TO_UUID(host_certificate_templates.uuid, true), '') AS uuid,
			certificate_authorities.type AS ca_type,
			certificate_authorities.name AS ca_name
		FROM certificate_templates
		INNER JOIN hosts ON (hosts.team_id = certificate_templates.team_id OR (hosts.team_id IS NULL AND certificate_templates.team_id = 0))
		INNER JOIN certificate_authorities ON certificate_authorities.id = certificate_templates.certificate_authority_id
		LEFT JOIN host_certificate_templates
			ON host_certificate_templates.host_uuid = hosts.uuid
			AND host_certificate_templates.certificate_template_id = certificate_templates.id
		WHERE
			hosts.uuid IN (?)

		UNION

		SELECT
			hct.host_uuid AS host_uuid,
			hct.certificate_template_id AS certificate_template_id,
			hct.status AS status,
			hct.operation_type AS operation_type,
			COALESCE(BIN_TO_UUID(hct.uuid, true), '') AS uuid,
			ca.type AS ca_type,
			ca.name AS ca_name
		FROM host_certificate_templates hct
		INNER JOIN certificate_templates ct ON ct.id = hct.certificate_template_id
		INNER JOIN certificate_authorities ca ON ca.id = ct.certificate_authority_id
		WHERE
			hct.host_uuid IN (?)
			AND hct.operation_type = '%s'

		ORDER BY host_uuid, certificate_template_id
	`, fleet.MDMOperationTypeRemove), hostUUIDs, hostUUIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build query for certificate templates")
	}

	var results []fleet.CertificateTemplateForHost
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &results, query, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list certificate templates for android hosts")
	}

	return results, nil
}

// GetCertificateTemplateForHost returns a certificate template for a specific host and certificate template ID
func (ds *Datastore) GetCertificateTemplateForHost(ctx context.Context, hostUUID string, certificateTemplateID uint) (*fleet.CertificateTemplateForHost, error) {
	const stmt = `
		SELECT
			hosts.uuid AS host_uuid,
			certificate_templates.id AS certificate_template_id,
			host_certificate_templates.status AS status,
			host_certificate_templates.operation_type AS operation_type,
			COALESCE(BIN_TO_UUID(host_certificate_templates.uuid, true), '') AS uuid,
			certificate_authorities.type AS ca_type,
			certificate_authorities.name AS ca_name
		FROM certificate_templates
		INNER JOIN hosts ON (hosts.team_id = certificate_templates.team_id OR (hosts.team_id IS NULL AND certificate_templates.team_id = 0))
		INNER JOIN certificate_authorities ON certificate_authorities.id = certificate_templates.certificate_authority_id
		LEFT JOIN host_certificate_templates
			ON host_certificate_templates.host_uuid = hosts.uuid
			AND host_certificate_templates.certificate_template_id = certificate_templates.id
		WHERE
			hosts.uuid = ? AND certificate_templates.id = ?
	`

	var result fleet.CertificateTemplateForHost
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &result, stmt, hostUUID, certificateTemplateID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("CertificateTemplateForHost"))
		}
		return nil, ctxerr.Wrap(ctx, err, "get certificate template for host")
	}

	return &result, nil
}

// GetHostCertificateTemplateRecord returns the host_certificate_templates record directly without
// requiring the parent certificate_template to exist. Used for status updates on orphaned records.
func (ds *Datastore) GetHostCertificateTemplateRecord(ctx context.Context, hostUUID string, certificateTemplateID uint) (*fleet.HostCertificateTemplate, error) {
	const stmt = `
		SELECT
			id,
			name,
			host_uuid,
			certificate_template_id,
			status,
			operation_type,
			detail,
			COALESCE(BIN_TO_UUID(uuid, true), '') AS uuid,
			created_at,
			updated_at,
			not_valid_before,
			not_valid_after,
			serial,
			retry_count
		FROM host_certificate_templates
		WHERE host_uuid = ? AND certificate_template_id = ?
	`

	var result fleet.HostCertificateTemplate
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &result, stmt, hostUUID, certificateTemplateID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("HostCertificateTemplate"))
		}
		return nil, ctxerr.Wrap(ctx, err, "get host certificate template record")
	}

	return &result, nil
}

// GetCertificateTemplateStatusesByNameForHosts returns cert template statuses keyed by
// host UUID and template name for all given hosts in a single query. Only install records
// are considered; pending-remove rows are excluded so that the name-to-status mapping is
// deterministic when both exist for the same template name.
func (ds *Datastore) GetCertificateTemplateStatusesByNameForHosts(ctx context.Context, hostUUIDs []string) (map[string]map[string]fleet.CertificateTemplateStatus, error) {
	if len(hostUUIDs) == 0 {
		return nil, nil
	}

	result := make(map[string]map[string]fleet.CertificateTemplateStatus, len(hostUUIDs))
	if err := platform_mysql.BatchProcessSimple(hostUUIDs, 5000, func(batch []string) error {
		stmt, args, err := sqlx.In(`
			SELECT hct.host_uuid, ct.name, hct.status
			FROM host_certificate_templates hct
			JOIN certificate_templates ct ON ct.id = hct.certificate_template_id
			WHERE hct.host_uuid IN (?) AND hct.operation_type = ?
		`, batch, fleet.MDMOperationTypeInstall)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build IN query for cert template statuses")
		}

		var rows []struct {
			HostUUID string `db:"host_uuid"`
			Name     string `db:"name"`
			Status   string `db:"status"`
		}
		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &rows, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "get certificate template statuses by name for hosts")
		}

		for _, r := range rows {
			if result[r.HostUUID] == nil {
				result[r.HostUUID] = make(map[string]fleet.CertificateTemplateStatus)
			}
			result[r.HostUUID][r.Name] = fleet.CertificateTemplateStatus(r.Status)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return result, nil
}

// RetryHostCertificateTemplate resets a failed certificate to pending for automatic retry,
// increments retry_count, preserves the error detail, and clears challenge/cert fields.
func (ds *Datastore) RetryHostCertificateTemplate(ctx context.Context, hostUUID string, certificateTemplateID uint, detail string) error {
	return ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		// Delete associated challenges
		_, err := tx.ExecContext(ctx, `DELETE FROM challenges WHERE host_uuid = ? AND profile_uuid = ?`,
			hostUUID, certificateTemplateChallengeProfileUUID(certificateTemplateID))
		if err != nil {
			return ctxerr.Wrap(ctx, err, "delete challenges for certificate retry")
		}

		// Reset to pending, increment retry_count, preserve error detail, clear cert fields
		_, err = tx.ExecContext(ctx, fmt.Sprintf(`
			UPDATE host_certificate_templates
			SET status = '%s',
				retry_count = retry_count + 1,
				detail = ?,
				fleet_challenge_encrypted = NULL,
				uuid = UUID_TO_BIN(UUID(), true),
				not_valid_before = NULL,
				not_valid_after = NULL,
				serial = NULL
			WHERE host_uuid = ? AND certificate_template_id = ?
		`, fleet.CertificateTemplatePending), detail, hostUUID, certificateTemplateID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "retry certificate install")
		}
		return nil
	})
}

// BulkInsertHostCertificateTemplates inserts multiple host_certificate_templates records
func (ds *Datastore) BulkInsertHostCertificateTemplates(ctx context.Context, hostCertTemplates []fleet.HostCertificateTemplate) error {
	if len(hostCertTemplates) == 0 {
		return nil
	}

	const argsCount = 5

	const sqlInsert = `
		INSERT INTO host_certificate_templates (
			host_uuid,
			certificate_template_id,
			status,
			operation_type,
			name,
			uuid
		) VALUES %s
	`

	var placeholders strings.Builder
	args := make([]interface{}, 0, len(hostCertTemplates)*argsCount)

	for _, hct := range hostCertTemplates {
		args = append(args, hct.HostUUID, hct.CertificateTemplateID, hct.Status, hct.OperationType, hct.Name)
		placeholders.WriteString("(?,?,?,?,?,UUID_TO_BIN(UUID(), true)),")
	}

	stmt := fmt.Sprintf(sqlInsert, strings.TrimSuffix(placeholders.String(), ","))

	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "bulk insert host_certificate_templates")
	}

	return nil
}

// DeleteHostCertificateTemplates deletes specific host_certificate_templates records
// identified by (host_uuid, certificate_template_id) pairs.
func (ds *Datastore) DeleteHostCertificateTemplates(ctx context.Context, hostCertTemplates []fleet.HostCertificateTemplate) error {
	if len(hostCertTemplates) == 0 {
		return nil
	}

	// Build placeholders and args for tuple matching
	var placeholders strings.Builder
	args := make([]any, 0, len(hostCertTemplates)*2)

	for i, hct := range hostCertTemplates {
		if i > 0 {
			placeholders.WriteString(",")
		}
		placeholders.WriteString("(?,?)")
		args = append(args, hct.HostUUID, hct.CertificateTemplateID)
	}

	stmt := fmt.Sprintf(
		"DELETE FROM host_certificate_templates WHERE (host_uuid, certificate_template_id) IN (%s)",
		placeholders.String(),
	)

	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "delete host_certificate_templates")
	}

	return nil
}

// DeleteHostCertificateTemplate deletes a single host_certificate_template record
// identified by host_uuid and certificate_template_id.
func (ds *Datastore) DeleteHostCertificateTemplate(ctx context.Context, hostUUID string, certificateTemplateID uint) error {
	const stmt = `DELETE FROM host_certificate_templates WHERE host_uuid = ? AND certificate_template_id = ?`

	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, hostUUID, certificateTemplateID); err != nil {
		return ctxerr.Wrap(ctx, err, "delete host_certificate_template")
	}

	return nil
}

// DeleteAllHostCertificateTemplates deletes all host_certificate_templates records for a host.
// Used during re-enrollment to clear stale cert records (including those from previous teams)
// before creating fresh pending records for the host's current team. Associated one-time
// challenge rows are also removed to avoid leaving orphaned entries in the challenges table.
func (ds *Datastore) DeleteAllHostCertificateTemplates(ctx context.Context, hostUUID string) error {
	return ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		// Delete challenges linked to this host's certificate templates before the host rows go away.
		const deleteChallenges = `
			DELETE c FROM challenges c
			INNER JOIN host_certificate_templates hct
				ON c.host_uuid = hct.host_uuid AND c.profile_uuid = CONCAT(?, hct.certificate_template_id)
			WHERE hct.host_uuid = ?
		`
		if _, err := tx.ExecContext(ctx, deleteChallenges, fleet.MDMAndroidProfileUUIDPrefix, hostUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "delete challenges for host certificate templates")
		}

		const deleteTemplates = `DELETE FROM host_certificate_templates WHERE host_uuid = ?`
		if _, err := tx.ExecContext(ctx, deleteTemplates, hostUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "delete all host_certificate_templates for host")
		}
		return nil
	})
}

func (ds *Datastore) UpsertCertificateStatus(ctx context.Context, update *fleet.CertificateStatusUpdate) error {
	// Validate the status.
	if !update.Status.IsValid() {
		return ctxerr.Wrap(ctx, fmt.Errorf("Invalid status '%s'", string(update.Status)))
	}

	updateStmt := `
		UPDATE host_certificate_templates
		SET 
			status = :status, 
			detail = :detail, 
			operation_type = :operation_type,
			not_valid_before = :not_valid_before, 
			not_valid_after = :not_valid_after, 
			serial = :serial
		WHERE host_uuid = :host_uuid AND certificate_template_id = :certificate_template_id`
	result, err := sqlx.NamedExecContext(ctx, ds.writer(ctx), updateStmt, update)
	if err != nil {
		return err
	}

	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}

	// If no records were updated, then insert a new status.
	if rowsAffected == 0 {
		// We need to check whether the certificate template exists ... we do this way because
		// there are no FK constraints between host_certificate_templates and certificate_templates.
		// Also get the name for insertion.
		var templateInfo struct {
			ID   uint   `db:"id"`
			Name string `db:"name"`
		}
		err := ds.writer(ctx).GetContext(ctx, &templateInfo, `SELECT id, name FROM certificate_templates WHERE id = ?`, update.CertificateTemplateID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ctxerr.Wrap(ctx, notFound("CertificateTemplate").WithMessage(fmt.Sprintf("No certificate template found for template ID '%d'",
					update.CertificateTemplateID)))
			}
			return ctxerr.Wrap(ctx, err, "could not read certificate template for inserting new record")
		}

		insertStmt := `
			INSERT INTO host_certificate_templates (
				host_uuid, 
				certificate_template_id, 
				status, 
				detail, 
				fleet_challenge_encrypted, 
				operation_type, 
				name, 
				uuid, 
				not_valid_before, 
				not_valid_after, 
				serial
			)
			VALUES (
				:host_uuid, 
				:certificate_template_id, 
				:status, 
				:detail, 
				NULL, 
				:operation_type, 
				:name, 
				UUID_TO_BIN(UUID(), true), 
				:not_valid_before, 
				:not_valid_after, 
				:serial
			)`

		insertArgs := struct {
			*fleet.CertificateStatusUpdate
			Name string `db:"name"`
		}{update, templateInfo.Name}

		if _, err := sqlx.NamedExecContext(ctx, ds.writer(ctx), insertStmt, insertArgs); err != nil {
			return ctxerr.Wrap(ctx, err, "could not insert new host certificate template")
		}
	}

	return nil
}

// ListAndroidHostUUIDsWithPendingCertificateTemplates returns hosts that have
// certificate templates in 'pending' status ready for delivery (both install and remove operations).
// Hosts whose device has not yet applied its host-specific policy are excluded: that policy may
// not exist in AMAPI yet, and the setup experience delivers the certificates once it creates it.
// Results are ordered by host UUID and start after afterHostUUID (empty for the first page).
func (ds *Datastore) ListAndroidHostUUIDsWithPendingCertificateTemplates(
	ctx context.Context,
	afterHostUUID string,
	limit int,
) ([]string, error) {
	stmt := fmt.Sprintf(`
		SELECT DISTINCT hct.host_uuid
		FROM host_certificate_templates hct
		JOIN hosts h ON h.uuid = hct.host_uuid
		JOIN android_devices ad ON ad.host_id = h.id AND ad.applied_policy_id = hct.host_uuid
		WHERE hct.status = '%s'
		  AND hct.host_uuid > ?
		  AND (hct.retry_count = 0 OR hct.retry_count > %d OR hct.updated_at <= NOW() - INTERVAL CAST(POW(2, hct.retry_count - 1) * 30 AS UNSIGNED) SECOND)
		ORDER BY hct.host_uuid
		LIMIT ?
	`, fleet.CertificateTemplatePending, fleet.MaxCertificateInstallRetries)
	var hostUUIDs []string
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &hostUUIDs, stmt, afterHostUUID, limit); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list host uuids with pending certificate templates")
	}
	return hostUUIDs, nil
}

// GetAndTransitionCertificateTemplatesToDelivering retrieves all certificate templates
// for a host (both install and remove operations), transitions any pending ones to 'delivering' status,
// and returns both the newly delivering template IDs and the existing (verified/delivered) ones.
// This prevents concurrent cron runs from processing the same templates.
func (ds *Datastore) GetAndTransitionCertificateTemplatesToDelivering(
	ctx context.Context,
	hostUUID string,
) (*fleet.HostCertificateTemplatesForDelivery, error) {
	result := &fleet.HostCertificateTemplatesForDelivery{}
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// Select ALL templates (both install and remove) for this host
		var rows []struct {
			ID                    uint                            `db:"id"`
			CertificateTemplateID uint                            `db:"certificate_template_id"`
			Status                fleet.CertificateTemplateStatus `db:"status"`
			OperationType         fleet.MDMOperationType          `db:"operation_type"`
			UUID                  string                          `db:"uuid"`
		}
		const selectStmt = `
			SELECT id, certificate_template_id, status, operation_type, COALESCE(BIN_TO_UUID(uuid, true), '') AS uuid
			FROM host_certificate_templates
			WHERE host_uuid = ?
			FOR UPDATE
		`
		if err := sqlx.SelectContext(ctx, tx, &rows, selectStmt, hostUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "select templates")
		}

		if len(rows) == 0 {
			return nil
		}

		// Separate templates by status and build the Templates list
		var pendingIDs []uint // primary key IDs for UPDATE (only pending ones need transitioning)
		for _, r := range rows {
			switch r.Status {
			case fleet.CertificateTemplatePending:
				pendingIDs = append(pendingIDs, r.ID)
				result.DeliveringTemplateIDs = append(result.DeliveringTemplateIDs, r.CertificateTemplateID)
				// Status will be delivering after transition
				result.Templates = append(result.Templates, fleet.HostCertificateTemplateForDelivery{
					CertificateTemplateID: r.CertificateTemplateID,
					Status:                fleet.CertificateTemplateDelivering,
					OperationType:         r.OperationType,
					UUID:                  r.UUID,
				})
			case fleet.CertificateTemplateDelivering:
				// Already delivering (from a previous failed run), include in delivering list; should be very rare
				result.DeliveringTemplateIDs = append(result.DeliveringTemplateIDs, r.CertificateTemplateID)
				result.Templates = append(result.Templates, fleet.HostCertificateTemplateForDelivery{
					CertificateTemplateID: r.CertificateTemplateID,
					Status:                r.Status,
					OperationType:         r.OperationType,
					UUID:                  r.UUID,
				})
			default:
				// delivered, verified, failed
				result.Templates = append(result.Templates, fleet.HostCertificateTemplateForDelivery{
					CertificateTemplateID: r.CertificateTemplateID,
					Status:                r.Status,
					OperationType:         r.OperationType,
					UUID:                  r.UUID,
				})
			}
		}

		if len(pendingIDs) == 0 {
			return nil // No pending templates to transition
		}

		// Transition only pending templates to delivering
		updateStmt, args, err := sqlx.In(fmt.Sprintf(`
			UPDATE host_certificate_templates
			SET status = '%s', updated_at = NOW()
			WHERE id IN (?)
		`, fleet.CertificateTemplateDelivering), pendingIDs)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build update to delivering query")
		}
		if _, err := tx.ExecContext(ctx, updateStmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "update to delivering")
		}
		return nil
	})
	return result, err
}

// TransitionCertificateTemplatesToDelivered transitions the specified templates from 'delivering' to 'delivered'.
// The fleet_challenge is cleared so a fresh one is generated when the device fetches the certificate template via
// GetOrCreateFleetChallengeForCertificateTemplate.
func (ds *Datastore) TransitionCertificateTemplatesToDelivered(ctx context.Context, hostUUID string, templateIDs []uint) error {
	if len(templateIDs) == 0 {
		return nil
	}

	query, args, err := sqlx.In(fmt.Sprintf(`
		UPDATE host_certificate_templates
		SET
			status = '%s',
			fleet_challenge_encrypted = NULL,
			updated_at = NOW()
		WHERE
			host_uuid = ? AND
			status = '%s' AND
			certificate_template_id IN (?)
	`, fleet.CertificateTemplateDelivered, fleet.CertificateTemplateDelivering), hostUUID, templateIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "build transition to delivered query")
	}

	if _, err := ds.writer(ctx).ExecContext(ctx, query, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "transition to delivered")
	}

	return nil
}

// RevertHostCertificateTemplatesToPending reverts specific host certificate templates from 'delivering' back to 'pending'.
func (ds *Datastore) RevertHostCertificateTemplatesToPending(
	ctx context.Context,
	hostUUID string,
	certificateTemplateIDs []uint,
) error {
	if len(certificateTemplateIDs) == 0 {
		return nil
	}

	stmtTemplate := fmt.Sprintf(`
		UPDATE host_certificate_templates
		SET status = '%s', updated_at = NOW()
		WHERE host_uuid = ? AND status = '%s' AND operation_type = '%s'
		AND certificate_template_id IN (?)
	`, fleet.CertificateTemplatePending, fleet.CertificateTemplateDelivering, fleet.MDMOperationTypeInstall)
	stmt, args, err := sqlx.In(stmtTemplate, hostUUID, certificateTemplateIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "build revert to pending query")
	}

	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "revert to pending")
	}
	return nil
}

// RevertStaleCertificateTemplates reverts certificate templates stuck in 'delivering' status
// for longer than the specified duration back to 'pending'. This is a safety net for
// server crashes during AMAPI calls.
func (ds *Datastore) RevertStaleCertificateTemplates(
	ctx context.Context,
	staleDuration time.Duration,
) (int64, error) {
	stmt := fmt.Sprintf(`
		UPDATE host_certificate_templates
		SET status = '%s', updated_at = NOW()
		WHERE
			status = '%s' AND
			updated_at < DATE_SUB(NOW(), INTERVAL ? SECOND)
	`, fleet.CertificateTemplatePending, fleet.CertificateTemplateDelivering)
	result, err := ds.writer(ctx).ExecContext(ctx, stmt, int(staleDuration.Seconds()))
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "revert stale certificate templates")
	}
	return result.RowsAffected()
}

// SetHostCertificateTemplatesToPendingRemove prepares certificate templates for removal.
// For a given certificate template ID, it deletes any rows with status in (pending, failed)
// and operation_type=install, then updates rows with operation_type=install to pending remove.
// Rows already in remove state are left unchanged (idempotent).
func (ds *Datastore) SetHostCertificateTemplatesToPendingRemove(
	ctx context.Context,
	certificateTemplateID uint,
) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		return setHostCertificateTemplatesToPendingRemoveDB(ctx, tx, []uint{certificateTemplateID})
	})
}

func setHostCertificateTemplatesToPendingRemoveDB(ctx context.Context, tx sqlx.ExtContext, certificateTemplateIDs []uint) error {
	// Delete rows with status in (pending, failed) and operation_type=install
	// These certificates were never successfully installed on the device
	deleteStmt, args, err := sqlx.In(fmt.Sprintf(`
		DELETE FROM host_certificate_templates
		WHERE certificate_template_id IN (?) AND status IN ('%s', '%s') AND operation_type = '%s'
	`, fleet.CertificateTemplatePending, fleet.CertificateTemplateFailed, fleet.MDMOperationTypeInstall), certificateTemplateIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "prepare delete pending/failed host certificate templates")
	}
	if _, err := tx.ExecContext(ctx, deleteStmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "delete pending/failed host certificate templates")
	}

	// Update rows with operation_type=install to status=pending, operation_type=remove with new UUID
	// Only generate new UUID when transitioning from install to remove
	// Rows already in remove state are left unchanged (idempotent)
	updateStmt, args, err := sqlx.In(fmt.Sprintf(`
		UPDATE host_certificate_templates
		SET status = '%s', operation_type = '%s', uuid = UUID_TO_BIN(UUID(), true)
		WHERE certificate_template_id IN (?) AND operation_type = '%s'
	`, fleet.CertificateTemplatePending, fleet.MDMOperationTypeRemove, fleet.MDMOperationTypeInstall), certificateTemplateIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "prepare update host certificate templates to pending remove")
	}
	if _, err := tx.ExecContext(ctx, updateStmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "update host certificate templates to pending remove")
	}

	return nil
}

// SetHostCertificateTemplatesToPendingRemoveForHost prepares all certificate templates
// for a specific host for removal. Used during team transfer to mark old team's templates
// for removal before creating new pending templates for the new team.
// Records with operation_type=remove are left unchanged (removal already in progress).
func (ds *Datastore) SetHostCertificateTemplatesToPendingRemoveForHost(
	ctx context.Context,
	hostUUID string,
) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// Delete rows with status in (pending, failed) and operation_type=install
		// These certificates were never successfully installed on the device
		deleteStmt := fmt.Sprintf(`
			DELETE FROM host_certificate_templates
			WHERE host_uuid = ? AND status IN ('%s', '%s') AND operation_type = '%s'
		`, fleet.CertificateTemplatePending, fleet.CertificateTemplateFailed, fleet.MDMOperationTypeInstall)
		if _, err := tx.ExecContext(ctx, deleteStmt, hostUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "delete pending/failed install host certificate templates for host")
		}

		// Update remaining install rows to status=pending, operation_type=remove with new UUID
		// New UUID ensures the agent can distinguish this removal from previous operations
		updateStmt := fmt.Sprintf(`
			UPDATE host_certificate_templates
			SET status = '%s', operation_type = '%s', uuid = UUID_TO_BIN(UUID(), true)
			WHERE host_uuid = ? AND operation_type = '%s'
		`, fleet.CertificateTemplatePending, fleet.MDMOperationTypeRemove, fleet.MDMOperationTypeInstall)
		if _, err := tx.ExecContext(ctx, updateStmt, hostUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "update host certificate templates to pending remove for host")
		}

		return nil
	})
}

// GetAndroidCertificateTemplatesForRenewal returns certificate templates that are approaching
// expiration and need to be renewed. Renewal logic:
// - If validity period > 30 days: renew within 30 days of expiration
// - If validity period > 2 days and <= 30 days: renew within half the validity period of expiration
// - If validity period <= 2 days: does NOT auto-renew
// Only returns certificates with status 'verified' and operation_type 'install'.
func (ds *Datastore) GetAndroidCertificateTemplatesForRenewal(
	ctx context.Context,
	now time.Time,
	limit int,
) ([]fleet.HostCertificateTemplateForRenewal, error) {
	// Truncate to second precision to match `not_valid_after` column's precision.
	now = now.Truncate(time.Second)

	stmt := fmt.Sprintf(`
		SELECT
			host_uuid,
			certificate_template_id,
			not_valid_after
		FROM host_certificate_templates
		WHERE
			status = '%s'
			AND operation_type = '%s'
			AND not_valid_before IS NOT NULL
			AND not_valid_after IS NOT NULL
			AND (
				(DATEDIFF(not_valid_after, not_valid_before) > 30 AND not_valid_after < DATE_ADD(?, INTERVAL 30 DAY))
				OR
				(DATEDIFF(not_valid_after, not_valid_before) > 2 AND DATEDIFF(not_valid_after, not_valid_before) <= 30
					AND not_valid_after < DATE_ADD(?, INTERVAL DATEDIFF(not_valid_after, not_valid_before)/2 DAY))
			)
		ORDER BY not_valid_after ASC
		LIMIT ?
	`, fleet.CertificateTemplateVerified, fleet.MDMOperationTypeInstall)

	var results []fleet.HostCertificateTemplateForRenewal
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &results, stmt, now, now, limit); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get android certificate templates for renewal")
	}

	return results, nil
}

// SetAndroidCertificateTemplatesForRenewal marks the specified certificate templates for renewal
// by setting status to 'pending', clearing validity fields, detail and fleet_challenge, and generating a new UUID.
// The new UUID signals to the Android agent that the certificate needs renewal.
// The fleet_challenge is cleared so a fresh one is generated when the device fetches the renewed certificate.
// The detail is cleared along with the retry count because the renewal starts a fresh delivery: leaving
// it would surface an error from the previous lifecycle against a renewal that is going fine.
func (ds *Datastore) SetAndroidCertificateTemplatesForRenewal(
	ctx context.Context,
	templates []fleet.HostCertificateTemplateForRenewal,
) error {
	if len(templates) == 0 {
		return nil
	}

	var placeholders strings.Builder
	args := make([]any, 0, len(templates)*2)
	for i, t := range templates {
		if i > 0 {
			placeholders.WriteString(",")
		}
		placeholders.WriteString("(?,?)")
		args = append(args, t.HostUUID, t.CertificateTemplateID)
	}

	stmt := fmt.Sprintf(`
		UPDATE host_certificate_templates
		SET
			status = '%s',
			retry_count = 0,
			detail = NULL,
			uuid = UUID_TO_BIN(UUID(), true),
			not_valid_before = NULL,
			not_valid_after = NULL,
			serial = NULL,
			fleet_challenge_encrypted = NULL,
			updated_at = NOW()
		WHERE (host_uuid, certificate_template_id) IN (%s)
	`, fleet.CertificateTemplatePending, placeholders.String())

	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "set android certificate templates for renewal")
	}

	return nil
}

// GetOrCreateFleetChallengeForCertificateTemplate ensures a fleet challenge exists for the given
// host and certificate template. If a challenge already exists in host_certificate_templates,
// it returns it. If not, it creates a new one atomically and stores it in both the challenges
// table (for validation) and host_certificate_templates (for retrieval).
// This method only works for templates in 'delivered' status.
func (ds *Datastore) GetOrCreateFleetChallengeForCertificateTemplate(
	ctx context.Context,
	hostUUID string,
	certificateTemplateID uint,
) (string, error) {
	var challenge string
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// Check if challenge already exists using FOR UPDATE to prevent race conditions
		var existingEncrypted []byte
		err := sqlx.GetContext(ctx, tx, &existingEncrypted, fmt.Sprintf(`
			SELECT fleet_challenge_encrypted
			FROM host_certificate_templates
			WHERE host_uuid = ? AND certificate_template_id = ? AND status = '%s' AND operation_type = '%s'
			FOR UPDATE
		`, fleet.CertificateTemplateDelivered, fleet.MDMOperationTypeInstall), hostUUID, certificateTemplateID)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ctxerr.Wrap(ctx, notFound("HostCertificateTemplate"), "template not found or not in delivered status")
			}
			return ctxerr.Wrap(ctx, err, "check existing challenge")
		}

		if existingEncrypted != nil {
			// A copy that won't decrypt is an error, not a missing challenge, so a second live one isn't minted.
			existing, err := fleetcrypto.Decrypt(existingEncrypted, ds.serverPrivateKey)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "decrypt fleet challenge")
			}
			challenge = string(existing)
			return nil
		}

		// Create new challenge using the transaction
		newChal, err := newChallenge(ctx, tx, fleet.ChallengeScope{
			HostUUID:    hostUUID,
			ProfileUUID: certificateTemplateChallengeProfileUUID(certificateTemplateID),
		})
		if err != nil {
			return ctxerr.Wrap(ctx, err, "create challenge")
		}

		encrypted, err := fleetcrypto.Encrypt([]byte(newChal), ds.serverPrivateKey)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "encrypt fleet challenge")
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(`
			UPDATE host_certificate_templates
			SET fleet_challenge_encrypted = ?, updated_at = NOW()
			WHERE host_uuid = ? AND certificate_template_id = ? AND status = '%s' AND operation_type = '%s'
		`, fleet.CertificateTemplateDelivered, fleet.MDMOperationTypeInstall), encrypted, hostUUID, certificateTemplateID); err != nil {
			return ctxerr.Wrap(ctx, err, "update fleet_challenge in host_certificate_templates")
		}

		challenge = newChal
		return nil
	})
	if err != nil {
		return "", err
	}
	return challenge, nil
}

// certificateTemplateChallengeProfileUUID is the challenge scope's profile UUID for a certificate
// template. Challenges are stored as hashes, so a template's challenges are found by scope.
func certificateTemplateChallengeProfileUUID(certificateTemplateID uint) string {
	return fmt.Sprintf("%s%d", fleet.MDMAndroidProfileUUIDPrefix, certificateTemplateID)
}
