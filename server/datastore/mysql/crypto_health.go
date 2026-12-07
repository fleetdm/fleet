package mysql

import (
	"context"
	"database/sql"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/jmoiron/sqlx"
)

func (ds *Datastore) SaveCryptoHealthScan(ctx context.Context, scan *fleet.CryptoHealthScan) error {
	query := `
INSERT INTO crypto_health_scans
    (grade, total_hosts, total_certs, expired, expiring_soon_30, expiring_soon_90, weak_algorithm, weak_key, self_signed)
VALUES
    (?, ?, ?, ?, ?, ?, ?, ?, ?)`
	_, err := ds.writer(ctx).ExecContext(ctx, query,
		scan.Grade, scan.TotalHosts, scan.TotalCerts, scan.Expired,
		scan.ExpiringSoon30, scan.ExpiringSoon90, scan.WeakAlgorithm,
		scan.WeakKey, scan.SelfSigned,
	)
	return ctxerr.Wrap(ctx, err, "save crypto health scan")
}

func (ds *Datastore) GetLatestCryptoHealthScan(ctx context.Context) (*fleet.CryptoHealthScan, error) {
	var scan fleet.CryptoHealthScan
	err := sqlx.GetContext(ctx, ds.reader(ctx), &scan,
		`SELECT id, grade, total_hosts, total_certs, expired, expiring_soon_30, expiring_soon_90, weak_algorithm, weak_key, self_signed, created_at FROM crypto_health_scans ORDER BY created_at DESC LIMIT 1`,
	)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("CryptoHealthScan"), "get latest crypto health scan")
		}
		return nil, ctxerr.Wrap(ctx, err, "get latest crypto health scan")
	}
	return &scan, nil
}
