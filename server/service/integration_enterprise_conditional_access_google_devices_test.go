package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/android"
	"github.com/fleetdm/fleet/v4/server/service/conditional_access_google"
	"github.com/fleetdm/fleet/v4/server/service/conditional_access_google/mockserver"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

const googleTestCustomer = "C02cajzvg"

// googleDeviceTest drives the device side of Google conditional access against a
// connected integration.
type googleDeviceTest struct {
	*googleCATest
	syncer *GoogleConditionalAccessSyncer
	// cronActivities are the activities the sync cron logged.
	cronActivities []fleet.ActivityDetails
}

func (s *integrationEnterpriseTestSuite) newGoogleDeviceTest() *googleDeviceTest {
	g := &googleDeviceTest{googleCATest: s.newGoogleCATest()}
	g.syncer = NewGoogleConditionalAccessSyncer(s.ds, &GoogleConditionalAccessClient{
		Relay:         g.client,
		CloudIdentity: g.client.cloudIdentity,
	}, nil, func(_ context.Context, user *fleet.User, activity fleet.ActivityDetails) error {
		require.Nil(g.t, user)
		g.cronActivities = append(g.cronActivities, activity)
		return nil
	}, slog.New(slog.DiscardHandler))
	// Removed through the API so the server's cached app config doesn't keep the
	// setting into the next test.
	g.t.Cleanup(func() {
		s.token = s.getTestAdminToken()
		if g.getConfig().Integrations.GoogleConditionalAccess != nil {
			s.DoJSON("DELETE", "/api/latest/fleet/conditional_access/google", nil, http.StatusOK, &deleteGoogleConditionalAccessResponse{})
		}
	})
	return g
}

func (g *googleDeviceTest) connectIntegration() {
	key := newGoogleCATestKey(g.t, "sa@example.iam.gserviceaccount.com")
	g.connect(googleTestCustomer, "admin@example.com", key, http.StatusOK)
	g.client.reset()
}

// newIOSHost creates an iOS or iPadOS host enrolled in MDM; automatic makes it company-owned.
func (g *googleDeviceTest) newIOSHost(platform string, automatic bool) *fleet.Host {
	t := g.t
	host := test.NewHost(t, g.s.ds, platform+"-"+uuid.NewString(), "", uuid.NewString(), uuid.NewString(), time.Now(), test.WithPlatform(platform))
	cleanupCtx := context.WithoutCancel(t.Context())
	t.Cleanup(func() { _ = g.s.ds.DeleteHost(cleanupCtx, host.ID) })
	personal := fleet.PersonalEnrollmentTypeNone
	if !automatic {
		personal = fleet.PersonalEnrollmentTypeAccountDriven
	}
	require.NoError(t, g.s.ds.SetOrUpdateMDMData(t.Context(), host.ID, false, true, g.s.server.URL, automatic, fleet.WellKnownMDMFleet, "", personal))
	return host
}

// newAndroidHost enrolls an Android host the way Android MDM does, so eligibility is
// checked against the flags enrollment writes.
func (g *googleDeviceTest) newAndroidHost(companyOwned bool) *fleet.Host {
	t := g.t
	hostUUID := uuid.NewString()
	ah := &fleet.AndroidHost{
		Host: &fleet.Host{
			Hostname: "android-" + hostUUID, ComputerName: "android-" + hostUUID, Platform: "android",
			OSVersion: "Android 14", HardwareSerial: uuid.NewString(), UUID: hostUUID,
		},
		Device: &android.Device{DeviceID: strings.ReplaceAll(uuid.NewString(), "-", ""), AppliedPolicyID: new("1")},
	}
	ah.SetNodeKey(hostUUID)
	created, err := g.s.ds.NewAndroidHost(t.Context(), ah, companyOwned)
	require.NoError(t, err)
	host := created.Host
	cleanupCtx := context.WithoutCancel(t.Context())
	t.Cleanup(func() { _ = g.s.ds.DeleteHost(cleanupCtx, host.ID) })
	return host
}

func (g *googleDeviceTest) androidDeviceID(host *fleet.Host) string {
	var id string
	mysqltest.ExecAdhocSQL(g.t, g.s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(g.t.Context(), q, &id, `SELECT device_id FROM android_devices WHERE host_id = ?`, host.ID)
	})
	return id
}

func (g *googleDeviceTest) iosStatus(host *fleet.Host) fleet.GoogleConditionalAccessDeviceStatus {
	var resp fleet.GoogleConditionalAccessDeviceStatus
	res := g.s.DoRawNoAuth("POST", "/api/latest/fleet/device/"+host.UUID+"/conditional_access/google", nil, http.StatusOK)
	require.NoError(g.t, json.NewDecoder(res.Body).Decode(&resp))
	return resp
}

// signInRequired reads the flag the Self-service web clip gets with the device details.
func (g *googleDeviceTest) signInRequired(host *fleet.Host) bool {
	var resp getDeviceHostResponse
	res := g.s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+host.UUID, nil, http.StatusOK)
	require.NoError(g.t, json.NewDecoder(res.Body).Decode(&resp))
	return resp.GoogleConditionalAccessSignInRequired
}

// signIn returns the token in the sign-in URL the status route hands out.
func (g *googleDeviceTest) signIn(host *fleet.Host) string {
	st := g.iosStatus(host)
	require.NotEmpty(g.t, st.SignInURL, "%+v", st)
	u, err := url.Parse(st.SignInURL)
	require.NoError(g.t, err)
	require.Equal(g.t, "/api/v1/google-conditional-access/sign-in", u.Path)
	require.Equal(g.t, googleTestCustomer, u.Query().Get("googleCustomerId"))
	require.Equal(g.t, host.UUID, u.Query().Get("hostUuid"))
	require.NotEmpty(g.t, u.Query().Get("token"))
	return u.Query().Get("token")
}

func (g *googleDeviceTest) register(secret string, reg fleet.GoogleConditionalAccessRegistration, wantStatus int) fleet.GoogleConditionalAccessRegisterResult {
	return g.registerWithAuthorization("Bearer "+secret, reg, wantStatus)
}

func (g *googleDeviceTest) registerWithAuthorization(
	authorization string, reg fleet.GoogleConditionalAccessRegistration, wantStatus int,
) fleet.GoogleConditionalAccessRegisterResult {
	body, err := json.Marshal(reg)
	require.NoError(g.t, err)
	res := g.s.DoRawWithHeaders("POST", "/api/latest/fleet/google_conditional_access/register", body, wantStatus,
		map[string]string{"Authorization": authorization})
	var resp struct {
		Result fleet.GoogleConditionalAccessRegisterResult `json:"result"`
	}
	b, err := io.ReadAll(res.Body)
	require.NoError(g.t, err)
	require.NoError(g.t, json.Unmarshal(b, &resp), string(b))
	return resp.Result
}

func (g *googleDeviceTest) registerNames(token string, names ...string) fleet.GoogleConditionalAccessRegisterResult {
	return g.register("secret-"+googleTestCustomer, fleet.GoogleConditionalAccessRegistration{
		Token: token, Names: names, Customer: googleTestCustomer, Email: "user@example.com",
	}, http.StatusOK)
}

func (g *googleDeviceTest) states(host *fleet.Host) map[string]fleet.GoogleConditionalAccessDeviceUserState {
	states := map[string]fleet.GoogleConditionalAccessDeviceUserState{}
	mysqltest.ExecAdhocSQL(g.t, g.s.ds, func(q sqlx.ExtContext) error {
		var rows []fleet.GoogleConditionalAccessDeviceUser
		if err := sqlx.SelectContext(g.t.Context(), q, &rows, `SELECT device_user_name, state FROM google_conditional_access_device_users WHERE host_uuid = ?`, host.UUID); err != nil {
			return err
		}
		for _, r := range rows {
			states[r.Name] = r.State
		}
		return nil
	})
	return states
}

func (g *googleDeviceTest) registrationAttempts(host *fleet.Host) uint {
	var attempts uint
	mysqltest.ExecAdhocSQL(g.t, g.s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(g.t.Context(), q, &attempts,
			`SELECT registration_attempts FROM google_conditional_access_devices WHERE host_uuid = ?`, host.UUID)
	})
	return attempts
}

// registered reports whether the host has a name that is marked or waiting to be.
func (g *googleDeviceTest) registered(host *fleet.Host) bool {
	dev, err := g.s.ds.GetGoogleConditionalAccessDevice(g.t.Context(), host.UUID, googleTestCustomer)
	if !fleet.IsNotFound(err) {
		require.NoError(g.t, err)
	}
	return dev.Registered()
}

// managed reports whether every name the host is registered with is marked.
func (g *googleDeviceTest) managed(host *fleet.Host) bool {
	dev, err := g.s.ds.GetGoogleConditionalAccessDevice(g.t.Context(), host.UUID, googleTestCustomer)
	if !fleet.IsNotFound(err) {
		require.NoError(g.t, err)
	}
	return dev.Managed()
}

func (g *googleDeviceTest) hasDevice(host *fleet.Host) bool {
	_, err := g.s.ds.GetGoogleConditionalAccessDevice(g.t.Context(), host.UUID, googleTestCustomer)
	if fleet.IsNotFound(err) {
		return false
	}
	require.NoError(g.t, err)
	return true
}

// googleDeviceID returns the Google device ID host details show, "" when there's none.
func (g *googleDeviceTest) googleDeviceID(host *fleet.Host) string {
	var resp getHostResponse
	g.s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", host.ID), nil, http.StatusOK, &resp)
	require.NotNil(g.t, resp.Host)
	if resp.Host.GoogleDeviceID == nil {
		return ""
	}
	return *resp.Host.GoogleDeviceID
}

// googleDeviceIDActivity is the details of the activity both ways of binding a host log.
func googleDeviceIDActivity(host *fleet.Host, googleDeviceID string) string {
	return fmt.Sprintf(`{"host_id": %d, "host_display_name": %q, "google_device_id": %q}`, host.ID, host.DisplayName(), googleDeviceID)
}

// googleSignInActivity is the details of the activity a sign-in logs, which also names
// the Google account that signed in.
func googleSignInActivity(host *fleet.Host, googleDeviceID string) string {
	return fmt.Sprintf(`{"host_id": %d, "host_display_name": %q, "google_device_id": %q, "google_email": "user@example.com"}`,
		host.ID, host.DisplayName(), googleDeviceID)
}

func (g *googleDeviceTest) sync() {
	require.NoError(g.t, g.syncer.Sync(g.t.Context()))
}

// syncAfter runs the sync cron as if d had passed.
func (g *googleDeviceTest) syncAfter(d time.Duration) {
	g.syncer.now = func() time.Time { return time.Now().Add(d) }
	defer func() { g.syncer.now = time.Now }()
	g.sync()
}

func (g *googleDeviceTest) execSQL(stmt string, args ...any) {
	mysqltest.ExecAdhocSQL(g.t, g.s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(g.t.Context(), stmt, args...)
		return err
	})
}

func (s *integrationEnterpriseTestSuite) TestConditionalAccessGoogleDeviceRegistration() {
	t := s.T()
	g := s.newGoogleDeviceTest()

	ade := g.newIOSHost("ios", true)
	byod := g.newIOSHost("ios", false)
	mac := createHostAndDeviceToken(t, s.ds, "google-ca-mac-token")
	cleanupCtx := context.WithoutCancel(t.Context())
	t.Cleanup(func() { _ = s.ds.DeleteHost(cleanupCtx, mac.ID) })

	// Not connected: nothing is enabled and Google isn't called.
	require.False(t, g.signInRequired(ade))
	require.Equal(t, fleet.GoogleConditionalAccessDeviceStatus{}, g.iosStatus(ade))
	require.Empty(t, g.googleDeviceID(ade))
	g.sync()
	require.Zero(t, g.client.devCalls().googleCalls)
	g.register("anything", fleet.GoogleConditionalAccessRegistration{Token: "t"}, http.StatusUnauthorized)

	g.connectIntegration()

	// The device details tell a company-owned iPhone to sign in without counting an
	// attempt, however often they are read.
	for range fleet.GoogleConditionalAccessMaxRegistrationAttempts + 1 {
		require.True(t, g.signInRequired(ade))
	}
	require.False(t, g.hasDevice(ade))
	require.False(t, g.signInRequired(byod))

	// Starting a sign-in mints a token and counts an attempt, so a GET, which a browser or
	// a proxy may repeat, doesn't start one.
	s.DoRawNoAuth("GET", "/api/latest/fleet/device/"+ade.UUID+"/conditional_access/google", nil, http.StatusMethodNotAllowed)
	require.False(t, g.hasDevice(ade))

	// A company-owned iPhone is handed a sign-in URL; a personal one and a Mac aren't.
	token := g.signIn(ade)
	st := g.iosStatus(byod)
	require.Equal(t, fleet.GoogleConditionalAccessDeviceStatus{}, st)
	var macStatus fleet.GoogleConditionalAccessDeviceStatus
	res := s.DoRawNoAuth("POST", "/api/latest/fleet/device/google-ca-mac-token/conditional_access/google", nil, http.StatusOK)
	require.NoError(t, json.NewDecoder(res.Body).Decode(&macStatus))
	require.Equal(t, fleet.GoogleConditionalAccessDeviceStatus{}, macStatus)
	require.Empty(t, g.googleDeviceID(ade))

	// A wrong secret is refused and leaves the token usable.
	g.register("wrong", fleet.GoogleConditionalAccessRegistration{Token: token, Names: []string{"devices/x/deviceUsers/y"}}, http.StatusUnauthorized)
	g.register("", fleet.GoogleConditionalAccessRegistration{Token: token}, http.StatusUnauthorized)
	// The secret is a bearer token, whatever the case of the scheme.
	g.registerWithAuthorization("secret-"+googleTestCustomer, fleet.GoogleConditionalAccessRegistration{Token: "t"}, http.StatusUnauthorized)
	require.Equal(t, fleet.GoogleConditionalAccessRegisterNotAllowed,
		g.registerWithAuthorization("bearer secret-"+googleTestCustomer, fleet.GoogleConditionalAccessRegistration{Token: "t"}, http.StatusOK))

	// Registering two names stores and marks both, and binds the host to their device.
	activitiesBefore := s.countActivitiesOfType(fleet.ActivityTypeSetHostGoogleDeviceID{}.ActivityName())
	names := []string{"devices/ade/deviceUsers/1", "devices/ade/deviceUsers/2"}
	require.Equal(t, fleet.GoogleConditionalAccessRegisterDone, g.registerNames(token, names...))
	require.Equal(t, []string{names[0] + " " + ade.UUID, names[1] + " " + ade.UUID}, g.client.devCalls().managed)
	require.Equal(t, map[string]fleet.GoogleConditionalAccessDeviceUserState{
		names[0]: fleet.GoogleConditionalAccessDeviceUserManaged, names[1]: fleet.GoogleConditionalAccessDeviceUserManaged,
	}, g.states(ade))
	require.Equal(t, activitiesBefore+1, s.countActivitiesOfType(fleet.ActivityTypeSetHostGoogleDeviceID{}.ActivityName()))
	activityID := s.lastActivityOfTypeMatches(fleet.ActivityTypeSetHostGoogleDeviceID{}.ActivityName(), googleSignInActivity(ade, "ade"), 0)
	// The end user signed in, not a Fleet user.
	var fleetInitiated bool
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(t.Context(), q, &fleetInitiated, `SELECT fleet_initiated FROM activity_past WHERE id = ?`, activityID)
	})
	require.True(t, fleetInitiated)
	require.Equal(t, "ade", g.googleDeviceID(ade))

	// A registered host gets no URL and no attempt is counted.
	require.False(t, g.signInRequired(ade))
	require.Empty(t, g.iosStatus(ade).SignInURL)
	require.True(t, g.managed(ade))
	require.Zero(t, g.registrationAttempts(ade))

	// The token can't be replayed.
	require.Equal(t, fleet.GoogleConditionalAccessRegisterNotAllowed, g.registerNames(token, "devices/other/deviceUsers/1"))

	// A host unenrolled after the URL was handed out is refused.
	unenrolled := g.newIOSHost("ipados", true)
	token = g.signIn(unenrolled)
	require.NoError(t, s.ds.SetOrUpdateMDMData(t.Context(), unenrolled.ID, false, false, "", false, "", "", fleet.PersonalEnrollmentTypeNone))
	require.Equal(t, fleet.GoogleConditionalAccessRegisterNotAllowed, g.registerNames(token, "devices/u/deviceUsers/1"))
	require.Empty(t, g.states(unenrolled))

	// So is a host deleted after the URL was handed out.
	gone := g.newIOSHost("ios", true)
	token = g.signIn(gone)
	require.NoError(t, s.ds.DeleteHost(t.Context(), gone.ID))
	require.Equal(t, fleet.GoogleConditionalAccessRegisterNotAllowed, g.registerNames(token, "devices/gone/deviceUsers/1"))
	require.False(t, g.hasDevice(gone))

	// A name stored on another host is refused and nothing is stored.
	second := g.newIOSHost("ios", true)
	token = g.signIn(second)
	require.Equal(t, fleet.GoogleConditionalAccessRegisterNotAllowed, g.registerNames(token, "devices/second/deviceUsers/1", names[1]))
	require.Empty(t, g.states(second))

	// An expired token is refused.
	token = g.signIn(second)
	g.execSQL(`UPDATE google_conditional_access_devices SET registration_token_expires_at = NOW(6) - INTERVAL 1 SECOND WHERE host_uuid = ?`, second.UUID)
	require.Equal(t, fleet.GoogleConditionalAccessRegisterNotAllowed, g.registerNames(token, "devices/second/deviceUsers/1"))
	require.Empty(t, g.states(second))

	// A sign-in to another Workspace is refused.
	token = g.signIn(second)
	require.Equal(t, fleet.GoogleConditionalAccessRegisterNotAllowed, g.register("secret-"+googleTestCustomer,
		fleet.GoogleConditionalAccessRegistration{Token: token, Names: []string{"devices/second/deviceUsers/1"}, Customer: "C09other"}, http.StatusOK))
	require.Empty(t, g.states(second))

	// No names: nothing is stored and the attempt counter is reset.
	token = g.signIn(second)
	require.NotZero(t, g.registrationAttempts(second))
	require.Equal(t, fleet.GoogleConditionalAccessRegisterNotFound, g.registerNames(token))
	require.Empty(t, g.states(second))
	require.Zero(t, g.registrationAttempts(second))

	// A failed mark still registers the host; the cron marks the name on its next run.
	failing := "devices/second/deviceUsers/fails"
	g.client.setDev(func(d *googleDeviceMock) {
		d.markErrs = map[string]error{failing: errors.New("Google returned HTTP 500")}
	})
	token = g.signIn(second)
	require.Equal(t, fleet.GoogleConditionalAccessRegisterDone, g.registerNames(token, "devices/second/deviceUsers/ok", failing))
	require.Equal(t, map[string]fleet.GoogleConditionalAccessDeviceUserState{
		"devices/second/deviceUsers/ok": fleet.GoogleConditionalAccessDeviceUserManaged,
		failing:                         fleet.GoogleConditionalAccessDeviceUserPending,
	}, g.states(second))
	require.Empty(t, g.iosStatus(second).SignInURL)
	require.True(t, g.registered(second))
	require.False(t, g.managed(second))
	require.Equal(t, "second", g.googleDeviceID(second))
	g.client.setDev(func(d *googleDeviceMock) { d.markErrs = nil })
	g.sync()
	require.Equal(t, fleet.GoogleConditionalAccessDeviceUserPending, g.states(second)[failing], "retried before the backoff")
	g.syncAfter(2 * time.Minute)
	require.Equal(t, fleet.GoogleConditionalAccessDeviceUserManaged, g.states(second)[failing])
	require.True(t, g.managed(second))

	// Names under two device records are all stored and marked; the host shows the
	// first one's device.
	wiped := g.newIOSHost("ipados", true)
	token = g.signIn(wiped)
	require.Equal(t, fleet.GoogleConditionalAccessRegisterDone, g.registerNames(token, "devices/wiped-old/deviceUsers/1", "devices/wiped-new/deviceUsers/1"))
	require.Len(t, g.states(wiped), 2)
	require.Equal(t, "wiped-old", g.googleDeviceID(wiped))

	// A sign-in on a host whose names went stale replaces its device ID.
	g.execSQL(`UPDATE google_conditional_access_device_users SET state = 'stale' WHERE host_uuid = ?`, wiped.UUID)
	token = g.signIn(wiped)
	require.Equal(t, fleet.GoogleConditionalAccessRegisterDone, g.registerNames(token, "devices/wiped-newest/deviceUsers/1"))
	require.Equal(t, "wiped-newest", g.googleDeviceID(wiped))
	s.lastActivityOfTypeMatches(fleet.ActivityTypeSetHostGoogleDeviceID{}.ActivityName(), googleSignInActivity(wiped, "wiped-newest"), 0)
	require.Equal(t, map[string]fleet.GoogleConditionalAccessDeviceUserState{
		"devices/wiped-newest/deviceUsers/1": fleet.GoogleConditionalAccessDeviceUserManaged,
	}, g.states(wiped))

	// A lookup with a name that isn't a DeviceUser, or with more names than a sign-in
	// registers, is refused whole.
	strict := g.newIOSHost("ipados", true)
	strictNames := make([]string, fleet.GoogleConditionalAccessMaxSignInDeviceUsers+1)
	for i := range strictNames {
		strictNames[i] = fmt.Sprintf("devices/strict/deviceUsers/%d", i+1)
	}
	require.Equal(t, fleet.GoogleConditionalAccessRegisterError,
		g.registerNames(g.signIn(strict), strictNames[0], "devices/strict/deviceUsers/2/clientStates/x"))
	require.Empty(t, g.states(strict))
	require.Equal(t, fleet.GoogleConditionalAccessRegisterError, g.registerNames(g.signIn(strict), strictNames...))
	require.Empty(t, g.states(strict))

	// The most names it registers, with an email that isn't one left out of the activity.
	require.Equal(t, fleet.GoogleConditionalAccessRegisterDone, g.register("secret-"+googleTestCustomer, fleet.GoogleConditionalAccessRegistration{
		Token: g.signIn(strict), Names: strictNames[:fleet.GoogleConditionalAccessMaxSignInDeviceUsers],
		Customer: googleTestCustomer, Email: "not an email",
	}, http.StatusOK))
	require.Len(t, g.states(strict), fleet.GoogleConditionalAccessMaxSignInDeviceUsers)
	s.lastActivityOfTypeMatches(fleet.ActivityTypeSetHostGoogleDeviceID{}.ActivityName(), googleDeviceIDActivity(strict, "strict"), 0)

	// A sign-in that finishes after an admin set the host's ID doesn't replace that registration.
	late := g.newIOSHost("ios", true)
	token = g.signIn(late)
	lateNames := []string{"devices/late-admin/deviceUsers/1", "devices/late-admin/deviceUsers/2"}
	g.client.setDev(func(d *googleDeviceMock) { d.deviceUsers = map[string][]string{"late-admin": lateNames} })
	s.DoJSON("PUT", fmt.Sprintf("/api/latest/fleet/hosts/%d/google_device_id", late.ID),
		map[string]any{"google_device_id": "late-admin"}, http.StatusOK, &putHostGoogleDeviceIDResponse{})
	require.Equal(t, fleet.GoogleConditionalAccessRegisterNotAllowed, g.registerNames(token, "devices/late-user/deviceUsers/1"))
	require.Equal(t, "late-admin", g.googleDeviceID(late))
	require.Equal(t, map[string]fleet.GoogleConditionalAccessDeviceUserState{
		lateNames[0]: fleet.GoogleConditionalAccessDeviceUserManaged, lateNames[1]: fleet.GoogleConditionalAccessDeviceUserManaged,
	}, g.states(late))

	// With no key stored the host is still registered, and its names wait for the cron.
	keyless := g.newIOSHost("ios", true)
	token = g.signIn(keyless)
	require.NoError(t, s.ds.DeleteMDMConfigAssetsByName(t.Context(), []fleet.MDMAssetName{fleet.MDMAssetGoogleConditionalAccessServiceAccountKey}))
	require.Equal(t, fleet.GoogleConditionalAccessRegisterDone, g.registerNames(token, "devices/keyless/deviceUsers/1"))
	require.Equal(t, map[string]fleet.GoogleConditionalAccessDeviceUserState{
		"devices/keyless/deviceUsers/1": fleet.GoogleConditionalAccessDeviceUserPending,
	}, g.states(keyless))
	g.connectIntegration()

	// A sign-in started before the integration was removed is refused like any other call.
	orphan := g.newIOSHost("ios", true)
	orphanReg := fleet.GoogleConditionalAccessRegistration{Names: []string{"devices/orphan/deviceUsers/1"}, Email: "user@example.com"}
	orphanReg.Token, orphanReg.Customer = g.signIn(orphan), googleTestCustomer
	s.DoJSON("DELETE", "/api/latest/fleet/conditional_access/google", nil, http.StatusOK, &deleteGoogleConditionalAccessResponse{})
	g.register("secret-"+googleTestCustomer, orphanReg, http.StatusUnauthorized)
	g.connectIntegration()

	// One started under a customer the integration has since left is refused too.
	orphanReg.Token, orphanReg.Customer = g.signIn(orphan), "C03other"
	g.connect("C03other", "admin@example.com", newGoogleCATestKey(t, "sa@example.iam.gserviceaccount.com"), http.StatusOK)
	require.Equal(t, fleet.GoogleConditionalAccessRegisterNotAllowed, g.register("secret-C03other", orphanReg, http.StatusOK))
	require.Empty(t, g.states(orphan))
}

func (s *integrationEnterpriseTestSuite) TestConditionalAccessGoogleDeviceRetryCap() {
	t := s.T()
	g := s.newGoogleDeviceTest()
	g.connectIntegration()
	host := g.newIOSHost("ios", true)

	for range fleet.GoogleConditionalAccessMaxRegistrationAttempts {
		g.signIn(host)
	}
	st := g.iosStatus(host)
	// The cap is reached: no URL is handed out.
	require.Equal(t, fleet.GoogleConditionalAccessDeviceStatus{}, st)

	// Once the first attempt is older than the window, a URL is handed out again.
	g.execSQL(`UPDATE google_conditional_access_devices SET first_registration_attempt_at = NOW(6) - INTERVAL 25 HOUR WHERE host_uuid = ?`, host.UUID)
	g.signIn(host)
	g.signIn(host)
	token := g.signIn(host)
	require.Empty(t, g.iosStatus(host).SignInURL)

	// A register call resets the counter, whatever its result. The last token is
	// still valid while blocked.
	require.Equal(t, fleet.GoogleConditionalAccessRegisterNotFound, g.registerNames(token))
	g.signIn(host)

	// A sign-in URL that can't be built counts no attempt.
	broken := g.newIOSHost("ios", true)
	g.client.setDev(func(d *googleDeviceMock) { d.signInErr = errors.New("invalid relay uri") })
	s.DoRawNoAuth("POST", "/api/latest/fleet/device/"+broken.UUID+"/conditional_access/google", nil, http.StatusInternalServerError)
	g.client.setDev(func(d *googleDeviceMock) { d.signInErr = nil })
	require.False(t, g.hasDevice(broken))
}

func (s *integrationEnterpriseTestSuite) TestConditionalAccessGoogleUnmark() {
	t := s.T()
	g := s.newGoogleDeviceTest()
	g.connectIntegration()

	register := func(host *fleet.Host, names ...string) {
		require.Equal(t, fleet.GoogleConditionalAccessRegisterDone, g.registerNames(g.signIn(host), names...))
	}

	// The admin removal queues the names, and the cron unmarks and removes them.
	removed := g.newIOSHost("ios", true)
	register(removed, "devices/removed/deviceUsers/1", "devices/removed/deviceUsers/2")
	removedPath := fmt.Sprintf("/api/latest/fleet/hosts/%d/google_device_id", removed.ID)
	s.Do("DELETE", removedPath, nil, http.StatusNoContent)
	require.Equal(t, map[string]fleet.GoogleConditionalAccessDeviceUserState{
		"devices/removed/deviceUsers/1": fleet.GoogleConditionalAccessDeviceUserUnmanaging,
		"devices/removed/deviceUsers/2": fleet.GoogleConditionalAccessDeviceUserUnmanaging,
	}, g.states(removed))
	s.lastActivityOfTypeMatches(fleet.ActivityTypeDeletedHostGoogleDeviceID{}.ActivityName(), googleDeviceIDActivity(removed, "removed"), 0)
	// The ID is gone at once and the host can register again right away.
	require.Empty(t, g.googleDeviceID(removed))
	require.False(t, g.registered(removed))
	// Removing it again logs nothing.
	before := s.countActivitiesOfType(fleet.ActivityTypeDeletedHostGoogleDeviceID{}.ActivityName())
	s.Do("DELETE", removedPath, nil, http.StatusNoContent)
	require.Equal(t, before, s.countActivitiesOfType(fleet.ActivityTypeDeletedHostGoogleDeviceID{}.ActivityName()))
	g.sync()
	_, _, _, unmanaged := g.client.calls()
	require.ElementsMatch(t, []string{"devices/removed/deviceUsers/1", "devices/removed/deviceUsers/2"}, unmanaged)
	require.Empty(t, g.states(removed))
	require.False(t, g.hasDevice(removed))

	// Whoever can write the host can remove its registration.
	newUser := func(name string, role string) *fleet.User {
		u := &fleet.User{Name: name, Email: name + "@example.com", GlobalRole: &role}
		require.NoError(t, u.SetPassword(test.GoodPassword, 10, 10))
		_, err := s.ds.NewUser(t.Context(), u)
		require.NoError(t, err)
		return u
	}
	maintainer := newUser("gca-device-maintainer", fleet.RoleMaintainer)
	s.setTokenForTest(t, maintainer.Email, test.GoodPassword)
	s.Do("DELETE", removedPath, nil, http.StatusNoContent)
	observer := newUser("gca-device-observer", fleet.RoleObserver)
	s.setTokenForTest(t, observer.Email, test.GoodPassword)
	s.Do("DELETE", removedPath, nil, http.StatusForbidden)
	s.token = s.getTestAdminToken()

	// Deleting the host queues the names; a record Google no longer has counts as
	// unmarked, and a failed unmark is retried. Its backoff counts from the queueing,
	// however long ago the name was registered.
	deleted := g.newIOSHost("ios", true)
	register(deleted, "devices/deleted/deviceUsers/gone", "devices/deleted/deviceUsers/flaky")
	g.execSQL(`UPDATE google_conditional_access_device_users SET created_at = NOW(6) - INTERVAL 1 DAY WHERE host_uuid = ?`, deleted.UUID)
	g.client.reset()
	g.client.setDev(func(d *googleDeviceMock) {
		d.unmarkErrs = map[string]error{
			"devices/deleted/deviceUsers/gone":  googleResourceError{status: http.StatusNotFound},
			"devices/deleted/deviceUsers/flaky": errors.New("Google returned HTTP 503"),
		}
	})
	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d", deleted.ID), nil, http.StatusOK)
	g.sync()
	require.Equal(t, map[string]fleet.GoogleConditionalAccessDeviceUserState{
		"devices/deleted/deviceUsers/flaky": fleet.GoogleConditionalAccessDeviceUserUnmanaging,
	}, g.states(deleted))
	g.client.setDev(func(d *googleDeviceMock) { d.unmarkErrs = nil })
	g.sync()
	require.Equal(t, fleet.GoogleConditionalAccessDeviceUserUnmanaging, g.states(deleted)["devices/deleted/deviceUsers/flaky"], "retried before the backoff")
	g.syncAfter(2 * time.Minute)
	require.Empty(t, g.states(deleted))
	require.False(t, g.hasDevice(deleted))

	// A 403 on an unmark means the device left the Workspace only when Google can't read
	// the device either. A readable device means the service account can't write, and the
	// unmark is kept for a retry.
	left := g.newIOSHost("ios", true)
	register(left, "devices/left/deviceUsers/1")
	denied := g.newIOSHost("ios", true)
	register(denied, "devices/denied/deviceUsers/1")
	g.client.setDev(func(d *googleDeviceMock) {
		d.unmarkErrs = map[string]error{
			"devices/left/deviceUsers/1":   googleResourceError{status: http.StatusForbidden},
			"devices/denied/deviceUsers/1": googleResourceError{status: http.StatusForbidden},
		}
		d.leftDevices = map[string]bool{"left": true}
	})
	for _, h := range []*fleet.Host{left, denied} {
		s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d", h.ID), nil, http.StatusOK)
	}
	g.sync()
	require.Empty(t, g.states(left))
	require.False(t, g.hasDevice(left))
	require.Equal(t, map[string]fleet.GoogleConditionalAccessDeviceUserState{
		"devices/denied/deviceUsers/1": fleet.GoogleConditionalAccessDeviceUserUnmanaging,
	}, g.states(denied))
	g.client.setDev(func(d *googleDeviceMock) { d.unmarkErrs, d.leftDevices = nil, nil })
	g.syncAfter(time.Hour)
	require.Empty(t, g.states(denied))

	// A name registered again while the cron unmarks it is marked again, since the
	// UNMANAGED write may have landed after the registration's MANAGED one.
	raced := g.newIOSHost("ios", true)
	racedName := "devices/raced/deviceUsers/1"
	register(raced, racedName)
	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d/google_device_id", raced.ID), nil, http.StatusNoContent)
	g.client.reset()
	g.client.setDev(func(d *googleDeviceMock) {
		d.onUnmark = func(name string) {
			if name == racedName {
				g.execSQL(`UPDATE google_conditional_access_device_users SET state = ? WHERE device_user_name = ?`,
					fleet.GoogleConditionalAccessDeviceUserManaged, name)
			}
		}
	})
	g.sync()
	_, _, _, unmanaged = g.client.calls()
	require.Equal(t, []string{racedName}, unmanaged)
	require.Equal(t, []string{racedName + " " + raced.UUID}, g.client.devCalls().managed)
	require.Equal(t, map[string]fleet.GoogleConditionalAccessDeviceUserState{racedName: fleet.GoogleConditionalAccessDeviceUserManaged}, g.states(raced))
	g.client.setDev(func(d *googleDeviceMock) { d.onUnmark = nil })

	// A deleted host's failed mark is never retried.
	failed := g.newIOSHost("ios", true)
	g.client.setDev(func(d *googleDeviceMock) {
		d.markErrs = map[string]error{"devices/failed/deviceUsers/1": errors.New("Google returned HTTP 500")}
	})
	register(failed, "devices/failed/deviceUsers/1")
	g.client.setDev(func(d *googleDeviceMock) { d.markErrs = nil })
	require.NoError(t, s.ds.DeleteHost(t.Context(), failed.ID))
	g.client.reset()
	g.sync()
	require.Empty(t, g.client.devCalls().managed)
	_, _, _, unmanaged = g.client.calls()
	require.Equal(t, []string{"devices/failed/deviceUsers/1"}, unmanaged)

	// A registration that commits after the host's unenrollment queued nothing is swept
	// up and unmarked by the cron.
	late := g.newIOSHost("ios", true)
	register(late, "devices/late/deviceUsers/1")
	g.execSQL(`UPDATE host_mdm SET enrolled = 0 WHERE host_id = ?`, late.ID)
	g.client.reset()
	g.sync()
	_, _, _, unmanaged = g.client.calls()
	require.Equal(t, []string{"devices/late/deviceUsers/1"}, unmanaged)
	require.Empty(t, g.states(late))
	require.Empty(t, g.googleDeviceID(late))
}

func (s *integrationEnterpriseTestSuite) TestConditionalAccessGoogleStaleNames() {
	t := s.T()
	g := s.newGoogleDeviceTest()
	g.connectIntegration()

	// A 404 on a retried mark sets the name stale: the host signs in again and nothing is
	// queued for unmark.
	host := g.newIOSHost("ios", true)
	name := "devices/stale/deviceUsers/1"
	g.client.setDev(func(d *googleDeviceMock) { d.markErrs = map[string]error{name: errors.New("Google returned HTTP 500")} })
	require.Equal(t, fleet.GoogleConditionalAccessRegisterDone, g.registerNames(g.signIn(host), name))
	g.client.setDev(func(d *googleDeviceMock) {
		d.markErrs = map[string]error{name: googleResourceError{status: http.StatusNotFound}}
	})
	g.syncAfter(2 * time.Minute)
	require.Equal(t, map[string]fleet.GoogleConditionalAccessDeviceUserState{name: fleet.GoogleConditionalAccessDeviceUserStale}, g.states(host))
	g.signIn(host)
	_, _, _, unmanaged := g.client.calls()
	require.Empty(t, unmanaged)

	// A 403 on a retried mark sets the name stale only when Google can't read its device
	// either. A readable device means the service account can't write: the name stays
	// pending with the error and is retried.
	left, denied := g.newIOSHost("ios", true), g.newIOSHost("ios", true)
	leftName, deniedName := "devices/left403/deviceUsers/1", "devices/denied403/deviceUsers/1"
	g.client.setDev(func(d *googleDeviceMock) {
		d.markErrs = map[string]error{leftName: errors.New("Google returned HTTP 500"), deniedName: errors.New("Google returned HTTP 500")}
	})
	require.Equal(t, fleet.GoogleConditionalAccessRegisterDone, g.registerNames(g.signIn(left), leftName))
	require.Equal(t, fleet.GoogleConditionalAccessRegisterDone, g.registerNames(g.signIn(denied), deniedName))
	g.client.setDev(func(d *googleDeviceMock) {
		d.markErrs = map[string]error{
			leftName:   googleResourceError{status: http.StatusForbidden},
			deniedName: googleResourceError{status: http.StatusForbidden},
		}
		d.leftDevices = map[string]bool{"left403": true}
	})
	g.syncAfter(2 * time.Minute)
	require.Equal(t, map[string]fleet.GoogleConditionalAccessDeviceUserState{leftName: fleet.GoogleConditionalAccessDeviceUserStale}, g.states(left))
	require.Equal(t, map[string]fleet.GoogleConditionalAccessDeviceUserState{deniedName: fleet.GoogleConditionalAccessDeviceUserPending}, g.states(denied))
	require.True(t, g.registered(denied))

	// Google is only asked whether a device still exists after a write to it fails, so
	// marked names cost no call on either cron.
	two := g.newIOSHost("ios", true)
	g.client.setDev(func(d *googleDeviceMock) { d.markErrs = nil })
	require.Equal(t, fleet.GoogleConditionalAccessRegisterDone, g.registerNames(g.signIn(two), "devices/two/deviceUsers/1"))
	g.client.setDev(func(d *googleDeviceMock) {
		d.goneDevices = map[string]bool{"two": true}
		d.googleCalls = 0
	})
	g.sync()
	require.NoError(t, g.syncer.RetryAndroidHosts(t.Context()))
	require.Zero(t, g.client.devCalls().googleCalls)
	require.Equal(t, map[string]fleet.GoogleConditionalAccessDeviceUserState{
		"devices/two/deviceUsers/1": fleet.GoogleConditionalAccessDeviceUserManaged,
	}, g.states(two))
}

func (s *integrationEnterpriseTestSuite) TestConditionalAccessGoogleDelegationFailure() {
	t := s.T()
	g := s.newGoogleDeviceTest()
	g.connectIntegration()

	getRow := func() *fleet.ConditionalAccessGoogleIntegration {
		row, err := s.ds.GetGoogleConditionalAccessIntegration(t.Context())
		require.NoError(t, err)
		return row
	}

	// A connected integration with nothing to do makes no Google call, so a delegation
	// that would be refused goes unnoticed until there is work.
	g.client.reset()
	g.client.checkErr = googleAuthError{}
	require.NoError(t, g.syncer.Sync(t.Context()))
	require.NoError(t, g.syncer.RetryAndroidHosts(t.Context()))
	checks, _, _, _ := g.client.calls()
	require.Empty(t, checks)
	require.Equal(t, fleet.ConditionalAccessGoogleStateConnected, getRow().State)
	g.client.checkErr = nil

	// A refusal during the work fails the run and is shown on the integration.
	host := g.newIOSHost("ios", true)
	name := "devices/auth/deviceUsers/1"
	require.Equal(t, fleet.GoogleConditionalAccessRegisterDone, g.registerNames(g.signIn(host), name))
	g.client.setDev(func(d *googleDeviceMock) { d.unmarkErrs = map[string]error{name: googleAuthError{}} })
	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d", host.ID), nil, http.StatusOK)
	require.Error(t, g.syncer.Sync(t.Context()))
	row := getRow()
	require.Equal(t, fleet.ConditionalAccessGoogleStateDelegationFailed, row.State)
	require.NotNil(t, row.ErrorMessage)

	// While it shows the failure, each run checks the delegation first, and the runs that
	// keep failing don't report it again.
	g.client.checkErr = googleAuthError{}
	require.NoError(t, g.syncer.Sync(t.Context()))
	require.NoError(t, g.syncer.RetryAndroidHosts(t.Context()))
	require.Equal(t, fleet.ConditionalAccessGoogleStateDelegationFailed, getRow().State)
	// Once Google accepts it again the integration shows connected and the work resumes.
	g.client.checkErr = nil
	g.client.setDev(func(d *googleDeviceMock) { d.unmarkErrs = nil })
	g.sync()
	require.Empty(t, g.states(host))
	row = getRow()
	require.Equal(t, fleet.ConditionalAccessGoogleStateConnected, row.State)
	require.Nil(t, row.ErrorMessage)

	// A 403 on a write and on its device reads as the device leaving the Workspace only
	// once the delegation check passes: an admin whose device privileges were revoked gets
	// 403s on every device, and the names are kept.
	revoked := g.newIOSHost("ios", true)
	revokedName := "devices/revoked/deviceUsers/1"
	g.client.setDev(func(d *googleDeviceMock) {
		d.markErrs = map[string]error{revokedName: errors.New("Google returned HTTP 500")}
	})
	require.Equal(t, fleet.GoogleConditionalAccessRegisterDone, g.registerNames(g.signIn(revoked), revokedName))
	g.client.setDev(func(d *googleDeviceMock) {
		d.markErrs = map[string]error{revokedName: googleResourceError{status: http.StatusForbidden}}
		d.leftDevices = map[string]bool{"revoked": true}
	})
	g.client.checkErr = googleAuthError{}
	g.syncer.now = func() time.Time { return time.Now().Add(2 * time.Minute) }
	require.Error(t, g.syncer.Sync(t.Context()))
	g.syncer.now = time.Now
	require.Equal(t, fleet.ConditionalAccessGoogleStateDelegationFailed, getRow().State)
	require.Equal(t, map[string]fleet.GoogleConditionalAccessDeviceUserState{revokedName: fleet.GoogleConditionalAccessDeviceUserPending}, g.states(revoked))
	g.client.checkErr = nil
	g.client.setDev(func(d *googleDeviceMock) { d.markErrs, d.leftDevices = nil, nil })
	row = getRow()

	// A recovered delegation doesn't connect an integration fleetdm.com never registered.
	row.ProxyServerSecret, row.State, row.ErrorMessage = "", fleet.ConditionalAccessGoogleStateDelegationFailed, new("refused")
	require.NoError(t, s.ds.SaveGoogleConditionalAccessIntegration(t.Context(), row))
	g.sync()
	require.Equal(t, fleet.ConditionalAccessGoogleStateDelegationFailed, getRow().State)
}

func (s *integrationEnterpriseTestSuite) TestConditionalAccessGoogleBookmarkMigration() {
	t := s.T()
	g := s.newGoogleDeviceTest()
	g.connectIntegration()

	migrated := g.newIOSHost("ios", true)
	gone := g.newIOSHost("ios", true)
	personal := g.newIOSHost("ios", false)
	// Rows as the migration from the bookmark flow's table leaves them: no customer, no names.
	for host, deviceID := range map[*fleet.Host]string{migrated: "bm-device", gone: "bm-gone", personal: "bm-personal"} {
		g.execSQL(`INSERT INTO google_conditional_access_devices (host_uuid, customer_id, google_device_id) VALUES (?, '', ?)`, host.UUID, deviceID)
		require.Equal(t, deviceID, g.googleDeviceID(host))
	}
	g.client.setDev(func(d *googleDeviceMock) {
		d.deviceUsers = map[string][]string{
			"bm-device":   {"devices/bm-device/deviceUsers/1", "devices/bm-device/deviceUsers/2"},
			"bm-personal": {"devices/bm-personal/deviceUsers/1"},
		}
		d.goneDevices = map[string]bool{"bm-gone": true}
	})

	// Before the migration pass the host signs in as usual.
	g.signIn(migrated)
	g.sync()
	require.Equal(t, map[string]fleet.GoogleConditionalAccessDeviceUserState{
		"devices/bm-device/deviceUsers/1": fleet.GoogleConditionalAccessDeviceUserManaged,
		"devices/bm-device/deviceUsers/2": fleet.GoogleConditionalAccessDeviceUserManaged,
	}, g.states(migrated))
	require.Empty(t, g.iosStatus(migrated).SignInURL)
	require.True(t, g.managed(migrated))
	require.Equal(t, "bm-device", g.googleDeviceID(migrated))
	require.Empty(t, g.states(gone))
	require.NotEmpty(t, g.iosStatus(gone).SignInURL)
	// A personal host is never migrated, and keeps its device ID until an admin removes it.
	require.Empty(t, g.states(personal))
	require.Equal(t, "bm-personal", g.googleDeviceID(personal))
	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d/google_device_id", personal.ID), nil, http.StatusNoContent)
	require.Empty(t, g.googleDeviceID(personal))
	require.False(t, g.hasDevice(personal))

	// Neither a migrated host nor one whose device is gone is looked up again.
	g.client.setDev(func(d *googleDeviceMock) { d.googleCalls = 0 })
	g.sync()
	require.Zero(t, g.client.devCalls().googleCalls)
	// Hours later the host whose device was gone is looked up once more.
	g.syncAfter(7 * time.Hour)
	require.Equal(t, 1, g.client.devCalls().googleCalls)

	// A listing that fails for another reason is left alone for as long.
	failing := g.newIOSHost("ios", true)
	g.execSQL(`INSERT INTO google_conditional_access_devices (host_uuid, customer_id, google_device_id) VALUES (?, '', 'bm-failing')`, failing.UUID)
	g.client.setDev(func(d *googleDeviceMock) {
		d.googleCalls = 0
		d.listErr = errors.New("listing has more pages than expected")
	})
	g.sync()
	g.sync()
	require.Equal(t, 1, g.client.devCalls().googleCalls)
	g.client.setDev(func(d *googleDeviceMock) { d.listErr = nil })

	// An admin removal drops the device ID with the names, so the sync doesn't migrate the host again.
	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d/google_device_id", migrated.ID), nil, http.StatusNoContent)
	require.Empty(t, g.googleDeviceID(migrated))
	s.lastActivityOfTypeMatches(fleet.ActivityTypeDeletedHostGoogleDeviceID{}.ActivityName(),
		fmt.Sprintf(`{"host_id": %d, "host_display_name": %q, "google_device_id": "bm-device"}`, migrated.ID, migrated.DisplayName()), 0)
	g.sync()
	require.Empty(t, g.states(migrated))
	require.False(t, g.registered(migrated))
}

func (s *integrationEnterpriseTestSuite) TestConditionalAccessGoogleAndroidResolution() {
	t := s.T()
	g := s.newGoogleDeviceTest()
	managed := fleet.GoogleConditionalAccessDeviceUserManaged

	host := g.newAndroidHost(true)
	personal := g.newAndroidHost(false)
	hostAndroidID := g.androidDeviceID(host)

	// Not connected: Google isn't called.
	g.sync()
	require.Zero(t, g.client.devCalls().googleCalls)

	// Once connected, the cron registers the company-owned host with no sign-in. A
	// re-enrolled device can leave a second record with the same deviceId.
	g.connectIntegration()
	g.client.setDev(func(d *googleDeviceMock) {
		d.androidRecords = map[string][]string{hostAndroidID: {"and-live", "and-leftover"}}
		d.deviceUsers = map[string][]string{
			"and-live":     {"devices/and-live/deviceUsers/1", "devices/and-live/deviceUsers/2"},
			"and-leftover": {"devices/and-leftover/deviceUsers/1"},
		}
	})
	g.sync()
	require.Equal(t, map[string]fleet.GoogleConditionalAccessDeviceUserState{
		"devices/and-live/deviceUsers/1": managed, "devices/and-live/deviceUsers/2": managed, "devices/and-leftover/deviceUsers/1": managed,
	}, g.states(host))
	require.Equal(t, "and-live", g.googleDeviceID(host))
	require.ElementsMatch(t, []string{
		"devices/and-live/deviceUsers/1 " + host.UUID, "devices/and-live/deviceUsers/2 " + host.UUID, "devices/and-leftover/deviceUsers/1 " + host.UUID,
	}, g.client.devCalls().managed)
	require.Equal(t, []string{hostAndroidID}, g.client.devCalls().finds)
	// The activity is automated and names no Google account.
	require.Len(t, g.cronActivities, 1)
	require.Equal(t, fleet.ActivityTypeSetHostGoogleDeviceID{
		HostID: host.ID, HostDisplayName: host.DisplayName(), GoogleDeviceID: "and-live", Automated: true,
	}, g.cronActivities[0])
	require.True(t, g.cronActivities[0].(fleet.ActivityTypeSetHostGoogleDeviceID).WasFromAutomation())
	// A personal host is never resolved.
	require.False(t, g.hasDevice(personal))

	// A registered host isn't searched for again.
	g.sync()
	require.Len(t, g.client.devCalls().finds, 1)

	// A host Google has no record of yet is tried on three runs in a row, then only by
	// the hourly run.
	late := g.newAndroidHost(true)
	lateAndroidID := g.androidDeviceID(late)
	for range 4 {
		g.sync()
	}
	require.Equal(t, []string{hostAndroidID, lateAndroidID, lateAndroidID, lateAndroidID}, g.client.devCalls().finds)
	require.Empty(t, g.states(late))
	require.NoError(t, g.syncer.RetryAndroidHosts(t.Context()))
	require.Len(t, g.client.devCalls().finds, 5)

	// A record with a DeviceUser stored on another host leaves the host unregistered.
	g.client.setDev(func(d *googleDeviceMock) { d.androidRecords[lateAndroidID] = []string{"and-live"} })
	require.NoError(t, g.syncer.RetryAndroidHosts(t.Context()))
	require.Empty(t, g.states(late))
	require.Empty(t, g.googleDeviceID(late))
	require.Len(t, g.cronActivities, 1)

	// Once its own record appears, the hourly run registers it.
	g.client.setDev(func(d *googleDeviceMock) {
		d.androidRecords[lateAndroidID] = []string{"and-late"}
		d.deviceUsers["and-late"] = []string{"devices/and-late/deviceUsers/1"}
	})
	require.NoError(t, g.syncer.RetryAndroidHosts(t.Context()))
	require.Equal(t, map[string]fleet.GoogleConditionalAccessDeviceUserState{"devices/and-late/deviceUsers/1": managed}, g.states(late))
	require.Equal(t, "and-late", g.googleDeviceID(late))
	require.Len(t, g.cronActivities, 2)
	require.Zero(t, g.registrationAttempts(late))

	// A host whose names went stale is registered again, with no new activity since its
	// device ID didn't change.
	g.execSQL(`UPDATE google_conditional_access_device_users SET state = ? WHERE host_uuid = ?`,
		fleet.GoogleConditionalAccessDeviceUserStale, late.UUID)
	g.sync()
	require.Equal(t, map[string]fleet.GoogleConditionalAccessDeviceUserState{"devices/and-late/deviceUsers/1": managed}, g.states(late))
	require.Len(t, g.cronActivities, 2)

	// A bookmark-era device ID whose record is gone is replaced by the resolved one.
	bookmark := g.newAndroidHost(true)
	g.execSQL(`INSERT INTO google_conditional_access_devices (host_uuid, customer_id, google_device_id) VALUES (?, '', 'bm-dead')`, bookmark.UUID)
	g.client.setDev(func(d *googleDeviceMock) {
		d.goneDevices = map[string]bool{"bm-dead": true}
		d.androidRecords[g.androidDeviceID(bookmark)] = []string{"and-bookmark"}
		d.deviceUsers["and-bookmark"] = []string{"devices/and-bookmark/deviceUsers/1"}
	})
	g.sync()
	require.Equal(t, map[string]fleet.GoogleConditionalAccessDeviceUserState{"devices/and-bookmark/deviceUsers/1": managed}, g.states(bookmark))
	require.Equal(t, "and-bookmark", g.googleDeviceID(bookmark))

	// Unenrolling queues the unmark, and the host isn't resolved again.
	_, err := s.ds.SetAndroidHostUnenrolled(t.Context(), host.ID)
	require.NoError(t, err)
	finds := len(g.client.devCalls().finds)
	g.sync()
	require.Empty(t, g.states(host))
	require.Len(t, g.client.devCalls().finds, finds)

	// An outage stops the pass without counting an attempt; another failure counts one.
	outage := g.newAndroidHost(true)
	g.client.setDev(func(d *googleDeviceMock) { d.listErr = googleUnavailableError{} })
	require.Error(t, g.syncer.Sync(t.Context()))
	require.False(t, g.hasDevice(outage))
	g.client.setDev(func(d *googleDeviceMock) { d.listErr = errors.New("listing has more pages than expected") })
	g.sync()
	require.EqualValues(t, 1, g.registrationAttempts(outage))
	g.client.setDev(func(d *googleDeviceMock) { d.listErr = nil })

	// The hourly run leaves the hosts the sync cron still tries on every run.
	finds = len(g.client.devCalls().finds)
	require.NoError(t, g.syncer.RetryAndroidHosts(t.Context()))
	require.Len(t, g.client.devCalls().finds, finds)
}

func (s *integrationEnterpriseTestSuite) TestConditionalAccessGoogleCleanup() {
	t := s.T()
	g := s.newGoogleDeviceTest()
	g.connectIntegration()

	// After a customer change the previous customer's rows don't count, the cron deletes
	// them, and a host registering under the new customer takes its row over.
	kept := g.newIOSHost("ios", true)
	takeover := g.newIOSHost("ios", true)
	require.Equal(t, fleet.GoogleConditionalAccessRegisterDone, g.registerNames(g.signIn(kept), "devices/kept/deviceUsers/1"))
	require.Equal(t, fleet.GoogleConditionalAccessRegisterDone, g.registerNames(g.signIn(takeover), "devices/takeover/deviceUsers/1"))
	g.execSQL(`UPDATE google_conditional_access_devices SET customer_id = 'C03previous' WHERE host_uuid IN (?, ?)`, kept.UUID, takeover.UUID)
	require.False(t, g.registered(takeover))
	require.Empty(t, g.googleDeviceID(kept))
	require.Equal(t, fleet.GoogleConditionalAccessRegisterDone, g.registerNames(g.signIn(takeover), "devices/takeover/deviceUsers/2"))
	require.Equal(t, map[string]fleet.GoogleConditionalAccessDeviceUserState{
		"devices/takeover/deviceUsers/2": fleet.GoogleConditionalAccessDeviceUserManaged,
	}, g.states(takeover))
	g.sync()
	require.Empty(t, g.states(kept))
	require.True(t, g.registered(takeover))

	// DELETE drops the registration, and the cron purges the device rows and the row 30
	// days later, with no Google or fleetdm.com call.
	s.DoJSON("DELETE", "/api/latest/fleet/conditional_access/google", nil, http.StatusOK, &deleteGoogleConditionalAccessResponse{})
	require.Equal(t, fleet.GoogleConditionalAccessDeviceStatus{}, g.iosStatus(takeover))
	// The device is still marked in Google, so host details keep showing its ID.
	require.Equal(t, "takeover", g.googleDeviceID(takeover))
	g.register("secret-"+googleTestCustomer, fleet.GoogleConditionalAccessRegistration{Token: "t"}, http.StatusUnauthorized)
	g.client.reset()
	g.sync()
	require.True(t, g.hasDevice(takeover))
	_, err := s.ds.GetGoogleConditionalAccessIntegration(t.Context())
	require.NoError(t, err)

	g.syncAfter(31 * 24 * time.Hour)
	checks, registers, deregisters, _ := g.client.calls()
	require.Empty(t, checks)
	require.Empty(t, registers)
	require.Empty(t, deregisters)
	_, err = s.ds.GetGoogleConditionalAccessIntegration(t.Context())
	require.True(t, fleet.IsNotFound(err))
	require.False(t, g.hasDevice(takeover))
	require.Zero(t, g.client.devCalls().googleCalls)
}

func (s *integrationEnterpriseTestSuite) TestConditionalAccessGoogleRemovedDuringRun() {
	t := s.T()
	g := s.newGoogleDeviceTest()
	g.connectIntegration()

	queued, failed := g.newIOSHost("ios", true), g.newIOSHost("ios", true)
	queuedName, failedName := "devices/during-run/deviceUsers/1", "devices/during-run-failed/deviceUsers/1"
	require.Equal(t, fleet.GoogleConditionalAccessRegisterDone, g.registerNames(g.signIn(queued), queuedName))
	g.client.setDev(func(d *googleDeviceMock) {
		d.markErrs = map[string]error{failedName: errors.New("Google returned HTTP 500")}
	})
	require.Equal(t, fleet.GoogleConditionalAccessRegisterDone, g.registerNames(g.signIn(failed), failedName))
	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d/google_device_id", queued.ID), nil, http.StatusNoContent)

	// The integration is removed while the run unmarks: the run stops before it marks
	// anything with the removed integration's key.
	g.client.reset()
	g.client.setDev(func(d *googleDeviceMock) {
		d.onUnmark = func(string) {
			require.NoError(t, s.ds.SaveGoogleConditionalAccessIntegration(context.WithoutCancel(t.Context()),
				&fleet.ConditionalAccessGoogleIntegration{State: fleet.ConditionalAccessGoogleStateDeleted}))
		}
	})
	g.syncAfter(2 * time.Minute)
	_, _, _, unmanaged := g.client.calls()
	require.Equal(t, []string{queuedName}, unmanaged)
	require.Empty(t, g.client.devCalls().managed)
	require.Equal(t, map[string]fleet.GoogleConditionalAccessDeviceUserState{failedName: fleet.GoogleConditionalAccessDeviceUserPending}, g.states(failed))
}

// TestConditionalAccessGoogleMockServer runs the real fleetdm.com relay client and Cloud
// Identity client against the mock server.
func (s *integrationEnterpriseTestSuite) TestConditionalAccessGoogleMockServer() {
	t := s.T()
	g := s.newGoogleDeviceTest()

	var handler http.Handler
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { handler.ServeHTTP(w, r) }))
	t.Cleanup(srv.Close)
	mock := mockserver.New(mockserver.Config{
		Relay: true, Google: true, PublicURL: srv.URL, FleetURL: s.server.URL,
		CustomerIDs: []string{googleTestCustomer}, FakeEmail: "ann@example.com",
	})
	handler = mock
	dev_mode.SetOverride(conditional_access_google.EndpointOverrideEnv, srv.URL+"/", t)
	g.client.passThrough(t, &GoogleConditionalAccessClient{
		Relay:         conditional_access_google.NewRelay(srv.URL, conditional_access_google.AllowHTTP()),
		CloudIdentity: conditional_access_google.NewCloudIdentityFactory(slog.New(slog.DiscardHandler)),
	})
	httpClient := fleethttp.NewClient(fleethttp.WithFollowRedir(false))
	get := func(rawURL string) (*http.Response, string) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, rawURL, nil)
		require.NoError(t, err)
		res, err := httpClient.Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		return res, string(b)
	}

	// Without the read-only scope in the delegation, connecting fails before fleetdm.com
	// is called.
	key := newGoogleCATestKey(t, "sa@example.iam.gserviceaccount.com")
	mock.SetReadOnlyScope(false)
	res := s.Do("POST", "/api/latest/fleet/conditional_access/google", connectGoogleConditionalAccessRequest{
		CustomerID: googleTestCustomer, AdminEmail: "admin@example.com", ServiceAccountKey: json.RawMessage(key),
	}, http.StatusUnprocessableEntity)
	require.Contains(t, extractServerErrorText(res.Body), conditional_access_google.DevicesReadOnlyScope)
	require.Empty(t, mock.State().Pending)
	mock.SetReadOnlyScope(true)

	// Connect: the delegation checks go to the mock's Google, and the relay checks the proof
	// with it before it registers the server.
	g.connect(googleTestCustomer, "admin@example.com", key, http.StatusOK)
	require.Equal(t, fleet.ConditionalAccessGoogleStateConnected, g.status().State)
	st := mock.State()
	require.Len(t, st.Registrations, 1)
	require.Empty(t, st.Pending)
	require.Regexp(t, `^[0-9]+$`, st.Registrations[0].ClientID)
	row, err := s.ds.GetGoogleConditionalAccessIntegration(t.Context())
	require.NoError(t, err)
	require.Equal(t, st.Registrations[0].Secret, row.ProxyServerSecret)
	require.True(t, row.Registered())

	// Status, the fake sign-in, the callback and the register call.
	host := g.newIOSHost("ipados", true)
	ios := g.iosStatus(host)
	require.True(t, strings.HasPrefix(ios.SignInURL, srv.URL+"/"), ios.SignInURL)
	res, body := get(ios.SignInURL)
	require.Equal(t, http.StatusOK, res.StatusCode, body)
	m := regexp.MustCompile(`id="continue" href="([^"]+)"`).FindStringSubmatch(body)
	require.Len(t, m, 2, body)
	res, body = get(html.UnescapeString(m[1]))
	require.Equal(t, http.StatusFound, res.StatusCode, body)
	require.Equal(t, "/google-conditional-access/done", res.Header.Get("Location"))
	require.True(t, g.registered(host))

	// Every name is MANAGED in the mock with the host UUID.
	names := g.states(host)
	require.NotEmpty(t, names)
	var devices []mockserver.Device
	for _, d := range mock.State().Devices {
		for _, u := range d.Users {
			if _, ok := names[u.Name]; ok {
				cs := u.ClientStates[strings.TrimPrefix(googleTestCustomer, "C")+conditional_access_google.ClientStateSuffix]
				require.NotNil(t, cs, u.Name)
				require.Equal(t, "MANAGED", cs.Managed)
				require.Equal(t, host.UUID, cs.CustomID)
				devices = append(devices, d)
			}
		}
	}
	require.Len(t, devices, len(names))
	require.NotEmpty(t, devices)
	require.Equal(t, strings.TrimPrefix(devices[0].Name, "devices/"), g.googleDeviceID(host))

	// An unmark that gets the 404 of a record deleted in Google drops the name.
	for _, d := range devices {
		require.True(t, mock.SetDeviceState(d.Name, mockserver.DeviceDeleted))
	}
	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d/google_device_id", host.ID), nil, http.StatusNoContent)
	g.syncAfter(2 * time.Minute)
	require.Empty(t, g.states(host))
	require.Empty(t, g.googleDeviceID(host))

	// An Android host is registered by the cron once Google has a record with its
	// Android Management API device ID.
	android := g.newAndroidHost(true)
	g.sync()
	require.Empty(t, g.states(android))
	seeded := mock.Seed(mockserver.SeedDevice{
		CustomerID: googleTestCustomer, DeviceID: g.androidDeviceID(android), DeviceType: "android", Emails: []string{"ann@example.com"},
	})
	g.sync()
	require.Equal(t, map[string]fleet.GoogleConditionalAccessDeviceUserState{
		seeded.Users[0].Name: fleet.GoogleConditionalAccessDeviceUserManaged,
	}, g.states(android))
	require.Equal(t, strings.TrimPrefix(seeded.Name, "devices/"), g.googleDeviceID(android))

	// Removing the integration deregisters from the mock.
	s.DoJSON("DELETE", "/api/latest/fleet/conditional_access/google", nil, http.StatusOK, &deleteGoogleConditionalAccessResponse{})
	require.Empty(t, mock.State().Registrations)
}
