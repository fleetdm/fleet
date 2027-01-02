package fleetctl

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/cmd/fleetctl/fleetctl/testing_utils"
	"github.com/fleetdm/fleet/v4/pkg/optjson"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/service"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckZeroTouchServer(t *testing.T) {
	premium, ds := testing_utils.RunServerWithMockedDS(t, &service.TestServerOpts{
		License: &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)},
		// Each case changes the settings.
		NoCacheDatastore: true,
	})
	// Atomic because a request that timed out can still be handled while the next case changes the settings.
	var mdm atomic.Pointer[fleet.MDM]
	mdm.Store(&fleet.MDM{})
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: *mdm.Load()}, nil
	}
	withManagedLocalAccount := func(on bool) fleet.TeamConfig {
		var c fleet.TeamConfig
		c.MDM.MacOSSetup.EnableManagedLocalAccountWindows = optjson.SetBool(on)
		return c
	}
	ds.ListTeamsFunc = func(ctx context.Context, filter fleet.TeamFilter, opt fleet.ListOptions) ([]*fleet.Team, error) {
		return []*fleet.Team{
			{ID: 1, Name: "Servers", Secrets: []*fleet.EnrollSecret{{Secret: "servers-secret"}}, Config: withManagedLocalAccount(false)},
			{ID: 2, Name: "Workstations", Secrets: []*fleet.EnrollSecret{{Secret: "workstations-secret"}}, Config: withManagedLocalAccount(true)},
		}, nil
	}
	ds.GetEnrollSecretsFunc = func(ctx context.Context, teamID *uint) ([]*fleet.EnrollSecret, error) {
		return []*fleet.EnrollSecret{{Secret: "global-secret"}}, nil
	}
	mockObserverAndExpiredTokens(ds)

	free, _ := testing_utils.RunServerWithMockedDS(t)
	// Something other than Fleet that answers every request, like a proxy's catch-all.
	notFleet := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("{}")) }))
	t.Cleanup(notFleet.Close)

	// A server that never answers, as when --fleet-url points to the wrong host.
	stuck := make(chan struct{})
	hung := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-stuck }))
	t.Cleanup(func() { close(stuck); hung.Close() })
	// Answers the settings after most of the time limit, then stops answering, so the next request must get only what's left.
	premiumURL, err := url.Parse(premium.URL)
	require.NoError(t, err)
	stopped := make(chan struct{})
	var afterSettings atomic.Int32
	settingsOnly := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/config") {
			time.Sleep(600 * time.Millisecond)
			httputil.NewSingleHostReverseProxy(premiumURL).ServeHTTP(w, r)
			return
		}
		afterSettings.Add(1)
		<-stopped
	}))
	t.Cleanup(func() { close(stopped); settingsOnly.Close() })

	ready := fleet.MDM{
		WindowsEnabledAndConfigured: true,
		EndUserAuthentication: fleet.MDMEndUserAuthentication{
			SSOProviderSettings: fleet.SSOProviderSettings{IDPName: "IdP", EntityID: "fleet", MetadataURL: "https://idp.example.com/metadata"},
		},
	}
	withoutMDM, withoutSSO, unassignedOn := ready, ready, ready
	withoutMDM.WindowsEnabledAndConfigured = false
	withoutSSO.EndUserAuthentication = fleet.MDMEndUserAuthentication{}
	unassignedOn.MacOSSetup.EnableManagedLocalAccountWindows = optjson.SetBool(true)

	for _, tc := range []struct {
		name        string
		server      string
		tokens      []string
		fleetURL    string
		secret      string
		mdm         fleet.MDM
		err         string
		wantWarning bool
		wantFleet   string
	}{
		{
			name: "fleet with the managed local account on", server: premium.URL, secret: "workstations-secret", mdm: ready,
			wantFleet: "Workstations",
		},
		{
			name: "fleet with the managed local account off", server: premium.URL, secret: "servers-secret", mdm: unassignedOn,
			wantWarning: true, wantFleet: "Servers",
		},
		{
			name: "enroll secret with a trailing newline", server: premium.URL, secret: "servers-secret\n", mdm: unassignedOn,
			wantWarning: true, wantFleet: "Servers",
		},
		{name: "global secret with it off for Unassigned", server: premium.URL, secret: "global-secret", mdm: ready, wantWarning: true},
		{name: "global secret with it on for Unassigned", server: premium.URL, secret: "global-secret", mdm: unassignedOn},
		{name: "Fleet Free", server: free.URL, secret: "global-secret", mdm: ready, err: zeroTouchPremiumMessage},
		{name: "Windows MDM off", server: premium.URL, secret: "workstations-secret", mdm: withoutMDM, err: zeroTouchMDMMessage},
		{name: "end user SSO not set up", server: premium.URL, secret: "workstations-secret", mdm: withoutSSO, err: zeroTouchSSOMessage},
		{
			name: "role that can't read enroll secrets", server: premium.URL, tokens: []string{"observer-token"}, secret: "servers-secret",
			mdm: ready,
		},
		{
			name: "role that can't read enroll secrets with Windows MDM off", server: premium.URL, tokens: []string{"observer-token"},
			secret: "servers-secret", mdm: withoutMDM, err: zeroTouchMDMMessage,
		},
		{
			name: "role that can't read enroll secrets in one context and admin in another", server: premium.URL,
			tokens: []string{"observer-token", "admin-token"}, secret: "servers-secret", mdm: ready, wantWarning: true,
			wantFleet: "Servers",
		},
		{name: "expired token", server: premium.URL, tokens: []string{"expired-token"}, secret: "servers-secret", mdm: withoutMDM},
		{
			name: "expired token in one context and valid in another", server: premium.URL, tokens: []string{"expired-token", "admin-token"},
			secret: "servers-secret", mdm: withoutMDM, err: zeroTouchMDMMessage,
		},
		{name: "settings without a license", server: notFleet.URL, secret: "servers-secret", mdm: withoutMDM},
		{
			name: "no context for the server", server: premium.URL, fleetURL: "https://fleet.example.com", secret: "servers-secret",
			mdm: withoutMDM,
		},
		{name: "server that never answers", server: hung.URL, secret: "servers-secret", mdm: withoutMDM},
		{name: "server that stops answering after the settings", server: settingsOnly.URL, secret: "servers-secret", mdm: ready},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.tokens == nil {
				tc.tokens = []string{"admin-token"}
			}
			if tc.fleetURL == "" {
				tc.fleetURL = tc.server
			}
			mdm.Store(&tc.mdm)
			// "default" is tried first, then the other contexts by name.
			var config strings.Builder
			config.WriteString("contexts:\n")
			for i, token := range tc.tokens {
				name := "default"
				if i > 0 {
					name = fmt.Sprintf("other%d", i)
				}
				fmt.Fprintf(&config, "  %s:\n    address: %s\n    token: %q\n    tls-skip-verify: true\n", name, tc.server, token)
			}
			configPath := filepath.Join(t.TempDir(), "config")
			require.NoError(t, os.WriteFile(configPath, []byte(config.String()), configFilePerms))

			oldTimeout := fleetNameLookupTimeout
			// Long enough that the settings come in time on a busy machine.
			fleetNameLookupTimeout = time.Second
			t.Cleanup(func() { fleetNameLookupTimeout = oldTimeout })

			var errOut bytes.Buffer
			start := time.Now()
			contexts := packageContexts(configPath, tc.fleetURL)
			f, err := checkZeroTouchServer(contexts, tc.secret, time.Now().Add(fleetNameLookupTimeout), &errOut)
			assert.Less(t, time.Since(start), fleetNameLookupTimeout*14/10, "all the requests share the time")
			if tc.err != "" {
				require.EqualError(t, err, tc.err)
			} else {
				require.NoError(t, err)
			}
			if tc.wantWarning {
				assert.Equal(t, zeroTouchLocalAccountWarning+"\n", errOut.String())
			} else {
				assert.Empty(t, strings.TrimSpace(errOut.String()))
			}
			assert.Equal(t, tc.wantFleet, f.Name)
			if tc.server == settingsOnly.URL {
				assert.Positive(t, afterSettings.Load(), "the settings came in time, so the next request was sent")
			}
		})
	}

	t.Run("fleetctl package checks before building", func(t *testing.T) {
		t.Chdir(t.TempDir())
		mdm.Store(&withoutMDM)
		config := fmt.Sprintf("contexts:\n  default:\n    address: %s\n    token: admin-token\n    tls-skip-verify: true\n", premium.URL)
		configPath := filepath.Join(t.TempDir(), "config")
		require.NoError(t, os.WriteFile(configPath, []byte(config), configFilePerms))
		runAppCheckErr(t, []string{
			"package", "--type=msi", "--zero-touch", "--fleet-url=" + premium.URL, "--enroll-secret=servers-secret",
			"--config=" + configPath, "--outfile=kit",
		}, zeroTouchMDMMessage)
	})

	t.Run("redirects aren't followed", func(t *testing.T) {
		var elsewhereRequests atomic.Int32
		elsewhere := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { elsewhereRequests.Add(1) }))
		t.Cleanup(elsewhere.Close)
		redirecting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, elsewhere.URL+"/elsewhere", http.StatusFound)
		}))
		t.Cleanup(redirecting.Close)
		config := fmt.Sprintf("contexts:\n  default:\n    address: %s\n    token: admin-token\n    custom-headers:\n      X-Proxy-Auth: secret\n",
			redirecting.URL)
		configPath := filepath.Join(t.TempDir(), "config")
		require.NoError(t, os.WriteFile(configPath, []byte(config), configFilePerms))

		var errOut bytes.Buffer
		contexts := packageContexts(configPath, redirecting.URL)
		_, err := checkZeroTouchServer(contexts, "servers-secret", time.Now().Add(fleetNameLookupTimeout), &errOut)
		require.NoError(t, err)
		require.Zero(t, fleetForPackage(contexts, redirecting.URL, "servers-secret", time.Now().Add(fleetNameLookupTimeout), &errOut))
		assert.Zero(t, elsewhereRequests.Load(), "nothing is sent to where the redirect points")
		assert.Empty(t, strings.TrimSpace(errOut.String()))
	})

	t.Run("fleetctl package gives a stuck server one time limit", func(t *testing.T) {
		t.Chdir(t.TempDir())
		// A file where the folder would go fails the build right after the requests, before anything is built.
		require.NoError(t, os.WriteFile("fleet-windows-amd64", nil, 0o600))
		config := fmt.Sprintf("contexts:\n  default:\n    address: %s\n    token: admin-token\n    tls-skip-verify: true\n", hung.URL)
		configPath := filepath.Join(t.TempDir(), "config")
		require.NoError(t, os.WriteFile(configPath, []byte(config), configFilePerms))
		oldTimeout := fleetNameLookupTimeout
		fleetNameLookupTimeout = 500 * time.Millisecond
		t.Cleanup(func() { fleetNameLookupTimeout = oldTimeout })

		start := time.Now()
		runAppCheckErr(t, []string{
			"package", "--type=msi", "--zero-touch", "--fleet-url=" + hung.URL, "--enroll-secret=servers-secret", "--config=" + configPath,
		}, "fleet-windows-amd64 already exists and isn't a folder")
		assert.Less(t, time.Since(start), fleetNameLookupTimeout*3/2, "the checks and the fleet name lookup share the time")
	})

	t.Run("fleetctl package names the folder after the fleet the checks found on a slow server", func(t *testing.T) {
		t.Chdir(t.TempDir())
		mdm.Store(&unassignedOn)
		// Files where the folders would go fail the build right after the requests; the error names the one it picked.
		require.NoError(t, os.WriteFile("fleet-windows-amd64", nil, 0o600))
		require.NoError(t, os.WriteFile("fleet-windows-amd64-servers", nil, 0o600))
		slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(700 * time.Millisecond)
			httputil.NewSingleHostReverseProxy(premiumURL).ServeHTTP(w, r)
		}))
		t.Cleanup(slow.Close)
		config := fmt.Sprintf("contexts:\n  default:\n    address: %s\n    token: admin-token\n    tls-skip-verify: true\n", slow.URL)
		configPath := filepath.Join(t.TempDir(), "config")
		require.NoError(t, os.WriteFile(configPath, []byte(config), configFilePerms))
		oldTimeout := fleetNameLookupTimeout
		// The settings and the fleets take 1.4 s, which leaves less than one more request's time.
		fleetNameLookupTimeout = 2 * time.Second
		t.Cleanup(func() { fleetNameLookupTimeout = oldTimeout })

		runAppCheckErr(t, []string{
			"package", "--type=msi", "--zero-touch", "--fleet-url=" + slow.URL, "--enroll-secret=servers-secret", "--config=" + configPath,
		}, "fleet-windows-amd64-servers already exists and isn't a folder")
	})
}
