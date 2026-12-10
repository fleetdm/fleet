# Chart bounded context

Time-series charting for the Fleet dashboard. Given a metric like "how many hosts
were online" or "how many hosts were affected by a critical CVE," this package
records an hourly or daily history and serves it back as bucketed data points the
frontend renders as a line, checkerboard, etc.

This is a **self-contained bounded context** (like `server/activity/` and
`server/mdm/`), not the traditional `server/fleet` → `server/service` →
`server/datastore` layering. It owns its own types, datastore, service, HTTP
transport, and bootstrap, and it must not import `server/fleet` or
`server/contexts/viewer` directly — an architecture test enforces this (see
[Dependency rules](#dependency-rules)).

## Table of contents

- [Mental model](#mental-model)
- [Package layout](#package-layout)
- [Dependency rules](#dependency-rules)
- [Data model: SCD type-2 + bitmaps](#data-model-scd-type-2--bitmaps)
- [Sample strategies](#sample-strategies)
- [The write path (collection)](#the-write-path-collection)
- [The read path (GetChartData)](#the-read-path-getchartdata)
- [Scoping, config gating, and scrubbing](#scoping-config-gating-and-scrubbing)
- [How to add a new dataset](#how-to-add-a-new-dataset)
- [How charts reach the frontend](#how-charts-reach-the-frontend)
- [Testing](#testing)
- [File reference](#file-reference)

## Mental model

A **dataset** answers one question over time ("uptime," "cve"). On a schedule, a
collection cron asks each dataset to **collect** the current state: it produces a
set of host IDs (optionally grouped by an *entity*, e.g. one host-set per CVE) and
hands them to the datastore as a [roaring bitmap](https://roaringbitmap.org/). The
datastore folds that observation into a slowly-changing-dimension (SCD) history:
in the `host_scd_data` table for accumulate datasets, and for snapshot datasets as
each distinct host set stored once (`host_scd_sets`) plus rows naming the set each
entity had over a period (`host_scd_refs`).

On read, a chart request resolves which hosts the caller may see (a "filter mask"
bitmap), ORs the SCD history into one host-set per bucket, ANDs each bucket's
host-set against the mask, and returns the population count per bucket. Everything is set
math on bitmaps; a "value" on the chart is always a distinct-host count.

```
collection cron (cmd/fleet/cron.go)
  └─ Service.CollectDatasets(scope)
       └─ Dataset.Collect()  ──reads hosts──▶ DatasetStore (FindOnlineHostIDs, AffectedHostIDsByCVE, …)
            └─ store.RecordBucketData(strategy, map[entity]*bitmap)  ──writes──▶ host_scd_data, or host_scd_sets + host_scd_refs

HTTP GET /api/_version_/fleet/charts/{metric}
  └─ getChartDataEndpoint ─▶ Service.GetChartData()
       ├─ ViewerProvider.ViewerScope()      → team scope for authz + data
       ├─ authz.Authorize()                 → fail closed
       ├─ GetHostIDsForFilter() → mask      → cached per filter (hostFilterCache)
       └─ GetSCDData(...) ORs rows per bucket, AND mask, popcount ─▶ []DataPoint
          (daily points of a snapshot dataset: PlanSCDSnapshots once, then GetSCDSnapshotAt per day)
```

## Package layout

| Path | Role | May depend on |
|------|------|---------------|
| `server/chart` (root) | Bitmap helpers (`blob.go`), `Dataset` implementations (`datasets.go`), shared constants | `api` only |
| `server/chart/api` | **Public surface.** `Service`, `Dataset`, `DatasetStore`, `ViewerProvider` interfaces; request/response types | nothing in Fleet |
| `server/chart/api/http` | HTTP request/response DTOs (wire tags, e.g. `fleet_id`) | `api` only |
| `server/chart/internal/types` | Internal `Datastore` interface, `HostFilter` | `api` only |
| `server/chart/internal/mysql` | MySQL `Datastore` implementation, SQL, SCD read/write | chart, types, platform |
| `server/chart/internal/service` | `Service` implementation, authz, host-filter cache, bucket math | chart, platform |
| `server/chart/bootstrap` | `New(...)` wires datastore + service + routes; entry point for `serve.go` | mysql, service, api, platform |
| `server/chart/internal/testutils` | Test helpers | — |

External code only ever touches `bootstrap.New` and the `api` package. The
anti-corruption layer that bridges to legacy Fleet types lives **outside** this
tree in `server/acl/chartacl` (the only place that imports both chart `api` and
`server/contexts/viewer`).

## Dependency rules

`arch_test.go` runs `archtest` assertions on every package. The rules in plain
English:

- `api` has **zero** Fleet dependencies (it's the contract).
- `api/http`, `internal/types`, and the root `chart` package depend on **`api`
  only**.
- `internal/mysql` and `internal/service` may additionally use `server/platform/...`
  and `server/contexts/...`, plus other chart packages.
- **No chart package may import `server/fleet` or `server/contexts/viewer`.**

If you need something from legacy Fleet (the current user, a fleet config value),
do not import it — add a narrow interface to `api` (see `ViewerProvider`) and
implement it in `server/acl/chartacl`. Then wire it through `bootstrap.New`.

## Data model: SCD type-2 + bitmaps

Accumulate datasets live in one table, `host_scd_data`:

```sql
CREATE TABLE host_scd_data (
  id            bigint unsigned AUTO_INCREMENT,
  dataset       varchar(50)   NOT NULL,             -- "uptime", "cve", …
  entity_id     varchar(100)  NOT NULL DEFAULT '',  -- "" for single-dimension; CVE id for cve
  host_bitmap   mediumblob    NOT NULL,             -- serialized host-id set
  valid_from    datetime      NOT NULL,
  valid_to      datetime      NOT NULL DEFAULT '9999-12-31 00:00:00',  -- sentinel = "still open"
  encoding_type tinyint       NOT NULL DEFAULT 0,   -- 0 = dense, 1 = roaring
  PRIMARY KEY (id),
  UNIQUE KEY uniq_entity_bucket (dataset, entity_id, valid_from),
  KEY idx_dataset_range  (dataset, valid_from, valid_to),
  KEY idx_valid_to_dataset (valid_to, dataset, entity_id)
);
```

A **row is a host-set that was valid over `[valid_from, valid_to)`**. The
`9999-12-31` sentinel means "currently open." This is a textbook
[slowly-changing-dimension type-2](https://en.wikipedia.org/wiki/Slowly_changing_dimension#Type_2:_add_new_row)
table: state changes append a new row and close the old one rather than mutating
in place, so history is preserved.

`entity_id` is the sub-dimension. Single-dimension datasets (uptime) use the empty
string. Multi-dimension datasets (cve) write one row per entity (per CVE) and the
read path ORs across entities to get a distinct-host union.

### Snapshot datasets: each distinct set once

Most CVEs share their host set with others (every CVE fixed by the same release
affects the same hosts), so snapshot datasets store each distinct set once and a
small row per entity names it:

```sql
CREATE TABLE host_scd_sets (
  dataset       varchar(50) NOT NULL,
  set_key       binary(32)  NOT NULL,   -- SHA-256 of host_bitmap as stored
  host_bitmap   mediumblob  NOT NULL,
  encoding_type tinyint     NOT NULL DEFAULT 1,
  referenced_at datetime(6) NOT NULL,   -- last time a writer named the set; set from Go, UTC
  PRIMARY KEY (dataset, set_key),
  KEY idx_referenced_at (referenced_at)
);

CREATE TABLE host_scd_refs (            -- "reference rows"
  dataset    varchar(50)  NOT NULL,
  entity_id  varchar(100) NOT NULL DEFAULT '',
  valid_from datetime     NOT NULL,
  valid_to   datetime     NOT NULL DEFAULT '9999-12-31 00:00:00',
  set_key    binary(32)   NOT NULL,
  PRIMARY KEY (dataset, entity_id, valid_from),
  KEY idx_valid_to_dataset (valid_to, dataset, entity_id),
  KEY idx_dataset_set_key (dataset, set_key)
);
```

A reference row says the entity had the set `set_key` over `[valid_from,
valid_to)`, with the same sentinel and the same meaning as a `host_scd_data` row.
A set is always what its key says: a scrub moves a set to the key of its scrubbed
content. There is no foreign key; writers store a set before, in the same
transaction, the rows naming it.

**Old rows** are the rows of a snapshot dataset written to `host_scd_data` before
these tables existed. Nothing writes them any more and a read of a snapshot
dataset includes them wherever one can be live. The first collection after the
upgrade closes the open ones at its bucket start, where its reference rows start,
so each instant is read from one table only. Right after that collection,
`ConvertOldSCDRows` turns them into reference rows and stored sets that hold
their state at each UTC midnight a chart can still show, up to where the
reference rows start, and deletes them (see the write path). The hours between
midnights are not kept: past days read at a resolution under 24 hours show the
state at the end of the day.

### Bitmap encoding (`blob.go`)

`host_bitmap` stores a set of host IDs. Two on-disk formats, discriminated by
`encoding_type`:

- **`EncodingDense` (0)** — legacy raw bit-array, `bit n set ⇔ host n in set`. Only
  read, never written anymore. Old rows decode transparently and age out via
  retention.
- **`EncodingRoaring` (1)** — portable [RoaringBitmap](https://github.com/RoaringBitmap/roaring)
  serialization. **All new writes use this.**

Two in-memory representations, and the distinction matters:

- **`Blob{Bytes, Encoding}` — storage form.** Only at the DB I/O boundary. Built by
  `HostIDsToBlob` / `BitmapToBlob`; consumed by INSERT/UPDATE.
- **`*roaring.Bitmap` — op form.** Everything else: all set math
  (`BlobAND/OR/ANDNOT`, `BlobPopcount`). Built by `NewBitmap` or `DecodeBitmap`.

Encoding-awareness is confined to `DecodeBitmap` (storage→op) and `BitmapToBlob`
(op→storage). The rest of the code works in op form and never thinks about bytes.
The one place bytes are compared is a snapshot dataset's change detection: a
stored set's key is the SHA-256 of its `BitmapToBlob` bytes, and `BitmapToBlob`
always run-optimizes first, so one set has one serialization. Dense rows are
never compared, only read.

## Sample strategies

A dataset declares a `SampleStrategy` that governs how observations combine within
a write-bucket and how rows collapse across buckets. **All collectors run hourly**
regardless of the *display* resolution requested at read time. The write-bucket is
the dataset's own (`WriteBucketSize`): uptime files each run under its hour, cve
under its UTC day.

### `SampleStrategyAccumulate`

*"hosts observed doing the thing at any point during the bucket."* Used by
**uptime**.

- **Write:** every row is born *closed* (`valid_to = bucketStart + bucketSize` at
  insert). Repeated samples within the same bucket OR-merge into the existing row
  (ODKU on `uniq_entity_bucket`). A sample in a new bucket starts a fresh row. No
  explicit close step, no cross-bucket collapse.
- **Read:** a bucket's value = OR of every row whose midpoint falls in the bucket.
  Bucket edges follow the client's `tz_offset`, which can be :30 or :45, so an
  hourly row can straddle an edge; using the midpoint counts it in exactly one
  bucket.

### `SampleStrategySnapshot`

*"the latest state written by the end of the bucket"*: a bucket smaller than the
write-bucket shows that write-bucket's last state. Used by **cve**.

- **Write:** reference rows align to the write-bucket's boundaries. The latest
  sample in a write-bucket overwrites via ODKU (last-write-wins). Across buckets,
  **unchanged** state keeps the row open (`valid_to` stays sentinel); a
  **changed** sample closes the prior row at the new boundary and opens a new one.
  An entity that disappears from the input has its open row closed. A collection
  writes all of it in one transaction, so a reader never finds a changed entity
  without an open row. Change detection compares set keys, so the writer reads
  only the open reference rows, never a stored set, and stores only the sets of
  the rows it inserts.
- **cve keeps at most one row per CVE per UTC day.** The chart draws a point per
  day, so the collections of a day overwrite that day's row and a CVE keeps its
  last host set of the day, not one per hour it changed in; a day on which its set
  doesn't change writes nothing. Many collections sharing a bucket is why the
  overwrite also reopens the row (an entity that lost its hosts earlier in the
  bucket left it closed at its own start).
- **Read:** OR the set of every reference row, and every old row, active at
  `bucketEnd` (`valid_from < bucketEnd <= valid_to`).

> **Snapshot collectors must call `RecordBucketData` even with an empty map.** An
> empty input is meaningful — it means "no entities are in the tracked state right
> now," which must close any still-open rows. Accumulate short-circuits on empty
> (nothing to merge, no state to reconcile). See the comments in `datasets.go`
> (`CVEDataset.Collect`) and `data.go` (`RecordBucketData`).

The read-side aggregation for both strategies lives in `GetSCDData`
(`internal/mysql/data.go`).

## The write path (collection)

1. A cron (`newChartDataCollectionSchedule` in `cmd/fleet/cron.go`, default 1h)
   calls `Service.CollectDatasets(ctx, now, scope)`.
2. `scope` is a `CollectScopeFn` built fresh each tick from AppConfig + team
   configs (`buildChartScopeResolver`). For each dataset it returns `(skip,
   disabledFleetIDs)` — whether the dataset is globally off, and which fleets opted
   out.
3. For each registered dataset, `Collect(ctx, store, now, disabledFleetIDs)` runs.
   A failure is logged and the loop continues — one dataset can't block the others.
4. `Collect` reads host state through the narrow `DatasetStore` interface
   (`FindOnlineHostIDs`, `AffectedHostIDsByCVE`, `TrackedCriticalCVEs`), builds
   `map[entityID]*roaring.Bitmap`, and calls `store.RecordBucketData(...)` with its
   strategy.
5. `RecordBucketData` dispatches to `recordAccumulate` or `recordSnapshot`, which
   serialize via `BitmapToBlob` and upsert. `recordSnapshot` hashes each incoming
   set, compares the keys with the open reference rows, and in one transaction
   stores the new sets (moving `referenced_at` of those already stored), closes
   the dataset's open old rows, closes reference rows and upserts new ones.
6. After a snapshot dataset's collection succeeds, the service calls
   `ConvertOldSCDRows` with the oldest day a chart can show (`chartMaxDays`).
   While the dataset has old rows and reference rows exist, it reads the old
   rows live at each UTC midnight from that day up to where the reference rows
   start, stores their sets, and turns each entity's consecutive midnights with
   the same set into one reference row, all of them in one transaction. Then it
   deletes the dataset's old rows in batches. Running under the collection's
   lock keeps it away from the writer. A run interrupted while deleting resumes
   on the next collection: the reference rows then start at the oldest
   converted row, before which no old row was live, so it converts nothing
   again and finishes the delete. Once the old rows are gone it costs one index
   probe per collection.

Retention: a separate cleanup cron calls `CleanupData(days)` →
`CleanupSCDData`, which deletes *closed* rows of `host_scd_data` and
`host_scd_refs` older than the cutoff in batches, then the sets no reference row
names and no writer has named for a day. Open rows (sentinel `valid_to`) are never
deleted. The day of margin, and a collection moving `referenced_at` under the
set's row lock before it inserts the row naming it, keep the cleanup from taking a
set a collection is about to name. The cleanup locks sets in `referenced_at` order
and a collection in key order, so they can deadlock; both retry.

## The read path (`GetChartData`)

`internal/service/service.go::GetChartData` is the heart of the read side:

1. **Resolve scope.** `ViewerProvider.ViewerScope(ctx)` returns `(isGlobal,
   teamIDs)`. Fails closed if there's no viewer (requests sit behind authenticated
   middleware; absence means misconfiguration).
2. **Authorize.** Explicit `team_id` → `Host{TeamID}` + `ActionRead` (Rego enforces
   team-role match). No `team_id` → `Host{}` + `ActionList` (global users pass;
   team users are scoped by data below).
3. **Validate** metric exists, `1 ≤ days ≤ 31`, resolution is 0 or a positive
   divisor of 24.
4. **Build the filter mask.** `effectiveTeamIDs` collapses the team scope and
   platform families are expanded to `hosts.platform` values (`linux` → the distro
   names) via the `PlatformExpanderFn` injected at bootstrap, then
   `GetHostIDsForFilter` resolves team/label/platform/include/exclude into a host-id
   list → `NewBitmap`. This is memoized per canonicalized filter by `hostFilterCache`
   (60s TTL, singleflight-collapsed). The mask encodes "currently visible hosts,"
   which incidentally drops hosts deleted since the SCD rows were written.
5. **Aggregate buckets.** `GetSCDData` streams the rows overlapping the range one
   at a time and ORs each into one accumulator per bucket it counts for (per
   strategy), so memory is bounded by the bucket count, not the rows read. Each
   accumulator is then AND-ed with the mask → `popcount` → one `DataPoint`. Zero
   buckets are emitted as `0`, not omitted. Entity lists longer than
   `scdEntityInListMax` are filtered in Go rather than sent as an `IN` list, which
   MySQL stops using for an index range at a few thousand IDs.
6. **Respond** with metric, visualization, `TotalHosts` (popcount of the mask),
   resolution label, applied filters, and the data points.

The storage work of steps 4 and 5, including resolving the CVE filters to entity
IDs, runs under a 30-second deadline (`chartRequestTimeout`). When it fires the
request returns a 422 asking the user to narrow the filters.

**Which CVEs a cve chart counts.** `ResolveCVEChartEntities` starts from the CVEs
with a row live after the start of the chart's window (`valid_to` past it), the
ones a collection found on a host during the window, and narrows them with
`cve_meta` (CVSS, EPSS, known exploit). It does not read the software or OS
vulnerability tables unless a category is selected, and then only to drop the
CVEs outside the categories. Two things follow:

- A CVE that no host has anymore keeps counting on the days it had hosts, until
  its last row ends before the window starts.
- A category filter reads the categories from Fleet's current vulnerability
  data, so it drops a CVE that data no longer links to tracked software, on
  every day, past ones included.

**Daily points of a snapshot dataset** skip `GetSCDData`. A day's point needs
only the rows live at the end of that day. `dailySnapshotPoints` first asks
`PlanSCDSnapshots` which stored sets each day needs: one read of the window's
reference rows, which are small, plus where the dataset's last old row ends.
Then it reads one day at a time with `GetSCDSnapshotAt`, which fetches only that
day's sets, and the old rows live at the day for the days up to that end. The
first collection after the upgrade closes every old row, so the days after it
never read `host_scd_data`. A set the
plan named but a fleet scrub has since moved is skipped and logged; that
response undercounts. It reads today first, then the oldest day, then the middle
of each remaining gap (`spreadDays`), so the points it has always span the whole
range. Once it has spent `chartDailyPointsBudget` (10 seconds) reading days it
starts no further day and responds with the days it has; `days` stays the range
requested. The budget starts before the plan, after resolving the filters, so
resolving them does not use it up. Today is always read, and the 30-second
deadline still applies to the whole request: if it cuts off a later read the
days already read are returned, and if it cuts off today the request is a 422.
The dashboard's vulnerability exposure chart asks for this resolution, so a
large instance shows a 30-day chart with fewer points instead of timing out, and
the same instance shows more points once MySQL has the rows cached.

A past day is read at the dataset's write-bucket boundary nearest to its end in
the viewer's time zone, not at that end itself. For cve the stored state changes
only at UTC midnights, so a read at 05:00 UTC (a viewer at UTC-5) would return
the state at the end of the UTC day in progress then, 19 hours into the viewer's
next day. Read at the nearest midnight, a past point is at most 12 hours from the
end of the viewer's day. Today is read at its own end, which is in the future, so
it reads the open rows. A viewer on UTC gets the days' own ends. For a viewer up
to 12 hours east of UTC, yesterday's midnight is still ahead during as many hours
of their day as their offset: until it passes, yesterday's point shows the
current state too.

Three things in the reads are there for MySQL's planner, not for correctness:

- `GetSCDSnapshotAt`'s read of old rows writes the dataset and the entity list
  into the SQL as hex literals. MySQL jumps to each entity's latest row in the
  index (`Using index for group-by`) only when they are literals. As parameters
  of a prepared statement it reads every index entry of the listed entities for
  every day.
- `forEachSCDRow` forces `idx_valid_to_dataset` for snapshot reads with no entity
  `IN` list, or with a list of at least `scdValidToIndexMinEntities` over a
  window of at most `scdValidToIndexMaxWindow`. MySQL's own choice,
  `uniq_entity_bucket`, reads the rows since the start of retention however
  short the window is.
- `ResolveCVEChartEntities` forces `idx_valid_to_dataset` on `host_scd_refs`
  and `host_scd_data`, which hold `valid_to` with the CVE IDs, so it reads only
  the index entries of the rows live in the window and never the history before
  it. Once the window starts after the first collection since the upgrade, the
  `host_scd_data` range is empty. For a filter on CVSS alone it also starts from
  `cve_meta`'s score index (`STRAIGHT_JOIN`) and looks each CVE up among those
  CVEs, which reads indexes only. MySQL's own order reads a `cve_meta` row for
  every collected CVE: it is quicker while those rows are cached and reads up to
  a hundred times the pages when they are not. The forced order costs what
  `cve_meta` holds in the
  score range, whatever the instance collects.

Bucket boundaries are aligned to the client's local time via `tz_offset`
(`computeBucketRange`), so an "hourly" or "daily" chart lines up with the user's
day. A cve chart at a resolution under 24 hours repeats one value for the buckets
of a UTC day, since that is all the collector keeps; the buckets of the current
UTC day show the current state.

### Key invariant: nil vs empty

Several layers depend on the difference between a `nil` slice and an empty non-nil
slice. **Do not "normalize" one to the other.**

- `HostFilter.TeamIDs`: `nil` = no team filter (all hosts); `[]uint{}` = team user
  with zero teams → SQL emits `1=0` (see nothing); `[]uint{0}` = no-team hosts
  (`team_id IS NULL`).
- `GetSCDData`, `PlanSCDSnapshots` and `GetSCDSnapshotAt` `entityIDs`: `nil` =
  match every entity; `[]string{}` non-nil = match nothing (zero-valued buckets)
  without running a query.
- `TrackedCriticalCVEs` returns a non-nil empty slice when nothing matches so the
  caller can tell "filter resolved to empty" from "no filter."

## Scoping, config gating, and scrubbing

Whether a dataset collects at all is gated by `HistoricalDataSettings` in AppConfig
(global) and per-team config (`Features.HistoricalData`). The cron's scope resolver
translates these into `skip` / `disabledFleetIDs`.

When an admin **disables** a dataset, already-collected data must be removed. That
flip is handled by `fleet.OnHistoricalDataChanged` (in `server/fleet/historical_data.go`),
which enqueues a worker job *after* the config commit:

- **Global disable** → `chart_scrub_dataset_global` job →
  `Service.ScrubDatasetGlobal` → `DeleteAllForDataset` (batched delete of the
  dataset's rows in `host_scd_data`, then its reference rows, then the sets no
  row names).
- **Per-fleet disable** → `chart_scrub_dataset_fleet` job →
  `Service.ScrubDatasetFleet` → resolve the fleets' host IDs into a mask, then
  `ApplyScrubMaskToDataset` walks every `host_scd_data` row and `BlobANDNOT`s the
  mask out, then pages through the dataset's stored sets: each set that holds a
  host of the mask moves to the key of its scrubbed content, with the reference
  rows naming it, in one transaction per page. Left under its old key, a scrubbed
  set would be named again, hosts missing, the day a collection produced the
  original content. Both are idempotent.

The worker jobs live in `server/worker/chart_scrub.go`. Note the dataset-name
strings (`"uptime"`, `"cve"`) are mirrored in three places — the `Dataset.Name()`
return, the scrub job payloads, and `OnHistoricalDataChanged`'s change list. They
must stay in sync, since the `dataset` column is the join key for all of it.

## How to add a new dataset

Worked example: a "battery health" dataset showing how many hosts had a healthy
battery.

1. **Implement `api.Dataset`** in `server/chart/datasets.go`:

   ```go
   type BatteryDataset struct{}

   func (b *BatteryDataset) Name() string                       { return "battery" }
   func (b *BatteryDataset) DefaultResolutionHours() int        { return 24 }
   func (b *BatteryDataset) SampleStrategy() api.SampleStrategy { return api.SampleStrategySnapshot }
   func (b *BatteryDataset) DefaultVisualization() string       { return "line" }
   func (b *BatteryDataset) WriteBucketSize() time.Duration     { return time.Hour }

   func (b *BatteryDataset) Collect(ctx context.Context, store api.DatasetStore, now time.Time, disabledFleetIDs []uint) error {
       hostIDs, err := store.FindHealthyBatteryHostIDs(ctx, disabledFleetIDs) // new store method
       if err != nil {
           return err
       }
       bucketStart := now.UTC().Truncate(b.WriteBucketSize())
       // Snapshot: always record, even when empty, so open rows close.
       return store.RecordBucketData(ctx, b.Name(), bucketStart, b.WriteBucketSize(), b.SampleStrategy(),
           map[string]*roaring.Bitmap{"": chart.NewBitmap(hostIDs)})
   }
   ```

   Pick the strategy deliberately: *accumulate* for "seen doing X at any point"
   (uptime-like), *snapshot* for "in state X as of now" (inventory-like). Use a
   non-empty `entity_id` only if you need a sub-dimension you'll OR across (like
   per-CVE).

2. **Add the collection query** to the store. Define the method on **both**
   `api.DatasetStore` (`api/chart.go`) and `internal/types.Datastore`
   (`internal/types/chart.go`) — `Collect` only sees `DatasetStore`, but the
   concrete MySQL type must satisfy `types.Datastore` — then implement it in
   `internal/mysql/charts.go`. Keep these read-only and bounded; stream large joins
   (see `streamCVEHostPairs`).

3. **Register the dataset** in `cmd/fleet/serve.go::createChartBoundedContext`:

   ```go
   chartSvc.RegisterDataset(&chart.BatteryDataset{})
   ```

   An unregistered metric returns a 400 from `GetChartData`.

4. **Wire config gating** (if the dataset is opt-in/out): add a sub-key to
   `HistoricalDataSettings`, teach `Enabled(name)` about it, and add a row to the
   change list in `fleet.OnHistoricalDataChanged` so disabling it triggers a scrub.
   The scrub workers are dataset-agnostic and need no changes.

5. **Test** the collector and the read aggregation. MySQL-backed tests live in
   `internal/mysql/*_test.go`; service-level behavior in `internal/service/*_test.go`.

No migration is needed — new datasets reuse `host_scd_data`, keyed by the new
`dataset` string. A migration is only needed if you change the table shape (e.g. a
new column or index).

## How charts reach the frontend

- Route: `GET /api/_version_/fleet/charts/{metric}` (registered in
  `internal/service/handler.go`).
- Query params: `days` (daily points of a snapshot dataset can come back with
  fewer points than days, see the read path), `resolution` (hours), `tz_offset`
  (minutes, from JS `Date.getTimezoneOffset()`), `fleet_id` (note the
  teams→fleets rename — the wire name is `fleet_id`, the Go field stays
  `TeamID`), `label_ids`, `platforms`, `include_host_ids`, `exclude_host_ids`
  (comma lists).
- The response carries `visualization` (from `DefaultVisualization()`), so the
  frontend learns how to render each metric from the backend rather than hardcoding
  it.

## Testing

```bash
# Fast, no external deps (bitmap helpers, arch test):
go test ./server/chart/...

# MySQL-backed datastore + service tests:
MYSQL_TEST=1 go test ./server/chart/...

# A single test:
MYSQL_TEST=1 go test -run TestName ./server/chart/internal/mysql/...
```

`arch_test.go` is part of `go test ./server/chart/...` and will fail the build if a
package grows a forbidden dependency (e.g. an accidental `server/fleet` import).
When you add a store method, run `go test ./server/service/` too — uninitialized
mocks elsewhere can crash if an interface method is missing.

## File reference

| File | What's in it |
|------|--------------|
| `blob.go` | Bitmap encode/decode, storage-form vs op-form, set ops |
| `datasets.go` | `UptimeDataset`, `CVEDataset` — the `Dataset` implementations |
| `api/service.go` | `Service`, `ViewerProvider`, `CollectScopeFn`, `PlatformExpanderFn` |
| `api/chart.go` | `Dataset`, `DatasetStore`, `SampleStrategy`, request/response types |
| `api/http/types.go` | HTTP wire DTOs |
| `internal/types/chart.go` | `Datastore` interface, `HostFilter` (nil/empty semantics) |
| `internal/service/service.go` | `GetChartData`, scope/authz, scrub, bucket range math |
| `internal/service/host_cache.go` | Per-filter mask cache (TTL + singleflight) |
| `internal/service/handler.go` | Route registration + endpoint decode |
| `internal/mysql/data.go` | SCD read/write: `RecordBucketData`, `GetSCDData`, `PlanSCDSnapshots`, `GetSCDSnapshotAt`, cleanup, scrub |
| `internal/mysql/data_convert.go` | `ConvertOldSCDRows`: old rows of a snapshot dataset into reference rows and stored sets |
| `internal/mysql/charts.go` | Host-filter SQL, online-host query, CVE collection + tracked-CVE filter |
| `bootstrap/bootstrap.go` | `New(...)` — wires the context together |
| `arch_test.go` | Enforces the dependency rules above |

Related code outside this tree:

- `server/acl/chartacl/` — anti-corruption layer (viewer and platform expander adapters).
- `cmd/fleet/serve.go` — `createChartBoundedContext`, dataset registration.
- `cmd/fleet/cron.go` — collection schedule, scope resolver, cleanup.
- `server/worker/chart_scrub.go` — scrub worker jobs.
- `server/fleet/historical_data.go` — config-flip → scrub/activity orchestration.
- `server/datastore/mysql/migrations/tables/20260423161823_AddHostSCDData.go` — the `host_scd_data` migration.
- `server/datastore/mysql/migrations/tables/20261209224406_AddHostSCDSetsAndRefs.go` — the `host_scd_sets` and `host_scd_refs` migration.
- `tools/charts-backfill/`, `tools/charts-collect/` — dev tools (see below).

## Dev tools: populating chart data

In dev you usually don't have hours of real collection history to chart. Two
standalone tools under `tools/` write directly to `host_scd_data` so you have
something to render. For cve they write old rows (see above), which the chart
reads as history; the server itself keeps cve in `host_scd_sets` and
`host_scd_refs`, and once it has collected cve it converts and deletes old rows
after each collection, keeping only the midnights before its own rows start. Each has its own README with the full flag reference; this is
the orientation.

### `tools/charts-backfill` — synthetic history

Generates **fake but realistically-shaped** history for a dataset. This is the one
you want for frontend work or eyeballing a chart — point it at your local DB and it
fabricates days of data in seconds. Safe to re-run (ODKU merge), always writes
roaring encoding.

Crucially, it backfills in the mode that **matches the dataset's
`SampleStrategy`** so the data looks like what production would eventually produce:

- **Accumulate datasets** (uptime) → 24 independent hourly rows per day,
  each a fresh random sample, each bounded to its single hour.
- **Snapshot datasets** (cve) → per-entity state-segment rows: most entities get one
  long open row, a small fraction "flip" on day boundaries to produce closed
  segments. CVE cardinality follows a long-tail distribution (most CVEs touch a
  handful of hosts, a few are browser/kernel-wide) so unioning hundreds of entities
  doesn't saturate at fleet size. The final segment per entity stays open
  (`valid_to` = sentinel). The live collector does not compare against it: its
  next collection closes every open old row at its bucket start and continues in
  its own tables, and once it has collected, the chart counts only the CVEs with
  an open reference row.

```bash
# 30 days of uptime for all hosts in the local DB:
go run ./tools/charts-backfill --dataset uptime --days 30

# CVE data using the same CVE set production would track:
go run ./tools/charts-backfill --dataset cve --days 30 --use-tracked-cves

# Scope to specific hosts / entities / a custom DSN:
go run ./tools/charts-backfill --dataset uptime --days 7 --host-ids 1,2,3
go run ./tools/charts-backfill --dataset cve --days 30 --entity-ids CVE-2024-1,CVE-2024-2
go run ./tools/charts-backfill --mysql-dsn "fleet:fleet@tcp(localhost:3306)/fleet"
```

Key flags: `--dataset` (default `uptime`), `--days` (30), `--start-date`
(`YYYY-MM-DD`, defaults to `now - days`), `--host-ids` (default: all hosts),
`--entity-ids`, `--use-tracked-cves` (cve only — auto-discovers entity IDs via the
production tracked-CVE query; needs vuln data populated), `--mysql-dsn`. Full table
in `tools/charts-backfill/README.md`.

If you add a snapshot-strategy dataset, add its name to `snapshotDatasets` in
`tools/charts-backfill/main.go` (and a density range in `densityRange`) so the tool
generates it in the right shape; otherwise it defaults to the accumulate/hourly
model.

### `tools/charts-collect` — real data from a live Fleet

The other tool pulls **real** state from a running Fleet instance over the REST API
(currently uptime + CVE) and writes it into a local DB. It's the out-of-process
stand-in for the in-server collection cron — designed to run hourly against e.g.
dogfood. Use this when you want a chart backed by real fleet data rather than
synthetic noise.

```bash
go run ./tools/charts-collect --fleet-url https://dogfood.fleetdm.com --fleet-token <token>
```

Targets are also configurable via `FLEET_URL` / `FLEET_TOKEN` / `MYSQL_DSN`, and
the DSN falls back to the standard `FLEET_MYSQL_*` env vars. See
`tools/charts-collect/README.md`.

> Both tools duplicate a few storage constants (the `9999-12-31` open sentinel,
> upsert batch size, roaring encoding) because they write `host_scd_data`
> out-of-process and can't import the internal mysql package. If you change the
> storage format or those constants in `internal/mysql/data.go`, update the tools to
> match. They do not write stored sets: `charts-collect` reconciles cve against
> the open rows of `host_scd_data`, as the server did before stored sets, so use
> its cve data on a database no Fleet server collects cve data into.
