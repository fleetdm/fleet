package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Add tables that store each distinct chart host set once", Up_20261209224406, Down_20261209224406)
}

func Up_20261209224406(tx *sql.Tx) error {
	// Each distinct host set of a snapshot chart dataset, once, keyed by the SHA-256 of host_bitmap. referenced_at is
	// written by the chart code, not by MySQL: the cleanup of unreferenced sets depends on it.
	if _, err := tx.Exec(`
		CREATE TABLE IF NOT EXISTS host_scd_sets (
			dataset       varchar(50) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci NOT NULL,
			set_key       binary(32) NOT NULL,
			host_bitmap   mediumblob NOT NULL,
			encoding_type tinyint NOT NULL DEFAULT 1,
			referenced_at datetime(6) NOT NULL,
			PRIMARY KEY (dataset, set_key),
			KEY idx_referenced_at (referenced_at)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
	`); err != nil {
		return fmt.Errorf("create host_scd_sets: %w", err)
	}

	// The history of a snapshot dataset: an entity had the set set_key over [valid_from, valid_to). Columns and the
	// valid_to index match host_scd_data, whose rows of snapshot datasets these replace.
	if _, err := tx.Exec(`
		CREATE TABLE IF NOT EXISTS host_scd_refs (
			dataset    varchar(50) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci NOT NULL,
			entity_id  varchar(100) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci NOT NULL DEFAULT '',
			valid_from datetime NOT NULL,
			valid_to   datetime NOT NULL DEFAULT '9999-12-31 00:00:00',
			set_key    binary(32) NOT NULL,
			PRIMARY KEY (dataset, entity_id, valid_from),
			KEY idx_valid_to_dataset (valid_to, dataset, entity_id),
			KEY idx_dataset_set_key (dataset, set_key)
		) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci
	`); err != nil {
		return fmt.Errorf("create host_scd_refs: %w", err)
	}
	return nil
}

func Down_20261209224406(tx *sql.Tx) error {
	return nil
}
