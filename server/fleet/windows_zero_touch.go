package fleet

import (
	"crypto/subtle"
	"errors"
	"net/http"
	"time"
)

// WindowsZeroTouchStatus is where a host is in Windows zero-touch setup.
type WindowsZeroTouchStatus string

const (
	// WindowsZeroTouchAwaitingSignIn means Fleet holds everything for the host until its end user signs in with the IdP at the
	// Windows sign-in screen.
	WindowsZeroTouchAwaitingSignIn WindowsZeroTouchStatus = "awaiting_sign_in"
	// WindowsZeroTouchSettingUp means the end user signed in with the IdP, and setup runs at the sign-in screen.
	WindowsZeroTouchSettingUp WindowsZeroTouchStatus = "setting_up"
	// WindowsZeroTouchCompleted means setup finished and the end user signed in to Windows.
	WindowsZeroTouchCompleted WindowsZeroTouchStatus = "completed"
	// WindowsZeroTouchCanceled is only sent to fleetd, never stored: nobody can sign in for now, because Windows MDM is off or the
	// license isn't Premium. fleetd keeps the sign-in screen waiting. Fleet keeps holding the host, so the sign-in comes back when both
	// return.
	WindowsZeroTouchCanceled WindowsZeroTouchStatus = "canceled"
	// WindowsZeroTouchFailed means setup didn't finish after the sign-in: a required software install failed, or setup ran past
	// WindowsZeroTouchSetupTimeLimit while the fleet requires all software. The end user can't sign in, and Fleet canceled the steps
	// that were still pending.
	WindowsZeroTouchFailed WindowsZeroTouchStatus = "failed"
)

// Why Fleet doesn't hold a Windows host that asks for zero-touch setup. The enrollment logs it, because the device then waits at the
// sign-in screen and the way to recover it depends on the reason.
const (
	WindowsZeroTouchRefusedAutopilot      = "autopilot registered the host"
	WindowsZeroTouchRefusedOtherPlatform  = "the host is stored as another platform"
	WindowsZeroTouchRefusedEnrolledBefore = "osquery enrolled the host before"
	WindowsZeroTouchRefusedWorkStarted    = "work for the host already started"
	WindowsZeroTouchRefusedUUID           = "the host's uuid is empty or another host has it"
	WindowsZeroTouchRefusedNotWindows     = "not a windows host"
	WindowsZeroTouchRefusedNoUUID         = "no hardware uuid"
	WindowsZeroTouchRefusedMDMOff         = "windows mdm is off"
	WindowsZeroTouchRefusedNotPremium     = "fleet premium is required"
)

// WindowsZeroTouchTransitionFrom returns the statuses a host can move to status from, or nil if none can.
func WindowsZeroTouchTransitionFrom(status WindowsZeroTouchStatus) []WindowsZeroTouchStatus {
	switch status {
	case WindowsZeroTouchSettingUp:
		return []WindowsZeroTouchStatus{WindowsZeroTouchAwaitingSignIn}
	case WindowsZeroTouchCompleted, WindowsZeroTouchFailed:
		return []WindowsZeroTouchStatus{WindowsZeroTouchSettingUp}
	}
	return nil
}

// WindowsZeroTouchHost is a host that fleetd enrolled during Windows setup and asked Fleet to hold until the IdP sign-in.
type WindowsZeroTouchHost struct {
	HostID uint                   `db:"host_id"`
	Status WindowsZeroTouchStatus `db:"status"`
	// SignInToken is set while the host is held. Only the host's fleetd gets it, in the sign-in URL.
	SignInToken *string `db:"sign_in_token"`
	// HoldEndedAt is when the hold ended, by the IdP sign-in.
	HoldEndedAt *time.Time `db:"hold_ended_at"`
	CreatedAt   time.Time  `db:"created_at"`
	UpdatedAt   time.Time  `db:"updated_at"`
}

// Held reports whether Fleet holds profiles, scripts and software for the host until its end user signs in.
func (h *WindowsZeroTouchHost) Held() bool {
	return h != nil && h.Status == WindowsZeroTouchAwaitingSignIn
}

// SignInTokenMatches reports whether token is the held host's sign-in token.
func (h *WindowsZeroTouchHost) SignInTokenMatches(token string) bool {
	if h == nil || !h.Held() || h.SignInToken == nil || *h.SignInToken == "" || token == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(*h.SignInToken), []byte(token)) == 1
}

// WindowsZeroTouchSetupTimeLimit is how long zero-touch setup can run after the sign-in, as on Autopilot's ESP. fleetd then fails
// setup if the fleet requires all software, and otherwise lets the end user in while the steps still running go on.
const WindowsZeroTouchSetupTimeLimit = 3 * time.Hour

// WindowsZeroTouchSetupWindow is how long after the sign-in, or after the device's Windows MDM enrollment if that's later, a zero-touch
// host's setup experience can start. fleetd starts it once, right after both. The limit is for a host that stays in setting up because
// fleetd never reported how setup ended, as after Ctrl+Shift+X: a fleetd reinstall on it months later must not run setup again. The
// profiles that setup waits for have no such limit, because only a setup that's running asks for them.
const WindowsZeroTouchSetupWindow = 24 * time.Hour

// WindowsZeroTouchNoIdPMessage is shown on the sign-in screen of a held host when no IdP is connected for end user authentication.
const WindowsZeroTouchNoIdPMessage = "Your IT team needs to connect an identity provider (IdP) in Fleet before you can sign in. Once they do, " +
	"select Sign in again."

// SSOSignInStartError is returned when an end user's IdP sign-in can't start for a reason the sign-in page has its own text for.
// The response carries Reason as sign_in_error, the value fleetd gets in its config, beside the usual message. Returned only once
// the request's host checks passed, so it says nothing about other hosts.
type SSOSignInStartError struct {
	Reason  WindowsZeroTouchSignInError
	Message string
	// Status defaults to 400.
	Status      int
	InternalErr error
}

func (e *SSOSignInStartError) Error() string { return e.Message }

func (e *SSOSignInStartError) StatusCode() int {
	if e.Status != 0 {
		return e.Status
	}
	return http.StatusBadRequest
}

// Internal keeps the cause, which can describe the IdP's metadata, out of the response. A BadRequestError's Error is its public
// message, so its own cause is added.
func (e *SSOSignInStartError) Internal() string {
	if e.InternalErr == nil {
		return ""
	}
	if bre, ok := errors.AsType[*BadRequestError](e.InternalErr); ok && bre.Internal() != "" {
		return e.InternalErr.Error() + ": " + bre.Internal()
	}
	return e.InternalErr.Error()
}

// Unwrap returns a slice, like BadRequestError, so this stays the root cause the error encoder matches on.
func (e *SSOSignInStartError) Unwrap() []error { return []error{e.InternalErr} }

func (e *SSOSignInStartError) IsClientError() bool { return true }

// OrbitWindowsZeroTouch is what fleetd gets in its config for a zero-touch host.
type OrbitWindowsZeroTouch struct {
	Status WindowsZeroTouchStatus `json:"status"`
	// SignInURL is Fleet's end user authentication page for this host. It carries the host's sign-in token, so it's a secret. Set
	// while the host awaits its sign-in.
	SignInURL string `json:"sign_in_url,omitempty"`
	// AllowedOrigins are the only origins the sign-in screen's web view may load: Fleet and the IdP.
	AllowedOrigins []string `json:"allowed_origins,omitempty"`
	// EndUser is the IdP account that signed in, which fleetd creates the local Windows account from. Set once released.
	EndUser *OrbitWindowsZeroTouchEndUser `json:"end_user,omitempty"`
	// SignInError is why the end user can't sign in yet, so the sign-in screen can say so before they try. Set while the host awaits
	// its sign-in; empty when Fleet sees nothing wrong.
	SignInError WindowsZeroTouchSignInError `json:"sign_in_error,omitempty"`
}

// WindowsZeroTouchSignInError is a reason, not a message: the sign-in screen has its own text for each one.
type WindowsZeroTouchSignInError string

const (
	// WindowsZeroTouchIdPNotConfigured means no IdP is connected for end user authentication.
	WindowsZeroTouchIdPNotConfigured WindowsZeroTouchSignInError = "idp_not_configured"
	// WindowsZeroTouchIdPUnavailable means Fleet can't get the IdP's sign-in address from its metadata: the download failed, the
	// metadata doesn't parse, or it lists no HTTP-Redirect endpoint, the only kind the sign-in uses.
	WindowsZeroTouchIdPUnavailable WindowsZeroTouchSignInError = "idp_unavailable"
)

// WindowsZeroTouchSignInErrorParam is the sign-in page's query parameter that carries a WindowsZeroTouchSignInError.
const WindowsZeroTouchSignInErrorParam = "sign_in_error"

type OrbitWindowsZeroTouchEndUser struct {
	IdPUsername string `json:"idp_username"`
	FullName    string `json:"full_name,omitempty"`
}
