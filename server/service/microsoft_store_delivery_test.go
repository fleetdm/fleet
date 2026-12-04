package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/stretchr/testify/require"
)

const (
	testStoreID = "9PLM9XGG6VKS"
	testPFN     = "OpenAI.ChatGPT-Desktop_2p2nqsd0c76g0"
)

func TestGetSoftwareInstallDetailsMicrosoftStore(t *testing.T) {
	host := &fleet.Host{ID: 42, UUID: "ABC-123", Platform: "windows", OsqueryHostID: new("osquery-42")}

	newSvcAndCtx := func(t *testing.T, storeID, pfn string) (fleet.Service, context.Context, *mock.Store) {
		ds := new(mock.Store)
		lic := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
		svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: lic, SkipCreateTestUsers: true})
		ctx = test.HostContext(ctx, host)
		ds.GetSoftwareInstallDetailsFunc = func(ctx context.Context, executionID string) (*fleet.SoftwareInstallDetails, error) {
			return &fleet.SoftwareInstallDetails{
				HostID:            host.ID,
				ExecutionID:       executionID,
				InstallScript:     "$storeId = $MICROSOFT_STORE_ID",
				PostInstallScript: "$pfn = $PACKAGE_ID",
				UninstallScript:   "$pfn = $PACKAGE_ID; $host = '$FLEET_VAR_HOST_UUID'",
				VPPAppTeamID:      new(uint(7)),
				AppStoreID:        storeID,
				PackageFamilyName: pfn,
			}, nil
		}
		return svc, ctx, ds
	}

	t.Run("substitutes before Fleet variables", func(t *testing.T) {
		svc, ctx, _ := newSvcAndCtx(t, testStoreID, testPFN)
		details, err := svc.GetSoftwareInstallDetails(ctx, "install-1")
		require.NoError(t, err)
		require.Zero(t, details.InstallerID)
		require.Equal(t, "$storeId = '"+testStoreID+"'", details.InstallScript)
		require.Equal(t, "$pfn = '"+testPFN+"'", details.PostInstallScript)
		// Fleet variables still expand after substitution, as a PowerShell prelude on Windows
		require.True(t, strings.HasPrefix(details.UninstallScript, "$FLEET_VAR_HOST_UUID = "), details.UninstallScript)
		require.True(t, strings.HasSuffix(details.UninstallScript, "\r\n$pfn = '"+testPFN+"'; $host = '$FLEET_VAR_HOST_UUID'"), details.UninstallScript)
	})

	cases := map[string]struct{ storeID, pfn string }{
		"smart quote in Store ID":         {"9PLM9XGG6VK’", testPFN},
		"smart quote in family name":      {testStoreID, "OpenAI.ChatGPT’-Desktop_2p2nqsd0c76g0"},
		"wildcard in family name":         {testStoreID, "*_2p2nqsd0c76g0"},
		"wildcard in Store ID":            {"9PLM9XGG6VK*", testPFN},
		"empty after the version is gone": {"", ""},
	}
	for name, c := range cases {
		t.Run("rejects "+name, func(t *testing.T) {
			svc, ctx, ds := newSvcAndCtx(t, c.storeID, c.pfn)
			ds.GetSoftwareInstallResultsFunc = func(ctx context.Context, installUUID string) (*fleet.HostSoftwareInstallerResult, error) {
				return &fleet.HostSoftwareInstallerResult{InstallUUID: installUUID, HostID: host.ID, Status: fleet.SoftwareInstallPending}, nil
			}
			var saved *fleet.HostSoftwareInstallResultPayload
			ds.SetHostSoftwareInstallResultFunc = func(ctx context.Context, result *fleet.HostSoftwareInstallResultPayload, attemptNumber *int) (bool, error) {
				saved = result
				return false, nil
			}
			ds.MaybeUpdateSetupExperienceSoftwareInstallStatusFunc = func(ctx context.Context, hostUUID, executionID string, status fleet.SetupExperienceStatusResultStatus) (bool, error) {
				return false, nil
			}

			_, err := svc.GetSoftwareInstallDetails(ctx, "install-1")
			require.True(t, fleet.IsNotFound(err), "expected not-found, got: %v", err)

			// recorded as a failed install so the queue moves on
			require.NotNil(t, saved)
			require.Equal(t, fleet.ExitCodeFleetVarResolutionFailed, *saved.InstallScriptExitCode)
			require.Contains(t, *saved.InstallScriptOutput, "invalid Microsoft Store")
		})
	}
}

func TestGetHostScriptMicrosoftStore(t *testing.T) {
	host := &fleet.Host{ID: 42, UUID: "ABC-123", Platform: "windows"}

	newSvcAndCtx := func(t *testing.T, contents string) (fleet.Service, context.Context, *mock.Store) {
		ds := new(mock.Store)
		lic := &fleet.LicenseInfo{Tier: fleet.TierPremium, Expiration: time.Now().Add(24 * time.Hour)}
		svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: lic, SkipCreateTestUsers: true})
		ctx = test.HostContext(ctx, host)
		ds.GetHostScriptExecutionResultFunc = func(ctx context.Context, execID string) (*fleet.HostScriptResult, error) {
			return &fleet.HostScriptResult{HostID: host.ID, ExecutionID: execID, ScriptContents: contents}, nil
		}
		ds.ExpandEmbeddedSecretsFunc = func(ctx context.Context, document string) (string, error) { return document, nil }
		ds.ExpandCustomHostVitalsFunc = func(ctx context.Context, hostID uint, document string) (string, error) { return document, nil }
		return svc, ctx, ds
	}

	t.Run("substitutes a Store uninstall", func(t *testing.T) {
		svc, ctx, ds := newSvcAndCtx(t, "Remove $PACKAGE_ID $MICROSOFT_STORE_ID")
		ds.GetMicrosoftStoreAppForExecutionFunc = func(ctx context.Context, executionID string) (string, string, error) {
			require.Equal(t, "exec-1", executionID)
			return testStoreID, testPFN, nil
		}
		script, err := svc.GetHostScript(ctx, "exec-1")
		require.NoError(t, err)
		require.Equal(t, "Remove '"+testPFN+"' '"+testStoreID+"'", script.ScriptContents)
		require.Nil(t, script.ExitCode)
	})

	t.Run("leaves a script that isn't a Store one", func(t *testing.T) {
		svc, ctx, ds := newSvcAndCtx(t, "echo $PACKAGE_ID")
		ds.GetMicrosoftStoreAppForExecutionFunc = func(ctx context.Context, executionID string) (string, string, error) {
			return "", "", newNotFoundError()
		}
		script, err := svc.GetHostScript(ctx, "exec-1")
		require.NoError(t, err)
		require.Equal(t, "echo $PACKAGE_ID", script.ScriptContents)
	})

	t.Run("skips the lookup without a Store variable", func(t *testing.T) {
		svc, ctx, ds := newSvcAndCtx(t, "echo hello")
		script, err := svc.GetHostScript(ctx, "exec-1")
		require.NoError(t, err)
		require.Equal(t, "echo hello", script.ScriptContents)
		require.False(t, ds.GetMicrosoftStoreAppForExecutionFuncInvoked)
	})

	cases := map[string]struct{ storeID, pfn string }{
		"smart quote":            {testStoreID, "OpenAI.ChatGPT‘-Desktop_2p2nqsd0c76g0"},
		"wildcard":               {testStoreID, "OpenAI.*_2p2nqsd0c76g0"},
		"deleted version values": {"", ""},
	}
	for name, c := range cases {
		t.Run("records a failed result for "+name, func(t *testing.T) {
			svc, ctx, ds := newSvcAndCtx(t, "Remove $PACKAGE_ID")
			ds.GetMicrosoftStoreAppForExecutionFunc = func(ctx context.Context, executionID string) (string, string, error) {
				return c.storeID, c.pfn, nil
			}
			var saved *fleet.HostScriptResultPayload
			ds.SetHostScriptExecutionResultFunc = func(ctx context.Context, result *fleet.HostScriptResultPayload, attemptNumber *int) (*fleet.HostScriptResult, string, error) {
				saved = result
				exitCode := int64(result.ExitCode)
				return &fleet.HostScriptResult{HostID: result.HostID, ExecutionID: result.ExecutionID, Output: result.Output, ExitCode: &exitCode}, "", nil
			}
			ds.MaybeUpdateSetupExperienceScriptStatusFunc = func(ctx context.Context, hostUUID, executionID string, status fleet.SetupExperienceStatusResultStatus) (bool, error) {
				return false, nil
			}

			script, err := svc.GetHostScript(ctx, "exec-1")
			require.NoError(t, err)
			require.NotNil(t, saved)
			require.Equal(t, fleet.ExitCodeFleetVarResolutionFailed, saved.ExitCode)
			require.Contains(t, saved.Output, "invalid Microsoft Store")
			require.EqualValues(t, fleet.ExitCodeFleetVarResolutionFailed, *script.ExitCode)
		})
	}
}
