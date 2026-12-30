//go:build linux

package entratoken

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/orbit/pkg/execuser"
	"github.com/fleetdm/fleet/v4/orbit/pkg/user"
)

// childTimeout bounds the entra-device-token command: execuser takes no context.
const childTimeout = 45 * time.Second

// himmelblauConfigFile tells a Himmelblau host apart from the rest. The daemon's socket can't: it
// appears late at boot and goes away while the daemon restarts.
var himmelblauConfigFile = "/etc/himmelblau/himmelblau.conf"

// loggedInGuiUser is a variable for tests.
var loggedInGuiUser = user.LoggedInGuiUser

// GetIDTokenAsLoggedInUser runs this executable's entra-device-token command as the user logged in
// at the desktop, because Himmelblau only serves the Entra user it signed in. It returns
// ErrNoHimmelblau if Himmelblau isn't configured on the host.
func GetIDTokenAsLoggedInUser(_ context.Context, r Request) (string, error) {
	if err := r.Validate(); err != nil {
		return "", err
	}
	if _, err := os.Stat(himmelblauConfigFile); err != nil {
		return "", ErrNoHimmelblau
	}
	loggedIn, err := loggedInGuiUser()
	if errors.Is(err, user.ErrNoUserSession) {
		return "", ErrNoUserLoggedIn
	}
	if err != nil {
		return "", fmt.Errorf("check logged in user: %w", err)
	}
	if loggedIn == nil || loggedIn.Name == "" {
		return "", ErrNoUserLoggedIn
	}
	executable, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("get executable: %w", err)
	}

	out, _, err := execuser.RunWithOutput(executable,
		execuser.WithUser(loggedIn.Name),
		execuser.WithArg("entra-device-token", ""),
		execuser.WithArg("--tenant-id", r.TenantID),
		execuser.WithArg("--client-id", r.ClientID),
		execuser.WithArg("--redirect-uri", r.RedirectURI),
		execuser.WithArg("--nonce", r.Nonce),
		execuser.WithTimeout(childTimeout),
	)
	if err != nil {
		// Output of a failed run is never a token; only the reason the command gave is kept.
		return "", fmt.Errorf("run entra-device-token: %w%s", err, childFailureReason(string(out)))
	}
	return tokenFromOutput(string(out), "")
}

// childFailureReason returns the reason the entra-device-token command printed, or nothing if its
// last line isn't one.
func childFailureReason(stdout string) string {
	reason, ok := strings.CutPrefix(lastLine(stdout), ChildErrorPrefix)
	if !ok {
		return ""
	}
	const maxLen = 300
	if len(reason) > maxLen {
		reason = reason[:maxLen]
	}
	return ": " + reason
}
