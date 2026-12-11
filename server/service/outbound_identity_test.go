package service

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	activity_api "github.com/fleetdm/fleet/v4/server/activity/api"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/contexts/viewer"
	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/cryptoutil"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/fleetdm/fleet/v4/server/outboundauth"
	"github.com/fleetdm/fleet/v4/server/outboundauth/outboundauthtest"
	"github.com/fleetdm/fleet/v4/server/service/conditional_access_google"
	"github.com/fleetdm/fleet/v4/server/service/conditional_access_google/mockserver"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/golang-jwt/jwt/v4"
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

// recordingCloudIdentity is a CloudIdentity whose delegation check gets a token from the credentials it was built with, as the real client asks for one, so a test sees which credential Fleet used.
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
	ts, err := c.creds.Identity.TokenSource(ctx, outboundauth.Request{Scopes: []string{c.creds.Scope()}, Subject: c.creds.AdminEmail})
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

// proofRecorder is the relay the service calls: it keeps each proof Fleet presents and passes every call on.
type proofRecorder struct {
	conditional_access_google.Relay
	mu     sync.Mutex
	proofs []string
}

func (r *proofRecorder) FinishConnection(ctx context.Context, serverURL, customerID, secret, assertion string) error {
	r.mu.Lock()
	r.proofs = append(r.proofs, assertion)
	r.mu.Unlock()
	return r.Relay.FinishConnection(ctx, serverURL, customerID, secret, assertion)
}

func (r *proofRecorder) presented() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.proofs)
}

type googleCAOutboundIdentityTest struct {
	svc        fleet.Service
	ctx        context.Context
	ci         *recordingCloudIdentity
	relay      *mockedGoogleConditionalAccessClient
	proofs     *proofRecorder
	appConfig  *fleet.AppConfig
	row        *fleet.ConditionalAccessGoogleIntegration
	key        []byte
	keyReads   int
	keyWrites  int
	activities []string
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
	g.proofs = &proofRecorder{Relay: g.relay}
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
	guardedUpdate := func(secret string, fromStates []fleet.ConditionalAccessGoogleState, row *fleet.ConditionalAccessGoogleIntegration) (bool, error) {
		if g.row == nil || g.row.ProxyServerSecret != secret || !slices.Contains(fromStates, g.row.State) {
			return false, nil
		}
		g.row = row
		return true, nil
	}
	ds.SetGoogleConditionalAccessIntegrationStateFunc = func(
		_ context.Context, secret string, fromStates []fleet.ConditionalAccessGoogleState, toState fleet.ConditionalAccessGoogleState, errorMessage *string,
	) (bool, error) {
		return guardedUpdate(secret, fromStates, &fleet.ConditionalAccessGoogleIntegration{ProxyServerSecret: secret, State: toState, ErrorMessage: errorMessage})
	}
	ds.ClearGoogleConditionalAccessIntegrationSecretFunc = func(
		_ context.Context, secret string, fromStates []fleet.ConditionalAccessGoogleState, toState fleet.ConditionalAccessGoogleState, errorMessage *string,
	) (bool, error) {
		return guardedUpdate(secret, fromStates, &fleet.ConditionalAccessGoogleIntegration{State: toState, ErrorMessage: errorMessage})
	}
	ds.GetAllMDMConfigAssetsByNameFunc = func(context.Context, []fleet.MDMAssetName, sqlx.QueryerContext) (map[fleet.MDMAssetName]fleet.MDMConfigAsset, error) {
		g.keyReads++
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
			Relay: g.proofs, CloudIdentity: g.ci.factory,
		},
	}
	cfg := outboundIdentityConfig(r)
	if r != nil {
		// No server private key: a bound integration stores no key, so it doesn't need one.
		cfg.Server.PrivateKey = ""
	}
	svc, ctx := newTestServiceWithConfig(t, ds, cfg, nil, nil, opts)
	opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, act activity_api.ActivityDetails) error {
		g.activities = append(g.activities, act.ActivityName())
		return nil
	}
	g.svc = svc
	g.ctx = viewer.NewContext(ctx, viewer.Viewer{User: test.UserAdmin})
	return g
}

// connected starts from an integration connected for customerID, as one connected with key before the binding is.
func (g *googleCAOutboundIdentityTest) connected(customerID string, key []byte) {
	g.appConfig.Integrations.GoogleConditionalAccess = &fleet.GoogleConditionalAccessIntegration{CustomerID: customerID, AdminEmail: "admin@example.com"}
	g.row = &fleet.ConditionalAccessGoogleIntegration{ProxyServerSecret: "secret-" + customerID, State: fleet.ConditionalAccessGoogleStateConnected}
	g.key = key
}

// noRelayCalls checks that nothing was sent to fleetdm.com.
func (g *googleCAOutboundIdentityTest) noRelayCalls(t *testing.T) {
	t.Helper()
	_, starts, deregisters, _ := g.relay.calls()
	finishes, statusChecks, _ := g.relay.connectCalls()
	assert.Empty(t, starts)
	assert.Empty(t, finishes)
	assert.Empty(t, statusChecks)
	assert.Empty(t, deregisters)
}

// googleCAMockRelay sends the relay calls to the mock of fleetdm.com, whose Google surface redeems the proofs, and returns it, its URL and a count of the relay requests by path.
func (g *googleCAOutboundIdentityTest) googleCAMockRelay(t *testing.T, customerID string) (*mockserver.Server, string, func() map[string]int) {
	t.Helper()
	var mu sync.Mutex
	requests := map[string]int{}
	var mock *mockserver.Server
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			mu.Lock()
			requests[r.URL.Path]++
			mu.Unlock()
		}
		mock.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	mock = mockserver.New(mockserver.Config{Relay: true, Google: true, PublicURL: srv.URL, CustomerIDs: []string{customerID}})
	// The proof's audience is the mock's token endpoint, where the relay redeems it.
	dev_mode.SetOverride(conditional_access_google.EndpointOverrideEnv, srv.URL+"/", t)
	g.relay.passThrough(t, &GoogleConditionalAccessClient{Relay: conditional_access_google.NewRelay(srv.URL, conditional_access_google.AllowHTTP())})
	return mock, srv.URL, func() map[string]int {
		mu.Lock()
		defer mu.Unlock()
		return maps.Clone(requests)
	}
}

// proofClaims decodes a proof's claims.
func proofClaims(t *testing.T, proof string) map[string]any {
	t.Helper()
	parts := strings.Split(proof, ".")
	require.Len(t, parts, 3)
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	require.NoError(t, err)
	var claims map[string]any
	require.NoError(t, json.Unmarshal(b, &claims))
	return claims
}

func TestGoogleConditionalAccessOutboundIdentity(t *testing.T) {
	const serviceAccountKey = `{"client_email":"sa@example.com","private_key":"k"}`

	t.Run("a connected integration keeps its connection, as the profile's service account", func(t *testing.T) {
		r, fake := newOutboundIdentity(t, fleet.OutboundIdentityGoogleConditionalAccess)
		g := newGoogleCAOutboundIdentityTest(t, r)
		g.connected("C01234abc", []byte(serviceAccountKey)) // connected with a key before the binding, which is kept and ignored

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
		assert.Equal(t, 0, g.keyReads)
		assert.Equal(t, 0, g.keyWrites)
		assert.JSONEq(t, serviceAccountKey, string(g.key), "the stored key is kept, unused")
		assert.Equal(t, &fleet.ConditionalAccessGoogleIntegration{ProxyServerSecret: "secret-C01234abc", State: fleet.ConditionalAccessGoogleStateConnected}, g.row)
		require.NotNil(t, g.appConfig.Integrations.GoogleConditionalAccess)
		assert.Equal(t, fleet.GoogleConditionalAccessIntegration{CustomerID: "C01234abc"}, *g.appConfig.Integrations.GoogleConditionalAccess)
		g.noRelayCalls(t)

		_, status, err := g.svc.GetGoogleConditionalAccess(g.ctx)
		require.NoError(t, err)
		assert.True(t, status.ManagedInServerConfig)

		// An update refuses a key, and nothing changes.
		err = g.svc.UpdateGoogleConditionalAccess(g.ctx, nil, nil, json.RawMessage(serviceAccountKey))
		require.ErrorContains(t, err, "Google conditional access credentials are managed in the server configuration (outbound_identity binding google_conditional_access, profile google)")
		assert.Len(t, g.ci.creds, 1)
		assert.Equal(t, 0, g.keyWrites)
		assert.JSONEq(t, serviceAccountKey, string(g.key))
		g.noRelayCalls(t)
	})

	t.Run("with an admin email, a new connection uses domain-wide delegation and a proof Google signs", func(t *testing.T) {
		r, fake := newOutboundIdentity(t, fleet.OutboundIdentityGoogleConditionalAccess)
		g := newGoogleCAOutboundIdentityTest(t, r)
		mock, mockURL, requests := g.googleCAMockRelay(t, "C01234abc")

		require.NoError(t, g.svc.ConnectGoogleConditionalAccess(g.ctx, "C01234abc", "admin@example.com", nil))

		// The delegation check, and the read-only one that goes with a proof, use tokens for the admin.
		require.Len(t, g.ci.creds, 2)
		for _, creds := range g.ci.creds {
			assert.Equal(t, r.Binding(fleet.OutboundIdentityGoogleConditionalAccess), creds.Identity)
			assert.Equal(t, "admin@example.com", creds.AdminEmail)
			assert.Nil(t, creds.ServiceAccountKey)
		}
		require.Len(t, g.ci.tokens, 2)
		assert.True(t, strings.HasPrefix(g.ci.tokens[0], "delegated:admin@example.com:"+conditional_access_google.DevicesScope+"-"), g.ci.tokens[0])
		assert.True(t, strings.HasPrefix(g.ci.tokens[1], "delegated:admin@example.com:"+conditional_access_google.DevicesReadOnlyScope+"-"), g.ci.tokens[1])

		// The proof is signed with signJwt as the profile's service account: two delegation assertions, then the proof.
		assert.Equal(t, []string{
			"sts", "signJwt " + outboundauthtest.ServiceAccount, "token",
			"signJwt " + outboundauthtest.ServiceAccount, "token",
			"signJwt " + outboundauthtest.ServiceAccount,
		}, fake.Calls())
		signed := fake.Signed()
		require.Len(t, signed, 3)
		proof := signed[2]
		assert.Equal(t, outboundauthtest.ServiceAccount, proof.Iss)
		assert.Equal(t, "admin@example.com", proof.Sub)
		assert.Equal(t, conditional_access_google.DevicesReadOnlyScope, proof.Scope)
		assert.Equal(t, mockURL+"/token", proof.Aud)
		assert.Equal(t, int64(120), proof.Exp-proof.Iat)
		assert.NotEmpty(t, proof.Jti)
		presented := g.proofs.presented()
		require.Len(t, presented, 1)
		claims := proofClaims(t, presented[0])
		assert.Equal(t, proof.Jti, claims["jti"])
		assert.Equal(t, "admin@example.com", claims["sub"])
		assert.Len(t, claims, 7, "the claims of a key's proof")

		// The mock relay checked the proof's claims, redeemed it at its Google and registered the server.
		st := mock.State()
		require.Len(t, st.Registrations, 1)
		assert.Empty(t, st.Pending)
		assert.Regexp(t, `^[0-9]+$`, st.Registrations[0].ClientID)
		assert.Equal(t, map[string]int{"/api/v1/google-conditional-access/connect": 1, "/api/v1/google-conditional-access/connect/finish": 1}, requests())
		require.NotNil(t, g.row)
		assert.Equal(t, fleet.ConditionalAccessGoogleStateConnected, g.row.State)
		assert.Equal(t, st.Registrations[0].Secret, g.row.ProxyServerSecret)
		assert.Equal(t, fleet.GoogleConditionalAccessIntegration{CustomerID: "C01234abc", AdminEmail: "admin@example.com"}, *g.appConfig.Integrations.GoogleConditionalAccess)
		assert.Equal(t, []string{fleet.ActivityTypeAddedConditionalAccessIntegrationGoogle{}.ActivityName()}, g.activities)

		// No key is read, stored or needed, and there's no server private key.
		assert.Equal(t, 0, g.keyReads)
		assert.Equal(t, 0, g.keyWrites)
		assert.Nil(t, g.key)
	})

	t.Run("without an admin email, fleetdm.com refuses the proof, as any refusal", func(t *testing.T) {
		r, fake := newOutboundIdentity(t, fleet.OutboundIdentityGoogleConditionalAccess)
		g := newGoogleCAOutboundIdentityTest(t, r)
		mock, _, requests := g.googleCAMockRelay(t, "C01234abc")

		err := g.svc.ConnectGoogleConditionalAccess(g.ctx, "C01234abc", "", nil)
		var gwErr *fleet.GatewayError
		require.ErrorAs(t, err, &gwErr)
		assert.Equal(t, googleConditionalAccessProofWithoutDelegationMessage, gwErr.Message)

		// The service account calls Google as itself, and signs a proof without sub.
		require.Len(t, g.ci.tokens, 2)
		assert.True(t, strings.HasPrefix(g.ci.tokens[0], "sa:"+outboundauthtest.ServiceAccount+":"+conditional_access_google.DevicesScope+"-"), g.ci.tokens[0])
		assert.True(t, strings.HasPrefix(g.ci.tokens[1], "sa:"+outboundauthtest.ServiceAccount+":"+conditional_access_google.DevicesReadOnlyScope+"-"), g.ci.tokens[1])
		signed := fake.Signed()
		require.Len(t, signed, 1)
		assert.Equal(t, outboundauthtest.ServiceAccount, signed[0].Iss)
		assert.False(t, signed[0].HasSub)
		presented := g.proofs.presented()
		require.Len(t, presented, 1)
		assert.NotContains(t, proofClaims(t, presented[0]), "sub")
		assert.Len(t, proofClaims(t, presented[0]), 6)

		// Recorded as fleetdm.com's refusal: the secret is kept, so a resend leaves it for an admin.
		st := mock.State()
		assert.Empty(t, st.Registrations)
		assert.Empty(t, st.Pending)
		require.NotNil(t, g.row)
		assert.Equal(t, fleet.ConditionalAccessGoogleStateRegistrationFailed, g.row.State)
		assert.NotEmpty(t, g.row.ProxyServerSecret)
		require.NotNil(t, g.row.ErrorMessage)
		assert.Equal(t, googleConditionalAccessProofWithoutDelegationMessage, *g.row.ErrorMessage)
		assert.Equal(t, fleet.GoogleConditionalAccessIntegration{CustomerID: "C01234abc"}, *g.appConfig.Integrations.GoogleConditionalAccess)
		before := requests()
		assert.Equal(t, map[string]int{"/api/v1/google-conditional-access/connect": 1, "/api/v1/google-conditional-access/connect/finish": 1}, before)

		_, status, err := g.svc.GetGoogleConditionalAccess(g.ctx)
		require.NoError(t, err)
		assert.Equal(t, fleet.ConditionalAccessGoogleStateRegistrationFailed, status.State)
		require.NotNil(t, status.ErrorMessage)
		assert.Equal(t, googleConditionalAccessProofWithoutDelegationMessage, *status.ErrorMessage)

		// A GitOps resend of the same settings doesn't sign a new proof or call fleetdm.com.
		row := *g.row
		_, err = g.svc.ModifyAppConfig(g.ctx, []byte(`{"integrations": {"google_conditional_access": {"customer_id": "C01234abc"}}}`), fleet.ApplySpecOptions{})
		require.NoError(t, err)
		assert.Equal(t, row, *g.row)
		assert.Equal(t, before, requests())
		assert.Len(t, fake.Signed(), 1)
		assert.Equal(t, 0, g.keyReads)
		assert.Equal(t, 0, g.keyWrites)
		assert.Nil(t, g.key)
		assert.Empty(t, g.activities)
	})

	t.Run("without an admin email, a relay that accepts the proof connects", func(t *testing.T) {
		r, fake := newOutboundIdentity(t, fleet.OutboundIdentityGoogleConditionalAccess)
		g := newGoogleCAOutboundIdentityTest(t, r)

		_, err := g.svc.ModifyAppConfig(g.ctx, []byte(`{"integrations": {"google_conditional_access": {"customer_id": "C01234abc"}}}`), fleet.ApplySpecOptions{})
		require.NoError(t, err)
		require.NotNil(t, g.row)
		assert.Equal(t, &fleet.ConditionalAccessGoogleIntegration{ProxyServerSecret: "secret-C01234abc", State: fleet.ConditionalAccessGoogleStateConnected}, g.row)
		finishes, _, _ := g.relay.connectCalls()
		assert.Equal(t, []string{"C01234abc"}, finishes)
		signed := fake.Signed()
		require.Len(t, signed, 1)
		assert.Equal(t, outboundauthtest.ServiceAccount, signed[0].Iss)
		assert.False(t, signed[0].HasSub)
		assert.Equal(t, "nonce-secret-C01234abc", signed[0].Jti)
		assert.Equal(t, conditional_access_google.DevicesReadOnlyScope, signed[0].Scope)
		assert.Equal(t, 0, g.keyReads)
		assert.Equal(t, 0, g.keyWrites)
		assert.Equal(t, []string{fleet.ActivityTypeAddedConditionalAccessIntegrationGoogle{}.ActivityName()}, g.activities)
	})

	t.Run("a customer change connects the new customer with a proof Google signs", func(t *testing.T) {
		r, fake := newOutboundIdentity(t, fleet.OutboundIdentityGoogleConditionalAccess)
		g := newGoogleCAOutboundIdentityTest(t, r)
		g.connected("C01234abc", nil)

		require.NoError(t, g.svc.UpdateGoogleConditionalAccess(g.ctx, new("C05678def"), nil, nil))
		_, starts, deregisters, _ := g.relay.calls()
		assert.Equal(t, []string{"C05678def"}, starts)
		assert.Equal(t, []string{"C01234abc"}, deregisters)
		assert.Equal(t, &fleet.ConditionalAccessGoogleIntegration{ProxyServerSecret: "secret-C05678def", State: fleet.ConditionalAccessGoogleStateConnected}, g.row)
		assert.Equal(t, "C05678def", g.appConfig.Integrations.GoogleConditionalAccess.CustomerID)
		signed := fake.Signed()
		require.Len(t, signed, 3, "two delegation assertions and the proof")
		assert.Equal(t, "admin@example.com", signed[2].Sub)
		assert.Equal(t, "nonce-secret-C05678def", signed[2].Jti)
		assert.Equal(t, 0, g.keyReads)
	})

	t.Run("signJwt refused fails the connection as a failed signature", func(t *testing.T) {
		r, fake := newOutboundIdentity(t, fleet.OutboundIdentityGoogleConditionalAccess)
		g := newGoogleCAOutboundIdentityTest(t, r)
		fake.Fail("signJwt", http.StatusForbidden, `{"error":{"code":403,"status":"PERMISSION_DENIED","message":"Permission 'iam.serviceAccounts.signJwt' denied"}}`)

		err := g.svc.ConnectGoogleConditionalAccess(g.ctx, "C01234abc", "", nil)
		require.ErrorContains(t, err, "sign a JWT as the profile's service account")
		finishes, _, _ := g.relay.connectCalls()
		assert.Empty(t, finishes)
		require.NotNil(t, g.row)
		assert.Equal(t, fleet.ConditionalAccessGoogleStateRegistrationFailed, g.row.State)
		require.NotNil(t, g.row.ErrorMessage)
		assert.Contains(t, *g.row.ErrorMessage, "Couldn't sign the proof for fleetdm.com: sign proof: outbound identity profile google: sign a JWT as the profile's service account")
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

	t.Run("app config refuses a key and keeps a connection with the profile", func(t *testing.T) {
		r, fake := newOutboundIdentity(t, fleet.OutboundIdentityGoogleConditionalAccess)
		g := newGoogleCAOutboundIdentityTest(t, r)
		_, err := g.svc.ModifyAppConfig(g.ctx, []byte(`{"integrations": {"google_conditional_access": {"customer_id": "C01234abc", "api_key_json": `+serviceAccountKey+`}}}`), fleet.ApplySpecOptions{})
		require.ErrorContains(t, err, "integrations.google_conditional_access.api_key_json")
		require.ErrorContains(t, err, "Remove api_key_json.")
		assert.Empty(t, g.ci.creds)
		assert.Empty(t, fake.Calls())

		// A connected one is checked with the profile and stays connected.
		g.connected("C01234abc", nil)
		_, err = g.svc.ModifyAppConfig(g.ctx, []byte(`{"integrations": {"google_conditional_access": {"customer_id": "C01234abc", "admin_email": ""}}}`), fleet.ApplySpecOptions{})
		require.NoError(t, err)
		require.Len(t, g.ci.creds, 1)
		assert.NotNil(t, g.ci.creds[0].Identity)
		assert.Len(t, g.ci.tokens, 1)
		assert.Equal(t, 0, g.keyWrites)
		require.NotNil(t, g.row)
		assert.Equal(t, fleet.ConditionalAccessGoogleStateConnected, g.row.State)
		g.noRelayCalls(t)

		// The masked value a UI or GitOps round-trips is fine.
		_, err = g.svc.ModifyAppConfig(g.ctx, []byte(`{"integrations": {"google_conditional_access": {"customer_id": "C01234abc", "api_key_json": "********"}}}`), fleet.ApplySpecOptions{})
		require.NoError(t, err)
		g.noRelayCalls(t)
		assert.Equal(t, 0, g.keyReads)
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

	t.Run("unbound, the proof is signed with the stored key, as before", func(t *testing.T) {
		r, fake := newOutboundIdentity(t) // a profile, but no binding
		g := newGoogleCAOutboundIdentityTest(t, nil)
		key := newGoogleCATestKey(t, "sa@example.iam.gserviceaccount.com")

		require.NoError(t, g.svc.ConnectGoogleConditionalAccess(g.ctx, "C01234abc", "admin@example.com", json.RawMessage(key)))
		assert.Nil(t, r.Binding(fleet.OutboundIdentityGoogleConditionalAccess))
		assert.Empty(t, fake.Calls(), "no outbound identity request")
		require.Len(t, g.ci.creds, 2)
		for _, creds := range g.ci.creds {
			assert.Nil(t, creds.Identity)
			assert.JSONEq(t, key, string(creds.ServiceAccountKey))
			assert.Equal(t, "admin@example.com", creds.AdminEmail)
		}
		assert.Equal(t, 1, g.keyWrites)
		assert.JSONEq(t, key, string(g.key))
		assert.Equal(t, &fleet.ConditionalAccessGoogleIntegration{ProxyServerSecret: "secret-C01234abc", State: fleet.ConditionalAccessGoogleStateConnected}, g.row)

		// The proof is SignDevicesProof's: RS256 with the stored key, as the key's service account for the admin.
		presented := g.proofs.presented()
		require.Len(t, presented, 1)
		var parsedKey struct {
			PrivateKey string `json:"private_key"`
		}
		require.NoError(t, json.Unmarshal([]byte(key), &parsedKey))
		priv, err := cryptoutil.ParsePrivateKey([]byte(parsedKey.PrivateKey), "private_key")
		require.NoError(t, err)
		claims := jwt.MapClaims{}
		_, err = jwt.ParseWithClaims(presented[0], claims, func(*jwt.Token) (any, error) {
			return &priv.(*rsa.PrivateKey).PublicKey, nil
		}, jwt.WithValidMethods([]string{"RS256"}))
		require.NoError(t, err)
		assert.Equal(t, "sa@example.iam.gserviceaccount.com", claims["iss"])
		assert.Equal(t, "admin@example.com", claims["sub"])
		assert.Equal(t, conditional_access_google.DevicesReadOnlyScope, claims["scope"])
		assert.Equal(t, "nonce-secret-C01234abc", claims["jti"])
		assert.Len(t, claims, 7)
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
	assert.Equal(t, "admin@example.com", creds.AdminEmail, "domain-wide delegation as the admin")
	assert.Equal(t, "C01234abc", creds.CustomerID)

	settings.AdminEmail = ""
	creds = googleConditionalAccessCredentials(r.Binding(fleet.OutboundIdentityGoogleConditionalAccess), settings, nil)
	assert.Empty(t, creds.AdminEmail, "the service account acts as itself")
}
