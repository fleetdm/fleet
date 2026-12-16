package mysql

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/jmoiron/sqlx"
)

const (
	aggregatedStatsTypeMunkiVersions        = "munki_versions"
	aggregatedStatsTypeMunkiIssues          = "munki_issues"
	aggregatedStatsTypeOSVersions           = "os_versions"
	aggregatedStatsTypePolicyViolationsDays = "policy_violation_days"
	aggregatedStatsTypeAIGeneratedProfiles  = "ai_generated_profiles"
	// those types are partial because the actual stats type is by platform,
	// which is computed with this stats type and the platform type (see
	// platformKey function).
	aggregatedStatsTypeMDMStatusPartial    = "mdm_status"
	aggregatedStatsTypeMDMSolutionsPartial = "mdm_solutions"
)

// scheduledQueryPerfStatsQuery groups a query's stats by host once and picks the p50/p95 of the per-host average
// user and system time from that one result. The percentile is the value at row FLOOR(hosts * p) + 1 in ascending
// order. With no executions it returns NULL percentiles and 0 total executions.
const scheduledQueryPerfStatsQuery = `
WITH per_host AS (
	SELECT SUM(user_time) / SUM(executions) AS avg_user_time,
		SUM(system_time) / SUM(executions) AS avg_system_time,
		SUM(executions) AS host_executions
	FROM scheduled_query_stats
	WHERE scheduled_query_id = ? AND executions > 0
	GROUP BY host_id
), ranked AS (
	SELECT avg_user_time, avg_system_time, host_executions,
		ROW_NUMBER() OVER (ORDER BY avg_user_time) AS user_time_row,
		ROW_NUMBER() OVER (ORDER BY avg_system_time) AS system_time_row,
		COUNT(*) OVER () AS host_count
	FROM per_host
)
SELECT
	MAX(CASE WHEN user_time_row = FLOOR(host_count * 0.5) + 1 THEN avg_user_time END) AS user_time_p50,
	MAX(CASE WHEN user_time_row = FLOOR(host_count * 0.95) + 1 THEN avg_user_time END) AS user_time_p95,
	MAX(CASE WHEN system_time_row = FLOOR(host_count * 0.5) + 1 THEN avg_system_time END) AS system_time_p50,
	MAX(CASE WHEN system_time_row = FLOOR(host_count * 0.95) + 1 THEN avg_system_time END) AS system_time_p95,
	COALESCE(SUM(host_executions), 0) AS total_executions
FROM ranked`

func getPerfStatsQuery(aggregate fleet.AggregatedStatsType) string {
	switch aggregate { //nolint:gocritic // ignore singleCaseSwitch
	case fleet.AggregatedStatsTypeScheduledQuery:
		return scheduledQueryPerfStatsQuery
	}
	return ""
}

func (ds *Datastore) UpdateQueryAggregatedStats(ctx context.Context) error {
	// Only process queries that actually have execution data in
	// scheduled_query_stats, instead of walking all query IDs (most of
	// which are saved/unscheduled queries with no stats). This avoids
	// running the expensive stats query for queries that have none.
	rows, err := ds.reader(ctx).QueryxContext(ctx,
		`SELECT q.id FROM queries q WHERE EXISTS (SELECT 1 FROM scheduled_query_stats sqs WHERE sqs.scheduled_query_id = q.id AND sqs.executions > 0)`)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "querying query ids with execution data")
	}
	defer rows.Close()

	for rows.Next() {
		var queryID uint
		if err := rows.Scan(&queryID); err != nil {
			return ctxerr.Wrap(ctx, err, "scanning query id")
		}
		if err := ds.CalculateAggregatedPerfStatsPercentiles(
			ctx, fleet.AggregatedStatsTypeScheduledQuery, queryID,
		); err != nil {
			return ctxerr.Wrap(ctx, err, "calculating stats for query")
		}
	}
	return rows.Err()
}

// deleteQueryStatsBatchSize is a var so tests can exercise multiple batches.
var deleteQueryStatsBatchSize = 5000

// Test hook run after each stats delete batch. It gets the datastore because MySQL tests run in parallel.
var deleteQueryStatsAfterBatchHook func(*Datastore)

// DeleteOrphanedQueryStats deletes stats left behind when deleteQueryStats fails, e.g. on a lock
// wait timeout during a bulk report delete.
func (ds *Datastore) DeleteOrphanedQueryStats(ctx context.Context) error {
	var queryIDs []uint
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &queryIDs,
		`SELECT DISTINCT scheduled_query_id FROM scheduled_query_stats WHERE scheduled_query_id NOT IN (SELECT id FROM queries)`); err != nil {
		return ctxerr.Wrap(ctx, err, "selecting stats of deleted queries")
	}
	for _, queryID := range queryIDs {
		if err := ds.deleteQueryStatsInBatches(ctx, queryID); err != nil {
			return err
		}
	}
	if _, err := ds.writer(ctx).ExecContext(ctx,
		`DELETE FROM aggregated_stats WHERE type = ? AND id NOT IN (SELECT id FROM queries)`,
		fleet.AggregatedStatsTypeScheduledQuery); err != nil {
		return ctxerr.Wrap(ctx, err, "deleting aggregated stats of deleted queries")
	}
	return nil
}

// deleteQueryStatsInBatches deletes the stats of a query in batches, so large deletes don't hit lock wait timeouts.
func (ds *Datastore) deleteQueryStatsInBatches(ctx context.Context, queryID uint) error {
	for {
		res, err := ds.writer(ctx).ExecContext(ctx,
			`DELETE FROM scheduled_query_stats WHERE scheduled_query_id = ? LIMIT ?`, queryID, deleteQueryStatsBatchSize)
		if err != nil {
			return ctxerr.Wrapf(ctx, err, "deleting stats of query %d", queryID)
		}
		if deleteQueryStatsAfterBatchHook != nil {
			deleteQueryStatsAfterBatchHook(ds)
		}
		if n, _ := res.RowsAffected(); n < int64(deleteQueryStatsBatchSize) {
			return nil
		}
	}
}

// CalculateAggregatedPerfStatsPercentiles calculates the aggregated user/system time performance statistics for the given query.
func (ds *Datastore) CalculateAggregatedPerfStatsPercentiles(ctx context.Context, aggregate fleet.AggregatedStatsType, queryID uint) error {
	// Before calling this method to update stats after a live query, we make sure the reader (replica) is up-to-date with the latest stats.
	// We are using the reader because the below SELECT query is expensive, and we don't want to impact the performance of the writer.
	var perfStats struct {
		UserTimeP50     sql.NullFloat64 `db:"user_time_p50"`
		UserTimeP95     sql.NullFloat64 `db:"user_time_p95"`
		SystemTimeP50   sql.NullFloat64 `db:"system_time_p50"`
		SystemTimeP95   sql.NullFloat64 `db:"system_time_p95"`
		TotalExecutions int             `db:"total_executions"`
	}
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &perfStats, getPerfStatsQuery(aggregate), queryID); err != nil {
		return ctxerr.Wrapf(ctx, err, "getting performance stats for %s %d", aggregate, queryID)
	}

	// Percentiles are left out when there are no executions.
	statsMap := map[string]any{"total_executions": perfStats.TotalExecutions}
	for key, val := range map[string]sql.NullFloat64{
		"user_time_p50":   perfStats.UserTimeP50,
		"user_time_p95":   perfStats.UserTimeP95,
		"system_time_p50": perfStats.SystemTimeP50,
		"system_time_p95": perfStats.SystemTimeP95,
	} {
		if val.Valid {
			statsMap[key] = val.Float64
		}
	}

	statsJson, err := json.Marshal(statsMap)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "marshaling stats")
	}

	// NOTE: this function gets called for query and scheduled_query, so the id
	// refers to a query/scheduled_query id, and it never computes "global"
	// stats. For that reason, we always set global_stats=0.
	_, err = ds.writer(ctx).ExecContext(
		ctx,
		`
		INSERT INTO aggregated_stats(id, type, global_stats, json_value)
		VALUES (?, ?, 0, ?)
		ON DUPLICATE KEY UPDATE json_value=VALUES(json_value)
		`,
		queryID, aggregate, statsJson,
	)
	if err != nil {
		return ctxerr.Wrapf(ctx, err, "inserting stats for %s id %d", aggregate, queryID)
	}
	return nil
}
