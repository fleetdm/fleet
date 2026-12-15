package mysql

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	fleetcrypto "github.com/fleetdm/fleet/v4/server/platform/crypto"
	"github.com/jmoiron/sqlx"
)

func (ds *Datastore) ServiceNowAPIKey(ctx context.Context) (string, error) {
	var encrypted []byte
	// Read from the primary: a save compares the incoming key with this one right after another save may have changed it.
	err := sqlx.GetContext(ctx, ds.writer(ctx), &encrypted, `SELECT api_key FROM servicenow_integrations WHERE id = 1`)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ctxerr.Wrap(ctx, notFound("ServiceNowIntegration"))
	}
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "get servicenow api key")
	}
	apiKey, err := fleetcrypto.Decrypt(encrypted, ds.serverPrivateKey)
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "decrypt servicenow api key")
	}
	return string(apiKey), nil
}

func (ds *Datastore) SaveServiceNowAPIKey(ctx context.Context, apiKey string) error {
	if ds.serverPrivateKey == "" {
		return ctxerr.New(ctx, "server private key is required to store the ServiceNow API key")
	}
	encrypted, err := fleetcrypto.Encrypt([]byte(apiKey), ds.serverPrivateKey)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "encrypt servicenow api key")
	}
	_, err = ds.writer(ctx).ExecContext(ctx, `
		INSERT INTO servicenow_integrations (id, api_key) VALUES (1, ?)
		ON DUPLICATE KEY UPDATE api_key = VALUES(api_key)`, encrypted)
	return ctxerr.Wrap(ctx, err, "save servicenow api key")
}

func (ds *Datastore) DeleteServiceNowIntegration(ctx context.Context) error {
	_, err := ds.writer(ctx).ExecContext(ctx, `DELETE FROM servicenow_integrations WHERE id = 1`)
	return ctxerr.Wrap(ctx, err, "delete servicenow integration")
}

func (ds *Datastore) SaveServiceNowHost(ctx context.Context, hostID uint, externalID string, checksum []byte, syncedAt time.Time) error {
	_, err := ds.writer(ctx).ExecContext(ctx, `
		INSERT INTO servicenow_hosts (host_id, external_id, checksum, synced_at)
		VALUES (?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE
			external_id = VALUES(external_id),
			checksum = VALUES(checksum),
			synced_at = VALUES(synced_at)`,
		hostID, externalID, checksum, syncedAt)
	return ctxerr.Wrap(ctx, err, "save servicenow host")
}
