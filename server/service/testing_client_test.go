package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/WatchBeam/clock"
	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	shared_mdm "github.com/fleetdm/fleet/v4/pkg/mdm"
	"github.com/fleetdm/fleet/v4/pkg/profilegenerator/llm"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/datastore/redis/redistest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/live_query/live_query_mock"
	notifications_api "github.com/fleetdm/fleet/v4/server/notifications/api"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/fleetdm/fleet/v4/server/pubsub"
	"github.com/fleetdm/fleet/v4/server/service/redis_key_value"
	"github.com/fleetdm/fleet/v4/server/test"
	fleet_httptest "github.com/fleetdm/fleet/v4/server/test/httptest"
	"github.com/ghodss/yaml"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

// testSAMLIDPBaseURL is the SAML IDP base URL, read from FLEET_SAML_IDP_HTTP_PORT (defaults to http://localhost:9080).
var (
	testSAMLIDPBaseURL     = getTestSAMLIDPBaseURL()
	testSAMLIDPMetadataURL = testSAMLIDPBaseURL + "/simplesaml/saml2/idp/metadata.php"
	testSAMLIDPSSOURL      = testSAMLIDPBaseURL + "/simplesaml/saml2/idp/SSOService.php"
	testSAMLIDPSLOURL      = testSAMLIDPBaseURL + "/simplesaml/saml2/idp/SingleLogoutService.php"
)

func getTestSAMLIDPBaseURL() string {
	if port := os.Getenv("FLEET_SAML_IDP_HTTP_PORT"); port != "" {
		return "http://localhost:" + port
	}
	return "http://localhost:9080"
}

type withDS struct {
	s       *suite.Suite
	ds      *mysql.Datastore
	dbConns *common_mysql.DBConnections
}

func (ts *withDS) SetupSuite(dbName string) {
	t := ts.s.T()
	ts.ds, ts.dbConns = mysqltest.CreateNamedMySQLDSWithConns(t, dbName)
	// remove any migration-created labels
	mysqltest.ExecAdhocSQL(t, ts.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(context.Background(), `DELETE FROM labels`)
		return err
	})
	test.AddBuiltinLabels(t, ts.ds)

	// setup the required fields on AppConfig
	appConf, err := ts.ds.AppConfig(context.Background())
	require.NoError(t, err)
	appConf.OrgInfo.OrgName = "FleetTest"
	appConf.ServerSettings.ServerURL = "https://example.org"
	err = ts.ds.SaveAppConfig(context.Background(), appConf)
	require.NoError(t, err)
}

func (ts *withDS) TearDownSuite() {
	ts.ds.Close()
}

type withServer struct {
	withDS

	server           *httptest.Server
	users            map[string]fleet.User
	token            string
	cachedAdminToken string

	cachedTokensMu sync.Mutex
	cachedTokens   map[string]string // email -> auth token

	lq *live_query_mock.MockLiveQuery

	redisPool fleet.RedisPool

	fleetSvc fleet.Service

	notificationsSvc      notifications_api.Service
	patchNotificationKind PatchNotificationKind

	// aiProvider stands in for the customer's AI provider, and aiProviderCheckedKeys is the key each check used.
	aiProvider            fakeAIProviderClient
	aiProviderCheckedKeys []string
	// aiProfileGenerator stands in for generation with the customer's AI provider, and aiProfileGeneratorKeys is the
	// key each generator was made with.
	aiProfileGenerator     fakeAIProfileGenerator
	aiProfileGeneratorKeys []string
}

// aiProviderClientFactory gives the suite's server a fake AI provider, so saving ai_provider never reaches a real one.
func (ts *withServer) aiProviderClientFactory() func(llm.Provider, string) (llm.Client, error) {
	return func(_ llm.Provider, key string) (llm.Client, error) {
		ts.aiProviderCheckedKeys = append(ts.aiProviderCheckedKeys, key)
		return &ts.aiProvider, nil
	}
}

func (ts *withServer) aiProfileGeneratorFactory() func(fleet.AIProviderSettings, string) (fleet.AIProfileGenerator, error) {
	return func(_ fleet.AIProviderSettings, key string) (fleet.AIProfileGenerator, error) {
		ts.aiProfileGeneratorKeys = append(ts.aiProfileGeneratorKeys, key)
		return &ts.aiProfileGenerator, nil
	}
}

func (ts *withServer) SetupSuite(dbName string) {
	ts.withDS.SetupSuite(dbName)

	rs := pubsub.NewInmemQueryResults()
	cfg := config.TestConfig()
	cfg.Osquery.EnrollCooldown = 0
	redisPool := redistest.SetupRedis(ts.s.T(), "integration_core", false, false, false)
	opts := &TestServerOpts{
		Rs:          rs,
		Lq:          ts.lq,
		FleetConfig: &cfg,
		Pool:        redisPool,
		DBConns:     ts.dbConns,

		AIProviderClient:   ts.aiProviderClientFactory(),
		AIProfileGenerator: ts.aiProfileGeneratorFactory(),
	}
	if os.Getenv("FLEET_INTEGRATION_TESTS_DISABLE_LOG") != "" {
		opts.Logger = slog.New(slog.DiscardHandler)
	}
	users, server := RunServerForTestsWithDS(ts.s.T(), ts.ds, opts)
	ts.server = server
	ts.users = users
	ts.token = ts.getTestAdminToken()
	ts.cachedAdminToken = ts.token
	ts.redisPool = redisPool
	ts.notificationsSvc = opts.NotificationsSvc
	ts.patchNotificationKind = opts.PatchNotificationKind
}

func (ts *withServer) TearDownSuite() {
	ts.withDS.TearDownSuite()
}

func (ts *withServer) commonTearDownTest(t *testing.T) {
	// By setting DISABLE_TABLES_CLEANUP a developer can troubleshoot tests
	// by inspecting mysql tables.
	if os.Getenv("DISABLE_CLEANUP_TABLES") != "" {
		return
	}

	ctx := context.Background()

	u := ts.users["admin1@example.com"]
	filter := fleet.TeamFilter{User: &u}
	hosts, err := ts.ds.ListHosts(ctx, filter, fleet.HostListOptions{})
	require.NoError(t, err)
	for _, host := range hosts {
		_, err := ts.ds.UpdateHostSoftware(context.Background(), host.ID, nil)
		require.NoError(t, err)
		require.NoError(t, ts.ds.DeleteHost(ctx, host.ID))
	}

	teams, err := ts.ds.ListTeams(ctx, fleet.TeamFilter{User: &u}, fleet.ListOptions{})
	require.NoError(t, err)
	for _, tm := range teams {
		err := ts.ds.DeleteTeam(ctx, tm.ID)
		require.NoError(t, err)
	}

	mysqltest.ExecAdhocSQL(t, ts.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `DELETE FROM policies;`)
		return err
	})

	// Clean software installers in "No team" (the others are deleted in ts.ds.DeleteTeam above).
	mysqltest.ExecAdhocSQL(t, ts.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `DELETE FROM software_installers WHERE global_or_team_id = 0;`)
		if err != nil {
			return err
		}

		_, err = q.ExecContext(ctx, "DELETE FROM in_house_apps;")
		if err != nil {
			return err
		}

		_, err = q.ExecContext(ctx, "DELETE FROM vpp_apps;")
		if err != nil {
			return err
		}

		return nil
	})

	// Null label_id references in MDM profile/declaration label tables before deleting labels,
	// since the application layer now blocks label deletion while referenced by a profile.
	mysqltest.ExecAdhocSQL(t, ts.ds, func(q sqlx.ExtContext) error {
		if _, err := q.ExecContext(ctx, `UPDATE mdm_configuration_profile_labels SET label_id = NULL`); err != nil {
			return err
		}
		_, err := q.ExecContext(ctx, `UPDATE mdm_declaration_labels SET label_id = NULL`)
		return err
	})

	lbls, err := ts.ds.ListLabels(ctx, filter, fleet.ListOptions{}, false)
	require.NoError(t, err)
	for _, lbl := range lbls {
		if lbl.LabelType != fleet.LabelTypeBuiltIn {
			// Clear profile label associations first so DeleteLabel isn't blocked
			// by the FK constraint that prevents deleting referenced labels.
			mysqltest.ExecAdhocSQL(t, ts.ds, func(q sqlx.ExtContext) error {
				if _, err := q.ExecContext(ctx, `UPDATE mdm_configuration_profile_labels SET label_id = NULL WHERE label_id = ?`, lbl.ID); err != nil {
					return err
				}
				_, err := q.ExecContext(ctx, `UPDATE mdm_declaration_labels SET label_id = NULL WHERE label_id = ?`, lbl.ID)
				return err
			})
			err := ts.ds.DeleteLabel(ctx, lbl.ID)
			require.NoError(t, err)
		}
	}

	queries, _, _, _, err := ts.ds.ListQueries(ctx, fleet.ListQueryOptions{})
	require.NoError(t, err)
	queryIDs := make([]uint, 0, len(queries))
	for _, query := range queries {
		queryIDs = append(queryIDs, query.ID)
	}
	if len(queryIDs) > 0 {
		count, err := ts.ds.DeleteQueries(ctx, queryIDs)
		require.NoError(t, err)
		require.EqualValues(t, len(queries), count)
	}

	users, err := ts.ds.ListUsers(ctx, fleet.UserListOptions{})
	require.NoError(t, err)
	for _, u := range users {
		if _, ok := ts.users[u.Email]; !ok {
			err := ts.ds.DeleteUser(ctx, u.ID)
			require.NoError(t, err)
		}
	}

	// Clean scripts in "No team" (the others are deleted in ts.ds.DeleteTeam above).
	mysqltest.ExecAdhocSQL(t, ts.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `DELETE FROM scripts WHERE global_or_team_id = 0;`)
		return err
	})

	globalPolicies, err := ts.ds.ListGlobalPolicies(ctx, fleet.ListOptions{}, "")
	require.NoError(t, err)
	if len(globalPolicies) > 0 {
		var globalPolicyIDs []uint
		for _, gp := range globalPolicies {
			globalPolicyIDs = append(globalPolicyIDs, gp.ID)
		}
		_, err = ts.ds.DeleteGlobalPolicies(ctx, globalPolicyIDs)
		require.NoError(t, err)
	}

	// Do the software/titles cleanup.
	err = ts.ds.SyncHostsSoftware(ctx, time.Now())
	require.NoError(t, err)
	err = ts.ds.CleanupSoftwareTitles(ctx)
	require.NoError(t, err)
	err = ts.ds.SyncHostsSoftwareTitles(ctx, time.Now())
	require.NoError(t, err)

	// delete orphaned scripts
	mysqltest.ExecAdhocSQL(t, ts.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `DELETE FROM scripts`)
		return err
	})

	// delete orphaned host_script_results
	mysqltest.ExecAdhocSQL(t, ts.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `DELETE FROM host_script_results`)
		return err
	})

	mysqltest.ExecAdhocSQL(t, ts.ds, func(tx sqlx.ExtContext) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM vpp_tokens;")
		return err
	})

	mysqltest.ExecAdhocSQL(t, ts.ds, func(tx sqlx.ExtContext) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM secret_variables")
		return err
	})

	mysqltest.ExecAdhocSQL(t, ts.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, "DELETE FROM fleet_maintained_apps; ")
		return err
	})
	// Most tests reference FMAs by ID, and the expect the records to be inserted starting with 1, so we need to reset the auto increment.
	mysqltest.ExecAdhocSQL(t, ts.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, "ALTER TABLE fleet_maintained_apps AUTO_INCREMENT = 1;")
		return err
	})
	mysqltest.ExecAdhocSQL(t, ts.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, "DELETE FROM invites; ")
		return err
	})
	mysqltest.ExecAdhocSQL(t, ts.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, "DELETE FROM host_conditional_access")
		return err
	})
}

func (ts *withServer) Do(verb, path string, params interface{}, expectedStatusCode int, queryParams ...string) *http.Response {
	t := ts.s.T()

	j, err := json.Marshal(params)
	require.NoError(t, err)

	resp := ts.DoRaw(verb, path, j, expectedStatusCode, queryParams...)

	t.Cleanup(func() {
		resp.Body.Close()
	})
	return resp
}

func (ts *withServer) DoRawWithHeaders(
	verb string, path string, rawBytes []byte, expectedStatusCode int, headers map[string]string, queryParams ...string,
) *http.Response {
	opts := []fleethttp.ClientOpt{}
	if expectedStatusCode >= 300 && expectedStatusCode <= 399 {
		opts = append(opts, fleethttp.WithFollowRedir(false))
	}
	client := fleethttp.NewClient(opts...)
	return fleet_httptest.DoHTTPReq(ts.s.T(), client, decodeJSON, verb, rawBytes, ts.server.URL+path, headers, expectedStatusCode, queryParams...)
}

func decodeJSON(r io.Reader, v interface{}) error {
	return json.NewDecoder(r).Decode(v)
}

func (ts *withServer) DoRaw(verb string, path string, rawBytes []byte, expectedStatusCode int, queryParams ...string) *http.Response {
	return ts.DoRawWithHeaders(verb, path, rawBytes, expectedStatusCode, map[string]string{
		"Authorization": fmt.Sprintf("Bearer %s", ts.token),
	}, queryParams...)
}

func (ts *withServer) DoRawNoAuth(verb string, path string, rawBytes []byte, expectedStatusCode int, queryParams ...string) *http.Response {
	return ts.DoRawWithHeaders(verb, path, rawBytes, expectedStatusCode, nil, queryParams...)
}

func (ts *withServer) DoJSON(verb, path string, params interface{}, expectedStatusCode int, v interface{}, queryParams ...string) {
	resp := ts.Do(verb, path, params, expectedStatusCode, queryParams...)
	err := json.NewDecoder(resp.Body).Decode(v)
	require.NoError(ts.s.T(), err)
	if e, ok := v.(fleet.Errorer); ok {
		require.NoError(ts.s.T(), e.Error())
	}
}

func (ts *withServer) DoJSONWithoutAuth(verb, path string, params interface{}, expectedStatusCode int, v interface{}, queryParams ...string) {
	t := ts.s.T()
	rawBytes, err := json.Marshal(params)
	require.NoError(t, err)
	resp := ts.DoRawWithHeaders(verb, path, rawBytes, expectedStatusCode, map[string]string{}, queryParams...)
	t.Cleanup(func() {
		resp.Body.Close()
	})
	err = json.NewDecoder(resp.Body).Decode(v)
	require.NoError(ts.s.T(), err)
	if e, ok := v.(fleet.Errorer); ok {
		require.NoError(ts.s.T(), e.Error())
	}
}

func (ts *withServer) getTestAdminToken() string {
	testUser := testUsers["admin1"]

	// because the login endpoint is rate-limited, use the cached admin token
	// if available (if for some reason a test needs to logout the admin user,
	// then set cachedAdminToken = "" so that a new token is retrieved).
	if ts.cachedAdminToken == "" {
		ts.cachedAdminToken = ts.getTestToken(testUser.Email, testUser.PlaintextPassword)
	}
	return ts.cachedAdminToken
}

func (ts *withServer) setTokenForTest(t *testing.T, email, password string) {
	oldToken := ts.token
	t.Cleanup(func() {
		ts.token = oldToken
	})

	ts.token = ts.getCachedUserToken(email, password)
}

// getCachedUserToken returns the cached auth token for the given test user email.
// If it's not found, then a login request is performed and the token cached.
func (ts *withServer) getCachedUserToken(email, password string) string {
	ts.cachedTokensMu.Lock()
	defer ts.cachedTokensMu.Unlock()

	if ts.cachedTokens == nil {
		ts.cachedTokens = make(map[string]string)
	}

	token, ok := ts.cachedTokens[email]
	if !ok {
		token = ts.getTestToken(email, password)
		ts.cachedTokens[email] = token
	}
	return token
}

func (ts *withServer) getTestToken(email string, password string) string {
	return GetToken(ts.s.T(), email, password, ts.server.URL)
}

func GetToken(t *testing.T, email string, password string, serverURL string) string {
	params := fleet.LoginRequest{
		Email:    email,
		Password: password,
	}
	j, err := json.Marshal(&params)
	require.NoError(t, err)

	requestBody := io.NopCloser(bytes.NewBuffer(j))
	resp, err := http.Post(serverURL+"/api/latest/fleet/login", "application/json", requestBody)
	require.NoError(t, err)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)

	jsn := struct {
		User  *fleet.User         `json:"user"`
		Token string              `json:"token"`
		Err   []map[string]string `json:"errors,omitempty"`
	}{}
	err = json.NewDecoder(resp.Body).Decode(&jsn)
	require.NoError(t, err)
	require.Len(t, jsn.Err, 0)

	return jsn.Token
}

func (ts *withServer) applyConfig(spec []byte) {
	var appConfigSpec interface{}
	err := yaml.Unmarshal(spec, &appConfigSpec)
	require.NoError(ts.s.T(), err)

	ts.Do("PATCH", "/api/latest/fleet/config", appConfigSpec, http.StatusOK)
}

func (ts *withServer) getConfig() *appConfigResponse {
	var responseBody *appConfigResponse
	ts.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &responseBody)
	return responseBody
}

func (ts *withServer) applyTeamSpec(yamlSpec []byte) {
	var teamSpec any
	err := yaml.Unmarshal(yamlSpec, &teamSpec)
	require.NoError(ts.s.T(), err)

	specsReq := map[string]any{
		"specs": []any{teamSpec},
	}
	ts.Do("POST", "/api/latest/fleet/spec/fleets", specsReq, http.StatusOK)
}

func (ts *withServer) LoginSSOUser(username, password string) string {
	t := ts.s.T()
	res := ts.loginSSOUser(username, password, "/api/v1/fleet/sso", http.StatusOK)
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	return string(body)
}

// LoginMDMSSOUser initiates the MDM SSO flow, as Apple DEP enrollment would,
// for the device that presented deviceInfo (a base64 x-apple-aspen-deviceinfo).
func (ts *withServer) LoginMDMSSOUser(username, password, deviceInfo string) *http.Response {
	body, err := json.Marshal(initiateMDMSSORequest{Initiator: fleet.SSOInitiatorAppleMDMSSO, DeviceInfo: deviceInfo})
	require.NoError(ts.s.T(), err)
	res := ts.loginSSOUserWithBody(username, password, "/api/v1/fleet/mdm/sso", http.StatusSeeOther, body)
	return res
}

// LoginMDMSSOUserSetupExperience drives the Orbit Setup Experience MDM SSO flow
// (Linux/Windows), where the host UUID travels in the SSO request data and the
// callback binds the resulting IdP account to that host. Unlike
// LoginMDMSSOUser (Apple flow), the host UUID is known up front. The flow only
// opens for a device Fleet answered with END_USER_AUTH_REQUIRED, so the prompt
// is seeded first, as orbit enrollment does for real devices. An optional
// beforeCallback runs after the IdP sign-in but before the assertion reaches
// Fleet, so a test can change server state mid-flow. Returns the callback
// response (a redirect).
func (ts *withServer) LoginMDMSSOUserSetupExperience(username, password, hostUUID string, beforeCallback ...func()) *http.Response {
	ts.SeedEndUserAuthPrompt(hostUUID)
	body, err := json.Marshal(initiateMDMSSORequest{
		Initiator: fleet.SSOInitiatorOrbitSetupExperience,
		HostUUID:  hostUUID,
	})
	require.NoError(ts.s.T(), err)
	return ts.loginSSOUserWithBody(username, password, "/api/v1/fleet/mdm/sso", http.StatusSeeOther, body, beforeCallback...)
}

// SeedEndUserAuthPrompt records that Fleet asked hostUUID's end user to sign in.
func (ts *withServer) SeedEndUserAuthPrompt(hostUUID string) {
	t := ts.s.T()
	require.NoError(t, shared_mdm.RecordEndUserAuthPrompt(
		t.Context(), redis_key_value.New(ts.redisPool), hostUUID, clock.C.Now(),
	))
}

// ClearEndUserAuthPrompt puts the server in the state it reaches once hostUUID
// has enrolled: a sign-in that started earlier may still fill in a missing IdP
// binding, but may no longer take over one.
func (ts *withServer) ClearEndUserAuthPrompt(hostUUID string) {
	t := ts.s.T()
	require.NoError(t, shared_mdm.ClearEndUserAuthPrompt(
		t.Context(), redis_key_value.New(ts.redisPool), hostUUID,
	))
}

// newSSOTestClient returns an HTTP client with its own cookie jar for driving a
// SAML flow. Redirects are not followed so callers can inspect each hop's
// Set-Cookie headers, and cookieSecure is disabled for the duration of the test
// so __Host- cookies survive the plain-HTTP test server.
func (ts *withServer) newSSOTestClient() *http.Client {
	t := ts.s.T()

	if _, ok := os.LookupEnv("SAML_IDP_TEST"); !ok {
		t.Skip("SSO tests are disabled")
	}

	prevCookieSecure := cookieSecure
	t.Cleanup(func() { cookieSecure = prevCookieSecure })
	cookieSecure = false

	jar, err := cookiejar.New(nil)
	require.NoError(t, err)

	return fleethttp.NewClient(
		fleethttp.WithFollowRedir(false),
		fleethttp.WithCookieJar(jar),
	)
}

// completeSAMLLogin submits the SimpleSAML login form reached from idpURL and
// returns the base64-encoded SAMLResponse to post back to an ACS.
func (ts *withServer) completeSAMLLogin(client *http.Client, idpURL, username, password string) string {
	t := ts.s.T()

	resp, err := client.Get(idpURL)
	require.NoError(t, err)

	// From the redirect Location header we can get the AuthState and the URL to
	// which we submit the credentials
	parsed, err := url.Parse(resp.Header.Get("Location"))
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	data := url.Values{
		"username":  {username},
		"password":  {password},
		"AuthState": {parsed.Query().Get("AuthState")},
	}
	resp, err = client.PostForm(parsed.Scheme+"://"+parsed.Host+parsed.Path, data)
	require.NoError(t, err)

	// The response is an HTML form, we can extract the base64-encoded response
	// to submit to the Fleet server from here
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	re := regexp.MustCompile(`name="SAMLResponse" value="([^\s]*)" />`)
	matches := re.FindSubmatch(body)
	require.NotEmptyf(t, matches, "callback HTML doesn't contain a SAMLResponse value, got body: %s", body)
	return string(matches[1])
}

// InitiateDeviceSSO calls the device-token-authenticated initiation endpoint
// and returns the IdP URL to navigate to. The handshake cookie lands in the
// client's jar.
func (ts *withServer) InitiateDeviceSSO(client *http.Client, deviceToken string) string {
	t := ts.s.T()

	var resIni initiateDeviceSSOResponse
	httpResponse := ts.doWithClient(client, "POST", "/api/v1/fleet/device/"+deviceToken+"/sso", nil, http.StatusOK, nil)
	require.NoError(t, json.NewDecoder(httpResponse.Body).Decode(&resIni))
	require.NoError(t, resIni.Error())
	require.NotEmpty(t, resIni.URL)
	return resIni.URL
}

// CompleteDeviceSSO signs in at the IdP and posts the assertion back to the
// existing MDM SSO callback, which the device flow reuses rather than having an
// ACS of its own. The callback always answers 303, including on failure, so this
// serves both the happy path and the rejection paths.
func (ts *withServer) CompleteDeviceSSO(client *http.Client, idpURL, username, password string) *http.Response {
	samlResponse := ts.completeSAMLLogin(client, idpURL, username, password)
	return ts.doWithClient(client, "POST", "/api/v1/fleet/mdm/sso/callback", nil, http.StatusSeeOther, nil,
		"SAMLResponse", samlResponse, "RelayState", fleet.SSOInitiatorFleetDesktop)
}

func (ts *withServer) CompleteDeviceSSOWithRelayState(client *http.Client, idpURL, username, password, relayState string) *http.Response {
	samlResponse := ts.completeSAMLLogin(client, idpURL, username, password)
	return ts.doWithClient(client, "POST", "/api/v1/fleet/mdm/sso/callback", nil, http.StatusSeeOther, nil,
		"SAMLResponse", samlResponse, "RelayState", relayState)
}

func (ts *withServer) ExpireSSOHandshake(client *http.Client) {
	t := ts.s.T()
	serverURL, err := url.Parse(ts.server.URL)
	require.NoError(t, err)
	client.Jar.SetCookies(serverURL, []*http.Cookie{
		{Name: cookieNameSSOSession, Value: "expired-handshake-session-id", Path: "/"},
	})
}

// LoginDeviceSSOUser drives the whole Fleet Desktop "My device" page SSO flow:
// initiate, sign in at the IdP, and post the assertion back to the callback.
// Returns the callback response (a redirect) with the client's cookie jar
// populated, so callers can inspect Set-Cookie headers along the way (the
// handshake cookie deleted, the device SSO session cookie set).
func (ts *withServer) LoginDeviceSSOUser(username, password, deviceToken string) *http.Response {
	client := ts.newSSOTestClient()
	idpURL := ts.InitiateDeviceSSO(client, deviceToken)
	return ts.CompleteDeviceSSO(client, idpURL, username, password)
}

// LoginOTAEnrollSSOUser initiates the OTA enrollment SSO flow by hitting
// /enroll?enroll_secret=... (as an Android or BYOD device would), follows the
// SAML login at the IdP, and posts the SAMLResponse back to the MDM SSO
// callback. Returns the callback response (a redirect).
func (ts *withServer) LoginOTAEnrollSSOUser(username, password, enrollSecret string) *http.Response {
	t := ts.s.T()
	client := ts.newSSOTestClient()

	// GET /enroll?enroll_secret=... → 303 redirect to IdP (sets the SSO cookie)
	enrollURL := ts.server.URL + "/enroll?enroll_secret=" + url.QueryEscape(enrollSecret)
	resp, err := client.Get(enrollURL)
	require.NoError(t, err)
	require.Equal(t, http.StatusSeeOther, resp.StatusCode)
	idpURL := resp.Header.Get("Location")
	require.NotEmpty(t, idpURL, "expected redirect to IdP")
	require.NoError(t, resp.Body.Close())

	samlResponse := ts.completeSAMLLogin(client, idpURL, username, password)

	// POST the SAMLResponse to Fleet's MDM SSO callback; the jar carries the SSO session
	callbackURL := ts.server.URL + "/api/v1/fleet/mdm/sso/callback?SAMLResponse=" + url.QueryEscape(samlResponse)
	resp, err = client.Post(callbackURL, "application/x-www-form-urlencoded", nil)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())

	return resp
}

func (ts *withServer) LoginAccountDrivenEnrollUser(username, password, token string) *http.Response {
	initiator := fleet.SSOInitiatorAccountDrivenEnroll
	if token != "" {
		initiator = fmt.Sprintf("%s:%s", initiator, token)
	}
	requestParams := initiateMDMSSORequest{
		Initiator:      initiator,
		UserIdentifier: username + "@example.com",
	}
	body, err := json.Marshal(requestParams)
	require.NoError(ts.s.T(), err)
	res := ts.loginSSOUserWithBody(username, password, "/api/v1/fleet/mdm/sso", http.StatusSeeOther, body)
	return res
}

func (ts *withServer) LoginSSOUserIDPInitiated(username, password, entityID string) string {
	t := ts.s.T()
	res := ts.loginSSOUserIDPInitiated(
		username, password,
		"/api/v1/fleet/sso",
		fmt.Sprintf("%s?spentityid=%s", testSAMLIDPSSOURL, entityID),
		http.StatusOK,
	)
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	return string(body)
}

func (ts *withServer) doWithClient(
	client *http.Client,
	verb string, path string, rawBytes []byte,
	expectedStatusCode int, headers map[string]string,
	queryParams ...string,
) *http.Response {
	return fleet_httptest.DoHTTPReq(
		ts.s.T(),
		client,
		decodeJSON,
		verb,
		rawBytes,
		ts.server.URL+path,
		headers,
		expectedStatusCode,
		queryParams...,
	)
}

func (ts *withServer) loginSSOUser(username, password string, basePath string, callbackStatus int) *http.Response {
	return ts.loginSSOUserWithBody(username, password, basePath, callbackStatus, []byte(`{}`))
}

// loginSSOUserWithBody drives an SP-initiated SSO login end to end. Any
// beforeCallback hooks run after the IdP sign-in and before the assertion is
// posted to Fleet.
func (ts *withServer) loginSSOUserWithBody(username, password string, basePath string, callbackStatus int, requestBody []byte, beforeCallback ...func()) *http.Response {
	client := ts.newSSOTestClient()

	var resIni initiateSSOResponse
	httpResponse := ts.doWithClient(client, "POST", basePath, requestBody, http.StatusOK, nil)
	require.NoError(ts.s.T(), json.NewDecoder(httpResponse.Body).Decode(&resIni))
	require.NoError(ts.s.T(), resIni.Error())

	samlResponse := ts.completeSAMLLogin(client, resIni.URL, username, password)

	for _, hook := range beforeCallback {
		hook()
	}

	return ts.doWithClient(client, "POST", basePath+"/callback", nil, callbackStatus, nil, "SAMLResponse", samlResponse)
}

func (ts *withServer) loginSSOUserIDPInitiated(
	username, password string,
	callbackBasePath string,
	idpURL string,
	callbackStatus int,
) *http.Response {
	t := ts.s.T()

	if _, ok := os.LookupEnv("SAML_IDP_TEST"); !ok {
		t.Skip("SSO tests are disabled")
	}

	// Unlike the SP-initiated flows this keeps cookieSecure as-is: there is no
	// handshake cookie to carry, and the callback below goes out without the jar.
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)

	client := fleethttp.NewClient(
		fleethttp.WithFollowRedir(false),
		fleethttp.WithCookieJar(jar),
	)

	rawSSOResp := ts.completeSAMLLogin(client, idpURL, username, password)

	return ts.DoRawNoAuth("POST", callbackBasePath+"/callback?SAMLResponse="+url.QueryEscape(rawSSOResp), nil, callbackStatus)
}

type listActivitiesResponse struct {
	Meta       *fleet.PaginationMetadata `json:"meta"`
	Activities []*fleet.Activity         `json:"activities"`
	Err        error                     `json:"error,omitempty"`
}

func (r listActivitiesResponse) Error() error { return r.Err }

func (ts *withServer) lastActivityMatches(name, details string, id uint) uint {
	return ts.lastActivityMatchesExtended(name, details, id, nil)
}

// gets the latest activity and checks that it matches any provided properties.
// empty string or 0 id means do not check that property. It returns the ID of that
// latest activity.
func (ts *withServer) lastActivityMatchesExtended(name, details string, id uint, fleetInitiated *bool) uint {
	t := ts.s.T()
	var listActivities listActivitiesResponse
	ts.DoJSON("GET", "/api/latest/fleet/activities", nil, http.StatusOK, &listActivities, "order_key", "id", "order_direction", "desc", "per_page", "1")
	require.True(t, len(listActivities.Activities) > 0)

	act := listActivities.Activities[0]
	if name != "" {
		assert.Equal(t, name, act.Type)
	}
	if details != "" {
		require.NotNil(t, act.Details)
		assert.JSONEq(t, details, string(*act.Details))
	}
	if id > 0 {
		assert.Equal(t, id, act.ID)
	}
	if fleetInitiated != nil {
		assert.Equal(t, *fleetInitiated, act.FleetInitiated)
	}
	return act.ID
}

func (ts *withServer) lastHostActivityMatches(hostID uint, name, details string, id uint) uint {
	t := ts.s.T()
	var listActivities listActivitiesResponse
	ts.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/activities", hostID), nil, http.StatusOK, &listActivities, "order_key", "id", "order_direction", "desc", "per_page", "10")
	require.NotEmpty(t, listActivities.Activities)

	act := listActivities.Activities[0]

	if name != "" {
		assert.Equal(t, name, act.Type)
	}
	if details != "" {
		require.NotNil(t, act.Details)
		assert.JSONEq(t, details, string(*act.Details))
	}
	if id > 0 {
		assert.Equal(t, id, act.ID)
	}
	return act.ID
}

// gets the latest activity with the specified type name and checks that it
// matches any provided properties. empty string or 0 id means do not check
// that property. It returns the ID of that latest activity.
//
// The difference with lastActivityMatches is that the asserted activity does
// not need to be the very last one, it will look for the last one of this
// specified type, which must be in one of the last 10 activities otherwise the
// test is failed.
func (ts *withServer) lastActivityOfTypeMatches(name, details string, id uint) uint {
	t := ts.s.T()

	var listActivities listActivitiesResponse
	ts.DoJSON("GET", "/api/latest/fleet/activities", nil, http.StatusOK,
		&listActivities, "order_key", "id", "order_direction", "desc", "per_page", "10")
	require.True(t, len(listActivities.Activities) > 0)

	for _, act := range listActivities.Activities {
		if act.Type == name {
			if details != "" {
				require.NotNil(t, act.Details)
				assert.JSONEq(t, details, string(*act.Details))
			}
			if id > 0 {
				assert.Equal(t, id, act.ID)
			}
			return act.ID
		}
	}

	t.Fatalf("no activity of type %s found in the last %d activities", name, len(listActivities.Activities))
	return 0
}

// countHostActivitiesOfType returns how many activities of the given type are on the host's own timeline. Used to
// assert that an operation records exactly one, or none, which the "last activity" helpers cannot express.
func (ts *withServer) countHostActivitiesOfType(hostID uint, name string) int {
	var listActivities listActivitiesResponse
	ts.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/activities", hostID), nil, http.StatusOK,
		&listActivities, "order_key", "id", "order_direction", "desc", "per_page", "1000")

	var count int
	for _, act := range listActivities.Activities {
		if act.Type == name {
			count++
		}
	}
	return count
}

// countActivitiesOfType returns how many activities of the given type exist. Used to assert that an operation records
// no activity, which "last activity" helpers cannot express on a suite that shares its database across tests.
func (ts *withServer) countActivitiesOfType(name string) int {
	var listActivities listActivitiesResponse
	ts.DoJSON("GET", "/api/latest/fleet/activities", nil, http.StatusOK,
		&listActivities, "order_key", "id", "order_direction", "desc", "per_page", "10000")

	var count int
	for _, act := range listActivities.Activities {
		if act.Type == name {
			count++
		}
	}
	return count
}

func (ts *withServer) lastActivityOfTypeDoesNotMatch(name, details string, id uint) {
	t := ts.s.T()

	var listActivities listActivitiesResponse
	ts.DoJSON("GET", "/api/latest/fleet/activities", nil, http.StatusOK,
		&listActivities, "order_key", "id", "order_direction", "desc", "per_page", "10")
	require.True(t, len(listActivities.Activities) > 0)

	for _, act := range listActivities.Activities {
		if act.Type == name {
			if details != "" {
				require.NotNil(t, act.Details)
				assert.NotEqual(t, details, string(*act.Details))
			}
			if id > 0 {
				assert.NotEqual(t, id, act.ID)
			}
		}
	}
}

// listActivities retrieves all activities via the HTTP API endpoint.
func (ts *withServer) listActivities() []*fleet.Activity {
	t := ts.s.T()
	var resp listActivitiesResponse
	ts.DoJSON("GET", "/api/latest/fleet/activities", nil, http.StatusOK, &resp,
		"order_key", "id", "order_direction", "asc", "per_page", "10000")
	require.NotNil(t, resp.Activities)
	return resp.Activities
}

func (ts *withServer) uploadSoftwareInstaller(
	t *testing.T,
	payload *fleet.UploadSoftwareInstallerPayload,
	expectedStatus int,
	expectedError string,
) {
	ts.uploadSoftwareInstallerWithErrorNameReason(t, payload, expectedStatus, expectedError, "")
}

func (ts *withServer) uploadSoftwareInstallerWithErrorNameReason(
	t *testing.T,
	payload *fleet.UploadSoftwareInstallerPayload,
	expectedStatus int,
	expectedErrorReason string,
	expectedErrorName string,
) {
	t.Helper()

	// Determine which file to use: either provided by test or opened from testdata
	var installerFile io.Reader
	if payload.InstallerFile == nil && payload.StagedUploadID == "" {
		// Open file from testdata and close it when done
		tfr, err := fleet.NewKeepFileReader(filepath.Join("testdata", "software-installers", payload.Filename))
		// Try the test installers in the pkg/file testdata (to reduce clutter/copies).
		if errors.Is(err, os.ErrNotExist) {
			var err2 error
			tfr, err2 = fleet.NewKeepFileReader(filepath.Join("..", "..", "pkg", "file", "testdata", "software-installers", payload.Filename))
			if err2 == nil {
				err = nil
			}
		}
		require.NoError(t, err)
		defer tfr.Close()
		installerFile = tfr
	} else {
		// Use the file provided by the test
		installerFile = payload.InstallerFile
	}

	var b bytes.Buffer
	w := multipart.NewWriter(&b)

	if payload.StagedUploadID != "" {
		require.NoError(t, w.WriteField("upload_id", payload.StagedUploadID))
		require.NoError(t, w.WriteField("filename", payload.Filename))
	} else {
		// add the software field
		fw, err := w.CreateFormFile("software", payload.Filename)
		require.NoError(t, err)
		n, err := io.Copy(fw, installerFile)
		require.NoError(t, err)
		require.NotZero(t, n)
	}

	// add the team_id field
	if payload.TeamID != nil {
		require.NoError(t, w.WriteField("fleet_id", fmt.Sprintf("%d", *payload.TeamID)))
	}
	if payload.TitleID != nil {
		require.NoError(t, w.WriteField("software_title_id", fmt.Sprintf("%d", *payload.TitleID)))
	}
	// add the remaining fields
	require.NoError(t, w.WriteField("install_script", payload.InstallScript))
	require.NoError(t, w.WriteField("pre_install_query", payload.PreInstallQuery))
	require.NoError(t, w.WriteField("post_install_script", payload.PostInstallScript))
	require.NoError(t, w.WriteField("uninstall_script", payload.UninstallScript))
	if payload.SelfService {
		require.NoError(t, w.WriteField("self_service", "true"))
	}
	if payload.LabelsIncludeAny != nil {
		for _, l := range payload.LabelsIncludeAny {
			require.NoError(t, w.WriteField("labels_include_any", l))
		}
	}
	if payload.LabelsExcludeAny != nil {
		for _, l := range payload.LabelsExcludeAny {
			require.NoError(t, w.WriteField("labels_exclude_any", l))
		}
	}
	if payload.LabelsIncludeAll != nil {
		for _, l := range payload.LabelsIncludeAll {
			require.NoError(t, w.WriteField("labels_include_all", l))
		}
	}
	if payload.AutomaticInstall {
		require.NoError(t, w.WriteField("automatic_install", "true"))
	}
	if payload.Configuration != nil {
		require.NoError(t, w.WriteField("configuration", string(payload.Configuration)))
	}

	w.Close()

	headers := map[string]string{
		"Content-Type":  w.FormDataContentType(),
		"Accept":        "application/json",
		"Authorization": fmt.Sprintf("Bearer %s", ts.token),
	}

	r := ts.DoRawWithHeaders("POST", "/api/latest/fleet/software/package", b.Bytes(), expectedStatus, headers)
	defer r.Body.Close()

	if expectedErrorReason != "" || expectedErrorName != "" {
		errName, errReason := extractServerErrorNameReason(r.Body)
		if expectedErrorName != "" {
			require.Equal(t, expectedErrorName, errName)
		}
		if expectedErrorReason != "" {
			require.Contains(t, errReason, expectedErrorReason)
		}
	}
}

func (ts *withServer) updateSoftwareInstaller(
	t *testing.T,
	payload *fleet.UpdateSoftwareInstallerPayload,
	expectedStatus int,
	expectedError string,
) {
	t.Helper()

	var b bytes.Buffer
	w := multipart.NewWriter(&b)

	// add the software field
	if payload.Filename != "" && payload.InstallerFile != nil {
		fw, err := w.CreateFormFile("software", payload.Filename)
		require.NoError(t, err)
		n, err := io.Copy(fw, payload.InstallerFile)
		require.NoError(t, err)
		require.NotZero(t, n)
	}
	if payload.StagedUploadID != "" {
		require.NoError(t, w.WriteField("upload_id", payload.StagedUploadID))
		require.NoError(t, w.WriteField("filename", payload.Filename))
	}

	// add the team_id field
	var tmID uint
	if payload.TeamID != nil {
		tmID = *payload.TeamID
	}
	require.NoError(t, w.WriteField("fleet_id", fmt.Sprintf("%d", tmID)))
	if payload.InstallerID != 0 {
		require.NoError(t, w.WriteField("installer_id", fmt.Sprintf("%d", payload.InstallerID)))
	}
	// add the remaining fields
	if payload.InstallScript != nil {
		require.NoError(t, w.WriteField("install_script", *payload.InstallScript))
	}
	if payload.PreInstallQuery != nil {
		require.NoError(t, w.WriteField("pre_install_query", *payload.PreInstallQuery))
	}
	if payload.PostInstallScript != nil {
		require.NoError(t, w.WriteField("post_install_script", *payload.PostInstallScript))
	}
	if payload.UninstallScript != nil {
		require.NoError(t, w.WriteField("uninstall_script", *payload.UninstallScript))
	}
	if payload.SelfService != nil {
		if *payload.SelfService {
			require.NoError(t, w.WriteField("self_service", "true"))
		} else {
			require.NoError(t, w.WriteField("self_service", "false"))
		}
	}
	if payload.LabelsIncludeAny != nil {
		for _, l := range payload.LabelsIncludeAny {
			require.NoError(t, w.WriteField("labels_include_any", l))
		}
	}
	if payload.LabelsExcludeAny != nil {
		for _, l := range payload.LabelsExcludeAny {
			require.NoError(t, w.WriteField("labels_exclude_any", l))
		}
	}
	if payload.LabelsIncludeAll != nil {
		for _, l := range payload.LabelsIncludeAll {
			require.NoError(t, w.WriteField("labels_include_all", l))
		}
	}
	if payload.Categories != nil {
		for _, c := range payload.Categories {
			require.NoError(t, w.WriteField("categories", c))
		}
	}
	if payload.DisplayName != nil {
		require.NoError(t, w.WriteField("display_name", *payload.DisplayName))
	}

	w.Close()

	headers := map[string]string{
		"Content-Type":  w.FormDataContentType(),
		"Accept":        "application/json",
		"Authorization": fmt.Sprintf("Bearer %s", ts.token),
	}

	r := ts.DoRawWithHeaders("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/package", payload.TitleID), b.Bytes(), expectedStatus, headers)
	defer r.Body.Close()

	if expectedError != "" {
		errMsg := extractServerErrorText(r.Body)
		require.Contains(t, errMsg, expectedError)
		return
	}

	bodyBytes, err := io.ReadAll(r.Body)
	require.NoError(t, err)

	var resp getSoftwareInstallerResponse
	require.NoError(t, json.Unmarshal(bodyBytes, &resp))

	if payload.DisplayName != nil {
		assert.Equal(t, *payload.DisplayName, resp.SoftwareInstaller.DisplayName)
	}
}
