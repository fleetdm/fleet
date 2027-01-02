package main

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type OSVData struct {
	SchemaVersion string     `json:"schema_version"`
	ID            string     `json:"id"`
	Published     string     `json:"published"`
	Modified      string     `json:"modified"`
	Withdrawn     string     `json:"withdrawn,omitempty"`
	Details       string     `json:"details"`
	Affected      []Affected `json:"affected"`
	Upstream      []string   `json:"upstream,omitempty"`
	Related       []string   `json:"related,omitempty"`
	Aliases       []string   `json:"aliases,omitempty"`
}

type Affected struct {
	Package           Package            `json:"package"`
	Ranges            []Range            `json:"ranges"`
	Versions          []string           `json:"versions,omitempty"`
	EcosystemSpecific *EcosystemSpecific `json:"ecosystem_specific,omitempty"`
	DatabaseSpecific  map[string]any     `json:"database_specific,omitempty"`
}

type EcosystemSpecific struct {
	Severity string   `json:"severity,omitempty"`
	Binaries []Binary `json:"binaries,omitempty"`
}

// Binary is a binary package built from an Ubuntu source package. On an entry with a fix,
// Version is the binary's fixed version; without a fix, it is its currently published version.
type Binary struct {
	Name    string `json:"binary_name"`
	Version string `json:"binary_version"`
}

type Package struct {
	Ecosystem string `json:"ecosystem"`
	Name      string `json:"name"`
	Purl      string `json:"purl,omitempty"`
}

type Range struct {
	Type   string  `json:"type"`
	Events []Event `json:"events"`
}

type Event struct {
	Introduced string `json:"introduced,omitempty"`
	Fixed      string `json:"fixed,omitempty"`
}

type ProcessedVuln struct {
	CVE        string   `json:"cve"`
	Published  string   `json:"published"`
	Modified   string   `json:"modified"`
	Introduced string   `json:"introduced,omitempty"`
	Fixed      string   `json:"fixed,omitempty"`
	Versions   []string `json:"versions,omitempty"`
}

type Config struct {
	Platform              string
	InputDir              string
	OutputDir             string
	Versions              string
	ExcludeVersions       string
	ChangedFilesToday     string
	ChangedFilesYesterday string
	DateStr               string
	YesterdayStr          string
	GeneratedTimestamp    string
	RunTime               time.Time
}

type ArtifactData struct {
	SchemaVersion   string                     `json:"schema_version"`
	UbuntuVersion   string                     `json:"ubuntu_version"`
	Generated       string                     `json:"generated"`
	TotalCVEs       int                        `json:"total_cves"`
	TotalPackages   int                        `json:"total_packages"`
	Vulnerabilities map[string][]ProcessedVuln `json:"vulnerabilities"`
}

type RHELArtifactData struct {
	SchemaVersion   string                     `json:"schema_version"`
	RHELVersion     string                     `json:"rhel_version"`
	Generated       string                     `json:"generated"`
	TotalCVEs       int                        `json:"total_cves"`
	TotalPackages   int                        `json:"total_packages"`
	Vulnerabilities map[string][]ProcessedVuln `json:"vulnerabilities"`
	// OtherBuilds has the second fix when Red Hat fixed a CVE in both a module stream and the regular
	// package. Released servers compare every build with every row in Vulnerabilities, so it can't go
	// there.
	OtherBuilds map[string][]ProcessedVuln `json:"other_builds"`
}

// AndroidVuln represents a processed Android OS-level vulnerability.
type AndroidVuln struct {
	CVE      string `json:"cve"`
	FixedSPL string `json:"fixed_spl"` // YYYY-MM-DD date when the fix was included
	Severity string `json:"severity,omitempty"`
}

// AndroidArtifactData is the artifact format for Android OS vulnerabilities.
type AndroidArtifactData struct {
	SchemaVersion   string        `json:"schema_version"`
	AndroidVersion  string        `json:"android_version"` // e.g. "16", "15", "14"
	Generated       string        `json:"generated"`
	TotalCVEs       int           `json:"total_cves"`
	Vulnerabilities []AndroidVuln `json:"vulnerabilities"`
}

func main() {
	platform := flag.String("platform", "ubuntu", "Platform to process: ubuntu, rhel, or android")
	inputDir := flag.String("input", "", "Input directory with OSV JSON files (default: /tmp/ubuntu-osv for ubuntu, /tmp/rhel-osv for rhel, /tmp/android-osv for android)")
	outputDir := flag.String("output", "./artifacts", "Output directory for artifacts")
	versions := flag.String("versions", "", "Comma-separated versions to process (inclusive)")
	excludeVersions := flag.String("exclude-versions", "", "Comma-separated versions to exclude (ignored if --versions is set)")
	changedFilesToday := flag.String("changed-files-today", "", "Path to file containing CVE files changed today (ubuntu only)")
	changedFilesYesterday := flag.String("changed-files-yesterday", "", "Path to file containing CVE files changed yesterday (ubuntu only)")
	flag.Parse()

	if *inputDir == "" {
		switch *platform {
		case "rhel":
			*inputDir = "/tmp/rhel-osv"
		case "android":
			*inputDir = "/tmp/android-osv"
		default:
			*inputDir = "/tmp/ubuntu-osv"
		}
	}

	runTime := time.Now().UTC()

	cfg := Config{
		Platform:              *platform,
		InputDir:              *inputDir,
		OutputDir:             *outputDir,
		Versions:              *versions,
		ExcludeVersions:       *excludeVersions,
		ChangedFilesToday:     *changedFilesToday,
		ChangedFilesYesterday: *changedFilesYesterday,
		DateStr:               runTime.Format("2006-01-02"),
		YesterdayStr:          runTime.AddDate(0, 0, -1).Format("2006-01-02"),
		GeneratedTimestamp:    runTime.Format(time.RFC3339),
		RunTime:               runTime,
	}

	switch cfg.Platform {
	case "ubuntu":
		if err := run(cfg); err != nil {
			log.Fatalf("Error: %v", err)
		}
	case "rhel":
		if err := runRHEL(cfg); err != nil {
			log.Fatalf("Error: %v", err)
		}
	case "android":
		if err := runAndroid(cfg); err != nil {
			log.Fatalf("Error: %v", err)
		}
	default:
		log.Fatalf("Unknown platform: %s (supported: ubuntu, rhel, android)", cfg.Platform)
	}
}

func run(cfg Config) error {
	if err := os.MkdirAll(cfg.OutputDir, 0o755); err != nil {
		return fmt.Errorf("failed to create output directory: %w", err)
	}

	// Build version filter
	targetVersions, excludedVersions := buildVersionFilter(cfg.Versions, cfg.ExcludeVersions)
	switch {
	case targetVersions != nil:
		log.Printf("Processing OSV files from %s for versions: %s", cfg.InputDir, cfg.Versions)
	case excludedVersions != nil:
		log.Printf("Processing OSV files from %s (auto-detecting, excluding: %s)", cfg.InputDir, cfg.ExcludeVersions)
	default:
		log.Printf("Processing OSV files from %s (auto-detecting all versions)", cfg.InputDir)
	}

	// Load changed CVE files for delta generation
	var todayCVEFiles, yesterdayCVEFiles map[string]struct{}
	generateTodayDeltas := cfg.ChangedFilesToday != ""
	generateYesterdayDeltas := cfg.ChangedFilesYesterday != ""

	if generateTodayDeltas {
		log.Printf("Loading today's changed CVE files from %s", cfg.ChangedFilesToday)
		var err error
		todayCVEFiles, err = loadChangedFiles(cfg.ChangedFilesToday)
		if err != nil {
			return fmt.Errorf("failed to load today's changed files: %w", err)
		}
		log.Printf("Found %d CVE files changed today", len(todayCVEFiles))
	}

	if generateYesterdayDeltas {
		log.Printf("Loading yesterday's changed CVE files from %s", cfg.ChangedFilesYesterday)
		var err error
		yesterdayCVEFiles, err = loadChangedFiles(cfg.ChangedFilesYesterday)
		if err != nil {
			return fmt.Errorf("failed to load yesterday's changed files: %w", err)
		}
		log.Printf("Found %d CVE files changed yesterday", len(yesterdayCVEFiles))
	}

	artifacts := make(map[string]*ArtifactData)
	todayArtifacts := make(map[string]*ArtifactData)
	yesterdayArtifacts := make(map[string]*ArtifactData)

	filesProcessed := 0
	filesSkipped := 0
	filesUnparseable := 0
	filesWithdrawn := 0
	entriesWithBinaries := 0
	entriesWithoutBinaries := 0

	err := filepath.WalkDir(cfg.InputDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() || !strings.HasSuffix(path, ".json") {
			return nil
		}

		osvData, err := parseOSVFile(path)
		if err != nil {
			log.Printf("Failed to parse %s: %v", path, err)
			filesSkipped++
			filesUnparseable++
			return nil
		}
		if osvData.Withdrawn != "" {
			filesWithdrawn++
			return nil
		}

		inToday := false
		inYesterday := false
		if generateTodayDeltas {
			inToday = shouldIncludeInDelta(cfg.InputDir, path, todayCVEFiles)
		}
		if generateYesterdayDeltas {
			inYesterday = shouldIncludeInDelta(cfg.InputDir, path, yesterdayCVEFiles)
		}

		for _, affected := range osvData.Affected {
			ecosystem := affected.Package.Ecosystem
			packageName := affected.Package.Name

			ubuntuVer := extractUbuntuVersion(ecosystem)
			if ubuntuVer == "" {
				continue
			}

			// Filter versions based on flags
			if targetVersions != nil {
				// Inclusive mode: only process if in target list
				if !targetVersions[ubuntuVer] {
					continue
				}
			} else if excludedVersions != nil {
				// Exclusive mode: skip if in excluded list
				if excludedVersions[ubuntuVer] {
					continue
				}
			}
			// Otherwise auto-detect all versions (no filtering)

			switch {
			case !hasUsableBinaries(affected.EcosystemSpecific):
				entriesWithoutBinaries++
			case !isUbuntuKernelSource(affected.EcosystemSpecific.Binaries):
				entriesWithBinaries++
			}

			cveID := extractCVEID(osvData)
			if cveID == "" {
				cveID = osvData.ID
			}

			introduced, fixed := extractVersionRange(affected.Ranges)

			vuln := ProcessedVuln{
				CVE:        cveID,
				Published:  osvData.Published,
				Modified:   osvData.Modified,
				Introduced: introduced,
				Fixed:      fixed,
				Versions:   affected.Versions,
			}

			// Apply any transformations/filters to modify the package name or cve
			packages, modifiedVuln := transformVuln(packageName, cveID, &vuln)
			if packages == nil {
				continue
			}
			// Use modified vulnerability if provided, otherwise use original
			vulnToUse := &vuln
			if modifiedVuln != nil {
				vulnToUse = modifiedVuln
			}

			rows := ubuntuRows(affected, introduced, fixed, packages, *vulnToUse)
			addUbuntuRows(artifacts, ubuntuVer, rows)
			if inToday {
				addUbuntuRows(todayArtifacts, ubuntuVer, rows)
			}
			if inYesterday {
				addUbuntuRows(yesterdayArtifacts, ubuntuVer, rows)
			}
		}

		filesProcessed++
		if filesProcessed%1000 == 0 {
			log.Printf("Processed %d files...", filesProcessed)
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("error walking directory: %w", err)
	}

	log.Printf("Processed %d files, skipped %d files, ignored %d withdrawn", filesProcessed, filesSkipped, filesWithdrawn)
	log.Printf("Discovered %d Ubuntu versions", len(artifacts))
	log.Printf("Entries without ecosystem_specific.binaries: %d of %d non-kernel", entriesWithoutBinaries, entriesWithBinaries+entriesWithoutBinaries)
	// Publishing without the unparsed files would silently drop their vulnerabilities; failing keeps
	// the last good release in place and lets the failed workflow raise the alert.
	if filesUnparseable > 0 {
		return fmt.Errorf("%d file(s) could not be parsed; see the log above", filesUnparseable)
	}
	if err := checkUbuntuBinariesCoverage(entriesWithBinaries, entriesWithoutBinaries); err != nil {
		return err
	}

	// Write full artifacts
	for ver, artifact := range artifacts {
		artifact.Generated = cfg.GeneratedTimestamp
		artifact.TotalCVEs = countTotalCVEs(artifact)
		artifact.TotalPackages = len(artifact.Vulnerabilities)

		outputFile := filepath.Join(cfg.OutputDir, fmt.Sprintf("osv-ubuntu-%s-%s.json.gz",
			strings.ReplaceAll(ver, ".", ""),
			cfg.DateStr))

		if err := writeArtifact(outputFile, artifact); err != nil {
			return fmt.Errorf("failed to write artifact for Ubuntu %s: %w", ver, err)
		}

		log.Printf("Ubuntu %s: %d packages, %d CVEs -> %s",
			ver, artifact.TotalPackages, artifact.TotalCVEs, outputFile)
	}

	// Write delta artifacts (if any were generated)
	if generateTodayDeltas && len(todayArtifacts) > 0 {
		log.Printf("\nWriting today's delta artifacts (%s)...", cfg.DateStr)
		for ver, artifact := range todayArtifacts {
			artifact.Generated = cfg.GeneratedTimestamp
			artifact.TotalCVEs = countTotalCVEs(artifact)
			artifact.TotalPackages = len(artifact.Vulnerabilities)

			outputFile := filepath.Join(cfg.OutputDir, fmt.Sprintf("osv-ubuntu-%s-delta-%s.json.gz",
				strings.ReplaceAll(ver, ".", ""), cfg.DateStr))

			if err := writeArtifact(outputFile, artifact); err != nil {
				return fmt.Errorf("failed to write today's delta for Ubuntu %s: %w", ver, err)
			}

			log.Printf("Ubuntu %s (today): %d packages, %d CVEs -> %s",
				ver, artifact.TotalPackages, artifact.TotalCVEs, outputFile)
		}
	}

	if generateYesterdayDeltas && len(yesterdayArtifacts) > 0 {
		log.Printf("\nWriting yesterday's delta artifacts (%s)...", cfg.YesterdayStr)
		for ver, artifact := range yesterdayArtifacts {
			artifact.Generated = cfg.GeneratedTimestamp
			artifact.TotalCVEs = countTotalCVEs(artifact)
			artifact.TotalPackages = len(artifact.Vulnerabilities)

			outputFile := filepath.Join(cfg.OutputDir, fmt.Sprintf("osv-ubuntu-%s-delta-%s.json.gz",
				strings.ReplaceAll(ver, ".", ""), cfg.YesterdayStr))

			if err := writeArtifact(outputFile, artifact); err != nil {
				return fmt.Errorf("failed to write yesterday's delta for Ubuntu %s: %w", ver, err)
			}

			log.Printf("Ubuntu %s (yesterday): %d packages, %d CVEs -> %s",
				ver, artifact.TotalPackages, artifact.TotalCVEs, outputFile)
		}
	}

	return nil
}

const (
	// minUbuntuEntriesForBinariesCheck keeps small inputs from tripping the check. A full run has
	// about 240,000 such entries across releases.
	minUbuntuEntriesForBinariesCheck = 1000
	// maxUbuntuEntriesWithoutBinariesPercent is far above today's rate, about one entry per release.
	maxUbuntuEntriesWithoutBinariesPercent = 1.0
)

// hasUsableBinaries reports whether an entry lists at least one binary with both a name and a
// version. Renamed fields inside the binary objects would still parse, with every name and
// version empty, so a non-empty list alone does not show the data is there.
func hasUsableBinaries(es *EcosystemSpecific) bool {
	return es != nil && slices.ContainsFunc(es.Binaries, func(b Binary) bool {
		return b.Name != "" && b.Version != ""
	})
}

// checkUbuntuBinariesCoverage fails the run when too many entries lack ecosystem_specific.binaries.
// If Canonical dropped or renamed the field, records would still parse and every binary key would
// silently disappear from the artifacts. Kernel entries are left out of the ratio because they are
// most of the data and would hide a drop everywhere else.
func checkUbuntuBinariesCoverage(withBinaries, withoutBinaries int) error {
	total := withBinaries + withoutBinaries
	if total < minUbuntuEntriesForBinariesCheck {
		return nil
	}
	if pct := 100 * float64(withoutBinaries) / float64(total); pct > maxUbuntuEntriesWithoutBinariesPercent {
		return fmt.Errorf("%d of %d non-kernel Ubuntu entries (%.1f%%) are without ecosystem_specific.binaries carrying a binary_name and binary_version, above the %.0f%% limit; the upstream format may have changed",
			withoutBinaries, total, pct, maxUbuntuEntriesWithoutBinariesPercent)
	}
	return nil
}

type ubuntuRow struct {
	pkg  string
	vuln ProcessedVuln
}

// ubuntuRows returns the rows for one affected entry: base under each source package name, plus
// a row for each binary built from it. upstreamIntroduced, upstreamFixed and affected.Versions are
// the entry's values before transformVuln, so a per-CVE override of base still carries to the
// binaries.
func ubuntuRows(affected Affected, upstreamIntroduced, upstreamFixed string, packages []string, base ProcessedVuln) []ubuntuRow {
	rows := make([]ubuntuRow, 0, len(packages))
	for _, pkg := range packages {
		rows = append(rows, ubuntuRow{pkg: pkg, vuln: base})
	}
	if affected.EcosystemSpecific == nil || isUbuntuKernelSource(affected.EcosystemSpecific.Binaries) {
		return rows
	}
	for _, bin := range affected.EcosystemSpecific.Binaries {
		if bin.Name == "" || slices.Contains(packages, bin.Name) {
			continue
		}
		vuln, ok := ubuntuBinaryVuln(base, bin.Version, upstreamIntroduced, upstreamFixed, affected.Versions)
		if !ok {
			continue
		}
		rows = append(rows, ubuntuRow{pkg: bin.Name, vuln: vuln})
	}
	return rows
}

// isUbuntuKernelSource reports whether binaries come from a kernel source. Kernel entries are not
// expanded: the analyzer maps linux-image-* to the source key itself, and headers, modules and
// tools must not inherit kernel CVEs. Matching on binaries rather than the source name keeps
// linux-firmware, linuxptp and similar sources expandable.
func isUbuntuKernelSource(binaries []Binary) bool {
	return slices.ContainsFunc(binaries, func(b Binary) bool {
		return strings.HasPrefix(b.Name, "linux-image-") ||
			strings.HasPrefix(b.Name, "linux-headers-") ||
			strings.HasPrefix(b.Name, "linux-modules-")
	})
}

// ubuntuBinaryVuln adapts the source row to a binary on its own version line, where the source's
// versions would never match and its fixed version would be the wrong "resolved in". base is a
// copy whose Versions slice is shared with the source row, so the field is replaced, never edited.
// It returns false when the binary gets no row: a non-zero introduced bound is a version on the
// source's line, so a range on the binary's own line has no lower bound to compare against.
func ubuntuBinaryVuln(base ProcessedVuln, binaryVersion, upstreamIntroduced, upstreamFixed string, upstreamVersions []string) (ProcessedVuln, bool) {
	if binaryVersion == "" {
		return base, true
	}
	switch {
	case upstreamFixed != "":
		if binaryVersion != upstreamFixed {
			if upstreamIntroduced != "" && upstreamIntroduced != "0" {
				return ProcessedVuln{}, false
			}
			base.Fixed = binaryVersion
			base.Versions = nil
		}
	case len(upstreamVersions) > 0 && !slices.Contains(upstreamVersions, binaryVersion):
		base.Versions = []string{binaryVersion}
	}
	return base, true
}

func addUbuntuRows(artifacts map[string]*ArtifactData, ubuntuVer string, rows []ubuntuRow) {
	artifact, ok := artifacts[ubuntuVer]
	if !ok {
		artifact = &ArtifactData{
			SchemaVersion:   "1.0",
			UbuntuVersion:   ubuntuVer,
			Vulnerabilities: make(map[string][]ProcessedVuln),
		}
		artifacts[ubuntuVer] = artifact
	}
	for _, row := range rows {
		artifact.Vulnerabilities[row.pkg] = append(artifact.Vulnerabilities[row.pkg], row.vuln)
	}
}

func buildVersionFilter(versions, excludeVersions string) (targetVersions, excludedVersions map[string]bool) {
	if versions != "" {
		// Inclusive mode: only process specified versions
		targetVersions = make(map[string]bool)
		for ver := range strings.SplitSeq(versions, ",") {
			trimmed := strings.TrimSpace(ver)
			if trimmed != "" {
				targetVersions[trimmed] = true
			}
		}
		// If no valid versions were parsed, fall back to auto-detect
		if len(targetVersions) == 0 {
			return nil, nil
		}
		return targetVersions, nil
	}

	if excludeVersions != "" {
		// Exclusive mode: process all except specified versions
		excludedVersions = make(map[string]bool)
		for ver := range strings.SplitSeq(excludeVersions, ",") {
			trimmed := strings.TrimSpace(ver)
			if trimmed != "" {
				excludedVersions[trimmed] = true
			}
		}
		// If no valid versions were parsed, fall back to auto-detect
		if len(excludedVersions) == 0 {
			return nil, nil
		}
		return nil, excludedVersions
	}

	// Auto-detect all versions
	return nil, nil
}

func shouldIncludeInDelta(inputDir, filePath string, changedFiles map[string]struct{}) bool {
	relPath, err := filepath.Rel(inputDir, filePath)
	if err != nil {
		return false
	}

	normalizedRelPath := strings.TrimPrefix(filepath.ToSlash(relPath), "osv/cve/")
	fullRelPath := "osv/cve/" + normalizedRelPath

	_, exists := changedFiles[fullRelPath]
	return exists
}

func parseOSVFile(path string) (*OSVData, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}

	var osv OSVData
	if err := json.Unmarshal(data, &osv); err != nil {
		return nil, err
	}

	return &osv, nil
}

func extractUbuntuVersion(ecosystem string) string {
	// Example: "Ubuntu:24.04:LTS" -> "24.04"
	// Example: "Ubuntu:Pro:22.04:LTS" -> "22.04"
	for part := range strings.SplitSeq(ecosystem, ":") {
		// Look for version pattern like "24.04", "22.04", "20.04"
		if len(part) == 5 && strings.Contains(part, ".") {
			return part
		}
	}
	return ""
}

func extractCVEID(osv *OSVData) string {
	for _, upstream := range osv.Upstream {
		if strings.HasPrefix(upstream, "CVE-") {
			return upstream
		}
	}

	if strings.HasPrefix(osv.ID, "CVE-") {
		return osv.ID
	}

	if strings.HasPrefix(osv.ID, "UBUNTU-CVE-") {
		return strings.TrimPrefix(osv.ID, "UBUNTU-")
	}

	return ""
}

func extractVersionRange(ranges []Range) (introduced string, fixed string) {
	for _, r := range ranges {
		if r.Type == "ECOSYSTEM" {
			for _, event := range r.Events {
				if event.Introduced != "" && introduced == "" {
					introduced = event.Introduced
				}
				if event.Fixed != "" && fixed == "" {
					fixed = event.Fixed
				}
			}
		}
	}
	return
}

func countTotalCVEs(artifact *ArtifactData) int {
	seen := make(map[string]bool)
	for _, vulns := range artifact.Vulnerabilities {
		for _, vuln := range vulns {
			seen[vuln.CVE] = true
		}
	}
	return len(seen)
}

func writeArtifact(path string, artifact *ArtifactData) (err error) {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := file.Close(); err == nil && cerr != nil {
			err = cerr
		}
	}()

	gzWriter := gzip.NewWriter(file)
	defer func() {
		if cerr := gzWriter.Close(); err == nil && cerr != nil {
			err = cerr
		}
	}()

	encoder := json.NewEncoder(gzWriter)

	if err = encoder.Encode(artifact); err != nil {
		return err
	}

	return nil
}

func loadChangedFiles(changedFilesPath string) (map[string]struct{}, error) {
	file, err := os.Open(changedFilesPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open changed files list: %w", err)
	}
	defer file.Close()

	changedFiles := make(map[string]struct{})
	scanner := bufio.NewScanner(file)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		changedFiles[line] = struct{}{}
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("error reading changed files: %w", err)
	}

	return changedFiles, nil
}

// extractRHELVersion extracts the major RHEL version from an ecosystem string.
// Only "enterprise_linux" ecosystems are supported; variants like rhel_e4s, rhel_eus,
// and rhel_software_collections are skipped.
//
// Repository suffixes (appstream, baseos, crb, nfv, realtime) and variant suffixes
// (server, workstation, client, computenode, fastdatapath, hypervisor) are stripped —
// all collapse to the same major version. For example, both
// "Red Hat:enterprise_linux:7::server" and "Red Hat:enterprise_linux:7::workstation"
// map to "7". Deduplication of CVE+package pairs across these variants happens in
// runRHEL.
//
// Examples:
//
//	"Red Hat:enterprise_linux:9::appstream"  -> "9"
//	"Red Hat:enterprise_linux:8::baseos"     -> "8"
//	"Red Hat:enterprise_linux:7::server"     -> "7"
//	"Red Hat:enterprise_linux:7::workstation"-> "7"
//	"Red Hat:enterprise_linux:10.0"          -> "10"
//	"Red Hat:enterprise_linux:10.1"          -> "10"
//	"Red Hat:rhel_e4s:8.8::appstream"        -> ""  (not enterprise_linux)
func extractRHELVersion(ecosystem string) string {
	parts := strings.Split(ecosystem, ":")
	if len(parts) < 3 || parts[0] != "Red Hat" {
		return ""
	}
	if parts[1] != "enterprise_linux" {
		return ""
	}
	// parts[2] is the version, possibly with minor: "9", "8", "10.0", "10.1"
	ver := parts[2]
	// Extract major version only
	if dotIdx := strings.Index(ver, "."); dotIdx >= 0 {
		ver = ver[:dotIdx]
	}
	return ver
}

// vulnKey is used for deduplication of CVE+package entries across ecosystems.
type vulnKey struct {
	pkg      string
	cve      string
	isModule bool // the fix is a module stream's, e.g. "1:1.24.0-9.module+el9.9.0+25361+10e8035d.4"
}

func runRHEL(cfg Config) error {
	// Delta generation is not supported for RHEL — the data source is a full GCS zip
	// download with no git-based change tracking. Fail fast if callers pass delta flags.
	if cfg.ChangedFilesToday != "" || cfg.ChangedFilesYesterday != "" {
		return errors.New("--changed-files-today and --changed-files-yesterday are not supported with --platform rhel (no git-based change tracking for GCS data)")
	}

	if err := os.MkdirAll(cfg.OutputDir, 0o755); err != nil {
		return fmt.Errorf("failed to create output directory: %w", err)
	}

	targetVersions, excludedVersions := buildVersionFilter(cfg.Versions, cfg.ExcludeVersions)
	log.Printf("Processing RHEL OSV files from %s", cfg.InputDir)

	artifacts := make(map[string]*RHELArtifactData)
	// Track seen CVE+package pairs per version for deduplication across ecosystems
	seen := make(map[string]map[vulnKey]struct{})

	filesProcessed := 0
	filesSkipped := 0
	filesUnparseable := 0
	filesWithdrawn := 0

	err := filepath.WalkDir(cfg.InputDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() || !strings.HasSuffix(path, ".json") {
			return nil
		}

		osvData, err := parseOSVFile(path)
		if err != nil {
			log.Printf("Failed to parse %s: %v", path, err)
			filesSkipped++
			filesUnparseable++
			return nil
		}
		if osvData.Withdrawn != "" {
			filesWithdrawn++
			return nil
		}

		// Extract all CVE IDs from this advisory
		cveIDs := extractCVEIDs(osvData)
		if len(cveIDs) == 0 {
			filesSkipped++
			return nil
		}

		for _, affected := range osvData.Affected {
			ecosystem := affected.Package.Ecosystem
			packageName := affected.Package.Name

			rhelVer := extractRHELVersion(ecosystem)
			if rhelVer == "" {
				continue
			}

			if targetVersions != nil {
				if !targetVersions[rhelVer] {
					continue
				}
			} else if excludedVersions != nil {
				if excludedVersions[rhelVer] {
					continue
				}
			}

			introduced, fixed := extractVersionRange(affected.Ranges)

			for _, cveID := range cveIDs {
				// Deduplicate: same CVE+package can appear in baseos, appstream, crb
				if seen[rhelVer] == nil {
					seen[rhelVer] = make(map[vulnKey]struct{})
				}
				key := vulnKey{pkg: packageName, cve: cveID, isModule: strings.Contains(fixed, ".module")}
				if _, exists := seen[rhelVer][key]; exists {
					continue
				}
				seen[rhelVer][key] = struct{}{}

				vuln := ProcessedVuln{
					CVE:        cveID,
					Published:  osvData.Published,
					Modified:   osvData.Modified,
					Introduced: introduced,
					Fixed:      fixed,
					Versions:   affected.Versions,
				}

				packages, modifiedVuln := transformVuln(packageName, cveID, &vuln)
				if packages == nil {
					continue
				}
				vulnToUse := &vuln
				if modifiedVuln != nil {
					vulnToUse = modifiedVuln
				}

				for _, pkg := range packages {
					if _, exists := artifacts[rhelVer]; !exists {
						artifacts[rhelVer] = &RHELArtifactData{
							SchemaVersion:   "1.0",
							RHELVersion:     rhelVer,
							Vulnerabilities: make(map[string][]ProcessedVuln),
							OtherBuilds:     make(map[string][]ProcessedVuln),
						}
					}
					rows := artifacts[rhelVer].Vulnerabilities
					if _, exists := seen[rhelVer][vulnKey{pkg: packageName, cve: cveID, isModule: !key.isModule}]; exists {
						rows = artifacts[rhelVer].OtherBuilds
					}
					rows[pkg] = append(rows[pkg], *vulnToUse)
				}
			}
		}

		filesProcessed++
		if filesProcessed%1000 == 0 {
			log.Printf("Processed %d files...", filesProcessed)
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("error walking directory: %w", err)
	}

	log.Printf("Processed %d files, skipped %d files, ignored %d withdrawn", filesProcessed, filesSkipped, filesWithdrawn)
	log.Printf("Discovered %d RHEL versions", len(artifacts))
	if filesUnparseable > 0 {
		return fmt.Errorf("%d file(s) could not be parsed; see the log above", filesUnparseable)
	}

	for ver, artifact := range artifacts {
		artifact.Generated = cfg.GeneratedTimestamp
		artifact.TotalCVEs = countTotalRHELCVEs(artifact)
		artifact.TotalPackages = len(artifact.Vulnerabilities)

		outputFile := filepath.Join(cfg.OutputDir, fmt.Sprintf("osv-rhel-%s-%s.json.gz", ver, cfg.DateStr))

		if err := writeRHELArtifact(outputFile, artifact); err != nil {
			return fmt.Errorf("failed to write artifact for RHEL %s: %w", ver, err)
		}

		log.Printf("RHEL %s: %d packages, %d CVEs -> %s",
			ver, artifact.TotalPackages, artifact.TotalCVEs, outputFile)
	}

	return nil
}

// extractCVEIDs returns all CVE IDs from an OSV entry.
// RHEL advisories list CVEs in the "upstream" field (same as Ubuntu).
func extractCVEIDs(osv *OSVData) []string {
	var cves []string
	for _, upstream := range osv.Upstream {
		if strings.HasPrefix(upstream, "CVE-") {
			cves = append(cves, upstream)
		}
	}
	// Fallback: check Related field
	if len(cves) == 0 {
		for _, related := range osv.Related {
			if strings.HasPrefix(related, "CVE-") {
				cves = append(cves, related)
			}
		}
	}
	// Fallback: check ID itself
	if len(cves) == 0 {
		if strings.HasPrefix(osv.ID, "CVE-") {
			cves = append(cves, osv.ID)
		}
	}
	return cves
}

func countTotalRHELCVEs(artifact *RHELArtifactData) int {
	seen := make(map[string]bool)
	for _, vulns := range artifact.Vulnerabilities {
		for _, vuln := range vulns {
			seen[vuln.CVE] = true
		}
	}
	return len(seen)
}

func writeRHELArtifact(path string, artifact *RHELArtifactData) (err error) {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := file.Close(); err == nil && cerr != nil {
			err = cerr
		}
	}()

	gzWriter := gzip.NewWriter(file)
	defer func() {
		if cerr := gzWriter.Close(); err == nil && cerr != nil {
			err = cerr
		}
	}()

	encoder := json.NewEncoder(gzWriter)

	if err = encoder.Encode(artifact); err != nil {
		return err
	}

	return nil
}

func androidSeverityRank(s string) int {
	switch strings.ToLower(s) {
	case "critical":
		return 4
	case "high":
		return 3
	case "moderate", "medium":
		return 2
	case "low":
		return 1
	default:
		return 0
	}
}

// isAndroidVersion returns true if the prefix from an Android OSV range event
// looks like a real Android major version (e.g. "9", "14", "12L", "8.1").
// Must start with a digit and contain only digits, dots, and uppercase letters
// (for "12L"). This excludes unmatchable prefixes (SoCVersion, Pixel-family
// specific, Kernel, etc.) and prevents malformed values from being used in
// output filenames.
func isAndroidVersion(s string) bool {
	if len(s) == 0 || s[0] < '0' || s[0] > '9' {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && c != '.' && (c < 'A' || c > 'Z') {
			return false
		}
	}
	return true
}

// parseAndroidRangeEvent parses an Android ECOSYSTEM range event value.
// Android events are formatted as "<version-prefix>:<value>"
//
// Returns the major version and the value.
//
//	"16:2026-05-01"  -> ("16", "2026-05-01")
//	"15-next:0"      -> ("15", "0")
//	":0"             -> ("", "0")
//	"SoCVersion:..."  -> ("SoCVersion", ...)
func parseAndroidRangeEvent(event string) (majorVersion, value string) {
	idx := strings.LastIndex(event, ":")
	if idx < 0 {
		return event, ""
	}
	prefix := event[:idx]
	val := event[idx+1:]

	major := prefix
	if i := strings.Index(major, "-"); i >= 0 {
		major = major[:i]
	}

	return major, val
}

func extractAndroidCVEIDs(osv *OSVData) []string {
	var cves []string
	for _, alias := range osv.Aliases {
		if strings.HasPrefix(alias, "CVE-") {
			cves = append(cves, alias)
		}
	}
	return cves
}

func runAndroid(cfg Config) error {
	if cfg.ChangedFilesToday != "" || cfg.ChangedFilesYesterday != "" {
		return errors.New("--changed-files-today and --changed-files-yesterday are not supported with --platform android")
	}

	if err := os.MkdirAll(cfg.OutputDir, 0o755); err != nil {
		return fmt.Errorf("failed to create output directory: %w", err)
	}

	startTime := time.Now()

	targetVersions, excludedVersions := buildVersionFilter(cfg.Versions, cfg.ExcludeVersions)
	log.Printf("Processing Android OSV files from %s", cfg.InputDir)

	type androidVulnEntry struct {
		cveID    string
		fixedSPL string
		severity string
	}
	collected := make(map[string]map[string]*androidVulnEntry) // version -> cveID -> entry

	filesProcessed := 0
	filesSkipped := 0
	filesUnparseable := 0
	filesWithdrawn := 0
	skippedNonAndroid := 0
	skippedNonEcosystem := 0
	skippedNonVersion := 0
	totalAffectedEntries := 0

	err := filepath.WalkDir(cfg.InputDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}

		if d.IsDir() || !strings.HasSuffix(path, ".json") {
			return nil
		}

		osvData, err := parseOSVFile(path)
		if err != nil {
			log.Printf("Failed to parse %s: %v", path, err)
			filesSkipped++
			filesUnparseable++
			return nil
		}
		if osvData.Withdrawn != "" {
			filesWithdrawn++
			return nil
		}

		cveIDs := extractAndroidCVEIDs(osvData)
		if len(cveIDs) == 0 {
			filesSkipped++
			return nil
		}

		for _, affected := range osvData.Affected {
			totalAffectedEntries++

			if affected.Package.Ecosystem != "Android" {
				skippedNonAndroid++
				continue
			}

			severity := ""
			if affected.EcosystemSpecific != nil {
				severity = affected.EcosystemSpecific.Severity
			}

			for _, r := range affected.Ranges {
				if r.Type != "ECOSYSTEM" {
					skippedNonEcosystem++
					continue
				}

				var fixedEvents []struct {
					major    string
					fixedSPL string
				}
				for _, event := range r.Events {
					if event.Fixed == "" {
						continue
					}
					major, spl := parseAndroidRangeEvent(event.Fixed)
					if major == "" || spl == "" {
						continue
					}
					if !isAndroidVersion(major) {
						skippedNonVersion++
						continue
					}
					fixedEvents = append(fixedEvents, struct {
						major    string
						fixedSPL string
					}{major, spl})
				}

				for _, fe := range fixedEvents {
					if targetVersions != nil {
						if !targetVersions[fe.major] {
							continue
						}
					} else if excludedVersions != nil {
						if excludedVersions[fe.major] {
							continue
						}
					}

					for _, cveID := range cveIDs {
						if collected[fe.major] == nil {
							collected[fe.major] = make(map[string]*androidVulnEntry)
						}
						existing, exists := collected[fe.major][cveID]
						if !exists {
							collected[fe.major][cveID] = &androidVulnEntry{
								cveID:    cveID,
								fixedSPL: fe.fixedSPL,
								severity: severity,
							}
						} else {
							if fe.fixedSPL > existing.fixedSPL {
								// Same CVE, later fixed date — keep the latest SPL
								existing.fixedSPL = fe.fixedSPL
							}
							if androidSeverityRank(severity) > androidSeverityRank(existing.severity) {
								existing.severity = severity
							}
						}
					}
				}
			}
		}

		filesProcessed++
		if filesProcessed%500 == 0 {
			log.Printf("Processed %d files...", filesProcessed)
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("error walking directory: %w", err)
	}

	log.Printf("Processed %d files, skipped %d files, ignored %d withdrawn in %s", filesProcessed, filesSkipped, filesWithdrawn, time.Since(startTime).Round(time.Millisecond))
	log.Printf("Affected entries: %d total, skipped — non-Android ecosystem: %d, non-ECOSYSTEM range: %d, non-version prefix: %d",
		totalAffectedEntries, skippedNonAndroid, skippedNonEcosystem, skippedNonVersion)
	log.Printf("Discovered %d Android versions", len(collected))
	if filesUnparseable > 0 {
		return fmt.Errorf("%d file(s) could not be parsed; see the log above", filesUnparseable)
	}

	// Android mode always ingests the full OSV corpus (deltas are rejected
	// above), so reading zero usable files means the input is broken (wrong or
	// empty directory, or nothing parsable). Fail loudly rather than publishing a
	// release with no Android artifacts, which would silently disable Android
	// vulnerability scanning. An empty result after processing files is a
	// legitimate outcome of version filters, so that only warns.
	if filesProcessed == 0 {
		return fmt.Errorf("no Android OSV files with CVEs found in %s — check that the input directory contains valid Android OSV JSON files", cfg.InputDir)
	}

	if len(collected) == 0 {
		log.Printf("WARNING: no Android vulnerabilities collected — all entries were excluded by version filters or contained no matching version prefixes")
		return nil
	}

	totalCVEs := 0
	for _, cveMap := range collected {
		totalCVEs += len(cveMap)
	}
	log.Printf("Total Android CVEs across all versions: %d", totalCVEs)

	for ver, cveMap := range collected {
		var vulns []AndroidVuln
		for _, entry := range cveMap {
			vulns = append(vulns, AndroidVuln{
				CVE:      entry.cveID,
				FixedSPL: entry.fixedSPL,
				Severity: entry.severity,
			})
		}

		// Sort vulnerabilities by CVE for deterministic output.
		slices.SortFunc(vulns, func(a, b AndroidVuln) int {
			return strings.Compare(a.CVE, b.CVE)
		})

		artifact := &AndroidArtifactData{
			SchemaVersion:   "1.0",
			AndroidVersion:  ver,
			Generated:       cfg.GeneratedTimestamp,
			TotalCVEs:       len(vulns),
			Vulnerabilities: vulns,
		}

		outputFile := filepath.Join(cfg.OutputDir, fmt.Sprintf("osv-android-%s-%s.json.gz", ver, cfg.DateStr))

		if err := writeAndroidArtifact(outputFile, artifact); err != nil {
			return fmt.Errorf("failed to write artifact for Android %s: %w", ver, err)
		}

		log.Printf("Android %s: %d CVEs -> %s", ver, artifact.TotalCVEs, outputFile)
	}

	log.Printf("Android processing completed in %s", time.Since(startTime).Round(time.Millisecond))

	return nil
}

func writeAndroidArtifact(path string, artifact *AndroidArtifactData) (err error) {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := file.Close(); err == nil && cerr != nil {
			err = cerr
		}
	}()

	gzWriter := gzip.NewWriter(file)
	defer func() {
		if cerr := gzWriter.Close(); err == nil && cerr != nil {
			err = cerr
		}
	}()

	encoder := json.NewEncoder(gzWriter)

	if err = encoder.Encode(artifact); err != nil {
		return err
	}

	return nil
}
