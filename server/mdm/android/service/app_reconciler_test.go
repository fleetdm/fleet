package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm/android"
	android_mock "github.com/fleetdm/fleet/v4/server/mdm/android/mock"
	"github.com/fleetdm/fleet/v4/server/mdm/android/service/androidmgmt"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/androidmanagement/v1"
	"google.golang.org/api/googleapi"
)

type appReconcilerRetryCounter struct {
	state *androidAppReconcileState
}

func (c *appReconcilerRetryCounter) RecordAttempt(ctx context.Context, hostID uint, softwareInstallerID uint, expireIn time.Duration) (int, error) {
	c.state.retries++
	c.state.recordedRetries++
	return c.state.retries, nil
}

func (c *appReconcilerRetryCounter) CountAttempts(ctx context.Context, hostID uint, softwareInstallerID uint) (int, error) {
	return c.state.retries, nil
}

func (c *appReconcilerRetryCounter) ResetAttempts(ctx context.Context, hostID uint, softwareInstallerID uint) error {
	return nil
}

func (c *appReconcilerRetryCounter) ResetInstallerAttempts(ctx context.Context, softwareInstallerIDs []uint) error {
	return nil
}

type androidAppReconcileSentList struct {
	hostUUID string
	packages []string
}

type androidAppReconcileState struct {
	hosts                  []*fleet.Host
	installs               []*fleet.HostAndroidSoftwareInstall
	appsInScopeByHostID    map[uint][]fleet.VPPAppTeam
	configurationUpdatedAt *time.Time
	firstVersionConfig     []byte
	secondVersionConfig    []byte
	setupApps              []*fleet.HostAndroidVPPSoftwareInstall
	profilesToSend         []*fleet.MDMAndroidProfilePayload
	expandErr              error
	agentErr               error
	setAppsErrByHostUUID   map[string]error
	retries                int

	sent                       []androidAppReconcileSentList
	sentOpts                   []androidmgmt.PoliciesPatchOpts
	sentConfigsByHostUUID      map[string]map[string]string
	sentInstallTypesByHostUUID map[string]map[string]string
	upserted                   []fleet.HostAndroidSoftwareInstall
	removed                    []fleet.HostAndroidSoftwareInstall
	recordedRetries            int
	pendingApplyConfigAppIDs   []string
	flaggedSentHostIDs         []uint
}

func TestReconcileAndroidApps(t *testing.T) {
	const (
		firstVersionID  uint = 10
		secondVersionID uint = 11
	)
	hostA := &fleet.Host{ID: 1, UUID: "host-a", Platform: "android"}
	hostB := &fleet.Host{ID: 2, UUID: "host-b", Platform: "android"}
	builtAt := time.Now().Add(-time.Hour)
	appOne := fleet.VPPAppTeam{AdamID: "com.example.one", AppTeamID: firstVersionID}
	appOneSecondVersion := fleet.VPPAppTeam{AdamID: "com.example.one", AppTeamID: secondVersionID}

	state := &androidAppReconcileState{}

	ds := new(mock.Store)
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{AndroidEnabledAndConfigured: true}}, nil
	}
	ds.GetEnterpriseFunc = func(ctx context.Context) (*android.Enterprise, error) {
		return &android.Enterprise{EnterpriseID: "test"}, nil
	}
	ds.ListAndroidHostsOnHostPolicyFunc = func(ctx context.Context) ([]*fleet.Host, error) {
		return state.hosts, nil
	}
	ds.ListAndroidAppsInScopeForHostsFunc = func(ctx context.Context, hostIDs []uint) (map[uint][]fleet.VPPAppTeam, error) {
		return state.appsInScopeByHostID, nil
	}
	ds.ListHostMDMAndroidVPPAppsFromSetupExperienceFunc = func(ctx context.Context, hostIDs []uint) (map[uint][]*fleet.HostAndroidVPPSoftwareInstall, error) {
		setupAppsByHostID := make(map[uint][]*fleet.HostAndroidVPPSoftwareInstall)
		for _, setupApp := range state.setupApps {
			setupAppsByHostID[setupApp.HostID] = append(setupAppsByHostID[setupApp.HostID], setupApp)
		}
		return setupAppsByHostID, nil
	}
	ds.ListHostAndroidSoftwareInstallsFunc = func(ctx context.Context, hostIDs []uint) (map[uint]map[string]*fleet.HostAndroidSoftwareInstall, error) {
		installsByHostID := make(map[uint]map[string]*fleet.HostAndroidSoftwareInstall)
		for _, install := range state.installs {
			if installsByHostID[install.HostID] == nil {
				installsByHostID[install.HostID] = make(map[string]*fleet.HostAndroidSoftwareInstall)
			}
			installsByHostID[install.HostID][install.AdamID] = install
		}
		return installsByHostID, nil
	}
	ds.GetAndroidAppStoreAppVersionsByIDFunc = func(ctx context.Context) (map[uint]*fleet.VPPAppStoreApp, error) {
		return map[uint]*fleet.VPPAppStoreApp{
			firstVersionID:  {VPPAppsTeamsID: firstVersionID, ConfigurationUpdatedAt: state.configurationUpdatedAt, Configuration: state.firstVersionConfig},
			secondVersionID: {VPPAppsTeamsID: secondVersionID, Configuration: state.secondVersionConfig},
		}, nil
	}
	ds.ExpandCustomHostVitalsFunc = func(ctx context.Context, hostID uint, document string) (string, error) {
		return "", state.expandErr
	}
	ds.BulkUpsertHostAndroidSoftwareInstallsFunc = func(ctx context.Context, installs []fleet.HostAndroidSoftwareInstall, removedInstalls []fleet.HostAndroidSoftwareInstall) error {
		state.upserted = append(state.upserted, installs...)
		state.removed = append(state.removed, removedInstalls...)
		return nil
	}
	ds.NewAndroidPolicyRequestFunc = func(ctx context.Context, req *android.MDMAndroidPolicyRequest) error {
		return nil
	}
	ds.AndroidHostLiteByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.AndroidHost, error) {
		return &fleet.AndroidHost{Host: &fleet.Host{UUID: hostUUID}, Device: &android.Device{AppliedPolicyID: new(hostUUID)}}, nil
	}
	ds.GetEnrollSecretsFunc = func(ctx context.Context, teamID *uint) ([]*fleet.EnrollSecret, error) {
		if state.agentErr != nil {
			return nil, state.agentErr
		}
		return []*fleet.EnrollSecret{{Secret: "secret"}}, nil
	}
	ds.ListCertificateTemplatesForHostsFunc = func(ctx context.Context, hostUUIDs []string) ([]fleet.CertificateTemplateForHost, error) {
		return nil, nil
	}
	ds.SetAndroidAppInstallPendingApplyConfigFunc = func(ctx context.Context, hostUUID, applicationID string, policyVersion int64) error {
		state.pendingApplyConfigAppIDs = append(state.pendingApplyConfigAppIDs, applicationID)
		return nil
	}
	ds.SetHostAndroidSoftwareInstallsNeedsResendFunc = func(ctx context.Context, hostIDs []uint, builtAfter *time.Time, adamID *string) error {
		state.flaggedSentHostIDs = append(state.flaggedSentHostIDs, hostIDs...)
		return nil
	}

	// certificate templates
	ds.ListAndroidHostUUIDsWithPendingCertificateTemplatesFunc = func(ctx context.Context, afterHostUUID string, limit int) ([]string, error) {
		return nil, nil
	}
	ds.ListAndroidFleetDefaultPolicyProfilesFunc = func(ctx context.Context, teamID *uint) ([]*fleet.MDMAndroidConfigProfile, error) {
		return nil, nil
	}
	ds.GetAndroidFleetDefaultPolicyChecksumsFunc = func(ctx context.Context) (map[uint][]byte, error) {
		return nil, nil
	}
	ds.ListAndroidFleetDefaultPolicyDeletedFleetsFunc = func(ctx context.Context) ([]uint, error) {
		return nil, nil
	}

	// profiles
	ds.GetMDMAndroidReconcileCursorFunc = func(ctx context.Context) (string, error) {
		return "", nil
	}
	ds.SetMDMAndroidReconcileCursorFunc = func(ctx context.Context, cursor string) error {
		return nil
	}
	ds.GetMDMAndroidProfilesWriteTimeFunc = func(ctx context.Context) (time.Time, error) {
		return time.Now(), nil
	}
	ds.ListMDMAndroidProfilesToSendFunc = func(ctx context.Context, cursor string, batchSize int) ([]*fleet.MDMAndroidProfilePayload, []*fleet.MDMAndroidProfilePayload, error) {
		return state.profilesToSend, nil, nil
	}
	ds.GetMDMAndroidProfilesContentsFunc = func(ctx context.Context, uuids []string) (map[string]json.RawMessage, error) {
		contents := make(map[string]json.RawMessage, len(uuids))
		for _, profileUUID := range uuids {
			contents[profileUUID] = json.RawMessage(`{"cameraDisabled": true}`)
		}
		return contents, nil
	}
	ds.BulkUpsertMDMAndroidHostProfilesUnlessResetSinceFunc = func(ctx context.Context, payload []*fleet.MDMAndroidProfilePayload, since time.Time) error {
		return nil
	}

	client := &android_mock.Client{}
	client.EnterprisesPoliciesPatchFunc = func(ctx context.Context, policyName string, policy *androidmanagement.Policy, opts androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
		hostUUID, found := strings.CutPrefix(policyName, "enterprises/test/policies/")
		require.True(t, found)
		if !opts.ExcludeApps {
			packages := make([]string, 0, len(policy.Applications))
			for _, appPolicy := range policy.Applications {
				packages = append(packages, appPolicy.PackageName)
				if state.sentInstallTypesByHostUUID == nil {
					state.sentInstallTypesByHostUUID = make(map[string]map[string]string)
				}
				if state.sentInstallTypesByHostUUID[hostUUID] == nil {
					state.sentInstallTypesByHostUUID[hostUUID] = make(map[string]string)
				}
				state.sentInstallTypesByHostUUID[hostUUID][appPolicy.PackageName] = appPolicy.InstallType
				if len(appPolicy.ManagedConfiguration) > 0 {
					if state.sentConfigsByHostUUID == nil {
						state.sentConfigsByHostUUID = make(map[string]map[string]string)
					}
					if state.sentConfigsByHostUUID[hostUUID] == nil {
						state.sentConfigsByHostUUID[hostUUID] = make(map[string]string)
					}
					state.sentConfigsByHostUUID[hostUUID][appPolicy.PackageName] = string(appPolicy.ManagedConfiguration)
				}
			}
			state.sent = append(state.sent, androidAppReconcileSentList{hostUUID: hostUUID, packages: packages})
			state.sentOpts = append(state.sentOpts, opts)
		}
		err := state.setAppsErrByHostUUID[hostUUID]
		if err != nil {
			return nil, err
		}
		return &androidmanagement.Policy{Version: 5}, nil
	}
	client.EnterprisesPoliciesRemovePolicyApplicationsFunc = func(ctx context.Context, policyName string, packageNames []string) (*androidmanagement.Policy, error) {
		return &androidmanagement.Policy{Version: 6}, nil
	}
	logger := slog.New(slog.DiscardHandler)
	retryCounter := &appReconcilerRetryCounter{state: state}
	reconcile := func(batchSize int) error {
		return ReconcileProfilesWithClient(t.Context(), ds, logger, "", client, config.AndroidAgentConfig{Package: "com.fleetdm.agent", SigningSHA256: "abc123def456"}, batchSize, retryCounter)
	}
	agentInstall := func(hostID uint, status string, needsResend bool) *fleet.HostAndroidSoftwareInstall {
		return &fleet.HostAndroidSoftwareInstall{HostID: hostID, AdamID: "com.fleetdm.agent", InstallType: android.AppStatusForceInstalled, Status: status, NeedsResend: needsResend, PolicyBuiltAt: builtAt, UpdatedAt: time.Now().Add(-2 * time.Hour)}
	}
	appOneInstall := func(hostID uint, status string, needsResend bool, updatedAt time.Time) *fleet.HostAndroidSoftwareInstall {
		return &fleet.HostAndroidSoftwareInstall{HostID: hostID, AdamID: "com.example.one", InstallType: android.AppStatusAvailable, VPPAppTeamID: new(firstVersionID), Status: status, NeedsResend: needsResend, PolicyBuiltAt: builtAt, UpdatedAt: updatedAt}
	}

	t.Run("a host with a new app in scope gets the app and the Fleet agent and another host with no changes gets no request", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts: []*fleet.Host{hostA, hostB},
			installs: []*fleet.HostAndroidSoftwareInstall{
				appOneInstall(hostB.ID, fleet.AndroidSoftwareInstallStatusVerified, false, time.Time{}),
				agentInstall(hostB.ID, fleet.AndroidSoftwareInstallStatusVerified, false),
			},
			appsInScopeByHostID: map[uint][]fleet.VPPAppTeam{hostA.ID: {appOne}, hostB.ID: {appOne}},
		}

		// run the cron, only host A should get a request, its app and the Fleet agent recorded as pending in the returned
		// policy version
		err := reconcile(0)
		require.NoError(t, err)
		require.Equal(t, []androidAppReconcileSentList{{hostUUID: "host-a", packages: []string{"com.example.one", "com.fleetdm.agent"}}}, state.sent)
		require.Equal(t, []androidmgmt.PoliciesPatchOpts{{OnlyUpdateApps: true}}, state.sentOpts)
		require.Len(t, state.upserted, 2)
		require.Equal(t, hostA.ID, state.upserted[0].HostID)
		require.Equal(t, "com.example.one", state.upserted[0].AdamID)
		require.Equal(t, new(firstVersionID), state.upserted[0].VPPAppTeamID)
		require.Equal(t, fleet.AndroidSoftwareInstallStatusPending, state.upserted[0].Status)
		require.Equal(t, new(int64(5)), state.upserted[0].InPolicyVersion)
		require.False(t, state.upserted[0].PolicyBuiltAt.IsZero())
		require.Equal(t, hostA.ID, state.upserted[1].HostID)
		require.Equal(t, "com.fleetdm.agent", state.upserted[1].AdamID)
		require.Nil(t, state.upserted[1].VPPAppTeamID)
		require.Equal(t, android.AppStatusForceInstalled, state.upserted[1].InstallType)
		require.Equal(t, fleet.AndroidSoftwareInstallStatusPending, state.upserted[1].Status)
		require.Equal(t, new(int64(5)), state.upserted[1].InPolicyVersion)
	})

	t.Run("two hosts with an app whose configuration uses the host UUID variable each get their own UUID in the app's configuration", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts:               []*fleet.Host{hostA, hostB},
			appsInScopeByHostID: map[uint][]fleet.VPPAppTeam{hostA.ID: {appOne}, hostB.ID: {appOne}},
			firstVersionConfig:  []byte(`{"managedConfiguration":{"deviceId":"$FLEET_VAR_HOST_UUID"}}`),
		}

		// run the cron, host A and host B should each get app one with their own UUID substituted in its configuration
		err := reconcile(0)
		require.NoError(t, err)
		require.Len(t, state.sent, 2)
		require.JSONEq(t, `{"deviceId":"host-a"}`, state.sentConfigsByHostUUID["host-a"]["com.example.one"])
		require.JSONEq(t, `{"deviceId":"host-b"}`, state.sentConfigsByHostUUID["host-b"]["com.example.one"])
	})

	t.Run("a host with a failed app gets it as pending with a new app and a host with only the failed app gets no request", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts: []*fleet.Host{hostA, hostB},
			installs: []*fleet.HostAndroidSoftwareInstall{
				appOneInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusFailed, false, time.Time{}),
				agentInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusVerified, false),
				appOneInstall(hostB.ID, fleet.AndroidSoftwareInstallStatusFailed, false, time.Time{}),
				agentInstall(hostB.ID, fleet.AndroidSoftwareInstallStatusVerified, false),
			},
			appsInScopeByHostID: map[uint][]fleet.VPPAppTeam{
				hostA.ID: {appOne, {AdamID: "com.example.two", AppTeamID: secondVersionID}},
				hostB.ID: {appOne},
			},
		}

		// run the cron, only host A should get a request, with app one upserted as pending because its configuration
		// now resolves
		err := reconcile(0)
		require.NoError(t, err)
		require.Equal(t, []androidAppReconcileSentList{{hostUUID: "host-a", packages: []string{"com.example.one", "com.example.two", "com.fleetdm.agent"}}}, state.sent)
		require.Len(t, state.upserted, 3)
		require.Equal(t, hostA.ID, state.upserted[0].HostID)
		require.Equal(t, "com.example.one", state.upserted[0].AdamID)
		require.Equal(t, fleet.AndroidSoftwareInstallStatusPending, state.upserted[0].Status)
		require.Equal(t, "com.example.two", state.upserted[1].AdamID)
		require.Equal(t, "com.fleetdm.agent", state.upserted[2].AdamID)
	})

	t.Run("a host with a new app in scope gets both apps and only the new app's install is upserted", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts: []*fleet.Host{hostA},
			installs: []*fleet.HostAndroidSoftwareInstall{
				{HostID: hostA.ID, AdamID: "com.example.one", InstallType: android.AppStatusAvailable, VPPAppTeamID: new(firstVersionID), Status: fleet.AndroidSoftwareInstallStatusPending, InPolicyVersion: new(int64(4)), PolicyBuiltAt: builtAt},
			},
			appsInScopeByHostID: map[uint][]fleet.VPPAppTeam{hostA.ID: {
				appOne,
				{AdamID: "com.example.two", AppTeamID: secondVersionID},
			}},
		}

		// run the cron, host A should get both apps and the unchanged app one should not be upserted, so a status report
		// that verifies it during the run is not overwritten
		err := reconcile(0)
		require.NoError(t, err)
		require.Equal(t, []androidAppReconcileSentList{{hostUUID: "host-a", packages: []string{"com.example.one", "com.example.two", "com.fleetdm.agent"}}}, state.sent)
		require.Len(t, state.upserted, 2)
		require.Equal(t, "com.example.two", state.upserted[0].AdamID)
		require.Equal(t, "com.fleetdm.agent", state.upserted[1].AdamID)
		require.Empty(t, state.removed)
	})

	t.Run("previously sent policy had an app that's now out of scope, send a policy with it before removing it", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts: []*fleet.Host{hostA},
			installs: []*fleet.HostAndroidSoftwareInstall{
				appOneInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusVerified, false, time.Time{}),
			},
		}

		// run the cron, the patch should still list the app and its install should be removed
		err := reconcile(0)
		require.NoError(t, err)
		require.Equal(t, []androidAppReconcileSentList{{hostUUID: "host-a", packages: []string{"com.example.one", "com.fleetdm.agent"}}}, state.sent)
		require.Len(t, state.upserted, 1)
		require.Equal(t, "com.fleetdm.agent", state.upserted[0].AdamID)
		require.Len(t, state.removed, 1)
		require.Equal(t, hostA.ID, state.removed[0].HostID)
		require.Equal(t, "com.example.one", state.removed[0].AdamID)
	})

	t.Run("previously sent policy had another version with a different configuration, send the version in scope", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts: []*fleet.Host{hostA},
			installs: []*fleet.HostAndroidSoftwareInstall{
				appOneInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusVerified, false, time.Time{}),
			},
			appsInScopeByHostID: map[uint][]fleet.VPPAppTeam{hostA.ID: {appOneSecondVersion}},
			firstVersionConfig:  []byte(`{"managedConfiguration":{"v":"1"}}`),
			secondVersionConfig: []byte(`{"managedConfiguration":{"v":"2"}}`),
		}

		// run the cron, host A should get the app and its row should have the second version
		err := reconcile(0)
		require.NoError(t, err)
		require.Len(t, state.sent, 1)
		require.Len(t, state.upserted, 2)
		require.Equal(t, new(secondVersionID), state.upserted[0].VPPAppTeamID)
	})

	t.Run("previously sent policy had another version with the same configuration, set only the install's version", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts: []*fleet.Host{hostA},
			installs: []*fleet.HostAndroidSoftwareInstall{
				appOneInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusVerified, false, time.Time{}),
				agentInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusVerified, false),
			},
			appsInScopeByHostID: map[uint][]fleet.VPPAppTeam{hostA.ID: {appOneSecondVersion}},
			firstVersionConfig:  []byte(`{"managedConfiguration":{"v":"1"}}`),
			secondVersionConfig: []byte(`{"managedConfiguration":{"v":"1"}}`),
		}

		// run the cron, nothing should be sent and host A's row should be updated to the second version
		err := reconcile(0)
		require.NoError(t, err)
		require.Empty(t, state.sent)
		require.Len(t, state.upserted, 1)
		require.Equal(t, new(secondVersionID), state.upserted[0].VPPAppTeamID)
		require.Equal(t, fleet.AndroidSoftwareInstallStatusVerified, state.upserted[0].Status)
		require.True(t, builtAt.Equal(state.upserted[0].PolicyBuiltAt))
	})

	t.Run("previously sent policy had another version with the same configuration and another install type, send the version in scope", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts: []*fleet.Host{hostA},
			installs: []*fleet.HostAndroidSoftwareInstall{
				appOneInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusVerified, false, time.Time{}),
				agentInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusVerified, false),
			},
			appsInScopeByHostID: map[uint][]fleet.VPPAppTeam{hostA.ID: {appOneSecondVersion}},
			firstVersionConfig:  []byte(`{"managedConfiguration":{"v":"1"}}`),
			secondVersionConfig: []byte(`{"managedConfiguration":{"v":"1"}}`),
			setupApps:           []*fleet.HostAndroidVPPSoftwareInstall{{HostID: hostA.ID, AdamID: "com.example.one", VPPAppTeamID: secondVersionID}},
		}

		// run the cron, host A should get a request and its row should be set to the second version as preinstalled
		err := reconcile(0)
		require.NoError(t, err)
		require.Equal(t, []androidAppReconcileSentList{{hostUUID: "host-a", packages: []string{"com.example.one", "com.fleetdm.agent"}}}, state.sent)
		require.Equal(t, android.AppStatusPreinstalled, state.sentInstallTypesByHostUUID["host-a"]["com.example.one"])
		require.Equal(t, "com.example.one", state.upserted[0].AdamID)
		require.Equal(t, new(secondVersionID), state.upserted[0].VPPAppTeamID)
		require.Equal(t, android.AppStatusPreinstalled, state.upserted[0].InstallType)
		require.Equal(t, fleet.AndroidSoftwareInstallStatusPending, state.upserted[0].Status)
	})

	t.Run("previously sent policy had the version in scope with another install type, send the new install type", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts: []*fleet.Host{hostA},
			installs: []*fleet.HostAndroidSoftwareInstall{
				appOneInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusVerified, false, time.Time{}),
				agentInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusVerified, false),
			},
			appsInScopeByHostID: map[uint][]fleet.VPPAppTeam{hostA.ID: {appOne}},
			setupApps:           []*fleet.HostAndroidVPPSoftwareInstall{{HostID: hostA.ID, AdamID: "com.example.one", VPPAppTeamID: firstVersionID}},
		}

		// run the cron, host A should get app one as preinstalled and its row should be upserted as preinstalled
		err := reconcile(0)
		require.NoError(t, err)
		require.Equal(t, []androidAppReconcileSentList{{hostUUID: "host-a", packages: []string{"com.example.one", "com.fleetdm.agent"}}}, state.sent)
		require.Equal(t, android.AppStatusPreinstalled, state.sentInstallTypesByHostUUID["host-a"]["com.example.one"])
		require.Equal(t, "com.example.one", state.upserted[0].AdamID)
		require.Equal(t, new(firstVersionID), state.upserted[0].VPPAppTeamID)
		require.Equal(t, android.AppStatusPreinstalled, state.upserted[0].InstallType)
	})

	t.Run("previously sent policy had another version whose configuration was edited since, send the version in scope", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts: []*fleet.Host{hostA},
			installs: []*fleet.HostAndroidSoftwareInstall{
				appOneInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusVerified, false, time.Time{}),
			},
			appsInScopeByHostID:    map[uint][]fleet.VPPAppTeam{hostA.ID: {appOneSecondVersion}},
			firstVersionConfig:     []byte(`{"managedConfiguration":{"v":"1"}}`),
			secondVersionConfig:    []byte(`{"managedConfiguration":{"v":"1"}}`),
			configurationUpdatedAt: new(builtAt.Add(time.Minute)),
		}

		// run the cron, host A should get the app, the first version's configuration it was sent has changed since
		err := reconcile(0)
		require.NoError(t, err)
		require.Len(t, state.sent, 1)
	})

	t.Run("previously sent policy had a version that was since deleted, send the version in scope", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts: []*fleet.Host{hostA},
			installs: []*fleet.HostAndroidSoftwareInstall{
				{HostID: hostA.ID, AdamID: "com.example.one", InstallType: android.AppStatusAvailable, Status: fleet.AndroidSoftwareInstallStatusVerified, PolicyBuiltAt: builtAt},
			},
			appsInScopeByHostID: map[uint][]fleet.VPPAppTeam{hostA.ID: {appOneSecondVersion}},
		}

		// run the cron, host A should get the app
		err := reconcile(0)
		require.NoError(t, err)
		require.Len(t, state.sent, 1)
	})

	t.Run("a host whose version configuration changed after its policy was built gets the app again", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts: []*fleet.Host{hostA},
			installs: []*fleet.HostAndroidSoftwareInstall{
				appOneInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusVerified, false, time.Time{}),
			},
			appsInScopeByHostID:    map[uint][]fleet.VPPAppTeam{hostA.ID: {appOne}},
			configurationUpdatedAt: new(builtAt.Add(time.Minute)),
		}

		// run the cron, host A should get the app
		err := reconcile(0)
		require.NoError(t, err)
		require.Len(t, state.sent, 1)
	})

	t.Run("a host whose version configuration changed before its policy was built gets no request", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts: []*fleet.Host{hostA},
			installs: []*fleet.HostAndroidSoftwareInstall{
				appOneInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusVerified, false, time.Time{}),
				agentInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusVerified, false),
			},
			appsInScopeByHostID:    map[uint][]fleet.VPPAppTeam{hostA.ID: {appOne}},
			configurationUpdatedAt: new(builtAt.Add(-time.Minute)),
		}

		// run the cron, nothing should be sent
		err := reconcile(0)
		require.NoError(t, err)
		require.Empty(t, state.sent)
	})

	t.Run("a host flagged for resend gets the app again", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts: []*fleet.Host{hostA},
			installs: []*fleet.HostAndroidSoftwareInstall{
				appOneInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusVerified, true, time.Time{}),
			},
			appsInScopeByHostID: map[uint][]fleet.VPPAppTeam{hostA.ID: {appOne}},
		}

		// run the cron, host A should get the app and its new row should not be flagged
		err := reconcile(0)
		require.NoError(t, err)
		require.Len(t, state.sent, 1)
		require.False(t, state.upserted[0].NeedsResend)
	})

	t.Run("a host with a setup experience app out of scope keeps it preinstalled when it gets a new app", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts: []*fleet.Host{hostA},
			installs: []*fleet.HostAndroidSoftwareInstall{
				{HostID: hostA.ID, AdamID: "com.example.setup", InstallType: android.AppStatusPreinstalled, VPPAppTeamID: new(secondVersionID), Status: fleet.AndroidSoftwareInstallStatusPending, PolicyBuiltAt: builtAt},
				agentInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusVerified, false),
			},
			appsInScopeByHostID: map[uint][]fleet.VPPAppTeam{hostA.ID: {appOne}},
			setupApps:           []*fleet.HostAndroidVPPSoftwareInstall{{HostID: hostA.ID, AdamID: "com.example.setup", VPPAppTeamID: secondVersionID}},
		}

		// run the cron, host A should get the new app, the setup experience app and the Fleet agent, and the setup
		// experience app's row should be neither upserted nor removed
		err := reconcile(0)
		require.NoError(t, err)
		require.Equal(t, []androidAppReconcileSentList{{hostUUID: "host-a", packages: []string{"com.example.one", "com.example.setup", "com.fleetdm.agent"}}}, state.sent)
		require.Len(t, state.upserted, 2)
		require.Equal(t, "com.example.one", state.upserted[0].AdamID)
		require.Equal(t, android.AppStatusAvailable, state.upserted[0].InstallType)
		require.Equal(t, "com.fleetdm.agent", state.upserted[1].AdamID)
		require.Empty(t, state.removed)
	})

	t.Run("no apps in scope and no previously sent policy, send a policy with only the Fleet agent", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts: []*fleet.Host{hostA},
		}

		// run the cron, host A should get a list with only the Fleet agent, which replaces any apps older jobs left in its
		// policy, and the agent's row should be upserted as pending in the returned policy version
		err := reconcile(0)
		require.NoError(t, err)
		require.Equal(t, []androidAppReconcileSentList{{hostUUID: "host-a", packages: []string{"com.fleetdm.agent"}}}, state.sent)
		require.Len(t, state.upserted, 1)
		require.Equal(t, "com.fleetdm.agent", state.upserted[0].AdamID)
		require.Equal(t, android.AppStatusForceInstalled, state.upserted[0].InstallType)
		require.Equal(t, fleet.AndroidSoftwareInstallStatusPending, state.upserted[0].Status)
		require.Equal(t, new(int64(5)), state.upserted[0].InPolicyVersion)

		// read back the agent's row and run the cron again, nothing should be sent to host A
		upsertedAgentInstall := state.upserted[0]
		state.installs = []*fleet.HostAndroidSoftwareInstall{&upsertedAgentInstall}
		state.sent = nil
		err = reconcile(0)
		require.NoError(t, err)
		require.Empty(t, state.sent)
	})

	t.Run("a host rejected by the api is recorded as failed and another host still gets its request", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts:                []*fleet.Host{hostA, hostB},
			appsInScopeByHostID:  map[uint][]fleet.VPPAppTeam{hostA.ID: {appOne}, hostB.ID: {appOne}},
			setAppsErrByHostUUID: map[string]error{"host-a": &googleapi.Error{Code: http.StatusBadRequest}},
		}

		// run the cron, host A's app and Fleet agent should be recorded as request failed and host B's as sent
		err := reconcile(0)
		require.NoError(t, err)
		require.Len(t, state.sent, 2)
		require.Len(t, state.upserted, 4)
		require.Equal(t, hostA.ID, state.upserted[0].HostID)
		require.Equal(t, "com.example.one", state.upserted[0].AdamID)
		require.Equal(t, fleet.AndroidSoftwareInstallStatusRequestFailed, state.upserted[0].Status)
		require.False(t, state.upserted[0].NeedsResend)
		require.Equal(t, hostA.ID, state.upserted[1].HostID)
		require.Equal(t, "com.fleetdm.agent", state.upserted[1].AdamID)
		require.Equal(t, fleet.AndroidSoftwareInstallStatusRequestFailed, state.upserted[1].Status)
		require.Equal(t, hostB.ID, state.upserted[2].HostID)
		require.Equal(t, fleet.AndroidSoftwareInstallStatusPending, state.upserted[2].Status)
	})

	t.Run("a host whose policy gets a not modified response has its app and Fleet agent recorded as pending with no policy version", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts:                []*fleet.Host{hostA},
			appsInScopeByHostID:  map[uint][]fleet.VPPAppTeam{hostA.ID: {appOne}},
			setAppsErrByHostUUID: map[string]error{"host-a": &googleapi.Error{Code: http.StatusNotModified}},
		}

		// run the cron, host A's app and Fleet agent should be recorded as pending with no policy version, so a later run
		// won't send them again
		err := reconcile(0)
		require.NoError(t, err)
		require.Len(t, state.sent, 1)
		require.Len(t, state.upserted, 2)
		require.Equal(t, "com.example.one", state.upserted[0].AdamID)
		require.Equal(t, fleet.AndroidSoftwareInstallStatusPending, state.upserted[0].Status)
		require.Nil(t, state.upserted[0].InPolicyVersion)
		require.Equal(t, "com.fleetdm.agent", state.upserted[1].AdamID)
		require.Equal(t, fleet.AndroidSoftwareInstallStatusPending, state.upserted[1].Status)
	})

	t.Run("a host whose list was sent has the installs saved during the run flagged and a rejected host doesn't", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts:                []*fleet.Host{hostA, hostB},
			appsInScopeByHostID:  map[uint][]fleet.VPPAppTeam{hostA.ID: {appOne}, hostB.ID: {appOne}},
			setAppsErrByHostUUID: map[string]error{"host-a": &googleapi.Error{Code: http.StatusBadRequest}},
		}

		// run the cron with host A's request rejected, only host B's rows written during the run should be flagged
		err := reconcile(0)
		require.NoError(t, err)
		require.Equal(t, []uint{hostB.ID}, state.flaggedSentHostIDs)
	})

	t.Run("a host whose app failed for a missing value and then flagged for resend gets the app right away", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts: []*fleet.Host{hostA},
			installs: []*fleet.HostAndroidSoftwareInstall{
				appOneInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusFailed, true, time.Now()),
				agentInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusVerified, false),
			},
			appsInScopeByHostID: map[uint][]fleet.VPPAppTeam{hostA.ID: {appOne}},
		}

		// run the cron, host A should get the app without waiting to retry and no retry should be counted
		err := reconcile(0)
		require.NoError(t, err)
		require.Equal(t, []androidAppReconcileSentList{{hostUUID: "host-a", packages: []string{"com.example.one", "com.fleetdm.agent"}}}, state.sent)
		require.Zero(t, state.recordedRetries)
	})

	t.Run("a host whose setup experience app was skipped for a missing value gets it preinstalled once flagged for resend", func(t *testing.T) {
		setupAppInstall := func(needsResend bool) *fleet.HostAndroidSoftwareInstall {
			install := appOneInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusFailed, needsResend, time.Now())
			install.InstallType = android.AppStatusPreinstalled
			return install
		}
		*state = androidAppReconcileState{
			hosts: []*fleet.Host{hostA},
			installs: []*fleet.HostAndroidSoftwareInstall{
				setupAppInstall(false),
				agentInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusVerified, false),
			},
			appsInScopeByHostID: map[uint][]fleet.VPPAppTeam{hostA.ID: {appOne}},
			setupApps:           []*fleet.HostAndroidVPPSoftwareInstall{{HostID: hostA.ID, AdamID: appOne.AdamID, VPPAppTeamID: firstVersionID}},
		}

		// run the cron before the value is set, host A should get no request
		err := reconcile(0)
		require.NoError(t, err)
		require.Empty(t, state.sent)

		// flag the app for resend, as setting the missing value does, host A should get it preinstalled and its
		// setup experience install should be set back to pending
		state.installs[0] = setupAppInstall(true)
		err = reconcile(0)
		require.NoError(t, err)
		require.Equal(t, []androidAppReconcileSentList{{hostUUID: "host-a", packages: []string{"com.example.one", "com.fleetdm.agent"}}}, state.sent)
		require.Equal(t, android.AppStatusPreinstalled, state.sentInstallTypesByHostUUID["host-a"]["com.example.one"])
		require.Equal(t, []string{"com.example.one"}, state.pendingApplyConfigAppIDs)
	})

	t.Run("a host whose request failed less than an hour ago gets a configuration edit right away", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts: []*fleet.Host{hostA},
			installs: []*fleet.HostAndroidSoftwareInstall{
				appOneInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusRequestFailed, false, time.Now().Add(-10*time.Minute)),
				agentInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusRequestFailed, false),
			},
			appsInScopeByHostID:    map[uint][]fleet.VPPAppTeam{hostA.ID: {appOne}},
			configurationUpdatedAt: new(builtAt.Add(time.Minute)),
		}

		// run the cron, host A should get the edited app without waiting to retry and no retry should be counted
		err := reconcile(0)
		require.NoError(t, err)
		require.Len(t, state.sent, 1)
		require.Zero(t, state.recordedRetries)
	})

	t.Run("a quota error on a host's profile patch with its app list saves none of the host's apps", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts:                []*fleet.Host{hostA},
			appsInScopeByHostID:  map[uint][]fleet.VPPAppTeam{hostA.ID: {appOne}},
			profilesToSend:       []*fleet.MDMAndroidProfilePayload{{HostUUID: "host-a", ProfileUUID: "profile-1", ProfileName: "Profile 1"}},
			setAppsErrByHostUUID: map[string]error{"host-a": &googleapi.Error{Code: http.StatusTooManyRequests}},
		}

		// run the cron, host A's profiles and apps should go in one patch, and none of host A's apps should be saved
		err := reconcile(0)
		require.NoError(t, err)
		require.Equal(t, []androidAppReconcileSentList{{hostUUID: "host-a", packages: []string{"com.example.one", "com.fleetdm.agent"}}}, state.sent)
		require.Empty(t, state.upserted)
	})

	t.Run("a host whose request failed less than an hour ago gets no request", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts: []*fleet.Host{hostA},
			installs: []*fleet.HostAndroidSoftwareInstall{
				appOneInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusRequestFailed, false, time.Now().Add(-10*time.Minute)),
				{HostID: hostA.ID, AdamID: "com.example.leaving", InstallType: android.AppStatusAvailable, VPPAppTeamID: new(secondVersionID), Status: fleet.AndroidSoftwareInstallStatusRequestFailed, PolicyBuiltAt: builtAt, UpdatedAt: time.Now().Add(-10 * time.Minute)},
				agentInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusRequestFailed, false),
			},
			appsInScopeByHostID: map[uint][]fleet.VPPAppTeam{hostA.ID: {appOne}},
		}

		// run the cron, nothing should be sent, including the removal of the app out of scope, and no retry counted
		err := reconcile(0)
		require.NoError(t, err)
		require.Empty(t, state.sent)
		require.Zero(t, state.recordedRetries)
	})

	t.Run("a host whose request failed over an hour ago is sent again and the retry is counted", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts: []*fleet.Host{hostA},
			installs: []*fleet.HostAndroidSoftwareInstall{
				appOneInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusRequestFailed, false, time.Now().Add(-2*time.Hour)),
				agentInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusRequestFailed, false),
			},
			appsInScopeByHostID: map[uint][]fleet.VPPAppTeam{hostA.ID: {appOne}},
			retries:             1,
		}

		// run the cron, host A should get the app and one retry should be counted
		err := reconcile(0)
		require.NoError(t, err)
		require.Len(t, state.sent, 1)
		require.Equal(t, 1, state.recordedRetries)
	})

	t.Run("a host whose first send of a skipped setup experience app failed gets it preinstalled on the retry", func(t *testing.T) {
		setupAppInstall := appOneInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusRequestFailed, false, time.Now().Add(-2*time.Hour))
		setupAppInstall.InstallType = android.AppStatusPreinstalled
		*state = androidAppReconcileState{
			hosts: []*fleet.Host{hostA},
			installs: []*fleet.HostAndroidSoftwareInstall{
				setupAppInstall,
				agentInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusRequestFailed, false),
			},
			appsInScopeByHostID: map[uint][]fleet.VPPAppTeam{hostA.ID: {appOne}},
			setupApps:           []*fleet.HostAndroidVPPSoftwareInstall{{HostID: hostA.ID, AdamID: appOne.AdamID, VPPAppTeamID: firstVersionID}},
		}

		// run the cron, host A should get the app preinstalled and its setup experience install should be set back to
		// pending, as the failed send never did
		err := reconcile(0)
		require.NoError(t, err)
		require.Equal(t, []androidAppReconcileSentList{{hostUUID: "host-a", packages: []string{"com.example.one", "com.fleetdm.agent"}}}, state.sent)
		require.Equal(t, android.AppStatusPreinstalled, state.sentInstallTypesByHostUUID["host-a"]["com.example.one"])
		require.Equal(t, []string{"com.example.one"}, state.pendingApplyConfigAppIDs)
	})

	for _, c := range []struct {
		name        string
		installType string
		eventID     string
		wantPending []string
	}{
		{name: "a skipped setup experience app first sent as a new app", eventID: "", wantPending: []string{"com.example.one"}},
		{name: "a skipped setup experience app first sent with a new install type", installType: android.AppStatusAvailable, eventID: "", wantPending: []string{"com.example.one"}},
		{name: "a sent setup experience app sent as a new app", eventID: "5"},
		{name: "a sent setup experience app sent with a new install type", installType: android.AppStatusAvailable, eventID: "5"},
	} {
		t.Run(c.name+" sets its setup experience install pending only if it was never sent", func(t *testing.T) {
			installs := []*fleet.HostAndroidSoftwareInstall{agentInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusVerified, false)}
			if c.installType != "" {
				appInstall := appOneInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusVerified, false, time.Time{})
				appInstall.InstallType = c.installType
				installs = append(installs, appInstall)
			}
			*state = androidAppReconcileState{
				hosts:     []*fleet.Host{hostA},
				installs:  installs,
				setupApps: []*fleet.HostAndroidVPPSoftwareInstall{{HostID: hostA.ID, AdamID: appOne.AdamID, VPPAppTeamID: firstVersionID, AssociatedEventID: c.eventID}},
			}

			// run the cron, host A should get the app preinstalled
			err := reconcile(0)
			require.NoError(t, err)
			require.Equal(t, []androidAppReconcileSentList{{hostUUID: "host-a", packages: []string{"com.example.one", "com.fleetdm.agent"}}}, state.sent)
			require.Equal(t, android.AppStatusPreinstalled, state.sentInstallTypesByHostUUID["host-a"]["com.example.one"])
			require.Equal(t, c.wantPending, state.pendingApplyConfigAppIDs)
		})
	}

	t.Run("a host retried twice gets no request until its retry count expires", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts: []*fleet.Host{hostA},
			installs: []*fleet.HostAndroidSoftwareInstall{
				appOneInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusRequestFailed, false, time.Now().Add(-2*time.Hour)),
				agentInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusRequestFailed, false),
			},
			appsInScopeByHostID: map[uint][]fleet.VPPAppTeam{hostA.ID: {appOne}},
			retries:             2,
		}

		// run the cron, nothing should be sent and no retry counted
		err := reconcile(0)
		require.NoError(t, err)
		require.Empty(t, state.sent)
		require.Zero(t, state.recordedRetries)

		// expire the retry count and run the cron again, host A should get the app
		state.retries = 0
		err = reconcile(0)
		require.NoError(t, err)
		require.Len(t, state.sent, 1)
	})

	t.Run("a host whose retry the batch size leaves for the next run uses no retry", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts: []*fleet.Host{hostA, hostB},
			installs: []*fleet.HostAndroidSoftwareInstall{
				appOneInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusVerified, false, time.Time{}),
				agentInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusVerified, false),
				appOneInstall(hostB.ID, fleet.AndroidSoftwareInstallStatusRequestFailed, false, time.Now().Add(-2*time.Hour)),
				agentInstall(hostB.ID, fleet.AndroidSoftwareInstallStatusRequestFailed, false),
			},
			appsInScopeByHostID: map[uint][]fleet.VPPAppTeam{hostA.ID: {appOne}, hostB.ID: {appOne}},
			profilesToSend:      []*fleet.MDMAndroidProfilePayload{{HostUUID: "host-a", ProfileUUID: "profile-1", ProfileName: "Profile 1"}},
		}

		// run the cron with a batch size of 1, host A's profile patch should use the run's only patch and host B's retry
		// should wait for the next run without being counted
		err := reconcile(1)
		require.NoError(t, err)
		require.Empty(t, state.sent)
		require.Zero(t, state.recordedRetries)
	})

	t.Run("a host with profile changes gets its app list in its profile patch when the batch has no room for another host", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts:               []*fleet.Host{hostA, hostB},
			appsInScopeByHostID: map[uint][]fleet.VPPAppTeam{hostA.ID: {appOne}, hostB.ID: {appOne}},
			profilesToSend:      []*fleet.MDMAndroidProfilePayload{{HostUUID: "host-b", ProfileUUID: "profile-1", ProfileName: "Profile 1"}},
		}

		// run the cron with a batch size of 1, host B's profile patch should include its app list and host A, which has no
		// profile changes, should wait for the next run
		err := reconcile(1)
		require.NoError(t, err)
		require.Equal(t, []androidAppReconcileSentList{{hostUUID: "host-b", packages: []string{"com.example.one", "com.fleetdm.agent"}}}, state.sent)
		require.Equal(t, []androidmgmt.PoliciesPatchOpts{{}}, state.sentOpts)
	})

	t.Run("a host whose request failed less than an hour ago gets a new app in scope right away without counting a retry", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts: []*fleet.Host{hostA},
			installs: []*fleet.HostAndroidSoftwareInstall{
				appOneInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusRequestFailed, false, time.Now().Add(-10*time.Minute)),
			},
			appsInScopeByHostID: map[uint][]fleet.VPPAppTeam{hostA.ID: {
				appOne,
				{AdamID: "com.example.two", AppTeamID: secondVersionID},
			}},
			retries: 2,
		}

		// run the cron, host A should get both apps
		err := reconcile(0)
		require.NoError(t, err)
		require.Equal(t, []androidAppReconcileSentList{{hostUUID: "host-a", packages: []string{"com.example.one", "com.example.two", "com.fleetdm.agent"}}}, state.sent)
		require.Zero(t, state.recordedRetries)
	})

	t.Run("a quota error stops the run", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts:                []*fleet.Host{hostA, hostB},
			appsInScopeByHostID:  map[uint][]fleet.VPPAppTeam{hostA.ID: {appOne}, hostB.ID: {appOne}},
			setAppsErrByHostUUID: map[string]error{"host-a": &googleapi.Error{Code: http.StatusTooManyRequests}},
		}

		// run the cron, it should stop after host A, host B should not be sent and nothing should be recorded
		err := reconcile(0)
		require.NoError(t, err)
		require.Len(t, state.sent, 1)
		require.Empty(t, state.upserted)
	})

	t.Run("a Fleet agent that can't be built sends nothing for the host", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts:               []*fleet.Host{hostA},
			appsInScopeByHostID: map[uint][]fleet.VPPAppTeam{hostA.ID: {appOne}},
			agentErr:            sql.ErrConnDone,
		}

		// run the cron, nothing should be sent or recorded
		err := reconcile(0)
		require.NoError(t, err)
		require.Empty(t, state.sent)
		require.Empty(t, state.upserted)
	})

	t.Run("a host with an app whose configuration uses a value the host doesn't have gets no request and the app is upserted as failed", func(t *testing.T) {
		*state = androidAppReconcileState{
			hosts: []*fleet.Host{hostA},
			appsInScopeByHostID: map[uint][]fleet.VPPAppTeam{hostA.ID: {
				appOne,
				{AdamID: "com.example.vital", AppTeamID: secondVersionID},
			}},
			secondVersionConfig: []byte(`{"managedConfiguration":{"tag":"$FLEET_HOST_VITAL_7"}}`),
			expandErr:           &fleet.MissingCustomHostVitalValueError{MissingIDs: []uint{7}, MissingNames: []string{"Host vital 1"}},
		}

		// run the cron, host A should get no request, and only the vital app should be upserted, as failed with no policy
		// version
		err := reconcile(0)
		require.NoError(t, err)
		require.Empty(t, state.sent)
		require.Len(t, state.upserted, 1)
		require.Equal(t, "com.example.vital", state.upserted[0].AdamID)
		require.Equal(t, fleet.AndroidSoftwareInstallStatusFailed, state.upserted[0].Status)
		require.Nil(t, state.upserted[0].InPolicyVersion)
	})

	t.Run("a full batch sends to the first host that needs a list, skipping a host with no changes, and the next run sends the rest", func(t *testing.T) {
		hostC := &fleet.Host{ID: 3, UUID: "host-c", Platform: "android"}
		*state = androidAppReconcileState{
			hosts: []*fleet.Host{hostA, hostB, hostC},
			installs: []*fleet.HostAndroidSoftwareInstall{
				appOneInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusVerified, false, time.Time{}),
				agentInstall(hostA.ID, fleet.AndroidSoftwareInstallStatusVerified, false),
			},
			appsInScopeByHostID: map[uint][]fleet.VPPAppTeam{hostA.ID: {appOne}, hostB.ID: {appOne}, hostC.ID: {appOne}},
		}

		// run the cron with a batch size of 1, host A has no changes so host B should get the run's only list
		err := reconcile(1)
		require.NoError(t, err)
		require.Equal(t, []androidAppReconcileSentList{{hostUUID: "host-b", packages: []string{"com.example.one", "com.fleetdm.agent"}}}, state.sent)

		// save host B's apps as sent and run the cron again, host C should get its list
		state.installs = append(state.installs,
			appOneInstall(hostB.ID, fleet.AndroidSoftwareInstallStatusPending, false, time.Time{}),
			agentInstall(hostB.ID, fleet.AndroidSoftwareInstallStatusPending, false),
		)
		state.sent = nil
		err = reconcile(1)
		require.NoError(t, err)
		require.Equal(t, []androidAppReconcileSentList{{hostUUID: "host-c", packages: []string{"com.example.one", "com.fleetdm.agent"}}}, state.sent)
	})
}

func TestReconcileAndroidAppsRemoval(t *testing.T) {
	hostA := &fleet.Host{ID: 1, UUID: "host-a", Platform: "android"}
	hostB := &fleet.Host{ID: 2, UUID: "host-b", Platform: "android"}
	appOne := fleet.VPPAppTeam{AdamID: "com.example.one", AppTeamID: 10}
	agentInstall := func(hostID uint) *fleet.HostAndroidSoftwareInstall {
		return &fleet.HostAndroidSoftwareInstall{HostID: hostID, AdamID: "com.fleetdm.agent", InstallType: android.AppStatusForceInstalled, Status: fleet.AndroidSoftwareInstallStatusVerified}
	}
	appOneInstall := func(hostID uint) *fleet.HostAndroidSoftwareInstall {
		return &fleet.HostAndroidSoftwareInstall{HostID: hostID, AdamID: "com.example.one", InstallType: android.AppStatusAvailable, VPPAppTeamID: new(uint(10)), Status: fleet.AndroidSoftwareInstallStatusVerified}
	}
	setupAppInstall := func(hostID uint) *fleet.HostAndroidSoftwareInstall {
		return &fleet.HostAndroidSoftwareInstall{HostID: hostID, AdamID: "com.example.setup", InstallType: android.AppStatusPreinstalled, VPPAppTeamID: new(uint(11)), Status: fleet.AndroidSoftwareInstallStatusVerified}
	}

	type removalTestState struct {
		hosts               []*fleet.Host
		installs            []*fleet.HostAndroidSoftwareInstall
		appsInScopeByHostID map[uint][]fleet.VPPAppTeam
		profilesToSend      []*fleet.MDMAndroidProfilePayload
		patchErr            error
		removeErr           error

		patchOpts           []androidmgmt.PoliciesPatchOpts
		patchedInstallTypes map[string]string
		removedPackages     []string
		upserted            []fleet.HostAndroidSoftwareInstall
		removed             []fleet.HostAndroidSoftwareInstall
	}
	state := &removalTestState{}

	ds := new(mock.Store)
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{AndroidEnabledAndConfigured: true}}, nil
	}
	ds.GetEnterpriseFunc = func(ctx context.Context) (*android.Enterprise, error) {
		return &android.Enterprise{EnterpriseID: "test"}, nil
	}
	ds.ListAndroidHostsOnHostPolicyFunc = func(ctx context.Context) ([]*fleet.Host, error) {
		return state.hosts, nil
	}
	ds.ListAndroidAppsInScopeForHostsFunc = func(ctx context.Context, hostIDs []uint) (map[uint][]fleet.VPPAppTeam, error) {
		return state.appsInScopeByHostID, nil
	}
	ds.ListHostMDMAndroidVPPAppsFromSetupExperienceFunc = func(ctx context.Context, hostIDs []uint) (map[uint][]*fleet.HostAndroidVPPSoftwareInstall, error) {
		return nil, nil
	}
	ds.ListHostAndroidSoftwareInstallsFunc = func(ctx context.Context, hostIDs []uint) (map[uint]map[string]*fleet.HostAndroidSoftwareInstall, error) {
		installsByHostID := make(map[uint]map[string]*fleet.HostAndroidSoftwareInstall)
		for _, install := range state.installs {
			if installsByHostID[install.HostID] == nil {
				installsByHostID[install.HostID] = make(map[string]*fleet.HostAndroidSoftwareInstall)
			}
			installsByHostID[install.HostID][install.AdamID] = install
		}
		return installsByHostID, nil
	}
	ds.GetAndroidAppStoreAppVersionsByIDFunc = func(ctx context.Context) (map[uint]*fleet.VPPAppStoreApp, error) {
		return map[uint]*fleet.VPPAppStoreApp{10: {VPPAppsTeamsID: 10}, 11: {VPPAppsTeamsID: 11}}, nil
	}
	ds.BulkUpsertHostAndroidSoftwareInstallsFunc = func(ctx context.Context, installs []fleet.HostAndroidSoftwareInstall, removedInstalls []fleet.HostAndroidSoftwareInstall) error {
		state.upserted = append(state.upserted, installs...)
		state.removed = append(state.removed, removedInstalls...)
		return nil
	}
	ds.NewAndroidPolicyRequestFunc = func(ctx context.Context, req *android.MDMAndroidPolicyRequest) error {
		return nil
	}
	ds.AndroidHostLiteByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.AndroidHost, error) {
		return &fleet.AndroidHost{Host: &fleet.Host{UUID: hostUUID}, Device: &android.Device{AppliedPolicyID: new(hostUUID)}}, nil
	}
	ds.GetEnrollSecretsFunc = func(ctx context.Context, teamID *uint) ([]*fleet.EnrollSecret, error) {
		return []*fleet.EnrollSecret{{Secret: "secret"}}, nil
	}
	ds.ListCertificateTemplatesForHostsFunc = func(ctx context.Context, hostUUIDs []string) ([]fleet.CertificateTemplateForHost, error) {
		return nil, nil
	}
	ds.SetHostAndroidSoftwareInstallsNeedsResendFunc = func(ctx context.Context, hostIDs []uint, builtAfter *time.Time, adamID *string) error {
		return nil
	}
	ds.ListAndroidHostUUIDsWithPendingCertificateTemplatesFunc = func(ctx context.Context, afterHostUUID string, limit int) ([]string, error) {
		return nil, nil
	}
	ds.ListAndroidFleetDefaultPolicyProfilesFunc = func(ctx context.Context, teamID *uint) ([]*fleet.MDMAndroidConfigProfile, error) {
		return nil, nil
	}
	ds.GetAndroidFleetDefaultPolicyChecksumsFunc = func(ctx context.Context) (map[uint][]byte, error) {
		return nil, nil
	}
	ds.ListAndroidFleetDefaultPolicyDeletedFleetsFunc = func(ctx context.Context) ([]uint, error) {
		return nil, nil
	}
	ds.GetMDMAndroidReconcileCursorFunc = func(ctx context.Context) (string, error) {
		return "", nil
	}
	ds.SetMDMAndroidReconcileCursorFunc = func(ctx context.Context, cursor string) error {
		return nil
	}
	ds.GetMDMAndroidProfilesWriteTimeFunc = func(ctx context.Context) (time.Time, error) {
		return time.Now(), nil
	}
	ds.ListMDMAndroidProfilesToSendFunc = func(ctx context.Context, cursor string, batchSize int) ([]*fleet.MDMAndroidProfilePayload, []*fleet.MDMAndroidProfilePayload, error) {
		return state.profilesToSend, nil, nil
	}
	ds.GetMDMAndroidProfilesContentsFunc = func(ctx context.Context, uuids []string) (map[string]json.RawMessage, error) {
		contents := make(map[string]json.RawMessage, len(uuids))
		for _, profileUUID := range uuids {
			contents[profileUUID] = json.RawMessage(`{"cameraDisabled": true}`)
		}
		return contents, nil
	}
	ds.BulkUpsertMDMAndroidHostProfilesUnlessResetSinceFunc = func(ctx context.Context, payload []*fleet.MDMAndroidProfilePayload, since time.Time) error {
		return nil
	}

	client := &android_mock.Client{}
	client.EnterprisesPoliciesPatchFunc = func(ctx context.Context, policyName string, policy *androidmanagement.Policy, opts androidmgmt.PoliciesPatchOpts) (*androidmanagement.Policy, error) {
		// fail the test if a patch is sent after a removal, because the device would then keep the removed apps
		require.False(t, client.EnterprisesPoliciesRemovePolicyApplicationsFuncInvoked)
		state.patchOpts = append(state.patchOpts, opts)
		if state.patchedInstallTypes == nil {
			state.patchedInstallTypes = make(map[string]string)
		}
		for _, app := range policy.Applications {
			state.patchedInstallTypes[app.PackageName] = app.InstallType
		}
		if state.patchErr != nil {
			return nil, state.patchErr
		}
		return &androidmanagement.Policy{Version: 5}, nil
	}
	client.EnterprisesPoliciesRemovePolicyApplicationsFunc = func(ctx context.Context, policyName string, packageNames []string) (*androidmanagement.Policy, error) {
		state.removedPackages = append(state.removedPackages, packageNames...)
		if state.removeErr != nil {
			return nil, state.removeErr
		}
		return &androidmanagement.Policy{Version: 6}, nil
	}
	retryCounter := &appReconcilerRetryCounter{state: &androidAppReconcileState{}}
	reconcile := func() error {
		client.EnterprisesPoliciesPatchFuncInvoked = false
		client.EnterprisesPoliciesRemovePolicyApplicationsFuncInvoked = false
		*retryCounter.state = androidAppReconcileState{}
		return ReconcileProfilesWithClient(t.Context(), ds, slog.New(slog.DiscardHandler), "", client, config.AndroidAgentConfig{Package: "com.fleetdm.agent", SigningSHA256: "abc123def456"}, 0, retryCounter)
	}

	t.Run("a deleted setup experience app and a new app go in one patch before the setup experience app is removed", func(t *testing.T) {
		*state = removalTestState{
			hosts:               []*fleet.Host{hostA},
			installs:            []*fleet.HostAndroidSoftwareInstall{setupAppInstall(hostA.ID), agentInstall(hostA.ID)},
			appsInScopeByHostID: map[uint][]fleet.VPPAppTeam{hostA.ID: {appOne}},
		}

		// run the cron, the setup experience app should be patched as preinstalled and then removed
		err := reconcile()
		require.NoError(t, err)
		require.True(t, client.EnterprisesPoliciesPatchFuncInvoked)
		require.True(t, client.EnterprisesPoliciesRemovePolicyApplicationsFuncInvoked)
		require.Equal(t, map[string]string{
			"com.example.one":   android.AppStatusAvailable,
			"com.example.setup": android.AppStatusPreinstalled,
			"com.fleetdm.agent": android.AppStatusForceInstalled,
		}, state.patchedInstallTypes)
		require.Equal(t, []string{"com.example.setup"}, state.removedPackages)
		require.Len(t, state.upserted, 2)
		require.Equal(t, "com.example.one", state.upserted[0].AdamID)
		require.Equal(t, fleet.AndroidSoftwareInstallStatusPending, state.upserted[0].Status)
		require.Equal(t, "com.fleetdm.agent", state.upserted[1].AdamID)
		require.Len(t, state.removed, 1)
		require.Equal(t, "com.example.setup", state.removed[0].AdamID)
	})

	t.Run("an app out of scope with no other app changes sends only the removal", func(t *testing.T) {
		*state = removalTestState{
			hosts:    []*fleet.Host{hostA},
			installs: []*fleet.HostAndroidSoftwareInstall{appOneInstall(hostA.ID), agentInstall(hostA.ID)},
		}

		// run the cron, the app should be removed without a patch
		err := reconcile()
		require.NoError(t, err)
		require.False(t, client.EnterprisesPoliciesPatchFuncInvoked)
		require.True(t, client.EnterprisesPoliciesRemovePolicyApplicationsFuncInvoked)
		require.Equal(t, []string{"com.example.one"}, state.removedPackages)
		require.Empty(t, state.upserted)
		require.Len(t, state.removed, 1)
		require.Equal(t, "com.example.one", state.removed[0].AdamID)
	})

	t.Run("profile changes and an app out of scope with no other app changes patch only the profiles before the app is removed", func(t *testing.T) {
		*state = removalTestState{
			hosts:          []*fleet.Host{hostA},
			installs:       []*fleet.HostAndroidSoftwareInstall{appOneInstall(hostA.ID), agentInstall(hostA.ID)},
			profilesToSend: []*fleet.MDMAndroidProfilePayload{{HostUUID: "host-a", ProfileUUID: "profile-1", ProfileName: "Profile 1"}},
		}

		// run the cron, the profiles patch should leave the policy's apps unchanged and the app should be removed after it
		err := reconcile()
		require.NoError(t, err)
		require.True(t, client.EnterprisesPoliciesRemovePolicyApplicationsFuncInvoked)
		require.Equal(t, []androidmgmt.PoliciesPatchOpts{{ExcludeApps: true}}, state.patchOpts)
		require.Empty(t, state.patchedInstallTypes)
		require.Equal(t, []string{"com.example.one"}, state.removedPackages)
		require.Len(t, state.removed, 1)
		require.Equal(t, "com.example.one", state.removed[0].AdamID)
	})

	t.Run("a rejected patch sends no removal and sets the app out of scope to request failed", func(t *testing.T) {
		*state = removalTestState{
			hosts:               []*fleet.Host{hostA},
			installs:            []*fleet.HostAndroidSoftwareInstall{setupAppInstall(hostA.ID), agentInstall(hostA.ID)},
			appsInScopeByHostID: map[uint][]fleet.VPPAppTeam{hostA.ID: {appOne}},
			patchErr:            &googleapi.Error{Code: http.StatusBadRequest},
		}

		// reject the patch, no removal should be sent
		err := reconcile()
		require.NoError(t, err)
		require.True(t, client.EnterprisesPoliciesPatchFuncInvoked)
		require.False(t, client.EnterprisesPoliciesRemovePolicyApplicationsFuncInvoked)
		require.Empty(t, state.removed)
		require.Len(t, state.upserted, 3)
		require.Equal(t, "com.example.one", state.upserted[0].AdamID)
		require.Equal(t, fleet.AndroidSoftwareInstallStatusRequestFailed, state.upserted[0].Status)
		require.Equal(t, "com.fleetdm.agent", state.upserted[1].AdamID)
		require.Equal(t, fleet.AndroidSoftwareInstallStatusRequestFailed, state.upserted[1].Status)
		require.Equal(t, "com.example.setup", state.upserted[2].AdamID)
		require.Equal(t, fleet.AndroidSoftwareInstallStatusRequestFailed, state.upserted[2].Status)
	})

	t.Run("a rejected removal sets only the removed app to request failed", func(t *testing.T) {
		*state = removalTestState{
			hosts:               []*fleet.Host{hostA},
			installs:            []*fleet.HostAndroidSoftwareInstall{setupAppInstall(hostA.ID), agentInstall(hostA.ID)},
			appsInScopeByHostID: map[uint][]fleet.VPPAppTeam{hostA.ID: {appOne}},
			removeErr:           &googleapi.Error{Code: http.StatusBadRequest},
		}

		// reject the removal, the patched apps should still be saved as pending
		err := reconcile()
		require.NoError(t, err)
		require.True(t, client.EnterprisesPoliciesRemovePolicyApplicationsFuncInvoked)
		require.Equal(t, []string{"com.example.setup"}, state.removedPackages)
		require.Empty(t, state.removed)
		require.Len(t, state.upserted, 3)
		require.Equal(t, "com.example.one", state.upserted[0].AdamID)
		require.Equal(t, fleet.AndroidSoftwareInstallStatusPending, state.upserted[0].Status)
		require.Equal(t, new(int64(5)), state.upserted[0].InPolicyVersion)
		require.Equal(t, "com.fleetdm.agent", state.upserted[1].AdamID)
		require.Equal(t, fleet.AndroidSoftwareInstallStatusPending, state.upserted[1].Status)
		require.Equal(t, "com.example.setup", state.upserted[2].AdamID)
		require.Equal(t, fleet.AndroidSoftwareInstallStatusRequestFailed, state.upserted[2].Status)
		require.Nil(t, state.upserted[2].InPolicyVersion)
	})

	t.Run("a quota error on the removal stops the run and leaves the removed app unsaved", func(t *testing.T) {
		*state = removalTestState{
			hosts:               []*fleet.Host{hostA, hostB},
			installs:            []*fleet.HostAndroidSoftwareInstall{appOneInstall(hostA.ID), agentInstall(hostA.ID)},
			appsInScopeByHostID: map[uint][]fleet.VPPAppTeam{hostB.ID: {appOne}},
			removeErr:           &googleapi.Error{Code: http.StatusTooManyRequests},
		}

		// return a quota error on host A's removal, host B should get no patch
		err := reconcile()
		require.NoError(t, err)
		require.True(t, client.EnterprisesPoliciesRemovePolicyApplicationsFuncInvoked)
		require.False(t, client.EnterprisesPoliciesPatchFuncInvoked)
		require.Empty(t, state.upserted)
		require.Empty(t, state.removed)
	})
	t.Run("a quota error on a retried removal doesn't increase the host's retry count", func(t *testing.T) {
		requestFailedAppOneInstall := appOneInstall(hostA.ID)
		requestFailedAppOneInstall.Status = fleet.AndroidSoftwareInstallStatusRequestFailed
		*state = removalTestState{
			hosts:     []*fleet.Host{hostA},
			installs:  []*fleet.HostAndroidSoftwareInstall{requestFailedAppOneInstall, agentInstall(hostA.ID)},
			removeErr: &googleapi.Error{Code: http.StatusTooManyRequests},
		}

		// return a quota error on the retried removal, the host's retry count should not increase
		err := reconcile()
		require.NoError(t, err)
		require.True(t, client.EnterprisesPoliciesPatchFuncInvoked)
		require.True(t, client.EnterprisesPoliciesRemovePolicyApplicationsFuncInvoked)
		require.Zero(t, retryCounter.state.recordedRetries)
		require.Empty(t, state.removed)
	})
}
