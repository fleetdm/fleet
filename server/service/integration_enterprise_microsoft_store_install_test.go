package service

// Microsoft Store app installs and uninstalls on Windows hosts, driven through the HTTP and orbit endpoints.

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/optjson"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const msiPlaceholderText = "Fleet installs this app from the Microsoft Store"

type msiEnv struct {
	msStoreEnv
	added   addAppStoreAppResponse
	host    *fleet.Host // Windows orbit host on fleet A
	storeID string
	pfn     string
}

// msiSetup adds ChatGPT to fleet A and enrolls a Windows orbit host on fleet A. It never needs Windows MDM.
func (s *integrationEnterpriseTestSuite) msiSetup(t *testing.T, mutate ...func(*addAppStoreAppRequest)) msiEnv {
	env := msiEnv{msStoreEnv: s.msStoreSetup(t), storeID: msChatGPTID}
	env.added, _ = s.msAdd(env.fleetA.ID, msChatGPTID, http.StatusOK, mutate...)
	env.host = s.msiHost(t, "host", env.fleetA.ID)
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(t.Context(), q, &env.pfn, `SELECT bundle_identifier FROM vpp_apps WHERE adam_id = ? AND platform = 'windows'`, msChatGPTID)
	})
	require.NotEmpty(t, env.pfn)
	return env
}

func (s *integrationEnterpriseTestSuite) msiHost(t *testing.T, suffix string, fleetID uint) *fleet.Host {
	h := createOrbitEnrolledHost(t, "windows", "-msi-"+suffix, s.ds)
	require.NoError(t, s.ds.AddHostsToTeam(t.Context(), fleet.NewAddHostsToTeamParams(&fleetID, []uint{h.ID})))
	createDeviceTokenForHost(t, s.ds, h.ID, s.msiToken(h))
	return h
}

func (s *integrationEnterpriseTestSuite) msiToken(h *fleet.Host) string {
	return fmt.Sprintf("msi-device-token-%d", h.ID)
}

// msiAsAdmin restores the admin token after a test switched users.
func (s *integrationEnterpriseTestSuite) msiAsAdmin() { s.token = s.getTestAdminToken() }

// msiStatus sends an authenticated request and returns the status and body, whatever they are.
func (s *integrationEnterpriseTestSuite) msiStatus(verb, path string, body any) (int, string) {
	raw, err := json.Marshal(body)
	s.Require().NoError(err)
	req, err := http.NewRequestWithContext(s.T().Context(), verb, s.server.URL+path, strings.NewReader(string(raw)))
	s.Require().NoError(err)
	req.Header.Set("Authorization", "Bearer "+s.token)
	res, err := http.DefaultClient.Do(req)
	s.Require().NoError(err)
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

func (s *integrationEnterpriseTestSuite) msiInstallPath(h *fleet.Host, titleID uint) string {
	return fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/install", h.ID, titleID)
}

func (s *integrationEnterpriseTestSuite) msiUninstallPath(h *fleet.Host, titleID uint) string {
	return fmt.Sprintf("/api/latest/fleet/hosts/%d/software/%d/uninstall", h.ID, titleID)
}

func (s *integrationEnterpriseTestSuite) msiInstall(h *fleet.Host, titleID uint) string {
	s.Do("POST", s.msiInstallPath(h, titleID), &installSoftwareRequest{}, http.StatusAccepted)
	return s.msiInstallUUID(h)
}

func (s *integrationEnterpriseTestSuite) msiUninstall(h *fleet.Host, titleID uint) string {
	s.Do("POST", s.msiUninstallPath(h, titleID), nil, http.StatusAccepted)
	return s.msiUpcomingUninstallExecID(h)
}

func (s *integrationEnterpriseTestSuite) msiUpcoming(hostID uint) []*fleet.UpcomingActivity {
	var resp listHostUpcomingActivitiesResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/activities/upcoming", hostID), nil, http.StatusOK, &resp)
	return resp.Activities
}

func (s *integrationEnterpriseTestSuite) msiUpcomingByType(hostID uint, typ string) []*fleet.UpcomingActivity {
	var out []*fleet.UpcomingActivity
	for _, a := range s.msiUpcoming(hostID) {
		if a.Type == typ {
			out = append(out, a)
		}
	}
	return out
}

// msiInstallUUID returns the install UUID of the host's only Store install in the upcoming list.
func (s *integrationEnterpriseTestSuite) msiInstallUUID(h *fleet.Host) string {
	acts := s.msiUpcomingByType(h.ID, fleet.ActivityInstalledAppStoreApp{}.ActivityName())
	s.Require().Len(acts, 1)
	var d map[string]any
	s.Require().NoError(json.Unmarshal(*acts[0].Details, &d))
	s.Require().NotEmpty(d["install_uuid"])
	s.Require().Equal(acts[0].UUID, d["install_uuid"])
	return acts[0].UUID
}

func (s *integrationEnterpriseTestSuite) msiUpcomingUninstallExecID(h *fleet.Host) string {
	acts := s.msiUpcomingByType(h.ID, fleet.ActivityUninstalledAppStoreApp{}.ActivityName())
	s.Require().Len(acts, 1)
	var d map[string]any
	s.Require().NoError(json.Unmarshal(*acts[0].Details, &d))
	s.Require().NotEmpty(d["script_execution_id"])
	return d["script_execution_id"].(string)
}

func (s *integrationEnterpriseTestSuite) msiDetails(h *fleet.Host, uuid string, status int) fleet.OrbitGetSoftwareInstallResponse {
	var resp fleet.OrbitGetSoftwareInstallResponse
	s.DoJSON("POST", "/api/fleet/orbit/software_install/details",
		fleet.OrbitGetSoftwareInstallRequest{InstallUUID: uuid, OrbitNodeKey: *h.OrbitNodeKey}, status, &resp)
	return resp
}

// msiDownload requests installer 0 and returns the body when the status is 200.
func (s *integrationEnterpriseTestSuite) msiDownload(h *fleet.Host, status int) string {
	res := s.Do("POST", "/api/fleet/orbit/software_install/package",
		fleet.OrbitDownloadSoftwareInstallerRequest{InstallerID: 0, OrbitNodeKey: *h.OrbitNodeKey}, status, "alt", "media")
	if status != http.StatusOK {
		return ""
	}
	b, err := io.ReadAll(res.Body)
	s.Require().NoError(err)
	return string(b)
}

type msiResult struct {
	pre         *string
	installExit *int
	postExit    *int
	output      string
}

func (s *integrationEnterpriseTestSuite) msiPostResult(h *fleet.Host, uuid string, r msiResult) {
	s.Do("POST", "/api/fleet/orbit/software_install/result", fleet.OrbitPostSoftwareInstallResultRequest{
		OrbitNodeKey: *h.OrbitNodeKey,
		HostSoftwareInstallResultPayload: &fleet.HostSoftwareInstallResultPayload{
			HostID:                    h.ID,
			InstallUUID:               uuid,
			PreInstallConditionOutput: r.pre,
			InstallScriptExitCode:     r.installExit,
			InstallScriptOutput:       &r.output,
			PostInstallScriptExitCode: r.postExit,
		},
	}, http.StatusNoContent)
}

func (s *integrationEnterpriseTestSuite) msiSucceed(h *fleet.Host, uuid string) {
	s.msiPostResult(h, uuid, msiResult{installExit: new(0), output: "Installed version 1.0 for all users."})
}

func (s *integrationEnterpriseTestSuite) msiFail(h *fleet.Host, uuid string) {
	s.msiPostResult(h, uuid, msiResult{installExit: new(1), output: "boom"})
}

func (s *integrationEnterpriseTestSuite) msiResults(uuid string) *fleet.HostSoftwareInstallerResult {
	var resp getSoftwareInstallResultsResponse
	s.DoJSON("GET", "/api/latest/fleet/software/install/"+uuid+"/results", nil, http.StatusOK, &resp)
	s.Require().NotNil(resp.Results)
	return resp.Results
}

func (s *integrationEnterpriseTestSuite) msiScriptRequest(h *fleet.Host, execID string, status int) fleet.OrbitGetScriptResponse {
	var resp fleet.OrbitGetScriptResponse
	s.DoJSON("POST", "/api/fleet/orbit/scripts/request",
		fleet.OrbitGetScriptRequest{OrbitNodeKey: *h.OrbitNodeKey, ExecutionID: execID}, status, &resp)
	return resp
}

func (s *integrationEnterpriseTestSuite) msiPostScriptResult(h *fleet.Host, execID string, exit int) {
	s.Do("POST", "/api/fleet/orbit/scripts/result", fleet.OrbitPostScriptResultRequest{
		OrbitNodeKey:            *h.OrbitNodeKey,
		HostScriptResultPayload: &fleet.HostScriptResultPayload{HostID: h.ID, ExecutionID: execID, Output: "out", ExitCode: exit},
	}, http.StatusOK)
}

// msiRunScript queues a script on the host and returns its execution ID.
func (s *integrationEnterpriseTestSuite) msiRunScript(h *fleet.Host) string {
	var resp fleet.RunScriptResponse
	s.DoJSON("POST", "/api/latest/fleet/scripts/run", fleet.HostScriptRequestPayload{HostID: h.ID, ScriptContents: "echo queued"}, http.StatusAccepted, &resp)
	return resp.ExecutionID
}

// msiScriptActivated reports whether the queued script became the host's active activity. The row appears in
// host_script_results only on activation, and no endpoint tells queued from active.
func (s *integrationEnterpriseTestSuite) msiScriptActivated(t *testing.T, execID string) bool {
	var n int
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(t.Context(), q, &n, `SELECT COUNT(*) FROM host_script_results WHERE execution_id = ?`, execID)
	})
	return n > 0
}

func (s *integrationEnterpriseTestSuite) msiCancel(h *fleet.Host, uuid string) {
	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d/activities/upcoming/%s", h.ID, uuid), nil, http.StatusNoContent)
}

// msiActivities returns the feed's activities of a type for the host, newest first.
func (s *integrationEnterpriseTestSuite) msiActivities(typ string, hostID uint) []map[string]any {
	var list listActivitiesResponse
	s.DoJSON("GET", "/api/latest/fleet/activities", nil, http.StatusOK, &list, "order_key", "id", "order_direction", "desc", "per_page", "200")
	var out []map[string]any
	for _, a := range list.Activities {
		if a.Type != typ || a.Details == nil {
			continue
		}
		var d map[string]any
		s.Require().NoError(json.Unmarshal(*a.Details, &d))
		if id, _ := d["host_id"].(float64); uint(id) == hostID {
			out = append(out, d)
		}
	}
	return out
}

func (s *integrationEnterpriseTestSuite) msiHostFeedTypes(hostID uint) []string {
	var resp struct {
		Activities []*fleet.Activity `json:"activities"`
	}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/activities", hostID), nil, http.StatusOK, &resp, "per_page", "100")
	var types []string
	for _, a := range resp.Activities {
		types = append(types, a.Type)
	}
	return types
}

func (s *integrationEnterpriseTestSuite) msiHostSoftware(h *fleet.Host, titleID uint) *fleet.HostSoftwareWithInstaller {
	var resp getHostSoftwareResponse
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/software", h.ID), nil, http.StatusOK, &resp, "include_available_for_install", "true")
	for _, sw := range resp.Software {
		if sw.ID == titleID {
			return sw
		}
	}
	return nil
}

func (s *integrationEnterpriseTestSuite) msiDeviceSoftware(h *fleet.Host, selfServiceOnly bool) []*fleet.HostSoftwareWithInstaller {
	var resp getDeviceSoftwareResponse
	args := []string{}
	if selfServiceOnly {
		args = append(args, "self_service", "true")
	}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/device/%s/software", s.msiToken(h)), nil, http.StatusOK, &resp, args...)
	return resp.Software
}

func (s *integrationEnterpriseTestSuite) msiHasTitle(list []*fleet.HostSoftwareWithInstaller, titleID uint) bool {
	for _, sw := range list {
		if sw.ID == titleID {
			return true
		}
	}
	return false
}

// msiQueuedCount counts the host's Store queue rows and result rows.
func (s *integrationEnterpriseTestSuite) msiQueuedCount(t *testing.T, hostID uint) int {
	var n int
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(t.Context(), q, &n, `SELECT
			(SELECT COUNT(*) FROM upcoming_activities WHERE host_id = ? AND activity_type IN ('software_install','software_uninstall'))
			+ (SELECT COUNT(*) FROM host_software_installs WHERE host_id = ?)`, hostID, hostID)
	})
	return n
}

// msiCompleteInstall runs the full fleetd install flow for one host and returns the install UUID.
func (s *integrationEnterpriseTestSuite) msiCompleteInstall(env msiEnv, h *fleet.Host) string {
	uuid := s.msiInstall(h, env.added.TitleID)
	d := s.msiDetails(h, uuid, http.StatusOK)
	s.Require().NotNil(d.SoftwareInstallDetails)
	s.msiDownload(h, http.StatusOK)
	s.msiSucceed(h, uuid)
	return uuid
}

// B1, B7, B18
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreInstallHostDetailsFlow() {
	t := s.T()
	env := s.msiSetup(t)
	h := env.host

	uuid := s.msiInstall(h, env.added.TitleID)

	// B7: details carry installer_id 0 and the version's scripts with single-quoted values substituted.
	d := s.msiDetails(h, uuid, http.StatusOK)
	require.NotNil(t, d.SoftwareInstallDetails)
	assert.Zero(t, d.InstallerID)
	assert.Equal(t, uuid, d.ExecutionID)
	assert.Contains(t, d.InstallScript, "'"+env.storeID+"'")
	assert.NotContains(t, d.InstallScript, "$MICROSOFT_STORE_ID")
	assert.NotContains(t, d.InstallScript, "$PACKAGE_ID")
	assert.Contains(t, d.UninstallScript, "'"+env.pfn+"'")
	assert.NotContains(t, d.UninstallScript, "$PACKAGE_ID")
	assert.Nil(t, d.SoftwareInstallerURL)

	// B7: the download of installer 0 is the fixed placeholder.
	assert.Contains(t, s.msiDownload(h, http.StatusOK), msiPlaceholderText)

	// Queued results read as pending before the result arrives.
	assert.Equal(t, fleet.SoftwareInstallPending, s.msiResults(uuid).Status)

	s.msiSucceed(h, uuid)
	res := s.msiResults(uuid)
	assert.Equal(t, fleet.SoftwareInstalled, res.Status)
	assert.Equal(t, "ChatGPT", res.SoftwareTitle)
	require.NotNil(t, res.Output)
	assert.Contains(t, *res.Output, "Installed version")

	// B18: the activity is the App Store one, with install_uuid and no command_uuid, and no package activity.
	acts := s.msiActivities(fleet.ActivityInstalledAppStoreApp{}.ActivityName(), h.ID)
	require.Len(t, acts, 1)
	assert.Equal(t, uuid, acts[0]["install_uuid"])
	assert.Empty(t, acts[0]["command_uuid"])
	assert.Equal(t, "windows", acts[0]["host_platform"])
	assert.Equal(t, env.storeID, acts[0]["app_store_id"])
	assert.Equal(t, string(fleet.SoftwareInstalled), acts[0]["status"])
	assert.Empty(t, s.msiActivities(fleet.ActivityTypeInstalledSoftware{}.ActivityName(), h.ID))

	// Reinstall works the same way.
	uuid2 := s.msiInstall(h, env.added.TitleID)
	require.NotEqual(t, uuid, uuid2)
	s.msiDetails(h, uuid2, http.StatusOK)
	s.msiSucceed(h, uuid2)
	assert.Equal(t, fleet.SoftwareInstalled, s.msiResults(uuid2).Status)

	// Uninstall runs the version's uninstall script with the package family name substituted.
	execID := s.msiUninstall(h, env.added.TitleID)
	script := s.msiScriptRequest(h, execID, http.StatusOK)
	require.NotNil(t, script.HostScriptResult)
	assert.Contains(t, script.ScriptContents, "'"+env.pfn+"'")
	assert.NotContains(t, script.ScriptContents, "$PACKAGE_ID")
	s.msiPostScriptResult(h, execID, 0)

	un := s.msiActivities(fleet.ActivityUninstalledAppStoreApp{}.ActivityName(), h.ID)
	require.Len(t, un, 1)
	assert.Equal(t, execID, un[0]["script_execution_id"])
	assert.Equal(t, env.storeID, un[0]["app_store_id"])
	assert.Equal(t, "windows", un[0]["host_platform"])
	assert.Empty(t, s.msiActivities(fleet.ActivityTypeUninstalledSoftware{}.ActivityName(), h.ID))

	// The technician can install too.
	tech := fleet.RoleTechnician
	u := s.msUser(t, "msi-flow-tech", &tech, nil)
	s.setTokenForTest(t, u.Email, test.GoodPassword)
	defer s.msiAsAdmin()
	s.Do("POST", s.msiInstallPath(h, env.added.TitleID), &installSoftwareRequest{}, http.StatusAccepted)
}

// B2, B28
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreInstallSelfService() {
	t := s.T()
	ctx := t.Context()
	env := s.msiSetup(t, func(r *addAppStoreAppRequest) { r.SelfService = true })
	h := env.host
	tok := s.msiToken(h)

	notSelf, _ := s.msAdd(env.fleetA.ID, msZDFID, http.StatusOK)

	lbl, err := s.ds.NewLabel(ctx, &fleet.Label{Name: t.Name() + "-label", Query: "select 1"})
	require.NoError(t, err)
	// The same app on fleet B, scoped to a label the fleet B host isn't in.
	hB := s.msiHost(t, "scoped", env.fleetB.ID)
	scoped, _ := s.msAdd(env.fleetB.ID, msChatGPTID, http.StatusOK, func(r *addAppStoreAppRequest) {
		r.SelfService = true
		r.LabelsIncludeAny = []string{lbl.Name}
	})

	// B28: a fleetd-only host lists only the self-service Store apps in scope.
	list := s.msiDeviceSoftware(h, true)
	assert.True(t, s.msiHasTitle(list, env.added.TitleID))
	assert.False(t, s.msiHasTitle(list, notSelf.TitleID))
	assert.False(t, s.msiHasTitle(s.msiDeviceSoftware(hB, true), scoped.TitleID))

	// Install from My device: only self-service and in scope.
	s.Do("POST", fmt.Sprintf("/api/latest/fleet/device/%s/software/install/%d", tok, notSelf.TitleID), nil, http.StatusBadRequest)
	s.Do("POST", fmt.Sprintf("/api/latest/fleet/device/%s/software/install/%d", s.msiToken(hB), scoped.TitleID), nil, http.StatusBadRequest)
	s.Do("POST", fmt.Sprintf("/api/latest/fleet/device/%s/software/install/%d", tok, env.added.TitleID), nil, http.StatusAccepted)

	uuid := s.msiInstallUUID(h)
	s.msiDetails(h, uuid, http.StatusOK)
	s.msiSucceed(h, uuid)
	act := s.msiActivities(fleet.ActivityInstalledAppStoreApp{}.ActivityName(), h.ID)
	require.Len(t, act, 1)
	assert.Equal(t, true, act[0]["self_service"])

	// Uninstall from My device has the same limits.
	s.Do("POST", fmt.Sprintf("/api/latest/fleet/device/%s/software/uninstall/%d", tok, notSelf.TitleID), nil, http.StatusBadRequest)
	s.Do("POST", fmt.Sprintf("/api/latest/fleet/device/%s/software/uninstall/%d", tok, env.added.TitleID), nil, http.StatusAccepted)
	execID := s.msiUpcomingUninstallExecID(h)
	s.msiScriptRequest(h, execID, http.StatusOK)
	s.msiPostScriptResult(h, execID, 0)
	un := s.msiActivities(fleet.ActivityUninstalledAppStoreApp{}.ActivityName(), h.ID)
	require.Len(t, un, 1)
	assert.Equal(t, true, un[0]["self_service"])
}

// B3, B23
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreInstallPolicyAutomation() {
	t := s.T()
	ctx := t.Context()
	env := s.msiSetup(t)
	h := env.host

	// Adding the app created no policy.
	pols, _, err := s.ds.ListTeamPolicies(ctx, env.fleetA.ID, fleet.ListOptions{}, fleet.ListOptions{}, "", "")
	require.NoError(t, err)
	require.Empty(t, pols)

	newPolicy := func(name string) *fleet.Policy {
		p, err := s.ds.NewTeamPolicy(ctx, env.fleetA.ID, nil, fleet.PolicyPayload{Name: t.Name() + name, Query: "SELECT 1 WHERE 0;", Platform: "windows"})
		require.NoError(t, err)
		var mod fleet.ModifyPolicyResponse
		s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/policies/%d", p.ID), fleet.ModifyPolicyRequest{
			AutomationType:  optjson.Any[fleet.PolicyAutomation]{Set: true, Valid: true, Value: fleet.PolicyAutomationSoftware},
			SoftwareTitleID: optjson.Any[uint]{Set: true, Valid: true, Value: env.added.TitleID},
			// Continuous automation re-fires on every failure, so the cooldown is what stops a requeue.
			ContinuousAutomationsEnabled: new(true),
		}, http.StatusOK, &mod)
		return p
	}
	p1, p2 := newPolicy("-p1"), newPolicy("-p2")

	fail := func(ids ...uint) {
		res := map[uint]*bool{}
		for _, id := range ids {
			res[id] = new(false)
		}
		var out submitDistributedQueryResultsResponse
		s.DoJSONWithoutAuth("POST", "/api/osquery/distributed/write", genDistributedReqWithPolicyResults(h, res), http.StatusOK, &out)
	}

	// B23: two policies on one app, failing together, queue one install.
	fail(p1.ID, p2.ID)
	var uuid string
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		acts := s.msiUpcomingByType(h.ID, fleet.ActivityInstalledAppStoreApp{}.ActivityName())
		assert.Len(c, acts, 1)
		if len(acts) == 1 {
			uuid = acts[0].UUID
		}
	}, 5*time.Second, 100*time.Millisecond)

	// A second failing result while it is queued or running queues nothing. Hosts report every policy, and a
	// policy missing from a report loses its stored result, so report both.
	fail(p1.ID, p2.ID)
	time.Sleep(500 * time.Millisecond)
	assert.Len(t, s.msiUpcomingByType(h.ID, fleet.ActivityInstalledAppStoreApp{}.ActivityName()), 1)

	// B3: the install runs through fleetd and the activity carries the policy.
	s.msiDetails(h, uuid, http.StatusOK)
	s.msiSucceed(h, uuid)
	acts := s.msiActivities(fleet.ActivityInstalledAppStoreApp{}.ActivityName(), h.ID)
	require.Len(t, acts, 1)
	require.NotNil(t, acts[0]["policy_id"])
	assert.Contains(t, []float64{float64(p1.ID), float64(p2.ID)}, acts[0]["policy_id"])
	res := s.msiResults(uuid)
	assert.Equal(t, fleet.SoftwareInstalled, res.Status)

	// B23: with continuous automation, a failing result right after a success doesn't requeue within the policy update interval.
	fail(p1.ID, p2.ID)
	time.Sleep(500 * time.Millisecond)
	assert.Empty(t, s.msiUpcomingByType(h.ID, fleet.ActivityInstalledAppStoreApp{}.ActivityName()))

	// Past the cooldown, the re-fire requeues and restarts the retry sequence, so the earlier success no longer counts.
	attemptNumber := func() *int {
		var n *int
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &n, `SELECT attempt_number FROM host_software_installs WHERE execution_id = ?`, uuid)
		})
		return n
	}
	if n := attemptNumber(); n != nil {
		require.NotZero(t, *n)
	}
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE host_software_installs SET updated_at = NOW(6) - INTERVAL 1 DAY WHERE execution_id = ?`, uuid)
		return err
	})
	fail(p1.ID, p2.ID)
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		assert.Len(c, s.msiUpcomingByType(h.ID, fleet.ActivityInstalledAppStoreApp{}.ActivityName()), 1)
	}, 5*time.Second, 100*time.Millisecond)
	require.NotNil(t, attemptNumber())
	assert.Equal(t, 0, *attemptNumber())
}

// B4
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreInstallSetupExperience() {
	t := s.T()
	ctx := t.Context()
	env := s.msiSetup(t)
	h := env.host

	s.Do("PUT", "/api/latest/fleet/setup_experience/software",
		&putSetupExperienceSoftwareRequest{Platform: "windows", TeamID: env.fleetA.ID, TitleIDs: []uint{env.added.TitleID}}, http.StatusOK)
	var list getSetupExperienceSoftwareResponse
	s.DoJSON("GET", "/api/latest/fleet/setup_experience/software", nil, http.StatusOK, &list, "platform", "windows", "fleet_id", fmt.Sprint(env.fleetA.ID))
	var listed bool
	for _, st := range list.SoftwareTitles {
		if st.ID == env.added.TitleID {
			listed = true
		}
	}
	require.True(t, listed, "the Store app is selectable for Windows setup experience")

	var init fleet.OrbitSetupExperienceInitResponse
	s.DoJSON("POST", "/api/fleet/orbit/setup_experience/init", fleet.OrbitSetupExperienceInitRequest{OrbitNodeKey: *h.OrbitNodeKey}, http.StatusOK, &init)
	require.True(t, init.Result.Enabled)

	var status getDeviceSetupExperienceStatusResponse
	s.DoJSON("POST", fmt.Sprintf("/api/v1/fleet/device/%s/setup_experience/status", s.msiToken(h)), getDeviceSetupExperienceStatusRequest{}, http.StatusOK, &status)
	require.NotNil(t, status.Results)
	require.Len(t, status.Results.Software, 1)
	assert.Equal(t, "ChatGPT", status.Results.Software[0].Name)

	hostUUID, err := fleet.HostUUIDForSetupExperience(h)
	require.NoError(t, err)
	results, err := s.ds.ListSetupExperienceResultsByHostUUID(ctx, hostUUID, env.fleetA.ID)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.NotNil(t, results[0].HostSoftwareInstallsExecutionID, "the install is queued through the Store helper")

	// The install finishes through fleetd and setup experience shows it.
	uuid := *results[0].HostSoftwareInstallsExecutionID
	s.msiDetails(h, uuid, http.StatusOK)
	s.msiSucceed(h, uuid)
	status = getDeviceSetupExperienceStatusResponse{}
	s.DoJSON("POST", fmt.Sprintf("/api/v1/fleet/device/%s/setup_experience/status", s.msiToken(h)), getDeviceSetupExperienceStatusRequest{}, http.StatusOK, &status)
	require.Len(t, status.Results.Software, 1)
	assert.Equal(t, fleet.SetupExperienceStatusSuccess, status.Results.Software[0].Status)
	acts := s.msiActivities(fleet.ActivityInstalledAppStoreApp{}.ActivityName(), h.ID)
	require.Len(t, acts, 1)
	assert.Equal(t, true, acts[0]["from_setup_experience"])

	// A host that moves fleets mid-setup doesn't leave setup experience waiting.
	h2 := s.msiHost(t, "mid", env.fleetA.ID)
	s.DoJSON("POST", "/api/fleet/orbit/setup_experience/init", fleet.OrbitSetupExperienceInitRequest{OrbitNodeKey: *h2.OrbitNodeKey}, http.StatusOK, &init)
	s.DoJSON("POST", fmt.Sprintf("/api/v1/fleet/device/%s/setup_experience/status", s.msiToken(h2)), getDeviceSetupExperienceStatusRequest{}, http.StatusOK, &status)
	h2UUID, err := fleet.HostUUIDForSetupExperience(h2)
	require.NoError(t, err)
	s.Do("POST", "/api/latest/fleet/hosts/transfer", &addHostsToTeamRequest{TeamID: &env.fleetB.ID, HostIDs: []uint{h2.ID}}, http.StatusOK)
	results, err = s.ds.ListSetupExperienceResultsByHostUUID(ctx, h2UUID, env.fleetA.ID)
	require.NoError(t, err)
	for _, r := range results {
		assert.NotContains(t, []fleet.SetupExperienceStatusResultStatus{fleet.SetupExperienceStatusPending, fleet.SetupExperienceStatusRunning}, r.Status)
	}
	assert.Empty(t, s.msiUpcomingByType(h2.ID, fleet.ActivityInstalledAppStoreApp{}.ActivityName()))
}

// B5
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreInstallPreInstallQuery() {
	t := s.T()
	env := s.msiSetup(t, func(r *addAppStoreAppRequest) { r.PreInstallQuery = new("SELECT 1 WHERE 0") })
	h := env.host

	uuid := s.msiInstall(h, env.added.TitleID)
	script := s.msiRunScript(h)
	d := s.msiDetails(h, uuid, http.StatusOK)
	assert.Equal(t, "SELECT 1 WHERE 0", d.PreInstallCondition)

	// fleetd runs the query, gets no rows, and reports no install step.
	s.msiPostResult(h, uuid, msiResult{pre: new("")})
	assert.Equal(t, fleet.SoftwareInstallFailed, s.msiResults(uuid).Status)
	assert.True(t, s.msiScriptActivated(t, script))
	s.msiDownload(h, http.StatusForbidden)
}

// B6
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreInstallPostInstallFailureRollsBack() {
	t := s.T()
	env := s.msiSetup(t, func(r *addAppStoreAppRequest) { r.PostInstallScript = new("exit 1") })
	h := env.host

	uuid := s.msiInstall(h, env.added.TitleID)
	d := s.msiDetails(h, uuid, http.StatusOK)
	assert.Equal(t, "exit 1", d.PostInstallScript)
	// The uninstall script rides in the details for fleetd's rollback.
	assert.Contains(t, d.UninstallScript, "'"+env.pfn+"'")

	s.msiPostResult(h, uuid, msiResult{installExit: new(0), postExit: new(1), output: "installed"})
	res := s.msiResults(uuid)
	assert.Equal(t, fleet.SoftwareInstallFailed, res.Status)
	acts := s.msiActivities(fleet.ActivityInstalledAppStoreApp{}.ActivityName(), h.ID)
	require.NotEmpty(t, acts)
	assert.Equal(t, string(fleet.SoftwareInstallFailed), acts[0]["status"])
}

// B7: fleetd already on the host needs nothing new; the placeholder is only for an active Store install.
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreInstallPlaceholderDownload() {
	t := s.T()
	env := s.msiSetup(t)
	h := env.host

	s.msiDownload(h, http.StatusForbidden)
	uuid := s.msiInstall(h, env.added.TitleID)
	body := s.msiDownload(h, http.StatusOK)
	assert.Equal(t, msiPlaceholderText+".\n", body)
	s.msiSucceed(h, uuid)
	s.msiDownload(h, http.StatusForbidden)
}

// B13
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreInstallRoles() {
	t := s.T()
	env := s.msiSetup(t)
	h := env.host
	defer s.msiAsAdmin()

	uuid := s.msiCompleteInstall(env, h)
	require.NotEmpty(t, uuid)

	for _, role := range []string{fleet.RoleObserver, fleet.RoleObserverPlus, fleet.RoleGitOps} {
		u := s.msUser(t, "msi-role-"+strings.ReplaceAll(role, "_", "-"), &role, nil)
		s.setTokenForTest(t, u.Email, test.GoodPassword)
		s.Do("POST", s.msiInstallPath(h, env.added.TitleID), &installSoftwareRequest{}, http.StatusForbidden)
		s.Do("POST", s.msiUninstallPath(h, env.added.TitleID), nil, http.StatusForbidden)
	}
	s.msiAsAdmin()
	assert.Empty(t, s.msiUpcoming(h.ID))

	tech := fleet.RoleTechnician
	u := s.msUser(t, "msi-role-tech", &tech, nil)
	s.setTokenForTest(t, u.Email, test.GoodPassword)
	s.Do("POST", s.msiUninstallPath(h, env.added.TitleID), nil, http.StatusAccepted)
	execID := s.msiUpcomingUninstallExecID(h)
	s.msiScriptRequest(h, execID, http.StatusOK)
	s.msiPostScriptResult(h, execID, 0)
	s.Do("POST", s.msiInstallPath(h, env.added.TitleID), &installSoftwareRequest{}, http.StatusAccepted)
}

// B14
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreInstallResultsReads() {
	t := s.T()
	env := s.msiSetup(t)
	h := env.host

	// Active.
	uuid := s.msiInstall(h, env.added.TitleID)
	res := s.msiResults(uuid)
	assert.Equal(t, fleet.SoftwareInstallPending, res.Status)
	assert.Equal(t, "ChatGPT", res.SoftwareTitle)
	assert.Equal(t, h.ID, res.HostID)
	assert.Empty(t, res.SoftwarePackage)

	// Queued: a script holds the active slot, so the install waits in the queue.
	h2 := s.msiHost(t, "queued", env.fleetA.ID)
	s.msiRunScript(h2)
	queued := s.msiInstall(h2, env.added.TitleID)
	res = s.msiResults(queued)
	assert.Equal(t, fleet.SoftwareInstallPending, res.Status)
	assert.Equal(t, "ChatGPT", res.SoftwareTitle)
	assert.Empty(t, res.SoftwarePackage)

	// Completed.
	s.msiDetails(h, uuid, http.StatusOK)
	s.msiSucceed(h, uuid)
	assert.Equal(t, fleet.SoftwareInstalled, s.msiResults(uuid).Status)

	// Deleted version: the row stays readable.
	s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_apps/%d", env.added.TitleID, env.added.VersionID), nil,
		http.StatusNoContent, "fleet_id", fmt.Sprint(env.fleetA.ID))
	res = s.msiResults(uuid)
	assert.Equal(t, fleet.SoftwareInstalled, res.Status)
	assert.Equal(t, h.ID, res.HostID)
	// The queued install was canceled with the version, so its result is gone like a canceled package's.
	s.Do("GET", "/api/latest/fleet/software/install/"+queued+"/results", nil, http.StatusNotFound)
}

// B15
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreInstallHostSoftwareStatus() {
	t := s.T()
	env := s.msiSetup(t)
	h := env.host

	sw := s.msiHostSoftware(h, env.added.TitleID)
	require.NotNil(t, sw)
	require.NotNil(t, sw.AppStoreApp)
	assert.Nil(t, sw.Status)

	uuid := s.msiInstall(h, env.added.TitleID)
	sw = s.msiHostSoftware(h, env.added.TitleID)
	require.NotNil(t, sw)
	require.NotNil(t, sw.Status)
	assert.Equal(t, fleet.SoftwareInstallPending, *sw.Status)

	s.msiDetails(h, uuid, http.StatusOK)
	s.msiSucceed(h, uuid)
	sw = s.msiHostSoftware(h, env.added.TitleID)
	require.NotNil(t, sw)
	require.NotNil(t, sw.Status)
	assert.Equal(t, fleet.SoftwareInstalled, *sw.Status)
	require.NotNil(t, sw.AppStoreApp.LastInstall)
	assert.Equal(t, uuid, sw.AppStoreApp.LastInstall.InstallUUID)
	assert.Empty(t, sw.AppStoreApp.LastInstall.CommandUUID)

	execID := s.msiUninstall(h, env.added.TitleID)
	sw = s.msiHostSoftware(h, env.added.TitleID)
	require.NotNil(t, sw)
	require.NotNil(t, sw.Status)
	assert.Equal(t, fleet.SoftwareUninstallPending, *sw.Status)
	s.msiScriptRequest(h, execID, http.StatusOK)
	s.msiPostScriptResult(h, execID, 1)
	sw = s.msiHostSoftware(h, env.added.TitleID)
	require.NotNil(t, sw)
	require.NotNil(t, sw.Status)
	assert.Equal(t, fleet.SoftwareUninstallFailed, *sw.Status)
	require.NotNil(t, sw.AppStoreApp.LastUninstall)
	assert.Equal(t, execID, sw.AppStoreApp.LastUninstall.ExecutionID)

	// A failed install reads as failed_install once retries run out.
	h2 := s.msiHost(t, "failed", env.fleetA.ID)
	s.msiFailAllAttempts(h2, env.added.TitleID)
	sw = s.msiHostSoftware(h2, env.added.TitleID)
	require.NotNil(t, sw)
	require.NotNil(t, sw.Status)
	assert.Equal(t, fleet.SoftwareInstallFailed, *sw.Status)
}

// statusHosts returns the host IDs the list filter returns for a title and status, and checks the count endpoint agrees.
func (s *integrationEnterpriseTestSuite) msiStatusHosts(env msiEnv, status string) []uint {
	var list listHostsResponse
	s.DoJSON("GET", "/api/latest/fleet/hosts", nil, http.StatusOK, &list,
		"software_status", status, "software_title_id", fmt.Sprint(env.added.TitleID), "fleet_id", fmt.Sprint(env.fleetA.ID))
	var count countHostsResponse
	s.DoJSON("GET", "/api/latest/fleet/hosts/count", nil, http.StatusOK, &count,
		"software_status", status, "software_title_id", fmt.Sprint(env.added.TitleID), "fleet_id", fmt.Sprint(env.fleetA.ID))
	s.Require().Equal(len(list.Hosts), count.Count, status)
	var ids []uint
	for _, h := range list.Hosts {
		ids = append(ids, h.ID)
	}
	return ids
}

// msiFailAllAttempts fails the host's install on every attempt until retries run out.
func (s *integrationEnterpriseTestSuite) msiFailAllAttempts(h *fleet.Host, titleID uint) {
	t := s.T()
	uuid := s.msiInstall(h, titleID)
	for attempt := 1; attempt <= fleet.MaxSoftwareInstallAttempts; attempt++ {
		s.msiFail(h, uuid)
		if attempt == fleet.MaxSoftwareInstallAttempts {
			return
		}
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			acts := s.msiUpcomingByType(h.ID, fleet.ActivityInstalledAppStoreApp{}.ActivityName())
			if assert.Len(c, acts, 1) {
				uuid = acts[0].UUID
			}
		}, 5*time.Second, 100*time.Millisecond)
	}
}

// B16, B17
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreInstallCountsAndFilters() {
	t := s.T()
	env := s.msiSetup(t)
	installed, pending, failed, moved, other := env.host, s.msiHost(t, "pending", env.fleetA.ID), s.msiHost(t, "failed", env.fleetA.ID),
		s.msiHost(t, "moved", env.fleetA.ID), s.msiHost(t, "other", env.fleetB.ID)
	// fleet B has its own copy of the app, installed on its host.
	addedB, _ := s.msAdd(env.fleetB.ID, msChatGPTID, http.StatusOK)

	s.msiCompleteInstall(env, installed)
	s.msiInstall(pending, env.added.TitleID)
	s.msiFailAllAttempts(failed, env.added.TitleID)
	s.msiCompleteInstall(env, moved)
	s.Do("POST", "/api/latest/fleet/hosts/transfer", &addHostsToTeamRequest{TeamID: &env.fleetB.ID, HostIDs: []uint{moved.ID}}, http.StatusOK)
	s.msiSucceed(other, s.msiInstall(other, addedB.TitleID))

	// B16: counts are for hosts currently in the fleet.
	app := s.msGetTitle(env.added.TitleID, env.fleetA.ID).AppStoreApps[0]
	require.NotNil(t, app.Status)
	assert.EqualValues(t, 1, app.Status.Installed)
	assert.EqualValues(t, 1, app.Status.Pending)
	assert.EqualValues(t, 1, app.Status.Failed)

	// B17: each filter returns the hosts its count counts.
	assert.ElementsMatch(t, []uint{installed.ID}, s.msiStatusHosts(env, "installed"))
	assert.ElementsMatch(t, []uint{pending.ID}, s.msiStatusHosts(env, "pending"))
	assert.ElementsMatch(t, []uint{failed.ID}, s.msiStatusHosts(env, "failed"))
	for _, st := range []string{"installed", "pending", "failed"} {
		assert.NotContains(t, s.msiStatusHosts(env, st), moved.ID, st)
		assert.NotContains(t, s.msiStatusHosts(env, st), other.ID, st)
	}
}

// B18 for a failed install, B19: cancel and uninstall activities, all in the host feed.
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreInstallCancelActivities() {
	t := s.T()
	env := s.msiSetup(t)
	h := env.host

	uuid := s.msiInstall(h, env.added.TitleID)
	s.msiCancel(h, uuid)
	can := s.msiActivities(fleet.ActivityTypeCanceledInstallAppStoreApp{}.ActivityName(), h.ID)
	require.Len(t, can, 1)
	assert.EqualValues(t, env.added.TitleID, can[0]["software_title_id"])
	assert.Equal(t, fleet.DefaultAppStoreAppVersionName, can[0]["version_name"])
	assert.Equal(t, "windows", can[0]["host_platform"])
	assert.Empty(t, s.msiActivities(fleet.ActivityTypeCanceledInstallSoftware{}.ActivityName(), h.ID))

	// A canceled install is gone from the upcoming list and the next install queues fresh.
	assert.Empty(t, s.msiUpcoming(h.ID))
	u2 := s.msiCompleteInstall(env, h)
	require.NotEqual(t, uuid, u2)

	// Cancel a pending uninstall.
	exec := s.msiUninstall(h, env.added.TitleID)
	s.msiCancel(h, exec)
	cu := s.msiActivities(fleet.ActivityCanceledUninstallAppStoreApp{}.ActivityName(), h.ID)
	require.Len(t, cu, 1)
	assert.EqualValues(t, env.added.TitleID, cu[0]["software_title_id"])
	assert.Equal(t, "ChatGPT", cu[0]["software_title"])
	assert.Equal(t, fleet.DefaultAppStoreAppVersionName, cu[0]["version_name"])
	assert.Empty(t, s.msiActivities(fleet.ActivityTypeCanceledUninstallSoftware{}.ActivityName(), h.ID))

	// Finish an uninstall to emit the uninstall activity, then check the host feed.
	exec = s.msiUninstall(h, env.added.TitleID)
	s.msiScriptRequest(h, exec, http.StatusOK)
	s.msiPostScriptResult(h, exec, 0)
	feed := s.msiHostFeedTypes(h.ID)
	for _, typ := range []string{
		fleet.ActivityInstalledAppStoreApp{}.ActivityName(),
		fleet.ActivityTypeCanceledInstallAppStoreApp{}.ActivityName(),
		fleet.ActivityCanceledUninstallAppStoreApp{}.ActivityName(),
		fleet.ActivityUninstalledAppStoreApp{}.ActivityName(),
	} {
		assert.Contains(t, feed, typ)
	}
	un := s.msiActivities(fleet.ActivityUninstalledAppStoreApp{}.ActivityName(), h.ID)
	require.NotEmpty(t, un)
	assert.Equal(t, fleet.DefaultAppStoreAppVersionName, un[0]["version_name"])
}

// B20: the script queued behind a Store install or uninstall runs after it succeeds, fails, or is canceled.
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreInstallQueueProgression() {
	t := s.T()
	env := s.msiSetup(t)
	h := env.host

	type finish func(uuid string)
	installCases := map[string]finish{
		"success": func(u string) { s.msiSucceed(h, u) },
		"failure": func(u string) { s.msiPostResult(h, u, msiResult{installExit: new(1), output: "x"}) },
		"cancel":  func(u string) { s.msiCancel(h, u) },
	}
	for name, done := range installCases {
		uuid := s.msiInstall(h, env.added.TitleID)
		script := s.msiRunScript(h)
		assert.False(t, s.msiScriptActivated(t, script), name)
		if name == "failure" {
			// The failed install may retry; drop the retry so the queue is clean.
			done(uuid)
			assert.True(t, s.msiScriptActivated(t, script), name)
			s.msiPostScriptResult(h, script, 0)
			for _, a := range s.msiUpcomingByType(h.ID, fleet.ActivityInstalledAppStoreApp{}.ActivityName()) {
				s.msiCancel(h, a.UUID)
			}
			continue
		}
		done(uuid)
		assert.True(t, s.msiScriptActivated(t, script), name)
		s.msiPostScriptResult(h, script, 0)
	}

	// Uninstall success and cancel.
	for _, name := range []string{"uninstall-success", "uninstall-cancel", "uninstall-failure"} {
		exec := s.msiUninstall(h, env.added.TitleID)
		script := s.msiRunScript(h)
		assert.False(t, s.msiScriptActivated(t, script), name)
		switch name {
		case "uninstall-cancel":
			s.msiCancel(h, exec)
		default:
			s.msiScriptRequest(h, exec, http.StatusOK)
			code := 0
			if name == "uninstall-failure" {
				code = 1
			}
			s.msiPostScriptResult(h, exec, code)
		}
		assert.True(t, s.msiScriptActivated(t, script), name)
		s.msiPostScriptResult(h, script, 0)
	}
}

// B21
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreInstallCancelOnFleetChanges() {
	t := s.T()

	type ev struct {
		name string
		run  func(env msiEnv, h *fleet.Host)
	}
	events := []ev{
		{"version delete", func(e msiEnv, h *fleet.Host) {
			s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/software/titles/%d/app_store_apps/%d", e.added.TitleID, e.added.VersionID), nil,
				http.StatusNoContent, "fleet_id", fmt.Sprint(e.fleetA.ID))
		}},
		{"host move", func(e msiEnv, h *fleet.Host) {
			s.Do("POST", "/api/latest/fleet/hosts/transfer", &addHostsToTeamRequest{TeamID: &e.fleetB.ID, HostIDs: []uint{h.ID}}, http.StatusOK)
		}},
		{"fleet delete", func(e msiEnv, h *fleet.Host) {
			s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/fleets/%d", e.fleetA.ID), nil, http.StatusOK)
		}},
	}
	for _, c := range events {
		for _, uninstall := range []bool{false, true} {
			e := s.msiSetupAgain(t, strings.ReplaceAll(c.name, " ", "")+fmt.Sprint(uninstall))
			h := e.host
			var script string
			if !uninstall {
				s.msiInstall(h, e.added.TitleID)
			} else {
				s.msiCompleteInstall(e, h)
				s.msiUninstall(h, e.added.TitleID)
			}
			script = s.msiRunScript(h)
			require.False(t, s.msiScriptActivated(t, script), c.name)

			c.run(e, h)

			assert.True(t, s.msiScriptActivated(t, script), "%s uninstall=%v", c.name, uninstall)
			s.msiDownload(h, http.StatusForbidden)
		}
	}
}

// msiSetupAgain builds an independent fleet, app, and host so each cancel case starts clean.
func (s *integrationEnterpriseTestSuite) msiSetupAgain(t *testing.T, tag string) msiEnv {
	env := msiEnv{store: newFakeMicrosoftStore(t), storeID: msChatGPTID}
	for i, dst := range []**fleet.Team{&env.fleetA, &env.fleetB} {
		var resp teamResponse
		s.DoJSON("POST", "/api/latest/fleet/fleets", &createTeamRequest{Name: new(fmt.Sprintf("%s-%s-%d", t.Name(), tag, i))}, http.StatusOK, &resp)
		*dst = resp.Team
	}
	env.added, _ = s.msAdd(env.fleetA.ID, msChatGPTID, http.StatusOK)
	env.host = s.msiHost(t, tag, env.fleetA.ID)
	return env
}

// B22
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreInstallFirstAddedVersionWins() {
	t := s.T()
	env := s.msiSetup(t)
	h := env.host
	second, _ := s.msAdd(env.fleetA.ID, msChatGPTID, http.StatusOK, func(r *addAppStoreAppRequest) {
		r.Name = "v2"
		r.InstallScript = new("Write-Output 'second version'")
	})
	require.Equal(t, env.added.TitleID, second.TitleID)

	uuid := s.msiInstall(h, env.added.TitleID)
	d := s.msiDetails(h, uuid, http.StatusOK)
	assert.NotContains(t, d.InstallScript, "second version")
	assert.Contains(t, d.InstallScript, "'"+env.storeID+"'")

	// The second request returns the pending error and queues nothing.
	code, body := s.msiStatus("POST", s.msiInstallPath(h, env.added.TitleID), &installSoftwareRequest{})
	assert.Equal(t, http.StatusBadRequest, code)
	assert.Contains(t, body, "already has a pending install/uninstall")
	assert.Len(t, s.msiUpcomingByType(h.ID, fleet.ActivityInstalledAppStoreApp{}.ActivityName()), 1)
}

// B24
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreInstallFailedRetries() {
	t := s.T()
	env := s.msiSetup(t)
	h := env.host

	uuid := s.msiInstall(h, env.added.TitleID)
	seen := map[string]struct{}{uuid: {}}
	for attempt := 1; attempt < fleet.MaxSoftwareInstallAttempts; attempt++ {
		s.msiDetails(h, uuid, http.StatusOK)
		s.msiFail(h, uuid)
		var next string
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			acts := s.msiUpcomingByType(h.ID, fleet.ActivityInstalledAppStoreApp{}.ActivityName())
			if assert.Len(c, acts, 1, "attempt %d retries", attempt) {
				next = acts[0].UUID
			}
		}, 5*time.Second, 100*time.Millisecond)
		_, dup := seen[next]
		require.False(t, dup)
		seen[next] = struct{}{}
		uuid = next
	}
	// The last attempt fails for good.
	s.msiFail(h, uuid)
	time.Sleep(500 * time.Millisecond)
	assert.Empty(t, s.msiUpcomingByType(h.ID, fleet.ActivityInstalledAppStoreApp{}.ActivityName()))
	assert.Equal(t, fleet.SoftwareInstallFailed, s.msiResults(uuid).Status)
}

func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreInstallPolicyAttemptLimit() {
	t := s.T()
	ctx := t.Context()
	env := s.msiSetup(t)
	h := env.host

	p, err := s.ds.NewTeamPolicy(ctx, env.fleetA.ID, nil, fleet.PolicyPayload{Name: t.Name(), Query: "SELECT 1 WHERE 0;", Platform: "windows"})
	require.NoError(t, err)
	var mod fleet.ModifyPolicyResponse
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/policies/%d", p.ID), fleet.ModifyPolicyRequest{
		AutomationType:               optjson.Any[fleet.PolicyAutomation]{Set: true, Valid: true, Value: fleet.PolicyAutomationSoftware},
		SoftwareTitleID:              optjson.Any[uint]{Set: true, Valid: true, Value: env.added.TitleID},
		ContinuousAutomationsEnabled: new(true),
	}, http.StatusOK, &mod)

	queued := func() string {
		acts := s.msiUpcomingByType(h.ID, fleet.ActivityInstalledAppStoreApp{}.ActivityName())
		if len(acts) == 0 {
			return ""
		}
		return acts[0].UUID
	}

	// A continuously failing policy whose install always fails stops queuing installs once the host reaches the
	// automatic install limit, as packages do.
	var attempts, reports int
	for ; reports < 2*fleet.MaxPolicyAutomationInstallAttempts; reports++ {
		var out submitDistributedQueryResultsResponse
		s.DoJSONWithoutAuth("POST", "/api/osquery/distributed/write", genDistributedReqWithPolicyResults(h, map[uint]*bool{p.ID: new(false)}), http.StatusOK, &out)
		time.Sleep(200 * time.Millisecond)
		uuid := queued()
		if uuid == "" {
			break
		}
		for uuid != "" {
			s.msiDetails(h, uuid, http.StatusOK)
			s.msiFail(h, uuid)
			attempts++
			time.Sleep(200 * time.Millisecond)
			uuid = queued()
		}
	}
	require.Less(t, reports, 2*fleet.MaxPolicyAutomationInstallAttempts, "installs kept queuing after %d attempts", attempts)
	require.LessOrEqual(t, attempts, fleet.MaxPolicyAutomationInstallAttempts)
}

// B25
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreInstallDownloadGate() {
	t := s.T()
	env := s.msiSetup(t)
	h := env.host
	other := s.msiHost(t, "other", env.fleetA.ID)

	// No Store install.
	s.msiDownload(h, http.StatusForbidden)

	// Pending install opens it for that host only.
	uuid := s.msiInstall(h, env.added.TitleID)
	assert.Contains(t, s.msiDownload(h, http.StatusOK), msiPlaceholderText)
	s.msiDownload(other, http.StatusForbidden)

	// Finished.
	s.msiSucceed(h, uuid)
	s.msiDownload(h, http.StatusForbidden)

	// Uninstall row only.
	exec := s.msiUninstall(h, env.added.TitleID)
	s.msiDownload(h, http.StatusForbidden)
	s.msiScriptRequest(h, exec, http.StatusOK)
	s.msiPostScriptResult(h, exec, 0)

	// Canceled.
	u2 := s.msiInstall(h, env.added.TitleID)
	s.msiCancel(h, u2)
	s.msiDownload(h, http.StatusForbidden)

	// Failed pre-install query.
	// It retries up to the attempt limit, and the gate opens for each retry, so exhaust them first.
	u3 := s.msiInstall(h, env.added.TitleID)
	for attempt := 1; attempt <= fleet.MaxSoftwareInstallAttempts; attempt++ {
		s.msiPostResult(h, u3, msiResult{pre: new("")})
		if attempt == fleet.MaxSoftwareInstallAttempts {
			break
		}
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			acts := s.msiUpcomingByType(h.ID, fleet.ActivityInstalledAppStoreApp{}.ActivityName())
			if assert.Len(c, acts, 1) {
				u3 = acts[0].UUID
			}
		}, 5*time.Second, 100*time.Millisecond)
	}
	s.msiDownload(h, http.StatusForbidden)

	// Installer ID 0 never serves a package even with a package installer on the host's fleet.
	s.msiInstall(h, env.added.TitleID)
	assert.Equal(t, msiPlaceholderText+".\n", s.msiDownload(h, http.StatusOK))
}

// B26
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreInstallResultAccess() {
	t := s.T()
	env := s.msiSetup(t)
	defer s.msiAsAdmin()
	h := env.host
	hostB := s.msiHost(t, "fleetb", env.fleetB.ID)
	_, _ = s.msAdd(env.fleetB.ID, msChatGPTID, http.StatusOK)

	uuid := s.msiInstall(h, env.added.TitleID)

	// A maintainer on fleet B reads fleet B's host but not fleet A's results.
	u := s.msUser(t, "msi-fleetb-maint", nil, []fleet.UserTeam{{Team: *env.fleetB, Role: fleet.RoleMaintainer}})
	s.setTokenForTest(t, u.Email, test.GoodPassword)
	s.Do("GET", "/api/latest/fleet/software/install/"+uuid+"/results", nil, http.StatusForbidden)
	s.msiAsAdmin()
	s.Do("GET", "/api/latest/fleet/software/install/"+uuid+"/results", nil, http.StatusOK)

	// A device token reads its own host's install result but not another host's.
	s.DoRawNoAuth("GET", fmt.Sprintf("/api/latest/fleet/device/%s/software/install/%s/results", s.msiToken(h), uuid), nil, http.StatusOK)
	s.DoRawNoAuth("GET", fmt.Sprintf("/api/latest/fleet/device/%s/software/install/%s/results", s.msiToken(hostB), uuid), nil, http.StatusNotFound)
}

// B27
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreInstallPlatformGuards() {
	t := s.T()
	ctx := t.Context()
	env := s.msiSetup(t)

	for _, platform := range []string{"darwin", "ios", "ipados", "android", "ubuntu", "chrome"} {
		h := createOrbitEnrolledHost(t, platform, "-msi-"+platform, s.ds)
		require.NoError(t, s.ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&env.fleetA.ID, []uint{h.ID})))
		code, _ := s.msiStatus("POST", s.msiInstallPath(h, env.added.TitleID), &installSoftwareRequest{})
		assert.GreaterOrEqual(t, code, 400, platform)
		assert.Less(t, code, 500, platform)
		assert.Zero(t, s.msiQueuedCount(t, h.ID), platform)
		var apple int
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &apple, `SELECT COUNT(*) FROM host_vpp_software_installs WHERE host_id = ?`, h.ID)
		})
		assert.Zero(t, apple, platform)
	}

	// A Windows host without fleetd gets today's error.
	osq, err := s.ds.NewHost(ctx, &fleet.Host{
		DetailUpdatedAt: time.Now(), LabelUpdatedAt: time.Now(), PolicyUpdatedAt: time.Now(), SeenTime: time.Now(),
		OsqueryHostID: new(t.Name() + "-osq"), NodeKey: new(t.Name() + "-osq"), UUID: t.Name() + "-osq-uuid",
		Hostname: t.Name() + "-osq", Platform: "windows", TeamID: &env.fleetA.ID,
	})
	require.NoError(t, err)
	code, body := s.msiStatus("POST", s.msiInstallPath(osq, env.added.TitleID), &installSoftwareRequest{})
	assert.Equal(t, http.StatusUnprocessableEntity, code)
	assert.Contains(t, body, "fleetd")
	assert.Zero(t, s.msiQueuedCount(t, osq.ID))

	// A Windows host never takes the Apple or Android path.
	s.Do("POST", s.msiInstallPath(env.host, env.added.TitleID), &installSoftwareRequest{}, http.StatusAccepted)
	var apple int
	mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &apple, `SELECT COUNT(*) FROM host_vpp_software_installs WHERE host_id = ?`, env.host.ID)
	})
	assert.Zero(t, apple)
}

// B29: the guards that kept Store apps from installing are gone.
func (s *integrationEnterpriseTestSuite) TestMicrosoftStoreInstallGuardsRemoved() {
	t := s.T()
	env := s.msiSetup(t, func(r *addAppStoreAppRequest) { r.SelfService = true })
	h := env.host

	sw := s.msiHostSoftware(h, env.added.TitleID)
	require.NotNil(t, sw)
	require.NotNil(t, sw, "available software lists the Store app")
	require.NotNil(t, sw.AppStoreApp)

	s.Do("PUT", "/api/latest/fleet/setup_experience/software",
		&putSetupExperienceSoftwareRequest{Platform: "windows", TeamID: env.fleetA.ID, TitleIDs: []uint{env.added.TitleID}}, http.StatusOK)

	s.Do("POST", "/api/latest/fleet/policies",
		map[string]any{"fleet_id": env.fleetA.ID, "name": t.Name() + " policy", "query": "SELECT 1", "platform": "windows",
			"automation_type": fleet.PolicyAutomationSoftware, "software_title_id": env.added.TitleID}, http.StatusOK)

	s.Do("POST", s.msiInstallPath(h, env.added.TitleID), &installSoftwareRequest{}, http.StatusAccepted)
}
