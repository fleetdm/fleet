package fleet

import (
	"crypto/subtle"
	"time"
)

// WindowsZeroTouchStatus is where a host is in Windows zero-touch setup: held at the Windows sign-in screen until the
// end user signs in with the IdP there, then released, or canceled by an admin.
type WindowsZeroTouchStatus string

const (
	WindowsZeroTouchAwaitingSignIn WindowsZeroTouchStatus = "awaiting_sign_in"
	// WindowsZeroTouchReleased: the end user signed in, and the setup experience runs at the sign-in screen.
	WindowsZeroTouchReleased WindowsZeroTouchStatus = "released"
	// WindowsZeroTouchCompleted: fleetd finished setup and the end user signed in to Windows.
	WindowsZeroTouchCompleted WindowsZeroTouchStatus = "completed"
	// WindowsZeroTouchCanceled: an admin let the host go before setup finished. The sign-in screen is normal Windows again.
	WindowsZeroTouchCanceled WindowsZeroTouchStatus = "canceled"
)

// windowsZeroTouchTransitions lists, for each status a host can move to, the statuses it can move from.
var windowsZeroTouchTransitions = map[WindowsZeroTouchStatus][]WindowsZeroTouchStatus{
	WindowsZeroTouchReleased:  {WindowsZeroTouchAwaitingSignIn},
	WindowsZeroTouchCompleted: {WindowsZeroTouchReleased},
	WindowsZeroTouchCanceled:  {WindowsZeroTouchAwaitingSignIn, WindowsZeroTouchReleased},
}

// WindowsZeroTouchTransitionFrom returns the statuses a host can move to status from, or nil if no host can.
func WindowsZeroTouchTransitionFrom(status WindowsZeroTouchStatus) []WindowsZeroTouchStatus {
	return windowsZeroTouchTransitions[status]
}

// WindowsZeroTouchHost is a host that fleetd enrolled during Windows setup into a fleet with zero-touch on.
type WindowsZeroTouchHost struct {
	HostID uint                   `db:"host_id" json:"-"`
	Status WindowsZeroTouchStatus `db:"status" json:"status"`
	// SignInToken is set while the host is held. Only the host's fleetd gets it, in the sign-in URL.
	SignInToken *string    `db:"sign_in_token" json:"-"`
	ReleasedAt  *time.Time `db:"released_at" json:"released_at"`
	CreatedAt   time.Time  `db:"created_at" json:"created_at"`
	UpdatedAt   time.Time  `db:"updated_at" json:"-"`
}

// SignInTokenMatches reports whether token is the held host's sign-in token.
func (h *WindowsZeroTouchHost) SignInTokenMatches(token string) bool {
	if !h.Held() || h.SignInToken == nil || *h.SignInToken == "" || token == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(*h.SignInToken), []byte(token)) == 1
}

// Held reports whether Fleet holds everything for the host until the end user signs in.
func (h *WindowsZeroTouchHost) Held() bool {
	return h != nil && h.Status == WindowsZeroTouchAwaitingSignIn
}

// OrbitWindowsZeroTouch is what fleetd gets in its config for a zero-touch host.
type OrbitWindowsZeroTouch struct {
	Status WindowsZeroTouchStatus `json:"status"`
	// SignInURL is Fleet's end user authentication page for the host, shown on the Windows sign-in screen.
	SignInURL string `json:"sign_in_url,omitempty"`
	// AllowedOrigins are the origins the sign-in screen's web view may load: Fleet and the IdP.
	AllowedOrigins []string `json:"allowed_origins,omitempty"`
	// EndUser is the IdP account linked at the sign-in, for the local Windows account. Set once released.
	EndUser *OrbitWindowsZeroTouchEndUser `json:"end_user,omitempty"`
}

type OrbitWindowsZeroTouchEndUser struct {
	IdPUsername string `json:"idp_username"`
	FullName    string `json:"full_name,omitempty"`
}
