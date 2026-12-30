package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	authz_ctx "github.com/fleetdm/fleet/v4/server/contexts/authz"
	hostctx "github.com/fleetdm/fleet/v4/server/contexts/host"
	"github.com/fleetdm/fleet/v4/server/contexts/logging"
	"github.com/fleetdm/fleet/v4/server/contexts/redact"
	"github.com/fleetdm/fleet/v4/server/contexts/token"
	"github.com/fleetdm/fleet/v4/server/contexts/viewer"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	notifications_api "github.com/fleetdm/fleet/v4/server/notifications/api"
	"github.com/fleetdm/fleet/v4/server/platform/endpointer"
	platform_http "github.com/fleetdm/fleet/v4/server/platform/http"
	"github.com/fleetdm/fleet/v4/server/platform/middleware/authzcheck"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/service/middleware/auth"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TODO update this test for new patterns

// TestEndpointPermissions tests that
// the endpoint.Middleware correctly grants or denies
// permissions to access or modify resources
// func TestEndpointPermissions(t *testing.T) {
// 	req := struct{}{}
// 	ds, err := inmem.New(config.TestConfig())
// 	assert.Nil(t, err)

// 	createTestUsers(t, ds)

// 	admin1, err := ds.User("admin1")
// 	assert.Nil(t, err)
// 	admin1Session, err := ds.NewSession(&fleet.Session{
// 		UserID: admin1.ID,
// 		Key:    "admin1",
// 	})
// 	assert.Nil(t, err)

// 	user1, err := ds.User("user1")
// 	assert.Nil(t, err)
// 	user1Session, err := ds.NewSession(&fleet.Session{
// 		UserID: user1.ID,
// 		Key:    "user1",
// 	})
// 	assert.Nil(t, err)

// 	user2, err := ds.User("user2")
// 	assert.Nil(t, err)
// 	user2Session, err := ds.NewSession(&fleet.Session{
// 		UserID: user2.ID,
// 		Key:    "user2",
// 	})
// 	assert.Nil(t, err)
// 	user2.Enabled = false

// 	e := endpoint.Nop // a test endpoint
// 	var endpointTests = []struct {
// 		endpoint endpoint.Endpoint
// 		// who is making the request
// 		vc *viewer.Viewer
// 		// what resource are we editing
// 		requestID uint
// 		// what error to expect
// 		wantErr interface{}
// 		// custom request struct
// 		request interface{}
// 	}{
// 		{
// 			endpoint: canReadUser(e),
// 			wantErr:  fleet.ErrNoContext,
// 		},
// 		{
// 			endpoint: canModifyUser(e),
// 			wantErr:  fleet.ErrNoContext,
// 		},
// 		{
// 			endpoint: canModifyUser(e),
// 			vc:       &viewer.Viewer{User: admin1, Session: admin1Session},
// 		},
// 		{
// 			endpoint: canModifyUser(e),
// 			vc:       &viewer.Viewer{User: user1, Session: user1Session},
// 			wantErr:  permissionError{message: "no write permissions on user"},
// 		},
// 		{
// 			endpoint:  canModifyUser(e),
// 			vc:        &viewer.Viewer{User: user1, Session: user1Session},
// 			requestID: admin1.ID,
// 			wantErr:   permissionError{message: "no write permissions on user"},
// 		},
// 		{
// 			endpoint:  canReadUser(e),
// 			vc:        &viewer.Viewer{User: user1, Session: user1Session},
// 			requestID: admin1.ID,
// 		},
// 		{
// 			endpoint:  canReadUser(e),
// 			vc:        &viewer.Viewer{User: user2, Session: user2Session},
// 			requestID: admin1.ID,
// 			wantErr:   permissionError{message: "no read permissions on user"},
// 		},
// 	}

// 	for _, tt := range endpointTests {
// 		tt := tt
// 		t.Run("", func(st *testing.T) {
// 			st.Parallel()
// 			ctx := context.Background()
// 			if tt.vc != nil {
// 				ctx = viewer.NewContext(ctx, *tt.vc)
// 			}
// 			if tt.requestID != 0 {
// 				ctx = context.WithValue(ctx, "request-id", tt.requestID)
// 			}
// 			var request interface{}
// 			if tt.request != nil {
// 				request = tt.request
// 			} else {
// 				request = req
// 			}
// 			_, eerr := tt.endpoint(ctx, request)
// 			assert.IsType(st, tt.wantErr, eerr)
// 			if ferr, ok := eerr.(permissionError); ok {
// 				assert.Equal(st, tt.wantErr.(permissionError).message, ferr.Error())
// 			}
// 		})
// 	}
// }

type testNodeKeyRequest struct {
	NodeKey string
}

func (r *testNodeKeyRequest) hostNodeKey() string { return r.NodeKey }

func TestAuthenticatedHost(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil)

	expectedHost := fleet.Host{Hostname: "foo!", HasHostIdentityCert: ptr.Bool(false)}
	goodNodeKey := "foo bar baz bing bang boom"

	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{}, nil
	}
	ds.LoadHostByNodeKeyFunc = func(ctx context.Context, nodeKey string) (*fleet.Host, error) {
		switch nodeKey {
		case goodNodeKey:
			return &expectedHost, nil
		default:
			return nil, errors.New("no host found")

		}
	}

	endpoint := authenticatedHost(
		svc,
		slog.New(slog.DiscardHandler),
		func(ctx context.Context, request interface{}) (interface{}, error) {
			host, ok := hostctx.FromContext(ctx)
			assert.True(t, ok)
			assert.Equal(t, &expectedHost, host)
			return nil, nil
		},
	)

	authenticatedHostTests := []struct {
		nodeKey   string
		shouldErr bool
	}{
		{
			nodeKey:   "invalid",
			shouldErr: true,
		},
		{
			nodeKey:   "",
			shouldErr: true,
		},
		{
			nodeKey:   goodNodeKey,
			shouldErr: false,
		},
	}

	for _, tt := range authenticatedHostTests {
		t.Run("", func(t *testing.T) {
			r := &testNodeKeyRequest{NodeKey: tt.nodeKey}
			_, err := endpoint(ctx, r)
			if tt.shouldErr {
				assert.IsType(t, &OsqueryError{}, err)
			} else {
				assert.Nil(t, err)
			}
		})
	}
}

func TestAuthenticatedUserMW(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil)

	authenticatedUserTests := []struct {
		user      *fleet.User
		shouldErr bool
	}{
		{
			user: &fleet.User{
				ID:                       32,
				Name:                     "name",
				Email:                    "em@il.com",
				AdminForcedPasswordReset: true,
				SSOEnabled:               true,
			},
			shouldErr: false,
		},
		{
			user: &fleet.User{
				ID:                       32,
				Name:                     "name",
				Email:                    "em@il.com",
				AdminForcedPasswordReset: true,
				SSOEnabled:               false,
			},
			shouldErr: true,
		},
	}

	for _, tt := range authenticatedUserTests {
		t.Run("", func(t *testing.T) {
			ctx := viewer.NewContext(ctx, viewer.Viewer{User: tt.user})

			nextCalled := false
			endpoint := auth.AuthenticatedUser(svc, func(ctx context.Context, request interface{}) (response interface{}, err error) {
				nextCalled = true
				return nil, nil
			})
			_, err := endpoint(ctx, nil)
			if tt.shouldErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				require.True(t, nextCalled)
			}
		})
	}
}

func TestAuthenticatedUserDatastoreErrors(t *testing.T) {
	dbErr := &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connect: connection refused")}
	user := &fleet.User{ID: 7, Email: "user@example.com"}

	validSession := func() *fleet.Session {
		return &fleet.Session{ID: 1, UserID: user.ID, Key: "key", AccessedAt: time.Now()}
	}
	expiredSession := func() *fleet.Session {
		return &fleet.Session{ID: 1, UserID: user.ID, Key: "key", AccessedAt: time.Now().Add(-365 * 24 * time.Hour)}
	}

	cases := []struct {
		name           string
		sessionByKey   func() (*fleet.Session, error)
		destroySession error
		markAccessed   error
		userByID       func() (*fleet.User, error)
		wantStatus     int
		wantNextCalled bool
	}{
		{
			name:         "session lookup db error",
			sessionByKey: func() (*fleet.Session, error) { return nil, dbErr },
			wantStatus:   http.StatusInternalServerError,
		},
		{
			name:         "session not found",
			sessionByKey: func() (*fleet.Session, error) { return nil, &notFoundError{} },
			wantStatus:   http.StatusUnauthorized,
		},
		{
			name:         "client canceled",
			sessionByKey: func() (*fleet.Session, error) { return nil, context.Canceled },
			wantStatus:   http.StatusUnauthorized,
		},
		{
			name:         "expired session",
			sessionByKey: func() (*fleet.Session, error) { return expiredSession(), nil },
			wantStatus:   http.StatusUnauthorized,
		},
		{
			name:           "expired session destroy db error",
			sessionByKey:   func() (*fleet.Session, error) { return expiredSession(), nil },
			destroySession: dbErr,
			wantStatus:     http.StatusInternalServerError,
		},
		{
			name:         "mark session accessed db error",
			sessionByKey: func() (*fleet.Session, error) { return validSession(), nil },
			markAccessed: dbErr,
			wantStatus:   http.StatusInternalServerError,
		},
		{
			name:         "user lookup db error",
			sessionByKey: func() (*fleet.Session, error) { return validSession(), nil },
			userByID:     func() (*fleet.User, error) { return nil, dbErr },
			wantStatus:   http.StatusInternalServerError,
		},
		{
			name:         "user not found",
			sessionByKey: func() (*fleet.Session, error) { return validSession(), nil },
			userByID:     func() (*fleet.User, error) { return nil, &notFoundError{} },
			wantStatus:   http.StatusUnauthorized,
		},
		{
			name:           "valid session and user",
			sessionByKey:   func() (*fleet.Session, error) { return validSession(), nil },
			wantStatus:     http.StatusOK,
			wantNextCalled: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ds := new(mock.Store)
			svc, ctx := newTestService(t, ds, nil, nil)
			ds.SessionByKeyFunc = func(ctx context.Context, key string) (*fleet.Session, error) {
				return tc.sessionByKey()
			}
			ds.DestroySessionFunc = func(ctx context.Context, session *fleet.Session) error {
				return tc.destroySession
			}
			ds.MarkSessionAccessedFunc = func(ctx context.Context, session *fleet.Session) error {
				return tc.markAccessed
			}
			ds.UserByIDFunc = func(ctx context.Context, id uint) (*fleet.User, error) {
				if tc.userByID != nil {
					return tc.userByID()
				}
				return user, nil
			}
			ctx = token.NewContext(ctx, "key")

			t.Run("endpoint", func(t *testing.T) {
				nextCalled := false
				ep := authzcheck.NewMiddleware().AuthzCheck()(auth.AuthenticatedUser(svc, func(ctx context.Context, request any) (any, error) {
					nextCalled = true
					if ac, ok := authz_ctx.FromContext(ctx); ok {
						ac.SetChecked()
					}
					return nil, nil
				}))
				_, err := ep(ctx, nil)
				rec := httptest.NewRecorder()
				var logs bytes.Buffer
				if err != nil {
					encodeError(ctx, err, rec)
					(&endpointer.ErrorHandler{Logger: slog.New(slog.NewTextHandler(&logs, nil))}).Handle(ctx, err)
				}
				assert.Equal(t, tc.wantStatus, rec.Code)
				assert.Equal(t, tc.wantNextCalled, nextCalled)
				switch {
				case tc.wantStatus == http.StatusUnauthorized:
					assert.Contains(t, rec.Body.String(), "Authentication required")
				case tc.wantStatus >= http.StatusInternalServerError:
					var jsonErr endpointer.JsonError
					require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &jsonErr))
					assert.Equal(t, platform_http.GenericErrorMessage, jsonErr.Message)
					assert.NotContains(t, rec.Body.String(), "connection refused")
					assert.Contains(t, logs.String(), "connection refused")
				}
			})

			t.Run("http middleware", func(t *testing.T) {
				var gotDetail string
				errHandler := func(w http.ResponseWriter, detail string, status int) {
					gotDetail = detail
					w.WriteHeader(status)
				}
				nextCalled := false
				h := auth.AuthenticatedUserMiddleware(svc, errHandler, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					nextCalled = true
				}))
				lc := &logging.LoggingContext{}
				req := httptest.NewRequestWithContext(logging.NewContext(ctx, lc), http.MethodGet, "/api/v1/fleet/scim/Users", nil)
				rec := httptest.NewRecorder()
				h.ServeHTTP(rec, req)

				assert.Equal(t, tc.wantStatus, rec.Code)
				assert.Equal(t, tc.wantNextCalled, nextCalled)
				if tc.wantStatus >= http.StatusInternalServerError {
					assert.Equal(t, platform_http.GenericErrorMessage, gotDetail)
					var logs bytes.Buffer
					lc.Log(req.Context(), slog.New(slog.NewTextHandler(&logs, nil)))
					assert.Contains(t, logs.String(), "connection refused")
				}
			})
		})
	}
}

func TestLogJSONLeavesOutTheSignInToken(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	var resp fleet.OrbitGetConfigResponse
	resp.WindowsZeroTouch = &fleet.OrbitWindowsZeroTouch{
		Status:    fleet.WindowsZeroTouchAwaitingSignIn,
		SignInURL: "https://fleet.example.com/mdm/sso?sign_in_token=the-secret-token",
	}
	logJSON(t.Context(), logger, resp, "response")
	require.Contains(t, logs.String(), "awaiting_sign_in")
	require.NotContains(t, logs.String(), "the-secret-token")
	require.Contains(t, resp.WindowsZeroTouch.SignInURL, "the-secret-token", "the response itself keeps the URL")
}

func TestLogJSONMasksSensitiveValues(t *testing.T) {
	cases := []struct {
		name   string
		value  any
		masked []string
		kept   []string
	}{
		{
			name:   "orbit disk encryption PIN details",
			value:  fleet.OrbitGetDiskEncryptionPINDetailsResponse{PIN: "pin-value", RequestUUID: "request-uuid-value"},
			masked: []string{"pin-value"},
			kept:   []string{"request-uuid-value"},
		},
		{
			name: "android certificate template",
			value: getDeviceCertificateTemplateResponse{Certificate: &fleet.CertificateTemplateResponseForHost{
				UUID: "cert-uuid-value", SCEPChallenge: new("scep-challenge-value"), FleetChallenge: new("fleet-challenge-value"),
			}},
			masked: []string{"scep-challenge-value", "fleet-challenge-value"},
			kept:   []string{"cert-uuid-value"},
		},
		{
			name:   "windows zero-touch install key",
			value:  fleet.EnrollOrbitRequest{HardwareUUID: "hardware-uuid-value", WindowsZeroTouchInstallKey: "install-key-value"},
			masked: []string{"install-key-value"},
			kept:   []string{"hardware-uuid-value"},
		},
		{
			name:   "manual enrollment URL",
			value:  getDeviceMDMManualEnrollProfileResponse{EnrollURL: "https://fleet.example.com/api/mdm/apple/enroll?enroll_secret=enroll-secret-value"},
			masked: []string{"enroll-secret-value"},
			kept:   []string{`"enroll_url":"********"`},
		},
		{
			name: "google conditional access sign-in URL",
			value: getDeviceGoogleConditionalAccessResponse{GoogleConditionalAccessDeviceStatus: &fleet.GoogleConditionalAccessDeviceStatus{
				SignInURL: "https://fleetdm.com/sign-in?registration=registration-token-value",
			}},
			masked: []string{"registration-token-value"},
		},
		{
			name: "orbit script",
			value: fleet.OrbitGetScriptResponse{HostScriptResult: &fleet.HostScriptResult{
				ExecutionID: "execution-id-value", ScriptContents: "echo expanded-secret-value",
			}},
			masked: []string{"expanded-secret-value"},
			kept:   []string{"execution-id-value"},
		},
		{
			name: "orbit software install details",
			value: fleet.OrbitGetSoftwareInstallResponse{SoftwareInstallDetails: &fleet.SoftwareInstallDetails{
				ExecutionID:          "install-id-value",
				InstallScript:        "install expanded-secret-1",
				PostInstallScript:    "post-install expanded-secret-2",
				UninstallScript:      "uninstall expanded-secret-3",
				SoftwareInstallerURL: &fleet.SoftwareInstallerURL{URL: "https://cdn.example.com/app.pkg?Signature=signature-value", Filename: "app.pkg"},
			}},
			masked: []string{"expanded-secret-1", "expanded-secret-2", "expanded-secret-3", "signature-value"},
			kept:   []string{"install-id-value"},
		},
		{
			name:   "carve begin",
			value:  fleet.CarveBeginResponse{SessionId: "carve-session-value", Success: true},
			masked: []string{"carve-session-value"},
			kept:   []string{`"success":true`},
		},
		{
			name: "orbit config agent options",
			value: fleet.OrbitGetConfigResponse{OrbitConfig: fleet.OrbitConfig{
				Flags: json.RawMessage(`{"aws_secret_access_key":"aws-secret-value","aws_session_token":"aws-session-value",` +
					`"aws_proxy_password":"aws-proxy-value","aws_access_key_id":"aws-key-id-value"}`),
				Notifications:           fleet.OrbitConfigNotifications{BitLockerPINRequestPending: true},
				EntraDeviceTokenRequest: &fleet.OrbitEntraDeviceTokenRequest{TenantID: "tenant-id-value"},
			}},
			masked: []string{"aws-secret-value", "aws-session-value", "aws-proxy-value"},
			kept:   []string{"aws-key-id-value", `"bitlocker_pin_request_pending":true`, "tenant-id-value"},
		},
		{
			name: "osquery distributed write",
			value: &submitDistributedQueryResultsRequestShim{
				NodeKey: "osquery-node-key-value",
				Results: map[string]json.RawMessage{
					"fleet_detail_query_orbit_info": json.RawMessage(`[{"version":"1.50.0","device_auth_token":"device-token-value"}]`),
				},
			},
			masked: []string{"osquery-node-key-value", "device-token-value"},
			kept:   []string{"1.50.0"},
		},
		{
			name: "osquery detail query with a word in its name",
			value: &submitDistributedQueryResultsRequestShim{
				Results: map[string]json.RawMessage{
					"fleet_detail_query_tpm_pin_config_verify": json.RawMessage(`[{"tpm_pin_set":"1"}]`),
				},
				Statuses: map[string]any{"fleet_detail_query_tpm_pin_config_verify": 1},
				Messages: map[string]string{"fleet_detail_query_tpm_pin_config_verify": "tpm-pin-error-value"},
			},
			kept: []string{
				`"tpm_pin_set":"1"`, `"statuses":{"fleet_detail_query_tpm_pin_config_verify":1}`, "tpm-pin-error-value",
			},
		},
		{
			name: "osquery results as maybeDebugHost logs them",
			value: fleet.OsqueryDistributedQueryResults{
				"fleet_detail_query_orbit_info": {{
					"version": "1.50.0", "device_auth_token": "device-token-value",
					"fleet_detail_query_token": "column-value",
				}},
			},
			masked: []string{"device-token-value", "column-value"},
			kept:   []string{"1.50.0"},
		},
		{
			name: "macOS disk encryption key file",
			value: fleet.OsqueryDistributedQueryResults{
				"fleet_detail_query_mdm_disk_encryption_key_file_darwin":       {{"filevault_key": "filevault-key-value"}},
				"fleet_detail_query_mdm_disk_encryption_key_file_lines_darwin": {{"hex_line": "hex-line-value"}},
			},
			masked: []string{"filevault-key-value", "hex-line-value"},
		},
		{
			name: "key words and numbers",
			value: map[string]any{ //nolint:gosec // G101: test values, not real credentials
				"Token": "device-token-value", "IDToken": "id-token-value", "pinned_version": "1.2.3",
				"host_count": uint64(math.MaxUint64), "pin": 987654, "secrets": []string{"plural-value"},
				"credentials":       map[string]string{"username": "credentials-user-value"},
				"client_credential": "credential-value", "private_key": "private-key-value",
				"OrbitNodeKey": "camel-node-key-value", "passwd": "passwd-value",
				"token_request":  map[string]string{"tenant_id": "request-tenant-value", "token": "request-token-value"},
				"token_values":   []any{"list-item-value", 246810, true, nil, "", []any{"nested-item-value"}},
				"token_requests": []map[string]string{{"tenant_id": "list-tenant-value"}},
				"tpm_pin_set":    []string{"exception-item-value"}, "fleet_label_query_pin": []string{"label-item-value"},
			},
			masked: []string{
				"device-token-value", "id-token-value", "987654", "plural-value", "credentials-user-value",
				"credential-value", "private-key-value", "camel-node-key-value", "passwd-value", "request-token-value",
				"list-item-value", "246810", "nested-item-value",
			},
			kept: []string{
				"1.2.3", "18446744073709551615", "request-tenant-value", "list-tenant-value", "exception-item-value",
				"label-item-value", `"token_values":["********","********",true,null,"",["********"]]`,
			},
		},
		{
			name: "my device software icon URL",
			value: getDeviceSoftwareResponse{Software: []*fleet.HostSoftwareWithInstaller{{
				Name: "app-name-value", IconUrl: new("/api/latest/fleet/device/device-token-value/software/titles/7/icon"),
			}}},
			masked: []string{"device-token-value"},
			kept:   []string{"app-name-value", "/software/titles/7/icon"},
		},
		{
			name: "device setup experience icon URL",
			value: getDeviceSetupExperienceStatusResponse{Results: &fleet.DeviceSetupExperienceStatusPayload{
				Software: []*fleet.SetupExperienceStatusResult{
					{IconURL: "/api/latest/fleet/device/device-token-value/software/titles/7/icon"},
				},
			}},
			masked: []string{"device-token-value"},
			kept:   []string{"/software/titles/7/icon"},
		},
		{
			name: "notification item icon URL",
			value: notifications_api.NotificationItem{
				Name: "app-name-value", IconURL: new("/api/latest/fleet/device/device-token-value/software/titles/7/icon"),
			},
			masked: []string{"device-token-value"},
			kept:   []string{"app-name-value"},
		},
		{
			name:   "empty values",
			value:  &fleet.OrbitPostLUKSRequest{OrbitNodeKey: "orbit-node-key-value"},
			masked: []string{"orbit-node-key-value"},
			kept:   []string{`"passphrase":""`, `"salt":""`, `"key_slot":null`},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := marshalForDebugLog(t.Context(), c.value)
			require.NoError(t, err)
			for _, s := range c.masked {
				assert.NotContains(t, string(got), s)
			}
			for _, s := range c.kept {
				assert.Contains(t, string(got), s)
			}

			original, err := json.Marshal(c.value)
			require.NoError(t, err)
			for _, s := range c.masked {
				assert.Contains(t, string(original), s, "the value itself is unchanged")
			}
		})
	}
}

func TestLogJSONScrubsExpandedSecrets(t *testing.T) {
	for name, secret := range map[string]string{"plain": "expanded-secret-value", "json literal": "true", "quote": `"`} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
			ctx := redact.NewContext(t.Context())
			redact.Record(ctx, secret)

			logJSON(ctx, logger, map[string]any{"output": "echo " + secret, "success": true}, "response")
			var line struct{ Response string }
			require.NoError(t, json.Unmarshal(logs.Bytes(), &line))
			var logged map[string]any
			require.NoError(t, json.Unmarshal([]byte(line.Response), &logged), line.Response)
			assert.Equal(t, map[string]any{"output": "echo " + redact.Placeholder, "success": true}, logged)
		})
	}
}

func TestAuthenticatedOrbitHostDebugLogMasksSensitiveValues(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil)
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{ServerSettings: fleet.ServerSettings{DebugHostIDs: []uint{42}}}, nil
	}
	ds.LoadHostByOrbitNodeKeyFunc = func(ctx context.Context, nodeKey string) (*fleet.Host, error) {
		return &fleet.Host{ID: 42, HasHostIdentityCert: new(false)}, nil
	}

	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	endpoint := authenticatedOrbitHost(svc, logger, func(ctx context.Context, request any) (any, error) {
		return fleet.OrbitGetDiskEncryptionPINDetailsResponse{PIN: "pin-value", RequestUUID: "request-uuid-value"}, nil
	}, getOrbitNodeKey)

	resp, err := endpoint(ctx, &fleet.OrbitPostLUKSRequest{OrbitNodeKey: "orbit-node-key-value", Passphrase: "passphrase-value"})
	require.NoError(t, err)
	assert.Equal(t, "pin-value", resp.(fleet.OrbitGetDiskEncryptionPINDetailsResponse).PIN, "the served response keeps the PIN")
	assert.Equal(t, 2, strings.Count(logs.String(), "debug JSON"))
	assert.Contains(t, logs.String(), "request-uuid-value")
	for _, s := range []string{"orbit-node-key-value", "passphrase-value", "pin-value"} {
		assert.NotContains(t, logs.String(), s)
	}
}
