package fleet

import (
	"crypto/md5" //nolint:gosec // This hash is used as a DB optimization for software row lookup, not security
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/fleetdm/fleet/v4/pkg/str"
	"github.com/fleetdm/fleet/v4/server/ptr"
)

const (
	SoftwareVendorMaxLengthFmt = "%.111s..."
	SoftwareFieldSeparator     = "\u0000"

	//
	// The following length values must be kept in sync with the DB column definitions.
	//

	SoftwareNameMaxLength             = 255
	SoftwareCategoryNameMaxLength     = 255
	SoftwareVersionMaxLength          = 255
	SoftwareSourceMaxLength           = 64
	SoftwareBundleIdentifierMaxLength = 255
	SoftwareExtensionIDMaxLength      = 255
	SoftwareExtensionForMaxLength     = 255

	SoftwareReleaseMaxLength = 64
	SoftwareVendorMaxLength  = 114
	SoftwareArchMaxLength    = 16

	// SoftwareTeamIdentifierMaxLength is the max length for Apple's Team ID,
	// see https://developer.apple.com/help/account/manage-your-team/locate-your-team-id
	SoftwareTeamIdentifierMaxLength = 10

	SoftwareTitleDisplayNameMaxLength = 255

	// UpgradeCode is a GUID, only uses hexadecimal digits, hyphens, curly braces, all ASCII, so 1char
	// == 1rune –> 38chars
	UpgradeCodeExpectedLength = 38

	// softwareLastOpenedAtNeverEpoch is a sentinel Unix epoch (in seconds) that
	// some macOS apps report for software that was never opened. It corresponds
	// to 1980-01-01 00:00:00 UTC (the DOS/FAT epoch). Together with non-positive
	// values such as -1.0, it indicates the app was never opened.
	softwareLastOpenedAtNeverEpoch = 315532800
)

type Vulnerabilities []CVE

// isLastOpenedAtSupported returns true if the software source supports the last_opened_at field.
func isLastOpenedAtSupported(source string) bool {
	switch source {
	case "apps", "programs", "deb_packages", "rpm_packages":
		return true
	default:
		return false
	}
}

// marshalLastOpenedAt returns the appropriate value for last_opened_at JSON marshaling.
// Returns nil to omit the field for unsupported sources, "" for supported sources with nil,
// or the actual timestamp for supported sources with a value.
func marshalLastOpenedAt(source string, lastOpenedAt *time.Time) any {
	if !isLastOpenedAtSupported(source) {
		return nil
	}
	if lastOpenedAt == nil {
		return ""
	}
	return lastOpenedAt
}

func marshalLastInstalledAt(lastInstalledAt *time.Time) any {
	if lastInstalledAt == nil {
		return ""
	}
	return lastInstalledAt
}

// unmarshalLastOpenedAt also reads last_installed_at, which uses the same "" for an unknown time.
func unmarshalLastOpenedAt(data json.RawMessage) (*time.Time, error) {
	if len(data) == 0 || string(data) == "null" || string(data) == `""` {
		return nil, nil
	}
	var t time.Time
	if err := json.Unmarshal(data, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

// Software is a named and versioned piece of software installed on a device.
type Software struct {
	ID uint `json:"id" db:"id"`
	// Name is the reported name.
	Name string `json:"name" db:"name"`
	// Version is reported version.
	Version string `json:"version" db:"version"`
	// BundleIdentifier is the CFBundleIdentifier label from the info properties
	BundleIdentifier string `json:"bundle_identifier,omitempty" db:"bundle_identifier"`
	// Source is the source of the data (osquery table name).
	Source string `json:"source" db:"source"`
	// ExtensionID is the browser extension id (from osquery chrome_extensions and firefox_addons),
	// the Adobe plugin bundle id (adobe_plugins), or the Go module path (go_binaries).
	ExtensionID string `json:"extension_id,omitempty" db:"extension_id"`
	// ExtensionFor is the host software that this software is an extension for
	ExtensionFor string `json:"extension_for" db:"extension_for"`
	// AITool is true when fleetd's ai_tools table reported this software. It is not part of the
	// software's identity (ToUniqueStr, ComputeRawChecksum), so the flag can be set on an existing row.
	// It's a Premium field: the service clears it on Free so it's omitted from responses.
	AITool *bool `json:"ai_tool,omitempty" db:"ai_tool"`

	// Release is the version of the OS this software was released on
	// (e.g. "30.el7" for a CentOS package), or the Go toolchain version for go_binaries
	// (e.g. "go1.26.1").
	Release string `json:"release,omitempty" db:"release"`
	// Vendor is the supplier of the software (e.g. "CentOS").
	Vendor string `json:"vendor" db:"vendor"`

	// TODO: Remove this as part of the clean up of https://github.com/fleetdm/fleet/pull/7297
	// DO NOT USE THIS, use 'Vendor' instead. We had to 'recreate' the vendor column because we
	// needed to make it wider - the old column was left and renamed to 'vendor_old'
	VendorOld string `json:"-" db:"vendor_old"`

	// Arch is the architecture of the software (e.g. "x86_64").
	Arch string `json:"arch,omitempty" db:"arch"`

	// GenerateCPE is the CPE23 string that corresponds to the current software
	GenerateCPE string `json:"generated_cpe" db:"generated_cpe"`

	// Vulnerabilities lists all found vulnerablities
	Vulnerabilities Vulnerabilities `json:"vulnerabilities"`
	// HostsCount indicates the number of hosts with that software, filled only
	// if explicitly requested.
	HostsCount int `json:"hosts_count,omitempty" db:"hosts_count"`
	// CountsUpdatedAt is the timestamp when the hosts count was last updated
	// for that software, filled only if hosts count is requested.
	CountsUpdatedAt time.Time `json:"-" db:"counts_updated_at"`
	// LastOpenedAt is the timestamp when that software was last opened on the
	// corresponding host. Only filled when the software list is requested for
	// a specific host (host_id is provided).
	LastOpenedAt *time.Time `json:"last_opened_at,omitempty" db:"last_opened_at"`
	// LastInstalledAt is only returned by host endpoints: software outside a host's
	// inventory has no install time.
	LastInstalledAt *time.Time `json:"-" db:"last_installed_at"`

	// TitleID is the ID of the associated software title, representing a unique combination of name
	// and source.
	TitleID *uint `json:"-" db:"title_id"`
	// NameSource indicates whether the name for this Software was changed during the migration to
	// Fleet 4.67.0
	NameSource string `json:"-" db:"name_source"`
	// Checksum is the unique checksum generated for this Software.
	Checksum string `json:"-" db:"checksum"`
	// TODO: should we create a separate type? Feels like this field shouldn't be here since it's
	// just used for VPP install verification.
	Installed bool `json:"-"`
	// IsKernel indicates if this software is a Linux kernel.
	IsKernel bool `json:"-"`
	// ApplicationID is the unique identifier for Android software. Equivalent to the BundleIdentifier on Apple software.
	ApplicationID *string `json:"application_id,omitempty" db:"application_id"`
	// UpgradeCode is a GUID representing a related set of Windows software products. See https://learn.microsoft.com/en-us/windows/win32/msi/upgradecode
	UpgradeCode *string `json:"upgrade_code,omitempty" db:"upgrade_code"`

	SoftwareMetadata

	DisplayName string `json:"display_name"`
}

// SoftwareMetadata holds per-software data stored in the software_metadata table. It is written
// when the software row is created.
type SoftwareMetadata struct {
	// Epoch is the RPM package epoch, only set when greater than 0. It is part of the software's
	// identity (ToUniqueStr and the checksum), so every host linked to a row reported its epoch.
	Epoch *uint32 `json:"-" db:"epoch"`
}

// epochIdentity returns the epoch as it appears in the software's identity, or "" for software
// without one. Epoch 0 is the same as no epoch, so it keeps the identity of software without one.
func (m SoftwareMetadata) epochIdentity() string {
	if m.Epoch == nil || *m.Epoch == 0 {
		return ""
	}
	return "epoch:" + strconv.FormatUint(uint64(*m.Epoch), 10)
}

func (Software) AuthzType() string {
	return "software"
}

// marshalExtensionID hides the Go module path stored in extension_id for go_binaries: it
// exists only for vulnerability detection, which reads it from the database.
func marshalExtensionID(source, extensionID string) string {
	if source == "go_binaries" {
		return ""
	}
	return extensionID
}

func (s *Software) MarshalJSON() ([]byte, error) {
	type Alias Software
	return json.Marshal(&struct {
		*Alias
		LastOpenedAt any    `json:"last_opened_at,omitempty"`
		ExtensionID  string `json:"extension_id,omitempty"`
	}{
		Alias:        (*Alias)(s),
		LastOpenedAt: marshalLastOpenedAt(s.Source, s.LastOpenedAt),
		ExtensionID:  marshalExtensionID(s.Source, s.ExtensionID),
	})
}

// UnmarshalJSON implements custom JSON unmarshaling for Software to handle
// the potential empty string in last_opened_at.
func (s *Software) UnmarshalJSON(b []byte) error {
	type Alias Software
	aux := &struct {
		*Alias
		LastOpenedAt json.RawMessage `json:"last_opened_at"`
	}{
		Alias: (*Alias)(s),
	}
	if err := json.Unmarshal(b, &aux); err != nil {
		return err
	}
	var err error
	s.LastOpenedAt, err = unmarshalLastOpenedAt(aux.LastOpenedAt)
	return err
}

// softwareSourcesWithDisplayOnlyVendor are the sources whose vendor is shown but isn't part of the
// software's identity. Their vendor was always empty before it was collected, so leaving it out of
// the identity keeps the checksums of existing rows, and hosts that report a different vendor for
// the same software share its row. For every other source, the vendor stays part of the identity
// so existing rows keep their checksums.
var softwareSourcesWithDisplayOnlyVendor = map[string]struct{}{
	"apps":                {},
	"safari_extensions":   {},
	"npm_packages":        {},
	"python_packages":     {},
	"chocolatey_packages": {},
	"chrome_extensions":   {},
	"firefox_addons":      {},
	"deb_packages":        {},
	"pacman_packages":     {},
}

// SoftwareVendorIsDisplayOnly reports whether the vendor of software from source is display data
// only: it isn't part of the software's identity and isn't used to match vulnerabilities.
func SoftwareVendorIsDisplayOnly(source string) bool {
	_, ok := softwareSourcesWithDisplayOnlyVendor[source]
	return ok
}

// identityVendor is the vendor as part of the software's identity.
func (s Software) identityVendor() string {
	if SoftwareVendorIsDisplayOnly(s.Source) {
		return ""
	}
	return s.Vendor
}

// ToUniqueStr creates a unique string representation of the software
func (s Software) ToUniqueStr() string {
	ss := []string{s.Name, s.Version, s.Source, s.BundleIdentifier}
	// Release, Vendor and Arch fields were added on a migration,
	// thus we only include them in the string if at least one of them is defined.
	vendor := s.identityVendor()
	if s.Release != "" || vendor != "" || s.Arch != "" {
		ss = append(ss, s.Release, vendor, s.Arch)
	}
	// ExtensionID and ExtensionFor were added in a single migration, so they are only included if they exist.
	// This way a blank ExtensionID/ExtensionFor matches the pre-migration unique string.
	if s.ExtensionID != "" || s.ExtensionFor != "" {
		ss = append(ss, s.ExtensionID, s.ExtensionFor)
	}
	if s.ApplicationID != nil && *s.ApplicationID != "" {
		ss = append(ss, *s.ApplicationID)
	}
	// if identical software comes in with a newly non-empty or changed upgrade code, it will be
	// considered Software unique from its nil/empty ugprade coded predecessor
	if s.UpgradeCode != nil && *s.UpgradeCode != "" {
		ss = append(ss, *s.UpgradeCode)
	}
	if epoch := s.epochIdentity(); epoch != "" {
		ss = append(ss, epoch)
	}
	return strings.Join(ss, SoftwareFieldSeparator)
}

// ComputeRawChecksum computes the checksum for a software entry.
//
// This is the SOLE source of truth for the software checksum. The checksum is
// stored on insert from this value and is never recomputed in SQL during normal
// operation. Do not add a parallel SQL implementation of this calculation: a
// SQL formula that drifts from this one (e.g. a different field order) silently
// produces a different checksum for identical software, which orphans existing
// rows and creates duplicate software entries.
func (s Software) ComputeRawChecksum() ([]byte, error) {
	h := md5.New() //nolint:gosec // This hash is used as a DB optimization for software row lookup, not security
	cols := []string{s.Version, s.Source, s.BundleIdentifier, s.Release, s.Arch, s.identityVendor(), s.ExtensionFor, s.ExtensionID, s.Name}

	if s.ApplicationID != nil && *s.ApplicationID != "" {
		cols = append(cols, *s.ApplicationID)
	}

	// though possible for a Windows software to have the empty string upgrade code, would provide no
	// additional signal of uniqueness, so omit
	if s.UpgradeCode != nil && *s.UpgradeCode != "" {
		cols = append(cols, *s.UpgradeCode)
	}

	_, err := fmt.Fprint(h, strings.Join(cols, "\x00"))
	if err != nil {
		return nil, err
	}
	sum := h.Sum(nil)

	// The epoch is reported by the host and changes vulnerability matching, so it is part of the
	// identity: a host reporting a different epoch can't change what other hosts are matched with.
	// It is hashed with the checksum of the other fields, in hex, instead of joined as one more
	// field. What is hashed then has no NUL, while software without an epoch always hashes
	// several, so that software can't have the checksum of software with an epoch, whatever its
	// fields contain.
	if epoch := s.epochIdentity(); epoch != "" {
		withEpoch := md5.Sum([]byte(hex.EncodeToString(sum) + epoch)) //nolint:gosec // see above
		sum = withEpoch[:]
	}
	return sum, nil
}

// SoftwareLite is a lightweight subset of Software, useful for exposing minimal information from a full Software record
type SoftwareLite struct {
	ID      uint   `json:"id" db:"id"`
	Name    string `json:"name" db:"name"`
	Version string `json:"version" db:"version"`
}

type VulnerableSoftware struct {
	ID                uint    `json:"id" db:"id"`
	Name              string  `json:"name" db:"name"`
	Version           string  `json:"version" db:"version"`
	Source            string  `json:"source" db:"source"`
	Release           string  `json:"release,omitempty" db:"release"`
	ExtensionFor      string  `json:"extension_for" db:"extension_for"`
	GenerateCPE       string  `json:"generated_cpe" db:"generated_cpe"`
	HostsCount        int     `json:"hosts_count,omitempty" db:"hosts_count"`
	ResolvedInVersion *string `json:"resolved_in_version" db:"resolved_in_version"`
}

type VulnSoftwareFilter struct {
	HostID *uint
	Name   string // LIKE filter
	// Sources restricts the results to these sources, or to every source when empty. Package
	// scanners set it so a binary that happens to share a distro package's name is never
	// compared as one.
	Sources     []string
	KernelsOnly bool // filter to kernel packages only (for RHEL goval-dictionary scanning)
}

// Validate reports whether the filter is well formed.
func (f VulnSoftwareFilter) Validate() error {
	return ValidateSoftwareSources(f.Sources)
}

// ValidateSoftwareSources checks that a list of software sources is well formed: no empty
// entry, and no source listed twice. An empty list is valid and means "every source".
func ValidateSoftwareSources(sources []string) error {
	seen := make(map[string]struct{}, len(sources))
	for _, source := range sources {
		if source == "" {
			return errors.New("empty software source")
		}
		if _, ok := seen[source]; ok {
			return fmt.Errorf("duplicate software source %q", source)
		}
		seen[source] = struct{}{}
	}
	return nil
}

type SliceString []string

func (c *SliceString) Scan(v interface{}) error {
	if tv, ok := v.([]byte); ok {
		return json.Unmarshal(tv, c)
	}
	return errors.New("unsupported type")
}

func (c SliceString) Value() (driver.Value, error) {
	if c == nil {
		return nil, nil
	}
	return json.Marshal(c)
}

// SoftwareVersion is an abstraction over the `software` table to support the
// software titles APIs
type SoftwareVersion struct {
	ID uint `db:"id" json:"id"`
	// Version is the version string we grab for this specific software.
	Version string `db:"version" json:"version"`
	// Release is the software's release; see Software.Release.
	Release string `db:"release" json:"release,omitempty"`
	// Vulnerabilities is the list of CVE names for vulnerabilities found for this version.
	Vulnerabilities *SliceString `db:"vulnerabilities" json:"vulnerabilities"`
	// HostsCount is the number of hosts that use this software version.
	HostsCount *uint `db:"hosts_count" json:"hosts_count,omitempty"`

	// TitleID is used only as an auxiliary field and it's not part of the
	// JSON response.
	TitleID uint `db:"title_id" json:"-"`
	// Vendor and VendorHostsCount pick the title's vendor. They're not part of the JSON response.
	Vendor           string `db:"vendor" json:"-"`
	VendorHostsCount uint   `db:"vendor_hosts_count" json:"-"`
}

// TitleVendor returns the vendor of the version installed on the most hosts. On a tie, the most
// recently added version (the highest ID) wins. It returns "" when no version has hosts.
func TitleVendor(versions []SoftwareVersion) string {
	var best *SoftwareVersion
	for i := range versions {
		v := &versions[i]
		if v.VendorHostsCount == 0 {
			continue
		}
		if best == nil || v.VendorHostsCount > best.VendorHostsCount ||
			(v.VendorHostsCount == best.VendorHostsCount && v.ID > best.ID) {
			best = v
		}
	}
	if best == nil {
		return ""
	}
	return best.Vendor
}

// SoftwareTitleSummary contains a lightweight subset of the fields of a SoftwareTitle that are
// useful for processing incoming software
// TODO - embed this in `SoftwareTitle` to reduce redundancy
type SoftwareTitleSummary struct {
	ID uint `json:"id" db:"id"`
	// Name is the name reported by osquery.
	Name string `json:"name" db:"name"`
	// Source is the source reported by osquery.
	Source string `json:"source" db:"source"`
	// ExtensionFor is the host software that this software is an extension for
	ExtensionFor string `json:"extension_for" db:"extension_for"`
	// UpgradeCode is a GUID representing a related set of Windows software products. See
	// https://learn.microsoft.com/en-us/windows/win32/msi/upgradecode
	UpgradeCode *string `json:"upgrade_code,omitempty" db:"upgrade_code"`
	// BundleIdentifier is used by Apple installers to uniquely identify
	// the software installed. It's surfaced in software_titles to match
	// with existing software entries.
	BundleIdentifier *string `json:"bundle_identifier,omitempty" db:"bundle_identifier"`
	// ApplicationID is used by Android apps to match with VPP app titles.
	ApplicationID *string `json:"application_id,omitempty" db:"application_id"`
}

// Configuration for auto-updates for a software title.
// Supported for VPP-apps only.
// Only applicable when viewing a title in the context of a team.
type SoftwareAutoUpdateConfig struct {
	// This is only applicable when viewing a title in the context of a team.
	AutoUpdateEnabled *bool `json:"auto_update_enabled,omitempty" db:"auto_update_enabled"`
	// AutoUpdateStartTime is the beginning of the maintenance window for the software title.
	// This is only applicable when viewing a title in the context of a team.
	AutoUpdateStartTime *string `json:"auto_update_window_start,omitempty" db:"auto_update_window_start"`
	// AutoUpdateEndTime is the end of the maintenance window for the software title.
	// If the end time is less than the start time, the window wraps to the next day.
	// This is only applicable when viewing a title in the context of a team.
	AutoUpdateEndTime *string `json:"auto_update_window_end,omitempty" db:"auto_update_window_end"`
}

type SoftwareAutoUpdateSchedule struct {
	TitleID      uint `json:"title_id" db:"title_id"`
	TeamID       uint `json:"fleet_id" db:"team_id"`
	VPPAppTeamID uint `json:"-" db:"vpp_app_team_id"`
	SoftwareAutoUpdateConfig
}

func (s SoftwareAutoUpdateSchedule) WindowIsValid() error {
	if s.AutoUpdateStartTime == nil || s.AutoUpdateEndTime == nil || *s.AutoUpdateStartTime == "" || *s.AutoUpdateEndTime == "" {
		return NewInvalidArgumentError("auto_update_window", "Start and end time must both be set")
	}
	startDuration, err := parseAutoUpdateHHMM(*s.AutoUpdateStartTime)
	if err != nil {
		return NewInvalidArgumentError("auto_update_window_start", "must be in HH:MM (24-hour) format")
	}
	endDuration, err := parseAutoUpdateHHMM(*s.AutoUpdateEndTime)
	if err != nil {
		return NewInvalidArgumentError("auto_update_window_end", "must be in HH:MM (24-hour) format")
	}
	// If end < start the window wraps past midnight.
	if endDuration.Before(startDuration) {
		endDuration = endDuration.Add(24 * time.Hour)
	}
	if endDuration.Sub(startDuration) < time.Hour {
		return NewInvalidArgumentError("auto_update_window", "The update window must be at least one hour long")
	}

	return nil
}

var autoUpdateHHMMPattern = regexp.MustCompile(`^\d{1,2}:\d{2}$`)

// parseAutoUpdateHHMM validates the 24-hour time shape and parses it. Unpadded hours
// ("1:00") are accepted because the cron reader (isTimezoneInWindow) tolerates them.
func parseAutoUpdateHHMM(s string) (time.Time, error) {
	if !autoUpdateHHMMPattern.MatchString(s) {
		return time.Time{}, errors.New("must be HH:MM")
	}
	return time.Parse("15:04", s)
}

type SoftwareAutoUpdateScheduleFilter struct {
	Enabled *bool
}

// FleetMaintainedVersion represents a cached version of a Fleet-maintained app.
type FleetMaintainedVersion struct {
	// ID is the ID of the software installer for this version.
	ID uint `json:"id" db:"id"`
	// Version is the version string.
	Version string `json:"version" db:"version"`
	// Filename is the installer filename for this version.
	Filename string `json:"filename" db:"filename"`
	// UploadedAt is when this version was added to the database.
	UploadedAt time.Time `json:"uploaded_at" db:"uploaded_at"`
}

// FMAAutoUpdateCandidate is the active installer for one (team, title) backed
// by a Fleet-maintained app. The auto-update cron uses it to decide whether to
// advance the active version among the team's cached versions.
type FMAAutoUpdateCandidate struct {
	// TeamID is nil for the no-team scope (the team_id column is NULL there).
	TeamID *uint `db:"team_id"`
	// TitleID is the software_titles.id.
	TitleID uint `db:"title_id"`
	// FleetMaintainedAppID is the fleet_maintained_apps.id backing this title,
	// used to hydrate the latest manifest and check the cache without a second
	// lookup.
	FleetMaintainedAppID uint `db:"fleet_maintained_app_id"`
	// InstallerID is the currently active software_installers.id.
	InstallerID uint `db:"installer_id"`
	// Version is the currently active version (for logging).
	Version string `db:"version"`
	// Slug is the Fleet-maintained app slug (for logging).
	Slug string `db:"slug"`
	// InstallScriptEdited and UninstallScriptEdited are the active installer's flags.
	InstallScriptEdited   bool `db:"install_script_edited"`
	UninstallScriptEdited bool `db:"uninstall_script_edited"`
}

// SoftwareTitle represents a title backed by the `software_titles` table.
type SoftwareTitle struct {
	ID uint `json:"id" db:"id"`
	// Name is the name reported by osquery.
	Name string `json:"name" db:"name"`
	// IconUrl is the URL for the software's icon, whether from VPP or via an uploaded override
	IconUrl *string `json:"icon_url" db:"icon_url"`
	// Source is the source reported by osquery.
	Source string `json:"source" db:"source"`
	// Vendor is the vendor of the title's version on the most hosts in the fleet being viewed.
	Vendor string `json:"vendor" db:"-"`
	// ExtensionFor is the host software that this software is an extension for
	ExtensionFor string `json:"extension_for" db:"extension_for"`
	// HostsCount is the number of hosts that use this software title.
	HostsCount uint `json:"hosts_count" db:"hosts_count"`
	// VesionsCount is the number of versions that have the same title.
	VersionsCount uint `json:"versions_count" db:"versions_count"`
	// Versions countains information about the versions that use this title.
	Versions []SoftwareVersion `json:"versions" db:"-"`
	// CountsUpdatedAt is the timestamp when the hosts count
	// was last updated for that software title
	CountsUpdatedAt *time.Time `json:"counts_updated_at" db:"counts_updated_at"`
	// SoftwareInstallersCount is 0 or 1, indicating if the software title has an
	// installer. This is an internal field for an optimization so that the extra
	// queries to fetch installer information is done only if necessary.
	SoftwareInstallersCount int `json:"-" db:"software_installers_count"`
	// VPPAppsCount is 0 or 1, indicating if the software title has a VPP app.
	// This is an internal field for an optimization so that the extra queries to
	// fetch app information is done only if necessary.
	VPPAppsCount int `json:"-" db:"vpp_apps_count"`
	// InHouseAppsCount is 0 or 1, indicating if the software title has
	// an in house app (.ipa) installer
	InHouseAppCount int `json:"-" db:"in_house_apps_count"`
	// Packages holds every package, first-added first; nil (marshals to null) when none.
	Packages []SoftwareInstaller `json:"packages" db:"-"`
	// AppStoreApps holds every App Store app version, first-added first, nil when there is none.
	AppStoreApps []*VPPAppStoreApp `json:"app_store_apps" db:"-"`
	// BundleIdentifier is used by Apple installers to uniquely identify
	// the software installed. It's surfaced in software_titles to match
	// with existing software entries.
	BundleIdentifier *string `json:"bundle_identifier,omitempty" db:"bundle_identifier"`
	// IsKernel indicates if the software title is a Linux kernel.
	IsKernel bool `json:"-" db:"is_kernel"`
	// ApplicationID is the unique identifier for Android software. Equivalent to the BundleIdentifier on Apple software.
	ApplicationID *string `json:"application_id,omitempty" db:"application_id"`
	// UpgradeCode is a GUID representing a related set of Windows software products. See
	// https://learn.microsoft.com/en-us/windows/win32/msi/upgradecode
	UpgradeCode *string `json:"upgrade_code,omitempty" db:"upgrade_code"`
	// DisplayName is an end-user friendly name.
	DisplayName string `json:"display_name" db:"display_name"`
	// AITool is true when any software row of this title is flagged as an AI tool. It's a Premium
	// field: the service clears it on Free so it's omitted from responses.
	AITool *bool `json:"ai_tool,omitempty" db:"-"`
	SoftwareAutoUpdateConfig
}

// This type is essentially the same as the above SoftwareTitle type. This type is for use when
// listing out SoftwareTitles; the above type is used when fetching them individually.
type SoftwareTitleListResult struct {
	ID uint `json:"id" db:"id"`
	// Name is the name reported by osquery.
	Name string `json:"name" db:"name"`
	// IconUrl is the URL for the software's icon, whether from VPP or via an uploaded override
	IconUrl *string `json:"icon_url" db:"-"`
	// Source is the source reported by osquery.
	Source string `json:"source" db:"source"`
	// Vendor is the vendor of the title's version on the most hosts in the fleet being viewed.
	Vendor string `json:"vendor" db:"-"`
	// ExtensionFor is the host software that this software is an extension for
	ExtensionFor string `json:"extension_for" db:"extension_for"`
	// HostsCount is the number of hosts that use this software title.
	HostsCount uint `json:"hosts_count" db:"hosts_count"`
	// VesionsCount is the number of versions that have the same title.
	VersionsCount uint `json:"versions_count" db:"versions_count"`
	// Versions countains information about the versions that use this title.
	Versions []SoftwareVersion `json:"versions" db:"-"`
	// CountsUpdatedAt is the timestamp when the hosts count
	// was last updated for that software title
	CountsUpdatedAt *time.Time `json:"-" db:"counts_updated_at"`

	// SoftwarePackage holds the first-added package for the setup experience software list, nil when none.
	SoftwarePackage *SoftwarePackageOrApp `json:"software_package,omitempty"`

	// Packages holds the trimmed per-package info, first-added first; nil (marshals to null) when none.
	Packages []SoftwarePackageListItem `json:"packages"`

	// AppStoreApp is only set when listing setup experience software, nil otherwise.
	AppStoreApp  *SoftwarePackageOrApp `json:"app_store_app,omitempty"`
	AppStoreApps []AppStoreAppListItem `json:"app_store_apps"`
	// BundleIdentifier is used by Apple installers to uniquely identify
	// the software installed. It's surfaced in software_titles to match
	// with existing software entries.
	BundleIdentifier *string `json:"bundle_identifier,omitempty" db:"bundle_identifier"`
	HashSHA256       *string `json:"hash_sha256,omitempty" db:"package_storage_id"`
	// ApplicationID is the unique identifier for Android software. Equivalent to the BundleIdentifier on Apple software.
	ApplicationID *string `json:"application_id,omitempty" db:"application_id"`
	// UpgradeCode is a GUID representing a related set of Windows software products. See
	// https://learn.microsoft.com/en-us/windows/win32/msi/upgradecode
	UpgradeCode *string `json:"upgrade_code,omitempty" db:"upgrade_code"`
	DisplayName string  `json:"display_name" db:"display_name"`
	// AITool is true when any software row of this title is flagged as an AI tool. It's a Premium
	// field: the service clears it on Free so it's omitted from responses.
	AITool *bool `json:"ai_tool,omitempty" db:"-"`
	SoftwareAutoUpdateConfig
}

// softwareTypeFilterSources maps every source accepted by the `source` filter to the `extension_for`
// values accepted for it.
// IMPORTANT: When updating this, also make sure to update SOFTWARE_TYPE_VARIANTS in frontend code.
var softwareTypeFilterSources = map[string][]string{
	"adobe_plugins":       nil,
	"ai_clis":             nil,
	"ai_skills":           nil,
	"android_apps":        nil,
	"apps":                nil,
	"chocolatey_packages": nil,
	"deb_packages":        nil,
	"go_binaries":         nil,
	"homebrew_packages":   nil,
	"ie_extensions":       nil,
	"ios_apps":            nil,
	"ipados_apps":         nil,
	"mcp_servers":         nil,
	"nix_packages":        nil,
	"npm_packages":        nil,
	"pacman_packages":     nil,
	"pkg_packages":        nil,
	"portage_packages":    nil,
	"programs":            nil,
	"ps1_packages":        nil,
	"py_packages":         nil,
	"python_packages":     nil,
	"rpm_packages":        nil,
	"safari_extensions":   nil,
	"sh_packages":         nil,
	"tgz_packages":        nil,
	"tvos_apps":           nil,
	"chrome_extensions":   {"chrome", "chromium", "brave", "edge", "edge_beta", "opera", "yandex"},
	"firefox_addons":      {"firefox"},
	"vscode_extensions":   {"vscode", "vscode_insiders", "vscodium", "vscodium_insiders", "cursor", "windsurf", "trae"},
	"jetbrains_plugins": {
		"clion", "datagrip", "goland", "intellij_idea", "intellij_idea_community_edition", "phpstorm", "pycharm",
		"pycharm_community_edition", "resharper", "rider", "rubymine", "rust_rov", "webstorm",
	},
}

// softwareTypeFilterSourceByExtensionFor maps each accepted extension_for value back to its source. It
// panics at startup if a value is listed under two sources, which would make the lookup ambiguous.
var softwareTypeFilterSourceByExtensionFor = func() map[string]string {
	bySource := make(map[string]string)
	for source, exts := range softwareTypeFilterSources {
		for _, ext := range exts {
			if other, ok := bySource[ext]; ok {
				panic(fmt.Sprintf("extension_for %q is listed under both %q and %q", ext, other, source))
			}
			bySource[ext] = source
		}
	}
	return bySource
}()

// SoftwareTypeFilter is the validated form of the `source` and `extension_for` query parameters. It
// maps each selected source to the extension_for values that narrow it; a source with no values
// matches all of its rows.
type SoftwareTypeFilter map[string][]string

// ParseSoftwareTypeFilter validates the comma-separated `source` and `extension_for` query
// parameters, trimming spaces and ignoring empty values. It returns nil when neither selects anything.
// Values are checked against the allowlist before they're kept, so the result stays bounded whatever
// the input size.
func ParseSoftwareTypeFilter(source, extensionFor string) (SoftwareTypeFilter, error) {
	filter := make(SoftwareTypeFilter)
	for _, s := range str.ParseStringList(source) {
		if _, ok := softwareTypeFilterSources[s]; !ok {
			return nil, NewInvalidArgumentError("source", fmt.Sprintf(InvalidSoftwareSourceErrMsg, s))
		}
		filter[s] = nil
	}

	for _, ext := range str.ParseStringList(extensionFor) {
		if len(filter) == 0 {
			return nil, NewInvalidArgumentError("extension_for", SoftwareExtensionForRequiresSourceErrMsg)
		}
		extSource, ok := softwareTypeFilterSourceByExtensionFor[ext]
		if !ok {
			return nil, NewInvalidArgumentError("extension_for", fmt.Sprintf(InvalidSoftwareExtensionForErrMsg, ext))
		}
		if _, ok := filter[extSource]; !ok {
			return nil, NewInvalidArgumentError("extension_for", fmt.Sprintf(SoftwareExtensionForSourceNotSelectedErrMsg, ext, extSource))
		}
		if !slices.Contains(filter[extSource], ext) {
			filter[extSource] = append(filter[extSource], ext)
		}
	}

	if len(filter) == 0 {
		return nil, nil
	}
	return filter, nil
}

type SoftwareTitleListOptions struct {
	// ListOptions cannot be embedded in order to unmarshall with validation.
	ListOptions ListOptions `url:"list_options"`

	TeamID              *uint   `query:"fleet_id,optional"`
	VulnerableOnly      bool    `query:"vulnerable,optional"`
	AvailableForInstall bool    `query:"available_for_install,optional"`
	SelfServiceOnly     bool    `query:"self_service,optional"`
	KnownExploit        bool    `query:"exploit,optional"`
	MinimumCVSS         float64 `query:"min_cvss_score,optional"`
	MaximumCVSS         float64 `query:"max_cvss_score,optional"`
	PackagesOnly        bool    `query:"packages_only,optional"`
	Platform            string  `query:"platform,optional"`
	HashSHA256          string  `query:"hash_sha256,optional"`
	PackageName         string  `query:"package_name,optional"`
	Source              string  `query:"source,optional"`
	ExtensionFor        string  `query:"extension_for,optional"`
	AITool              bool    `query:"ai_tool,optional"`

	// TypeFilter is the validated form of Source and ExtensionFor, set by the service layer.
	TypeFilter SoftwareTypeFilter `json:"-"`

	// ForSetupExperience is an internal flag set when listing software via the
	// setup experience endpoint, so that it filters out any software available
	// for install that is not supported for setup experience. It cannot be set
	// via the query parameters.
	ForSetupExperience bool `json:"-"`
}

type HostSoftwareTitleListOptions struct {
	// ListOptions cannot be embedded in order to unmarshal with validation.
	ListOptions ListOptions `url:"list_options"`

	// SelfServiceOnly limits the returned software titles to those that are
	// available to install by the end user via the self-service. Implies
	// AvailableForInstall.
	SelfServiceOnly bool `query:"self_service,optional"`

	IncludeAvailableForInstall bool `query:"include_available_for_install,optional"`
	// IncludeAvailableForInstall was exposed as a query string parameter
	// In order not to introduce a breaking change we have to mark this parameter as optional.
	// However, instead of using *bool and modifying a lot of downstream code and tests
	// Use this indicator
	IncludeAvailableForInstallExplicitlySet bool `json:"-"`

	// OnlyAvailableForInstall is set via a query argument that limits the
	// returned software titles to only those that are available for install on
	// the host.
	OnlyAvailableForInstall bool `query:"available_for_install,optional"`

	VulnerableOnly bool    `query:"vulnerable,optional"`
	KnownExploit   bool    `query:"exploit,optional"`
	MinimumCVSS    float64 `query:"min_cvss_score,optional"`
	MaximumCVSS    float64 `query:"max_cvss_score,optional"`

	// MacOSApplicationsOnly limits the returned software to apps installed under
	// the macOS /Applications folder, excluding apps nested in another app bundle
	// and apps under /Applications/Utilities. Ignored for non-macOS hosts.
	MacOSApplicationsOnly bool `query:"macos_applications,optional"`

	Source       string `query:"source,optional"`
	ExtensionFor string `query:"extension_for,optional"`
	AITool       bool   `query:"ai_tool,optional"`

	// TypeFilter is the validated form of Source and ExtensionFor, set by the service layer.
	TypeFilter SoftwareTypeFilter `json:"-"`

	// Non-MDM-enabled hosts cannot install VPP apps
	IsMDMEnrolled bool `json:"-"`
}

// AuthzSoftwareInventory is used for access controls on software inventory.
type AuthzSoftwareInventory struct {
	// TeamID is the ID of the team. A value of nil means global scope.
	TeamID *uint `json:"fleet_id"`
}

// AuthzType implements authz.AuthzTyper.
func (s *AuthzSoftwareInventory) AuthzType() string {
	return "software_inventory"
}

type HostSoftwareEntry struct {
	// Software details
	Software
	// Where this software was installed on the host, value is derived from the
	// host_software_installed_paths table.
	InstalledPaths           []string                   `json:"installed_paths"`
	PathSignatureInformation []PathSignatureInformation `json:"signature_information"`
}

// MarshalJSON implements custom JSON marshaling for HostSoftwareEntry to ensure
// all fields (both from embedded Software and the additional fields) are marshaled
func (hse *HostSoftwareEntry) MarshalJSON() ([]byte, error) {
	type Alias Software
	return json.Marshal(&struct {
		*Alias
		LastOpenedAt             any                        `json:"last_opened_at,omitempty"`
		LastInstalledAt          any                        `json:"last_installed_at"`
		ExtensionID              string                     `json:"extension_id,omitempty"`
		InstalledPaths           []string                   `json:"installed_paths"`
		PathSignatureInformation []PathSignatureInformation `json:"signature_information"`
	}{
		Alias:                    (*Alias)(&hse.Software),
		LastOpenedAt:             marshalLastOpenedAt(hse.Source, hse.LastOpenedAt),
		LastInstalledAt:          marshalLastInstalledAt(hse.LastInstalledAt),
		ExtensionID:              marshalExtensionID(hse.Source, hse.ExtensionID),
		InstalledPaths:           hse.InstalledPaths,
		PathSignatureInformation: hse.PathSignatureInformation,
	})
}

// UnmarshalJSON implements custom JSON unmarshaling for HostSoftwareEntry to handle
// the potential empty string in last_opened_at.
func (hse *HostSoftwareEntry) UnmarshalJSON(b []byte) error {
	type SoftwareAlias Software
	aux := &struct {
		SoftwareAlias
		InstalledPaths           []string                   `json:"installed_paths"`
		PathSignatureInformation []PathSignatureInformation `json:"signature_information"`
		LastOpenedAt             json.RawMessage            `json:"last_opened_at"`
		LastInstalledAt          json.RawMessage            `json:"last_installed_at"`
	}{}
	if err := json.Unmarshal(b, &aux); err != nil {
		return err
	}
	hse.Software = Software(aux.SoftwareAlias)
	hse.InstalledPaths = aux.InstalledPaths
	hse.PathSignatureInformation = aux.PathSignatureInformation

	var err error
	if hse.LastOpenedAt, err = unmarshalLastOpenedAt(aux.LastOpenedAt); err != nil {
		return err
	}
	hse.LastInstalledAt, err = unmarshalLastOpenedAt(aux.LastInstalledAt)
	return err
}

type PathSignatureInformation struct {
	InstalledPath  string `json:"installed_path"`
	TeamIdentifier string `json:"team_identifier"` //nolint:apiparamcheck // Apple developer team identifier (code-signing)
	// json struct tag difference here is for backwards compatibility. API field was initially "hash_sha256", though it is specifically the CD hash (sha256).
	CDHashSHA256     *string `json:"hash_sha256"`
	ExecutableSHA256 *string `json:"executable_sha256"`
	ExecutablePath   *string `json:"executable_path"`
}

// HostSoftware is the set of software installed on a specific host
type HostSoftware struct {
	// Software is the software information.
	Software []HostSoftwareEntry `json:"software" csv:"-"`

	// SoftwareUpdatedAt is the time that the host software was last updated
	SoftwareUpdatedAt time.Time `json:"software_updated_at" db:"software_updated_at" csv:"software_updated_at"`
}

type SoftwareIterator interface {
	Next() bool
	Value() (*Software, error)
	Err() error
	Close() error
}

type SoftwareListOptions struct {
	// ListOptions cannot be embedded in order to unmarshall with validation.
	ListOptions ListOptions `url:"list_options"`

	// HostID filters software to the specified host if not nil.
	HostID                      *uint   `json:"-"`
	TeamID                      *uint   `query:"fleet_id,optional"`
	VulnerableOnly              bool    `query:"vulnerable,optional"`
	WithoutVulnerabilityDetails bool    `query:"without_vulnerability_details,optional"`
	IncludeCVEScores            bool    `json:"-"`
	KnownExploit                bool    `query:"exploit,optional"`
	MinimumCVSS                 float64 `query:"min_cvss_score,optional"`
	MaximumCVSS                 float64 `query:"max_cvss_score,optional"`
	Source                      string  `query:"source,optional"`
	ExtensionFor                string  `query:"extension_for,optional"`
	AITool                      bool    `query:"ai_tool,optional"`

	// TypeFilter is the validated form of Source and ExtensionFor, set by the service layer.
	TypeFilter SoftwareTypeFilter `json:"-"`

	// WithHostCounts indicates that the list of software should include the
	// counts of hosts per software, and include only those software that have
	// a count of hosts > 0.
	WithHostCounts bool `json:"-"`
}

type SoftwareIterQueryOptions struct {
	ExcludedSources []string // what sources to exclude
	IncludedSources []string // what sources to include
	NameMatch       string   // mysql regex to filter software by name
	NameExclude     string   // mysql regex to filter software by name
}

// IsValid checks that either ExcludedSources or IncludedSources is specified but not both
func (siqo SoftwareIterQueryOptions) IsValid() bool {
	return !(len(siqo.IncludedSources) != 0 && len(siqo.ExcludedSources) != 0)
}

// UpdateHostSoftwareDBResult stores the 'result' of calling 'ds.UpdateHostSoftware' for a host,
// contains the software installed on the host pre-mutations all the mutations performed: what was
// inserted and what was deleted.
type UpdateHostSoftwareDBResult struct {
	// What software was installed on the host before performing any mutations
	WasCurrInstalled []Software
	// What software was deleted
	Deleted []Software
	// What software was inserted
	Inserted []Software
	// Preserved is the software kept as installed although absent from the reported list, see
	// PreserveSoftwareSources.
	Preserved []Software
}

// UpdateHostSoftwareOptions configures UpdateHostSoftware.
type UpdateHostSoftwareOptions struct {
	// PreserveSources lists software sources whose absence from the report means "not reported"
	// rather than "not installed". The host's current rows with these sources are kept, with
	// their installed paths, as if the report had included them. Rows of these sources the
	// report does include are ingested as usual, and no row is ever created from the list
	// alone. The datastore applies this without judgement: the caller passes a source only when
	// the query that reports it did not run. See preservedSoftwareSources in the service package.
	PreserveSources []string
}

// UpdateHostSoftwareOption is a functional option for UpdateHostSoftware.
type UpdateHostSoftwareOption func(*UpdateHostSoftwareOptions)

// PreserveSoftwareSources keeps the host's current rows with these sources.
func PreserveSoftwareSources(sources ...string) UpdateHostSoftwareOption {
	return func(o *UpdateHostSoftwareOptions) {
		o.PreserveSources = append(o.PreserveSources, sources...)
	}
}

// CurrInstalled returns all software that should be currently installed on the host by looking at
// was currently installed, removing anything that was deleted and adding anything that was inserted
func (uhsdbr *UpdateHostSoftwareDBResult) CurrInstalled() []Software {
	var r []Software

	if uhsdbr == nil {
		return r
	}

	deleteMap := map[uint]struct{}{}
	for _, d := range uhsdbr.Deleted {
		deleteMap[d.ID] = struct{}{}
	}

	for _, c := range uhsdbr.WasCurrInstalled {
		if _, ok := deleteMap[c.ID]; !ok {
			r = append(r, c)
		}
	}

	r = append(r, uhsdbr.Inserted...)

	return r
}

// ParseSoftwareLastOpenedAtRowValue attempts to parse the last_opened_at
// software column value. It returns (time.Time{}, nil) when the value indicates
// the software was never opened: an empty string, a non-positive value (some
// macOS apps return "-1.0", and we hardcode 0 for tables without this info), or
// the softwareLastOpenedAtNeverEpoch sentinel ("315532800.0", 1980-01-01 UTC).
// Treating these as zero lets the UI display "Never" instead of a nonsensical
// date many decades in the past.
//
// We only match these known sentinels rather than applying a broad minimum-date
// cutoff, because this parser is shared with non-macOS sources (e.g. Linux
// deb/rpm last_opened_at derived from file atime) where older timestamps can be
// legitimate.
func ParseSoftwareLastOpenedAtRowValue(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	lastOpenedEpoch, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return time.Time{}, err
	}
	if lastOpenedEpoch <= 0 || int64(lastOpenedEpoch) == softwareLastOpenedAtNeverEpoch {
		return time.Time{}, nil
	}
	return time.Unix(int64(lastOpenedEpoch), 0).UTC(), nil
}

var (
	vendorEmailRe      = regexp.MustCompile(`<[^<>]*@[^<>]*>|\S+@\S+|\(\s*https?://[^()]*\)`)
	vendorEmptyParenRe = regexp.MustCompile(`\(\s*\)`)
	vendorSpaceRe      = regexp.MustCompile(`\s+`)
	vendorCommaRe      = regexp.MustCompile(`(\s*,)+`)
)

// RemoveEmailsFromVendor removes email addresses from an author or maintainer, such as
// "Anthropic <support@anthropic.com>", which becomes "Anthropic". It also removes the URL of npm's
// "Name <email> (url)" author format, so only the name is left to display.
func RemoveEmailsFromVendor(vendor string) string {
	if !strings.ContainsAny(vendor, "@(") {
		return strings.TrimSpace(vendor)
	}
	v := vendorEmailRe.ReplaceAllString(vendor, "")
	v = vendorEmptyParenRe.ReplaceAllString(v, "")
	v = vendorSpaceRe.ReplaceAllString(v, " ")
	v = vendorCommaRe.ReplaceAllString(v, ",")
	return strings.Trim(v, " ,")
}

// SoftwareFromOsqueryRow creates a fleet.Software from the values reported by osquery.
// Arguments name and source must be defined, all other fields are optional.
// This method doesn't fail if lastOpenedAt is empty or cannot be parsed.
//
// All fields are trimmed to fit on Fleet's database.
// The vendor field is currently trimmed by removing the extra characters and adding `...` at the end.
func SoftwareFromOsqueryRow(
	name, version, source, vendor, installedPath, release, arch,
	bundleIdentifier, extensionId, extensionFor, lastOpenedAt, upgradeCode, epoch string,
) (*Software, error) {
	if name == "" {
		return nil, errors.New("host reported software with empty name")
	}
	if source == "" {
		return nil, errors.New("host reported software with empty source")
	}
	// ToUniqueStr and the checksum join fields with a NUL, so a field that contains one reads as
	// two and can take the identity of different software.
	for _, field := range []string{
		name, version, source, vendor, release, arch, bundleIdentifier, extensionId, extensionFor, upgradeCode,
	} {
		if strings.Contains(field, SoftwareFieldSeparator) {
			return nil, errors.New("host reported software with a NUL character")
		}
	}

	// We don't fail if only the last_opened_at cannot be parsed.
	lastOpenedAtTime, _ := ParseSoftwareLastOpenedAtRowValue(lastOpenedAt)

	if SoftwareVendorIsDisplayOnly(source) {
		vendor = RemoveEmailsFromVendor(vendor)
	}
	// Check whether the vendor is longer than the max allowed width and if so, truncate it.
	if utf8.RuneCountInString(vendor) >= SoftwareVendorMaxLength {
		vendor = fmt.Sprintf(SoftwareVendorMaxLengthFmt, vendor)
	}

	truncateString := func(str string, length int) string {
		runes := []rune(str)
		if len(runes) > length {
			return string(runes[:length])
		}
		return str
	}

	truncatedSource := truncateString(source, SoftwareSourceMaxLength)

	var upgradeCodeForFleetSW *string
	// 3 options:
	// - nil for sources other than "programs"
	// - "" if "programs" source and no code returned, or
	// - length-validated code for "programs" source and non-empty value returned
	if truncatedSource == "programs" {
		if upgradeCode != "" && len(upgradeCode) != UpgradeCodeExpectedLength {
			return nil, errors.New("host reported invalid upgrade code - unexpected length")
		}
		upgradeCodeForFleetSW = ptr.String(upgradeCode)

	}

	software := Software{
		Name:             truncateString(name, SoftwareNameMaxLength),
		Version:          truncateString(version, SoftwareVersionMaxLength),
		Source:           truncatedSource,
		BundleIdentifier: truncateString(bundleIdentifier, SoftwareBundleIdentifierMaxLength),
		ExtensionID:      truncateString(extensionId, SoftwareExtensionIDMaxLength),
		ExtensionFor:     truncateString(extensionFor, SoftwareExtensionForMaxLength),

		Release:     truncateString(release, SoftwareReleaseMaxLength),
		Vendor:      vendor,
		Arch:        truncateString(arch, SoftwareArchMaxLength),
		UpgradeCode: upgradeCodeForFleetSW,
	}
	if !lastOpenedAtTime.IsZero() {
		software.LastOpenedAt = &lastOpenedAtTime
	}
	if truncatedSource == "rpm_packages" {
		// osquery reports a missing epoch as empty; epoch 0 is equivalent for RPM comparisons.
		if e, err := strconv.ParseUint(epoch, 10, 32); err == nil && e > 0 {
			software.Epoch = new(uint32(e))
		}
	}

	return &software, nil
}

type VPPBatchPayload struct {
	AppStoreID         string   `json:"app_store_id"`
	VersionName        string   `json:"name"`
	SelfService        bool     `json:"self_service"`
	InstallDuringSetup *bool    `json:"install_during_setup"` // keep saved value if nil, otherwise set as indicated
	LabelsExcludeAny   []string `json:"labels_exclude_any"`
	LabelsIncludeAny   []string `json:"labels_include_any"`
	LabelsIncludeAll   []string `json:"labels_include_all"`
	// Categories is the list of names of software categories associated with this VPP app.
	Categories          []string                  `json:"categories"`
	DisplayName         string                    `json:"display_name"`
	IconPath            string                    `json:"-"`
	IconHash            string                    `json:"-"`
	Platform            InstallableDevicePlatform `json:"platform"`
	Location            string                    `json:"location,omitempty"`
	Configuration       json.RawMessage           `json:"configuration,omitempty"`
	AutoUpdateEnabled   *bool                     `json:"auto_update_enabled,omitempty"`
	AutoUpdateStartTime *string                   `json:"auto_update_window_start,omitempty"`
	AutoUpdateEndTime   *string                   `json:"auto_update_window_end,omitempty"`
	// Microsoft Store apps only. Nil or empty install and uninstall scripts use the defaults.
	InstallScript     *string `json:"install_script,omitempty"`
	UninstallScript   *string `json:"uninstall_script,omitempty"`
	PreInstallQuery   *string `json:"pre_install_query,omitempty"` //nolint:apiparamcheck // SQL precondition for install
	PostInstallScript *string `json:"post_install_script,omitempty"`
}

type VPPBatchPayloadWithPlatform struct {
	AppStoreID         string                    `json:"app_store_id"`
	VersionName        string                    `json:"name"`
	SelfService        bool                      `json:"self_service"`
	Platform           InstallableDevicePlatform `json:"platform"`
	Location           string                    `json:"location,omitempty"`
	InstallDuringSetup *bool                     `json:"install_during_setup"` // keep saved value if nil, otherwise set as indicated
	LabelsExcludeAny   []string                  `json:"labels_exclude_any"`
	LabelsIncludeAny   []string                  `json:"labels_include_any"`
	LabelsIncludeAll   []string                  `json:"labels_include_all"`
	// Categories is the list of names of software categories associated with this VPP app.
	Categories          []string        `json:"categories"`
	DisplayName         string          `json:"display_name"`
	Configuration       json.RawMessage `json:"configuration,omitempty"`
	AutoUpdateEnabled   *bool           `json:"auto_update_enabled,omitempty"`
	AutoUpdateStartTime *string         `json:"auto_update_window_start,omitempty"`
	AutoUpdateEndTime   *string         `json:"auto_update_window_end,omitempty"`
	InstallScript       *string         `json:"install_script,omitempty"`
	UninstallScript     *string         `json:"uninstall_script,omitempty"`
	PreInstallQuery     *string         `json:"pre_install_query,omitempty"` //nolint:apiparamcheck // SQL precondition for install
	PostInstallScript   *string         `json:"post_install_script,omitempty"`
}

type SoftwareCategory struct {
	ID     uint   `json:"id" db:"id"`
	Name   string `json:"name" db:"name"`
	TeamID uint   `json:"fleet_id" db:"team_id"`
	UpdateCreateTimestamps
}

func (c *SoftwareCategory) AuthzType() string {
	return "software_category"
}

func (c SoftwareCategory) Validate() error {
	if c.Name == "" {
		return NewInvalidArgumentError("name", "name is required")
	}
	if utf8.RuneCountInString(c.Name) > SoftwareCategoryNameMaxLength {
		return NewInvalidArgumentError("name", fmt.Sprintf("name must be at most %d characters", SoftwareCategoryNameMaxLength))
	}
	return nil
}

var DefaultSelfServiceCategoryNames = []string{
	"🌎 Browsers",
	"👬 Communication",
	"🧰 Developer tools",
	"🖥️ Productivity",
	"🔐 Security",
	"🛟 Support",
	"🛠️ Utilities",
}

// Map the old default category names that don't include emojis to the new ones
// that are stored in the database with emojis. This is required to not break
// existing FMA manifests and GitOps files.
var LegacySoftwareCategoryNames = map[string]string{
	"Browsers":        "🌎 Browsers",
	"Communication":   "👬 Communication",
	"Developer tools": "🧰 Developer tools",
	"Productivity":    "🖥️ Productivity",
	"Security":        "🔐 Security",
	"Support":         "🛟 Support",
	"Utilities":       "🛠️ Utilities",
}

func TranslateLegacySoftwareCategoryNames(names []string) []string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = n
		for legacy, newName := range LegacySoftwareCategoryNames {
			if strings.EqualFold(n, legacy) {
				out[i] = newName
				break
			}
		}
	}
	return out
}

// normalizeSoftwareCategoryName strips Unicode variation selectors (U+FE00–U+FE0F)
// from a category name. These code points carry zero weight (they are ignorable)
// under the utf8mb4_unicode_ci collation that backs the software_categories
// (team_id, name) unique index, so names differing only by a variation selector —
// e.g. "🖥️ Productivity" (U+1F5A5 U+FE0F) vs "🖥 Productivity" (U+1F5A5) — are the
// SAME row to MySQL even though Go's byte/rune comparisons treat them as distinct.
// Normalizing before comparing in Go keeps our notion of category identity aligned
// with the database's, so we don't try to insert a name the DB already considers a
// duplicate (which would fail with a 1062 error) and we correctly resolve such a
// name back to its existing category.
func normalizeSoftwareCategoryName(name string) string {
	return strings.Map(func(r rune) rune {
		if r >= 0xFE00 && r <= 0xFE0F { // variation selectors VS1-VS16 (ignorable in utf8mb4_unicode_ci)
			return -1
		}
		return r
	}, name)
}

// SoftwareCategoryNamesEqual reports whether two category names refer to the same
// category as far as the software_categories unique index is concerned:
// case-insensitive and ignoring variation selectors, matching the column's
// utf8mb4_unicode_ci collation.
func SoftwareCategoryNamesEqual(a, b string) bool {
	return strings.EqualFold(normalizeSoftwareCategoryName(a), normalizeSoftwareCategoryName(b))
}

func SoftwareCategoryReferenceMatches(reference string, name string) bool {
	if SoftwareCategoryNamesEqual(reference, name) {
		return true
	}
	if t, ok := LegacySoftwareCategoryNames[reference]; ok && SoftwareCategoryNamesEqual(t, name) {
		return true
	}
	return false
}
