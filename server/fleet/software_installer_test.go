package fleet

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/stretchr/testify/require"
)

func TestTempFileReader(t *testing.T) {
	content1And2 := "Hello, World!"
	tfr1, err := NewTempFileReader(strings.NewReader(content1And2), t.TempDir)
	require.NoError(t, err)
	tfr2, err := NewTempFileReader(strings.NewReader(content1And2), t.TempDir)
	require.NoError(t, err)

	content3 := "Hello, Temp!"
	keepFile, err := os.CreateTemp(t.TempDir(), "test")
	require.NoError(t, err)
	_, err = io.Copy(keepFile, strings.NewReader(content3))
	require.NoError(t, err)
	err = keepFile.Close()
	require.NoError(t, err)
	tfr3, err := NewKeepFileReader(keepFile.Name())
	require.NoError(t, err)

	b, err := io.ReadAll(tfr1)
	require.NoError(t, err)
	require.Equal(t, content1And2, string(b))
	b, err = io.ReadAll(tfr2)
	require.NoError(t, err)
	require.Equal(t, content1And2, string(b))

	// rewind and read again gets the same content
	err = tfr1.Rewind()
	require.NoError(t, err)
	b, err = io.ReadAll(tfr1)
	require.NoError(t, err)
	require.Equal(t, content1And2, string(b))

	// tfr2 is at EOF, so it reads nothing
	b, err = io.ReadAll(tfr2)
	require.NoError(t, err)
	require.Equal(t, "", string(b))

	b, err = io.ReadAll(tfr3)
	require.NoError(t, err)
	require.Equal(t, content3, string(b))

	// closing deletes the file
	err = tfr1.Close()
	require.NoError(t, err)
	_, err = os.Stat(tfr1.Name())
	require.True(t, os.IsNotExist(err))

	// tfr2 still exists
	_, err = os.Stat(tfr2.Name())
	require.False(t, os.IsNotExist(err))

	// tfr3 still exists even after Close
	err = tfr3.Close()
	require.NoError(t, err)
	_, err = os.Stat(tfr3.Name())
	require.False(t, os.IsNotExist(err))
}

func TestForMyDevicePage(t *testing.T) {
	var iconUrl *string
	var hostSoftwareInstaller HostSoftwareWithInstaller

	testCases := []struct {
		name     string
		before   func()
		testFunc func(*testing.T)
	}{
		{
			name: "no icon",
			before: func() {
				iconUrl = nil
				hostSoftwareInstaller = HostSoftwareWithInstaller{
					IconUrl: iconUrl,
					ID:      1,
				}
			},
			testFunc: func(t *testing.T) {
				hostSoftwareInstaller.ForMyDevicePage("token")
				require.Nil(t, hostSoftwareInstaller.IconUrl)
			},
		},
		{
			name: "not fleet custom icon url",
			before: func() {
				iconUrl = ptr.String("https://example.com/icon.png")
				hostSoftwareInstaller = HostSoftwareWithInstaller{
					IconUrl: iconUrl,
					ID:      1,
				}
			},
			testFunc: func(t *testing.T) {
				hostSoftwareInstaller.ForMyDevicePage("token")
				require.NotNil(t, hostSoftwareInstaller.IconUrl)
				require.Equal(t, *iconUrl, *hostSoftwareInstaller.IconUrl)
			},
		},
		{
			name: "matching custom icon url",
			before: func() {
				iconUrl = ptr.String("/api/latest/fleet/software/titles/42/icon?fleet_id=7")
				hostSoftwareInstaller = HostSoftwareWithInstaller{
					IconUrl: iconUrl,
					ID:      1,
				}
			},
			testFunc: func(t *testing.T) {
				auth := "71f0c624-497c-4dc4-aedf-6cedddcc643d"
				expectedIconUrl := fmt.Sprintf("/api/latest/fleet/device/%s/software/titles/%d/icon", auth, hostSoftwareInstaller.ID)
				hostSoftwareInstaller.ForMyDevicePage(auth)
				require.NotNil(t, hostSoftwareInstaller.IconUrl)
				require.Equal(t, expectedIconUrl, *hostSoftwareInstaller.IconUrl)
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			tc.before()
			tc.testFunc(t)
		})
	}
}

func TestSoftwareInstallerPlatformFromExtension(t *testing.T) {
	testCases := []struct {
		ext      string
		expected string
		wantErr  bool
	}{
		// Existing supported extensions
		{".pkg", "darwin", false},
		{"pkg", "darwin", false},
		{".deb", "linux", false},
		{"deb", "linux", false},
		{".rpm", "linux", false},
		{"rpm", "linux", false},
		{".tar.gz", "linux", false},
		{"tar.gz", "linux", false},
		{".exe", "windows", false},
		{"exe", "windows", false},
		{".msi", "windows", false},
		{"msi", "windows", false},
		{".zip", "windows", false},
		{"zip", "windows", false},

		// New script extensions
		{".sh", "linux", false},
		{"sh", "linux", false},
		{".ps1", "windows", false},
		{"ps1", "windows", false},
		{".py", "linux", false},
		{"py", "linux", false},

		// Unsupported extensions (msix is fleet-maintained only, not custom upload)
		{".msix", "", true},
		{"msix", "", true},
		{".txt", "", true},
		{"", "", true},
	}

	for _, tc := range testCases {
		t.Run(tc.ext, func(t *testing.T) {
			result, err := SoftwareInstallerPlatformFromExtension(tc.ext)
			if tc.wantErr {
				require.Error(t, err)
				require.Contains(t, err.Error(), "unsupported file type")
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.expected, result)
			}
		})
	}
}

func TestAllowedSetupExperiencePlatforms(t *testing.T) {
	testCases := []struct {
		ext      string
		platform string
		expected []string
	}{
		{".py", "darwin", []string{"darwin", "linux"}},
		{"py", "linux", []string{"darwin", "linux"}},
		{".sh", "darwin", []string{"darwin", "linux"}},
		{"sh", "linux", []string{"darwin", "linux"}},
		{".ps1", "windows", nil},
		{"ps1", "windows", nil},
		{".exe", "windows", nil},
		{"exe", "windows", nil},
		{"", "", nil},
		{"ipa", "ios", []string{"ios", "ipados"}},
		{"ipa", "ipados", []string{"ios", "ipados"}},
		{".ipa", "tvos", []string{"tvos"}},
	}

	for _, tc := range testCases {
		t.Run(tc.ext+" "+tc.platform, func(t *testing.T) {
			result := AllowedSetupExperiencePlatforms(tc.ext, tc.platform)
			require.Equal(t, tc.expected, result)
		})
	}
}

func TestSofwareInstallerSourceFromExtensionAndName(t *testing.T) {
	testCases := []struct {
		ext      string
		name     string
		expected string
		wantErr  bool
	}{
		// Existing supported extensions
		{".deb", "package.deb", "deb_packages", false},
		{"deb", "package.deb", "deb_packages", false},
		{".rpm", "package.rpm", "rpm_packages", false},
		{"rpm", "package.rpm", "rpm_packages", false},
		{".exe", "installer.exe", "programs", false},
		{"exe", "installer.exe", "programs", false},
		{".msi", "installer.msi", "programs", false},
		{"msi", "installer.msi", "programs", false},
		{".zip", "installer.zip", "programs", false},
		{"zip", "installer.zip", "programs", false},
		{".pkg", "package.pkg", "pkg_packages", false},
		{"pkg", "package.pkg", "pkg_packages", false},
		{".pkg", "app.app", "apps", false},
		{"pkg", "application.app", "apps", false},
		{".tar.gz", "archive.tar.gz", "tgz_packages", false},
		{"tar.gz", "archive.tar.gz", "tgz_packages", false},

		// New script extensions
		{".sh", "script.sh", "sh_packages", false},
		{"sh", "setup.sh", "sh_packages", false},
		{".ps1", "script.ps1", "ps1_packages", false},
		{"ps1", "setup.ps1", "ps1_packages", false},
		{".py", "script.py", "py_packages", false},
		{"py", "setup.py", "py_packages", false},

		// Unsupported extensions (msix is fleet-maintained only, not custom upload)
		{".msix", "app.msix", "", true},
		{"msix", "app.msix", "", true},
		{".txt", "readme.txt", "", true},
		{"", "noext", "", true},
	}

	for _, tc := range testCases {
		t.Run(fmt.Sprintf("%s_%s", tc.ext, tc.name), func(t *testing.T) {
			result, err := SofwareInstallerSourceFromExtensionAndName(tc.ext, tc.name)
			if tc.wantErr {
				require.Error(t, err)
				require.Contains(t, err.Error(), "unsupported file type")
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.expected, result)
			}
		})
	}
}

func TestIsScriptPackage(t *testing.T) {
	testCases := []struct {
		ext      string
		expected bool
	}{
		// Script extensions - should return true
		{".sh", true},
		{"sh", true},
		{".ps1", true},
		{"ps1", true},
		{".py", true},
		{"py", true},

		// Non-script extensions - should return false
		{".pkg", false},
		{"pkg", false},
		{".deb", false},
		{"deb", false},
		{".rpm", false},
		{"rpm", false},
		{".exe", false},
		{"exe", false},
		{".msi", false},
		{"msi", false},
		{".tar.gz", false},
		{"tar.gz", false},

		// Edge cases
		{"", false},
		{".SH", false},   // Case sensitive
		{".PS1", false},  // Case sensitive
		{".PY", false},   // Case sensitive
		{".bash", false}, // Not recognized
	}

	for _, tc := range testCases {
		t.Run(tc.ext, func(t *testing.T) {
			result := IsScriptPackage(tc.ext)
			require.Equal(t, tc.expected, result)
		})
	}
}

func TestIconChangesDedupesDuplicateTitleRows(t *testing.T) {
	titleID := uint(100)
	hash := "abc123"
	localPath := "/tmp/icon.png"

	packages := []SoftwarePackageResponse{
		{
			TeamID:        ptr.Uint(1),
			TitleID:       &titleID,
			HashSHA256:    "active-pkg-sha",
			IconHash:      hash,
			IconFilename:  "icon.png",
			LocalIconHash: hash,
			LocalIconPath: localPath,
		},
		{
			TeamID:       ptr.Uint(1),
			TitleID:      &titleID,
			HashSHA256:   "inactive-pkg-sha",
			IconHash:     hash,
			IconFilename: "icon.png",
		},
	}

	changes := IconChanges{}.WithSoftware(packages, nil)

	require.Empty(t, changes.TitleIDsToRemoveIconsFrom)
	require.Empty(t, changes.IconsToUpload)
	require.Empty(t, changes.IconsToUpdate)
}

func TestIconChangesDedupPrefersPopulatedRow(t *testing.T) {
	titleID := uint(100)
	hash := "abc123"
	localPath := "/tmp/icon.png"

	packages := []SoftwarePackageResponse{
		{
			TeamID:       ptr.Uint(1),
			TitleID:      &titleID,
			HashSHA256:   "inactive-pkg-sha",
			IconHash:     hash,
			IconFilename: "icon.png",
		},
		{
			TeamID:        ptr.Uint(1),
			TitleID:       &titleID,
			HashSHA256:    "active-pkg-sha",
			IconHash:      hash,
			IconFilename:  "icon.png",
			LocalIconHash: hash,
			LocalIconPath: localPath,
		},
	}

	changes := IconChanges{}.WithSoftware(packages, nil)
	require.Empty(t, changes.TitleIDsToRemoveIconsFrom)
	require.Empty(t, changes.IconsToUpload)
	require.Empty(t, changes.IconsToUpdate)
}

func TestHostSoftwareInstallResultPayloadStatus(t *testing.T) {
	cases := []struct {
		name    string
		payload HostSoftwareInstallResultPayload
		want    SoftwareInstallerStatus
	}{
		{
			// fleetd runs the post-install script regardless of the install
			// script's outcome, so a succeeding post-install must not mask a
			// failed install.
			name:    "install failed, post-install succeeded",
			payload: HostSoftwareInstallResultPayload{InstallScriptExitCode: new(1), PostInstallScriptExitCode: new(0)},
			want:    SoftwareInstallFailed,
		},
		{
			name:    "install failed, no post-install",
			payload: HostSoftwareInstallResultPayload{InstallScriptExitCode: new(1)},
			want:    SoftwareInstallFailed,
		},
		{
			name:    "install and post-install succeeded",
			payload: HostSoftwareInstallResultPayload{InstallScriptExitCode: new(0), PostInstallScriptExitCode: new(0)},
			want:    SoftwareInstalled,
		},
		{
			name:    "install succeeded, post-install failed",
			payload: HostSoftwareInstallResultPayload{InstallScriptExitCode: new(0), PostInstallScriptExitCode: new(1)},
			want:    SoftwareInstallFailed,
		},
		{
			name:    "install succeeded, no post-install",
			payload: HostSoftwareInstallResultPayload{InstallScriptExitCode: new(0)},
			want:    SoftwareInstalled,
		},
		{
			name:    "scripts disabled is a failure",
			payload: HostSoftwareInstallResultPayload{InstallScriptExitCode: new(ExitCodeScriptsDisabled)},
			want:    SoftwareInstallFailed,
		},
		{
			name:    "empty pre-install condition is a failure",
			payload: HostSoftwareInstallResultPayload{PreInstallConditionOutput: new("")},
			want:    SoftwareInstallFailed,
		},
		{
			name:    "nothing reported yet is pending",
			payload: HostSoftwareInstallResultPayload{},
			want:    SoftwareInstallPending,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, tc.payload.Status())
		})
	}
}

func TestValidateTitlePackages(t *testing.T) {
	fma := func(appID uint, title string) *UploadSoftwareInstallerPayload {
		return &UploadSoftwareInstallerPayload{Title: title, FleetMaintainedAppID: new(appID)}
	}
	custom := func(title, storage string) *UploadSoftwareInstallerPayload {
		return &UploadSoftwareInstallerPayload{Title: title, StorageID: storage, Filename: storage}
	}

	cases := []struct {
		name     string
		payloads []*UploadSoftwareInstallerPayload
		wantErr  string
	}{
		{
			name:     "two different FMAs on one title is rejected",
			payloads: []*UploadSoftwareInstallerPayload{fma(1, "Mozilla Firefox"), fma(2, "Mozilla Firefox ESR")},
			wantErr:  "Only one of Mozilla Firefox or Mozilla Firefox ESR can be added to the same fleet",
		},
		{
			name: "two Windows FMAs sharing a DisplayName title are rejected by catalog name",
			payloads: []*UploadSoftwareInstallerPayload{
				{Title: "Firefox Nightly", FleetMaintainedAppID: new(uint(1)), FMAName: "Mozilla Firefox Nightly"},
				{Title: "Firefox Nightly", FleetMaintainedAppID: new(uint(2)), FMAName: "Mozilla Firefox Nightly (ARM64)"},
			},
			wantErr: "Only one of Mozilla Firefox Nightly or Mozilla Firefox Nightly (ARM64) can be added to the same fleet",
		},
		{
			name:     "same FMA across multiple versions is allowed",
			payloads: []*UploadSoftwareInstallerPayload{fma(1, "Mozilla Firefox"), fma(1, "Mozilla Firefox")},
		},
		{
			name:     "single FMA is allowed",
			payloads: []*UploadSoftwareInstallerPayload{fma(1, "Mozilla Firefox")},
		},
		{
			name:     "mixing an FMA with a custom package is rejected",
			payloads: []*UploadSoftwareInstallerPayload{fma(1, "Mozilla Firefox"), custom("Mozilla Firefox", "hash-1")},
			wantErr:  "Fleet-maintained app",
		},
		{
			name:     "duplicate custom-package hash is rejected",
			payloads: []*UploadSoftwareInstallerPayload{custom("App", "same-hash"), custom("App", "same-hash")},
			wantErr:  "same SHA-256 hash",
		},
		{
			name:     "distinct custom packages are allowed",
			payloads: []*UploadSoftwareInstallerPayload{custom("App", "hash-a"), custom("App", "hash-b")},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateTitlePackages(tc.payloads, "Workstations")
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestValidateUniqueInstallers(t *testing.T) {
	custom := func(title, hash, ext string) *UploadSoftwareInstallerPayload {
		return &UploadSoftwareInstallerPayload{Title: title, StorageID: hash, Extension: ext, Source: "tgz_packages"}
	}
	word := &UploadSoftwareInstallerPayload{
		Title: "Microsoft Word", BundleIdentifier: "com.microsoft.Word", StorageID: "office", Extension: "pkg", Source: "apps", FleetMaintainedAppID: new(uint(1)),
	}
	excel := &UploadSoftwareInstallerPayload{
		Title: "Microsoft Excel", BundleIdentifier: "com.microsoft.Excel", StorageID: "office", Extension: "pkg", Source: "apps", FleetMaintainedAppID: new(uint(2)),
	}
	olderWord := *word
	word.Version, olderWord.Version = "16.105", "16.104"
	ipa := func(source string) *UploadSoftwareInstallerPayload {
		return &UploadSoftwareInstallerPayload{Title: "App", BundleIdentifier: "com.app", StorageID: "ipa", Extension: "ipa", Source: source}
	}
	zip := func(title, platform, source string) *UploadSoftwareInstallerPayload {
		return &UploadSoftwareInstallerPayload{Title: title, StorageID: "zip", Extension: "zip", Source: source, Platform: platform}
	}

	cases := []struct {
		name     string
		payloads []*UploadSoftwareInstallerPayload
		wantErr  string
	}{
		{"same file on two titles", []*UploadSoftwareInstallerPayload{custom("tool.tar.gz", "a", "tar.gz"), custom("other", "b", "tar.gz"), custom("tool-copy.tar.gz", "a", "tar.gz")},
			`cannot have multiple installers with the same hash "a" on one fleet: "tool.tar.gz" and "tool-copy.tar.gz"`},
		{"same file on two Fleet-maintained apps", []*UploadSoftwareInstallerPayload{word, excel}, `"Microsoft Word" and "Microsoft Excel"`},
		{"two versions of one title sharing a file", []*UploadSoftwareInstallerPayload{word, &olderWord}, ""},
		{"one ipa on two platforms", []*UploadSoftwareInstallerPayload{ipa("ios_apps"), ipa("ipados_apps")}, ""},
		{"one zip on two platforms", []*UploadSoftwareInstallerPayload{zip("Tool", "darwin", "apps"), zip("Tool", "windows", "programs")}, ""},
		{"one zip twice on a platform", []*UploadSoftwareInstallerPayload{zip("Tool", "darwin", "apps"), zip("Tool", "windows", "programs"), zip("Tool copy", "windows", "programs")},
			`"Tool" and "Tool copy"`},
		{"a zip and another type with the same contents", []*UploadSoftwareInstallerPayload{
			{Title: "Tool", StorageID: "zip", Extension: "msix", Source: "programs", Platform: "windows"}, zip("Tool", "darwin", "apps"),
		}, `"Tool" and "Tool"`},
		{"unknown hashes", []*UploadSoftwareInstallerPayload{custom("one", "", "tar.gz"), custom("two", "", "tar.gz")}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateUniqueInstallers(tc.payloads)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestHostSoftwareInstallOptionsIsFleetInitiated(t *testing.T) {
	t.Parallel()

	cases := []struct {
		desc string
		opts HostSoftwareInstallOptions
		want bool
	}{
		{"user-initiated", HostSoftwareInstallOptions{}, false},
		{"self-service", HostSoftwareInstallOptions{SelfService: true}, false},
		{"policy automation", HostSoftwareInstallOptions{PolicyID: new(uint(1))}, true},
		{"scheduled updates", HostSoftwareInstallOptions{ForScheduledUpdates: true}, true},
		{"setup experience", HostSoftwareInstallOptions{ForSetupExperience: true}, true},
		{"self-service wins over setup experience", HostSoftwareInstallOptions{ForSetupExperience: true, SelfService: true}, false},
	}
	for _, c := range cases {
		t.Run(c.desc, func(t *testing.T) {
			require.Equal(t, c.want, c.opts.IsFleetInitiated())
		})
	}
}

func TestSoftwarePackageListItemMarshalJSONEmitsIDAlias(t *testing.T) {
	t.Parallel()

	pkg := SoftwarePackageListItem{
		ID:          42,
		InstallerID: 42,
		Name:        "example.pkg",
	}

	data, err := json.Marshal(pkg)
	require.NoError(t, err)

	var decoded map[string]any
	require.NoError(t, json.Unmarshal(data, &decoded))

	require.InDelta(t, 42, decoded["id"], 0, "id alias should match installer_id")
	require.InDelta(t, 42, decoded["installer_id"], 0, "installer_id should still be present")
	require.Equal(t, "example.pkg", decoded["name"])
}

func TestSoftwareInstallerMarshalJSONEmitsIDAlias(t *testing.T) {
	t.Parallel()

	installer := SoftwareInstaller{
		InstallerID: 7,
		Name:        "example.pkg",
	}
	installer.HydrateIDAlias()

	data, err := json.Marshal(installer)
	require.NoError(t, err)

	var decoded map[string]any
	require.NoError(t, json.Unmarshal(data, &decoded))

	require.InDelta(t, 7, decoded["id"], 0, "id alias should match installer_id")
	require.InDelta(t, 7, decoded["installer_id"], 0, "installer_id should still be present")
	require.Equal(t, "example.pkg", decoded["name"])
}

func TestSoftwarePackageResponseMarshalJSONEmitsPackageIDAlias(t *testing.T) {
	t.Parallel()

	resp := SoftwarePackageResponse{
		InstallerID: 99,
		URL:         "https://example.com/pkg",
	}
	resp.HydrateIDAlias()

	data, err := json.Marshal(resp)
	require.NoError(t, err)

	var decoded map[string]any
	require.NoError(t, json.Unmarshal(data, &decoded))

	require.InDelta(t, 99, decoded["package_id"], 0, "package_id alias should match installer_id")
	require.InDelta(t, 99, decoded["installer_id"], 0, "installer_id should still be present")
}

// legacyPackageListItem mirrors SoftwarePackageListItem field-for-field but
// WITHOUT the new ID alias field. It approximates the pre-alias encode cost for
// the benchmark below. TestLegacyPackageListItemFieldDriftCheck below fails if
// this shadow struct drifts from the real one.
type legacyPackageListItem struct {
	InstallerID              uint                     `json:"installer_id"`
	HashSHA256               string                   `json:"hash_sha256"`
	Name                     string                   `json:"name"`
	AutomaticInstallPolicies []AutomaticInstallPolicy `json:"automatic_install_policies"`
	Version                  string                   `json:"version"`
	Platform                 string                   `json:"platform"`
	SelfService              *bool                    `json:"self_service,omitempty"`
	PackageURL               *string                  `json:"package_url"`
	UploadedAt               time.Time                `json:"uploaded_at"`
	FleetMaintainedAppID     *uint                    `json:"fleet_maintained_app_id"`
	FleetMaintainedVersions  []FleetMaintainedVersion `json:"fleet_maintained_versions,omitempty"`
	InstallDuringSetup       *bool                    `json:"install_during_setup,omitempty"`
}

// TestLegacyPackageListItemFieldDriftCheck fails if a new field lands on
// SoftwarePackageListItem without a matching entry on legacyPackageListItem.
// The benchmark compares the two shapes to justify the "real field" design
// choice in the PR; silent drift would weaken that comparison.
func TestLegacyPackageListItemFieldDriftCheck(t *testing.T) {
	t.Parallel()

	realType := reflect.TypeFor[SoftwarePackageListItem]()
	legacyType := reflect.TypeFor[legacyPackageListItem]()

	// legacyPackageListItem intentionally omits the new ID field, so it has
	// exactly one fewer field than SoftwarePackageListItem.
	require.Equal(t, realType.NumField()-1, legacyType.NumField(),
		"legacyPackageListItem drifted from SoftwarePackageListItem; update the benchmark shadow or the drift check")
}

func BenchmarkSoftwarePackageListItemMarshal(b *testing.B) {
	const N = 2000 // ~1000 titles * 2 packages each, catalog-sized

	pkgs := make([]SoftwarePackageListItem, N)
	legacy := make([]legacyPackageListItem, N)
	for i := range N {
		pkgs[i] = SoftwarePackageListItem{
			ID:          uint(i + 1),
			InstallerID: uint(i + 1),
			HashSHA256:  "abc123def456",
			Name:        "example.pkg",
			Version:     "1.2.3",
			Platform:    "darwin",
			UploadedAt:  time.Now(),
		}
		legacy[i] = legacyPackageListItem{
			InstallerID: uint(i + 1),
			HashSHA256:  "abc123def456",
			Name:        "example.pkg",
			Version:     "1.2.3",
			Platform:    "darwin",
			UploadedAt:  time.Now(),
		}
	}

	b.Run("legacy_no_alias", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, err := json.Marshal(legacy)
			if err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("with_id_alias", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, err := json.Marshal(pkgs)
			if err != nil {
				b.Fatal(err)
			}
		}
	})
}
