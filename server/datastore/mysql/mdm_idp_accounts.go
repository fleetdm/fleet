package mysql

// IdP accounts used in MDM enrollment in the datastore.
//
// Belongs here: creating and reading IdP accounts, and linking them to hosts on any platform.
//
// Does not belong here: legacy Apple enrollment references (apple_mdm_enrollment.go), and SCIM
// users (scim.go).

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"

	"github.com/jmoiron/sqlx"
)

func (ds *Datastore) InsertMDMIdPAccount(ctx context.Context, account *fleet.MDMIdPAccount) error {
	stmt := `
      INSERT INTO mdm_idp_accounts
        (uuid, username, fullname, email)
      VALUES
        (COALESCE(NULLIF(TRIM(?), ''), UUID()), ?, ?, ?)
      ON DUPLICATE KEY UPDATE
        username   = VALUES(username),
        fullname   = VALUES(fullname)`

	_, err := ds.writer(ctx).ExecContext(ctx, stmt, account.UUID, account.Username, account.Fullname, account.Email)
	return ctxerr.Wrap(ctx, err, "creating new MDM IdP account")
}

func (ds *Datastore) GetMDMIdPAccountByEmail(ctx context.Context, email string) (*fleet.MDMIdPAccount, error) {
	stmt := `SELECT uuid, username, fullname, email FROM mdm_idp_accounts WHERE email = ?`
	var acct fleet.MDMIdPAccount
	err := sqlx.GetContext(ctx, ds.reader(ctx), &acct, stmt, email)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("MDMIdPAccount").WithMessage(fmt.Sprintf("with email %s", email)))
		}
		return nil, ctxerr.Wrap(ctx, err, "select mdm_idp_accounts by email")
	}
	return &acct, nil
}

func (ds *Datastore) GetMDMIdPAccountByUUID(ctx context.Context, uuid string) (*fleet.MDMIdPAccount, error) {
	stmt := `SELECT uuid, username, fullname, email FROM mdm_idp_accounts WHERE uuid = ?`
	var acct fleet.MDMIdPAccount
	err := sqlx.GetContext(ctx, ds.reader(ctx), &acct, stmt, uuid)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("MDMIdPAccount").WithMessage(fmt.Sprintf("with uuid %s", uuid)))
		}
		return nil, ctxerr.Wrap(ctx, err, "select mdm_idp_accounts")
	}
	return &acct, nil
}

func (ds *Datastore) AssociateHostMDMIdPAccount(ctx context.Context, hostUUID, idpAcctUUID string) (string, error) {
	var previousAcctUUID string
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var err error
		previousAcctUUID, err = associateHostMDMIdPAccountDB(ctx, tx, hostUUID, idpAcctUUID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "associate host mdm idp account")
		}

		// get the host ID from the UUID to reconcile IdP accounts
		var hostID uint
		err = sqlx.GetContext(ctx, tx, &hostID, `SELECT id FROM hosts WHERE uuid = ?`, hostUUID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "get host ID for IdP reconciliation")
		}

		// reconcile IdP accounts after association is created
		if hostID > 0 {
			_, err = reconcileHostEmailsFromMdmIdpAccountsDB(ctx, tx, ds.logger, hostID)
			if err != nil {
				// log error but don't fail, matches Apple enrollment pattern
				ds.logger.ErrorContext(ctx, "failed to reconcile IdP accounts after association",
					"err", err, "host_id", hostID, "host_uuid", hostUUID)
			}
		}

		return nil
	})
	if err != nil {
		return "", err
	}
	return previousAcctUUID, nil
}

func (ds *Datastore) AssociateHostMDMIdPAccountFromSSO(ctx context.Context, hostUUID string, acctUUID string, replaceExisting bool) (string, error) {
	var previousAcctUUID string
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var err error
		previousAcctUUID, err = getHostMDMIdPAccountUUIDForUpdateDB(ctx, tx, hostUUID)
		if err != nil {
			return err
		}
		if replaceExisting || previousAcctUUID == "" {
			return upsertHostMDMIdPAccountDB(ctx, tx, hostUUID, acctUUID)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return previousAcctUUID, nil
}

// associateHostMDMIdPAccountDB links the host to the account and returns the
// account it was linked to before, empty if none.
func associateHostMDMIdPAccountDB(ctx context.Context, tx sqlx.ExtContext, hostUUID string, acctUUID string) (string, error) {
	previousAcctUUID, err := getHostMDMIdPAccountUUIDForUpdateDB(ctx, tx, hostUUID)
	if err != nil {
		return "", err
	}
	if err := upsertHostMDMIdPAccountDB(ctx, tx, hostUUID, acctUUID); err != nil {
		return "", err
	}
	return previousAcctUUID, nil
}

// getHostMDMIdPAccountUUIDForUpdateDB locks the (possibly absent) row so a
// concurrent write cannot slip in between this read and the caller's write.
func getHostMDMIdPAccountUUIDForUpdateDB(ctx context.Context, tx sqlx.ExtContext, hostUUID string) (string, error) {
	var acctUUID string
	err := sqlx.GetContext(ctx, tx, &acctUUID,
		`SELECT account_uuid FROM host_mdm_idp_accounts WHERE host_uuid = ? FOR UPDATE`, hostUUID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", ctxerr.Wrap(ctx, err, "get existing host mdm idp account")
	}
	return acctUUID, nil
}

func upsertHostMDMIdPAccountDB(ctx context.Context, tx sqlx.ExtContext, hostUUID string, acctUUID string) error {
	const stmt = `
INSERT INTO host_mdm_idp_accounts (host_uuid, account_uuid)
VALUES (?, ?)
ON DUPLICATE KEY UPDATE
	account_uuid = VALUES(account_uuid)`

	_, err := tx.ExecContext(ctx, stmt, hostUUID, acctUUID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "associate host mdm idp account")
	}
	return nil
}

func (ds *Datastore) GetMDMIdPAccountsByHostUUIDs(ctx context.Context, hostUUIDs []string) (map[string]*fleet.MDMIdPAccount, error) {
	type HostMDMIDPAccountRow struct {
		fleet.MDMIdPAccount
		HostUUID string `db:"host_uuid"`
	}
	stmt := `
SELECT
	mia.uuid, mia.username, mia.fullname, mia.email, hmia.host_uuid
FROM
	mdm_idp_accounts mia
INNER JOIN
	host_mdm_idp_accounts hmia ON hmia.account_uuid = mia.uuid
WHERE
	hmia.host_uuid IN (?)`
	stmt, args, err := sqlx.In(stmt, hostUUIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "prepare get mdm idp accounts by host uuids")
	}
	res := []*HostMDMIDPAccountRow{}
	err = sqlx.SelectContext(ctx, ds.reader(ctx), &res, stmt, args...)
	if err != nil {
		return nil, err
	}
	// map the results to a map of host UUIDs to MDMIdPAccount
	idpAccounts := make(map[string]*fleet.MDMIdPAccount, len(res))
	for _, row := range res {
		idpAccounts[row.HostUUID] = &row.MDMIdPAccount
	}
	return idpAccounts, nil
}

func (ds *Datastore) GetMDMIdPAccountByHostUUID(ctx context.Context, hostUUID string) (*fleet.MDMIdPAccount, error) {
	return getMDMIdPAccountByHostUUID(ctx, ds.reader(ctx), hostUUID)
}

func getMDMIdPAccountByHostUUID(ctx context.Context, q sqlx.QueryerContext, hostUUID string) (*fleet.MDMIdPAccount, error) {
	stmt := `
SELECT
	uuid, username, fullname, email
FROM
	mdm_idp_accounts
WHERE
	uuid = (SELECT account_uuid FROM host_mdm_idp_accounts WHERE host_uuid = ?)`

	var idp fleet.MDMIdPAccount
	if err := sqlx.GetContext(ctx, q, &idp, stmt, hostUUID); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil // TODO: maybe return a not found error?
		}
		return nil, ctxerr.Wrap(ctx, err, "get host mdm idp account")
	}

	return &idp, nil
}
