package service

import (
	"context"
	"crypto/x509"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/fleetdbase"
	"github.com/fleetdm/fleet/v4/pkg/mdm/mdmtest"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/mobileconfig"
	"github.com/fleetdm/fleet/v4/server/mdm/microsoft/syncml"
	"github.com/fleetdm/fleet/v4/server/mdm/nanodep/godep"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/push"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	micromdm "github.com/micromdm/micromdm/mdm/mdm"
	"github.com/micromdm/plist"
	"github.com/smallstep/pkcs7"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// NOTE: the mantra for lifecycle events is:
//   - Noah: When MDM is turned on, install fleetd, bootstrap package (if DEP),
//     and profiles. Don't clear host vitals (everything you see on the Host
//     details page)
//   - Noah: On re-enrollment, don't clear host vitals.
//   - Noah: On lock and wipe, don't clear host vitals.
//   - Noah: On delete, clear host vitals.

// NOTE: ADE lifecycle events are part of the integration_mdm_dep_test.go file

type mdmLifecycleAssertion[T any] func(t *testing.T, host *fleet.Host, device T)

func (s *integrationMDMTestSuite) TestTurnOnLifecycleEventsApple() {
	t := s.T()
	s.setSkipWorkerJobs(t)
	s.setupLifecycleSettings()

	testCases := []struct {
		Name   string
		Action mdmLifecycleAssertion[*mdmtest.TestAppleMDMClient]
	}{
		{
			"wiped host turns on MDM",
			func(t *testing.T, host *fleet.Host, device *mdmtest.TestAppleMDMClient) {
				s.Do(
					"POST",
					fmt.Sprintf("/api/latest/fleet/hosts/%d/wipe", host.ID),
					nil,
					http.StatusOK,
				)

				cmd, err := device.Idle()
				require.NoError(t, err)
				for cmd != nil {
					cmd, err = device.Acknowledge(cmd.CommandUUID)
					require.NoError(t, err)
				}

				require.NoError(t, device.Enroll())
			},
		},
		{
			"locked host turns on MDM",
			func(t *testing.T, host *fleet.Host, device *mdmtest.TestAppleMDMClient) {
				s.Do(
					"POST",
					fmt.Sprintf("/api/latest/fleet/hosts/%d/lock", host.ID),
					nil,
					http.StatusOK,
				)

				cmd, err := device.Idle()
				require.NoError(t, err)
				for cmd != nil {
					cmd, err = device.Acknowledge(cmd.CommandUUID)
					require.NoError(t, err)
				}

				require.NoError(t, device.Enroll())
			},
		},
		{
			"host turns on MDM features out of the blue",
			func(t *testing.T, host *fleet.Host, device *mdmtest.TestAppleMDMClient) {
				require.NoError(t, device.Enroll())
			},
		},
		{
			"IT admin turns off MDM for a host via the UI then host turns on MDM",
			func(t *testing.T, host *fleet.Host, device *mdmtest.TestAppleMDMClient) {
				originalPushMock := s.pushProvider.PushFunc
				defer func() { s.pushProvider.PushFunc = originalPushMock }()

				s.pushProvider.PushFunc = func(ctx context.Context, pushes []*mdm.Push) (map[string]*push.Response, error) {
					res, err := mockSuccessfulPush(ctx, pushes)
					require.NoError(t, err)
					err = device.Checkout()
					require.NoError(t, err)
					return res, err
				}

				s.Do(
					"DELETE",
					fmt.Sprintf("/api/latest/fleet/hosts/%d/mdm", host.ID),
					nil,
					http.StatusNoContent,
				)

				require.NoError(t, device.Enroll())
			},
		},
		{
			"host is deleted then turns on MDM",
			func(t *testing.T, host *fleet.Host, device *mdmtest.TestAppleMDMClient) {
				var delResp deleteHostResponse
				s.DoJSON(
					"DELETE",
					fmt.Sprintf("/api/latest/fleet/hosts/%d", host.ID),
					nil,
					http.StatusOK,
					&delResp,
				)

				dupeClient := mdmtest.NewTestMDMClientAppleDirect(
					mdmtest.AppleEnrollInfo{
						SCEPChallenge: s.scepChallenge,
						SCEPURL:       s.server.URL + apple_mdm.SCEPPath,
						MDMURL:        s.server.URL + apple_mdm.MDMPath,
					}, "MacBookPro16,1",
				)
				dupeClient.UUID = device.UUID
				dupeClient.SerialNumber = device.SerialNumber
				dupeClient.Model = device.Model
				require.NoError(t, dupeClient.Enroll())

				*device = *dupeClient
			},
		},
		{
			"host is deleted in bulk then turns on MDM",
			func(t *testing.T, host *fleet.Host, device *mdmtest.TestAppleMDMClient) {
				req := deleteHostsRequest{
					IDs: []uint{host.ID},
				}
				resp := deleteHostsResponse{}
				s.DoJSON("POST", "/api/latest/fleet/hosts/delete", req, http.StatusOK, &resp)

				dupeClient := mdmtest.NewTestMDMClientAppleDirect(
					mdmtest.AppleEnrollInfo{
						SCEPChallenge: s.scepChallenge,
						SCEPURL:       s.server.URL + apple_mdm.SCEPPath,
						MDMURL:        s.server.URL + apple_mdm.MDMPath,
					}, "MacBookPro16,1",
				)
				dupeClient.UUID = device.UUID
				dupeClient.SerialNumber = device.SerialNumber
				dupeClient.Model = device.Model
				require.NoError(t, dupeClient.Enroll())

				*device = *dupeClient
			},
		},
		{
			"host is deleted then osquery enrolls then turns on MDM",
			func(t *testing.T, host *fleet.Host, device *mdmtest.TestAppleMDMClient) {
				var delResp deleteHostResponse
				s.DoJSON(
					"DELETE",
					fmt.Sprintf("/api/latest/fleet/hosts/%d", host.ID),
					nil,
					http.StatusOK,
					&delResp,
				)

				var err error
				host.OsqueryHostID = ptr.String(t.Name())
				host, err = s.ds.NewHost(context.Background(), host)
				require.NoError(t, err)

				setOrbitEnrollment(t, host, s.ds)
				deviceToken := uuid.NewString()
				err = s.ds.SetOrUpdateDeviceAuthToken(context.Background(), host.ID, deviceToken)
				require.NoError(t, err)

				device.SetDesktopToken(deviceToken)
				require.NoError(t, device.Enroll())
			},
		},
	}

	assertAction := func(t *testing.T, host *fleet.Host, device *mdmtest.TestAppleMDMClient, action mdmLifecycleAssertion[*mdmtest.TestAppleMDMClient]) {
		fCmds, fSumm, fHostMDM := s.recordAppleHostStatus(host, device)

		action(t, host, device)

		// reload the host by identifier, tests might
		// delete hosts and create new records with different IDs
		var err error
		host, err = s.ds.HostByIdentifier(t.Context(), device.UUID)
		require.NoError(t, err)

		sCmds, sSumm, sHostMDM := s.recordAppleHostStatus(host, device)

		// post asssertions
		require.ElementsMatch(t, fCmds, sCmds)
		require.Equal(t, fSumm, sSumm)
		require.Equal(t, fHostMDM, sHostMDM)
	}

	for _, tt := range testCases {
		t.Run(tt.Name, func(t *testing.T) {
			t.Run("manual enrollment", func(t *testing.T) {
				host, device := createHostThenEnrollMDM(s.ds, s.server.URL, t)
				assertAction(t, host, device, tt.Action)
			})

			t.Run("automatic enrollment", func(t *testing.T) {
				device := mdmtest.NewTestMDMClientAppleDEP(s.server.URL, "")
				s.enableABM(t.Name())
				s.mockDEPResponse(t.Name(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(http.StatusOK)
					encoder := json.NewEncoder(w)
					switch r.URL.Path {
					case "/session":
						_, _ = w.Write([]byte(`{"auth_session_token": "xyz"}`))
					case "/profile":
						err := encoder.Encode(godep.ProfileResponse{ProfileUUID: "abc"})
						require.NoError(t, err)
					case "/profile/devices":
						err := encoder.Encode(godep.ProfileResponse{
							ProfileUUID: "abc",
							Devices:     map[string]string{},
						})
						require.NoError(t, err)
					case "/server/devices", "/devices/sync":
						err := encoder.Encode(godep.DeviceResponse{
							Devices: []godep.Device{
								{
									SerialNumber: device.SerialNumber,
									Model:        device.Model,
									OS:           "osx",
									OpType:       "added",
								},
							},
						})
						require.NoError(t, err)
					}
				}))

				s.runDEPSchedule()
				depURLToken := loadEnrollmentProfileDEPToken(t, s.ds)
				device.SetDEPToken(depURLToken)
				var err error
				host, err := s.ds.HostByIdentifier(context.Background(), device.SerialNumber)
				require.NoError(t, err)
				require.NoError(t, device.Enroll())

				assertAction(t, host, device, tt.Action)
			})
		})
	}
}

func (s *integrationMDMTestSuite) TestTurnOnLifecycleEventsWindows() {
	t := s.T()
	s.setupLifecycleSettings()

	// A host comes back from a wipe or a reset the same way: the command is acknowledged, then fleetd reports it
	// un-enrolled and it turns MDM on again.
	wipedHostTurnsOnMDM := func(action, node string) mdmLifecycleAssertion[*mdmtest.TestWindowsMDMClient] {
		return func(t *testing.T, host *fleet.Host, device *mdmtest.TestWindowsMDMClient) {
			s.Do("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/%s", host.ID, action), nil, http.StatusOK)

			status, err := s.ds.GetHostLockWipeStatus(t.Context(), host)
			require.NoError(t, err)

			cmds, err := device.StartManagementSession()
			require.NoError(t, err)

			// two status + the wipe command we enqueued
			require.Len(t, cmds, 3)
			wipeCmd := cmds[status.WipeMDMCommand.CommandUUID]
			require.NotNil(t, wipeCmd)
			require.Equal(t, fleet.CmdExec, wipeCmd.Verb)
			require.Len(t, wipeCmd.Cmd.Items, 1)
			require.Equal(t, "./Device/Vendor/MSFT/RemoteWipe/"+node, *wipeCmd.Cmd.Items[0].Target)

			msgID, err := device.GetCurrentMsgID()
			require.NoError(t, err)

			device.AppendResponse(fleet.SyncMLCmd{
				XMLName: xml.Name{Local: fleet.CmdStatus},
				MsgRef:  &msgID,
				CmdRef:  &status.WipeMDMCommand.CommandUUID,
				Cmd:     new("Exec"),
				Data:    new("200"),
				Items:   nil,
				CmdID:   fleet.CmdID{Value: uuid.NewString()},
			})
			cmds, err = device.SendResponse()
			require.NoError(t, err)
			// the ack of the message should be the only returned command
			require.Len(t, cmds, 1)

			// Simulate the host having fleetd installed and reporting back in as un-enrolled
			mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(t.Context(), `
              UPDATE host_mdm
              SET enrolled = 0, server_url = ''
              WHERE host_id = ?
	`, host.ID)
				return err
			})

			// re-enroll
			require.NoError(t, device.Enroll())

			status, err = s.ds.GetHostLockWipeStatus(t.Context(), host)
			require.NoError(t, err)
			require.False(t, status.IsWiped(), "re-enrolling in MDM clears the wiped status")
			var wipeRefs int
			mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
				return sqlx.GetContext(t.Context(), q, &wipeRefs,
					`SELECT COUNT(*) FROM host_mdm_actions WHERE host_id = ? AND wipe_ref IS NOT NULL`, host.ID)
			})
			require.Zero(t, wipeRefs, "re-enrolling in MDM clears the wipe reference")
		}
	}

	testCases := []struct {
		Name   string
		Action mdmLifecycleAssertion[*mdmtest.TestWindowsMDMClient]
		// Background: assertAction records one management session before the action (fCmds) and one after (sCmds)
		// and requires them equal. Each session CONSUMES the commands it receives. Enrolling a host queues its
		// profile installs immediately (per-host reconciler), so test setup leaves a one-time batch of installs in
		// the queue, and whichever session runs first eats it.
		//
		// DrainEnrollBacklog=true runs one extra throwaway session before recording. Set it for actions that do NOT
		// (re-)enroll: there, the pre-action session would consume the enroll-time installs (fCmds=statuses+installs),
		// the action queues nothing, and the post-action session comes up short (sCmds=statuses only). Draining first
		// makes both sessions observe the steady state.
		//
		// Leave it false for actions that DO re-enroll (e.g. delete + re-enroll): re-enrollment queues the same
		// installs again, so fCmds (enroll delivery) equaling sCmds (re-enroll delivery) is exactly the lifecycle
		// invariant the test exists to prove. Draining would turn that into statuses-vs-installs and fail spuriously.
		DrainEnrollBacklog bool
	}{
		{"wiped host turns on MDM", wipedHostTurnsOnMDM("wipe", fleet.WindowsRemoteWipeProtected), false},
		{"wiped host turns on MDM after a reset", wipedHostTurnsOnMDM("reset", fleet.WindowsRemoteWipePersistProvisionedData), false},
		{
			"locked host turns on MDM",
			func(t *testing.T, host *fleet.Host, device *mdmtest.TestWindowsMDMClient) {
				s.Do(
					"POST",
					fmt.Sprintf("/api/latest/fleet/hosts/%d/lock", host.ID),
					nil,
					http.StatusOK,
				)

				status, err := s.ds.GetHostLockWipeStatus(context.Background(), host)
				require.NoError(t, err)

				var orbitScriptResp fleet.OrbitPostScriptResultResponse
				s.DoJSON(
					"POST",
					"/api/fleet/orbit/scripts/result",
					json.RawMessage(
						fmt.Sprintf(
							`{"orbit_node_key": %q, "execution_id": %q, "exit_code": 0, "output": "ok"}`,
							*host.OrbitNodeKey,
							status.LockScript.ExecutionID,
						),
					),
					http.StatusOK,
					&orbitScriptResp,
				)

				// Simulate the host having fleetd installed after being wiped and reporting back in as un-enrolled
				mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
					_, err := q.ExecContext(context.Background(), `
	              UPDATE host_mdm
	              SET enrolled = 0, server_url = ''
	              WHERE host_id = ?
		`, host.ID)
					return err
				})

				require.NoError(t, device.Enroll())
			},
			false,
		},
		{
			"host turns on MDM features out of the blue",
			func(t *testing.T, host *fleet.Host, device *mdmtest.TestWindowsMDMClient) {
				if strings.Contains(t.Name(), "automatic") {
					require.NoError(t, device.Enroll())
				} else {
					// A programatically-enrolled host that randomly turns on MDM after already enabled will get a SOAP fault
					require.Error(t, device.Enroll())
				}
			},
			true, // action does not re-enroll, so consume the enroll-time backlog before recording
		},
		{
			"host is deleted then osquery enrolls then turns on MDM",
			func(t *testing.T, host *fleet.Host, device *mdmtest.TestWindowsMDMClient) {
				var delResp deleteHostResponse
				s.DoJSON(
					"DELETE",
					fmt.Sprintf("/api/latest/fleet/hosts/%d", host.ID),
					nil,
					http.StatusOK,
					&delResp,
				)

				var err error
				host.OsqueryHostID = ptr.String(t.Name())
				host, err = s.ds.NewHost(context.Background(), host)
				require.NoError(t, err)

				orbitKey := setOrbitEnrollment(t, host, s.ds)
				host.OrbitNodeKey = &orbitKey
				if !strings.Contains(device.TokenIdentifier, "@") {
					device.TokenIdentifier = orbitKey
				}
				device.HardwareID = host.UUID
				device.DeviceID = host.UUID

				require.NoError(t, device.Enroll())
			},
			false,
		},
	}

	assertAction := func(t *testing.T, host *fleet.Host, device *mdmtest.TestWindowsMDMClient, action mdmLifecycleAssertion[*mdmtest.TestWindowsMDMClient]) {
		fCmds, fSumm, fHostMDM := s.recordWindowsHostStatus(host, device)

		action(t, host, device)

		// reload the host by identifier, tests might
		// delete hosts and create new records with different IDs
		var err error
		host, err = s.ds.HostByIdentifier(context.Background(), host.UUID)
		require.NoError(t, err)

		sCmds, sSumm, sHostMDM := s.recordWindowsHostStatus(host, device)

		// post asssertions
		require.Len(t, sCmds, len(fCmds))
		require.ElementsMatch(t, fCmds, sCmds)
		require.Equal(t, fSumm, sSumm)
		require.Equal(t, fHostMDM, sHostMDM)
	}

	for _, tt := range testCases {
		t.Run(tt.Name, func(t *testing.T) {
			t.Run("programmatic enrollment", func(t *testing.T) {
				host, device := createWindowsHostThenEnrollMDM(s.ds, s.server.URL, t)
				err := s.ds.SetOrUpdateMDMData(context.Background(), host.ID, false, true, s.server.URL, false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
				require.NoError(t, err)
				if tt.DrainEnrollBacklog {
					s.recordWindowsHostStatus(host, device)
				}
				assertAction(t, host, device, tt.Action)
			})

			t.Run("automatic enrollment", func(t *testing.T) {
				if strings.Contains(tt.Name, "wipe") {
					t.Skip("wipe tests are not supported for windows automatic enrollment until we fix #TODO")
				}

				tenantID := uuid.New().String()

				acResp := appConfigResponse{}
				s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{ "mdm": { "windows_entra_tenant_ids": ["`+tenantID+`"] } }`), http.StatusOK, &acResp)

				err := s.ds.ApplyEnrollSecrets(context.Background(), nil, []*fleet.EnrollSecret{{Secret: t.Name()}})
				require.NoError(t, err)

				host := createOrbitEnrolledHost(t, "windows", "windows_automatic", s.ds)

				azureMail := "foo.bar.baz@example.com"
				device := mdmtest.NewTestMDMClientWindowsAutomatic(s.server.URL, azureMail, mdmtest.TestWindowsMDMClientWithSigningKeyAndTenantID(s.jwtSigningKey, defaultFakeJWTKeyID, tenantID))
				device.HardwareID = host.UUID
				device.DeviceID = host.UUID
				require.NoError(t, device.Enroll())

				err = s.ds.SetOrUpdateMDMData(context.Background(), host.ID, false, true, s.server.URL, false, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
				require.NoError(t, err)

				if tt.DrainEnrollBacklog {
					s.recordWindowsHostStatus(host, device)
				}
				assertAction(t, host, device, tt.Action)
			})
		})
	}
}

// Hardcode response type because we are using a custom json marshaling so
// using getHostMDMResponse fails with "JSON unmarshaling is not supported for HostMDM".
type jsonMDM struct {
	EnrollmentStatus string `json:"enrollment_status"`
	ServerURL        string `json:"server_url"`
	Name             string `json:"name,omitempty"`
	ID               *uint  `json:"id,omitempty"`
}
type getHostMDMResponseTest struct {
	HostMDM *jsonMDM
	Err     error `json:"error,omitempty"`
}

func (s *integrationMDMTestSuite) recordWindowsHostStatus(
	host *fleet.Host,
	device *mdmtest.TestWindowsMDMClient,
) ([]fleet.ProtoCmdOperation, getHostMDMSummaryResponse, getHostMDMResponseTest) {
	t := s.T()

	var recordedCmds []fleet.ProtoCmdOperation
	cmds, err := device.StartManagementSession()
	require.NoError(t, err)

	msgID, err := device.GetCurrentMsgID()
	require.NoError(t, err)
	euaTokenRe := regexp.MustCompile(`EUA_TOKEN="[^"]*"`)
	for _, c := range cmds {
		cmdID := c.Cmd.CmdID
		status := syncml.CmdStatusOK
		device.AppendResponse(fleet.SyncMLCmd{
			XMLName: xml.Name{Local: fleet.CmdStatus},
			MsgRef:  &msgID,
			CmdRef:  &cmdID.Value,
			Cmd:     ptr.String(c.Verb),
			Data:    &status,
			Items:   nil,
			CmdID:   fleet.CmdID{Value: uuid.NewString()},
		})
		c.Cmd.CmdID.Value = ""
		c.Cmd.CmdRef = nil
		for i := range c.Cmd.Items {
			if c.Cmd.Items[i].Data != nil {
				c.Cmd.Items[i].Data.Content = euaTokenRe.ReplaceAllString(
					c.Cmd.Items[i].Data.Content, `EUA_TOKEN="<redacted>"`,
				)
			}
		}
		recordedCmds = append(recordedCmds, c)
	}

	_, err = device.SendResponse()
	require.NoError(t, err)

	mdmAgg := getHostMDMSummaryResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts/summary/mdm", nil, http.StatusOK, &mdmAgg)

	ghr := getHostMDMResponseTest{}
	s.DoJSON(
		"GET",
		fmt.Sprintf("/api/latest/fleet/hosts/%d/mdm", host.ID),
		nil,
		http.StatusOK,
		&ghr,
	)

	return recordedCmds, mdmAgg, ghr
}

func (s *integrationMDMTestSuite) recordAppleHostStatus(
	host *fleet.Host,
	device *mdmtest.TestAppleMDMClient,
) ([]*micromdm.CommandPayload, getHostMDMSummaryResponse, getHostMDMResponseTest) {
	t := s.T()

	// ensure fleet profiles
	s.awaitTriggerProfileSchedule(t)
	// run worker to process the enroll request
	s.awaitRunAppleMDMWorkerSchedule()
	s.runWorkerUntilDone()

	var cmds []*micromdm.CommandPayload

	cmd, err := device.Idle()
	require.NoError(t, err)
	for cmd != nil {
		var fullCmd micromdm.CommandPayload

		// command uuid is a random value, we only care that's set
		require.NotEmpty(t, cmd.CommandUUID)

		// strip the signature of the profiles so they can be easily compared
		if cmd.Command.RequestType == "InstallProfile" {
			require.NoError(t, plist.Unmarshal(cmd.Raw, &fullCmd))
			fullCmd.CommandUUID = ""
			p7, err := pkcs7.Parse(fullCmd.Command.InstallProfile.Payload)
			require.NoError(t, err)
			fullCmd.Command.InstallProfile.Payload = p7.Content
		}
		cmds = append(cmds, &fullCmd)

		cmd, err = device.Acknowledge(cmd.CommandUUID)
		require.NoError(t, err)
	}

	mdmAgg := getHostMDMSummaryResponse{}
	s.DoJSON("GET", "/api/latest/fleet/hosts/summary/mdm", nil, http.StatusOK, &mdmAgg)

	ghr := getHostMDMResponseTest{}
	s.DoJSON(
		"GET",
		fmt.Sprintf("/api/latest/fleet/hosts/%d/mdm", host.ID),
		nil,
		http.StatusOK,
		&ghr,
	)

	return cmds, mdmAgg, ghr
}

func (s *integrationMDMTestSuite) setupLifecycleSettings() {
	t := s.T()
	ctx := context.Background()
	// add bootstrap package
	_ = s.ds.DeleteMDMAppleBootstrapPackage(ctx, 0)
	bp, err := os.ReadFile(filepath.Join("testdata", "bootstrap-packages", "signed.pkg"))
	require.NoError(t, err)
	s.uploadBootstrapPackage(
		&fleet.MDMAppleBootstrapPackage{Bytes: bp, Name: "pkg.pkg", TeamID: 0},
		http.StatusOK,
		"",
		false,
	)

	// enable disk encryption on every platform (the deprecated flat toggle
	// fans out to all per-platform settings)
	acResp := appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
	  "mdm": { "enable_disk_encryption": true }
  }`), http.StatusOK, &acResp)
	require.True(t, acResp.MDM.EnableDiskEncryption.Value)

	// add profiles (windows, mac)
	s.Do(
		"POST",
		"/api/v1/fleet/mdm/profiles/batch",
		batchSetMDMProfilesRequest{Profiles: []fleet.MDMProfileBatchPayload{
			{Name: "N1", Contents: mobileconfigForTest("N1", "I1")},
			{Name: "N2", Contents: syncMLForTest("./Foo/Bar")},
			{Name: "N3", Contents: declarationForTest("D1")},
		}},
		http.StatusNoContent,
	)
}

// Host is renewing SCEP certificates
func (s *integrationMDMTestSuite) TestLifecycleSCEPCertExpiration() {
	t := s.T()
	ctx := context.Background()
	s.setSkipWorkerJobs(t)

	// helper functions
	getEnrollRef := func(hostUUID string) string {
		var foundRef string
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &foundRef, `
	              SELECT fleet_enroll_ref FROM host_mdm
	              WHERE host_id = (SELECT id FROM hosts WHERE uuid = ?)
		`, hostUUID)
		})
		return foundRef
	}

	existsRefetchCmd := func(hostUUID string) bool {
		var foundRefetchCmd bool
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &foundRefetchCmd, `
	              SELECT 1 FROM host_mdm_commands
	              WHERE host_id = (SELECT id FROM hosts WHERE uuid = ?)
	              AND command_type = 'REFETCH-DEVICE-'
		`, hostUUID)
		})
		return foundRefetchCmd
	}

	getRenewCmdUUID := func(hostUUID string) sql.NullString {
		var renewCmdUUID sql.NullString
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &renewCmdUUID, `
	              SELECT renew_command_uuid FROM nano_cert_auth_associations WHERE id = ?
		`, hostUUID)
		})
		return renewCmdUUID
	}

	reportResultsRefetchCmds := func(device *mdmtest.TestAppleMDMClient) {
		var gotRefetchCmd *micromdm.CommandPayload
		gotCmdTypes := []string{}
		cmd, err := device.Idle()
		require.NoError(t, err)
		for cmd != nil {
			var fullCmd micromdm.CommandPayload
			require.NoError(t, plist.Unmarshal(cmd.Raw, &fullCmd))
			gotCmdTypes = append(gotCmdTypes, cmd.Command.RequestType)

			switch fullCmd.Command.RequestType {
			case "DeviceInformation":
				gotRefetchCmd = &fullCmd
				// respond with some basic info
				cmd, err = device.AcknowledgeDeviceInformation(device.UUID, cmd.CommandUUID, "Test iPad", "iPad Pro", "America/Los_Angeles")
				require.NoError(t, err)
				continue
			case "InstalledApplicationList":
				// respond with empty list
				cmd, err = device.AcknowledgeInstalledApplicationList(device.UUID, cmd.CommandUUID, []fleet.Software{})
				require.NoError(t, err)
				continue
			case "CertificateList":
				// respond with empty list
				cmd, err = device.AcknowledgeCertificateList(device.UUID, cmd.CommandUUID, []*x509.Certificate{})
				require.NoError(t, err)
				continue
			default:
				t.Fatalf("unexpected command: %s", fullCmd.Command.RequestType)
			}
		}
		require.Len(t, gotCmdTypes, 3) // expect DeviceInformation, InstalledApplicationList, CertificateList
		require.Contains(t, gotCmdTypes, "DeviceInformation")
		require.NotNil(t, gotRefetchCmd)
	}

	// grab global enroll secrets for later
	enrollSecrets, err := s.ds.GetEnrollSecrets(ctx, nil)
	require.NoError(t, err)
	require.NotEmpty(t, enrollSecrets)

	// ensure there's a token for automatic enrollments
	abmToken := s.enableABM(t.Name())

	// for our tests, we'll crete two ABM devices and some manual ones
	devices := []godep.Device{
		{SerialNumber: "serial-1", Model: "MacBook Pro", OS: "osx", OpType: "added"},
		{SerialNumber: "serial-2", Model: "MacBook Pro", OS: "osx", OpType: "added"},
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

	// pending DEP hosts now exist
	hostsBySerial := make(map[string]fleet.Host)
	for _, device := range devices {
		host, err := s.ds.HostByIdentifier(context.Background(), device.SerialNumber)
		require.NoError(t, err)
		require.NotNil(t, host)
		hostsBySerial[device.SerialNumber] = *host
	}

	// add a valid bootstrap package
	b, err := os.ReadFile(filepath.Join("testdata", "bootstrap-packages", "signed.pkg"))
	require.NoError(t, err)
	signedPkg := b
	s.uploadBootstrapPackage(&fleet.MDMAppleBootstrapPackage{Bytes: signedPkg, Name: "bs.pkg", TeamID: 0}, http.StatusOK, "", false)

	// add a device that's manually enrolled
	desktopToken := uuid.New().String()
	manualHost := createOrbitEnrolledHost(t, "darwin", "h1", s.ds)
	err = s.ds.SetOrUpdateDeviceAuthToken(context.Background(), manualHost.ID, desktopToken)
	require.NoError(t, err)
	manualEnrolledDevice := mdmtest.NewTestMDMClientAppleDesktopManual(s.server.URL, desktopToken)
	manualEnrolledDevice.UUID = manualHost.UUID
	manualEnrolledDevice.SerialNumber = manualHost.HardwareSerial
	err = manualEnrolledDevice.Enroll()
	require.NoError(t, err)

	// add devices that are automatically enrolled
	depURLToken := loadEnrollmentProfileDEPToken(t, s.ds)
	automaticEnrolledDevice := mdmtest.NewTestMDMClientAppleDEP(s.server.URL, depURLToken)
	automaticEnrolledDevice.SerialNumber = devices[0].SerialNumber
	require.NoError(t, automaticEnrolledDevice.Enroll())

	// add a device that's automatically enrolled with a server ref
	automaticEnrolledDeviceWithRef := mdmtest.NewTestMDMClientAppleDEP(s.server.URL, depURLToken)
	automaticEnrolledDeviceWithRef.SerialNumber = devices[1].SerialNumber
	require.NoError(t, automaticEnrolledDeviceWithRef.Enroll())
	require.NoError(
		t,
		s.ds.SetOrUpdateMDMData(
			ctx,
			hostsBySerial[devices[1].SerialNumber].ID,
			false,
			true,
			s.server.URL,
			true,
			fleet.WellKnownMDMFleet,
			"foo",
			fleet.PersonalEnrollmentTypeNone,
		),
	)
	require.NoError(t, err)

	// add a device that was migrated from a third party mdm via
	// "touchless" migration
	migratedHost := createOrbitEnrolledHost(t, "darwin", "h4", s.ds)
	migratedDevice := mdmtest.NewTestMDMClientAppleDesktopManual(s.server.URL, desktopToken)
	migratedDevice.UUID = migratedHost.UUID
	migratedDevice.SerialNumber = migratedHost.HardwareSerial
	err = migratedDevice.Enroll()
	require.NoError(t, err)
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `
	              UPDATE nano_enrollments
	              SET enrolled_from_migration = 1
	              WHERE id = ?
		`, migratedDevice.UUID)
		return err
	})

	// Add an account driven user enrollment device
	iPhoneHwModel := "iPhone14,2"
	iphoneUser := &fleet.MDMIdPAccount{
		Email:    "iphone_user@example.com",
		Fullname: "iPhone User",
		Username: "iphone_user@example.com",
	}
	err = s.ds.InsertMDMIdPAccount(ctx, iphoneUser)
	require.NoError(t, err)
	iphoneUser, err = s.ds.GetMDMIdPAccountByEmail(ctx, iphoneUser.Email)
	require.NoError(t, err)
	require.NotNil(t, iphoneUser)
	require.Equal(t, iphoneUser.Email, "iphone_user@example.com")

	originalServerURL := s.server.URL
	var acResp appConfigResponse
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(fmt.Sprintf(`{
			"server_settings": {
				"server_url": "https://localhost:8080"
			},
			"mdm": {
				"end_user_authentication": {
					"entity_id": "mdm.test.com",
					"idp_name": "SimpleSAML",
					"metadata_url": "%s"
				}
			}
		}`, testSAMLIDPMetadataURL)), http.StatusOK, &acResp)

	iPhoneBYODToken := s.LoginAccountDrivenEnrollUser("sso_user", "user123#", string(abmToken.EnrollmentURLToken))
	loc, err := iPhoneBYODToken.Location()
	require.NoError(t, err)
	require.NotNil(t, loc)
	require.True(t, strings.HasPrefix(loc.String(), "apple-remotemanagement-user-login://authentication-results?access-token="))
	accessToken := strings.Split(loc.String(), "apple-remotemanagement-user-login://authentication-results?access-token=")[1]

	acResp = appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
		"server_settings": {
			"server_url": "`+originalServerURL+`"
		}
	}`), http.StatusOK, &acResp)

	iPhoneMdmDevice := mdmtest.NewTestMDMClientAppleAccountDrivenUserEnrollment(
		s.server.URL,
		iPhoneHwModel,
		accessToken,
	)
	require.NoError(t, iPhoneMdmDevice.Enroll())
	assert.Equal(t, "sso_user@example.com", iPhoneMdmDevice.EnrollInfo.AssignedManagedAppleID)

	// add global profiles
	globalProfiles := [][]byte{
		mobileconfigForTest("N1", "I1"),
		mobileconfigForTest("N2", "I2"),
	}
	s.Do(
		"POST",
		"/api/v1/fleet/mdm/profiles/batch",
		appleProfilesBatchRequest(globalProfiles),
		http.StatusNoContent,
	)
	expectedProfiles := 4 // Fleetd configuration, Fleet root cert, N1, N2

	s.awaitTriggerProfileSchedule(t)
	s.awaitRunAppleMDMWorkerSchedule()

	ackAllCommands := func(mdmDevice *mdmtest.TestAppleMDMClient, wantFleetdInstall, wantBootstrapInstall bool) int {
		var count int
		var foundFleetdInstall, foundBootstrapInstall bool
		cmd, err := mdmDevice.Idle()
		require.NoError(t, err)
		for cmd != nil {
			if cmd.Command.RequestType == "DeclarativeManagement" {
				// skip declarative management commands
				cmd, err = mdmDevice.Acknowledge(cmd.CommandUUID)
				require.NoError(t, err)
				continue
			}

			var fullCmd micromdm.CommandPayload
			require.NoError(t, plist.Unmarshal(cmd.Raw, &fullCmd))
			count++

			switch cmd.Command.RequestType {
			case "InstallEnterpriseApplication":
				if murl := fullCmd.Command.InstallEnterpriseApplication.ManifestURL; murl != nil {
					require.Contains(t, *murl, fleetdbase.GetPKGManifestURL())
					foundFleetdInstall = true
				} else {
					manifest := fullCmd.Command.InstallEnterpriseApplication.Manifest
					require.NotNil(t, manifest)
					require.Len(t, manifest.ManifestItems, 1)
					require.Len(t, manifest.ManifestItems[0].Assets, 1)
					require.Contains(t, manifest.ManifestItems[0].Assets[0].URL, "/api/latest/fleet/bootstrap?token=")
					foundBootstrapInstall = true
				}
			case "InstallProfile":
				// ok
			default:
				t.Errorf("unexpected command: %s", cmd.Command.RequestType)
			}
			cmd, err = mdmDevice.Acknowledge(cmd.CommandUUID)
			require.NoError(t, err)
		}

		require.Equal(t, wantFleetdInstall, foundFleetdInstall)
		require.Equal(t, wantBootstrapInstall, foundBootstrapInstall)

		return count
	}

	// ack all commands to install profiles
	require.Equal(t, expectedProfiles+1, ackAllCommands(manualEnrolledDevice, true, false))
	require.Equal(t, expectedProfiles+2, ackAllCommands(automaticEnrolledDevice, true, true))
	require.Equal(t, expectedProfiles+2, ackAllCommands(automaticEnrolledDeviceWithRef, true, true))
	require.Equal(t, expectedProfiles+1, ackAllCommands(migratedDevice, true, false))
	require.Equal(t, expectedProfiles-1, ackAllCommands(iPhoneMdmDevice, false, false)) // one less profile because no iOS means no fleetd

	// simulate a device with two certificates by re-enrolling one of them
	err = manualEnrolledDevice.Enroll()
	require.NoError(t, err)

	s.awaitRunAppleMDMWorkerSchedule()
	s.runWorker()
	s.awaitTriggerProfileSchedule(t)
	require.Equal(t, expectedProfiles+1, ackAllCommands(manualEnrolledDevice, true, false)) // re-enrolled device gets the same commands as before
	require.Equal(t, 0, ackAllCommands(automaticEnrolledDevice, false, false))
	require.Equal(t, 0, ackAllCommands(automaticEnrolledDeviceWithRef, false, false))
	require.Equal(t, 0, ackAllCommands(migratedDevice, false, false))

	cert, key, err := generateCertWithAPNsTopic()
	require.NoError(t, err)
	fleetCfg := config.TestConfig()
	config.SetTestMDMConfig(s.T(), &fleetCfg, cert, key, "")
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	// run without expired certs, no command enqueued
	err = RenewSCEPCertificates(ctx, logger, s.ds, &fleetCfg, s.mdmCommander, s.acmeSvc)
	require.NoError(t, err)
	cmd, err := manualEnrolledDevice.Idle()
	require.NoError(t, err)
	require.Nil(t, cmd)

	cmd, err = automaticEnrolledDevice.Idle()
	require.NoError(t, err)
	require.Nil(t, cmd)

	cmd, err = automaticEnrolledDeviceWithRef.Idle()
	require.NoError(t, err)
	require.Nil(t, cmd)

	cmd, err = migratedDevice.Idle()
	require.NoError(t, err)
	require.Nil(t, cmd)

	cmd, err = iPhoneMdmDevice.Idle()
	require.NoError(t, err)
	require.Nil(t, cmd)

	expireCerts := func() {
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `
	              UPDATE nano_cert_auth_associations
	              SET cert_not_valid_after = DATE_SUB(CURDATE(), INTERVAL 1 YEAR)
	              WHERE id IN (?, ?, ?, ?, ?)
		`, manualHost.UUID, automaticEnrolledDevice.UUID, automaticEnrolledDeviceWithRef.UUID, migratedDevice.UUID, iPhoneMdmDevice.EnrollmentID())
			return err
		})
	}

	// expire all the certs we just created
	expireCerts()

	// generate a new config here so we can manipulate the certs.
	err = RenewSCEPCertificates(ctx, logger, s.ds, &fleetCfg, s.mdmCommander, s.acmeSvc)
	require.NoError(t, err)

	// deliveredRenewal holds the renewal command each device received, which it later renews with and acknowledges
	type renewal struct {
		cmdUUID string
		profile []byte
	}
	deliveredRenewal := map[*mdmtest.TestAppleMDMClient]renewal{}
	checkRenewCertCommand := func(device *mdmtest.TestAppleMDMClient, enrollRef string, wantProfile string, wantManagedAppleID string) {
		cmd, err := device.Idle()
		require.NoError(t, err)
		require.NotNil(t, cmd)
		require.Equal(t, "InstallProfile", cmd.Command.RequestType)
		renewCmdUUID := cmd.CommandUUID
		deliveredPayload := func(cmd *mdm.Command) []byte {
			var fullCmd micromdm.CommandPayload
			require.NoError(t, plist.Unmarshal(cmd.Raw, &fullCmd))
			return fullCmd.Command.InstallProfile.Payload
		}
		payload := deliveredPayload(cmd)

		// the stored command holds the placeholder, never a challenge
		var stored []byte
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &stored, `SELECT command FROM nano_commands WHERE command_uuid = ?`, renewCmdUUID)
		})
		require.Contains(t, string(stored), fleet.HostSecretPlaceholder(fleet.HostSecretSCEPChallenge))

		p7, err := pkcs7.Parse(payload)
		require.NoError(t, err)
		info, err := mdmtest.ParseEnrollmentProfile(p7.Content)
		require.NoError(t, err)
		deviceChannelID := device.UUID
		if wantManagedAppleID != "" {
			deviceChannelID = device.EnrollmentID()
		}
		var bound fleet.AppleSCEPChallengeInfo
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &bound, `SELECT purpose, host_uuid, hardware_serial, idp_account_uuid
				FROM mdm_apple_scep_challenges WHERE challenge = ?`, info.SCEPChallenge)
		})
		require.Equal(t, fleet.AppleSCEPChallengeInfo{Purpose: fleet.AppleMDMCertPurposeSCEPRenewal, UUID: &deviceChannelID}, bound)

		// deferring the command and getting it again returns the same challenge
		cmd, err = device.NotNow(renewCmdUUID)
		require.NoError(t, err)
		require.Nil(t, cmd)
		cmd, err = device.Idle()
		require.NoError(t, err)
		require.NotNil(t, cmd)
		require.Equal(t, renewCmdUUID, cmd.CommandUUID)
		redelivered, err := pkcs7.Parse(deliveredPayload(cmd))
		require.NoError(t, err)
		redeliveredInfo, err := mdmtest.ParseEnrollmentProfile(redelivered.Content)
		require.NoError(t, err)
		require.Equal(t, info.SCEPChallenge, redeliveredInfo.SCEPChallenge)

		if wantProfile == "" {
			s.verifyEnrollmentProfile(payload, enrollRef, wantManagedAppleID)
		} else {
			rootCA := x509.NewCertPool()
			assets, err := s.ds.GetAllMDMConfigAssetsByName(context.Background(), []fleet.MDMAssetName{
				fleet.MDMAssetCACert,
			}, nil)
			require.NoError(t, err)
			require.True(t, rootCA.AppendCertsFromPEM(assets[fleet.MDMAssetCACert].Value))
			require.NoError(t, p7.VerifyWithChain(rootCA))
			// the renewal profile is re-encoded, so compare it decoded
			var want, got map[string]any
			require.NoError(t, plist.Unmarshal([]byte(strings.ReplaceAll(wantProfile, fleet.FleetVarSilentMigrationSCEPChallenge.WithPrefix(), info.SCEPChallenge)), &want))
			require.NoError(t, plist.Unmarshal(p7.Content, &got))
			require.Equal(t, want, got)
		}
		deliveredRenewal[device] = renewal{cmdUUID: renewCmdUUID, profile: payload}

		// defer it again; the device acknowledges it only after renewing, like a real device
		cmd, err = device.NotNow(renewCmdUUID)
		require.NoError(t, err)
		require.Nil(t, cmd)
	}

	checkRenewCertCommand(manualEnrolledDevice, "", "", "")
	checkRenewCertCommand(automaticEnrolledDevice, "", "", "")
	checkRenewCertCommand(automaticEnrolledDeviceWithRef, "foo", "", "")
	checkRenewCertCommand(iPhoneMdmDevice, "", "", "sso_user@example.com")

	// migrated device doesn't receive any commands because
	// `FLEET_SILENT_MIGRATION_ENROLLMENT_PROFILE` is not set
	cmd, err = migratedDevice.Idle()
	require.NoError(t, err)
	require.Nil(t, cmd)

	// set the env var, and run the cron
	topic, err := apple_mdm.MDMPushCertTopic(ctx, s.ds)
	require.NoError(t, err)
	migrationProfile, err := apple_mdm.GenerateEnrollmentProfileMobileconfig("Previous MDM", s.getConfig().MDMUrl(),
		fleet.FleetVarSilentMigrationSCEPChallenge.WithPrefix(), topic, apple_mdm.MDMAccessRightAll, false)
	require.NoError(t, err)
	t.Setenv("FLEET_SILENT_MIGRATION_ENROLLMENT_PROFILE", base64.StdEncoding.EncodeToString(migrationProfile))
	err = RenewSCEPCertificates(ctx, logger, s.ds, &fleetCfg, s.mdmCommander, s.acmeSvc)
	require.NoError(t, err)
	checkRenewCertCommand(migratedDevice, "", string(migrationProfile), "")

	// another cron run shouldn't enqueue more commands: the pending renewal is the only one
	err = RenewSCEPCertificates(ctx, logger, s.ds, &fleetCfg, s.mdmCommander, s.acmeSvc)
	require.NoError(t, err)

	renewingDevices := []*mdmtest.TestAppleMDMClient{
		manualEnrolledDevice, automaticEnrolledDevice, automaticEnrolledDeviceWithRef, migratedDevice, iPhoneMdmDevice,
	}
	for _, d := range renewingDevices {
		cmd, err = d.Idle()
		require.NoError(t, err)
		require.NotNil(t, cmd)
		require.Equal(t, deliveredRenewal[d].cmdUUID, cmd.CommandUUID)
		cmd, err = d.NotNow(cmd.CommandUUID)
		require.NoError(t, err)
		require.Nil(t, cmd)
	}

	// Devices renew their SCEP cert with the renewal profile they were sent, using its per-host challenge, and then
	// acknowledge the renewal command with their new identity.
	for _, d := range renewingDevices {
		cmd, err = d.Renew(deliveredRenewal[d].cmdUUID, deliveredRenewal[d].profile)
		require.NoError(t, err)
		require.Nil(t, cmd)
	}

	// no new commands are enqueued right after enrollment
	cmd, err = manualEnrolledDevice.Idle()
	require.NoError(t, err)
	require.Nil(t, cmd)

	cmd, err = automaticEnrolledDevice.Idle()
	require.NoError(t, err)
	require.Nil(t, cmd)

	cmd, err = automaticEnrolledDeviceWithRef.Idle()
	require.NoError(t, err)
	require.Nil(t, cmd)

	cmd, err = migratedDevice.Idle()
	require.NoError(t, err)
	require.Nil(t, cmd)

	cmd, err = iPhoneMdmDevice.Idle()
	require.NoError(t, err)
	require.Nil(t, cmd)

	// run crons again, no new commands are enqueued
	s.runWorker()
	s.awaitTriggerProfileSchedule(t)
	require.Equal(t, 0, ackAllCommands(manualEnrolledDevice, false, false))
	require.Equal(t, 0, ackAllCommands(automaticEnrolledDevice, false, false))
	require.Equal(t, 0, ackAllCommands(automaticEnrolledDeviceWithRef, false, false))
	require.Equal(t, 0, ackAllCommands(migratedDevice, false, false))
	require.Equal(t, 0, ackAllCommands(iPhoneMdmDevice, false, false))

	// handle the case of a host being deleted, see https://github.com/fleetdm/fleet/issues/19149
	expireCerts()
	req := deleteHostsRequest{
		IDs: []uint{manualHost.ID},
	}
	resp := deleteHostsResponse{}
	s.DoJSON("POST", "/api/latest/fleet/hosts/delete", req, http.StatusOK, &resp)
	err = RenewSCEPCertificates(ctx, logger, s.ds, &fleetCfg, s.mdmCommander, s.acmeSvc)
	require.NoError(t, err)
	checkRenewCertCommand(automaticEnrolledDevice, "", "", "")
	checkRenewCertCommand(automaticEnrolledDeviceWithRef, "foo", "", "")
	checkRenewCertCommand(iPhoneMdmDevice, "", "", "sso_user@example.com")

	// migrated device is still marked as migrated
	var stillMigrated bool
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &stillMigrated, `
	              SELECT enrolled_from_migration FROM nano_enrollments
	              WHERE id = ?
		`, migratedDevice.UUID)
	})
	require.True(t, stillMigrated)

	////////////////////////////////////////////////////////////////////////////////////////////////////////////////////
	//
	// iDevice enrolled with legacy enroll reference #37880

	iPadMdmDevice := mdmtest.NewTestMDMClientAppleOTA(s.server.URL, enrollSecrets[0].Secret, "iPad8,1", mdmtest.WithLegacyIDeviceEnrollRef("some-legacy-ref"))
	require.NoError(t, iPadMdmDevice.Enroll())

	s.awaitRunAppleMDMWorkerSchedule()
	s.runWorker()
	s.awaitTriggerProfileSchedule(t)
	require.Equal(t, expectedProfiles-1, ackAllCommands(iPadMdmDevice, false, false))

	// enroll reference wasn't captured for iDevices during enrollment
	require.Empty(t, getEnrollRef(iPadMdmDevice.UUID))

	// enqueue refetch commands and report results
	require.NoError(t, apple_mdm.IOSiPadOSRefetch(ctx, s.ds, s.mdmCommander, s.logger, func(ctx context.Context, user *fleet.User, activity fleet.ActivityDetails) error {
		return nil
	}, 1000))
	require.True(t, existsRefetchCmd(iPadMdmDevice.UUID))
	reportResultsRefetchCmds(iPadMdmDevice)

	// verify that the enroll reference is now stored in the db
	require.Equal(t, "some-legacy-ref", getEnrollRef(iPadMdmDevice.UUID))

	// expire cert
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `
	              UPDATE nano_cert_auth_associations
	              SET cert_not_valid_after = DATE_SUB(CURDATE(), INTERVAL 1 YEAR)
	              WHERE id = ?
		`, iPadMdmDevice.UUID)
		return err
	})

	// confirm that there's no renew command prior to running the cron
	renewCmdUUID := getRenewCmdUUID(iPadMdmDevice.UUID)
	require.Empty(t, renewCmdUUID.String)
	require.False(t, renewCmdUUID.Valid)

	// running cron enqueues the renew command
	err = RenewSCEPCertificates(ctx, logger, s.ds, &fleetCfg, s.mdmCommander, s.acmeSvc)
	require.NoError(t, err)

	// we now have a renew command uuid
	renewCmdUUID = getRenewCmdUUID(iPadMdmDevice.UUID)
	require.NotEmpty(t, renewCmdUUID.String)
	require.True(t, renewCmdUUID.Valid)
	wantCmdUUID := renewCmdUUID.String

	// verify the renew command includes the enroll reference
	cmd, err = iPadMdmDevice.Idle()
	require.NoError(t, err)
	require.NotNil(t, cmd)
	require.Equal(t, "InstallProfile", cmd.Command.RequestType)
	require.Equal(t, wantCmdUUID, cmd.CommandUUID)
	s.verifyEnrollmentProfile(cmd.Raw, "some-legacy-ref", "")

	// fail the command so we can test new flow that ensures renew commands are cleared
	// whenever we reset enroll ref
	cmd, err = iPadMdmDevice.Err(cmd.CommandUUID, nil)
	require.NoError(t, err)
	require.Nil(t, cmd) // error doesn't trigger new command immediately

	// running cron again doesn't change anything if the renew command failed
	err = RenewSCEPCertificates(ctx, logger, s.ds, &fleetCfg, s.mdmCommander, s.acmeSvc)
	require.NoError(t, err)
	cmd, err = iPadMdmDevice.Idle()
	require.NoError(t, err)
	require.Nil(t, cmd) // no new command is enqueued

	// confirm that the renew command uuid is still the same after failure and cron run
	renewCmdUUID = getRenewCmdUUID(iPadMdmDevice.UUID)
	require.NotEmpty(t, renewCmdUUID.String)
	require.True(t, renewCmdUUID.Valid)
	require.Equal(t, wantCmdUUID, renewCmdUUID.String)

	// now clear the enroll_ref to simulate device that failed prior to #37880
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `
	              UPDATE host_mdm
	              SET fleet_enroll_ref = ''
	              WHERE host_id = (SELECT id FROM hosts WHERE uuid = ?)
		`, iPadMdmDevice.UUID)
		return err
	})
	require.Empty(t, getEnrollRef(iPadMdmDevice.UUID))

	// running cron again doesn't change anything until refetch is done
	err = RenewSCEPCertificates(ctx, logger, s.ds, &fleetCfg, s.mdmCommander, s.acmeSvc)
	require.NoError(t, err)
	cmd, err = iPadMdmDevice.Idle()
	require.NoError(t, err)
	require.Nil(t, cmd) // no new command is enqueued

	// confirm that the renew command uuid is still the same
	renewCmdUUID = getRenewCmdUUID(iPadMdmDevice.UUID)
	require.NotEmpty(t, renewCmdUUID.String)
	require.True(t, renewCmdUUID.Valid)
	require.Equal(t, wantCmdUUID, renewCmdUUID.String)

	// backdate host.detail_updated_at so we can do another refetch
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `
	              UPDATE hosts
	              SET detail_updated_at = DATE_SUB(NOW(), INTERVAL 2 HOUR)
				  WHERE uuid = ?
		`, iPadMdmDevice.UUID)
		return err
	})

	// enqueue refetch commands and report results
	require.NoError(t, apple_mdm.IOSiPadOSRefetch(ctx, s.ds, s.mdmCommander, s.logger, func(ctx context.Context, user *fleet.User, activity fleet.ActivityDetails) error {
		return nil
	}, 1000))
	require.True(t, existsRefetchCmd(iPadMdmDevice.UUID))
	reportResultsRefetchCmds(iPadMdmDevice)

	// refetch triggers new enroll reference to be set and renew commands to be cleared/deactivated
	require.Equal(t, "some-legacy-ref", getEnrollRef(iPadMdmDevice.UUID))

	// renew command cleared
	renewCmdUUID = getRenewCmdUUID(iPadMdmDevice.UUID)
	require.Empty(t, renewCmdUUID.String)
	require.False(t, renewCmdUUID.Valid)

	// nano_enrollment_queue is deactivated
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		var active bool
		err := sqlx.GetContext(ctx, q, &active, `
	              SELECT active FROM nano_enrollment_queue WHERE id = ? AND command_uuid = ?
		`, iPadMdmDevice.UUID, wantCmdUUID)
		require.NoError(t, err)
		require.False(t, active)
		return nil
	})

	// now run renewal cron to issue new command
	err = RenewSCEPCertificates(ctx, logger, s.ds, &fleetCfg, s.mdmCommander, s.acmeSvc)
	require.NoError(t, err)

	renewCmdUUID = getRenewCmdUUID(iPadMdmDevice.UUID)
	require.NotEmpty(t, renewCmdUUID.String)
	require.True(t, renewCmdUUID.Valid)
	require.NotEqual(t, wantCmdUUID, renewCmdUUID.String)
	wantCmdUUID = renewCmdUUID.String // updated with new command UUID

	cmd, err = iPadMdmDevice.Idle()
	require.NoError(t, err)
	require.NotNil(t, cmd)
	require.Equal(t, "InstallProfile", cmd.Command.RequestType)
	require.Equal(t, wantCmdUUID, cmd.CommandUUID)
	s.verifyEnrollmentProfile(cmd.Raw, "some-legacy-ref", "")

	cmd, err = iPadMdmDevice.Acknowledge(cmd.CommandUUID)
	require.NoError(t, err)
	require.Nil(t, cmd) // no further commands
}

func (s *integrationMDMTestSuite) TestRefetchAfterReenrollIOSNoDelete() {
	t := s.T()

	triggerRefetchCron := func(hostID uint) {
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(context.Background(), `UPDATE hosts SET detail_updated_at = DATE_SUB(NOW(), INTERVAL 2 HOUR) WHERE id = ?`, hostID)
			return err
		})
		trigger := triggerRequest{
			Name: string(fleet.CronAppleMDMIPhoneIPadRefetcher),
		}
		s.Do("POST", "/api/latest/fleet/trigger", trigger, http.StatusOK)
	}

	awaitRefetchCommands := func(hostID uint, expectCmds int) {
		// Wait until MDM commands are set up
		done := make(chan struct{})
		go func() {
			ticker := time.NewTicker(100 * time.Millisecond)
			defer ticker.Stop()
			for range ticker.C {
				commands, err := s.ds.GetHostMDMCommands(context.Background(), hostID)
				require.NoError(t, err)
				if len(commands) >= expectCmds {
					done <- struct{}{}
					return
				}
			}
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("Timeout: MDM commands not queued up")
		}
	}

	acknowledgeRefetchCommands := func(mdmDevice *mdmtest.TestAppleMDMClient, expectCmds int) {
		cmd, err := mdmDevice.Idle()
		require.NoError(t, err)
		for cmd != nil {
			switch cmd.Command.RequestType {
			case "InstalledApplicationList":
				cmd, err = mdmDevice.AcknowledgeInstalledApplicationList(mdmDevice.UUID, cmd.CommandUUID, []fleet.Software{})
				require.NoError(t, err)
			case "CertificateList":
				cmd, err = mdmDevice.AcknowledgeCertificateList(mdmDevice.UUID, cmd.CommandUUID, []*x509.Certificate{})
				require.NoError(t, err)
			case "DeviceInformation":
				cmd, err = mdmDevice.AcknowledgeDeviceInformation(mdmDevice.UUID, cmd.CommandUUID, "Test Name", "iPhone 16", "America/Los_Angeles")
				require.NoError(t, err)
			default:
				require.Fail(t, "unexpected command", cmd.Command.RequestType)
			}
		}
	}

	// // we're going to modify this mock, make sure we restore its default
	// originalPushMock := s.pushProvider.PushFunc
	// defer func() { s.pushProvider.PushFunc = originalPushMock }()

	// // FIXME: Figure out the best way to test pushes in the test suite. Can we make this more
	// // user-friendly and reusable?
	// var recordedPushes []*mdm.Push
	// var mu sync.Mutex
	// s.pushProvider.PushFunc = func(ctx context.Context, pushes []*mdm.Push) (map[string]*push.Response, error) {
	// 	mu.Lock()
	// 	defer mu.Unlock()
	// 	recordedPushes = pushes
	// 	return mockSuccessfulPush(ctx, pushes)
	// }

	// create a global enroll secret
	globalSecret := "global_secret"
	var applyResp applyEnrollSecretSpecResponse
	s.DoJSON("POST", "/api/latest/fleet/spec/enroll_secret", applyEnrollSecretSpecRequest{
		Spec: &fleet.EnrollSecretSpec{
			Secrets: []*fleet.EnrollSecret{{Secret: globalSecret}},
		},
	}, http.StatusOK, &applyResp)

	hwModel := "iPad13,16"
	mdmDevice := mdmtest.NewTestMDMClientAppleOTA(
		s.server.URL,
		"global_secret",
		hwModel,
	)
	require.NoError(t, mdmDevice.Enroll())
	s.awaitRunAppleMDMWorkerSchedule()
	checkInstallFleetdCommandSent(t, mdmDevice, false)

	// mu.Lock()
	// require.Len(t, recordedPushes, 1)
	// mu.Unlock()

	hostByIdentifierResp := getHostResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%s", mdmDevice.UUID), nil, http.StatusOK, &hostByIdentifierResp)
	require.Equal(t, hwModel, hostByIdentifierResp.Host.HardwareModel)
	require.Equal(t, "ipados", hostByIdentifierResp.Host.Platform)
	// iOS/iPadOS enrollment sets refetch_requested=true so the iphone_ipad_refetcher
	// cron picks the host up; the flag is cleared by the DeviceInformation ack handler.
	require.True(t, hostByIdentifierResp.Host.RefetchRequested)
	hostID := hostByIdentifierResp.Host.ID

	triggerRefetchCron(hostID)
	awaitRefetchCommands(hostID, 3) // expect three commands: refetch UUID, apps, certs

	hostByIdentifierResp = getHostResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%s", mdmDevice.UUID), nil, http.StatusOK, &hostByIdentifierResp)
	// The cron queues commands but doesn't clear refetch_requested — that happens
	// only after the device acks the DeviceInformation command below.
	require.True(t, hostByIdentifierResp.Host.RefetchRequested)

	// mu.Lock()
	// require.Len(t, recordedPushes, 4)
	// mu.Unlock()

	acknowledgeRefetchCommands(mdmDevice, 3)
	commands, err := s.ds.GetHostMDMCommands(context.Background(), hostID)
	require.NoError(t, err)
	require.Len(t, commands, 0) // after acknowledging the commands, there should be no more commands

	triggerRefetchCron(hostID)
	awaitRefetchCommands(hostID, 3) // expect three new commands from the cron
	commands, err = s.ds.GetHostMDMCommands(context.Background(), hostID)
	require.NoError(t, err)
	require.Len(t, commands, 3) // three new refetch commands from the cron
	cmdTypes := make([]string, 0, len(commands))
	for _, cmd := range commands {
		cmdTypes = append(cmdTypes, cmd.CommandType)
	}
	require.ElementsMatch(t, []string{fleet.RefetchDeviceCommandUUIDPrefix, fleet.RefetchAppsCommandUUIDPrefix, fleet.RefetchCertsCommandUUIDPrefix}, cmdTypes)

	// re-enroll the device
	require.NoError(t, mdmDevice.Enroll())
	commands, err = s.ds.GetHostMDMCommands(context.Background(), hostID)
	require.NoError(t, err)
	require.Len(t, commands, 0) // re-enrollment clears existing commands

	s.Do("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/refetch", hostID), nil, http.StatusOK)
	hostByIdentifierResp = getHostResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%s", mdmDevice.UUID), nil, http.StatusOK, &hostByIdentifierResp)
	require.True(t, hostByIdentifierResp.Host.RefetchRequested)

	awaitRefetchCommands(hostID, 3) // expect three commands: refetch UUID, apps, certs
	commands, err = s.ds.GetHostMDMCommands(context.Background(), hostID)
	require.NoError(t, err)
	require.Len(t, commands, 3)

	// re-enroll the device
	require.NoError(t, mdmDevice.Enroll())
	commands, err = s.ds.GetHostMDMCommands(context.Background(), hostID)
	require.NoError(t, err)
	require.Len(t, commands, 0)

	hostByIdentifierResp = getHostResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%s", mdmDevice.UUID), nil, http.StatusOK, &hostByIdentifierResp)
	// Re-enrollment re-flags iOS/iPadOS hosts with refetch_requested=true so the cron
	// will pick them up again; the flag is cleared by the next DeviceInformation ack.
	require.True(t, hostByIdentifierResp.Host.RefetchRequested)
}

// TestMDMLockHostUnenrolled tests that we cannot lock a macOS host that is not enrolled in MDM.
// See https://github.com/fleetdm/fleet/issues/30192
func (s *integrationMDMTestSuite) TestMDMLockHostUnenrolled() {
	t := s.T()

	// create a global enroll secret
	globalSecret := "global_secret"
	var applyResp applyEnrollSecretSpecResponse
	s.DoJSON("POST", "/api/latest/fleet/spec/enroll_secret", applyEnrollSecretSpecRequest{
		Spec: &fleet.EnrollSecretSpec{
			Secrets: []*fleet.EnrollSecret{{Secret: globalSecret}},
		},
	}, http.StatusOK, &applyResp)

	hwModel := "MacBookPro14,3"
	mdmDevice := mdmtest.NewTestMDMClientAppleOTA(
		s.server.URL,
		"global_secret",
		hwModel,
	)
	require.NoError(t, mdmDevice.Enroll())

	hostByIdentifierResp := getHostResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%s", mdmDevice.UUID), nil, http.StatusOK, &hostByIdentifierResp)
	require.Equal(t, hwModel, hostByIdentifierResp.Host.HardwareModel)
	hostID := hostByIdentifierResp.Host.ID

	// mark the host as unenrolled in MDM
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(context.Background(), `
			UPDATE nano_enrollments
			SET enabled = 0
			WHERE id = ?
		`, mdmDevice.UUID)
		return err
	})

	// try to lock the host, it should fail because the host is not enrolled
	res := s.Do(
		"POST",
		fmt.Sprintf("/api/latest/fleet/hosts/%d/lock", hostID),
		nil,
		http.StatusUnprocessableEntity,
	)
	defer res.Body.Close()

	e := extractServerErrorText(res.Body)
	require.Contains(t, e, "Can't lock the host because it doesn't have MDM turned on")
}

// Test case for https://github.com/fleetdm/fleet/issues/33074
func (s *integrationMDMTestSuite) TestFileVaultProfileUpdatedOnMDMToggle() {
	t := s.T()

	// Setup Apple MDM
	s.appleCoreCertsSetup()

	// Turn on disk encryption for no team
	s.Do("POST", "/api/latest/fleet/disk_encryption", json.RawMessage(`{
		"enable_disk_encryption": true
	}`), http.StatusNoContent)

	// Check that FileVault profile exists in the database
	var initialProfileUUID, initialChecksum string
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return q.QueryRowxContext(context.Background(),
			`SELECT profile_uuid, HEX(checksum) FROM mdm_apple_configuration_profiles
			 WHERE identifier = ? AND team_id = 0`,
			mobileconfig.FleetFileVaultPayloadIdentifier).Scan(&initialProfileUUID, &initialChecksum)
	})
	require.NotEmpty(t, initialProfileUUID, "FileVault profile should exist in database after enabling disk encryption")

	// Turn off Apple MDM
	s.Do("DELETE", "/api/latest/fleet/mdm/apple/apns_certificate", nil, http.StatusOK)

	// Turn back on Apple MDM
	s.appleCoreCertsSetup()

	// Check that FileVault profile still exists and has been updated
	var updatedProfileUUID, updatedChecksum string
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return q.QueryRowxContext(context.Background(),
			`SELECT profile_uuid, HEX(checksum) FROM mdm_apple_configuration_profiles
			 WHERE identifier = ? AND team_id = 0`,
			mobileconfig.FleetFileVaultPayloadIdentifier).Scan(&updatedProfileUUID, &updatedChecksum)
	})
	require.NotEmpty(t, updatedProfileUUID, "FileVault profile should exist in database after re-enabling MDM")

	// Re-enabling Apple MDM mints a new CA, and a key escrowed against the old
	// one can no longer be decrypted, so the profile must carry the new
	// certificate. The checksum is what drives the re-push to every host —
	// asserting on it rather than on uploaded_at, which has second granularity.
	require.NotEqual(t, initialChecksum, updatedChecksum,
		"FileVault profile should carry the new CA certificate after MDM was re-enabled")
	// the profile is updated in place, so hosts see changed payloads rather than
	// a different profile
	require.Equal(t, initialProfileUUID, updatedProfileUUID,
		"FileVault profile should keep its identity across the MDM toggle")

	// Disable MDM and remove filevault profile, then re-enable
	s.Do("DELETE", "/api/latest/fleet/mdm/apple/apns_certificate", nil, http.StatusOK)
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(context.Background(),
			`DELETE FROM mdm_apple_configuration_profiles 
			 WHERE identifier = ? AND team_id = 0`,
			mobileconfig.FleetFileVaultPayloadIdentifier)
		return err
	})

	// Turn back on MDM, and see it succesfully creates the profile without fail
	s.appleCoreCertsSetup()

	var finalProfileUUID string
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return q.QueryRowxContext(context.Background(),
			`SELECT profile_uuid FROM mdm_apple_configuration_profiles
			 WHERE identifier = ? AND team_id = 0`,
			mobileconfig.FleetFileVaultPayloadIdentifier).Scan(&finalProfileUUID)
	})
	require.NotEmpty(t, finalProfileUUID, "FileVault profile should exist in database after re-enabling MDM when it was previously deleted")
}

// TestSCEPRenewalVsFreshEnrollment verifies the fresh-enrollment-vs-SCEP-renewal disambiguation end to
// end: a device that re-enrolls (fetching a fresh profile whose SCEP Subject carries the new-enrollment
// marker OU) while a stale SCEP renewal is pending is treated as a fresh enrollment — the renewal refs
// are cleared and mdm_enrolled re-fires. A genuine renewal (cert without the OU) keeps today's
// short-circuit: no new mdm_enrolled activity.
func (s *integrationMDMTestSuite) TestSCEPRenewalVsFreshEnrollment() {
	t := s.T()
	ctx := context.Background()
	s.setSkipWorkerJobs(t)

	cert, key, err := generateCertWithAPNsTopic()
	require.NoError(t, err)
	fleetCfg := config.TestConfig()
	config.SetTestMDMConfig(s.T(), &fleetCfg, cert, key, "")
	logger := slog.New(slog.DiscardHandler)

	// renewalPending reports whether any cert association for the host has a pending renewal command.
	// This mirrors how GetHostMDMCheckinInfo derives SCEPRenewalInProgress and is robust to a host
	// having multiple association rows (one per issued cert) after a re-key.
	renewalPending := func(hostUUID string) bool {
		var pending bool
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &pending,
				`SELECT EXISTS(SELECT 1 FROM nano_cert_auth_associations WHERE id = ? AND renew_command_uuid IS NOT NULL)`, hostUUID)
		})
		return pending
	}
	forcePendingRenewal := func(hostUUID string) {
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx,
				`UPDATE nano_cert_auth_associations SET cert_not_valid_after = DATE_SUB(CURDATE(), INTERVAL 1 YEAR) WHERE id = ?`, hostUUID)
			return err
		})
		require.NoError(t, RenewSCEPCertificates(ctx, logger, s.ds, &fleetCfg, s.mdmCommander, s.acmeSvc))
		require.True(t, renewalPending(hostUUID), "a SCEP renewal command should be pending after the renewal cron")
	}
	// renewWithPushedProfile acknowledges the device's other queued commands, then renews with the renewal
	// enrollment profile the cron pushed and acknowledges it afterwards, like a real device.
	renewWithPushedProfile := func(dev *mdmtest.TestAppleMDMClient) {
		var renewCmdUUID string
		var profile []byte
		cmd, err := dev.Idle()
		for cmd != nil && err == nil {
			if cmd.Command.RequestType == "InstallProfile" {
				var fullCmd micromdm.CommandPayload
				require.NoError(t, plist.Unmarshal(cmd.Raw, &fullCmd))
				payload := fullCmd.Command.InstallProfile.Payload
				content := payload
				if p7, err := pkcs7.Parse(payload); err == nil {
					content = p7.Content
				}
				if _, err := mdmtest.ParseEnrollmentProfile(content); err == nil {
					renewCmdUUID, profile = cmd.CommandUUID, payload
					if cmd, err = dev.NotNow(cmd.CommandUUID); err != nil {
						break
					}
					continue
				}
			}
			cmd, err = dev.Acknowledge(cmd.CommandUUID)
		}
		require.NoError(t, err)
		require.NotEmpty(t, profile, "the renewal cron should have pushed a renewal profile")
		cmd, err = dev.Renew(renewCmdUUID, profile)
		require.NoError(t, err)
		require.Nil(t, cmd)
	}
	lastEnrolledActivityID := func() uint {
		return s.lastActivityOfTypeMatches(fleet.ActivityTypeMDMEnrolled{}.ActivityName(), "", 0)
	}
	newManualDevice := func(suffix string) (*fleet.Host, *mdmtest.TestAppleMDMClient) {
		token := uuid.New().String()
		host := createOrbitEnrolledHost(t, "darwin", suffix, s.ds)
		require.NoError(t, s.ds.SetOrUpdateDeviceAuthToken(ctx, host.ID, token))
		dev := mdmtest.NewTestMDMClientAppleDesktopManual(s.server.URL, token)
		dev.UUID = host.UUID
		dev.SerialNumber = host.HardwareSerial
		return host, dev
	}

	t.Run("fresh re-enroll while a renewal is pending is treated as fresh", func(t *testing.T) {
		host, dev := newManualDevice("scep-fresh-reenroll")
		require.NoError(t, dev.Enroll())
		// Fleet's fresh enrollment profile carries the new-enrollment marker OU, which the simulated
		// device puts in its CSR and Fleet's SCEP signer preserves into the identity cert.
		require.Contains(t, dev.EnrollInfo.SCEPSubjectOUs, apple_mdm.FleetEnrollmentSubjectOU)
		firstEnrollID := lastEnrolledActivityID()

		forcePendingRenewal(host.UUID)
		queuedCmd := uuid.NewString()
		require.NoError(t, s.mdmCommander.EnqueueCommand(ctx, []string{host.UUID}, fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Command</key>
	<dict>
		<key>RequestType</key>
		<string>ProfileList</string>
	</dict>
	<key>CommandUUID</key>
	<string>%s</string>
</dict>
</plist>`, queuedCmd)))

		// The device re-enrolls fresh (hits the enroll endpoint again) rather than processing the
		// pending renewal command.
		require.NoError(t, dev.Reenroll())

		// Unlike a renewal, a fresh re-enrollment clears the commands queued for the old enrollment.
		var stillQueued bool
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &stillQueued,
				`SELECT EXISTS (SELECT 1 FROM nano_enrollment_queue WHERE id = ? AND command_uuid = ? AND active = 1)`, host.UUID, queuedCmd)
		})
		require.False(t, stillQueued, "a fresh re-enrollment must clear the queue")

		// The stale renewal ref is cleared and a NEW mdm_enrolled activity fired.
		require.False(t, renewalPending(host.UUID), "renew refs should be cleared for a fresh re-enrollment")
		require.Greater(t, lastEnrolledActivityID(), firstEnrollID, "a fresh re-enrollment must emit a new mdm_enrolled activity")
	})

	t.Run("genuine renewal keeps the short-circuit", func(t *testing.T) {
		host, dev := newManualDevice("scep-genuine-renewal")
		require.NoError(t, dev.Enroll())
		firstEnrollID := lastEnrolledActivityID()

		forcePendingRenewal(host.UUID)

		// the device re-keys from the renewal profile it was pushed, with its per-host challenge
		renewWithPushedProfile(dev)

		// The renewal is short-circuited: refs cleared, but NO new mdm_enrolled activity.
		require.False(t, renewalPending(host.UUID), "renew refs should be cleared after a renewal checkin")
		require.Equal(t, firstEnrollID, lastEnrolledActivityID(), "a genuine renewal must not emit a new mdm_enrolled activity")
	})

	t.Run("ACME hardware-attested: renewal short-circuits, fresh re-enroll is treated as fresh", func(t *testing.T) {
		// ACME enrollment requires an Apple Silicon Mac (macOS 14+), a DEP assignment, and
		// apple_require_hardware_attestation enabled. The marker OU rides the ACME cert the same way it
		// rides a SCEP cert (Fleet's ACME signer is the same depot signer).
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE app_config_json SET json_value = JSON_SET(json_value, '$.mdm.apple_require_hardware_attestation', true)`)
			return err
		})
		t.Cleanup(func() {
			mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(ctx, `UPDATE app_config_json SET json_value = JSON_SET(json_value, '$.mdm.apple_require_hardware_attestation', false)`)
				return err
			})
		})

		s.enableABM(t.Name())
		devices := []godep.Device{{SerialNumber: uuid.New().String(), Model: "MacBookPro17,1", OS: "osx", OpType: "added"}}
		s.mockDEPResponse(t.Name(), http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			encoder := json.NewEncoder(w)
			// Use assert (not require) inside the handler: it runs on a separate goroutine, where
			// require's FailNow is unsafe.
			switch r.URL.Path {
			case "/session":
				assert.NoError(t, encoder.Encode(map[string]string{"auth_session_token": "xyz"}))
			case "/profile":
				assert.NoError(t, encoder.Encode(godep.ProfileResponse{ProfileUUID: uuid.New().String()}))
			case "/server/devices":
				assert.NoError(t, encoder.Encode(godep.DeviceResponse{Devices: devices}))
			case "/devices/sync":
				assert.NoError(t, encoder.Encode(godep.DeviceResponse{Devices: devices, Cursor: "foo"}))
			case "/profile/devices":
				b, err := io.ReadAll(r.Body)
				assert.NoError(t, err)
				var prof profileAssignmentReq
				assert.NoError(t, json.Unmarshal(b, &prof))
				resp := godep.ProfileResponse{ProfileUUID: prof.ProfileUUID, Devices: make(map[string]string, len(prof.Devices))}
				for _, d := range prof.Devices {
					resp.Devices[d] = string(fleet.DEPAssignProfileResponseSuccess)
				}
				assert.NoError(t, encoder.Encode(resp))
			default:
				_, _ = w.Write([]byte(`{}`))
			}
		}))
		s.runDEPSchedule()

		depURLToken := loadEnrollmentProfileDEPToken(t, s.ds)
		dev := mdmtest.NewTestMDMClientAppleDEP(s.server.URL, depURLToken, mdmtest.WithACMECerts(s.acmeCertCA, s.acmeCertKey))
		dev.SerialNumber = devices[0].SerialNumber
		dev.Model = devices[0].Model
		dev.OSVersion = "14.0"
		require.NoError(t, dev.Enroll())

		// Sanity: the device enrolled via ACME and its fresh profile carried the marker OU.
		require.NotEmpty(t, dev.EnrollInfo.ACMEURL, "device should have enrolled via ACME")
		require.Contains(t, dev.EnrollInfo.SCEPSubjectOUs, apple_mdm.FleetEnrollmentSubjectOU)

		host, err := s.ds.HostByIdentifier(ctx, dev.SerialNumber)
		require.NoError(t, err)
		firstEnrollID := lastEnrolledActivityID()
		// the renewal cron sends ACME only to hosts with a reported macOS 14+ version
		require.NoError(t, s.ds.UpdateHostOperatingSystem(ctx, host.ID, fleet.OperatingSystem{Name: "macOS", Platform: "darwin", Version: dev.OSVersion}))

		// Genuine ACME renewal short-circuits: no new mdm_enrolled. The device re-keys from the renewal profile the
		// cron pushed, whose ACME enrollment is an acme_renewal bound to this host.
		forcePendingRenewal(host.UUID)
		renewWithPushedProfile(dev)
		require.False(t, renewalPending(host.UUID), "renew refs should be cleared after an ACME renewal checkin")
		require.Equal(t, firstEnrollID, lastEnrolledActivityID(), "an ACME renewal must not emit a new mdm_enrolled activity")

		// Fresh ACME re-enroll while a renewal is pending is treated as fresh: refs cleared + new mdm_enrolled.
		forcePendingRenewal(host.UUID)
		require.NoError(t, dev.Reenroll())
		require.False(t, renewalPending(host.UUID), "renew refs should be cleared for a fresh ACME re-enrollment")
		require.Greater(t, lastEnrolledActivityID(), firstEnrollID, "a fresh ACME re-enrollment must emit a new mdm_enrolled activity")
	})

	t.Run("a personal host assigned in Apple Business after enrolling can still renew", func(t *testing.T) {
		dev := mdmtest.NewTestMDMClientAppleDirect(mdmtest.AppleEnrollInfo{
			SCEPChallenge: s.scepChallenge,
			SCEPURL:       s.server.URL + apple_mdm.SCEPPath,
			MDMURL:        s.server.URL + apple_mdm.MDMPath + "?" + apple_mdm.FleetPersonalEnrollmentKey + "=1",
		}, "MacBookPro16,1")
		require.NoError(t, dev.Enroll())
		host, err := s.ds.HostByIdentifier(ctx, dev.UUID)
		require.NoError(t, err)

		abmToken, err := s.ds.InsertABMToken(ctx, &fleet.ABMToken{OrganizationName: "personal-renewal-org", EncryptedToken: []byte(uuid.NewString()), RenewAt: time.Now().Add(24 * time.Hour)})
		require.NoError(t, err)
		require.NoError(t, s.ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*host}, abmToken.ID, nil))

		// The renewal profile keeps byod=1, and the renewal must not be refused as a personal enrollment.
		forcePendingRenewal(host.UUID)
		renewWithPushedProfile(dev)
		require.False(t, renewalPending(host.UUID))
		hostMDM, err := s.ds.GetHostMDM(ctx, host.ID)
		require.NoError(t, err)
		require.True(t, hostMDM.IsPersonalEnrollment)
	})

	t.Run("re-enrolling a migrated host clears its migration and attestation flags", func(t *testing.T) {
		host, dev := newManualDevice("scep-reenroll-migrated")
		require.NoError(t, dev.Enroll())
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE nano_enrollments SET enrolled_from_migration = 1, hardware_attested = 1 WHERE id = ?`, host.UUID)
			return err
		})

		// Reenroll doesn't report AwaitingConfiguration, like a manual re-enrollment or an ADE one outside Setup Assistant.
		require.NoError(t, dev.Reenroll())

		var flags struct {
			Migrated bool `db:"enrolled_from_migration"`
			Attested bool `db:"hardware_attested"`
		}
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &flags, `SELECT enrolled_from_migration, hardware_attested FROM nano_enrollments WHERE id = ?`, host.UUID)
		})
		require.False(t, flags.Migrated, "a fresh re-enrollment must clear enrolled_from_migration")
		require.False(t, flags.Attested, "a fresh re-enrollment must clear hardware_attested")

		// The next renewal sends Fleet's enrollment profile, not the previous MDM's migration profile.
		topic, err := apple_mdm.MDMPushCertTopic(ctx, s.ds)
		require.NoError(t, err)
		migrationProfile, err := apple_mdm.GenerateEnrollmentProfileMobileconfig("Previous MDM", s.getConfig().MDMUrl(),
			fleet.FleetVarSilentMigrationSCEPChallenge.WithPrefix(), topic, apple_mdm.MDMAccessRightAll, false)
		require.NoError(t, err)
		t.Setenv("FLEET_SILENT_MIGRATION_ENROLLMENT_PROFILE", base64.StdEncoding.EncodeToString(migrationProfile))
		forcePendingRenewal(host.UUID)

		var renewalProfile []byte
		cmd, err := dev.Idle()
		for cmd != nil && err == nil && renewalProfile == nil {
			if cmd.Command.RequestType == "InstallProfile" {
				var fullCmd micromdm.CommandPayload
				require.NoError(t, plist.Unmarshal(cmd.Raw, &fullCmd))
				content := fullCmd.Command.InstallProfile.Payload
				if p7, err := pkcs7.Parse(content); err == nil {
					content = p7.Content
				}
				if _, err := mdmtest.ParseEnrollmentProfile(content); err == nil {
					renewalProfile = content
					break
				}
			}
			cmd, err = dev.Acknowledge(cmd.CommandUUID)
		}
		require.NoError(t, err)
		require.NotNil(t, renewalProfile, "the renewal cron should have pushed a renewal profile")
		require.NotContains(t, string(renewalProfile), "Previous MDM")
	})
}

// Flipping either Apple Business enrollment restriction changes which hosts may
// renew over SCEP, so saving the app config must drop the stored exclusions and
// cancel in-flight renewals, letting the next cron run re-evaluate every host.
func (s *integrationMDMTestSuite) TestAppleBusinessEnrollmentTogglesResetCertRenewals() {
	t := s.T()
	ctx := t.Context()

	mdmDevice := mdmtest.NewTestMDMClientAppleDirect(mdmtest.AppleEnrollInfo{
		SCEPChallenge: s.scepChallenge,
		SCEPURL:       s.server.URL + apple_mdm.SCEPPath,
		MDMURL:        s.server.URL + apple_mdm.MDMPath,
	}, "MacBookPro16,1")
	require.NoError(t, mdmDevice.Enroll())

	// the device is manually enrolled, so it has no ABM assignment
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx,
			`UPDATE nano_cert_auth_associations SET cert_not_valid_after = ? WHERE id = ?`,
			time.Now().AddDate(-1, 0, 0), mdmDevice.UUID)
		return err
	})

	setABMOnly := func(enabled bool) {
		s.Do("PATCH", "/api/latest/fleet/config",
			json.RawMessage(fmt.Sprintf(`{"mdm":{"only_allow_apple_business_enrollment":%t}}`, enabled)),
			http.StatusOK)
	}

	renewalState := func() (renewCmdUUID *string, excludedAt *time.Time) {
		var row struct {
			RenewCommandUUID  *string    `db:"renew_command_uuid"`
			RenewalExcludedAt *time.Time `db:"renewal_excluded_at"`
		}
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &row,
				`SELECT renew_command_uuid, renewal_excluded_at FROM nano_cert_auth_associations WHERE id = ?`,
				mdmDevice.UUID)
		})
		return row.RenewCommandUUID, row.RenewalExcludedAt
	}

	cert, key, err := generateCertWithAPNsTopic()
	require.NoError(t, err)
	fleetCfg := config.TestConfig()
	config.SetTestMDMConfig(s.T(), &fleetCfg, cert, key, "")
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	runRenewals := func() {
		require.NoError(t, RenewSCEPCertificates(ctx, logger, s.ds, &fleetCfg, s.mdmCommander, s.acmeSvc))
	}

	// with no restrictions, the expiring cert renews over SCEP and the
	// association is marked with the renewal command.
	runRenewals()
	renewCmdUUID, excludedAt := renewalState()
	require.NotNil(t, renewCmdUUID)
	require.Nil(t, excludedAt)

	// turning the restriction on cancels that in-flight renewal
	setABMOnly(true)
	renewCmdUUID, excludedAt = renewalState()
	require.Nil(t, renewCmdUUID)
	require.Nil(t, excludedAt)
	var queueActive int
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &queueActive,
			`SELECT COUNT(*) FROM nano_enrollment_queue WHERE id = ? AND active = 1`, mdmDevice.UUID)
	})
	require.Zero(t, queueActive)

	// the next run re-evaluates the host and, since it isn't in ABM, excludes it
	runRenewals()
	renewCmdUUID, excludedAt = renewalState()
	require.Nil(t, renewCmdUUID)
	require.NotNil(t, excludedAt)

	// while excluded it stays out of the renewal window
	assocs, err := s.ds.GetHostCertAssociationsToExpire(ctx, 1000, 100)
	require.NoError(t, err)
	require.Empty(t, assocs)

	// turning the restriction back off clears the exclusion so the host is
	// eligible again
	setABMOnly(false)
	renewCmdUUID, excludedAt = renewalState()
	require.Nil(t, renewCmdUUID)
	require.Nil(t, excludedAt)

	assocs, err = s.ds.GetHostCertAssociationsToExpire(ctx, 1000, 100)
	require.NoError(t, err)
	require.Len(t, assocs, 1)
	require.Equal(t, mdmDevice.UUID, assocs[0].HostUUID)
	require.False(t, assocs[0].DEPAssignedToFleet)
}
