package service

import (
	"context"
	"log/slog"
	"testing"
	"time"

	activity_api "github.com/fleetdm/fleet/v4/server/activity/api"
	hostctx "github.com/fleetdm/fleet/v4/server/contexts/host"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/stretchr/testify/require"
)

const (
	storeResultTitleID      = uint(100)
	storeResultVPPAppTeamID = uint(5)
	storeResultPolicyID     = uint(7)
)

type storeResultEnv struct {
	svc        *Service
	ds         *mock.Store
	host       *fleet.Host
	result     *fleet.HostSoftwareInstallerResult
	activities []activity_api.ActivityDetails
	requeued   []fleet.HostSoftwareInstallOptions
	runCounts  []activity_api.ActivityDetails
}

// newStoreResultEnv mocks a Windows host whose install row is the Microsoft Store install in result.
func newStoreResultEnv(t *testing.T, result *fleet.HostSoftwareInstallerResult) *storeResultEnv {
	ds := new(mock.Store)
	opts := &TestServerOpts{}
	svc, _ := newTestService(t, ds, nil, nil, opts)
	env := &storeResultEnv{
		svc:    svc.(validationMiddleware).Service.(*Service),
		ds:     ds,
		host:   &fleet.Host{ID: 1, Platform: "windows", OsqueryHostID: new("osquery-id"), TeamID: new(uint(1))},
		result: result,
	}

	opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, act activity_api.ActivityDetails) error {
		env.activities = append(env.activities, act)
		return nil
	}
	ds.GetSoftwareInstallResultsFunc = func(ctx context.Context, installUUID string) (*fleet.HostSoftwareInstallerResult, error) {
		return env.result, nil
	}
	ds.MaybeUpdateSetupExperienceSoftwareInstallStatusFunc = func(ctx context.Context, hostUUID, executionID string, status fleet.SetupExperienceStatusResultStatus) (bool, error) {
		return false, nil
	}
	ds.SetHostSoftwareInstallResultFunc = func(ctx context.Context, result *fleet.HostSoftwareInstallResultPayload, attemptNumber *int) (bool, error) {
		env.result.AttemptNumber = attemptNumber
		return false, nil
	}
	ds.CountHostStoreAppInstallAttemptsFunc = func(ctx context.Context, hostID, vppAppTeamID, policyID uint) (int, error) {
		require.Equal(t, storeResultVPPAppTeamID, vppAppTeamID)
		return 1, nil
	}
	ds.CountRecentPolicyStoreAppInstallAttemptsFunc = func(ctx context.Context, hostID, vppAppTeamID uint, window time.Duration) (int, error) {
		return 0, nil
	}
	ds.GetSoftwareTitleDisplayNameFunc = func(ctx context.Context, teamID *uint, titleID uint) (*string, error) {
		return nil, nil
	}
	ds.UpdateHostRefetchRequestedFunc = func(ctx context.Context, hostID uint, value bool) error {
		return nil
	}
	ds.PolicyLiteFunc = func(ctx context.Context, id uint) (*fleet.PolicyLite, error) {
		return &fleet.PolicyLite{ID: id, Name: "Install ChatGPT"}, nil
	}
	ds.PolicyQueriesForHostFilteredFunc = func(ctx context.Context, host *fleet.Host, policyIDs []uint) (map[string]string, error) {
		return map[string]string{"1": "SELECT 1;"}, nil
	}
	ds.IsPolicyFailingFunc = func(ctx context.Context, policyID, hostID uint) (bool, error) {
		return true, nil
	}
	ds.IncrementHostPolicyAutomationRunCountFunc = func(ctx context.Context, policyID, hostID uint, act fleet.ActivityDetails, succeeded bool) error {
		env.runCounts = append(env.runCounts, act)
		return nil
	}
	ds.InsertMicrosoftStoreAppInstallRequestFunc = func(ctx context.Context, hostID, vppAppTeamID uint, opts fleet.HostSoftwareInstallOptions) (string, error) {
		require.Equal(t, storeResultVPPAppTeamID, vppAppTeamID)
		env.requeued = append(env.requeued, opts)
		return "retry-uuid", nil
	}
	ds.InsertSoftwareInstallRequestFunc = func(ctx context.Context, hostID, softwareInstallerID uint, opts fleet.HostSoftwareInstallOptions) (string, error) {
		t.Fatal("a Microsoft Store install must not requeue as a package")
		return "", nil
	}
	return env
}

func storeInstallResult(policyID *uint, attempt *int) *fleet.HostSoftwareInstallerResult {
	return &fleet.HostSoftwareInstallerResult{
		InstallUUID:     "install-uuid",
		SoftwareTitle:   "ChatGPT",
		SoftwareTitleID: new(storeResultTitleID),
		VPPAppTeamID:    new(storeResultVPPAppTeamID),
		AppStoreID:      new("9NT1R1C2HH7J"),
		VersionName:     new("Production"),
		HostID:          1,
		PolicyID:        policyID,
		AttemptNumber:   attempt,
	}
}

func (env *storeResultEnv) save(t *testing.T, exitCode int) {
	err := env.svc.SaveHostSoftwareInstallResult(hostctx.NewContext(t.Context(), env.host), &fleet.HostSoftwareInstallResultPayload{
		InstallUUID:           "install-uuid",
		InstallScriptExitCode: new(exitCode),
		InstallScriptOutput:   new("output"),
	})
	require.NoError(t, err)
}

func (env *storeResultEnv) requireOneAppStoreActivity(t *testing.T, status fleet.SoftwareInstallerStatus) fleet.ActivityInstalledAppStoreApp {
	require.Len(t, env.activities, 1)
	act, ok := env.activities[0].(fleet.ActivityInstalledAppStoreApp)
	require.True(t, ok, "got %T, want installed_app_store_app and never installed_software", env.activities[0])
	require.Equal(t, "install-uuid", act.InstallUUID)
	require.Empty(t, act.CommandUUID)
	require.Equal(t, "9NT1R1C2HH7J", act.AppStoreID)
	require.Equal(t, "windows", act.HostPlatform)
	require.Equal(t, "ChatGPT", act.SoftwareTitle)
	require.Equal(t, "Production", act.VersionName)
	require.Equal(t, string(status), act.Status)
	return act
}

func TestMicrosoftStoreInstallResult(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		env := newStoreResultEnv(t, storeInstallResult(nil, new(1)))
		env.save(t, 0)

		act := env.requireOneAppStoreActivity(t, fleet.SoftwareInstalled)
		require.Nil(t, act.PolicyID)
		require.False(t, act.MustActivateNextUpcomingActivity())
		require.Empty(t, env.requeued)
		require.True(t, env.ds.UpdateHostRefetchRequestedFuncInvoked)
	})

	t.Run("failure retries the same version", func(t *testing.T) {
		env := newStoreResultEnv(t, storeInstallResult(nil, new(1)))
		env.result.SelfService = true
		env.save(t, 1)

		env.requireOneAppStoreActivity(t, fleet.SoftwareInstallFailed)
		require.Len(t, env.requeued, 1)
		require.True(t, env.requeued[0].WithRetries)
		require.True(t, env.requeued[0].SelfService)
		require.Nil(t, env.requeued[0].PolicyID)
	})

	t.Run("last attempt doesn't retry", func(t *testing.T) {
		env := newStoreResultEnv(t, storeInstallResult(nil, new(fleet.MaxSoftwareInstallAttempts)))
		env.save(t, 1)

		env.requireOneAppStoreActivity(t, fleet.SoftwareInstallFailed)
		require.Empty(t, env.requeued)
	})

	t.Run("install without retries doesn't retry", func(t *testing.T) {
		env := newStoreResultEnv(t, storeInstallResult(nil, nil))
		env.save(t, 1)

		env.requireOneAppStoreActivity(t, fleet.SoftwareInstallFailed)
		require.Empty(t, env.requeued)
	})

	t.Run("policy failure counts Store attempts and retries", func(t *testing.T) {
		env := newStoreResultEnv(t, storeInstallResult(new(storeResultPolicyID), nil))
		env.save(t, 1)

		require.True(t, env.ds.CountHostStoreAppInstallAttemptsFuncInvoked)
		require.False(t, env.ds.CountHostSoftwareInstallAttemptsFuncInvoked)
		act := env.requireOneAppStoreActivity(t, fleet.SoftwareInstallFailed)
		require.Equal(t, storeResultPolicyID, *act.PolicyID)
		require.Equal(t, "Install ChatGPT", *act.PolicyName)
		require.Len(t, env.requeued, 1)
		require.Equal(t, storeResultPolicyID, *env.requeued[0].PolicyID)
		require.Len(t, env.runCounts, 1)
		require.IsType(t, fleet.ActivityInstalledAppStoreApp{}, env.runCounts[0])
	})

	t.Run("policy retries stop at the cap", func(t *testing.T) {
		env := newStoreResultEnv(t, storeInstallResult(new(storeResultPolicyID), nil))
		env.ds.CountHostStoreAppInstallAttemptsFunc = func(ctx context.Context, hostID, vppAppTeamID, policyID uint) (int, error) {
			return fleet.MaxPolicyAutomationRetries, nil
		}
		env.save(t, 1)

		env.requireOneAppStoreActivity(t, fleet.SoftwareInstallFailed)
		require.Empty(t, env.requeued)
	})

	t.Run("policy retries stop at the attempt limit", func(t *testing.T) {
		env := newStoreResultEnv(t, storeInstallResult(new(storeResultPolicyID), nil))
		env.ds.CountRecentPolicyStoreAppInstallAttemptsFunc = func(ctx context.Context, hostID, vppAppTeamID uint, window time.Duration) (int, error) {
			return fleet.MaxPolicyAutomationInstallAttempts, nil
		}
		env.save(t, 1)

		env.requireOneAppStoreActivity(t, fleet.SoftwareInstallFailed)
		require.Empty(t, env.requeued)
	})

	t.Run("deleted version", func(t *testing.T) {
		env := newStoreResultEnv(t, storeInstallResult(nil, new(1)))
		env.result.AppStoreID = new("")
		env.result.VersionName = nil
		env.save(t, 0)

		require.Len(t, env.activities, 1)
		act := env.activities[0].(fleet.ActivityInstalledAppStoreApp)
		require.Empty(t, act.AppStoreID)
		require.Empty(t, act.VersionName)
	})
}

func TestMicrosoftStoreRetryNilSafety(t *testing.T) {
	ds := new(mock.Store)
	svc := &Service{ds: ds, logger: slog.New(slog.DiscardHandler)}
	host := &fleet.Host{ID: 1}
	neither := &fleet.HostSoftwareInstallerResult{PolicyID: new(storeResultPolicyID), AttemptNumber: new(1)}

	attempt, err := svc.getSoftwareInstallerAttemptNumber(t.Context(), host, neither)
	require.NoError(t, err)
	require.Nil(t, attempt)

	shouldRetry, err := svc.shouldRetryPolicyAutomationSoftwareInstall(t.Context(), host, neither)
	require.NoError(t, err)
	require.False(t, shouldRetry)

	require.Error(t, svc.retrySoftwareInstall(t.Context(), host, neither, false))
	require.False(t, ds.InsertSoftwareInstallRequestFuncInvoked)
	require.False(t, ds.InsertMicrosoftStoreAppInstallRequestFuncInvoked)
}

func TestMicrosoftStoreUninstallResult(t *testing.T) {
	for _, tc := range []struct {
		name        string
		appStoreID  *string
		versionName string
		exitCode    int
		wantStatus  string
	}{
		{name: "store success", appStoreID: new("9NT1R1C2HH7J"), versionName: "Production", exitCode: 0, wantStatus: "uninstalled"},
		{name: "store failure", appStoreID: new("9NT1R1C2HH7J"), versionName: "Production", exitCode: 1, wantStatus: "failed"},
		{name: "store deleted version", appStoreID: new(""), exitCode: 0, wantStatus: "uninstalled"},
		{name: "package", appStoreID: nil, exitCode: 0, wantStatus: "uninstalled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ds := new(mock.Store)
			opts := &TestServerOpts{SkipCreateTestUsers: true}
			svc, ctx := newTestService(t, ds, nil, nil, opts)
			var activities []activity_api.ActivityDetails
			opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, act activity_api.ActivityDetails) error {
				activities = append(activities, act)
				return nil
			}
			ds.GetHostScriptExecutionResultFunc = func(ctx context.Context, execID string) (*fleet.HostScriptResult, error) {
				return nil, newNotFoundError()
			}
			ds.SetHostScriptExecutionResultFunc = func(ctx context.Context, result *fleet.HostScriptResultPayload, attemptNumber *int) (*fleet.HostScriptResult, string, error) {
				return &fleet.HostScriptResult{HostID: 1, ExecutionID: "exec-id", ExitCode: new(int64(tc.exitCode))}, "uninstall", nil
			}
			ds.GetDetailsForUninstallFromExecutionIDFunc = func(ctx context.Context, executionID string) (string, *string, bool, *string, string, error) {
				return "ChatGPT", nil, true, tc.appStoreID, tc.versionName, nil
			}
			ds.UpdateHostRefetchRequestedFunc = func(ctx context.Context, hostID uint, value bool) error {
				return nil
			}

			hostCtx := hostctx.NewContext(ctx, &fleet.Host{ID: 1, Platform: "windows"})
			require.NoError(t, svc.SaveHostScriptResult(hostCtx, &fleet.HostScriptResultPayload{ExecutionID: "exec-id", ExitCode: tc.exitCode}))

			require.Len(t, activities, 1)
			if tc.appStoreID == nil {
				require.IsType(t, fleet.ActivityTypeUninstalledSoftware{}, activities[0])
				return
			}
			act, ok := activities[0].(fleet.ActivityUninstalledAppStoreApp)
			require.True(t, ok, "got %T", activities[0])
			require.Equal(t, "exec-id", act.ExecutionID)
			require.Equal(t, *tc.appStoreID, act.AppStoreID)
			require.Equal(t, "windows", act.HostPlatform)
			require.Equal(t, tc.wantStatus, act.Status)
			require.True(t, act.SelfService)
			require.Equal(t, "ChatGPT", act.SoftwareTitle)
			require.Equal(t, tc.versionName, act.VersionName)
		})
	}
}

func TestMicrosoftStorePolicyAutomation(t *testing.T) {
	type setup struct {
		pending, recent map[uint]struct{}
		continuous      bool
		newlyFailing    bool
		twoPolicies     bool
		wantInstalls    int
	}
	run := func(t *testing.T, s setup) {
		ds := new(mock.Store)
		svc, ctx := newTestService(t, ds, nil, nil)
		svcImpl := svc.(validationMiddleware).Service.(*Service)
		svcImpl.EnterpriseOverrides = &fleet.EnterpriseOverrides{
			CheckCanInstallVPPApps: func(ctx context.Context, appleDevice bool, host *fleet.Host) error {
				t.Fatal("a Windows host must not reach the Apple VPP checks")
				return nil
			},
		}

		policies := []fleet.PolicyVPPData{{ID: 1, AdamID: "9NT1R1C2HH7J", Platform: fleet.WindowsPlatform, ContinuousAutomationsEnabled: s.continuous}}
		if s.twoPolicies {
			policies = append(policies, fleet.PolicyVPPData{ID: 2, AdamID: "9NT1R1C2HH7J", Platform: fleet.WindowsPlatform, ContinuousAutomationsEnabled: s.continuous})
		}
		ds.GetPoliciesWithAssociatedVPPFunc = func(ctx context.Context, teamID uint, policyIDs []uint) ([]fleet.PolicyVPPData, error) {
			return policies, nil
		}
		ds.HostLiteFunc = func(ctx context.Context, id uint) (*fleet.Host, error) {
			return &fleet.Host{ID: id, Platform: "windows", TeamID: new(uint(1))}, nil
		}
		ds.MapStoreAppTitlesPendingFunc = func(ctx context.Context, hostID uint) (map[uint]struct{}, error) {
			return s.pending, nil
		}
		ds.MapStoreAppTitlesRecentlyInstalledFunc = func(ctx context.Context, hostID uint, seconds int) (map[uint]struct{}, error) {
			return s.recent, nil
		}
		ds.ListHostAppStoreAppVersionsFunc = func(ctx context.Context, host *fleet.Host) (map[uint]*fleet.HostAppStoreAppVersion, error) {
			return map[uint]*fleet.HostAppStoreAppVersion{storeResultTitleID: {VPPAppTeamID: storeResultVPPAppTeamID, InScope: true}}, nil
		}
		ds.GetVPPAppMetadataByAdamIDPlatformTeamIDFunc = func(ctx context.Context, adamID string, platform fleet.InstallableDevicePlatform, teamID *uint) (*fleet.VPPApp, error) {
			return &fleet.VPPApp{TitleID: storeResultTitleID}, nil
		}
		ds.GetVPPAppByTeamAndTitleIDFunc = func(ctx context.Context, teamID *uint, titleID, vppAppTeamID uint) (*fleet.VPPApp, error) {
			return &fleet.VPPApp{TitleID: titleID,
				AdamID: "9NT1R1C2HH7J", Platform: fleet.WindowsPlatform, AppTeamID: vppAppTeamID}, nil
		}
		ds.CountRecentPolicyStoreAppInstallAttemptsFunc = func(ctx context.Context, hostID, vppAppTeamID uint, window time.Duration) (int, error) {
			return 0, nil
		}
		var resets [][]uint
		ds.ResetPolicyAutomationRetryAttemptsForHostFunc = func(ctx context.Context, hostID uint, policyIDs []uint) error {
			resets = append(resets, policyIDs)
			return nil
		}
		var installs []fleet.HostSoftwareInstallOptions
		ds.InsertMicrosoftStoreAppInstallRequestFunc = func(ctx context.Context, hostID, vppAppTeamID uint, opts fleet.HostSoftwareInstallOptions) (string, error) {
			require.Equal(t, storeResultVPPAppTeamID, vppAppTeamID)
			installs = append(installs, opts)
			return "install-uuid", nil
		}

		results := map[uint]*bool{1: new(false), 2: new(false)}
		newFailing := map[uint]struct{}{}
		if s.newlyFailing {
			newFailing = map[uint]struct{}{1: {}, 2: {}}
		}
		require.NoError(t, svcImpl.processVPPForNewlyFailingPolicies(ctx, 1, new(uint(1)), "windows", results, newFailing))

		require.Len(t, installs, s.wantInstalls)
		for _, opts := range installs {
			require.Equal(t, uint(1), *opts.PolicyID)
			require.False(t, opts.SelfService)
		}
		require.False(t, ds.MapAdamIDsPendingInstallFuncInvoked)
		require.False(t, ds.InsertHostVPPSoftwareInstallFuncInvoked)
		// a continuous re-fire restarts the retry sequence of the policy that queued the install
		if s.continuous && s.wantInstalls > 0 {
			require.Equal(t, [][]uint{{1}}, resets)
		} else {
			require.Empty(t, resets)
		}
	}

	t.Run("newly failing queues an install", func(t *testing.T) {
		run(t, setup{newlyFailing: true, wantInstalls: 1})
	})
	t.Run("two policies on one app queue one install", func(t *testing.T) {
		run(t, setup{newlyFailing: true, twoPolicies: true, wantInstalls: 1})
	})
	t.Run("pending install or uninstall", func(t *testing.T) {
		run(t, setup{newlyFailing: true, pending: map[uint]struct{}{storeResultTitleID: {}}, wantInstalls: 0})
	})
	t.Run("continuous failure after a recent success is on cooldown", func(t *testing.T) {
		run(t, setup{continuous: true, recent: map[uint]struct{}{storeResultTitleID: {}}, wantInstalls: 0})
	})
	t.Run("continuous failure without a recent success installs", func(t *testing.T) {
		run(t, setup{continuous: true, wantInstalls: 1})
	})
}

func TestMicrosoftStoreSetupExperienceStatusIsValid(t *testing.T) {
	windows, ios := string(fleet.WindowsPlatform), string(fleet.IOSPlatform)
	for _, tc := range []struct {
		name    string
		row     fleet.SetupExperienceStatusResult
		wantErr bool
	}{
		{name: "windows with install execution", row: fleet.SetupExperienceStatusResult{VPPAppTeamID: new(uint(1)), VPPAppPlatform: &windows, HostSoftwareInstallsExecutionID: new("x")}},
		{name: "windows pending", row: fleet.SetupExperienceStatusResult{VPPAppTeamID: new(uint(1)), VPPAppPlatform: &windows}},
		{name: "windows with command", row: fleet.SetupExperienceStatusResult{VPPAppTeamID: new(uint(1)), VPPAppPlatform: &windows, NanoCommandUUID: new("x")}, wantErr: true},
		{name: "windows with script", row: fleet.SetupExperienceStatusResult{VPPAppTeamID: new(uint(1)), VPPAppPlatform: &windows, ScriptExecutionID: new("x")}, wantErr: true},
		{name: "apple with command", row: fleet.SetupExperienceStatusResult{VPPAppTeamID: new(uint(1)), VPPAppPlatform: &ios, NanoCommandUUID: new("x")}},
		{name: "apple with install execution", row: fleet.SetupExperienceStatusResult{VPPAppTeamID: new(uint(1)), VPPAppPlatform: &ios, HostSoftwareInstallsExecutionID: new("x")}, wantErr: true},
		{name: "unknown platform with install execution", row: fleet.SetupExperienceStatusResult{VPPAppTeamID: new(uint(1)), HostSoftwareInstallsExecutionID: new("x")}, wantErr: true},
		{name: "windows policy gated", row: fleet.SetupExperienceStatusResult{VPPAppTeamID: new(uint(1)), VPPAppPlatform: &windows, PolicyGated: true}, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.row.IsValid()
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}
