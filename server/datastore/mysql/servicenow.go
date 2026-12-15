package mysql

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/jmoiron/sqlx"
)

func (ds *Datastore) ServiceNowSyncStatus(ctx context.Context) (*fleet.ServiceNowSyncStatus, error) {
	var status fleet.ServiceNowSyncStatus
	// Read from the primary: a stale state would repeat the failure activity.
	err := sqlx.GetContext(ctx, ds.writer(ctx), &status, `
		SELECT url, state, error_message, last_synced_at
		FROM servicenow_integrations
		WHERE id = 1`)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ctxerr.Wrap(ctx, notFound("ServiceNowSyncStatus"))
	}
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get servicenow sync status")
	}
	return &status, nil
}

func (ds *Datastore) ResetServiceNowSync(ctx context.Context, url string) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM servicenow_hosts`); err != nil {
			return ctxerr.Wrap(ctx, err, "delete servicenow hosts")
		}
		if url == "" {
			_, err := tx.ExecContext(ctx, `DELETE FROM servicenow_integrations WHERE id = 1`)
			return ctxerr.Wrap(ctx, err, "delete servicenow sync status")
		}
		_, err := tx.ExecContext(ctx, `
			INSERT INTO servicenow_integrations (id, url, state, error_message, last_synced_at)
			VALUES (1, ?, ?, NULL, NULL)
			ON DUPLICATE KEY UPDATE
				url = VALUES(url),
				state = VALUES(state),
				error_message = NULL,
				last_synced_at = NULL`,
			url, fleet.ServiceNowStateSyncing)
		return ctxerr.Wrap(ctx, err, "save servicenow sync status")
	})
}

func (ds *Datastore) SetServiceNowSyncResult(ctx context.Context, syncErr error, at time.Time) error {
	if syncErr != nil {
		_, err := ds.writer(ctx).ExecContext(ctx, `
			UPDATE servicenow_integrations SET state = ?, error_message = ? WHERE id = 1`,
			fleet.ServiceNowStateFailing, syncErr.Error())
		return ctxerr.Wrap(ctx, err, "set servicenow sync failing")
	}
	_, err := ds.writer(ctx).ExecContext(ctx, `
		UPDATE servicenow_integrations SET state = ?, error_message = NULL, last_synced_at = ? WHERE id = 1`,
		fleet.ServiceNowStateSyncing, at)
	return ctxerr.Wrap(ctx, err, "set servicenow sync succeeded")
}

func (ds *Datastore) ListServiceNowHosts(ctx context.Context, afterID uint, limit int) ([]*fleet.ServiceNowHost, error) {
	var hosts []*fleet.ServiceNowHost
	err := sqlx.SelectContext(ctx, ds.reader(ctx), &hosts, `
		SELECT
			h.id, h.uuid, h.hostname, h.computer_name, h.hardware_serial, h.hardware_vendor,
			h.hardware_model, h.platform, h.os_version, h.primary_ip, h.primary_mac, h.cpu_brand, h.memory,
			COALESCE(hd.gigs_total_disk_space, 0) AS gigs_total_disk_space,
			COALESCE(hst.seen_time, h.created_at) AS seen_time,
			COALESCE(h.detail_updated_at, h.created_at) AS detail_updated_at,
			hu.software_updated_at,
			su.external_id AS idp_user_id,
			su.department,
			(SELECT MIN(he.email) FROM host_emails he
				WHERE he.host_id = h.id AND he.source IN (?, ?)) AS custom_email,
			(SELECT MIN(he.email) FROM host_emails he
				WHERE he.host_id = h.id AND he.source = ?) AS chrome_email,
			sh.external_id, sh.checksum, sh.software_checksum, sh.synced_at, sh.software_as_of
		FROM hosts h
		LEFT JOIN host_disks hd ON hd.host_id = h.id
		LEFT JOIN host_seen_times hst ON hst.host_id = h.id
		LEFT JOIN host_updates hu ON hu.host_id = h.id
		LEFT JOIN host_scim_user hsu ON hsu.host_id = h.id
		LEFT JOIN scim_users su ON su.id = hsu.scim_user_id
		LEFT JOIN servicenow_hosts sh ON sh.host_id = h.id
		WHERE h.id > ?
		ORDER BY h.id
		LIMIT ?`,
		fleet.DeviceMappingCustomOverride, fleet.DeviceMappingCustomInstaller, fleet.DeviceMappingGoogleChromeProfiles,
		afterID, limit)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list servicenow hosts")
	}
	return hosts, nil
}

func (ds *Datastore) ListServiceNowHostSoftware(ctx context.Context, hostIDs []uint) ([]*fleet.ServiceNowHostSoftware, error) {
	if len(hostIDs) == 0 {
		return nil, nil
	}
	stmt, args, err := sqlx.In(`
		SELECT
			hs.host_id, s.name, s.version, s.vendor,
			COALESCE(s.bundle_identifier, '') AS bundle_identifier,
			hs.last_opened_at, hsip.installed_path, hsip.team_identifier
		FROM host_software hs
		JOIN software s ON s.id = hs.software_id
		LEFT JOIN host_software_installed_paths hsip
			ON hsip.host_id = hs.host_id AND hsip.software_id = hs.software_id
		WHERE hs.host_id IN (?)`, hostIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build list servicenow host software")
	}
	var software []*fleet.ServiceNowHostSoftware
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &software, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list servicenow host software")
	}
	return software, nil
}

func (ds *Datastore) ListServiceNowLinkedHosts(ctx context.Context, externalIDs []string) ([]*fleet.ServiceNowLinkedHost, error) {
	if len(externalIDs) == 0 {
		return nil, nil
	}
	// Read from the primary: a host linked earlier in the same sync must be seen here.
	stmt, args, err := sqlx.In(`
		SELECT sh.host_id, sh.external_id, h.hardware_serial, COALESCE(hst.seen_time, h.created_at) AS seen_time
		FROM servicenow_hosts sh
		JOIN hosts h ON h.id = sh.host_id
		LEFT JOIN host_seen_times hst ON hst.host_id = h.id
		WHERE sh.external_id IN (?)`, externalIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build list servicenow linked hosts")
	}
	var linked []*fleet.ServiceNowLinkedHost
	if err := sqlx.SelectContext(ctx, ds.writer(ctx), &linked, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list servicenow linked hosts")
	}
	return linked, nil
}

func (ds *Datastore) SaveServiceNowHost(ctx context.Context, hostID uint, externalID string, checksum []byte, syncedAt time.Time) error {
	_, err := ds.writer(ctx).ExecContext(ctx, `
		INSERT INTO servicenow_hosts (host_id, external_id, checksum, synced_at)
		VALUES (?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE
			-- Software records hang off the CI, so a host that moved to a new CI must send its software again.
			software_checksum = IF(external_id = VALUES(external_id), software_checksum, NULL),
			software_as_of = IF(external_id = VALUES(external_id), software_as_of, NULL),
			external_id = VALUES(external_id),
			checksum = VALUES(checksum),
			synced_at = VALUES(synced_at)`,
		hostID, externalID, checksum, syncedAt)
	return ctxerr.Wrap(ctx, err, "save servicenow host")
}

func (ds *Datastore) SaveServiceNowHostSoftware(ctx context.Context, hostID uint, checksum []byte, asOf time.Time) error {
	_, err := ds.writer(ctx).ExecContext(ctx, `
		UPDATE servicenow_hosts SET software_checksum = ?, software_as_of = ? WHERE host_id = ?`,
		checksum, asOf, hostID)
	return ctxerr.Wrap(ctx, err, "save servicenow host software")
}
