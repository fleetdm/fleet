package fleet

import "time"

type ServiceNowHost struct {
	HostID             uint       `db:"host_id"`
	ExternalID         string     `db:"external_id"`
	Checksum           []byte     `db:"checksum"`
	SoftwareChecksum   []byte     `db:"software_checksum"`
	SyncedAt           *time.Time `db:"synced_at"`
	SoftwareReportedAt *time.Time `db:"software_reported_at"`
}
