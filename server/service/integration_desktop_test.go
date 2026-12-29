package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/datastore/redis"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/test"

	redigo "github.com/gomodule/redigo/redis"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (s *integrationTestSuite) TestDeviceAuthenticatedEndpoints() {
	t := s.T()

	hosts := s.createHosts(t)
	ac, err := s.ds.AppConfig(context.Background())
	require.NoError(t, err)
	ac.OrgInfo.OrgLogoURLDarkMode = "http://example.com/logo"
	ac.OrgInfo.ContactURL = "http://example.com/contact"
	ac.Features.EnableSoftwareInventory = true
	err = s.ds.SaveAppConfig(context.Background(), ac)
	require.NoError(t, err)

	// create some mappings and MDM/Munki data
	require.NoError(t, s.ds.ReplaceHostDeviceMapping(context.Background(), hosts[0].ID, []*fleet.HostDeviceMapping{
		{HostID: hosts[0].ID, Email: "a@b.c", Source: fleet.DeviceMappingGoogleChromeProfiles},
		{HostID: hosts[0].ID, Email: "b@b.c", Source: fleet.DeviceMappingGoogleChromeProfiles},
	}, fleet.DeviceMappingGoogleChromeProfiles))
	_, err = s.ds.SetOrUpdateCustomHostDeviceMapping(context.Background(), hosts[0].ID, "c@b.c", fleet.DeviceMappingCustomInstaller)
	require.NoError(t, err)
	require.NoError(t, s.ds.SetOrUpdateMDMData(context.Background(), hosts[0].ID, false, true, "url", false, "", "", fleet.PersonalEnrollmentTypeNone))
	require.NoError(t, s.ds.SetOrUpdateMunkiInfo(context.Background(), hosts[0].ID, "1.3.0", nil, nil))
	// create a battery for hosts[0]
	require.NoError(t, s.ds.ReplaceHostBatteries(context.Background(), hosts[0].ID, []*fleet.HostBattery{
		{HostID: hosts[0].ID, SerialNumber: "a", CycleCount: 1, Health: "Normal"},
	}))

	// create an auth token for hosts[0]
	token := "much_valid"
	require.NoError(t, s.ds.SetOrUpdateDeviceAuthToken(t.Context(), hosts[0].ID, token))

	// get host without token
	res := s.DoRawNoAuth("GET", "/api/latest/fleet/device/", nil, http.StatusNotFound)
	res.Body.Close()

	// get host with invalid token
	res = s.DoRawNoAuth("GET", "/api/latest/fleet/device/no_such_token", nil, http.StatusUnauthorized)
	res.Body.Close()

	// set the  mdm configured flag
	ctx := context.Background()
	appCfg, err := s.ds.AppConfig(ctx)
	require.NoError(t, err)
	appCfg.MDM.EnabledAndConfigured = true
	appCfg.MDM.MacOSSetup.RequireAllSoftwareWindows = true
	err = s.ds.SaveAppConfig(ctx, appCfg)
	require.NoError(t, err)
	t.Cleanup(func() {
		appCfg.MDM.EnabledAndConfigured = false
		appCfg.MDM.MacOSSetup.RequireAllSoftwareWindows = false
		err = s.ds.SaveAppConfig(ctx, appCfg)
	})

	// get host with valid token
	var getHostResp getDeviceHostResponse
	res = s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token, nil, http.StatusOK)
	require.NoError(t, json.NewDecoder(res.Body).Decode(&getHostResp))
	require.NoError(t, res.Body.Close())
	require.Equal(t, hosts[0].ID, getHostResp.Host.ID)
	require.False(t, getHostResp.Host.RefetchRequested)
	require.Equal(t, "http://example.com/logo", getHostResp.OrgLogoURLDarkMode)
	require.Equal(t, "http://example.com/contact", getHostResp.OrgContactURL)
	require.Nil(t, getHostResp.Host.Policies)
	require.NotNil(t, getHostResp.Host.Batteries)
	require.Equal(t, &fleet.HostBattery{CycleCount: 1, Health: "Normal"}, (*getHostResp.Host.Batteries)[0])
	require.True(t, getHostResp.GlobalConfig.MDM.EnabledAndConfigured)
	require.True(t, getHostResp.GlobalConfig.MDM.RequireAllSoftwareWindows)
	require.False(t, getHostResp.GlobalConfig.MDM.RequireAllSoftware)
	require.True(t, getHostResp.GlobalConfig.Features.EnableSoftwareInventory)
	hostDevResp := getHostResp.Host

	// make request for same host on the host details API endpoint,
	// responses should match, except for policies and DEP assignment
	getHostResp = getDeviceHostResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", hosts[0].ID), nil, http.StatusOK, &getHostResp)
	getHostResp.Host.Policies = nil
	getHostResp.Host.DEPAssignedToFleet = ptr.Bool(false)
	require.Equal(t, hostDevResp, getHostResp.Host)

	// request a refetch for that valid host
	res = s.DoRawNoAuth("POST", "/api/latest/fleet/device/"+token+"/refetch", nil, http.StatusOK)
	res.Body.Close()

	// host should have that flag turned to true
	getHostResp = getDeviceHostResponse{}
	res = s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token, nil, http.StatusOK)
	require.NoError(t, json.NewDecoder(res.Body).Decode(&getHostResp))
	require.NoError(t, res.Body.Close())
	require.True(t, getHostResp.Host.RefetchRequested)

	// request a refetch for an invalid token
	res = s.DoRawNoAuth("POST", "/api/latest/fleet/device/no_such_token/refetch", nil, http.StatusUnauthorized)
	require.NoError(t, res.Body.Close())

	// list device mappings for valid token
	var listDMResp listHostDeviceMappingResponse
	res = s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token+"/device_mapping", nil, http.StatusOK)
	require.NoError(t, json.NewDecoder(res.Body).Decode(&listDMResp))
	require.NoError(t, res.Body.Close())
	require.Equal(t, hosts[0].ID, listDMResp.HostID)
	require.Len(t, listDMResp.DeviceMapping, 3)
	require.ElementsMatch(t, listDMResp.DeviceMapping, []*fleet.HostDeviceMapping{
		{Email: "a@b.c", Source: fleet.DeviceMappingGoogleChromeProfiles},
		{Email: "b@b.c", Source: fleet.DeviceMappingGoogleChromeProfiles},
		{Email: "c@b.c", Source: fleet.DeviceMappingCustomReplacement},
	})
	devDMs := listDMResp.DeviceMapping

	// compare response with standard list device mapping API for that same host
	listDMResp = listHostDeviceMappingResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/device_mapping", hosts[0].ID), nil, http.StatusOK, &listDMResp)
	require.Equal(t, hosts[0].ID, listDMResp.HostID)
	require.Equal(t, devDMs, listDMResp.DeviceMapping)

	// list device mappings for invalid token
	res = s.DoRawNoAuth("GET", "/api/latest/fleet/device/no_such_token/device_mapping", nil, http.StatusUnauthorized)
	require.NoError(t, res.Body.Close())

	// get macadmins for valid token
	var getMacadm macadminsDataResponse
	res = s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token+"/macadmins", nil, http.StatusOK)
	require.NoError(t, json.NewDecoder(res.Body).Decode(&getMacadm))
	require.NoError(t, res.Body.Close())
	require.Equal(t, "1.3.0", getMacadm.Macadmins.Munki.Version)
	devMacadm := getMacadm.Macadmins

	// compare response with standard macadmins API for that same host
	getMacadm = macadminsDataResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/macadmins", hosts[0].ID), nil, http.StatusOK, &getMacadm)
	require.Equal(t, devMacadm, getMacadm.Macadmins)

	// get macadmins for invalid token
	res = s.DoRawNoAuth("GET", "/api/latest/fleet/device/no_such_token/macadmins", nil, http.StatusUnauthorized)
	require.NoError(t, res.Body.Close())

	// response includes license info
	getHostResp = getDeviceHostResponse{}
	res = s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token, nil, http.StatusOK)
	require.NoError(t, json.NewDecoder(res.Body).Decode(&getHostResp))
	require.NoError(t, res.Body.Close())
	require.NotNil(t, getHostResp.License)
	require.Equal(t, getHostResp.License.Tier, "free")

	// device policies are not accessible for free endpoints
	listPoliciesResp := listDevicePoliciesResponse{}
	res = s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token+"/policies", nil, http.StatusPaymentRequired)
	require.NoError(t, json.NewDecoder(res.Body).Decode(&getHostResp))
	require.NoError(t, res.Body.Close())
	require.Nil(t, listPoliciesResp.Policies)

	// /device/desktop is not accessible for free endpoints
	getDesktopResp := fleetDesktopResponse{}
	res = s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token+"/desktop", nil, http.StatusPaymentRequired)
	require.NoError(t, json.NewDecoder(res.Body).Decode(&getDesktopResp))
	require.NoError(t, res.Body.Close())
	require.Nil(t, getDesktopResp.FailingPolicies)

	// vulnerability severity filters (CVSS score, known exploit) are premium-only and must be
	// rejected with a missing-license error on the free-tier device software endpoint, rather
	// than being silently served.
	for _, premiumFilter := range []string{"min_cvss_score=1", "max_cvss_score=10", "exploit=true"} {
		res = s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token+"/software?vulnerable=true&"+premiumFilter, nil, http.StatusPaymentRequired)
		require.NoError(t, res.Body.Close())
	}

	// the (non-premium) vulnerable filter is still served on the free tier.
	res = s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token+"/software?vulnerable=true", nil, http.StatusOK)
	require.NoError(t, res.Body.Close())

	// the type filter is also served on the free tier, and validated.
	_, err = s.ds.UpdateHostSoftware(t.Context(), hosts[0].ID, []fleet.Software{
		{Name: "brave ext", Version: "1.0", Source: "chrome_extensions", ExtensionFor: "brave"},
		{Name: "edge ext", Version: "1.0", Source: "chrome_extensions", ExtensionFor: "edge"},
		{Name: "curl", Version: "1.0", Source: "deb_packages"},
	})
	require.NoError(t, err)
	for _, c := range softwareTypeFilterErrorCases {
		res = s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token+"/software", nil, http.StatusUnprocessableEntity, c.params...)
		require.Contains(t, extractServerErrorText(res.Body), c.reason)
	}
	res = s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token+"/software", nil, http.StatusPaymentRequired, "ai_tool", "true")
	require.NoError(t, res.Body.Close())
	res = s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token+"/software", nil, http.StatusOK, "source", "mcp_servers")
	require.NoError(t, res.Body.Close())
	var deviceSoftwareResp getDeviceSoftwareResponse
	res = s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token+"/software", nil, http.StatusOK,
		"source", "chrome_extensions", "extension_for", "brave,edge", "per_page", "1")
	require.NoError(t, json.NewDecoder(res.Body).Decode(&deviceSoftwareResp))
	require.NoError(t, res.Body.Close())
	require.Equal(t, 2, deviceSoftwareResp.Count)
	require.Len(t, deviceSoftwareResp.Software, 1)
	require.True(t, deviceSoftwareResp.Meta.HasNextResults)
}

// TestDefaultTransparencyURL tests that Fleet Free licensees are restricted to the default transparency url.
func (s *integrationTestSuite) TestDefaultTransparencyURL() {
	t := s.T()

	host, err := s.ds.NewHost(context.Background(), &fleet.Host{
		DetailUpdatedAt: time.Now(),
		LabelUpdatedAt:  time.Now(),
		PolicyUpdatedAt: time.Now(),
		SeenTime:        time.Now().Add(-1 * time.Minute),
		OsqueryHostID:   ptr.String(t.Name()),
		NodeKey:         ptr.String(t.Name()),
		UUID:            uuid.New().String(),
		Hostname:        fmt.Sprintf("%sfoo.local", t.Name()),
		Platform:        "darwin",
	})
	require.NoError(t, err)

	// create device token for host
	token := "token_test_default_transparency_url"
	require.NoError(t, s.ds.SetOrUpdateDeviceAuthToken(t.Context(), host.ID, token))

	// confirm initial default url
	acResp := appConfigResponse{}
	s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
	require.NotNil(t, acResp)
	require.Equal(t, fleet.DefaultTransparencyURL, acResp.FleetDesktop.TransparencyURL)

	// confirm device endpoint returns initial default url
	deviceResp := &transparencyURLResponse{}
	rawResp := s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token+"/transparency", nil, http.StatusTemporaryRedirect)
	json.NewDecoder(rawResp.Body).Decode(deviceResp) //nolint:errcheck
	rawResp.Body.Close()                             //nolint:errcheck
	require.NoError(t, deviceResp.Err)
	require.Equal(t, fleet.DefaultTransparencyURL, rawResp.Header.Get("Location"))

	// empty string applies default url
	acResp = appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{"fleet_desktop": {"transparency_url":""}}`), http.StatusOK, &acResp)
	require.NotNil(t, acResp)
	require.Equal(t, fleet.DefaultTransparencyURL, acResp.FleetDesktop.TransparencyURL)

	// device endpoint returns default url
	deviceResp = &transparencyURLResponse{}
	rawResp = s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token+"/transparency", nil, http.StatusTemporaryRedirect)
	json.NewDecoder(rawResp.Body).Decode(deviceResp) //nolint:errcheck
	rawResp.Body.Close()                             //nolint:errcheck
	require.NoError(t, deviceResp.Err)
	require.Equal(t, fleet.DefaultTransparencyURL, rawResp.Header.Get("Location"))

	// modify transparency url with custom url fails
	acResp = appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", fleet.AppConfig{FleetDesktop: fleet.FleetDesktopSettings{TransparencyURL: "customURL"}}, http.StatusUnprocessableEntity, &acResp)

	// device endpoint still returns default url
	deviceResp = &transparencyURLResponse{}
	rawResp = s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token+"/transparency", nil, http.StatusTemporaryRedirect)
	json.NewDecoder(rawResp.Body).Decode(deviceResp) //nolint:errcheck
	rawResp.Body.Close()                             //nolint:errcheck
	require.NoError(t, deviceResp.Err)
	require.Equal(t, fleet.DefaultTransparencyURL, rawResp.Header.Get("Location"))
}

func clearRedisKey(t *testing.T, redisPool fleet.RedisPool, key string) {
	conn := redis.ConfigureDoer(redisPool, redisPool.Get())
	defer conn.Close()

	_, err := conn.Do("DEL", key)
	require.NoError(t, err)
}

func clearRedisKeys(t *testing.T, redisPool fleet.RedisPool, pattern string) {
	keys, err := redis.ScanKeys(redisPool, pattern, 100)
	require.NoError(t, err)
	for _, key := range keys {
		clearRedisKey(t, redisPool, key)
	}
}

func redisKeyExists(t *testing.T, redisPool fleet.RedisPool, key string) bool {
	conn := redis.ConfigureDoer(redisPool, redisPool.Get())
	defer conn.Close()

	exists, err := redigo.Bool(conn.Do("EXISTS", key))
	require.NoError(t, err)
	return exists
}

func (s *integrationTestSuite) TestRateLimitOfEndpoints() {
	headers := map[string]string{
		"X-Forwarded-For": "1.2.3.4",
	}

	// Clear any previous usage of forgot_password in the test suite to start from scatch.
	clearKeys := func() {
		clearRedisKeys(s.T(), s.redisPool, "ratelimit::forgot_password:*")
	}
	clearKeys()
	s.T().Cleanup(clearKeys)

	testCases := []struct {
		endpoint string
		verb     string
		payload  interface{}
		burst    int
		status   int
	}{
		{
			endpoint: "/api/latest/fleet/forgot_password",
			verb:     "POST",
			payload:  forgotPasswordRequest{Email: "some@one.com"},
			burst:    forgotPasswordRateLimitMaxBurst + 1,
			status:   http.StatusAccepted,
		},
	}

	// Mock working SMTP for password reset
	config, err := s.ds.AppConfig(context.Background())
	require.NoError(s.T(), err)
	config.SMTPSettings.SMTPConfigured = true
	require.NoError(s.T(), s.ds.SaveAppConfig(context.Background(), config))

	for _, tCase := range testCases {
		b, err := json.Marshal(tCase.payload)
		require.NoError(s.T(), err)

		for i := 0; i < tCase.burst; i++ {
			s.DoRawWithHeaders(tCase.verb, tCase.endpoint, b, tCase.status, headers).Body.Close()
		}
		s.DoRawWithHeaders(tCase.verb, tCase.endpoint, b, http.StatusTooManyRequests, headers).Body.Close()
	}

	// Disable it again because integration tests leak state like a sieve
	config, err = s.ds.AppConfig(context.Background())
	require.NoError(s.T(), err)
	config.SMTPSettings.SMTPConfigured = false
	require.NoError(s.T(), s.ds.SaveAppConfig(context.Background(), config))
}

// clearErrorReportLimits resets the error report quota of the hosts and the quota shared by all hosts, now and when
// the test ends. They are kept in Redis, where they outlive the test and the database that the host IDs come from.
func clearErrorReportLimits(t *testing.T, redisPool fleet.RedisPool, hostIDs ...uint) {
	clearKeys := func() {
		clearRedisKey(t, redisPool, "ratelimit::device_error_report_total")
		for _, id := range hostIDs {
			clearRedisKey(t, redisPool, fmt.Sprintf("ratelimit::device_error_report:%d", id))
		}
	}
	clearKeys()
	t.Cleanup(clearKeys)
}

func (s *integrationTestSuite) TestErrorReportingLimits() {
	t := s.T()

	hosts := s.createHosts(t)
	path := func(token string) string { return "/api/latest/fleet/device/" + token + "/debug/errors" }
	const tokenA, tokenB = "error_limits_a", "error_limits_b"
	require.NoError(t, s.ds.SetOrUpdateDeviceAuthToken(t.Context(), hosts[0].ID, tokenA))
	require.NoError(t, s.ds.SetOrUpdateDeviceAuthToken(t.Context(), hosts[1].ID, tokenB))
	clearErrorReportLimits(t, s.redisPool, hosts[0].ID, hosts[1].ID)
	t.Cleanup(func() { s.Do("GET", "/debug/errors", nil, http.StatusOK, "flush", "true") })

	// an oversized body is rejected
	large := fmt.Appendf(nil, `{"error_message": %q}`, strings.Repeat("a", 65*1024))
	s.DoRawNoAuth("POST", path(tokenA), large, http.StatusRequestEntityTooLarge).Body.Close()

	// so is deeply nested additional info
	nested := `{"error_additional_info": ` + strings.Repeat(`{"a":`, 100) + "1" + strings.Repeat("}", 101)
	s.DoRawNoAuth("POST", path(tokenA), []byte(nested), http.StatusBadRequest).Body.Close()

	for i := range 10 {
		body := fmt.Appendf(nil, `{"error_message": "message %d"}`, i)
		s.DoRawNoAuth("POST", path(tokenA), body, http.StatusOK).Body.Close()
	}
	res := s.DoRawNoAuth("POST", path(tokenA), []byte("{}"), http.StatusTooManyRequests)
	res.Body.Close()
	require.NotEmpty(t, res.Header.Get("Retry-After"))

	// other hosts have their own quota
	s.DoRawNoAuth("POST", path(tokenB), []byte("{}"), http.StatusOK).Body.Close()
}

func (s *integrationTestSuite) TestErrorReportingTotalLimit() {
	t := s.T()

	hosts := s.createHosts(t, "debian", "rhel", "ubuntu", "windows", "darwin")
	tokens := make([]string, len(hosts))
	hostIDs := make([]uint, len(hosts))
	for i, h := range hosts {
		tokens[i] = fmt.Sprintf("error_total_limit_%d", i)
		hostIDs[i] = h.ID
		require.NoError(t, s.ds.SetOrUpdateDeviceAuthToken(t.Context(), h.ID, tokens[i]))
	}
	clearErrorReportLimits(t, s.redisPool, hostIDs...)
	t.Cleanup(func() { s.Do("GET", "/debug/errors", nil, http.StatusOK, "flush", "true") })

	client := fleethttp.NewClient()
	var sent int
	post := func(host int) (status int, retryAfter string) {
		sent++
		body := fmt.Appendf(nil, `{"error_message": "total limit %d"}`, sent)
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
			s.server.URL+"/api/latest/fleet/device/"+tokens[host]+"/debug/errors", bytes.NewReader(body))
		require.NoError(t, err)
		res, err := client.Do(req)
		require.NoError(t, err)
		res.Body.Close()
		return res.StatusCode, res.Header.Get("Retry-After")
	}
	postN := func(host, n, wantStatus int) {
		for i := range n {
			status, _ := post(host)
			require.Equal(t, wantStatus, status, "host %d, report %d", host, i+1)
		}
	}

	// The shared quota allows 30 at once, then one more every 6 seconds.
	start := time.Now()

	// host 0 goes over its own quota of 10; the refused reports must not use the shared quota
	postN(0, 10, http.StatusOK)
	postN(0, 5, http.StatusTooManyRequests)

	// so hosts 1 and 2 can still use the 20 shared slots that are left
	postN(1, 10, http.StatusOK)
	postN(2, 10, http.StatusOK)

	// hosts 3 and 4 have their own quota left, but the shared one is used up
	for _, host := range []int{3, 4} {
		for {
			status, retryAfter := post(host)
			if status == http.StatusOK {
				// only a slot that came back while the test ran
				refilled := int(time.Since(start) / (6 * time.Second))
				require.Positive(t, refilled, "host %d got a report through the full shared quota", host)
				start = start.Add(6 * time.Second)
				continue
			}
			require.Equal(t, http.StatusTooManyRequests, status, "host %d", host)
			require.NotEmpty(t, retryAfter, "host %d", host)
			break
		}
	}

	// the two quotas are kept under separate keys
	require.True(t, redisKeyExists(t, s.redisPool, fmt.Sprintf("ratelimit::device_error_report:%d", hosts[0].ID)))
	require.True(t, redisKeyExists(t, s.redisPool, "ratelimit::device_error_report_total"))
}

func (s *integrationTestSuite) TestErrorReporting() {
	t := s.T()

	hosts := s.createHosts(t)
	token := "much_valid"
	require.NoError(t, s.ds.SetOrUpdateDeviceAuthToken(t.Context(), hosts[0].ID, token))
	clearErrorReportLimits(t, s.redisPool, hosts[0].ID)

	// invalid token is unauthorized
	res := s.DoRawNoAuth("POST", "/api/latest/fleet/device/no_such_token/debug/errors", []byte("{}"), http.StatusUnauthorized)
	res.Body.Close()

	// invalid request body is a bad request
	res = s.DoRawNoAuth("POST", "/api/latest/fleet/device/"+token+"/debug/errors", []byte("{},{}"), http.StatusBadRequest)
	res.Body.Close()

	data := make(map[string]interface{})
	for i := range (fleet.MaxFleetdErrorReportSize + 1024) / 20 {
		key := fmt.Sprintf("key%d", i)
		value := fmt.Sprintf("value%d", i)
		data[key] = value
	}

	jsonData, err := json.Marshal(data)
	require.NoError(t, err)
	res = s.DoRawNoAuth("POST", "/api/latest/fleet/device/"+token+"/debug/errors", jsonData, http.StatusRequestEntityTooLarge)
	res.Body.Close()

	// the token is checked before the oversized body is read
	res = s.DoRawNoAuth("POST", "/api/latest/fleet/device/no_such_token/debug/errors", jsonData, http.StatusUnauthorized)
	res.Body.Close()

	res = s.DoRawNoAuth("POST", "/api/latest/fleet/device/"+token+"/debug/errors", []byte("{}"), http.StatusOK)
	res.Body.Close()

	// Clear errors in error store
	s.Do("GET", "/debug/errors", nil, http.StatusOK, "flush", "true")

	testTime, err := time.Parse(time.RFC3339, "1969-06-19T21:44:05Z")
	require.NoError(t, err)
	ferr := fleet.FleetdError{
		Vital:               true,
		ErrorSource:         "orbit",
		ErrorSourceVersion:  "1.1.1",
		ErrorTimestamp:      testTime,
		ErrorMessage:        "test message",
		ErrorAdditionalInfo: map[string]any{"foo": "bar"},
	}
	errBytes, err := json.Marshal(ferr)
	require.NoError(t, err)
	res = s.DoRawNoAuth("POST", "/api/latest/fleet/device/"+token+"/debug/errors", errBytes, http.StatusOK)
	res.Body.Close()
	time.Sleep(100 * time.Millisecond) // give time for the error to be saved

	// Check that error was logged.
	var errors []map[string]interface{}
	s.DoJSON("GET", "/debug/errors", nil, http.StatusOK, &errors)
	require.Len(t, errors, 1)
	expectedCount := 1

	checkError := func(errorItem map[string]interface{}, expectedCount int) {
		assert.EqualValues(t, expectedCount, errorItem["count"])
		errChain, ok := errorItem["chain"].([]interface{})
		require.True(t, ok, fmt.Sprintf("%T", errorItem["chain"]))
		require.Len(t, errChain, 2)
		errChain0, ok := errChain[0].(map[string]interface{})
		require.True(t, ok, fmt.Sprintf("%T", errChain[0]))
		assert.EqualValues(t, "test message", errChain0["message"])
		errChain1, ok := errChain[1].(map[string]interface{})
		require.True(t, ok, fmt.Sprintf("%T", errChain[1]))

		// Check that the exact fleetd error can be retrieved.
		b, err := json.Marshal(errChain1["data"])
		require.NoError(t, err)
		var receivedErr fleet.FleetdError
		require.NoError(t, json.Unmarshal(b, &receivedErr))
		assert.EqualValues(t, ferr, receivedErr)
	}
	checkError(errors[0], expectedCount)

	// Make sure metadata is present when error is aggregated.
	srvCtx := s.server.Config.BaseContext(nil)
	aggRaw, err := ctxerr.Aggregate(srvCtx)
	require.NoError(t, err)
	var errorAgg []ctxerr.ErrorAgg
	require.NoError(t, json.Unmarshal(aggRaw, &errorAgg))
	require.Len(t, errorAgg, 1)
	assert.EqualValues(t, expectedCount, errorAgg[0].Count)
	var receivedErr fleet.FleetdError
	require.NoError(t, json.Unmarshal(errorAgg[0].Metadata, &receivedErr))
	assert.EqualValues(t, ferr.ErrorSource, receivedErr.ErrorSource)
	assert.EqualValues(t, ferr.ErrorSourceVersion, receivedErr.ErrorSourceVersion)
	assert.EqualValues(t, ferr.ErrorMessage, receivedErr.ErrorMessage)
	assert.EqualValues(t, ferr.ErrorAdditionalInfo, receivedErr.ErrorAdditionalInfo)
	assert.NotEqual(t, ferr.ErrorTimestamp, receivedErr.ErrorTimestamp) // not included

	// Sending error again should increment the count.
	res = s.DoRawNoAuth("POST", "/api/latest/fleet/device/"+token+"/debug/errors", errBytes, http.StatusOK)
	res.Body.Close()
	expectedCount++

	// Changing the timestamp should only increment the count.
	testTime2, err := time.Parse(time.RFC3339, "2024-10-30T09:44:05Z")
	require.NoError(t, err)
	ferr = fleet.FleetdError{
		Vital:               true,
		ErrorSource:         "orbit",
		ErrorSourceVersion:  "1.1.1",
		ErrorTimestamp:      testTime2,
		ErrorMessage:        "test message",
		ErrorAdditionalInfo: map[string]any{"foo": "bar"},
	}
	errBytes, err = json.Marshal(ferr)
	require.NoError(t, err)
	res = s.DoRawNoAuth("POST", "/api/latest/fleet/device/"+token+"/debug/errors", errBytes, http.StatusOK)
	res.Body.Close()
	expectedCount++
	time.Sleep(100 * time.Millisecond) // give time for the error(s) to be saved

	// Check that error was logged.
	s.DoJSON("GET", "/debug/errors", nil, http.StatusOK, &errors)
	require.Len(t, errors, 1)
	checkError(errors[0], expectedCount)

	// Changing vital flag should NOT create a new error, but will overwrite the existing one.
	ferr = fleet.FleetdError{
		Vital:               false,
		ErrorSource:         "orbit",
		ErrorSourceVersion:  "1.1.1",
		ErrorTimestamp:      testTime,
		ErrorMessage:        "test message",
		ErrorAdditionalInfo: map[string]any{"foo": "bar"},
	}
	errBytes, err = json.Marshal(ferr)
	require.NoError(t, err)
	res = s.DoRawNoAuth("POST", "/api/latest/fleet/device/"+token+"/debug/errors", errBytes, http.StatusOK)
	res.Body.Close()
	expectedCount++
	time.Sleep(100 * time.Millisecond) // give time for the error(s) to be saved

	aggRaw, err = ctxerr.Aggregate(srvCtx)
	require.NoError(t, err)
	errorAgg = nil
	require.NoError(t, json.Unmarshal(aggRaw, &errorAgg))
	require.Len(t, errorAgg, 1)
	assert.EqualValues(t, expectedCount, errorAgg[0].Count)
	// Since the error is not vital, the metadata should be empty.
	assert.Empty(t, string(errorAgg[0].Metadata))

	// Changing additional info should create a new error
	ferr = fleet.FleetdError{
		Vital:               true,
		ErrorSource:         "orbit",
		ErrorSourceVersion:  "1.1.1",
		ErrorTimestamp:      testTime,
		ErrorMessage:        "test message",
		ErrorAdditionalInfo: map[string]any{"foo": "bar2"},
	}
	errBytes, err = json.Marshal(ferr)
	require.NoError(t, err)
	res = s.DoRawNoAuth("POST", "/api/latest/fleet/device/"+token+"/debug/errors", errBytes, http.StatusOK)
	res.Body.Close()
	time.Sleep(100 * time.Millisecond) // give time for the error(s) to be saved

	s.DoJSON("GET", "/debug/errors", nil, http.StatusOK, &errors)
	require.Len(t, errors, 2)
}

func (s *integrationEnterpriseTestSuite) TestRateLimitOfDesktopEndpoints() {
	createHostAndDeviceToken(s.T(), s.ds, "valid_token")

	// Clear any previous usage of forgot_password in the test suite to start from scatch.
	clearKeys := func() {
		clearRedisKey(s.T(), s.redisPool, "ipbanner::{127.0.0.1}::banned")
		clearRedisKey(s.T(), s.redisPool, "ipbanner::{127.0.0.1}::count")
	}
	clearKeys()
	s.T().Cleanup(clearKeys)

	allowedConsecutiveFailuresCount := 4
	allowedConsecutiveFailuresTimeWindow := 2 * time.Second
	banDuration := 2 * time.Second
	redis.SetIPBannerTestValues(allowedConsecutiveFailuresCount, allowedConsecutiveFailuresTimeWindow, banDuration)
	s.T().Cleanup(redis.UnsetIPBannerTestValues)

	// Test that consecutive invalid requests get banned (for IP=127.0.0.1).
	// Test different endpoints coming from the same IP.
	s.DoRawNoAuth("GET", "/api/latest/fleet/device/invalid_token/desktop", nil, http.StatusUnauthorized).Body.Close()
	s.DoRawNoAuth("POST", "/api/latest/fleet/device/invalid_token/refetch", nil, http.StatusUnauthorized).Body.Close()
	s.DoRawNoAuth("GET", "/api/latest/fleet/device/invalid_token/transparency", nil, http.StatusUnauthorized).Body.Close()
	s.DoRawNoAuth("HEAD", "/api/latest/fleet/device/invalid_token/ping", nil, http.StatusUnauthorized).Body.Close()

	// A valid request from another IP does not clear the status of the IP 127.0.0.1 (banned).
	s.DoRawWithHeaders("GET", "/api/latest/fleet/device/valid_token/desktop", nil, http.StatusOK, map[string]string{
		"X-Forwarded-For": "1.2.3.4",
	}).Body.Close()
	// 127.0.0.1 IP should be banned.
	s.DoRawNoAuth("GET", "/api/latest/fleet/device/invalid_token/desktop", nil, http.StatusTooManyRequests).Body.Close()
	s.DoRawNoAuth("GET", "/api/latest/fleet/device/invalid_token/desktop", nil, http.StatusTooManyRequests).Body.Close()
	// Wait for the ban window to finish, which should clear the ban on the IP.
	time.Sleep(banDuration + 500*time.Millisecond)
	s.DoRawNoAuth("GET", "/api/latest/fleet/device/invalid_token/desktop", nil, http.StatusUnauthorized).Body.Close()

	// Clear rate limiting.
	clearKeys()

	// Test that a successful request clears the failing count.
	for range allowedConsecutiveFailuresCount - 1 {
		s.DoRawNoAuth("GET", "/api/latest/fleet/device/invalid_token/desktop", nil, http.StatusUnauthorized).Body.Close()
	}
	// Valid request clears the failing count.
	s.DoRawNoAuth("GET", "/api/latest/fleet/device/valid_token/desktop", nil, http.StatusOK).Body.Close()
	// A new failing request is not banned.
	s.DoRawNoAuth("GET", "/api/latest/fleet/device/invalid_token/desktop", nil, http.StatusUnauthorized).Body.Close()

	// Test that consecutive invalid requests in a time window bigger than the configured one does not ban the IP (for IP=127.0.0.1).
	// Test different endpoints coming from the same IP.
	s.DoRawNoAuth("GET", "/api/latest/fleet/device/invalid_token/desktop", nil, http.StatusUnauthorized).Body.Close()
	s.DoRawNoAuth("POST", "/api/latest/fleet/device/invalid_token/refetch", nil, http.StatusUnauthorized).Body.Close()
	time.Sleep(allowedConsecutiveFailuresTimeWindow + 500*time.Millisecond)
	s.DoRawNoAuth("GET", "/api/latest/fleet/device/invalid_token/transparency", nil, http.StatusUnauthorized).Body.Close()
	s.DoRawNoAuth("HEAD", "/api/latest/fleet/device/invalid_token/ping", nil, http.StatusUnauthorized).Body.Close()
	// A new failing request is not banned.
	s.DoRawNoAuth("GET", "/api/latest/fleet/device/invalid_token/desktop", nil, http.StatusUnauthorized).Body.Close()
}

func (s *integrationEnterpriseTestSuite) TestAlternativeBrowserHostSetting() {
	t := s.T()

	token := "valid_token"
	createHostAndDeviceToken(s.T(), s.ds, token)

	acResp := appConfigResponse{}
	s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
	require.NotNil(t, acResp)

	getDesktopResp := fleetDesktopResponse{}
	res := s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token+"/desktop", nil, http.StatusOK)
	require.NoError(t, json.NewDecoder(res.Body).Decode(&getDesktopResp))
	require.NoError(t, res.Body.Close())
	require.Equal(t, acResp.FleetDesktop.AlternativeBrowserHost, getDesktopResp.AlternativeBrowserHost)

	originalHost := acResp.FleetDesktop.AlternativeBrowserHost
	t.Cleanup(func() {
		s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(fmt.Sprintf(
			`{"fleet_desktop": {"alternative_browser_host": %q}}`, originalHost)), http.StatusOK, &appConfigResponse{})
	})

	acResp = appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{"fleet_desktop": {"alternative_browser_host":"althost"}}`), http.StatusOK, &acResp)
	require.NotNil(t, acResp)

	getDesktopResp = fleetDesktopResponse{}
	res = s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token+"/desktop", nil, http.StatusOK)
	require.NoError(t, json.NewDecoder(res.Body).Decode(&getDesktopResp))
	require.NoError(t, res.Body.Close())
	require.Equal(t, "althost", getDesktopResp.AlternativeBrowserHost)
}

// requireSSORequired asserts whether res carries the marker the "My device" page
// keys off of to start the Fleet Desktop SSO flow.
func requireSSORequired(t *testing.T, res *http.Response, want bool) {
	t.Helper()
	defer res.Body.Close()

	var body struct {
		SSORequired bool `json:"sso_required"`
	}
	require.NoError(t, json.NewDecoder(res.Body).Decode(&body))
	require.Equal(t, want, body.SSORequired)
}

// enableFleetDesktopSSO turns the setting on with a placeholder IdP, and turns
// both back off when the test ends.
func (s *integrationEnterpriseTestSuite) enableFleetDesktopSSO(metadataURL string) {
	t := s.T()

	t.Cleanup(func() {
		s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
			"fleet_desktop": { "sso_enabled": false },
			"mdm": { "end_user_authentication": { "entity_id": "", "idp_name": "", "metadata_url": "" } }
		}`), http.StatusOK, &appConfigResponse{})
	})

	var acResp appConfigResponse
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(fmt.Sprintf(`{
		"mdm": {
			"end_user_authentication": {
				"entity_id": "mdm.test.com",
				"idp_name": "SimpleSAML",
				"metadata_url": %q
			}
		},
		"fleet_desktop": { "sso_enabled": true }
	}`, metadataURL)), http.StatusOK, &acResp)
	require.True(t, acResp.FleetDesktop.SSOEnabled)
}

func (s *integrationEnterpriseTestSuite) TestFleetDesktopSSOGate() {
	t := s.T()
	ctx := t.Context()

	token := "desktop_sso_gate_token"
	host := createHostAndDeviceToken(t, s.ds, token)
	clearErrorReportLimits(t, s.redisPool, host.ID)

	// baseline: with the setting off the device page needs nothing but the token
	s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token, nil, http.StatusOK).Body.Close()

	s.enableFleetDesktopSSO("https://idp.example.com/metadata")

	// no session cookie: the SPA is told to sign in rather than that its URL is bad
	requireSSORequired(t, s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token, nil, http.StatusUnauthorized), true)
	requireSSORequired(t, s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token+"/policies", nil, http.StatusUnauthorized), true)
	requireSSORequired(t, s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token+"/software", nil, http.StatusUnauthorized), true)

	// a session ID that matches nothing is no better than no cookie at all
	requireSSORequired(t, s.DoRawWithHeaders("GET", "/api/latest/fleet/device/"+token, nil, http.StatusUnauthorized,
		map[string]string{"Cookie": cookieNameDeviceSSOSession + "=not-a-session"}), true)

	// an invalid token is still an invalid token: signing in would not fix it
	requireSSORequired(t, s.DoRawNoAuth("GET", "/api/latest/fleet/device/no_such_token", nil, http.StatusUnauthorized), false)

	// the exempt endpoints answer exactly as they do with the setting off
	s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token+"/desktop", nil, http.StatusOK).Body.Close()
	s.DoRawNoAuth("HEAD", "/api/latest/fleet/device/"+token+"/ping", nil, http.StatusOK).Body.Close()
	s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token+"/transparency", nil, http.StatusTemporaryRedirect).Body.Close()
	s.DoRawNoAuth("POST", "/api/latest/fleet/device/"+token+"/debug/errors", []byte("{}"), http.StatusOK).Body.Close()
	// The tray app's migration dialog posts this with the token alone. Apple MDM is
	// not configured in this suite, so it stops at that check -- which is the point:
	// it got past the gate rather than being told to sign in.
	requireSSORequired(t, s.DoRawNoAuth("POST", "/api/latest/fleet/device/"+token+"/migrate_mdm", nil, http.StatusBadRequest), false)

	// the orbit endpoints authenticate on their own middleware and are untouched
	s.DoRawNoAuth("POST", "/api/fleet/orbit/config", []byte(`{"orbit_node_key":"no_such_key"}`), http.StatusUnauthorized).Body.Close()

	// a host still in Setup Experience is carved out: an IdP prompt inside Setup
	// Assistant is the failure this feature exists to retire
	require.NoError(t, s.ds.SetHostAwaitingConfiguration(ctx, host.UUID, true))
	s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token, nil, http.StatusOK).Body.Close()

	// and once Setup Experience is done, the next visit is gated again
	require.NoError(t, s.ds.SetHostAwaitingConfiguration(ctx, host.UUID, false))
	requireSSORequired(t, s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token, nil, http.StatusUnauthorized), true)
}

func (s *integrationEnterpriseTestSuite) TestFleetDesktopSSOGateEndToEnd() {
	t := s.T()

	if _, ok := os.LookupEnv("SAML_IDP_TEST"); !ok {
		t.Skip("SSO tests are disabled")
	}

	token := "desktop_sso_e2e_token" //nolint:gosec // G101: test value, not a real credential
	createHostAndDeviceToken(t, s.ds, token)

	otherToken := "desktop_sso_e2e_other_token" //nolint:gosec // G101: test value, not a real credential
	otherHost := test.NewHost(t, s.ds, t.Name()+"-other.local", "", t.Name()+"-other", uuid.New().String(), time.Now())
	createDeviceTokenForHost(t, s.ds, otherHost.ID, otherToken)

	var acResp appConfigResponse
	s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
	originalServerURL := acResp.ServerSettings.ServerURL
	t.Cleanup(func() {
		s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(fmt.Sprintf(
			`{"server_settings": {"server_url": %q}}`, originalServerURL)), http.StatusOK, &appConfigResponse{})
	})
	s.DoJSON("PATCH", "/api/latest/fleet/config",
		json.RawMessage(`{"server_settings": {"server_url": "https://localhost:8080"}}`), http.StatusOK, &acResp)

	s.enableFleetDesktopSSO(testSAMLIDPMetadataURL)

	// refused before signing in
	requireSSORequired(t, s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+token, nil, http.StatusUnauthorized), true)

	res := s.LoginDeviceSSOUser("sso_user", "user123#", token)
	var sessionCookie *http.Cookie
	for _, c := range res.Cookies() {
		if c.Name == cookieNameDeviceSSOSession {
			sessionCookie = c
		}
	}
	require.NotNil(t, sessionCookie)
	require.NotEmpty(t, sessionCookie.Value)

	// admitted with the session the callback minted
	sessionHeader := map[string]string{"Cookie": cookieNameDeviceSSOSession + "=" + sessionCookie.Value}
	s.DoRawWithHeaders("GET", "/api/latest/fleet/device/"+token, nil, http.StatusOK, sessionHeader).Body.Close()

	// but only for the host it was minted for: the same browser holding this
	// cookie cannot open another device's page
	requireSSORequired(t, s.DoRawWithHeaders("GET", "/api/latest/fleet/device/"+otherToken, nil,
		http.StatusUnauthorized, sessionHeader), true)
}
