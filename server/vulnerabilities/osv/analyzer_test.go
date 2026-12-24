package osv

import (
	"compress/gzip"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/vulnerabilities/oval"
	"github.com/stretchr/testify/require"
)

func TestIsPlatformSupported(t *testing.T) {
	tests := []struct {
		name     string
		platform string
		expected bool
	}{
		{
			name:     "Ubuntu lowercase",
			platform: "ubuntu",
			expected: true,
		},
		{
			name:     "Ubuntu mixed case",
			platform: "Ubuntu",
			expected: true,
		},
		{
			name:     "Ubuntu uppercase",
			platform: "UBUNTU",
			expected: true,
		},
		{
			name:     "RHEL lowercase",
			platform: "rhel",
			expected: true,
		},
		{
			name:     "RHEL uppercase",
			platform: "RHEL",
			expected: true,
		},
		{
			name:     "Windows not supported",
			platform: "windows",
			expected: false,
		},
		{
			name:     "Empty string not supported",
			platform: "",
			expected: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := IsPlatformSupported(tt.platform)
			require.Equal(t, tt.expected, result)
		})
	}
}

func TestExtractUbuntuVersion(t *testing.T) {
	tests := []struct {
		name     string
		version  string
		expected string
	}{
		{
			name:     "Ubuntu 22.04 LTS",
			version:  "22.04.8 LTS",
			expected: "2204",
		},
		{
			name:     "Ubuntu 20.04 LTS",
			version:  "20.04.1 LTS",
			expected: "2004",
		},
		{
			name:     "Ubuntu 18.04",
			version:  "18.04",
			expected: "1804",
		},
		{
			name:     "Ubuntu 24.04 no LTS suffix",
			version:  "24.04.0",
			expected: "2404",
		},
		{
			name:     "Ubuntu 16.04 with extra spaces",
			version:  "16.04.7  LTS  ",
			expected: "1604",
		},
		{
			name:     "Invalid version - single digit",
			version:  "22",
			expected: "",
		},
		{
			name:     "Empty string",
			version:  "",
			expected: "",
		},
		{
			name:     "Interim release 23.10",
			version:  "23.10",
			expected: "2310",
		},
		{
			name:     "Interim release 24.10 with patch",
			version:  "24.10.1",
			expected: "2410",
		},
		{
			name:     "Version with codename suffix",
			version:  "22.04.1 LTS (Jammy Jellyfish)",
			expected: "2204",
		},
		{
			name:     "Very old version 14.04",
			version:  "14.04.6 LTS",
			expected: "1404",
		},
		{
			name:     "Future version 25.04",
			version:  "25.04 LTS",
			expected: "2504",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := extractUbuntuVersion(tt.version)
			require.Equal(t, tt.expected, result)
		})
	}
}

func TestNormalizeKernelVersion(t *testing.T) {
	tests := []struct {
		name     string
		version  string
		expected string
	}{
		{
			name:     "Generic kernel",
			version:  "5.15.0-94-generic",
			expected: "5.15.0-94",
		},
		{
			name:     "Lowlatency kernel",
			version:  "5.15.0-94-lowlatency",
			expected: "5.15.0-94",
		},
		{
			name:     "Generic 64k kernel",
			version:  "6.8.0-31-generic-64k",
			expected: "6.8.0-31",
		},
		{
			name:     "Kernel with only one part",
			version:  "5.15.0",
			expected: "5.15.0",
		},
		{
			name:     "Empty string",
			version:  "",
			expected: "",
		},
		{
			name:     "Already normalized",
			version:  "5.15.0-94",
			expected: "5.15.0-94",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := normalizeKernelVersion(tt.version)
			require.Equal(t, tt.expected, result)
		})
	}
}

func TestKernelVersionMatches(t *testing.T) {
	tests := []struct {
		name            string
		softwareVersion string
		osvVersion      string
		expected        bool
	}{
		{
			name:            "Exact match after normalization",
			softwareVersion: "5.15.0-94-generic",
			osvVersion:      "5.15.0-94",
			expected:        true,
		},
		{
			name:            "OSV version with build number",
			softwareVersion: "5.15.0-94-generic",
			osvVersion:      "5.15.0-94.104",
			expected:        true,
		},
		{
			name:            "OSV version with different build",
			softwareVersion: "5.15.0-94-lowlatency",
			osvVersion:      "5.15.0-94.103",
			expected:        true,
		},
		{
			name:            "Different kernel versions",
			softwareVersion: "5.15.0-93-generic",
			osvVersion:      "5.15.0-94.104",
			expected:        false,
		},
		{
			name:            "Different major versions",
			softwareVersion: "6.8.0-31-generic",
			osvVersion:      "5.15.0-94.104",
			expected:        false,
		},
		{
			name:            "OSV prefix but not with dot",
			softwareVersion: "5.15.0-94-generic",
			osvVersion:      "5.15.0-941",
			expected:        false,
		},
		{
			name:            "Exact match without normalization needed",
			softwareVersion: "5.15.0-94",
			osvVersion:      "5.15.0-94",
			expected:        true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := kernelVersionMatches(tt.softwareVersion, tt.osvVersion)
			require.Equal(t, tt.expected, result)
		})
	}
}

func TestIsVulnerable(t *testing.T) {
	tests := []struct {
		name            string
		softwareVersion string
		vuln            OSVVulnerability
		isKernelPackage bool
		expected        bool
	}{
		{
			name:            "Kernel - version in explicit list",
			softwareVersion: "5.15.0-94-generic",
			vuln: OSVVulnerability{
				CVE:      "CVE-2024-1234",
				Versions: []string{"5.15.0-94.104", "5.15.0-93.103"},
			},
			isKernelPackage: true,
			expected:        true,
		},
		{
			name:            "Kernel - version not in list",
			softwareVersion: "5.15.0-95-generic",
			vuln: OSVVulnerability{
				CVE:      "CVE-2024-1234",
				Versions: []string{"5.15.0-94.104", "5.15.0-93.103"},
			},
			isKernelPackage: true,
			expected:        false,
		},
		{
			name:            "Regular package - exact version match",
			softwareVersion: "1.2.3-4ubuntu1",
			vuln: OSVVulnerability{
				CVE:      "CVE-2024-5678",
				Versions: []string{"1.2.3-4ubuntu1", "1.2.3-3ubuntu1"},
			},
			isKernelPackage: false,
			expected:        true,
		},
		{
			name:            "Regular package - no match",
			softwareVersion: "1.2.3-5ubuntu1",
			vuln: OSVVulnerability{
				CVE:      "CVE-2024-5678",
				Versions: []string{"1.2.3-4ubuntu1", "1.2.3-3ubuntu1"},
			},
			isKernelPackage: false,
			expected:        false,
		},
		{
			name:            "Range - vulnerable (in range)",
			softwareVersion: "2.0.0",
			vuln: OSVVulnerability{
				CVE:        "CVE-2024-9999",
				Introduced: "1.0.0",
				Fixed:      "3.0.0",
			},
			isKernelPackage: false,
			expected:        true,
		},
		{
			name:            "Range - not vulnerable (below introduced)",
			softwareVersion: "0.9.0",
			vuln: OSVVulnerability{
				CVE:        "CVE-2024-9999",
				Introduced: "1.0.0",
				Fixed:      "3.0.0",
			},
			isKernelPackage: false,
			expected:        false,
		},
		{
			name:            "Range - not vulnerable (at or above fixed)",
			softwareVersion: "3.0.0",
			vuln: OSVVulnerability{
				CVE:        "CVE-2024-9999",
				Introduced: "1.0.0",
				Fixed:      "3.0.0",
			},
			isKernelPackage: false,
			expected:        false,
		},
		{
			name:            "Range - vulnerable from zero",
			softwareVersion: "0.5.0",
			vuln: OSVVulnerability{
				CVE:   "CVE-2024-8888",
				Fixed: "1.0.0",
			},
			isKernelPackage: false,
			expected:        true,
		},
		{
			name:            "Range - no fixed version (vulnerable)",
			softwareVersion: "2.0.0",
			vuln: OSVVulnerability{
				CVE:        "CVE-2024-7777",
				Introduced: "1.0.0",
			},
			isKernelPackage: false,
			expected:        true,
		},
		{
			name:            "Range - Ubuntu revision numbers compare numerically",
			softwareVersion: "1.0-2ubuntu9",
			vuln: OSVVulnerability{
				CVE:   "CVE-2024-5555",
				Fixed: "1.0-2ubuntu10",
			},
			isKernelPackage: false,
			expected:        true,
		},
		{
			name:            "Range - rebuild suffix after the fixed revision is not vulnerable",
			softwareVersion: "10.5.0-4ubuntu2.1cross1",
			vuln: OSVVulnerability{
				CVE:   "CVE-2024-5555",
				Fixed: "10.5.0-4ubuntu2cross1",
			},
			isKernelPackage: false,
			expected:        false,
		},
		{
			name:            "Range - tilde pre-release sorts before the fix",
			softwareVersion: "2.4~rc1-1",
			vuln: OSVVulnerability{
				CVE:   "CVE-2024-5555",
				Fixed: "2.4-1",
			},
			isKernelPackage: false,
			expected:        true,
		},
		{
			name:            "Range - higher epoch is not vulnerable",
			softwareVersion: "1:1.0-1",
			vuln: OSVVulnerability{
				CVE:   "CVE-2024-5555",
				Fixed: "2.0-1",
			},
			isKernelPackage: false,
			expected:        false,
		},
		{
			name:            "Empty versions list with no range (vulnerable by default)",
			softwareVersion: "1.0.0",
			vuln: OSVVulnerability{
				CVE: "CVE-2024-6666",
			},
			isKernelPackage: false,
			expected:        true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := isVulnerable(tt.softwareVersion, tt.vuln, tt.isKernelPackage)
			require.Equal(t, tt.expected, result)
		})
	}
}

func TestMatchSoftwareToOSV(t *testing.T) {
	tests := []struct {
		name     string
		software []fleet.Software
		artifact *OSVArtifact
		expected []fleet.SoftwareVulnerability
	}{
		{
			name: "Kernel package mapping",
			software: []fleet.Software{
				{ID: 1, Name: "linux-image-5.15.0-94-generic", Version: "5.15.0-94-generic"},
				{ID: 2, Name: "linux-signed-image-5.15.0-94-generic", Version: "5.15.0-94-generic"},
			},
			artifact: &OSVArtifact{
				Vulnerabilities: map[string][]OSVVulnerability{
					"linux": {
						{CVE: "CVE-2024-1111", Versions: []string{"5.15.0-94.104"}},
					},
				},
			},
			expected: []fleet.SoftwareVulnerability{
				{SoftwareID: 1, CVE: "CVE-2024-1111"},
				{SoftwareID: 2, CVE: "CVE-2024-1111"},
			},
		},
		{
			name: "Regular package exact match",
			software: []fleet.Software{
				{ID: 1, Name: "curl", Version: "7.68.0-1ubuntu2.21"},
			},
			artifact: &OSVArtifact{
				Vulnerabilities: map[string][]OSVVulnerability{
					"curl": {
						{CVE: "CVE-2024-2222", Versions: []string{"7.68.0-1ubuntu2.21"}},
					},
				},
			},
			expected: []fleet.SoftwareVulnerability{
				{SoftwareID: 1, CVE: "CVE-2024-2222"},
			},
		},
		{
			name: "Package not in artifact",
			software: []fleet.Software{
				{ID: 1, Name: "unknown-package", Version: "1.0.0"},
			},
			artifact: &OSVArtifact{
				Vulnerabilities: map[string][]OSVVulnerability{
					"curl": {
						{CVE: "CVE-2024-2222", Versions: []string{"7.68.0-1ubuntu2.21"}},
					},
				},
			},
			expected: []fleet.SoftwareVulnerability{},
		},
		{
			name: "Multiple vulnerabilities for same package",
			software: []fleet.Software{
				{ID: 1, Name: "openssl", Version: "1.1.1f-1ubuntu2.20"},
			},
			artifact: &OSVArtifact{
				Vulnerabilities: map[string][]OSVVulnerability{
					"openssl": {
						{CVE: "CVE-2024-3333", Versions: []string{"1.1.1f-1ubuntu2.20"}},
						{CVE: "CVE-2024-4444", Versions: []string{"1.1.1f-1ubuntu2.20"}},
					},
				},
			},
			expected: []fleet.SoftwareVulnerability{
				{SoftwareID: 1, CVE: "CVE-2024-3333"},
				{SoftwareID: 1, CVE: "CVE-2024-4444"},
			},
		},
		{
			name: "Version doesn't match",
			software: []fleet.Software{
				{ID: 1, Name: "curl", Version: "7.68.0-1ubuntu2.22"},
			},
			artifact: &OSVArtifact{
				Vulnerabilities: map[string][]OSVVulnerability{
					"curl": {
						{CVE: "CVE-2024-2222", Versions: []string{"7.68.0-1ubuntu2.21"}},
					},
				},
			},
			expected: []fleet.SoftwareVulnerability{},
		},
		{
			name: "Kernel headers should not map to linux",
			software: []fleet.Software{
				{ID: 1, Name: "linux-headers-5.15.0-94", Version: "5.15.0-94-generic"},
			},
			artifact: &OSVArtifact{
				Vulnerabilities: map[string][]OSVVulnerability{
					"linux": {
						{CVE: "CVE-2024-1111", Versions: []string{"5.15.0-94.104"}},
					},
				},
			},
			expected: []fleet.SoftwareVulnerability{},
		},
		{
			name: "Range-based vulnerability matching",
			software: []fleet.Software{
				{ID: 1, Name: "apache2", Version: "2.4.41"},
			},
			artifact: &OSVArtifact{
				Vulnerabilities: map[string][]OSVVulnerability{
					"apache2": {
						{CVE: "CVE-2024-5555", Introduced: "2.4.0", Fixed: "2.4.50"},
					},
				},
			},
			expected: []fleet.SoftwareVulnerability{
				{SoftwareID: 1, CVE: "CVE-2024-5555", ResolvedInVersion: ptr.String("2.4.50")},
			},
		},
		{
			name: "Range-based vulnerability matching with multiple fixed versions",
			software: []fleet.Software{
				{ID: 1, Name: "apache2", Version: "2.4.41"},
			},
			artifact: &OSVArtifact{
				Vulnerabilities: map[string][]OSVVulnerability{
					"apache2": {
						{CVE: "CVE-2024-5555", Introduced: "2.4.0", Fixed: "2.4.50"},
						{CVE: "CVE-2024-6666", Introduced: "2.4.10", Fixed: "2.4.48"},
					},
				},
			},
			expected: []fleet.SoftwareVulnerability{
				{SoftwareID: 1, CVE: "CVE-2024-5555", ResolvedInVersion: ptr.String("2.4.50")},
				{SoftwareID: 1, CVE: "CVE-2024-6666", ResolvedInVersion: ptr.String("2.4.48")},
			},
		},
		{
			name: "emacs-common not vulnerable",
			software: []fleet.Software{
				{ID: 60992, Name: "emacs-common", Version: "1:29.3+1-1ubuntu2"},
			},
			artifact: &OSVArtifact{
				Vulnerabilities: map[string][]OSVVulnerability{
					// This avoids OVAL's false positive from USN grouping where
					// CVE-2024-30205 was incorrectly applied to emacs-common
					// because it was grouped with emacs in the same USN advisory
					"emacs": {
						{CVE: "CVE-2024-30205", Versions: []string{"1:26.3+1-1ubuntu2"}},
					},
				},
			},
			expected: []fleet.SoftwareVulnerability{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := matchSoftwareToOSV(tt.software, tt.artifact)
			require.ElementsMatch(t, tt.expected, result)
		})
	}
}

// An artifact with no vulnerability data would mark every existing OSV vulnerability for
// matching software as remediated, so the loaders refuse one. It usually means the download
// was corrupted.
func TestLoadArtifactRejectsEmpty(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	tests := []struct {
		name string
		file string
		body string
		load func(dir string) error
	}{
		{
			name: "ubuntu",
			file: "osv-ubuntu-2204-2026-03-30.json.gz",
			body: `{"schema_version":"1.0.0","ubuntu_version":"2204","generated":"2026-03-30T00:00:00Z","total_cves":0,"total_packages":0,"vulnerabilities":{}}`,
			load: func(dir string) error {
				ver := fleet.OSVersion{Name: "Ubuntu 22.04.8 LTS", Version: "22.04.8 LTS"}
				_, err := loadOSVArtifact(t.Context(), ver, dir, logger, time.Time{})
				return err
			},
		},
		{
			name: "rhel",
			file: "osv-rhel-9-2026-04-08.json.gz",
			body: `{"schema_version":"1.0.0","rhel_version":"9","generated":"2026-04-08T00:00:00Z","total_cves":0,"total_packages":0,"vulnerabilities":{}}`,
			load: func(dir string) error {
				ver := fleet.OSVersion{Name: "Red Hat Enterprise Linux 9.0.0", Version: "9.0.0"}
				_, err := loadRHELOSVArtifact(t.Context(), ver, dir, logger, time.Time{})
				return err
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			f, err := os.Create(filepath.Join(dir, tt.file))
			require.NoError(t, err)
			gz := gzip.NewWriter(f)
			_, err = gz.Write([]byte(tt.body))
			require.NoError(t, err)
			require.NoError(t, gz.Close())
			require.NoError(t, f.Close())

			err = tt.load(dir)
			require.Error(t, err)
			require.Contains(t, err.Error(), "no vulnerabilities")
		})
	}
}

func TestLoadOSVArtifactZeroTimeUsesLatest(t *testing.T) {
	tmpDir := t.TempDir()

	// Create artifacts with different dates
	artifacts := []struct {
		filename string
		age      int
	}{
		{"osv-ubuntu-2204-2026-03-28.json.gz", 3}, // Older
		{"osv-ubuntu-2204-2026-03-30.json.gz", 1}, // Newer (should be selected)
	}

	for _, a := range artifacts {
		path := filepath.Join(tmpDir, a.filename)

		// Create a minimal valid gzipped JSON artifact
		f, err := os.Create(path)
		require.NoError(t, err)

		gz := gzip.NewWriter(f)
		_, err = gz.Write([]byte(`{"schema_version":"1.0.0","ubuntu_version":"2204","generated":"2026-03-30T00:00:00Z","total_cves":1,"total_packages":1,"vulnerabilities":{"openssl":[{"cve":"CVE-2024-0001","published":"2024-01-01T00:00:00Z","modified":"2024-01-01T00:00:00Z","details":"x","introduced":"0","fixed":"1.0"}]}}`))
		require.NoError(t, err)
		gz.Close()
		f.Close()

		// Set modification time
		modTime := time.Now().Add(-time.Duration(a.age) * 24 * time.Hour)
		err = os.Chtimes(path, modTime, modTime)
		require.NoError(t, err)
	}

	// Test with zero time (simulates DisableDataSync=true)
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ver := fleet.OSVersion{Name: "Ubuntu 22.04.8 LTS", Version: "22.04.8 LTS"}

	artifact, err := loadOSVArtifact(ctx, ver, tmpDir, logger, time.Time{})
	require.NoError(t, err)
	require.NotNil(t, artifact)

	// Verify it loaded successfully (artifact should have schema_version)
	require.Equal(t, "1.0.0", artifact.SchemaVersion)
}

func TestExtractRHELMajorVersion(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{"RHEL 9.4.0", "9.4.0", "9"},
		{"RHEL 8.10.0", "8.10.0", "8"},
		{"RHEL 7.9.0", "7.9.0", "7"},
		{"Major only", "9", "9"},
		{"Empty string", "", ""},
		{"Whitespace", "  9.4.0  ", "9"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.expected, extractRHELMajorVersion(tt.input))
		})
	}
}

func TestIsVulnerableRPM(t *testing.T) {
	tests := []struct {
		name     string
		version  string
		release  string
		epoch    *uint32
		vuln     OSVVulnerability
		expected bool
	}{
		{
			name:    "vulnerable - older than fixed",
			version: "2.1.3", release: "3.el9",
			vuln:     OSVVulnerability{Fixed: "0:2.1.3-4.el9_1", Introduced: "0"},
			expected: true,
		},
		{
			name:    "not vulnerable - at fixed version",
			version: "2.1.3", release: "4.el9_1",
			vuln:     OSVVulnerability{Fixed: "0:2.1.3-4.el9_1", Introduced: "0"},
			expected: false,
		},
		{
			name:    "not vulnerable - newer than fixed",
			version: "2.1.3", release: "5.el9_2",
			vuln:     OSVVulnerability{Fixed: "0:2.1.3-4.el9_1", Introduced: "0"},
			expected: false,
		},
		{
			name:    "vulnerable - no release field",
			version: "1.0.0", release: "",
			vuln:     OSVVulnerability{Fixed: "0:2.0.0-1.el9", Introduced: "0"},
			expected: true,
		},
		{
			name:    "vulnerable - no fixed version (still affected)",
			version: "1.0.0", release: "1.el9",
			vuln:     OSVVulnerability{Introduced: "0"},
			expected: true,
		},
		{
			name:    "not vulnerable - below introduced",
			version: "0.9.0", release: "1.el9",
			vuln:     OSVVulnerability{Fixed: "0:2.0.0-1.el9", Introduced: "0:1.0.0-1.el9"},
			expected: false,
		},
		{
			name:    "vulnerable - kernel version with epoch",
			version: "5.14.0", release: "503.26.1.el9_5",
			vuln:     OSVVulnerability{Fixed: "0:5.14.0-611.8.1.el9_7", Introduced: "0"},
			expected: true,
		},
		{
			name:    "not vulnerable - kernel at fixed",
			version: "5.14.0", release: "611.8.1.el9_7",
			vuln:     OSVVulnerability{Fixed: "0:5.14.0-611.8.1.el9_7", Introduced: "0"},
			expected: false,
		},
		{
			name:    "not vulnerable - epoch package newer than epoch fix",
			version: "9.0.117", release: "2.el9_8", epoch: new(uint32(1)),
			vuln:     OSVVulnerability{Fixed: "1:9.0.62-11.el9_2.3", Introduced: "0"},
			expected: false,
		},
		{
			name:    "vulnerable - epoch package older than epoch fix",
			version: "9.0.50", release: "1.el9", epoch: new(uint32(1)),
			vuln:     OSVVulnerability{Fixed: "1:9.0.62-11.el9_2.3", Introduced: "0"},
			expected: true,
		},
		{
			name:    "not vulnerable - higher epoch wins over lower version",
			version: "1.0.0", release: "1.el9", epoch: new(uint32(2)),
			vuln:     OSVVulnerability{Fixed: "1:9.0.0-1.el9", Introduced: "0"},
			expected: false,
		},
		{
			name:    "vulnerable - epoch package between epoch introduced and fix",
			version: "9.0.50", release: "1.el9", epoch: new(uint32(1)),
			vuln:     OSVVulnerability{Fixed: "1:9.0.62-11.el9_2.3", Introduced: "1:9.0.0-1.el9"},
			expected: true,
		},
		{
			name:    "vulnerable - no epoch is epoch 0, below an epoch fix",
			version: "9.0.117", release: "2.el9_8",
			vuln:     OSVVulnerability{Fixed: "1:9.0.62-11.el9_2.3", Introduced: "0"},
			expected: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.expected, isVulnerableRPM(buildRPMVer(fleet.Software{Version: tt.version, Release: tt.release, Epoch: tt.epoch}), tt.vuln))
		})
	}
}

func TestMatchSoftwareToRHELOSV(t *testing.T) {
	artifact := &RHELOSVArtifact{
		RHELVersion: "9",
		Vulnerabilities: map[string][]OSVVulnerability{
			"curl": {
				{CVE: "CVE-2024-1234", Fixed: "0:7.76.1-29.el9_4.2", Introduced: "0"},
			},
			"kernel": {
				{CVE: "CVE-2025-5678", Fixed: "0:5.14.0-611.8.1.el9_7", Introduced: "0"},
			},
			"mod_ssl": {
				{CVE: "CVE-2024-38475", Fixed: "1:2.4.57-11.el9_4", Introduced: "0"},
			},
		},
	}

	t.Run("regular package match", func(t *testing.T) {
		software := []fleet.Software{
			{ID: 1, Name: "curl", Version: "7.76.1", Release: "26.el9_3.2"},
		}
		result := matchSoftwareToRHELOSV(software, artifact)
		require.Len(t, result, 1)
		require.Equal(t, "CVE-2024-1234", result[0].CVE)
		require.Equal(t, uint(1), result[0].SoftwareID)
		require.NotNil(t, result[0].ResolvedInVersion)
		require.Equal(t, "0:7.76.1-29.el9_4.2", *result[0].ResolvedInVersion)
	})

	t.Run("package not in artifact", func(t *testing.T) {
		software := []fleet.Software{
			{ID: 2, Name: "nginx", Version: "1.0", Release: "1.el9"},
		}
		result := matchSoftwareToRHELOSV(software, artifact)
		require.Empty(t, result)
	})

	t.Run("kernel-core maps to kernel", func(t *testing.T) {
		software := []fleet.Software{
			{ID: 3, Name: "kernel-core", Version: "5.14.0", Release: "503.26.1.el9_5"},
		}
		result := matchSoftwareToRHELOSV(software, artifact)
		require.Len(t, result, 1)
		require.Equal(t, "CVE-2025-5678", result[0].CVE)
		require.NotNil(t, result[0].ResolvedInVersion)
		require.Equal(t, "0:5.14.0-611.8.1.el9_7", *result[0].ResolvedInVersion)
	})

	t.Run("kernel-modules maps to kernel", func(t *testing.T) {
		software := []fleet.Software{
			{ID: 4, Name: "kernel-modules", Version: "5.14.0", Release: "503.26.1.el9_5"},
		}
		result := matchSoftwareToRHELOSV(software, artifact)
		require.Len(t, result, 1)
		require.Equal(t, "CVE-2025-5678", result[0].CVE)
	})

	t.Run("kernel-debug-core maps to kernel", func(t *testing.T) {
		software := []fleet.Software{
			{ID: 5, Name: "kernel-debug-core", Version: "5.14.0", Release: "503.26.1.el9_5"},
		}
		result := matchSoftwareToRHELOSV(software, artifact)
		require.Len(t, result, 1)
		require.Equal(t, "CVE-2025-5678", result[0].CVE)
	})

	t.Run("patched kernel not vulnerable", func(t *testing.T) {
		software := []fleet.Software{
			{ID: 6, Name: "kernel-core", Version: "5.14.0", Release: "611.8.1.el9_7"},
		}
		result := matchSoftwareToRHELOSV(software, artifact)
		require.Empty(t, result)
	})

	t.Run("patched package with epoch not vulnerable", func(t *testing.T) {
		software := []fleet.Software{
			{ID: 8, Name: "mod_ssl", Version: "2.4.62", Release: "13.el9_8.1", Epoch: new(uint32(1))},
		}
		result := matchSoftwareToRHELOSV(software, artifact)
		require.Empty(t, result)
	})

	t.Run("patched curl not vulnerable", func(t *testing.T) {
		software := []fleet.Software{
			{ID: 7, Name: "curl", Version: "7.76.1", Release: "29.el9_4.2"},
		}
		result := matchSoftwareToRHELOSV(software, artifact)
		require.Empty(t, result)
	})
}

func TestMatchSoftwareToRHELOSVModuleStreams(t *testing.T) {
	// Real RHEL 9 builds: nginx 1.20 is the regular package, 1.24 and 1.26 are module streams.
	const (
		regularFix = "2:1.20.1-32.el9_9.2"
		moduleFix  = "2:1.26.3-10.module+el9.9.0+25360+9b756829.4"
	)
	epoch := new(uint32(2))
	patched := fleet.Software{Name: "nginx", Version: "1.20.1", Release: "32.el9_9.2", Epoch: epoch}
	unpatched := fleet.Software{Name: "nginx", Version: "1.20.1", Release: "28.el9_8.2", Epoch: epoch}
	unpatchedModule := fleet.Software{Name: "nginx", Version: "1.26.3", Release: "9.module+el9.8.0+24845+a897661e.4", Epoch: epoch}

	rows := func(fixed string) string {
		return `{"nginx":[{"cve":"CVE-2026-0001","introduced":"0","fixed":"` + fixed + `"}]}`
	}
	feed := func(first, other string) string {
		return `{"vulnerabilities":` + rows(first) + `,"other_builds":` + rows(other) + `}`
	}

	tests := []struct {
		name       string
		feed       string
		installed  fleet.Software
		resolvedIn string // empty when not vulnerable
	}{
		{
			name:      "patched package",
			feed:      feed(moduleFix, regularFix),
			installed: patched,
		},
		{
			name:       "unpatched package",
			feed:       feed(moduleFix, regularFix),
			installed:  unpatched,
			resolvedIn: regularFix,
		},
		{
			name:       "unpatched package with a higher epoch than the module stream",
			feed:       feed("1:1.24.0-7.module+el9.8.0+24379+0344c460.2", "2:1.20.1-28.el9_8.3"),
			installed:  unpatched,
			resolvedIn: "2:1.20.1-28.el9_8.3",
		},
		{
			name:      "fixed only in a module stream",
			feed:      `{"vulnerabilities":` + rows(moduleFix) + `,"other_builds":{}}`,
			installed: patched,
		},
		{
			name:       "unpatched module build",
			feed:       feed(regularFix, moduleFix),
			installed:  unpatchedModule,
			resolvedIn: moduleFix,
		},
		{
			name:       "unpatched AlmaLinux module build",
			feed:       feed(moduleFix, regularFix),
			installed:  fleet.Software{Name: "nginx", Version: "1.26.3", Release: "9.module_el9.8.0+309+b8a3c30d.4", Epoch: epoch},
			resolvedIn: moduleFix,
		},
		{
			// It can't say whether the regular package was fixed, so it must keep reporting the CVE.
			name:       "feed from before other_builds",
			feed:       `{"vulnerabilities":` + rows(moduleFix) + `}`,
			installed:  patched,
			resolvedIn: moduleFix,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var artifact RHELOSVArtifact
			readTestArtifact(t, OSVRHELFilePrefix, "9", tt.feed, &artifact)

			var expected []fleet.SoftwareVulnerability
			if tt.resolvedIn != "" {
				expected = []fleet.SoftwareVulnerability{{CVE: "CVE-2026-0001", ResolvedInVersion: &tt.resolvedIn}}
			}
			require.Equal(t, expected, matchSoftwareToRHELOSV([]fleet.Software{tt.installed}, &artifact))
		})
	}

	t.Run("no fix yet", func(t *testing.T) {
		var artifact RHELOSVArtifact
		readTestArtifact(t, OSVRHELFilePrefix, "9", `{"vulnerabilities":`+rows("")+`,"other_builds":{}}`, &artifact)

		for _, sw := range []fleet.Software{unpatched, unpatchedModule} {
			require.Equal(t, []fleet.SoftwareVulnerability{{CVE: "CVE-2026-0001"}}, matchSoftwareToRHELOSV([]fleet.Software{sw}, &artifact))
		}
	})
}

// TestAnalyzeOSVScopesToPackageSources guards the source filter: without it a Go binary or npm
// package named like a distro package is compared against distro advisories.
func TestAnalyzeOSVScopesToPackageSources(t *testing.T) {
	ds := new(mock.Store)

	var requestedSources []string
	ds.ListSoftwareForVulnDetectionByOSVersionFunc = func(
		ctx context.Context, osVer fleet.OSVersion, sources []string,
	) ([]fleet.Software, error) {
		requestedSources = sources
		return nil, nil
	}

	ver := fleet.OSVersion{Platform: "ubuntu", Name: "Ubuntu 22.04.1 LTS"}
	matcher := func([]fleet.Software) []fleet.SoftwareVulnerability { return nil }

	_, err := analyzeOSV(t.Context(), ds, ver, fleet.UbuntuOSVSource, matcher, false, slog.New(slog.DiscardHandler))
	require.NoError(t, err)

	require.Equal(t, oval.SupportedSoftwareSources, requestedSources)
}
