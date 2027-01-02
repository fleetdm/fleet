package mysql

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"
	"github.com/jmoiron/sqlx"
)

func (ds *Datastore) ConditionalAccessMicrosoftCreateIntegration(
	ctx context.Context, tenantID string, proxyServerSecret string,
) error {
	if ds.serverPrivateKey == "" {
		return ctxerr.New(ctx, "server private key is required for conditional access encryption")
	}
	encryptedSecret, err := fleetcrypto.Encrypt([]byte(proxyServerSecret), ds.serverPrivateKey)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "encrypt proxy server secret")
	}
	return ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		// Currently only one global integration is supported, thus we need to delete the existing
		// one before creating a new one.
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM microsoft_compliance_partner_integrations;`,
		); err != nil {
			return ctxerr.Wrap(ctx, err, "deleting microsoft_compliance_partner_integrations")
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO microsoft_compliance_partner_integrations (tenant_id, proxy_server_secret) VALUES (?, ?);`,
			tenantID, encryptedSecret,
		); err != nil {
			return ctxerr.Wrap(ctx, err, "inserting new microsoft_compliance_partner_integrations")
		}
		return nil
	})
}

func (ds *Datastore) ConditionalAccessMicrosoftMarkSetupDone(ctx context.Context) error {
	// Currently only one global integration is supported.
	if _, err := ds.writer(ctx).ExecContext(ctx,
		`UPDATE microsoft_compliance_partner_integrations SET setup_done = true;`,
	); err != nil {
		return ctxerr.Wrap(ctx, err, "deleting microsoft_compliance_partner_integrations")
	}
	return nil
}

// EncryptConditionalAccessSecrets encrypts any legacy cleartext proxy server
// secrets. Call this once during server startup (after migrations) so the
// read path can always assume encrypted data.
func (ds *Datastore) EncryptConditionalAccessSecrets(ctx context.Context) error {
	return ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		var row struct {
			TenantID          string `db:"tenant_id"`
			ProxyServerSecret []byte `db:"proxy_server_secret"`
		}
		err := sqlx.GetContext(ctx, tx, &row,
			`SELECT tenant_id, proxy_server_secret FROM microsoft_compliance_partner_integrations LIMIT 1 FOR UPDATE;`,
		)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil // no integration configured
			}
			return ctxerr.Wrap(ctx, err, "reading conditional access secret for encryption backfill")
		}
		// If there's an integration configured, the server private key is required.
		if ds.serverPrivateKey == "" {
			return errors.New("FLEET_SERVER_PRIVATE_KEY is required when conditional access is configured")
		}
		if len(row.ProxyServerSecret) == 0 || row.ProxyServerSecret[0] == 0x01 {
			return nil // already encrypted or empty
		}
		encrypted, err := fleetcrypto.Encrypt(row.ProxyServerSecret, ds.serverPrivateKey)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "encrypting legacy proxy server secret")
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE microsoft_compliance_partner_integrations SET proxy_server_secret = ? WHERE tenant_id = ?`,
			encrypted, row.TenantID,
		); err != nil {
			return ctxerr.Wrap(ctx, err, "backfilling encrypted proxy server secret")
		}
		return nil
	})
}

func (ds *Datastore) ConditionalAccessMicrosoftGet(ctx context.Context) (*fleet.ConditionalAccessMicrosoftIntegration, error) {
	var row struct {
		TenantID          string `db:"tenant_id"`
		ProxyServerSecret []byte `db:"proxy_server_secret"`
		SetupDone         bool   `db:"setup_done"`
	}
	err := sqlx.GetContext(
		ctx, ds.reader(ctx), &row,
		// Currently only one global integration is supported.
		`SELECT tenant_id, proxy_server_secret, setup_done FROM microsoft_compliance_partner_integrations;`,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("MicrosoftCompliancePartnerIntegration"))
		}
		return nil, ctxerr.Wrap(ctx, err, "getting microsoft_compliance_partner_integrations")
	}
	secret, err := fleetcrypto.Decrypt(row.ProxyServerSecret, ds.serverPrivateKey)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "decrypting proxy server secret")
	}
	return &fleet.ConditionalAccessMicrosoftIntegration{
		TenantID:          row.TenantID,
		ProxyServerSecret: string(secret),
		SetupDone:         row.SetupDone,
	}, nil
}

func (ds *Datastore) ConditionalAccessMicrosoftDelete(ctx context.Context) error {
	return ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		// Currently only one global integration is supported.
		if _, err := tx.ExecContext(ctx, `DELETE FROM microsoft_compliance_partner_integrations;`); err != nil {
			return ctxerr.Wrap(ctx, err, "deleting microsoft_compliance_partner_integrations")
		}
		// Remove all last reported statuses.
		if _, err := tx.ExecContext(ctx, `DELETE FROM microsoft_compliance_partner_host_statuses;`); err != nil {
			return ctxerr.Wrap(ctx, err, "deleting microsoft_compliance_partner_host_statuses")
		}
		// The rows stay for their web clip secret: the installed web clips still have it if Entra is connected again.
		if _, err := tx.ExecContext(ctx, `UPDATE microsoft_conditional_access_registrations SET `+resetMicrosoftRegistrationColumns); err != nil {
			return ctxerr.Wrap(ctx, err, "resetting microsoft_conditional_access_registrations")
		}
		return nil
	})
}

func (ds *Datastore) LoadHostConditionalAccessStatus(ctx context.Context, hostID uint) (*fleet.HostConditionalAccessStatus, error) {
	var hostConditionalAccessStatus fleet.HostConditionalAccessStatus
	if err := sqlx.GetContext(ctx,
		ds.reader(ctx),
		&hostConditionalAccessStatus,
		`SELECT
			mcphs.host_id, mcphs.device_id, mcphs.user_principal_name, mcphs.compliant, mcphs.created_at, mcphs.updated_at, mcphs.managed,
			h.os_version, hdn.display_name
		FROM microsoft_compliance_partner_host_statuses mcphs
		JOIN host_display_names hdn ON hdn.host_id=mcphs.host_id
		JOIN hosts h ON h.id=mcphs.host_id
		WHERE mcphs.host_id = ? AND mcphs.verified = 1`,
		hostID,
	); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("HostConditionalAccessStatus").WithID(hostID))
		}
	}
	hostConditionalAccessStatus.OSVersion = strings.TrimPrefix(hostConditionalAccessStatus.OSVersion, "macOS ")
	if strings.HasPrefix(hostConditionalAccessStatus.OSVersion, "Windows") {
		hostConditionalAccessStatus.OSVersion = extractWindowsBuildVersion(hostConditionalAccessStatus.OSVersion)
	}
	return &hostConditionalAccessStatus, nil
}

// extractWindowsBuildVersion extracts the build version from a Windows' hosts.os_version.
// For Windows hosts, hosts.os_version is of the form e.g.:
//   - "Windows Server 2025 Datacenter 24H2 10.0.26100.32230"
//   - "Windows 10 Pro 22H2 10.0.19045.6456"
func extractWindowsBuildVersion(osVersion string) string {
	osVersion = strings.TrimSpace(osVersion)
	lastSpace := strings.LastIndex(osVersion, " ")
	if lastSpace == -1 {
		return osVersion
	}
	return osVersion[lastSpace+1:]
}

func (ds *Datastore) CreateHostConditionalAccessStatus(ctx context.Context, hostID uint, deviceID string, userPrincipalName string, verified bool) (bool, error) {
	// Most of the time this information won't change, so use the reader first.
	var current struct {
		DeviceID          string `db:"device_id"`
		UserPrincipalName string `db:"user_principal_name"`
		Verified          bool   `db:"verified"`
		// Reenrolled is true for an iPhone or iPad that enrolled again after this sign-in.
		// GetAppleMobileConditionalAccessState asks for another until created_at moves.
		Reenrolled bool `db:"reenrolled"`
	}
	err := sqlx.GetContext(ctx,
		ds.reader(ctx),
		&current,
		`SELECT s.device_id, s.user_principal_name, s.verified,
			COALESCE(h.platform IN ('ios', 'ipados') AND s.created_at < h.last_enrolled_at, 0) AS reenrolled
		FROM microsoft_compliance_partner_host_statuses s
		LEFT JOIN hosts h ON h.id = s.host_id
		WHERE s.host_id = ?`,
		hostID,
	)
	switch {
	case err == nil:
		if deviceID == current.DeviceID && userPrincipalName == current.UserPrincipalName && verified == current.Verified && !current.Reenrolled {
			// Nothing to do, the Entra account on the device is still the same.
			return false, nil
		}
		// If we got here it means the host's Entra data has changed, so we will override the host's status row.
	case errors.Is(err, sql.ErrNoRows):
		// OK, let's create one.
	default:
		return false, ctxerr.Wrap(ctx, err, "failed to get microsoft_compliance_partner_host_statuses")
	}

	if err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// No foreign key ties the row to its host. Locking the host keeps a concurrent deletion
		// from leaving a row that nothing would clean up.
		var lockedHostID uint
		if err := sqlx.GetContext(ctx, tx, &lockedHostID, `SELECT id FROM hosts WHERE id = ? FOR SHARE`, hostID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ctxerr.Wrap(ctx, notFound("Host").WithID(hostID))
			}
			return ctxerr.Wrap(ctx, err, "lock host")
		}

		// A device ID belongs to one host; it moves to another host only after the old host is
		// deleted. The locking read keeps a concurrent claim from assigning it twice.
		var others []struct {
			HostID      uint `db:"host_id"`
			Verified    bool `db:"verified"`
			HostDeleted bool `db:"host_deleted"`
		}
		if err := sqlx.SelectContext(ctx, tx, &others,
			`SELECT s.host_id, s.verified, h.id IS NULL AS host_deleted
			FROM microsoft_compliance_partner_host_statuses s
			LEFT JOIN hosts h ON h.id = s.host_id
			WHERE s.device_id = ? AND s.host_id <> ? FOR UPDATE OF s`,
			deviceID, hostID,
		); err != nil {
			return ctxerr.Wrap(ctx, err, "check Entra device ID assignment")
		}
		if len(others) > 0 {
			// A verified claim proves the device ID is this host's, so it replaces unverified
			// claims, but not another verified one unless that one's host is deleted.
			otherHostIDs := make([]uint, 0, len(others))
			for _, o := range others {
				if !verified || (o.Verified && !o.HostDeleted) {
					return ctxerr.Wrap(ctx, &fleet.ConflictError{Message: "Entra device ID is already assigned to another host"})
				}
				otherHostIDs = append(otherHostIDs, o.HostID)
			}
			stmt, args, err := sqlx.In(`DELETE FROM microsoft_compliance_partner_host_statuses WHERE host_id IN (?)`, otherHostIDs)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "build delete previous holders query")
			}
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "delete previous Entra device ID holders")
			}
			ds.logger.InfoContext(ctx, "moved Entra device ID from hosts that were deleted or had an unverified claim",
				"host_id", hostID, "previous_host_ids", otherHostIDs)
		}

		// Create or override existing row for the host.
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO microsoft_compliance_partner_host_statuses
			(host_id, device_id, user_principal_name, verified)
			VALUES (?, ?, ?, ?)
			ON DUPLICATE KEY UPDATE
			device_id = VALUES(device_id),
			user_principal_name = VALUES(user_principal_name),
			verified = VALUES(verified),
			managed = NULL,
			compliant = NULL,
			created_at = NOW(6)`,
			hostID, deviceID, userPrincipalName, verified,
		); err != nil {
			return ctxerr.Wrap(ctx, err, "create host conditional access status")
		}
		return nil
	}); err != nil {
		return false, err
	}
	return true, nil
}

// Keep the registration check identical on transfers and uploads.
// An acknowledged erase can leave the enrollment enabled without a checkout.
const (
	appleMobileRegistration = `s.verified = 1 AND h.platform IN ('ios', 'ipados')
		AND s.device_id <> '' AND s.user_principal_name <> ''`
	appleMobileEnrollmentJoins = hostMDMEnrollmentJoin + `
		LEFT JOIN host_mdm hm ON hm.host_id = h.id AND hm.enrolled = 1
		LEFT JOIN host_mdm_actions actions ON actions.host_id = h.id
		LEFT JOIN nano_command_results wipe ON wipe.id = nes.id AND wipe.command_uuid = actions.wipe_ref AND wipe.status = ?`
	appleMobileEnrolled = `hm.host_id IS NOT NULL AND COALESCE(nes.enabled, 0) = 1 AND wipe.id IS NULL`
)

func (ds *Datastore) ListAppleMobileConditionalAccessHosts(ctx context.Context, afterHostID uint, limit int) ([]fleet.AppleMobileConditionalAccessHost, error) {
	var hosts []fleet.AppleMobileConditionalAccessHost
	err := sqlx.SelectContext(ctx, ds.reader(ctx), &hosts, `
		SELECT s.host_id, s.device_id, s.user_principal_name, s.managed, s.compliant, s.updated_at,
			h.id IS NULL AS host_deleted, h.team_id,
			COALESCE(h.platform, s.host_details->>'$.platform') AS platform,
			COALESCE(NULLIF(h.os_version, ''), s.host_details->>'$.os_version', '') AS os_version,
			COALESCE(hdn.display_name, s.host_details->>'$.display_name') AS display_name,
			COALESCE(nst.seen_time, nes.created_at, h.created_at, CAST(s.host_details->>'$.last_check_in_time' AS DATETIME)) AS last_check_in_time,
			nst.seen_time AS last_mdm_check_in, v.is_mdm_lost_mode_enabled,
			COALESCE(h.hardware_model, '') AS hardware_model,
			(`+appleMobileEnrolled+`) AS connected_to_fleet,
			COALESCE(nes.type = 'User Enrollment (Device)', 0) AS account_driven
		FROM microsoft_compliance_partner_host_statuses s
		LEFT JOIN hosts h ON h.id = s.host_id
		LEFT JOIN host_display_names hdn ON hdn.host_id = h.id
		`+appleMobileEnrollmentJoins+`
		LEFT JOIN nano_seen_times nst ON nst.id = nes.id
		LEFT JOIN host_mdm_apple_device_vitals v ON v.host_uuid = h.uuid
		WHERE s.host_id > ? AND (
			(hdn.host_id IS NOT NULL AND `+appleMobileRegistration+`) OR
			(h.id IS NULL AND s.host_details IS NOT NULL)
		)
		ORDER BY s.host_id LIMIT ?`, fleet.MDMAppleStatusAcknowledged, afterHostID, limit)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list Apple mobile conditional access hosts")
	}
	return hosts, nil
}

func (ds *Datastore) ClearAppleMobileConditionalAccessReport(ctx context.Context, status *fleet.HostConditionalAccessStatus) (bool, error) {
	// updated_at identifies the registration when its report is confirmed, so it must not change here.
	res, err := ds.writer(ctx).ExecContext(ctx, `
		UPDATE microsoft_compliance_partner_host_statuses SET managed = NULL, compliant = NULL, updated_at = updated_at
		WHERE host_id = ? AND device_id = ? AND user_principal_name = ? AND verified = 1 AND updated_at = ?`,
		status.HostID, status.DeviceID, status.UserPrincipalName, status.UpdatedAt)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "clear Apple mobile conditional access report")
	}
	// Matched rows, not changed rows: the connection uses clientFoundRows.
	n, err := res.RowsAffected()
	return n > 0, ctxerr.Wrap(ctx, err, "cleared Apple mobile conditional access report")
}

func (ds *Datastore) GetAppleMobileConditionalAccessState(ctx context.Context, hostID uint) (*fleet.AppleMobileConditionalAccessState, error) {
	var state fleet.AppleMobileConditionalAccessState
	err := sqlx.GetContext(ctx, ds.reader(ctx), &state, `
		SELECT (`+appleMobileEnrolled+`) AS enrolled,
			EXISTS (SELECT 1 FROM microsoft_compliance_partner_host_statuses s
				WHERE s.host_id = h.id AND s.verified = 1 AND s.created_at >= h.last_enrolled_at) AS registered,
			EXISTS (SELECT 1 FROM microsoft_compliance_partner_host_statuses s
				WHERE s.host_id = h.id AND s.verified = 1 AND s.created_at >= h.last_enrolled_at AND s.compliant = 0) AS non_compliant
		FROM hosts h
		`+appleMobileEnrollmentJoins+`
		WHERE h.id = ?`, fleet.MDMAppleStatusAcknowledged, hostID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ctxerr.Wrap(ctx, notFound("Host").WithID(hostID))
	}
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get Apple mobile conditional access state")
	}
	return &state, nil
}

// findOrCreateEntraSignInSecret returns the secret in the host's web clip link. It stays the same
// until resetEntraSignIn, since a profile already on the host keeps the one it was delivered with.
func (ds *Datastore) findOrCreateEntraSignInSecret(ctx context.Context, hostUUID string) (string, error) {
	newSecret, err := fleet.GenerateRandom32ByteEntropyURLSafeToken()
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "generate entra sign-in secret")
	}
	newEncrypted, err := fleetcrypto.Encrypt(newSecret, ds.serverPrivateKey)
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "encrypt entra sign-in secret")
	}
	var encrypted []byte
	err = ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// Inserted before it's read, so that concurrent deliveries get the same secret.
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO microsoft_conditional_access_registrations (host_uuid, web_clip_secret_encrypted) VALUES (?, ?)
			ON DUPLICATE KEY UPDATE
				web_clip_secret_encrypted = COALESCE(web_clip_secret_encrypted, VALUES(web_clip_secret_encrypted))`,
			hostUUID, newEncrypted); err != nil {
			return ctxerr.Wrap(ctx, err, "insert entra sign-in secret")
		}
		err := sqlx.GetContext(ctx, tx, &encrypted,
			`SELECT web_clip_secret_encrypted FROM microsoft_conditional_access_registrations WHERE host_uuid = ? FOR UPDATE`, hostUUID)
		return ctxerr.Wrap(ctx, err, "get entra sign-in secret")
	})
	if err != nil {
		return "", err
	}
	secret, err := fleetcrypto.Decrypt(encrypted, ds.serverPrivateKey)
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "decrypt entra sign-in secret")
	}
	return string(secret), nil
}

func (ds *Datastore) VerifyEntraSignInSecret(ctx context.Context, hostUUID, secret string) (bool, error) {
	var encrypted []byte
	err := sqlx.GetContext(ctx, ds.reader(ctx), &encrypted,
		`SELECT web_clip_secret_encrypted FROM microsoft_conditional_access_registrations WHERE host_uuid = ?`, hostUUID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, ctxerr.Wrap(ctx, err, "get entra sign-in secret")
	case len(encrypted) == 0:
		// StartMicrosoftConditionalAccessRegistration can create the row without a secret.
		return false, nil
	}
	stored, err := fleetcrypto.Decrypt(encrypted, ds.serverPrivateKey)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "decrypt entra sign-in secret")
	}
	return subtle.ConstantTimeCompare(stored, []byte(secret)) == 1, nil
}

// resetEntraSignIn makes the host's web clip link, and a sign-in started from it, unusable. The
// next delivery of the profile creates a new secret.
func resetEntraSignIn(ctx context.Context, tx sqlx.ExtContext, hostUUID string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM microsoft_conditional_access_registrations WHERE host_uuid = ?`, hostUUID)
	return ctxerr.Wrap(ctx, err, "delete microsoft conditional access registration")
}

const resetMicrosoftRegistrationColumns = `registration_token_hash = NULL, registration_token_expires_at = NULL,
	registration_attempts = 0, first_registration_attempt_at = NULL`

func (ds *Datastore) StartMicrosoftConditionalAccessRegistration(
	ctx context.Context, hostUUID, tenantID string, tokenHash []byte, tokenTTL time.Duration,
) (bool, error) {
	var started bool
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		started = false
		// A locking read of a missing row takes a gap lock, and two first sign-ins holding
		// the same gap deadlock on their inserts, so the row is created before it is read.
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO microsoft_conditional_access_registrations (host_uuid, tenant_id) VALUES (?, ?)
			ON DUPLICATE KEY UPDATE host_uuid = host_uuid`, hostUUID, tenantID); err != nil {
			return ctxerr.Wrap(ctx, err, "inserting microsoft_conditional_access_registrations")
		}
		var row struct {
			Attempts uint `db:"registration_attempts"`
			InWindow bool `db:"in_window"`
		}
		if err := sqlx.GetContext(ctx, tx, &row, `
			SELECT registration_attempts,
				first_registration_attempt_at IS NOT NULL AND first_registration_attempt_at > NOW(6) - INTERVAL ? SECOND AS in_window
			FROM microsoft_conditional_access_registrations
			WHERE host_uuid = ?
			FOR UPDATE`, int(fleet.MicrosoftConditionalAccessRegistrationWindow.Seconds()), hostUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "locking microsoft_conditional_access_registrations")
		}
		if row.InWindow && row.Attempts >= fleet.MicrosoftConditionalAccessMaxRegistrationAttempts {
			return nil
		}
		// The token expires by the database's clock, the one that checks it when it is consumed.
		if _, err := tx.ExecContext(ctx, `
			UPDATE microsoft_conditional_access_registrations
			SET tenant_id = ?, registration_token_hash = ?, registration_token_expires_at = NOW(6) + INTERVAL ? MICROSECOND,
				registration_attempts = IF(?, registration_attempts + 1, 1),
				first_registration_attempt_at = IF(?, first_registration_attempt_at, NOW(6))
			WHERE host_uuid = ?`, tenantID, tokenHash, tokenTTL.Microseconds(), row.InWindow, row.InWindow, hostUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "counting microsoft conditional access registration attempt")
		}
		started = true
		return nil
	})
	return started, err
}

func (ds *Datastore) ConsumeMicrosoftConditionalAccessRegistrationToken(ctx context.Context, tenantID string, tokenHash []byte) (string, error) {
	var row struct {
		HostUUID string `db:"host_uuid"`
		TenantID string `db:"tenant_id"`
		Valid    bool   `db:"valid"`
	}
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		if err := sqlx.GetContext(ctx, tx, &row, `
			SELECT host_uuid, tenant_id, registration_token_expires_at > NOW(6) AS valid
			FROM microsoft_conditional_access_registrations
			WHERE registration_token_hash = ?
			FOR UPDATE`, tokenHash); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ctxerr.Wrap(ctx, notFound("MicrosoftConditionalAccessRegistrationToken"))
			}
			return ctxerr.Wrap(ctx, err, "getting microsoft conditional access registration token")
		}
		if _, err := tx.ExecContext(ctx, `UPDATE microsoft_conditional_access_registrations SET `+resetMicrosoftRegistrationColumns+`
			WHERE host_uuid = ?`, row.HostUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "consuming microsoft conditional access registration token")
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if !row.Valid || !strings.EqualFold(row.TenantID, tenantID) {
		return "", ctxerr.Wrap(ctx, notFound("MicrosoftConditionalAccessRegistrationToken"))
	}
	return row.HostUUID, nil
}

func (ds *Datastore) ConfirmAppleMobileConditionalAccess(ctx context.Context, status *fleet.HostConditionalAccessStatus, managed, compliant bool) error {
	// Registration can change while Microsoft processes the upload. Leave a
	// replacement row pending rather than acknowledging it with the old result.
	if !managed && !compliant {
		// The row of a deleted host is only kept until this report.
		res, err := ds.writer(ctx).ExecContext(ctx, `
			DELETE s FROM microsoft_compliance_partner_host_statuses s
			LEFT JOIN hosts h ON h.id = s.host_id
			WHERE h.id IS NULL AND s.host_id = ? AND s.device_id = ? AND s.user_principal_name = ? AND s.verified = 1 AND s.updated_at = ?`,
			status.HostID, status.DeviceID, status.UserPrincipalName, status.UpdatedAt)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "delete Apple mobile conditional access of deleted host")
		}
		if n, _ := res.RowsAffected(); n > 0 {
			return nil
		}
	}
	_, err := ds.writer(ctx).ExecContext(ctx, `
		UPDATE microsoft_compliance_partner_host_statuses SET managed = ?, compliant = ?
		WHERE host_id = ? AND device_id = ? AND user_principal_name = ? AND verified = 1 AND updated_at = ?`,
		managed, compliant, status.HostID, status.DeviceID, status.UserPrincipalName, status.UpdatedAt)
	return ctxerr.Wrap(ctx, err, "confirm Apple mobile conditional access")
}

// cleanupConditionalAccessOnHostDeletion must run before the hosts are deleted. It keeps the
// rows of the iPhones and iPads that Entra may consider compliant, with what the sync needs to
// tell it that they no longer are. That includes those with no confirmed report, since Microsoft
// may have applied one. The others have no access to withdraw. A host restored from Apple Business
// after an earlier deletion has no OS version, so the one already saved is kept.
func cleanupConditionalAccessOnHostDeletion(ctx context.Context, tx sqlx.ExtContext, hostIDs []uint) error {
	// Registration locks its host first too, so it either completes before the deletion or
	// finds no host.
	stmt, args, err := sqlx.In(`SELECT id FROM hosts WHERE id IN (?) ORDER BY id FOR UPDATE`, hostIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "build lock deleted hosts")
	}
	var locked []uint
	if err := sqlx.SelectContext(ctx, tx, &locked, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "lock deleted hosts")
	}
	// A host that was already deleted may have a row waiting to be reported, so leave it alone.
	if len(locked) == 0 {
		return nil
	}
	if err := cleanupUnreportedConditionalAccess(ctx, tx, locked); err != nil {
		return err
	}
	stmt, args, err = sqlx.In(`
		DELETE FROM microsoft_compliance_partner_host_statuses
		WHERE host_id IN (?) AND compliant = FALSE`, locked)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "build delete non-compliant conditional access of deleted hosts")
	}
	if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "delete non-compliant conditional access of deleted hosts")
	}
	stmt, args, err = sqlx.In(`
		UPDATE microsoft_compliance_partner_host_statuses s
		JOIN hosts h ON h.id = s.host_id
		LEFT JOIN host_display_names hdn ON hdn.host_id = h.id
		`+hostMDMSeenTimeJoin+`
		SET s.host_details = JSON_OBJECT(
			'platform', h.platform,
			'os_version', COALESCE(NULLIF(h.os_version, ''), s.host_details->>'$.os_version', ''),
			'display_name', COALESCE(hdn.display_name, h.hostname),
			'last_check_in_time', COALESCE(nst.seen_time, nes.created_at, h.created_at)
		)
		WHERE s.host_id IN (?)`, locked)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "build keep conditional access of deleted hosts")
	}
	if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "keep conditional access of deleted hosts")
	}
	return nil
}

func (ds *Datastore) SetHostConditionalAccessStatus(ctx context.Context, hostID uint, managed, compliant bool) error {
	if _, err := ds.writer(ctx).ExecContext(ctx,
		`UPDATE microsoft_compliance_partner_host_statuses SET managed = ?, compliant = ? WHERE host_id = ?;`,
		managed, compliant, hostID,
	); err != nil {
		return ctxerr.Wrap(ctx, err, "update host conditional access status")
	}
	return nil
}
