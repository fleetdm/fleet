// Package systemextensions reads and writes the configuration profiles in
// docs/solutions/fleet-maintained-apps, which allow the system extensions that
// macOS Fleet-maintained apps ship.
package systemextensions

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"text/template"

	"github.com/google/uuid"
	"github.com/micromdm/plist"
)

// ProfilesPath is relative to the repo root.
const ProfilesPath = "docs/solutions/fleet-maintained-apps"

const (
	payloadType          = "com.apple.system-extension-policy"
	profileSuffix        = "-system-extensions.mobileconfig"
	TypeDriver           = "DriverExtension"
	TypeNetwork          = "NetworkExtension"
	TypeEndpointSecurity = "EndpointSecurityExtension"
)

// Extension is a system extension found in an installed app. Types is empty
// for kinds Apple's payload has no type for, such as camera extensions.
type Extension struct {
	TeamID   string
	BundleID string
	Types    []string
}

// Policy maps team IDs to what the profile allows for them.
type Policy struct {
	BundleIDs map[string][]string `plist:"AllowedSystemExtensions"`
	Types     map[string][]string `plist:"AllowedSystemExtensionTypes"`
}

// NewPolicy returns the policy that allows exactly the given extensions.
func NewPolicy(extensions []Extension) Policy {
	p := Policy{BundleIDs: map[string][]string{}, Types: map[string][]string{}}
	untyped := map[string]bool{}
	for _, ext := range extensions {
		p.BundleIDs[ext.TeamID] = append(p.BundleIDs[ext.TeamID], ext.BundleID)
		p.Types[ext.TeamID] = append(p.Types[ext.TeamID], ext.Types...)
		if len(ext.Types) == 0 {
			untyped[ext.TeamID] = true
		}
	}
	// Listing any type for a team blocks its extensions of every other type, so
	// a team with an extension that has no type can't have a list.
	for team := range untyped {
		delete(p.Types, team)
	}
	return p.normalized()
}

func (p Policy) normalized() Policy {
	sorted := func(m map[string][]string) map[string][]string {
		out := make(map[string][]string, len(m))
		for team, values := range m {
			if len(values) > 0 {
				out[team] = slices.Compact(slices.Sorted(slices.Values(values)))
			}
		}
		return out
	}
	return Policy{BundleIDs: sorted(p.BundleIDs), Types: sorted(p.Types)}
}

func (p Policy) Empty() bool { return len(p.BundleIDs) == 0 }

func (p Policy) Equal(other Policy) bool {
	return maps.EqualFunc(p.BundleIDs, other.BundleIDs, slices.Equal) && maps.EqualFunc(p.Types, other.Types, slices.Equal)
}

// ProfilePath returns the path of an app's profile, relative to the repo root.
func ProfilePath(slug string) string {
	token, _, _ := strings.Cut(slug, "/")
	return path.Join(ProfilesPath, token+profileSuffix)
}

// SlugForProfile is the inverse of ProfilePath.
func SlugForProfile(filename string) (string, bool) {
	token, ok := strings.CutSuffix(path.Base(filename), profileSuffix)
	return token + "/darwin", ok && token != ""
}

// Parse reads the policy from a profile.
func Parse(profile []byte) (Policy, error) {
	var parsed struct {
		PayloadContent []struct {
			PayloadType string
			Policy
		}
	}
	if err := plist.Unmarshal(profile, &parsed); err != nil {
		return Policy{}, fmt.Errorf("parsing configuration profile: %w", err)
	}
	for _, payload := range parsed.PayloadContent {
		if payload.PayloadType == payloadType {
			return payload.normalized(), nil
		}
	}
	return Policy{}, errors.New("configuration profile has no " + payloadType + " payload")
}

var profileTemplate = template.Must(template.New("").Funcs(template.FuncMap{
	"xml": func(s string) (string, error) {
		var b bytes.Buffer
		err := xml.EscapeText(&b, []byte(s))
		return b.String(), err
	},
}).Parse(`{{define "teams"}}			<dict>
{{- range $team, $values := .}}
				<key>{{xml $team}}</key>
				<array>
{{- range $values}}
					<string>{{xml .}}</string>
{{- end}}
				</array>
{{- end}}
			</dict>{{end -}}
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadContent</key>
	<array>
		<dict>
			<key>AllowUserOverrides</key>
			<true/>
{{- if .Policy.Types}}
			<key>AllowedSystemExtensionTypes</key>
{{template "teams" .Policy.Types}}
{{- end}}
			<key>AllowedSystemExtensions</key>
{{template "teams" .Policy.BundleIDs}}
			<key>PayloadDisplayName</key>
			<string>{{xml .AppName}} system extensions</string>
			<key>PayloadIdentifier</key>
			<string>{{xml .Identifier}}.policy</string>
			<key>PayloadType</key>
			<string>com.apple.system-extension-policy</string>
			<key>PayloadUUID</key>
			<string>{{.PayloadUUID}}</string>
			<key>PayloadVersion</key>
			<integer>1</integer>
			<key>RemovableSystemExtensions</key>
{{template "teams" .Policy.BundleIDs}}
		</dict>
	</array>
	<key>PayloadDescription</key>
	<string>Allows the system extensions that {{xml .AppName}} ships to load without asking the end user.</string>
	<key>PayloadDisplayName</key>
	<string>{{xml .AppName}} - Allow system extensions</string>
	<key>PayloadIdentifier</key>
	<string>{{xml .Identifier}}</string>
	<key>PayloadScope</key>
	<string>System</string>
	<key>PayloadType</key>
	<string>Configuration</string>
	<key>PayloadUUID</key>
	<string>{{.ProfileUUID}}</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
</dict>
</plist>
`))

// Render writes an app's profile. The identifiers come from the slug, so a
// newer copy of a profile replaces the installed one.
func Render(appName, slug string, policy Policy) ([]byte, error) {
	if policy.Empty() {
		return nil, errors.New("no system extensions to allow")
	}
	token, _, _ := strings.Cut(slug, "/")
	identifier := "com.fleetdm.fleet-maintained-apps." + strings.ReplaceAll(token, "@", "-") + ".system-extensions"
	stableUUID := func(name string) string {
		return strings.ToUpper(uuid.NewSHA1(uuid.NameSpaceDNS, []byte(name)).String())
	}
	var b bytes.Buffer
	err := profileTemplate.Execute(&b, map[string]any{
		"AppName":     appName,
		"Identifier":  identifier,
		"Policy":      policy.normalized(),
		"ProfileUUID": stableUUID(identifier),
		"PayloadUUID": stableUUID(identifier + ".policy"),
	})
	return b.Bytes(), err
}
