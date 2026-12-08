package worker

import (
	"bufio"
	"bytes"
	"encoding/json"
	"log/slog"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/datastore/mysql"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql/mysqltest"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReleaseProgressMustForceRelease(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name    string
		attempt int
		elapsed time.Duration
		want    bool
	}{
		{"below min attempts, waited long", minAttempts - 1, time.Hour, false},
		{"min attempts, not waited long enough", minAttempts, maxWaitTime - time.Second, false},
		{"min attempts, waited exactly max", minAttempts, maxWaitTime, true},
		{"below max attempts, no wait", maxAttempts - 1, 0, false},
		{"max attempts, no wait", maxAttempts, 0, true},
		{"max attempts, start in the future (clock skew)", maxAttempts, -time.Hour, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := releaseProgress{Attempt: c.attempt, StartedAt: now.Add(-c.elapsed)}
			assert.Equal(t, c.want, p.mustForceRelease(now))
		})
	}
}

func TestReleaseProgressNext(t *testing.T) {
	now := time.Now()

	first := releaseProgress{}.next(now)
	assert.Equal(t, releaseProgress{Attempt: 1, StartedAt: now}, first)

	// the start time is only set on the first attempt
	second := first.next(now.Add(time.Minute))
	assert.Equal(t, releaseProgress{Attempt: 2, StartedAt: now}, second)
}

type releaseTestEnv struct {
	t    *testing.T
	ds   *mysql.Datastore
	cmdr *apple_mdm.MDMAppleCommander
	host *fleet.Host
	logs *bytes.Buffer
	w    *AppleMDM
}

func newReleaseTestEnv(t *testing.T, ds *mysql.Datastore, platform string) *releaseTestEnv {
	t.Cleanup(func() { mysqltest.TruncateTables(t, ds) })

	mdmStorage, err := ds.NewMDMAppleMDMStorage()
	require.NoError(t, err)
	cmdr := apple_mdm.NewMDMAppleCommander(mdmStorage, mockPusher{})
	logs := &bytes.Buffer{}
	return &releaseTestEnv{
		t:    t,
		ds:   ds,
		cmdr: cmdr,
		host: createEnrolledAppleHost(t, ds, 1, nil, true, platform),
		logs: logs,
		w: &AppleMDM{
			Datastore: ds,
			Log:       slog.New(slog.NewJSONHandler(logs, nil)),
			Commander: cmdr,
		},
	}
}

// enqueueCommand enqueues a command for the host and records result as its
// status, unless result is empty (the command stays pending).
func (e *releaseTestEnv) enqueueCommand(result string) string {
	cmdUUID := uuid.NewString()
	require.NoError(e.t, e.cmdr.DeviceLocation(e.t.Context(), []string{e.host.UUID}, cmdUUID))
	if result != "" {
		mysqltest.ExecAdhocSQL(e.t, e.ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(e.t.Context(), `INSERT INTO nano_command_results (id, command_uuid, status, result) VALUES (?, ?, ?, ?)`,
				e.host.UUID, cmdUUID, result, `<?xml`)
			return err
		})
	}
	return cmdUUID
}

func (e *releaseTestEnv) newProfile(identifier string, scope fleet.PayloadScope) *fleet.MDMAppleConfigProfile {
	prof, err := e.ds.NewMDMAppleConfigProfile(e.t.Context(), fleet.MDMAppleConfigProfile{
		Mobileconfig: []byte(identifier),
		Identifier:   identifier,
		Name:         identifier,
		Scope:        scope,
	}, nil)
	require.NoError(e.t, err)
	return prof
}

func (e *releaseTestEnv) setHostProfile(prof *fleet.MDMAppleConfigProfile, status fleet.MDMDeliveryStatus) {
	require.NoError(e.t, e.ds.BulkUpsertMDMAppleHostProfiles(e.t.Context(), []*fleet.MDMAppleBulkUpsertHostProfilePayload{{
		ProfileUUID:       prof.ProfileUUID,
		ProfileIdentifier: prof.Identifier,
		ProfileName:       prof.Name,
		HostUUID:          e.host.UUID,
		CommandUUID:       uuid.NewString(),
		OperationType:     fleet.MDMOperationTypeInstall,
		Status:            &status,
		Checksum:          []byte("checksum"),
		Scope:             prof.Scope,
	}}))
}

func (e *releaseTestEnv) addSetupItem(status fleet.SetupExperienceStatusResultStatus, cmdUUID *string) uint {
	var id int64
	mysqltest.ExecAdhocSQL(e.t, e.ds, func(q sqlx.ExtContext) error {
		res, err := q.ExecContext(e.t.Context(), `INSERT INTO setup_experience_status_results (host_uuid, name, status, nano_command_uuid) VALUES (?, ?, ?, ?)`,
			e.host.UUID, "item", status, cmdUUID)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	})
	return uint(id) //nolint:gosec // test-only auto-increment ID
}

func (e *releaseTestEnv) commandCount(requestType string) int {
	var n int
	for _, c := range getEnqueuedAppleCommandTypes(e.t, e.ds) {
		if c == requestType {
			n++
		}
	}
	return n
}

// releaseReasons returns the reason of every "releasing device" log line.
func (e *releaseTestEnv) releaseReasons() []string {
	var reasons []string
	sc := bufio.NewScanner(bytes.NewReader(e.logs.Bytes()))
	for sc.Scan() {
		var line struct {
			Msg    string `json:"msg"`
			Reason string `json:"reason"`
		}
		require.NoError(e.t, json.Unmarshal(sc.Bytes(), &line))
		if line.Msg == "releasing device" {
			reasons = append(reasons, line.Reason)
		}
	}
	return reasons
}

func TestFindReleaseBlockers(t *testing.T) {
	ds := mysqltest.CreateMySQLDS(t)
	mysqltest.TruncateTables(t, ds)

	cases := []struct {
		name     string
		platform string
		// setup arranges the world and returns the enrollment commands and the
		// expected blockers.
		setup func(e *releaseTestEnv) ([]string, releaseBlockers)
	}{
		{
			name: "nothing blocking",
			setup: func(e *releaseTestEnv) ([]string, releaseBlockers) {
				return nil, releaseBlockers{}
			},
		},
		{
			name: "pending command",
			setup: func(e *releaseTestEnv) ([]string, releaseBlockers) {
				done := e.enqueueCommand(fleet.MDMAppleStatusAcknowledged)
				pending := e.enqueueCommand("")
				return []string{done, pending}, releaseBlockers{PendingCommands: []string{pending}}
			},
		},
		{
			name: "final command statuses do not block",
			setup: func(e *releaseTestEnv) ([]string, releaseBlockers) {
				return []string{
					e.enqueueCommand(fleet.MDMAppleStatusAcknowledged),
					e.enqueueCommand(fleet.MDMAppleStatusError),
					e.enqueueCommand(fleet.MDMAppleStatusCommandFormatError),
					e.enqueueCommand(fleet.MDMAppleStatusNotNow),
					"",
				}, releaseBlockers{}
			},
		},
		{
			name: "pending profile",
			setup: func(e *releaseTestEnv) ([]string, releaseBlockers) {
				e.setHostProfile(e.newProfile("installed", fleet.PayloadScopeSystem), fleet.MDMDeliveryVerifying)
				e.setHostProfile(e.newProfile("pending", fleet.PayloadScopeSystem), fleet.MDMDeliveryPending)
				return nil, releaseBlockers{PendingProfiles: []string{"pending"}}
			},
		},
		{
			name: "pending user-scoped profile does not block",
			setup: func(e *releaseTestEnv) ([]string, releaseBlockers) {
				e.setHostProfile(e.newProfile("user", fleet.PayloadScopeUser), fleet.MDMDeliveryPending)
				return nil, releaseBlockers{}
			},
		},
		{
			name: "profile missing installation",
			setup: func(e *releaseTestEnv) ([]string, releaseBlockers) {
				e.newProfile("missing", fleet.PayloadScopeSystem)
				return nil, releaseBlockers{MissingProfiles: 1}
			},
		},
		{
			name: "user-scoped profile missing installation does not block",
			setup: func(e *releaseTestEnv) ([]string, releaseBlockers) {
				e.newProfile("missing-user", fleet.PayloadScopeUser)
				return nil, releaseBlockers{}
			},
		},
		{
			name:     "pending and running setup items",
			platform: "ios",
			setup: func(e *releaseTestEnv) ([]string, releaseBlockers) {
				e.addSetupItem(fleet.SetupExperienceStatusSuccess, nil)
				pending := e.addSetupItem(fleet.SetupExperienceStatusPending, nil)
				running := e.addSetupItem(fleet.SetupExperienceStatusRunning, nil)
				return nil, releaseBlockers{PendingSetupItems: []uint{pending, running}}
			},
		},
		{
			name:     "setup item whose command got NotNow does not block",
			platform: "ios",
			setup: func(e *releaseTestEnv) ([]string, releaseBlockers) {
				notNow := e.enqueueCommand(fleet.MDMAppleStatusNotNow)
				e.addSetupItem(fleet.SetupExperienceStatusPending, &notNow)
				return []string{notNow}, releaseBlockers{}
			},
		},
		{
			name:     "setup items are ignored on macOS",
			platform: "darwin",
			setup: func(e *releaseTestEnv) ([]string, releaseBlockers) {
				e.addSetupItem(fleet.SetupExperienceStatusPending, nil)
				return nil, releaseBlockers{}
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			platform := c.platform
			if platform == "" {
				platform = "darwin"
			}
			e := newReleaseTestEnv(t, ds, platform)
			cmds, want := c.setup(e)

			got, err := e.w.findReleaseBlockers(t.Context(), e.w.Log, appleMDMArgs{
				HostUUID:           e.host.UUID,
				Platform:           platform,
				EnrollmentCommands: cmds,
			})
			require.NoError(t, err)
			assert.Equal(t, want.any(), got.any())
			assert.ElementsMatch(t, want.PendingCommands, got.PendingCommands)
			assert.ElementsMatch(t, want.PendingProfiles, got.PendingProfiles)
			assert.Equal(t, want.MissingProfiles, got.MissingProfiles)
			assert.ElementsMatch(t, want.PendingSetupItems, got.PendingSetupItems)
		})
	}
}

// TestRunPostDEPReleaseDeviceTransitions covers the release state machine:
// each run either releases the device (settled or forced) or requeues itself
// as the next attempt. Stored attempts are incremented before the guards are
// evaluated, so a stored attempt of minAttempts-1 is checked as minAttempts.
func TestRunPostDEPReleaseDeviceTransitions(t *testing.T) {
	ds := mysqltest.CreateMySQLDS(t)
	mysqltest.TruncateTables(t, ds)

	type outcome string
	const (
		released      outcome = "released"
		forceReleased outcome = "force_released"
		requeued      outcome = "requeued"
	)

	cases := []struct {
		name       string
		attempt    int            // stored ReleaseDeviceAttempt
		startedAgo *time.Duration // stored ReleaseDeviceStartedAt, relative to now; nil if unset
		blocked    bool
		want       outcome
	}{
		{name: "first run, settled", attempt: 0, want: released},
		{name: "first run, blocked", attempt: 0, blocked: true, want: requeued},
		{name: "mid run, blocked", attempt: 5, startedAgo: new(time.Minute), blocked: true, want: requeued},
		{name: "mid run, settled", attempt: 5, startedAgo: new(time.Minute), want: released},
		{name: "min attempts, not waited long enough", attempt: minAttempts - 1, startedAgo: new(time.Minute), blocked: true, want: requeued},
		{name: "waited long enough but below min attempts", attempt: minAttempts - 2, startedAgo: new(time.Hour), blocked: true, want: requeued},
		{name: "min attempts and waited long enough", attempt: minAttempts - 1, startedAgo: new(maxWaitTime + time.Minute), blocked: true, want: forceReleased},
		{name: "max attempts (clock skew guard)", attempt: maxAttempts - 1, startedAgo: new(time.Duration(0)), blocked: true, want: forceReleased},
		{name: "max attempts, settled is still forced", attempt: maxAttempts - 1, startedAgo: new(time.Duration(0)), want: forceReleased},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			e := newReleaseTestEnv(t, ds, "darwin")
			now := time.Now().UTC().Truncate(time.Second)

			args := appleMDMArgs{
				Task:                 AppleMDMPostDEPReleaseDeviceTask,
				HostUUID:             e.host.UUID,
				Platform:             "darwin",
				ReleaseDeviceAttempt: c.attempt,
			}
			if c.startedAgo != nil {
				args.ReleaseDeviceStartedAt = new(now.Add(-*c.startedAgo))
			}
			if c.blocked {
				args.EnrollmentCommands = []string{e.enqueueCommand("")}
			}

			require.NoError(t, e.w.runPostDEPReleaseDevice(t.Context(), args))

			jobs, err := ds.GetQueuedJobs(t.Context(), 10, time.Now().Add(time.Hour))
			require.NoError(t, err)

			switch c.want {
			case released, forceReleased:
				assert.Equal(t, 1, e.commandCount("DeviceConfigured"))
				assert.Empty(t, jobs)
				wantReason := releaseSettled
				if c.want == forceReleased {
					wantReason = releaseForced
				}
				assert.Equal(t, []string{string(wantReason)}, e.releaseReasons())

			case requeued:
				assert.Zero(t, e.commandCount("DeviceConfigured"))
				assert.Empty(t, e.releaseReasons())
				require.Len(t, jobs, 1)
				assert.Equal(t, appleMDMJobName, jobs[0].Name)
				assert.WithinDuration(t, time.Now().Add(30*time.Second), jobs[0].NotBefore, 5*time.Second)

				var next appleMDMArgs
				require.NoError(t, json.Unmarshal(*jobs[0].Args, &next))
				assert.Equal(t, AppleMDMPostDEPReleaseDeviceTask, next.Task)
				assert.Equal(t, args.EnrollmentCommands, next.EnrollmentCommands)
				assert.Equal(t, c.attempt+1, next.ReleaseDeviceAttempt)
				require.NotNil(t, next.ReleaseDeviceStartedAt)
				if args.ReleaseDeviceStartedAt != nil {
					assert.True(t, args.ReleaseDeviceStartedAt.Equal(*next.ReleaseDeviceStartedAt), "start time must carry over")
				} else {
					assert.WithinDuration(t, time.Now(), *next.ReleaseDeviceStartedAt, 5*time.Second)
				}
			}
		})
	}
}
