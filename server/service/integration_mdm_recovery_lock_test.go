package service

// Apple recovery lock password tests for the MDM suite.
//
// Belongs here: the recovery lock password setting in app config and fleet config, and the end-to-end
// flow of setting, rotating, and viewing a host's recovery lock password.
//
// Does not belong here: disk encryption keys (integration_mdm_disk_encryption_test.go) and
// lock/wipe commands (integration_mdm_commands_test.go).

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/mdm/mdmtest"
	"github.com/fleetdm/fleet/v4/pkg/optjson"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/push"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	micromdm "github.com/micromdm/micromdm/mdm/mdm"
	"github.com/micromdm/plist"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (s *integrationMDMTestSuite) TestAppConfigMDMRecoveryLockPassword() {
	t := s.T()

	// by default, recovery lock password is disabled
	acResp := appConfigResponse{}
	s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
	assert.False(t, acResp.MDM.EnableRecoveryLockPassword.Value)

	// enable recovery lock password
	acResp = appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
		"mdm": { "macos_recovery_lock_password_enabled": true }
  }`), http.StatusOK, &acResp)
	assert.True(t, acResp.MDM.EnableRecoveryLockPassword.Value)
	enabledActID := s.lastActivityMatches(fleet.ActivityTypeEnabledRecoveryLockPasswords{}.ActivityName(),
		`{"fleet_id": null, "fleet_name": null}`, 0)

	// check that it's returned by GET /config
	acResp = appConfigResponse{}
	s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
	assert.True(t, acResp.MDM.EnableRecoveryLockPassword.Value)

	// patch without specifying recovery lock password should not alter it
	acResp = appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
		"org_info": { "org_name": "test-org" }
  }`), http.StatusOK, &acResp)
	assert.True(t, acResp.MDM.EnableRecoveryLockPassword.Value)
	// verify no new recovery lock password activity was created
	s.lastActivityMatches(fleet.ActivityTypeEnabledRecoveryLockPasswords{}.ActivityName(),
		``, enabledActID)

	// patch with same value should not create new activity
	acResp = appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
		"mdm": { "macos_recovery_lock_password_enabled": true }
  }`), http.StatusOK, &acResp)
	assert.True(t, acResp.MDM.EnableRecoveryLockPassword.Value)
	s.lastActivityMatches(fleet.ActivityTypeEnabledRecoveryLockPasswords{}.ActivityName(),
		``, enabledActID)

	// disable recovery lock password
	acResp = appConfigResponse{}
	s.DoJSON("PATCH", "/api/latest/fleet/config", json.RawMessage(`{
		"mdm": { "macos_recovery_lock_password_enabled": false }
  }`), http.StatusOK, &acResp)
	assert.False(t, acResp.MDM.EnableRecoveryLockPassword.Value)
	s.lastActivityMatches(fleet.ActivityTypeDisabledRecoveryLockPasswords{}.ActivityName(),
		`{"fleet_id": null, "fleet_name": null}`, 0)

	// check that it's returned by GET /config
	acResp = appConfigResponse{}
	s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
	assert.False(t, acResp.MDM.EnableRecoveryLockPassword.Value)
}

func (s *integrationMDMTestSuite) TestRemovedMDMConfigKeys() {
	t := s.T()

	team, err := s.ds.NewTeam(t.Context(), &fleet.Team{Name: t.Name()})
	require.NoError(t, err)

	removedMsg := func(key string) string {
		return `The "` + key + `" parameter is not available anymore. What to use instead: https://fleetdm.com/learn-more-about/fleet-5-upgrade`
	}
	recoveryLockMsg := removedMsg("enable_recovery_lock_password")
	macOSMsg := removedMsg("require_all_software_macos")
	windowsMsg := removedMsg("require_all_software_windows")
	windowsMDMMsg := removedMsg("windows_enabled_and_configured")
	windowsMigrationMsg := removedMsg("windows_migration_enabled")
	managedMsg := removedMsg("enable_managed_local_account")
	adminMsg := removedMsg("enable_create_local_admin_account")
	accountTypeMsg := removedMsg("end_user_local_account_type")

	for _, tc := range []struct {
		name, method, path, body, want string
	}{
		{"config recovery lock", "PATCH", "/api/latest/fleet/config", `{"mdm": {"enable_recovery_lock_password": true}}`, recoveryLockMsg},
		{"config setup_experience", "PATCH", "/api/latest/fleet/config", `{"mdm": {"setup_experience": {"require_all_software_macos": true}}}`, macOSMsg},
		{"config setup_experience", "PATCH", "/api/latest/fleet/config", `{"mdm": {"setup_experience": {"require_all_software_windows": true}}}`, windowsMsg},
		{"config dry run", "PATCH", "/api/latest/fleet/config?dry_run=true", `{"mdm": {"enable_recovery_lock_password": true}}`, recoveryLockMsg},
		{"config force", "PATCH", "/api/latest/fleet/config?force=true", `{"mdm": {"enable_recovery_lock_password": true}}`, recoveryLockMsg},
		{
			"config old and new together", "PATCH", "/api/latest/fleet/config",
			`{"mdm": {"macos_recovery_lock_password_enabled": true, "enable_recovery_lock_password": true}}`, recoveryLockMsg,
		},
		{"config windows mdm", "PATCH", "/api/latest/fleet/config", `{"mdm": {"windows_enabled_and_configured": false}}`, windowsMDMMsg},
		{"config windows migration", "PATCH", "/api/latest/fleet/config", `{"mdm": {"windows_migration_enabled": true}}`, windowsMigrationMsg},
		{
			"config with another setting", "PATCH", "/api/latest/fleet/config",
			`{"org_info": {"org_name": "set by a rejected request"}, "mdm": {"windows_migration_enabled": true}}`, windowsMigrationMsg,
		},
		{"fleet recovery lock", "PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d", team.ID), `{"mdm": {"enable_recovery_lock_password": "yes"}}`, recoveryLockMsg},
		{"fleet setup_experience", "PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d", team.ID), `{"mdm": {"setup_experience": {"require_all_software_macos": true}}}`, macOSMsg},
		{
			"fleet differently cased", "PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d", team.ID),
			`{"MDM": {"Enable_Recovery_Lock_Password": true}}`, removedMsg("Enable_Recovery_Lock_Password"),
		},
		{
			"config differently cased", "PATCH", "/api/latest/fleet/config",
			`{"mdm": {"SETUP_EXPERIENCE": {"Require_All_Software_MacOS": true}}}`, removedMsg("Require_All_Software_MacOS"),
		},
		{
			"fleet spec", "POST", "/api/latest/fleet/spec/fleets",
			fmt.Sprintf(`{"specs": [{"name": %q, "mdm": {"setup_experience": {"require_all_software_windows": true}}}]}`, team.Name), windowsMsg,
		},
		{
			"fleet spec force", "POST", "/api/latest/fleet/spec/fleets?force=true",
			fmt.Sprintf(`{"specs": [{"name": %q, "mdm": {"enable_recovery_lock_password": true}}]}`, team.Name), recoveryLockMsg,
		},
		{"setup experience", "PATCH", "/api/latest/fleet/setup_experience", `{"require_all_software_macos": true}`, macOSMsg},
		{"config managed account", "PATCH", "/api/latest/fleet/config", `{"mdm": {"setup_experience": {"enable_managed_local_account": true}}}`, managedMsg},
		{"config admin account", "PATCH", "/api/latest/fleet/config", `{"mdm": {"setup_experience": {"enable_create_local_admin_account": true}}}`, adminMsg},
		{"config account type", "PATCH", "/api/latest/fleet/config", `{"mdm": {"setup_experience": {"end_user_local_account_type": "standard"}}}`, accountTypeMsg},
		{"config windows managed account", "PATCH", "/api/latest/fleet/config", `{"mdm": {"windows_settings": {"enable_managed_local_account": false}}}`, managedMsg},
		{
			"fleet windows managed account", "PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d", team.ID),
			`{"mdm": {"windows_settings": {"Enable_Managed_Local_Account": true}}}`, removedMsg("Enable_Managed_Local_Account"),
		},
		{
			"fleet managed account with its replacement", "PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d", team.ID),
			`{"mdm": {"setup_experience": {"macos_managed_local_account_enabled": true, "enable_managed_local_account": true}}}`, managedMsg,
		},
		{
			"fleet spec windows managed account", "POST", "/api/latest/fleet/spec/fleets",
			fmt.Sprintf(`{"specs": [{"name": %q, "mdm": {"windows_settings": {"enable_managed_local_account": true}}}]}`, team.Name), managedMsg,
		},
		{
			"fleet spec account type", "POST", "/api/latest/fleet/spec/fleets",
			fmt.Sprintf(`{"specs": [{"name": %q, "mdm": {"setup_experience": {"end_user_local_account_type": "none"}}}]}`, team.Name), accountTypeMsg,
		},
		{"setup experience managed account", "PATCH", "/api/latest/fleet/setup_experience", `{"enable_managed_local_account": true}`, managedMsg},
		{"setup experience admin account", "PATCH", "/api/latest/fleet/setup_experience", fmt.Sprintf(`{"fleet_id": %d, "enable_create_local_admin_account": true}`, team.ID), adminMsg},
		{"setup experience account type", "PATCH", "/api/latest/fleet/setup_experience", `{"end_user_local_account_type": "admin"}`, accountTypeMsg},
		{"setup experience fleet", "PATCH", "/api/latest/fleet/setup_experience", fmt.Sprintf(`{"fleet_id": %d, "require_all_software_windows": true}`, team.ID), windowsMsg},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := s.DoRaw(tc.method, tc.path, []byte(tc.body), http.StatusUnprocessableEntity)
			require.Contains(t, extractServerErrorText(res.Body), tc.want)
		})
	}

	// nothing was saved by the rejected requests
	acResp := appConfigResponse{}
	s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
	require.False(t, acResp.MDM.EnableRecoveryLockPassword.Value)
	require.False(t, acResp.MDM.MacOSSetup.RequireAllSoftware)
	require.False(t, acResp.MDM.MacOSSetup.RequireAllSoftwareWindows)
	require.False(t, acResp.MDM.WindowsMigrationEnabled)
	require.False(t, acResp.MDM.MacOSSetup.EnableManagedLocalAccount.Value)
	require.Equal(t, "admin", acResp.MDM.MacOSSetup.EndUserLocalAccountType.Value)
	require.NotEqual(t, "set by a rejected request", acResp.OrgInfo.OrgName)
	teamResp := getTeamResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/fleets/%d", team.ID), nil, http.StatusOK, &teamResp)
	require.False(t, teamResp.Team.Config.MDM.EnableRecoveryLockPassword)
	require.False(t, teamResp.Team.Config.MDM.MacOSSetup.RequireAllSoftware)
	require.False(t, teamResp.Team.Config.MDM.MacOSSetup.RequireAllSoftwareWindows)

	// nor does a rejected request clear a setting that is on
	s.Do("PATCH", "/api/latest/fleet/config", json.RawMessage(`{"mdm": {"macos_recovery_lock_password_enabled": true, "windows_mdm_enabled": true}}`),
		http.StatusOK)
	t.Cleanup(func() {
		s.Do("PATCH", "/api/latest/fleet/config", json.RawMessage(`{"mdm": {"macos_recovery_lock_password_enabled": false}}`), http.StatusOK)
	})
	s.Do("PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d", team.ID), json.RawMessage(`{"mdm": {"macos_recovery_lock_password_enabled": true}}`),
		http.StatusOK)
	s.DoRaw("PATCH", "/api/latest/fleet/config", []byte(`{"mdm": {"macos_recovery_lock_password_enabled": false, "enable_recovery_lock_password": false}}`),
		http.StatusUnprocessableEntity)
	s.DoRaw("PATCH", "/api/latest/fleet/config", []byte(`{"mdm": {"windows_mdm_enabled": false, "windows_enabled_and_configured": false}}`),
		http.StatusUnprocessableEntity)
	s.DoRaw("PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d", team.ID), []byte(`{"mdm": {"enable_recovery_lock_password": false}}`),
		http.StatusUnprocessableEntity)
	acResp = appConfigResponse{}
	s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
	require.True(t, acResp.MDM.EnableRecoveryLockPassword.Value)
	require.True(t, acResp.MDM.WindowsEnabledAndConfigured)
	teamResp = getTeamResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/fleets/%d", team.ID), nil, http.StatusOK, &teamResp)
	require.True(t, teamResp.Team.Config.MDM.EnableRecoveryLockPassword)

	// a value that only looks like an old name isn't rejected
	s.DoRaw("PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d", team.ID), []byte(`{"description": "enable_recovery_lock_password"}`), http.StatusOK)

	// the old names don't come back in responses
	res := s.DoRaw("GET", "/api/latest/fleet/config", nil, http.StatusOK)
	body, err := io.ReadAll(res.Body)
	require.NoError(t, err)
	require.Contains(t, string(body), `"macos_recovery_lock_password_enabled"`)
	require.Contains(t, string(body), `"macos_require_all_software"`)
	require.Contains(t, string(body), `"windows_require_all_software"`)
	require.Contains(t, string(body), `"windows_mdm_enabled"`)
	require.Contains(t, string(body), `"windows_mdm_migration_enabled"`)
	require.NotContains(t, string(body), `"require_all_software_macos"`)
	require.NotContains(t, string(body), `"require_all_software_windows"`)
	require.NotContains(t, string(body), `"enable_recovery_lock_password"`)
	require.NotContains(t, string(body), `"windows_enabled_and_configured"`)
	require.Contains(t, string(body), `"macos_managed_local_account_enabled"`)
	require.Contains(t, string(body), `"macos_end_user_local_account_type"`)
	require.Contains(t, string(body), `"windows_managed_local_account_enabled"`)
	require.NotContains(t, string(body), `"enable_managed_local_account"`)
	require.NotContains(t, string(body), `"enable_create_local_admin_account"`)
	require.NotContains(t, string(body), `"end_user_local_account_type"`)
	require.NotContains(t, string(body), `"windows_migration_enabled"`)
}

func (s *integrationMDMTestSuite) TestTeamsMDMRecoveryLockPassword() {
	t := s.T()

	// create a team
	teamName := t.Name()
	team := &fleet.Team{
		Name:        teamName,
		Description: "team for testing recovery lock password",
	}
	var createTeamResp teamResponse
	s.DoJSON("POST", "/api/latest/fleet/fleets", team, http.StatusOK, &createTeamResp)
	require.NotZero(t, createTeamResp.Team.ID)
	team = createTeamResp.Team

	// enable recovery lock password via modify team endpoint
	var modResp teamResponse
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d", team.ID), fleet.TeamPayload{
		MDM: &fleet.TeamPayloadMDM{
			EnableRecoveryLockPassword: optjson.SetBool(true),
		},
	}, http.StatusOK, &modResp)
	require.True(t, modResp.Team.Config.MDM.EnableRecoveryLockPassword)
	s.lastActivityOfTypeMatches(fleet.ActivityTypeEnabledRecoveryLockPasswords{}.ActivityName(),
		fmt.Sprintf(`{"fleet_id": %d, "fleet_name": %q}`, team.ID, teamName), 0)

	// check it's returned by GET
	teamResp := getTeamResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/fleets/%d", team.ID), nil, http.StatusOK, &teamResp)
	require.True(t, teamResp.Team.Config.MDM.EnableRecoveryLockPassword)

	// patch with same value should not create new activity
	lastActID := s.lastActivityOfTypeMatches(fleet.ActivityTypeEnabledRecoveryLockPasswords{}.ActivityName(),
		``, 0)
	modResp = teamResponse{}
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d", team.ID), fleet.TeamPayload{
		MDM: &fleet.TeamPayloadMDM{
			EnableRecoveryLockPassword: optjson.SetBool(true),
		},
	}, http.StatusOK, &modResp)
	require.True(t, modResp.Team.Config.MDM.EnableRecoveryLockPassword)
	s.lastActivityOfTypeMatches(fleet.ActivityTypeEnabledRecoveryLockPasswords{}.ActivityName(),
		``, lastActID)

	// disable recovery lock password
	modResp = teamResponse{}
	s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d", team.ID), fleet.TeamPayload{
		MDM: &fleet.TeamPayloadMDM{
			EnableRecoveryLockPassword: optjson.SetBool(false),
		},
	}, http.StatusOK, &modResp)
	require.False(t, modResp.Team.Config.MDM.EnableRecoveryLockPassword)
	s.lastActivityOfTypeMatches(fleet.ActivityTypeDisabledRecoveryLockPasswords{}.ActivityName(),
		fmt.Sprintf(`{"fleet_id": %d, "fleet_name": %q}`, team.ID, teamName), 0)

	// check it's returned by GET
	teamResp = getTeamResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/fleets/%d", team.ID), nil, http.StatusOK, &teamResp)
	require.False(t, teamResp.Team.Config.MDM.EnableRecoveryLockPassword)

	// test via apply team specs
	teamSpecs := applyTeamSpecsRequest{Specs: []*fleet.TeamSpec{{
		Name: teamName,
		MDM: fleet.TeamSpecMDM{
			EnableRecoveryLockPassword: optjson.SetBool(true),
		},
	}}}
	s.Do("POST", "/api/latest/fleet/spec/fleets", teamSpecs, http.StatusOK)

	// check it's enabled
	teamResp = getTeamResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/fleets/%d", team.ID), nil, http.StatusOK, &teamResp)
	require.True(t, teamResp.Team.Config.MDM.EnableRecoveryLockPassword)

	// apply with recovery lock password disabled
	teamSpecs = applyTeamSpecsRequest{Specs: []*fleet.TeamSpec{{
		Name: teamName,
		MDM: fleet.TeamSpecMDM{
			EnableRecoveryLockPassword: optjson.SetBool(false),
		},
	}}}
	s.Do("POST", "/api/latest/fleet/spec/fleets", teamSpecs, http.StatusOK)

	// check it's disabled
	teamResp = getTeamResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/fleets/%d", team.ID), nil, http.StatusOK, &teamResp)
	require.False(t, teamResp.Team.Config.MDM.EnableRecoveryLockPassword)

	// create a new team via spec with recovery lock password enabled
	newTeamName := teamName + "2"
	teamSpecs = applyTeamSpecsRequest{Specs: []*fleet.TeamSpec{{
		Name: newTeamName,
		MDM: fleet.TeamSpecMDM{
			EnableRecoveryLockPassword: optjson.SetBool(true),
		},
	}}}
	var specResp applyTeamSpecsResponse
	s.DoJSON("POST", "/api/latest/fleet/spec/fleets", teamSpecs, http.StatusOK, &specResp)
	newTeamID := specResp.TeamIDsByName[newTeamName]
	require.NotZero(t, newTeamID)

	// check the new team has recovery lock password enabled
	teamResp = getTeamResponse{}
	s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/fleets/%d", newTeamID), nil, http.StatusOK, &teamResp)
	require.True(t, teamResp.Team.Config.MDM.EnableRecoveryLockPassword)
}

// TestRecoveryLockPasswordIntegration is a comprehensive test for the recovery lock password feature.
// It tests various scenarios including:
// - MDM on, feature on/off transitions
// - Cron job sending commands and host state transitions
// - MDM command acknowledgment (verified) and error (failed) handling
// - Host details API returning correct recovery lock password information
// - Activities being reported correctly
// - Rotate password API (premium feature)
// - Feature toggled off with hosts in different states
func (s *integrationMDMTestSuite) TestRecoveryLockPasswordIntegration() {
	t := s.T()

	// Create a helper to create an Apple Silicon macOS host (required for recovery lock)
	createAppleSiliconHost := func(t *testing.T) (*fleet.Host, *mdmtest.TestAppleMDMClient) {
		t.Helper()
		host, mdmClient := createHostThenEnrollMDM(s.ds, s.server.URL, t)
		// Set the CPU type to ARM (Apple Silicon) - required for recovery lock
		host.CPUType = "arm64"
		err := s.ds.UpdateHost(t.Context(), host)
		require.NoError(t, err)
		return host, mdmClient
	}

	// Helper to run the recovery lock cron job
	runRecoveryLockCron := func(t *testing.T) {
		t.Helper()
		logger := slog.New(slog.NewTextHandler(io.Discard, nil))
		err := apple_mdm.SendRecoveryLockCommands(t.Context(), s.ds, s.mdmCommander, logger, s.fleetSvc.NewActivity)
		require.NoError(t, err)
	}

	// Helper that walks the two-command handshake a recovery lock operation now takes: the
	// device acknowledges SetRecoveryLock, Fleet responds by enqueuing VerifyRecoveryLock,
	// and only once the device acknowledges that too does the staged password become the
	// host's active one. Returns the SetRecoveryLock command that was acknowledged.
	ackSetThenVerify := func(t *testing.T, mdmClient *mdmtest.TestAppleMDMClient) *mdm.Command {
		t.Helper()
		setCmd, err := mdmClient.Idle()
		require.NoError(t, err)
		require.NotNil(t, setCmd)
		require.Equal(t, "SetRecoveryLock", setCmd.Command.RequestType)

		// The verify command is enqueued while this acknowledgment is being handled, so it
		// may not ride back on that same response; fall back to the next check-in.
		verifyCmd, err := mdmClient.Acknowledge(setCmd.CommandUUID)
		require.NoError(t, err)
		if verifyCmd == nil {
			verifyCmd, err = mdmClient.Idle()
			require.NoError(t, err)
		}
		require.NotNil(t, verifyCmd, "acknowledging SetRecoveryLock should enqueue VerifyRecoveryLock")
		require.Equal(t, "VerifyRecoveryLock", verifyCmd.Command.RequestType)

		// An acknowledgment alone isn't a pass: the verdict rides in PasswordVerified.
		_, err = mdmClient.AcknowledgeVerifyRecoveryLock(verifyCmd.CommandUUID, true)
		require.NoError(t, err)
		return setCmd
	}

	// renewSCEP queues a SCEP renewal for the host and has the device install it while it keeps
	// deferring everything else, as a Mac that wakes with commands queued does. It returns the
	// next command the device gets after the renewal.
	renewSCEP := func(t *testing.T, host *fleet.Host, mdmClient *mdmtest.TestAppleMDMClient) *mdm.Command {
		t.Helper()
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(t.Context(), `UPDATE nano_cert_auth_associations
				SET cert_not_valid_after = DATE_SUB(CURDATE(), INTERVAL 1 YEAR) WHERE id = ?`, host.UUID)
			return err
		})
		apnsCert, apnsKey, err := generateCertWithAPNsTopic()
		require.NoError(t, err)
		fleetCfg := config.TestConfig()
		config.SetTestMDMConfig(t, &fleetCfg, apnsCert, apnsKey, "")
		require.NoError(t, RenewSCEPCertificates(t.Context(), slog.New(slog.DiscardHandler), s.ds, &fleetCfg, s.mdmCommander, s.acmeSvc))

		cmd, err := mdmClient.Idle()
		require.NoError(t, err)
		for cmd != nil && cmd.Command.RequestType != "InstallProfile" {
			cmd, err = mdmClient.NotNow(cmd.CommandUUID)
			require.NoError(t, err)
		}
		require.NotNil(t, cmd, "expected the SCEP renewal InstallProfile command")
		var renewal micromdm.CommandPayload
		require.NoError(t, plist.Unmarshal(cmd.Raw, &renewal))
		cmd, err = mdmClient.Renew(cmd.CommandUUID, renewal.Command.InstallProfile.Payload)
		require.NoError(t, err)
		return cmd
	}

	// Helper to get host details and return recovery lock password status
	getHostRecoveryLockStatus := func(hostID uint) *fleet.HostMDMRecoveryLockPassword {
		var getHostResp getHostResponse
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d", hostID), nil, http.StatusOK, &getHostResp)
		return &getHostResp.Host.MDM.OSSettings.RecoveryLockPassword
	}

	// archivedSetCommandUUIDs returns the SetRecoveryLock commands whose passwords Fleet
	// cannot rule out as the one the device holds, newest first. The archive is a DB-only
	// backstop with no read path, so this reads it directly.
	archivedSetCommandUUIDs := func(t *testing.T, hostUUID string) []string {
		t.Helper()
		var cmdUUIDs []string
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(t.Context(), q, &cmdUUIDs, `
				SELECT COALESCE(set_command_uuid, '')
				FROM host_recovery_key_password_archive
				WHERE host_uuid = ? ORDER BY id DESC`, hostUUID)
		})
		return cmdUUIDs
	}

	// =========================================================================
	// Test 1: MDM on, feature off - hosts should not get recovery lock password
	// =========================================================================
	t.Run("MDM on, feature off - no recovery lock password set", func(t *testing.T) {
		// Ensure recovery lock password is disabled (default)
		acResp := appConfigResponse{}
		s.DoJSON("GET", "/api/latest/fleet/config", nil, http.StatusOK, &acResp)
		require.False(t, acResp.MDM.EnableRecoveryLockPassword.Value)

		host, _ := createAppleSiliconHost(t)

		// Run cron - should not send any commands
		runRecoveryLockCron(t)

		// Verify host has no recovery lock password status
		rlpStatus := getHostRecoveryLockStatus(host.ID)
		assert.Nil(t, rlpStatus.Status, "status should be nil when feature is disabled")
		assert.False(t, rlpStatus.PasswordAvailable, "password should not be available when feature is disabled")
	})

	// =========================================================================
	// Test 2: MDM on, feature enabled - full lifecycle
	// =========================================================================
	t.Run("MDM on, feature enabled - full lifecycle", func(t *testing.T) {
		// Enable recovery lock password
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})

		// Verify activity was created for enabling recovery lock
		s.lastActivityMatches(fleet.ActivityTypeEnabledRecoveryLockPasswords{}.ActivityName(),
			`{"fleet_id": null, "fleet_name": null}`, 0)

		host, mdmClient := createAppleSiliconHost(t)

		// Initial state: no recovery lock password
		rlpStatus := getHostRecoveryLockStatus(host.ID)
		assert.Nil(t, rlpStatus.Status)

		// Run cron - should send SetRecoveryLock command
		runRecoveryLockCron(t)

		// Host should now be in pending state
		rlpStatus = getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status, "status should be set after cron runs")
		assert.Equal(t, fleet.RecoveryLockStatusPending, *rlpStatus.Status, "status should be pending")

		// Simulate the device acknowledging SetRecoveryLock and then the VerifyRecoveryLock
		// that Fleet issues to confirm the device really took the password.
		setCmd := ackSetThenVerify(t, mdmClient)

		// Host should now be in verified state
		rlpStatus = getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status)
		assert.Equal(t, fleet.RecoveryLockStatusVerified, *rlpStatus.Status, "status should be verified after the verify step")
		assert.True(t, rlpStatus.PasswordAvailable)

		// A host that confirms what it holds rules out every earlier candidate, so the
		// archive settles at one row: the set command that delivered the active password.
		assert.Equal(t, []string{setCmd.CommandUUID}, archivedSetCommandUUIDs(t, host.UUID))

		// Verify activity was created for setting password
		s.lastActivityOfTypeMatches(fleet.ActivityTypeSetHostRecoveryLockPassword{}.ActivityName(),
			fmt.Sprintf(`{"host_id": %d, "host_display_name": %q}`, host.ID, host.DisplayName()), 0)

		// Disable recovery lock password
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
		}, http.StatusOK, &appConfigResponse{})
	})

	// =========================================================================
	// Test 3: MDM command failure - host marked as failed
	// =========================================================================
	t.Run("MDM command failure - host marked as failed", func(t *testing.T) {
		// Enable recovery lock password
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})

		host, mdmClient := createAppleSiliconHost(t)

		// Run cron - should send SetRecoveryLock command
		runRecoveryLockCron(t)

		// Host should be in pending state
		rlpStatus := getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status)
		assert.Equal(t, fleet.RecoveryLockStatusPending, *rlpStatus.Status)

		// This error is transient, so it is retried rather than failed outright. The host is
		// only marked failed once the retry budget is exhausted.
		for attempt := 0; attempt <= maxRecoveryLockRetries; attempt++ {
			if attempt > 0 {
				// A retry clears the status, so the next cron tick re-enqueues the command.
				runRecoveryLockCron(t)
			}
			cmd, err := mdmClient.Idle()
			require.NoError(t, err)
			require.NotNil(t, cmd, "attempt %d should have a command queued", attempt)
			assert.Equal(t, "SetRecoveryLock", cmd.Command.RequestType)

			_, err = mdmClient.Err(cmd.CommandUUID, []mdm.ErrorChain{
				{ErrorCode: 12066, ErrorDomain: "MCMDMErrorDomain", LocalizedDescription: "Recovery lock password could not be set"},
			})
			require.NoError(t, err)
		}

		// Host should now be in failed state
		rlpStatus = getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status)
		assert.Equal(t, fleet.RecoveryLockStatusFailed, *rlpStatus.Status, "status should be failed after error")
		assert.Contains(t, rlpStatus.Detail, "Recovery lock password could not be set")

		// Disable recovery lock password
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
		}, http.StatusOK, &appConfigResponse{})
	})

	// =========================================================================
	// Test 4: Get recovery lock password API
	// =========================================================================
	t.Run("Get recovery lock password API", func(t *testing.T) {
		// Enable recovery lock password
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})

		host, mdmClient := createAppleSiliconHost(t)

		// Run cron and complete the set + verify handshake
		runRecoveryLockCron(t)
		ackSetThenVerify(t, mdmClient)

		// Get recovery lock password via API
		var getPasswordResp getHostRecoveryLockPasswordResponse
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password", host.ID), nil, http.StatusOK, &getPasswordResp)
		require.NotNil(t, getPasswordResp.RecoveryLockPassword)
		assert.NotEmpty(t, getPasswordResp.RecoveryLockPassword.Password)
		assert.NotZero(t, getPasswordResp.RecoveryLockPassword.UpdatedAt)

		// Verify activity was created for viewing password
		s.lastActivityOfTypeMatches(fleet.ActivityTypeReadHostRecoveryLockPassword{}.ActivityName(),
			fmt.Sprintf(`{"host_id": %d, "host_display_name": %q}`, host.ID, host.DisplayName()), 0)

		// Disable recovery lock password
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
		}, http.StatusOK, &appConfigResponse{})
	})

	// =========================================================================
	// Test 5: Rotate password API (enterprise feature - initiates rotation)
	// =========================================================================
	t.Run("Rotate password API initiates rotation", func(t *testing.T) {
		// Enable recovery lock password
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})

		host, mdmClient := createAppleSiliconHost(t)

		// Run cron and complete the set + verify handshake to get to verified state
		runRecoveryLockCron(t)
		ackSetThenVerify(t, mdmClient)

		// Get the current password
		var getPasswordResp getHostRecoveryLockPasswordResponse
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password", host.ID), nil, http.StatusOK, &getPasswordResp)
		require.NotNil(t, getPasswordResp.RecoveryLockPassword)
		require.NotNil(t, getPasswordResp.RecoveryLockPassword.Password)
		// Copy the value: unmarshalling the next response reuses this pointer.
		originalPassword := *getPasswordResp.RecoveryLockPassword.Password

		// Initiate rotation
		var rotateResp rotateRecoveryLockPasswordResponse
		s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password/rotate", host.ID), nil, http.StatusOK, &rotateResp)

		// While the rotation is in flight the prior password is still the one on the device.
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password", host.ID), nil, http.StatusOK, &getPasswordResp)
		require.NotNil(t, getPasswordResp.RecoveryLockPassword)
		require.NotNil(t, getPasswordResp.RecoveryLockPassword.Password)
		assert.Equal(t, originalPassword, *getPasswordResp.RecoveryLockPassword.Password)

		// The rotation is delivered and verified the same way an initial set is
		ackSetThenVerify(t, mdmClient)

		// Password should now be different (rotated)
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password", host.ID), nil, http.StatusOK, &getPasswordResp)
		require.NotNil(t, getPasswordResp.RecoveryLockPassword)
		assert.NotEqual(t, originalPassword, *getPasswordResp.RecoveryLockPassword.Password, "password should be different after rotation")

		// Verify activity was created for user-triggered rotation
		s.lastActivityOfTypeMatches(fleet.ActivityTypeRotatedHostRecoveryLockPassword{}.ActivityName(),
			fmt.Sprintf(`{"host_id": %d, "host_display_name": %q}`, host.ID, host.DisplayName()), 0)
		// The rotation was logged when it was enqueued, not again as a set.
		assert.Equal(t, 1, s.countHostActivitiesOfType(host.ID, fleet.ActivityTypeSetHostRecoveryLockPassword{}.ActivityName()))

		// Disable recovery lock password
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
		}, http.StatusOK, &appConfigResponse{})
	})

	t.Run("Rotate password API when the APNs push fails", func(t *testing.T) {
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})
		t.Cleanup(func() {
			s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
				"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
			}, http.StatusOK, &appConfigResponse{})
		})

		host, mdmClient := createAppleSiliconHost(t)
		runRecoveryLockCron(t)
		ackSetThenVerify(t, mdmClient)

		origPush := s.pushProvider.PushFunc
		t.Cleanup(func() { s.pushProvider.PushFunc = origPush })
		pushFailures := []struct {
			name string
			push func(context.Context, []*mdm.Push) (map[string]*push.Response, error)
		}{
			{"rejected by APNs", func(_ context.Context, pushes []*mdm.Push) (map[string]*push.Response, error) {
				return map[string]*push.Response{pushes[0].Token.String(): {Err: errors.New("BadDeviceToken")}}, nil
			}},
			{"push provider error", func(context.Context, []*mdm.Push) (map[string]*push.Response, error) {
				return nil, errors.New("push provider unavailable")
			}},
		}
		rotatedName := fleet.ActivityTypeRotatedHostRecoveryLockPassword{}.ActivityName()
		for i, pf := range pushFailures {
			var getPasswordResp getHostRecoveryLockPasswordResponse
			s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password", host.ID), nil, http.StatusOK, &getPasswordResp)
			require.NotNil(t, getPasswordResp.RecoveryLockPassword)
			require.NotNil(t, getPasswordResp.RecoveryLockPassword.Password)
			previousPassword := *getPasswordResp.RecoveryLockPassword.Password

			s.pushProvider.PushFunc = pf.push
			s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password/rotate", host.ID), nil, http.StatusOK,
				&rotateRecoveryLockPasswordResponse{})
			s.pushProvider.PushFunc = origPush
			require.Equal(t, i+1, s.countHostActivitiesOfType(host.ID, rotatedName), pf.name)

			// The command was queued, so the device still gets it at its next check-in.
			ackSetThenVerify(t, mdmClient)
			s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password", host.ID), nil, http.StatusOK, &getPasswordResp)
			require.NotNil(t, getPasswordResp.RecoveryLockPassword)
			require.NotEqual(t, previousPassword, *getPasswordResp.RecoveryLockPassword.Password, pf.name)
		}
	})

	// =========================================================================
	// Test 6: Feature disabled with host in pending state
	// =========================================================================
	t.Run("Feature disabled with host in pending state", func(t *testing.T) {
		// Enable recovery lock password
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})

		host, mdmClient := createAppleSiliconHost(t)

		// Run cron - host goes to pending state
		runRecoveryLockCron(t)

		rlpStatus := getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status)
		assert.Equal(t, fleet.RecoveryLockStatusPending, *rlpStatus.Status)

		// Disable the feature while host is in pending state
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
		}, http.StatusOK, &appConfigResponse{})

		// Run cron again - hosts in pending state are NOT claimed for clear
		// (they haven't received the SetRecoveryLock command yet)
		runRecoveryLockCron(t)

		// Host should still be in pending state
		rlpStatus = getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status)
		assert.Equal(t, fleet.RecoveryLockStatusPending, *rlpStatus.Status)

		// Now simulate the device completing the set + verify handshake
		ackSetThenVerify(t, mdmClient)

		// Host is now verified
		rlpStatus = getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status)
		assert.Equal(t, fleet.RecoveryLockStatusVerified, *rlpStatus.Status)

		// Run cron again - now the verified host should be claimed for clear
		runRecoveryLockCron(t)

		// Host should be in removing_enforcement state
		rlpStatus = getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status)
		assert.Equal(t, fleet.RecoveryLockStatusRemovingEnforcement, *rlpStatus.Status)
	})

	// =========================================================================
	// Test 7: Feature disabled with host in verified state
	// =========================================================================
	t.Run("Feature disabled with host in verified state", func(t *testing.T) {
		// Enable recovery lock password
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})

		host, mdmClient := createAppleSiliconHost(t)

		// Run cron and complete the set + verify handshake to get to verified state
		runRecoveryLockCron(t)
		ackSetThenVerify(t, mdmClient)

		rlpStatus := getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status)
		assert.Equal(t, fleet.RecoveryLockStatusVerified, *rlpStatus.Status)

		// Disable the feature
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
		}, http.StatusOK, &appConfigResponse{})

		// Run cron - should claim host for clear
		runRecoveryLockCron(t)

		// Host should be in removing_enforcement state
		rlpStatus = getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status)
		assert.Equal(t, fleet.RecoveryLockStatusRemovingEnforcement, *rlpStatus.Status)

		// The clear is delivered as a SetRecoveryLock with an empty new password, and is
		// confirmed by its own VerifyRecoveryLock before the row is dropped.
		ackSetThenVerify(t, mdmClient)

		// Host should no longer have a recovery lock password record
		rlpStatus = getHostRecoveryLockStatus(host.ID)
		assert.Nil(t, rlpStatus.Status)
		assert.False(t, rlpStatus.PasswordAvailable)
	})

	// =========================================================================
	// Test 8: Feature re-enabled with host in removing_enforcement state
	// =========================================================================
	t.Run("Feature re-enabled with host in removing_enforcement state", func(t *testing.T) {
		// Enable recovery lock password
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})

		host, mdmClient := createAppleSiliconHost(t)

		// Run cron and complete the set + verify handshake to get to verified state
		runRecoveryLockCron(t)
		ackSetThenVerify(t, mdmClient)

		// Disable feature to trigger clear
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
		}, http.StatusOK, &appConfigResponse{})
		runRecoveryLockCron(t)

		// Verify host is in removing_enforcement state
		rlpStatus := getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status)
		assert.Equal(t, fleet.RecoveryLockStatusRemovingEnforcement, *rlpStatus.Status)

		// Re-enable feature before device acknowledges clear command
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})

		// Run cron - should restore host to verified state
		runRecoveryLockCron(t)

		// Host should be back to verified state (restored)
		rlpStatus = getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status)
		assert.Equal(t, fleet.RecoveryLockStatusVerified, *rlpStatus.Status, "host should be restored to verified when feature is re-enabled")

		// Disable recovery lock password for cleanup
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
		}, http.StatusOK, &appConfigResponse{})
	})

	// =========================================================================
	// Test 9: Non-Apple Silicon host should not get recovery lock
	// =========================================================================
	t.Run("Non-Apple Silicon host should not get recovery lock", func(t *testing.T) {
		// Enable recovery lock password
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})

		// Create Intel Mac host (NOT Apple Silicon)
		host, _ := createHostThenEnrollMDM(s.ds, s.server.URL, t)
		host.CPUType = "x86_64" // Intel, not ARM
		err := s.ds.UpdateHost(t.Context(), host)
		require.NoError(t, err)

		// Run cron - should not send commands for Intel host
		runRecoveryLockCron(t)

		// Intel host should not have recovery lock password
		rlpStatus := getHostRecoveryLockStatus(host.ID)
		assert.Nil(t, rlpStatus.Status, "Intel Mac should not get recovery lock")

		// Disable recovery lock password
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
		}, http.StatusOK, &appConfigResponse{})
	})

	// =========================================================================
	// Test 10: Team-specific recovery lock password
	// =========================================================================
	t.Run("Team-specific recovery lock password", func(t *testing.T) {
		// Ensure global recovery lock is disabled
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
		}, http.StatusOK, &appConfigResponse{})

		// Create a team with recovery lock enabled
		teamName := "RecoveryLockTeam-" + uuid.NewString()[:8]
		var createTeamResp teamResponse
		s.DoJSON("POST", "/api/latest/fleet/fleets", &fleet.Team{Name: teamName}, http.StatusOK, &createTeamResp)
		team := createTeamResp.Team

		// Enable recovery lock for the team
		var modTeamResp teamResponse
		s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d", team.ID), fleet.TeamPayload{
			MDM: &fleet.TeamPayloadMDM{
				EnableRecoveryLockPassword: optjson.SetBool(true),
			},
		}, http.StatusOK, &modTeamResp)
		require.True(t, modTeamResp.Team.Config.MDM.EnableRecoveryLockPassword)

		// Verify activity was created
		s.lastActivityOfTypeMatches(fleet.ActivityTypeEnabledRecoveryLockPasswords{}.ActivityName(),
			fmt.Sprintf(`{"fleet_id": %d, "fleet_name": %q}`, team.ID, teamName), 0)

		// Create host and add to team
		host, mdmClient := createAppleSiliconHost(t)
		err := s.ds.AddHostsToTeam(t.Context(), fleet.NewAddHostsToTeamParams(&team.ID, []uint{host.ID}))
		require.NoError(t, err)

		// Run cron - should send SetRecoveryLock for team host
		runRecoveryLockCron(t)

		// Host should be in pending state
		rlpStatus := getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status)
		assert.Equal(t, fleet.RecoveryLockStatusPending, *rlpStatus.Status)

		// Complete the set + verify handshake
		ackSetThenVerify(t, mdmClient)

		// Verify host is verified
		rlpStatus = getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status)
		assert.Equal(t, fleet.RecoveryLockStatusVerified, *rlpStatus.Status)

		// Create another host NOT in team - should not get recovery lock
		host2, _ := createAppleSiliconHost(t)
		runRecoveryLockCron(t)
		rlpStatus2 := getHostRecoveryLockStatus(host2.ID)
		assert.Nil(t, rlpStatus2.Status, "host not in team should not get recovery lock")

		// Disable team recovery lock
		s.DoJSON("PATCH", fmt.Sprintf("/api/latest/fleet/fleets/%d", team.ID), fleet.TeamPayload{
			MDM: &fleet.TeamPayloadMDM{
				EnableRecoveryLockPassword: optjson.SetBool(false),
			},
		}, http.StatusOK, &modTeamResp)
	})

	// =========================================================================
	// Test 11: Failed host state persists error message
	// =========================================================================
	t.Run("Failed host state persists error message", func(t *testing.T) {
		// Enable recovery lock password
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})

		host, mdmClient := createAppleSiliconHost(t)

		runRecoveryLockCron(t)

		// This error is transient, so it is retried; the message is only persisted as a
		// terminal failure once the retry budget is spent.
		errorMsg := "DeviceAlreadyHasPIN"
		for attempt := 0; attempt <= maxRecoveryLockRetries; attempt++ {
			if attempt > 0 {
				runRecoveryLockCron(t)
			}
			cmd, err := mdmClient.Idle()
			require.NoError(t, err)
			require.NotNil(t, cmd, "attempt %d should have a command queued", attempt)

			_, err = mdmClient.Err(cmd.CommandUUID, []mdm.ErrorChain{
				{ErrorCode: 12066, ErrorDomain: "MCMDMErrorDomain", LocalizedDescription: errorMsg},
			})
			require.NoError(t, err)
		}

		// Verify error message is captured in detail
		rlpStatus := getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status)
		assert.Equal(t, fleet.RecoveryLockStatusFailed, *rlpStatus.Status)
		assert.Contains(t, rlpStatus.Detail, errorMsg)

		// Disable recovery lock password
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
		}, http.StatusOK, &appConfigResponse{})
	})

	// =========================================================================
	// Test 12: Get recovery lock password for non-Apple-Silicon host returns error
	// =========================================================================
	t.Run("Get recovery lock password for non-Apple-Silicon host returns error", func(t *testing.T) {
		// Enable recovery lock password
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})

		// Create Intel Mac host
		host, _ := createHostThenEnrollMDM(s.ds, s.server.URL, t)
		host.CPUType = "x86_64"
		err := s.ds.UpdateHost(t.Context(), host)
		require.NoError(t, err)

		// Try to get recovery lock password for Intel host - should fail with validation error
		res := s.DoRaw("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password", host.ID), nil, http.StatusUnprocessableEntity)
		errMsg := extractServerErrorText(res.Body)
		assert.Contains(t, errMsg, "Apple Silicon")

		// Disable recovery lock password
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
		}, http.StatusOK, &appConfigResponse{})
	})

	// =========================================================================
	// Test 13: Multiple hosts in batch
	// =========================================================================
	t.Run("Multiple hosts processed in batch", func(t *testing.T) {
		// Enable recovery lock password
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})

		// Create multiple hosts
		var hosts []*fleet.Host
		var mdmClients []*mdmtest.TestAppleMDMClient
		for range 3 {
			h, c := createAppleSiliconHost(t)
			hosts = append(hosts, h)
			mdmClients = append(mdmClients, c)
		}

		// Run cron - all hosts should be in pending state
		runRecoveryLockCron(t)

		for _, h := range hosts {
			rlpStatus := getHostRecoveryLockStatus(h.ID)
			require.NotNil(t, rlpStatus.Status, "host %d should have status", h.ID)
			assert.Equal(t, fleet.RecoveryLockStatusPending, *rlpStatus.Status)
		}

		// Complete the set + verify handshake for all hosts
		for _, c := range mdmClients {
			ackSetThenVerify(t, c)
		}

		// All hosts should be verified
		for _, h := range hosts {
			rlpStatus := getHostRecoveryLockStatus(h.ID)
			require.NotNil(t, rlpStatus.Status)
			assert.Equal(t, fleet.RecoveryLockStatusVerified, *rlpStatus.Status)
		}

		// Disable recovery lock password
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
		}, http.StatusOK, &appConfigResponse{})
	})

	// =========================================================================
	// Test 11: Viewing password sets auto_rotate_at
	// =========================================================================
	t.Run("Viewing password sets auto_rotate_at", func(t *testing.T) {
		// Enable recovery lock password
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})

		host, mdmClient := createAppleSiliconHost(t)

		// Run cron and complete the set + verify handshake to get to verified state
		runRecoveryLockCron(t)
		ackSetThenVerify(t, mdmClient)

		// View the password
		var getPasswordResp getHostRecoveryLockPasswordResponse
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password", host.ID), nil, http.StatusOK, &getPasswordResp)
		require.NotNil(t, getPasswordResp.RecoveryLockPassword)
		assert.NotEmpty(t, getPasswordResp.RecoveryLockPassword.Password)

		// auto_rotate_at should be set (approximately 1 hour from now)
		require.NotNil(t, getPasswordResp.RecoveryLockPassword.AutoRotateAt, "auto_rotate_at should be set after viewing password")
		expectedRotateAt := time.Now().Add(1 * time.Hour)
		assert.WithinDuration(t, expectedRotateAt, *getPasswordResp.RecoveryLockPassword.AutoRotateAt, 2*time.Minute)

		// Disable recovery lock password
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
		}, http.StatusOK, &appConfigResponse{})
	})

	// =========================================================================
	// Test 12: Auto-rotation triggers after password is viewed
	// =========================================================================
	t.Run("Auto-rotation triggers after password is viewed", func(t *testing.T) {
		// Enable recovery lock password
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})

		host, mdmClient := createAppleSiliconHost(t)

		// Run cron and complete the set + verify handshake to get to verified state
		runRecoveryLockCron(t)
		ackSetThenVerify(t, mdmClient)

		// Get the original password
		var getPasswordResp getHostRecoveryLockPasswordResponse
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password", host.ID), nil, http.StatusOK, &getPasswordResp)
		require.NotNil(t, getPasswordResp.RecoveryLockPassword)
		require.NotNil(t, getPasswordResp.RecoveryLockPassword.Password)
		// Copy the value: unmarshalling the next response reuses this pointer.
		originalPassword := *getPasswordResp.RecoveryLockPassword.Password

		// Manually set auto_rotate_at to the past to trigger auto-rotation
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(t.Context(),
				`UPDATE host_recovery_key_passwords SET auto_rotate_at = ? WHERE host_uuid = ?`,
				time.Now().Add(-1*time.Hour), host.UUID)
			return err
		})

		// Run the cron job - should trigger auto-rotation
		runRecoveryLockCron(t)

		// The rotation is delivered as a SetRecoveryLock and confirmed by its own
		// VerifyRecoveryLock, exactly like an initial set.
		ackSetThenVerify(t, mdmClient)

		// Password should now be different (rotated)
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password", host.ID), nil, http.StatusOK, &getPasswordResp)
		require.NotNil(t, getPasswordResp.RecoveryLockPassword)
		assert.NotEqual(t, originalPassword, *getPasswordResp.RecoveryLockPassword.Password, "password should be different after auto-rotation")

		// auto_rotate_at should be set again (viewing the password schedules another rotation)
		require.NotNil(t, getPasswordResp.RecoveryLockPassword.AutoRotateAt, "auto_rotate_at should be set after viewing rotated password")
		expectedRotateAt := time.Now().Add(1 * time.Hour)
		assert.WithinDuration(t, expectedRotateAt, *getPasswordResp.RecoveryLockPassword.AutoRotateAt, 2*time.Minute)

		// Verify auto-rotation activity was created (Fleet-initiated, uses same activity type as manual rotation)
		s.lastActivityOfTypeMatches(fleet.ActivityTypeRotatedHostRecoveryLockPassword{}.ActivityName(),
			fmt.Sprintf(`{"host_id": %d, "host_display_name": %q}`, host.ID, host.DisplayName()), 0)
		assert.Equal(t, 1, s.countHostActivitiesOfType(host.ID, fleet.ActivityTypeSetHostRecoveryLockPassword{}.ActivityName()))

		// Disable recovery lock password
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
		}, http.StatusOK, &appConfigResponse{})
	})

	// =========================================================================
	// Test: MDM re-enrollment invalidates the stored recovery lock password
	// =========================================================================
	setActivity := fleet.ActivityTypeSetHostRecoveryLockPassword{}.ActivityName()

	t.Run("a rotation retried after a transient error isn't logged as a set", func(t *testing.T) {
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})

		host, mdmClient := createAppleSiliconHost(t)
		runRecoveryLockCron(t)
		ackSetThenVerify(t, mdmClient)
		require.Equal(t, 1, s.countHostActivitiesOfType(host.ID, setActivity))

		s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password/rotate", host.ID), nil, http.StatusOK, &rotateRecoveryLockPasswordResponse{})
		rotateCmd, err := mdmClient.Idle()
		require.NoError(t, err)
		require.NotNil(t, rotateCmd)
		require.Equal(t, "SetRecoveryLock", rotateCmd.Command.RequestType)
		_, err = mdmClient.Err(rotateCmd.CommandUUID, []mdm.ErrorChain{{ErrorCode: 12345, ErrorDomain: "TestDomain", USEnglishDescription: "transient"}})
		require.NoError(t, err)

		// The cron resends the rotation, and the device takes it this time.
		runRecoveryLockCron(t)
		ackSetThenVerify(t, mdmClient)

		assert.Equal(t, 1, s.countHostActivitiesOfType(host.ID, setActivity))

		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
		}, http.StatusOK, &appConfigResponse{})
	})

	t.Run("a deferred verify isn't logged until the device confirms", func(t *testing.T) {
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})

		host, mdmClient := createAppleSiliconHost(t)
		runRecoveryLockCron(t)
		setCmd, err := mdmClient.Idle()
		require.NoError(t, err)
		require.NotNil(t, setCmd)
		verifyCmd, err := mdmClient.Acknowledge(setCmd.CommandUUID)
		require.NoError(t, err)
		if verifyCmd == nil {
			verifyCmd, err = mdmClient.Idle()
			require.NoError(t, err)
		}
		require.NotNil(t, verifyCmd)
		require.Equal(t, "VerifyRecoveryLock", verifyCmd.Command.RequestType)

		_, err = mdmClient.NotNow(verifyCmd.CommandUUID)
		require.NoError(t, err)
		assert.Zero(t, s.countHostActivitiesOfType(host.ID, setActivity))

		_, err = mdmClient.AcknowledgeVerifyRecoveryLock(verifyCmd.CommandUUID, true)
		require.NoError(t, err)
		assert.Equal(t, 1, s.countHostActivitiesOfType(host.ID, setActivity))

		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
		}, http.StatusOK, &appConfigResponse{})
	})

	t.Run("re-enrollment soft-deletes stored password and cron re-SETs", func(t *testing.T) {
		// Enable recovery lock password.
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})

		host, mdmClient := createAppleSiliconHost(t)

		// Run cron → pending, then complete the set + verify handshake → verified.
		runRecoveryLockCron(t)
		originalCmdUUID := ackSetThenVerify(t, mdmClient).CommandUUID
		require.Equal(t, 1, s.countHostActivitiesOfType(host.ID, fleet.ActivityTypeSetHostRecoveryLockPassword{}.ActivityName()))

		// Host detail API reports verified.
		rlpStatus := getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status)
		assert.Equal(t, fleet.RecoveryLockStatusVerified, *rlpStatus.Status)
		assert.True(t, rlpStatus.PasswordAvailable)

		// Capture the original password so we can assert it changes after re-SET.
		var getPasswordResp getHostRecoveryLockPasswordResponse
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password", host.ID), nil, http.StatusOK, &getPasswordResp)
		require.NotNil(t, getPasswordResp.RecoveryLockPassword)
		require.NotNil(t, getPasswordResp.RecoveryLockPassword.Password)
		// Copy the value: unmarshalling the next response reuses this pointer.
		originalPassword := *getPasswordResp.RecoveryLockPassword.Password
		require.NotEmpty(t, originalPassword)

		// Simulate device re-enrollment (MDM profile was removed, device re-enrolls).
		// macOS clears the recovery lock password on MDM profile renewal or wipe.
		require.NoError(t, mdmClient.Reenroll())

		// Host detail API should now report no recovery lock state — same as a fresh host.
		rlpStatus = getHostRecoveryLockStatus(host.ID)
		assert.Nil(t, rlpStatus.Status, "status must be absent after re-enrollment; row was soft-deleted")
		assert.False(t, rlpStatus.PasswordAvailable, "stored password must not be viewable after re-enrollment")
		s.Do("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password", host.ID), nil, http.StatusNotFound)

		// Run cron again: it must see the host as eligible and enqueue a fresh SetRecoveryLock.
		runRecoveryLockCron(t)

		rlpStatus = getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status, "cron must re-enqueue SetRecoveryLock after re-enrollment")
		assert.Equal(t, fleet.RecoveryLockStatusPending, *rlpStatus.Status)
		assert.False(t, rlpStatus.PasswordAvailable, "password should only be available when verified")

		// Ack the re-enrollment's fresh command.
		freshCmd := ackSetThenVerify(t, mdmClient)
		assert.NotEqual(t, originalCmdUUID, freshCmd.CommandUUID, "re-enrollment must enqueue a new command, not replay the old one")

		// Verified again, with a different password than before the re-enrollment.
		rlpStatus = getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status)
		assert.Equal(t, fleet.RecoveryLockStatusVerified, *rlpStatus.Status)
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password", host.ID), nil, http.StatusOK, &getPasswordResp)
		require.NotNil(t, getPasswordResp.RecoveryLockPassword)
		assert.NotEmpty(t, getPasswordResp.RecoveryLockPassword.Password)
		assert.NotEqual(t, originalPassword, *getPasswordResp.RecoveryLockPassword.Password,
			"a new password must be generated after re-enrollment; the original is no longer on the device")
		// Not a rotation, so nothing logged it when it was enqueued.
		assert.Equal(t, 2, s.countHostActivitiesOfType(host.ID, fleet.ActivityTypeSetHostRecoveryLockPassword{}.ActivityName()))

		// Disable recovery lock password.
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
		}, http.StatusOK, &appConfigResponse{})
	})

	t.Run("rotation deferred across a SCEP renewal is still delivered", func(t *testing.T) {
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})
		t.Cleanup(func() {
			s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
				"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
			}, http.StatusOK, &appConfigResponse{})
		})

		host, mdmClient := createAppleSiliconHost(t)
		runRecoveryLockCron(t)
		ackSetThenVerify(t, mdmClient)

		var getPasswordResp getHostRecoveryLockPasswordResponse
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password", host.ID), nil, http.StatusOK, &getPasswordResp)
		require.NotNil(t, getPasswordResp.RecoveryLockPassword.Password)
		originalPassword := *getPasswordResp.RecoveryLockPassword.Password

		s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password/rotate", host.ID), nil, http.StatusOK, &rotateRecoveryLockPasswordResponse{})

		// The Mac is asleep, so it defers the rotation.
		cmd, err := mdmClient.Idle()
		require.NoError(t, err)
		require.NotNil(t, cmd)
		require.Equal(t, "SetRecoveryLock", cmd.Command.RequestType)
		deferredCmdUUID := cmd.CommandUUID
		cmd, err = mdmClient.NotNow(deferredCmdUUID)
		require.NoError(t, err)
		require.Nil(t, cmd)

		// On wake the Mac defers the rotation again and installs a SCEP renewal.
		setCmd := renewSCEP(t, host, mdmClient)
		require.NotNil(t, setCmd, "the renewal must not drop the deferred rotation")
		require.Equal(t, "SetRecoveryLock", setCmd.Command.RequestType)
		require.Equal(t, deferredCmdUUID, setCmd.CommandUUID)
		// The rotation is from the password the Mac still holds.
		var setPayload struct {
			Command struct{ CurrentPassword, NewPassword string }
		}
		require.NoError(t, plist.Unmarshal(setCmd.Raw, &setPayload))
		assert.Equal(t, originalPassword, setPayload.Command.CurrentPassword)
		require.NotEmpty(t, setPayload.Command.NewPassword)
		verifyCmd, err := mdmClient.Acknowledge(setCmd.CommandUUID)
		require.NoError(t, err)
		if verifyCmd == nil {
			verifyCmd, err = mdmClient.Idle()
			require.NoError(t, err)
		}
		require.NotNil(t, verifyCmd)
		require.Equal(t, "VerifyRecoveryLock", verifyCmd.Command.RequestType)
		var verifyPayload struct {
			Command struct{ Password string }
		}
		require.NoError(t, plist.Unmarshal(verifyCmd.Raw, &verifyPayload))
		assert.Equal(t, setPayload.Command.NewPassword, verifyPayload.Command.Password)
		_, err = mdmClient.AcknowledgeVerifyRecoveryLock(verifyCmd.CommandUUID, true)
		require.NoError(t, err)

		rlpStatus := getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status)
		assert.Equal(t, fleet.RecoveryLockStatusVerified, *rlpStatus.Status)
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password", host.ID), nil, http.StatusOK, &getPasswordResp)
		require.NotNil(t, getPasswordResp.RecoveryLockPassword.Password)
		assert.Equal(t, setPayload.Command.NewPassword, *getPasswordResp.RecoveryLockPassword.Password)

		// The host can be rotated again.
		s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password/rotate", host.ID), nil, http.StatusOK, &rotateRecoveryLockPasswordResponse{})
	})

	// =========================================================================
	// Test: the case the archive exists for. The device acknowledged the set, so it is
	// holding the new password, but Fleet never got a verify through — the row ends up
	// failed with the *old* password still active. Without the archive the password now
	// on the device would be unrecoverable.
	// =========================================================================
	t.Run("a password the device may hold survives a failed verify in the archive", func(t *testing.T) {
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})

		host, mdmClient := createAppleSiliconHost(t)

		runRecoveryLockCron(t)
		setCmd, err := mdmClient.Idle()
		require.NoError(t, err)
		require.NotNil(t, setCmd)
		require.Equal(t, "SetRecoveryLock", setCmd.Command.RequestType)

		// The device took the password. Every verify Fleet sends to confirm it fails
		// transiently, until the retry budget runs out.
		cmd, err := mdmClient.Acknowledge(setCmd.CommandUUID)
		require.NoError(t, err)
		for attempt := 0; attempt <= maxRecoveryLockRetries+1; attempt++ {
			if cmd == nil {
				cmd, err = mdmClient.Idle()
				require.NoError(t, err)
			}
			if cmd == nil {
				break
			}
			require.Equal(t, "VerifyRecoveryLock", cmd.Command.RequestType)
			cmd, err = mdmClient.Err(cmd.CommandUUID, []mdm.ErrorChain{
				{ErrorCode: 12345, ErrorDomain: "SomeTransientError", LocalizedDescription: "Temporary failure"},
			})
			require.NoError(t, err)
		}

		rlpStatus := getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status)
		require.Equal(t, fleet.RecoveryLockStatusFailed, *rlpStatus.Status)

		// Fleet never confirmed it, so it never became the active password and the host
		// detail API has nothing to offer — but the device is most likely locked with it,
		// and the archive is the only place it still exists.
		assert.False(t, rlpStatus.PasswordAvailable)
		assert.Equal(t, []string{setCmd.CommandUUID}, archivedSetCommandUUIDs(t, host.UUID),
			"a password the device acknowledged must stay recoverable after the verify fails")

		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
		}, http.StatusOK, &appConfigResponse{})
	})

	// =========================================================================
	// Test: a device acknowledges VerifyRecoveryLock even when the password did not
	// match, and reports the verdict in PasswordVerified. An acknowledgment on its own
	// must not be read as a successful verification.
	// =========================================================================
	t.Run("verify acknowledged with PasswordVerified false fails the host", func(t *testing.T) {
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})

		host, mdmClient := createAppleSiliconHost(t)

		runRecoveryLockCron(t)
		setCmd, err := mdmClient.Idle()
		require.NoError(t, err)
		require.NotNil(t, setCmd)
		require.Equal(t, "SetRecoveryLock", setCmd.Command.RequestType)

		verifyCmd, err := mdmClient.Acknowledge(setCmd.CommandUUID)
		require.NoError(t, err)
		if verifyCmd == nil {
			verifyCmd, err = mdmClient.Idle()
			require.NoError(t, err)
		}
		require.NotNil(t, verifyCmd)
		require.Equal(t, "VerifyRecoveryLock", verifyCmd.Command.RequestType)

		// Acknowledged, but the device says the password isn't the one it holds.
		nextCmd, err := mdmClient.AcknowledgeVerifyRecoveryLock(verifyCmd.CommandUUID, false)
		require.NoError(t, err)
		assert.Nil(t, nextCmd, "a device that answered no must not be asked the same thing again")

		rlpStatus := getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status)
		assert.Equal(t, fleet.RecoveryLockStatusFailed, *rlpStatus.Status,
			"an acknowledgment carrying PasswordVerified=false must not verify the host")
		assert.Contains(t, rlpStatus.Detail, "does not match")
		assert.False(t, rlpStatus.PasswordAvailable)

		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
		}, http.StatusOK, &appConfigResponse{})
	})

	// =========================================================================
	// Test: re-enrollment soft-deletes the row but keeps the last known password.
	// If the device did NOT actually drop its lock, the fresh SetRecoveryLock is
	// rejected with a password mismatch (MDMClientError 70). Rather than failing
	// outright, Fleet verifies the password it still has on file.
	// =========================================================================

	// Drives the fallback: re-enroll a verified host, let the cron re-SET, and have the
	// device reject that set with a password mismatch. Returns the last known password
	// (the one stored before re-enrollment) and the VerifyRecoveryLock command Fleet
	// issued in response.
	mismatchAfterReenroll := func(t *testing.T, host *fleet.Host, mdmClient *mdmtest.TestAppleMDMClient) (string, *mdm.Command) {
		t.Helper()

		// Get to verified first so Fleet has a known-good password on file.
		runRecoveryLockCron(t)
		ackSetThenVerify(t, mdmClient)

		var getPasswordResp getHostRecoveryLockPasswordResponse
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password", host.ID), nil, http.StatusOK, &getPasswordResp)
		require.NotNil(t, getPasswordResp.RecoveryLockPassword)
		require.NotNil(t, getPasswordResp.RecoveryLockPassword.Password)
		// Copy the value: unmarshalling the next response reuses this pointer.
		knownPassword := *getPasswordResp.RecoveryLockPassword.Password
		require.NotEmpty(t, knownPassword)

		// Re-enrollment soft-deletes the row. The stored password survives the delete,
		// which is what makes the fallback below possible.
		require.NoError(t, mdmClient.Reenroll())

		// The cron treats the host as fresh and enqueues a SetRecoveryLock carrying only
		// a NewPassword — no CurrentPassword, since Fleet assumes the lock is gone.
		runRecoveryLockCron(t)
		setCmd, err := mdmClient.Idle()
		require.NoError(t, err)
		require.NotNil(t, setCmd)
		require.Equal(t, "SetRecoveryLock", setCmd.Command.RequestType)

		// The device still holds the pre-re-enrollment lock, so it rejects the set.
		verifyCmd, err := mdmClient.Err(setCmd.CommandUUID, []mdm.ErrorChain{
			{ErrorCode: 70, ErrorDomain: "MDMClientError", LocalizedDescription: "Existing recovery lock password not provided"},
		})
		require.NoError(t, err)
		if verifyCmd == nil {
			verifyCmd, err = mdmClient.Idle()
			require.NoError(t, err)
		}
		require.NotNil(t, verifyCmd, "a mismatch with a known password on file must enqueue VerifyRecoveryLock")
		require.Equal(t, "VerifyRecoveryLock", verifyCmd.Command.RequestType)
		// The verify must carry the last known password, not the fresh one the device
		// just rejected.
		assert.Contains(t, string(verifyCmd.Raw), knownPassword,
			"verify must be sent with the last known password")

		return knownPassword, verifyCmd
	}

	t.Run("password mismatch after re-enrollment verifies the last known password", func(t *testing.T) {
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})

		host, mdmClient := createAppleSiliconHost(t)
		knownPassword, verifyCmd := mismatchAfterReenroll(t, host, mdmClient)
		setActivities := s.countHostActivitiesOfType(host.ID, fleet.ActivityTypeSetHostRecoveryLockPassword{}.ActivityName())

		// The device confirms it still has that password.
		_, err := mdmClient.AcknowledgeVerifyRecoveryLock(verifyCmd.CommandUUID, true)
		require.NoError(t, err)
		// The password didn't change, so nothing new was set.
		assert.Equal(t, setActivities, s.countHostActivitiesOfType(host.ID, fleet.ActivityTypeSetHostRecoveryLockPassword{}.ActivityName()))

		rlpStatus := getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status)
		assert.Equal(t, fleet.RecoveryLockStatusVerified, *rlpStatus.Status,
			"a verified last known password must not leave the host failed")
		assert.Empty(t, rlpStatus.Detail)
		assert.True(t, rlpStatus.PasswordAvailable)

		// The password the admin can read must be the one the device actually has, not
		// the fresh one it rejected.
		var getPasswordResp getHostRecoveryLockPasswordResponse
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password", host.ID), nil, http.StatusOK, &getPasswordResp)
		require.NotNil(t, getPasswordResp.RecoveryLockPassword)
		require.NotNil(t, getPasswordResp.RecoveryLockPassword.Password)
		assert.Equal(t, knownPassword, *getPasswordResp.RecoveryLockPassword.Password)

		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
		}, http.StatusOK, &appConfigResponse{})
	})

	t.Run("last known password verify deferred across a SCEP renewal is still delivered", func(t *testing.T) {
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})
		t.Cleanup(func() {
			s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
				"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
			}, http.StatusOK, &appConfigResponse{})
		})

		host, mdmClient := createAppleSiliconHost(t)
		knownPassword, verifyCmd := mismatchAfterReenroll(t, host, mdmClient)

		// The Mac defers the verify, then installs a SCEP renewal.
		cmd, err := mdmClient.NotNow(verifyCmd.CommandUUID)
		require.NoError(t, err)
		require.Nil(t, cmd)
		resent := renewSCEP(t, host, mdmClient)
		require.NotNil(t, resent, "the renewal must not drop the deferred verify")
		require.Equal(t, "VerifyRecoveryLock", resent.Command.RequestType)
		require.Equal(t, verifyCmd.CommandUUID, resent.CommandUUID)
		assert.Contains(t, string(resent.Raw), knownPassword, "the verify must carry the last known password")
		_, err = mdmClient.AcknowledgeVerifyRecoveryLock(resent.CommandUUID, true)
		require.NoError(t, err)

		rlpStatus := getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status)
		assert.Equal(t, fleet.RecoveryLockStatusVerified, *rlpStatus.Status, rlpStatus.Detail)
	})

	t.Run("password mismatch after re-enrollment fails when the last known password does not verify", func(t *testing.T) {
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})

		host, mdmClient := createAppleSiliconHost(t)
		_, verifyCmd := mismatchAfterReenroll(t, host, mdmClient)

		// The device rejects the last known password too: whatever lock it holds is one
		// Fleet doesn't know. Nothing left to try, so this is terminal.
		nextCmd, err := mdmClient.Err(verifyCmd.CommandUUID, []mdm.ErrorChain{
			{ErrorCode: 70, ErrorDomain: "MDMClientError", LocalizedDescription: "Recovery lock password not set"},
		})
		require.NoError(t, err)
		assert.Nil(t, nextCmd, "a terminal verify failure must not enqueue another command")

		rlpStatus := getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status)
		assert.Equal(t, fleet.RecoveryLockStatusFailed, *rlpStatus.Status)
		assert.Contains(t, rlpStatus.Detail, "Recovery lock password not set")
		assert.False(t, rlpStatus.PasswordAvailable)

		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
		}, http.StatusOK, &appConfigResponse{})
	})

	// =========================================================================
	// Test: Admin-initiated MDM unenroll soft-deletes the stored recovery lock
	// =========================================================================
	t.Run("admin API unenroll soft-deletes stored recovery lock password", func(t *testing.T) {
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})

		host, mdmClient := createAppleSiliconHost(t)
		runRecoveryLockCron(t)
		ackSetThenVerify(t, mdmClient)

		// Verified before the unenroll.
		rlpStatus := getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status)
		assert.Equal(t, fleet.RecoveryLockStatusVerified, *rlpStatus.Status)

		// DELETE /hosts/:id/mdm → UnenrollMDM → MDMTurnOff.
		s.Do("DELETE", fmt.Sprintf("/api/latest/fleet/hosts/%d/mdm", host.ID), nil, http.StatusNoContent)

		// Host detail API now reports no recovery lock; view-password endpoint 404s.
		rlpStatus = getHostRecoveryLockStatus(host.ID)
		assert.Nil(t, rlpStatus.Status, "status must be absent after admin-initiated unenroll")
		assert.False(t, rlpStatus.PasswordAvailable, "stored password must not be viewable after unenroll")
		s.Do("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password", host.ID), nil, http.StatusNotFound)

		// Direct DB row is soft-deleted.
		var deleted bool
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(t.Context(), q, &deleted,
				`SELECT deleted FROM host_recovery_key_passwords WHERE host_uuid = ?`, host.UUID)
		})
		assert.True(t, deleted, "row must be soft-deleted")

		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
		}, http.StatusOK, &appConfigResponse{})
	})

	// =========================================================================
	// Test: Device-initiated CheckOut soft-deletes the stored recovery lock
	// =========================================================================
	t.Run("device CheckOut soft-deletes stored recovery lock password", func(t *testing.T) {
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})

		host, mdmClient := createAppleSiliconHost(t)
		runRecoveryLockCron(t)
		ackSetThenVerify(t, mdmClient)

		rlpStatus := getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status)
		assert.Equal(t, fleet.RecoveryLockStatusVerified, *rlpStatus.Status)

		// Device sends CheckOut (user removed the MDM profile and the device voluntarily
		// signaled it). nanomdm dispatches to MDMAppleCheckinAndCommandService.CheckOut →
		// mdmLifecycle.Do(HostActionTurnOff) → MDMTurnOff → soft-delete via the helper.
		require.NoError(t, mdmClient.Checkout())

		rlpStatus = getHostRecoveryLockStatus(host.ID)
		assert.Nil(t, rlpStatus.Status, "status must be absent after device CheckOut")
		assert.False(t, rlpStatus.PasswordAvailable)
		s.Do("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password", host.ID), nil, http.StatusNotFound)

		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
		}, http.StatusOK, &appConfigResponse{})
	})

	// =========================================================================
	// Test: manual profile removal (osquery reports enrolled=false) is caught
	// by the recovery-lock cron sweep on its next tick.
	// =========================================================================
	t.Run("cron sweep soft-deletes stored recovery lock password when host reports enrolled=false", func(t *testing.T) {
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})

		host, mdmClient := createAppleSiliconHost(t)
		runRecoveryLockCron(t)
		ackSetThenVerify(t, mdmClient)

		rlpStatus := getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status)
		assert.Equal(t, fleet.RecoveryLockStatusVerified, *rlpStatus.Status)

		// Helper: read the deleted flag directly from host_recovery_key_passwords,
		// bypassing the deleted=0 filter used by the datastore readers. This lets us
		// distinguish "row soft-deleted" from "row hard-deleted" — the cron sweep must
		// only soft-delete.
		readDeleted := func() bool {
			t.Helper()
			var deleted bool
			mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
				return sqlx.GetContext(t.Context(), q, &deleted,
					`SELECT deleted FROM host_recovery_key_passwords WHERE host_uuid = ?`, host.UUID)
			})
			return deleted
		}

		// Simulate the osquery ingest path that detects manual profile removal: the
		// device user removed the MDM profile but no CheckOut fired. osquery reports
		// enrolled=false via SetOrUpdateMDMData. The status is still stale until the
		// recovery-lock cron runs its sweep.
		require.NoError(t, s.ds.SetOrUpdateMDMData(t.Context(), host.ID, false, false, "", false, "", "", fleet.PersonalEnrollmentTypeNone))

		// Pre-cron precondition: the row is live (deleted=0). SetOrUpdateMDMData only
		// flipped host_mdm.enrolled; the stale verified row still exists and the API
		// still returns it. The UI guard (hostIsMdmEnrolled check) hides it on the
		// client side until the next cron tick reconciles the backend.
		assert.False(t, readDeleted(), "precondition: row must still be live before cron sweep")

		// Cron tick runs SoftDeleteRecoveryLockPasswordsForUnenrolledHosts which sweeps
		// any live row whose host_mdm.enrolled=0.
		runRecoveryLockCron(t)

		rlpStatus = getHostRecoveryLockStatus(host.ID)
		assert.Nil(t, rlpStatus.Status, "cron sweep must soft-delete rows for unenrolled hosts")
		assert.False(t, rlpStatus.PasswordAvailable)
		assert.True(t, readDeleted(), "cron sweep must soft-delete the row (deleted=1), not hard-delete it")

		// A second cron tick is idempotent — the rkp.deleted=0 guard excludes the
		// already-swept row.
		runRecoveryLockCron(t)
		rlpStatus = getHostRecoveryLockStatus(host.ID)
		assert.Nil(t, rlpStatus.Status)
		assert.True(t, readDeleted(), "row still soft-deleted after a second cron tick")

		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
		}, http.StatusOK, &appConfigResponse{})
	})

	t.Run("a command whose host secret can't be expanded doesn't block the queue", func(t *testing.T) {
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})

		host, mdmClient := createAppleSiliconHost(t)
		runRecoveryLockCron(t)
		var setCmd string
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(t.Context(), q, &setCmd,
				`SELECT pending_set_command_uuid FROM host_recovery_key_passwords WHERE host_uuid = ?`, host.UUID)
		})
		require.NotEmpty(t, setCmd)

		// The staged password is gone by the time the device fetches the command.
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(t.Context(),
				`UPDATE host_recovery_key_passwords SET pending_encrypted_password = NULL WHERE host_uuid = ?`, host.UUID)
			return err
		})
		followUp := uuid.NewString()
		require.NoError(t, s.mdmCommander.EnqueueCommand(t.Context(), []string{host.UUID}, fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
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
</plist>`, followUp)))

		var delivered []string
		cmd, err := mdmClient.Idle()
		for i := 0; err == nil && i < 10; i++ {
			if cmd != nil {
				delivered = append(delivered, cmd.CommandUUID)
				cmd, err = mdmClient.Acknowledge(cmd.CommandUUID)
			} else {
				cmd, err = mdmClient.Idle()
			}
		}
		require.NoError(t, err)
		require.NotContains(t, delivered, setCmd)
		require.Contains(t, delivered, followUp, "the command behind the failed one is still delivered")

		var status string
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(t.Context(), q, &status,
				`SELECT status FROM nano_command_results WHERE id = ? AND command_uuid = ?`, host.UUID, setCmd)
		})
		require.Equal(t, fleet.MDMAppleStatusError, status)

		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
		}, http.StatusOK, &appConfigResponse{})
	})

	// viewPassword returns a fresh response each call: unmarshalling into a reused one
	// overwrites the previous call's Password pointer.
	viewPassword := func(t *testing.T, hostID uint) *recoveryLockPasswordPayload {
		t.Helper()
		var resp getHostRecoveryLockPasswordResponse
		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password", hostID), nil, http.StatusOK, &resp)
		require.NotNil(t, resp.RecoveryLockPassword)
		status := getHostRecoveryLockStatus(hostID)
		assert.Equal(t, resp.RecoveryLockPassword.Password != nil, status.PasswordAvailable, "host details availability must match the password lookup")
		return resp.RecoveryLockPassword
	}

	dbAutoRotateAt := func(t *testing.T, hostUUID string) *time.Time {
		t.Helper()
		var at *time.Time
		mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(t.Context(), q, &at,
				`SELECT auto_rotate_at FROM host_recovery_key_passwords WHERE host_uuid = ? AND deleted = 0`, hostUUID)
		})
		return at
	}

	// verifiedHostWithPassword returns a host whose recovery lock is verified, and its password.
	verifiedHostWithPassword := func(t *testing.T) (*fleet.Host, *mdmtest.TestAppleMDMClient, string) {
		t.Helper()
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})
		t.Cleanup(func() {
			s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
				"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
			}, http.StatusOK, &appConfigResponse{})
		})

		host, mdmClient := createAppleSiliconHost(t)
		runRecoveryLockCron(t)
		ackSetThenVerify(t, mdmClient)

		pw := viewPassword(t, host.ID)
		require.NotNil(t, pw.Password)
		return host, mdmClient, *pw.Password
	}

	t.Run("pending rotation shows the prior password until the device accepts the new one", func(t *testing.T) {
		host, mdmClient, prior := verifiedHostWithPassword(t)

		s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password/rotate", host.ID), nil, http.StatusOK, &rotateRecoveryLockPasswordResponse{})

		// Pending: SetRecoveryLock queued, not yet delivered.
		pw := viewPassword(t, host.ID)
		require.NotNil(t, pw.Password)
		assert.Equal(t, prior, *pw.Password)

		// Verifying: the device accepted the new password, so it is shown before Fleet confirms it.
		setCmd, err := mdmClient.Idle()
		require.NoError(t, err)
		require.NotNil(t, setCmd)
		require.Equal(t, "SetRecoveryLock", setCmd.Command.RequestType)
		verifyCmd, err := mdmClient.Acknowledge(setCmd.CommandUUID)
		require.NoError(t, err)
		if verifyCmd == nil {
			verifyCmd, err = mdmClient.Idle()
			require.NoError(t, err)
		}
		require.NotNil(t, verifyCmd)
		require.Equal(t, "VerifyRecoveryLock", verifyCmd.Command.RequestType)

		pw = viewPassword(t, host.ID)
		require.NotNil(t, pw.Password)
		accepted := *pw.Password
		assert.NotEqual(t, prior, accepted)

		_, err = mdmClient.AcknowledgeVerifyRecoveryLock(verifyCmd.CommandUUID, true)
		require.NoError(t, err)

		pw = viewPassword(t, host.ID)
		require.NotNil(t, pw.Password)
		assert.Equal(t, accepted, *pw.Password)
	})

	t.Run("initial install shows the pending password once the device accepts the set", func(t *testing.T) {
		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": true},
		}, http.StatusOK, &appConfigResponse{})
		t.Cleanup(func() {
			s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
				"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
			}, http.StatusOK, &appConfigResponse{})
		})

		host, mdmClient := createAppleSiliconHost(t)
		runRecoveryLockCron(t)

		// Not yet accepted by the device: nothing to show.
		assert.Nil(t, viewPassword(t, host.ID).Password)

		setCmd, err := mdmClient.Idle()
		require.NoError(t, err)
		require.NotNil(t, setCmd)
		verifyCmd, err := mdmClient.Acknowledge(setCmd.CommandUUID)
		require.NoError(t, err)
		if verifyCmd == nil {
			verifyCmd, err = mdmClient.Idle()
			require.NoError(t, err)
		}
		require.NotNil(t, verifyCmd)

		pw := viewPassword(t, host.ID)
		require.NotNil(t, pw.Password)
		pending := *pw.Password

		_, err = mdmClient.AcknowledgeVerifyRecoveryLock(verifyCmd.CommandUUID, true)
		require.NoError(t, err)

		pw = viewPassword(t, host.ID)
		require.NotNil(t, pw.Password)
		assert.Equal(t, pending, *pw.Password)
	})

	t.Run("failed rotation keeps showing the prior password", func(t *testing.T) {
		t.Run("device rejects the new password on verify", func(t *testing.T) {
			host, mdmClient, prior := verifiedHostWithPassword(t)

			s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password/rotate", host.ID), nil, http.StatusOK, &rotateRecoveryLockPasswordResponse{})

			setCmd, err := mdmClient.Idle()
			require.NoError(t, err)
			require.NotNil(t, setCmd)
			verifyCmd, err := mdmClient.Acknowledge(setCmd.CommandUUID)
			require.NoError(t, err)
			if verifyCmd == nil {
				verifyCmd, err = mdmClient.Idle()
				require.NoError(t, err)
			}
			require.NotNil(t, verifyCmd)
			_, err = mdmClient.AcknowledgeVerifyRecoveryLock(verifyCmd.CommandUUID, false)
			require.NoError(t, err)

			rlpStatus := getHostRecoveryLockStatus(host.ID)
			require.NotNil(t, rlpStatus.Status)
			require.Equal(t, fleet.RecoveryLockStatusFailed, *rlpStatus.Status)

			pw := viewPassword(t, host.ID)
			require.NotNil(t, pw.Password)
			assert.Equal(t, prior, *pw.Password)
		})

		t.Run("SetRecoveryLock errors until retries are exhausted", func(t *testing.T) {
			host, mdmClient, prior := verifiedHostWithPassword(t)

			s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password/rotate", host.ID), nil, http.StatusOK, &rotateRecoveryLockPasswordResponse{})

			for attempt := 0; attempt <= maxRecoveryLockRetries; attempt++ {
				if attempt > 0 {
					runRecoveryLockCron(t)
				}
				cmd, err := mdmClient.Idle()
				require.NoError(t, err)
				require.NotNil(t, cmd, "attempt %d should have a command queued", attempt)
				require.Equal(t, "SetRecoveryLock", cmd.Command.RequestType)
				_, err = mdmClient.Err(cmd.CommandUUID, []mdm.ErrorChain{
					{ErrorCode: 12066, ErrorDomain: "MCMDMErrorDomain", LocalizedDescription: "DeviceAlreadyHasPIN"},
				})
				require.NoError(t, err)

				pw := viewPassword(t, host.ID)
				require.NotNil(t, pw.Password, "attempt %d", attempt)
				assert.Equal(t, prior, *pw.Password, "attempt %d", attempt)
			}

			rlpStatus := getHostRecoveryLockStatus(host.ID)
			require.NotNil(t, rlpStatus.Status)
			require.Equal(t, fleet.RecoveryLockStatusFailed, *rlpStatus.Status)

			pw := viewPassword(t, host.ID)
			require.NotNil(t, pw.Password)
			assert.Equal(t, prior, *pw.Password)
		})
	})

	t.Run("pending removal shows the current password until the host confirms the clear", func(t *testing.T) {
		host, mdmClient, current := verifiedHostWithPassword(t)

		s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
			"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
		}, http.StatusOK, &appConfigResponse{})
		runRecoveryLockCron(t)

		rlpStatus := getHostRecoveryLockStatus(host.ID)
		require.NotNil(t, rlpStatus.Status)
		require.Equal(t, fleet.RecoveryLockStatusRemovingEnforcement, *rlpStatus.Status)

		pw := viewPassword(t, host.ID)
		require.NotNil(t, pw.Password)
		assert.Equal(t, current, *pw.Password)
		assert.Nil(t, pw.AutoRotateAt, "a password pending removal is never auto-rotated")

		// Device acknowledged the clear, verify still outstanding.
		setCmd, err := mdmClient.Idle()
		require.NoError(t, err)
		require.NotNil(t, setCmd)
		require.Equal(t, "SetRecoveryLock", setCmd.Command.RequestType)
		verifyCmd, err := mdmClient.Acknowledge(setCmd.CommandUUID)
		require.NoError(t, err)
		if verifyCmd == nil {
			verifyCmd, err = mdmClient.Idle()
			require.NoError(t, err)
		}
		require.NotNil(t, verifyCmd)

		pw = viewPassword(t, host.ID)
		require.NotNil(t, pw.Password)
		assert.Equal(t, current, *pw.Password)

		_, err = mdmClient.AcknowledgeVerifyRecoveryLock(verifyCmd.CommandUUID, true)
		require.NoError(t, err)

		s.DoJSON("GET", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password", host.ID), nil, http.StatusNotFound, &getHostRecoveryLockPasswordResponse{})
	})

	t.Run("viewing during a rotation schedules a rotation only for the password shown", func(t *testing.T) {
		// assertNoRotationScheduled views the password and checks nothing got scheduled.
		assertNoRotationScheduled := func(t *testing.T, host *fleet.Host) {
			t.Helper()
			pw := viewPassword(t, host.ID)
			assert.Nil(t, pw.AutoRotateAt)
			assert.Nil(t, dbAutoRotateAt(t, host.UUID))
		}

		// acceptSet delivers and acknowledges the queued SetRecoveryLock, returning the verify that follows.
		acceptSet := func(t *testing.T, mdmClient *mdmtest.TestAppleMDMClient) *mdm.Command {
			t.Helper()
			setCmd, err := mdmClient.Idle()
			require.NoError(t, err)
			require.NotNil(t, setCmd)
			verifyCmd, err := mdmClient.Acknowledge(setCmd.CommandUUID)
			require.NoError(t, err)
			if verifyCmd == nil {
				verifyCmd, err = mdmClient.Idle()
				require.NoError(t, err)
			}
			require.NotNil(t, verifyCmd)
			return verifyCmd
		}

		t.Run("viewing the accepted password schedules its rotation once verified", func(t *testing.T) {
			host, mdmClient, _ := verifiedHostWithPassword(t)

			s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password/rotate", host.ID), nil, http.StatusOK, &rotateRecoveryLockPasswordResponse{})
			// The prior password is about to be replaced, so viewing it schedules nothing.
			assertNoRotationScheduled(t, host)

			verifyCmd := acceptSet(t, mdmClient)
			pw := viewPassword(t, host.ID)
			require.NotNil(t, pw.AutoRotateAt)
			assert.WithinDuration(t, time.Now().Add(time.Hour), *pw.AutoRotateAt, 2*time.Minute)

			// Not due yet, and not verified: the cron leaves it alone.
			runRecoveryLockCron(t)

			_, err := mdmClient.AcknowledgeVerifyRecoveryLock(verifyCmd.CommandUUID, true)
			require.NoError(t, err)
			require.NotNil(t, dbAutoRotateAt(t, host.UUID), "the view during verifying must carry over once it verifies")

			mysqltest.ExecAdhocSQL(t, s.ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(t.Context(),
					`UPDATE host_recovery_key_passwords SET auto_rotate_at = ? WHERE host_uuid = ?`,
					time.Now().Add(-time.Minute), host.UUID)
				return err
			})
			runRecoveryLockCron(t)
			cmd, err := mdmClient.Idle()
			require.NoError(t, err)
			require.NotNil(t, cmd, "the viewed password should be rotated")
			assert.Equal(t, "SetRecoveryLock", cmd.Command.RequestType)
		})

		t.Run("a failed verify drops the rotation scheduled while verifying", func(t *testing.T) {
			host, mdmClient, _ := verifiedHostWithPassword(t)

			s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password/rotate", host.ID), nil, http.StatusOK, &rotateRecoveryLockPasswordResponse{})
			verifyCmd := acceptSet(t, mdmClient)
			require.NotNil(t, viewPassword(t, host.ID).AutoRotateAt)

			_, err := mdmClient.AcknowledgeVerifyRecoveryLock(verifyCmd.CommandUUID, false)
			require.NoError(t, err)

			// Auto-rotation only fires on verified rows, so a kept deadline would be a promise never kept.
			assertNoRotationScheduled(t, host)
		})

		t.Run("rotation awaiting retry after a transient error", func(t *testing.T) {
			host, mdmClient, _ := verifiedHostWithPassword(t)

			s.DoJSON("POST", fmt.Sprintf("/api/latest/fleet/hosts/%d/recovery_lock_password/rotate", host.ID), nil, http.StatusOK, &rotateRecoveryLockPasswordResponse{})

			setCmd, err := mdmClient.Idle()
			require.NoError(t, err)
			require.NotNil(t, setCmd)
			_, err = mdmClient.Err(setCmd.CommandUUID, []mdm.ErrorChain{
				{ErrorCode: 12066, ErrorDomain: "MCMDMErrorDomain", LocalizedDescription: "DeviceAlreadyHasPIN"},
			})
			require.NoError(t, err)

			// The retry state leaves status NULL with the rotation still pending.
			assertNoRotationScheduled(t, host)
		})
	})

	// Final cleanup: ensure recovery lock is disabled
	s.DoJSON("PATCH", "/api/latest/fleet/config", map[string]any{
		"mdm": map[string]any{"macos_recovery_lock_password_enabled": false},
	}, http.StatusOK, &appConfigResponse{})
}
