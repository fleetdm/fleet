package mysql

import (
	"context"
	"database/sql"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/jmoiron/sqlx"
)

const EmailChangeTokenDuration = 24 * time.Hour

func (ds *Datastore) PendingEmailChange(ctx context.Context, uid uint, newEmail, token string) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// Only the most recently requested change can be confirmed.
		if err := deletePendingEmailChanges(ctx, tx, uid); err != nil {
			return err
		}

		sqlStatement := `
    INSERT INTO email_changes (
      user_id,
      token,
      new_email,
      expires_at
    ) VALUES( ?, ?, ?, DATE_ADD(NOW(6), INTERVAL ? SECOND) )
  `
		if _, err := tx.ExecContext(ctx, sqlStatement, uid, token, newEmail, EmailChangeTokenDuration.Seconds()); err != nil {
			return ctxerr.Wrap(ctx, err, "inserting email change record")
		}
		return nil
	})
}

func (ds *Datastore) DeletePendingEmailChanges(ctx context.Context, userID uint) error {
	return deletePendingEmailChanges(ctx, ds.writer(ctx), userID)
}

func deletePendingEmailChanges(ctx context.Context, db sqlx.ExecerContext, userID uint) error {
	if _, err := db.ExecContext(ctx, `DELETE FROM email_changes WHERE user_id = ?`, userID); err != nil {
		return ctxerr.Wrap(ctx, err, "deleting email change records for user")
	}
	return nil
}

// ConfirmPendingEmailChange finds email change record, updates user with new email,
// then deletes change record if everything succeeds.
func (ds *Datastore) ConfirmPendingEmailChange(ctx context.Context, id uint, token string) (newEmail string, err error) {
	changeRecord := struct {
		ID       uint
		UserID   uint `db:"user_id"`
		Token    string
		NewEmail string `db:"new_email"`
	}{}

	err = ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// Locked so a concurrent password change or newer request can't delete the token between this
		// read and the email update, which would let a revoked change still apply.
		err := sqlx.GetContext(ctx, tx, &changeRecord, `
			SELECT id, user_id, token, new_email FROM email_changes
			WHERE token = ? AND user_id = ? AND NOW(6) < expires_at
			FOR UPDATE`,
			token, id)
		if err != nil {
			if err == sql.ErrNoRows {
				return ctxerr.Wrap(ctx, notFound("email change with token"))
			}
			return ctxerr.Wrap(ctx, err, "email change")
		}

		query := `
    		UPDATE users SET
      			email = ?
    		WHERE id = ?
  `
		results, err := tx.ExecContext(ctx, query, changeRecord.NewEmail, changeRecord.UserID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "updating user's email")
		}

		rowsAffected, err := results.RowsAffected()
		if err != nil {
			return ctxerr.Wrap(ctx, err, "fetching affected rows updating user's email")
		}
		if rowsAffected == 0 {
			return ctxerr.Wrap(ctx, notFound("User").WithID(changeRecord.UserID))
		}

		_, err = tx.ExecContext(ctx, "DELETE FROM email_changes WHERE id = ?", changeRecord.ID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "deleting email change")
		}

		return nil
	})

	if err != nil {
		return "", err
	}

	return changeRecord.NewEmail, nil
}

func (ds *Datastore) CleanupExpiredEmailChanges(ctx context.Context) error {
	if _, err := ds.writer(ctx).ExecContext(ctx, `DELETE FROM email_changes WHERE NOW(6) >= expires_at`); err != nil {
		return ctxerr.Wrap(ctx, err, "cleaning up expired email changes")
	}
	return nil
}
