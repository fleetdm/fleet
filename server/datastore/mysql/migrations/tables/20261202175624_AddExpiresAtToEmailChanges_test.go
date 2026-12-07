package tables

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestUp_20261202175624(t *testing.T) {
	db := applyUpToPrev(t)

	userID := execNoErrLastID(t, db,
		`INSERT INTO users (name, email, password, salt) VALUES ('Email Changer', 'changer@example.com', 'pw', 'salt')`)
	execNoErr(t, db, `INSERT INTO email_changes (user_id, token, new_email) VALUES (?, 'pre-existing-token', 'new@example.com')`, userID)

	applyNext(t, db)

	var count int
	require.NoError(t, db.Get(&count, `SELECT COUNT(*) FROM email_changes`))
	require.Zero(t, count, "pending email changes without a known age must not survive the migration")

	execNoErr(t, db, `INSERT INTO email_changes (user_id, token, new_email, expires_at) VALUES (?, 'new-token', 'new@example.com', DATE_ADD(NOW(6), INTERVAL 1 DAY))`, userID)
	var expiresAt time.Time
	require.NoError(t, db.Get(&expiresAt, `SELECT expires_at FROM email_changes WHERE token = 'new-token'`))
	require.WithinDuration(t, time.Now().Add(24*time.Hour), expiresAt, time.Minute)
}
