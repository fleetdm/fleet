package mysql

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"time"

	"github.com/fleetdm/fleet/v4/server/chart"
	"github.com/fleetdm/fleet/v4/server/chart/internal/types"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	platform_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/jmoiron/sqlx"
)

// scdConvertStep is the spacing of the instants whose state ConvertOldSCDRows
// keeps: the UTC midnights the chart's daily points read.
const scdConvertStep = 24 * time.Hour

// ConvertOldSCDRows turns the old rows of a snapshot dataset into reference
// rows and stored sets, then deletes them. It keeps the state of every UTC
// midnight from the one at or before oldest up to where the reference rows
// start, and drops the detail between midnights.
//
// It does nothing until a collection has written reference rows: that
// collection closes every open old row where its reference rows start, so
// no old row is live after it. Run it where no collection of the dataset runs
// beside it.
func (ds *Datastore) ConvertOldSCDRows(ctx context.Context, dataset string, oldest time.Time) error {
	// A replica that lags could miss the rows a previous run converted or the
	// old rows the first collection closed.
	ctx = ctxdb.RequirePrimary(ctx, true)
	converted, err := ds.convertOldSCDRows(ctx, dataset, oldest)
	if err != nil || !converted {
		return err
	}
	// In valid_to order, as the retention cleanup deletes the same rows: in the
	// dataset index's order the two deadlocked, and smaller batches made it
	// more frequent.
	return ds.deleteInBatches(ctx, "delete converted SCD rows", scdCleanupBatch,
		`DELETE /*+ INDEX(host_scd_data idx_valid_to_dataset) */ FROM host_scd_data
		 WHERE dataset = ?
		 ORDER BY valid_to
		 LIMIT ?`, dataset)
}

// convertOldSCDRows writes the reference rows and sets that hold the state of
// the dataset's old rows at each midnight, and reports whether the old rows
// can be deleted.
//
// A run interrupted while deleting leaves the converted rows, so the next run
// finds the reference rows starting at the oldest of them, where no old row
// was live, and converts nothing again.
func (ds *Datastore) convertOldSCDRows(ctx context.Context, dataset string, oldest time.Time) (bool, error) {
	var exists int
	switch err := sqlx.GetContext(ctx, ds.reader(ctx), &exists,
		`SELECT 1 FROM host_scd_data WHERE dataset = ? LIMIT 1`, dataset); {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, ctxerr.Wrap(ctx, err, "check for SCD rows written before stored sets")
	}
	var refsStart sql.NullTime
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &refsStart,
		`SELECT MIN(valid_from) FROM host_scd_refs WHERE dataset = ?`, dataset); err != nil {
		return false, ctxerr.Wrap(ctx, err, "get the start of the SCD reference rows")
	}
	if !refsStart.Valid {
		return false, nil
	}

	// A run is an entity's consecutive midnights with the same set. It becomes
	// the row a daily collection would have written: from the start of the
	// day ending at its first midnight to its last midnight.
	type run struct {
		key         types.SetKey
		first, last time.Time
	}
	type refRow struct {
		entityID           string
		key                types.SetKey
		validFrom, validTo time.Time
	}
	var rows []refRow
	open := make(map[string]*run)
	finish := func(entityID string, r *run) {
		rows = append(rows, refRow{entityID: entityID, key: r.key, validFrom: r.first.Add(-scdConvertStep), validTo: r.last})
	}
	stored := make(map[types.SetKey]struct{})

	query := oldRowsLiveAtQuery(dataset, nil)
	for at := oldest.UTC().Truncate(scdConvertStep); !at.After(refsStart.Time); at = at.Add(scdConvertStep) {
		if err := ctx.Err(); err != nil {
			return false, ctxerr.Wrap(ctx, err, "convert SCD rows")
		}
		var sets []scdSet
		err := ds.streamRawSCDRows(ctx, query, []any{at, at}, nil, func(r *scdRow) error {
			blob := chart.Blob{Bytes: r.HostBitmap, Encoding: r.EncodingType}
			if blob.Encoding != chart.EncodingRoaring || blob.Bytes == nil {
				rb, err := chart.DecodeBitmap(blob)
				if err != nil {
					return ctxerr.Wrapf(ctx, err, "decode bitmap for entity %q", r.EntityID)
				}
				blob = scdSetBlob(rb)
			}
			key := types.SetKey(sha256.Sum256(blob.Bytes))
			if _, ok := stored[key]; !ok {
				stored[key] = struct{}{}
				sets = append(sets, scdSet{key: key, blob: blob})
			}
			if cur, ok := open[r.EntityID]; ok {
				if cur.key == key {
					cur.last = at
					return nil
				}
				finish(r.EntityID, cur)
			}
			open[r.EntityID] = &run{key: key, first: at, last: at}
			return nil
		})
		if err != nil {
			return false, err
		}
		for entityID, cur := range open {
			if cur.last.Before(at) {
				finish(entityID, cur)
				delete(open, entityID)
			}
		}
		// The sets can be stored ahead of the rows naming them: the cleanup
		// keeps a set marked referenced within the last day.
		if len(sets) > 0 {
			if err := platform_mysql.WithRetryTxx(ctx, ds.primary, func(tx sqlx.ExtContext) error {
				return upsertSCDSets(ctx, tx, dataset, sets, time.Now().UTC())
			}, ds.logger); err != nil {
				return false, ctxerr.Wrap(ctx, err, "store sets of SCD rows written before stored sets")
			}
		}
	}
	for entityID, cur := range open {
		finish(entityID, cur)
	}

	// One transaction: once the old rows go, a row missing here is lost, and an
	// interrupted run must leave all of them or none.
	err := platform_mysql.WithRetryTxx(ctx, ds.primary, func(tx sqlx.ExtContext) error {
		for i := 0; i < len(rows); i += scdUpsertBatch {
			batch := rows[i:min(i+scdUpsertBatch, len(rows))]
			args := make([]any, 0, len(batch)*5)
			for _, r := range batch {
				args = append(args, dataset, r.entityID, r.validFrom, r.validTo, r.key[:])
			}
			// Concatenating hardcoded "(?, ?, ?, ?, ?)" placeholder strings, not user input.
			stmt := `INSERT INTO host_scd_refs (dataset, entity_id, valid_from, valid_to, set_key) VALUES ` + //nolint:gosec // G202
				scdPlaceholders("(?, ?, ?, ?, ?)", len(batch)) +
				` ON DUPLICATE KEY UPDATE valid_to = host_scd_refs.valid_to`
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "insert converted SCD reference rows")
			}
		}
		return nil
	}, ds.logger)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "convert SCD rows")
	}
	ds.logger.InfoContext(ctx, "converted chart rows written before stored sets",
		"dataset", dataset, "reference_rows", len(rows), "sets", len(stored))
	return true, nil
}
