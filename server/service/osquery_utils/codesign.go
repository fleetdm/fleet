package osquery_utils

import (
	"regexp"
	"strings"
)

const (
	codesignDeveloperIDPrefix = "Developer ID Application: "
	codesignMacAppStore       = "Apple Mac OS Application Signing"
)

// codesignAppleAuthorities sign the apps built into macOS. macOS 26 renamed "Software Signing" to
// "macOS Software Signing".
var codesignAppleAuthorities = map[string]struct{}{
	"Software Signing":       {},
	"macOS Software Signing": {},
}

var codesignDeveloperIDTeamSuffix = regexp.MustCompile(`^(.+?)\s*\(([^()]*)\)$`)

// parseDeveloperIDAuthority returns the developer name and team identifier of a Developer ID
// authority, e.g. "Developer ID Application: Google LLC (EQHXZ8M8AV)".
func parseDeveloperIDAuthority(authority string) (name, teamID string, ok bool) {
	rest, ok := strings.CutPrefix(authority, codesignDeveloperIDPrefix)
	if !ok {
		return "", "", false
	}
	rest = strings.TrimSpace(rest)
	if m := codesignDeveloperIDTeamSuffix.FindStringSubmatch(rest); m != nil {
		return m[1], m[2], m[1] != ""
	}
	return rest, "", rest != ""
}

// codesignVendor returns the vendor of software signed by authority with teamID.
// developerNamesByTeamID holds the names that the host's Developer ID-signed software reports.
func codesignVendor(authority, teamID string, developerNamesByTeamID map[string]string) string {
	if _, ok := codesignAppleAuthorities[authority]; ok {
		return "Apple"
	}
	if name, _, ok := parseDeveloperIDAuthority(authority); ok {
		return name
	}
	// Apple signs Mac App Store apps, so only the team identifier says who the developer is. Apple's
	// own App Store apps get "" because no Developer ID certificate names Apple's team.
	if authority == codesignMacAppStore && teamID != "" {
		return developerNamesByTeamID[teamID]
	}
	// Development, in-house, ad hoc and unsigned.
	return ""
}

// mergeCodesignResults adds the macos_codesign results to the software rows with the same path.
func mergeCodesignResults(mainSoftwareResults, codesignResults []map[string]string) []map[string]string {
	if len(codesignResults) == 0 {
		return mainSoftwareResults
	}

	codesignByPath := make(map[string]map[string]string, len(codesignResults))
	developerNamesByTeamID := make(map[string]string)
	for _, row := range codesignResults {
		codesignByPath[row["path"]] = row
		if name, authorityTeamID, ok := parseDeveloperIDAuthority(row["authority"]); ok {
			teamID := row["team_identifier"]
			if teamID == "" {
				teamID = authorityTeamID
			}
			if teamID != "" {
				developerNamesByTeamID[teamID] = name
			}
		}
	}

	for _, result := range mainSoftwareResults {
		codesign, ok := codesignByPath[result["installed_path"]]
		if !ok {
			continue
		}
		result["team_identifier"] = codesign["team_identifier"]
		result["cdhash_sha256"] = codesign["cdhash_sha256"]

		// fleetd older than 1.66.0 reports no authority, and the vendor stays "".
		authority, ok := codesign["authority"]
		if !ok {
			continue
		}
		if source := result["source"]; source != "apps" && source != "safari_extensions" {
			continue
		}
		result["vendor"] = codesignVendor(authority, codesign["team_identifier"], developerNamesByTeamID)
	}

	return mainSoftwareResults
}
