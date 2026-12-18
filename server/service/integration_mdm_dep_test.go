package service

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/fleetdbase"
	"github.com/fleetdm/fleet/v4/pkg/fleethttp"
	"github.com/fleetdm/fleet/v4/pkg/mdm/mdmtest"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/mobileconfig"
	"github.com/fleetdm/fleet/v4/server/mdm/nanodep/godep"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/push"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/service/contract"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/fleetdm/fleet/v4/server/worker"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	micromdm "github.com/micromdm/micromdm/mdm/mdm"
	"github.com/micromdm/plist"
	"github.com/smallstep/pkcs7"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type profileAssignmentReq struct {
	ProfileUUID string   `json:"profile_uuid"`
	Devices     []string `json:"devices"`
}

func (s *integrationMDMTestSuite) TestDEPEnrollReleaseDeviceGlobal() {
	t := s.T()
	s.setSkipWorkerJobs(t)
	ctx := context.Background()
	s.enableABM(t.Name())
	s.mockDEPResponse(t.Name(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		encoder := json.NewEncoder(w)
		switch r.URL.Path {
		case "/session":
			_, _ = w.Write([]byte(`{"auth_session_token": "session123"}`))
		case "/account":
			_, _ = w.Write([]byte(fmt.Sprintf(`{"admin_id": "admin123", "org_name": "%s"}`, "foo")))
		case "/profile":
			w.WriteHeader(http.StatusOK)
			require.NoError(t, encoder.Encode(godep.ProfileResponse{ProfileUUID: "profile123"}))
		}
	}))

	globalDevice := godep.Device{SerialNumber: uuid.New().String(), Model: "MacBook Pro", OS: "osx", OpType: "added"}

	// set an enroll secret, the Fleetd configuration profile will be installed
	// on the host
	enrollSecret := "test-release-dep-device"
	err := s.ds.ApplyEnrollSecrets(ctx, nil, []*fleet.EnrollSecret{{Secret: enrollSecret}})
	require.NoError(t, err)

	// add a valid bootstrap package
	b, err := os.ReadFile(filepath.Join("testdata", "bootstrap-packages", "signed.pkg"))
	require.NoError(t, err)
	signedPkg := b
	s.uploadBootstrapPackage(&fleet.MDMAppleBootstrapPackage{Bytes: signedPkg, Name: "pkg.pkg", TeamID: 0}, http.StatusOK, "", false)

	// add a custom setup assistant and ensure apple_enable_release_device_manually is
	// false (the default)
	noTeamProf := `{"x": 1}`
	s.Do("POST", "/api/latest/fleet/enrollment_profiles/automatic", createMDMAppleSetupAssistantRequest{
		TeamID:            nil,
		Name:              "no-team",
		EnrollmentProfile: json.RawMessage(noTeamProf),
	}, http.StatusOK)
	payload := map[string]any{
		"apple_enable_release_device_manually": false,
	}
	s.Do("PATCH", "/api/latest/fleet/setup_experience", json.RawMessage(jsonMustMarshal(t, payload)), http.StatusNoContent)

	// Configure the IdP, but leave end user authentication off for "No team":
	// these devices enroll with the automatic enrollment token, which Fleet
	// refuses for hosts in fleets that require end user authentication.
	var acResp appConfigResponse
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(fmt.Sprintf(`{
			"mdm": {
				"end_user_authentication": {
					"entity_id": "https://localhost:8080",
					"idp_name": "SimpleSAML",
					"metadata_url": "%s"
				}
			}
		}`, testSAMLIDPMetadataURL)), http.StatusOK, &acResp)
	require.NotEmpty(t, acResp.MDM.EndUserAuthentication)

	// add a global profile
	globalProfile := mobileconfigForTest("N1", "I1")
	s.Do("POST", "/api/v1/fleet/mdm/profiles/batch", appleProfilesBatchRequest([][]byte{globalProfile}), http.StatusNoContent)

	// enable FileVault
	s.Do("PATCH", "/api/latest/fleet/config", json.RawMessage([]byte(`{"mdm":{"apple_settings":{"enable_disk_encryption":true}}}`)), http.StatusOK)

	s.enableABM("fleet_ade_test")

	// add a setup experience script to run for no team
	extraArgs := make(map[string][]string)
	body, headers := generateNewScriptMultipartRequest(t,
		"script.sh", []byte(`echo "hello"`), s.token, extraArgs)
	s.DoRawWithHeaders("POST", "/api/latest/fleet/setup_experience/script", body.Bytes(), http.StatusOK, headers)

	// test manual and automatic release with the new setup experience flow
	for _, enableReleaseManually := range []bool{false, true} {
		t.Run(fmt.Sprintf("enableReleaseManually=%t;new_flow", enableReleaseManually), func(t *testing.T) {
			s.runDEPEnrollReleaseDeviceTest(t, globalDevice, DEPEnrollTestOpts{
				EnableReleaseManually:             enableReleaseManually,
				TeamID:                            nil,
				CustomProfileIdent:                "I1",
				UseOldFleetdFlow:                  false,
				EnrollmentProfileFromDEPUsingPost: true,
			})
		})
	}
	// test manual and automatic release with a migrating host
	migratingDevice := globalDevice
	migratingDevice.MDMMigrationDeadline = ptr.Time(time.Now().Add(24 * time.Hour))
	for _, enableReleaseManually := range []bool{false, true} {
		t.Run(fmt.Sprintf("enableReleaseManually=%t;new_flow_with_DEP_migration", enableReleaseManually), func(t *testing.T) {
			s.runDEPEnrollReleaseDeviceTest(t, migratingDevice, DEPEnrollTestOpts{
				EnableReleaseManually:             enableReleaseManually,
				TeamID:                            nil,
				CustomProfileIdent:                "I1",
				UseOldFleetdFlow:                  false,
				EnrollmentProfileFromDEPUsingPost: true,
			})
		})
	}
	// test manual and automatic release with the old worker flow
	for _, enableReleaseManually := range []bool{false, true} {
		t.Run(fmt.Sprintf("enableReleaseManually=%t;old_flow", enableReleaseManually), func(t *testing.T) {
			s.runDEPEnrollReleaseDeviceTest(t, globalDevice, DEPEnrollTestOpts{
				EnableReleaseManually: enableReleaseManually,
				TeamID:                nil,
				CustomProfileIdent:    "I1",
				UseOldFleetdFlow:      true,
			})
		})
	}

	// remove the setup experience script, run the new setup experience flow when
	// there is no setup experience item to process (so it is bypassed)
	s.Do("DELETE", "/api/latest/fleet/setup_experience/script", nil, http.StatusOK)
	for _, enableReleaseManually := range []bool{false, true} {
		t.Run(fmt.Sprintf("enableReleaseManually=%t;bypass_flow", enableReleaseManually), func(t *testing.T) {
			s.runDEPEnrollReleaseDeviceTest(t, globalDevice, DEPEnrollTestOpts{
				EnableReleaseManually:             enableReleaseManually,
				TeamID:                            nil,
				CustomProfileIdent:                "I1",
				UseOldFleetdFlow:                  false,
				EnrollmentProfileFromDEPUsingPost: true,
			})
		})
	}

	t.Run("manual agent install (no fleetd)", func(t *testing.T) {
		s.Do("DELETE", "/api/latest/fleet/setup_experience/script", nil, http.StatusOK)
		s.runDEPEnrollReleaseDeviceTest(t, globalDevice, DEPEnrollTestOpts{
			EnableReleaseManually: false,
			TeamID:                nil,
			CustomProfileIdent:    "I1",
			ManualAgentInstall:    true,
		})
	})
}

func (s *integrationMDMTestSuite) TestDEPEnrollReleaseDeviceTeam() {
	t := s.T()
	s.setSkipWorkerJobs(t)
	ctx := context.Background()

	// Set up a mock DEP Apple API
	s.enableABM(t.Name())
	s.mockDEPResponse(t.Name(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		encoder := json.NewEncoder(w)
		switch r.URL.Path {
		case "/session":
			_, _ = w.Write([]byte(`{"auth_session_token": "session123"}`))
		case "/account":
			_, _ = w.Write([]byte(fmt.Sprintf(`{"admin_id": "admin123", "org_name": "%s"}`, "foo")))
		case "/profile":
			require.NoError(t, encoder.Encode(godep.ProfileResponse{ProfileUUID: "profile123"}))
		}
	}))

	teamDevice := godep.Device{SerialNumber: uuid.New().String(), Model: "MacBook Pro", OS: "osx", OpType: "added"}

	tm, err := s.ds.NewTeam(ctx, &fleet.Team{Name: "test-team-device-release"})
	require.NoError(t, err)

	// set an enroll secret, the Fleetd configuration profile will be installed
	// on the host
	enrollSecret := "test-release-dep-device-team"
	err = s.ds.ApplyEnrollSecrets(ctx, &tm.ID, []*fleet.EnrollSecret{{Secret: enrollSecret}})
	require.NoError(t, err)

	// add a valid bootstrap package
	b, err := os.ReadFile(filepath.Join("testdata", "bootstrap-packages", "signed.pkg"))
	require.NoError(t, err)
	signedPkg := b
	s.uploadBootstrapPackage(&fleet.MDMAppleBootstrapPackage{Bytes: signedPkg, Name: "pkg.pkg", TeamID: tm.ID}, http.StatusOK, "", false)

	// add a custom setup assistant and ensure apple_enable_release_device_manually is
	// false (the default)
	teamProf := `{"y": 2}`
	s.Do("POST", "/api/latest/fleet/enrollment_profiles/automatic", createMDMAppleSetupAssistantRequest{
		TeamID:            &tm.ID,
		Name:              "team",
		EnrollmentProfile: json.RawMessage(teamProf),
	}, http.StatusOK)
	payload := map[string]any{
		"apple_enable_release_device_manually": false,
	}
	s.Do("PATCH", "/api/latest/fleet/setup_experience", json.RawMessage(jsonMustMarshal(t, payload)), http.StatusNoContent)

	// setup IdP so that AccountConfiguration profile is sent after DEP enrollment
	var acResp appConfigResponse
	s.enableABM("fleet_ade_test")
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(fmt.Sprintf(`{
			"mdm": {
			       "apple_business": [{
			         "organization_name": %q,
			         "macos_fleet": %q,
			         "ios_fleet": %q,
			         "ipados_fleet": %q
			       }],
				"end_user_authentication": {
					"entity_id": "https://localhost:8080",
					"idp_name": "SimpleSAML",
					"metadata_url": "%s"
				},
				"setup_experience": {
					"enable_end_user_authentication": true
				}
			}
		}`, "fleet_ade_test", tm.Name, tm.Name, tm.Name, testSAMLIDPMetadataURL)), http.StatusOK, &acResp)
	require.NotEmpty(t, acResp.MDM.EndUserAuthentication)
	t.Cleanup(func() {
		s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
			"mdm": {
				"setup_experience": {
					"enable_end_user_authentication": false
				}
			}
		}`), http.StatusOK, &acResp)
	})

	// TODO(mna): how/where to pass an enroll_reference so that
	// runPostDEPEnrollment sends an AccountConfiguration command?

	// add a team profile
	teamProfile := mobileconfigForTest("N2", "I2")
	s.Do("POST", "/api/v1/fleet/mdm/profiles/batch", appleProfilesBatchRequest([][]byte{teamProfile}), http.StatusNoContent, "fleet_id", fmt.Sprint(tm.ID))

	// enable FileVault
	s.Do("POST", "/api/latest/fleet/disk_encryption", updateDiskEncryptionRequest{TeamID: &tm.ID, EnableDiskEncryption: new(true)}, http.StatusNoContent)

	// add a setup experience script to run for this team
	extraArgs := map[string][]string{
		"fleet_id": {fmt.Sprintf("%d", tm.ID)},
	}
	body, headers := generateNewScriptMultipartRequest(t,
		"script.sh", []byte(`echo "hello"`), s.token, extraArgs)
	s.DoRawWithHeaders("POST", "/api/latest/fleet/setup_experience/script", body.Bytes(), http.StatusOK, headers)

	// test manual and automatic release with the new setup experience flow
	for _, enableReleaseManually := range []bool{false, true} {
		t.Run(fmt.Sprintf("enableReleaseManually=%t;new_flow", enableReleaseManually), func(t *testing.T) {
			s.runDEPEnrollReleaseDeviceTest(t, teamDevice, DEPEnrollTestOpts{
				EnableReleaseManually:             enableReleaseManually,
				TeamID:                            &tm.ID,
				CustomProfileIdent:                "I2",
				UseOldFleetdFlow:                  false,
				EnrollmentProfileFromDEPUsingPost: true,
			})
		})
	}
	// test manual and automatic release with the old worker flow
	for _, enableReleaseManually := range []bool{false, true} {
		t.Run(fmt.Sprintf("enableReleaseManually=%t;old_flow", enableReleaseManually), func(t *testing.T) {
			s.runDEPEnrollReleaseDeviceTest(t, teamDevice, DEPEnrollTestOpts{
				EnableReleaseManually: enableReleaseManually,
				TeamID:                &tm.ID,
				CustomProfileIdent:    "I2",
				UseOldFleetdFlow:      true,
			})
		})
	}

	// remove the setup experience script, run the new setup experience flow when
	// there is no setup experience item to process (so it is bypassed)
	s.Do("DELETE", "/api/latest/fleet/setup_experience/script", nil, http.StatusOK, "fleet_id", fmt.Sprint(tm.ID))
	for _, enableReleaseManually := range []bool{false, true} {
		t.Run(fmt.Sprintf("enableReleaseManually=%t;bypass_flow", enableReleaseManually), func(t *testing.T) {
			s.runDEPEnrollReleaseDeviceTest(t, teamDevice, DEPEnrollTestOpts{
				EnableReleaseManually:             enableReleaseManually,
				TeamID:                            &tm.ID,
				CustomProfileIdent:                "I2",
				UseOldFleetdFlow:                  false,
				EnrollmentProfileFromDEPUsingPost: true,
			})
		})
	}

	t.Run("manual agent install (no fleetd)", func(t *testing.T) {
		s.Do("DELETE", "/api/latest/fleet/setup_experience/script", nil, http.StatusOK, "fleet_id", fmt.Sprint(tm.ID))
		s.runDEPEnrollReleaseDeviceTest(t, teamDevice, DEPEnrollTestOpts{
			EnableReleaseManually: true,
			TeamID:                &tm.ID,
			CustomProfileIdent:    "I2",
			ManualAgentInstall:    true,
		})
	})
}

func (s *integrationMDMTestSuite) TestDEPEnrollReleaseIphoneTeam() {
	t := s.T()
	s.setSkipWorkerJobs(t)
	ctx := context.Background()

	// Set up a mock DEP Apple API
	s.enableABM(t.Name())
	s.mockDEPResponse(t.Name(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		encoder := json.NewEncoder(w)
		switch r.URL.Path {
		case "/session":
			_, _ = w.Write([]byte(`{"auth_session_token": "session123"}`))
		case "/account":
			_, _ = w.Write([]byte(fmt.Sprintf(`{"admin_id": "admin123", "org_name": "%s"}`, "foo")))
		case "/profile":
			require.NoError(t, encoder.Encode(godep.ProfileResponse{ProfileUUID: "profile123"}))
		}
	}))

	teamDevice := godep.Device{SerialNumber: "IOS0_SERIAL", Model: "iPhone 16 Pro", OS: "ios", DeviceFamily: "iPhone", OpType: "added"}

	tm, err := s.ds.NewTeam(ctx, &fleet.Team{Name: "test-team-device-release"})
	require.NoError(t, err)

	enrollSecret := "test-release-dep-device-team"
	err = s.ds.ApplyEnrollSecrets(ctx, &tm.ID, []*fleet.EnrollSecret{{Secret: enrollSecret}})
	require.NoError(t, err)

	// add a custom setup assistant and ensure apple_enable_release_device_manually is
	// false (the default)
	teamProf := `{"y": 2}`
	s.Do("POST", "/api/latest/fleet/enrollment_profiles/automatic", createMDMAppleSetupAssistantRequest{
		TeamID:            &tm.ID,
		Name:              "team",
		EnrollmentProfile: json.RawMessage(teamProf),
	}, http.StatusOK)
	payload := map[string]any{
		"apple_enable_release_device_manually": false,
	}
	s.Do("PATCH", "/api/latest/fleet/setup_experience", json.RawMessage(jsonMustMarshal(t, payload)), http.StatusNoContent)

	var acResp appConfigResponse
	s.enableABM("fleet_ade_test")
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(fmt.Sprintf(`{
			"mdm": {
			       "apple_business": [{
			         "organization_name": %q,
			         "macos_fleet": %q,
			         "ios_fleet": %q,
			         "ipados_fleet": %q
			       }]
			}
		}`, "fleet_ade_test", tm.Name, tm.Name, tm.Name)), http.StatusOK, &acResp)

	// add a team profile
	teamProfile := mobileconfigForTest("N2", "I2")
	s.Do("POST", "/api/v1/fleet/mdm/profiles/batch", appleProfilesBatchRequest([][]byte{teamProfile}), http.StatusNoContent, "fleet_id", fmt.Sprint(tm.ID))

	for _, enableReleaseManually := range []bool{false, true} {
		t.Run(fmt.Sprintf("enableReleaseManually=%t", enableReleaseManually), func(t *testing.T) {
			s.runDEPEnrollReleaseDeviceTest(t, teamDevice, DEPEnrollTestOpts{
				EnableReleaseManually:             enableReleaseManually,
				TeamID:                            &tm.ID,
				CustomProfileIdent:                "I2",
				UseOldFleetdFlow:                  false,
				EnrollmentProfileFromDEPUsingPost: true,
			})
		})
	}
}

// DEPEnrollTestOpts contains options for DEP enrollment and release device tests
type DEPEnrollTestOpts struct {
	EnableReleaseManually             bool
	TeamID                            *uint
	CustomProfileIdent                string
	UseOldFleetdFlow                  bool
	ManualAgentInstall                bool
	EnrollmentProfileFromDEPUsingPost bool
}

func (s *integrationMDMTestSuite) runDEPEnrollReleaseDeviceTest(t *testing.T, device godep.Device, opts DEPEnrollTestOpts) {
	ctx := context.Background()

	isMigrating := device.MDMMigrationDeadline != nil

	var isIphone bool
	if device.DeviceFamily == "iPhone" {
		isIphone = true
	}

	// set the enable release device manually option
	payload := map[string]any{
		"apple_enable_release_device_manually": opts.EnableReleaseManually,
		"macos_manual_agent_install":           opts.ManualAgentInstall,
	}
	if opts.TeamID != nil {
		payload["fleet_id"] = *opts.TeamID
	}

	s.Do("PATCH", "/api/latest/fleet/setup_experience", json.RawMessage(jsonMustMarshal(t, payload)), http.StatusNoContent)
	t.Cleanup(func() {
		// Get back to the default state.
		payload["apple_enable_release_device_manually"] = false
		payload["macos_manual_agent_install"] = false
		s.Do("PATCH", "/api/latest/fleet/setup_experience", json.RawMessage(jsonMustMarshal(t, payload)), http.StatusNoContent)
	})

	// query all hosts - none yet
	listHostsRes := listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listHostsRes)
	require.Empty(t, listHostsRes.Hosts)

	s.pushProvider.PushFunc = func(_ context.Context, pushes []*mdm.Push) (map[string]*push.Response, error) {
		return map[string]*push.Response{}, nil
	}

	s.mockDEPResponse("fleet_ade_test", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		encoder := json.NewEncoder(w)
		switch r.URL.Path {
		case "/session":
			err := encoder.Encode(map[string]string{"auth_session_token": "xyz"})
			require.NoError(t, err)
		case "/profile":
			err := encoder.Encode(godep.ProfileResponse{ProfileUUID: uuid.New().String()})
			require.NoError(t, err)
		case "/server/devices":
			err := encoder.Encode(godep.DeviceResponse{Devices: []godep.Device{device}})
			require.NoError(t, err)
		case "/devices/sync":
			// This endpoint is polled over time to sync devices from
			// ABM, send a repeated serial and a new one
			err := encoder.Encode(godep.DeviceResponse{Devices: []godep.Device{device}, Cursor: "foo"})
			require.NoError(t, err)
		case "/profile/devices":
			b, err := io.ReadAll(r.Body)
			require.NoError(t, err)

			var prof profileAssignmentReq
			require.NoError(t, json.Unmarshal(b, &prof))

			var resp godep.ProfileResponse
			resp.ProfileUUID = prof.ProfileUUID
			resp.Devices = make(map[string]string, len(prof.Devices))
			for _, device := range prof.Devices {
				resp.Devices[device] = string(fleet.DEPAssignProfileResponseSuccess)
			}
			err = encoder.Encode(resp)
			require.NoError(t, err)
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))

	// trigger a profile sync
	s.runDEPSchedule()

	listHostsRes = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listHostsRes)
	require.Len(t, listHostsRes.Hosts, 1)
	require.Equal(t, listHostsRes.Hosts[0].HardwareSerial, device.SerialNumber)
	enrolledHost := listHostsRes.Hosts[0].Host

	t.Cleanup(func() {
		// delete the enrolled host
		err := s.ds.DeleteHost(ctx, enrolledHost.ID)
		require.NoError(t, err)
	})

	// enroll the host
	depURLToken := loadEnrollmentProfileDEPToken(t, s.ds)
	clientOpts := make([]mdmtest.TestMDMAppleClientOption, 0)
	if opts.EnrollmentProfileFromDEPUsingPost {
		clientOpts = append(clientOpts, mdmtest.WithEnrollmentProfileFromDEPUsingPost())
	}
	mdmDevice := mdmtest.NewTestMDMClientAppleDEP(s.server.URL, depURLToken, clientOpts...)
	if isIphone {
		mdmDevice.Model = "iPhone 14,6"
	}
	mdmDevice.SerialNumber = device.SerialNumber
	err := mdmDevice.Enroll()
	require.NoError(t, err)

	// check if it has setup experience items or not
	hasSetupExpItems := true
	_, err = s.ds.GetHostAwaitingConfiguration(ctx, mdmDevice.UUID)
	if fleet.IsNotFound(err) || device.MDMMigrationDeadline != nil {
		hasSetupExpItems = false
	} else if err != nil {
		require.NoError(t, err)
	}

	// run the cron to assign configuration profiles
	s.awaitTriggerProfileSchedule(t)
	// run the worker to process the DEP enroll request
	s.awaitRunAppleMDMWorkerSchedule()
	s.runWorker()

	var seenDeclarativeManagement bool
	var cmds []*micromdm.CommandPayload
	cmd, err := mdmDevice.Idle()
	require.NoError(t, err)
	for cmd != nil {

		if cmd.Command.RequestType == "DeclarativeManagement" {
			seenDeclarativeManagement = true
			cmd, err = mdmDevice.Acknowledge(cmd.CommandUUID)
			require.NoError(t, err)
			continue // Do not add to commands as it's not a XML file, so we use a bool to see it once.
		}

		var fullCmd micromdm.CommandPayload
		require.NoError(t, plist.Unmarshal(cmd.Raw, &fullCmd))

		// Can be useful for debugging
		switch cmd.Command.RequestType {
		case "InstallProfile":
			fmt.Println(">>>> device received command: ", cmd.CommandUUID, cmd.Command.RequestType, string(fullCmd.Command.InstallProfile.Payload))
		case "InstallEnterpriseApplication":
			if fullCmd.Command.InstallEnterpriseApplication.ManifestURL != nil {
				fmt.Println(">>>> device received command: ", cmd.CommandUUID, cmd.Command.RequestType, *fullCmd.Command.InstallEnterpriseApplication.ManifestURL)
			} else {
				fmt.Println(">>>> device received command: ", cmd.CommandUUID, cmd.Command.RequestType)
			}
		default:
			fmt.Println(">>>> device received command: ", cmd.CommandUUID, cmd.Command.RequestType)
		}

		cmds = append(cmds, &fullCmd)
		cmd, err = mdmDevice.Acknowledge(cmd.CommandUUID)
		require.NoError(t, err)
	}

	if isIphone {
		// expected commands: install CA, install profile (only the custom one),
		// not expected: account configuration, since enrollment_reference not set
		require.Len(t, cmds, 2)
		require.True(t, seenDeclarativeManagement)
	} else {
		// expected commands: install fleetd, install bootstrap(if not migrating),
		// install CA, install profiles (custom one, fleetd configuration, FileVault)
		// (not expected: account configuration, since enrollment_reference not set)
		expectedCommands := 6
		if opts.ManualAgentInstall {
			expectedCommands--
		}
		if isMigrating {
			expectedCommands-- // no bootstrap package during migration
		}
		/* t.Logf("received %d commands, expected %d", len(cmds), expectedCommands)
		for _, cmd := range cmds {
			if cmd.Command.RequestType == "InstallEnterpriseApplication" {
				t.Logf("command install enterprise: manifest: %#v - manifest url: %v", cmd.Command.InstallEnterpriseApplication.Manifest, cmd.Command.InstallEnterpriseApplication.ManifestURL)
			} else if cmd.Command.RequestType == "InstallProfile" {
				t.Logf("command install profile: %s", string(cmd.Command.InstallProfile.Payload))
			} else {
				t.Logf("command type: %s", cmd.Command.RequestType)
			}
		} */
		assert.Len(t, cmds, expectedCommands)
		assert.True(t, seenDeclarativeManagement)
	}

	var installProfileCount, installEnterpriseCount, otherCount int
	var profileCustomSeen, profileFleetdSeen, profileFleetCASeen, profileFileVaultSeen bool
	var lastInstallEnterpriseApplication *micromdm.InstallEnterpriseApplication
	for _, cmd := range cmds {
		switch cmd.Command.RequestType {
		case "InstallProfile":
			installProfileCount++
			if strings.Contains(string(cmd.Command.InstallProfile.Payload), //nolint:gocritic // ignore ifElseChain
				fmt.Sprintf("<string>%s</string>", opts.CustomProfileIdent)) {
				profileCustomSeen = true
			} else if strings.Contains(string(cmd.Command.InstallProfile.Payload), fmt.Sprintf("<string>%s</string>", mobileconfig.FleetdConfigPayloadIdentifier)) {
				profileFleetdSeen = true
			} else if strings.Contains(string(cmd.Command.InstallProfile.Payload), fmt.Sprintf("<string>%s</string>", mobileconfig.FleetCARootConfigPayloadIdentifier)) {
				profileFleetCASeen = true
			} else if strings.Contains(string(cmd.Command.InstallProfile.Payload), fmt.Sprintf("<string>%s</string", mobileconfig.FleetFileVaultPayloadIdentifier)) &&
				strings.Contains(string(cmd.Command.InstallProfile.Payload), "ForceEnableInSetupAssistant") {
				profileFileVaultSeen = true
			}

		case "InstallEnterpriseApplication":
			installEnterpriseCount++
			lastInstallEnterpriseApplication = cmd.Command.InstallEnterpriseApplication
		default:
			otherCount++
		}
	}

	if isIphone {
		require.Equal(t, 2, installProfileCount)
		require.Equal(t, 0, installEnterpriseCount)
		require.Equal(t, 0, otherCount)
		require.True(t, profileCustomSeen)
		require.False(t, profileFleetdSeen)
		require.True(t, profileFleetCASeen)
		require.False(t, profileFileVaultSeen)

		// for iDevices, fleetd is not installed so the rest of this test does not apply.
		if opts.EnableReleaseManually {
			// get the worker's pending job from the future, there should not be any
			// because it needs to be released manually
			pending, err := s.ds.GetQueuedJobs(ctx, 1, time.Now().UTC().Add(time.Minute))
			require.NoError(t, err)
			require.Empty(t, pending)
		} else {
			// otherwise the device release job should be enqueued
			pending, err := s.ds.GetQueuedJobs(ctx, 1, time.Now().UTC().Add(time.Minute))
			require.NoError(t, err)
			require.Len(t, pending, 1)
			require.Equal(t, "apple_mdm", pending[0].Name)
			require.Contains(t, string(*pending[0].Args), worker.AppleMDMPostDEPReleaseDeviceTask)

			// make the pending job ready to run immediately and run the job
			mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(ctx, `UPDATE jobs SET not_before = ? WHERE id = ?`, time.Now().Add(-1*time.Minute).UTC(), pending[0].ID)
				return err
			})

			s.awaitRunAppleMDMWorkerSchedule()
			s.runWorker()

			// make the device process the commands, it should receive the
			// DeviceConfigured one.
			cmds = cmds[:0]
			cmd, err = mdmDevice.Idle()
			require.NoError(t, err)
			for cmd != nil {
				var fullCmd micromdm.CommandPayload
				require.NoError(t, plist.Unmarshal(cmd.Raw, &fullCmd))
				cmds = append(cmds, &fullCmd)
				cmd, err = mdmDevice.Acknowledge(cmd.CommandUUID)
				require.NoError(t, err)
			}

			require.Len(t, cmds, 1)
			var deviceConfiguredCount int
			for _, cmd := range cmds {
				switch cmd.Command.RequestType {
				case "DeviceConfigured":
					deviceConfiguredCount++
				default:
					otherCount++
				}
			}
			require.Equal(t, 1, deviceConfiguredCount)
			require.Equal(t, 0, otherCount)
		}
		return
	}

	require.Equal(t, 4, installProfileCount)
	expectedInstallEnterpriseCount := 2
	if isMigrating {
		expectedInstallEnterpriseCount-- // no bootstrap package during migration
	}
	if opts.ManualAgentInstall {
		expectedInstallEnterpriseCount--
		if expectedInstallEnterpriseCount > 0 {
			require.NotNil(t, lastInstallEnterpriseApplication)
			require.NotNil(t, lastInstallEnterpriseApplication.Manifest)
			require.GreaterOrEqual(t, len(lastInstallEnterpriseApplication.Manifest.ManifestItems), 1)
			require.Len(t, lastInstallEnterpriseApplication.Manifest.ManifestItems[0].Assets, 1)
			assert.Contains(t, lastInstallEnterpriseApplication.Manifest.ManifestItems[0].Assets[0].URL, "/api/latest/fleet/bootstrap?token=")
		}
	}
	require.Equal(t, expectedInstallEnterpriseCount, installEnterpriseCount)
	require.Equal(t, 0, otherCount)
	require.True(t, profileCustomSeen)
	require.True(t, profileFleetdSeen)
	require.True(t, profileFleetCASeen)
	require.True(t, profileFileVaultSeen)

	// simulate fleetd being installed and the host being orbit-enrolled now
	enrolledHost.OsqueryHostID = ptr.String(mdmDevice.UUID)
	orbitKey := setOrbitEnrollment(t, enrolledHost, s.ds)
	enrolledHost.OrbitNodeKey = &orbitKey

	// call the /config endpoint as fleetd would
	var orbitConfigResp fleet.OrbitGetConfigResponse
	var caps fleet.CapabilityMap
	if opts.UseOldFleetdFlow {
		// important thing is that it doesn't have the CapabilitySetupExperience
		caps.PopulateFromString(string(fleet.CapabilityEscrowBuddy))
	} else {
		caps = fleet.GetOrbitClientCapabilities()
	}

	res := s.DoRawWithHeaders("POST", "/api/fleet/orbit/config", json.RawMessage(fmt.Sprintf(`{"orbit_node_key": %q}`, *enrolledHost.OrbitNodeKey)),
		http.StatusOK, map[string]string{fleet.CapabilitiesHeader: caps.String()})
	b, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(b, &orbitConfigResp))
	if hasSetupExpItems {
		// should be notified of the setup experience flow
		require.True(t, orbitConfigResp.Notifications.RunSetupExperience)
	} else {
		// should bypass the setup experience flow
		require.False(t, orbitConfigResp.Notifications.RunSetupExperience)
	}

	if opts.EnableReleaseManually {
		// get the worker's pending job from the future, there should not be any
		// because it needs to be released manually
		pending, err := s.ds.GetQueuedJobs(ctx, 1, time.Now().UTC().Add(time.Minute))
		require.NoError(t, err)
		require.Empty(t, pending)
		return
	}

	if opts.UseOldFleetdFlow || !hasSetupExpItems {
		// there should be a Release Device pending job
		pending, err := s.ds.GetQueuedJobs(ctx, 2, time.Now().UTC().Add(time.Minute))
		require.NoError(t, err)
		require.Len(t, pending, 1)
		require.Equal(t, "apple_mdm", pending[0].Name)
		require.Contains(t, string(*pending[0].Args), worker.AppleMDMPostDEPReleaseDeviceTask)

		// calling the orbit config endpoint again does NOT enqueue a new job, and doesn't
		// return the RunSetupExperience notification anymore
		orbitConfigResp = fleet.OrbitGetConfigResponse{}
		res := s.DoRawWithHeaders("POST", "/api/fleet/orbit/config", json.RawMessage(fmt.Sprintf(`{"orbit_node_key": %q}`, *enrolledHost.OrbitNodeKey)),
			http.StatusOK, map[string]string{fleet.CapabilitiesHeader: caps.String()})
		b, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		require.NoError(t, json.Unmarshal(b, &orbitConfigResp))
		require.False(t, orbitConfigResp.Notifications.RunSetupExperience)

		pending, err = s.ds.GetQueuedJobs(ctx, 2, time.Now().UTC().Add(time.Minute))
		require.NoError(t, err)
		require.Len(t, pending, 1)

		// make the pending job ready to run immediately and run the job
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE jobs SET not_before = ? WHERE id = ?`, time.Now().Add(-1*time.Minute).UTC(), pending[0].ID)
			return err
		})

		s.awaitRunAppleMDMWorkerSchedule()
		s.runWorker()

	} else {

		// there shouldn't be a Release Device pending job anymore
		pending, err := s.ds.GetQueuedJobs(ctx, 1, time.Now().UTC().Add(time.Minute))
		require.NoError(t, err)
		require.Len(t, pending, 0)

		// mark the setup experience script as done
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE setup_experience_status_results SET status = 'success' WHERE host_uuid = ?`, mdmDevice.UUID)
			return err
		})

		// call the /status endpoint to automatically release the host
		var statusResp fleet.GetOrbitSetupExperienceStatusResponse
		s.DoJSON("POST", "/api/fleet/orbit/setup_experience/status", json.RawMessage(fmt.Sprintf(`{"orbit_node_key": %q}`, *enrolledHost.OrbitNodeKey)), http.StatusOK, &statusResp)
	}

	// make the device process the commands, it should receive the
	// DeviceConfigured one.
	cmds = cmds[:0]
	cmd, err = mdmDevice.Idle()
	require.NoError(t, err)
	for cmd != nil {
		var fullCmd micromdm.CommandPayload
		require.NoError(t, plist.Unmarshal(cmd.Raw, &fullCmd))
		cmds = append(cmds, &fullCmd)
		cmd, err = mdmDevice.Acknowledge(cmd.CommandUUID)
		require.NoError(t, err)
	}

	require.Len(t, cmds, 1)
	var deviceConfiguredCount int
	for _, cmd := range cmds {
		switch cmd.Command.RequestType {
		case "DeviceConfigured":
			deviceConfiguredCount++
		default:
			otherCount++
		}
	}
	require.Equal(t, 1, deviceConfiguredCount)
	require.Equal(t, 0, otherCount)
}

func (s *integrationMDMTestSuite) TestDEPProfileAssignment() {
	t := s.T()

	ctx := context.Background()
	devices := []godep.Device{
		{SerialNumber: uuid.New().String(), Model: "MacBook Pro", OS: "osx", OpType: "added"},
		{SerialNumber: uuid.New().String(), Model: "MacBook Mini", OS: "osx", OpType: "added"},
		{SerialNumber: uuid.New().String(), Model: "MacBook Mini", OS: "osx", OpType: ""},
		{SerialNumber: uuid.New().String(), Model: "MacBook Mini", OS: "osx", OpType: "modified"},
	}

	// set release device manually to true so there is no job enqueued at a later
	// time to release the device (this is not what this test is about)
	s.Do("PATCH", "/api/latest/fleet/setup_experience", json.RawMessage(jsonMustMarshal(t, map[string]any{
		"apple_enable_release_device_manually": true,
	})), http.StatusNoContent)

	profileAssignmentReqs := []profileAssignmentReq{}

	// add global profiles
	globalProfile := mobileconfigForTest("N1", "I1")
	s.Do("POST", "/api/v1/fleet/mdm/profiles/batch", appleProfilesBatchRequest([][]byte{globalProfile}), http.StatusNoContent)

	checkPostEnrollmentCommands := func(mdmDevice *mdmtest.TestAppleMDMClient, shouldReceive bool) {
		// ensure fleet profiles
		s.awaitTriggerProfileSchedule(t)
		// run the worker to process the DEP enroll request
		s.awaitRunAppleMDMWorkerSchedule()

		var seenDeclarativeManagement bool
		var fleetdCmd, installProfileCmd *micromdm.CommandPayload
		cmd, err := mdmDevice.Idle()
		require.NoError(t, err)
		for cmd != nil {
			if cmd.Command.RequestType == "DeclarativeManagement" {
				seenDeclarativeManagement = true
				cmd, err = mdmDevice.Acknowledge(cmd.CommandUUID)
				require.NoError(t, err)
				continue // Do not add to commands as it's not a XML file, so we use a bool to see it once.
			}

			var fullCmd micromdm.CommandPayload
			require.NoError(t, plist.Unmarshal(cmd.Raw, &fullCmd))
			if fullCmd.Command.RequestType == "InstallEnterpriseApplication" &&
				fullCmd.Command.InstallEnterpriseApplication.ManifestURL != nil &&
				strings.Contains(*fullCmd.Command.InstallEnterpriseApplication.ManifestURL, fleetdbase.GetPKGManifestURL()) {
				fleetdCmd = &fullCmd
			} else if cmd.Command.RequestType == "InstallProfile" {
				installProfileCmd = &fullCmd
			}
			cmd, err = mdmDevice.Acknowledge(cmd.CommandUUID)
			require.NoError(t, err)
		}

		if shouldReceive {
			// received request to install fleetd
			require.NotNil(t, fleetdCmd, "host didn't get a command to install fleetd")
			require.NotNil(t, fleetdCmd.Command, "host didn't get a command to install fleetd")

			// received request to install the global configuration profile
			require.NotNil(t, installProfileCmd, "host didn't get a command to install profiles")
			require.NotNil(t, installProfileCmd.Command, "host didn't get a command to install profiles")

			require.True(t, seenDeclarativeManagement)
		} else {
			require.Nil(t, fleetdCmd, "host got a command to install fleetd")
			require.Nil(t, installProfileCmd, "host got a command to install profiles")
			require.False(t, seenDeclarativeManagement)
		}
	}

	checkAssignProfileRequests := func(serial string, profUUID *string) {
		require.NotEmpty(t, profileAssignmentReqs)
		require.Len(t, profileAssignmentReqs, 1)
		require.Len(t, profileAssignmentReqs[0].Devices, 1)
		require.Equal(t, serial, profileAssignmentReqs[0].Devices[0])
		if profUUID != nil {
			require.Equal(t, *profUUID, profileAssignmentReqs[0].ProfileUUID)
		}
	}

	type hostDEPRow struct {
		HostID                uint       `db:"host_id"`
		ProfileUUID           string     `db:"profile_uuid"`
		AssignProfileResponse string     `db:"assign_profile_response"`
		ResponseUpdatedAt     time.Time  `db:"response_updated_at"`
		RetryJobID            uint       `db:"retry_job_id"`
		DeletedAt             *time.Time `db:"deleted_at"`
	}
	checkHostDEPAssignProfileResponses := func(deviceSerials []string, expectedProfileUUID string, expectedStatus fleet.DEPAssignProfileResponseStatus) map[string]hostDEPRow {
		bySerial := make(map[string]hostDEPRow, len(deviceSerials))
		for _, deviceSerial := range deviceSerials {
			mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
				var dest hostDEPRow
				err := sqlx.GetContext(ctx, q, &dest, "SELECT host_id, assign_profile_response, profile_uuid, response_updated_at, retry_job_id, deleted_at FROM host_dep_assignments WHERE profile_uuid = ? AND host_id = (SELECT id FROM hosts WHERE hardware_serial = ?)", expectedProfileUUID, deviceSerial)
				require.NoError(t, err)
				require.Equal(t, string(expectedStatus), dest.AssignProfileResponse)
				bySerial[deviceSerial] = dest
				return nil
			})
		}
		return bySerial
	}

	checkPendingMacOSSetupAssistantJob := func(expectedTask string, expectedTeamID *uint, expectedSerials []string, expectedJobID uint) {
		pending, err := s.ds.GetQueuedJobs(context.Background(), 1, time.Time{})
		require.NoError(t, err)
		require.Len(t, pending, 1)
		require.Equal(t, "macos_setup_assistant", pending[0].Name)
		require.NotNil(t, pending[0].Args)
		var gotArgs struct {
			Task              string   `json:"task"`
			TeamID            *uint    `json:"team_id,omitempty"` //nolint:apiparamcheck // matches worker job payload shape (see server/worker/macos_setup_assistant.go)
			HostSerialNumbers []string `json:"host_serial_numbers,omitempty"`
		}
		require.NoError(t, json.Unmarshal(*pending[0].Args, &gotArgs))
		require.Equal(t, expectedTask, gotArgs.Task)
		if expectedTeamID != nil {
			require.NotNil(t, gotArgs.TeamID)
			require.Equal(t, *expectedTeamID, *gotArgs.TeamID)
		} else {
			require.Nil(t, gotArgs.TeamID)
		}
		require.Equal(t, expectedSerials, gotArgs.HostSerialNumbers)

		if expectedJobID != 0 {
			require.Equal(t, expectedJobID, pending[0].ID)
		}
	}

	checkNoJobsPending := func() {
		pending, err := s.ds.GetQueuedJobs(context.Background(), 1, time.Time{})
		require.NoError(t, err)
		if len(pending) > 0 {
			t.Logf("found unexpected pending job %s scheduled for %v ('now' is %v):\n%s\n", pending[0].Name, pending[0].NotBefore, time.Now().UTC(), string(*pending[0].Args))
		}
		require.Empty(t, pending)
	}

	expectNoJobID := ptr.Uint(0) // used when expect no retry job
	checkHostCooldown := func(serial, profUUID string, status fleet.DEPAssignProfileResponseStatus, expectUpdatedAt *time.Time, expectRetryJobID *uint) hostDEPRow {
		bySerial := checkHostDEPAssignProfileResponses([]string{serial}, profUUID, status)
		d, ok := bySerial[serial]
		require.True(t, ok)
		if expectUpdatedAt != nil {
			require.Equal(t, *expectUpdatedAt, d.ResponseUpdatedAt)
		}
		if expectRetryJobID != nil {
			require.Equal(t, *expectRetryJobID, d.RetryJobID)
		}
		return d
	}

	checkListHostDEPError := func(serial string, expectStatus string, expectError bool) *fleet.HostResponse {
		listHostsRes := listHostsResponse{}
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts?query=%s", serial), nil, http.StatusOK, &listHostsRes)
		require.Len(t, listHostsRes.Hosts, 1)
		require.Equal(t, serial, listHostsRes.Hosts[0].HardwareSerial)
		require.Equal(t, expectStatus, *listHostsRes.Hosts[0].MDM.EnrollmentStatus)
		require.Equal(t, expectError, listHostsRes.Hosts[0].MDM.DEPProfileError)

		return &listHostsRes.Hosts[0]
	}

	setAssignProfileResponseUpdatedAt := func(serial string, updatedAt time.Time) {
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE host_dep_assignments SET response_updated_at = ? WHERE host_id = (SELECT id FROM hosts WHERE hardware_serial = ?)`, updatedAt, serial)
			return err
		})
	}

	expectAssignProfileResponseFailed := ""        // set to device serial when testing the failed profile assignment flow
	expectAssignProfileResponseThrottled := ""     // set to device serial when testing the throttled profile assignment flow
	expectAssignProfileResponseNotAccessible := "" // set to device serial when testing the not accessible profile assignment flow
	throttledRetryAfterSeconds := 0                // sent by Apple along with throttled devices
	var assignProfileProtocolVersions []string

	s.enableABM(t.Name())
	s.mockDEPResponse(t.Name(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		encoder := json.NewEncoder(w)
		switch r.URL.Path {
		case "/session":
			err := encoder.Encode(map[string]string{"auth_session_token": "xyz"})
			require.NoError(t, err)
		case "/profile":
			err := encoder.Encode(godep.ProfileResponse{ProfileUUID: uuid.New().String()})
			require.NoError(t, err)
		case "/server/devices":
			// This endpoint  is used to get an initial list of
			// devices, return a single device
			err := encoder.Encode(godep.DeviceResponse{Devices: devices[:1]})
			require.NoError(t, err)
		case "/devices/sync":
			// This endpoint is polled over time to sync devices from
			// ABM, send a repeated serial and a new one
			err := encoder.Encode(godep.DeviceResponse{Devices: devices, Cursor: "foo"})
			require.NoError(t, err)
		case "/profile/devices":
			b, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			var prof profileAssignmentReq
			require.NoError(t, json.Unmarshal(b, &prof))
			profileAssignmentReqs = append(profileAssignmentReqs, prof)
			assignProfileProtocolVersions = append(assignProfileProtocolVersions, r.Header.Get("X-Server-Protocol-Version"))
			var resp godep.ProfileResponse
			resp.ProfileUUID = prof.ProfileUUID
			resp.Devices = make(map[string]string, len(prof.Devices))
			for _, device := range prof.Devices {
				switch device {
				case expectAssignProfileResponseNotAccessible:
					resp.Devices[device] = string(fleet.DEPAssignProfileResponseNotAccessible)
				case expectAssignProfileResponseFailed:
					resp.Devices[device] = string(fleet.DEPAssignProfileResponseFailed)
				case expectAssignProfileResponseThrottled:
					resp.Devices[device] = string(fleet.DEPAssignProfileResponseThrottled)
					resp.RetryAfterSeconds = throttledRetryAfterSeconds
				default:
					resp.Devices[device] = string(fleet.DEPAssignProfileResponseSuccess)
				}
			}
			err = encoder.Encode(resp)
			require.NoError(t, err)
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))

	// query all hosts
	listHostsRes := listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listHostsRes)
	require.Empty(t, listHostsRes.Hosts)

	// trigger a profile sync
	s.runDEPSchedule()

	// all hosts should be returned from the hosts endpoint
	listHostsRes = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listHostsRes)
	require.Len(t, listHostsRes.Hosts, len(devices))
	var wantSerials []string
	var gotSerials []string
	for i, device := range devices {
		wantSerials = append(wantSerials, device.SerialNumber)
		gotSerials = append(gotSerials, listHostsRes.Hosts[i].HardwareSerial)
		// entries for all hosts should be created in the host_dep_assignments table
		_, err := s.ds.GetHostDEPAssignment(ctx, listHostsRes.Hosts[i].ID)
		require.NoError(t, err)
	}
	require.ElementsMatch(t, wantSerials, gotSerials)
	// called two times:
	// - one when we get the initial list of devices (/server/devices)
	// - one when we do the device sync (/device/sync)
	require.Len(t, profileAssignmentReqs, 2)
	require.Len(t, profileAssignmentReqs[0].Devices, 1)
	checkHostDEPAssignProfileResponses(profileAssignmentReqs[0].Devices, profileAssignmentReqs[0].ProfileUUID, fleet.DEPAssignProfileResponseSuccess)
	require.Len(t, profileAssignmentReqs[1].Devices, len(devices))
	checkHostDEPAssignProfileResponses(profileAssignmentReqs[1].Devices, profileAssignmentReqs[1].ProfileUUID, fleet.DEPAssignProfileResponseSuccess)
	// record the default profile to be used in other tests
	defaultProfileUUID := profileAssignmentReqs[1].ProfileUUID

	// create a new host
	nonDEPHost := createHostAndDeviceToken(t, s.ds, "not-dep")
	listHostsRes = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listHostsRes)
	require.Len(t, listHostsRes.Hosts, len(devices)+1)

	// filtering by MDM status works
	listHostsRes = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts?mdm_enrollment_status=pending", nil, http.StatusOK, &listHostsRes)
	require.Len(t, listHostsRes.Hosts, len(devices))

	// searching by display name works
	listHostsRes = listHostsResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts?query=%s", url.QueryEscape("MacBook Mini")), nil, http.StatusOK, &listHostsRes)
	require.Len(t, listHostsRes.Hosts, 3)
	for _, host := range listHostsRes.Hosts {
		require.Equal(t, "MacBook Mini", host.HardwareModel)
		require.Equal(t, host.DisplayName, fmt.Sprintf("MacBook Mini (%s)", host.HardwareSerial))
	}

	s.pushProvider.PushFunc = func(_ context.Context, pushes []*mdm.Push) (map[string]*push.Response, error) {
		return map[string]*push.Response{}, nil
	}

	// Enroll one of the hosts
	depURLToken := loadEnrollmentProfileDEPToken(t, s.ds)
	mdmDevice := mdmtest.NewTestMDMClientAppleDEP(s.server.URL, depURLToken)
	mdmDevice.SerialNumber = devices[0].SerialNumber
	err := mdmDevice.Enroll()
	require.NoError(t, err)

	// make sure the host gets post enrollment requests
	checkPostEnrollmentCommands(mdmDevice, true)

	// only one shows up as pending
	listHostsRes = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts?mdm_enrollment_status=pending", nil, http.StatusOK, &listHostsRes)
	require.Len(t, listHostsRes.Hosts, len(devices)-1)

	activities := listActivitiesResponse{}
	s.DoJSON("GET", "/api/latest/fleet/activities", nil, http.StatusOK, &activities, "order_key", "created_at")
	found := false
	for _, activity := range activities.Activities {
		if activity.Type == "mdm_enrolled" &&
			strings.Contains(string(*activity.Details), devices[0].SerialNumber) {
			found = true
			require.Nil(t, activity.ActorID)
			require.Nil(t, activity.ActorFullName)
			depHost, err := s.ds.HostByIdentifier(context.Background(), devices[0].SerialNumber)
			require.NoError(t, err)
			require.JSONEq(
				t,
				fmt.Sprintf(
					`{"host_id": %d, "host_serial": "%s", "enrollment_id": null, "host_display_name": "%s (%s)", "installed_from_dep": true, "mdm_platform": "apple", "platform": "darwin"}`,
					depHost.ID, devices[0].SerialNumber, devices[0].Model, devices[0].SerialNumber,
				),
				string(*activity.Details),
			)
		}
	}
	require.True(t, found)

	// add devices[1].SerialNumber to a team
	teamName := t.Name() + "team1"
	team := &fleet.Team{
		Name:        teamName,
		Description: "desc team1",
	}
	var createTeamResp teamResponse
	s.DoJSON("POST", "/api/latest/fleet/fleets", team, http.StatusOK, &createTeamResp)
	require.NotZero(t, createTeamResp.Team.ID)
	team = createTeamResp.Team
	var device1ID uint
	for _, h := range listHostsRes.Hosts {
		if h.HardwareSerial == devices[1].SerialNumber {
			err = s.ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{h.ID}))
			require.NoError(t, err)
			device1ID = h.ID
			break
		}
	}

	// modify the response and trigger another sync to include:
	//
	// 1. A repeated device with "added"
	// 2. A repeated device with "modified"
	// 3. A device with "deleted"
	// 4. A new device
	deletedSerial := devices[2].SerialNumber
	addedSerial := uuid.New().String()
	devices = []godep.Device{
		{SerialNumber: devices[0].SerialNumber, Model: "MacBook Pro", OS: "osx", OpType: "added"},
		{SerialNumber: devices[1].SerialNumber, Model: "MacBook Mini", OS: "osx", OpType: "modified"},
		{SerialNumber: deletedSerial, Model: "MacBook Mini", OS: "osx", OpType: "deleted"},
		{SerialNumber: addedSerial, Model: "MacBook Mini", OS: "osx", OpType: "added"},
	}
	profileAssignmentReqs = []profileAssignmentReq{}

	// Enroll the host to be deleted. It will stay in Fleet after deletion from DEP.
	mdmDeviceToDelete := mdmtest.NewTestMDMClientAppleDEP(s.server.URL, depURLToken)
	mdmDeviceToDelete.SerialNumber = deletedSerial
	require.NoError(t, mdmDeviceToDelete.Enroll())
	// make sure the host gets post enrollment requests
	checkPostEnrollmentCommands(mdmDeviceToDelete, true)

	s.runDEPSchedule()

	// all hosts should be returned from the hosts endpoint
	listHostsRes = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listHostsRes)
	// all previous devices + the manually added host + the new `addedSerial`
	wantSerials = append(wantSerials, devices[3].SerialNumber, nonDEPHost.HardwareSerial)
	require.Len(t, listHostsRes.Hosts, len(wantSerials))
	gotSerials = []string{}
	var deletedHostID uint
	var addedHostID uint
	var mdmDeviceID uint
	for _, device := range listHostsRes.Hosts {
		gotSerials = append(gotSerials, device.HardwareSerial)
		switch device.HardwareSerial {
		case deletedSerial:
			deletedHostID = device.ID
		case addedSerial:
			addedHostID = device.ID
		case mdmDevice.SerialNumber:
			mdmDeviceID = device.ID
		}
	}
	require.ElementsMatch(t, wantSerials, gotSerials)
	require.Len(t, profileAssignmentReqs, 3)

	// first request to get a list of profiles
	// TODO: seems like we're doing this request on each loop?
	require.Len(t, profileAssignmentReqs[0].Devices, 1)
	require.Equal(t, devices[0].SerialNumber, profileAssignmentReqs[0].Devices[0])
	checkHostDEPAssignProfileResponses(profileAssignmentReqs[0].Devices, profileAssignmentReqs[0].ProfileUUID, fleet.DEPAssignProfileResponseSuccess)

	// profileAssignmentReqs[1] and [2] can be in any order
	ix2Devices, ix1Device := 1, 2
	if len(profileAssignmentReqs[1].Devices) == 1 {
		ix2Devices, ix1Device = ix1Device, ix2Devices
	}

	// - existing device with "added"
	// - new device with "added"
	require.Len(t, profileAssignmentReqs[ix2Devices].Devices, 2, "%#+v", profileAssignmentReqs)
	require.ElementsMatch(t, []string{devices[0].SerialNumber, addedSerial}, profileAssignmentReqs[ix2Devices].Devices)
	checkHostDEPAssignProfileResponses(profileAssignmentReqs[ix2Devices].Devices, profileAssignmentReqs[ix2Devices].ProfileUUID, fleet.DEPAssignProfileResponseSuccess)

	// - existing device with "modified" and a different team (thus different profile request)
	require.Len(t, profileAssignmentReqs[ix1Device].Devices, 1)
	require.Equal(t, devices[1].SerialNumber, profileAssignmentReqs[ix1Device].Devices[0])
	checkHostDEPAssignProfileResponses(profileAssignmentReqs[ix1Device].Devices, profileAssignmentReqs[ix1Device].ProfileUUID, fleet.DEPAssignProfileResponseSuccess)

	// entries for all hosts except for the one with OpType = "deleted"
	assignment, err := s.ds.GetHostDEPAssignment(ctx, deletedHostID)
	require.NoError(t, err)
	require.NotZero(t, assignment.DeletedAt)

	_, err = s.ds.GetHostDEPAssignment(ctx, addedHostID)
	require.NoError(t, err)

	// send a TokenUpdate command, it shouldn't re-send the post-enrollment commands
	err = mdmDevice.TokenUpdate(false)
	require.NoError(t, err)
	checkPostEnrollmentCommands(mdmDevice, false)

	// enroll the device again, it should get the post-enrollment commands
	err = mdmDevice.Enroll()
	require.NoError(t, err)
	checkPostEnrollmentCommands(mdmDevice, true)

	// delete the device from Fleet
	var delResp deleteHostResponse
	s.DoJSON("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d", mdmDeviceID), nil, http.StatusOK, &delResp)

	// the device comes back as pending
	listHostsRes = listHostsResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts?query=%s", mdmDevice.UUID), nil, http.StatusOK, &listHostsRes)
	require.Len(t, listHostsRes.Hosts, 1)
	require.Equal(t, mdmDevice.SerialNumber, listHostsRes.Hosts[0].HardwareSerial)

	// we assign a DEP profile to the device
	profileAssignmentReqs = []profileAssignmentReq{}
	s.runWorker()
	require.Equal(t, mdmDevice.SerialNumber, profileAssignmentReqs[0].Devices[0])
	checkHostDEPAssignProfileResponses(profileAssignmentReqs[0].Devices, profileAssignmentReqs[0].ProfileUUID, fleet.DEPAssignProfileResponseSuccess)

	// it should get the post-enrollment commands
	require.NoError(t, mdmDevice.Enroll())
	checkPostEnrollmentCommands(mdmDevice, true)

	// Delete a pending device from DEP
	addedModifiedDeletedSerial := uuid.NewString() // no-op
	deletedAddedSerial := devices[0].SerialNumber  // stay as is
	deletedSerial = devices[1].SerialNumber
	devices = []godep.Device{
		{SerialNumber: addedModifiedDeletedSerial, Model: "MacBook Pro", OS: "osx", OpType: "added", OpDate: time.Now()},
		{
			SerialNumber: addedModifiedDeletedSerial, Model: "MacBook Pro", OS: "osx", OpType: "modified",
			OpDate: time.Now().Add(time.Second),
		},
		{
			SerialNumber: addedModifiedDeletedSerial, Model: "MacBook Pro", OS: "osx", OpType: "deleted",
			OpDate: time.Now().Add(2 * time.Second),
		},
		{
			SerialNumber: addedModifiedDeletedSerial, Model: "MacBook Pro", OS: "osx", OpType: "added",
			OpDate: time.Now().Add(3 * time.Second),
		},
		{
			SerialNumber: addedModifiedDeletedSerial, Model: "MacBook Pro", OS: "osx", OpType: "deleted",
			OpDate: time.Now().Add(4 * time.Second),
		},

		{SerialNumber: deletedAddedSerial, Model: "MacBook Pro", OS: "osx", OpType: "deleted", OpDate: time.Now()},
		{SerialNumber: deletedAddedSerial, Model: "MacBook Pro", OS: "osx", OpType: "added", OpDate: time.Now().Add(time.Second)},
		{SerialNumber: deletedAddedSerial, Model: "MacBook Pro", OS: "osx", OpType: "added", OpDate: time.Now().Add(2 * time.Second)},

		{SerialNumber: deletedSerial, Model: "MacBook Mini", OS: "osx", OpType: "modified", OpDate: time.Now()},
		{SerialNumber: deletedSerial, Model: "MacBook Mini", OS: "osx", OpType: "modified", OpDate: time.Now().Add(time.Second)},
		{SerialNumber: deletedSerial, Model: "MacBook Mini", OS: "osx", OpType: "deleted", OpDate: time.Now().Add(2 * time.Second)},
	}
	profileAssignmentReqs = []profileAssignmentReq{}
	// Check that host display name is present for the device to be deleted; later we will check that it has been deleted
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		var dest uint
		return sqlx.GetContext(ctx, q, &dest,
			"SELECT 1 FROM host_display_names WHERE host_id = ?", device1ID)
	})
	s.runDEPSchedule()
	// all hosts should be returned from the hosts endpoint
	listHostsRes = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listHostsRes)
	// all previous devices minus the pending deleted one
	wantSerials = slices.DeleteFunc(wantSerials, func(s string) bool { return s == deletedSerial })
	assert.Len(t, listHostsRes.Hosts, len(wantSerials))
	gotSerials = []string{}
	for _, device := range listHostsRes.Hosts {
		gotSerials = append(gotSerials, device.HardwareSerial)
	}
	assert.ElementsMatch(t, wantSerials, gotSerials)
	assert.Len(t, profileAssignmentReqs, 2)
	gotSerials = []string{}
	for _, req := range profileAssignmentReqs {
		assert.Len(t, req.Devices, 1)
		gotSerials = append(gotSerials, req.Devices...)
	}
	assert.ElementsMatch(t, []string{addedModifiedDeletedSerial, deletedAddedSerial}, gotSerials)
	// Check that host display name was deleted
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		var dest uint
		return sqlx.GetContext(ctx, q, &dest,
			"SELECT 1 FROM host_display_names WHERE NOT EXISTS (SELECT 1 FROM host_display_names WHERE host_id = ?)", device1ID)
	})

	// delete all MDM info
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `DELETE FROM host_mdm WHERE host_id = ?`, listHostsRes.Hosts[0].ID)
		return err
	})

	// it should still get the post-enrollment commands
	require.NoError(t, mdmDevice.Enroll())
	checkPostEnrollmentCommands(mdmDevice, true)

	// The user unenrolls from Fleet (e.g. was DEP enrolled but with `is_mdm_removable: true`
	// so the user removes the enrollment profile).
	err = mdmDevice.Checkout()
	require.NoError(t, err)

	// Simulate a refetch where we clean up the MDM data since the host is not enrolled anymore
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `DELETE FROM host_mdm WHERE host_id = ?`, mdmDeviceID)
		return err
	})

	// Simulate fleetd re-enrolling automatically.
	err = mdmDevice.Enroll()
	require.NoError(t, err)
	s.awaitRunAppleMDMWorkerSchedule()

	// The last activity should have `installed_from_dep=true`.
	depReenrollHost, err := s.ds.HostByIdentifier(context.Background(), mdmDevice.SerialNumber)
	require.NoError(t, err)
	s.lastActivityMatches(
		"mdm_enrolled",
		fmt.Sprintf(
			`{"host_id": %d, "host_serial": "%s", "enrollment_id": null, "host_display_name": "%s (%s)", "installed_from_dep": true, "mdm_platform": "apple", "platform": "darwin"}`,
			depReenrollHost.ID, mdmDevice.SerialNumber, mdmDevice.Model, mdmDevice.SerialNumber,
		),
		0,
	)

	// enroll a host into Fleet
	eHost, err := s.ds.NewHost(context.Background(), &fleet.Host{
		ID:             1,
		OsqueryHostID:  ptr.String("Desktop-ABCQWE"),
		NodeKey:        ptr.String("Desktop-ABCQWE"),
		UUID:           uuid.New().String(),
		Hostname:       fmt.Sprintf("%sfoo.local", s.T().Name()),
		Platform:       "darwin",
		HardwareSerial: uuid.New().String(),
	})
	require.NoError(t, err)

	// on team transfer, we don't assign a DEP profile to the device
	s.Do("POST", "/api/v1/fleet/hosts/transfer",
		addHostsToTeamRequest{TeamID: &team.ID, HostIDs: []uint{eHost.ID}}, http.StatusOK)
	profileAssignmentReqs = []profileAssignmentReq{}
	s.runWorker()
	require.Empty(t, profileAssignmentReqs)

	// assign the host in ABM
	devices = []godep.Device{
		{SerialNumber: eHost.HardwareSerial, Model: "MacBook Pro", OS: "osx", OpType: "modified"},
	}
	profileAssignmentReqs = []profileAssignmentReq{}
	s.runDEPSchedule()
	require.NotEmpty(t, profileAssignmentReqs)
	require.Equal(t, eHost.HardwareSerial, profileAssignmentReqs[0].Devices[0])
	checkHostDEPAssignProfileResponses(profileAssignmentReqs[0].Devices, profileAssignmentReqs[0].ProfileUUID, fleet.DEPAssignProfileResponseSuccess)

	// report MDM info via osquery
	require.NoError(t, s.ds.SetOrUpdateMDMData(ctx, eHost.ID, false, true, s.server.URL, true, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone))
	checkListHostDEPError(eHost.HardwareSerial, "On (automatic)", false)

	// transfer to "no team", we assign a DEP profile to the device
	profileAssignmentReqs = []profileAssignmentReq{}
	s.Do("POST", "/api/v1/fleet/hosts/transfer",
		addHostsToTeamRequest{TeamID: nil, HostIDs: []uint{eHost.ID}}, http.StatusOK)
	s.runWorker()
	require.NotEmpty(t, profileAssignmentReqs)
	require.Equal(t, eHost.HardwareSerial, profileAssignmentReqs[0].Devices[0])
	checkHostDEPAssignProfileResponses(profileAssignmentReqs[0].Devices, profileAssignmentReqs[0].ProfileUUID, fleet.DEPAssignProfileResponseSuccess)
	checkListHostDEPError(eHost.HardwareSerial, "On (automatic)", false)

	// transfer to the team back again, we assign a DEP profile to the device again
	s.Do("POST", "/api/v1/fleet/hosts/transfer",
		addHostsToTeamRequest{TeamID: &team.ID, HostIDs: []uint{eHost.ID}}, http.StatusOK)
	profileAssignmentReqs = []profileAssignmentReq{}
	s.runWorker()
	require.NotEmpty(t, profileAssignmentReqs)
	require.Equal(t, eHost.HardwareSerial, profileAssignmentReqs[0].Devices[0])
	checkHostDEPAssignProfileResponses(profileAssignmentReqs[0].Devices, profileAssignmentReqs[0].ProfileUUID, fleet.DEPAssignProfileResponseSuccess)
	checkListHostDEPError(eHost.HardwareSerial, "On (automatic)", false)

	// transfer to "no team", but simulate a failed profile assignment
	expectAssignProfileResponseFailed = eHost.HardwareSerial
	profileAssignmentReqs = []profileAssignmentReq{}
	s.Do("POST", "/api/v1/fleet/hosts/transfer",
		addHostsToTeamRequest{TeamID: nil, HostIDs: []uint{eHost.ID}}, http.StatusOK)
	checkPendingMacOSSetupAssistantJob("hosts_transferred", nil, []string{eHost.HardwareSerial}, 0)

	s.runIntegrationsSchedule()
	checkAssignProfileRequests(eHost.HardwareSerial, nil)
	profUUID := profileAssignmentReqs[0].ProfileUUID
	d := checkHostCooldown(eHost.HardwareSerial, profUUID, fleet.DEPAssignProfileResponseFailed, nil, expectNoJobID)
	require.NotZero(t, d.ResponseUpdatedAt)
	failedAt := d.ResponseUpdatedAt
	checkNoJobsPending()
	// list hosts shows dep profile error
	checkListHostDEPError(eHost.HardwareSerial, "On (automatic)", true)

	// run the integrations schedule during the cooldown period
	profileAssignmentReqs = []profileAssignmentReq{}
	s.runIntegrationsSchedule()
	require.Empty(t, profileAssignmentReqs)                                                                           // no new request during cooldown
	checkHostCooldown(eHost.HardwareSerial, profUUID, fleet.DEPAssignProfileResponseFailed, &failedAt, expectNoJobID) // no change
	checkNoJobsPending()

	// create a new team
	var tmResp teamResponse
	s.DoJSON("POST", "/api/latest/fleet/fleets", &fleet.Team{
		Name:        t.Name() + "dummy",
		Description: "desc dummy",
	}, http.StatusOK, &tmResp)
	require.NotZero(t, createTeamResp.Team.ID)
	dummyTeam := tmResp.Team
	s.Do("POST", "/api/v1/fleet/hosts/transfer",
		addHostsToTeamRequest{TeamID: &dummyTeam.ID, HostIDs: []uint{eHost.ID}}, http.StatusOK)
	checkPendingMacOSSetupAssistantJob("hosts_transferred", &dummyTeam.ID, []string{eHost.HardwareSerial}, 0)

	s.runWorker()
	// expect no assign profile request during cooldown
	profileAssignmentReqs = []profileAssignmentReq{}
	s.runIntegrationsSchedule()
	require.Empty(t, profileAssignmentReqs)                                                                           // screened for cooldown
	checkHostCooldown(eHost.HardwareSerial, profUUID, fleet.DEPAssignProfileResponseFailed, &failedAt, expectNoJobID) // no change
	checkNoJobsPending()

	// cooldown hosts are screened from update profile jobs that would assign profiles
	_, err = worker.QueueMacosSetupAssistantJob(ctx, s.ds, slog.New(slog.DiscardHandler), worker.MacosSetupAssistantUpdateProfile, &dummyTeam.ID, eHost.HardwareSerial)
	require.NoError(t, err)
	checkPendingMacOSSetupAssistantJob("update_profile", &dummyTeam.ID, []string{eHost.HardwareSerial}, 0)
	s.runIntegrationsSchedule()
	require.Empty(t, profileAssignmentReqs)                                                                           // screened for cooldown
	checkHostCooldown(eHost.HardwareSerial, profUUID, fleet.DEPAssignProfileResponseFailed, &failedAt, expectNoJobID) // no change
	checkNoJobsPending()

	// cooldown hosts are screened from delete profile jobs that would assign profiles
	_, err = worker.QueueMacosSetupAssistantJob(ctx, s.ds, slog.New(slog.DiscardHandler), worker.MacosSetupAssistantProfileDeleted, &dummyTeam.ID, eHost.HardwareSerial)
	require.NoError(t, err)
	checkPendingMacOSSetupAssistantJob("profile_deleted", &dummyTeam.ID, []string{eHost.HardwareSerial}, 0)
	s.runIntegrationsSchedule()
	require.Empty(t, profileAssignmentReqs)                                                                           // screened for cooldown
	checkHostCooldown(eHost.HardwareSerial, profUUID, fleet.DEPAssignProfileResponseFailed, &failedAt, expectNoJobID) // no change
	checkNoJobsPending()

	// // TODO: Restore this test when FIXME on DeleteTeam is addressed
	// s.Do("DELETE", fmt.Sprintf("/api/v1/fleet/fleets/%d", dummyTeam.ID), nil, http.StatusOK)
	// checkPendingMacOSSetupAssistantJob("team_deleted", nil, []string{eHost.HardwareSerial}, 0)
	// s.runIntegrationsSchedule()
	// require.Empty(t, profileAssignmentReqs) // screened for cooldown
	// bySerial = checkHostDEPAssignProfileResponses([]string{eHost.HardwareSerial}, profUUID, fleet.DEPAssignProfileResponseFailed)
	// d, ok = bySerial[eHost.HardwareSerial]
	// require.True(t, ok)
	// require.Equal(t, failedAt, d.ResponseUpdatedAt)
	// require.Zero(t, d.RetryJobID) // cooling down so no retry job
	// checkNoJobsPending()

	// transfer back to no team, expect no assign profile request during cooldown
	s.Do("POST", "/api/v1/fleet/hosts/transfer",
		addHostsToTeamRequest{TeamID: nil, HostIDs: []uint{eHost.ID}}, http.StatusOK)
	checkPendingMacOSSetupAssistantJob("hosts_transferred", nil, []string{eHost.HardwareSerial}, 0)
	profileAssignmentReqs = []profileAssignmentReq{}
	s.runIntegrationsSchedule()
	require.Empty(t, profileAssignmentReqs)                                                                           // screened for cooldown
	checkHostCooldown(eHost.HardwareSerial, profUUID, fleet.DEPAssignProfileResponseFailed, &failedAt, expectNoJobID) // no change
	checkNoJobsPending()

	// simulate expired cooldown
	failedAt = failedAt.Add(-2 * time.Hour)
	setAssignProfileResponseUpdatedAt(eHost.HardwareSerial, failedAt)
	profileAssignmentReqs = []profileAssignmentReq{}
	s.runIntegrationsSchedule()
	require.Empty(t, profileAssignmentReqs) // assign profile request will be made when the retry job is processed on the next worker run
	d = checkHostCooldown(eHost.HardwareSerial, profUUID, fleet.DEPAssignProfileResponseFailed, &failedAt, nil)
	require.NotZero(t, d.RetryJobID) // retry job created
	jobID := d.RetryJobID
	checkPendingMacOSSetupAssistantJob("hosts_cooldown", nil, []string{eHost.HardwareSerial}, jobID)

	// running the DEP schedule should not trigger a profile assignment request when the retry job is pending
	profileAssignmentReqs = []profileAssignmentReq{}
	s.runDEPSchedule()
	require.Empty(t, profileAssignmentReqs)                                                                    // assign profile request will be made when the retry job is processed on the next worker run
	checkHostCooldown(eHost.HardwareSerial, profUUID, fleet.DEPAssignProfileResponseFailed, &failedAt, &jobID) // no change
	checkPendingMacOSSetupAssistantJob("hosts_cooldown", nil, []string{eHost.HardwareSerial}, jobID)
	checkListHostDEPError(eHost.HardwareSerial, "On (automatic)", true)

	// run the integration schedule and expect success
	expectAssignProfileResponseFailed = ""
	profileAssignmentReqs = []profileAssignmentReq{}
	s.runIntegrationsSchedule()
	checkAssignProfileRequests(eHost.HardwareSerial, &profUUID)
	d = checkHostCooldown(eHost.HardwareSerial, profUUID, fleet.DEPAssignProfileResponseSuccess, nil, expectNoJobID) // retry job cleared
	require.True(t, d.ResponseUpdatedAt.After(failedAt))
	succeededAt := d.ResponseUpdatedAt
	checkNoJobsPending()
	checkListHostDEPError(eHost.HardwareSerial, "On (automatic)", false)

	// run the integrations schedule and expect no changes
	profileAssignmentReqs = []profileAssignmentReq{}
	s.runIntegrationsSchedule()
	require.Empty(t, profileAssignmentReqs)
	checkHostCooldown(eHost.HardwareSerial, profUUID, fleet.DEPAssignProfileResponseSuccess, &succeededAt, expectNoJobID) // no change
	checkNoJobsPending()

	// ingest new device via DEP but the profile assignment fails
	serial := uuid.NewString()
	devices = []godep.Device{
		{SerialNumber: serial, Model: "MacBook Pro", OS: "osx", OpType: "added"},
	}
	expectAssignProfileResponseFailed = serial
	profileAssignmentReqs = []profileAssignmentReq{}
	s.runDEPSchedule()
	checkAssignProfileRequests(serial, nil)
	profUUID = profileAssignmentReqs[0].ProfileUUID
	d = checkHostCooldown(serial, profUUID, fleet.DEPAssignProfileResponseFailed, nil, expectNoJobID)
	require.NotZero(t, d.ResponseUpdatedAt)
	failedAt = d.ResponseUpdatedAt
	checkNoJobsPending()
	h := checkListHostDEPError(serial, "Pending", true) // list hosts shows device pending and dep profile error

	// transfer to team, no profile assignment request is made during the cooldown period
	profileAssignmentReqs = []profileAssignmentReq{}
	s.Do("POST", "/api/v1/fleet/hosts/transfer",
		addHostsToTeamRequest{TeamID: &team.ID, HostIDs: []uint{h.ID}}, http.StatusOK)
	checkPendingMacOSSetupAssistantJob("hosts_transferred", &team.ID, []string{serial}, 0)
	s.runIntegrationsSchedule()
	require.Empty(t, profileAssignmentReqs)                                                             // screened by cooldown
	checkHostCooldown(serial, profUUID, fleet.DEPAssignProfileResponseFailed, &failedAt, expectNoJobID) // no change
	checkNoJobsPending()

	// run the integrations schedule and expect no changes
	profileAssignmentReqs = []profileAssignmentReq{}
	s.runIntegrationsSchedule()
	require.Empty(t, profileAssignmentReqs)
	checkHostCooldown(serial, profUUID, fleet.DEPAssignProfileResponseFailed, &failedAt, expectNoJobID) // no change
	checkNoJobsPending()

	// simulate expired cooldown
	failedAt = failedAt.Add(-2 * time.Hour)
	setAssignProfileResponseUpdatedAt(serial, failedAt)
	profileAssignmentReqs = []profileAssignmentReq{}
	s.runIntegrationsSchedule()
	require.Empty(t, profileAssignmentReqs) // assign profile request will be made when the retry job is processed on the next worker run
	d = checkHostCooldown(serial, profUUID, fleet.DEPAssignProfileResponseFailed, &failedAt, nil)
	require.NotZero(t, d.RetryJobID) // retry job created
	jobID = d.RetryJobID
	checkPendingMacOSSetupAssistantJob("hosts_cooldown", &team.ID, []string{serial}, jobID)

	// run the inregration schedule and expect success
	expectAssignProfileResponseFailed = ""
	profileAssignmentReqs = []profileAssignmentReq{}
	s.runIntegrationsSchedule()
	checkAssignProfileRequests(serial, nil)
	require.NotEqual(t, profUUID, profileAssignmentReqs[0].ProfileUUID) // retry job will use the current team profile instead
	profUUID = profileAssignmentReqs[0].ProfileUUID
	d = checkHostCooldown(serial, profUUID, fleet.DEPAssignProfileResponseSuccess, nil, expectNoJobID) // retry job cleared
	require.True(t, d.ResponseUpdatedAt.After(failedAt))
	checkNoJobsPending()
	// list hosts shows pending (because MDM detail query hasn't been reported) but dep profile
	// error has been cleared
	checkListHostDEPError(serial, "Pending", false)

	// ingest another device via DEP but the profile assignment is not accessible
	serial = uuid.NewString()
	devices = []godep.Device{
		{SerialNumber: serial, Model: "MacBook Pro", OS: "osx", OpType: "added"},
	}
	expectAssignProfileResponseNotAccessible = serial
	profileAssignmentReqs = []profileAssignmentReq{}
	s.runDEPSchedule()
	require.Len(t, profileAssignmentReqs, 2) // FIXME: When new device is added in ABM, we see two profile assign requests when device is not accessible: first during the "fetch" phase, then during the "sync" phase
	expectProfileUUID := ""
	for _, req := range profileAssignmentReqs {
		require.Len(t, req.Devices, 1)
		require.Equal(t, serial, req.Devices[0])
		if expectProfileUUID == "" {
			expectProfileUUID = req.ProfileUUID
		} else {
			require.Equal(t, expectProfileUUID, req.ProfileUUID)
		}
		d := checkHostCooldown(serial, req.ProfileUUID, fleet.DEPAssignProfileResponseNotAccessible, nil, expectNoJobID) // not accessible responses aren't retried
		require.NotZero(t, d.ResponseUpdatedAt)
		failedAt = d.ResponseUpdatedAt
	}
	// list hosts shows device pending and no dep profile error for not accessible responses
	checkListHostDEPError(serial, "Pending", false)

	// no retry job for not accessible responses even if cooldown expires
	failedAt = failedAt.Add(-2 * time.Hour)
	setAssignProfileResponseUpdatedAt(serial, failedAt)
	profileAssignmentReqs = []profileAssignmentReq{}
	s.runIntegrationsSchedule()
	require.Empty(t, profileAssignmentReqs)
	checkHostCooldown(serial, expectProfileUUID, fleet.DEPAssignProfileResponseNotAccessible, &failedAt, expectNoJobID) // no change
	checkNoJobsPending()

	expectAssignProfileResponseNotAccessible = ""

	// ingest new device via DEP but the profile assignment fails
	serial = uuid.NewString()
	devices = []godep.Device{
		{SerialNumber: serial, Model: "MacBook Pro", OS: "osx", OpType: "added"},
	}
	expectAssignProfileResponseThrottled = serial
	profileAssignmentReqs = []profileAssignmentReq{}
	s.runDEPSchedule()
	checkAssignProfileRequests(serial, nil)
	profUUID = profileAssignmentReqs[0].ProfileUUID
	d = checkHostCooldown(serial, profUUID, fleet.DEPAssignProfileResponseThrottled, nil, expectNoJobID)
	require.NotZero(t, d.ResponseUpdatedAt)
	failedAt = d.ResponseUpdatedAt
	checkNoJobsPending()
	h = checkListHostDEPError(serial, "Pending", true) // list hosts shows device pending and dep profile error

	// transfer to team, no profile assignment request is made during the cooldown period
	profileAssignmentReqs = []profileAssignmentReq{}
	s.Do("POST", "/api/v1/fleet/hosts/transfer",
		addHostsToTeamRequest{TeamID: &team.ID, HostIDs: []uint{h.ID}}, http.StatusOK)
	checkPendingMacOSSetupAssistantJob("hosts_transferred", &team.ID, []string{serial}, 0)
	s.runIntegrationsSchedule()
	require.Empty(t, profileAssignmentReqs)                                                                // screened by cooldown
	checkHostCooldown(serial, profUUID, fleet.DEPAssignProfileResponseThrottled, &failedAt, expectNoJobID) // no change
	checkNoJobsPending()

	// run the integrations schedule and expect no changes
	profileAssignmentReqs = []profileAssignmentReq{}
	s.runIntegrationsSchedule()
	require.Empty(t, profileAssignmentReqs)
	checkHostCooldown(serial, profUUID, fleet.DEPAssignProfileResponseThrottled, &failedAt, expectNoJobID) // no change
	checkNoJobsPending()

	// simulate expired cooldown
	failedAt = failedAt.Add(-25 * time.Hour)
	setAssignProfileResponseUpdatedAt(serial, failedAt)
	profileAssignmentReqs = []profileAssignmentReq{}
	s.runIntegrationsSchedule()
	require.Empty(t, profileAssignmentReqs) // assign profile request will be made when the retry job is processed on the next worker run
	d = checkHostCooldown(serial, profUUID, fleet.DEPAssignProfileResponseThrottled, &failedAt, nil)
	require.NotZero(t, d.RetryJobID) // retry job created
	jobID = d.RetryJobID
	checkPendingMacOSSetupAssistantJob("hosts_cooldown", &team.ID, []string{serial}, jobID)

	// run the inregration schedule and expect success
	expectAssignProfileResponseThrottled = ""
	profileAssignmentReqs = []profileAssignmentReq{}
	s.runIntegrationsSchedule()
	checkAssignProfileRequests(serial, nil)
	require.NotEqual(t, profUUID, profileAssignmentReqs[0].ProfileUUID) // retry job will use the current team profile instead
	profUUID = profileAssignmentReqs[0].ProfileUUID
	d = checkHostCooldown(serial, profUUID, fleet.DEPAssignProfileResponseSuccess, nil, expectNoJobID) // retry job cleared
	require.True(t, d.ResponseUpdatedAt.After(failedAt))
	checkNoJobsPending()
	// list hosts shows pending (because MDM detail query hasn't been reported) but dep profile
	// error has been cleared
	checkListHostDEPError(serial, "Pending", false)

	// Apple asks to wait 2 hours: the retry happens then, not after the fixed cooldown
	serial = uuid.NewString()
	devices = []godep.Device{
		{SerialNumber: serial, Model: "MacBook Pro", OS: "osx", OpType: "added"},
	}
	expectAssignProfileResponseThrottled = serial
	throttledRetryAfterSeconds = 7200
	profileAssignmentReqs = []profileAssignmentReq{}
	assignProfileProtocolVersions = nil
	s.runDEPSchedule()
	checkAssignProfileRequests(serial, nil)
	for _, v := range assignProfileProtocolVersions {
		require.Equal(t, "10", v)
	}
	profUUID = profileAssignmentReqs[0].ProfileUUID
	checkHostCooldown(serial, profUUID, fleet.DEPAssignProfileResponseThrottled, nil, expectNoJobID)
	h = checkListHostDEPError(serial, "Pending", true)
	var depAssignmentResp getHostDEPAssignmentResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/dep_assignment", h.ID), nil, http.StatusOK, &depAssignmentResp)
	require.NotNil(t, depAssignmentResp.HostDEPAssignment.ThrottledRetryAfter)
	require.WithinDuration(t, time.Now().Add(2*time.Hour), *depAssignmentResp.HostDEPAssignment.ThrottledRetryAfter, time.Minute)

	profileAssignmentReqs = []profileAssignmentReq{}
	s.runIntegrationsSchedule()
	require.Empty(t, profileAssignmentReqs)
	checkNoJobsPending()

	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE host_dep_assignments SET
			response_updated_at = DATE_SUB(response_updated_at, INTERVAL 121 MINUTE),
			throttled_retry_after = DATE_SUB(throttled_retry_after, INTERVAL 121 MINUTE)
			WHERE host_id = ?`, h.ID)
		return err
	})
	s.runIntegrationsSchedule()
	d = checkHostCooldown(serial, profUUID, fleet.DEPAssignProfileResponseThrottled, nil, nil)
	require.NotZero(t, d.RetryJobID)

	expectAssignProfileResponseThrottled = ""
	throttledRetryAfterSeconds = 0
	profileAssignmentReqs = []profileAssignmentReq{}
	s.runIntegrationsSchedule()
	checkAssignProfileRequests(serial, nil)
	checkHostCooldown(serial, profileAssignmentReqs[0].ProfileUUID, fleet.DEPAssignProfileResponseSuccess, nil, expectNoJobID)
	checkNoJobsPending()
	depAssignmentResp = getHostDEPAssignmentResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/dep_assignment", h.ID), nil, http.StatusOK, &depAssignmentResp)
	require.Nil(t, depAssignmentResp.HostDEPAssignment.ThrottledRetryAfter)

	// run with devices that already have valid and invalid profiles
	// assigned, we shouldn't re-assign the valid ones.
	devices = []godep.Device{
		{SerialNumber: uuid.NewString(), Model: "MacBook Pro", OS: "osx", OpType: "added", ProfileUUID: defaultProfileUUID},     // matches existing profile, but will be assigned since it is "added"
		{SerialNumber: uuid.NewString(), Model: "MacBook Mini", OS: "osx", OpType: "modified", ProfileUUID: defaultProfileUUID}, // matches existing profile
		{SerialNumber: uuid.NewString(), Model: "MacBook Pro", OS: "osx", OpType: "added", ProfileUUID: "bar"},                  // doesn't match an existing profile
		{SerialNumber: uuid.NewString(), Model: "MacBook Mini", OS: "osx", OpType: "modified", ProfileUUID: "foo"},              // doesn't match an existing profile
		{SerialNumber: addedSerial, Model: "MacBook Pro", OS: "osx", OpType: "added", ProfileUUID: defaultProfileUUID},          // matches existing profile, but will be assigned since it is "added"
		{SerialNumber: serial, Model: "MacBook Mini", OS: "osx", OpType: "modified", ProfileUUID: profUUID},                     // matches existing profile
	}
	profileAssignmentReqs = []profileAssignmentReq{}
	s.runDEPSchedule()
	require.NotEmpty(t, profileAssignmentReqs)
	require.Len(t, profileAssignmentReqs, 2)
	require.Len(t, profileAssignmentReqs[0].Devices, 1) // The first device response only returns the first device
	assert.ElementsMatch(t, []string{devices[0].SerialNumber}, profileAssignmentReqs[0].Devices)
	checkHostDEPAssignProfileResponses(profileAssignmentReqs[0].Devices, profileAssignmentReqs[0].ProfileUUID, fleet.DEPAssignProfileResponseSuccess)
	require.Len(t, profileAssignmentReqs[1].Devices, 4) // All of them
	assert.ElementsMatch(t, []string{devices[0].SerialNumber, devices[2].SerialNumber, devices[3].SerialNumber, devices[4].SerialNumber}, profileAssignmentReqs[1].Devices)
	checkHostDEPAssignProfileResponses(profileAssignmentReqs[1].Devices, profileAssignmentReqs[1].ProfileUUID, fleet.DEPAssignProfileResponseSuccess)

	// run with only a device that already has the right profile, no errors and no assignments
	devices = []godep.Device{
		{SerialNumber: uuid.NewString(), Model: "MacBook Pro", OS: "osx", OpType: "modified", ProfileUUID: defaultProfileUUID}, // matches existing profile
	}
	profileAssignmentReqs = []profileAssignmentReq{}
	s.runDEPSchedule()
	require.Empty(t, profileAssignmentReqs)

	// Last one with existing profile but profile has suddenly been removed, so will be assigned(see https://github.com/fleetdm/fleet/issues/39871)
	devices = append(devices, devices[0])
	// This will cause a base entry for the device then a modify entry where the profile gets removed which will trigger the update
	devices[0].OpDate = time.Now().Add(-1 * time.Hour)
	devices[1].OpDate = time.Now()
	devices[1].ProfileStatus = "removed"
	profileAssignmentReqs = []profileAssignmentReq{}
	s.runDEPSchedule()
	require.Len(t, profileAssignmentReqs, 1)
	require.Len(t, profileAssignmentReqs[0].Devices, 1)
	assert.ElementsMatch(t, []string{devices[0].SerialNumber}, profileAssignmentReqs[0].Devices)
	checkHostDEPAssignProfileResponses(profileAssignmentReqs[0].Devices, profileAssignmentReqs[0].ProfileUUID, fleet.DEPAssignProfileResponseSuccess)
}

func (s *integrationMDMTestSuite) TestDEPProfileAssignmentWithMultipleABMs() {
	t := s.T()

	ctx := context.Background()
	type hostDEPRow struct {
		HostID                uint      `db:"host_id"`
		ProfileUUID           string    `db:"profile_uuid"`
		AssignProfileResponse string    `db:"assign_profile_response"`
		ResponseUpdatedAt     time.Time `db:"response_updated_at"`
		RetryJobID            uint      `db:"retry_job_id"`
	}
	checkHostDEPAssignProfileResponses := func(deviceSerials []string, expectedProfileUUID string,
		expectedStatus fleet.DEPAssignProfileResponseStatus,
	) map[string]hostDEPRow {
		bySerial := make(map[string]hostDEPRow, len(deviceSerials))
		for _, deviceSerial := range deviceSerials {
			mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
				var dest hostDEPRow
				err := sqlx.GetContext(ctx, q, &dest,
					"SELECT host_id, assign_profile_response, profile_uuid, response_updated_at, retry_job_id FROM host_dep_assignments WHERE profile_uuid = ? AND host_id = (SELECT id FROM hosts WHERE hardware_serial = ?)",
					expectedProfileUUID, deviceSerial)
				require.NoError(t, err)
				require.Equal(t, string(expectedStatus), dest.AssignProfileResponse)
				bySerial[deviceSerial] = dest
				return nil
			})
		}
		return bySerial
	}

	devices := []godep.Device{
		{SerialNumber: uuid.New().String(), Model: "MacBook Pro M1", OS: "osx", OpType: "added", OpDate: time.Now()},
		{SerialNumber: uuid.New().String(), Model: "MacBook Mini M1", OS: "osx", OpType: "added", OpDate: time.Now()},
	}
	defaultOrgDevices := []godep.Device{
		{SerialNumber: uuid.New().String(), Model: "MacBook Mini M2", OS: "osx", OpType: "added", OpDate: time.Now()},
		{SerialNumber: uuid.New().String(), Model: "MacBook Pro M2", OS: "osx", OpType: "added", OpDate: time.Now()},
	}

	// set release device manually to true so there is no job enqueued at a later
	// time to release the device (this is not what this test is about)
	s.Do("PATCH", "/api/latest/fleet/setup_experience", json.RawMessage(jsonMustMarshal(t, map[string]any{
		"apple_enable_release_device_manually": true,
	})), http.StatusNoContent)

	// set up multiple ABM tokens with different org names
	defaultOrgName := "default_" + t.Name()
	s.enableABM(defaultOrgName)
	tmOrgName := t.Name()
	s.enableABM(tmOrgName)

	// create a new team
	tm, err := s.ds.NewTeam(context.Background(), &fleet.Team{
		Name:        tmOrgName,
		Description: "desc",
	})
	require.NoError(t, err)
	// set the default bm assignment for that token to that team
	acResp := appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(fmt.Sprintf(`{
		"mdm": {
			"apple_business": [{
			  "organization_name": %q,
			  "macos_fleet": %q,
			  "ios_fleet": %q,
			  "ipados_fleet": %q,
			  "tvos_fleet": %q,
			  "byod_fleet": %q
			}]
		}
	}`, tmOrgName, tm.Name, tm.Name, tm.Name, tm.Name, tm.Name)), http.StatusOK, &acResp)
	t.Cleanup(func() {
		s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
			"mdm": {
				"apple_business": []
			}
		}`), http.StatusOK, &acResp)
	})
	tmProf := `{"profile_name": "Team Profile"}`
	var createResp createMDMAppleSetupAssistantResponse
	s.DoJSON("POST", "/api/latest/fleet/enrollment_profiles/automatic", createMDMAppleSetupAssistantRequest{
		TeamID:            &tm.ID,
		Name:              tmOrgName,
		EnrollmentProfile: json.RawMessage(tmProf),
	}, http.StatusOK, &createResp)
	assert.Equal(t, tm.ID, *createResp.TeamID)

	var teamProfileUUIDs []string
	var defaultProfileUUIDs []string
	s.mockDEPResponse(t.Name(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		encoder := json.NewEncoder(w)
		switch r.URL.Path {
		case "/session":
			err := encoder.Encode(map[string]string{"auth_session_token": "xyz"})
			require.NoError(t, err)
		case "/profile":
			profileUUID := uuid.NewString()
			teamProfileUUIDs = append(teamProfileUUIDs, profileUUID)
			err := encoder.Encode(godep.ProfileResponse{ProfileUUID: profileUUID})
			require.NoError(t, err)
		case "/server/devices":
			// This endpoint  is used to get an initial list of
			// devices, return a single device
			err := encoder.Encode(godep.DeviceResponse{Devices: devices[:1]})
			require.NoError(t, err)
		case "/devices/sync":
			// This endpoint is polled over time to sync devices from
			// ABM, send a repeated serial and a new one
			err := encoder.Encode(godep.DeviceResponse{Devices: devices, Cursor: "foo"})
			require.NoError(t, err)
		case "/profile/devices":
			b, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			var prof profileAssignmentReq
			require.NoError(t, json.Unmarshal(b, &prof))
			var resp godep.ProfileResponse
			resp.ProfileUUID = prof.ProfileUUID
			assert.Contains(t, teamProfileUUIDs, resp.ProfileUUID)
			resp.Devices = make(map[string]string, len(prof.Devices))
			for _, device := range prof.Devices {
				resp.Devices[device] = string(fleet.DEPAssignProfileResponseSuccess)
			}
			err = encoder.Encode(resp)
			require.NoError(t, err)
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))

	s.mockDEPResponse(defaultOrgName, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		encoder := json.NewEncoder(w)
		switch r.URL.Path {
		case "/session":
			err := encoder.Encode(map[string]string{"auth_session_token": "xyz"})
			require.NoError(t, err)
		case "/profile":
			profileUUID := uuid.NewString()
			defaultProfileUUIDs = append(defaultProfileUUIDs, profileUUID)
			err := encoder.Encode(godep.ProfileResponse{ProfileUUID: profileUUID})
			require.NoError(t, err)
		case "/server/devices":
			// This endpoint  is used to get an initial list of
			// devices, return a single device
			err := encoder.Encode(godep.DeviceResponse{Devices: defaultOrgDevices[:1]})
			require.NoError(t, err)
		case "/devices/sync":
			// This endpoint is polled over time to sync devices from
			// ABM, send a repeated serial and a new one
			err := encoder.Encode(godep.DeviceResponse{Devices: defaultOrgDevices, Cursor: "foo"})
			require.NoError(t, err)
		case "/profile/devices":
			b, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			var prof profileAssignmentReq
			require.NoError(t, json.Unmarshal(b, &prof))
			var resp godep.ProfileResponse
			resp.ProfileUUID = prof.ProfileUUID
			assert.Contains(t, defaultProfileUUIDs, resp.ProfileUUID)
			resp.Devices = make(map[string]string, len(prof.Devices))
			for _, device := range prof.Devices {
				resp.Devices[device] = string(fleet.DEPAssignProfileResponseSuccess)
			}
			err = encoder.Encode(resp)
			require.NoError(t, err)
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))

	// query all hosts
	listHostsRes := listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listHostsRes)
	require.Empty(t, listHostsRes.Hosts)

	// trigger a profile sync
	s.runDEPSchedule()

	// all hosts should be returned from the hosts endpoint
	listHostsRes = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listHostsRes)
	numHosts := len(devices) + len(defaultOrgDevices)
	assert.Len(t, listHostsRes.Hosts, numHosts)
	defaultSerials := []string{defaultOrgDevices[0].SerialNumber, defaultOrgDevices[1].SerialNumber}
	teamSerials := []string{devices[0].SerialNumber, devices[1].SerialNumber}
	for _, host := range listHostsRes.Hosts {
		switch {
		case slices.Contains(defaultSerials, host.HardwareSerial):
			assert.Nil(t, host.TeamID)
		case slices.Contains(teamSerials, host.HardwareSerial):
			assert.NotNil(t, host.TeamID)
		default:
			t.Errorf("unexpected host serial %s", host.HardwareSerial)
		}
	}
	require.GreaterOrEqual(t, len(defaultProfileUUIDs), 1)
	require.Len(t, teamProfileUUIDs, 2)
	checkHostDEPAssignProfileResponses(defaultSerials, defaultProfileUUIDs[len(defaultProfileUUIDs)-1],
		fleet.DEPAssignProfileResponseSuccess)
	checkHostDEPAssignProfileResponses(teamSerials, teamProfileUUIDs[len(teamProfileUUIDs)-1], fleet.DEPAssignProfileResponseSuccess)

	// Delete the devices in one org, and add them to the other (x2)
	devices = []godep.Device{
		{SerialNumber: devices[0].SerialNumber, Model: "MacBook Pro M1", OS: "osx", OpType: "added", OpDate: time.Now()},
		{SerialNumber: devices[1].SerialNumber, Model: "MacBook Mini M1", OS: "osx", OpType: "deleted", OpDate: time.Now()},
		{
			SerialNumber: defaultOrgDevices[1].SerialNumber, Model: "MacBook Pro M2", OS: "osx", OpType: "added",
			OpDate: time.Now().Add(time.Microsecond),
		},
	}
	defaultOrgDevices = []godep.Device{
		{SerialNumber: defaultOrgDevices[0].SerialNumber, Model: "MacBook Mini M2", OS: "osx", OpType: "added", OpDate: time.Now()},
		{SerialNumber: defaultOrgDevices[1].SerialNumber, Model: "MacBook Pro M2", OS: "osx", OpType: "deleted", OpDate: time.Now()},
		{
			SerialNumber: devices[1].SerialNumber, Model: "MacBook Mini M1", OS: "osx", OpType: "added",
			OpDate: time.Now().Add(time.Microsecond),
		},
	}

	// trigger a profile sync
	s.runDEPSchedule()

	// all hosts should be returned from the hosts endpoint; the 2 deleted and re-added hosts should switch teams and profiles
	listHostsRes = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listHostsRes)
	assert.Len(t, listHostsRes.Hosts, numHosts)
	defaultSerials = []string{defaultOrgDevices[0].SerialNumber, defaultOrgDevices[2].SerialNumber}
	teamSerials = []string{devices[0].SerialNumber, devices[2].SerialNumber}
	for _, host := range listHostsRes.Hosts {
		switch {
		case slices.Contains(defaultSerials, host.HardwareSerial):
			assert.Nil(t, host.TeamID)
		case slices.Contains(teamSerials, host.HardwareSerial):
			assert.NotNil(t, host.TeamID)
		default:
			t.Errorf("unexpected host serial %s", host.HardwareSerial)
		}
	}
	checkHostDEPAssignProfileResponses(defaultSerials, defaultProfileUUIDs[len(defaultProfileUUIDs)-1],
		fleet.DEPAssignProfileResponseSuccess)
	checkHostDEPAssignProfileResponses(teamSerials, teamProfileUUIDs[len(teamProfileUUIDs)-1], fleet.DEPAssignProfileResponseSuccess)

	// Delete the devices
	devices = []godep.Device{
		{SerialNumber: devices[0].SerialNumber, Model: "MacBook Pro M1", OS: "osx", OpType: "modified", OpDate: time.Now()},
		{
			SerialNumber: devices[2].SerialNumber, Model: "MacBook Pro M2", OS: "osx", OpType: "deleted",
			OpDate: time.Now().Add(time.Microsecond),
		},
	}
	defaultOrgDevices = []godep.Device{
		{SerialNumber: defaultOrgDevices[0].SerialNumber, Model: "MacBook Mini M2", OS: "osx", OpType: "modified", OpDate: time.Now()},
		{
			SerialNumber: defaultOrgDevices[2].SerialNumber, Model: "MacBook Mini M1", OS: "osx", OpType: "deleted",
			OpDate: time.Now().Add(time.Microsecond),
		},
	}

	// trigger a profile sync
	s.runDEPSchedule()

	// 2 hosts should be gone
	listHostsRes = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listHostsRes)
	assert.Len(t, listHostsRes.Hosts, numHosts-2)
	defaultSerials = []string{defaultOrgDevices[0].SerialNumber}
	teamSerials = []string{devices[0].SerialNumber}
	for _, host := range listHostsRes.Hosts {
		switch {
		case slices.Contains(defaultSerials, host.HardwareSerial):
			assert.Nil(t, host.TeamID)
		case slices.Contains(teamSerials, host.HardwareSerial):
			assert.NotNil(t, host.TeamID)
		default:
			t.Errorf("unexpected host serial %s", host.HardwareSerial)
		}
	}
	checkHostDEPAssignProfileResponses(defaultSerials, defaultProfileUUIDs[len(defaultProfileUUIDs)-1],
		fleet.DEPAssignProfileResponseSuccess)
	checkHostDEPAssignProfileResponses(teamSerials, teamProfileUUIDs[len(teamProfileUUIDs)-1], fleet.DEPAssignProfileResponseSuccess)
}

func (s *integrationMDMTestSuite) TestReenrollingADEDeviceAfterRemovingItFromABM() {
	t := s.T()
	s.enableABM(t.Name())
	ctx := context.Background()

	checkPostEnrollmentCommands := func(mdmDevice *mdmtest.TestAppleMDMClient, shouldReceive bool) {
		// run the worker to process the DEP enroll request
		s.awaitRunAppleMDMWorkerSchedule()
		s.runWorker()
		// run the worker to assign configuration profiles
		s.awaitTriggerProfileSchedule(t)

		var fleetdCmd, installProfileCmd *micromdm.CommandPayload
		cmd, err := mdmDevice.Idle()
		require.NoError(t, err)
		for cmd != nil {
			if cmd.Command.RequestType == "DeclarativeManagement" {
				cmd, err = mdmDevice.Acknowledge(cmd.CommandUUID)
				require.NoError(t, err)
				continue
			}

			var fullCmd micromdm.CommandPayload
			require.NoError(t, plist.Unmarshal(cmd.Raw, &fullCmd))
			if fullCmd.Command.RequestType == "InstallEnterpriseApplication" &&
				fullCmd.Command.InstallEnterpriseApplication.ManifestURL != nil &&
				strings.Contains(*fullCmd.Command.InstallEnterpriseApplication.ManifestURL, fleetdbase.GetPKGManifestURL()) {
				fleetdCmd = &fullCmd
			} else if cmd.Command.RequestType == "InstallProfile" {
				installProfileCmd = &fullCmd
			}
			cmd, err = mdmDevice.Acknowledge(cmd.CommandUUID)
			require.NoError(t, err)
		}

		if shouldReceive {
			// received request to install fleetd
			require.NotNil(t, fleetdCmd, "host didn't get a command to install fleetd")
			require.NotNil(t, fleetdCmd.Command, "host didn't get a command to install fleetd")

			// received request to install the global configuration profile
			require.NotNil(t, installProfileCmd, "host didn't get a command to install profiles")
			require.NotNil(t, installProfileCmd.Command, "host didn't get a command to install profiles")
		} else {
			require.Nil(t, fleetdCmd, "host got a command to install fleetd")
			require.Nil(t, installProfileCmd, "host got a command to install profiles")
		}
	}

	devices := []godep.Device{
		{SerialNumber: uuid.New().String(), Model: "MacBook Pro", OS: "osx", OpType: "added"},
	}

	profileAssignmentReqs := []profileAssignmentReq{}

	type hostDEPRow struct {
		HostID                uint       `db:"host_id"`
		ProfileUUID           string     `db:"profile_uuid"`
		AssignProfileResponse string     `db:"assign_profile_response"`
		ResponseUpdatedAt     time.Time  `db:"response_updated_at"`
		RetryJobID            uint       `db:"retry_job_id"`
		DeletedAt             *time.Time `db:"deleted_at"`
	}
	checkHostDEPAssignProfileResponses := func(deviceSerials []string, expectedProfileUUID string, expectedStatus fleet.DEPAssignProfileResponseStatus) map[string]hostDEPRow {
		bySerial := make(map[string]hostDEPRow, len(deviceSerials))
		for _, deviceSerial := range deviceSerials {
			mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
				var dest hostDEPRow
				err := sqlx.GetContext(ctx, q, &dest, "SELECT host_id, assign_profile_response, profile_uuid, response_updated_at, retry_job_id, deleted_at FROM host_dep_assignments WHERE profile_uuid = ? AND host_id = (SELECT id FROM hosts WHERE hardware_serial = ?)", expectedProfileUUID, deviceSerial)
				require.NoError(t, err)
				require.Equal(t, string(expectedStatus), dest.AssignProfileResponse)
				bySerial[deviceSerial] = dest
				return nil
			})
		}
		return bySerial
	}

	s.mockDEPResponse(t.Name(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		encoder := json.NewEncoder(w)
		switch r.URL.Path {
		case "/session":
			err := encoder.Encode(map[string]string{"auth_session_token": "xyz"})
			require.NoError(t, err)
		case "/profile":
			err := encoder.Encode(godep.ProfileResponse{ProfileUUID: uuid.New().String()})
			require.NoError(t, err)
		case "/server/devices":
			// This endpoint  is used to get an initial list of
			// devices, return a single device
			err := encoder.Encode(godep.DeviceResponse{Devices: devices[:1]})
			require.NoError(t, err)
		case "/devices/sync":
			// This endpoint is polled over time to sync devices from
			// ABM, send a repeated serial and a new one
			err := encoder.Encode(godep.DeviceResponse{Devices: devices, Cursor: "foo"})
			require.NoError(t, err)
		case "/profile/devices":
			b, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			var prof profileAssignmentReq
			require.NoError(t, json.Unmarshal(b, &prof))
			profileAssignmentReqs = append(profileAssignmentReqs, prof)
			var resp godep.ProfileResponse
			resp.ProfileUUID = prof.ProfileUUID
			resp.Devices = make(map[string]string, len(prof.Devices))
			for _, device := range prof.Devices {
				resp.Devices[device] = string(fleet.DEPAssignProfileResponseSuccess)
			}
			err = encoder.Encode(resp)
			require.NoError(t, err)
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))

	s.pushProvider.PushFunc = func(_ context.Context, pushes []*mdm.Push) (map[string]*push.Response, error) {
		return map[string]*push.Response{}, nil
	}

	// the device must be known from ABM before it may enroll via ADE
	s.runDEPSchedule()

	// Enroll the host via ADE
	depURLToken := loadEnrollmentProfileDEPToken(t, s.ds)
	mdmDevice := mdmtest.NewTestMDMClientAppleDEP(s.server.URL, depURLToken)
	mdmDevice.SerialNumber = devices[0].SerialNumber
	err := mdmDevice.Enroll()
	require.NoError(t, err)

	// Ensure fleet profiles
	s.awaitTriggerProfileSchedule(t)
	s.awaitRunAppleMDMWorkerSchedule()

	// Simulate an osquery enrollment too
	// set an enroll secret
	var applyResp applyEnrollSecretSpecResponse
	s.DoJSON("POST", "/api/latest/fleet/spec/enroll_secret", applyEnrollSecretSpecRequest{
		Spec: &fleet.EnrollSecretSpec{
			Secrets: []*fleet.EnrollSecret{{Secret: t.Name()}},
		},
	}, http.StatusOK, &applyResp)

	// simulate a matching host enrolling via osquery
	j, err := json.Marshal(&contract.EnrollOsqueryAgentRequest{
		EnrollSecret:   t.Name(),
		HostIdentifier: mdmDevice.UUID,
	})
	require.NoError(t, err)
	var enrollResp contract.EnrollOsqueryAgentResponse
	hres := s.DoRawNoAuth("POST", "/api/osquery/enroll", j, http.StatusOK)
	defer hres.Body.Close()
	require.NoError(t, json.NewDecoder(hres.Body).Decode(&enrollResp))
	require.NotEmpty(t, enrollResp.NodeKey)

	listHostsRes := listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listHostsRes)
	require.Len(t, listHostsRes.Hosts, 1)
	h := listHostsRes.Hosts[0]

	s.runDEPSchedule()

	// make sure the host gets post enrollment requests
	checkPostEnrollmentCommands(mdmDevice, true)

	var hostResp getHostResponse
	s.DoJSON("GET", fmt.Sprintf("/api/v1/fleet/hosts/%d", h.ID), getHostRequest{}, http.StatusOK, &hostResp)
	// 1 profile with fleetd configuration + 1 root CA config
	require.Len(t, *hostResp.Host.MDM.Profiles, 2)

	// Turn MDM off in the host
	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d/mdm", h.ID), nil, http.StatusNoContent)

	// profiles are removed and the host is no longer enrolled
	hostResp = getHostResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/v1/fleet/hosts/%d", h.ID), getHostRequest{}, http.StatusOK, &hostResp)
	require.Nil(t, hostResp.Host.MDM.Profiles)
	require.Equal(t, "", hostResp.Host.MDM.Name)

	err = mdmDevice.Checkout()
	require.NoError(t, err)

	// Simulate the device getting unassigned from Fleet in ABM
	devices = []godep.Device{
		{SerialNumber: mdmDevice.SerialNumber, Model: "MacBook Pro", OS: "osx", OpType: "deleted", OpDate: time.Now()},
	}

	s.runDEPSchedule()

	a := checkHostDEPAssignProfileResponses([]string{mdmDevice.SerialNumber}, profileAssignmentReqs[0].ProfileUUID, fleet.DEPAssignProfileResponseSuccess)
	require.NotZero(t, a[mdmDevice.SerialNumber].DeletedAt)

	// Now we add the device back into ABM
	profileAssignmentReqs = []profileAssignmentReq{}

	devices = []godep.Device{
		// In https://github.com/fleetdm/fleet/issues/23200, we saw a profileUUID being sent back on
		// the godep.Device in the response from ABM. We're not 100% sure why, but the fact that
		// this field is set was the source of the bug, which is why we're including it here.
		{SerialNumber: mdmDevice.SerialNumber, Model: "MacBook Pro", OS: "osx", OpType: "added", OpDate: time.Now(), ProfileUUID: a[mdmDevice.SerialNumber].ProfileUUID},
	}

	s.runDEPSchedule()

	a = checkHostDEPAssignProfileResponses([]string{mdmDevice.SerialNumber}, profileAssignmentReqs[0].ProfileUUID, fleet.DEPAssignProfileResponseSuccess)
	require.Nil(t, a[mdmDevice.SerialNumber].DeletedAt)

	err = mdmDevice.Enroll()
	require.NoError(t, err)

	// make sure the host gets post enrollment requests
	checkPostEnrollmentCommands(mdmDevice, true)
}

func (s *integrationMDMTestSuite) TestEnforceMiniumOSVersion() {
	t := s.T()
	// machine info blobs in this test are signed with a throwaway cert, not an
	// Apple device identity
	apple_mdm.SetMachineInfoVerificationForTest(t, false)
	s.enableABM(t.Name())

	latestMacOSVersion := "14.6.1" // this is the latest version in our test data (see ../mdm/apple/gdmf/testdata/gdmf.json)
	deadline := "2023-12-31"
	scepURL := s.server.URL + "/mdm/apple/scep"
	mdmURL := s.server.URL + "/mdm/apple/mdm"

	// for our tests, we'll crete two devices: devices[0] will be enrolled with no team and
	// devices[1] will be enrolled with a team (created later in this test)
	devices := []godep.Device{
		{SerialNumber: uuid.New().String(), Model: "MacBookPro16,1", OS: "osx", OpType: "added"},
		{SerialNumber: uuid.New().String(), Model: "MacBookPro16,1", OS: "osx", OpType: "added"},
	}
	s.mockDEPResponse(t.Name(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		encoder := json.NewEncoder(w)
		switch r.URL.Path {
		case "/session":
			err := encoder.Encode(map[string]string{"auth_session_token": "xyz"})
			require.NoError(t, err)
		case "/profile":
			err := encoder.Encode(godep.ProfileResponse{ProfileUUID: uuid.New().String()})
			require.NoError(t, err)
		case "/server/devices":
			// This endpoint  is used to get an initial list of
			// devices, return a single device
			err := encoder.Encode(godep.DeviceResponse{Devices: devices})
			require.NoError(t, err)
		case "/devices/sync":
			// This endpoint is polled over time to sync devices from
			// ABM, send a repeated serial and a new one
			err := encoder.Encode(godep.DeviceResponse{Devices: devices, Cursor: "foo"})
			require.NoError(t, err)
		case "/profile/devices":
			b, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			var prof profileAssignmentReq
			require.NoError(t, json.Unmarshal(b, &prof))
			var resp godep.ProfileResponse
			resp.ProfileUUID = prof.ProfileUUID
			resp.Devices = make(map[string]string, len(prof.Devices))
			for _, device := range prof.Devices {
				resp.Devices[device] = string(fleet.DEPAssignProfileResponseSuccess)
			}
			err = encoder.Encode(resp)
			require.NoError(t, err)
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	s.runDEPSchedule()
	// The OS updates cron only pulls fresh assets from GDMF when the cached ones are missing or
	// older than 24h, so any assets seeded by an earlier test in this suite would make it skip the
	// fetch and leave us without the test data this test relies on.
	mysqltest.TruncateTables(t, s.ds, "apple_software_update_assets")
	s.runAppleOSUpdatesSchedule()

	// confirm that the devices were created
	listHostsRes := listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listHostsRes)
	require.Len(t, listHostsRes.Hosts, 2)
	bySerial := make(map[string]*fleet.Host, len(devices))
	for _, h := range listHostsRes.Hosts {
		bySerial[h.HardwareSerial] = h.Host
	}

	// create a team and add the second device to it
	teamHost := bySerial[devices[1].SerialNumber]
	require.NotNil(t, teamHost)
	team := &fleet.Team{
		Name:        t.Name() + "team1",
		Description: "desc team1",
	}
	var createTeamResp teamResponse
	s.DoJSON("POST", "/api/latest/fleet/fleets", team, http.StatusOK, &createTeamResp)
	require.NotZero(t, createTeamResp.Team.ID)
	team = createTeamResp.Team
	require.NoError(t, s.ds.AddHostsToTeam(context.Background(), fleet.NewAddHostsToTeamParams(&team.ID, []uint{teamHost.ID})))

	// this helper function calls the /enroll endpoint with the supplied machineInfo (from the test
	// case) and checks for the expected response
	checkMDMEnrollEndpoint := func(t *testing.T, machineInfo *fleet.MDMAppleMachineInfo, expectEnrollInfo *mdmtest.AppleEnrollInfo, expectSoftwareUpdate *fleet.MDMAppleSoftwareUpdateRequiredDetails, expectErr string, ssoDisabled bool) error {
		var di string
		if machineInfo != nil {
			encoded, err := mdmtest.EncodeDeviceInfo(*machineInfo)
			require.NoError(t, err)
			di = encoded
		}

		path := s.server.URL + apple_mdm.EnrollPath + "?token=" + loadEnrollmentProfileDEPToken(t, s.ds)
		if !ssoDisabled && di != "" {
			// if SSO is enabled, we expect the deviceinfo in the URL
			path += "&deviceinfo=" + di
		}

		request, err := http.NewRequest("GET", path, nil)
		if err != nil {
			return fmt.Errorf("create request: %w", err)
		}

		if ssoDisabled && di != "" {
			// if SSO is disabled, we expect the deviceinfo in the header
			request.Header.Set("x-apple-aspen-deviceinfo", di)
		}

		// nolint:gosec // this client is used for testing only
		cc := fleethttp.NewClient(fleethttp.WithTLSClientConfig(&tls.Config{
			InsecureSkipVerify: true,
		}))
		response, err := cc.Do(request)
		if err != nil {
			return fmt.Errorf("send request: %w", err)
		}
		defer response.Body.Close()

		if expectErr != "" {
			assert.Equal(t, http.StatusBadRequest, response.StatusCode)
			body, err := io.ReadAll(response.Body)
			if err != nil {
				return fmt.Errorf("read body: %w", err)
			}
			require.Contains(t, string(body), expectErr)

			return nil
		}

		switch {
		case expectEnrollInfo != nil:
			require.Equal(t, http.StatusOK, response.StatusCode)
			body, err := io.ReadAll(response.Body)
			if err != nil {
				return fmt.Errorf("read body: %w", err)
			}
			rawProfile := body
			if !bytes.HasPrefix(rawProfile, []byte("<?xml")) {
				p7, err := pkcs7.Parse(body)
				if err != nil {
					return fmt.Errorf("enrollment profile is not XML nor PKCS7 parseable: %w", err)
				}
				err = p7.Verify()
				if err != nil {
					return err
				}
				rawProfile = p7.Content
			}
			enrollInfo, err := mdmtest.ParseEnrollmentProfile(rawProfile)
			if err != nil {
				return fmt.Errorf("parse enrollment profile: %w", err)
			}
			require.NotNil(t, enrollInfo)
			// the challenge is minted per device, so only check that one was issued
			require.NotEmpty(t, enrollInfo.SCEPChallenge)
			enrollInfo.SCEPChallenge = ""
			require.Equal(t, expectEnrollInfo, enrollInfo)

			return nil

		case expectSoftwareUpdate != nil:
			require.Equal(t, http.StatusForbidden, response.StatusCode)
			body, err := io.ReadAll(response.Body)
			if err != nil {
				return fmt.Errorf("read body: %w", err)
			}
			var sur fleet.MDMAppleSoftwareUpdateRequired
			require.NoError(t, json.Unmarshal(body, &sur))
			require.NotNil(t, sur)
			require.Equal(t, fleet.MDMAppleSoftwareUpdateRequiredCode, sur.Code)
			require.Equal(t, *expectSoftwareUpdate, sur.Details)

			return nil

		case machineInfo == nil:
			// we always expect a 400 error from this endpoint if deviceinfo is missing, at this
			// stage it should either be in the URL (if SSO is enabled) or in the header
			// (if SSO is disabled)
			require.Equal(t, http.StatusBadRequest, response.StatusCode)
			body, err := io.ReadAll(response.Body)
			if err != nil {
				return fmt.Errorf("read body: %w", err)
			}
			require.Contains(t, string(body), "missing deviceinfo")
			return nil

		default:
			return fmt.Errorf("request error: %d, %s", response.StatusCode, response.Status)
		}
	}

	// this helper function calls the /mdm/sso endpoint with the supplied machineInfo (from the test
	// case) and checks for the expected response
	checkMDMSSOEndpoint := func(t *testing.T, machineInfo *fleet.MDMAppleMachineInfo, expectSoftwareUpdate *fleet.MDMAppleSoftwareUpdateRequiredDetails, expectErr string) error {
		request, err := http.NewRequest("GET", s.server.URL+"/mdm/sso", nil)
		if err != nil {
			return fmt.Errorf("create request: %w", err)
		}
		if machineInfo != nil {
			di, err := mdmtest.EncodeDeviceInfo(*machineInfo)
			require.NoError(t, err)
			request.Header.Set("x-apple-aspen-deviceinfo", di)
		}

		// nolint:gosec // this client is used for testing only
		cc := fleethttp.NewClient(fleethttp.WithTLSClientConfig(&tls.Config{
			InsecureSkipVerify: true,
		}))
		response, err := cc.Do(request)
		if err != nil {
			return fmt.Errorf("send request: %w", err)
		}
		defer response.Body.Close()

		if expectErr != "" {
			assert.Equal(t, http.StatusBadRequest, response.StatusCode)
			body, err := io.ReadAll(response.Body)
			if err != nil {
				return fmt.Errorf("read body: %w", err)
			}
			assert.Contains(t, string(body), expectErr)

			return nil
		}

		switch {
		case expectSoftwareUpdate != nil:
			require.Equal(t, http.StatusForbidden, response.StatusCode)
			body, err := io.ReadAll(response.Body)
			if err != nil {
				return fmt.Errorf("read body: %w", err)
			}
			var sur fleet.MDMAppleSoftwareUpdateRequired
			require.NoError(t, json.Unmarshal(body, &sur))
			require.NotNil(t, sur)
			require.Equal(t, fleet.MDMAppleSoftwareUpdateRequiredCode, sur.Code)
			require.Equal(t, *expectSoftwareUpdate, sur.Details)

			return nil

		case machineInfo == nil:
			// if deviceinfo is missing, the request still procceds to the frontend sso app, but
			// it will will eventually fail when the frontend attempts the sso callback without the
			// required deviceinfo
			require.Equal(t, http.StatusOK, response.StatusCode)
			return nil

		case response.StatusCode == http.StatusOK:
			// this is the expected happy path based on the test server setup (note that the full
			// SSO callback flow is not being tested here, just the OS enforcement that is tied to
			// the `GET /mdm/sso` initial request)
			// https://github.com/fleetdm/fleet/blob/e62956924bbe041a1e75be2b0b7c6d1dd235a09d/server/service/testing_utils.go#L420-L421
			return nil

		default:
			return fmt.Errorf("request error: %d, %s", response.StatusCode, response.Status)
		}
	}

	// this helper function sets the minimum OS version for the team or no team
	setMinOSVersion := func(minVersion string, deadline string, teamID *uint) {
		raw := json.RawMessage(fmt.Sprintf(`{ "mdm": { "macos_updates": { "minimum_version": "%s", "deadline": "%s", "update_new_hosts": true } } }`, minVersion, deadline))
		if teamID == nil {
			acResp := appConfigResponse{}
			s.DoJSON("PATCH", "/api/latest/fleet/config", raw, http.StatusOK, &acResp)
			assert.NotNil(t, acResp.MDM.MacOSUpdates)
		} else {
			tcResp := teamResponse{}
			s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d", *teamID), raw, http.StatusOK, &tcResp)
		}
	}

	// this helper function sets the enable end user authentication for the team or no team
	setEnableEndUserAuth := func(enable bool, teamID *uint) {
		raw := json.RawMessage(fmt.Sprintf(`{ "mdm": { "setup_experience": { "enable_end_user_authentication": %v } } }`, enable))
		if teamID == nil {
			acResp := appConfigResponse{}
			s.DoJSON("PATCH", "/api/latest/fleet/config", raw, http.StatusOK, &acResp)
		} else {
			tcResp := teamResponse{}
			s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d", *teamID), raw, http.StatusOK, &tcResp)
		}
	}

	// configure idp settings
	acResp := appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
			"mdm": {
				"end_user_authentication": { "entity_id": "https://example.com", "idp_name": "example-idp", "metadata_url": "https://idp.example.com/metadata" }
			}
		}`), http.StatusOK, &acResp)

	t.Cleanup(func() {
		acResp := appConfigResponse{}
		s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
			"mdm": {
				"macos_updates": { "minimum_version": null, "deadline": null },
				"setup_experience": { "enable_end_user_authentication": false },
				"end_user_authentication": { "entity_id": "", "idp_name": "", "metadata_url": "", "metadata": "" }
			}
		}`), http.StatusOK, &acResp)
	})

	testCases := []struct {
		name           string
		machineInfo    *fleet.MDMAppleMachineInfo
		updateRequired *fleet.MDMAppleSoftwareUpdateRequiredDetails
		// err is reserved for future test cases; currently we aren't expecting errors with this endpoint
		// because product specs say to allow enrollment to proceed without software update so this
		// is here so we can be explicit about those expectations and allow for future test cases
		// that may need to check for errors
		err string
	}{
		{
			name: "device above latest",
			machineInfo: &fleet.MDMAppleMachineInfo{
				MDMCanRequestSoftwareUpdate: true,
				Product:                     "Mac15,7",
				OSVersion:                   "14.6.2",
				SupplementalBuildVersion:    "IRRELEVANT",
				SoftwareUpdateDeviceID:      "J516sAP",
			},
			updateRequired: nil,
		},
		{
			name: "device equal to latest",
			machineInfo: &fleet.MDMAppleMachineInfo{
				MDMCanRequestSoftwareUpdate: true,
				Product:                     "Mac15,7",
				OSVersion:                   latestMacOSVersion,
				SupplementalBuildVersion:    "IRRELEVANT",
				SoftwareUpdateDeviceID:      "J516sAP",
			},
			updateRequired: nil,
		},
		{
			name: "device below latest",
			machineInfo: &fleet.MDMAppleMachineInfo{
				MDMCanRequestSoftwareUpdate: true,
				Product:                     "Mac15,7",
				OSVersion:                   "14.4",
				SupplementalBuildVersion:    "IRRELEVANT",
				SoftwareUpdateDeviceID:      "J516sAP",
			},
			updateRequired: &fleet.MDMAppleSoftwareUpdateRequiredDetails{
				OSVersion: latestMacOSVersion,
			},
		},
		{
			name: "device below latest but MDM cannot request software update",
			machineInfo: &fleet.MDMAppleMachineInfo{
				MDMCanRequestSoftwareUpdate: false,
				Product:                     "Mac15,7",
				OSVersion:                   "14.4",
				SupplementalBuildVersion:    "IRRELEVANT",
				SoftwareUpdateDeviceID:      "J516sAP",
			},
			updateRequired: nil,
		},
		{
			name: "no match for software update device ID",
			machineInfo: &fleet.MDMAppleMachineInfo{
				MDMCanRequestSoftwareUpdate: true,
				Product:                     "Mac15,7",
				OSVersion:                   "14.4",
				SupplementalBuildVersion:    "IRRELEVANT",
				SoftwareUpdateDeviceID:      "INVALID",
			},
			updateRequired: nil,
			err:            "", // no error, allow enrollment to proceed without software update
		},
		{
			name:           "no machine info",
			machineInfo:    nil,
			updateRequired: nil,
		},
		{
			name: "cannot parse OS version",
			machineInfo: &fleet.MDMAppleMachineInfo{
				MDMCanRequestSoftwareUpdate: true,
				Product:                     "Mac15,7",
				OSVersion:                   "INVALID",
				SupplementalBuildVersion:    "IRRELEVANT",
				SoftwareUpdateDeviceID:      "J516sAP",
			},
			updateRequired: nil,
			err:            "", // no error, allow enrollment to proceed without software update
		},
	}

	t.Run("no team setting equal to latest", func(t *testing.T) {
		setMinOSVersion(latestMacOSVersion, deadline, nil)

		t.Run("sso disabled", func(t *testing.T) {
			for _, tc := range testCases {
				t.Run(tc.name, func(t *testing.T) {
					var mi *fleet.MDMAppleMachineInfo
					if tc.machineInfo != nil {
						miCopy := *tc.machineInfo
						mi = &miCopy
						mi.Serial = devices[0].SerialNumber
						mi.UDID = uuid.New().String()
					}
					var expectEnrollInfo *mdmtest.AppleEnrollInfo
					if mi != nil && tc.updateRequired == nil && tc.err == "" {
						expectEnrollInfo = &mdmtest.AppleEnrollInfo{
							SCEPURL:        scepURL,
							MDMURL:         mdmURL,
							SCEPSubjectOUs: []string{apple_mdm.FleetEnrollmentSubjectOU},
						}
					}
					require.NoError(t, checkMDMEnrollEndpoint(t, mi, expectEnrollInfo, tc.updateRequired, tc.err, true))
				})
			}
		})

		t.Run("sso enabled", func(t *testing.T) {
			setEnableEndUserAuth(true, nil)
			t.Cleanup(func() { setEnableEndUserAuth(false, nil) })

			for _, tc := range testCases {
				t.Run(tc.name, func(t *testing.T) {
					var mi *fleet.MDMAppleMachineInfo
					if tc.machineInfo != nil {
						miCopy := *tc.machineInfo
						mi = &miCopy
						mi.Serial = devices[0].SerialNumber
						mi.UDID = uuid.New().String()
					}
					require.NoError(t, checkMDMSSOEndpoint(t, mi, tc.updateRequired, tc.err))
				})
			}
		})
	})

	t.Run("team setting equal to latest", func(t *testing.T) {
		setMinOSVersion(latestMacOSVersion, deadline, &team.ID)

		t.Run("sso disabled", func(t *testing.T) {
			for _, tc := range testCases {
				t.Run(tc.name, func(t *testing.T) {
					var mi *fleet.MDMAppleMachineInfo
					if tc.machineInfo != nil {
						miCopy := *tc.machineInfo
						mi = &miCopy
						mi.Serial = devices[0].SerialNumber
						mi.UDID = uuid.New().String()
					}
					require.NoError(t, checkMDMSSOEndpoint(t, mi, tc.updateRequired, tc.err))

					var expectEnrollInfo *mdmtest.AppleEnrollInfo
					if mi != nil && tc.updateRequired == nil && tc.err == "" {
						expectEnrollInfo = &mdmtest.AppleEnrollInfo{
							SCEPURL:        s.server.URL + "/mdm/apple/scep",
							MDMURL:         s.server.URL + "/mdm/apple/mdm",
							SCEPSubjectOUs: []string{apple_mdm.FleetEnrollmentSubjectOU},
						}
					}

					require.NoError(t, checkMDMEnrollEndpoint(t, mi, expectEnrollInfo, tc.updateRequired, tc.err, true))
				})
			}
		})

		t.Run("sso enabled", func(t *testing.T) {
			setEnableEndUserAuth(true, &team.ID)
			t.Cleanup(func() { setEnableEndUserAuth(false, &team.ID) })

			for _, tc := range testCases {
				t.Run(tc.name, func(t *testing.T) {
					var mi *fleet.MDMAppleMachineInfo
					if tc.machineInfo != nil {
						miCopy := *tc.machineInfo
						mi = &miCopy
						mi.Serial = devices[0].SerialNumber
						mi.UDID = uuid.New().String()
					}
					require.NoError(t, checkMDMSSOEndpoint(t, mi, tc.updateRequired, tc.err))
				})
			}
		})
	})

	t.Run("authentication runs before the OS version check", func(t *testing.T) {
		// devices[0] is in no team, where the minimum version is set to latest,
		// so this machine info is below the minimum
		mi := &fleet.MDMAppleMachineInfo{
			MDMCanRequestSoftwareUpdate: true,
			Serial:                      devices[0].SerialNumber,
			UDID:                        uuid.New().String(),
			Product:                     "Mac15,7",
			OSVersion:                   "14.4",
			SupplementalBuildVersion:    "IRRELEVANT",
			SoftwareUpdateDeviceID:      "J516sAP",
		}
		di, err := mdmtest.EncodeDeviceInfo(*mi)
		require.NoError(t, err)

		t.Run("unknown token", func(t *testing.T) {
			res := s.DoRawWithHeaders("GET", apple_mdm.EnrollPath, nil, http.StatusForbidden,
				map[string]string{"x-apple-aspen-deviceinfo": di}, "token", "unknown-token")
			require.NoError(t, res.Body.Close())
		})

		t.Run("serial not DEP-assigned", func(t *testing.T) {
			unassigned := *mi
			unassigned.Serial = uuid.New().String()
			di, err := mdmtest.EncodeDeviceInfo(unassigned)
			require.NoError(t, err)
			res := s.DoRawWithHeaders("GET", apple_mdm.EnrollPath, nil, http.StatusForbidden,
				map[string]string{"x-apple-aspen-deviceinfo": di}, "token", loadEnrollmentProfileDEPToken(t, s.ds))
			require.NoError(t, res.Body.Close())
		})

		t.Run("authenticated request", func(t *testing.T) {
			require.NoError(t, checkMDMEnrollEndpoint(t, mi, nil, &fleet.MDMAppleSoftwareUpdateRequiredDetails{OSVersion: latestMacOSVersion}, "", true))
		})
	})
}

func (s *integrationMDMTestSuite) TestDeleteMultipleHostsPendingDEP() {
	t := s.T()
	ctx := context.Background()

	devices := []godep.Device{
		{SerialNumber: uuid.New().String(), Model: "MacBook Pro", OS: "osx", OpType: "added"},
		{SerialNumber: uuid.New().String(), Model: "MacBook Mini", OS: "osx", OpType: "added"},
		{SerialNumber: uuid.New().String(), Model: "MacBook Mini", OS: "osx", OpType: "added"},
		{SerialNumber: uuid.New().String(), Model: "MacBook Mini", OS: "osx", OpType: "added"},
	}
	profileAssignmentReqs := []profileAssignmentReq{}

	s.setSkipWorkerJobs(t)
	s.enableABM(t.Name())
	s.mockDEPResponse(t.Name(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		encoder := json.NewEncoder(w)
		switch r.URL.Path {
		case "/session":
			err := encoder.Encode(map[string]string{"auth_session_token": "xyz"})
			require.NoError(t, err)
		case "/profile":
			err := encoder.Encode(godep.ProfileResponse{ProfileUUID: uuid.New().String()})
			require.NoError(t, err)
		case "/server/devices":
			// This endpoint  is used to get an initial list of
			// devices, return a single device
			err := encoder.Encode(godep.DeviceResponse{Devices: devices[:1]})
			require.NoError(t, err)
		case "/devices/sync":
			// This endpoint is polled over time to sync devices from
			// ABM, send a repeated serial and a new one
			err := encoder.Encode(godep.DeviceResponse{Devices: devices, Cursor: "foo"})
			require.NoError(t, err)
		case "/profile/devices":
			b, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			var prof profileAssignmentReq
			require.NoError(t, json.Unmarshal(b, &prof))
			profileAssignmentReqs = append(profileAssignmentReqs, prof)
			var resp godep.ProfileResponse
			resp.ProfileUUID = prof.ProfileUUID
			resp.Devices = make(map[string]string, len(prof.Devices))
			for _, device := range prof.Devices {
				resp.Devices[device] = string(fleet.DEPAssignProfileResponseSuccess)
			}
			err = encoder.Encode(resp)
			require.NoError(t, err)
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))

	// query all hosts
	listHostsRes := listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listHostsRes)
	require.Empty(t, listHostsRes.Hosts) // no hosts yet

	// trigger a profile sync
	s.runDEPSchedule()

	// all devices should be returned from the hosts endpoint
	listHostsRes = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listHostsRes)
	require.Len(t, listHostsRes.Hosts, len(devices))

	bySerial := make(map[string]*fleet.HostResponse, len(devices))
	for _, host := range listHostsRes.Hosts {
		bySerial[host.HardwareSerial] = &host
	}

	for _, device := range devices {
		h, ok := bySerial[device.SerialNumber]
		require.True(t, ok)
		// entries for all hosts get created in the host_dep_assignments table
		hdep, err := s.ds.GetHostDEPAssignment(ctx, h.ID)
		require.NoError(t, err)
		require.NotNil(t, hdep)
		require.Nil(t, hdep.DeletedAt)
	}

	// to confirm that hosts actually get recreated, we'll manually set the hosts.created_at
	// time to 48 hours in the past (hopefully this interval is adequate avoid any flakiness in
	// timestamp comparisons)
	target := listHostsRes.Hosts[3]
	then := target.CreatedAt.Add(-48 * time.Hour)
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE hosts SET created_at = ? WHERE hardware_serial = ?`, then, target.HardwareSerial)
		return err
	})
	hostResp := getHostResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", target.ID), nil, http.StatusOK, &hostResp)
	require.Equal(t, then, hostResp.Host.CreatedAt)

	// delete all hosts
	deleteIds := []uint{}
	for _, host := range listHostsRes.Hosts {
		deleteIds = append(deleteIds, host.ID)
	}
	s.Do("POST", "/api/latest/fleet/hosts/delete", deleteHostsRequest{IDs: deleteIds}, http.StatusOK)

	// all devices should be restored as pending DEP hosts
	gotHosts := listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &gotHosts)
	require.Len(t, gotHosts.Hosts, len(listHostsRes.Hosts))
	for _, host := range gotHosts.Hosts {
		h, ok := bySerial[host.HardwareSerial]
		require.True(t, ok)
		require.Equal(t, h.ID, host.ID) // host restored with the same id

		if host.HardwareSerial == target.HardwareSerial {
			require.NotEqual(t, then, host.CreatedAt)
		}

	}
}

// Deleting a host while ABM is turned off must still mark its host_dep_assignments
// row as deleted, otherwise the row is left orphaned pointing at a host that no
// longer exists.
func (s *integrationMDMTestSuite) TestDeleteHostWithABMDisabledDeletesDEPAssignment() {
	t := s.T()
	ctx := t.Context()

	s.enableABM(t.Name())
	abmTok, err := s.ds.GetABMTokenByOrgName(ctx, t.Name())
	require.NoError(t, err)

	serial := mdmtest.RandSerialNumber()
	host, err := s.ds.NewHost(ctx, &fleet.Host{
		Hostname:        "dep-host-abm-off",
		HardwareSerial:  serial,
		UUID:            uuid.NewString(),
		Platform:        "darwin",
		OsqueryHostID:   new(uuid.NewString()),
		NodeKey:         new(uuid.NewString()),
		LastEnrolledAt:  time.Now(),
		DetailUpdatedAt: time.Now(),
	})
	require.NoError(t, err)
	require.NoError(t, s.ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*host}, abmTok.ID, nil))

	dep, err := s.ds.GetHostDEPAssignment(ctx, host.ID)
	require.NoError(t, err)
	require.Nil(t, dep.DeletedAt)

	// turn ABM off
	appCfg, err := s.ds.AppConfig(ctx)
	require.NoError(t, err)
	origCfg := appCfg.Copy()
	t.Cleanup(func() {
		require.NoError(t, s.ds.SaveAppConfig(context.Background(), origCfg))
	})
	appCfg.MDM.AppleBMEnabledAndConfigured = false
	require.NoError(t, s.ds.SaveAppConfig(ctx, appCfg))

	s.DoJSON("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d", host.ID), nil, http.StatusOK, &deleteHostResponse{})

	dep, err = s.ds.GetHostDEPAssignment(ctx, host.ID)
	require.NoError(t, err)
	require.NotNil(t, dep.DeletedAt)
}

// This test case covers the bug https://github.com/fleetdm/fleet/issues/26879
//
// It simulates an automation transferring a host to a team after MDM enrollment,
// then performs orbit and osquery enrollment for the host with an enroll secret
// that does NOT belong to the automation team. The host must remain a member of
// the team set by the automation — orbit/osquery re-enrollment must not change
// the team_id of an existing host.
func (s *integrationMDMTestSuite) TestStickyMDMTeamEnrollment() {
	t := s.T()
	ctx := t.Context()

	automationTeamSecret := "automation-team-enroll-secret" //nolint:gosec // G101: test value only
	differentTeamSecret := "different-team-enroll-secret"   //nolint:gosec // G101: test value only

	// Team the automation will transfer the host to after MDM enroll.
	automationTeam, err := s.ds.NewTeam(ctx, &fleet.Team{
		Name:    "automation team",
		Secrets: []*fleet.EnrollSecret{{Secret: automationTeamSecret}},
	})
	require.NoError(t, err)

	// A different team whose enroll secret will be used by orbit/osquery enroll.
	_, err = s.ds.NewTeam(ctx, &fleet.Team{
		Name:    "different team",
		Secrets: []*fleet.EnrollSecret{{Secret: differentTeamSecret}},
	})
	require.NoError(t, err)

	// MDM-enroll a new host. It lands in "no team".
	host, mdmDevice := createHostThenEnrollMDM(s.ds, s.server.URL, t)

	hostLite, err := s.ds.HostLiteByIdentifier(ctx, host.UUID)
	require.NoError(t, err)
	require.NotNil(t, hostLite)
	require.Nil(t, hostLite.TeamID)

	// Simulate the automation: transfer the host to the automation team.
	s.Do("POST", "/api/latest/fleet/hosts/transfer", &addHostsToTeamRequest{
		HostIDs: []uint{hostLite.ID},
		TeamID:  &automationTeam.ID,
	}, http.StatusOK)

	hostLite, err = s.ds.HostLiteByIdentifier(ctx, host.UUID)
	require.NoError(t, err)
	require.NotNil(t, hostLite.TeamID)
	require.Equal(t, automationTeam.ID, *hostLite.TeamID)

	// Orbit-enroll using a different team's secret. The host must remain in the automation team.
	var orbitResp enrollOrbitResponse
	s.DoJSON("POST", "/api/fleet/orbit/enroll", fleet.EnrollOrbitRequest{
		EnrollSecret:   differentTeamSecret,
		HardwareUUID:   host.UUID,
		HardwareSerial: mdmDevice.SerialNumber,
		Hostname:       host.Hostname,
		Platform:       host.Platform,
		PlatformLike:   host.PlatformLike,
		HardwareModel:  host.HardwareModel,
	}, http.StatusOK, &orbitResp)

	hostLite, err = s.ds.HostLiteByIdentifier(ctx, host.UUID)
	require.NoError(t, err)
	require.NotNil(t, hostLite.TeamID)
	require.Equal(t, automationTeam.ID, *hostLite.TeamID)

	// Osquery-enroll using a different team's secret. The host must remain in the automation team.
	var osqueryResp contract.EnrollOsqueryAgentResponse
	s.DoJSON("POST", "/api/osquery/enroll", contract.EnrollOsqueryAgentRequest{
		EnrollSecret:   differentTeamSecret,
		HostIdentifier: host.UUID,
		HostDetails: map[string]map[string]string{
			"osquery_info": {
				"instance_id": host.UUID,
			},
			"system_info": {
				"hardware_serial": mdmDevice.SerialNumber,
				"uuid":            host.UUID,
			},
		},
	}, http.StatusOK, &osqueryResp)

	hostLite, err = s.ds.HostLiteByIdentifier(ctx, host.UUID)
	require.NoError(t, err)
	require.NotNil(t, hostLite.TeamID)
	require.Equal(t, automationTeam.ID, *hostLite.TeamID)
}

// This test verifies the fix for https://github.com/fleetdm/fleet/issues/33815
func (s *integrationMDMTestSuite) TestSoftwareInventoryForADEMacOSAfterWipeAndReenroll() {
	t := s.T()
	s.enableABM(t.Name())
	s.setSkipWorkerJobs(t)
	ctx := t.Context()

	user, err := s.ds.UserByEmail(context.Background(), "admin1@example.com")
	require.NoError(t, err)

	devices := []godep.Device{
		{SerialNumber: uuid.New().String(), Model: "MacBook Pro", OS: "osx", OpType: "added"},
	}
	profileAssignmentReqs := []profileAssignmentReq{}

	s.mockDEPResponse(t.Name(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		encoder := json.NewEncoder(w)
		switch r.URL.Path {
		case "/session":
			err := encoder.Encode(map[string]string{"auth_session_token": "xyz"})
			require.NoError(t, err)
		case "/profile":
			err := encoder.Encode(godep.ProfileResponse{ProfileUUID: uuid.New().String()})
			require.NoError(t, err)
		case "/server/devices":
			err := encoder.Encode(godep.DeviceResponse{Devices: devices[:1]})
			require.NoError(t, err)
		case "/devices/sync":
			err := encoder.Encode(godep.DeviceResponse{Devices: devices, Cursor: "foo"})
			require.NoError(t, err)
		case "/profile/devices":
			b, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			var prof profileAssignmentReq
			require.NoError(t, json.Unmarshal(b, &prof))
			profileAssignmentReqs = append(profileAssignmentReqs, prof)
			var resp godep.ProfileResponse
			resp.ProfileUUID = prof.ProfileUUID
			resp.Devices = make(map[string]string, len(prof.Devices))
			for _, device := range prof.Devices {
				resp.Devices[device] = string(fleet.DEPAssignProfileResponseSuccess)
			}
			err = encoder.Encode(resp)
			require.NoError(t, err)
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))

	s.pushProvider.PushFunc = func(_ context.Context, pushes []*mdm.Push) (map[string]*push.Response, error) {
		return map[string]*push.Response{}, nil
	}

	// a wiped device keeps its UDID when it re-enrolls
	deviceUUID := strings.ToUpper(uuid.NewString())
	performHostEnroll := func() *mdmtest.TestAppleMDMClient {
		// the device must be known from ABM before it may enroll via ADE
		s.runDEPSchedule()

		// Enroll the host via ADE
		depURLToken := loadEnrollmentProfileDEPToken(t, s.ds)
		mdmDevice := mdmtest.NewTestMDMClientAppleDEP(s.server.URL, depURLToken)
		mdmDevice.UUID = deviceUUID
		mdmDevice.SerialNumber = devices[0].SerialNumber
		err = mdmDevice.Enroll()
		require.NoError(t, err)
		s.awaitRunAppleMDMWorkerSchedule()

		// Simulate an osquery enrollment too
		// set an enroll secret
		var applyResp applyEnrollSecretSpecResponse
		s.DoJSON("POST", "/api/latest/fleet/spec/enroll_secret", applyEnrollSecretSpecRequest{
			Spec: &fleet.EnrollSecretSpec{
				Secrets: []*fleet.EnrollSecret{{Secret: t.Name()}},
			},
		}, http.StatusOK, &applyResp)

		// simulate a matching host enrolling via osquery
		j, err := json.Marshal(&contract.EnrollOsqueryAgentRequest{
			EnrollSecret:   t.Name(),
			HostIdentifier: mdmDevice.UUID,
		})
		require.NoError(t, err)

		var enrollResp contract.EnrollOsqueryAgentResponse
		hres := s.DoRawNoAuth("POST", "/api/osquery/enroll", j, http.StatusOK)
		require.NoError(t, json.NewDecoder(hres.Body).Decode(&enrollResp))
		require.NotEmpty(t, enrollResp.NodeKey)

		return mdmDevice
	}

	mdmDevice := performHostEnroll()

	listHostsRes := listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listHostsRes)
	require.Len(t, listHostsRes.Hosts, 1)
	h := listHostsRes.Hosts[0]

	// ensure the host has an orbit key (so it doesn't fail with "does not have fleetd")
	h.OrbitNodeKey = ptr.String("some-orbit-key")
	err = s.ds.UpdateHost(ctx, h.Host)
	require.NoError(t, err)

	s.runDEPSchedule()

	// run the worker to process the DEP enroll request
	s.runWorker()
	// run the cron to assign configuration profiles
	s.awaitTriggerProfileSchedule(t)

	cmd, err := mdmDevice.Idle()
	require.NoError(t, err)
	for cmd != nil {
		cmd, err = mdmDevice.Acknowledge(cmd.CommandUUID)
		require.NoError(t, err)
	}

	// add a couple software installers to "no team"
	tfr1, err := fleet.NewTempFileReader(strings.NewReader("installer1"), t.TempDir)
	require.NoError(t, err)
	installerPayload1 := fleet.UploadSoftwareInstallerPayload{
		InstallScript:   "installer1",
		PreInstallQuery: "SELECT 1",
		InstallerFile:   tfr1,
		StorageID:       "installer1",
		Filename:        "installer1.pkg",
		Title:           "installer1",
		Version:         "1.0",
		Source:          "apps",
		UserID:          user.ID,
		TeamID:          nil,
		Platform:        string(fleet.MacOSPlatform),
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	}
	_, titleID1, err := s.ds.MatchOrCreateSoftwareInstaller(ctx, &installerPayload1)
	require.NoError(t, err)

	tfr2, err := fleet.NewTempFileReader(strings.NewReader("installer2"), t.TempDir)
	require.NoError(t, err)
	installerPayload2 := fleet.UploadSoftwareInstallerPayload{
		InstallScript:   "installer2",
		PreInstallQuery: "SELECT 1",
		InstallerFile:   tfr2,
		StorageID:       "installer2",
		Title:           "installer2",
		Version:         "2.0",
		Source:          "apps",
		UserID:          user.ID,
		TeamID:          nil,
		Platform:        string(fleet.MacOSPlatform),
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	}
	_, titleID2, err := s.ds.MatchOrCreateSoftwareInstaller(ctx, &installerPayload2)
	require.NoError(t, err)

	// list host software inventory, both installers are listed
	getHostSw := getHostSoftwareResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/software", h.ID), nil, http.StatusOK, &getHostSw, "available_for_install", "true")
	require.Len(t, getHostSw.Software, 2)
	require.Equal(t, titleID1, getHostSw.Software[0].ID)
	require.Equal(t, installerPayload1.Title, getHostSw.Software[0].Name)
	require.Equal(t, titleID2, getHostSw.Software[1].ID)
	require.Equal(t, installerPayload2.Title, getHostSw.Software[1].Name)

	// install the first installer on the host
	s.Do("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", h.ID, titleID1), installSoftwareRequest{}, http.StatusAccepted)
	installUUID := getLatestSoftwareInstallExecID(t, s.ds, h.ID)

	// process installation successfully
	s.Do("POST", "/api/fleet/orbit/software_install/result", fleet.OrbitPostSoftwareInstallResultRequest{
		OrbitNodeKey: *h.OrbitNodeKey,
		HostSoftwareInstallResultPayload: &fleet.HostSoftwareInstallResultPayload{
			HostID:                h.ID,
			InstallUUID:           installUUID,
			InstallScriptExitCode: ptr.Int(0),
			InstallScriptOutput:   ptr.String("done"),
		},
	}, http.StatusNoContent)

	// wipe the host
	var wipeResp fleet.WipeHostResponse
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/wipe", h.ID), nil, http.StatusOK, &wipeResp)
	require.Equal(t, fleet.PendingActionWipe, wipeResp.PendingAction)

	// simulate a successful MDM result for the wipe command
	cmd, err = mdmDevice.Idle()
	require.NoError(t, err)
	require.NotNil(t, cmd)
	require.Equal(t, "EraseDevice", cmd.Command.RequestType)
	_, err = mdmDevice.Acknowledge(cmd.CommandUUID)
	require.NoError(t, err)

	// refresh the host's status, it is wiped
	var getHostResp getHostResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", h.ID), nil, http.StatusOK, &getHostResp)
	require.NotNil(t, getHostResp.Host.MDM.DeviceStatus)
	require.Equal(t, "wiped", *getHostResp.Host.MDM.DeviceStatus)
	require.NotNil(t, getHostResp.Host.MDM.PendingAction)
	require.Equal(t, "", *getHostResp.Host.MDM.PendingAction)

	// delete the host record (will not really delete it as it is in ABM)
	var delResp deleteHostResponse
	s.DoJSON("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d", h.ID), nil, http.StatusOK, &delResp)

	listHostsRes = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listHostsRes)
	require.Len(t, listHostsRes.Hosts, 1)
	require.Equal(t, h.ID, listHostsRes.Hosts[0].ID)

	// re-enroll the host
	performHostEnroll()

	// Sofware inventory should list both installers
	getHostSw = getHostSoftwareResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/software", h.ID), nil, http.StatusOK, &getHostSw, "available_for_install", "true")
	require.Len(t, getHostSw.Software, 2)
	require.Equal(t, titleID1, getHostSw.Software[0].ID)
	require.Equal(t, installerPayload1.Title, getHostSw.Software[0].Name)
	require.Equal(t, titleID2, getHostSw.Software[1].ID)
	require.Equal(t, installerPayload2.Title, getHostSw.Software[1].Name)
}

func (s *integrationMDMTestSuite) TestADEMacOSReenrollAfterWipeClearsInstallAndScriptStatus() {
	t := s.T()
	s.enableABM(t.Name())
	s.setSkipWorkerJobs(t)
	ctx := t.Context()

	user, err := s.ds.UserByEmail(ctx, "admin1@example.com")
	require.NoError(t, err)

	devices := []godep.Device{
		{SerialNumber: uuid.New().String(), Model: "MacBook Pro", OS: "osx", OpType: "added"},
	}
	s.mockDEPResponse(t.Name(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		encoder := json.NewEncoder(w)
		switch r.URL.Path {
		case "/session":
			err := encoder.Encode(map[string]string{"auth_session_token": "xyz"})
			assert.NoError(t, err)
		case "/profile":
			err := encoder.Encode(godep.ProfileResponse{ProfileUUID: uuid.New().String()})
			assert.NoError(t, err)
		case "/server/devices":
			err := encoder.Encode(godep.DeviceResponse{Devices: devices})
			assert.NoError(t, err)
		case "/devices/sync":
			err := encoder.Encode(godep.DeviceResponse{Devices: devices, Cursor: "foo"})
			assert.NoError(t, err)
		case "/profile/devices":
			b, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			var prof profileAssignmentReq
			assert.NoError(t, json.Unmarshal(b, &prof))
			var resp godep.ProfileResponse
			resp.ProfileUUID = prof.ProfileUUID
			resp.Devices = make(map[string]string, len(prof.Devices))
			for _, device := range prof.Devices {
				resp.Devices[device] = string(fleet.DEPAssignProfileResponseSuccess)
			}
			err = encoder.Encode(resp)
			assert.NoError(t, err)
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))

	s.pushProvider.PushFunc = func(_ context.Context, pushes []*mdm.Push) (map[string]*push.Response, error) {
		return map[string]*push.Response{}, nil
	}

	// a wiped device keeps its UDID when it re-enrolls
	deviceUUID := strings.ToUpper(uuid.NewString())
	performHostEnroll := func() *mdmtest.TestAppleMDMClient {
		s.runDEPSchedule()

		depURLToken := loadEnrollmentProfileDEPToken(t, s.ds)
		mdmDevice := mdmtest.NewTestMDMClientAppleDEP(s.server.URL, depURLToken)
		mdmDevice.UUID = deviceUUID
		mdmDevice.SerialNumber = devices[0].SerialNumber
		require.NoError(t, mdmDevice.Enroll())
		s.awaitRunAppleMDMWorkerSchedule()

		var applyResp applyEnrollSecretSpecResponse
		s.DoJSON("POST", "/api/latest/fleet/spec/enroll_secret", applyEnrollSecretSpecRequest{
			Spec: &fleet.EnrollSecretSpec{
				Secrets: []*fleet.EnrollSecret{{Secret: t.Name()}},
			},
		}, http.StatusOK, &applyResp)

		j, err := json.Marshal(&contract.EnrollOsqueryAgentRequest{
			EnrollSecret:   t.Name(),
			HostIdentifier: mdmDevice.UUID,
		})
		require.NoError(t, err)
		var enrollResp contract.EnrollOsqueryAgentResponse
		hres := s.DoRawNoAuth("POST", "/api/osquery/enroll", j, http.StatusOK)
		require.NoError(t, json.NewDecoder(hres.Body).Decode(&enrollResp))
		require.NotEmpty(t, enrollResp.NodeKey)

		s.runWorker()
		s.awaitTriggerProfileSchedule(t)
		cmd, err := mdmDevice.Idle()
		require.NoError(t, err)
		for cmd != nil {
			cmd, err = mdmDevice.Acknowledge(cmd.CommandUUID)
			require.NoError(t, err)
		}
		return mdmDevice
	}

	mdmDevice := performHostEnroll()

	listHostsRes := listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listHostsRes)
	require.Len(t, listHostsRes.Hosts, 1)
	h := listHostsRes.Hosts[0]
	h.OrbitNodeKey = new("some-orbit-key")
	require.NoError(t, s.ds.UpdateHost(ctx, h.Host))

	tfr, err := fleet.NewTempFileReader(strings.NewReader("selfservice1"), t.TempDir)
	require.NoError(t, err)
	installerPayload := fleet.UploadSoftwareInstallerPayload{
		InstallScript:   "install",
		PreInstallQuery: "SELECT 1",
		InstallerFile:   tfr,
		StorageID:       "selfservice1",
		Filename:        "selfservice1.pkg",
		Title:           "selfservice1",
		Version:         "1.0",
		Source:          "apps",
		UserID:          user.ID,
		Platform:        string(fleet.MacOSPlatform),
		SelfService:     true,
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	}
	_, titleID, err := s.ds.MatchOrCreateSoftwareInstaller(ctx, &installerPayload)
	require.NoError(t, err)

	s.Do("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", h.ID, titleID), installSoftwareRequest{}, http.StatusAccepted)
	installUUID := getLatestSoftwareInstallExecID(t, s.ds, h.ID)
	s.Do("POST", "/api/fleet/orbit/software_install/result", fleet.OrbitPostSoftwareInstallResultRequest{
		OrbitNodeKey: *h.OrbitNodeKey,
		HostSoftwareInstallResultPayload: &fleet.HostSoftwareInstallResultPayload{
			HostID:                h.ID,
			InstallUUID:           installUUID,
			InstallScriptExitCode: new(0),
			InstallScriptOutput:   new("done"),
		},
	}, http.StatusNoContent)

	script, err := s.ds.NewScript(ctx, &fleet.Script{Name: t.Name() + ".sh", ScriptContents: "echo hello"})
	require.NoError(t, err)
	var runResp fleet.RunScriptResponse
	s.DoJSON("POST", "/api/latest/fleet/scripts/run", fleet.HostScriptRequestPayload{HostID: h.ID, ScriptID: &script.ID}, http.StatusAccepted, &runResp)
	var orbitPostScriptResp fleet.OrbitPostScriptResultResponse
	s.DoJSON("POST", "/api/fleet/orbit/scripts/result",
		json.RawMessage(fmt.Sprintf(`{"orbit_node_key": %q, "execution_id": %q, "exit_code": 0, "output": "ok"}`, *h.OrbitNodeKey, runResp.ExecutionID)),
		http.StatusOK, &orbitPostScriptResp)

	checkStatuses := func(wantCleared bool) {
		var swResp getHostSoftwareResponse
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/software", h.ID), nil, http.StatusOK, &swResp, "self_service", "true")
		require.Len(t, swResp.Software, 1)
		sw := swResp.Software[0]
		require.Equal(t, titleID, sw.ID)
		require.NotNil(t, sw.SoftwarePackage)

		var scriptsResp fleet.GetHostScriptDetailsResponse
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/scripts", h.ID), nil, http.StatusOK, &scriptsResp)
		var scriptDetail *fleet.HostScriptDetail
		for _, sd := range scriptsResp.Scripts {
			if sd.ScriptID == script.ID {
				scriptDetail = sd
			}
		}
		require.NotNil(t, scriptDetail)

		if wantCleared {
			require.Nil(t, sw.Status)
			require.Nil(t, sw.SoftwarePackage.LastInstall)
			require.Nil(t, scriptDetail.LastExecution)
			return
		}
		require.NotNil(t, sw.Status)
		require.Equal(t, fleet.SoftwareInstalled, *sw.Status)
		require.NotNil(t, sw.SoftwarePackage.LastInstall)
		require.Equal(t, installUUID, sw.SoftwarePackage.LastInstall.InstallUUID)
		require.NotNil(t, scriptDetail.LastExecution)
		require.Equal(t, runResp.ExecutionID, scriptDetail.LastExecution.ExecutionID)
	}
	checkStatuses(false)

	var wipeResp fleet.WipeHostResponse
	s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/wipe", h.ID), nil, http.StatusOK, &wipeResp)
	cmd, err := mdmDevice.Idle()
	require.NoError(t, err)
	require.NotNil(t, cmd)
	require.Equal(t, "EraseDevice", cmd.Command.RequestType)
	_, err = mdmDevice.Acknowledge(cmd.CommandUUID)
	require.NoError(t, err)

	performHostEnroll()

	listHostsRes = listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listHostsRes)
	require.Len(t, listHostsRes.Hosts, 1)
	require.Equal(t, h.ID, listHostsRes.Hosts[0].ID)

	checkStatuses(true)

	// past activities still open the results from before the wipe
	var installResults getSoftwareInstallResultsResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/software/install/%s/results", installUUID), nil, http.StatusOK, &installResults)
	require.NotNil(t, installResults.Results)
	require.Equal(t, fleet.SoftwareInstalled, installResults.Results.Status)
	var scriptResult fleet.GetScriptResultResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/scripts/results/%s", runResp.ExecutionID), nil, http.StatusOK, &scriptResult)
	require.NotNil(t, scriptResult.ExitCode)
	require.EqualValues(t, 0, *scriptResult.ExitCode)
	require.Equal(t, "ok", scriptResult.Output)
}

func (s *integrationMDMTestSuite) TestDEPRequireACME() {
	t := s.T()
	s.enableABM(t.Name())
	s.setSkipWorkerJobs(t)

	// for our tests, we'll crete five DEP-assigned devices: devices[0] will be enrolled via DEP with ACME,
	// devices[1] will be enrolled with SCEP, and devices[2] will be enrolled via OTA (no ACME).
	// devices[3] is an iPhone will be DEP enrolled.
	// devices[4] is an iPad that will do SCEP first, then renew into ACME
	devices := []godep.Device{
		{SerialNumber: uuid.New().String(), Model: "MacBookPro17,1", OS: "osx", OpType: "added"},
		{SerialNumber: uuid.New().String(), Model: "MacBookPro16,1", OS: "osx", OpType: "added"},
		{SerialNumber: uuid.New().String(), Model: "MacBookPro17,1", OS: "osx", OpType: "added"},
		{SerialNumber: uuid.New().String(), Model: "iPhone14,2", OS: "ios", OpType: "added", DeviceFamily: "iPhone"},
		{SerialNumber: uuid.New().String(), Model: "iPad10,1", OS: "ios", OpType: "added", DeviceFamily: "iPad"},
	}
	s.mockDEPResponse(t.Name(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		encoder := json.NewEncoder(w)
		switch r.URL.Path {
		case "/session":
			err := encoder.Encode(map[string]string{"auth_session_token": "xyz"})
			require.NoError(t, err)
		case "/profile":
			err := encoder.Encode(godep.ProfileResponse{ProfileUUID: uuid.New().String()})
			require.NoError(t, err)
		case "/server/devices":
			// This endpoint  is used to get an initial list of
			// devices, return a single device
			err := encoder.Encode(godep.DeviceResponse{Devices: devices})
			require.NoError(t, err)
		case "/devices/sync":
			// This endpoint is polled over time to sync devices from
			// ABM, send a repeated serial and a new one
			err := encoder.Encode(godep.DeviceResponse{Devices: devices, Cursor: "foo"})
			require.NoError(t, err)
		case "/profile/devices":
			b, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			var prof profileAssignmentReq
			require.NoError(t, json.Unmarshal(b, &prof))
			var resp godep.ProfileResponse
			resp.ProfileUUID = prof.ProfileUUID
			resp.Devices = make(map[string]string, len(prof.Devices))
			for _, device := range prof.Devices {
				resp.Devices[device] = string(fleet.DEPAssignProfileResponseSuccess)
			}
			err = encoder.Encode(resp)
			require.NoError(t, err)
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	s.runDEPSchedule()

	depURLToken := loadEnrollmentProfileDEPToken(t, s.ds)

	enrollSecrets, err := s.ds.GetEnrollSecrets(context.Background(), nil)
	require.NoError(t, err)
	require.Len(t, enrollSecrets, 1)

	// confirm that the devices were created
	listHostsRes := listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listHostsRes)
	require.Len(t, listHostsRes.Hosts, 5)
	bySerial := make(map[string]*fleet.Host, len(devices))
	for _, h := range listHostsRes.Hosts {
		bySerial[h.HardwareSerial] = h.Host
	}

	// set config.mdm.apple_require_hardware_attestation to true
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(t.Context(), `UPDATE app_config_json SET json_value = JSON_SET(json_value, '$.mdm.apple_require_hardware_attestation', true)`)
		return err
	})
	t.Cleanup(func() {
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(context.Background(), `UPDATE app_config_json SET json_value = JSON_SET(json_value, '$.mdm.apple_require_hardware_attestation', false)`)
			return err
		})
	})

	// Apple Silicon Mac enrolls via ACME, should contain ACME directory URL in the profile
	appleSiliconDevice := mdmtest.NewTestMDMClientAppleDEP(s.server.URL, depURLToken, mdmtest.WithACMECerts(s.acmeCertCA, s.acmeCertKey))
	appleSiliconDevice.SerialNumber = devices[0].SerialNumber
	appleSiliconDevice.Model = devices[0].Model
	appleSiliconDevice.OSVersion = "14.0"
	err = appleSiliconDevice.Enroll()
	require.NoError(t, err)

	var expectIdent string
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		stmt := `SELECT path_identifier FROM acme_enrollments WHERE host_identifier = ?`
		err := sqlx.GetContext(t.Context(), q, &expectIdent, stmt, appleSiliconDevice.SerialNumber)
		return err
	})

	require.Contains(t, appleSiliconDevice.EnrollInfo.ACMEURL, "/api/mdm/acme/"+expectIdent+"/directory", "ACME URL should be populated and contain the directory path")

	var acmeHostID uint
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		stmt := `SELECT id FROM hosts WHERE hardware_serial = ?`
		err := sqlx.GetContext(t.Context(), q, &acmeHostID, stmt, appleSiliconDevice.SerialNumber)
		return err
	})

	var hostResp getHostResponse
	s.DoJSON("GET", fmt.Sprintf("/api/v1/fleet/hosts/%d", acmeHostID), getHostRequest{}, http.StatusOK, &hostResp)
	assert.True(t, hostResp.Host.MDMEnrollmentHardwareAttested)

	// Intel Mac enrolls via SCEP, should not contain ACME directory URL in the profile
	intelDevice := mdmtest.NewTestMDMClientAppleDEP(s.server.URL, depURLToken)
	intelDevice.SerialNumber = devices[1].SerialNumber
	intelDevice.Model = devices[1].Model
	intelDevice.OSVersion = "14.0"
	err = intelDevice.Enroll()
	require.NoError(t, err)
	require.NotContains(t, string(intelDevice.EnrollInfo.RawProfile), "/api/mdm/acme/"+expectIdent+"/directory", "enrollment profile should not contain the ACME directory URL")

	var intelHostID uint
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		stmt := `SELECT id FROM hosts WHERE hardware_serial = ?`
		err := sqlx.GetContext(t.Context(), q, &intelHostID, stmt, intelDevice.SerialNumber)
		return err
	})

	s.DoJSON("GET", fmt.Sprintf("/api/v1/fleet/hosts/%d", intelHostID), getHostRequest{}, http.StatusOK, &hostResp)
	assert.False(t, hostResp.Host.MDMEnrollmentHardwareAttested)

	// otaAppleSiliconDevice enrolls through OTA gets SCEP (not ACME) even though it would enroll
	// via ACME if it enrolled through DEP, because OTA enrollments should not require hardware attestation and thus should not require ACME
	otaAppleSiliconDevice := mdmtest.NewTestMDMClientAppleOTA(s.server.URL, enrollSecrets[0].Secret, devices[2].Model)
	otaAppleSiliconDevice.SerialNumber = devices[2].SerialNumber
	otaAppleSiliconDevice.Model = devices[2].Model
	otaAppleSiliconDevice.OSVersion = "14.0"
	err = otaAppleSiliconDevice.Enroll()
	require.NoError(t, err)
	// next assertion is superflous with checks that happen inside the test client, but we'll keep
	// it here to be explicit about the expectation that OTA enrollments should not be ACME
	require.NotContains(t, string(otaAppleSiliconDevice.EnrollInfo.RawProfile), "/api/mdm/acme/", "enrollment profile should not contain the ACME directory URL")

	var otaHostID uint
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		stmt := `SELECT id FROM hosts WHERE hardware_serial = ?`
		err := sqlx.GetContext(t.Context(), q, &otaHostID, stmt, otaAppleSiliconDevice.SerialNumber)
		return err
	})

	s.DoJSON("GET", fmt.Sprintf("/api/v1/fleet/hosts/%d", otaHostID), getHostRequest{}, http.StatusOK, &hostResp)
	assert.False(t, hostResp.Host.MDMEnrollmentHardwareAttested)

	// iPhoneDEPDevice enrolls through DEP and should have hardware attestation
	iphoneDEPDevice := mdmtest.NewTestMDMClientAppleDEP(s.server.URL, depURLToken, mdmtest.WithACMECerts(s.acmeCertCA, s.acmeCertKey))
	iphoneDEPDevice.SerialNumber = devices[3].SerialNumber
	iphoneDEPDevice.Model = devices[3].Model
	iphoneDEPDevice.OSVersion = "16.0"
	err = iphoneDEPDevice.Enroll()
	require.NoError(t, err)

	var iphoneHostID uint
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		stmt := `SELECT id FROM hosts WHERE hardware_serial = ?`
		err := sqlx.GetContext(t.Context(), q, &iphoneHostID, stmt, iphoneDEPDevice.SerialNumber)
		return err
	})

	s.DoJSON("GET", fmt.Sprintf("/api/v1/fleet/hosts/%d", iphoneHostID), getHostRequest{}, http.StatusOK, &hostResp)
	assert.True(t, hostResp.Host.MDMEnrollmentHardwareAttested)

	// Disable Require ACME, SCEP enroll a valid device via DEP, enable Require ACME and ensure renewal gets ACME
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(t.Context(), `UPDATE app_config_json SET json_value = JSON_SET(json_value, '$.mdm.apple_require_hardware_attestation', false)`)
		return err
	})

	iPadDEPDevice := mdmtest.NewTestMDMClientAppleDEP(s.server.URL, depURLToken, mdmtest.WithACMECerts(s.acmeCertCA, s.acmeCertKey))
	iPadDEPDevice.SerialNumber = devices[4].SerialNumber
	iPadDEPDevice.Model = devices[4].Model
	iPadDEPDevice.OSVersion = "16.1"
	err = iPadDEPDevice.Enroll()
	require.NoError(t, err)

	var iPadHostID uint
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		stmt := `SELECT id FROM hosts WHERE hardware_serial = ?`
		err := sqlx.GetContext(t.Context(), q, &iPadHostID, stmt, iPadDEPDevice.SerialNumber)
		return err
	})

	s.DoJSON("GET", fmt.Sprintf("/api/v1/fleet/hosts/%d", iPadHostID), getHostRequest{}, http.StatusOK, &hostResp)
	assert.False(t, hostResp.Host.MDMEnrollmentHardwareAttested)

	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(t.Context(), `UPDATE app_config_json SET json_value = JSON_SET(json_value, '$.mdm.apple_require_hardware_attestation', true)`)
		return err
	})

	require.NoError(t, iPadDEPDevice.Reenroll())
	s.DoJSON("GET", fmt.Sprintf("/api/v1/fleet/hosts/%d", iPadHostID), getHostRequest{}, http.StatusOK, &hostResp)
	assert.True(t, hostResp.Host.MDMEnrollmentHardwareAttested)
}

func (s *integrationMDMTestSuite) TestABOnlyEnrollmentBlocksAuthenticateForNonDEPHosts() {
	t := s.T()
	s.enableABM(t.Name())
	s.setSkipWorkerJobs(t)

	depDevice := godep.Device{SerialNumber: uuid.New().String(), Model: "MacBookPro16,1", OS: "osx", OpType: "added"}
	s.mockDEPResponse(t.Name(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		encoder := json.NewEncoder(w)
		switch r.URL.Path {
		case "/session":
			assert.NoError(t, encoder.Encode(map[string]string{"auth_session_token": "xyz"}))
		case "/profile":
			assert.NoError(t, encoder.Encode(godep.ProfileResponse{ProfileUUID: uuid.New().String()}))
		case "/server/devices":
			assert.NoError(t, encoder.Encode(godep.DeviceResponse{Devices: []godep.Device{depDevice}}))
		case "/devices/sync":
			assert.NoError(t, encoder.Encode(godep.DeviceResponse{Devices: []godep.Device{depDevice}, Cursor: "foo"}))
		case "/profile/devices":
			b, err := io.ReadAll(r.Body)
			assert.NoError(t, err)
			var prof profileAssignmentReq
			assert.NoError(t, json.Unmarshal(b, &prof))
			resp := godep.ProfileResponse{ProfileUUID: prof.ProfileUUID, Devices: make(map[string]string, len(prof.Devices))}
			for _, serial := range prof.Devices {
				resp.Devices[serial] = string(fleet.DEPAssignProfileResponseSuccess)
			}
			assert.NoError(t, encoder.Encode(resp))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	s.runDEPSchedule()
	depURLToken := loadEnrollmentProfileDEPToken(t, s.ds)

	origAppCfg, err := s.ds.AppConfig(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, s.ds.SaveAppConfig(context.Background(), origAppCfg)) })
	appCfg, err := s.ds.AppConfig(t.Context())
	require.NoError(t, err)
	appCfg.MDM.OnlyAllowAppleBusinessEnrollment = true
	require.NoError(t, s.ds.SaveAppConfig(t.Context(), appCfg))

	// The DEP-assigned device has a row in host_dep_assignments for its serial (populated by
	// the DEP sync above), so the full enroll flow — profile fetch, SCEP, Authenticate,
	// TokenUpdate — must succeed end to end.
	validDevice := mdmtest.NewTestMDMClientAppleDEPFromDevice(s.server.URL, depURLToken, depDevice.SerialNumber, depDevice.Model)
	require.NoError(t, validDevice.Enroll())

	// A device with a valid SCEP identity but no DEP assignment skips Fleet's
	// enrollment-profile endpoint entirely (NewTestMDMClientAppleDirect never calls it), so
	// SCEP enrollment succeeds and the device reaches the raw Authenticate checkin — which
	// must reject it on its own.
	rogueDevice := mdmtest.NewTestMDMClientAppleDirect(mdmtest.AppleEnrollInfo{
		SCEPChallenge: s.scepChallenge,
		SCEPURL:       s.server.URL + apple_mdm.SCEPPath,
		MDMURL:        s.server.URL + apple_mdm.MDMPath,
	}, "MacBookPro16,1")
	err = rogueDevice.Enroll()
	require.Error(t, err)
	require.ErrorContains(t, err, "authenticate:")
	require.ErrorContains(t, err, fmt.Sprintf("%d", http.StatusForbidden))

	// Rejected at Authenticate, so no host record should have been created for it.
	listHostsRes := listHostsResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &listHostsRes)
	for _, h := range listHostsRes.Hosts {
		assert.NotEqual(t, rogueDevice.UUID, h.UUID, "a host rejected at Authenticate must not be created")
	}
}

func (s *integrationMDMTestSuite) TestGetDefaultDEPProfile() {
	t := s.T()
	s.enableABM(t.Name())
	s.setSkipWorkerJobs(t)
	depSvc := apple_mdm.NewDEPService(s.ds, s.depStorage, s.logger)

	// First we clean up the table, to ensure we have a clean slate for the table
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(context.Background(), `DELETE FROM mdm_apple_enrollment_profiles WHERE type = ?`, fleet.MDMAppleEnrollmentTypeAutomatic)
		return err
	})

	defaultProfile := depSvc.GetDefaultProfile()

	t.Run("no default profile, returns in-code profile", func(t *testing.T) {
		// Call the new endpoint, to get the default in code (no updated at) profile
		var resp getDefaultMDMAppleSetupAssistantProfileResponse
		s.DoJSON("GET", "/api/latest/fleet/enrollment_profiles/automatic/default", nil, http.StatusOK, &resp)
		require.NotNil(t, resp.Profile)
		require.Nil(t, resp.UpdatedAt)

		require.NotNil(t, defaultProfile)
		require.Equal(t, *defaultProfile, resp.Profile)
	})

	t.Run("with default profile, returns existing profile", func(t *testing.T) {
		require.NoError(t, depSvc.RunAssigner(t.Context()))

		var resp getDefaultMDMAppleSetupAssistantProfileResponse
		s.DoJSON("GET", "/api/latest/fleet/enrollment_profiles/automatic/default", nil, http.StatusOK, &resp)
		require.NotNil(t, resp.Profile)
		require.NotNil(t, resp.UpdatedAt)
		require.Equal(t, *defaultProfile, resp.Profile)
	})

	t.Run("any user with permission to read enrollment profiles on any team can read default", func(t *testing.T) {
		t.Run("global observer fails", func(t *testing.T) {
			s.setTokenForTest(t, TestObserverUserEmail, test.GoodPassword)
			var resp getDefaultMDMAppleSetupAssistantProfileResponse
			s.DoJSON("GET", "/api/latest/fleet/enrollment_profiles/automatic/default", nil, http.StatusForbidden, &resp)
		})

		t.Run("global maintainer succeeds", func(t *testing.T) {
			s.setTokenForTest(t, TestMaintainerUserEmail, test.GoodPassword)
			var resp getDefaultMDMAppleSetupAssistantProfileResponse
			s.DoJSON("GET", "/api/latest/fleet/enrollment_profiles/automatic/default", nil, http.StatusOK, &resp)
		})

		ensureTeamExists := func(teamName string) *fleet.Team {
			team, err := s.ds.TeamByName(t.Context(), teamName)
			if err == nil {
				require.NoError(t, err)
				return team
			}

			team, err = s.ds.NewTeam(t.Context(), &fleet.Team{Name: teamName})
			require.NoError(t, err)
			return team
		}
		extraTeamName := "extra-team"
		extraTeam := ensureTeamExists(extraTeamName)
		defaultDEPTeamName := "default-dep-profile"
		defaultDEPTeam := ensureTeamExists(defaultDEPTeamName)

		t.Run("team observer fails", func(t *testing.T) {
			email := "team_observer@example.com"
			password := test.GoodPassword
			cur := createUserResponse{}
			s.DoJSON("POST", "/api/latest/fleet/users/admin", createUserRequest{
				UserPayload: fleet.UserPayload{
					Email:                    &email,
					Password:                 &password,
					Name:                     &email,
					Teams:                    &[]fleet.UserTeam{{Team: fleet.Team{ID: defaultDEPTeam.ID}, Role: fleet.RoleObserver}},
					AdminForcedPasswordReset: new(false),
				},
			}, http.StatusOK, &cur)
			t.Cleanup(func() {
				s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/users/%d", cur.User.ID), nil, http.StatusOK)
			})

			s.setTokenForTest(t, email, password)
			var resp getDefaultMDMAppleSetupAssistantProfileResponse
			s.DoJSON("GET", "/api/latest/fleet/enrollment_profiles/automatic/default", nil, http.StatusForbidden, &resp)
		})

		t.Run("team maintainer succeeds", func(t *testing.T) {
			email := "team_maintainer@example.com"
			password := test.GoodPassword
			cur := createUserResponse{}
			s.DoJSON("POST", "/api/latest/fleet/users/admin", createUserRequest{
				UserPayload: fleet.UserPayload{
					Email:    &email,
					Password: &password,
					Name:     &email,
					Teams: &[]fleet.UserTeam{
						{Team: fleet.Team{ID: extraTeam.ID}, Role: fleet.RoleObserver},
						{Team: fleet.Team{ID: defaultDEPTeam.ID}, Role: fleet.RoleMaintainer},
					},
					AdminForcedPasswordReset: new(bool),
				},
			}, http.StatusOK, &cur)
			t.Cleanup(func() {
				s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/users/%d", cur.User.ID), nil, http.StatusOK)
			})

			s.setTokenForTest(t, email, password)
			var resp getDefaultMDMAppleSetupAssistantProfileResponse
			s.DoJSON("GET", "/api/latest/fleet/enrollment_profiles/automatic/default", nil, http.StatusOK, &resp)
		})

		t.Cleanup(func() {
			require.NoError(t, s.ds.DeleteTeam(context.Background(), extraTeam.ID))
			require.NoError(t, s.ds.DeleteTeam(context.Background(), defaultDEPTeam.ID))
		})
	})
}

func (s *integrationMDMTestSuite) TestRotateAutomaticEnrollmentToken() {
	t := s.T()
	ctx := t.Context()
	s.enableABM(t.Name())
	s.setSkipWorkerJobs(t)
	// machine info blobs in this test are signed with a throwaway cert, not an
	// Apple device identity
	apple_mdm.SetMachineInfoVerificationForTest(t, false)
	depSvc := apple_mdm.NewDEPService(s.ds, s.depStorage, s.logger)

	var definedProfileURLs []string
	var mu sync.Mutex
	s.mockDEPResponse(t.Name(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/session":
			_, _ = w.Write([]byte(`{"auth_session_token": "xyz"}`))
		case "/profile":
			var prof godep.Profile
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&prof))
			mu.Lock()
			definedProfileURLs = append(definedProfileURLs, prof.URL)
			mu.Unlock()
			assert.NoError(t, json.NewEncoder(w).Encode(godep.ProfileResponse{ProfileUUID: uuid.NewString()}))
		case "/profile/devices":
			var req profileAssignmentReq
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			resp := godep.ProfileResponse{ProfileUUID: req.ProfileUUID, Devices: map[string]string{}}
			for _, d := range req.Devices {
				resp.Devices[d] = string(fleet.DEPAssignProfileResponseSuccess)
			}
			assert.NoError(t, json.NewEncoder(w).Encode(resp))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))

	const rotatePath = "/api/latest/fleet/enrollment_profiles/automatic/rotate_token"
	rotate := func(body string, wantStatus int) rotateMDMAppleAutomaticEnrollmentTokenResponse {
		t.Helper()
		res := s.DoRaw("POST", rotatePath, []byte(body), wantStatus)
		defer res.Body.Close()
		raw, err := io.ReadAll(res.Body)
		require.NoError(t, err)
		var resp rotateMDMAppleAutomaticEnrollmentTokenResponse
		if wantStatus == http.StatusOK {
			require.NoError(t, json.Unmarshal(raw, &resp))
			require.Contains(t, string(raw), `"previous_token_expires_at"`)
			var row struct {
				Token         string  `db:"token"`
				PreviousToken *string `db:"previous_token"`
			}
			mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
				return sqlx.GetContext(ctx, q, &row, `SELECT token, previous_token FROM mdm_apple_enrollment_profiles WHERE type = ?`, fleet.MDMAppleEnrollmentTypeAutomatic)
			})
			require.NotContains(t, string(raw), row.Token)
			if row.PreviousToken != nil {
				require.NotContains(t, string(raw), *row.PreviousToken)
			}
		}
		return resp
	}

	// no automatic enrollment profile yet
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `DELETE FROM mdm_apple_enrollment_profiles WHERE type = ?`, fleet.MDMAppleEnrollmentTypeAutomatic)
		return err
	})
	rotate(`{}`, http.StatusNotFound)
	require.NoError(t, depSvc.RunAssigner(ctx))

	// grace period out of range
	rotate(`{"grace_period_hours": 721}`, http.StatusUnprocessableEntity)
	rotate(`{"grace_period_hours": -1}`, http.StatusUnprocessableEntity)

	// only global admins can rotate
	team, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name()})
	require.NoError(t, err)
	newUser := func(globalRole string, teamRole string) fleet.User {
		u := fleet.User{
			Name:  t.Name() + globalRole + teamRole,
			Email: fmt.Sprintf("rotate-%s%s-%s@example.com", globalRole, teamRole, uuid.NewString()[:8]),
		}
		if globalRole != "" {
			u.GlobalRole = new(globalRole)
		} else {
			u.Teams = []fleet.UserTeam{{Team: *team, Role: teamRole}}
		}
		require.NoError(t, u.SetPassword(test.GoodPassword, 10, 10))
		_, err := s.ds.NewUser(ctx, &u)
		require.NoError(t, err)
		return u
	}
	var forbidden []fleet.User
	for _, role := range []string{fleet.RoleMaintainer, fleet.RoleObserver, fleet.RoleObserverPlus, fleet.RoleTechnician, fleet.RoleGitOps} {
		forbidden = append(forbidden, newUser(role, ""))
	}
	for _, role := range []string{fleet.RoleAdmin, fleet.RoleMaintainer, fleet.RoleObserver} {
		forbidden = append(forbidden, newUser("", role))
	}
	for _, u := range forbidden {
		t.Run("forbidden for "+u.Name, func(t *testing.T) {
			s.setTokenForTest(t, u.Email, test.GoodPassword)
			rotate(`{}`, http.StatusForbidden)
		})
	}

	// an ABM-assigned device downloads its profile with the tokens
	abmTok, err := s.ds.GetABMTokenByOrgName(ctx, t.Name())
	require.NoError(t, err)
	host, err := s.ds.NewHost(ctx, &fleet.Host{
		Hostname:       "rotate-dep-host",
		HardwareSerial: mdmtest.RandSerialNumber(),
		UUID:           uuid.NewString(),
		Platform:       "darwin",
	})
	require.NoError(t, err)
	require.NoError(t, s.ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*host}, abmTok.ID, nil))
	di, err := mdmtest.EncodeDeviceInfo(fleet.MDMAppleMachineInfo{Serial: host.HardwareSerial, UDID: host.UUID})
	require.NoError(t, err)
	requireEnrolls := func(token string, ok bool) {
		t.Helper()
		if ok {
			s.downloadAndVerifyEnrollmentProfile(t, optsDownloadEnrollProf{token: token, diParam: di})
			return
		}
		s.DoRawNoAuth("GET", "/api/mdm/apple/enroll", nil, http.StatusForbidden, "token", token, "deviceinfo", di)
	}
	updateAllProfilesJobs := func() int {
		var n int
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &n, `SELECT COUNT(*) FROM jobs WHERE name = 'macos_setup_assistant' AND state = 'queued' AND args->>'$.task' = 'update_all_profiles'`)
		})
		return n
	}

	currentToken := func() string {
		var token string
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &token, `SELECT token FROM mdm_apple_enrollment_profiles WHERE type = ?`, fleet.MDMAppleEnrollmentTypeAutomatic)
		})
		return token
	}

	token0 := currentToken()
	requireEnrolls(token0, true)
	jobsBefore := updateAllProfilesJobs()

	// default grace period
	resp := rotate(`{}`, http.StatusOK)
	require.NotNil(t, resp.PreviousTokenExpiresAt)
	require.WithinDuration(t, time.Now().Add(24*time.Hour), *resp.PreviousTokenExpiresAt, time.Minute)
	require.Equal(t, jobsBefore+1, updateAllProfilesJobs())
	token1 := currentToken()
	require.NotEqual(t, token0, token1)
	requireEnrolls(token1, true)
	requireEnrolls(token0, true)

	// the previous token stops working once its grace period ends
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE mdm_apple_enrollment_profiles SET previous_token_expires_at = NOW(6) - INTERVAL 1 SECOND WHERE type = ?`, fleet.MDMAppleEnrollmentTypeAutomatic)
		return err
	})
	requireEnrolls(token0, false)
	requireEnrolls(token1, true)

	// rotating twice during a grace period keeps only the latest previous token
	resp = rotate(`{"grace_period_hours": 1}`, http.StatusOK)
	require.WithinDuration(t, time.Now().Add(time.Hour), *resp.PreviousTokenExpiresAt, time.Minute)
	token2 := currentToken()
	rotate(`{"grace_period_hours": 720}`, http.StatusOK)
	token3 := currentToken()
	requireEnrolls(token3, true)
	requireEnrolls(token2, true)
	requireEnrolls(token1, false)

	// no grace period revokes the previous token immediately
	resp = rotate(`{"grace_period_hours": 0}`, http.StatusOK)
	require.Nil(t, resp.PreviousTokenExpiresAt)
	token4 := currentToken()
	requireEnrolls(token4, true)
	requireEnrolls(token3, false)

	// the queued job re-defines the profiles with the new token
	mu.Lock()
	definedProfileURLs = nil
	mu.Unlock()
	s.runWorkerUntilDone()
	mu.Lock()
	defer mu.Unlock()
	require.NotEmpty(t, definedProfileURLs)
	for _, u := range definedProfileURLs {
		require.Contains(t, u, "token="+token4)
	}
}

func (s *integrationMDMTestSuite) TestAutomaticEnrollmentTokenRefusedWithEndUserAuth() {
	t := s.T()
	ctx := t.Context()
	abmTok := s.enableABM(t.Name())
	s.setSkipWorkerJobs(t)
	// machine info blobs in this test are signed with a throwaway cert, not an
	// Apple device identity
	apple_mdm.SetMachineInfoVerificationForTest(t, false)

	staticToken := func() string {
		var token string
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &token, `SELECT COALESCE(MAX(token), '') FROM mdm_apple_enrollment_profiles WHERE type = ?`, fleet.MDMAppleEnrollmentTypeAutomatic)
		})
		return token
	}
	if staticToken() == "" {
		require.NoError(t, apple_mdm.NewDEPService(s.ds, s.depStorage, s.logger).CreateDefaultAutomaticProfile(ctx))
	}

	euaTeam, err := s.ds.NewTeam(ctx, &fleet.Team{
		Name:   t.Name() + " eua",
		Config: fleet.TeamConfig{MDM: fleet.TeamMDM{MacOSSetup: fleet.MacOSSetup{EnableEndUserAuthentication: true}}},
	})
	require.NoError(t, err)
	otherTeam, err := s.ds.NewTeam(ctx, &fleet.Team{Name: t.Name() + " other"})
	require.NoError(t, err)

	newDEPHost := func(teamID *uint, platform, product string) (*fleet.Host, string) {
		t.Helper()
		host, err := s.ds.NewHost(ctx, &fleet.Host{
			Hostname:       "eua-dep-host-" + uuid.NewString()[:8],
			HardwareSerial: mdmtest.RandSerialNumber(),
			UUID:           uuid.NewString(),
			Platform:       platform,
			TeamID:         teamID,
		})
		require.NoError(t, err)
		require.NoError(t, s.ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*host}, abmTok.ID, nil))
		di, err := mdmtest.EncodeDeviceInfo(fleet.MDMAppleMachineInfo{Serial: host.HardwareSerial, UDID: host.UUID, Product: product})
		require.NoError(t, err)
		return host, di
	}
	enroll := func(token, di string, ok bool) {
		t.Helper()
		if ok {
			s.downloadAndVerifyEnrollmentProfile(t, optsDownloadEnrollProf{token: token, diParam: di})
			return
		}
		res := s.DoRawNoAuth("GET", "/api/mdm/apple/enroll", nil, http.StatusForbidden, "token", token, "deviceinfo", di)
		require.Contains(t, extractServerErrorText(res.Body), "can't enroll right now")
	}
	const rejectedActivity = "host_enrollment_rejected"
	requireRejection := func(host *fleet.Host) {
		t.Helper()
		s.lastHostActivityMatches(host.ID, rejectedActivity, fmt.Sprintf(`{
			"host_id": %d,
			"host_display_name": %q,
			"host_serial": %q,
			"host_uuid": %q,
			"platform": %q,
			"enrollment_plane": "apple_mdm",
			"reason": "end_user_authentication_required"
		}`, host.ID, host.DisplayName(), host.HardwareSerial, host.UUID, host.Platform), 0)
		require.Equal(t, 1, s.countHostActivitiesOfType(host.ID, rejectedActivity))
	}

	token := staticToken()

	// a host in a fleet with end user authentication is refused, once per 12 hours
	euaHost, euaDI := newDEPHost(&euaTeam.ID, "darwin", "Mac15,7")
	enroll(token, euaDI, false)
	requireRejection(euaHost)
	enroll(token, euaDI, false)
	requireRejection(euaHost)

	// the one-time token from end user authentication still works
	idpAcct := &fleet.MDMIdPAccount{Username: "eua-user", Email: "eua-user-" + uuid.NewString()[:8] + "@example.com"}
	require.NoError(t, s.ds.InsertMDMIdPAccount(ctx, idpAcct))
	idpAcct, err = s.ds.GetMDMIdPAccountByEmail(ctx, idpAcct.Email)
	require.NoError(t, err)
	challenge, err := s.ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, idpAcct.UUID, euaHost.HardwareSerial, euaHost.UUID, time.Hour)
	require.NoError(t, err)
	enroll(challenge, euaDI, true)

	// a host in a fleet without end user authentication is accepted, until it
	// moves to a fleet with it
	otherHost, otherDI := newDEPHost(&otherTeam.ID, "darwin", "Mac15,7")
	enroll(token, otherDI, true)
	require.Zero(t, s.countHostActivitiesOfType(otherHost.ID, rejectedActivity))
	require.NoError(t, s.ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&euaTeam.ID, []uint{otherHost.ID})))
	enroll(token, otherDI, false)
	requireRejection(otherHost)

	// iPads are refused too
	ipadHost, ipadDI := newDEPHost(&euaTeam.ID, "ipados", "iPad13,1")
	enroll(token, ipadDI, false)
	requireRejection(ipadHost)

	// "No team" with end user authentication
	noTeamHost, noTeamDI := newDEPHost(nil, "darwin", "Mac15,7")
	enroll(token, noTeamDI, true)
	appCfg, err := s.ds.AppConfig(ctx)
	require.NoError(t, err)
	origCfg := appCfg.Copy()
	t.Cleanup(func() {
		require.NoError(t, s.ds.SaveAppConfig(context.Background(), origCfg))
	})
	appCfg.MDM.MacOSSetup.EnableEndUserAuthentication = true
	require.NoError(t, s.ds.SaveAppConfig(ctx, appCfg))
	enroll(token, noTeamDI, false)
	requireRejection(noTeamHost)

	// the previous token is refused the same way during its grace period
	s.Do("POST", "/api/latest/fleet/enrollment_profiles/automatic/rotate_token", json.RawMessage(`{}`), http.StatusOK)
	_, stillOtherDI := newDEPHost(&otherTeam.ID, "darwin", "Mac15,7")
	enroll(token, stillOtherDI, true)
	prevTokenHost, prevTokenDI := newDEPHost(&euaTeam.ID, "darwin", "Mac15,7")
	enroll(token, prevTokenDI, false)
	requireRejection(prevTokenHost)
	token = staticToken()

	// a deleted host falls back to the AB token's default fleet for its platform
	deletedHost, deletedDI := newDEPHost(&otherTeam.ID, "darwin", "Mac15,7")
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `DELETE FROM hosts WHERE id = ?`, deletedHost.ID)
		return err
	})
	setMacOSDefaultTeam := func(teamID *uint) {
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(context.Background(), `UPDATE abm_tokens SET macos_default_team_id = ? WHERE id = ?`, teamID, abmTok.ID)
			return err
		})
	}
	t.Cleanup(func() { setMacOSDefaultTeam(nil) })
	setMacOSDefaultTeam(&otherTeam.ID)
	enroll(token, deletedDI, true)
	setMacOSDefaultTeam(&euaTeam.ID)
	rejectionsBefore := s.countActivitiesOfType(rejectedActivity)
	enroll(token, deletedDI, false)
	require.Equal(t, rejectionsBefore+1, s.countActivitiesOfType(rejectedActivity))
	s.lastActivityOfTypeMatches(rejectedActivity, fmt.Sprintf(`{
		"host_id": null,
		"host_display_name": "",
		"host_serial": %q,
		"host_uuid": %q,
		"platform": "darwin",
		"enrollment_plane": "apple_mdm",
		"reason": "end_user_authentication_required"
	}`, deletedHost.HardwareSerial, deletedHost.UUID), 0)

	// other refusals record no activity
	rejectionsBefore = s.countActivitiesOfType(rejectedActivity)
	freshEUAHost, freshEUADI := newDEPHost(&euaTeam.ID, "darwin", "Mac15,7")
	enroll("not-a-token", freshEUADI, false)
	unassignedDI, err := mdmtest.EncodeDeviceInfo(fleet.MDMAppleMachineInfo{Serial: mdmtest.RandSerialNumber(), UDID: uuid.NewString(), Product: "Mac15,7"})
	require.NoError(t, err)
	enroll(token, unassignedDI, false)
	require.Equal(t, rejectionsBefore, s.countActivitiesOfType(rejectedActivity))
	require.Zero(t, s.countHostActivitiesOfType(freshEUAHost.ID, rejectedActivity))
}

// TestDEPSyncCursorPersistedAfterSuccessfulSync verifies the end-to-end happy
// path: after a successful DEP sync the cursor Apple returned is written to
// nano_dep_names.syncer_cursor. This confirms the full stack wires up
// correctly — the syncer, the callback, and the cursor storage layer — in a
// way that cannot be tested with real devices.
func (s *integrationMDMTestSuite) TestDEPSyncCursorPersistedAfterSuccessfulSync() {
	t := s.T()
	ctx := context.Background()

	s.enableABM(t.Name())
	s.setSkipWorkerJobs(t)

	const expectedCursor = "test-sync-cursor"

	s.mockDEPResponse(t.Name(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		encoder := json.NewEncoder(w)
		switch r.URL.Path {
		case "/session":
			_ = encoder.Encode(map[string]string{"auth_session_token": "xyz"})
		case "/profile":
			_ = encoder.Encode(godep.ProfileResponse{ProfileUUID: uuid.New().String()})
		case "/server/devices":
			_ = encoder.Encode(godep.DeviceResponse{
				Devices: []godep.Device{
					{SerialNumber: uuid.New().String(), Model: "MacBook Pro", OS: "osx", OpType: "added"},
				},
			})
		case "/devices/sync":
			_ = encoder.Encode(godep.DeviceResponse{
				Cursor:  expectedCursor,
				Devices: []godep.Device{},
			})
		case "/profile/devices":
			_ = encoder.Encode(godep.ProfileResponse{})
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))

	s.runDEPSchedule()

	// Verify the cursor Apple returned was persisted to the DB.
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		var cursor string
		err := sqlx.GetContext(ctx, q, &cursor, `SELECT syncer_cursor FROM nano_dep_names WHERE name = ?`, t.Name())
		require.NoError(t, err)
		require.Equal(t, expectedCursor, cursor)
		return nil
	})
}

func (s *integrationMDMTestSuite) TestBlockedEndpointsForABOnlyACMEConfig() {
	t := s.T()

	originalAppCfg, err := s.ds.AppConfig(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, s.ds.SaveAppConfig(context.Background(), originalAppCfg))
	})

	getUserStatusCode := func(isBlocked bool, unblockedStatus int) int {
		if isBlocked {
			return http.StatusForbidden
		}

		return unblockedStatus
	}
	assertUserFacingResponse := func(t *testing.T, resp *http.Response, isBlocked bool) {
		// Every request validates the status code, so no need to do it here.
		if isBlocked {
			errorMsg := extractServerErrorText(resp.Body)
			expectedErr := fleet.ABOnlyEnrollmentForbiddenError{}
			assert.Contains(t, errorMsg, expectedErr.Error())
		}
	}

	getAdminStatusCode := func(isBlocked bool, unblockedStatus int) int {
		if isBlocked {
			return http.StatusBadRequest
		}

		return unblockedStatus
	}
	assertAdminFacingResponse := func(t *testing.T, resp *http.Response, isBlocked bool) {
		// Every request validates the status code, so no need to do it here.
		if isBlocked {
			errorMsg := extractServerErrorText(resp.Body)
			assert.Contains(t, errorMsg, fleet.AdminOnlyEnrollmentForbiddenErrMsg)
		}
	}

	deviceInfo := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PRODUCT</key>
	<string>iPhone</string>
	<key>SERIAL</key>
	<string>foo</string>
	<key>UDID</key>
	<string></string>
	<key>VERSION</key>
	<string></string>
</dict>
</plist>`)
	signedDeviceInfo, _, _ := s.getSignedOTAEnrollmentBody(t, deviceInfo)

	// setup team with enroll secret
	enrollSecret := "team"
	team, err := s.ds.NewTeam(t.Context(), &fleet.Team{Name: "team", Secrets: []*fleet.EnrollSecret{{Secret: enrollSecret}}})
	require.NoError(t, err)

	// setup host so we can do device authenticated endpoints
	host, err := s.ds.NewHost(t.Context(), &fleet.Host{TeamID: &team.ID, Platform: "darwin"})
	require.NoError(t, err)

	// Mint a fresh device auth token
	s.DoRaw("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/device_url", host.ID), nil, http.StatusOK)
	authToken, err := s.ds.GetDeviceAuthToken(t.Context(), host.ID)
	require.NoError(t, err)

	// setup automatic enrollment profile to get a token
	depProfileToken := "fake-dep-token" // nolint:gosec // test credential
	_, err = s.ds.NewMDMAppleEnrollmentProfile(t.Context(), fleet.MDMAppleEnrollmentProfilePayload{
		Type:       fleet.MDMAppleEnrollmentTypeAutomatic,
		DEPProfile: new(json.RawMessage(`{}`)),
		Token:      depProfileToken,
	})
	require.NoError(t, err)

	for _, isBlocked := range []bool{true, false} {
		t.Run(fmt.Sprintf("blocked=%v", isBlocked), func(t *testing.T) {
			appCfg, err := s.ds.AppConfig(t.Context())
			require.NoError(t, err)

			appCfg.MDM.AppleRequireHardwareAttestation = isBlocked
			appCfg.MDM.OnlyAllowAppleBusinessEnrollment = isBlocked
			require.Equal(t, isBlocked, appCfg.MDM.IsAppleMDMSCEPBlocked())
			require.NoError(t, s.ds.SaveAppConfig(t.Context(), appCfg))

			// we hit CA Caps and CA Cert to verify the middleware on all endpoints is blocking.
			// PKIOperation requires additional setup to verify, but it's under the same middleware.
			resp := s.DoRaw("GET", apple_mdm.SCEPPath, nil, getUserStatusCode(isBlocked, http.StatusOK), "operation", "GetCACaps")
			assertUserFacingResponse(t, resp, isBlocked)
			resp = s.DoRaw("GET", apple_mdm.SCEPPath, nil, getUserStatusCode(isBlocked, http.StatusOK), "operation", "GetCACert")
			assertUserFacingResponse(t, resp, isBlocked)

			resp = s.DoRaw("GET", "/api/latest/fleet/enrollment_profiles/ota", nil, getUserStatusCode(isBlocked, http.StatusOK), "enroll_secret", enrollSecret)
			assertUserFacingResponse(t, resp, isBlocked)

			// Both requests return 403 forbidden here, but the following assert makes sure the blocked is the AB only blocked, the other forbidden is due to missing ceritficates,
			// but it means we passed the blocked check.
			resp = s.DoRaw("POST", "/api/latest/fleet/ota_enrollment", signedDeviceInfo, getUserStatusCode(isBlocked, http.StatusForbidden), "enroll_secret", enrollSecret)
			assertUserFacingResponse(t, resp, isBlocked)

			// unblocked returns 401 with a redirect
			apple_mdm.SetMachineInfoVerificationForTest(t, false)
			resp = s.DoRawNoAuth("POST", "/api/mdm/apple/account_driven_enroll", signedDeviceInfo, getUserStatusCode(isBlocked, http.StatusUnauthorized))
			assertUserFacingResponse(t, resp, isBlocked)
			if !isBlocked {
				assert.Contains(t, resp.Header.Get("Www-Authenticate"), `method="apple-as-web"`)
			}
			resp = s.DoRawNoAuth("POST", "/api/mdm/apple/account_driven_enroll/fake-token", signedDeviceInfo, getUserStatusCode(isBlocked, http.StatusUnauthorized))
			assertUserFacingResponse(t, resp, isBlocked)
			if !isBlocked {
				assert.Contains(t, resp.Header.Get("Www-Authenticate"), `method="apple-as-web"`)
			}

			// WithAuth means we hit the to grab the profile, looking for an ADUE challenge, 404 on non-blocked is a good indicator we skipped the block.
			resp = s.DoRaw("POST", "/api/mdm/apple/account_driven_enroll", signedDeviceInfo, getUserStatusCode(isBlocked, http.StatusNotFound))
			assertUserFacingResponse(t, resp, isBlocked)
			resp = s.DoRaw("POST", "/api/mdm/apple/account_driven_enroll/fake-token", signedDeviceInfo, getUserStatusCode(isBlocked, http.StatusNotFound))
			assertUserFacingResponse(t, resp, isBlocked)

			resp = s.DoRaw("GET", "/api/latest/fleet/enrollment_profiles/manual", nil, getAdminStatusCode(isBlocked, http.StatusOK))
			assertAdminFacingResponse(t, resp, isBlocked)

			resp = s.DoRawNoAuth("GET", fmt.Sprintf("/api/latest/fleet/device/%s/mdm/apple/manual_enrollment_profile", authToken), nil, getUserStatusCode(isBlocked, http.StatusOK))
			assertUserFacingResponse(t, resp, isBlocked)

			resp = s.DoRawNoAuth("GET", "/mdm/apple/service_discovery", nil, getUserStatusCode(isBlocked, http.StatusOK))
			assertUserFacingResponse(t, resp, isBlocked)
			resp = s.DoRawNoAuth("GET", "/mdm/apple/service_discovery/fake-token", nil, getUserStatusCode(isBlocked, http.StatusOK))
			assertUserFacingResponse(t, resp, isBlocked)

			// hit /enroll page and verify on the returned enroll page.
			resp = s.DoRawNoAuth("GET", "/enroll", nil, http.StatusOK)
			require.Equal(t, "text/html; charset=utf-8", resp.Header.Get("Content-Type"))
			// assert it contains the content we expect
			defer resp.Body.Close()
			bodyBytes, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			bodyString := string(bodyBytes)
			assert.Contains(t, bodyString, fmt.Sprintf(`const IS_APPLE_MANUAL_ENROLLMENT_BLOCKED = "%t" == "true"`, isBlocked))

			// a serial with no DEP assignment is rejected by the automatic enrollment
			// endpoint regardless of this setting
			encodedSigned := base64.StdEncoding.EncodeToString(signedDeviceInfo)
			resp = s.DoRawWithHeaders("GET", "/api/mdm/apple/enroll", nil, http.StatusForbidden, map[string]string{
				"x-apple-aspen-deviceinfo": encodedSigned,
			}, "token", depProfileToken)
			require.NoError(t, resp.Body.Close())
			resp = s.DoRawWithHeaders("POST", "/api/mdm/apple/enroll", nil, http.StatusForbidden, map[string]string{
				"x-apple-aspen-deviceinfo": encodedSigned,
			}, "token", depProfileToken)
			require.NoError(t, resp.Body.Close())
		})
	}
}
