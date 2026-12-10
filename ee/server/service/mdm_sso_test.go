package service

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/WatchBeam/clock"
	"github.com/crewjam/saml"
	shared_mdm "github.com/fleetdm/fleet/v4/pkg/mdm"
	"github.com/fleetdm/fleet/v4/server/authz"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/datastore/redis/redistest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mock"
	mockredis "github.com/fleetdm/fleet/v4/server/mock/redis"
	svcmock "github.com/fleetdm/fleet/v4/server/mock/service"
	"github.com/fleetdm/fleet/v4/server/sso"
	"github.com/stretchr/testify/require"
)

// mdmSSOTestMetadata is valid SAML IdP metadata with an HTTP-Redirect
// SingleSignOnService binding so that InitiateMDMSSO produces a redirect URL
// carrying an inflatable SAMLRequest.
const mdmSSOTestMetadata = `<?xml version="1.0"?>
<md:EntityDescriptor xmlns:md="urn:oasis:names:tc:SAML:2.0:metadata" entityID="test-idp">
  <md:IDPSSODescriptor protocolSupportEnumeration="urn:oasis:names:tc:SAML:2.0:protocol">
    <md:KeyDescriptor use="signing">
      <ds:KeyInfo xmlns:ds="http://www.w3.org/2000/09/xmldsig#">
        <ds:X509Data>
          <ds:X509Certificate>MIIDXTCCAkWgAwIBAgIJALmVVuDWu4NYMA0GCSqGSIb3DQEBCwUAMEUxCzAJBgNVBAYTAkFVMRMwEQYDVQQIDApTb21lLVN0YXRlMSEwHwYDVQQKDBhJbnRlcm5ldCBXaWRnaXRzIFB0eSBMdGQwHhcNMTYxMjMxMTQzNDQ3WhcNNDgwNjI1MTQzNDQ3WjBFMQswCQYDVQQGEwJBVTETMBEGA1UECAwKU29tZS1TdGF0ZTEhMB8GA1UECgwYSW50ZXJuZXQgV2lkZ2l0cyBQdHkgTHRkMIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAzUCFozgNb1h1M0jzNRSCjhOBnR+uVbVpaWfXYIR+AhWDdEe5ryY+CgavOg8bfLybyzFdehlYdDRgkedEB/GjG8aJw06l0qF4jDOAw0kEygWCu2mcH7XOxRt+YAH3TVHa/Hu1W3WjzkobqqqLQ8gkKWWM27fOgAZ6GieaJBN6VBSMMcPey3HWLBmc+TYJmv1dbaO2jHhKh8pfKw0W12VM8P1PIO8gv4Phu/uuJYieBWKixBEyy0lHjyixYFCR12xdh4CA47q958ZRGnnDUGFVE1QhgRacJCOZ9bd5t9mr8KLaVBYTCJo5ERE8jymab5dPqe5qKfJsCZiqWglbjUo9twIDAQABo1AwTjAdBgNVHQ4EFgQUxpuwcs/CYQOyui+r1G+3KxBNhxkwHwYDVR0jBBgwFoAUxpuwcs/CYQOyui+r1G+3KxBNhxkwDAYDVR0TBAUwAwEB/zANBgkqhkiG9w0BAQsFAAOCAQEAAiWUKs/2x/viNCKi3Y6blEuCtAGhzOOZ9EjrvJ8+COH3Rag3tVBWrcBZ3/uhhPq5gy9lqw4OkvEws99/5jFsX1FJ6MKBgqfuy7yh5s1YfM0ANHYczMmYpZeAcQf2CGAaVfwTTfSlzNLsF2lW/ly7yapFzlYSJLGoVE+OHEu8g5SlNACUEfkXw+5Eghh+KzlIN7R6Q7r2ixWNFBC/jWf7NKUfJyX8qIG5md1YUeT6GBW9Bm2/1/RiO24JTaYlfLdKK9TYb8sG5B+OLab2DImG99CJ25RkAcSobWNF5zD0O6lgOo3cEdB/ksCq3hmtlC/DlLZ/D8CJ+7VuZnS1rR2naQ==</ds:X509Certificate>
        </ds:X509Data>
      </ds:KeyInfo>
    </md:KeyDescriptor>
    <md:SingleSignOnService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-Redirect" Location="https://idp.example.com/sso"/>
  </md:IDPSSODescriptor>
</md:EntityDescriptor>`

func inflateMDMAuthnRequest(t *testing.T, s string) *saml.AuthnRequest {
	t.Helper()

	decoded, err := base64.StdEncoding.DecodeString(s)
	require.NoError(t, err)

	r := flate.NewReader(bytes.NewReader(decoded))
	defer r.Close()

	var req saml.AuthnRequest
	require.NoError(t, xml.NewDecoder(r).Decode(&req))
	return &req
}

func mdmSSOTestAppConfig(serverURL string, idpConfigured bool) *fleet.AppConfig {
	ac := &fleet.AppConfig{ServerSettings: fleet.ServerSettings{ServerURL: serverURL}}
	if idpConfigured {
		ac.MDM.EndUserAuthentication.SSOProviderSettings = fleet.SSOProviderSettings{
			EntityID: "fleet",
			IDPName:  "TestIDP",
			Metadata: mdmSSOTestMetadata,
		}
	}
	return ac
}

func newMDMSSOTestService(t *testing.T, appConfig *fleet.AppConfig, cfg config.FleetConfig) (*Service, *mock.Store) {
	t.Helper()

	authorizer, err := authz.NewAuthorizer()
	require.NoError(t, err)

	ds := new(mock.Store)
	ds.AppConfigFunc = func(_ context.Context) (*fleet.AppConfig, error) { return appConfig, nil }
	ds.GetWindowsZeroTouchHostByHostUUIDFunc = func(_ context.Context, _ string) (*fleet.WindowsZeroTouchHost, error) {
		return nil, &notFoundError{}
	}

	svcMock := &svcmock.Service{}
	svcMock.NewActivityFunc = func(_ context.Context, _ *fleet.User, _ fleet.ActivityDetails) error { return nil }

	kvs, _ := inMemoryKeyValueStore()

	return &Service{
		Service:         svcMock,
		ds:              ds,
		logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		authz:           authorizer,
		config:          cfg,
		clock:           clock.NewMockClock(),
		keyValueStore:   kvs,
		ssoSessionStore: sso.NewSessionStore(redistest.NopRedis()),
	}, ds
}

func TestInitiateMDMSSOACSURLWithURLPrefix(t *testing.T) {
	// With url_prefix set, the MDM ACS callback URL must carry the subpath exactly
	// once, regardless of whether server_url was configured with or without the
	// subpath. The latter is the configuration older deployments may have used.
	testCases := []struct {
		name      string
		serverURL string
	}{
		{
			name:      "server_url includes the subpath",
			serverURL: "https://fleet.example.com/apps/fleet",
		},
		{
			name:      "server_url omits the subpath",
			serverURL: "https://fleet.example.com",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.TestConfig()
			cfg.Server.URLPrefix = "/apps/fleet"

			svc, _ := newMDMSSOTestService(t, mdmSSOTestAppConfig(tc.serverURL, true), cfg)

			_, _, idpURL, err := svc.InitiateMDMSSO(t.Context(), "", "", "", "", nil)
			require.NoError(t, err)
			require.NotEmpty(t, idpURL)

			parsed, err := url.Parse(idpURL)
			require.NoError(t, err)
			encoded := parsed.Query().Get("SAMLRequest")
			require.NotEmpty(t, encoded)

			authReq := inflateMDMAuthnRequest(t, encoded)
			require.NotNil(t, authReq.AssertionConsumerServiceURL)
			require.Equal(t,
				"https://fleet.example.com/apps/fleet/api/v1/fleet/mdm/sso/callback",
				authReq.AssertionConsumerServiceURL,
			)
		})
	}
}

func TestInitiateMDMSSOSetsNoRelayState(t *testing.T) {
	svc, _ := newMDMSSOTestService(t,
		mdmSSOTestAppConfig("https://fleet.example.com", true), config.TestConfig())

	// Each initiator names its own host UUID and only setup_experience's is
	// seeded, so this also fails if the pending-prompt precondition is ever
	// widened past setup_experience.
	hostUUIDFor := func(initiator string) string { return "host-uuid-for-" + initiator }
	seedEndUserAuthPrompt(t, svc, hostUUIDFor(fleet.SSOInitiatorOrbitSetupExperience))

	for _, initiator := range []string{
		fleet.SSOInitiatorOTAEnroll,
		fleet.SSOInitiatorOrbitSetupExperience,
		fleet.SSOInitiatorAppleMDMSSO,
		fleet.SSOInitiatorAccountDrivenEnroll,
		fleet.SSOInitiatorAccountDrivenEnroll + ":cf2b9a1e4d7c8f36b05e91a2d4c7e830f16b5a92",
	} {
		t.Run(initiator, func(t *testing.T) {
			var deviceInfo *fleet.MDMAppleMachineInfo
			if initiator == fleet.SSOInitiatorAppleMDMSSO {
				deviceInfo = &fleet.MDMAppleMachineInfo{Serial: "SERIAL1", UDID: "udid-1"}
			}
			_, _, idpURL, err := svc.InitiateMDMSSO(t.Context(), initiator, "", hostUUIDFor(initiator), "", deviceInfo)
			require.NoError(t, err)

			parsed, err := url.Parse(idpURL)
			require.NoError(t, err)
			require.Empty(t, parsed.Query().Get("RelayState"))
		})
	}
}

func TestInitiateMDMSSOAppleMDMSSORequiresDeviceIdentity(t *testing.T) {
	svc, _ := newMDMSSOTestService(t,
		mdmSSOTestAppConfig("https://fleet.example.com", true), config.TestConfig())

	for _, tc := range []struct {
		name       string
		deviceInfo *fleet.MDMAppleMachineInfo
	}{
		{"no deviceinfo", nil},
		{"no serial", &fleet.MDMAppleMachineInfo{UDID: "udid-1"}},
		{"no udid", &fleet.MDMAppleMachineInfo{Serial: "SERIAL1"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, idpURL, err := svc.InitiateMDMSSO(t.Context(), fleet.SSOInitiatorAppleMDMSSO, "", "", "", tc.deviceInfo)
			var badReq *fleet.BadRequestError
			require.ErrorAs(t, err, &badReq)
			require.Empty(t, idpURL)
		})
	}

	// other initiators don't need it
	_, _, idpURL, err := svc.InitiateMDMSSO(t.Context(), fleet.SSOInitiatorOTAEnroll, "", "", "", nil)
	require.NoError(t, err)
	require.NotEmpty(t, idpURL)
}

func TestDeviceSSOErrorURL(t *testing.T) {
	require.Equal(t,
		"https://fleet.example.com/device/abc123?sso_error=sso_disabled",
		deviceSSOErrorURL("https://fleet.example.com/device/abc123", "sso_disabled"))

	// an existing query string is preserved
	require.Equal(t,
		"https://fleet.example.com/device/abc123?setup_only=1&sso_error=sso_disabled",
		deviceSSOErrorURL("https://fleet.example.com/device/abc123?setup_only=1", "sso_disabled"))
}

func TestMDMSSOCallbackEarlyFailureRedirects(t *testing.T) {
	testCases := []struct {
		name          string
		idpConfigured bool
		wantRedirect  string
	}{
		{
			name:          "expired handshake",
			idpConfigured: true,
			wantRedirect:  "/mdm/sso/callback?error=true&reason=session_expired",
		},
		{
			name:          "any other early failure",
			idpConfigured: false,
			wantRedirect:  "/mdm/sso/callback?error=true",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			svc, _ := newMDMSSOTestService(t,
				mdmSSOTestAppConfig("https://fleet.example.com", tc.idpConfigured), config.TestConfig())
			redirectURL, byodCookie, deviceSessionID, deviceSessionDuration := svc.MDMSSOCallback(
				t.Context(), "does-not-exist", []byte("<x/>"))

			require.Equal(t, tc.wantRedirect, redirectURL)
			require.Empty(t, byodCookie)
			require.Empty(t, deviceSessionID)
			require.Zero(t, deviceSessionDuration)

			require.Contains(t, []string{
				apple_mdm.FleetUISSOCallbackError,
				apple_mdm.FleetUISSOCallbackSessionExpired,
			}, redirectURL, "early-failure redirect must be one the endpoint can rewrite")
		})
	}
}

// seedEndUserAuthPrompt puts the service in the state a device is in after Fleet
// answered its enroll request with END_USER_AUTH_REQUIRED.
func seedEndUserAuthPrompt(t *testing.T, svc *Service, hostUUID string) {
	t.Helper()
	require.NoError(t, shared_mdm.RecordEndUserAuthPrompt(
		t.Context(), svc.keyValueStore, hostUUID, svc.clock.Now()))
}

func TestInitiateMDMSSOSetupExperienceRequiresPendingPrompt(t *testing.T) {
	// A host UUID is not a secret, so the unauthenticated setup experience SSO
	// flow may only be started for a device Fleet just told to authenticate.
	// Otherwise any IdP user can bind any host to their own account.
	testCases := []struct {
		name string
		// pendingFor is the host UUID Fleet answered END_USER_AUTH_REQUIRED for.
		pendingFor  string
		hostUUID    string
		storeFails  bool
		wantRefused bool
	}{
		{
			name:        "device fleet prompted",
			pendingFor:  "host-uuid-1",
			hostUUID:    "host-uuid-1",
			wantRefused: false,
		},
		{
			name:        "some other host uuid",
			pendingFor:  "host-uuid-1",
			hostUUID:    "victim-uuid",
			wantRefused: true,
		},
		{
			name:        "no host uuid at all",
			pendingFor:  "host-uuid-1",
			hostUUID:    "",
			wantRefused: true,
		},
		{
			name:        "store failure fails closed",
			pendingFor:  "host-uuid-1",
			hostUUID:    "host-uuid-1",
			storeFails:  true,
			wantRefused: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			svc, _ := newMDMSSOTestService(t,
				mdmSSOTestAppConfig("https://fleet.example.com", true), config.TestConfig())
			seedEndUserAuthPrompt(t, svc, tc.pendingFor)
			if tc.storeFails {
				svc.keyValueStore = &mockredis.KeyValueStore{
					GetFunc: func(_ context.Context, _ string) (*string, error) {
						return nil, errors.New("redis is down")
					},
				}
			}

			_, _, idpURL, err := svc.InitiateMDMSSO(
				t.Context(), fleet.SSOInitiatorOrbitSetupExperience, "", tc.hostUUID, "", nil)
			if tc.wantRefused {
				require.Error(t, err)
				require.Empty(t, idpURL)
				return
			}
			require.NoError(t, err)
			require.NotEmpty(t, idpURL)
		})
	}
}

func TestBindHostToIdPAccountFromSSO(t *testing.T) {
	const hostUUID = "host-uuid-1"
	acct := &fleet.MDMIdPAccount{UUID: "acct-uuid-new", Email: "new@example.com"}

	newBindTestService := func(t *testing.T) (*Service, *mock.Store, *[]fleet.ActivityDetails) {
		t.Helper()

		svc, ds := newMDMSSOTestService(t,
			mdmSSOTestAppConfig("https://fleet.example.com", true), config.TestConfig())
		ds.GetMDMIdPAccountByUUIDFunc = func(_ context.Context, uuid string) (*fleet.MDMIdPAccount, error) {
			return &fleet.MDMIdPAccount{UUID: uuid, Email: "old@example.com"}, nil
		}

		var activities []fleet.ActivityDetails
		svc.Service.(*svcmock.Service).NewActivityFunc = func(
			_ context.Context, _ *fleet.User, activity fleet.ActivityDetails,
		) error {
			activities = append(activities, activity)
			return nil
		}
		return svc, ds, &activities
	}

	testCases := []struct {
		name string
		// prompted is whether Fleet is still waiting on this device's end user.
		// Once the device has enrolled the prompt is gone, and a sign-in that
		// started before that may no longer overwrite what enrollment settled on.
		prompted bool
		// previousAcctUUID is the binding the datastore reports the host had.
		previousAcctUUID string
		wantReplace      bool
		// wantActivity is nil when nothing is recorded.
		wantActivity fleet.ActivityDetails
	}{
		{
			// The ordinary first enrollment: no account is linked to the UUID,
			// and no host row exists for it either.
			name:        "binds a prompted device that has nothing linked yet",
			prompted:    true,
			wantReplace: true,
			wantActivity: fleet.ActivityTypeBoundHostToIdPAccount{
				HostUUID: hostUUID, IdPEmail: "new@example.com",
			},
		},
		{
			name:             "replaces while fleet is still waiting on the device",
			prompted:         true,
			previousAcctUUID: "acct-uuid-old",
			wantReplace:      true,
			wantActivity: fleet.ActivityTypeBoundHostToIdPAccount{
				HostUUID: hostUUID, IdPEmail: "new@example.com", ReplacedIdPEmail: "old@example.com",
			},
		},
		{
			// The refusal is the signature of a replayed sign-in, so it is
			// recorded rather than only logged.
			name:             "does not take over the binding of a host that already enrolled",
			previousAcctUUID: "acct-uuid-old",
			wantActivity: fleet.ActivityTypeRefusedHostIdPAccountChange{
				HostUUID: hostUUID, IdPEmail: "new@example.com", ExistingIdPEmail: "old@example.com",
			},
		},
		{
			name: "still fills in a missing binding after enrollment",
			wantActivity: fleet.ActivityTypeBoundHostToIdPAccount{
				HostUUID: hostUUID, IdPEmail: "new@example.com",
			},
		},
		{
			name:             "records nothing when the binding is unchanged",
			previousAcctUUID: acct.UUID,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			svc, ds, activities := newBindTestService(t)
			if tc.prompted {
				seedEndUserAuthPrompt(t, svc, hostUUID)
			}
			ds.AssociateHostMDMIdPAccountFromSSOFunc = func(
				_ context.Context, gotHostUUID string, gotAcctUUID string, replaceExisting bool,
			) (string, error) {
				require.Equal(t, hostUUID, gotHostUUID)
				require.Equal(t, acct.UUID, gotAcctUUID)
				require.Equal(t, tc.wantReplace, replaceExisting)
				return tc.previousAcctUUID, nil
			}

			require.NoError(t, svc.bindHostToIdPAccountFromSSO(t.Context(), hostUUID, "", acct))
			require.True(t, ds.AssociateHostMDMIdPAccountFromSSOFuncInvoked)

			if tc.wantActivity == nil {
				require.Empty(t, *activities)
				return
			}
			require.Equal(t, []fleet.ActivityDetails{tc.wantActivity}, *activities)
		})
	}

	t.Run("fails closed when the prompt store is unreadable", func(t *testing.T) {
		svc, ds, _ := newBindTestService(t)
		svc.keyValueStore = &mockredis.KeyValueStore{
			GetFunc: func(_ context.Context, _ string) (*string, error) {
				return nil, errors.New("redis is down")
			},
		}
		ds.AssociateHostMDMIdPAccountFromSSOFunc = func(
			_ context.Context, _ string, _ string, _ bool,
		) (string, error) {
			t.Fatal("must not write a binding it cannot decide the rule for")
			return "", nil
		}

		require.Error(t, svc.bindHostToIdPAccountFromSSO(t.Context(), hostUUID, "", acct))
	})
}

func TestInitiateMDMSSOWindowsZeroTouch(t *testing.T) {
	const hostUUID = "zero-touch-uuid"
	const token = "the-sign-in-token"
	held := &fleet.WindowsZeroTouchHost{HostID: 1, Status: fleet.WindowsZeroTouchAwaitingSignIn, SignInToken: new(token)}
	settingUp := &fleet.WindowsZeroTouchHost{HostID: 1, Status: fleet.WindowsZeroTouchSettingUp}

	testCases := []struct {
		name          string
		zeroTouchHost *fleet.WindowsZeroTouchHost
		token         string
		idpConfigured bool
		// metadata replaces the IdP's metadata when set.
		metadata string
		// prompted is whether Fleet asked the host's end user to sign in at orbit enrollment.
		prompted bool
		// longSession is whether the sign-in gets the zero-touch session length instead of the configured one.
		longSession bool
		wantErr     func(t *testing.T, err error)
	}{
		{name: "the held host's token starts the sign-in", zeroTouchHost: held, token: token, idpConfigured: true, longSession: true},
		{
			name: "a wrong token is refused", zeroTouchHost: held, token: "wrong", idpConfigured: true,
			wantErr: requireAuthFailed,
		},
		{
			name: "a used token is refused", zeroTouchHost: settingUp, token: token, idpConfigured: true,
			wantErr: requireAuthFailed,
		},
		{
			name: "a token for a host that isn't zero-touch is refused", token: token, idpConfigured: true, prompted: true,
			wantErr: requireAuthFailed,
		},
		{
			name: "no token and no prompt is refused", zeroTouchHost: held, idpConfigured: true,
			wantErr: requireAuthFailed,
		},
		{
			// A prompt from an enrollment before the hold doesn't let a sign-in without the token record the end user.
			name: "a prompt doesn't start a held host's sign-in without the token", zeroTouchHost: held, idpConfigured: true, prompted: true,
			wantErr: requireAuthFailed,
		},
		{name: "a prompt still starts the sign-in once the hold ended", zeroTouchHost: settingUp, idpConfigured: true, prompted: true},
		{
			name: "no IdP gets its own error once the token checks out", zeroTouchHost: held, token: token,
			wantErr: requireSignInStartError(fleet.WindowsZeroTouchIdPNotConfigured, http.StatusConflict),
		},
		{
			name: "metadata that doesn't parse makes the IdP unavailable", zeroTouchHost: held, token: token, idpConfigured: true,
			metadata: "not metadata",
			wantErr:  requireSignInStartError(fleet.WindowsZeroTouchIdPUnavailable, http.StatusBadRequest),
		},
		{
			name: "metadata with no HTTP-Redirect endpoint makes the IdP unavailable", zeroTouchHost: held, token: token, idpConfigured: true,
			metadata: strings.ReplaceAll(mdmSSOTestMetadata, "HTTP-Redirect", "HTTP-POST"),
			wantErr:  requireSignInStartError(fleet.WindowsZeroTouchIdPUnavailable, http.StatusBadRequest),
		},
		{
			name: "an HTTP-Redirect endpoint with no host makes the IdP unavailable", zeroTouchHost: held, token: token, idpConfigured: true,
			metadata: strings.ReplaceAll(mdmSSOTestMetadata, "https://idp.example.com/sso", "https:///sso"),
			wantErr:  requireSignInStartError(fleet.WindowsZeroTouchIdPUnavailable, http.StatusBadRequest),
		},
		{
			name: "no IdP without a token stays a bad request with the reason", prompted: true,
			wantErr: requireSignInStartError(fleet.WindowsZeroTouchIdPNotConfigured, http.StatusBadRequest),
		},
		{
			name: "a wrong token with no IdP doesn't say whether the host waits", zeroTouchHost: held, token: "wrong",
			wantErr: requireAuthFailed,
		},
	}
	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			appConfig := mdmSSOTestAppConfig("https://fleet.example.com", tc.idpConfigured)
			if tc.metadata != "" {
				appConfig.MDM.EndUserAuthentication.Metadata = tc.metadata
			}
			svc, ds := newMDMSSOTestService(t, appConfig, config.TestConfig())
			if tc.prompted {
				seedEndUserAuthPrompt(t, svc, hostUUID)
			}
			ds.GetWindowsZeroTouchHostByHostUUIDFunc = func(ctx context.Context, gotUUID string) (*fleet.WindowsZeroTouchHost, error) {
				require.Equal(t, hostUUID, gotUUID)
				if tc.token == "" {
					require.True(t, ctxdb.IsPrimaryRequired(ctx), "a hold that just started is only on the primary")
				}
				if tc.zeroTouchHost == nil {
					return nil, &notFoundError{}
				}
				return tc.zeroTouchHost, nil
			}

			_, sessionSeconds, idpURL, err := svc.InitiateMDMSSO(t.Context(), fleet.SSOInitiatorOrbitSetupExperience, "", hostUUID, tc.token, nil)
			if tc.wantErr != nil {
				require.Error(t, err)
				require.Empty(t, idpURL)
				tc.wantErr(t, err)
				return
			}
			require.NoError(t, err)
			require.NotEmpty(t, idpURL)
			wantSession := svc.config.Auth.SsoSessionValidityPeriod
			if tc.longSession {
				wantSession = windowsZeroTouchSSOSessionValidity
			}
			require.Equal(t, int(wantSession.Seconds()), sessionSeconds)
		})
	}
}

// The IdP checks apply to every end user sign-in, not only the zero-touch one.
func TestInitiateMDMSSOStartErrorsForOtherInitiators(t *testing.T) {
	for _, tc := range []struct {
		name          string
		idpConfigured bool
		metadata      string
		wantReason    fleet.WindowsZeroTouchSignInError
	}{
		{name: "no IdP", wantReason: fleet.WindowsZeroTouchIdPNotConfigured},
		{name: "metadata that doesn't parse", idpConfigured: true, metadata: "not metadata", wantReason: fleet.WindowsZeroTouchIdPUnavailable},
		{
			name: "an HTTP-Redirect endpoint with no host", idpConfigured: true,
			metadata:   strings.ReplaceAll(mdmSSOTestMetadata, "https://idp.example.com/sso", "https:///sso"),
			wantReason: fleet.WindowsZeroTouchIdPUnavailable,
		},
	} {
		for _, initiator := range []string{fleet.SSOInitiatorAppleMDMSSO, fleet.SSOInitiatorAccountDrivenEnroll} {
			t.Run(tc.name+" "+initiator, func(t *testing.T) {
				appConfig := mdmSSOTestAppConfig("https://fleet.example.com", tc.idpConfigured)
				if tc.metadata != "" {
					appConfig.MDM.EndUserAuthentication.Metadata = tc.metadata
				}
				svc, _ := newMDMSSOTestService(t, appConfig, config.TestConfig())
				deviceInfo := &fleet.MDMAppleMachineInfo{Serial: "SERIAL1", UDID: "udid-1"}

				_, _, idpURL, err := svc.InitiateMDMSSO(t.Context(), initiator, "", "", "", deviceInfo)
				require.Empty(t, idpURL)
				requireSignInStartError(tc.wantReason, http.StatusBadRequest)(t, err)
			})
		}
	}
}

func requireSignInStartError(reason fleet.WindowsZeroTouchSignInError, status int) func(t *testing.T, err error) {
	return func(t *testing.T, err error) {
		t.Helper()
		var startErr *fleet.SSOSignInStartError
		require.ErrorAs(t, err, &startErr)
		require.Equal(t, reason, startErr.Reason)
		require.Equal(t, status, startErr.StatusCode())
	}
}

func requireAuthFailed(t *testing.T, err error) {
	t.Helper()
	var authFailed *fleet.AuthFailedError
	require.ErrorAs(t, err, &authFailed)
}

func TestBindHostToIdPAccountFromSSOWindowsZeroTouch(t *testing.T) {
	const hostUUID = "zero-touch-uuid"
	const token = "the-sign-in-token"
	acct := &fleet.MDMIdPAccount{UUID: "acct-uuid", Email: "end.user@example.com"}

	newZeroTouchBindTestService := func(t *testing.T, signedIn bool) (*Service, *mock.Store, *[]fleet.ActivityDetails) {
		svc, ds := newMDMSSOTestService(t, mdmSSOTestAppConfig("https://fleet.example.com", true), config.TestConfig())
		var activities []fleet.ActivityDetails
		svc.Service.(*svcmock.Service).NewActivityFunc = func(_ context.Context, _ *fleet.User, activity fleet.ActivityDetails) error {
			activities = append(activities, activity)
			return nil
		}
		ds.GetWindowsZeroTouchHostByHostUUIDFunc = func(_ context.Context, _ string) (*fleet.WindowsZeroTouchHost, error) {
			return &fleet.WindowsZeroTouchHost{HostID: 7, Status: fleet.WindowsZeroTouchAwaitingSignIn, SignInToken: new(token)}, nil
		}
		ds.SignInWindowsZeroTouchHostFunc = func(_ context.Context, hostID uint, signInToken, idpAcctUUID string) (bool, string, error) {
			require.Equal(t, uint(7), hostID)
			require.Equal(t, token, signInToken)
			require.Equal(t, acct.UUID, idpAcctUUID)
			return signedIn, "", nil
		}
		ds.MaybeAssociateHostWithScimUserFunc = func(_ context.Context, _ uint) error { return nil }
		ds.AssociateHostMDMIdPAccountFromSSOFunc = func(_ context.Context, _, _ string, _ bool) (string, error) {
			t.Fatal("the sign-in records the end user")
			return "", nil
		}
		return svc, ds, &activities
	}

	t.Run("the sign-in ends the hold and records its end user", func(t *testing.T) {
		svc, ds, activities := newZeroTouchBindTestService(t, true)
		seedEndUserAuthPrompt(t, svc, hostUUID)
		require.NoError(t, svc.bindHostToIdPAccountFromSSO(t.Context(), hostUUID, token, acct))
		require.True(t, ds.SignInWindowsZeroTouchHostFuncInvoked)
		require.True(t, ds.MaybeAssociateHostWithScimUserFuncInvoked)
		require.Equal(t, []fleet.ActivityDetails{fleet.ActivityTypeBoundHostToIdPAccount{HostUUID: hostUUID, IdPEmail: acct.Email}}, *activities)
		pending, err := shared_mdm.HasEndUserAuthPrompt(t.Context(), svc.keyValueStore, hostUUID, svc.clock.Now())
		require.NoError(t, err)
		require.False(t, pending, "no other sign-in can start for the device")
	})

	t.Run("a sign-in without the token keeps the end user of a host that's setting up", func(t *testing.T) {
		svc, ds, activities := newZeroTouchBindTestService(t, true)
		ds.GetWindowsZeroTouchHostByHostUUIDFunc = func(ctx context.Context, _ string) (*fleet.WindowsZeroTouchHost, error) {
			require.True(t, ctxdb.IsPrimaryRequired(ctx), "a hold that just started is only on the primary")
			return &fleet.WindowsZeroTouchHost{HostID: 7, Status: fleet.WindowsZeroTouchSettingUp}, nil
		}
		ds.AssociateHostMDMIdPAccountFromSSOFunc = func(_ context.Context, _, _ string, replaceExisting bool) (string, error) {
			require.False(t, replaceExisting)
			return "signed-in-acct-uuid", nil
		}
		ds.GetMDMIdPAccountByUUIDFunc = func(_ context.Context, _ string) (*fleet.MDMIdPAccount, error) {
			return &fleet.MDMIdPAccount{Email: "signed.in@example.com"}, nil
		}
		seedEndUserAuthPrompt(t, svc, hostUUID)
		require.NoError(t, svc.bindHostToIdPAccountFromSSO(t.Context(), hostUUID, "", acct))
		require.True(t, ds.AssociateHostMDMIdPAccountFromSSOFuncInvoked)
		require.Equal(t, []fleet.ActivityDetails{fleet.ActivityTypeRefusedHostIdPAccountChange{
			HostUUID: hostUUID, IdPEmail: acct.Email, ExistingIdPEmail: "signed.in@example.com",
		}}, *activities)
	})

	t.Run("a token that was used meanwhile is refused", func(t *testing.T) {
		svc, ds, activities := newZeroTouchBindTestService(t, false)
		requireAuthFailed(t, svc.bindHostToIdPAccountFromSSO(t.Context(), hostUUID, token, acct))
		require.False(t, ds.MaybeAssociateHostWithScimUserFuncInvoked)
		require.Empty(t, *activities)
	})

	t.Run("a sign-in without the token doesn't record the end user of a held host", func(t *testing.T) {
		svc, ds, activities := newZeroTouchBindTestService(t, true)
		seedEndUserAuthPrompt(t, svc, hostUUID)
		requireAuthFailed(t, svc.bindHostToIdPAccountFromSSO(t.Context(), hostUUID, "", acct))
		require.False(t, ds.SignInWindowsZeroTouchHostFuncInvoked)
		require.Empty(t, *activities)
	})

	t.Run("a host that isn't zero-touch is refused", func(t *testing.T) {
		svc, ds, activities := newZeroTouchBindTestService(t, true)
		ds.GetWindowsZeroTouchHostByHostUUIDFunc = func(_ context.Context, _ string) (*fleet.WindowsZeroTouchHost, error) {
			return nil, &notFoundError{}
		}
		requireAuthFailed(t, svc.bindHostToIdPAccountFromSSO(t.Context(), hostUUID, token, acct))
		require.False(t, ds.SignInWindowsZeroTouchHostFuncInvoked)
		require.Empty(t, *activities)
	})
}
