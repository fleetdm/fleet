package tables

import (
	"database/sql"
	"fmt"
)

func init() {
	MigrationClient.AddMigration("Add crypto health scans table", Up_20261207185456, Down_20261207185456)
}

func Up_20261207185456(tx *sql.Tx) error {
	_, err := tx.Exec(`
CREATE TABLE IF NOT EXISTS crypto_health_scans (
    id INT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    grade VARCHAR(2) NOT NULL,
    total_hosts INT NOT NULL DEFAULT 0,
    total_certs INT NOT NULL DEFAULT 0,
    expired INT NOT NULL DEFAULT 0,
    expiring_soon_30 INT NOT NULL DEFAULT 0,
    expiring_soon_90 INT NOT NULL DEFAULT 0,
    weak_algorithm INT NOT NULL DEFAULT 0,
    weak_key INT NOT NULL DEFAULT 0,
    self_signed INT NOT NULL DEFAULT 0,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci`)
	if err != nil {
		return fmt.Errorf("creating crypto_health_scans table: %w", err)
	}
	return nil
}

func Down_20261207185456(tx *sql.Tx) error {
	return nil
}
