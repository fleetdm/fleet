package fleet

import "time"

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
}

// ServiceNowHost is a host's vitals for its ServiceNow computer record,
// together with what Fleet last sent for it.
type ServiceNowHost struct {
	ID                 uint       `db:"id"`
	UUID               string     `db:"uuid"`
	Hostname           string     `db:"hostname"`
	ComputerName       string     `db:"computer_name"`
	HardwareSerial     string     `db:"hardware_serial"`
	HardwareVendor     string     `db:"hardware_vendor"`
	HardwareModel      string     `db:"hardware_model"`
	Platform           string     `db:"platform"`
	OSVersion          string     `db:"os_version"`
	PrimaryIP          string     `db:"primary_ip"`
	PrimaryMac         string     `db:"primary_mac"`
	CPUBrand           string     `db:"cpu_brand"`
	Memory             int64      `db:"memory"`
	GigsTotalDiskSpace float64    `db:"gigs_total_disk_space"`
	SeenTime           time.Time  `db:"seen_time"`
	DetailUpdatedAt    time.Time  `db:"detail_updated_at"`
	SoftwareUpdatedAt  *time.Time `db:"software_updated_at"`
	IdPUserID          *string    `db:"idp_user_id"`
	Department         *string    `db:"department"`
	CustomEmail        *string    `db:"custom_email"`
	ChromeEmail        *string    `db:"chrome_email"`

	ExternalID       *string    `db:"external_id"`
	Checksum         []byte     `db:"checksum"`
	SoftwareChecksum []byte     `db:"software_checksum"`
	SyncedAt         *time.Time `db:"synced_at"`
	// SoftwareAsOf is the SoftwareUpdatedAt of the inventory last sent.
	SoftwareAsOf *time.Time `db:"software_as_of"`
}

type ServiceNowHostSoftware struct {
	HostID           uint       `db:"host_id"`
	Name             string     `db:"name"`
	Version          string     `db:"version"`
	Vendor           string     `db:"vendor"`
	BundleIdentifier string     `db:"bundle_identifier"`
	LastOpenedAt     *time.Time `db:"last_opened_at"`
	InstalledPath    *string    `db:"installed_path"`
	TeamIdentifier   *string    `db:"team_identifier"`
}

// ServiceNowLinkedHost is a host that Fleet already wrote to a ServiceNow CI.
type ServiceNowLinkedHost struct {
	HostID         uint      `db:"host_id"`
	ExternalID     string    `db:"external_id"`
	HardwareSerial string    `db:"hardware_serial"`
	SeenTime       time.Time `db:"seen_time"`
}
