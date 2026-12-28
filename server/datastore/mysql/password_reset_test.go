package mysql

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPasswordReset(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"Requests", testPasswordResetRequests},
		{"TokenExpiration", testPasswordResetTokenExpiration},
		{"TokenCaseSensitivity", testPasswordResetTokenCaseSensitivity},
		{"CleanupExpiredPasswordResetRequests", testCleanupExpiredPasswordResetRequests},
		{"ResetIsAtomic", testResetPasswordIsAtomic},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)
			c.fn(t, ds)
		})
	}
}

func testPasswordResetRequests(t *testing.T, ds *Datastore) {
	createTestUsers(t, ds)
	now := time.Now().UTC()
	tomorrow := now.Add(time.Hour * 24)
	passwordResetTests := []struct {
		userID  uint
		expires time.Time
		token   string
	}{
		{userID: 1, expires: tomorrow, token: "abcd"},
	}

	for _, tt := range passwordResetTests {
		r := &fleet.PasswordResetRequest{
			UserID: tt.userID,
			Token:  tt.token,
		}
		req, err := ds.NewPasswordResetRequest(context.Background(), r)
		require.NoError(t, err)
		assert.Equal(t, tt.userID, req.UserID)

		found, err := ds.FindPasswordResetByToken(context.Background(), r.Token)
		require.NoError(t, err)
		assert.Equal(t, req.ID, found.ID)
		assert.Equal(t, tt.userID, found.UserID)
		assert.Empty(t, found.Token)
		assert.WithinDuration(t, tt.expires, found.ExpiresAt, 1*time.Minute)

		var storedHash []byte
		require.NoError(t, ds.writer(t.Context()).GetContext(t.Context(), &storedHash,
			`SELECT token_hash FROM password_reset_requests WHERE id = ?`, req.ID))
		assert.Equal(t, fleetcrypto.HashToken(tt.token), storedHash)
	}
}

func testPasswordResetTokenExpiration(t *testing.T, ds *Datastore) {
	ctx := context.Background()
	users := createTestUsers(t, ds)

	expiryTests := []struct {
		request    fleet.PasswordResetRequest
		shouldFail bool
	}{
		{
			request: fleet.PasswordResetRequest{
				UserID:    users[0].ID,
				Token:     "3XP1r3D70K3N",
				ExpiresAt: time.Now().UTC().Add(-1 * time.Hour),
			},
			shouldFail: true,
		},
		{
			request: fleet.PasswordResetRequest{
				UserID:    users[1].ID,
				Token:     "V411D70K3N",
				ExpiresAt: time.Now().UTC().Add(1 * time.Hour),
			},
			shouldFail: false,
		},
	}

	for _, tt := range expiryTests {
		req := tt.request

		stmt := `INSERT INTO password_reset_requests ( user_id, token_hash, expires_at)
			VALUES (?,?, ?)`
		res, err := ds.writer(ctx).ExecContext(ctx, stmt, req.UserID, fleetcrypto.HashToken(req.Token), req.ExpiresAt)
		require.NoError(t, err)

		id, _ := res.LastInsertId()
		req.ID = uint(id) //nolint:gosec // dismiss G115

		found, err := ds.FindPasswordResetByToken(context.Background(), req.Token)

		if tt.shouldFail {
			assert.ErrorIs(t, err, sql.ErrNoRows)
			assert.Nil(t, found)
		} else {
			require.NoError(t, err)
			assert.Equal(t, req.ID, found.ID)
			assert.Equal(t, req.UserID, found.UserID)
			assert.Empty(t, found.Token)
			assert.WithinDuration(t, req.ExpiresAt.Truncate(time.Minute), found.ExpiresAt.Truncate(time.Minute), time.Minute)
		}
	}
}

func testResetPasswordIsAtomic(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	users := createTestUsers(t, ds)
	require.NotEmpty(t, users)
	user := users[0]

	// userWithPassword returns a fresh copy of the user with the given (hashed) password,
	// mirroring what the service passes in after hashing.
	userWithPassword := func(pw string) *fleet.User {
		u := *user
		require.NoError(t, u.SetPassword(pw, 10, 10))
		return &u
	}

	// An unknown token returns a not-found error and changes nothing.
	require.True(t, fleet.IsNotFound(ds.ResetPassword(ctx, "does-not-exist", userWithPassword("Unknown!Pass123"))))

	// An expired token returns a not-found error.
	_, err := ds.writer(ctx).ExecContext(ctx,
		`INSERT INTO password_reset_requests (user_id, token_hash, expires_at) VALUES (?, ?, ?)`,
		user.ID, fleetcrypto.HashToken("expired-token"), time.Now().UTC().Add(-time.Hour))
	require.NoError(t, err)
	require.True(t, fleet.IsNotFound(ds.ResetPassword(ctx, "expired-token", userWithPassword("Expired!Pass123"))))

	// A valid token is consumed, the new password is persisted, and the user's active
	// sessions are destroyed.
	const okToken = "valid-token"
	_, err = ds.NewPasswordResetRequest(ctx, &fleet.PasswordResetRequest{UserID: user.ID, Token: okToken})
	require.NoError(t, err)
	_, err = ds.NewSession(ctx, user.ID, 32)
	require.NoError(t, err)
	require.NoError(t, ds.PendingEmailChange(ctx, user.ID, "changed@example.com", "email-change-token"))
	require.NoError(t, ds.ResetPassword(ctx, okToken, userWithPassword("Valid!Pass1234")))

	saved, err := ds.UserByID(ctx, user.ID)
	require.NoError(t, err)
	require.NoError(t, saved.ValidatePassword("Valid!Pass1234"), "new password should be persisted")
	_, err = ds.FindPasswordResetByToken(ctx, okToken)
	require.ErrorIs(t, err, sql.ErrNoRows)
	sessions, err := ds.ListSessionsForUser(ctx, user.ID)
	require.NoError(t, err)
	require.Empty(t, sessions, "resetting the password should destroy the user's sessions")
	_, err = ds.ConfirmPendingEmailChange(ctx, user.ID, "email-change-token")
	require.True(t, fleet.IsNotFound(err), "resetting the password should invalidate pending email changes")

	// A single valid token consumed concurrently must be claimed by exactly one caller;
	// every other caller must get a not-found error.
	const raceToken = "single-use-token"
	_, err = ds.NewPasswordResetRequest(ctx, &fleet.PasswordResetRequest{UserID: user.ID, Token: raceToken})
	require.NoError(t, err)

	const n = 10
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			u := userWithPassword(fmt.Sprintf("Race!Pass%d1234", i))
			<-start
			errs[i] = ds.ResetPassword(ctx, raceToken, u)
		}(i)
	}
	close(start)
	wg.Wait()

	var claimed int
	for i := range errs {
		if errs[i] == nil {
			claimed++
		} else {
			require.True(t, fleet.IsNotFound(errs[i]), "losers should report not found, got: %v", errs[i])
		}
	}
	require.Equal(t, 1, claimed, "exactly one concurrent caller should consume a single-use token")

	// The token is gone after being consumed.
	_, err = ds.FindPasswordResetByToken(ctx, raceToken)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func testPasswordResetTokenCaseSensitivity(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	users := createTestUsers(t, ds)

	// Token generated by RequestPasswordReset is base64url-encoded, so its
	// alphabet is case-sensitive. Lookups must match it byte-for-byte.
	token := "AbCdEfGhIjKlMnOpQrStUvWx" //nolint:gosec // G101: test token, not a real credential
	_, err := ds.NewPasswordResetRequest(ctx, &fleet.PasswordResetRequest{
		UserID: users[0].ID,
		Token:  token,
	})
	require.NoError(t, err)

	// The exact token matches.
	found, err := ds.FindPasswordResetByToken(ctx, token)
	require.NoError(t, err)
	require.NotZero(t, found.ID)

	// A case-mutated copy of the token must NOT match, and neither may one with a trailing space.
	for _, mutated := range []string{
		strings.ToLower(token),
		strings.ToUpper(token),
		"aBcDeFgHiJkLmNoPqRsTuVwX", // inverted case
		token + " ",
	} {
		found, err := ds.FindPasswordResetByToken(ctx, mutated)
		require.ErrorIs(t, err, sql.ErrNoRows)
		require.Nil(t, found)
	}
}

func testCleanupExpiredPasswordResetRequests(t *testing.T, ds *Datastore) {
	ctx := context.Background()

	stmt := `INSERT INTO password_reset_requests ( user_id, token_hash, expires_at)
			VALUES (?,?, DATE_ADD(CURRENT_TIMESTAMP, INTERVAL ? HOUR))`

	_, err := ds.writer(ctx).ExecContext(ctx, stmt, uint(1), fleetcrypto.HashToken("now"), 0)
	require.NoError(t, err)
	_, err = ds.writer(ctx).ExecContext(ctx, stmt, uint(1), fleetcrypto.HashToken("tomorrow"), 24)
	require.NoError(t, err)
	_, err = ds.writer(ctx).ExecContext(ctx, stmt, uint(1), fleetcrypto.HashToken("yesterday"), -24)
	require.NoError(t, err)

	var res1 [][]byte
	err = ds.writer(ctx).SelectContext(ctx, &res1, `SELECT token_hash FROM password_reset_requests`)
	require.NoError(t, err)
	require.Len(t, res1, 3)

	err = ds.CleanupExpiredPasswordResetRequests(ctx)
	require.NoError(t, err)

	var res2 [][]byte
	err = ds.writer(ctx).SelectContext(ctx, &res2, `SELECT token_hash FROM password_reset_requests`)
	require.NoError(t, err)
	require.Equal(t, [][]byte{fleetcrypto.HashToken("tomorrow")}, res2)
}
