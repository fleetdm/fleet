package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	eeservice "github.com/fleetdm/fleet/v4/ee/server/service"
	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"github.com/fleetdm/fleet/v4/pkg/mdm/mdmtest"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/android/service/androidmgmt"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/apple_apps"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/vpp"
	"github.com/fleetdm/fleet/v4/server/service/redis_install_attempts"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/androidmanagement/v1"
)

func (s *integrationMDMTestSuite) TestVPPAppleManagedAppConfiguration() {
	t := s.T()
	s.setSkipWorkerJobs(t)
	ctx := context.Background()

	// VPP setup: token + team association.
	team, err := s.ds.NewTeam(ctx, &fleet.Team{Name: "vpp-apple-config-team"})
	require.NoError(t, err)

	orgName := "Fleet Device Management Inc."
	token := "applemcptoken"
	expDate := time.Now().Add(200 * time.Hour).UTC().Round(time.Second).Format(fleet.VPPTimeFormat)
	tokenJSON := fmt.Sprintf(`{"expDate":%q,"token":%q,"orgName":%q}`, expDate, token, orgName)
	dev_mode.SetOverride("FLEET_DEV_VPP_URL", s.appleVPPConfigSrv.URL, t)

	// Adam IDs "2" and "3" come pre-registered by the mock VPP server with iOS/iPadOS metadata.
	const iosAdamID = "2"
	const ipadOSAdamID = "3"

	var validToken uploadVPPTokenResponse
	s.uploadDataViaForm("/api/latest/fleet/vpp_tokens", "token", "token.vpptoken",
		[]byte(base64.StdEncoding.EncodeToString([]byte(tokenJSON))), http.StatusAccepted, "", &validToken)

	var getVPPTokenResp getVPPTokensResponse
	s.DoJSON("GET", "/api/latest/fleet/vpp_tokens", &getVPPTokensRequest{}, http.StatusOK, &getVPPTokenResp)

	var resPatchVPP patchVPPTokensTeamsResponse
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/vpp_tokens/%d/fleets", getVPPTokenResp.Tokens[0].ID),
		patchVPPTokensTeamsRequest{TeamIDs: []uint{team.ID}}, http.StatusOK, &resPatchVPP)

	const validPlist = `<dict><key>ServerURL</key><string>https://example.com</string></dict>`
	const validPlist2 = `<dict><key>ServerURL</key><string>https://other.example.com</string><key>HostUUID</key><string>$FLEET_VAR_HOST_UUID</string></dict>`

	// Helper: encode an XML string as a JSON string (the form clients send).
	asJSONString := func(s string) json.RawMessage {
		b, err := json.Marshal(s)
		require.NoError(t, err)
		return json.RawMessage(b)
	}

	// Helper: read the stored configuration directly from the datastore.
	readStoredConfig := func(adamID string, platform fleet.InstallableDevicePlatform) []byte {
		got, err := getFirstAddedVPPAppConfigurationForTest(t, s.ds, platform, adamID, team.ID)
		require.NoError(t, err)
		return got
	}

	// 1. Add iOS app with valid plist configuration → 200, stored, activity emitted.
	var addResp addAppStoreAppResponse
	s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:        &team.ID,
		AppStoreID:    iosAdamID,
		Platform:      fleet.IOSPlatform,
		Configuration: asJSONString(validPlist),
	}, http.StatusOK, &addResp)
	require.NotZero(t, addResp.TitleID)

	require.Equal(t, []byte(validPlist), readStoredConfig(iosAdamID, fleet.IOSPlatform))

	// 2. Update iOS app with new configuration that includes an allowed Fleet variable.
	var updResp updateAppStoreAppResponse
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", addResp.TitleID),
		&updateAppStoreAppRequest{
			TeamID:        &team.ID,
			Configuration: asJSONString(validPlist2),
		}, http.StatusOK, &updResp)
	require.Equal(t, []byte(validPlist2), readStoredConfig(iosAdamID, fleet.IOSPlatform))

	// GET title returns the iOS configuration as a JSON string of plist; unmarshal to recover the raw plist bytes.
	var titleResp getSoftwareTitleResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/software/titles/%d", addResp.TitleID),
		&getSoftwareTitleRequest{ID: addResp.TitleID, TeamID: &team.ID},
		http.StatusOK, &titleResp, "fleet_id", fmt.Sprint(team.ID))
	require.Len(t, titleResp.SoftwareTitle.AppStoreApps, 1)
	var gotPlist string
	require.NoError(t, json.Unmarshal(titleResp.SoftwareTitle.AppStoreApps[0].Configuration, &gotPlist))
	require.Equal(t, validPlist2, gotPlist)

	// 3. Update iOS app omitting `configuration` field → no change.
	updResp = updateAppStoreAppResponse{}
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", addResp.TitleID),
		&updateAppStoreAppRequest{TeamID: &team.ID, SelfService: new(true)}, http.StatusOK, &updResp)
	require.Equal(t, []byte(validPlist2), readStoredConfig(iosAdamID, fleet.IOSPlatform))

	// 3b. Update iOS app with `configuration: null` → row deleted (clear semantics
	// must match the batch path; previously the single-app PATCH stored empty bytes).
	updResp = updateAppStoreAppResponse{}
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", addResp.TitleID),
		&updateAppStoreAppRequest{TeamID: &team.ID, Configuration: json.RawMessage(`null`)},
		http.StatusOK, &updResp)
	_, err = getFirstAddedVPPAppConfigurationForTest(t, s.ds, fleet.IOSPlatform, iosAdamID, team.ID)
	require.True(t, fleet.IsNotFound(err), "expected configuration row to be deleted on null PATCH, got %v", err)

	// Re-set the configuration so the rest of the test continues with state.
	updResp = updateAppStoreAppResponse{}
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", addResp.TitleID),
		&updateAppStoreAppRequest{TeamID: &team.ID, Configuration: asJSONString(validPlist2)},
		http.StatusOK, &updResp)
	require.Equal(t, []byte(validPlist2), readStoredConfig(iosAdamID, fleet.IOSPlatform))

	// 4. Add iPadOS app with malformed XML → 422.
	res := s.Do("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:        &team.ID,
		AppStoreID:    ipadOSAdamID,
		Platform:      fleet.IPadOSPlatform,
		Configuration: asJSONString(`not actually a plist`),
	}, http.StatusUnprocessableEntity)
	require.Contains(t, extractServerErrorText(res.Body), "The configuration isn't valid XML.")

	// 5. Add iOS app with disallowed Fleet variable → 422.
	res = s.Do("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:        &team.ID,
		AppStoreID:    ipadOSAdamID,
		Platform:      fleet.IPadOSPlatform,
		Configuration: asJSONString(`<dict><key>K</key><string>$FLEET_VAR_NDES_SCEP_CHALLENGE</string></dict>`),
	}, http.StatusUnprocessableEntity)
	require.Contains(t, extractServerErrorText(res.Body), "$FLEET_VAR_NDES_SCEP_CHALLENGE")

	// Update iOS app with malformed XML → 422.
	res = s.Do("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", addResp.TitleID),
		&updateAppStoreAppRequest{
			TeamID:        &team.ID,
			Configuration: asJSONString(`not actually a plist`),
		}, http.StatusUnprocessableEntity)
	require.Contains(t, extractServerErrorText(res.Body), "The configuration isn't valid XML.")

	// Update iOS app with disallowed Fleet variable → 422.
	res = s.Do("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", addResp.TitleID),
		&updateAppStoreAppRequest{
			TeamID:        &team.ID,
			Configuration: asJSONString(`<dict><key>K</key><string>$FLEET_VAR_NDES_SCEP_CHALLENGE</string></dict>`),
		}, http.StatusUnprocessableEntity)
	require.Contains(t, extractServerErrorText(res.Body), "$FLEET_VAR_NDES_SCEP_CHALLENGE")

	// Add and update with the variable Fleet 5 removed → 422 with its migration message.
	removedVarConfig := asJSONString(`<dict><key>K</key><string>${FLEET_VAR_HOST_END_USER_EMAIL_IDP}</string></dict>`)
	const removedVarMsg = `The "$FLEET_VAR_HOST_END_USER_EMAIL_IDP" variable is not available anymore. What to use instead: `
	res = s.Do("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:        &team.ID,
		AppStoreID:    ipadOSAdamID,
		Platform:      fleet.IPadOSPlatform,
		Configuration: removedVarConfig,
	}, http.StatusUnprocessableEntity)
	require.Contains(t, extractServerErrorText(res.Body), removedVarMsg)
	res = s.Do("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", addResp.TitleID),
		&updateAppStoreAppRequest{TeamID: &team.ID, Configuration: removedVarConfig}, http.StatusUnprocessableEntity)
	require.Contains(t, extractServerErrorText(res.Body), removedVarMsg)

	// macOS adam ID — pre-registered as a macOS-only app in the mock VPP server.
	const macosAdamID = "1"

	requireNoStoredConfig := func(platform fleet.InstallableDevicePlatform, adamID string, teamID uint) {
		_, err := getFirstAddedVPPAppConfigurationForTest(t, s.ds, platform, adamID, teamID)
		require.True(t, fleet.IsNotFound(err), "expected not found, got %v", err)
	}

	// 6. Add macOS app with configuration → 200, configuration silently dropped.
	var addMacResp addAppStoreAppResponse
	s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:        &team.ID,
		AppStoreID:    macosAdamID,
		Platform:      fleet.MacOSPlatform,
		Configuration: asJSONString(validPlist),
	}, http.StatusOK, &addMacResp)
	require.NotZero(t, addMacResp.TitleID)
	requireNoStoredConfig(fleet.MacOSPlatform, macosAdamID, team.ID)

	// 7. Update macOS app with configuration → 200, configuration still not stored.
	var updMacResp updateAppStoreAppResponse
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", addMacResp.TitleID),
		&updateAppStoreAppRequest{
			TeamID:        &team.ID,
			Configuration: asJSONString(validPlist),
		}, http.StatusOK, &updMacResp)
	requireNoStoredConfig(fleet.MacOSPlatform, macosAdamID, team.ID)

	// 8. Add macOS app with malformed XML → 200 (silent drop must come before validation).
	const macosAdamIDInvalid = "2"
	var addMacInvalidResp addAppStoreAppResponse
	s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:        &team.ID,
		AppStoreID:    macosAdamIDInvalid,
		Platform:      fleet.MacOSPlatform,
		Configuration: asJSONString(`not actually a plist`),
	}, http.StatusOK, &addMacInvalidResp)
	require.NotZero(t, addMacInvalidResp.TitleID)
	requireNoStoredConfig(fleet.MacOSPlatform, macosAdamIDInvalid, team.ID)

	// 9. Update macOS app with malformed XML → 200, still no row.
	var updMacInvalidResp updateAppStoreAppResponse
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", addMacResp.TitleID),
		&updateAppStoreAppRequest{
			TeamID:        &team.ID,
			Configuration: asJSONString(`not actually a plist`),
		}, http.StatusOK, &updMacInvalidResp)
	requireNoStoredConfig(fleet.MacOSPlatform, macosAdamID, team.ID)

	t.Run("BatchAssociateVPPApps", func(t *testing.T) {
		// Use a fresh team so batch "replace all" doesn't clobber the prior state.
		batchTeam, err := s.ds.NewTeam(ctx, &fleet.Team{Name: "vpp-apple-config-batch-team"})
		require.NoError(t, err)

		var resPatchVPPBatch patchVPPTokensTeamsResponse
		s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/vpp_tokens/%d/fleets", getVPPTokenResp.Tokens[0].ID),
			patchVPPTokensTeamsRequest{TeamIDs: []uint{team.ID, batchTeam.ID}}, http.StatusOK, &resPatchVPPBatch)

		var batchResp batchAssociateAppStoreAppsResponse

		// iOS in the same batch proves the path actually ran, so a missing macOS row isn't a no-op.
		s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps/batch",
			batchAssociateAppStoreAppsRequest{
				Apps: []fleet.VPPBatchPayload{
					{AppStoreID: iosAdamID, Platform: fleet.IOSPlatform, Configuration: asJSONString(validPlist)},
					{AppStoreID: macosAdamID, Platform: fleet.MacOSPlatform, Configuration: asJSONString(validPlist)},
				},
			}, http.StatusOK, &batchResp, "fleet_name", batchTeam.Name)

		// iOS config IS stored — confirms the batch wrote configurations.
		iosCfg, err := getFirstAddedVPPAppConfigurationForTest(t, s.ds, fleet.IOSPlatform, iosAdamID, batchTeam.ID)
		require.NoError(t, err)
		require.Equal(t, []byte(validPlist), iosCfg)

		// macOS config silently dropped.
		requireNoStoredConfig(fleet.MacOSPlatform, macosAdamID, batchTeam.ID)

		// Sanity: macOS app IS associated — silent drop applies to config only, not the app association.
		macMeta, err := s.ds.GetVPPAppMetadataByAdamIDPlatformTeamID(ctx, macosAdamID, fleet.MacOSPlatform, &batchTeam.ID)
		require.NoError(t, err)
		require.Equal(t, macosAdamID, macMeta.AdamID)

		// Remove macOS via batch by omitting it from the payload.
		s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps/batch",
			batchAssociateAppStoreAppsRequest{
				Apps: []fleet.VPPBatchPayload{
					{AppStoreID: iosAdamID, Platform: fleet.IOSPlatform, Configuration: asJSONString(validPlist)},
				},
			}, http.StatusOK, &batchResp, "fleet_name", batchTeam.Name)

		_, err = s.ds.GetVPPAppMetadataByAdamIDPlatformTeamID(ctx, macosAdamID, fleet.MacOSPlatform, &batchTeam.ID)
		require.True(t, fleet.IsNotFound(err), "expected macOS app to be removed, got %v", err)

		// Re-add macOS via batch with malformed plist → locks the silent-drop ordering for the batch path.
		s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps/batch",
			batchAssociateAppStoreAppsRequest{
				Apps: []fleet.VPPBatchPayload{
					{AppStoreID: iosAdamID, Platform: fleet.IOSPlatform, Configuration: asJSONString(validPlist)},
					{AppStoreID: macosAdamID, Platform: fleet.MacOSPlatform, Configuration: asJSONString(`not actually a plist`)},
				},
			}, http.StatusOK, &batchResp, "fleet_name", batchTeam.Name)

		macMeta, err = s.ds.GetVPPAppMetadataByAdamIDPlatformTeamID(ctx, macosAdamID, fleet.MacOSPlatform, &batchTeam.ID)
		require.NoError(t, err)
		require.Equal(t, macosAdamID, macMeta.AdamID)
		requireNoStoredConfig(fleet.MacOSPlatform, macosAdamID, batchTeam.ID)
	})
}

// TestManagedAppConfigurationWireFormat asserts the on-the-wire shape of
// VPPAppStoreApp.Configuration using hand-built request bodies and raw
// response bytes (no Go struct marshalling on either side).
func (s *integrationMDMTestSuite) TestManagedAppConfigurationWireFormat() {
	t := s.T()
	s.setSkipWorkerJobs(t)
	ctx := context.Background()

	team, err := s.ds.NewTeam(ctx, &fleet.Team{Name: "vpp-config-wire-team"})
	require.NoError(t, err)
	s.setVPPTokenForTeam(team.ID)

	// readBody compacts the pretty-printed JSON so assertions can match unindented wire bytes.
	readBody := func(resp *http.Response) string {
		t.Helper()
		raw, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		var compact bytes.Buffer
		require.NoError(t, json.Compact(&compact, raw))
		return compact.String()
	}

	t.Run("vpp ios wire format", func(t *testing.T) {
		// Adam ID "2" is pre-registered as an iOS app by the mock VPP server.
		const iosAdamID = "2"
		reqBody := fmt.Appendf(nil,
			`{"fleet_id":%d,"app_store_id":%q,"platform":"ios","configuration":"<dict><key>K</key><string>v</string></dict>"}`,
			team.ID, iosAdamID)
		resp := s.DoRaw("POST", "/api/latest/fleet/software/app_store_apps", reqBody, http.StatusOK)
		var addResp addAppStoreAppResponse
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&addResp))
		require.NoError(t, resp.Body.Close())
		require.NotZero(t, addResp.TitleID)

		stored, err := s.ds.GetVPPAppConfiguration(ctxdb.RequirePrimary(ctx, true), addResp.VersionID)
		require.NoError(t, err)
		require.Equal(t, `<dict><key>K</key><string>v</string></dict>`, string(stored))

		resp = s.DoRaw("GET", fmt.Sprintf("/api/latest/fleet/software/titles/%d", addResp.TitleID), nil, http.StatusOK, "fleet_id", fmt.Sprint(team.ID))
		body := readBody(resp)
		// The standard encoder HTML-escapes angle brackets as \u003c and \u003e.
		require.Contains(t, body, `"configuration":"\u003cdict\u003e\u003ckey\u003eK\u003c/key\u003e\u003cstring\u003ev\u003c/string\u003e\u003c/dict\u003e"`)
	})

	t.Run("android wire format", func(t *testing.T) {
		s.enableAndroidMDM(t)
		const androidAdamID = "com.test.wireformat"
		s.androidAPIClient.EnterprisesApplicationsFunc = func(_ context.Context, _, _ string) (*androidmanagement.Application, error) {
			return &androidmanagement.Application{IconUrl: "https://example.com/icon.png", Title: "WireApp"}, nil
		}
		s.androidAPIClient.EnterprisesPoliciesPatchFunc = func(_ context.Context, _ string, policy *androidmanagement.Policy, _ androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
			return policy, nil
		}

		reqBody := fmt.Appendf(nil,
			`{"fleet_id":%d,"app_store_id":%q,"platform":"android","configuration":{"workProfileWidgets":"WORK_PROFILE_WIDGETS_ALLOWED"}}`,
			team.ID, androidAdamID)
		resp := s.DoRaw("POST", "/api/latest/fleet/software/app_store_apps", reqBody, http.StatusOK)
		var addResp addAppStoreAppResponse
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&addResp))
		require.NoError(t, resp.Body.Close())
		require.NotZero(t, addResp.TitleID)

		stored, err := s.ds.GetVPPAppConfiguration(ctxdb.RequirePrimary(ctx, true), addResp.VersionID)
		require.NoError(t, err)
		require.JSONEq(t, `{"workProfileWidgets":"WORK_PROFILE_WIDGETS_ALLOWED"}`, string(stored))

		resp = s.DoRaw("GET", fmt.Sprintf("/api/latest/fleet/software/titles/%d", addResp.TitleID), nil, http.StatusOK, "fleet_id", fmt.Sprint(team.ID))
		body := readBody(resp)
		require.Contains(t, body, `"configuration":{"workProfileWidgets":"WORK_PROFILE_WIDGETS_ALLOWED"}`)
	})
}

// TestVPPManagedConfigurationOnInstallCommand asserts the InstallApplication
// MDM command bytes for the VPP managed-configuration paths.
func (s *integrationMDMTestSuite) TestVPPManagedConfigurationOnInstallCommand() {
	t := s.T()
	s.setSkipWorkerJobs(t)
	ctx := context.Background()

	team, err := s.ds.NewTeam(ctx, &fleet.Team{Name: "vpp-managedcfg-install-team"})
	require.NoError(t, err)
	s.setVPPTokenForTeam(team.ID)
	s.registerResetVPPProxyData(t)

	asJSONString := func(s string) json.RawMessage {
		b, err := json.Marshal(s)
		require.NoError(t, err)
		return json.RawMessage(b)
	}

	titleIDFor := func(adamID string, platform fleet.InstallableDevicePlatform) uint {
		var id uint
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &id,
				`SELECT title_id FROM vpp_apps WHERE adam_id = ? AND platform = ?`, adamID, platform)
		})
		require.NotZero(t, id, "title_id for adam=%s platform=%s", adamID, platform)
		return id
	}

	// drainPendingCommands completes pending verification commands from prior installs, and the installs that
	// re-send the app after a configuration change.
	drainPendingCommands := func(t *testing.T, dev *mdmtest.TestAppleMDMClient, installed fleet.Software) {
		t.Helper()
		installed.Installed = true
		for {
			cmd, err := dev.Idle()
			require.NoError(t, err)
			if cmd == nil {
				break
			}
			if cmd.Command.RequestType == "InstallApplication" {
				_, err = dev.Acknowledge(cmd.CommandUUID)
				require.NoError(t, err)
				continue
			}
			require.Equal(t, "InstalledApplicationList", cmd.Command.RequestType,
				"unexpected pending command %q while draining verifications", cmd.Command.RequestType)
			_, err = dev.AcknowledgeInstalledApplicationList(dev.UUID, cmd.CommandUUID,
				[]fleet.Software{installed})
			require.NoError(t, err)
		}
	}

	// installAndCaptureCmd triggers an install and returns the InstallApplication bytes,
	// then completes the verification so the host is ready for another install.
	installAndCaptureCmd := func(t *testing.T, host *fleet.Host, dev *mdmtest.TestAppleMDMClient, titleID uint, installed fleet.Software) []byte {
		t.Helper()
		installed.Installed = true
		drainPendingCommands(t, dev, installed)

		var installResp installSoftwareResponse
		s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", host.ID, titleID),
			&installSoftwareRequest{}, http.StatusAccepted, &installResp)

		s.awaitRunAppleMDMWorkerSchedule()
		s.runWorker()
		cmd, err := dev.Idle()
		require.NoError(t, err)
		require.NotNil(t, cmd, "expected an MDM command after install trigger but device went idle")
		require.Equal(t, "InstallApplication", cmd.Command.RequestType)
		raw := append([]byte(nil), cmd.Raw...)
		_, err = dev.Acknowledge(cmd.CommandUUID)
		require.NoError(t, err)

		s.runWorker()
		cmd, err = dev.Idle()
		require.NoError(t, err)
		require.NotNil(t, cmd, "expected an InstalledApplicationList verification command")
		require.Equal(t, "InstalledApplicationList", cmd.Command.RequestType)
		installed.Installed = true
		_, err = dev.AcknowledgeInstalledApplicationList(dev.UUID, cmd.CommandUUID,
			[]fleet.Software{installed})
		require.NoError(t, err)
		return raw
	}

	// Adam ID "2" is registered for iOS + iPadOS + macOS in the mock proxy.
	const adamMulti = "2"
	// Adam ID "1" is macOS-only.
	const adamMac = "1"

	iosHost, iosDev := s.createAppleMobileHostThenEnrollMDM("ios")
	s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, iosDev.SerialNumber)
	s.Do("POST", "/api/latest/fleet/hosts/transfer",
		&addHostsToTeamRequest{HostIDs: []uint{iosHost.ID}, TeamID: &team.ID}, http.StatusOK)

	// App-2 metadata as the mock proxy reports it for ios / ipados.
	app2Installed := fleet.Software{Name: "App 2", BundleIdentifier: "b-2", Version: "2.0.0"}

	t.Run("iOS install carries Configuration and resolves $FLEET_VAR_HOST_UUID", func(t *testing.T) {
		plistXML := `<dict><key>K</key><string>v</string><key>UUID</key><string>$FLEET_VAR_HOST_UUID</string></dict>`
		var addResp addAppStoreAppResponse
		s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
			TeamID: &team.ID, AppStoreID: adamMulti, Platform: fleet.IOSPlatform,
			Configuration: asJSONString(plistXML),
		}, http.StatusOK, &addResp)

		raw := string(installAndCaptureCmd(t, iosHost, iosDev, titleIDFor(adamMulti, fleet.IOSPlatform), app2Installed))
		require.Contains(t, raw, "<key>Configuration</key>",
			"InstallApplication should include Configuration dict for iOS")
		require.Contains(t, raw, "<key>K</key>")
		require.Contains(t, raw, "<string>v</string>")
		require.NotContains(t, raw, "$FLEET_VAR_HOST_UUID",
			"Fleet variable must be resolved before sending to device")
		require.Contains(t, raw, fmt.Sprintf("<string>%s</string>", iosHost.UUID),
			"Resolved value should be the iOS host's own UUID")
	})

	t.Run("clearing configuration drops Configuration from the next install", func(t *testing.T) {
		titleID := titleIDFor(adamMulti, fleet.IOSPlatform)
		s.DoJSON("PATCH",
			fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", titleID),
			&updateAppStoreAppRequest{TeamID: &team.ID, Configuration: json.RawMessage(`null`)},
			http.StatusOK, &updateAppStoreAppResponse{})

		s.lastActivityMatches(fleet.ActivityEditedAppStoreApp{}.ActivityName(), "", 0)

		_, err := getFirstAddedVPPAppConfigurationForTest(t, s.ds, fleet.IOSPlatform, adamMulti, team.ID)
		require.True(t, fleet.IsNotFound(err), "expected config row deleted")

		raw := string(installAndCaptureCmd(t, iosHost, iosDev, titleID, app2Installed))
		require.NotContains(t, raw, "<key>Configuration</key>",
			"InstallApplication should not include Configuration after clearing the stored config")
	})

	t.Run("second iOS host gets its own UUID substituted (per-host resolution)", func(t *testing.T) {
		titleID := titleIDFor(adamMulti, fleet.IOSPlatform)
		s.DoJSON("PATCH",
			fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", titleID),
			&updateAppStoreAppRequest{
				TeamID:        &team.ID,
				Configuration: asJSONString(`<dict><key>UUID</key><string>$FLEET_VAR_HOST_UUID</string></dict>`),
			},
			http.StatusOK, &updateAppStoreAppResponse{})

		ios2Host, ios2Dev := s.createAppleMobileHostThenEnrollMDM("ios")
		s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, ios2Dev.SerialNumber)
		s.Do("POST", "/api/latest/fleet/hosts/transfer",
			&addHostsToTeamRequest{HostIDs: []uint{ios2Host.ID}, TeamID: &team.ID}, http.StatusOK)
		require.NotEqual(t, iosHost.UUID, ios2Host.UUID, "second host needs a distinct UUID for this test to be meaningful")

		raw := string(installAndCaptureCmd(t, ios2Host, ios2Dev, titleID, app2Installed))
		require.Contains(t, raw, fmt.Sprintf("<string>%s</string>", ios2Host.UUID),
			"second host's command should carry its own UUID")
		require.NotContains(t, raw, fmt.Sprintf("<string>%s</string>", iosHost.UUID),
			"second host's command must not carry the first host's UUID")
	})

	t.Run("macOS install drops Configuration even when one was sent on add", func(t *testing.T) {
		plistXML := `<dict><key>K</key><string>v</string></dict>`
		var addResp addAppStoreAppResponse
		s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
			TeamID: &team.ID, AppStoreID: adamMac, Platform: fleet.MacOSPlatform,
			Configuration: asJSONString(plistXML),
		}, http.StatusOK, &addResp)

		// macOS install path requires fleetd enrollment.
		macHost, macDev := createHostThenEnrollMDM(s.ds, s.server.URL, t)
		setOrbitEnrollment(t, macHost, s.ds)
		s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, macHost.HardwareSerial)
		s.Do("POST", "/api/latest/fleet/hosts/transfer",
			&addHostsToTeamRequest{HostIDs: []uint{macHost.ID}, TeamID: &team.ID}, http.StatusOK)
		// Drain the InstallFleetd command queued by enrollment.
		s.awaitRunAppleMDMWorkerSchedule()
		s.runWorker()
		checkInstallFleetdCommandSent(t, macDev, true)

		raw := string(installAndCaptureCmd(t, macHost, macDev,
			titleIDFor(adamMac, fleet.MacOSPlatform),
			fleet.Software{Name: "App 1", BundleIdentifier: "a-1", Version: "1.0.0"}))
		require.NotContains(t, raw, "<key>Configuration</key>",
			"macOS InstallApplication must not carry Configuration even if one was POSTed")
	})

	t.Run("same adam_id on iOS and iPadOS keep configs isolated", func(t *testing.T) {
		const iosCfg = `<dict><key>side</key><string>ios</string></dict>`
		const ipadCfg = `<dict><key>side</key><string>ipados</string></dict>`

		iosTitle := titleIDFor(adamMulti, fleet.IOSPlatform)
		s.DoJSON("PATCH",
			fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", iosTitle),
			&updateAppStoreAppRequest{TeamID: &team.ID, Configuration: asJSONString(iosCfg)},
			http.StatusOK, &updateAppStoreAppResponse{})

		var addResp addAppStoreAppResponse
		s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
			TeamID: &team.ID, AppStoreID: adamMulti, Platform: fleet.IPadOSPlatform,
			Configuration: asJSONString(ipadCfg),
		}, http.StatusOK, &addResp)

		storedIOS, err := getFirstAddedVPPAppConfigurationForTest(t, s.ds, fleet.IOSPlatform, adamMulti, team.ID)
		require.NoError(t, err)
		require.Equal(t, iosCfg, string(storedIOS))
		storedIPad, err := getFirstAddedVPPAppConfigurationForTest(t, s.ds, fleet.IPadOSPlatform, adamMulti, team.ID)
		require.NoError(t, err)
		require.Equal(t, ipadCfg, string(storedIPad))
		require.NotEqual(t, string(storedIOS), string(storedIPad))

		ipadHost, ipadDev := s.createAppleMobileHostThenEnrollMDM("ipados")
		s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, ipadDev.SerialNumber)
		s.Do("POST", "/api/latest/fleet/hosts/transfer",
			&addHostsToTeamRequest{HostIDs: []uint{ipadHost.ID}, TeamID: &team.ID}, http.StatusOK)

		raw := string(installAndCaptureCmd(t, ipadHost, ipadDev,
			titleIDFor(adamMulti, fleet.IPadOSPlatform), app2Installed))
		require.Contains(t, raw, "<string>ipados</string>",
			"iPadOS install must use the iPadOS-scoped config")
		require.NotContains(t, raw, "<string>ios</string>",
			"iPadOS install must not leak the iOS-scoped config bytes")
	})

	t.Run("updating configuration → next install carries the new bytes", func(t *testing.T) {
		// Every install path re-reads the stored config at enqueue time
		// (nanoEnqueueVPPInstall), so this also exercises the auto-update freshness path.
		titleID := titleIDFor(adamMulti, fleet.IOSPlatform)
		const updatedCfg = `<dict><key>K</key><string>updated</string></dict>`
		s.DoJSON("PATCH",
			fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", titleID),
			&updateAppStoreAppRequest{TeamID: &team.ID, Configuration: asJSONString(updatedCfg)},
			http.StatusOK, &updateAppStoreAppResponse{})

		raw := string(installAndCaptureCmd(t, iosHost, iosDev, titleID, app2Installed))
		require.Contains(t, raw, "<key>Configuration</key>",
			"updated install should still carry a Configuration dict")
		require.Contains(t, raw, "<string>updated</string>",
			"updated install must carry the latest stored config bytes")

		// complete the install that re-sends the updated configuration, so the failed install below is the host's latest
		drainPendingCommands(t, iosDev, app2Installed)

		// Updating to a config that references an IDP variable the host hasn't
		// been linked to → the install is RECORDED AS FAILED (visible in the
		// activity feed + Install Details modal) instead of being rejected with
		// a 400. A pre-flight substitution check in InstallVPPAppPostValidation
		// catches this before reserving a license or enqueuing a command.
		// Regression for #45851 / #45854.
		s.DoJSON("PATCH",
			fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", titleID),
			&updateAppStoreAppRequest{
				TeamID:        &team.ID,
				Configuration: asJSONString(`<dict><key>User</key><string>$FLEET_VAR_HOST_END_USER_IDP_USERNAME</string></dict>`),
			},
			http.StatusOK, &updateAppStoreAppResponse{})

		var uaBefore int
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &uaBefore,
				`SELECT COUNT(*) FROM upcoming_activities WHERE host_id = ?`, iosHost.ID)
		})

		s.DoJSON("POST",
			fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", iosHost.ID, titleID),
			&installSoftwareRequest{}, http.StatusAccepted, &installSoftwareResponse{})

		// A failed install row is recorded (verification_failed_at set).
		var failedCount int
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &failedCount,
				`SELECT COUNT(*) FROM host_vpp_software_installs WHERE host_id = ? AND verification_failed_at IS NOT NULL`, iosHost.ID)
		})
		require.Equal(t, 1, failedCount, "a failed VPP install row must be recorded")

		// No zombie upcoming activity and no enqueued MDM command.
		var uaAfter, nanoCount int
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			if err := sqlx.GetContext(ctx, q, &uaAfter,
				`SELECT COUNT(*) FROM upcoming_activities WHERE host_id = ?`, iosHost.ID); err != nil {
				return err
			}
			return sqlx.GetContext(ctx, q, &nanoCount,
				`SELECT COUNT(*) FROM nano_commands nc
				 JOIN host_vpp_software_installs hvsi ON hvsi.command_uuid = nc.command_uuid
				 WHERE hvsi.host_id = ? AND hvsi.verification_failed_at IS NOT NULL`, iosHost.ID)
		})
		require.Equal(t, uaBefore, uaAfter, "failed install must not leave a zombie upcoming_activity row")
		require.Zero(t, nanoCount, "failed install must not enqueue an MDM command")

		// The failure is visible as a failed installed_app_store_app activity
		// carrying the unresolvable variable as the reason.
		var listActs listActivitiesResponse
		s.DoJSON("GET", "/api/latest/fleet/activities", nil, http.StatusOK, &listActs,
			"order_key", "id", "order_direction", "desc", "per_page", "10")
		var found bool
		for _, act := range listActs.Activities {
			if act.Type == (fleet.ActivityInstalledAppStoreApp{}).ActivityName() {
				require.NotNil(t, act.Details)
				require.Contains(t, string(*act.Details), string(fleet.SoftwareInstallFailed))
				require.Contains(t, string(*act.Details), "$FLEET_VAR_HOST_END_USER_IDP_USERNAME")
				found = true
				break
			}
		}
		require.True(t, found, "a failed installed_app_store_app activity must be in the feed")

		// Regression: the per-team/per-app status summary (vpp.go
		// GetSummaryHostVPPAppInstalls) and the host software list
		// status=failed_install filter (software_installers.go
		// vppHostSoftwareInstallJoin) must both count Fleet-side pre-flight
		// failures. Before the SQL fix, the WHERE `ncr.id IS NOT NULL …`
		// clause dropped these rows entirely (no nano_command_results is
		// written when no MDM command is enqueued), so the install row
		// existed in host_vpp_software_installs with verification_failed_at
		// set but was invisible to both surfaces.
		var titleSummary getSoftwareTitleResponse
		s.DoJSON("GET",
			fmt.Sprintf("/api/latest/fleet/software/titles/%d", titleID),
			&getSoftwareTitleRequest{ID: titleID, TeamID: &team.ID},
			http.StatusOK, &titleSummary, "fleet_id", fmt.Sprint(team.ID))
		require.Len(t, titleSummary.SoftwareTitle.AppStoreApps, 1)
		require.NotNil(t, titleSummary.SoftwareTitle.AppStoreApps[0].Status)
		require.GreaterOrEqual(t, titleSummary.SoftwareTitle.AppStoreApps[0].Status.Failed, uint(1),
			"per-team/per-app failed-install summary must count the pre-flight failure")

		var hostSw getHostSoftwareResponse
		s.DoJSON("GET",
			fmt.Sprintf("/api/latest/fleet/hosts/%d/software", iosHost.ID),
			nil, http.StatusOK, &hostSw, "status", "failed_install")
		var foundInList bool
		for _, sw := range hostSw.Software {
			if sw.ID == titleID {
				foundInList = true
				break
			}
		}
		require.True(t, foundInList,
			"host software list filtered by status=failed_install must include the pre-flight-failed title")
	})

	t.Run("install with a stored configuration that isn't valid XML", func(t *testing.T) {
		host, _ := s.createAppleMobileHostThenEnrollMDM("ios")
		s.Do("POST", "/api/latest/fleet/hosts/transfer",
			&addHostsToTeamRequest{HostIDs: []uint{host.ID}, TeamID: &team.ID}, http.StatusOK)

		// write a configuration that isn't valid XML to the database and install the app, the install should be recorded as failed
		titleID := titleIDFor(adamMulti, fleet.IOSPlatform)
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx,
				`UPDATE vpp_apps_teams SET configuration = '<dict>production</dict>' WHERE adam_id = ? AND platform = ? AND global_or_team_id = ?`,
				adamMulti, fleet.IOSPlatform, team.ID)
			return err
		})
		s.DoJSON("POST",
			fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", host.ID, titleID),
			&installSoftwareRequest{}, http.StatusAccepted, &installSoftwareResponse{})

		var failedCount int
		var upcomingCount int
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			err := sqlx.GetContext(ctx, q, &failedCount,
				`SELECT COUNT(*) FROM host_vpp_software_installs WHERE host_id = ? AND verification_failed_at IS NOT NULL`, host.ID)
			if err != nil {
				return err
			}
			return sqlx.GetContext(ctx, q, &upcomingCount,
				`SELECT COUNT(*) FROM upcoming_activities WHERE host_id = ?`, host.ID)
		})
		require.Equal(t, 1, failedCount)
		require.Zero(t, upcomingCount)

		var listActs listActivitiesResponse
		s.DoJSON("GET", "/api/latest/fleet/activities", nil, http.StatusOK, &listActs,
			"order_key", "id", "order_direction", "desc", "per_page", "1")
		require.Len(t, listActs.Activities, 1)
		require.Equal(t, fleet.ActivityInstalledAppStoreApp{}.ActivityName(), listActs.Activities[0].Type)
		require.NotNil(t, listActs.Activities[0].Details)
		require.Contains(t, string(*listActs.Activities[0].Details), string(fleet.SoftwareInstallFailed))
		require.Contains(t, string(*listActs.Activities[0].Details), "The app's configuration isn't valid")
	})

	t.Run("self-service install carries Configuration with $FLEET_VAR_HOST_UUID resolved", func(t *testing.T) {
		ssHost, ssDev := s.createAppleMobileHostThenEnrollMDM("ios")
		s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, ssDev.SerialNumber)
		s.Do("POST", "/api/latest/fleet/hosts/transfer",
			&addHostsToTeamRequest{HostIDs: []uint{ssHost.ID}, TeamID: &team.ID}, http.StatusOK)

		titleID := titleIDFor(adamMulti, fleet.IOSPlatform)
		s.DoJSON("PATCH",
			fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", titleID),
			&updateAppStoreAppRequest{
				TeamID: &team.ID, SelfService: new(true),
				Configuration: asJSONString(`<dict><key>UUID</key><string>$FLEET_VAR_HOST_UUID</string></dict>`),
			},
			http.StatusOK, &updateAppStoreAppResponse{})

		s.DoRawNoAuth("POST",
			fmt.Sprintf("/api/latest/fleet/device/%s/software/install/%d", ssHost.UUID, titleID),
			nil, http.StatusAccepted)

		s.awaitRunAppleMDMWorkerSchedule()
		s.runWorker()
		cmd, err := ssDev.Idle()
		require.NoError(t, err)
		require.NotNil(t, cmd)
		require.Equal(t, "InstallApplication", cmd.Command.RequestType)
		raw := string(cmd.Raw)
		require.Contains(t, raw, "<key>Configuration</key>",
			"self-service iOS install should still include Configuration")
		require.Contains(t, raw, fmt.Sprintf("<string>%s</string>", ssHost.UUID),
			"self-service install must resolve $FLEET_VAR_HOST_UUID to this host's UUID")
		_, err = ssDev.Acknowledge(cmd.CommandUUID)
		require.NoError(t, err)
	})

	t.Run("auto-update install carries the managed Configuration", func(t *testing.T) {
		// adam "3" is unused by prior subtests; override its proxy metadata
		// to declare iOS at v1.0.0 (default proxy data has it as iPadOS-only).
		const cfgAdamID = "3"
		s.appleVPPProxySrvData[cfgAdamID] = `{"id": "3", "attributes": {"name": "Config App", "platformAttributes": {"ios": {"bundleId": "app-cfg", "artwork": {"url": "https://example.com/images/3/{w}x{h}.{f}"}, "latestVersionInfo": {"versionDisplay": "1.0.0"}}}, "deviceFamilies": ["iphone", "ipad"]}}`

		cfgHost, cfgDev := s.createAppleMobileHostThenEnrollMDM("ios")
		s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, cfgDev.SerialNumber)
		s.Do("POST", "/api/latest/fleet/hosts/transfer",
			&addHostsToTeamRequest{HostIDs: []uint{cfgHost.ID}, TeamID: &team.ID}, http.StatusOK)

		var addResp addAppStoreAppResponse
		s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
			TeamID: &team.ID, AppStoreID: cfgAdamID, Platform: fleet.IOSPlatform,
			Configuration: json.RawMessage(`"<dict><key>auto</key><string>update</string></dict>"`),
		}, http.StatusOK, &addResp)
		appTitleID := addResp.TitleID
		require.NotZero(t, appTitleID)

		// First install.
		s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", cfgHost.ID, appTitleID),
			&installSoftwareRequest{}, http.StatusAccepted, &installSoftwareResponse{})
		s.awaitRunAppleMDMWorkerSchedule()
		s.runWorker()
		cmd, err := cfgDev.Idle()
		require.NoError(t, err)
		require.Equal(t, "InstallApplication", cmd.Command.RequestType)
		require.Contains(t, string(cmd.Raw), "<key>Configuration</key>")
		require.Contains(t, string(cmd.Raw), "<string>update</string>")
		_, err = cfgDev.Acknowledge(cmd.CommandUUID)
		require.NoError(t, err)
		s.runWorker()
		cmd, err = cfgDev.Idle()
		require.NoError(t, err)
		require.Equal(t, "InstalledApplicationList", cmd.Command.RequestType)
		_, err = cfgDev.AcknowledgeInstalledApplicationList(cfgDev.UUID, cmd.CommandUUID, []fleet.Software{
			{Name: "Config App", BundleIdentifier: "app-cfg", Version: "1.0.0", Installed: true},
		})
		require.NoError(t, err)

		// handleRefetch processes the three commands a refetch queues:
		// InstalledApplicationList, CertificateList, DeviceInformation.
		handleRefetch := func(software []fleet.Software) {
			s.runWorker()
			c, err := cfgDev.Idle()
			require.NoError(t, err)
			require.Equal(t, "InstalledApplicationList", c.Command.RequestType)
			_, err = cfgDev.AcknowledgeInstalledApplicationList(cfgDev.UUID, c.CommandUUID, software)
			require.NoError(t, err)
			c, err = cfgDev.Idle()
			require.NoError(t, err)
			require.Equal(t, "CertificateList", c.Command.RequestType)
			_, err = cfgDev.AcknowledgeCertificateList(cfgDev.UUID, c.CommandUUID, nil)
			require.NoError(t, err)
			c, err = cfgDev.Idle()
			require.NoError(t, err)
			require.Equal(t, "DeviceInformation", c.Command.RequestType)
			_, err = cfgDev.AcknowledgeDeviceInformation(cfgDev.UUID, c.CommandUUID, "iPhone 17", "iPhone", "America/Los_Angeles")
			require.NoError(t, err)
		}

		// First refetch populates the host's timezone (DeviceInformation is sent last).
		s.Do("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/refetch", cfgHost.ID), nil, http.StatusOK)
		handleRefetch([]fleet.Software{
			{Name: "Config App", BundleIdentifier: "app-cfg", Version: "1.0.0", Installed: true},
		})

		// Enable auto-update inside the current Los Angeles window.
		nowInLA, err := getCurrentLocalTimeInHostTimeZone(ctx, "America/Los_Angeles")
		require.NoError(t, err)
		startHHMM := nowInLA.Add(-30 * time.Minute).Format("15:04")
		endHHMM := nowInLA.Add(30 * time.Minute).Format("15:04")
		s.DoJSON("PATCH", fmt.Sprintf("/api/v1/fleet/software/titles/%d/app_store_app", appTitleID),
			updateAppStoreAppRequest{
				TeamID:              &team.ID,
				AutoUpdateEnabled:   new(true),
				AutoUpdateStartTime: &startHHMM,
				AutoUpdateEndTime:   &endHHMM,
			}, http.StatusOK, &updateAppStoreAppResponse{})

		// Bump latest version in proxy data, refresh, and bypass the 1-hour install filter.
		s.appleVPPProxySrvData[cfgAdamID] = `{"id": "3", "attributes": {"name": "Config App", "platformAttributes": {"ios": {"bundleId": "app-cfg", "artwork": {"url": "https://example.com/images/3/{w}x{h}.{f}"}, "latestVersionInfo": {"versionDisplay": "2.0.0"}}}, "deviceFamilies": ["iphone", "ipad"]}}`
		require.NoError(t, vpp.RefreshVersions(ctx, s.ds, apple_apps.StubbedConfig()))
		mysqltest.ExecAdhocSQL(t, s.ds, func(db sqlx.ExtContext) error {
			_, err := db.ExecContext(ctx,
				`UPDATE host_vpp_software_installs SET created_at = DATE_SUB(NOW(), INTERVAL 2 HOUR) WHERE host_id = ?`, cfgHost.ID)
			return err
		})

		// Refetch with the host still on v1.0.0 → auto-update kicks in.
		s.Do("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/refetch", cfgHost.ID), nil, http.StatusOK)
		handleRefetch([]fleet.Software{
			{Name: "Config App", BundleIdentifier: "app-cfg", Version: "1.0.0", Installed: true},
		})

		s.runWorker()
		cmd, err = cfgDev.Idle()
		require.NoError(t, err)
		require.NotNil(t, cmd, "expected an auto-update InstallApplication command")
		require.Equal(t, "InstallApplication", cmd.Command.RequestType)
		require.Contains(t, string(cmd.Raw), "<key>Configuration</key>",
			"scheduled auto-update InstallApplication must carry Configuration")
		require.Contains(t, string(cmd.Raw), "<string>update</string>",
			"scheduled auto-update must use the latest stored config bytes")

		isAuto, _, err := s.ds.GetVPPInstallAutomationReasons(ctx, cmd.CommandUUID)
		require.NoError(t, err)
		require.True(t, isAuto, "command must be recorded with from_auto_update=true")

		_, err = cfgDev.Acknowledge(cmd.CommandUUID)
		require.NoError(t, err)
	})

	t.Run("canceling a pending VPP install releases the reserved VPP license seat", func(t *testing.T) {
		// Regression for #45851 / #45854 (license-leak follow-up to Jonathan's
		// note about activated VPP install activities leaking licenses).
		//
		// A fresh install on a not-yet-licensed device reserves a seat via
		// AssociateAssets. If the admin then cancels the upcoming activity
		// before it reaches the device, Fleet must release the seat via
		// DisassociateAssets — otherwise the seat leaks.
		cancelHost, cancelDev := s.createAppleMobileHostThenEnrollMDM("ios")
		s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, cancelDev.SerialNumber)
		s.Do("POST", "/api/latest/fleet/hosts/transfer",
			&addHostsToTeamRequest{HostIDs: []uint{cancelHost.ID}, TeamID: &team.ID}, http.StatusOK)

		titleID := titleIDFor(adamMulti, fleet.IOSPlatform)

		// Reset the managed config to a resolvable one so the install proceeds
		// past the pre-flight check and actually reserves a seat.
		s.DoJSON("PATCH",
			fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", titleID),
			&updateAppStoreAppRequest{
				TeamID:        &team.ID,
				Configuration: asJSONString(`<dict><key>UUID</key><string>$FLEET_VAR_HOST_UUID</string></dict>`),
			},
			http.StatusOK, &updateAppStoreAppResponse{})

		// Snapshot the disassociate-call count so we can assert exactly one new
		// release happens on cancel.
		disassocBefore := len(s.appleVPPConfigSrvConfig.Disassociations)

		s.DoJSON("POST",
			fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", cancelHost.ID, titleID),
			&installSoftwareRequest{}, http.StatusAccepted, &installSoftwareResponse{})

		// Pull the activated install's command_uuid (== upcoming_activities.execution_id).
		var row struct {
			CommandUUID       string `db:"command_uuid"`
			AssociatedEventID string `db:"associated_event_id"`
		}
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &row,
				`SELECT command_uuid, COALESCE(associated_event_id, '') AS associated_event_id
				 FROM host_vpp_software_installs WHERE host_id = ? AND adam_id = ?`,
				cancelHost.ID, adamMulti)
		})
		// Sanity: this install was the one that reserved a seat.
		require.NotEmpty(t, row.AssociatedEventID, "test setup: this install should have reserved a license")
		commandUUID := row.CommandUUID

		// Cancel the upcoming activity (DELETE /hosts/{id}/activities/upcoming/{activity_id}).
		s.Do("DELETE",
			fmt.Sprintf("/api/latest/fleet/hosts/%d/activities/upcoming/%s", cancelHost.ID, commandUUID),
			nil, http.StatusNoContent)

		// The mock VPP server must have received exactly one disassociate for
		// this adam_id + serial.
		require.Len(t, s.appleVPPConfigSrvConfig.Disassociations, disassocBefore+1,
			"cancel must trigger exactly one DisassociateAssets call")
		got := s.appleVPPConfigSrvConfig.Disassociations[disassocBefore]
		require.Len(t, got.Assets, 1)
		require.Equal(t, adamMulti, got.Assets[0].AdamID)
		require.Equal(t, []string{cancelDev.SerialNumber}, got.SerialNumbers)
		require.Empty(t, got.ClientUserIds, "device-enrolled host must disassociate by serial, not clientUserId")
	})

	t.Run("install with two versions carries the first-added version's Configuration", func(t *testing.T) {
		titleID := titleIDFor(adamMulti, fleet.IOSPlatform)
		const firstCfg = `<dict><key>K</key><string>first</string></dict>`
		const secondCfg = `<dict><key>K</key><string>second</string></dict>`

		// set the first version's configuration, then add a second version with another configuration
		s.DoJSON("PATCH",
			fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", titleID),
			&updateAppStoreAppRequest{TeamID: &team.ID, Configuration: asJSONString(firstCfg)},
			http.StatusOK, &updateAppStoreAppResponse{})
		var addResp addAppStoreAppResponse
		s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
			TeamID: &team.ID, AppStoreID: adamMulti, Platform: fleet.IOSPlatform, Name: "Second",
			Configuration: asJSONString(secondCfg),
		}, http.StatusOK, &addResp)

		// install on the iOS host, the command should carry the first version's configuration
		raw := string(installAndCaptureCmd(t, iosHost, iosDev, titleID, app2Installed))
		require.Contains(t, raw, "<string>first</string>")
		require.NotContains(t, raw, "<string>second</string>")

		// read the title, the install should be counted under the first version only
		var titleResp getSoftwareTitleResponse
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/software/titles/%d", titleID), nil, http.StatusOK, &titleResp,
			"fleet_id", fmt.Sprint(team.ID))
		require.Len(t, titleResp.SoftwareTitle.AppStoreApps, 2)
		require.NotZero(t, titleResp.SoftwareTitle.AppStoreApps[0].Status.Installed)
		require.Equal(t, &fleet.VPPAppStatusSummary{}, titleResp.SoftwareTitle.AppStoreApps[1].Status)

		// delete the second version so the title has one version again
		s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/software/titles/%d/available_for_install", titleID), nil, http.StatusNoContent,
			"fleet_id", fmt.Sprint(team.ID), "version_id", fmt.Sprint(addResp.VersionID))
	})
}

func (s *integrationMDMTestSuite) TestAppStoreAppVersions() {
	t := s.T()
	s.setSkipWorkerJobs(t)
	ctx := context.Background()

	team, err := s.ds.NewTeam(ctx, &fleet.Team{Name: "app-store-app-versions-team"})
	require.NoError(t, err)
	otherTeam, err := s.ds.NewTeam(ctx, &fleet.Team{Name: "app-store-app-versions-other-team"})
	require.NoError(t, err)

	orgName := "Fleet Device Management Inc."
	token := "appstoreappversionstoken" //nolint:gosec // G101: test value, not a real credential
	expDate := time.Now().Add(200 * time.Hour).UTC().Round(time.Second).Format(fleet.VPPTimeFormat)
	tokenJSON := fmt.Sprintf(`{"expDate":%q,"token":%q,"orgName":%q}`, expDate, token, orgName)
	dev_mode.SetOverride("FLEET_DEV_VPP_URL", s.appleVPPConfigSrv.URL, t)

	// Adam ID "1" is macOS, "2" is iOS, "3" is iPadOS in the mock VPP server.
	const macOSAdamID = "1"
	const iosAdamID = "2"
	const ipadOSAdamID = "3"

	var validToken uploadVPPTokenResponse
	s.uploadDataViaForm("/api/latest/fleet/vpp_tokens", "token", "token.vpptoken",
		[]byte(base64.StdEncoding.EncodeToString([]byte(tokenJSON))), http.StatusAccepted, "", &validToken)

	// Assign the token to all fleets so the apps can be added to Unassigned too
	var resPatchVPP patchVPPTokensTeamsResponse
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/vpp_tokens/%d/fleets", validToken.Token.ID),
		patchVPPTokensTeamsRequest{TeamIDs: []uint{}}, http.StatusOK, &resPatchVPP)

	asJSONString := func(s string) json.RawMessage {
		b, err := json.Marshal(s)
		require.NoError(t, err)
		return json.RawMessage(b)
	}

	lastActivityVersionName := func(activityType string) string {
		var listActivities listActivitiesResponse
		s.DoJSON("GET", "/api/latest/fleet/activities", nil, http.StatusOK, &listActivities,
			"order_key", "id", "order_direction", "desc", "per_page", "1")
		require.Len(t, listActivities.Activities, 1)
		require.Equal(t, activityType, listActivities.Activities[0].Type)
		var details struct {
			VersionName string `json:"version_name"`
		}
		require.NoError(t, json.Unmarshal(*listActivities.Activities[0].Details, &details))
		return details.VersionName
	}

	const productionPlist = `<dict><key>ServerURL</key><string>https://production.example.com</string></dict>`
	const testPlist = `<dict><key>ServerURL</key><string>https://test.example.com</string></dict>`

	// add the iOS app without a name, the version should be named "Default version"
	var addDefaultResp addAppStoreAppResponse
	s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:        &team.ID,
		AppStoreID:    iosAdamID,
		Platform:      fleet.IOSPlatform,
		Configuration: asJSONString(productionPlist),
	}, http.StatusOK, &addDefaultResp)
	require.NotZero(t, addDefaultResp.VersionID)
	require.Equal(t, fleet.DefaultAppStoreAppVersionName, lastActivityVersionName(fleet.ActivityAddedAppStoreApp{}.ActivityName()))
	titleID := addDefaultResp.TitleID

	// add the iOS app again with a new name, a second version should be added to the same title
	var addTestResp addAppStoreAppResponse
	s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:        &team.ID,
		AppStoreID:    iosAdamID,
		Platform:      fleet.IOSPlatform,
		Name:          "Test",
		Configuration: asJSONString(testPlist),
	}, http.StatusOK, &addTestResp)
	require.Equal(t, titleID, addTestResp.TitleID)
	require.NotEqual(t, addDefaultResp.VersionID, addTestResp.VersionID)
	require.Equal(t, "Test", lastActivityVersionName(fleet.ActivityAddedAppStoreApp{}.ActivityName()))

	// add the iOS app with a name that already exists, the request should conflict
	s.Do("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:     &team.ID,
		AppStoreID: iosAdamID,
		Platform:   fleet.IOSPlatform,
		Name:       "Test",
	}, http.StatusConflict)

	// add the iOS app with the existing name in a different case, the request should conflict
	s.Do("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:     &team.ID,
		AppStoreID: iosAdamID,
		Platform:   fleet.IOSPlatform,
		Name:       "TEST",
	}, http.StatusConflict)

	// add the iOS app with the existing name written with an accent, the request should conflict instead of updating the existing version
	s.Do("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:      &team.ID,
		AppStoreID:  iosAdamID,
		Platform:    fleet.IOSPlatform,
		Name:        "Tëst",
		SelfService: true,
	}, http.StatusConflict)

	// add the macOS app twice, the second version should conflict
	s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:     &team.ID,
		AppStoreID: macOSAdamID,
		Platform:   fleet.MacOSPlatform,
	}, http.StatusOK, &addAppStoreAppResponse{})
	s.Do("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:     &team.ID,
		AppStoreID: macOSAdamID,
		Platform:   fleet.MacOSPlatform,
		Name:       "Second",
	}, http.StatusConflict)

	// get the title, both versions should be listed in the order they were added
	var titleResp getSoftwareTitleResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/software/titles/%d", titleID), nil, http.StatusOK, &titleResp,
		"fleet_id", fmt.Sprint(team.ID))
	require.Len(t, titleResp.SoftwareTitle.AppStoreApps, 2)
	require.Equal(t, addDefaultResp.VersionID, titleResp.SoftwareTitle.AppStoreApps[0].VPPAppsTeamsID)
	require.Equal(t, fleet.DefaultAppStoreAppVersionName, titleResp.SoftwareTitle.AppStoreApps[0].VersionName)
	require.Equal(t, addTestResp.VersionID, titleResp.SoftwareTitle.AppStoreApps[1].VPPAppsTeamsID)
	require.Equal(t, "Test", titleResp.SoftwareTitle.AppStoreApps[1].VersionName)
	var gotTestPlist string
	require.NoError(t, json.Unmarshal(titleResp.SoftwareTitle.AppStoreApps[1].Configuration, &gotTestPlist))
	require.Equal(t, testPlist, gotTestPlist)
	require.Equal(t, iosAdamID, titleResp.SoftwareTitle.AppStoreApps[0].AdamID)
	var gotFirstPlist string
	require.NoError(t, json.Unmarshal(titleResp.SoftwareTitle.AppStoreApps[0].Configuration, &gotFirstPlist))
	require.Equal(t, productionPlist, gotFirstPlist)

	// read the vpp_token of both versions, each should have the token the app was added from
	require.NotNil(t, titleResp.SoftwareTitle.AppStoreApps[0].VPPToken)
	require.Equal(t, validToken.Token.ID, titleResp.SoftwareTitle.AppStoreApps[0].VPPToken.ID)
	require.Equal(t, titleResp.SoftwareTitle.AppStoreApps[0].VPPToken, titleResp.SoftwareTitle.AppStoreApps[1].VPPToken)

	// read the raw title, app_store_app should not be returned next to app_store_apps
	rawRes := s.DoRaw("GET", fmt.Sprintf("/api/latest/fleet/software/titles/%d", titleID), nil, http.StatusOK, "fleet_id", fmt.Sprint(team.ID))
	rawBody, err := io.ReadAll(rawRes.Body)
	require.NoError(t, err)
	require.Contains(t, string(rawBody), `"app_store_apps"`)
	require.NotContains(t, string(rawBody), `"app_store_app"`)

	// read the raw titles list for the fleet, app_store_app should not be returned
	rawRes = s.DoRaw("GET", "/api/latest/fleet/software/titles", nil, http.StatusOK, "fleet_id", fmt.Sprint(team.ID))
	rawBody, err = io.ReadAll(rawRes.Body)
	require.NoError(t, err)
	require.Contains(t, string(rawBody), `"app_store_apps"`)
	require.NotContains(t, string(rawBody), `"app_store_app"`)

	// read the raw titles list without a fleet, app_store_app should not be returned
	rawRes = s.DoRaw("GET", "/api/latest/fleet/software/titles", nil, http.StatusOK)
	rawBody, err = io.ReadAll(rawRes.Body)
	require.NoError(t, err)
	require.NotContains(t, string(rawBody), `"app_store_app"`)

	// read the raw hosts list filtered by the title, its software_title should have app_store_apps without app_store_app
	rawRes = s.DoRaw("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, "software_title_id", fmt.Sprint(titleID), "fleet_id", fmt.Sprint(team.ID))
	rawBody, err = io.ReadAll(rawRes.Body)
	require.NoError(t, err)
	require.Contains(t, string(rawBody), `"app_store_apps"`)
	require.NotContains(t, string(rawBody), `"app_store_app"`)

	// read the raw iOS setup experience software, app_store_app should be returned for the title
	rawRes = s.DoRaw("GET", "/api/latest/fleet/setup_experience/software", nil, http.StatusOK, "platform", string(fleet.IOSPlatform), "fleet_id", fmt.Sprint(team.ID))
	rawBody, err = io.ReadAll(rawRes.Body)
	require.NoError(t, err)
	require.Contains(t, string(rawBody), `"app_store_app"`)

	// edit the title without a version id, the request should be rejected since the title has two versions
	s.Do("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", titleID),
		&updateAppStoreAppRequest{TeamID: &team.ID, SelfService: new(true)}, http.StatusBadRequest)

	// edit the title with the version id of another title, the version should not be found
	var addIPadOSResp addAppStoreAppResponse
	s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:     &team.ID,
		AppStoreID: ipadOSAdamID,
		Platform:   fleet.IPadOSPlatform,
	}, http.StatusOK, &addIPadOSResp)
	s.Do("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", titleID),
		&updateAppStoreAppRequest{TeamID: &team.ID, VersionID: &addIPadOSResp.VersionID, SelfService: new(true)}, http.StatusNotFound)

	// edit the title in another fleet with this fleet's version id, the version should not be found
	s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:     &otherTeam.ID,
		AppStoreID: iosAdamID,
		Platform:   fleet.IOSPlatform,
	}, http.StatusOK, &addAppStoreAppResponse{})
	s.Do("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", titleID),
		&updateAppStoreAppRequest{TeamID: &otherTeam.ID, VersionID: &addTestResp.VersionID, SelfService: new(true)}, http.StatusNotFound)

	// rename the second version to the first version's name, the request should conflict
	s.Do("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", titleID),
		&updateAppStoreAppRequest{TeamID: &team.ID, VersionID: &addTestResp.VersionID, Name: new(fleet.DefaultAppStoreAppVersionName)}, http.StatusConflict)

	// rename the second version to the first version's name in a different case, the request should conflict
	s.Do("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", titleID),
		&updateAppStoreAppRequest{TeamID: &team.ID, VersionID: &addTestResp.VersionID, Name: new("DEFAULT VERSION")}, http.StatusConflict)

	// rename the second version to a blank name, the request should be rejected
	s.Do("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", titleID),
		&updateAppStoreAppRequest{TeamID: &team.ID, VersionID: &addTestResp.VersionID, Name: new("  ")}, http.StatusUnprocessableEntity)

	// add and rename a version to a 256 character name, both requests should be rejected with the length limit
	longName := strings.Repeat("a", fleet.MaxAppStoreAppVersionNameLength+1)
	res := s.Do("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:     &team.ID,
		AppStoreID: iosAdamID,
		Platform:   fleet.IOSPlatform,
		Name:       longName,
	}, http.StatusUnprocessableEntity)
	require.Contains(t, extractServerErrorText(res.Body), "can't be longer than 255 characters")
	res = s.Do("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", titleID),
		&updateAppStoreAppRequest{TeamID: &team.ID, VersionID: &addTestResp.VersionID, Name: &longName}, http.StatusUnprocessableEntity)
	require.Contains(t, extractServerErrorText(res.Body), "can't be longer than 255 characters")

	// edit the second version's name, configuration, and auto updates, only the second version should change
	const editedTestPlist = `<dict><key>ServerURL</key><string>https://edited-test.example.com</string></dict>`
	var updResp updateAppStoreAppResponse
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", titleID),
		&updateAppStoreAppRequest{
			TeamID:              &team.ID,
			VersionID:           &addTestResp.VersionID,
			Name:                new("Staging"),
			Configuration:       asJSONString(editedTestPlist),
			AutoUpdateEnabled:   new(true),
			AutoUpdateStartTime: new("01:00"),
			AutoUpdateEndTime:   new("03:00"),
		}, http.StatusOK, &updResp)
	require.NotNil(t, updResp.AppStoreApp)
	require.Equal(t, addTestResp.VersionID, updResp.AppStoreApp.VPPAppsTeamsID)
	require.Equal(t, "Staging", updResp.AppStoreApp.VersionName)
	require.NotNil(t, updResp.AppStoreApp.VPPToken)
	require.Equal(t, validToken.Token.ID, updResp.AppStoreApp.VPPToken.ID)
	require.NotNil(t, updResp.AppStoreApp.AutoUpdateEnabled)
	require.True(t, *updResp.AppStoreApp.AutoUpdateEnabled)
	require.Equal(t, "Staging", lastActivityVersionName(fleet.ActivityEditedAppStoreApp{}.ActivityName()))

	titleResp = getSoftwareTitleResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/software/titles/%d", titleID), nil, http.StatusOK, &titleResp,
		"fleet_id", fmt.Sprint(team.ID))
	require.Len(t, titleResp.SoftwareTitle.AppStoreApps, 2)
	firstVersion := titleResp.SoftwareTitle.AppStoreApps[0]
	secondVersion := titleResp.SoftwareTitle.AppStoreApps[1]
	require.Equal(t, fleet.DefaultAppStoreAppVersionName, firstVersion.VersionName)
	require.Nil(t, firstVersion.AutoUpdateEnabled)
	require.NoError(t, json.Unmarshal(firstVersion.Configuration, &gotFirstPlist))
	require.Equal(t, productionPlist, gotFirstPlist)
	require.Equal(t, "Staging", secondVersion.VersionName)
	require.NotNil(t, secondVersion.AutoUpdateEnabled)
	require.True(t, *secondVersion.AutoUpdateEnabled)
	require.Equal(t, "01:00", *secondVersion.AutoUpdateStartTime)
	require.Equal(t, "03:00", *secondVersion.AutoUpdateEndTime)
	require.NoError(t, json.Unmarshal(secondVersion.Configuration, &gotTestPlist))
	require.Equal(t, editedTestPlist, gotTestPlist)

	// per-item URLs carry the version id in the path
	appURL := func(tID, vID uint) string {
		return fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_apps/%d", tID, vID)
	}
	pkgURL := func(tID, pkgID uint) string {
		return fmt.Sprintf("/api/latest/fleet/software/titles/%d/packages/%d", tID, pkgID)
	}

	// edit the first version by URL with a stray version_id naming the second, only the first version should change
	updResp = updateAppStoreAppResponse{}
	s.DoJSON("PATCH", appURL(titleID, addDefaultResp.VersionID),
		map[string]any{"fleet_id": team.ID, "version_id": addTestResp.VersionID, "self_service": true}, http.StatusOK, &updResp)
	require.NotNil(t, updResp.AppStoreApp)
	require.Equal(t, addDefaultResp.VersionID, updResp.AppStoreApp.VPPAppsTeamsID)
	require.True(t, updResp.AppStoreApp.SelfService)
	titleResp = getSoftwareTitleResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/software/titles/%d", titleID), nil, http.StatusOK, &titleResp,
		"fleet_id", fmt.Sprint(team.ID))
	require.Len(t, titleResp.SoftwareTitle.AppStoreApps, 2)
	require.True(t, titleResp.SoftwareTitle.AppStoreApps[0].SelfService)
	require.False(t, titleResp.SoftwareTitle.AppStoreApps[1].SelfService)
	require.Equal(t, "Staging", titleResp.SoftwareTitle.AppStoreApps[1].VersionName)

	// a package on the fleet, for cross-type checks
	pkgFile, err := fleet.NewTempFileReader(strings.NewReader("#!/bin/bash\necho 'cross'\n"), func() string { return t.TempDir() })
	require.NoError(t, err)
	defer pkgFile.Close()
	s.uploadSoftwareInstaller(t, &fleet.UploadSoftwareInstallerPayload{
		Filename: "app-store-versions-cross.sh", TeamID: &team.ID, InstallerFile: pkgFile,
	}, http.StatusOK, "")
	var pkgTitleID, pkgID uint
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &pkgTitleID,
			`SELECT title_id FROM software_installers WHERE global_or_team_id = ? AND filename = ?`, team.ID, "app-store-versions-cross.sh")
	})
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &pkgID,
			`SELECT id FROM software_installers WHERE global_or_team_id = ? AND filename = ?`, team.ID, "app-store-versions-cross.sh")
	})

	// wrong title, wrong fleet, unknown id, and cross-type ids all return 404
	for _, tc := range []struct {
		name    string
		url     string
		fleetID uint
	}{
		{"wrong title", appURL(addIPadOSResp.TitleID, addDefaultResp.VersionID), team.ID},
		{"wrong fleet", appURL(titleID, addTestResp.VersionID), otherTeam.ID},
		{"unknown id", appURL(titleID, 999999), team.ID},
		{"zero id", appURL(titleID, 0), team.ID},
		{"package id on app store url", appURL(pkgTitleID, pkgID), team.ID},
		{"version id on package url", pkgURL(titleID, addDefaultResp.VersionID), team.ID},
	} {
		if strings.Contains(tc.url, "/packages/") {
			body, headers := generateMultipartRequest(t, "", "", nil, s.token, map[string][]string{
				"fleet_id": {fmt.Sprint(tc.fleetID)}, "self_service": {"true"},
			})
			s.DoRawWithHeaders("PATCH", tc.url, body.Bytes(), http.StatusNotFound, headers)
		} else {
			s.Do("PATCH", tc.url, map[string]any{"fleet_id": tc.fleetID, "self_service": true}, http.StatusNotFound)
		}
		s.Do("DELETE", tc.url, nil, http.StatusNotFound, "fleet_id", fmt.Sprint(tc.fleetID))
	}

	// the old package PATCH without installer_id on the App Store-only title keeps its 400
	oldBody, oldHeaders := generateMultipartRequest(t, "", "", nil, s.token, map[string][]string{
		"fleet_id": {fmt.Sprint(team.ID)}, "self_service": {"true"},
	})
	s.DoRawWithHeaders("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/package", titleID), oldBody.Bytes(),
		http.StatusBadRequest, oldHeaders)

	// a user without access to the fleet gets 403 before any id lookup
	otherMaintainer := &fleet.User{
		Name:  "app-store-app-versions-other-maintainer",
		Email: "app-store-app-versions-other-maintainer@example.com",
		Teams: []fleet.UserTeam{{Team: *otherTeam, Role: fleet.RoleMaintainer}},
	}
	require.NoError(t, otherMaintainer.SetPassword(test.GoodPassword, 10, 10))
	_, err = s.ds.NewUser(ctx, otherMaintainer)
	require.NoError(t, err)
	adminToken := s.token
	defer func() { s.token = adminToken }()
	s.token = s.getTestToken(otherMaintainer.Email, test.GoodPassword)
	for _, id := range []uint{addDefaultResp.VersionID, 999999, 0} {
		s.Do("PATCH", appURL(titleID, id), map[string]any{"fleet_id": team.ID, "self_service": true}, http.StatusForbidden)
		s.Do("DELETE", appURL(titleID, id), nil, http.StatusForbidden, "fleet_id", fmt.Sprint(team.ID))
	}
	s.token = adminToken

	// add a third version and delete it by URL with a stray version_id naming the first, only the third should be deleted
	var addPerItemResp addAppStoreAppResponse
	s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:     &team.ID,
		AppStoreID: iosAdamID,
		Platform:   fleet.IOSPlatform,
		Name:       "Per item",
	}, http.StatusOK, &addPerItemResp)
	s.Do("DELETE", appURL(titleID, addPerItemResp.VersionID), nil, http.StatusNoContent,
		"fleet_id", fmt.Sprint(team.ID), "version_id", fmt.Sprint(addDefaultResp.VersionID))
	require.Equal(t, "Per item", lastActivityVersionName(fleet.ActivityDeletedAppStoreApp{}.ActivityName()))
	titleResp = getSoftwareTitleResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/software/titles/%d", titleID), nil, http.StatusOK, &titleResp,
		"fleet_id", fmt.Sprint(team.ID))
	require.Len(t, titleResp.SoftwareTitle.AppStoreApps, 2)
	require.Equal(t, addDefaultResp.VersionID, titleResp.SoftwareTitle.AppStoreApps[0].VPPAppsTeamsID)
	require.Equal(t, addTestResp.VersionID, titleResp.SoftwareTitle.AppStoreApps[1].VPPAppsTeamsID)

	// get the title without a fleet, no App Store app versions should be returned
	titleResp = getSoftwareTitleResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/software/titles/%d", titleID), nil, http.StatusOK, &titleResp)
	require.Nil(t, titleResp.SoftwareTitle.AppStoreApps)

	// rename the other fleet's only version, then apply GitOps with the app without versions, the renamed version should be replaced by a new Default version
	otherVersions, err := s.ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, otherTeam.ID, titleID)
	require.NoError(t, err)
	require.Len(t, otherVersions, 1)
	renamedVersionID := otherVersions[0].VPPAppsTeamsID
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", titleID),
		&updateAppStoreAppRequest{TeamID: &otherTeam.ID, Name: new("Renamed")}, http.StatusOK, &updateAppStoreAppResponse{})
	s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps/batch",
		batchAssociateAppStoreAppsRequest{Apps: []fleet.VPPBatchPayload{{AppStoreID: iosAdamID, Platform: fleet.IOSPlatform, SelfService: true}}},
		http.StatusOK, &batchAssociateAppStoreAppsResponse{}, "fleet_name", otherTeam.Name)
	otherVersions, err = s.ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, otherTeam.ID, titleID)
	require.NoError(t, err)
	require.Len(t, otherVersions, 1)
	require.Equal(t, fleet.DefaultAppStoreAppVersionName, otherVersions[0].VersionName)
	require.NotEqual(t, renamedVersionID, otherVersions[0].VPPAppsTeamsID)
	require.True(t, otherVersions[0].SelfService)

	// set a display name and a custom icon, then delete the second version, the first version should still show both
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", titleID),
		&updateAppStoreAppRequest{TeamID: &team.ID, VersionID: &addDefaultResp.VersionID, DisplayName: new("Renamed app")},
		http.StatusOK, &updateAppStoreAppResponse{})
	iconBytes, err := os.ReadFile("testdata/icons/valid-icon.png")
	require.NoError(t, err)
	iconBody, iconHeaders := generateMultipartRequest(t, "icon", "icon.png", iconBytes, s.token, nil)
	s.DoRawWithHeaders("PUT", fmt.Sprintf("/api/latest/fleet/software/titles/%d/icon?fleet_id=%d", titleID, team.ID),
		iconBody.Bytes(), http.StatusOK, iconHeaders)

	// delete the title with the version id of another title, the version should not be found
	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/software/titles/%d/available_for_install", titleID), nil, http.StatusNotFound,
		"fleet_id", fmt.Sprint(team.ID), "version_id", fmt.Sprint(addIPadOSResp.VersionID))

	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/software/titles/%d/available_for_install", titleID), nil, http.StatusNoContent,
		"fleet_id", fmt.Sprint(team.ID), "version_id", fmt.Sprint(addTestResp.VersionID))
	require.Equal(t, "Staging", lastActivityVersionName(fleet.ActivityDeletedAppStoreApp{}.ActivityName()))

	titleResp = getSoftwareTitleResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/software/titles/%d", titleID), nil, http.StatusOK, &titleResp,
		"fleet_id", fmt.Sprint(team.ID))
	require.Len(t, titleResp.SoftwareTitle.AppStoreApps, 1)
	require.Equal(t, addDefaultResp.VersionID, titleResp.SoftwareTitle.AppStoreApps[0].VPPAppsTeamsID)
	require.Equal(t, "Renamed app", titleResp.SoftwareTitle.AppStoreApps[0].DisplayName)
	_, err = s.ds.GetSoftwareTitleIcon(ctx, team.ID, titleID)
	require.NoError(t, err)

	// edit the title without a version id now that it has one version, the edit should apply to that version
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", titleID),
		&updateAppStoreAppRequest{TeamID: &team.ID, SelfService: new(true)}, http.StatusOK, &updateAppStoreAppResponse{})

	// add the iOS app to Unassigned under ten names, the eleventh version should be rejected
	for i := range fleet.MaxAppStoreAppVersions {
		s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
			TeamID:     new(uint(0)),
			AppStoreID: iosAdamID,
			Platform:   fleet.IOSPlatform,
			Name:       fmt.Sprintf("Version %d", i),
		}, http.StatusOK, &addAppStoreAppResponse{})
	}
	s.Do("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:     new(uint(0)),
		AppStoreID: iosAdamID,
		Platform:   fleet.IOSPlatform,
		Name:       "One too many",
	}, http.StatusBadRequest)

	// delete the title in Unassigned without a version id, every version should be deleted
	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/software/titles/%d/available_for_install", titleID), nil, http.StatusNoContent,
		"fleet_id", "0")
	s.Do("GET", fmt.Sprintf("/api/latest/fleet/software/titles/%d", titleID), nil, http.StatusNotFound, "fleet_id", "0")

	// delete the last version in the fleet, the display name and icon should be deleted with it
	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/software/titles/%d/available_for_install", titleID), nil, http.StatusNoContent,
		"fleet_id", fmt.Sprint(team.ID), "version_id", fmt.Sprint(addDefaultResp.VersionID))
	_, err = s.ds.GetVPPAppMetadataByTeamAndTitleID(ctx, &team.ID, titleID)
	require.True(t, fleet.IsNotFound(err))
	var displayNameCount int
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &displayNameCount,
			`SELECT COUNT(*) FROM software_title_display_names WHERE team_id = ? AND software_title_id = ?`, team.ID, titleID)
	})
	require.Zero(t, displayNameCount)
	_, err = s.ds.GetSoftwareTitleIcon(ctx, team.ID, titleID)
	require.True(t, fleet.IsNotFound(err))

	// Auto-update coverage for the single-add endpoint (batch path already covered in TestBatchAppStoreAppVersions).
	addTeam, err := s.ds.NewTeam(ctx, &fleet.Team{Name: "add-endpoint-auto-update"})
	require.NoError(t, err)

	// Valid 60+ min iOS window persists, and the activity carries the schedule.
	var addAutoResp addAppStoreAppResponse
	s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:              &addTeam.ID,
		AppStoreID:          iosAdamID,
		Platform:            fleet.IOSPlatform,
		Name:                "Valid Window",
		AutoUpdateEnabled:   new(true),
		AutoUpdateStartTime: new("01:00"),
		AutoUpdateEndTime:   new("03:00"),
	}, http.StatusOK, &addAutoResp)
	addedVersions, err := s.ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, addTeam.ID, addAutoResp.TitleID)
	require.NoError(t, err)
	require.Len(t, addedVersions, 1)
	require.NotNil(t, addedVersions[0].AutoUpdateEnabled)
	require.True(t, *addedVersions[0].AutoUpdateEnabled)
	require.Equal(t, "01:00", *addedVersions[0].AutoUpdateStartTime)
	require.Equal(t, "03:00", *addedVersions[0].AutoUpdateEndTime)
	// Activity carries the window.
	var addActivities listActivitiesResponse
	s.DoJSON("GET", "/api/latest/fleet/activities", nil, http.StatusOK, &addActivities,
		"order_key", "id", "order_direction", "desc", "per_page", "1")
	require.Len(t, addActivities.Activities, 1)
	require.Equal(t, fleet.ActivityAddedAppStoreApp{}.ActivityName(), addActivities.Activities[0].Type)
	var addDetails struct {
		AutoUpdateEnabled   *bool   `json:"auto_update_enabled"`
		AutoUpdateStartTime *string `json:"auto_update_window_start"`
		AutoUpdateEndTime   *string `json:"auto_update_window_end"`
	}
	require.NoError(t, json.Unmarshal(*addActivities.Activities[0].Details, &addDetails))
	require.NotNil(t, addDetails.AutoUpdateEnabled)
	require.True(t, *addDetails.AutoUpdateEnabled)
	require.Equal(t, "01:00", *addDetails.AutoUpdateStartTime)
	require.Equal(t, "03:00", *addDetails.AutoUpdateEndTime)

	// Sub-hour window rejected at the service boundary.
	res = s.Do("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:              &addTeam.ID,
		AppStoreID:          ipadOSAdamID,
		Platform:            fleet.IPadOSPlatform,
		Name:                "Short Window",
		AutoUpdateEnabled:   new(true),
		AutoUpdateStartTime: new("23:30"),
		AutoUpdateEndTime:   new("00:15"),
	}, http.StatusUnprocessableEntity)
	require.Contains(t, extractServerErrorText(res.Body), "at least one hour long")

	// Malformed times (not HH:MM) rejected at the service boundary.
	res = s.Do("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:              &addTeam.ID,
		AppStoreID:          ipadOSAdamID,
		Platform:            fleet.IPadOSPlatform,
		Name:                "Malformed Window",
		AutoUpdateEnabled:   new(true),
		AutoUpdateStartTime: new("not-a-time"),
		AutoUpdateEndTime:   new("03:00"),
	}, http.StatusUnprocessableEntity)
	require.Contains(t, extractServerErrorText(res.Body), "HH:MM")

	// macOS is unsupported; auto-update fields are dropped silently.
	var addMacAutoResp addAppStoreAppResponse
	s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:              &addTeam.ID,
		AppStoreID:          macOSAdamID,
		Platform:            fleet.MacOSPlatform,
		Name:                "macOS With Window",
		AutoUpdateEnabled:   new(true),
		AutoUpdateStartTime: new("01:00"),
		AutoUpdateEndTime:   new("03:00"),
	}, http.StatusOK, &addMacAutoResp)
	macVersions, err := s.ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, addTeam.ID, addMacAutoResp.TitleID)
	require.NoError(t, err)
	require.Len(t, macVersions, 1)
	require.Nil(t, macVersions[0].AutoUpdateEnabled, "macOS should not persist auto-update fields")
	require.Nil(t, macVersions[0].AutoUpdateStartTime)
	require.Nil(t, macVersions[0].AutoUpdateEndTime)
	// Activity for the macOS add should also omit the window.
	var macActivities listActivitiesResponse
	s.DoJSON("GET", "/api/latest/fleet/activities", nil, http.StatusOK, &macActivities,
		"order_key", "id", "order_direction", "desc", "per_page", "1")
	require.Len(t, macActivities.Activities, 1)
	require.Equal(t, fleet.ActivityAddedAppStoreApp{}.ActivityName(), macActivities.Activities[0].Type)
	var macDetails struct {
		AutoUpdateEnabled   *bool   `json:"auto_update_enabled"`
		AutoUpdateStartTime *string `json:"auto_update_window_start"`
		AutoUpdateEndTime   *string `json:"auto_update_window_end"`
	}
	require.NoError(t, json.Unmarshal(*macActivities.Activities[0].Details, &macDetails))
	require.Nil(t, macDetails.AutoUpdateEnabled)
	require.Nil(t, macDetails.AutoUpdateStartTime)
	require.Nil(t, macDetails.AutoUpdateEndTime)
}

func (s *integrationMDMTestSuite) TestAppStoreAppVersionsConcurrentAdds() {
	t := s.T()
	s.setSkipWorkerJobs(t)
	ctx := t.Context()

	orgName := "Concurrent Adds Org"
	token := "appstoreappversionsconcurrenttoken" //nolint:gosec // G101: test value, not a real credential
	expDate := time.Now().Add(200 * time.Hour).UTC().Round(time.Second).Format(fleet.VPPTimeFormat)
	tokenJSON := fmt.Sprintf(`{"expDate":%q,"token":%q,"orgName":%q}`, expDate, token, orgName)
	dev_mode.SetOverride("FLEET_DEV_VPP_URL", s.appleVPPConfigSrv.URL, t)

	var validToken uploadVPPTokenResponse
	s.uploadDataViaForm("/api/latest/fleet/vpp_tokens", "token", "token.vpptoken",
		[]byte(base64.StdEncoding.EncodeToString([]byte(tokenJSON))), http.StatusAccepted, "", &validToken)
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/vpp_tokens/%d/fleets", validToken.Token.ID),
		patchVPPTokensTeamsRequest{TeamIDs: []uint{}}, http.StatusOK, &patchVPPTokensTeamsResponse{})

	// Adam ID "1" is macOS and "2" is iOS in the mock VPP server.
	const macOSAdamID = "1"
	const iosAdamID = "2"

	type addResult struct {
		status    int
		errText   string
		versionID uint
	}
	// addConcurrently sends one add per name at the same time and returns the results in the order of names.
	addConcurrently := func(teamID uint, adamID string, platform fleet.InstallableDevicePlatform, names ...string) []addResult {
		results := make([]addResult, len(names))
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i, name := range names {
			body, err := json.Marshal(&addAppStoreAppRequest{TeamID: &teamID, AppStoreID: adamID, Platform: platform, Name: name})
			require.NoError(t, err)
			wg.Go(func() {
				<-start
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.server.URL+"/api/latest/fleet/software/app_store_apps", bytes.NewReader(body))
				if err != nil {
					results[i].errText = err.Error()
					return
				}
				req.Header.Set("Authorization", "Bearer "+s.token)
				resp, err := fleethttp.NewClient().Do(req)
				if err != nil {
					results[i].errText = err.Error()
					return
				}
				defer resp.Body.Close()
				respBody, err := io.ReadAll(resp.Body)
				if err != nil {
					results[i].errText = err.Error()
					return
				}
				results[i].status = resp.StatusCode
				if resp.StatusCode == http.StatusOK {
					var addResp addAppStoreAppResponse
					if err := json.Unmarshal(respBody, &addResp); err != nil {
						results[i].errText = err.Error()
						return
					}
					results[i].versionID = addResp.VersionID
					return
				}
				results[i].errText = extractServerErrorText(bytes.NewReader(respBody))
			})
		}
		close(start)
		wg.Wait()
		return results
	}

	// requireOneAdded checks that exactly one add succeeded and the other got wantStatus with wantErr in its message.
	requireOneAdded := func(results []addResult, wantStatus int, wantErr string) {
		require.Len(t, results, 2)
		won, lost := results[0], results[1]
		if lost.status == http.StatusOK {
			won, lost = lost, won
		}
		require.Equal(t, http.StatusOK, won.status, "results: %+v", results)
		require.NotZero(t, won.versionID)
		require.Equal(t, wantStatus, lost.status, "results: %+v", results)
		require.Contains(t, lost.errText, wantErr)
	}

	versionCount := func(teamID uint, adamID string, platform fleet.InstallableDevicePlatform) uint {
		count, _, err := s.ds.GetAppStoreAppVersionCount(ctx, &teamID, fleet.VPPAppID{AdamID: adamID, Platform: platform}, "")
		require.NoError(t, err)
		return count
	}

	// The race doesn't lose every time, so repeat each case.
	const rounds = 5
	for round := range rounds {
		team, err := s.ds.NewTeam(ctx, &fleet.Team{Name: fmt.Sprintf("app-store-app-versions-concurrent-%d", round)})
		require.NoError(t, err)

		var firstAdded addAppStoreAppResponse
		for i := range fleet.MaxAppStoreAppVersions - 1 {
			var addResp addAppStoreAppResponse
			s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
				TeamID:     &team.ID,
				AppStoreID: iosAdamID,
				Platform:   fleet.IOSPlatform,
				Name:       fmt.Sprintf("v%d", i),
			}, http.StatusOK, &addResp)
			if i == 0 {
				firstAdded = addResp
			}
		}

		// Two new names for the last free slot: one is added, the other hits the version limit.
		requireOneAdded(addConcurrently(team.ID, iosAdamID, fleet.IOSPlatform, "x", "y"),
			http.StatusBadRequest, fmt.Sprintf("An app can have at most %d versions per fleet.", fleet.MaxAppStoreAppVersions))
		require.EqualValues(t, fleet.MaxAppStoreAppVersions, versionCount(team.ID, iosAdamID, fleet.IOSPlatform))

		// Delete one version and add one name twice: one is added, the other conflicts on the name.
		s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_apps/%d", firstAdded.TitleID, firstAdded.VersionID),
			nil, http.StatusNoContent, "fleet_id", fmt.Sprint(team.ID))
		requireOneAdded(addConcurrently(team.ID, iosAdamID, fleet.IOSPlatform, "dup", "dup"),
			http.StatusConflict, `A version named "dup"`)
		require.EqualValues(t, fleet.MaxAppStoreAppVersions, versionCount(team.ID, iosAdamID, fleet.IOSPlatform))

		// Two first adds of a macOS app: one is added, the other conflicts on the one-version rule.
		requireOneAdded(addConcurrently(team.ID, macOSAdamID, fleet.MacOSPlatform, "a", "b"),
			http.StatusConflict, "macOS App Store apps can only have one version")
		require.EqualValues(t, 1, versionCount(team.ID, macOSAdamID, fleet.MacOSPlatform))
	}
}

func (s *integrationMDMTestSuite) TestBatchAppStoreAppVersions() {
	t := s.T()
	s.setSkipWorkerJobs(t)
	ctx := t.Context()

	team, err := s.ds.NewTeam(ctx, &fleet.Team{Name: "batch-app-store-app-versions-team"})
	require.NoError(t, err)

	orgName := "Fleet Device Management Inc."
	token := "batchappstoreappversionstoken" //nolint:gosec // G101: test value, not a real credential
	expDate := time.Now().Add(200 * time.Hour).UTC().Round(time.Second).Format(fleet.VPPTimeFormat)
	tokenJSON := fmt.Sprintf(`{"expDate":%q,"token":%q,"orgName":%q}`, expDate, token, orgName)
	dev_mode.SetOverride("FLEET_DEV_VPP_URL", s.appleVPPConfigSrv.URL, t)

	// Adam ID "1" is macOS and "2" is iOS in the mock VPP server.
	const macOSAdamID = "1"
	const iosAdamID = "2"

	var validToken uploadVPPTokenResponse
	s.uploadDataViaForm("/api/latest/fleet/vpp_tokens", "token", "token.vpptoken",
		[]byte(base64.StdEncoding.EncodeToString([]byte(tokenJSON))), http.StatusAccepted, "", &validToken)

	// Assign the token to all fleets so the apps can be added to Unassigned too
	var resPatchVPP patchVPPTokensTeamsResponse
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/vpp_tokens/%d/fleets", validToken.Token.ID),
		patchVPPTokensTeamsRequest{TeamIDs: []uint{}}, http.StatusOK, &resPatchVPP)

	asJSONString := func(s string) json.RawMessage {
		b, err := json.Marshal(s)
		require.NoError(t, err)
		return json.RawMessage(b)
	}

	const productionPlist = `<dict><key>ServerURL</key><string>https://production.example.com</string></dict>`
	const testPlist = `<dict><key>ServerURL</key><string>https://test.example.com</string></dict>`
	productionVersion := fleet.VPPBatchPayload{
		AppStoreID: iosAdamID, Platform: fleet.IOSPlatform, VersionName: "Production", InstallDuringSetup: new(true),
		Configuration: asJSONString(productionPlist), AutoUpdateEnabled: new(true), AutoUpdateStartTime: new("01:00"), AutoUpdateEndTime: new("03:00"),
	}
	testVersion := fleet.VPPBatchPayload{
		AppStoreID: iosAdamID, Platform: fleet.IOSPlatform, VersionName: "Test", InstallDuringSetup: new(true),
		SelfService: true, Configuration: asJSONString(testPlist),
	}

	cases := []struct {
		name        string
		fleetID     uint
		queryParams []string
	}{
		{name: "no team", fleetID: 0, queryParams: nil},
		{name: "team", fleetID: team.ID, queryParams: []string{"fleet_name", team.Name}},
	}
	for _, c := range cases {
		t.Log(c.name)
		fleetID := c.fleetID

		// apply two versions of the iOS app, both should be added in list order and only the first should install during setup
		var batchResp batchAssociateAppStoreAppsResponse
		s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps/batch",
			batchAssociateAppStoreAppsRequest{Apps: []fleet.VPPBatchPayload{productionVersion, testVersion}},
			http.StatusOK, &batchResp, c.queryParams...)
		require.Len(t, batchResp.Apps, 2)
		titleID := *batchResp.Apps[0].TitleID
		versions, err := s.ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, fleetID, titleID)
		require.NoError(t, err)
		require.Len(t, versions, 2)
		productionID := versions[0].VPPAppsTeamsID
		testID := versions[1].VPPAppsTeamsID
		require.Equal(t, "Production", versions[0].VersionName)
		require.False(t, versions[0].SelfService)
		require.Equal(t, productionPlist, string(versions[0].Configuration))
		require.True(t, *versions[0].AutoUpdateEnabled)
		require.Equal(t, "01:00", *versions[0].AutoUpdateStartTime)
		require.Equal(t, "Test", versions[1].VersionName)
		require.True(t, versions[1].SelfService)
		require.Equal(t, testPlist, string(versions[1].Configuration))
		require.Nil(t, versions[1].AutoUpdateEnabled)
		forSetup, err := s.ds.GetVPPAppsToInstallDuringSetupExperience(ctx, &fleetID, string(fleet.IOSPlatform))
		require.NoError(t, err)
		require.Len(t, forSetup, 1)
		require.Equal(t, productionID, forSetup[0].AppTeamID)

		// apply the versions in reverse order, the versions should keep their ids and order
		s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps/batch",
			batchAssociateAppStoreAppsRequest{Apps: []fleet.VPPBatchPayload{testVersion, productionVersion}},
			http.StatusOK, &batchResp, c.queryParams...)
		versions, err = s.ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, fleetID, titleID)
		require.NoError(t, err)
		require.Len(t, versions, 2)
		require.Equal(t, productionID, versions[0].VPPAppsTeamsID)
		require.Equal(t, testID, versions[1].VPPAppsTeamsID)
		require.True(t, *versions[0].AutoUpdateEnabled)

		// dry run two versions with the same name in a different case, the request should fail
		caseVersion := testVersion
		caseVersion.VersionName = "test"
		res := s.Do("POST", "/api/latest/fleet/software/app_store_apps/batch",
			batchAssociateAppStoreAppsRequest{Apps: []fleet.VPPBatchPayload{testVersion, caseVersion}},
			http.StatusUnprocessableEntity, append([]string{"dry_run", "true"}, c.queryParams...)...)
		require.Contains(t, extractServerErrorText(res.Body), `More than one version is named "test"`)

		// dry run Test and Tëst, both names match the stored Test version in MySQL so the request should fail
		accentVersion := testVersion
		accentVersion.VersionName = "Tëst"
		res = s.Do("POST", "/api/latest/fleet/software/app_store_apps/batch",
			batchAssociateAppStoreAppsRequest{Apps: []fleet.VPPBatchPayload{productionVersion, testVersion, accentVersion}},
			http.StatusUnprocessableEntity, append([]string{"dry_run", "true"}, c.queryParams...)...)
		require.Contains(t, extractServerErrorText(res.Body), "More than one version is named")

		// dry run two new versions named Beta and Bêta, MySQL compares the names as equal so the request should fail
		betaVersion := fleet.VPPBatchPayload{AppStoreID: iosAdamID, Platform: fleet.IOSPlatform, VersionName: "Beta"}
		betaAccentVersion := fleet.VPPBatchPayload{AppStoreID: iosAdamID, Platform: fleet.IOSPlatform, VersionName: "Bêta"}
		res = s.Do("POST", "/api/latest/fleet/software/app_store_apps/batch",
			batchAssociateAppStoreAppsRequest{Apps: []fleet.VPPBatchPayload{productionVersion, testVersion, betaVersion, betaAccentVersion}},
			http.StatusUnprocessableEntity, append([]string{"dry_run", "true"}, c.queryParams...)...)
		require.Contains(t, extractServerErrorText(res.Body), `More than one version is named "Bêta"`)

		// apply the Test version renamed to tëst, the Test version should keep its id and take the new name
		renamedTestVersion := testVersion
		renamedTestVersion.VersionName = "tëst"
		s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps/batch",
			batchAssociateAppStoreAppsRequest{Apps: []fleet.VPPBatchPayload{productionVersion, renamedTestVersion}},
			http.StatusOK, &batchResp, c.queryParams...)
		versions, err = s.ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, fleetID, titleID)
		require.NoError(t, err)
		require.Len(t, versions, 2)
		require.Equal(t, testID, versions[1].VPPAppsTeamsID)
		require.Equal(t, "tëst", versions[1].VersionName)

		// apply only the Production version, the Test version should be removed
		s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps/batch",
			batchAssociateAppStoreAppsRequest{Apps: []fleet.VPPBatchPayload{productionVersion}},
			http.StatusOK, &batchResp, c.queryParams...)
		versions, err = s.ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, fleetID, titleID)
		require.NoError(t, err)
		require.Len(t, versions, 1)
		require.Equal(t, productionID, versions[0].VPPAppsTeamsID)

		// dry run the iOS app as an entry without versions and an entry with versions, the request should fail
		unnamedVersion := testVersion
		unnamedVersion.VersionName = ""
		res = s.Do("POST", "/api/latest/fleet/software/app_store_apps/batch",
			batchAssociateAppStoreAppsRequest{Apps: []fleet.VPPBatchPayload{unnamedVersion, testVersion}},
			http.StatusUnprocessableEntity, append([]string{"dry_run", "true"}, c.queryParams...)...)
		require.Contains(t, extractServerErrorText(res.Body), "The app has an entry without versions and an entry with versions")

		// apply eleven versions of the iOS app, the request should fail
		var elevenVersions []fleet.VPPBatchPayload
		for i := range 11 {
			elevenVersions = append(elevenVersions, fleet.VPPBatchPayload{AppStoreID: iosAdamID, Platform: fleet.IOSPlatform, VersionName: fmt.Sprintf("Version %d", i)})
		}
		res = s.Do("POST", "/api/latest/fleet/software/app_store_apps/batch",
			batchAssociateAppStoreAppsRequest{Apps: elevenVersions}, http.StatusUnprocessableEntity, c.queryParams...)
		require.Contains(t, extractServerErrorText(res.Body), "An app can have at most 10 versions per fleet")

		// apply two versions of the macOS app, the request should fail
		res = s.Do("POST", "/api/latest/fleet/software/app_store_apps/batch",
			batchAssociateAppStoreAppsRequest{Apps: []fleet.VPPBatchPayload{
				{AppStoreID: macOSAdamID, Platform: fleet.MacOSPlatform, VersionName: "Production"},
				{AppStoreID: macOSAdamID, Platform: fleet.MacOSPlatform, VersionName: "Test"},
			}}, http.StatusUnprocessableEntity, c.queryParams...)
		require.Contains(t, extractServerErrorText(res.Body), "macOS App Store apps can only have one version")

		// apply the iOS app without a version name, both versions should be replaced by a new Default version that installs during setup
		s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps/batch",
			batchAssociateAppStoreAppsRequest{Apps: []fleet.VPPBatchPayload{{AppStoreID: iosAdamID, Platform: fleet.IOSPlatform, InstallDuringSetup: new(true)}}},
			http.StatusOK, &batchResp, c.queryParams...)
		versions, err = s.ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, fleetID, titleID)
		require.NoError(t, err)
		require.Len(t, versions, 1)
		require.Equal(t, fleet.DefaultAppStoreAppVersionName, versions[0].VersionName)
		require.NotEqual(t, productionID, versions[0].VPPAppsTeamsID)
		require.NotEqual(t, testID, versions[0].VPPAppsTeamsID)
		forSetup, err = s.ds.GetVPPAppsToInstallDuringSetupExperience(ctx, &fleetID, string(fleet.IOSPlatform))
		require.NoError(t, err)
		require.Len(t, forSetup, 1)
		require.Equal(t, versions[0].VPPAppsTeamsID, forSetup[0].AppTeamID)

		// apply no apps, every version of the iOS app should be deleted
		s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps/batch",
			batchAssociateAppStoreAppsRequest{Apps: []fleet.VPPBatchPayload{}}, http.StatusOK, &batchResp, c.queryParams...)
		_, err = s.ds.GetAppStoreAppVersionsByTeamAndTitleID(ctx, fleetID, titleID)
		require.True(t, fleet.IsNotFound(err))
	}
}

func (s *integrationMDMTestSuite) TestAppStoreAppVersionHostPrecedence() {
	t := s.T()
	s.setSkipWorkerJobs(t)
	ctx := t.Context()

	team, err := s.ds.NewTeam(ctx, &fleet.Team{Name: "app-store-app-version-precedence-team"})
	require.NoError(t, err)
	s.setVPPTokenForTeam(team.ID)
	s.registerResetVPPProxyData(t)

	labelA, err := s.ds.NewLabel(ctx, &fleet.Label{Name: "precedence-label-a", LabelMembershipType: fleet.LabelMembershipTypeManual})
	require.NoError(t, err)
	labelB, err := s.ds.NewLabel(ctx, &fleet.Label{Name: "precedence-label-b", LabelMembershipType: fleet.LabelMembershipTypeManual})
	require.NoError(t, err)

	// Adam ID "2" is registered for iOS in the mock proxy.
	const iosAdamID = "2"
	const configA = `<dict><key>version</key><string>configuration-a</string></dict>`
	const configB = `<dict><key>version</key><string>configuration-b</string></dict>`
	configAJSON, err := json.Marshal(configA)
	require.NoError(t, err)
	configBJSON, err := json.Marshal(configB)
	require.NoError(t, err)

	// add version A scoped to label A, then version B scoped to label B, both self-service
	var addAResp addAppStoreAppResponse
	s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID: &team.ID, AppStoreID: iosAdamID, Platform: fleet.IOSPlatform, SelfService: true,
		LabelsIncludeAny: []string{labelA.Name}, Configuration: configAJSON,
	}, http.StatusOK, &addAResp)
	var addBResp addAppStoreAppResponse
	s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID: &team.ID, AppStoreID: iosAdamID, Platform: fleet.IOSPlatform, SelfService: true, Name: "Version B",
		LabelsIncludeAny: []string{labelB.Name}, Configuration: configBJSON,
	}, http.StatusOK, &addBResp)
	require.Equal(t, addAResp.TitleID, addBResp.TitleID)
	titleID := addAResp.TitleID

	hostInA, devInA := s.createAppleMobileHostThenEnrollMDM("ios")
	hostInAAndB, devInAAndB := s.createAppleMobileHostThenEnrollMDM("ios")
	hostInB, devInB := s.createAppleMobileHostThenEnrollMDM("ios")
	hostInNeither, _ := s.createAppleMobileHostThenEnrollMDM("ios")
	s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers,
		devInA.SerialNumber, devInAAndB.SerialNumber, devInB.SerialNumber)
	s.Do("POST", "/api/latest/fleet/hosts/transfer", &addHostsToTeamRequest{
		HostIDs: []uint{hostInA.ID, hostInAAndB.ID, hostInB.ID, hostInNeither.ID}, TeamID: &team.ID,
	}, http.StatusOK)
	require.NoError(t, s.ds.AddLabelsToHost(ctx, hostInA.ID, []uint{labelA.ID}))
	require.NoError(t, s.ds.AddLabelsToHost(ctx, hostInAAndB.ID, []uint{labelA.ID, labelB.ID}))
	require.NoError(t, s.ds.AddLabelsToHost(ctx, hostInB.ID, []uint{labelB.ID}))

	// install the title on the host in scope for A and B, the command should carry version A's configuration
	s.Do("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", hostInAAndB.ID, titleID), &installSoftwareRequest{}, http.StatusAccepted)
	s.awaitRunAppleMDMWorkerSchedule()
	s.runWorker()
	cmd, err := devInAAndB.Idle()
	require.NoError(t, err)
	require.NotNil(t, cmd)
	require.Equal(t, "InstallApplication", cmd.Command.RequestType)
	require.Contains(t, string(cmd.Raw), "configuration-a")
	_, err = devInAAndB.Acknowledge(cmd.CommandUUID)
	require.NoError(t, err)

	// install the title on the host in scope for A only, the command should carry version A's configuration
	s.Do("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", hostInA.ID, titleID), &installSoftwareRequest{}, http.StatusAccepted)
	s.awaitRunAppleMDMWorkerSchedule()
	s.runWorker()
	cmd, err = devInA.Idle()
	require.NoError(t, err)
	require.NotNil(t, cmd)
	require.Equal(t, "InstallApplication", cmd.Command.RequestType)
	require.Contains(t, string(cmd.Raw), "configuration-a")
	_, err = devInA.Acknowledge(cmd.CommandUUID)
	require.NoError(t, err)

	// install the title through self-service on the host in scope for B only, the command should carry version B's configuration
	s.DoRawNoAuth("POST", fmt.Sprintf("/api/latest/fleet/device/%s/software/install/%d", hostInB.UUID, titleID), nil, http.StatusAccepted)
	s.awaitRunAppleMDMWorkerSchedule()
	s.runWorker()
	cmd, err = devInB.Idle()
	require.NoError(t, err)
	require.NotNil(t, cmd)
	require.Equal(t, "InstallApplication", cmd.Command.RequestType)
	require.Contains(t, string(cmd.Raw), "configuration-b")
	require.NotContains(t, string(cmd.Raw), "configuration-a")
	_, err = devInB.Acknowledge(cmd.CommandUUID)
	require.NoError(t, err)

	// list the software of the host in scope for B only, the title should be listed once with version B's name
	var hostSoftwareResp getHostSoftwareResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/software", hostInB.ID), nil, http.StatusOK, &hostSoftwareResp,
		"available_for_install", "true")
	require.Len(t, hostSoftwareResp.Software, 1)
	require.Equal(t, titleID, hostSoftwareResp.Software[0].ID)
	require.NotNil(t, hostSoftwareResp.Software[0].AppStoreApp)
	require.Equal(t, "Version B", hostSoftwareResp.Software[0].AppStoreApp.VersionName)
	require.Equal(t, addBResp.VersionID, hostSoftwareResp.Software[0].AppStoreApp.VersionID)

	// remove label A from the host that installed version A, the title should be listed with version B, the version the host is scoped to
	require.NoError(t, s.ds.RemoveLabelsFromHost(ctx, hostInAAndB.ID, []uint{labelA.ID}))
	hostSoftwareResp = getHostSoftwareResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/software", hostInAAndB.ID), nil, http.StatusOK, &hostSoftwareResp,
		"available_for_install", "true")
	require.Len(t, hostSoftwareResp.Software, 1)
	require.NotNil(t, hostSoftwareResp.Software[0].AppStoreApp)
	require.Equal(t, "Version B", hostSoftwareResp.Software[0].AppStoreApp.VersionName)
	require.Equal(t, addBResp.VersionID, hostSoftwareResp.Software[0].AppStoreApp.VersionID)

	// install the title on the host in scope for neither version, the request should be rejected
	res := s.Do("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", hostInNeither.ID, titleID), &installSoftwareRequest{}, http.StatusBadRequest)
	require.Contains(t, extractServerErrorText(res.Body), "isn't a member of the labels")

	// install the title through self-service on the host in scope for neither version, the request should be rejected
	res = s.DoRawNoAuth("POST", fmt.Sprintf("/api/latest/fleet/device/%s/software/install/%d", hostInNeither.UUID, titleID), nil, http.StatusBadRequest)
	require.Contains(t, extractServerErrorText(res.Body), "not available for this host")

	// get the title, version A should count two pending installs and version B one
	var titleResp getSoftwareTitleResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/software/titles/%d", titleID), nil, http.StatusOK, &titleResp,
		"fleet_id", fmt.Sprint(team.ID))
	require.Len(t, titleResp.SoftwareTitle.AppStoreApps, 2)
	require.Equal(t, addAResp.VersionID, titleResp.SoftwareTitle.AppStoreApps[0].VPPAppsTeamsID)
	require.NotNil(t, titleResp.SoftwareTitle.AppStoreApps[0].Status)
	require.Equal(t, uint(2), titleResp.SoftwareTitle.AppStoreApps[0].Status.Pending)
	require.Equal(t, addBResp.VersionID, titleResp.SoftwareTitle.AppStoreApps[1].VPPAppsTeamsID)
	require.NotNil(t, titleResp.SoftwareTitle.AppStoreApps[1].Status)
	require.Equal(t, uint(1), titleResp.SoftwareTitle.AppStoreApps[1].Status.Pending)
}

func (s *integrationMDMTestSuite) TestVPPAppConfigurationReconciliation() {
	t := s.T()
	s.setSkipWorkerJobs(t)
	ctx := t.Context()
	s.registerResetVPPProxyData(t)

	s.setVPPTokenForTeam(0)
	var tokensResp getVPPTokensResponse
	s.DoJSON("GET", "/api/latest/fleet/vpp_tokens", &getVPPTokensRequest{}, http.StatusOK, &tokensResp)
	vppTokenID := tokensResp.Tokens[0].ID
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/vpp_tokens/%d/fleets", vppTokenID),
		patchVPPTokensTeamsRequest{TeamIDs: []uint{}}, http.StatusOK, &patchVPPTokensTeamsResponse{})

	// Adam ID "2" is the iOS app every case installs, it's registered for iOS in the mock proxy
	const adamID = "2"
	appInInventory := fleet.Software{Name: "App 2", BundleIdentifier: "b-2", Version: "2.0.0", Source: "ios_apps", Installed: true}
	otherAppInInventory := fleet.Software{Name: "App 3", BundleIdentifier: "c-3", Version: "3.0.0", Source: "ios_apps", Installed: true}
	configurationValueRegexp := regexp.MustCompile(`<key>value</key>\s*<string>([^<]*)</string>`)
	appInstallRegexp := regexp.MustCompile(`<key>iTunesStoreID</key>\s*<integer>` + adamID + `</integer>`)

	newFleet := func(t *testing.T) *fleet.Team {
		team, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name()})
		require.NoError(t, err)
		return team
	}

	newManualLabel := func(t *testing.T, name string) *fleet.Label {
		label, err := s.ds.NewLabel(ctx, &fleet.Label{Name: t.Name() + " " + name, LabelMembershipType: fleet.LabelMembershipTypeManual})
		require.NoError(t, err)
		return label
	}

	addVersion := func(t *testing.T, teamID uint, name string, configurationValue string, labelsIncludeAny []string) addAppStoreAppResponse {
		configuration, err := json.Marshal(fmt.Sprintf(`<dict><key>value</key><string>%s</string></dict>`, configurationValue))
		require.NoError(t, err)
		var resp addAppStoreAppResponse
		s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
			TeamID: &teamID, AppStoreID: adamID, Platform: fleet.IOSPlatform, Name: name,
			LabelsIncludeAny: labelsIncludeAny, Configuration: configuration,
		}, http.StatusOK, &resp)
		return resp
	}

	// acknowledgeCommands answers every command the device has, and returns the configuration value of each install of app
	// "2", an empty value for an install without a configuration
	acknowledgeCommands := func(t *testing.T, device *mdmtest.TestAppleMDMClient) []string {
		var configurations []string
		for {
			cmd, err := device.Idle()
			require.NoError(t, err)
			if cmd == nil {
				s.runWorkerUntilDone()
				cmd, err = device.Idle()
				require.NoError(t, err)
				if cmd == nil {
					return configurations
				}
			}
			switch cmd.Command.RequestType {
			case "InstallApplication":
				if appInstallRegexp.Match(cmd.Raw) {
					var value string
					match := configurationValueRegexp.FindStringSubmatch(string(cmd.Raw))
					if match != nil {
						value = match[1]
					}
					configurations = append(configurations, value)
				}
				_, err = device.Acknowledge(cmd.CommandUUID)
			case "InstalledApplicationList":
				_, err = device.AcknowledgeInstalledApplicationList(device.UUID, cmd.CommandUUID, []fleet.Software{appInInventory, otherAppInInventory})
			case "CertificateList":
				_, err = device.AcknowledgeCertificateList(device.UUID, cmd.CommandUUID, nil)
			case "DeviceInformation":
				_, err = device.AcknowledgeDeviceInformation(device.UUID, cmd.CommandUUID, "iPhone", "iPhone", "America/Los_Angeles")
			default:
				_, err = device.Acknowledge(cmd.CommandUUID)
			}
			require.NoError(t, err)
		}
	}

	newHost := func(t *testing.T, teamID uint) (*fleet.Host, *mdmtest.TestAppleMDMClient) {
		host, device := s.createAppleMobileHostThenEnrollMDM("ios")
		s.appleVPPConfigSrvConfig.SerialNumbers = append(s.appleVPPConfigSrvConfig.SerialNumbers, device.SerialNumber)
		s.Do("POST", "/api/latest/fleet/hosts/transfer", &addHostsToTeamRequest{HostIDs: []uint{host.ID}, TeamID: &teamID}, http.StatusOK)
		s.awaitRunAppleMDMWorkerSchedule()
		acknowledgeCommands(t, device)
		return host, device
	}

	installApp := func(t *testing.T, host *fleet.Host, device *mdmtest.TestAppleMDMClient, titleID uint) []string {
		s.Do("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", host.ID, titleID), &installSoftwareRequest{}, http.StatusAccepted)
		s.awaitRunAppleMDMWorkerSchedule()
		configurations := acknowledgeCommands(t, device)
		_, err := s.ds.UpdateHostSoftware(ctx, host.ID, []fleet.Software{appInInventory})
		require.NoError(t, err)
		// Move the app's configuration changes back a second, install times have whole seconds and would compare as older than
		// a configuration written in the same second before the install
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE vpp_apps_teams SET configuration_updated_at = configuration_updated_at - INTERVAL 1 SECOND WHERE adam_id = ? AND configuration_updated_at IS NOT NULL`, adamID)
			return err
		})
		return configurations
	}

	// runCronAndAcknowledge runs the configuration cron and the worker that sends its installs, and returns what the device got
	runCronAndAcknowledge := func(t *testing.T, device *mdmtest.TestAppleMDMClient) []string {
		s.runWorkerUntilDone()
		premiumCtx := license.NewContext(ctx, &fleet.LicenseInfo{Tier: fleet.TierPremium})
		retryCounter := redis_install_attempts.NewTest(t, s.redisPool, redis_install_attempts.AppStoreAppPrefix)
		err := eeservice.ReconcileAppStoreAppConfigurations(premiumCtx, s.ds, s.fleetSvc.(fleet.AppleMDMVPPInstaller), retryCounter, s.logger)
		require.NoError(t, err)
		s.runWorkerUntilDone()
		return acknowledgeCommands(t, device)
	}

	t.Run("running the configuration cron for a host whose version and configuration didn't change sends nothing", func(t *testing.T) {
		team := newFleet(t)
		version := addVersion(t, team.ID, "Only", "configuration-unchanged", nil)
		host, device := newHost(t, team.ID)
		require.Equal(t, []string{"configuration-unchanged"}, installApp(t, host, device, version.TitleID))

		// run the configuration cron without any change, the host should get nothing
		require.Empty(t, runCronAndAcknowledge(t, device))
	})

	t.Run("editing the configuration of a host's version sends the new configuration to the host", func(t *testing.T) {
		team := newFleet(t)
		version := addVersion(t, team.ID, "Only", "configuration-before", nil)
		host, device := newHost(t, team.ID)
		require.Equal(t, []string{"configuration-before"}, installApp(t, host, device, version.TitleID))

		// edit the version's configuration, the host should get the new configuration
		configuration, err := json.Marshal(`<dict><key>value</key><string>configuration-after</string></dict>`)
		require.NoError(t, err)
		s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", version.TitleID), &updateAppStoreAppRequest{
			TeamID: &team.ID, VersionID: &version.VersionID, Configuration: configuration,
		}, http.StatusOK, &updateAppStoreAppResponse{})
		require.Equal(t, []string{"configuration-after"}, runCronAndAcknowledge(t, device))
	})

	t.Run("adding a label to a host sends the configuration of the label's version", func(t *testing.T) {
		team := newFleet(t)
		labelA := newManualLabel(t, "a")
		versionA := addVersion(t, team.ID, "A", "configuration-a", []string{labelA.Name})
		addVersion(t, team.ID, "B", "configuration-b", nil)
		host, device := newHost(t, team.ID)
		require.Equal(t, []string{"configuration-b"}, installApp(t, host, device, versionA.TitleID))

		// add label A to the host, the host should get version A's configuration
		s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/labels", host.ID), addLabelsToHostRequest{Labels: []string{labelA.Name}}, http.StatusOK, &addLabelsToHostResponse{})
		require.Equal(t, []string{"configuration-a"}, runCronAndAcknowledge(t, device))
	})

	t.Run("moving a host to another fleet sends the configuration of the new fleet's version", func(t *testing.T) {
		team := newFleet(t)
		otherTeam, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name() + " other"})
		require.NoError(t, err)
		version := addVersion(t, team.ID, "Old fleet", "configuration-old-fleet", nil)
		addVersion(t, otherTeam.ID, "New fleet", "configuration-new-fleet", nil)
		host, device := newHost(t, team.ID)
		require.Equal(t, []string{"configuration-old-fleet"}, installApp(t, host, device, version.TitleID))

		// move the host to the other fleet, the host should get the other fleet's configuration
		s.Do("POST", "/api/latest/fleet/hosts/transfer", &addHostsToTeamRequest{HostIDs: []uint{host.ID}, TeamID: &otherTeam.ID}, http.StatusOK)
		require.Equal(t, []string{"configuration-new-fleet"}, runCronAndAcknowledge(t, device))
	})

	t.Run("deleting a queued install's version sends the first-added version, then the next cron run sends the host's version", func(t *testing.T) {
		team := newFleet(t)
		labelA := newManualLabel(t, "a")
		labelB := newManualLabel(t, "b")
		addVersion(t, team.ID, "A", "configuration-a", []string{labelA.Name})
		versionB := addVersion(t, team.ID, "B", "configuration-b", []string{labelB.Name})
		addVersion(t, team.ID, "C", "configuration-c", []string{labelB.Name})
		host, device := newHost(t, team.ID)
		require.NoError(t, s.ds.AddLabelsToHost(ctx, host.ID, []uint{labelB.ID}))

		// queue an install of app "3" that the device doesn't answer, so the install of version B waits behind it in the host's queue
		s.appleVPPProxySrvData = maps.Clone(s.appleVPPProxySrvData)
		s.appleVPPProxySrvData["3"] = `{"id": "3", "attributes": {"name": "App 3", "platformAttributes": {"ios": {"bundleId": "c-3", "artwork": {"url": "https://example.com/images/3/{w}x{h}.{f}"}, "latestVersionInfo": {"versionDisplay": "3.0.0"}}}, "deviceFamilies": ["iphone"]}}`
		var otherApp addAppStoreAppResponse
		s.DoJSON("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
			TeamID: &team.ID, AppStoreID: "3", Platform: fleet.IOSPlatform,
		}, http.StatusOK, &otherApp)
		s.Do("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", host.ID, otherApp.TitleID), &installSoftwareRequest{}, http.StatusAccepted)
		s.Do("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", host.ID, versionB.TitleID), &installSoftwareRequest{}, http.StatusAccepted)

		// delete version B before its install runs, the queued install should send the first-added version A's configuration
		s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/software/titles/%d/available_for_install", versionB.TitleID), nil, http.StatusNoContent,
			"fleet_id", fmt.Sprint(team.ID), "version_id", fmt.Sprint(versionB.VersionID))
		require.Equal(t, []string{"configuration-a"}, runCronAndAcknowledge(t, device))

		// run the configuration cron again, the host should get version C's configuration
		require.Equal(t, []string{"configuration-c"}, runCronAndAcknowledge(t, device))
	})

	t.Run("linking a host to another IdP user sends the configuration with the new username", func(t *testing.T) {
		team := newFleet(t)
		scimUserID, err := s.ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: "username-before"})
		require.NoError(t, err)
		otherScimUserID, err := s.ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: "username-after"})
		require.NoError(t, err)
		version := addVersion(t, team.ID, "Only", "$FLEET_VAR_HOST_END_USER_IDP_USERNAME", nil)
		host, device := newHost(t, team.ID)
		_, err = s.ds.SetOrUpdateHostSCIMUserMapping(ctx, host.ID, scimUserID)
		require.NoError(t, err)
		require.Equal(t, []string{"username-before"}, installApp(t, host, device, version.TitleID))

		// link the host to another IdP user, the host should get the configuration with the new username
		_, err = s.ds.SetOrUpdateHostSCIMUserMapping(ctx, host.ID, otherScimUserID)
		require.NoError(t, err)
		require.Equal(t, []string{"username-after"}, runCronAndAcknowledge(t, device))
	})

	t.Run("transferring a host then changing its IdP username re-sends the configuration", func(t *testing.T) {
		team := newFleet(t)
		otherTeam, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name() + " other"})
		require.NoError(t, err)
		scimUserID, err := s.ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: "moved-username-before"})
		require.NoError(t, err)
		otherScimUserID, err := s.ds.CreateScimUser(ctx, &fleet.ScimUser{UserName: "moved-username-after"})
		require.NoError(t, err)
		version := addVersion(t, team.ID, "Old fleet", "$FLEET_VAR_HOST_END_USER_IDP_USERNAME", nil)
		addVersion(t, otherTeam.ID, "New fleet", "$FLEET_VAR_HOST_END_USER_IDP_USERNAME", nil)
		host, device := newHost(t, team.ID)
		_, err = s.ds.SetOrUpdateHostSCIMUserMapping(ctx, host.ID, scimUserID)
		require.NoError(t, err)
		require.Equal(t, []string{"moved-username-before"}, installApp(t, host, device, version.TitleID))

		// move the host to the other fleet whose version has the same configuration, the host should get nothing
		s.Do("POST", "/api/latest/fleet/hosts/transfer", &addHostsToTeamRequest{HostIDs: []uint{host.ID}, TeamID: &otherTeam.ID}, http.StatusOK)
		require.Empty(t, runCronAndAcknowledge(t, device))

		// link the host to another IdP user, the host should get the other fleet's configuration with the new username
		_, err = s.ds.SetOrUpdateHostSCIMUserMapping(ctx, host.ID, otherScimUserID)
		require.NoError(t, err)
		require.Equal(t, []string{"moved-username-after"}, runCronAndAcknowledge(t, device))
	})

	newVital := func(t *testing.T) (uint, string) {
		vital, err := s.ds.CreateCustomHostVital(ctx, t.Name())
		require.NoError(t, err)
		return vital.ID, fmt.Sprintf("$%s%d", fleet.CustomHostVitalPrefix, vital.ID)
	}
	setVitalValue := func(t *testing.T, hostID, vitalID uint, value string) {
		s.Do("PUT", fmt.Sprintf("/api/latest/fleet/hosts/%d/custom_host_vitals/%d", hostID, vitalID),
			fleet.SetHostCustomHostVitalValueRequest{Value: value}, http.StatusOK)
	}

	t.Run("a custom host vital resolves per host, and changing a host's value sends the new value only to that host", func(t *testing.T) {
		team := newFleet(t)
		vitalID, vitalToken := newVital(t)
		version := addVersion(t, team.ID, "Only", vitalToken, nil)
		host, device := newHost(t, team.ID)
		otherHost, otherDevice := newHost(t, team.ID)
		setVitalValue(t, host.ID, vitalID, "tag-before")
		setVitalValue(t, otherHost.ID, vitalID, `a&b<c`)
		require.Equal(t, []string{"tag-before"}, installApp(t, host, device, version.TitleID))
		require.Equal(t, []string{"a&amp;b&lt;c"}, installApp(t, otherHost, otherDevice, version.TitleID))

		setVitalValue(t, host.ID, vitalID, "tag-after")
		require.Equal(t, []string{"tag-after"}, runCronAndAcknowledge(t, device))
		require.Empty(t, runCronAndAcknowledge(t, otherDevice))
	})

	t.Run("installing on a host with no value for a custom host vital fails and names the vital", func(t *testing.T) {
		team := newFleet(t)
		_, vitalToken := newVital(t)
		version := addVersion(t, team.ID, "Only", vitalToken, nil)
		host, device := newHost(t, team.ID)
		require.Empty(t, installApp(t, host, device, version.TitleID))

		var listActs listActivitiesResponse
		s.DoJSON("GET", "/api/latest/fleet/activities", nil, http.StatusOK, &listActs,
			"order_key", "id", "order_direction", "desc", "per_page", "1")
		require.Len(t, listActs.Activities, 1)
		require.Equal(t, (fleet.ActivityInstalledAppStoreApp{}).ActivityName(), listActs.Activities[0].Type)
		require.NotNil(t, listActs.Activities[0].Details)
		details := string(*listActs.Activities[0].Details)
		require.Contains(t, details, string(fleet.SoftwareInstallFailed))
		require.Contains(t, details, fmt.Sprintf("%s (%s) because there's no value set for this host", t.Name(), vitalToken))
	})

	t.Run("a configuration referencing an unknown or malformed custom host vital is rejected", func(t *testing.T) {
		team := newFleet(t)
		_, vitalToken := newVital(t)
		version := addVersion(t, team.ID, "Only", vitalToken, nil)

		for configurationValue, errSub := range map[string]string{
			"$FLEET_HOST_VITAL_999999":    "is not defined",
			"$FLEET_HOST_VITAL_asset_tag": "Invalid custom host vital reference",
		} {
			configuration, err := json.Marshal(fmt.Sprintf(`<dict><key>value</key><string>%s</string></dict>`, configurationValue))
			require.NoError(t, err)
			r := s.Do("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
				TeamID: &team.ID, AppStoreID: adamID, Platform: fleet.IOSPlatform, Configuration: configuration,
			}, http.StatusUnprocessableEntity)
			require.Contains(t, extractServerErrorText(r.Body), errSub)

			r = s.Do("PATCH", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_app", version.TitleID), &updateAppStoreAppRequest{
				TeamID: &team.ID, VersionID: &version.VersionID, Configuration: configuration,
			}, http.StatusUnprocessableEntity)
			require.Contains(t, extractServerErrorText(r.Body), errSub)
		}
	})
}

func getFirstAddedVPPAppConfigurationForTest(t *testing.T, ds *mysql.Datastore, platform fleet.InstallableDevicePlatform, adamID string, teamID uint) ([]byte, error) {
	var vppAppTeamID uint
	mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(t.Context(), q, &vppAppTeamID,
			`SELECT COALESCE(MIN(id), 0) FROM vpp_apps_teams WHERE adam_id = ? AND platform = ? AND global_or_team_id = ?`,
			adamID, platform, teamID)
	})
	return ds.GetVPPAppConfiguration(ctxdb.RequirePrimary(t.Context(), true), vppAppTeamID)
}

func (s *integrationMDMTestSuite) TestAppStoreAppsRequireAppleMDM() {
	t := s.T()
	ctx := t.Context()

	team, err := s.ds.NewTeam(ctx, &fleet.Team{Name: "vpp-requires-apple-mdm"})
	require.NoError(t, err)

	orgName := "Fleet Device Management Inc."
	token := "vpprequiresapplemdmtoken" //nolint:gosec // G101: test value, not a real credential
	expDate := time.Now().Add(200 * time.Hour).UTC().Round(time.Second).Format(fleet.VPPTimeFormat)
	tokenJSON := fmt.Sprintf(`{"expDate":%q,"token":%q,"orgName":%q}`, expDate, token, orgName)
	dev_mode.SetOverride("FLEET_DEV_VPP_URL", s.appleVPPConfigSrv.URL, t)

	var uploadResp uploadVPPTokenResponse
	s.uploadDataViaForm("/api/latest/fleet/vpp_tokens", "token", "token.vpptoken",
		[]byte(base64.StdEncoding.EncodeToString([]byte(tokenJSON))), http.StatusAccepted, "", &uploadResp)
	var patchResp patchVPPTokensTeamsResponse
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/vpp_tokens/%d/fleets", uploadResp.Token.ID),
		patchVPPTokensTeamsRequest{TeamIDs: []uint{team.ID}}, http.StatusOK, &patchResp)

	var appsResp getAppStoreAppsResponse
	s.DoJSON("GET", "/api/latest/fleet/software/app_store_apps", nil, http.StatusOK, &appsResp, "fleet_id", fmt.Sprint(team.ID))
	require.NotEmpty(t, appsResp.AppStoreApps)

	appCfg, err := s.ds.AppConfig(ctx)
	require.NoError(t, err)
	appCfg.MDM.EnabledAndConfigured = false
	require.NoError(t, s.ds.SaveAppConfig(ctx, appCfg))
	t.Cleanup(func() {
		appCfg.MDM.EnabledAndConfigured = true
		require.NoError(t, s.ds.SaveAppConfig(context.Background(), appCfg))
	})

	res := s.Do("GET", "/api/latest/fleet/software/app_store_apps", nil, http.StatusBadRequest, "fleet_id", fmt.Sprint(team.ID))
	require.Contains(t, extractServerErrorText(res.Body), fleet.MDMNotConfiguredMessage)

	res = s.Do("POST", "/api/latest/fleet/software/app_store_apps", &addAppStoreAppRequest{
		TeamID:     &team.ID,
		AppStoreID: "1",
		Platform:   fleet.MacOSPlatform,
	}, http.StatusBadRequest)
	require.Contains(t, extractServerErrorText(res.Body), fleet.MDMNotConfiguredMessage)

	res = s.Do("POST", "/api/latest/fleet/software/app_store_apps/batch", batchAssociateAppStoreAppsRequest{
		Apps: []fleet.VPPBatchPayload{{AppStoreID: "1", Platform: fleet.MacOSPlatform}},
	}, http.StatusBadRequest, "fleet_name", team.Name)
	require.Contains(t, extractServerErrorText(res.Body), fleet.MDMNotConfiguredMessage)
}
