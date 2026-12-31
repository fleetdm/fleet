// Package mysql provides the MySQL datastore implementation for the chart bounded context.
package mysql

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/RoaringBitmap/roaring"
	"github.com/fleetdm/fleet/v4/server/chart/api"
	"github.com/fleetdm/fleet/v4/server/chart/internal/types"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	platform_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/jmoiron/sqlx"
)

// onlineIntervalBufferSeconds mirrors fleet.OnlineIntervalBuffer (the grace
// period added on top of a host's own check-in interval before it's
// considered offline). Duplicated rather than imported because the chart
// bounded context must not depend on server/fleet — arch test enforced.
const onlineIntervalBufferSeconds = 60

// mobileOnlineWindowSeconds is the window within which an MDM-only
// (iOS/iPadOS/tvOS/Android) host's most recent MDM activity signal must fall for
// it to count as online. These devices have no osquery check-in interval
// (distributed_interval/config_tls_refresh are 0), so instead of a per-host
// interval we anchor the window to the iOS/iPadOS refetch cadence (1h; see
// ListIOSAndIPadOSToRefetch) plus the 10m cron tick that dispatches it plus
// the same grace buffer used for osquery hosts.
// Sourced from api.MobileOnlineWindowSeconds so the fleet-side sync test
// (TestMobileOnlineWindowMatchesChart) catches drift with
// fleet.MobileOnlineWindow.
const mobileOnlineWindowSeconds = api.MobileOnlineWindowSeconds

// neverTimestamp mirrors server.NeverTimestamp, the sentinel written to
// detail_updated_at before a host's first full detail refetch. Duplicated
// rather than imported because the chart bounded context must not depend on the
// server package — arch test enforced.
const neverTimestamp = "2000-01-01 00:00:00"

// Datastore is the MySQL implementation of the chart datastore.
type Datastore struct {
	primary *sqlx.DB
	replica *sqlx.DB
	logger  *slog.Logger
}

// NewDatastore creates a new MySQL datastore for the chart bounded context.
func NewDatastore(conns *platform_mysql.DBConnections, logger *slog.Logger) *Datastore {
	return &Datastore{primary: conns.Primary, replica: conns.Replica, logger: logger}
}

// Ensure Datastore implements types.Datastore at compile time.
var _ types.Datastore = (*Datastore)(nil)

func (ds *Datastore) reader(ctx context.Context) sqlx.QueryerContext {
	if ctxdb.IsPrimaryRequired(ctx) {
		return ds.primary
	}
	return ds.replica
}

func (ds *Datastore) writer(_ context.Context) *sqlx.DB {
	return ds.primary
}

// rebind rewrites a query from ? placeholders to the driver-specific format.
func (ds *Datastore) rebind(query string) string {
	return ds.primary.Rebind(query)
}

func (ds *Datastore) GetHostIDsForFilter(ctx context.Context, hostFilter *types.HostFilter) ([]uint, error) {
	subquery, args := buildHostFilterClauses(hostFilter)

	query := fmt.Sprintf(`SELECT h.id FROM hosts h WHERE 1=1 %s`, subquery)

	query, args, err := sqlx.In(query, args...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "expand host IDs filter query args")
	}
	query = ds.rebind(query)

	var ids []uint
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &ids, query, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get host IDs for filter")
	}
	return ids, nil
}

// FindOnlineHostIDs returns host IDs that are "online" at `now`, using a
// platform-specific predicate:
//
//   - Non-mobile (osquery-capable) hosts use the same predicate as the hosts
//     list status=online filter (filterHostsByStatus in
//     server/datastore/mysql/hosts.go): a host_seen_times row whose seen_time
//     falls within the host's own check-in interval (LEAST of
//     distributed_interval and config_tls_refresh) plus the OnlineIntervalBuffer
//     grace period.
//   - MDM-only hosts (iOS, iPadOS, tvOS, Android) have no osquery check-in interval, so
//     they use their MDM activity signal — the most recent of
//     nano_seen_times.seen_time (bumped on every MDM check-in, and only
//     considered for enabled enrollments since the seen time is also bumped when
//     an enrollment is disabled on checkout) and
//     host_seen_times.seen_time, falling back to detail_updated_at (the
//     neverTimestamp sentinel treated as null) — within mobileOnlineWindowSeconds
//     of `now`. There is deliberately no created_at fallback: a freshly enrolled
//     device that never checked in is not "online".
func (ds *Datastore) FindOnlineHostIDs(ctx context.Context, now time.Time, disabledFleetIDs []uint) ([]uint, error) {
	query := fmt.Sprintf(`
		SELECT h.id
		FROM hosts h
			LEFT JOIN host_seen_times hst ON h.id = hst.host_id
			LEFT JOIN nano_enrollments ne ON ne.id = h.uuid
				AND ne.enabled = 1
				AND ne.type IN ('Device', 'User Enrollment (Device)')
			LEFT JOIN nano_seen_times nst ON nst.id = ne.id
		WHERE (
			(
				h.platform NOT IN ('ios', 'ipados', 'tvos', 'android')
				AND hst.seen_time IS NOT NULL
				AND DATE_ADD(hst.seen_time,
					INTERVAL LEAST(h.distributed_interval, h.config_tls_refresh) + %d SECOND
				) > ?
			)
			OR
			(
				h.platform IN ('ios', 'ipados', 'tvos', 'android')
				AND DATE_ADD(
					COALESCE(
						GREATEST(
							COALESCE(hst.seen_time, nst.seen_time),
							COALESCE(nst.seen_time, hst.seen_time)
						),
						NULLIF(h.detail_updated_at, ?)
					),
					INTERVAL %d SECOND
				) > ?
			)
		)`, onlineIntervalBufferSeconds, mobileOnlineWindowSeconds)
	args := []any{now.UTC(), neverTimestamp, now.UTC()}

	if len(disabledFleetIDs) > 0 {
		query += ` AND (h.team_id IS NULL OR h.team_id NOT IN (?))`
		args = append(args, disabledFleetIDs)
	}

	expanded, expandedArgs, err := sqlx.In(query, args...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "expand online host args")
	}
	expanded = ds.rebind(expanded)

	var ids []uint
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &ids, expanded, expandedArgs...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "find online host IDs")
	}
	return ids, nil
}

// The matcher list exists as a performance optimization that bounds which CVEs
// the chart collects. Collection RAM is no longer the constraint (bits are set
// into roaring bitmaps while streaming — see streamCVEHostPairs); the list now
// bounds the join size and the host_scd_data row count per bucket.

// cveSoftwareMatcher filters `software` rows by a MySQL LIKE pattern and an
// optional source allowlist. Empty Sources means any source. Category groups
// the matcher under one of the api.CVECategory* keys so the read-time filter
// can include/exclude whole categories.
type cveSoftwareMatcher struct {
	Category    string
	NamePattern string
	Sources     []string
}

// trackedCVESoftwareMatchers is the hard-coded curated list of software whose
// CVEs contribute to the CVE chart. Patterns are deliberately broad (trailing
// `%`) so packaging variants (Chrome Beta/Canary, Firefox ESR/Nightly, kernel
// metapackages) are absorbed without maintenance. The kernel matchers belong
// to the OS category alongside operating-system vulnerabilities.
var trackedCVESoftwareMatchers = []cveSoftwareMatcher{
	// Browsers.
	{api.CVECategoryBrowsers, "Google Chrome%", nil},
	{api.CVECategoryBrowsers, "Firefox%", nil},
	{api.CVECategoryBrowsers, "Mozilla Firefox%", nil},
	{api.CVECategoryBrowsers, "Brave Browser%", nil},
	{api.CVECategoryBrowsers, "Safari%", []string{"apps"}},
	{api.CVECategoryBrowsers, "Opera%", nil},

	// Microsoft Office.
	{api.CVECategoryOffice, "Microsoft Word%", nil},
	{api.CVECategoryOffice, "Microsoft Excel%", nil},
	{api.CVECategoryOffice, "Microsoft PowerPoint%", nil},
	{api.CVECategoryOffice, "Microsoft Outlook%", nil},
	{api.CVECategoryOffice, "Microsoft Office%", nil},

	// Adobe.
	{api.CVECategoryAdobe, "Adobe Flash%", nil},
	{api.CVECategoryAdobe, "Shockwave Flash%", nil},
	{api.CVECategoryAdobe, "Adobe Acrobat%", nil},

	// Linux kernel (OS category). Debian/Ubuntu metapackages are linux-image-*
	// and linux-signed-image-*; RHEL/Fedora/Amazon Linux are kernel-*
	// (confirmed via server/vulnerabilities/osv/analyzer.go rhelKernelPackages).
	{api.CVECategoryOS, "linux-image-%", []string{"deb_packages"}},
	{api.CVECategoryOS, "linux-signed-image-%", []string{"deb_packages"}},
	{api.CVECategoryOS, "kernel-%", []string{"rpm_packages"}},
}

// AffectedHostIDsByCVE returns a bitmap of affected host IDs per CVE, scoped
// to the given cves set. It streams two joins (software-level and OS-level
// vulnerabilities) and merges the results into a single map, setting bits
// while scanning so the raw (cve, host_id) rows — millions on a large fleet —
// are never materialized. Duplicates across sources are harmless — Bitmap.Add
// is idempotent.
//
// nil or empty cves returns an empty map without running any query.
// TODO: support `nil` meaning "all CVEs".
func (ds *Datastore) AffectedHostIDsByCVE(ctx context.Context, disabledFleetIDs []uint, cves []string) (map[string]*roaring.Bitmap, error) {
	result := make(map[string]*roaring.Bitmap)
	if len(cves) == 0 {
		return result, nil
	}

	// Both subqueries gain a hosts JOIN + WHERE only when there are fleets to
	// exclude. Skipping the JOIN entirely when the slice is empty keeps the
	// existing query plan unchanged for the common case (no fleets disabled).
	swQuery := `
		SELECT sc.cve, hs.host_id
		FROM software_cve sc
		JOIN host_software hs ON hs.software_id = sc.software_id`
	osQuery := `
		SELECT osv.cve, hos.host_id
		FROM operating_system_vulnerabilities osv
		JOIN host_operating_system hos ON hos.os_id = osv.operating_system_id`

	swWhere := []string{"sc.cve IN (?)"}
	osWhere := []string{"osv.cve IN (?)"}
	swArgs := []any{cves}
	osArgs := []any{cves}

	if len(disabledFleetIDs) > 0 {
		swQuery += `
			JOIN hosts h ON h.id = hs.host_id`
		swWhere = append(swWhere, "(h.team_id IS NULL OR h.team_id NOT IN (?))")
		swArgs = append(swArgs, disabledFleetIDs)

		osQuery += `
			JOIN hosts h ON h.id = hos.host_id`
		osWhere = append(osWhere, "(h.team_id IS NULL OR h.team_id NOT IN (?))")
		osArgs = append(osArgs, disabledFleetIDs)
	}

	swQuery += " WHERE " + strings.Join(swWhere, " AND ")
	osQuery += " WHERE " + strings.Join(osWhere, " AND ")

	if err := ds.streamCVEHostPairs(ctx, swQuery, swArgs, result); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "stream software CVE host pairs")
	}
	if err := ds.streamCVEHostPairs(ctx, osQuery, osArgs, result); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "stream OS CVE host pairs")
	}

	// Compact container representations now that all bits are set, so the
	// retained op form stays small until RecordBucketData serializes it.
	for _, rb := range result {
		rb.RunOptimize()
	}

	return result, nil
}

// CollectibleCVEs returns the deduplicated set of CVE IDs, at all severities,
// that are (a) linked to any `software` row matching trackedCVESoftwareMatchers,
// OR (b) present in `operating_system_vulnerabilities`. This is the wide set the
// CVE collector records; display-time severity/category/EPSS narrowing happens
// at read time via ResolveCVEChartEntities.
//
// Returns a non-nil empty slice when no CVEs match.
func (ds *Datastore) CollectibleCVEs(ctx context.Context) ([]string, error) {
	set, err := ds.trackedCVEs(ctx, nil)
	if err != nil {
		return nil, err
	}
	return setToSlice(set), nil
}

// trackedCVEs returns the CVEs linked to software matching
// trackedCVESoftwareMatchers in the given categories, plus every OS
// vulnerability when the OS category is among them. Nil categories means all.
func (ds *Datastore) trackedCVEs(ctx context.Context, categories map[string]struct{}) (map[string]struct{}, error) {
	set := make(map[string]struct{})

	// Software-side: skip entirely when no matcher falls in the selected
	// categories (e.g. only the OS category is selected).
	if swClause, swArgs, ok := softwareMatcherClause(categories); ok {
		swQuery := `
			SELECT DISTINCT sc.cve
			FROM software_cve sc
			JOIN software s ON s.id = sc.software_id
			WHERE ` + swClause
		expanded, expandedArgs, err := sqlx.In(swQuery, swArgs...)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "expand tracked-CVE software args")
		}
		expanded = ds.rebind(expanded)
		if err := streamCVEStrings(ctx, ds.reader(ctx), expanded, expandedArgs, set); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "stream tracked-CVE software results")
		}
	}

	// OS-side: all OS vulnerabilities. Fleet's OS vuln coverage is already
	// scoped to desktop OSes.
	if categories == nil || containsCategory(categories, api.CVECategoryOS) {
		const osQuery = `SELECT DISTINCT osv.cve FROM operating_system_vulnerabilities osv`
		if err := streamCVEStrings(ctx, ds.reader(ctx), osQuery, nil, set); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "stream tracked-CVE OS results")
		}
	}

	return set, nil
}

// ResolveCVEChartEntities resolves the read-time CVE allow-set: the CVEs with a
// row live after filter.Since, narrowed by the filter's predicates (software
// category, CVSS range, EPSS range, known-exploit), minus any excluded CVEs.
//
// Only a CVE with a row live in the window can add hosts to the chart, so
// those rows are the curated universe for it, including CVEs no host has
// anymore on the days they had hosts. Reading them spares every request a pass
// over the software and OS vulnerability tables. The rows do not carry a
// category, so a category filter still makes that pass, only to drop the CVEs
// outside its categories.
//
// Filtering on any cve_meta column (CVSS, EPSS, known-exploit) requires that
// row to exist, so those filters exclude CVEs Fleet has no NVD metadata for.
// When no such filter is set the join is dropped and they resolve. NULL fails
// every comparison, so an explicit 0.0–10.0 CVSS range still excludes a CVE
// whose cvss_score is NULL, while no CVSS bound at all includes it.
//
// Returns a non-nil empty slice when the filter resolves to nothing, so callers
// never pass nil to GetSCDData, which would mean "no entity filter" and widen
// the chart to everything the collector recorded.
func (ds *Datastore) ResolveCVEChartEntities(ctx context.Context, filter types.CVEChartFilter) ([]string, error) {
	if filter.Since.IsZero() {
		// Every row ends after the zero time, so this would read all of retention.
		return nil, ctxerr.New(ctx, "resolve CVE chart entities: window start is not set")
	}
	set, err := ds.collectedCVEs(ctx, filter)
	if err != nil {
		return nil, err
	}

	if cats := categorySet(filter.Categories); cats != nil {
		inCategories, err := ds.trackedCVEs(ctx, cats)
		if err != nil {
			return nil, err
		}
		maps.DeleteFunc(set, func(cve string, _ struct{}) bool {
			_, ok := inCategories[cve]
			return !ok
		})
	}

	// Subtract excluded CVEs. Excluding a CVE not in the set is a no-op, so a
	// user may freely exclude CVEs that were never collected.
	for _, cve := range filter.ExcludeCVEs {
		delete(set, cve)
	}

	return setToSlice(set), nil
}

// collectedCVEs returns the CVEs with a row live after filter.Since that pass
// the filter's cve_meta predicate. It ignores the filter's categories and
// exclusions.
//
// Rows written since the upgrade that added host_scd_refs are there, older ones
// in host_scd_data, and a window can span both.
func (ds *Datastore) collectedCVEs(ctx context.Context, filter types.CVEChartFilter) (map[string]struct{}, error) {
	metaClause, metaArgs := cveMetaPredicate(filter)

	// idx_valid_to_dataset holds the CVE with valid_to in both tables, so the
	// rows live in the window are an index range and the read stays off the
	// older history.
	collected := `SELECT entity_id FROM host_scd_refs FORCE INDEX (idx_valid_to_dataset)
		WHERE dataset = ? AND valid_to > ?
		UNION
		SELECT entity_id FROM host_scd_data FORCE INDEX (idx_valid_to_dataset)
		WHERE dataset = ? AND valid_to > ?`
	cvssOnly := metaClause != "" && filter.EPSSMin == nil && filter.EPSSMax == nil && !filter.KnownExploit
	var query string
	switch {
	case metaClause == "":
		query = collected
	case cvssOnly:
		// cve_meta's score index answers a CVSS range by itself. MySQL prefers
		// to start from the collected CVEs and read a cve_meta row for each,
		// which is a hundred times the page reads when cve_meta is not in memory.
		query = `SELECT cm.cve FROM cve_meta cm FORCE INDEX (idx_cve_meta_cvss_score)
			STRAIGHT_JOIN (` + collected + `) d ON d.entity_id = cm.cve WHERE 1=1` + metaClause
	default:
		query = `SELECT d.entity_id FROM (` + collected + `) d
			JOIN cve_meta cm ON cm.cve = d.entity_id WHERE 1=1` + metaClause
	}

	set := make(map[string]struct{})
	since := filter.Since.UTC()
	args := slices.Concat([]any{api.MetricCVE, since, api.MetricCVE, since}, metaArgs)
	if err := streamCVEStrings(ctx, ds.reader(ctx), query, args, set); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "stream collected CVEs")
	}
	return set, nil
}

// softwareMatcherClause builds the OR-chained software matcher subclause for the
// matchers in the selected categories, plus its args. A nil categories map
// means "all categories". Returns ok=false when no matcher falls in the
// selected categories, signaling the caller to skip the software-side query.
func softwareMatcherClause(categories map[string]struct{}) (clause string, args []any, ok bool) {
	subclauses := make([]string, 0, len(trackedCVESoftwareMatchers))
	for _, m := range trackedCVESoftwareMatchers {
		if categories != nil {
			if _, sel := categories[m.Category]; !sel {
				continue
			}
		}
		if len(m.Sources) == 0 {
			subclauses = append(subclauses, "s.name LIKE ?")
			args = append(args, m.NamePattern)
		} else {
			subclauses = append(subclauses, "(s.name LIKE ? AND s.source IN (?))")
			args = append(args, m.NamePattern, m.Sources)
		}
	}
	if len(subclauses) == 0 {
		return "", nil, false
	}
	return "(" + strings.Join(subclauses, " OR ") + ")", args, true
}

// cveMetaPredicate builds the cve_meta WHERE fragment (with a leading " AND ")
// of the resolve query, plus its args. Every predicate is optional: CVSS and
// EPSS bounds are applied only when set, and the known-exploit flag only when
// true. Returns an empty fragment when no predicate applies, so callers must
// not assume a leading " AND ".
func cveMetaPredicate(filter types.CVEChartFilter) (string, []any) {
	var clauses []string
	var args []any
	if filter.CVSSMin != nil {
		clauses = append(clauses, "cm.cvss_score >= ?")
		args = append(args, *filter.CVSSMin)
	}
	if filter.CVSSMax != nil {
		clauses = append(clauses, "cm.cvss_score <= ?")
		args = append(args, *filter.CVSSMax)
	}
	if filter.EPSSMin != nil {
		clauses = append(clauses, "cm.epss_probability >= ?")
		args = append(args, *filter.EPSSMin)
	}
	if filter.EPSSMax != nil {
		clauses = append(clauses, "cm.epss_probability <= ?")
		args = append(args, *filter.EPSSMax)
	}
	if filter.KnownExploit {
		clauses = append(clauses, "cm.cisa_known_exploit = 1")
	}
	if len(clauses) == 0 {
		return "", nil
	}
	return " AND " + strings.Join(clauses, " AND "), args
}

func categorySet(categories []string) map[string]struct{} {
	if len(categories) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(categories))
	for _, c := range categories {
		set[c] = struct{}{}
	}
	return set
}

func containsCategory(set map[string]struct{}, c string) bool {
	_, ok := set[c]
	return ok
}

func setToSlice(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for cve := range set {
		out = append(out, cve)
	}
	return out
}

// streamCVEStrings runs a single-column SELECT of CVE IDs and inserts each
// into the provided set. Helper for the CVE resolver queries. Streams rather than
// using SelectContext so we don't materialize the full result set.
func streamCVEStrings(ctx context.Context, q sqlx.QueryerContext, query string, args []any, out map[string]struct{}) error {
	// sqlclosecheck can't see through the QueryerContext interface to verify
	// Close() is reached. The defer below provides it.
	rows, err := q.QueryxContext(ctx, query, args...) //nolint:sqlclosecheck
	if err != nil {
		return err
	}
	defer rows.Close()

	var cve string
	for rows.Next() {
		if err := rows.Scan(&cve); err != nil {
			return err
		}
		out[cve] = struct{}{}
	}
	return rows.Err()
}

// streamCVEHostPairs runs a query yielding (cve, host_id) pairs and sets each
// host's bit in out's bitmap for that CVE, allocating the bitmap on first
// sight of the CVE. Setting bits while scanning keeps peak memory at one
// bitmap per CVE (KBs even at 50k hosts) instead of retaining every raw
// (cve, host_id) pair, whose row count can reach many millions on a large
// fleet. Duplicate pairs — several matching software rows on one host, or
// overlap between the software and OS queries — are no-op Adds.
//
// Host IDs of 0 or above MaxUint32 are skipped, mirroring chart.NewBitmap —
// Fleet host IDs are AUTO_INCREMENT starting at 1.
//
// args are expanded via sqlx.In for slice arguments (e.g. team IDs) and
// rebinds to the driver dialect.
func (ds *Datastore) streamCVEHostPairs(ctx context.Context, query string, args []any, out map[string]*roaring.Bitmap) error {
	if len(args) > 0 {
		expanded, expandedArgs, err := sqlx.In(query, args...)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "expand CVE-host-pair args")
		}
		query = ds.rebind(expanded)
		args = expandedArgs
	}

	// sqlclosecheck can't see through the QueryerContext interface to verify
	// Close() is reached. The defer below provides it.
	rows, err := ds.reader(ctx).QueryxContext(ctx, query, args...) //nolint:sqlclosecheck
	if err != nil {
		return err
	}
	defer rows.Close()

	var cve string
	var hostID uint
	for rows.Next() {
		if err := rows.Scan(&cve, &hostID); err != nil {
			return err
		}
		if hostID == 0 || hostID > math.MaxUint32 {
			continue
		}
		rb, ok := out[cve]
		if !ok {
			rb = roaring.New()
			out[cve] = rb
		}
		rb.Add(uint32(hostID))
	}
	return rows.Err()
}

// buildHostFilterClauses translates a HostFilter into SQL WHERE clauses for
// the hosts table. Uses "h" as the table alias. Args may contain slices —
// caller must use sqlx.In to expand them.
func buildHostFilterClauses(filter *types.HostFilter) (string, []any) {
	if filter == nil {
		return "", nil
	}

	var clauses []string
	var args []any

	if filter.TeamIDs != nil {
		// Empty non-nil: caller is team-scoped with zero accessible teams;
		// emit a guaranteed-empty clause so we never run IN () and never return
		// hosts the caller can't see.
		if len(filter.TeamIDs) == 0 {
			clauses = append(clauses, "1=0")
		} else {
			// Split "no team" (id 0) from real team ids — the two map to
			// different SQL (IS NULL vs = ?), so they're OR-ed together when
			// both are present.
			var positive []uint
			includesNoTeam := false
			for _, tid := range filter.TeamIDs {
				if tid == 0 {
					includesNoTeam = true
				} else {
					positive = append(positive, tid)
				}
			}
			switch {
			case includesNoTeam && len(positive) > 0:
				clauses = append(clauses, "(h.team_id IS NULL OR h.team_id IN (?))")
				args = append(args, positive)
			case includesNoTeam:
				clauses = append(clauses, "h.team_id IS NULL")
			default:
				clauses = append(clauses, "h.team_id IN (?)")
				args = append(args, positive)
			}
		}
	}

	if len(filter.LabelIDs) > 0 {
		clauses = append(clauses, "h.id IN (SELECT DISTINCT host_id FROM label_membership WHERE label_id IN (?))")
		args = append(args, filter.LabelIDs)
	}

	if len(filter.Platforms) > 0 {
		clauses = append(clauses, "h.platform IN (?)")
		args = append(args, filter.Platforms)
	}

	if len(filter.IncludeHostIDs) > 0 {
		clauses = append(clauses, "h.id IN (?)")
		args = append(args, filter.IncludeHostIDs)
	}

	if len(filter.ExcludeHostIDs) > 0 {
		clauses = append(clauses, "h.id NOT IN (?)")
		args = append(args, filter.ExcludeHostIDs)
	}

	if len(clauses) == 0 {
		return "", nil
	}

	return " AND " + strings.Join(clauses, " AND "), args
}
