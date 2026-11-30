package zerotouch

import (
	"net/url"
	"strings"
	"unicode"

	"github.com/fleetdm/fleet/v4/server/fleet"
)

// maxUsernameLength is Windows' limit for a local account name (the SAM account name).
const maxUsernameLength = 20

// reservedUsernames are names fleetd never gives the end user, even if no such account exists yet: built-in accounts
// and the accounts Fleet itself creates.
var reservedUsernames = map[string]struct{}{
	"administrator":      {},
	"guest":              {},
	"defaultaccount":     {},
	"defaultuser0":       {},
	"wdagutilityaccount": {},
	"system":             {},
	"_fleetadmin":        {},
	ViewAccountName:      {},
}

// ViewAccountName is the hidden low-privilege account that runs the sign-in screen's web view.
const ViewAccountName = "_fleetsignin"

// UsernameFromIdPUsername derives a local account name from the IdP username (often an email address): the part before
// the @, lowercased, with only letters, digits, dots, dashes and underscores, at most 20 characters.
func UsernameFromIdPUsername(idpUsername string) string {
	local, _, _ := strings.Cut(strings.TrimSpace(idpUsername), "@")
	var b strings.Builder
	for _, r := range strings.ToLower(local) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	// Windows doesn't allow a name that ends with a dot or is only dots.
	name := strings.TrimRight(truncate(b.String(), maxUsernameLength), ".")
	if strings.Trim(name, ".") == "" {
		return "user"
	}
	return name
}

// FullNameFromIdPUsername is the fallback full name when the IdP doesn't send one: jane.doe@acme.com is Jane Doe.
func FullNameFromIdPUsername(idpUsername string) string {
	local, _, _ := strings.Cut(strings.TrimSpace(idpUsername), "@")
	parts := strings.FieldsFunc(local, func(r rune) bool { return r == '.' || r == '_' || r == '-' || r == '+' })
	for i, p := range parts {
		runes := []rune(p)
		runes[0] = unicode.ToUpper(runes[0])
		parts[i] = string(runes)
	}
	return strings.Join(parts, " ")
}

// canonicalOrigin returns u's origin as WebView2 reports page URLs: lowercase, and without the scheme's default port, so
// https://fleet.example.com:443 allows https://fleet.example.com/... An unparsable value is returned as it is.
func canonicalOrigin(u string) string {
	parsed, err := url.Parse(strings.TrimSpace(u))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return u
	}
	scheme, host, port := strings.ToLower(parsed.Scheme), strings.ToLower(parsed.Hostname()), parsed.Port()
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port != "" && !(scheme == "https" && port == "443") && !(scheme == "http" && port == "80") {
		host += ":" + port
	}
	return scheme + "://" + host
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

// sameAccount compares a signed-in user name, which may be DOMAIN\name, with a local account name.
func sameAccount(signedIn, username string) bool {
	if i := strings.LastIndex(signedIn, `\`); i >= 0 {
		signedIn = signedIn[i+1:]
	}
	return strings.EqualFold(signedIn, username)
}

type setupResult int

const (
	setupRunning setupResult = iota
	setupFinished
	setupFailed
)

// SetupHasSteps reports whether the setup experience status lists any software or script.
func SetupHasSteps(status *fleet.SetupExperienceStatusPayload) bool {
	return status != nil && (len(status.Software) > 0 || len(status.Scripts) > 0 || status.Script != nil)
}

// SetupResult reads the setup experience status: running while any step is pending or running, failed if a software
// install failed and the fleet requires every one to succeed (Fleet then cancels the rest), finished otherwise. A failed
// script doesn't block setup, as on macOS.
func SetupResult(status *fleet.SetupExperienceStatusPayload) setupResult {
	if status == nil {
		return setupFinished
	}
	scripts := status.Scripts
	if status.Script != nil {
		scripts = append([]*fleet.SetupExperienceStatusResult{status.Script}, scripts...)
	}
	failed := false
	for _, s := range append(append([]*fleet.SetupExperienceStatusResult{}, status.Software...), scripts...) {
		if s.Status == fleet.SetupExperienceStatusPending || s.Status == fleet.SetupExperienceStatusRunning {
			return setupRunning
		}
	}
	for _, s := range status.Software {
		if s.Status == fleet.SetupExperienceStatusFailure || s.Status == fleet.SetupExperienceStatusCancelled {
			failed = true
		}
	}
	if failed && status.RequireAllSoftware {
		return setupFailed
	}
	return setupFinished
}

// ImageStateInSetup reports whether Windows' image state (HKLM\SOFTWARE\Microsoft\Windows\CurrentVersion\Setup\State
// ImageState) means the end user's Windows setup hasn't finished: generalized and waiting for specialize, or specialized
// and in OOBE. Windows 11 can report IMAGE_STATE_COMPLETE during OOBE already, so this only adds to the other signals.
// Audit mode doesn't count: that's IT building an image on a reference machine.
func ImageStateInSetup(state string) bool {
	return state == "IMAGE_STATE_GENERALIZE_RESEAL_TO_OOBE" || state == "IMAGE_STATE_SPECIALIZE_RESEAL_TO_OOBE"
}
