package fleetctl

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/service"
	zlog "github.com/rs/zerolog/log"
)

const (
	zeroTouchPremiumMessage = "Zero-touch requires Fleet Premium."
	zeroTouchMDMMessage     = "--zero-touch requires Windows MDM to be turned on in Fleet. For more information about setting up MDM, " +
		"please visit https://fleetdm.com/learn-more-about/windows-mdm"
	zeroTouchSSOMessage = "--zero-touch requires single sign-on (SSO) to be set up for end users in Fleet. For more information about " +
		"setting up SSO, please visit https://fleetdm.com/learn-more-about/single-sign-on"
	zeroTouchLocalAccountWarning = "Warning: Enable the managed local account in Fleet. Without it, there isn't an account that can log " +
		"in for troubleshooting during enrollment. Learn how: https://fleetdm.com/learn-more-about/windows-managed-local-account"
)

// checkZeroTouchServer checks the Fleet server through contexts, the fleetctl config contexts logged in to it, until one
// can read its settings. It fails on Fleet Free, Windows MDM off or no end user SSO, and warns when the managed local
// account is off for the enroll secret's fleet, asking the next contexts when this one's user can't see that fleet.
// Without such a context, on any error or at deadline, it checks nothing: only what the server says fails the build. It
// returns the enroll secret's fleet when it found it, for the package file name.
func checkZeroTouchServer(contexts []namedContext, enrollSecret string, deadline time.Time, errWriter io.Writer) (packageFleet, error) {
	for _, cc := range contexts {
		timeout := time.Until(deadline)
		if timeout <= 0 {
			break
		}
		client, err := packageClient(cc.Context, timeout)
		if err != nil {
			zlog.Debug().Err(err).Str("context", cc.name).Msg("zero-touch checks: create client")
			continue
		}
		appConfig, err := client.GetAppConfig()
		if err != nil {
			zlog.Debug().Err(err).Str("context", cc.name).Msg("zero-touch checks: read settings")
			continue
		}
		if appConfig == nil || appConfig.License == nil {
			// Fleet always sends its license, so this answer didn't come from Fleet.
			zlog.Debug().Str("context", cc.name).Msg("zero-touch checks: settings without a license")
			continue
		}
		switch {
		case !appConfig.License.IsPremium():
			return packageFleet{}, errors.New(zeroTouchPremiumMessage)
		case !appConfig.MDM.WindowsEnabledAndConfigured:
			return packageFleet{}, errors.New(zeroTouchMDMMessage)
		case appConfig.MDM.EndUserAuthentication.IsEmpty():
			return packageFleet{}, errors.New(zeroTouchSSOMessage)
		}
		f, enabled, ok := managedLocalAccountWindows(client, deadline, appConfig, enrollSecret)
		if !ok {
			// Another context's user may be able to see the enroll secret's fleet.
			continue
		}
		if !enabled {
			fmt.Fprintln(errWriter, zeroTouchLocalAccountWarning)
		}
		return f, nil
	}
	return packageFleet{}, nil
}

// managedLocalAccountWindows reports whether the Windows managed local account is on for the enroll secret's fleet, returned
// as f, or for Unassigned when it's a global secret. ok is false when the user can't see which fleet the secret belongs to,
// or the checks ran out of time.
func managedLocalAccountWindows(client *service.Client, deadline time.Time, appConfig *fleet.EnrichedAppConfig,
	enrollSecret string,
) (f packageFleet, enabled, ok bool) {
	if !timeLeft(client, deadline) {
		return packageFleet{}, false, false
	}
	if fleets, err := client.ListTeams(""); err == nil {
		if t := fleetWithSecret(fleets, enrollSecret); t != nil {
			return newPackageFleet(t, fleets), t.Config.MDM.MacOSSetup.EnableManagedLocalAccountWindows.Value, true
		}
	}
	if !timeLeft(client, deadline) {
		return packageFleet{}, false, false
	}
	if spec, err := client.GetEnrollSecretSpec(); err == nil && spec != nil && hasSecret(spec.Secrets, enrollSecret) {
		return packageFleet{}, appConfig.MDM.MacOSSetup.EnableManagedLocalAccountWindows.Value, true
	}
	return packageFleet{}, false, false
}

// timeLeft gives the client's next request what's left of the checks' time, and reports false once there's none.
func timeLeft(client *service.Client, deadline time.Time) bool {
	left := time.Until(deadline)
	if left <= 0 {
		return false
	}
	if httpClient, ok := client.HTTP.(*http.Client); ok {
		httpClient.Timeout = left
	}
	return true
}
