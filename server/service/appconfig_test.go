package service

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/optjson"
	activity_api "github.com/fleetdm/fleet/v4/server/activity/api"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/contexts/viewer"
	"github.com/fleetdm/fleet/v4/server/fleet"
	nanodep_client "github.com/fleetdm/fleet/v4/server/mdm/nanodep/client"
	mdmtest "github.com/fleetdm/fleet/v4/server/mdm/testing_utils"
	"github.com/fleetdm/fleet/v4/server/mock"
	nanodep_mock "github.com/fleetdm/fleet/v4/server/mock/nanodep"
	"github.com/fleetdm/fleet/v4/server/platform/endpointer"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAppConfigAuth(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil)

	// start a TLS server and use its URL as the server URL in the app config,
	// required by the CertificateChain service call.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			OrgInfo: fleet.OrgInfo{
				OrgName: "Test",
			},
			ServerSettings: fleet.ServerSettings{
				ServerURL: srv.URL,
			},
		}, nil
	}
	ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
		return nil
	}

	ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error {
		return nil
	}

	ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
		return []*fleet.VPPTokenDB{}, nil
	}

	ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) {
		return []*fleet.ABMToken{}, nil
	}

	testCases := []struct {
		name            string
		user            *fleet.User
		shouldFailWrite bool
		shouldFailRead  bool
	}{
		{
			"global admin",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			false,
			false,
		},
		{
			"global maintainer",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleMaintainer)},
			true,
			false,
		},
		{
			"global observer",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleObserver)},
			true,
			false,
		},
		{
			"global observer+",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleObserverPlus)},
			true,
			false,
		},
		{
			"global gitops",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleGitOps)},
			false,
			false,
		},
		{
			"team admin",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleAdmin}}},
			true,
			false,
		},
		{
			"team maintainer",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleMaintainer}}},
			true,
			false,
		},
		{
			"team observer",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleObserver}}},
			true,
			false,
		},
		{
			"team observer+",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleObserverPlus}}},
			true,
			false,
		},
		{
			"team gitops",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleGitOps}}},
			true,
			false,
		},
		{
			"user without roles",
			&fleet.User{ID: 777},
			true,
			true,
		},
	}
	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			ctx := viewer.NewContext(ctx, viewer.Viewer{User: tt.user})

			_, err := svc.AppConfigObfuscated(ctx)
			checkAuthErr(t, tt.shouldFailRead, err)

			_, err = svc.ModifyAppConfig(ctx, []byte(`{}`), fleet.ApplySpecOptions{})
			checkAuthErr(t, tt.shouldFailWrite, err)

			_, err = svc.CertificateChain(ctx)
			checkAuthErr(t, tt.shouldFailRead, err)
		})
	}
}

// TestModifyAppConfigHostExpiryWindow covers the validation that rejects the
// apply before persisting. The accepted cases (positive window, and a window
// that is ignored while host expiry is disabled) are covered by integration
// tests, like the sibling activity_expiry_window check.
func TestModifyAppConfigHostExpiryWindow(t *testing.T) {
	for _, window := range []int{-1, 0} {
		t.Run(fmt.Sprintf("enabled with window %d is rejected", window), func(t *testing.T) {
			ds := new(mock.Store)
			svc, ctx := newTestServiceWithConfig(t, ds, config.TestConfig(), nil, nil, &TestServerOpts{
				License: &fleet.LicenseInfo{Tier: fleet.TierFree},
			})
			ctx = viewer.NewContext(ctx, viewer.Viewer{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}})
			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return &fleet.AppConfig{
					OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
					ServerSettings: fleet.ServerSettings{ServerURL: "https://example.org"},
				}, nil
			}
			ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error { return nil }

			body := fmt.Sprintf(`{"host_expiry_settings":{"host_expiry_enabled":true,"host_expiry_window":%d}}`, window)
			_, err := svc.ModifyAppConfig(ctx, []byte(body), fleet.ApplySpecOptions{})
			var invalid *fleet.InvalidArgumentError
			require.ErrorAs(t, err, &invalid)
			require.Contains(t, fmt.Sprintf("%+v", invalid.Errors), "host_expiry_settings.host_expiry_window")
			require.ErrorContains(t, err, "When enabling host expiry, host expiry window must be a positive number.")
			require.False(t, ds.SaveAppConfigFuncInvoked, "config should not be saved when rejected")
		})
	}
}

func TestModifyAppConfigWebhookPolicyIDsRemoved(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestServiceWithConfig(t, ds, config.TestConfig(), nil, nil, &TestServerOpts{
		License: &fleet.LicenseInfo{Tier: fleet.TierFree},
	})
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}})
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
			ServerSettings: fleet.ServerSettings{ServerURL: "https://example.org"},
		}, nil
	}
	ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error { return nil }
	ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) { return nil, nil }

	for _, opts := range []fleet.ApplySpecOptions{{}, {DryRun: true}} {
		for _, body := range []string{
			`{"webhook_settings": {"failing_policies_webhook": {"policy_ids": [1, 2]}}}`,
			`{"webhook_settings": {"failing_policies_webhook": {"policy_ids": []}}}`,
		} {
			_, err := svc.ModifyAppConfig(ctx, []byte(body), opts)
			var removed *endpointer.RemovedKeyError
			require.ErrorAs(t, err, &removed, body)
			require.ErrorContains(t, err, `The "policy_ids" parameter is not available anymore`)
		}
	}
	require.False(t, ds.SaveAppConfigFuncInvoked)

	_, err := svc.ModifyAppConfig(ctx, []byte(`{"webhook_settings": {"failing_policies_webhook": {"destination_url": "https://example.com"}}}`), fleet.ApplySpecOptions{})
	require.NoError(t, err)
}

// TestModifyAppConfigVulnExposureFilters covers the GitOps wiring for the
// vulnerability-exposure chart filter defaults: the premium gate and the
// payload validation, both of which reject the apply before persisting. The
// happy-path persist round-trip is covered by integration tests.
func TestModifyAppConfigVulnExposureFilters(t *testing.T) {
	setup := func(t *testing.T, tier string) (fleet.Service, context.Context, *mock.Store) {
		ds := new(mock.Store)
		cfg := config.TestConfig()
		svc, ctx := newTestServiceWithConfig(t, ds, cfg, nil, nil, &TestServerOpts{
			License: &fleet.LicenseInfo{Tier: tier},
		})
		ctx = viewer.NewContext(ctx, viewer.Viewer{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}})
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{
				OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
				ServerSettings: fleet.ServerSettings{ServerURL: "https://example.org"},
			}, nil
		}
		ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error { return nil }
		return svc, ctx, ds
	}

	payload := `{"features":{"vulnerability_exposure_historical_reporting":{%s}}}`

	t.Run("free tier rejects the feature", func(t *testing.T) {
		svc, ctx, ds := setup(t, fleet.TierFree)
		body := fmt.Sprintf(payload, `"has_known_exploit":true`)
		_, err := svc.ModifyAppConfig(ctx, []byte(body), fleet.ApplySpecOptions{})
		require.Error(t, err)
		require.Contains(t, err.Error(), "vulnerability_exposure_historical_reporting")
		require.False(t, ds.SaveAppConfigFuncInvoked, "config should not be saved when rejected")
	})

	t.Run("premium rejects an invalid software category", func(t *testing.T) {
		svc, ctx, ds := setup(t, fleet.TierPremium)
		body := fmt.Sprintf(payload, `"software_filters":["os","bogus"]`)
		_, err := svc.ModifyAppConfig(ctx, []byte(body), fleet.ApplySpecOptions{})
		require.Error(t, err)
		require.Contains(t, err.Error(), "software_filters")
		require.False(t, ds.SaveAppConfigFuncInvoked, "config should not be saved when rejected")
	})

	t.Run("premium rejects inverted EPSS bounds", func(t *testing.T) {
		svc, ctx, ds := setup(t, fleet.TierPremium)
		body := fmt.Sprintf(payload, `"epss_min":80,"epss_max":20`)
		_, err := svc.ModifyAppConfig(ctx, []byte(body), fleet.ApplySpecOptions{})
		require.Error(t, err)
		require.Contains(t, err.Error(), "epss_min")
		require.False(t, ds.SaveAppConfigFuncInvoked, "config should not be saved when rejected")
	})

	t.Run("premium rejects an empty software_filters list", func(t *testing.T) {
		svc, ctx, ds := setup(t, fleet.TierPremium)
		body := fmt.Sprintf(payload, `"software_filters":[]`)
		_, err := svc.ModifyAppConfig(ctx, []byte(body), fleet.ApplySpecOptions{})
		require.Error(t, err)
		require.Contains(t, err.Error(), "software_filters")
		require.Contains(t, err.Error(), "at least one")
		require.False(t, ds.SaveAppConfigFuncInvoked, "config should not be saved when rejected")
	})
}

func TestModifyAppConfigIdPIntrospection(t *testing.T) {
	setup := func(t *testing.T, tier string, ds *mock.Store) (fleet.Service, context.Context) {
		cfg := config.TestConfig()
		svc, ctx := newTestServiceWithConfig(t, ds, cfg, nil, nil, &TestServerOpts{
			License: &fleet.LicenseInfo{Tier: tier},
		})
		ctx = viewer.NewContext(ctx, viewer.Viewer{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}})
		stored := &fleet.AppConfig{
			OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
			ServerSettings: fleet.ServerSettings{ServerURL: "https://example.org"},
		}
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return stored.Copy(), nil
		}
		ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
			*stored = *conf
			return nil
		}
		ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) { return nil, nil }
		ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) { return nil, nil }
		return svc, ctx
	}

	// The whitespace matters: only the validator trims it, so the premium assertions below double
	// as proof that it is wired into ModifyAppConfig. Its individual rules, and the certificate
	// request behavior these settings drive, are covered in their own packages.
	const body = `{"integrations":{"certificates_idp_introspection_urls":["  https://Company.Okta.com:443/oauth2/v1/introspect/  "],"certificates_idp_client_ids":[" abc "],"certificates_disable_host_end_user_binding":true}}`

	// Free tier rejects both allowlists by name and saves nothing. Disabling the binding is a
	// relaxation rather than a licensed feature, so it passes on any tier.
	freeDS := new(mock.Store)
	freeSvc, freeCtx := setup(t, fleet.TierFree, freeDS)
	_, err := freeSvc.ModifyAppConfig(freeCtx, []byte(body), fleet.ApplySpecOptions{})
	// Error() reports only the first entry plus a count, and InvalidArgument keeps its fields
	// unexported, so format the list to assert every setting was named.
	invalid := new(fleet.InvalidArgumentError)
	require.ErrorAs(t, err, &invalid)
	rejected := fmt.Sprintf("%+v", invalid.Errors)
	require.Contains(t, rejected, "integrations.certificates_idp_introspection_urls")
	require.Contains(t, rejected, "integrations.certificates_idp_client_ids")
	require.NotContains(t, rejected, "integrations.certificates_disable_host_end_user_binding")
	require.False(t, freeDS.SaveAppConfigFuncInvoked)

	// Premium accepts them, and stores the URL as given rather than canonicalized.
	premiumSvc, premiumCtx := setup(t, fleet.TierPremium, new(mock.Store))
	saved, err := premiumSvc.ModifyAppConfig(premiumCtx, []byte(body), fleet.ApplySpecOptions{})
	require.NoError(t, err)
	require.Equal(t, []string{"https://Company.Okta.com:443/oauth2/v1/introspect/"}, saved.Integrations.CertificatesIdPIntrospectionURLs.Value)
	require.Equal(t, []string{"abc"}, saved.Integrations.CertificatesIdPClientIDs.Value)
	require.True(t, saved.Integrations.CertificatesDisableHostEndUserBinding.Value)
}

// TestVersion tests that all users can access the version endpoint.
func TestVersion(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil)

	testCases := []struct {
		name string
		user *fleet.User
	}{
		{
			"global admin",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
		},
		{
			"global maintainer",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleMaintainer)},
		},
		{
			"global observer",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleObserver)},
		},
		{
			"global observer+",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleObserverPlus)},
		},
		{
			"global gitops",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleGitOps)},
		},
		{
			"team admin",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleAdmin}}},
		},
		{
			"team maintainer",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleMaintainer}}},
		},
		{
			"team observer",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleObserver}}},
		},
		{
			"team observer+",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleObserverPlus}}},
		},
		{
			"team gitops",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleGitOps}}},
		},
		{
			"user without roles",
			&fleet.User{ID: 777},
		},
	}
	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			ctx := viewer.NewContext(ctx, viewer.Viewer{User: tt.user})
			_, err := svc.Version(ctx)
			require.NoError(t, err)
		})
	}
}

func TestEnrollSecretAuth(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil)

	ds.ApplyEnrollSecretsFunc = func(ctx context.Context, tid *uint, secrets []*fleet.EnrollSecret) error {
		return nil
	}
	ds.GetEnrollSecretsFunc = func(ctx context.Context, tid *uint) ([]*fleet.EnrollSecret, error) {
		return nil, nil
	}
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) { return &fleet.AppConfig{}, nil }

	testCases := []struct {
		name            string
		user            *fleet.User
		shouldFailWrite bool
		shouldFailRead  bool
	}{
		{
			"global admin",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			false,
			false,
		},
		{
			"global maintainer",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleMaintainer)},
			false,
			false,
		},
		{
			"global observer",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleObserver)},
			true,
			true,
		},
		{
			"team admin",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleAdmin}}},
			true,
			true,
		},
		{
			"team maintainer",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleMaintainer}}},
			true,
			true,
		},
		{
			"team observer",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleObserver}}},
			true,
			true,
		},
		{
			"user",
			&fleet.User{ID: 777},
			true,
			true,
		},
	}
	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			ctx := viewer.NewContext(ctx, viewer.Viewer{User: tt.user})

			err := svc.ApplyEnrollSecretSpec(
				ctx, &fleet.EnrollSecretSpec{Secrets: []*fleet.EnrollSecret{{Secret: "ABC"}}}, fleet.ApplySpecOptions{},
			)
			checkAuthErr(t, tt.shouldFailWrite, err)

			_, err = svc.GetEnrollSecretSpec(ctx)
			checkAuthErr(t, tt.shouldFailRead, err)
		})
	}
}

func TestApplyEnrollSecretWithGlobalEnrollConfig(t *testing.T) {
	ds := new(mock.Store)

	cfg := config.TestConfig()
	svc, ctx := newTestServiceWithConfig(t, ds, cfg, nil, nil)
	ctx = test.UserContext(ctx, test.UserAdmin)

	// Dry run
	ds.IsEnrollSecretAvailableFunc = func(ctx context.Context, secret string, isNew bool, teamID *uint) (bool, error) {
		assert.False(t, isNew)
		assert.Nil(t, teamID)
		return true, nil
	}
	err := svc.ApplyEnrollSecretSpec(
		ctx, &fleet.EnrollSecretSpec{Secrets: []*fleet.EnrollSecret{{Secret: "ABC"}}}, fleet.ApplySpecOptions{DryRun: true},
	)
	assert.True(t, ds.IsEnrollSecretAvailableFuncInvoked)
	assert.NoError(t, err)

	// Dry run fails
	ds.IsEnrollSecretAvailableFuncInvoked = false
	ds.IsEnrollSecretAvailableFunc = func(ctx context.Context, secret string, isNew bool, teamID *uint) (bool, error) {
		assert.False(t, isNew)
		assert.Nil(t, teamID)
		return false, nil
	}
	err = svc.ApplyEnrollSecretSpec(
		ctx, &fleet.EnrollSecretSpec{Secrets: []*fleet.EnrollSecret{{Secret: "ABC"}}}, fleet.ApplySpecOptions{DryRun: true},
	)
	assert.True(t, ds.IsEnrollSecretAvailableFuncInvoked)
	assert.ErrorContains(t, err, "secret is already being used")

	// Dry run with error
	ds.IsEnrollSecretAvailableFuncInvoked = false
	ds.IsEnrollSecretAvailableFunc = func(ctx context.Context, secret string, isNew bool, teamID *uint) (bool, error) {
		return false, assert.AnError
	}
	err = svc.ApplyEnrollSecretSpec(
		ctx, &fleet.EnrollSecretSpec{Secrets: []*fleet.EnrollSecret{{Secret: "ABC"}}}, fleet.ApplySpecOptions{DryRun: true},
	)
	assert.True(t, ds.IsEnrollSecretAvailableFuncInvoked)
	assert.Equal(t, assert.AnError, err)

	ds.GetEnrollSecretsFunc = func(ctx context.Context, teamID *uint) ([]*fleet.EnrollSecret, error) {
		return nil, nil
	}
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) { return &fleet.AppConfig{}, nil }

	ds.IsEnrollSecretAvailableFunc = nil
	ds.ApplyEnrollSecretsFunc = func(ctx context.Context, teamID *uint, secrets []*fleet.EnrollSecret) error {
		return nil
	}
	err = svc.ApplyEnrollSecretSpec(
		ctx, &fleet.EnrollSecretSpec{Secrets: []*fleet.EnrollSecret{{Secret: "ABC"}}}, fleet.ApplySpecOptions{},
	)
	require.True(t, ds.ApplyEnrollSecretsFuncInvoked)
	require.NoError(t, err)
}

func TestCertificateChain(t *testing.T) {
	server, teardown := setupCertificateChain(t)
	defer teardown()

	certFile := "testdata/server.pem"
	cert, err := tls.LoadX509KeyPair(certFile, "testdata/server.key")
	require.Nil(t, err)
	server.TLS = &tls.Config{
		Certificates: []tls.Certificate{cert},
	}
	server.StartTLS()

	u, err := url.Parse(server.URL)
	require.Nil(t, err)

	conn, err := connectTLS(context.Background(), u)
	require.Nil(t, err)

	have, want := len(conn.ConnectionState().PeerCertificates), len(cert.Certificate)
	require.Equal(t, have, want)

	original, _ := os.ReadFile(certFile)
	returned, err := chain(context.Background(), conn.ConnectionState(), "")
	require.Nil(t, err)
	require.Equal(t, returned, original)
}

func echoHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dump, err := httputil.DumpRequest(r, true)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.Write(dump) //nolint:errcheck
	})
}

func setupCertificateChain(t *testing.T) (server *httptest.Server, teardown func()) {
	server = httptest.NewUnstartedServer(echoHandler())
	return server, server.Close
}

func TestSSONotPresent(t *testing.T) {
	invalid := &fleet.InvalidArgumentError{}
	var p fleet.AppConfig
	validateSSOSettings(p, &fleet.AppConfig{}, invalid, &fleet.LicenseInfo{}, false)
	assert.False(t, invalid.HasErrors())
}

func TestNeedFieldsPresent(t *testing.T) {
	invalid := &fleet.InvalidArgumentError{}
	config := fleet.AppConfig{
		SSOSettings: &fleet.SSOSettings{
			EnableSSO: true,
			SSOProviderSettings: fleet.SSOProviderSettings{
				EntityID:    "fleet",
				MetadataURL: "http://isser.metadata.com",
				IDPName:     "onelogin",
			},
		},
	}
	validateSSOSettings(config, &fleet.AppConfig{}, invalid, &fleet.LicenseInfo{}, false)
	assert.False(t, invalid.HasErrors())
}

func TestShortIDPName(t *testing.T) {
	invalid := &fleet.InvalidArgumentError{}
	config := fleet.AppConfig{
		SSOSettings: &fleet.SSOSettings{
			EnableSSO: true,
			SSOProviderSettings: fleet.SSOProviderSettings{
				EntityID:    "fleet",
				MetadataURL: "http://isser.metadata.com",
				// A customer once found the Fleet server erroring when they used "SSO" for their IdP name.
				IDPName: "SSO",
			},
		},
	}
	validateSSOSettings(config, &fleet.AppConfig{}, invalid, &fleet.LicenseInfo{}, false)
	assert.False(t, invalid.HasErrors())
}

func TestMissingMetadata(t *testing.T) {
	invalid := &fleet.InvalidArgumentError{}
	config := fleet.AppConfig{
		SSOSettings: &fleet.SSOSettings{
			EnableSSO: true,
			SSOProviderSettings: fleet.SSOProviderSettings{
				EntityID: "fleet",
				IDPName:  "onelogin",
			},
		},
	}
	validateSSOSettings(config, &fleet.AppConfig{}, invalid, &fleet.LicenseInfo{}, false)
	require.True(t, invalid.HasErrors())
	assert.Contains(t, invalid.Error(), "metadata")
	assert.Contains(t, invalid.Error(), "either metadata or metadata_url must be defined")
}

// TestSSOOverwrite verifies the partial-update vs declarative-overwrite split
// introduced for issue #43371. REST PATCH (overwrite=false) permits empty
// incoming required fields when the existing server value is set — that's
// how the UI can send {enable_sso_idp_login: true} without repeating
// metadata. GitOps (overwrite=true) rejects them, preventing the silent
// SSO wipe described in the issue.
func TestSSOOverwrite(t *testing.T) {
	existing := &fleet.AppConfig{
		SSOSettings: &fleet.SSOSettings{
			EnableSSO: true,
			SSOProviderSettings: fleet.SSOProviderSettings{
				EntityID:    "fleet",
				IDPName:     "onelogin",
				MetadataURL: "https://idp.example.com/metadata",
			},
		},
	}
	incomingMissingMetadata := fleet.AppConfig{
		SSOSettings: &fleet.SSOSettings{
			EnableSSO: true,
			// No metadata, no metadata_url — and no entity_id / idp_name either,
			// matching the partial-update shape a UI PATCH might send.
		},
	}

	t.Run("REST PATCH preserves partial-update behavior", func(t *testing.T) {
		invalid := &fleet.InvalidArgumentError{}
		validateSSOSettings(incomingMissingMetadata, existing, invalid, &fleet.LicenseInfo{}, false /* overwrite */)
		assert.False(t, invalid.HasErrors(), "PATCH with partial update should succeed; existing metadata fills the gap")
	})

	t.Run("GitOps overwrite rejects empty metadata", func(t *testing.T) {
		invalid := &fleet.InvalidArgumentError{}
		validateSSOSettings(incomingMissingMetadata, existing, invalid, &fleet.LicenseInfo{}, true /* overwrite */)
		require.True(t, invalid.HasErrors(), "GitOps overwrite must reject the broken declaration")
		// InvalidArgumentError.Error() truncates after the first error; check the
		// underlying field list via Invalid() so we can assert all three required
		// fields fail when the existing-state fallback is disabled.
		fields := make(map[string]string)
		for _, m := range invalid.Invalid() {
			fields[m["name"]] = m["reason"]
		}
		require.Contains(t, fields, "metadata")
		assert.Equal(t, "either metadata or metadata_url must be defined", fields["metadata"])
		assert.Contains(t, fields, "entity_id")
		assert.Contains(t, fields, "idp_name")
	})

	t.Run("GitOps overwrite accepts sso_settings absent (validator no-op)", func(t *testing.T) {
		// When the GitOps YAML omits sso_settings entirely, ModifyAppConfig
		// short-circuits before reaching validateSSOSettings (see appconfig.go
		// `if newAppConfig.SSOSettings != nil`). At the validator level this
		// translates to "validator is a no-op when SSOSettings is nil"; assert
		// that contract here.
		invalid := &fleet.InvalidArgumentError{}
		validateSSOSettings(fleet.AppConfig{SSOSettings: nil}, existing, invalid, &fleet.LicenseInfo{}, true /* overwrite */)
		assert.False(t, invalid.HasErrors())
	})

	t.Run("GitOps overwrite accepts valid full declaration", func(t *testing.T) {
		invalid := &fleet.InvalidArgumentError{}
		fullConfig := fleet.AppConfig{
			SSOSettings: &fleet.SSOSettings{
				EnableSSO: true,
				SSOProviderSettings: fleet.SSOProviderSettings{
					EntityID:    "fleet",
					IDPName:     "onelogin",
					MetadataURL: "https://idp.example.com/metadata",
				},
			},
		}
		validateSSOSettings(fullConfig, existing, invalid, &fleet.LicenseInfo{}, true /* overwrite */)
		assert.False(t, invalid.HasErrors())
	})
}

// TestSSOProviderSettingsOverwriteMDM exercises the same split for the MDM
// end-user authentication SSO code path, which goes through
// validateSSOProviderSettings directly (no validateSSOSettings wrapper).
func TestSSOProviderSettingsOverwriteMDM(t *testing.T) {
	existing := fleet.SSOProviderSettings{
		EntityID:    "fleet",
		IDPName:     "onelogin",
		MetadataURL: "https://idp.example.com/metadata",
	}
	incomingMissingMetadata := fleet.SSOProviderSettings{
		// All fields empty — simulating a GitOps overwrite that clears MDM EUA
		// metadata while leaving the flag on.
	}

	t.Run("REST PATCH preserves partial-update behavior", func(t *testing.T) {
		invalid := &fleet.InvalidArgumentError{}
		validateSSOProviderSettings(&incomingMissingMetadata, existing, invalid, false /* overwrite */)
		assert.False(t, invalid.HasErrors())
	})

	t.Run("GitOps overwrite rejects empty metadata", func(t *testing.T) {
		invalid := &fleet.InvalidArgumentError{}
		validateSSOProviderSettings(&incomingMissingMetadata, existing, invalid, true /* overwrite */)
		require.True(t, invalid.HasErrors())
		assert.Contains(t, invalid.Error(), "either metadata or metadata_url must be defined")
	})
}

func TestSSOValidationValidatesSchemaInMetadataURL(t *testing.T) {
	var schemas []string
	schemas = append(schemas, getURISchemas()...)
	schemas = append(schemas, "asdfaklsdfjalksdfja")

	for _, scheme := range schemas {
		actual := &fleet.InvalidArgumentError{}
		sut := fleet.AppConfig{
			SSOSettings: &fleet.SSOSettings{
				EnableSSO: true,
				SSOProviderSettings: fleet.SSOProviderSettings{
					EntityID:    "fleet",
					IDPName:     "onelogin",
					MetadataURL: fmt.Sprintf("%s://somehost", scheme),
				},
			},
		}

		validateSSOSettings(sut, &fleet.AppConfig{}, actual, &fleet.LicenseInfo{}, false)

		require.Equal(t, scheme == "http" || scheme == "https", !actual.HasErrors())
		require.Equal(t, scheme == "http" || scheme == "https", !strings.Contains(actual.Error(), "metadata_url"))
		require.Equal(t, scheme == "http" || scheme == "https", !strings.Contains(actual.Error(), "must be either https or http"))
	}
}

func TestJITProvisioning(t *testing.T) {
	config := fleet.AppConfig{
		SSOSettings: &fleet.SSOSettings{
			EnableSSO:             true,
			EnableJITProvisioning: true,
			SSOProviderSettings: fleet.SSOProviderSettings{
				EntityID:    "fleet",
				IDPName:     "onelogin",
				MetadataURL: "http://isser.metadata.com",
			},
		},
	}

	t.Run("doesn't allow to enable JIT provisioning without a premium license", func(t *testing.T) {
		invalid := &fleet.InvalidArgumentError{}
		validateSSOSettings(config, &fleet.AppConfig{}, invalid, &fleet.LicenseInfo{}, false)
		require.True(t, invalid.HasErrors())
		assert.Contains(t, invalid.Error(), "enable_jit_provisioning")
		assert.Contains(t, invalid.Error(), "missing or invalid license")
	})

	t.Run("allows JIT provisioning to be enabled with a premium license", func(t *testing.T) {
		invalid := &fleet.InvalidArgumentError{}
		validateSSOSettings(config, &fleet.AppConfig{}, invalid, &fleet.LicenseInfo{Tier: fleet.TierPremium}, false)
		require.False(t, invalid.HasErrors())
	})

	t.Run("doesn't care if JIT provisioning is set to false on free licenses", func(t *testing.T) {
		invalid := &fleet.InvalidArgumentError{}
		oldConfig := &fleet.AppConfig{
			SSOSettings: &fleet.SSOSettings{
				EnableJITProvisioning: false,
			},
		}
		config.SSOSettings.EnableJITProvisioning = false
		validateSSOSettings(config, oldConfig, invalid, &fleet.LicenseInfo{}, false)
		require.False(t, invalid.HasErrors())
	})
}

func TestAppConfigSecretsObfuscated(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil)

	// start a TLS server and use its URL as the server URL in the app config,
	// required by the CertificateChain service call.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{
			SMTPSettings: &fleet.SMTPSettings{
				SMTPPassword: "smtppassword",
			},
			Integrations: fleet.Integrations{
				Jira: []*fleet.JiraIntegration{
					{APIToken: "jiratoken"},
				},
				Zendesk: []*fleet.ZendeskIntegration{
					{APIToken: "zendesktoken"},
				},
				GoogleCalendar: []*fleet.GoogleCalendarIntegration{
					{ApiKey: fleet.GoogleCalendarApiKey{Values: map[string]string{
						"type":                         "service_account",
						"project_id":                   "test-project-123",
						"private_key_id":               "key-id-456",
						fleet.GoogleCalendarPrivateKey: "-----BEGIN PRIVATE KEY-----\nMIIE...\n-----END PRIVATE KEY-----",
						fleet.GoogleCalendarEmail:      "test@test-project.iam.gserviceaccount.com",
						"client_id":                    "123456789",
						"auth_uri":                     "https://accounts.google.com/o/oauth2/auth",
						"token_uri":                    "https://oauth2.googleapis.com/token",
						"auth_provider_x509_cert_url":  "https://www.googleapis.com/oauth2/v1/certs",
						"client_x509_cert_url":         "https://www.googleapis.com/robot/v1/metadata/x509/test",
						"universe_domain":              "googleapis.com",
					}}},
				},
				ServiceNow: &fleet.ServiceNowIntegration{URL: "https://example.service-now.com", APIKey: "servicenowkey"},
			},
		}, nil
	}

	testCases := []struct {
		name       string
		user       *fleet.User
		shouldFail bool
	}{
		{
			"global admin",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)},
			false,
		},
		{
			"global maintainer",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleMaintainer)},
			false,
		},
		{
			"global observer",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleObserver)},
			false,
		},
		{
			"global observer+",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleObserverPlus)},
			false,
		},
		{
			"global gitops",
			&fleet.User{GlobalRole: ptr.String(fleet.RoleGitOps)},
			false,
		},
		{
			"team admin",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleAdmin}}},
			false,
		},
		{
			"team maintainer",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleMaintainer}}},
			false,
		},
		{
			"team observer",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleObserver}}},
			false,
		},
		{
			"team observer+",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleObserverPlus}}},
			false,
		},
		{
			"team gitops",
			&fleet.User{Teams: []fleet.UserTeam{{Team: fleet.Team{ID: 1}, Role: fleet.RoleGitOps}}},
			false,
		},
		{
			"user without roles",
			&fleet.User{ID: 777},
			true,
		},
	}
	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			ctx := viewer.NewContext(ctx, viewer.Viewer{User: tt.user})

			ac, err := svc.AppConfigObfuscated(ctx)
			if tt.shouldFail {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				require.Equal(t, ac.SMTPSettings.SMTPPassword, fleet.MaskedPassword)
				require.Equal(t, ac.Integrations.Jira[0].APIToken, fleet.MaskedPassword)
				require.Equal(t, ac.Integrations.Zendesk[0].APIToken, fleet.MaskedPassword)
				// Verify Google Calendar API key is masked (will serialize to "********")
				require.True(t, ac.Integrations.GoogleCalendar[0].ApiKey.IsMasked())
				require.Equal(t, "https://example.service-now.com", ac.Integrations.ServiceNow.URL)
				require.Equal(t, fleet.MaskedPassword, ac.Integrations.ServiceNow.APIKey)
			}
		})
	}
}

// TestModifyAppConfigSMTPConfigured tests that disabling SMTP
// should set the SMTPConfigured field to false.
func TestModifyAppConfigSMTPConfigured(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil)

	// SMTP is initially enabled and configured.
	dsAppConfig := &fleet.AppConfig{
		OrgInfo: fleet.OrgInfo{
			OrgName: "Test",
		},
		ServerSettings: fleet.ServerSettings{
			ServerURL: "https://example.org",
		},
		SMTPSettings: &fleet.SMTPSettings{
			SMTPEnabled:    true,
			SMTPConfigured: true,
		},
	}

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return dsAppConfig, nil
	}
	ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
		*dsAppConfig = *conf
		return nil
	}

	ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error {
		return nil
	}

	ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
		return []*fleet.VPPTokenDB{}, nil
	}

	ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) {
		return []*fleet.ABMToken{}, nil
	}

	// Disable SMTP.
	newAppConfig := fleet.AppConfig{
		SMTPSettings: &fleet.SMTPSettings{
			SMTPEnabled:    false,
			SMTPConfigured: true,
		},
	}
	b, err := json.Marshal(newAppConfig.SMTPSettings) // marshaling appconfig sets all fields, resetting e.g. OrgName to empty
	require.NoError(t, err)
	b = []byte(`{"smtp_settings":` + string(b) + `}`)

	admin := &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})
	updatedAppConfig, err := svc.ModifyAppConfig(ctx, b, fleet.ApplySpecOptions{})
	require.NoError(t, err)

	// After disabling SMTP, the app config should be "not configured".
	require.False(t, updatedAppConfig.SMTPSettings.SMTPEnabled)
	require.False(t, updatedAppConfig.SMTPSettings.SMTPConfigured)
	require.False(t, dsAppConfig.SMTPSettings.SMTPEnabled)
	require.False(t, dsAppConfig.SMTPSettings.SMTPConfigured)
}

// TestAppConfigFleetDesktopSettings tests that Fleet Premium licensees can set Fleet Desktop custom settings and that
// Fleet Free licensees are restricted.
func TestModifyAppConfigFleetDesktopSettings(t *testing.T) {
	ds := new(mock.Store)

	admin := &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}

	testCases := []struct {
		name             string
		licenseTier      string
		initialSettings  fleet.FleetDesktopSettings
		newSettings      fleet.FleetDesktopSettings
		expectedSettings fleet.FleetDesktopSettings
		invalid          []map[string]string
	}{
		{
			name:             "modifying Desktop settings on Free Tier",
			licenseTier:      fleet.TierFree,
			initialSettings:  fleet.FleetDesktopSettings{},
			newSettings:      fleet.FleetDesktopSettings{TransparencyURL: "customURL", AlternativeBrowserHost: "something.com"},
			expectedSettings: fleet.FleetDesktopSettings{},
			invalid: []map[string]string{
				{"name": "transparency_url", "reason": "missing or invalid license"},
				{"name": "alternative_browser_host", "reason": "missing or invalid license"},
			},
		},
		{
			name:             "modifying Desktop settings on Premium Tier",
			licenseTier:      fleet.TierPremium,
			initialSettings:  fleet.FleetDesktopSettings{},
			newSettings:      fleet.FleetDesktopSettings{TransparencyURL: "customURL", AlternativeBrowserHost: "something.com"},
			expectedSettings: fleet.FleetDesktopSettings{TransparencyURL: "customURL", AlternativeBrowserHost: "something.com"},
		},
		{
			name:             "empty values on Free tier",
			licenseTier:      fleet.TierFree,
			initialSettings:  fleet.FleetDesktopSettings{},
			newSettings:      fleet.FleetDesktopSettings{},
			expectedSettings: fleet.FleetDesktopSettings{},
		},
		{
			name:             "empty values on Premium tier",
			licenseTier:      fleet.TierPremium,
			initialSettings:  fleet.FleetDesktopSettings{},
			newSettings:      fleet.FleetDesktopSettings{},
			expectedSettings: fleet.FleetDesktopSettings{},
		},
		{
			name:             "using invalid values",
			licenseTier:      fleet.TierPremium,
			initialSettings:  fleet.FleetDesktopSettings{},
			newSettings:      fleet.FleetDesktopSettings{TransparencyURL: "@:13.com", AlternativeBrowserHost: "@:12.com"},
			expectedSettings: fleet.FleetDesktopSettings{},
			invalid: []map[string]string{
				{"name": "transparency_url", "reason": "parse \"@:13.com\": first path segment in URL cannot contain colon"},
				{"name": "alternative_browser_host", "reason": "must be a valid hostname or IP address"},
			},
		},
		{
			name:             "enabling SSO on Free Tier",
			licenseTier:      fleet.TierFree,
			initialSettings:  fleet.FleetDesktopSettings{},
			newSettings:      fleet.FleetDesktopSettings{SSOEnabled: true},
			expectedSettings: fleet.FleetDesktopSettings{},
			invalid: []map[string]string{
				{"name": "sso_enabled", "reason": "missing or invalid license"},
			},
		},
	}

	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: tt.licenseTier}})
			ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})

			dsAppConfig := &fleet.AppConfig{
				OrgInfo: fleet.OrgInfo{
					OrgName: "Test",
				},
				ServerSettings: fleet.ServerSettings{
					ServerURL: "https://example.org",
				},
				FleetDesktop: tt.initialSettings,
			}

			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return dsAppConfig, nil
			}
			ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
				*dsAppConfig = *conf
				return nil
			}

			ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error {
				return nil
			}
			ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
				return []*fleet.VPPTokenDB{}, nil
			}
			ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) {
				return []*fleet.ABMToken{}, nil
			}

			ac, err := svc.AppConfigObfuscated(ctx)
			require.NoError(t, err)
			require.Equal(t, tt.initialSettings.TransparencyURL, ac.FleetDesktop.TransparencyURL)
			require.Equal(t, tt.initialSettings.AlternativeBrowserHost, ac.FleetDesktop.AlternativeBrowserHost)

			raw, err := json.Marshal(tt.newSettings)
			require.NoError(t, err)
			raw = []byte(`{"fleet_desktop":` + string(raw) + `}`)
			modified, err := svc.ModifyAppConfig(ctx, raw, fleet.ApplySpecOptions{})

			if len(tt.invalid) != 0 {
				var invalid *fleet.InvalidArgumentError
				ok := errors.As(err, &invalid)
				require.True(t, ok)
				require.Equal(t, tt.invalid, invalid.Invalid())
			}
			if modified != nil {
				require.Equal(t, tt.expectedSettings.TransparencyURL, modified.FleetDesktop.TransparencyURL)
				require.Equal(t, tt.expectedSettings.AlternativeBrowserHost, modified.FleetDesktop.AlternativeBrowserHost)
				require.Equal(t, tt.expectedSettings.SSOEnabled, modified.FleetDesktop.SSOEnabled)

				ac, err = svc.AppConfigObfuscated(ctx)
				require.NoError(t, err)
				require.Equal(t, tt.expectedSettings.TransparencyURL, ac.FleetDesktop.TransparencyURL)
				require.Equal(t, tt.expectedSettings.AlternativeBrowserHost, ac.FleetDesktop.AlternativeBrowserHost)
				require.Equal(t, tt.expectedSettings.SSOEnabled, ac.FleetDesktop.SSOEnabled)
			}

			expectedURL := fleet.DefaultTransparencyURL
			expectedSecureframeURL := fleet.SecureframeTransparencyURL
			if tt.expectedSettings.TransparencyURL != "" {
				expectedURL = tt.expectedSettings.TransparencyURL
				expectedSecureframeURL = tt.expectedSettings.TransparencyURL
			}

			transparencyURL, err := svc.GetTransparencyURL(ctx)
			require.NoError(t, err)
			require.Equal(t, expectedURL, transparencyURL)

			cfg := config.TestConfig()
			cfg.Partnerships.EnableSecureframe = true
			svc, ctx = newTestServiceWithConfig(t, ds, cfg, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: tt.licenseTier}})
			ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})
			transparencyURL, err = svc.GetTransparencyURL(ctx)
			require.NoError(t, err)
			require.Equal(t, expectedSecureframeURL, transparencyURL)
		})
	}
}

func TestModifyAppConfigFleetDesktopSSOActivities(t *testing.T) {
	admin := &fleet.User{GlobalRole: new(fleet.RoleAdmin)}
	configuredIdP := fleet.MDMEndUserAuthentication{SSOProviderSettings: fleet.SSOProviderSettings{
		IDPName:     "Test IdP",
		EntityID:    "https://idp.example.com/entity",
		MetadataURL: "https://idp.example.com/metadata",
	}}

	newSvc := func(t *testing.T, licenseTier string, initialSSOEnabled bool, initialIdP fleet.MDMEndUserAuthentication) (
		fleet.Service, context.Context, *fleet.AppConfig, *[]string,
	) {
		ds := new(mock.Store)
		dsAppConfig := &fleet.AppConfig{
			OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
			ServerSettings: fleet.ServerSettings{ServerURL: "https://example.org"},
			FleetDesktop:   fleet.FleetDesktopSettings{SSOEnabled: initialSSOEnabled},
		}
		dsAppConfig.MDM.EndUserAuthentication = initialIdP

		// AppConfigFunc must return a fresh copy each call: ModifyAppConfig
		// mutates the struct it reads in place while validating, even on
		// requests that ultimately fail, so returning the same pointer would
		// leak those in-progress mutations into dsAppConfig on error paths.
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) { return dsAppConfig.Copy(), nil }
		ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
			*dsAppConfig = *conf
			return nil
		}
		ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error { return nil }
		ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) { return []*fleet.VPPTokenDB{}, nil }
		ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) { return []*fleet.ABMToken{}, nil }
		ds.TeamIDsWithSetupExperienceIdPEnabledFunc = func(ctx context.Context) ([]uint, error) { return nil, nil }
		// Changing MDM.EndUserAuthentication triggers a DEP profile re-sync job.
		ds.NewJobFunc = func(ctx context.Context, job *fleet.Job) (*fleet.Job, error) { return job, nil }

		opts := &TestServerOpts{License: &fleet.LicenseInfo{Tier: licenseTier}}
		svc, ctx := newTestService(t, ds, nil, nil, opts)
		ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})

		var firedActivities []string
		opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, act activity_api.ActivityDetails) error {
			firedActivities = append(firedActivities, act.ActivityName())
			return nil
		}

		return svc, ctx, dsAppConfig, &firedActivities
	}

	t.Run("premium enabling SSO and IdP in the same payload succeeds", func(t *testing.T) {
		svc, ctx, dsAppConfig, firedActivities := newSvc(t, fleet.TierPremium, false, fleet.MDMEndUserAuthentication{})

		raw, err := json.Marshal(map[string]any{
			"fleet_desktop": fleet.FleetDesktopSettings{SSOEnabled: true},
			"mdm":           map[string]any{"end_user_authentication": configuredIdP},
		})
		require.NoError(t, err)
		modified, err := svc.ModifyAppConfig(ctx, raw, fleet.ApplySpecOptions{})
		require.NoError(t, err)
		require.True(t, modified.FleetDesktop.SSOEnabled)
		require.True(t, dsAppConfig.FleetDesktop.SSOEnabled)
		require.Equal(t, []string{fleet.ActivityTypeEnabledSSOFleetDesktop{}.ActivityName()}, *firedActivities)
	})

	t.Run("disabling SSO fires the disabled activity", func(t *testing.T) {
		svc, ctx, dsAppConfig, firedActivities := newSvc(t, fleet.TierPremium, true, configuredIdP)

		raw := []byte(`{"fleet_desktop":{"sso_enabled":false}}`)
		modified, err := svc.ModifyAppConfig(ctx, raw, fleet.ApplySpecOptions{})
		require.NoError(t, err)
		require.False(t, modified.FleetDesktop.SSOEnabled)
		require.False(t, dsAppConfig.FleetDesktop.SSOEnabled)
		require.Equal(t, []string{fleet.ActivityTypeDisabledSSOFleetDesktop{}.ActivityName()}, *firedActivities)
	})

	t.Run("reasserting the same value fires no activity", func(t *testing.T) {
		svc, ctx, dsAppConfig, firedActivities := newSvc(t, fleet.TierPremium, true, configuredIdP)

		raw := []byte(`{"fleet_desktop":{"sso_enabled":true}}`)
		modified, err := svc.ModifyAppConfig(ctx, raw, fleet.ApplySpecOptions{})
		require.NoError(t, err)
		require.True(t, modified.FleetDesktop.SSOEnabled)
		require.True(t, dsAppConfig.FleetDesktop.SSOEnabled)
		require.Empty(t, *firedActivities)
	})

	t.Run("free tier downgrade resets the stored value and fires the disabled activity", func(t *testing.T) {
		svc, ctx, dsAppConfig, firedActivities := newSvc(t, fleet.TierFree, true, configuredIdP)

		raw := []byte(`{"org_info":{"org_name":"Renamed"}}`)
		modified, err := svc.ModifyAppConfig(ctx, raw, fleet.ApplySpecOptions{})
		require.NoError(t, err)
		require.False(t, modified.FleetDesktop.SSOEnabled)
		require.False(t, dsAppConfig.FleetDesktop.SSOEnabled)
		require.Equal(t, "Renamed", dsAppConfig.OrgInfo.OrgName)
		require.Equal(t, []string{fleet.ActivityTypeDisabledSSOFleetDesktop{}.ActivityName()}, *firedActivities)
	})

	t.Run("gitops omitting sso_enabled turns it off", func(t *testing.T) {
		svc, ctx, dsAppConfig, firedActivities := newSvc(t, fleet.TierPremium, true, configuredIdP)
		dsAppConfig.FleetDesktop.TransparencyURL = "https://kept.example.com"

		raw := []byte(`{"org_info":{"org_name":"Test"}}`)
		modified, err := svc.ModifyAppConfig(ctx, raw, fleet.ApplySpecOptions{Overwrite: true})
		require.NoError(t, err)
		require.False(t, modified.FleetDesktop.SSOEnabled)
		require.False(t, dsAppConfig.FleetDesktop.SSOEnabled)
		// Overwrite also replaces Features, which emits its own activities here,
		// so assert on the SSO ones rather than the whole list.
		require.Contains(t, *firedActivities, fleet.ActivityTypeDisabledSSOFleetDesktop{}.ActivityName())
		require.NotContains(t, *firedActivities, fleet.ActivityTypeEnabledSSOFleetDesktop{}.ActivityName())
		// The reset is scoped to sso_enabled: siblings still preserve on omit.
		require.Equal(t, "https://kept.example.com", dsAppConfig.FleetDesktop.TransparencyURL)
	})

	t.Run("free tier reset fires no activity when already disabled", func(t *testing.T) {
		svc, ctx, dsAppConfig, firedActivities := newSvc(t, fleet.TierFree, false, fleet.MDMEndUserAuthentication{})

		raw := []byte(`{"org_info":{"org_name":"Renamed"}}`)
		_, err := svc.ModifyAppConfig(ctx, raw, fleet.ApplySpecOptions{})
		require.NoError(t, err)
		require.False(t, dsAppConfig.FleetDesktop.SSOEnabled)
		require.Empty(t, *firedActivities)
	})
}

func TestModifyAppConfigEnableProfileValidation(t *testing.T) {
	admin := &fleet.User{GlobalRole: new(fleet.RoleAdmin)}

	newSvc := func(t *testing.T, initial bool) (fleet.Service, context.Context, *fleet.AppConfig) {
		ds := new(mock.Store)
		dsAppConfig := &fleet.AppConfig{
			OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
			ServerSettings: fleet.ServerSettings{ServerURL: "https://example.org"},
		}
		dsAppConfig.MDM.EnableProfileValidation = initial
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) { return dsAppConfig.Copy(), nil }
		ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
			*dsAppConfig = *conf
			return nil
		}
		ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) { return []*fleet.VPPTokenDB{}, nil }
		ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) { return []*fleet.ABMToken{}, nil }

		opts := &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}}
		svc, ctx := newTestService(t, ds, nil, nil, opts)
		opts.ActivityMock.NewActivityFunc = func(context.Context, *activity_api.User, activity_api.ActivityDetails) error { return nil }
		return svc, viewer.NewContext(ctx, viewer.Viewer{User: admin}), dsAppConfig
	}

	cases := []struct {
		name      string
		initial   bool
		body      string
		overwrite bool
		want      bool
	}{
		{"patch false persists", true, `{"mdm":{"enable_profile_validation":false}}`, false, false},
		{"patch without key keeps false", false, `{"org_info":{"org_name":"Renamed"}}`, false, false},
		{"overwrite without key sets true", false, `{"org_info":{"org_name":"Renamed"}}`, true, true},
		{"overwrite without mdm keeps true", true, `{"org_info":{"org_name":"Renamed"}}`, true, true},
		{"overwrite false sets false", true, `{"mdm":{"enable_profile_validation":false}}`, true, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc, ctx, dsAppConfig := newSvc(t, c.initial)
			modified, err := svc.ModifyAppConfig(ctx, []byte(c.body), fleet.ApplySpecOptions{Overwrite: c.overwrite})
			require.NoError(t, err)
			require.Equal(t, c.want, modified.MDM.EnableProfileValidation)
			require.Equal(t, c.want, dsAppConfig.MDM.EnableProfileValidation)
		})
	}
}

// TestModifyAppConfigHostNameTemplateDowngrade verifies that a host name
// template stored while premium is cleared on a Free-tier ModifyAppConfig (so
// the cron, which enforces on MDM.EnabledAndConfigured rather than the license,
// stops applying it) and preserved on Premium.
func TestModifyAppConfigHostNameTemplateDowngrade(t *testing.T) {
	admin := &fleet.User{GlobalRole: new(fleet.RoleAdmin)}

	for _, tt := range []struct {
		name        string
		licenseTier string
		expected    string
	}{
		{"cleared on Free", fleet.TierFree, ""},
		{"preserved on Premium", fleet.TierPremium, "iPad $FLEET_VAR_HOST_HARDWARE_SERIAL"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ds := new(mock.Store)
			svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: tt.licenseTier}})
			ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})

			dsAppConfig := &fleet.AppConfig{
				OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
				ServerSettings: fleet.ServerSettings{ServerURL: "https://example.org"},
			}
			// Seed a template as though it had been set while premium.
			dsAppConfig.MDM.HostNameTemplate = optjson.SetString("iPad $FLEET_VAR_HOST_HARDWARE_SERIAL")

			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) { return dsAppConfig, nil }
			ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
				*dsAppConfig = *conf
				return nil
			}
			ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error { return nil }
			ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) { return []*fleet.VPPTokenDB{}, nil }
			ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) { return []*fleet.ABMToken{}, nil }

			// A benign change that doesn't touch the template: the downgrade reset,
			// not validation, is what clears it.
			modified, err := svc.ModifyAppConfig(ctx, []byte(`{"org_info": {"org_name": "Test2"}}`), fleet.ApplySpecOptions{})
			require.NoError(t, err)
			require.Equal(t, tt.expected, modified.MDM.HostNameTemplate.Value)
			require.Equal(t, tt.expected, dsAppConfig.MDM.HostNameTemplate.Value)
		})
	}
}

// TestModifyAppConfigHostNameTemplateSecretErrors verifies that when the "No team"
// host name template references a secret variable, a missing secret is reported as
// invalid input (422) while a datastore failure propagates as a server error rather
// than being misclassified as invalid input.
func TestModifyAppConfigHostNameTemplateSecretErrors(t *testing.T) {
	admin := &fleet.User{GlobalRole: new(fleet.RoleAdmin)}

	newSvc := func(t *testing.T, validateErr error) (fleet.Service, context.Context, *mock.Store) {
		ds := new(mock.Store)
		svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}})
		ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})

		dsAppConfig := &fleet.AppConfig{
			OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
			ServerSettings: fleet.ServerSettings{ServerURL: "https://example.org"},
		}
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) { return dsAppConfig, nil }
		ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error { *dsAppConfig = *conf; return nil }
		ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error { return nil }
		ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) { return []*fleet.VPPTokenDB{}, nil }
		ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) { return []*fleet.ABMToken{}, nil }
		ds.ValidateEmbeddedSecretsFunc = func(ctx context.Context, documents []string) error { return validateErr }
		return svc, ctx, ds
	}

	// A change to a template that references a secret, so validation runs.
	body := []byte(`{"mdm":{"name_template":"WS-$FLEET_SECRET_TOKEN"}}`)

	t.Run("missing secret is invalid input (422)", func(t *testing.T) {
		svc, ctx, ds := newSvc(t, &fleet.MissingSecretsError{MissingSecrets: []string{"TOKEN"}})
		_, err := svc.ModifyAppConfig(ctx, body, fleet.ApplySpecOptions{})
		require.Error(t, err)
		var argErr *fleet.InvalidArgumentError
		require.ErrorAs(t, err, &argErr)
		require.False(t, ds.SaveAppConfigFuncInvoked)
	})

	t.Run("datastore error propagates as a server error, not 422", func(t *testing.T) {
		svc, ctx, ds := newSvc(t, errors.New("database is down"))
		_, err := svc.ModifyAppConfig(ctx, body, fleet.ApplySpecOptions{})
		require.Error(t, err)
		var argErr *fleet.InvalidArgumentError
		require.NotErrorAs(t, err, &argErr, "a datastore error must not be reported as invalid input")
		require.False(t, ds.SaveAppConfigFuncInvoked)
	})
}

// TestTransparencyURLDowngradeLicense tests scenarios where a transparency url value has previously
// been stored (for example, if a licensee downgraded without manually resetting the transparency url)
func TestTransparencyURLDowngradeLicense(t *testing.T) {
	ds := new(mock.Store)

	admin := &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}

	cfg := config.TestConfig()
	svc, ctx := newTestServiceWithConfig(t, ds, cfg, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: "free"}})
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})

	dsAppConfig := &fleet.AppConfig{
		OrgInfo: fleet.OrgInfo{
			OrgName: "Test",
		},
		ServerSettings: fleet.ServerSettings{
			ServerURL: "https://example.org",
		},
		FleetDesktop: fleet.FleetDesktopSettings{TransparencyURL: "https://example.com/transparency"},
	}

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return dsAppConfig, nil
	}

	ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
		*dsAppConfig = *conf
		return nil
	}

	ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error {
		return nil
	}

	ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
		return []*fleet.VPPTokenDB{}, nil
	}

	ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) {
		return []*fleet.ABMToken{}, nil
	}

	ac, err := svc.AppConfigObfuscated(ctx)
	require.NoError(t, err)
	require.Equal(t, "https://example.com/transparency", ac.FleetDesktop.TransparencyURL)

	// delivered URL should be the default one
	transparencyUrl, err := svc.GetTransparencyURL(ctx)
	require.NoError(t, err)
	require.Equal(t, fleet.DefaultTransparencyURL, transparencyUrl)

	// delivered URL should be the Secureframe one if we have that config value set
	cfg.Partnerships.EnableSecureframe = true
	svc, ctx = newTestServiceWithConfig(t, ds, cfg, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: "free"}})
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})
	transparencyUrl, err = svc.GetTransparencyURL(ctx)
	require.NoError(t, err)
	require.Equal(t, fleet.SecureframeTransparencyURL, transparencyUrl)

	// setting transparency url fails
	raw, err := json.Marshal(fleet.FleetDesktopSettings{TransparencyURL: "https://f1337.com/transparency"})
	require.NoError(t, err)
	raw = []byte(`{"fleet_desktop":` + string(raw) + `}`)
	_, err = svc.ModifyAppConfig(ctx, raw, fleet.ApplySpecOptions{})
	require.Error(t, err)
	require.ErrorContains(t, err, "missing or invalid license")

	// setting unrelated config value does not fail and resets transparency url to ""
	raw, err = json.Marshal(fleet.OrgInfo{OrgName: "f1337"})
	require.NoError(t, err)
	raw = []byte(`{"org_info":` + string(raw) + `}`)
	modified, err := svc.ModifyAppConfig(ctx, raw, fleet.ApplySpecOptions{})
	require.NoError(t, err)
	require.NotNil(t, modified)
	require.Equal(t, "", modified.FleetDesktop.TransparencyURL)
	ac, err = svc.AppConfigObfuscated(ctx)
	require.NoError(t, err)
	require.Equal(t, "f1337", ac.OrgInfo.OrgName)
	require.Equal(t, "", ac.FleetDesktop.TransparencyURL)
}

func TestMDMConfig(t *testing.T) {
	ds := new(mock.Store)
	depStorage := new(nanodep_mock.Storage)

	admin := &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}

	depSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		switch r.URL.Path {
		case "/session":
			_, _ = w.Write([]byte(`{"auth_session_token": "xyz"}`))
		case "/profile":
			_, _ = w.Write([]byte(`{"profile_uuid": "xyz"}`))
		}
	}))
	t.Cleanup(depSrv.Close)

	defaultMDMAppConfig := func(changes ...func(*fleet.MDM)) fleet.MDM {
		mdm := fleet.MDM{
			HostNameTemplate: optjson.String{Set: true},
			AppleAccountProvisioning: fleet.AppleAccountProvisioning{
				OAuthIdPTokenURL: optjson.String{Set: true},
				OAuthIdPClientID: optjson.String{Set: true},
			},
			AppleBusinessManager: optjson.Slice[fleet.MDMAppleABMAssignmentInfo]{Set: true, Value: []fleet.MDMAppleABMAssignmentInfo{}},
			MacOSSetup: fleet.MacOSSetup{
				EnableReleaseDeviceManually:      optjson.SetBool(false),
				EnableManagedLocalAccount:        optjson.SetBool(false),
				EndUserLocalAccountType:          optjson.SetString("admin"),
				LockEndUserInfo:                  optjson.SetBool(false),
				Software:                         optjson.Slice[*fleet.MacOSSetupSoftware]{Set: true, Value: []*fleet.MacOSSetupSoftware{}},
				ManualAgentInstall:               optjson.Bool{Set: true},
				EnableManagedLocalAccountWindows: optjson.SetBool(false),
			},
			MacOSUpdates:   fleet.AppleOSUpdateSettings{MinimumVersion: optjson.String{Set: true}, Deadline: optjson.String{Set: true}, DeadlineDays: optjson.Int{Set: true}, UpdateNewHosts: optjson.Bool{Set: true}},
			IOSUpdates:     fleet.AppleOSUpdateSettings{MinimumVersion: optjson.String{Set: true}, Deadline: optjson.String{Set: true}, DeadlineDays: optjson.Int{Set: true}},
			IPadOSUpdates:  fleet.AppleOSUpdateSettings{MinimumVersion: optjson.String{Set: true}, Deadline: optjson.String{Set: true}, DeadlineDays: optjson.Int{Set: true}},
			TvOSUpdates:    fleet.AppleOSUpdateSettings{MinimumVersion: optjson.String{Set: true}, Deadline: optjson.String{Set: true}, DeadlineDays: optjson.Int{Set: true}},
			WindowsUpdates: fleet.WindowsUpdates{DeadlineDays: optjson.Int{Set: true}, GracePeriodDays: optjson.Int{Set: true}},
			WindowsSettings: fleet.WindowsSettings{
				RequireBitLockerPIN: optjson.Bool{Set: true},
			},
			AndroidSettings: fleet.AndroidSettings{
				Certificates: optjson.Slice[fleet.CertificateTemplateSpec]{Set: true, Value: []fleet.CertificateTemplateSpec{}},
			},
			RequireBitLockerPIN:        optjson.Bool{Set: true, Value: false},
			EnableRecoveryLockPassword: optjson.Bool{Set: true, Value: false},
			WindowsEntraTenantIDs:      optjson.Slice[string]{Set: true, Value: []string{}},
			WindowsEntraClientIDs:      optjson.Slice[string]{Set: true, Value: []string{}},
		}

		for _, change := range changes {
			change(&mdm)
		}
		return mdm
	}

	const licenseErr = "missing or invalid license"
	const notFoundErr = "doesn't exist"
	abm := func(team string) optjson.Slice[fleet.MDMAppleABMAssignmentInfo] {
		return optjson.SetSlice([]fleet.MDMAppleABMAssignmentInfo{{OrganizationName: "abm-org", Default: true, MacOSTeam: team}})
	}
	testCases := []struct {
		name          string
		licenseTier   string
		oldMDM        fleet.MDM
		newMDM        fleet.MDM
		expectedMDM   fleet.MDM
		expectedError string
		findTeam      bool
		// hasBootstrapPackage is whether the no team bootstrap package was uploaded (e.g. via the UI)
		hasBootstrapPackage bool
	}{
		{
			name:        "nochange",
			licenseTier: "free",
			expectedMDM: defaultMDMAppConfig(),
		},
		{
			name:          "newDefaultTeamNoLicense",
			licenseTier:   "free",
			newMDM:        fleet.MDM{AppleBusinessManager: abm("foobar")},
			expectedError: licenseErr,
		},
		{
			name:          "notFoundNew",
			licenseTier:   "premium",
			newMDM:        fleet.MDM{AppleBusinessManager: abm("foobar")},
			expectedError: notFoundErr,
		},
		{
			name:          "notFoundEdit",
			licenseTier:   "premium",
			oldMDM:        fleet.MDM{AppleBusinessManager: abm("foobar")},
			newMDM:        fleet.MDM{AppleBusinessManager: abm("bar")},
			expectedError: notFoundErr,
		},
		{
			name:        "foundNew",
			licenseTier: "premium",
			findTeam:    true,
			newMDM:      fleet.MDM{AppleBusinessManager: abm("foobar")},
			expectedMDM: defaultMDMAppConfig(func(m *fleet.MDM) {
				m.AppleBusinessManager = abm("foobar")
			}),
		},
		{
			name:        "foundEdit",
			licenseTier: "premium",
			findTeam:    true,
			oldMDM:      fleet.MDM{AppleBusinessManager: abm("bar")},
			newMDM:      fleet.MDM{AppleBusinessManager: abm("foobar")},
			expectedMDM: defaultMDMAppConfig(func(m *fleet.MDM) {
				m.AppleBusinessManager = abm("foobar")
			}),
		},
		{
			// A lapsed-premium instance can still have "latest" stored, so editing
			// only deadline_days must hit the license gate like any other OS update
			// change would.
			name:        "deadlineDaysFree",
			licenseTier: "free",
			oldMDM: fleet.MDM{MacOSUpdates: fleet.AppleOSUpdateSettings{
				MinimumVersion: optjson.SetString(fleet.AppleOSUpdateLatestVersion),
				DeadlineDays:   optjson.SetInt(14),
			}},
			newMDM: fleet.MDM{MacOSUpdates: fleet.AppleOSUpdateSettings{
				MinimumVersion: optjson.SetString(fleet.AppleOSUpdateLatestVersion),
				DeadlineDays:   optjson.SetInt(21),
			}},
			expectedError: "macos_updates.minimum_version " + licenseErr,
		},
		{
			// The license gate is shared by the three Apple platforms, so the
			// reported field has to follow the one that changed.
			name:        "deadlineDaysFreeIOS",
			licenseTier: "free",
			oldMDM: fleet.MDM{IOSUpdates: fleet.AppleOSUpdateSettings{
				MinimumVersion: optjson.SetString(fleet.AppleOSUpdateLatestVersion),
				DeadlineDays:   optjson.SetInt(14),
			}},
			newMDM: fleet.MDM{IOSUpdates: fleet.AppleOSUpdateSettings{
				MinimumVersion: optjson.SetString(fleet.AppleOSUpdateLatestVersion),
				DeadlineDays:   optjson.SetInt(21),
			}},
			expectedError: "ios_updates.minimum_version " + licenseErr,
		},
		{
			name:        "deadlineDaysFreeIPadOS",
			licenseTier: "free",
			oldMDM: fleet.MDM{IPadOSUpdates: fleet.AppleOSUpdateSettings{
				MinimumVersion: optjson.SetString(fleet.AppleOSUpdateLatestVersion),
				DeadlineDays:   optjson.SetInt(14),
			}},
			newMDM: fleet.MDM{IPadOSUpdates: fleet.AppleOSUpdateSettings{
				MinimumVersion: optjson.SetString(fleet.AppleOSUpdateLatestVersion),
				DeadlineDays:   optjson.SetInt(21),
			}},
			expectedError: "ipados_updates.minimum_version " + licenseErr,
		},
		{
			name:          "ssoFree",
			licenseTier:   "free",
			findTeam:      true,
			newMDM:        fleet.MDM{EndUserAuthentication: fleet.MDMEndUserAuthentication{SSOProviderSettings: fleet.SSOProviderSettings{EntityID: "foo"}}},
			expectedError: licenseErr,
		},
		{
			name:        "ssoFreeNoChanges",
			licenseTier: "free",
			findTeam:    true,
			newMDM:      fleet.MDM{EndUserAuthentication: fleet.MDMEndUserAuthentication{SSOProviderSettings: fleet.SSOProviderSettings{EntityID: "foo"}}},
			oldMDM:      fleet.MDM{EndUserAuthentication: fleet.MDMEndUserAuthentication{SSOProviderSettings: fleet.SSOProviderSettings{EntityID: "foo"}}},
			expectedMDM: defaultMDMAppConfig(func(m *fleet.MDM) {
				m.EndUserAuthentication.SSOProviderSettings = fleet.SSOProviderSettings{EntityID: "foo"}
			}),
		},
		{
			name:        "ssoAllFields",
			licenseTier: "premium",
			findTeam:    true,
			newMDM: fleet.MDM{EndUserAuthentication: fleet.MDMEndUserAuthentication{SSOProviderSettings: fleet.SSOProviderSettings{
				EntityID:    "fleet",
				MetadataURL: "http://isser.metadata.com",
				IDPName:     "onelogin",
			}}},
			expectedMDM: defaultMDMAppConfig(func(m *fleet.MDM) {
				m.EndUserAuthentication.SSOProviderSettings = fleet.SSOProviderSettings{
					EntityID:    "fleet",
					MetadataURL: "http://isser.metadata.com",
					IDPName:     "onelogin",
				}
			}),
		},
		{
			name:        "ssoShortEntityID",
			licenseTier: "premium",
			findTeam:    true,
			newMDM: fleet.MDM{EndUserAuthentication: fleet.MDMEndUserAuthentication{SSOProviderSettings: fleet.SSOProviderSettings{
				EntityID:    "f",
				MetadataURL: "http://isser.metadata.com",
				IDPName:     "onelogin",
			}}},
			expectedMDM: defaultMDMAppConfig(func(m *fleet.MDM) {
				m.EndUserAuthentication.SSOProviderSettings = fleet.SSOProviderSettings{
					EntityID:    "f",
					MetadataURL: "http://isser.metadata.com",
					IDPName:     "onelogin",
				}
			}),
		},
		{
			name:        "ssoMissingMetadata",
			licenseTier: "premium",
			findTeam:    true,
			newMDM: fleet.MDM{EndUserAuthentication: fleet.MDMEndUserAuthentication{SSOProviderSettings: fleet.SSOProviderSettings{
				EntityID: "fleet",
				IDPName:  "onelogin",
			}}},
			expectedError: "either metadata or metadata_url must be defined",
		},
		{
			name:        "ssoMultiMetadata",
			licenseTier: "premium",
			findTeam:    true,
			newMDM: fleet.MDM{EndUserAuthentication: fleet.MDMEndUserAuthentication{SSOProviderSettings: fleet.SSOProviderSettings{
				EntityID:    "fleet",
				Metadata:    "not-empty",
				MetadataURL: "not-empty",
				IDPName:     "onelogin",
			}}},
			expectedError: "invalid URI for request",
		},
		{
			name:        "ssoIdPName",
			licenseTier: "premium",
			findTeam:    true,
			newMDM: fleet.MDM{EndUserAuthentication: fleet.MDMEndUserAuthentication{SSOProviderSettings: fleet.SSOProviderSettings{
				EntityID: "fleet",
				Metadata: "not-empty",
			}}},
			expectedError: "idp_name required",
		},
		{
			// regression: the whole-struct marshal sends explicit null for
			// every unset optjson field; nulls must keep the stored values
			// even when the per-platform settings are mixed (the unmarshal
			// gap-fill must not clobber them with the flat/AND value)
			name:        "nullsKeepMixedDiskEncryptionState",
			licenseTier: "premium",
			oldMDM: fleet.MDM{
				EnableDiskEncryption: optjson.SetBool(false),
				MacOSSettings: fleet.MacOSSettings{
					EnableDiskEncryption:          optjson.SetBool(true),
					EnableEscrowDiskEncryptionKey: optjson.SetBool(true),
				},
				WindowsSettings: fleet.WindowsSettings{
					EnableDiskEncryption: optjson.SetBool(false),
				},
				LinuxSettings: fleet.LinuxSettings{
					EnableEscrowDiskEncryptionKey: optjson.SetBool(false),
				},
			},
			newMDM: fleet.MDM{},
			expectedMDM: defaultMDMAppConfig(func(m *fleet.MDM) {
				m.EnableDiskEncryption = optjson.SetBool(false)
				m.MacOSSettings.EnableDiskEncryption = optjson.SetBool(true)
				m.MacOSSettings.EnableEscrowDiskEncryptionKey = optjson.SetBool(true)
				m.WindowsSettings.EnableDiskEncryption = optjson.SetBool(false)
				m.LinuxSettings.EnableEscrowDiskEncryptionKey = optjson.SetBool(false)
			}),
		},
		{
			name:        "disableDiskEncryption",
			licenseTier: "premium",
			newMDM: fleet.MDM{
				EnableDiskEncryption: optjson.SetBool(false),
			},
			expectedMDM: defaultMDMAppConfig(func(m *fleet.MDM) {
				// the deprecated flat toggle fans out to every per-platform setting
				m.EnableDiskEncryption = optjson.SetBool(false)
				m.MacOSSettings.EnableDiskEncryption = optjson.SetBool(false)
				m.MacOSSettings.EnableEscrowDiskEncryptionKey = optjson.SetBool(false)
				m.WindowsSettings.EnableDiskEncryption = optjson.SetBool(false)
				m.LinuxSettings.EnableEscrowDiskEncryptionKey = optjson.SetBool(false)
			}),
		},
		{
			name:        "try to disable disk encryption with TPM PIN enabled",
			licenseTier: "premium",
			// validateMDM sees the merged config, where a flat toggle write has
			// already fanned out to the per-platform fields
			oldMDM: fleet.MDM{
				EnableDiskEncryption: optjson.SetBool(true),
				WindowsSettings:      fleet.WindowsSettings{EnableDiskEncryption: optjson.SetBool(true)},
				RequireBitLockerPIN:  optjson.SetBool(true),
			},
			newMDM: fleet.MDM{
				EnableDiskEncryption: optjson.SetBool(false),
				WindowsSettings:      fleet.WindowsSettings{EnableDiskEncryption: optjson.SetBool(false)},
				RequireBitLockerPIN:  optjson.SetBool(true),
			},
			expectedError: fleet.CantDisableDiskEncryptionIfPINRequiredErrMsg,
		},
		{
			name:        "try to enable disk encryption with TPM PIN enabled",
			licenseTier: "premium",
			oldMDM: fleet.MDM{
				EnableDiskEncryption: optjson.SetBool(false),
				RequireBitLockerPIN:  optjson.SetBool(false),
			},
			newMDM: fleet.MDM{
				EnableDiskEncryption: optjson.SetBool(false),
				RequireBitLockerPIN:  optjson.SetBool(true),
			},
			expectedError: fleet.CantEnablePINRequiredIfDiskEncryptionEnabled,
		},
		{
			name:        "try to disable disk encryption with TPM PIN enabled when disk encryption prev enabled",
			licenseTier: "premium",
			oldMDM: fleet.MDM{
				EnableDiskEncryption: optjson.SetBool(true),
				WindowsSettings:      fleet.WindowsSettings{EnableDiskEncryption: optjson.SetBool(true)},
				RequireBitLockerPIN:  optjson.SetBool(false),
			},
			newMDM: fleet.MDM{
				EnableDiskEncryption: optjson.SetBool(false),
				WindowsSettings:      fleet.WindowsSettings{EnableDiskEncryption: optjson.SetBool(false)},
				RequireBitLockerPIN:  optjson.SetBool(true),
			},
			expectedError: fleet.CantDisableDiskEncryptionIfPINRequiredErrMsg,
		},
		{
			name:        "macos_manual_agent_install enabled without bootstrap package",
			licenseTier: "premium",
			oldMDM: fleet.MDM{
				MacOSSetup: fleet.MacOSSetup{
					ManualAgentInstall: optjson.SetBool(false),
				},
			},
			newMDM: fleet.MDM{
				MacOSSetup: fleet.MacOSSetup{
					ManualAgentInstall: optjson.SetBool(true),
				},
			},
			expectedError: "setup_experience.macos_manual_agent_install Couldn't enable macos_manual_agent_install. To use this option, first specify a bootstrap package.",
		},
		{
			name:        "bootstrap package for manual enrollment enabled without bootstrap package",
			licenseTier: "premium",
			oldMDM:      fleet.MDM{EnabledAndConfigured: true},
			newMDM: fleet.MDM{
				EnabledAndConfigured: true,
				MacOSSetup:           fleet.MacOSSetup{MacOSEnableBootstrapPackageDuringManualEnrollment: true},
			},
			expectedError: "setup_experience.macos_enable_bootstrap_package_during_manual_enrollment Couldn't enable macos_enable_bootstrap_package_during_manual_enrollment. To use this option, first specify a bootstrap package.",
		},
		{
			name:                "bootstrap package settings enabled with a bootstrap package uploaded via the UI",
			licenseTier:         "premium",
			hasBootstrapPackage: true,
			oldMDM:              fleet.MDM{EnabledAndConfigured: true},
			newMDM: fleet.MDM{
				EnabledAndConfigured: true,
				MacOSSetup: fleet.MacOSSetup{
					MacOSEnableBootstrapPackageDuringManualEnrollment: true,
					MacOSEnableBootstrapPackageDuringMigration:        true,
				},
			},
			expectedMDM: defaultMDMAppConfig(func(m *fleet.MDM) {
				m.EnabledAndConfigured = true
				m.MacOSSetup.MacOSEnableBootstrapPackageDuringManualEnrollment = true
				m.MacOSSetup.MacOSEnableBootstrapPackageDuringMigration = true
			}),
		},
		{
			name:        "bootstrap package for migration enabled without bootstrap package",
			licenseTier: "premium",
			oldMDM:      fleet.MDM{EnabledAndConfigured: true},
			newMDM: fleet.MDM{
				EnabledAndConfigured: true,
				MacOSSetup:           fleet.MacOSSetup{MacOSEnableBootstrapPackageDuringMigration: true},
			},
			expectedError: "setup_experience.macos_enable_bootstrap_package_during_migration Couldn't enable macos_enable_bootstrap_package_during_migration. To use this option, first specify a bootstrap package.",
		},
		{
			name:        "bootstrap package for manual enrollment requires premium",
			licenseTier: "free",
			newMDM: fleet.MDM{
				MacOSSetup: fleet.MacOSSetup{MacOSEnableBootstrapPackageDuringManualEnrollment: true},
			},
			expectedError: "setup_experience.macos_enable_bootstrap_package_during_manual_enrollment " + licenseErr,
		},
		{
			name:        "bootstrap package for manual enrollment requires MDM enabled",
			licenseTier: "premium",
			newMDM: fleet.MDM{
				MacOSSetup: fleet.MacOSSetup{MacOSEnableBootstrapPackageDuringManualEnrollment: true},
			},
			expectedError: "setup_experience.macos_enable_bootstrap_package_during_manual_enrollment Couldn't update setup_experience because MDM features aren't turned on in Fleet.",
		},
		{
			name:        "bootstrap package for migration requires premium",
			licenseTier: "free",
			newMDM: fleet.MDM{
				MacOSSetup: fleet.MacOSSetup{MacOSEnableBootstrapPackageDuringMigration: true},
			},
			expectedError: "setup_experience.macos_enable_bootstrap_package_during_migration " + licenseErr,
		},
		{
			name:        "bootstrap package for migration requires MDM enabled",
			licenseTier: "premium",
			newMDM: fleet.MDM{
				MacOSSetup: fleet.MacOSSetup{MacOSEnableBootstrapPackageDuringMigration: true},
			},
			expectedError: "setup_experience.macos_enable_bootstrap_package_during_migration Couldn't update setup_experience because MDM features aren't turned on in Fleet.",
		},
		{
			name:        "windows entra client IDs require premium",
			licenseTier: "free",
			newMDM: fleet.MDM{
				WindowsEntraClientIDs: optjson.SetSlice([]string{"11111111-1111-1111-1111-111111111111"}),
			},
			expectedError: licenseErr,
		},
		{
			name:        "windows entra client IDs require Windows MDM enabled",
			licenseTier: "premium",
			newMDM: fleet.MDM{
				WindowsEntraClientIDs: optjson.SetSlice([]string{"11111111-1111-1111-1111-111111111111"}),
			},
			expectedError: "Couldn't set Windows Entra client IDs, Windows MDM is not enabled.",
		},
		{
			name:        "windows entra client ID must be a valid GUID",
			licenseTier: "premium",
			newMDM: fleet.MDM{
				WindowsEntraClientIDs: optjson.SetSlice([]string{"not-a-guid"}),
			},
			expectedError: "Invalid Entra client ID: not-a-guid",
		},
		{
			name:        "try to disable End User Authentication with Lock End User Info enabled",
			licenseTier: "premium",
			newMDM: fleet.MDM{
				MacOSSetup: fleet.MacOSSetup{
					LockEndUserInfo:             optjson.SetBool(true),
					EnableEndUserAuthentication: false,
				},
				EndUserAuthentication: fleet.MDMEndUserAuthentication{SSOProviderSettings: fleet.SSOProviderSettings{
					EntityID:    "fleet",
					MetadataURL: "http://isser.metadata.com",
					IDPName:     "onelogin",
				}},
			},
			expectedError: `"enable_end_user_authentication" must be set to "true"`,
		},
		{
			name:        "apple MDM server URL no protocol",
			licenseTier: "premium",
			newMDM: fleet.MDM{
				AppleServerURL: "bogus.url.com",
			},
			expectedError: "mdmAppleServerURL must include a URL scheme",
		},
		{
			name:        "apple MDM server URL invalid protocol",
			licenseTier: "premium",
			newMDM: fleet.MDM{
				AppleServerURL: "ftp://bogus.url.com",
			},
			expectedError: "mdmAppleServerURL URL scheme must be http or https",
		},
		{
			name:        "apple MDM server invalid URL",
			licenseTier: "premium",
			newMDM: fleet.MDM{
				AppleServerURL: "http://[::1]:namedport",
			},
			expectedError: "mdmAppleServerURL must be a valid URL",
		},
		{
			name:        "apple MDM server no host",
			licenseTier: "premium",
			newMDM: fleet.MDM{
				AppleServerURL: "http:///path-only",
			},
			expectedError: "mdmAppleServerURL must include a host",
		},
		{
			name:        "end user account type standard with disabled managed local account",
			licenseTier: "premium",
			newMDM: fleet.MDM{
				MacOSSetup: fleet.MacOSSetup{
					EndUserLocalAccountType:   optjson.SetString("standard"),
					EnableManagedLocalAccount: optjson.SetBool(false),
				},
			},
			expectedError: `is required to be enabled when using "standard" for the macos_end_user_local_account_type`,
		},
		{
			name:        "end user account type none with disabled managed local account",
			licenseTier: "premium",
			newMDM: fleet.MDM{
				MacOSSetup: fleet.MacOSSetup{
					EndUserLocalAccountType:   optjson.SetString("none"),
					EnableManagedLocalAccount: optjson.SetBool(false),
				},
			},
			expectedError: `is required to be enabled when using "none" for the macos_end_user_local_account_type`,
		},
		{
			name:        "end user auth fields strips leading and trailing whitespace",
			licenseTier: "premium",
			newMDM: fleet.MDM{
				EndUserAuthentication: fleet.MDMEndUserAuthentication{
					SSOProviderSettings: fleet.SSOProviderSettings{
						EntityID: "  fleet  ",
						Metadata: "  not-empty\r\n",
						IDPName:  "  onelogin  ",
					},
				},
			},
			expectedMDM: defaultMDMAppConfig(func(m *fleet.MDM) {
				m.EndUserAuthentication.SSOProviderSettings = fleet.SSOProviderSettings{
					EntityID: "fleet",
					Metadata: "not-empty",
					IDPName:  "onelogin",
				}
			}),
		},
	}

	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: tt.licenseTier}, DEPStorage: depStorage})
			ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})

			dsAppConfig := &fleet.AppConfig{
				OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
				ServerSettings: fleet.ServerSettings{ServerURL: "https://example.org"},
				MDM:            tt.oldMDM,
			}

			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return dsAppConfig, nil
			}

			ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
				*dsAppConfig = *conf
				return nil
			}
			// Reached whenever OS updates are configured, including "latest" mode,
			// before the license gate runs.
			ds.HasAppleUpdateConfigProfileConfiguredFunc = func(context.Context, uint) (bool, error) {
				return false, nil
			}
			ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
				if tt.findTeam {
					return &fleet.Team{}, nil
				}
				return nil, sql.ErrNoRows
			}
			ds.NewMDMAppleEnrollmentProfileFunc = func(ctx context.Context, enrollmentPayload fleet.MDMAppleEnrollmentProfilePayload) (*fleet.MDMAppleEnrollmentProfile, error) {
				return &fleet.MDMAppleEnrollmentProfile{}, nil
			}
			ds.GetMDMAppleBootstrapPackageMetaFunc = func(ctx context.Context, teamID uint) (*fleet.MDMAppleBootstrapPackage, error) {
				if tt.hasBootstrapPackage {
					return &fleet.MDMAppleBootstrapPackage{TeamID: teamID}, nil
				}
				return nil, &notFoundError{}
			}
			ds.GetMDMAppleEnrollmentProfileByTypeFunc = func(ctx context.Context, typ fleet.MDMAppleEnrollmentType) (*fleet.MDMAppleEnrollmentProfile, error) {
				raw := json.RawMessage("{}")
				return &fleet.MDMAppleEnrollmentProfile{DEPProfile: &raw}, nil
			}
			ds.NewJobFunc = func(ctx context.Context, job *fleet.Job) (*fleet.Job, error) {
				return job, nil
			}
			ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) {
				return []*fleet.ABMToken{{ID: 1}}, nil
			}
			ds.SaveABMTokenFunc = func(ctx context.Context, token *fleet.ABMToken) error {
				return nil
			}
			depStorage.RetrieveConfigFunc = func(p0 context.Context, p1 string) (*nanodep_client.Config, error) {
				return &nanodep_client.Config{BaseURL: depSrv.URL}, nil
			}
			depStorage.RetrieveAuthTokensFunc = func(ctx context.Context, name string) (*nanodep_client.OAuth1Tokens, error) {
				return &nanodep_client.OAuth1Tokens{}, nil
			}
			depStorage.StoreAssignerProfileFunc = func(ctx context.Context, name string, profileUUID string) error {
				return nil
			}
			ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error {
				return nil
			}
			ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
				return []*fleet.VPPTokenDB{}, nil
			}
			ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) {
				return []*fleet.ABMToken{{OrganizationName: "abm-org"}}, nil
			}
			ds.GetABMTokenCountFunc = func(ctx context.Context) (int, error) {
				return 1, nil
			}
			ds.SetABMTokenDefaultFunc = func(ctx context.Context, tokenID uint) error {
				return nil
			}
			ds.TeamsSummaryFunc = func(ctx context.Context) ([]*fleet.TeamSummary, error) {
				if tt.findTeam {
					return []*fleet.TeamSummary{{ID: 1, Name: "foobar"}}, nil
				}
				return nil, nil
			}

			ac, err := svc.AppConfigObfuscated(ctx)
			require.NoError(t, err)
			require.Equal(t, tt.oldMDM, ac.MDM)

			raw, err := json.Marshal(tt.newMDM)
			require.NoError(t, err)
			raw = []byte(`{"mdm":` + string(raw) + `}`)
			modified, err := svc.ModifyAppConfig(ctx, raw, fleet.ApplySpecOptions{})
			if tt.expectedError != "" {
				require.Error(t, err)
				require.ErrorContains(t, err, tt.expectedError)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.expectedMDM, modified.MDM)
			ac, err = svc.AppConfigObfuscated(ctx)
			require.NoError(t, err)
			require.Equal(t, tt.expectedMDM, ac.MDM)
		})
	}
}

// A sparse PATCH that switches mode doesn't mention the outgoing mode's
// deadline field, so the merged config keeps the stale value and validation
// rejects it. Both directions are affected: "latest" rejects a deadline, a
// specific version rejects deadline_days. TestMDMConfig can't cover either: it
// builds payloads with json.Marshal of a whole fleet.MDM, and optjson emits an
// explicit null for every unset field, which clears the value on the way in.
func TestModifyAppConfigClearsStaleAppleOSUpdateDeadline(t *testing.T) {
	admin := &fleet.User{GlobalRole: new(fleet.RoleAdmin)}

	latest := fleet.AppleOSUpdateSettings{
		MinimumVersion: optjson.SetString(fleet.AppleOSUpdateLatestVersion),
		DeadlineDays:   optjson.SetInt(14),
	}

	// 14.6.1 is a macOS version present in the GDMF fixture.
	specific := fleet.AppleOSUpdateSettings{
		MinimumVersion: optjson.SetString("14.6.1"),
		Deadline:       optjson.SetString("2026-09-01"),
	}

	setup := func(t *testing.T, stored fleet.MDM) (fleet.Service, context.Context) {
		// validateMDM checks minimum_version against GDMF unconditionally, so
		// serve Apple's asset list from the local fixture. Without this the
		// subtests reach out to Apple and start failing whenever a version stops
		// being published.
		mdmtest.StartNewAppleGDMFTestServer(t)

		ds := new(mock.Store)
		svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}})
		ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})

		dsAppConfig := &fleet.AppConfig{
			OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
			ServerSettings: fleet.ServerSettings{ServerURL: "https://example.org"},
			MDM:            stored,
		}
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return dsAppConfig, nil
		}
		ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
			*dsAppConfig = *conf
			return nil
		}
		ds.HasAppleUpdateConfigProfileConfiguredFunc = func(context.Context, uint) (bool, error) {
			return false, nil
		}
		ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) {
			return []*fleet.ABMToken{}, nil
		}
		ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
			return []*fleet.VPPTokenDB{}, nil
		}
		// changing OS updates reconciles the reserved software-update
		// declaration, so the write path has to be stubbed for the success cases
		// to get past validation.
		ds.LabelIDsByNameFunc = func(ctx context.Context, names []string, tmFilter fleet.TeamFilter) (map[string]uint, error) {
			ids := make(map[string]uint, len(names))
			for i, name := range names {
				ids[name] = uint(i + 1) //nolint:gosec // G115: small test values
			}
			return ids, nil
		}
		ds.SetOrUpdateMDMAppleDeclarationFunc = func(ctx context.Context, d *fleet.MDMAppleDeclaration, usesFleetVars []fleet.FleetVarName, activationAction fleet.MDMAppleActivationAction) (*fleet.MDMAppleDeclaration, error) {
			return d, nil
		}
		ds.DeleteMDMAppleDeclarationByNameFunc = func(ctx context.Context, teamID *uint, name string) error {
			return nil
		}
		return svc, ctx
	}

	t.Run("macOS switching to a specific version", func(t *testing.T) {
		svc, ctx := setup(t, fleet.MDM{MacOSUpdates: latest})

		modified, err := svc.ModifyAppConfig(ctx,
			[]byte(`{"mdm":{"macos_updates":{"minimum_version":"14.6.1","deadline":"2026-09-01"}}}`),
			fleet.ApplySpecOptions{})
		require.NoError(t, err)

		require.Equal(t, "14.6.1", modified.MDM.MacOSUpdates.MinimumVersion.Value)
		require.Equal(t, "2026-09-01", modified.MDM.MacOSUpdates.Deadline.Value)
		require.False(t, modified.MDM.MacOSUpdates.DeadlineDays.Valid)
	})

	t.Run("switching into latest mode drops the stored deadline", func(t *testing.T) {
		// the mirror case: "latest" derives its deadline from deadline_days, so a
		// stored deadline is what's stale here.
		svc, ctx := setup(t, fleet.MDM{MacOSUpdates: specific})

		modified, err := svc.ModifyAppConfig(ctx,
			[]byte(`{"mdm":{"macos_updates":{"minimum_version":"latest","deadline_days":14}}}`),
			fleet.ApplySpecOptions{})
		require.NoError(t, err)

		require.Equal(t, fleet.AppleOSUpdateLatestVersion, modified.MDM.MacOSUpdates.MinimumVersion.Value)
		require.Equal(t, 14, modified.MDM.MacOSUpdates.DeadlineDays.Value)
		require.Empty(t, modified.MDM.MacOSUpdates.Deadline.Value)

		// deadline has always serialized as a string, so the cleared value has to
		// stay "" rather than becoming null.
		raw, err := json.Marshal(modified.MDM.MacOSUpdates)
		require.NoError(t, err)
		require.Contains(t, string(raw), `"deadline":""`)
	})

	t.Run("an explicitly supplied deadline is still rejected in latest mode", func(t *testing.T) {
		svc, ctx := setup(t, fleet.MDM{MacOSUpdates: specific})

		_, err := svc.ModifyAppConfig(ctx,
			[]byte(`{"mdm":{"macos_updates":{"minimum_version":"latest","deadline":"2026-09-01","deadline_days":14}}}`),
			fleet.ApplySpecOptions{})
		require.Error(t, err)
		require.ErrorContains(t, err, `deadline cannot be set when minimum_version is set to "latest"`)
	})

	t.Run("clearing enforcement entirely", func(t *testing.T) {
		// turning enforcement off also leaves "latest" mode, so the stored
		// deadline_days must not block it either.
		svc, ctx := setup(t, fleet.MDM{MacOSUpdates: latest})

		modified, err := svc.ModifyAppConfig(ctx,
			[]byte(`{"mdm":{"macos_updates":{"minimum_version":"","deadline":""}}}`),
			fleet.ApplySpecOptions{})
		require.NoError(t, err)

		require.Empty(t, modified.MDM.MacOSUpdates.MinimumVersion.Value)
		require.False(t, modified.MDM.MacOSUpdates.DeadlineDays.Valid)
	})

	// the clearing is wired up per platform, so cover the other two. They clear
	// enforcement rather than set a version to keep Apple's supported-version
	// list out of it.
	t.Run("iOS clearing enforcement", func(t *testing.T) {
		svc, ctx := setup(t, fleet.MDM{IOSUpdates: latest})

		modified, err := svc.ModifyAppConfig(ctx,
			[]byte(`{"mdm":{"ios_updates":{"minimum_version":"","deadline":""}}}`),
			fleet.ApplySpecOptions{})
		require.NoError(t, err)

		require.False(t, modified.MDM.IOSUpdates.DeadlineDays.Valid)
	})

	t.Run("iPadOS clearing enforcement", func(t *testing.T) {
		svc, ctx := setup(t, fleet.MDM{IPadOSUpdates: latest})

		modified, err := svc.ModifyAppConfig(ctx,
			[]byte(`{"mdm":{"ipados_updates":{"minimum_version":"","deadline":""}}}`),
			fleet.ApplySpecOptions{})
		require.NoError(t, err)

		require.False(t, modified.MDM.IPadOSUpdates.DeadlineDays.Valid)
	})

	t.Run("an explicitly supplied deadline_days is still rejected", func(t *testing.T) {
		// the caller sent it, so this is a real mistake and has to keep failing
		// with the error that explains the constraint.
		svc, ctx := setup(t, fleet.MDM{MacOSUpdates: latest})

		_, err := svc.ModifyAppConfig(ctx,
			[]byte(`{"mdm":{"macos_updates":{"minimum_version":"14.6.1","deadline":"2026-09-01","deadline_days":14}}}`),
			fleet.ApplySpecOptions{})
		require.Error(t, err)
		require.ErrorContains(t, err, `deadline_days can only be set when minimum_version is set to "latest"`)
	})

	t.Run("latest mode is untouched when the payload omits the platform", func(t *testing.T) {
		svc, ctx := setup(t, fleet.MDM{MacOSUpdates: latest})

		modified, err := svc.ModifyAppConfig(ctx,
			[]byte(`{"org_info":{"org_name":"Renamed"}}`),
			fleet.ApplySpecOptions{})
		require.NoError(t, err)

		require.Equal(t, fleet.AppleOSUpdateLatestVersion, modified.MDM.MacOSUpdates.MinimumVersion.Value)
		require.Equal(t, 14, modified.MDM.MacOSUpdates.DeadlineDays.Value)
	})
}

func TestModifyAppConfigWindowsEntraClientIDNormalization(t *testing.T) {
	ds := new(mock.Store)
	admin := &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}

	// Windows MDM must be enabled to set client IDs, which requires a configured WSTEP cert/key pair.
	cfg := config.TestConfig()
	cfg.MDM.WindowsWSTEPIdentityCert = "testdata/server.pem"
	cfg.MDM.WindowsWSTEPIdentityKey = "testdata/server.key"
	svc, ctx := newTestServiceWithConfig(t, ds, cfg, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}})
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})

	dsAppConfig := &fleet.AppConfig{
		OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
		ServerSettings: fleet.ServerSettings{ServerURL: "https://example.org"},
		MDM:            fleet.MDM{WindowsEnabledAndConfigured: true},
	}

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return dsAppConfig, nil
	}
	var saved *fleet.AppConfig
	ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
		*dsAppConfig = *conf
		saved = conf
		return nil
	}
	ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) {
		return []*fleet.ABMToken{}, nil
	}
	ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
		return []*fleet.VPPTokenDB{}, nil
	}

	// Mixed case plus a case-only duplicate. They should be normalized to lower-case and de-duplicated.
	raw := []byte(`{"mdm":{"windows_entra_client_ids":[` +
		`"AAAAAAAA-AAAA-AAAA-AAAA-AAAAAAAAAAAA",` +
		`"aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa",` +
		`"BBBBBBBB-bbbb-BBBB-bbbb-BBBBBBBBBBBB"]}}`)
	modified, err := svc.ModifyAppConfig(ctx, raw, fleet.ApplySpecOptions{})
	require.NoError(t, err)

	want := []string{
		"aaaaaaaa-aaaa-aaaa-aaaa-aaaaaaaaaaaa",
		"bbbbbbbb-bbbb-bbbb-bbbb-bbbbbbbbbbbb",
	}
	require.True(t, ds.SaveAppConfigFuncInvoked)
	require.Equal(t, want, saved.MDM.WindowsEntraClientIDs.Value)
	require.Equal(t, want, modified.MDM.WindowsEntraClientIDs.Value)
}

func TestModifyAppConfigAppleAccountProvisioning(t *testing.T) {
	admin := &fleet.User{GlobalRole: new(fleet.RoleAdmin)}

	const (
		tokenURL  = "https://idp.example.com/oauth2/v1/token"   //nolint:gosec // G101: test URL, not a credential
		tokenURL2 = "https://other.example.com/oauth2/v1/token" //nolint:gosec // G101: test URL, not a credential
		clientID  = "client-id"
		secret    = "super-secret" //nolint:gosec // G101: test value, not a real credential
	)

	// configuredAAP returns a stored AppConfig section as it looks once the
	// feature is configured: public fields present, secret stripped (it lives in
	// mdm_config_assets, never in the JSON).
	configuredAAP := func() fleet.AppleAccountProvisioning {
		return fleet.AppleAccountProvisioning{
			OAuthIdPTokenURL: optjson.SetString(tokenURL),
			OAuthIdPClientID: optjson.SetString(clientID),
		}
	}

	type asserts struct {
		insertedSecret *string // non-nil => InsertOrReplace expected with this value
		deleted        bool    // DeleteMDMConfigAssetsByName expected
		wantErr        string  // non-empty => ModifyAppConfig should fail containing this
		wantMasked     bool    // response secret should be the masked placeholder
		wantActivity   bool    // edited_account_provisioning activity expected
		verifiedSecret *string // non-nil => the IdP check is expected, using this secret
	}

	type trackers struct {
		insertedSecret *string
		deleted        bool
		saved          *fleet.AppConfig
		activityFired  bool
		verifiedSecret *string
	}

	setup := func(t *testing.T, tier string, stored fleet.AppleAccountProvisioning, verifyErr error) (fleet.Service, context.Context, *mock.Store, *trackers) {
		ds := new(mock.Store)
		cfg := config.TestConfig()
		cfg.Server.PrivateKey = "test-private-key-not-used-by-mock"
		opts := &TestServerOpts{License: &fleet.LicenseInfo{Tier: tier}}
		svc, ctx := newTestServiceWithConfig(t, ds, cfg, nil, nil, opts)
		ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})

		tr := &trackers{}
		if tier == fleet.TierPremium {
			// Stand in for the IdP check so these cases don't reach the network.
			svc.SetEnterpriseOverrides(fleet.EnterpriseOverrides{
				VerifyAppleAccountProvisioning: func(_ context.Context, settings fleet.AppleAccountProvisioning, clientSecret string) error {
					require.True(t, settings.Configured())
					tr.verifiedSecret = &clientSecret
					return verifyErr
				},
			})
		}
		dsAppConfig := &fleet.AppConfig{
			OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
			ServerSettings: fleet.ServerSettings{ServerURL: "https://example.org"},
			MDM:            fleet.MDM{AppleAccountProvisioning: stored},
		}
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) { return dsAppConfig, nil }
		ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
			// Snapshot at save time: the mock hands back the same pointer that
			// ModifyAppConfig mutates (and later obfuscates) in place, unlike a
			// real DB read which returns a fresh copy.
			tr.saved = conf.Copy()
			*dsAppConfig = *conf
			return nil
		}
		ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) { return []*fleet.ABMToken{}, nil }
		ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) { return []*fleet.VPPTokenDB{}, nil }

		// A configured feature implies a stored secret; report it as `secret` so
		// resending that value is detected as unchanged.
		ds.GetAllMDMConfigAssetsByNameFunc = func(ctx context.Context, names []fleet.MDMAssetName, _ sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
			if !stored.Configured() {
				return nil, newNotFoundError()
			}
			return map[fleet.MDMAssetName]fleet.MDMConfigAsset{
				fleet.MDMAssetAppleAccountProvisioningIdPClientSecret: {Name: fleet.MDMAssetAppleAccountProvisioningIdPClientSecret, Value: []byte(secret)},
			}, nil
		}
		ds.InsertOrReplaceMDMConfigAssetFunc = func(ctx context.Context, asset fleet.MDMConfigAsset) error {
			require.Equal(t, fleet.MDMAssetAppleAccountProvisioningIdPClientSecret, asset.Name)
			v := string(asset.Value)
			tr.insertedSecret = &v
			return nil
		}
		// Configuring the feature triggers bootstrapPSSOAssets, which mints and
		// inserts the PSSO signing key + CA. The secret assertions don't touch
		// these, so a no-op stub is enough to keep the bootstrap from panicking.
		ds.InsertMDMConfigAssetsFunc = func(ctx context.Context, _ []fleet.MDMConfigAsset, _ sqlx.ExtContext) error {
			return nil
		}
		ds.DeleteMDMConfigAssetsByNameFunc = func(ctx context.Context, names []fleet.MDMAssetName) error {
			require.Equal(t, []fleet.MDMAssetName{fleet.MDMAssetAppleAccountProvisioningIdPClientSecret}, names)
			tr.deleted = true
			return nil
		}
		opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, act activity_api.ActivityDetails) error {
			if _, ok := act.(fleet.ActivityTypeEditedAccountProvisioning); ok {
				tr.activityFired = true
			}
			return nil
		}
		return svc, ctx, ds, tr
	}

	cases := []struct {
		name      string
		tier      string
		stored    fleet.AppleAccountProvisioning
		body      string
		overwrite bool // GitOps (overwrite) mode rather than a PATCH
		dryRun    bool
		verifyErr error // returned by the IdP check
		want      asserts
	}{
		{
			name: "configure stores secret and masks response",
			tier: fleet.TierPremium,
			body: fmt.Sprintf(`{"mdm":{"apple_account_provisioning":{"oauth_idp_token_url":%q,"oauth_idp_client_id":%q,"oauth_idp_client_secret":%q}}}`, tokenURL, clientID, secret),
			want: asserts{insertedSecret: new(secret), wantMasked: true, wantActivity: true, verifiedSecret: new(secret)},
		},
		{
			name: "free tier rejected",
			tier: fleet.TierFree,
			body: fmt.Sprintf(`{"mdm":{"apple_account_provisioning":{"oauth_idp_token_url":%q,"oauth_idp_client_id":%q,"oauth_idp_client_secret":%q}}}`, tokenURL, clientID, secret),
			want: asserts{wantErr: ErrMissingLicense.Error()},
		},
		{
			name: "invalid token url rejected",
			tier: fleet.TierPremium,
			body: fmt.Sprintf(`{"mdm":{"apple_account_provisioning":{"oauth_idp_token_url":"not-a-url","oauth_idp_client_id":%q,"oauth_idp_client_secret":%q}}}`, clientID, secret),
			want: asserts{wantErr: "must be a valid https URL"},
		},
		{
			name: "http token url rejected",
			tier: fleet.TierPremium,
			body: fmt.Sprintf(`{"mdm":{"apple_account_provisioning":{"oauth_idp_token_url":"http://idp.example.com/oauth2/v1/token","oauth_idp_client_id":%q,"oauth_idp_client_secret":%q}}}`, clientID, secret),
			want: asserts{wantErr: "must be a valid https URL"},
		},
		{
			name:   "changing token url without new secret rejected",
			tier:   fleet.TierPremium,
			stored: configuredAAP(),
			body:   fmt.Sprintf(`{"mdm":{"apple_account_provisioning":{"oauth_idp_token_url":%q,"oauth_idp_client_id":%q,"oauth_idp_client_secret":%q}}}`, tokenURL2, clientID, fleet.MaskedPassword),
			want:   asserts{wantErr: "must be provided when changing oauth_idp_token_url"},
		},
		{
			name:   "changing token url with new secret replaces",
			tier:   fleet.TierPremium,
			stored: configuredAAP(),
			body:   fmt.Sprintf(`{"mdm":{"apple_account_provisioning":{"oauth_idp_token_url":%q,"oauth_idp_client_id":%q,"oauth_idp_client_secret":%q}}}`, tokenURL2, clientID, "rotated-secret"),
			want:   asserts{insertedSecret: new("rotated-secret"), wantMasked: true, wantActivity: true, verifiedSecret: new("rotated-secret")},
		},
		{
			name:   "masked secret preserved on unrelated change",
			tier:   fleet.TierPremium,
			stored: configuredAAP(),
			body:   fmt.Sprintf(`{"mdm":{"apple_account_provisioning":{"oauth_idp_token_url":%q,"oauth_idp_client_id":"new-client-id","oauth_idp_client_secret":%q}}}`, tokenURL, fleet.MaskedPassword),
			want:   asserts{wantMasked: true, wantActivity: true, verifiedSecret: new(secret)}, // client_id changed; checked with the stored secret, which is preserved
		},
		{
			name:   "clearing config soft-deletes secret",
			tier:   fleet.TierPremium,
			stored: configuredAAP(),
			body:   `{"mdm":{"apple_account_provisioning":{"oauth_idp_token_url":"","oauth_idp_client_id":"","oauth_idp_client_secret":""}}}`,
			want:   asserts{deleted: true, wantActivity: true},
		},
		{
			name: "public fields without secret rejected",
			tier: fleet.TierPremium,
			body: fmt.Sprintf(`{"mdm":{"apple_account_provisioning":{"oauth_idp_token_url":%q,"oauth_idp_client_id":%q,"oauth_idp_client_secret":""}}}`, tokenURL, clientID),
			want: asserts{wantErr: "must be set together with oauth_idp_token_url and oauth_idp_client_id"},
		},
		{
			name: "only token url rejected",
			tier: fleet.TierPremium,
			body: fmt.Sprintf(`{"mdm":{"apple_account_provisioning":{"oauth_idp_token_url":%q,"oauth_idp_client_id":"","oauth_idp_client_secret":""}}}`, tokenURL),
			want: asserts{wantErr: "must all be set together, or all be empty"},
		},
		{
			name: "only client id rejected",
			tier: fleet.TierPremium,
			body: fmt.Sprintf(`{"mdm":{"apple_account_provisioning":{"oauth_idp_token_url":"","oauth_idp_client_id":%q,"oauth_idp_client_secret":""}}}`, clientID),
			want: asserts{wantErr: "must all be set together, or all be empty"},
		},
		{
			name: "only secret rejected",
			tier: fleet.TierPremium,
			body: fmt.Sprintf(`{"mdm":{"apple_account_provisioning":{"oauth_idp_token_url":"","oauth_idp_client_id":"","oauth_idp_client_secret":%q}}}`, secret),
			want: asserts{wantErr: "must all be set together, or all be empty"},
		},
		{
			name:      "gitops with all fields stores secret",
			tier:      fleet.TierPremium,
			overwrite: true,
			body:      fmt.Sprintf(`{"mdm":{"apple_account_provisioning":{"oauth_idp_token_url":%q,"oauth_idp_client_id":%q,"oauth_idp_client_secret":%q}}}`, tokenURL, clientID, secret),
			want:      asserts{insertedSecret: new(secret), wantMasked: true, wantActivity: true, verifiedSecret: new(secret)},
		},
		{
			name:      "gitops public fields without secret rejected",
			tier:      fleet.TierPremium,
			overwrite: true,
			body:      fmt.Sprintf(`{"mdm":{"apple_account_provisioning":{"oauth_idp_token_url":%q,"oauth_idp_client_id":%q}}}`, tokenURL, clientID),
			want:      asserts{wantErr: "must be set together with oauth_idp_token_url and oauth_idp_client_id"},
		},
		{
			// GitOps is declarative: an already-stored secret does NOT satisfy the
			// requirement; the secret must be present in the config itself.
			name:      "gitops reapply without secret rejected",
			tier:      fleet.TierPremium,
			overwrite: true,
			stored:    configuredAAP(),
			body:      fmt.Sprintf(`{"mdm":{"apple_account_provisioning":{"oauth_idp_token_url":%q,"oauth_idp_client_id":%q}}}`, tokenURL, clientID),
			want:      asserts{wantErr: "must be set together with oauth_idp_token_url and oauth_idp_client_id"},
		},
		{
			name:      "gitops omitting section clears secret",
			tier:      fleet.TierPremium,
			overwrite: true,
			stored:    configuredAAP(),
			body:      `{"mdm":{}}`,
			want:      asserts{deleted: true, wantActivity: true},
		},
		{
			// No actual change: same public fields and same secret value. The
			// stored secret is left untouched and no activity is emitted.
			name:   "reapply identical config emits no activity",
			tier:   fleet.TierPremium,
			stored: configuredAAP(),
			body:   fmt.Sprintf(`{"mdm":{"apple_account_provisioning":{"oauth_idp_token_url":%q,"oauth_idp_client_id":%q,"oauth_idp_client_secret":%q}}}`, tokenURL, clientID, secret),
			want:   asserts{wantMasked: true}, // no insert, no delete, no activity
		},
		{
			// GitOps resends the secret on every run; unchanged settings must not
			// contact the IdP.
			name:      "gitops reapply of identical config skips the IdP check",
			tier:      fleet.TierPremium,
			overwrite: true,
			stored:    configuredAAP(),
			body:      fmt.Sprintf(`{"mdm":{"apple_account_provisioning":{"oauth_idp_token_url":%q,"oauth_idp_client_id":%q,"oauth_idp_client_secret":%q}}}`, tokenURL, clientID, secret),
			want:      asserts{wantMasked: true},
		},
		{
			// The UI omits the masked secret when saving an unchanged form.
			name:   "UI resave of unchanged config skips the IdP check",
			tier:   fleet.TierPremium,
			stored: configuredAAP(),
			body:   fmt.Sprintf(`{"mdm":{"apple_account_provisioning":{"oauth_idp_token_url":%q,"oauth_idp_client_id":%q}}}`, tokenURL, clientID),
			want:   asserts{wantMasked: true},
		},
		{
			name:   "new secret alone is checked",
			tier:   fleet.TierPremium,
			stored: configuredAAP(),
			body:   fmt.Sprintf(`{"mdm":{"apple_account_provisioning":{"oauth_idp_token_url":%q,"oauth_idp_client_id":%q,"oauth_idp_client_secret":"rotated-secret"}}}`, tokenURL, clientID),
			want:   asserts{insertedSecret: new("rotated-secret"), wantMasked: true, wantActivity: true, verifiedSecret: new("rotated-secret")},
		},
		{
			name:      "IdP rejection blocks the save",
			tier:      fleet.TierPremium,
			body:      fmt.Sprintf(`{"mdm":{"apple_account_provisioning":{"oauth_idp_token_url":%q,"oauth_idp_client_id":%q,"oauth_idp_client_secret":%q}}}`, tokenURL, clientID, secret),
			verifyErr: fleet.NewInvalidArgumentError("mdm.apple_account_provisioning", "Your IdP rejected the client ID or client secret (invalid_client)."),
			want:      asserts{wantErr: "Your IdP rejected the client ID or client secret", verifiedSecret: new(secret)},
		},
		{
			name:   "dry run checks with the IdP without saving",
			tier:   fleet.TierPremium,
			dryRun: true,
			body:   fmt.Sprintf(`{"mdm":{"apple_account_provisioning":{"oauth_idp_token_url":%q,"oauth_idp_client_id":%q,"oauth_idp_client_secret":%q}}}`, tokenURL, clientID, secret),
			want:   asserts{verifiedSecret: new(secret)},
		},
		{
			name:      "dry run reports an IdP rejection",
			tier:      fleet.TierPremium,
			dryRun:    true,
			body:      fmt.Sprintf(`{"mdm":{"apple_account_provisioning":{"oauth_idp_token_url":%q,"oauth_idp_client_id":%q,"oauth_idp_client_secret":%q}}}`, tokenURL, clientID, secret),
			verifyErr: fleet.NewInvalidArgumentError("mdm.apple_account_provisioning.oauth_idp_token_url", "Fleet couldn't get an OAuth response from the token URL"),
			want:      asserts{wantErr: "couldn't get an OAuth response", verifiedSecret: new(secret)},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc, ctx, ds, tr := setup(t, tc.tier, tc.stored, tc.verifyErr)

			modified, err := svc.ModifyAppConfig(ctx, []byte(tc.body), fleet.ApplySpecOptions{Overwrite: tc.overwrite, DryRun: tc.dryRun})
			if tc.want.verifiedSecret != nil {
				require.NotNil(t, tr.verifiedSecret, "expected the IdP check")
				require.Equal(t, *tc.want.verifiedSecret, *tr.verifiedSecret)
			} else {
				require.Nil(t, tr.verifiedSecret, "expected no IdP check")
			}
			if tc.want.wantErr != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.want.wantErr)
				require.False(t, ds.InsertOrReplaceMDMConfigAssetFuncInvoked)
				require.False(t, ds.DeleteMDMConfigAssetsByNameFuncInvoked)
				require.False(t, tr.activityFired)
				return
			}
			require.NoError(t, err)
			if tc.dryRun {
				require.False(t, ds.SaveAppConfigFuncInvoked)
				return
			}

			if tc.want.insertedSecret != nil {
				require.NotNil(t, tr.insertedSecret)
				require.Equal(t, *tc.want.insertedSecret, *tr.insertedSecret)
			} else {
				require.False(t, ds.InsertOrReplaceMDMConfigAssetFuncInvoked)
			}
			require.Equal(t, tc.want.deleted, tr.deleted)

			// The secret must never be persisted in the AppConfig JSON.
			require.True(t, ds.SaveAppConfigFuncInvoked)
			require.Empty(t, tr.saved.MDM.AppleAccountProvisioning.OAuthIdPClientSecret.Value)

			if tc.want.wantMasked {
				require.Equal(t, fleet.MaskedPassword, modified.MDM.AppleAccountProvisioning.OAuthIdPClientSecret.Value)
			} else {
				require.Empty(t, modified.MDM.AppleAccountProvisioning.OAuthIdPClientSecret.Value)
			}

			require.Equal(t, tc.want.wantActivity, tr.activityFired)
		})
	}
}

// TestValidateMDMEndUserAuthScope exercises the GitOps (overwrite) MDM
// end-user-auth IdP validation. Strict validation is keyed on the incoming
// global/no-team EUA flag only — NOT on stored team state, because
// ApplyAppConfig runs before ApplyTeams so stored team EUA is stale here. The
// cross-file/stored-team invariant lives client-side in validateGitOpsGroupEUA.
// See issue #43371.
func TestValidateMDMEndUserAuthScope(t *testing.T) {
	ds := new(mock.Store)
	// validateMDM only touches svc.ds, so a minimal core *Service is enough
	// (newTestService returns the EE-wrapped service, whose unexported core
	// isn't reachable for calling the unexported validateMDM).
	svc := &Service{ds: ds}
	ctx := t.Context()
	premium := &fleet.LicenseInfo{Tier: fleet.TierPremium}

	completeIdP := fleet.SSOProviderSettings{EntityID: "fleet", IDPName: "Okta", MetadataURL: "https://idp.example.com/metadata"}
	// errFields renders all (name: reason) pairs since Error() only summarizes.
	errFields := func(e *fleet.InvalidArgumentError) string { return fmt.Sprintf("%+v", e.Errors) }
	mkMDM := func(sso fleet.SSOProviderSettings, noTeamEUA bool) *fleet.MDM {
		return &fleet.MDM{
			EndUserAuthentication: fleet.MDMEndUserAuthentication{SSOProviderSettings: sso},
			MacOSSetup:            fleet.MacOSSetup{EnableEndUserAuthentication: noTeamEUA},
		}
	}

	t.Run("overwrite enables global EUA with incomplete IdP: rejected", func(t *testing.T) {
		// metadata_url present but missing entity_id and idp_name, with global
		// EUA on (unchanged true->true, to avoid the setup-assistant web URL
		// check that fires only when the flag changes) -> euaStrict fires.
		incoming := fleet.SSOProviderSettings{MetadataURL: "https://idp.example.com/metadata"}
		invalid := &fleet.InvalidArgumentError{}
		err := svc.validateMDM(ctx, premium, mkMDM(completeIdP, true), mkMDM(incoming, true), optjson.String{}, invalid, true)
		require.NoError(t, err)
		require.True(t, invalid.HasErrors())
		require.Contains(t, errFields(invalid), "entity_id")
		require.Contains(t, errFields(invalid), "idp_name")
	})

	t.Run("overwrite degrades IdP, global EUA off, stored team EUA on: accepted (no false reject)", func(t *testing.T) {
		// Regression guard for the apply-ordering false positive: ApplyAppConfig
		// runs before ApplyTeams, so a run that degrades the IdP while disabling
		// a team's EUA in the same plan must NOT be rejected server-side based on
		// stale stored team state. validateMDM should not consult stored team EUA
		// for the SSO-settings check at all.
		ds.TeamIDsWithSetupExperienceIdPEnabledFunc = func(ctx context.Context) ([]uint, error) {
			return []uint{1}, nil // a stored team has EUA (stale)
		}
		degraded := fleet.SSOProviderSettings{EntityID: "fleet", IDPName: "Okta"} // metadata/url blank
		invalid := &fleet.InvalidArgumentError{}
		err := svc.validateMDM(ctx, premium, mkMDM(completeIdP, false), mkMDM(degraded, false), optjson.String{}, invalid, true)
		require.NoError(t, err)
		require.False(t, invalid.HasErrors())
	})

	t.Run("overwrite clears IdP with no scope enabled: accepted", func(t *testing.T) {
		ds.TeamIDsWithSetupExperienceIdPEnabledFunc = func(ctx context.Context) ([]uint, error) {
			return []uint{}, nil
		}
		invalid := &fleet.InvalidArgumentError{}
		err := svc.validateMDM(ctx, premium, mkMDM(completeIdP, false), mkMDM(fleet.SSOProviderSettings{}, false), optjson.String{}, invalid, true)
		require.NoError(t, err)
		require.False(t, invalid.HasErrors())
	})
}

func TestModifyAppConfigSMTPSSOAgentOptions(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil)

	// SMTP and SSO are initially set.
	agentOptions := json.RawMessage(`
{
  "config": {
      "options": {
        "distributed_interval": 10
      }
  },
  "overrides": {
    "platforms": {
      "darwin": {
        "options": {
          "distributed_interval": 5
        }
      }
    }
  }
}`)
	dsAppConfig := &fleet.AppConfig{
		OrgInfo: fleet.OrgInfo{
			OrgName: "Test",
		},
		ServerSettings: fleet.ServerSettings{
			ServerURL: "https://example.org",
		},
		SMTPSettings: &fleet.SMTPSettings{
			SMTPEnabled:       true,
			SMTPConfigured:    true,
			SMTPSenderAddress: "foobar@example.com",
		},
		SSOSettings: &fleet.SSOSettings{
			EnableSSO: true,
			SSOProviderSettings: fleet.SSOProviderSettings{
				MetadataURL: "foobar.example.com/metadata",
			},
		},
		AgentOptions: &agentOptions,
	}

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return dsAppConfig, nil
	}
	ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
		*dsAppConfig = *conf
		return nil
	}
	ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error {
		return nil
	}
	ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
		return []*fleet.VPPTokenDB{}, nil
	}
	ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) {
		return []*fleet.ABMToken{}, nil
	}

	// Not sending smtp_settings, sso_settings or agent_settings will do nothing.
	b := []byte(`{}`)
	admin := &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})
	updatedAppConfig, err := svc.ModifyAppConfig(ctx, b, fleet.ApplySpecOptions{})
	require.NoError(t, err)

	require.True(t, updatedAppConfig.SMTPSettings.SMTPEnabled)
	require.True(t, dsAppConfig.SMTPSettings.SMTPEnabled)
	require.True(t, updatedAppConfig.SSOSettings.EnableSSO)
	require.True(t, dsAppConfig.SSOSettings.EnableSSO)
	require.JSONEq(t, string(agentOptions), string(*updatedAppConfig.AgentOptions))
	require.JSONEq(t, string(agentOptions), string(*dsAppConfig.AgentOptions))

	// Not sending sso_settings or agent settings will not change them, and
	// sending SMTP settings will change them.
	b = []byte(`{"smtp_settings": {"enable_smtp": false}}`)
	updatedAppConfig, err = svc.ModifyAppConfig(ctx, b, fleet.ApplySpecOptions{})
	require.NoError(t, err)

	require.False(t, updatedAppConfig.SMTPSettings.SMTPEnabled)
	require.False(t, dsAppConfig.SMTPSettings.SMTPEnabled)
	require.True(t, updatedAppConfig.SSOSettings.EnableSSO)
	require.True(t, dsAppConfig.SSOSettings.EnableSSO)
	require.JSONEq(t, string(agentOptions), string(*updatedAppConfig.AgentOptions))
	require.JSONEq(t, string(agentOptions), string(*dsAppConfig.AgentOptions))

	// Not sending smtp_settings or agent settings will not change them, and
	// sending SSO settings will change them.
	b = []byte(`{"sso_settings": {"enable_sso": false}}`)
	updatedAppConfig, err = svc.ModifyAppConfig(ctx, b, fleet.ApplySpecOptions{})
	require.NoError(t, err)

	require.False(t, updatedAppConfig.SMTPSettings.SMTPEnabled)
	require.False(t, dsAppConfig.SMTPSettings.SMTPEnabled)
	require.False(t, updatedAppConfig.SSOSettings.EnableSSO)
	require.False(t, dsAppConfig.SSOSettings.EnableSSO)
	require.JSONEq(t, string(agentOptions), string(*updatedAppConfig.AgentOptions))
	require.JSONEq(t, string(agentOptions), string(*dsAppConfig.AgentOptions))

	// Not sending smtp_settings or sso_settings will not change them, and
	// sending agent options will change them.
	newAgentOptions := json.RawMessage(`{
  "config": {
      "options": {
        "distributed_interval": 100
      }
  },
  "overrides": {
    "platforms": {
      "darwin": {
        "options": {
          "distributed_interval": 2
        }
      }
    }
  }
}`)
	b = []byte(`{"agent_options": ` + string(newAgentOptions) + `}`)
	updatedAppConfig, err = svc.ModifyAppConfig(ctx, b, fleet.ApplySpecOptions{})
	require.NoError(t, err)

	require.False(t, updatedAppConfig.SMTPSettings.SMTPEnabled)
	require.False(t, dsAppConfig.SMTPSettings.SMTPEnabled)
	require.False(t, updatedAppConfig.SSOSettings.EnableSSO)
	require.False(t, dsAppConfig.SSOSettings.EnableSSO)
	require.JSONEq(t, string(newAgentOptions), string(*dsAppConfig.AgentOptions))
}

// TestModifyEnableAnalytics tests that a premium customer cannot set ServerSettings.EnableAnalytics to be false.
// Free customers should be able to set the value to false, however.
func TestModifyEnableAnalytics(t *testing.T) {
	ds := new(mock.Store)

	admin := &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}

	testCases := []struct {
		name                  string
		expectedEnabled       bool
		newEnabled            bool
		initialEnabled        bool
		licenseTier           string
		allowDisableTelemetry bool
		initialURL            string
		newURL                string
		expectedURL           string
		shouldFailModify      bool
	}{
		{
			name:            "fleet free",
			expectedEnabled: false,
			initialEnabled:  true,
			newEnabled:      false,
			licenseTier:     fleet.TierFree,
		},
		{
			name:            "fleet premium",
			expectedEnabled: true,
			initialEnabled:  true,
			newEnabled:      false,
			licenseTier:     fleet.TierPremium,
		},
		{
			name:                  "fleet premium with allow disable telemetry",
			expectedEnabled:       false,
			initialEnabled:        true,
			newEnabled:            false,
			licenseTier:           fleet.TierPremium,
			allowDisableTelemetry: true,
		},
	}

	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: tt.licenseTier, AllowDisableTelemetry: tt.allowDisableTelemetry}})
			ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})

			dsAppConfig := &fleet.AppConfig{
				OrgInfo: fleet.OrgInfo{
					OrgName: "Test",
				},
				ServerSettings: fleet.ServerSettings{
					EnableAnalytics: true,
					ServerURL:       "https://localhost:8080",
				},
			}

			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return dsAppConfig, nil
			}

			ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
				*dsAppConfig = *conf
				return nil
			}

			ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error {
				return nil
			}

			ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
				return []*fleet.VPPTokenDB{}, nil
			}

			ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) {
				return []*fleet.ABMToken{}, nil
			}

			ac, err := svc.AppConfigObfuscated(ctx)
			require.NoError(t, err)
			require.Equal(t, tt.initialEnabled, ac.ServerSettings.EnableAnalytics)

			raw, err := json.Marshal(fleet.ServerSettings{EnableAnalytics: tt.newEnabled, ServerURL: "https://localhost:8080"})
			require.NoError(t, err)
			raw = []byte(`{"server_settings":` + string(raw) + `}`)
			modified, err := svc.ModifyAppConfig(ctx, raw, fleet.ApplySpecOptions{})
			require.NoError(t, err)

			if modified != nil {
				require.Equal(t, tt.expectedEnabled, modified.ServerSettings.EnableAnalytics)
				ac, err = svc.AppConfigObfuscated(ctx)
				require.NoError(t, err)
				require.Equal(t, tt.expectedEnabled, ac.ServerSettings.EnableAnalytics)
			}
		})
	}
}

func TestValidAddress(t *testing.T) {
	testCases := []struct {
		name     string
		hostname string
		expected bool
	}{
		// Empty and basic cases
		{name: "empty string", hostname: "", expected: false},

		// Make sure we don't allow URLs
		{name: "http prefix", hostname: "http://example.com", expected: false},
		{name: "https prefix", hostname: "https://example.com", expected: false},
		{name: "with path", hostname: "example.com/path", expected: false},
		{name: "with query", hostname: "example.com?query=value", expected: false},
		{name: "with fragment", hostname: "example.com#fragment", expected: false},

		// Test ports are allowd
		{name: "with port", hostname: "example.com:9090", expected: true},
		{name: "port without hostname", hostname: ":9090", expected: false},
		{name: "port without hostname", hostname: "   :9090", expected: false},

		// Valid IPv4 addresses
		{name: "IPv4 localhost", hostname: "127.0.0.1", expected: true},
		{name: "IPv4 address", hostname: "192.168.1.1", expected: true},
		{name: "IPv4 all zeros", hostname: "0.0.0.0", expected: false},
		{name: "IPv4 loopback with port", hostname: "127.0.0.1:9090", expected: true},

		// Valid IPv6 addresses
		{name: "IPv6 localhost", hostname: "::1", expected: true},
		{name: "IPv6 full", hostname: "2001:0db8:85a3:0000:0000:8a2e:0370:7334", expected: true},
		{name: "IPv6 compressed", hostname: "2001:db8::1", expected: true},
		{name: "IPv6 all zeros", hostname: "::", expected: false},

		// IPv6 with brackets
		{name: "IPv6 localhost with brackets", hostname: "[::1]", expected: true},
		{name: "IPv6 with brackets", hostname: "[2001:db8::1]", expected: true},
		{name: "brackets only", hostname: "[]", expected: false},
		{name: "empty brackets", hostname: "[", expected: false},
		{name: "IPv6 locahost brackets with port", hostname: "[::1]:8089", expected: true},

		// Valid DNS hostnames
		{name: "localhostname", hostname: "localhost", expected: true},
		{name: "hostname with subdomain", hostname: "api.example.com", expected: true},
		{name: "hostname with multiple subdomains", hostname: "a.b.c.example.com", expected: true},
		{name: "hostname with numbers", hostname: "server1.example.com", expected: true},
		{name: "hostname starting with number", hostname: "1server.example.com", expected: true},
		{name: "all numeric label", hostname: "123.example.com", expected: true},
		{name: "hostname with hyphen", hostname: "my-server.example.com", expected: true},
		{name: "hostname with multiple hyphens", hostname: "my-cool-server.example.com", expected: true},
		{name: "single character label", hostname: "a.b.c", expected: true},
		{name: "single character hostname", hostname: "a", expected: true},

		// Invalid DNS hostnames - hyphen rules
		{name: "label starting with hyphen", hostname: "-example.com", expected: false},
		{name: "label ending with hyphen", hostname: "example-.com", expected: false},
		{name: "label starting and ending with hyphen", hostname: "-example-.com", expected: false},
		{name: "only hyphen label", hostname: "-.com", expected: false},

		// Invalid DNS hostnames - special characters
		{name: "hostname with underscore", hostname: "my_server.example.com", expected: false},
		{name: "hostname with space", hostname: "my server.example.com", expected: false},
		{name: "hostname with at symbol", hostname: "user@example.com", expected: false},
		{name: "hostname with exclamation", hostname: "example!.com", expected: false},

		// Invalid DNS hostnames - empty labels
		{name: "empty label (double dot)", hostname: "example..com", expected: false},
		{name: "leading dot", hostname: ".example.com", expected: false},
		{name: "trailing dot only", hostname: "example.com.", expected: false},

		// Length limits
		{name: "label exactly 63 chars", hostname: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.com", expected: true},
		{name: "label 64 chars (too long)", hostname: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.com", expected: false},

		// Real-world examples
		{name: "fleet server URL", hostname: "fleet.example.com", expected: true},
		{name: "AWS endpoint", hostname: "s3.us-west-2.amazonaws.com", expected: true},
		{name: "internal hostname", hostname: "db-primary-01.internal", expected: true},
		{name: "gibberish", hostname: "asdfasdfasdfashttps://lucas-fleet.ngrok.app", expected: false},
		{name: "gibberish II", hostname: "asdfasdfasdfashttps://lucas-fleet.ngrok.app:9800", expected: false},
		{name: "hostname with port", hostname: "example:8080", expected: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result := validateAddress(tc.hostname)
			assert.Equal(t, tc.expected, result, "isValidHostnameAndPort(%q) = %v, want %v", tc.hostname, result, tc.expected)
		})
	}
}

// TestModifyAppConfigGoogleCalendarAPIKey tests that Google Calendar API keys
// are preserved when omitted from the request, and replaced (not merged) when provided.
func TestModifyAppConfigGoogleCalendarAPIKey(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil)

	// Initial config with Google Calendar integration
	dsAppConfig := &fleet.AppConfig{
		OrgInfo: fleet.OrgInfo{
			OrgName: "Test",
		},
		ServerSettings: fleet.ServerSettings{
			ServerURL: "https://example.org",
		},
		Integrations: fleet.Integrations{
			GoogleCalendar: []*fleet.GoogleCalendarIntegration{
				{
					Domain: "example.com",
					ApiKey: fleet.GoogleCalendarApiKey{Values: map[string]string{
						fleet.GoogleCalendarEmail:      "test@example.com",
						fleet.GoogleCalendarPrivateKey: "original-private-key",
						"project_id":                   "original-project",
					}},
				},
			},
		},
	}

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return dsAppConfig.Copy(), nil
	}
	ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
		*dsAppConfig = *conf
		return nil
	}
	ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error {
		return nil
	}
	ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
		return []*fleet.VPPTokenDB{}, nil
	}
	ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) {
		return []*fleet.ABMToken{}, nil
	}

	admin := &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})

	t.Run("preserve API key when omitted (no changes)", func(t *testing.T) {
		// Reset to original state
		dsAppConfig.Integrations.GoogleCalendar[0].Domain = "example.com"
		dsAppConfig.Integrations.GoogleCalendar[0].ApiKey = fleet.GoogleCalendarApiKey{Values: map[string]string{
			fleet.GoogleCalendarEmail:      "test@example.com",
			fleet.GoogleCalendarPrivateKey: "original-private-key",
			"project_id":                   "original-project",
		}}

		// Update without including api_key_json (simulates frontend sending masked value)
		updateJSON := `{
			"integrations": {
				"google_calendar": [{
					"domain": "example.com"
				}]
			}
		}`

		updatedAppConfig, err := svc.ModifyAppConfig(ctx, []byte(updateJSON), fleet.ApplySpecOptions{})
		require.NoError(t, err)

		// API key should be preserved (check datastore, not returned config which is obfuscated)
		require.Len(t, dsAppConfig.Integrations.GoogleCalendar, 1)
		require.Equal(t, "example.com", dsAppConfig.Integrations.GoogleCalendar[0].Domain)
		require.Equal(t, "test@example.com", dsAppConfig.Integrations.GoogleCalendar[0].ApiKey.Values[fleet.GoogleCalendarEmail])
		require.Equal(t, "original-private-key", dsAppConfig.Integrations.GoogleCalendar[0].ApiKey.Values[fleet.GoogleCalendarPrivateKey])
		require.Equal(t, "original-project", dsAppConfig.Integrations.GoogleCalendar[0].ApiKey.Values["project_id"])

		// Returned config should be obfuscated (masked)
		require.True(t, updatedAppConfig.Integrations.GoogleCalendar[0].ApiKey.IsMasked())
	})

	t.Run("preserve API key when updating only domain", func(t *testing.T) {
		// Reset to original state
		dsAppConfig.Integrations.GoogleCalendar[0].Domain = "example.com"
		dsAppConfig.Integrations.GoogleCalendar[0].ApiKey = fleet.GoogleCalendarApiKey{Values: map[string]string{
			fleet.GoogleCalendarEmail:      "test@example.com",
			fleet.GoogleCalendarPrivateKey: "original-private-key",
			"project_id":                   "original-project",
		}}

		// Update only domain, omit api_key_json
		updateJSON := `{
			"integrations": {
				"google_calendar": [{
					"domain": "newdomain.com"
				}]
			}
		}`

		updatedAppConfig, err := svc.ModifyAppConfig(ctx, []byte(updateJSON), fleet.ApplySpecOptions{})
		require.NoError(t, err)

		// Domain should be updated, API key preserved (check datastore)
		require.Len(t, dsAppConfig.Integrations.GoogleCalendar, 1)
		require.Equal(t, "newdomain.com", dsAppConfig.Integrations.GoogleCalendar[0].Domain)
		require.Equal(t, "test@example.com", dsAppConfig.Integrations.GoogleCalendar[0].ApiKey.Values[fleet.GoogleCalendarEmail])
		require.Equal(t, "original-private-key", dsAppConfig.Integrations.GoogleCalendar[0].ApiKey.Values[fleet.GoogleCalendarPrivateKey])
		require.Equal(t, "original-project", dsAppConfig.Integrations.GoogleCalendar[0].ApiKey.Values["project_id"])

		// Returned config should be obfuscated (masked)
		require.True(t, updatedAppConfig.Integrations.GoogleCalendar[0].ApiKey.IsMasked())
	})

	t.Run("replace API key when new one provided (not merge)", func(t *testing.T) {
		// Reset to original state
		dsAppConfig.Integrations.GoogleCalendar[0].Domain = "example.com"
		dsAppConfig.Integrations.GoogleCalendar[0].ApiKey = fleet.GoogleCalendarApiKey{Values: map[string]string{
			fleet.GoogleCalendarEmail:      "test@example.com",
			fleet.GoogleCalendarPrivateKey: "original-private-key",
			"project_id":                   "original-project",
		}}

		// Provide new API key with different fields
		updateJSON := `{
			"integrations": {
				"google_calendar": [{
					"domain": "example.com",
					"api_key_json": {
						"client_email": "new@example.com",
						"private_key": "new-private-key",
						"new_field": "new-value"
					}
				}]
			}
		}`

		updatedAppConfig, err := svc.ModifyAppConfig(ctx, []byte(updateJSON), fleet.ApplySpecOptions{})
		require.NoError(t, err)

		// API key should be completely replaced (not merged) - check datastore
		require.Len(t, dsAppConfig.Integrations.GoogleCalendar, 1)
		require.Equal(t, "example.com", dsAppConfig.Integrations.GoogleCalendar[0].Domain)
		require.Equal(t, "new@example.com", dsAppConfig.Integrations.GoogleCalendar[0].ApiKey.Values[fleet.GoogleCalendarEmail])
		require.Equal(t, "new-private-key", dsAppConfig.Integrations.GoogleCalendar[0].ApiKey.Values[fleet.GoogleCalendarPrivateKey])
		require.Equal(t, "new-value", dsAppConfig.Integrations.GoogleCalendar[0].ApiKey.Values["new_field"])
		// Old fields should NOT be present (confirms replacement, not merge)
		_, hasOldProject := dsAppConfig.Integrations.GoogleCalendar[0].ApiKey.Values["project_id"]
		require.False(t, hasOldProject, "old project_id should not be present after replacement")

		// Returned config should be obfuscated (masked)
		require.True(t, updatedAppConfig.Integrations.GoogleCalendar[0].ApiKey.IsMasked())
	})

	t.Run("validation passes with preserved API key", func(t *testing.T) {
		// Reset to valid state
		dsAppConfig.Integrations.GoogleCalendar[0].Domain = "example.com"
		dsAppConfig.Integrations.GoogleCalendar[0].ApiKey = fleet.GoogleCalendarApiKey{Values: map[string]string{
			fleet.GoogleCalendarEmail:      "valid@example.com",
			fleet.GoogleCalendarPrivateKey: "-----BEGIN PRIVATE KEY-----\nvalid-key\n-----END PRIVATE KEY-----",
		}}

		// Update without api_key_json (should preserve valid key and pass validation)
		updateJSON := `{
			"integrations": {
				"google_calendar": [{
					"domain": "example.com"
				}]
			}
		}`

		updatedAppConfig, err := svc.ModifyAppConfig(ctx, []byte(updateJSON), fleet.ApplySpecOptions{})
		require.NoError(t, err)

		// Should succeed with preserved API key (check datastore)
		require.Len(t, dsAppConfig.Integrations.GoogleCalendar, 1)
		require.Equal(t, "valid@example.com", dsAppConfig.Integrations.GoogleCalendar[0].ApiKey.Values[fleet.GoogleCalendarEmail])
		require.Equal(t, "-----BEGIN PRIVATE KEY-----\nvalid-key\n-----END PRIVATE KEY-----", dsAppConfig.Integrations.GoogleCalendar[0].ApiKey.Values[fleet.GoogleCalendarPrivateKey])

		// Returned config should be obfuscated (masked)
		require.True(t, updatedAppConfig.Integrations.GoogleCalendar[0].ApiKey.IsMasked())
	})

	t.Run("preserve API key when masked value sent", func(t *testing.T) {
		// Reset to original state
		dsAppConfig.Integrations.GoogleCalendar[0].Domain = "example.com"
		dsAppConfig.Integrations.GoogleCalendar[0].ApiKey = fleet.GoogleCalendarApiKey{Values: map[string]string{
			fleet.GoogleCalendarEmail:      "test@example.com",
			fleet.GoogleCalendarPrivateKey: "original-private-key",
			"project_id":                   "original-project",
		}}

		// Send masked api_key_json (simulates frontend sending back obfuscated value)
		updateJSON := `{
			"integrations": {
				"google_calendar": [{
					"domain": "example.com",
					"api_key_json": "********"
				}]
			}
		}`

		updatedAppConfig, err := svc.ModifyAppConfig(ctx, []byte(updateJSON), fleet.ApplySpecOptions{})
		require.NoError(t, err)

		// API key should be preserved, not overwritten with masked values (check datastore)
		require.Len(t, dsAppConfig.Integrations.GoogleCalendar, 1)
		require.Equal(t, "example.com", dsAppConfig.Integrations.GoogleCalendar[0].Domain)
		require.Equal(t, "test@example.com", dsAppConfig.Integrations.GoogleCalendar[0].ApiKey.Values[fleet.GoogleCalendarEmail])
		require.Equal(t, "original-private-key", dsAppConfig.Integrations.GoogleCalendar[0].ApiKey.Values[fleet.GoogleCalendarPrivateKey])
		require.Equal(t, "original-project", dsAppConfig.Integrations.GoogleCalendar[0].ApiKey.Values["project_id"])

		// Returned config should be obfuscated (masked)
		require.True(t, updatedAppConfig.Integrations.GoogleCalendar[0].ApiKey.IsMasked())
	})
}

func TestModifyAppConfigGoogleWorkspace(t *testing.T) {
	ds := new(mock.Store)
	// Google Workspace IdP is premium-only.
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}})

	gwIntegration := []*fleet.GoogleWorkspaceIntegration{
		{
			Domain:                "example.com",
			ImpersonatedUserEmail: "admin@example.com",
			ApiKey: fleet.GoogleCalendarApiKey{Values: map[string]string{
				fleet.GoogleCalendarEmail:      "svc@example.com",
				fleet.GoogleCalendarPrivateKey: "original-private-key",
			}},
		},
	}

	dsAppConfig := &fleet.AppConfig{
		OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
		ServerSettings: fleet.ServerSettings{ServerURL: "https://example.org"},
		Integrations: fleet.Integrations{
			GoogleWorkspace: gwIntegration,
		},
	}

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return dsAppConfig.Copy(), nil
	}
	ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
		*dsAppConfig = *conf
		return nil
	}
	ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error { return nil }
	ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
		return []*fleet.VPPTokenDB{}, nil
	}
	ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) {
		return []*fleet.ABMToken{}, nil
	}

	admin := &fleet.User{GlobalRole: new(fleet.RoleAdmin)}
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})

	reset := func() {
		dsAppConfig.Integrations.GoogleWorkspace = gwIntegration
	}

	t.Run("preserve API key when omitted, update other fields", func(t *testing.T) {
		reset()
		updateJSON := `{
			"integrations": {
				"google_workspace": [{
					"domain": "newdomain.com",
					"impersonated_user_email": "newadmin@example.com"
				}]
			}
		}`
		updated, err := svc.ModifyAppConfig(ctx, []byte(updateJSON), fleet.ApplySpecOptions{})
		require.NoError(t, err)
		require.Len(t, dsAppConfig.Integrations.GoogleWorkspace, 1)
		require.Equal(t, "newdomain.com", dsAppConfig.Integrations.GoogleWorkspace[0].Domain)
		require.Equal(t, "newadmin@example.com", dsAppConfig.Integrations.GoogleWorkspace[0].ImpersonatedUserEmail)
		require.Equal(t, "original-private-key", dsAppConfig.Integrations.GoogleWorkspace[0].ApiKey.Values[fleet.GoogleCalendarPrivateKey])
		require.True(t, updated.Integrations.GoogleWorkspace[0].ApiKey.IsMasked())
	})

	t.Run("validation rejects missing impersonated_user_email", func(t *testing.T) {
		reset()
		updateJSON := `{
			"integrations": {
				"google_workspace": [{
					"domain": "example.com",
					"impersonated_user_email": "",
					"api_key_json": {"client_email": "svc@example.com", "private_key": "k"}
				}]
			}
		}`
		_, err := svc.ModifyAppConfig(ctx, []byte(updateJSON), fleet.ApplySpecOptions{})
		require.Error(t, err)
		require.Contains(t, err.Error(), "impersonated_user_email")
	})

	t.Run("validation rejects more than one integration", func(t *testing.T) {
		reset()
		updateJSON := `{
			"integrations": {
				"google_workspace": [
					{"domain": "a.com", "impersonated_user_email": "admin@a.com", "api_key_json": {"client_email": "s@a.com", "private_key": "k"}},
					{"domain": "b.com", "impersonated_user_email": "admin@b.com", "api_key_json": {"client_email": "s@b.com", "private_key": "k"}}
				]
			}
		}`
		_, err := svc.ModifyAppConfig(ctx, []byte(updateJSON), fleet.ApplySpecOptions{})
		require.Error(t, err)
		require.Contains(t, err.Error(), "google_workspace")
	})
}

func TestModifyAppConfigGoogleWorkspaceRequiresPremium(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierFree}})

	dsAppConfig := &fleet.AppConfig{
		OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
		ServerSettings: fleet.ServerSettings{ServerURL: "https://example.org"},
	}
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return dsAppConfig.Copy(), nil
	}
	saveCalled := false
	ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
		saveCalled = true
		*dsAppConfig = *conf
		return nil
	}

	admin := &fleet.User{GlobalRole: new(fleet.RoleAdmin)}
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})

	updateJSON := `{
		"integrations": {
			"google_workspace": [{
				"domain": "example.com",
				"impersonated_user_email": "admin@example.com",
				"api_key_json": {"client_email": "svc@example.com", "private_key": "k"}
			}]
		}
	}`
	_, err := svc.ModifyAppConfig(ctx, []byte(updateJSON), fleet.ApplySpecOptions{})
	require.Error(t, err)
	require.Contains(t, err.Error(), "integrations.google_workspace")
	require.Contains(t, err.Error(), "missing or invalid license")
	require.False(t, saveCalled, "config must not be saved when the premium gate rejects google_workspace")
}

type fakeServiceNow struct {
	*httptest.Server
	apiKey            string
	noDiscoverySource atomic.Bool
	hangs             atomic.Bool
	requests          atomic.Int32
}

func newFakeServiceNow(t *testing.T, apiKey string) *fakeServiceNow {
	sn := &fakeServiceNow{apiKey: apiKey}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/now/table/sys_choice", func(w http.ResponseWriter, r *http.Request) {
		if sn.noDiscoverySource.Load() {
			_, _ = w.Write([]byte(`{"result":[]}`))
			return
		}
		_, _ = w.Write([]byte(`{"result":[{"label":"Fleet"}]}`))
	})
	mux.HandleFunc("POST /api/now/identifyreconcile/query", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"result":{"items":[]}}`))
	})
	sn.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sn.requests.Add(1)
		if sn.hangs.Load() {
			<-r.Context().Done()
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("x-sn-apikey") != sn.apiKey {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"User is not authenticated","detail":"Required to provide Auth information"},"status":"failure"}`))
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(sn.Close)

	// Fleet's HTTP clients are built on http.DefaultTransport, so that's where the
	// test certificate (shared by all httptest TLS servers) has to be trusted.
	origTransport := http.DefaultTransport
	http.DefaultTransport = sn.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = origTransport })
	return sn
}

func TestModifyAppConfigServiceNow(t *testing.T) {
	ds := new(mock.Store)
	opts := &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}}
	svc, ctx := newTestService(t, ds, nil, nil, opts)
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}})

	var activities []fleet.ActivityDetails
	opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, act activity_api.ActivityDetails) error {
		// An overwrite that leaves other settings out resets them, which records their own activities.
		if strings.HasSuffix(act.ActivityName(), "_servicenow_integration") {
			activities = append(activities, act)
		}
		return nil
	}

	const apiKey = "servicenow-api-key"
	instance := newFakeServiceNow(t, apiKey)
	otherInstance := newFakeServiceNow(t, apiKey)

	dsAppConfig := &fleet.AppConfig{
		OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
		ServerSettings: fleet.ServerSettings{ServerURL: "https://example.org"},
	}
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return dsAppConfig.Copy(), nil
	}
	ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
		if conf.Integrations.ServiceNow != nil {
			assert.Empty(t, conf.Integrations.ServiceNow.APIKey, "the API key must not be saved with the app config")
		}
		*dsAppConfig = *conf
		return nil
	}
	var storedKey string
	ds.ServiceNowAPIKeyFunc = func(ctx context.Context) (string, error) {
		if storedKey == "" {
			return "", &notFoundError{}
		}
		return storedKey, nil
	}
	ds.SaveServiceNowAPIKeyFunc = func(ctx context.Context, apiKey string) error {
		storedKey = apiKey
		return nil
	}
	ds.DeleteServiceNowIntegrationFunc = func(ctx context.Context) error {
		storedKey = ""
		return nil
	}
	ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error { return nil }
	ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) { return nil, nil }
	ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) { return nil, nil }

	// The URL is stored in the app config and the key next to it, encrypted.
	storedConnection := func() *fleet.ServiceNowIntegration {
		if dsAppConfig.Integrations.ServiceNow == nil {
			return nil
		}
		return &fleet.ServiceNowIntegration{URL: dsAppConfig.Integrations.ServiceNow.URL, APIKey: storedKey}
	}
	setup := func(stored *fleet.ServiceNowIntegration) {
		dsAppConfig.Integrations.ServiceNow, storedKey = nil, ""
		if stored != nil {
			dsAppConfig.Integrations.ServiceNow = &fleet.ServiceNowIntegration{URL: stored.URL}
			storedKey = stored.APIKey
		}
		ds.SaveAppConfigFuncInvoked = false
		ds.SaveServiceNowAPIKeyFuncInvoked = false
		ds.DeleteServiceNowIntegrationFuncInvoked = false
		activities = nil
		instance.requests.Store(0)
		instance.noDiscoverySource.Store(false)
		instance.hangs.Store(false)
		otherInstance.requests.Store(0)
	}
	connected := func() *fleet.ServiceNowIntegration {
		return &fleet.ServiceNowIntegration{URL: instance.URL, APIKey: apiKey}
	}
	payload := func(url, key string) []byte {
		return fmt.Appendf(nil, `{"integrations": {"servicenow": {"url": %q, "api_key": %q}}}`, url, key)
	}
	requireRejected := func(t *testing.T, err error, reason string, stored *fleet.ServiceNowIntegration) {
		var invalid *fleet.InvalidArgumentError
		require.ErrorAs(t, err, &invalid)
		require.ErrorContains(t, err, "integrations.servicenow")
		require.ErrorContains(t, err, reason)
		require.False(t, ds.SaveAppConfigFuncInvoked)
		require.False(t, ds.SaveServiceNowAPIKeyFuncInvoked)
		require.Equal(t, stored, storedConnection())
	}

	t.Run("connect tests the connection and stores a trimmed URL", func(t *testing.T) {
		setup(nil)
		updated, err := svc.ModifyAppConfig(ctx, payload("  "+instance.URL+"/ ", apiKey), fleet.ApplySpecOptions{})
		require.NoError(t, err)
		require.Equal(t, connected(), storedConnection())
		require.Equal(t, &fleet.ServiceNowIntegration{URL: instance.URL}, dsAppConfig.Integrations.ServiceNow)
		require.EqualValues(t, 2, instance.requests.Load())
		require.Equal(t, instance.URL, updated.Integrations.ServiceNow.URL)
		require.Equal(t, fleet.MaskedPassword, updated.Integrations.ServiceNow.APIKey)
	})

	t.Run("absent keeps the connection", func(t *testing.T) {
		for _, body := range []string{
			`{"integrations": {"jira": [], "zendesk": []}}`,
			`{"integrations": {}}`,
			`{"org_info": {"org_name": "Renamed"}}`,
		} {
			setup(connected())
			updated, err := svc.ModifyAppConfig(ctx, []byte(body), fleet.ApplySpecOptions{})
			require.NoError(t, err, body)
			require.True(t, ds.SaveAppConfigFuncInvoked, body)
			require.Equal(t, connected(), storedConnection(), body)
			require.Zero(t, instance.requests.Load(), body)
			require.Equal(t, fleet.MaskedPassword, updated.Integrations.ServiceNow.APIKey, body)
		}
	})

	t.Run("null disconnects", func(t *testing.T) {
		setup(connected())
		updated, err := svc.ModifyAppConfig(ctx, []byte(`{"integrations": {"servicenow": null}}`), fleet.ApplySpecOptions{})
		require.NoError(t, err)
		require.Nil(t, storedConnection())
		require.Empty(t, storedKey)
		require.Nil(t, updated.Integrations.ServiceNow)
		require.Zero(t, instance.requests.Load())
	})

	t.Run("masked or omitted key is rejected when the URL changes", func(t *testing.T) {
		for _, body := range [][]byte{
			payload(otherInstance.URL, fleet.MaskedPassword),
			payload(otherInstance.URL, ""),
			fmt.Appendf(nil, `{"integrations": {"servicenow": {"url": %q}}}`, otherInstance.URL),
		} {
			for _, opts := range []fleet.ApplySpecOptions{{}, {DryRun: true}, {Overwrite: true}} {
				setup(connected())
				_, err := svc.ModifyAppConfig(ctx, body, opts)
				requireRejected(t, err, "ServiceNow API key is required when the URL changes", connected())
				require.Zero(t, otherInstance.requests.Load())
				require.Zero(t, instance.requests.Load())
			}
		}
	})

	t.Run("new URL with its key is tested", func(t *testing.T) {
		setup(connected())
		_, err := svc.ModifyAppConfig(ctx, payload(otherInstance.URL, apiKey), fleet.ApplySpecOptions{})
		require.NoError(t, err)
		require.Equal(t, &fleet.ServiceNowIntegration{URL: otherInstance.URL, APIKey: apiKey}, storedConnection())
		require.EqualValues(t, 2, otherInstance.requests.Load())
		require.Zero(t, instance.requests.Load())
	})

	t.Run("masked key without a stored key is rejected", func(t *testing.T) {
		setup(nil)
		_, err := svc.ModifyAppConfig(ctx, payload(instance.URL, fleet.MaskedPassword), fleet.ApplySpecOptions{})
		requireRejected(t, err, "ServiceNow API key is required", nil)
		require.NotContains(t, err.Error(), "when the URL changes")
		require.Zero(t, instance.requests.Load())
	})

	t.Run("unchanged connection is not tested again", func(t *testing.T) {
		for _, key := range []string{fleet.MaskedPassword, apiKey} {
			setup(connected())
			_, err := svc.ModifyAppConfig(ctx, payload(instance.URL+"/", key), fleet.ApplySpecOptions{})
			require.NoError(t, err)
			require.True(t, ds.SaveAppConfigFuncInvoked)
			require.False(t, ds.SaveServiceNowAPIKeyFuncInvoked)
			require.Equal(t, connected(), storedConnection())
			require.Zero(t, instance.requests.Load())
		}
	})

	t.Run("a failed key delete keeps the connection, and the removal can be sent again", func(t *testing.T) {
		setup(connected())
		deleteKey := ds.DeleteServiceNowIntegrationFunc
		t.Cleanup(func() { ds.DeleteServiceNowIntegrationFunc = deleteKey })
		ds.DeleteServiceNowIntegrationFunc = func(ctx context.Context) error { return errors.New("delete failed") }

		disconnect := []byte(`{"integrations": {"servicenow": null}}`)
		_, err := svc.ModifyAppConfig(ctx, disconnect, fleet.ApplySpecOptions{})
		require.ErrorContains(t, err, "delete failed")
		require.False(t, ds.SaveAppConfigFuncInvoked)
		require.Equal(t, connected(), storedConnection())

		ds.DeleteServiceNowIntegrationFunc = deleteKey
		_, err = svc.ModifyAppConfig(ctx, disconnect, fleet.ApplySpecOptions{})
		require.NoError(t, err)
		require.Nil(t, storedConnection())
		require.Empty(t, storedKey)
	})

	t.Run("connection whose key is missing needs the key again", func(t *testing.T) {
		setup(&fleet.ServiceNowIntegration{URL: instance.URL})
		_, err := svc.ModifyAppConfig(ctx, payload(instance.URL, fleet.MaskedPassword), fleet.ApplySpecOptions{})
		requireRejected(t, err, "ServiceNow API key is required", &fleet.ServiceNowIntegration{URL: instance.URL})

		_, err = svc.ModifyAppConfig(ctx, payload(instance.URL, apiKey), fleet.ApplySpecOptions{})
		require.NoError(t, err)
		require.Equal(t, connected(), storedConnection())
	})

	t.Run("new key is tested and a rejected one is not saved", func(t *testing.T) {
		setup(connected())
		_, err := svc.ModifyAppConfig(ctx, payload(instance.URL, "wrong-key"), fleet.ApplySpecOptions{})
		requireRejected(t, err, "ServiceNow rejected the API key", connected())
		require.EqualValues(t, 1, instance.requests.Load())
	})

	t.Run("instance without the Fleet discovery source is rejected", func(t *testing.T) {
		setup(nil)
		instance.noDiscoverySource.Store(true)
		_, err := svc.ModifyAppConfig(ctx, payload(instance.URL, apiKey), fleet.ApplySpecOptions{})
		requireRejected(t, err, `ServiceNow has no "Fleet" discovery source`, nil)
	})

	t.Run("instance that doesn't answer is rejected", func(t *testing.T) {
		origTimeout := serviceNowConnectionTestTimeout
		serviceNowConnectionTestTimeout = 200 * time.Millisecond
		t.Cleanup(func() { serviceNowConnectionTestTimeout = origTimeout })

		setup(connected())
		instance.hangs.Store(true)
		_, err := svc.ModifyAppConfig(ctx, payload(instance.URL, "new-key"), fleet.ApplySpecOptions{})
		requireRejected(t, err, "ServiceNow didn't respond in time", connected())
		require.NotContains(t, err.Error(), instance.URL)
	})

	t.Run("malformed URL is rejected", func(t *testing.T) {
		setup(nil)
		_, err := svc.ModifyAppConfig(ctx, payload("example.service-now.com", apiKey), fleet.ApplySpecOptions{})
		requireRejected(t, err, "ServiceNow URL", nil)
	})

	t.Run("URL is required even when one is stored", func(t *testing.T) {
		for _, body := range []string{
			`{"integrations": {"servicenow": {}}}`,
			`{"integrations": {"servicenow": {"url": " "}}}`,
			`{"integrations": {"servicenow": {"api_key": "new-key"}}}`,
		} {
			setup(connected())
			_, err := svc.ModifyAppConfig(ctx, []byte(body), fleet.ApplySpecOptions{})
			requireRejected(t, err, "ServiceNow URL is required", connected())
			require.Zero(t, instance.requests.Load(), body)
		}
	})

	t.Run("key is stored trimmed", func(t *testing.T) {
		setup(nil)
		_, err := svc.ModifyAppConfig(ctx, payload(instance.URL, " "+apiKey+"\n"), fleet.ApplySpecOptions{})
		require.NoError(t, err)
		require.Equal(t, connected(), storedConnection())

		instance.requests.Store(0)
		_, err = svc.ModifyAppConfig(ctx, payload(instance.URL, apiKey+"\n"), fleet.ApplySpecOptions{})
		require.NoError(t, err)
		require.Zero(t, instance.requests.Load(), "the same key with a trailing newline isn't a change")
	})

	t.Run("plain HTTP URL is rejected", func(t *testing.T) {
		for _, opts := range []fleet.ApplySpecOptions{{}, {DryRun: true}, {Overwrite: true}} {
			setup(nil)
			_, err := svc.ModifyAppConfig(ctx, payload("http://example.service-now.com", apiKey), opts)
			requireRejected(t, err, "ServiceNow URL must be an HTTPS URL", nil)
		}
	})

	t.Run("activity is recorded when the connection is added, edited or deleted", func(t *testing.T) {
		modify := func(body []byte, o fleet.ApplySpecOptions) {
			activities = nil
			_, _ = svc.ModifyAppConfig(ctx, body, o)
		}

		setup(nil)
		modify(payload(instance.URL, apiKey), fleet.ApplySpecOptions{DryRun: true})
		require.Empty(t, activities)
		modify(payload(instance.URL, "wrong-key"), fleet.ApplySpecOptions{})
		require.Empty(t, activities)

		modify(payload(instance.URL, apiKey), fleet.ApplySpecOptions{})
		require.Equal(t, []fleet.ActivityDetails{fleet.ActivityTypeAddedServiceNowIntegration{URL: instance.URL}}, activities)

		for _, unchanged := range [][]byte{
			payload(instance.URL, apiKey),
			payload(instance.URL+"/", fleet.MaskedPassword),
			[]byte(`{"org_info": {"org_name": "Renamed"}}`),
			payload(otherInstance.URL, "wrong-key"),
		} {
			modify(unchanged, fleet.ApplySpecOptions{})
			require.Empty(t, activities, string(unchanged))
		}

		modify(payload(otherInstance.URL, apiKey), fleet.ApplySpecOptions{})
		require.Equal(t, []fleet.ActivityDetails{fleet.ActivityTypeEditedServiceNowIntegration{URL: otherInstance.URL}}, activities)

		modify([]byte(`{"integrations": {"servicenow": null}}`), fleet.ApplySpecOptions{Overwrite: true})
		require.Equal(t, []fleet.ActivityDetails{fleet.ActivityTypeDeletedServiceNowIntegration{URL: otherInstance.URL}}, activities)
		modify([]byte(`{"integrations": {"servicenow": null}}`), fleet.ApplySpecOptions{Overwrite: true})
		require.Empty(t, activities)

		setup(&fleet.ServiceNowIntegration{URL: instance.URL, APIKey: "rotated-out-key"})
		modify(payload(instance.URL, apiKey), fleet.ApplySpecOptions{})
		require.Equal(t, []fleet.ActivityDetails{fleet.ActivityTypeEditedServiceNowIntegration{URL: instance.URL}}, activities)
	})

	t.Run("dry run validates without testing the connection or saving", func(t *testing.T) {
		setup(nil)
		instance.noDiscoverySource.Store(true)
		_, err := svc.ModifyAppConfig(ctx, payload(instance.URL, apiKey), fleet.ApplySpecOptions{DryRun: true})
		require.NoError(t, err)
		require.False(t, ds.SaveAppConfigFuncInvoked)
		require.Nil(t, storedConnection())
		require.Zero(t, instance.requests.Load())

		_, err = svc.ModifyAppConfig(ctx, payload("example.service-now.com", apiKey), fleet.ApplySpecOptions{DryRun: true})
		requireRejected(t, err, "ServiceNow URL", nil)
	})

	t.Run("overwrite", func(t *testing.T) {
		gitOps := fleet.ApplySpecOptions{Overwrite: true}

		setup(nil)
		_, err := svc.ModifyAppConfig(ctx, payload(instance.URL, apiKey), gitOps)
		require.NoError(t, err)
		require.Equal(t, connected(), storedConnection())
		require.EqualValues(t, 2, instance.requests.Load())

		instance.requests.Store(0)
		_, err = svc.ModifyAppConfig(ctx, payload(instance.URL, apiKey), gitOps)
		require.NoError(t, err)
		require.Equal(t, connected(), storedConnection())
		require.Zero(t, instance.requests.Load())

		// A fleetctl that predates the setting doesn't send the key.
		_, err = svc.ModifyAppConfig(ctx, []byte(`{"integrations": {"jira": [], "zendesk": []}}`), gitOps)
		require.NoError(t, err)
		require.Equal(t, connected(), storedConnection())

		_, err = svc.ModifyAppConfig(ctx, []byte(`{"integrations": {"servicenow": null}}`), gitOps)
		require.NoError(t, err)
		require.Nil(t, storedConnection())
	})
}

func TestModifyAppConfigServiceNowRequiresPremium(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierFree}})
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}})

	instance := newFakeServiceNow(t, "servicenow-api-key")
	// Left over from before a license downgrade. Its key is in servicenow_integrations.
	stored := fleet.ServiceNowIntegration{URL: instance.URL}

	dsAppConfig := &fleet.AppConfig{
		OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
		ServerSettings: fleet.ServerSettings{ServerURL: "https://example.org"},
	}
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return dsAppConfig.Copy(), nil
	}
	ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
		*dsAppConfig = *conf
		return nil
	}
	ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error { return nil }
	ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) { return nil, nil }
	ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) { return nil, nil }

	for _, key := range []string{"servicenow-api-key", fleet.MaskedPassword} {
		dsAppConfig.Integrations.ServiceNow = new(stored)
		_, err := svc.ModifyAppConfig(ctx,
			fmt.Appendf(nil, `{"integrations": {"servicenow": {"url": "https://other.service-now.com", "api_key": %q}}}`, key),
			fleet.ApplySpecOptions{})
		var invalid *fleet.InvalidArgumentError
		require.ErrorAs(t, err, &invalid)
		require.ErrorContains(t, err, "integrations.servicenow")
		require.ErrorContains(t, err, ErrMissingLicense.Error())
		require.False(t, ds.SaveAppConfigFuncInvoked)
		require.Equal(t, &stored, dsAppConfig.Integrations.ServiceNow)
		require.Zero(t, instance.requests.Load())
	}

	_, err := svc.ModifyAppConfig(ctx, []byte(`{"integrations": {"jira": [], "zendesk": []}}`), fleet.ApplySpecOptions{})
	require.NoError(t, err)
	require.Equal(t, &stored, dsAppConfig.Integrations.ServiceNow)

	ds.DeleteServiceNowIntegrationFunc = func(ctx context.Context) error { return nil }
	_, err = svc.ModifyAppConfig(ctx, []byte(`{"integrations": {"servicenow": null}}`), fleet.ApplySpecOptions{})
	require.NoError(t, err)
	require.Nil(t, dsAppConfig.Integrations.ServiceNow)
	require.True(t, ds.DeleteServiceNowIntegrationFuncInvoked)
	require.Zero(t, instance.requests.Load())
}

func TestModifyAppConfigGitOpsExceptionActivities(t *testing.T) {
	admin := &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}

	type exceptionActivity struct {
		name      string // activity name: "enabled_gitops_exception" or "disabled_gitops_exception"
		exception string
	}

	testCases := []struct {
		name        string
		initial     fleet.GitOpsExceptions
		patch       string
		expectFired []exceptionActivity
	}{
		{
			name:        "no change fires no activity",
			initial:     fleet.GitOpsExceptions{Labels: true, Software: false, Secrets: true},
			patch:       `{"gitops": {"exceptions": {"labels": true, "software": false, "secrets": true}}}`,
			expectFired: nil,
		},
		{
			name:    "single field flip fires one activity",
			initial: fleet.GitOpsExceptions{Labels: false, Software: false, Secrets: true},
			patch:   `{"gitops": {"exceptions": {"labels": true, "software": false, "secrets": true}}}`,
			expectFired: []exceptionActivity{
				{name: "enabled_gitops_exception", exception: "labels"},
			},
		},
		{
			name:    "multiple field flips fire one activity each, in order",
			initial: fleet.GitOpsExceptions{Labels: false, Software: true, Secrets: false},
			patch:   `{"gitops": {"exceptions": {"labels": true, "software": false, "secrets": true}}}`,
			expectFired: []exceptionActivity{
				{name: "enabled_gitops_exception", exception: "labels"},
				{name: "disabled_gitops_exception", exception: "software"},
				{name: "enabled_gitops_exception", exception: "secrets"},
			},
		},
	}

	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			ds := new(mock.Store)
			opts := &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}}
			svc, ctx := newTestService(t, ds, nil, nil, opts)
			ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})

			dsAppConfig := &fleet.AppConfig{
				OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
				ServerSettings: fleet.ServerSettings{ServerURL: "https://example.org"},
				GitOpsConfig: fleet.GitOpsConfig{
					GitopsModeEnabled: true,
					RepositoryURL:     "https://example.com/repo",
					Exceptions:        tt.initial,
				},
			}

			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return dsAppConfig, nil
			}
			ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
				*dsAppConfig = *conf
				return nil
			}
			ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error { return nil }
			ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
				return []*fleet.VPPTokenDB{}, nil
			}
			ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) {
				return []*fleet.ABMToken{}, nil
			}

			var fired []exceptionActivity
			opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, act activity_api.ActivityDetails) error {
				switch ex := act.(type) {
				case fleet.ActivityTypeEnabledGitOpsException:
					fired = append(fired, exceptionActivity{name: act.ActivityName(), exception: ex.Exception})
				case fleet.ActivityTypeDisabledGitOpsException:
					fired = append(fired, exceptionActivity{name: act.ActivityName(), exception: ex.Exception})
				}
				return nil
			}

			_, err := svc.ModifyAppConfig(ctx, []byte(tt.patch), fleet.ApplySpecOptions{})
			require.NoError(t, err)
			require.Equal(t, tt.expectFired, fired)
		})
	}

	t.Run("no activity is emitted when SaveAppConfig fails", func(t *testing.T) {
		ds := new(mock.Store)
		opts := &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}}
		svc, ctx := newTestService(t, ds, nil, nil, opts)
		ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})

		dsAppConfig := &fleet.AppConfig{
			OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
			ServerSettings: fleet.ServerSettings{ServerURL: "https://example.org"},
			GitOpsConfig: fleet.GitOpsConfig{
				GitopsModeEnabled: true,
				RepositoryURL:     "https://example.com/repo",
				Exceptions:        fleet.GitOpsExceptions{Labels: false, Software: false, Secrets: false},
			},
		}

		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) { return dsAppConfig, nil }
		ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
			return errors.New("save failed")
		}
		ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error { return nil }
		ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) { return []*fleet.VPPTokenDB{}, nil }
		ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) { return []*fleet.ABMToken{}, nil }

		var fired []exceptionActivity
		opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, act activity_api.ActivityDetails) error {
			switch ex := act.(type) {
			case fleet.ActivityTypeEnabledGitOpsException:
				fired = append(fired, exceptionActivity{name: act.ActivityName(), exception: ex.Exception})
			case fleet.ActivityTypeDisabledGitOpsException:
				fired = append(fired, exceptionActivity{name: act.ActivityName(), exception: ex.Exception})
			}
			return nil
		}

		_, err := svc.ModifyAppConfig(ctx,
			[]byte(`{"gitops": {"exceptions": {"labels": true, "software": true, "secrets": true}}}`),
			fleet.ApplySpecOptions{})
		require.Error(t, err)
		require.Empty(t, fired, "no exception activity should be emitted when SaveAppConfig fails")
	})
}

// TestModifyAppConfigGitOpsHistoricalDataDefaults guards against the bug
// where an older fleetctl (<=4.84) running gitops would wipe a deployment's
// previously-persisted historical_data sub-keys to false because the field
// was absent from its payload and the Overwrite branch couldn't tell
// "absent" from "false". Per policy, absent must always mean true.
func TestModifyAppConfigGitOpsHistoricalDataDefaults(t *testing.T) {
	admin := &fleet.User{GlobalRole: ptr.String(fleet.RoleAdmin)}

	testCases := []struct {
		name      string
		initial   fleet.HistoricalDataSettings
		payload   string
		overwrite bool
		expected  fleet.HistoricalDataSettings
	}{
		{
			name:      "overwrite: payload omits historical_data entirely (old fleetctl)",
			initial:   fleet.HistoricalDataSettings{Uptime: true, Vulnerabilities: true},
			payload:   `{"features":{"enable_software_inventory":true}}`,
			overwrite: true,
			expected:  fleet.HistoricalDataSettings{Uptime: true, Vulnerabilities: true},
		},
		{
			name:      "overwrite: payload omits historical_data, prior values were false",
			initial:   fleet.HistoricalDataSettings{Uptime: false, Vulnerabilities: false},
			payload:   `{"features":{"enable_software_inventory":true}}`,
			overwrite: true,
			expected:  fleet.HistoricalDataSettings{Uptime: true, Vulnerabilities: true},
		},
		{
			name:      "overwrite: payload sets historical_data to empty map",
			initial:   fleet.HistoricalDataSettings{Uptime: true, Vulnerabilities: true},
			payload:   `{"features":{"historical_data":{}}}`,
			overwrite: true,
			expected:  fleet.HistoricalDataSettings{Uptime: true, Vulnerabilities: true},
		},
		{
			name:      "overwrite: payload partially specifies historical_data (uptime false)",
			initial:   fleet.HistoricalDataSettings{Uptime: true, Vulnerabilities: true},
			payload:   `{"features":{"historical_data":{"uptime":false}}}`,
			overwrite: true,
			expected:  fleet.HistoricalDataSettings{Uptime: false, Vulnerabilities: true},
		},
		{
			name:      "overwrite: payload fully specifies historical_data",
			initial:   fleet.HistoricalDataSettings{Uptime: true, Vulnerabilities: true},
			payload:   `{"features":{"historical_data":{"uptime":false,"vulnerabilities":false}}}`,
			overwrite: true,
			expected:  fleet.HistoricalDataSettings{Uptime: false, Vulnerabilities: false},
		},
		{
			name:      "patch (non-overwrite): payload omits historical_data, prior values preserved",
			initial:   fleet.HistoricalDataSettings{Uptime: false, Vulnerabilities: true},
			payload:   `{"org_info":{"org_name":"Renamed"}}`,
			overwrite: false,
			expected:  fleet.HistoricalDataSettings{Uptime: false, Vulnerabilities: true},
		},
	}

	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			ds := new(mock.Store)
			opts := &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}}
			svc, ctx := newTestService(t, ds, nil, nil, opts)
			ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})

			dsAppConfig := &fleet.AppConfig{
				OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
				ServerSettings: fleet.ServerSettings{ServerURL: "https://example.org"},
				Features: fleet.Features{
					EnableHostUsers:         true,
					EnableSoftwareInventory: true,
					HistoricalData:          tt.initial,
				},
			}

			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) { return dsAppConfig, nil }
			ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
				*dsAppConfig = *conf
				return nil
			}
			ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error { return nil }
			ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) { return []*fleet.VPPTokenDB{}, nil }
			ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) { return []*fleet.ABMToken{}, nil }
			// historical_data disable flips enqueue a scrub job.
			ds.HasQueuedJobWithArgsFunc = func(ctx context.Context, name string, args json.RawMessage) (bool, error) {
				return false, nil
			}
			ds.NewJobFunc = func(ctx context.Context, job *fleet.Job) (*fleet.Job, error) { return job, nil }

			updated, err := svc.ModifyAppConfig(ctx, []byte(tt.payload), fleet.ApplySpecOptions{Overwrite: tt.overwrite})
			require.NoError(t, err)
			require.Equal(t, tt.expected, updated.Features.HistoricalData)
			require.Equal(t, tt.expected, dsAppConfig.Features.HistoricalData)
		})
	}
}

// server_settings is merged rather than replaced in overwrite mode, so a GitOps
// payload without mcp_disabled keeps the server's value.
func TestModifyAppConfigGitOpsMCPDisabled(t *testing.T) {
	admin := &fleet.User{GlobalRole: new(fleet.RoleAdmin)}

	testCases := []struct {
		name     string
		initial  bool
		payload  string
		expected bool
	}{
		{"omitted keeps it disabled", true, `{"server_settings":{"server_url":"https://example.org"}}`, true},
		{"omitted keeps it enabled", false, `{"server_settings":{"server_url":"https://example.org"}}`, false},
		{"no server_settings keeps it disabled", true, `{"org_info":{"org_name":"Renamed"}}`, true},
		{"explicit true disables it", false, `{"server_settings":{"server_url":"https://example.org","mcp_disabled":true}}`, true},
		{"explicit false enables it", true, `{"server_settings":{"server_url":"https://example.org","mcp_disabled":false}}`, false},
	}

	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			ds := new(mock.Store)
			opts := &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}}
			svc, ctx := newTestService(t, ds, nil, nil, opts)
			ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})

			dsAppConfig := &fleet.AppConfig{
				OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
				ServerSettings: fleet.ServerSettings{ServerURL: "https://example.org", MCPDisabled: tt.initial},
			}
			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) { return dsAppConfig, nil }
			ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
				*dsAppConfig = *conf
				return nil
			}
			ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error { return nil }
			ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) { return []*fleet.VPPTokenDB{}, nil }
			ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) { return []*fleet.ABMToken{}, nil }
			ds.HasQueuedJobWithArgsFunc = func(ctx context.Context, name string, args json.RawMessage) (bool, error) {
				return false, nil
			}
			ds.NewJobFunc = func(ctx context.Context, job *fleet.Job) (*fleet.Job, error) { return job, nil }

			updated, err := svc.ModifyAppConfig(ctx, []byte(tt.payload), fleet.ApplySpecOptions{Overwrite: true})
			require.NoError(t, err)
			require.Equal(t, tt.expected, updated.ServerSettings.MCPDisabled)
			require.Equal(t, tt.expected, dsAppConfig.ServerSettings.MCPDisabled)
		})
	}
}

// Unlike the rest of server_settings, ai_sessions_disabled follows the YAML in overwrite mode: a GitOps payload
// without it turns collection back on.
func TestModifyAppConfigGitOpsAISessionsDisabled(t *testing.T) {
	admin := &fleet.User{GlobalRole: new(fleet.RoleAdmin)}

	testCases := []struct {
		name      string
		initial   bool
		payload   string
		overwrite bool
		expected  bool
	}{
		{"omitted enables it", true, `{"server_settings":{"server_url":"https://example.org"}}`, true, false},
		{"no server_settings enables it", true, `{"org_info":{"org_name":"Renamed"}}`, true, false},
		{"explicit true keeps it disabled", true, `{"server_settings":{"ai_sessions_disabled":true}}`, true, true},
		{"explicit true disables it", false, `{"server_settings":{"ai_sessions_disabled":true}}`, true, true},
		{"explicit false enables it", true, `{"server_settings":{"ai_sessions_disabled":false}}`, true, false},
		{"omitted outside overwrite mode keeps it disabled", true, `{"org_info":{"org_name":"Renamed"}}`, false, true},
	}

	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			ds := new(mock.Store)
			opts := &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}}
			svc, ctx := newTestService(t, ds, nil, nil, opts)
			ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})

			dsAppConfig := &fleet.AppConfig{
				OrgInfo: fleet.OrgInfo{OrgName: "Test"},
				ServerSettings: fleet.ServerSettings{
					ServerURL:          "https://example.org",
					AISessionsDisabled: tt.initial,
					MCPDisabled:        true,
				},
			}
			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) { return dsAppConfig, nil }
			ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
				*dsAppConfig = *conf
				return nil
			}
			ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error { return nil }
			ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) { return []*fleet.VPPTokenDB{}, nil }
			ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) { return []*fleet.ABMToken{}, nil }
			ds.HasQueuedJobWithArgsFunc = func(ctx context.Context, name string, args json.RawMessage) (bool, error) {
				return false, nil
			}
			ds.NewJobFunc = func(ctx context.Context, job *fleet.Job) (*fleet.Job, error) { return job, nil }

			updated, err := svc.ModifyAppConfig(ctx, []byte(tt.payload), fleet.ApplySpecOptions{Overwrite: tt.overwrite})
			require.NoError(t, err)
			require.Equal(t, tt.expected, updated.ServerSettings.AISessionsDisabled)
			require.Equal(t, tt.expected, dsAppConfig.ServerSettings.AISessionsDisabled)
			// The reset is scoped to ai_sessions_disabled: its siblings are still kept when omitted.
			require.True(t, dsAppConfig.ServerSettings.MCPDisabled)
			require.Equal(t, "https://example.org", dsAppConfig.ServerSettings.ServerURL)
		})
	}
}

// TestDiffStringSlices covers the helper that computes per-value added/removed activity emissions for the Entra
// tenant ID and client ID allowlists, including the deduplication that prevents a repeated config entry from
// producing duplicate activities.
func TestDiffStringSlices(t *testing.T) {
	for _, tc := range []struct {
		name        string
		old         []string
		current     []string
		wantAdded   []string
		wantRemoved []string
	}{
		{"both empty", nil, nil, nil, nil},
		{"add one", nil, []string{"a"}, []string{"a"}, nil},
		{"remove one", []string{"a"}, nil, nil, []string{"a"}},
		{"no change", []string{"a", "b"}, []string{"a", "b"}, nil, nil},
		{"add and remove", []string{"a", "b"}, []string{"b", "c"}, []string{"c"}, []string{"a"}},
		{"order preserved", []string{}, []string{"c", "a", "b"}, []string{"c", "a", "b"}, nil},
		{"dedup added (repeated new entry)", nil, []string{"a", "a", "b", "a"}, []string{"a", "b"}, nil},
		{"dedup removed (repeated old entry)", []string{"a", "a", "b"}, []string{"b"}, nil, []string{"a"}},
		{"repeated unchanged entry yields nothing", []string{"a"}, []string{"a", "a"}, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			added, removed := diffStringSlices(tc.old, tc.current)
			assert.Equal(t, tc.wantAdded, added)
			assert.Equal(t, tc.wantRemoved, removed)
		})
	}
}

// TestModifyAppConfigManagedLocalAccount covers the no-team (team 0) path through PATCH /config for both managed
// local account platform toggles, which ModifyTeam doesn't handle.
func TestModifyAppConfigManagedLocalAccount(t *testing.T) {
	admin := &fleet.User{GlobalRole: new(fleet.RoleAdmin)}

	testCases := []struct {
		name               string
		freeTier           bool
		appleMDMOff        bool
		windowsMDMOff      bool
		startMacOS         bool
		startWindows       bool
		patch              string
		wantErr            string
		wantActivities     []string
		wantWindowsEnabled bool
	}{
		{
			name:        "macOS: enabling managed local account requires Apple MDM",
			appleMDMOff: true,
			patch:       `{"mdm": {"setup_experience": {"macos_managed_local_account_enabled": true}}}`,
			wantErr:     "setup_experience.macos_managed_local_account_enabled",
		},
		{
			name:           "macOS: enabling managed local account emits the enabled activity",
			patch:          `{"mdm": {"setup_experience": {"macos_managed_local_account_enabled": true}}}`,
			wantActivities: []string{"enabled_managed_local_account:darwin"},
		},
		{
			name:           "macOS: disabling managed local account emits the disabled activity",
			startMacOS:     true,
			patch:          `{"mdm": {"setup_experience": {"macos_managed_local_account_enabled": false}}}`,
			wantActivities: []string{"disabled_managed_local_account:darwin"},
		},
		{
			name:  "macOS: managed local account no-op change emits no activity",
			patch: `{"mdm": {"setup_experience": {"macos_managed_local_account_enabled": false}}}`,
		},
		{
			name:               "windows: enabling managed local account persists and fires activity",
			patch:              `{"mdm": {"setup_experience": {"windows_managed_local_account_enabled": true}}}`,
			wantActivities:     []string{"enabled_managed_local_account:windows"},
			wantWindowsEnabled: true,
		},
		{
			name:           "windows: disabling managed local account persists and fires activity",
			startWindows:   true,
			patch:          `{"mdm": {"setup_experience": {"windows_managed_local_account_enabled": false}}}`,
			wantActivities: []string{"disabled_managed_local_account:windows"},
		},
		{
			name:               "windows: null managed local account enabled means not provided",
			startWindows:       true,
			patch:              `{"mdm": {"setup_experience": {"windows_managed_local_account_enabled": null}}}`,
			wantWindowsEnabled: true,
		},
		{
			name:  "windows: managed local account no-op change fires no activity",
			patch: `{"mdm": {"setup_experience": {"windows_managed_local_account_enabled": false}}}`,
		},
		{
			name:               "enabling managed local account on both platforms in one payload fires one activity per platform",
			patch:              `{"mdm": {"setup_experience": {"macos_managed_local_account_enabled": true, "windows_managed_local_account_enabled": true}}}`,
			wantActivities:     []string{"enabled_managed_local_account:darwin", "enabled_managed_local_account:windows"},
			wantWindowsEnabled: true,
		},
		{
			name:     "windows: enabling managed local account requires premium",
			freeTier: true,
			patch:    `{"mdm": {"setup_experience": {"windows_managed_local_account_enabled": true}}}`,
			wantErr:  "missing or invalid license",
		},
		{
			name:           "windows: disabling managed local account is allowed without premium (license downgrade)",
			freeTier:       true,
			startWindows:   true,
			patch:          `{"mdm": {"setup_experience": {"windows_managed_local_account_enabled": false}}}`,
			wantActivities: []string{"disabled_managed_local_account:windows"},
		},
		{
			name:          "windows: enabling managed local account requires Windows MDM",
			windowsMDMOff: true,
			patch:         `{"mdm": {"setup_experience": {"windows_managed_local_account_enabled": true}}}`,
			wantErr:       "setup_experience.windows_managed_local_account_enabled",
		},
		{
			name:     "macOS: enabling managed local account requires premium",
			freeTier: true,
			patch:    `{"mdm": {"setup_experience": {"macos_managed_local_account_enabled": true}}}`,
			wantErr:  "missing or invalid license",
		},
		{
			name:               "windows: setting stays saveable with Apple MDM off",
			appleMDMOff:        true,
			startWindows:       true,
			patch:              `{"mdm": {"setup_experience": {"windows_managed_local_account_enabled": true}}}`,
			wantWindowsEnabled: true,
		},
		{
			name:    "account type standard requires the macOS managed local account",
			patch:   `{"mdm": {"setup_experience": {"macos_end_user_local_account_type": "standard"}}}`,
			wantErr: "macos_managed_local_account_enabled is required",
		},
		{
			name:    "unknown account type rejected",
			patch:   `{"mdm": {"setup_experience": {"macos_managed_local_account_enabled": true, "macos_end_user_local_account_type": "root"}}}`,
			wantErr: "macos_end_user_local_account_type",
		},
		{
			name:    "removed name enable_managed_local_account in setup_experience",
			patch:   `{"mdm": {"setup_experience": {"enable_managed_local_account": true}}}`,
			wantErr: `The "enable_managed_local_account" parameter is not available anymore.`,
		},
		{
			name:    "removed name Enable_Create_Local_Admin_Account in setup_experience",
			patch:   `{"mdm": {"setup_experience": {"Enable_Create_Local_Admin_Account": true}}}`,
			wantErr: `The "Enable_Create_Local_Admin_Account" parameter is not available anymore.`,
		},
		{
			name:    "removed name end_user_local_account_type in setup_experience",
			patch:   `{"mdm": {"setup_experience": {"end_user_local_account_type": "admin"}}}`,
			wantErr: `The "end_user_local_account_type" parameter is not available anymore.`,
		},
		{
			name:    "removed name enable_managed_local_account in windows_settings",
			patch:   `{"mdm": {"windows_settings": {"enable_managed_local_account": false}}}`,
			wantErr: `The "enable_managed_local_account" parameter is not available anymore.`,
		},
		{
			name:    "removed name enable_managed_local_account next to its replacement",
			patch:   `{"mdm": {"setup_experience": {"macos_managed_local_account_enabled": true, "enable_managed_local_account": true}}}`,
			wantErr: `The "enable_managed_local_account" parameter is not available anymore.`,
		},
	}

	for _, tt := range testCases {
		t.Run(tt.name, func(t *testing.T) {
			ds := new(mock.Store)
			tier := fleet.TierPremium
			if tt.freeTier {
				tier = fleet.TierFree
			}
			opts := &TestServerOpts{License: &fleet.LicenseInfo{Tier: tier}}
			// keeping Windows MDM enabled across the PATCH requires a configured WSTEP cert/key pair
			cfg := config.TestConfig()
			cfg.MDM.WindowsWSTEPIdentityCert = "testdata/server.pem"
			cfg.MDM.WindowsWSTEPIdentityKey = "testdata/server.key"
			svc, ctx := newTestServiceWithConfig(t, ds, cfg, nil, nil, opts)
			ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})

			dsAppConfig := &fleet.AppConfig{
				OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
				ServerSettings: fleet.ServerSettings{ServerURL: "https://example.org"},
			}
			dsAppConfig.MDM.EnabledAndConfigured = !tt.appleMDMOff
			dsAppConfig.MDM.WindowsEnabledAndConfigured = !tt.windowsMDMOff
			dsAppConfig.MDM.MacOSSetup.EnableManagedLocalAccount = optjson.SetBool(tt.startMacOS)
			dsAppConfig.MDM.MacOSSetup.EnableManagedLocalAccountWindows = optjson.SetBool(tt.startWindows)

			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) { return dsAppConfig, nil }
			ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
				*dsAppConfig = *conf
				return nil
			}
			ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error { return nil }
			ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) { return []*fleet.VPPTokenDB{}, nil }
			ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) { return []*fleet.ABMToken{}, nil }

			var gotActivities []string
			opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, act activity_api.ActivityDetails) error {
				switch a := act.(type) {
				case fleet.ActivityTypeEnabledManagedLocalAccount:
					gotActivities = append(gotActivities, a.ActivityName()+":"+a.Platform)
				case fleet.ActivityTypeDisabledManagedLocalAccount:
					gotActivities = append(gotActivities, a.ActivityName()+":"+a.Platform)
				}
				return nil
			}

			_, err := svc.ModifyAppConfig(ctx, []byte(tt.patch), fleet.ApplySpecOptions{})

			if tt.wantErr != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), tt.wantErr)
				require.Empty(t, gotActivities)
				require.False(t, ds.SaveAppConfigFuncInvoked, "config should not have been saved")
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.wantActivities, gotActivities)
			require.Equal(t, tt.wantWindowsEnabled, dsAppConfig.MDM.MacOSSetup.EnableManagedLocalAccountWindows.Value)
		})
	}
}

func TestProcessAppleOSUpdateSettingsDeadlineDays(t *testing.T) {
	ctx := context.Background()
	lic := &fleet.LicenseInfo{Tier: fleet.TierPremium}

	// sentinel is returned by the override so the change is observable without
	// standing up the activity service: reaching the override means the settings
	// were considered changed.
	sentinel := errors.New("override invoked")

	newSvc := func(called *bool) *Service {
		svc := &Service{ds: new(mock.Store)}
		svc.SetEnterpriseOverrides(fleet.EnterpriseOverrides{
			MDMAppleEditedAppleOSUpdates: func(ctx context.Context, teamID *uint, appleDevice fleet.AppleDevice,
				updates fleet.AppleOSUpdateSettings,
			) error {
				*called = true
				return sentinel
			},
		})
		return svc
	}

	latest := func(days optjson.Int) fleet.AppleOSUpdateSettings {
		return fleet.AppleOSUpdateSettings{
			MinimumVersion: optjson.SetString(fleet.AppleOSUpdateLatestVersion),
			DeadlineDays:   days,
		}
	}

	cases := []struct {
		name        string
		old         fleet.AppleOSUpdateSettings
		new         fleet.AppleOSUpdateSettings
		wantUpdated bool
	}{
		{
			name:        "deadline_days changed",
			old:         latest(optjson.SetInt(14)),
			new:         latest(optjson.SetInt(7)),
			wantUpdated: true,
		},
		{
			name:        "deadline_days set from unset",
			old:         latest(optjson.Int{}),
			new:         latest(optjson.SetInt(14)),
			wantUpdated: true,
		},
		{
			name:        "deadline_days cleared to null",
			old:         latest(optjson.SetInt(14)),
			new:         latest(optjson.Int{Set: true, Valid: false}),
			wantUpdated: true,
		},
		{
			name:        "nothing changed",
			old:         latest(optjson.SetInt(14)),
			new:         latest(optjson.SetInt(14)),
			wantUpdated: false,
		},
		{
			name:        "minimum_version changed",
			old:         latest(optjson.SetInt(14)),
			new:         fleet.AppleOSUpdateSettings{MinimumVersion: optjson.SetString("15.7.8"), Deadline: optjson.SetString("2026-09-01")},
			wantUpdated: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var called bool
			svc := newSvc(&called)

			err := svc.processAppleOSUpdateSettings(ctx, lic, fleet.MacOS, tc.old, tc.new)
			if tc.wantUpdated {
				require.ErrorIs(t, err, sentinel, "expected the OS updates change to be detected")
				require.True(t, called)
			} else {
				require.NoError(t, err)
				require.False(t, called, "expected no update for unchanged settings")
			}
		})
	}
}

func TestModifyAppConfigWindowsEnrollment(t *testing.T) {
	admin := &fleet.User{GlobalRole: new(fleet.RoleAdmin)}
	teamID := uint(7)

	type testCase struct {
		name           string
		licenseTier    string
		payload        string
		currentTeamID  *uint
		expectErr      string
		expectSet      bool
		expectSetTo    *uint
		expectActivity bool
		// expectStoredName is the default_fleet value the saved app config JSON must carry
		expectStoredName string
	}
	testCases := []testCase{
		{
			name:             "set to existing fleet",
			licenseTier:      fleet.TierPremium,
			payload:          `{"mdm":{"windows_automatic_enrollment":{"default_fleet":"Workstations"}}}`,
			expectSet:        true,
			expectSetTo:      &teamID,
			expectActivity:   true,
			expectStoredName: "Workstations",
		},
		{
			name:             "unchanged value writes nothing",
			licenseTier:      fleet.TierPremium,
			payload:          `{"mdm":{"windows_automatic_enrollment":{"default_fleet":"Workstations"}}}`,
			currentTeamID:    &teamID,
			expectSet:        false,
			expectActivity:   false,
			expectStoredName: "Workstations",
		},
		{
			name:           "clear with empty string",
			licenseTier:    fleet.TierPremium,
			payload:        `{"mdm":{"windows_automatic_enrollment":{"default_fleet":""}}}`,
			currentTeamID:  &teamID,
			expectSet:      true,
			expectSetTo:    nil,
			expectActivity: true,
		},
		{
			name:           "clear with Unassigned",
			licenseTier:    fleet.TierPremium,
			payload:        `{"mdm":{"windows_automatic_enrollment":{"default_fleet":"Unassigned"}}}`,
			currentTeamID:  &teamID,
			expectSet:      true,
			expectSetTo:    nil,
			expectActivity: true,
		},
		{
			name:           "clear with Unassigned in a different case",
			licenseTier:    fleet.TierPremium,
			payload:        `{"mdm":{"windows_automatic_enrollment":{"default_fleet":"unassigned"}}}`,
			currentTeamID:  &teamID,
			expectSet:      true,
			expectSetTo:    nil,
			expectActivity: true,
		},
		{
			name:           "clear with Unassigned when already cleared writes nothing",
			licenseTier:    fleet.TierPremium,
			payload:        `{"mdm":{"windows_automatic_enrollment":{"default_fleet":"Unassigned"}}}`,
			expectSet:      false,
			expectActivity: false,
		},
		{
			name:           "clear with Unassigned allowed without premium",
			licenseTier:    fleet.TierFree,
			payload:        `{"mdm":{"windows_automatic_enrollment":{"default_fleet":"Unassigned"}}}`,
			currentTeamID:  &teamID,
			expectSet:      true,
			expectSetTo:    nil,
			expectActivity: true,
		},
		{
			name:        "unknown fleet name is invalid",
			licenseTier: fleet.TierPremium,
			payload:     `{"mdm":{"windows_automatic_enrollment":{"default_fleet":"Nope"}}}`,
			expectErr:   `fleet "Nope" doesn't exist`,
		},
		{
			name:        "premium required to set",
			licenseTier: fleet.TierFree,
			payload:     `{"mdm":{"windows_automatic_enrollment":{"default_fleet":"Workstations"}}}`,
			expectErr:   "missing or invalid license",
		},
		{
			name:             "unchanged value tolerated without premium",
			licenseTier:      fleet.TierFree,
			payload:          `{"mdm":{"windows_automatic_enrollment":{"default_fleet":"Workstations"}}}`,
			currentTeamID:    &teamID,
			expectSet:        false,
			expectActivity:   false,
			expectStoredName: "Workstations",
		},
		{
			name:           "omitted key is a no-op",
			licenseTier:    fleet.TierPremium,
			payload:        `{"org_info":{"org_name":"Test2"}}`,
			currentTeamID:  &teamID,
			expectSet:      false,
			expectActivity: false,
		},
		{
			name:           "null keeps the persisted setting",
			licenseTier:    fleet.TierPremium,
			payload:        `{"mdm":{"windows_automatic_enrollment":null}}`,
			currentTeamID:  &teamID,
			expectSet:      false,
			expectActivity: false,
		},
		{
			name:           "null tolerated without premium",
			licenseTier:    fleet.TierFree,
			payload:        `{"mdm":{"windows_automatic_enrollment":null}}`,
			currentTeamID:  &teamID,
			expectSet:      false,
			expectActivity: false,
		},
		{
			name:           "clear with empty string allowed without premium",
			licenseTier:    fleet.TierFree,
			payload:        `{"mdm":{"windows_automatic_enrollment":{"default_fleet":""}}}`,
			currentTeamID:  &teamID,
			expectSet:      true,
			expectSetTo:    nil,
			expectActivity: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ds := new(mock.Store)
			opts := &TestServerOpts{License: &fleet.LicenseInfo{Tier: tc.licenseTier}}
			svc, ctx := newTestService(t, ds, nil, nil, opts)
			ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})

			var activities []string
			opts.ActivityMock.NewActivityFunc = func(ctx context.Context, user *activity_api.User, act activity_api.ActivityDetails) error {
				activities = append(activities, act.ActivityName())
				return nil
			}

			dsAppConfig := &fleet.AppConfig{
				OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
				ServerSettings: fleet.ServerSettings{ServerURL: "https://example.org"},
			}
			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) { return dsAppConfig, nil }
			ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error { *dsAppConfig = *conf; return nil }
			ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error { return nil }
			ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) { return []*fleet.VPPTokenDB{}, nil }
			ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) { return []*fleet.ABMToken{}, nil }
			ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
				if name == "Workstations" {
					return &fleet.Team{ID: teamID, Name: "Workstations"}, nil
				}
				return nil, newNotFoundError()
			}
			ds.GetWindowsEnrollmentDefaultFleetFunc = func(ctx context.Context) (*uint, string, error) {
				if tc.currentTeamID != nil {
					return tc.currentTeamID, "Workstations", nil
				}
				return nil, "", nil
			}
			var setTo *uint
			ds.SetWindowsEnrollmentDefaultFleetFunc = func(ctx context.Context, id *uint) error {
				setTo = id
				return nil
			}

			_, err := svc.ModifyAppConfig(ctx, []byte(tc.payload), fleet.ApplySpecOptions{})
			if tc.expectErr != "" {
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.expectErr)
				require.False(t, ds.SaveAppConfigFuncInvoked)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.expectSet, ds.SetWindowsEnrollmentDefaultFleetFuncInvoked)
			if tc.expectSet {
				require.Equal(t, tc.expectSetTo, setTo)
			}
			if tc.expectActivity {
				require.Contains(t, activities, "edited_windows_enrollment_default_fleet")
			} else {
				require.NotContains(t, activities, "edited_windows_enrollment_default_fleet")
			}
			require.Equal(t, tc.expectStoredName, dsAppConfig.MDM.WindowsAutomaticEnrollment.Value.DefaultFleet,
				"the app config JSON must store the canonical fleet name")
		})
	}
}

// Flipping either Apple Business enrollment restriction changes which hosts are
// eligible for SCEP renewal, so the stored exclusions and any in-flight renewals
// have to be dropped for the next cron run to re-evaluate every host.
func TestModifyAppConfigAppleBusinessEnrollmentCertRenewals(t *testing.T) {
	admin := &fleet.User{GlobalRole: new(fleet.RoleAdmin)}

	testCases := []struct {
		name             string
		oldOnlyAB        bool
		oldAttestation   bool
		payload          string
		expectResetRenew bool
		expectActivity   string
		expectNoActivity string
	}{
		{
			name:             "enabling Apple Business only resets renewals",
			payload:          `{"mdm":{"only_allow_apple_business_enrollment":true}}`,
			expectResetRenew: true,
			expectActivity:   "enabled_apple_business_only_enrollment",
		},
		{
			name:             "disabling Apple Business only resets renewals",
			oldOnlyAB:        true,
			payload:          `{"mdm":{"only_allow_apple_business_enrollment":false}}`,
			expectResetRenew: true,
			expectActivity:   "disabled_apple_business_only_enrollment",
		},
		{
			// Hardware attestation is the other half of IsAppleMDMSCEPBlocked, so it
			// changes renewal eligibility on its own, with no activity of its own.
			name:             "toggling hardware attestation resets renewals",
			payload:          `{"mdm":{"apple_require_hardware_attestation":true}}`,
			expectResetRenew: true,
			expectNoActivity: "enabled_apple_business_only_enrollment",
		},
		{
			name:             "re-saving the same values is a no-op",
			oldOnlyAB:        true,
			oldAttestation:   true,
			payload:          `{"mdm":{"only_allow_apple_business_enrollment":true,"apple_require_hardware_attestation":true}}`,
			expectResetRenew: false,
			expectNoActivity: "enabled_apple_business_only_enrollment",
		},
		{
			name:             "an unrelated change leaves renewals alone",
			payload:          `{"org_info":{"org_name":"Test2"}}`,
			expectResetRenew: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ds := new(mock.Store)
			opts := &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}}
			svc, ctx := newTestService(t, ds, nil, nil, opts)
			ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})

			var activities []string
			opts.ActivityMock.NewActivityFunc = func(ctx context.Context, user *activity_api.User, act activity_api.ActivityDetails) error {
				activities = append(activities, act.ActivityName())
				return nil
			}

			dsAppConfig := &fleet.AppConfig{
				OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
				ServerSettings: fleet.ServerSettings{ServerURL: "https://example.org"},
				MDM: fleet.MDM{
					EnabledAndConfigured:             true,
					OnlyAllowAppleBusinessEnrollment: tc.oldOnlyAB,
					AppleRequireHardwareAttestation:  tc.oldAttestation,
				},
			}
			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) { return dsAppConfig, nil }
			ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error { *dsAppConfig = *conf; return nil }
			ds.SaveABMTokenFunc = func(ctx context.Context, tok *fleet.ABMToken) error { return nil }
			ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) { return []*fleet.VPPTokenDB{}, nil }
			ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) { return []*fleet.ABMToken{}, nil }
			ds.ClearCertRenewalExclusionsFunc = func(ctx context.Context) error { return nil }
			ds.ResetPendingCertRenewalsFunc = func(ctx context.Context) error { return nil }

			_, err := svc.ModifyAppConfig(ctx, []byte(tc.payload), fleet.ApplySpecOptions{})
			require.NoError(t, err)

			// both run together: clearing exclusions without cancelling in-flight
			// renewals would leave hosts stuck behind a renew_command_uuid.
			require.Equal(t, tc.expectResetRenew, ds.ClearCertRenewalExclusionsFuncInvoked)
			require.Equal(t, tc.expectResetRenew, ds.ResetPendingCertRenewalsFuncInvoked)

			if tc.expectActivity != "" {
				require.Contains(t, activities, tc.expectActivity)
			}
			if tc.expectNoActivity != "" {
				require.NotContains(t, activities, tc.expectNoActivity)
			}
		})
	}
}

func TestModifyAppConfigAndroidZeroTouchOnlyEnrollment(t *testing.T) {
	admin := &fleet.User{GlobalRole: new(fleet.RoleAdmin)}

	testCases := []struct {
		name              string
		tier              string
		oldZeroTouchOnly  bool
		androidConfigured bool
		payload           string
		expectErr         string
		expectStored      bool
		expectActivities  []string
	}{
		{
			name:              "premium enables it",
			tier:              fleet.TierPremium,
			androidConfigured: true,
			payload:           `{"mdm":{"only_allow_android_zero_touch_enrollment":true}}`,
			expectStored:      true,
			expectActivities:  []string{"enabled_android_zero_touch_only_enrollment"},
		},
		{
			name:             "premium enables it with Android MDM off",
			tier:             fleet.TierPremium,
			payload:          `{"mdm":{"only_allow_android_zero_touch_enrollment":true}}`,
			expectStored:     true,
			expectActivities: []string{"enabled_android_zero_touch_only_enrollment"},
		},
		{
			name:              "premium disables it",
			tier:              fleet.TierPremium,
			oldZeroTouchOnly:  true,
			androidConfigured: true,
			payload:           `{"mdm":{"only_allow_android_zero_touch_enrollment":false}}`,
			expectStored:      false,
			expectActivities:  []string{"disabled_android_zero_touch_only_enrollment"},
		},
		{
			name:              "re-saving the same value is a no-op",
			tier:              fleet.TierPremium,
			oldZeroTouchOnly:  true,
			androidConfigured: true,
			payload:           `{"mdm":{"only_allow_android_zero_touch_enrollment":true}}`,
			expectStored:      true,
		},
		{
			name:              "an unrelated change keeps it",
			tier:              fleet.TierPremium,
			oldZeroTouchOnly:  true,
			androidConfigured: true,
			payload:           `{"org_info":{"org_name":"Test2"}}`,
			expectStored:      true,
		},
		{
			name:              "free rejects it",
			tier:              fleet.TierFree,
			androidConfigured: true,
			payload:           `{"mdm":{"only_allow_android_zero_touch_enrollment":true}}`,
			expectErr:         "mdm.only_allow_android_zero_touch_enrollment",
		},
		{
			name:              "free keeps it on an unrelated change",
			tier:              fleet.TierFree,
			oldZeroTouchOnly:  true,
			androidConfigured: true,
			payload:           `{"org_info":{"org_name":"Test2"}}`,
			expectStored:      true,
		},
		{
			name:              "free can re-save the stored value",
			tier:              fleet.TierFree,
			oldZeroTouchOnly:  true,
			androidConfigured: true,
			payload:           `{"mdm":{"only_allow_android_zero_touch_enrollment":true}}`,
			expectStored:      true,
		},
		{
			name:              "free can turn it off",
			tier:              fleet.TierFree,
			oldZeroTouchOnly:  true,
			androidConfigured: true,
			payload:           `{"mdm":{"only_allow_android_zero_touch_enrollment":false}}`,
			expectStored:      false,
			expectActivities:  []string{"disabled_android_zero_touch_only_enrollment"},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			ds := new(mock.Store)
			opts := &TestServerOpts{License: &fleet.LicenseInfo{Tier: tc.tier}}
			svc, ctx := newTestService(t, ds, nil, nil, opts)
			ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})

			var activities []string
			opts.ActivityMock.NewActivityFunc = func(ctx context.Context, user *activity_api.User, act activity_api.ActivityDetails) error {
				activities = append(activities, act.ActivityName())
				return nil
			}

			dsAppConfig := &fleet.AppConfig{
				OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
				ServerSettings: fleet.ServerSettings{ServerURL: "https://example.org"},
				MDM: fleet.MDM{
					AndroidEnabledAndConfigured:         tc.androidConfigured,
					OnlyAllowAndroidZeroTouchEnrollment: tc.oldZeroTouchOnly,
				},
			}
			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) { return dsAppConfig, nil }
			ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error { *dsAppConfig = *conf; return nil }
			ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) { return []*fleet.VPPTokenDB{}, nil }
			ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) { return []*fleet.ABMToken{}, nil }

			got, err := svc.ModifyAppConfig(ctx, []byte(tc.payload), fleet.ApplySpecOptions{})
			if tc.expectErr != "" {
				require.Error(t, err)
				require.ErrorContains(t, err, tc.expectErr)
				require.ErrorContains(t, err, ErrMissingLicense.Error())
				require.False(t, ds.SaveAppConfigFuncInvoked)
				require.Empty(t, activities)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.expectStored, got.MDM.OnlyAllowAndroidZeroTouchEnrollment)
			require.Equal(t, tc.expectStored, dsAppConfig.MDM.OnlyAllowAndroidZeroTouchEnrollment)
			require.Equal(t, tc.androidConfigured, dsAppConfig.MDM.AndroidEnabledAndConfigured)
			require.Equal(t, tc.expectActivities, activities)
		})
	}
}

func TestDiskEncryptionPrecedence(t *testing.T) {
	admin := &fleet.User{GlobalRole: new(fleet.RoleAdmin)}

	// stored state: windows on, everything else off (the flat toggle reads as
	// the AND of the four, so it's false)
	mixedStored := func() fleet.MDM {
		return fleet.MDM{
			EnableDiskEncryption: optjson.SetBool(false),
			MacOSSettings: fleet.MacOSSettings{
				EnableDiskEncryption:          optjson.SetBool(false),
				EnableEscrowDiskEncryptionKey: optjson.SetBool(false),
			},
			WindowsSettings: fleet.WindowsSettings{EnableDiskEncryption: optjson.SetBool(true)},
			LinuxSettings:   fleet.LinuxSettings{EnableEscrowDiskEncryptionKey: optjson.SetBool(false)},
		}
	}
	allOff := func() fleet.MDM {
		m := mixedStored()
		m.WindowsSettings.EnableDiskEncryption = optjson.SetBool(false)
		return m
	}

	for _, tc := range []struct {
		name          string
		stored        fleet.MDM
		payload       string
		expectedError string
		check         func(t *testing.T, mdm fleet.MDM)
	}{
		{
			name:   "changing flat and per-platform to disagreeing values conflicts",
			stored: mixedStored(),
			payload: `{"mdm": {"enable_disk_encryption": true,
				"windows_settings": {"enable_disk_encryption": false}}}`,
			expectedError: "conflicts with per-platform disk encryption settings",
		},
		{
			name:   "per-platform change wins over an unchanged flat toggle",
			stored: allOff(),
			payload: `{"mdm": {"enable_disk_encryption": false,
				"windows_settings": {"enable_disk_encryption": true}}}`,
			check: func(t *testing.T, mdm fleet.MDM) {
				require.True(t, mdm.WindowsSettings.EnableDiskEncryption.Value)
				require.False(t, mdm.MacOSSettings.EnableDiskEncryption.Value)
				require.False(t, mdm.LinuxSettings.EnableEscrowDiskEncryptionKey.Value)
				require.False(t, mdm.EnableDiskEncryption.Value)
			},
		},
		{
			name:   "changed flat toggle wins over restated per-platform values",
			stored: mixedStored(),
			payload: `{"mdm": {"enable_disk_encryption": true,
				"windows_settings": {"enable_disk_encryption": true}}}`,
			check: func(t *testing.T, mdm fleet.MDM) {
				require.True(t, mdm.MacOSSettings.EnableDiskEncryption.Value)
				require.True(t, mdm.MacOSSettings.EnableEscrowDiskEncryptionKey.Value)
				require.True(t, mdm.WindowsSettings.EnableDiskEncryption.Value)
				require.True(t, mdm.LinuxSettings.EnableEscrowDiskEncryptionKey.Value)
				require.True(t, mdm.EnableDiskEncryption.Value)
			},
		},
		{
			name:    "flat toggle alone fans out over a mixed stored state",
			stored:  mixedStored(),
			payload: `{"mdm": {"enable_disk_encryption": false}}`,
			check: func(t *testing.T, mdm fleet.MDM) {
				require.False(t, mdm.WindowsSettings.EnableDiskEncryption.Value)
				require.False(t, mdm.EnableDiskEncryption.Value)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ds := new(mock.Store)
			cfg := config.TestConfig()
			cfg.Server.PrivateKey = "test-private-key-not-used-by-mock"
			svc, ctx := newTestServiceWithConfig(t, ds, cfg, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}})
			ctx = viewer.NewContext(ctx, viewer.Viewer{User: admin})

			dsAppConfig := &fleet.AppConfig{
				OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
				ServerSettings: fleet.ServerSettings{ServerURL: "https://example.org"},
				MDM:            tc.stored,
			}
			ds.GetCustomDiskEncryptionProfilesFunc = func(context.Context, uint) (*fleet.CustomDiskEncryptionProfiles, error) {
				return &fleet.CustomDiskEncryptionProfiles{}, nil
			}
			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return dsAppConfig, nil
			}
			ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
				*dsAppConfig = *conf
				return nil
			}
			ds.TeamByNameFunc = func(ctx context.Context, name string) (*fleet.Team, error) {
				return nil, sql.ErrNoRows
			}
			ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) {
				return []*fleet.ABMToken{}, nil
			}
			ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
				return []*fleet.VPPTokenDB{}, nil
			}

			modified, err := svc.ModifyAppConfig(ctx, []byte(tc.payload), fleet.ApplySpecOptions{})
			if tc.expectedError != "" {
				require.Error(t, err)
				require.ErrorContains(t, err, tc.expectedError)
				return
			}
			require.NoError(t, err)
			tc.check(t, modified.MDM)
			tc.check(t, dsAppConfig.MDM)
		})
	}
}

func TestAuthSettings(t *testing.T) {
	newSvc := func(t *testing.T, useOneTimeEnrollSecrets, windowsOneTimeEnrollSecrets bool) (fleet.Service, context.Context) {
		ds := new(mock.Store)
		cfg := config.TestConfig()
		cfg.MDM.AppleOneTimeEnrollSecrets = useOneTimeEnrollSecrets
		cfg.MDM.WindowsOneTimeEnrollSecrets = windowsOneTimeEnrollSecrets
		return newTestServiceWithConfig(t, ds, cfg, nil, nil)
	}

	t.Run("omitted when the flag is off", func(t *testing.T) {
		svc, ctx := newSvc(t, false, false)
		settings, err := svc.AuthSettings(test.UserContext(ctx, test.UserAdmin))
		require.NoError(t, err)
		require.Nil(t, settings)
	})

	t.Run("reported when the flag is on, to any user who can read the config", func(t *testing.T) {
		svc, ctx := newSvc(t, true, false)
		for _, user := range []*fleet.User{test.UserAdmin, test.UserObserver} {
			settings, err := svc.AuthSettings(test.UserContext(ctx, user))
			require.NoError(t, err)
			require.NotNil(t, settings)
			require.True(t, settings.MDMAppleOneTimeEnrollSecrets)
		}
	})

	t.Run("reported when only the Windows flag is on", func(t *testing.T) {
		svc, ctx := newSvc(t, false, true)
		settings, err := svc.AuthSettings(test.UserContext(ctx, test.UserAdmin))
		require.NoError(t, err)
		require.Equal(t, &fleet.AuthSettings{MDMWindowsOneTimeEnrollSecrets: true}, settings)
	})

	t.Run("reported when only the Android flag is on", func(t *testing.T) {
		ds := new(mock.Store)
		cfg := config.TestConfig()
		cfg.MDM.AndroidOneTimeEnrollSecrets = true
		svc, ctx := newTestServiceWithConfig(t, ds, cfg, nil, nil)
		settings, err := svc.AuthSettings(test.UserContext(ctx, test.UserAdmin))
		require.NoError(t, err)
		require.Equal(t, &fleet.AuthSettings{MDMAndroidOneTimeEnrollSecrets: true}, settings)
	})

	t.Run("requires an authenticated user", func(t *testing.T) {
		svc, ctx := newSvc(t, true, false)
		_, err := svc.AuthSettings(ctx)
		require.Error(t, err)
	})
}

func TestStagedUploadAvailable(t *testing.T) {
	for _, c := range []struct {
		signedURL bool
		bucket    string
		tier      string
		want      bool
	}{
		{true, "installers", fleet.TierPremium, true},
		{false, "installers", fleet.TierPremium, false},
		{true, "", fleet.TierPremium, false},
		{true, "installers", fleet.TierFree, false},
	} {
		cfg := config.TestConfig()
		cfg.S3.SoftwareInstallersSignedURL = c.signedURL
		cfg.S3.SoftwareInstallersBucket = c.bucket
		svc, ctx := newTestServiceWithConfig(t, new(mock.Store), cfg, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: c.tier}})
		require.Equal(t, c.want, svc.StagedUploadAvailable(ctx), "%+v", c)
	}
}

func TestValidateAssignmentsFleetNames(t *testing.T) {
	newSvc := func(teams ...*fleet.TeamSummary) *Service {
		ds := new(mock.Store)
		ds.TeamsSummaryFunc = func(context.Context) ([]*fleet.TeamSummary, error) {
			return teams, nil
		}
		ds.ListVPPTokensFunc = func(context.Context) ([]*fleet.VPPTokenDB, error) {
			return []*fleet.VPPTokenDB{{ID: 1, Location: "HQ"}}, nil
		}
		ds.ListABMTokensFunc = func(context.Context) ([]*fleet.ABMToken, error) {
			return []*fleet.ABMToken{{ID: 1, OrganizationName: "HQ"}}, nil
		}
		return &Service{ds: ds}
	}
	lic := &fleet.LicenseInfo{Tier: fleet.TierPremium}
	// AB takes fleet names like VPP, so it is checked with the same fleets.
	validateABM := func(svc *Service, macOSFleet string) ([]*fleet.ABMToken, *fleet.InvalidArgumentError) {
		var mdm fleet.MDM
		mdm.AppleBusinessManager = optjson.SetSlice([]fleet.MDMAppleABMAssignmentInfo{{OrganizationName: "HQ", MacOSTeam: macOSFleet}})
		invalid := &fleet.InvalidArgumentError{}
		tokens, _, err := svc.validateABMAssignments(t.Context(), &mdm, &fleet.MDM{}, invalid, lic)
		require.NoError(t, err)
		return tokens, invalid
	}

	t.Run("a fleet name in decomposed form resolves to that fleet", func(t *testing.T) {
		svc := newSvc(&fleet.TeamSummary{ID: 1, Name: "Caf\u00e9 Macs"})
		invalid := &fleet.InvalidArgumentError{}
		got, err := svc.validateVPPAssignments(t.Context(), []fleet.MDMAppleVolumePurchasingProgramInfo{
			{Location: "HQ", Teams: []string{"Cafe\u0301 Macs"}},
		}, invalid, lic)
		require.NoError(t, err)
		require.False(t, invalid.HasErrors(), invalid.Error())
		require.Equal(t, map[uint][]uint{1: {1}}, got)
	})

	t.Run("Unassigned is rejected while fleets are named Unassigned", func(t *testing.T) {
		svc := newSvc(
			&fleet.TeamSummary{ID: 1, Name: "Workstations"},
			&fleet.TeamSummary{ID: 7, Name: "unassigned"},
			&fleet.TeamSummary{ID: 8, Name: "Unassigned"},
		)
		invalid := &fleet.InvalidArgumentError{}
		got, err := svc.validateVPPAssignments(t.Context(), []fleet.MDMAppleVolumePurchasingProgramInfo{
			{Location: "HQ", Teams: []string{fleet.DisplayNameNoTeam, "Workstations"}},
		}, invalid, lic)
		require.NoError(t, err)
		require.Nil(t, got)
		require.ErrorContains(t, invalid, `fleets with the reserved name Unassigned must be renamed before you assign a VPP token to Unassigned: "Unassigned", "unassigned"`)
		_, invalid = validateABM(svc, "unassigned")
		require.ErrorContains(t, invalid, `fleets with the reserved name Unassigned must be renamed before you assign an Apple Business token to Unassigned: "Unassigned", "unassigned"`)
	})

	t.Run("AB takes Unassigned in any letter case as fleet 0", func(t *testing.T) {
		tokens, invalid := validateABM(newSvc(&fleet.TeamSummary{ID: 1, Name: "Workstations"}), "UNASSIGNED")
		require.False(t, invalid.HasErrors(), invalid.Error())
		require.Nil(t, tokens[0].MacOSDefaultTeamID)
	})

	t.Run("other fleets still work while a fleet is named Unassigned", func(t *testing.T) {
		svc := newSvc(&fleet.TeamSummary{ID: 1, Name: "Workstations"}, &fleet.TeamSummary{ID: 7, Name: "unassigned"})
		invalid := &fleet.InvalidArgumentError{}
		got, err := svc.validateVPPAssignments(t.Context(), []fleet.MDMAppleVolumePurchasingProgramInfo{
			{Location: "HQ", Teams: []string{"Workstations"}},
		}, invalid, lic)
		require.NoError(t, err)
		require.False(t, invalid.HasErrors(), invalid.Error())
		require.Equal(t, map[uint][]uint{1: {1}}, got)
	})
}

func TestValidateVPPAssignmentsManyTokensPerFleet(t *testing.T) {
	ds := new(mock.Store)
	ds.TeamsSummaryFunc = func(context.Context) ([]*fleet.TeamSummary, error) {
		return []*fleet.TeamSummary{{ID: 1, Name: "Workstations"}}, nil
	}
	ds.ListVPPTokensFunc = func(context.Context) ([]*fleet.VPPTokenDB, error) {
		return []*fleet.VPPTokenDB{{ID: 1, Location: "HQ"}, {ID: 2, Location: "EU"}}, nil
	}
	svc := &Service{ds: ds}
	lic := &fleet.LicenseInfo{Tier: fleet.TierPremium}

	t.Run("a fleet under two tokens passes", func(t *testing.T) {
		invalid := &fleet.InvalidArgumentError{}
		got, err := svc.validateVPPAssignments(t.Context(), []fleet.MDMAppleVolumePurchasingProgramInfo{
			{Location: "HQ", Teams: []string{"Workstations", fleet.DisplayNameNoTeam}},
			{Location: "EU", Teams: []string{"Workstations", fleet.DisplayNameNoTeam}},
		}, invalid, lic)
		require.NoError(t, err)
		require.False(t, invalid.HasErrors())
		require.Equal(t, map[uint][]uint{1: {1, 0}, 2: {1, 0}}, got)
	})

	t.Run("Unassigned is the same as No team", func(t *testing.T) {
		for _, name := range []string{fleet.DisplayNameNoTeam, "unassigned"} {
			invalid := &fleet.InvalidArgumentError{}
			got, err := svc.validateVPPAssignments(t.Context(), []fleet.MDMAppleVolumePurchasingProgramInfo{
				{Location: "HQ", Teams: []string{name, "Workstations"}},
			}, invalid, lic)
			require.NoError(t, err)
			require.False(t, invalid.HasErrors(), invalid.Error())
			require.Equal(t, map[uint][]uint{1: {0, 1}}, got)
		}
	})

	t.Run("All fleets can't mix with other fleets on one token", func(t *testing.T) {
		invalid := &fleet.InvalidArgumentError{}
		_, err := svc.validateVPPAssignments(t.Context(), []fleet.MDMAppleVolumePurchasingProgramInfo{
			{Location: "HQ", Teams: []string{fleet.DisplayNameAllTeams, "Workstations"}},
		}, invalid, lic)
		require.NoError(t, err)
		require.True(t, invalid.HasErrors())
	})

	t.Run("a token listed twice is rejected", func(t *testing.T) {
		invalid := &fleet.InvalidArgumentError{}
		got, err := svc.validateVPPAssignments(t.Context(), []fleet.MDMAppleVolumePurchasingProgramInfo{
			{Location: "HQ", Teams: []string{"Workstations"}},
			{Location: "EU", Teams: []string{fleet.DisplayNameNoTeam}},
			{Location: "HQ", Teams: []string{fleet.DisplayNameNoTeam}},
		}, invalid, lic)
		require.NoError(t, err)
		require.Nil(t, got)
		require.ErrorContains(t, invalid, `VPP token "HQ" is listed more than once`)
	})

	t.Run("every repeated token is reported once", func(t *testing.T) {
		invalid := &fleet.InvalidArgumentError{}
		got, err := svc.validateVPPAssignments(t.Context(), []fleet.MDMAppleVolumePurchasingProgramInfo{
			{Location: "HQ", Teams: []string{"Workstations"}},
			{Location: "EU", Teams: []string{"Workstations"}},
			{Location: "HQ", Teams: []string{fleet.DisplayNameNoTeam}},
			{Location: "EU", Teams: []string{fleet.DisplayNameNoTeam}},
			{Location: "HQ", Teams: []string{fleet.DisplayNameNoTeam}},
		}, invalid, lic)
		require.NoError(t, err)
		require.Nil(t, got)
		reason := func(loc string) map[string]string {
			return map[string]string{
				"name":   "mdm.volume_purchasing_program",
				"reason": fmt.Sprintf("Couldn't apply. VPP token %q is listed more than once. List each token once, with all of its fleets.", loc),
			}
		}
		require.Equal(t, []map[string]string{reason("HQ"), reason("EU")}, invalid.Invalid())
	})
}

func TestValidateSMTPPasswordForNewDestination(t *testing.T) {
	t.Parallel()

	stored := fleet.SMTPSettings{
		SMTPServer: "smtp.example.com", SMTPPort: 587, SMTPUserName: "user", SMTPPassword: "stored",
		SMTPAuthenticationType: fleet.AuthTypeNameUserNamePassword,
	}
	for _, c := range []struct {
		name    string
		payload string
		invalid bool
	}{
		{"unrelated field", `{"sender_address": "a@example.com"}`, false},
		{"server", `{"server": "smtp.attacker.example"}`, true},
		{"port", `{"port": 2525}`, true},
		{"user name", `{"user_name": "other"}`, true},
		{"server with the password", `{"server": "smtp2.example.com", "password": "stored"}`, false},
		{"server with a new password", `{"server": "smtp2.example.com", "password": "new"}`, false},
		{"server with the password cleared", `{"server": "smtp2.example.com", "password": ""}`, false},
		{"server without password auth", `{"server": "smtp2.example.com", "authentication_type": "authtype_none"}`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			var incoming fleet.SMTPSettings
			require.NoError(t, json.Unmarshal([]byte(c.payload), &incoming))
			merged := stored
			require.NoError(t, json.Unmarshal([]byte(c.payload), &merged))

			invalid := &fleet.InvalidArgumentError{}
			validateSMTPPasswordForNewDestination(&incoming, stored, &merged, invalid)
			require.Equal(t, c.invalid, invalid.HasErrors())
			if c.invalid {
				// The UI and fleetctl show only the reason, so it must name the field.
				require.Contains(t, invalid.Invalid()[0]["reason"], "smtp_settings.password must be provided")
			}
		})
	}

	t.Run("password auth turned on", func(t *testing.T) {
		old := stored
		old.SMTPAuthenticationType = fleet.AuthTypeNameNone
		invalid := &fleet.InvalidArgumentError{}
		validateSMTPPasswordForNewDestination(&fleet.SMTPSettings{}, old, &stored, invalid)
		require.True(t, invalid.HasErrors())
	})

	t.Run("smtp_settings not in the request", func(t *testing.T) {
		invalid := &fleet.InvalidArgumentError{}
		validateSMTPPasswordForNewDestination(nil, stored, &stored, invalid)
		require.False(t, invalid.HasErrors())
	})
}
