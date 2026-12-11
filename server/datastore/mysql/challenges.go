package mysql

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"
	"github.com/jmoiron/sqlx"
)

// NewChallenge generates a random, base64-encoded challenge for the given scope and inserts it into the challenges
// table. It returns the generated challenge or an error if the insertion fails.
func (ds *Datastore) NewChallenge(ctx context.Context, scope fleet.ChallengeScope) (string, error) {
	return newChallenge(ctx, ds.writer(ctx), scope)
}

// newChallenge is a helper that generates and inserts a challenge using the provided executor.
// This allows challenge creation within transactions.
func newChallenge(ctx context.Context, exec sqlx.ExecerContext, scope fleet.ChallengeScope) (string, error) {
	key := make([]byte, 24)
	_, err := rand.Read(key)
	if err != nil {
		return "", err
	}
	challenge := base64.URLEncoding.EncodeToString(key)
	_, err = exec.ExecContext(ctx, `INSERT INTO challenges (challenge_hash, host_uuid, profile_uuid, ca_name) VALUES (?, ?, ?, ?)`,
		fleetcrypto.HashToken(challenge), scope.HostUUID, scope.ProfileUUID, scope.CAName)
	if err != nil {
		return "", err
	}
	return challenge, nil
}

// ConsumeChallenge checks if a valid challenge exists in the challenges table for the given scope and deletes it if it
// does. The error will include sql.ErrNoRows if the challenge is not found, is expired, or was created for a different
// scope. A challenge presented for a different scope is left in place, so only its own delivery can use it up.
func (ds *Datastore) ConsumeChallenge(ctx context.Context, challenge string, scope fleet.ChallengeScope) error {
	if challenge == "" {
		// no challenge provided, treat as invalid
		return ctxerr.Wrap(ctx, sql.ErrNoRows, "consume challenge called with empty challenge")
	}
	if scope.HostUUID == "" || scope.ProfileUUID == "" {
		// Also keeps rows written without a scope from ever matching.
		return ctxerr.Wrap(ctx, sql.ErrNoRows, "consume challenge called without a host and profile")
	}
	challengeHash := fleetcrypto.HashToken(challenge)
	// use transaction to ensure atomicity of the challenge check and deletion
	var valid bool
	// msg will hold the reason for invalidation if applicable because any transaction err means
	// we want to retry/rollback, rather when we want to return a validation error to the caller
	var msg string
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// check if matching challenge exists and retrieve its creation time
		var createdAt time.Time
		const selectStmt = `SELECT created_at FROM challenges WHERE challenge_hash = ? AND host_uuid = ? AND profile_uuid = ? AND ca_name = ?`
		if err := sqlx.GetContext(ctx, tx, &createdAt, selectStmt, challengeHash, scope.HostUUID, scope.ProfileUUID, scope.CAName); err != nil {
			if err == sql.ErrNoRows {
				// invalid, challenge not found
				msg = "challenge not found"
				return nil
			}
			// some other error, return it
			return ctxerr.Wrap(ctx, err, "get challenge")
		}
		// delete challenge regardless of validity
		r, err := tx.ExecContext(ctx, `DELETE FROM challenges WHERE challenge_hash = ?`, challengeHash)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "delete challenge")
		}
		if rowCt, _ := r.RowsAffected(); rowCt < 1 {
			// unlikely to happen since just checked existence and we're in a transaction,
			// but we'll treat as invalid so we log as error for debugging purposes just in case
			msg = "challenge not found for deletion"
			return nil
		}
		// check expiry
		if time.Since(createdAt) <= fleet.OneTimeChallengeTTL {
			valid = true
		} else {
			msg = "challenge expired"
		}
		return nil
	})

	switch {
	case err != nil:
		// if we encountered an error during the transaction, return it
		return ctxerr.Wrap(ctx, err, "consume challenge transaction")
	case valid:
		// challenge consumed successfully
		return nil
	default:
		// challenge was invalid or expired, treat as not found
		return ctxerr.Wrap(ctx, sql.ErrNoRows, msg)
	}
}

// CleanupExpiredChallenges removes expired challenges from the challenges table.
func (ds *Datastore) CleanupExpiredChallenges(ctx context.Context) (int64, error) {
	res, err := ds.writer(ctx).ExecContext(ctx, `DELETE FROM challenges WHERE created_at < ?`, time.Now().Add(-fleet.OneTimeChallengeTTL))
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "cleanup expired challenges")
	}
	rowCt, _ := res.RowsAffected()

	return rowCt, nil
}
