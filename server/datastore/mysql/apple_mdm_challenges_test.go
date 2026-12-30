package mysql

// Tests for apple_mdm_challenges.go. See that file for what belongs here.

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMDMAppleChallenges(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"InsertADUEEnrollmentChallenge", testInsertADUEEnrollmentChallenge},
		{"ConsumeADUEEnrollmentChallenge", testConsumeADUEEnrollmentChallenge},
		{"CleanupExpiredADUEEnrollmentChallenges", testCleanupExpiredADUEEnrollmentChallenges},
		{"MDMAppleDEPEnrollmentChallenges", testMDMAppleDEPEnrollmentChallenges},
		{"NewAppleSCEPChallenge", testNewAppleSCEPChallenge},
		{"ConsumeAppleSCEPChallenge", testConsumeAppleSCEPChallenge},
		{"SetAppleSCEPChallengeIssuedCert", testSetAppleSCEPChallengeIssuedCert},
		{"CleanupAppleSCEPChallenges", testCleanupAppleSCEPChallenges},
		{"TestExpandHostSecretsSCEPRenewalChallenge", testExpandHostSecretsSCEPRenewalChallenge},
		{"NewAppleSCEPChallengeEnrolledSerial", testNewAppleSCEPChallengeEnrolledSerial},
	}

	for _, c := range cases {
		t.Helper()
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)

			c.fn(t, ds)
		})
	}
}

func testInsertADUEEnrollmentChallenge(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	abmTok, err := ds.InsertABMToken(ctx, &fleet.ABMToken{
		OrganizationName: "adue-org",
		EncryptedToken:   []byte(uuid.NewString()),
		RenewAt:          time.Now().Add(365 * 24 * time.Hour),
	})
	require.NoError(t, err)

	idpUUID := uuid.NewString()
	err = ds.InsertMDMIdPAccount(ctx, &fleet.MDMIdPAccount{
		UUID:     idpUUID,
		Username: "adue-user",
		Fullname: "ADUE User",
		Email:    "adue-user@example.com",
	})
	require.NoError(t, err)

	challenge, err := ds.InsertADUEEnrollmentChallenge(ctx, &abmTok.ID, idpUUID, time.Hour)
	require.NoError(t, err)
	require.NotEmpty(t, challenge)

	var row struct {
		ABMTokenID   *uint     `db:"abm_token_id"`
		IDPAccountID string    `db:"idp_account_uuid"`
		ExpiresAt    time.Time `db:"expires_at"`
	}
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &row, `
			SELECT abm_token_id, idp_account_uuid, expires_at
			FROM mdm_adue_enrollment_challenges
			WHERE challenge_hash = ?
		`, fleetcrypto.HashToken(challenge))
	})
	require.Equal(t, &abmTok.ID, row.ABMTokenID)
	require.Equal(t, idpUUID, row.IDPAccountID)
	require.True(t, row.ExpiresAt.After(time.Now()))

	// Fails with empty expiration duration
	_, err = ds.InsertADUEEnrollmentChallenge(ctx, &abmTok.ID, idpUUID, 0)
	require.Error(t, err)

	// Fails with invalid abm token
	invalidABMTokenID := uint(9999)
	_, err = ds.InsertADUEEnrollmentChallenge(ctx, &invalidABMTokenID, idpUUID, time.Hour)
	require.Error(t, err)

	// Fails with empty/invalid idpUUID
	_, err = ds.InsertADUEEnrollmentChallenge(ctx, &abmTok.ID, "", time.Hour)
	require.Error(t, err)
	_, err = ds.InsertADUEEnrollmentChallenge(ctx, &abmTok.ID, "invalid-uuid", time.Hour)
	require.Error(t, err)

	// Succeeds with nil abmTokenID
	_, err = ds.InsertADUEEnrollmentChallenge(ctx, nil, idpUUID, time.Hour)
	require.NoError(t, err)
}

func testConsumeADUEEnrollmentChallenge(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	// Shared prerequisites.
	abmTok, err := ds.InsertABMToken(ctx, &fleet.ABMToken{
		OrganizationName: "adue-consume-org",
		EncryptedToken:   []byte(uuid.NewString()),
		RenewAt:          time.Now().Add(365 * 24 * time.Hour),
	})
	require.NoError(t, err)

	idpUUID := uuid.NewString()
	err = ds.InsertMDMIdPAccount(ctx, &fleet.MDMIdPAccount{
		UUID:     idpUUID,
		Username: "adue-consume-user",
		Fullname: "ADUE Consume User",
		Email:    "adue-consume-user@example.com",
	})
	require.NoError(t, err)

	// insertExpiredChallenge bypasses InsertADUEEnrollmentChallenge's positive-duration guard
	// to create a challenge that is already past its expires_at.
	insertExpiredChallenge := func(t *testing.T) string {
		t.Helper()
		challenge := uuid.NewString()
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx,
				`INSERT INTO mdm_adue_enrollment_challenges (challenge_hash, abm_token_id, idp_account_uuid, expires_at) VALUES (?, ?, ?, ?)`,
				fleetcrypto.HashToken(challenge), abmTok.ID, idpUUID, time.Now().Add(-time.Hour))
			return err
		})
		return challenge
	}

	t.Run("happy path: marks used_at and returns challenge", func(t *testing.T) {
		challenge, err := ds.InsertADUEEnrollmentChallenge(ctx, &abmTok.ID, idpUUID, time.Hour)
		require.NoError(t, err)

		before, err := ds.GetADUEEnrollmentChallenge(ctx, challenge)
		require.NoError(t, err)
		require.Nil(t, before.UsedAt)

		got, err := ds.ConsumeADUEEnrollmentChallenge(ctx, challenge)
		require.NoError(t, err)
		require.NotNil(t, got)
		require.Equal(t, before.ID, got.ID)

		after, err := ds.GetADUEEnrollmentChallenge(ctx, challenge)
		require.NoError(t, err)
		require.NotNil(t, after.UsedAt)
	})

	t.Run("already used: returns BadRequestError", func(t *testing.T) {
		challenge, err := ds.InsertADUEEnrollmentChallenge(ctx, &abmTok.ID, idpUUID, time.Hour)
		require.NoError(t, err)

		// First consume succeeds.
		_, err = ds.ConsumeADUEEnrollmentChallenge(ctx, challenge)
		require.NoError(t, err)

		// Second consume must fail because used_at is now set.
		_, err = ds.ConsumeADUEEnrollmentChallenge(ctx, challenge)
		require.Error(t, err)
		var badReqErr *fleet.BadRequestError
		require.ErrorAs(t, err, &badReqErr)
		require.Contains(t, badReqErr.Message, "can only be used once")
	})

	t.Run("expired: returns BadRequestError", func(t *testing.T) {
		challenge := insertExpiredChallenge(t)

		_, err := ds.ConsumeADUEEnrollmentChallenge(ctx, challenge)
		require.Error(t, err)
		var badReqErr *fleet.BadRequestError
		require.ErrorAs(t, err, &badReqErr)
		require.Contains(t, badReqErr.Message, "has expired")
	})

	t.Run("unknown challenge: returns not-found error", func(t *testing.T) {
		_, err := ds.ConsumeADUEEnrollmentChallenge(ctx, "no-such-challenge-string")
		require.Error(t, err)
		require.True(t, fleet.IsNotFound(err))
	})
}

func testCleanupExpiredADUEEnrollmentChallenges(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	abmTok, err := ds.InsertABMToken(ctx, &fleet.ABMToken{
		OrganizationName: "adue-cleanup-org",
		EncryptedToken:   []byte(uuid.NewString()),
		RenewAt:          time.Now().Add(365 * 24 * time.Hour),
	})
	require.NoError(t, err)

	idpUUID := uuid.NewString()
	err = ds.InsertMDMIdPAccount(ctx, &fleet.MDMIdPAccount{
		UUID:     idpUUID,
		Username: "adue-cleanup-user",
		Fullname: "ADUE Cleanup User",
		Email:    "adue-cleanup-user@example.com",
	})
	require.NoError(t, err)

	now := time.Now()
	pastUsedAt := now.Add(-26 * time.Hour)

	insertChallenge := func(t *testing.T, challenge string, expiresAt time.Time, usedAt *time.Time) {
		t.Helper()
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			if usedAt != nil {
				_, err := q.ExecContext(ctx,
					`INSERT INTO mdm_adue_enrollment_challenges (challenge_hash, abm_token_id, idp_account_uuid, expires_at, used_at) VALUES (?, ?, ?, ?, ?)`,
					fleetcrypto.HashToken(challenge), abmTok.ID, idpUUID, expiresAt, usedAt)
				return err
			}
			_, err := q.ExecContext(ctx,
				`INSERT INTO mdm_adue_enrollment_challenges (challenge_hash, abm_token_id, idp_account_uuid, expires_at) VALUES (?, ?, ?, ?)`,
				fleetcrypto.HashToken(challenge), abmTok.ID, idpUUID, expiresAt)
			return err
		})
	}

	countChallenge := func(t *testing.T, challenge string) int {
		t.Helper()
		var count int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &count,
				`SELECT COUNT(*) FROM mdm_adue_enrollment_challenges WHERE challenge_hash = ?`, fleetcrypto.HashToken(challenge))
		})
		return count
	}

	// Non-expired, no used_at — must NOT be deleted.
	insertChallenge(t, "non-expired-no-used", now.Add(2*time.Hour), nil)

	// Non-expired, has used_at — must NOT be deleted.
	insertChallenge(t, "non-expired-with-used", now.Add(2*time.Hour), &pastUsedAt)

	// Expired more than 24 hours ago, no used_at — must be deleted.
	insertChallenge(t, "expired-no-used", now.Add(-25*time.Hour), nil)

	// Expired more than 24 hours ago, has used_at — must be deleted.
	insertChallenge(t, "expired-with-used", now.Add(-25*time.Hour), &pastUsedAt)

	require.NoError(t, ds.CleanupExpiredADUEEnrollmentChallenges(ctx))

	assert.Equal(t, 1, countChallenge(t, "non-expired-no-used"), "non-expired challenge without used_at should not be deleted")
	assert.Equal(t, 1, countChallenge(t, "non-expired-with-used"), "non-expired challenge with used_at should not be deleted")
	assert.Equal(t, 0, countChallenge(t, "expired-no-used"), "challenge expired >24h ago without used_at should be deleted")
	assert.Equal(t, 0, countChallenge(t, "expired-with-used"), "challenge expired >24h ago with used_at should be deleted")
}

func testMDMAppleDEPEnrollmentChallenges(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	idpUUID := uuid.NewString()
	require.NoError(t, ds.InsertMDMIdPAccount(ctx, &fleet.MDMIdPAccount{
		UUID:     idpUUID,
		Username: "dep-user",
		Email:    "dep-user@example.com",
	}))
	const serial, udid = "DEPSERIAL1", "dep-udid-1"

	setExpiresAt := func(challenge string, expiresAt time.Time) {
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE mdm_apple_dep_enrollment_challenges SET expires_at = ? WHERE challenge_hash = ?`, expiresAt, fleetcrypto.HashToken(challenge))
			return err
		})
	}

	t.Run("insert validates its input", func(t *testing.T) {
		_, err := ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, idpUUID, serial, udid, 0)
		require.Error(t, err)
		_, err = ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, "", serial, udid, time.Hour)
		require.Error(t, err)
		_, err = ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, idpUUID, "", udid, time.Hour)
		require.Error(t, err)
		_, err = ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, idpUUID, serial, "", time.Hour)
		require.Error(t, err)
		_, err = ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, "no-such-account", serial, udid, time.Hour)
		require.Error(t, err)
	})

	t.Run("insert and get", func(t *testing.T) {
		challenge, err := ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, idpUUID, serial, udid, time.Hour)
		require.NoError(t, err)
		require.NotEmpty(t, challenge)

		other, err := ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, idpUUID, serial, udid, time.Hour)
		require.NoError(t, err)
		require.NotEqual(t, challenge, other)

		got, err := ds.GetMDMAppleDEPEnrollmentChallenge(ctx, challenge)
		require.NoError(t, err)
		require.Equal(t, idpUUID, got.IdPAccountUUID)
		require.Equal(t, serial, got.HardwareSerial)
		require.Equal(t, udid, got.HostUUID)
		require.Nil(t, got.UsedAt)
		require.WithinDuration(t, time.Now().Add(time.Hour), got.ExpiresAt, time.Minute)

		_, err = ds.GetMDMAppleDEPEnrollmentChallenge(ctx, strings.ToUpper(challenge))
		require.True(t, fleet.IsNotFound(err))
	})

	t.Run("consume once", func(t *testing.T) {
		challenge, err := ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, idpUUID, serial, udid, time.Hour)
		require.NoError(t, err)

		got, err := ds.ConsumeMDMAppleDEPEnrollmentChallenge(ctx, challenge)
		require.NoError(t, err)
		require.Equal(t, idpUUID, got.IdPAccountUUID)
		require.Equal(t, serial, got.HardwareSerial)
		require.Equal(t, udid, got.HostUUID)
		require.NotNil(t, got.UsedAt)

		_, err = ds.ConsumeMDMAppleDEPEnrollmentChallenge(ctx, challenge)
		require.True(t, fleet.IsNotFound(err))
		require.ErrorContains(t, err, "already used")
	})

	t.Run("concurrent consumes succeed exactly once", func(t *testing.T) {
		challenge, err := ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, idpUUID, serial, udid, time.Hour)
		require.NoError(t, err)

		const attempts = 10
		var wg sync.WaitGroup
		var succeeded atomic.Int32
		for range attempts {
			wg.Go(func() {
				if _, err := ds.ConsumeMDMAppleDEPEnrollmentChallenge(ctx, challenge); err == nil {
					succeeded.Add(1)
				} else {
					assert.True(t, fleet.IsNotFound(err), err)
				}
			})
		}
		wg.Wait()
		require.EqualValues(t, 1, succeeded.Load())
	})

	t.Run("consume expired", func(t *testing.T) {
		challenge, err := ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, idpUUID, serial, udid, time.Hour)
		require.NoError(t, err)
		setExpiresAt(challenge, time.Now().Add(-time.Second))

		_, err = ds.ConsumeMDMAppleDEPEnrollmentChallenge(ctx, challenge)
		require.True(t, fleet.IsNotFound(err))
		require.ErrorContains(t, err, "expired")
	})

	t.Run("consume unknown", func(t *testing.T) {
		_, err := ds.ConsumeMDMAppleDEPEnrollmentChallenge(ctx, "no-such-challenge")
		require.True(t, fleet.IsNotFound(err))
	})

	t.Run("cleanup deletes challenges expired more than a day ago", func(t *testing.T) {
		old, err := ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, idpUUID, serial, udid, time.Hour)
		require.NoError(t, err)
		setExpiresAt(old, time.Now().Add(-25*time.Hour))
		recent, err := ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, idpUUID, serial, udid, time.Hour)
		require.NoError(t, err)
		setExpiresAt(recent, time.Now().Add(-23*time.Hour))
		live, err := ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, idpUUID, serial, udid, time.Hour)
		require.NoError(t, err)

		require.NoError(t, ds.CleanupExpiredMDMAppleDEPEnrollmentChallenges(ctx))

		_, err = ds.GetMDMAppleDEPEnrollmentChallenge(ctx, old)
		require.True(t, fleet.IsNotFound(err))
		_, err = ds.GetMDMAppleDEPEnrollmentChallenge(ctx, recent)
		require.NoError(t, err)
		_, err = ds.GetMDMAppleDEPEnrollmentChallenge(ctx, live)
		require.NoError(t, err)
	})

	t.Run("deleting the IdP account deletes its challenges", func(t *testing.T) {
		otherIdP := uuid.NewString()
		require.NoError(t, ds.InsertMDMIdPAccount(ctx, &fleet.MDMIdPAccount{
			UUID:     otherIdP,
			Username: "dep-user-2",
			Email:    "dep-user-2@example.com",
		}))
		challenge, err := ds.InsertMDMAppleDEPEnrollmentChallenge(ctx, otherIdP, serial, udid, time.Hour)
		require.NoError(t, err)

		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `DELETE FROM mdm_idp_accounts WHERE uuid = ?`, otherIdP)
			return err
		})
		_, err = ds.GetMDMAppleDEPEnrollmentChallenge(ctx, challenge)
		require.True(t, fleet.IsNotFound(err))
	})
}

func testExpandHostSecretsSCEPRenewalChallenge(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	doc := `<string>` + fleet.HostSecretPlaceholder(fleet.HostSecretSCEPChallenge) + `</string>`
	expand := func(t *testing.T, enrollmentID string) string {
		t.Helper()
		expanded, err := ds.ExpandHostSecrets(ctx, doc, enrollmentID)
		require.NoError(t, err)
		challenge := strings.TrimSuffix(strings.TrimPrefix(expanded, "<string>"), "</string>")
		require.NotEmpty(t, challenge)
		require.NotContains(t, challenge, fleet.HostSecretPrefix)
		return challenge
	}
	enroll := func(t *testing.T, enrollmentID string) {
		t.Helper()
		nanoEnroll(t, ds, &fleet.Host{UUID: enrollmentID, Platform: "darwin"}, false)
	}
	setRow := func(t *testing.T, challenge, set string) {
		t.Helper()
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			_, err := q.ExecContext(ctx, `UPDATE mdm_apple_scep_challenges SET `+set+` WHERE challenge_hash = ?`, fleetcrypto.HashToken(challenge))
			return err
		})
	}

	// the device channel ID is the UDID for device enrollments and the EnrollmentID for ADUE
	for _, enrollmentID := range []string{"device-udid", "adue-enrollment-id"} {
		enroll(t, enrollmentID)
		challenge := expand(t, enrollmentID)

		// re-deliveries return the same challenge
		require.Equal(t, challenge, expand(t, enrollmentID))

		var row struct {
			fleet.AppleSCEPChallengeInfo
			SecondsLeft int64 `db:"seconds_left"`
		}
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &row, `SELECT purpose, host_uuid, hardware_serial, idp_account_uuid,
				TIMESTAMPDIFF(SECOND, NOW(6), expires_at) AS seconds_left FROM mdm_apple_scep_challenges WHERE challenge_hash = ?`, fleetcrypto.HashToken(challenge))
		})
		require.Equal(t, fleet.AppleSCEPChallengeInfo{Purpose: fleet.AppleMDMCertPurposeSCEPRenewal, UUID: new(enrollmentID)}, row.AppleSCEPChallengeInfo)
		require.InDelta(t, fleet.AppleSCEPRenewalChallengeTTL.Seconds(), row.SecondsLeft, 5)

		// a consumed challenge is replaced
		info, err := ds.ConsumeAppleSCEPChallenge(ctx, challenge)
		require.NoError(t, err)
		require.Equal(t, fleet.AppleMDMCertPurposeSCEPRenewal, info.Purpose)
		next := expand(t, enrollmentID)
		require.NotEqual(t, challenge, next)

		// so is an expired one
		setRow(t, next, "expires_at = NOW(6) - INTERVAL 1 SECOND")
		require.NotEqual(t, next, expand(t, enrollmentID))
	}

	// a challenge isn't shared between enrollments
	enroll(t, "other-udid")
	require.NotEqual(t, expand(t, "device-udid"), expand(t, "other-udid"))

	// an enrollment Fleet doesn't know isn't given a challenge
	_, err := ds.ExpandHostSecrets(ctx, doc, "unknown-enrollment")
	require.Error(t, err)

	// a stored challenge that won't decrypt fails the delivery rather than minting a second live one
	enroll(t, "corrupt-udid")
	corrupt := expand(t, "corrupt-udid")
	setRow(t, corrupt, "challenge_encrypted = 'corrupt'")
	_, err = ds.ExpandHostSecrets(ctx, doc, "corrupt-udid")
	require.Error(t, err)
	var live int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &live, `SELECT COUNT(*) FROM mdm_apple_scep_challenges WHERE host_uuid = 'corrupt-udid'`)
	})
	require.Equal(t, 1, live)

	// concurrent deliveries to the same enrollment create a single challenge
	enroll(t, "concurrent-udid")
	const workers = 10
	results := make([]string, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			expanded, err := ds.ExpandHostSecrets(ctx, doc, "concurrent-udid")
			assert.NoError(t, err)
			results[i] = expanded
		})
	}
	wg.Wait()
	for _, r := range results {
		require.Equal(t, results[0], r)
	}
	var count int
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &count, `SELECT COUNT(*) FROM mdm_apple_scep_challenges WHERE host_uuid = ?`, "concurrent-udid")
	})
	require.Equal(t, 1, count)
}

func testNewAppleSCEPChallenge(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	_, err := ds.NewAppleSCEPChallenge(ctx, fleet.AppleSCEPChallengeInfo{Purpose: fleet.AppleMDMCertPurposeADE}, 0)
	require.Error(t, err)

	device := fleet.AppleSCEPChallengeInfo{Purpose: fleet.AppleMDMCertPurposeADE, UUID: new("udid"), Serial: new("serial")}
	first, err := ds.NewAppleSCEPChallenge(ctx, device, time.Hour)
	require.NoError(t, err)
	second, err := ds.NewAppleSCEPChallenge(ctx, device, time.Hour)
	require.NoError(t, err)
	require.NotEmpty(t, first)
	require.NotEqual(t, first, second)

	var secondsLeft int64
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &secondsLeft,
			`SELECT TIMESTAMPDIFF(SECOND, NOW(6), expires_at) FROM mdm_apple_scep_challenges WHERE challenge_hash = ?`, fleetcrypto.HashToken(first))
	})
	require.InDelta(t, time.Hour.Seconds(), secondsLeft, 5)

	info, err := ds.ConsumeAppleSCEPChallenge(ctx, first)
	require.NoError(t, err)
	require.Equal(t, device, *info)

	adue := fleet.AppleSCEPChallengeInfo{Purpose: fleet.AppleMDMCertPurposeADUE, IDPAccountUUID: new("idp-account")}
	challenge, err := ds.NewAppleSCEPChallenge(ctx, adue, time.Hour)
	require.NoError(t, err)
	info, err = ds.ConsumeAppleSCEPChallenge(ctx, challenge)
	require.NoError(t, err)
	require.Equal(t, adue, *info)
}

func testConsumeAppleSCEPChallenge(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	_, err := ds.ConsumeAppleSCEPChallenge(ctx, "")
	require.Error(t, err)

	_, err = ds.ConsumeAppleSCEPChallenge(ctx, "does-not-exist")
	require.True(t, fleet.IsNotFound(err), err)

	insertAppleSCEPChallenge(t, ds, "valid", fleet.AppleMDMCertPurposeADE, time.Hour, nil)
	info, err := ds.ConsumeAppleSCEPChallenge(ctx, "valid")
	require.NoError(t, err)
	require.Equal(t, &fleet.AppleSCEPChallengeInfo{
		Purpose:        fleet.AppleMDMCertPurposeADE,
		UUID:           new("uuid-valid"),
		Serial:         new("serial-valid"),
		IDPAccountUUID: new("idp-valid"),
	}, info)

	// single use
	_, err = ds.ConsumeAppleSCEPChallenge(ctx, "valid")
	require.True(t, fleet.IsNotFound(err), err)

	insertAppleSCEPChallenge(t, ds, "expired", fleet.AppleMDMCertPurposeADE, -time.Second, nil)
	_, err = ds.ConsumeAppleSCEPChallenge(ctx, "expired")
	require.True(t, fleet.IsNotFound(err), err)
	var consumedAt *time.Time
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		return sqlx.GetContext(ctx, q, &consumedAt, `SELECT consumed_at FROM mdm_apple_scep_challenges WHERE challenge_hash = ?`, fleetcrypto.HashToken("expired"))
	})
	require.Nil(t, consumedAt)

	// concurrent consumers of the same challenge: exactly one wins
	insertAppleSCEPChallenge(t, ds, "race", fleet.AppleMDMCertPurposeSCEPRenewal, time.Hour, nil)
	const workers = 10
	var wins, losses atomic.Int32
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			_, err := ds.ConsumeAppleSCEPChallenge(ctx, "race")
			switch {
			case err == nil:
				wins.Add(1)
			case fleet.IsNotFound(err):
				losses.Add(1)
			default:
				t.Errorf("unexpected error: %v", err)
			}
		})
	}
	wg.Wait()
	require.EqualValues(t, 1, wins.Load())
	require.EqualValues(t, workers-1, losses.Load())
}

func testSetAppleSCEPChallengeIssuedCert(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	getSerial := func(challenge string) *int64 {
		var serial *int64
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &serial, `SELECT issued_cert_serial FROM mdm_apple_scep_challenges WHERE challenge_hash = ?`, fleetcrypto.HashToken(challenge))
		})
		return serial
	}

	insertAppleSCEPChallenge(t, ds, "unconsumed", fleet.AppleMDMCertPurposeADE, time.Hour, nil)
	require.NoError(t, ds.SetAppleSCEPChallengeIssuedCert(ctx, "unconsumed", 41))
	require.Nil(t, getSerial("unconsumed"))

	insertAppleSCEPChallenge(t, ds, "consumed", fleet.AppleMDMCertPurposeADE, time.Hour, nil)
	_, err := ds.ConsumeAppleSCEPChallenge(ctx, "consumed")
	require.NoError(t, err)
	require.NoError(t, ds.SetAppleSCEPChallengeIssuedCert(ctx, "consumed", 42))
	require.Equal(t, new(int64(42)), getSerial("consumed"))

	// first serial sticks
	require.NoError(t, ds.SetAppleSCEPChallengeIssuedCert(ctx, "consumed", 43))
	require.Equal(t, new(int64(42)), getSerial("consumed"))
}

func testCleanupAppleSCEPChallenges(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	day := 24 * time.Hour
	ago := func(d time.Duration) *time.Duration { d = -d; return &d }

	insertAppleSCEPChallenge(t, ds, "consumed-8d", fleet.AppleMDMCertPurposeADE, -7*day, ago(8*day))
	insertAppleSCEPChallenge(t, ds, "consumed-6d", fleet.AppleMDMCertPurposeADE, -5*day, ago(6*day))
	// consumed recently: age is measured from consumption, not expiry
	insertAppleSCEPChallenge(t, ds, "consumed-1d-expired-8d", fleet.AppleMDMCertPurposeADE, -8*day, ago(day))
	insertAppleSCEPChallenge(t, ds, "unconsumed-expired-8d", fleet.AppleMDMCertPurposeADE, -8*day, nil)
	insertAppleSCEPChallenge(t, ds, "unconsumed-expired-6d", fleet.AppleMDMCertPurposeADE, -6*day, nil)
	insertAppleSCEPChallenge(t, ds, "unconsumed-active", fleet.AppleMDMCertPurposeADE, time.Hour, nil)

	require.NoError(t, ds.CleanupAppleSCEPChallenges(ctx))

	var remaining []string
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		// insertAppleSCEPChallenge sets host_uuid to "uuid-" + the challenge.
		return sqlx.SelectContext(ctx, q, &remaining, `SELECT SUBSTRING(host_uuid, 6) FROM mdm_apple_scep_challenges WHERE host_uuid IN (?, ?, ?, ?, ?, ?)`,
			"uuid-consumed-8d", "uuid-consumed-6d", "uuid-consumed-1d-expired-8d", "uuid-unconsumed-expired-8d", "uuid-unconsumed-expired-6d", "uuid-unconsumed-active")
	})
	require.ElementsMatch(t, []string{"consumed-6d", "consumed-1d-expired-8d", "unconsumed-expired-6d", "unconsumed-active"}, remaining)
}

func testNewAppleSCEPChallengeEnrolledSerial(t *testing.T, ds *Datastore) {
	ctx := t.Context()

	enrolled, err := ds.NewHost(ctx, &fleet.Host{
		Hostname:       "enrolled",
		OsqueryHostID:  new("enrolled"),
		NodeKey:        new("enrolled"),
		UUID:           "enrolled-uuid",
		HardwareSerial: "enrolled-serial",
		HardwareModel:  "MacBookPro16,1",
		Platform:       "darwin",
	})
	require.NoError(t, err)
	nanoEnroll(t, ds, enrolled, false)
	// pre-created from Apple Business, not enrolled yet
	_, err = ds.NewHost(ctx, &fleet.Host{
		Hostname:       "pending",
		OsqueryHostID:  new("pending"),
		NodeKey:        new("pending"),
		UUID:           "pending-uuid",
		HardwareSerial: "pending-serial",
		Platform:       "darwin",
	})
	require.NoError(t, err)

	challengeCount := func() int {
		var n int
		ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
			return sqlx.GetContext(ctx, q, &n, `SELECT COUNT(*) FROM mdm_apple_scep_challenges`)
		})
		return n
	}
	newChallenge := func(uuid, serial string) error {
		_, err := ds.NewAppleSCEPChallenge(ctx, fleet.AppleSCEPChallengeInfo{
			Purpose: fleet.AppleMDMCertPurposeADE, UUID: &uuid, Serial: &serial,
		}, time.Hour)
		return err
	}

	// another UUID claiming the enrolled host's serial gets no challenge
	var conflictErr *fleet.ConflictError
	require.ErrorAs(t, newChallenge("other-uuid", enrolled.HardwareSerial), &conflictErr)
	require.Zero(t, challengeCount())

	require.NoError(t, newChallenge(enrolled.UUID, enrolled.HardwareSerial))
	require.NoError(t, newChallenge("new-uuid", "pending-serial"))
	_, err = ds.NewAppleSCEPChallenge(ctx, fleet.AppleSCEPChallengeInfo{
		Purpose: fleet.AppleMDMCertPurposeADUE, IDPAccountUUID: new(uuid.NewString()),
	}, time.Hour)
	require.NoError(t, err)
	require.Equal(t, 3, challengeCount())

	// once MDM is turned off, a new UUID can get one
	ExecAdhocSQL(t, ds, func(q sqlx.ExtContext) error {
		_, err := q.ExecContext(ctx, `UPDATE nano_enrollments SET enabled = 0 WHERE device_id = ?`, enrolled.UUID)
		return err
	})
	require.NoError(t, newChallenge("other-uuid", enrolled.HardwareSerial))
}
