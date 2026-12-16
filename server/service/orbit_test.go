package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/WatchBeam/clock"
	hostidentity_types "github.com/fleetdm/fleet/v4/ee/pkg/hostidentity/types"
	shared_mdm "github.com/fleetdm/fleet/v4/pkg/mdm"
	"github.com/fleetdm/fleet/v4/pkg/optjson"
	activity_api "github.com/fleetdm/fleet/v4/server/activity/api"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/contexts/capabilities"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	hostctx "github.com/fleetdm/fleet/v4/server/contexts/host"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/contexts/viewer"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/live_query/live_query_mock"
	"github.com/fleetdm/fleet/v4/server/mdm"
	"github.com/fleetdm/fleet/v4/server/mock"
	notifications_api "github.com/fleetdm/fleet/v4/server/notifications/api"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/fleetdm/fleet/v4/server/platform/mysql/testing_utils"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGetOrbitConfigLinuxEscrow(t *testing.T) {
	setupEscrowContext := func() (*mock.Store, fleet.Service, context.Context, *fleet.Host, fleet.Team) {
		ds := new(mock.Store)
		license := &fleet.LicenseInfo{Tier: fleet.TierPremium}
		svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: license, SkipCreateTestUsers: true})
		os := &fleet.OperatingSystem{
			Platform: "ubuntu",
			Version:  "20.04",
		}
		host := &fleet.Host{
			OsqueryHostID:         ptr.String("test"),
			ID:                    1,
			OSVersion:             "Ubuntu 20.04",
			Platform:              "ubuntu",
			DiskEncryptionEnabled: ptr.Bool(true),
		}

		team := fleet.Team{ID: 1}
		teamMDM := fleet.TeamMDM{EnableDiskEncryption: true}
		ds.TeamMDMConfigFunc = func(ctx context.Context, teamID uint) (*fleet.TeamMDM, error) {
			require.Equal(t, team.ID, teamID)
			return &teamMDM, nil
		}
		ds.TeamAgentOptionsFunc = func(ctx context.Context, id uint) (*json.RawMessage, error) {
			return ptr.RawMessage(json.RawMessage(`{}`)), nil
		}
		ds.ListReadyToExecuteScriptsForHostFunc = func(ctx context.Context, hostID uint) ([]*fleet.HostScriptResult, error) {
			return nil, nil
		}
		ds.ListReadyToExecuteSoftwareInstallsFunc = func(ctx context.Context, hostID uint) ([]string, error) {
			return nil, nil
		}
		ds.IsHostConnectedToFleetMDMFunc = func(ctx context.Context, host *fleet.Host) (bool, error) {
			return true, nil
		}
		ds.GetHostMDMFunc = func(ctx context.Context, hostID uint) (*fleet.HostMDM, error) {
			return nil, nil
		}
		ds.GetHostEscrowStateFunc = func(ctx context.Context, hostID uint) (*fleet.HostEscrowState, error) {
			return &fleet.HostEscrowState{Pending: true}, nil
		}
		// the notification is gated on the host fleet's Linux escrow setting
		ds.GetConfigEnableDiskEncryptionFunc = func(ctx context.Context, teamID *uint) (fleet.DiskEncryptionConfig, error) {
			return fleet.DiskEncryptionConfig{LinuxEscrowEnabled: true}, nil
		}
		ds.MarkEscrowSentToAgentFunc = func(ctx context.Context, hostID uint) error {
			return nil
		}

		appCfg := &fleet.AppConfig{MDM: fleet.MDM{EnableDiskEncryption: optjson.SetBool(true)}}
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return appCfg, nil
		}
		ds.GetHostOperatingSystemFunc = func(ctx context.Context, hostID uint) (*fleet.OperatingSystem, error) {
			return os, nil
		}

		ds.GetHostAwaitingConfigurationFunc = func(ctx context.Context, hostUUID string) (bool, error) {
			return false, nil
		}

		ctx = test.HostContext(ctx, host)

		return ds, svc, ctx, host, team
	}

	t.Run("don't check for pending escrow if unsupported platform or encryption is not enabled", func(t *testing.T) {
		ds := new(mock.Store)
		license := &fleet.LicenseInfo{Tier: fleet.TierPremium}
		svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: license, SkipCreateTestUsers: true})
		os := &fleet.OperatingSystem{
			Platform: "rhel",
			Version:  "9.0",
		}
		host := &fleet.Host{
			OsqueryHostID: ptr.String("test"),
			ID:            1,
			OSVersion:     "Red Hat Enterprise Linux 9.0",
			Platform:      "rhel",
		}

		team := fleet.Team{ID: 1}
		teamMDM := fleet.TeamMDM{EnableDiskEncryption: true}
		ds.TeamMDMConfigFunc = func(ctx context.Context, teamID uint) (*fleet.TeamMDM, error) {
			require.Equal(t, team.ID, teamID)
			return &teamMDM, nil
		}
		ds.TeamAgentOptionsFunc = func(ctx context.Context, id uint) (*json.RawMessage, error) {
			return ptr.RawMessage(json.RawMessage(`{}`)), nil
		}
		ds.ListReadyToExecuteScriptsForHostFunc = func(ctx context.Context, hostID uint) ([]*fleet.HostScriptResult, error) {
			return nil, nil
		}
		ds.ListReadyToExecuteSoftwareInstallsFunc = func(ctx context.Context, hostID uint) ([]string, error) {
			return nil, nil
		}
		ds.IsHostConnectedToFleetMDMFunc = func(ctx context.Context, host *fleet.Host) (bool, error) {
			return true, nil
		}
		ds.GetHostMDMFunc = func(ctx context.Context, hostID uint) (*fleet.HostMDM, error) {
			return nil, nil
		}

		appCfg := &fleet.AppConfig{MDM: fleet.MDM{EnableDiskEncryption: optjson.SetBool(true)}}
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return appCfg, nil
		}
		ds.GetHostOperatingSystemFunc = func(ctx context.Context, hostID uint) (*fleet.OperatingSystem, error) {
			return os, nil
		}

		ds.GetHostAwaitingConfigurationFunc = func(ctx context.Context, hostUUID string) (bool, error) {
			return false, nil
		}

		ctx = test.HostContext(ctx, host)

		cfg, err := svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		require.False(t, cfg.Notifications.RunDiskEncryptionEscrow)

		host.OSVersion = "Fedora 38.0"
		cfg, err = svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		require.False(t, cfg.Notifications.RunDiskEncryptionEscrow)
	})

	t.Run("pending escrow sets config flag and clears in DB", func(t *testing.T) {
		ds, svc, ctx, host, team := setupEscrowContext()

		// no-team
		cfg, err := svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		require.True(t, cfg.Notifications.RunDiskEncryptionEscrow)
		require.True(t, ds.MarkEscrowSentToAgentFuncInvoked)

		// with team
		ds.MarkEscrowSentToAgentFuncInvoked = false
		host.TeamID = ptr.Uint(team.ID)
		cfg, err = svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		require.True(t, cfg.Notifications.RunDiskEncryptionEscrow)
		require.True(t, ds.MarkEscrowSentToAgentFuncInvoked)

		// ignore clear escrow errors
		ds.MarkEscrowSentToAgentFuncInvoked = false
		ds.MarkEscrowSentToAgentFunc = func(ctx context.Context, hostID uint) error {
			return errors.New("clear pending escrow")
		}
		cfg, err = svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		require.True(t, cfg.Notifications.RunDiskEncryptionEscrow)
		require.True(t, ds.MarkEscrowSentToAgentFuncInvoked)
	})

	t.Run("escrow turned off after the host went pending", func(t *testing.T) {
		ds, svc, ctx, _, _ := setupEscrowContext()
		// escrow can be disabled while a host is already pending; without this
		// gate the user is prompted for a passphrase that EscrowLUKSData would
		// then discard
		ds.GetConfigEnableDiskEncryptionFunc = func(ctx context.Context, teamID *uint) (fleet.DiskEncryptionConfig, error) {
			return fleet.DiskEncryptionConfig{LinuxEscrowEnabled: false}, nil
		}

		cfg, err := svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		require.False(t, cfg.Notifications.RunDiskEncryptionEscrow)
	})
}

func TestOrbitLUKSDataSave(t *testing.T) {
	t.Run("when private key is set", func(t *testing.T) {
		ds := new(mock.Store)
		license := &fleet.LicenseInfo{Tier: fleet.TierPremium}
		opts := &TestServerOpts{License: license, SkipCreateTestUsers: true}
		svc, ctx := newTestService(t, ds, nil, nil, opts)
		host := &fleet.Host{
			OsqueryHostID: ptr.String("test"),
			Platform:      "ubuntu",
			ID:            1,
		}
		ctx = test.HostContext(ctx, host)

		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{
				MDM: fleet.MDM{
					EnableDiskEncryption: optjson.SetBool(true),
					LinuxSettings:        fleet.LinuxSettings{EnableEscrowDiskEncryptionKey: optjson.SetBool(true)},
				},
			}, nil
		}

		opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, activity activity_api.ActivityDetails) error {
			require.Equal(t, activity.ActivityName(), fleet.ActivityTypeEscrowedDiskEncryptionKey{}.ActivityName())
			return nil
		}

		expectedErrorMessage := "There was an error."
		ds.ReportEscrowErrorFunc = func(ctx context.Context, hostID uint, err string) error {
			require.Equal(t, expectedErrorMessage, err)
			return nil
		}

		// test reporting client errors
		err := svc.EscrowLUKSData(ctx, "foo", "bar", nil, expectedErrorMessage, "", "")
		require.NoError(t, err)
		require.True(t, ds.ReportEscrowErrorFuncInvoked)

		// blank passphrase
		ds.ReportEscrowErrorFuncInvoked = false
		expectedErrorMessage = "passphrase, salt, and key_slot must be provided to escrow LUKS data"
		err = svc.EscrowLUKSData(ctx, "", "bar", new(uint(0)), "", "", "")
		require.Error(t, err)
		require.True(t, ds.ReportEscrowErrorFuncInvoked)

		ds.ReportEscrowErrorFuncInvoked = false
		passphrase, salt := "foo", ""
		var keySlot *uint
		ds.SaveLUKSDataFunc = func(ctx context.Context, incomingHost *fleet.Host, encryptedBase64Passphrase string,
			encryptedBase64Salt string, keySlotToPersist *uint,
		) (bool, error) {
			require.Equal(t, host.ID, incomingHost.ID)
			key := config.TestConfig().Server.PrivateKey

			decryptedPassphrase, err := mdm.DecodeAndDecrypt(encryptedBase64Passphrase, key)
			require.NoError(t, err)
			require.Equal(t, passphrase, decryptedPassphrase)

			decryptedSalt, err := mdm.DecodeAndDecrypt(encryptedBase64Salt, key)
			require.NoError(t, err)
			require.Equal(t, salt, decryptedSalt)

			require.Equal(t, keySlot, keySlotToPersist)

			return true, nil
		}

		// with no salt
		err = svc.EscrowLUKSData(ctx, passphrase, salt, keySlot, "", "", "")
		require.Error(t, err)
		require.True(t, ds.ReportEscrowErrorFuncInvoked)
		require.False(t, ds.SaveLUKSDataFuncInvoked)

		// with no key slot
		ds.ReportEscrowErrorFuncInvoked = false
		salt = "baz"
		err = svc.EscrowLUKSData(ctx, passphrase, salt, keySlot, "", "", "")
		require.Error(t, err)
		require.True(t, ds.ReportEscrowErrorFuncInvoked)
		require.False(t, ds.SaveLUKSDataFuncInvoked)

		// with salt and key slot
		keySlot = ptr.Uint(0)
		ds.ReportEscrowErrorFuncInvoked = false
		err = svc.EscrowLUKSData(ctx, passphrase, salt, keySlot, "", "", "")
		require.NoError(t, err)
		require.False(t, ds.ReportEscrowErrorFuncInvoked)
		require.True(t, ds.SaveLUKSDataFuncInvoked)
		require.True(t, opts.ActivityMock.NewActivityFuncInvoked)
	})

	t.Run("recovery key escrow has no salt or key slot", func(t *testing.T) {
		ds := new(mock.Store)
		license := &fleet.LicenseInfo{Tier: fleet.TierPremium}
		opts := &TestServerOpts{License: license, SkipCreateTestUsers: true}
		svc, ctx := newTestService(t, ds, nil, nil, opts)
		host := &fleet.Host{
			OsqueryHostID: new("test"),
			Platform:      "ubuntu",
			ID:            1,
		}
		ctx = test.HostContext(ctx, host)

		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{
				MDM: fleet.MDM{
					EnableDiskEncryption: optjson.SetBool(true),
					LinuxSettings:        fleet.LinuxSettings{EnableEscrowDiskEncryptionKey: optjson.SetBool(true)},
				},
			}, nil
		}

		opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, activity activity_api.ActivityDetails) error {
			require.Equal(t, activity.ActivityName(), fleet.ActivityTypeEscrowedDiskEncryptionKey{}.ActivityName())
			return nil
		}

		ds.ReportEscrowErrorFunc = func(ctx context.Context, hostID uint, err string) error {
			return nil
		}

		recoveryKey := "55055-39320-64491-48436-47667-15525-36879-32875"
		ds.SaveLUKSDataFunc = func(ctx context.Context, incomingHost *fleet.Host, encryptedBase64Passphrase string,
			encryptedBase64Salt string, keySlotToPersist *uint,
		) (bool, error) {
			require.Equal(t, host.ID, incomingHost.ID)
			key := config.TestConfig().Server.PrivateKey

			decrypted, err := mdm.DecodeAndDecrypt(encryptedBase64Passphrase, key)
			require.NoError(t, err)
			require.Equal(t, recoveryKey, decrypted)

			// snapd owns the LUKS key slots, so a recovery key has no salt or
			// numeric key slot to escrow.
			require.Empty(t, encryptedBase64Salt)
			require.Nil(t, keySlotToPersist)

			return true, nil
		}

		// A recovery key requires no salt or key slot.
		err := svc.EscrowLUKSData(ctx, recoveryKey, "", nil, "", fleet.LUKSKeyTypeRecoveryKey, "")
		require.NoError(t, err)
		require.False(t, ds.ReportEscrowErrorFuncInvoked)
		require.True(t, ds.SaveLUKSDataFuncInvoked)
		require.True(t, opts.ActivityMock.NewActivityFuncInvoked)

		// A recovery key escrow with no key still fails validation.
		ds.SaveLUKSDataFuncInvoked = false
		err = svc.EscrowLUKSData(ctx, "", "", nil, "", fleet.LUKSKeyTypeRecoveryKey, "")
		require.Error(t, err)
		require.False(t, ds.SaveLUKSDataFuncInvoked)

		// Stray salt / key slot on the recovery-key path are rejected, not
		// silently discarded — those fields are meaningless when snapd owns the
		// LUKS key slots, and accepting them would hide client bugs.
		ds.SaveLUKSDataFuncInvoked = false
		err = svc.EscrowLUKSData(ctx, recoveryKey, "some-salt", nil, "", fleet.LUKSKeyTypeRecoveryKey, "")
		require.Error(t, err)
		require.False(t, ds.SaveLUKSDataFuncInvoked)

		ds.SaveLUKSDataFuncInvoked = false
		strayKeySlot := uint(0)
		err = svc.EscrowLUKSData(ctx, recoveryKey, "", &strayKeySlot, "", fleet.LUKSKeyTypeRecoveryKey, "")
		require.Error(t, err)
		require.False(t, ds.SaveLUKSDataFuncInvoked)
	})

	t.Run("fail when no/invalid private key is set", func(t *testing.T) {
		ds := new(mock.Store)
		license := &fleet.LicenseInfo{Tier: fleet.TierPremium}
		host := &fleet.Host{
			OsqueryHostID: ptr.String("test"),
			Platform:      "ubuntu",
			ID:            1,
		}

		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{
				MDM: fleet.MDM{
					EnableDiskEncryption: optjson.SetBool(true),
					LinuxSettings:        fleet.LinuxSettings{EnableEscrowDiskEncryptionKey: optjson.SetBool(true)},
				},
			}, nil
		}

		expectedErrorMessage := "internal error: missing server private key"
		ds.ReportEscrowErrorFunc = func(ctx context.Context, hostID uint, err string) error {
			require.Equal(t, expectedErrorMessage, err)
			return nil
		}

		cfg := config.TestConfig()
		cfg.Server.PrivateKey = ""
		svc, ctx := newTestServiceWithConfig(t, ds, cfg, nil, nil, &TestServerOpts{License: license, SkipCreateTestUsers: true})
		ctx = test.HostContext(ctx, host)
		err := svc.EscrowLUKSData(ctx, "foo", "bar", new(uint(0)), "", "", "")
		require.Error(t, err)
		require.True(t, ds.ReportEscrowErrorFuncInvoked)

		expectedErrorMessage = "internal error: could not encrypt LUKS data: create new cipher: crypto/aes: invalid key size 7"
		ds.ReportEscrowErrorFuncInvoked = false
		cfg.Server.PrivateKey = "invalid"
		svc, ctx = newTestServiceWithConfig(t, ds, cfg, nil, nil, &TestServerOpts{License: license, SkipCreateTestUsers: true})
		ctx = test.HostContext(ctx, host)
		err = svc.EscrowLUKSData(ctx, "foo", "bar", new(uint(0)), "", "", "")
		require.Error(t, err)
		require.True(t, ds.ReportEscrowErrorFuncInvoked)
	})
}

func TestGetOrbitConfigWebSocketTransport(t *testing.T) {
	withOsqueryConfig := func(c *config.WebSocketConfig) { c.OsqueryConfigEnabled = true }
	withDesktop := func(c *config.WebSocketConfig) { c.DesktopEnabled = true }
	setupCtx := func(wsEnabled, orbitConfigEnabled bool, opts ...func(*config.WebSocketConfig)) (fleet.Service, context.Context) {
		ds := new(mock.Store)
		cfg := config.TestConfig()
		cfg.WebSocket.TransportEnabled = wsEnabled
		cfg.WebSocket.OrbitConfigEnabled = orbitConfigEnabled
		cfg.WebSocket.OrbitConfigPollInterval = 5 * time.Minute
		cfg.WebSocket.OsqueryConfigPollInterval = 10 * time.Minute
		cfg.WebSocket.DesktopPollInterval = 15 * time.Minute
		for _, opt := range opts {
			opt(&cfg.WebSocket)
		}
		license := &fleet.LicenseInfo{Tier: fleet.TierPremium}
		svc, ctx := newTestServiceWithConfig(t, ds, cfg, nil, nil, &TestServerOpts{License: license, SkipCreateTestUsers: true})

		ds.TeamMDMConfigFunc = func(ctx context.Context, teamID uint) (*fleet.TeamMDM, error) {
			return &fleet.TeamMDM{}, nil
		}
		ds.TeamAgentOptionsFunc = func(ctx context.Context, id uint) (*json.RawMessage, error) {
			return new(json.RawMessage(`{}`)), nil
		}
		ds.ListReadyToExecuteScriptsForHostFunc = func(ctx context.Context, hostID uint) ([]*fleet.HostScriptResult, error) {
			return nil, nil
		}
		ds.ListReadyToExecuteSoftwareInstallsFunc = func(ctx context.Context, hostID uint) ([]string, error) {
			return nil, nil
		}
		ds.IsHostConnectedToFleetMDMFunc = func(ctx context.Context, host *fleet.Host) (bool, error) {
			return false, nil
		}
		ds.GetHostMDMFunc = func(ctx context.Context, hostID uint) (*fleet.HostMDM, error) {
			return nil, newNotFoundError()
		}
		ds.GetHostEscrowStateFunc = func(ctx context.Context, hostID uint) (*fleet.HostEscrowState, error) {
			return &fleet.HostEscrowState{Pending: false}, nil
		}
		ds.GetHostAwaitingConfigurationFunc = func(ctx context.Context, hostUUID string) (bool, error) {
			return false, nil
		}
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return &fleet.AppConfig{}, nil
		}

		ctx = test.HostContext(ctx, &fleet.Host{
			OsqueryHostID:  new("test"),
			ID:             1,
			Platform:       "ubuntu",
			TeamID:         new(uint(1)),
			LastEnrolledAt: time.Now().Add(-2 * time.Hour),
		})
		return svc, ctx
	}

	// setOrbitEnrolled leaves the host as EnrollOrbit creates it, before
	// osquery enrolls.
	setOrbitEnrolled := func(host *fleet.Host) {
		host.OsqueryHostID = new("test")
		host.LastEnrolledAt = common_mysql.GetDefaultNonZeroTime()
		host.OrbitNodeKey = new("orbit-node-key")
		host.NodeKey = host.OrbitNodeKey
	}

	t.Run("enabled", func(t *testing.T) {
		svc, ctx := setupCtx(true, false)
		cfg, err := svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		require.NotNil(t, cfg.WebSocketTransport)
		require.True(t, cfg.WebSocketTransport.Enabled)
		// No orbit config nudges, so orbit keeps its default poll interval.
		require.Nil(t, cfg.WebSocketTransport.OrbitConfigPollInterval)
		require.Nil(t, cfg.WebSocketTransport.OsqueryConfigPollInterval)
		require.Nil(t, cfg.WebSocketTransport.DesktopPollInterval)
	})

	t.Run("desktop nudges send the poll interval, also to onboarding hosts", func(t *testing.T) {
		svc, ctx := setupCtx(true, false, withDesktop)
		cfg, err := svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		require.NotNil(t, cfg.WebSocketTransport)
		require.Equal(t, new(900), cfg.WebSocketTransport.DesktopPollInterval)
		require.Nil(t, cfg.WebSocketTransport.OrbitConfigPollInterval)
		require.Nil(t, cfg.WebSocketTransport.OsqueryConfigPollInterval)

		host, _ := hostctx.FromContext(ctx)
		setOrbitEnrolled(host)
		cfg, err = svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		require.Equal(t, new(900), cfg.WebSocketTransport.DesktopPollInterval)

		host.TeamID = nil
		cfg, err = svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		require.Equal(t, new(900), cfg.WebSocketTransport.DesktopPollInterval)
	})

	t.Run("osquery config nudges send the poll interval", func(t *testing.T) {
		svc, ctx := setupCtx(true, false, withOsqueryConfig)
		cfg, err := svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		require.NotNil(t, cfg.WebSocketTransport)
		require.Equal(t, new(600), cfg.WebSocketTransport.OsqueryConfigPollInterval)
		require.Nil(t, cfg.WebSocketTransport.OrbitConfigPollInterval)
	})

	t.Run("onboarding hosts keep osquery's config plugin", func(t *testing.T) {
		svc, ctx := setupCtx(true, false, withOsqueryConfig)
		host, _ := hostctx.FromContext(ctx)
		host.LastEnrolledAt = time.Now().Add(-time.Minute)
		cfg, err := svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		require.NotNil(t, cfg.WebSocketTransport)
		require.Nil(t, cfg.WebSocketTransport.OsqueryConfigPollInterval)

		setOrbitEnrolled(host)
		cfg, err = svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		require.Nil(t, cfg.WebSocketTransport.OsqueryConfigPollInterval)
	})

	t.Run("orbit config nudges send the poll interval", func(t *testing.T) {
		svc, ctx := setupCtx(true, true)
		cfg, err := svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		require.NotNil(t, cfg.WebSocketTransport)
		require.Equal(t, new(300), cfg.WebSocketTransport.OrbitConfigPollInterval)
	})

	t.Run("onboarding hosts keep the default poll interval", func(t *testing.T) {
		svc, ctx := setupCtx(true, true)
		host, _ := hostctx.FromContext(ctx)
		host.LastEnrolledAt = time.Now().Add(-time.Minute)
		cfg, err := svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		require.NotNil(t, cfg.WebSocketTransport)
		require.Nil(t, cfg.WebSocketTransport.OrbitConfigPollInterval)

		setOrbitEnrolled(host)
		cfg, err = svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		require.Nil(t, cfg.WebSocketTransport.OrbitConfigPollInterval)
	})

	t.Run("disabled omits the directive", func(t *testing.T) {
		svc, ctx := setupCtx(false, false)
		cfg, err := svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		require.Nil(t, cfg.WebSocketTransport)
	})
}

func TestGetOrbitConfigScriptTimeoutFallback(t *testing.T) {
	setupCtx := func(teamAgentOpts, globalAgentOpts *json.RawMessage) (fleet.Service, context.Context, *mock.Store) {
		ds := new(mock.Store)
		license := &fleet.LicenseInfo{Tier: fleet.TierPremium}
		svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: license, SkipCreateTestUsers: true})

		team := fleet.Team{ID: 1}
		ds.TeamMDMConfigFunc = func(ctx context.Context, teamID uint) (*fleet.TeamMDM, error) {
			return &fleet.TeamMDM{}, nil
		}
		ds.TeamAgentOptionsFunc = func(ctx context.Context, id uint) (*json.RawMessage, error) {
			return teamAgentOpts, nil
		}
		ds.ListReadyToExecuteScriptsForHostFunc = func(ctx context.Context, hostID uint) ([]*fleet.HostScriptResult, error) {
			return nil, nil
		}
		ds.ListReadyToExecuteSoftwareInstallsFunc = func(ctx context.Context, hostID uint) ([]string, error) {
			return nil, nil
		}
		ds.IsHostConnectedToFleetMDMFunc = func(ctx context.Context, host *fleet.Host) (bool, error) {
			return false, nil
		}
		ds.GetHostMDMFunc = func(ctx context.Context, hostID uint) (*fleet.HostMDM, error) {
			return nil, newNotFoundError()
		}
		ds.GetHostEscrowStateFunc = func(ctx context.Context, hostID uint) (*fleet.HostEscrowState, error) {
			return &fleet.HostEscrowState{Pending: false}, nil
		}
		ds.GetHostAwaitingConfigurationFunc = func(ctx context.Context, hostUUID string) (bool, error) {
			return false, nil
		}
		appCfg := &fleet.AppConfig{AgentOptions: globalAgentOpts}
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return appCfg, nil
		}

		ctx = test.HostContext(ctx, &fleet.Host{
			OsqueryHostID: new("test"),
			ID:            1,
			Platform:      "ubuntu",
			TeamID:        &team.ID,
		})
		return svc, ctx, ds
	}

	t.Run("team timeout set wins over global", func(t *testing.T) {
		team := new(json.RawMessage(`{"script_execution_timeout": 600}`))
		global := new(json.RawMessage(`{"config": {}, "script_execution_timeout": 1200}`))
		svc, ctx, _ := setupCtx(team, global)

		cfg, err := svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		require.Equal(t, 600, cfg.ScriptExeTimeout)
	})

	t.Run("team timeout unset falls back to global", func(t *testing.T) {
		team := new(json.RawMessage(`{}`))
		global := new(json.RawMessage(`{"config": {}, "script_execution_timeout": 1200}`))
		svc, ctx, _ := setupCtx(team, global)

		cfg, err := svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		require.Equal(t, 1200, cfg.ScriptExeTimeout)
	})

	t.Run("team timeout zero falls back to global", func(t *testing.T) {
		team := new(json.RawMessage(`{"script_execution_timeout": 0}`))
		global := new(json.RawMessage(`{"config": {}, "script_execution_timeout": 900}`))
		svc, ctx, _ := setupCtx(team, global)

		cfg, err := svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		require.Equal(t, 900, cfg.ScriptExeTimeout)
	})

	t.Run("team and global both unset", func(t *testing.T) {
		team := new(json.RawMessage(`{}`))
		global := new(json.RawMessage(`{"config": {}}`))
		svc, ctx, _ := setupCtx(team, global)

		cfg, err := svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		require.Equal(t, 0, cfg.ScriptExeTimeout)
	})

	t.Run("nil global agent options, team unset", func(t *testing.T) {
		team := new(json.RawMessage(`{}`))
		svc, ctx, _ := setupCtx(team, nil)

		cfg, err := svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		require.Equal(t, 0, cfg.ScriptExeTimeout)
	})
}

func TestGetSoftwareInstallDetails(t *testing.T) {
	t.Run("hosts can't get each others installers", func(t *testing.T) {
		ds := new(mock.Store)
		license := &fleet.LicenseInfo{Tier: fleet.TierPremium}
		svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: license, SkipCreateTestUsers: true})

		ds.GetSoftwareInstallDetailsFunc = func(ctx context.Context, executionId string) (*fleet.SoftwareInstallDetails, error) {
			return &fleet.SoftwareInstallDetails{
				HostID: 1,
			}, nil
		}

		ds.GetHostMDMFunc = func(ctx context.Context, hostID uint) (*fleet.HostMDM, error) {
			return &fleet.HostMDM{
				IsServer:         false,
				InstalledFromDep: true,
				Enrolled:         true,
				Name:             fleet.WellKnownMDMFleet,
				ConnectedToFleet: true,
			}, nil
		}

		goodCtx := test.HostContext(ctx, &fleet.Host{
			OsqueryHostID: ptr.String("test"),
			ID:            1,
		})

		badCtx := test.HostContext(ctx, &fleet.Host{
			OsqueryHostID: ptr.String("test"),
			ID:            2,
		})

		d1, err := svc.GetSoftwareInstallDetails(goodCtx, "")
		require.NoError(t, err)
		require.Equal(t, uint(1), d1.HostID)

		d2, err := svc.GetSoftwareInstallDetails(badCtx, "")
		require.Error(t, err)
		require.Nil(t, d2)
	})
}

func TestShouldRetrySoftwareInstall(t *testing.T) {
	svc := &Service{
		logger: slog.New(slog.DiscardHandler),
	}
	ctx := context.Background()

	t.Run("nil attempt number returns false", func(t *testing.T) {
		hsi := &fleet.HostSoftwareInstallerResult{
			AttemptNumber: nil,
		}
		shouldRetry, err := svc.shouldRetrySoftwareInstall(ctx, hsi)
		require.NoError(t, err)
		require.False(t, shouldRetry)
	})

	t.Run("attempt below max returns true", func(t *testing.T) {
		for _, attempt := range []int{1, 2} {
			hsi := &fleet.HostSoftwareInstallerResult{
				AttemptNumber: ptr.Int(attempt),
			}
			shouldRetry, err := svc.shouldRetrySoftwareInstall(ctx, hsi)
			require.NoError(t, err)
			require.True(t, shouldRetry, "attempt %d should retry", attempt)
		}
	})

	t.Run("attempt at max returns false", func(t *testing.T) {
		hsi := &fleet.HostSoftwareInstallerResult{
			AttemptNumber: ptr.Int(fleet.MaxSoftwareInstallAttempts),
		}
		shouldRetry, err := svc.shouldRetrySoftwareInstall(ctx, hsi)
		require.NoError(t, err)
		require.False(t, shouldRetry)
	})

	t.Run("attempt above max returns false", func(t *testing.T) {
		hsi := &fleet.HostSoftwareInstallerResult{
			AttemptNumber: ptr.Int(fleet.MaxSoftwareInstallAttempts + 1),
		}
		shouldRetry, err := svc.shouldRetrySoftwareInstall(ctx, hsi)
		require.NoError(t, err)
		require.False(t, shouldRetry)
	})
}

func TestRetrySoftwareInstall(t *testing.T) {
	ds := new(mock.Store)
	svc := &Service{
		ds:     ds,
		logger: slog.New(slog.DiscardHandler),
	}
	ctx := context.Background()

	installerID := uint(42)
	userID := uint(7)
	host := &fleet.Host{ID: 1}
	hsi := &fleet.HostSoftwareInstallerResult{
		SoftwareInstallerID: &installerID,
		SelfService:         true,
		UserID:              &userID,
		AttemptNumber:       ptr.Int(1),
	}

	var capturedOpts fleet.HostSoftwareInstallOptions
	var capturedInstallerID uint
	ds.InsertSoftwareInstallRequestFunc = func(ctx context.Context, hostID uint, softwareInstallerID uint, opts fleet.HostSoftwareInstallOptions) (string, error) {
		require.Equal(t, host.ID, hostID)
		capturedInstallerID = softwareInstallerID
		capturedOpts = opts
		return "new-uuid", nil
	}
	// By default the frozen installer is still the active one for its title.
	ds.ResolveActiveInstallerForRetryFunc = func(ctx context.Context, installerID uint) (uint, error) {
		return installerID, nil
	}

	t.Run("preserves self-service and user ID", func(t *testing.T) {
		err := svc.retrySoftwareInstall(ctx, host, hsi, false)
		require.NoError(t, err)
		require.True(t, ds.InsertSoftwareInstallRequestFuncInvoked)
		require.Equal(t, installerID, capturedInstallerID)
		require.True(t, capturedOpts.SelfService)
		require.NotNil(t, capturedOpts.UserID)
		require.Equal(t, userID, *capturedOpts.UserID)
		require.False(t, capturedOpts.ForSetupExperience)
		require.True(t, capturedOpts.WithRetries)
	})

	t.Run("passes setup experience flag", func(t *testing.T) {
		ds.InsertSoftwareInstallRequestFuncInvoked = false
		err := svc.retrySoftwareInstall(ctx, host, hsi, true)
		require.NoError(t, err)
		require.True(t, ds.InsertSoftwareInstallRequestFuncInvoked)
		require.True(t, capturedOpts.ForSetupExperience)
	})

	t.Run("retries the active installer after a version change", func(t *testing.T) {
		const activeID = uint(99)
		ds.ResolveActiveInstallerForRetryFunc = func(ctx context.Context, gotID uint) (uint, error) {
			require.Equal(t, installerID, gotID)
			return activeID, nil
		}
		ds.InsertSoftwareInstallRequestFuncInvoked = false
		err := svc.retrySoftwareInstall(ctx, host, hsi, false)
		require.NoError(t, err)
		require.True(t, ds.InsertSoftwareInstallRequestFuncInvoked)
		require.Equal(t, activeID, capturedInstallerID, "retry targets the current active installer, not the frozen one")
	})
}

func TestRetryPolicyAutomationSoftwareInstall(t *testing.T) {
	ds := new(mock.Store)
	svc := &Service{ds: ds, logger: slog.New(slog.DiscardHandler)}
	ctx := context.Background()

	frozenID := uint(42)
	policyID := uint(5)
	host := &fleet.Host{ID: 1}
	hsi := &fleet.HostSoftwareInstallerResult{
		SoftwareInstallerID: &frozenID,
		PolicyID:            &policyID,
		AttemptNumber:       new(1),
	}

	var capturedInstallerID uint
	var capturedOpts fleet.HostSoftwareInstallOptions
	ds.InsertSoftwareInstallRequestFunc = func(ctx context.Context, hostID uint, softwareInstallerID uint, opts fleet.HostSoftwareInstallOptions) (string, error) {
		require.Equal(t, host.ID, hostID)
		capturedInstallerID = softwareInstallerID
		capturedOpts = opts
		return "new-uuid", nil
	}

	t.Run("retries the frozen installer when it is still active", func(t *testing.T) {
		ds.ResolveActiveInstallerForRetryFunc = func(ctx context.Context, id uint) (uint, error) { return id, nil }
		ds.InsertSoftwareInstallRequestFuncInvoked = false
		require.NoError(t, svc.retrySoftwareInstall(ctx, host, hsi, false))
		require.True(t, ds.InsertSoftwareInstallRequestFuncInvoked)
		require.Equal(t, frozenID, capturedInstallerID)
		require.Equal(t, &policyID, capturedOpts.PolicyID)
	})

	t.Run("retries the active installer after a version change", func(t *testing.T) {
		const activeID = uint(99)
		ds.ResolveActiveInstallerForRetryFunc = func(ctx context.Context, id uint) (uint, error) {
			require.Equal(t, frozenID, id)
			return activeID, nil
		}
		ds.InsertSoftwareInstallRequestFuncInvoked = false
		require.NoError(t, svc.retrySoftwareInstall(ctx, host, hsi, false))
		require.True(t, ds.InsertSoftwareInstallRequestFuncInvoked)
		require.Equal(t, activeID, capturedInstallerID, "policy retry targets the current active installer, not the frozen one")
		require.Equal(t, &policyID, capturedOpts.PolicyID)
	})

	t.Run("policy retry keeps the app open decision and does not use with_retries", func(t *testing.T) {
		ds.ResolveActiveInstallerForRetryFunc = func(ctx context.Context, id uint) (uint, error) { return id, nil }
		patchHSI := &fleet.HostSoftwareInstallerResult{
			SoftwareInstallerID:     &frozenID,
			PolicyID:                &policyID,
			AttemptNumber:           new(1),
			OverridePreInstallQuery: true,
		}
		require.NoError(t, svc.retrySoftwareInstall(ctx, host, patchHSI, false))
		require.True(t, capturedOpts.OverridePreInstallQuery)
		require.False(t, capturedOpts.WithRetries)
		require.False(t, capturedOpts.SelfService)
		require.Nil(t, capturedOpts.UserID)
	})
}

func TestGetSoftwareInstallerAttemptNumber(t *testing.T) {
	ds := new(mock.Store)
	svc := &Service{
		ds:     ds,
		logger: slog.New(slog.DiscardHandler),
	}
	ctx := context.Background()
	host := &fleet.Host{ID: 1}

	t.Run("returns nil when install not found", func(t *testing.T) {
		var currentInstall *fleet.HostSoftwareInstallerResult
		result, err := svc.getSoftwareInstallerAttemptNumber(ctx, host, currentInstall)
		require.NoError(t, err)
		require.Nil(t, result)
	})

	t.Run("returns nil when software installer ID is nil", func(t *testing.T) {
		currentInstall := &fleet.HostSoftwareInstallerResult{SoftwareInstallerID: nil}
		result, err := svc.getSoftwareInstallerAttemptNumber(ctx, host, currentInstall)
		require.NoError(t, err)
		require.Nil(t, result)
	})

	t.Run("counts policy install attempts", func(t *testing.T) {
		policyID := uint(10)
		installerID := uint(20)
		currentInstall := &fleet.HostSoftwareInstallerResult{
			SoftwareInstallerID: &installerID,
			PolicyID:            &policyID,
		}
		ds.CountHostSoftwareInstallAttemptsFunc = func(ctx context.Context, hostID, siID, polID uint) (int, error) {
			require.Equal(t, host.ID, hostID)
			require.Equal(t, installerID, siID)
			require.Equal(t, policyID, polID)
			return 2, nil
		}
		result, err := svc.getSoftwareInstallerAttemptNumber(ctx, host, currentInstall)
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, 2, *result)
		require.True(t, ds.CountHostSoftwareInstallAttemptsFuncInvoked)
	})

	t.Run("returns attempt number from install for non-policy retry-eligible install", func(t *testing.T) {
		installerID := uint(20)
		attemptNum := 2
		currentInstall := &fleet.HostSoftwareInstallerResult{
			SoftwareInstallerID: &installerID,
			PolicyID:            nil, // non-policy install
			AttemptNumber:       &attemptNum,
		}
		ds.CountHostSoftwareInstallAttemptsFuncInvoked = false
		result, err := svc.getSoftwareInstallerAttemptNumber(ctx, host, currentInstall)
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Equal(t, 2, *result)
		require.False(t, ds.CountHostSoftwareInstallAttemptsFuncInvoked)
	})

	t.Run("returns nil for non-policy install without retry support", func(t *testing.T) {
		installerID := uint(20)
		currentInstall := &fleet.HostSoftwareInstallerResult{
			SoftwareInstallerID: &installerID,
			PolicyID:            nil, // non-policy install
			AttemptNumber:       nil, // not created with WithRetries
		}
		ds.CountHostSoftwareInstallAttemptsFuncInvoked = false
		result, err := svc.getSoftwareInstallerAttemptNumber(ctx, host, currentInstall)
		require.NoError(t, err)
		require.Nil(t, result)
		require.False(t, ds.CountHostSoftwareInstallAttemptsFuncInvoked)
	})
}

func TestSoftwareInstallReplicaLag(t *testing.T) {
	// Create datastore with dummy replica to simulate replication lag
	opts := &testing_utils.DatastoreTestOptions{DummyReplica: true}
	ds := mysqltest.CreateMySQLDSWithOptions(t, opts)
	defer ds.Close()

	attemptCounter := NewMemSoftwareInstallAttemptCounter()
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{InstallAttemptCounter: attemptCounter})

	// Create admin user
	user, err := ds.NewUser(ctx, &fleet.User{
		Name:       "Admin",
		Password:   []byte("p4ssw0rd.123"),
		Email:      "admin@example.com",
		GlobalRole: ptr.String(fleet.RoleAdmin),
	})
	require.NoError(t, err)
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: user})

	// Create a host
	host := test.NewHost(t, ds, "host1", "10.0.0.1", "host1Key", "host1UUID", time.Now())
	opts.RunReplication("hosts")

	// Create a policy
	policy, err := ds.NewGlobalPolicy(ctx, &user.ID, fleet.PolicyPayload{
		Name:  "test policy",
		Query: "SELECT 1;",
	})
	require.NoError(t, err)
	opts.RunReplication("policies")

	// Create software installer
	payload := &fleet.UploadSoftwareInstallerPayload{
		InstallScript:   "echo 'installing'",
		Filename:        "test_installer.pkg",
		StorageID:       uuid.New().String(),
		Title:           "Test Software",
		Version:         "1.0.0",
		Source:          "apps",
		Platform:        "darwin",
		UserID:          user.ID,
		TeamID:          nil,
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	}
	installerID, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, payload)
	require.NoError(t, err)
	opts.RunReplication("software_installers", "software_titles")

	// Mark policy as failing for the host
	_, err = ds.RecordPolicyQueryExecutions(ctx, host, map[uint]*bool{policy.ID: new(false)}, time.Now(), false, nil)
	require.NoError(t, err)
	opts.RunReplication("policy_membership")

	// simulate Orbit picking up upcoming_activity and activating
	installUUID := uuid.New().String()
	var titleID uint
	mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		err := sqlx.GetContext(ctx, q, &titleID,
			`SELECT title_id FROM software_installers WHERE id = ?`, installerID)
		if err != nil {
			return err
		}

		_, err = q.ExecContext(ctx, `
			INSERT INTO host_software_installs (
				execution_id, host_id, software_installer_id, policy_id,
				installer_filename, version, software_title_id, software_title_name
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		`, installUUID, host.ID, installerID, policy.ID,
			payload.Filename, payload.Version, titleID, payload.Title)
		return err
	})

	var attemptNumberBeforeResult *int
	mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &attemptNumberBeforeResult,
			`SELECT attempt_number FROM host_software_installs WHERE execution_id = ?`,
			installUUID)
	})
	require.Nil(t, attemptNumberBeforeResult, "attempt_number should be NULL after activation")

	// Make the activated install available to replica
	opts.RunReplication("host_software_installs")

	result := &fleet.HostSoftwareInstallResultPayload{
		HostID:                host.ID,
		InstallUUID:           installUUID,
		InstallScriptExitCode: ptr.Int(1), // Failed
		InstallScriptOutput:   ptr.String("install failed"),
	}
	ctx = hostctx.NewContext(ctx, host)
	err = svc.SaveHostSoftwareInstallResult(ctx, result)
	require.NoError(t, err, "SaveHostSoftwareInstallResult should use primary DB to avoid replication lag")

	// Verify the attempt_number was set in the primary
	var attemptNumberInWriter *int
	mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &attemptNumberInWriter,
			`SELECT attempt_number FROM host_software_installs WHERE execution_id = ?`,
			installUUID)
	})
	require.NotNil(t, attemptNumberInWriter, "attempt_number should be set in primary after result is reported")
	require.Equal(t, 1, *attemptNumberInWriter, "first attempt should be 1")

	// verify retry was scheduled, and that we did not throw an error because of nil attempt_number
	var retryCount int
	mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &retryCount,
			`SELECT COUNT(*) FROM upcoming_activities
			WHERE activity_type = 'software_install'`,
		)
	})
	require.Equal(t, 1, retryCount, "should have scheduled a retry in upcoming_activities")

	// Count the install attempt, the failed policy install should count once
	attempts, err := attemptCounter.CountAttempts(ctx, host.ID, installerID)
	require.NoError(t, err)
	require.Equal(t, 1, attempts)

	// Send the same result again while the replica still has the install as pending, the count
	// should not change
	err = svc.SaveHostSoftwareInstallResult(ctx, result)
	require.NoError(t, err)
	attempts, err = attemptCounter.CountAttempts(ctx, host.ID, installerID)
	require.NoError(t, err)
	require.Equal(t, 1, attempts)
}

// TestSaveHostSoftwareInstallResultAppOpenSkip verifies that an app-open result on a patch-when-closed
// policy install is a skip (attempt_number=0, no retry, activity flagged), while an ordinary empty
// pre_install_query on a non-managed policy still fails, counts, and retries.
func TestSaveHostSoftwareInstallResultAppOpenSkip(t *testing.T) {
	ds := mysqltest.CreateMySQLDS(t)
	defer ds.Close()

	opts := &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}, SkipCreateTestUsers: true}
	svc, ctx := newTestService(t, ds, nil, nil, opts)

	// The test service mocks the activity service, so capture emitted activities by install UUID.
	installedActivities := make(map[string]fleet.ActivityTypeInstalledSoftware)
	opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, activity activity_api.ActivityDetails) error {
		if a, ok := activity.(fleet.ActivityTypeInstalledSoftware); ok {
			installedActivities[a.InstallUUID] = a
		}
		return nil
	}

	opts.NotificationsMock.CreateNotificationFunc = func(_ context.Context, notification *notifications_api.EndUserNotification) (*notifications_api.EndUserNotification, error) {
		created := *notification
		created.UUID = uuid.NewString()
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `
				INSERT INTO notifications_end_user (uuid, host_id, status, kind, payload, expires_at)
				VALUES (?, ?, ?, ?, ?, ?)
			`, created.UUID, created.HostID, notifications_api.EndUserNotificationPending,
				created.Kind, created.Payload, created.ExpiresAt)
			return err
		})
		return &created, nil
	}

	// batching reads back what the create above wrote
	opts.NotificationsMock.NotificationAwaitingDisplayFunc = func(_ context.Context, hostID uint, kind string) (*notifications_api.EndUserNotification, error) {
		var awaiting []struct {
			UUID    string          `db:"uuid"`
			Payload json.RawMessage `db:"payload"`
		}
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &awaiting, `
				SELECT uuid, payload FROM notifications_end_user
				WHERE host_id = ? AND kind = ? AND status IN (?, ?) AND displayed_at IS NULL
				ORDER BY id DESC LIMIT 1`,
				hostID, kind, notifications_api.EndUserNotificationPending, notifications_api.EndUserNotificationDispatched)
		})
		if len(awaiting) == 0 {
			return nil, nil
		}
		return &notifications_api.EndUserNotification{
			UUID: awaiting[0].UUID, HostID: hostID, Kind: kind, Payload: awaiting[0].Payload,
		}, nil
	}

	user, err := ds.NewUser(ctx, &fleet.User{
		Name:       "Admin",
		Password:   []byte("p4ssw0rd.123"),
		Email:      "admin@example.com",
		GlobalRole: new(fleet.RoleAdmin),
	})
	require.NoError(t, err)
	ctx = viewer.NewContext(ctx, viewer.Viewer{User: user})

	// patch_when_closed is only valid on a team policy, never global: it forces continuous
	// automations and a title-bound patch policy, both rejected on "All fleets".
	team, err := ds.NewTeam(ctx, &fleet.Team{Name: "patch-when-closed-team"})
	require.NoError(t, err)

	installerPayload := &fleet.UploadSoftwareInstallerPayload{
		InstallScript:   "echo 'installing'",
		Filename:        "test_installer.pkg",
		StorageID:       uuid.New().String(),
		Title:           "Test Software",
		Version:         "1.0.0",
		Source:          "apps",
		Platform:        "darwin",
		UserID:          user.ID,
		TeamID:          &team.ID,
		ValidatedLabels: &fleet.LabelIdentsWithScope{},
	}
	installerID, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, installerPayload)
	require.NoError(t, err)

	var titleID uint
	mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &titleID,
			`SELECT title_id FROM software_installers WHERE id = ?`, installerID)
	})

	// createFailingPolicy makes a failing team policy for the host so a retry would be eligible.
	// patchColumn names the patch option to turn on ("" for neither); neither is settable via the
	// create path yet, so set it directly.
	createFailingPolicy := func(t *testing.T, host *fleet.Host, patchColumn string) uint {
		policy, err := ds.NewTeamPolicy(ctx, team.ID, &user.ID, fleet.PolicyPayload{
			Name:  "policy-" + uuid.NewString(),
			Query: "SELECT 1;",
		})
		require.NoError(t, err)
		var stmt string
		switch patchColumn {
		case "patch_when_closed":
			stmt = `UPDATE policies SET patch_when_closed = 1 WHERE id = ?`
		case "notify_before_patching":
			stmt = `UPDATE policies SET notify_before_patching = 1 WHERE id = ?`
		case "patch_deadline":
			stmt = `UPDATE policies SET patch_deadline = 1 WHERE id = ?`
		}
		if stmt != "" {
			mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				_, err := q.ExecContext(ctx, stmt, policy.ID)
				return err
			})
		}
		_, err = ds.RecordPolicyQueryExecutions(ctx, host, map[uint]*bool{policy.ID: new(false)}, time.Now(), false, nil)
		require.NoError(t, err)
		return policy.ID
	}

	// insertPendingInstall queues a pending policy-automation install, returning its execution id.
	// overridePreInstallQuery is on for a patch policy install, off for an "Update now" install.
	// patch_when_closed is snapshotted from the policy at insert time, matching what the
	// real activateNextSoftwareInstallActivity write path does.
	insertPendingInstall := func(t *testing.T, host *fleet.Host, policyID uint, overridePreInstallQuery bool) string {
		installUUID := uuid.New().String()
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `
				INSERT INTO host_software_installs (
					execution_id, host_id, software_installer_id, policy_id, patch_when_closed,
					installer_filename, version, software_title_id, software_title_name,
					override_pre_install_query
				)
				SELECT ?, ?, ?, ?, COALESCE(p.patch_when_closed, 0), ?, ?, ?, ?, ?
				FROM policies p WHERE p.id = ?
			`, installUUID, host.ID, installerID, policyID,
				installerPayload.Filename, installerPayload.Version, titleID, installerPayload.Title,
				overridePreInstallQuery, policyID)
			return err
		})
		return installUUID
	}

	getAttemptNumber := func(t *testing.T, installUUID string) *int {
		var attempt *int
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &attempt,
				`SELECT attempt_number FROM host_software_installs WHERE execution_id = ?`, installUUID)
		})
		return attempt
	}

	countPendingRetries := func(t *testing.T, hostID uint) int {
		var n int
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &n,
				`SELECT COUNT(*) FROM upcoming_activities WHERE activity_type = 'software_install' AND host_id = ?`, hostID)
		})
		return n
	}

	t.Run("app open -> skip, no attempt consumed, no retry, activity flagged", func(t *testing.T) {
		host := test.NewHost(t, ds, "skip-host", "10.0.0.1", uuid.NewString(), uuid.NewString(), time.Now())
		require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host.ID})))
		installUUID := insertPendingInstall(t, host, createFailingPolicy(t, host, "patch_when_closed"), true)

		result := &fleet.HostSoftwareInstallResultPayload{
			HostID:                    host.ID,
			InstallUUID:               installUUID,
			PreInstallConditionOutput: new(""),
		}
		hctx := hostctx.NewContext(ctx, host)
		require.NoError(t, svc.SaveHostSoftwareInstallResult(hctx, result))

		attempt := getAttemptNumber(t, installUUID)
		require.NotNil(t, attempt)
		require.Equal(t, 0, *attempt, "skip must not consume a retry attempt")

		require.Equal(t, 0, countPendingRetries(t, host.ID), "skip must not queue an immediate retry")

		act, ok := installedActivities[installUUID]
		require.True(t, ok, "an installed_software activity should have been emitted")
		require.Equal(t, string(fleet.SoftwareInstallFailed), act.Status)
		require.True(t, act.SkippedInstall, "activity should be flagged as an app-open skip")
		require.True(t, act.PatchWhenClosed, "a skip must record which patch option its install ran under")
		require.False(t, act.NotifyBeforePatching)
		require.False(t, act.PatchDeadline)

		// The host software list must surface the skip so the UI can render "Patch
		// skipped" instead of "Failed" for the row (issue #52297).
		host.TeamID = &team.ID
		sw, _, err := ds.ListHostSoftware(ctx, host, fleet.HostSoftwareTitleListOptions{
			ListOptions:                fleet.ListOptions{PerPage: 100, OrderKey: "name"},
			IncludeAvailableForInstall: true,
		})
		require.NoError(t, err)
		var found *fleet.HostSoftwareWithInstaller
		for _, s := range sw {
			if s.ID == titleID {
				found = s
				break
			}
		}
		require.NotNil(t, found, "the skipped install's title must appear in the host software list")
		require.NotNil(t, found.Status)
		require.Equal(t, fleet.SoftwareInstallFailed, *found.Status)
		require.True(t, found.SkippedInstall, "response must flag the row as a patch-when-closed skip")

		// Regression guard for the snapshotting design: the classification lives
		// on host_software_installs.override_pre_install_query (persisted at
		// activation), so mutating or deleting the source policy must NOT relabel the row.
		policyIDForSkip := *installedActivities[installUUID].PolicyID
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE policies SET patch_when_closed = 0 WHERE id = ?`, policyIDForSkip)
			return err
		})
		sw, _, err = ds.ListHostSoftware(ctx, host, fleet.HostSoftwareTitleListOptions{
			ListOptions:                fleet.ListOptions{PerPage: 100, OrderKey: "name"},
			IncludeAvailableForInstall: true,
		})
		require.NoError(t, err)
		found = nil
		for _, s := range sw {
			if s.ID == titleID {
				found = s
				break
			}
		}
		require.NotNil(t, found, "refreshed response after toggling patch_when_closed must still contain the title")
		require.True(t, found.SkippedInstall, "toggling patch_when_closed off must not reclassify the historical skip")

		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `DELETE FROM policies WHERE id = ?`, policyIDForSkip)
			return err
		})
		sw, _, err = ds.ListHostSoftware(ctx, host, fleet.HostSoftwareTitleListOptions{
			ListOptions:                fleet.ListOptions{PerPage: 100, OrderKey: "name"},
			IncludeAvailableForInstall: true,
		})
		require.NoError(t, err)
		found = nil
		for _, s := range sw {
			if s.ID == titleID {
				found = s
				break
			}
		}
		require.NotNil(t, found, "refreshed response after deleting the policy must still contain the title")
		require.True(t, found.SkippedInstall, "deleting the source policy (ON DELETE SET NULL) must not reclassify the skip")
	})

	t.Run("notify before patching -> skip carrying its own output copy", func(t *testing.T) {
		host := test.NewHost(t, ds, "notify-host", "10.0.0.4", uuid.NewString(), uuid.NewString(), time.Now())
		require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host.ID})))
		installUUID := insertPendingInstall(t, host, createFailingPolicy(t, host, "notify_before_patching"), true)

		result := &fleet.HostSoftwareInstallResultPayload{
			HostID:                    host.ID,
			InstallUUID:               installUUID,
			PreInstallConditionOutput: new(""),
		}
		hctx := hostctx.NewContext(ctx, host)
		require.NoError(t, svc.SaveHostSoftwareInstallResult(hctx, result))

		attempt := getAttemptNumber(t, installUUID)
		require.NotNil(t, attempt)
		require.Equal(t, 0, *attempt, "skip must not consume a retry attempt")

		require.Equal(t, 0, countPendingRetries(t, host.ID), "skip must not queue an immediate retry")

		act, ok := installedActivities[installUUID]
		require.True(t, ok, "an installed_software activity should have been emitted")
		require.True(t, act.SkippedInstall, "activity should be flagged as an app-open skip")
		require.False(t, act.PatchWhenClosed, "a notify before patching skip records patch_when_closed false")
		require.True(t, act.NotifyBeforePatching, "the activity payload must carry notify_before_patching so the automation activities table can tell notify from deadline")
		require.False(t, act.PatchDeadline)

		// The two patch options are told apart by the pre-install output the details modal shows.
		res, err := ds.GetSoftwareInstallResults(ctx, installUUID)
		require.NoError(t, err)
		require.True(t, res.NotifyBeforePatching)
		require.False(t, res.PatchWhenClosed)
		res.EnhanceOutputDetails()
		require.NotNil(t, res.PreInstallQueryOutput)
		require.Equal(t, fleet.SoftwareInstallerAppOpenNotifyCopy, *res.PreInstallQueryOutput)
	})

	t.Run("patch deadline -> activity carries patch_deadline so the automation activities table shows deadline copy", func(t *testing.T) {
		host := test.NewHost(t, ds, "deadline-host", "10.0.0.6", uuid.NewString(), uuid.NewString(), time.Now())
		require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host.ID})))
		installUUID := insertPendingInstall(t, host, createFailingPolicy(t, host, "patch_deadline"), true)

		result := &fleet.HostSoftwareInstallResultPayload{
			HostID:                    host.ID,
			InstallUUID:               installUUID,
			PreInstallConditionOutput: new(""),
		}
		hctx := hostctx.NewContext(ctx, host)
		require.NoError(t, svc.SaveHostSoftwareInstallResult(hctx, result))

		act, ok := installedActivities[installUUID]
		require.True(t, ok, "an installed_software activity should have been emitted")
		require.True(t, act.SkippedInstall)
		require.False(t, act.PatchWhenClosed)
		require.False(t, act.NotifyBeforePatching)
		require.True(t, act.PatchDeadline, "the activity payload must carry patch_deadline — the automation activities endpoint returns raw pre_install_output (empty on skips), so a boolean is the only reliable discriminator")

		res, err := ds.GetSoftwareInstallResults(ctx, installUUID)
		require.NoError(t, err)
		require.True(t, res.PatchDeadline)
		require.False(t, res.PatchWhenClosed)
		require.False(t, res.NotifyBeforePatching)
	})

	patchNotificationsForHost := func(t *testing.T, hostID uint) []string {
		var uuids []string
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &uuids, `
				SELECT neu.uuid FROM notifications_end_user neu
					JOIN patch_notifications pn ON pn.notification_uuid = neu.uuid
				WHERE neu.host_id = ? ORDER BY neu.id`, hostID)
		})
		return uuids
	}

	reportAppOpenSkip := func(t *testing.T, host *fleet.Host, installUUID string) {
		hctx := hostctx.NewContext(ctx, host)
		require.NoError(t, svc.SaveHostSoftwareInstallResult(hctx, &fleet.HostSoftwareInstallResultPayload{
			HostID:                    host.ID,
			InstallUUID:               installUUID,
			PreInstallConditionOutput: new(""),
		}))
	}

	t.Run("two skips on one host make one notification listing both apps", func(t *testing.T) {
		host := test.NewHost(t, ds, "batch-host", "10.0.0.5", uuid.NewString(), uuid.NewString(), time.Now())
		require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host.ID})))
		host.TeamID = &team.ID

		// a second app, so the two skips are for different titles
		otherPayload := *installerPayload
		otherPayload.Title = "Second Software"
		otherPayload.Filename = "second_software.pkg"
		otherPayload.StorageID = uuid.NewString()
		otherInstallerID, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &otherPayload)
		require.NoError(t, err)

		var otherTitleID uint
		otherInstallUUID := uuid.NewString()
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			if err := sqlx.GetContext(ctx, q, &otherTitleID,
				`SELECT title_id FROM software_installers WHERE id = ?`, otherInstallerID); err != nil {
				return err
			}
			_, err := q.ExecContext(ctx, `
				INSERT INTO host_software_installs (
					execution_id, host_id, software_installer_id, policy_id,
					installer_filename, version, software_title_id, software_title_name,
					override_pre_install_query
				) VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1)
			`, otherInstallUUID, host.ID, otherInstallerID, createFailingPolicy(t, host, "notify_before_patching"),
				otherPayload.Filename, otherPayload.Version, otherTitleID, otherPayload.Title)
			return err
		})

		// the first skip creates the notification, and the second app is added to
		// that same notification because Fleet has not sent that notification to
		// the host yet
		reportAppOpenSkip(t, host, insertPendingInstall(t, host, createFailingPolicy(t, host, "notify_before_patching"), true))
		reportAppOpenSkip(t, host, otherInstallUUID)

		notificationUUIDs := patchNotificationsForHost(t, host.ID)
		require.Len(t, notificationUUIDs, 1, "both apps belong on one notification, not one each")

		var titleIDs []uint
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &titleIDs,
				`SELECT software_title_id FROM patch_notification_apps WHERE notification_uuid = ?`,
				notificationUUIDs[0])
		})
		require.ElementsMatch(t, []uint{titleID, otherTitleID}, titleIDs)
	})

	// patch_when_closed waits for the end user to close the app on their own, so
	// there is nothing to tell the end user
	t.Run("a patch_when_closed skip makes no notification", func(t *testing.T) {
		host := test.NewHost(t, ds, "no-notification-host", "10.0.0.8", uuid.NewString(), uuid.NewString(), time.Now())
		require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host.ID})))

		reportAppOpenSkip(t, host, insertPendingInstall(t, host, createFailingPolicy(t, host, "patch_when_closed"), true))

		require.Empty(t, patchNotificationsForHost(t, host.ID))
	})

	t.Run("a retry of an Update now install installs with the app open", func(t *testing.T) {
		host := test.NewHost(t, ds, "update-now-retry-host", "10.0.0.9", uuid.NewString(), uuid.NewString(), time.Now(), test.WithTeamID(team.ID))
		installUUID := insertPendingInstall(t, host, createFailingPolicy(t, host, "notify_before_patching"), false)

		hctx := hostctx.NewContext(ctx, host)
		require.NoError(t, svc.SaveHostSoftwareInstallResult(hctx, &fleet.HostSoftwareInstallResultPayload{
			HostID:                host.ID,
			InstallUUID:           installUUID,
			InstallScriptExitCode: new(1),
		}))

		act, ok := installedActivities[installUUID]
		require.True(t, ok, "an installed_software activity should have been emitted")
		require.False(t, act.SkippedInstall, "the end user asked for this install, so it failed rather than skipped")

		var retryExecutionIDs []string
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &retryExecutionIDs, `
				SELECT execution_id FROM upcoming_activities
				WHERE activity_type = 'software_install' AND host_id = ?`, host.ID)
		})
		require.Len(t, retryExecutionIDs, 1, "the failure should queue a retry")

		retry, err := ds.GetSoftwareInstallResults(ctx, retryExecutionIDs[0])
		require.NoError(t, err)
		require.False(t, retry.OverridePreInstallQuery,
			"the retry installs with the app open, like the attempt it retries")

		require.Empty(t, patchNotificationsForHost(t, host.ID),
			"the end user is not notified again for an update they already asked for")
	})

	t.Run("regression: ordinary empty pre_install_query fails, counts, and retries", func(t *testing.T) {
		host := test.NewHost(t, ds, "regress-host", "10.0.0.2", uuid.NewString(), uuid.NewString(), time.Now(), test.WithTeamID(team.ID))
		installUUID := insertPendingInstall(t, host, createFailingPolicy(t, host, ""), false)

		result := &fleet.HostSoftwareInstallResultPayload{
			HostID:                    host.ID,
			InstallUUID:               installUUID,
			PreInstallConditionOutput: new(""),
		}
		hctx := hostctx.NewContext(ctx, host)
		require.NoError(t, svc.SaveHostSoftwareInstallResult(hctx, result))

		attempt := getAttemptNumber(t, installUUID)
		require.NotNil(t, attempt)
		require.Equal(t, 1, *attempt, "ordinary pre-install failure must count toward the retry limit")

		require.Equal(t, 1, countPendingRetries(t, host.ID), "ordinary failure should queue a retry")

		act, ok := installedActivities[installUUID]
		require.True(t, ok, "an installed_software activity should have been emitted")
		require.Equal(t, string(fleet.SoftwareInstallFailed), act.Status)
		require.False(t, act.SkippedInstall, "non-managed failure must not be flagged as a skip")
	})

	// Cover the real activation write path (activateNextSoftwareInstallActivity)
	// so a broken JOIN or COALESCE in the INSERT that snapshots patch_when_closed
	// can't slip past the manually-inserted rows the other subtests use.
	t.Run("activateNextSoftwareInstallActivity snapshots patch_when_closed from the source policy", func(t *testing.T) {
		readPersistedFlag := func(installUUID string) int {
			var v int
			mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				return sqlx.GetContext(ctx, q, &v,
					`SELECT patch_when_closed FROM host_software_installs WHERE execution_id = ?`, installUUID)
			})
			return v
		}

		// Use separate hosts for the two cases — activateNextUpcomingActivity
		// activates one install at a time per host, so a second insert on the
		// same host would queue behind the first and never populate its hsi row.

		// True case: patch-when-closed policy → patch_when_closed = 1 persisted.
		patchHost := test.NewHost(t, ds, "activation-snapshot-patch-host", "10.0.0.4", uuid.NewString(), uuid.NewString(), time.Now())
		require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{patchHost.ID})))
		patchPolicyID := createFailingPolicy(t, patchHost, "patch_when_closed")
		patchInstallUUID, err := ds.InsertSoftwareInstallRequest(ctx, patchHost.ID, installerID, fleet.HostSoftwareInstallOptions{
			PolicyID: &patchPolicyID,
		})
		require.NoError(t, err)
		require.Equal(t, 1, readPersistedFlag(patchInstallUUID),
			"activation must snapshot patch_when_closed = 1 from a patch-when-closed policy")

		// False case: ordinary policy → patch_when_closed = 0 persisted. A
		// broken default or missing COALESCE would leak state from the true
		// case; running on a separate host makes the two independent.
		ordinaryHost := test.NewHost(t, ds, "activation-snapshot-ordinary-host", "10.0.0.6", uuid.NewString(), uuid.NewString(), time.Now())
		require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{ordinaryHost.ID})))
		ordinaryPolicyID := createFailingPolicy(t, ordinaryHost, "")
		ordinaryInstallUUID, err := ds.InsertSoftwareInstallRequest(ctx, ordinaryHost.ID, installerID, fleet.HostSoftwareInstallOptions{
			PolicyID: &ordinaryPolicyID,
		})
		require.NoError(t, err)
		require.Equal(t, 0, readPersistedFlag(ordinaryInstallUUID),
			"activation must snapshot patch_when_closed = 0 from an ordinary policy")
	})

	// Policy deletion between activation and orbit reporting the result must not
	// downgrade a real skip to a plain failure: ON DELETE SET NULL nulls
	// hsi.policy_id, but the snapshotted patch_when_closed remains 1 and is the
	// source of truth for the skip classification.
	t.Run("policy deleted after activation but before result -> still classifies as skip", func(t *testing.T) {
		host := test.NewHost(t, ds, "policy-deleted-host", "10.0.0.5", uuid.NewString(), uuid.NewString(), time.Now())
		require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host.ID})))
		policyID := createFailingPolicy(t, host, "patch_when_closed")
		installUUID := insertPendingInstall(t, host, policyID, true)

		// Delete the source policy before orbit reports the result. FK is ON
		// DELETE SET NULL, so hsi.policy_id becomes NULL while patch_when_closed
		// stays 1 on the snapshot.
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `DELETE FROM policies WHERE id = ?`, policyID)
			return err
		})

		hctx := hostctx.NewContext(ctx, host)
		require.NoError(t, svc.SaveHostSoftwareInstallResult(hctx, &fleet.HostSoftwareInstallResultPayload{
			HostID:                    host.ID,
			InstallUUID:               installUUID,
			PreInstallConditionOutput: new(""), // app open
		}))

		act, ok := installedActivities[installUUID]
		require.True(t, ok, "an installed_software activity should have been emitted")
		require.Equal(t, string(fleet.SoftwareInstallFailed), act.Status)
		require.True(t, act.SkippedInstall,
			"snapshotted patch_when_closed is the source of truth: a policy delete before the result must not downgrade the skip")
		require.Equal(t, 0, countPendingRetries(t, host.ID),
			"a skip must not queue a retry even when the source policy has been deleted")
	})

	t.Run("many consecutive app-open runs never hit the retry cap", func(t *testing.T) {
		host := test.NewHost(t, ds, "many-runs-host", "10.0.0.3", uuid.NewString(), uuid.NewString(), time.Now())
		require.NoError(t, ds.AddHostsToTeam(ctx, fleet.NewAddHostsToTeamParams(&team.ID, []uint{host.ID})))
		policyID := createFailingPolicy(t, host, "patch_when_closed")

		// More consecutive runs than the retry cap; each is a fresh install the app-open query skips.
		for range fleet.MaxPolicyAutomationRetries + 2 {
			installUUID := insertPendingInstall(t, host, policyID, true)
			hctx := hostctx.NewContext(ctx, host)
			require.NoError(t, svc.SaveHostSoftwareInstallResult(hctx, &fleet.HostSoftwareInstallResultPayload{
				HostID:                    host.ID,
				InstallUUID:               installUUID,
				PreInstallConditionOutput: new(""),
			}))
			attempt := getAttemptNumber(t, installUUID)
			require.NotNil(t, attempt)
			require.Equal(t, 0, *attempt, "every consecutive skip must store attempt_number=0")
		}

		// The count stays 0, so the cap is never reached and no retries queue.
		count, err := ds.CountHostSoftwareInstallAttempts(ctx, host.ID, installerID, policyID)
		require.NoError(t, err)
		require.Equal(t, 0, count, "skips never accumulate toward the retry cap")
		require.Equal(t, 0, countPendingRetries(t, host.ID), "skips never queue retries")
	})
}

// TestGetOrbitConfigWindowsSetupExperience verifies that GetOrbitConfig sets
// notifs.RunSetupExperience=true for Windows hosts whose MDM enrollment is
// in awaiting_configuration Pending or Active, and false otherwise (None,
// not-enrolled, non-Windows platforms).
func TestGetOrbitConfigWindowsSetupExperience(t *testing.T) {
	setupSvc := func(t *testing.T) (*mock.Store, fleet.Service, context.Context, *fleet.Host) {
		ds := new(mock.Store)
		ds.GetWindowsZeroTouchHostFunc = func(ctx context.Context, hostID uint) (*fleet.WindowsZeroTouchHost, error) {
			return nil, newNotFoundError()
		}
		license := &fleet.LicenseInfo{Tier: fleet.TierPremium}
		svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: license, SkipCreateTestUsers: true})

		host := &fleet.Host{
			ID:            1,
			OsqueryHostID: ptr.String("test"),
			UUID:          "host-uuid-1",
			Platform:      "windows",
		}

		appCfg := &fleet.AppConfig{
			MDM: fleet.MDM{
				EnabledAndConfigured:        true,
				WindowsEnabledAndConfigured: true,
			},
		}
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
			return appCfg, nil
		}
		ds.GetHostOperatingSystemFunc = func(ctx context.Context, hostID uint) (*fleet.OperatingSystem, error) {
			return &fleet.OperatingSystem{Platform: "windows", Version: "10.0.19045"}, nil
		}
		ds.ListReadyToExecuteScriptsForHostFunc = func(ctx context.Context, hostID uint) ([]*fleet.HostScriptResult, error) {
			return nil, nil
		}
		ds.ListReadyToExecuteSoftwareInstallsFunc = func(ctx context.Context, hostID uint) ([]string, error) {
			return nil, nil
		}
		ds.IsHostConnectedToFleetMDMFunc = func(ctx context.Context, h *fleet.Host) (bool, error) {
			return true, nil
		}
		ds.GetHostEscrowStateFunc = func(ctx context.Context, hostID uint) (*fleet.HostEscrowState, error) {
			return &fleet.HostEscrowState{Pending: false}, nil
		}
		ds.GetHostMDMFunc = func(ctx context.Context, hostID uint) (*fleet.HostMDM, error) {
			return &fleet.HostMDM{Enrolled: true, Name: fleet.WellKnownMDMFleet, ConnectedToFleet: true}, nil
		}
		ds.GetHostAwaitingConfigurationFunc = func(ctx context.Context, hostUUID string) (bool, error) {
			return false, nil
		}
		// GetOrbitConfig persists the live sync capability on change; default to a no-op so subtests that don't assert it don't nil-panic.
		ds.SetMDMWindowsEnrollmentFleetdSyncCapableFunc = func(ctx context.Context, hostUUID string, capable bool) error {
			return nil
		}

		ctx = test.HostContext(ctx, host)
		return ds, svc, ctx, host
	}

	// withWindowsMDMSyncCapability returns a context whose X-Fleet-Capabilities advertise CapabilityWindowsMDMSync, as a Windows fleetd that
	// supports on-demand sync would send on its orbit config request.
	withWindowsMDMSyncCapability := func(ctx context.Context) context.Context {
		req := httptest.NewRequest("POST", "/api/fleet/orbit/config", nil)
		cm := fleet.CapabilityMap{fleet.CapabilityWindowsMDMSync: struct{}{}}
		req.Header.Set(fleet.CapabilitiesHeader, cm.String())
		return capabilities.NewContext(ctx, req)
	}

	t.Run("Windows host awaiting=Pending sets RunSetupExperience", func(t *testing.T) {
		ds, svc, ctx, _ := setupSvc(t)
		ds.GetMDMWindowsHostConfigStateFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMWindowsHostConfigState, error) {
			return &fleet.MDMWindowsHostConfigState{AwaitingConfiguration: fleet.WindowsMDMAwaitingConfigurationPending}, nil
		}

		cfg, err := svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		assert.True(t, cfg.Notifications.RunSetupExperience)
		assert.False(t, cfg.Notifications.WindowsMDMSyncRequest)
		assert.True(t, ds.GetMDMWindowsHostConfigStateFuncInvoked)
	})

	t.Run("Windows host awaiting=Active sets RunSetupExperience", func(t *testing.T) {
		ds, svc, ctx, _ := setupSvc(t)
		ds.GetMDMWindowsHostConfigStateFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMWindowsHostConfigState, error) {
			return &fleet.MDMWindowsHostConfigState{AwaitingConfiguration: fleet.WindowsMDMAwaitingConfigurationActive}, nil
		}

		cfg, err := svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		assert.True(t, cfg.Notifications.RunSetupExperience)
	})

	t.Run("Windows host awaiting=None, no pending commands sets neither notification", func(t *testing.T) {
		ds, svc, ctx, _ := setupSvc(t)
		ds.GetMDMWindowsHostConfigStateFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMWindowsHostConfigState, error) {
			return &fleet.MDMWindowsHostConfigState{AwaitingConfiguration: fleet.WindowsMDMAwaitingConfigurationNone}, nil
		}

		cfg, err := svc.GetOrbitConfig(withWindowsMDMSyncCapability(ctx))
		require.NoError(t, err)
		assert.False(t, cfg.Notifications.RunSetupExperience)
		assert.False(t, cfg.Notifications.WindowsMDMSyncRequest)
	})

	t.Run("Windows host with pending commands and capability sets WindowsMDMSyncRequest", func(t *testing.T) {
		ds, svc, ctx, _ := setupSvc(t)
		ds.GetMDMWindowsHostConfigStateFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMWindowsHostConfigState, error) {
			return &fleet.MDMWindowsHostConfigState{AwaitingConfiguration: fleet.WindowsMDMAwaitingConfigurationNone, HasPendingCommands: true}, nil
		}

		cfg, err := svc.GetOrbitConfig(withWindowsMDMSyncCapability(ctx))
		require.NoError(t, err)
		assert.True(t, cfg.Notifications.WindowsMDMSyncRequest)
		assert.False(t, cfg.Notifications.RunSetupExperience)
		assert.True(t, ds.GetMDMWindowsHostConfigStateFuncInvoked)
	})

	t.Run("persists fleetd sync capability only on change", func(t *testing.T) {
		// Capability advertised but the persisted flag is still false -> write it true (so the OMA-DM session can relax the poll).
		ds, svc, ctx, _ := setupSvc(t)
		ds.GetMDMWindowsHostConfigStateFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMWindowsHostConfigState, error) {
			return &fleet.MDMWindowsHostConfigState{AwaitingConfiguration: fleet.WindowsMDMAwaitingConfigurationNone, FleetdSyncCapable: false}, nil
		}
		var wrote *bool
		ds.SetMDMWindowsEnrollmentFleetdSyncCapableFunc = func(ctx context.Context, hostUUID string, capable bool) error {
			wrote = &capable
			return nil
		}
		_, err := svc.GetOrbitConfig(withWindowsMDMSyncCapability(ctx))
		require.NoError(t, err)
		require.NotNil(t, wrote, "should persist the capability when it differs from the stored flag")
		assert.True(t, *wrote)

		// Capability advertised and the persisted flag already true -> no write.
		ds, svc, ctx, _ = setupSvc(t)
		ds.GetMDMWindowsHostConfigStateFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMWindowsHostConfigState, error) {
			return &fleet.MDMWindowsHostConfigState{AwaitingConfiguration: fleet.WindowsMDMAwaitingConfigurationNone, FleetdSyncCapable: true}, nil
		}
		_, err = svc.GetOrbitConfig(withWindowsMDMSyncCapability(ctx))
		require.NoError(t, err)
		assert.False(t, ds.SetMDMWindowsEnrollmentFleetdSyncCapableFuncInvoked, "no write when the stored flag already matches")

		// No capability but the persisted flag is true (e.g. fleetd downgrade) -> write it false.
		ds, svc, ctx, _ = setupSvc(t)
		ds.GetMDMWindowsHostConfigStateFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMWindowsHostConfigState, error) {
			return &fleet.MDMWindowsHostConfigState{AwaitingConfiguration: fleet.WindowsMDMAwaitingConfigurationNone, FleetdSyncCapable: true}, nil
		}
		wrote = nil
		ds.SetMDMWindowsEnrollmentFleetdSyncCapableFunc = func(ctx context.Context, hostUUID string, capable bool) error {
			wrote = &capable
			return nil
		}
		_, err = svc.GetOrbitConfig(ctx) // no capability header
		require.NoError(t, err)
		require.NotNil(t, wrote, "should clear the capability when fleetd stops advertising it")
		assert.False(t, *wrote)
	})

	t.Run("Windows host with pending commands but no capability does not set WindowsMDMSyncRequest", func(t *testing.T) {
		ds, svc, ctx, _ := setupSvc(t)
		ds.GetMDMWindowsHostConfigStateFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMWindowsHostConfigState, error) {
			return &fleet.MDMWindowsHostConfigState{AwaitingConfiguration: fleet.WindowsMDMAwaitingConfigurationNone, HasPendingCommands: true}, nil
		}

		// ctx has no X-Fleet-Capabilities, as an older fleetd that cannot sync on demand would send.
		cfg, err := svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		assert.False(t, cfg.Notifications.WindowsMDMSyncRequest)
	})

	t.Run("Windows host in ESP with pending commands prefers RunSetupExperience over sync", func(t *testing.T) {
		ds, svc, ctx, _ := setupSvc(t)
		ds.GetMDMWindowsHostConfigStateFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMWindowsHostConfigState, error) {
			return &fleet.MDMWindowsHostConfigState{AwaitingConfiguration: fleet.WindowsMDMAwaitingConfigurationPending, HasPendingCommands: true}, nil
		}

		cfg, err := svc.GetOrbitConfig(withWindowsMDMSyncCapability(ctx))
		require.NoError(t, err)
		assert.True(t, cfg.Notifications.RunSetupExperience)
		assert.False(t, cfg.Notifications.WindowsMDMSyncRequest)
	})

	t.Run("Windows host not enrolled (NotFound) sets neither notification", func(t *testing.T) {
		ds, svc, ctx, _ := setupSvc(t)
		ds.GetMDMWindowsHostConfigStateFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMWindowsHostConfigState, error) {
			return nil, &orbitTestNotFoundErr{}
		}

		cfg, err := svc.GetOrbitConfig(withWindowsMDMSyncCapability(ctx))
		require.NoError(t, err)
		assert.False(t, cfg.Notifications.RunSetupExperience)
		assert.False(t, cfg.Notifications.WindowsMDMSyncRequest)
	})

	t.Run("Windows host with non-NotFound lookup error returns the error", func(t *testing.T) {
		ds, svc, ctx, _ := setupSvc(t)
		ds.GetMDMWindowsHostConfigStateFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMWindowsHostConfigState, error) {
			return nil, errors.New("transient db error")
		}

		_, err := svc.GetOrbitConfig(ctx)
		require.Error(t, err)
	})

	// withBitLockerPINCapability returns a context whose X-Fleet-Capabilities advertise CapabilityWindowsBitLockerPIN.
	withBitLockerPINCapability := func(ctx context.Context) context.Context {
		req := httptest.NewRequest("POST", "/api/fleet/orbit/config", nil)
		cm := fleet.CapabilityMap{fleet.CapabilityWindowsBitLockerPIN: struct{}{}}
		req.Header.Set(fleet.CapabilitiesHeader, cm.String())
		return capabilities.NewContext(ctx, req)
	}

	t.Run("pending BitLocker PIN on a host that no longer needs one is discarded", func(t *testing.T) {
		// The fleet stopped requiring a PIN, or another session set one, after the end user submitted.
		ds, svc, ctx, _ := setupSvc(t)
		ds.GetMDMWindowsHostConfigStateFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMWindowsHostConfigState, error) {
			return &fleet.MDMWindowsHostConfigState{FleetdBitLockerPINCapable: true, BitLockerPINRequestPending: true}, nil
		}
		ds.GetMDMWindowsBitLockerStatusFunc = func(ctx context.Context, host *fleet.Host) (*fleet.HostMDMDiskEncryption, error) {
			return &fleet.HostMDMDiskEncryption{}, nil
		}
		ds.DeleteBitLockerPINRequestFunc = func(ctx context.Context, host *fleet.Host) error { return nil }

		cfg, err := svc.GetOrbitConfig(withBitLockerPINCapability(ctx))
		require.NoError(t, err)
		assert.False(t, cfg.Notifications.BitLockerPINRequestPending)
		assert.True(t, ds.DeleteBitLockerPINRequestFuncInvoked)
	})

	t.Run("BitLocker PIN lookup failure fails the orbit config", func(t *testing.T) {
		ds, svc, ctx, _ := setupSvc(t)
		ds.GetMDMWindowsHostConfigStateFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMWindowsHostConfigState, error) {
			return &fleet.MDMWindowsHostConfigState{FleetdBitLockerPINCapable: true, BitLockerPINRequestPending: true}, nil
		}
		lookupErr := errors.New("bitlocker status unavailable")
		ds.GetMDMWindowsBitLockerStatusFunc = func(ctx context.Context, host *fleet.Host) (*fleet.HostMDMDiskEncryption, error) {
			return nil, lookupErr
		}

		_, err := svc.GetOrbitConfig(withBitLockerPINCapability(ctx))
		require.ErrorIs(t, err, lookupErr)
	})

	t.Run("non-Windows host does not query Windows host config state", func(t *testing.T) {
		ds, svc, ctx, host := setupSvc(t)
		host.Platform = "darwin"

		cfg, err := svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		assert.False(t, cfg.Notifications.RunSetupExperience)
		assert.False(t, cfg.Notifications.WindowsMDMSyncRequest)
		assert.False(t, ds.GetMDMWindowsHostConfigStateFuncInvoked,
			"non-Windows hosts must not invoke the Windows lookup")
	})
}

// orbitTestNotFoundErr is a minimal IsNotFound error type for orbit config tests.
type orbitTestNotFoundErr struct{}

func (e *orbitTestNotFoundErr) Error() string    { return "not found" }
func (e *orbitTestNotFoundErr) IsNotFound() bool { return true }

func rawJSON(s string) *json.RawMessage {
	r := json.RawMessage(s)
	return &r
}

func TestMaybeStampOrbitDebugFromAgentOptions(t *testing.T) {
	getInternal := func(svc fleet.Service) *Service {
		return ((svc.(validationMiddleware)).Service).(*Service)
	}

	t.Run("no agent options -> no stamp", func(t *testing.T) {
		ds := new(mock.Store)
		svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{SkipCreateTestUsers: true})
		host := &fleet.Host{ID: 1}
		appCfg := &fleet.AppConfig{}

		err := getInternal(svc).maybeStampOrbitDebugFromAgentOptions(ctx, host, appCfg)
		require.NoError(t, err)
		require.False(t, ds.ExtendHostOrbitDebugUntilFuncInvoked)
	})

	t.Run("zero duration -> no stamp", func(t *testing.T) {
		ds := new(mock.Store)
		svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{SkipCreateTestUsers: true})
		host := &fleet.Host{ID: 1}
		appCfg := &fleet.AppConfig{
			AgentOptions: rawJSON(`{"orbit": {"debug_logging_on_enroll_duration": 0}}`),
		}

		err := getInternal(svc).maybeStampOrbitDebugFromAgentOptions(ctx, host, appCfg)
		require.NoError(t, err)
		require.False(t, ds.ExtendHostOrbitDebugUntilFuncInvoked)
	})

	t.Run("global option set, no team -> stamps from app config", func(t *testing.T) {
		ds := new(mock.Store)
		svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{SkipCreateTestUsers: true})
		host := &fleet.Host{ID: 42}
		appCfg := &fleet.AppConfig{
			AgentOptions: rawJSON(`{"orbit": {"debug_logging_on_enroll_duration": 3600}}`),
		}

		var gotID uint
		var gotUntil time.Time
		ds.ExtendHostOrbitDebugUntilFunc = func(ctx context.Context, hostID uint, until time.Time) error {
			gotID = hostID
			gotUntil = until
			return nil
		}

		before := time.Now()
		err := getInternal(svc).maybeStampOrbitDebugFromAgentOptions(ctx, host, appCfg)
		require.NoError(t, err)
		require.True(t, ds.ExtendHostOrbitDebugUntilFuncInvoked)
		require.Equal(t, host.ID, gotID)
		require.WithinDuration(t, before.Add(time.Hour), gotUntil, time.Minute)
	})

	t.Run("team option set -> stamps from team agent options, ignores global", func(t *testing.T) {
		ds := new(mock.Store)
		svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{SkipCreateTestUsers: true})
		teamID := uint(7)
		host := &fleet.Host{ID: 99, TeamID: &teamID}
		appCfg := &fleet.AppConfig{
			// Team membership: team options win, global is ignored.
			AgentOptions: rawJSON(`{"orbit": {"debug_logging_on_enroll_duration": 86400}}`),
		}

		ds.TeamAgentOptionsFunc = func(ctx context.Context, id uint) (*json.RawMessage, error) {
			require.Equal(t, teamID, id)
			return rawJSON(`{"orbit": {"debug_logging_on_enroll_duration": 1800}}`), nil
		}
		var gotUntil time.Time
		ds.ExtendHostOrbitDebugUntilFunc = func(ctx context.Context, hostID uint, until time.Time) error {
			gotUntil = until
			return nil
		}

		before := time.Now()
		err := getInternal(svc).maybeStampOrbitDebugFromAgentOptions(ctx, host, appCfg)
		require.NoError(t, err)
		require.True(t, ds.TeamAgentOptionsFuncInvoked)
		require.True(t, ds.ExtendHostOrbitDebugUntilFuncInvoked)
		require.WithinDuration(t, before.Add(30*time.Minute), gotUntil, time.Minute)
	})

	t.Run("team has no agent options row -> no stamp, no fallback to global", func(t *testing.T) {
		ds := new(mock.Store)
		svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{SkipCreateTestUsers: true})
		teamID := uint(7)
		host := &fleet.Host{ID: 99, TeamID: &teamID}
		appCfg := &fleet.AppConfig{
			AgentOptions: rawJSON(`{"orbit": {"debug_logging_on_enroll_duration": 3600}}`),
		}
		ds.TeamAgentOptionsFunc = func(ctx context.Context, id uint) (*json.RawMessage, error) {
			return nil, nil
		}

		err := getInternal(svc).maybeStampOrbitDebugFromAgentOptions(ctx, host, appCfg)
		require.NoError(t, err)
		require.True(t, ds.TeamAgentOptionsFuncInvoked)
		require.False(t, ds.ExtendHostOrbitDebugUntilFuncInvoked)
	})

	t.Run("over-cap value defensively clamped at 24h", func(t *testing.T) {
		ds := new(mock.Store)
		svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{SkipCreateTestUsers: true})
		host := &fleet.Host{ID: 1}
		// Bypass the validator by stuffing a too-large value directly.
		appCfg := &fleet.AppConfig{
			AgentOptions: rawJSON(`{"orbit": {"debug_logging_on_enroll_duration": 360000}}`),
		}
		var gotUntil time.Time
		ds.ExtendHostOrbitDebugUntilFunc = func(ctx context.Context, hostID uint, until time.Time) error {
			gotUntil = until
			return nil
		}

		before := time.Now()
		err := getInternal(svc).maybeStampOrbitDebugFromAgentOptions(ctx, host, appCfg)
		require.NoError(t, err)
		require.WithinDuration(t, before.Add(fleet.MaxOrbitDebugLoggingOnEnrollDuration), gotUntil, time.Minute)
	})
}

func TestResolveOrbitDebugLogging(t *testing.T) {
	ctx := t.Context()
	future := time.Now().Add(time.Hour)
	past := time.Now().Add(-time.Hour)

	cases := []struct {
		name      string
		host      *fleet.Host
		inFlags   json.RawMessage
		wantDebug *bool
		wantFlags map[string]any
	}{
		{
			name:      "no host -> nil debug, flags unchanged",
			host:      nil,
			inFlags:   nil,
			wantDebug: nil,
		},
		{
			name:      "no override -> nil debug, flags unchanged",
			host:      &fleet.Host{},
			inFlags:   json.RawMessage(`{"distributed_interval":10}`),
			wantDebug: nil,
		},
		{
			name:      "unexpired override -> debug on, flags merged",
			host:      &fleet.Host{OrbitDebugUntil: &future},
			inFlags:   nil,
			wantDebug: new(true),
			wantFlags: map[string]any{
				"verbose": true,
			},
		},
		{
			name:      "unexpired override with admin flags -> merged",
			host:      &fleet.Host{OrbitDebugUntil: &future},
			inFlags:   json.RawMessage(`{"distributed_interval":10}`),
			wantDebug: new(true),
			wantFlags: map[string]any{
				"distributed_interval": float64(10),
				"verbose":              true,
			},
		},
		{
			name:      "admin verbose:false wins over debug-on",
			host:      &fleet.Host{OrbitDebugUntil: &future},
			inFlags:   json.RawMessage(`{"verbose":false}`),
			wantDebug: new(true),
			wantFlags: map[string]any{
				"verbose": false,
			},
		},
		{
			name:      "expired override is ignored",
			host:      &fleet.Host{OrbitDebugUntil: &past},
			inFlags:   nil,
			wantDebug: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotFlags, gotDebug, err := resolveOrbitDebugLogging(ctx, tc.host, tc.inFlags)
			require.NoError(t, err)

			if tc.wantDebug == nil {
				require.Nil(t, gotDebug)
				require.Equal(t, tc.inFlags, gotFlags)
				return
			}

			require.NotNil(t, gotDebug)
			require.Equal(t, *tc.wantDebug, *gotDebug)
			var got map[string]any
			require.NoError(t, json.Unmarshal(gotFlags, &got))
			require.Equal(t, tc.wantFlags, got)
		})
	}
}

// TestGetOrbitConfigWindowsManagedLocalAccount covers the CreateWindowsManagedLocalAccount notification gating: it is
// set for any Windows MDM host (not just during the setup experience) when the team or No-team setting is enabled,
// fleetd advertises the capability, and it stops once the host has escrowed a password for its current enrollment.
func TestGetOrbitConfigWindowsManagedLocalAccount(t *testing.T) {
	// withMLACapability returns a context whose X-Fleet-Capabilities advertise the managed local
	// account capability, as a capable Windows fleetd would send.
	withMLACapability := func(ctx context.Context) context.Context {
		req := httptest.NewRequest("POST", "/api/fleet/orbit/config", nil)
		cm := fleet.CapabilityMap{fleet.CapabilityWindowsManagedLocalAccount: struct{}{}}
		req.Header.Set(fleet.CapabilitiesHeader, cm.String())
		return capabilities.NewContext(ctx, req)
	}

	setupSvc := func(t *testing.T, tier string, settingEnabled bool, awaiting fleet.WindowsMDMAwaitingConfiguration,
		alreadyEscrowed bool,
	) (*mock.Store, fleet.Service, context.Context) {
		ds := new(mock.Store)
		ds.GetWindowsZeroTouchHostFunc = func(ctx context.Context, hostID uint) (*fleet.WindowsZeroTouchHost, error) {
			return nil, newNotFoundError()
		}
		svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: tier}, SkipCreateTestUsers: true})

		host := &fleet.Host{ID: 1, OsqueryHostID: new("test"), UUID: "host-uuid-1", Platform: "windows"}
		appCfg := &fleet.AppConfig{MDM: fleet.MDM{EnabledAndConfigured: true, WindowsEnabledAndConfigured: true}}
		appCfg.MDM.MacOSSetup.EnableManagedLocalAccountWindows = optjson.SetBool(settingEnabled)

		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) { return appCfg, nil }
		ds.ListReadyToExecuteScriptsForHostFunc = func(ctx context.Context, hostID uint) ([]*fleet.HostScriptResult, error) {
			return nil, nil
		}
		ds.ListReadyToExecuteSoftwareInstallsFunc = func(ctx context.Context, hostID uint) ([]string, error) { return nil, nil }
		ds.IsHostConnectedToFleetMDMFunc = func(ctx context.Context, h *fleet.Host) (bool, error) { return true, nil }
		ds.GetHostEscrowStateFunc = func(ctx context.Context, hostID uint) (*fleet.HostEscrowState, error) {
			return &fleet.HostEscrowState{Pending: false}, nil
		}
		ds.GetHostMDMFunc = func(ctx context.Context, hostID uint) (*fleet.HostMDM, error) {
			return &fleet.HostMDM{Enrolled: true, Name: fleet.WellKnownMDMFleet, ConnectedToFleet: true}, nil
		}
		ds.SetMDMWindowsEnrollmentFleetdSyncCapableFunc = func(ctx context.Context, hostUUID string, capable bool) error { return nil }
		ds.GetMDMWindowsHostConfigStateFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMWindowsHostConfigState, error) {
			return &fleet.MDMWindowsHostConfigState{
				AwaitingConfiguration:       awaiting,
				ManagedLocalAccountEscrowed: alreadyEscrowed,
			}, nil
		}

		ctx = test.HostContext(ctx, host)
		return ds, svc, ctx
	}

	// Enabling the setting provisions the whole fleet: a host long past its ESP is asked to create the account just like
	// one that just enrolled. This guards against the notification being re-scoped to the ESP. A host held for Windows
	// zero-touch setup gets it too: the hold covers profiles, scripts and software.
	t.Run("set regardless of setup experience state or a zero-touch hold", func(t *testing.T) {
		for _, awaiting := range []fleet.WindowsMDMAwaitingConfiguration{
			fleet.WindowsMDMAwaitingConfigurationPending,
			fleet.WindowsMDMAwaitingConfigurationActive,
			fleet.WindowsMDMAwaitingConfigurationNone,
		} {
			for _, held := range []bool{false, true} {
				ds, svc, ctx := setupSvc(t, fleet.TierPremium, true, awaiting, false)
				if held {
					ds.GetWindowsZeroTouchHostFunc = func(ctx context.Context, hostID uint) (*fleet.WindowsZeroTouchHost, error) {
						return &fleet.WindowsZeroTouchHost{HostID: hostID, Status: fleet.WindowsZeroTouchAwaitingSignIn, SignInToken: new("token")}, nil
					}
				}
				cfg, err := svc.GetOrbitConfig(withMLACapability(ctx))
				require.NoError(t, err)
				require.Equal(t, held, cfg.WindowsZeroTouch != nil)
				assert.True(t, cfg.Notifications.CreateWindowsManagedLocalAccount, "awaiting_configuration=%v held=%v", awaiting, held)
			}
		}
	})

	// Idempotence: a host that already escrowed for this enrollment is left alone, so the account is not recreated and
	// the created activity is not logged on every poll.
	t.Run("already escrowed for this enrollment does not set it", func(t *testing.T) {
		_, svc, ctx := setupSvc(t, fleet.TierPremium, true, fleet.WindowsMDMAwaitingConfigurationNone, true)
		cfg, err := svc.GetOrbitConfig(withMLACapability(ctx))
		require.NoError(t, err)
		assert.False(t, cfg.Notifications.CreateWindowsManagedLocalAccount)
	})

	t.Run("setting disabled does not set it", func(t *testing.T) {
		_, svc, ctx := setupSvc(t, fleet.TierPremium, false, fleet.WindowsMDMAwaitingConfigurationPending, false)
		cfg, err := svc.GetOrbitConfig(withMLACapability(ctx))
		require.NoError(t, err)
		assert.False(t, cfg.Notifications.CreateWindowsManagedLocalAccount)
	})

	t.Run("missing capability does not set it", func(t *testing.T) {
		_, svc, ctx := setupSvc(t, fleet.TierPremium, true, fleet.WindowsMDMAwaitingConfigurationPending, false)
		// no capability header on the context
		cfg, err := svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		assert.False(t, cfg.Notifications.CreateWindowsManagedLocalAccount)
	})

	t.Run("free license does not set it", func(t *testing.T) {
		_, svc, ctx := setupSvc(t, fleet.TierFree, true, fleet.WindowsMDMAwaitingConfigurationPending, false)
		cfg, err := svc.GetOrbitConfig(withMLACapability(ctx))
		require.NoError(t, err)
		assert.False(t, cfg.Notifications.CreateWindowsManagedLocalAccount)
	})

	// withRotationRequested puts the host in the state a rotation leaves behind: it has already escrowed a password for
	// this enrollment, and a rotation is outstanding.
	withRotationRequested := func(ds *mock.Store) {
		ds.GetMDMWindowsHostConfigStateFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMWindowsHostConfigState, error) {
			return &fleet.MDMWindowsHostConfigState{
				AwaitingConfiguration:                fleet.WindowsMDMAwaitingConfigurationNone,
				ManagedLocalAccountEscrowed:          true,
				ManagedLocalAccountRotationRequested: true,
			}, nil
		}
	}

	// A rotation reuses the create notification: provisioning resets the password of an account fleetd already owns, so
	// the already-escrowed short-circuit above must not swallow it.
	t.Run("rotation requested sets it despite being already escrowed", func(t *testing.T) {
		ds, svc, ctx := setupSvc(t, fleet.TierPremium, true, fleet.WindowsMDMAwaitingConfigurationNone, true)
		withRotationRequested(ds)
		cfg, err := svc.GetOrbitConfig(withMLACapability(ctx))
		require.NoError(t, err)
		assert.True(t, cfg.Notifications.CreateWindowsManagedLocalAccount)
	})

	// The setting is off here, so the notification being set is what proves an explicit rotation bypasses it, as on
	// macOS.
	t.Run("rotation requested sets it even when the setting is off", func(t *testing.T) {
		ds, svc, ctx := setupSvc(t, fleet.TierPremium, false, fleet.WindowsMDMAwaitingConfigurationNone, true)
		withRotationRequested(ds)
		cfg, err := svc.GetOrbitConfig(withMLACapability(ctx))
		require.NoError(t, err)
		assert.True(t, cfg.Notifications.CreateWindowsManagedLocalAccount)
	})

	t.Run("rotation requested still needs the capability", func(t *testing.T) {
		ds, svc, ctx := setupSvc(t, fleet.TierPremium, true, fleet.WindowsMDMAwaitingConfigurationNone, true)
		withRotationRequested(ds)
		cfg, err := svc.GetOrbitConfig(ctx)
		require.NoError(t, err)
		assert.False(t, cfg.Notifications.CreateWindowsManagedLocalAccount)
	})

	t.Run("rotation requested still needs premium", func(t *testing.T) {
		ds, svc, ctx := setupSvc(t, fleet.TierFree, true, fleet.WindowsMDMAwaitingConfigurationNone, true)
		withRotationRequested(ds)
		cfg, err := svc.GetOrbitConfig(withMLACapability(ctx))
		require.NoError(t, err)
		assert.False(t, cfg.Notifications.CreateWindowsManagedLocalAccount)
	})
}

func TestSetOrbitWindowsMDMEnrollmentAccount(t *testing.T) {
	const (
		systemSID = fleet.WindowsSystemAccountSID
		userSID   = "S-1-5-21-3465137791-141957962-587370870-1001"
		entraSID  = "S-1-12-1-85815709-1155633605-3274422454-2494856917"
	)
	// The largest identifier authority (2^48-1) and 15 of the largest sub-authority (2^32-1): as long as account_sid allows.
	longestSID := "S-1-281474976710655" + strings.Repeat("-4294967295", 15)
	require.Len(t, longestSID, 184)

	for _, tc := range []struct {
		name          string
		platform      string
		accountSID    string
		ownerID       uint
		enrollUserID  string
		enrollmentErr error
		datastoreErr  error
		// zeroTouchErr is what reading the host's zero-touch record returns. Only a zero-touch host moves its enrollment to SYSTEM.
		zeroTouchErr   error
		wantStored     bool
		wantBadRequest bool
		wantErr        bool
	}{
		{name: "SYSTEM", platform: "windows", accountSID: systemSID, wantStored: true},
		{
			name: "SYSTEM from a host that isn't zero-touch", platform: "windows", accountSID: systemSID, zeroTouchErr: newNotFoundError(),
			wantBadRequest: true, wantErr: true,
		},
		{
			name: "failure to read the zero-touch record", platform: "windows", accountSID: systemSID, zeroTouchErr: errors.New("boom"),
			wantErr: true,
		},
		{name: "local user", platform: "windows", accountSID: userSID, wantStored: true},
		{name: "local user from a host that isn't zero-touch", platform: "windows", accountSID: userSID, zeroTouchErr: newNotFoundError(), wantStored: true},
		{name: "owner of the hardware UUID", platform: "windows", accountSID: systemSID, ownerID: 1, wantStored: true},
		{
			name: "hardware UUID owned by another host", platform: "windows", accountSID: systemSID, ownerID: 2,
			wantBadRequest: true, wantErr: true,
		},
		{name: "Entra ID user", platform: "windows", accountSID: entraSID, wantStored: true},
		{
			name: "Windows host that isn't enrolled", platform: "windows", accountSID: systemSID, enrollmentErr: newNotFoundError(),
			wantBadRequest: true, wantErr: true,
		},
		{
			name: "failure to read the enrollment", platform: "windows", accountSID: systemSID, enrollmentErr: errors.New("boom"),
			wantErr: true,
		},
		{
			name: "Entra ID enrollment", platform: "windows", accountSID: systemSID, enrollUserID: "jane@example.com",
			wantBadRequest: true, wantErr: true,
		},
		{
			name: "datastore failure", platform: "windows", accountSID: systemSID, datastoreErr: errors.New("boom"),
			wantStored: true, wantErr: true,
		},
		{name: "macOS host", platform: "darwin", accountSID: systemSID, wantBadRequest: true, wantErr: true},
		{name: "Linux host", platform: "ubuntu", accountSID: systemSID, wantBadRequest: true, wantErr: true},
		{name: "no SID", platform: "windows", wantBadRequest: true, wantErr: true},
		{name: "account name", platform: "windows", accountSID: `NT AUTHORITY\SYSTEM`, wantBadRequest: true, wantErr: true},
		{name: "SID with a suffix", platform: "windows", accountSID: systemSID + "\n", wantBadRequest: true, wantErr: true},
		{name: "longest SID", platform: "windows", accountSID: longestSID, wantStored: true},
		{
			name: "SID with too many sub-authorities", platform: "windows", accountSID: "S-1-5" + strings.Repeat("-1", 16),
			wantBadRequest: true, wantErr: true,
		},
		{
			name: "identifier authority with too many digits", platform: "windows", accountSID: "S-1-1234567890123456-18",
			wantBadRequest: true, wantErr: true,
		},
		{
			name: "sub-authority with too many digits", platform: "windows", accountSID: "S-1-5-12345678901",
			wantBadRequest: true, wantErr: true,
		},
		{name: "identifier authority in hex", platform: "windows", accountSID: "S-1-0x0000000000FF-18", wantBadRequest: true, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ds := new(mock.Store)
			ds.GetWindowsZeroTouchHostFunc = func(ctx context.Context, hostID uint) (*fleet.WindowsZeroTouchHost, error) {
				require.Equal(t, uint(1), hostID)
				if tc.zeroTouchErr != nil {
					return nil, tc.zeroTouchErr
				}
				return &fleet.WindowsZeroTouchHost{HostID: hostID, Status: fleet.WindowsZeroTouchSettingUp}, nil
			}
			svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{SkipCreateTestUsers: true})
			ctx = test.HostContext(ctx, &fleet.Host{ID: 1, UUID: "host-uuid", Platform: tc.platform})
			ds.GetWindowsMDMUUIDOwnerFunc = func(ctx context.Context, hostUUID string) (uint, error) { return tc.ownerID, nil }
			ds.MDMWindowsGetEnrolledDeviceWithHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMWindowsEnrolledDevice, error) {
				if tc.enrollmentErr != nil {
					return nil, tc.enrollmentErr
				}
				return &fleet.MDMWindowsEnrolledDevice{ID: 7, HostUUID: hostUUID, MDMEnrollUserID: tc.enrollUserID}, nil
			}
			ds.SetMDMWindowsEnrollmentAccountSIDFunc = func(ctx context.Context, enrollmentID uint, enrollUserID, accountSID string) error {
				require.Equal(t, uint(7), enrollmentID)
				require.Equal(t, tc.enrollUserID, enrollUserID)
				require.Equal(t, tc.accountSID, accountSID)
				return tc.datastoreErr
			}

			err := svc.SetOrbitWindowsMDMEnrollmentAccount(ctx, tc.accountSID)
			require.Equal(t, tc.wantStored, ds.SetMDMWindowsEnrollmentAccountSIDFuncInvoked)
			if !tc.wantErr {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			var badRequest *fleet.BadRequestError
			require.Equal(t, tc.wantBadRequest, errors.As(err, &badRequest))
		})
	}
}

// TestEscrowWindowsManagedLocalAccountPassword covers the orbit escrow endpoint: eligibility via Windows MDM enrollment,
// input validation, the created activity, and that an escrow is stored even when the setting was toggled off after the
// notification (never orphan the on-device account).
func TestEscrowWindowsManagedLocalAccountPassword(t *testing.T) {
	setup := func(t *testing.T, enrolled bool, settingEnabled bool) (*mock.Store, fleet.Service, context.Context, *TestServerOpts) {
		ds := new(mock.Store)
		opts := &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}, SkipCreateTestUsers: true}
		svc, ctx := newTestService(t, ds, nil, nil, opts)
		host := &fleet.Host{ID: 1, UUID: "host-uuid-1", OsqueryHostID: new("test")}
		ctx = test.HostContext(ctx, host)

		ds.MDMWindowsGetEnrolledDeviceWithHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMWindowsEnrolledDevice, error) {
			if !enrolled {
				return nil, newNotFoundError()
			}
			return &fleet.MDMWindowsEnrolledDevice{HostUUID: hostUUID}, nil
		}
		appCfg := &fleet.AppConfig{MDM: fleet.MDM{WindowsEnabledAndConfigured: true}}
		appCfg.MDM.MacOSSetup.EnableManagedLocalAccountWindows = optjson.SetBool(settingEnabled)
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) { return appCfg, nil }
		ds.SaveHostManagedLocalAccountFromEscrowFunc = func(ctx context.Context, hostUUID, plaintextPassword string) error { return nil }
		ds.ReportManagedLocalAccountEscrowErrorFunc = func(ctx context.Context, hostUUID, clientError string) error { return nil }
		ds.SetMDMWindowsManagedLocalAccountEscrowedFunc = func(ctx context.Context, hostUUID string, escrowed bool) (bool, error) {
			return escrowed, nil
		}
		// No rotation outstanding by default; the rotation cases below override this.
		ds.ClearMDMWindowsManagedLocalAccountRotationRequestFunc = func(ctx context.Context, hostUUID string) (bool, error) {
			return false, nil
		}
		// A fresh host that has never escrowed, so a failure means "keep asking". Rotation cases override this too.
		ds.GetMDMWindowsHostConfigStateFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMWindowsHostConfigState, error) {
			return &fleet.MDMWindowsHostConfigState{ManagedLocalAccountEscrowed: false}, nil
		}
		return ds, svc, ctx, opts
	}

	t.Run("host without Windows MDM enrollment is rejected", func(t *testing.T) {
		ds, svc, ctx, _ := setup(t, false, true)
		err := svc.EscrowWindowsManagedLocalAccountPassword(ctx, "pw", "")
		require.Error(t, err)
		var badReq *fleet.BadRequestError
		require.ErrorAs(t, err, &badReq)
		require.False(t, ds.SaveHostManagedLocalAccountFromEscrowFuncInvoked)
	})

	t.Run("invalid password is rejected", func(t *testing.T) {
		for name, password := range map[string]string{
			"empty":    "",
			"too long": strings.Repeat("a", managedLocalAccountMaxPasswordLength+1),
		} {
			t.Run(name, func(t *testing.T) {
				ds, svc, ctx, _ := setup(t, true, true)
				err := svc.EscrowWindowsManagedLocalAccountPassword(ctx, password, "")
				require.Error(t, err)
				require.False(t, ds.SaveHostManagedLocalAccountFromEscrowFuncInvoked)
			})
		}
	})

	t.Run("client error is recorded and no password is stored", func(t *testing.T) {
		ds, svc, ctx, opts := setup(t, true, true)
		activityLogged := false
		opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, _ activity_api.ActivityDetails) error {
			activityLogged = true
			return nil
		}
		var reportedError string
		ds.ReportManagedLocalAccountEscrowErrorFunc = func(ctx context.Context, hostUUID, clientError string) error {
			reportedError = clientError
			return nil
		}
		var escrowedFlag bool
		ds.SetMDMWindowsManagedLocalAccountEscrowedFunc = func(ctx context.Context, hostUUID string, escrowed bool) (bool, error) {
			escrowedFlag = escrowed
			return true, nil
		}
		err := svc.EscrowWindowsManagedLocalAccountPassword(ctx, "", "netapi32 add failed")
		require.NoError(t, err)
		require.True(t, ds.ReportManagedLocalAccountEscrowErrorFuncInvoked)
		require.Equal(t, "netapi32 add failed", reportedError)
		require.False(t, ds.SaveHostManagedLocalAccountFromEscrowFuncInvoked)
		require.False(t, activityLogged)
		// The flag is cleared so the host keeps being asked and a transient failure self-heals.
		require.True(t, ds.SetMDMWindowsManagedLocalAccountEscrowedFuncInvoked)
		require.False(t, escrowedFlag)
	})

	// A failed rotation retires the request but keeps the escrowed flag: the host kept its password, and clearing the
	// flag would re-run the same attempt every poll.
	t.Run("client error during a rotation records a failed rotation and stops asking", func(t *testing.T) {
		ds, svc, ctx, opts := setup(t, true, true)
		ds.ClearMDMWindowsManagedLocalAccountRotationRequestFunc = func(ctx context.Context, hostUUID string) (bool, error) {
			return true, nil
		}
		// A rotation only ever happens on a host that has already escrowed.
		ds.GetMDMWindowsHostConfigStateFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMWindowsHostConfigState, error) {
			require.True(t, ctxdb.IsPrimaryRequired(ctx), "escrowed flag must be read from the primary")
			return &fleet.MDMWindowsHostConfigState{ManagedLocalAccountEscrowed: true}, nil
		}
		var loggedActivities []string
		var failureDetail string
		opts.ActivityMock.NewActivityFunc = func(_ context.Context, user *activity_api.User, a activity_api.ActivityDetails) error {
			assert.Nil(t, user, "a device-reported failure has no user behind it")
			loggedActivities = append(loggedActivities, a.ActivityName())
			if failed, ok := a.(fleet.ActivityTypeFailedToRotateManagedLocalAccountPassword); ok {
				failureDetail = failed.Detail
			}
			return nil
		}

		err := svc.EscrowWindowsManagedLocalAccountPassword(ctx, "", "NERR_PasswordTooShort")
		require.NoError(t, err)

		require.True(t, ds.ReportManagedLocalAccountEscrowErrorFuncInvoked)
		require.True(t, ds.ClearMDMWindowsManagedLocalAccountRotationRequestFuncInvoked)
		assert.Equal(t, []string{
			fleet.ActivityTypeFailedToRotateManagedLocalAccountPassword{}.ActivityName(),
		}, loggedActivities)
		assert.Equal(t, "NERR_PasswordTooShort", failureDetail,
			"the activity carries the device's reason so the feed can show it")
		assert.False(t, ds.SetMDMWindowsManagedLocalAccountEscrowedFuncInvoked,
			"the account still exists with a password Fleet knows, so the host must not be asked to create one")
	})

	// fleetd may re-send a failure report if the first response was lost. The request is already retired by then, so
	// only the escrowed flag can tell this apart from a creation failure.
	t.Run("a re-sent rotation failure report is idempotent", func(t *testing.T) {
		ds, svc, ctx, opts := setup(t, true, true)
		ds.ClearMDMWindowsManagedLocalAccountRotationRequestFunc = func(ctx context.Context, hostUUID string) (bool, error) {
			return false, nil // already cleared by the first report
		}
		ds.GetMDMWindowsHostConfigStateFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMWindowsHostConfigState, error) {
			require.True(t, ctxdb.IsPrimaryRequired(ctx), "escrowed flag must be read from the primary")
			return &fleet.MDMWindowsHostConfigState{ManagedLocalAccountEscrowed: true}, nil
		}
		activityCount := 0
		opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, _ activity_api.ActivityDetails) error {
			activityCount++
			return nil
		}

		err := svc.EscrowWindowsManagedLocalAccountPassword(ctx, "", "NERR_PasswordTooShort")
		require.NoError(t, err)

		assert.False(t, ds.SetMDMWindowsManagedLocalAccountEscrowedFuncInvoked,
			"an escrowed account must never be un-escrowed by a failure report")
		assert.Zero(t, activityCount, "the failure was already recorded by the first report")
	})

	t.Run("escrow that completes a rotation retires the request without a created activity", func(t *testing.T) {
		ds, svc, ctx, opts := setup(t, true, true)
		ds.ClearMDMWindowsManagedLocalAccountRotationRequestFunc = func(ctx context.Context, hostUUID string) (bool, error) {
			return true, nil
		}
		// Already escrowed for this enrollment, so the flag does not change and no account was created.
		ds.SetMDMWindowsManagedLocalAccountEscrowedFunc = func(ctx context.Context, hostUUID string, escrowed bool) (bool, error) {
			return false, nil
		}
		activityCount := 0
		opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, _ activity_api.ActivityDetails) error {
			activityCount++
			return nil
		}

		err := svc.EscrowWindowsManagedLocalAccountPassword(ctx, "rotated-pw", "")
		require.NoError(t, err)

		require.True(t, ds.SaveHostManagedLocalAccountFromEscrowFuncInvoked)
		require.True(t, ds.ClearMDMWindowsManagedLocalAccountRotationRequestFuncInvoked)
		// The rotated activity is logged at request time, so this escrow logs nothing.
		assert.Zero(t, activityCount)
	})

	t.Run("client error is truncated by rune to fit the column", func(t *testing.T) {
		ds, svc, ctx, _ := setup(t, true, true)
		var reportedError string
		ds.ReportManagedLocalAccountEscrowErrorFunc = func(ctx context.Context, hostUUID, clientError string) error {
			reportedError = clientError
			return nil
		}
		// Multi-byte runes so a byte-wise truncation would produce invalid UTF-8.
		err := svc.EscrowWindowsManagedLocalAccountPassword(ctx, "", strings.Repeat("é", 400))
		require.NoError(t, err)
		require.Equal(t, 255, utf8.RuneCountInString(reportedError))
		require.True(t, utf8.ValidString(reportedError))
	})

	t.Run("successful escrow stores the password and logs the created activity once", func(t *testing.T) {
		ds, svc, ctx, opts := setup(t, true, true)
		var savedPassword string
		ds.SaveHostManagedLocalAccountFromEscrowFunc = func(ctx context.Context, hostUUID, plaintextPassword string) error {
			savedPassword = plaintextPassword
			return nil
		}
		activityCount := 0
		opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, a activity_api.ActivityDetails) error {
			require.Equal(t, fleet.ActivityTypeCreatedManagedLocalAccount{}.ActivityName(), a.ActivityName())
			activityCount++
			return nil
		}
		var escrowedFlag bool
		ds.SetMDMWindowsManagedLocalAccountEscrowedFunc = func(ctx context.Context, hostUUID string, escrowed bool) (bool, error) {
			escrowedFlag = escrowed
			return true, nil
		}
		err := svc.EscrowWindowsManagedLocalAccountPassword(ctx, "device-generated-pw", "")
		require.NoError(t, err)
		require.True(t, ds.SaveHostManagedLocalAccountFromEscrowFuncInvoked)
		require.Equal(t, "device-generated-pw", savedPassword)
		require.Equal(t, 1, activityCount)
		// Marking the enrollment provisioned is what stops the host being asked again.
		require.True(t, escrowedFlag)
	})

	// A device that re-sends an escrow it already made stores the password again but must not claim a
	// second account, mirroring how BitLocker only logs when the key was actually archived.
	t.Run("re-sent escrow stores the password but does not log the activity again", func(t *testing.T) {
		ds, svc, ctx, opts := setup(t, true, true)
		activityCount := 0
		opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, _ activity_api.ActivityDetails) error {
			activityCount++
			return nil
		}
		// The enrollment is already marked provisioned, so the flag does not change.
		ds.SetMDMWindowsManagedLocalAccountEscrowedFunc = func(ctx context.Context, hostUUID string, escrowed bool) (bool, error) {
			return false, nil
		}
		err := svc.EscrowWindowsManagedLocalAccountPassword(ctx, "device-generated-pw", "")
		require.NoError(t, err)
		require.True(t, ds.SaveHostManagedLocalAccountFromEscrowFuncInvoked)
		require.Zero(t, activityCount)
	})

	t.Run("stores the password even when the setting was disabled after the notification", func(t *testing.T) {
		ds, svc, ctx, opts := setup(t, true, false)
		opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, _ activity_api.ActivityDetails) error { return nil }
		err := svc.EscrowWindowsManagedLocalAccountPassword(ctx, "device-generated-pw", "")
		require.NoError(t, err)
		require.True(t, ds.SaveHostManagedLocalAccountFromEscrowFuncInvoked)
	})

	// A failed save must surface as an error rather than a silent success, and must not mark the enrollment provisioned.
	t.Run("failed save is reported and leaves the host to be asked again", func(t *testing.T) {
		ds, svc, ctx, _ := setup(t, true, true)
		ds.SaveHostManagedLocalAccountFromEscrowFunc = func(ctx context.Context, hostUUID, plaintextPassword string) error {
			return errors.New("transient db failure")
		}
		err := svc.EscrowWindowsManagedLocalAccountPassword(ctx, "device-generated-pw", "")
		require.Error(t, err)
		require.False(t, ds.SetMDMWindowsManagedLocalAccountEscrowedFuncInvoked)
	})

	// The setting check only decides whether to warn, so a failure to read it must never cost the
	// password: the account already exists on the device and this is the only chance to record it. (The fallback is re-creating the account.)
	t.Run("stores the password even when the setting cannot be read", func(t *testing.T) {
		ds, svc, ctx, opts := setup(t, true, true)
		opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, _ activity_api.ActivityDetails) error { return nil }
		ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) { return nil, errors.New("transient db failure") }
		err := svc.EscrowWindowsManagedLocalAccountPassword(ctx, "device-generated-pw", "")
		require.NoError(t, err)
		require.True(t, ds.SaveHostManagedLocalAccountFromEscrowFuncInvoked)
	})
}

func TestEnrollOrbitEndUserAuthBypass(t *testing.T) {
	// When end user authentication is required and the enrolling agent does not
	// advertise the end_user_auth capability (for example an older agent that
	// does not set the X-Fleet-Capabilities header), the
	// AllowOrbitEndUserAuthBypass config flag decides whether enrollment is
	// blocked or allowed.
	newSvc := func(t *testing.T, allowBypass bool) (*mock.DataStore, fleet.Service, context.Context) {
		cfg := config.TestConfig()
		cfg.MDM.AllowOrbitEndUserAuthBypass = allowBypass
		return newEnrollOrbitEUATestService(t, true, cfg)
	}

	hostInfo := enrollOrbitEUATestHostInfo

	t.Run("flag disabled blocks enrollment", func(t *testing.T) {
		ds, svc, ctx := newSvc(t, false)
		_, err := svc.EnrollOrbit(noEUACtx(ctx), hostInfo, "secret", "")
		require.Error(t, err)
		require.Contains(t, err.Error(), "END_USER_AUTH_REQUIRED")
		require.False(t, ds.EnrollOrbitFuncInvoked, "no host must be enrolled when EUA is required and the flag is off")
	})

	t.Run("flag enabled allows enrollment", func(t *testing.T) {
		ds, svc, ctx := newSvc(t, true)
		nodeKey, err := svc.EnrollOrbit(noEUACtx(ctx), hostInfo, "secret", "")
		require.NoError(t, err)
		require.NotEmpty(t, nodeKey)
		require.True(t, ds.EnrollOrbitFuncInvoked)
	})

	t.Run("flag enabled still gates agents that support EUA", func(t *testing.T) {
		// The escape hatch only applies to agents that do not support end user
		// auth. A modern agent that advertises the capability must still go
		// through the SSO flow even when the flag is on.
		ds, svc, ctx := newSvc(t, true)
		_, err := svc.EnrollOrbit(euaCtx(ctx), hostInfo, "secret", "")
		require.Error(t, err)
		require.Contains(t, err.Error(), "END_USER_AUTH_REQUIRED")
		require.False(t, ds.EnrollOrbitFuncInvoked)
	})

	t.Run("windows EUA token takes precedence over the flag", func(t *testing.T) {
		// A Windows host presenting an EUA token must go through the token path even when
		// the flag is on and the client omits the capability — the token case is ordered
		// first. wstepCertManager is unset in this harness, so the token path falls back to
		// END_USER_AUTH_REQUIRED; the point is that the flag's bypass does not fire (no host
		// is enrolled), proving the token case wins.
		ds, svc, ctx := newSvc(t, true)
		winHost := hostInfo
		winHost.Platform = "windows"
		winHost.PlatformLike = ""
		_, err := svc.EnrollOrbit(noEUACtx(ctx), winHost, "secret", "some-eua-token")
		require.Error(t, err)
		require.Contains(t, err.Error(), "END_USER_AUTH_REQUIRED")
		require.False(t, ds.EnrollOrbitFuncInvoked, "the flag bypass must not fire when an EUA token is present")
	})

	// The platform is client-supplied, so a request claiming to be macOS must be
	// gated exactly like Linux and Windows. A genuine macOS host that completed
	// end user auth during MDM enrollment is recognized by its IdP account, not
	// by its platform.
	darwinHost := hostInfo
	darwinHost.Platform = "darwin"
	darwinHost.PlatformLike = ""

	t.Run("flag disabled blocks client-claimed darwin without capability", func(t *testing.T) {
		// macOS fleetd never advertises end_user_auth, so a real Mac and a spoofed one look the same here.
		ds, svc, ctx := newSvc(t, false)
		_, err := svc.EnrollOrbit(noEUACtx(ctx), darwinHost, "secret", "")
		require.Error(t, err)
		require.Contains(t, err.Error(), "END_USER_AUTH_REQUIRED")
		require.False(t, ds.EnrollOrbitFuncInvoked, "claiming darwin must not exempt a first-time enrollment from EUA")
	})

	t.Run("flag disabled blocks client-claimed darwin with capability", func(t *testing.T) {
		ds, svc, ctx := newSvc(t, false)
		req := httptest.NewRequest("POST", "/api/fleet/orbit/enroll", nil)
		req.Header.Set(fleet.CapabilitiesHeader, string(fleet.CapabilityEndUserAuth))
		_, err := svc.EnrollOrbit(capabilities.NewContext(ctx, req), darwinHost, "secret", "")
		require.Error(t, err)
		require.Contains(t, err.Error(), "END_USER_AUTH_REQUIRED")
		require.False(t, ds.EnrollOrbitFuncInvoked)
	})

	t.Run("flag disabled allows darwin with IdP account", func(t *testing.T) {
		// An ADE-enrolled Mac has a host_mdm_idp_accounts row written during MDM enrollment.
		ds, svc, ctx := newSvc(t, false)
		ds.GetMDMIdPAccountByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMIdPAccount, error) {
			return &fleet.MDMIdPAccount{UUID: "idp-acct-1", Email: "user@example.com"}, nil
		}
		nodeKey, err := svc.EnrollOrbit(noEUACtx(ctx), darwinHost, "secret", "")
		require.NoError(t, err)
		require.NotEmpty(t, nodeKey)
		require.True(t, ds.EnrollOrbitFuncInvoked)
		require.False(t, ds.HostPreviouslyOrbitEnrolledFuncInvoked)
	})

	t.Run("flag disabled allows previously enrolled darwin", func(t *testing.T) {
		ds, svc, ctx := newSvc(t, false)
		ds.HostPreviouslyOrbitEnrolledFunc = func(ctx context.Context, hostInfo fleet.OrbitHostInfo, isMDMEnabled bool) (bool, error) {
			return true, nil
		}
		nodeKey, err := svc.EnrollOrbit(noEUACtx(ctx), darwinHost, "secret", "")
		require.NoError(t, err)
		require.NotEmpty(t, nodeKey)
		require.True(t, ds.EnrollOrbitFuncInvoked)
	})

	t.Run("flag enabled allows darwin without capability", func(t *testing.T) {
		// Default behavior for a Mac that enrolls fleetd before MDM is unchanged.
		ds, svc, ctx := newSvc(t, true)
		nodeKey, err := svc.EnrollOrbit(noEUACtx(ctx), darwinHost, "secret", "")
		require.NoError(t, err)
		require.NotEmpty(t, nodeKey)
		require.True(t, ds.EnrollOrbitFuncInvoked)
	})
}

func TestEnrollOrbitRecordsPendingEndUserAuth(t *testing.T) {
	// The unauthenticated setup experience MDM SSO flow only accepts host UUIDs
	// Fleet answered with END_USER_AUTH_REQUIRED, so the enroll response is what
	// has to write -- and later clear -- that record.
	newSvc := func(t *testing.T, euaRequired bool) (*mock.DataStore, fleet.Service, context.Context, fleet.KeyValueStore, clock.Clock) {
		kv := newMemKeyValueStore()
		clk := clock.NewMockClock()
		ds, svc, ctx := newEnrollOrbitEUATestService(t, euaRequired, config.TestConfig(),
			&TestServerOpts{KeyValueStore: kv, Clock: clk})
		return ds, svc, ctx, kv, clk
	}

	hostInfo := enrollOrbitEUATestHostInfo

	t.Run("prompting the end user records the host uuid", func(t *testing.T) {
		_, svc, ctx, kv, clk := newSvc(t, true)

		_, err := svc.EnrollOrbit(euaCtx(ctx), hostInfo, "secret", "")
		require.Error(t, err)
		require.Contains(t, err.Error(), "END_USER_AUTH_REQUIRED")

		pending, err := shared_mdm.HasEndUserAuthPrompt(ctx, kv, "host-uuid-1", clk.Now())
		require.NoError(t, err)
		require.True(t, pending)
	})

	t.Run("a successful enrollment clears the record", func(t *testing.T) {
		ds, svc, ctx, kv, clk := newSvc(t, true)

		// Driving the 401 is setup here; that it records the prompt is the
		// previous subtest's assertion.
		_, err := svc.EnrollOrbit(euaCtx(ctx), hostInfo, "secret", "")
		require.Error(t, err)

		// The end user signed in, so the link now exists and enrollment succeeds.
		ds.GetMDMIdPAccountByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMIdPAccount, error) {
			return &fleet.MDMIdPAccount{UUID: "acct-uuid-1"}, nil
		}
		ds.AssociateHostMDMIdPAccountFunc = func(ctx context.Context, hostUUID, acctUUID string) (string, error) { return acctUUID, nil }

		nodeKey, err := svc.EnrollOrbit(euaCtx(ctx), hostInfo, "secret", "")
		require.NoError(t, err)
		require.NotEmpty(t, nodeKey)

		pending, err := shared_mdm.HasEndUserAuthPrompt(ctx, kv, "host-uuid-1", clk.Now())
		require.NoError(t, err)
		require.False(t, pending)
	})

	t.Run("an enrollment that was never prompted records nothing", func(t *testing.T) {
		_, svc, ctx, kv, clk := newSvc(t, false)

		nodeKey, err := svc.EnrollOrbit(euaCtx(ctx), hostInfo, "secret", "")
		require.NoError(t, err)
		require.NotEmpty(t, nodeKey)

		pending, err := shared_mdm.HasEndUserAuthPrompt(ctx, kv, "host-uuid-1", clk.Now())
		require.NoError(t, err)
		require.False(t, pending)
	})

	t.Run("a failed enroll secret records nothing", func(t *testing.T) {
		ds, svc, ctx, kv, clk := newSvc(t, true)
		ds.VerifyEnrollSecretFunc = func(ctx context.Context, secret string) (*fleet.EnrollSecret, error) {
			return nil, &notFoundError{}
		}

		_, err := svc.EnrollOrbit(euaCtx(ctx), hostInfo, "bad-secret", "")
		require.Error(t, err)

		pending, err := shared_mdm.HasEndUserAuthPrompt(ctx, kv, "host-uuid-1", clk.Now())
		require.NoError(t, err)
		require.False(t, pending)
	})
}

func TestEnrollOrbitLogsIdPAccountLink(t *testing.T) {
	opts := &TestServerOpts{}
	ds, svc, ctx := newEnrollOrbitEUATestService(t, true, config.TestConfig(), opts)

	ds.GetMDMIdPAccountByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMIdPAccount, error) {
		return &fleet.MDMIdPAccount{UUID: "acct-uuid-1"}, nil
	}
	ds.AssociateHostMDMIdPAccountFunc = func(ctx context.Context, hostUUID, acctUUID string) (string, error) {
		return "acct-uuid-0", nil
	}
	ds.GetMDMIdPAccountByUUIDFunc = func(ctx context.Context, uuid string) (*fleet.MDMIdPAccount, error) {
		return &fleet.MDMIdPAccount{UUID: uuid, Email: uuid + "@example.com"}, nil
	}
	var activities []fleet.ActivityTypeBoundHostToIdPAccount
	opts.ActivityMock.NewActivityFunc = func(_ context.Context, _ *activity_api.User, act activity_api.ActivityDetails) error {
		if bound, ok := act.(fleet.ActivityTypeBoundHostToIdPAccount); ok {
			activities = append(activities, bound)
		}
		return nil
	}

	_, err := svc.EnrollOrbit(euaCtx(ctx), enrollOrbitEUATestHostInfo, "secret", "")
	require.NoError(t, err)
	require.Equal(t, []fleet.ActivityTypeBoundHostToIdPAccount{{
		HostUUID:         enrollOrbitEUATestHostInfo.HardwareUUID,
		IdPEmail:         "acct-uuid-1@example.com",
		ReplacedIdPEmail: "acct-uuid-0@example.com",
	}}, activities)
}

// enrollOrbitEUATestHostInfo is a first-time Linux enrollment, the shape both
// end-user-auth enrollment tests drive EnrollOrbit with.
var enrollOrbitEUATestHostInfo = fleet.OrbitHostInfo{
	HardwareUUID:      "host-uuid-1",
	HardwareSerial:    "serial-1",
	Hostname:          "host-1",
	Platform:          "ubuntu",
	PlatformLike:      "debian",
	OsqueryIdentifier: "osquery-id-1",
}

// newEnrollOrbitEUATestService builds the service the end-user-auth enrollment
// tests share: a valid global enroll secret, a host with no IdP account that was
// never enrolled before (so a genuine first-time enrollment), and a datastore
// that enrolls successfully. euaRequired sets whether the app config demands end
// user authentication at all.
func newEnrollOrbitEUATestService(
	t *testing.T, euaRequired bool, cfg config.FleetConfig, opts ...*TestServerOpts,
) (*mock.DataStore, fleet.Service, context.Context) {
	t.Helper()

	// mock.Store hard-codes EnrollOrbit to return (nil, nil), which would make
	// the success paths panic. Use the underlying mock.DataStore so
	// EnrollOrbitFunc is honored.
	ds := new(mock.DataStore)
	svc, ctx := newTestServiceWithConfig(t, ds, cfg, nil, nil, opts...)

	ds.VerifyEnrollSecretFunc = func(ctx context.Context, secret string) (*fleet.EnrollSecret, error) {
		return &fleet.EnrollSecret{Secret: secret}, nil
	}
	ds.GetHostIdentityCertByNameFunc = func(ctx context.Context, name string) (*hostidentity_types.HostIdentityCertificate, error) {
		return nil, nil
	}
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		ac := &fleet.AppConfig{}
		ac.MDM.EnabledAndConfigured = true
		ac.MDM.MacOSSetup.EnableEndUserAuthentication = euaRequired
		return ac, nil
	}
	ds.GetMDMIdPAccountByHostUUIDFunc = func(ctx context.Context, hostUUID string) (*fleet.MDMIdPAccount, error) {
		return nil, nil
	}
	ds.HostPreviouslyOrbitEnrolledFunc = func(ctx context.Context, hostInfo fleet.OrbitHostInfo, isMDMEnabled bool) (bool, error) {
		return false, nil
	}
	ds.ClearEndUserAfterWindowsResetFunc = func(ctx context.Context, opts ...fleet.DatastoreEnrollOrbitOption) (bool, error) {
		return false, nil
	}
	ds.EnrollOrbitFunc = func(ctx context.Context, opts ...fleet.DatastoreEnrollOrbitOption) (*fleet.Host, error) {
		// Echo the requested platform so post-enrollment platform-scoped logic runs as it would in production.
		var cfg fleet.DatastoreEnrollOrbitConfig
		for _, opt := range opts {
			opt(&cfg)
		}
		return &fleet.Host{ID: 1, UUID: "host-uuid-1", Platform: cfg.HostInfo.Platform}, nil
	}
	ds.MaybeAssociateHostWithScimUserFunc = func(ctx context.Context, hostID uint) error { return nil }
	return ds, svc, ctx
}

// noEUACtx builds a request context advertising only unrelated capabilities,
// simulating an agent that does not support end user auth.
func noEUACtx(ctx context.Context) context.Context {
	req := httptest.NewRequest("POST", "/api/fleet/orbit/enroll", nil)
	req.Header.Set(fleet.CapabilitiesHeader, "foo,bar")
	return capabilities.NewContext(ctx, req)
}

// euaCtx advertises the end user auth capability, so the bypass escape hatch
// does not fire and the prompt is actually returned.
func euaCtx(ctx context.Context) context.Context {
	req := httptest.NewRequest("POST", "/api/fleet/orbit/enroll", nil)
	req.Header.Set(fleet.CapabilitiesHeader, string(fleet.CapabilityEndUserAuth))
	return capabilities.NewContext(ctx, req)
}

func TestEscrowLUKSDataStatus(t *testing.T) {
	ds := new(mock.Store)
	svc, ctx := newTestService(t, ds, nil, nil, &TestServerOpts{License: &fleet.LicenseInfo{Tier: fleet.TierPremium}, SkipCreateTestUsers: true})
	hostCtx := test.HostContext(ctx, &fleet.Host{ID: 1, Platform: "ubuntu"})

	var gotInFlight []bool
	ds.SetEscrowInFlightFunc = func(ctx context.Context, hostID uint, inFlight bool) error {
		require.Equal(t, uint(1), hostID)
		gotInFlight = append(gotInFlight, inFlight)
		return nil
	}
	ds.ReportEscrowErrorFunc = func(ctx context.Context, hostID uint, err string) error {
		return nil
	}
	reset := func() {
		gotInFlight = nil
		ds.SetEscrowInFlightFuncInvoked, ds.ReportEscrowErrorFuncInvoked = false, false
	}

	for _, status := range []string{fleet.LinuxEscrowStatusPrompting, fleet.LinuxEscrowStatusEscrowing} {
		reset()
		require.NoError(t, svc.EscrowLUKSData(hostCtx, "", "", nil, "", "", status), status)
		require.Equal(t, []bool{true}, gotInFlight, status)
	}

	for _, status := range []string{fleet.LinuxEscrowStatusCanceled, fleet.LinuxEscrowStatusTimedOut} {
		reset()
		require.NoError(t, svc.EscrowLUKSData(hostCtx, "", "", nil, "", "", status), status)
		require.Equal(t, []bool{false}, gotInFlight, status)
	}

	// a status report is not an escrow result, so the other fields are ignored
	reset()
	require.NoError(t, svc.EscrowLUKSData(hostCtx, "", "", nil, "some client error", "", fleet.LinuxEscrowStatusPrompting))
	require.Equal(t, []bool{true}, gotInFlight)
	require.False(t, ds.ReportEscrowErrorFuncInvoked)

	reset()
	var bre *fleet.BadRequestError
	require.ErrorAs(t, svc.EscrowLUKSData(hostCtx, "", "", nil, "", "", "bogus"), &bre)
	require.False(t, ds.SetEscrowInFlightFuncInvoked)
	require.False(t, ds.ReportEscrowErrorFuncInvoked)

	for _, platform := range []string{"darwin", "windows"} {
		reset()
		unsupportedCtx := test.HostContext(ctx, &fleet.Host{ID: 1, Platform: platform})
		require.ErrorAs(t, svc.EscrowLUKSData(unsupportedCtx, "", "", nil, "", "", fleet.LinuxEscrowStatusPrompting), &bre, platform)
		require.ErrorAs(t, svc.EscrowLUKSData(unsupportedCtx, "", "", nil, "some client error", "", ""), &bre, platform)
		require.ErrorAs(t, svc.EscrowLUKSData(unsupportedCtx, "passphrase", "salt", new(uint(1)), "", "", ""), &bre, platform)
		require.False(t, ds.SetEscrowInFlightFuncInvoked)
		require.False(t, ds.ReportEscrowErrorFuncInvoked)
	}

	require.Error(t, svc.EscrowLUKSData(ctx, "", "", nil, "", "", fleet.LinuxEscrowStatusPrompting), "no host in context")
}

func TestRetryPolicyAutomationScript(t *testing.T) {
	ds := new(mock.Store)
	svc := &Service{ds: ds, logger: slog.New(slog.DiscardHandler)}
	host := &fleet.Host{ID: 42}
	hsr := &fleet.HostScriptResult{
		ScriptID:        new(uint(12)),
		PolicyID:        new(uint(34)),
		ScriptContentID: 56,
		ScriptContents:  "echo original contents",
		AttemptNumber:   new(1),
	}
	ds.NewHostScriptExecutionRequestFunc = func(_ context.Context, request *fleet.HostScriptRequestPayload) (*fleet.HostScriptResult, error) {
		require.Equal(t, host.ID, request.HostID)
		require.Equal(t, hsr.ScriptID, request.ScriptID)
		require.Equal(t, hsr.PolicyID, request.PolicyID)
		require.Equal(t, hsr.ScriptContentID, request.ScriptContentID)
		require.Equal(t, hsr.ScriptContents, request.ScriptContents)
		return nil, nil
	}

	require.NoError(t, svc.retryPolicyAutomationScript(t.Context(), host, hsr))
	require.True(t, ds.NewHostScriptExecutionRequestFuncInvoked)
}

func TestSaveHostScriptResultRecordsNotificationOutcomeOnDuplicate(t *testing.T) {
	ds := new(mock.Store)
	opts := &TestServerOpts{SkipCreateTestUsers: true}
	svc, ctx := newTestService(t, ds, nil, nil, opts)

	ds.GetHostScriptExecutionResultFunc = func(ctx context.Context, execID string) (*fleet.HostScriptResult, error) {
		return nil, newNotFoundError()
	}
	// a duplicate result, which the datastore ignores and reports by returning no script result
	ds.SetHostScriptExecutionResultFunc = func(ctx context.Context, result *fleet.HostScriptResultPayload, attemptNumber *int) (*fleet.HostScriptResult, string, error) {
		return nil, "", nil
	}

	var recordedExecutionID string
	opts.NotificationsMock.RecordOutcomeFunc = func(_ context.Context, executionID string, _ int64, _ string) error {
		recordedExecutionID = executionID
		return nil
	}

	hostCtx := test.HostContext(ctx, &fleet.Host{ID: 1, Platform: "chrome"})
	err := svc.SaveHostScriptResult(hostCtx, &fleet.HostScriptResultPayload{ExecutionID: "notify-exec-1"})
	require.NoError(t, err)
	// the first post can store the script result and fail before the outcome, so the outcome still
	// has to land when orbit retries and the result comes back as a duplicate
	require.True(t, opts.NotificationsMock.RecordOutcomeFuncInvoked)
	require.Equal(t, "notify-exec-1", recordedExecutionID)
}

func TestEnrollOrbitIncrementsReportsHostCount(t *testing.T) {
	// mock.Store hard-codes EnrollOrbit to return (nil, nil); use mock.DataStore so
	// EnrollOrbitFunc is honored.
	ds := new(mock.DataStore)
	lq := live_query_mock.New(t)
	svc, ctx := newTestService(t, ds, nil, lq)

	ds.VerifyEnrollSecretFunc = func(ctx context.Context, secret string) (*fleet.EnrollSecret, error) {
		return &fleet.EnrollSecret{Secret: secret}, nil
	}
	ds.GetHostIdentityCertByNameFunc = func(ctx context.Context, name string) (*hostidentity_types.HostIdentityCertificate, error) {
		return nil, nil
	}
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{}, nil
	}
	ds.MaybeAssociateHostWithScimUserFunc = func(ctx context.Context, hostID uint) error {
		return nil
	}
	ds.ClearEndUserAfterWindowsResetFunc = func(ctx context.Context, opts ...fleet.DatastoreEnrollOrbitOption) (bool, error) {
		return false, nil
	}
	newHost := true
	ds.EnrollOrbitFunc = func(ctx context.Context, opts ...fleet.DatastoreEnrollOrbitOption) (*fleet.Host, error) {
		enrollConfig := &fleet.DatastoreEnrollOrbitConfig{}
		for _, opt := range opts {
			opt(enrollConfig)
		}
		require.NotNil(t, enrollConfig.Created)
		*enrollConfig.Created = newHost
		return &fleet.Host{ID: 1, UUID: enrollConfig.HostInfo.HardwareUUID, Platform: "ubuntu"}, nil
	}
	var hostCountIncrs []int
	lq.IncrQueryReportsHostCountOverride = func(delta int) error {
		hostCountIncrs = append(hostCountIncrs, delta)
		return nil
	}

	hostInfo := fleet.OrbitHostInfo{HardwareUUID: "host-uuid-1", HardwareSerial: "serial-1", Hostname: "host-1", Platform: "ubuntu"}

	// A new host raises the cached host count behind the report cap.
	nodeKey, err := svc.EnrollOrbit(ctx, hostInfo, "secret", "")
	require.NoError(t, err)
	require.NotEmpty(t, nodeKey)
	require.Equal(t, []int{1}, hostCountIncrs)

	// A re-enrollment doesn't.
	newHost = false
	nodeKey, err = svc.EnrollOrbit(ctx, hostInfo, "secret", "")
	require.NoError(t, err)
	require.NotEmpty(t, nodeKey)
	require.Equal(t, []int{1}, hostCountIncrs)
}

// The datastore decides from the matched host's stored platform whether a host is back from a Windows reset, so the end user
// clear runs whatever platform fleetd reports.
func TestEnrollOrbitChecksResetWhateverPlatformReported(t *testing.T) {
	f := newOneTimeEnrollFixture(t, false)
	var checked []string
	f.ds.ClearEndUserAfterWindowsResetFunc = func(ctx context.Context, opts ...fleet.DatastoreEnrollOrbitOption) (bool, error) {
		checked = append(checked, orbitEnrollConfig(opts).HostInfo.HardwareUUID)
		return false, nil
	}
	info := f.orbitInfo()
	require.Equal(t, "darwin", info.Platform)
	_, err := f.svc.EnrollOrbit(f.ctx, info, "shared-secret", "")
	require.NoError(t, err)
	require.Equal(t, []string{info.HardwareUUID}, checked)
}

func TestEnrollOrbitWindowsZeroTouchHold(t *testing.T) {
	cases := []struct {
		name          string
		platform      string
		windowsMDM    bool
		premium       bool
		reset         bool
		noUUID        bool
		refusal       string
		wantHold      fleet.WindowsZeroTouchEnrollHold
		checksAllowed bool
	}{
		{name: "held", platform: "windows", windowsMDM: true, premium: true, wantHold: fleet.WindowsZeroTouchEnrollHoldNew, checksAllowed: true},
		{name: "not in Windows setup", platform: "windows", windowsMDM: true, premium: true,
			refusal: fleet.WindowsZeroTouchRefusedEnrolledBefore, checksAllowed: true},
		{name: "back from a reset", platform: "windows", windowsMDM: true, premium: true, reset: true,
			wantHold: fleet.WindowsZeroTouchEnrollHoldAfterReset, checksAllowed: true},
		{name: "back from a reset, not allowed", platform: "windows", windowsMDM: true, premium: true, reset: true,
			refusal: fleet.WindowsZeroTouchRefusedUUID, checksAllowed: true},
		{name: "Windows MDM off", platform: "windows", premium: true, refusal: fleet.WindowsZeroTouchRefusedMDMOff},
		{name: "Fleet Free", platform: "windows", windowsMDM: true, refusal: fleet.WindowsZeroTouchRefusedNotPremium},
		{name: "not Windows", platform: "darwin", windowsMDM: true, premium: true,
			refusal: fleet.WindowsZeroTouchRefusedNotWindows},
		{name: "no hardware UUID", platform: "windows", windowsMDM: true, premium: true, noUUID: true,
			refusal: fleet.WindowsZeroTouchRefusedNoUUID},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newOneTimeEnrollFixture(t, false)
			f.ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				ac := &fleet.AppConfig{}
				ac.MDM.EnabledAndConfigured = true
				ac.MDM.WindowsEnabledAndConfigured = c.windowsMDM
				return ac, nil
			}
			f.ds.ClearEndUserAfterWindowsResetFunc = func(ctx context.Context, opts ...fleet.DatastoreEnrollOrbitOption) (bool, error) {
				return c.reset, nil
			}
			f.ds.WindowsZeroTouchHoldAllowedFunc = func(ctx context.Context, hostInfo fleet.OrbitHostInfo, mdmEnabled, afterReset bool) (bool,
				string, error,
			) {
				assert.Equal(t, c.reset, afterReset)
				return c.refusal == "", c.refusal, nil
			}
			f.ds.MaybeAssociateHostWithScimUserFunc = func(ctx context.Context, hostID uint) error { return nil }
			var gotHold fleet.WindowsZeroTouchEnrollHold
			f.ds.EnrollOrbitFunc = func(ctx context.Context, opts ...fleet.DatastoreEnrollOrbitOption) (*fleet.Host, error) {
				gotHold = orbitEnrollConfig(opts).WindowsZeroTouchHold
				return &fleet.Host{ID: 42, UUID: f.row.HardwareUUID, Platform: c.platform}, nil
			}
			ctx := f.ctx
			if c.premium {
				ctx = license.NewContext(ctx, &fleet.LicenseInfo{Tier: fleet.TierPremium})
			}
			info := f.orbitInfo()
			info.Platform = c.platform
			info.WindowsZeroTouch = true
			if c.noUUID {
				info.HardwareUUID = " "
			}

			_, err := f.svc.EnrollOrbit(ctx, info, "shared-secret", "")
			require.NoError(t, err)
			assert.Equal(t, c.wantHold, gotHold)
			assert.Equal(t, c.checksAllowed, f.ds.WindowsZeroTouchHoldAllowedFuncInvoked)
			if c.refusal == "" {
				assert.NotContains(t, f.logs.String(), "not holding windows zero-touch host")
			} else {
				assert.Contains(t, f.logs.String(), fmt.Sprintf("reason=%q", c.refusal))
			}
		})
	}
}

func TestRecordOrbitConfigFallbackChanges(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	r := httptest.NewRequest(http.MethodPost, "/api/fleet/orbit/config", nil)
	r.Header.Set(fleet.OrbitConfigFallbackChangesHeader, "extensions, notifications.run_setup_experience,bogus,notifications.bogus")
	ctx := orbitConfigFallbackChangesContext(t.Context(), r)
	recordOrbitConfigFallbackChanges(ctx, logger, 42)
	require.Contains(t, logs.String(), "fields=\"[extensions notifications.run_setup_experience]\"")

	// No header, nothing recorded.
	logs.Reset()
	ctx = orbitConfigFallbackChangesContext(t.Context(), httptest.NewRequest(http.MethodPost, "/api/fleet/orbit/config", nil))
	recordOrbitConfigFallbackChanges(ctx, logger, 42)
	require.Empty(t, logs.String())
}
