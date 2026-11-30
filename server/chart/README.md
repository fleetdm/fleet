# Chart bounded context

Time-series charting for the Fleet dashboard. Given a metric like "how many hosts
were online" or "how many hosts were affected by a critical CVE," this package
records a per-hour history and serves it back as bucketed data points the frontend
renders as a line, checkerboard, etc.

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
datastore folds that observation into a slowly-changing-dimension (SCD) history in
the `host_scd_data` table. The `cve` dataset instead keeps each CVE's current host
set and what changed each hour (the [change storage](#change-storage-cve-only)).

On read, a chart request resolves which hosts the caller may see (a "filter mask"
bitmap), ORs the SCD history into one host-set per bucket, ANDs each bucket's
host-set against the mask, and returns the population count per bucket. Everything is set
math on bitmaps; a "value" on the chart is always a distinct-host count.

```
collection cron (cmd/fleet/cron.go)
  └─ Service.CollectDatasets(scope)
       └─ Dataset.Collect()  ──reads hosts──▶ DatasetStore (FindOnlineHostIDs, AffectedHostIDsByCVE, …)
            └─ store.RecordBucketData(strategy, map[entity]*bitmap)  ──writes──▶ host_scd_data
               (cve: RecordSCDChanges ──writes──▶ change storage; host_scd_data only until
                its history is converted, then RetireSCDData deletes its rows there)

HTTP GET /api/_version_/fleet/charts/{metric}
  └─ getChartDataEndpoint ─▶ Service.GetChartData()
       ├─ ViewerProvider.ViewerScope()      → team scope for authz + data
       ├─ authz.Authorize()                 → fail closed
       ├─ GetHostIDsForFilter() → mask      → cached per filter (hostFilterCache)
       └─ GetSCDData(...) ORs rows per bucket, AND mask, popcount ─▶ []DataPoint
          (cve: ReplaySCDChanges(...) once the change storage covers the window)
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

Every dataset except `cve` is stored in one table, `host_scd_data` (`cve` uses it
only until its history is converted to the [change
storage](#change-storage-cve-only)):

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

### Change storage (`cve` only)

The `cve` dataset is recorded in a second form that stores what changed instead
of a full host set per change. Until the history collected before it is
converted, it is written next to `host_scd_data`; afterwards `cve` writes only
the change storage and its `host_scd_data` rows are deleted (see [Retiring the
full copies](#retiring-the-full-copies-cve)). `GetChartData` answers a `cve`
request from it once it covers the request's window (see [Replay
read](#replay-read-change-storage)).

- `host_scd_entities` gives each `(dataset, entity_id)` a small integer key.
- `host_scd_current` holds each entity's host set now, keyed by `(dataset,
  entity_key)`. An entity with no hosts has no row.
- `host_scd_changes` holds what changed, packed by hour: primary key `(dataset,
  changed_at, seq)`, and `changes` lists, for each entity that changed, its key
  and the hosts added and removed (`changesEncodingV1` in
  `internal/mysql/changes.go`). A row is capped at `scdChangeRowBytes` (1 MB), so
  an hour with many changes takes several rows. A change at hour `t` counts for
  bucket ends after `t`, like a `host_scd_data` row with `valid_from = t`.
- `host_scd_change_state` has one row per dataset: `changes_from` is the hour of
  the first collection that wrote changes, and `covered_from` is the instant from
  which the changes are complete. It starts equal to `changes_from` and moves to
  `changes_from - 32 days` when the history collected before it has been
  converted (see [Converting history](#converting-history-change-storage));
  `convert_cursor` is that conversion's progress. Cleanup does not move
  `covered_from`, so changes older than the retention cutoff are gone even when
  `covered_from` is earlier; reads must stay within retention.

The writers of the change storage (collection, conversion, and both scrubs)
hold a per-dataset MySQL named lock (`withSCDChangeLock`), because each one
writes from what it read. Collection and conversion skip their work when the
lock is held and return `api.ErrChangeStorageBusy`; the scrubs wait for it. A
collection skipped this way records its hour's changes at the next collection's
hour, as after a failure, so replay lags the snapshot read by one hour there.

The state at an instant is the current sets with every change at or after it
undone. The layout is packed by hour because a chart request reads every change in its
window, newest first; one row per entity per hour made the keys outweigh the
payload and the read cost several times more pages.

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
  (`BlobAND/OR/ANDNOT`, `BlobPopcount`) and change detection. Built by `NewBitmap`
  or `DecodeBitmap`.

Encoding-awareness is confined to `DecodeBitmap` (storage→op) and `BitmapToBlob`
(op→storage). The rest of the code works in op form and never thinks about bytes.
Change detection compares op-form bitmaps with `roaring.Equals` — never bytes,
because a dense row and a roaring row can represent the same set with different
bytes.

## Sample strategies

A dataset declares a `SampleStrategy` that governs how observations combine within
a write-bucket and how rows collapse across buckets. **All collectors write at 1h
granularity** regardless of the *display* resolution requested at read time.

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

*"state as of the end of the bucket."* Used by **cve**.

- **Write:** rows align to 1h boundaries. The latest sample in a write-bucket
  overwrites via ODKU (last-write-wins). Across buckets, **unchanged** state keeps
  the row open (`valid_to` stays sentinel); a **changed** sample closes the prior
  row at the new boundary and opens a new one. An entity that disappears from the
  input has its open row closed.
- **Read:** OR every row active at `bucketEnd` (`valid_from < bucketEnd <=
  valid_to`). The write path keeps at most one such row per entity.

> **Snapshot collectors must call `RecordBucketData` even with an empty map.** An
> empty input is meaningful — it means "no entities are in the tracked state right
> now," which must close any still-open rows. Accumulate short-circuits on empty
> (nothing to merge, no state to reconcile). See the comments in `datasets.go`
> (`CVEDataset.Collect`) and `data.go` (`RecordBucketData`). The exception is
> `cve` once its history is converted: it no longer writes `host_scd_data` at all,
> and `RecordSCDChanges` gives the same meaning to an empty map.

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
   strategy. `CVEDataset.Collect` first asks `SCDHistoryConverted`, and once the
   history is converted it skips `RecordBucketData`.
5. `RecordBucketData` dispatches to `recordAccumulate` or `recordSnapshot`, which
   serialize via `BitmapToBlob` and upsert.
6. `CVEDataset.Collect` then calls `RecordSCDChanges` with the same bitmaps. It
   reads the current sets from the primary, and for each entity writes the hosts
   added and removed since the last call. Each transaction writes one
   `host_scd_changes` row together with the current sets of the entities it
   covers. A second call in the same hour appends rows with the changes since the
   first. The first call for a dataset starts from the `host_scd_data` rows live
   just before the hour, so its changes are true differences from the stored
   history; on a new install every set is written as added.
7. Until the history is converted, `CVEDataset.Collect` then converts the history
   collected before the change storage started, a step at a time, for up to
   `cveConvertBudget` (5 minutes) per collection and at least one step. See
   [Converting history](#converting-history-change-storage). Once it is
   converted, it deletes the dataset's `host_scd_data` rows instead. See
   [Retiring the full copies](#retiring-the-full-copies-cve).

### Converting history (change storage)

`ConvertSCDHistory` (`internal/mysql/convert.go`) writes changes for the
`host_scd_data` history in `[changes_from - 32 days, changes_from)`, so replay
can answer a 31-day request soon after an upgrade. Replay reads changes from less
than 31 days back, so nothing earlier is converted. The collector owns every
change from `changes_from` on.

- An entity's host set at an instant is the union of its rows with
  `valid_from <= instant < valid_to`, which is what the snapshot read counts at a
  bucket end after that instant. A change is written at every instant where that
  set changes: where a row starts, and where one ends without a replacement.
- One call converts `scdConvertStepHours` (24) hours and saves `convert_cursor`.
  A step starts by loading the rows live just before the cursor, walks the rows
  starting within the step in `valid_from` order, and holds about one host set
  per entity. It first deletes the changes in its range, so a step repeated
  after a failure writes the same rows. When nothing is live it skips to the
  next row's start, so a new install finishes on the first step.
- The last step sets `covered_from` to `changes_from - 32 days`.
- A scrub between two steps is safe because each step reloads its starting
  state from `host_scd_data`, which the scrub has already cleared.

### Retiring the full copies (`cve`)

Once `SCDHistoryConverted` reports the conversion complete (`convert_cursor` has
reached `changes_from`), nothing reads the `cve` rows in `host_scd_data`:
`covered_from` is then 32 days before `changes_from`, so replay answers every
request within retention.

- `CVEDataset.Collect` stops calling `RecordBucketData` for `cve`.
- It then calls `RetireSCDData` (`internal/mysql/retire.go`), which deletes up to
  `scdRetireBatch` (1,000) of the dataset's `host_scd_data` rows per call, for up
  to `cveRetireBudget` (5 minutes) per collection and at least one call.
  `RetireSCDData` checks the conversion itself and deletes nothing before it
  completes. Other datasets' rows are not touched.
- A global scrub deletes the state row, so a dataset enabled again starts over:
  the change storage starts from what `host_scd_data` holds (nothing after the
  scrub), the conversion completes on its first step, and the next collection
  stops writing `host_scd_data` again.

Retention: a separate cleanup cron calls `CleanupData(days)` →
`CleanupSCDData`, which deletes *closed* rows older than the cutoff in batches.
Open rows (sentinel `valid_to`) are never deleted. It also deletes
`host_scd_changes` rows older than the cutoff; current sets are kept.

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
5. **Aggregate buckets.** For `cve`, `SCDChangesCoverage` reads the change
   storage's state. When its history is converted, or `covered_from` is at or
   before the end of the first bucket, `ReplaySCDChanges` answers the request
   (see [Replay read](#replay-read-change-storage)). A converted history always
   replays because its `host_scd_data` rows are deleted, and a failed lookup
   fails the request rather than reading them.
   Otherwise `GetSCDData` streams the rows overlapping the range one
   at a time and ORs each into one accumulator per bucket it counts for (per
   strategy), so memory is bounded by the bucket count, not the rows read. Each
   accumulator is then AND-ed with the mask → `popcount` → one `DataPoint`. Zero
   buckets are emitted as `0`, not omitted. Entity lists longer than
   `scdEntityInListMax` are filtered in Go rather than sent as an `IN` list, which
   MySQL stops using for an index range at a few thousand IDs.
6. **Respond** with metric, visualization, `TotalHosts` (popcount of the mask),
   resolution label, applied filters, and the data points.

The storage work of steps 4 and 5, including resolving the CVE filters to entity
IDs and either read, runs under a 30-second deadline (`chartRequestTimeout`). When it fires the
request returns a 422 asking the user to narrow the filters.

Bucket boundaries are aligned to the client's local time via `tz_offset`
(`computeBucketRange`), so an "hourly" or "daily" chart lines up with the user's
day.

### Replay read (change storage)

`ReplaySCDChanges` (`internal/mysql/replay.go`) answers a snapshot request from
the change storage and returns what `GetSCDData` returns for the same history,
with the same labels and the same `nil`/empty meaning of the mask and the entity
list. `GetChartData` uses it for `cve` when `covered_from` is at or before the
end of the request's first bucket, so every bucket it returns holds the
history. Before the history collected ahead of the change storage is converted,
that is only windows that start after `changes_from`; once conversion
completes, it answers every request.

1. Resolve the entity IDs to keys through `host_scd_entities` (an `IN` list up to
   `scdEntityInListMax`, else every key of the dataset filtered in Go).
2. Load the current sets of those entities and count, for each host in the mask,
   how many of them hold it. The counters are sized by the mask's largest host ID.
3. Stream the change rows from the first bucket's end on, newest first. Before
   undoing a change, record every bucket whose end is after it (the number of
   hosts with a count above zero). Undoing decrements the hosts added and
   increments the hosts removed. Rows are read whole whatever the filter; only
   the matching entities' bitmaps are decoded.

All reads run in one read-only transaction, so a collection that commits part
way through cannot leave a change whose effect is missing from the current sets
already read. Only buckets that end at or after `covered_from` hold the history:
while a conversion is part way, earlier buckets hold a mix of the state the
change storage started from and the converted changes.

### Key invariant: nil vs empty

Several layers depend on the difference between a `nil` slice and an empty non-nil
slice. **Do not "normalize" one to the other.**

- `HostFilter.TeamIDs`: `nil` = no team filter (all hosts); `[]uint{}` = team user
  with zero teams → SQL emits `1=0` (see nothing); `[]uint{0}` = no-team hosts
  (`team_id IS NULL`).
- `GetSCDData` `entityIDs`: `nil` = match every entity; `[]string{}` non-nil = match
  nothing (zero-valued buckets) without running a query.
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
  `Service.ScrubDatasetGlobal` → `DeleteAllForDataset` (batched delete of all rows
  for the dataset, then its change storage, state row first, under the change
  storage lock).
- **Per-fleet disable** → `chart_scrub_dataset_fleet` job →
  `Service.ScrubDatasetFleet` → resolve the fleets' host IDs into a mask, then
  `ApplyScrubMaskToDataset` walks every row and `BlobANDNOT`s the mask out, then
  does the same to the dataset's current sets and changes under the change
  storage lock, deleting what is left empty. Both are idempotent. Once the `cve`
  rows of `host_scd_data` are retired, only the change storage holds `cve` hosts.

The worker jobs live in `server/worker/chart_scrub.go`. Note the dataset-name
strings (`"uptime"`, `"cve"`) are mirrored in three places — the `Dataset.Name()`
return, the scrub job payloads, and `OnHistoricalDataChanged`'s change list. They
must stay in sync, since `host_scd_data.dataset` is the join key for all of it.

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

   func (b *BatteryDataset) Collect(ctx context.Context, store api.DatasetStore, now time.Time, disabledFleetIDs []uint) error {
       hostIDs, err := store.FindHealthyBatteryHostIDs(ctx, disabledFleetIDs) // new store method
       if err != nil {
           return err
       }
       bucketStart := now.UTC().Truncate(time.Hour)
       // Snapshot: always record, even when empty, so open rows close.
       return store.RecordBucketData(ctx, b.Name(), bucketStart, time.Hour, b.SampleStrategy(),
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
- Query params: `days`, `resolution` (hours), `tz_offset` (minutes, from JS
  `Date.getTimezoneOffset()`), `fleet_id` (note the teams→fleets rename — the wire
  name is `fleet_id`, the Go field stays `TeamID`), `label_ids`, `platforms`,
  `include_host_ids`, `exclude_host_ids` (comma lists).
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
| `internal/mysql/data.go` | SCD read/write: `RecordBucketData`, `GetSCDData`, cleanup, scrub |
| `internal/mysql/changes.go` | Change storage: `RecordSCDChanges`, its encoding, writer lock, cleanup and scrub |
| `internal/mysql/convert.go` | Conversion of `host_scd_data` history into changes: `ConvertSCDHistory` |
| `internal/mysql/retire.go` | Deleting `host_scd_data` rows once converted: `SCDHistoryConverted`, `RetireSCDData` |
| `internal/mysql/replay.go` | Replay read of the change storage: `ReplaySCDChanges`, `SCDChangesCoverage` |
| `internal/mysql/charts.go` | Host-filter SQL, online-host query, CVE collection + tracked-CVE filter |
| `bootstrap/bootstrap.go` | `New(...)` — wires the context together; `NewDevStore` for the dev tools |
| `arch_test.go` | Enforces the dependency rules above |

Related code outside this tree:

- `server/acl/chartacl/` — anti-corruption layer (viewer and platform expander adapters).
- `cmd/fleet/serve.go` — `createChartBoundedContext`, dataset registration.
- `cmd/fleet/cron.go` — collection schedule, scope resolver, cleanup.
- `server/worker/chart_scrub.go` — scrub worker jobs.
- `server/fleet/historical_data.go` — config-flip → scrub/activity orchestration.
- `server/datastore/mysql/migrations/tables/20260423161823_AddHostSCDData.go` — the table migration.
- `server/datastore/mysql/migrations/tables/20261124201140_AddHostSCDChanges.go` — the change storage tables.
- `tools/charts-backfill/`, `tools/charts-collect/` — dev tools (see below).

## Dev tools: populating chart data

In dev you usually don't have hours of real collection history to chart. Two
standalone tools under `tools/` write chart history so you have something to
render: `uptime` straight into `host_scd_data`, and `cve` through the chart store
(`bootstrap.NewDevStore`), so it lands in the change storage like the live
collector's. Each has its own README with the full flag reference; this is the
orientation.

### `tools/charts-backfill` — synthetic history

Generates **fake but realistically-shaped** history for a dataset. This is the one
you want for frontend work or eyeballing a chart — point it at your local DB and it
fabricates days of data in seconds. Always writes roaring encoding.

Crucially, it backfills in the mode that **matches the dataset's
`SampleStrategy`** so the data looks like what production would eventually produce:

- **Accumulate datasets** (uptime) → 24 independent hourly rows per day,
  each a fresh random sample, each bounded to its single hour. Safe to re-run
  (ODKU merge).
- **Snapshot datasets** (cve) → per-entity state segments: most entities keep one
  host set, a small fraction "flip" on day boundaries. CVE cardinality follows a
  long-tail distribution (most CVEs touch a handful of hosts, a few are
  browser/kernel-wide) so unioning hundreds of entities doesn't saturate at fleet
  size. The tool deletes the dataset's chart history first, records each day's
  host sets with `RecordSCDChanges`, oldest first, and completes the conversion,
  so the live collector continues from the last day's sets and writes no
  `host_scd_data` rows for it.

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
synthetic noise. Its CVE host sets go through `CVEDataset.Collect`, so they are
recorded exactly as the in-server collector records them.

```bash
go run ./tools/charts-collect --fleet-url https://dogfood.fleetdm.com --fleet-token <token>
```

Targets are also configurable via `FLEET_URL` / `FLEET_TOKEN` / `MYSQL_DSN`, and
the DSN falls back to the standard `FLEET_MYSQL_*` env vars. See
`tools/charts-collect/README.md`.

> The `uptime` writers in both tools duplicate the `host_scd_data` row format
> (roaring encoding, hour-bounded rows) because they write it out-of-process and
> can't import the internal mysql package. If you change that format in
> `internal/mysql/data.go`, update the tools to match.
