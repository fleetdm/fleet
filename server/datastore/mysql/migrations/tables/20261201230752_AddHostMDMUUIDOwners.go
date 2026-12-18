package tables

import (
	"database/sql"
	"fmt"
	"strconv"
	"strings"
)

func init() {
	MigrationClient.AddMigration("Record which host owns the Windows MDM state of each hardware UUID", Up_20261201230752, Down_20261201230752)
}

// Up_20261125230914 adds the record of which host owns a hardware UUID's MDM state, and gives every UUID linked to a Windows MDM
// enrollment an owner. Among Windows hosts sharing the UUID, it prefers the one MDM-enrolled, then recorded as enrolled in Fleet,
// then whose osquery host identifier is the UUID, then the newest. Without the Fleet preference, that is the host the Windows
// profile reconciler used before this table existed.
func Up_20261201230752(tx *sql.Tx) error {
	if _, err := tx.Exec(`
		CREATE TABLE IF NOT EXISTS host_mdm_uuid_owners (
			host_uuid    varchar(255) COLLATE utf8mb4_unicode_ci NOT NULL,
			mdm_platform enum('apple','windows','android') COLLATE utf8mb4_unicode_ci NOT NULL,
			host_id      int unsigned NOT NULL,
			claimed_at   datetime(6) NOT NULL DEFAULT CURRENT_TIMESTAMP(6),
			claimed_by   enum('migration','windows_enrollment','windows_link') COLLATE utf8mb4_unicode_ci NOT NULL,
			PRIMARY KEY (host_uuid, mdm_platform),
			UNIQUE KEY idx_host_mdm_uuid_owners_host_id (host_id)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`); err != nil {
		return fmt.Errorf("creating host_mdm_uuid_owners: %w", err)
	}

	hostsUUIDIndexHint := hostsUUIDIndexHint20261201230752(tx)

	// Driven from the enrollments so it never scans hosts. UUIDs compare case-insensitively, as hosts.uuid does. A per-UUID LATERAL
	// pick rather than a window function, whose sort of every row by UUID spills to disk on large deployments.
	res, err := tx.Exec(`
		INSERT INTO host_mdm_uuid_owners (host_uuid, mdm_platform, host_id, claimed_by)
		SELECT owner.uuid, 'windows', owner.id, 'migration'
		FROM (SELECT DISTINCT host_uuid FROM mdm_windows_enrollments WHERE host_uuid <> '') e
		JOIN LATERAL (
			SELECT h.uuid, h.id
			FROM hosts h ` + hostsUUIDIndexHint + `
			LEFT JOIN host_mdm hm ON hm.host_id = h.id
			LEFT JOIN mobile_device_management_solutions mdms ON mdms.id = hm.mdm_id
			WHERE h.uuid = e.host_uuid AND h.platform = 'windows'
			ORDER BY
				COALESCE(hm.enrolled, 0) DESC,
				COALESCE(mdms.name = 'Fleet', 0) DESC,
				COALESCE(h.osquery_host_id = h.uuid, 0) DESC,
				h.id DESC
			LIMIT 1
		) owner ON TRUE
		ON DUPLICATE KEY UPDATE host_id = host_mdm_uuid_owners.host_id`)
	if err != nil {
		return fmt.Errorf("backfilling windows owners in host_mdm_uuid_owners: %w", err)
	}
	if n, err := res.RowsAffected(); err == nil && n > 0 {
		logger.Info.Printf("Recorded the Windows MDM host of %d hardware UUIDs.\n", n)
	}

	shared, err := listWindowsHostsSharingOwnedUUID20261125230914(tx, hostsUUIDIndexHint)
	if err != nil {
		return err
	}
	for _, s := range shared {
		otherIDs := make([]string, 0, len(s.otherIDs))
		for _, id := range s.otherIDs {
			otherIDs = append(otherIDs, strconv.FormatUint(uint64(id), 10))
		}
		logger.Warn.Printf("Windows hosts %s and %d share hardware UUID %s. Fleet now treats host %d as the device's MDM host; "+
			"delete the hosts that are stale.\n", strings.Join(otherIDs, ","), s.ownerID, s.hostUUID, s.ownerID)
	}
	return nil
}

type windowsSharedUUID20261125230914 struct {
	hostUUID string
	ownerID  uint
	otherIDs []uint
}

// MySQL rejects a hint naming a missing index, and some deployments lack idx_hosts_uuid.
func hostsUUIDIndexHint20261201230752(tx *sql.Tx) string {
	if indexExistsTx(tx, "hosts", "idx_hosts_uuid") {
		return "FORCE INDEX (idx_hosts_uuid)"
	}
	return ""
}

func listWindowsHostsSharingOwnedUUID20261125230914(tx *sql.Tx, hostsUUIDIndexHint string) ([]windowsSharedUUID20261125230914, error) {
	rows, err := tx.Query(`
		SELECT o.host_uuid, o.host_id, h.id
		FROM host_mdm_uuid_owners o
		JOIN hosts h ` + hostsUUIDIndexHint + ` ON h.uuid = o.host_uuid AND h.platform = 'windows' AND h.id <> o.host_id
		WHERE o.mdm_platform = 'windows'
		ORDER BY o.host_uuid, h.id`)
	if err != nil {
		return nil, fmt.Errorf("listing windows hosts sharing an owned uuid: %w", err)
	}
	defer rows.Close()
	shared := make([]windowsSharedUUID20261125230914, 0)
	for rows.Next() {
		var hostUUID string
		var ownerID, otherID uint
		if err := rows.Scan(&hostUUID, &ownerID, &otherID); err != nil {
			return nil, fmt.Errorf("scanning windows hosts sharing an owned uuid: %w", err)
		}
		if n := len(shared); n > 0 && shared[n-1].hostUUID == hostUUID {
			shared[n-1].otherIDs = append(shared[n-1].otherIDs, otherID)
			continue
		}
		shared = append(shared, windowsSharedUUID20261125230914{hostUUID: hostUUID, ownerID: ownerID, otherIDs: []uint{otherID}})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterating windows hosts sharing an owned uuid: %w", err)
	}
	return shared, nil
}

func Down_20261201230752(tx *sql.Tx) error {
	return nil
}
