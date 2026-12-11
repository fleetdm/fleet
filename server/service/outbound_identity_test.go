package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/contexts/viewer"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/fleetdm/fleet/v4/server/outboundauth"
	"github.com/fleetdm/fleet/v4/server/outboundauth/outboundauthtest"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newOutboundIdentity returns a registry with the bindings on one google profile, backed by a fake Google and a token file.
func newOutboundIdentity(t *testing.T, bindings ...string) (*outboundauth.Registry, *outboundauthtest.GoogleServer) {
	t.Helper()
	fake := outboundauthtest.NewGoogleServer(t)
	tokens := outboundauthtest.NewTokenDir(t)
	r, err := outboundauth.Load(t.Context(), "", outboundauthtest.GoogleDocument(tokens.Path(), bindings...), outboundauth.Options{HTTPClient: fake.HTTPClient()})
	require.NoError(t, err)
	return r, fake
}

// outboundIdentityConfig is the test configuration with r as the server's outbound_identity registry, as fleet serve sets it.
func outboundIdentityConfig(r *outboundauth.Registry) config.FleetConfig {
	cfg := config.TestConfig()
	cfg.OutboundIdentity.Registry = r
	return cfg
}

func TestOutboundIdentitySettings(t *testing.T) {
	ds := new(mock.Store)
	ctx := t.Context()

	svc, _ := newTestService(t, ds, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}})
	settings, err := svc.OutboundIdentitySettings(test.UserContext(ctx, test.UserAdmin))
	require.NoError(t, err)
	assert.Nil(t, settings)

	r, _ := newOutboundIdentity(t, fleet.OutboundIdentityGoogleWorkspace)
	svc, _ = newTestServiceWithConfig(t, ds, outboundIdentityConfig(r), nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}})
	settings, err = svc.OutboundIdentitySettings(test.UserContext(ctx, test.UserAdmin))
	require.NoError(t, err)
	assert.Equal(t, map[string]fleet.OutboundIdentityBinding{
		"google_workspace": {ManagedInServerConfig: true, Profile: "google", Type: "google", Principal: outboundauthtest.ServiceAccount},
	}, settings)

	// Others who can read the config don't see who Fleet acts as.
	for _, user := range []*fleet.User{test.UserObserver, test.UserMaintainer, test.UserGitOps} {
		settings, err = svc.OutboundIdentitySettings(test.UserContext(ctx, user))
		require.NoError(t, err)
		assert.Equal(t, map[string]fleet.OutboundIdentityBinding{
			"google_workspace": {ManagedInServerConfig: true, Profile: "google", Type: "google"},
		}, settings)
	}

	_, err = svc.OutboundIdentitySettings(ctx)
	require.Error(t, err)

	b, err := json.Marshal(appConfigResponse{OutboundIdentity: settings})
	require.NoError(t, err)
	assert.Contains(t, string(b), `"outbound_identity":{"google_workspace":{"managed_in_server_config":true,"profile":"google","type":"google"}}`)
}

func TestModifyAppConfigGoogleWorkspaceOutboundIdentity(t *testing.T) {
	ds := new(mock.Store)
	r, _ := newOutboundIdentity(t, fleet.OutboundIdentityGoogleWorkspace)
	svc, ctx := newTestServiceWithConfig(t, ds, outboundIdentityConfig(r), nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}})

	dsAppConfig := &fleet.AppConfig{
		OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
		ServerSettings: fleet.ServerSettings{ServerURL: "https://example.org"},
	}
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) { return dsAppConfig.Copy(), nil }
	ds.SaveAppConfigFunc = func(ctx context.Context, conf *fleet.AppConfig) error {
		*dsAppConfig = *conf
		return nil
	}
	ds.ListVPPTokensFunc = func(ctx context.Context) ([]*fleet.VPPTokenDB, error) { return nil, nil }
	ds.ListABMTokensFunc = func(ctx context.Context) ([]*fleet.ABMToken, error) { return nil, nil }
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: test.UserAdmin})

	// A key stored before the binding.
	stored := func() {
		dsAppConfig.Integrations.GoogleWorkspace = []*fleet.GoogleWorkspaceIntegration{{
			Domain: "example.com", ImpersonatedUserEmail: "admin@example.com",
			ApiKey: fleet.GoogleCalendarApiKey{Values: map[string]string{fleet.GoogleCalendarEmail: "svc@example.com", fleet.GoogleCalendarPrivateKey: "k"}},
		}}
	}

	t.Run("a key is refused", func(t *testing.T) {
		stored()
		_, err := svc.ModifyAppConfig(ctx, []byte(`{"integrations": {"google_workspace": [{"domain": "example.com", "api_key_json": {"client_email": "svc@example.com", "private_key": "k"}}]}}`), fleet.ApplySpecOptions{})
		require.Error(t, err)
		var invalid *fleet.InvalidArgumentError
		require.ErrorAs(t, err, &invalid)
		assert.Contains(t, err.Error(), "integrations.google_workspace.api_key_json")
		assert.Contains(t, err.Error(), "Google Workspace credentials are managed in the server configuration (outbound_identity binding google_workspace, profile google), so they can't be set through the API, UI or GitOps. Remove api_key_json.")
		// The dry run that fleetctl gitops sends fails the same way.
		_, err = svc.ModifyAppConfig(ctx, []byte(`{"integrations": {"google_workspace": [{"domain": "example.com", "api_key_json": {"client_email": "svc@example.com", "private_key": "k"}}]}}`), fleet.ApplySpecOptions{DryRun: true})
		require.ErrorContains(t, err, "managed in the server configuration")
	})

	t.Run("only the domain is needed, and a stored key is kept", func(t *testing.T) {
		stored()
		_, err := svc.ModifyAppConfig(ctx, []byte(`{"integrations": {"google_workspace": [{"domain": "new.example.com"}]}}`), fleet.ApplySpecOptions{})
		require.NoError(t, err)
		require.Len(t, dsAppConfig.Integrations.GoogleWorkspace, 1)
		assert.Equal(t, "new.example.com", dsAppConfig.Integrations.GoogleWorkspace[0].Domain)
		assert.Equal(t, "svc@example.com", dsAppConfig.Integrations.GoogleWorkspace[0].ApiKey.Values[fleet.GoogleCalendarEmail])
	})

	t.Run("a stored impersonated user is kept", func(t *testing.T) {
		stored()
		// The bound UI sends only the domain, and fleetctl gitops every field, so an empty impersonated user too. The stored settings stay complete, so removing the binding goes back to key-based sync.
		for _, body := range []string{
			`{"integrations": {"google_workspace": [{"domain": "example.com"}]}}`,
			`{"integrations": {"google_workspace": [{"domain": "example.com", "impersonated_user_email": ""}]}}`,
			`{"integrations": {"google_workspace": [{"domain": "example.com", "impersonated_user_email": " ", "api_key_json": null}]}}`,
		} {
			_, err := svc.ModifyAppConfig(ctx, []byte(body), fleet.ApplySpecOptions{})
			require.NoError(t, err)
			assert.Equal(t, "admin@example.com", dsAppConfig.Integrations.GoogleWorkspace[0].ImpersonatedUserEmail, body)
			assert.True(t, dsAppConfig.Integrations.IsGoogleWorkspaceConfigured(false), body)
		}

		// A new one replaces it.
		_, err := svc.ModifyAppConfig(ctx, []byte(`{"integrations": {"google_workspace": [{"domain": "example.com", "impersonated_user_email": "other@example.com"}]}}`), fleet.ApplySpecOptions{})
		require.NoError(t, err)
		assert.Equal(t, "other@example.com", dsAppConfig.Integrations.GoogleWorkspace[0].ImpersonatedUserEmail)

		// Unbound, it's stock: an empty impersonated user is refused, not filled in.
		stored()
		unbound, ctx := newTestServiceWithConfig(t, ds, config.TestConfig(), nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}})
		ctx = viewer.NewContext(ctx, viewer.Viewer{User: test.UserAdmin})
		_, err = unbound.ModifyAppConfig(ctx, []byte(`{"integrations": {"google_workspace": [{"domain": "example.com", "impersonated_user_email": "", "api_key_json": "********"}]}}`), fleet.ApplySpecOptions{})
		require.ErrorContains(t, err, "impersonated_user_email is required")
	})

	t.Run("the masked value round-trips", func(t *testing.T) {
		stored()
		_, err := svc.ModifyAppConfig(ctx, []byte(`{"integrations": {"google_workspace": [{"domain": "example.com", "impersonated_user_email": "", "api_key_json": "********"}]}}`), fleet.ApplySpecOptions{})
		require.NoError(t, err)
		assert.Equal(t, "k", dsAppConfig.Integrations.GoogleWorkspace[0].ApiKey.Values[fleet.GoogleCalendarPrivateKey])
	})

	t.Run("removing the binding goes back to the stored key", func(t *testing.T) {
		stored()
		_, err := svc.ModifyAppConfig(ctx, []byte(`{"integrations": {"google_workspace": [{"domain": "example.com"}]}}`), fleet.ApplySpecOptions{})
		require.NoError(t, err)
		unbound, ctx := newTestServiceWithConfig(t, ds, config.TestConfig(), nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}})
		ctx = viewer.NewContext(ctx, viewer.Viewer{User: test.UserAdmin})
		// The key and the impersonated user are needed again, and the stored ones serve.
		_, err = unbound.ModifyAppConfig(ctx, []byte(`{"integrations": {"google_workspace": [{"domain": "example.com", "impersonated_user_email": "admin@example.com"}]}}`), fleet.ApplySpecOptions{})
		require.NoError(t, err)
		assert.Equal(t, "svc@example.com", dsAppConfig.Integrations.GoogleWorkspace[0].ApiKey.Values[fleet.GoogleCalendarEmail])
	})

	t.Run("the domain is still required", func(t *testing.T) {
		stored()
		_, err := svc.ModifyAppConfig(ctx, []byte(`{"integrations": {"google_workspace": [{"domain": ""}]}}`), fleet.ApplySpecOptions{})
		require.ErrorContains(t, err, "domain is required")
	})

	t.Run("removing the integration works", func(t *testing.T) {
		stored()
		_, err := svc.ModifyAppConfig(ctx, []byte(`{"integrations": {"google_workspace": []}}`), fleet.ApplySpecOptions{})
		require.NoError(t, err)
		assert.Empty(t, dsAppConfig.Integrations.GoogleWorkspace)
	})
}
