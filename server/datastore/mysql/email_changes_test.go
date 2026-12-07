package mysql

import (
	"context"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/ptr"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmailChanges(t *testing.T) {
	ds := CreateMySQLDS(t)

	cases := []struct {
		name string
		fn   func(t *testing.T, ds *Datastore)
	}{
		{"Confirm", testEmailChangesConfirm},
		{"Expiration", testEmailChangesExpiration},
		{"CleanupExpired", testEmailChangesCleanupExpired},
		{"NewRequestReplacesPending", testEmailChangesNewRequestReplacesPending},
		{"DeleteForUser", testEmailChangesDeleteForUser},
		{"ConfirmLosesToConcurrentRevocation", testEmailChangesConfirmLosesToConcurrentRevocation},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			defer TruncateTables(t, ds)
			c.fn(t, ds)
		})
	}
}

func testEmailChangesConfirm(t *testing.T, ds *Datastore) {
	user := &fleet.User{
		Password:   []byte("foobar"),
		Email:      "bob@bob.com",
		GlobalRole: ptr.String(fleet.RoleObserver),
	}
	user, err := ds.NewUser(context.Background(), user)
	require.Nil(t, err)
	err = ds.PendingEmailChange(context.Background(), user.ID, "xxxx@yyy.com", "abcd12345")
	require.Nil(t, err)
	newMail, err := ds.ConfirmPendingEmailChange(context.Background(), user.ID, "abcd12345")
	require.Nil(t, err)
	assert.Equal(t, "xxxx@yyy.com", newMail)
	user, err = ds.UserByID(context.Background(), user.ID)
	require.Nil(t, err)
	assert.Equal(t, "xxxx@yyy.com", user.Email)
	// this should fail because it doesn't exist
	_, err = ds.ConfirmPendingEmailChange(context.Background(), user.ID, "abcd12345")
	assert.NotNil(t, err)

	// test that wrong user can't confirm e-mail change
	err = ds.PendingEmailChange(context.Background(), user.ID, "other@bob.com", "uniquetoken")
	require.Nil(t, err)
	otheruser, err := ds.NewUser(context.Background(), &fleet.User{
		Password:   []byte("supersecret"),
		Email:      "other@bobcom",
		GlobalRole: ptr.String(fleet.RoleObserver),
	})
	require.Nil(t, err)
	_, err = ds.ConfirmPendingEmailChange(context.Background(), otheruser.ID, "uniquetoken")
	assert.NotNil(t, err)
}

func newEmailChangeTestUser(t *testing.T, ds *Datastore, email string) *fleet.User {
	user, err := ds.NewUser(t.Context(), &fleet.User{
		Password:   []byte("foobar"),
		Email:      email,
		GlobalRole: new(fleet.RoleObserver),
	})
	require.NoError(t, err)
	return user
}

func testEmailChangesExpiration(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := newEmailChangeTestUser(t, ds, "expiring@example.com")

	require.NoError(t, ds.PendingEmailChange(ctx, user.ID, "new@example.com", "fresh-token"))
	var expiresAt time.Time
	require.NoError(t, ds.writer(ctx).GetContext(ctx, &expiresAt, `SELECT expires_at FROM email_changes WHERE token = 'fresh-token'`))
	assert.WithinDuration(t, time.Now().Add(EmailChangeTokenDuration), expiresAt, time.Minute)

	cases := []struct {
		name        string
		timeLeft    time.Duration
		wantConfirm bool
	}{
		{"a minute left", time.Minute, true},
		{"expired a minute ago", -time.Minute, false},
		{"expired long ago", -30 * 24 * time.Hour, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			token := "token-" + c.name
			require.NoError(t, ds.PendingEmailChange(ctx, user.ID, "new@example.com", token))
			_, err := ds.writer(ctx).ExecContext(ctx,
				`UPDATE email_changes SET expires_at = DATE_ADD(NOW(6), INTERVAL ? SECOND) WHERE token = ?`,
				c.timeLeft.Seconds(), token)
			require.NoError(t, err)

			newEmail, err := ds.ConfirmPendingEmailChange(ctx, user.ID, token)
			if c.wantConfirm {
				require.NoError(t, err)
				assert.Equal(t, "new@example.com", newEmail)
				// Restore the email so the next case can request the same change.
				_, err = ds.writer(ctx).ExecContext(ctx, `UPDATE users SET email = ? WHERE id = ?`, user.Email, user.ID)
				require.NoError(t, err)
				return
			}

			require.True(t, fleet.IsNotFound(err), "expected not found, got: %v", err)
			reloaded, err := ds.UserByID(ctx, user.ID)
			require.NoError(t, err)
			assert.Equal(t, user.Email, reloaded.Email)
		})
	}
}

func testEmailChangesCleanupExpired(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	expiredUser := newEmailChangeTestUser(t, ds, "expired@example.com")
	pendingUser := newEmailChangeTestUser(t, ds, "pending@example.com")

	require.NoError(t, ds.PendingEmailChange(ctx, expiredUser.ID, "expired-new@example.com", "expired-token"))
	require.NoError(t, ds.PendingEmailChange(ctx, pendingUser.ID, "pending-new@example.com", "pending-token"))
	_, err := ds.writer(ctx).ExecContext(ctx,
		`UPDATE email_changes SET expires_at = DATE_SUB(NOW(6), INTERVAL 1 MINUTE) WHERE token = 'expired-token'`)
	require.NoError(t, err)

	require.NoError(t, ds.CleanupExpiredEmailChanges(ctx))

	var tokens []string
	require.NoError(t, ds.writer(ctx).SelectContext(ctx, &tokens,
		`SELECT token FROM email_changes WHERE token IN ('expired-token', 'pending-token')`))
	assert.Equal(t, []string{"pending-token"}, tokens)
}

func testEmailChangesNewRequestReplacesPending(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := newEmailChangeTestUser(t, ds, "requester@example.com")
	otherUser := newEmailChangeTestUser(t, ds, "bystander@example.com")

	require.NoError(t, ds.PendingEmailChange(ctx, otherUser.ID, "bystander-new@example.com", "bystander-token"))
	require.NoError(t, ds.PendingEmailChange(ctx, user.ID, "first@example.com", "first-token"))
	require.NoError(t, ds.PendingEmailChange(ctx, user.ID, "second@example.com", "second-token"))

	_, err := ds.ConfirmPendingEmailChange(ctx, user.ID, "first-token")
	require.True(t, fleet.IsNotFound(err), "expected not found, got: %v", err)

	newEmail, err := ds.ConfirmPendingEmailChange(ctx, user.ID, "second-token")
	require.NoError(t, err)
	assert.Equal(t, "second@example.com", newEmail)

	newEmail, err = ds.ConfirmPendingEmailChange(ctx, otherUser.ID, "bystander-token")
	require.NoError(t, err)
	assert.Equal(t, "bystander-new@example.com", newEmail)
}

func testEmailChangesDeleteForUser(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := newEmailChangeTestUser(t, ds, "cleared@example.com")
	otherUser := newEmailChangeTestUser(t, ds, "untouched@example.com")

	require.NoError(t, ds.PendingEmailChange(ctx, user.ID, "cleared-new@example.com", "cleared-token"))
	require.NoError(t, ds.PendingEmailChange(ctx, otherUser.ID, "untouched-new@example.com", "untouched-token"))

	require.NoError(t, ds.DeletePendingEmailChanges(ctx, user.ID))

	_, err := ds.ConfirmPendingEmailChange(ctx, user.ID, "cleared-token")
	require.True(t, fleet.IsNotFound(err), "expected not found, got: %v", err)

	newEmail, err := ds.ConfirmPendingEmailChange(ctx, otherUser.ID, "untouched-token")
	require.NoError(t, err)
	assert.Equal(t, "untouched-new@example.com", newEmail)
}

func testEmailChangesConfirmLosesToConcurrentRevocation(t *testing.T, ds *Datastore) {
	ctx := t.Context()
	user := newEmailChangeTestUser(t, ds, "raced@example.com")
	require.NoError(t, ds.PendingEmailChange(ctx, user.ID, "raced-new@example.com", "raced-token"))

	// Revoke without committing, so the confirmation has to wait on the token row.
	revokeTx, err := ds.writer(ctx).BeginTxx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = revokeTx.Rollback() }()
	require.NoError(t, deletePendingEmailChanges(ctx, revokeTx, user.ID))

	confirmErr := make(chan error, 1)
	go func() {
		_, err := ds.ConfirmPendingEmailChange(ctx, user.ID, "raced-token")
		confirmErr <- err
	}()
	// innodb_trx only refreshes when it hasn't been read for 100ms, so poll slower than that.
	require.Eventually(t, func() bool {
		var waiting int
		err := sqlx.GetContext(ctx, ds.writer(ctx), &waiting, `SELECT COUNT(*) FROM information_schema.innodb_trx WHERE trx_state = 'LOCK WAIT'`)
		return err == nil && waiting > 0
	}, 5*time.Second, 250*time.Millisecond)

	require.NoError(t, revokeTx.Commit())
	err = <-confirmErr
	require.True(t, fleet.IsNotFound(err), "expected not found, got: %v", err)

	user, err = ds.UserByID(ctx, user.ID)
	require.NoError(t, err)
	assert.Equal(t, "raced@example.com", user.Email)
}
