package mysql

// One-time challenges for Apple MDM enrollment in the datastore.
//
// Belongs here: creating, reading, consuming, and cleaning up account-driven (ADUE) enrollment
// challenges, DEP enrollment challenges, and SCEP challenges.
//
// Does not belong here: the enrollment itself (apple_mdm_enrollment.go), and challenges for
// certificate authorities other than Fleet's Apple SCEP (challenges.go).

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"

	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/jmoiron/sqlx"
)

func (ds *Datastore) InsertADUEEnrollmentChallenge(ctx context.Context, abmTokenID *uint, idpAccountUUID string, expiration time.Duration) (challenge string, err error) {
	if expiration.Seconds() <= 0 {
		return "", ctxerr.New(ctx, "challenge expiration must be greater than zero")
	}

	if idpAccountUUID == "" {
		return "", ctxerr.New(ctx, "idp account uuid is required")
	}

	challengeBytes, err := fleet.GenerateRandom32ByteEntropyURLSafeToken()
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "generating ADUE enrollment challenge")
	}
	challenge = string(challengeBytes)

	expireAt := time.Now().Add(expiration)
	const stmt = `INSERT INTO mdm_adue_enrollment_challenges (challenge_hash, abm_token_id, idp_account_uuid, expires_at) VALUES (?, ?, ?, ?)`
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, fleetcrypto.HashToken(challenge), abmTokenID, idpAccountUUID, expireAt); err != nil {
		return "", ctxerr.Wrap(ctx, err, "inserting ADUE enrollment challenge")
	}

	return challenge, nil
}

func (ds *Datastore) GetADUEEnrollmentChallenge(ctx context.Context, challenge string) (*fleet.ADUEEnrollmentChallenge, error) {
	const stmt = `SELECT id, abm_token_id, idp_account_uuid, expires_at, used_at FROM mdm_adue_enrollment_challenges WHERE challenge_hash = ?`
	var adueChallenge fleet.ADUEEnrollmentChallenge
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &adueChallenge, stmt, fleetcrypto.HashToken(challenge)); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("ADUEEnrollmentChallenge"))
		}
		return nil, ctxerr.Wrap(ctx, err, "getting ADUE enrollment challenge with lock")
	}
	return &adueChallenge, nil
}

func (ds *Datastore) getADUEEnrollmentChallengeForWrite(ctx context.Context, tx sqlx.QueryerContext, challenge string) (*fleet.ADUEEnrollmentChallenge, error) {
	const stmt = `SELECT id, abm_token_id, idp_account_uuid, expires_at, used_at FROM mdm_adue_enrollment_challenges WHERE challenge_hash = ? FOR UPDATE`
	var adueChallenge fleet.ADUEEnrollmentChallenge
	if err := sqlx.GetContext(ctx, tx, &adueChallenge, stmt, fleetcrypto.HashToken(challenge)); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("ADUEEnrollmentChallenge"))
		}
		return nil, ctxerr.Wrap(ctx, err, "getting ADUE enrollment challenge with lock")
	}
	return &adueChallenge, nil
}

func (ds *Datastore) ConsumeADUEEnrollmentChallenge(ctx context.Context, challenge string) (*fleet.ADUEEnrollmentChallenge, error) {
	var enrollChallenge *fleet.ADUEEnrollmentChallenge
	err := ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		chall, err := ds.getADUEEnrollmentChallengeForWrite(ctx, tx, challenge)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "fetching account driven enrollment challenge")
		}

		if chall == nil {
			// It should not be nil, as that would have produced an error, but better safe than sorry.
			return ctxerr.New(ctx, "account driven enrollment challenge not found")
		}

		enrollChallenge = chall

		if enrollChallenge.UsedAt != nil {
			return &fleet.BadRequestError{
				Message: "account driven enrollment challenge can only be used once",
			}
		}

		if time.Now().After(enrollChallenge.ExpiresAt) {
			return &fleet.BadRequestError{
				Message: "account driven enrollment challenge has expired",
			}
		}
		const stmt = `UPDATE mdm_adue_enrollment_challenges SET used_at = NOW() WHERE id = ? AND used_at IS NULL`
		if _, err := tx.ExecContext(ctx, stmt, enrollChallenge.ID); err != nil {
			return ctxerr.Wrap(ctx, err, "consuming ADUE enrollment challenge")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return enrollChallenge, nil
}

func (ds *Datastore) CleanupExpiredADUEEnrollmentChallenges(ctx context.Context) error {
	const stmt = `DELETE FROM mdm_adue_enrollment_challenges WHERE expires_at < NOW() - INTERVAL 24 HOUR`
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt); err != nil {
		return ctxerr.Wrap(ctx, err, "cleaning up expired ADUE enrollment challenges")
	}
	return nil
}

func (ds *Datastore) InsertMDMAppleDEPEnrollmentChallenge(ctx context.Context, idpAccountUUID, hardwareSerial, hostUUID string, expiration time.Duration) (string, error) {
	if expiration <= 0 {
		return "", ctxerr.New(ctx, "challenge expiration must be greater than zero")
	}
	if idpAccountUUID == "" || hardwareSerial == "" || hostUUID == "" {
		return "", ctxerr.New(ctx, "idp account uuid, hardware serial and host uuid are required")
	}

	challengeBytes, err := fleet.GenerateRandom32ByteEntropyURLSafeToken()
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "generating automatic enrollment challenge")
	}
	challenge := string(challengeBytes)

	const stmt = `
INSERT INTO mdm_apple_dep_enrollment_challenges
	(challenge_hash, idp_account_uuid, hardware_serial, host_uuid, expires_at)
VALUES
	(?, ?, ?, ?, NOW(6) + INTERVAL ? MICROSECOND)`
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, fleetcrypto.HashToken(challenge), idpAccountUUID, hardwareSerial, hostUUID, expiration.Microseconds()); err != nil {
		return "", ctxerr.Wrap(ctx, err, "inserting automatic enrollment challenge")
	}
	return challenge, nil
}

func (ds *Datastore) GetMDMAppleDEPEnrollmentChallenge(ctx context.Context, challenge string) (*fleet.MDMAppleDEPEnrollmentChallenge, error) {
	return getMDMAppleDEPEnrollmentChallengeDB(ctx, ds.reader(ctx), challenge)
}

func getMDMAppleDEPEnrollmentChallengeDB(ctx context.Context, q sqlx.QueryerContext, challenge string) (*fleet.MDMAppleDEPEnrollmentChallenge, error) {
	const stmt = `
SELECT id, idp_account_uuid, hardware_serial, host_uuid, expires_at, used_at
FROM mdm_apple_dep_enrollment_challenges
WHERE challenge_hash = ?`
	var chal fleet.MDMAppleDEPEnrollmentChallenge
	if err := sqlx.GetContext(ctx, q, &chal, stmt, fleetcrypto.HashToken(challenge)); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("MDMAppleDEPEnrollmentChallenge"))
		}
		return nil, ctxerr.Wrap(ctx, err, "get automatic enrollment challenge")
	}
	return &chal, nil
}

func (ds *Datastore) ConsumeMDMAppleDEPEnrollmentChallenge(ctx context.Context, challenge string) (*fleet.MDMAppleDEPEnrollmentChallenge, error) {
	// A single conditional UPDATE decides which of several concurrent
	// redemptions gets the challenge.
	const stmt = `
UPDATE mdm_apple_dep_enrollment_challenges
SET used_at = NOW(6)
WHERE challenge_hash = ? AND used_at IS NULL AND expires_at > NOW(6)`
	res, err := ds.writer(ctx).ExecContext(ctx, stmt, fleetcrypto.HashToken(challenge))
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "consume automatic enrollment challenge")
	}
	consumed, err := res.RowsAffected()
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "consume automatic enrollment challenge rows affected")
	}

	chal, err := getMDMAppleDEPEnrollmentChallengeDB(ctx, ds.writer(ctx), challenge)
	if err != nil {
		return nil, err
	}
	if consumed == 0 {
		reason := "expired"
		if chal.UsedAt != nil {
			reason = "already used"
		}
		return nil, ctxerr.Wrap(ctx, notFound("MDMAppleDEPEnrollmentChallenge"), "automatic enrollment challenge "+reason)
	}
	return chal, nil
}

func (ds *Datastore) CleanupExpiredMDMAppleDEPEnrollmentChallenges(ctx context.Context) error {
	const stmt = `DELETE FROM mdm_apple_dep_enrollment_challenges WHERE expires_at < NOW(6) - INTERVAL 24 HOUR`
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt); err != nil {
		return ctxerr.Wrap(ctx, err, "cleaning up expired automatic enrollment challenges")
	}
	return nil
}

func (ds *Datastore) NewAppleSCEPChallenge(ctx context.Context, info fleet.AppleSCEPChallengeInfo, ttl time.Duration) (string, error) {
	// The serial and UUID come from the device's MachineInfo, whose signature doesn't vouch for them, and the
	// enrollment certificate is bound to them. Don't issue one for the serial of a host enrolled under another UUID.
	if serial, uuid := ptr.ValOrZero(info.Serial), ptr.ValOrZero(info.UUID); serial != "" && uuid != "" {
		enrolledUUID, err := enrolledUUIDForSerial(ctx, ds.writer(ctx), serial, uuid)
		if err != nil {
			return "", err
		}
		if enrolledUUID != "" {
			ds.logger.InfoContext(ctx, "refusing Apple SCEP challenge: serial is enrolled under another UUID",
				"purpose", info.Purpose, "serial", serial, "claimed_uuid", uuid, "enrolled_uuid", enrolledUUID)
			return "", ctxerr.Wrap(ctx, errSerialEnrolledUnderAnotherUUID())
		}
	}
	return newAppleSCEPChallengeDB(ctx, ds.writer(ctx), ds.serverPrivateKey, info, ttl)
}

func newAppleSCEPChallengeDB(ctx context.Context, q sqlx.ExecerContext, key string, info fleet.AppleSCEPChallengeInfo, ttl time.Duration) (string, error) {
	if ttl <= 0 {
		return "", ctxerr.New(ctx, "challenge ttl must be greater than zero")
	}
	challenge, err := fleet.GenerateRandom32ByteEntropyURLSafeToken()
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "generating apple scep challenge")
	}
	if err := insertSCEPChallengeDB(ctx, q, key, string(challenge), info, ttl); err != nil {
		return "", err
	}
	return string(challenge), nil
}

// insertSCEPChallengeDB stores the challenge's hash for lookups and an encrypted copy so it can be
// handed out again while unconsumed (see findOrCreateSCEPChallengeDB).
func insertSCEPChallengeDB(ctx context.Context, q sqlx.ExecerContext, key, challenge string, info fleet.AppleSCEPChallengeInfo, ttl time.Duration) error {
	encrypted, err := fleetcrypto.Encrypt([]byte(challenge), key)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "encrypt scep challenge")
	}
	_, err = q.ExecContext(ctx, `INSERT INTO mdm_apple_scep_challenges
		(challenge_hash, challenge_encrypted, purpose, host_uuid, hardware_serial, idp_account_uuid, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, NOW(6) + INTERVAL ? MICROSECOND)`,
		fleetcrypto.HashToken(challenge), encrypted, info.Purpose, info.UUID, info.Serial, info.IDPAccountUUID, ttl.Microseconds())
	return ctxerr.Wrap(ctx, err, "insert scep challenge")
}

// findOrCreateSCEPChallengeDB returns the host's unconsumed, unexpired challenge for purpose, creating one with
// newToken if there's none. Locking the challenges table alone doesn't serialize concurrent callers: two transactions
// that both find no row hold compatible gap locks and can both insert. The caller must lock a row that serializes calls
// for the host.
func findOrCreateSCEPChallengeDB(ctx context.Context, tx sqlx.ExtContext, key, hostUUID string, purpose fleet.AppleMDMCertPurpose,
	ttl time.Duration, newToken func() ([]byte, error),
) (string, error) {
	var encrypted []byte
	err := sqlx.GetContext(ctx, tx, &encrypted, `SELECT challenge_encrypted FROM mdm_apple_scep_challenges
		WHERE host_uuid = ? AND purpose = ? AND consumed_at IS NULL AND expires_at > NOW(6)
		ORDER BY id DESC LIMIT 1`, hostUUID, purpose)
	switch {
	case err == nil:
		// A copy that won't decrypt is an error: minting a replacement would leave two live challenges.
		challenge, err := fleetcrypto.Decrypt(encrypted, key)
		if err != nil {
			return "", ctxerr.Wrapf(ctx, err, "decrypt %s scep challenge", purpose)
		}
		return string(challenge), nil
	case !errors.Is(err, sql.ErrNoRows):
		return "", ctxerr.Wrapf(ctx, err, "getting %s scep challenge", purpose)
	}

	token, err := newToken()
	if err != nil {
		return "", ctxerr.Wrapf(ctx, err, "generating %s scep challenge", purpose)
	}
	info := fleet.AppleSCEPChallengeInfo{Purpose: purpose, UUID: &hostUUID}
	if err := insertSCEPChallengeDB(ctx, tx, key, string(token), info, ttl); err != nil {
		return "", err
	}
	return string(token), nil
}

// findOrCreateAppleEnrollmentSCEPChallenge returns the enrollment's unconsumed, unexpired challenge for purpose,
// creating one if there's none. enrollmentID is the enrollment's device channel ID.
func (ds *Datastore) findOrCreateAppleEnrollmentSCEPChallenge(ctx context.Context, enrollmentID string, purpose fleet.AppleMDMCertPurpose,
	ttl time.Duration, newToken func() ([]byte, error),
) (string, error) {
	var challenge string
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// Every enrollment has a nano_enrollments row keyed by exactly this ID, ADUE included.
		var lockedID string
		if err := sqlx.GetContext(ctx, tx, &lockedID, `SELECT id FROM nano_enrollments WHERE id = ? FOR UPDATE`, enrollmentID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ctxerr.Wrapf(ctx, notFound("NanoEnrollment").WithName(enrollmentID), "creating %s scep challenge", purpose)
			}
			return ctxerr.Wrapf(ctx, err, "locking nano enrollment for %s scep challenge", purpose)
		}
		var err error
		challenge, err = findOrCreateSCEPChallengeDB(ctx, tx, ds.serverPrivateKey, enrollmentID, purpose, ttl, newToken)
		return err
	})
	return challenge, err
}

func (ds *Datastore) ConsumeAppleSCEPChallenge(ctx context.Context, challenge string) (*fleet.AppleSCEPChallengeInfo, error) {
	if len(challenge) == 0 {
		return nil, fleet.NewInvalidArgumentError("challenge", "challenge cannot be empty")
	}

	challengeHash := fleetcrypto.HashToken(challenge)
	var info fleet.AppleSCEPChallengeInfo
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		rows, err := tx.ExecContext(ctx, `UPDATE mdm_apple_scep_challenges
			SET consumed_at = NOW(6)
			WHERE challenge_hash = ? AND purpose <> ? AND consumed_at IS NULL AND expires_at > NOW(6)
		`, challengeHash, fleet.ConditionalAccessSCEPChallengePurpose)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "consume apple scep challenge")
		}
		affected, err := rows.RowsAffected()
		if err != nil {
			return ctxerr.Wrap(ctx, err, "consume apple scep challenge")
		}
		if affected == 0 {
			return notFound("apple SCEP challenge")
		}

		err = sqlx.GetContext(ctx, tx, &info, `SELECT purpose, host_uuid, hardware_serial, idp_account_uuid FROM mdm_apple_scep_challenges WHERE challenge_hash = ?`, challengeHash)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "fetch apple scep challenge info")
		}
		return nil
	})

	return &info, err
}

func (ds *Datastore) SetAppleSCEPChallengeIssuedCert(ctx context.Context, challenge string, certSerial int64) error {
	_, err := ds.writer(ctx).ExecContext(ctx, `UPDATE mdm_apple_scep_challenges
		SET issued_cert_serial = ?
		WHERE challenge_hash = ? AND consumed_at IS NOT NULL AND issued_cert_serial IS NULL
	`, certSerial, fleetcrypto.HashToken(challenge))
	return ctxerr.Wrap(ctx, err, "set apple scep challenge issued cert")
}

func (ds *Datastore) CleanupAppleSCEPChallenges(ctx context.Context) error {
	const stmt = `DELETE FROM mdm_apple_scep_challenges
		WHERE consumed_at < NOW(6) - INTERVAL 7 DAY
		OR (consumed_at IS NULL AND expires_at < NOW(6) - INTERVAL 7 DAY)`
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt); err != nil {
		return ctxerr.Wrap(ctx, err, "cleaning up apple scep challenges")
	}
	return nil
}
