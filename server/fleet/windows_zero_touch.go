package fleet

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
