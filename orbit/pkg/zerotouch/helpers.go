package zerotouch

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/fleetdm/fleet/v4/orbit/pkg/constant"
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
	SetupAccountName:     {},
}

// ViewAccountName is the hidden low-privilege account that runs the sign-in screen's web view.
const ViewAccountName = constant.WindowsSignInViewAccountName

// SetupAccountName and SetupAccountDescription identify the local account that the zero-touch unattend.xml creates, because
// Windows setup skips its account page only when the answer file creates one. fleetd retires it: it changes its password
// during Windows setup and deletes it once Windows setup ends. An account with the name and another description is IT's own,
// and fleetd leaves it alone. Windows' own tools allow at most 48 characters in a description.
const (
	SetupAccountName        = "_fleetsetup"
	SetupAccountDescription = "Temporary account for Fleet zero-touch setup"
)

// minWebViewVersion is the first WebView2 runtime with every interface the sign-in view needs (ICoreWebView2_18).
const minWebViewVersion = "114.0.1823.32"

// webViewVersionUsable reports whether a WebView2 runtime version, as its EdgeUpdate registration records it, is new enough
// for the sign-in view.
func webViewVersionUsable(version string) bool {
	have, ok := parseWebViewVersion(version)
	if !ok {
		return false
	}
	want, _ := parseWebViewVersion(minWebViewVersion)
	return slices.Compare(have[:], want[:]) >= 0
}

// newestWebViewVersion is the newest of the versions that parse, or "".
func newestWebViewVersion(versions []string) string {
	var newest string
	var newestParsed [4]int
	for _, version := range versions {
		if v, ok := parseWebViewVersion(version); ok && (newest == "" || slices.Compare(v[:], newestParsed[:]) > 0) {
			newest, newestParsed = version, v
		}
	}
	return newest
}

func parseWebViewVersion(version string) ([4]int, bool) {
	var v [4]int
	parts := strings.Split(version, ".")
	if len(parts) != len(v) {
		return v, false
	}
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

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

// setupOrFleetAccount reports whether a signed-in account is Windows setup's or one of fleetd's, none of which the device's user
// can sign in with.
func setupOrFleetAccount(signedIn string) bool {
	return sameAccount(signedIn, "defaultuser0") || sameAccount(signedIn, SetupAccountName) || sameAccount(signedIn, ViewAccountName)
}

// keptProfile reports whether a user profile's SID belongs to an account someone can sign in with, other than Windows' own and
// zero-touch's. machineSID is the device's own SID; localAccount returns a local account's name ("" if it's gone) and whether
// it's enabled.
func keptProfile(sid, machineSID string, localAccount func(sid string) (name string, enabled bool, err error)) (bool, error) {
	// Windows sets a profile it can't load aside as .bak; the account's own key is there too.
	if strings.HasSuffix(strings.ToLower(sid), ".bak") {
		return false, nil
	}
	switch {
	case strings.HasPrefix(sid, "S-1-12-1-"):
		// An Entra ID account.
		return true, nil
	case !strings.HasPrefix(sid, "S-1-5-21-"):
		// Windows' service profiles.
		return false, nil
	case !strings.HasPrefix(sid, machineSID+"-"):
		// A domain account, which can sign in with cached credentials.
		return true, nil
	}
	// The built-in accounts' relative IDs are below 1000.
	rid, err := strconv.ParseUint(strings.TrimPrefix(sid, machineSID+"-"), 10, 32)
	if err != nil || rid < 1000 {
		return false, nil //nolint:nilerr // not a profile someone signs in with
	}
	name, enabled, err := localAccount(sid)
	if err != nil || name == "" || !enabled {
		return false, err
	}
	// _fleetadmin counts: IT can sign in with it.
	return !oobeAccount(name) && !sameAccount(name, SetupAccountName) &&
		!sameAccount(name, ViewAccountName), nil
}

// signInAccount reports whether someone could sign in with a local account, other than Windows' own and zero-touch's. rid is the
// account's relative ID: the built-in accounts' are below 1000, and of those only Administrator is one to sign in with.
func signInAccount(name string, rid uint32, enabled bool) bool {
	const administratorRID = 500
	if !enabled || (rid < 1000 && rid != administratorRID) {
		return false
	}
	// _fleetadmin counts: IT can sign in with it.
	return !oobeAccount(name) && !sameAccount(name, SetupAccountName) && !sameAccount(name, ViewAccountName)
}

// oobeAccount reports whether name is one of the accounts Windows setup runs as: defaultuser0, or defaultuser100000 and up.
func oobeAccount(name string) bool {
	digits, ok := strings.CutPrefix(strings.ToLower(name), "defaultuser")
	if !ok || digits == "0" {
		return ok
	}
	n, err := strconv.ParseUint(digits, 10, 64)
	return err == nil && digits[0] != '0' && n >= 100000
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

// SetupHasSteps reports whether the setup experience status lists any software.
func SetupHasSteps(status *fleet.SetupExperienceStatusPayload) bool {
	return status != nil && len(status.Software) > 0
}

// SetupResult reads the setup experience status: running while any software install or device profile isn't done yet,
// failed if a software install failed and the fleet requires every one to succeed (Fleet then cancels the rest), finished
// otherwise. A device profile is done once it's verified or failed, as on Autopilot's ESP: on Windows only a certificate profile is
// ever verifying, and that means the device took it but may not have its certificate yet. A failed profile doesn't block setup.
// Setup still running after fleet.WindowsZeroTouchSetupTimeLimit fails if the fleet requires all software, as on Autopilot's ESP, and
// finishes otherwise: the end user gets in, and the steps still running go on in the background.
func SetupResult(status *fleet.SetupExperienceStatusPayload, setupRunFor time.Duration) setupResult {
	if status == nil {
		return setupFinished
	}
	result := setupStepsResult(status)
	if result == setupRunning && setupRunFor >= fleet.WindowsZeroTouchSetupTimeLimit {
		if status.RequireAllSoftware {
			return setupFailed
		}
		return setupFinished
	}
	return result
}

func setupStepsResult(status *fleet.SetupExperienceStatusPayload) setupResult {
	if status == nil {
		return setupFinished
	}
	failed := false
	for _, s := range status.Software {
		if s.Status == fleet.SetupExperienceStatusPending || s.Status == fleet.SetupExperienceStatusRunning {
			return setupRunning
		}
	}
	for _, p := range status.ConfigurationProfiles {
		if p != nil && p.Status != fleet.MDMDeliveryVerified && p.Status != fleet.MDMDeliveryFailed {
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

// setupInProgress reports whether Windows setup is in progress, from its signals: the image state, the registry's setup
// flags and whether the account OOBE runs as is enabled.
//
// No single signal covers all of setup. Specialize sets SystemSetupInProgress. During OOBE, Windows 11 has both setup flags
// at 0 and can already report IMAGE_STATE_COMPLETE, but OOBE runs as its own account, defaultuser0, which Windows disables
// when OOBE finishes.
// The registry goes first: a yes from it needs no account lookup, and the lookup fails early in specialize. A failed
// lookup isn't a no: Decide saves its answer for good, so it waits for one it can trust.
func setupInProgress(imageState string, setupFlagSet, oobeAccountEnabled func() (bool, error)) (bool, error) {
	if ImageStateInSetup(imageState) {
		return true, nil
	}
	flagSet, flagsErr := setupFlagSet()
	if flagSet {
		return true, nil
	}
	if enabled, err := oobeAccountEnabled(); err != nil || enabled {
		return enabled, err
	}
	return false, flagsErr
}

// brokerRuns reports whether fleetd still wants a broker on the sign-in screen: from the moment its gate is up to the
// password step, until someone presses Ctrl+Shift+X.
func brokerRuns(dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, BreakOutFile)); err == nil {
		return false
	}
	switch readSignInPhase(dir) {
	case PhasePreparing, PhaseSignIn, PhaseSetup, PhaseSetupFailed, PhaseReady:
		return true
	}
	return false
}

// brokerShowsView reports whether fleetd still wants the view on the sign-in screen.
func brokerShowsView(dir string) bool {
	if _, err := os.Stat(filepath.Join(dir, BreakOutFile)); err == nil {
		return false
	}
	switch readSignInPhase(dir) {
	case PhaseSignIn, PhaseSetup, PhaseSetupFailed:
		var c ViewConfig
		if b, err := os.ReadFile(filepath.Join(dir, ViewDir, ViewConfigFile)); err == nil && json.Unmarshal(b, &c) == nil {
			return !c.Close
		}
		return true
	}
	return false
}

func readSignInPhase(dir string) Phase {
	var st SignInState
	if b, err := os.ReadFile(filepath.Join(dir, SignInStateFile)); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	return st.Phase
}

// dialogWindowClass is the window class of Windows' dialog boxes: file, print and color dialogs, message boxes. The view
// never needs one, and a file dialog is a file browser on the sign-in desktop.
const dialogWindowClass = "#32770"

// forbiddenViewWindow reports whether a window of the view account may not stay on the sign-in desktop: a dialog, or any
// window of a program outside the view's job (an app started through the shell rather than by the view).
func forbiddenViewWindow(class string, inViewJob bool) bool {
	return !inViewJob || class == dialogWindowClass
}

// allowedViewProcess reports whether a process that joined the view's job is WebView2's: msedgewebview2.exe from the
// per-machine runtime under one of webViewRoots. image is the process's full path; an unknown path is not allowed.
func allowedViewProcess(image string, webViewRoots []string) bool {
	lower := strings.ToLower(image)
	if !strings.HasSuffix(lower, `\msedgewebview2.exe`) || strings.Contains(lower, `\..\`) {
		return false
	}
	for _, root := range webViewRoots {
		if root != "" && strings.HasPrefix(lower, strings.ToLower(strings.TrimRight(root, `\`))+`\`) {
			return true
		}
	}
	return false
}
