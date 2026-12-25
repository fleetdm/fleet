package service

import (
	"bytes"
	"compress/flate"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/crewjam/saml"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/datastore/redis/redistest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

type integrationSSOTestSuite struct {
	suite.Suite
	withServer
}

func (s *integrationSSOTestSuite) SetupSuite() {
	s.withDS.SetupSuite("integrationSSOTestSuite")

	pool := redistest.SetupRedis(s.T(), "zz", false, false, false)
	opts := &TestServerOpts{Pool: pool, DBConns: s.dbConns}
	if os.Getenv("FLEET_INTEGRATION_TESTS_DISABLE_LOG") != "" {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	users, server := RunServerForTestsWithDS(s.T(), s.ds, opts)
	s.server = server
	s.users = users
	s.token = s.getTestAdminToken()
}

func TestIntegrationsSSO(t *testing.T) {
	testingSuite := new(integrationSSOTestSuite)
	testingSuite.s = &testingSuite.Suite
	suite.Run(t, testingSuite)
}

func (s *integrationSSOTestSuite) TestGetSSOSettings() {
	t := s.T()

	acResp := appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(fmt.Sprintf(`{
		"sso_settings": {
			"enable_sso": true,
			"entity_id": "https://localhost:8080",
			"idp_name": "SimpleSAML",
			"metadata_url": "%s",
			"enable_jit_provisioning": false
		}
	}`, testSAMLIDPMetadataURL)), http.StatusOK, &acResp)
	require.NotNil(t, acResp)

	// double-check the settings
	var resGet ssoSettingsResponse
	s.DoJSON("GET", "/api/v1/fleet/sso", nil, http.StatusOK, &resGet)
	require.True(t, resGet.Settings.SSOEnabled)

	// Javascript redirect URLs are forbidden
	var resIni initiateSSOResponse
	s.DoJSON("POST", "/api/v1/fleet/sso", map[string]string{"relay_url": "javascript:alert(1)"}, http.StatusBadRequest, &resIni)

	// initiate an SSO auth
	resIni = initiateSSOResponse{}
	s.DoJSON("POST", "/api/v1/fleet/sso", map[string]string{}, http.StatusOK, &resIni)
	require.NotEmpty(t, resIni.URL)

	parsed, err := url.Parse(resIni.URL)
	require.NoError(t, err)
	q := parsed.Query()
	encoded := q.Get("SAMLRequest")
	assert.NotEmpty(t, encoded)
	authReq := inflate(t, encoded)
	assert.Equal(t, "https://localhost:8080", authReq.Issuer.Value)
	assert.Equal(t, "Fleet", authReq.ProviderName)
	assert.True(t, strings.HasPrefix(authReq.ID, "fleet-"), authReq.ID)
}

func (s *integrationSSOTestSuite) TestSSOInvalidMetadataURL() {
	t := s.T()

	badMetadataUrl := "https://www.fleetdm.com"
	acResp := appConfigResponse{}
	s.DoJSON(
		"PATCH", "/api/latest/fleet/config", json.RawMessage(
			`{
		"sso_settings": {
			"enable_sso": true,
			"entity_id": "https://localhost:8080",
			"idp_name": "SimpleSAML",
			"metadata_url": "`+badMetadataUrl+`",
			"enable_jit_provisioning": false
		}
	}`,
		), http.StatusOK, &acResp,
	)
	require.NotNil(t, acResp)

	var resIni initiateSSOResponse
	expectedStatus := http.StatusBadRequest
	t.Logf("Expecting 400 %v status when bad SSO metadata_url is set: %v", expectedStatus, badMetadataUrl)
	s.DoJSON("POST", "/api/v1/fleet/sso", map[string]string{}, expectedStatus, &resIni)
}

func (s *integrationSSOTestSuite) TestSSOInvalidMetadata() {
	t := s.T()

	badMetadata := "<EntityDescriptor>foo</EntityDescriptor>"
	acResp := appConfigResponse{}
	s.DoJSON(
		"PATCH", "/api/latest/fleet/config", json.RawMessage(
			`{
		"sso_settings": {
			"enable_sso": true,
			"entity_id": "https://localhost:8080",
			"idp_name": "SimpleSAML",
			"metadata": "`+badMetadata+`",
			"metadata_url": "",
			"enable_jit_provisioning": false
		}
	}`,
		), http.StatusOK, &acResp,
	)
	require.NotNil(t, acResp)

	var resIni initiateSSOResponse
	expectedStatus := http.StatusBadRequest
	t.Logf("Expecting %v status when bad SSO metadata is provided: %v", expectedStatus, badMetadata)
	s.DoJSON("POST", "/api/v1/fleet/sso", map[string]string{}, expectedStatus, &resIni)
}

func (s *integrationSSOTestSuite) TestSSOValidation() {
	acResp := appConfigResponse{}
	// Test we are validating metadata_url
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
		"sso_settings": {
			"enable_sso": true,
			"entity_id": "https://localhost:8080",
			"idp_name": "SimpleSAML",
			"metadata_url": "ssh://localhost:9080/simplesaml/saml2/idp/metadata.php"
		}
	}`), http.StatusUnprocessableEntity, &acResp)
}

func (s *integrationSSOTestSuite) TestSSOLogin() {
	t := s.T()

	acResp := appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(fmt.Sprintf(`{
        "server_settings": {
          "server_url": "https://localhost:8080"
        },
		"sso_settings": {
			"enable_sso": true,
			"entity_id": "https://localhost:8080",
			"idp_name": "SimpleSAML",
			"metadata_url": "%s"
		}
	}`, testSAMLIDPMetadataURL)), http.StatusOK, &acResp)
	require.NotNil(t, acResp)

	// Register current number of activities.
	activitiesResp := listActivitiesResponse{}
	s.DoJSON("GET", "/api/latest/fleet/activities", nil, http.StatusOK, &activitiesResp)
	require.NoError(t, activitiesResp.Err)
	oldActivitiesCount := len(activitiesResp.Activities)

	// users can't login if they don't have an account on free plans
	body := s.LoginSSOUser("sso_user", "user123#")
	require.Contains(t, body, "/login?status=account_invalid")

	newActivitiesCount := 1
	checkNewFailedLoginActivity := func() {
		activitiesResp = listActivitiesResponse{}
		s.DoJSON("GET", "/api/latest/fleet/activities", nil, http.StatusOK, &activitiesResp)
		require.NoError(t, activitiesResp.Err)
		require.Len(t, activitiesResp.Activities, oldActivitiesCount+newActivitiesCount)
		sort.Slice(activitiesResp.Activities, func(i, j int) bool {
			return activitiesResp.Activities[i].ID < activitiesResp.Activities[j].ID
		})
		activity := activitiesResp.Activities[len(activitiesResp.Activities)-1]
		require.Equal(t, activity.Type, fleet.ActivityTypeUserFailedLogin{}.ActivityName())
		require.NotNil(t, activity.Details)
		actDetails := fleet.ActivityTypeUserFailedLogin{}
		err := json.Unmarshal(*activity.Details, &actDetails)
		require.NoError(t, err)
		require.Equal(t, "sso_user@example.com", actDetails.Email)

		newActivitiesCount++
	}

	// A new activity item for the failed SSO login is created.
	checkNewFailedLoginActivity()

	// users can't login if they don't have an account on free plans
	// even if JIT provisioning is enabled
	ac, err := s.ds.AppConfig(context.Background())
	require.NoError(t, err)
	ac.SSOSettings.EnableJITProvisioning = true
	err = s.ds.SaveAppConfig(context.Background(), ac)
	require.NoError(t, err)
	body = s.LoginSSOUser("sso_user", "user123#")
	require.Contains(t, body, "/login?status=account_invalid")

	// A new activity item for the failed SSO login is created.
	checkNewFailedLoginActivity()

	// an user created by an admin without SSOEnabled can't log-in
	params := fleet.UserPayload{
		Name:       ptr.String("SSO User 1"),
		Email:      ptr.String("sso_user@example.com"),
		GlobalRole: ptr.String(fleet.RoleObserver),
		SSOEnabled: ptr.Bool(false),
	}
	s.Do("POST", "/api/latest/fleet/users/admin", &params, http.StatusUnprocessableEntity)
	body = s.LoginSSOUser("sso_user", "user123#")
	require.Contains(t, body, "/login?status=account_invalid")

	// A new activity item for the failed SSO login is created.
	checkNewFailedLoginActivity()

	// A user created by an admin with SSOEnabled is able to log-in
	params = fleet.UserPayload{
		Name:       ptr.String("SSO User 2"),
		Email:      ptr.String("sso_user2@example.com"),
		GlobalRole: ptr.String(fleet.RoleObserver),
		SSOEnabled: ptr.Bool(true),
	}
	s.Do("POST", "/api/latest/fleet/users/admin", &params, http.StatusOK)
	body = s.LoginSSOUser("sso_user2", "user123#")
	require.Contains(t, body, "Redirecting to Fleet at  ...")

	// a new activity item is created
	activitiesResp = listActivitiesResponse{}
	s.DoJSON("GET", "/api/latest/fleet/activities", nil, http.StatusOK, &activitiesResp)
	require.NoError(t, activitiesResp.Err)
	require.NotEmpty(t, activitiesResp.Activities)
	require.Condition(t, func() bool {
		for _, a := range activitiesResp.Activities {
			if (a.Type == fleet.ActivityTypeUserLoggedIn{}.ActivityName()) && *a.ActorEmail == "sso_user2@example.com" {
				return true
			}
		}
		return false
	})
}

func (s *integrationSSOTestSuite) TestSSOLoginDisallowedWithPremiumRoles() {
	t := s.T()

	acResp := appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(fmt.Sprintf(`{
        "server_settings": {
          "server_url": "https://localhost:8080"
        },
		"sso_settings": {
			"enable_sso": true,
			"entity_id": "https://localhost:8080",
			"idp_name": "SimpleSAML",
			"metadata_url": "%s"
		}
	}`, testSAMLIDPMetadataURL)), http.StatusOK, &acResp)
	require.NotNil(t, acResp)

	user, err := s.ds.UserByEmail(t.Context(), "sso_user2@example.com")
	switch {
	case fleet.IsNotFound(err):
		// OK, proceed.
	case err == nil:
		// Cleanup (probably created by other tests)
		err = s.ds.DeleteUser(t.Context(), user.ID)
		require.NoError(t, err)
	default:
		require.NoError(t, err)
	}

	t.Run("global premium roles", func(t *testing.T) {
		for _, role := range []string{fleet.RoleTechnician, fleet.RoleObserverPlus} {
			// Create user.
			u := &fleet.User{
				Name:       "SSO User 2",
				Email:      "sso_user2@example.com",
				GlobalRole: ptr.String(role),
				SSOEnabled: true,
				Password:   []byte{},
			}
			u, err := s.ds.NewUser(t.Context(), u)
			require.NoError(t, err)

			// Attempt to log in.
			res := s.loginSSOUser("sso_user2", "user123#", "/api/v1/fleet/sso", http.StatusPaymentRequired)
			t.Cleanup(func() {
				res.Body.Close()
			})

			// Cleanup user.
			err = s.ds.DeleteUser(t.Context(), u.ID)
			require.NoError(t, err)
		}
	})
}

func (s *integrationSSOTestSuite) TestPerformRequiredPasswordResetWithSSO() {
	// ensure that on exit, the admin token is used
	defer func() { s.token = s.getTestAdminToken() }()

	t := s.T()

	// create a non-SSO user
	var createResp createUserResponse
	userRawPwd := test.GoodPassword
	params := fleet.UserPayload{
		Name:       ptr.String("extra"),
		Email:      ptr.String("extra@asd.com"),
		Password:   ptr.String(userRawPwd),
		GlobalRole: ptr.String(fleet.RoleObserver),
	}
	s.DoJSON("POST", "/api/latest/fleet/users/admin", params, http.StatusOK, &createResp)
	assert.NotZero(t, createResp.User.ID)
	assert.True(t, createResp.User.AdminForcedPasswordReset)
	nonSSOUser := *createResp.User

	// enable SSO
	acResp := appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(fmt.Sprintf(`{
		"sso_settings": {
			"enable_sso": true,
			"entity_id": "https://localhost:8080",
			"idp_name": "SimpleSAML",
			"metadata_url": "%s"
		}
	}`, testSAMLIDPMetadataURL)), http.StatusOK, &acResp)
	require.NotNil(t, acResp)

	// perform a required password change using the non-SSO user, works
	s.token = s.getTestToken(nonSSOUser.Email, userRawPwd)
	perfPwdResetResp := performRequiredPasswordResetResponse{}
	newRawPwd := "new_password2!"
	s.DoJSON("POST", "/api/latest/fleet/perform_required_password_reset", performRequiredPasswordResetRequest{
		Password: newRawPwd,
	}, http.StatusOK, &perfPwdResetResp)
	require.False(t, perfPwdResetResp.User.AdminForcedPasswordReset)

	// trick the user into one with SSO enabled (we could create that user but it
	// won't have a password nor an API token to use for the request, so we mock
	// it in the DB)
	mysqltest.ExecAdhocSQL(t, s.ds, func(db sqlx.ExtContext) error {
		_, err := db.ExecContext(
			context.Background(),
			"UPDATE users SET sso_enabled = 1, admin_forced_password_reset = 1 WHERE id = ?",
			nonSSOUser.ID,
		)
		return err
	})

	// perform a required password change using the mocked SSO user, disallowed
	perfPwdResetResp = performRequiredPasswordResetResponse{}
	newRawPwd = "new_password2!"
	s.DoJSON("POST", "/api/latest/fleet/perform_required_password_reset", performRequiredPasswordResetRequest{
		Password: newRawPwd,
	}, http.StatusForbidden, &perfPwdResetResp)
}

func inflate(t *testing.T, s string) *saml.AuthnRequest {
	t.Helper()

	decoded, err := base64.StdEncoding.DecodeString(s)
	require.NoError(t, err)

	r := flate.NewReader(bytes.NewReader(decoded))
	defer r.Close()

	var req saml.AuthnRequest
	require.NoError(t, xml.NewDecoder(r).Decode(&req))
	return &req
}

func (s *integrationSSOTestSuite) TestSSOLoginWithMetadata() {
	t := s.T()

	acResp := appConfigResponse{}
	metadata, err := json.Marshal(fmt.Appendf(nil, `<?xml version="1.0"?>
<md:EntityDescriptor xmlns:md="urn:oasis:names:tc:SAML:2.0:metadata" xmlns:ds="http://www.w3.org/2000/09/xmldsig#" entityID="%s">
  <md:IDPSSODescriptor protocolSupportEnumeration="urn:oasis:names:tc:SAML:2.0:protocol">
    <md:KeyDescriptor use="signing">
      <ds:KeyInfo xmlns:ds="http://www.w3.org/2000/09/xmldsig#">
        <ds:X509Data>
          <ds:X509Certificate>MIIDXTCCAkWgAwIBAgIJALmVVuDWu4NYMA0GCSqGSIb3DQEBCwUAMEUxCzAJBgNVBAYTAkFVMRMwEQYDVQQIDApTb21lLVN0YXRlMSEwHwYDVQQKDBhJbnRlcm5ldCBXaWRnaXRzIFB0eSBMdGQwHhcNMTYxMjMxMTQzNDQ3WhcNNDgwNjI1MTQzNDQ3WjBFMQswCQYDVQQGEwJBVTETMBEGA1UECAwKU29tZS1TdGF0ZTEhMB8GA1UECgwYSW50ZXJuZXQgV2lkZ2l0cyBQdHkgTHRkMIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAzUCFozgNb1h1M0jzNRSCjhOBnR+uVbVpaWfXYIR+AhWDdEe5ryY+CgavOg8bfLybyzFdehlYdDRgkedEB/GjG8aJw06l0qF4jDOAw0kEygWCu2mcH7XOxRt+YAH3TVHa/Hu1W3WjzkobqqqLQ8gkKWWM27fOgAZ6GieaJBN6VBSMMcPey3HWLBmc+TYJmv1dbaO2jHhKh8pfKw0W12VM8P1PIO8gv4Phu/uuJYieBWKixBEyy0lHjyixYFCR12xdh4CA47q958ZRGnnDUGFVE1QhgRacJCOZ9bd5t9mr8KLaVBYTCJo5ERE8jymab5dPqe5qKfJsCZiqWglbjUo9twIDAQABo1AwTjAdBgNVHQ4EFgQUxpuwcs/CYQOyui+r1G+3KxBNhxkwHwYDVR0jBBgwFoAUxpuwcs/CYQOyui+r1G+3KxBNhxkwDAYDVR0TBAUwAwEB/zANBgkqhkiG9w0BAQsFAAOCAQEAAiWUKs/2x/viNCKi3Y6blEuCtAGhzOOZ9EjrvJ8+COH3Rag3tVBWrcBZ3/uhhPq5gy9lqw4OkvEws99/5jFsX1FJ6MKBgqfuy7yh5s1YfM0ANHYczMmYpZeAcQf2CGAaVfwTTfSlzNLsF2lW/ly7yapFzlYSJLGoVE+OHEu8g5SlNACUEfkXw+5Eghh+KzlIN7R6Q7r2ixWNFBC/jWf7NKUfJyX8qIG5md1YUeT6GBW9Bm2/1/RiO24JTaYlfLdKK9TYb8sG5B+OLab2DImG99CJ25RkAcSobWNF5zD0O6lgOo3cEdB/ksCq3hmtlC/DlLZ/D8CJ+7VuZnS1rR2naQ==</ds:X509Certificate>
        </ds:X509Data>
      </ds:KeyInfo>
    </md:KeyDescriptor>
    <md:KeyDescriptor use="encryption">
      <ds:KeyInfo xmlns:ds="http://www.w3.org/2000/09/xmldsig#">
        <ds:X509Data>
          <ds:X509Certificate>MIIDXTCCAkWgAwIBAgIJALmVVuDWu4NYMA0GCSqGSIb3DQEBCwUAMEUxCzAJBgNVBAYTAkFVMRMwEQYDVQQIDApTb21lLVN0YXRlMSEwHwYDVQQKDBhJbnRlcm5ldCBXaWRnaXRzIFB0eSBMdGQwHhcNMTYxMjMxMTQzNDQ3WhcNNDgwNjI1MTQzNDQ3WjBFMQswCQYDVQQGEwJBVTETMBEGA1UECAwKU29tZS1TdGF0ZTEhMB8GA1UECgwYSW50ZXJuZXQgV2lkZ2l0cyBQdHkgTHRkMIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAzUCFozgNb1h1M0jzNRSCjhOBnR+uVbVpaWfXYIR+AhWDdEe5ryY+CgavOg8bfLybyzFdehlYdDRgkedEB/GjG8aJw06l0qF4jDOAw0kEygWCu2mcH7XOxRt+YAH3TVHa/Hu1W3WjzkobqqqLQ8gkKWWM27fOgAZ6GieaJBN6VBSMMcPey3HWLBmc+TYJmv1dbaO2jHhKh8pfKw0W12VM8P1PIO8gv4Phu/uuJYieBWKixBEyy0lHjyixYFCR12xdh4CA47q958ZRGnnDUGFVE1QhgRacJCOZ9bd5t9mr8KLaVBYTCJo5ERE8jymab5dPqe5qKfJsCZiqWglbjUo9twIDAQABo1AwTjAdBgNVHQ4EFgQUxpuwcs/CYQOyui+r1G+3KxBNhxkwHwYDVR0jBBgwFoAUxpuwcs/CYQOyui+r1G+3KxBNhxkwDAYDVR0TBAUwAwEB/zANBgkqhkiG9w0BAQsFAAOCAQEAAiWUKs/2x/viNCKi3Y6blEuCtAGhzOOZ9EjrvJ8+COH3Rag3tVBWrcBZ3/uhhPq5gy9lqw4OkvEws99/5jFsX1FJ6MKBgqfuy7yh5s1YfM0ANHYczMmYpZeAcQf2CGAaVfwTTfSlzNLsF2lW/ly7yapFzlYSJLGoVE+OHEu8g5SlNACUEfkXw+5Eghh+KzlIN7R6Q7r2ixWNFBC/jWf7NKUfJyX8qIG5md1YUeT6GBW9Bm2/1/RiO24JTaYlfLdKK9TYb8sG5B+OLab2DImG99CJ25RkAcSobWNF5zD0O6lgOo3cEdB/ksCq3hmtlC/DlLZ/D8CJ+7VuZnS1rR2naQ==</ds:X509Certificate>
        </ds:X509Data>
      </ds:KeyInfo>
    </md:KeyDescriptor>
    <md:SingleLogoutService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-Redirect" Location="%s"/>
    <md:NameIDFormat>urn:oasis:names:tc:SAML:2.0:nameid-format:transient</md:NameIDFormat>
    <md:SingleSignOnService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-Redirect" Location="%s"/>
  </md:IDPSSODescriptor>
</md:EntityDescriptor>`, testSAMLIDPMetadataURL, testSAMLIDPSLOURL, testSAMLIDPSSOURL))
	require.NoError(t, err)
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(fmt.Sprintf(`{
		"server_settings": {
			"server_url": "https://localhost:8080"
		},
		"sso_settings": {
			"enable_sso": true,
			"entity_id": "https://localhost:8080",
			"idp_name": "SimpleSAML",
			"metadata": %s
		}
	}`, metadata)), http.StatusOK, &acResp)
	require.NotNil(t, acResp)

	// Create sso_user2@example.com if it doesn't exist (because this is
	// a free instance and doesn't support enable_jit_provisioning).
	u := &fleet.User{
		Name:       "SSO User 2",
		Email:      "sso_user2@example.com",
		GlobalRole: ptr.String(fleet.RoleObserver),
		SSOEnabled: true,
		Password:   []byte{},
	}
	_, _ = s.ds.NewUser(context.Background(), u)

	body := s.LoginSSOUser("sso_user2", "user123#")
	require.Contains(t, body, "Redirecting to Fleet at  ...")
}

// This test increases coverage on using server_url.hostname as
// entity_id when not set, and audience validation errors.
func (s *integrationSSOTestSuite) TestSSOLoginNoEntityID() {
	t := s.T()

	acResp := appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(fmt.Sprintf(`{
        "server_settings": {
          "server_url": "https://localhost:8080"
        },
		"sso_settings": {
			"enable_sso": true,
			"entity_id": "localhost",
			"idp_name": "SimpleSAML",
			"metadata_url": "%s"
		}
	}`, testSAMLIDPMetadataURL)), http.StatusOK, &acResp)
	require.NotNil(t, acResp)

	ac, err := s.ds.AppConfig(context.Background())
	require.NoError(t, err)
	ac.SSOSettings.EntityID = ""
	err = s.ds.SaveAppConfig(context.Background(), ac)
	require.NoError(t, err)

	// Create sso_user2@example.com if it doesn't exist (because this is
	// a free instance and doesn't support enable_jit_provisioning).
	u := &fleet.User{
		Name:       "SSO User 2",
		Email:      "sso_user2@example.com",
		GlobalRole: ptr.String(fleet.RoleObserver),
		SSOEnabled: true,
		Password:   []byte{},
	}
	_, _ = s.ds.NewUser(context.Background(), u)

	body := s.LoginSSOUser("sso_user2", "user123#")
	// Fails due to `audience restriction validation failed: wrong audience: [{Audience:{Value:localhost}}]`
	require.Contains(t, body, "/login?status=error")
}

// This test increases coverage to test failure on ParseXMLResponse.
func (s *integrationSSOTestSuite) TestSSOLoginSAMLResponseTampered() {
	t := s.T()

	if _, ok := os.LookupEnv("SAML_IDP_TEST"); !ok {
		t.Skip("SSO tests are disabled")
	}

	acResp := appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(fmt.Sprintf(`{
        "server_settings": {
          "server_url": "https://localhost:8080"
        },
		"sso_settings": {
			"enable_sso": true,
			"entity_id": "sso.test.com",
			"idp_name": "SimpleSAML",
			"metadata_url": "%s"
		}
	}`, testSAMLIDPMetadataURL)), http.StatusOK, &acResp)
	require.NotNil(t, acResp)

	// Create sso_user2@example.com if it doesn't exist (because this is
	// a free instance and doesn't support enable_jit_provisioning).
	u := &fleet.User{
		Name:       "SSO User 2",
		Email:      "sso_user2@example.com",
		GlobalRole: ptr.String(fleet.RoleObserver),
		SSOEnabled: true,
		Password:   []byte{},
	}
	_, _ = s.ds.NewUser(context.Background(), u)

	idpUsername := "sso_user2"
	client := s.newSSOTestClient()
	var resIni initiateSSOResponse
	res := s.doWithClient(client, "POST", "/api/v1/fleet/sso", []byte(`{}`), http.StatusOK, nil)
	require.NoError(t, json.NewDecoder(res.Body).Decode(&resIni))
	require.NoError(t, resIni.Error())
	samlResponse := s.completeSAMLLogin(client, resIni.URL, idpUsername, "user123#")
	samlResponseDecoded, err := base64.RawStdEncoding.DecodeString(samlResponse)
	require.NoError(t, err)

	tamperedSAMLResponseDecoded := strings.ReplaceAll(string(samlResponseDecoded), idpUsername, "sso_us3r2")
	tamperedSAMLResponseEncoded := base64.RawStdEncoding.EncodeToString([]byte(tamperedSAMLResponseDecoded))

	res = s.doWithClient(client, "POST", "/api/v1/fleet/sso/callback", nil, http.StatusOK, nil, "SAMLResponse", tamperedSAMLResponseEncoded)
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	require.Contains(t, string(body), "/login?status=error")
}

// Enabling IdP-initiated login must not relax the InResponseTo check for
// SP-initiated logins, which do have a Fleet-issued request ID to compare
// against.
func (s *integrationSSOTestSuite) TestSSOLoginSessionExpired() {
	t := s.T()

	acResp := appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(fmt.Sprintf(`{
        "server_settings": {
          "server_url": "https://localhost:8080"
        },
		"sso_settings": {
			"enable_sso": true,
			"enable_sso_idp_login": false,
			"entity_id": "sso.test.com",
			"idp_name": "SimpleSAML",
			"metadata_url": "%s"
		}
	}`, testSAMLIDPMetadataURL)), http.StatusOK, &acResp)
	require.NotNil(t, acResp)

	u := &fleet.User{
		Name:       "SSO User 2",
		Email:      "sso_user2@example.com",
		GlobalRole: new(fleet.RoleObserver),
		SSOEnabled: true,
		Password:   []byte{},
	}
	_, _ = s.ds.NewUser(context.Background(), u)

	client := s.newSSOTestClient()
	var resIni initiateSSOResponse
	res := s.doWithClient(client, "POST", "/api/v1/fleet/sso", []byte(`{}`), http.StatusOK, nil)
	require.NoError(t, json.NewDecoder(res.Body).Decode(&resIni))
	require.NoError(t, resIni.Error())
	var sessionCookie *http.Cookie
	for _, c := range res.Cookies() {
		if c.Name == cookieNameSSOSession {
			sessionCookie = c
		}
	}
	require.NotNil(t, sessionCookie)
	require.Equal(t, http.SameSiteNoneMode, sessionCookie.SameSite)
	samlResponse := s.completeSAMLLogin(client, resIni.URL, "sso_user2", "user123#")

	// The browser dropped the handshake cookie, or it outlived its session.
	res = s.DoRawNoAuth("POST", "/api/v1/fleet/sso/callback?SAMLResponse="+url.QueryEscape(samlResponse), nil, http.StatusOK)
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	require.Contains(t, string(body), "/login?status=session_expired")
}

func (s *integrationSSOTestSuite) TestSSOLoginIdPInitiatedEnabledKeepsRequestIDCheck() {
	t := s.T()

	acResp := appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(fmt.Sprintf(`{
        "server_settings": {
          "server_url": "https://localhost:8080"
        },
		"sso_settings": {
			"enable_sso": true,
			"enable_sso_idp_login": true,
			"entity_id": "sso.test.com",
			"idp_name": "SimpleSAML",
			"metadata_url": "%s"
		}
	}`, testSAMLIDPMetadataURL)), http.StatusOK, &acResp)
	require.NotNil(t, acResp)

	u := &fleet.User{
		Name:       "SSO User 2",
		Email:      "sso_user2@example.com",
		GlobalRole: new(fleet.RoleObserver),
		SSOEnabled: true,
		Password:   []byte{},
	}
	_, _ = s.ds.NewUser(context.Background(), u)

	// A regular SP-initiated login still works with the setting on.
	body := s.LoginSSOUser("sso_user2", "user123#")
	require.Contains(t, body, "Redirecting to Fleet at  ...")

	// Start two SSO flows on the same client. The cookie jar keeps the second
	// session cookie, but the IdP is answering the first request, so the
	// response's InResponseTo does not match the session's request ID.
	client := s.newSSOTestClient()
	var firstIni initiateSSOResponse
	res := s.doWithClient(client, "POST", "/api/v1/fleet/sso", []byte(`{}`), http.StatusOK, nil)
	require.NoError(t, json.NewDecoder(res.Body).Decode(&firstIni))
	require.NoError(t, firstIni.Error())
	var secondIni initiateSSOResponse
	res = s.doWithClient(client, "POST", "/api/v1/fleet/sso", []byte(`{}`), http.StatusOK, nil)
	require.NoError(t, json.NewDecoder(res.Body).Decode(&secondIni))
	require.NoError(t, secondIni.Error())
	require.NotEqual(t, firstIni.URL, secondIni.URL)

	samlResponse := s.completeSAMLLogin(client, firstIni.URL, "sso_user2", "user123#")
	res = s.doWithClient(client, "POST", "/api/v1/fleet/sso/callback", nil, http.StatusOK, nil, "SAMLResponse", samlResponse)
	defer res.Body.Close()
	rawBody, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	require.Contains(t, string(rawBody), "/login?status=error")
}

func (s *integrationSSOTestSuite) TestSSOLoginSAMLResponseReplay() {
	t := s.T()

	acResp := appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(fmt.Sprintf(`{
        "server_settings": {
          "server_url": "https://localhost:8080"
        },
		"sso_settings": {
			"enable_sso": true,
			"enable_sso_idp_login": true,
			"entity_id": "sso.test.com",
			"idp_name": "SimpleSAML",
			"metadata_url": "%s"
		}
	}`, testSAMLIDPMetadataURL)), http.StatusOK, &acResp)
	require.NotNil(t, acResp)

	u := &fleet.User{
		Name:       "SSO User 2",
		Email:      "sso_user2@example.com",
		GlobalRole: new(fleet.RoleObserver),
		SSOEnabled: true,
		Password:   []byte{},
	}
	_, _ = s.ds.NewUser(context.Background(), u)

	postCallback := func(samlResponse string) string {
		res := s.DoRawNoAuth("POST", "/api/v1/fleet/sso/callback?SAMLResponse="+url.QueryEscape(samlResponse), nil, http.StatusOK)
		defer res.Body.Close()
		body, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		return string(body)
	}

	// IdP-initiated: the same signed response logs in once, and only once.
	client := s.newSSOTestClient()
	idpInitiatedResponse := s.completeSAMLLogin(client,
		fmt.Sprintf("%s?spentityid=%s", testSAMLIDPSSOURL, "sso.test.com"), "sso_user2", "user123#")
	idpBody := postCallback(idpInitiatedResponse)
	require.Contains(t, idpBody, "Redirecting to Fleet at / ...")
	// CSP blocks inline scripts, so the redirect must not rely on one.
	require.Contains(t, idpBody, `<meta http-equiv="refresh" content="0;url=/">`)
	require.NotContains(t, idpBody, "<script")
	require.Contains(t, postCallback(idpInitiatedResponse), "/login?status=error")

	// SP-initiated: after the user logs in with the response, posting it again
	// without the session cookie must not be accepted as an IdP-initiated login.
	client = s.newSSOTestClient()
	var resIni initiateSSOResponse
	res := s.doWithClient(client, "POST", "/api/v1/fleet/sso", []byte(`{}`), http.StatusOK, nil)
	require.NoError(t, json.NewDecoder(res.Body).Decode(&resIni))
	require.NoError(t, resIni.Error())
	spInitiatedResponse := s.completeSAMLLogin(client, resIni.URL, "sso_user2", "user123#")
	res = s.doWithClient(client, "POST", "/api/v1/fleet/sso/callback", nil, http.StatusOK, nil, "SAMLResponse", spInitiatedResponse)
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	require.Contains(t, string(body), "Redirecting to Fleet at  ...")
	require.Contains(t, postCallback(spInitiatedResponse), "/login?status=error")

	// A captured SP-initiated response that was never used to log in (e.g. the
	// user abandoned the flow) is rejected too when the setting is off.
	acResp = appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{"sso_settings": {"enable_sso_idp_login": false}}`), http.StatusOK, &acResp)
	client = s.newSSOTestClient()
	res = s.doWithClient(client, "POST", "/api/v1/fleet/sso", []byte(`{}`), http.StatusOK, nil)
	require.NoError(t, json.NewDecoder(res.Body).Decode(&resIni))
	require.NoError(t, resIni.Error())
	unusedResponse := s.completeSAMLLogin(client, resIni.URL, "sso_user2", "user123#")
	require.Contains(t, postCallback(unusedResponse), "/login?status=session_expired")
}

func (s *integrationSSOTestSuite) TestSSOLoginCapturedSPInitiatedResponseNeedsSession() {
	t := s.T()

	acResp := appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(fmt.Sprintf(`{
        "server_settings": {
          "server_url": "https://localhost:8080"
        },
		"sso_settings": {
			"enable_sso": true,
			"enable_sso_idp_login": true,
			"entity_id": "sso.test.com",
			"idp_name": "SimpleSAML",
			"metadata_url": "%s"
		}
	}`, testSAMLIDPMetadataURL)), http.StatusOK, &acResp)
	require.NotNil(t, acResp)

	u := &fleet.User{
		Name:       "SSO User 2",
		Email:      "sso_user2@example.com",
		GlobalRole: new(fleet.RoleObserver),
		SSOEnabled: true,
		Password:   []byte{},
	}
	_, _ = s.ds.NewUser(context.Background(), u)

	client := s.newSSOTestClient()
	var resIni initiateSSOResponse
	res := s.doWithClient(client, "POST", "/api/v1/fleet/sso", []byte(`{}`), http.StatusOK, nil)
	require.NoError(t, json.NewDecoder(res.Body).Decode(&resIni))
	require.NoError(t, resIni.Error())
	samlResponse := s.completeSAMLLogin(client, resIni.URL, "sso_user2", "user123#")

	// Posted without the session cookie before the user's browser posts it.
	res = s.DoRawNoAuth("POST", "/api/v1/fleet/sso/callback?SAMLResponse="+url.QueryEscape(samlResponse), nil, http.StatusOK)
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	require.Contains(t, string(body), "/login?status=error")
	require.NotContains(t, string(body), "Redirecting to Fleet at / ...")

	// The rejected post did not use up the response.
	res = s.doWithClient(client, "POST", "/api/v1/fleet/sso/callback", nil, http.StatusOK, nil, "SAMLResponse", samlResponse)
	defer res.Body.Close()
	body, err = io.ReadAll(res.Body)
	require.NoError(t, err)
	require.Contains(t, string(body), "Redirecting to Fleet at  ...")
}

func (s *integrationSSOTestSuite) TestSSOServerURL() {
	t := s.T()

	// Use the test metadata instead of trying to fetch from the SAML IDP
	testMetadata := fmt.Sprintf(`
<md:EntityDescriptor xmlns:md="urn:oasis:names:tc:SAML:2.0:metadata" xmlns:ds="http://www.w3.org/2000/09/xmldsig#" entityID="%s">
  <md:IDPSSODescriptor protocolSupportEnumeration="urn:oasis:names:tc:SAML:2.0:protocol">
    <md:KeyDescriptor use="signing">
      <ds:KeyInfo xmlns:ds="http://www.w3.org/2000/09/xmldsig#">
        <ds:X509Data>
          <ds:X509Certificate>MIIDXTCCAkWgAwIBAgIJALmVVuDWu4NYMA0GCSqGSIb3DQEBCwUAMEUxCzAJBgNVBAYTAkFVMRMwEQYDVQQIDApTb21lLVN0YXRlMSEwHwYDVQQKDBhJbnRlcm5ldCBXaWRnaXRzIFB0eSBMdGQwHhcNMTYxMjMxMTQzNDQ3WhcNNDgwNjI1MTQzNDQ3WjBFMQswCQYDVQQGEwJBVTETMBEGA1UECAwKU29tZS1TdGF0ZTEhMB8GA1UECgwYSW50ZXJuZXQgV2lkZ2l0cyBQdHkgTHRkMIIBIjANBgkqhkiG9w0BAQEFAAOCAQ8AMIIBCgKCAQEAzUCFozgNb1h1M0jzNRSCjhOBnR+uVbVpaWfXYIR+AhWDdEe5ryY+CgavOg8bfLybyzFdehlYdDRgkedEB/GjG8aJw06l0qF4jDOAw0kEygWCu2mcH7XOxRt+YAH3TVHa/Hu1W3WjzkobqqqLQ8gkKWWM27fOgAZ6GieaJBN6VBSMMcPey3HWLBmc+TYJmv1dbaO2jHhKh8pfKw0W12VM8P1PIO8gv4Phu/uuJYieBWKixBEyy0lHjyixYFCR12xdh4CA47q958ZRGnnDUGFVE1QhgRacJCOZ9bd5t9mr8KLaVBYTCJo5ERE8jymab5dPqe5qKfJsCZiqWglbjUo9twIDAQABo1AwTjAdBgNVHQ4EFgQUxpuwcs/CYQOyui+r1G+3KxBNhxkwHwYDVR0jBBgwFoAUxpuwcs/CYQOyui+r1G+3KxBNhxkwDAYDVR0TBAUwAwEB/zANBgkqhkiG9w0BAQsFAAOCAQEAAiWUKs/2x/viNCKi3Y6blEuCtAGhzOOZ9EjrvJ8+COH3Rag3tVBWrcBZ3/uhhPq5gy9lqw4OkvEws99/5jFsX1FJ6MKBgqfuy7yh5s1YfM0ANHYczMmYpZeAcQf2CGAaVfwTTfSlzNLsF2lW/ly7yapFzlYSJLGoVE+OHEu8g5SlNACUEfkXw+5Eghh+KzlIN7R6Q7r2ixWNFBC/jWf7NKUfJyX8qIG5md1YUeT6GBW9Bm2/1/RiO24JTaYlfLdKK9TYb8sG5B+OLab2DImG99CJ25RkAcSobWNF5zD0O6lgOo3cEdB/ksCq3hmtlC/DlLZ/D8CJ+7VuZnS1rR2naQ==</ds:X509Certificate>
        </ds:X509Data>
      </ds:KeyInfo>
    </md:KeyDescriptor>
    <md:SingleLogoutService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-Redirect" Location="%s"/>
    <md:NameIDFormat>urn:oasis:names:tc:SAML:2.0:nameid-format:transient</md:NameIDFormat>
    <md:SingleSignOnService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-Redirect" Location="%s"/>
  </md:IDPSSODescriptor>
</md:EntityDescriptor>`, testSAMLIDPMetadataURL, testSAMLIDPSLOURL, testSAMLIDPSSOURL)

	// Configure SSO with a specific SSO server URL and inline metadata
	acResp := appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(fmt.Sprintf(`{
		"sso_settings": {
			"enable_sso": true,
			"entity_id": "https://localhost:8080",
			"idp_name": "SimpleSAML",
			"metadata": %q,
			"enable_jit_provisioning": false,
			"sso_server_url": "https://admin.localhost:8080"
		}
	}`, testMetadata)), http.StatusOK, &acResp)
	require.NotNil(t, acResp)

	// Verify the SSO server URL is set
	require.NotNil(t, acResp.SSOSettings)
	require.Equal(t, "https://admin.localhost:8080", acResp.SSOSettings.SSOServerURL)

	// Initiate SSO
	var resIni initiateSSOResponse
	s.DoJSON("POST", "/api/v1/fleet/sso", map[string]string{}, http.StatusOK, &resIni)
	require.NotEmpty(t, resIni.URL)

	// Parse the auth request to verify it uses the SSO URL
	parsed, err := url.Parse(resIni.URL)
	require.NoError(t, err)
	q := parsed.Query()
	encoded := q.Get("SAMLRequest")
	assert.NotEmpty(t, encoded)
	authReq := inflate(t, encoded)

	// Check that the ACS URL in the auth request uses the SSO server URL
	require.NotNil(t, authReq.AssertionConsumerServiceURL)
	assert.Equal(t, "https://admin.localhost:8080/api/v1/fleet/sso/callback", authReq.AssertionConsumerServiceURL)
}
