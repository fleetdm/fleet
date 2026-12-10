package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	activity_api "github.com/fleetdm/fleet/v4/server/activity/api"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	hostctx "github.com/fleetdm/fleet/v4/server/contexts/host"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/stretchr/testify/require"
)

func TestWindowsZeroTouchOrbitConfig(t *testing.T) {
	const teamID = uint(5)
	host := &fleet.Host{ID: 1, UUID: "host-uuid", Platform: "windows", TeamID: new(teamID)}

	for _, tc := range []struct {
		name        string
		status      fleet.WindowsZeroTouchStatus
		free        bool
		windowsMDM  bool
		endUserAuth bool
		hasEndUser  bool
		wantStatus  fleet.WindowsZeroTouchStatus
		wantHeld    bool
		// wantCanceled is whether the host's hold ends in the datastore.
		wantCanceled bool
	}{
		{name: "held", status: fleet.WindowsZeroTouchAwaitingSignIn, windowsMDM: true, endUserAuth: true,
			wantStatus: fleet.WindowsZeroTouchAwaitingSignIn, wantHeld: true},
		{name: "setting up", status: fleet.WindowsZeroTouchSettingUp, windowsMDM: true, hasEndUser: true,
			wantStatus: fleet.WindowsZeroTouchSettingUp},
		{name: "Windows MDM is off", status: fleet.WindowsZeroTouchAwaitingSignIn,
			wantStatus: fleet.WindowsZeroTouchCanceled, wantCanceled: true},
		{name: "the license isn't Premium", status: fleet.WindowsZeroTouchAwaitingSignIn, free: true, windowsMDM: true,
			wantStatus: fleet.WindowsZeroTouchCanceled, wantCanceled: true},
		{
			// Nobody can sign in, and the fleet requires an IdP sign-in, so the host keeps getting nothing.
			name: "the fleet requires end user authentication and nobody signed in", status: fleet.WindowsZeroTouchAwaitingSignIn,
			free: true, windowsMDM: true, endUserAuth: true,
			wantStatus: fleet.WindowsZeroTouchCanceled, wantHeld: true,
		},
		{name: "the fleet requires end user authentication and the end user signed in", status: fleet.WindowsZeroTouchAwaitingSignIn,
			endUserAuth: true, hasEndUser: true,
			wantStatus: fleet.WindowsZeroTouchCanceled, wantCanceled: true},
		{name: "a host that's setting up keeps setting up", status: fleet.WindowsZeroTouchSettingUp, free: true, hasEndUser: true,
			wantStatus: fleet.WindowsZeroTouchSettingUp},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ds := new(mock.Store)
			ds.GetWindowsZeroTouchHostFunc = func(ctx context.Context, hostID uint) (*fleet.WindowsZeroTouchHost, error) {
				require.Equal(t, host.ID, hostID)
				zt := &fleet.WindowsZeroTouchHost{HostID: hostID, Status: tc.status}
				if tc.status == fleet.WindowsZeroTouchAwaitingSignIn {
					zt.SignInToken = new("the-token")
				}
				return zt, nil
			}
			ds.TeamLiteFunc = func(ctx context.Context, tid uint) (*fleet.TeamLite, error) {
				require.Equal(t, teamID, tid)
				return &fleet.TeamLite{ID: tid, Config: fleet.TeamConfigLite{
					MDM: fleet.TeamMDM{MacOSSetup: fleet.MacOSSetup{EnableEndUserAuthentication: tc.endUserAuth}},
				}}, nil
			}
			ds.GetMDMIdPAccountByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMIdPAccount, error) {
				if !tc.hasEndUser {
					return nil, nil
				}
				return &fleet.MDMIdPAccount{Username: "end.user", Fullname: "End User"}, nil
			}
			ds.SetWindowsZeroTouchHostStatusFunc = func(ctx context.Context, hostID uint, status fleet.WindowsZeroTouchStatus) (bool, error) {
				require.Equal(t, fleet.WindowsZeroTouchCanceled, status)
				return true, nil
			}
			svc, _ := newTestService(t, ds, nil, nil)
			tier := fleet.TierPremium
			if tc.free {
				tier = fleet.TierFree
			}
			ctx := license.NewContext(t.Context(), &fleet.LicenseInfo{Tier: tier})
			appConfig := &fleet.AppConfig{ServerSettings: fleet.ServerSettings{ServerURL: "https://fleet.example.com"}}
			appConfig.MDM.WindowsEnabledAndConfigured = tc.windowsMDM

			cfg, held, err := svc.(validationMiddleware).Service.(*Service).windowsZeroTouchOrbitConfig(ctx, host, appConfig)
			require.NoError(t, err)
			require.NotNil(t, cfg)
			require.Equal(t, tc.wantStatus, cfg.Status)
			require.Equal(t, tc.wantHeld, held)
			require.Equal(t, tc.wantCanceled, ds.SetWindowsZeroTouchHostStatusFuncInvoked)

			switch tc.wantStatus {
			case fleet.WindowsZeroTouchAwaitingSignIn:
				signIn, err := url.Parse(cfg.SignInURL)
				require.NoError(t, err)
				require.Equal(t, "the-token", signIn.Query().Get("sign_in_token"))
				require.Equal(t, host.UUID, signIn.Query().Get("host_uuid"))
				require.Equal(t, []string{"https://fleet.example.com"}, cfg.AllowedOrigins)
				require.Equal(t, fleet.WindowsZeroTouchIdPNotConfigured, cfg.SignInError)
			case fleet.WindowsZeroTouchSettingUp:
				require.Equal(t, &fleet.OrbitWindowsZeroTouchEndUser{IdPUsername: "end.user", FullName: "End User"}, cfg.EndUser)
			default:
				require.Empty(t, cfg.SignInURL)
				require.Nil(t, cfg.EndUser)
			}
			if tc.wantStatus != fleet.WindowsZeroTouchAwaitingSignIn {
				require.Empty(t, cfg.SignInError)
			}
		})
	}

	t.Run("the sign-in screen learns whether the IdP can be reached before the end user tries", func(t *testing.T) {
		const idpMetadata = `<EntityDescriptor xmlns="urn:oasis:names:tc:SAML:2.0:metadata" entityID="https://idp.example.com">
<IDPSSODescriptor protocolSupportEnumeration="urn:oasis:names:tc:SAML:2.0:protocol">
<SingleSignOnService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-Redirect" Location="https://idp.example.com/sso"/>
</IDPSSODescriptor></EntityDescriptor>`
		var downloads atomic.Int32
		metadataServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			downloads.Add(1)
			if r.URL.Path != "/metadata" {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(idpMetadata))
		}))
		t.Cleanup(metadataServer.Close)

		ds := new(mock.Store)
		ds.GetWindowsZeroTouchHostFunc = func(ctx context.Context, hostID uint) (*fleet.WindowsZeroTouchHost, error) {
			return &fleet.WindowsZeroTouchHost{HostID: hostID, Status: fleet.WindowsZeroTouchAwaitingSignIn, SignInToken: new("the-token")}, nil
		}
		svc, _ := newTestService(t, ds, nil, nil)
		zeroTouchSvc := svc.(validationMiddleware).Service.(*Service)
		ctx := license.NewContext(t.Context(), &fleet.LicenseInfo{Tier: fleet.TierPremium})

		t.Cleanup(func() {
			idpOriginsCache.Lock()
			defer idpOriginsCache.Unlock()
			idpOriginsCache.expires = time.Time{}
		})
		// Each case has its own settings, since the IdP's origins are cached by settings.
		noEndpoint := `<EntityDescriptor xmlns="urn:oasis:names:tc:SAML:2.0:metadata" entityID="https://idp.example.com"/>`
		postOnly := strings.Replace(idpMetadata, "HTTP-Redirect", "HTTP-POST", 1)
		noHost := strings.Replace(idpMetadata, "https://idp.example.com/sso", "https:///sso", 1)
		for _, tc := range []struct {
			name          string
			settings      fleet.SSOProviderSettings
			wantDownloads int32
			wantIdPOrigin bool
			wantErr       fleet.WindowsZeroTouchSignInError
		}{
			{
				name:          "metadata URL",
				settings:      fleet.SSOProviderSettings{EntityID: "fleet", MetadataURL: metadataServer.URL + "/metadata"},
				wantDownloads: 1, wantIdPOrigin: true,
			},
			{
				name:          "inline metadata",
				settings:      fleet.SSOProviderSettings{EntityID: "fleet", Metadata: idpMetadata},
				wantIdPOrigin: true,
			},
			{
				name:          "the metadata download fails",
				settings:      fleet.SSOProviderSettings{EntityID: "fleet", MetadataURL: metadataServer.URL},
				wantDownloads: 1, wantErr: fleet.WindowsZeroTouchIdPUnavailable,
			},
			{
				name:     "the metadata doesn't parse",
				settings: fleet.SSOProviderSettings{EntityID: "fleet", Metadata: "<EntityDescriptor"},
				wantErr:  fleet.WindowsZeroTouchIdPUnavailable,
			},
			{
				name:     "the metadata has no sign-in endpoint",
				settings: fleet.SSOProviderSettings{EntityID: "fleet", Metadata: noEndpoint},
				wantErr:  fleet.WindowsZeroTouchIdPUnavailable,
			},
			{
				// The sign-in only uses the HTTP-Redirect endpoint.
				name:     "the metadata has only an HTTP-POST endpoint",
				settings: fleet.SSOProviderSettings{EntityID: "fleet", Metadata: postOnly},
				wantErr:  fleet.WindowsZeroTouchIdPUnavailable,
			},
			{
				name:     "the HTTP-Redirect endpoint has no host",
				settings: fleet.SSOProviderSettings{EntityID: "fleet", Metadata: noHost},
				wantErr:  fleet.WindowsZeroTouchIdPUnavailable,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				downloads.Store(0)
				appConfig := &fleet.AppConfig{ServerSettings: fleet.ServerSettings{ServerURL: "https://fleet.example.com"}}
				appConfig.MDM.WindowsEnabledAndConfigured = true
				appConfig.MDM.EndUserAuthentication.SSOProviderSettings = tc.settings
				wantOrigins := []string{"https://fleet.example.com"}
				if tc.wantIdPOrigin {
					wantOrigins = append(wantOrigins, "https://idp.example.com")
				}
				// The second config is served from the cache, failure included.
				for range 2 {
					cfg, _, err := zeroTouchSvc.windowsZeroTouchOrbitConfig(ctx, host, appConfig)
					require.NoError(t, err)
					require.Equal(t, tc.wantErr, cfg.SignInError)
					require.NotEmpty(t, cfg.SignInURL)
					require.Equal(t, wantOrigins, cfg.AllowedOrigins)
				}
				require.Equal(t, tc.wantDownloads, downloads.Load())
			})
		}
	})

	t.Run("the sign-in page is on the MDM URL, where the IdP posts its response", func(t *testing.T) {
		ds := new(mock.Store)
		ds.GetWindowsZeroTouchHostFunc = func(ctx context.Context, hostID uint) (*fleet.WindowsZeroTouchHost, error) {
			return &fleet.WindowsZeroTouchHost{HostID: hostID, Status: fleet.WindowsZeroTouchAwaitingSignIn, SignInToken: new("the-token")}, nil
		}
		svc, _ := newTestService(t, ds, nil, nil)
		appConfig := &fleet.AppConfig{ServerSettings: fleet.ServerSettings{ServerURL: "https://fleet.example.com"}}
		appConfig.MDM.WindowsEnabledAndConfigured = true
		appConfig.MDM.AppleServerURL = "https://mdm.example.com/path"
		ctx := license.NewContext(t.Context(), &fleet.LicenseInfo{Tier: fleet.TierPremium})
		cfg, _, err := svc.(validationMiddleware).Service.(*Service).windowsZeroTouchOrbitConfig(ctx, host, appConfig)
		require.NoError(t, err)
		require.Equal(t, []string{"https://fleet.example.com", "https://mdm.example.com"}, cfg.AllowedOrigins)
		signIn, err := url.Parse(cfg.SignInURL)
		require.NoError(t, err)
		require.Equal(t, "mdm.example.com", signIn.Host)
		require.Equal(t, "/path/mdm/sso", signIn.Path)
	})

	t.Run("the sign-in URL has the URL prefix", func(t *testing.T) {
		ds := new(mock.Store)
		ds.GetWindowsZeroTouchHostFunc = func(ctx context.Context, hostID uint) (*fleet.WindowsZeroTouchHost, error) {
			return &fleet.WindowsZeroTouchHost{HostID: hostID, Status: fleet.WindowsZeroTouchAwaitingSignIn, SignInToken: new("the-token")}, nil
		}
		svc, _ := newTestService(t, ds, nil, nil)
		zeroTouchSvc := svc.(validationMiddleware).Service.(*Service)
		zeroTouchSvc.config.Server.URLPrefix = "/fleet"
		appConfig := &fleet.AppConfig{ServerSettings: fleet.ServerSettings{ServerURL: "https://fleet.example.com"}}
		appConfig.MDM.WindowsEnabledAndConfigured = true
		ctx := license.NewContext(t.Context(), &fleet.LicenseInfo{Tier: fleet.TierPremium})
		cfg, _, err := zeroTouchSvc.windowsZeroTouchOrbitConfig(ctx, host, appConfig)
		require.NoError(t, err)
		signIn, err := url.Parse(cfg.SignInURL)
		require.NoError(t, err)
		require.Equal(t, "/fleet/mdm/sso", signIn.Path)
	})

	t.Run("a host that isn't zero-touch gets nothing", func(t *testing.T) {
		ds := new(mock.Store)
		ds.GetWindowsZeroTouchHostFunc = func(ctx context.Context, hostID uint) (*fleet.WindowsZeroTouchHost, error) {
			return nil, newNotFoundError()
		}
		svc, _ := newTestService(t, ds, nil, nil)
		cfg, held, err := svc.(validationMiddleware).Service.(*Service).windowsZeroTouchOrbitConfig(t.Context(), host, &fleet.AppConfig{})
		require.NoError(t, err)
		require.Nil(t, cfg)
		require.False(t, held)
	})
}

func TestWindowsZeroTouchSetupProfiles(t *testing.T) {
	host := &fleet.Host{ID: 1, UUID: "host-uuid", Platform: "windows"}

	for _, tc := range []struct {
		name         string
		status       fleet.WindowsZeroTouchStatus
		signedInAgo  time.Duration
		notInMDM     bool
		mdmOff       bool
		otherOwner   bool
		wantProfiles bool
	}{
		{name: "Windows MDM is off", status: fleet.WindowsZeroTouchSettingUp, signedInAgo: time.Minute, mdmOff: true},
		{name: "another host owns the enrollment", status: fleet.WindowsZeroTouchSettingUp, signedInAgo: time.Minute, otherOwner: true},
		{name: "signed in moments ago", status: fleet.WindowsZeroTouchSettingUp, signedInAgo: time.Minute, wantProfiles: true},
		// fleetd fails setup at the time limit, on its own clock, so the profiles must still be listed then.
		{
			name: "past the profiles time limit", status: fleet.WindowsZeroTouchSettingUp,
			signedInAgo: fleet.WindowsZeroTouchSetupTimeLimit + time.Minute, wantProfiles: true,
		},
		{name: "past the setup window", status: fleet.WindowsZeroTouchSettingUp, signedInAgo: fleet.WindowsZeroTouchSetupWindow},
		{name: "not enrolled in Windows MDM", status: fleet.WindowsZeroTouchSettingUp, signedInAgo: time.Minute, notInMDM: true},
		{name: "held", status: fleet.WindowsZeroTouchAwaitingSignIn},
		{name: "completed", status: fleet.WindowsZeroTouchCompleted, signedInAgo: time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ds := new(mock.Store)
			svc, _ := newTestService(t, ds, nil, nil)
			impl := svc.(validationMiddleware).Service.(*Service)
			ds.GetWindowsZeroTouchHostFunc = func(ctx context.Context, hostID uint) (*fleet.WindowsZeroTouchHost, error) {
				require.True(t, ctxdb.IsPrimaryRequired(ctx), "the sign-in that started setup may not be on a replica yet")
				zt := &fleet.WindowsZeroTouchHost{HostID: hostID, Status: tc.status}
				if tc.signedInAgo > 0 {
					zt.HoldEndedAt = new(impl.clock.Now().Add(-tc.signedInAgo))
				}
				return zt, nil
			}
			ds.MDMWindowsGetEnrolledDeviceWithHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMWindowsEnrolledDevice, error) {
				if tc.notInMDM {
					return nil, newNotFoundError()
				}
				// Zero-touch moves the enrollment to SYSTEM, which holds user-scoped profiles.
				return &fleet.MDMWindowsEnrolledDevice{ID: 7, HostUUID: hostUUID, AccountSID: fleet.WindowsSystemAccountSID}, nil
			}
			// The reconcile's own work is covered by the integration test. Here it finds nothing to queue.
			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				appConfig := &fleet.AppConfig{}
				appConfig.MDM.WindowsEnabledAndConfigured = !tc.mdmOff
				return appConfig, nil
			}
			ds.GetWindowsMDMUUIDOwnerFunc = func(ctx context.Context, hostUUID string) (uint, error) {
				require.True(t, ctxdb.IsPrimaryRequired(ctx), "the owner decides whose profiles from the primary are shown")
				if tc.otherOwner {
					return host.ID + 1, nil
				}
				return host.ID, nil
			}
			ds.GetWindowsMDMHostForReconcileFunc = func(ctx context.Context, hostUUID string) (*fleet.WindowsHostReconcileInfo, error) {
				return nil, nil
			}
			ds.GetHostMDMWindowsProfilesFunc = func(ctx context.Context, hostUUID string) ([]fleet.HostMDMWindowsProfile, error) {
				require.True(t, ctxdb.IsPrimaryRequired(ctx), "the profiles may have been queued moments ago")
				return []fleet.HostMDMWindowsProfile{
					{ProfileUUID: "w-device", Name: "device", OperationType: fleet.MDMOperationTypeInstall},
					{ProfileUUID: "w-verifying", Name: "verifying", OperationType: fleet.MDMOperationTypeInstall, Status: new(fleet.MDMDeliveryVerifying)},
					{ProfileUUID: "w-removed", Name: "removed", OperationType: fleet.MDMOperationTypeRemove},
					{
						ProfileUUID: "w-user", Name: "user", OperationType: fleet.MDMOperationTypeInstall, Status: new(fleet.MDMDeliveryPending),
						Detail: fleet.WindowsUserScopeHoldDetailSystem,
					},
					// The reconciler hasn't marked this one as held yet.
					{ProfileUUID: "w-user-unmarked", Name: "user unmarked", OperationType: fleet.MDMOperationTypeInstall},
				}, nil
			}
			ds.GetMDMWindowsProfilesContentsFunc = func(ctx context.Context, profileUUIDs []string) (map[string]fleet.MDMWindowsProfileContents, error) {
				require.ElementsMatch(t, []string{"w-device", "w-user-unmarked"}, profileUUIDs, "only pending profiles can block setup")
				return map[string]fleet.MDMWindowsProfileContents{
					"w-device":        {SyncML: []byte(`<Replace><Item><Target><LocURI>./Device/Vendor/MSFT/Policy/Config/A/B</LocURI></Target></Item></Replace>`)},
					"w-user-unmarked": {SyncML: []byte(`<Replace><Item><Target><LocURI>./User/Vendor/MSFT/Policy/Config/A/B</LocURI></Target></Item></Replace>`)},
				}, nil
			}

			profiles, err := impl.WindowsZeroTouchSetupProfiles(t.Context(), host)
			require.NoError(t, err)
			require.Equal(t, tc.wantProfiles, ds.GetWindowsMDMHostForReconcileFuncInvoked)
			if !tc.wantProfiles {
				require.Empty(t, profiles)
				return
			}
			require.Equal(t, []*fleet.SetupExperienceConfigurationProfileResult{
				{ProfileUUID: "w-device", Name: "device", Status: fleet.MDMDeliveryPending},
				{ProfileUUID: "w-verifying", Name: "verifying", Status: fleet.MDMDeliveryVerifying},
			}, profiles)
		})
	}
}

func TestSetOrbitWindowsZeroTouchResultFailed(t *testing.T) {
	const teamID = uint(5)
	host := &fleet.Host{ID: 1, UUID: "host-uuid", OsqueryHostID: new("osquery-id"), Platform: "windows", TeamID: new(teamID), Hostname: "zt"}
	pendingInstall := func() *fleet.SetupExperienceStatusResult {
		return &fleet.SetupExperienceStatusResult{
			Name: "Chrome", Status: fleet.SetupExperienceStatusPending, SoftwareInstallerID: new(uint(3)),
			SoftwareTitleID: new(uint(9)), HostSoftwareInstallsExecutionID: new("install-exec"),
		}
	}
	failedInstall := &fleet.SetupExperienceStatusResult{Name: "Zoom", Status: fleet.SetupExperienceStatusFailure, SoftwareInstallerID: new(uint(4))}

	for _, tc := range []struct {
		name       string
		status     fleet.WindowsZeroTouchStatus
		steps      []*fleet.SetupExperienceStatusResult
		wantCancel bool
		// wantActivity is the software title of the recorded canceled_setup_experience, or nil if none is recorded.
		wantActivity *string
	}{
		{name: "an install was still pending", status: fleet.WindowsZeroTouchSettingUp,
			steps: []*fleet.SetupExperienceStatusResult{pendingInstall()}, wantCancel: true, wantActivity: new("Chrome")},
		{name: "a device profile was still pending", status: fleet.WindowsZeroTouchSettingUp, wantCancel: true, wantActivity: new("")},
		// Fleet already canceled the rest and recorded the activity when the required install failed.
		{name: "a required install failed", status: fleet.WindowsZeroTouchSettingUp,
			steps: []*fleet.SetupExperienceStatusResult{failedInstall}, wantCancel: true},
		{name: "already failed", status: fleet.WindowsZeroTouchFailed, steps: []*fleet.SetupExperienceStatusResult{pendingInstall()}},
		{name: "held", status: fleet.WindowsZeroTouchAwaitingSignIn, steps: []*fleet.SetupExperienceStatusResult{pendingInstall()}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ds := new(mock.Store)
			opts := &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}, SkipCreateTestUsers: true}
			svc, ctx := newTestService(t, ds, nil, nil, opts)
			ctx = hostctx.NewContext(ctx, host)
			var activities []fleet.ActivityTypeCanceledSetupExperience
			opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, activity activity_api.ActivityDetails) error {
				a, ok := activity.(fleet.ActivityTypeCanceledSetupExperience)
				require.True(t, ok)
				activities = append(activities, a)
				return nil
			}
			ds.GetWindowsZeroTouchHostFunc = func(ctx context.Context, hostID uint) (*fleet.WindowsZeroTouchHost, error) {
				return &fleet.WindowsZeroTouchHost{HostID: hostID, Status: tc.status}, nil
			}
			ds.ListSetupExperienceResultsByHostUUIDFunc = func(ctx context.Context, hostUUID string, _ uint) ([]*fleet.SetupExperienceStatusResult, error) {
				require.Equal(t, "osquery-id", hostUUID)
				return tc.steps, nil
			}
			var canceledExecIDs []string
			ds.CancelHostUpcomingActivityFunc = func(ctx context.Context, hostID uint, executionID string) (fleet.ActivityDetails, error) {
				canceledExecIDs = append(canceledExecIDs, executionID)
				return nil, nil
			}
			ds.CancelPendingSetupExperienceStepsFunc = func(ctx context.Context, hostUUID string) error { return nil }
			ds.GetSoftwareTitleDisplayNameFunc = func(ctx context.Context, teamID *uint, titleID uint) (*string, error) { return nil, nil }
			ds.SetWindowsZeroTouchHostStatusFunc = func(ctx context.Context, hostID uint, status fleet.WindowsZeroTouchStatus) (bool, error) {
				require.Equal(t, fleet.WindowsZeroTouchFailed, status)
				return tc.status == fleet.WindowsZeroTouchSettingUp, nil
			}

			require.NoError(t, svc.SetOrbitWindowsZeroTouchResult(ctx, fleet.WindowsZeroTouchFailed))
			require.True(t, ds.SetWindowsZeroTouchHostStatusFuncInvoked, "the status change is repeatable")
			require.Equal(t, tc.wantCancel, ds.CancelPendingSetupExperienceStepsFuncInvoked)
			if tc.wantCancel && len(tc.steps) > 0 && tc.steps[0].Status == fleet.SetupExperienceStatusPending {
				require.Equal(t, []string{"install-exec"}, canceledExecIDs)
			}
			if tc.wantActivity == nil {
				require.Empty(t, activities)
				return
			}
			require.Len(t, activities, 1)
			require.Equal(t, host.ID, activities[0].HostID)
			require.Equal(t, *tc.wantActivity, activities[0].SoftwareTitle)
		})
	}

	t.Run("other statuses are refused", func(t *testing.T) {
		ds := new(mock.Store)
		svc, ctx := newTestService(t, ds, nil, nil)
		ctx = hostctx.NewContext(ctx, host)
		for _, status := range []fleet.WindowsZeroTouchStatus{"", fleet.WindowsZeroTouchCanceled, fleet.WindowsZeroTouchSettingUp} {
			var badRequest *fleet.BadRequestError
			require.ErrorAs(t, svc.SetOrbitWindowsZeroTouchResult(ctx, status), &badRequest, status)
		}
		require.False(t, ds.SetWindowsZeroTouchHostStatusFuncInvoked)
	})
}
