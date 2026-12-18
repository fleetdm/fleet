package mysql

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/RoaringBitmap/roaring"
	"github.com/fleetdm/fleet/v4/server/chart"
	"github.com/fleetdm/fleet/v4/server/chart/api"
	"github.com/fleetdm/fleet/v4/server/chart/internal/types"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	platform_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/jmoiron/sqlx"
)

// scdOpenSentinel is the end-of-time marker used for valid_to on currently-open
// snapshot rows. Also used as a filter to distinguish open rows from closed ones.
var scdOpenSentinel = time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)

// scdUpsertBatch caps how many entity rows, of host_scd_data or host_scd_refs, are written per INSERT statement.
const scdUpsertBatch = 200

// scdCloseBatch caps how many entity IDs go into one snapshot close UPDATE. A few thousand IDs exceed
// range_optimizer_max_mem_size, so MySQL falls back to a full table scan.
const scdCloseBatch = 500

// scdSetFetchChunk caps how many set keys go into one IN list.
const scdSetFetchChunk = 1000

// scdSetBatch caps how many stored sets one statement writes or deletes, and
// how many a fleet scrub reads per page. Sets are kilobytes to megabytes each.
const scdSetBatch = 200

// scdUnreferencedSetAge is how long a set nothing names is kept. A collection
// marks a set referenced before it inserts the row naming it, so a set marked
// within this window may be about to be named.
const scdUnreferencedSetAge = 24 * time.Hour

// scdCleanupBatch caps how many rows CleanupSCDData deletes per statement, so
// each batch's lock window is short and concurrent writers can interleave.
// var (not const) so tests can shrink it to exercise multi-batch behavior.
var scdCleanupBatch = 1000

// scdWriteByteBudget targets the maximum payload size of one statement that
// writes host bitmaps: the CASE/WHEN UPDATE of a scrub, whose row count
// derives from this budget divided by the mask length, and the INSERT of
// stored sets. Sized well under MySQL's default max_allowed_packet (16-64 MB)
// to keep replication binlog events small.
const scdWriteByteBudget = 2_000_000

// scdScrubWriteBatchCap bounds the row count per CASE/WHEN UPDATE statement
// regardless of mask size, capping parser/optimizer cost. var (not const) so
// tests can shrink it to exercise multi-batch behavior.
var scdScrubWriteBatchCap = 1000

// scdEntityInListMax is the largest entity list sent as an IN clause. With a few thousand IDs MySQL stops using the
// list for an index range and reads every row of the dataset, so longer lists are filtered in Go instead.
const scdEntityInListMax = 2000

// scdRow is a single row of host_scd_data as streamed by streamSCDRows.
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

// recordSnapshot reconciles the current per-entity sets against the open
// reference rows, comparing the keys of the sets. Unchanged entities keep their
// open row (valid_to = sentinel extends naturally). Changed entities get their
// open row closed at bucketStart and a new open row inserted for this bucket,
// or, when the open row already belongs to this bucket, that row pointed at the
// new set. Entities absent from the input whose open rows still exist are
// closed. A bucket can receive many collections (the CVE collector runs hourly
// and files under the day).
//
// The first collection after the upgrade also closes the dataset's open rows in
// host_scd_data at bucketStart, where its reference rows start, so that every
// instant is read from one table only.
func (ds *Datastore) recordSnapshot(
	ctx context.Context,
	dataset string,
	bucketStart time.Time,
	entityBitmaps map[string]*roaring.Bitmap,
) error {
	incoming := make(map[string]types.SetKey, len(entityBitmaps))
	blobs := make(map[types.SetKey]chart.Blob)
	for entityID, bitmap := range entityBitmaps {
		set := newSCDSet(bitmap)
		incoming[entityID] = set.key
		blobs[set.key] = set.blob
	}

	var openRows []struct {
		EntityID  string    `db:"entity_id"`
		SetKey    []byte    `db:"set_key"`
		ValidFrom time.Time `db:"valid_from"`
	}
	if err := sqlx.SelectContext(ctx, ds.writer(ctx), &openRows,
		`SELECT entity_id, set_key, valid_from FROM host_scd_refs WHERE dataset = ? AND valid_to = ?`,
		dataset, scdOpenSentinel); err != nil {
		return ctxerr.Wrap(ctx, err, "fetch open SCD reference rows")
	}

	type refRow struct {
		entityID  string
		key       types.SetKey
		validFrom time.Time
	}
	var toClose []string
	var toUpsert []refRow
	hasOpen := make(map[string]struct{}, len(openRows))
	for _, r := range openRows {
		var key types.SetKey
		copy(key[:], r.SetKey)
		hasOpen[r.EntityID] = struct{}{}
		newKey, ok := incoming[r.EntityID]
		switch {
		case !ok:
			toClose = append(toClose, r.EntityID)
		case newKey == key:
		case r.ValidFrom.Before(bucketStart):
			toClose = append(toClose, r.EntityID)
			toUpsert = append(toUpsert, refRow{entityID: r.EntityID, key: newKey, validFrom: bucketStart})
		default:
			toUpsert = append(toUpsert, refRow{entityID: r.EntityID, key: newKey, validFrom: r.ValidFrom})
		}
	}
	// An insert on a closed row of this bucket reopens it: the entity lost its
	// hosts earlier in the bucket.
	for entityID, key := range incoming {
		if _, ok := hasOpen[entityID]; !ok {
			toUpsert = append(toUpsert, refRow{entityID: entityID, key: key, validFrom: bucketStart})
		}
	}

	sets := make([]scdSet, 0, len(toUpsert))
	for _, r := range toUpsert {
		if blob, ok := blobs[r.key]; ok {
			sets = append(sets, scdSet{key: r.key, blob: blob})
			delete(blobs, r.key)
		}
	}

	referencedAt := time.Now().UTC()
	// One transaction, so that a reader never finds a changed entity without an
	// open row and leaves its hosts out of today's point.
	return platform_mysql.WithRetryTxx(ctx, ds.primary, func(tx sqlx.ExtContext) error {
		// The sets go first: a reference row must never name a set that is not
		// stored, and the upsert locks a set the cleanup could otherwise delete.
		if err := upsertSCDSets(ctx, tx, dataset, sets, referencedAt); err != nil {
			return err
		}

		// GREATEST keeps a row that started after bucketStart from ending before it starts.
		if _, err := tx.ExecContext(ctx,
			`UPDATE host_scd_data SET valid_to = GREATEST(valid_from, ?) WHERE dataset = ? AND valid_to = ?`,
			bucketStart, dataset, scdOpenSentinel); err != nil {
			return ctxerr.Wrap(ctx, err, "close open SCD rows written before stored sets")
		}

		if err := ds.closeOpenSCDRefs(ctx, tx, dataset, bucketStart, toClose); err != nil {
			return err
		}

		for i := 0; i < len(toUpsert); i += scdUpsertBatch {
			batch := toUpsert[i:min(i+scdUpsertBatch, len(toUpsert))]
			args := make([]any, 0, len(batch)*5)
			for _, r := range batch {
				args = append(args, dataset, r.entityID, r.validFrom, scdOpenSentinel, r.key[:])
			}
			// Concatenating hardcoded "(?, ?, ?, ?, ?)" placeholder strings, not user input.
			stmt := `INSERT INTO host_scd_refs (dataset, entity_id, valid_from, valid_to, set_key) VALUES ` + //nolint:gosec // G202
				scdPlaceholders("(?, ?, ?, ?, ?)", len(batch)) +
				` ON DUPLICATE KEY UPDATE set_key = VALUES(set_key), valid_to = VALUES(valid_to)`
			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "upsert SCD reference rows")
			}
		}
		return nil
	}, ds.logger)
}

// closeOpenSCDRefs closes the open reference rows of the given entities at
// bucketStart, in batches. GREATEST keeps a row that started after bucketStart
// from ending before it starts.
func (ds *Datastore) closeOpenSCDRefs(ctx context.Context, exec sqlx.ExecerContext, dataset string, bucketStart time.Time, entityIDs []string) error {
	for i := 0; i < len(entityIDs); i += scdCloseBatch {
		batch := entityIDs[i:min(i+scdCloseBatch, len(entityIDs))]
		closeQuery, closeArgs, err := sqlx.In(
			`UPDATE host_scd_refs SET valid_to = GREATEST(valid_from, ?)
			 WHERE dataset = ? AND valid_to = ? AND entity_id IN (?)`,
			bucketStart, dataset, scdOpenSentinel, batch)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "expand close SCD reference rows args")
		}
		if _, err := exec.ExecContext(ctx, ds.rebind(closeQuery), closeArgs...); err != nil {
			return ctxerr.Wrap(ctx, err, "close SCD reference rows")
		}
	}
	return nil
}

// scdSet is a host set of a snapshot dataset as stored, with its key.
type scdSet struct {
	key  types.SetKey
	blob chart.Blob
}

// newSCDSet serializes bitmap as a stored set and keys it by the hash of its bytes.
func newSCDSet(bitmap *roaring.Bitmap) scdSet {
	blob := scdSetBlob(bitmap)
	return scdSet{key: sha256.Sum256(blob.Bytes), blob: blob}
}

// scdSetBlob serializes a host set for a host_bitmap column, which cannot be
// NULL: a set with no hosts is stored as zero bytes.
func scdSetBlob(bitmap *roaring.Bitmap) chart.Blob {
	blob := chart.BitmapToBlob(bitmap)
	if blob.Bytes == nil {
		blob.Bytes = []byte{}
	}
	return blob
}

// upsertSCDSets stores sets that are not stored yet and marks every one of
// them referenced at referencedAt, which keeps the cleanup away from a set a
// reference row is about to name. Sets are written in key order so that
// concurrent writers lock them in the same order.
func upsertSCDSets(ctx context.Context, tx sqlx.ExecerContext, dataset string, sets []scdSet, referencedAt time.Time) error {
	slices.SortFunc(sets, func(a, b scdSet) int { return bytes.Compare(a.key[:], b.key[:]) })
	for i := 0; i < len(sets); {
		j, size := i, 0
		for j < len(sets) && j-i < scdSetBatch && (j == i || size+len(sets[j].blob.Bytes) <= scdWriteByteBudget) {
			size += len(sets[j].blob.Bytes)
			j++
		}
		batch := sets[i:j]
		args := make([]any, 0, len(batch)*5)
		for _, s := range batch {
			args = append(args, dataset, s.key[:], s.blob.Bytes, s.blob.Encoding, referencedAt)
		}
		// Concatenating hardcoded "(?, ?, ?, ?, ?)" placeholder strings, not user input.
		stmt := `INSERT INTO host_scd_sets (dataset, set_key, host_bitmap, encoding_type, referenced_at) VALUES ` + //nolint:gosec // G202
			scdPlaceholders("(?, ?, ?, ?, ?)", len(batch)) +
			` ON DUPLICATE KEY UPDATE referenced_at = VALUES(referenced_at)`
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "upsert SCD sets")
		}
		i = j
	}
	return nil
}

// scdPlaceholders repeats a row of placeholders n times, comma-separated.
func scdPlaceholders(row string, n int) string {
	return strings.TrimSuffix(strings.Repeat(row+", ", n), ", ")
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
	// liveBuckets returns the buckets [lo, hi] at whose end a row is live:
	// validFrom < end <= validTo. There are none when hi < lo.
	liveBuckets := func(validFrom, validTo time.Time) (lo, hi int) {
		// Clamping validTo keeps hi below numBuckets and keeps the sentinel
		// from saturating the Duration.
		if validTo.After(windowEnd) {
			validTo = windowEnd
		}
		if !validTo.After(windowStart) {
			return 0, -1
		}
		// lo is the bucket holding validFrom. Integer division truncates
		// toward zero, which only differs from floor for negative offsets,
		// and those clamp to 0.
		lo = max(int(validFrom.Sub(windowStart)/bucketSize), 0)
		// validTo > windowStart, so integer division is floor. hi is the last
		// bucket whose end is <= validTo.
		hi = int(validTo.Sub(windowStart)/bucketSize) - 1
		return lo, hi
	}
	err := ds.forEachSCDRow(ctx, dataset, windowStart, windowEnd, entityIDs, snapshot, func(_ string, bitmap *roaring.Bitmap, validFrom, validTo time.Time) {
		if snapshot {
			lo, hi := liveBuckets(validFrom, validTo)
			for i := lo; i <= hi; i++ {
				add(i, bitmap)
			}
			return
		}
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
	})
	if err != nil {
		return nil, err
	}

	if snapshot {
		// Many rows name the same set: each set is fetched once and goes into
		// each bucket once, whichever rows put it there.
		buckets := make(map[types.SetKey][]bool)
		err := ds.forEachSCDRef(ctx, dataset, windowStart, windowEnd, entityIDs, func(key types.SetKey, validFrom, validTo time.Time) {
			lo, hi := liveBuckets(validFrom, validTo)
			if hi < lo {
				return
			}
			live := buckets[key]
			if live == nil {
				live = make([]bool, numBuckets)
				buckets[key] = live
			}
			for i := lo; i <= hi; i++ {
				live[i] = true
			}
		})
		if err != nil {
			return nil, err
		}
		err = ds.forEachStoredSet(ctx, dataset, slices.Collect(maps.Keys(buckets)), func(key types.SetKey, bitmap *roaring.Bitmap) {
			for i, live := range buckets[key] {
				if live {
					add(i, bitmap)
				}
			}
		})
		if err != nil {
			return nil, err
		}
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

// PlanSCDSnapshots reads, in one pass over the dataset's reference rows that
// can be live at one of the instants, the distinct sets live at each instant
// (valid_from < instant <= valid_to), and whether a host_scd_data row can be
// live at it. entityIDs selects the entities as in GetSCDData.
func (ds *Datastore) PlanSCDSnapshots(
	ctx context.Context,
	dataset string,
	instants []time.Time,
	entityIDs []string,
) ([]types.SCDSnapshotRead, error) {
	reads := make([]types.SCDSnapshotRead, len(instants))
	for i, instant := range instants {
		reads[i].At = instant.UTC()
	}
	if len(reads) == 0 || (entityIDs != nil && len(entityIDs) == 0) {
		return reads, nil
	}

	byInstant := func(a, b types.SCDSnapshotRead) int { return a.At.Compare(b.At) }
	first, last := slices.MinFunc(reads, byInstant).At, slices.MaxFunc(reads, byInstant).At
	live := make([]map[types.SetKey]struct{}, len(reads))
	for i := range live {
		live[i] = make(map[types.SetKey]struct{})
	}
	err := ds.forEachSCDRef(ctx, dataset, first, last, entityIDs, func(key types.SetKey, validFrom, validTo time.Time) {
		for i := range reads {
			if validFrom.Before(reads[i].At) && !validTo.Before(reads[i].At) {
				live[i][key] = struct{}{}
			}
		}
	})
	if err != nil {
		return nil, err
	}
	for i, keys := range live {
		reads[i].SetKeys = slices.Collect(maps.Keys(keys))
	}

	// The first collection after the upgrade closes every old row, so later
	// instants are read from stored sets alone.
	var lastOldRowEnd time.Time
	switch err := sqlx.GetContext(ctx, ds.reader(ctx), &lastOldRowEnd,
		`SELECT valid_to FROM host_scd_data WHERE dataset = ? ORDER BY valid_to DESC LIMIT 1`, dataset); {
	case errors.Is(err, sql.ErrNoRows):
		return reads, nil
	case err != nil:
		return nil, ctxerr.Wrap(ctx, err, "get the end of the last SCD row written before stored sets")
	}
	for i := range reads {
		reads[i].OldRows = !reads[i].At.After(lastOldRowEnd)
	}
	return reads, nil
}

// GetSCDSnapshotAt returns the number of distinct hosts, among those in
// filterMask, in the rows of dataset live at the instant of read (valid_from <
// at <= valid_to): the sets PlanSCDSnapshots gave for it and, when the read
// says so, the host_scd_data rows live at it. It is one snapshot bucket of
// GetSCDData, read on its own.
func (ds *Datastore) GetSCDSnapshotAt(
	ctx context.Context,
	dataset string,
	read types.SCDSnapshotRead,
	filterMask *roaring.Bitmap,
	entityIDs []string,
) (int, error) {
	if entityIDs != nil && len(entityIDs) == 0 {
		return 0, nil
	}

	var hosts *roaring.Bitmap
	or := func(bitmap *roaring.Bitmap) {
		if hosts == nil {
			hosts = bitmap.Clone()
		} else {
			hosts.Or(bitmap)
		}
	}
	if err := ds.forEachStoredSet(ctx, dataset, read.SetKeys, func(_ types.SetKey, bitmap *roaring.Bitmap) { or(bitmap) }); err != nil {
		return 0, err
	}
	if read.OldRows {
		if err := ds.forEachOldRowLiveAt(ctx, dataset, read.At.UTC(), entityIDs, or); err != nil {
			return 0, err
		}
	}
	return scdHostCount(hosts, filterMask), nil
}

// forEachOldRowLiveAt calls fn with the bitmap of every host_scd_data row of
// dataset live at the instant. fn must clone a bitmap it keeps.
func (ds *Datastore) forEachOldRowLiveAt(
	ctx context.Context,
	dataset string,
	at time.Time,
	entityIDs []string,
	fn func(bitmap *roaring.Bitmap),
) error {
	allow := scdAllowSet(entityIDs)
	var inList []string
	if allow == nil {
		inList = entityIDs
	}
	return ds.streamSCDRows(ctx, oldRowsLiveAtQuery(dataset, inList), []any{at, at}, allow, func(_ string, bitmap *roaring.Bitmap, _, _ time.Time) {
		fn(bitmap)
	})
}

// oldRowsLiveAtQuery returns a query selecting the scdRow columns of every
// host_scd_data row of dataset live at an instant, which it takes twice as
// arguments. A non-nil inList restricts it to those entities.
func oldRowsLiveAtQuery(dataset string, inList []string) string {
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
	if inList != nil {
		literals := make([]string, len(inList))
		for i, id := range inList {
			literals[i] = scdHexLiteral(id)
		}
		entityClause = ` AND entity_id IN (` + strings.Join(literals, `, `) + `)`
	}
	return `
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
}

// forEachSCDRef streams the reference rows of dataset that can be live at an
// instant in [from, to] (valid_from < to and valid_to >= from) and calls fn
// once per row. entityIDs: nil matches every entity; empty non-nil matches
// nothing and runs no query; otherwise only the listed entities are passed to
// fn.
func (ds *Datastore) forEachSCDRef(
	ctx context.Context,
	dataset string,
	from, to time.Time,
	entityIDs []string,
	fn func(key types.SetKey, validFrom, validTo time.Time),
) error {
	if entityIDs != nil && len(entityIDs) == 0 {
		return nil
	}
	allow := scdAllowSet(entityIDs)

	query := `
		SELECT entity_id, set_key, valid_from, valid_to
		FROM host_scd_refs
		WHERE dataset = ? AND valid_from < ? AND valid_to >= ?`
	args := []any{dataset, to, from}
	if entityIDs != nil && allow == nil {
		query += ` AND entity_id IN (?)`
		args = append(args, entityIDs)
	}
	query, args, err := sqlx.In(query, args...)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "expand SCD reference rows args")
	}

	// sqlclosecheck can't see through the QueryerContext interface to verify
	// the deferred Close below.
	rows, err := ds.reader(ctx).QueryxContext(ctx, ds.rebind(query), args...) //nolint:sqlclosecheck
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get SCD reference rows")
	}
	defer rows.Close()

	var (
		entityID           string
		keyBytes           []byte
		validFrom, validTo time.Time
		key                types.SetKey
	)
	for rows.Next() {
		if err := rows.Scan(&entityID, &keyBytes, &validFrom, &validTo); err != nil {
			return ctxerr.Wrap(ctx, err, "scan SCD reference row")
		}
		if allow != nil {
			if _, ok := allow[entityID]; !ok {
				continue
			}
		}
		copy(key[:], keyBytes)
		fn(key, validFrom, validTo)
	}
	if err := rows.Err(); err != nil {
		return ctxerr.Wrap(ctx, err, "iterate SCD reference rows")
	}
	return nil
}

// forEachStoredSet fetches the stored sets of dataset named by keys, in
// chunks, and calls fn once per set found. fn must clone a bitmap it keeps. A
// key with no stored set is skipped and logged: a fleet scrub that ran between
// the plan and this read moved it, and the read undercounts that one response.
func (ds *Datastore) forEachStoredSet(
	ctx context.Context,
	dataset string,
	keys []types.SetKey,
	fn func(key types.SetKey, bitmap *roaring.Bitmap),
) error {
	missing := 0
	for i := 0; i < len(keys); i += scdSetFetchChunk {
		chunk := keys[i:min(i+scdSetFetchChunk, len(keys))]
		found, err := ds.fetchStoredSets(ctx, dataset, chunk, fn)
		if err != nil {
			return err
		}
		missing += len(chunk) - found
	}
	if missing > 0 {
		ds.logger.WarnContext(ctx, "chart host sets named by the history are not stored", "dataset", dataset, "missing", missing)
	}
	return nil
}

// fetchStoredSets reads the stored sets of dataset named by keys in one
// query, calls fn once per set, and returns how many it found.
func (ds *Datastore) fetchStoredSets(
	ctx context.Context,
	dataset string,
	keys []types.SetKey,
	fn func(key types.SetKey, bitmap *roaring.Bitmap),
) (int, error) {
	keyArgs := make([][]byte, len(keys))
	for i := range keys {
		keyArgs[i] = keys[i][:]
	}
	query, args, err := sqlx.In(
		`SELECT set_key, host_bitmap, encoding_type FROM host_scd_sets WHERE dataset = ? AND set_key IN (?)`,
		dataset, keyArgs)
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "expand SCD sets args")
	}

	// sqlclosecheck can't see through the QueryerContext interface to verify
	// the deferred Close below.
	rows, err := ds.reader(ctx).QueryxContext(ctx, ds.rebind(query), args...) //nolint:sqlclosecheck
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "get SCD sets")
	}
	defer rows.Close()

	var (
		found    int
		keyBytes []byte
		blob     chart.Blob
		key      types.SetKey
	)
	for rows.Next() {
		if err := rows.Scan(&keyBytes, &blob.Bytes, &blob.Encoding); err != nil {
			return 0, ctxerr.Wrap(ctx, err, "scan SCD set")
		}
		copy(key[:], keyBytes)
		rb, err := chart.DecodeBitmap(blob)
		if err != nil {
			return 0, ctxerr.Wrapf(ctx, err, "decode SCD set %x", key)
		}
		fn(key, rb)
		found++
	}
	if err := rows.Err(); err != nil {
		return 0, ctxerr.Wrap(ctx, err, "iterate SCD sets")
	}
	return found, nil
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
	return ds.streamRawSCDRows(ctx, query, args, allow, func(r *scdRow) error {
		rb, err := chart.DecodeBitmap(chart.Blob{Bytes: r.HostBitmap, Encoding: r.EncodingType})
		if err != nil {
			return ctxerr.Wrapf(ctx, err, "decode bitmap for entity %q", r.EntityID)
		}
		fn(r.EntityID, rb, r.ValidFrom, r.ValidTo)
		return nil
	})
}

// streamRawSCDRows runs a query selecting the scdRow columns and calls fn once
// per row as it arrives, skipping entities missing from a non-nil allow. The
// row is reused: fn must copy what it keeps of it, but may keep its
// HostBitmap, which each scan allocates anew.
func (ds *Datastore) streamRawSCDRows(
	ctx context.Context,
	query string,
	args []any,
	allow map[string]struct{},
	fn func(r *scdRow) error,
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
		if err := fn(&r); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return ctxerr.Wrap(ctx, err, "iterate SCD rows")
	}
	return nil
}

// CleanupSCDData deletes closed rows of host_scd_data and host_scd_refs whose
// valid_to is older than the retention cutoff, then the stored sets no row
// names any more. Open rows (valid_to = sentinel) are always preserved.
// Deletes in batches so each statement holds locks briefly and the concurrent
// collection cron can interleave writes.
func (ds *Datastore) CleanupSCDData(ctx context.Context, days int) error {
	// Compute the cutoffs in Go (UTC) so they don't depend on the MySQL session
	// time zone: all valid_to and referenced_at writes are UTC.
	now := time.Now().UTC()
	cutoff := now.AddDate(0, 0, -days)
	if err := ds.deleteInBatches(ctx, "cleanup SCD data", scdCleanupBatch,
		`DELETE FROM host_scd_data
		 WHERE valid_to < ?
		   AND valid_to <> ?
		 ORDER BY valid_to
		 LIMIT ?`,
		cutoff, scdOpenSentinel); err != nil {
		return err
	}
	if err := ds.deleteInBatches(ctx, "cleanup SCD reference rows", scdCleanupBatch,
		`DELETE FROM host_scd_refs
		 WHERE valid_to < ?
		   AND valid_to <> ?
		 ORDER BY valid_to
		 LIMIT ?`,
		cutoff, scdOpenSentinel); err != nil {
		return err
	}
	// A collection reusing a set moves its referenced_at, under the set's row
	// lock, before it inserts the row naming it. The delete re-reads
	// referenced_at once it gets that lock, so it never takes a set a
	// collection is about to name.
	return ds.deleteInBatches(ctx, "cleanup SCD sets", min(scdCleanupBatch, scdSetBatch),
		`DELETE FROM host_scd_sets
		 WHERE referenced_at < ?
		   AND NOT EXISTS (
		     SELECT 1 FROM host_scd_refs r
		     WHERE r.dataset = host_scd_sets.dataset AND r.set_key = host_scd_sets.set_key
		   )
		 ORDER BY referenced_at
		 LIMIT ?`,
		now.Add(-scdUnreferencedSetAge))
}

// deleteInBatches runs a DELETE ending in LIMIT ? with batch appended to args
// until a statement deletes fewer than batch rows. A statement is retried when
// it loses a deadlock: the cleanup takes the locks of the sets it deletes in
// referenced_at order and a collection takes them in key order.
func (ds *Datastore) deleteInBatches(ctx context.Context, what string, batch int, query string, args ...any) error {
	args = append(args, batch)
	for {
		if err := ctx.Err(); err != nil {
			return ctxerr.Wrap(ctx, err, what)
		}
		var deleted int64
		err := platform_mysql.WithRetryTxx(ctx, ds.primary, func(tx sqlx.ExtContext) error {
			res, err := tx.ExecContext(ctx, query, args...)
			if err != nil {
				return err
			}
			deleted, err = res.RowsAffected()
			return err
		}, ds.logger)
		if err != nil {
			return ctxerr.Wrap(ctx, err, what)
		}
		if deleted < int64(batch) {
			return nil
		}
	}
}

// DeleteAllForDataset removes every row of the given dataset from
// host_scd_data, then its reference rows, then the stored sets no row names,
// in batches. Used by the global scrub worker. A retry picks up where a
// failure stopped.
func (ds *Datastore) DeleteAllForDataset(ctx context.Context, dataset string, batchSize int) error {
	if batchSize <= 0 {
		batchSize = 5000
	}
	if err := ds.deleteInBatches(ctx, "delete SCD rows for dataset", batchSize,
		`DELETE FROM host_scd_data WHERE dataset = ? LIMIT ?`, dataset); err != nil {
		return err
	}
	if err := ds.deleteInBatches(ctx, "delete SCD reference rows for dataset", batchSize,
		`DELETE FROM host_scd_refs WHERE dataset = ? LIMIT ?`, dataset); err != nil {
		return err
	}
	// A collection that passed its enabled check before the scrub started can
	// commit after the reference rows are gone. Its rows keep their sets: a
	// set that does not change is never written again, so a row left naming a
	// deleted set would keep its hosts off the chart for good.
	return ds.deleteInBatches(ctx, "delete SCD sets for dataset", min(batchSize, scdSetBatch),
		`DELETE FROM host_scd_sets
		 WHERE dataset = ?
		   AND NOT EXISTS (
		     SELECT 1 FROM host_scd_refs r
		     WHERE r.dataset = host_scd_sets.dataset AND r.set_key = host_scd_sets.set_key
		   )
		 LIMIT ?`, dataset)
}

// HostIDsInFleets returns host IDs whose team_id is one of the given fleet IDs.
// Used by the per-fleet scrub worker to build a bitmap of hosts to clear from
// the stored host sets.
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

// ApplyScrubMaskToDataset clears the hosts of mask from every host set stored
// for the dataset: the rows of host_scd_data, then the stored sets of a
// snapshot dataset. Idempotent: re-running with the same mask is a no-op for
// what is already scrubbed. An empty mask is a no-op.
func (ds *Datastore) ApplyScrubMaskToDataset(ctx context.Context, dataset string, mask *roaring.Bitmap, batchSize int) error {
	if batchSize <= 0 {
		batchSize = 5000
	}
	if mask == nil || mask.IsEmpty() {
		return nil
	}
	if err := ds.scrubSCDRows(ctx, dataset, mask, batchSize); err != nil {
		return err
	}
	return ds.scrubStoredSets(ctx, dataset, mask, min(batchSize, scdSetBatch))
}

// scrubSCDRows pages through host_scd_data rows for the given dataset in
// id-order, applies BlobANDNOT(host_bitmap, mask) to each, and writes the
// result back. The walk happens once for the dataset regardless of how many
// fleets the mask was built from.
//
// Two efficiency mechanics keep this cheap on large datasets:
//   - Rows the mask doesn't touch (BlobANDNOT returns the same bytes) are
//     skipped — for sparse fleet-scoped masks, most rows generate no UPDATE.
//   - Surviving updates are flushed in chunked CASE/WHEN UPDATE statements
//     so a read-page of N rows costs O(N / writeBatch) round trips instead
//     of O(N).
func (ds *Datastore) scrubSCDRows(ctx context.Context, dataset string, mask *roaring.Bitmap, batchSize int) error {
	// Size each CASE/WHEN UPDATE so its payload (~writeBatch * estimated bitmap
	// bytes per row) stays under scdWriteByteBudget. Use the mask's
	// serialized size as a rough proxy for typical row size, since most rows
	// after scrubbing will be at most as large as the mask. Bounded above by
	// scdScrubWriteBatchCap to keep parser cost predictable.
	maskBlob := chart.BitmapToBlob(mask)
	writeBatch := min(max(scdWriteByteBudget/max(len(maskBlob.Bytes), 1), 1), scdScrubWriteBatchCap)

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
				pending = append(pending, pendingRow{id: r.ID, bytes: scdSetBlob(scrubbed).Bytes})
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

// scrubStoredSets clears the hosts of mask from the stored sets of dataset,
// pageSize sets at a time in key order, each page in one transaction.
//
// A set's key is the hash of its content, so a scrubbed set moves to the key of
// its scrubbed content, and the reference rows follow it. Rewritten under its
// old key, it would be named again, with the scrubbed hosts missing, the day a
// collection produces the original content. A scrubbed set never holds a host
// of the mask, so it is never a set the same pass still has to move.
func (ds *Datastore) scrubStoredSets(ctx context.Context, dataset string, mask *roaring.Bitmap, pageSize int) error {
	var after []byte
	var pages, moved int
	for {
		if err := ctx.Err(); err != nil {
			return ctxerr.Wrap(ctx, err, "scrub SCD sets")
		}

		var read, movedInPage int
		var last []byte
		err := platform_mysql.WithRetryTxx(ctx, ds.primary, func(tx sqlx.ExtContext) error {
			query := `SELECT set_key, host_bitmap, encoding_type FROM host_scd_sets WHERE dataset = ?`
			args := []any{dataset}
			if after != nil {
				query += ` AND set_key > ?`
				args = append(args, after)
			}
			query += ` ORDER BY set_key LIMIT ? FOR UPDATE`
			args = append(args, pageSize)
			var page []struct {
				SetKey       []byte `db:"set_key"`
				HostBitmap   []byte `db:"host_bitmap"`
				EncodingType uint8  `db:"encoding_type"`
			}
			if err := sqlx.SelectContext(ctx, tx, &page, query, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "read SCD sets to scrub")
			}
			read, movedInPage = len(page), 0
			if read == 0 {
				return nil
			}
			last = page[read-1].SetKey

			type move struct {
				from []byte
				to   types.SetKey
			}
			var moves []move
			var scrubbed []scdSet
			seen := make(map[types.SetKey]struct{})
			for _, p := range page {
				rb, err := chart.DecodeBitmap(chart.Blob{Bytes: p.HostBitmap, Encoding: p.EncodingType})
				if err != nil {
					return ctxerr.Wrapf(ctx, err, "decode SCD set %x", p.SetKey)
				}
				if !rb.Intersects(mask) {
					continue
				}
				// Built again from its hosts, as a collection builds a set: the
				// parts of a stored set the mask leaves alone can serialize to
				// other bytes, and a collection of the same hosts must get this key.
				set := newSCDSet(chart.NewBitmap(chart.BitmapToHostIDs(chart.BlobANDNOT(rb, mask))))
				if _, ok := seen[set.key]; !ok {
					seen[set.key] = struct{}{}
					scrubbed = append(scrubbed, set)
				}
				moves = append(moves, move{from: p.SetKey, to: set.key})
			}
			if len(moves) == 0 {
				return nil
			}

			// Sets before reference rows, as the collector writes them.
			if err := upsertSCDSets(ctx, tx, dataset, scrubbed, time.Now().UTC()); err != nil {
				return err
			}
			fromKeys := make([][]byte, len(moves))
			moveArgs := make([]any, 0, 2*len(moves)+2)
			for i, m := range moves {
				fromKeys[i] = m.from
				moveArgs = append(moveArgs, m.from, m.to[:])
			}
			moveArgs = append(moveArgs, dataset, fromKeys)
			// Concatenating hardcoded "WHEN ? THEN ?" placeholders, not user input.
			moveStmt, moveArgs, err := sqlx.In(`UPDATE host_scd_refs SET set_key = CASE set_key `+ //nolint:gosec // G202
				strings.Repeat("WHEN ? THEN ? ", len(moves))+
				`END WHERE dataset = ? AND set_key IN (?)`, moveArgs...)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "expand move SCD reference rows args")
			}
			if _, err := tx.ExecContext(ctx, tx.Rebind(moveStmt), moveArgs...); err != nil {
				return ctxerr.Wrap(ctx, err, "move SCD reference rows to the scrubbed sets")
			}
			deleteStmt, deleteArgs, err := sqlx.In(`DELETE FROM host_scd_sets WHERE dataset = ? AND set_key IN (?)`, dataset, fromKeys)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "expand delete scrubbed SCD sets args")
			}
			if _, err := tx.ExecContext(ctx, tx.Rebind(deleteStmt), deleteArgs...); err != nil {
				return ctxerr.Wrap(ctx, err, "delete scrubbed SCD sets")
			}
			movedInPage = len(fromKeys)
			return nil
		}, ds.logger)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "scrub SCD sets page")
		}
		pages++
		moved += movedInPage
		if read < pageSize {
			ds.logger.DebugContext(ctx, "scrub SCD sets complete", "dataset", dataset, "pages", pages, "sets_moved", moved)
			return nil
		}
		after = last
	}
}
