package fleet

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSoftwareIterQueryOptionsIsValid(t *testing.T) {
	testCases := []struct {
		excluded   []string
		included   []string
		isNotValid bool
	}{
		{
			excluded: nil,
			included: nil,
		},
		{
			excluded: []string{"a", "b"},
			included: nil,
		},
		{
			excluded: nil,
			included: []string{"a", "b"},
		},
		{
			excluded:   []string{"a", "b"},
			included:   []string{"a"},
			isNotValid: true,
		},
		{
			excluded:   []string{"a"},
			included:   []string{"a", "b"},
			isNotValid: true,
		},
		{
			excluded:   []string{"c"},
			included:   []string{"a", "b"},
			isNotValid: true,
		},
	}

	for _, tC := range testCases {
		sut := SoftwareIterQueryOptions{
			ExcludedSources: tC.excluded,
			IncludedSources: tC.included,
		}

		if tC.isNotValid {
			require.False(t, sut.IsValid())
		} else {
			require.True(t, sut.IsValid())
		}
	}
}

func TestParseSoftwareLastOpenedAtRowValue(t *testing.T) {
	// Some macOS apps return last_opened_at=-1.0 on apps
	// that were never opened.
	lastOpenedAt, err := ParseSoftwareLastOpenedAtRowValue("-1.0")
	require.NoError(t, err)
	require.Zero(t, lastOpenedAt)

	// Our software queries hardcode to 0 if such info is not available.
	lastOpenedAt, err = ParseSoftwareLastOpenedAtRowValue("0")
	require.NoError(t, err)
	require.Zero(t, lastOpenedAt)

	// Some macOS apps return last_opened_at=315532800.0 (1980-01-01 UTC, the
	// DOS/FAT epoch) for apps that were never opened, so this sentinel is also
	// treated as "never" rather than a date decades in the past.
	lastOpenedAt, err = ParseSoftwareLastOpenedAtRowValue("315532800.0")
	require.NoError(t, err)
	require.Zero(t, lastOpenedAt)

	// Values just after the sentinel are valid timestamps, not "never".
	lastOpenedAt, err = ParseSoftwareLastOpenedAtRowValue("315532801")
	require.NoError(t, err)
	require.Equal(t, time.Unix(315532801, 0).UTC(), lastOpenedAt)

	// Legitimate pre-2001 timestamps (e.g. Linux deb/rpm last_opened_at derived
	// from file atime) must be preserved, not silently discarded. 946684800 is
	// 2000-01-01 UTC.
	lastOpenedAt, err = ParseSoftwareLastOpenedAtRowValue("946684800")
	require.NoError(t, err)
	require.Equal(t, time.Unix(946684800, 0).UTC(), lastOpenedAt)

	lastOpenedAt, err = ParseSoftwareLastOpenedAtRowValue("foobar")
	require.Error(t, err)
	require.Zero(t, lastOpenedAt)

	lastOpenedAt, err = ParseSoftwareLastOpenedAtRowValue("1694026958")
	require.NoError(t, err)
	require.NotZero(t, lastOpenedAt)
}

func TestEnhanceOutputDetails(t *testing.T) {
	tests := []struct {
		name                            string
		initial                         HostSoftwareInstallerResult
		expectedPreInstallQueryOutput   *string
		expectedOutput                  *string
		expectedPostInstallScriptOutput *string
	}{
		{
			name: "pending status",
			initial: HostSoftwareInstallerResult{
				Status: SoftwareInstallPending,
			},
			expectedPreInstallQueryOutput:   nil,
			expectedOutput:                  nil,
			expectedPostInstallScriptOutput: nil,
		},
		{
			name: "non-pending status with empty PreInstallQueryOutput",
			initial: HostSoftwareInstallerResult{
				Status:                SoftwareInstalled,
				PreInstallQueryOutput: ptr.String(""),
			},
			expectedPreInstallQueryOutput:   ptr.String(SoftwareInstallerQueryFailCopy),
			expectedOutput:                  nil,
			expectedPostInstallScriptOutput: nil,
		},
		{
			name: "patch-when-closed empty pre-install output shows app-was-open copy",
			initial: HostSoftwareInstallerResult{
				Status:                  SoftwareInstallFailed,
				PreInstallQueryOutput:   new(""),
				PatchWhenClosed:         true,
				OverridePreInstallQuery: true,
			},
			expectedPreInstallQueryOutput:   new(SoftwareInstallerAppOpenCopy),
			expectedOutput:                  nil,
			expectedPostInstallScriptOutput: nil,
		},
		{
			name: "notify-before-patching empty pre-install output shows the notify copy",
			initial: HostSoftwareInstallerResult{
				Status:                  SoftwareInstallFailed,
				PreInstallQueryOutput:   new(""),
				NotifyBeforePatching:    true,
				OverridePreInstallQuery: true,
			},
			expectedPreInstallQueryOutput:   new(SoftwareInstallerAppOpenNotifyCopy),
			expectedOutput:                  nil,
			expectedPostInstallScriptOutput: nil,
		},
		{
			name: "empty pre-install output on an install that did not run the app open query",
			initial: HostSoftwareInstallerResult{
				Status:                SoftwareInstallFailed,
				PreInstallQueryOutput: new(""),
				NotifyBeforePatching:  true,
			},
			expectedPreInstallQueryOutput:   new(SoftwareInstallerQueryFailCopy),
			expectedOutput:                  nil,
			expectedPostInstallScriptOutput: nil,
		},
		{
			// the app was still open when this install ran, even though the policy option is off now
			name: "empty pre-install output after the patch option was turned off",
			initial: HostSoftwareInstallerResult{
				Status:                  SoftwareInstallFailed,
				PreInstallQueryOutput:   new(""),
				OverridePreInstallQuery: true,
			},
			expectedPreInstallQueryOutput:   new(SoftwareInstallerAppOpenCopy),
			expectedOutput:                  nil,
			expectedPostInstallScriptOutput: nil,
		},
		{
			name: "non-managed empty pre-install output shows generic query-fail copy",
			initial: HostSoftwareInstallerResult{
				Status:                SoftwareInstallFailed,
				PreInstallQueryOutput: new(""),
				PatchWhenClosed:       false,
			},
			expectedPreInstallQueryOutput:   new(SoftwareInstallerQueryFailCopy),
			expectedOutput:                  nil,
			expectedPostInstallScriptOutput: nil,
		},
		{
			name: "non-pending status with non-empty PreInstallQueryOutput",
			initial: HostSoftwareInstallerResult{
				Status:                SoftwareInstalled,
				PreInstallQueryOutput: ptr.String("Some output"),
			},
			expectedPreInstallQueryOutput:   ptr.String(SoftwareInstallerQuerySuccessCopy),
			expectedOutput:                  nil,
			expectedPostInstallScriptOutput: nil,
		},
		{
			name: "non-pending status with nil PreInstallQueryOutput",
			initial: HostSoftwareInstallerResult{
				Status: SoftwareInstalled,
			},
			expectedPreInstallQueryOutput:   nil,
			expectedOutput:                  nil,
			expectedPostInstallScriptOutput: nil,
		},
		{
			name: "non-pending status with install scripts disabled",
			initial: HostSoftwareInstallerResult{
				Status:                SoftwareInstalled,
				InstallScriptExitCode: ptr.Int(-2),
				Output:                ptr.String(""),
			},
			expectedPreInstallQueryOutput:   nil,
			expectedOutput:                  ptr.String(SoftwareInstallerScriptsDisabledCopy),
			expectedPostInstallScriptOutput: nil,
		},
		{
			name: "non-pending status with installer not found exit code",
			initial: HostSoftwareInstallerResult{
				Status:                SoftwareInstallFailed,
				InstallScriptExitCode: new(ExitCodeInstallerNotFound),
				Output:                ptr.String(""),
			},
			expectedPreInstallQueryOutput:   nil,
			expectedOutput:                  ptr.String(SoftwareInstallerNotFoundCopy),
			expectedPostInstallScriptOutput: nil,
		},
		{
			name: "non-pending status with fleet variable resolution failed exit code",
			initial: HostSoftwareInstallerResult{
				Status:                SoftwareInstallFailed,
				InstallScriptExitCode: new(ExitCodeFleetVarResolutionFailed),
				Output:                new("There is no IdP username for this host. Fleet couldn't populate $FLEET_VAR_HOST_END_USER_IDP_USERNAME."),
			},
			expectedPreInstallQueryOutput: nil,
			expectedOutput: new(fmt.Sprintf(SoftwareInstallerFleetVarsFailedCopy,
				"There is no IdP username for this host. Fleet couldn't populate $FLEET_VAR_HOST_END_USER_IDP_USERNAME.")),
			expectedPostInstallScriptOutput: nil,
		},
		{
			name: "non-pending status with script timeout/could-not-run exit code and empty output",
			initial: HostSoftwareInstallerResult{
				Status:                SoftwareInstallFailed,
				InstallScriptExitCode: new(ExitCodeScriptTimeout),
				Output:                new(""),
			},
			expectedPreInstallQueryOutput:   nil,
			expectedOutput:                  new(fmt.Sprintf(SoftwareInstallerScriptCouldNotRunCopy, "")),
			expectedPostInstallScriptOutput: nil,
		},
		{
			name: "non-pending status with script timeout/could-not-run exit code and partial output",
			initial: HostSoftwareInstallerResult{
				Status:                SoftwareInstallFailed,
				InstallScriptExitCode: new(ExitCodeScriptTimeout),
				Output:                new("partial output before the process was stopped"),
			},
			expectedPreInstallQueryOutput: nil,
			expectedOutput: new(fmt.Sprintf(SoftwareInstallerScriptCouldNotRunCopy,
				"partial output before the process was stopped")),
			expectedPostInstallScriptOutput: nil,
		},
		{
			name: "non-pending status with failed install script",
			initial: HostSoftwareInstallerResult{
				Status:                SoftwareInstallFailed,
				InstallScriptExitCode: ptr.Int(1),
				Output:                ptr.String("Some install output"),
			},
			expectedPreInstallQueryOutput:   nil,
			expectedOutput:                  ptr.String(fmt.Sprintf(SoftwareInstallerInstallFailCopy, "Some install output")),
			expectedPostInstallScriptOutput: nil,
		},
		{
			name: "non-pending status with successful install script",
			initial: HostSoftwareInstallerResult{
				Status:                SoftwareInstalled,
				InstallScriptExitCode: ptr.Int(0),
				Output:                ptr.String("Some install output"),
			},
			expectedPreInstallQueryOutput:   nil,
			expectedOutput:                  ptr.String(fmt.Sprintf(SoftwareInstallerInstallSuccessCopy, "Some install output")),
			expectedPostInstallScriptOutput: nil,
		},
		{
			name: "non-pending status with successful post install script",
			initial: HostSoftwareInstallerResult{
				Status:                    SoftwareInstalled,
				InstallScriptExitCode:     ptr.Int(0),
				Output:                    ptr.String("Some install output"),
				PostInstallScriptExitCode: ptr.Int(0),
				PostInstallScriptOutput:   ptr.String("Some post install output"),
			},
			expectedPreInstallQueryOutput:   nil,
			expectedOutput:                  ptr.String(fmt.Sprintf(SoftwareInstallerInstallSuccessCopy, "Some install output")),
			expectedPostInstallScriptOutput: ptr.String(fmt.Sprintf(SoftwareInstallerPostInstallSuccessCopy, "Some post install output")),
		},
		{
			name: "non-pending status with failed post install script",
			initial: HostSoftwareInstallerResult{
				Status:                    SoftwareInstalled,
				InstallScriptExitCode:     ptr.Int(0),
				Output:                    ptr.String("Some install output"),
				PostInstallScriptExitCode: ptr.Int(1),
				PostInstallScriptOutput:   ptr.String("Some post install output"),
			},
			expectedPreInstallQueryOutput:   nil,
			expectedOutput:                  ptr.String(fmt.Sprintf(SoftwareInstallerInstallSuccessCopy, "Some install output")),
			expectedPostInstallScriptOutput: ptr.String(fmt.Sprintf(SoftwareInstallerPostInstallFailCopy, 1, "Some post install output")),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.initial.EnhanceOutputDetails()
			require.Equal(t, tt.expectedPreInstallQueryOutput, tt.initial.PreInstallQueryOutput)
			require.Equal(t, tt.expectedOutput, tt.initial.Output)
			require.Equal(t, tt.expectedPostInstallScriptOutput, tt.initial.PostInstallScriptOutput)
		})
	}
}

func TestHostSoftwareEntryMarshalJSON(t *testing.T) {
	// Test that HostSoftwareEntry properly marshals all fields including
	// InstalledPaths and PathSignatureInformation from the embedded Software struct
	cdHashValue := "abc123"
	execHashValue := "def456"
	execPathValue := "/path/to/executable"
	entry := HostSoftwareEntry{
		Software: Software{
			ID:               1,
			Name:             "Test Software",
			Version:          "1.0.0",
			Source:           "chrome_extensions",
			BundleIdentifier: "com.test.software",
			ExtensionID:      "test-extension-id",
			ExtensionFor:     "chrome",
			Release:          "1",
			Vendor:           "Test Vendor",
			Arch:             "x86_64",
			GenerateCPE:      "cpe:2.3:a:test:software:1.0.0:*:*:*:*:*:*:*",
			Vulnerabilities:  Vulnerabilities{},
			HostsCount:       5,
			ApplicationID:    ptr.String("com.test.app"),
		},
		InstalledPaths: []string{"/usr/local/bin/test", "/opt/test"},
		PathSignatureInformation: []PathSignatureInformation{
			{
				InstalledPath:    "/usr/local/bin/test",
				TeamIdentifier:   "ABCDE12345",
				CDHashSHA256:     &cdHashValue,
				ExecutableSHA256: &execHashValue,
				ExecutablePath:   &execPathValue,
			},
		},
	}

	// Marshal to JSON
	data, err := entry.MarshalJSON()
	require.NoError(t, err)

	// Expected JSON with all fields
	expectedJSON := `{
		"id": 1,
		"name": "Test Software",
		"version": "1.0.0",
		"bundle_identifier": "com.test.software",
		"source": "chrome_extensions",
		"extension_id": "test-extension-id",
		"extension_for": "chrome",
		"display_name": "",
		"release": "1",
		"vendor": "Test Vendor",
		"arch": "x86_64",
		"generated_cpe": "cpe:2.3:a:test:software:1.0.0:*:*:*:*:*:*:*",
		"vulnerabilities": [],
		"hosts_count": 5,
		"application_id": "com.test.app",
		"last_installed_at": "",
		"installed_paths": ["/usr/local/bin/test", "/opt/test"],
		"signature_information": [
			{
				"installed_path": "/usr/local/bin/test",
				"team_identifier": "ABCDE12345",
				"hash_sha256": "abc123",
				"executable_sha256": "def456",
				"executable_path": "/path/to/executable"
			}
		]
	}`

	assert.JSONEq(t, expectedJSON, string(data))
}

func TestSoftwareMarshalJSONLastOpenedAt(t *testing.T) {
	now := time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name          string
		software      Software
		expectField   bool
		expectedValue any
		description   string
	}{
		{
			name: "supported source with nil last_opened_at",
			software: Software{
				Source:       "apps",
				LastOpenedAt: nil,
			},
			expectField:   true,
			expectedValue: "",
			description:   "Should return empty string for supported source with nil",
		},
		{
			name: "supported source with timestamp",
			software: Software{
				Source:       "programs",
				LastOpenedAt: &now,
			},
			expectField:   true,
			expectedValue: now.Format(time.RFC3339),
			description:   "Should return timestamp for supported source with value",
		},
		{
			name: "unsupported source with nil last_opened_at",
			software: Software{
				Source:       "chrome_extensions",
				LastOpenedAt: nil,
			},
			expectField:   false,
			expectedValue: nil,
			description:   "Should omit field for unsupported source",
		},
		{
			name: "unsupported source with timestamp",
			software: Software{
				Source:       "python_packages",
				LastOpenedAt: &now,
			},
			expectField:   false,
			expectedValue: nil,
			description:   "Should omit field for unsupported source even with value",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data, err := tt.software.MarshalJSON()
			require.NoError(t, err)

			var result map[string]any
			err = json.Unmarshal(data, &result)
			require.NoError(t, err)

			if tt.expectField {
				require.Contains(t, result, "last_opened_at", tt.description)
				if tt.expectedValue == "" {
					assert.Equal(t, "", result["last_opened_at"], tt.description)
				} else {
					// For timestamps, check that it's a valid RFC3339 string
					timeStr, ok := result["last_opened_at"].(string)
					require.True(t, ok, "last_opened_at should be a string")
					parsedTime, err := time.Parse(time.RFC3339, timeStr)
					require.NoError(t, err)
					assert.True(t, parsedTime.Equal(now), tt.description)
				}
			} else {
				assert.NotContains(t, result, "last_opened_at", tt.description)
			}
		})
	}
}

func TestHostSoftwareEntryMarshalJSONLastOpenedAt(t *testing.T) {
	now := time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name          string
		entry         HostSoftwareEntry
		expectField   bool
		expectedValue any
		description   string
	}{
		{
			name: "supported source with nil last_opened_at",
			entry: HostSoftwareEntry{
				Software: Software{
					Source:       "deb_packages",
					LastOpenedAt: nil,
				},
			},
			expectField:   true,
			expectedValue: "",
			description:   "Should return empty string for supported source with nil",
		},
		{
			name: "supported source with timestamp",
			entry: HostSoftwareEntry{
				Software: Software{
					Source:       "rpm_packages",
					LastOpenedAt: &now,
				},
			},
			expectField:   true,
			expectedValue: now.Format(time.RFC3339),
			description:   "Should return timestamp for supported source with value",
		},
		{
			name: "unsupported source with nil last_opened_at",
			entry: HostSoftwareEntry{
				Software: Software{
					Source:       "chrome_extensions",
					LastOpenedAt: nil,
				},
			},
			expectField:   false,
			expectedValue: nil,
			description:   "Should omit field for unsupported source",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data, err := tt.entry.MarshalJSON()
			require.NoError(t, err)

			var result map[string]any
			err = json.Unmarshal(data, &result)
			require.NoError(t, err)

			if tt.expectField {
				require.Contains(t, result, "last_opened_at", tt.description)
				if tt.expectedValue == "" {
					assert.Equal(t, "", result["last_opened_at"], tt.description)
				} else {
					// For timestamps, check that it's a valid RFC3339 string
					timeStr, ok := result["last_opened_at"].(string)
					require.True(t, ok, "last_opened_at should be a string")
					parsedTime, err := time.Parse(time.RFC3339, timeStr)
					require.NoError(t, err)
					assert.True(t, parsedTime.Equal(now), tt.description)
				}
			} else {
				assert.NotContains(t, result, "last_opened_at", tt.description)
			}
		})
	}
}

func TestHostSoftwareInstalledVersionMarshalJSONLastOpenedAt(t *testing.T) {
	now := time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name          string
		version       HostSoftwareInstalledVersion
		expectField   bool
		expectedValue any
		description   string
	}{
		{
			name: "supported source with nil last_opened_at",
			version: HostSoftwareInstalledVersion{
				Source:       "apps",
				LastOpenedAt: nil,
			},
			expectField:   true,
			expectedValue: "",
			description:   "Should return empty string for supported source with nil",
		},
		{
			name: "supported source with timestamp",
			version: HostSoftwareInstalledVersion{
				Source:       "programs",
				LastOpenedAt: &now,
			},
			expectField:   true,
			expectedValue: now.Format(time.RFC3339),
			description:   "Should return timestamp for supported source with value",
		},
		{
			name: "unsupported source with nil last_opened_at",
			version: HostSoftwareInstalledVersion{
				Source:       "chrome_extensions",
				LastOpenedAt: nil,
			},
			expectField:   false,
			expectedValue: nil,
			description:   "Should omit field for unsupported source",
		},
		{
			name: "unsupported source with timestamp",
			version: HostSoftwareInstalledVersion{
				Source:       "python_packages",
				LastOpenedAt: &now,
			},
			expectField:   false,
			expectedValue: nil,
			description:   "Should omit field for unsupported source even with value",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data, err := tt.version.MarshalJSON()
			require.NoError(t, err)

			var result map[string]any
			err = json.Unmarshal(data, &result)
			require.NoError(t, err)

			if tt.expectField {
				require.Contains(t, result, "last_opened_at", tt.description)
				if tt.expectedValue == "" {
					assert.Equal(t, "", result["last_opened_at"], tt.description)
				} else {
					// For timestamps, check that it's a valid RFC3339 string
					timeStr, ok := result["last_opened_at"].(string)
					require.True(t, ok, "last_opened_at should be a string")
					parsedTime, err := time.Parse(time.RFC3339, timeStr)
					require.NoError(t, err)
					assert.True(t, parsedTime.Equal(now), tt.description)
				}
			} else {
				assert.NotContains(t, result, "last_opened_at", tt.description)
			}
		})
	}
}

func TestHostSoftwareLastInstalledAtJSON(t *testing.T) {
	seen := time.Date(2026, 3, 10, 17, 41, 9, 0, time.UTC)

	marshal := func(v any) map[string]any {
		data, err := json.Marshal(v)
		require.NoError(t, err)
		var m map[string]any
		require.NoError(t, json.Unmarshal(data, &m))
		return m
	}

	// last_installed_at is on every source, as "" when Fleet doesn't know, never null.
	for _, lastInstalledAt := range []*time.Time{&seen, nil} {
		want := ""
		if lastInstalledAt != nil {
			want = "2026-03-10T17:41:09Z"
		}

		entry := HostSoftwareEntry{Name: "ext", Source: "chrome_extensions", LastInstalledAt: lastInstalledAt}
		assert.Equal(t, want, marshal(&entry)["last_installed_at"])
		var gotEntry HostSoftwareEntry
		data, err := json.Marshal(&entry)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(data, &gotEntry))
		assert.Equal(t, lastInstalledAt, gotEntry.LastInstalledAt)

		version := HostSoftwareInstalledVersion{Version: "1.0", Source: "python_packages", LastInstalledAt: lastInstalledAt}
		assert.Equal(t, want, marshal(&version)["last_installed_at"])
		var gotVersion HostSoftwareInstalledVersion
		data, err = json.Marshal(&version)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(data, &gotVersion))
		assert.Equal(t, lastInstalledAt, gotVersion.LastInstalledAt)
	}

	// Software outside a host's inventory has no install time.
	assert.NotContains(t, marshal(&Software{Name: "app", Source: "apps", LastInstalledAt: &seen}), "last_installed_at")
}

func TestSoftwareUnmarshalJSON(t *testing.T) {
	now := time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC)
	nowStr := now.Format(time.RFC3339)

	tests := []struct {
		name          string
		input         string
		expectedValue *time.Time
		expectError   bool
	}{
		{
			name:          "null value",
			input:         `{"id": 1, "name": "Test", "source": "apps", "last_opened_at": null}`,
			expectedValue: nil,
			expectError:   false,
		},
		{
			name:          "empty string",
			input:         `{"id": 1, "name": "Test", "source": "apps", "last_opened_at": ""}`,
			expectedValue: nil,
			expectError:   false,
		},
		{
			name:          "valid timestamp",
			input:         fmt.Sprintf(`{"id": 1, "name": "Test", "source": "apps", "last_opened_at": %q}`, nowStr),
			expectedValue: &now,
			expectError:   false,
		},
		{
			name:          "missing field",
			input:         `{"id": 1, "name": "Test", "source": "apps"}`,
			expectedValue: nil,
			expectError:   false,
		},
		{
			name:          "invalid timestamp format",
			input:         `{"id": 1, "name": "Test", "source": "apps", "last_opened_at": "invalid"}`,
			expectedValue: nil,
			expectError:   true,
		},
		{
			name:          "invalid JSON",
			input:         `{invalid json}`,
			expectedValue: nil,
			expectError:   true,
		},
		{
			name:          "boolean value (should error)",
			input:         `{"id": 1, "name": "Test", "source": "apps", "last_opened_at": true}`,
			expectedValue: nil,
			expectError:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var s Software
			err := json.Unmarshal([]byte(tt.input), &s)

			if tt.expectError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				if tt.expectedValue == nil {
					require.Nil(t, s.LastOpenedAt)
				} else {
					require.NotNil(t, s.LastOpenedAt)
					require.True(t, s.LastOpenedAt.Equal(*tt.expectedValue))
				}
			}
		})
	}

	// Test round-trip marshaling/unmarshaling
	t.Run("round-trip", func(t *testing.T) {
		original := Software{
			ID:           1,
			Name:         "Test Software",
			Source:       "apps",
			Version:      "1.0.0",
			LastOpenedAt: &now,
		}

		data, err := json.Marshal(original)
		require.NoError(t, err)

		var unmarshaled Software
		err = json.Unmarshal(data, &unmarshaled)
		require.NoError(t, err)

		require.NotNil(t, unmarshaled.LastOpenedAt)
		require.True(t, unmarshaled.LastOpenedAt.Equal(now))
	})
}

func TestHostSoftwareEntryUnmarshalJSON(t *testing.T) {
	now := time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC)
	nowStr := now.Format(time.RFC3339)

	tests := []struct {
		name          string
		input         string
		expectedValue *time.Time
		expectError   bool
	}{
		{
			name:          "null value",
			input:         `{"id": 1, "name": "Test", "source": "apps", "last_opened_at": null, "installed_paths": []}`,
			expectedValue: nil,
			expectError:   false,
		},
		{
			name:          "empty string",
			input:         `{"id": 1, "name": "Test", "source": "apps", "last_opened_at": "", "installed_paths": []}`,
			expectedValue: nil,
			expectError:   false,
		},
		{
			name:          "valid timestamp",
			input:         fmt.Sprintf(`{"id": 1, "name": "Test", "version": "1.0.0", "source": "apps", "last_opened_at": %q, "installed_paths": []}`, nowStr),
			expectedValue: &now,
			expectError:   false,
		},
		{
			name:          "missing field",
			input:         `{"id": 1, "name": "Test", "source": "apps", "installed_paths": []}`,
			expectedValue: nil,
			expectError:   false,
		},
		{
			name:          "invalid timestamp format",
			input:         `{"id": 1, "name": "Test", "source": "apps", "last_opened_at": "invalid", "installed_paths": []}`,
			expectedValue: nil,
			expectError:   true,
		},
		{
			name:          "invalid JSON",
			input:         `{invalid json}`,
			expectedValue: nil,
			expectError:   true,
		},
		{
			name:          "with installed_paths and signature_information",
			input:         fmt.Sprintf(`{"id": 1, "name": "Test", "version": "1.0.0", "source": "apps", "last_opened_at": %q, "installed_paths": ["/usr/local/bin/test"], "signature_information": [{"installed_path": "/usr/local/bin/test", "team_identifier": "ABC123"}]}`, nowStr),
			expectedValue: &now,
			expectError:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var hse HostSoftwareEntry
			err := json.Unmarshal([]byte(tt.input), &hse)

			if tt.expectError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				if tt.expectedValue == nil {
					require.Nil(t, hse.LastOpenedAt)
				} else {
					require.NotNil(t, hse.LastOpenedAt, "LastOpenedAt should be set for test case: %s", tt.name)
					require.True(t, hse.LastOpenedAt.Equal(*tt.expectedValue))
				}
			}
		})
	}

	// Test round-trip marshaling/unmarshaling
	t.Run("round-trip", func(t *testing.T) {
		original := HostSoftwareEntry{
			Software: Software{
				ID:           1,
				Name:         "Test Software",
				Source:       "apps",
				Version:      "1.0.0",
				LastOpenedAt: &now,
			},
			InstalledPaths: []string{"/usr/local/bin/test"},
			PathSignatureInformation: []PathSignatureInformation{
				{
					InstalledPath:  "/usr/local/bin/test",
					TeamIdentifier: "ABC123",
				},
			},
		}

		data, err := json.Marshal(original)
		require.NoError(t, err)

		// Verify the JSON includes last_opened_at for supported sources
		var jsonMap map[string]any
		err = json.Unmarshal(data, &jsonMap)
		require.NoError(t, err)
		require.Contains(t, jsonMap, "last_opened_at", "JSON should include last_opened_at for supported sources")

		var unmarshaled HostSoftwareEntry
		err = json.Unmarshal(data, &unmarshaled)
		require.NoError(t, err)

		// Verify all fields are preserved in round-trip
		require.Equal(t, original.Source, unmarshaled.Source, "Source should be preserved")
		require.NotNil(t, unmarshaled.LastOpenedAt, "LastOpenedAt should be preserved for supported sources")
		require.True(t, unmarshaled.LastOpenedAt.Equal(now))
		require.Equal(t, original.InstalledPaths, unmarshaled.InstalledPaths)
		require.Equal(t, original.PathSignatureInformation, unmarshaled.PathSignatureInformation)
	})
}

func TestHostSoftwareInstalledVersionUnmarshalJSON(t *testing.T) {
	now := time.Date(2023, 1, 1, 12, 0, 0, 0, time.UTC)
	nowStr := now.Format(time.RFC3339)

	tests := []struct {
		name          string
		input         string
		expectedValue *time.Time
		expectError   bool
	}{
		{
			name:          "null value",
			input:         `{"version": "1.0.0", "bundle_identifier": "com.test", "source": "apps", "last_opened_at": null, "vulnerabilities": [], "installed_paths": []}`,
			expectedValue: nil,
			expectError:   false,
		},
		{
			name:          "empty string",
			input:         `{"version": "1.0.0", "bundle_identifier": "com.test", "source": "apps", "last_opened_at": "", "vulnerabilities": [], "installed_paths": []}`,
			expectedValue: nil,
			expectError:   false,
		},
		{
			name:          "valid timestamp",
			input:         fmt.Sprintf(`{"version": "1.0.0", "bundle_identifier": "com.test", "source": "apps", "last_opened_at": %q, "vulnerabilities": [], "installed_paths": []}`, nowStr),
			expectedValue: &now,
			expectError:   false,
		},
		{
			name:          "missing field",
			input:         `{"version": "1.0.0", "bundle_identifier": "com.test", "source": "apps", "vulnerabilities": [], "installed_paths": []}`,
			expectedValue: nil,
			expectError:   false,
		},
		{
			name:          "invalid timestamp format",
			input:         `{"version": "1.0.0", "bundle_identifier": "com.test", "source": "apps", "last_opened_at": "invalid", "vulnerabilities": [], "installed_paths": []}`,
			expectedValue: nil,
			expectError:   true,
		},
		{
			name:          "invalid JSON",
			input:         `{invalid json}`,
			expectedValue: nil,
			expectError:   true,
		},
		{
			name:          "with vulnerabilities and installed_paths",
			input:         fmt.Sprintf(`{"version": "1.0.0", "bundle_identifier": "com.test", "source": "apps", "last_opened_at": %q, "vulnerabilities": ["CVE-2023-1234"], "installed_paths": ["/usr/local/bin/test"], "signature_information": [{"installed_path": "/usr/local/bin/test"}]}`, nowStr),
			expectedValue: &now,
			expectError:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var hsv HostSoftwareInstalledVersion
			err := json.Unmarshal([]byte(tt.input), &hsv)

			if tt.expectError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				if tt.expectedValue == nil {
					require.Nil(t, hsv.LastOpenedAt)
				} else {
					require.NotNil(t, hsv.LastOpenedAt)
					require.True(t, hsv.LastOpenedAt.Equal(*tt.expectedValue))
				}
			}
		})
	}

	// Test round-trip marshaling/unmarshaling
	t.Run("round-trip", func(t *testing.T) {
		original := HostSoftwareInstalledVersion{
			Version:          "1.0.0",
			BundleIdentifier: "com.test",
			Source:           "apps",
			LastOpenedAt:     &now,
			Vulnerabilities:  []string{"CVE-2023-1234"},
			InstalledPaths:   []string{"/usr/local/bin/test"},
			SignatureInformation: []PathSignatureInformation{
				{
					InstalledPath:  "/usr/local/bin/test",
					TeamIdentifier: "ABC123",
				},
			},
		}

		data, err := json.Marshal(original)
		require.NoError(t, err)

		var unmarshaled HostSoftwareInstalledVersion
		err = json.Unmarshal(data, &unmarshaled)
		require.NoError(t, err)

		require.NotNil(t, unmarshaled.LastOpenedAt)
		require.True(t, unmarshaled.LastOpenedAt.Equal(now))
		require.Equal(t, original.Vulnerabilities, unmarshaled.Vulnerabilities)
		require.Equal(t, original.InstalledPaths, unmarshaled.InstalledPaths)
		require.Equal(t, original.SignatureInformation, unmarshaled.SignatureInformation)
	})
}

func TestAutoUpdateScheduleValidation(t *testing.T) {
	testCases := []struct {
		name     string
		schedule SoftwareAutoUpdateSchedule
		isValid  bool
	}{
		{
			name: "schedule disabled without times",
			schedule: SoftwareAutoUpdateSchedule{
				SoftwareAutoUpdateConfig: SoftwareAutoUpdateConfig{
					AutoUpdateEnabled:   ptr.Bool(false),
					AutoUpdateStartTime: nil,
					AutoUpdateEndTime:   nil,
				},
			},
			isValid: false,
		},
		{
			name: "schedule disabled with valid times",
			schedule: SoftwareAutoUpdateSchedule{
				SoftwareAutoUpdateConfig: SoftwareAutoUpdateConfig{
					AutoUpdateEnabled:   ptr.Bool(false),
					AutoUpdateStartTime: ptr.String("14:30"),
					AutoUpdateEndTime:   ptr.String("15:30"),
				},
			},
			isValid: true,
		},
		{
			name: "missing start time",
			schedule: SoftwareAutoUpdateSchedule{
				SoftwareAutoUpdateConfig: SoftwareAutoUpdateConfig{
					AutoUpdateEnabled:   ptr.Bool(true),
					AutoUpdateStartTime: nil,
					AutoUpdateEndTime:   ptr.String("15:30"),
				},
			},
			isValid: false,
		},
		{
			name: "missing end time",
			schedule: SoftwareAutoUpdateSchedule{
				SoftwareAutoUpdateConfig: SoftwareAutoUpdateConfig{
					AutoUpdateEnabled:   ptr.Bool(true),
					AutoUpdateStartTime: ptr.String("14:30"),
					AutoUpdateEndTime:   nil,
				},
			},
			isValid: false,
		},
		{
			name: "empty start time",
			schedule: SoftwareAutoUpdateSchedule{
				SoftwareAutoUpdateConfig: SoftwareAutoUpdateConfig{
					AutoUpdateEnabled:   ptr.Bool(true),
					AutoUpdateStartTime: ptr.String(""),
					AutoUpdateEndTime:   ptr.String("15:30"),
				},
			},
			isValid: false,
		},
		{
			name: "empty end time",
			schedule: SoftwareAutoUpdateSchedule{
				SoftwareAutoUpdateConfig: SoftwareAutoUpdateConfig{
					AutoUpdateEnabled:   ptr.Bool(true),
					AutoUpdateStartTime: ptr.String("14:30"),
					AutoUpdateEndTime:   ptr.String(""),
				},
			},
			isValid: false,
		},
		{
			name: "valid schedule",
			schedule: SoftwareAutoUpdateSchedule{
				SoftwareAutoUpdateConfig: SoftwareAutoUpdateConfig{
					AutoUpdateEnabled:   ptr.Bool(true),
					AutoUpdateStartTime: ptr.String("14:30"),
					AutoUpdateEndTime:   ptr.String("15:30"),
				},
			},
			isValid: true,
		},
		{
			name: "valid schedule (wrapped around midnight)",
			schedule: SoftwareAutoUpdateSchedule{
				SoftwareAutoUpdateConfig: SoftwareAutoUpdateConfig{
					AutoUpdateEnabled:   ptr.Bool(true),
					AutoUpdateStartTime: ptr.String("23:30"),
					AutoUpdateEndTime:   ptr.String("00:30"),
				},
			},
			isValid: true,
		},
		{
			name: "start time invalid",
			schedule: SoftwareAutoUpdateSchedule{
				SoftwareAutoUpdateConfig: SoftwareAutoUpdateConfig{
					AutoUpdateEnabled:   ptr.Bool(true),
					AutoUpdateStartTime: ptr.String("invalid"),
					AutoUpdateEndTime:   ptr.String("15:30"),
				},
			},
			isValid: false,
		},
		{
			name: "end time invalid",
			schedule: SoftwareAutoUpdateSchedule{
				SoftwareAutoUpdateConfig: SoftwareAutoUpdateConfig{
					AutoUpdateEnabled:   ptr.Bool(true),
					AutoUpdateStartTime: ptr.String("14:30"),
					AutoUpdateEndTime:   ptr.String("invalid"),
				},
			},
			isValid: false,
		},
		{
			name: "start time hour out of range",
			schedule: SoftwareAutoUpdateSchedule{
				SoftwareAutoUpdateConfig: SoftwareAutoUpdateConfig{
					AutoUpdateEnabled:   ptr.Bool(true),
					AutoUpdateStartTime: ptr.String("24:00"),
					AutoUpdateEndTime:   ptr.String("15:30"),
				},
			},
			isValid: false,
		},
		{
			name: "end time hour out of range",
			schedule: SoftwareAutoUpdateSchedule{
				SoftwareAutoUpdateConfig: SoftwareAutoUpdateConfig{
					AutoUpdateEnabled:   ptr.Bool(true),
					AutoUpdateStartTime: ptr.String("14:30"),
					AutoUpdateEndTime:   ptr.String("24:00"),
				},
			},
			isValid: false,
		},
		{
			name: "start time unpadded hour accepted",
			schedule: SoftwareAutoUpdateSchedule{
				SoftwareAutoUpdateConfig: SoftwareAutoUpdateConfig{
					AutoUpdateEnabled:   new(true),
					AutoUpdateStartTime: new("1:00"),
					AutoUpdateEndTime:   new("15:30"),
				},
			},
			isValid: true,
		},
		{
			name: "end time unpadded hour accepted",
			schedule: SoftwareAutoUpdateSchedule{
				SoftwareAutoUpdateConfig: SoftwareAutoUpdateConfig{
					AutoUpdateEnabled:   new(true),
					AutoUpdateStartTime: new("14:30"),
					AutoUpdateEndTime:   new("1:00"),
				},
			},
			isValid: true,
		},
		{
			name: "start time with space rejected",
			schedule: SoftwareAutoUpdateSchedule{
				SoftwareAutoUpdateConfig: SoftwareAutoUpdateConfig{
					AutoUpdateEnabled:   new(true),
					AutoUpdateStartTime: new("20: 00"),
					AutoUpdateEndTime:   new("22:00"),
				},
			},
			isValid: false,
		},
		{
			name: "window is less than one hour",
			schedule: SoftwareAutoUpdateSchedule{
				SoftwareAutoUpdateConfig: SoftwareAutoUpdateConfig{
					AutoUpdateEnabled:   ptr.Bool(true),
					AutoUpdateStartTime: ptr.String("14:30"),
					AutoUpdateEndTime:   ptr.String("15:29"),
				},
			},
			isValid: false,
		},
		{
			name: "window is less than one hour (wrapped around midnight)",
			schedule: SoftwareAutoUpdateSchedule{
				SoftwareAutoUpdateConfig: SoftwareAutoUpdateConfig{
					AutoUpdateEnabled:   ptr.Bool(true),
					AutoUpdateStartTime: ptr.String("23:30"),
					AutoUpdateEndTime:   ptr.String("00:29"),
				},
			},
			isValid: false,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.schedule.WindowIsValid()
			if tc.isValid {
				assert.NoError(t, err)
			} else {
				assert.Error(t, err)
			}
		})
	}
}

func TestSoftwareCategoryNamesEqual(t *testing.T) {
	// "🖥️ Productivity" is the canonical default (U+1F5A5 + U+FE0F variation
	// selector). MySQL's utf8mb4_unicode_ci collation ignores the variation
	// selector, so the form without it must compare equal even though Go's
	// strings.EqualFold treats them as distinct byte sequences.
	const (
		productivityVS   = "\U0001F5A5\uFE0F Productivity" // with VS-16
		productivityNoVS = "\U0001F5A5 Productivity"       // without VS-16
		browsers         = "\U0001F30E Browsers"
	)

	// Sanity check that the two forms really are byte-distinct to plain Go
	// comparison, otherwise this test wouldn't be exercising anything.
	require.NotEqual(t, productivityVS, productivityNoVS)
	require.False(t, strings.EqualFold(productivityVS, productivityNoVS))

	cases := []struct {
		name string
		a    string
		b    string
		want bool
	}{
		{"identical", productivityVS, productivityVS, true},
		{"variation selector ignored", productivityVS, productivityNoVS, true},
		{"variation selector ignored, reversed", productivityNoVS, productivityVS, true},
		{"case insensitive", "Security", "security", true},
		{"distinct categories", productivityVS, browsers, false},
		{"empty equal", "", "", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, SoftwareCategoryNamesEqual(c.a, c.b))
		})
	}
}

func TestSoftwareCategoryReferenceMatches(t *testing.T) {
	const (
		productivityVS   = "\U0001F5A5\uFE0F Productivity"
		productivityNoVS = "\U0001F5A5 Productivity"
	)

	cases := []struct {
		name      string
		reference string
		stored    string
		want      bool
	}{
		{"exact emoji name", productivityVS, productivityVS, true},
		{"emoji name ignoring variation selector", productivityNoVS, productivityVS, true},
		{"legacy name maps to emoji default", "Productivity", productivityVS, true},
		{"legacy name maps even without stored variation selector", "Productivity", productivityNoVS, true},
		{"unrelated", "Productivity", "\U0001F30E Browsers", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, SoftwareCategoryReferenceMatches(c.reference, c.stored))
		})
	}
}

func TestValidateSoftwareSources(t *testing.T) {
	for _, tc := range []struct {
		name    string
		sources []string
		wantErr string
	}{
		{
			name:    "nil is unscoped, not invalid",
			sources: nil,
		},
		{
			name:    "empty is unscoped, not invalid",
			sources: []string{},
		},
		{
			name:    "distinct sources",
			sources: []string{"deb_packages", "rpm_packages"},
		},
		{
			name:    "single source",
			sources: []string{"go_binaries"},
		},
		{
			name:    "empty entry",
			sources: []string{"deb_packages", ""},
			wantErr: "empty software source",
		},
		{
			name:    "only an empty entry",
			sources: []string{""},
			wantErr: "empty software source",
		},
		{
			name:    "duplicate entry",
			sources: []string{"deb_packages", "rpm_packages", "deb_packages"},
			wantErr: `duplicate software source "deb_packages"`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateSoftwareSources(tc.sources)
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestParseSoftwareTypeFilter(t *testing.T) {
	const requiresSource = "extension_for requires source. Specify a browser or IDE extension source, like source=chrome_extensions&extension_for=brave."
	for _, tc := range []struct {
		name         string
		source       string
		extensionFor string
		want         SoftwareTypeFilter
		wantArg      string
		wantReason   string
	}{
		{
			name: "both absent",
		},
		{
			name:   "single source",
			source: "apps",
			want:   SoftwareTypeFilter{"apps": nil},
		},
		{
			name:   "dedupes sources",
			source: "apps,programs,apps",
			want:   SoftwareTypeFilter{"apps": nil, "programs": nil},
		},
		{
			name:   "nix packages",
			source: "nix_packages",
			want:   SoftwareTypeFilter{"nix_packages": nil},
		},
		{
			name:         "trims spaces",
			source:       "apps, chrome_extensions ",
			extensionFor: " brave",
			want:         SoftwareTypeFilter{"apps": nil, "chrome_extensions": {"brave"}},
		},
		{
			name:         "groups extension_for by source",
			source:       "apps,chrome_extensions,vscode_extensions,jetbrains_plugins",
			extensionFor: "brave,cursor,edge,brave,intellij_idea",
			want: SoftwareTypeFilter{
				"apps":              nil,
				"chrome_extensions": {"brave", "edge"},
				"vscode_extensions": {"cursor"},
				"jetbrains_plugins": {"intellij_idea"},
			},
		},
		{
			name:   "AI tool sources",
			source: "ai_clis,mcp_servers,ai_skills",
			want:   SoftwareTypeFilter{"ai_clis": nil, "mcp_servers": nil, "ai_skills": nil},
		},
		{
			name:       "the ai_tools pseudo-source is never stored",
			source:     "ai_tools",
			wantArg:    "source",
			wantReason: `Invalid source: "ai_tools" isn't a valid source. See the options: https://fleetdm.com/docs/rest-api/rest-api#list-software`,
		},
		{
			name:       "unknown source",
			source:     "apps,app",
			wantArg:    "source",
			wantReason: `Invalid source: "app" isn't a valid source. See the options: https://fleetdm.com/docs/rest-api/rest-api#list-software`,
		},
		{
			name:       "source is case sensitive",
			source:     "Apps",
			wantArg:    "source",
			wantReason: `Invalid source: "Apps" isn't a valid source. See the options: https://fleetdm.com/docs/rest-api/rest-api#list-software`,
		},
		{
			name:   "empty values in source are ignored",
			source: ",apps,,",
			want:   SoftwareTypeFilter{"apps": nil},
		},
		{
			name:   "only separators and spaces",
			source: " , ,",
		},
		{
			name:         "unknown extension_for",
			source:       "chrome_extensions",
			extensionFor: "brav",
			wantArg:      "extension_for",
			wantReason:   `Invalid extension_for: "brav" isn't a valid browser or IDE. See the options: https://fleetdm.com/docs/rest-api/rest-api#list-software`,
		},
		{
			// osquery's jetbrains_plugins.product_type is snake_case (kProductTypeToString), not the
			// CamelCase its table doc string claims.
			name:         "extension_for is case sensitive",
			source:       "jetbrains_plugins",
			extensionFor: "IntelliJIdea",
			wantArg:      "extension_for",
			wantReason:   `Invalid extension_for: "IntelliJIdea" isn't a valid browser or IDE. See the options: https://fleetdm.com/docs/rest-api/rest-api#list-software`,
		},
		{
			name:         "empty values in extension_for are ignored",
			source:       "chrome_extensions",
			extensionFor: "brave,",
			want:         SoftwareTypeFilter{"chrome_extensions": {"brave"}},
		},
		{
			name:         "extension_for without source",
			extensionFor: "brave",
			wantArg:      "extension_for",
			wantReason:   requiresSource,
		},
		{
			name:         "extension_for with only separators in source",
			source:       ",",
			extensionFor: "brave",
			wantArg:      "extension_for",
			wantReason:   requiresSource,
		},
		{
			name:         "only separators in extension_for without source",
			extensionFor: ",",
		},
		{
			name:         "extension_for whose source is not selected",
			source:       "apps,chrome_extensions",
			extensionFor: "cursor",
			wantArg:      "extension_for",
			wantReason:   `"cursor" is a "vscode_extensions" value, but source doesn't include "vscode_extensions".`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseSoftwareTypeFilter(tc.source, tc.extensionFor)
			if tc.wantReason == "" {
				require.NoError(t, err)
				require.Equal(t, tc.want, got)
				return
			}
			require.Nil(t, got)
			var argErr *InvalidArgumentError
			require.ErrorAs(t, err, &argErr)
			require.Equal(t, []map[string]string{{"name": tc.wantArg, "reason": tc.wantReason}}, argErr.Invalid())
		})
	}
}

func TestSoftwareFromOsqueryRowEpoch(t *testing.T) {
	cases := []struct {
		name   string
		source string
		epoch  string
		want   *uint32
	}{
		{"rpm with epoch", "rpm_packages", "1", new(uint32(1))},
		{"rpm with large epoch", "rpm_packages", "32", new(uint32(32))},
		{"rpm without epoch", "rpm_packages", "", nil},
		{"rpm with zero epoch", "rpm_packages", "0", nil},
		{"rpm with invalid epoch", "rpm_packages", "abc", nil},
		{"rpm with negative epoch", "rpm_packages", "-1", nil},
		{"non-rpm source ignores epoch", "deb_packages", "1", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sw, err := SoftwareFromOsqueryRow("tomcat", "9.0.117", tc.source, "", "", "2.el9_8", "noarch", "", "", "", "", "", tc.epoch)
			require.NoError(t, err)
			require.Equal(t, tc.want, sw.Epoch)
		})
	}
}

// TestSoftwareFromOsqueryRowRejectsNUL keeps a host from reporting one field that reads as two.
// The software identity joins its fields with a NUL, so a field that contains one could take the
// identity of different software.
func TestSoftwareFromOsqueryRowRejectsNUL(t *testing.T) {
	fromRow := func(row map[string]string) (*Software, error) {
		return SoftwareFromOsqueryRow(row["name"], row["version"], row["source"], row["vendor"], "", row["release"],
			row["arch"], row["bundle_identifier"], row["extension_id"], row["extension_for"], "", row["upgrade_code"], row["epoch"])
	}
	valid := map[string]string{
		"name": "tomcat", "version": "9.0.117", "source": "rpm_packages", "vendor": "Rocky", "release": "2.el9_8",
		"arch": "noarch", "epoch": "1",
	}
	_, err := fromRow(valid)
	require.NoError(t, err)

	for _, field := range []string{
		"name", "version", "source", "vendor", "release", "arch", "bundle_identifier", "extension_id", "extension_for", "upgrade_code",
	} {
		t.Run(field, func(t *testing.T) {
			row := maps.Clone(valid)
			row[field] += "\x00x"
			_, err := fromRow(row)
			require.ErrorContains(t, err, "NUL character")
		})
	}
}

// TestSoftwareEpochPartOfIdentity pins the epoch inside the software identity, so hosts that
// report different epochs for the same package never share a software row.
func TestSoftwareEpochPartOfIdentity(t *testing.T) {
	withoutEpoch := Software{Name: "tomcat", Version: "9.0.117", Release: "2.el9_8", Arch: "noarch", Vendor: "Rocky Enterprise Software Foundation", Source: "rpm_packages"}
	epoch1 := withoutEpoch
	epoch1.Epoch = new(uint32(1))
	epoch2 := withoutEpoch
	epoch2.Epoch = new(uint32(2))

	uniqueStrs := map[string]struct{}{}
	checksums := map[string]struct{}{}
	for _, sw := range []Software{withoutEpoch, epoch1, epoch2} {
		uniqueStrs[sw.ToUniqueStr()] = struct{}{}
		sum, err := sw.ComputeRawChecksum()
		require.NoError(t, err)
		checksums[string(sum)] = struct{}{}
	}
	require.Len(t, uniqueStrs, 3)
	require.Len(t, checksums, 3)

	// Software without an epoch can't have the checksum of software with one, whatever its fields
	// contain. A name ending in a NUL and the epoch could be stored before reported fields were
	// checked for NUL.
	forged := withoutEpoch
	forged.Name += "\x00epoch:1"
	forgedSum, err := forged.ComputeRawChecksum()
	require.NoError(t, err)
	epoch1Sum, err := epoch1.ComputeRawChecksum()
	require.NoError(t, err)
	require.NotEqual(t, epoch1Sum, forgedSum)

	// Software without an epoch keeps the checksum it had before the epoch was collected, so
	// existing rows are not replaced.
	sum, err := withoutEpoch.ComputeRawChecksum()
	require.NoError(t, err)
	require.Equal(t, "d4fb0090ed1f068afb08ef67d8e9efab", hex.EncodeToString(sum))

	// Epoch 0 is the same as no epoch.
	epoch0 := withoutEpoch
	epoch0.Epoch = new(uint32(0))
	require.Equal(t, withoutEpoch.ToUniqueStr(), epoch0.ToUniqueStr())
	sum0, err := epoch0.ComputeRawChecksum()
	require.NoError(t, err)
	require.Equal(t, sum, sum0)
}

// TestSoftwareAIToolNotPartOfIdentity pins the flag outside the software identity, so an
// existing row can be flagged in place instead of becoming a second row.
func TestSoftwareAIToolNotPartOfIdentity(t *testing.T) {
	sw := Software{Name: "Claude", Version: "1.2.4", Source: "apps", BundleIdentifier: "com.anthropic.claudefordesktop"}
	flagged := sw
	flagged.AITool = new(true)

	require.Equal(t, sw.ToUniqueStr(), flagged.ToUniqueStr())
	want, err := sw.ComputeRawChecksum()
	require.NoError(t, err)
	got, err := flagged.ComputeRawChecksum()
	require.NoError(t, err)
	require.Equal(t, want, got)
}

func TestTitleVendor(t *testing.T) {
	cases := []struct {
		name     string
		versions []SoftwareVersion
		want     string
	}{
		{name: "no versions", want: ""},
		{
			name:     "no hosts",
			versions: []SoftwareVersion{{ID: 1, Vendor: "Acme"}},
			want:     "",
		},
		{
			name: "most hosts wins",
			versions: []SoftwareVersion{
				{ID: 1, Vendor: "Acme", VendorHostsCount: 2},
				{ID: 2, Vendor: "Acme Inc.", VendorHostsCount: 5},
				{ID: 3, Vendor: "", VendorHostsCount: 1},
			},
			want: "Acme Inc.",
		},
		{
			name: "tie goes to the most recently added version",
			versions: []SoftwareVersion{
				{ID: 4, Vendor: "Newer", VendorHostsCount: 3},
				{ID: 2, Vendor: "Older", VendorHostsCount: 3},
			},
			want: "Newer",
		},
		{
			name: "most used version has no vendor",
			versions: []SoftwareVersion{
				{ID: 1, Vendor: "Acme", VendorHostsCount: 1},
				{ID: 2, Vendor: "", VendorHostsCount: 9},
			},
			want: "",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			require.Equal(t, c.want, TitleVendor(c.versions))
		})
	}
}

func TestHostSoftwareInstalledVendor(t *testing.T) {
	require.Empty(t, (&HostSoftwareWithInstaller{}).InstalledVendor())

	hs := &HostSoftwareWithInstaller{InstalledVersions: []*HostSoftwareInstalledVersion{
		{SoftwareID: 7, Vendor: "Newer"},
		{SoftwareID: 3, Vendor: "Older"},
		{SoftwareID: 9, Vendor: ""},
	}}
	require.Equal(t, "Newer", hs.InstalledVendor())
}

func TestSoftwareVendorAlwaysInJSON(t *testing.T) {
	for _, v := range []any{Software{}, SoftwareTitle{}, SoftwareTitleListResult{}, HostSoftwareWithInstaller{}} {
		b, err := json.Marshal(v)
		require.NoError(t, err)
		require.Contains(t, string(b), `"vendor":""`, "%T", v)
	}

	b, err := json.Marshal(SoftwareVersion{Vendor: "Acme"})
	require.NoError(t, err)
	require.NotContains(t, string(b), "vendor")
	b, err = json.Marshal(&HostSoftwareInstalledVersion{Vendor: "Acme"})
	require.NoError(t, err)
	require.NotContains(t, string(b), "vendor")
}

// TestSoftwareIdentityVendor pins the checksums and unique strings of software from every source
// that had a vendor before display-only vendors, so existing rows keep their identity, and shows
// that the vendor of a display-only source doesn't change the identity.
func TestSoftwareIdentityVendor(t *testing.T) {
	cases := []struct {
		sw        Software
		checksum  string
		uniqueStr string
	}{
		{
			Software{Name: "Google Chrome", Version: "131.0.6778.86", Source: "programs", Vendor: "Google LLC", UpgradeCode: new("{C1DFDF69-5945-32F2-A35E-EE94C99C7CF4}")},
			"92a487addef2cf273cbc411ff27ec252",
			"Google Chrome\x00131.0.6778.86\x00programs\x00\x00\x00Google LLC\x00\x00{C1DFDF69-5945-32F2-A35E-EE94C99C7CF4}",
		},
		{
			Software{Name: "7-Zip 24.08 (x64)", Version: "24.08", Source: "programs", Vendor: "Igor Pavlov", UpgradeCode: new("")},
			"f2161038b4a9c5eec68145ee91a3b0ce",
			"7-Zip 24.08 (x64)\x0024.08\x00programs\x00\x00\x00Igor Pavlov\x00",
		},
		{
			Software{Name: "openssl", Version: "3.0.7", Source: "rpm_packages", Vendor: "Red Hat, Inc.", Release: "27.el9", Arch: "x86_64"},
			"baf3a89417194c0bf6d6273cb9204ddd",
			"openssl\x003.0.7\x00rpm_packages\x00\x0027.el9\x00Red Hat, Inc.\x00x86_64",
		},
		{
			Software{Name: "python", Version: "2024.0.1", Source: "vscode_extensions", Vendor: "ms-python", ExtensionID: "ms-python.python", ExtensionFor: "vscode"},
			"38ca9f36a473744bff8d1baab28e5fae",
			"python\x002024.0.1\x00vscode_extensions\x00\x00\x00ms-python\x00\x00ms-python.python\x00vscode",
		},
		{
			Software{Name: "GitHub Copilot", Version: "1.5.30", Source: "jetbrains_plugins", Vendor: "GitHub", ExtensionFor: "GoLand"},
			"3bddeb0f40528824293f3535832b5e5e",
			"GitHub Copilot\x001.5.30\x00jetbrains_plugins\x00\x00\x00GitHub\x00\x00\x00GoLand",
		},
		{
			Software{Name: "Adobe Color Themes", Version: "7.0.0", Source: "adobe_plugins", Vendor: "Adobe", ExtensionID: "com.adobe.colorthemes"},
			"830aa458f745ec4ded4831880d1b35a5",
			"Adobe Color Themes\x007.0.0\x00adobe_plugins\x00\x00\x00Adobe\x00\x00com.adobe.colorthemes\x00",
		},
		// Display-only sources. The vendor below is left out of the identity, so these are the
		// checksums the rows already have, from when no vendor was collected.
		{
			Software{Name: "Safari", Version: "18.1", Source: "apps", BundleIdentifier: "com.apple.Safari", Vendor: "Apple"},
			"fc4bb06eb6acf89182760c1e275d0b71",
			"Safari\x0018.1\x00apps\x00com.apple.Safari",
		},
		{
			Software{Name: "Google Chrome", Version: "131.0.6778.86", Source: "apps", BundleIdentifier: "com.google.Chrome", Vendor: "Google LLC"},
			"dcaca66bdc9af76ee916d7a92f56a12e",
			"Google Chrome\x00131.0.6778.86\x00apps\x00com.google.Chrome",
		},
		{
			Software{Name: "1Password for Safari", Version: "2.25.0", Source: "safari_extensions", Vendor: "AgileBits Inc."},
			"5abca3e8c80cf5b6d5c5c2a6bfa1fb2e",
			"1Password for Safari\x002.25.0\x00safari_extensions\x00",
		},
		{
			Software{Name: "express", Version: "4.21.1", Source: "npm_packages", Vendor: "TJ Holowaychuk"},
			"cebd85d2662c4a7346f4f766dc4e2a14",
			"express\x004.21.1\x00npm_packages\x00",
		},
		{
			Software{Name: "requests", Version: "2.32.3", Source: "python_packages", Vendor: "Kenneth Reitz"},
			"a2a810525275913335babb417c3018a0",
			"requests\x002.32.3\x00python_packages\x00",
		},
		{
			Software{Name: "git", Version: "2.47.0", Source: "chocolatey_packages", Vendor: "The Git Development Community"},
			"6e2739d88a4d8f59c28a752419aa7de3",
			"git\x002.47.0\x00chocolatey_packages\x00",
		},
		{
			Software{Name: "uBlock Origin", Version: "1.61.0", Source: "chrome_extensions", Vendor: "Raymond Hill", ExtensionID: "cjpalhdlnbpafiamejdnhcphjbkeiagm", ExtensionFor: "chrome"},
			"d89b12e72ecc9d8bea863f9b06c59898",
			"uBlock Origin\x001.61.0\x00chrome_extensions\x00\x00cjpalhdlnbpafiamejdnhcphjbkeiagm\x00chrome",
		},
		{
			Software{Name: "uBlock Origin", Version: "1.61.0", Source: "firefox_addons", Vendor: "Raymond Hill", ExtensionID: "uBlock0@raymondhill.net", ExtensionFor: "firefox"},
			"53d326a387b6306a336731a024f45fb7",
			"uBlock Origin\x001.61.0\x00firefox_addons\x00\x00uBlock0@raymondhill.net\x00firefox",
		},
		{
			Software{Name: "openssl", Version: "3.0.2-0ubuntu1.18", Source: "deb_packages", Vendor: "Ubuntu Developers"},
			"a50a23303f8bb70d7940416b8bf27b72",
			"openssl\x003.0.2-0ubuntu1.18\x00deb_packages\x00",
		},
		{
			Software{Name: "ffmpeg", Version: "9.0.1", Source: "pacman_packages", Vendor: "Robin Candau", Release: "4", Arch: "x86_64"},
			"d0a1e2eccd0dc337f316232771a7c5c3",
			"ffmpeg\x009.0.1\x00pacman_packages\x00\x004\x00\x00x86_64",
		},
	}
	for _, tc := range cases {
		t.Run(tc.sw.Source+"/"+tc.sw.Name, func(t *testing.T) {
			sum, err := tc.sw.ComputeRawChecksum()
			require.NoError(t, err)
			assert.Equal(t, tc.checksum, hex.EncodeToString(sum))
			assert.Equal(t, tc.uniqueStr, tc.sw.ToUniqueStr())

			otherVendor := tc.sw
			otherVendor.Vendor = "Someone Else"
			otherSum, err := otherVendor.ComputeRawChecksum()
			require.NoError(t, err)
			if SoftwareVendorIsDisplayOnly(tc.sw.Source) {
				assert.Equal(t, sum, otherSum)
				assert.Equal(t, tc.sw.ToUniqueStr(), otherVendor.ToUniqueStr())
			} else {
				assert.NotEqual(t, sum, otherSum)
				assert.NotEqual(t, tc.sw.ToUniqueStr(), otherVendor.ToUniqueStr())
			}
		})
	}
}

func TestSoftwareVendorIsDisplayOnly(t *testing.T) {
	for _, source := range []string{"npm_packages", "python_packages", "chocolatey_packages", "chrome_extensions", "firefox_addons", "deb_packages", "pacman_packages", "apps", "safari_extensions"} {
		assert.True(t, SoftwareVendorIsDisplayOnly(source), source)
	}
	for _, source := range []string{"programs", "rpm_packages", "vscode_extensions", "jetbrains_plugins", "adobe_plugins", "homebrew_packages", ""} {
		assert.False(t, SoftwareVendorIsDisplayOnly(source), source)
	}
}

func TestRemoveEmailsFromVendor(t *testing.T) {
	cases := map[string]string{
		"":                                  "",
		"Anthropic":                         "Anthropic",
		"  Google LLC  ":                    "Google LLC",
		"Anthropic <support@anthropic.com>": "Anthropic",
		"Ubuntu Developers <ubuntu-devel-discuss@lists.ubuntu.com>": "Ubuntu Developers",
		"Isaac Z. Schlueter <i@izs.me> (http://blog.izs.me)":        "Isaac Z. Schlueter",
		"Jane Doe (https://example.com/jane)":                       "Jane Doe",
		"Jane Doe jane@example.com":                                 "Jane Doe",
		"Jane Doe (jane@example.com)":                               "Jane Doe",
		"Jane Doe ( jane@example.com )":                             "Jane Doe",
		"jane@example.com":                                          "",
		"<jane@example.com>":                                        "",
		"Jane Doe <jane@example.com>, John Roe <john@example.com>":  "Jane Doe, John Roe",
		"Python Packaging Authority (PyPA)":                         "Python Packaging Authority (PyPA)",
		"Raymond Hill & contributors":                               "Raymond Hill & contributors",
		"@vercel":                                                   "@vercel",
	}
	for in, want := range cases {
		assert.Equal(t, want, RemoveEmailsFromVendor(in), in)
	}
}

func TestSoftwareFromOsqueryRowVendor(t *testing.T) {
	fromRow := func(source, vendor string) *Software {
		sw, err := SoftwareFromOsqueryRow("pkg", "1.0", source, vendor, "", "", "", "", "", "", "", "", "")
		require.NoError(t, err)
		return sw
	}

	// Display-only sources lose the email.
	for _, source := range []string{"npm_packages", "python_packages", "chocolatey_packages", "chrome_extensions", "firefox_addons", "deb_packages", "pacman_packages", "apps", "safari_extensions"} {
		assert.Equal(t, "Anthropic", fromRow(source, "Anthropic <support@anthropic.com>").Vendor, source)
	}
	// Other sources keep the value as reported, since it's part of their identity.
	assert.Equal(t, "1Password <support@1password.com>", fromRow("rpm_packages", "1Password <support@1password.com>").Vendor)

	// Long values are truncated after the email is removed.
	long := strings.Repeat("Maintainer ", 20)
	sw := fromRow("deb_packages", long+"<team@example.com>")
	assert.Equal(t, SoftwareVendorMaxLength, utf8.RuneCountInString(sw.Vendor))
	assert.True(t, strings.HasSuffix(sw.Vendor, "..."))
	assert.NotContains(t, sw.Vendor, "@")
	short := "Ubuntu Developers <" + strings.Repeat("x", 120) + "@lists.ubuntu.com>"
	assert.Equal(t, "Ubuntu Developers", fromRow("deb_packages", short).Vendor)
}
