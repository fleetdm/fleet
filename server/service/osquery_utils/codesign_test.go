package osquery_utils

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCodesignVendor(t *testing.T) {
	developers := map[string]string{"UBF8T346G9": "Microsoft Corporation"}
	cases := []struct {
		name, authority, teamID, want string
	}{
		{"developer id", "Developer ID Application: Google LLC (EQHXZ8M8AV)", "EQHXZ8M8AV", "Google LLC"},
		{"developer id with parentheses in the name", "Developer ID Application: Foo (Europe) Ltd (ABCDE12345)", "ABCDE12345", "Foo (Europe) Ltd"},
		{"developer id without a team", "Developer ID Application: Acme", "", "Acme"},
		{"built in", "Software Signing", "", "Apple"},
		{"built in on macOS 26", "macOS Software Signing", "", "Apple"},
		{"app store with a developer id match", "Apple Mac OS Application Signing", "UBF8T346G9", "Microsoft Corporation"},
		{"app store without a match", "Apple Mac OS Application Signing", "ABCDE12345", ""},
		{"apple's own app store app", "Apple Mac OS Application Signing", "59GAB85EFG", ""},
		{"app store without a team", "Apple Mac OS Application Signing", "", ""},
		{"development", "Apple Development: Jane Doe (ABCDE12345)", "ABCDE12345", ""},
		{"distribution", "Apple Distribution: Acme Inc (ABCDE12345)", "ABCDE12345", ""},
		{"ad hoc or unsigned", "", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, codesignVendor(tc.authority, tc.teamID, developers))
		})
	}
}

func TestMergeCodesignResults(t *testing.T) {
	software := func() []map[string]string {
		return []map[string]string{
			{"name": "Google Chrome", "source": "apps", "vendor": "", "installed_path": "/Applications/Google Chrome.app"},
			{"name": "Safari", "source": "apps", "vendor": "", "installed_path": "/Applications/Safari.app"},
			{"name": "Microsoft Word", "source": "apps", "vendor": "", "installed_path": "/Applications/Microsoft Word.app"},
			{"name": "Microsoft Teams", "source": "apps", "vendor": "", "installed_path": "/Applications/Microsoft Teams.app"},
			{"name": "Things", "source": "apps", "vendor": "", "installed_path": "/Applications/Things3.app"},
			{"name": "Xcode", "source": "apps", "vendor": "", "installed_path": "/Applications/Xcode.app"},
			{"name": "My Tool", "source": "apps", "vendor": "", "installed_path": "/Applications/My Tool.app"},
			{"name": "Unsigned", "source": "apps", "vendor": "", "installed_path": "/Applications/Unsigned.app"},
			{"name": "Not In Codesign", "source": "apps", "vendor": "", "installed_path": "/Applications/Not In Codesign.app"},
			{"name": "Bitwarden for Safari", "source": "safari_extensions", "vendor": "", "installed_path": "/Applications/Bitwarden.app/Contents/PlugIns/safari.appex"},
			{"name": "Grammarly for Safari", "source": "safari_extensions", "vendor": "", "installed_path": "/Applications/Grammarly.app/Contents/PlugIns/Grammarly.appex"},
			{"name": "git", "source": "homebrew_packages", "vendor": "", "installed_path": "/Applications/Odd.app"},
		}
	}
	codesign := []map[string]string{
		{"path": "/Applications/Google Chrome.app", "team_identifier": "EQHXZ8M8AV", "cdhash_sha256": "aa", "authority": "Developer ID Application: Google LLC (EQHXZ8M8AV)"},
		{"path": "/Applications/Safari.app", "team_identifier": "", "cdhash_sha256": "bb", "authority": "macOS Software Signing"},
		// The App Store app comes before the Developer ID app it gets its name from.
		{"path": "/Applications/Microsoft Word.app", "team_identifier": "UBF8T346G9", "cdhash_sha256": "cc", "authority": "Apple Mac OS Application Signing"},
		{"path": "/Applications/Microsoft Teams.app", "team_identifier": "UBF8T346G9", "cdhash_sha256": "dd", "authority": "Developer ID Application: Microsoft Corporation (UBF8T346G9)"},
		{"path": "/Applications/Things3.app", "team_identifier": "JLMPQHK86H", "cdhash_sha256": "ee", "authority": "Apple Mac OS Application Signing"},
		{"path": "/Applications/Xcode.app", "team_identifier": "59GAB85EFG", "cdhash_sha256": "ff", "authority": "Apple Mac OS Application Signing"},
		{"path": "/Applications/My Tool.app", "team_identifier": "ABCDE12345", "cdhash_sha256": "11", "authority": "Apple Development: Jane Doe (ABCDE12345)"},
		{"path": "/Applications/Unsigned.app", "team_identifier": "", "authority": ""},
		{"path": "/Applications/Bitwarden.app/Contents/PlugIns/safari.appex", "team_identifier": "2BUA8C4S2C", "cdhash_sha256": "22", "authority": "Developer ID Application: Bitwarden Inc. (2BUA8C4S2C)"},
		{"path": "/Applications/Grammarly.app/Contents/PlugIns/Grammarly.appex", "team_identifier": "W8F64X92K3", "cdhash_sha256": "33", "authority": "Apple Mac OS Application Signing"},
		{"path": "/Applications/Odd.app", "team_identifier": "EQHXZ8M8AV", "cdhash_sha256": "44", "authority": "Developer ID Application: Google LLC (EQHXZ8M8AV)"},
	}

	t.Run("fleetd with the authority column", func(t *testing.T) {
		got := mergeCodesignResults(software(), codesign)
		vendors := map[string]string{}
		for _, r := range got {
			vendors[r["name"]] = r["vendor"]
		}
		require.Equal(t, map[string]string{
			"Google Chrome":        "Google LLC",
			"Safari":               "Apple",
			"Microsoft Word":       "Microsoft Corporation",
			"Microsoft Teams":      "Microsoft Corporation",
			"Things":               "",
			"Xcode":                "",
			"My Tool":              "",
			"Unsigned":             "",
			"Not In Codesign":      "",
			"Bitwarden for Safari": "Bitwarden Inc.",
			"Grammarly for Safari": "",
			"git":                  "",
		}, vendors)
		require.Equal(t, "EQHXZ8M8AV", got[0]["team_identifier"])
		require.Equal(t, "aa", got[0]["cdhash_sha256"])
		require.Equal(t, "2BUA8C4S2C", got[9]["team_identifier"])
		require.Equal(t, "22", got[9]["cdhash_sha256"])
		require.NotContains(t, got[8], "team_identifier")
	})

	t.Run("a safari extension gets an app store name from an app on the host", func(t *testing.T) {
		rows := append(codesign, map[string]string{
			"path": "/Applications/Grammarly Desktop.app", "team_identifier": "W8F64X92K3", "authority": "Developer ID Application: Grammarly, Inc. (W8F64X92K3)",
		})
		got := mergeCodesignResults(software(), rows)
		require.Equal(t, "Grammarly, Inc.", got[10]["vendor"])
	})

	t.Run("fleetd without the authority column", func(t *testing.T) {
		var old []map[string]string
		for _, r := range codesign {
			old = append(old, map[string]string{"path": r["path"], "team_identifier": r["team_identifier"], "cdhash_sha256": r["cdhash_sha256"]})
		}
		got := mergeCodesignResults(software(), old)
		for _, r := range got {
			require.Empty(t, r["vendor"], r["name"])
		}
		require.Equal(t, "EQHXZ8M8AV", got[0]["team_identifier"])
		require.Equal(t, "aa", got[0]["cdhash_sha256"])
	})

	t.Run("no results", func(t *testing.T) {
		require.Equal(t, software(), mergeCodesignResults(software(), nil))
	})
}

func TestCodesignQueryReadsAppsAndSafariExtensions(t *testing.T) {
	q := SoftwareOverrideQueries["macos_codesign"]
	require.Contains(t, q.Query, "FROM apps a")
	require.Contains(t, q.Query, "CROSS JOIN safari_extensions s USING (uid)")
	require.NotContains(t, q.Query, "authority", "naming the column fails the query on fleetd older than 1.66.0")
	require.Equal(t, discoveryTable("codesign"), q.Discovery)
}
