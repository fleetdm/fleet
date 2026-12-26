package osv

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/vulnerabilities/oval"
	"github.com/fleetdm/fleet/v4/server/vulnerabilities/utils"
)

const (
	hostsBatchSize = 500
	vulnBatchSize  = 500
)

var ErrUnsupportedPlatform = errors.New("unsupported platform")

// IsPlatformSupported returns true if the given platform is supported by OSV.
func IsPlatformSupported(platform string) bool {
	p := strings.ToLower(platform)
	return p == "ubuntu" || p == "rhel"
}

// OSVArtifact represents the processed OSV data for a specific Ubuntu version
type OSVArtifact struct {
	SchemaVersion   string                        `json:"schema_version"`
	UbuntuVersion   string                        `json:"ubuntu_version"`
	Generated       time.Time                     `json:"generated"`
	TotalCVEs       int                           `json:"total_cves"`
	TotalPackages   int                           `json:"total_packages"`
	Vulnerabilities map[string][]OSVVulnerability `json:"vulnerabilities"`
}

// OSVVulnerability represents a single vulnerability for a package. It holds only the fields
// matching reads; the artifact's other row fields (published, modified, details) are left undecoded.
type OSVVulnerability struct {
	CVE        string   `json:"cve"`
	Introduced string   `json:"introduced"`
	Fixed      string   `json:"fixed,omitempty"`
	Versions   []string `json:"versions,omitempty"`
}

type softwareMatcher func(software []fleet.Software) []fleet.SoftwareVulnerability

const softwareBatchSize = 5000

func analyzeOSV(
	ctx context.Context,
	ds fleet.Datastore,
	ver fleet.OSVersion,
	source fleet.VulnerabilitySource,
	matcher softwareMatcher,
	collectVulns bool,
	logger *slog.Logger,
) ([]fleet.SoftwareVulnerability, error) {
	// Get distinct software for this OS version (replaces per-host ListSoftwareForVulnDetection).
	// Scoped to the package sources OSV covers: a Go binary or npm package that happens to share
	// a distro package's name must not be compared against distro advisories.
	softwareStart := time.Now().UTC()
	software, err := ds.ListSoftwareForVulnDetectionByOSVersion(ctx, ver, oval.SupportedSoftwareSources)
	if err != nil {
		return nil, fmt.Errorf("listing software for OS version: %w", err)
	}
	softwareTime := time.Since(softwareStart)

	if len(software) == 0 {
		logger.DebugContext(ctx, "no software found for os version",
			"platform", ver.Platform, "version", ver.Version)
		return nil, nil
	}

	var (
		totalFound    int
		totalExisting int
		totalInsert   int
		totalDelete   int
		matchTime     time.Duration
		existingTime  time.Duration
		allNewVulns   []fleet.SoftwareVulnerability
	)

	for i := 0; i < len(software); i += softwareBatchSize {
		end := min(i+softwareBatchSize, len(software))
		chunk := software[i:end]

		// Match this chunk against the artifact.
		matchStart := time.Now().UTC()
		found := matcher(chunk)
		matchTime += time.Since(matchStart)

		// Collect software IDs for this chunk.
		chunkIDs := make([]uint, len(chunk))
		for j, sw := range chunk {
			chunkIDs[j] = sw.ID
		}

		// Get existing vulns scoped to this chunk's software IDs.
		existingStart := time.Now().UTC()
		existing, err := ds.ListSoftwareVulnerabilitiesBySoftwareIDs(ctx, chunkIDs, source)
		if err != nil {
			return nil, fmt.Errorf("listing existing vulnerabilities: %w", err)
		}
		existingTime += time.Since(existingStart)

		// Compute delta for this chunk.
		toInsert, toDelete := utils.VulnsDelta(found, existing)

		totalFound += len(found)
		totalExisting += len(existing)
		totalInsert += len(toInsert)
		totalDelete += len(toDelete)

		// Delete stale vulnerabilities for this chunk.
		if len(toDelete) > 0 {
			toDeleteMap := make(map[string]fleet.SoftwareVulnerability, len(toDelete))
			for _, v := range toDelete {
				toDeleteMap[v.Key()] = v
			}
			if err := utils.BatchProcess(toDeleteMap, func(v []fleet.SoftwareVulnerability) error {
				return ds.DeleteSoftwareVulnerabilities(ctx, v)
			}, vulnBatchSize); err != nil {
				return nil, fmt.Errorf("deleting stale vulnerabilities: %w", err)
			}
		}

		// Deduplicate and insert new vulnerabilities for this chunk.
		if len(toInsert) > 0 {
			seen := make(map[string]struct{}, len(toInsert))
			dedupedInsert := make([]fleet.SoftwareVulnerability, 0, len(toInsert))
			for _, v := range toInsert {
				if _, ok := seen[v.Key()]; !ok {
					seen[v.Key()] = struct{}{}
					dedupedInsert = append(dedupedInsert, v)
				}
			}

			newVulns, err := ds.InsertSoftwareVulnerabilities(ctx, dedupedInsert, source)
			if err != nil {
				return nil, fmt.Errorf("inserting software vulnerabilities: %w", err)
			}
			if collectVulns {
				allNewVulns = append(allNewVulns, newVulns...)
			}
		}
	}

	logger.DebugContext(ctx, "osv analysis completed",
		"platform", ver.Platform,
		"version", ver.Version,
		"distinct_software", len(software),
		"software_query_time", softwareTime,
		"match_time", matchTime,
		"existing_query_time", existingTime,
		"found_vulns", totalFound,
		"existing_vulns", totalExisting,
		"to_insert", totalInsert,
		"to_delete", totalDelete,
	)

	if !collectVulns {
		return nil, nil
	}

	return allNewVulns, nil
}

// Analyze scans all hosts for vulnerabilities based on the OSV artifacts for their platform
func Analyze(
	ctx context.Context,
	ds fleet.Datastore,
	ver fleet.OSVersion,
	vulnPath string,
	collectVulns bool,
	logger *slog.Logger,
	date time.Time,
) ([]fleet.SoftwareVulnerability, error) {
	if strings.ToLower(ver.Platform) != "ubuntu" {
		return nil, ErrUnsupportedPlatform
	}

	artifact, err := loadOSVArtifact(ctx, ver, vulnPath, logger, date)
	if err != nil {
		return nil, fmt.Errorf("loading OSV artifact: %w", err)
	}

	return analyzeOSV(ctx, ds, ver, fleet.UbuntuOSVSource, func(sw []fleet.Software) []fleet.SoftwareVulnerability {
		return matchSoftwareToOSV(sw, artifact)
	}, collectVulns, logger)
}

// loadOSVArtifact loads the full OSV artifact for the given Ubuntu version
func loadOSVArtifact(ctx context.Context, ver fleet.OSVersion, vulnPath string, logger *slog.Logger, date time.Time) (*OSVArtifact, error) {
	// Extract Ubuntu version (e.g., "22.04.8 LTS" -> "2204")
	ubuntuVer := extractUbuntuVersion(ver.Version)
	if ubuntuVer == "" {
		return nil, fmt.Errorf("could not extract Ubuntu version from %s", ver.Version)
	}

	var artifact OSVArtifact
	artifactFile, err := readArtifact(vulnPath, OSVFilePrefix, ubuntuVer, date, &artifact)
	if err != nil {
		return nil, err
	}

	// Refuse to use an artifact that has no vulnerability data — an empty artifact would
	// cause every existing OSV vulnerability for matching software to be marked as remediated.
	// This usually indicates the artifact download from GitHub was corrupted.
	if len(artifact.Vulnerabilities) == 0 {
		return nil, fmt.Errorf("OSV artifact %q contains no vulnerabilities (possible corrupted feed)", artifactFile)
	}

	logger.DebugContext(ctx, "loaded osv artifact",
		"file", filepath.Base(artifactFile),
		"ubuntu_version", artifact.UbuntuVersion,
		"total_packages", artifact.TotalPackages,
		"total_cves", artifact.TotalCVEs)

	return &artifact, nil
}

// matchSoftwareToOSV matches software against OSV vulnerabilities
func matchSoftwareToOSV(software []fleet.Software, artifact *OSVArtifact) []fleet.SoftwareVulnerability {
	var result []fleet.SoftwareVulnerability

	for _, sw := range software {
		packageName := sw.Name

		// Kernel package mapping: Only linux-image-* packages (actual kernel binaries)
		// should be checked against kernel CVEs, not headers/modules/tools
		if strings.HasPrefix(sw.Name, "linux-image-") || strings.HasPrefix(sw.Name, "linux-signed-image-") {
			packageName = "linux"
		}

		vulns, ok := artifact.Vulnerabilities[packageName]
		if !ok {
			continue
		}

		// For kernel packages, we need to normalize the version
		// osquery: 5.15.0-94-generic -> 5.15.0-94
		// OSV: 5.15.0-94.104
		isKernelPackage := packageName == "linux"

		for _, vuln := range vulns {
			if isVulnerable(sw.Version, vuln, isKernelPackage) {
				var resolvedIn *string
				if vuln.Fixed != "" {
					fixed := vuln.Fixed // Create a copy to get a stable pointer
					resolvedIn = &fixed
				}
				result = append(result, fleet.SoftwareVulnerability{
					SoftwareID:        sw.ID,
					CVE:               vuln.CVE,
					ResolvedInVersion: resolvedIn,
				})
			}
		}
	}

	return result
}

// extractUbuntuVersion extracts the numeric version from Ubuntu version strings
// Examples:
//
//	"22.04.8 LTS" -> "2204"
//	"20.04.1 LTS" -> "2004"
//	"23.10" -> "2310"
//	"22.04.1 LTS (Jammy Jellyfish)" -> "2204"
func extractUbuntuVersion(version string) string {
	version = strings.TrimSpace(version)

	// Remove " LTS" and anything after it (like codename)
	if idx := strings.Index(version, " LTS"); idx != -1 {
		version = version[:idx]
	}

	// Remove parentheses
	if idx := strings.Index(version, " ("); idx != -1 {
		version = version[:idx]
	}

	version = strings.TrimSpace(version)

	// Get major.minor.patch
	parts := strings.Split(version, ".")
	if len(parts) < 2 {
		return ""
	}

	return parts[0] + parts[1]
}

// normalizeKernelVersion extracts the base kernel version for matching
// Example: "5.15.0-94-generic" -> "5.15.0-94"
func normalizeKernelVersion(version string) string {
	parts := strings.Split(version, "-")
	if len(parts) >= 2 {
		return parts[0] + "-" + parts[1]
	}
	return version
}

// kernelVersionMatches checks if a kernel version matches an OSV version
// Handles both exact matches and prefix matches
// osquery: "5.15.0-94-generic" normalizes to "5.15.0-94"
// OSV: "5.15.0-94.104" starts with "5.15.0-94"
func kernelVersionMatches(softwareVersion, osvVersion string) bool {
	normalized := normalizeKernelVersion(softwareVersion)

	if normalized == osvVersion {
		return true
	}

	if strings.HasPrefix(osvVersion, normalized+".") {
		return true
	}

	return false
}

// isVulnerable checks if a software version is vulnerable based on OSV data
func isVulnerable(softwareVersion string, vuln OSVVulnerability, isKernelPackage bool) bool {
	if len(vuln.Versions) > 0 {
		for _, v := range vuln.Versions {
			if isKernelPackage {
				if kernelVersionMatches(softwareVersion, v) {
					return true
				}
			} else {
				if softwareVersion == v {
					return true
				}
			}
		}
		return false
	}

	// No explicit versions list - use range-based matching, ordered as dpkg orders versions
	introduced := vuln.Introduced
	if introduced == "" {
		introduced = "0"
	}

	if introduced != "0" && utils.Dpkgvercmp(softwareVersion, introduced) < 0 {
		return false
	}

	if vuln.Fixed != "" && utils.Dpkgvercmp(softwareVersion, vuln.Fixed) >= 0 {
		return false
	}

	return true
}

// --- RHEL OSV support ---

// RHELOSVArtifact represents the processed OSV data for a specific RHEL major version.
type RHELOSVArtifact struct {
	SchemaVersion   string                        `json:"schema_version"`
	RHELVersion     string                        `json:"rhel_version"`
	Generated       time.Time                     `json:"generated"`
	TotalCVEs       int                           `json:"total_cves"`
	TotalPackages   int                           `json:"total_packages"`
	Vulnerabilities map[string][]OSVVulnerability `json:"vulnerabilities"`
	// OtherBuilds has the second fix when Red Hat fixed a CVE in both a module stream and the regular
	// package. It's nil in feeds generated before it existed.
	OtherBuilds map[string][]OSVVulnerability `json:"other_builds"`
}

// extractRHELMajorVersion extracts the major RHEL version from an OSVersion.Version string.
// Uses Version (e.g., "9.4.0") rather than Name (e.g., "Red Hat Enterprise Linux Server 8.2.0")
// because Name varies inconsistently (the "Server" suffix appears only on some versions).
//
// Examples:
//
//	"9.4.0"  → "9"
//	"8.10.0" → "8"
//	"7.9.0"  → "7"
func extractRHELMajorVersion(version string) string {
	version = strings.TrimSpace(version)
	parts := strings.Split(version, ".")
	if len(parts) < 1 || parts[0] == "" {
		return ""
	}
	return parts[0]
}

// rhelKernelPackages maps installed kernel package variants to the "kernel" package name
// used in OSV artifacts. OSV lists vulnerabilities under "kernel", but hosts may have
// kernel-core, kernel-modules, etc. installed.
var rhelKernelPackages = map[string]struct{}{
	"kernel":                     {},
	"kernel-core":                {},
	"kernel-modules":             {},
	"kernel-modules-core":        {},
	"kernel-modules-extra":       {},
	"kernel-debug":               {},
	"kernel-debug-core":          {},
	"kernel-debug-modules":       {},
	"kernel-debug-modules-extra": {},
	"kernel-devel":               {},
	"kernel-debug-devel":         {},
	"kernel-tools":               {},
	"kernel-tools-libs":          {},
	"kernel-headers":             {},
}

// matchSoftwareToRHELOSV matches RPM software against RHEL OSV vulnerabilities.
func matchSoftwareToRHELOSV(software []fleet.Software, artifact *RHELOSVArtifact) []fleet.SoftwareVulnerability {
	var result []fleet.SoftwareVulnerability

	for _, sw := range software {
		packageName := sw.Name

		// Map kernel variants to "kernel"
		if _, isKernel := rhelKernelPackages[sw.Name]; isKernel {
			packageName = "kernel"
		}

		vulns, ok := artifact.Vulnerabilities[packageName]
		if !ok {
			continue
		}

		rpmVer := buildRPMVer(sw)
		isModule := strings.Contains(sw.Release, ".module")
		for _, vuln := range append(slices.Clip(vulns), artifact.OtherBuilds[packageName]...) {
			// A fix only covers its own kind of build. A feed without OtherBuilds may lack the fix for
			// this kind, so there any fix counts.
			if vuln.Fixed != "" && artifact.OtherBuilds != nil && isModule != strings.Contains(vuln.Fixed, ".module") {
				continue
			}
			if isVulnerableRPM(rpmVer, vuln) {
				var resolvedIn *string
				if vuln.Fixed != "" {
					fixed := vuln.Fixed
					resolvedIn = &fixed
				}
				result = append(result, fleet.SoftwareVulnerability{
					SoftwareID:        sw.ID,
					CVE:               vuln.CVE,
					ResolvedInVersion: resolvedIn,
				})
			}
		}
	}

	return result
}

// buildRPMVer returns the "[epoch:]version[-release]" string of an RPM package. A missing epoch is
// left out, which Rpmvercmp compares as epoch 0.
func buildRPMVer(sw fleet.Software) string {
	v := sw.Version
	if sw.Release != "" {
		v += "-" + sw.Release
	}
	if sw.Epoch != nil {
		v = strconv.FormatUint(uint64(*sw.Epoch), 10) + ":" + v
	}
	return v
}

// isVulnerableRPM checks if an RPM version, as returned by buildRPMVer, is vulnerable based on OSV
// data, using Rpmvercmp for the epoch:version-release comparison.
func isVulnerableRPM(rpmVer string, vuln OSVVulnerability) bool {
	introduced := vuln.Introduced
	if introduced == "" {
		introduced = "0"
	}

	if introduced != "0" {
		if utils.Rpmvercmp(rpmVer, introduced) < 0 {
			return false
		}
	}

	if vuln.Fixed != "" {
		return utils.Rpmvercmp(rpmVer, vuln.Fixed) < 0
	}

	// No fixed version — still vulnerable if introduced
	return true
}

// AnalyzeRHEL scans all hosts for RHEL vulnerabilities based on OSV artifacts.
func AnalyzeRHEL(
	ctx context.Context,
	ds fleet.Datastore,
	ver fleet.OSVersion,
	vulnPath string,
	collectVulns bool,
	logger *slog.Logger,
	date time.Time,
) ([]fleet.SoftwareVulnerability, error) {
	if strings.ToLower(ver.Platform) != "rhel" {
		return nil, ErrUnsupportedPlatform
	}

	// Fedora reports platform "rhel" but Red Hat OSV data does not cover Fedora.
	if strings.Contains(ver.Name, "Fedora") {
		return nil, ErrUnsupportedPlatform
	}

	artifact, err := loadRHELOSVArtifact(ctx, ver, vulnPath, logger, date)
	if err != nil {
		return nil, fmt.Errorf("loading RHEL OSV artifact: %w", err)
	}

	return analyzeOSV(ctx, ds, ver, fleet.RHELOSVSource, func(sw []fleet.Software) []fleet.SoftwareVulnerability {
		return matchSoftwareToRHELOSV(sw, artifact)
	}, collectVulns, logger)
}

// loadRHELOSVArtifact loads the RHEL OSV artifact for the given OS version.
func loadRHELOSVArtifact(ctx context.Context, ver fleet.OSVersion, vulnPath string, logger *slog.Logger, date time.Time) (*RHELOSVArtifact, error) {
	rhelVer := extractRHELMajorVersion(ver.Version)
	if rhelVer == "" {
		return nil, fmt.Errorf("could not extract RHEL version from %s", ver.Name)
	}

	var artifact RHELOSVArtifact
	artifactFile, err := readArtifact(vulnPath, OSVRHELFilePrefix, rhelVer, date, &artifact)
	if err != nil {
		return nil, err
	}

	// Refuse to use an artifact that has no vulnerability data — an empty artifact would
	// cause every existing RHEL OSV vulnerability for matching software to be marked as
	// remediated. This usually indicates the artifact download from GitHub was corrupted.
	if len(artifact.Vulnerabilities) == 0 {
		return nil, fmt.Errorf("RHEL OSV artifact %q contains no vulnerabilities (possible corrupted feed)", artifactFile)
	}

	logger.DebugContext(ctx, "loaded rhel osv artifact",
		"file", filepath.Base(artifactFile),
		"rhel_version", artifact.RHELVersion,
		"total_packages", artifact.TotalPackages,
		"total_cves", artifact.TotalCVEs)

	return &artifact, nil
}
