package fleet

import (
	"crypto/subtle"
	"net/http"
	"time"
)

// WindowsZeroTouchStatus is where a host is in Windows zero-touch setup.
type WindowsZeroTouchStatus string

const (
	// WindowsZeroTouchAwaitingSignIn means Fleet holds everything for the host until its end user signs in with the IdP at the
	// Windows sign-in screen.
	WindowsZeroTouchAwaitingSignIn WindowsZeroTouchStatus = "awaiting_sign_in"
	// WindowsZeroTouchReleased means the end user signed in with the IdP, and setup runs at the sign-in screen.
	WindowsZeroTouchReleased WindowsZeroTouchStatus = "released"
	// WindowsZeroTouchCompleted means setup finished and the end user signed in to Windows.
	WindowsZeroTouchCompleted WindowsZeroTouchStatus = "completed"
	// WindowsZeroTouchCanceled means Fleet ended setup early because zero-touch can't work anymore, for example because Windows MDM
	// was turned off. fleetd brings back the normal sign-in screen.
	WindowsZeroTouchCanceled WindowsZeroTouchStatus = "canceled"
)

// WindowsZeroTouchTransitionFrom returns the statuses a host can move to status from, or nil if none can. Only a held host can be
// canceled: once released, nothing is held, so there's nothing to end.
func WindowsZeroTouchTransitionFrom(status WindowsZeroTouchStatus) []WindowsZeroTouchStatus {
	switch status {
	case WindowsZeroTouchReleased, WindowsZeroTouchCanceled:
		return []WindowsZeroTouchStatus{WindowsZeroTouchAwaitingSignIn}
	case WindowsZeroTouchCompleted:
		return []WindowsZeroTouchStatus{WindowsZeroTouchReleased}
	}
	return nil
}

// WindowsZeroTouchHost is a host that fleetd enrolled during Windows setup and asked Fleet to hold until the IdP sign-in.
type WindowsZeroTouchHost struct {
	HostID uint                   `db:"host_id"`
	Status WindowsZeroTouchStatus `db:"status"`
	// SignInToken is set while the host is held. Only the host's fleetd gets it, in the sign-in URL.
	SignInToken *string `db:"sign_in_token"`
	// ReleasedAt is when the hold ended, by the IdP sign-in or because zero-touch couldn't work anymore.
	ReleasedAt *time.Time `db:"released_at"`
	CreatedAt  time.Time  `db:"created_at"`
	UpdatedAt  time.Time  `db:"updated_at"`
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

// HostMDMWindowsZeroTouch is a zero-touch host's setup status in the host API.
type HostMDMWindowsZeroTouch struct {
	Status WindowsZeroTouchStatus `json:"status"`
}

// WindowsZeroTouchSetupProfilesTimeLimit is how long after the release a device profile can keep zero-touch setup waiting.
const WindowsZeroTouchSetupProfilesTimeLimit = 15 * time.Minute

// WindowsZeroTouchNoIdPMessage is shown on the sign-in screen of a held host when no IdP is connected for end user authentication.
const WindowsZeroTouchNoIdPMessage = "Your IT team needs to connect an identity provider (IdP) in Fleet before you can sign in. Once they do, " +
	"select Sign in again."

// WindowsZeroTouchNoIdPError is returned when a held host's end user starts the sign-in and no IdP is connected. Its own status
// lets the sign-in page tell it from other failures. It's returned only after the host's sign-in token checked out, so it doesn't
// reveal anything about other hosts.
type WindowsZeroTouchNoIdPError struct{}

func (e *WindowsZeroTouchNoIdPError) Error() string { return WindowsZeroTouchNoIdPMessage }

func (e *WindowsZeroTouchNoIdPError) StatusCode() int { return http.StatusConflict }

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
}

type OrbitWindowsZeroTouchEndUser struct {
	IdPUsername string `json:"idp_username"`
	FullName    string `json:"full_name,omitempty"`
}
