package service

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/service/contract"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/golang-jwt/jwt/v4"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

const testMicrosoftProxyURI = "https://fleetdm.example.com"

// microsoftDeviceTest drives the web clip sign-in of iOS and iPadOS hosts against a
// connected Entra integration, signing ID tokens the way Microsoft would.
type microsoftDeviceTest struct {
	s      *integrationEnterpriseTestSuite
	signer *testEntraSigner
}

func (s *integrationEnterpriseTestSuite) newMicrosoftDeviceTest() *microsoftDeviceTest {
	t := s.T()
	ctx := t.Context()
	m := &microsoftDeviceTest{s: s, signer: newTestEntraSigner(t)}
	require.NoError(t, s.ds.ConditionalAccessMicrosoftCreateIntegration(ctx, testEntraTenantID, testConditionalAccessProxySecret))
	require.NoError(t, s.ds.ConditionalAccessMicrosoftMarkSetupDone(ctx))
	t.Cleanup(func() {
		s.token = s.getTestAdminToken()
		m.setEnabled(false)
		require.NoError(t, s.ds.ConditionalAccessMicrosoftDelete(context.WithoutCancel(t.Context())))
	})
	m.setEnabled(true)
	return m
}

// setEnabled goes through the API so the server's cached app config follows.
func (m *microsoftDeviceTest) setEnabled(enabled bool) {
	body, err := json.Marshal(map[string]any{"integrations": map[string]any{
		"entra_conditional_access": map[string]any{"enable_ios_ipados": enabled},
	}})
	require.NoError(m.s.T(), err)
	m.s.DoRaw("PATCH", "/api/latest/fleet/config", body, http.StatusOK)
}

// newHost creates a host; enrolled enrolls it in Fleet's Apple MDM the way the sync checks.
func (m *microsoftDeviceTest) newHost(platform string, enrolled bool) *fleet.Host {
	t := m.s.T()
	host := test.NewHost(t, m.s.ds, platform+"-"+uuid.NewString(), "", uuid.NewString(), uuid.NewString(), time.Now(), test.WithPlatform(platform))
	cleanupCtx := context.WithoutCancel(t.Context())
	t.Cleanup(func() { _ = m.s.ds.DeleteHost(cleanupCtx, host.ID) })
	if !fleet.IsAppleMobilePlatform(platform) {
		require.NoError(t, m.s.ds.SetOrUpdateDeviceAuthToken(t.Context(), host.ID, "token-"+host.UUID))
	}
	if !enrolled {
		return host
	}
	m.execSQL(`INSERT INTO nano_devices (id, authenticate, platform) VALUES (?, 'test', ?)`, host.UUID, platform)
	m.execSQL(`INSERT INTO nano_enrollments (id, device_id, type, topic, push_magic, token_hex, token_update_tally)
		VALUES (?, ?, 'Device', 'topic', 'magic', 'token', 1)`, host.UUID, host.UUID)
	require.NoError(t, m.s.ds.SetOrUpdateMDMData(t.Context(), host.ID, false, true, m.s.server.URL, true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone))
	return host
}

func (m *microsoftDeviceTest) execSQL(stmt string, args ...any) {
	t := m.s.T()
	mysqltest.ExecAdhocSQL(t, m.s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(t.Context(), stmt, args...)
		return err
	})
}

// deviceToken is what authenticates the host's device routes: an iPhone or iPad uses its UUID.
func deviceToken(host *fleet.Host) string {
	if fleet.IsAppleMobilePlatform(host.Platform) {
		return host.UUID
	}
	return "token-" + host.UUID
}

// signInRequired reads the flag the Self-service web clip gets with the device details.
func (m *microsoftDeviceTest) signInRequired(host *fleet.Host) bool {
	var resp getDeviceHostResponse
	res := m.s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+deviceToken(host), nil, http.StatusOK)
	require.NoError(m.s.T(), json.NewDecoder(res.Body).Decode(&resp))
	return resp.MicrosoftConditionalAccessSignInRequired
}

// secret returns the secret in the host's web clip link, as the delivery of its profile fills it in.
func (m *microsoftDeviceTest) secret(host *fleet.Host) string {
	secret, err := m.s.ds.ExpandHostSecrets(m.s.T().Context(), fleet.HostSecretPlaceholder(fleet.HostSecretEntraSignInSecret), host.UUID)
	require.NoError(m.s.T(), err)
	return secret
}

func (m *microsoftDeviceTest) start(host *fleet.Host) fleet.MicrosoftConditionalAccessDeviceStatus {
	return m.startWithSecret(host, m.secret(host))
}

func (m *microsoftDeviceTest) startWithSecret(host *fleet.Host, secret string) fleet.MicrosoftConditionalAccessDeviceStatus {
	body, err := json.Marshal(map[string]string{"secret": secret})
	require.NoError(m.s.T(), err)
	var resp fleet.MicrosoftConditionalAccessDeviceStatus
	res := m.s.DoRawNoAuth("POST", "/api/latest/fleet/device/"+deviceToken(host)+"/conditional_access/microsoft", body, http.StatusOK)
	require.NoError(m.s.T(), json.NewDecoder(res.Body).Decode(&resp))
	return resp
}

// signIn returns the one-time token in the sign-in URL the web clip gets.
func (m *microsoftDeviceTest) signIn(host *fleet.Host) string {
	t := m.s.T()
	st := m.start(host)
	require.NotEmpty(t, st.SignInURL)
	u, err := url.Parse(st.SignInURL)
	require.NoError(t, err)
	require.Equal(t, testMicrosoftProxyURI+"/api/v1/microsoft-compliance-partner/device-sign-in", u.Scheme+"://"+u.Host+u.Path)
	require.Equal(t, testEntraTenantID, u.Query().Get("entraTenantId"))
	regToken := u.Query().Get("token")
	require.NotEmpty(t, regToken)
	require.NotContains(t, st.SignInURL, host.UUID)
	return regToken
}

// idToken signs the ID token Microsoft returns to fleetdm.com, with the nonce fleetdm.com asks for.
func (m *microsoftDeviceTest) idToken(regToken, deviceID string, change ...func(jwt.MapClaims)) string {
	claims := testEntraDeviceTokenClaims(testEntraTenantID, testEntraClientID, deviceID, "user@example.com",
		hex.EncodeToString(hashMicrosoftRegistrationToken(regToken)), time.Now())
	for _, c := range change {
		c(claims)
	}
	return m.signer.sign(m.s.T(), claims)
}

func (m *microsoftDeviceTest) registerWithSecret(secret string, reg fleet.MicrosoftConditionalAccessRegistration, wantStatus int) fleet.MicrosoftConditionalAccessRegisterResult {
	t := m.s.T()
	body, err := json.Marshal(reg)
	require.NoError(t, err)
	headers := map[string]string{}
	if secret != "" {
		headers["Authorization"] = "Bearer " + secret
	}
	res := m.s.DoRawWithHeaders("POST", "/api/latest/fleet/microsoft_conditional_access/register", body, wantStatus, headers)
	b, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	var resp struct {
		Result fleet.MicrosoftConditionalAccessRegisterResult `json:"result"`
	}
	require.NoError(t, json.Unmarshal(b, &resp), string(b))
	return resp.Result
}

func (m *microsoftDeviceTest) register(regToken, idToken string) fleet.MicrosoftConditionalAccessRegisterResult {
	return m.registerWithSecret(testConditionalAccessProxySecret,
		fleet.MicrosoftConditionalAccessRegistration{Token: regToken, IDToken: idToken}, http.StatusOK)
}

// status returns the host's verified registration, nil when there's none.
func (m *microsoftDeviceTest) status(host *fleet.Host) *fleet.HostConditionalAccessStatus {
	st, err := m.s.ds.LoadHostConditionalAccessStatus(m.s.T().Context(), host.ID)
	if fleet.IsNotFound(err) {
		return nil
	}
	require.NoError(m.s.T(), err)
	return st
}

// deviceID returns the host's verified Entra device ID, "" when there's none.
func (m *microsoftDeviceTest) deviceID(host *fleet.Host) string {
	if st := m.status(host); st != nil {
		return st.DeviceID
	}
	return ""
}

// requireActivity checks the host's last registration activity. replacedID is "" when it replaced no device ID.
func (m *microsoftDeviceTest) requireActivity(host *fleet.Host, deviceID, replacedID string) {
	t := m.s.T()
	h, err := m.s.ds.Host(t.Context(), host.ID)
	require.NoError(t, err)
	details := map[string]any{
		"host_id": h.ID, "host_display_name": h.DisplayName(),
		"entra_device_id": deviceID, "entra_user_principal_name": "user@example.com",
	}
	if replacedID != "" {
		details["replaced_entra_device_id"] = replacedID
	}
	b, err := json.Marshal(details)
	require.NoError(t, err)
	id := m.s.lastActivityOfTypeMatches("set_host_entra_device_id", string(b), 0)
	m.s.lastHostActivityMatches(host.ID, "set_host_entra_device_id", string(b), id)
	// The end user signed in, not a Fleet user.
	var fleetInitiated bool
	mysqltest.ExecAdhocSQL(t, m.s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(t.Context(), q, &fleetInitiated, `SELECT fleet_initiated FROM activity_past WHERE id = ?`, id)
	})
	require.True(t, fleetInitiated)
}

func (s *integrationEnterpriseTestSuite) TestConditionalAccessMicrosoftWebClipRegistration() {
	t := s.T()
	m := s.newMicrosoftDeviceTest()
	activitiesBefore := s.countActivitiesOfType("set_host_entra_device_id")

	phone := m.newHost("ios", true)
	tablet := m.newHost("ipados", true)
	require.True(t, m.signInRequired(phone))
	require.True(t, m.signInRequired(tablet))

	// Only enrolled iPhones and iPads sign in, and only while the setting is on.
	mac := m.newHost("darwin", true)
	notEnrolled := m.newHost("ios", false)
	require.False(t, m.signInRequired(mac))
	require.False(t, m.signInRequired(notEnrolled))
	require.Empty(t, m.start(mac).SignInURL)
	require.Empty(t, m.start(notEnrolled).SignInURL)
	m.setEnabled(false)
	require.False(t, m.signInRequired(phone))
	require.Empty(t, m.start(phone).SignInURL)
	m.setEnabled(true)

	// A valid registration stores the device ID and user, and the prompt goes away.
	deviceID := uuid.NewString()
	regToken := m.signIn(phone)
	require.Equal(t, fleet.MicrosoftConditionalAccessRegisterDone, m.register(regToken, m.idToken(regToken, deviceID)))
	st := m.status(phone)
	require.NotNil(t, st)
	require.Equal(t, deviceID, st.DeviceID)
	require.Equal(t, "user@example.com", st.UserPrincipalName)
	require.Nil(t, st.Managed)
	require.Nil(t, st.Compliant)
	m.requireActivity(phone, deviceID, "")
	require.False(t, m.signInRequired(phone))
	require.Empty(t, m.start(phone).SignInURL)

	// A reused token is refused.
	require.Equal(t, fleet.MicrosoftConditionalAccessRegisterNotAllowed, m.register(regToken, m.idToken(regToken, uuid.NewString())))
	require.Equal(t, deviceID, m.deviceID(phone))

	// An unknown token is refused.
	unknown, _, err := newMicrosoftRegistrationToken()
	require.NoError(t, err)
	require.Equal(t, fleet.MicrosoftConditionalAccessRegisterNotAllowed, m.register(unknown, m.idToken(unknown, uuid.NewString())))
	require.Equal(t, fleet.MicrosoftConditionalAccessRegisterNotAllowed, m.register("", m.idToken("", uuid.NewString())))

	// A wrong or missing secret is refused, and doesn't use up the token.
	regToken = m.signIn(tablet)
	reg := fleet.MicrosoftConditionalAccessRegistration{Token: regToken, IDToken: m.idToken(regToken, uuid.NewString())}
	m.registerWithSecret("wrong-secret", reg, http.StatusUnauthorized)
	m.registerWithSecret("", reg, http.StatusUnauthorized)
	require.Nil(t, m.status(tablet))

	// An ID token with the wrong nonce is refused, and the token is used up anyway.
	require.Equal(t, fleet.MicrosoftConditionalAccessRegisterNotAllowed, m.register(regToken, m.idToken(regToken, uuid.NewString(),
		func(c jwt.MapClaims) { c["nonce"] = hex.EncodeToString(hashMicrosoftRegistrationToken(unknown)) })))
	require.Equal(t, fleet.MicrosoftConditionalAccessRegisterNotAllowed, m.register(regToken, m.idToken(regToken, uuid.NewString())))
	require.Nil(t, m.status(tablet))

	// An ID token from another tenant is refused.
	regToken = m.signIn(tablet)
	require.Equal(t, fleet.MicrosoftConditionalAccessRegisterNotAllowed, m.register(regToken, m.idToken(regToken, uuid.NewString(),
		func(c jwt.MapClaims) {
			c["tid"] = otherTestEntraTenantID
			c["iss"] = "https://login.microsoftonline.com/" + otherTestEntraTenantID + "/v2.0"
		})))
	require.Nil(t, m.status(tablet))

	// An expired one-time token is refused.
	regToken = m.signIn(tablet)
	m.execSQL(`UPDATE microsoft_conditional_access_registrations SET registration_token_expires_at = NOW(6) - INTERVAL 1 SECOND WHERE host_uuid = ?`, tablet.UUID)
	require.Equal(t, fleet.MicrosoftConditionalAccessRegisterNotAllowed, m.register(regToken, m.idToken(regToken, uuid.NewString())))
	require.Nil(t, m.status(tablet))

	// A device ID that belongs to another host is refused.
	regToken = m.signIn(tablet)
	require.Equal(t, fleet.MicrosoftConditionalAccessRegisterNotAllowed, m.register(regToken, m.idToken(regToken, deviceID)))
	require.Nil(t, m.status(tablet))
	require.Equal(t, deviceID, m.deviceID(phone))

	// A host that left MDM after it started the sign-in is refused.
	regToken = m.signIn(tablet)
	m.execSQL(`UPDATE nano_enrollments SET enabled = 0 WHERE id = ?`, tablet.UUID)
	require.Equal(t, fleet.MicrosoftConditionalAccessRegisterNotAllowed, m.register(regToken, m.idToken(regToken, uuid.NewString())))
	require.Nil(t, m.status(tablet))
	require.False(t, m.signInRequired(tablet))
	m.execSQL(`UPDATE nano_enrollments SET enabled = 1 WHERE id = ?`, tablet.UUID)

	// After it's done, the tablet registers.
	tabletDeviceID := uuid.NewString()
	regToken = m.signIn(tablet)
	require.Equal(t, fleet.MicrosoftConditionalAccessRegisterDone, m.register(regToken, m.idToken(regToken, tabletDeviceID)))
	require.Equal(t, tabletDeviceID, m.deviceID(tablet))
	require.Equal(t, deviceID, m.deviceID(phone))
	m.requireActivity(tablet, tabletDeviceID, "")
	require.Equal(t, activitiesBefore+2, s.countActivitiesOfType("set_host_entra_device_id"), "refused registrations log no activity")
}

func (s *integrationEnterpriseTestSuite) TestConditionalAccessMicrosoftWebClipTwoHosts() {
	t := s.T()
	m := s.newMicrosoftDeviceTest()

	// Two hosts sign in at the same time, and each gets its own device ID.
	first, second := m.newHost("ios", true), m.newHost("ios", true)
	firstToken, secondToken := m.signIn(first), m.signIn(second)
	firstID, secondID := uuid.NewString(), uuid.NewString()
	require.Equal(t, fleet.MicrosoftConditionalAccessRegisterDone, m.register(secondToken, m.idToken(secondToken, secondID)))
	require.Nil(t, m.status(first))
	require.True(t, m.signInRequired(first))
	require.Equal(t, fleet.MicrosoftConditionalAccessRegisterDone, m.register(firstToken, m.idToken(firstToken, firstID)))
	require.Equal(t, firstID, m.deviceID(first))
	require.Equal(t, secondID, m.deviceID(second))

	// One host's token can't register with an ID token made for another's nonce.
	third := m.newHost("ipados", true)
	thirdToken := m.signIn(third)
	otherToken := m.signIn(m.newHost("ipados", true))
	require.Equal(t, fleet.MicrosoftConditionalAccessRegisterNotAllowed, m.register(thirdToken, m.idToken(otherToken, uuid.NewString())))
	require.Nil(t, m.status(third))
}

func (s *integrationEnterpriseTestSuite) TestConditionalAccessMicrosoftWebClipReenrollment() {
	t := s.T()
	m := s.newMicrosoftDeviceTest()
	phone, other := m.newHost("ios", true), m.newHost("ios", true)
	signInAs := func(host *fleet.Host, deviceID string) {
		regToken := m.signIn(host)
		require.Equal(t, fleet.MicrosoftConditionalAccessRegisterDone, m.register(regToken, m.idToken(regToken, deviceID)))
	}
	// Ages the sign-in and then the new enrollment, which last_enrolled_at rounds to the second.
	reenroll := func(host *fleet.Host) {
		m.execSQL(`UPDATE microsoft_compliance_partner_host_statuses SET created_at = NOW(6) - INTERVAL 2 HOUR WHERE host_id = ?`, host.ID)
		hostID := host.ID
		host.HardwareSerial = "serial-" + host.UUID
		m.execSQL(`UPDATE hosts SET hardware_serial = ?, osquery_host_id = uuid WHERE id = ?`, host.HardwareSerial, host.ID)
		require.NoError(t, s.ds.MDMAppleUpsertHost(t.Context(), host, fleet.PersonalEnrollmentTypeNone))
		require.Equal(t, hostID, host.ID)
		m.execSQL(`UPDATE hosts SET last_enrolled_at = last_enrolled_at - INTERVAL 1 HOUR WHERE id = ?`, host.ID)
	}

	oldID, otherID := uuid.NewString(), uuid.NewString()
	signInAs(phone, oldID)
	signInAs(other, otherID)
	require.False(t, m.signInRequired(phone))

	// The end user is asked again, and the old device ID stays until they sign in.
	reenroll(phone)
	require.True(t, m.signInRequired(phone))
	require.False(t, m.signInRequired(other))
	require.Equal(t, oldID, m.deviceID(phone))

	// A phone that wasn't wiped keeps its device ID.
	signInAs(phone, oldID)
	m.requireActivity(phone, oldID, "")
	require.False(t, m.signInRequired(phone))
	require.Equal(t, oldID, m.deviceID(phone))

	// A wiped one gets another.
	reenroll(phone)
	require.True(t, m.signInRequired(phone))
	newID := uuid.NewString()
	signInAs(phone, newID)
	m.requireActivity(phone, newID, oldID)
	require.False(t, m.signInRequired(phone))
	require.Equal(t, newID, m.deviceID(phone))
	require.Equal(t, otherID, m.deviceID(other))
}

// Knowing a host's UUID isn't enough to sign in for it, or to use up its attempts.
func (s *integrationEnterpriseTestSuite) TestConditionalAccessMicrosoftWebClipSecret() {
	t := s.T()
	m := s.newMicrosoftDeviceTest()
	phone, other := m.newHost("ios", true), m.newHost("ipados", true)

	// The profile on the phone doesn't have the secret yet.
	require.True(t, m.signInRequired(phone))
	require.Empty(t, m.startWithSecret(phone, "").SignInURL)

	secret, otherSecret := m.secret(phone), m.secret(other)
	for range fleet.MicrosoftConditionalAccessMaxRegistrationAttempts + 1 {
		require.Empty(t, m.startWithSecret(phone, "").SignInURL)
		require.Empty(t, m.startWithSecret(phone, "wrong").SignInURL)
		require.Empty(t, m.startWithSecret(phone, otherSecret).SignInURL)
	}
	st := m.startWithSecret(phone, secret)
	require.NotEmpty(t, st.SignInURL)
	require.NotContains(t, st.SignInURL, secret)

	// After enrolling again only the new secret works.
	require.NoError(t, s.ds.MDMResetEnrollment(t.Context(), phone.UUID, false))
	require.Empty(t, m.startWithSecret(phone, secret).SignInURL)
	require.NotEmpty(t, m.start(phone).SignInURL)
	require.NotEmpty(t, m.startWithSecret(other, otherSecret).SignInURL)
}

// A sign-in that was still open when the host registered can't replace the registration.
func (s *integrationEnterpriseTestSuite) TestConditionalAccessMicrosoftWebClipAlreadyRegistered() {
	t := s.T()
	m := s.newMicrosoftDeviceTest()
	phone := m.newHost("ios", true)

	regToken := m.signIn(phone)
	deviceID := uuid.NewString()
	_, err := s.ds.CreateHostConditionalAccessStatus(t.Context(), phone.ID, deviceID, "user@example.com", true)
	require.NoError(t, err)
	require.Equal(t, fleet.MicrosoftConditionalAccessRegisterNotAllowed, m.register(regToken, m.idToken(regToken, uuid.NewString())))
	require.Equal(t, deviceID, m.deviceID(phone))
}

func (s *integrationEnterpriseTestSuite) TestConditionalAccessMicrosoftWebClipTurnedOffDuringSignIn() {
	t := s.T()
	m := s.newMicrosoftDeviceTest()
	phone := m.newHost("ios", true)

	regToken := m.signIn(phone)
	idToken := m.idToken(regToken, uuid.NewString())
	m.setEnabled(false)
	require.Equal(t, fleet.MicrosoftConditionalAccessRegisterNotAllowed, m.register(regToken, idToken))
	require.Nil(t, m.status(phone))

	// The refused token stays used after the setting is back on, but a new sign-in works.
	m.setEnabled(true)
	require.Equal(t, fleet.MicrosoftConditionalAccessRegisterNotAllowed, m.register(regToken, idToken))
	require.Nil(t, m.status(phone))
	regToken = m.signIn(phone)
	deviceID := uuid.NewString()
	require.Equal(t, fleet.MicrosoftConditionalAccessRegisterDone, m.register(regToken, m.idToken(regToken, deviceID)))
	require.Equal(t, deviceID, m.deviceID(phone))
}

func (s *integrationEnterpriseTestSuite) TestConditionalAccessMicrosoftWebClipNonCompliant() {
	t := s.T()
	m := s.newMicrosoftDeviceTest()
	phone, other := m.newHost("ios", true), m.newHost("ipados", true)
	nonCompliant := func(host *fleet.Host) any {
		var resp map[string]any
		res := s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+deviceToken(host), nil, http.StatusOK)
		require.NoError(t, json.NewDecoder(res.Body).Decode(&resp))
		return resp["microsoft_conditional_access_non_compliant"]
	}
	report := func(host *fleet.Host, compliant bool) {
		m.execSQL(`UPDATE microsoft_compliance_partner_host_statuses SET managed = 1, compliant = ? WHERE host_id = ?`, compliant, host.ID)
	}
	for _, h := range []*fleet.Host{phone, other} {
		require.Equal(t, false, nonCompliant(h), "not registered")
		regToken := m.signIn(h)
		require.Equal(t, fleet.MicrosoftConditionalAccessRegisterDone, m.register(regToken, m.idToken(regToken, uuid.NewString())))
		require.Equal(t, false, nonCompliant(h), "nothing reported yet")
	}

	report(phone, false)
	report(other, true)
	require.Equal(t, true, nonCompliant(phone))
	require.Equal(t, false, nonCompliant(other))

	m.setEnabled(false)
	require.Equal(t, false, nonCompliant(phone))
	m.setEnabled(true)
	require.Equal(t, true, nonCompliant(phone))

	// A phone that enrolled again has to sign in first, so it doesn't get both.
	m.execSQL(`UPDATE hosts SET last_enrolled_at = NOW() + INTERVAL 1 HOUR WHERE id = ?`, phone.ID)
	require.True(t, m.signInRequired(phone))
	require.Equal(t, false, nonCompliant(phone))
	m.execSQL(`UPDATE hosts SET last_enrolled_at = NOW() - INTERVAL 1 HOUR WHERE id = ?`, phone.ID)

	report(phone, true)
	require.Equal(t, false, nonCompliant(phone))

	// Macs are reported too, but their page doesn't show the banner.
	mac := m.newHost("darwin", true)
	_, err := s.ds.CreateHostConditionalAccessStatus(t.Context(), mac.ID, uuid.NewString(), "user@example.com", true)
	require.NoError(t, err)
	report(mac, false)
	require.Equal(t, false, nonCompliant(mac))
}

func (s *integrationEnterpriseTestSuite) TestConditionalAccessMicrosoftWebClipRetryCap() {
	t := s.T()
	m := s.newMicrosoftDeviceTest()
	host := m.newHost("ios", true)
	other := m.newHost("ios", true)

	var regToken string
	for range fleet.MicrosoftConditionalAccessMaxRegistrationAttempts {
		regToken = m.signIn(host)
	}
	require.Empty(t, m.start(host).SignInURL)
	// The prompt still shows: the cap only holds back the URL.
	require.True(t, m.signInRequired(host))
	m.signIn(other)

	// The last token still works while blocked, and a register call resets the counter.
	require.Equal(t, fleet.MicrosoftConditionalAccessRegisterNotAllowed, m.register(regToken, m.idToken(regToken, uuid.NewString(),
		func(c jwt.MapClaims) { c["aud"] = "another-app" })))
	m.signIn(host)

	// Once the first attempt is older than the window, URLs are handed out again.
	m.signIn(host)
	m.signIn(host)
	require.Empty(t, m.start(host).SignInURL)
	m.execSQL(`UPDATE microsoft_conditional_access_registrations SET first_registration_attempt_at = NOW(6) - INTERVAL 25 HOUR WHERE host_uuid = ?`, host.UUID)
	m.signIn(host)
}

// An agent only needs a shared enroll secret and an iPhone's UDID to enroll as its host. The
// Entra device it reports must never stand in for the one the iPhone signs in with.
func (s *integrationEnterpriseTestSuite) TestConditionalAccessMicrosoftAgentCantRegisterPhone() {
	t := s.T()
	ctx := t.Context()
	m := s.newMicrosoftDeviceTest()

	team, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name()})
	require.NoError(t, err)
	var tmResp teamResponse
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d", team.ID), map[string]any{
		"integrations": map[string]any{"conditional_access_enabled": true},
	}, http.StatusOK, &tmResp)
	secret := uuid.NewString()
	require.NoError(t, s.ds.ApplyEnrollSecrets(ctx, &team.ID, []*fleet.EnrollSecret{{Secret: secret}}))

	// enrollAgent enrolls orbit and osquery with the iPhone's UDID as their hardware UUID.
	enrollAgent := func(udid string) *fleet.Host {
		var orbitResp fleet.EnrollOrbitResponse
		s.DoJSON("POST", "/api/fleet/orbit/enroll", fleet.EnrollOrbitRequest{
			EnrollSecret: secret, HardwareUUID: udid, OsqueryIdentifier: udid, Platform: "darwin",
		}, http.StatusOK, &orbitResp)
		// Past the cooldown between enrollments with the same identifier.
		m.execSQL(`UPDATE hosts SET last_enrolled_at = NOW() - INTERVAL 1 HOUR WHERE uuid = ?`, udid)
		var osqueryResp contract.EnrollOsqueryAgentResponse
		s.DoJSON("POST", "/api/osquery/enroll", contract.EnrollOsqueryAgentRequest{
			EnrollSecret: secret, HostIdentifier: udid,
			HostDetails: map[string]map[string]string{"system_info": {"uuid": udid}},
		}, http.StatusOK, &osqueryResp)
		host, err := s.ds.HostByUUID(ctx, udid)
		require.NoError(t, err)
		host.OrbitNodeKey, host.NodeKey = &orbitResp.OrbitNodeKey, &osqueryResp.NodeKey
		return host
	}
	reportPlatform := func(host *fleet.Host, platform string, wantStatus int) {
		body, err := json.Marshal(submitDistributedQueryResultsRequestShim{
			NodeKey: *host.NodeKey,
			Results: map[string]json.RawMessage{
				"fleet_detail_query_os_version": json.RawMessage(fmt.Sprintf(`[{"name": "os", "version": "18.1", "platform": %q}]`, platform)),
			},
			Statuses: map[string]any{"fleet_detail_query_os_version": 0},
			Messages: map[string]string{},
			Stats:    map[string]*fleet.Stats{},
		})
		require.NoError(t, err)
		s.DoRawNoAuth("POST", "/api/osquery/distributed/write", body, wantStatus)
	}
	reportToken := func(host *fleet.Host, deviceID string) int {
		token := m.signer.sign(t, testEntraDeviceTokenClaims(testEntraTenantID, testEntraClientID, deviceID, "attacker@example.com",
			entraDeviceNonce(testConditionalAccessProxySecret, host.UUID), time.Now()))
		body, err := json.Marshal(fleet.OrbitPostEntraDeviceTokenRequest{OrbitNodeKey: *host.OrbitNodeKey, IDToken: token})
		require.NoError(t, err)
		res, err := http.Post(s.server.URL+"/api/fleet/orbit/entra_device_token", "application/json", bytes.NewReader(body)) //nolint:gosec,noctx
		require.NoError(t, err)
		require.NoError(t, res.Body.Close())
		return res.StatusCode
	}
	syncedDeviceIDs := func() []string {
		hosts, err := s.ds.ListAppleMobileConditionalAccessHosts(ctx, 0, 1000)
		require.NoError(t, err)
		var ids []string
		for _, h := range hosts {
			ids = append(ids, h.DeviceID)
		}
		return ids
	}
	platform := func(host *fleet.Host) string {
		h, err := s.ds.Host(ctx, host.ID)
		require.NoError(t, err)
		return h.Platform
	}

	// The iPhone is already enrolled when the agent takes its host.
	phone := m.newHost("ios", true)
	m.execSQL(`UPDATE hosts SET team_id = ?, osquery_host_id = uuid WHERE id = ?`, team.ID, phone.ID)
	agent := enrollAgent(phone.UUID)
	require.Equal(t, phone.ID, agent.ID)
	require.Equal(t, http.StatusBadRequest, reportToken(agent, uuid.NewString()))
	reportPlatform(agent, "darwin", http.StatusUnauthorized)
	require.Equal(t, "ios", platform(phone))
	require.Nil(t, m.status(phone))

	// The agent claims the UDID as a Mac before the iPhone enrolls, and may report another platform by then.
	for _, reported := range []string{"darwin", "ios"} {
		udid, claimedID := uuid.NewString(), uuid.NewString()
		agent := enrollAgent(udid)
		reportPlatform(agent, "darwin", http.StatusOK)
		require.Equal(t, http.StatusOK, reportToken(agent, claimedID))
		require.Equal(t, claimedID, m.deviceID(agent))
		reportPlatform(agent, reported, http.StatusOK)

		mdmHost := &fleet.Host{UUID: udid, HardwareSerial: "serial-" + udid, HardwareModel: "iPhone15,2", Platform: "ios"}
		require.NoError(t, s.ds.MDMAppleUpsertHost(ctx, mdmHost, fleet.PersonalEnrollmentTypeNone))
		require.Equal(t, agent.ID, mdmHost.ID)
		require.Equal(t, "ios", platform(agent))
		require.NotContains(t, syncedDeviceIDs(), claimedID, reported)
		require.Nil(t, m.status(agent), reported)
		require.Equal(t, http.StatusBadRequest, reportToken(agent, claimedID))
	}
}
