package service

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/contexts/viewer"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/fleetdm/fleet/v4/server/outboundauth"
	"github.com/fleetdm/fleet/v4/server/outboundauth/outboundauthtest"
	"github.com/fleetdm/fleet/v4/server/service/conditional_access_google"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/jmoiron/sqlx"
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

// recordingCloudIdentity is a CloudIdentity whose delegation check gets a token from the credentials it was built with, so a test sees which credential Fleet used.
type recordingCloudIdentity struct {
	mu     sync.Mutex
	creds  []conditional_access_google.Credentials
	tokens []string
}

func (r *recordingCloudIdentity) factory(_ context.Context, creds conditional_access_google.Credentials) (conditional_access_google.CloudIdentity, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.creds = append(r.creds, creds)
	return &recordingCloudIdentityClient{r: r, creds: creds}, nil
}

type recordingCloudIdentityClient struct {
	r     *recordingCloudIdentity
	creds conditional_access_google.Credentials
}

func (c *recordingCloudIdentityClient) CheckDelegation(ctx context.Context) error {
	if c.creds.Identity == nil {
		return nil
	}
	ts, err := c.creds.Identity.TokenSource(ctx, outboundauth.Request{Scopes: []string{c.creds.Scope()}})
	if err != nil {
		return err
	}
	tok, err := ts.Token()
	if err != nil {
		return err
	}
	c.r.mu.Lock()
	c.r.tokens = append(c.r.tokens, tok.AccessToken)
	c.r.mu.Unlock()
	return nil
}

func (c *recordingCloudIdentityClient) SetClientState(context.Context, string, fleet.GoogleConditionalAccessClientState) error {
	return nil
}

func (c *recordingCloudIdentityClient) ListDeviceUserNames(context.Context, string) ([]string, error) {
	return nil, nil
}

func (c *recordingCloudIdentityClient) FindDeviceIDs(context.Context, string) ([]string, error) {
	return nil, nil
}

func (c *recordingCloudIdentityClient) DeviceExists(context.Context, string) (bool, error) {
	return true, nil
}

type googleCAOutboundIdentityTest struct {
	svc       fleet.Service
	ctx       context.Context
	ci        *recordingCloudIdentity
	relay     *mockedGoogleConditionalAccessClient
	appConfig *fleet.AppConfig
	row       *fleet.ConditionalAccessGoogleIntegration
	key       []byte
	keyWrites int
}

func newGoogleCAOutboundIdentityTest(t *testing.T, r *outboundauth.Registry) *googleCAOutboundIdentityTest {
	g := &googleCAOutboundIdentityTest{
		ci:    &recordingCloudIdentity{},
		relay: &mockedGoogleConditionalAccessClient{},
		appConfig: &fleet.AppConfig{
			OrgInfo:        fleet.OrgInfo{OrgName: "Test"},
			ServerSettings: fleet.ServerSettings{ServerURL: "https://fleet.example.com"},
		},
	}
	ds := new(mock.Store)
	ds.AppConfigFunc = func(context.Context) (*fleet.AppConfig, error) { return g.appConfig.Copy(), nil }
	ds.SaveAppConfigFunc = func(_ context.Context, conf *fleet.AppConfig) error {
		*g.appConfig = *conf
		return nil
	}
	ds.GetGoogleConditionalAccessIntegrationFunc = func(context.Context) (*fleet.ConditionalAccessGoogleIntegration, error) {
		if g.row == nil {
			return nil, &notFoundError{}
		}
		row := *g.row
		return &row, nil
	}
	ds.SaveGoogleConditionalAccessIntegrationFunc = func(_ context.Context, row *fleet.ConditionalAccessGoogleIntegration) error {
		saved := *row
		g.row = &saved
		return nil
	}
	ds.GetAllMDMConfigAssetsByNameFunc = func(context.Context, []fleet.MDMAssetName, sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
		if g.key == nil {
			return nil, &notFoundError{}
		}
		return map[fleet.MDMAssetName]fleet.MDMConfigAsset{fleet.MDMAssetGoogleConditionalAccessServiceAccountKey: {Value: g.key}}, nil
	}
	ds.GetAllMDMConfigAssetsHashesFunc = func(context.Context, []fleet.MDMAssetName) (map[fleet.MDMAssetName]string, error) {
		if g.key == nil {
			return nil, &notFoundError{}
		}
		return map[fleet.MDMAssetName]string{fleet.MDMAssetGoogleConditionalAccessServiceAccountKey: "hash"}, nil
	}
	ds.ReplaceMDMConfigAssetsFunc = func(_ context.Context, assets []fleet.MDMConfigAsset, _ sqlx.ExtContext) error {
		g.keyWrites++
		g.key = assets[0].Value
		return nil
	}
	ds.DeleteMDMConfigAssetsByNameFunc = func(context.Context, []fleet.MDMAssetName) error {
		g.key = nil
		return nil
	}
	ds.ListVPPTokensFunc = func(context.Context) ([]*fleet.VPPTokenDB, error) { return nil, nil }
	ds.ListABMTokensFunc = func(context.Context) ([]*fleet.ABMToken, error) { return nil, nil }

	opts := &TestServerOpts{
		License: &fleet.LicenseInfo{Tier: fleet.TierPremium},
		ConditionalAccessGoogleClient: &GoogleConditionalAccessClient{
			Relay: g.relay, CloudIdentity: g.ci.factory,
		},
	}
	cfg := outboundIdentityConfig(r)
	// No server private key: a bound integration stores no key, so it doesn't need one.
	cfg.Server.PrivateKey = ""
	svc, ctx := newTestServiceWithConfig(t, ds, cfg, nil, nil, opts)
	g.svc = svc
	g.ctx = viewer.NewContext(ctx, viewer.Viewer{User: test.UserAdmin})
	return g
}

func TestGoogleConditionalAccessOutboundIdentity(t *testing.T) {
	const serviceAccountKey = `{"client_email":"sa@example.com","private_key":"k"}`

	t.Run("connect without a key, as the profile's service account", func(t *testing.T) {
		r, fake := newOutboundIdentity(t, fleet.OutboundIdentityGoogleConditionalAccess)
		g := newGoogleCAOutboundIdentityTest(t, r)
		g.key = []byte(serviceAccountKey) // stored before the binding, and ignored

		require.NoError(t, g.svc.ConnectGoogleConditionalAccess(g.ctx, "C01234abc", "", nil))
		require.Len(t, g.ci.creds, 1)
		creds := g.ci.creds[0]
		assert.Equal(t, r.Binding(fleet.OutboundIdentityGoogleConditionalAccess), creds.Identity)
		assert.Nil(t, creds.ServiceAccountKey)
		assert.Empty(t, creds.AdminEmail)
		assert.Equal(t, "C01234abc", creds.CustomerID)
		require.Len(t, g.ci.tokens, 1)
		assert.True(t, strings.HasPrefix(g.ci.tokens[0], "sa:"+outboundauthtest.ServiceAccount+":"+conditional_access_google.DevicesScope), g.ci.tokens[0])
		assert.Equal(t, []string{"sts", "generateAccessToken " + outboundauthtest.ServiceAccount}, fake.Calls())
		assert.Equal(t, 0, g.keyWrites)
		assert.JSONEq(t, serviceAccountKey, string(g.key), "the stored key is kept, unused")
		assert.Equal(t, fleet.ConditionalAccessGoogleStateConnected, g.row.State)
		require.NotNil(t, g.appConfig.Integrations.GoogleConditionalAccess)
		assert.Equal(t, "C01234abc", g.appConfig.Integrations.GoogleConditionalAccess.CustomerID)

		_, status, err := g.svc.GetGoogleConditionalAccess(g.ctx)
		require.NoError(t, err)
		assert.True(t, status.ManagedInServerConfig)

		// An update that changes the customer uses the profile too, and refuses a key.
		err = g.svc.UpdateGoogleConditionalAccess(g.ctx, nil, nil, json.RawMessage(serviceAccountKey))
		require.ErrorContains(t, err, "Google conditional access credentials are managed in the server configuration (outbound_identity binding google_conditional_access, profile google)")
		require.NoError(t, g.svc.UpdateGoogleConditionalAccess(g.ctx, new("C05678def"), nil, nil))
		assert.Equal(t, "C05678def", g.appConfig.Integrations.GoogleConditionalAccess.CustomerID)
		assert.Equal(t, 0, g.keyWrites)
		assert.JSONEq(t, serviceAccountKey, string(g.key))
	})

	t.Run("connect refuses a key", func(t *testing.T) {
		r, fake := newOutboundIdentity(t, fleet.OutboundIdentityGoogleConditionalAccess)
		g := newGoogleCAOutboundIdentityTest(t, r)
		err := g.svc.ConnectGoogleConditionalAccess(g.ctx, "C01234abc", "admin@example.com", json.RawMessage(serviceAccountKey))
		var invalid *fleet.InvalidArgumentError
		require.ErrorAs(t, err, &invalid)
		assert.Contains(t, err.Error(), "service_account_key")
		assert.Contains(t, err.Error(), "Remove service_account_key.")
		assert.Empty(t, g.ci.creds)
		assert.Empty(t, fake.Calls())
		assert.Nil(t, g.appConfig.Integrations.GoogleConditionalAccess)
	})

	t.Run("app config refuses a key and connects with the profile", func(t *testing.T) {
		r, _ := newOutboundIdentity(t, fleet.OutboundIdentityGoogleConditionalAccess)
		g := newGoogleCAOutboundIdentityTest(t, r)
		_, err := g.svc.ModifyAppConfig(g.ctx, []byte(`{"integrations": {"google_conditional_access": {"customer_id": "C01234abc", "api_key_json": `+serviceAccountKey+`}}}`), fleet.ApplySpecOptions{})
		require.ErrorContains(t, err, "integrations.google_conditional_access.api_key_json")
		require.ErrorContains(t, err, "Remove api_key_json.")
		assert.Empty(t, g.ci.creds)

		_, err = g.svc.ModifyAppConfig(g.ctx, []byte(`{"integrations": {"google_conditional_access": {"customer_id": "C01234abc"}}}`), fleet.ApplySpecOptions{})
		require.NoError(t, err)
		require.Len(t, g.ci.creds, 1)
		assert.NotNil(t, g.ci.creds[0].Identity)
		assert.Len(t, g.ci.tokens, 1)
		assert.Equal(t, 0, g.keyWrites)
		require.NotNil(t, g.row)
		assert.Equal(t, fleet.ConditionalAccessGoogleStateConnected, g.row.State)

		// The masked value a UI or GitOps round-trips is fine.
		_, err = g.svc.ModifyAppConfig(g.ctx, []byte(`{"integrations": {"google_conditional_access": {"customer_id": "C01234abc", "api_key_json": "********"}}}`), fleet.ApplySpecOptions{})
		require.NoError(t, err)
	})

	t.Run("unbound, a key is still required", func(t *testing.T) {
		g := newGoogleCAOutboundIdentityTest(t, nil)
		err := g.svc.ConnectGoogleConditionalAccess(g.ctx, "C01234abc", "admin@example.com", nil)
		require.ErrorContains(t, err, "service_account_key is required")
		err = g.svc.ConnectGoogleConditionalAccess(g.ctx, "C01234abc", "", json.RawMessage(serviceAccountKey))
		require.ErrorContains(t, err, "admin_email is required")
		_, status, err := g.svc.GetGoogleConditionalAccess(g.ctx)
		require.NoError(t, err)
		assert.False(t, status.ManagedInServerConfig)
	})
}

func TestGoogleConditionalAccessCredentials(t *testing.T) {
	settings := fleet.GoogleConditionalAccessIntegration{CustomerID: "C01234abc", AdminEmail: "admin@example.com"}

	creds := googleConditionalAccessCredentials(nil, settings, []byte("key"))
	assert.Equal(t, conditional_access_google.Credentials{ServiceAccountKey: []byte("key"), AdminEmail: "admin@example.com", CustomerID: "C01234abc"}, creds)

	r, _ := newOutboundIdentity(t, fleet.OutboundIdentityGoogleConditionalAccess)
	creds = googleConditionalAccessCredentials(r.Binding(fleet.OutboundIdentityGoogleConditionalAccess), settings, []byte("key"))
	assert.Equal(t, r.Binding(fleet.OutboundIdentityGoogleConditionalAccess), creds.Identity)
	assert.Nil(t, creds.ServiceAccountKey)
	assert.Empty(t, creds.AdminEmail)
	assert.Equal(t, "C01234abc", creds.CustomerID)
}
