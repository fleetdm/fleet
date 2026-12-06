// Package spec contains functionality to parse "Fleet specs" yaml files
// (which are concatenated yaml files) that can be applied to a Fleet server.
package spec

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"maps"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/fleetdm/fleet/v4/pkg/removednames"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/platform/endpointer"
	"github.com/fleetdm/fleet/v4/server/platform/logging"
	"github.com/ghodss/yaml"
	"github.com/hashicorp/go-multierror"
)

var yamlSeparator = regexp.MustCompile(`(?m:^---[\t ]*)`)

var (
	envOverridesMu sync.RWMutex
	envOverrides   map[string]string
)

// SetEnvOverrides sets environment variable overrides that take precedence over
// os.LookupEnv during env expansion in GitOps file parsing. Pass nil to clear.
func SetEnvOverrides(overrides map[string]string) {
	envOverridesMu.Lock()
	defer envOverridesMu.Unlock()
	if overrides == nil {
		envOverrides = nil
		return
	}
	envOverrides = make(map[string]string, len(overrides))
	maps.Copy(envOverrides, overrides)
}

// lookupEnv checks env overrides first, then falls back to os.LookupEnv.
func lookupEnv(key string) (string, bool) {
	envOverridesMu.RLock()
	if envOverrides != nil {
		if v, ok := envOverrides[key]; ok {
			envOverridesMu.RUnlock()
			return v, true
		}
	}
	envOverridesMu.RUnlock()
	return os.LookupEnv(key)
}

// Group holds a set of "specs" that can be applied to a Fleet server.
type Group struct {
	Queries  []*fleet.QuerySpec
	Teams    []json.RawMessage
	Labels   []*fleet.LabelSpec
	Policies []*fleet.PolicySpec
	Software []*fleet.SoftwarePackageSpec
	// This needs to be interface{} to allow for the patch logic. Otherwise we send a request that looks to the
	// server like the user explicitly set the zero values.
	AppConfig              interface{}
	EnrollSecret           *fleet.EnrollSecretSpec
	TeamsDryRunAssumptions *fleet.TeamSpecsDryRunAssumptions
	CertificateAuthorities *fleet.GroupedCertificateAuthorities
	// MicrosoftGraphCredentials is applied through its own endpoint rather than the app config.
	MicrosoftGraphCredentials *[]fleet.MicrosoftGraphCredential
}

// Metadata holds the metadata for a single YAML section/item.
type Metadata struct {
	Kind    string          `json:"kind"`
	Version string          `json:"apiVersion"`
	Spec    json.RawMessage `json:"spec"`
}

// rewriteNewToOldKeys uses RewriteDeprecatedKeys to rewrite new (renameto)
// key names back to old (json tag) names so that structs can be unmarshaled
// correctly when input uses the new key names.
func rewriteNewToOldKeys(raw json.RawMessage, target any) (json.RawMessage, map[string]string, error) {
	return rewriteNewToOldKeysWithRules(raw, endpointer.ExtractAliasRules(target))
}

func rewriteNewToOldKeysWithRules(raw json.RawMessage, rules []endpointer.AliasRule) (json.RawMessage, map[string]string, error) {
	if len(rules) == 0 {
		return raw, nil, nil
	}
	result, deprecatedKeysMap, err := endpointer.RewriteDeprecatedKeys(raw, rules)
	if err != nil {
		return nil, nil, err // fall back to original on error
	}
	return result, deprecatedKeysMap, nil
}

// Since Fleet 5 the config and fleet API types don't have the profiles, scripts, and setup
// experience items, but config and fleet specs still list them next to the settings, so their
// renamed and removed key names come from the GitOps types.
var gitOpsOnlyKeyTypes = []any{
	fleet.GitOpsMacOSSettings{},
	fleet.GitOpsWindowsSettings{},
	fleet.GitOpsAndroidSettings{},
	fleet.GitOpsMacOSSetup{},
}

// SpecAliasRules returns the renamed keys of a config or fleet spec, whose API type is target.
func SpecAliasRules(target any) []endpointer.AliasRule {
	rules := endpointer.ExtractAliasRules(target)
	for _, t := range gitOpsOnlyKeyTypes {
		rules = append(rules, endpointer.ExtractAliasRules(t)...)
	}
	return uniqueRules(rules)
}

// SpecRemovedKeyRules returns the removed keys of a config or fleet spec, whose API type is target.
func SpecRemovedKeyRules(target any) []endpointer.RemovedKeyRule {
	rules := endpointer.ExtractRemovedKeyRules(target)
	for _, t := range gitOpsOnlyKeyTypes {
		rules = append(rules, endpointer.ExtractRemovedKeyRules(t)...)
	}
	return uniqueRules(rules)
}

// The GitOps types embed the API types, so their rules repeat some of target's.
func uniqueRules[T any](rules []T) []T {
	seen := make(map[string]struct{}, len(rules))
	unique := rules[:0:0]
	for _, r := range rules {
		key := fmt.Sprintf("%+v", r)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		unique = append(unique, r)
	}
	return unique
}

type GroupFromBytesOpts struct {
	LogFn func(format string, args ...any)
}

// GroupFromBytes parses a Group from concatenated YAML specs.
func GroupFromBytes(b []byte, options ...GroupFromBytesOpts) (*Group, error) {
	// Get optional logger.
	var logFn func(format string, args ...any)
	if len(options) > 0 {
		logFn = options[0].LogFn
	}

	specs := &Group{}
	for _, specItem := range SplitYaml(string(b)) {
		var s Metadata
		if err := yaml.Unmarshal([]byte(specItem), &s); err != nil {
			return nil, fmt.Errorf("failed to unmarshal spec item %w: \n%s", err, specItem)
		}

		kind := strings.ToLower(s.Kind)

		if s.Spec == nil {
			if kind == "" {
				return nil, errors.New(`Missing required fields ("spec", "kind") on provided configuration.`)
			}
			return nil, fmt.Errorf(`Missing required fields ("spec") on provided %q configuration.`, s.Kind)
		}

		var deprecatedKeysMap map[string]string
		switch kind {
		case fleet.QueryKind, fleet.ReportKind:
			if logFn != nil && kind == fleet.QueryKind {
				logFn("[!] `kind: query` is deprecated, please use `kind: report` instead.\n")
			}
			var err error
			s.Spec, deprecatedKeysMap, err = rewriteNewToOldKeys(s.Spec, fleet.QuerySpec{})
			if err != nil {
				return nil, fmt.Errorf("in %s spec: %w", kind, err)
			}
			var querySpec *fleet.QuerySpec
			if err := yaml.Unmarshal(s.Spec, &querySpec); err != nil {
				return nil, fmt.Errorf("unmarshaling %s spec: %w", kind, err)
			}
			specs.Queries = append(specs.Queries, querySpec)

		case "pack":
			// Reject the whole file so a pack is never silently dropped from an apply.
			return nil, removedNameError(removednames.KindSpecKind, "pack")

		case fleet.LabelKind:
			var err error
			s.Spec, deprecatedKeysMap, err = rewriteNewToOldKeys(s.Spec, fleet.LabelSpec{})
			if err != nil {
				return nil, fmt.Errorf("in %s spec: %w", kind, err)
			}
			var labelSpec *fleet.LabelSpec
			if err := yaml.Unmarshal(s.Spec, &labelSpec); err != nil {
				return nil, fmt.Errorf("unmarshaling %s spec: %w", kind, err)
			}
			// Distinguish between hosts key omitted (nil, preserve membership)
			// and hosts key present with null value (clear all hosts). Both
			// unmarshal to nil, so check the raw YAML for key presence.
			if labelSpec.Hosts == nil {
				if hostsKeyPresent(s.Spec) {
					labelSpec.Hosts = []string{}
				}
			}
			specs.Labels = append(specs.Labels, labelSpec)

		case fleet.PolicyKind:
			var err error
			s.Spec, deprecatedKeysMap, err = rewriteNewToOldKeys(s.Spec, fleet.PolicySpec{})
			if err != nil {
				return nil, fmt.Errorf("in %s spec: %w", kind, err)
			}
			var policySpec *fleet.PolicySpec
			if err := yaml.Unmarshal(s.Spec, &policySpec); err != nil {
				return nil, fmt.Errorf("unmarshaling %s spec: %w", kind, err)
			}
			specs.Policies = append(specs.Policies, policySpec)

		case fleet.AppConfigKind:
			var err error
			s.Spec, deprecatedKeysMap, err = rewriteNewToOldKeysWithRules(s.Spec, SpecAliasRules(fleet.AppConfig{}))
			if err != nil {
				return nil, fmt.Errorf("in %s spec: %w", kind, err)
			}
			if specs.AppConfig != nil {
				return nil, errors.New("config defined twice in the same file")
			}

			var appConfigSpec interface{}
			if err := yaml.Unmarshal(s.Spec, &appConfigSpec); err != nil {
				return nil, fmt.Errorf("unmarshaling %s spec: %w", kind, err)
			}
			specs.AppConfig = appConfigSpec

		case fleet.EnrollSecretKind:
			if specs.AppConfig != nil {
				return nil, errors.New("enroll_secret defined twice in the same file")
			}

			var enrollSecretSpec *fleet.EnrollSecretSpec
			if err := yaml.Unmarshal(s.Spec, &enrollSecretSpec); err != nil {
				return nil, fmt.Errorf("unmarshaling %s spec: %w", kind, err)
			}
			specs.EnrollSecret = enrollSecretSpec

		case fleet.UserRolesKind:
			return nil, removedNameError(removednames.KindSpecKind, fleet.UserRolesKind)

		case fleet.TeamKind:
			return nil, removedNameError(removednames.KindSpecKind, "team")

		case fleet.FleetKind:
			// unmarshal to a raw map as we don't want to strip away unknown/invalid
			// fields at this point - that validation is done in the apply spec/fleets
			// endpoint so that it is enforced for both the API and the CLI.
			rawTeam := make(map[string]json.RawMessage)
			if err := yaml.Unmarshal(s.Spec, &rawTeam); err != nil {
				return nil, fmt.Errorf("unmarshaling %s spec: %w", kind, err)
			}
			if _, ok := rawTeam["team"]; ok {
				return nil, removedNameError(removednames.KindYAMLKey, "spec.team")
			}

			var (
				teamRaw json.RawMessage
				err     error
			)
			teamRaw, deprecatedKeysMap, err = rewriteNewToOldKeysWithRules(rawTeam["fleet"], SpecAliasRules(fleet.TeamSpec{}))
			if err != nil {
				return nil, fmt.Errorf("in %s spec: %w", kind, err)
			}
			specs.Teams = append(specs.Teams, teamRaw)

		default:
			return nil, fmt.Errorf("unknown kind %q", s.Kind)
		}

		if logFn != nil && len(deprecatedKeysMap) > 0 && logging.TopicEnabled(logging.DeprecatedFieldTopic) {
			oldKeys := make([]string, 0, len(deprecatedKeysMap))
			for oldKey := range deprecatedKeysMap {
				oldKeys = append(oldKeys, oldKey)
			}
			sort.Strings(oldKeys)
			for _, oldKey := range oldKeys {
				logFn(fmt.Sprintf("[!] In %s: `%s` is deprecated, please use `%s` instead.\n", kind, oldKey, deprecatedKeysMap[oldKey]))
			}
		}
	}
	return specs, nil
}

// removedNameError is the error for a removed name found in a spec file, with its Fleet 5 message.
func removedNameError(kind removednames.Kind, name string) error {
	if entry, ok := removednames.Find(kind, name, ""); ok {
		return errors.New(entry.Message())
	}
	return fmt.Errorf("%q is not available anymore", name)
}

// SplitYaml splits a text file into separate yaml documents divided by ---
func SplitYaml(in string) []string {
	var out []string
	for _, chunk := range yamlSeparator.Split(in, -1) {
		chunk = strings.TrimSpace(chunk)
		if chunk == "" {
			continue
		}
		out = append(out, chunk)
	}
	return out
}

func generateRandomString(sizeBytes int) string {
	b := make([]byte, sizeBytes)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// secretHandling defines how to handle FLEET_SECRET_ variables
type secretHandling int

const (
	// secretsReject returns an error if FLEET_SECRET_ variables are found
	secretsReject secretHandling = iota
	// secretsIgnore leaves FLEET_SECRET_ variables as-is (for server to handle)
	secretsIgnore
	// secretsExpand expands FLEET_SECRET_ variables (for client-side validation only)
	secretsExpand
)

func ExpandEnv(s string) (string, error) {
	out, err := expandEnv(s, secretsReject)
	return out, err
}

// isXMLDocument reports whether s (after trimming an optional UTF-8 BOM and
// leading whitespace) begins with an XML declaration, comment/DOCTYPE, or
// element start tag — avoiding false positives on non-XML documents starting
// with '<', such as PowerShell '<#' block comments.
func isXMLDocument(s string) bool {
	trimmed := strings.TrimSpace(strings.TrimPrefix(s, "\xEF\xBB\xBF"))
	if len(trimmed) < 2 || trimmed[0] != '<' {
		return false
	}
	r, _ := utf8.DecodeRuneInString(trimmed[1:])
	if r == utf8.RuneError {
		return false
	}
	return r == '?' || r == '!' || r == '_' || r == ':' || unicode.IsLetter(r)
}

// expandEnv expands environment variables for a gitops file.
// $ can be escaped with a backslash, e.g. \$VAR
// \$ can be escaped with another backslash, etc., e.g. \\\$VAR
// $FLEET_VAR_XXX will not be expanded. These variables are expanded on the server.
// The secretMode parameter controls how $FLEET_SECRET_XXX variables are handled.
func expandEnv(s string, secretMode secretHandling) (string, error) {
	// Generate a random escaping prefix that doesn't exist in s.
	var preventEscapingPrefix string
	for {
		preventEscapingPrefix = "PREVENT_ESCAPING_" + generateRandomString(8)
		if !strings.Contains(s, preventEscapingPrefix) {
			break
		}
	}

	s = escapeString(s, preventEscapingPrefix)
	exclusionZones := getExclusionZones(s)
	// Zones where a $FLEET_SECRET_ reference is allowed and must be preserved (not
	// rejected, not expanded) so the server can validate and expand it — currently
	// the host name template (controls.name_template).
	fleetSecretAllowedZones := getFleetSecretAllowedZones(s)
	trimmed := strings.TrimSpace(s)
	documentIsXML := isXMLDocument(s) // We need to be more aggressive here, to also escape XML in Windows profiles which does not begin with <?xml
	documentIsJSON := strings.HasPrefix(trimmed, "{")

	escapeValue := func(value string, env string) (string, error) {
		switch {
		case documentIsJSON:
			// Escape JSON special characters so the value is safe to embed inside
			// a JSON string literal (Apple DDM declarations, Android profiles).
			return jsonEscapeString(value), nil
		case documentIsXML:
			var b strings.Builder
			if xmlErr := xml.EscapeText(&b, []byte(value)); xmlErr != nil {
				return "", fmt.Errorf("failed to XML escape fleet secret %s", env)
			}
			return b.String(), nil
		default:
			return value, nil
		}
	}

	var err *multierror.Error
	s = fleet.MaybeExpand(s, func(env string, startPos, endPos int) (string, bool) {
		switch {
		case strings.HasPrefix(env, preventEscapingPrefix):
			return "$" + strings.TrimPrefix(env, preventEscapingPrefix), true
		case strings.HasPrefix(strings.ToUpper(env), fleet.ServerVarPrefix):
			// Don't expand fleet vars -- they will be expanded on the server
			return "", false
		case fleet.IsBarePrefix(s, env, fleet.ServerSecretPrefix, endPos):
			return "", false
		case strings.HasPrefix(env, fleet.ServerSecretPrefix):
			switch secretMode {
			case secretsExpand:
				// Expand secrets for client-side validation
				v, ok := lookupEnv(env)
				if ok {
					escaped, escErr := escapeValue(v, env)
					if escErr != nil {
						err = multierror.Append(err, escErr)
						return "", false
					}
					return escaped, true
				}
				// If secret not found, leave as-is for server to handle
				return "", false
			case secretsReject:
				for _, z := range fleetSecretAllowedZones {
					if startPos >= z[0] && endPos <= z[1] {
						// Allowed here (e.g. controls.name_template): leave the
						// placeholder for the server to validate and expand.
						return "", false
					}
				}
				err = multierror.Append(err, fmt.Errorf("environment variables with %q prefix are only allowed in profiles and scripts: %q",
					fleet.ServerSecretPrefix, env))
				return "", false
			default:
				// Leave as-is for server to handle
				return "", false
			}
		}

		// Don't expand fleet vars if they are inside an 'exclusion' zone,
		// i.e. 'description' or 'resolution'....
		for _, z := range exclusionZones {
			if startPos >= z[0] && endPos <= z[1] {
				return "", false
			}
		}

		v, ok := lookupEnv(env)
		if !ok {
			// If the source used ${var} braced syntax, the hint should reflect that.
			ref := "$" + env
			if startPos+1 < len(s) && s[startPos+1] == '{' {
				ref = "${" + env + "}"
			}
			err = multierror.Append(err, fmt.Errorf("environment variable %q not set; if you intended the literal string %s then please escape it as \\%s.",
				env, ref, ref))
			return "", false
		}
		escaped, escErr := escapeValue(v, env)
		if escErr != nil {
			err = multierror.Append(err, escErr)
			return "", false
		}
		return escaped, true
	})
	if err != nil {
		return "", err
	}
	return s, nil
}

func ExpandEnvBytes(b []byte) ([]byte, error) {
	s, err := ExpandEnv(string(b))
	if err != nil {
		return nil, err
	}
	return []byte(s), nil
}

func ExpandEnvBytesIgnoreSecrets(b []byte) ([]byte, error) {
	s, err := expandEnv(string(b), secretsIgnore)
	if err != nil {
		return nil, err
	}
	return []byte(s), nil
}

// ExpandEnvBytesIncludingSecrets expands environment variables including FLEET_SECRET_ variables.
// This should only be used for client-side validation where the actual secrets are needed temporarily.
// The expanded secrets are never sent to the server.
// Missing FLEET_SECRET_ variables do not fail the method; they are just not expanded.
func ExpandEnvBytesIncludingSecrets(b []byte) ([]byte, error) {
	s, err := expandEnv(string(b), secretsExpand)
	if err != nil {
		return nil, err
	}
	return []byte(s), nil
}

// LookupEnvSecrets only looks up FLEET_SECRET_XXX environment variables.
// This is used for finding secrets in profiles and scripts. The original string is not modified.
// A map of secret names to raw (unescaped) values is updated.
// XML escaping is intentionally NOT done here — it is handled server-side during
// secret expansion (see expandEmbeddedSecrets in secret_variables.go).
func LookupEnvSecrets(s string, secretsMap map[string]string) error {
	if secretsMap == nil {
		return errors.New("secretsMap cannot be nil")
	}

	var err *multierror.Error
	_ = fleet.MaybeExpand(s, func(env string, startPos, endPos int) (string, bool) {
		if strings.HasPrefix(env, fleet.ServerSecretPrefix) && !fleet.IsBarePrefix(s, env, fleet.ServerSecretPrefix, endPos) {
			// lookup the secret and save it, but don't replace
			v, ok := lookupEnv(env)
			if !ok {
				err = multierror.Append(err, fmt.Errorf("environment variable %q not set", env))
				return "", false
			}

			secretsMap[env] = v
		}
		return "", false
	})
	if err != nil {
		return err
	}
	return nil
}

// jsonEscapeString returns the JSON-escaped interior of a string value
// (without surrounding quotes), suitable for embedding inside a JSON string.
func jsonEscapeString(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		// json.Marshal on a string should never fail, but return the
		// original string as a fallback.
		return s
	}
	return string(b[1 : len(b)-1])
}

var escapePattern = regexp.MustCompile(`(\\+\$)`)

func escapeString(s string, preventEscapingPrefix string) string {
	return escapePattern.ReplaceAllStringFunc(s, func(match string) string {
		if len(match)%2 != 0 {
			return match
		}
		return strings.Repeat("\\", (len(match)/2)-1) + "$" + preventEscapingPrefix
	})
}

// getExclusionZones returns which positions inside 's' should be
// excluded from variable interpolation.
func getExclusionZones(s string) [][2]int {
	// We need a different pattern per section because
	// the delimiting end pattern ((?:^\s+\w+:|\z)) includes the next
	// section token, meaning the matching logic won't work in case
	// we have a 'resolution:' followed by a 'description:' or
	// vice versa, and we try using something like (?:resolution:|description:)
	toExclude := []string{
		"resolution",
		"description",
	}
	patterns := make([]*regexp.Regexp, 0, len(toExclude))
	for _, e := range toExclude {
		pattern := fmt.Sprintf(`(?m)^\s*(?:%s:)(.|[\r\n])*?(?:^\s+\w+:|\z)`, e)
		patterns = append(patterns, regexp.MustCompile(pattern))
	}

	var zones [][2]int
	for _, pattern := range patterns {
		result := pattern.FindAllStringIndex(s, -1)
		for _, r := range result {
			zones = append(zones, [2]int{r[0], r[1]})
		}
	}
	return zones
}

// fleetSecretAllowedKeyPattern matches the single-line YAML value(s) where a
// $FLEET_SECRET_ reference may appear in the main spec (outside profiles/scripts)
// and must be preserved for the server rather than rejected. Currently only the
// host name template (controls.name_template) qualifies.
var fleetSecretAllowedKeyPattern = regexp.MustCompile(`(?m)^\s*name_template:.*$`)

// getFleetSecretAllowedZones returns the byte ranges of values where a
// $FLEET_SECRET_ reference is allowed and left as-is (the server validates and
// expands it). The zones are matched against the same (escaped) string
// expandEnv operates on, so callers can compare token positions directly.
func getFleetSecretAllowedZones(s string) [][2]int {
	var zones [][2]int
	for _, r := range fleetSecretAllowedKeyPattern.FindAllStringIndex(s, -1) {
		zones = append(zones, [2]int{r[0], r[1]})
	}
	return zones
}

// hostsKeyPresent checks if the "hosts" key is present in raw spec bytes.
// The input may be YAML or JSON; YAML is converted to JSON before inspection.
// Used to distinguish between an omitted hosts key (nil, no-op) and an
// explicit hosts key with null value (should clear hosts).
func hostsKeyPresent(rawBytes []byte) bool {
	jsonBytes, err := yaml.YAMLToJSON(rawBytes)
	if err != nil {
		return false
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(jsonBytes, &raw); err != nil {
		return false
	}
	_, ok := raw["hosts"]
	return ok
}
