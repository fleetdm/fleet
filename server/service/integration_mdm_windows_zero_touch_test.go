package service

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/mdm/mdmtest"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/microsoft/syncml"
	"github.com/fleetdm/fleet/v4/server/service/contract"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

// TestWindowsZeroTouchHold covers a host that fleetd enrolled during Windows setup and asked Fleet to hold until its end user signs in
// with the IdP at the Windows sign-in screen.
func (s *integrationMDMTestSuite) TestWindowsZeroTouchHold() {
	t := s.T()
	ctx := t.Context()
	const deviceLocURI = "./Device/Vendor/MSFT/Policy/Config/Experience/AllowCortana"

	// The provisioning folder carries the enroll secret of a fleet that requires end user authentication.
	newFleet := func(name string, endUserAuth bool) (*fleet.Team, string) {
		tm, err := s.ds.NewTeam(ctx, &fleet.Team{
			Name:   name,
			Config: fleet.TeamConfig{MDM: fleet.TeamMDM{MacOSSetup: fleet.MacOSSetup{EnableEndUserAuthentication: endUserAuth}}},
		})
		require.NoError(t, err)
		secret := name + "-secret"
		require.NoError(t, s.ds.ApplyEnrollSecrets(ctx, &tm.ID, []*fleet.EnrollSecret{{Secret: secret}}))
		return tm, secret
	}
	euaFleet, euaSecret := newFleet(t.Name()+"-eua", true)
	otherFleet, otherSecret := newFleet(t.Name()+"-other", false)
	s.Do("POST", "/api/v1/fleet/mdm/profiles/batch", batchSetMDMProfilesRequest{Profiles: []fleet.MDMProfileBatchPayload{
		{Name: "device-scoped", Contents: syncml.ForTestWithData([]syncml.TestCommand{
			{Verb: fleet.CmdReplace, LocURI: deviceLocURI, Data: "0"},
		})},
	}}, http.StatusNoContent, "fleet_id", fmt.Sprint(euaFleet.ID))

	var caps fleet.CapabilityMap
	caps.PopulateFromString(string(fleet.CapabilityEndUserAuth))
	newDevice := func(name, secret string, zeroTouch bool) fleet.EnrollOrbitRequest {
		return fleet.EnrollOrbitRequest{
			EnrollSecret:     secret,
			HardwareUUID:     uuid.NewString(),
			HardwareSerial:   uuid.NewString(),
			Hostname:         name,
			ComputerName:     name,
			Platform:         "windows",
			WindowsZeroTouch: zeroTouch,
		}
	}
	// orbitEnroll returns the orbit node key, or the response body when the enrollment is refused.
	orbitEnroll := func(req fleet.EnrollOrbitRequest, wantStatus int) string {
		res := s.DoRawWithHeaders("POST", "/api/fleet/orbit/enroll", jsonMustMarshal(t, req), wantStatus,
			map[string]string{fleet.CapabilitiesHeader: caps.String()})
		body, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		require.NoError(t, res.Body.Close())
		if wantStatus != http.StatusOK {
			return string(body)
		}
		var resp fleet.EnrollOrbitResponse
		require.NoError(t, json.Unmarshal(body, &resp))
		require.NotEmpty(t, resp.OrbitNodeKey)
		return resp.OrbitNodeKey
	}
	enrollHeld := func(req fleet.EnrollOrbitRequest) (*fleet.Host, string) {
		nodeKey := orbitEnroll(req, http.StatusOK)
		host, err := s.ds.LoadHostByOrbitNodeKey(ctx, nodeKey)
		require.NoError(t, err)
		return host, nodeKey
	}
	orbitConfig := func(nodeKey string) fleet.OrbitGetConfigResponse {
		var resp fleet.OrbitGetConfigResponse
		s.DoJSON("POST", "/api/fleet/orbit/config", json.RawMessage(fmt.Sprintf(`{"orbit_node_key": %q}`, nodeKey)), http.StatusOK, &resp)
		return resp
	}
	signInToken := func(nodeKey string) string {
		cfg := orbitConfig(nodeKey).WindowsZeroTouch
		require.NotNil(t, cfg)
		require.Equal(t, fleet.WindowsZeroTouchAwaitingSignIn, cfg.Status)
		signIn, err := url.Parse(cfg.SignInURL)
		require.NoError(t, err)
		require.Equal(t, "/mdm/sso", signIn.Path)
		require.Equal(t, fleet.SSOInitiatorOrbitSetupExperience, signIn.Query().Get("initiator"))
		require.NotEmpty(t, cfg.AllowedOrigins)
		require.Equal(t, signIn.Scheme+"://"+signIn.Host, cfg.AllowedOrigins[0])
		token := signIn.Query().Get("sign_in_token")
		require.NotEmpty(t, token)
		return token
	}
	hostStatus := func(hostID uint) fleet.WindowsZeroTouchStatus {
		var resp getHostResponse
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", hostID), nil, http.StatusOK, &resp)
		if resp.Host.MDM.ZeroTouchStatus == nil {
			return ""
		}
		return *resp.Host.MDM.ZeroTouchStatus
	}
	// deviceZeroTouchStatus is what the setup page on the sign-in screen reads.
	deviceZeroTouchStatus := func(deviceToken string) fleet.WindowsZeroTouchStatus {
		var resp getDeviceSetupExperienceStatusResponse
		s.DoJSON("POST", "/api/latest/fleet/device/"+deviceToken+"/setup_experience/status",
			getDeviceSetupExperienceStatusRequest{}, http.StatusOK, &resp)
		require.NoError(t, resp.Err)
		return resp.Results.ZeroTouchStatus
	}
	initiateSignIn := func(hostUUID, token string, wantStatus int) *http.Response {
		return s.DoRawNoAuth("POST", "/api/v1/fleet/mdm/sso", jsonMustMarshal(t, initiateMDMSSORequest{
			Initiator: fleet.SSOInitiatorOrbitSetupExperience, HostUUID: hostUUID, SignInToken: token,
		}), wantStatus)
	}
	runScript := func(hostID uint) string {
		var resp fleet.RunScriptResponse
		s.DoJSON("POST", "/api/latest/fleet/scripts/run",
			fleet.HostScriptRequestPayload{HostID: hostID, ScriptContents: "Write-Output zero-touch"}, http.StatusAccepted, &resp)
		return resp.ExecutionID
	}
	setupProfiles := func(nodeKey string) []*fleet.SetupExperienceConfigurationProfileResult {
		var resp fleet.GetOrbitSetupExperienceStatusResponse
		s.DoJSON("POST", "/api/fleet/orbit/setup_experience/status",
			fleet.GetOrbitSetupExperienceStatusRequest{OrbitNodeKey: nodeKey}, http.StatusOK, &resp)
		require.NotNil(t, resp.Results)
		return resp.Results.ConfigurationProfiles
	}
	// mdmEnrolledAutomatically returns whether the host's mdm_enrolled activity says the enrollment is automatic.
	mdmEnrolledAutomatically := func(hostID uint) bool {
		var listActivities listActivitiesResponse
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/activities", hostID), nil, http.StatusOK, &listActivities,
			"per_page", "1000")
		for _, act := range listActivities.Activities {
			if act.Type == (fleet.ActivityTypeMDMEnrolled{}).ActivityName() {
				var details fleet.ActivityTypeMDMEnrolled
				require.NoError(t, json.Unmarshal(*act.Details, &details))
				return details.InstalledFromDEP
			}
		}
		require.FailNow(t, "no mdm_enrolled activity", "host %d", hostID)
		return false
	}
	// reportedOsquery records the host's first osquery enrollment, which only happens after Windows setup.
	reportedOsquery := func(hostID uint) {
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE hosts SET last_enrolled_at = ? WHERE id = ?`, time.Now(), hostID)
			return err
		})
	}
	// The API refuses to turn MDM off while a fleet requires end user authentication, so this sets the app config directly.
	// An expired license leaves a fleet in the same state.
	setMDM := func(apple, windows bool) {
		appConfig, err := s.ds.AppConfig(ctx)
		require.NoError(t, err)
		appConfig.MDM.EnabledAndConfigured = apple
		appConfig.MDM.WindowsEnabledAndConfigured = windows
		require.NoError(t, s.ds.SaveAppConfig(ctx, appConfig))
	}
	// syncProfiles runs the profile reconciler and one management session, and returns what Fleet sent.
	syncProfiles := func(d *mdmtest.TestWindowsMDMClient) map[string]fleet.ProtoCmdOperation {
		s.awaitTriggerProfileSchedule(t)
		cmds, err := d.StartManagementSession()
		require.NoError(t, err)
		ackWindowsCmds(t, d, cmds)
		return cmds
	}

	t.Run("a host that doesn't ask for zero-touch or has no hardware UUID of its own is unchanged", func(t *testing.T) {
		req := newDevice("not-zero-touch", euaSecret, false)
		require.Contains(t, orbitEnroll(req, http.StatusUnauthorized), "END_USER_AUTH_REQUIRED")

		blankUUID := newDevice("blank-uuid", otherSecret, true)
		blankUUID.HardwareUUID = " "
		sharedUUID := newDevice("shared-uuid", otherSecret, true)
		sharedUUID.HardwareUUID = req.HardwareUUID
		sharedUUID.OsqueryIdentifier = uuid.NewString()
		req.EnrollSecret = otherSecret
		for _, req := range []fleet.EnrollOrbitRequest{req, blankUUID, sharedUUID} {
			nodeKey := orbitEnroll(req, http.StatusOK)
			require.Nil(t, orbitConfig(nodeKey).WindowsZeroTouch, req.Hostname)
			host, err := s.ds.LoadHostByOrbitNodeKey(ctx, nodeKey)
			require.NoError(t, err)
			require.Empty(t, hostStatus(host.ID), req.Hostname)
			deviceToken := uuid.NewString()
			createDeviceTokenForHost(t, s.ds, host.ID, deviceToken)
			require.Empty(t, deviceZeroTouchStatus(deviceToken), req.Hostname)
		}
	})

	t.Run("a held host gets nothing until its end user signs in", func(t *testing.T) {
		req := newDevice("held", euaSecret, true)
		// An earlier enrollment without zero-touch was refused, which prompted for end user authentication.
		s.SeedEndUserAuthPrompt(req.HardwareUUID)
		host, nodeKey := enrollHeld(req)
		require.Equal(t, euaFleet.ID, *host.TeamID, "a fleet that requires end user authentication doesn't refuse the host")
		require.Equal(t, fleet.WindowsZeroTouchAwaitingSignIn, hostStatus(host.ID))
		token := signInToken(nodeKey)

		// Once fleetd enrolled, the shared secret can't enroll as the host again, so nobody else gets its sign-in token.
		for _, zeroTouch := range []bool{true, false} {
			req.WindowsZeroTouch = zeroTouch
			orbitEnroll(req, http.StatusUnauthorized)
		}
		req.WindowsZeroTouch = true
		require.Equal(t, token, signInToken(nodeKey))

		d := mdmtest.NewTestMDMClientWindowsProgramatic(s.server.URL, nodeKey)
		require.NoError(t, d.Enroll())
		require.True(t, mdmEnrolledAutomatically(host.ID), "zero-touch sets the device up without its end user, like Autopilot")
		hostMDM, err := s.ds.GetHostMDM(ctx, host.ID)
		require.NoError(t, err)
		require.Equal(t, fleet.MDMEnrollmentStatusAutomatic, hostMDM.EnrollmentStatus())
		enrollment, err := s.ds.MDMWindowsGetEnrolledDeviceWithHostUUID(ctx, host.UUID)
		require.NoError(t, err)
		require.Nil(t, enrollment.AwaitingConfigurationAt, "fleetd runs setup, not Windows' setup screen")
		linkWindowsHostToMDMEnrollment(t, s.ds, s.server.URL, host, d)
		require.Nil(t, findWindowsCmdForURI(syncProfiles(d), fleet.CmdReplace, deviceLocURI))

		// fleetd moves the enrollment to SYSTEM when the enrollment attempt ends. A device that lost power during the attempt never
		// finished the enrollment, which only the host's MDM status shows.
		refetchRequestedAfterConfig := func() bool {
			require.NoError(t, s.ds.UpdateHostRefetchCriticalQueriesUntil(ctx, host.ID, nil))
			orbitConfig(nodeKey)
			h, err := s.ds.Host(ctx, host.ID)
			require.NoError(t, err)
			return h.RefetchCriticalQueriesUntil != nil && h.RefetchCriticalQueriesUntil.After(time.Now())
		}
		recordedLongAgo := func(accountSID string) {
			mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(ctx, `UPDATE mdm_windows_enrollments SET created_at = ?, account_sid = ? WHERE id = ?`,
					time.Now().Add(-windowsZeroTouchEnrollmentMoveTimeLimit-time.Minute), accountSID, enrollment.ID)
				return err
			})
		}
		// Redis outlives the test database, and with it the mark of an earlier run's enrollment with this ID.
		refetchKey := fleet.WindowsZeroTouchUnmovedEnrollmentRefetchPrefix + fmt.Sprint(enrollment.ID)
		require.NoError(t, s.keyValueStore.Delete(ctx, refetchKey))
		require.False(t, refetchRequestedAfterConfig(), "the enrollment attempt takes about 2 minutes")
		recordedLongAgo(fleet.WindowsSystemAccountSID)
		require.False(t, refetchRequestedAfterConfig(), "fleetd moved the enrollment")
		recordedLongAgo("")
		require.True(t, refetchRequestedAfterConfig())
		require.False(t, refetchRequestedAfterConfig(), "once per enrollment and interval")

		scriptExecID := runScript(host.ID)
		require.Empty(t, orbitConfig(nodeKey).Notifications.PendingScriptExecutionIDs)
		var initResp fleet.OrbitSetupExperienceInitResponse
		s.DoJSON("POST", "/api/fleet/orbit/setup_experience/init", fleet.OrbitSetupExperienceInitRequest{OrbitNodeKey: nodeKey},
			http.StatusOK, &initResp)
		require.False(t, initResp.Result.Enabled)
		require.Empty(t, setupProfiles(nodeKey))

		s.DoJSON("POST", "/api/latest/fleet/hosts/transfer", addHostsToTeamRequest{TeamID: &otherFleet.ID, HostIDs: []uint{host.ID}},
			http.StatusOK, &addHostsToTeamResponse{})
		require.Equal(t, token, signInToken(nodeKey), "moving to another fleet keeps the hold")
		require.Empty(t, orbitConfig(nodeKey).Notifications.PendingScriptExecutionIDs)
		s.DoJSON("POST", "/api/latest/fleet/hosts/transfer", addHostsToTeamRequest{TeamID: &euaFleet.ID, HostIDs: []uint{host.ID}},
			http.StatusOK, &addHostsToTeamResponse{})
		require.Nil(t, findWindowsCmdForURI(syncProfiles(d), fleet.CmdReplace, deviceLocURI))

		// The sign-in can only start with the host's own token.
		initiateSignIn(host.UUID, "", http.StatusUnauthorized)
		initiateSignIn(host.UUID, token+"x", http.StatusUnauthorized)
		initiateSignIn(uuid.NewString(), token, http.StatusUnauthorized)
		require.Equal(t, fleet.WindowsZeroTouchIdPNotConfigured, orbitConfig(nodeKey).WindowsZeroTouch.SignInError,
			"the sign-in screen knows there's no IdP before the end user tries")
		res := initiateSignIn(host.UUID, token, http.StatusConflict)
		require.Contains(t, extractServerErrorText(res.Body), fleet.WindowsZeroTouchNoIdPMessage)
		acct, err := s.ds.GetMDMIdPAccountByHostUUID(ctx, host.UUID)
		require.NoError(t, err)
		require.Nil(t, acct)
		require.Equal(t, fleet.WindowsZeroTouchAwaitingSignIn, hostStatus(host.ID))

		// The IdP sign-in itself is covered by the next subtest, which needs the test IdP.
		require.NoError(t, s.ds.InsertMDMIdPAccount(ctx, &fleet.MDMIdPAccount{
			Username: "zero.touch", Fullname: "Zero Touch", Email: "zero.touch@example.com",
		}))
		acct, err = s.ds.GetMDMIdPAccountByEmail(ctx, "zero.touch@example.com")
		require.NoError(t, err)
		signedIn, _, err := s.ds.SignInWindowsZeroTouchHost(ctx, host.ID, token, acct.UUID)
		require.NoError(t, err)
		require.True(t, signedIn)

		cfg := orbitConfig(nodeKey)
		require.NotNil(t, cfg.WindowsZeroTouch)
		require.Equal(t, fleet.WindowsZeroTouchSettingUp, cfg.WindowsZeroTouch.Status)
		require.Empty(t, cfg.WindowsZeroTouch.SignInURL)
		require.Equal(t, &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: "zero.touch", FullName: "Zero Touch"}, cfg.WindowsZeroTouch.EndUser)
		require.Equal(t, []string{scriptExecID}, cfg.Notifications.PendingScriptExecutionIDs)
		initiateSignIn(host.UUID, token, http.StatusUnauthorized)
		// The zero-touch enrollment cleared the earlier prompt, so a sign-in without the token can't replace the end user.
		initiateSignIn(host.UUID, "", http.StatusUnauthorized)

		// Setup waits for the device profile, which the setup status queues.
		profiles := setupProfiles(nodeKey)
		require.Len(t, profiles, 1)
		require.Equal(t, "device-scoped", profiles[0].Name)
		require.Equal(t, fleet.MDMDeliveryPending, profiles[0].Status)
		require.NotNil(t, findWindowsCmdForURI(syncProfiles(d), fleet.CmdReplace, deviceLocURI))
		profiles = setupProfiles(nodeKey)
		require.Len(t, profiles, 1)
		require.Contains(t, []fleet.MDMDeliveryStatus{fleet.MDMDeliveryVerifying, fleet.MDMDeliveryVerified}, profiles[0].Status)
		deviceToken := uuid.NewString()
		createDeviceTokenForHost(t, s.ds, host.ID, deviceToken)
		require.Equal(t, fleet.WindowsZeroTouchSettingUp, deviceZeroTouchStatus(deviceToken))

		reportResult := func(status fleet.WindowsZeroTouchStatus, wantStatus int) {
			s.Do("POST", "/api/fleet/orbit/windows_zero_touch/result",
				fleet.OrbitPostWindowsZeroTouchResultRequest{OrbitNodeKey: nodeKey, Status: status}, wantStatus)
		}
		for _, status := range []fleet.WindowsZeroTouchStatus{"", fleet.WindowsZeroTouchCanceled} {
			reportResult(status, http.StatusBadRequest)
		}
		require.Equal(t, fleet.WindowsZeroTouchSettingUp, hostStatus(host.ID))
		reportResult(fleet.WindowsZeroTouchCompleted, http.StatusNoContent)
		require.Equal(t, fleet.WindowsZeroTouchCompleted, hostStatus(host.ID))
		// Setup that ended doesn't fail afterward.
		reportResult(fleet.WindowsZeroTouchFailed, http.StatusNoContent)
		require.Equal(t, fleet.WindowsZeroTouchCompleted, hostStatus(host.ID))
		require.Equal(t, fleet.WindowsZeroTouchCompleted, deviceZeroTouchStatus(deviceToken))
		require.Equal(t, fleet.WindowsZeroTouchCompleted, orbitConfig(nodeKey).WindowsZeroTouch.Status)
		require.Empty(t, setupProfiles(nodeKey))
		require.NoError(t, s.keyValueStore.Delete(ctx, refetchKey))
		require.False(t, refetchRequestedAfterConfig(), "setup is done")

		// Once osquery reported, the host is past Windows setup, so a fleetd reinstall doesn't hold it again.
		reportedOsquery(host.ID)
		nodeKey = orbitEnroll(req, http.StatusOK)
		require.Equal(t, fleet.WindowsZeroTouchCompleted, orbitConfig(nodeKey).WindowsZeroTouch.Status)

		// The setup page shows a failure fleetd reports, which can come with no failed step.
		failing, failingKey := enrollHeld(newDevice("held-failed", euaSecret, true))
		signedIn, _, err = s.ds.SignInWindowsZeroTouchHost(ctx, failing.ID, signInToken(failingKey), acct.UUID)
		require.NoError(t, err)
		require.True(t, signedIn)
		s.Do("POST", "/api/fleet/orbit/windows_zero_touch/result", fleet.OrbitPostWindowsZeroTouchResultRequest{
			OrbitNodeKey: failingKey, Status: fleet.WindowsZeroTouchFailed,
		}, http.StatusNoContent)
		failingToken := uuid.NewString()
		createDeviceTokenForHost(t, s.ds, failing.ID, failingToken)
		require.Equal(t, fleet.WindowsZeroTouchFailed, deviceZeroTouchStatus(failingToken))
	})

	t.Run("the fleetd install that enrolled can enroll again", func(t *testing.T) {
		req := newDevice("retry", euaSecret, true)
		req.WindowsZeroTouchInstallKey = "install-1"
		host, nodeKey := enrollHeld(req)
		token := signInToken(nodeKey)

		again, againKey := enrollHeld(req)
		require.Equal(t, host.ID, again.ID)
		require.Equal(t, token, signInToken(againKey), "it keeps the hold")
		req.WindowsZeroTouchInstallKey = "install-2"
		orbitEnroll(req, http.StatusUnauthorized)
	})

	t.Run("a host deleted during setup is held again", func(t *testing.T) {
		req := newDevice("deleted", euaSecret, true)
		host, _ := enrollHeld(req)
		// osqueryEnroll returns the error in Fleet's answer.
		osqueryEnroll := func(wantStatus int) string {
			details := map[string]map[string]string{"system_info": {"uuid": req.HardwareUUID, "hardware_serial": req.HardwareSerial}}
			var resp struct{ Error string }
			s.DoJSONWithoutAuth("POST", "/api/osquery/enroll", contract.EnrollOsqueryAgentRequest{
				EnrollSecret: euaSecret, HostIdentifier: req.HardwareUUID, HostDetails: details,
			}, wantStatus, &resp)
			return resp.Error
		}
		osqueryEnroll(http.StatusOK)

		s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d", host.ID), nil, http.StatusOK)
		// osquery asks seconds after the delete, long before fleetd does, and Fleet doesn't hold a host that osquery created.
		require.Contains(t, osqueryEnroll(http.StatusUnauthorized), "fleetd enrolls this host first")
		heldAgain, _ := enrollHeld(req)
		require.Equal(t, fleet.WindowsZeroTouchAwaitingSignIn, hostStatus(heldAgain.ID))
		osqueryEnroll(http.StatusOK)
	})

	t.Run("a managed host isn't held", func(t *testing.T) {
		// Anyone with an enroll secret and a host's UUID could otherwise hold the host and sign in as its end user.
		req := newDevice("managed", otherSecret, false)
		nodeKey := orbitEnroll(req, http.StatusOK)
		host, err := s.ds.LoadHostByOrbitNodeKey(ctx, nodeKey)
		require.NoError(t, err)
		reportedOsquery(host.ID)

		for _, secret := range []string{otherSecret, euaSecret} {
			req.EnrollSecret = secret
			req.WindowsZeroTouch = true
			nodeKey = orbitEnroll(req, http.StatusOK)
			require.Nil(t, orbitConfig(nodeKey).WindowsZeroTouch, secret)
			require.Empty(t, hostStatus(host.ID), secret)
		}
	})

	t.Run("a held host can be locked", func(t *testing.T) {
		host, nodeKey := enrollHeld(newDevice("lock", euaSecret, true))
		scriptExecID := runScript(host.ID)
		s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/lock", host.ID), nil, http.StatusOK, &fleet.LockHostResponse{})

		pending := orbitConfig(nodeKey).Notifications.PendingScriptExecutionIDs
		require.Len(t, pending, 1)
		require.NotEqual(t, scriptExecID, pending[0], "only the lock script runs")
		require.Equal(t, fleet.WindowsZeroTouchAwaitingSignIn, hostStatus(host.ID))
	})

	t.Run("without Windows MDM nobody can sign in", func(t *testing.T) {
		t.Cleanup(func() { setMDM(true, true) })
		// The hold doesn't depend on whether the fleet requires end user authentication.
		for _, secret := range []string{euaSecret, otherSecret} {
			host, nodeKey := enrollHeld(newDevice("mdm-off-"+secret, secret, true))
			scriptExecID := runScript(host.ID)
			signInURL := orbitConfig(nodeKey).WindowsZeroTouch.SignInURL

			setMDM(true, false)
			// fleetd takes the sign-in screen down, and the host still gets nothing.
			cfg := orbitConfig(nodeKey)
			require.NotNil(t, cfg.WindowsZeroTouch, secret)
			require.Equal(t, fleet.WindowsZeroTouchCanceled, cfg.WindowsZeroTouch.Status, secret)
			require.Empty(t, cfg.WindowsZeroTouch.SignInURL, secret)
			require.Empty(t, cfg.Notifications.PendingScriptExecutionIDs, secret)
			require.Equal(t, fleet.WindowsZeroTouchAwaitingSignIn, hostStatus(host.ID), secret)

			// fleetd already retired its setup account, so the sign-in must come back with Windows MDM.
			setMDM(true, true)
			cfg = orbitConfig(nodeKey)
			require.Equal(t, fleet.WindowsZeroTouchAwaitingSignIn, cfg.WindowsZeroTouch.Status, secret)
			require.Equal(t, signInURL, cfg.WindowsZeroTouch.SignInURL, secret)
			require.Empty(t, cfg.Notifications.PendingScriptExecutionIDs, secret)
			require.NotEmpty(t, scriptExecID)
		}
	})

	t.Run("the IdP sign-in ends the hold", func(t *testing.T) {
		if _, ok := os.LookupEnv("SAML_IDP_TEST"); !ok {
			t.Skip("SSO tests are disabled")
		}
		s.setUpMDMSSO(t, false)
		// Runs before the IdP is cleared, which Fleet refuses while a fleet requires end user authentication.
		t.Cleanup(func() {
			tm, err := s.ds.TeamWithExtras(ctx, euaFleet.ID)
			require.NoError(t, err)
			tm.Config.MDM.MacOSSetup.EnableEndUserAuthentication = false
			_, err = s.ds.SaveTeam(ctx, tm)
			require.NoError(t, err)
		})

		t.Cleanup(func() { setMDM(true, true) })

		// A server can have only Windows MDM on.
		for _, appleMDM := range []bool{true, false} {
			setMDM(appleMDM, true)
			host, nodeKey := enrollHeld(newDevice(fmt.Sprintf("sso-apple-mdm-%t", appleMDM), euaSecret, true))
			token := signInToken(nodeKey)
			require.Empty(t, orbitConfig(nodeKey).WindowsZeroTouch.SignInError)
			res := s.loginSSOUserWithBody("sso_user", "user123#", "/api/v1/fleet/mdm/sso", http.StatusSeeOther,
				jsonMustMarshal(t, initiateMDMSSORequest{Initiator: fleet.SSOInitiatorOrbitSetupExperience, HostUUID: host.UUID, SignInToken: token}))
			loc, err := url.Parse(res.Header.Get("Location"))
			require.NoError(t, err)
			require.False(t, loc.Query().Has("error"), "the sign-in should succeed with Apple MDM %t", appleMDM)

			acct, err := s.ds.GetMDMIdPAccountByHostUUID(ctx, host.UUID)
			require.NoError(t, err)
			require.NotNil(t, acct)
			require.Equal(t, "sso_user@example.com", acct.Email)
			s.lastActivityOfTypeMatches(fleet.ActivityTypeBoundHostToIdPAccount{}.ActivityName(),
				fmt.Sprintf(`{"host_uuid": %q, "idp_email": "sso_user@example.com"}`, host.UUID), 0)
			cfg := orbitConfig(nodeKey).WindowsZeroTouch
			require.NotNil(t, cfg)
			require.Equal(t, fleet.WindowsZeroTouchSettingUp, cfg.Status, "Apple MDM %t", appleMDM)
			require.NotNil(t, cfg.EndUser)
			require.Equal(t, "sso_user", cfg.EndUser.IdPUsername)

			initiateSignIn(host.UUID, token, http.StatusUnauthorized)
		}
	})
}
