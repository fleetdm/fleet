package service

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"testing"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func (s *integrationMDMTestSuite) TestWindowsZeroTouch() {
	t := s.T()
	if _, ok := os.LookupEnv("SAML_IDP_TEST"); !ok {
		t.Skip("SSO tests are disabled")
	}
	s.setSkipWorkerJobs(t)
	ctx := t.Context()

	// A fleet whose hosts must authenticate with the IdP. Zero-touch can't be turned on before an IdP is configured.
	secret := "zero-touch-" + uuid.NewString()
	team, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name(), Secrets: []*fleet.EnrollSecret{{Secret: secret}}})
	require.NoError(t, err)
	enableZeroTouch := func(wantStatus int) {
		s.Do("PATCH", "/api/latest/fleet/setup_experience",
			json.RawMessage(fmt.Sprintf(`{"fleet_id": %d, "windows_zero_touch_enabled": true}`, team.ID)), wantStatus)
	}
	res := s.Do("PATCH", "/api/latest/fleet/setup_experience",
		json.RawMessage(fmt.Sprintf(`{"fleet_id": %d, "windows_zero_touch_enabled": true}`, team.ID)), http.StatusUnprocessableEntity)
	require.Contains(t, extractServerErrorText(res.Body), "no IdP is configured")
	// A GitOps dry run doesn't know whether the same run configures the IdP, so it doesn't require one.
	teamSpecs := map[string]any{"specs": []any{map[string]any{
		"name": team.Name,
		"mdm":  map[string]any{"setup_experience": map[string]any{"windows_zero_touch_enabled": true}},
	}}}
	s.Do("POST", "/api/latest/fleet/spec/fleets", teamSpecs, http.StatusOK, "dry_run", "true")
	res = s.Do("POST", "/api/latest/fleet/spec/fleets", teamSpecs, http.StatusUnprocessableEntity)
	require.Contains(t, extractServerErrorText(res.Body), "no IdP is configured")

	s.setUpMDMSSO(t, false)
	s.Do("PATCH", "/api/latest/fleet/setup_experience",
		json.RawMessage(fmt.Sprintf(`{"fleet_id": %d, "enable_end_user_authentication": true}`, team.ID)), http.StatusNoContent)
	enableZeroTouch(http.StatusNoContent)
	s.lastActivityOfTypeMatches(fleet.ActivityTypeEnabledWindowsZeroTouch{}.ActivityName(),
		fmt.Sprintf(`{"fleet_id": %d, "fleet_name": %q}`, team.ID, team.Name), 0)
	var teamResp getTeamResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/fleets/%d", team.ID), nil, http.StatusOK, &teamResp)
	require.True(t, teamResp.Team.Config.MDM.MacOSSetup.EnableWindowsZeroTouch.Value)

	enroll := func(t *testing.T, hostUUID string, zeroTouch bool, wantStatus int) string {
		body, err := json.Marshal(fleet.EnrollOrbitRequest{
			EnrollSecret:     secret,
			HardwareUUID:     hostUUID,
			HardwareSerial:   uuid.NewString(),
			Hostname:         "zt-" + hostUUID[:8],
			Platform:         "windows",
			WindowsZeroTouch: zeroTouch,
		})
		require.NoError(t, err)
		// fleetd that can authenticate the end user says so, which is what makes end user authentication block it.
		res := s.DoRawWithHeaders("POST", "/api/fleet/orbit/enroll", body, wantStatus,
			map[string]string{fleet.CapabilitiesHeader: string(fleet.CapabilityEndUserAuth)})
		var resp enrollOrbitResponse
		require.NoError(t, json.NewDecoder(res.Body).Decode(&resp))
		return resp.OrbitNodeKey
	}
	orbitConfig := func(t *testing.T, nodeKey string) fleet.OrbitConfig {
		var resp fleet.OrbitGetConfigResponse
		s.DoJSON("POST", "/api/fleet/orbit/config", json.RawMessage(fmt.Sprintf(`{"orbit_node_key": %q}`, nodeKey)), http.StatusOK, &resp)
		return resp.OrbitConfig
	}
	hostID := func(t *testing.T, hostUUID string) uint {
		h, err := s.ds.HostLiteByIdentifier(ctx, hostUUID)
		require.NoError(t, err)
		return h.ID
	}

	t.Run("without zero-touch, end user authentication still blocks enrollment", func(t *testing.T) {
		enroll(t, uuid.NewString(), false, http.StatusUnauthorized)
	})

	t.Run("a held host signs in at the sign-in screen and is released", func(t *testing.T) {
		hostUUID := uuid.NewString()
		nodeKey := enroll(t, hostUUID, true, http.StatusOK)
		require.NotEmpty(t, nodeKey)
		id := hostID(t, hostUUID)

		cfg := orbitConfig(t, nodeKey)
		require.NotNil(t, cfg.WindowsZeroTouch)
		require.Equal(t, fleet.WindowsZeroTouchAwaitingSignIn, cfg.WindowsZeroTouch.Status)
		signIn, err := url.Parse(cfg.WindowsZeroTouch.SignInURL)
		require.NoError(t, err)
		require.Equal(t, "/mdm/sso", signIn.Path)
		require.Equal(t, fleet.SSOInitiatorOrbitSetupExperience, signIn.Query().Get("initiator"))
		require.Equal(t, hostUUID, signIn.Query().Get("host_uuid"))
		signInToken := signIn.Query().Get("sign_in_token")
		require.NotEmpty(t, signInToken)
		require.Contains(t, cfg.WindowsZeroTouch.AllowedOrigins, "https://localhost:8080")
		idpURL, err := url.Parse(testSAMLIDPBaseURL)
		require.NoError(t, err)
		require.Contains(t, cfg.WindowsZeroTouch.AllowedOrigins, idpURL.Scheme+"://"+idpURL.Host)
		require.Nil(t, cfg.WindowsZeroTouch.EndUser)

		// Nothing runs while held, including the setup experience.
		var initResp fleet.OrbitSetupExperienceInitResponse
		s.DoJSON("POST", "/api/fleet/orbit/setup_experience/init",
			fleet.OrbitSetupExperienceInitRequest{OrbitNodeKey: nodeKey}, http.StatusOK, &initResp)
		require.False(t, initResp.Result.Enabled)

		var hostResp getHostResponse
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", id), nil, http.StatusOK, &hostResp)
		require.NotNil(t, hostResp.Host.MDM.WindowsZeroTouch)
		require.Equal(t, fleet.WindowsZeroTouchAwaitingSignIn, hostResp.Host.MDM.WindowsZeroTouch.Status)

		// Knowing the host UUID isn't enough to sign in for the host: the sign-in needs the token only fleetd got.
		for _, token := range []string{"", "not-the-token"} {
			body, err := json.Marshal(initiateMDMSSORequest{
				Initiator: fleet.SSOInitiatorOrbitSetupExperience, HostUUID: hostUUID, SignInToken: token,
			})
			require.NoError(t, err)
			s.DoRawNoAuth("POST", "/api/v1/fleet/mdm/sso", body, http.StatusUnauthorized)
		}

		// The end user signs in on Fleet's page. No END_USER_AUTH_REQUIRED prompt was recorded for this enrolled host:
		// the hold is what allows it.
		body, err := json.Marshal(initiateMDMSSORequest{
			Initiator: fleet.SSOInitiatorOrbitSetupExperience, HostUUID: hostUUID, SignInToken: signInToken,
		})
		require.NoError(t, err)
		res := s.loginSSOUserWithBody("sso_user", "user123#", "/api/v1/fleet/mdm/sso", http.StatusSeeOther, body)
		loc, err := url.Parse(res.Header.Get("Location"))
		require.NoError(t, err)
		require.False(t, loc.Query().Has("error"))

		cfg = orbitConfig(t, nodeKey)
		require.NotNil(t, cfg.WindowsZeroTouch)
		require.Equal(t, fleet.WindowsZeroTouchReleased, cfg.WindowsZeroTouch.Status)
		require.Empty(t, cfg.WindowsZeroTouch.SignInURL)
		require.NotNil(t, cfg.WindowsZeroTouch.EndUser)
		require.Equal(t, "sso_user", cfg.WindowsZeroTouch.EndUser.IdPUsername)

		// The end user is recorded now, though the host enrolled before the sign-in.
		hostResp = getHostResponse{}
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", id), nil, http.StatusOK, &hostResp)
		require.Equal(t, fleet.WindowsZeroTouchReleased, hostResp.Host.MDM.WindowsZeroTouch.Status)
		require.NotEmpty(t, hostResp.Host.EndUsers)
		require.Equal(t, "sso_user@example.com", hostResp.Host.EndUsers[0].IdpUserName)

		// Released, so the sign-in can't start again and re-point the device.
		s.DoRawNoAuth("POST", "/api/v1/fleet/mdm/sso", body, http.StatusUnauthorized)

		// fleetd finishes setup once the end user signs in to Windows. After that there's nothing left to cancel.
		s.Do("POST", "/api/fleet/orbit/windows_zero_touch/completed",
			json.RawMessage(fmt.Sprintf(`{"orbit_node_key": %q}`, nodeKey)), http.StatusNoContent)
		cfg = orbitConfig(t, nodeKey)
		require.Equal(t, fleet.WindowsZeroTouchCompleted, cfg.WindowsZeroTouch.Status)
		res = s.Do("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/windows_zero_touch/cancel", id), nil, http.StatusBadRequest)
		require.Contains(t, extractServerErrorText(res.Body), "isn't being set up")

		// Reimaged: fleetd enrolls from Windows setup again, so the host is held for its next end user with a new token.
		nodeKey = enroll(t, hostUUID, true, http.StatusOK)
		cfg = orbitConfig(t, nodeKey)
		require.Equal(t, fleet.WindowsZeroTouchAwaitingSignIn, cfg.WindowsZeroTouch.Status)
		signIn, err = url.Parse(cfg.WindowsZeroTouch.SignInURL)
		require.NoError(t, err)
		require.NotEmpty(t, signIn.Query().Get("sign_in_token"))
		require.NotEqual(t, signInToken, signIn.Query().Get("sign_in_token"))
	})

	t.Run("an admin cancels the hold", func(t *testing.T) {
		hostUUID := uuid.NewString()
		nodeKey := enroll(t, hostUUID, true, http.StatusOK)
		id := hostID(t, hostUUID)

		s.Do("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/windows_zero_touch/cancel", id), nil, http.StatusNoContent)
		s.lastActivityOfTypeMatches(fleet.ActivityTypeCanceledWindowsZeroTouch{}.ActivityName(),
			fmt.Sprintf(`{"host_id": %d, "host_display_name": %q}`, id, "zt-"+hostUUID[:8]), 0)

		cfg := orbitConfig(t, nodeKey)
		require.NotNil(t, cfg.WindowsZeroTouch)
		require.Equal(t, fleet.WindowsZeroTouchCanceled, cfg.WindowsZeroTouch.Status)

		// A canceled host isn't waiting for a sign-in anymore, and its token is gone.
		zt, err := s.ds.GetWindowsZeroTouchHost(ctx, id)
		require.NoError(t, err)
		require.Nil(t, zt.SignInToken)
		body, err := json.Marshal(initiateMDMSSORequest{Initiator: fleet.SSOInitiatorOrbitSetupExperience, HostUUID: hostUUID})
		require.NoError(t, err)
		s.DoRawNoAuth("POST", "/api/v1/fleet/mdm/sso", body, http.StatusUnauthorized)
	})

	t.Run("fleetd reports the enrollment moved to SYSTEM", func(t *testing.T) {
		hostUUID := uuid.NewString()
		nodeKey := enroll(t, hostUUID, true, http.StatusOK)
		err := s.ds.MDMWindowsInsertEnrolledDevice(ctx, &fleet.MDMWindowsEnrolledDevice{
			MDMDeviceID:    uuid.NewString(),
			MDMHardwareID:  uuid.NewString() + uuid.NewString(),
			MDMDeviceState: "ds",
			MDMDeviceType:  "CIMClient_Windows",
			MDMDeviceName:  "zt-system",
			MDMEnrollType:  "ProgrammaticEnrollment",
			HostUUID:       hostUUID,
		})
		require.NoError(t, err)

		s.Do("POST", "/api/fleet/orbit/windows_mdm/bound_to_system",
			json.RawMessage(fmt.Sprintf(`{"orbit_node_key": %q}`, nodeKey)), http.StatusNoContent)
		uc, err := s.ds.GetMDMWindowsUserContextByHostUUID(ctx, []string{hostUUID})
		require.NoError(t, err)
		require.True(t, uc[hostUUID].BoundToSystem)
	})

	t.Run("a held host moved to a fleet without zero-touch is let go", func(t *testing.T) {
		hostUUID := uuid.NewString()
		nodeKey := enroll(t, hostUUID, true, http.StatusOK)
		id := hostID(t, hostUUID)
		otherTeam, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name()})
		require.NoError(t, err)
		require.NoError(t, s.ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&otherTeam.ID, []uint{id})))

		cfg := orbitConfig(t, nodeKey)
		require.NotNil(t, cfg.WindowsZeroTouch)
		require.Equal(t, fleet.WindowsZeroTouchCanceled, cfg.WindowsZeroTouch.Status)
		zt, err := s.ds.GetWindowsZeroTouchHost(ctx, id)
		require.NoError(t, err)
		require.Equal(t, fleet.WindowsZeroTouchCanceled, zt.Status)
		host, err := s.ds.Host(ctx, id)
		require.NoError(t, err)
		s.lastActivityOfTypeMatches(fleet.ActivityTypeCanceledWindowsZeroTouch{}.ActivityName(),
			fmt.Sprintf(`{"host_id": %d, "host_display_name": %q}`, id, host.DisplayName()), 0)
	})

	t.Run("a fleet without zero-touch ignores the flag", func(t *testing.T) {
		// Held before zero-touch is turned off: let go at its next check-in.
		heldUUID := uuid.NewString()
		heldNodeKey := enroll(t, heldUUID, true, http.StatusOK)
		require.Equal(t, fleet.WindowsZeroTouchAwaitingSignIn, orbitConfig(t, heldNodeKey).WindowsZeroTouch.Status)

		s.Do("PATCH", "/api/latest/fleet/setup_experience",
			json.RawMessage(fmt.Sprintf(`{"fleet_id": %d, "windows_zero_touch_enabled": false}`, team.ID)), http.StatusNoContent)
		require.Equal(t, fleet.WindowsZeroTouchCanceled, orbitConfig(t, heldNodeKey).WindowsZeroTouch.Status)

		s.lastActivityOfTypeMatches(fleet.ActivityTypeDisabledWindowsZeroTouch{}.ActivityName(),
			fmt.Sprintf(`{"fleet_id": %d, "fleet_name": %q}`, team.ID, team.Name), 0)
		enroll(t, uuid.NewString(), true, http.StatusUnauthorized)
	})
}
