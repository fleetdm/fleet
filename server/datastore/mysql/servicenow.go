package mysql

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"
	"github.com/jmoiron/sqlx"
)

func (ds *Datastore) ServiceNowAPIKey(ctx context.Context) (string, error) {
	var encrypted []byte
	// Read from the primary: a save compares the incoming key with this one right after another save may have changed it.
	err := sqlx.GetContext(ctx, ds.writer(ctx), &encrypted, `SELECT api_key FROM servicenow_integrations WHERE id = 1`)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ctxerr.Wrap(ctx, notFound("ServiceNowIntegration"))
	}
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "get servicenow api key")
	}
	apiKey, err := fleetcrypto.Decrypt(encrypted, ds.serverPrivateKey)
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "decrypt servicenow api key")
	}
	return string(apiKey), nil
}

func (ds *Datastore) SaveServiceNowAPIKey(ctx context.Context, apiKey string) error {
	encrypted, err := fleetcrypto.Encrypt([]byte(apiKey), ds.serverPrivateKey)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "encrypt servicenow api key")
	}
	_, err = ds.writer(ctx).ExecContext(ctx, `
		INSERT INTO servicenow_integrations (id, api_key) VALUES (1, ?)
		ON DUPLICATE KEY UPDATE api_key = VALUES(api_key)`, encrypted)
	return ctxerr.Wrap(ctx, err, "save servicenow api key")
}

func (ds *Datastore) DeleteServiceNowIntegration(ctx context.Context) error {
	_, err := ds.writer(ctx).ExecContext(ctx, `DELETE FROM servicenow_integrations WHERE id = 1`)
	return ctxerr.Wrap(ctx, err, "delete servicenow integration")
}

func (ds *Datastore) SaveServiceNowHost(ctx context.Context, hostID uint, externalID string, checksum []byte, syncedAt time.Time) error {
	// A different external_id means ServiceNow gave the host a new computer
	// record (its old one was deleted), which has none of the host's software.
	// Clearing the software sync time makes the next run send all of it.
	// Otherwise the host waits until its software changes. That line comes
	// before external_id is assigned because MySQL assigns in order, and the
	// comparison needs the old value.
	_, err := ds.writer(ctx).ExecContext(ctx, `
		INSERT INTO servicenow_hosts (host_id, external_id, host_data_checksum, host_data_synced_at)
		VALUES (?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE
			host_software_synced_at = IF(external_id = VALUES(external_id), host_software_synced_at, NULL),
			external_id = VALUES(external_id),
			host_data_checksum = VALUES(host_data_checksum),
			host_data_synced_at = VALUES(host_data_synced_at)`,
		hostID, externalID, checksum, syncedAt)
	return ctxerr.Wrap(ctx, err, "save servicenow host")
}

func (ds *Datastore) ServiceNowSyncStatus(ctx context.Context) (*fleet.ServiceNowSyncStatus, error) {
	var status fleet.ServiceNowSyncStatus
	// Read from the primary: a stale state would record the failure activity twice.
	err := sqlx.GetContext(ctx, ds.writer(ctx), &status, `
		SELECT url, state, error_message, last_synced_at,
			EXISTS (SELECT 1 FROM servicenow_hosts) AS has_synced_hosts
		FROM servicenow_integrations
		WHERE id = 1`)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ctxerr.Wrap(ctx, notFound("ServiceNowIntegration"))
	}
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get servicenow sync status")
	}
	return &status, nil
}

func (ds *Datastore) DeleteServiceNowHosts(ctx context.Context) error {
	// In batches, because the table has a row per host.
	const batchSize = 10_000
	for {
		res, err := ds.writer(ctx).ExecContext(ctx, `DELETE FROM servicenow_hosts LIMIT ?`, batchSize)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "delete servicenow hosts")
		}
		if deleted, _ := res.RowsAffected(); deleted < batchSize {
			return nil
		}
	}
}

func (ds *Datastore) SetServiceNowSyncURL(ctx context.Context, url string) error {
	// The state, error and last sync time describe syncs to the previous URL,
	// so they start over with the new one.
	_, err := ds.writer(ctx).ExecContext(ctx, `
		UPDATE servicenow_integrations
		SET url = ?, state = ?, error_message = NULL, last_synced_at = NULL
		WHERE id = 1`,
		url, fleet.ServiceNowStateSyncing)
	return ctxerr.Wrap(ctx, err, "set servicenow sync url")
}

func (ds *Datastore) SetServiceNowSyncResult(ctx context.Context, state fleet.ServiceNowState, errorMessage string, at time.Time) error {
	// last_synced_at is the last successful sync, so a failure keeps it.
	var syncedAt *time.Time
	if state == fleet.ServiceNowStateSyncing {
		syncedAt = &at
	}
	_, err := ds.writer(ctx).ExecContext(ctx, `
		UPDATE servicenow_integrations
		SET state = ?, error_message = NULLIF(?, ''), last_synced_at = COALESCE(?, last_synced_at)
		WHERE id = 1`,
		state, errorMessage, syncedAt)
	return ctxerr.Wrap(ctx, err, "set servicenow sync result")
}

func (ds *Datastore) ListServiceNowHostVitals(ctx context.Context, afterID uint, limit int) ([]*fleet.ServiceNowHostVitals, error) {
	platforms := append([]string{"darwin", "windows"}, fleet.HostLinuxOSs...)
	// The IdP username is the one Get host returns as end_users[0].idp_username.
	stmt, args, err := sqlx.In(`
		SELECT
			h.id, h.uuid, h.hostname, h.computer_name, h.hardware_serial, h.hardware_model,
			h.platform, h.os_version, h.primary_ip, h.primary_mac, h.cpu_brand, h.memory,
			COALESCE(hd.gigs_total_disk_space, 0) AS gigs_total_disk_space,
			COALESCE(hst.seen_time, h.created_at) AS seen_time,
			COALESCE(h.detail_updated_at, h.created_at) AS detail_updated_at,
			hu.software_updated_at,
			COALESCE(su.user_name, (
				SELECT MAX(he.email) FROM host_emails he
				WHERE he.host_id = h.id AND he.source IN (?)
			)) AS idp_username,
			sh.external_id, sh.host_data_checksum, sh.host_data_synced_at,
			sh.host_software_checksum, sh.host_software_synced_at
		FROM hosts h
		LEFT JOIN host_disks hd ON hd.host_id = h.id
		LEFT JOIN host_seen_times hst ON hst.host_id = h.id
		LEFT JOIN host_updates hu ON hu.host_id = h.id
		LEFT JOIN host_scim_user hsu ON hsu.host_id = h.id
		LEFT JOIN scim_users su ON su.id = hsu.scim_user_id
		LEFT JOIN servicenow_hosts sh ON sh.host_id = h.id
		WHERE h.id > ? AND h.platform IN (?)
		ORDER BY h.id
		LIMIT ?`,
		[]string{fleet.DeviceMappingMDMIdpAccounts, fleet.DeviceMappingIDP, fleet.DeviceMappingEntraJoin},
		afterID, platforms, limit)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build list servicenow host vitals")
	}
	var hosts []*fleet.ServiceNowHostVitals
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &hosts, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list servicenow host vitals")
	}
	return hosts, nil
}

func (ds *Datastore) ListServiceNowLinkedHosts(ctx context.Context, externalIDs []string) ([]*fleet.ServiceNowLinkedHost, error) {
	if len(externalIDs) == 0 {
		return nil, nil
	}
	// The join leaves out a row whose host is gone: a host deleted while its
	// write was in flight gets its row saved again afterwards.
	stmt, args, err := sqlx.In(`
		SELECT sh.host_id, sh.external_id
		FROM servicenow_hosts sh
		JOIN hosts h ON h.id = sh.host_id
		WHERE sh.external_id IN (?)`, externalIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build list servicenow linked hosts")
	}
	var linked []*fleet.ServiceNowLinkedHost
	// Read from the primary: a host linked earlier in the same sync must be seen here.
	if err := sqlx.SelectContext(ctx, ds.writer(ctx), &linked, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list servicenow linked hosts")
	}
	return linked, nil
}

func (ds *Datastore) ListServiceNowHostSoftware(ctx context.Context, hostIDs []uint) ([]*fleet.ServiceNowHostSoftware, error) {
	if len(hostIDs) == 0 {
		return nil, nil
	}
	stmt, args, err := sqlx.In(`
		SELECT
			hs.host_id, s.name, s.version, s.vendor,
			COALESCE(s.bundle_identifier, '') AS bundle_identifier,
			hs.last_opened_at, hs.last_installed_at, hsip.installed_path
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

func (ds *Datastore) SaveServiceNowHostSoftware(ctx context.Context, hostID uint, checksum []byte, syncedAt time.Time) error {
	_, err := ds.writer(ctx).ExecContext(ctx, `
		UPDATE servicenow_hosts SET host_software_checksum = ?, host_software_synced_at = ? WHERE host_id = ?`,
		checksum, syncedAt, hostID)
	return ctxerr.Wrap(ctx, err, "save servicenow host software")
}
