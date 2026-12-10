package mysql

import (
	"context"
	"encoding/hex"
	"strings"
	"time"

	"github.com/RoaringBitmap/roaring"
	"github.com/fleetdm/fleet/v4/server/chart"
	"github.com/fleetdm/fleet/v4/server/chart/api"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	platform_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/jmoiron/sqlx"
)

// scdOpenSentinel is the end-of-time marker used for valid_to on currently-open
// snapshot rows. Also used as a filter to distinguish open rows from closed ones.
var scdOpenSentinel = time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)

// scdUpsertBatch caps how many entity rows are written per INSERT statement.
const scdUpsertBatch = 200

// scdCloseBatch caps how many entity IDs go into one snapshot close UPDATE. A few thousand IDs exceed
// range_optimizer_max_mem_size, so MySQL falls back to a full table scan.
const scdCloseBatch = 500

// scdCleanupBatch caps how many rows CleanupSCDData deletes per statement, so
// each batch's lock window is short and concurrent writers can interleave.
// var (not const) so tests can shrink it to exercise multi-batch behavior.
var scdCleanupBatch = 1000

// scdScrubWriteByteBudget targets the maximum payload size of one CASE/WHEN
// UPDATE statement emitted by ApplyScrubMaskToDataset. Bitmaps are sized in
// bytes, so the per-statement row count derives from this budget divided by
// the mask length. Sized well under MySQL's default max_allowed_packet
// (16-64 MB) to keep replication binlog events small.
const scdScrubWriteByteBudget = 2_000_000

// scdScrubWriteBatchCap bounds the row count per CASE/WHEN UPDATE statement
// regardless of mask size, capping parser/optimizer cost. var (not const) so
// tests can shrink it to exercise multi-batch behavior.
var scdScrubWriteBatchCap = 1000

// scdEntityInListMax is the largest entity list sent as an IN clause. With a few thousand IDs MySQL stops using the
// list for an index range and reads every row of the dataset, so longer lists are filtered in Go instead.
const scdEntityInListMax = 2000

// scdRow is a single row of host_scd_data as streamed by forEachSCDRow.
type scdRow struct {
	EntityID     string    `db:"entity_id"`
	HostBitmap   []byte    `db:"host_bitmap"`
	EncodingType uint8     `db:"encoding_type"`
	ValidFrom    time.Time `db:"valid_from"`
	ValidTo      time.Time `db:"valid_to"`
}

func (ds *Datastore) RecordBucketData(
	ctx context.Context,
	dataset string,
	bucketStart time.Time,
	bucketSize time.Duration,
	strategy api.SampleStrategy,
	entityBitmaps map[string]*roaring.Bitmap,
) error {
	bucketStart = bucketStart.UTC()

	switch strategy {
	case api.SampleStrategyAccumulate:
		// Accumulate with an empty map has nothing to OR-merge and no prior
		// state to reconcile — skip the round trip.
		if len(entityBitmaps) == 0 {
			return nil
		}
		return ds.recordAccumulate(ctx, dataset, bucketStart, bucketSize, entityBitmaps)
	case api.SampleStrategySnapshot:
		// Do NOT short-circuit on empty: empty means "no entities are
		// currently in the tracked state." For snapshot semantics this is a
		// meaningful write because any previously-open rows for this dataset
		// need to be closed at bucketStart. recordSnapshot handles empty
		// input correctly (the "absent entities" branch closes every open
		// row).
		return ds.recordSnapshot(ctx, dataset, bucketStart, entityBitmaps)
	default:
		return ctxerr.Errorf(ctx, "unknown sample strategy: %s", strategy)
	}
}

// recordAccumulate OR-merges each entity's new bitmap into the row keyed by
// (dataset, entity_id, bucketStart). Rows are always explicitly closed at
// bucketStart+bucketSize; there is no cross-bucket collapse. A new bucket
// always starts a fresh row (different valid_from, different unique key), so
// the first sample in a new bucket never inherits the prior bucket's bitmap.
func (ds *Datastore) recordAccumulate(
	ctx context.Context,
	dataset string,
	bucketStart time.Time,
	bucketSize time.Duration,
	entityBitmaps map[string]*roaring.Bitmap,
) error {
	validTo := bucketStart.Add(bucketSize)

	entityIDs := make([]string, 0, len(entityBitmaps))
	for id := range entityBitmaps {
		entityIDs = append(entityIDs, id)
	}

	// Fetch the current in-bucket bitmaps so we can OR-merge before writing.
	existing := make(map[string]*roaring.Bitmap, len(entityIDs))
	if len(entityIDs) > 0 {
		query, args, err := sqlx.In(
			`SELECT entity_id, host_bitmap, encoding_type FROM host_scd_data
			 WHERE dataset = ? AND valid_from = ? AND entity_id IN (?)`,
			dataset, bucketStart, entityIDs)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "expand accumulate select args")
		}
		query = ds.rebind(query)

		type row struct {
			EntityID     string `db:"entity_id"`
			HostBitmap   []byte `db:"host_bitmap"`
			EncodingType uint8  `db:"encoding_type"`
		}
		var rows []row
		// Using writer here since a stale read would OR-merge against an older
		// bitmap, then ODKU would overwrite the row with the partial merge — silently
		// dropping hosts from any sample the replica hadn't replicated yet.
		if err := sqlx.SelectContext(ctx, ds.writer(ctx), &rows, query, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "fetch in-bucket bitmaps")
		}
		for _, r := range rows {
			rb, err := chart.DecodeBitmap(chart.Blob{Bytes: r.HostBitmap, Encoding: r.EncodingType})
			if err != nil {
				return ctxerr.Wrapf(ctx, err, "decode in-bucket bitmap for entity %q", r.EntityID)
			}
			existing[r.EntityID] = rb
		}
	}

	type upsertRow struct {
		entityID string
		blob     chart.Blob
	}
	toUpsert := make([]upsertRow, 0, len(entityBitmaps))
	for entityID, newBitmap := range entityBitmaps {
		merged := chart.BlobOR(existing[entityID], newBitmap)
		toUpsert = append(toUpsert, upsertRow{entityID: entityID, blob: chart.BitmapToBlob(merged)})
	}

	for i := 0; i < len(toUpsert); i += scdUpsertBatch {
		end := min(i+scdUpsertBatch, len(toUpsert))
		batch := toUpsert[i:end]

		placeholders := make([]string, 0, len(batch))
		args := make([]any, 0, len(batch)*6)
		for _, r := range batch {
			placeholders = append(placeholders, "(?, ?, ?, ?, ?, ?)")
			args = append(args, dataset, r.entityID, r.blob.Bytes, r.blob.Encoding, bucketStart, validTo)
		}
		// Concatenating hardcoded "(?,?,?,?,?,?)" placeholder strings, not user input.
		stmt := `INSERT INTO host_scd_data (dataset, entity_id, host_bitmap, encoding_type, valid_from, valid_to) VALUES ` + //nolint:gosec // G202
			strings.Join(placeholders, ", ") +
			` ON DUPLICATE KEY UPDATE host_bitmap = VALUES(host_bitmap), encoding_type = VALUES(encoding_type)`
		if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "upsert accumulate rows")
		}
	}
	return nil
}

// recordSnapshot reconciles the current per-entity bitmaps against open rows.
// Unchanged entities keep their open row (valid_to = sentinel extends naturally).
// Changed entities get their open row closed at bucketStart and a new open row
// inserted for this bucket, or, when the open row already belongs to this
// bucket, that row overwritten. Entities absent from the input whose open rows
// still exist are closed.
//
// A bucket can receive many collections (the CVE collector runs hourly and
// files under the day), and its rows can start later than bucketStart when a
// dataset moves to a larger bucket. Either way an entity's latest row must be
// the one that says whether it is live: the reads take the latest row starting
// before an instant as the only one that can be live at it.
func (ds *Datastore) recordSnapshot(
	ctx context.Context,
	dataset string,
	bucketStart time.Time,
	entityBitmaps map[string]*roaring.Bitmap,
) error {
	type openRow struct {
		EntityID     string    `db:"entity_id"`
		HostBitmap   []byte    `db:"host_bitmap"`
		EncodingType uint8     `db:"encoding_type"`
		ValidFrom    time.Time `db:"valid_from"`
	}
	var openRows []openRow
	// Reader is safe here: the close UPDATE filters by valid_to = sentinel and the
	// insert uses ODKU on uniq_entity_bucket, so a stale read at worst produces
	// idempotent re-work (a no-op close or a same-bucket overwrite; a row of this
	// bucket closed by mistake is reopened by the insert that follows).
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &openRows,
		`SELECT entity_id, host_bitmap, encoding_type, valid_from
		 FROM host_scd_data
		 WHERE dataset = ? AND valid_to = ?`,
		dataset, scdOpenSentinel); err != nil {
		return ctxerr.Wrap(ctx, err, "fetch open SCD rows")
	}

	// Decode every open row to op form so change-detection compares semantically
	// rather than byte-wise. Mixed encodings (a dense legacy row vs an incoming
	// roaring bitmap) would never byte-equal even when representing the same host
	// set; comparing op-form bitmaps via roaring.Equals sidesteps this.
	type openEntity struct {
		row    openRow
		bitmap *roaring.Bitmap
	}
	openByEntity := make(map[string]openEntity, len(openRows))
	for _, r := range openRows {
		rb, err := chart.DecodeBitmap(chart.Blob{Bytes: r.HostBitmap, Encoding: r.EncodingType})
		if err != nil {
			return ctxerr.Wrapf(ctx, err, "decode open bitmap for entity %q", r.EntityID)
		}
		openByEntity[r.EntityID] = openEntity{row: r, bitmap: rb}
	}

	// Closed rows ending after bucketStart exist only while a dataset's bucket
	// has just grown: an entity with no open row that comes back starts where
	// its latest one ended, or a row inserted at bucketStart would overlap it.
	// The upper bound keeps the open rows out of the valid_to index range.
	var laterRows []struct {
		EntityID string    `db:"entity_id"`
		ValidTo  time.Time `db:"valid_to"`
	}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &laterRows,
		`SELECT entity_id, MAX(valid_to) AS valid_to
		 FROM host_scd_data
		 WHERE valid_to > ? AND valid_to < ? AND dataset = ?
		 GROUP BY entity_id`,
		bucketStart, scdOpenSentinel, dataset); err != nil {
		return ctxerr.Wrap(ctx, err, "fetch SCD rows closed in the bucket")
	}
	closedAt := make(map[string]time.Time, len(laterRows))
	for _, r := range laterRows {
		closedAt[r.EntityID] = r.ValidTo
	}

	var gone []string
	type upsertRow struct {
		entityID  string
		blob      chart.Blob
		validFrom time.Time
		replaces  bool // closes the entity's open row first
	}
	var toUpsert []upsertRow

	for entityID, incoming := range entityBitmaps {
		existing, hasOpen := openByEntity[entityID]
		if hasOpen && existing.bitmap.Equals(incoming) {
			continue // unchanged state — leave the row alone
		}
		validFrom := bucketStart
		replaces := false
		switch {
		case hasOpen && existing.row.ValidFrom.Before(bucketStart):
			replaces = true
		case hasOpen:
			validFrom = existing.row.ValidFrom
		default:
			if end, ok := closedAt[entityID]; ok {
				validFrom = end
			}
		}
		toUpsert = append(toUpsert, upsertRow{
			entityID:  entityID,
			blob:      chart.BitmapToBlob(incoming),
			validFrom: validFrom,
			replaces:  replaces,
		})
	}

	// Entities that disappeared entirely — close their open rows. If the row
	// opened this bucket the close leaves a zero-length historical record; that's
	// fine and callers can filter valid_from < valid_to if they care.
	for entityID := range openByEntity {
		if _, ok := entityBitmaps[entityID]; !ok {
			gone = append(gone, entityID)
		}
	}
	if err := ds.closeOpenSCDRows(ctx, ds.writer(ctx), dataset, bucketStart, gone); err != nil {
		return err
	}

	// ODKU on uniq_entity_bucket means same-bucket overwrites collapse onto this
	// bucket's row; new-bucket writes create a fresh row whose predecessor is
	// closed in the same transaction, so no reader sees the entity without an
	// open row. The overwrite also reopens the row: an entity that lost its
	// hosts earlier in the bucket left it closed at its own start.
	for i := 0; i < len(toUpsert); i += scdUpsertBatch {
		end := min(i+scdUpsertBatch, len(toUpsert))
		batch := toUpsert[i:end]

		var replaced []string
		placeholders := make([]string, 0, len(batch))
		args := make([]any, 0, len(batch)*6)
		for _, r := range batch {
			if r.replaces {
				replaced = append(replaced, r.entityID)
			}
			placeholders = append(placeholders, "(?, ?, ?, ?, ?, ?)")
			args = append(args, dataset, r.entityID, r.blob.Bytes, r.blob.Encoding, r.validFrom, scdOpenSentinel)
		}
		// Concatenating hardcoded "(?,?,?,?,?,?)" placeholder strings, not user input.
		stmt := `INSERT INTO host_scd_data (dataset, entity_id, host_bitmap, encoding_type, valid_from, valid_to) VALUES ` + //nolint:gosec // G202
			strings.Join(placeholders, ", ") +
			` ON DUPLICATE KEY UPDATE host_bitmap = VALUES(host_bitmap), encoding_type = VALUES(encoding_type), valid_to = VALUES(valid_to)`
		err := platform_mysql.WithRetryTxx(ctx, ds.writer(ctx), func(tx sqlx.ExtContext) error {
			if err := ds.closeOpenSCDRows(ctx, tx, dataset, bucketStart, replaced); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "upsert snapshot rows")
			}
			return nil
		}, ds.logger)
		if err != nil {
			return err
		}
	}

	return nil
}

// closeOpenSCDRows closes the open rows of the given entities at bucketStart,
// in batches. GREATEST keeps a row that started after bucketStart from ending
// before it starts.
func (ds *Datastore) closeOpenSCDRows(ctx context.Context, exec sqlx.ExecerContext, dataset string, bucketStart time.Time, entityIDs []string) error {
	for i := 0; i < len(entityIDs); i += scdCloseBatch {
		batch := entityIDs[i:min(i+scdCloseBatch, len(entityIDs))]
		closeQuery, closeArgs, err := sqlx.In(
			`UPDATE host_scd_data SET valid_to = GREATEST(valid_from, ?)
			 WHERE dataset = ? AND valid_to = ? AND entity_id IN (?)`,
			bucketStart, dataset, scdOpenSentinel, batch)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "expand close SCD query args")
		}
		if _, err := exec.ExecContext(ctx, ds.rebind(closeQuery), closeArgs...); err != nil {
			return ctxerr.Wrap(ctx, err, "close stale SCD rows")
		}
	}
	return nil
}

// GetSCDData splits [startDate, endDate] into buckets of bucketSize and, for
// each bucket, aggregates the rows whose interval touches the bucket according
// to the sample strategy:
//   - Accumulate: OR every row whose midpoint falls in the bucket (across all
//     entities, unless the caller restricted entityIDs). For single-entity
//     datasets like uptime this is "hosts observed at any point in bucket."
//     For multi-entity datasets
//     like (future) software usage it's "distinct hosts seen doing anything
//     tracked during the bucket" — the entity dimension collapses into the
//     union of hosts touching any entity.
//   - Snapshot: OR every row active at bucketEnd (valid_from < bucketEnd <=
//     valid_to). "State as of the end of the bucket" — for multi-entity
//     datasets like CVE, this is the union of hosts affected by any tracked
//     entity at bucketEnd.
//
// filterMask is AND-ed into every bucket's merged bitmap so results reflect
// only hosts visible to the caller. Returns numBuckets =
// (endDate - startDate) / bucketSize data points, labeled by bucket *start*
// (the first label is startDate + bucketSize; the last label is endDate).
// Zero-valued buckets are included with value 0, not omitted.
//
// Rows are streamed and OR-ed into one accumulator per bucket as they arrive,
// so memory is bounded by the bucket count rather than by the rows read.
//
// The caller is responsible for passing bucket-aligned startDate/endDate (e.g.
// local-midnight-aligned for tz-sensitive rendering); GetSCDData does not
// truncate.
func (ds *Datastore) GetSCDData(
	ctx context.Context,
	dataset string,
	startDate, endDate time.Time,
	bucketSize time.Duration,
	strategy api.SampleStrategy,
	filterMask *roaring.Bitmap,
	entityIDs []string,
) ([]api.DataPoint, error) {
	startDate = startDate.UTC()
	endDate = endDate.UTC()

	numBuckets := int(endDate.Sub(startDate) / bucketSize)
	if numBuckets <= 0 {
		return nil, nil
	}

	// Bucket i is [windowStart + i*bucketSize, windowStart + (i+1)*bucketSize).
	windowStart := startDate.Add(bucketSize)
	windowEnd := windowStart.Add(time.Duration(numBuckets) * bucketSize)
	snapshot := strategy == api.SampleStrategySnapshot

	acc := make([]*roaring.Bitmap, numBuckets)
	add := func(i int, bitmap *roaring.Bitmap) {
		if acc[i] == nil {
			acc[i] = bitmap.Clone()
		} else {
			acc[i].Or(bitmap)
		}
	}
	err := ds.forEachSCDRow(ctx, dataset, windowStart, windowEnd, entityIDs, snapshot, func(_ string, bitmap *roaring.Bitmap, validFrom, validTo time.Time) {
		if !snapshot {
			// Each accumulate row covers one sample period (a UTC hour), but
			// bucket edges follow the viewer's UTC offset, which can be :30 or
			// :45. Counting any overlap would put a row that straddles an edge
			// in two buckets, so count it only in the bucket holding its
			// midpoint.
			mid := validFrom.Add(validTo.Sub(validFrom) / 2)
			if mid.Before(windowStart) || !mid.Before(windowEnd) {
				return
			}
			add(int(mid.Sub(windowStart)/bucketSize), bitmap)
			return
		}

		// The query guarantees validFrom < windowEnd and validTo > windowStart.
		// Clamping validTo keeps hi below numBuckets and keeps the sentinel
		// from saturating the Duration.
		if validTo.After(windowEnd) {
			validTo = windowEnd
		}
		// A row is live at bucket i's end when validFrom < end <= validTo.
		// lo is the bucket holding validFrom. Integer division truncates
		// toward zero, which only differs from floor for negative offsets,
		// and those clamp to 0.
		lo := max(int(validFrom.Sub(windowStart)/bucketSize), 0)
		// validTo > windowStart, so integer division is floor. hi is the last
		// bucket whose end is <= validTo.
		hi := int(validTo.Sub(windowStart)/bucketSize) - 1
		for i := lo; i <= hi; i++ {
			add(i, bitmap)
		}
	})
	if err != nil {
		return nil, err
	}

	results := make([]api.DataPoint, numBuckets)
	for i, bitmap := range acc {
		results[i] = api.DataPoint{
			Timestamp: windowStart.Add(time.Duration(i) * bucketSize),
			Value:     scdHostCount(bitmap, filterMask),
		}
	}
	return results, nil
}

// GetSCDSnapshotAt returns the number of distinct hosts, among those in
// filterMask, in the rows of dataset live at the given instant (valid_from <
// at <= valid_to). It is one snapshot bucket of GetSCDData, read on its own.
func (ds *Datastore) GetSCDSnapshotAt(
	ctx context.Context,
	dataset string,
	at time.Time,
	filterMask *roaring.Bitmap,
	entityIDs []string,
) (int, error) {
	if entityIDs != nil && len(entityIDs) == 0 {
		return 0, nil
	}
	at = at.UTC()
	allow := scdAllowSet(entityIDs)

	// An entity's rows don't overlap, so only its latest row starting before
	// the instant can be live at it. Grouping by the unique key's prefix lets
	// MySQL jump to that row in the index, one entity at a time, so the days
	// before the instant are never read.
	//
	// MySQL only plans that jump when the dataset and the entity list are
	// literals. As parameters of a prepared statement, which is how the driver
	// sends any query with arguments, it reads every index entry of the listed
	// entities instead. They are therefore written as hex literals, which
	// cannot carry SQL.
	var entityClause string
	if entityIDs != nil && allow == nil {
		literals := make([]string, len(entityIDs))
		for i, id := range entityIDs {
			literals[i] = scdHexLiteral(id)
		}
		entityClause = ` AND entity_id IN (` + strings.Join(literals, `, `) + `)`
	}
	query := `
		SELECT d.entity_id, d.host_bitmap, d.encoding_type, d.valid_from, d.valid_to
		FROM (
			SELECT dataset, entity_id, MAX(valid_from) AS valid_from
			FROM host_scd_data
			WHERE dataset = ` + scdHexLiteral(dataset) + `
				AND valid_from < ?` + entityClause + `
			GROUP BY dataset, entity_id
		) latest
		JOIN host_scd_data d
			ON d.dataset = latest.dataset AND d.entity_id = latest.entity_id AND d.valid_from = latest.valid_from
		WHERE d.valid_to >= ?`

	var hosts *roaring.Bitmap
	err := ds.streamSCDRows(ctx, query, []any{at, at}, allow, func(_ string, bitmap *roaring.Bitmap, _, _ time.Time) {
		if hosts == nil {
			hosts = bitmap.Clone()
		} else {
			hosts.Or(bitmap)
		}
	})
	if err != nil {
		return 0, err
	}
	return scdHostCount(hosts, filterMask), nil
}

// scdHostCount returns how many hosts of filterMask are in hosts. A nil hosts
// is empty and a nil filterMask keeps every host.
func scdHostCount(hosts, filterMask *roaring.Bitmap) int {
	var count uint64
	switch {
	case hosts == nil:
	case filterMask != nil:
		count = hosts.AndCardinality(filterMask)
	default:
		count = hosts.GetCardinality()
	}
	return int(count) //nolint:gosec // host counts fit comfortably in int
}

// scdHexLiteral returns s as a MySQL string literal spelled in hex digits, so
// no content of s can end the literal.
func scdHexLiteral(s string) string {
	return `_utf8mb4 X'` + hex.EncodeToString([]byte(s)) + `'`
}

// scdValidToIndexMaxWindow and scdValidToIndexMinEntities bound the snapshot
// reads with an entity IN list that forEachSCDRow sends through the valid_to
// index. Measured on 30 days of hourly CVE data for 10,000 hosts and 12,000
// CVEs, a 25-entity list over 14 days costs the same either way; a shorter
// window or a longer list favors the index.
const (
	scdValidToIndexMaxWindow   = 14 * 24 * time.Hour
	scdValidToIndexMinEntities = 25
)

// forEachSCDRow streams the rows of dataset whose validity overlaps (from, to)
// and calls fn once per row as it arrives. fn must clone a bitmap it keeps.
//
// entityIDs: nil matches every entity; empty non-nil matches nothing and runs
// no query; otherwise only the listed entities are passed to fn.
func (ds *Datastore) forEachSCDRow(
	ctx context.Context,
	dataset string,
	from, to time.Time,
	entityIDs []string,
	snapshot bool,
	fn func(entityID string, bitmap *roaring.Bitmap, validFrom, validTo time.Time),
) error {
	if entityIDs != nil && len(entityIDs) == 0 {
		return nil
	}
	allow := scdAllowSet(entityIDs)
	inList := entityIDs != nil && allow == nil

	// Left alone, MySQL enters through (dataset, entity_id, valid_from), which
	// cannot bound valid_to: it reads the dataset's rows since the start of
	// retention however short the window is. The valid_to index reads only
	// the rows ending inside the window or later. It spans every dataset and
	// every entity though, so it is left out where the default plan reads
	// less: accumulate datasets, which hold one row per sample, and entity IN
	// lists that are short or span a long window.
	var indexHint string
	if snapshot && (!inList || (to.Sub(from) <= scdValidToIndexMaxWindow && len(entityIDs) >= scdValidToIndexMinEntities)) {
		indexHint = ` FORCE INDEX (idx_valid_to_dataset)`
	}

	query := `
		SELECT entity_id, host_bitmap, encoding_type, valid_from, valid_to
		FROM host_scd_data` + indexHint + `
		WHERE dataset = ?
			AND valid_from < ?
			AND valid_to   > ?`
	args := []any{dataset, to, from}
	if inList {
		query += ` AND entity_id IN (?)`
		args = append(args, entityIDs)
	}
	return ds.streamSCDRows(ctx, query, args, allow, fn)
}

// scdAllowSet returns the set a read checks each row's entity against in Go
// when entityIDs is too long to send as an IN list, and nil otherwise.
func scdAllowSet(entityIDs []string) map[string]struct{} {
	if len(entityIDs) <= scdEntityInListMax {
		return nil
	}
	allow := make(map[string]struct{}, len(entityIDs))
	for _, id := range entityIDs {
		allow[id] = struct{}{}
	}
	return allow
}

// streamSCDRows runs a query selecting the scdRow columns and calls fn once
// per row as it arrives, skipping entities missing from a non-nil allow. fn
// must clone a bitmap it keeps.
func (ds *Datastore) streamSCDRows(
	ctx context.Context,
	query string,
	args []any,
	allow map[string]struct{},
	fn func(entityID string, bitmap *roaring.Bitmap, validFrom, validTo time.Time),
) error {
	expanded, expandedArgs, err := sqlx.In(query, args...)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "expand SCD query args")
	}
	expanded = ds.rebind(expanded)

	// sqlclosecheck can't see through the QueryerContext interface to verify
	// the deferred Close below.
	rows, err := ds.reader(ctx).QueryxContext(ctx, expanded, expandedArgs...) //nolint:sqlclosecheck
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get SCD data")
	}
	defer rows.Close()

	var r scdRow
	for rows.Next() {
		if err := rows.StructScan(&r); err != nil {
			return ctxerr.Wrap(ctx, err, "scan SCD row")
		}
		if allow != nil {
			if _, ok := allow[r.EntityID]; !ok {
				continue
			}
		}
		rb, err := chart.DecodeBitmap(chart.Blob{Bytes: r.HostBitmap, Encoding: r.EncodingType})
		if err != nil {
			return ctxerr.Wrapf(ctx, err, "decode bitmap for entity %q", r.EntityID)
		}
		fn(r.EntityID, rb, r.ValidFrom, r.ValidTo)
	}
	if err := rows.Err(); err != nil {
		return ctxerr.Wrap(ctx, err, "iterate SCD rows")
	}
	return nil
}

// CleanupSCDData deletes closed SCD rows whose valid_to is older than the
// retention cutoff. Open rows (valid_to = sentinel) are always preserved.
// Deletes in batches so each statement holds locks briefly and the concurrent
// collection cron can interleave writes.
func (ds *Datastore) CleanupSCDData(ctx context.Context, days int) error {
	// Compute the cutoff in Go (UTC) so the retention boundary doesn't depend
	// on the MySQL session time zone — all valid_to writes are UTC.
	cutoff := time.Now().UTC().AddDate(0, 0, -days)
	for {
		if err := ctx.Err(); err != nil {
			return ctxerr.Wrap(ctx, err, "cleanup SCD data")
		}
		res, err := ds.writer(ctx).ExecContext(ctx,
			`DELETE FROM host_scd_data
			 WHERE valid_to < ?
			   AND valid_to <> ?
			 ORDER BY valid_to
			 LIMIT ?`,
			cutoff, scdOpenSentinel, scdCleanupBatch)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "cleanup SCD data")
		}
		n, err := res.RowsAffected()
		if err != nil {
			return ctxerr.Wrap(ctx, err, "cleanup SCD data rows affected")
		}
		if n < int64(scdCleanupBatch) {
			return nil
		}
	}
}

// DeleteAllForDataset removes every host_scd_data row for the given dataset in
// batches. Used by the global scrub worker. Loops until a DELETE affects zero
// rows; the loop is naturally idempotent on retry.
func (ds *Datastore) DeleteAllForDataset(ctx context.Context, dataset string, batchSize int) error {
	if batchSize <= 0 {
		batchSize = 5000
	}
	for {
		res, err := ds.writer(ctx).ExecContext(ctx,
			`DELETE FROM host_scd_data WHERE dataset = ? LIMIT ?`,
			dataset, batchSize)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "delete SCD rows for dataset")
		}
		n, err := res.RowsAffected()
		if err != nil {
			return ctxerr.Wrap(ctx, err, "rows affected for dataset delete")
		}
		if n == 0 {
			return nil
		}
	}
}

// HostIDsInFleets returns host IDs whose team_id is one of the given fleet IDs.
// Used by the per-fleet scrub worker to build a bitmap of hosts to clear from
// existing host_scd_data rows.
//
// Reads from the primary: the result drives an immediately-following UPDATE
// (ApplyScrubMaskToDataset). Replica lag could yield a stale membership set
// — scrubbing the wrong hosts, or missing hosts that just moved into the
// fleet — within the same job invocation.
func (ds *Datastore) HostIDsInFleets(ctx context.Context, fleetIDs []uint) ([]uint, error) {
	if len(fleetIDs) == 0 {
		return nil, nil
	}
	query, args, err := sqlx.In(`SELECT id FROM hosts WHERE team_id IN (?)`, fleetIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "expand host-IDs-in-fleets args")
	}
	query = ds.rebind(query)

	ctx = ctxdb.RequirePrimary(ctx, true)
	var ids []uint
	// reader(ctx) honors RequirePrimary set above and returns the writer connection.
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &ids, query, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "select host IDs in fleets")
	}
	return ids, nil
}

// ApplyScrubMaskToDataset pages through host_scd_data rows for the given
// dataset in id-order, applies BlobANDNOT(host_bitmap, mask) to each, and
// writes the result back. Idempotent: re-running with the same mask is a
// no-op for already-scrubbed rows.
//
// An empty mask is a no-op (ANDNOT with empty leaves the bitmap unchanged).
// The walk happens once for the dataset regardless of how many fleets the
// mask was built from.
//
// Two efficiency mechanics keep this cheap on large datasets:
//   - Rows the mask doesn't touch (BlobANDNOT returns the same bytes) are
//     skipped — for sparse fleet-scoped masks, most rows generate no UPDATE.
//   - Surviving updates are flushed in chunked CASE/WHEN UPDATE statements
//     so a read-page of N rows costs O(N / writeBatch) round trips instead
//     of O(N).
func (ds *Datastore) ApplyScrubMaskToDataset(ctx context.Context, dataset string, mask *roaring.Bitmap, batchSize int) error {
	if batchSize <= 0 {
		batchSize = 5000
	}
	if mask == nil || mask.IsEmpty() {
		// Nothing to clear; avoid the row walk entirely.
		return nil
	}

	// Size each CASE/WHEN UPDATE so its payload (~writeBatch * estimated bitmap
	// bytes per row) stays under scdScrubWriteByteBudget. Use the mask's
	// serialized size as a rough proxy for typical row size, since most rows
	// after scrubbing will be at most as large as the mask. Bounded above by
	// scdScrubWriteBatchCap to keep parser cost predictable.
	maskBlob := chart.BitmapToBlob(mask)
	writeBatch := min(max(scdScrubWriteByteBudget/max(len(maskBlob.Bytes), 1), 1), scdScrubWriteBatchCap)

	type row struct {
		ID           uint   `db:"id"`
		HostBitmap   []byte `db:"host_bitmap"`
		EncodingType uint8  `db:"encoding_type"`
	}
	type pendingRow struct {
		id    uint
		bytes []byte
	}

	// Paging select reads from the primary: the loop terminates on
	// `len(rows) == 0`, so replica lag could end the scrub early while
	// rows still exist on the primary, leaving disabled-scope bits behind
	// that the next disable won't re-enqueue.
	ctx = ctxdb.RequirePrimary(ctx, true)

	var (
		lastID       uint
		totalScanned int
		totalUpdated int
		batchNum     int
	)
	for {
		if err := ctx.Err(); err != nil {
			return ctxerr.Wrap(ctx, err, "scrub dataset")
		}

		var rows []row
		// reader(ctx) honors RequirePrimary set above and returns the writer connection.
		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &rows,
			`SELECT id, host_bitmap, encoding_type FROM host_scd_data
			 WHERE dataset = ? AND id > ?
			 ORDER BY id LIMIT ?`,
			dataset, lastID, batchSize); err != nil {
			return ctxerr.Wrap(ctx, err, "read scrub batch")
		}
		if len(rows) == 0 {
			ds.logger.DebugContext(ctx, "scrub dataset complete",
				"dataset", dataset,
				"batches", batchNum,
				"rows_scanned", totalScanned,
				"rows_updated", totalUpdated)
			return nil
		}
		batchNum++

		// Compute scrubbed bitmaps in Go; rows the mask doesn't touch
		// produce no UPDATE.
		pending := make([]pendingRow, 0, len(rows))
		for _, r := range rows {
			rb, err := chart.DecodeBitmap(chart.Blob{Bytes: r.HostBitmap, Encoding: r.EncodingType})
			if err != nil {
				return ctxerr.Wrapf(ctx, err, "decode bitmap for scrub row id %d", r.ID)
			}
			before := rb.GetCardinality()
			scrubbed := chart.BlobANDNOT(rb, mask)
			if scrubbed.GetCardinality() != before {
				pending = append(pending, pendingRow{id: r.ID, bytes: chart.BitmapToBlob(scrubbed).Bytes})
			}
			lastID = r.ID
		}

		for i := 0; i < len(pending); i += writeBatch {
			end := min(i+writeBatch, len(pending))
			chunk := pending[i:end]

			// Scrubbed bytes are always roaring (chart.BitmapToBlob has no other
			// code path), so encoding_type is set with a literal rather than a
			// per-row CASE.
			caseBitmapClauses := make([]string, 0, len(chunk))
			inPlaceholders := make([]string, 0, len(chunk))
			args := make([]any, 0, len(chunk)*3+1)
			for _, p := range chunk {
				caseBitmapClauses = append(caseBitmapClauses, "WHEN ? THEN ?")
				args = append(args, p.id, p.bytes)
			}
			args = append(args, chart.EncodingRoaring)
			for _, p := range chunk {
				inPlaceholders = append(inPlaceholders, "?")
				args = append(args, p.id)
			}
			// Concatenating hardcoded "WHEN ? THEN ?" / "?" placeholders, not user input.
			stmt := `UPDATE host_scd_data SET host_bitmap = CASE id ` + //nolint:gosec // G202
				strings.Join(caseBitmapClauses, " ") +
				` END, encoding_type = ? WHERE id IN (` +
				strings.Join(inPlaceholders, ", ") + `)`
			if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "scrub batch")
			}
		}

		totalScanned += len(rows)
		totalUpdated += len(pending)
		ds.logger.DebugContext(ctx, "scrub dataset progress",
			"dataset", dataset,
			"batch", batchNum,
			"last_id", lastID,
			"scanned", totalScanned,
			"updated", totalUpdated)
	}
}
