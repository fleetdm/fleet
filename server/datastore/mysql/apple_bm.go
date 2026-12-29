package mysql

// Apple Business (ABM) tokens in the datastore.
//
// Belongs here: creating, reading, updating, and deleting tokens, the default token, the fleets a
// token assigns hosts to, and the terms expired and invalid flags.
//
// Does not belong here: the devices synced with a token (apple_mdm_dep.go).

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/jmoiron/sqlx"
)

func (ds *Datastore) SetABMTokenDefault(ctx context.Context, tokenID uint) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var found bool
		if err := sqlx.GetContext(ctx, tx, &found, "SELECT EXISTS(SELECT 1 FROM abm_tokens WHERE id = ?)", tokenID); err != nil {
			return ctxerr.Wrap(ctx, err, "checking if abm token exists")
		}
		if !found {
			return notFound("ABMToken").WithID(tokenID)
		}

		_, err := tx.ExecContext(ctx, "UPDATE abm_tokens SET is_default = IF(id = ?, 1, 0)", tokenID)
		return ctxerr.Wrap(ctx, err, "setting abm token default")
	})
}

func (ds *Datastore) ClearABMTokenDefault(ctx context.Context) error {
	var count int
	if err := sqlx.GetContext(ctx, ds.writer(ctx), &count, "SELECT COUNT(*) FROM abm_tokens"); err != nil {
		return ctxerr.Wrap(ctx, err, "counting abm tokens")
	}

	if count < 2 {
		// no-op for no or 1 token, as a sole token is always the default
		return nil
	}

	_, err := ds.writer(ctx).ExecContext(ctx, "UPDATE abm_tokens SET is_default = 0")
	return ctxerr.Wrap(ctx, err, "clearing abm token default")
}

func (ds *Datastore) SetABMTokenServerUUID(ctx context.Context, tokenID uint, serverUUID string) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var found bool
		if err := sqlx.GetContext(ctx, tx, &found, "SELECT EXISTS(SELECT 1 FROM abm_tokens WHERE id = ?)", tokenID); err != nil {
			return ctxerr.Wrap(ctx, err, "checking if abm token exists")
		}
		if !found {
			return notFound("ABMToken").WithID(tokenID)
		}

		_, err := tx.ExecContext(ctx, "UPDATE abm_tokens SET server_uuid = NULLIF(?, '') WHERE id = ?", serverUUID, tokenID)
		return ctxerr.Wrap(ctx, err, "setting abm token server UUID")
	})
}

func (ds *Datastore) GetABMTokenByOrgName(ctx context.Context, orgName string) (*fleet.ABMToken, error) {
	tok, err := ds.getABMToken(ctx, 0, orgName, "")
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get ABM token by org name")
	}

	return tok, nil
}

func (ds *Datastore) GetABMTokenByUniqueToken(ctx context.Context, uniqueToken string) (*fleet.ABMToken, error) {
	tok, err := ds.getABMToken(ctx, 0, "", uniqueToken)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get ABM token by unique token")
	}

	return tok, nil
}

func (ds *Datastore) SaveABMToken(ctx context.Context, tok *fleet.ABMToken) error {
	const stmt = `
UPDATE
	abm_tokens
SET
	organization_name = ?,
	apple_id = ?,
	terms_expired = ?,
	renew_at = ?,
	server_uuid = NULLIF(?, ''),
	token = ?,
	macos_default_team_id = ?,
	ios_default_team_id = ?,
	ipados_default_team_id = ?,
	tvos_default_team_id = ?,
	byod_default_team_id = ?
WHERE
	id = ?`

	doubleEncTok, err := encrypt(tok.EncryptedToken, ds.serverPrivateKey)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "encrypt with datastore.serverPrivateKey")
	}

	_, err = ds.writer(ctx).ExecContext(
		ctx,
		stmt,
		tok.OrganizationName,
		tok.AppleID,
		tok.TermsExpired,
		tok.RenewAt.UTC(),
		tok.ServerUUID,
		doubleEncTok,
		tok.MacOSDefaultTeamID,
		tok.IOSDefaultTeamID,
		tok.IPadOSDefaultTeamID,
		tok.TvOSDefaultTeamID,
		tok.BYODDefaultTeamID,
		tok.ID,
	)
	return ctxerr.Wrap(ctx, err, "updating abm_token")
}

func (ds *Datastore) InsertABMToken(ctx context.Context, tok *fleet.ABMToken) (*fleet.ABMToken, error) {
	// Check that RenewAt is not zero
	if tok.RenewAt.IsZero() {
		return nil, ctxerr.New(ctx, "ABM token RenewAt date cannot be zero")
	}

	const stmt = `
INSERT INTO
	abm_tokens
	(organization_name, apple_id, terms_expired, renew_at, token, server_uuid, is_default, enrollment_url_token, macos_default_team_id, ios_default_team_id, ipados_default_team_id, tvos_default_team_id, byod_default_team_id)
VALUES (?, ?, ?, ?, ?, NULLIF(?, ''), ?, ?, ?, ?, ?, ?, ?)
`
	doubleEncTok, err := encrypt(tok.EncryptedToken, ds.serverPrivateKey)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "encrypt abm_token with datastore.serverPrivateKey")
	}

	urlToken, err := fleet.GenerateRandom32ByteEntropyURLSafeToken()
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "generating random token for ABM enrollment URL")
	}

	if err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// Only the first ABM token inserted is default.
		var count int
		if err := tx.QueryRowxContext(ctx, "SELECT COUNT(*) FROM abm_tokens").Scan(&count); err != nil {
			return ctxerr.Wrap(ctx, err, "counting abm_tokens")
		}

		tok.IsDefault = count == 0
		res, err := tx.ExecContext(
			ctx,
			stmt,
			tok.OrganizationName,
			tok.AppleID,
			tok.TermsExpired,
			tok.RenewAt,
			doubleEncTok,
			tok.ServerUUID,
			tok.IsDefault,
			urlToken,
			tok.MacOSDefaultTeamID,
			tok.IOSDefaultTeamID,
			tok.IPadOSDefaultTeamID,
			tok.TvOSDefaultTeamID,
			tok.BYODDefaultTeamID,
		)
		if err != nil {
			if IsDuplicate(err) {
				return &fleet.ConflictError{
					Message: fmt.Sprintf("An Apple Business Manager connection already exists for '%s'.", tok.OrganizationName),
				}
			}
			return ctxerr.Wrap(ctx, err, "inserting abm_token")
		}

		tokenID, _ := res.LastInsertId()
		tok.ID = uint(tokenID) //nolint:gosec // dismiss G115
		return nil
	}); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "inserting abm_token with retry")
	}

	cfg, err := ds.AppConfig(ctx)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get app config")
	}

	url, err := apple_mdm.ResolveAppleMDMURL(cfg.MDMUrl())
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting ABM token MDM server url")
	}

	tok.MDMServerURL = url

	return tok, nil
}

func (ds *Datastore) ListABMTokens(ctx context.Context) ([]*fleet.ABMToken, error) {
	stmt := `
SELECT
	abt.id,
	abt.organization_name,
	abt.apple_id,
	abt.terms_expired,
	abt.token_invalid,
	COALESCE(abt.server_uuid, '') AS server_uuid,
	abt.is_default,
	abt.renew_at,
	abt.token,
	abt.enrollment_url_token,
	abt.macos_default_team_id,
	abt.ios_default_team_id,
	abt.ipados_default_team_id,
	abt.tvos_default_team_id,
	abt.byod_default_team_id,
	COALESCE(t1.name, :no_team) as macos_team,
	COALESCE(t2.name, :no_team) as ios_team,
	COALESCE(t3.name, :no_team) as ipados_team,
	COALESCE(t5.name, :no_team) as tvos_team,
	COALESCE(t4.name, :no_team) as byod_team
FROM
	abm_tokens abt
LEFT OUTER JOIN
	teams t1 ON t1.id = abt.macos_default_team_id
LEFT OUTER JOIN
	teams t2 ON t2.id = abt.ios_default_team_id
LEFT OUTER JOIN
	teams t3 ON t3.id = abt.ipados_default_team_id
LEFT OUTER JOIN
	teams t4 ON t4.id = abt.byod_default_team_id
LEFT OUTER JOIN
	teams t5 ON t5.id = abt.tvos_default_team_id

	`

	stmt, args, err := sqlx.Named(stmt, map[string]any{"no_team": fleet.DisplayNameNoTeam})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build list ABM tokens query from named args")
	}

	var tokens []*fleet.ABMToken
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &tokens, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list ABM tokens")
	}

	cfg, err := ds.AppConfig(ctx)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get app config")
	}

	url, err := apple_mdm.ResolveAppleMDMURL(cfg.MDMUrl())
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting ABM token MDM server url")
	}

	for _, tok := range tokens {
		tok.MDMServerURL = url

		tok.PopulateTeams()

		// decrypt the token with the serverPrivateKey, the resulting value will be
		// the token still encrypted, but just with the ABM cert and key (it is that
		// encrypted value that is stored with another layer of encryption with the
		// serverPrivateKey).
		decrypted, err := decrypt(tok.EncryptedToken, ds.serverPrivateKey)
		if err != nil {
			return nil, ctxerr.Wrapf(ctx, err, "decrypting abm token with datastore.serverPrivateKey")
		}
		tok.EncryptedToken = decrypted
	}

	return tokens, nil
}

func (ds *Datastore) DeleteABMToken(ctx context.Context, tokenID uint) error {
	const stmt = `
DELETE FROM
	abm_tokens
WHERE ID = ?
		`

	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		if _, err := tx.ExecContext(ctx, stmt, tokenID); err != nil {
			return err
		}

		var count int
		if err := tx.QueryRowxContext(ctx, "SELECT COUNT(*) FROM abm_tokens").Scan(&count); err != nil {
			return err
		}
		if count != 1 {
			return nil
		}

		_, err := tx.ExecContext(ctx, "UPDATE abm_tokens SET is_default = 1")
		return err
	})
	return ctxerr.Wrap(ctx, err, "deleting ABM token")
}

func (ds *Datastore) GetABMTokenByID(ctx context.Context, tokenID uint) (*fleet.ABMToken, error) {
	tok, err := ds.getABMToken(ctx, tokenID, "", "")
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get ABM token by id")
	}

	return tok, nil
}

func (ds *Datastore) getABMToken(ctx context.Context, tokenID uint, orgName string, uniqueToken string) (*fleet.ABMToken, error) {
	stmt := `
SELECT
	abt.id,
	abt.organization_name,
	abt.apple_id,
	abt.terms_expired,
	abt.token_invalid,
	COALESCE(abt.server_uuid, '') AS server_uuid,
	abt.is_default,
	abt.renew_at,
	abt.token,
	abt.enrollment_url_token,
	abt.macos_default_team_id,
	abt.ios_default_team_id,
	abt.ipados_default_team_id,
	abt.tvos_default_team_id,
	abt.byod_default_team_id,
	COALESCE(t1.name, :no_team) as macos_team,
	COALESCE(t2.name, :no_team) as ios_team,
	COALESCE(t3.name, :no_team) as ipados_team,
	COALESCE(t5.name, :no_team) as tvos_team,
	COALESCE(t4.name, :no_team) as byod_team
FROM
	abm_tokens abt
LEFT OUTER JOIN
	teams t1 ON t1.id = abt.macos_default_team_id
LEFT OUTER JOIN
	teams t2 ON t2.id = abt.ios_default_team_id
LEFT OUTER JOIN
	teams t3 ON t3.id = abt.ipados_default_team_id
LEFT OUTER JOIN
	teams t4 ON t4.id = abt.byod_default_team_id
LEFT OUTER JOIN
	teams t5 ON t5.id = abt.tvos_default_team_id
%s
	`

	stmt, args, err := sqlx.Named(stmt, map[string]any{"no_team": fleet.DisplayNameNoTeam})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build list ABM tokens query from named args")
	}

	var ident any = orgName
	clause := "WHERE abt.organization_name = ?"
	if tokenID != 0 {
		clause = "WHERE abt.id = ?"
		ident = tokenID
	} else if uniqueToken != "" {
		clause = "WHERE abt.enrollment_url_token = ?"
		ident = uniqueToken
	}

	stmt = fmt.Sprintf(stmt, clause)

	args = append(args, ident)

	var tok fleet.ABMToken
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &tok, stmt, args...); err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("ABMToken"))
		}

		return nil, ctxerr.Wrap(ctx, err, "get ABM token")
	}

	// decrypt the token with the serverPrivateKey, the resulting value will be
	// the token still encrypted, but just with the ABM cert and key (it is that
	// encrypted value that is stored with another layer of encryption with the
	// serverPrivateKey).
	decrypted, err := decrypt(tok.EncryptedToken, ds.serverPrivateKey)
	if err != nil {
		return nil, ctxerr.Wrapf(ctx, err, "decrypting abm token with datastore.serverPrivateKey")
	}
	tok.EncryptedToken = decrypted

	cfg, err := ds.AppConfig(ctx)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get app config")
	}

	url, err := apple_mdm.ResolveAppleMDMURL(cfg.MDMUrl())
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting ABM token MDM server url")
	}

	tok.MDMServerURL = url

	tok.PopulateTeams()

	return &tok, nil
}

func (ds *Datastore) GetABMTokenCount(ctx context.Context) (int, error) {
	var count int
	const countStmt = `SELECT COUNT(*) FROM abm_tokens`

	if err := sqlx.GetContext(ctx, ds.reader(ctx), &count, countStmt); err != nil {
		return 0, ctxerr.Wrap(ctx, err, "counting existing ABM tokens")
	}

	return count, nil
}

func (ds *Datastore) SetABMTokenTermsExpiredForOrgName(ctx context.Context, orgName string, expired bool) (wasSet bool, err error) {
	const stmt = `UPDATE abm_tokens SET terms_expired = ? WHERE organization_name = ? AND terms_expired != ?`
	res, err := ds.writer(ctx).ExecContext(ctx, stmt, expired, orgName, expired)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "update abm_tokens terms_expired")
	}
	affRows, _ := res.RowsAffected()

	if affRows > 0 {
		// if it did update the row, then the previous value was the opposite of
		// expired
		wasSet = !expired
	} else {
		// if it did not update any row, then the previous value was the same
		wasSet = expired
	}
	return wasSet, nil
}

func (ds *Datastore) SetABMTokenInvalidForOrgName(ctx context.Context, orgName string, invalid bool) (wasSet bool, err error) {
	const stmt = `UPDATE abm_tokens SET token_invalid = ? WHERE organization_name = ? AND token_invalid != ?`
	res, err := ds.writer(ctx).ExecContext(ctx, stmt, invalid, orgName, invalid)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "update abm_tokens token_invalid")
	}
	affRows, _ := res.RowsAffected()

	if affRows > 0 {
		// if it did update the row, then the previous value was the opposite of
		// invalid
		wasSet = !invalid
	} else {
		// if it did not update any row, then the previous value was the same
		wasSet = invalid
	}
	return wasSet, nil
}

func (ds *Datastore) IsABMTokenInvalidForOrgName(ctx context.Context, orgName string) (bool, error) {
	const stmt = `SELECT token_invalid FROM abm_tokens WHERE organization_name = ?`

	var invalid bool
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &invalid, stmt, orgName); err != nil {
		if err == sql.ErrNoRows {
			return false, ctxerr.Wrap(ctx, notFound("ABMToken"))
		}
		return false, ctxerr.Wrap(ctx, err, "get abm_tokens token_invalid")
	}
	return invalid, nil
}

func (ds *Datastore) CountABMTokensWithTermsExpired(ctx context.Context) (int, error) {
	// The expectation is that abm_tokens will have few rows (we don't even
	// support pagination on the "list ABM tokens" endpoint), so this query
	// should be very fast even without index on terms_expired.
	const stmt = `SELECT COUNT(*) FROM abm_tokens WHERE terms_expired = 1`

	var count int
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &count, stmt); err != nil {
		return 0, ctxerr.Wrap(ctx, err, "count ABM tokens with terms expired")
	}
	return count, nil
}

func (ds *Datastore) GetABMTokenOrgNamesAssociatedWithTeam(ctx context.Context, teamID *uint) ([]string, error) {
	stmt := `
SELECT DISTINCT
	abmt.organization_name
FROM
	abm_tokens abmt
	JOIN host_dep_assignments hda ON hda.abm_token_id = abmt.id
	JOIN hosts h ON hda.host_id = h.id
WHERE
	%s
UNION
SELECT DISTINCT
	abmt.organization_name
FROM
	abm_tokens abmt
WHERE
	%s
`
	var args []any
	teamFilter := `h.team_id IS NULL`
	abmtFilter := `abmt.macos_default_team_id IS NULL OR abmt.ios_default_team_id IS NULL OR abmt.ipados_default_team_id IS NULL OR abmt.tvos_default_team_id IS NULL OR abmt.byod_default_team_id IS NULL`
	if teamID != nil {
		teamFilter = `h.team_id = ?`
		abmtFilter = `abmt.macos_default_team_id = ? OR abmt.ios_default_team_id = ? OR abmt.ipados_default_team_id = ? OR abmt.tvos_default_team_id = ? OR abmt.byod_default_team_id = ?`
		args = append(args, *teamID, *teamID, *teamID, *teamID, *teamID, *teamID)
	}

	stmt = fmt.Sprintf(stmt, teamFilter, abmtFilter)

	var orgNames []string
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &orgNames, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting org names for team from db")
	}

	return orgNames, nil
}

func (ds *Datastore) GetABMTokenOrgNamesAssociatedByDefaultTeams(ctx context.Context, teamID *uint) ([]string, error) {
	if teamID == nil {
		// This should never be called with a nil teamID, as its primary purpose is to handle cleaning up team references
		return nil, ctxerr.New(ctx, "teamID is required")
	}

	var orgNames []string
	const stmt = `
	SELECT organization_name
		FROM abm_tokens
	WHERE macos_default_team_id = ? OR ios_default_team_id = ? OR ipados_default_team_id = ? OR tvos_default_team_id = ? OR byod_default_team_id = ?
	`
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &orgNames, stmt, *teamID, *teamID, *teamID, *teamID, *teamID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting ABM token org names associated by default teams")
	}

	return orgNames, nil
}
