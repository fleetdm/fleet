package fleet

import "time"

type ServiceNowHost struct {
	HostID           uint       `db:"host_id"`
	ExternalID       string     `db:"external_id"`
	DataChecksum     []byte     `db:"host_data_checksum"`
	SoftwareChecksum []byte     `db:"host_software_checksum"`
	DataSyncedAt     *time.Time `db:"host_data_synced_at"`
	SoftwareSyncedAt *time.Time `db:"host_software_synced_at"`
}
