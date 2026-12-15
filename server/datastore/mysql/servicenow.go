package mysql

import (
	"context"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
)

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
