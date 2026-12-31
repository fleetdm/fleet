package service

// Conditional access tests for the enterprise (premium) suite.
//
// Belongs here: Microsoft Entra and Okta conditional access setup, policies, compliance result
// processing, platform validation, bypass, related activities, and the conditional access flags
// in device endpoint responses.
//
// Does not belong here: other Fleet Desktop device endpoints (integration_enterprise_desktop_test.go)
// and policy CRUD (integration_enterprise_policies_test.go).

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/optjson"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/service/conditional_access_google"
	"github.com/fleetdm/fleet/v4/server/service/conditional_access_microsoft_proxy"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/golang-jwt/jwt/v4"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testOktaValidCert is a valid PEM-encoded x509 certificate used by tests that
// configure Okta conditional access in AppConfig.
const testOktaValidCert = `-----BEGIN CERTIFICATE-----
MIIDqDCCApCgAwIBAgIGAZXsT7aXMA0GCSqGSIb3DQEBCwUAMIGUMQswCQYDVQQGEwJVUzETMBEG
A1UECAwKQ2FsaWZvcm5pYTEWMBQGA1UEBwwNU2FuIEZyYW5jaXNjbzENMAsGA1UECgwET2t0YTEU
MBIGA1UECwwLU1NPUHJvdmlkZXIxFTATBgNVBAMMDGRldi01Nzk4ODEyOTEcMBoGCSqGSIb3DQEJ
ARYNaW5mb0Bva3RhLmNvbTAeFw0yNTAzMzExMzA1NDFaFw0zNTAzMzExMzA2NDFaMIGUMQswCQYD
VQQGEwJVUzETMBEGA1UECAwKQ2FsaWZvcm5pYTEWMBQGA1UEBwwNU2FuIEZyYW5jaXNjbzENMAsG
A1UECgwET2t0YTEUMBIGA1UECwwLU1NPUHJvdmlkZXIxFTATBgNVBAMMDGRldi01Nzk4ODEyOTEc
MBoGCSqGSIb3DQEJARYNaW5mb0Bva3RhLmNvbTCCASIwDQYJKoZIhvcNAQEBBQADggEPADCCAQoC
ggEBAIS/AMr00GVLTHWnufTZg9sWjJhEkEawLoSRtMPZhJRPi/8rKsKk0fiYK6YKHpiY+iL4kle0
NHVMAQhk6vC4wmiaKMy8iEZxJB2gWLO/Xk6b+Vaa1Fu4xg+wWb61ue46HGRhvhHG3eHtz8NOLao4
2DRCjbghCv+qRDcfgei/IrrTUmSJDUMXNMtaQbg+dOMeQRbgfkz2x6LI/TeBKghIGHIYRKzebcH6
kr1XtgVapG+X6NccjL4FmIvfITpOK6+B3wdszEH5HUicMdZEt/8yLO00kJZhxRVCvK0LbzYEHFx5
ftIyBCB6iwIZ9eECf4p87UxOfe0AD0NAdm/BR+dr1psCAwEAATANBgkqhkiG9w0BAQsFAAOCAQEA
Wzh9U6/I5G/Uy/BoMTv3lBsbS6h7OGUE2kOTX5YF3+t4EKlGNHNHx1CcOa7kKb1Cpagnu3UfThly
nMVWcUemsnhjN+6DeTGpqX/GGpQ22YKIZbqFm90jS+CtLQQsi0ciU7w4d981T2I7oRs9yDk+A2ZF
9yf8wGi6ocy4EC00dCJ7DoSui6HdYiQWk60K4w7LPqtvx2bPPK9j+pmAbuLmHPAQ4qyccDZVDOaP
umSer90UyfV6FkY8/nfrqDk6tE8RyabI3o48Q4m12RoYcA3sZ3Ba3A4CzP7Q0uUFD6nMTqgq4ZeV
FqU+KJOed6qlzj7qy+u5l6CQeajLGdjUxFlFyw==
-----END CERTIFICATE-----`

// clearOktaConditionalAccess clears all Okta conditional access configuration fields.
// This is useful for test cleanup to ensure tests don't interfere with each other.
func (s *integrationEnterpriseTestSuite) clearOktaConditionalAccess() {
	body := map[string]any{
		"conditional_access": map[string]any{
			"okta_idp_id":                         nil,
			"okta_assertion_consumer_service_url": nil,
			"okta_audience_uri":                   nil,
			"okta_certificate":                    nil,
			"bypass_disabled":                     false,
		},
	}
	b, err := json.Marshal(body)
	s.Require().NoError(err)
	s.DoRaw("PATCH", "/api/latest/fleet/config", b, http.StatusOK)
}

// TestDeviceHostConditionalAccessFeatures tests the EnableConditionalAccess and
// EnableConditionalAccessBypass flags in the device endpoint response for hosts WITH teams.
// EnableConditionalAccess requires: host has team + global Okta configured + team conditional access enabled.
// EnableConditionalAccessBypass is controlled solely by AppConfig.ConditionalAccess.BypassEnabled().
func (s *integrationEnterpriseTestSuite) TestDeviceHostConditionalAccessFeatures() {
	t := s.T()
	ctx := t.Context()

	s.clearOktaConditionalAccess()
	// Clean up Okta conditional access config at the end
	t.Cleanup(func() {
		s.clearOktaConditionalAccess()
	})

	// Create a test team
	team, err := s.ds.NewTeam(ctx, &fleet.Team{
		Name:        "team-conditional-access-test",
		Description: "Test team for conditional access",
	})
	require.NoError(t, err)

	// Create a host with device token and assign to team
	token := "conditional_access_features_test_token"
	host := createHostAndDeviceToken(t, s.ds, token)
	err = s.ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host.ID}))
	require.NoError(t, err)

	// Helper to call the device endpoint and return the response
	getDeviceHost := func() getDeviceHostResponse {
		var resp getDeviceHostResponse
		res := s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token, nil, http.StatusOK)
		err := json.NewDecoder(res.Body).Decode(&resp)
		require.NoError(t, err)
		res.Body.Close()
		return resp
	}

	// Test case 1: No global Okta configured, team conditional access not enabled
	// Expected: EnableConditionalAccess=false, EnableConditionalAccessBypass=false (no ConditionalAccess in AppConfig)
	t.Run("no_okta_no_team_config", func(t *testing.T) {
		resp := getDeviceHost()
		require.NoError(t, resp.Err)
		assert.False(t, resp.GlobalConfig.Features.EnableConditionalAccess, "should be false when Okta not configured")
		assert.True(t, resp.GlobalConfig.Features.EnableConditionalAccessBypass, "should be true when no ConditionalAccess config")
	})

	// Configure Okta at global level (without bypass settings first)
	validCert := `-----BEGIN CERTIFICATE-----
MIICpDCCAYwCCQDU+pQ4P2GH3jANBgkqhkiG9w0BAQsFADAUMRIwEAYDVQQDDAls
b2NhbGhvc3QwHhcNMjMxMjA2MTYyOTQ0WhcNMjQxMjA1MTYyOTQ0WjAUMRIwEAYD
VQQDDAlsb2NhbGhvc3QwggEiMA0GCSqGSIb3DQEBAQUAA4IBDwAwggEKAoIBAQC8
fKEMF69sJR8Ky7Vrt3EfJvL3NlVPgj/OAkFhpKgL9QPrjAAY9qdmkLuU5eBPpSvB
jAqGUEBLHKGUKx8kIJxoBguq5WIWwIBq1b3cmPbUXtDi7GzqoUqPSfPWMzLCrmpl
N5RYPu/pRWg9M4vI2XdhVFaDOE6X1sXhNqYfr7TNbOfxDQ0VPjpNqHY+kiEAqmcr
tJzuJFYN1y8eyevZj4VGTS/dZ3HYHWBpZ6xpVoZ6LWDqdmLPLQkp2ceGLCvoFaG8
TaMMfz3dfHnMvI9o7IrT8kCbLqVoxhLk1FwT+iLLL9v0rhOUbg/mvNT6BQM0P7rA
wDOx1kIauDmJQVWe9nYPAgMBAAEwDQYJKoZIhvcNAQELBQADggEBAChAhSvUqH+u
wksgUXqBpQt7OPQhYmpCtq16eIYb6+LzX1FnTuMdaiT4q9FBnJVNcS2ofxhkv/67
d7r5SjMqFvCnSZujddP0TGo5Z7wfPhXKG5+X2GQMIX7agh7lfx5y5F5I/TsTQ+DS
AbKIDRWaHD5hPjUobJKtBdZxicXZj7e/K1mPxyQu9K3j/wPqIGkKwmEQQNWw/mFH
A9XUANZP+7e9EbV6AMtJPA/vmg3mSFqX+N2xLBFvpfhxdPMXLDOO3EHKQ8IMWPOC
A3smrFnIVFrVeLPn47FnPVP8HzT8dcMBwGKOGANW1VAMEwlZXHdVlRaGVqd9FbxS
KSCy+VfKBn4=
-----END CERTIFICATE-----`

	s.DoRaw("PATCH", "/api/latest/fleet/config", fmt.Appendf(nil, `{
		"conditional_access": {
			"okta_idp_id": "https://www.okta.com/saml2/service-provider/test",
			"okta_assertion_consumer_service_url": "https://dev-test.okta.com/sso/saml2/test",
			"okta_audience_uri": "https://www.okta.com/saml2/service-provider/test",
			"okta_certificate": %q
		}
	}`, validCert), http.StatusOK)

	// Test case 2: Global Okta configured, team conditional access NOT enabled
	// Expected: EnableConditionalAccess=false (team not enabled), EnableConditionalAccessBypass=true (default)
	t.Run("okta_configured_team_not_enabled", func(t *testing.T) {
		resp := getDeviceHost()
		require.NoError(t, resp.Err)
		assert.False(t, resp.GlobalConfig.Features.EnableConditionalAccess, "should be false when team conditional access not enabled")
		assert.True(t, resp.GlobalConfig.Features.EnableConditionalAccessBypass, "should be true when bypass not explicitly disabled")
	})

	// Enable conditional access on the team
	var tmResp teamResponse
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d", team.ID), map[string]any{
		"integrations": map[string]any{
			"conditional_access_enabled": true,
		},
	}, http.StatusOK, &tmResp)

	// Test case 3: Global Okta configured, team conditional access enabled
	// Expected: EnableConditionalAccess=true, EnableConditionalAccessBypass=true (default)
	t.Run("okta_configured_team_enabled", func(t *testing.T) {
		resp := getDeviceHost()
		require.NoError(t, resp.Err)
		assert.True(t, resp.GlobalConfig.Features.EnableConditionalAccess, "should be true when Okta configured and team enabled")
		assert.True(t, resp.GlobalConfig.Features.EnableConditionalAccessBypass, "should be true when bypass not explicitly disabled")
	})

	// Disable bypass explicitly
	s.DoRaw("PATCH", "/api/latest/fleet/config", []byte(`{
		"conditional_access": {
			"bypass_disabled": true
		}
	}`), http.StatusOK)

	// Test case 4: Bypass explicitly disabled
	// Expected: EnableConditionalAccess=true, EnableConditionalAccessBypass=false
	t.Run("bypass_explicitly_disabled", func(t *testing.T) {
		resp := getDeviceHost()
		require.NoError(t, resp.Err)
		assert.True(t, resp.GlobalConfig.Features.EnableConditionalAccess, "should still be true")
		assert.False(t, resp.GlobalConfig.Features.EnableConditionalAccessBypass, "should be false when bypass explicitly disabled")
	})

	// Re-enable bypass explicitly
	s.DoRaw("PATCH", "/api/latest/fleet/config", []byte(`{
		"conditional_access": {
			"bypass_disabled": false
		}
	}`), http.StatusOK)

	// Test case 5: Bypass explicitly enabled
	// Expected: EnableConditionalAccess=true, EnableConditionalAccessBypass=true
	t.Run("bypass_explicitly_enabled", func(t *testing.T) {
		resp := getDeviceHost()
		require.NoError(t, resp.Err)
		assert.True(t, resp.GlobalConfig.Features.EnableConditionalAccess, "should still be true")
		assert.True(t, resp.GlobalConfig.Features.EnableConditionalAccessBypass, "should be true when bypass explicitly enabled")
	})

	// Disable conditional access on the team
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d", team.ID), map[string]any{
		"integrations": map[string]any{
			"conditional_access_enabled": false,
		},
	}, http.StatusOK, &tmResp)

	// Test case 6: Global Okta configured, team conditional access disabled
	// Expected: EnableConditionalAccess=false, EnableConditionalAccessBypass=true
	t.Run("okta_configured_team_disabled", func(t *testing.T) {
		resp := getDeviceHost()
		require.NoError(t, resp.Err)
		assert.False(t, resp.GlobalConfig.Features.EnableConditionalAccess, "should be false when team disabled")
		assert.True(t, resp.GlobalConfig.Features.EnableConditionalAccessBypass, "should still be true since global bypass is enabled")
	})
}

// reportEntraDeviceToken reports an Entra device token for h the way fleetd does: it reads the
// request from the orbit config and posts a token for it signed by signer. It returns the
// request, nil if the orbit config didn't include one.
func (s *integrationEnterpriseTestSuite) reportEntraDeviceToken(
	signer *testEntraSigner, h *fleet.Host, deviceID, userPrincipalName string, expectedStatus int,
) *fleet.OrbitEntraDeviceTokenRequest {
	t := s.T()
	var cfg fleet.OrbitConfig
	s.DoJSON("POST", "/api/fleet/orbit/config", json.RawMessage(fmt.Sprintf(`{"orbit_node_key": %q}`, *h.OrbitNodeKey)), http.StatusOK, &cfg)
	nonce := entraDeviceNonce(testConditionalAccessProxySecret, h.UUID)
	if req := cfg.EntraDeviceTokenRequest; req != nil {
		require.Equal(t, fleet.OrbitEntraDeviceTokenRequest{TenantID: testEntraTenantID, ClientID: testEntraClientID, Nonce: nonce}, *req)
	}
	token := signer.sign(t, testEntraDeviceTokenClaims(testEntraTenantID, testEntraClientID, deviceID, userPrincipalName, nonce, time.Now()))
	var resp fleet.OrbitPostEntraDeviceTokenResponse
	s.DoJSON("POST", "/api/fleet/orbit/entra_device_token", fleet.OrbitPostEntraDeviceTokenRequest{
		OrbitNodeKey: *h.OrbitNodeKey,
		IDToken:      token,
	}, expectedStatus, &resp)
	return cfg.EntraDeviceTokenRequest
}

func genDistributedReqWithEntraIDDetailsForWindows(host *fleet.Host, deviceID string) submitDistributedQueryResultsRequestShim {
	results := make(map[string]json.RawMessage)
	results["fleet_detail_query_conditional_access_microsoft_device_id_windows"] = json.RawMessage(fmt.Sprintf(`[{"device_id": "%s"}]`, deviceID))
	return submitDistributedQueryResultsRequestShim{
		NodeKey:  *host.NodeKey,
		Results:  results,
		Statuses: make(map[string]any),
		Messages: make(map[string]string),
		Stats:    map[string]*fleet.Stats{},
	}
}

const (
	testEntraClientID                = "d6f479f6-9b7c-459d-baa4-9146b15e93bb"
	testConditionalAccessProxySecret = "secret"
	testEntraDeviceID                = "c57f684e-4a62-4eb7-9429-a055431e44f4"
	testEntraDeviceID2               = "1af954af-17e2-4e74-8499-5d44b75a2a3d"
	testEntraDeviceID3               = "fd11d67c-3f4e-4b0a-9a51-8f0f2b6c7d10"
	testEntraTenantID                = "6f1c2a3b-4d5e-4f60-8a7b-9c0d1e2f3a4b"
	otherTestEntraTenantID           = "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
)

func (s *integrationEnterpriseTestSuite) TestEntraConditionalAccessSettings() {
	t := s.T()
	ctx := t.Context()
	const configURL = "/api/latest/fleet/config"
	const activity = "edited_conditional_access_integration_microsoft"
	const settings = `{"enable_ios_ipados":true,"require_additional_checks":true}`
	payload := []byte(`{"integrations":{"entra_conditional_access":` + settings + `}}`)
	getSettings := func() fleet.EntraConditionalAccessSettings {
		var res appConfigResponse
		s.DoJSON("GET", configURL, nil, http.StatusOK, &res)
		return res.Integrations.EntraConditionalAccess
	}

	var policiesCreated int
	mockedConditionalAccessMicrosoftProxyInstance.createCompliancePolicyFunc = func(context.Context, string, string, string) error {
		policiesCreated++
		return nil
	}
	t.Cleanup(func() { mockedConditionalAccessMicrosoftProxyInstance.createCompliancePolicyFunc = nil })

	require.NoError(t, s.ds.ConditionalAccessMicrosoftDelete(ctx))
	require.Zero(t, getSettings())
	s.DoRaw("PATCH", configURL, payload, http.StatusUnprocessableEntity)
	require.NoError(t, s.ds.ConditionalAccessMicrosoftCreateIntegration(ctx, testEntraTenantID, "test-secret"))
	t.Cleanup(func() { require.NoError(t, s.ds.ConditionalAccessMicrosoftDelete(context.Background())) })
	s.DoRaw("PATCH", configURL, payload, http.StatusUnprocessableEntity)
	require.NoError(t, s.ds.ConditionalAccessMicrosoftMarkSetupDone(ctx))
	s.DoRaw("PATCH", configURL, payload, http.StatusOK)
	expected := fleet.EntraConditionalAccessSettings{EnableIOSIPadOS: true, RequireAdditionalChecks: true}
	require.Equal(t, expected, getSettings())
	id := s.lastActivityOfTypeMatches(activity, settings, 0)

	for _, unchanged := range []string{string(payload), `{"integrations":{}}`, `{"integrations":{"entra_conditional_access":null}}`} {
		s.DoRaw("PATCH", configURL, []byte(unchanged), http.StatusOK)
		require.Equal(t, expected, getSettings())
		s.lastActivityOfTypeMatches(activity, settings, id)
	}

	s.DoRaw("PATCH", configURL, []byte(`{"integrations":{"entra_conditional_access":{"require_additional_checks":false}}}`), http.StatusOK)
	require.Equal(t, fleet.EntraConditionalAccessSettings{EnableIOSIPadOS: true}, getSettings())
	s.lastActivityOfTypeMatches(activity, `{"enable_ios_ipados":true,"require_additional_checks":false}`, 0)
	s.DoRaw("PATCH", configURL, []byte(`{"integrations":{"entra_conditional_access":{"enable_ios_ipados":false}}}`), http.StatusOK)
	require.Zero(t, getSettings())
	s.lastActivityOfTypeMatches(activity, `{"enable_ios_ipados":false,"require_additional_checks":false}`, 0)
	require.Equal(t, 1, policiesCreated, "only turning iOS/iPadOS on creates the compliance policy")

	s.DoRaw("PATCH", configURL, payload, http.StatusOK)
	require.NoError(t, s.ds.ConditionalAccessMicrosoftDelete(ctx))
	s.DoRaw("PATCH", configURL, []byte(`{"integrations":{"entra_conditional_access":{"enable_ios_ipados":false}}}`), http.StatusOK)
	require.Equal(t, fleet.EntraConditionalAccessSettings{RequireAdditionalChecks: true}, getSettings())
	s.DoRaw("PATCH", configURL, []byte(`{"integrations":{"entra_conditional_access":{"enable_ios_ipados":true}}}`), http.StatusUnprocessableEntity)
	s.DoRaw("PATCH", configURL, []byte(`{"integrations":{"entra_conditional_access":{"require_additional_checks":false}}}`), http.StatusOK)
	require.Zero(t, getSettings())
	s.DoRaw("PATCH", configURL, payload, http.StatusUnprocessableEntity)
}

func (s *integrationEnterpriseTestSuite) TestEntraConditionalAccessIOSCompliancePolicy() {
	t := s.T()
	ctx := t.Context()
	const configURL = "/api/latest/fleet/config"
	setEnabled := func(enabled bool, query string, expectedStatus int) {
		body := fmt.Sprintf(`{"integrations":{"entra_conditional_access":{"enable_ios_ipados":%t}}}`, enabled)
		s.DoRaw("PATCH", configURL+query, []byte(body), expectedStatus)
	}
	getEnabled := func() bool {
		var res appConfigResponse
		s.DoJSON("GET", configURL, nil, http.StatusOK, &res)
		return res.Integrations.EntraConditionalAccess.EnableIOSIPadOS
	}

	require.NoError(t, s.ds.ConditionalAccessMicrosoftCreateIntegration(ctx, testEntraTenantID, "test-secret"))
	require.NoError(t, s.ds.ConditionalAccessMicrosoftMarkSetupDone(ctx))
	var calls []string
	var proxyErr error
	var hasDeadline bool
	mockedConditionalAccessMicrosoftProxyInstance.createCompliancePolicyFunc = func(ctx context.Context, tenantID, secret, platform string) error {
		calls = append(calls, tenantID+"/"+secret+"/"+platform)
		_, hasDeadline = ctx.Deadline()
		return proxyErr
	}
	t.Cleanup(func() {
		mockedConditionalAccessMicrosoftProxyInstance.createCompliancePolicyFunc = nil
		s.DoRaw("PATCH", configURL, []byte(`{"integrations":{"entra_conditional_access":{"enable_ios_ipados":false,"require_additional_checks":false}}}`), http.StatusOK)
		require.NoError(t, s.ds.ConditionalAccessMicrosoftDelete(context.Background()))
	})

	// A dry run doesn't touch Microsoft.
	setEnabled(true, "?dry_run=true", http.StatusOK)
	require.Empty(t, calls)
	require.False(t, getEnabled())

	setEnabled(true, "", http.StatusOK)
	require.Equal(t, []string{testEntraTenantID + "/test-secret/iOS"}, calls)
	require.True(t, hasDeadline, "the proxy client has no timeout of its own")
	require.True(t, getEnabled())

	// A failure leaves the setting off.
	setEnabled(false, "", http.StatusOK)
	proxyErr = &conditional_access_microsoft_proxy.StatusError{Code: http.StatusNotFound}
	res := s.DoRaw("PATCH", configURL, []byte(`{"integrations":{"entra_conditional_access":{"enable_ios_ipados":true}}}`), http.StatusUnprocessableEntity)
	require.Contains(t, extractServerErrorText(res.Body), `No "Fleet conditional access" group was found`)
	require.False(t, getEnabled())
	// A 401 from fleetdm.com must not read as an expired Fleet session.
	proxyErr = &conditional_access_microsoft_proxy.StatusError{Code: http.StatusUnauthorized}
	res = s.DoRaw("PATCH", configURL, []byte(`{"integrations":{"entra_conditional_access":{"enable_ios_ipados":true}}}`), http.StatusBadGateway)
	require.Contains(t, extractServerErrorText(res.Body), "Couldn't create the iOS compliance policy in Microsoft Intune")
	require.False(t, getEnabled())
	require.Len(t, calls, 3)
}

func (s *integrationEnterpriseTestSuite) TestEntraConditionalAccessAppleMobileSync() {
	t := s.T()
	ctx := t.Context()
	old := conditionalAccessSetWaitTime
	conditionalAccessSetWaitTime = time.Millisecond
	t.Cleanup(func() { conditionalAccessSetWaitTime = old })

	require.NoError(t, s.ds.ConditionalAccessMicrosoftDelete(ctx))
	require.NoError(t, s.ds.ConditionalAccessMicrosoftCreateIntegration(ctx, testEntraTenantID, "test-secret"))
	require.NoError(t, s.ds.ConditionalAccessMicrosoftMarkSetupDone(ctx))
	setReporting := func(enabled bool) {
		s.DoRaw("PATCH", "/api/latest/fleet/config",
			fmt.Appendf(nil, `{"integrations":{"entra_conditional_access":{"enable_ios_ipados":%t}}}`, enabled), http.StatusOK)
	}
	setReporting(true)
	t.Cleanup(func() {
		setReporting(false)
		require.NoError(t, s.ds.ConditionalAccessMicrosoftDelete(context.Background()))
	})

	exec := func(stmt string, args ...any) {
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, stmt, args...)
			return err
		})
	}
	newRegisteredHost := func(name string) *fleet.Host {
		h := test.NewHost(t, s.ds, name, "", uuid.NewString(), uuid.NewString(), time.Now(), test.WithPlatform("ios"))
		require.NoError(t, s.ds.SetOrUpdateMDMData(ctx, h.ID, false, true, s.server.URL, true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone))
		exec(`INSERT INTO nano_devices (id, authenticate, platform) VALUES (?, 'test', 'ios')`, h.UUID)
		exec(`INSERT INTO nano_enrollments (id, device_id, type, topic, push_magic, token_hex, token_update_tally)
			VALUES (?, ?, 'Device', 'topic', 'magic', 'token', 1)`, h.UUID, h.UUID)
		_, err := s.ds.CreateHostConditionalAccessStatus(ctx, h.ID, "entra-"+name, name+"@example.com", true)
		require.NoError(t, err)
		return h
	}
	setEnrolled := func(h *fleet.Host, enrolled bool) {
		exec(`UPDATE nano_enrollments SET enabled = ? WHERE id = ?`, enrolled, h.UUID)
	}
	registered := func(h *fleet.Host) bool {
		var n int
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &n, `SELECT COUNT(*) FROM microsoft_compliance_partner_host_statuses WHERE host_id = ?`, h.ID)
		})
		return n > 0
	}

	type report struct {
		deviceID, upn, deviceName string
		managed, compliant        bool
	}
	var (
		reports   []report
		uploadErr error
		receipt   = "receipt"
	)
	proxy := &mockedConditionalAccessMicrosoftProxy{
		setComplianceStatusFunc: func(
			_ context.Context, _, _, deviceID, upn string, managed bool, deviceName, _, _, _ string, compliant bool, _ time.Time,
		) (*conditional_access_microsoft_proxy.SetComplianceStatusResponse, error) {
			reports = append(reports, report{deviceID, upn, deviceName, managed, compliant})
			return &conditional_access_microsoft_proxy.SetComplianceStatusResponse{MessageID: "receipt"}, uploadErr
		},
		getMessageStatusFunc: func(context.Context, string, string, string) (*conditional_access_microsoft_proxy.GetMessageStatusResponse, error) {
			return &conditional_access_microsoft_proxy.GetMessageStatusResponse{
				MessageID: receipt, Status: conditional_access_microsoft_proxy.MessageStatusCompleted,
			}, nil
		},
	}
	svc := &Service{ds: s.ds, logger: slog.New(slog.DiscardHandler), conditionalAccessMicrosoftProxy: proxy}
	syncCtx := license.NewContext(ctx, &fleet.LicenseInfo{Tier: fleet.TierPremium})
	runSync := func() ([]report, error) {
		reports = nil
		err := svc.SyncAppleMobileConditionalAccess(syncCtx)
		return reports, err
	}
	requireReports := func(want ...report) {
		got, err := runSync()
		require.NoError(t, err)
		require.Equal(t, want, got)
	}

	phone := newRegisteredHost("phone")
	compliant := report{"entra-phone", "phone@example.com", phone.DisplayName(), true, true}
	notCompliant := report{"entra-phone", "phone@example.com", phone.DisplayName(), false, false}
	setEnrolled(phone, false)
	requireReports(notCompliant)
	requireReports()

	// Microsoft applies a report but Fleet never gets the confirmation. The phone then goes back to
	// its last confirmed status, which Entra no longer has.
	setEnrolled(phone, true)
	receipt = "lost"
	got, err := runSync()
	require.Error(t, err)
	require.Equal(t, []report{compliant}, got)
	setEnrolled(phone, false)
	receipt = "receipt"
	requireReports(notCompliant)
	requireReports()

	// A phone deleted while compliant stays registered until Entra has been told.
	setEnrolled(phone, true)
	requireReports(compliant)
	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d", phone.ID), nil, http.StatusOK)
	uploadErr = &conditional_access_microsoft_proxy.StatusError{Code: http.StatusInternalServerError}
	got, err = runSync()
	require.Error(t, err)
	require.Equal(t, []report{notCompliant}, got)
	require.True(t, registered(phone))
	uploadErr = nil
	requireReports(notCompliant)
	require.False(t, registered(phone))
	requireReports()

	// If its user is no longer in Entra, there's no access to withdraw.
	departed := newRegisteredHost("departed")
	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d", departed.ID), nil, http.StatusOK)
	uploadErr = fmt.Errorf("set compliance status response failed: %w", &conditional_access_microsoft_proxy.StatusError{Code: http.StatusNotFound})
	requireReports(report{"entra-departed", "departed@example.com", departed.DisplayName(), false, false})
	require.False(t, registered(departed))
}

func (s *integrationEnterpriseTestSuite) TestConditionalAccessBasicSetup() {
	t := s.T()
	t.Cleanup(func() {
		s.clearOktaConditionalAccess()
	})

	var acResp appConfigResponse

	// Test global maintainer fails to create the integration.
	u := &fleet.User{
		Name:       "test maintainer",
		Email:      "maintainer@example.com",
		GlobalRole: new(fleet.RoleMaintainer),
	}
	password := test.GoodPassword
	require.NoError(t, u.SetPassword(password, 10, 10))
	_, err := s.ds.NewUser(context.Background(), u)
	require.NoError(t, err)
	s.token = s.getTestToken("maintainer@example.com", password)
	var r conditionalAccessMicrosoftCreateResponse
	s.DoJSON("POST", "/api/latest/fleet/conditional-access/microsoft", conditionalAccessMicrosoftCreateRequest{}, http.StatusForbidden, &r)
	var c conditionalAccessMicrosoftConfirmResponse
	s.DoJSON("POST", "/api/latest/fleet/conditional-access/microsoft/confirm", conditionalAccessMicrosoftConfirmRequest{}, http.StatusForbidden, &c)
	var d conditionalAccessMicrosoftDeleteResponse
	s.DoJSON("DELETE", "/api/latest/fleet/conditional-access/microsoft", conditionalAccessMicrosoftDeleteRequest{}, http.StatusForbidden, &d)

	// Restore token for global admin.
	s.token = s.getTestAdminToken()

	// Tenant IDs that are not canonical GUIDs are rejected.
	for _, invalidTenantID := range []string{
		"",
		"foobar",
		testEntraTenantID + "&fleetServerSecret=smuggled",
		"{" + testEntraTenantID + "}",
		"urn:uuid:" + testEntraTenantID,
		strings.ReplaceAll(testEntraTenantID, "-", ""),
	} {
		res := s.Do("POST", "/api/latest/fleet/conditional-access/microsoft", conditionalAccessMicrosoftCreateRequest{
			MicrosoftTenantID: invalidTenantID,
		}, http.StatusUnprocessableEntity)
		require.Contains(t, extractServerErrorText(res.Body), "must be a valid Microsoft Entra tenant ID (GUID)", invalidTenantID)
	}

	// Setup integration.
	mockedConditionalAccessMicrosoftProxyInstance.getResponse = &conditional_access_microsoft_proxy.GetResponse{
		TenantID:        testEntraTenantID,
		SetupDone:       false,
		AdminConsentURL: "https://example.com",
	}
	mockedConditionalAccessMicrosoftProxyInstance.createResponse = &conditional_access_microsoft_proxy.CreateResponse{
		TenantID: testEntraTenantID,
		Secret:   "secret",
	}
	r = conditionalAccessMicrosoftCreateResponse{}
	s.DoJSON("POST", "/api/latest/fleet/conditional-access/microsoft", conditionalAccessMicrosoftCreateRequest{
		MicrosoftTenantID: testEntraTenantID,
	}, http.StatusOK, &r)
	require.Equal(t, "https://example.com", r.MicrosoftAuthenticationURL)

	// UI uses the /config endpoint to know the status of the integration.
	acResp = appConfigResponse{}
	s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
	require.NotNil(t, acResp)
	require.NotNil(t, acResp.ConditionalAccess)
	require.Equal(t, testEntraTenantID, acResp.ConditionalAccess.MicrosoftEntraTenantID)
	require.False(t, acResp.ConditionalAccess.MicrosoftEntraConnectionConfigured)

	// Confirm should return that the setup is not done.
	c = conditionalAccessMicrosoftConfirmResponse{}
	s.DoJSON("POST", "/api/latest/fleet/conditional-access/microsoft/confirm", conditionalAccessMicrosoftConfirmRequest{}, http.StatusOK, &c)
	require.False(t, c.ConfigurationCompleted)

	// Confirm now should succeed.
	mockedConditionalAccessMicrosoftProxyInstance.getResponse = &conditional_access_microsoft_proxy.GetResponse{
		TenantID:  testEntraTenantID,
		SetupDone: true,
	}
	c = conditionalAccessMicrosoftConfirmResponse{}
	s.DoJSON("POST", "/api/latest/fleet/conditional-access/microsoft/confirm", conditionalAccessMicrosoftConfirmRequest{}, http.StatusOK, &c)
	require.True(t, c.ConfigurationCompleted)
	// Confirm again should succeed because integration is done.
	c = conditionalAccessMicrosoftConfirmResponse{}
	s.DoJSON("POST", "/api/latest/fleet/conditional-access/microsoft/confirm", conditionalAccessMicrosoftConfirmRequest{}, http.StatusOK, &c)
	require.True(t, c.ConfigurationCompleted)
	// Create will succeed if using the same tenant ID.
	r = conditionalAccessMicrosoftCreateResponse{}
	s.DoJSON("POST", "/api/latest/fleet/conditional-access/microsoft", conditionalAccessMicrosoftCreateRequest{
		MicrosoftTenantID: testEntraTenantID,
	}, http.StatusOK, &r)
	// Create will should fail if using the a different tenant ID (if the setup is done).
	r = conditionalAccessMicrosoftCreateResponse{}
	s.DoJSON("POST", "/api/latest/fleet/conditional-access/microsoft", conditionalAccessMicrosoftCreateRequest{
		MicrosoftTenantID: otherTestEntraTenantID,
	}, http.StatusBadRequest, &r)

	// Test app config returns that the configuration is done.
	acResp = appConfigResponse{}
	s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
	require.NotNil(t, acResp)
	require.NotNil(t, acResp.ConditionalAccess)
	require.Equal(t, testEntraTenantID, acResp.ConditionalAccess.MicrosoftEntraTenantID)
	require.True(t, acResp.ConditionalAccess.MicrosoftEntraConnectionConfigured)

	// Delete endpoint.
	mockedConditionalAccessMicrosoftProxyInstance.deleteResponse = &conditional_access_microsoft_proxy.DeleteResponse{}
	d = conditionalAccessMicrosoftDeleteResponse{}
	s.DoJSON("DELETE", "/api/latest/fleet/conditional-access/microsoft", conditionalAccessMicrosoftDeleteRequest{}, http.StatusOK, &d)
	// Deleting again should fail with bad request.
	d = conditionalAccessMicrosoftDeleteResponse{}
	s.DoJSON("DELETE", "/api/latest/fleet/conditional-access/microsoft", conditionalAccessMicrosoftDeleteRequest{}, http.StatusBadRequest, &d)

	// Test app config returns that the integration was deleted.
	acResp = appConfigResponse{}
	s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
	require.NotNil(t, acResp)
	// ConditionalAccess is always initialized, but Entra fields should be empty
	require.NotNil(t, acResp.ConditionalAccess)
	require.Empty(t, acResp.ConditionalAccess.MicrosoftEntraTenantID)
	require.False(t, acResp.ConditionalAccess.MicrosoftEntraConnectionConfigured)

	// Create again with a different tenant.
	mockedConditionalAccessMicrosoftProxyInstance.getResponse = &conditional_access_microsoft_proxy.GetResponse{
		TenantID:        otherTestEntraTenantID,
		SetupDone:       false,
		AdminConsentURL: "https://example.com",
	}
	mockedConditionalAccessMicrosoftProxyInstance.createResponse = &conditional_access_microsoft_proxy.CreateResponse{
		TenantID: otherTestEntraTenantID,
		Secret:   "secret",
	}
	r = conditionalAccessMicrosoftCreateResponse{}
	s.DoJSON("POST", "/api/latest/fleet/conditional-access/microsoft", conditionalAccessMicrosoftCreateRequest{
		MicrosoftTenantID: otherTestEntraTenantID,
	}, http.StatusOK, &r)

	// Test app config returns that the new integration was created.
	acResp = appConfigResponse{}
	s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
	require.NotNil(t, acResp)
	require.NotNil(t, acResp.ConditionalAccess)
	require.Equal(t, otherTestEntraTenantID, acResp.ConditionalAccess.MicrosoftEntraTenantID)
	require.False(t, acResp.ConditionalAccess.MicrosoftEntraConnectionConfigured)

	// Simulate a not found error on the proxy (should allow deletion to start over).
	mockedConditionalAccessMicrosoftProxyInstance.deleteErr = &notFoundError{}
	d = conditionalAccessMicrosoftDeleteResponse{}
	s.DoJSON("DELETE", "/api/latest/fleet/conditional-access/microsoft", conditionalAccessMicrosoftDeleteRequest{}, http.StatusOK, &d)

	// Test app config returns that the configuration is gone.
	acResp = appConfigResponse{}
	s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
	require.NotNil(t, acResp)
	// ConditionalAccess is always initialized, but Entra fields should be empty
	require.NotNil(t, acResp.ConditionalAccess)
	require.Empty(t, acResp.ConditionalAccess.MicrosoftEntraTenantID)
	require.False(t, acResp.ConditionalAccess.MicrosoftEntraConnectionConfigured)
}

func (s *integrationEnterpriseTestSuite) TestConditionalAccessPolicies() {
	t := s.T()
	signer := newTestEntraSigner(t)

	// Setup integration.
	mockedConditionalAccessMicrosoftProxyInstance.getResponse = &conditional_access_microsoft_proxy.GetResponse{
		TenantID:        testEntraTenantID,
		SetupDone:       false,
		AdminConsentURL: "https://example.com",
	}
	mockedConditionalAccessMicrosoftProxyInstance.createResponse = &conditional_access_microsoft_proxy.CreateResponse{
		TenantID: testEntraTenantID,
		Secret:   "secret",
	}
	var r conditionalAccessMicrosoftCreateResponse
	s.DoJSON("POST", "/api/latest/fleet/conditional-access/microsoft", conditionalAccessMicrosoftCreateRequest{
		MicrosoftTenantID: testEntraTenantID,
	}, http.StatusOK, &r)
	mockedConditionalAccessMicrosoftProxyInstance.getResponse = &conditional_access_microsoft_proxy.GetResponse{
		TenantID:  testEntraTenantID,
		SetupDone: true,
	}
	var c conditionalAccessMicrosoftConfirmResponse
	s.DoJSON("POST", "/api/latest/fleet/conditional-access/microsoft/confirm", conditionalAccessMicrosoftConfirmRequest{}, http.StatusOK, &c)
	require.True(t, c.ConfigurationCompleted)

	t1, err := s.ds.NewTeam(context.Background(), &fleet.Team{
		Name:        "team1",
		Description: "desc team1",
	})
	require.NoError(t, err)

	var pr fleet.CreatePolicyResponse
	s.DoJSON("POST", "/api/latest/fleet/policies", fleet.CreatePolicyRequest{
		TeamID:         new(t1.ID),
		Query:          "SELECT 1;",
		Name:           "Compliance check 1",
		Platform:       "darwin,windows",
		AutomationType: new(fleet.PolicyAutomationConditionalAccess),
	}, http.StatusOK, &pr)
	cp1 := pr.Policy
	pr = fleet.CreatePolicyResponse{}
	s.DoJSON("POST", "/api/latest/fleet/policies", fleet.CreatePolicyRequest{
		TeamID:         new(t1.ID),
		Query:          "SELECT 2;",
		Name:           "Compliance check 2",
		AutomationType: new(fleet.PolicyAutomationConditionalAccess),
		Platform:       "darwin,windows",
	}, http.StatusOK, &pr)
	cp2 := pr.Policy
	pr = fleet.CreatePolicyResponse{}
	s.DoJSON("POST", "/api/latest/fleet/policies", fleet.CreatePolicyRequest{
		TeamID:   new(t1.ID),
		Query:    "SELECT 3;",
		Name:     "Other policy",
		Platform: "darwin,windows",
	}, http.StatusOK, &pr)
	p3 := pr.Policy

	ctx := context.Background()
	newHost := func(name string, teamID *uint, platform string, osVersion string) *fleet.Host {
		h, err := s.ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-1 * time.Minute),
			OsqueryHostID:   new(t.Name() + name),
			NodeKey:         new(t.Name() + name),
			UUID:            uuid.New().String(),
			Hostname:        fmt.Sprintf("%s.%s.local", name, t.Name()),
			Platform:        platform,
			TeamID:          teamID,

			OSVersion: osVersion,
		})
		require.NoError(t, err)
		return h
	}

	//
	// Test A: host h1 in team t1.
	//

	h1 := newHost("h1", &t1.ID, "darwin", "macOS 15.7.3")
	orbitKey := setOrbitEnrollment(t, h1, s.ds)
	h1.OrbitNodeKey = &orbitKey

	windowsHost1 := newHost("windowsHost1", &t1.ID, "windows", "Windows 10 Pro 22H2 10.0.19045.6456")
	windowsHostorbitKey := setOrbitEnrollment(t, windowsHost1, s.ds)
	windowsHost1.OrbitNodeKey = &windowsHostorbitKey

	// Feature is disabled on the host's team.
	require.Nil(t, s.reportEntraDeviceToken(signer, h1, testEntraDeviceID, "entraUserPrincipalName", http.StatusBadRequest))
	_, err = s.ds.LoadHostConditionalAccessStatus(ctx, h1.ID)
	require.Error(t, err)
	require.True(t, fleet.IsNotFound(err))

	// Enable feature on team.
	var tmResp teamResponse
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d", t1.ID), map[string]any{
		"integrations": map[string]any{
			"conditional_access_enabled": true,
		},
	}, http.StatusOK, &tmResp)

	require.NotNil(t, s.reportEntraDeviceToken(signer, h1, testEntraDeviceID, "entraUserPrincipalName", http.StatusOK))
	h1s, err := s.ds.LoadHostConditionalAccessStatus(ctx, h1.ID)
	require.NoError(t, err)
	require.Equal(t, testEntraDeviceID, h1s.DeviceID)
	require.Equal(t, "entraUserPrincipalName", h1s.UserPrincipalName)
	require.Nil(t, h1s.Managed)
	require.Nil(t, h1s.Compliant)

	distributedResp := submitDistributedQueryResultsResponse{}
	windowsDeviceID := uuid.NewString()
	require.NotNil(t, s.reportEntraDeviceToken(signer, windowsHost1, windowsDeviceID, "", http.StatusOK))
	wh1s, err := s.ds.LoadHostConditionalAccessStatus(ctx, windowsHost1.ID)
	require.NoError(t, err)
	require.Equal(t, windowsDeviceID, wh1s.DeviceID)
	require.Empty(t, wh1s.UserPrincipalName)
	require.Nil(t, wh1s.Managed)
	require.Nil(t, wh1s.Compliant)

	// override value to reduce test time.
	conditionalAccessSetWaitTime = 250 * time.Millisecond

	var (
		setDeviceName string
		setOSName     string
		setOSVersion  string
	)
	mockedConditionalAccessMicrosoftProxyInstance.setComplianceStatusFunc = func(
		ctx context.Context,
		tenantID string, secret string,
		deviceID string,
		userPrincipalName string,
		mdmEnrolled bool,
		deviceName, osName, osVersion, deviceType string,
		compliant bool,
		lastCheckInTime time.Time,
	) (*conditional_access_microsoft_proxy.SetComplianceStatusResponse, error) {
		setDeviceName = deviceName
		setOSName = osName
		setOSVersion = osVersion
		return &conditional_access_microsoft_proxy.SetComplianceStatusResponse{
			MessageID: "messageID",
		}, nil
	}

	setDone := make(chan struct{})

	mockedConditionalAccessMicrosoftProxyInstance.getMessageStatusFunc = func(
		ctx context.Context,
		tenantID string,
		secret string,
		messageID string,
	) (*conditional_access_microsoft_proxy.GetMessageStatusResponse, error) {
		close(setDone)
		return &conditional_access_microsoft_proxy.GetMessageStatusResponse{
			MessageID: "messageID",
			Status:    "Completed",
		}, nil
	}

	// Post policy results for the macOS host.
	s.DoJSON("POST", "/api/osquery/distributed/write", genDistributedReqWithPolicyResults(
		h1,
		map[uint]*bool{
			cp1.ID: new(true),
			cp2.ID: new(true),
			p3.ID:  new(false),
		},
	), http.StatusOK, &distributedResp)

	select {
	case <-setDone:
		time.Sleep(1 * time.Second)
	case <-time.After(10 * time.Second):
		t.Fatal("timeout waiting for compliance to be set")
	}

	h1s, err = s.ds.LoadHostConditionalAccessStatus(ctx, h1.ID)
	require.NoError(t, err)
	require.Equal(t, testEntraDeviceID, h1s.DeviceID)
	require.Equal(t, "entraUserPrincipalName", h1s.UserPrincipalName)
	require.NotNil(t, h1s.Managed)
	require.False(t, *h1s.Managed) // not MDM enrolled
	require.NotNil(t, h1s.Compliant)
	require.True(t, *h1s.Compliant) // the two configured policies are passing

	// Check fields to set on Entra are correct.
	require.Equal(t, h1.Hostname, setDeviceName)
	require.Equal(t, "15.7.3", setOSVersion)
	require.Equal(t, "macOS", setOSName)

	// Post policy results for the windows host.
	s.DoJSON("POST", "/api/osquery/distributed/write", genDistributedReqWithPolicyResults(
		windowsHost1,
		map[uint]*bool{
			cp1.ID: new(true),
			cp2.ID: new(true),
			p3.ID:  new(false),
		},
	), http.StatusOK, &distributedResp)

	time.Sleep(1 * time.Second)

	wh1s, err = s.ds.LoadHostConditionalAccessStatus(ctx, windowsHost1.ID)
	require.NoError(t, err)
	require.Equal(t, windowsDeviceID, wh1s.DeviceID)
	require.Empty(t, wh1s.UserPrincipalName)
	require.NotNil(t, wh1s.Managed)
	require.False(t, *wh1s.Managed) // not MDM enrolled
	require.NotNil(t, wh1s.Compliant)
	require.True(t, *wh1s.Compliant) // the two configured policies are passing

	// Check fields to set on Entra are correct.
	require.Equal(t, windowsHost1.Hostname, setDeviceName)
	require.Equal(t, "10.0.19045.6456", setOSVersion)
	require.Equal(t, "windows", setOSName)

	// Enroll macOS host to MDM to update managed status.
	err = s.ds.SetOrUpdateMDMData(ctx,
		h1.ID, false, true /* enrolled */, s.server.URL, false, /* installedFromDEP */
		"Fleet" /* MDM name */, "" /* fleetEnrollmentRef */, fleet.PersonalEnrollmentTypeNone, /* isPersonalEnrollment */
	)
	require.NoError(t, err)

	setDone = make(chan struct{})

	// Publish same policy results.
	s.DoJSON("POST", "/api/osquery/distributed/write", genDistributedReqWithPolicyResults(
		h1,
		map[uint]*bool{
			cp1.ID: new(true),
			cp2.ID: new(true),
			p3.ID:  new(false),
		},
	), http.StatusOK, &distributedResp)

	select {
	case <-setDone:
		time.Sleep(1 * time.Second)
	case <-time.After(10 * time.Second):
		t.Fatal("timeout waiting for compliance to be set")
	}

	h1s, err = s.ds.LoadHostConditionalAccessStatus(ctx, h1.ID)
	require.NoError(t, err)
	require.Equal(t, testEntraDeviceID, h1s.DeviceID)
	require.Equal(t, "entraUserPrincipalName", h1s.UserPrincipalName)
	require.NotNil(t, h1s.Managed)
	require.True(t, *h1s.Managed) // now should be MDM enrolled
	require.NotNil(t, h1s.Compliant)
	require.True(t, *h1s.Compliant) // the two configured policies are passing

	// Enroll Windows host to MDM to update managed status.
	err = s.ds.SetOrUpdateMDMData(ctx,
		windowsHost1.ID, false, true /* enrolled */, s.server.URL, false, /* installedFromDEP */
		"Fleet" /* MDM name */, "" /* fleetEnrollmentRef */, fleet.PersonalEnrollmentTypeNone, /* isPersonalEnrollment */
	)
	require.NoError(t, err)

	// Publish same policy results.
	s.DoJSON("POST", "/api/osquery/distributed/write", genDistributedReqWithPolicyResults(
		windowsHost1,
		map[uint]*bool{
			cp1.ID: new(true),
			cp2.ID: new(true),
			p3.ID:  new(false),
		},
	), http.StatusOK, &distributedResp)

	time.Sleep(1 * time.Second)

	wh1s, err = s.ds.LoadHostConditionalAccessStatus(ctx, windowsHost1.ID)
	require.NoError(t, err)
	require.Equal(t, windowsDeviceID, wh1s.DeviceID)
	require.Empty(t, wh1s.UserPrincipalName)
	require.NotNil(t, wh1s.Managed)
	require.True(t, *wh1s.Managed) // now should be MDM enrolled
	require.NotNil(t, wh1s.Compliant)
	require.True(t, *wh1s.Compliant) // the two configured policies are passing

	setDone = make(chan struct{})

	// Now the macOS host is failing a compliance policy.
	s.DoJSON("POST", "/api/osquery/distributed/write", genDistributedReqWithPolicyResults(
		h1,
		map[uint]*bool{
			cp1.ID: new(true),
			cp2.ID: new(false),
			p3.ID:  new(false),
		},
	), http.StatusOK, &distributedResp)

	select {
	case <-setDone:
		time.Sleep(1 * time.Second)
	case <-time.After(10 * time.Second):
		t.Fatal("timeout waiting for compliance to be set")
	}

	h1s, err = s.ds.LoadHostConditionalAccessStatus(ctx, h1.ID)
	require.NoError(t, err)
	require.Equal(t, testEntraDeviceID, h1s.DeviceID)
	require.Equal(t, "entraUserPrincipalName", h1s.UserPrincipalName)
	require.NotNil(t, h1s.Managed)
	require.True(t, *h1s.Managed)
	require.NotNil(t, h1s.Compliant)
	require.False(t, *h1s.Compliant) // now the macOS host is non-compliant

	// Now the Windows host is failing a compliance policy.
	s.DoJSON("POST", "/api/osquery/distributed/write", genDistributedReqWithPolicyResults(
		windowsHost1,
		map[uint]*bool{
			cp1.ID: new(true),
			cp2.ID: new(false),
			p3.ID:  new(false),
		},
	), http.StatusOK, &distributedResp)

	time.Sleep(1 * time.Second)

	wh1s, err = s.ds.LoadHostConditionalAccessStatus(ctx, windowsHost1.ID)
	require.NoError(t, err)
	require.Equal(t, windowsDeviceID, wh1s.DeviceID)
	require.Empty(t, wh1s.UserPrincipalName)
	require.NotNil(t, wh1s.Managed)
	require.True(t, *wh1s.Managed)
	require.NotNil(t, wh1s.Compliant)
	require.False(t, *wh1s.Compliant) // now the Windows host is non-compliant

	// Now nothing changes so there's no compliance operation on the proxy.
	s.DoJSON("POST", "/api/osquery/distributed/write", genDistributedReqWithPolicyResults(
		h1,
		map[uint]*bool{
			cp1.ID: new(true),
			cp2.ID: new(false),
			p3.ID:  new(false),
		},
	), http.StatusOK, &distributedResp)

	time.Sleep(2 * time.Second)

	h1s, err = s.ds.LoadHostConditionalAccessStatus(ctx, h1.ID)
	require.NoError(t, err)
	require.Equal(t, testEntraDeviceID, h1s.DeviceID)
	require.Equal(t, "entraUserPrincipalName", h1s.UserPrincipalName)
	require.NotNil(t, h1s.Managed)
	require.True(t, *h1s.Managed)
	require.NotNil(t, h1s.Compliant)
	require.False(t, *h1s.Compliant)

	// Now nothing changes on the Windows host so there's no compliance operation on the proxy.
	s.DoJSON("POST", "/api/osquery/distributed/write", genDistributedReqWithPolicyResults(
		windowsHost1,
		map[uint]*bool{
			cp1.ID: new(true),
			cp2.ID: new(false),
			p3.ID:  new(false),
		},
	), http.StatusOK, &distributedResp)

	time.Sleep(5 * time.Second)

	wh1s, err = s.ds.LoadHostConditionalAccessStatus(ctx, windowsHost1.ID)
	require.NoError(t, err)
	require.Equal(t, windowsDeviceID, wh1s.DeviceID)
	require.Empty(t, wh1s.UserPrincipalName)
	require.NotNil(t, wh1s.Managed)
	require.True(t, *wh1s.Managed)
	require.NotNil(t, wh1s.Compliant)
	require.False(t, *wh1s.Compliant)

	//
	// Test B: host h2 in "No team".
	//

	h2 := newHost("h2", nil, "darwin", "macOS 26.3")
	orbitKey2 := setOrbitEnrollment(t, h2, s.ds)
	h2.OrbitNodeKey = &orbitKey2

	// "No team" configuration for conditional access is in global config.
	s.DoRaw("PATCH", "/api/v1/fleet/config", []byte(`{
		"integrations": {
			"conditional_access_enabled": true
		}
	}`), http.StatusOK)
	// Test that by not setting it it's not disabled.
	s.DoRaw("PATCH", "/api/v1/fleet/config", []byte(`{
		"integrations": {}
	}`), http.StatusOK)
	acResp := appConfigResponse{}
	s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
	require.NotNil(t, acResp)
	require.True(t, acResp.Integrations.ConditionalAccessEnabled.Set)
	require.True(t, acResp.Integrations.ConditionalAccessEnabled.Value)

	pr = fleet.CreatePolicyResponse{}
	s.DoJSON("POST", "/api/latest/fleet/policies", fleet.CreatePolicyRequest{
		TeamID:         new(fleet.PolicyNoTeamID),
		Query:          "SELECT 1;",
		Name:           "Compliance check 1",
		AutomationType: new(fleet.PolicyAutomationConditionalAccess),
		Platform:       "darwin,windows",
	}, http.StatusOK, &pr)
	cp1 = pr.Policy
	pr = fleet.CreatePolicyResponse{}
	s.DoJSON("POST", "/api/latest/fleet/policies", fleet.CreatePolicyRequest{
		TeamID: new(fleet.PolicyNoTeamID),
		Query:  "SELECT 2;",
		Name:   "Other 1",
	}, http.StatusOK, &pr)
	p2 := pr.Policy
	pr = fleet.CreatePolicyResponse{}

	// Enroll to MDM to update managed status.
	err = s.ds.SetOrUpdateMDMData(ctx,
		h2.ID, false, true /* enrolled */, s.server.URL, false, /* installedFromDEP */
		"Fleet" /* MDM name */, "" /* fleetEnrollmentRef */, fleet.PersonalEnrollmentTypeNone, /* isPersonalEnrollment */
	)
	require.NoError(t, err)

	// Ingest device ID and user principal name.
	require.NotNil(t, s.reportEntraDeviceToken(signer, h2, testEntraDeviceID2, "entraUserPrincipalName2", http.StatusOK))
	h2s, err := s.ds.LoadHostConditionalAccessStatus(ctx, h2.ID)
	require.NoError(t, err)
	require.Equal(t, testEntraDeviceID2, h2s.DeviceID)
	require.Equal(t, "entraUserPrincipalName2", h2s.UserPrincipalName)
	require.Nil(t, h2s.Managed)
	require.Nil(t, h2s.Compliant)

	setDone = make(chan struct{})

	// Now the host is failing a the compliance policy.
	s.DoJSON("POST", "/api/osquery/distributed/write", genDistributedReqWithPolicyResults(
		h2,
		map[uint]*bool{
			cp1.ID: new(false),
			p2.ID:  new(false),
		},
	), http.StatusOK, &distributedResp)

	select {
	case <-setDone:
		time.Sleep(1 * time.Second)
	case <-time.After(10 * time.Second):
		t.Fatal("timeout waiting for compliance to be set")
	}

	h2s, err = s.ds.LoadHostConditionalAccessStatus(ctx, h2.ID)
	require.NoError(t, err)
	require.Equal(t, testEntraDeviceID2, h2s.DeviceID)
	require.Equal(t, "entraUserPrincipalName2", h2s.UserPrincipalName)
	require.NotNil(t, h2s.Managed)
	require.True(t, *h2s.Managed)
	require.NotNil(t, h2s.Compliant)
	require.False(t, *h2s.Compliant) // host is non-compliant

	// Delete compliance policy, now there should be no compliance policies so host should be compliant.
	_, err = s.ds.DeleteTeamPolicies(ctx, fleet.PolicyNoTeamID, []uint{cp1.ID})
	require.NoError(t, err)

	setDone = make(chan struct{})

	// Now the host is failing a compliance policy.
	s.DoJSON("POST", "/api/osquery/distributed/write", genDistributedReqWithPolicyResults(
		h2,
		map[uint]*bool{
			p2.ID: new(false),
		},
	), http.StatusOK, &distributedResp)

	select {
	case <-setDone:
		time.Sleep(1 * time.Second)
	case <-time.After(10 * time.Second):
		t.Fatal("timeout waiting for compliance to be set")
	}

	h2s, err = s.ds.LoadHostConditionalAccessStatus(ctx, h2.ID)
	require.NoError(t, err)
	require.Equal(t, testEntraDeviceID2, h2s.DeviceID)
	require.Equal(t, "entraUserPrincipalName2", h2s.UserPrincipalName)
	require.NotNil(t, h2s.Managed)
	require.True(t, *h2s.Managed)
	require.NotNil(t, h2s.Compliant)
	require.True(t, *h2s.Compliant) // now the host is compliant

	// A change of device ID and user principal name should update and clear the managed and compliant values.
	require.NotNil(t, s.reportEntraDeviceToken(signer, h2, testEntraDeviceID3, "entraUserPrincipalName3", http.StatusOK))
	h2s, err = s.ds.LoadHostConditionalAccessStatus(ctx, h2.ID)
	require.NoError(t, err)
	require.Equal(t, testEntraDeviceID3, h2s.DeviceID)
	require.Equal(t, "entraUserPrincipalName3", h2s.UserPrincipalName)
	require.Nil(t, h2s.Managed)
	require.Nil(t, h2s.Compliant)
}

func (s *integrationEnterpriseTestSuite) TestConditionalAccessPoliciesEntraUserNotFound() {
	t := s.T()
	ctx := t.Context()
	signer := newTestEntraSigner(t)

	mockedConditionalAccessMicrosoftProxyInstance.getResponse = &conditional_access_microsoft_proxy.GetResponse{
		TenantID:        testEntraTenantID,
		SetupDone:       false,
		AdminConsentURL: "https://example.com",
	}
	mockedConditionalAccessMicrosoftProxyInstance.createResponse = &conditional_access_microsoft_proxy.CreateResponse{
		TenantID: testEntraTenantID,
		Secret:   "secret",
	}
	var r conditionalAccessMicrosoftCreateResponse
	s.DoJSON("POST", "/api/latest/fleet/conditional-access/microsoft", conditionalAccessMicrosoftCreateRequest{
		MicrosoftTenantID: testEntraTenantID,
	}, http.StatusOK, &r)
	mockedConditionalAccessMicrosoftProxyInstance.getResponse = &conditional_access_microsoft_proxy.GetResponse{
		TenantID:  testEntraTenantID,
		SetupDone: true,
	}
	var c conditionalAccessMicrosoftConfirmResponse
	s.DoJSON("POST", "/api/latest/fleet/conditional-access/microsoft/confirm", conditionalAccessMicrosoftConfirmRequest{}, http.StatusOK, &c)
	require.True(t, c.ConfigurationCompleted)

	t1, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name()})
	require.NoError(t, err)
	var tmResp teamResponse
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d", t1.ID), map[string]any{
		"integrations": map[string]any{"conditional_access_enabled": true},
	}, http.StatusOK, &tmResp)

	var pr fleet.CreatePolicyResponse
	s.DoJSON("POST", "/api/latest/fleet/policies", fleet.CreatePolicyRequest{
		TeamID:         new(t1.ID),
		Query:          "SELECT 1;",
		Name:           "Compliance check",
		Platform:       "darwin",
		AutomationType: new(fleet.PolicyAutomationConditionalAccess),
	}, http.StatusOK, &pr)
	cp := pr.Policy

	h := test.NewHost(t, s.ds, t.Name(), "", uuid.NewString(), uuid.NewString(), time.Now(), test.WithTeamID(t1.ID))
	orbitKey := setOrbitEnrollment(t, h, s.ds)
	h.OrbitNodeKey = &orbitKey
	deviceID := uuid.NewString()
	require.NotNil(t, s.reportEntraDeviceToken(signer, h, deviceID, "deleted@example.com", http.StatusOK))

	var statusCode atomic.Int32
	pushedUPNs := make(chan string, 10)
	mockedConditionalAccessMicrosoftProxyInstance.setComplianceStatusFunc = func(
		ctx context.Context,
		tenantID string, secret string,
		deviceID string,
		userPrincipalName string,
		mdmEnrolled bool,
		deviceName, osName, osVersion, deviceType string,
		compliant bool,
		lastCheckInTime time.Time,
	) (*conditional_access_microsoft_proxy.SetComplianceStatusResponse, error) {
		pushedUPNs <- userPrincipalName
		// Wrapped the same way Proxy.SetComplianceStatus wraps it.
		return nil, fmt.Errorf("set compliance status response failed: %w",
			&conditional_access_microsoft_proxy.StatusError{Code: int(statusCode.Load()), RespErr: http.StatusText(int(statusCode.Load()))})
	}

	submitFailingPolicy := func() {
		var resp submitDistributedQueryResultsResponse
		s.DoJSON("POST", "/api/osquery/distributed/write",
			genDistributedReqWithPolicyResults(h, map[uint]*bool{cp.ID: new(false)}), http.StatusOK, &resp)
	}
	requirePush := func(upn string) {
		select {
		case got := <-pushedUPNs:
			require.Equal(t, upn, got)
		case <-time.After(10 * time.Second):
			t.Fatal("timeout waiting for compliance push")
		}
	}
	failedActivityName := fleet.ActivityTypeFailedAutomationConditionalAccess{}.ActivityName()
	requireFailures := func(n int) {
		require.Eventually(t, func() bool {
			return s.countHostActivitiesOfType(h.ID, failedActivityName) == n
		}, 10*time.Second, 100*time.Millisecond)
	}

	// Other errors are retried on the next policy evaluation.
	statusCode.Store(http.StatusInternalServerError)
	submitFailingPolicy()
	requirePush("deleted@example.com")
	requireFailures(1)
	submitFailingPolicy()
	requirePush("deleted@example.com")
	requireFailures(2)

	// A user that doesn't exist in Entra fails once, and isn't retried while the host's state stays the same.
	statusCode.Store(http.StatusNotFound)
	submitFailingPolicy()
	requirePush("deleted@example.com")
	requireFailures(3)
	require.Eventually(t, func() bool {
		st, err := s.ds.LoadHostConditionalAccessStatus(ctx, h.ID)
		require.NoError(t, err)
		return st.Compliant != nil && !*st.Compliant && st.Managed != nil && !*st.Managed
	}, 10*time.Second, 100*time.Millisecond)

	submitFailingPolicy()
	select {
	case upn := <-pushedUPNs:
		t.Fatalf("unexpected compliance push for %s", upn)
	case <-time.After(2 * time.Second):
	}
	require.Equal(t, 3, s.countHostActivitiesOfType(h.ID, failedActivityName))

	// A different user is pushed again.
	require.NotNil(t, s.reportEntraDeviceToken(signer, h, deviceID, "new@example.com", http.StatusOK))
	submitFailingPolicy()
	requirePush("new@example.com")
	requireFailures(4)
}

func (s *integrationEnterpriseTestSuite) TestAppConfigOktaConditionalAccess() {
	t := s.T()
	t.Cleanup(func() {
		s.clearOktaConditionalAccess()
	})

	// Helper function to build Okta conditional access payloads
	// Passing nil for a field will emit null in the JSON
	oktaPayload := func(idp, acs, aud, cert *string, bypass *bool) []byte {
		body := map[string]any{
			"conditional_access": map[string]any{
				"okta_idp_id":                         idp,
				"okta_assertion_consumer_service_url": acs,
				"okta_audience_uri":                   aud,
				"okta_certificate":                    cert,
				"bypass_disabled":                     bypass,
			},
		}
		b, err := json.Marshal(body)
		require.NoError(t, err)
		return b
	}

	validCert := testOktaValidCert

	// Test values
	idp := "https://www.okta.com/saml2/service-provider/spaubuaqdunfbsmoxyhl"
	acs := "https://dev-579.okta.com/sso/saml2/0oaqu0748bP2ELUlJ5d7"
	aud := "https://www.okta.com/saml2/service-provider/spaubuaqdunfbsmoxyhl"
	invalidURL := "not-a-valid-url"
	invalidCert := "not-a-valid-pem-certificate"
	trueBool := true
	falseBool := false

	// GET config should return empty Okta fields initially
	var acResp appConfigResponse
	s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
	// ConditionalAccess should always be present; initially Okta fields should be empty/not valid
	require.NotNil(t, acResp.ConditionalAccess)
	require.False(t, acResp.ConditionalAccess.OktaIDPID.Valid)
	require.False(t, acResp.ConditionalAccess.OktaAssertionConsumerServiceURL.Valid)
	require.False(t, acResp.ConditionalAccess.OktaAudienceURI.Valid)
	require.False(t, acResp.ConditionalAccess.OktaCertificate.Valid)
	require.False(t, acResp.ConditionalAccess.BypassDisabled.Valid)

	// Test 1: Try to set only some Okta fields (should fail validation)
	s.DoRaw("PATCH", "/api/latest/fleet/config", oktaPayload(&idp, nil, nil, nil, nil), http.StatusUnprocessableEntity)

	// Test 2: Try to set 3 out of 4 fields (should fail validation)
	s.DoRaw("PATCH", "/api/latest/fleet/config", oktaPayload(&idp, &acs, &aud, nil, nil), http.StatusUnprocessableEntity)

	// Test 3: Set all 4 Okta fields with valid values (should succeed)
	s.DoRaw("PATCH", "/api/latest/fleet/config", oktaPayload(&idp, &acs, &aud, &validCert, &trueBool), http.StatusOK)

	// GET config should now return the Okta fields
	acResp = appConfigResponse{}
	s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
	require.True(t, acResp.ConditionalAccess.OktaIDPID.Valid)
	assert.Equal(t, idp, acResp.ConditionalAccess.OktaIDPID.Value)
	assert.Equal(t, acs, acResp.ConditionalAccess.OktaAssertionConsumerServiceURL.Value)
	assert.Equal(t, aud, acResp.ConditionalAccess.OktaAudienceURI.Value)
	assert.Equal(t, validCert, acResp.ConditionalAccess.OktaCertificate.Value)
	assert.True(t, acResp.ConditionalAccess.BypassDisabled.Valid)
	assert.True(t, acResp.ConditionalAccess.BypassDisabled.Value)

	// Verify activity was created for adding Okta config
	s.lastActivityOfTypeMatches(
		fleet.ActivityTypeAddedConditionalAccessOkta{}.ActivityName(),
		"",
		0,
	)

	// Test 4: Try to set invalid URL for assertion_consumer_service_url (should fail)
	s.DoRaw("PATCH", "/api/latest/fleet/config", oktaPayload(&idp, &invalidURL, &aud, &validCert, &falseBool), http.StatusUnprocessableEntity)

	// Test 5: Try to set invalid PEM certificate (should fail)
	s.DoRaw("PATCH", "/api/latest/fleet/config", oktaPayload(&idp, &acs, &aud, &invalidCert, &falseBool), http.StatusUnprocessableEntity)

	// Test 6: Clear all Okta configuration by setting all fields to null
	// First verify Okta is currently configured (from Test 3)
	acResp = appConfigResponse{}
	s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
	require.True(t, acResp.ConditionalAccess.OktaIDPID.Valid, "Okta should be configured before Test 6")

	// Now clear it
	s.DoRaw("PATCH", "/api/latest/fleet/config", oktaPayload(nil, nil, nil, nil, nil), http.StatusOK)

	// Verify all fields are now null/empty
	acResp = appConfigResponse{}
	s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
	// ConditionalAccess should always be present; after clearing, Okta fields should not be valid
	require.NotNil(t, acResp.ConditionalAccess)
	assert.False(t, acResp.ConditionalAccess.OktaIDPID.Valid)
	assert.False(t, acResp.ConditionalAccess.OktaAssertionConsumerServiceURL.Valid)
	assert.False(t, acResp.ConditionalAccess.OktaAudienceURI.Valid)
	assert.False(t, acResp.ConditionalAccess.OktaCertificate.Valid)
	assert.False(t, acResp.ConditionalAccess.BypassDisabled.Valid)

	// Verify activity was created for deleting Okta config
	// Note: Using lastActivityOfTypeMatches which searches the last 10 activities
	s.lastActivityOfTypeMatches(
		fleet.ActivityTypeDeletedConditionalAccessOkta{}.ActivityName(),
		"", // no details for this activity type
		0,  // don't check specific ID
	)

	// Test 7: Verify an unrelated config change doesn't affect Okta settings when Okta is configured
	// First, set up Okta config again
	s.DoRaw("PATCH", "/api/latest/fleet/config", oktaPayload(&idp, &acs, &aud, &validCert, &trueBool), http.StatusOK)

	// Make an unrelated change (e.g., org_name)
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
		"org_info": {
			"org_name": "test-okta-config"
		}
	}`), http.StatusOK, &acResp)
	require.Equal(t, "test-okta-config", acResp.OrgInfo.OrgName)

	// Verify Okta settings are still there
	acResp = appConfigResponse{}
	s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
	assert.Equal(t, idp, acResp.ConditionalAccess.OktaIDPID.Value)
	assert.Equal(t, acs, acResp.ConditionalAccess.OktaAssertionConsumerServiceURL.Value)
	assert.Equal(t, aud, acResp.ConditionalAccess.OktaAudienceURI.Value)
	assert.Equal(t, validCert, acResp.ConditionalAccess.OktaCertificate.Value)

	// Test 8: Verify activity is created when editing Okta config
	// Change one of the fields (e.g., the IDP ID)
	newIdp := "https://www.okta.com/saml2/service-provider/newvalue123"
	s.DoRaw("PATCH", "/api/latest/fleet/config", oktaPayload(&newIdp, &acs, &aud, &validCert, &trueBool), http.StatusOK)

	// Verify the field was changed
	acResp = appConfigResponse{}
	s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
	assert.Equal(t, newIdp, acResp.ConditionalAccess.OktaIDPID.Value)

	// Verify activity was created for editing Okta config
	s.lastActivityOfTypeMatches(
		fleet.ActivityTypeAddedConditionalAccessOkta{}.ActivityName(),
		"",
		0,
	)

	// Test 9: Set configuration with multiple certificate blocks
	// This tests that the validation logic properly handles multiple PEM-encoded certificates
	// Use a second different certificate to simulate a real-world scenario (e.g., certificate chain)
	secondValidCert := `-----BEGIN CERTIFICATE-----
MIIGHzCCBAegAwIBAgIBATANBgkqhkiG9w0BAQsFADBSMQswCQYDVQQGEwJVUzEL
MAkGA1UECBMCTlkxETAPBgNVBAcTCE5ldyBZb3JrMRAwDgYDVQQKEwdFeGFtcGxl
MREwDwYDVQQDEwhncm9vYi1jYTAeFw0xNjEwMjQxMzExMTdaFw0yNjEwMjIxMzEx
MTdaMFIxETAPBgNVBAMTCGdyb29iLWNhMQswCQYDVQQGEwJVUzERMA8GA1UEBxMI
TmV3IFlvcmsxEDAOBgNVBAoTB0V4YW1wbGUxCzAJBgNVBAgTAk5ZMIICIjANBgkq
hkiG9w0BAQEFAAOCAg8AMIICCgKCAgEAuU8t6vcXvlqW1/zGW1qArwFBRySBLvlD
jkb5I9GduARzokAipsfzJeSor9/e+TPd4pYD0m70q7uKOYxmEB42vtcYQVcWPeUt
6r1PT9PVGpJcq7ZNcKRmbLbddnesQCGZadxoDu8m1p/QRMA5BMEL7Hbly9jeYNo+
nLa1vKMyakxEj8nzVtwrHcwCrtC9BrYzui6HdPKZcB6Vnuf7edrjEQCgeOuLq0Hq
f9/6CtIsxJ6ynewjciSKj8kqsxmCfoV02D1xAJm75ABA26gIyamB3yY886w5LhJa
CGPHoJ4821FvnYd3slH2a/et5TBqxtsb/H1WDcRkXsrwYKyei+ANarYyQ6ZYKrjS
LXLBMSJiySEUYE33bCRjR196ggYhRTh5sZ7bf/uAA9ny5Dm5oaEy0e8NPVOCKkSE
kQ+n+gTiY0BZ4gpX2uYgqNsJ7KOk6V1ZAAc1tEXypxByPjglbbhHSWqCNWkLbZ27
17g5h9fOquh8rAUZaZJ+UWtGMB/ncFvpqfgS5ATAFUQ432Pd4yVHLNFkv6Wf6+WY
9ncp2BBcEhA3cfpNYBE1vv9tW5kf61/y/VHcQZKzWRLkDYgiw5TK5KSj4FHLID9W
UcwYYRVjJkXSEw1CUkZ6D9KfBktdPDLSAvvLB0TcexOrOMH8zCbgJe/NdPb4RVjq
Pke400JgEeMCAwEAAaOB/zCB/DCBggYDVR0jBHsweYAUJ8IQqDs7T5s8sf/2EsXx
O5f5JeShVqRUMFIxCzAJBgNVBAYTAlVTMQswCQYDVQQIEwJOWTERMA8GA1UEBxMI
TmV3IFlvcmsxEDAOBgNVBAoTB0V4YW1wbGUxETAPBgNVBAMTCGdyb29iLWNhggkA
yt8kNI+5nUMwEgYDVR0TAQH/BAgwBgEB/wIBADAdBgNVHSUEFjAUBggrBgEFBQcD
AgYIKwYBBQUHAwEwDgYDVR0PAQH/BAQDAgFGMBMGA1UdEQQMMAqCCGdyb29iLWNh
MB0GA1UdDgQWBBQkiMZe6VX0KyMynOOqrzBV1E/IozANBgkqhkiG9w0BAQsFAAOC
AgEAiFWITGT9vMvHXjKDfUarul7nP/hGC6nCOJLmZMl3sTTv2DpLvcXAia9WipTL
aXcID/ZAxTVKtRWpTJowEFQDkGAN3Qcf+apyJF3+ZPhoH1Ma+ZfnF0dl3qF7pr5+
I8NWCAzb8p+8g0nlHMrHONDT5yUdzwt/Dp9OFMENTh0hPcEuOc0IVePQ+yNLrSgI
d++nOcz9iEHP78QWXwsbduA9e+1aWKICxyFsM+HmpYKc/ehggEoPq5sY/DPZ/QIG
WNTkmgrlds77D17kj8D1g1EtZ6aZmxLyWFJhuZNMQLHgGK44qupANevPm8VM4tFj
4qGPqTL4iqH9KAEUsXQOWrobQiMzp/VGRqNZ0ttoA82h/xPe8Px84h0wyneTkT8D
oCHn/NS8U7VPYij1Ch2FY+4ZmrhyIw90fTs7QDP7PCv27xM1ZUyhfDQ7pdiwPbR9
kPTw3me7EBR2si8lx4f6O6yDavZVRVh9zI9ZBzA9HQIp4ayLO58Tpm2DTJ1cxVot
UFqwfMz6SBdChsGzMRcl4fop6u99TEZIXbqXYdDE5P3eTl6wLx6yxLazkREdLn98
mH6v0Wtbra/Ck/QjLbGj3zg/PGfpDiMwXFRCwTn+YjUFmNN/XYyfjqEaR7TbJ3H+
qcznMoapfGAjRwaheTlWbzyUh57ToALyx3xQbzqYIxiQCzY=
-----END CERTIFICATE-----`
	validCertMultiple := validCert + "\n" + secondValidCert
	s.DoRaw("PATCH", "/api/latest/fleet/config", oktaPayload(&idp, &acs, &aud, &validCertMultiple, &trueBool), http.StatusOK)

	// Verify the configuration is saved with multiple certificates
	acResp = appConfigResponse{}
	s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
	require.True(t, acResp.ConditionalAccess.OktaCertificate.Valid)
	assert.Equal(t, validCertMultiple, acResp.ConditionalAccess.OktaCertificate.Value)
	require.True(t, acResp.ConditionalAccess.BypassDisabled.Valid)
	assert.True(t, acResp.ConditionalAccess.BypassDisabled.Value)

	// Change only if bypass is disabled
	s.DoRaw("PATCH", "/api/latest/fleet/config", oktaPayload(&idp, &acs, &aud, &validCertMultiple, &falseBool), http.StatusOK)

	// Verify the was changed
	acResp = appConfigResponse{}
	s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
	require.True(t, acResp.ConditionalAccess.BypassDisabled.Valid)
	assert.False(t, acResp.ConditionalAccess.BypassDisabled.Value)

	// Verify activity was created for editing Okta config
	s.lastActivityOfTypeMatches(
		fleet.ActivityTypeUpdateConditionalAccessBypass{}.ActivityName(),
		"{\"bypass_disabled\": false}",
		0,
	)

	// Change only if bypass is disabled
	s.DoRaw("PATCH", "/api/latest/fleet/config", oktaPayload(&idp, &acs, &aud, &validCertMultiple, &trueBool), http.StatusOK)

	// Verify the was changed
	acResp = appConfigResponse{}
	s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
	require.True(t, acResp.ConditionalAccess.BypassDisabled.Valid)
	assert.True(t, acResp.ConditionalAccess.BypassDisabled.Value)

	// Verify activity was created for editing Okta config
	s.lastActivityOfTypeMatches(
		fleet.ActivityTypeUpdateConditionalAccessBypass{}.ActivityName(),
		"{\"bypass_disabled\": true}",
		0,
	)
}

// TestGitOpsModeToggleDoesNotCreateConditionalAccessActivity verifies that
// toggling GitOps mode while Okta conditional access is already configured
// (with bypass_disabled=true) does not generate a spurious
// update_conditional_access_bypass activity. The PATCH payload only touches
// the gitops block, so the conditional-access bypass setting is unchanged.
func (s *integrationEnterpriseTestSuite) TestGitOpsModeToggleDoesNotCreateConditionalAccessActivity() {
	t := s.T()
	ctx := t.Context()
	t.Cleanup(func() {
		s.clearOktaConditionalAccess()
		// Also reset gitops config to a clean state.
		s.Do("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
			"gitops": { "gitops_mode_enabled": false, "repository_url": "" }
		}`), http.StatusOK)
	})

	validCert := testOktaValidCert

	// Configure Okta conditional access with bypass_disabled=true. This puts
	// the appconfig in the state required to trigger the buggy code path.
	oktaBody := map[string]any{
		"conditional_access": map[string]any{
			"okta_idp_id":                         "https://www.okta.com/saml2/service-provider/spaubuaqdunfbsmoxyhl",
			"okta_assertion_consumer_service_url": "https://dev-579.okta.com/sso/saml2/0oaqu0748bP2ELUlJ5d7",
			"okta_audience_uri":                   "https://www.okta.com/saml2/service-provider/spaubuaqdunfbsmoxyhl",
			"okta_certificate":                    validCert,
			"bypass_disabled":                     true,
		},
	}
	oktaBodyBytes, err := json.Marshal(oktaBody)
	require.NoError(t, err)
	s.DoRaw("PATCH", "/api/latest/fleet/config", oktaBodyBytes, http.StatusOK)

	var acResp appConfigResponse
	s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
	require.True(t, acResp.ConditionalAccess.BypassDisabled.Valid)
	require.True(t, acResp.ConditionalAccess.BypassDisabled.Value, "bypass_disabled must be true to reproduce the bug")

	// Seed a host_conditional_access row. The buggy branch in ModifyAppConfig
	// calls ConditionalAccessClearBypasses, which deletes every row in this
	// table — so if the bug fires, this row disappears.
	host := createHostAndDeviceToken(t, s.ds, fmt.Sprintf("bypass-row-%s", uuid.New().String()))
	require.NoError(t, s.ds.ConditionalAccessBypassDevice(ctx, host.ID))

	// Toggle GitOps mode ON. The PATCH body intentionally omits
	// conditional_access — this is exactly what the Change management page
	// sends (frontend/pages/admin/IntegrationsPage/cards/ChangeManagement).
	s.Do("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
		"gitops": { "gitops_mode_enabled": true, "repository_url": "https://example.com/repo" }
	}`), http.StatusOK)

	// The seeded bypass row must survive the toggle — if the buggy branch
	// ran it would have called ConditionalAccessClearBypasses.
	bypassedAt, err := s.ds.ConditionalAccessConsumeBypass(ctx, host.ID)
	require.NoError(t, err)
	require.NotNil(t, bypassedAt, "host_conditional_access row was cleared by an unrelated gitops PATCH")

	// The most recent activity must be enabled_gitops_mode — NOT
	// update_conditional_access_bypass. The buggy code emits the bypass
	// activity after the gitops one, so checking only the last activity
	// is sufficient.
	s.lastActivityMatches(fleet.ActivityTypeEnabledGitOpsMode{}.ActivityName(), "", 0)

	// Re-seed the bypass row and toggle GitOps mode OFF. Same assertions.
	require.NoError(t, s.ds.ConditionalAccessBypassDevice(ctx, host.ID))
	s.Do("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
		"gitops": { "gitops_mode_enabled": false, "repository_url": "https://example.com/repo" }
	}`), http.StatusOK)

	bypassedAt, err = s.ds.ConditionalAccessConsumeBypass(ctx, host.ID)
	require.NoError(t, err)
	require.NotNil(t, bypassedAt, "host_conditional_access row was cleared by an unrelated gitops PATCH")

	s.lastActivityMatches(fleet.ActivityTypeDisabledGitOpsMode{}.ActivityName(), "", 0)

	// Sanity check: a real change to bypass_disabled still emits the activity.
	flipBody := map[string]any{
		"conditional_access": map[string]any{
			"okta_idp_id":                         "https://www.okta.com/saml2/service-provider/spaubuaqdunfbsmoxyhl",
			"okta_assertion_consumer_service_url": "https://dev-579.okta.com/sso/saml2/0oaqu0748bP2ELUlJ5d7",
			"okta_audience_uri":                   "https://www.okta.com/saml2/service-provider/spaubuaqdunfbsmoxyhl",
			"okta_certificate":                    validCert,
			"bypass_disabled":                     false,
		},
	}
	flipBodyBytes, err := json.Marshal(flipBody)
	require.NoError(t, err)
	s.DoRaw("PATCH", "/api/latest/fleet/config", flipBodyBytes, http.StatusOK)
	s.lastActivityOfTypeMatches(
		fleet.ActivityTypeUpdateConditionalAccessBypass{}.ActivityName(),
		`{"bypass_disabled": false}`,
		0,
	)
}

func (s *integrationEnterpriseTestSuite) TestConditionalAccessBypass() {
	t := s.T()
	ctx := t.Context()

	validCert := testOktaValidCert

	t.Run("bypass succeeds when enabled", func(t *testing.T) {
		// Create a unique host for this subtest
		token := fmt.Sprintf("bypass-enabled-%s", uuid.New().String())
		host := createHostAndDeviceToken(t, s.ds, token)

		var bypassResp bypassConditionalAccessResponse
		s.DoJSON("POST", fmt.Sprintf("/api/v1/fleet/device/%s/bypass_conditional_access", token),
			nil, http.StatusOK, &bypassResp)
		require.NoError(t, bypassResp.Err)

		// Verify the bypass was recorded
		bypassedAt, err := s.ds.ConditionalAccessConsumeBypass(ctx, host.ID)
		require.NoError(t, err)
		require.NotNil(t, bypassedAt, "bypass should have been recorded")
	})

	t.Run("activity created with default idp_full_name", func(t *testing.T) {
		// Create a unique host for this subtest
		token := fmt.Sprintf("activity-default-%s", uuid.New().String())
		host := createHostAndDeviceToken(t, s.ds, token)

		var bypassResp bypassConditionalAccessResponse
		s.DoJSON("POST", fmt.Sprintf("/api/v1/fleet/device/%s/bypass_conditional_access", token),
			nil, http.StatusOK, &bypassResp)
		require.NoError(t, bypassResp.Err)

		// Verify the activity was created with default idp_full_name when no SCIM user exists
		s.lastActivityOfTypeMatches(
			fleet.ActivityTypeHostBypassedConditionalAccess{}.ActivityName(),
			fmt.Sprintf(`{"host_id": %d, "host_display_name": %q, "idp_full_name": "An end user"}`, host.ID, host.DisplayName()),
			0,
		)
	})

	t.Run("activity includes actual IDP name when SCIM user present", func(t *testing.T) {
		// Create a host with SCIM user
		token := fmt.Sprintf("activity-scim-%s", uuid.New().String())
		host, err := s.ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-1 * time.Minute),
			OsqueryHostID:   new(token),
			NodeKey:         new(token),
			UUID:            uuid.New().String(),
			Hostname:        fmt.Sprintf("%s-scim.local", token),
			HardwareSerial:  uuid.New().String(),
			Platform:        "darwin",
		})
		require.NoError(t, err)
		createDeviceTokenForHost(t, s.ds, host.ID, token)

		// Create a SCIM user and map it to the host
		var scimUserID int64
		mysqltest.ExecAdhocSQL(t, s.ds, func(db sqlx.ExtContext) error {
			res, err := db.ExecContext(ctx,
				`INSERT INTO scim_users (user_name, given_name, family_name, active) VALUES (?, ?, ?, ?)`,
				"john.doe@example.com", "John", "Doe", 1)
			if err != nil {
				return err
			}
			scimUserID, err = res.LastInsertId()
			return err
		})
		mysqltest.ExecAdhocSQL(t, s.ds, func(db sqlx.ExtContext) error {
			_, err := db.ExecContext(ctx,
				`INSERT INTO host_scim_user (host_id, scim_user_id) VALUES (?, ?)`,
				host.ID, scimUserID)
			return err
		})

		// Call bypass for host with SCIM user
		s.DoRawNoAuth("POST", fmt.Sprintf("/api/v1/fleet/device/%s/bypass_conditional_access", token),
			nil, http.StatusOK)

		// Verify the activity includes the actual IDP full name
		s.lastActivityOfTypeMatches(
			fleet.ActivityTypeHostBypassedConditionalAccess{}.ActivityName(),
			fmt.Sprintf(`{"host_id": %d, "host_display_name": %q, "idp_full_name": "John Doe"}`, host.ID, host.DisplayName()),
			0,
		)
	})

	t.Run("calling bypass again creates new bypass", func(t *testing.T) {
		// Create a unique host for this subtest
		token := fmt.Sprintf("bypass-again-%s", uuid.New().String())
		host := createHostAndDeviceToken(t, s.ds, token)

		// First bypass
		var bypassResp bypassConditionalAccessResponse
		s.DoJSON("POST", fmt.Sprintf("/api/v1/fleet/device/%s/bypass_conditional_access", token),
			nil, http.StatusOK, &bypassResp)
		require.NoError(t, bypassResp.Err)

		// Consume the first bypass
		bypassedAt, err := s.ds.ConditionalAccessConsumeBypass(ctx, host.ID)
		require.NoError(t, err)
		require.NotNil(t, bypassedAt)

		// Call bypass again - should work (creates a new bypass)
		bypassResp = bypassConditionalAccessResponse{}
		s.DoJSON("POST", fmt.Sprintf("/api/v1/fleet/device/%s/bypass_conditional_access", token),
			nil, http.StatusOK, &bypassResp)
		require.NoError(t, bypassResp.Err)

		// Verify the new bypass was recorded
		bypassedAt, err = s.ds.ConditionalAccessConsumeBypass(ctx, host.ID)
		require.NoError(t, err)
		require.NotNil(t, bypassedAt, "new bypass should have been recorded")
	})

	t.Run("bypass fails when disabled", func(t *testing.T) {
		// Create a unique host for this subtest
		token := fmt.Sprintf("bypass-disabled-%s", uuid.New().String())
		_ = createHostAndDeviceToken(t, s.ds, token)

		// Disable bypass via app config
		var acResp appConfigResponse
		s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
			"conditional_access": {
				"bypass_disabled": true
			}
		}`), http.StatusOK, &acResp)

		t.Cleanup(func() {
			// Re-enable bypass for other tests
			s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
				"conditional_access": {
					"bypass_disabled": false
				}
			}`), http.StatusOK, &acResp)
		})

		// Verify bypass is now disabled
		acResp = appConfigResponse{}
		s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
		require.True(t, acResp.ConditionalAccess.BypassDisabled.Valid)
		require.True(t, acResp.ConditionalAccess.BypassDisabled.Value)

		// Bypass should fail when bypass is disabled (403 Forbidden)
		var bypassResp bypassConditionalAccessResponse
		s.DoJSON("POST", fmt.Sprintf("/api/v1/fleet/device/%s/bypass_conditional_access", token),
			nil, http.StatusForbidden, &bypassResp)
	})

	t.Run("bypass succeeds after re-enabling", func(t *testing.T) {
		// Create a unique host for this subtest
		token := fmt.Sprintf("bypass-reenable-%s", uuid.New().String())
		host := createHostAndDeviceToken(t, s.ds, token)

		t.Cleanup(func() {
			_, _ = s.ds.ConditionalAccessConsumeBypass(ctx, host.ID)
			// Ensure bypass is enabled for other tests
			var acResp appConfigResponse
			s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
				"conditional_access": {
					"bypass_disabled": false
				}
			}`), http.StatusOK, &acResp)
		})

		// Disable bypass
		var acResp appConfigResponse
		s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
			"conditional_access": {
				"bypass_disabled": true
			}
		}`), http.StatusOK, &acResp)

		// Verify it's disabled
		var bypassResp bypassConditionalAccessResponse
		s.DoJSON("POST", fmt.Sprintf("/api/v1/fleet/device/%s/bypass_conditional_access", token),
			nil, http.StatusForbidden, &bypassResp)

		// Re-enable bypass
		s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
			"conditional_access": {
				"bypass_disabled": false
			}
		}`), http.StatusOK, &acResp)

		// Bypass should succeed after re-enabling
		bypassResp = bypassConditionalAccessResponse{}
		s.DoJSON("POST", fmt.Sprintf("/api/v1/fleet/device/%s/bypass_conditional_access", token),
			nil, http.StatusOK, &bypassResp)
		require.NoError(t, bypassResp.Err)

		// Verify the bypass was recorded
		bypassedAt, err := s.ds.ConditionalAccessConsumeBypass(ctx, host.ID)
		require.NoError(t, err)
		require.NotNil(t, bypassedAt, "bypass should have been recorded after re-enabling")
	})

	t.Run("toggling bypass_disabled clears all bypasses", func(t *testing.T) {
		// Set up Okta configuration (required for bypass toggle detection)
		var acResp appConfigResponse
		s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(fmt.Sprintf(`{
			"conditional_access": {
				"okta_idp_id": "https://www.okta.com/saml2/service-provider/test",
				"okta_assertion_consumer_service_url": "https://dev-test.okta.com/sso/saml2/test",
				"okta_audience_uri": "https://www.okta.com/saml2/service-provider/test",
				"okta_certificate": %q,
				"bypass_disabled": false
			}
		}`, validCert)), http.StatusOK, &acResp)

		// Create two hosts with unique tokens
		token1 := fmt.Sprintf("bypass-clear-1-%s", uuid.New().String())
		token2 := fmt.Sprintf("bypass-clear-2-%s", uuid.New().String())
		host1 := createHostAndDeviceToken(t, s.ds, token1)
		host2, err := s.ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now().Add(-1 * time.Minute),
			OsqueryHostID:   new(token2),
			NodeKey:         new(token2),
			UUID:            uuid.New().String(),
			Hostname:        fmt.Sprintf("%s.local", token2),
			HardwareSerial:  uuid.New().String(),
			Platform:        "darwin",
		})
		require.NoError(t, err)
		createDeviceTokenForHost(t, s.ds, host2.ID, token2)

		// Create bypass records for both hosts
		var bypassResp bypassConditionalAccessResponse
		s.DoJSON("POST", fmt.Sprintf("/api/v1/fleet/device/%s/bypass_conditional_access", token1),
			nil, http.StatusOK, &bypassResp)
		s.DoJSON("POST", fmt.Sprintf("/api/v1/fleet/device/%s/bypass_conditional_access", token2),
			nil, http.StatusOK, &bypassResp)

		// Verify both bypasses exist by checking the count directly
		var count int
		mysqltest.ExecAdhocSQL(t, s.ds, func(db sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, db, &count, "SELECT COUNT(*) FROM host_conditional_access WHERE host_id IN (?, ?)", host1.ID, host2.ID)
		})
		require.GreaterOrEqual(t, count, 2, "at least both bypass records should exist")

		// Toggle bypass_disabled to true - this should clear all bypasses
		s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
			"conditional_access": {
				"bypass_disabled": true
			}
		}`), http.StatusOK, &acResp)

		// Verify all bypasses were cleared
		mysqltest.ExecAdhocSQL(t, s.ds, func(db sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, db, &count, "SELECT COUNT(*) FROM host_conditional_access WHERE host_id IN (?, ?)", host1.ID, host2.ID)
		})
		require.Equal(t, 0, count, "all bypass records should be cleared when bypass_disabled is toggled")

		// Toggle back to false - should also clear any bypasses (though there are none)
		s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
			"conditional_access": {
				"bypass_disabled": false
			}
		}`), http.StatusOK, &acResp)
	})

	t.Run("ConditionalAccessBypassedAt does not consume bypass", func(t *testing.T) {
		token := fmt.Sprintf("bypassed-at-%s", uuid.New().String())
		host := createHostAndDeviceToken(t, s.ds, token)

		bypassedAtBefore, err := s.ds.ConditionalAccessBypassedAt(ctx, host.ID)
		require.NoError(t, err)
		require.Nil(t, bypassedAtBefore)

		var bypassResp bypassConditionalAccessResponse
		s.DoJSON("POST", fmt.Sprintf("/api/v1/fleet/device/%s/bypass_conditional_access", token),
			nil, http.StatusOK, &bypassResp)
		require.NoError(t, bypassResp.Err)

		bypassedAtAfter, err := s.ds.ConditionalAccessBypassedAt(ctx, host.ID)
		require.NoError(t, err)
		require.NotNil(t, bypassedAtAfter)

		bypassedAtAgain, err := s.ds.ConditionalAccessBypassedAt(ctx, host.ID)
		require.NoError(t, err)
		require.NotNil(t, bypassedAtAgain)
		require.Equal(t, *bypassedAtAfter, *bypassedAtAgain)

		consumedBypass, err := s.ds.ConditionalAccessConsumeBypass(ctx, host.ID)
		require.NoError(t, err)
		require.NotNil(t, consumedBypass)
		require.Equal(t, *bypassedAtAfter, *consumedBypass)

		bypassedAtAfterConsume, err := s.ds.ConditionalAccessBypassedAt(ctx, host.ID)
		require.NoError(t, err)
		require.Nil(t, bypassedAtAfterConsume)
	})

	t.Run("device host endpoint returns correct bypass state", func(t *testing.T) {
		token := fmt.Sprintf("device-endpoint-bypass-%s", uuid.New().String())
		host := createHostAndDeviceToken(t, s.ds, token)

		getDeviceHostResp := getDeviceHostResponse{}
		res := s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token, nil, http.StatusOK)
		err := json.NewDecoder(res.Body).Decode(&getDeviceHostResp)
		require.NoError(t, err)
		require.NoError(t, res.Body.Close())
		require.NoError(t, getDeviceHostResp.Err)
		require.Equal(t, host.ID, getDeviceHostResp.Host.ID)
		require.False(t, getDeviceHostResp.Host.ConditionalAccessBypassed)

		var bypassResp bypassConditionalAccessResponse
		s.DoJSON("POST", fmt.Sprintf("/api/v1/fleet/device/%s/bypass_conditional_access", token),
			nil, http.StatusOK, &bypassResp)
		require.NoError(t, bypassResp.Err)

		getDeviceHostResp = getDeviceHostResponse{}
		res = s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token, nil, http.StatusOK)
		err = json.NewDecoder(res.Body).Decode(&getDeviceHostResp)
		require.NoError(t, err)
		require.NoError(t, res.Body.Close())
		require.NoError(t, getDeviceHostResp.Err)
		require.True(t, getDeviceHostResp.Host.ConditionalAccessBypassed)

		_, err = s.ds.ConditionalAccessConsumeBypass(ctx, host.ID)
		require.NoError(t, err)

		getDeviceHostResp = getDeviceHostResponse{}
		res = s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token, nil, http.StatusOK)
		err = json.NewDecoder(res.Body).Decode(&getDeviceHostResp)
		require.NoError(t, err)
		require.NoError(t, res.Body.Close())
		require.NoError(t, getDeviceHostResp.Err)
		require.False(t, getDeviceHostResp.Host.ConditionalAccessBypassed)
	})

	t.Run("bypass fails when host has failing critical policy", func(t *testing.T) {
		token := fmt.Sprintf("bypass-critical-%s", uuid.New().String())
		host := createHostAndDeviceToken(t, s.ds, token)

		// Assign host to a team
		team, err := s.ds.NewTeam(ctx, &fleet.Team{Name: fmt.Sprintf("ca-blocking-team-%s", uuid.New().String())})
		require.NoError(t, err)
		require.NoError(t, s.ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host.ID})))

		adminUser := s.users["admin1@example.com"]
		policy, err := s.ds.NewTeamPolicy(ctx, team.ID, &adminUser.ID, fleet.PolicyPayload{
			Name:                     fmt.Sprintf("ca-critical-%s", uuid.New().String()),
			Query:                    "select 1;",
			Critical:                 true,
			ConditionalAccessEnabled: true,
		})
		require.NoError(t, err)

		// Record a failing result for this policy on the host
		_, err = s.ds.RecordPolicyQueryExecutions(ctx, host, map[uint]*bool{policy.ID: new(false)}, time.Now(), false, nil)
		require.NoError(t, err)

		// Bypass should fail with 400 Bad Request
		var bypassResp bypassConditionalAccessResponse
		s.DoJSON("POST", fmt.Sprintf("/api/v1/fleet/device/%s/bypass_conditional_access", token),
			nil, http.StatusBadRequest, &bypassResp)

		// Verify no bypass row was created
		bypassedAt, err := s.ds.ConditionalAccessBypassedAt(ctx, host.ID)
		require.NoError(t, err)
		require.Nil(t, bypassedAt)
	})

	t.Run("bypass allowed when only non-CA critical policy is failing", func(t *testing.T) {
		token := fmt.Sprintf("bypass-non-ca-%s", uuid.New().String())
		host := createHostAndDeviceToken(t, s.ds, token)

		// Assign host to a team
		team, err := s.ds.NewTeam(ctx, &fleet.Team{Name: fmt.Sprintf("non-ca-team-%s", uuid.New().String())})
		require.NoError(t, err)
		require.NoError(t, s.ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host.ID})))

		adminUser := s.users["admin1@example.com"]

		// CA policy — passing
		caPolicy, err := s.ds.NewTeamPolicy(ctx, team.ID, &adminUser.ID, fleet.PolicyPayload{
			Name:                     fmt.Sprintf("ca-policy-%s", uuid.New().String()),
			Query:                    "select 1;",
			Critical:                 true,
			ConditionalAccessEnabled: true,
		})
		require.NoError(t, err)

		// Non-CA critical policy — failing
		nonCAPolicy, err := s.ds.NewTeamPolicy(ctx, team.ID, &adminUser.ID, fleet.PolicyPayload{
			Name:     fmt.Sprintf("non-ca-policy-%s", uuid.New().String()),
			Query:    "select 1;",
			Critical: true,
		})
		require.NoError(t, err)

		_, err = s.ds.RecordPolicyQueryExecutions(ctx, host, map[uint]*bool{
			caPolicy.ID:    new(true),  // passing
			nonCAPolicy.ID: new(false), // failing
		}, time.Now(), false, nil)
		require.NoError(t, err)

		// Bypass must succeed: the only failing policy is not CA-enabled
		var bypassResp bypassConditionalAccessResponse
		s.DoJSON("POST", fmt.Sprintf("/api/v1/fleet/device/%s/bypass_conditional_access", token),
			nil, http.StatusOK, &bypassResp)
		require.NoError(t, bypassResp.Err)

		bypassedAt, err := s.ds.ConditionalAccessConsumeBypass(ctx, host.ID)
		require.NoError(t, err)
		require.NotNil(t, bypassedAt)
	})
}

func (s *integrationEnterpriseTestSuite) TestConditionalAccessPlatformValidation() {
	t := s.T()

	team1, err := s.ds.NewTeam(context.Background(), &fleet.Team{
		Name:        "team_ca_platform_" + t.Name(),
		Description: "desc",
	})
	require.NoError(t, err)

	//
	// 1. Create team policy — invalid platforms
	//

	// conditional_access_enabled=true with platform="linux" should fail
	res := s.Do("POST", "/api/latest/fleet/policies", map[string]any{
		"fleet_id":        team1.ID,
		"name":            "ca-linux",
		"query":           "SELECT 1;",
		"platform":        "linux",
		"automation_type": "conditional_access",
	}, http.StatusBadRequest)
	errMsg := extractServerErrorText(res.Body)
	require.Contains(t, errMsg, `"conditional_access_enabled" is only valid on "darwin" and "windows" policies`)
	res.Body.Close()

	// conditional_access_enabled=true with empty platform (all platforms) should fail
	res = s.Do("POST", "/api/latest/fleet/policies", map[string]any{
		"fleet_id":        team1.ID,
		"name":            "ca-all-platforms",
		"query":           "SELECT 1;",
		"platform":        "",
		"automation_type": "conditional_access",
	}, http.StatusBadRequest)
	errMsg = extractServerErrorText(res.Body)
	require.Contains(t, errMsg, `"conditional_access_enabled" is only valid on "darwin" and "windows" policies`)
	res.Body.Close()

	// conditional_access_enabled=true with platform="darwin" should succeed
	var pr fleet.CreatePolicyResponse
	s.DoJSON("POST", "/api/latest/fleet/policies", fleet.CreatePolicyRequest{
		TeamID:         new(team1.ID),
		Name:           "ca-darwin",
		Query:          "SELECT 1;",
		Platform:       "darwin",
		AutomationType: new(fleet.PolicyAutomationConditionalAccess),
	}, http.StatusOK, &pr)
	darwinPolicyID := pr.Policy.ID

	// conditional_access_enabled=true with platform="windows" should succeed
	pr = fleet.CreatePolicyResponse{}
	s.DoJSON("POST", "/api/latest/fleet/policies", fleet.CreatePolicyRequest{
		TeamID:         new(team1.ID),
		Name:           "ca-windows",
		Query:          "SELECT 2;",
		Platform:       "windows",
		AutomationType: new(fleet.PolicyAutomationConditionalAccess),
	}, http.StatusOK, &pr)
	windowsPolicyID := pr.Policy.ID

	// conditional_access_enabled=true with platform="darwin,windows" should succeed
	pr = fleet.CreatePolicyResponse{}
	s.DoJSON("POST", "/api/latest/fleet/policies", fleet.CreatePolicyRequest{
		TeamID:         new(team1.ID),
		Name:           "ca-darwin-windows",
		Query:          "SELECT 3;",
		Platform:       "darwin,windows",
		AutomationType: new(fleet.PolicyAutomationConditionalAccess),
	}, http.StatusOK, &pr)

	// conditional_access_enabled=false with platform="linux" should succeed (no restriction when disabled)
	pr = fleet.CreatePolicyResponse{}
	s.DoJSON("POST", "/api/latest/fleet/policies", fleet.CreatePolicyRequest{
		TeamID:   new(team1.ID),
		Name:     "no-ca-linux",
		Query:    "SELECT 4;",
		Platform: "linux",
	}, http.StatusOK, &pr)
	linuxPolicyID := pr.Policy.ID

	//
	// 2. Modify team policy — platform validation on update
	//

	// Modify a darwin policy to enable conditional_access_enabled — should succeed (already darwin)
	patchResp := &fleet.ModifyPolicyResponse{}
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/policies/%d", darwinPolicyID), fleet.ModifyPolicyRequest{
		AutomationType: optjson.Any[fleet.PolicyAutomation]{Set: true, Valid: true, Value: fleet.PolicyAutomationConditionalAccess},
	}, http.StatusOK, patchResp)

	// Modify a linux policy to enable conditional_access_enabled — should fail
	res = s.Do("PATCH", fmt.Sprintf("/api/latest/fleet/policies/%d", linuxPolicyID), map[string]any{
		"automation_type": "conditional_access",
	}, http.StatusBadRequest)
	errMsg = extractServerErrorText(res.Body)
	require.Contains(t, errMsg, `"conditional_access_enabled" is only valid on "darwin" and "windows" policies`)
	res.Body.Close()

	// Modify a darwin conditional_access policy to change platform to linux — should fail
	res = s.Do("PATCH", fmt.Sprintf("/api/latest/fleet/policies/%d", darwinPolicyID), map[string]any{
		"platform": "linux",
	}, http.StatusBadRequest)
	errMsg = extractServerErrorText(res.Body)
	require.Contains(t, errMsg, `"conditional_access_enabled" is only valid on "darwin" and "windows" policies`)
	res.Body.Close()

	// Modify a windows conditional_access policy to change platform to darwin — should succeed
	patchResp = &fleet.ModifyPolicyResponse{}
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/policies/%d", windowsPolicyID), fleet.ModifyPolicyRequest{
		Platform: new("darwin"),
	}, http.StatusOK, patchResp)

	//
	// 3. Modify global policy — conditional_access_enabled not allowed
	//

	// Create a global policy
	createGlobal := &fleet.CreatePolicyResponse{}
	s.DoJSON("POST", "/api/latest/fleet/policies", &fleet.CreatePolicyRequest{
		Name:     "global-policy-ca-test",
		Query:    "SELECT 1;",
		Platform: "darwin",
	}, http.StatusOK, createGlobal)
	globalPolicyID := createGlobal.Policy.ID

	// Try to enable conditional_access_enabled on a global policy — should fail
	res = s.Do("PATCH", fmt.Sprintf("/api/latest/fleet/policies/%d", globalPolicyID), map[string]any{
		"automation_type": "conditional_access",
	}, http.StatusBadRequest)
	errMsg = extractServerErrorText(res.Body)
	require.Contains(t, errMsg, fmt.Sprintf(`%q policies can only have automation_type %q`, fleet.DisplayNameAllTeams, fleet.PolicyAutomationWebhookOrTicket))
	res.Body.Close()

	//
	// 4. Apply policy specs — platform validation
	//

	// Team spec with conditional_access_enabled=true and platform="linux" should fail
	applyResp := fleet.ApplyPolicySpecsResponse{}
	res = s.Do("POST", "/api/latest/fleet/spec/policies", fleet.ApplyPolicySpecsRequest{
		Specs: []*fleet.PolicySpec{
			{
				Name:                     "spec-ca-linux",
				Query:                    "SELECT 1;",
				Team:                     team1.Name,
				Platform:                 "linux",
				ConditionalAccessEnabled: true,
				Type:                     fleet.PolicyTypeDynamic,
			},
		},
	}, http.StatusBadRequest)
	errMsg = extractServerErrorText(res.Body)
	require.Contains(t, errMsg, `"conditional_access_enabled" is only valid on "darwin" and "windows" policies`)
	res.Body.Close()

	// Global spec (no team) with conditional_access_enabled=true should fail
	res = s.Do("POST", "/api/latest/fleet/spec/policies", fleet.ApplyPolicySpecsRequest{
		Specs: []*fleet.PolicySpec{
			{
				Name:                     "spec-ca-global",
				Query:                    "SELECT 1;",
				Platform:                 "darwin",
				ConditionalAccessEnabled: true,
				Type:                     fleet.PolicyTypeDynamic,
			},
		},
	}, http.StatusBadRequest)
	errMsg = extractServerErrorText(res.Body)
	require.Contains(t, errMsg, `"All fleets" policy cannot have conditional_access_enabled set`)
	res.Body.Close()

	// Team spec with conditional_access_enabled=true and platform="darwin" should succeed
	s.DoJSON("POST", "/api/latest/fleet/spec/policies", fleet.ApplyPolicySpecsRequest{
		Specs: []*fleet.PolicySpec{
			{
				Name:                     "spec-ca-darwin",
				Query:                    "SELECT 1;",
				Team:                     team1.Name,
				Platform:                 "darwin",
				ConditionalAccessEnabled: true,
				Type:                     fleet.PolicyTypeDynamic,
			},
		},
	}, http.StatusOK, &applyResp)

	// Team spec with conditional_access_enabled=true and platform="windows" should succeed
	s.DoJSON("POST", "/api/latest/fleet/spec/policies", fleet.ApplyPolicySpecsRequest{
		Specs: []*fleet.PolicySpec{
			{
				Name:                     "spec-ca-windows",
				Query:                    "SELECT 2;",
				Team:                     team1.Name,
				Platform:                 "windows",
				ConditionalAccessEnabled: true,
				Type:                     fleet.PolicyTypeDynamic,
			},
		},
	}, http.StatusOK, &applyResp)
}

func (s *integrationEnterpriseTestSuite) TestConditionalAccessMicrosoftEntraDeviceToken() {
	t := s.T()
	ctx := t.Context()
	signer := newTestEntraSigner(t)

	mockedConditionalAccessMicrosoftProxyInstance.createResponse = &conditional_access_microsoft_proxy.CreateResponse{
		TenantID: testEntraTenantID,
		Secret:   testConditionalAccessProxySecret,
	}
	mockedConditionalAccessMicrosoftProxyInstance.getResponse = &conditional_access_microsoft_proxy.GetResponse{
		TenantID:  testEntraTenantID,
		SetupDone: true,
	}
	var r conditionalAccessMicrosoftCreateResponse
	s.DoJSON("POST", "/api/latest/fleet/conditional-access/microsoft", conditionalAccessMicrosoftCreateRequest{
		MicrosoftTenantID: testEntraTenantID,
	}, http.StatusOK, &r)
	var c conditionalAccessMicrosoftConfirmResponse
	s.DoJSON("POST", "/api/latest/fleet/conditional-access/microsoft/confirm", conditionalAccessMicrosoftConfirmRequest{}, http.StatusOK, &c)
	require.True(t, c.ConfigurationCompleted)

	team, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name()})
	require.NoError(t, err)
	var tmResp teamResponse
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d", team.ID), map[string]any{
		"integrations": map[string]any{"conditional_access_enabled": true},
	}, http.StatusOK, &tmResp)

	newHost := func(name, platform string) *fleet.Host {
		h, err := s.ds.NewHost(ctx, &fleet.Host{
			DetailUpdatedAt: time.Now(),
			LabelUpdatedAt:  time.Now(),
			PolicyUpdatedAt: time.Now(),
			SeenTime:        time.Now(),
			OsqueryHostID:   new(t.Name() + name),
			NodeKey:         new(t.Name() + name),
			UUID:            uuid.New().String(),
			Hostname:        name + ".local",
			Platform:        platform,
			TeamID:          &team.ID,
		})
		require.NoError(t, err)
		orbitKey := setOrbitEnrollment(t, h, s.ds)
		h.OrbitNodeKey = &orbitKey
		return h
	}
	mac1 := newHost("mac1", "darwin")
	mac2 := newHost("mac2", "darwin")
	win := newHost("win", "windows")

	postToken := func(h *fleet.Host, claims jwt.MapClaims, expectedStatus int) {
		var resp fleet.OrbitPostEntraDeviceTokenResponse
		s.DoJSON("POST", "/api/fleet/orbit/entra_device_token", fleet.OrbitPostEntraDeviceTokenRequest{
			OrbitNodeKey: *h.OrbitNodeKey,
			IDToken:      signer.sign(t, claims),
		}, expectedStatus, &resp)
	}
	assertDeviceID := func(h *fleet.Host, deviceID string) {
		status, err := s.ds.LoadHostConditionalAccessStatus(ctx, h.ID)
		if deviceID == "" {
			require.True(t, fleet.IsNotFound(err), err)
			return
		}
		require.NoError(t, err)
		require.Equal(t, deviceID, status.DeviceID)
	}

	// mac2 reporting a token minted with mac1's nonce (e.g. relayed from mac1) is rejected.
	mac1Nonce := entraDeviceNonce(testConditionalAccessProxySecret, mac1.UUID)
	postToken(mac2, testEntraDeviceTokenClaims(testEntraTenantID, testEntraClientID, testEntraDeviceID, "user@example.com", mac1Nonce, time.Now()), http.StatusBadRequest)
	assertDeviceID(mac2, "")

	// Only macOS and Windows hosts are asked for a token, and only their tokens are accepted.
	linux := newHost("linux", "ubuntu")
	require.Nil(t, s.reportEntraDeviceToken(signer, linux, uuid.NewString(), "", http.StatusBadRequest))
	assertDeviceID(linux, "")

	// Results for the certificate detail query Fleet used to send Windows hosts are ignored.
	var distributedResp submitDistributedQueryResultsResponse
	s.DoJSON("POST", "/api/osquery/distributed/write", genDistributedReqWithEntraIDDetailsForWindows(win, testEntraDeviceID3), http.StatusOK, &distributedResp)
	assertDeviceID(win, "")

	// Tokens for another tenant or app, or too old, are rejected.
	postToken(mac1, testEntraDeviceTokenClaims(otherTestEntraTenantID, testEntraClientID, testEntraDeviceID, "user@example.com", mac1Nonce, time.Now()), http.StatusBadRequest)
	postToken(mac1, testEntraDeviceTokenClaims(testEntraTenantID, "00000003-0000-0000-c000-000000000000", testEntraDeviceID, "user@example.com", mac1Nonce, time.Now()), http.StatusBadRequest)
	postToken(mac1, testEntraDeviceTokenClaims(testEntraTenantID, testEntraClientID, testEntraDeviceID, "user@example.com", mac1Nonce, time.Now().Add(-2*time.Hour)), http.StatusBadRequest)
	assertDeviceID(mac1, "")

	assertRefetchRequested := func(h *fleet.Host, want bool) {
		hl, err := s.ds.HostLite(ctx, h.ID)
		require.NoError(t, err)
		require.Equal(t, want, hl.RefetchRequested)
	}
	require.NoError(t, s.ds.UpdateHostRefetchRequested(ctx, mac1.ID, false))

	// A valid token is stored, and a refetch is requested so policy results send compliance to Intune.
	require.NotNil(t, s.reportEntraDeviceToken(signer, mac1, testEntraDeviceID, "user@example.com", http.StatusOK))
	status, err := s.ds.LoadHostConditionalAccessStatus(ctx, mac1.ID)
	require.NoError(t, err)
	require.Equal(t, testEntraDeviceID, status.DeviceID)
	require.Equal(t, "user@example.com", status.UserPrincipalName)
	assertRefetchRequested(mac1, true)

	// Reporting the same device ID and user again doesn't request another refetch.
	require.NoError(t, s.ds.UpdateHostRefetchRequested(ctx, mac1.ID, false))
	require.NotNil(t, s.reportEntraDeviceToken(signer, mac1, testEntraDeviceID, "user@example.com", http.StatusOK))
	assertRefetchRequested(mac1, false)

	// A different user on the device does.
	require.NotNil(t, s.reportEntraDeviceToken(signer, mac1, testEntraDeviceID, "user2@example.com", http.StatusOK))
	assertRefetchRequested(mac1, true)

	// So does a different device ID for the same user (e.g. the device registered again).
	require.NoError(t, s.ds.UpdateHostRefetchRequested(ctx, mac1.ID, false))
	require.NotNil(t, s.reportEntraDeviceToken(signer, mac1, testEntraDeviceID2, "user2@example.com", http.StatusOK))
	assertDeviceID(mac1, testEntraDeviceID2)
	assertRefetchRequested(mac1, true)

	// A device ID belongs to one host: another host's verified token for it is rejected.
	postToken(mac2, testEntraDeviceTokenClaims(testEntraTenantID, testEntraClientID, testEntraDeviceID2, "user2@example.com",
		entraDeviceNonce(testConditionalAccessProxySecret, mac2.UUID), time.Now()), http.StatusConflict)
	assertDeviceID(mac2, "")

	// Windows hosts report their device ID the same way. Fleet doesn't send Entra a user for Windows
	// hosts, so the token's isn't stored.
	require.NotNil(t, s.reportEntraDeviceToken(signer, win, testEntraDeviceID3, "user3@example.com", http.StatusOK))
	status, err = s.ds.LoadHostConditionalAccessStatus(ctx, win.ID)
	require.NoError(t, err)
	require.Equal(t, testEntraDeviceID3, status.DeviceID)
	require.Empty(t, status.UserPrincipalName)

	// A Windows host in another fleet can't claim mac1's device ID either, so its passing policy
	// results don't update mac1's device in Entra.
	teamB, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name() + "-b"})
	require.NoError(t, err)
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d", teamB.ID), map[string]any{
		"integrations": map[string]any{"conditional_access_enabled": true},
	}, http.StatusOK, &tmResp)
	var pr fleet.CreatePolicyResponse
	s.DoJSON("POST", "/api/latest/fleet/policies", fleet.CreatePolicyRequest{
		TeamID:         new(teamB.ID),
		Query:          "SELECT 1;",
		Name:           t.Name() + " compliance check",
		Platform:       "windows",
		AutomationType: new(fleet.PolicyAutomationConditionalAccess),
	}, http.StatusOK, &pr)
	winB := newHost("winB", "windows")
	require.NoError(t, s.ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&teamB.ID, []uint{winB.ID})))

	var sentMu sync.Mutex
	var sentDeviceIDs []string
	mockedConditionalAccessMicrosoftProxyInstance.setComplianceStatusFunc = func(
		ctx context.Context, tenantID, secret, deviceID, userPrincipalName string, mdmEnrolled bool,
		deviceName, osName, osVersion, deviceType string, compliant bool, lastCheckInTime time.Time,
	) (*conditional_access_microsoft_proxy.SetComplianceStatusResponse, error) {
		sentMu.Lock()
		defer sentMu.Unlock()
		sentDeviceIDs = append(sentDeviceIDs, deviceID)
		return &conditional_access_microsoft_proxy.SetComplianceStatusResponse{MessageID: "messageID"}, nil
	}

	postToken(winB, testEntraDeviceTokenClaims(testEntraTenantID, testEntraClientID, testEntraDeviceID2, "",
		entraDeviceNonce(testConditionalAccessProxySecret, winB.UUID), time.Now()), http.StatusConflict)
	assertDeviceID(winB, "")
	assertDeviceID(mac1, testEntraDeviceID2)
	s.DoJSON("POST", "/api/osquery/distributed/write", genDistributedReqWithPolicyResults(winB, map[uint]*bool{pr.Policy.ID: new(true)}), http.StatusOK, &distributedResp)
	require.Never(t, func() bool {
		sentMu.Lock()
		defer sentMu.Unlock()
		return slices.Contains(sentDeviceIDs, testEntraDeviceID2)
	}, time.Second, 50*time.Millisecond)

	// Disabling the feature stops the request and the ingestion.
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d", team.ID), map[string]any{
		"integrations": map[string]any{"conditional_access_enabled": false},
	}, http.StatusOK, &tmResp)
	require.Nil(t, s.reportEntraDeviceToken(signer, mac2, testEntraDeviceID2, "user2@example.com", http.StatusBadRequest))
	require.Nil(t, s.reportEntraDeviceToken(signer, win, uuid.NewString(), "", http.StatusBadRequest))
	assertDeviceID(mac2, "")
	assertDeviceID(win, testEntraDeviceID3)
}

// newGoogleCATestKey returns a service account key JSON with a fresh RSA key.
func newGoogleCATestKey(t *testing.T, clientEmail string) string {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	require.NoError(t, err)
	b, err := json.Marshal(map[string]string{
		"type":         "service_account",
		"client_email": clientEmail,
		"private_key":  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
	})
	require.NoError(t, err)
	return string(b)
}

// googleCATest holds the setup shared by the Google conditional access tests.
type googleCATest struct {
	s      *integrationEnterpriseTestSuite
	t      *testing.T
	client *mockedGoogleConditionalAccessClient
}

func (s *integrationEnterpriseTestSuite) newGoogleCATest() *googleCATest {
	t := s.T()
	g := &googleCATest{s: s, t: t, client: mockedGoogleConditionalAccessClientInstance}
	g.client.reset()
	t.Cleanup(func() {
		// t.Context() is already canceled when cleanup runs.
		ctx := context.Background()
		g.client.reset()
		s.token = s.getTestAdminToken()
		appCfg, err := s.ds.AppConfig(ctx)
		require.NoError(t, err)
		appCfg.Integrations.GoogleConditionalAccess = nil
		require.NoError(t, s.ds.SaveAppConfig(ctx, appCfg))
		g.deleteRows(ctx)
		require.NoError(t, s.ds.DeleteMDMConfigAssetsByName(ctx, []fleet.MDMAssetName{fleet.MDMAssetGoogleConditionalAccessServiceAccountKey}))
		g.client.reset()
	})
	return g
}

// deleteRows deletes the integration row and every device row.
func (g *googleCATest) deleteRows(ctx context.Context) {
	mysqltest.ExecAdhocSQL(g.t, g.s.ds, func(q sqlx.ExtContext) error {
		for _, stmt := range []string{
			`DELETE FROM google_conditional_access_devices`,
			`DELETE FROM google_conditional_access_integrations`,
		} {
			if _, err := q.ExecContext(ctx, stmt); err != nil {
				return err
			}
		}
		return nil
	})
}

func (g *googleCATest) connect(customerID, adminEmail, key string, wantStatus int) googleConditionalAccessResponse {
	var resp googleConditionalAccessResponse
	g.s.DoJSON("POST", "/api/latest/fleet/conditional_access/google", connectGoogleConditionalAccessRequest{
		CustomerID:        customerID,
		AdminEmail:        adminEmail,
		ServiceAccountKey: json.RawMessage(key),
	}, wantStatus, &resp)
	return resp
}

func (g *googleCATest) update(body string, wantStatus int) googleConditionalAccessResponse {
	var resp googleConditionalAccessResponse
	g.s.DoJSON("PATCH", "/api/latest/fleet/conditional_access/google", json.RawMessage(body), wantStatus, &resp)
	return resp
}

func (g *googleCATest) status() googleConditionalAccessResponse {
	var resp googleConditionalAccessResponse
	g.s.DoJSON("GET", "/api/latest/fleet/conditional_access/google", nil, http.StatusOK, &resp)
	return resp
}

func (g *googleCATest) getConfig() appConfigResponse {
	var resp appConfigResponse
	g.s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &resp)
	return resp
}

func (g *googleCATest) storedKey() []byte {
	assets, err := g.s.ds.GetAllMDMConfigAssetsByName(g.t.Context(), []fleet.MDMAssetName{fleet.MDMAssetGoogleConditionalAccessServiceAccountKey}, nil)
	if fleet.IsNotFound(err) {
		return nil
	}
	require.NoError(g.t, err)
	return assets[fleet.MDMAssetGoogleConditionalAccessServiceAccountKey].Value
}

func (g *googleCATest) requireCalls(wantChecks, wantCreates, wantDeletes []string) {
	checks, registers, deregisters, _ := g.client.calls()
	require.Equal(g.t, wantChecks, checks, "delegation checks")
	require.Equal(g.t, wantCreates, registers, "fleetdm.com registrations")
	require.Equal(g.t, wantDeletes, deregisters, "fleetdm.com deregistrations")
}

func (g *googleCATest) addedCount() int {
	return g.s.countActivitiesOfType(fleet.ActivityTypeAddedConditionalAccessIntegrationGoogle{}.ActivityName())
}

func (g *googleCATest) deletedCount() int {
	return g.s.countActivitiesOfType(fleet.ActivityTypeDeletedConditionalAccessIntegrationGoogle{}.ActivityName())
}

func (g *googleCATest) editedCount() int {
	return g.s.countActivitiesOfType(fleet.ActivityTypeEditedConditionalAccessIntegrationGoogle{}.ActivityName())
}

func (s *integrationEnterpriseTestSuite) TestConditionalAccessGoogle() {
	t := s.T()
	ctx := t.Context()
	g := s.newGoogleCATest()
	key := newGoogleCATestKey(t, "sa@example.iam.gserviceaccount.com")
	otherKey := newGoogleCATestKey(t, "sa2@example.iam.gserviceaccount.com")

	// Nothing configured yet.
	st := g.status()
	require.Empty(t, st.CustomerID)
	require.Equal(t, fleet.ConditionalAccessGoogleStatus{}, st.ConditionalAccessGoogleStatus)
	s.DoJSON("DELETE", "/api/latest/fleet/conditional_access/google", nil, http.StatusBadRequest, &deleteGoogleConditionalAccessResponse{})

	// Invalid input is a 422 on the field (the validator has its own unit tests).
	res := s.Do("POST", "/api/latest/fleet/conditional_access/google", connectGoogleConditionalAccessRequest{
		CustomerID: "C02cajzvg", AdminEmail: "admin@example.com",
	}, http.StatusUnprocessableEntity)
	name, _ := extractServerErrorNameReason(res.Body)
	require.Equal(t, "service_account_key", name)
	g.requireCalls(nil, nil, nil)

	// Both writes are authorized: global admins and gitops only (the policy has its own test).
	maintainer := &fleet.User{Name: "GCA maintainer", Email: "gca-maintainer@example.com", GlobalRole: new(fleet.RoleMaintainer)}
	require.NoError(t, maintainer.SetPassword(test.GoodPassword, 10, 10))
	_, err := s.ds.NewUser(ctx, maintainer)
	require.NoError(t, err)
	s.setTokenForTest(t, maintainer.Email, test.GoodPassword)
	g.connect("C02cajzvg", "admin@example.com", key, http.StatusForbidden)
	s.DoJSON("DELETE", "/api/latest/fleet/conditional_access/google", nil, http.StatusForbidden, &deleteGoogleConditionalAccessResponse{})
	s.token = s.getTestAdminToken()
	g.requireCalls(nil, nil, nil)

	// A failed delegation check (e.g. a wrong customer ID) stores nothing.
	addedBefore, deletedBefore, editedBefore := g.addedCount(), g.deletedCount(), g.editedCount()
	g.client.checkErr = errors.New("Not Authorized to access this resource/api")
	res = s.Do("POST", "/api/latest/fleet/conditional_access/google", connectGoogleConditionalAccessRequest{
		CustomerID: "C02cajzvg", AdminEmail: "admin@example.com", ServiceAccountKey: json.RawMessage(key),
	}, http.StatusUnprocessableEntity)
	require.Contains(t, extractServerErrorText(res.Body), "Not Authorized to access this resource/api")
	g.requireCalls([]string{"admin@example.com/C02cajzvg"}, nil, nil)
	_, err = s.ds.GetGoogleConditionalAccessIntegration(ctx)
	require.True(t, fleet.IsNotFound(err))
	require.Nil(t, g.storedKey())
	require.Equal(t, addedBefore, g.addedCount())
	g.client.reset()

	// A Google outage isn't blamed on the key: it's a 502, and nothing is stored.
	g.client.checkErr = googleOutageError{}
	res = s.Do("POST", "/api/latest/fleet/conditional_access/google", connectGoogleConditionalAccessRequest{
		CustomerID: "C02cajzvg", AdminEmail: "admin@example.com", ServiceAccountKey: json.RawMessage(key),
	}, http.StatusBadGateway)
	require.Contains(t, extractServerErrorText(res.Body), "Couldn't verify the settings with Google")
	g.requireCalls([]string{"admin@example.com/C02cajzvg"}, nil, nil)
	_, err = s.ds.GetGoogleConditionalAccessIntegration(ctx)
	require.True(t, fleet.IsNotFound(err))
	require.Nil(t, g.storedKey())
	require.Nil(t, g.getConfig().Integrations.GoogleConditionalAccess)
	g.client.reset()

	// Connect with the key: the integration is turned on.
	resp := g.connect("C02cajzvg", "admin@example.com", key, http.StatusOK)
	require.Equal(t, "C02cajzvg", resp.CustomerID)
	require.Equal(t, "admin@example.com", resp.AdminEmail)
	require.Equal(t, fleet.ConditionalAccessGoogleStateConnected, resp.State)
	require.True(t, resp.ServiceAccountKeyConfigured)
	require.Nil(t, resp.ErrorMessage)
	g.requireCalls([]string{"admin@example.com/C02cajzvg"}, []string{"C02cajzvg"}, nil)
	require.JSONEq(t, key, string(g.storedKey()))
	row, err := s.ds.GetGoogleConditionalAccessIntegration(ctx)
	require.NoError(t, err)
	require.Equal(t, &fleet.ConditionalAccessGoogleIntegration{ //nolint:gosec // test value, not a credential
		ProxyServerSecret: "secret-C02cajzvg", State: fleet.ConditionalAccessGoogleStateConnected,
	}, row)
	require.Equal(t, addedBefore+1, g.addedCount())
	require.Equal(t, deletedBefore, g.deletedCount())
	require.Equal(t, editedBefore, g.editedCount())
	require.Equal(t, &fleet.GoogleConditionalAccessIntegration{CustomerID: "C02cajzvg", AdminEmail: "admin@example.com", APIKeyJSON: fleet.MaskedPassword},
		g.getConfig().Integrations.GoogleConditionalAccess)
	for _, path := range []string{"/api/latest/fleet/config", "/api/latest/fleet/conditional_access/google"} {
		rawBody, err := io.ReadAll(s.Do("GET", path, nil, http.StatusOK).Body)
		require.NoError(t, err)
		require.NotContains(t, string(rawBody), "BEGIN PRIVATE KEY", path)
		require.NotContains(t, string(rawBody), "secret-C02cajzvg", path)
	}
	g.client.reset()

	// Repeating the same upload makes no call and logs nothing.
	g.connect("C02cajzvg", "admin@example.com", key, http.StatusOK)
	g.requireCalls(nil, nil, nil)
	require.Equal(t, addedBefore+1, g.addedCount())
	require.Equal(t, editedBefore, g.editedCount())

	// A new key re-runs the check with that key but doesn't re-register. Each change to a
	// connected integration logs the edited activity.
	g.connect("C02cajzvg", "admin@example.com", otherKey, http.StatusOK)
	g.requireCalls([]string{"admin@example.com/C02cajzvg"}, nil, nil)
	checkKeys := g.client.delegationCheckKeys()
	require.Len(t, checkKeys, 1)
	require.JSONEq(t, otherKey, string(checkKeys[0]))
	require.JSONEq(t, otherKey, string(g.storedKey()))
	require.Equal(t, editedBefore+1, g.editedCount())
	g.client.reset()

	// Changing the admin email re-runs the check without re-registering.
	g.connect("C02cajzvg", "admin2@example.com", otherKey, http.StatusOK)
	g.requireCalls([]string{"admin2@example.com/C02cajzvg"}, nil, nil)
	require.Equal(t, "admin2@example.com", g.getConfig().Integrations.GoogleConditionalAccess.AdminEmail)
	row, err = s.ds.GetGoogleConditionalAccessIntegration(ctx)
	require.NoError(t, err)
	require.Equal(t, "secret-C02cajzvg", row.ProxyServerSecret)
	require.Equal(t, editedBefore+2, g.editedCount())
	g.client.reset()

	// Changing the customer ID drops the previous customer's registration and re-registers.
	// The previous customer's device rows are left for the cron and nothing is unmarked.
	host0 := test.NewHost(t, s.ds, "gca-host-0", "", "gca-host-0-key", uuid.NewString(), time.Now())
	insertGoogleDeviceUsers(t, s.ds, "C02cajzvg", host0, "devices/old/deviceUsers/u1", "devices/old/deviceUsers/u2")

	// If fleetdm.com can't drop the previous registration, nothing changes.
	g.client.deregisterErr = &conditional_access_google.RelayStatusError{Code: http.StatusServiceUnavailable}
	g.connect("C03other", "admin2@example.com", key, http.StatusBadGateway)
	g.requireCalls([]string{"admin2@example.com/C03other"}, nil, []string{"C02cajzvg"})
	_, _, _, unmanaged := g.client.calls()
	require.Empty(t, unmanaged)
	row, err = s.ds.GetGoogleConditionalAccessIntegration(ctx)
	require.NoError(t, err)
	require.Equal(t, "secret-C02cajzvg", row.ProxyServerSecret)
	require.Equal(t, fleet.ConditionalAccessGoogleStateConnected, row.State)
	require.JSONEq(t, otherKey, string(g.storedKey()))
	require.Equal(t, "C02cajzvg", g.getConfig().Integrations.GoogleConditionalAccess.CustomerID)
	require.Equal(t, 1, countGoogleDeviceRows(t, s.ds, "C02cajzvg"))
	require.Equal(t, editedBefore+2, g.editedCount())
	g.client.reset()

	// The customer change logs one edited activity, not a deletion and an addition.
	addedBefore, deletedBefore, editedBefore = g.addedCount(), g.deletedCount(), g.editedCount()
	g.connect("C03other", "admin2@example.com", key, http.StatusOK)
	g.requireCalls([]string{"admin2@example.com/C03other"}, []string{"C03other"}, []string{"C02cajzvg"})
	require.Equal(t, []string{"secret-C02cajzvg"}, g.client.deregisterSecrets())
	// fleetdm.com calls the server back at the app config's server URL.
	serverURL := g.getConfig().ServerSettings.ServerURL
	require.NotEmpty(t, serverURL)
	require.Equal(t, []string{serverURL, serverURL}, g.client.serverURLs())
	_, _, _, unmanaged = g.client.calls()
	require.Empty(t, unmanaged)
	require.Zero(t, countGoogleDeviceRows(t, s.ds, "C03other"))
	require.Equal(t, 1, countGoogleDeviceRows(t, s.ds, "C02cajzvg"))
	require.JSONEq(t, key, string(g.storedKey()))
	row, err = s.ds.GetGoogleConditionalAccessIntegration(ctx)
	require.NoError(t, err)
	require.Equal(t, "secret-C03other", row.ProxyServerSecret)
	require.Equal(t, addedBefore, g.addedCount())
	require.Equal(t, deletedBefore, g.deletedCount())
	require.Equal(t, editedBefore+1, g.editedCount())
	g.client.reset()

	// DELETE drops the fleetdm.com registration first, so a failure is a 502 and changes
	// nothing.
	host1 := test.NewHost(t, s.ds, "gca-host-1", "", "gca-host-1-key", uuid.NewString(), time.Now())
	host2 := test.NewHost(t, s.ds, "gca-host-2", "", "gca-host-2-key", uuid.NewString(), time.Now())
	insertGoogleDeviceUsers(t, s.ds, "C03other", host1, "devices/d1/deviceUsers/u1", "devices/d1/deviceUsers/u2")
	insertGoogleDeviceUsers(t, s.ds, "C03other", host2, "devices/d2/deviceUsers/u1")
	g.client.deregisterErr = &conditional_access_google.RelayStatusError{Code: http.StatusServiceUnavailable}
	s.DoJSON("DELETE", "/api/latest/fleet/conditional_access/google", nil, http.StatusBadGateway, &deleteGoogleConditionalAccessResponse{})
	g.requireCalls(nil, nil, []string{"C03other"})
	row, err = s.ds.GetGoogleConditionalAccessIntegration(ctx)
	require.NoError(t, err)
	require.Equal(t, fleet.ConditionalAccessGoogleStateConnected, row.State)
	require.Equal(t, "secret-C03other", row.ProxyServerSecret)
	require.NotNil(t, g.storedKey())
	require.NotNil(t, g.getConfig().Integrations.GoogleConditionalAccess)
	g.client.reset()

	// Then it removes the key and the setting and marks the row deleted without the
	// secret. Nothing is unmarked in Google, and the device rows are kept for a re-add
	// for the same customer.
	addedBefore, deletedBefore, editedBefore = g.addedCount(), g.deletedCount(), g.editedCount()
	s.DoJSON("DELETE", "/api/latest/fleet/conditional_access/google", nil, http.StatusOK, &deleteGoogleConditionalAccessResponse{})
	g.requireCalls(nil, nil, []string{"C03other"})
	require.Equal(t, []string{"secret-C03other"}, g.client.deregisterSecrets())
	_, _, _, unmanaged = g.client.calls()
	require.Empty(t, unmanaged)
	row, err = s.ds.GetGoogleConditionalAccessIntegration(ctx)
	require.NoError(t, err)
	require.Equal(t, fleet.ConditionalAccessGoogleStateDeleted, row.State)
	require.False(t, row.Registered())
	require.Equal(t, 2, countGoogleDeviceRows(t, s.ds, "C03other"))
	require.Nil(t, g.storedKey())
	require.Nil(t, g.getConfig().Integrations.GoogleConditionalAccess)
	require.Equal(t, fleet.ConditionalAccessGoogleStatus{}, g.status().ConditionalAccessGoogleStatus)
	require.Equal(t, addedBefore, g.addedCount())
	require.Equal(t, deletedBefore+1, g.deletedCount())
	s.DoJSON("DELETE", "/api/latest/fleet/conditional_access/google", nil, http.StatusBadRequest, &deleteGoogleConditionalAccessResponse{})
	g.client.reset()

	// Adding it back for the same customer (e.g. to rotate the key) registers again and
	// finds the device rows kept for that customer.
	g.connect("C03other", "admin3@example.com", otherKey, http.StatusOK)
	g.requireCalls([]string{"admin3@example.com/C03other"}, []string{"C03other"}, nil)
	row, err = s.ds.GetGoogleConditionalAccessIntegration(ctx)
	require.NoError(t, err)
	require.Equal(t, fleet.ConditionalAccessGoogleStateConnected, row.State)
	require.Equal(t, "secret-C03other", row.ProxyServerSecret)
	require.Equal(t, "admin3@example.com", g.getConfig().Integrations.GoogleConditionalAccess.AdminEmail)
	require.Equal(t, 2, countGoogleDeviceRows(t, s.ds, "C03other"))
	require.JSONEq(t, otherKey, string(g.storedKey()))
	require.Equal(t, addedBefore+1, g.addedCount())
	require.Equal(t, editedBefore, g.editedCount())
	g.client.reset()

	// A registration fleetdm.com no longer has doesn't block DELETE.
	g.client.deregisterErr = &notFoundError{}
	s.DoJSON("DELETE", "/api/latest/fleet/conditional_access/google", nil, http.StatusOK, &deleteGoogleConditionalAccessResponse{})
	g.requireCalls(nil, nil, []string{"C03other"})
	g.client.reset()

	// Adding it back for another customer only registers it. The old device rows are
	// left for the cron and nothing is unmarked in Google.
	addedBefore, deletedBefore = g.addedCount(), g.deletedCount()
	g.connect("C02cajzvg", "admin@example.com", key, http.StatusOK)
	g.requireCalls([]string{"admin@example.com/C02cajzvg"}, []string{"C02cajzvg"}, nil)
	_, _, _, unmanaged = g.client.calls()
	require.Empty(t, unmanaged)
	require.Equal(t, 2, countGoogleDeviceRows(t, s.ds, "C03other"))
	// Rows this customer had before, not cleaned up yet, count again: their names were
	// never unmarked in Google.
	require.Equal(t, 1, countGoogleDeviceRows(t, s.ds, "C02cajzvg"))
	row, err = s.ds.GetGoogleConditionalAccessIntegration(ctx)
	require.NoError(t, err)
	require.Equal(t, fleet.ConditionalAccessGoogleStateConnected, row.State)
	require.Equal(t, "secret-C02cajzvg", row.ProxyServerSecret)
	require.Equal(t, addedBefore+1, g.addedCount())
	require.Equal(t, deletedBefore, g.deletedCount())
	g.client.reset()

	// Start over without a row, as after the cleanup of a deleted integration.
	s.DoJSON("DELETE", "/api/latest/fleet/conditional_access/google", nil, http.StatusOK, &deleteGoogleConditionalAccessResponse{})
	g.deleteRows(ctx)
	g.client.reset()

	// A registration whose secret can't be saved is deregistered again. A secret longer
	// than the column fails the save, and MySQL's "data too long" is a 422.
	g.client.registerSecret = strings.Repeat("s", 300)
	g.connect("C02cajzvg", "admin@example.com", key, http.StatusUnprocessableEntity)
	g.requireCalls([]string{"admin@example.com/C02cajzvg"}, []string{"C02cajzvg"}, []string{"C02cajzvg"})
	require.Equal(t, []string{strings.Repeat("s", 300)}, g.client.deregisterSecrets())
	row, err = s.ds.GetGoogleConditionalAccessIntegration(ctx)
	require.NoError(t, err)
	require.Empty(t, row.ProxyServerSecret)
	require.NotEqual(t, fleet.ConditionalAccessGoogleStateConnected, row.State)
	g.client.reset()

	// Deleting an integration that never registered logs nothing, and adding it back for
	// the same customer registers again.
	deletedBefore = g.deletedCount()
	s.DoJSON("DELETE", "/api/latest/fleet/conditional_access/google", nil, http.StatusOK, &deleteGoogleConditionalAccessResponse{})
	g.requireCalls(nil, nil, nil)
	require.Equal(t, deletedBefore, g.deletedCount())

	// A fleetdm.com failure during upload is a 502 and is recorded as a registration
	// error; the key and the setting are kept.
	g.client.registerErr = &conditional_access_google.RelayStatusError{Code: http.StatusUnauthorized, RespErr: "fleetdm.com unavailable"}
	g.connect("C02cajzvg", "admin@example.com", key, http.StatusBadGateway)
	g.requireCalls([]string{"admin@example.com/C02cajzvg"}, []string{"C02cajzvg"}, nil)
	require.JSONEq(t, key, string(g.storedKey()))
	require.NotNil(t, g.getConfig().Integrations.GoogleConditionalAccess)
	st = g.status()
	require.True(t, st.ServiceAccountKeyConfigured)
	require.Equal(t, fleet.ConditionalAccessGoogleStateRegistrationFailed, st.State)
	require.NotNil(t, st.ErrorMessage)
	require.Contains(t, *st.ErrorMessage, "fleetdm.com unavailable")
	g.client.reset()

	// Sending the same values again retries the check and the registration, which logs
	// the addition.
	addedBefore, editedBefore = g.addedCount(), g.editedCount()
	g.connect("C02cajzvg", "admin@example.com", key, http.StatusOK)
	g.requireCalls([]string{"admin@example.com/C02cajzvg"}, []string{"C02cajzvg"}, nil)
	st = g.status()
	require.Equal(t, fleet.ConditionalAccessGoogleStateConnected, st.State)
	require.Nil(t, st.ErrorMessage)
	require.Equal(t, addedBefore+1, g.addedCount())
	require.Equal(t, editedBefore, g.editedCount())
	g.client.reset()

	// DELETE also cleans up a key left without a connection row.
	g.deleteRows(ctx)
	s.DoJSON("DELETE", "/api/latest/fleet/conditional_access/google", nil, http.StatusOK, &deleteGoogleConditionalAccessResponse{})
	g.requireCalls(nil, nil, nil)
	require.Nil(t, g.storedKey())
	require.Nil(t, g.getConfig().Integrations.GoogleConditionalAccess)
	s.DoJSON("DELETE", "/api/latest/fleet/conditional_access/google", nil, http.StatusBadRequest, &deleteGoogleConditionalAccessResponse{})
}

func (s *integrationEnterpriseTestSuite) TestConditionalAccessGoogleUpdate() {
	t := s.T()
	ctx := t.Context()
	g := s.newGoogleCATest()
	key := newGoogleCATestKey(t, "sa@example.iam.gserviceaccount.com")
	otherKey := newGoogleCATestKey(t, "sa2@example.iam.gserviceaccount.com")

	// There is nothing to edit until the integration is added.
	g.update(`{"admin_email": "admin2@example.com"}`, http.StatusBadRequest)
	g.requireCalls(nil, nil, nil)

	g.connect("C02cajzvg", "admin@example.com", key, http.StatusOK)
	g.client.reset()
	addedBefore, deletedBefore, editedBefore := g.addedCount(), g.deletedCount(), g.editedCount()

	maintainer := &fleet.User{Name: "GCA editor", Email: "gca-editor@example.com", GlobalRole: new(fleet.RoleMaintainer)}
	require.NoError(t, maintainer.SetPassword(test.GoodPassword, 10, 10))
	_, err := s.ds.NewUser(ctx, maintainer)
	require.NoError(t, err)
	s.setTokenForTest(t, maintainer.Email, test.GoodPassword)
	g.update(`{"admin_email": "admin2@example.com"}`, http.StatusForbidden)
	s.token = s.getTestAdminToken()
	g.requireCalls(nil, nil, nil)

	// An update that changes nothing makes no call.
	resp := g.update(`{}`, http.StatusOK)
	require.Equal(t, "C02cajzvg", resp.CustomerID)
	require.Equal(t, "admin@example.com", resp.AdminEmail)
	require.Equal(t, fleet.ConditionalAccessGoogleStateConnected, resp.State)
	g.update(`{"customer_id": "C02cajzvg", "admin_email": "admin@example.com"}`, http.StatusOK)
	g.requireCalls(nil, nil, nil)
	require.Equal(t, editedBefore, g.editedCount())

	// A given field is validated, and an empty value doesn't keep the stored one.
	for field, body := range map[string]string{
		"admin_email": `{"admin_email": "not-an-email"}`,
		"customer_id": `{"customer_id": ""}`,
	} {
		res := s.Do("PATCH", "/api/latest/fleet/conditional_access/google", json.RawMessage(body), http.StatusUnprocessableEntity)
		name, _ := extractServerErrorNameReason(res.Body)
		require.Equal(t, field, name)
	}
	g.requireCalls(nil, nil, nil)

	// The admin email alone is checked with the stored key and keeps the registration.
	resp = g.update(`{"admin_email": "admin2@example.com"}`, http.StatusOK)
	require.Equal(t, "C02cajzvg", resp.CustomerID)
	require.Equal(t, "admin2@example.com", resp.AdminEmail)
	require.Equal(t, fleet.ConditionalAccessGoogleStateConnected, resp.State)
	require.True(t, resp.ServiceAccountKeyConfigured)
	g.requireCalls([]string{"admin2@example.com/C02cajzvg"}, nil, nil)
	checkKeys := g.client.delegationCheckKeys()
	require.Len(t, checkKeys, 1)
	require.JSONEq(t, key, string(checkKeys[0]))
	require.JSONEq(t, key, string(g.storedKey()))
	settings := g.getConfig().Integrations.GoogleConditionalAccess
	require.NotNil(t, settings)
	require.Equal(t, "C02cajzvg", settings.CustomerID)
	require.Equal(t, "admin2@example.com", settings.AdminEmail)
	row, err := s.ds.GetGoogleConditionalAccessIntegration(ctx)
	require.NoError(t, err)
	require.Equal(t, "secret-C02cajzvg", row.ProxyServerSecret)
	g.client.reset()

	// The key alone is checked with the stored settings and replaces the stored key.
	g.update(`{"service_account_key": `+otherKey+`}`, http.StatusOK)
	g.requireCalls([]string{"admin2@example.com/C02cajzvg"}, nil, nil)
	checkKeys = g.client.delegationCheckKeys()
	require.Len(t, checkKeys, 1)
	require.JSONEq(t, otherKey, string(checkKeys[0]))
	require.JSONEq(t, otherKey, string(g.storedKey()))
	g.client.reset()

	// A failed delegation check changes nothing.
	g.client.checkErr = errors.New("Not Authorized to access this resource/api")
	res := s.Do("PATCH", "/api/latest/fleet/conditional_access/google",
		json.RawMessage(`{"admin_email": "admin3@example.com", "service_account_key": `+key+`}`), http.StatusUnprocessableEntity)
	require.Contains(t, extractServerErrorText(res.Body), "Not Authorized to access this resource/api")
	g.requireCalls([]string{"admin3@example.com/C02cajzvg"}, nil, nil)
	require.JSONEq(t, otherKey, string(g.storedKey()))
	require.Equal(t, "admin2@example.com", g.getConfig().Integrations.GoogleConditionalAccess.AdminEmail)
	require.Equal(t, fleet.ConditionalAccessGoogleStateConnected, g.status().State)
	g.client.reset()

	// So does a Google outage, which is a 502 rather than a 422.
	g.client.checkErr = googleOutageError{}
	g.update(`{"admin_email": "admin3@example.com"}`, http.StatusBadGateway)
	require.Equal(t, "admin2@example.com", g.getConfig().Integrations.GoogleConditionalAccess.AdminEmail)
	require.Equal(t, fleet.ConditionalAccessGoogleStateConnected, g.status().State)
	g.client.reset()

	// Each successful edit logs the edited activity, and nothing else.
	require.Equal(t, addedBefore, g.addedCount())
	require.Equal(t, deletedBefore, g.deletedCount())
	require.Equal(t, editedBefore+2, g.editedCount())

	// A new customer ID is checked with the stored key, drops the previous customer's
	// registration and registers the new one, logging one edited activity.
	resp = g.update(`{"customer_id": "C03other"}`, http.StatusOK)
	require.Equal(t, "C03other", resp.CustomerID)
	require.Equal(t, "admin2@example.com", resp.AdminEmail)
	g.requireCalls([]string{"admin2@example.com/C03other"}, []string{"C03other"}, []string{"C02cajzvg"})
	require.Equal(t, []string{"secret-C02cajzvg"}, g.client.deregisterSecrets())
	require.JSONEq(t, otherKey, string(g.storedKey()))
	row, err = s.ds.GetGoogleConditionalAccessIntegration(ctx)
	require.NoError(t, err)
	require.Equal(t, "secret-C03other", row.ProxyServerSecret)
	require.Equal(t, addedBefore, g.addedCount())
	require.Equal(t, deletedBefore, g.deletedCount())
	require.Equal(t, editedBefore+3, g.editedCount())
	g.client.reset()

	// A customer change whose registration fails has already dropped the previous
	// customer's, so it logs the deletion.
	addedBefore, deletedBefore, editedBefore = g.addedCount(), g.deletedCount(), g.editedCount()
	g.client.registerErr = &conditional_access_google.RelayStatusError{Code: http.StatusServiceUnavailable}
	g.update(`{"customer_id": "C02cajzvg"}`, http.StatusBadGateway)
	require.Equal(t, fleet.ConditionalAccessGoogleStateRegistrationFailed, g.status().State)
	require.Equal(t, addedBefore, g.addedCount())
	require.Equal(t, deletedBefore+1, g.deletedCount())
	require.Equal(t, editedBefore, g.editedCount())
	g.client.reset()

	// An update with no changes retries the registration, which logs the addition.
	resp = g.update(`{}`, http.StatusOK)
	require.Equal(t, fleet.ConditionalAccessGoogleStateConnected, resp.State)
	require.Nil(t, resp.ErrorMessage)
	g.requireCalls([]string{"admin2@example.com/C02cajzvg"}, []string{"C02cajzvg"}, nil)
	require.Equal(t, addedBefore+1, g.addedCount())
	require.Equal(t, deletedBefore+1, g.deletedCount())
	require.Equal(t, editedBefore, g.editedCount())
	g.client.reset()

	// A removed integration can't be edited.
	s.DoJSON("DELETE", "/api/latest/fleet/conditional_access/google", nil, http.StatusOK, &deleteGoogleConditionalAccessResponse{})
	g.client.reset()
	g.update(`{"admin_email": "admin@example.com", "service_account_key": `+key+`}`, http.StatusBadRequest)
	g.requireCalls(nil, nil, nil)
	require.Nil(t, g.storedKey())
	require.Nil(t, g.getConfig().Integrations.GoogleConditionalAccess)
}

func insertGoogleDeviceUsers(t *testing.T, ds *mysql.Datastore, customerID string, host *fleet.Host, names ...string) {
	mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		if _, err := q.ExecContext(t.Context(),
			`INSERT IGNORE INTO google_conditional_access_devices (host_uuid, customer_id) VALUES (?, ?)`, host.UUID, customerID); err != nil {
			return err
		}
		for _, name := range names {
			if _, err := q.ExecContext(t.Context(),
				`INSERT INTO google_conditional_access_device_users (host_uuid, device_user_name) VALUES (?, ?)`, host.UUID, name); err != nil {
				return err
			}
		}
		return nil
	})
}

func countGoogleDeviceRows(t *testing.T, ds *mysql.Datastore, customerID string) int {
	var n int
	mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(t.Context(), q, &n, `SELECT COUNT(*) FROM google_conditional_access_devices WHERE customer_id = ?`, customerID)
	})
	return n
}

// googleOutageError is Google failing on its side, such as a 503.
type googleOutageError struct{}

func (googleOutageError) Error() string       { return "Google returned HTTP 503" }
func (googleOutageError) IsUnavailable() bool { return true }

func (s *integrationEnterpriseTestSuite) TestConditionalAccessGoogleAppConfig() {
	t := s.T()
	ctx := t.Context()
	g := s.newGoogleCATest()
	key := newGoogleCATestKey(t, "sa@example.iam.gserviceaccount.com")
	patch := func(body string, wantStatus int) *http.Response {
		return s.Do("PATCH", "/api/latest/fleet/config", json.RawMessage(body), wantStatus)
	}
	// gitopsTurnOff sends a null setting in overwrite mode, as fleetctl gitops does when the
	// YAML has none. Overwrite mode also resets what the payload leaves out, so the rest of
	// the suite's config is restored afterwards.
	gitopsTurnOff := func() {
		before, err := s.ds.AppConfig(ctx)
		require.NoError(t, err)
		s.DoRaw("PATCH", "/api/latest/fleet/config?overwrite=true",
			[]byte(`{"integrations": {"google_conditional_access": null}}`), http.StatusOK)
		before.Integrations.GoogleConditionalAccess = nil
		require.NoError(t, s.ds.SaveAppConfig(ctx, before))
	}
	const settings = `{"integrations": {"google_conditional_access": {"customer_id": "C02cajzvg", "admin_email": "admin@example.com"}}}`

	// GET config always carries the read-only status.
	cfg := g.getConfig()
	require.NotNil(t, cfg.ConditionalAccess.Google)
	require.Equal(t, fleet.ConditionalAccessGoogleStatus{}, *cfg.ConditionalAccess.Google)

	// The settings are validated, and rejected settings aren't stored.
	settingsBefore := cfg.Integrations.GoogleConditionalAccess
	res := patch(`{"integrations": {"google_conditional_access": {"customer_id": "C02cajzvg", "admin_email": "nope"}}}`,
		http.StatusUnprocessableEntity)
	name, _ := extractServerErrorNameReason(res.Body)
	require.Equal(t, "integrations.google_conditional_access.admin_email", name)
	require.Equal(t, settingsBefore, g.getConfig().Integrations.GoogleConditionalAccess)

	// Turning it on without a key, with none stored, is rejected and calls nothing.
	gitops := &fleet.User{Name: "GCA config gitops", Email: "gca-config-gitops@example.com", GlobalRole: new(fleet.RoleGitOps)}
	require.NoError(t, gitops.SetPassword(test.GoodPassword, 10, 10))
	_, err := s.ds.NewUser(ctx, gitops)
	require.NoError(t, err)
	s.setTokenForTest(t, gitops.Email, test.GoodPassword)
	res = patch(settings, http.StatusUnprocessableEntity)
	s.token = s.getTestAdminToken()
	name, _ = extractServerErrorNameReason(res.Body)
	require.Equal(t, "integrations.google_conditional_access.api_key_json", name)
	g.requireCalls(nil, nil, nil)
	cfg = g.getConfig()
	require.Nil(t, cfg.Integrations.GoogleConditionalAccess)
	require.Equal(t, fleet.ConditionalAccessGoogleStatus{}, *cfg.ConditionalAccess.Google)

	// Uploading the key connects.
	resp := g.connect("C02cajzvg", "admin@example.com", key, http.StatusOK)
	require.Equal(t, fleet.ConditionalAccessGoogleStateConnected, resp.State)
	require.Nil(t, resp.ErrorMessage)
	g.requireCalls([]string{"admin@example.com/C02cajzvg"}, []string{"C02cajzvg"}, nil)
	require.Equal(t, fleet.ConditionalAccessGoogleStatus{ServiceAccountKeyConfigured: true, State: fleet.ConditionalAccessGoogleStateConnected}, *g.getConfig().ConditionalAccess.Google)
	g.client.reset()

	// Resending the same settings, an unrelated update, or a null object make no call and log nothing.
	addedBefore, deletedBefore, editedBefore := g.addedCount(), g.deletedCount(), g.editedCount()
	patch(settings, http.StatusOK)
	patch(`{"org_info": {"org_name": "Fleet"}}`, http.StatusOK)
	patch(`{"integrations": {"google_conditional_access": null}}`, http.StatusOK)
	g.requireCalls(nil, nil, nil)
	require.Equal(t, addedBefore, g.addedCount())
	require.Equal(t, editedBefore, g.editedCount())
	require.NotNil(t, g.getConfig().Integrations.GoogleConditionalAccess)

	// Changing the admin email re-runs the check without re-registering, and logs the
	// edited activity as the endpoints do.
	patch(`{"integrations": {"google_conditional_access": {"admin_email": "admin2@example.com"}}}`, http.StatusOK)
	g.requireCalls([]string{"admin2@example.com/C02cajzvg"}, nil, nil)
	require.Equal(t, "admin2@example.com", g.getConfig().Integrations.GoogleConditionalAccess.AdminEmail)
	row, err := s.ds.GetGoogleConditionalAccessIntegration(ctx)
	require.NoError(t, err)
	require.Equal(t, "secret-C02cajzvg", row.ProxyServerSecret)
	require.Equal(t, addedBefore, g.addedCount())
	require.Equal(t, editedBefore+1, g.editedCount())
	g.client.reset()

	// A failing check on a config change returns 422 and leaves everything as it was.
	g.client.checkErr = errors.New("Requested entity was not found.")
	res = patch(`{"integrations": {"google_conditional_access": {"customer_id": "C0wrongid"}}}`, http.StatusUnprocessableEntity)
	require.Contains(t, extractServerErrorText(res.Body), "Requested entity was not found.")
	g.requireCalls([]string{"admin2@example.com/C0wrongid"}, nil, nil)
	require.Equal(t, "C02cajzvg", g.getConfig().Integrations.GoogleConditionalAccess.CustomerID)
	g.client.reset()

	// A dry run checks the delegation but stores nothing.
	s.DoRaw("PATCH", "/api/latest/fleet/config?dry_run=true", []byte(`{
		"integrations": {"google_conditional_access": {"customer_id": "C03other"}}
	}`), http.StatusOK)
	g.requireCalls([]string{"admin2@example.com/C03other"}, nil, nil)
	require.Equal(t, "C02cajzvg", g.getConfig().Integrations.GoogleConditionalAccess.CustomerID)
	g.client.reset()

	// Changing the customer ID drops the previous customer's registration and re-registers,
	// since fleetdm.com keys the server by it. Nothing is unmarked, and the previous
	// customer's device rows are left for the cron.
	oldHost := test.NewHost(t, s.ds, "gca-config-old-host", "", "gca-config-old-host-key", uuid.NewString(), time.Now())
	insertGoogleDeviceUsers(t, s.ds, "C02cajzvg", oldHost, "devices/old/deviceUsers/u1")
	patch(`{"integrations": {"google_conditional_access": {"customer_id": "C03other"}}}`, http.StatusOK)
	g.requireCalls([]string{"admin2@example.com/C03other"}, []string{"C03other"}, []string{"C02cajzvg"})
	serverURL := g.getConfig().ServerSettings.ServerURL
	require.NotEmpty(t, serverURL)
	require.Equal(t, []string{serverURL, serverURL}, g.client.serverURLs())
	_, _, _, unmanaged := g.client.calls()
	require.Empty(t, unmanaged)
	require.Equal(t, 1, countGoogleDeviceRows(t, s.ds, "C02cajzvg"))
	row, err = s.ds.GetGoogleConditionalAccessIntegration(ctx)
	require.NoError(t, err)
	require.Equal(t, "secret-C03other", row.ProxyServerSecret)
	// One edited activity, not a deletion and an addition.
	require.Equal(t, addedBefore, g.addedCount())
	require.Equal(t, deletedBefore, g.deletedCount())
	require.Equal(t, editedBefore+2, g.editedCount())
	g.client.reset()

	// A gitops run without the setting turns it off like DELETE. If fleetdm.com can't drop
	// the registration, it fails with a 502 and changes nothing.
	host := test.NewHost(t, s.ds, "gca-config-host", "", "gca-config-host-key", uuid.NewString(), time.Now())
	insertGoogleDeviceUsers(t, s.ds, "C03other", host, "devices/d1/deviceUsers/u1")
	deletedBefore = g.deletedCount()
	s.setTokenForTest(t, gitops.Email, test.GoodPassword)
	g.client.deregisterErr = &conditional_access_google.RelayStatusError{Code: http.StatusServiceUnavailable}
	s.DoRaw("PATCH", "/api/latest/fleet/config?overwrite=true",
		[]byte(`{"integrations": {"google_conditional_access": null}}`), http.StatusBadGateway)
	s.token = s.getTestAdminToken()
	g.requireCalls(nil, nil, []string{"C03other"})
	row, err = s.ds.GetGoogleConditionalAccessIntegration(ctx)
	require.NoError(t, err)
	require.Equal(t, fleet.ConditionalAccessGoogleStateConnected, row.State)
	require.Equal(t, "secret-C03other", row.ProxyServerSecret)
	require.NotNil(t, g.storedKey())
	require.Equal(t, "C03other", g.getConfig().Integrations.GoogleConditionalAccess.CustomerID)
	require.Equal(t, deletedBefore, g.deletedCount())
	g.client.reset()

	// Otherwise it drops the registration, deletes the key and marks the row deleted.
	// Nothing is unmarked, and the device rows are kept.
	s.setTokenForTest(t, gitops.Email, test.GoodPassword)
	gitopsTurnOff()
	s.token = s.getTestAdminToken()
	g.requireCalls(nil, nil, []string{"C03other"})
	_, _, _, unmanaged = g.client.calls()
	require.Empty(t, unmanaged)
	row, err = s.ds.GetGoogleConditionalAccessIntegration(ctx)
	require.NoError(t, err)
	require.Equal(t, fleet.ConditionalAccessGoogleStateDeleted, row.State)
	require.False(t, row.Registered())
	require.Nil(t, g.storedKey())
	require.Equal(t, 1, countGoogleDeviceRows(t, s.ds, "C03other"))
	require.Equal(t, fleet.ConditionalAccessGoogleStatus{}, *g.getConfig().ConditionalAccess.Google)
	require.Equal(t, deletedBefore+1, g.deletedCount())
	g.client.reset()

	// Adding it back needs a key, since the removal deleted it. With one, adding it back
	// for the same customer registers again and finds the device rows.
	addedBefore = g.addedCount()
	patch(`{"integrations": {"google_conditional_access": {"customer_id": "C03other", "admin_email": "admin2@example.com"}}}`,
		http.StatusUnprocessableEntity)
	g.requireCalls(nil, nil, nil)
	require.Nil(t, g.getConfig().Integrations.GoogleConditionalAccess)
	patch(`{"integrations": {"google_conditional_access": {"customer_id": "C03other", "admin_email": "admin2@example.com", "api_key_json": `+key+`}}}`,
		http.StatusOK)
	g.requireCalls([]string{"admin2@example.com/C03other"}, []string{"C03other"}, nil)
	row, err = s.ds.GetGoogleConditionalAccessIntegration(ctx)
	require.NoError(t, err)
	require.Equal(t, fleet.ConditionalAccessGoogleStateConnected, row.State)
	require.Equal(t, "secret-C03other", row.ProxyServerSecret)
	require.Equal(t, 1, countGoogleDeviceRows(t, s.ds, "C03other"))
	require.Equal(t, addedBefore+1, g.addedCount())
	g.client.reset()

	// Start over without a row, as after the cleanup of a deleted integration.
	s.DoJSON("DELETE", "/api/latest/fleet/conditional_access/google", nil, http.StatusOK, &deleteGoogleConditionalAccessResponse{})
	g.deleteRows(ctx)
	g.client.reset()

	// After a key upload that fleetdm.com failed, an unrelated config update doesn't retry,
	// so it can't fail because of Google or fleetdm.com.
	g.client.registerErr = errors.New("fleetdm.com unavailable")
	g.connect("C02cajzvg", "admin@example.com", key, http.StatusBadGateway)
	g.client.reset()
	g.client.registerErr = errors.New("still unavailable")
	patch(`{"org_info": {"org_name": "Fleet"}}`, http.StatusOK)
	g.requireCalls(nil, nil, nil)

	// Resending the same settings retries, and a failed retry is recorded rather than failing the update.
	patch(settings, http.StatusOK)
	g.requireCalls([]string{"admin@example.com/C02cajzvg"}, []string{"C02cajzvg"}, nil)
	cfg = g.getConfig()
	require.Equal(t, fleet.ConditionalAccessGoogleStateRegistrationFailed, cfg.ConditionalAccess.Google.State)
	require.Contains(t, *cfg.ConditionalAccess.Google.ErrorMessage, "still unavailable")
	g.client.reset()
	// A Google outage during a retry says nothing about the delegation, so the connection
	// state is kept for the next retry.
	g.client.checkErr = googleOutageError{}
	patch(settings, http.StatusOK)
	g.requireCalls([]string{"admin@example.com/C02cajzvg"}, nil, nil)
	cfg = g.getConfig()
	require.Equal(t, fleet.ConditionalAccessGoogleStateRegistrationFailed, cfg.ConditionalAccess.Google.State)
	require.Contains(t, *cfg.ConditionalAccess.Google.ErrorMessage, "still unavailable")
	g.client.reset()
	g.client.checkErr = errors.New("Not Authorized to access this resource/api")
	patch(settings, http.StatusOK)
	g.requireCalls([]string{"admin@example.com/C02cajzvg"}, nil, nil)
	cfg = g.getConfig()
	require.Equal(t, fleet.ConditionalAccessGoogleStateDelegationFailed, cfg.ConditionalAccess.Google.State)
	require.Contains(t, *cfg.ConditionalAccess.Google.ErrorMessage, "Not Authorized to access this resource/api")
	g.client.reset()
	patch(settings, http.StatusOK)
	g.requireCalls([]string{"admin@example.com/C02cajzvg"}, []string{"C02cajzvg"}, nil)
	cfg = g.getConfig()
	require.Equal(t, fleet.ConditionalAccessGoogleStateConnected, cfg.ConditionalAccess.Google.State)
	require.Nil(t, cfg.ConditionalAccess.Google.ErrorMessage)
	g.client.reset()

	// Turning off an integration whose connection never completed still removes the key.
	s.DoJSON("DELETE", "/api/latest/fleet/conditional_access/google", nil, http.StatusOK, &deleteGoogleConditionalAccessResponse{})
	g.deleteRows(ctx)
	g.client.registerErr = errors.New("fleetdm.com unavailable")
	g.connect("C02cajzvg", "admin@example.com", key, http.StatusBadGateway)
	require.NotNil(t, g.storedKey())
	g.client.reset()
	gitopsTurnOff()
	g.requireCalls(nil, nil, nil)
	require.Nil(t, g.storedKey())
	row, err = s.ds.GetGoogleConditionalAccessIntegration(ctx)
	require.NoError(t, err)
	require.Equal(t, fleet.ConditionalAccessGoogleStateDeleted, row.State)

	// In overwrite mode (GitOps) the given object replaces the settings rather than merging.
	g.connect("C02cajzvg", "admin@example.com", key, http.StatusOK)
	g.client.reset()
	settingsBefore = g.getConfig().Integrations.GoogleConditionalAccess
	rowBefore, err := s.ds.GetGoogleConditionalAccessIntegration(ctx)
	require.NoError(t, err)
	res = s.DoRaw("PATCH", "/api/latest/fleet/config?overwrite=true", []byte(`{
		"integrations": {"google_conditional_access": {"customer_id": "C02cajzvg"}}
	}`), http.StatusUnprocessableEntity)
	name, _ = extractServerErrorNameReason(res.Body)
	require.Equal(t, "integrations.google_conditional_access.admin_email", name)
	g.requireCalls(nil, nil, nil)
	require.Equal(t, settingsBefore, g.getConfig().Integrations.GoogleConditionalAccess)
	row, err = s.ds.GetGoogleConditionalAccessIntegration(ctx)
	require.NoError(t, err)
	require.Equal(t, rowBefore, row)

	// A registration that fails after a customer ID change returns the error but keeps the
	// new settings in the config, so the config and the connection state agree and
	// resending them retries. The other changes in the same update still get their side
	// effects. The previous registration is gone and nothing replaced it, so the deletion
	// is logged, and the retry logs the addition.
	origAgentOptions := g.getConfig().AgentOptions
	require.NotNil(t, origAgentOptions)
	agentOptionsEdits := s.countActivitiesOfType(fleet.ActivityTypeEditedAgentOptions{}.ActivityName())
	addedBefore, deletedBefore, editedBefore = g.addedCount(), g.deletedCount(), g.editedCount()
	g.client.registerErr = errors.New("fleetdm.com unavailable")
	patch(`{
		"agent_options": {"config": {"options": {"distributed_interval": 13}}},
		"integrations": {"google_conditional_access": {"customer_id": "C03other"}}
	}`, http.StatusBadGateway)
	g.requireCalls([]string{"admin@example.com/C03other"}, []string{"C03other"}, []string{"C02cajzvg"})
	require.Equal(t, agentOptionsEdits+1, s.countActivitiesOfType(fleet.ActivityTypeEditedAgentOptions{}.ActivityName()))
	require.Equal(t, addedBefore, g.addedCount())
	require.Equal(t, deletedBefore+1, g.deletedCount())
	require.Equal(t, editedBefore, g.editedCount())
	// Forced: the suite's agent options don't all pass validation.
	s.Do("PATCH", "/api/latest/fleet/config?force=true", json.RawMessage(`{"agent_options": `+string(*origAgentOptions)+`}`), http.StatusOK)
	cfg = g.getConfig()
	require.Equal(t, "C03other", cfg.Integrations.GoogleConditionalAccess.CustomerID)
	require.Equal(t, fleet.ConditionalAccessGoogleStateRegistrationFailed, cfg.ConditionalAccess.Google.State)
	g.client.reset()
	patch(`{"integrations": {"google_conditional_access": {"customer_id": "C03other", "admin_email": "admin@example.com"}}}`, http.StatusOK)
	g.requireCalls([]string{"admin@example.com/C03other"}, []string{"C03other"}, nil)
	require.Equal(t, fleet.ConditionalAccessGoogleStateConnected, g.getConfig().ConditionalAccess.Google.State)
	require.Equal(t, addedBefore+1, g.addedCount())
	require.Equal(t, deletedBefore+1, g.deletedCount())
	require.Equal(t, editedBefore, g.editedCount())
	g.client.reset()

	// Changing the customer ID with no stored key is rejected and keeps the previous
	// customer's registration.
	require.NoError(t, s.ds.DeleteMDMConfigAssetsByName(ctx, []fleet.MDMAssetName{fleet.MDMAssetGoogleConditionalAccessServiceAccountKey}))
	patch(`{"integrations": {"google_conditional_access": {"customer_id": "C04third"}}}`, http.StatusUnprocessableEntity)
	g.requireCalls(nil, nil, nil)
	row, err = s.ds.GetGoogleConditionalAccessIntegration(ctx)
	require.NoError(t, err)
	require.Equal(t, "secret-C03other", row.ProxyServerSecret)
	require.Equal(t, "C03other", g.getConfig().Integrations.GoogleConditionalAccess.CustomerID)
}

func (s *integrationEnterpriseTestSuite) TestConditionalAccessGoogleAppConfigKey() {
	t := s.T()
	ctx := t.Context()
	g := s.newGoogleCATest()
	key := newGoogleCATestKey(t, "sa@example.iam.gserviceaccount.com")
	withKey := func(key string) []byte {
		return []byte(`{"integrations": {"google_conditional_access": {
			"customer_id": "C02cajzvg", "admin_email": "admin@example.com", "api_key_json": ` + key + `}}}`)
	}

	// A gitops user can turn it on with the key, which is stored encrypted and never in the
	// app config.
	gitops := &fleet.User{Name: "GCA key gitops", Email: "gca-key-gitops@example.com", GlobalRole: new(fleet.RoleGitOps)}
	require.NoError(t, gitops.SetPassword(test.GoodPassword, 10, 10))
	_, err := s.ds.NewUser(ctx, gitops)
	require.NoError(t, err)
	addedBefore, editedBefore := g.addedCount(), g.editedCount()
	s.setTokenForTest(t, gitops.Email, test.GoodPassword)
	s.DoRaw("PATCH", "/api/latest/fleet/config", withKey(key), http.StatusOK)
	s.token = s.getTestAdminToken()
	g.requireCalls([]string{"admin@example.com/C02cajzvg"}, []string{"C02cajzvg"}, nil)
	require.JSONEq(t, key, string(g.storedKey()))
	require.Equal(t, addedBefore+1, g.addedCount())
	stored, err := s.ds.AppConfig(ctx)
	require.NoError(t, err)
	require.Equal(t, &fleet.GoogleConditionalAccessIntegration{CustomerID: "C02cajzvg", AdminEmail: "admin@example.com"},
		stored.Integrations.GoogleConditionalAccess)

	// GET config shows the key masked, next to the status.
	cfg := g.getConfig()
	require.Equal(t, fleet.GoogleServiceAccountKey(fleet.MaskedPassword), cfg.Integrations.GoogleConditionalAccess.APIKeyJSON)
	require.Equal(t, fleet.ConditionalAccessGoogleStateConnected, cfg.ConditionalAccess.Google.State)
	g.client.reset()

	// Resending the same key or the masked value makes no call.
	s.DoRaw("PATCH", "/api/latest/fleet/config", withKey(key), http.StatusOK)
	s.DoRaw("PATCH", "/api/latest/fleet/config", withKey(`"********"`), http.StatusOK)
	g.requireCalls(nil, nil, nil)

	// A new key is checked and replaces the stored one, without re-registering.
	key2 := newGoogleCATestKey(t, "sa2@example.iam.gserviceaccount.com")
	s.DoRaw("PATCH", "/api/latest/fleet/config", withKey(key2), http.StatusOK)
	g.requireCalls([]string{"admin@example.com/C02cajzvg"}, nil, nil)
	require.JSONEq(t, key2, string(g.storedKey()))
	require.Equal(t, addedBefore+1, g.addedCount())
	require.Equal(t, editedBefore+1, g.editedCount())
	g.client.reset()

	// A new key that fails the check is rejected and the stored one is kept.
	g.client.checkErr = errors.New("unauthorized_client")
	key3 := newGoogleCATestKey(t, "sa3@example.iam.gserviceaccount.com")
	res := s.DoRaw("PATCH", "/api/latest/fleet/config", withKey(key3), http.StatusUnprocessableEntity)
	require.Contains(t, extractServerErrorText(res.Body), "unauthorized_client")
	require.JSONEq(t, key2, string(g.storedKey()))
}
