package mysql

import (
	"database/sql"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
)

func TestHostEnrollmentFacts(t *testing.T) {
	ds := CreateMySQLDS(t)
	defer TruncateTables(t, ds)
	ctx := t.Context()

	exec := func(stmt string, args ...any) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, stmt, args...)
			return err
		})
	}
	assign := func(h *fleet.Host) {
		tok, err := ds.InsertABMToken(ctx, &fleet.ABMToken{
			OrganizationName: uuid.NewString(), EncryptedToken: []byte(uuid.NewString()), RenewAt: time.Now().Add(24 * time.Hour),
		})
		require.NoError(t, err)
		require.NoError(t, ds.UpsertMDMAppleHostDEPAssignments(ctx, []fleet.Host{*h}, tok.ID, map[uint]time.Time{}))
	}
	// newOneTimeSecretTestHost creates a host that osquery has enrolled as.
	agentOnly := hostEnrollmentFacts{Platform: "darwin", HasUUID: true, OsqueryEnrolled: true}

	cases := []struct {
		name  string
		setup func(h *fleet.Host)
		facts hostEnrollmentFacts
		state hostEnrollmentState
	}{
		{
			name: "pending Apple Business row",
			setup: func(h *fleet.Host) {
				assign(h)
				exec(`UPDATE hosts SET uuid = '', node_key = NULL, osquery_host_id = NULL WHERE id = ?`, h.ID)
			},
			facts: hostEnrollmentFacts{Platform: "darwin", AppleBusinessAssigned: true},
			state: hostEnrollmentStatePending,
		},
		{
			name:  "osquery only",
			setup: func(*fleet.Host) {},
			facts: agentOnly,
			state: hostEnrollmentStateAgentOnly,
		},
		{
			name: "orbit only",
			setup: func(h *fleet.Host) {
				exec(`UPDATE hosts SET node_key = NULL, orbit_node_key = ? WHERE id = ?`, uuid.NewString(), h.ID)
			},
			facts: hostEnrollmentFacts{Platform: "darwin", HasUUID: true, OrbitEnrolled: true},
			state: hostEnrollmentStateAgentOnly,
		},
		{
			name:  "agent enrolled and Apple Business assigned, never in MDM",
			setup: assign,
			facts: hostEnrollmentFacts{Platform: "darwin", HasUUID: true, OsqueryEnrolled: true, AppleBusinessAssigned: true},
			state: hostEnrollmentStateAgentOnly,
		},
		{
			name: "Apple Business assignment deleted",
			setup: func(h *fleet.Host) {
				assign(h)
				exec(`UPDATE host_dep_assignments SET deleted_at = NOW() WHERE host_id = ?`, h.ID)
			},
			facts: agentOnly,
			state: hostEnrollmentStateAgentOnly,
		},
		{
			name:  "MDM enrolled",
			setup: func(h *fleet.Host) { nanoEnroll(t, ds, h, true) },
			facts: hostEnrollmentFacts{Platform: "darwin", HasUUID: true, OsqueryEnrolled: true, AppleMDMEnrolled: true, AppleMDMRecord: true},
			state: hostEnrollmentStateMDMEnrolled,
		},
		{
			name: "MDM only",
			setup: func(h *fleet.Host) {
				nanoEnroll(t, ds, h, false)
				exec(`UPDATE hosts SET node_key = NULL WHERE id = ?`, h.ID)
			},
			facts: hostEnrollmentFacts{Platform: "darwin", HasUUID: true, AppleMDMEnrolled: true, AppleMDMRecord: true},
			state: hostEnrollmentStateMDMEnrolled,
		},
		{
			name: "MDM off and still Apple Business assigned",
			setup: func(h *fleet.Host) {
				nanoEnroll(t, ds, h, false)
				assign(h)
				exec(`UPDATE nano_enrollments SET enabled = 0 WHERE id = ?`, h.UUID)
			},
			facts: hostEnrollmentFacts{
				Platform: "darwin", HasUUID: true, OsqueryEnrolled: true, AppleMDMRecord: true, AppleBusinessAssigned: true,
			},
			state: hostEnrollmentStateMDMOff,
		},
		{
			// Only the device enrollment counts: its ID is the host UUID, a user channel's is not.
			name: "device enrollment off, user channel still enabled",
			setup: func(h *fleet.Host) {
				nanoEnroll(t, ds, h, true)
				exec(`UPDATE nano_enrollments SET enabled = 0 WHERE id = ?`, h.UUID)
			},
			facts: hostEnrollmentFacts{Platform: "darwin", HasUUID: true, OsqueryEnrolled: true, AppleMDMRecord: true},
			state: hostEnrollmentStateMDMOff,
		},
		{
			// The facts are per row: another host with the same serial does not lend its enrollment.
			name: "shares a serial with an MDM enrolled host",
			setup: func(h *fleet.Host) {
				other := newOneTimeSecretTestHost(t, ds, "darwin", nil)
				nanoEnroll(t, ds, other, false)
				exec(`UPDATE hosts SET hardware_serial = ? WHERE id = ?`, other.HardwareSerial, h.ID)
			},
			facts: agentOnly,
			state: hostEnrollmentStateAgentOnly,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newOneTimeSecretTestHost(t, ds, "darwin", nil)
			c.setup(h)

			candidates, err := findHostsDuringEnrollment(ctx, ds.writer(ctx), mdmEnroll, true, "", h.UUID, h.HardwareSerial, "", "")
			require.NoError(t, err)
			require.NotEmpty(t, candidates)
			require.Equal(t, h.ID, candidates[0].ID)
			want := c.facts
			if want.HasUUID {
				want.UUID = h.UUID
			}
			current, err := ds.Host(ctx, h.ID)
			require.NoError(t, err)
			want.HardwareSerial = current.HardwareSerial
			require.Equal(t, want, candidates[0].hostEnrollmentFacts)
			require.Equal(t, c.state, candidates[0].State())
		})
	}
}

func TestFindHostsDuringEnrollment(t *testing.T) {
	ds := CreateMySQLDS(t)
	defer TruncateTables(t, ds)
	ctx := t.Context()

	byIdentifier := newOneTimeSecretTestHost(t, ds, "darwin", nil)
	bySerial := newOneTimeSecretTestHost(t, ds, "darwin", nil)
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE hosts SET uuid = '' WHERE id = ?`, bySerial.ID)
		return err
	})

	for _, enrollType := range []enroll{osqueryEnroll, orbitEnroll, mdmEnroll} {
		candidates, err := findHostsDuringEnrollment(ctx, ds.writer(ctx), enrollType, true, "", byIdentifier.UUID, bySerial.HardwareSerial, "", "darwin")
		require.NoError(t, err)
		require.Len(t, candidates, 2)
		require.Equal(t, byIdentifier.ID, candidates[0].ID)
		require.Equal(t, hostMatchedByOsqueryIdentifier, candidates[0].MatchedBy)
		require.Equal(t, bySerial.ID, candidates[1].ID)
		require.Equal(t, hostMatchedByAppleSerial, candidates[1].MatchedBy)

		matched, err := matchHostDuringEnrollment(ctx, ds.writer(ctx), enrollType, true, "", byIdentifier.UUID, bySerial.HardwareSerial, "", "darwin")
		require.NoError(t, err)
		require.Equal(t, candidates[0], matched)
	}

	candidates, err := findHostsDuringEnrollment(ctx, ds.writer(ctx), orbitEnroll, true, "", uuid.NewString(), "no-such-serial", "", "darwin")
	require.NoError(t, err)
	require.Empty(t, candidates)
	_, err = matchHostDuringEnrollment(ctx, ds.writer(ctx), orbitEnroll, true, "", uuid.NewString(), "no-such-serial", "", "darwin")
	require.ErrorIs(t, err, sql.ErrNoRows)
}
