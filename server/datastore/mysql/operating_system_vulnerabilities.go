package mysql

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/jmoiron/sqlx"
)

func (ds *Datastore) ListOSVulnerabilitiesByOS(ctx context.Context, osID uint) ([]fleet.OSVulnerability, error) {
	r := []fleet.OSVulnerability{}

	stmt := `
		SELECT
			operating_system_id,
			cve,
			resolved_in_version,
			source
		FROM operating_system_vulnerabilities
		WHERE operating_system_id = ?
	`

	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &r, stmt, osID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "error executing SQL statement")
	}

	return r, nil
}

func (ds *Datastore) ListVulnsByOsNameAndVersion(ctx context.Context, name, version string, includeCVSS bool, teamID *uint, maxVulnerabilities *int) (fleet.OSVulnerabilitiesWithCount, error) {
	// Validate maxVulnerabilities parameter
	if maxVulnerabilities != nil && *maxVulnerabilities < 0 {
		return fleet.OSVulnerabilitiesWithCount{}, fleet.NewInvalidArgumentError("max_vulnerabilities", "max_vulnerabilities must be >= 0")
	}

	var tmID uint
	var linuxTeamFilter string
	args := []any{name, version, name, version}
	if teamID != nil {
		tmID = *teamID
		linuxTeamFilter = "AND osvv.team_id = ?"
		args = append(args, tmID)
	} else {
		// When no teamID is specified, query the "all teams" aggregated data (team_id = NULL)
		linuxTeamFilter = "AND osvv.team_id IS NULL"
	}

	if !includeCVSS {
		return ds.listVulnsWithoutCVSS(ctx, linuxTeamFilter, maxVulnerabilities, args)
	}

	// Query with CVSS metadata
	baseCTE := `
	WITH all_vulns AS (
		SELECT
			v.cve,
			MIN(v.created_at) created_at,
			GROUP_CONCAT(DISTINCT v.resolved_in_version SEPARATOR ',') resolved_in_version
		FROM operating_system_vulnerabilities v
		JOIN operating_systems os ON os.id = v.operating_system_id
			AND os.name = ? AND os.version = ?
		GROUP BY v.cve

		UNION

		SELECT DISTINCT
			osvv.cve,
			MIN(osvv.created_at) created_at,
			GROUP_CONCAT(DISTINCT osvv.resolved_in_version SEPARATOR ',') resolved_in_version
		FROM
			operating_system_version_vulnerabilities osvv
			JOIN operating_systems os ON os.os_version_id = osvv.os_version_id
		WHERE
			os.name = ?
			AND os.version = ?
			` + linuxTeamFilter + `
		GROUP BY osvv.cve
	)
	`

	var stmt string
	switch {
	case maxVulnerabilities != nil && *maxVulnerabilities == 0:
		// Return only count
		stmt = baseCTE + `
		SELECT
			'' as cve,
			NULL as cvss_score,
			NULL as epss_probability,
			NULL as cisa_known_exploit,
			NULL as cve_published,
			NULL as description,
			NULL as resolved_in_version,
			NOW() as created_at,
			COUNT(*) as total_count
		FROM all_vulns`

	case maxVulnerabilities != nil:
		// Limit with ROW_NUMBER()
		stmt = baseCTE + `
		SELECT
			osv.cve,
			cm.cvss_score,
			cm.epss_probability,
			cm.cisa_known_exploit,
			cm.published as cve_published,
			cm.description,
			osv.resolved_in_version,
			osv.created_at,
			total_count
		FROM (
			SELECT
				cve,
				created_at,
				resolved_in_version,
				ROW_NUMBER() OVER (ORDER BY cve) as rn,
				COUNT(*) OVER () as total_count
			FROM all_vulns
		) osv
		LEFT JOIN cve_meta cm ON cm.cve = osv.cve
		WHERE rn <= ?`
		args = append(args, *maxVulnerabilities)

	default:
		// Return all with count
		stmt = baseCTE + `
		SELECT
			osv.cve,
			cm.cvss_score,
			cm.epss_probability,
			cm.cisa_known_exploit,
			cm.published as cve_published,
			cm.description,
			osv.resolved_in_version,
			osv.created_at,
			COUNT(*) OVER () as total_count
		FROM all_vulns osv
		LEFT JOIN cve_meta cm ON cm.cve = osv.cve`
	}

	type cvssResult struct {
		CVE               string     `db:"cve"`
		CVSSScore         *float64   `db:"cvss_score"`
		EPSSProbability   *float64   `db:"epss_probability"`
		CISAKnownExploit  *bool      `db:"cisa_known_exploit"`
		CVEPublished      *time.Time `db:"cve_published"`
		Description       *string    `db:"description"`
		ResolvedInVersion *string    `db:"resolved_in_version"`
		CreatedAt         time.Time  `db:"created_at"`
		TotalCount        int        `db:"total_count"`
	}

	var results []cvssResult
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &results, stmt, args...); err != nil {
		return fleet.OSVulnerabilitiesWithCount{}, ctxerr.Wrap(ctx, err, "error executing SQL statement")
	}

	totalCount := 0
	vulns := make(fleet.Vulnerabilities, 0)
	for _, r := range results {
		totalCount = r.TotalCount
		if r.CVE != "" { // Skip the count-only row when max=0
			vulns = append(vulns, fleet.CVE{
				CVE:               r.CVE,
				DetailsLink:       fleet.NVDDetailsLink(r.CVE, r.CVEPublished),
				CreatedAt:         r.CreatedAt,
				CVSSScore:         &r.CVSSScore,
				EPSSProbability:   &r.EPSSProbability,
				CISAKnownExploit:  &r.CISAKnownExploit,
				CVEPublished:      &r.CVEPublished,
				Description:       &r.Description,
				ResolvedInVersion: &r.ResolvedInVersion,
			})
		}
	}

	return fleet.OSVulnerabilitiesWithCount{
		Vulnerabilities: vulns,
		Count:           totalCount,
	}, nil
}

func (ds *Datastore) listVulnsWithoutCVSS(ctx context.Context, linuxTeamFilter string, maxVulnerabilities *int, args []any) (fleet.OSVulnerabilitiesWithCount,
	error) {
	// Simple query without CVSS metadata
	baseCTE := `
		WITH all_vulns AS (
			SELECT
				osv.cve,
				MIN(osv.created_at) created_at
			FROM operating_system_vulnerabilities osv
			JOIN operating_systems os ON os.id = osv.operating_system_id
				AND os.name = ? AND os.version = ?
			GROUP BY osv.cve

			UNION

			SELECT DISTINCT
				osvv.cve,
				MIN(osvv.created_at) created_at
			FROM
				operating_system_version_vulnerabilities osvv
				JOIN operating_systems os ON os.os_version_id = osvv.os_version_id
			WHERE
				os.name = ?
				AND os.version = ?
				` + linuxTeamFilter + `
			GROUP BY osvv.cve
		)
		`

	var stmt string
	switch {
	case maxVulnerabilities != nil && *maxVulnerabilities == 0:
		// Return only count
		stmt = baseCTE + `
			SELECT
				'' as cve,
				NOW() as created_at,
				COUNT(*) as total_count
			FROM all_vulns`

	case maxVulnerabilities != nil:
		// Limit with ROW_NUMBER()
		stmt = baseCTE + `
			SELECT
				ranked.cve,
				ranked.created_at,
				cm.published,
				ranked.total_count
			FROM (
				SELECT
					cve,
					created_at,
					ROW_NUMBER() OVER (ORDER BY cve) as rn,
					COUNT(*) OVER () as total_count
				FROM all_vulns
			) ranked
			LEFT JOIN cve_meta cm ON cm.cve = ranked.cve
			WHERE rn <= ?`
		args = append(args, *maxVulnerabilities)

	default:
		// Return all with count
		stmt = baseCTE + `
			SELECT
				av.cve,
				av.created_at,
				cm.published,
				COUNT(*) OVER () as total_count
			FROM all_vulns av
			LEFT JOIN cve_meta cm ON cm.cve = av.cve`
	}

	type simpleResult struct {
		CVE        string     `db:"cve"`
		CreatedAt  time.Time  `db:"created_at"`
		Published  *time.Time `db:"published"`
		TotalCount int        `db:"total_count"`
	}

	var results []simpleResult
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &results, stmt, args...); err != nil {
		return fleet.OSVulnerabilitiesWithCount{}, ctxerr.Wrap(ctx, err, "error executing SQL statement")
	}

	totalCount := 0
	vulns := make(fleet.Vulnerabilities, 0)
	for _, r := range results {
		totalCount = r.TotalCount
		if r.CVE != "" { // Skip the count-only row when max=0
			vulns = append(vulns, fleet.CVE{
				CVE:         r.CVE,
				DetailsLink: fleet.NVDDetailsLink(r.CVE, r.Published),
				CreatedAt:   r.CreatedAt,
			})
		}
	}

	return fleet.OSVulnerabilitiesWithCount{
		Vulnerabilities: vulns,
		Count:           totalCount,
	}, nil
}

func (ds *Datastore) InsertOSVulnerabilities(ctx context.Context, vulnerabilities []fleet.OSVulnerability, source fleet.VulnerabilitySource) (int64, error) {
	if len(vulnerabilities) == 0 {
		return 0, nil
	}

	var totalAffected int64
	err := common_mysql.BatchProcessSimple(vulnerabilities, vulnBatchSize, func(batch []fleet.OSVulnerability) error {
		values := strings.TrimSuffix(strings.Repeat("(?,?,?,?),", len(batch)), ",")
		stmt := fmt.Sprintf(`
			INSERT INTO operating_system_vulnerabilities (operating_system_id, cve, source, resolved_in_version)
			VALUES %s
			ON DUPLICATE KEY UPDATE
				source = VALUES(source),
				resolved_in_version = VALUES(resolved_in_version),
				updated_at = NOW()
		`, values)

		var args []any
		for _, v := range batch {
			args = append(args, v.OSID, v.CVE, source, v.ResolvedInVersion)
		}

		res, err := ds.writer(ctx).ExecContext(ctx, stmt, args...)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "batch insert operating system vulnerabilities")
		}

		affected, _ := res.RowsAffected()
		totalAffected += affected
		return nil
	})

	return totalAffected, err
}

func (ds *Datastore) InsertOSVulnerability(ctx context.Context, v fleet.OSVulnerability, s fleet.VulnerabilitySource) (bool, error) {
	if v.CVE == "" {
		return false, fmt.Errorf("inserting operating system vulnerability: CVE cannot be empty %#v", v)
	}

	var args []interface{}

	// statement assumes a unique index on (host_id, cve)
	sqlStmt := `
		INSERT INTO operating_system_vulnerabilities (
			operating_system_id,
			cve,
			source,
			resolved_in_version
		) VALUES (?,?,?,?)
		ON DUPLICATE KEY UPDATE
			operating_system_id = VALUES(operating_system_id),
			source = VALUES(source),
			resolved_in_version = VALUES(resolved_in_version),
			updated_at = NOW()
	`

	args = append(args, v.OSID, v.CVE, s, v.ResolvedInVersion)

	res, err := ds.writer(ctx).ExecContext(ctx, sqlStmt, args...)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "insert operating system vulnerability")
	}

	// inserts affect one row, updates affect 0 or 2; we don't care which because timestamp may not change if we
	// recently inserted the vuln and changed nothing else; see insertOnDuplicateDidInsertOrUpdate for context
	affected, _ := res.RowsAffected()
	lastID, _ := res.LastInsertId()
	return lastID != 0 && affected == 1, nil
}

func (ds *Datastore) DeleteOSVulnerabilities(ctx context.Context, vulnerabilities []fleet.OSVulnerability) error {
	if len(vulnerabilities) == 0 {
		return nil
	}

	sql := fmt.Sprintf(
		`DELETE FROM operating_system_vulnerabilities WHERE (operating_system_id, cve) IN (%s)`,
		strings.TrimSuffix(strings.Repeat("(?,?),", len(vulnerabilities)), ","),
	)

	var args []interface{}
	for _, v := range vulnerabilities {
		args = append(args, v.OSID, v.CVE)
	}
	if _, err := ds.writer(ctx).ExecContext(ctx, sql, args...); err != nil {
		return ctxerr.Wrapf(ctx, err, "deleting operating system vulnerabilities")
	}
	return nil
}

func (ds *Datastore) DeleteOutOfDateOSVulnerabilities(ctx context.Context, src fleet.VulnerabilitySource, olderThan time.Time) error {
	// Note: operating_system_version_vulnerabilities cleanup is handled automatically
	// by refreshOSVersionVulnerabilities, which removes stale entries during its refresh
	deleteStmt := `
		DELETE FROM operating_system_vulnerabilities
		WHERE source = ? AND updated_at < ?
	`
	if _, err := ds.writer(ctx).ExecContext(ctx, deleteStmt, src, olderThan); err != nil {
		return ctxerr.Wrap(ctx, err, "deleting out of date operating system vulnerabilities")
	}
	return nil
}

func (ds *Datastore) DeleteOrphanedOSVulnerabilities(ctx context.Context) error {
	if _, err := ds.writer(ctx).ExecContext(ctx, `
		DELETE osv FROM operating_system_vulnerabilities osv
		LEFT JOIN host_operating_system hos ON hos.os_id = osv.operating_system_id
		WHERE hos.host_id IS NULL
	`); err != nil {
		return ctxerr.Wrap(ctx, err, "deleting orphaned OS vulnerabilities")
	}
	return nil
}

func (ds *Datastore) ListKernelsByOS(ctx context.Context, osVersionID uint, teamID *uint) ([]*fleet.Kernel, error) {
	var kernels []*fleet.Kernel

	stmt := `
SELECT DISTINCT
	software.id AS id,
	software_cve.cve AS cve,
	software.version AS version,
    SUM(kernel_host_counts.hosts_count) AS hosts_count
FROM
	software
	LEFT JOIN software_cve ON software.id = software_cve.software_id
	JOIN kernel_host_counts ON kernel_host_counts.software_id = software.id
WHERE
	kernel_host_counts.os_version_id = ?
	AND kernel_host_counts.hosts_count > 0
    %s
GROUP BY id, cve, version
`

	var tmID uint
	var teamFilter string
	args := []any{osVersionID}
	if teamID != nil {
		tmID = *teamID
		teamFilter = "AND kernel_host_counts.team_id = ?"
		args = append(args, tmID)
	}

	stmt = fmt.Sprintf(stmt, teamFilter)

	var results []struct {
		ID         uint    `db:"id"`
		CVE        *string `db:"cve"`
		Version    string  `db:"version"`
		HostsCount uint    `db:"hosts_count"`
	}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &results, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "listing kernels by OS name")
	}

	kernelSet := make(map[uint]*fleet.Kernel)

	for _, result := range results {
		k, ok := kernelSet[result.ID]
		if !ok {
			kernel := &fleet.Kernel{
				ID:         result.ID,
				Version:    result.Version,
				HostsCount: result.HostsCount,
			}

			kernelSet[kernel.ID] = kernel
			k = kernel
		}

		if result.CVE != nil {
			k.Vulnerabilities = append(k.Vulnerabilities, *result.CVE)
		}

	}
	for _, kernel := range kernelSet {
		kernels = append(kernels, kernel)
	}
	return kernels, nil
}

// InsertKernelSoftwareMapping should never be called concurrently
// It should be called as part of vulnerabilities job, which should only run on 1 server at a time.
// If concurrent calls are expected, add proper locking.
func (ds *Datastore) InsertKernelSoftwareMapping(ctx context.Context) error {
	const (
		swapTable       = "kernel_host_counts_swap"
		swapTableCreate = "CREATE TABLE IF NOT EXISTS " + swapTable + " LIKE kernel_host_counts"

		selectStmt = `
		SELECT
			software_titles.id AS software_title_id,
			software.id AS software_id,
			operating_systems.os_version_id AS os_version_id,
			COUNT(host_operating_system.host_id) AS hosts_count,
			COALESCE(hosts.team_id, 0) AS team_id
		FROM
			software_titles
			JOIN software ON software.title_id = software_titles.id
			JOIN host_software ON host_software.software_id = software.id
			JOIN host_operating_system ON host_operating_system.host_id = host_software.host_id
			JOIN operating_systems ON operating_systems.id = host_operating_system.os_id
			JOIN hosts ON hosts.id = host_software.host_id
		WHERE
			software_titles.is_kernel = TRUE
		GROUP BY
			software_titles.id,
			software.id,
			operating_systems.os_version_id,
			hosts.team_id`

		insertStmt = `INSERT INTO ` + swapTable + ` (software_title_id, software_id, os_version_id, hosts_count, team_id) VALUES %s`

		valuesPart = `(?, ?, ?, ?, ?),`
	)

	// Create a fresh swap table. Drop any leftover from a previous failed run.
	if _, err := ds.writer(ctx).ExecContext(ctx, "DROP TABLE IF EXISTS "+swapTable); err != nil {
		return ctxerr.Wrap(ctx, err, "drop existing kernel swap table")
	}
	if _, err := ds.writer(ctx).ExecContext(ctx, swapTableCreate); err != nil {
		return ctxerr.Wrap(ctx, err, "create kernel swap table")
	}

	// Read kernel host counts from the reader to avoid contention with per-host writes on the writer.
	rows, err := ds.reader(ctx).QueryContext(ctx, selectStmt)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "read kernel host counts")
	}
	defer rows.Close()

	// Batch insert into the swap table on the writer.
	const batchSize = 100
	var batchCount int
	args := make([]any, 0, batchSize*5)
	for rows.Next() {
		var (
			softwareTitleID uint
			softwareID      uint
			osVersionID     uint
			hostsCount      uint
			teamID          uint
		)
		if err := rows.Scan(&softwareTitleID, &softwareID, &osVersionID, &hostsCount, &teamID); err != nil {
			return ctxerr.Wrap(ctx, err, "scan kernel host count row")
		}
		args = append(args, softwareTitleID, softwareID, osVersionID, hostsCount, teamID)
		batchCount++

		if batchCount == batchSize {
			values := strings.TrimSuffix(strings.Repeat(valuesPart, batchCount), ",")
			if _, err := ds.writer(ctx).ExecContext(ctx, fmt.Sprintf(insertStmt, values), args...); err != nil {
				return ctxerr.Wrap(ctx, err, "insert kernel host counts batch into swap table")
			}
			args = args[:0]
			batchCount = 0
		}
	}
	if batchCount > 0 {
		values := strings.TrimSuffix(strings.Repeat(valuesPart, batchCount), ",")
		if _, err := ds.writer(ctx).ExecContext(ctx, fmt.Sprintf(insertStmt, values), args...); err != nil {
			return ctxerr.Wrap(ctx, err, "insert last kernel host counts batch into swap table")
		}
	}
	if err := rows.Err(); err != nil {
		return ctxerr.Wrap(ctx, err, "iterate kernel host count rows")
	}

	// Atomic table swap.
	if err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		if _, err := tx.ExecContext(ctx, "DROP TABLE IF EXISTS kernel_host_counts_old"); err != nil {
			return ctxerr.Wrap(ctx, err, "drop leftover old kernel table")
		}
		if _, err := tx.ExecContext(ctx, `
			RENAME TABLE
				kernel_host_counts TO kernel_host_counts_old,
				`+swapTable+` TO kernel_host_counts`); err != nil {
			return ctxerr.Wrap(ctx, err, "atomic kernel table swap")
		}
		if _, err := tx.ExecContext(ctx, "DROP TABLE IF EXISTS kernel_host_counts_old"); err != nil {
			return ctxerr.Wrap(ctx, err, "drop old kernel table after swap")
		}
		return nil
	}); err != nil {
		return err
	}

	// Refresh the pre-aggregated OS version vulnerabilities table
	if err := ds.refreshOSVersionVulnerabilities(ctx); err != nil {
		return ctxerr.Wrap(ctx, err, "refresh os version vulnerabilities after kernel mapping update")
	}

	return nil
}

// refreshOSVersionVulnerabilities refreshes the pre-aggregated operating_system_version_vulnerabilities table
// with current data from kernel_host_counts and software_cve.
// This function completely refreshes the table and removes any stale entries.
func (ds *Datastore) refreshOSVersionVulnerabilities(ctx context.Context) error {
	// Capture timestamp at start - we'll use this to mark all refreshed rows
	// and clean up any rows that weren't touched (stale data)
	updatedAt := time.Now()

	// Refresh per-team Linux kernel vulnerabilities
	_, err := ds.writer(ctx).ExecContext(ctx, `
		INSERT INTO operating_system_version_vulnerabilities
			(os_version_id, cve, team_id, source, resolved_in_version, created_at, updated_at)
		SELECT
			khc.os_version_id,
			sc.cve,
			khc.team_id,
			MIN(sc.source) as source,
			MIN(sc.resolved_in_version) as resolved_in_version,
			MIN(sc.created_at) as created_at,
			? as updated_at
		FROM kernel_host_counts khc
		JOIN software_cve sc ON sc.software_id = khc.software_id
		WHERE khc.hosts_count > 0
		GROUP BY khc.team_id, khc.os_version_id, sc.cve
		ON DUPLICATE KEY UPDATE
			source = VALUES(source),
			resolved_in_version = VALUES(resolved_in_version),
			created_at = VALUES(created_at),
			updated_at = VALUES(updated_at)
	`, updatedAt)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "refresh per-team OS version vulnerabilities")
	}

	// Refresh "all teams" aggregated Linux kernel vulnerabilities (team_id = NULL)
	_, err = ds.writer(ctx).ExecContext(ctx, `
		INSERT INTO operating_system_version_vulnerabilities
			(os_version_id, cve, team_id, source, resolved_in_version, created_at, updated_at)
		SELECT
			khc.os_version_id,
			sc.cve,
			NULL as team_id,
			MIN(sc.source),
			MIN(sc.resolved_in_version),
			MIN(sc.created_at) as created_at,
			? as updated_at
		FROM kernel_host_counts khc
		JOIN software_cve sc ON sc.software_id = khc.software_id
		WHERE khc.hosts_count > 0
		GROUP BY khc.os_version_id, sc.cve
		ON DUPLICATE KEY UPDATE
			source = VALUES(source),
			resolved_in_version = VALUES(resolved_in_version),
			created_at = VALUES(created_at),
			updated_at = VALUES(updated_at)
	`, updatedAt)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "refresh all-teams OS version vulnerabilities")
	}

	// Clean up stale entries - any rows not touched by this refresh are outdated
	_, err = ds.writer(ctx).ExecContext(ctx, `
		DELETE FROM operating_system_version_vulnerabilities
		WHERE updated_at < ?
	`, updatedAt)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "clean up stale OS version vulnerabilities")
	}

	return nil
}

// vulnResult represents a vulnerability result from database queries.
// Used for both OS vulnerabilities (non-Linux) and kernel vulnerabilities (Linux).
type vulnResult struct {
	OSID              uint // For non-Linux: os.id
	OSVersionID       uint // For Linux: os_version_id
	CVE               string
	ResolvedInVersion *string
	CreatedAt         time.Time
	IsLinux           bool  // Flag to distinguish between Linux and non-Linux results
	TotalCount        *uint // Total count per operating_system_id/os_version_id (only set when using ROW_NUMBER)
}

// processLinuxVulnResults processes Linux kernel vulnerability results.
// Linux uses a pre-aggregated table (operating_system_version_vulnerabilities) that already
// deduplicates CVEs across all kernels for each unique name+version combination.
// Each os_version_id maps to a unique name+version (e.g., "Ubuntu 22.04.1 LTS")
func processLinuxVulnResults(
	ctx context.Context,
	results []vulnResult,
	osVersionIDToKeyMap map[uint]string,
	totalCountByOSVersionID map[uint]uint, // Output: tracks total counts per os_version_id
	vulnsByKey map[string][]fleet.CVE, // Output: CVEs grouped by "name-version" key
	cveSet map[string]struct{}, // Output: global set of all CVEs for CVSS fetching
	logger *slog.Logger,
) {
	for _, r := range results {
		key := osVersionIDToKeyMap[r.OSVersionID]
		if key == "" {
			// Skip results with missing os_version_id mapping to avoid creating empty string keys
			logger.ErrorContext(ctx, "missing os_version_id mapping in processLinuxVulnResults",
				"os_version_id", r.OSVersionID,
				"cve", r.CVE,
			)
			continue
		}

		// Track total count per os_version_id
		if r.TotalCount != nil {
			totalCountByOSVersionID[r.OSVersionID] = *r.TotalCount
		}

		vuln := fleet.CVE{
			CVE:       r.CVE,
			CreatedAt: r.CreatedAt,
		}

		if r.ResolvedInVersion != nil {
			resolvedVersion := r.ResolvedInVersion // avoid address of range var field
			vuln.ResolvedInVersion = &resolvedVersion
		}

		// No deduplication needed - pre-aggregated table ensures uniqueness per os_version_id
		// and each os_version_id maps to a unique name+version key
		vulnsByKey[key] = append(vulnsByKey[key], vuln)
		cveSet[r.CVE] = struct{}{}
	}
}

// processVulnResults processes non-Linux vulnerability results.
// Handles deduplication across multiple OSIDs that map to the same key (e.g., multi-arch),
// tracks total counts per OSID, and maintains earliest CreatedAt times.
func processVulnResults(
	results []vulnResult,
	osIDToKeyMap map[uint]string, // Maps operating_system_id to "name-version" key
	totalCountByOSID map[uint]uint, // Output: tracks total counts per operating_system_id
	vulnsByKey map[string][]fleet.CVE, // Output: CVEs grouped by "name-version" key
	cveSetByKey map[string]map[string]struct{}, // Output: unique CVEs per key for accurate counting
	cveSet map[string]struct{}, // Output: global set of all CVEs
) {
	for _, r := range results {
		key := osIDToKeyMap[r.OSID]

		// Track total count per OSID
		if r.TotalCount != nil {
			totalCountByOSID[r.OSID] = *r.TotalCount
		}

		// Track unique CVEs per key for accurate counting (handles overlapping CVEs across IDs)
		if cveSetByKey[key] == nil {
			cveSetByKey[key] = make(map[string]struct{})
		}
		cveSetByKey[key][r.CVE] = struct{}{}

		vuln := fleet.CVE{
			CVE:       r.CVE,
			CreatedAt: r.CreatedAt,
		}

		if r.ResolvedInVersion != nil {
			resolvedVersion := r.ResolvedInVersion // avoid address of range var field
			vuln.ResolvedInVersion = &resolvedVersion
		}

		// Check if we already have this CVE for this key (deduplication across architectures/versions)
		found := false
		for i, existing := range vulnsByKey[key] {
			if existing.CVE == r.CVE {
				found = true
				// Keep the earliest CreatedAt time
				if r.CreatedAt.Before(existing.CreatedAt) {
					vulnsByKey[key][i].CreatedAt = r.CreatedAt
				}
				break
			}
		}
		if !found {
			vulnsByKey[key] = append(vulnsByKey[key], vuln)
		}
		cveSet[r.CVE] = struct{}{}
	}
}

// ListVulnsByMultipleOSVersions - Optimized batch query to fetch vulnerabilities for multiple OS versions
// This replaces the previous N+1 pattern with efficient batch queries, providing performance improvement
// for large datasets.
func (ds *Datastore) ListVulnsByMultipleOSVersions(
	ctx context.Context,
	osVersions []fleet.OSVersion,
	includeCVSS bool,
	teamID *uint,
	maxVulnerabilities *int,
) (map[string]fleet.OSVulnerabilitiesWithCount, error) {
	result := make(map[string]fleet.OSVulnerabilitiesWithCount)
	if len(osVersions) == 0 {
		return result, nil
	}

	// Validate maxVulnerabilities parameter
	if maxVulnerabilities != nil && *maxVulnerabilities < 0 {
		return nil, fleet.NewInvalidArgumentError("max_vulnerabilities", "max_vulnerabilities must be >= 0")
	}

	// Step 1: Separate Linux from non-Linux OS versions
	// For Linux: we'll query by os_version_id directly (no need to expand to os.id)
	// For non-Linux: we need to fetch os.id values to query operating_system_vulnerabilities table

	// Track unique Linux os_version_ids and their keys
	linuxOSVersionMap := make(map[uint]string) // os_version_id -> "name-version" key
	linuxOSVersionIDs := make([]uint, 0)       // unique os_version_id values for Linux

	// Track non-Linux OS info for database lookup
	nonLinuxOSVersions := make([]fleet.OSVersion, 0)
	nonLinuxOSIDMap := make(map[uint]string) // os.id -> "name-version" key
	nonLinuxOSIDs := make([]uint, 0)         // os.id values for non-Linux

	// Separate Linux from non-Linux and track unique os_version_ids for Linux
	for _, os := range osVersions {
		key := fmt.Sprintf("%s-%s", os.NameOnly, os.Version)

		if fleet.IsLinux(os.Platform) {
			// For Linux, track by os_version_id (no need to fetch os.id)
			if _, exists := linuxOSVersionMap[os.OSVersionID]; !exists {
				linuxOSVersionMap[os.OSVersionID] = key
				linuxOSVersionIDs = append(linuxOSVersionIDs, os.OSVersionID)
				// Initialize result map entry for Linux
				if _, exists := result[key]; !exists {
					result[key] = fleet.OSVulnerabilitiesWithCount{
						Vulnerabilities: make([]fleet.CVE, 0),
						Count:           0,
					}
				}
			}
		} else {
			// For non-Linux, we'll need to fetch os.id values
			nonLinuxOSVersions = append(nonLinuxOSVersions, os)
		}
	}

	// Fetch OS IDs for non-Linux platforms
	if len(nonLinuxOSVersions) > 0 {
		tuples := make([]string, 0, len(nonLinuxOSVersions))
		args := make([]any, 0, len(nonLinuxOSVersions)*2)

		for _, os := range nonLinuxOSVersions {
			tuples = append(tuples, "(?, ?)")
			args = append(args, os.NameOnly, os.Version)
		}

		stmt := `
			SELECT id, name, version
			FROM operating_systems
			WHERE (name, version) IN (` + strings.Join(tuples, ", ") + `)`

		var osResults []struct {
			ID      uint   `db:"id"`
			Name    string `db:"name"`
			Version string `db:"version"`
		}

		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &osResults, stmt, args...); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "batch fetch OS IDs for non-Linux")
		}

		for _, r := range osResults {
			key := fmt.Sprintf("%s-%s", r.Name, r.Version)
			nonLinuxOSIDs = append(nonLinuxOSIDs, r.ID)
			nonLinuxOSIDMap[r.ID] = key
			// Initialize result map entry for non-Linux
			if _, exists := result[key]; !exists {
				result[key] = fleet.OSVulnerabilitiesWithCount{
					Vulnerabilities: make([]fleet.CVE, 0),
					Count:           0,
				}
			}
		}
	}

	if len(linuxOSVersionIDs) == 0 && len(nonLinuxOSIDs) == 0 {
		return result, nil
	}

	// Step 2: Execute non-Linux and Linux queries in parallel
	var osVulnResults, kernelVulnResults []vulnResult

	// Launch goroutines for parallel query execution
	errChan := make(chan error, 2)
	osVulnsChan := make(chan []vulnResult, 1)
	kernelVulnsChan := make(chan []vulnResult, 1)

	// Query 1: OS Vulnerabilities (non-Linux only, as Linux uses kernel vulnerabilities)
	// The operating_system_vulnerabilities table does not contain Linux vulnerabilities
	go func() {
		if len(nonLinuxOSIDs) == 0 {
			osVulnsChan <- nil
			errChan <- nil
			return
		}

		// Build query based on maxVulnerabilities parameter
		osArgs := make([]any, len(nonLinuxOSIDs))
		for i, id := range nonLinuxOSIDs {
			osArgs[i] = id
		}

		var osVulnsQuery string
		switch {
		case maxVulnerabilities != nil && *maxVulnerabilities == 0:
			// For max=0, only fetch minimal data needed for counting
			osVulnsQuery = `
			SELECT
				osv.operating_system_id,
				osv.cve
			FROM operating_system_vulnerabilities osv
			WHERE osv.operating_system_id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(nonLinuxOSIDs)), ",") + `)`

		default:
			// Fetch all CVEs with full details
			// Note: We fetch ALL CVEs (no LIMIT here) to ensure accurate counting
			// when multiple OSIDs map to the same key. Application-level limiting
			// is applied after deduplication.
			osVulnsQuery = `
			SELECT
				osv.operating_system_id,
				osv.cve,
				osv.resolved_in_version,
				osv.created_at
			FROM operating_system_vulnerabilities osv
			WHERE osv.operating_system_id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(nonLinuxOSIDs)), ",") + `)`
		}

		var osVulnDBResults []struct {
			OSID              uint       `db:"operating_system_id"`
			CVE               string     `db:"cve"`
			ResolvedInVersion *string    `db:"resolved_in_version"`
			CreatedAt         *time.Time `db:"created_at"`
			TotalCount        *uint      `db:"total_count"`
		}

		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &osVulnDBResults, osVulnsQuery, osArgs...); err != nil {
			osVulnsChan <- nil
			errChan <- ctxerr.Wrap(ctx, err, "batch query OS vulnerabilities")
			return
		}

		// Convert to generic vulnResult format
		results := make([]vulnResult, len(osVulnDBResults))
		for i, r := range osVulnDBResults {
			createdAt := time.Time{}
			if r.CreatedAt != nil {
				createdAt = *r.CreatedAt
			}
			results[i] = vulnResult{
				OSID:              r.OSID,
				CVE:               r.CVE,
				ResolvedInVersion: r.ResolvedInVersion,
				CreatedAt:         createdAt,
				IsLinux:           false,
				TotalCount:        r.TotalCount,
			}
		}

		osVulnsChan <- results
		errChan <- nil
	}()

	// Query 2: Kernel Vulnerabilities (for Linux only) from pre-aggregated table
	go func() {
		if len(linuxOSVersionIDs) == 0 {
			kernelVulnsChan <- nil
			errChan <- nil
			return
		}

		// Query the pre-aggregated table directly by os_version_id
		kargs := make([]any, 0, len(linuxOSVersionIDs)+1)
		for _, id := range linuxOSVersionIDs {
			kargs = append(kargs, id)
		}

		// Build team filter
		teamFilter := ""
		if teamID != nil {
			teamFilter = ` AND team_id = ?`
			kargs = append(kargs, *teamID)
		} else {
			teamFilter = ` AND team_id IS NULL`
		}

		// Build query based on maxVulnerabilities parameter
		var kernelQuery string
		switch {
		case maxVulnerabilities != nil && *maxVulnerabilities == 0:
			// For max=0, only return counts per os_version_id (no CVEs)
			// Go code handles deduplication across os_version_ids that share the same key (name-version)
			kernelQuery = `
			SELECT
				os_version_id,
				COUNT(*) as total_count
			FROM operating_system_version_vulnerabilities
			WHERE os_version_id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(linuxOSVersionIDs)), ",") + `)` + teamFilter + `
			GROUP BY os_version_id`

		case maxVulnerabilities != nil && *maxVulnerabilities > 0:
			// Use LATERAL JOIN + CTE for optimal performance:
			// 1. Computing counts via GROUP BY (fast)
			// 2. Fetching only N CVEs per os_version_id via LATERAL LIMIT (fast)
			kernelQuery = `
			WITH counts AS (
				SELECT os_version_id, COUNT(*) as total_count
				FROM operating_system_version_vulnerabilities
				WHERE os_version_id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(linuxOSVersionIDs)), ",") + `)` + teamFilter + `
				GROUP BY os_version_id
			)
			SELECT counts.os_version_id, v.cve, v.resolved_in_version, v.created_at, counts.total_count
			FROM counts
			CROSS JOIN LATERAL (
				SELECT cve, resolved_in_version, created_at
				FROM operating_system_version_vulnerabilities
				WHERE os_version_id = counts.os_version_id` + teamFilter + `
				ORDER BY cve DESC
				LIMIT ?
			) v`
			// teamFilter is used twice in the query above (CTE and LATERAL), so add teamID again if needed
			if teamID != nil {
				kargs = append(kargs, *teamID)
			}
			kargs = append(kargs, *maxVulnerabilities)

		default:
			// Fetch all CVEs with full details
			kernelQuery = `
			SELECT
				os_version_id,
				cve,
				resolved_in_version,
				created_at
			FROM operating_system_version_vulnerabilities
			WHERE os_version_id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(linuxOSVersionIDs)), ",") + `)` + teamFilter
		}

		var kernelVulnDBResults []struct {
			OSVersionID       uint       `db:"os_version_id"`
			CVE               string     `db:"cve"`
			ResolvedInVersion *string    `db:"resolved_in_version"`
			CreatedAt         *time.Time `db:"created_at"`
			TotalCount        *uint      `db:"total_count"`
		}

		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &kernelVulnDBResults, kernelQuery, kargs...); err != nil {
			kernelVulnsChan <- nil
			errChan <- ctxerr.Wrap(ctx, err, "batch query kernel vulnerabilities from pre-aggregated table")
			return
		}

		// Convert to generic vulnResult format
		results := make([]vulnResult, len(kernelVulnDBResults))
		for i, r := range kernelVulnDBResults {
			createdAt := time.Time{}
			if r.CreatedAt != nil {
				createdAt = *r.CreatedAt
			}
			results[i] = vulnResult{
				OSVersionID:       r.OSVersionID,
				CVE:               r.CVE,
				ResolvedInVersion: r.ResolvedInVersion,
				CreatedAt:         createdAt,
				IsLinux:           true,
				TotalCount:        r.TotalCount,
			}
		}

		kernelVulnsChan <- results
		errChan <- nil
	}()

	// Wait for both goroutines to complete
	for i := 0; i < 2; i++ {
		if err := <-errChan; err != nil {
			return nil, err
		}
	}
	osVulnResults = <-osVulnsChan
	kernelVulnResults = <-kernelVulnsChan

	vulnsByKey := make(map[string][]fleet.CVE)
	cveSetByKey := make(map[string]map[string]struct{}) // Track unique CVEs per key for accurate counting
	cveSet := make(map[string]struct{})
	// Track total counts per key when using LIMIT - this is the count BEFORE limiting
	// We need to track by OSID and then aggregate by key because
	// multiple IDs can map to the same key. For example:
	//  - macOS-14.7.1 on x86_64 → operating_system_id = 123
	//  - macOS-14.7.1 on arm64 → operating_system_id = 456
	totalCountByOSID := make(map[uint]uint)        // For non-Linux: operating_system_id -> total count
	totalCountByOSVersionID := make(map[uint]uint) // For Linux: os_version_id -> total count

	// Process OS vulnerability results (non-Linux)
	processVulnResults(
		osVulnResults,
		nonLinuxOSIDMap,
		totalCountByOSID,
		vulnsByKey,
		cveSetByKey,
		cveSet,
	)

	// Process kernel vulnerability results (Linux)
	// Use optimized Linux-specific processing (no deduplication overhead)
	processLinuxVulnResults(
		ctx,
		kernelVulnResults,
		linuxOSVersionMap,
		totalCountByOSVersionID,
		vulnsByKey,
		cveSet,
		ds.logger,
	)

	// Step 3: Fetch CVE metadata for all CVEs. Every tier needs the published date for the NVD
	// link; the other metadata is Premium-only.
	if len(cveSet) > 0 {
		cveList := make([]string, 0, len(cveSet))
		for cve := range cveSet {
			cveList = append(cveList, cve)
		}

		// Fetch metadata in batches using the common batch processing utility
		batchSize := 2000
		metadataMap := make(map[string]struct {
			CVSSScore        *float64
			EPSSProbability  *float64
			CISAKnownExploit *bool
			CVEPublished     *time.Time
			Description      *string
		})

		err := common_mysql.BatchProcessSimple(cveList, batchSize, func(batch []string) error {
			placeholders := strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",")

			metaQuery := `
				SELECT
					cve,
					cvss_score,
					epss_probability,
					cisa_known_exploit,
					published,
					description
				FROM cve_meta
				WHERE cve IN (` + placeholders + `)`

			metaArgs := make([]any, len(batch))
			for j, cve := range batch {
				metaArgs[j] = cve
			}

			var metaResults []struct {
				CVE              string     `db:"cve"`
				CVSSScore        *float64   `db:"cvss_score"`
				EPSSProbability  *float64   `db:"epss_probability"`
				CISAKnownExploit *bool      `db:"cisa_known_exploit"`
				Published        *time.Time `db:"published"`
				Description      *string    `db:"description"`
			}

			if err := sqlx.SelectContext(ctx, ds.reader(ctx), &metaResults, metaQuery, metaArgs...); err != nil {
				return ctxerr.Wrap(ctx, err, "batch query CVE metadata")
			}

			for _, r := range metaResults {
				metadataMap[r.CVE] = struct {
					CVSSScore        *float64
					EPSSProbability  *float64
					CISAKnownExploit *bool
					CVEPublished     *time.Time
					Description      *string
				}{r.CVSSScore, r.EPSSProbability, r.CISAKnownExploit, r.Published, r.Description}
			}
			return nil
		})

		if err != nil {
			// BatchProcessSimple only returns error if batch processing fails
			return nil, ctxerr.Wrap(ctx, err, "batch processing CVE metadata")
		}

		// Apply metadata to vulnerabilities
		for _, vulns := range vulnsByKey {
			for i := range vulns {
				meta, ok := metadataMap[vulns[i].CVE]
				if !ok {
					continue
				}
				vulns[i].DetailsLink = fleet.NVDDetailsLink(vulns[i].CVE, meta.CVEPublished)
				if includeCVSS {
					if meta.CVSSScore != nil {
						vulns[i].CVSSScore = &meta.CVSSScore
					}
					if meta.EPSSProbability != nil {
						vulns[i].EPSSProbability = &meta.EPSSProbability
					}
					if meta.CISAKnownExploit != nil {
						vulns[i].CISAKnownExploit = &meta.CISAKnownExploit
					}
					if meta.CVEPublished != nil {
						vulns[i].CVEPublished = &meta.CVEPublished
					}
					if meta.Description != nil {
						vulns[i].Description = &meta.Description
					}
				}
			}
		}
	}

	// Step 4: Assign vulnerabilities and counts to result
	// We iterate over the result map keys (not vulnsByKey) to ensure we capture
	// all OS versions, including those with maxVulnerabilities=0 where vulnsByKey is empty

	// Build reverse map: key -> []os_version_id for O(1) lookups
	keyToOSVersionIDs := make(map[string][]uint)
	for osVersionID, key := range linuxOSVersionMap {
		keyToOSVersionIDs[key] = append(keyToOSVersionIDs[key], osVersionID)
	}

	for key := range result {
		vulns := vulnsByKey[key]

		// Calculate count
		var count int
		if maxVulnerabilities == nil {
			// No limit: use actual merged count
			count = len(vulns)
		} else {
			// LIMIT specified: need total count before limiting
			if osVersionIDs, isLinux := keyToOSVersionIDs[key]; isLinux {
				// Linux: use database total_count (exact count from pre-aggregated table)
				// Since os_version_id uniquely maps to name+version, there should be exactly one ID per key
				for _, osVersionID := range osVersionIDs {
					if totalCount, ok := totalCountByOSVersionID[osVersionID]; ok {
						count = int(totalCount) //nolint:gosec // G115
						break                   // Only one os_version_id per key
					}
				}
			} else {
				// Non-Linux: use actual count (we fetch all CVEs without database LIMIT)
				count = len(vulns)
			}
		}

		// Apply per-key limit after deduplication if maxVulnerabilities is specified (only needed for non-Linux)
		if maxVulnerabilities != nil {
			if *maxVulnerabilities == 0 {
				vulns = []fleet.CVE{}
			} else if len(vulns) > *maxVulnerabilities {
				sort.Slice(vulns, func(i, j int) bool {
					return vulns[i].CVE > vulns[j].CVE
				})
				vulns = vulns[:*maxVulnerabilities]
			}
		}

		if vulns == nil {
			vulns = []fleet.CVE{}
		}

		result[key] = fleet.OSVulnerabilitiesWithCount{
			Vulnerabilities: vulns,
			Count:           count,
		}
	}

	return result, nil
}
