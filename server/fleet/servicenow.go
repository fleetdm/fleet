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

type ServiceNowState string

const (
	ServiceNowStateSyncing ServiceNowState = "syncing"
	ServiceNowStateFailing ServiceNowState = "failing"
)

type ServiceNowSyncStatus struct {
	URL          string          `db:"url"`
	State        ServiceNowState `db:"state"`
	ErrorMessage *string         `db:"error_message"`
	LastSyncedAt *time.Time      `db:"last_synced_at"`
	// HasSyncedHosts tells bad records from an instance that refuses everything.
	HasSyncedHosts bool `db:"has_synced_hosts"`
}

type ServiceNowHostVitals struct {
	ID                 uint      `db:"id"`
	UUID               string    `db:"uuid"`
	Hostname           string    `db:"hostname"`
	ComputerName       string    `db:"computer_name"`
	HardwareSerial     string    `db:"hardware_serial"`
	HardwareModel      string    `db:"hardware_model"`
	Platform           string    `db:"platform"`
	OSVersion          string    `db:"os_version"`
	PrimaryIP          string    `db:"primary_ip"`
	PrimaryMac         string    `db:"primary_mac"`
	CPUBrand           string    `db:"cpu_brand"`
	Memory             int64     `db:"memory"`
	GigsTotalDiskSpace float64   `db:"gigs_total_disk_space"`
	SeenTime           time.Time `db:"seen_time"`
	IdPUsername        *string   `db:"idp_username"`

	ExternalID *string    `db:"external_id"`
	Checksum   []byte     `db:"host_data_checksum"`
	SyncedAt   *time.Time `db:"host_data_synced_at"`
}

type ServiceNowLinkedHost struct {
	HostID         uint      `db:"host_id"`
	ExternalID     string    `db:"external_id"`
	HardwareSerial string    `db:"hardware_serial"`
	SeenTime       time.Time `db:"seen_time"`
}
