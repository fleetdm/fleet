package worker

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/optjson"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	nanomdm_push "github.com/fleetdm/fleet/v4/server/mdm/nanomdm/push"
	mock "github.com/fleetdm/fleet/v4/server/mock/mdm"
	"github.com/fleetdm/fleet/v4/server/test"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockPusher struct {
	response *nanomdm_push.Response
	err      error
}

func (m mockPusher) Push(context.Context, []string) (map[string]*nanomdm_push.Response, error) {
	var res map[string]*nanomdm_push.Response
	if m.response != nil {
		res = map[string]*nanomdm_push.Response{
			m.response.Id: m.response,
		}
	}
	return res, m.err
}

type installAppResponse struct {
	CommandUUID string
	Error       error
}

type mockVPPInstaller struct {
	t                   *testing.T
	ds                  *mysql.Datastore
	installedApps       []*fleet.VPPApp
	appInstallResponses map[string]installAppResponse
	checkErr            error
	// queueInDatastore queues the install as an upcoming activity, as the service does, so that
	// activation (and the nano command it enqueues) is exercised.
	queueInDatastore bool
}

func (m *mockVPPInstaller) CheckCanInstallVPPApps(ctx context.Context, appleDevice bool, host *fleet.Host) error {
	require.True(m.t, appleDevice)
	return m.checkErr
}

type mockInHouseInstall struct {
	hostID          uint
	inHouseAppID    uint
	softwareTitleID uint
}

type mockInHouseAppInstaller struct {
	cmdUUID  string
	err      error
	installs []mockInHouseInstall
}

func (m *mockInHouseAppInstaller) InstallInHouseAppForSetupExperience(ctx context.Context, host *fleet.Host, inHouseAppID uint, softwareTitleID uint) (string, error) {
	m.installs = append(m.installs, mockInHouseInstall{hostID: host.ID, inHouseAppID: inHouseAppID, softwareTitleID: softwareTitleID})
	if m.err != nil {
		return "", m.err
	}
	return m.cmdUUID, nil
}

func (m *mockVPPInstaller) InstallVPPAppPostValidation(ctx context.Context, host *fleet.Host, vppApp *fleet.VPPApp, opts fleet.HostSoftwareInstallOptions) (string, error) {
	require.True(m.t, opts.ForSetupExperience)
	resp, ok := m.appInstallResponses[vppApp.AdamID]
	require.True(m.t, ok)
	m.installedApps = append(m.installedApps, vppApp)
	if resp.Error == nil && m.queueInDatastore {
		require.NoError(m.t, m.ds.InsertHostVPPSoftwareInstall(ctx, host.ID, vppApp.VPPAppID, resp.CommandUUID, "", opts))
	} else if resp.Error == nil {
		mysqltest.ExecAdhocSQL(m.t, m.ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `
          INSERT INTO nano_commands (command_uuid, request_type, command)
          VALUES (?, 'InstallApplication', '<?xml')
		`, resp.CommandUUID)
			if err != nil {
				return err
			}
			_, err = q.ExecContext(ctx, `
          INSERT INTO nano_enrollment_queue (id, command_uuid, active)
          VALUES (?, ?, 1)
		`, host.UUID, resp.CommandUUID)
			return err
		})
	}
	return resp.CommandUUID, resp.Error
}

func TestAppleMDM(t *testing.T) {
	ctx := context.Background()

	// use a real mysql datastore so that the test does not rely so much on
	// specific internals (sequence and number of calls, etc.). The MDM storage
	// and pusher are mocks.
	ds := mysqltest.CreateMySQLDS(t)
	// call TruncateTables immediately as a DB migation may have created jobs
	mysqltest.TruncateTables(t, ds)

	mdmStorage, err := ds.NewMDMAppleMDMStorage()
	require.NoError(t, err)

	// nopLog := slog.New(slog.DiscardHandler)
	// use this to debug/verify details of calls
	slogLog := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	testOrgName := "fleet-test"

	createEnrolledHost := func(t *testing.T, i int, teamID *uint, depAssignedToFleet bool, platform string) *fleet.Host {
		return createEnrolledAppleHost(t, ds, i, teamID, depAssignedToFleet, platform)
	}

	getEnqueuedCommandTypes := func(t *testing.T) []string {
		return getEnqueuedAppleCommandTypes(t, ds)
	}

	enableManualRelease := func(t *testing.T, teamID *uint) {
		if teamID == nil {
			enableAppCfg := func(enable bool) {
				ac, err := ds.AppConfig(ctx)
				require.NoError(t, err)
				ac.MDM.MacOSSetup.EnableReleaseDeviceManually = optjson.SetBool(enable)
				err = ds.SaveAppConfig(ctx, ac)
				require.NoError(t, err)
			}

			enableAppCfg(true)
			t.Cleanup(func() { enableAppCfg(false) })
		} else {
			enableTm := func(enable bool) {
				tm, err := ds.TeamWithExtras(ctx, *teamID) // TODO see if we can convert to TeamLite (will require a new save DS method)
				require.NoError(t, err)
				tm.Config.MDM.MacOSSetup.EnableReleaseDeviceManually = optjson.SetBool(enable)
				_, err = ds.SaveTeam(ctx, tm)
				require.NoError(t, err)
			}

			enableTm(true)
			t.Cleanup(func() { enableTm(false) })
		}
	}

	t.Run("no-op with nil commander", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		mdmWorker := &AppleMDM{
			Datastore: ds,
			Log:       slogLog,
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		// create a host and enqueue the job
		h := createEnrolledHost(t, 1, nil, true, "darwin")
		err := QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPEnrollmentTask, h.UUID, "darwin", nil, "", false, false)
		require.NoError(t, err)

		// run the worker, should mark the job as done
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		// ensure the job's not_before allows it to be returned if it were to run
		// again
		time.Sleep(time.Second)

		jobs, err := ds.GetQueuedJobs(ctx, 1, time.Now().UTC().Add(time.Minute)) // look in the future to catch any delayed job
		require.NoError(t, err)
		require.Empty(t, jobs)
	})

	t.Run("fails with unknown task", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		mdmWorker := &AppleMDM{
			Datastore: ds,
			Log:       slogLog,
			Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		// create a host and enqueue the job
		h := createEnrolledHost(t, 1, nil, true, "darwin")
		err := QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMTask("no-such-task"), h.UUID, "darwin", nil, "", false, false)
		require.NoError(t, err)

		// run the worker, should mark the job as failed
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		// ensure the job's not_before allows it to be returned
		time.Sleep(time.Second)

		jobs, err := ds.GetQueuedJobs(ctx, 1, time.Time{})
		require.NoError(t, err)
		require.Len(t, jobs, 1)
		require.Contains(t, jobs[0].Error, "unknown task: no-such-task")
		require.Equal(t, fleet.JobStateQueued, jobs[0].State)
		require.Equal(t, 1, jobs[0].Retries)
	})

	t.Run("installs default manifest", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledHost(t, 1, nil, true, "darwin")

		mdmWorker := &AppleMDM{
			Datastore: ds,
			Log:       slogLog,
			Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		// use "" instead of "darwin" as platform to test a queued job after the upgrade to iOS/iPadOS support.
		err := QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPEnrollmentTask, h.UUID, "", nil, "", false, false)
		require.NoError(t, err)

		// run the worker, should succeed
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		// ensure the job's not_before allows it to be returned if it were to run
		// again
		time.Sleep(time.Second)

		jobs, err := ds.GetQueuedJobs(ctx, 1, time.Now().UTC().Add(time.Minute)) // look in the future to catch any delayed job
		require.NoError(t, err)

		// there is no post-DEP release device job anymore
		require.Len(t, jobs, 0)

		require.ElementsMatch(t, []string{"InstallEnterpriseApplication"}, getEnqueuedCommandTypes(t))
	})

	t.Run("installs default manifest, manual release", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		t.Cleanup(func() { mysqltest.TruncateTables(t, ds) })

		h := createEnrolledHost(t, 1, nil, true, "darwin")
		enableManualRelease(t, nil)

		mdmWorker := &AppleMDM{
			Datastore: ds,
			Log:       slogLog,
			Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		err = QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPEnrollmentTask, h.UUID, "darwin", nil, "", false, false)
		require.NoError(t, err)

		// run the worker, should succeed
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		// ensure the job's not_before allows it to be returned if it were to run
		// again
		time.Sleep(time.Second)

		jobs, err := ds.GetQueuedJobs(ctx, 1, time.Now().UTC().Add(time.Minute)) // look in the future to catch any delayed job
		require.NoError(t, err)

		// there is no post-DEP release device job pending
		require.Empty(t, jobs)

		require.ElementsMatch(t, []string{"InstallEnterpriseApplication"}, getEnqueuedCommandTypes(t))
	})

	t.Run("installs custom bootstrap manifest", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledHost(t, 1, nil, true, "darwin")
		err := ds.InsertMDMAppleBootstrapPackage(ctx, &fleet.MDMAppleBootstrapPackage{
			Name:   "custom-bootstrap",
			TeamID: 0, // no-team
			Bytes:  []byte("test"),
			Sha256: []byte("test"),
			Token:  "token",
		}, nil)
		require.NoError(t, err)

		mdmWorker := &AppleMDM{
			Datastore: ds,
			Log:       slogLog,
			Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		err = QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPEnrollmentTask, h.UUID, "darwin", nil, "", false, false)
		require.NoError(t, err)

		// run the worker, should succeed
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		// ensure the job's not_before allows it to be returned if it were to run
		// again
		time.Sleep(time.Second)

		jobs, err := ds.GetQueuedJobs(ctx, 1, time.Now().UTC().Add(time.Minute)) // look in the future to catch any delayed job
		require.NoError(t, err)

		// the post-DEP release device job is not queued anymore
		require.Len(t, jobs, 0)

		require.ElementsMatch(t, []string{"InstallEnterpriseApplication", "InstallEnterpriseApplication"}, getEnqueuedCommandTypes(t))

		ms, err := ds.GetHostMDMMacOSSetup(ctx, h.ID)
		require.NoError(t, err)
		require.Equal(t, "custom-bootstrap", ms.BootstrapPackageName)
	})

	t.Run("bootstrap package comes before profiles", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		// create some config profiles that should be installed during enrollment
		for i := 1; i <= 3; i++ {
			_, err := ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
				Mobileconfig: fmt.Appendf(nil, "profile%d", i),
				Identifier:   fmt.Sprintf("profile%d", i),
				Name:         fmt.Sprintf("Profile %d", i),
			}, nil)
			require.NoError(t, err)
		}

		h := createEnrolledHost(t, 1, nil, true, "darwin")
		err := ds.InsertMDMAppleBootstrapPackage(ctx, &fleet.MDMAppleBootstrapPackage{
			Name:   "custom-bootstrap",
			TeamID: 0, // no-team
			Bytes:  []byte("test"),
			Sha256: []byte("test"),
			Token:  "token",
		}, nil)
		require.NoError(t, err)

		mdmWorker := &AppleMDM{
			Datastore: ds,
			Log:       slogLog,
			Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		err = QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPEnrollmentTask, h.UUID, "darwin", nil, "", false, false)
		require.NoError(t, err)

		// run the worker, should succeed
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		// fetch the enqueued commands in the order they were created. Both the
		// fleetd install and the bootstrap package install use the
		// "InstallEnterpriseApplication" request type, so we disambiguate them by
		// their command body: fleetd is sent with a ManifestURL, while the
		// bootstrap package embeds the manifest inline (Manifest key).
		type enqueuedCommand struct {
			RequestType string `db:"request_type"`
			Command     string `db:"command"`
		}
		var commands []enqueuedCommand
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &commands, "SELECT request_type, command FROM nano_enrollment_queue neq INNER JOIN nano_commands nc ON neq.command_uuid = nc.command_uuid WHERE neq.id = ? ORDER BY neq.created_at", h.UUID)
		})

		fleetdIdx, bootstrapIdx := -1, -1
		var profileIdxs []int
		for i, c := range commands {
			switch {
			case c.RequestType == "InstallEnterpriseApplication" && strings.Contains(c.Command, "ManifestURL"):
				fleetdIdx = i
			case c.RequestType == "InstallEnterpriseApplication":
				bootstrapIdx = i
			case c.RequestType == "InstallProfile" || c.RequestType == "DeclarativeManagement":
				profileIdxs = append(profileIdxs, i)
			}
		}

		// all three kinds of commands should have been enqueued
		require.NotEqual(t, -1, fleetdIdx, "fleetd install command not found")
		require.NotEqual(t, -1, bootstrapIdx, "bootstrap package install command not found")
		require.NotEmpty(t, profileIdxs, "no profile commands found")

		// fleetd install always comes before the bootstrap package
		require.Less(t, fleetdIdx, bootstrapIdx, "fleetd install must come before the bootstrap package")

		// the bootstrap package always comes before any profile command
		for _, idx := range profileIdxs {
			require.Less(t, bootstrapIdx, idx, "bootstrap package must come before all profile commands")
		}
	})

	t.Run("installs custom bootstrap manifest of a team", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "test"})
		require.NoError(t, err)

		h := createEnrolledHost(t, 1, &tm.ID, true, "darwin")
		err = ds.InsertMDMAppleBootstrapPackage(ctx, &fleet.MDMAppleBootstrapPackage{
			Name:   "custom-team-bootstrap",
			TeamID: tm.ID,
			Bytes:  []byte("test"),
			Sha256: []byte("test"),
			Token:  "token",
		}, nil)
		require.NoError(t, err)

		mdmWorker := &AppleMDM{
			Datastore: ds,
			Log:       slogLog,
			Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		err = QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPEnrollmentTask, h.UUID, "darwin", &tm.ID, "", false, false)
		require.NoError(t, err)

		// run the worker, should succeed
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		// ensure the job's not_before allows it to be returned if it were to run
		// again
		time.Sleep(time.Second)

		jobs, err := ds.GetQueuedJobs(ctx, 1, time.Now().UTC().Add(time.Minute)) // look in the future to catch any delayed job
		require.NoError(t, err)

		// the post-DEP release device job is not queued anymore
		require.Len(t, jobs, 0)

		require.ElementsMatch(t, []string{"InstallEnterpriseApplication", "InstallEnterpriseApplication"}, getEnqueuedCommandTypes(t))

		ms, err := ds.GetHostMDMMacOSSetup(ctx, h.ID)
		require.NoError(t, err)
		require.Equal(t, "custom-team-bootstrap", ms.BootstrapPackageName)
	})

	t.Run("installs custom bootstrap manifest of a team, manual release", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		t.Cleanup(func() { mysqltest.TruncateTables(t, ds) })

		tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "test"})
		require.NoError(t, err)
		enableManualRelease(t, &tm.ID)

		h := createEnrolledHost(t, 1, &tm.ID, true, "darwin")
		err = ds.InsertMDMAppleBootstrapPackage(ctx, &fleet.MDMAppleBootstrapPackage{
			Name:   "custom-team-bootstrap",
			TeamID: tm.ID,
			Bytes:  []byte("test"),
			Sha256: []byte("test"),
			Token:  "token",
		}, nil)
		require.NoError(t, err)

		mdmWorker := &AppleMDM{
			Datastore: ds,
			Log:       slogLog,
			Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		err = QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPEnrollmentTask, h.UUID, "darwin", &tm.ID, "", false, false)
		require.NoError(t, err)

		// run the worker, should succeed
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		// ensure the job's not_before allows it to be returned if it were to run
		// again
		time.Sleep(time.Second)

		jobs, err := ds.GetQueuedJobs(ctx, 1, time.Now().UTC().Add(time.Minute)) // look in the future to catch any delayed job
		require.NoError(t, err)

		// there is no post-DEP release device job pending
		require.Empty(t, jobs)

		require.ElementsMatch(t, []string{"InstallEnterpriseApplication", "InstallEnterpriseApplication"}, getEnqueuedCommandTypes(t))

		ms, err := ds.GetHostMDMMacOSSetup(ctx, h.ID)
		require.NoError(t, err)
		require.Equal(t, "custom-team-bootstrap", ms.BootstrapPackageName)
	})

	t.Run("unknown enroll reference", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledHost(t, 1, nil, true, "darwin")

		mdmWorker := &AppleMDM{
			Datastore: ds,
			Log:       slogLog,
			Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		err := QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPEnrollmentTask, h.UUID, "darwin", nil, "abcd", false, false)
		require.NoError(t, err)

		// run the worker, should succeed
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		// ensure the job's not_before allows it to be returned if it were to run
		// again
		time.Sleep(time.Second)

		jobs, err := ds.GetQueuedJobs(ctx, 1, time.Time{})
		require.NoError(t, err)
		require.Len(t, jobs, 1)
		require.Contains(t, jobs[0].Error, "MDMIdPAccount with uuid abcd was not found")
		require.Equal(t, fleet.JobStateQueued, jobs[0].State)
		require.Equal(t, 1, jobs[0].Retries)
	})

	t.Run("enroll reference but SSO disabled", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		err := ds.InsertMDMIdPAccount(ctx, &fleet.MDMIdPAccount{
			Username: "test",
			Fullname: "test",
			Email:    "test@example.com",
		})
		require.NoError(t, err)

		idpAcc, err := ds.GetMDMIdPAccountByEmail(ctx, "test@example.com")
		require.NoError(t, err)

		h := createEnrolledHost(t, 1, nil, true, "darwin")

		mdmWorker := &AppleMDM{
			Datastore: ds,
			Log:       slogLog,
			Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		err = QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPEnrollmentTask, h.UUID, "darwin", nil, idpAcc.UUID, false, false)
		require.NoError(t, err)

		// run the worker, should succeed
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		// ensure the job's not_before allows it to be returned if it were to run
		// again
		time.Sleep(time.Second)

		jobs, err := ds.GetQueuedJobs(ctx, 1, time.Now().UTC().Add(time.Minute)) // look in the future to catch any delayed job
		require.NoError(t, err)

		// the post-DEP release device job is not queued anymore
		require.Len(t, jobs, 0)

		// confirm that AccountConfiguration command was not enqueued
		require.ElementsMatch(t, []string{"InstallEnterpriseApplication"}, getEnqueuedCommandTypes(t))
	})

	t.Run("enroll reference with SSO enabled", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		err := ds.InsertMDMIdPAccount(ctx, &fleet.MDMIdPAccount{
			Username: "test",
			Fullname: "test",
			Email:    "test@example.com",
		})
		require.NoError(t, err)

		idpAcc, err := ds.GetMDMIdPAccountByEmail(ctx, "test@example.com")
		require.NoError(t, err)

		tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "test"})
		require.NoError(t, err)
		tm, err = ds.TeamWithExtras(ctx, tm.ID) // TODO see if we can convert to TeamLite (will require a new save DS method)
		require.NoError(t, err)
		tm.Config.MDM.MacOSSetup.EnableEndUserAuthentication = true
		_, err = ds.SaveTeam(ctx, tm)
		require.NoError(t, err)

		h := createEnrolledHost(t, 1, &tm.ID, true, "darwin")

		mdmWorker := &AppleMDM{
			Datastore: ds,
			Log:       slogLog,
			Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		err = QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPEnrollmentTask, h.UUID, "darwin", &tm.ID, idpAcc.UUID, false, false)
		require.NoError(t, err)

		// run the worker, should succeed
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		// ensure the job's not_before allows it to be returned if it were to run
		// again
		time.Sleep(time.Second)

		jobs, err := ds.GetQueuedJobs(ctx, 1, time.Now().UTC().Add(time.Minute)) // look in the future to catch any delayed job
		require.NoError(t, err)

		// the post-DEP release device job is not queued anymore
		require.Len(t, jobs, 0)

		require.ElementsMatch(t, []string{"InstallEnterpriseApplication", "AccountConfiguration"}, getEnqueuedCommandTypes(t))
	})

	t.Run("enroll reference with SSO enabled on iOS does not send AccountConfiguration", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		err := ds.InsertMDMIdPAccount(ctx, &fleet.MDMIdPAccount{
			Username: "test",
			Fullname: "test",
			Email:    "test@example.com",
		})
		require.NoError(t, err)

		idpAcc, err := ds.GetMDMIdPAccountByEmail(ctx, "test@example.com")
		require.NoError(t, err)

		tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "test"})
		require.NoError(t, err)
		tm, err = ds.TeamWithExtras(ctx, tm.ID)
		require.NoError(t, err)
		tm.Config.MDM.MacOSSetup.EnableEndUserAuthentication = true
		_, err = ds.SaveTeam(ctx, tm)
		require.NoError(t, err)

		h := createEnrolledHost(t, 1, &tm.ID, true, "ios")

		mdmWorker := &AppleMDM{
			Datastore: ds,
			Log:       slogLog,
			Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		err = QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPEnrollmentTask, h.UUID, "ios", &tm.ID, idpAcc.UUID, false, false)
		require.NoError(t, err)

		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		// AccountConfiguration is macOS-only and must NOT be sent to iOS/iPadOS devices.
		// iOS doesn't get InstallEnterpriseApplication (fleetd) either, so no MDM
		// commands should be enqueued (the release device follow-up job is expected
		// to remain queued since there is no real device to respond).
		cmdTypes := getEnqueuedCommandTypes(t)
		require.NotContains(t, cmdTypes, "AccountConfiguration", "AccountConfiguration must not be sent to iOS/iPadOS devices")
	})

	t.Run("installs fleetd for manual enrollments", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledHost(t, 1, nil, true, "darwin")

		mdmWorker := &AppleMDM{
			Datastore: ds,
			Log:       slogLog,
			Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		err := QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostManualEnrollmentTask, h.UUID, "darwin", nil, "", false, false)
		require.NoError(t, err)

		// run the worker, should succeed
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		// ensure the job's not_before allows it to be returned if it were to run
		// again
		time.Sleep(time.Second)

		jobs, err := ds.GetQueuedJobs(ctx, 1, time.Now().UTC().Add(time.Minute)) // look in the future to catch any delayed job
		require.NoError(t, err)
		require.Empty(t, jobs)
		require.ElementsMatch(t, []string{"InstallEnterpriseApplication"}, getEnqueuedCommandTypes(t))
	})

	t.Run("fleetd comes before profiles for manual enrollments", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		for i := 1; i <= 3; i++ {
			_, err := ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
				Mobileconfig: fmt.Appendf(nil, "profile%d", i),
				Identifier:   fmt.Sprintf("profile%d", i),
				Name:         fmt.Sprintf("Profile %d", i),
			}, nil)
			require.NoError(t, err)
		}

		h := createEnrolledHost(t, 1, nil, true, "darwin")

		mdmWorker := &AppleMDM{
			Datastore: ds,
			Log:       slogLog,
			Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		err := QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostManualEnrollmentTask, h.UUID, "darwin", nil, "", false, false)
		require.NoError(t, err)

		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		var requestTypes []string
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(ctx, q, &requestTypes, "SELECT request_type FROM nano_enrollment_queue neq INNER JOIN nano_commands nc ON neq.command_uuid = nc.command_uuid WHERE neq.id = ? ORDER BY neq.priority DESC, neq.created_at", h.UUID)
		})
		require.Greater(t, len(requestTypes), 1, "expected fleetd and profile commands to be enqueued")
		require.Equal(t, "InstallEnterpriseApplication", requestTypes[0], "fleetd install must be the device's first command")
		for _, rt := range requestTypes[1:] {
			require.Contains(t, []string{"InstallProfile", "DeclarativeManagement"}, rt)
		}
	})

	t.Run("use worker for automatic release", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledHost(t, 1, nil, true, "darwin")

		mdmWorker := &AppleMDM{
			Datastore: ds,
			Log:       slogLog,
			Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		err := QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPEnrollmentTask, h.UUID, "darwin", nil, "", true, false)
		require.NoError(t, err)

		// run the worker, should succeed
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		// ensure the job's not_before allows it to be returned if it were to run
		// again
		time.Sleep(time.Second)

		require.ElementsMatch(t, []string{"InstallEnterpriseApplication"}, getEnqueuedCommandTypes(t))

		// the release device job got enqueued
		jobs, err := ds.GetQueuedJobs(ctx, 1, time.Now().Add(time.Minute)) // release job is always added with a delay
		require.NoError(t, err)
		require.Len(t, jobs, 1)
		require.Equal(t, fleet.JobStateQueued, jobs[0].State)
		require.Equal(t, appleMDMJobName, jobs[0].Name)
		require.Contains(t, string(*jobs[0].Args), AppleMDMPostDEPReleaseDeviceTask)
	})

	t.Run("automatic release retries and give up", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledHost(t, 1, nil, true, "darwin")

		mdmWorker := &AppleMDM{
			Datastore: ds,
			Log:       slogLog,
			Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		err := QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPEnrollmentTask, h.UUID, "darwin", nil, "", true, false)
		require.NoError(t, err)

		// run the worker, should succeed
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		// ensure the job's not_before allows it to be returned if it were to run
		// again
		time.Sleep(time.Second)

		require.ElementsMatch(t, []string{"InstallEnterpriseApplication"}, getEnqueuedCommandTypes(t))

		// the release device job got enqueued, and it will constantly re-enqueue
		// itself because the command is never acknowledged
		var (
			previousID     uint
			firstStartedAt time.Time
		)
		for i := 0; i <= 10; i++ {
			jobs, err := ds.GetQueuedJobs(ctx, 2, time.Now().UTC().Add(time.Minute)) // release job is always added with a delay
			require.NoError(t, err)
			require.Len(t, jobs, 1)

			releaseJob := jobs[0]
			require.Equal(t, fleet.JobStateQueued, releaseJob.State)
			require.Equal(t, appleMDMJobName, releaseJob.Name)
			require.NotEqual(t, previousID, releaseJob.ID)
			previousID = releaseJob.ID

			var args appleMDMArgs
			err = json.Unmarshal([]byte(*releaseJob.Args), &args)
			require.NoError(t, err)
			require.Equal(t, args.Task, AppleMDMPostDEPReleaseDeviceTask)
			require.EqualValues(t, i, args.ReleaseDeviceAttempt)

			if i == 0 {
				// first time, there is no release device started at
				require.Nil(t, args.ReleaseDeviceStartedAt)
			} else {
				require.NotNil(t, args.ReleaseDeviceStartedAt)
				if i == 1 {
					firstStartedAt = *args.ReleaseDeviceStartedAt
				} else {
					require.True(t, firstStartedAt.Equal(*args.ReleaseDeviceStartedAt))
				}
			}

			if i == 10 {
				// finally, after 10 attempts, update the release started at to make it
				// meet the maximum wait time and actually do the release on the next
				// processing.
				startedAt := firstStartedAt.Add(-time.Hour)
				args.ReleaseDeviceStartedAt = &startedAt
				b, err := json.Marshal(args)
				require.NoError(t, err)
				mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
					_, err := q.ExecContext(ctx, `UPDATE jobs SET args = ? WHERE id = ?`, string(b), releaseJob.ID)
					return err
				})
			}
			// update the job to make it available to run immediately
			releaseJob.NotBefore = time.Now().UTC().Add(-time.Minute)
			_, err = ds.UpdateJob(ctx, releaseJob.ID, releaseJob)
			require.NoError(t, err)

			// run the worker, should succeed and re-enqueue a new job with the same args
			err = w.ProcessJobs(ctx)
			require.NoError(t, err)
		}

		// on the last processing, it did end up releasing the device due to the
		// limit of attempts and wait delay being reached.
		require.ElementsMatch(t, []string{"InstallEnterpriseApplication", "DeviceConfigured"}, getEnqueuedCommandTypes(t))

		// job queue is now empty
		jobs, err := ds.GetQueuedJobs(ctx, 2, time.Now().UTC().Add(time.Minute))
		require.NoError(t, err)
		require.Len(t, jobs, 0)
	})

	t.Run("automatic release succeeds after a few attempts", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledHost(t, 1, nil, true, "darwin")

		mdmWorker := &AppleMDM{
			Datastore: ds,
			Log:       slogLog,
			Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		err := QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPEnrollmentTask, h.UUID, "darwin", nil, "", true, false)
		require.NoError(t, err)

		// run the worker, should succeed
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		// ensure the job's not_before allows it to be returned if it were to run
		// again
		time.Sleep(time.Second)

		require.ElementsMatch(t, []string{"InstallEnterpriseApplication"}, getEnqueuedCommandTypes(t))

		for i := 0; i <= 4; i++ {
			jobs, err := ds.GetQueuedJobs(ctx, 2, time.Now().UTC().Add(time.Minute)) // release job is always added with a delay
			require.NoError(t, err)
			require.Len(t, jobs, 1)

			releaseJob := jobs[0]
			require.Equal(t, fleet.JobStateQueued, releaseJob.State)
			require.Equal(t, appleMDMJobName, releaseJob.Name)

			if i == 4 {
				// after 4 attempts, record a result for the command so it gets released
				mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
					_, err := q.ExecContext(ctx, `INSERT INTO nano_command_results (id, command_uuid, status, result)
						SELECT ?, command_uuid, ?, ? FROM nano_commands`,
						h.UUID, "Acknowledged", `<?xml`)
					return err
				})
			}
			// update the job to make it available to run immediately
			releaseJob.NotBefore = time.Now().UTC().Add(-time.Minute)
			_, err = ds.UpdateJob(ctx, releaseJob.ID, releaseJob)
			require.NoError(t, err)

			// run the worker, should succeed and re-enqueue a new job with the same args
			err = w.ProcessJobs(ctx)
			require.NoError(t, err)
		}

		// on the last processing, it did release the device due to all pending
		// commands being completed.
		require.ElementsMatch(t, []string{"InstallEnterpriseApplication", "DeviceConfigured"}, getEnqueuedCommandTypes(t))

		// job queue is now empty
		jobs, err := ds.GetQueuedJobs(ctx, 2, time.Now().UTC().Add(time.Minute))
		require.NoError(t, err)
		require.Len(t, jobs, 0)
	})

	t.Run("automatic release does not wait for a command removed from the queue", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledHost(t, 1, nil, true, "darwin")

		mdmWorker := &AppleMDM{
			Datastore: ds,
			Log:       slogLog,
			Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		err := QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPEnrollmentTask, h.UUID, "darwin", nil, "", true, false)
		require.NoError(t, err)

		err = w.ProcessJobs(ctx)
		require.NoError(t, err)
		time.Sleep(time.Second)

		require.ElementsMatch(t, []string{"InstallEnterpriseApplication"}, getEnqueuedCommandTypes(t))

		jobs, err := ds.GetQueuedJobs(ctx, 1, time.Now().UTC().Add(time.Minute))
		require.NoError(t, err)
		require.Len(t, jobs, 1)
		releaseJob := jobs[0]
		require.Contains(t, string(*releaseJob.Args), AppleMDMPostDEPReleaseDeviceTask)

		// remove the unanswered command from the host's queue, as the profiles
		// reconciler does when a pending profile install no longer applies
		var cmdUUID string
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &cmdUUID, `SELECT command_uuid FROM nano_enrollment_queue WHERE id = ?`, h.UUID)
		})
		err = mdmStorage.BulkDeleteHostUserCommandsWithoutResults(ctx, map[string][]string{cmdUUID: {h.UUID}})
		require.NoError(t, err)

		releaseJob.NotBefore = time.Now().UTC().Add(-time.Minute)
		_, err = ds.UpdateJob(ctx, releaseJob.ID, releaseJob)
		require.NoError(t, err)

		// the device is released on this attempt instead of waiting for the
		// maximum wait time
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		require.ElementsMatch(t, []string{"InstallEnterpriseApplication", "DeviceConfigured"}, getEnqueuedCommandTypes(t))

		jobs, err = ds.GetQueuedJobs(ctx, 1, time.Now().UTC().Add(time.Minute))
		require.NoError(t, err)
		require.Empty(t, jobs)
	})

	t.Run("automatic release waits for an install not yet activated", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "release-wait"})
		require.NoError(t, err)
		hWaiting := createEnrolledHost(t, 1, &tm.ID, true, "ios")
		hReleased := createEnrolledHost(t, 2, nil, true, "ios")
		// outside an MDM migration, macOS doesn't use upcoming activities in this flow, so they
		// don't hold its release; during a migration its App Store app installs do
		hMac := createEnrolledHost(t, 3, nil, true, "darwin")
		hMacMigrating := createEnrolledHost(t, 4, nil, true, "darwin")

		mdmWorker := &AppleMDM{
			Datastore: ds,
			Log:       slogLog,
			Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		// an install queued behind another activity has no MDM command yet; the other
		// host awaits a command that is neither queued nor upcoming
		waitingExecID, releasedExecID, macExecID, macMigratingExecID := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO upcoming_activities (host_id, activity_type, execution_id, payload)
				VALUES (?, 'vpp_app_install', ?, '{}'), (?, 'vpp_app_install', ?, '{}'), (?, 'vpp_app_install', ?, '{}')`,
				hWaiting.ID, waitingExecID, hMac.ID, macExecID, hMacMigrating.ID, macMigratingExecID)
			return err
		})
		require.NoError(t, QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPReleaseDeviceTask, hWaiting.UUID, "ios", &tm.ID, "", false, true, waitingExecID))
		require.NoError(t, QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPReleaseDeviceTask, hReleased.UUID, "ios", nil, "", false, true, releasedExecID))
		require.NoError(t, QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPReleaseDeviceTask, hMac.UUID, "darwin", nil, "", false, false, macExecID))
		require.NoError(t, QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPReleaseDeviceTask, hMacMigrating.UUID, "darwin", nil, "", false, true, macMigratingExecID))

		runReleaseJobs := func() []*fleet.Job {
			jobs, err := ds.GetQueuedJobs(ctx, 10, time.Now().UTC().Add(time.Minute))
			require.NoError(t, err)
			for _, job := range jobs {
				job.NotBefore = time.Now().UTC().Add(-time.Minute)
				_, err = ds.UpdateJob(ctx, job.ID, job)
				require.NoError(t, err)
			}
			require.NoError(t, w.ProcessJobs(ctx))
			jobs, err = ds.GetQueuedJobs(ctx, 10, time.Now().UTC().Add(time.Minute))
			require.NoError(t, err)
			return jobs
		}
		hostCommandTypes := func(h *fleet.Host) []string {
			var types []string
			mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				return sqlx.SelectContext(ctx, q, &types, `SELECT nc.request_type FROM nano_enrollment_queue neq
					JOIN nano_commands nc ON nc.command_uuid = neq.command_uuid WHERE neq.id = ?`, h.UUID)
			})
			return types
		}

		jobs := runReleaseJobs()
		require.Empty(t, hostCommandTypes(hWaiting))
		require.Equal(t, []string{"DeviceConfigured"}, hostCommandTypes(hReleased))
		require.Equal(t, []string{"DeviceConfigured"}, hostCommandTypes(hMac))
		require.Empty(t, hostCommandTypes(hMacMigrating))
		require.Len(t, jobs, 2)
		var waitingHosts []string
		for _, job := range jobs {
			var args appleMDMArgs
			require.NoError(t, json.Unmarshal(*job.Args, &args))
			waitingHosts = append(waitingHosts, args.HostUUID)
		}
		require.ElementsMatch(t, []string{hWaiting.UUID, hMacMigrating.UUID}, waitingHosts)

		// once it's no longer upcoming and has no MDM command, it no longer holds the release
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `DELETE FROM upcoming_activities WHERE execution_id IN (?, ?)`, waitingExecID, macMigratingExecID)
			return err
		})
		jobs = runReleaseJobs()
		require.Empty(t, jobs)
		require.Equal(t, []string{"DeviceConfigured"}, hostCommandTypes(hWaiting))
		require.Equal(t, []string{"DeviceConfigured"}, hostCommandTypes(hReleased))
		require.Equal(t, []string{"DeviceConfigured"}, hostCommandTypes(hMacMigrating))
	})

	t.Run("automatic release waits for an install activated while it is checked", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledHost(t, 1, nil, true, "ios")
		execID := uuid.NewString()
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO upcoming_activities (host_id, activity_type, execution_id, payload)
				VALUES (?, 'vpp_app_install', ?, '{}')`, h.ID, execID)
			return err
		})

		// the install activates after its results were read but before its upcoming activity is
		activatingDS := &activateOnMetaDatastore{Datastore: ds, activate: func() {
			mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				if _, err := q.ExecContext(ctx, `UPDATE upcoming_activities SET activated_at = NOW() WHERE execution_id = ?`, execID); err != nil {
					return err
				}
				if _, err := q.ExecContext(ctx, `INSERT INTO nano_commands (command_uuid, request_type, command) VALUES (?, 'InstallApplication', '<?xml')`, execID); err != nil {
					return err
				}
				_, err := q.ExecContext(ctx, `INSERT INTO nano_enrollment_queue (id, command_uuid, active) VALUES (?, ?, 1)`, h.UUID, execID)
				return err
			})
		}}
		w := NewWorker(ds, slogLog)
		w.Register(&AppleMDM{
			Datastore: activatingDS,
			Log:       slogLog,
			Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
		})

		require.NoError(t, QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPReleaseDeviceTask, h.UUID, "ios", nil, "", false, true, execID))
		jobs, err := ds.GetQueuedJobs(ctx, 1, time.Now().UTC().Add(time.Minute))
		require.NoError(t, err)
		require.Len(t, jobs, 1)
		jobs[0].NotBefore = time.Now().UTC().Add(-time.Minute)
		_, err = ds.UpdateJob(ctx, jobs[0].ID, jobs[0])
		require.NoError(t, err)
		require.NoError(t, w.ProcessJobs(ctx))

		require.True(t, activatingDS.activated)
		require.NotContains(t, getEnqueuedCommandTypes(t), "DeviceConfigured")
		jobs, err = ds.GetQueuedJobs(ctx, 1, time.Now().UTC().Add(time.Minute))
		require.NoError(t, err)
		require.Len(t, jobs, 1)
	})

	t.Run("installs enqueued VPP apps", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		test.CreateInsertGlobalVPPToken(t, ds)
		defer mysqltest.TruncateTables(t, ds)

		tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "test"})
		require.NoError(t, err)

		h := createEnrolledHost(t, 1, &tm.ID, true, "ios")

		expectedAppInstalls := []*fleet.VPPApp{}

		for i := 0; i < 3; i++ {
			idx := fmt.Sprint(i)
			vppApp := &fleet.VPPApp{
				Name: "vpp_worker-" + idx, LatestVersion: "1.0.0", VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "depworker-" + idx, Platform: fleet.IOSPlatform}},
				BundleIdentifier: "b" + idx,
			}
			vppAppWithTeam, err := ds.InsertVPPAppWithTeam(ctx, vppApp, &tm.ID, nil)
			require.NoError(t, err)
			expectedAppInstalls = append(expectedAppInstalls, vppAppWithTeam)
		}

		appInstallResponses := make(map[string]installAppResponse, len(expectedAppInstalls))

		for _, appWithTeam := range expectedAppInstalls {
			mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				stmt := `
INSERT INTO setup_experience_status_results (
	host_uuid,
	name,
	status,
	vpp_app_team_id
) VALUES (?, ?, ?, ?)
 `
				_, err = q.ExecContext(ctx, stmt, h.UUID, appWithTeam.Name, fleet.SetupExperienceStatusPending, appWithTeam.VPPAppTeam.AppTeamID)
				return err
			})
			appInstallResponses[appWithTeam.AdamID] = installAppResponse{CommandUUID: uuid.NewString(), Error: nil}
		}

		vppInstaller := &mockVPPInstaller{t: t, ds: ds, appInstallResponses: appInstallResponses}

		mdmWorker := &AppleMDM{
			VPPInstaller: vppInstaller,
			Datastore:    ds,
			Log:          slogLog,
			Commander:    apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		err = QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPEnrollmentTask, h.UUID, h.Platform, nil, "", true, false)
		require.NoError(t, err)

		// run the worker, should succeed
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		// ensure the job's not_before allows it to be returned if it were to run
		// again
		time.Sleep(time.Second)

		jobs, err := ds.GetQueuedJobs(ctx, 10, time.Now().UTC().Add(time.Minute)) // look in the future to catch any delayed job
		require.NoError(t, err)
		require.NotEmpty(t, jobs)
		var releaseJob *fleet.Job
		for _, job := range jobs {
			if job.Name == appleMDMJobName {
				// THere should only be one release job
				require.Nil(t, releaseJob)
				releaseJob = job
			}
		}
		// We should have found a release job
		require.NotNil(t, releaseJob)
		// It should be the release task
		require.Contains(t, string(*releaseJob.Args), AppleMDMPostDEPReleaseDeviceTask)
		// And it should contain the command IDs for the installs
		expectedAdamIDs := make([]string, 0, len(expectedAppInstalls))
		installedAdamIDs := make([]string, 0, len(vppInstaller.installedApps))
		for _, app := range expectedAppInstalls {
			require.Contains(t, string(*releaseJob.Args), appInstallResponses[app.AdamID].CommandUUID)
			expectedAdamIDs = append(expectedAdamIDs, app.AdamID)
		}
		for _, installed := range vppInstaller.installedApps {
			installedAdamIDs = append(installedAdamIDs, installed.AdamID)
		}
		require.ElementsMatch(t, expectedAdamIDs, installedAdamIDs)

		results, err := ds.ListSetupExperienceResultsByHostUUID(ctx, h.UUID, tm.ID)
		require.NoError(t, err)
		require.Len(t, results, len(expectedAppInstalls))
		for _, result := range results {
			require.Equal(t, fleet.SetupExperienceStatusRunning, result.Status)
		}

		// Acknowledge the commands - the release job should still re-enqueue itself and await the installs
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO nano_command_results (id, command_uuid, status, result)
						SELECT ?, command_uuid, ?, ? FROM nano_commands`,
				h.UUID, "Acknowledged", `<?xml`)
			return err
		})

		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE jobs SET not_before=? WHERE id=?`, time.Now().Add(-time.Minute), releaseJob.ID)
			return err
		})

		// run the worker, should succeed
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		releaseJob = nil

		jobs, err = ds.GetQueuedJobs(ctx, 10, time.Now().UTC().Add(time.Minute+time.Second)) // look in the future to catch any delayed job

		for _, job := range jobs {
			if job.Name == appleMDMJobName {
				// THere should only be one release job
				require.Nil(t, releaseJob)
				releaseJob = job
			}
		}
		// We should have found a release job
		require.NotNil(t, releaseJob)
		// It should be the release task
		require.Contains(t, string(*releaseJob.Args), AppleMDMPostDEPReleaseDeviceTask)

		// Now update setup_experience_status as if the installs succeeded
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE setup_experience_status_results SET status=? WHERE host_uuid=?`, fleet.SetupExperienceStatusSuccess, h.UUID)
			return err
		})

		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE jobs SET not_before=? WHERE id=?`, time.Now().Add(-time.Minute), releaseJob.ID)
			return err
		})

		// run the worker, should succeed
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		jobs, err = ds.GetQueuedJobs(ctx, 10, time.Now().UTC().Add(time.Minute+time.Second)) // look in the future to catch any delayed job

		for _, job := range jobs {
			if job.Name == appleMDMJobName {
				require.Fail(t, "there should be no more release jobs queued")
			}
		}

		require.Contains(t, getEnqueuedCommandTypes(t), "DeviceConfigured")
	})

	t.Run("marks failed VPP installs as failed, runs all others", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		test.CreateInsertGlobalVPPToken(t, ds)
		defer mysqltest.TruncateTables(t, ds)
		badCommandUUID := "bad-command-uuid"

		tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "test"})
		require.NoError(t, err)

		h := createEnrolledHost(t, 1, &tm.ID, true, "ios")

		expectedAppInstalls := []*fleet.VPPApp{}

		for i := 0; i < 3; i++ {
			idx := fmt.Sprint(i)
			vppApp := &fleet.VPPApp{
				Name: "vpp_worker-" + idx, LatestVersion: "1.0.0", VPPAppTeam: fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "depworker-" + idx, Platform: fleet.IOSPlatform}},
				BundleIdentifier: "b" + idx,
			}
			vppAppWithTeam, err := ds.InsertVPPAppWithTeam(ctx, vppApp, &tm.ID, nil)
			require.NoError(t, err)
			expectedAppInstalls = append(expectedAppInstalls, vppAppWithTeam)
		}

		appInstallResponses := make(map[string]installAppResponse, len(expectedAppInstalls))

		for _, appWithTeam := range expectedAppInstalls {
			mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
				stmt := `
INSERT INTO setup_experience_status_results (
	host_uuid,
	name,
	status,
	vpp_app_team_id
) VALUES (?, ?, ?, ?)
 `
				_, err = q.ExecContext(ctx, stmt, h.UUID, appWithTeam.Name, fleet.SetupExperienceStatusPending, appWithTeam.VPPAppTeam.AppTeamID)
				return err
			})
			if len(appInstallResponses) == 0 {
				// first one, simulate a failure. It shouldn't actually
				// return a command UUID here but even if it does we
				// should not wait on it
				appInstallResponses[appWithTeam.AdamID] = installAppResponse{CommandUUID: badCommandUUID, Error: errors.New("test error")}
				continue
			}
			// rest succeed
			appInstallResponses[appWithTeam.AdamID] = installAppResponse{CommandUUID: uuid.NewString(), Error: nil}
		}

		vppInstaller := &mockVPPInstaller{t: t, ds: ds, appInstallResponses: appInstallResponses}

		mdmWorker := &AppleMDM{
			VPPInstaller: vppInstaller,
			Datastore:    ds,
			Log:          slogLog,
			Commander:    apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		err = QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPEnrollmentTask, h.UUID, h.Platform, nil, "", true, false)
		require.NoError(t, err)

		// run the worker, should succeed
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		// ensure the job's not_before allows it to be returned if it were to run
		// again
		time.Sleep(time.Second)

		jobs, err := ds.GetQueuedJobs(ctx, 10, time.Now().UTC().Add(time.Minute)) // look in the future to catch any delayed job
		require.NoError(t, err)
		require.NotEmpty(t, jobs)
		var releaseJob *fleet.Job
		for _, job := range jobs {
			if job.Name == appleMDMJobName {
				// THere should only be one release job
				require.Nil(t, releaseJob)
				releaseJob = job
			}
		}
		// We should have found a release job
		require.NotNil(t, releaseJob)
		// It should be the release task
		require.Contains(t, string(*releaseJob.Args), AppleMDMPostDEPReleaseDeviceTask)

		// And it should contain the command IDs for the installs that didn't error
		expectedAdamIDs := make([]string, 0, len(expectedAppInstalls))
		installedAdamIDs := make([]string, 0, len(vppInstaller.installedApps))
		for _, app := range expectedAppInstalls {
			expectedAdamIDs = append(expectedAdamIDs, app.AdamID)
			if appInstallResponses[app.AdamID].Error != nil {
				// this one failed, so it should not be in the release command
				continue
			}
			require.Contains(t, string(*releaseJob.Args), appInstallResponses[app.AdamID].CommandUUID)
		}
		require.NotContains(t, string(*releaseJob.Args), badCommandUUID)
		for _, installed := range vppInstaller.installedApps {
			installedAdamIDs = append(installedAdamIDs, installed.AdamID)
		}
		require.ElementsMatch(t, expectedAdamIDs, installedAdamIDs)

		results, err := ds.ListSetupExperienceResultsByHostUUID(ctx, h.UUID, tm.ID)
		require.NoError(t, err)
		require.Len(t, results, len(expectedAppInstalls))
		for _, result := range results {
			require.NotNil(t, result.VPPAppAdamID)
			if *result.VPPAppAdamID == expectedAppInstalls[0].AdamID {
				// this is the one we simulated a failure for
				require.Equal(t, fleet.SetupExperienceStatusFailure, result.Status)
				continue
			}
			require.Equal(t, fleet.SetupExperienceStatusRunning, result.Status)
		}

		// Acknowledge the commands - the release job should still re-enqueue itself and await the remaining installs
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO nano_command_results (id, command_uuid, status, result)
						SELECT ?, command_uuid, ?, ? FROM nano_commands`,
				h.UUID, "Acknowledged", `<?xml`)
			return err
		})

		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE jobs SET not_before=? WHERE id=?`, time.Now().Add(-time.Minute), releaseJob.ID)
			return err
		})

		// run the worker, should succeed
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		releaseJob = nil

		jobs, err = ds.GetQueuedJobs(ctx, 10, time.Now().UTC().Add(time.Minute+time.Second)) // look in the future to catch any delayed job

		for _, job := range jobs {
			if job.Name == appleMDMJobName {
				// THere should only be one release job
				require.Nil(t, releaseJob)
				releaseJob = job
			}
		}
		// We should have found a release job
		require.NotNil(t, releaseJob)
		// It should be the release task
		require.Contains(t, string(*releaseJob.Args), AppleMDMPostDEPReleaseDeviceTask)

		// Now update setup_experience_status as if the installs succeeded
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE setup_experience_status_results SET status=? WHERE host_uuid=? AND status <> ?`, fleet.SetupExperienceStatusSuccess, h.UUID, fleet.SetupExperienceStatusFailure)
			return err
		})

		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE jobs SET not_before=? WHERE id=?`, time.Now().Add(-time.Minute), releaseJob.ID)
			return err
		})

		// run the worker, should succeed
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		jobs, err = ds.GetQueuedJobs(ctx, 10, time.Now().UTC().Add(time.Minute+time.Second)) // look in the future to catch any delayed job

		for _, job := range jobs {
			if job.Name == appleMDMJobName {
				assert.Fail(t, "there should be no more release jobs queued")
			}
		}

		require.Contains(t, getEnqueuedCommandTypes(t), "DeviceConfigured")
	})

	t.Run("emits activity on VPP install failure during setup experience", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		vppToken := test.CreateInsertGlobalVPPToken(t, ds)
		defer mysqltest.TruncateTables(t, ds)

		tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "test"})
		require.NoError(t, err)

		h := createEnrolledHost(t, 1, &tm.ID, true, "ios")

		vppApp := &fleet.VPPApp{
			Name: "fail-app", LatestVersion: "1.0.0",
			VPPAppTeam:       fleet.VPPAppTeam{VPPAppID: fleet.VPPAppID{AdamID: "fail-adam-id", Platform: fleet.IOSPlatform}},
			BundleIdentifier: "com.example.fail",
		}
		vppAppWithTeam, err := ds.InsertVPPAppWithTeam(ctx, vppApp, &tm.ID, nil)
		require.NoError(t, err)

		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err = q.ExecContext(ctx, `
INSERT INTO setup_experience_status_results (host_uuid, name, status, vpp_app_team_id)
VALUES (?, ?, ?, ?)`, h.UUID, vppAppWithTeam.Name, fleet.SetupExperienceStatusPending, vppAppWithTeam.VPPAppTeam.AppTeamID)
			return err
		})

		appInstallResponses := map[string]installAppResponse{
			vppAppWithTeam.AdamID: {CommandUUID: "bad-cmd", Error: errors.New("no available licenses")},
		}
		vppInstaller := &mockVPPInstaller{t: t, ds: ds, appInstallResponses: appInstallResponses}

		var capturedActivities []fleet.ActivityDetails
		mdmWorker := &AppleMDM{
			VPPInstaller: vppInstaller,
			Datastore:    ds,
			Log:          slogLog,
			Commander:    apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
			NewActivityFn: func(_ context.Context, _ *fleet.User, activity fleet.ActivityDetails) error {
				capturedActivities = append(capturedActivities, activity)
				return nil
			},
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		err = QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPEnrollmentTask, h.UUID, h.Platform, nil, "", true, false)
		require.NoError(t, err)

		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		// Exactly one activity should have been emitted for the failed VPP install
		require.Len(t, capturedActivities, 1)
		act, ok := capturedActivities[0].(fleet.ActivityInstalledAppStoreApp)
		require.True(t, ok, "expected ActivityInstalledAppStoreApp, got %T", capturedActivities[0])

		assert.Equal(t, h.ID, act.HostID)
		assert.Equal(t, h.DisplayName(), act.HostDisplayName)
		assert.Equal(t, vppAppWithTeam.Name, act.SoftwareTitle)
		assert.Equal(t, vppAppWithTeam.AdamID, act.AppStoreID)
		assert.Equal(t, string(fleet.SoftwareInstallFailed), act.Status)
		assert.Equal(t, h.Platform, act.HostPlatform)
		assert.True(t, act.FromSetupExperience)
		assert.False(t, act.SelfService)
		assert.Equal(t, &fleet.ActivityVPPToken{ID: vppToken.ID, Location: vppToken.Location, CountryCode: vppToken.CountryCode}, act.VPPToken)
	})

	t.Run("installs in-house apps during iOS setup experience", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "test"})
		require.NoError(t, err)
		user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)

		h := createEnrolledHost(t, 1, &tm.ID, true, "ios")

		iosAppID, iosTitleID, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
			TeamID:           &tm.ID,
			UserID:           user1.ID,
			Title:            "Acme",
			Filename:         "acme.ipa",
			BundleIdentifier: "com.acme.app",
			StorageID:        "acme-storage",
			Platform:         "ios",
			Extension:        "ipa",
			Version:          "1.0",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
		})
		require.NoError(t, err)

		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err = q.ExecContext(ctx, `
INSERT INTO setup_experience_status_results (host_uuid, name, status, in_house_app_id)
VALUES (?, ?, ?, ?)`, h.UUID, "Acme", fleet.SetupExperienceStatusPending, iosAppID)
			return err
		})

		installer := &mockInHouseAppInstaller{cmdUUID: "inhouse-cmd-1"}
		var capturedActivities []fleet.ActivityDetails
		mdmWorker := &AppleMDM{
			InHouseAppInstaller: installer,
			Datastore:           ds,
			Log:                 slogLog,
			Commander:           apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
			NewActivityFn: func(_ context.Context, _ *fleet.User, activity fleet.ActivityDetails) error {
				capturedActivities = append(capturedActivities, activity)
				return nil
			},
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		err = QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPEnrollmentTask, h.UUID, h.Platform, &tm.ID, "", true, false)
		require.NoError(t, err)
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		require.Equal(t, []mockInHouseInstall{{hostID: h.ID, inHouseAppID: iosAppID, softwareTitleID: iosTitleID}}, installer.installs)

		// the item is running and carries the MDM command UUID so the release
		// job waits for it
		results, err := ds.ListSetupExperienceResultsByHostUUID(ctx, h.UUID, tm.ID)
		require.NoError(t, err)
		require.Len(t, results, 1)
		require.Equal(t, fleet.SetupExperienceStatusRunning, results[0].Status)
		require.NotNil(t, results[0].NanoCommandUUID)
		require.Equal(t, "inhouse-cmd-1", *results[0].NanoCommandUUID)
		require.Empty(t, capturedActivities)

		jobs, err := ds.GetQueuedJobs(ctx, 10, time.Now().UTC().Add(time.Minute))
		require.NoError(t, err)
		require.Len(t, jobs, 1)
		require.Contains(t, string(*jobs[0].Args), AppleMDMPostDEPReleaseDeviceTask)
		require.Contains(t, string(*jobs[0].Args), "inhouse-cmd-1")
	})

	t.Run("fails the in-house item on pre-flight error without blocking release", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "test"})
		require.NoError(t, err)
		user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)

		h := createEnrolledHost(t, 1, &tm.ID, true, "ios")

		iosAppID, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
			TeamID:           &tm.ID,
			UserID:           user1.ID,
			Title:            "Acme",
			Filename:         "acme.ipa",
			BundleIdentifier: "com.acme.app",
			StorageID:        "acme-storage",
			Platform:         "ios",
			Extension:        "ipa",
			Version:          "1.0",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
		})
		require.NoError(t, err)

		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err = q.ExecContext(ctx, `
INSERT INTO setup_experience_status_results (host_uuid, name, status, in_house_app_id)
VALUES (?, ?, ?, ?)`, h.UUID, "Acme", fleet.SetupExperienceStatusPending, iosAppID)
			return err
		})

		// the pre-flight failure path records the failed install and its
		// activity in the service layer, so the worker must fail the item
		// without emitting a second activity
		installer := &mockInHouseAppInstaller{err: &fleet.PreflightInstallFailedError{Reason: "Couldn't resolve $FLEET_VAR_HOST_END_USER_IDP_USERNAME"}}
		var capturedActivities []fleet.ActivityDetails
		mdmWorker := &AppleMDM{
			InHouseAppInstaller: installer,
			Datastore:           ds,
			Log:                 slogLog,
			Commander:           apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
			NewActivityFn: func(_ context.Context, _ *fleet.User, activity fleet.ActivityDetails) error {
				capturedActivities = append(capturedActivities, activity)
				return nil
			},
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		err = QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPEnrollmentTask, h.UUID, h.Platform, &tm.ID, "", true, false)
		require.NoError(t, err)
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		// the item reached a terminal state with the user-facing reason, so
		// the release job is not gated on a command that will never arrive
		results, err := ds.ListSetupExperienceResultsByHostUUID(ctx, h.UUID, tm.ID)
		require.NoError(t, err)
		require.Len(t, results, 1)
		require.Equal(t, fleet.SetupExperienceStatusFailure, results[0].Status)
		require.NotNil(t, results[0].Error)
		require.Contains(t, *results[0].Error, "Couldn't resolve")
		require.Nil(t, results[0].NanoCommandUUID)
		require.Empty(t, capturedActivities)
	})

	t.Run("emits an activity when the in-house enqueue fails outside pre-flight", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		tm, err := ds.NewTeam(ctx, &fleet.Team{Name: "test"})
		require.NoError(t, err)
		user1 := test.NewUser(t, ds, "Alice", "alice@example.com", true)

		h := createEnrolledHost(t, 1, &tm.ID, true, "ios")

		iosAppID, _, err := ds.MatchOrCreateSoftwareInstaller(ctx, &fleet.UploadSoftwareInstallerPayload{
			TeamID:           &tm.ID,
			UserID:           user1.ID,
			Title:            "Acme",
			Filename:         "acme.ipa",
			BundleIdentifier: "com.acme.app",
			StorageID:        "acme-storage",
			Platform:         "ios",
			Extension:        "ipa",
			Version:          "1.0",
			ValidatedLabels:  &fleet.LabelIdentsWithScope{},
		})
		require.NoError(t, err)

		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err = q.ExecContext(ctx, `
INSERT INTO setup_experience_status_results (host_uuid, name, status, in_house_app_id)
VALUES (?, ?, ?, ?)`, h.UUID, "Acme", fleet.SetupExperienceStatusPending, iosAppID)
			return err
		})

		// a non-preflight error was not recorded by the service layer, so the
		// worker must emit the failed-install activity itself
		installer := &mockInHouseAppInstaller{err: errors.New("insert in-house app install: boom")}
		var capturedActivities []fleet.ActivityDetails
		mdmWorker := &AppleMDM{
			InHouseAppInstaller: installer,
			Datastore:           ds,
			Log:                 slogLog,
			Commander:           apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
			NewActivityFn: func(_ context.Context, _ *fleet.User, activity fleet.ActivityDetails) error {
				capturedActivities = append(capturedActivities, activity)
				return nil
			},
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		err = QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPEnrollmentTask, h.UUID, h.Platform, &tm.ID, "", true, false)
		require.NoError(t, err)
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		results, err := ds.ListSetupExperienceResultsByHostUUID(ctx, h.UUID, tm.ID)
		require.NoError(t, err)
		require.Len(t, results, 1)
		require.Equal(t, fleet.SetupExperienceStatusFailure, results[0].Status)

		require.Len(t, capturedActivities, 1)
		act, ok := capturedActivities[0].(fleet.ActivityTypeInstalledSoftware)
		require.True(t, ok, "expected ActivityTypeInstalledSoftware, got %T", capturedActivities[0])
		assert.Equal(t, h.ID, act.HostID)
		assert.Equal(t, "Acme", act.SoftwareTitle)
		assert.Equal(t, string(fleet.SoftwareInstallFailed), act.Status)
		assert.True(t, act.FromSetupExperience)
	})

	t.Run("treats NotNow status as a finished command status that does not block device release", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledHost(t, 1, nil, true, "darwin")

		mdmWorker := &AppleMDM{
			Datastore: ds,
			Log:       slogLog,
			Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		err := QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPEnrollmentTask, h.UUID, "darwin", nil, "", true, false)
		require.NoError(t, err)

		// run the worker, should succeed and enqueue the release job
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		// ensure the job's not_before allows it to be returned if it were to run again
		time.Sleep(time.Second)

		require.ElementsMatch(t, []string{"InstallEnterpriseApplication"}, getEnqueuedCommandTypes(t))

		// get the release job
		jobs, err := ds.GetQueuedJobs(ctx, 1, time.Now().UTC().Add(time.Minute))
		require.NoError(t, err)
		require.Len(t, jobs, 1)

		releaseJob := jobs[0]
		require.Equal(t, fleet.JobStateQueued, releaseJob.State)
		require.Equal(t, appleMDMJobName, releaseJob.Name)
		require.Contains(t, string(*releaseJob.Args), AppleMDMPostDEPReleaseDeviceTask)

		// record a "NotNow" result for the command - this should be treated as completed
		// and should not block device release
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `INSERT INTO nano_command_results (id, command_uuid, status, result)
				SELECT ?, command_uuid, ?, ? FROM nano_commands`,
				h.UUID, "NotNow", `<?xml`)
			return err
		})

		// update the job to make it available to run immediately
		releaseJob.NotBefore = time.Now().UTC().Add(-time.Minute)
		_, err = ds.UpdateJob(ctx, releaseJob.ID, releaseJob)
		require.NoError(t, err)

		// run the worker - should release the device immediately since NotNow is treated as completed
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		// the device should be released (DeviceConfigured command enqueued)
		require.ElementsMatch(t, []string{"InstallEnterpriseApplication", "DeviceConfigured"}, getEnqueuedCommandTypes(t))

		// job queue should be empty - no re-enqueue because NotNow is a final state
		jobs, err = ds.GetQueuedJobs(ctx, 1, time.Now().UTC().Add(time.Minute))
		require.NoError(t, err)
		require.Len(t, jobs, 0)
	})

	t.Run("installs profiles on post dep enrollment", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		profile1 := []byte("profile1")
		profile2 := []byte("profile2")
		profile3 := []byte("profile3")

		_, err := ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
			Mobileconfig: profile1,
			Identifier:   "profile1",
			Name:         "Profile 1",
		}, nil)
		require.NoError(t, err)

		_, err = ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
			Mobileconfig: profile2,
			Identifier:   "profile2",
			Name:         "Profile 2",
		}, nil)
		require.NoError(t, err)

		_, err = ds.NewMDMAppleConfigProfile(ctx, fleet.MDMAppleConfigProfile{
			Mobileconfig: profile3,
			Identifier:   "profile3",
			Name:         "Profile 3",
		}, nil)
		require.NoError(t, err)

		h := createEnrolledHost(t, 1, nil, true, "darwin")

		mdmWorker := &AppleMDM{
			Datastore: ds,
			Log:       slogLog,
			Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		err = QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPEnrollmentTask, h.UUID, "darwin", nil, "", true, false)
		require.NoError(t, err)

		// run the worker, should send install profiles commands, and a ddm request
		err = w.ProcessJobs(ctx)
		require.NoError(t, err)

		// ensure the job's not_before allows it to be returned if it were to run
		// again
		time.Sleep(time.Second)

		// check all commands that were enqueued
		require.ElementsMatch(t, []string{"InstallProfile", "DeclarativeManagement", "InstallProfile", "InstallProfile", "InstallEnterpriseApplication"}, getEnqueuedCommandTypes(t))
	})

	t.Run("sendManagedAccounts with SSO and admin account", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledHost(t, 1, nil, true, "darwin")

		mdmWorker := &AppleMDM{
			Datastore: ds,
			Log:       slogLog,
			Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
		}

		ssoAccount := &fleet.MDMIdPAccount{
			UUID:     uuid.New().String(),
			Username: "sso_user",
			Fullname: "SSO User",
			Email:    "sso@example.com",
		}

		adminAccount := &apple_mdm.AdminAccountConfig{
			ShortName:    "_fleetadmin",
			FullName:     "Fleet Admin",
			PasswordHash: []byte("PASSWORD_HASH_PLACEHOLDER"),
			Hidden:       true,
		}

		args := &appleMDMArgs{
			HostUUID: h.UUID,
			Platform: "darwin",
		}

		cmdUUID := uuid.New().String()
		err := mdmWorker.sendManagedAccounts(ctx, args, ssoAccount, adminAccount, true, cmdUUID)
		require.NoError(t, err)

		// Read the enqueued command XML from nano_commands
		var rawCommand string
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &rawCommand,
				"SELECT command FROM nano_commands WHERE command_uuid = ?", cmdUUID)
		})

		// Verify the command contains SSO account fields
		assert.Contains(t, rawCommand, "<key>PrimaryAccountFullName</key>")
		assert.Contains(t, rawCommand, "<string>SSO User</string>")
		assert.Contains(t, rawCommand, "<key>PrimaryAccountUserName</key>")
		assert.Contains(t, rawCommand, "<string>sso_user</string>")
		assert.Contains(t, rawCommand, "<key>LockPrimaryAccountInfo</key>")
		assert.Contains(t, rawCommand, "<true />")

		// Verify the command contains admin account fields with correct Apple plist structure
		assert.Contains(t, rawCommand, "<key>AutoSetupAdminAccounts</key>")
		assert.Contains(t, rawCommand, "<array>")
		assert.Contains(t, rawCommand, "<string>_fleetadmin</string>")
		assert.Contains(t, rawCommand, "<string>Fleet Admin</string>")
		assert.Contains(t, rawCommand, fmt.Sprintf("<data>%s</data>", base64.StdEncoding.EncodeToString([]byte("PASSWORD_HASH_PLACEHOLDER"))))

		// Verify the command structure
		assert.Contains(t, rawCommand, "<string>AccountConfiguration</string>")
		assert.Contains(t, rawCommand, fmt.Sprintf("<string>%s</string>", cmdUUID))
	})

	t.Run("sendManagedAccounts with SSO only", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledHost(t, 1, nil, true, "darwin")

		mdmWorker := &AppleMDM{
			Datastore: ds,
			Log:       slogLog,
			Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
		}

		ssoAccount := &fleet.MDMIdPAccount{
			UUID:     uuid.New().String(),
			Username: "sso_user",
			Fullname: "SSO User",
			Email:    "sso@example.com",
		}

		args := &appleMDMArgs{
			HostUUID: h.UUID,
			Platform: "darwin",
		}

		cmdUUID := uuid.New().String()
		err := mdmWorker.sendManagedAccounts(ctx, args, ssoAccount, nil, false, cmdUUID)
		require.NoError(t, err)

		var rawCommand string
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &rawCommand,
				"SELECT command FROM nano_commands WHERE command_uuid = ?", cmdUUID)
		})

		// SSO fields present
		assert.Contains(t, rawCommand, "<key>PrimaryAccountFullName</key>")
		assert.Contains(t, rawCommand, "<string>SSO User</string>")
		assert.Contains(t, rawCommand, "<key>PrimaryAccountUserName</key>")
		assert.Contains(t, rawCommand, "<string>sso_user</string>")
		assert.Contains(t, rawCommand, "<key>LockPrimaryAccountInfo</key>")
		assert.Contains(t, rawCommand, "<false />")

		// Admin fields NOT present
		assert.NotContains(t, rawCommand, "<key>AutoSetupAdminAccounts</key>")
		assert.NotContains(t, rawCommand, "_fleetadmin")
	})

	t.Run("sendManagedAccounts with admin only", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledHost(t, 1, nil, true, "darwin")

		mdmWorker := &AppleMDM{
			Datastore: ds,
			Log:       slogLog,
			Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
		}

		adminAccount := &apple_mdm.AdminAccountConfig{
			ShortName:    "_fleetadmin",
			FullName:     "Fleet Admin",
			PasswordHash: []byte("PASSWORD_HASH_PLACEHOLDER"),
			Hidden:       true,
		}

		args := &appleMDMArgs{
			HostUUID: h.UUID,
			Platform: "darwin",
		}

		cmdUUID := uuid.New().String()
		err := mdmWorker.sendManagedAccounts(ctx, args, nil, adminAccount, false, cmdUUID)
		require.NoError(t, err)

		var rawCommand string
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &rawCommand,
				"SELECT command FROM nano_commands WHERE command_uuid = ?", cmdUUID)
		})

		// Admin fields present with correct Apple plist structure
		assert.Contains(t, rawCommand, "<key>AutoSetupAdminAccounts</key>")
		assert.Contains(t, rawCommand, "<array>")
		assert.Contains(t, rawCommand, "<string>_fleetadmin</string>")
		assert.Contains(t, rawCommand, "<string>Fleet Admin</string>")
		assert.Contains(t, rawCommand, fmt.Sprintf("<data>%s</data>", base64.StdEncoding.EncodeToString([]byte("PASSWORD_HASH_PLACEHOLDER"))))

		// SSO fields NOT present
		assert.NotContains(t, rawCommand, "<key>PrimaryAccountFullName</key>")
		assert.NotContains(t, rawCommand, "<key>PrimaryAccountUserName</key>")
		assert.NotContains(t, rawCommand, "<key>LockPrimaryAccountInfo</key>")
	})

	t.Run("does not send AccountConfiguration during AB migration", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		appCfg, err := ds.AppConfig(ctx)
		require.NoError(t, err)
		originalAppCfg := *appCfg
		appCfg.MDM.MacOSSetup.EnableManagedLocalAccount = optjson.SetBool(true)
		require.NoError(t, ds.SaveAppConfig(ctx, appCfg))
		defer func() {
			require.NoError(t, ds.SaveAppConfig(ctx, &originalAppCfg))
		}()

		h := createEnrolledHost(t, 1, nil, true, "darwin")

		mdmWorker := &AppleMDM{
			Datastore: ds,
			Log:       slogLog,
			Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
		}
		w := NewWorker(ds, slogLog)
		w.Register(mdmWorker)

		args := appleMDMArgs{
			HostUUID:         h.UUID,
			Platform:         "darwin",
			FromMDMMigration: true,
		}

		ctx := t.Context()

		ctx = license.NewContext(ctx, &fleet.LicenseInfo{
			Tier: fleet.TierPremium,
		})
		require.NoError(t, mdmWorker.runPostDEPEnrollment(ctx, args))

		// confirm that AccountConfiguration command was not enqueued
		require.ElementsMatch(t, []string{"InstallEnterpriseApplication"}, getEnqueuedCommandTypes(t))
	})

	// A retry would queue every command again, and AccountConfiguration with a new
	// password replacing the escrowed one.
	t.Run("a failed push doesn't fail the job", func(t *testing.T) {
		pushers := map[string]func(hostUUID string) mockPusher{
			"per device": func(hostUUID string) mockPusher {
				return mockPusher{response: &nanomdm_push.Response{Id: hostUUID, Err: errors.New("BadDeviceToken")}}
			},
			"not per device": func(string) mockPusher {
				return mockPusher{err: errors.New("push certificate expired")}
			},
		}
		for name, newPusher := range pushers {
			t.Run(name, func(t *testing.T) {
				mysqltest.SetTestABMAssets(t, ds, testOrgName)
				defer mysqltest.TruncateTables(t, ds)
				setTestMacOSSetup(t, ds, nil, func(s *fleet.MacOSSetup) {
					s.EnableManagedLocalAccount = optjson.SetBool(true)
				})

				h := createEnrolledHost(t, 1, nil, true, "darwin")
				require.NoError(t, ds.InsertMDMAppleBootstrapPackage(ctx, &fleet.MDMAppleBootstrapPackage{
					Name:   "custom-bootstrap",
					TeamID: 0, // no-team
					Bytes:  []byte("test"),
					Sha256: []byte("test"),
					Token:  "token",
				}, nil))

				mdmWorker := &AppleMDM{
					Datastore: ds,
					Log:       slogLog,
					Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, newPusher(h.UUID)),
				}
				w := NewWorker(ds, slogLog)
				w.Register(mdmWorker)

				ctx := license.NewContext(t.Context(), &fleet.LicenseInfo{Tier: fleet.TierPremium})
				require.NoError(t, QueueAppleMDMJob(ctx, ds, slogLog, AppleMDMPostDEPEnrollmentTask, h.UUID, "darwin", nil, "", false, false))
				require.NoError(t, w.ProcessJobs(ctx))

				jobs, err := ds.GetQueuedJobs(ctx, 1, time.Now().UTC().Add(time.Minute))
				require.NoError(t, err)
				require.Empty(t, jobs, "the job should not be queued for a retry")

				require.ElementsMatch(t, []string{"InstallEnterpriseApplication", "InstallEnterpriseApplication", "AccountConfiguration"},
					getEnqueuedCommandTypes(t))

				ms, err := ds.GetHostMDMMacOSSetup(ctx, h.ID)
				require.NoError(t, err)
				require.Equal(t, "custom-bootstrap", ms.BootstrapPackageName)

				var accountCmdUUID, escrowedCmdUUID string
				mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
					if err := sqlx.GetContext(ctx, q, &accountCmdUUID,
						"SELECT command_uuid FROM nano_commands WHERE request_type = 'AccountConfiguration'"); err != nil {
						return err
					}
					return sqlx.GetContext(ctx, q, &escrowedCmdUUID,
						"SELECT command_uuid FROM host_managed_local_account_passwords WHERE host_uuid = ?", h.UUID)
				})
				require.Equal(t, accountCmdUUID, escrowedCmdUUID, "the escrowed password should be the queued command's")
			})
		}
	})
}

func TestGetSignedURL(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	meta := &fleet.MDMAppleBootstrapPackage{
		Sha256: []byte{1, 2, 3},
	}

	var data []byte
	buf := bytes.NewBuffer(data)
	logger := slog.New(slog.NewTextHandler(buf, nil))
	a := &AppleMDM{Log: logger}

	// S3 not configured
	assert.Empty(t, a.getSignedURL(ctx, meta))
	assert.Empty(t, buf.String())

	// Signer not configured
	mockStore := &mock.MDMBootstrapPackageStore{}
	a.BootstrapPackageStore = mockStore
	mockStore.SignFunc = func(ctx context.Context, fileID string, expiresIn time.Duration) (string, error) {
		return "bozo", fleet.ErrNotConfigured
	}
	assert.Empty(t, a.getSignedURL(ctx, meta))
	assert.Empty(t, buf.String())

	// Test happy path
	mockStore.SignFunc = func(ctx context.Context, fileID string, expiresIn time.Duration) (string, error) {
		return "signed", nil
	}
	mockStore.ExistsFunc = func(ctx context.Context, packageID string) (bool, error) {
		assert.Equal(t, "010203", packageID)
		return true, nil
	}
	assert.Equal(t, "signed", a.getSignedURL(ctx, meta))
	assert.Empty(t, buf.String())
	assert.True(t, mockStore.SignFuncInvoked)
	assert.True(t, mockStore.ExistsFuncInvoked)
	mockStore.SignFuncInvoked = false
	mockStore.ExistsFuncInvoked = false

	// Test error -- sign failed
	mockStore.SignFunc = func(ctx context.Context, fileID string, expiresIn time.Duration) (string, error) {
		return "", errors.New("test error")
	}
	assert.Empty(t, a.getSignedURL(ctx, meta))
	assert.Contains(t, buf.String(), "test error")
	assert.True(t, mockStore.SignFuncInvoked)
	assert.False(t, mockStore.ExistsFuncInvoked)
}

func createEnrolledAppleHost(t *testing.T, ds *mysql.Datastore, i int, teamID *uint, depAssignedToFleet bool, platform string) *fleet.Host {
	ctx := t.Context()
	// create the host
	h, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       fmt.Sprintf("test-host%d-name", i),
		OsqueryHostID:  new(fmt.Sprintf("osquery-%d", i)),
		NodeKey:        new(fmt.Sprintf("nodekey-%d", i)),
		UUID:           uuid.New().String(),
		Platform:       platform,
		HardwareSerial: fmt.Sprintf("serial-%d", i),
		TeamID:         teamID,
	})
	require.NoError(t, err)

	// create the nano_device and enrollment
	var abmTokenID uint
	mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `INSERT INTO nano_devices (id, serial_number, authenticate) VALUES (?, ?, ?)`, h.UUID, h.HardwareSerial, "test")
		if err != nil {
			return err
		}
		_, err = q.ExecContext(ctx, `INSERT INTO nano_enrollments (id, device_id, type, topic, push_magic, token_hex)
			VALUES (?, ?, ?, ?, ?, ?)`, h.UUID, h.UUID, "device", "topic", "push_magic", "token_hex")
		if err != nil {
			return err
		}

		encTok := uuid.NewString()
		abmToken, err := ds.InsertABMToken(ctx, &fleet.ABMToken{
			OrganizationName: fmt.Sprintf("unused-%d", i),
			EncryptedToken:   []byte(encTok),
			RenewAt:          time.Now().Add(30 * 24 * time.Hour), // 30 days from now
		})
		abmTokenID = abmToken.ID

		return err
	})
	if depAssignedToFleet {
		err := ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*h}, abmTokenID, make(map[uint]time.Time))
		require.NoError(t, err)
	}
	err = ds.SetOrUpdateMDMData(ctx, h.ID, false, true, "http://example.com", depAssignedToFleet, fleet.WellKnownMDMFleet, "", fleet.PersonalEnrollmentTypeNone)
	require.NoError(t, err)
	return h
}

func getEnqueuedAppleCommandTypes(t *testing.T, ds *mysql.Datastore) []string {
	ctx := t.Context()
	var commands []string
	mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.SelectContext(ctx, q, &commands, "SELECT request_type FROM nano_commands")
	})
	return commands
}

// setTestMacOSSetup applies fn to the macOS setup of the team (or no team),
// restoring the app config when the test ends. Teams are removed by
// TruncateTables, so they don't need restoring.
func setTestMacOSSetup(t *testing.T, ds *mysql.Datastore, teamID *uint, fn func(*fleet.MacOSSetup)) {
	ctx := t.Context()
	if teamID != nil {
		tm, err := ds.TeamWithExtras(ctx, *teamID)
		require.NoError(t, err)
		fn(&tm.Config.MDM.MacOSSetup)
		_, err = ds.SaveTeam(ctx, tm)
		require.NoError(t, err)
		return
	}

	ac, err := ds.AppConfig(ctx)
	require.NoError(t, err)
	orig := ac.MDM.MacOSSetup
	fn(&ac.MDM.MacOSSetup)
	require.NoError(t, ds.SaveAppConfig(ctx, ac))
	t.Cleanup(func() {
		ac, err := ds.AppConfig(context.Background())
		require.NoError(t, err)
		ac.MDM.MacOSSetup = orig
		require.NoError(t, ds.SaveAppConfig(context.Background(), ac))
	})
}

func insertTestBootstrapPackage(t *testing.T, ds *mysql.Datastore, name string, teamID uint) {
	require.NoError(t, ds.InsertMDMAppleBootstrapPackage(t.Context(), &fleet.MDMAppleBootstrapPackage{
		Name:   name,
		TeamID: teamID,
		Bytes:  []byte("test"),
		Sha256: []byte("test"),
		Token:  "token",
	}, nil))
}

func runTestAppleMDMJob(ctx context.Context, t *testing.T, ds *mysql.Datastore, task AppleMDMTask, h *fleet.Host, platform string, teamID *uint, fromMDMMigration bool) {
	mdmStorage, err := ds.NewMDMAppleMDMStorage()
	require.NoError(t, err)
	log := slog.New(slog.DiscardHandler)
	w := NewWorker(ds, log)
	w.Register(&AppleMDM{
		Datastore: ds,
		Log:       log,
		Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
	})
	require.NoError(t, QueueAppleMDMJob(ctx, ds, log, task, h.UUID, platform, teamID, "", false, fromMDMMigration))
	require.NoError(t, w.ProcessJobs(ctx))
}

func TestAppleMDMBootstrapPackageManualEnrollment(t *testing.T) {
	ds := mysqltest.CreateMySQLDS(t)
	mysqltest.TruncateTables(t, ds)
	const testOrgName = "fleet-test"
	premiumCtx := license.NewContext(t.Context(), &fleet.LicenseInfo{Tier: fleet.TierPremium})

	enable := func(t *testing.T, teamID *uint, manualAgentInstall bool) {
		setTestMacOSSetup(t, ds, teamID, func(s *fleet.MacOSSetup) {
			s.MacOSEnableBootstrapPackageDuringManualEnrollment = true
			s.ManualAgentInstall = optjson.SetBool(manualAgentInstall)
		})
	}

	requireBootstrapPending := func(t *testing.T, h *fleet.Host, name string) {
		ms, err := ds.GetHostMDMMacOSSetup(t.Context(), h.ID)
		require.NoError(t, err)
		require.Equal(t, name, ms.BootstrapPackageName)
		require.Equal(t, fleet.MDMBootstrapPackagePending, ms.BootstrapPackageStatus)
	}

	requireNoBootstrap := func(t *testing.T, h *fleet.Host) {
		_, err := ds.GetHostMDMMacOSSetup(t.Context(), h.ID)
		require.True(t, fleet.IsNotFound(err))
	}

	t.Run("installs fleetd and bootstrap package when enabled", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledAppleHost(t, ds, 1, nil, false, "darwin")
		insertTestBootstrapPackage(t, ds, "manual-bootstrap", 0)
		enable(t, nil, false)

		runTestAppleMDMJob(premiumCtx, t, ds, AppleMDMPostManualEnrollmentTask, h, "darwin", nil, false)

		require.ElementsMatch(t, []string{"InstallEnterpriseApplication", "InstallEnterpriseApplication"}, getEnqueuedAppleCommandTypes(t, ds))
		requireBootstrapPending(t, h, "manual-bootstrap")
	})

	t.Run("installs fleetd and bootstrap package of a team when enabled", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		tm, err := ds.NewTeam(t.Context(), &fleet.Team{Name: "test"})
		require.NoError(t, err)
		h := createEnrolledAppleHost(t, ds, 1, &tm.ID, false, "darwin")
		insertTestBootstrapPackage(t, ds, "manual-team-bootstrap", tm.ID)
		enable(t, &tm.ID, false)

		runTestAppleMDMJob(premiumCtx, t, ds, AppleMDMPostManualEnrollmentTask, h, "darwin", &tm.ID, false)

		require.ElementsMatch(t, []string{"InstallEnterpriseApplication", "InstallEnterpriseApplication"}, getEnqueuedAppleCommandTypes(t, ds))
		requireBootstrapPending(t, h, "manual-team-bootstrap")
	})

	t.Run("skips fleetd when manual agent install is enabled", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledAppleHost(t, ds, 1, nil, false, "darwin")
		insertTestBootstrapPackage(t, ds, "manual-bootstrap", 0)
		enable(t, nil, true)

		runTestAppleMDMJob(premiumCtx, t, ds, AppleMDMPostManualEnrollmentTask, h, "darwin", nil, false)

		// only the bootstrap package, which has an embedded manifest
		require.ElementsMatch(t, []string{"InstallEnterpriseApplication"}, getEnqueuedAppleCommandTypes(t, ds))
		requireBootstrapPending(t, h, "manual-bootstrap")
	})

	t.Run("installs only fleetd when enabled without a bootstrap package", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledAppleHost(t, ds, 1, nil, false, "darwin")
		enable(t, nil, false)

		runTestAppleMDMJob(premiumCtx, t, ds, AppleMDMPostManualEnrollmentTask, h, "darwin", nil, false)

		require.ElementsMatch(t, []string{"InstallEnterpriseApplication"}, getEnqueuedAppleCommandTypes(t, ds))
		requireNoBootstrap(t, h)
	})

	t.Run("installs nothing with manual agent install and no bootstrap package", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledAppleHost(t, ds, 1, nil, false, "darwin")
		enable(t, nil, true)

		runTestAppleMDMJob(premiumCtx, t, ds, AppleMDMPostManualEnrollmentTask, h, "darwin", nil, false)

		require.Empty(t, getEnqueuedAppleCommandTypes(t, ds))
		requireNoBootstrap(t, h)
	})

	t.Run("does not install bootstrap package when disabled", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledAppleHost(t, ds, 1, nil, false, "darwin")
		insertTestBootstrapPackage(t, ds, "manual-bootstrap", 0)

		runTestAppleMDMJob(premiumCtx, t, ds, AppleMDMPostManualEnrollmentTask, h, "darwin", nil, false)

		require.ElementsMatch(t, []string{"InstallEnterpriseApplication"}, getEnqueuedAppleCommandTypes(t, ds))
		requireNoBootstrap(t, h)
	})

	t.Run("does not install bootstrap package without a premium license", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledAppleHost(t, ds, 1, nil, false, "darwin")
		insertTestBootstrapPackage(t, ds, "manual-bootstrap", 0)
		enable(t, nil, false)

		runTestAppleMDMJob(t.Context(), t, ds, AppleMDMPostManualEnrollmentTask, h, "darwin", nil, false)

		require.ElementsMatch(t, []string{"InstallEnterpriseApplication"}, getEnqueuedAppleCommandTypes(t, ds))
		requireNoBootstrap(t, h)
	})

	t.Run("installs fleetd with manual agent install when the bootstrap package is disabled for manual enrollments", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledAppleHost(t, ds, 1, nil, false, "darwin")
		insertTestBootstrapPackage(t, ds, "manual-bootstrap", 0)
		// manual agent install only used for automatic enrollments
		setTestMacOSSetup(t, ds, nil, func(s *fleet.MacOSSetup) { s.ManualAgentInstall = optjson.SetBool(true) })

		runTestAppleMDMJob(premiumCtx, t, ds, AppleMDMPostManualEnrollmentTask, h, "darwin", nil, false)

		require.ElementsMatch(t, []string{"InstallEnterpriseApplication"}, getEnqueuedAppleCommandTypes(t, ds))
		requireNoBootstrap(t, h)
	})

	t.Run("installs fleetd with manual agent install without a premium license", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledAppleHost(t, ds, 1, nil, false, "darwin")
		insertTestBootstrapPackage(t, ds, "manual-bootstrap", 0)
		enable(t, nil, true)

		runTestAppleMDMJob(t.Context(), t, ds, AppleMDMPostManualEnrollmentTask, h, "darwin", nil, false)

		require.ElementsMatch(t, []string{"InstallEnterpriseApplication"}, getEnqueuedAppleCommandTypes(t, ds))
		requireNoBootstrap(t, h)
	})

	t.Run("installs fleetd when the bootstrap package fails", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledAppleHost(t, ds, 1, nil, false, "darwin")
		insertTestBootstrapPackage(t, ds, "manual-bootstrap", 0)
		enable(t, nil, false)
		// an unparseable server URL makes the bootstrap package fail before its command is queued
		setTestAppleServerURL(t, ds, "http://%zz")

		runTestAppleMDMJob(premiumCtx, t, ds, AppleMDMPostManualEnrollmentTask, h, "darwin", nil, false)

		// fleetd was still sent, and the job is queued to retry the bootstrap package
		require.ElementsMatch(t, []string{"InstallEnterpriseApplication"}, getEnqueuedAppleCommandTypes(t, ds))
		requireNoBootstrap(t, h)
		jobs, err := ds.GetQueuedJobs(t.Context(), 1, time.Now().UTC().Add(time.Minute))
		require.NoError(t, err)
		require.Len(t, jobs, 1)
		require.Contains(t, jobs[0].Error, "installing bootstrap package")
		require.Equal(t, 1, jobs[0].Retries)
	})

	for _, platform := range []string{"ios", "ipados"} {
		t.Run("does not install bootstrap package on "+platform, func(t *testing.T) {
			mysqltest.SetTestABMAssets(t, ds, testOrgName)
			defer mysqltest.TruncateTables(t, ds)

			h := createEnrolledAppleHost(t, ds, 1, nil, false, platform)
			insertTestBootstrapPackage(t, ds, "manual-bootstrap", 0)
			enable(t, nil, false)

			runTestAppleMDMJob(premiumCtx, t, ds, AppleMDMPostManualEnrollmentTask, h, platform, nil, false)

			require.Empty(t, getEnqueuedAppleCommandTypes(t, ds))
			requireNoBootstrap(t, h)
		})
	}
}

func setTestAppleServerURL(t *testing.T, ds *mysql.Datastore, url string) {
	ac, err := ds.AppConfig(t.Context())
	require.NoError(t, err)
	orig := ac.MDM.AppleServerURL
	ac.MDM.AppleServerURL = url
	require.NoError(t, ds.SaveAppConfig(t.Context(), ac))
	t.Cleanup(func() {
		ac, err := ds.AppConfig(context.Background())
		require.NoError(t, err)
		ac.MDM.AppleServerURL = orig
		require.NoError(t, ds.SaveAppConfig(context.Background(), ac))
	})
}

func TestAppleMDMBootstrapPackageDuringMigration(t *testing.T) {
	ds := mysqltest.CreateMySQLDS(t)
	mysqltest.TruncateTables(t, ds)
	const testOrgName = "fleet-test"
	// the setting only applies with a premium license, unlike the env var
	premiumCtx := license.NewContext(t.Context(), &fleet.LicenseInfo{Tier: fleet.TierPremium})

	requireSkipped := func(t *testing.T, h *fleet.Host) {
		// the post-DEP release device job is not queued anymore
		jobs, err := ds.GetQueuedJobs(t.Context(), 1, time.Now().UTC().Add(time.Minute))
		require.NoError(t, err)
		require.Empty(t, jobs)
		// only the fleetd install is enqueued
		require.ElementsMatch(t, []string{"InstallEnterpriseApplication"}, getEnqueuedAppleCommandTypes(t, ds))
		_, err = ds.GetHostMDMMacOSSetup(t.Context(), h.ID)
		require.True(t, fleet.IsNotFound(err))
	}

	t.Run("skips bootstrap package during migration by default", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledAppleHost(t, ds, 1, nil, true, "darwin")
		insertTestBootstrapPackage(t, ds, "custom-bootstrap", 0)

		runTestAppleMDMJob(t.Context(), t, ds, AppleMDMPostDEPEnrollmentTask, h, "darwin", nil, true)

		requireSkipped(t, h)
	})

	t.Run("skips bootstrap package of a team during migration by default", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		tm, err := ds.NewTeam(t.Context(), &fleet.Team{Name: "test"})
		require.NoError(t, err)
		h := createEnrolledAppleHost(t, ds, 1, &tm.ID, true, "darwin")
		insertTestBootstrapPackage(t, ds, "custom-team-bootstrap", tm.ID)

		runTestAppleMDMJob(t.Context(), t, ds, AppleMDMPostDEPEnrollmentTask, h, "darwin", &tm.ID, true)

		requireSkipped(t, h)
	})

	t.Run("installs bootstrap package during migration when enabled in config", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledAppleHost(t, ds, 1, nil, true, "darwin")
		insertTestBootstrapPackage(t, ds, "custom-bootstrap", 0)
		setTestMacOSSetup(t, ds, nil, func(s *fleet.MacOSSetup) { s.MacOSEnableBootstrapPackageDuringMigration = true })

		runTestAppleMDMJob(premiumCtx, t, ds, AppleMDMPostDEPEnrollmentTask, h, "darwin", nil, true)

		require.ElementsMatch(t, []string{"InstallEnterpriseApplication", "InstallEnterpriseApplication"}, getEnqueuedAppleCommandTypes(t, ds))
		setup, err := ds.GetHostMDMMacOSSetup(t.Context(), h.ID)
		require.NoError(t, err)
		require.Equal(t, "custom-bootstrap", setup.BootstrapPackageName)
	})

	t.Run("installs bootstrap package of a team during migration when enabled in config", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		tm, err := ds.NewTeam(t.Context(), &fleet.Team{Name: "test"})
		require.NoError(t, err)
		h := createEnrolledAppleHost(t, ds, 1, &tm.ID, true, "darwin")
		insertTestBootstrapPackage(t, ds, "custom-team-bootstrap", tm.ID)
		setTestMacOSSetup(t, ds, &tm.ID, func(s *fleet.MacOSSetup) { s.MacOSEnableBootstrapPackageDuringMigration = true })

		runTestAppleMDMJob(premiumCtx, t, ds, AppleMDMPostDEPEnrollmentTask, h, "darwin", &tm.ID, true)

		require.ElementsMatch(t, []string{"InstallEnterpriseApplication", "InstallEnterpriseApplication"}, getEnqueuedAppleCommandTypes(t, ds))
		setup, err := ds.GetHostMDMMacOSSetup(t.Context(), h.ID)
		require.NoError(t, err)
		require.Equal(t, "custom-team-bootstrap", setup.BootstrapPackageName)
	})

	t.Run("skips bootstrap package during migration when enabled in config without a premium license", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledAppleHost(t, ds, 1, nil, true, "darwin")
		insertTestBootstrapPackage(t, ds, "custom-bootstrap", 0)
		setTestMacOSSetup(t, ds, nil, func(s *fleet.MacOSSetup) { s.MacOSEnableBootstrapPackageDuringMigration = true })

		runTestAppleMDMJob(t.Context(), t, ds, AppleMDMPostDEPEnrollmentTask, h, "darwin", nil, true)

		requireSkipped(t, h)
	})

	t.Run("enabled config of another team does not apply", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		tm, err := ds.NewTeam(t.Context(), &fleet.Team{Name: "test"})
		require.NoError(t, err)
		h := createEnrolledAppleHost(t, ds, 1, &tm.ID, true, "darwin")
		insertTestBootstrapPackage(t, ds, "custom-team-bootstrap", tm.ID)
		setTestMacOSSetup(t, ds, nil, func(s *fleet.MacOSSetup) { s.MacOSEnableBootstrapPackageDuringMigration = true })

		runTestAppleMDMJob(premiumCtx, t, ds, AppleMDMPostDEPEnrollmentTask, h, "darwin", &tm.ID, true)

		// only fleetd, the bootstrap package is recorded as skipped
		require.ElementsMatch(t, []string{"InstallEnterpriseApplication"}, getEnqueuedAppleCommandTypes(t, ds))
		_, err = ds.GetHostMDMMacOSSetup(t.Context(), h.ID)
		require.True(t, fleet.IsNotFound(err))
	})

	t.Run("installs bootstrap package during migration when FLEET_ALLOW_BOOTSTRAP_PACKAGE_DURING_MIGRATION is set", func(t *testing.T) {
		// t.Setenv can't be used, CreateMySQLDS marks the test as parallel
		os.Setenv("FLEET_ALLOW_BOOTSTRAP_PACKAGE_DURING_MIGRATION", "1")
		t.Cleanup(func() { os.Unsetenv("FLEET_ALLOW_BOOTSTRAP_PACKAGE_DURING_MIGRATION") })
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledAppleHost(t, ds, 1, nil, true, "darwin")
		insertTestBootstrapPackage(t, ds, "custom-bootstrap", 0)

		runTestAppleMDMJob(t.Context(), t, ds, AppleMDMPostDEPEnrollmentTask, h, "darwin", nil, true)

		require.ElementsMatch(t, []string{"InstallEnterpriseApplication", "InstallEnterpriseApplication"}, getEnqueuedAppleCommandTypes(t, ds))
		setup, err := ds.GetHostMDMMacOSSetup(t.Context(), h.ID)
		require.NoError(t, err)
		require.Equal(t, "custom-bootstrap", setup.BootstrapPackageName)
	})

	t.Run("installs bootstrap package of a team during migration when FLEET_ALLOW_BOOTSTRAP_PACKAGE_DURING_MIGRATION is set", func(t *testing.T) {
		os.Setenv("FLEET_ALLOW_BOOTSTRAP_PACKAGE_DURING_MIGRATION", "1")
		t.Cleanup(func() { os.Unsetenv("FLEET_ALLOW_BOOTSTRAP_PACKAGE_DURING_MIGRATION") })
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		defer mysqltest.TruncateTables(t, ds)

		tm, err := ds.NewTeam(t.Context(), &fleet.Team{Name: "test"})
		require.NoError(t, err)
		h := createEnrolledAppleHost(t, ds, 1, &tm.ID, true, "darwin")
		insertTestBootstrapPackage(t, ds, "custom-team-bootstrap", tm.ID)

		runTestAppleMDMJob(t.Context(), t, ds, AppleMDMPostDEPEnrollmentTask, h, "darwin", &tm.ID, true)

		require.ElementsMatch(t, []string{"InstallEnterpriseApplication", "InstallEnterpriseApplication"}, getEnqueuedAppleCommandTypes(t, ds))
		setup, err := ds.GetHostMDMMacOSSetup(t.Context(), h.ID)
		require.NoError(t, err)
		require.Equal(t, "custom-team-bootstrap", setup.BootstrapPackageName)
	})
}

func TestAppleMDMAppStoreAppsDuringMigration(t *testing.T) {
	ds := mysqltest.CreateMySQLDS(t)
	mysqltest.TruncateTables(t, ds)
	const testOrgName = "fleet-test"
	premiumCtx := license.NewContext(t.Context(), &fleet.LicenseInfo{Tier: fleet.TierPremium})
	log := slog.New(slog.DiscardHandler)
	mdmStorage, err := ds.NewMDMAppleMDMStorage()
	require.NoError(t, err)

	insertApp := func(t *testing.T, teamID *uint, adamID string, platform fleet.InstallableDevicePlatform, installDuringSetup bool) *fleet.VPPApp {
		app, err := ds.InsertVPPAppWithTeam(t.Context(), &fleet.VPPApp{
			Name: adamID, LatestVersion: "1.0.0", BundleIdentifier: "com.example." + adamID,
			AdamID: adamID, Platform: platform, InstallDuringSetup: new(installDuringSetup),
		}, teamID, nil)
		require.NoError(t, err)
		return app
	}

	// activities recorded by the last runWith
	var activities []fleet.ActivityDetails
	runWith := func(ctx context.Context, t *testing.T, h *fleet.Host, teamID *uint, fromMDMMigration bool, vppInstaller *mockVPPInstaller) (*mockVPPInstaller, *fleet.Job) {
		activities = nil
		w := NewWorker(ds, log)
		w.Register(&AppleMDM{
			Datastore:    ds,
			Log:          log,
			Commander:    apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{}),
			VPPInstaller: vppInstaller,
			NewActivityFn: func(_ context.Context, _ *fleet.User, activity fleet.ActivityDetails) error {
				activities = append(activities, activity)
				return nil
			},
		})
		require.NoError(t, QueueAppleMDMJob(ctx, ds, log, AppleMDMPostDEPEnrollmentTask, h.UUID, "darwin", teamID, "", true, fromMDMMigration))
		require.NoError(t, w.ProcessJobs(ctx))

		jobs, err := ds.GetQueuedJobs(t.Context(), 10, time.Now().UTC().Add(time.Minute))
		require.NoError(t, err)
		var releaseJob *fleet.Job
		for _, job := range jobs {
			if job.Name == appleMDMJobName && strings.Contains(string(*job.Args), string(AppleMDMPostDEPReleaseDeviceTask)) {
				require.Nil(t, releaseJob)
				releaseJob = job
			}
		}
		require.NotNil(t, releaseJob)
		return vppInstaller, releaseJob
	}
	run := func(ctx context.Context, t *testing.T, h *fleet.Host, teamID *uint, fromMDMMigration bool, responses map[string]installAppResponse) (*mockVPPInstaller, *fleet.Job) {
		return runWith(ctx, t, h, teamID, fromMDMMigration, &mockVPPInstaller{t: t, ds: ds, appInstallResponses: responses})
	}

	installedAdamIDs := func(m *mockVPPInstaller) []string {
		var ids []string
		for _, app := range m.installedApps {
			ids = append(ids, app.AdamID)
		}
		return ids
	}

	t.Run("installs the team's macOS setup apps and waits for them before release", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		test.CreateInsertGlobalVPPToken(t, ds)
		defer mysqltest.TruncateTables(t, ds)

		tm, err := ds.NewTeam(t.Context(), &fleet.Team{Name: "test"})
		require.NoError(t, err)
		h := createEnrolledAppleHost(t, ds, 1, &tm.ID, true, "darwin")

		insertApp(t, &tm.ID, "mac-setup-1", fleet.MacOSPlatform, true)
		insertApp(t, &tm.ID, "mac-setup-2", fleet.MacOSPlatform, true)
		insertApp(t, &tm.ID, "mac-not-setup", fleet.MacOSPlatform, false)
		insertApp(t, &tm.ID, "ios-setup", fleet.IOSPlatform, true)
		insertApp(t, nil, "mac-other-team", fleet.MacOSPlatform, true)

		responses := map[string]installAppResponse{
			"mac-setup-1": {CommandUUID: uuid.NewString()},
			"mac-setup-2": {CommandUUID: uuid.NewString()},
		}
		vppInstaller, releaseJob := run(premiumCtx, t, h, &tm.ID, true, responses)

		require.ElementsMatch(t, []string{"mac-setup-1", "mac-setup-2"}, installedAdamIDs(vppInstaller))
		for _, app := range vppInstaller.installedApps {
			require.NotNil(t, app.VPPTokenID)
		}
		for _, resp := range responses {
			require.Contains(t, string(*releaseJob.Args), resp.CommandUUID)
		}
	})

	t.Run("sends every setup app to the device at once", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		test.CreateInsertGlobalVPPToken(t, ds)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledAppleHost(t, ds, 1, nil, true, "darwin")
		responses := map[string]installAppResponse{}
		for _, adamID := range []string{"mac-setup-a", "mac-setup-b", "mac-setup-c"} {
			insertApp(t, nil, adamID, fleet.MacOSPlatform, true)
			responses[adamID] = installAppResponse{CommandUUID: uuid.NewString()}
		}
		runWith(premiumCtx, t, h, nil, true, &mockVPPInstaller{t: t, ds: ds, appInstallResponses: responses, queueInDatastore: true})

		// None of the installs has reported back, yet all of them are queued for the device.
		var queued []string
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(t.Context(), q, &queued,
				`SELECT command_uuid FROM nano_enrollment_queue WHERE id = ? AND active = 1`, h.UUID)
		})
		for adamID, resp := range responses {
			require.Contains(t, queued, resp.CommandUUID, adamID)
		}
	})

	t.Run("release waits for setup apps beyond the first activation batch", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		test.CreateInsertGlobalVPPToken(t, ds)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledAppleHost(t, ds, 1, nil, true, "darwin")
		responses := map[string]installAppResponse{}
		// one more than the number of installs activated at once
		for i := range 6 {
			adamID := fmt.Sprintf("mac-setup-%d", i)
			insertApp(t, nil, adamID, fleet.MacOSPlatform, true)
			responses[adamID] = installAppResponse{CommandUUID: uuid.NewString()}
		}
		_, releaseJob := runWith(premiumCtx, t, h, nil, true, &mockVPPInstaller{t: t, ds: ds, appInstallResponses: responses, queueInDatastore: true})
		for _, resp := range responses {
			require.Contains(t, string(*releaseJob.Args), resp.CommandUUID)
		}

		// the device acknowledges every command it was sent; one install is still upcoming
		var sent []string
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(t.Context(), q, &sent, `SELECT command_uuid FROM nano_enrollment_queue WHERE id = ?`, h.UUID)
		})
		var notSent int
		for _, resp := range responses {
			if !slices.Contains(sent, resp.CommandUUID) {
				notSent++
			}
		}
		require.Equal(t, 1, notSent)
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			for _, cmdUUID := range sent {
				if _, err := q.ExecContext(t.Context(), `INSERT INTO nano_command_results (id, command_uuid, status, result)
					VALUES (?, ?, 'Acknowledged', '<?xml')`, h.UUID, cmdUUID); err != nil {
					return err
				}
			}
			return nil
		})

		releaseJob.NotBefore = time.Now().UTC().Add(-time.Minute)
		_, err := ds.UpdateJob(t.Context(), releaseJob.ID, releaseJob)
		require.NoError(t, err)
		w := NewWorker(ds, log)
		w.Register(&AppleMDM{Datastore: ds, Log: log, Commander: apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{})})
		require.NoError(t, w.ProcessJobs(premiumCtx))

		var types []string
		mysqltest.ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.SelectContext(t.Context(), q, &types, `SELECT nc.request_type FROM nano_enrollment_queue neq
				JOIN nano_commands nc ON nc.command_uuid = neq.command_uuid WHERE neq.id = ?`, h.UUID)
		})
		require.NotContains(t, types, "DeviceConfigured")
	})

	t.Run("a failed install doesn't block the others or the release", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		test.CreateInsertGlobalVPPToken(t, ds)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledAppleHost(t, ds, 1, nil, true, "darwin")
		insertApp(t, nil, "mac-fails", fleet.MacOSPlatform, true)
		insertApp(t, nil, "mac-ok", fleet.MacOSPlatform, true)

		responses := map[string]installAppResponse{
			"mac-fails": {CommandUUID: uuid.NewString(), Error: errors.New("no licenses left")},
			"mac-ok":    {CommandUUID: uuid.NewString()},
		}
		vppInstaller, releaseJob := run(premiumCtx, t, h, nil, true, responses)

		require.ElementsMatch(t, []string{"mac-fails", "mac-ok"}, installedAdamIDs(vppInstaller))
		require.Contains(t, string(*releaseJob.Args), responses["mac-ok"].CommandUUID)
		require.NotContains(t, string(*releaseJob.Args), responses["mac-fails"].CommandUUID)

		// the rejected install is recorded as failed, since no command result will report it
		var failed []fleet.ActivityInstalledAppStoreApp
		for _, act := range activities {
			if a, ok := act.(fleet.ActivityInstalledAppStoreApp); ok {
				failed = append(failed, a)
			}
		}
		require.Len(t, failed, 1)
		require.Equal(t, "mac-fails", failed[0].AppStoreID)
		require.Equal(t, "mac-fails", failed[0].SoftwareTitle)
		require.Equal(t, h.ID, failed[0].HostID)
		require.Equal(t, string(fleet.SoftwareInstallFailed), failed[0].Status)
		require.True(t, failed[0].FromSetupExperience)
		require.NotNil(t, failed[0].VPPToken)
	})

	t.Run("does not install outside a migration", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		test.CreateInsertGlobalVPPToken(t, ds)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledAppleHost(t, ds, 1, nil, true, "darwin")
		insertApp(t, nil, "mac-setup", fleet.MacOSPlatform, true)

		vppInstaller, _ := run(premiumCtx, t, h, nil, false, nil)
		require.Empty(t, vppInstaller.installedApps)
	})

	t.Run("does not install without a premium license", func(t *testing.T) {
		mysqltest.SetTestABMAssets(t, ds, testOrgName)
		test.CreateInsertGlobalVPPToken(t, ds)
		defer mysqltest.TruncateTables(t, ds)

		h := createEnrolledAppleHost(t, ds, 1, nil, true, "darwin")
		insertApp(t, nil, "mac-setup", fleet.MacOSPlatform, true)

		vppInstaller, _ := run(t.Context(), t, h, nil, true, nil)
		require.Empty(t, vppInstaller.installedApps)
	})
}

// activateOnMetaDatastore runs activate the first time the release job looks up an upcoming
// activity, to simulate an install activating between the job's reads.
type activateOnMetaDatastore struct {
	*mysql.Datastore
	activate  func()
	activated bool
}

func (d *activateOnMetaDatastore) GetHostUpcomingActivityMeta(ctx context.Context, hostID uint, executionID string) (*fleet.UpcomingActivityMeta, error) {
	if !d.activated {
		d.activated = true
		d.activate()
	}
	return d.Datastore.GetHostUpcomingActivityMeta(ctx, hostID, executionID)
}
