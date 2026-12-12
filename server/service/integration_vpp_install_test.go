package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/mdm/mdmtest"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/apple_apps"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/vpp"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/push"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/worker"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	micromdm "github.com/micromdm/micromdm/mdm/mdm"
	"github.com/micromdm/plist"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (s *integrationMDMTestSuite) setVPPTokenForTeam(teamID uint) *fleet.VPPTokenDB {
	t := s.T()
	// Valid token
	orgName := "Fleet Device Management Inc."
	token := "mycooltoken"
	expTime := time.Now().Add(200 * time.Hour).UTC().Round(time.Second)
	expDate := expTime.Format(fleet.VPPTimeFormat)
	tokenJSON := fmt.Sprintf(`{"expDate":"%s","token":"%s","orgName":"%s"}`, expDate, token, orgName)
	dev_mode.SetOverride("FLEET_DEV_VPP_URL", s.appleVPPConfigSrv.URL, t)
	var validToken uploadVPPTokenResponse
	s.uploadDataViaForm("/api/latest/fleet/vpp_tokens", "token", "token.vpptoken", []byte(base64.StdEncoding.EncodeToString([]byte(tokenJSON))), http.StatusAccepted, "", &validToken)

	s.lastActivityMatches(fleet.ActivityEnabledVPP{}.ActivityName(), "", 0)

	// Get the token
	var resp getVPPTokensResponse
	s.DoJSON("GET", "/api/latest/fleet/vpp_tokens", &getVPPTokensRequest{}, http.StatusOK, &resp)
	require.NoError(t, resp.Err)

	// Associate team to the VPP token.
	var resPatchVPP patchVPPTokensTeamsResponse
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/vpp_tokens/%d/fleets", resp.Tokens[0].ID), patchVPPTokensTeamsRequest{TeamIDs: []uint{teamID}}, http.StatusOK, &resPatchVPP)
	return resPatchVPP.Token
}

func (s *integrationMDMTestSuite) runWorkerWithVPPVerifyJobsDue() {
	t := s.T()
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(t.Context(), `UPDATE jobs SET not_before = ? WHERE name = ? AND state = ?`,
			time.Now().Add(-1*time.Minute).UTC(), worker.AppleSoftwareJobName, fleet.JobStateQueued)
		return err
	})
	s.runWorker()
}

// withVPPToken adds the vpp_token snapshot of tok to the expected details JSON
// of an App Store app activity. A nil tok is the null of Google Play apps.
func withVPPToken(t *testing.T, details string, tok *fleet.VPPTokenDB) string {
	m := map[string]any{}
	require.NoError(t, json.Unmarshal([]byte(details), &m))
	m["vpp_token"] = nil
	if tok != nil {
		m["vpp_token"] = map[string]any{"id": tok.ID, "location": tok.Location, "country_code": tok.CountryCode}
	}
	b, err := json.Marshal(m)
	require.NoError(t, err)
	return string(b)
}

func (s *integrationMDMTestSuite) TestVPPAppInstallVerification() {
	// ===============================
	// Initial setup
	// ===============================

	t := s.T()
	s.setSkipWorkerJobs(t)

	// Create a team
	var newTeamResp teamResponse
	s.DoJSON("POST", "/api/latest/fleet/fleets", &createTeamRequest{Name: new("Team 1")}, http.StatusOK, &newTeamResp)
	team := newTeamResp.Team

	tok := s.setVPPTokenForTeam(team.ID)

	getSoftwareTitleIDFromApp := func(app *fleet.VPPApp) uint {
		var titleID uint
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			ctx := context.Background()
			return sqlx.GetContext(ctx, q, &titleID, `SELECT title_id FROM vpp_apps WHERE adam_id = ? AND platform = ?`, app.AdamID, app.Platform)
		})

		return titleID
	}

	// Add vpp apps to team 1
	macOSApp := &fleet.VPPApp{
		VPPAppTeam: fleet.VPPAppTeam{
			VPPAppID: fleet.VPPAppID{
				AdamID:   "1",
				Platform: fleet.MacOSPlatform,
			},
		},
		Name:             "App 1",
		BundleIdentifier: "a-1",
		IconURL:          "https://example.com/images/1/512x512.png",
		LatestVersion:    "1.0.0",
	}

	iOSApp := &fleet.VPPApp{
		VPPAppTeam: fleet.VPPAppTeam{
			VPPAppID: fleet.VPPAppID{
				AdamID:   "2",
				Platform: fleet.IOSPlatform,
			},
		},
		Name:             "App 2",
		BundleIdentifier: "b-2",
		IconURL:          "https://example.com/images/2/512x512.png",
		LatestVersion:    "2.0.0",
	}

	iPadOSApp := &fleet.VPPApp{
		VPPAppTeam: fleet.VPPAppTeam{
			VPPAppID: fleet.VPPAppID{
				AdamID:   "3",
				Platform: fleet.IPadOSPlatform,
			},
		},
		Name:             "App 3",
		BundleIdentifier: "c-3",
		IconURL:          "https://example.com/images/3/512x512.png",
		LatestVersion:    "3.0.0",
	}
	var addAppResp addAppStoreAppResponse
	s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{TeamID: &team.ID, AppStoreID: macOSApp.AdamID, SelfService: true}, http.StatusOK, &addAppResp)

	s.lastActivityMatches(fleet.ActivityAddedAppStoreApp{}.ActivityName(),
		withVPPToken(t, fmt.Sprintf(`{"version_name": "Default version", "fleet_name": "%s", "software_title": "%s", "software_title_id": %d, "software_display_name": "", "app_store_id": "%s", "fleet_id": %d, "platform": "%s", "self_service": true}`, team.Name,
			macOSApp.Name, getSoftwareTitleIDFromApp(macOSApp), macOSApp.AdamID, team.ID, macOSApp.Platform), tok), 0)

	// Add iOS app to team
	addAppResp = addAppStoreAppResponse{}
	s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{TeamID: &team.ID, AppStoreID: iOSApp.AdamID, Platform: iOSApp.Platform}, http.StatusOK, &addAppResp)

	s.lastActivityMatches(fleet.ActivityAddedAppStoreApp{}.ActivityName(),
		withVPPToken(t, fmt.Sprintf(`{"version_name": "Default version", "fleet_name": "%s", "software_title": "%s", "software_title_id": %d, "software_display_name": "", "app_store_id": "%s", "fleet_id": %d, "platform": "%s", "self_service": false}`, team.Name,
			iOSApp.Name, getSoftwareTitleIDFromApp(iOSApp), iOSApp.AdamID, team.ID, iOSApp.Platform), tok), 0)

	// Add iPadOS app to team
	addAppResp = addAppStoreAppResponse{}
	s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{TeamID: &team.ID, AppStoreID: iPadOSApp.AdamID, SelfService: false, Platform: iPadOSApp.Platform}, http.StatusOK, &addAppResp)

	s.lastActivityMatches(fleet.ActivityAddedAppStoreApp{}.ActivityName(),
		withVPPToken(t, fmt.Sprintf(`{"version_name": "Default version", "fleet_name": "%s", "software_title": "%s", "software_title_id": %d, "software_display_name": "", "app_store_id": "%s", "fleet_id": %d, "platform": "%s", "self_service": false}`, team.Name,
			iPadOSApp.Name, getSoftwareTitleIDFromApp(iPadOSApp), iPadOSApp.AdamID, team.ID, iPadOSApp.Platform), tok), 0)

	// Create hosts for testing
	orbitHost := createOrbitEnrolledHost(t, "darwin", "nonmdm", s.ds)
	mdmHost, mdmDevice := createHostThenEnrollMDM(s.ds, s.server.URL, t)
	setOrbitEnrollment(t, mdmHost, s.ds)
	s.awaitRunAppleMDMWorkerSchedule()
	s.runWorker()
	checkInstallFleetdCommandSent(t, mdmDevice, true)
	selfServiceHost, selfServiceDevice := createHostThenEnrollMDM(s.ds, s.server.URL, t)
	s.awaitRunAppleMDMWorkerSchedule()
	s.runWorker()
	setOrbitEnrollment(t, selfServiceHost, s.ds)
	selfServiceToken := "selfservicetoken"
	checkInstallFleetdCommandSent(t, selfServiceDevice, true)
	updateDeviceTokenForHost(t, s.ds, selfServiceHost.ID, selfServiceToken)
	s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, selfServiceDevice.SerialNumber)

	// Create and enroll an iOS device
	// ensure a valid alternate device token for self-service status access checking later
	updateDeviceTokenForHost(t, s.ds, mdmHost.ID, "foobar")
	s.awaitRunAppleMDMWorkerSchedule()

	// Add serial number to our fake Apple server
	s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, mdmHost.HardwareSerial)
	s.Do("POST", "/api/latest/fleet/hosts/transfer",
		&addHostsToTeamRequest{HostIDs: []uint{mdmHost.ID, orbitHost.ID, selfServiceHost.ID}, TeamID: &team.ID}, http.StatusOK)

	// Add all apps to the team
	errApp := &fleet.VPPApp{
		VPPAppTeam: fleet.VPPAppTeam{
			VPPAppID: fleet.VPPAppID{
				AdamID:   "2",
				Platform: fleet.MacOSPlatform,
			},
		},
		Name:             "App 2",
		BundleIdentifier: "b-2",
		IconURL:          "https://example.com/images/2/512x512.png",
		LatestVersion:    "2.0.1", // macOS has different version than iOS
	}
	expectedApps := []*fleet.VPPApp{macOSApp, errApp, iOSApp, iPadOSApp}
	expectedAppsByBundleID := map[string]*fleet.VPPApp{
		macOSApp.BundleIdentifier:  macOSApp,
		errApp.BundleIdentifier:    errApp,
		iOSApp.BundleIdentifier:    iOSApp,
		iPadOSApp.BundleIdentifier: iPadOSApp,
	}
	addedApp := expectedApps[0]

	var listSw listSoftwareTitlesResponse
	s.DoJSON("GET", "/api/latest/fleet/software/titles", nil, http.StatusOK, &listSw, "fleet_id", fmt.Sprint(team.ID),
		"available_for_install", "true")
	// Turn off self-service on the macOS app added above, the iOS and iPadOS apps are already non-self-service
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", getSoftwareTitleIDFromApp(macOSApp)),
		&updateAppStoreAppRequest{TeamID: &team.ID, SelfService: new(false)}, http.StatusOK, &updateAppStoreAppResponse{})

	// Add remaining as non-self-service
	addAppResp = addAppStoreAppResponse{}
	s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps",
		&addAppStoreAppRequest{TeamID: &team.ID, AppStoreID: errApp.AdamID, Platform: errApp.Platform},
		http.StatusOK, &addAppResp)
	s.lastActivityMatches(
		fleet.ActivityAddedAppStoreApp{}.ActivityName(),
		withVPPToken(t, fmt.Sprintf(`{"version_name": "Default version", "fleet_name": "%s", "software_title": "%s", "software_title_id": %d, "software_display_name": "", "app_store_id": "%s", "fleet_id": %d, "platform": "%s", "self_service": false}`, team.Name,
			errApp.Name, getSoftwareTitleIDFromApp(errApp), errApp.AdamID, team.ID, errApp.Platform), tok),
		0,
	)

	listSw = listSoftwareTitlesResponse{}
	s.DoJSON("GET", "/api/latest/fleet/software/titles", nil, http.StatusOK, &listSw, "fleet_id", fmt.Sprint(team.ID), "available_for_install", "true")
	require.Len(t, listSw.SoftwareTitles, len(expectedApps))
	var errTitleID, macOSTitleID uint
	for _, sw := range listSw.SoftwareTitles {
		require.Len(t, sw.AppStoreApps, 1)
		switch {
		case sw.Name == addedApp.Name && sw.Source == "apps":
			macOSTitleID = sw.ID
		case sw.Name == errApp.Name && sw.Source == "apps":
			errTitleID = sw.ID
		}
	}

	// ================================
	// Install attempts
	// ================================

	checkCommandsInFlight := func(expectedCount int) {
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			var count int
			err := sqlx.GetContext(context.Background(), q, &count, "SELECT COUNT(*) FROM host_mdm_commands WHERE command_type = ?", fleet.VerifySoftwareInstallVPPPrefix)
			require.NoError(t, err)
			require.Equal(t, expectedCount, count)
			return nil
		})
	}

	type vppInstallOpts struct {
		failOnInstall      bool
		appInstallVerified bool
		appInstallTimeout  bool
		bundleID           string
	}

	processVPPInstallOnClient := func(mdmClient *mdmtest.TestAppleMDMClient, opts vppInstallOpts) string {
		var installCmdUUID string

		app, ok := expectedAppsByBundleID[opts.bundleID]
		require.Truef(t, ok, "unexpected bundle ID: %s", opts.bundleID)

		ackInstalledAppList := func(cmd *mdm.Command) (*mdm.Command, error) {
			return mdmClient.AcknowledgeInstalledApplicationList(
				mdmClient.UUID,
				cmd.CommandUUID,
				[]fleet.Software{
					{
						Name:             "RandomApp",
						BundleIdentifier: "com.example.randomapp",
						Version:          "9.9.9",
						Installed:        false,
					},
					{
						Name:             app.Name,
						BundleIdentifier: app.BundleIdentifier,
						Version:          app.LatestVersion,
						Installed:        opts.appInstallVerified,
					},
				},
			)
		}

		// Process the InstallApplication command
		s.runWorkerWithVPPVerifyJobsDue()
		cmd, err := mdmClient.Idle()
		require.NoError(t, err)

		for cmd != nil {
			var fullCmd micromdm.CommandPayload
			switch cmd.Command.RequestType {
			case "InstallApplication":
				require.NoError(t, plist.Unmarshal(cmd.Raw, &fullCmd))
				installCmdUUID = cmd.CommandUUID
				if opts.failOnInstall {
					cmd, err = mdmClient.Err(cmd.CommandUUID, []mdm.ErrorChain{{ErrorCode: 1234}})
					require.NoError(t, err)
					continue
				}

				cmd, err = mdmClient.Acknowledge(cmd.CommandUUID)
				require.NoError(t, err)
			case "InstalledApplicationList":
				// If we are polling to verify the install, we should get an
				// InstalledApplicationList command instead of an InstallApplication command.
				require.NoError(t, plist.Unmarshal(cmd.Raw, &fullCmd))
				_, err = ackInstalledAppList(cmd)
				require.NoError(t, err)
				return ""
			default:
				require.Fail(t, "unexpected MDM command on client", cmd.Command.RequestType)
			}
		}

		if opts.failOnInstall {
			return installCmdUUID
		}

		if opts.appInstallTimeout {
			mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(context.Background(), "UPDATE nano_command_results SET updated_at = ? WHERE command_uuid = ?", time.Now().Add(-11*time.Minute), installCmdUUID)
				return err
			})
		}

		// Process the verification command (InstalledApplicationList).
		// When verification times out and retries are available, the handler
		// re-enqueues InstallApplication. We loop through the full retry cycle
		// until retries are exhausted or install succeeds.
		for attempt := range fleet.MaxSoftwareInstallAttempts + 1 {
			s.runWorker()
			if attempt == 0 {
				checkCommandsInFlight(1)
			}
			cmd, err = mdmClient.Idle()
			require.NoError(t, err)
			for cmd != nil {
				var fullCmd micromdm.CommandPayload
				switch cmd.Command.RequestType {
				case "InstalledApplicationList":
					require.NoError(t, plist.Unmarshal(cmd.Raw, &fullCmd))
					cmd, err = ackInstalledAppList(cmd)
					require.NoError(t, err)
				default:
					require.Fail(t, "unexpected MDM command on client", cmd.Command.RequestType)
				}
			}

			if !opts.appInstallTimeout {
				break
			}

			// After acking the InstalledApplicationList, the handler runs and
			// may retry (enqueue a new InstallApplication). Check for it.
			cmd, err = mdmClient.Idle()
			require.NoError(t, err)
			if cmd == nil {
				// No retry — retries exhausted or install verified
				break
			}

			require.Equal(t, "InstallApplication", cmd.Command.RequestType)
			installCmdUUID = cmd.CommandUUID
			cmd, err = mdmClient.Acknowledge(cmd.CommandUUID)
			require.NoError(t, err)
			// Backdate the ack for the next verify timeout
			mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(context.Background(), "UPDATE nano_command_results SET updated_at = ? WHERE command_uuid = ?", time.Now().Add(-11*time.Minute), installCmdUUID)
				return err
			})
			// The Acknowledge response may include the InstalledApplicationList
			// command (sent by the server after acking InstallApplication).
			// Drain it — the outer loop's Idle() will re-fetch it.
			for cmd != nil {
				cmd, err = mdmClient.NotNow(cmd.CommandUUID)
				require.NoError(t, err)
			}
		}

		return installCmdUUID
	}

	checkVPPApp := func(got *fleet.HostSoftwareWithInstaller, expected *fleet.VPPApp, expectedCmdUUID string, expectedStatus fleet.SoftwareInstallerStatus) {
		require.Equal(t, expected.Name, got.Name)
		require.NotNil(t, got.AppStoreApp)
		require.Equal(t, expected.AdamID, got.AppStoreApp.AppStoreID)
		require.Equal(t, expected.IconURL, *got.IconUrl)
		require.Empty(t, got.AppStoreApp.Name) // Name is only present for installer packages
		require.Equal(t, expected.LatestVersion, got.AppStoreApp.Version)
		require.NotNil(t, got.Status)
		require.Equal(t, expectedStatus, *got.Status)
		require.Equal(t, expectedCmdUUID, got.AppStoreApp.LastInstall.CommandUUID)
		require.NotNil(t, got.AppStoreApp.LastInstall.InstalledAt)
	}

	// ================================
	// Install command failed
	// ================================

	// Cancel any pending refetch requests
	require.NoError(t, s.ds.UpdateHostRefetchRequested(context.Background(), mdmHost.ID, false))

	// Trigger install to the host
	installResp := installSoftwareResponse{}
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", mdmHost.ID, errTitleID), &installSoftwareRequest{},
		http.StatusAccepted, &installResp)

	// Check if the host is listed as pending
	var listResp listHostsResponse
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listResp, "software_status", "pending", "fleet_id", fmt.Sprint(team.ID),
		"software_title_id", fmt.Sprint(errTitleID))
	require.Len(t, listResp.Hosts, 1)
	require.Equal(t, listResp.Hosts[0].ID, mdmHost.ID)
	var countResp countHostsResponse
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &countResp, "software_status", "pending", "fleet_id",
		fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(errTitleID))
	require.Equal(t, 1, countResp.Count)

	// Simulate failed installation on the host — exhaust retries (MaxSoftwareInstallAttempts = 3)
	opts := vppInstallOpts{
		failOnInstall:      true,
		appInstallVerified: false,
		appInstallTimeout:  false,
		bundleID:           addedApp.BundleIdentifier,
	}
	var failedCmdUUID string
	for range fleet.MaxSoftwareInstallAttempts + 1 {
		failedCmdUUID = processVPPInstallOnClient(mdmDevice, opts)
	}

	// We should have cleared out upcoming_activies since the install failed
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		var count uint
		err := sqlx.GetContext(context.Background(), q, &count, "SELECT COUNT(*) FROM upcoming_activities WHERE host_id = ?", mdmHost.ID)
		require.NoError(t, err)
		require.Zero(t, count)
		return nil
	})

	listResp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listResp, "software_status", "failed", "fleet_id", fmt.Sprint(team.ID),
		"software_title_id", fmt.Sprint(errTitleID))
	require.Len(t, listResp.Hosts, 1)
	require.Equal(t, listResp.Hosts[0].ID, mdmHost.ID)
	countResp = countHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &countResp, "software_status", "failed", "fleet_id",
		fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(errTitleID))
	require.Equal(t, 1, countResp.Count)

	s.lastActivityMatches(
		fleet.ActivityInstalledAppStoreApp{}.ActivityName(),
		withVPPToken(t, fmt.Sprintf(
			`{"version_name": "Default version", "host_id": %d, "host_display_name": "%s", "software_title": "%s", "software_display_name": "", "app_store_id": "%s", "command_uuid": "%s", "status": "%s", "self_service": false, "from_auto_update": false, "from_configuration_resend": false, "policy_id": null, "policy_name": null, "host_platform": "%s", "from_setup_experience": false}`,
			mdmHost.ID,
			mdmHost.DisplayName(),
			errApp.Name,
			errApp.AdamID,
			failedCmdUUID,
			fleet.SoftwareInstallFailed,
			mdmHost.Platform,
		), tok),
		0,
	)

	// No refetch requested since the install failed
	var hostResp getHostResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", mdmHost.ID), nil, http.StatusOK, &hostResp)
	require.False(t, hostResp.Host.RefetchRequested, "RefetchRequested should be false after failed software install")

	// ================================================
	// Successful install and immediate verification
	// ================================================

	// Trigger install to the host
	installResp = installSoftwareResponse{}
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", mdmHost.ID, macOSTitleID), &installSoftwareRequest{},
		http.StatusAccepted, &installResp)
	countResp = countHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &countResp, "software_status", "pending", "fleet_id",
		fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(macOSTitleID))
	require.Equal(t, 1, countResp.Count)

	// Simulate successful installation on the host
	opts.appInstallTimeout = false
	opts.failOnInstall = false
	opts.appInstallVerified = true
	installCmdUUID := processVPPInstallOnClient(mdmDevice, opts)

	listResp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listResp, "software_status", "installed", "fleet_id",
		fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(macOSTitleID))
	require.Len(t, listResp.Hosts, 1)
	countResp = countHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &countResp, "software_status", "installed", "fleet_id",
		fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(macOSTitleID))
	require.Equal(t, 1, countResp.Count)

	s.lastActivityMatches(
		fleet.ActivityInstalledAppStoreApp{}.ActivityName(),
		withVPPToken(t, fmt.Sprintf(
			`{"version_name": "Default version", "host_id": %d, "host_display_name": "%s", "software_title": "%s", "software_display_name": "", "app_store_id": "%s", "command_uuid": "%s", "status": "%s", "self_service": false, "from_auto_update": false, "from_configuration_resend": false, "policy_id": null, "policy_name": null, "host_platform": "%s", "from_setup_experience": false}`,
			mdmHost.ID,
			mdmHost.DisplayName(),
			addedApp.Name,
			addedApp.AdamID,
			installCmdUUID,
			fleet.SoftwareInstalled,
			mdmHost.Platform,
		), tok),
		0,
	)

	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", mdmHost.ID), nil, http.StatusOK, &hostResp)
	require.True(t, hostResp.Host.RefetchRequested, "RefetchRequested should be true after successful software install")

	s.lq.On("QueriesForHost", mdmHost.ID).Return(map[string]string{fmt.Sprintf("%d", mdmHost.ID): "select 1 from osquery;"}, nil)

	req := getDistributedQueriesRequest{NodeKey: *mdmHost.NodeKey}
	var dqResp getDistributedQueriesResponse
	s.DoJSON("POST", "/api/osquery/distributed/read", req, http.StatusOK, &dqResp)
	require.Contains(t, dqResp.Queries, "fleet_detail_query_software_macos")
	require.NoError(t, s.ds.UpdateHostRefetchRequested(context.Background(), mdmHost.ID, false))

	// Check list host software
	getHostSw := getHostSoftwareResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/software", mdmHost.ID), nil, http.StatusOK, &getHostSw, "include_available_for_install", "true")
	gotSW := getHostSw.Software
	require.Len(t, gotSW, 2) // App 1 and App 2
	got1, got2 := gotSW[0], gotSW[1]

	checkVPPApp(got1, addedApp, installCmdUUID, fleet.SoftwareInstalled)
	checkVPPApp(got2, errApp, failedCmdUUID, fleet.SoftwareInstallFailed)

	// ================================================
	// Successful install and delayed verification
	// ================================================

	// Trigger install to the host
	installResp = installSoftwareResponse{}
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", mdmHost.ID, macOSTitleID), &installSoftwareRequest{},
		http.StatusAccepted, &installResp)
	countResp = countHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &countResp, "software_status", "pending", "fleet_id",
		fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(macOSTitleID))
	require.Equal(t, 1, countResp.Count)

	// Install is ACK, but not verified yet
	opts.appInstallTimeout = false
	opts.appInstallVerified = false
	opts.failOnInstall = false
	installCmdUUID = processVPPInstallOnClient(mdmDevice, opts)

	// We should have 0 installed, because the verification is not done yet
	listResp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listResp, "software_status", "installed", "fleet_id",
		fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(macOSTitleID))
	require.Len(t, listResp.Hosts, 0)
	countResp = countHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &countResp, "software_status", "installed", "fleet_id",
		fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(macOSTitleID))
	require.Equal(t, 0, countResp.Count)

	// We should instead have 1 pending
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/software", mdmHost.ID), nil, http.StatusOK, &getHostSw, "include_available_for_install", "true")
	gotSW = getHostSw.Software
	require.Len(t, gotSW, 2) // App 1 and App 2
	checkVPPApp(gotSW[0], addedApp, installCmdUUID, fleet.SoftwareInstallPending)
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &countResp, "software_status", "pending", "fleet_id",
		fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(macOSTitleID))
	require.Equal(t, 1, countResp.Count)
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listResp, "software_status", "pending", "fleet_id",
		fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(macOSTitleID))
	require.Len(t, listResp.Hosts, 1)

	// Install is ACK, but not verified yet
	// Don't update the command UUID because we didn't trigger a new install command
	// (the command UUID is the same as the one we got when we triggered the install)
	processVPPInstallOnClient(mdmDevice, opts)

	// We should have 0 installed, because the verification is not done yet
	listResp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listResp, "software_status", "installed", "fleet_id",
		fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(macOSTitleID))
	require.Len(t, listResp.Hosts, 0)
	countResp = countHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &countResp, "software_status", "installed", "fleet_id",
		fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(macOSTitleID))
	require.Equal(t, 0, countResp.Count)

	// We should instead have 1 pending
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/software", mdmHost.ID), nil, http.StatusOK, &getHostSw, "include_available_for_install", "true")
	gotSW = getHostSw.Software
	require.Len(t, gotSW, 2) // App 1 and App 2
	checkVPPApp(gotSW[0], addedApp, installCmdUUID, fleet.SoftwareInstallPending)
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &countResp, "software_status", "pending", "fleet_id",
		fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(macOSTitleID))
	require.Equal(t, 1, countResp.Count)
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listResp, "software_status", "pending", "fleet_id",
		fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(macOSTitleID))
	require.Len(t, listResp.Hosts, 1)

	// Install is ACK, and now it's verified
	// Don't update the command UUID because we didn't trigger a new install command
	// (the command UUID is the same as the one we got when we triggered the install)
	opts.appInstallVerified = true
	processVPPInstallOnClient(mdmDevice, opts)

	checkCommandsInFlight(0)

	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/software", mdmHost.ID), nil, http.StatusOK, &getHostSw, "include_available_for_install", "true")
	gotSW = getHostSw.Software
	require.Len(t, gotSW, 2) // App 1 and App 2
	checkVPPApp(gotSW[0], addedApp, installCmdUUID, fleet.SoftwareInstalled)

	s.lastActivityMatches(
		fleet.ActivityInstalledAppStoreApp{}.ActivityName(),
		withVPPToken(t, fmt.Sprintf(
			`{"version_name": "Default version", "host_id": %d, "host_display_name": "%s", "software_title": "%s", "software_display_name": "", "app_store_id": "%s", "command_uuid": "%s", "status": "%s", "self_service": false, "from_auto_update": false, "from_configuration_resend": false, "policy_id": null, "policy_name": null, "host_platform": "%s", "from_setup_experience": false}`,
			mdmHost.ID,
			mdmHost.DisplayName(),
			addedApp.Name,
			addedApp.AdamID,
			installCmdUUID,
			fleet.SoftwareInstalled,
			mdmHost.Platform,
		), tok),
		0,
	)

	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", mdmHost.ID), nil, http.StatusOK, &hostResp)
	require.True(t, hostResp.Host.RefetchRequested, "RefetchRequested should be true after successful software install")

	s.DoJSON("POST", "/api/osquery/distributed/read", req, http.StatusOK, &dqResp)
	require.Contains(t, dqResp.Queries, "fleet_detail_query_software_macos")
	require.NoError(t, s.ds.UpdateHostRefetchRequested(context.Background(), mdmHost.ID, false))

	// ========================================================
	// Install command succeeds, but verification fails
	// ========================================================

	// Trigger install to the host
	installResp = installSoftwareResponse{}
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", mdmHost.ID, macOSTitleID), &installSoftwareRequest{},
		http.StatusAccepted, &installResp)
	countResp = countHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &countResp, "software_status", "pending", "fleet_id",
		fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(macOSTitleID))
	require.Equal(t, 1, countResp.Count)

	opts.failOnInstall = false
	opts.appInstallVerified = false
	opts.appInstallTimeout = true
	installCmdUUID = processVPPInstallOnClient(mdmDevice, opts)

	listResp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listResp, "software_status", "installed", "fleet_id",
		fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(macOSTitleID))
	require.Empty(t, listResp.Hosts)

	countResp = countHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &countResp, "software_status", "failed", "fleet_id",
		fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(macOSTitleID))
	require.Equal(t, 1, countResp.Count)

	s.lastActivityMatches(
		fleet.ActivityInstalledAppStoreApp{}.ActivityName(),
		withVPPToken(t, fmt.Sprintf(
			`{"version_name": "Default version", "host_id": %d, "host_display_name": "%s", "software_title": "%s", "software_display_name": "", "app_store_id": "%s", "command_uuid": "%s", "status": "%s", "self_service": false, "from_auto_update": false, "from_configuration_resend": false, "policy_id": null, "policy_name": null, "host_platform": "%s", "from_setup_experience": false}`,
			mdmHost.ID,
			mdmHost.DisplayName(),
			addedApp.Name,
			addedApp.AdamID,
			installCmdUUID,
			fleet.SoftwareInstallFailed,
			mdmHost.Platform,
		), tok),
		0,
	)

	// No refetch requested since the install failed
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", mdmHost.ID), nil, http.StatusOK, &hostResp)
	require.False(t, hostResp.Host.RefetchRequested, "RefetchRequested should be false after failed software install")

	// Check list host software
	getHostSw = getHostSoftwareResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/software", mdmHost.ID), nil, http.StatusOK, &getHostSw, "include_available_for_install", "true")
	gotSW = getHostSw.Software
	require.Len(t, gotSW, 2) // App 1 and App 2
	got1, got2 = gotSW[0], gotSW[1]
	checkVPPApp(got1, addedApp, installCmdUUID, fleet.SoftwareInstallFailed)
	checkVPPApp(got2, errApp, failedCmdUUID, fleet.SoftwareInstallFailed)

	var commandResultsResp getMDMCommandResultsResponse
	s.DoJSON("GET", "/api/latest/fleet/commands/results", nil, http.StatusOK, &commandResultsResp, "command_uuid", installCmdUUID)
	require.Len(t, commandResultsResp.Results, 1)
	require.Equal(t, false, commandResultsResp.Results[0].ResultsMetadata["software_installed"])
	require.Equal(
		t,
		float64(int(vppVerifyTimeout.Seconds())),
		commandResultsResp.Results[0].ResultsMetadata["vpp_verify_timeout_seconds"],
	)

	// Verify the device/self-service endpoint also returns VPP metadata (#43957)
	var deviceCmdResultsResp getMDMCommandResultsResponse
	res := s.DoRawNoAuth("GET", fmt.Sprintf("/api/latest/fleet/device/%s/software/commands/%s/results", "foobar", installCmdUUID), nil, http.StatusOK)
	err := json.NewDecoder(res.Body).Decode(&deviceCmdResultsResp)
	require.NoError(t, err)
	require.Len(t, deviceCmdResultsResp.Results, 1)
	require.Equal(t, false, deviceCmdResultsResp.Results[0].ResultsMetadata["software_installed"])
	require.InEpsilon(
		t,
		float64(int(vppVerifyTimeout.Seconds())),
		deviceCmdResultsResp.Results[0].ResultsMetadata["vpp_verify_timeout_seconds"],
		0.01,
	)

	// ========================================================
	// Mark installs as failed when MDM turned off on host
	// ========================================================

	// Trigger install to the host
	installResp = installSoftwareResponse{}
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", mdmHost.ID, macOSTitleID), &installSoftwareRequest{},
		http.StatusAccepted, &installResp)
	countResp = countHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &countResp, "software_status", "pending", "fleet_id",
		fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(macOSTitleID))
	require.Equal(t, 1, countResp.Count)

	// Trigger install to the self-service device (its data shouldn't be changed)
	installResp = installSoftwareResponse{}
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", selfServiceHost.ID, macOSTitleID), &installSoftwareRequest{},
		http.StatusAccepted, &installResp)
	countResp = countHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &countResp, "software_status", "pending", "fleet_id",
		fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(macOSTitleID))
	require.Equal(t, 2, countResp.Count)

	// Trigger verification on other host
	opts.failOnInstall = false
	opts.appInstallVerified = false
	opts.appInstallTimeout = false
	processVPPInstallOnClient(selfServiceDevice, opts)

	s.runWorker()

	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d/mdm", mdmHost.ID), nil, http.StatusNoContent)

	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		// We should have cleared out upcoming_activies when disabling MDM
		var count int
		err := sqlx.GetContext(context.Background(), q, &count, "SELECT COUNT(*) FROM upcoming_activities WHERE host_id = ?", mdmHost.ID)
		require.NoError(t, err)
		require.Zero(t, count)

		installCmdUUID = ""
		// Get the UUID for the latest install
		err = sqlx.GetContext(
			context.Background(),
			q,
			&installCmdUUID,
			"SELECT command_uuid FROM host_vpp_software_installs WHERE host_id = ? AND adam_id = ? ORDER BY verification_failed_at DESC",
			mdmHost.ID,
			addedApp.AdamID,
		)
		require.NotEmpty(t, installCmdUUID)
		require.NoError(t, err)

		count = 99999

		// We also should have cleared out host_mdm_commands to avoid a deadlocked state
		err = sqlx.GetContext(context.Background(), q, &count, "SELECT COUNT(*) FROM host_mdm_commands WHERE host_id = ? AND command_type = ?", mdmHost.ID, fleet.VerifySoftwareInstallVPPPrefix)
		require.NoError(t, err)
		require.Zero(t, count)

		// The other host should have a verification command pending
		err = sqlx.GetContext(context.Background(), q, &count, "SELECT COUNT(*) FROM host_mdm_commands WHERE host_id = ? AND command_type = ?", selfServiceHost.ID, fleet.VerifySoftwareInstallVPPPrefix)
		require.NoError(t, err)
		require.Equal(t, 1, count)

		return nil
	})

	// Cancel the install for the other host, we don't need it anymore
	var listUpcomingAct listHostUpcomingActivitiesResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/activities/upcoming", selfServiceHost.ID), nil, http.StatusOK, &listUpcomingAct)
	require.Len(t, listUpcomingAct.Activities, 1)

	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d/activities/upcoming/%s", selfServiceHost.ID, listUpcomingAct.Activities[0].UUID), nil, http.StatusNoContent)

	getHostSw = getHostSoftwareResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/software", mdmHost.ID), nil, http.StatusOK, &getHostSw, "include_available_for_install", "true")
	gotSW = getHostSw.Software
	require.Len(t, gotSW, 2) // App 1 and App 2
	got1, got2 = gotSW[0], gotSW[1]
	checkVPPApp(got1, addedApp, installCmdUUID, fleet.SoftwareInstallFailed)
	checkVPPApp(got2, errApp, failedCmdUUID, fleet.SoftwareInstallFailed)

	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &countResp, "software_status", "pending", "fleet_id",
		fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(macOSTitleID))
	require.Equal(t, 0, countResp.Count)

	// ========================================================
	// Mark installs as failed when MDM turned off globally
	// ========================================================

	// Re-enroll host in MDM. Reenroll, unlike Enroll, doesn't report AwaitingConfiguration, which a
	// manually enrolled Mac never does; with it, the server would treat this as an ADE re-enrollment
	// after a wipe and hide the host's install history.
	desktopToken := uuid.New().String()
	require.NoError(t, s.ds.SetOrUpdateDeviceAuthToken(t.Context(), mdmHost.ID, desktopToken))
	mdmDevice = mdmtest.NewTestMDMClientAppleDesktopManual(s.server.URL, desktopToken)
	mdmDevice.UUID = mdmHost.UUID
	mdmDevice.SerialNumber = mdmHost.HardwareSerial
	require.NoError(t, mdmDevice.Reenroll())
	s.awaitRunAppleMDMWorkerSchedule()
	s.runWorker()
	checkInstallFleetdCommandSent(t, mdmDevice, true)

	// Trigger install to the host
	installResp = installSoftwareResponse{}
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", mdmHost.ID, macOSTitleID), &installSoftwareRequest{},
		http.StatusAccepted, &installResp)
	countResp = countHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &countResp, "software_status", "pending", "fleet_id",
		fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(macOSTitleID))
	require.Equal(t, 1, countResp.Count)

	s.Do("DELETE", "/api/latest/fleet/mdm/apple/apns_certificate", nil, http.StatusOK)

	t.Cleanup(s.appleCoreCertsSetup)

	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		// We should have cleared out upcoming_activies when disabling MDM
		var count uint
		err := sqlx.GetContext(context.Background(), q, &count, "SELECT COUNT(*) FROM upcoming_activities WHERE host_id = ?", mdmHost.ID)
		require.NoError(t, err)
		require.Zero(t, count)

		installCmdUUID = ""
		// Get the UUID for the latest install
		err = sqlx.GetContext(
			context.Background(),
			q,
			&installCmdUUID,
			"SELECT command_uuid FROM host_vpp_software_installs WHERE host_id = ? AND adam_id = ? ORDER BY verification_failed_at DESC",
			mdmHost.ID,
			addedApp.AdamID,
		)
		require.NoError(t, err)
		require.NotEmpty(t, installCmdUUID)

		return nil
	})

	getHostSw = getHostSoftwareResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/software", mdmHost.ID), nil, http.StatusOK, &getHostSw, "include_available_for_install", "true")
	gotSW = getHostSw.Software
	require.Len(t, gotSW, 2) // App 1 and App 2
	got1, got2 = gotSW[0], gotSW[1]
	checkVPPApp(got1, addedApp, installCmdUUID, fleet.SoftwareInstallFailed)
	checkVPPApp(got2, errApp, failedCmdUUID, fleet.SoftwareInstallFailed)

	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &countResp, "software_status", "pending", "fleet_id",
		fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(macOSTitleID))
	require.Equal(t, 0, countResp.Count)

	// Re-enable MDM
	s.appleCoreCertsSetup()

	// ========================================================
	// Test iOS VPP app installation
	// ========================================================

	// Enroll iOS device and ipod device, add serial number to fake Apple server, and transfer to team
	iosHost, iosDevice := s.createAppleMobileHostThenEnrollMDM("ios")
	ipodHost, ipodDevice := s.createIpodHostThenEnrollMDM()
	s.awaitRunAppleMDMWorkerSchedule()
	s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, iosDevice.SerialNumber, ipodDevice.SerialNumber)
	s.Do("POST", "/api/latest/fleet/hosts/transfer",
		&addHostsToTeamRequest{HostIDs: []uint{iosHost.ID, ipodHost.ID}, TeamID: &team.ID}, http.StatusOK)

	var iosTitleID uint
	for _, sw := range listSw.SoftwareTitles {
		if sw.Name == iOSApp.Name && sw.Source == "ios_apps" {
			iosTitleID = sw.ID
			break
		}
	}
	require.NotZero(t, iosTitleID)

	var ipadosTitleID uint
	for _, sw := range listSw.SoftwareTitles {
		if sw.Name == iPadOSApp.Name && sw.Source == "ipados_apps" {
			ipadosTitleID = sw.ID
			break
		}
	}
	require.NotZero(t, ipadosTitleID)

	// Trigger install to the iOS device
	installResp = installSoftwareResponse{}
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", iosHost.ID, iosTitleID), &installSoftwareRequest{},
		http.StatusAccepted, &installResp)

	// Verify pending status
	countResp = countHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &countResp, "software_status", "pending", "fleet_id",
		fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(iosTitleID))
	require.Equal(t, 1, countResp.Count)

	// Before installation, we should have 0 refetch commands
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		var count int
		err := sqlx.GetContext(context.Background(), q, &count, "SELECT COUNT(*) FROM host_mdm_commands WHERE host_id = ? AND command_type = ?", iosHost.ID, fleet.RefetchAppsCommandUUIDPrefix)
		require.NoError(t, err)
		require.Zero(t, count)
		return nil
	})

	// Simulate successful installation on iOS device
	opts.appInstallTimeout = false
	opts.appInstallVerified = true
	opts.failOnInstall = false
	opts.bundleID = iOSApp.BundleIdentifier
	installCmdUUID = processVPPInstallOnClient(iosDevice, opts)

	// Verify successful installation
	listResp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listResp, "software_status", "installed", "fleet_id",
		fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(iosTitleID))
	assert.Len(t, listResp.Hosts, 1)
	assert.Equal(t, iosHost.ID, listResp.Hosts[0].ID)

	// Verify activity log entry
	s.lastActivityMatches(
		fleet.ActivityInstalledAppStoreApp{}.ActivityName(),
		withVPPToken(t, fmt.Sprintf(
			`{"version_name": "Default version", "host_id": %d, "host_display_name": "%s", "software_title": "%s", "software_display_name": "", "app_store_id": "%s", "command_uuid": "%s", "status": "%s", "self_service": false, "from_auto_update": false, "from_configuration_resend": false, "policy_id": null, "policy_name": null, "host_platform": "%s", "from_setup_experience": false}`,
			iosHost.ID,
			iosHost.DisplayName(),
			iOSApp.Name,
			iOSApp.AdamID,
			installCmdUUID,
			fleet.SoftwareInstalled,
			iosHost.Platform,
		), tok),
		0,
	)

	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", iosHost.ID), nil, http.StatusOK, &hostResp)
	// iOS/iPadOS enrollment sets refetch_requested=true (cleared on DeviceInformation ack);
	// the VPP install path queues its own RefetchApps command via host_mdm_commands and
	// must not touch the host-level flag, so it should still be true here.
	require.True(t, hostResp.Host.RefetchRequested, "RefetchRequested should remain true after VPP install on iDevice (cleared only by DeviceInformation ack)")

	// Now we have a refetch apps command in flight to update the host software inventory
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		var count int
		err := sqlx.GetContext(context.Background(), q, &count, "SELECT COUNT(*) FROM host_mdm_commands WHERE host_id = ?", iosHost.ID)
		require.NoError(t, err)
		require.Equal(t, count, 1)
		return nil
	})

	s.runWorker()
	cmd, err := iosDevice.Idle()
	require.NoError(t, err)
	for cmd != nil {
		var fullCmd micromdm.CommandPayload
		switch cmd.Command.RequestType {
		case "InstalledApplicationList":
			require.NoError(t, plist.Unmarshal(cmd.Raw, &fullCmd))
			require.True(t, strings.HasPrefix(cmd.CommandUUID, fleet.RefetchAppsCommandUUIDPrefix))
			cmd, err = iosDevice.AcknowledgeInstalledApplicationList(
				iosDevice.UUID,
				cmd.CommandUUID,
				[]fleet.Software{
					{
						Name:             "RandomApp",
						BundleIdentifier: "com.example.randomapp",
						Version:          "9.9.9",
						Installed:        false,
					},
					{
						Name:             iOSApp.Name,
						BundleIdentifier: iOSApp.BundleIdentifier,
						Version:          iOSApp.LatestVersion,
						Installed:        true,
					},
				},
			)
			require.NoError(t, err)
		default:
			require.Fail(t, "unexpected MDM command on client", cmd.Command.RequestType)
		}
	}

	// we should also have the installed version, because we update host software inventory on verification
	getHostSw = getHostSoftwareResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/software", iosHost.ID), nil, http.StatusOK, &getHostSw, "available_for_install", "true")
	assert.Len(t, getHostSw.Software, 1)
	assert.Equal(t, iosTitleID, getHostSw.Software[0].ID)
	assert.NotNil(t, getHostSw.Software[0].AppStoreApp)
	assert.Len(t, getHostSw.Software[0].InstalledVersions, 1)
	assert.Equal(t, iOSApp.LatestVersion, getHostSw.Software[0].InstalledVersions[0].Version)

	// ========================================================
	// Test iOS VPP app installation for ipod device
	// ========================================================

	// Trigger install to the iOS device
	installResp = installSoftwareResponse{}
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", ipodHost.ID, iosTitleID), &installSoftwareRequest{},
		http.StatusAccepted, &installResp)

	// Verify pending status
	countResp = countHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &countResp, "software_status", "pending", "fleet_id",
		fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(iosTitleID))
	require.Equal(t, 1, countResp.Count)

	// Before installation, we should have 0 refetch commands
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		var count int
		err := sqlx.GetContext(context.Background(), q, &count, "SELECT COUNT(*) FROM host_mdm_commands WHERE host_id = ? AND command_type = ?", ipodHost.ID, fleet.RefetchAppsCommandUUIDPrefix)
		require.NoError(t, err)
		require.Zero(t, count)
		return nil
	})

	// Simulate successful installation on iOS device
	opts.appInstallTimeout = false
	opts.appInstallVerified = true
	opts.failOnInstall = false
	opts.bundleID = iOSApp.BundleIdentifier
	installCmdUUID = processVPPInstallOnClient(ipodDevice, opts)

	// Verify successful installation
	listResp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listResp, "software_status", "installed", "fleet_id",
		fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(iosTitleID))
	assert.Len(t, listResp.Hosts, 2) // iosHost and ipodHost
	assert.Equal(t, ipodHost.ID, listResp.Hosts[1].ID)

	// Verify activity log entry
	s.lastActivityMatches(
		fleet.ActivityInstalledAppStoreApp{}.ActivityName(),
		withVPPToken(t, fmt.Sprintf(
			`{"version_name": "Default version", "host_id": %d, "host_display_name": "%s", "software_title": "%s", "software_display_name": "", "app_store_id": "%s", "command_uuid": "%s", "status": "%s", "self_service": false, "from_auto_update": false, "from_configuration_resend": false, "policy_id": null, "policy_name": null, "host_platform": "%s", "from_setup_experience": false}`,
			ipodHost.ID,
			ipodHost.DisplayName(),
			iOSApp.Name,
			iOSApp.AdamID,
			installCmdUUID,
			fleet.SoftwareInstalled,
			ipodHost.Platform,
		), tok),
		0,
	)

	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", ipodHost.ID), nil, http.StatusOK, &hostResp)
	// iOS/iPadOS enrollment sets refetch_requested=true (cleared on DeviceInformation ack);
	// the VPP install path queues its own RefetchApps command via host_mdm_commands and
	// must not touch the host-level flag, so it should still be true here.
	require.True(t, hostResp.Host.RefetchRequested, "RefetchRequested should remain true after VPP install on iDevice (cleared only by DeviceInformation ack)")

	// Now we have a refetch apps command in flight to update the host software inventory
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		var count int
		err := sqlx.GetContext(context.Background(), q, &count, "SELECT COUNT(*) FROM host_mdm_commands WHERE host_id = ?", ipodHost.ID)
		require.NoError(t, err)
		require.Equal(t, count, 1)
		return nil
	})

	s.runWorker()
	cmdIpod, err := ipodDevice.Idle()
	require.NoError(t, err)
	for cmdIpod != nil {
		var fullCmd micromdm.CommandPayload
		switch cmdIpod.Command.RequestType {
		case "InstalledApplicationList":
			require.NoError(t, plist.Unmarshal(cmdIpod.Raw, &fullCmd))
			require.True(t, strings.HasPrefix(cmdIpod.CommandUUID, fleet.RefetchAppsCommandUUIDPrefix))
			cmdIpod, err = ipodDevice.AcknowledgeInstalledApplicationList(
				ipodDevice.UUID,
				cmdIpod.CommandUUID,
				[]fleet.Software{
					{
						Name:             "RandomApp",
						BundleIdentifier: "com.example.randomapp",
						Version:          "9.9.9",
						Installed:        false,
					},
					{
						Name:             iOSApp.Name,
						BundleIdentifier: iOSApp.BundleIdentifier,
						Version:          iOSApp.LatestVersion,
						Installed:        true,
					},
				},
			)
			require.NoError(t, err)
		default:
			require.Fail(t, "unexpected MDM command on client", cmdIpod.Command.RequestType)
		}
	}

	// we should also have the installed version, because we update host software inventory on verification
	getHostSw = getHostSoftwareResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/software", ipodHost.ID), nil, http.StatusOK, &getHostSw, "available_for_install", "true")
	assert.Len(t, getHostSw.Software, 1)
	assert.Equal(t, iosTitleID, getHostSw.Software[0].ID)
	assert.NotNil(t, getHostSw.Software[0].AppStoreApp)
	assert.Len(t, getHostSw.Software[0].InstalledVersions, 1)
	assert.Equal(t, iOSApp.LatestVersion, getHostSw.Software[0].InstalledVersions[0].Version)

	// ========================================================
	// Test iOS VPP app self service installation
	// ========================================================

	type SSVPPTestData struct {
		host              *fleet.Host
		app               *fleet.VPPApp
		device            *mdmtest.TestAppleMDMClient
		platform          string
		titleID           uint
		expectedHostCount int
	}
	// Edit iOS app to enable self service
	require.NotZero(t, iosTitleID)
	require.NotZero(t, ipadosTitleID)

	ssVppData := []SSVPPTestData{
		{platform: "ios", titleID: iosTitleID, app: iOSApp, expectedHostCount: 3},          // expectHostCount is from iosHost, ipodHost, and the new ios device
		{platform: "ipados", titleID: ipadosTitleID, app: iPadOSApp, expectedHostCount: 1}, // no ipad has installed an app, so we expect 1 only for this device
	}

	for _, data := range ssVppData {
		// Enroll device, add serial number to fake Apple server, and transfer to team
		data.host, data.device = s.createAppleMobileHostThenEnrollMDM(data.platform)
		s.awaitRunAppleMDMWorkerSchedule()
		s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, data.device.SerialNumber)
		s.Do("POST", "/api/latest/fleet/hosts/transfer",
			&addHostsToTeamRequest{HostIDs: []uint{data.host.ID}, TeamID: &team.ID}, http.StatusOK)

		// Refresh host to get UUID
		data.host, err = s.ds.Host(context.Background(), data.host.ID)
		require.NoError(t, err)

		// self-install a non-existing title
		res := s.DoRawNoAuth("POST", fmt.Sprintf("/api/v1/fleet/device/%s/software/install/%d", data.host.UUID, 999), nil, http.StatusBadRequest)
		errMsg := extractServerErrorText(res.Body)
		require.Contains(t, errMsg, "Software title is not available for install.")

		// self-install an existing title not available for self-install
		res = s.DoRawNoAuth("POST", fmt.Sprintf("/api/v1/fleet/device/%s/software/install/%d", data.host.UUID, data.titleID), nil, http.StatusBadRequest)
		errMsg = extractServerErrorText(res.Body)
		require.Contains(t, errMsg, "Software title is not available through self-service")

		// Enable self-service for vpp app
		updateAppResp := updateAppStoreAppResponse{}
		s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", data.titleID),
			&updateAppStoreAppRequest{TitleID: data.titleID, TeamID: &team.ID, SelfService: ptr.Bool(true)}, http.StatusOK, &updateAppResp)

		// Install self-service app correctly
		s.DoRawNoAuth("POST", fmt.Sprintf("/api/latest/fleet/device/%s/software/install/%d", data.host.UUID, data.titleID), nil, http.StatusAccepted)

		// Verify pending status
		countResp = countHostsResponse{}
		s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &countResp, "software_status", "pending", "fleet_id",
			fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(data.titleID))
		require.Equal(t, 1, countResp.Count)

		// Simulate successful installation on device
		opts := vppInstallOpts{
			appInstallTimeout:  false,
			appInstallVerified: true,
			failOnInstall:      false,
			bundleID:           data.app.BundleIdentifier,
		}
		installCmdUUID = processVPPInstallOnClient(data.device, opts)

		// Verify successful installation
		listResp = listHostsResponse{}
		s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listResp, "software_status", "installed", "fleet_id",
			fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(data.titleID))
		assert.Len(t, listResp.Hosts, data.expectedHostCount)
		assert.Equal(t, data.host.ID, listResp.Hosts[len(listResp.Hosts)-1].ID)

		// Verify activity log entry
		s.lastActivityMatches(
			fleet.ActivityInstalledAppStoreApp{}.ActivityName(),
			withVPPToken(t, fmt.Sprintf(
				`{"version_name": "Default version", "host_id": %d, "host_display_name": "%s", "software_title": "%s", "software_display_name": "", "app_store_id": "%s", "command_uuid": "%s", "status": "%s", "self_service": true, "policy_id": null, "policy_name": null, "host_platform": "%s", "from_setup_experience": false, "from_auto_update": false, "from_configuration_resend": false}`,
				data.host.ID,
				data.host.DisplayName(),
				data.app.Name,
				data.app.AdamID,
				installCmdUUID,
				fleet.SoftwareInstalled,
				data.host.Platform,
			), tok),
			0,
		)
	}
}

// for https://github.com/fleetdm/fleet/issues/31083
func (s *integrationMDMTestSuite) TestVPPAppActivitiesOnCancelInstall() {
	t := s.T()
	s.setSkipWorkerJobs(t)

	var newTeamResp teamResponse
	s.DoJSON("POST", "/api/latest/fleet/fleets", &createTeamRequest{Name: new("Team 1")}, http.StatusOK, &newTeamResp)
	team := newTeamResp.Team

	s.setVPPTokenForTeam(team.ID)

	// Add app 1 and 2 targeting macOS to the team
	app1 := &fleet.VPPApp{
		VPPAppTeam: fleet.VPPAppTeam{
			VPPAppID: fleet.VPPAppID{
				AdamID:   "1",
				Platform: fleet.MacOSPlatform,
			},
		},
		Name:             "App 1",
		BundleIdentifier: "a-1",
		IconURL:          "https://example.com/images/1/512x512.png",
		LatestVersion:    "1.0.0",
	}

	app2 := &fleet.VPPApp{
		VPPAppTeam: fleet.VPPAppTeam{
			VPPAppID: fleet.VPPAppID{
				AdamID:   "2",
				Platform: fleet.MacOSPlatform,
			},
		},
		Name:             "App 2",
		BundleIdentifier: "b-2",
		IconURL:          "https://example.com/images/2/512x512.png",
		LatestVersion:    "2.0.0",
	}

	var addAppResp addAppStoreAppResponse
	s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{TeamID: &team.ID, AppStoreID: app1.AdamID, SelfService: true}, http.StatusOK, &addAppResp)
	s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{TeamID: &team.ID, AppStoreID: app2.AdamID, SelfService: false}, http.StatusOK, &addAppResp)

	// list the software titles to get the title IDs
	var listSw listSoftwareTitlesResponse
	s.DoJSON("GET", "/api/latest/fleet/software/titles", nil, http.StatusOK, &listSw, "fleet_id", fmt.Sprint(team.ID), "available_for_install", "true")
	var app1TitleID, app2TitleID uint
	for _, sw := range listSw.SoftwareTitles {
		require.Len(t, sw.AppStoreApps, 1)
		switch sw.Name {
		case app1.Name:
			app1TitleID = sw.ID
		case app2.Name:
			app2TitleID = sw.ID
		}
	}

	// create a control host that will not be used in the test, should be unaffected
	controlHost, controlDevice := createHostThenEnrollMDM(s.ds, s.server.URL, t)
	setOrbitEnrollment(t, controlHost, s.ds)
	s.awaitRunAppleMDMWorkerSchedule()
	s.runWorker()
	checkInstallFleetdCommandSent(t, controlDevice, true)
	// Add serial number to our fake Apple server
	s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, controlHost.HardwareSerial)
	s.Do("POST", "/api/latest/fleet/hosts/transfer",
		&addHostsToTeamRequest{HostIDs: []uint{controlHost.ID}, TeamID: &team.ID}, http.StatusOK)

	// trigger a VPP app install on the control host, will stay there until the end
	var installResp installSoftwareResponse
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", controlHost.ID, app1TitleID), &installSoftwareRequest{},
		http.StatusAccepted, &installResp)

	// create a host that will receive the VPP install commands AFTER a script execution request
	// (so the VPP installs are not activated when they are cancelled)
	mdmHost, mdmDevice := createHostThenEnrollMDM(s.ds, s.server.URL, t)
	setOrbitEnrollment(t, mdmHost, s.ds)
	s.awaitRunAppleMDMWorkerSchedule()
	s.runWorker()
	checkInstallFleetdCommandSent(t, mdmDevice, true)
	// Add serial number to our fake Apple server
	s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, mdmHost.HardwareSerial)
	s.Do("POST", "/api/latest/fleet/hosts/transfer",
		&addHostsToTeamRequest{HostIDs: []uint{mdmHost.ID}, TeamID: &team.ID}, http.StatusOK)

	// enqueue a script run, so the VPP app installs are pending in the unified
	// queue
	var runResp fleet.RunScriptResponse
	s.DoJSON("POST", "/api/latest/fleet/scripts/run", fleet.HostScriptRequestPayload{HostID: mdmHost.ID, ScriptContents: "echo"}, http.StatusAccepted, &runResp)

	// trigger install of both apps on the host
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", mdmHost.ID, app1TitleID), &installSoftwareRequest{},
		http.StatusAccepted, &installResp)
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", mdmHost.ID, app2TitleID), &installSoftwareRequest{},
		http.StatusAccepted, &installResp)

	// confirm the state of this host's upcoming activities
	var listResp listHostUpcomingActivitiesResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/activities/upcoming", mdmHost.ID), nil, http.StatusOK, &listResp)
	require.Len(t, listResp.Activities, 3)
	require.Equal(t, fleet.ActivityTypeRanScript{}.ActivityName(), listResp.Activities[0].Type)
	require.Equal(t, fleet.ActivityInstalledAppStoreApp{}.ActivityName(), listResp.Activities[1].Type)
	require.Contains(t, string(*listResp.Activities[1].Details), fmt.Sprintf(`"app_store_id": %q`, app1.AdamID))
	require.Equal(t, fleet.ActivityInstalledAppStoreApp{}.ActivityName(), listResp.Activities[2].Type)
	require.Contains(t, string(*listResp.Activities[2].Details), fmt.Sprintf(`"app_store_id": %q`, app2.AdamID))

	// listing the host's software shows them as pending install
	var getHostSw getHostSoftwareResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/software", mdmHost.ID), nil, http.StatusOK, &getHostSw, "available_for_install", "true")
	require.Len(t, getHostSw.Software, 2)
	require.NotNil(t, getHostSw.Software[0].Status)
	require.Equal(t, fleet.SoftwareInstallPending, *getHostSw.Software[0].Status)
	require.NotNil(t, getHostSw.Software[0].AppStoreApp)
	require.Equal(t, app1.AdamID, getHostSw.Software[0].AppStoreApp.AppStoreID)
	require.NotNil(t, getHostSw.Software[1].Status)
	require.Equal(t, fleet.SoftwareInstallPending, *getHostSw.Software[1].Status)
	require.NotNil(t, getHostSw.Software[1].AppStoreApp)
	require.Equal(t, app2.AdamID, getHostSw.Software[1].AppStoreApp.AppStoreID)

	// turn off MDM for the host
	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d/mdm", mdmHost.ID), nil, http.StatusNoContent)
	s.lastActivityOfTypeMatches(fleet.ActivityTypeMDMUnenrolled{}.ActivityName(), fmt.Sprintf(`{"host_id": %d, "enrollment_id": null, "host_display_name":%q, "host_serial":%q, "installed_from_dep":false, "platform": "darwin"}`, mdmHost.ID, mdmHost.DisplayName(), mdmHost.HardwareSerial), 0)

	// upcoming activities now have only the script
	listResp = listHostUpcomingActivitiesResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/activities/upcoming", mdmHost.ID), nil, http.StatusOK, &listResp)
	require.Len(t, listResp.Activities, 1)
	require.Equal(t, fleet.ActivityTypeRanScript{}.ActivityName(), listResp.Activities[0].Type)

	// host's past activities do not have the VPP apps cancellation because those app installs
	// were not activated
	var listPastResp listActivitiesResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/activities", mdmHost.ID), nil, http.StatusOK, &listPastResp)
	require.GreaterOrEqual(t, len(listPastResp.Activities), 0)

	// listing the host's software available for install shows none as MDM is now disabled
	// and no failure was recorded for the attempts (because the apps were not activated)
	getHostSw = getHostSoftwareResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/software", mdmHost.ID), nil, http.StatusOK, &getHostSw, "available_for_install", "true")
	require.Len(t, getHostSw.Software, 0)

	// create another host that will receive the VPP install commands without any
	// other activity in front (so the first VPP install will be activated when
	// they are cancelled)
	mdmHost2, mdmDevice2 := createHostThenEnrollMDM(s.ds, s.server.URL, t)
	setOrbitEnrollment(t, mdmHost2, s.ds)
	s.awaitRunAppleMDMWorkerSchedule()
	s.runWorker()
	checkInstallFleetdCommandSent(t, mdmDevice2, true)
	// Add serial number to our fake Apple server
	s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, mdmHost2.HardwareSerial)
	s.Do("POST", "/api/latest/fleet/hosts/transfer",
		&addHostsToTeamRequest{HostIDs: []uint{mdmHost2.ID}, TeamID: &team.ID}, http.StatusOK)

	// trigger install of both apps on the host
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", mdmHost2.ID, app1TitleID), &installSoftwareRequest{},
		http.StatusAccepted, &installResp)
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", mdmHost2.ID, app2TitleID), &installSoftwareRequest{},
		http.StatusAccepted, &installResp)

	// confirm the state of this host's upcoming activities
	listResp = listHostUpcomingActivitiesResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/activities/upcoming", mdmHost2.ID), nil, http.StatusOK, &listResp)
	require.Len(t, listResp.Activities, 2)
	require.Equal(t, fleet.ActivityInstalledAppStoreApp{}.ActivityName(), listResp.Activities[0].Type)
	require.Contains(t, string(*listResp.Activities[0].Details), fmt.Sprintf(`"app_store_id": %q`, app1.AdamID))
	require.Equal(t, fleet.ActivityInstalledAppStoreApp{}.ActivityName(), listResp.Activities[1].Type)
	require.Contains(t, string(*listResp.Activities[1].Details), fmt.Sprintf(`"app_store_id": %q`, app2.AdamID))

	// listing the host's software shows them as pending install
	getHostSw = getHostSoftwareResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/software", mdmHost2.ID), nil, http.StatusOK, &getHostSw, "available_for_install", "true")
	require.Len(t, getHostSw.Software, 2)
	require.NotNil(t, getHostSw.Software[0].Status)
	require.Equal(t, fleet.SoftwareInstallPending, *getHostSw.Software[0].Status)
	require.NotNil(t, getHostSw.Software[0].AppStoreApp)
	require.Equal(t, app1.AdamID, getHostSw.Software[0].AppStoreApp.AppStoreID)
	require.NotNil(t, getHostSw.Software[1].Status)
	require.Equal(t, fleet.SoftwareInstallPending, *getHostSw.Software[1].Status)
	require.NotNil(t, getHostSw.Software[1].AppStoreApp)
	require.Equal(t, app2.AdamID, getHostSw.Software[1].AppStoreApp.AppStoreID)

	// turn off MDM for the host
	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d/mdm", mdmHost2.ID), nil, http.StatusNoContent)
	s.lastActivityOfTypeMatches(fleet.ActivityTypeMDMUnenrolled{}.ActivityName(), fmt.Sprintf(`{"host_id": %d, "enrollment_id": null, "host_display_name":%q, "host_serial":%q, "installed_from_dep":false, "platform": "darwin"}`, mdmHost2.ID, mdmHost2.DisplayName(), mdmHost2.HardwareSerial), 0)

	// upcoming activities are now empty
	listResp = listHostUpcomingActivitiesResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/activities/upcoming", mdmHost2.ID), nil, http.StatusOK, &listResp)
	require.Len(t, listResp.Activities, 0)

	// host's past activities should have mdm_unenrolled at the head (emitted last in the unenroll
	// flow, descending order) followed by the first VPP app cancellation because it was activated.
	listPastResp = listActivitiesResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/activities", mdmHost2.ID), nil, http.StatusOK, &listPastResp)
	require.GreaterOrEqual(t, len(listPastResp.Activities), 2)
	// mdm_unenrolled is emitted last in the unenroll flow, so it heads the (descending) feed.
	require.Equal(t, fleet.ActivityTypeMDMUnenrolled{}.ActivityName(), listPastResp.Activities[0].Type)
	// Only the first VPP app was activated, so exactly one installed_app_store_app cancellation
	// should appear (the second app was never activated). Filter by type, since the feed also
	// includes the host's mdm_enrolled activity.
	appStoreType := fleet.ActivityInstalledAppStoreApp{}.ActivityName()
	var appStoreActs []*fleet.Activity
	for _, act := range listPastResp.Activities {
		if act.Type == appStoreType {
			appStoreActs = append(appStoreActs, act)
		}
	}
	require.Len(t, appStoreActs, 1)
	require.Contains(t, string(*appStoreActs[0].Details), fmt.Sprintf(`"app_store_id": %q`, app1.AdamID))
	require.Contains(t, string(*appStoreActs[0].Details), `"status": "failed_install"`)

	// listing the host's software available for install shows the cancelled app as failed
	getHostSw = getHostSoftwareResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/software", mdmHost2.ID), nil, http.StatusOK, &getHostSw, "available_for_install", "true")
	require.Len(t, getHostSw.Software, 1)
	require.NotNil(t, getHostSw.Software[0].Status)
	require.Equal(t, fleet.SoftwareInstallFailed, *getHostSw.Software[0].Status)
	require.NotNil(t, getHostSw.Software[0].AppStoreApp)
	require.Equal(t, app1.AdamID, getHostSw.Software[0].AppStoreApp.AppStoreID)

	// upcoming activities on the control host are unaffected
	listResp = listHostUpcomingActivitiesResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/activities/upcoming", controlHost.ID), nil, http.StatusOK, &listResp)
	require.Len(t, listResp.Activities, 1)
	require.Equal(t, fleet.ActivityInstalledAppStoreApp{}.ActivityName(), listResp.Activities[0].Type)
	require.Contains(t, string(*listResp.Activities[0].Details), fmt.Sprintf(`"app_store_id": %q`, app1.AdamID))
}

// for https://github.com/fleetdm/fleet/issues/32082
func (s *integrationMDMTestSuite) TestSoftwareTitleVPPAppSoftwarePackageConflict() {
	t := s.T()
	s.setSkipWorkerJobs(t)

	s.registerResetVPPProxyData(t)

	s.appleVPPProxySrvData = map[string]string{
		"1": `{"id": "1", "attributes": {"name": "DummyApp", "platformAttributes": {"osx": {"bundleId": "com.example.dummy", "artwork": {"url": "https://example.com/images/1/{w}x{h}.{f}"}, "latestVersionInfo": {"versionDisplay": "1.0.0"}}}, "deviceFamilies": ["mac"]}}`,
		"2": `{"id": "2", "attributes": {"name": "NoVersion", "platformAttributes": {"osx": {"bundleId": "com.example.noversion", "artwork": {"url": "https://example.com/images/2/{w}x{h}.{f}"}, "latestVersionInfo": {"versionDisplay": "2.0.0"}}}, "deviceFamilies": ["mac"]}}`,
	}

	var newTeamResp teamResponse
	s.DoJSON("POST", "/api/latest/fleet/fleets", &createTeamRequest{Name: new("Team 1")}, http.StatusOK, &newTeamResp)
	team := newTeamResp.Team

	s.setVPPTokenForTeam(team.ID)

	// Add VPP app 1 with bundle ID com.example.dummy (conflicts with DummyApp below)
	vppApp1 := &fleet.VPPApp{
		VPPAppTeam: fleet.VPPAppTeam{
			VPPAppID: fleet.VPPAppID{
				AdamID:   "1",
				Platform: fleet.MacOSPlatform,
			},
		},
	}

	var addAppResp addAppStoreAppResponse
	s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{TeamID: &team.ID, AppStoreID: vppApp1.AdamID, SelfService: true}, http.StatusOK, &addAppResp)

	// add the NoVersion installer with bundle id com.example.noversion (conflicts with VPP app 2 below)
	pkgNoVersion := &fleet.UploadSoftwareInstallerPayload{
		Filename: "no_version.pkg",
		Title:    "NoVersion",
		TeamID:   &team.ID,
	}
	s.uploadSoftwareInstaller(t, pkgNoVersion, http.StatusOK, "")

	// the Dummy installer has bundle id com.example.dummy, it should fail with a
	// conflict with VPP app 1
	pkgDummy := &fleet.UploadSoftwareInstallerPayload{
		Filename: "dummy_installer.pkg",
		Title:    "DummyApp",
		TeamID:   &team.ID,
	}
	s.uploadSoftwareInstaller(t, pkgDummy, http.StatusConflict, "DummyApp already has an Apple App Store (VPP) on the Team 1 fleet.")

	// Add VPP app 2 with bundle ID com.example.noversion (conflicts with NoVersion)
	vppApp2 := &fleet.VPPApp{
		VPPAppTeam: fleet.VPPAppTeam{
			VPPAppID: fleet.VPPAppID{
				AdamID:   "2",
				Platform: fleet.MacOSPlatform,
			},
		},
	}

	res := s.Do("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{TeamID: &team.ID, AppStoreID: vppApp2.AdamID, SelfService: true}, http.StatusConflict)
	txt := extractServerErrorText(res.Body)
	require.Contains(t, txt, "NoVersion already has an installer available for the Team 1 fleet.")

	// --- test with batch-set (gitops) ---

	// start the HTTP server to serve package installers
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/no_version.pkg":
			http.ServeFile(w, r, filepath.Join("testdata", "software-installers", "no_version.pkg"))
		case "/dummy_installer.pkg":
			http.ServeFile(w, r, filepath.Join("testdata", "software-installers", "dummy_installer.pkg"))
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
	}))
	t.Cleanup(srv.Close)

	// try to set DummyApp and NoVersion installers, but DummyApp conflicts with VPP app 1
	var batchResponse batchSetSoftwareInstallersResponse
	s.DoJSON("POST", "/api/latest/fleet/software/batch", batchSetSoftwareInstallersRequest{
		Software: []*fleet.SoftwareInstallerPayload{
			{URL: srv.URL + "/no_version.pkg", SHA256: "4ba383be20c1020e416958ab10e3b472a4d5532a8cd94ed720d495a9c81958fe"},
			{URL: srv.URL + "/dummy_installer.pkg", SHA256: "7f679541ccfdb56094ca76117fd7cf75071c9d8f43bfd2a6c0871077734ca7c8"},
		},
	}, http.StatusAccepted, &batchResponse, "fleet_name", team.Name)
	batchResp := waitBatchSetSoftwareInstallers(t, &s.withServer, team.Name, batchResponse.RequestUUID)
	require.Equal(t, fleet.BatchSetSoftwareInstallersStatusFailed, batchResp.Status)
	require.Contains(t, batchResp.Message, "DummyApp already has an installer available for the Team 1 fleet.")

	// batch-set the VPP apps, including one in conflict
	res = s.Do("POST", "/api/latest/fleet/software/app_store_apps/batch", batchAssociateAppStoreAppsRequest{Apps: []fleet.VPPBatchPayload{
		{AppStoreID: "1"},
		{AppStoreID: "2"},
	}}, http.StatusConflict, "fleet_name", team.Name)
	txt = extractServerErrorText(res.Body)
	require.Contains(t, txt, "NoVersion already has an installer available for the Team 1 fleet.")

	// listing software available to install only lists the dummy app and noversion installer
	var listSw listSoftwareTitlesResponse
	s.DoJSON("GET", "/api/latest/fleet/software/titles", nil, http.StatusOK, &listSw, "fleet_id", fmt.Sprint(team.ID), "available_for_install", "true")
	require.Len(t, listSw.SoftwareTitles, 2)
	require.Equal(t, "DummyApp", listSw.SoftwareTitles[0].Name)
	require.Len(t, listSw.SoftwareTitles[0].AppStoreApps, 1)
	require.Equal(t, "1", listSw.SoftwareTitles[0].AppStoreApps[0].AppStoreID)
	require.Equal(t, "NoVersion", listSw.SoftwareTitles[1].Name)
	require.NotEmpty(t, listSw.SoftwareTitles[1].Packages)
	require.Equal(t, "no_version.pkg", listSw.SoftwareTitles[1].Packages[0].Name)

	// a different team can batch-add the two installers without conflict
	newTeamResp = teamResponse{}
	s.DoJSON("POST", "/api/latest/fleet/fleets", &createTeamRequest{Name: new("Team 2")}, http.StatusOK, &newTeamResp)
	team2 := newTeamResp.Team

	batchResponse = batchSetSoftwareInstallersResponse{}
	s.DoJSON("POST", "/api/latest/fleet/software/batch", batchSetSoftwareInstallersRequest{
		Software: []*fleet.SoftwareInstallerPayload{
			{URL: srv.URL + "/no_version.pkg", SHA256: "4ba383be20c1020e416958ab10e3b472a4d5532a8cd94ed720d495a9c81958fe"},
			{URL: srv.URL + "/dummy_installer.pkg", SHA256: "7f679541ccfdb56094ca76117fd7cf75071c9d8f43bfd2a6c0871077734ca7c8"},
		},
	}, http.StatusAccepted, &batchResponse, "fleet_name", team2.Name)
	batchResp = waitBatchSetSoftwareInstallers(t, &s.withServer, team2.Name, batchResponse.RequestUUID)
	require.Equal(t, fleet.BatchSetSoftwareInstallersStatusCompleted, batchResp.Status)
	require.Empty(t, batchResp.Message)
	require.Len(t, batchResp.Packages, 2)

	listSw = listSoftwareTitlesResponse{}
	s.DoJSON("GET", "/api/latest/fleet/software/titles", nil, http.StatusOK, &listSw, "fleet_id", fmt.Sprint(team2.ID), "available_for_install", "true")
	require.Len(t, listSw.SoftwareTitles, 2)
	// both are software packages
	require.Equal(t, "DummyApp", listSw.SoftwareTitles[0].Name)
	require.NotEmpty(t, listSw.SoftwareTitles[0].Packages)
	require.Equal(t, "dummy_installer.pkg", listSw.SoftwareTitles[0].Packages[0].Name)
	require.Equal(t, "NoVersion", listSw.SoftwareTitles[1].Name)
	require.NotEmpty(t, listSw.SoftwareTitles[1].Packages)
	require.Equal(t, "no_version.pkg", listSw.SoftwareTitles[1].Packages[0].Name)

	// a different team can batch-add the two VPP apps without conflict
	newTeamResp = teamResponse{}
	s.DoJSON("POST", "/api/latest/fleet/fleets", &createTeamRequest{Name: new("Team 3")}, http.StatusOK, &newTeamResp)
	team3 := newTeamResp.Team

	var tokenResp getVPPTokensResponse
	s.DoJSON("GET", "/api/latest/fleet/vpp_tokens", &getVPPTokensRequest{}, http.StatusOK, &tokenResp)
	var resPatchVPP patchVPPTokensTeamsResponse
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/vpp_tokens/%d/fleets", tokenResp.Tokens[0].ID), patchVPPTokensTeamsRequest{TeamIDs: []uint{team.ID, team3.ID}}, http.StatusOK, &resPatchVPP)

	var batchAppResp batchAssociateAppStoreAppsResponse
	s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps/batch", batchAssociateAppStoreAppsRequest{Apps: []fleet.VPPBatchPayload{
		{AppStoreID: "1"},
		{AppStoreID: "2"},
	}}, http.StatusOK, &batchAppResp, "fleet_name", team3.Name)
	require.Len(t, batchAppResp.Apps, 2)

	listSw = listSoftwareTitlesResponse{}
	s.DoJSON("GET", "/api/latest/fleet/software/titles", nil, http.StatusOK, &listSw, "fleet_id", fmt.Sprint(team3.ID), "available_for_install", "true")
	require.Len(t, listSw.SoftwareTitles, 2)
	// both are VPP apps
	require.Equal(t, "DummyApp", listSw.SoftwareTitles[0].Name)
	require.Len(t, listSw.SoftwareTitles[0].AppStoreApps, 1)
	require.Equal(t, "1", listSw.SoftwareTitles[0].AppStoreApps[0].AppStoreID)
	require.Equal(t, "NoVersion", listSw.SoftwareTitles[1].Name)
	require.Len(t, listSw.SoftwareTitles[1].AppStoreApps, 1)
	require.Equal(t, "2", listSw.SoftwareTitles[1].AppStoreApps[0].AppStoreID)
}

func (s *integrationMDMTestSuite) TestInHouseAppInstall() {
	t := s.T()
	s.setSkipWorkerJobs(t)
	ctx := context.Background()

	// Enroll iPhone
	iosHost, iosDevice := s.createAppleMobileHostThenEnrollMDM("ios")
	s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, iosDevice.SerialNumber)
	s.awaitRunAppleMDMWorkerSchedule()

	// Create a label
	clr := fleet.CreateLabelResponse{}
	s.DoJSON("POST", "/api/latest/fleet/labels", fleet.CreateLabelRequest{
		LabelPayload: fleet.LabelPayload{
			Name:    "foo",
			HostIDs: []uint{iosHost.ID},
		},
	}, http.StatusOK, &clr)

	// Upload in-house app for iOS, with the label as "exclude any"
	s.uploadSoftwareInstaller(t, &fleet.UploadSoftwareInstallerPayload{Filename: "ipa_test.ipa", LabelsExcludeAny: []string{"foo"}}, http.StatusOK, "")

	// Get title ID
	var titleID uint
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &titleID, "SELECT title_id FROM in_house_apps WHERE filename = 'ipa_test.ipa'")
	})

	var resp listSoftwareTitlesResponse
	s.DoJSON("GET", "/api/latest/fleet/software/titles", listSoftwareTitlesRequest{}, http.StatusOK, &resp, "fleet_id", "0")

	assert.Len(t, resp.SoftwareTitles, 2)
	assert.Equal(t, "ipa_test", resp.SoftwareTitles[0].Name)
	titleID = resp.SoftwareTitles[0].ID

	// Attempt installation on non-scoped app, should fail
	var installResp installSoftwareResponse
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install",
		iosHost.ID, titleID), nil, http.StatusBadRequest, &installResp)

	// Update label to be include any, install should succeed
	s.updateSoftwareInstaller(t, &fleet.UpdateSoftwareInstallerPayload{TitleID: titleID, Filename: "ipa_test.ipa", LabelsIncludeAny: []string{"foo"}}, http.StatusOK, "")

	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install",
		iosHost.ID, titleID), nil, http.StatusAccepted, &installResp)

	var installCmdUUID string
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &installCmdUUID, "SELECT command_uuid FROM host_in_house_software_installs WHERE host_id = ?", iosHost.ID)
	})
	require.NotEmpty(t, installCmdUUID)

	var listResp listHostUpcomingActivitiesResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/activities/upcoming", iosHost.ID), nil, http.StatusOK, &listResp)
	require.Len(t, listResp.Activities, 1)
	require.Equal(t, fleet.ActivityTypeInstalledSoftware{}.ActivityName(), listResp.Activities[0].Type)

	// Process the InstallApplication command
	s.runWorker()
	cmd, err := iosDevice.Idle()
	require.NoError(t, err)

	for cmd != nil {
		var fullCmd micromdm.CommandPayload
		switch cmd.Command.RequestType {
		case "InstallApplication":
			require.NoError(t, plist.Unmarshal(cmd.Raw, &fullCmd))
			assert.Equal(t, installCmdUUID, cmd.CommandUUID)

			expectedManifestURL := regexp.MustCompile(fmt.Sprintf(
				`%s/api/latest/fleet/software/titles/%d/in_house_app/manifest/[a-f0-9-]{36}`,
				regexp.QuoteMeta(s.server.URL), titleID,
			))
			assert.Regexp(t, expectedManifestURL, string(cmd.Raw))

			cmd, err = iosDevice.Acknowledge(cmd.CommandUUID)
			require.NoError(t, err)

		default:
			require.Fail(t, "unexpected MDM command on client", cmd.Command.RequestType)
		}
	}

	// Install verification command should be sent

	// Simulate a verification command not finding the app (maybe it takes a little while to install)
	s.runWorker()
	cmd, err = iosDevice.Idle()
	var cmd1 string
	require.NoError(t, err)
	assert.NotNil(t, cmd)
	for cmd != nil {
		var fullCmd micromdm.CommandPayload
		switch cmd.Command.RequestType {
		case "InstalledApplicationList":
			require.NoError(t, plist.Unmarshal(cmd.Raw, &fullCmd))
			cmd1 = cmd.CommandUUID
			require.Contains(t, cmd.CommandUUID, fleet.VerifySoftwareInstallVPPPrefix)
			cmd, err = iosDevice.AcknowledgeInstalledApplicationList(
				iosDevice.UUID,
				cmd.CommandUUID,
				[]fleet.Software{},
			)
			require.NoError(t, err)
		default:
			require.Fail(t, "unexpected MDM command on client", cmd.Command.RequestType)
		}
	}

	s.runWorkerWithVPPVerifyJobsDue()

	cmd, err = iosDevice.Idle()
	require.NoError(t, err)
	assert.NotNil(t, cmd)
	var verificationCmdUUID string
	for cmd != nil {
		var fullCmd micromdm.CommandPayload
		switch cmd.Command.RequestType {
		case "InstalledApplicationList":
			require.NoError(t, plist.Unmarshal(cmd.Raw, &fullCmd))
			assert.NotEqual(t, cmd1, cmd.CommandUUID)
			verificationCmdUUID = cmd.CommandUUID
			require.Contains(t, cmd.CommandUUID, fleet.VerifySoftwareInstallVPPPrefix)
			cmd, err = iosDevice.AcknowledgeInstalledApplicationList(
				iosDevice.UUID,
				cmd.CommandUUID,
				[]fleet.Software{
					{
						Name:             "test",
						BundleIdentifier: "com.ipa-test.ipa-test",
						Version:          "1.0",
						Installed:        true,
					},
				},
			)
			require.NoError(t, err)
		default:
			require.Fail(t, "unexpected MDM command on client", cmd.Command.RequestType)
		}
	}

	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		var install struct {
			CommandUUID         string     `db:"command_uuid"`
			VerificationCmdUUID string     `db:"verification_command_uuid"`
			VerificationAt      *time.Time `db:"verification_at"`
		}
		err = sqlx.GetContext(
			context.Background(),
			q,
			&install,
			"SELECT command_uuid, verification_command_uuid, verification_at FROM host_in_house_software_installs WHERE host_id = ?",
			iosHost.ID,
		)
		require.NoError(t, err)
		assert.Equal(t, installCmdUUID, install.CommandUUID)
		assert.Equal(t, verificationCmdUUID, install.VerificationCmdUUID)
		assert.NotNil(t, install.VerificationAt)

		return nil
	})

	// Get title and software package details
	var st getSoftwareTitleResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/software/titles/%d", titleID),
		nil, http.StatusOK, &st, "fleet_id", "0")

	require.Equal(t, "ipa_test", st.SoftwareTitle.Name)
	require.Len(t, st.SoftwareTitle.Packages, 1)
	require.Equal(t, "ipa_test.ipa", st.SoftwareTitle.Packages[0].Name)
	require.Equal(t, "ios", st.SoftwareTitle.Packages[0].Platform)
	require.WithinDuration(t, time.Now(), st.SoftwareTitle.Packages[0].UploadedAt, time.Hour)
}

func (s *integrationMDMTestSuite) TestInHouseAppInstallVerificationPushFailure() {
	t := s.T()
	s.setSkipWorkerJobs(t)
	ctx := t.Context()

	iosHost, iosDevice := s.createAppleMobileHostThenEnrollMDM("ios")
	s.awaitRunAppleMDMWorkerSchedule()

	s.uploadSoftwareInstaller(t, &fleet.UploadSoftwareInstallerPayload{Filename: "ipa_test.ipa"}, http.StatusOK, "")
	var titleID uint
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &titleID, "SELECT title_id FROM in_house_apps WHERE filename = 'ipa_test.ipa' AND global_or_team_id = 0")
	})
	s.Do("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", iosHost.ID, titleID), nil, http.StatusAccepted)

	s.runWorker()
	cmd, err := iosDevice.Idle()
	require.NoError(t, err)
	require.NotNil(t, cmd)
	require.Equal(t, "InstallApplication", cmd.Command.RequestType)

	// From here on every push fails, but commands are still queued for the device's next check-in.
	origPush := s.pushProvider.PushFunc
	t.Cleanup(func() { s.pushProvider.PushFunc = origPush })
	s.pushProvider.PushFunc = func(_ context.Context, pushes []*mdm.Push) (map[string]*push.Response, error) {
		res := make(map[string]*push.Response, len(pushes))
		for _, p := range pushes {
			res[p.Token.String()] = &push.Response{Id: uuid.New().String(), Err: errors.New("APNS delivery failed")}
		}
		return res, nil
	}

	countJobs := func() int {
		var n int
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &n, "SELECT COUNT(*) FROM jobs WHERE name = ? AND args->>'$.host_uuid' = ?",
				worker.AppleSoftwareJobName, iosHost.UUID)
		})
		return n
	}
	// answerAll replies to every pending command as a device that hasn't installed the app yet
	answerAll := func(cmd *mdm.Command) (lastVerifyUUID string, verifyCmds int) {
		for cmd != nil {
			require.Equal(t, "InstalledApplicationList", cmd.Command.RequestType)
			require.True(t, strings.HasPrefix(cmd.CommandUUID, fleet.VerifySoftwareInstallVPPPrefix))
			lastVerifyUUID = cmd.CommandUUID
			verifyCmds++
			cmd, err = iosDevice.AcknowledgeInstalledApplicationList(iosDevice.UUID, cmd.CommandUUID, []fleet.Software{})
			require.NoError(t, err)
		}
		return lastVerifyUUID, verifyCmds
	}

	// The install ack sends the first verification command.
	cmd, err = iosDevice.Acknowledge(cmd.CommandUUID)
	require.NoError(t, err)
	require.Nil(t, cmd)
	cmd, err = iosDevice.Idle()
	require.NoError(t, err)
	lastVerifyUUID, verifyCmds := answerAll(cmd)
	require.Equal(t, 1, verifyCmds)

	// Each cycle is one minute: the worker cron runs once, then the device checks in.
	runWorkerAfterOneMinute := func() {
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, "UPDATE jobs SET not_before = not_before - INTERVAL 1 MINUTE WHERE state = ?", fleet.JobStateQueued)
			return err
		})
		require.NoError(t, s.worker.ProcessJobs(ctx))
	}
	var cmdsPerCycle, jobsPerCycle []int
	for range 6 {
		jobsBefore := countJobs()
		runWorkerAfterOneMinute()
		cmd, err = iosDevice.Idle()
		require.NoError(t, err)
		lastVerifyUUID, verifyCmds = answerAll(cmd)
		cmdsPerCycle = append(cmdsPerCycle, verifyCmds)
		jobsPerCycle = append(jobsPerCycle, countJobs()-jobsBefore)
	}
	assert.Equal(t, []int{1, 1, 1, 1, 1, 1}, cmdsPerCycle, "verification commands per cycle")
	assert.Equal(t, []int{1, 1, 1, 1, 1, 1}, jobsPerCycle, "apple_software jobs queued per cycle")

	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		var verifyUUID *string
		if err := sqlx.GetContext(ctx, q, &verifyUUID,
			"SELECT verification_command_uuid FROM host_in_house_software_installs WHERE host_id = ?", iosHost.ID); err != nil {
			return err
		}
		assert.Equal(t, lastVerifyUUID, ptr.ValOrZero(verifyUUID))

		var retriedJobs int
		if err := sqlx.GetContext(ctx, q, &retriedJobs,
			"SELECT COUNT(*) FROM jobs WHERE name = ? AND args->>'$.host_uuid' = ? AND (retries > 0 OR state = ?)",
			worker.AppleSoftwareJobName, iosHost.UUID, fleet.JobStateFailure); err != nil {
			return err
		}
		assert.Zero(t, retriedJobs)
		return nil
	})
	pending, err := s.ds.IsHostPendingMDMInstallVerification(ctx, iosHost.UUID)
	require.NoError(t, err)
	require.True(t, pending)

	// The device reports the app installed while pushes still fail; verification releases the host.
	runWorkerAfterOneMinute()
	cmd, err = iosDevice.Idle()
	require.NoError(t, err)
	require.NotNil(t, cmd)
	require.True(t, strings.HasPrefix(cmd.CommandUUID, fleet.VerifySoftwareInstallVPPPrefix))
	_, err = iosDevice.AcknowledgeInstalledApplicationList(iosDevice.UUID, cmd.CommandUUID, []fleet.Software{
		{Name: "test", BundleIdentifier: "com.ipa-test.ipa-test", Version: "1.0", Installed: true},
	})
	require.NoError(t, err)

	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		var verifiedAt *time.Time
		if err := sqlx.GetContext(ctx, q, &verifiedAt,
			"SELECT verification_at FROM host_in_house_software_installs WHERE host_id = ?", iosHost.ID); err != nil {
			return err
		}
		assert.NotNil(t, verifiedAt)
		return nil
	})
	pending, err = s.ds.IsHostPendingMDMInstallVerification(ctx, iosHost.UUID)
	require.NoError(t, err)
	require.False(t, pending)
}

func (s *integrationMDMTestSuite) TestVPPInstallAckedDuringVerifyBackoff() {
	t := s.T()
	s.setSkipWorkerJobs(t)
	ctx := t.Context()

	s.registerResetVPPProxyData(t)
	originalAssets := s.appleVPPConfigSrvConfig.Assets
	t.Cleanup(func() { s.appleVPPConfigSrvConfig.Assets = originalAssets })
	s.appleVPPProxySrvData = map[string]string{}
	for _, id := range []string{"200", "201", "202"} {
		s.appleVPPProxySrvData[id] = fmt.Sprintf(`{"id": "%[1]s", "attributes": {"name": "App %[1]s", "platformAttributes": {"ios": {"bundleId": "com.example.app%[1]s", "artwork": {"url": "https://example.com/images/%[1]s/{w}x{h}.{f}"}, "latestVersionInfo": {"versionDisplay": "1.0.0"}}}, "deviceFamilies": ["iphone"]}}`, id)
		s.appleVPPConfigSrvConfig.Assets = append(s.appleVPPConfigSrvConfig.Assets,
			vpp.Asset{AdamID: id, PricingParam: "STDQ", AvailableCount: 10})
	}

	var newTeamResp teamResponse
	s.DoJSON("POST", "/api/latest/fleet/fleets", &createTeamRequest{Name: new(t.Name())}, http.StatusOK, &newTeamResp)
	team := newTeamResp.Team
	s.setVPPTokenForTeam(team.ID)

	titleIDs := map[string]uint{}
	for _, id := range []string{"200", "201", "202"} {
		var addAppResp addAppStoreAppResponse
		s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps",
			&addAppStoreAppRequest{TeamID: &team.ID, AppStoreID: id, Platform: fleet.IOSPlatform}, http.StatusOK, &addAppResp)
		titleIDs[id] = addAppResp.TitleID
	}

	host, device := s.createAppleMobileHostThenEnrollMDM("ios")
	otherHost, otherDevice := s.createAppleMobileHostThenEnrollMDM("ios")
	s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers,
		device.SerialNumber, otherDevice.SerialNumber)
	s.awaitRunAppleMDMWorkerSchedule()
	s.Do("POST", "/api/latest/fleet/hosts/transfer",
		&addHostsToTeamRequest{HostIDs: []uint{host.ID, otherHost.ID}, TeamID: &team.ID}, http.StatusOK)

	installCmdUUID := func(h *fleet.Host, adamID string) string {
		var cmdUUID string
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &cmdUUID, `SELECT ua.execution_id FROM upcoming_activities ua
				JOIN vpp_app_upcoming_activities vaua ON vaua.upcoming_activity_id = ua.id
				WHERE ua.host_id = ? AND vaua.adam_id = ?`, h.ID, adamID)
		})
		require.NotEmpty(t, cmdUUID)
		return cmdUUID
	}
	queuedVerifyJob := func(h *fleet.Host) fleet.Job {
		var jobs []fleet.Job
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &jobs,
				"SELECT id, name, state, not_before FROM jobs WHERE name = ? AND state = ? AND args->>'$.host_uuid' = ?",
				worker.AppleSoftwareJobName, fleet.JobStateQueued, h.UUID)
		})
		require.Len(t, jobs, 1)
		return jobs[0]
	}
	checkInUntilIdle := func(d *mdmtest.TestAppleMDMClient, deferred map[string]bool, reportedInstalled ...string) (verifyCmds []string) {
		for answered := true; answered; {
			answered = false
			cmd, err := d.Idle()
			require.NoError(t, err)
			for cmd != nil {
				switch {
				case cmd.Command.RequestType == "InstallApplication" && deferred[cmd.CommandUUID]:
					cmd, err = d.NotNow(cmd.CommandUUID)
					require.NoError(t, err)
					continue
				case cmd.Command.RequestType == "InstallApplication":
					cmd, err = d.Acknowledge(cmd.CommandUUID)
				case cmd.Command.RequestType == "InstalledApplicationList":
					if strings.HasPrefix(cmd.CommandUUID, fleet.VerifySoftwareInstallVPPPrefix) {
						verifyCmds = append(verifyCmds, cmd.CommandUUID)
					}
					var apps []fleet.Software
					for _, id := range reportedInstalled {
						apps = append(apps, fleet.Software{
							Name: "App " + id, BundleIdentifier: "com.example.app" + id, Version: "1.0.0", Installed: true,
						})
					}
					cmd, err = d.AcknowledgeInstalledApplicationList(d.UUID, cmd.CommandUUID, apps)
				default:
					require.Fail(t, "unexpected MDM command", cmd.Command.RequestType)
				}
				require.NoError(t, err)
				answered = true
			}
		}
		return verifyCmds
	}

	s.Do("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", otherHost.ID, titleIDs["200"]),
		&installSoftwareRequest{}, http.StatusAccepted)
	s.runWorker()
	require.Len(t, checkInUntilIdle(otherDevice, nil), 1)
	otherJob := queuedVerifyJob(otherHost)
	require.Greater(t, time.Until(otherJob.NotBefore), 25*time.Second)

	for _, id := range []string{"200", "201", "202"} {
		s.Do("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", host.ID, titleIDs[id]),
			&installSoftwareRequest{}, http.StatusAccepted)
	}
	cmdAcked, cmdDeferred := installCmdUUID(host, "201"), installCmdUUID(host, "202")
	s.runWorker()
	require.Len(t, checkInUntilIdle(device, map[string]bool{cmdDeferred: true}, "200"), 2)
	require.Greater(t, time.Until(queuedVerifyJob(host).NotBefore), 25*time.Second)

	require.Empty(t, checkInUntilIdle(device, nil, "200"))
	now, notBefore := time.Now(), queuedVerifyJob(host).NotBefore
	assert.False(t, notBefore.After(now), "the deferred install's first check waits until %s, now is %s", notBefore, now.UTC())
	assert.WithinDuration(t, otherJob.NotBefore, queuedVerifyJob(otherHost).NotBefore, 0)

	s.runWorker()
	verifyCmds := checkInUntilIdle(device, nil, "200", "201", "202")
	require.Len(t, verifyCmds, 1)
	for _, cmdUUID := range []string{cmdAcked, cmdDeferred} {
		var install struct {
			VerificationCmdUUID *string    `db:"verification_command_uuid"`
			VerificationAt      *time.Time `db:"verification_at"`
		}
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &install,
				"SELECT verification_command_uuid, verification_at FROM host_vpp_software_installs WHERE command_uuid = ?", cmdUUID)
		})
		assert.Equal(t, verifyCmds[0], ptr.ValOrZero(install.VerificationCmdUUID))
		assert.NotNil(t, install.VerificationAt)
	}
	require.Empty(t, checkInUntilIdle(otherDevice, nil))
	assert.WithinDuration(t, otherJob.NotBefore, queuedVerifyJob(otherHost).NotBefore, 0)
}

func (s *integrationMDMTestSuite) TestInHouseAppInstallErrorThenUpdatePackage() {
	t := s.T()
	s.setSkipWorkerJobs(t)
	ctx := context.Background()

	iosHost, iosDevice := s.createAppleMobileHostThenEnrollMDM("ios")
	s.awaitRunAppleMDMWorkerSchedule()

	s.uploadSoftwareInstaller(t, &fleet.UploadSoftwareInstallerPayload{Filename: "ipa_test.ipa"}, http.StatusOK, "")
	var titleID uint
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &titleID, "SELECT title_id FROM in_house_apps WHERE filename = 'ipa_test.ipa' AND platform = 'ios'")
	})

	var installResp installSoftwareResponse
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", iosHost.ID, titleID), nil, http.StatusAccepted, &installResp)

	var installCmdUUID string
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &installCmdUUID, "SELECT command_uuid FROM host_in_house_software_installs WHERE host_id = ?", iosHost.ID)
	})
	require.NotEmpty(t, installCmdUUID)

	// reply Error to the InstallApplication command, the install row should be set as failed
	s.runWorker()
	cmd, err := iosDevice.Idle()
	require.NoError(t, err)
	for cmd != nil {
		switch cmd.Command.RequestType {
		case "InstallApplication":
			require.Equal(t, installCmdUUID, cmd.CommandUUID)
			cmd, err = iosDevice.Err(cmd.CommandUUID, []mdm.ErrorChain{{ErrorCode: 1407, ErrorDomain: "MCMDMErrorDomain", LocalizedDescription: "The app could not be installed"}})
			require.NoError(t, err)
		default:
			require.Fail(t, "unexpected MDM command on client", cmd.Command.RequestType)
		}
	}

	var verificationFailedAt *time.Time
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &verificationFailedAt, "SELECT verification_failed_at FROM host_in_house_software_installs WHERE command_uuid = ?", installCmdUUID)
	})
	require.NotNil(t, verificationFailedAt)

	var listResp listHostUpcomingActivitiesResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/activities/upcoming", iosHost.ID), nil, http.StatusOK, &listResp)
	require.Empty(t, listResp.Activities)

	// update the package, the request should succeed
	s.updateSoftwareInstaller(t, &fleet.UpdateSoftwareInstallerPayload{TitleID: titleID, Filename: "ipa_test.ipa"}, http.StatusOK, "")
}

func (s *integrationMDMTestSuite) TestInHouseAppSelfInstall() {
	t := s.T()
	s.setSkipWorkerJobs(t)
	ctx := context.Background()

	// Enroll iPhone
	iosHost, iosDevice := s.createAppleMobileHostThenEnrollMDM("ios")
	s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, iosDevice.SerialNumber)
	s.awaitRunAppleMDMWorkerSchedule()

	// Upload in-house app for iOS, not available in self-service for now
	s.uploadSoftwareInstaller(t, &fleet.UploadSoftwareInstallerPayload{Filename: "ipa_test.ipa"}, http.StatusOK, "")

	// get its title ID
	var resp listSoftwareTitlesResponse
	s.DoJSON("GET", "/api/latest/fleet/software/titles", listSoftwareTitlesRequest{
		SoftwareTitleListOptions: fleet.SoftwareTitleListOptions{Platform: "ios"},
	}, http.StatusOK, &resp, "fleet_id", "0")
	require.Len(t, resp.SoftwareTitles, 1)
	require.Equal(t, "ipa_test", resp.SoftwareTitles[0].Name)
	titleID := resp.SoftwareTitles[0].ID

	activityData := fmt.Sprintf(`{"software_title": "ipa_test", "software_package": "ipa_test.ipa", "fleet_name": null,
		"fleet_id": null, "self_service": false, "software_title_id": %d, "software_display_name": ""}`, titleID)
	s.lastActivityMatches(fleet.ActivityTypeAddedSoftware{}.ActivityName(), activityData, 0)

	iosHost, err := s.ds.Host(ctx, iosHost.ID)
	require.NoError(t, err)

	// self-install a non-existing title
	res := s.DoRawNoAuth("POST", fmt.Sprintf("/api/v1/fleet/device/%s/software/install/%d", iosHost.UUID, 999), nil, http.StatusBadRequest)
	errMsg := extractServerErrorText(res.Body)
	require.Contains(t, errMsg, "Software title is not available for install.")

	// self-install an existing title not available for self-install
	res = s.DoRawNoAuth("POST", fmt.Sprintf("/api/v1/fleet/device/%s/software/install/%d", iosHost.UUID, titleID), nil, http.StatusBadRequest)
	errMsg = extractServerErrorText(res.Body)
	require.Contains(t, errMsg, "Software title is not available through self-service")

	// update the in-house app to make it self-service
	s.updateSoftwareInstaller(t, &fleet.UpdateSoftwareInstallerPayload{SelfService: ptr.Bool(true), TitleID: titleID, TeamID: nil},
		http.StatusOK, "")
	activityData = fmt.Sprintf(`{"software_title": "ipa_test", "software_package": "ipa_test.ipa", "software_display_name": "", "software_icon_url": null, "fleet_name": null,
		"fleet_id": null, "self_service": true, "software_title_id": %d, "pinned_version": null}`, titleID)
	s.lastActivityMatches(fleet.ActivityTypeEditedSoftware{}.ActivityName(), activityData, 0)

	// self-install request is accepted
	s.DoRawNoAuth("POST", fmt.Sprintf("/api/v1/fleet/device/%s/software/install/%d", iosHost.UUID, titleID), nil, http.StatusAccepted)

	var installCmdUUID string
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &installCmdUUID, "SELECT command_uuid FROM host_in_house_software_installs WHERE host_id = ?", iosHost.ID)
	})
	require.NotEmpty(t, installCmdUUID)

	// last activity is still "edited software" as the installed activity is created only when
	// the install is verified
	s.lastActivityMatches(fleet.ActivityTypeEditedSoftware{}.ActivityName(), "", 0)

	// Process the InstallApplication command
	s.runWorker()
	cmd, err := iosDevice.Idle()
	require.NoError(t, err)

	for cmd != nil {
		var fullCmd micromdm.CommandPayload
		switch cmd.Command.RequestType {
		case "InstallApplication":
			require.NoError(t, plist.Unmarshal(cmd.Raw, &fullCmd))
			assert.Equal(t, installCmdUUID, cmd.CommandUUID)

			expectedManifestURL := regexp.MustCompile(fmt.Sprintf(
				`%s/api/latest/fleet/software/titles/%d/in_house_app/manifest/[a-f0-9-]{36}`,
				regexp.QuoteMeta(s.server.URL), titleID,
			))
			assert.Regexp(t, expectedManifestURL, string(cmd.Raw))

			cmd, err = iosDevice.Acknowledge(cmd.CommandUUID)
			require.NoError(t, err)
		default:
			require.Fail(t, "unexpected MDM command on client", cmd.Command.RequestType)
		}
	}

	// Install verification command should be sent, acknowledge it
	cmd, err = iosDevice.Idle()
	require.NoError(t, err)
	assert.NotNil(t, cmd)
	for cmd != nil {
		var fullCmd micromdm.CommandPayload
		switch cmd.Command.RequestType {
		case "InstalledApplicationList":
			require.NoError(t, plist.Unmarshal(cmd.Raw, &fullCmd))
			require.Contains(t, cmd.CommandUUID, fleet.VerifySoftwareInstallVPPPrefix)
			cmd, err = iosDevice.AcknowledgeInstalledApplicationList(
				iosDevice.UUID,
				cmd.CommandUUID,
				[]fleet.Software{
					{Name: "test", BundleIdentifier: "com.ipa-test.ipa-test", Version: "1.0", Installed: true},
				},
			)
			require.NoError(t, err)
		default:
			require.Fail(t, "unexpected MDM command on client", cmd.Command.RequestType)
		}
	}

	// installed activity is now created
	activityData = fmt.Sprintf(`{"host_id": %d, "host_display_name": %q, "command_uuid": %q, "install_uuid": "",
	"software_title": "ipa_test", "software_display_name": "", "software_package": "", "self_service": true, "status": "installed",
	"policy_id": null, "policy_name": null, "from_setup_experience": false, "patch_when_closed": false}`, iosHost.ID, iosHost.DisplayName(), installCmdUUID)
	s.lastActivityMatches(fleet.ActivityTypeInstalledSoftware{}.ActivityName(), activityData, 0)

	// host has no more upcoming activities
	var listUpcomingAct listHostUpcomingActivitiesResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/activities/upcoming", iosHost.ID), nil, http.StatusOK, &listUpcomingAct)
	require.Len(t, listUpcomingAct.Activities, 0)

	// host has the past activity for the installed app (the feed also includes the host's
	// mdm_enrolled activity, so filter by type).
	var listPastResp listActivitiesResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/activities", iosHost.ID), nil, http.StatusOK, &listPastResp)
	installedSoftwareType := fleet.ActivityTypeInstalledSoftware{}.ActivityName()
	installedCount := 0
	for _, act := range listPastResp.Activities {
		if act.Type == installedSoftwareType {
			installedCount++
		}
	}
	require.Equal(t, 1, installedCount)

	// update the app to have a label condition
	clr := fleet.CreateLabelResponse{}
	s.DoJSON("POST", "/api/latest/fleet/labels", fleet.CreateLabelRequest{
		LabelPayload: fleet.LabelPayload{Name: "L1", HostIDs: []uint{}},
	}, http.StatusOK, &clr)

	s.updateSoftwareInstaller(t, &fleet.UpdateSoftwareInstallerPayload{
		TitleID: titleID, TeamID: nil, LabelsIncludeAny: []string{"L1"},
	}, http.StatusOK, "")

	// self-install request is rejected
	res = s.DoRawNoAuth("POST", fmt.Sprintf("/api/v1/fleet/device/%s/software/install/%d", iosHost.UUID, titleID), nil, http.StatusBadRequest)
	errMsg = extractServerErrorText(res.Body)
	require.Contains(t, errMsg, "This software is not available for this host.")

	// add the label to the host, so it can be installed
	var addLabelsToHostResp addLabelsToHostResponse
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/labels", iosHost.ID), addLabelsToHostRequest{
		Labels: []string{"L1"},
	}, http.StatusOK, &addLabelsToHostResp)

	// self-install request is now accepted
	s.DoRawNoAuth("POST", fmt.Sprintf("/api/v1/fleet/device/%s/software/install/%d", iosHost.UUID, titleID), nil, http.StatusAccepted)
}

func (s *integrationMDMTestSuite) TestGetInHouseAppManifestUnsignedURL() {
	// Test that the Fleet URL is used if cloudfrontsigner is nil
	t := s.T()
	s.setSkipWorkerJobs(t)
	teamID := ptr.Uint(0)

	s.uploadSoftwareInstaller(t, &fleet.UploadSoftwareInstallerPayload{Filename: "ipa_test.ipa"}, http.StatusOK, "")

	var titleResp listSoftwareTitlesResponse
	s.DoJSON("GET", "/api/latest/fleet/software/titles", listSoftwareTitlesRequest{
		SoftwareTitleListOptions: fleet.SoftwareTitleListOptions{Platform: "ios"},
	}, http.StatusOK, &titleResp, "fleet_id", "0")
	require.Len(t, titleResp.SoftwareTitles, 1)
	require.Equal(t, "ipa_test", titleResp.SoftwareTitles[0].Name)
	titleID := titleResp.SoftwareTitles[0].ID

	readManifest := func(res *http.Response) []byte {
		buf, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		res.Body.Close()
		return buf
	}

	// Mint directly; the activation path is exercised in end-to-end tests.
	token := uuid.NewString()
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return s.ds.CreateInHouseAppInstallToken(context.Background(), q, token, titleID, *teamID, 1)
	})
	res := s.DoRawNoAuth("GET",
		fmt.Sprintf("/api/latest/fleet/software/titles/%d/in_house_app/manifest/%s", titleID, token),
		nil, http.StatusOK)

	manifest := readManifest(res)
	require.NotNil(t, manifest)
	require.Contains(t, string(manifest), fmt.Sprintf("/%d/in_house_app/%s", titleID, token))
}

func (s *integrationMDMTestSuite) TestGetInHouseAppManifestInvalidToken() {
	t := s.T()
	s.setSkipWorkerJobs(t)

	s.uploadSoftwareInstaller(t, &fleet.UploadSoftwareInstallerPayload{Filename: "ipa_test.ipa"}, http.StatusOK, "")

	var titleResp listSoftwareTitlesResponse
	s.DoJSON("GET", "/api/latest/fleet/software/titles", listSoftwareTitlesRequest{
		SoftwareTitleListOptions: fleet.SoftwareTitleListOptions{Platform: "ios"},
	}, http.StatusOK, &titleResp, "fleet_id", "0")
	require.Len(t, titleResp.SoftwareTitles, 1)
	titleID := titleResp.SoftwareTitles[0].ID

	cases := []struct {
		name string
		path string
		want int
	}{
		{
			name: "tokenless path",
			path: fmt.Sprintf("/api/latest/fleet/software/titles/%d/in_house_app/manifest", titleID),
			want: http.StatusNotFound,
		},
		{
			name: "malformed token",
			path: fmt.Sprintf("/api/latest/fleet/software/titles/%d/in_house_app/manifest/not-a-uuid", titleID),
			want: http.StatusNotFound,
		},
		{
			name: "unknown token",
			path: fmt.Sprintf("/api/latest/fleet/software/titles/%d/in_house_app/manifest/%s", titleID, uuid.NewString()),
			want: http.StatusForbidden,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s.DoRawNoAuth("GET", c.path, nil, c.want)
		})
	}
}

// TestInHouseAppVPPConflict tests that IPA (in-house apps) and VPP iOS/iPadOS apps
// with the same bundle identifier cannot coexist on the same team.
func (s *integrationMDMTestSuite) TestInHouseAppVPPConflict() {
	t := s.T()
	s.setSkipWorkerJobs(t)

	s.registerResetVPPProxyData(t)

	s.appleVPPProxySrvData = map[string]string{
		"100": `{"id": "100", "attributes": {"name": "IPA Test App", "platformAttributes": {"ios": {"bundleId": "com.ipa-test.ipa-test", "artwork": {"url": "https://example.com/images/100/{w}x{h}.{f}"}, "latestVersionInfo": {"versionDisplay": "1.0.0"}}}, "deviceFamilies": ["iphone"]}}`,
		"101": `{"id": "101", "attributes": {"name": "IPA Test App iPad", "platformAttributes": {"ios": {"bundleId": "com.ipa-test.ipa-test", "artwork": {"url": "https://example.com/images/101/{w}x{h}.{f}"}, "latestVersionInfo": {"versionDisplay": "1.0.0"}}}, "deviceFamilies": ["ipad"]}}`,
		"102": `{"id": "102", "attributes": {"name": "Different App", "platformAttributes": {"ios": {"bundleId": "com.example.different", "artwork": {"url": "https://example.com/images/102/{w}x{h}.{f}"}, "latestVersionInfo": {"versionDisplay": "1.0.0"}}}, "deviceFamilies": ["iphone"]}}`,
	}

	originalAssets := s.appleVPPConfigSrvConfig.Assets
	t.Cleanup(func() { s.appleVPPConfigSrvConfig.Assets = originalAssets })

	s.appleVPPConfigSrvConfig.Assets = append(s.appleVPPConfigSrvConfig.Assets, vpp.Asset{
		AdamID:         "100",
		PricingParam:   "STDQ",
		AvailableCount: 10,
	}, vpp.Asset{
		AdamID:         "101",
		PricingParam:   "STDQ",
		AvailableCount: 10,
	}, vpp.Asset{
		AdamID:         "102",
		PricingParam:   "STDQ",
		AvailableCount: 10,
	})

	var newTeamResp teamResponse
	s.DoJSON("POST", "/api/latest/fleet/fleets", &createTeamRequest{Name: new("IPA Conflict Team")}, http.StatusOK, &newTeamResp)
	team := newTeamResp.Team

	s.setVPPTokenForTeam(team.ID)

	// Test Case 1: Upload IPA first, then try to add VPP iOS app with same bundle ID
	s.uploadSoftwareInstaller(t, &fleet.UploadSoftwareInstallerPayload{
		Filename: "ipa_test.ipa",
		TeamID:   &team.ID,
	}, http.StatusOK, "")

	res := s.Do("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:     &team.ID,
		AppStoreID: "100",
		Platform:   "ios",
	}, http.StatusConflict)
	txt := extractServerErrorText(res.Body)
	require.Contains(t, txt, "already has an installer available for the IPA Conflict Team fleet.")

	res = s.Do("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:     &team.ID,
		AppStoreID: "101",
		Platform:   "ipados",
	}, http.StatusConflict)
	txt = extractServerErrorText(res.Body)
	require.Contains(t, txt, "already has an installer available for the IPA Conflict Team fleet.")

	var addAppResp addAppStoreAppResponse
	s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:     &team.ID,
		AppStoreID: "102",
		Platform:   "ios",
	}, http.StatusOK, &addAppResp)

	// Test Case 2: Add VPP iOS app first, then try to upload IPA with same bundle ID
	var newTeamResp2 teamResponse
	s.DoJSON("POST", "/api/latest/fleet/fleets", &createTeamRequest{Name: new("IPA Conflict Team 2")}, http.StatusOK, &newTeamResp2)
	team2 := newTeamResp2.Team

	var tokenResp getVPPTokensResponse
	s.DoJSON("GET", "/api/latest/fleet/vpp_tokens", &getVPPTokensRequest{}, http.StatusOK, &tokenResp)
	var resPatchVPP patchVPPTokensTeamsResponse
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/vpp_tokens/%d/fleets", tokenResp.Tokens[0].ID), patchVPPTokensTeamsRequest{TeamIDs: []uint{team.ID, team2.ID}}, http.StatusOK, &resPatchVPP)

	s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:     &team2.ID,
		AppStoreID: "100",
		Platform:   "ios",
	}, http.StatusOK, &addAppResp)

	s.uploadSoftwareInstaller(t, &fleet.UploadSoftwareInstallerPayload{
		Filename: "ipa_test.ipa",
		TeamID:   &team2.ID,
	}, http.StatusConflict, "already has an Apple App Store (VPP) on the IPA Conflict Team 2 fleet.")

	// Test Case 3: Verify "No team" works correctly
	s.uploadSoftwareInstaller(t, &fleet.UploadSoftwareInstallerPayload{
		Filename: "ipa_test.ipa",
		TeamID:   nil,
	}, http.StatusOK, "")

	var newTeamResp3 teamResponse
	s.DoJSON("POST", "/api/latest/fleet/fleets", &createTeamRequest{Name: new("IPA Conflict Team 3")}, http.StatusOK, &newTeamResp3)
	team3 := newTeamResp3.Team

	s.DoJSON("GET", "/api/latest/fleet/vpp_tokens", &getVPPTokensRequest{}, http.StatusOK, &tokenResp)
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/vpp_tokens/%d/fleets", tokenResp.Tokens[0].ID), patchVPPTokensTeamsRequest{TeamIDs: []uint{team.ID, team2.ID, team3.ID, 0}}, http.StatusOK, &resPatchVPP)

	res = s.Do("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:     nil,
		AppStoreID: "100",
		Platform:   "ios",
	}, http.StatusConflict)
	txt = extractServerErrorText(res.Body)
	require.Contains(t, txt, "already has an installer available for the Unassigned fleet.")
}

func (s *integrationMDMTestSuite) TestVPPAppScheduledUpdates() {
	t := s.T()
	s.setSkipWorkerJobs(t)
	ctx := t.Context()

	// Reset the VPP proxy data to what it was before this test
	s.registerResetVPPProxyData(t)

	// Set by the setVPPTokenForTeam calls below, before any subtest runs.
	var tok *fleet.VPPTokenDB

	vppAutoUpdateTest := func(t *testing.T, team *fleet.Team, host *fleet.Host, deviceClient *mdmtest.TestAppleMDMClient) {
		// Set an iOS and iPadOS app on the VPP response.
		s.appleVPPProxySrvData = map[string]string{
			"1": `{"id": "1", "attributes": {"name": "App 1", "platformAttributes": {"ios": {"bundleId": "app-1", "artwork": {"url": "https://example.com/images/1/{w}x{h}.{f}"}, "latestVersionInfo": {"versionDisplay": "1.0.0"}}}, "deviceFamilies": ["iphone", "ipad"]}}`,
		}

		if team.ID != 0 {
			// Transfer host to team.
			s.Do("POST", "/api/latest/fleet/hosts/transfer",
				&addHostsToTeamRequest{HostIDs: []uint{host.ID}, TeamID: &team.ID}, http.StatusOK)
		}

		// Add iOS VPP application.
		iOSVPPApp := &fleet.VPPApp{
			VPPAppTeam: fleet.VPPAppTeam{
				VPPAppID: fleet.VPPAppID{
					AdamID:   "1",
					Platform: fleet.IOSPlatform,
				},
			},
		}

		// Add iOS app to the team.
		addAppResp := addAppStoreAppResponse{}
		s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
			TeamID:     &team.ID,
			AppStoreID: iOSVPPApp.AdamID,
			Platform:   iOSVPPApp.Platform,
		}, http.StatusOK, &addAppResp)
		iOSTitleID := addAppResp.TitleID

		// Add iPadOS VPP application.
		iPadOSVPPApp := &fleet.VPPApp{
			VPPAppTeam: fleet.VPPAppTeam{
				VPPAppID: fleet.VPPAppID{
					AdamID:   "1",
					Platform: fleet.IPadOSPlatform,
				},
			},
		}

		// Add iPadOS app to the team.
		addAppResp = addAppStoreAppResponse{}
		s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
			TeamID:     &team.ID,
			AppStoreID: iPadOSVPPApp.AdamID,
			Platform:   iPadOSVPPApp.Platform,
		}, http.StatusOK, &addAppResp)
		iPadOSTitleID := addAppResp.TitleID

		// Get title ID of the VPP app.
		var appTitleID uint
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &appTitleID, `SELECT title_id FROM vpp_apps WHERE adam_id = '1' AND platform = ?`, host.Platform)
		})
		require.NotZero(t, appTitleID)

		// Trigger install to the host
		installResp := installSoftwareResponse{}
		s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", host.ID, appTitleID), &installSoftwareRequest{},
			http.StatusAccepted, &installResp)

		// iOS device acknowledges the InstallApplication command.
		s.awaitRunAppleMDMWorkerSchedule()
		s.runWorker()
		cmd, err := deviceClient.Idle()
		require.NoError(t, err)
		require.Equal(t, "InstallApplication", cmd.Command.RequestType)
		// Acknowledge InstallApplication command
		var fullCmd micromdm.CommandPayload
		err = plist.Unmarshal(cmd.Raw, &fullCmd)
		require.NoError(t, err)
		installApplicationCommandUUID := cmd.CommandUUID
		cmd, err = deviceClient.Acknowledge(cmd.CommandUUID)
		require.NoError(t, err)
		require.Nil(t, cmd)

		// Fleet will return an InstalledApplicationList to verify the installation.
		//
		// iOS device processes such command, and simulates the software is
		// installed by returning in the list.
		s.runWorker()
		cmd, err = deviceClient.Idle()
		require.NoError(t, err)
		require.NotNil(t, cmd)
		require.Equal(t, "InstalledApplicationList", cmd.Command.RequestType)
		fullCmd = micromdm.CommandPayload{}
		require.NoError(t, plist.Unmarshal(cmd.Raw, &fullCmd))
		require.Contains(t, cmd.CommandUUID, fleet.VerifySoftwareInstallVPPPrefix)
		cmd, err = deviceClient.AcknowledgeInstalledApplicationList(
			deviceClient.UUID,
			cmd.CommandUUID,
			[]fleet.Software{
				{
					Name:             "App 1",
					BundleIdentifier: "app-1",
					Version:          "1.0.0",
					Installed:        true,
				},
			},
		)
		require.NoError(t, err)

		// Check activity is generated for the installation.
		s.lastActivityMatches(
			fleet.ActivityInstalledAppStoreApp{}.ActivityName(),
			withVPPToken(t, fmt.Sprintf(
				`{"version_name": "Default version", "host_id": %d, "host_display_name": "%s", "software_title": "%s", "software_display_name": "", "app_store_id": "%s", "command_uuid": "%s", "from_auto_update": false, "from_configuration_resend": false, "status": "%s", "self_service": false, "policy_id": null, "policy_name": null, "host_platform": "%s", "from_setup_experience": false}`,
				host.ID,
				host.DisplayName(),
				"App 1",
				"1",
				installApplicationCommandUUID,
				fleet.SoftwareInstalled,
				host.Platform,
			), tok),
			0,
		)

		// Issue a refetch on the iOS host, and make sure the commands are queued.
		triggerRefetch := func() {
			s.Do("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/refetch", host.ID), nil, http.StatusOK)
			commands, err := s.ds.GetHostMDMCommands(context.Background(), host.ID)
			require.NoError(t, err)
			require.Len(t, commands, 3)
			requireTrackedRefetchCommands(t, commands, host.ID,
				fleet.RefetchAppsCommandUUIDPrefix, fleet.RefetchCertsCommandUUIDPrefix, fleet.RefetchDeviceCommandUUIDPrefix)
		}

		handleRefetch := func(software []fleet.Software) {
			s.runWorker()

			// 1. InstalledApplicationList
			cmd, err = deviceClient.Idle()
			require.NoError(t, err)
			require.Equal(t, "InstalledApplicationList", cmd.Command.RequestType)
			fullCmd = micromdm.CommandPayload{}
			err = plist.Unmarshal(cmd.Raw, &fullCmd)
			require.NoError(t, err)
			cmd, err = deviceClient.AcknowledgeInstalledApplicationList(
				deviceClient.UUID,
				cmd.CommandUUID,
				software,
			)
			require.NoError(t, err)

			// 2. CertificateList
			cmd, err = deviceClient.Idle()
			require.NoError(t, err)
			require.Equal(t, "CertificateList", cmd.Command.RequestType)
			var fullCmd micromdm.CommandPayload
			err := plist.Unmarshal(cmd.Raw, &fullCmd)
			require.NoError(t, err)
			cmd, err = deviceClient.AcknowledgeCertificateList(deviceClient.UUID, cmd.CommandUUID, nil)
			require.NoError(t, err)

			// 3. DeviceInformation
			cmd, err = deviceClient.Idle()
			require.NoError(t, err)
			require.Equal(t, "DeviceInformation", cmd.Command.RequestType)
			fullCmd = micromdm.CommandPayload{}
			err = plist.Unmarshal(cmd.Raw, &fullCmd)
			require.NoError(t, err)
			deviceName := "iPhone 17"
			deviceProductName := "iPhone"
			if host.Platform == "ipados" {
				deviceName = "iPad 17"
				deviceProductName = "iPad"
			}
			cmd, err = deviceClient.AcknowledgeDeviceInformation(deviceClient.UUID, cmd.CommandUUID, deviceName, deviceProductName, "America/Los_Angeles")
			require.NoError(t, err)
		}

		// First refetch will populate the timezone of the device (because DeviceInformation command is always sent last in refetches).
		triggerRefetch()
		handleRefetch([]fleet.Software{
			{
				Name:             "App 1",
				BundleIdentifier: "app-1",
				Version:          "1.0.0",
				Installed:        true,
			},
		})

		// Reload information after the refetch.
		host, err = s.ds.Host(ctx, host.ID)
		require.NoError(t, err)

		// Second refetch should perform no auto updates of any kind (nothing configured yet).
		triggerRefetch()
		lastActivityID := s.lastActivityMatches(
			fleet.ActivityInstalledAppStoreApp{}.ActivityName(), "", 0,
		)
		handleRefetch([]fleet.Software{
			{
				Name:             "App 1",
				BundleIdentifier: "app-1",
				Version:          "1.0.0",
				Installed:        true,
			},
		})
		// No new activity is created (no update yet).
		s.lastActivityMatches(fleet.ActivityInstalledAppStoreApp{}.ActivityName(), "", lastActivityID) // no new activity yet

		// Configure auto-updates on the VPP app on a time that is currently not now in America/Los_Angeles.
		nowInLosAngeles, err := getCurrentLocalTimeInHostTimeZone(ctx, "America/Los_Angeles")
		require.NoError(t, err)
		endTime := nowInLosAngeles.Add(-1 * time.Minute)
		startTime := endTime.Add(-1 * time.Hour)
		startTimeHHMM := startTime.Format("15:04")
		endTimeHHMM := endTime.Format("15:04")
		var updateAppStoreAppResponsePayload updateAppStoreAppResponse
		t.Logf("Time in America/Los_Angeles: %s, window = [%s, %s]", nowInLosAngeles, startTimeHHMM, endTimeHHMM)
		s.DoJSON("PATCH", fmt.Sprintf("/api/v1/fleet/software/titles/%d/app_store_app", appTitleID), updateAppStoreAppRequest{
			TeamID:              &team.ID,
			AutoUpdateEnabled:   ptr.Bool(true),
			AutoUpdateStartTime: ptr.String(startTimeHHMM),
			AutoUpdateEndTime:   ptr.String(endTimeHHMM),
		}, http.StatusOK, &updateAppStoreAppResponsePayload)

		// Refetch should perform no auto updates of any kind because the host is not in the configured time window.
		lastActivityID = s.lastActivityMatches(
			fleet.ActivityEditedAppStoreApp{}.ActivityName(), "", 0,
		)
		triggerRefetch()
		handleRefetch([]fleet.Software{
			{
				Name:             "App 1",
				BundleIdentifier: "app-1",
				Version:          "1.0.0",
				Installed:        true,
			},
		})
		// No new activity is created (no update yet).
		s.lastActivityMatches(fleet.ActivityEditedAppStoreApp{}.ActivityName(), "", lastActivityID) // no new activity yet

		// Configure auto-updates on the VPP app on a time that is currently in America/Los_Angeles.
		nowInLosAngeles, err = getCurrentLocalTimeInHostTimeZone(ctx, "America/Los_Angeles")
		require.NoError(t, err)
		startTime = nowInLosAngeles.Add(-30 * time.Minute)
		endTime = endTime.Add(1 * time.Hour)
		startTimeHHMM = startTime.Format("15:04")
		endTimeHHMM = endTime.Format("15:04")
		updateAppStoreAppResponsePayload = updateAppStoreAppResponse{}
		t.Logf("Time in America/Los_Angeles: %s, window = [%s, %s]", nowInLosAngeles, startTimeHHMM, endTimeHHMM)
		s.DoJSON("PATCH", fmt.Sprintf("/api/v1/fleet/software/titles/%d/app_store_app", appTitleID), updateAppStoreAppRequest{
			TeamID:              &team.ID,
			AutoUpdateEnabled:   ptr.Bool(true),
			AutoUpdateStartTime: ptr.String(startTimeHHMM),
			AutoUpdateEndTime:   ptr.String(endTimeHHMM),
		}, http.StatusOK, &updateAppStoreAppResponsePayload)

		// Refetch, but should not auto-update because the app is currently in the latest version.
		lastActivityID = s.lastActivityMatches(
			fleet.ActivityEditedAppStoreApp{}.ActivityName(), "", 0,
		)
		triggerRefetch()
		handleRefetch([]fleet.Software{
			{
				Name:             "App 1",
				BundleIdentifier: "app-1",
				Version:          "1.0.0",
				Installed:        true,
			},
		})
		// No new activity is created (no update yet).
		s.lastActivityMatches(fleet.ActivityEditedAppStoreApp{}.ActivityName(), "", lastActivityID)

		// Update latest version of the app in VPP (simulate the app being updated in Apple App Store).
		s.appleVPPProxySrvData = map[string]string{
			"1": `{"id": "1", "attributes": {"name": "App 1", "platformAttributes": {"ios": {"bundleId": "app-1", "artwork": {"url": "https://example.com/images/1/{w}x{h}.{f}"}, "latestVersionInfo": {"versionDisplay": "2.0.0"}}}, "deviceFamilies": ["iphone", "ipad"]}}`,
		}

		stubbedConfig := apple_apps.StubbedConfig() // authentication is tested elsewhere
		err = vpp.RefreshVersions(ctx, s.ds, stubbedConfig)
		require.NoError(t, err)

		// Spoof the previous installation time to skip the installed-1-hour-ago filtering.
		mysqltest.ExecAdhocSQL(t, s.ds, func(db sqlx.ExtContext) error {
			_, err := db.ExecContext(ctx, `UPDATE host_vpp_software_installs SET created_at = DATE_SUB(NOW(), INTERVAL 2 HOUR);`)
			return err
		})

		// Refetch, should not trigger auto-update because the app is not listed in the application list.
		// This can happens when the app is in a state of downloaded but "still installing/initializing".
		lastActivityID = s.lastActivityMatches(
			fleet.ActivityEditedAppStoreApp{}.ActivityName(), "", 0,
		)
		triggerRefetch()
		handleRefetch([]fleet.Software{
			{},
		})
		// No new activity is created (no update yet).
		s.lastActivityMatches(fleet.ActivityEditedAppStoreApp{}.ActivityName(), "", lastActivityID)

		// Refetch, should not trigger auto-update because the app is listed but version is not provided in the application list.
		// This can happens when the app is in a state of downloaded but "still installing/initializing".
		lastActivityID = s.lastActivityMatches(
			fleet.ActivityEditedAppStoreApp{}.ActivityName(), "", 0,
		)
		triggerRefetch()
		handleRefetch([]fleet.Software{
			{
				Name:             "App 1",
				BundleIdentifier: "app-1",
				Installed:        true,
			},
		})
		// No new activity is created (no update yet).
		s.lastActivityMatches(fleet.ActivityEditedAppStoreApp{}.ActivityName(), "", lastActivityID)

		// Refetch, should not trigger auto-update because the app is listed with an invalid version string.
		// Just testing we handle such scenario.
		lastActivityID = s.lastActivityMatches(
			fleet.ActivityEditedAppStoreApp{}.ActivityName(), "", 0,
		)
		triggerRefetch()
		handleRefetch([]fleet.Software{
			{
				Name:             "App 1",
				BundleIdentifier: "app-1",
				Version:          "invalid",
				Installed:        true,
			},
		})
		// No new activity is created (no update yet).
		s.lastActivityMatches(fleet.ActivityEditedAppStoreApp{}.ActivityName(), "", lastActivityID)

		// Refetch, should trigger auto-update because the app is currently not in the latest version.
		triggerRefetch()
		handleRefetch([]fleet.Software{
			{
				Name:             "App 1",
				BundleIdentifier: "app-1",
				Version:          "1.0.0",
				Installed:        true,
			},
		})

		// iOS device acknowledges the InstallApplication command associated to the auto-update.
		s.runWorker()
		cmd, err = deviceClient.Idle()
		require.NoError(t, err)
		require.Equal(t, "InstallApplication", cmd.Command.RequestType)
		// Acknowledge InstallApplication command
		fullCmd = micromdm.CommandPayload{}
		err = plist.Unmarshal(cmd.Raw, &fullCmd)
		require.NoError(t, err)
		installApplicationCommandUUID = cmd.CommandUUID
		cmd, err = deviceClient.Acknowledge(cmd.CommandUUID)
		require.NoError(t, err)
		require.Nil(t, cmd)

		// Fleet will return an InstalledApplicationList to verify the installation.
		// Return the application with the latest version 2.0.0 (simulating the update was successful).
		s.runWorker()
		cmd, err = deviceClient.Idle()
		require.NoError(t, err)
		require.NotNil(t, cmd)
		require.Equal(t, "InstalledApplicationList", cmd.Command.RequestType)
		fullCmd = micromdm.CommandPayload{}
		require.NoError(t, plist.Unmarshal(cmd.Raw, &fullCmd))
		require.Contains(t, cmd.CommandUUID, fleet.VerifySoftwareInstallVPPPrefix)
		cmd, err = deviceClient.AcknowledgeInstalledApplicationList(
			deviceClient.UUID,
			cmd.CommandUUID,
			[]fleet.Software{
				{
					Name:             "App 1",
					BundleIdentifier: "app-1",
					Version:          "2.0.0",
					Installed:        true,
				},
			},
		)
		require.NoError(t, err)

		// Check activity is generated for the installation.
		lastActivityID = s.lastActivityMatches(
			fleet.ActivityInstalledAppStoreApp{}.ActivityName(),
			withVPPToken(t, fmt.Sprintf(
				// See `"from_auto_update": true`.
				`{"version_name": "Default version", "host_id": %d, "host_display_name": "%s", "software_title": "%s", "software_display_name": "", "app_store_id": "%s", "command_uuid": "%s", "from_auto_update": true, "from_configuration_resend": false, "status": "%s", "self_service": false, "policy_id": null, "policy_name": null, "host_platform": "%s", "from_setup_experience": false}`,
				host.ID,
				host.DisplayName(),
				"App 1",
				"1",
				installApplicationCommandUUID,
				fleet.SoftwareInstalled,
				host.Platform,
			), tok),
			0,
		)

		// Trigger a refetch to refresh software inventory.
		triggerRefetch()
		handleRefetch([]fleet.Software{
			{
				Name:             "App 1",
				BundleIdentifier: "app-1",
				Version:          "2.0.0",
				Installed:        true,
			},
		})

		// Check the host software inventory is updated.
		software, _, err := s.ds.ListSoftware(ctx, fleet.SoftwareListOptions{
			HostID: &host.ID,
		})
		require.NoError(t, err)
		require.Len(t, software, 1)
		require.Equal(t, "2.0.0", software[0].Version)

		// Update latest version of the app in VPP again (simulate the app being updated in Apple App Store).
		s.appleVPPProxySrvData = map[string]string{
			"1": `{"id": "1", "attributes": {"name": "App 1", "platformAttributes": {"ios": {"bundleId": "app-1", "artwork": {"url": "https://example.com/images/1/{w}x{h}.{f}"}, "latestVersionInfo": {"versionDisplay": "3.0.0"}}}, "deviceFamilies": ["iphone", "ipad"]}}`,
		}
		err = vpp.RefreshVersions(ctx, s.ds, stubbedConfig)
		require.NoError(t, err)

		// Refetch, should not trigger auto-update because the app was recently updated (in the last hour).
		// Register the previous activity id for the install.
		triggerRefetch()
		handleRefetch([]fleet.Software{
			{
				Name:             "App 1",
				BundleIdentifier: "app-1",
				Version:          "2.0.0",
				Installed:        true,
			},
		})
		// No new activity.
		s.lastActivityMatches(fleet.ActivityInstalledAppStoreApp{}.ActivityName(), "", lastActivityID)

		reportedSoftware := []fleet.Software{
			{
				Name:             "App 1",
				BundleIdentifier: "app-1",
				Version:          "2.0.0",
				Installed:        true,
			},
		}
		// Age the recorded installs so only the pending and queued filters can stop another install.
		ageInstalls := func() {
			mysqltest.ExecAdhocSQL(t, s.ds, func(db sqlx.ExtContext) error {
				_, err := db.ExecContext(ctx,
					`UPDATE host_vpp_software_installs SET created_at = DATE_SUB(NOW(), INTERVAL 2 HOUR) WHERE host_id = ?`,
					host.ID)
				return err
			})
		}
		countQueuedInstalls := func() int {
			var count int
			mysqltest.ExecAdhocSQL(t, s.ds, func(db sqlx.ExtContext) error {
				return sqlx.GetContext(ctx, db, &count, `
					SELECT COUNT(*)
					FROM upcoming_activities ua
					JOIN vpp_app_upcoming_activities vaua ON vaua.upcoming_activity_id = ua.id
					WHERE ua.host_id = ? AND vaua.adam_id = '1'`, host.ID)
			})
			return count
		}

		// An activity stuck at the head of the queue stops installs behind it from activating, which is
		// when their host_vpp_software_installs row is written, so every filter but the queued one goes
		// blind. A stalled in-house app install is the head an iOS host can actually reach that no VPP
		// filter covers, since scripts and package installs never reach these devices and a stuck VPP
		// install would be caught by the pending-verification filter instead.
		blockerExecID := uuid.NewString()
		mysqltest.ExecAdhocSQL(t, s.ds, func(db sqlx.ExtContext) error {
			res, err := db.ExecContext(ctx, `
				INSERT INTO in_house_apps (global_or_team_id, filename, platform, storage_id, version)
				VALUES (?, ?, 'ios', ?, '1.0.0')`, team.ID, "blocker-"+blockerExecID+".ipa", blockerExecID)
			if err != nil {
				return err
			}
			inHouseAppID, err := res.LastInsertId()
			if err != nil {
				return err
			}
			res, err = db.ExecContext(ctx, `
				INSERT INTO upcoming_activities (host_id, activity_type, execution_id, payload, activated_at)
				VALUES (?, 'in_house_app_install', ?, '{}', NOW(6))`, host.ID, blockerExecID)
			if err != nil {
				return err
			}
			blockerID, err := res.LastInsertId()
			if err != nil {
				return err
			}
			_, err = db.ExecContext(ctx, `
				INSERT INTO in_house_app_upcoming_activities (upcoming_activity_id, in_house_app_id)
				VALUES (?, ?)`, blockerID, inHouseAppID)
			return err
		})

		for range 4 {
			ageInstalls()
			triggerRefetch()
			handleRefetch(reportedSoftware)
			require.Equal(t, 1, countQueuedInstalls(), "a queue that is not draining must not accumulate duplicate installs")
		}

		// Without this, a filter that never released would pass the assertion above too.
		mysqltest.ExecAdhocSQL(t, s.ds, func(db sqlx.ExtContext) error {
			_, err := db.ExecContext(ctx,
				`DELETE FROM upcoming_activities WHERE host_id = ? AND activity_type IN ('in_house_app_install', 'vpp_app_install')`,
				host.ID)
			return err
		})
		require.Zero(t, countQueuedInstalls())

		ageInstalls()
		triggerRefetch()
		handleRefetch(reportedSoftware)
		require.Equal(t, 1, countQueuedInstalls())

		// That last install activated and will never be acknowledged. Teardown deletes the host, which
		// clears upcoming_activities through hostRefs, but hostRefs deliberately excludes the nano
		// tables, so the undelivered command outlives the host unless it goes too.
		mysqltest.ExecAdhocSQL(t, s.ds, func(db sqlx.ExtContext) error {
			if _, err := db.ExecContext(ctx,
				`DELETE FROM upcoming_activities WHERE host_id = ?`, host.ID); err != nil {
				return err
			}
			_, err := db.ExecContext(ctx,
				`DELETE FROM nano_enrollment_queue WHERE id = ?`, host.UUID)
			return err
		})
		require.Zero(t, countQueuedInstalls())

		// Delete the apps so the next device type can add them to the same fleet again
		s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/software/titles/%d/available_for_install", iOSTitleID), nil, http.StatusNoContent,
			"fleet_id", fmt.Sprint(team.ID))
		s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/software/titles/%d/available_for_install", iPadOSTitleID), nil, http.StatusNoContent,
			"fleet_id", fmt.Sprint(team.ID))
	}

	// Create a team and a VPP token on it.
	var newTeamResp teamResponse
	s.DoJSON("POST", "/api/latest/fleet/fleets", &createTeamRequest{Name: new("Team 1")}, http.StatusOK, &newTeamResp)
	team := newTeamResp.Team
	tok = s.setVPPTokenForTeam(team.ID)

	// Enroll iOS device, and add serial number to fake Apple server (for VPP APIs).
	iosHost, iosClientDevice := s.createAppleMobileHostThenEnrollMDM("ios")
	s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, iosClientDevice.SerialNumber)

	t.Run("iphone-on-a-team", func(t *testing.T) {
		vppAutoUpdateTest(t, team, iosHost, iosClientDevice)
	})

	// Enroll iPadOS device, and add serial number to fake Apple server (for VPP APIs).
	ipadosHost, ipadosClientDevice := s.createAppleMobileHostThenEnrollMDM("ipados")
	s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, ipadosClientDevice.SerialNumber)

	t.Run("ipad-on-a-team", func(t *testing.T) {
		vppAutoUpdateTest(t, team, ipadosHost, ipadosClientDevice)
	})

	ipadHost, ipodClientDevice := s.createIpodHostThenEnrollMDM()
	s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, ipodClientDevice.SerialNumber)
	t.Run("ipod-on-a team", func(t *testing.T) {
		vppAutoUpdateTest(t, team, ipadHost, ipodClientDevice)
	})

	// Enroll iOS device, and add serial number to fake Apple server (for VPP APIs).
	iosHostNoTeam, iosClientDeviceNoTeam := s.createAppleMobileHostThenEnrollMDM("ios")
	s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, iosClientDeviceNoTeam.SerialNumber)

	// Set VPP token for "No team".
	mysqltest.ExecAdhocSQL(t, s.ds, func(tx sqlx.ExtContext) error {
		_, err := tx.ExecContext(ctx, "DELETE FROM vpp_tokens;")
		return err
	})
	tok = s.setVPPTokenForTeam(0)

	t.Run("iphone-on-no-team", func(t *testing.T) {
		vppAutoUpdateTest(t, &fleet.Team{ID: 0}, iosHostNoTeam, iosClientDeviceNoTeam)
	})

	// Enroll iOS device, and add serial number to fake Apple server (for VPP APIs).
	ipadosHostNoTeam, ipadosClientDeviceNoTeam := s.createAppleMobileHostThenEnrollMDM("ipados")
	s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, ipadosClientDeviceNoTeam.SerialNumber)

	t.Run("ipad-on-no-team", func(t *testing.T) {
		vppAutoUpdateTest(t, &fleet.Team{ID: 0}, ipadosHostNoTeam, ipadosClientDeviceNoTeam)
	})

	ipadHostNoTeam, ipodClientDeviceNoTeam := s.createIpodHostThenEnrollMDM()
	s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, ipodClientDeviceNoTeam.SerialNumber)
	t.Run("ipod-on-no-team", func(t *testing.T) {
		vppAutoUpdateTest(t, &fleet.Team{ID: 0}, ipadHostNoTeam, ipodClientDeviceNoTeam)
	})
}

// Test for this special-case bugfix:
// https://github.com/fleetdm/fleet/issues/37290
func (s *integrationMDMTestSuite) TestVPPAppInstallVerificationXcodeSpecialCase() {
	t := s.T()
	s.setSkipWorkerJobs(t)

	var newTeamResp teamResponse
	s.DoJSON("POST", "/api/latest/fleet/fleets", &createTeamRequest{Name: new("Team 1")}, http.StatusOK, &newTeamResp)
	team := newTeamResp.Team

	s.setVPPTokenForTeam(team.ID)

	// Reset the VPP proxy data to what it was before this test
	s.registerResetVPPProxyData(t)

	s.appleVPPProxySrvData = map[string]string{
		"1": `{"id": "1", "attributes": {"name": "Xcode", "platformAttributes": {"osx": {"bundleId": "com.apple.dt.Xcode", "artwork": {"url": "https://example.com/images/1/{w}x{h}.{f}"}, "latestVersionInfo": {"versionDisplay": "1.0.0"}}}, "deviceFamilies": ["mac"]}}`,
		"2": `{"id": "2", "attributes": {"name": "App 2", "platformAttributes": {"osx": {"bundleId": "b-2", "artwork": {"url": "https://example.com/images/2/{w}x{h}.{f}"}, "latestVersionInfo": {"versionDisplay": "2.0.0"}}}, "deviceFamilies": ["mac"]}}`,
	}

	// Add apps targeting macOS to the team
	appXcode := &fleet.VPPApp{
		VPPAppTeam: fleet.VPPAppTeam{
			VPPAppID: fleet.VPPAppID{
				AdamID:   "1",
				Platform: fleet.MacOSPlatform,
			},
		},
		Name:             "Xcode",
		BundleIdentifier: "com.apple.dt.Xcode",
		IconURL:          "https://example.com/images/1/512x512.png",
		LatestVersion:    "1.0.0",
	}

	app2 := &fleet.VPPApp{
		VPPAppTeam: fleet.VPPAppTeam{
			VPPAppID: fleet.VPPAppID{
				AdamID:   "2",
				Platform: fleet.MacOSPlatform,
			},
		},
		Name:             "App 2",
		BundleIdentifier: "b-2",
		IconURL:          "https://example.com/images/2/512x512.png",
		LatestVersion:    "2.0.0",
	}

	var addAppResp addAppStoreAppResponse
	s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{TeamID: &team.ID, AppStoreID: appXcode.AdamID, SelfService: true}, http.StatusOK, &addAppResp)
	s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{TeamID: &team.ID, AppStoreID: app2.AdamID, SelfService: false}, http.StatusOK, &addAppResp)

	// list the software titles to get the title IDs
	var listSw listSoftwareTitlesResponse
	s.DoJSON("GET", "/api/latest/fleet/software/titles", nil, http.StatusOK, &listSw, "fleet_id", fmt.Sprint(team.ID), "available_for_install", "true")
	var appXcodeTitleID, app2TitleID uint
	for _, sw := range listSw.SoftwareTitles {
		require.Len(t, sw.AppStoreApps, 1)
		switch sw.Name {
		case appXcode.Name:
			appXcodeTitleID = sw.ID
		case app2.Name:
			app2TitleID = sw.ID
		}
	}

	// create a host that will receive the VPP install commands
	mdmHost, mdmDevice := createHostThenEnrollMDM(s.ds, s.server.URL, t)
	setOrbitEnrollment(t, mdmHost, s.ds)
	s.awaitRunAppleMDMWorkerSchedule()
	s.runWorker()
	checkInstallFleetdCommandSent(t, mdmDevice, true)

	// Add serial number to our fake Apple server
	s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, mdmHost.HardwareSerial)
	s.Do("POST", "/api/latest/fleet/hosts/transfer",
		&addHostsToTeamRequest{HostIDs: []uint{mdmHost.ID}, TeamID: &team.ID}, http.StatusOK)

	// trigger install of Xcode
	installResp := installSoftwareResponse{}
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", mdmHost.ID, appXcodeTitleID), &installSoftwareRequest{},
		http.StatusAccepted, &installResp)

	// check that it starts polling with ManagedOnly=true, and switches to ManagedOnly=false once it stops reporting it as Installing
	processInstallAppCmds := func(device *mdmtest.TestAppleMDMClient, appList []fleet.Software, expectManagedOnly bool, expectCommands ...string) {
		s.runWorkerWithVPPVerifyJobsDue()
		cmd, err := device.Idle()
		require.NoError(t, err)

		expectedCommandsSet := make(map[string]bool, len(expectCommands))
		for _, ec := range expectCommands {
			expectedCommandsSet[ec] = true
		}

		requestTypeSeen := make(map[string]bool)
		for cmd != nil {
			requestTypeSeen[cmd.Command.RequestType] = true

			var fullCmd micromdm.CommandPayload
			switch cmd.Command.RequestType {
			case "InstalledApplicationList":
				if !expectedCommandsSet["InstalledApplicationList"] {
					require.Fail(t, "unexpected MDM command on client", cmd.Command.RequestType)
				}

				require.NoError(t, plist.Unmarshal(cmd.Raw, &fullCmd))
				require.Equal(t, expectManagedOnly, fullCmd.Command.InstalledApplicationList.ManagedAppsOnly)
				cmd, err = device.AcknowledgeInstalledApplicationList(
					device.UUID,
					cmd.CommandUUID,
					appList,
				)
				require.NoError(t, err)

			case "InstallApplication":
				if !expectedCommandsSet["InstallApplication"] {
					require.Fail(t, "unexpected MDM command on client", cmd.Command.RequestType)
				}

				cmd, err = device.Acknowledge(cmd.CommandUUID)
				require.NoError(t, err)

			default:
				require.Fail(t, "unexpected MDM command on client", cmd.Command.RequestType)
			}
		}

		for ec := range expectedCommandsSet {
			require.True(t, requestTypeSeen[ec], "expected %s command", ec)
		}
	}

	// first iteration, only the command to install the application
	processInstallAppCmds(mdmDevice, nil, true, "InstallApplication")

	// second iteration, return Xcode as installing
	processInstallAppCmds(mdmDevice,
		[]fleet.Software{
			{
				Name:             appXcode.Name,
				BundleIdentifier: appXcode.BundleIdentifier,
				Version:          appXcode.LatestVersion,
				Installed:        false, // installing
			},
		}, true, "InstalledApplicationList")

	// third iteration, stop returning Xcode
	processInstallAppCmds(mdmDevice,
		[]fleet.Software{}, true, "InstalledApplicationList")

	// fourth iteration, apps requested with non-managed too, to verify Xcode
	processInstallAppCmds(mdmDevice,
		[]fleet.Software{
			{
				Name:             appXcode.Name,
				BundleIdentifier: appXcode.BundleIdentifier,
				Version:          appXcode.LatestVersion,
				Installed:        true,
			},
			{
				Name:             "other",
				BundleIdentifier: "some.bundle",
				Version:          "1.2",
				Installed:        true,
			},
		}, false, "InstalledApplicationList")

	// check that it is properly verified as installed
	var listResp listHostsResponse
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listResp, "software_status", "installed", "fleet_id", fmt.Sprint(team.ID),
		"software_title_id", fmt.Sprint(appXcodeTitleID))
	require.Len(t, listResp.Hosts, 1)
	require.Equal(t, listResp.Hosts[0].ID, mdmHost.ID)

	var countResp countHostsResponse
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &countResp, "software_status", "installed", "fleet_id",
		fmt.Sprint(team.ID), "software_title_id", fmt.Sprint(appXcodeTitleID))
	require.Equal(t, 1, countResp.Count)

	// trigger install of app2
	installResp = installSoftwareResponse{}
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", mdmHost.ID, app2TitleID), &installSoftwareRequest{},
		http.StatusAccepted, &installResp)

	// first iteration, install app2
	processInstallAppCmds(mdmDevice, []fleet.Software{}, true, "InstallApplication")

	// second iteration, return app2 as installing
	processInstallAppCmds(mdmDevice,
		[]fleet.Software{
			{
				Name:             app2.Name,
				BundleIdentifier: app2.BundleIdentifier,
				Version:          app2.LatestVersion,
				Installed:        false, // installing
			},
		}, true, "InstalledApplicationList")

	// third iteration, do not return app2, which should not trigger the Xcode special-case
	processInstallAppCmds(mdmDevice, []fleet.Software{}, true, "InstalledApplicationList")

	// fourth iteration, return app2 as installed, still only managed apps were requested
	processInstallAppCmds(mdmDevice,
		[]fleet.Software{
			{
				Name:             app2.Name,
				BundleIdentifier: app2.BundleIdentifier,
				Version:          app2.LatestVersion,
				Installed:        true,
			},
		}, true, "InstalledApplicationList")

	// check that it is properly verified as installed
	listResp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listResp, "software_status", "installed", "fleet_id", fmt.Sprint(team.ID),
		"software_title_id", fmt.Sprint(app2TitleID))
	require.Len(t, listResp.Hosts, 1)
	require.Equal(t, listResp.Hosts[0].ID, mdmHost.ID)

	// trigger install of both apps together on a different host
	mdmHost2, mdmDevice2 := createHostThenEnrollMDM(s.ds, s.server.URL, t)
	mdmHost2.OrbitNodeKey = ptr.String(setOrbitEnrollment(t, mdmHost2, s.ds))
	s.awaitRunAppleMDMWorkerSchedule()
	s.runWorker()
	checkInstallFleetdCommandSent(t, mdmDevice2, true)

	s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, mdmHost2.HardwareSerial)
	s.Do("POST", "/api/latest/fleet/hosts/transfer",
		&addHostsToTeamRequest{HostIDs: []uint{mdmHost2.ID}, TeamID: &team.ID}, http.StatusOK)

	// enqueue a script execution first, so that when it's marked as executed, both
	// vpp app installs activate at the same time (VPP app installs get batch-activated
	// when they are consecutive in the upcoming queue)
	var runResp fleet.RunScriptResponse
	s.DoJSON("POST", "/api/latest/fleet/scripts/run", fleet.HostScriptRequestPayload{HostID: mdmHost2.ID, ScriptContents: "echo"}, http.StatusAccepted, &runResp)

	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", mdmHost2.ID, appXcodeTitleID), &installSoftwareRequest{},
		http.StatusAccepted, &installResp)
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", mdmHost2.ID, app2TitleID), &installSoftwareRequest{},
		http.StatusAccepted, &installResp)

	// check the host's upcoming activities, should be the script and 2 VPP app installs
	var hostActivitiesResp listHostUpcomingActivitiesResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/activities/upcoming", mdmHost2.ID),
		nil, http.StatusOK, &hostActivitiesResp)
	require.Len(t, hostActivitiesResp.Activities, 3)
	require.Equal(t, fleet.ActivityTypeRanScript{}.ActivityName(), hostActivitiesResp.Activities[0].Type)
	require.Equal(t, fleet.ActivityInstalledAppStoreApp{}.ActivityName(), hostActivitiesResp.Activities[1].Type)
	require.Equal(t, fleet.ActivityInstalledAppStoreApp{}.ActivityName(), hostActivitiesResp.Activities[2].Type)
	scriptExecID := hostActivitiesResp.Activities[0].UUID

	// set a result for the script, activating the 2 VPP installs next
	var orbitPostScriptResp fleet.OrbitPostScriptResultResponse
	s.DoJSON("POST", "/api/fleet/orbit/scripts/result",
		json.RawMessage(fmt.Sprintf(`{"orbit_node_key": %q, "execution_id": %q, "exit_code": 0, "output": "ok"}`, *mdmHost2.OrbitNodeKey, scriptExecID)),
		http.StatusOK, &orbitPostScriptResp)

	// first iteration, install app2 and Xcode, report both as installing
	processInstallAppCmds(mdmDevice2,
		[]fleet.Software{
			{
				Name:             appXcode.Name,
				BundleIdentifier: appXcode.BundleIdentifier,
				Version:          appXcode.LatestVersion,
				Installed:        false, // installing
			},
			{
				Name:             app2.Name,
				BundleIdentifier: app2.BundleIdentifier,
				Version:          app2.LatestVersion,
				Installed:        false, // installing
			},
		}, true, "InstallApplication", "InstalledApplicationList")

	// second iteration, return app2 and Xcode as installing, no install command sent
	processInstallAppCmds(mdmDevice2,
		[]fleet.Software{
			{
				Name:             appXcode.Name,
				BundleIdentifier: appXcode.BundleIdentifier,
				Version:          appXcode.LatestVersion,
				Installed:        false, // installing
			},
			{
				Name:             app2.Name,
				BundleIdentifier: app2.BundleIdentifier,
				Version:          app2.LatestVersion,
				Installed:        false, // installing
			},
		}, true, "InstalledApplicationList")

	// third iteration, return app2 as installed, Xcode removed
	processInstallAppCmds(mdmDevice2,
		[]fleet.Software{
			{
				Name:             app2.Name,
				BundleIdentifier: app2.BundleIdentifier,
				Version:          app2.LatestVersion,
				Installed:        true,
			},
		}, true, "InstalledApplicationList")

	// fourth iteration, return Xcode and app2 as installed, not-managed-only requested
	processInstallAppCmds(mdmDevice2,
		[]fleet.Software{
			{
				Name:             app2.Name,
				BundleIdentifier: app2.BundleIdentifier,
				Version:          app2.LatestVersion,
				Installed:        true,
			},
			{
				Name:             appXcode.Name,
				BundleIdentifier: appXcode.BundleIdentifier,
				Version:          appXcode.LatestVersion,
				Installed:        true,
			},
		}, false, "InstalledApplicationList")

	// check that both are properly verified as installed
	listResp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listResp, "software_status", "installed", "fleet_id", fmt.Sprint(team.ID),
		"software_title_id", fmt.Sprint(app2TitleID), "order_key", "id")
	require.Len(t, listResp.Hosts, 2)
	require.Equal(t, listResp.Hosts[0].ID, mdmHost.ID)
	require.Equal(t, listResp.Hosts[1].ID, mdmHost2.ID)

	listResp = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listResp, "software_status", "installed", "fleet_id", fmt.Sprint(team.ID),
		"software_title_id", fmt.Sprint(appXcodeTitleID), "order_key", "id")
	require.Len(t, listResp.Hosts, 2)
	require.Equal(t, listResp.Hosts[0].ID, mdmHost.ID)
	require.Equal(t, listResp.Hosts[1].ID, mdmHost2.ID)
}

// The refetch that follows a verified install must respect the host's
// enrollment type, like the hourly cron and the manual refetch do.
func (s *integrationMDMTestSuite) TestVPPInstallRefetchManagedAppsOnlyForBYODiDevices() {
	t := s.T()
	s.setSkipWorkerJobs(t)
	ctx := t.Context()

	var newTeamResp teamResponse
	teamPayload := fleet.TeamPayload{Name: new("Managed apps only")}
	s.DoJSON("POST", "/api/latest/fleet/fleets", &createTeamRequest{TeamPayload: teamPayload}, http.StatusOK, &newTeamResp)
	team := newTeamResp.Team
	s.setVPPTokenForTeam(team.ID)

	s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps",
		&addAppStoreAppRequest{TeamID: &team.ID, AppStoreID: "3", Platform: fleet.IPadOSPlatform},
		http.StatusOK, &addAppStoreAppResponse{})

	var listSw listSoftwareTitlesResponse
	s.DoJSON("GET", "/api/latest/fleet/software/titles", nil, http.StatusOK, &listSw, "fleet_id", fmt.Sprint(team.ID),
		"available_for_install", "true")
	var titleID uint
	for _, sw := range listSw.SoftwareTitles {
		if sw.Source == "ipados_apps" {
			titleID = sw.ID
		}
	}
	require.NotZero(t, titleID)

	managedApp := fleet.Software{Name: "App 3", BundleIdentifier: "c-3", Version: "3.0.0", Installed: true}
	personalApp := fleet.Software{Name: "PersonalGame", BundleIdentifier: "com.example.personalgame", Version: "9.9.9", Installed: true}

	for _, tc := range []struct {
		name             string
		installedFromDEP bool
	}{
		{"manual enrollment", false},
		{"automatic enrollment", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			host, device := s.createAppleMobileHostThenEnrollMDM("ipados")
			require.NoError(t, s.ds.SetOrUpdateMDMData(ctx, host.ID, false, true, s.server.URL, tc.installedFromDEP, "", "", fleet.PersonalEnrollmentTypeNone))
			s.awaitRunAppleMDMWorkerSchedule()
			s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, device.SerialNumber)
			s.Do("POST", "/api/latest/fleet/hosts/transfer",
				&addHostsToTeamRequest{HostIDs: []uint{host.ID}, TeamID: &team.ID}, http.StatusOK)

			// Report the personal app only when the command didn't ask for
			// managed apps, the way a real device does.
			var refetchManagedOnly *bool
			drain := func() {
				cmd, err := device.Idle()
				require.NoError(t, err)
				for cmd != nil {
					switch cmd.Command.RequestType {
					case "InstalledApplicationList":
						var fullCmd micromdm.CommandPayload
						require.NoError(t, plist.Unmarshal(cmd.Raw, &fullCmd))
						require.NotNil(t, fullCmd.Command.InstalledApplicationList)
						managedOnly := fullCmd.Command.InstalledApplicationList.ManagedAppsOnly
						reported := []fleet.Software{managedApp}
						if !managedOnly {
							reported = append(reported, personalApp)
						}
						if strings.HasPrefix(cmd.CommandUUID, fleet.RefetchAppsCommandUUIDPrefix) {
							refetchManagedOnly = &managedOnly
						}
						cmd, err = device.AcknowledgeInstalledApplicationList(device.UUID, cmd.CommandUUID, reported)
						require.NoError(t, err)
					default:
						cmd, err = device.Acknowledge(cmd.CommandUUID)
						require.NoError(t, err)
					}
				}
			}

			s.runWorker()
			drain()

			s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", host.ID, titleID),
				&installSoftwareRequest{}, http.StatusAccepted, &installSoftwareResponse{})

			for range 5 {
				s.runWorker()
				drain()
				if refetchManagedOnly != nil {
					break
				}
			}
			require.NotNil(t, refetchManagedOnly, "no refetch apps command was sent")
			require.Equal(t, !tc.installedFromDEP, *refetchManagedOnly)

			var getHostSw getHostSoftwareResponse
			s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/software", host.ID), nil, http.StatusOK, &getHostSw)
			var names []string
			for _, sw := range getHostSw.Software {
				names = append(names, sw.Name)
			}
			require.Contains(t, names, managedApp.Name)
			if tc.installedFromDEP {
				require.Contains(t, names, personalApp.Name)
			} else {
				require.NotContains(t, names, personalApp.Name)
			}
		})
	}
}

// uploadVPPToken uploads a VPP token and returns it with the bearer Fleet sends
// to Apple for it, which is the uploaded file's base64 content. vpp_tokens.location
// is unique, so each upload needs its own location.
func (s *integrationMDMTestSuite) uploadVPPToken(secret, location, orgName string) (tok *fleet.VPPTokenDB, bearer string) {
	s.appleVPPConfigSrvConfig.Location = location
	expDate := time.Now().Add(200 * time.Hour).UTC().Round(time.Second).Format(fleet.VPPTimeFormat)
	tokenJSON := fmt.Sprintf(`{"expDate":"%s","token":"%s","orgName":"%s"}`, expDate, secret, orgName)
	bearer = base64.StdEncoding.EncodeToString([]byte(tokenJSON))
	var res uploadVPPTokenResponse
	s.uploadDataViaForm("/api/latest/fleet/vpp_tokens", "token", "token.vpptoken", []byte(bearer), http.StatusAccepted, "", &res)
	return res.Token, bearer
}

func (s *integrationMDMTestSuite) TestVPPInstallUsesAppToken() {
	t := s.T()
	ctx := t.Context()
	s.setSkipWorkerJobs(t)

	var newTeamResp teamResponse
	s.DoJSON("POST", "/api/latest/fleet/fleets", &createTeamRequest{Name: new("Two tokens fleet")}, http.StatusOK, &newTeamResp)
	team := newTeamResp.Team

	origLocation := s.appleVPPConfigSrvConfig.Location
	t.Cleanup(func() { s.appleVPPConfigSrvConfig.Location = origLocation })
	dev_mode.SetOverride("FLEET_DEV_VPP_URL", s.appleVPPConfigSrv.URL, t)

	uploadToken := func(secret, location string) (id uint, bearer string) {
		tok, bearer := s.uploadVPPToken(secret, location, "Fleet Device Management Inc.")
		return tok.ID, bearer
	}
	tokenAID, bearerA := uploadToken("token-a-secret", "Location A")
	tokenBID, bearerB := uploadToken("token-b-secret", "Location B")

	// Both tokens go to the same fleet.
	var resPatchVPP patchVPPTokensTeamsResponse
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/vpp_tokens/%d/fleets", tokenAID), patchVPPTokensTeamsRequest{TeamIDs: []uint{team.ID}}, http.StatusOK, &resPatchVPP)
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/vpp_tokens/%d/fleets", tokenBID), patchVPPTokensTeamsRequest{TeamIDs: []uint{team.ID}}, http.StatusOK, &resPatchVPP)

	// App 2 is an iOS app and app 3 an iPadOS app. App X is added from token A and app Y from token B.
	const adamX, adamY = "2", "3"
	platformByAdamID := map[string]fleet.InstallableDevicePlatform{adamX: fleet.IOSPlatform, adamY: fleet.IPadOSPlatform}
	tokenIDByAdamID := map[string]uint{adamX: tokenAID, adamY: tokenBID}
	for adamID, platform := range platformByAdamID {
		s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{TeamID: &team.ID, AppStoreID: adamID, Platform: platform, VPPTokenID: new(tokenIDByAdamID[adamID])}, http.StatusOK, &addAppStoreAppResponse{})
	}
	var listSw listSoftwareTitlesResponse
	s.DoJSON("GET", "/api/latest/fleet/software/titles", nil, http.StatusOK, &listSw, "fleet_id", fmt.Sprint(team.ID), "available_for_install", "true")
	titleIDByAdamID := make(map[string]uint)
	for _, sw := range listSw.SoftwareTitles {
		require.Len(t, sw.AppStoreApps, 1)
		titleIDByAdamID[sw.AppStoreApps[0].AppStoreID] = sw.ID
	}
	require.Len(t, titleIDByAdamID, 2)

	// A host with an install in flight queues later installs behind it, so each step uses its own host.
	newHost := func(platform fleet.InstallableDevicePlatform) *fleet.Host {
		host, device := s.createAppleMobileHostThenEnrollMDM(string(platform))
		s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, device.SerialNumber)
		s.Do("POST", "/api/latest/fleet/hosts/transfer", &addHostsToTeamRequest{HostIDs: []uint{host.ID}, TeamID: &team.ID}, http.StatusOK)
		return host
	}
	installApp := func(host *fleet.Host, adamID string, wantStatus int) []byte {
		r := s.Do("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", host.ID, titleIDByAdamID[adamID]), &installSoftwareRequest{}, wantStatus)
		defer r.Body.Close()
		b, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		return b
	}
	snapshot := func() int { return len(s.appleVPPConfigSrvConfig.AuthCalls) }
	// requireNewAuthCall asserts the one call the mock server received since the
	// snapshot used the given token.
	requireNewAuthCall := func(since int, suffix, bearer string) {
		t.Helper()
		calls := s.appleVPPConfigSrvConfig.AuthCalls[since:]
		require.Len(t, calls, 1)
		require.True(t, strings.HasSuffix(calls[0].Path, suffix), calls[0].Path)
		require.Equal(t, "Bearer "+bearer, calls[0].Authorization)
	}
	installRowToken := func(host *fleet.Host, adamID string) (cmdUUID string, tokenID *uint) {
		var row struct {
			CommandUUID string `db:"command_uuid"`
			TokenID     *uint  `db:"vpp_token_id"`
		}
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &row, `SELECT command_uuid, vpp_token_id FROM host_vpp_software_installs WHERE host_id = ? AND adam_id = ?`, host.ID, adamID)
		})
		return row.CommandUUID, row.TokenID
	}

	// Installing each app associates a seat with its own token, and the install row records it.
	hostX := newHost(fleet.IOSPlatform)
	before := snapshot()
	installApp(hostX, adamX, http.StatusAccepted)
	requireNewAuthCall(before, "/associate", bearerA)
	_, gotTokenID := installRowToken(hostX, adamX)
	require.NotNil(t, gotTokenID)
	require.Equal(t, tokenAID, *gotTokenID)

	hostY := newHost(fleet.IPadOSPlatform)
	before = snapshot()
	installApp(hostY, adamY, http.StatusAccepted)
	requireNewAuthCall(before, "/associate", bearerB)
	cmdUUIDY, gotTokenID := installRowToken(hostY, adamY)
	require.NotNil(t, gotTokenID)
	require.Equal(t, tokenBID, *gotTokenID)

	// Canceling the Y install releases its seat on token B, not on the fleet's first token.
	before = snapshot()
	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d/activities/upcoming/%s", hostY.ID, cmdUUIDY), nil, http.StatusNoContent)
	requireNewAuthCall(before, "/disassociate", bearerB)

	// An expired token only blocks the apps bound to it.
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE vpp_tokens SET renew_at = ? WHERE id = ?`, time.Now().Add(-time.Hour), tokenBID)
		return err
	})
	before = snapshot()
	body := installApp(newHost(fleet.IPadOSPlatform), adamY, http.StatusUnprocessableEntity)
	require.Contains(t, string(body), `Couldn't install. VPP token \"Location B\" is expired. Please renew it and try again.`)
	require.Equal(t, before, snapshot(), "no Apple call may happen for an expired token")

	before = snapshot()
	installApp(newHost(fleet.IOSPlatform), adamX, http.StatusAccepted)
	requireNewAuthCall(before, "/associate", bearerA)
}

func (s *integrationMDMTestSuite) TestAppStoreAppsManyTokens() {
	t := s.T()
	ctx := t.Context()
	s.setSkipWorkerJobs(t)

	var teamResp teamResponse
	s.DoJSON("POST", "/api/latest/fleet/fleets", &createTeamRequest{Name: new("Many tokens fleet")}, http.StatusOK, &teamResp)
	team := teamResp.Team
	teamResp = teamResponse{}
	s.DoJSON("POST", "/api/latest/fleet/fleets", &createTeamRequest{Name: new("One token fleet")}, http.StatusOK, &teamResp)
	oneTokenTeam := teamResp.Team

	origLocation := s.appleVPPConfigSrvConfig.Location
	t.Cleanup(func() {
		s.appleVPPConfigSrvConfig.Location = origLocation
		s.appleVPPConfigSrvConfig.AssetsByBearer = nil
	})
	dev_mode.SetOverride("FLEET_DEV_VPP_URL", s.appleVPPConfigSrv.URL, t)

	// App 8801 is an iOS app, in addition to the mock's macOS app 1, iOS/iPadOS/macOS app 2 and iPadOS app 3.
	s.registerResetVPPProxyData(t)
	s.appleVPPProxySrvData = maps.Clone(s.appleVPPProxySrvData)
	s.appleVPPProxySrvData["8801"] = `{"id": "8801", "attributes": {"name": "Canva", "platformAttributes": {"ios": {"bundleId": "canva-8801", "artwork": {"url": "https://example.com/images/8801/{w}x{h}.{f}"}, "latestVersionInfo": {"versionDisplay": "1.0.0"}}}, "deviceFamilies": ["iphone"]}}`

	// Org names sort in the opposite order of the token ids, so id order differs from org name order.
	usTok, bearerUS := s.uploadVPPToken("token-us-secret", "Acme US", "Zeta Corp")
	jpTok, bearerJP := s.uploadVPPToken("token-jp-secret", "Acme Japan", "Alpha KK")
	asset := func(adamID string) vpp.Asset {
		return vpp.Asset{AdamID: adamID, PricingParam: "STDQ", AvailableCount: 5}
	}
	s.appleVPPConfigSrvConfig.AssetsByBearer = map[string][]vpp.Asset{
		bearerUS: {asset("1"), asset("2")},
		bearerJP: {asset("2"), asset("3"), asset("8801")},
	}

	// Token responses carry created_at, and the list is in id order.
	require.NotNil(t, usTok.CreatedAt)
	require.NotNil(t, jpTok.CreatedAt)
	s.appleVPPConfigSrvConfig.Location = usTok.Location
	var renewResp uploadVPPTokenResponse
	s.uploadDataViaFormWithVerb(fmt.Sprintf("/api/latest/fleet/vpp_tokens/%d/renew", usTok.ID), "PATCH", "token", "token.vpptoken",
		[]byte(bearerUS), http.StatusAccepted, "", &renewResp)
	require.NotNil(t, renewResp.Token.CreatedAt)
	require.True(t, usTok.CreatedAt.Equal(*renewResp.Token.CreatedAt))

	// The one token fleet only has the JP token.
	for tokenID, fleetIDs := range map[uint][]uint{usTok.ID: {team.ID}, jpTok.ID: {team.ID, oneTokenTeam.ID}} {
		var patchResp patchVPPTokensTeamsResponse
		s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/vpp_tokens/%d/fleets", tokenID), map[string]any{"fleets": fleetIDs}, http.StatusOK, &patchResp)
		require.NotNil(t, patchResp.Token.CreatedAt)
	}
	var listTokens getVPPTokensResponse
	s.DoJSON("GET", "/api/latest/fleet/vpp_tokens", nil, http.StatusOK, &listTokens)
	require.Len(t, listTokens.Tokens, 2)
	require.Equal(t, usTok.ID, listTokens.Tokens[0].ID)
	require.Equal(t, jpTok.ID, listTokens.Tokens[1].ID)
	require.NotNil(t, listTokens.Tokens[0].CreatedAt)
	require.NotNil(t, listTokens.Tokens[1].CreatedAt)

	// Updating the fleets of a missing token or to a missing fleet is a 404.
	for _, tc := range []struct {
		path    string
		fleets  []uint
		wantErr string
	}{
		{"/api/latest/fleet/vpp_tokens/99/fleets", []uint{team.ID}, "Couldn't edit. VPP token with ID 99 doesn't exist."},
		{"/api/latest/fleet/vpp_tokens/99/fleets", nil, "Couldn't edit. VPP token with ID 99 doesn't exist."},
		{fmt.Sprintf("/api/latest/fleet/vpp_tokens/%d/fleets", jpTok.ID), []uint{team.ID, 99999}, "Couldn't edit. Fleet with ID 99999 doesn't exist."},
	} {
		r := s.Do("PATCH", tc.path, map[string]any{"fleets": tc.fleets}, http.StatusNotFound)
		require.Contains(t, extractServerErrorText(r.Body), tc.wantErr)
	}

	const (
		appsPath  = "/api/latest/fleet/software/app_store_apps"
		listCopy  = "Couldn't list apps. This fleet has more than one VPP token. Please specify vpp_token_id."
		addCopy   = "Couldn't add software. This fleet has more than one VPP token. Please specify vpp_token_id."
		macApp    = "1"
		bothApp   = "2"
		iPadApp   = "3"
		iPhoneApp = "8801"
	)
	listApps := func(fleetID, tokenID uint) []string {
		t.Helper()
		var res getAppStoreAppsResponse
		s.DoJSON("GET", appsPath, nil, http.StatusOK, &res, "fleet_id", fmt.Sprint(fleetID), "vpp_token_id", fmt.Sprint(tokenID))
		var got []string
		for _, a := range res.AppStoreApps {
			got = append(got, fmt.Sprintf("%s/%s", a.AdamID, a.Platform))
		}
		slices.Sort(got)
		return got
	}
	addApp := func(adamID string, platform fleet.InstallableDevicePlatform, tokenID *uint, name string) addAppStoreAppResponse {
		t.Helper()
		var res addAppStoreAppResponse
		s.DoJSON("POST", appsPath, &addAppStoreAppRequest{TeamID: &team.ID, AppStoreID: adamID, Platform: platform, VPPTokenID: tokenID, Name: name}, http.StatusOK, &res)
		return res
	}
	requireAddError := func(adamID string, platform fleet.InstallableDevicePlatform, tokenID *uint, name string, wantStatus int, wantErr string) {
		t.Helper()
		r := s.Do("POST", appsPath, &addAppStoreAppRequest{TeamID: &team.ID, AppStoreID: adamID, Platform: platform, VPPTokenID: tokenID, Name: name}, wantStatus)
		require.Contains(t, extractServerErrorText(r.Body), wantErr)
	}
	boundTokenIDs := func(adamID string, platform fleet.InstallableDevicePlatform) []uint {
		t.Helper()
		var ids []uint
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &ids, `SELECT vpp_token_id FROM vpp_apps_teams WHERE team_id = ? AND adam_id = ? AND platform = ?`, team.ID, adamID, platform)
		})
		return ids
	}

	// Listing needs a token on a fleet with two, and returns the assets of the chosen token.
	r := s.Do("GET", appsPath, nil, http.StatusUnprocessableEntity, "fleet_id", fmt.Sprint(team.ID))
	require.Contains(t, extractServerErrorText(r.Body), listCopy)
	require.Equal(t, []string{"1/darwin", "2/darwin", "2/ios", "2/ipados"}, listApps(team.ID, usTok.ID))
	require.Equal(t, []string{"2/darwin", "2/ios", "2/ipados", "3/ipados", "8801/ios"}, listApps(team.ID, jpTok.ID))

	// A fleet with one token lists with and without the token id.
	var res getAppStoreAppsResponse
	s.DoJSON("GET", appsPath, nil, http.StatusOK, &res, "fleet_id", fmt.Sprint(oneTokenTeam.ID))
	require.Len(t, res.AppStoreApps, 5)
	require.Len(t, listApps(oneTokenTeam.ID, jpTok.ID), 5)
	r = s.Do("GET", appsPath, nil, http.StatusUnprocessableEntity, "fleet_id", fmt.Sprint(oneTokenTeam.ID), "vpp_token_id", fmt.Sprint(usTok.ID))
	require.Contains(t, extractServerErrorText(r.Body), `Couldn't list apps. VPP token "Acme US" isn't assigned to this fleet.`)

	// Adding needs a token on a fleet with two, and binds the app to the chosen token.
	requireAddError(iPadApp, fleet.IPadOSPlatform, nil, "", http.StatusUnprocessableEntity, addCopy)
	addApp(iPadApp, fleet.IPadOSPlatform, &jpTok.ID, "")
	require.Equal(t, []uint{jpTok.ID}, boundTokenIDs(iPadApp, fleet.IPadOSPlatform))

	// An iOS app added from US is hidden from JP's list for iOS only.
	addApp(bothApp, fleet.IOSPlatform, &usTok.ID, "")
	require.Equal(t, []uint{usTok.ID}, boundTokenIDs(bothApp, fleet.IOSPlatform))
	require.Equal(t, []string{"2/darwin", "2/ipados", "8801/ios"}, listApps(team.ID, jpTok.ID))
	require.Equal(t, []string{"1/darwin", "2/darwin", "2/ipados"}, listApps(team.ID, usTok.ID))

	// A new version of an app inherits its token, and can't name another one.
	canva := addApp(iPhoneApp, fleet.IOSPlatform, &jpTok.ID, "")
	addApp(iPhoneApp, fleet.IOSPlatform, nil, "Test")
	require.Equal(t, []uint{jpTok.ID, jpTok.ID}, boundTokenIDs(iPhoneApp, fleet.IOSPlatform))
	requireAddError(iPhoneApp, fleet.IOSPlatform, &usTok.ID, "Staging", http.StatusConflict,
		`Couldn't add software. Canva (iOS) is already added to this fleet from the "Acme Japan" VPP token.`)

	// The software title carries the token only when a fleet is given.
	var titleResp getSoftwareTitleResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/software/titles/%d", canva.TitleID), nil, http.StatusOK, &titleResp, "fleet_id", fmt.Sprint(team.ID))
	require.Len(t, titleResp.SoftwareTitle.AppStoreApps, 2)
	require.Equal(t, &fleet.VPPTokenSummary{ID: jpTok.ID, OrgName: "Alpha KK", Location: "Acme Japan", CountryCode: jpTok.CountryCode},
		titleResp.SoftwareTitle.AppStoreApps[0].VPPToken)
	titleResp = getSoftwareTitleResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/software/titles/%d", canva.TitleID), nil, http.StatusOK, &titleResp)
	require.Nil(t, titleResp.SoftwareTitle.AppStoreApps)

	// Installing the JP app associates the license with the JP token, and the activities carry it.
	wantToken := &fleet.ActivityVPPToken{ID: jpTok.ID, Location: "Acme Japan", CountryCode: jpTok.CountryCode}
	requireActivityToken := func(details *json.RawMessage) {
		t.Helper()
		require.NotNil(t, details)
		var d struct {
			VPPToken *fleet.ActivityVPPToken `json:"vpp_token"`
		}
		require.NoError(t, json.Unmarshal(*details, &d))
		require.Equal(t, wantToken, d.VPPToken)
	}
	var ipadTitles listSoftwareTitlesResponse
	s.DoJSON("GET", "/api/latest/fleet/software/titles", nil, http.StatusOK, &ipadTitles, "fleet_id", fmt.Sprint(team.ID), "query", "App 3")
	require.Len(t, ipadTitles.SoftwareTitles, 1)

	host, device := s.createAppleMobileHostThenEnrollMDM(string(fleet.IPadOSPlatform))
	s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, device.SerialNumber)
	s.Do("POST", "/api/latest/fleet/hosts/transfer", &addHostsToTeamRequest{HostIDs: []uint{host.ID}, TeamID: &team.ID}, http.StatusOK)
	before := len(s.appleVPPConfigSrvConfig.AuthCalls)
	s.Do("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", host.ID, ipadTitles.SoftwareTitles[0].ID), &installSoftwareRequest{}, http.StatusAccepted)
	calls := s.appleVPPConfigSrvConfig.AuthCalls[before:]
	require.Len(t, calls, 1)
	require.True(t, strings.HasSuffix(calls[0].Path, "/associate"), calls[0].Path)
	require.Equal(t, "Bearer "+bearerJP, calls[0].Authorization)

	var upcoming listHostUpcomingActivitiesResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/activities/upcoming", host.ID), nil, http.StatusOK, &upcoming)
	require.Len(t, upcoming.Activities, 1)
	require.Equal(t, fleet.ActivityInstalledAppStoreApp{}.ActivityName(), upcoming.Activities[0].Type)
	requireActivityToken(upcoming.Activities[0].Details)

	s.awaitRunAppleMDMWorkerSchedule()
	s.runWorker()
	cmd, err := device.Idle()
	require.NoError(t, err)
	require.NotNil(t, cmd)
	require.Equal(t, "InstallApplication", cmd.Command.RequestType)
	cmd, err = device.Acknowledge(cmd.CommandUUID)
	require.NoError(t, err)
	require.Nil(t, cmd)
	s.runWorker()
	cmd, err = device.Idle()
	require.NoError(t, err)
	require.NotNil(t, cmd)
	require.Equal(t, "InstalledApplicationList", cmd.Command.RequestType)
	_, err = device.AcknowledgeInstalledApplicationList(device.UUID, cmd.CommandUUID,
		[]fleet.Software{{Name: "App 3", BundleIdentifier: "c-3", Version: "3.0.0", Installed: true}})
	require.NoError(t, err)

	var activities listActivitiesResponse
	s.DoJSON("GET", "/api/latest/fleet/activities", nil, http.StatusOK, &activities, "order_key", "id", "order_direction", "desc", "per_page", "1")
	require.Len(t, activities.Activities, 1)
	require.Equal(t, fleet.ActivityInstalledAppStoreApp{}.ActivityName(), activities.Activities[0].Type)
	requireActivityToken(activities.Activities[0].Details)
}
