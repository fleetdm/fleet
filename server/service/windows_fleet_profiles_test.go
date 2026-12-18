package service

import (
	"context"
	"html"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	activity_api "github.com/fleetdm/fleet/v4/server/activity/api"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm"
	"github.com/fleetdm/fleet/v4/server/mdm/microsoft/syncml"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/stretchr/testify/require"
)

func TestWindowsEnrollSecretProfileSyncML(t *testing.T) {
	syncML, err := windowsEnrollSecretProfileSyncML()
	require.NoError(t, err)

	// The delivery path parses the stored profile with this, so the profile has to survive it. Two top-level elements: the
	// ADMX ingest must be applied before the policy it declares can be set.
	cmds, err := fleet.UnmarshallMultiTopLevelXMLProfile(syncML)
	require.NoError(t, err)
	require.Len(t, cmds, 2)
	require.Equal(t, "Add", cmds[0].XMLName.Local, "the ingest must come first")
	require.Equal(t, "Replace", cmds[1].XMLName.Local)

	require.Len(t, cmds[0].Items, 1)
	require.Len(t, cmds[1].Items, 1)
	require.Equal(t, windowsEnrollSecretADMXInstallURI, *cmds[0].Items[0].Target)
	require.Equal(t, windowsEnrollSecretPolicyURI, *cmds[1].Items[0].Target)

	// The ingested ADMX is what points the policy at the key orbit reads. If either of these drifts, the secret lands
	// somewhere orbit never looks and the recovery path silently stops working.
	admx := html.UnescapeString(cmds[0].Items[0].Data.Content)
	require.Contains(t, admx, `key="SOFTWARE\FleetDM\Orbit"`)
	require.Contains(t, admx, `valueName="EnrollSecret"`)
	require.Contains(t, admx, `class="Machine"`, "the value has to land in HKLM, not HKCU")

	require.Contains(t, html.UnescapeString(cmds[1].Items[0].Data.Content), `<enabled/>`)

	// The secret itself is never stored: the profile carries the placeholder, resolved per enrollment at delivery.
	require.Equal(t, []string{fleet.HostSecretEnrollSecret},
		fleet.ContainsPrefixVars(string(syncML), fleet.HostSecretPrefix))
}

func TestEnsureFleetWindowsProfiles(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	teamID := uint(3)
	noTeamProfile := &fleet.MDMWindowsConfigProfile{ProfileUUID: "w-none"}
	teamProfile := &fleet.MDMWindowsConfigProfile{ProfileUUID: "w-team", TeamID: &teamID}

	newDS := func(existing ...*fleet.MDMWindowsConfigProfile) *mock.Store {
		ds := new(mock.Store)
		ds.ListMDMWindowsConfigProfilesByNameFunc = func(ctx context.Context, name string) ([]*fleet.MDMWindowsConfigProfile, error) {
			require.Equal(t, mdm.FleetWindowsEnrollSecretProfileName, name)
			return existing, nil
		}
		ds.TeamsSummaryFunc = func(ctx context.Context) ([]*fleet.TeamSummary, error) {
			return []*fleet.TeamSummary{{ID: teamID}}, nil
		}
		return ds
	}

	// Only missing profiles are written. Rewriting an existing one would redeliver it to every host in its team.
	for _, tc := range []struct {
		name     string
		existing []*fleet.MDMWindowsConfigProfile
		want     []*uint
	}{
		{"enabled: one profile per team and no team", nil, []*uint{nil, &teamID}},
		{"enabled: only the missing profile is written", []*fleet.MDMWindowsConfigProfile{noTeamProfile}, []*uint{&teamID}},
		{"enabled: existing profiles are never rewritten", []*fleet.MDMWindowsConfigProfile{noTeamProfile, teamProfile}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ds := newDS(tc.existing...)
			var written []*uint
			ds.SetOrUpdateMDMWindowsConfigProfileFunc = func(ctx context.Context, cp fleet.MDMWindowsConfigProfile) error {
				require.Equal(t, mdm.FleetWindowsEnrollSecretProfileName, cp.Name)
				written = append(written, cp.TeamID)
				return nil
			}
			require.NoError(t, ensureFleetWindowsProfiles(t.Context(), ds, logger, true))
			require.Equal(t, tc.want, written)
		})
	}

	t.Run("disabled: the enroll secret profile is removed", func(t *testing.T) {
		ds := newDS(noTeamProfile, teamProfile)
		var deleted []string
		ds.DeleteMDMWindowsConfigProfileFunc = func(ctx context.Context, profileUUID string) error {
			deleted = append(deleted, profileUUID)
			return nil
		}

		require.NoError(t, ensureFleetWindowsProfiles(t.Context(), ds, logger, false))
		require.Equal(t, []string{"w-none", "w-team"}, deleted)
		require.False(t, ds.TeamsSummaryFuncInvoked, "removal needs only the profiles that exist")
	})

	t.Run("disabled: nothing to remove costs one read", func(t *testing.T) {
		ds := newDS()
		require.NoError(t, ensureFleetWindowsProfiles(t.Context(), ds, logger, false))
		require.False(t, ds.TeamsSummaryFuncInvoked)
	})
}

func TestDeliversOneTimeEnrollSecret(t *testing.T) {
	// Each platform answers only to its own one-time enroll secrets setting.
	appleOnly := config.MDMConfig{AppleOneTimeEnrollSecrets: true}
	windowsOnly := config.MDMConfig{WindowsOneTimeEnrollSecrets: true}

	for _, tc := range []struct {
		name        string
		mdmConfig   config.MDMConfig
		profileUUID string
		profileName string
		want        bool
	}{
		{"apple fleetd config", appleOnly, "a-1", mdm.FleetdConfigProfileName, true},
		{"windows enroll secret", windowsOnly, "w-1", mdm.FleetWindowsEnrollSecretProfileName, true},
		{"windows one-time enroll secrets do not guard the apple profile", windowsOnly, "a-1", mdm.FleetdConfigProfileName, false},
		{"apple one-time enroll secrets do not guard the windows profile", appleOnly, "w-1", mdm.FleetWindowsEnrollSecretProfileName, false},
		{"other windows profiles carry no secret", windowsOnly, "w-1", mdm.FleetWindowsOSUpdatesProfileName, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, deliversOneTimeEnrollSecret(tc.mdmConfig, tc.profileUUID, tc.profileName))
		})
	}
}

func TestResendWindowsEnrollSecretProfileRequiresWindowsOneTimeEnrollSecrets(t *testing.T) {
	const secretProfileUUID = "w-secret"
	host := &fleet.Host{ID: 1, UUID: "host-uuid", Platform: "windows"}

	newService := func(t *testing.T, windowsOneTimeEnrollSecrets bool) (*Service, *mock.Store) {
		ds := new(mock.Store)
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			cfg := &fleet.AppConfig{}
			cfg.MDM.WindowsEnabledAndConfigured = true
			return cfg, nil
		}
		ds.GetHostMDMProfileInstallStatusFunc = func(ctx context.Context, hostUUID, profileUUID string) (fleet.MDMDeliveryStatus, error) {
			return fleet.MDMDeliveryVerified, nil
		}
		ds.ResendHostMDMProfileFunc = func(ctx context.Context, hostUUID, profileUUID string) error { return nil }
		ds.GetMDMWindowsConfigProfileFunc = func(ctx context.Context, profileUUID string) (*fleet.MDMWindowsConfigProfile, error) {
			return &fleet.MDMWindowsConfigProfile{ProfileUUID: profileUUID, Name: mdm.FleetWindowsEnrollSecretProfileName}, nil
		}
		ds.BatchResendMDMProfileToHostsFunc = func(ctx context.Context, profileUUID string, f fleet.BatchResendMDMProfileFilters) (int64, error) {
			return 0, nil
		}
		cfg := config.TestConfig()
		cfg.MDM.WindowsOneTimeEnrollSecrets = windowsOneTimeEnrollSecrets
		opts := &TestServerOpts{}
		svc, _ := newTestServiceWithConfig(t, ds, cfg, nil, nil, opts)
		opts.ActivityMock.NewActivityFunc = func(ctx context.Context, _ *activity_api.User, _ activity_api.ActivityDetails) error {
			return nil
		}
		return svc.(validationMiddleware).Service.(*Service), ds
	}
	resend := func(svc *Service, profileUUID, profileName string) (error, bool) {
		var gotErr error
		var rejected bool
		checkAndResendHostMDMProfile(t.Context(), svc, host, func(err error, r bool) { gotErr, rejected = err, r },
			profileUUID, profileName, nil)
		return gotErr, rejected
	}

	t.Run("disabled: the enroll secret profile is refused on every resend path, before anything is minted", func(t *testing.T) {
		// Covers the window before the reconciler deletes the profile, and a delete that failed. The datastore would mint on the
		// profile's name, so this is the only thing between a resend and a credential for a feature that is off.
		svc, ds := newService(t, false)

		err, rejected := resend(svc, secretProfileUUID, mdm.FleetWindowsEnrollSecretProfileName)
		require.True(t, rejected)
		var status interface{ Status() int }
		require.ErrorAs(t, err, &status)
		require.Equal(t, http.StatusConflict, status.Status())
		require.False(t, ds.ResendHostMDMProfileFuncInvoked)

		err = svc.BatchResendMDMProfileToHosts(test.UserContext(t.Context(), test.UserAdmin), secretProfileUUID,
			fleet.BatchResendMDMProfileFilters{ProfileStatus: fleet.MDMDeliveryFailed})
		require.ErrorAs(t, err, &status)
		require.Equal(t, http.StatusConflict, status.Status())
		require.False(t, ds.BatchResendMDMProfileToHostsFuncInvoked)
	})

	t.Run("disabled: other Windows profiles resend as usual", func(t *testing.T) {
		svc, ds := newService(t, false)
		err, _ := resend(svc, "w-custom", "Custom settings")
		require.NoError(t, err)
		require.True(t, ds.ResendHostMDMProfileFuncInvoked)
	})

	t.Run("enabled: the enroll secret profile resends", func(t *testing.T) {
		svc, ds := newService(t, true)
		err, _ := resend(svc, secretProfileUUID, mdm.FleetWindowsEnrollSecretProfileName)
		require.NoError(t, err)
		require.True(t, ds.ResendHostMDMProfileFuncInvoked)
	})
}

func TestPushEnrollSecretToOrphanedEnrollment(t *testing.T) {
	orphaned := &fleet.MDMWindowsEnrolledDevice{ID: 17, MDMDeviceID: "device-17", HostUUID: "host-uuid", MDMEnrollUserID: "not-a-upn"}

	type state struct {
		pushed    *fleet.MDMWindowsCommand
		installed *fleet.MDMWindowsCommand
		queued    []*fleet.MDMWindowsCommand
	}
	newService := func(t *testing.T, windowsOneTimeEnrollSecrets, alreadyPushed bool) (*Service, *mock.Store, *state) {
		st := &state{}
		ds := new(mock.Store)
		ds.WindowsMDMEnrollSecretPushedFunc = func(ctx context.Context, enrollmentID uint, pushLocURI string) (bool, error) {
			require.Equal(t, orphaned.ID, enrollmentID)
			require.Equal(t, windowsEnrollSecretPolicyURI, pushLocURI)
			return alreadyPushed, nil
		}
		ds.QueueWindowsMDMEnrollSecretPushFunc = func(
			ctx context.Context, enrollmentID uint, admxCmd, pushCmd, installCmd *fleet.MDMWindowsCommand,
		) (bool, error) {
			require.Equal(t, orphaned.ID, enrollmentID)
			st.pushed, st.installed = pushCmd, installCmd
			for _, cmd := range []*fleet.MDMWindowsCommand{admxCmd, pushCmd, installCmd} {
				if cmd != nil {
					st.queued = append(st.queued, cmd)
				}
			}
			return true, nil
		}
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{ServerSettings: fleet.ServerSettings{ServerURL: "https://fleet.example.com"}}, nil
		}
		ds.MDMWindowsFailInterruptedResetFunc = func(ctx context.Context, enrollmentID, hostID uint) (bool, error) {
			return false, nil
		}
		cfg := config.TestConfig()
		cfg.MDM.WindowsOneTimeEnrollSecrets = windowsOneTimeEnrollSecrets
		svc, _ := newTestServiceWithConfig(t, ds, cfg, nil, nil)
		return svc.(validationMiddleware).Service.(*Service), ds, st
	}
	session := func(t *testing.T, svc *Service, d *fleet.MDMWindowsEnrolledDevice) {
		require.NoError(t, svc.processNewSessionAlert(t.Context(), "1", d, fleet.ProtoCmdOperation{}))
	}

	t.Run("a deleted host's enrollment is pushed a secret through the profile's own SyncML", func(t *testing.T) {
		svc, _, st := newService(t, true, false)
		session(t, svc, orphaned)

		require.NotNil(t, st.pushed)
		require.Equal(t, windowsEnrollSecretPolicyURI, st.pushed.TargetLocURI)
		require.Contains(t, string(st.pushed.RawCommand), fleet.HostSecretPlaceholder(fleet.HostSecretEnrollSecret),
			"the secret is resolved at delivery")
		require.Nil(t, st.installed, "fleetd enrolled this device itself, so Fleet never installs it")

		var queued strings.Builder
		for _, cmd := range st.queued {
			queued.Write(cmd.RawCommand)
		}
		raw := queued.String()
		admxAt := strings.Index(raw, "<LocURI>"+windowsEnrollSecretADMXInstallURI+"</LocURI>")
		policyAt := strings.Index(raw, "<LocURI>"+windowsEnrollSecretPolicyURI+"</LocURI>")
		require.NotEqual(t, -1, admxAt)
		require.NotEqual(t, -1, policyAt)
		require.Less(t, admxAt, policyAt, "the ADMX is ingested before the policy write: %s", raw)

		require.Len(t, st.queued, 2)
		require.Equal(t, windowsEnrollSecretADMXInstallURI, st.queued[0].TargetLocURI)
		for _, cmd := range st.queued {
			require.NotContains(t, cmd.CommandUUID, fleet.FleetInternalCmdIDPrefix,
				"a device that already holds the ADMX answers its <Add> with 418, which Fleet resends as a <Replace> only for a stored command")
			require.Contains(t, string(cmd.RawCommand), "<CmdID>"+cmd.CommandUUID+"</CmdID>")
		}

		cmds, err := fleet.UnmarshallMultiTopLevelXMLProfile(st.pushed.RawCommand)
		require.NoError(t, err)
		var tracked []string
		for _, cmd := range cmds {
			if cmd.CmdID.Value != st.pushed.CommandUUID {
				continue
			}
			replaces := cmd.ReplaceCommands
			if cmd.XMLName.Local == "Replace" {
				replaces = []fleet.SyncMLCmd{cmd}
			}
			for _, r := range replaces {
				for _, item := range r.Items {
					tracked = append(tracked, *item.Target)
				}
			}
		}
		require.Contains(t, tracked, windowsEnrollSecretPolicyURI, "the push's status covers the value write")
	})

	// isFleetdPresentOnDevice cannot find a deleted host, and the fleetd install it would queue cannot deliver a secret to a device
	// that still runs fleetd, so it is skipped: its HostLiteByIdentifier mock is unset and would panic.
	for _, tc := range []struct {
		name           string
		metadataStatus int
	}{
		{"a deleted user-driven host is pushed a secret and sent the fleetd install with it", http.StatusOK},
		{"a user-driven push waits for a session that can also send the fleetd install", http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			serveFleetdMetadata(t, tc.metadataStatus)
			userDriven := *orphaned
			userDriven.MDMEnrollUserID = "user@example.com"
			svc, _, st := newService(t, true, false)
			session(t, svc, &userDriven)

			if tc.metadataStatus != http.StatusOK {
				require.Nil(t, st.pushed)
				return
			}
			require.NotNil(t, st.pushed)
			require.Equal(t, syncml.FleetdWindowsInstallerGUID, st.installed.TargetLocURI)
		})
	}

	withHost := *orphaned
	withHost.LinkedHostID = new(uint(1))
	unlinked := *orphaned
	unlinked.HostUUID = ""
	for _, tc := range []struct {
		name                        string
		windowsOneTimeEnrollSecrets bool
		device                      *fleet.MDMWindowsEnrolledDevice
		alreadyPushed               bool
	}{
		{name: "windows one-time enroll secrets disabled", device: orphaned},
		{name: "enrollment never linked to a host", windowsOneTimeEnrollSecrets: true, device: &unlinked},
		{name: "host exists", windowsOneTimeEnrollSecrets: true, device: &withHost},
		{name: "the live secret was already pushed", windowsOneTimeEnrollSecrets: true, device: orphaned, alreadyPushed: true},
	} {
		t.Run("nothing is pushed: "+tc.name, func(t *testing.T) {
			svc, ds, st := newService(t, tc.windowsOneTimeEnrollSecrets, tc.alreadyPushed)
			session(t, svc, tc.device)
			require.Nil(t, st.pushed)
			if !tc.alreadyPushed {
				require.False(t, ds.WindowsMDMEnrollSecretPushedFuncInvoked, "a session that needs no push costs no query")
			}
		})
	}
}
