package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	apiendpoints "github.com/fleetdm/fleet/v4/server/api_endpoints"
	"github.com/fleetdm/fleet/v4/server/config"
	authz_ctx "github.com/fleetdm/fleet/v4/server/contexts/authz"
	"github.com/fleetdm/fleet/v4/server/contexts/logging"
	"github.com/fleetdm/fleet/v4/server/contexts/viewer"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/fleetmcp"
	"github.com/fleetdm/fleet/v4/server/mock"
	svcmock "github.com/fleetdm/fleet/v4/server/mock/service"
	"github.com/fleetdm/fleet/v4/server/platform/endpointer"
	"github.com/fleetdm/fleet/v4/server/service/middleware/auth"
	"github.com/fleetdm/fleet/v4/server/service/middleware/auth/externalauth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVerifyMCPAvailable(t *testing.T) {
	ds := new(mock.Store)
	premium, premiumCtx := newTestServiceWithConfig(t, ds, config.TestConfig(), nil, nil, &TestServerOpts{
		License: &fleet.LicenseInfo{Tier: fleet.TierPremium}, SkipCreateTestUsers: true,
	})
	free, freeCtx := newTestServiceWithConfig(t, ds, config.TestConfig(), nil, nil, &TestServerOpts{SkipCreateTestUsers: true})
	testErr := errors.New("test err")

	for _, tc := range []struct {
		name    string
		svc     fleet.Service
		ctx     context.Context
		cfg     *fleet.AppConfig
		cfgErr  error
		wantErr func(*testing.T, error)
	}{
		{"available", premium, premiumCtx, &fleet.AppConfig{}, nil, func(t *testing.T, err error) { require.NoError(t, err) }},
		{"app config error", premium, premiumCtx, nil, testErr, func(t *testing.T, err error) { require.ErrorIs(t, err, testErr) }},
		{"turned off", premium, premiumCtx, &fleet.AppConfig{ServerSettings: fleet.ServerSettings{MCPDisabled: true}}, nil, func(t *testing.T, err error) {
			var badRequest *fleet.BadRequestError
			require.ErrorAs(t, err, &badRequest)
			assert.Contains(t, badRequest.Message, "server_settings.mcp_disabled")
		}},
		{"Fleet Free", free, freeCtx, &fleet.AppConfig{}, nil, func(t *testing.T, err error) { require.ErrorIs(t, err, fleet.ErrMissingLicense) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ds.AppConfigFunc = func(context.Context) (*fleet.AppConfig, error) { return tc.cfg, tc.cfgErr }
			authzCtx := &authz_ctx.AuthorizationContext{}
			err := tc.svc.VerifyMCPAvailable(authz_ctx.NewContext(tc.ctx, authzCtx))
			tc.wantErr(t, err)
			// On success the request still has to authorize as usual.
			assert.Equal(t, err != nil, authzCtx.Checked())
		})
	}
}

func TestSameOrigin(t *testing.T) {
	const serverURL = "https://fleet.example.com/"
	for origin, want := range map[string]bool{
		"https://fleet.example.com":      true,
		"https://FLEET.example.com:443":  true,
		"https://fleet.example.com:8443": false,
		"http://fleet.example.com":       false,
		"https://evil.example.com":       false,
		"null":                           false,
	} {
		assert.Equal(t, want, sameOrigin(origin, serverURL), origin)
	}
	assert.False(t, sameOrigin("https://fleet.example.com", ""), "no server URL means no Origin is trusted")
	assert.True(t, sameOrigin("http://localhost:8080", "http://localhost:8080/fleet"))
}

// The internal listener serves the root handler, which only answers under the
// URL prefix, and the waits must come from this server's live query period.
func TestNewEmbeddedFleetClient(t *testing.T) {
	t.Setenv("FLEET_LIVE_QUERY_REST_PERIOD", "7s")

	var gotPath string
	api := http.NewServeMux()
	api.HandleFunc("/api/v1/fleet/hosts/count", func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		_ = json.NewEncoder(w).Encode(map[string]int{"count": 2})
	})
	root := http.NewServeMux()
	root.Handle("/fleet/", http.StripPrefix("/fleet", api))

	conn := NewMCPConn()
	conn.Start(t.Context(), root)
	t.Cleanup(func() { _ = conn.Shutdown(context.Background()) })

	fc, err := newEmbeddedFleetClient(conn, "/fleet", slog.New(slog.DiscardHandler))
	require.NoError(t, err)

	campaignWait, singleHostTimeout := fc.LiveQueryWaits()
	assert.Equal(t, 7*time.Second, campaignWait)
	assert.Equal(t, 37*time.Second, singleHostTimeout)

	n, err := fc.GetHostCount(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 2, n)
	assert.Equal(t, "/api/v1/fleet/hosts/count", gotPath)
}

func TestMCPUserLogHandler(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(mcpUserLogHandler{slog.NewTextHandler(&buf, nil)})
	v := &viewer.Viewer{User: &fleet.User{Email: "mcp@example.com"}}

	logger.InfoContext(logging.WithUserEmailer(t.Context(), v), "tool invoked", "tool", "get_host")
	assert.Contains(t, buf.String(), "user=mcp@example.com")
}

// An admin can only grant catalogued endpoints, so a tool calling any other
// route would be hidden from every restricted user.
func TestMCPToolRoutesAreInCatalog(t *testing.T) {
	for tool, routes := range fleetmcp.ToolRoutes {
		for _, r := range routes {
			assert.True(t, apiendpoints.IsInCatalog(fleet.NewAPIEndpointFromTpl(r.Method, r.Path).Fingerprint()), "%s: %s", tool, r)
		}
	}
}

func TestGrantedMCPRoutes(t *testing.T) {
	assert.Nil(t, grantedMCPRoutes(&fleet.User{}))
	assert.Nil(t, grantedMCPRoutes(&fleet.User{APIOnly: true}))

	granted := grantedMCPRoutes(&fleet.User{APIOnly: true, APIEndpoints: []fleet.APIEndpointRef{
		{Method: "POST", Path: "/api/v1/fleet/mcp"},
		{Method: "GET", Path: "/api/v1/fleet/hosts/:id"},
	}})
	require.NotNil(t, granted)
	assert.True(t, granted(fleetmcp.Route{Method: "GET", Path: "/api/v1/fleet/hosts/:host_id"}), "placeholder names don't matter")
	assert.False(t, granted(fleetmcp.Route{Method: "POST", Path: "/api/v1/fleet/hosts/:id"}))
	assert.False(t, granted(fleetmcp.Route{Method: "GET", Path: "/api/v1/fleet/hosts"}))
}

type externalAuthFunc func(ctx context.Context, token, clientIP string) (*viewer.Viewer, error)

func (f externalAuthFunc) AuthViewer(ctx context.Context, token, clientIP string) (*viewer.Viewer, error) {
	return f(ctx, token, clientIP)
}

func TestMCPHandlerExternalJWT(t *testing.T) {
	const (
		jwt        = "eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiJib3QifQ.c2ln" //nolint:gosec // G101: fake JWT-shaped test fixture
		sessionKey = "c2Vzc2lvbi1rZXk+Lw=="
		clientIP   = "192.0.2.1"
	)
	newSvc := func() *svcmock.Service {
		svc := &svcmock.Service{}
		svc.VerifyMCPAvailableFunc = func(context.Context) error { return nil }
		svc.AppConfigObfuscatedFunc = func(context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{ServerSettings: fleet.ServerSettings{ServerURL: "https://fleet.example.com"}}, nil
		}
		svc.GetSessionByKeyFunc = func(_ context.Context, key string) (*fleet.Session, error) {
			if key != sessionKey {
				return nil, &notFoundError{}
			}
			return &fleet.Session{ID: 1, UserID: 3, Key: key}, nil
		}
		svc.UserUnauthorizedFunc = func(_ context.Context, id uint) (*fleet.User, error) {
			return &fleet.User{ID: id, Email: "session-bot@example.com", APIOnly: true}, nil
		}
		return svc
	}
	type spy struct {
		calls int
		ip    string
	}
	external := func(s *spy, u *fleet.User, err error) auth.RequestContextOption {
		return auth.WithExternalAuth(externalAuthFunc(func(_ context.Context, _, ip string) (*viewer.Viewer, error) {
			s.calls++
			s.ip = ip
			if err != nil {
				return nil, err
			}
			return &viewer.Viewer{User: u}, nil
		}), func(*http.Request) string { return clientIP })
	}
	serve := func(t *testing.T, svc fleet.Service, token string, opts ...auth.RequestContextOption) *httptest.ResponseRecorder {
		t.Helper()
		h, err := newMCPHandler(svc, slog.New(slog.DiscardHandler), NewMCPConn(), "", opts...)
		require.NoError(t, err)
		router := endpointer.NewRouter()
		router.Handle(endpointer.Route{
			Methods:  []string{http.MethodPost},
			Path:     "/api/_version_/fleet/mcp",
			Versions: []string{"v1", "latest"},
		}, h)
		req := httptest.NewRequest(http.MethodPost, mcpPath, bytes.NewReader(mcpInitializeBody))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	apiOnly := func(endpoints ...fleet.APIEndpointRef) *fleet.User {
		return &fleet.User{ID: 9, Email: "jwt-bot@example.com", APIOnly: true, GlobalRole: new(fleet.RoleObserver), APIEndpoints: endpoints}
	}

	t.Run("a bound API-only user's JWT goes to the external authenticator", func(t *testing.T) {
		svc, s := newSvc(), &spy{}
		w := serve(t, svc, jwt, external(s, apiOnly(), nil))
		assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Equal(t, 1, s.calls)
		assert.Equal(t, clientIP, s.ip)
		assert.False(t, svc.GetSessionByKeyFuncInvoked)
	})

	t.Run("the endpoint allowlist applies to JWT users", func(t *testing.T) {
		w := serve(t, newSvc(), jwt, external(&spy{}, apiOnly(fleet.APIEndpointRef{Method: "GET", Path: "/api/v1/fleet/hosts"}), nil))
		assert.Equal(t, http.StatusForbidden, w.Code)
		assert.Contains(t, w.Body.String(), auth.EndpointRestrictionDeniedMessage)

		w = serve(t, newSvc(), jwt, external(&spy{}, apiOnly(fleet.APIEndpointRef{Method: "POST", Path: "/api/v1/fleet/mcp"}), nil))
		assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
	})

	t.Run("a JWT for a user that isn't API-only is forbidden", func(t *testing.T) {
		w := serve(t, newSvc(), jwt, external(&spy{}, &fleet.User{ID: 9, GlobalRole: new(fleet.RoleAdmin)}, nil))
		assert.Equal(t, http.StatusForbidden, w.Code)
	})

	t.Run("a rejected JWT is a 401", func(t *testing.T) {
		w := serve(t, newSvc(), jwt, external(&spy{}, nil, fleet.NewAuthRequiredError("invalid token")))
		assert.Equal(t, http.StatusUnauthorized, w.Code)
	})

	t.Run("a rate-limited JWT is a 429 with Retry-After", func(t *testing.T) {
		w := serve(t, newSvc(), jwt, external(&spy{}, nil, &externalauth.RateLimitedError{RetryAfterSeconds: 7}))
		assert.Equal(t, http.StatusTooManyRequests, w.Code)
		assert.Equal(t, "7", w.Header().Get("Retry-After"))
	})

	t.Run("a JWT without external auth configured is a 401 and never a session lookup", func(t *testing.T) {
		svc := newSvc()
		w := serve(t, svc, jwt)
		assert.Equal(t, http.StatusUnauthorized, w.Code)
		assert.False(t, svc.GetSessionByKeyFuncInvoked)
	})

	t.Run("session keys still authenticate", func(t *testing.T) {
		svc, s := newSvc(), &spy{}
		w := serve(t, svc, sessionKey, external(s, apiOnly(), nil))
		assert.Equal(t, http.StatusOK, w.Code, w.Body.String())
		assert.Zero(t, s.calls)
		assert.True(t, svc.GetSessionByKeyFuncInvoked)
	})
}
