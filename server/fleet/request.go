package fleet

import "github.com/docker/go-units"

// This file declares max request body size limits for individual or grouped endpoints, it's together for easy review and re-usage.
// The only outlier is the MaxSoftwareInstallerSize which is in the installersize context package, as it's used in multiple places outside of request handling, and to avoid circular imports.

const (
	MaxSpecSize int64 = 25 * units.MiB
	// MaxFleetdErrorReportSize bounds the body of
	// /api/_version_/fleet/device/{token}/debug/errors. fleetd sends one error
	// message and a few short fields (a few KiB).
	MaxFleetdErrorReportSize int64 = 64 * units.KiB
	MaxScriptSize            int64 = 1.5 * units.MiB // 1.5 to allow for roughly 1MB content, and B64 encoding
	MaxBatchScriptSize       int64 = 25 * units.MiB
	MaxProfileSize           int64 = 1.5 * units.MiB // 1.5 to allow for roughly 1MB content, and B64 encoding
	MaxBatchProfileSize      int64 = 25 * units.MiB
	// MaxProfileSizeErrMsg reports the ~1MB content limit that MaxProfileSize
	// enforces (the extra 0.5 MiB is base64 headroom, not usable content).
	MaxProfileSizeErrMsg = "maximum configuration profile file size is 1 MB"
	// MaxProfileNameLength matches the profile tables' varchar(255) `name` column,
	// so it counts characters, not bytes.
	MaxProfileNameLength             = 255
	MaxProfileNameLengthErrMsg       = "Configuration profile name cannot be longer than 255 characters"
	MaxMDMAssetSize            int64 = 1.5 * units.MiB // 1.5 to allow for roughly 1MB content, and B64 encoding
	MaxEULASize                int64 = 25 * units.MiB
	MaxSoftwareBatchSize       int64 = 25 * units.MiB // Takes multiple installers, with scripts and queries
	MaxMDMCommandSize          int64 = 2 * units.MiB
	// MaxMultiScriptQuerySize, sets a max size for payloads that take multiple scripts and SQL queries.
	MaxMultiScriptQuerySize int64 = 5 * units.MiB
	MaxMicrosoftMDMSize     int64 = 2 * units.MiB
	// MaxSSOCallbackSize bounds the body of the unauthenticated SSO callback
	// endpoints (regular and MDM). The body carries a base64-encoded
	// SAMLResponse; legitimate responses are well under 50 KiB even after
	// base64 inflation, so 256 KiB leaves generous headroom for large
	// enterprise IdP responses while keeping pre-auth attacks surface small.
	MaxSSOCallbackSize int64 = 256 * units.KiB
	// MaxOsqueryEnrollSize bounds the body of /api/osquery/enroll. osquery's
	// host_details covers four small tables (a few KiB), and anyone holding an
	// enroll secret, which ships in every fleetd package, can send this much.
	MaxOsqueryEnrollSize int64 = 64 * units.KiB
	// MaxOrbitEnrollSize bounds the body of /api/fleet/orbit/enroll. fleetd
	// sends a few short host identifiers and an optional EUA token (about 1 KiB).
	MaxOrbitEnrollSize int64 = 64 * units.KiB
	// MaxAppleMDMRequestBodySize bounds Apple MDM check-in and command-result
	// request bodies. Results are stored in a MEDIUMTEXT column (max 16,777,215
	// bytes), so the limit must not exceed that boundary.
	MaxAppleMDMRequestBodySize int64 = (16 * units.MiB) - 1

	// DefaultMaxOsqueryLogWriteSize is the default request body size limit
	// applied to /api/osquery/log. Operators can override it via the
	// osquery.max_log_write_body_size config.
	DefaultMaxOsqueryLogWriteSize int64 = 10 * units.MiB
	// DefaultMaxOsqueryDistributedWriteSize is the same as
	// DefaultMaxOsqueryLogWriteSize but for /api/osquery/distributed/write.
	DefaultMaxOsqueryDistributedWriteSize int64 = 5 * units.MiB
)
