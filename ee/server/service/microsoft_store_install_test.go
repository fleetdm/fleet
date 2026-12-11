package service

import (
	"context"
	"testing"

	authz_ctx "github.com/fleetdm/fleet/v4/server/contexts/authz"
	"github.com/fleetdm/fleet/v4/server/contexts/viewer"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/stretchr/testify/require"
)

const (
	storeTitleID      = uint(100)
	storeVPPAppTeamID = uint(5)
)

type storeInstallMock struct {
	ds          *mock.Store
	installOpts *fleet.HostSoftwareInstallOptions
	uninstall   struct {
		called      bool
		vppAppTeam  uint
		selfService bool
	}
}

// newStoreInstallMock wires a fleet with one App Store app version of the given platform on the title, in scope for
// the host unless inScope is false.
func newStoreInstallMock(t *testing.T, host *fleet.Host, appPlatform fleet.InstallableDevicePlatform, selfService, inScope bool) (*Service, *storeInstallMock) {
	ds := new(mock.Store)
	svc := newTestService(t, ds)
	m := &storeInstallMock{ds: ds}

	ds.HostFunc = func(ctx context.Context, id uint) (*fleet.Host, error) { return host, nil }
	ds.GetInHouseAppMetadataByTeamAndTitleIDFunc = func(ctx context.Context, teamID *uint, titleID uint) (*fleet.SoftwareInstaller, error) {
		return nil, nil
	}
	ds.GetSoftwarePackagesByTeamAndTitleIDFunc = func(ctx context.Context, teamID *uint, titleID uint) ([]*fleet.SoftwareInstaller, error) {
		return nil, nil
	}
	ds.GetSoftwareInstallerMetadataByTeamAndTitleIDFunc = func(ctx context.Context, teamID *uint, titleID uint, withScriptContents bool) (*fleet.SoftwareInstaller, error) {
		return nil, &notFoundError{}
	}
	ds.ListHostAppStoreAppVersionsFunc = func(ctx context.Context, host *fleet.Host) (map[uint]*fleet.HostAppStoreAppVersion, error) {
		return map[uint]*fleet.HostAppStoreAppVersion{
			storeTitleID: {VPPAppTeamID: storeVPPAppTeamID, TitleID: storeTitleID, InScope: inScope},
		}, nil
	}
	ds.GetVPPAppByTeamAndTitleIDFunc = func(ctx context.Context, teamID *uint, titleID uint, vppAppTeamID uint) (*fleet.VPPApp, error) {
		require.Equal(t, storeVPPAppTeamID, vppAppTeamID)
		return &fleet.VPPApp{
			TitleID: storeTitleID,
			AdamID:  "9NT1R1C2HH7J", Platform: appPlatform,
			AppTeamID:   storeVPPAppTeamID,
			SelfService: selfService,
		}, nil
	}
	ds.MapStoreAppTitlesPendingFunc = func(ctx context.Context, hostID uint) (map[uint]struct{}, error) {
		return map[uint]struct{}{}, nil
	}
	ds.ResetNonPolicyStoreAppInstallAttemptsFunc = func(ctx context.Context, hostID, vppAppTeamID uint) error {
		return nil
	}
	ds.InsertMicrosoftStoreAppInstallRequestFunc = func(ctx context.Context, hostID, vppAppTeamID uint, opts fleet.HostSoftwareInstallOptions) (string, error) {
		require.Equal(t, host.ID, hostID)
		require.Equal(t, storeVPPAppTeamID, vppAppTeamID)
		m.installOpts = &opts
		return "install-uuid", nil
	}
	ds.InsertMicrosoftStoreAppUninstallRequestFunc = func(ctx context.Context, executionID string, hostID, vppAppTeamID uint, selfService bool) error {
		require.NotEmpty(t, executionID)
		m.uninstall.called = true
		m.uninstall.vppAppTeam = vppAppTeamID
		m.uninstall.selfService = selfService
		return nil
	}
	return svc, m
}

// requireNoAppleOrAndroidPath checks the request never reached CheckCanInstallVPPApps (which reads the app config) or
// the VPP install queue.
func (m *storeInstallMock) requireNoAppleOrAndroidPath(t *testing.T) {
	require.False(t, m.ds.AppConfigFuncInvoked)
	require.False(t, m.ds.IsHostConnectedToFleetMDMFuncInvoked)
	require.False(t, m.ds.InsertHostVPPSoftwareInstallFuncInvoked)
}

func storeAdminContext() context.Context {
	return viewer.NewContext(context.Background(), viewer.Viewer{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}})
}

func storeDeviceContext() context.Context {
	authzCtx := &authz_ctx.AuthorizationContext{}
	authzCtx.SetAuthnMethod(authz_ctx.AuthnDeviceToken)
	return authz_ctx.NewContext(context.Background(), authzCtx)
}

func storeHost(platform string) *fleet.Host {
	return &fleet.Host{ID: 1, Platform: platform, OrbitNodeKey: new("orbit-key"), TeamID: new(uint(1))}
}

func TestMicrosoftStoreInstallPlatformGuards(t *testing.T) {
	for _, platform := range []string{"darwin", "ios", "ipados", "android", "ubuntu", "chrome"} {
		t.Run("windows version on "+platform, func(t *testing.T) {
			svc, m := newStoreInstallMock(t, storeHost(platform), fleet.WindowsPlatform, true, true)

			err := svc.InstallSoftwareTitle(storeAdminContext(), 1, storeTitleID)
			require.ErrorContains(t, err, "Microsoft Store apps can be installed only on Windows hosts")
			require.False(t, m.ds.InsertMicrosoftStoreAppInstallRequestFuncInvoked)
			m.requireNoAppleOrAndroidPath(t)

			err = svc.SelfServiceInstallSoftwareTitle(context.Background(), storeHost(platform), storeTitleID)
			require.ErrorContains(t, err, "Microsoft Store apps can be installed only on Windows hosts")
			require.False(t, m.ds.InsertMicrosoftStoreAppInstallRequestFuncInvoked)
			m.requireNoAppleOrAndroidPath(t)
		})
	}

	for _, appPlatform := range []fleet.InstallableDevicePlatform{fleet.MacOSPlatform, fleet.IOSPlatform, fleet.AndroidPlatform} {
		t.Run(string(appPlatform)+" version on windows", func(t *testing.T) {
			svc, m := newStoreInstallMock(t, storeHost("windows"), appPlatform, true, true)

			err := svc.InstallSoftwareTitle(storeAdminContext(), 1, storeTitleID)
			require.ErrorContains(t, err, "can't be installed on Windows hosts")
			require.False(t, m.ds.InsertMicrosoftStoreAppInstallRequestFuncInvoked)
			m.requireNoAppleOrAndroidPath(t)
		})
	}

	t.Run("windows host without fleetd", func(t *testing.T) {
		host := storeHost("windows")
		host.OrbitNodeKey = nil
		svc, m := newStoreInstallMock(t, host, fleet.WindowsPlatform, true, true)

		err := svc.InstallSoftwareTitle(storeAdminContext(), 1, storeTitleID)
		require.ErrorContains(t, err, "Host doesn't have fleetd installed")
		require.False(t, m.ds.InsertMicrosoftStoreAppInstallRequestFuncInvoked)
	})
}

func TestMicrosoftStoreInstall(t *testing.T) {
	t.Run("host details", func(t *testing.T) {
		svc, m := newStoreInstallMock(t, storeHost("windows"), fleet.WindowsPlatform, false, true)

		require.NoError(t, svc.InstallSoftwareTitle(storeAdminContext(), 1, storeTitleID))
		require.True(t, m.ds.ResetNonPolicyStoreAppInstallAttemptsFuncInvoked)
		require.NotNil(t, m.installOpts)
		require.False(t, m.installOpts.SelfService)
		require.True(t, m.installOpts.WithRetries)
		require.Nil(t, m.installOpts.PolicyID)
		m.requireNoAppleOrAndroidPath(t)
	})

	t.Run("pending install or uninstall", func(t *testing.T) {
		svc, m := newStoreInstallMock(t, storeHost("windows"), fleet.WindowsPlatform, true, true)
		m.ds.MapStoreAppTitlesPendingFunc = func(ctx context.Context, hostID uint) (map[uint]struct{}, error) {
			return map[uint]struct{}{storeTitleID: {}}, nil
		}

		err := svc.InstallSoftwareTitle(storeAdminContext(), 1, storeTitleID)
		require.ErrorContains(t, err, "Couldn't install. Host already has a pending install/uninstall for this installer.")
		err = svc.SelfServiceInstallSoftwareTitle(context.Background(), storeHost("windows"), storeTitleID)
		require.ErrorContains(t, err, "Couldn't install. Host already has a pending install/uninstall for this installer.")
		require.False(t, m.ds.InsertMicrosoftStoreAppInstallRequestFuncInvoked)
		require.False(t, m.ds.ResetNonPolicyStoreAppInstallAttemptsFuncInvoked)
	})

	t.Run("out of scope", func(t *testing.T) {
		svc, m := newStoreInstallMock(t, storeHost("windows"), fleet.WindowsPlatform, true, false)

		err := svc.InstallSoftwareTitle(storeAdminContext(), 1, storeTitleID)
		require.ErrorContains(t, err, "isn't a member of the labels")
		err = svc.SelfServiceInstallSoftwareTitle(context.Background(), storeHost("windows"), storeTitleID)
		require.ErrorContains(t, err, "not available for this host")
		require.False(t, m.ds.InsertMicrosoftStoreAppInstallRequestFuncInvoked)
	})

	t.Run("self-service", func(t *testing.T) {
		svc, m := newStoreInstallMock(t, storeHost("windows"), fleet.WindowsPlatform, true, true)

		require.NoError(t, svc.SelfServiceInstallSoftwareTitle(context.Background(), storeHost("windows"), storeTitleID))
		require.NotNil(t, m.installOpts)
		require.True(t, m.installOpts.SelfService)
		require.True(t, m.installOpts.WithRetries)
		m.requireNoAppleOrAndroidPath(t)
	})

	t.Run("self-service disabled", func(t *testing.T) {
		svc, m := newStoreInstallMock(t, storeHost("windows"), fleet.WindowsPlatform, false, true)

		err := svc.SelfServiceInstallSoftwareTitle(context.Background(), storeHost("windows"), storeTitleID)
		require.ErrorContains(t, err, "not available through self-service")
		require.False(t, m.ds.InsertMicrosoftStoreAppInstallRequestFuncInvoked)
	})
}

func TestMicrosoftStoreUninstall(t *testing.T) {
	t.Run("admin", func(t *testing.T) {
		svc, m := newStoreInstallMock(t, storeHost("windows"), fleet.WindowsPlatform, false, true)

		require.NoError(t, svc.UninstallSoftwareTitle(storeAdminContext(), 1, storeTitleID))
		require.True(t, m.uninstall.called)
		require.Equal(t, storeVPPAppTeamID, m.uninstall.vppAppTeam)
		require.False(t, m.uninstall.selfService)
	})

	t.Run("admin on a version out of scope", func(t *testing.T) {
		svc, m := newStoreInstallMock(t, storeHost("windows"), fleet.WindowsPlatform, false, false)

		require.NoError(t, svc.UninstallSoftwareTitle(storeAdminContext(), 1, storeTitleID))
		require.True(t, m.uninstall.called)
	})

	t.Run("my device", func(t *testing.T) {
		svc, m := newStoreInstallMock(t, storeHost("windows"), fleet.WindowsPlatform, true, true)

		require.NoError(t, svc.UninstallSoftwareTitle(storeDeviceContext(), 1, storeTitleID))
		require.True(t, m.uninstall.called)
		require.True(t, m.uninstall.selfService)
	})

	t.Run("my device without self-service", func(t *testing.T) {
		svc, m := newStoreInstallMock(t, storeHost("windows"), fleet.WindowsPlatform, false, true)

		err := svc.UninstallSoftwareTitle(storeDeviceContext(), 1, storeTitleID)
		require.ErrorContains(t, err, "not available through self-service")
		require.False(t, m.uninstall.called)
	})

	t.Run("my device out of scope", func(t *testing.T) {
		svc, m := newStoreInstallMock(t, storeHost("windows"), fleet.WindowsPlatform, true, false)

		err := svc.UninstallSoftwareTitle(storeDeviceContext(), 1, storeTitleID)
		require.ErrorContains(t, err, "isn't member of the labels")
		require.False(t, m.uninstall.called)
	})

	t.Run("pending install or uninstall", func(t *testing.T) {
		svc, m := newStoreInstallMock(t, storeHost("windows"), fleet.WindowsPlatform, true, true)
		m.ds.MapStoreAppTitlesPendingFunc = func(ctx context.Context, hostID uint) (map[uint]struct{}, error) {
			return map[uint]struct{}{storeTitleID: {}}, nil
		}

		err := svc.UninstallSoftwareTitle(storeAdminContext(), 1, storeTitleID)
		require.ErrorContains(t, err, "Host has a pending install/uninstall request")
		require.False(t, m.uninstall.called)
	})
}

func TestMicrosoftStoreSetupExperienceNextStep(t *testing.T) {
	ds := new(mock.Store)
	svc := newTestService(t, ds)

	host := &fleet.Host{ID: 1, UUID: "host-uuid", OsqueryHostID: new("osquery-id"), Platform: "windows", OrbitNodeKey: new("orbit-key")}
	ds.ListSetupExperienceResultsByHostUUIDFunc = func(ctx context.Context, hostUUID string, teamID uint) ([]*fleet.SetupExperienceStatusResult, error) {
		return []*fleet.SetupExperienceStatusResult{{
			ID:              1,
			HostUUID:        hostUUID,
			Name:            "ChatGPT",
			Status:          fleet.SetupExperienceStatusPending,
			VPPAppTeamID:    new(storeVPPAppTeamID),
			VPPAppAdamID:    new("9NT1R1C2HH7J"),
			VPPAppPlatform:  new(string(fleet.WindowsPlatform)),
			SoftwareTitleID: new(storeTitleID),
		}}, nil
	}
	var gotOpts fleet.HostSoftwareInstallOptions
	ds.InsertMicrosoftStoreAppInstallRequestFunc = func(ctx context.Context, hostID, vppAppTeamID uint, opts fleet.HostSoftwareInstallOptions) (string, error) {
		require.Equal(t, storeVPPAppTeamID, vppAppTeamID)
		gotOpts = opts
		return "install-uuid", nil
	}
	var updated *fleet.SetupExperienceStatusResult
	ds.UpdateSetupExperienceStatusResultFunc = func(ctx context.Context, status *fleet.SetupExperienceStatusResult) error {
		require.NoError(t, status.IsValid())
		updated = status
		return nil
	}

	finished, err := svc.SetupExperienceNextStep(context.Background(), host)
	require.NoError(t, err)
	require.False(t, finished)
	require.True(t, gotOpts.ForSetupExperience)
	require.NotNil(t, updated)
	require.Equal(t, fleet.SetupExperienceStatusRunning, updated.Status)
	require.Equal(t, "install-uuid", *updated.HostSoftwareInstallsExecutionID)
	require.Nil(t, updated.NanoCommandUUID)
	require.False(t, ds.InsertHostVPPSoftwareInstallFuncInvoked)
	require.False(t, ds.AppConfigFuncInvoked)
}
