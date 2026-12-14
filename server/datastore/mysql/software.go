package mysql

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/doug-martin/goqu/v9"
	_ "github.com/doug-martin/goqu/v9/dialect/mysql"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

type softwareSummary struct {
	ID               uint    `db:"id"`
	Checksum         string  `db:"checksum"`
	Name             string  `db:"name"`
	TitleID          *uint   `db:"title_id"`
	BundleIdentifier *string `db:"bundle_identifier"`
	UpgradeCode      *string `db:"upgrade_code"`
	Source           string  `db:"source"`
}

type oldAndNewUpgradeCodePtrs struct {
	old *string
	new *string
}

// tracer is an OTEL tracer. It has no-op behavior when OTEL is not enabled.
// If provider is set later (with otel.SetTracerProvider), the tracer will start using the new provider.
var tracer = otel.Tracer("github.com/fleetdm/fleet/v4/server/datastore/mysql")

// Since DB may have millions of software items, we need to batch the aggregation counts to avoid long SQL query times.
// This is a variable so it can be adjusted during unit testing.
var countHostSoftwareBatchSize = uint64(100000)

// trailingNonWordChars matches trailing anything not a letter, digit, or underscore
var trailingNonWordChars = regexp.MustCompile(`\W+$`)

// Since a host may have a lot of software items, we need to batch the inserts.
// The maximum number of software items we can insert at one time is governed by max_allowed_packet, which already be set to a high value for MDM bootstrap packages,
// and by the maximum number of placeholders in a prepared statement, which is 65,536. These are already fairly large limits.
// This is a variable, so it can be adjusted during unit testing.
var softwareInsertBatchSize = 1000

// softwareInventoryInsertBatchSize is used for pre-inserting software inventory entries
// outside the main software ingestion transaction. Smaller batches reduce lock contention.
var softwareInventoryInsertBatchSize = 100

// cleanupBatchSize controls how many orphaned software rows are deleted per batch during SyncHostsSoftware cleanup.
// Smaller batches hold locks for shorter durations, reducing contention with concurrent software ingestion.
var cleanupBatchSize = 1000

// cleanupMaxIterations caps the number of batches per cleanup invocation to prevent the loop from running indefinitely.
// With cleanupBatchSize=1000, this allows up to 100K orphaned software rows to be cleaned up per cron run.
// Any remaining orphans will be processed on the next hourly cron cycle.
var cleanupMaxIterations = 100

// Test hook run after each unused-software delete batch, to change host links mid-run.
var cleanupUnusedSoftwareAfterBatchHook func()

func softwareSliceToMap(softwareItems []fleet.Software) map[string]fleet.Software {
	result := make(map[string]fleet.Software, len(softwareItems))
	for _, s := range softwareItems {
		result[s.ToUniqueStr()] = s
	}
	return result
}

// windowsFMAMatchesCacheTTL bounds how long ingestion may keep matching against a stale
// set of Windows Fleet-maintained apps. Short, because it delays a newly added app from
// collapsing titles; a var so tests can shorten it further.
var windowsFMAMatchesCacheTTL = 30 * time.Second

// getWindowsFMAMatchesCached returns the Windows FMAs to match reported program names
// against, from a short-lived in-process cache. The returned slice is shared and must
// not be mutated. See the field comments on Datastore for why this is TTL-only.
func (ds *Datastore) getWindowsFMAMatchesCached(ctx context.Context) ([]fleet.MaintainedApp, error) {
	ds.windowsFMAMatchesMu.RLock()
	names, expiry := ds.windowsFMAMatches, ds.windowsFMAMatchesExpiry
	ds.windowsFMAMatchesMu.RUnlock()
	if time.Now().Before(expiry) {
		return names, nil
	}

	result, err, _ := ds.windowsFMAMatchesSF.Do("windowsFMANames", func() (any, error) {
		fresh, err := ds.GetWindowsFMAMatches(ctx)
		if err != nil {
			return nil, err
		}
		ds.windowsFMAMatchesMu.Lock()
		ds.windowsFMAMatches = fresh
		ds.windowsFMAMatchesExpiry = time.Now().Add(windowsFMAMatchesCacheTTL)
		ds.windowsFMAMatchesMu.Unlock()
		return fresh, nil
	})
	if err != nil {
		return nil, err
	}
	fresh, _ := result.([]fleet.MaintainedApp)
	return fresh, nil
}

// clearWindowsFMAMatchesCache drops the cached Windows FMA set, forcing the next
// ingestion to read through. Used by tests, which share a Datastore across cases.
func (ds *Datastore) clearWindowsFMAMatchesCache() {
	ds.windowsFMAMatchesMu.Lock()
	defer ds.windowsFMAMatchesMu.Unlock()
	ds.windowsFMAMatches = nil
	ds.windowsFMAMatchesExpiry = time.Time{}
}

// expireWindowsFMAMatchesCache backdates the cache expiry, leaving the cached set in
// place. Lets tests exercise the TTL path without sleeping: unlike
// clearWindowsFMAMatchesCache, the next read misses because the entry is stale rather
// than absent, which is what expiry actually looks like.
func (ds *Datastore) expireWindowsFMAMatchesCache() {
	ds.windowsFMAMatchesMu.Lock()
	defer ds.windowsFMAMatchesMu.Unlock()
	ds.windowsFMAMatchesExpiry = time.Now().Add(-time.Second)
}

func (ds *Datastore) UpdateHostSoftware(ctx context.Context, hostID uint, software []fleet.Software, opts ...fleet.UpdateHostSoftwareOption) (*fleet.UpdateHostSoftwareDBResult, error) {
	// OTEL instrumentation. It has no-op behavior when OTEL is not enabled.
	ctx, span := tracer.Start(ctx, "mysql.UpdateHostSoftware",
		trace.WithSpanKind(trace.SpanKindInternal),
		trace.WithAttributes(
			attribute.Int("host_id", int(hostID)), //nolint:gosec
			attribute.Int("software_count", len(software)),
		))
	defer span.End()

	var options fleet.UpdateHostSoftwareOptions
	for _, opt := range opts {
		opt(&options)
	}
	return ds.applyChangesForNewSoftwareDB(ctx, hostID, software, options)
}

// MarkSoftwareAsAITool reads first and only updates the rows not yet flagged, so the hourly
// ingest stays off the writer once a host's rows are flagged. The read goes to the replica on
// purpose, like applyChangesForNewSoftwareDB: a stale answer either repeats an idempotent update
// or defers the flag to the host's next ingest.
func (ds *Datastore) MarkSoftwareAsAITool(ctx context.Context, software []fleet.Software) error {
	seen := make(map[string]struct{}, len(software))
	checksums := make([][]byte, 0, len(software))
	for _, sw := range software {
		checksum, err := sw.ComputeRawChecksum()
		if err != nil {
			return ctxerr.Wrap(ctx, err, "compute software checksum")
		}
		if _, ok := seen[string(checksum)]; ok {
			continue
		}
		seen[string(checksum)] = struct{}{}
		checksums = append(checksums, checksum)
	}

	return common_mysql.BatchProcessSimple(checksums, 500, func(batch [][]byte) error {
		stmt, args, err := sqlx.In(`SELECT checksum FROM software WHERE checksum IN (?) AND ai_tool = 0`, batch)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build select unflagged software query")
		}
		var unflagged [][]byte
		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &unflagged, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "select unflagged software")
		}
		if len(unflagged) == 0 {
			return nil
		}
		stmt, args, err = sqlx.In(`UPDATE software SET ai_tool = 1 WHERE checksum IN (?)`, unflagged)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build mark software as ai tool query")
		}
		if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
			// Not retried, like applyChangesForNewSoftwareDB: this runs on every ingest, so the
			// host's next refresh flags these rows.
			if common_mysql.RetryableError(err) {
				ds.logger.InfoContext(ctx, "retryable error marking software as ai tool, will retry on next agent refresh", "err", err)
				return nil
			}
			return ctxerr.Wrap(ctx, err, "mark software as ai tool")
		}
		return nil
	})
}

// aiToolTitleIDs returns the subset of titleIDs that have at least one software row flagged as an
// AI tool.
func (ds *Datastore) aiToolTitleIDs(ctx context.Context, q sqlx.QueryerContext, titleIDs []uint) (map[uint]struct{}, error) {
	result := make(map[uint]struct{})
	err := common_mysql.BatchProcessSimple(titleIDs, 32000, func(batch []uint) error {
		stmt, args, err := sqlx.In(`SELECT DISTINCT title_id FROM software WHERE ai_tool = 1 AND title_id IN (?)`, batch)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build ai tool title ids query")
		}
		var ids []uint
		if err := sqlx.SelectContext(ctx, q, &ids, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "select ai tool title ids")
		}
		for _, id := range ids {
			result[id] = struct{}{}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// setHostSoftwareAITool fills ai_tool on a page of host software. When the list was filtered to AI
// tools every title qualifies; otherwise one lookup over the page's title IDs decides.
func (ds *Datastore) setHostSoftwareAITool(ctx context.Context, aiToolFilter bool, software []*fleet.HostSoftwareWithInstaller) error {
	switch {
	case aiToolFilter:
		for _, s := range software {
			s.AITool = new(true)
		}
	case len(software) > 0:
		titleIDs := make([]uint, 0, len(software))
		for _, s := range software {
			titleIDs = append(titleIDs, s.ID)
		}
		aiToolTitles, err := ds.aiToolTitleIDs(ctx, ds.reader(ctx), titleIDs)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "get ai tool host software titles")
		}
		for _, s := range software {
			_, ok := aiToolTitles[s.ID]
			s.AITool = new(ok)
		}
	}
	return nil
}

func (ds *Datastore) UpdateHostSoftwareInstalledPaths(
	ctx context.Context,
	hostID uint,
	reported map[string]fleet.ExecutableHashes,
	mutationResults *fleet.UpdateHostSoftwareDBResult,
) error {
	currS := mutationResults.CurrInstalled()

	hsip, err := ds.getHostSoftwareInstalledPaths(ctx, hostID)
	if err != nil {
		return err
	}

	// Preserved software was not reported this time, so its stored paths are left as they are
	// rather than deleted for not being reported.
	if mutationResults != nil && len(mutationResults.Preserved) > 0 {
		preserved := make(map[uint]struct{}, len(mutationResults.Preserved))
		for _, sw := range mutationResults.Preserved {
			preserved[sw.ID] = struct{}{}
		}
		hsip = slices.DeleteFunc(hsip, func(p fleet.HostSoftwareInstalledPath) bool {
			_, ok := preserved[p.SoftwareID]
			return ok
		})
	}

	toI, toU, toD, err := hostSoftwareInstalledPathsDelta(ctx, hostID, reported, hsip, currS, ds.logger)
	if err != nil {
		return err
	}

	if len(toI) == 0 && len(toU) == 0 && len(toD) == 0 {
		// Nothing to do ...
		return nil
	}

	// Not using withRetryTxx on purpose.
	// If we use withRetryTxx, when this table is contended, retrying parks connections
	// on the same locks for up to another lock-wait timeout each, multiplying the load.
	// Failing fast is safe because the delta is recomputed from scratch on the
	// host's next software report.
	return ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		if err := deleteHostSoftwareInstalledPaths(ctx, tx, toD); err != nil {
			return err
		}

		if err := insertHostSoftwareInstalledPaths(ctx, tx, toI); err != nil {
			return err
		}

		return updateHostSoftwareInstalledPathExecutables(ctx, tx, toU)
	})
}

// getHostSoftwareInstalledPaths returns all HostSoftwareInstalledPath for the given hostID.
func (ds *Datastore) getHostSoftwareInstalledPaths(
	ctx context.Context,
	hostID uint,
) (
	[]fleet.HostSoftwareInstalledPath,
	error,
) {
	stmt := `
		SELECT t.id, t.host_id, t.software_id, t.installed_path, t.team_identifier, t.cdhash_sha256, t.executable_sha256, t.executable_path, t.executable_hashes
		FROM host_software_installed_paths t
		WHERE t.host_id = ?
	`

	var result []fleet.HostSoftwareInstalledPath
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &result, stmt, hostID); err != nil {
		return nil, err
	}

	return result, nil
}

// groupHostSoftwareInstalledPaths groups installed path rows by software ID, returning the
// installed paths and the signature information of each row. A Homebrew keg is one row carrying
// the executables it installs, and expands to one signature information entry per executable.
func groupHostSoftwareInstalledPaths(installedPaths []fleet.HostSoftwareInstalledPath) (map[uint][]string, map[uint][]fleet.PathSignatureInformation) {
	pathsBySoftwareID := make(map[uint][]string)
	signatureInfoBySoftwareID := make(map[uint][]fleet.PathSignatureInformation)
	seenPaths := make(map[uint]map[string]struct{})
	for _, ip := range installedPaths {
		if _, ok := seenPaths[ip.SoftwareID][ip.InstalledPath]; !ok {
			if seenPaths[ip.SoftwareID] == nil {
				seenPaths[ip.SoftwareID] = make(map[string]struct{})
			}
			seenPaths[ip.SoftwareID][ip.InstalledPath] = struct{}{}
			pathsBySoftwareID[ip.SoftwareID] = append(pathsBySoftwareID[ip.SoftwareID], ip.InstalledPath)
		}
		if len(ip.ExecutableHashes) > 0 {
			signatureInfoBySoftwareID[ip.SoftwareID] = append(signatureInfoBySoftwareID[ip.SoftwareID], kegSignatureInformation(ip)...)
			continue
		}
		signatureInfoBySoftwareID[ip.SoftwareID] = append(signatureInfoBySoftwareID[ip.SoftwareID], fleet.PathSignatureInformation{
			InstalledPath:    ip.InstalledPath,
			TeamIdentifier:   ip.TeamIdentifier,
			CDHashSHA256:     ip.CDHashSHA256,
			ExecutableSHA256: ip.ExecutableSHA256,
			ExecutablePath:   ip.ExecutablePath,
		})
	}
	return pathsBySoftwareID, signatureInfoBySoftwareID
}

// kegSignatureInformation expands a keg's executables into one entry each, rebuilding every
// absolute path from the Cellar directory the keys are relative to. Entries are sorted by path so
// the API returns them in a stable order.
//
// A file the host has reported but fleetd has not hashed yet is left out: every entry carries a
// hash, which is what the API and the frontend expect, and the entry appears once a run hashes it.
func kegSignatureInformation(ip fleet.HostSoftwareInstalledPath) []fleet.PathSignatureInformation {
	info := make([]fleet.PathSignatureInformation, 0, len(ip.ExecutableHashes))
	for _, relPath := range slices.Sorted(maps.Keys(ip.ExecutableHashes)) {
		hash := ip.ExecutableHashes[relPath]
		if hash == "" {
			continue
		}
		info = append(info, fleet.PathSignatureInformation{
			InstalledPath:    ip.InstalledPath,
			TeamIdentifier:   ip.TeamIdentifier,
			ExecutableSHA256: &hash,
			ExecutablePath:   new(ip.InstalledPath + "/" + relPath),
		})
	}
	return info
}

// macOSApplicationsFolderTitleIDs returns the set of software title IDs that
// have at least one macOS app installed anywhere under the /Applications folder
// on the given host, including vendor subfolders (e.g.
// /Applications/Vendor/Foo.app). Apps nested inside another app bundle, apps
// under /Applications/Utilities, system apps, and user-local apps are excluded.
func (ds *Datastore) macOSApplicationsFolderTitleIDs(ctx context.Context, hostID uint) (map[uint]struct{}, error) {
	// The .app/ check also drops Apple silicon iOS apps (Foo.app/Wrapper/Foo.app), which ingest keeps.
	const stmt = `
		SELECT DISTINCT s.title_id
		FROM host_software_installed_paths hsip
		JOIN software s ON s.id = hsip.software_id
		WHERE hsip.host_id = ?
			AND s.source = 'apps'
			AND hsip.installed_path LIKE '/Applications/%'
			AND hsip.installed_path NOT LIKE '/Applications/%.app/%'
			AND hsip.installed_path NOT LIKE '/Applications/Utilities/%'
			AND s.title_id IS NOT NULL`

	var ids []uint
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &ids, stmt, hostID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "select macos top-level application title ids")
	}

	set := make(map[uint]struct{}, len(ids))
	for _, id := range ids {
		set[id] = struct{}{}
	}
	return set, nil
}

// hostSoftwareInstalledPathsDelta returns what should be inserted, updated and deleted to keep
// the 'host_software_installed_paths' table in-sync with the osquery reported query results.
// 'reported' is keyed by fleet.HostSoftwareInstalledPathKey, its value carrying the executables a
// Homebrew keg installs.
// 'stored' contains all 'host_software_installed_paths' rows for the given host.
// 'hostSoftware' contains the current software installed on the host.
func hostSoftwareInstalledPathsDelta(
	ctx context.Context,
	hostID uint,
	reported map[string]fleet.ExecutableHashes,
	stored []fleet.HostSoftwareInstalledPath,
	hostSoftware []fleet.Software,
	logger *slog.Logger,
) (
	toInsert []fleet.HostSoftwareInstalledPath,
	toUpdate []fleet.HostSoftwareInstalledPath,
	toDelete []uint,
	err error,
) {
	if len(reported) != 0 && len(hostSoftware) == 0 {
		// Error condition, something reported implies that the host has some software
		err = fmt.Errorf("software installed paths for host %d were reported but host contains no software", hostID)
		return
	}

	sIDLookup := map[uint]fleet.Software{}
	for _, s := range hostSoftware {
		sIDLookup[s.ID] = s
	}

	sUnqStrLook := map[string]fleet.Software{}
	for _, s := range hostSoftware {
		sUnqStrLook[s.ToUniqueStr()] = s
	}

	reportedKeys := make(map[string]fleet.HostSoftwareInstalledPathKey, len(reported))
	for key := range reported {
		parsed, ok := fleet.ParseHostSoftwareInstalledPathKey(key)
		if !ok {
			logger.DebugContext(ctx, "skipping malformed installed path key", "host_id", hostID)
			continue
		}
		reportedKeys[key] = parsed
	}

	iSPathLookup := make(map[string]fleet.HostSoftwareInstalledPath)
	for _, iP := range stored {
		s, ok := sIDLookup[iP.SoftwareID]
		if !ok {
			// Software currently not found on the host, should be deleted ...
			toDelete = append(toDelete, iP.ID)
			continue
		}
		var cdHashSHA256, execHashSHA256, execPath string
		if iP.CDHashSHA256 != nil {
			cdHashSHA256 = *iP.CDHashSHA256
		}
		if iP.ExecutableSHA256 != nil {
			execHashSHA256 = *iP.ExecutableSHA256
		}
		if iP.ExecutablePath != nil {
			execPath = *iP.ExecutablePath
		}
		key := fleet.HostSoftwareInstalledPathKey{
			InstalledPath:     iP.InstalledPath,
			TeamIdentifier:    iP.TeamIdentifier,
			CDHashSHA256:      cdHashSHA256,
			ExecutableSHA256:  execHashSHA256,
			ExecutablePath:    execPath,
			SoftwareUniqueStr: s.ToUniqueStr(),
		}.String()
		iSPathLookup[key] = iP

		// Anything stored but not reported should be deleted.
		if _, ok := reportedKeys[key]; !ok {
			toDelete = append(toDelete, iP.ID)
			continue
		}
		if merged, changed := mergeExecutableHashes(iP.ExecutableHashes, reported[key]); changed {
			iP.ExecutableHashes = merged
			toUpdate = append(toUpdate, iP)
		}
	}

	for key, parsed := range reportedKeys {
		// Shouldn't be a common occurence ... everything 'reported' should be in the the software table
		// because this executes after 'ds.UpdateHostSoftware'
		s, ok := sUnqStrLook[parsed.SoftwareUniqueStr]
		if !ok {
			logger.DebugContext(ctx, "skipping installed path for software not found", "host_id", hostID, "unq_str", parsed.SoftwareUniqueStr)
			continue
		}

		if _, ok := iSPathLookup[key]; ok {
			// Nothing to do
			continue
		}

		var cdHashSHA256, execSHA256, execPath *string
		if parsed.CDHashSHA256 != "" {
			cdHashSHA256 = new(parsed.CDHashSHA256)
		}
		if parsed.ExecutableSHA256 != "" {
			execSHA256 = new(parsed.ExecutableSHA256)
		}
		if parsed.ExecutablePath != "" {
			execPath = new(parsed.ExecutablePath)
		}

		toInsert = append(toInsert, fleet.HostSoftwareInstalledPath{
			HostID:           hostID,
			SoftwareID:       s.ID,
			InstalledPath:    parsed.InstalledPath,
			TeamIdentifier:   parsed.TeamIdentifier,
			CDHashSHA256:     cdHashSHA256,
			ExecutableSHA256: execSHA256,
			ExecutablePath:   execPath,
			ExecutableHashes: reported[key],
		})
	}

	return
}

// mergeExecutableHashes applies a keg's reported executables to what is stored, carrying the
// stored hash over for a file the host reported without one, and reports whether the result
// differs from what is stored.
//
// The report is the keg's membership, so a file that stops being reported loses its entry. A nil
// report is not a report: the software is not a keg, or the override query did not run, and
// absence of the query is never evidence that a keg lost its executables. An empty but non-nil
// report is the query saying the keg installs no Mach-O files.
func mergeExecutableHashes(stored, reported fleet.ExecutableHashes) (fleet.ExecutableHashes, bool) {
	if reported == nil {
		return stored, false
	}
	merged := make(fleet.ExecutableHashes, len(reported))
	for path, hash := range reported {
		if hash == "" {
			// fleetd found the file but spent its hashing budget before reaching it.
			hash = stored[path]
		}
		merged[path] = hash
	}
	return merged, !maps.Equal(merged, stored)
}

func deleteHostSoftwareInstalledPaths(
	ctx context.Context,
	tx sqlx.ExtContext,
	toDelete []uint,
) error {
	if len(toDelete) == 0 {
		return nil
	}

	const batchSize = 500
	for i := 0; i < len(toDelete); i += batchSize {
		end := min(i+batchSize, len(toDelete))
		batch := toDelete[i:end]

		stmt := `DELETE FROM host_software_installed_paths WHERE id IN (?)`
		stmt, args, err := sqlx.In(stmt, batch)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "building delete statement for delete host_software_installed_paths")
		}
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "executing delete statement for delete host_software_installed_paths")
		}
	}

	return nil
}

func insertHostSoftwareInstalledPaths(
	ctx context.Context,
	tx sqlx.ExtContext,
	toInsert []fleet.HostSoftwareInstalledPath,
) error {
	if len(toInsert) == 0 {
		return nil
	}

	stmt := "INSERT INTO host_software_installed_paths (host_id, software_id, installed_path, team_identifier, cdhash_sha256, executable_sha256, executable_path, executable_hashes) VALUES %s"
	batchSize := 500

	for i := 0; i < len(toInsert); i += batchSize {
		end := i + batchSize
		if end > len(toInsert) {
			end = len(toInsert)
		}
		batch := toInsert[i:end]

		var args []interface{}
		for _, v := range batch {
			args = append(args, v.HostID, v.SoftwareID, v.InstalledPath, v.TeamIdentifier, v.CDHashSHA256, v.ExecutableSHA256, v.ExecutablePath, v.ExecutableHashes)
		}

		placeHolders := strings.TrimSuffix(strings.Repeat("(?, ?, ?, ?, ?, ?, ?, ?), ", len(batch)), ", ")
		stmt := fmt.Sprintf(stmt, placeHolders)

		_, err := tx.ExecContext(ctx, stmt, args...)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "inserting rows into host_software_installed_paths")
		}
	}

	return nil
}

// updateHostSoftwareInstalledPathExecutables rewrites the executables of rows that keep their
// identity, which only a Homebrew keg has. One statement per row rather than a batched upsert:
// the row count is a keg whose executables changed since the last report, so it is zero once a
// host has converged, and an upsert keyed on the primary key would silently insert a row with a
// hand-picked id if the row had been deleted in between.
func updateHostSoftwareInstalledPathExecutables(
	ctx context.Context,
	tx sqlx.ExtContext,
	toUpdate []fleet.HostSoftwareInstalledPath,
) error {
	const stmt = `UPDATE host_software_installed_paths SET executable_hashes = ? WHERE id = ?`

	for _, v := range toUpdate {
		if _, err := tx.ExecContext(ctx, stmt, v.ExecutableHashes, v.ID); err != nil {
			return ctxerr.Wrap(ctx, err, "updating executables in host_software_installed_paths")
		}
	}

	return nil
}

// minLastOpenedAtDiff is how much later a reported last opened time must be than the stored one
// to be saved, so small differences in reported times (for example, between copies of an app
// installed in two locations) don't cause a database write on every check-in.
const minLastOpenedAtDiff = 5 * time.Second

func nothingChanged(current, incoming []fleet.Software) (
	map[string]fleet.Software, map[string]fleet.Software, bool,
) {
	// Process incoming software to ensure there are no duplicates, since the same software can be installed at multiple paths.
	incomingMap := make(map[string]fleet.Software, len(current)) // setting len(current) as the length since that should be the common case
	for _, s := range incoming {
		uniqueStr := s.ToUniqueStr()
		if duplicate, ok := incomingMap[uniqueStr]; ok {
			// Check the last opened at timestamp and keep the latest.
			if s.LastOpenedAt == nil ||
				(duplicate.LastOpenedAt != nil && !s.LastOpenedAt.After(*duplicate.LastOpenedAt)) {
				continue // keep the duplicate
			}
		}
		incomingMap[uniqueStr] = s
	}
	currentMap := softwareSliceToMap(current)
	if len(currentMap) != len(incomingMap) {
		return currentMap, incomingMap, false
	}

	for _, s := range incomingMap {
		cur, ok := currentMap[s.ToUniqueStr()]
		if !ok {
			return currentMap, incomingMap, false
		}

		// if the incoming software has a last opened at timestamp and it differs
		// significantly from the current timestamp (or there is no current
		// timestamp), then consider that something changed.
		if s.LastOpenedAt != nil {
			if cur.LastOpenedAt == nil {
				return currentMap, incomingMap, false
			}

			oldLast := *cur.LastOpenedAt
			newLast := *s.LastOpenedAt
			if newLast.Sub(oldLast) >= minLastOpenedAtDiff {
				return currentMap, incomingMap, false
			}
		}
	}

	return currentMap, incomingMap, true
}

// restoreReportedNames renames the host's stored software, in memory only, to the name the host
// reports it under. An app can be stored under its Fleet-maintained app name ("Zoom") while the
// host reports it as "zoom.us" and the row's checksum is still the one for "zoom.us". The diff
// of stored against reported software includes the name, so without this the app would look
// uninstalled and installed again on every report.
//
// A stored row takes a reported name only when that software's checksum is the row's, which is
// how a report is linked to a row. The stored side is the one renamed because the installed
// paths and AI tool steps that follow match on reported names too.
func restoreReportedNames(current, incoming []fleet.Software) error {
	if len(current) == 0 {
		return nil
	}
	stored := make(map[string]struct{}, len(current))
	for _, s := range current {
		stored[s.ToUniqueStr()] = struct{}{}
	}
	var byChecksum map[string]int
	for _, s := range incoming {
		if _, ok := stored[s.ToUniqueStr()]; ok {
			continue
		}
		if byChecksum == nil {
			byChecksum = make(map[string]int, len(current))
			for i, c := range current {
				byChecksum[c.Checksum] = i
			}
		}
		checksum, err := s.ComputeRawChecksum()
		if err != nil {
			return err
		}
		if i, ok := byChecksum[string(checksum)]; ok {
			current[i].Name = s.Name
		}
	}
	return nil
}

func (ds *Datastore) ListSoftwareByHostIDShort(ctx context.Context, hostID uint) ([]fleet.Software, error) {
	return listSoftwareByHostIDShort(ctx, ds.reader(ctx), hostID)
}

func listSoftwareByHostIDShort(
	ctx context.Context,
	db sqlx.QueryerContext,
	hostID uint,
) ([]fleet.Software, error) {
	q := `
SELECT
    s.id,
    s.name,
    s.version,
    s.source,
    s.extension_for,
    s.bundle_identifier,
    s.release,
    s.vendor,
    s.arch,
    s.extension_id,
    s.upgrade_code,
    s.application_id,
    s.ai_tool,
    s.checksum,
    hs.last_opened_at,
    sm.epoch
FROM
    software s
    JOIN host_software hs ON hs.software_id = s.id
    LEFT JOIN software_metadata sm ON sm.software_id = s.id
WHERE
    hs.host_id = ?
`
	var softwares []fleet.Software
	err := sqlx.SelectContext(ctx, db, &softwares, q, hostID)
	if err != nil {
		return nil, err
	}

	return softwares, nil
}

// filterSoftwareWithEmptyNames removes software entries with empty names in-place.
// This is a well-known Go idiom: https://go.dev/wiki/SliceTricks#filter-in-place
func filterSoftwareWithEmptyNames(software []fleet.Software) []fleet.Software {
	n := 0
	for _, sw := range software {
		if sw.Name != "" {
			software[n] = sw
			n++
		}
	}
	return software[:n]
}

// applyChangesForNewSoftwareDB returns the current host software and the applied mutations: what
// was inserted and what was deleted
func (ds *Datastore) applyChangesForNewSoftwareDB(
	ctx context.Context,
	hostID uint,
	incomingSoftware []fleet.Software,
	opts fleet.UpdateHostSoftwareOptions,
) (*fleet.UpdateHostSoftwareDBResult, error) {
	r := &fleet.UpdateHostSoftwareDBResult{}

	// We want to make sure we have valid data before proceeding. We've seen Windows programs with empty names.
	incomingSoftware = filterSoftwareWithEmptyNames(incomingSoftware)

	// This code executes once an hour for each host, so we should optimize for MySQL writer DB performance.
	// We use a reader DB to avoid accessing the writer. If nothing has changed, we avoid all access to the writer.
	// It is possible that the software list is out of sync between the reader and the writer. This is unlikely because
	// it is updated once an hour under normal circumstances. If this does occur, the software list will be updated
	// once again in an hour.
	currentSoftware, err := listSoftwareByHostIDShort(ctx, ds.reader(ctx), hostID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "loading current software for host")
	}
	if err := restoreReportedNames(currentSoftware, incomingSoftware); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "restore reported software names")
	}
	r.WasCurrInstalled = currentSoftware

	// Preserved rows are re-reported as the host already has them, so they are never deleted
	// and, being unchanged, never written. A row the report does contain is not preserved, so
	// its paths are reconciled against the report like any other.
	if len(opts.PreserveSources) > 0 {
		reported := make(map[string]struct{}, len(incomingSoftware))
		for _, sw := range incomingSoftware {
			reported[sw.ToUniqueStr()] = struct{}{}
		}
		for _, sw := range currentSoftware {
			if !slices.Contains(opts.PreserveSources, sw.Source) {
				continue
			}
			if _, ok := reported[sw.ToUniqueStr()]; ok {
				continue
			}
			r.Preserved = append(r.Preserved, sw)
			incomingSoftware = append(incomingSoftware, sw)
		}
	}

	current, incoming, noChanges := nothingChanged(currentSoftware, incomingSoftware)
	if noChanges {
		return r, nil
	}

	existingSoftwareSummaries, incomingSoftwareByChecksum, incomingChecksumsToExistingTitles, err := ds.getExistingSoftware(ctx, current, incoming)
	if err != nil {
		return r, err
	}

	// PHASE 1: Pre-insert software inventory data outside the main transaction
	// This reduces lock contention by breaking up large INSERT IGNORE operations
	// into smaller, faster transactions that release locks quickly.
	// These operations are idempotent due to INSERT IGNORE.
	if len(incomingSoftwareByChecksum) > 0 {

		err = ds.reconcileExistingTitleEmptyWindowsUpgradeCodes(ctx, incomingSoftwareByChecksum, incomingChecksumsToExistingTitles)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "update software titles upgrade code")
		}
		// Pre-insert software and titles in small batches
		err = ds.preInsertSoftwareInventory(ctx, existingSoftwareSummaries, incomingSoftwareByChecksum, incomingChecksumsToExistingTitles)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "pre-insert software inventory")
		}

	}

	// PHASE 2: Main transaction for host-specific operations
	// We do not retry the transaction here because we do not want to overwhelm the DB.
	// The transaction will be retried naturally when the agent refreshes (or IT admin requests a refresh).
	err = ds.withTx(
		ctx, func(tx sqlx.ExtContext) error {
			deleted, err := deleteUninstalledHostSoftwareDB(ctx, tx, hostID, current, incoming)
			if err != nil {
				return err
			}
			r.Deleted = deleted

			// Link the pre-inserted software to this host
			// Software inventory entries were already created in Phase 1
			inserted, err := ds.linkSoftwareToHost(ctx, tx, hostID, incomingSoftwareByChecksum)
			if err != nil {
				return err
			}
			r.Inserted = inserted

			if err = correctStoredEpochsDB(ctx, tx, deleted, inserted); err != nil {
				return err
			}

			if err = checkForDeletedInstalledSoftware(ctx, tx, deleted, r.Inserted, hostID); err != nil {
				return err
			}

			if err = updateModifiedHostSoftwareDB(ctx, tx, hostID, current, incoming, ds.logger); err != nil {
				return err
			}

			if err = updateSoftwareUpdatedAt(ctx, tx, hostID); err != nil {
				return err
			}
			return nil
		},
	)
	if err != nil {
		// Check if this is a retryable error (e.g., deadlock, lock timeout)
		if common_mysql.RetryableError(err) {
			// Log the retryable error and return the current state without changes.
			// The transaction rolled back, so Deleted and Inserted will be empty.
			ds.logger.InfoContext(ctx, "retryable error during software update, will retry on next agent refresh", "err", err, "host_id", hostID)
			return r, nil
		}
		return nil, err
	}
	return r, nil
}

func checkForDeletedInstalledSoftware(ctx context.Context, tx sqlx.ExtContext, deleted []fleet.Software, inserted []fleet.Software,
	hostID uint,
) error {
	// Between deleted and inserted software, check which software titles were deleted.
	// If software titles were deleted, get the software titles of the installed software.
	// See if deleted titles match installed software titles.
	// If so, mark the installed software as removed.
	var deletedTitles map[string]struct{}
	if len(deleted) > 0 {
		deletedTitles = make(map[string]struct{}, len(deleted))
		for _, d := range deleted {
			// We don't support installing browser plugins as of 2024/08/22
			if d.ExtensionFor == "" {
				deletedTitles[UniqueSoftwareTitleStr(BundleIdentifierOrName(d.BundleIdentifier, d.Name), d.Source)] = struct{}{}
			}
		}
		for _, i := range inserted {
			// We don't support installing browser plugins as of 2024/08/22
			if i.ExtensionFor == "" {
				key := UniqueSoftwareTitleStr(BundleIdentifierOrName(i.BundleIdentifier, i.Name), i.Source)
				delete(deletedTitles, key)
			}
		}
	}
	if len(deletedTitles) > 0 {
		installedTitles, err := getInstalledByFleetSoftwareTitles(ctx, tx, hostID)
		if err != nil {
			return err
		}
		type deletedValue struct {
			vpp bool
		}
		deletedTitleIDs := make(map[uint]deletedValue, 0)
		for _, title := range installedTitles {
			bundleIdentifier := ""
			if title.BundleIdentifier != nil {
				bundleIdentifier = *title.BundleIdentifier
			}
			key := UniqueSoftwareTitleStr(BundleIdentifierOrName(bundleIdentifier, title.Name), title.Source)
			if _, ok := deletedTitles[key]; ok {
				deletedTitleIDs[title.ID] = deletedValue{vpp: title.VPPAppsCount > 0}
			}
		}
		if len(deletedTitleIDs) > 0 {
			IDs := make([]uint, 0, len(deletedTitleIDs))
			vppIDs := make([]uint, 0, len(deletedTitleIDs))
			for id, value := range deletedTitleIDs {
				if value.vpp {
					vppIDs = append(vppIDs, id)
				} else {
					IDs = append(IDs, id)
				}
			}
			if len(IDs) > 0 {
				if err = markHostSoftwareInstallsRemoved(ctx, tx, hostID, IDs); err != nil {
					return err
				}
			}
			if len(vppIDs) > 0 {
				if err = markHostVPPSoftwareInstallsRemoved(ctx, tx, hostID, vppIDs); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (ds *Datastore) getExistingSoftware(
	ctx context.Context, current map[string]fleet.Software, incoming map[string]fleet.Software,
) (
	currentSoftwareSummaries []softwareSummary,
	newChecksumsToSoftware map[string]fleet.Software,
	incomingChecksumsToTitleSummaries map[string]fleet.SoftwareTitleSummary,
	err error,
) {
	// TODO(jacob) - the `incoming` argument here should already contain a map of checksum:Software, put
	// together by the `nothingChanged` function upstream. Is this redundant?
	// Compute checksums for all incoming software, which we will use for faster retrieval, since checksum is a unique index
	newChecksumsToSoftware = make(map[string]fleet.Software, len(current))
	// TODO(jacob) - below set seems to be the same as above map but without Software values for each key.
	// Are both necessary, or can we just use the map everywhere?
	setOfNewSWChecksums := make(map[string]struct{})
	for uniqueName, s := range incoming {
		_, ok := current[uniqueName]
		if !ok {
			// -> incoming SW is new
			checksum, err := s.ComputeRawChecksum()
			if err != nil {
				return nil, nil, nil, err
			}
			newChecksumsToSoftware[string(checksum)] = s
			setOfNewSWChecksums[string(checksum)] = struct{}{}
		}
	}

	if len(newChecksumsToSoftware) > 0 {
		sliceOfNewSWChecksums := make([]string, 0, len(newChecksumsToSoftware))
		for checksum := range newChecksumsToSoftware {
			sliceOfNewSWChecksums = append(sliceOfNewSWChecksums, checksum)
		}
		// We use the replica DB for retrieval to minimize the traffic to the writer DB.
		// It is OK if the software is not found in the replica DB, because we will then attempt to insert it in the writer DB.
		currentSoftwareSummaries, err = getExistingSoftwareSummariesByChecksums(ctx, ds.reader(ctx), sliceOfNewSWChecksums)
		if err != nil {
			return nil, nil, nil, err
		}

		for _, currentSoftwareSummary := range currentSoftwareSummaries {
			_, ok := newChecksumsToSoftware[currentSoftwareSummary.Checksum]
			if !ok {
				// This should never happen. If it does, we have a bug.
				return nil, nil, nil, ctxerr.New(
					ctx, fmt.Sprintf("current software: software not found for checksum %s", hex.EncodeToString([]byte(currentSoftwareSummary.Checksum))),
				)
			}
			delete(setOfNewSWChecksums, currentSoftwareSummary.Checksum)
		}
	}

	if len(setOfNewSWChecksums) == 0 {
		return currentSoftwareSummaries, newChecksumsToSoftware, incomingChecksumsToTitleSummaries, nil
	}

	// There's new software, so we try to get the titles already stored in `software_titles` for them.
	incomingChecksumsToTitleSummaries, _, err = ds.getIncomingSoftwareChecksumsToExistingTitles(ctx, setOfNewSWChecksums, newChecksumsToSoftware)
	if err != nil {
		return nil, nil, nil, ctxerr.Wrap(ctx, err, "get incoming software checksums to existing titles")
	}

	return currentSoftwareSummaries, newChecksumsToSoftware, incomingChecksumsToTitleSummaries, nil
}

// getIncomingSoftwareChecksumsToExistingTitles loads the existing titles for the new incoming software.
// It returns a map of software checksums to existing software titles.
//
// To make best use of separate indexes, it runs two queries to get the existing titles from the DB:
//   - One query for software with bundle_identifier.
//   - One query for software without bundle_identifier.
//
// TODO(jacob) - consider index and appropriate query here for Windows software `upgrade_code`s, similar to
// bundle identifier, if needed for optimization
func (ds *Datastore) getIncomingSoftwareChecksumsToExistingTitles(
	ctx context.Context,
	newSoftwareChecksums map[string]struct{},
	incomingChecksumToSoftware map[string]fleet.Software,
) (map[string]fleet.SoftwareTitleSummary, map[string]fleet.Software, error) {
	var (
		incomingChecksumsToTitleSummaries = make(map[string]fleet.SoftwareTitleSummary, len(newSoftwareChecksums))
		argsWithoutBundleIdentifier       []any
		argsWithBundleIdentifier          []any
		uniqueTitleStrToChecksums         = make(map[string][]string)
		// A Windows program's title identity is its upgrade_code, not its name (names drift
		// between versions). Look programs up by unique_identifier (= upgrade_code) as well, so
		// a report whose name has drifted from the stored title still resolves to it instead of
		// being treated as new and issuing an INSERT IGNORE that can never win. A Microsoft Store
		// app's package family name comes first in unique_identifier, so it's looked up the same way.
		argsProgramKeys        []any
		upgradeCodeToChecksums = make(map[string][]string)
		appKeyToChecksums      = make(map[string][]string)
	)
	bundleIDsToIncomingNames := make(map[string]string)
	for checksum := range newSoftwareChecksums {
		sw := incomingChecksumToSoftware[checksum]
		if sw.BundleIdentifier != "" {
			bundleIDsToIncomingNames[sw.BundleIdentifier] = sw.Name
			argsWithBundleIdentifier = append(argsWithBundleIdentifier, sw.BundleIdentifier)
		} else {
			argsWithoutBundleIdentifier = append(argsWithoutBundleIdentifier, sw.Name, sw.Source, sw.ExtensionFor)
			// Windows programs also match by upgrade_code (their true identity). unique_identifier
			// resolves to upgrade_code for a program, so this lookup reuses idx_unique_sw_titles.
			// A package family name outranks the upgrade code, so such a row never maps through the
			// upgrade code, whatever order the lookup returns its titles in.
			appKey := programsAppKey(sw.Source, sw.ApplicationID)
			if appKey == "" && sw.Source == "programs" && sw.UpgradeCode != nil && *sw.UpgradeCode != "" {
				argsProgramKeys = append(argsProgramKeys, *sw.UpgradeCode, sw.Source, sw.ExtensionFor)
				upgradeCodeToChecksums[*sw.UpgradeCode] = append(upgradeCodeToChecksums[*sw.UpgradeCode], checksum)
			}
			if appKey != "" {
				argsProgramKeys = append(argsProgramKeys, *sw.ApplicationID, sw.Source, sw.ExtensionFor)
				appKeyToChecksums[appKey] = append(appKeyToChecksums[appKey], checksum)
			}
		}
		// Map software title identifier to software checksums so that we can map checksums to actual titles later.
		// Note: Multiple checksums can map to the same title (e.g., when names are truncated). This should not normally happen.
		titleStr := UniqueSoftwareTitleStr(
			BundleIdentifierOrName(sw.BundleIdentifier, sw.Name), sw.Source, sw.ExtensionFor,
		)
		existingChecksums := uniqueTitleStrToChecksums[titleStr]
		if len(existingChecksums) > 0 {
			// Log when multiple checksums map to the same title.
			existingChecksumsHex := make([]string, len(existingChecksums))
			for i, cs := range existingChecksums {
				existingChecksumsHex[i] = fmt.Sprintf("%x", cs)
			}
			ds.logger.DebugContext(
				ctx, "multiple checksums mapping to same title",
				"title_str", titleStr,
				"new_checksum", fmt.Sprintf("%x", checksum),
				"existing_checksums", fmt.Sprintf("%v", existingChecksumsHex),
				"software_name", sw.Name,
				"software_version", sw.Version,
			)
		}
		uniqueTitleStrToChecksums[titleStr] = append(uniqueTitleStrToChecksums[titleStr], checksum)
	}

	// Get titles for software without bundle_identifier.
	if len(argsWithoutBundleIdentifier) > 0 {
		// Build IN clause with composite values for better performance
		// Each triplet of args represents (name, source, extension_for)
		numItems := len(argsWithoutBundleIdentifier) / 3
		valuePlaceholders := make([]string, 0, numItems)
		for i := 0; i < numItems; i++ {
			valuePlaceholders = append(valuePlaceholders, "(?, ?, ?)")
		}

		stmt := fmt.Sprintf(
			"SELECT id, name, source, extension_for, upgrade_code, application_id FROM software_titles WHERE (name, source, extension_for) IN (%s)",
			strings.Join(valuePlaceholders, ", "),
		)
		var existingTitleSummariesForNewSoftwareWithoutBundleIdentifier []fleet.SoftwareTitleSummary
		if err := sqlx.SelectContext(
			ctx,
			ds.reader(ctx),
			&existingTitleSummariesForNewSoftwareWithoutBundleIdentifier,
			stmt,
			argsWithoutBundleIdentifier...,
		); err != nil {
			return nil, nil, ctxerr.Wrap(ctx, err, "get existing titles without bundle identifier")
		}
		for _, titleSummary := range existingTitleSummariesForNewSoftwareWithoutBundleIdentifier {
			checksums, ok := uniqueTitleStrToChecksums[UniqueSoftwareTitleStr(titleSummary.Name, titleSummary.Source, titleSummary.ExtensionFor)]
			if ok {
				// Map all checksums that correspond to this title
				titleAppKey := programsAppKey(titleSummary.Source, titleSummary.ApplicationID)
				for _, checksum := range checksums {
					sw := incomingChecksumToSoftware[checksum]
					// A title keyed by a package family name takes only rows with the same one. A row with
					// one takes a name-keyed title, but not one keyed by an upgrade code.
					if appKey := programsAppKey(sw.Source, sw.ApplicationID); appKey != titleAppKey &&
						(titleAppKey != "" || ptr.ValOrZero(titleSummary.UpgradeCode) != "") {
						continue
					}
					incomingChecksumsToTitleSummaries[checksum] = titleSummary
				}
			}
		}
	}

	// Get Windows-program titles by upgrade_code (their true identity). This resolves programs
	// whose reported name has drifted from the stored title's name but shares its upgrade_code;
	// otherwise they miss the name lookup above, are treated as new, and their INSERT IGNORE
	// collides on idx_unique_sw_titles forever (see #48875). Matching on unique_identifier reuses
	// idx_unique_sw_titles (there is no standalone index on the upgrade_code column).
	if len(argsProgramKeys) > 0 {
		numItems := len(argsProgramKeys) / 3
		valuePlaceholders := make([]string, 0, numItems)
		for range numItems {
			valuePlaceholders = append(valuePlaceholders, "(?, ?, ?)")
		}
		stmt := fmt.Sprintf(
			"SELECT id, name, source, extension_for, upgrade_code, application_id FROM software_titles WHERE (unique_identifier, source, extension_for) IN (%s)",
			strings.Join(valuePlaceholders, ", "),
		)
		var existingProgramTitlesByKey []fleet.SoftwareTitleSummary
		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &existingProgramTitlesByKey, stmt, argsProgramKeys...); err != nil {
			return nil, nil, ctxerr.Wrap(ctx, err, "get existing program titles by upgrade_code or package family name")
		}
		// (unique_identifier, source, extension_for) is unique (idx_unique_sw_titles), so this maps unambiguously.
		// It runs after the name mapping above and overwrites it, so an upgrade_code/unique_identifier match wins
		// on a tie (matching the post-insert recovery precedence).
		for _, titleSummary := range existingProgramTitlesByKey {
			// application_id comes before upgrade_code in unique_identifier, so a title with one was found by it.
			if appKey := programsAppKey(titleSummary.Source, titleSummary.ApplicationID); appKey != "" {
				for _, checksum := range appKeyToChecksums[appKey] {
					incomingChecksumsToTitleSummaries[checksum] = titleSummary
				}
				continue
			}
			if titleSummary.UpgradeCode == nil || *titleSummary.UpgradeCode == "" {
				continue
			}
			for _, checksum := range upgradeCodeToChecksums[*titleSummary.UpgradeCode] {
				incomingChecksumsToTitleSummaries[checksum] = titleSummary
			}
		}
	}

	// Get titles for software with bundle_identifier
	existingBundleIDsToUpdate := make(map[string]fleet.Software)
	if len(argsWithBundleIdentifier) > 0 {
		stmtBundleIdentifier := `SELECT id, name, source, extension_for, bundle_identifier FROM software_titles WHERE bundle_identifier IN (?)`
		stmtBundleIdentifier, argsWithBundleIdentifier, err := sqlx.In(stmtBundleIdentifier, argsWithBundleIdentifier)
		if err != nil {
			return nil, nil, ctxerr.Wrap(ctx, err, "build query to get existing titles with bundle_identifier")
		}
		var existingSoftwareTitleSummariesForNewSoftwareWithBundleIdentifier []fleet.SoftwareTitleSummary
		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &existingSoftwareTitleSummariesForNewSoftwareWithBundleIdentifier, stmtBundleIdentifier, argsWithBundleIdentifier...); err != nil {
			return nil, nil, ctxerr.Wrap(ctx, err, "get existing titles with bundle_identifier")
		}
		// Map software titles to software checksums.
		for _, title := range existingSoftwareTitleSummariesForNewSoftwareWithBundleIdentifier {
			uniqueStrWithoutName := UniqueSoftwareTitleStr(*title.BundleIdentifier, title.Source, title.ExtensionFor)
			checksums, withoutName := uniqueTitleStrToChecksums[uniqueStrWithoutName]

			if withoutName {
				// Map all checksums that correspond to this title
				for _, checksum := range checksums {
					incomingChecksumsToTitleSummaries[checksum] = title
				}
			}
		}
	}

	return incomingChecksumsToTitleSummaries, existingBundleIDsToUpdate, nil
}

// BundleIdentifierOrName returns the bundle identifier if it is not empty, otherwise name
func BundleIdentifierOrName(bundleIdentifier, name string) string {
	if bundleIdentifier != "" {
		return bundleIdentifier
	}
	return name
}

// normalizeForCollation strips Unicode characters that MySQL's utf8mb4_unicode_ci collation
// ignores during comparison. This includes format characters (category Cf) like RTL/LTR marks
// and zero-width characters, as well as control characters (category Cc). This ensures that
// Go's map lookups behave consistently with MySQL's collation-based matching.
func normalizeForCollation(s string) string {
	var result strings.Builder
	result.Grow(len(s))
	for _, r := range s {
		// Skip format characters (Cf) and control characters (Cc)
		// These have zero primary weight in Unicode collation and are ignored by MySQL
		if !unicode.Is(unicode.Cf, r) && !unicode.Is(unicode.Cc, r) {
			result.WriteRune(r)
		}
	}
	return result.String()
}

// UniqueSoftwareTitleStr creates a unique string representation of the software title.
// Returns lowercase and normalized to ensure matching that is consistent with MySQL's
// utf8mb4_unicode_ci collation, which is case-insensitive and ignores certain Unicode
// control/format characters.
func UniqueSoftwareTitleStr(values ...string) string {
	normalized := make([]string, len(values))
	for i, v := range values {
		normalized[i] = strings.ToLower(normalizeForCollation(v))
	}
	return strings.Join(normalized, fleet.SoftwareFieldSeparator)
}

// ownedSoftwareTitleCond is true for a software_titles row (aliased st) that an installer, App Store app, or in-house app
// references.
const ownedSoftwareTitleCond = `(EXISTS (SELECT 1 FROM software_installers si WHERE si.title_id = st.id)
	OR EXISTS (SELECT 1 FROM vpp_apps va WHERE va.title_id = st.id)
	OR EXISTS (SELECT 1 FROM in_house_apps iha WHERE iha.title_id = st.id))`

// programsAppKey returns the package family name that keys a Windows program's title, lowercased
// because MySQL's collation compares it case-insensitively. It's empty for other sources.
func programsAppKey(source string, applicationID *string) string {
	if source != "programs" {
		return ""
	}
	return strings.ToLower(ptr.ValOrZero(applicationID))
}

// delete host_software that is in current map, but not in incoming map.
// returns the deleted software on the host
func deleteUninstalledHostSoftwareDB(
	ctx context.Context,
	tx sqlx.ExecerContext,
	hostID uint,
	currentMap map[string]fleet.Software,
	incomingMap map[string]fleet.Software,
) ([]fleet.Software, error) {
	var deletesHostSoftwareIDs []uint
	var deletedSoftware []fleet.Software

	for currentKey, curSw := range currentMap {
		if _, ok := incomingMap[currentKey]; !ok {
			deletedSoftware = append(deletedSoftware, curSw)
			deletesHostSoftwareIDs = append(deletesHostSoftwareIDs, curSw.ID)
		}
	}
	if len(deletesHostSoftwareIDs) == 0 {
		return nil, nil
	}

	stmt := `DELETE FROM host_software WHERE host_id = ? AND software_id IN (?);`
	stmt, args, err := sqlx.In(stmt, hostID, deletesHostSoftwareIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build delete host software query")
	}
	if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "delete host software")
	}

	return deletedSoftware, nil
}

// longestCommonPrefix finds the longest common prefix among a slice of strings.
// Returns empty string if there's no common prefix.
func longestCommonPrefix(strs []string) string {
	if len(strs) == 0 {
		return ""
	}
	if len(strs) == 1 {
		return strs[0]
	}

	firstLen := len(strs[0])
	i := 0
	for {
		if i >= firstLen {
			return strs[0]
		}

		c := strs[0][i]
		for _, s := range strs[1:] {
			if i >= len(s) || s[i] != c {
				return strs[0][:i]
			}
		}
		i++
	}
}

// windowsFMAPrefix is one candidate program-name prefix, normalized for comparison,
// paired with the software title it resolves to.
//
// The prefix and the destination are deliberately separate. Matching considers every
// name an app may report under, but the destination is always the title the app's
// installer owns: a Windows FMA's title is never renamed when the catalog name
// changes, so resolving the destination from the catalog name could land software on a
// title no installer owns, leaving the uninstall action hidden and the reconcile pass
// unable to repair it.
type windowsFMAPrefix struct {
	prefix           string
	titleName        string
	titleID          uint
	titleUpgradeCode string
	msiInstaller     bool
	channelSibling   bool
	// versionSeries is the normalized catalog name when it pins the app to one major
	// version ("Azul Zulu JRE 25" for identifier "Azul Zulu JRE"), else empty.
	versionSeries string
}

// acceptsProgram reports whether a program with this name and upgrade code, having
// matched this prefix, may join the title by name. A program with an upgrade code
// normally joins through it instead (software_titles.unique_identifier resolves to
// upgrade_code ahead of name), so it is accepted only when nothing else can link it:
// a cached version of the app's installer is an MSI, whose program reports an upgrade
// code, and the title has none to join through because the FMA manifest carries none.
// Requiring an MSI keeps an unrelated MSI product that shares a prefix, such as an
// add-in named after an app that has never shipped an MSI, off its title. Requiring the
// prefix to be followed by nothing or a version keeps off an MSI product named after
// the app: "PowerShell 7-preview-x64" is PowerShell Preview, not PowerShell.
//
// Other versions of the product report the same name, so two more cases are excluded.
// An app with a release-channel sibling: "QGIS 3.44.15" is QGIS LTR, yet prefix-matches
// QGIS. And a program outside the major version the catalog pins: every Zulu JRE MSI
// reports "Azul Zulu JRE <major>.…", but only 25 belongs to Azul Zulu JRE 25.
func (p windowsFMAPrefix) acceptsProgram(name, upgradeCode string) bool {
	if upgradeCode == "" {
		return true
	}
	if p.titleUpgradeCode != "" || !p.msiInstaller || p.channelSibling {
		return false
	}
	normalized := normalizeSoftwareNameForMatch(name)
	if rest, ok := strings.CutPrefix(normalized, p.prefix); !ok || !startsWithVersionWord(rest) {
		return false
	}
	if p.versionSeries == "" {
		return true
	}
	rest, ok := strings.CutPrefix(normalized, p.versionSeries)
	// A digit here means another version, such as 250 for series 25.
	return ok && (rest == "" || rest[0] < '0' || rest[0] > '9')
}

// startsWithVersionWord reports whether s, what a program name has after its matched
// prefix, is empty or starts with a word of digits and dots, optionally led by "v":
// " 25.38.109 (25.0.5.0.3), 64-bit" or " v23.5.1040", but not " 7-preview-x64". A bare
// major must end the name or be followed by another version word, since one can lead a
// product's name: " 7 Preview" is PowerShell Preview.
func startsWithVersionWord(s string) bool {
	if s == "" {
		return true
	}
	word, rest, _ := strings.Cut(strings.TrimPrefix(s, " "), " ")
	if !isVersionWord(word) {
		return false
	}
	if strings.Contains(word, ".") || rest == "" {
		return true
	}
	next, _, _ := strings.Cut(rest, " ")
	return isVersionWord(next)
}

func isVersionWord(word string) bool {
	word = strings.TrimPrefix(word, "v")
	return word != "" && word[0] >= '0' && word[0] <= '9' && strings.Trim(word, "0123456789.") == ""
}

// windowsFMAPrefixes flattens Windows FMAs into their candidate prefixes. Computed
// once per ingestion batch so the per-software-row match stays allocation-free.
func windowsFMAPrefixes(fmas []fleet.MaintainedApp) []windowsFMAPrefix {
	prefixes := make([]windowsFMAPrefix, 0, len(fmas)*3)
	for _, f := range fmas {
		if f.TitleID == nil {
			continue
		}
		var versionSeries string
		if major, ok := strings.CutPrefix(f.Name, f.UniqueIdentifier+" "); ok && major != "" && strings.Trim(major, "0123456789") == "" {
			versionSeries = normalizeSoftwareNameForMatch(f.Name)
		}
		for _, p := range f.WinMatchPrefixes() {
			prefixes = append(prefixes, windowsFMAPrefix{
				prefix:           normalizeSoftwareNameForMatch(p),
				titleName:        f.TitleName,
				titleID:          *f.TitleID,
				titleUpgradeCode: f.TitleUpgradeCode,
				msiInstaller:     f.HasMSIInstaller,
				channelSibling:   f.HasChannelSibling,
				versionSeries:    versionSeries,
			})
		}
	}
	return prefixes
}

// normalizeSoftwareNameForMatch lowercases and strips the Unicode format and control
// characters that MySQL's utf8mb4_unicode_ci collation ignores, so a Go-side name
// comparison agrees with the collation the software_titles unique index uses.
func normalizeSoftwareNameForMatch(s string) string {
	return strings.ToLower(normalizeForCollation(s))
}

// matchWindowsFMATitle returns the software title a reported Windows program name
// belongs to, or false when it matches no Fleet-maintained app.
//
// A candidate matches when the reported name equals it or begins with
// "<candidate> " — the trailing space is what keeps "Zoombie 5.0" away from the
// "Zoom" FMA. The longest matching candidate wins so a more specific app is
// preferred, and a tie between candidates resolving to different titles is treated as
// no match: there is no principled winner, and merging into the wrong app is worse
// than leaving the title alone. This mirrors the rule the darwin reconcile passes
// apply to a bundle identifier shared by more than one FMA.
func matchWindowsFMATitle(name string, prefixes []windowsFMAPrefix) (windowsFMAPrefix, bool) {
	normalized := normalizeSoftwareNameForMatch(name)

	var best windowsFMAPrefix
	var bestLen int
	ambiguous := false
	for _, p := range prefixes {
		if len(p.prefix) < bestLen {
			continue
		}
		if normalized != p.prefix && !strings.HasPrefix(normalized, p.prefix+" ") {
			continue
		}
		switch {
		case len(p.prefix) > bestLen:
			best, bestLen, ambiguous = p, len(p.prefix), false
		case p.titleID != best.titleID:
			ambiguous = true
		}
	}

	if ambiguous || bestLen == 0 {
		return windowsFMAPrefix{}, false
	}
	return best, true
}

// preInsertSoftwareInventory pre-inserts software and software_titles outside the main transaction
// to reduce lock contention. These operations are idempotent due to INSERT IGNORE.
func (ds *Datastore) preInsertSoftwareInventory(
	ctx context.Context,
	existingSoftwareSummaries []softwareSummary,
	incomingSoftwareByChecksum map[string]fleet.Software,
	incomingChecksumsToExistingTitleSummaries map[string]fleet.SoftwareTitleSummary,
) error {
	type titleKey struct {
		name         string
		source       string
		extensionFor string
		bundleID     string
		isKernel     bool
		appKey       string
	}

	// Collect all software that needs to be inserted
	needsInsert := make(map[string]fleet.Software)
	bundleGroups := make(map[titleKey][]string)
	keys := make([]string, 0, len(incomingSoftwareByChecksum))

	existingSet := make(map[string]struct{}, len(existingSoftwareSummaries))
	for _, es := range existingSoftwareSummaries {
		existingSet[es.Checksum] = struct{}{}
	}

	for checksum, sw := range incomingSoftwareByChecksum {
		if _, ok := existingSet[checksum]; !ok {
			needsInsert[checksum] = sw
			keys = append(keys, checksum)

			if sw.BundleIdentifier != "" {
				key := titleKey{
					bundleID:     sw.BundleIdentifier,
					source:       sw.Source,
					extensionFor: sw.ExtensionFor,
				}
				bundleGroups[key] = append(bundleGroups[key], sw.Name)
			}
		}
	}

	if len(needsInsert) == 0 {
		return nil
	}

	// A row with a package family name that matched a name-keyed title re-keys it, so a Store
	// add under another name finds it. A title takes one family, so other rows that matched it
	// by name get their own titles. Titles an installer, Store app, or in-house app owns keep
	// matching by name, so their other rows stay on them.
	rekeyFamilies := make(map[uint]string)
	for _, checksum := range keys {
		sw, title := needsInsert[checksum], incomingChecksumsToExistingTitleSummaries[checksum]
		if _, ok := rekeyFamilies[title.ID]; !ok && title.ID != 0 && title.ApplicationID == nil &&
			ptr.ValOrZero(title.UpgradeCode) == "" && programsAppKey(sw.Source, sw.ApplicationID) != "" {
			rekeyFamilies[title.ID] = *sw.ApplicationID
		}
	}
	if len(rekeyFamilies) > 0 {
		stmt, args, err := sqlx.In(`SELECT st.id FROM software_titles st WHERE st.id IN (?) AND `+ownedSoftwareTitleCond,
			slices.Collect(maps.Keys(rekeyFamilies)))
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build owned software titles query")
		}
		var owned []uint
		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &owned, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "select owned software titles")
		}
		for _, id := range owned {
			delete(rekeyFamilies, id)
		}
	}
	for _, checksum := range keys {
		sw := needsInsert[checksum]
		if family, ok := rekeyFamilies[incomingChecksumsToExistingTitleSummaries[checksum].ID]; ok &&
			strings.ToLower(family) != programsAppKey(sw.Source, sw.ApplicationID) {
			delete(incomingChecksumsToExistingTitleSummaries, checksum)
		}
	}

	bestTitleNames := make(map[titleKey]string)
	for key, names := range bundleGroups {
		if len(names) > 1 {
			// Pick the best represenative name for the group of names
			commonPrefix := longestCommonPrefix(names)
			commonPrefix = trailingNonWordChars.ReplaceAllString(commonPrefix, "")
			if len(commonPrefix) > 0 {
				bestTitleNames[key] = commonPrefix
			} else {
				// Fall back to shortest name
				shortest := names[0]
				for _, name := range names[1:] {
					if len(name) < len(shortest) {
						shortest = name
					}
				}
				bestTitleNames[key] = shortest
			}
		} else if len(names) == 1 {
			// Single title or no bundle_identifier
			bestTitleNames[key] = names[0]
		}
	}

	// Fetch FMA canonical names to override osquery-reported names for macOS apps.
	// This ensures software titles use consistent names (e.g., "Microsoft Visual Studio Code"
	// instead of "Code" which is what osquery reports for VS Code).
	// Note: This call is made from the base datastore so it bypasses the cached_mysql layer.
	// The query is simple (SELECT from the small fleet_maintained_apps table) so this is acceptable.
	// The cached_mysql layer still caches this method for other callers (e.g., API endpoints).
	fmaNames, fmaErr := ds.GetFMANamesByIdentifier(ctx)
	if fmaErr != nil {
		// Log but don't fail - we can still use osquery-reported names.
		// A nil map is safe here since Go's map access on nil returns the zero value.
		if ds.logger != nil {
			ds.logger.WarnContext(ctx, "failed to get FMA names by identifier", "err", fmaErr)
		}
		fmaNames = nil
	}

	// Windows has no bundle identifier, so a name-prefix match is the join key that
	// collapses versioned program names onto the canonical FMA title. Read through a
	// short-lived cache: this runs on every host software update that reports something
	// new, which a fleet-wide rollout makes simultaneous across hosts.
	winFMANames, winFMAErr := ds.getWindowsFMAMatchesCached(ctx)
	if winFMAErr != nil {
		if ds.logger != nil {
			ds.logger.WarnContext(ctx, "failed to get Windows FMA matches", "err", winFMAErr)
		}
		winFMANames = nil
	}
	winFMAPrefixes := windowsFMAPrefixes(winFMANames)

	// Process in smaller batches to reduce lock time
	err := common_mysql.BatchProcessSimple(keys, softwareInventoryInsertBatchSize, func(batchKeys []string) error {
		batchSoftware := make(map[string]fleet.Software, len(batchKeys))
		for _, key := range batchKeys {
			batchSoftware[key] = needsInsert[key]
		}

		// Compute which software titles need to be created.
		// This is done outside the transaction because the computation is pure (no DB access).
		newTitlesNeeded := make(map[string]fleet.SoftwareTitle)
		// The FMA title each renamed program belongs on. The name lookup below also
		// returns any other title with that name, which can only differ from it by
		// upgrade code.
		fmaTitleMatches := make(map[string]windowsFMAPrefix)
		for checksum, sw := range batchSoftware {
			if _, ok := incomingChecksumsToExistingTitleSummaries[checksum]; !ok {
				// there is not an existing software title corresponding to this incoming software version
				newTitleName := sw.Name
				newTitleUpgradeCode := sw.UpgradeCode
				if sw.BundleIdentifier != "" {
					// First check if there's an FMA with this bundle identifier - use its canonical name
					if fmaName, ok := fmaNames[sw.BundleIdentifier]; ok {
						newTitleName = fmaName
					} else {
						// Fall back to computed best name from osquery reports
						key := titleKey{
							bundleID:     sw.BundleIdentifier,
							source:       sw.Source,
							extensionFor: sw.ExtensionFor,
						}
						if computedName, exists := bestTitleNames[key]; exists {
							newTitleName = computedName
						}
					}
				} else if sw.Source == "programs" && sw.ExtensionFor == "" {
					// Use the canonical FMA name so versioned program names collapse
					// onto the single title the FMA installer owns. The title's own upgrade
					// code is carried so the insert collides with that title on
					// unique_identifier rather than creating a second one under the same
					// name; the software row keeps the code it reported.
					if match, ok := matchWindowsFMATitle(sw.Name, winFMAPrefixes); ok && match.acceptsProgram(sw.Name, ptr.ValOrZero(sw.UpgradeCode)) {
						newTitleName = match.titleName
						newTitleUpgradeCode = new(match.titleUpgradeCode)
						fmaTitleMatches[checksum] = match
					}
				}

				newTitle := fleet.SoftwareTitle{
					Name:         newTitleName,
					Source:       sw.Source,
					ExtensionFor: sw.ExtensionFor,
					IsKernel:     sw.IsKernel,
				}
				if sw.BundleIdentifier != "" {
					newTitle.BundleIdentifier = new(sw.BundleIdentifier)
				}
				if sw.ApplicationID != nil && *sw.ApplicationID != "" {
					newTitle.ApplicationID = sw.ApplicationID
				}
				if newTitleUpgradeCode != nil {
					// intentionally write both empty and non-empty strings as upgrade codes
					newTitle.UpgradeCode = newTitleUpgradeCode
				}
				newTitlesNeeded[checksum] = newTitle
			}
		}

		// Each batch in its own transaction
		return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
			// Every batch runs every re-key before inserting titles, so a row split off a title gets its
			// own title whichever batch holds it. Repeats are no-ops. IGNORE leaves the row on the
			// name-keyed title if another host already created the family's keyed title.
			for titleID, family := range rekeyFamilies {
				res, err := tx.ExecContext(ctx, `UPDATE IGNORE software_titles st SET st.application_id = ?
					WHERE st.id = ? AND st.application_id IS NULL AND st.bundle_identifier IS NULL AND COALESCE(st.upgrade_code, '') = ''
						AND NOT (`+ownedSoftwareTitleCond+`)`,
					family, titleID)
				if err != nil {
					return ctxerr.Wrap(ctx, err, "re-key software title by package family name")
				}
				if n, _ := res.RowsAffected(); n == 0 {
					continue
				}
				// Rows without a package family name may be another program with the same name, and an unchanged
				// re-ingest never revisits them, so they move to a name-keyed title now.
				if _, err := tx.ExecContext(ctx, `INSERT IGNORE INTO software_titles (name, source, extension_for, is_kernel, upgrade_code)
					SELECT st.name, st.source, st.extension_for, st.is_kernel, st.upgrade_code FROM software_titles st
					WHERE st.id = ? AND EXISTS (SELECT 1 FROM software s WHERE s.title_id = st.id AND COALESCE(s.application_id, '') = '')`,
					titleID); err != nil {
					return ctxerr.Wrap(ctx, err, "insert name-keyed software title for re-keyed title")
				}
				if _, err := tx.ExecContext(ctx, `UPDATE software s
					JOIN software_titles st ON st.id = ?
					JOIN software_titles nt ON nt.unique_identifier = st.name AND nt.source = st.source AND nt.extension_for = st.extension_for
					SET s.title_id = nt.id
					WHERE s.title_id = st.id AND COALESCE(s.application_id, '') = ''`, titleID); err != nil {
					return ctxerr.Wrap(ctx, err, "move software without package family name off re-keyed title")
				}
			}

			// Map to store title IDs for all titles (both existing and new)
			titleIDsByChecksum := make(map[string]uint, len(incomingChecksumsToExistingTitleSummaries))

			// First, add existing titles to the map
			for checksum, titleSummary := range incomingChecksumsToExistingTitleSummaries {
				titleIDsByChecksum[checksum] = titleSummary.ID
			}
			if len(newTitlesNeeded) > 0 {
				uniqueTitles := make(map[titleKey]fleet.SoftwareTitle)
				for _, title := range newTitlesNeeded {
					bundleID := ""
					if title.BundleIdentifier != nil {
						bundleID = *title.BundleIdentifier
					}
					key := titleKey{
						// adjust for matching MySQL collation
						name:         strings.ToLower(normalizeForCollation(title.Name)),
						source:       title.Source,
						extensionFor: title.ExtensionFor,
						bundleID:     bundleID,
						isKernel:     title.IsKernel,
						appKey:       programsAppKey(title.Source, title.ApplicationID),
					}
					if _, exists := uniqueTitles[key]; !exists {
						uniqueTitles[key] = title
					}
				}

				// Insert software titles
				const numberOfArgsPerSoftwareTitles = 7
				titlesValues := strings.TrimSuffix(strings.Repeat("(?,?,?,?,?,?,?),", len(uniqueTitles)), ",")
				titlesStmt := fmt.Sprintf("INSERT IGNORE INTO software_titles (name, source, extension_for, bundle_identifier, is_kernel, application_id, upgrade_code) VALUES %s", titlesValues)
				titlesArgs := make([]any, 0, len(uniqueTitles)*numberOfArgsPerSoftwareTitles)
				for _, title := range uniqueTitles {
					titlesArgs = append(titlesArgs, title.Name, title.Source, title.ExtensionFor, title.BundleIdentifier, title.IsKernel, title.ApplicationID, title.UpgradeCode)
				}

				if _, err := tx.ExecContext(ctx, titlesStmt, titlesArgs...); err != nil {
					return ctxerr.Wrap(ctx, err, "pre-insert software_titles")
				}

				// Retrieve the IDs for the titles we just inserted (or that already existed).
				// The branches are UNIONed, not ORed: a single OR across these columns causes a regression to a full table scan.
				var (
					bundleArgs     []any // (bundle_identifier, source, extension_for)
					nameArgs       []any // (name, source, extension_for)
					programKeyArgs []any // unique_identifier, which resolves to the package family name or upgrade_code for Windows programs
				)
				for tk := range uniqueTitles {
					title := uniqueTitles[tk]
					bundleID := ""
					if title.BundleIdentifier != nil {
						bundleID = *title.BundleIdentifier
					}

					if bundleID != "" {
						bundleArgs = append(bundleArgs, bundleID, title.Source, title.ExtensionFor)
					} else {
						nameArgs = append(nameArgs, title.Name, title.Source, title.ExtensionFor)
					}

					// Collect non-empty upgrade_codes and package family names for Windows programs
					if title.UpgradeCode != nil && *title.UpgradeCode != "" && title.Source == "programs" {
						programKeyArgs = append(programKeyArgs, *title.UpgradeCode)
					}
					if tk.appKey != "" {
						programKeyArgs = append(programKeyArgs, *title.ApplicationID)
					}
				}

				const titleSelect = `SELECT id, name, source, extension_for, bundle_identifier, upgrade_code, application_id ` +
					`FROM software_titles`
				branches := make([]string, 0, 3)
				queryArgs := make([]any, 0, len(bundleArgs)+len(nameArgs)+len(programKeyArgs))
				if len(bundleArgs) > 0 {
					branches = append(branches, titleSelect+fmt.Sprintf(` WHERE (bundle_identifier, source, extension_for) IN (%s)`,
						strings.TrimSuffix(strings.Repeat("(?,?,?),", len(bundleArgs)/3), ",")))
					queryArgs = append(queryArgs, bundleArgs...)
				}
				if len(nameArgs) > 0 {
					branches = append(branches,
						titleSelect+fmt.Sprintf(` WHERE bundle_identifier IS NULL AND (name, source, extension_for) IN (%s)`,
							strings.TrimSuffix(strings.Repeat("(?,?,?),", len(nameArgs)/3), ",")))
					queryArgs = append(queryArgs, nameArgs...)
				}
				if len(programKeyArgs) > 0 {
					branches = append(branches, titleSelect+fmt.Sprintf(` WHERE source = 'programs' AND unique_identifier IN (%s)`,
						strings.TrimSuffix(strings.Repeat("?,", len(programKeyArgs)), ",")))
					queryArgs = append(queryArgs, programKeyArgs...)
				}

				var retrievedTitleSummaries []fleet.SoftwareTitleSummary
				if len(branches) > 0 {
					if err := sqlx.SelectContext(ctx, tx, &retrievedTitleSummaries,
						strings.Join(branches, " UNION "), queryArgs...); err != nil {
						return ctxerr.Wrap(ctx, err, "select software titles")
					}
				}

				// Map the titles back to their checksums
				for _, titleSummary := range retrievedTitleSummaries {
					var bundleID string
					if titleSummary.BundleIdentifier != nil {
						bundleID = *titleSummary.BundleIdentifier
					}
					var titleSummaryUpgradeCode string
					if titleSummary.UpgradeCode != nil {
						titleSummaryUpgradeCode = *titleSummary.UpgradeCode
					}
					for checksum, title := range newTitlesNeeded {
						if match, ok := fmaTitleMatches[checksum]; ok && titleSummaryUpgradeCode != match.titleUpgradeCode {
							continue
						}
						var titleBundleID string
						if title.BundleIdentifier != nil {
							titleBundleID = *title.BundleIdentifier
						}
						var titleUpgradeCode string
						if title.UpgradeCode != nil {
							titleUpgradeCode = *title.UpgradeCode
						}
						// For apps with bundle_identifier, match by bundle_identifier (since we may have picked a different name)
						// For Windows programs with upgrade_code, match by upgrade_code (names may differ between versions)
						// For others, match by name (case-insensitive to match MySQL collation)
						// We normalize names by trimming whitespace and stripping Unicode format/control characters
						// to match MySQL's utf8mb4_unicode_ci collation behavior.
						nameMatches := strings.EqualFold(normalizeForCollation(strings.TrimSpace(titleSummary.Name)), normalizeForCollation(strings.TrimSpace(title.Name)))
						if bundleID != "" && titleBundleID != "" {
							// Both have bundle_identifier - match by bundle_identifier instead of name
							nameMatches = true
						}
						if titleUpgradeCode != "" && titleSummaryUpgradeCode != "" && titleUpgradeCode == titleSummaryUpgradeCode {
							// Both have non-empty upgrade_code and they match: consider it a match
							// This handles the case where different versions of Windows software have
							// different names (e.g., "7-Zip 24.08 (x64)" vs "7-Zip 24.09 (x64 edition)") but share the same upgrade_code
							nameMatches = true
						}
						// A package family name is the title's identity. The INSERT IGNORE above guarantees a title
						// under it, so a row with one maps by it alone, and a row without one never takes a keyed title.
						neededAppKey, titleAppKey := programsAppKey(title.Source, title.ApplicationID), programsAppKey(titleSummary.Source, titleSummary.ApplicationID)
						if neededAppKey != "" || titleAppKey != "" {
							nameMatches = neededAppKey == titleAppKey
						}
						// Use case-insensitive comparison for bundle_identifier to match MySQL's collation and Apple's specification
						// that bundle IDs are case-insensitive (https://developer.apple.com/help/glossary/bundle-id/)
						if nameMatches && titleSummary.Source == title.Source && titleSummary.ExtensionFor == title.ExtensionFor && strings.EqualFold(bundleID,
							titleBundleID) {
							titleIDsByChecksum[checksum] = titleSummary.ID
							// Don't break here - multiple checksums can map to the same title
							// (e.g., when software has same truncated name but different versions (very rare))
						}
					}
				}

				// The upgrade code a renamed program carried comes from the cached match. If
				// the FMA title's code has changed since, the insert made a separate row under
				// the old code, and the reconcile pass won't merge one that has a code. So a
				// renamed program maps to the FMA title itself whenever the lookup returned it.
				if len(fmaTitleMatches) > 0 {
					retrievedIDs := make(map[uint]struct{}, len(retrievedTitleSummaries))
					for _, titleSummary := range retrievedTitleSummaries {
						retrievedIDs[titleSummary.ID] = struct{}{}
					}
					for checksum, match := range fmaTitleMatches {
						if _, ok := retrievedIDs[match.titleID]; ok {
							titleIDsByChecksum[checksum] = match.titleID
						}
					}
				}

				// For Android apps, also try matching by application_id since VPP apps use it
				// and MDM inventory may report different names than the Play Store.
				var unmatchedAppIDs []string
				unmatchedByAppID := make(map[string][]string)
				for checksum, title := range newTitlesNeeded {
					if _, ok := titleIDsByChecksum[checksum]; ok {
						continue
					}
					if title.ApplicationID != nil && *title.ApplicationID != "" && title.Source == "android_apps" {
						appID := *title.ApplicationID
						unmatchedAppIDs = append(unmatchedAppIDs, appID)
						unmatchedByAppID[appID] = append(unmatchedByAppID[appID], checksum)
					}
				}

				if len(unmatchedAppIDs) > 0 {
					appIDPlaceholders := strings.TrimSuffix(strings.Repeat("?,", len(unmatchedAppIDs)), ",")
					appIDStmt := fmt.Sprintf(`SELECT id, name, source, extension_for, bundle_identifier, application_id
						FROM software_titles
						WHERE application_id IN (%s) AND source = 'android_apps'`, appIDPlaceholders)

					appIDArgs := make([]any, len(unmatchedAppIDs))
					for i, appID := range unmatchedAppIDs {
						appIDArgs[i] = appID
					}

					var appIDTitleSummaries []fleet.SoftwareTitleSummary
					if err := sqlx.SelectContext(ctx, tx, &appIDTitleSummaries, appIDStmt, appIDArgs...); err != nil {
						return ctxerr.Wrap(ctx, err, "select software titles by application_id")
					}

					for _, titleSummary := range appIDTitleSummaries {
						if titleSummary.ApplicationID == nil {
							continue
						}
						checksums, ok := unmatchedByAppID[*titleSummary.ApplicationID]
						if !ok {
							continue
						}
						for _, checksum := range checksums {
							title := newTitlesNeeded[checksum]
							if titleSummary.Source == title.Source {
								titleIDsByChecksum[checksum] = titleSummary.ID
							}
						}
					}
				}

			}

			// Insert software entries
			const numberOfArgsPerSoftware = 14
			values := strings.TrimSuffix(
				strings.Repeat("(?,?,?,?,?,?,?,?,?,?,?,?,?,?),", len(batchKeys)), ",",
			)
			stmt := fmt.Sprintf(
				`INSERT IGNORE INTO software (
					name,
					version,
					source,
					`+"`release`"+`,
					vendor,
					arch,
					bundle_identifier,
					extension_id,
					extension_for,
					title_id,
					checksum,
					application_id,
					upgrade_code,
					ai_tool
				) VALUES %s`,
				values,
			)

			args := make([]any, 0, len(batchKeys)*numberOfArgsPerSoftware)
			var missingSoftwareTitles []string
			for _, checksum := range batchKeys {
				sw := batchSoftware[checksum]
				var titleID *uint
				// Get the title ID from our combined map
				if id, ok := titleIDsByChecksum[checksum]; ok {
					titleID = &id
				} else {
					// Track software missing title IDs for debugging
					missingSoftwareTitles = append(missingSoftwareTitles,
						fmt.Sprintf("%s %s %s", sw.Name, sw.Version, sw.Source))
				}

				// Use FMA canonical name if available, otherwise use osquery-reported name.
				// This ensures software.name matches software_titles.name for consistency.
				//
				// IMPORTANT: The checksum is intentionally computed from osquery data
				// (including the osquery-reported name, NOT the FMA name) for these reasons:
				//
				// 1. The checksum is used for deduplication via unique index. It serves as
				//    an internal identifier, not a content integrity hash. The stored name
				//    can differ from the name used in checksum computation.
				//
				// 2. Checksums are computed before FMA lookup, using raw osquery data.
				//    If we regenerated checksums with FMA names:
				//    - A cache miss or FMA sync delay could cause the same software to
				//      generate different checksums, creating duplicate entries.
				//    - Migration would require recomputing checksums for millions of rows.
				//
				// 3. The checksum is never recomputed from stored data - it's only computed
				//    from incoming osquery data during ingestion and used for lookup.
				softwareName := sw.Name
				if sw.BundleIdentifier != "" {
					if fmaName, ok := fmaNames[sw.BundleIdentifier]; ok {
						softwareName = fmaName
					}
				}

				args = append(
					args, softwareName, sw.Version, sw.Source, sw.Release, sw.Vendor, sw.Arch,
					sw.BundleIdentifier, sw.ExtensionID, sw.ExtensionFor, titleID, checksum, sw.ApplicationID, sw.UpgradeCode,
					ptr.ValOrZero(sw.AITool),
				)
			}

			// Log an error if we have software without title IDs
			// This shouldn't happen in normal operation. And this code is here to catch bugs.
			if len(missingSoftwareTitles) > 0 && ds.logger != nil {
				exampleCount := min(len(missingSoftwareTitles), 3)
				ds.logger.ErrorContext(
					ctx, "inserting software without title_id",
					"count", len(missingSoftwareTitles),
					"examples", strings.Join(missingSoftwareTitles[:exampleCount], "; "),
				)
			}

			if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "pre-insert software")
			}

			return insertSoftwareMetadataDB(ctx, tx, batchSoftware)
		})
	})

	return err
}

// insertSoftwareMetadataDB stores the metadata of software rows in the same transaction that
// creates them. The metadata is part of the row's checksum, so a row that already existed has
// the same metadata and the insert is a no-op.
func insertSoftwareMetadataDB(ctx context.Context, tx sqlx.ExtContext, softwareByChecksum map[string]fleet.Software) error {
	var checksums []string
	for checksum, sw := range softwareByChecksum {
		if ptr.ValOrZero(sw.Epoch) > 0 {
			checksums = append(checksums, checksum)
		}
	}
	if len(checksums) == 0 {
		return nil
	}

	stmt, args, err := sqlx.In(`SELECT id, checksum FROM software WHERE checksum IN (?)`, checksums)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "build select software ids for metadata query")
	}
	type softwareIDChecksum struct {
		ID       uint   `db:"id"`
		Checksum string `db:"checksum"`
	}
	var rows []softwareIDChecksum
	if err := sqlx.SelectContext(ctx, tx, &rows, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "select software ids for metadata")
	}
	if len(rows) == 0 {
		return nil
	}

	values := strings.TrimSuffix(strings.Repeat("(?,?),", len(rows)), ",")
	args = make([]any, 0, len(rows)*2)
	for _, row := range rows {
		args = append(args, row.ID, softwareByChecksum[row.Checksum].Epoch)
	}
	stmt = fmt.Sprintf(`INSERT IGNORE INTO software_metadata (software_id, epoch) VALUES %s`, values)
	if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "insert software metadata")
	}
	return nil
}

// correctStoredEpochsDB makes the stored epoch of the rows the host was unlinked from and linked
// back to in the same report match the reported one. A report links to a row by checksum and the
// checksum includes the epoch, so the reported epoch is the row's own. The two only differ when a
// server from before the epoch was part of the checksum wrote the stored one, and hosts would
// otherwise relink to that row on every report.
func correctStoredEpochsDB(ctx context.Context, tx sqlx.ExtContext, deleted, inserted []fleet.Software) error {
	if len(deleted) == 0 || len(inserted) == 0 {
		return nil
	}
	storedEpochs := make(map[uint]uint32, len(deleted))
	for _, sw := range deleted {
		storedEpochs[sw.ID] = ptr.ValOrZero(sw.Epoch)
	}

	var toClear []uint
	var toSet []any
	for _, sw := range inserted {
		stored, relinked := storedEpochs[sw.ID]
		reported := ptr.ValOrZero(sw.Epoch)
		switch {
		case !relinked || stored == reported:
		case reported == 0:
			toClear = append(toClear, sw.ID)
		default:
			toSet = append(toSet, sw.ID, reported)
		}
	}

	if len(toClear) > 0 {
		stmt, args, err := sqlx.In(`DELETE FROM software_metadata WHERE software_id IN (?)`, toClear)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build clear stored epochs query")
		}
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "clear stored epochs")
		}
	}
	if len(toSet) > 0 {
		values := strings.TrimSuffix(strings.Repeat("(?,?),", len(toSet)/2), ",")
		stmt := fmt.Sprintf(
			`INSERT INTO software_metadata (software_id, epoch) VALUES %s ON DUPLICATE KEY UPDATE epoch = VALUES(epoch)`, values)
		if _, err := tx.ExecContext(ctx, stmt, toSet...); err != nil {
			return ctxerr.Wrap(ctx, err, "correct stored epochs")
		}
	}
	return nil
}

// linkSoftwareToHost links pre-inserted software to a host.
// This assumes software inventory entries already exist.
func (ds *Datastore) linkSoftwareToHost(
	ctx context.Context,
	tx sqlx.ExtContext,
	hostID uint,
	softwareChecksums map[string]fleet.Software,
) ([]fleet.Software, error) {
	var insertsHostSoftware []interface{}
	var insertedSoftware []fleet.Software

	// Build map of all checksums we need to link
	allChecksums := make([]string, 0, len(softwareChecksums))
	for checksum := range softwareChecksums {
		allChecksums = append(allChecksums, checksum)
	}

	// Get all software IDs (they should exist from pre-insertion).
	// This ensures that we're not creating orphaned references (where software was deleted between pre-insertion and now).
	// This DB call could be removed to squeeze our a little more performance at the risk of orphaned references.
	allSoftwareSummaries, err := getExistingSoftwareSummariesByChecksums(ctx, tx, allChecksums)
	if err != nil {
		return nil, err
	}

	// Build ID map
	softwareSummaryByChecksum := make(map[string]softwareSummary)
	for _, s := range allSoftwareSummaries {
		softwareSummaryByChecksum[s.Checksum] = s
	}

	// Link software to host
	for checksum, sw := range softwareChecksums {
		if existing, ok := softwareSummaryByChecksum[checksum]; ok {
			sw.ID = existing.ID
			insertsHostSoftware = append(insertsHostSoftware, hostID, sw.ID, sw.LastOpenedAt)
			insertedSoftware = append(insertedSoftware, sw)
		} else {
			// Log missing software but continue
			ds.logger.WarnContext(
				ctx, "software not found after pre-insertion",
				"checksum", fmt.Sprintf("%x", checksum),
				"name", sw.Name,
				"version", sw.Version,
			)
		}
	}

	// Insert host_software links
	// INSERT IGNORE handles duplicate key errors for idempotency.
	if len(insertsHostSoftware) > 0 {
		values := strings.TrimSuffix(strings.Repeat("(?,?,?),", len(insertsHostSoftware)/3), ",")
		stmt := fmt.Sprintf(`INSERT IGNORE INTO host_software (host_id, software_id, last_opened_at) VALUES %s`, values)
		if _, err := tx.ExecContext(ctx, stmt, insertsHostSoftware...); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "insert host software")
		}
	}

	return insertedSoftware, nil
}

func (ds *Datastore) reconcileExistingTitleEmptyWindowsUpgradeCodes(
	ctx context.Context,
	incomingSoftwareByChecksum map[string]fleet.Software,
	incomingChecksumsToExistingTitleSummaries map[string]fleet.SoftwareTitleSummary,
) error {
	// Step 1: Collect all non-empty upgrade_codes from incoming software that might need updating
	// (i.e., where the matched title has empty or NULL upgrade_code)
	upgradeCodesToCheck := make(map[string]struct{})
	for swChecksum, sw := range incomingSoftwareByChecksum {
		if sw.UpgradeCode == nil || *sw.UpgradeCode == "" {
			continue
		}
		existingTitleSummary, ok := incomingChecksumsToExistingTitleSummaries[swChecksum]
		if !ok {
			continue
		}
		if existingTitleSummary.UpgradeCode == nil || *existingTitleSummary.UpgradeCode == "" {
			upgradeCodesToCheck[*sw.UpgradeCode] = struct{}{}
		}
	}

	if len(upgradeCodesToCheck) == 0 {
		return nil
	}

	// Step 2: Query for existing titles that already have these upgrade_codes
	// This allows us to detect conflicts and redirect mappings instead of failing with duplicate entry error
	titlesWithUpgradeCodes := make(map[string]fleet.SoftwareTitleSummary)
	upgradeCodes := make([]string, 0, len(upgradeCodesToCheck))
	for uc := range upgradeCodesToCheck {
		upgradeCodes = append(upgradeCodes, uc)
	}

	stmt, args, err := sqlx.In(`
		SELECT id, name, source, upgrade_code
		FROM software_titles
		WHERE upgrade_code IN (?) AND source = 'programs'
	`, upgradeCodes)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "build select titles with upgrade_codes query")
	}

	var existingTitles []fleet.SoftwareTitleSummary
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &existingTitles, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "get existing titles with upgrade_codes")
	}

	for _, t := range existingTitles {
		if t.UpgradeCode != nil {
			titlesWithUpgradeCodes[*t.UpgradeCode] = t
		}
	}

	existingTitlesToUpgradeCodePtrsToWrite := make(map[uint]oldAndNewUpgradeCodePtrs)

	for swChecksum, sw := range incomingSoftwareByChecksum {
		if sw.UpgradeCode == nil || *sw.UpgradeCode == "" {
			continue
		}

		existingTitleSummary, ok := incomingChecksumsToExistingTitleSummaries[swChecksum]
		if !ok {
			// a new title will be inserted in the next step with the fresh upgrade code, if any, from the incoming software
			continue
		}

		switch {
		case existingTitleSummary.UpgradeCode == nil || *existingTitleSummary.UpgradeCode == "":
			// Check for conflict: does another title already have this upgrade_code?
			if conflictingTitle, hasConflict := titlesWithUpgradeCodes[*sw.UpgradeCode]; hasConflict && conflictingTitle.ID != existingTitleSummary.ID {
				// Redirect mapping to the title that already has this upgrade_code
				ds.logger.InfoContext(
					ctx, "redirecting software to existing title with matching upgrade_code",
					"software_name", sw.Name,
					"matched_title_id", existingTitleSummary.ID,
					"matched_title_name", existingTitleSummary.Name,
					"redirect_to_title_id", conflictingTitle.ID,
					"redirect_to_title_name", conflictingTitle.Name,
					"upgrade_code", *sw.UpgradeCode,
				)
				incomingChecksumsToExistingTitleSummaries[swChecksum] = conflictingTitle
				continue
			}
			// Log warning only for NULL upgrade_code case (shouldn't happen for programs source)
			if existingTitleSummary.UpgradeCode == nil {
				ds.logger.WarnContext(
					ctx, "Encountered Windows software title with a NULL upgrade_code, which shouldn't be possible. Writing the incoming non-empty upgrade code to the title.",
					"title_id", existingTitleSummary.ID,
					"title_name", existingTitleSummary.Name,
					"source", existingTitleSummary.Source,
					"incoming_upgrade_code", *sw.UpgradeCode,
				)
			}
			existingTitlesToUpgradeCodePtrsToWrite[existingTitleSummary.ID] = oldAndNewUpgradeCodePtrs{old: existingTitleSummary.UpgradeCode, new: sw.UpgradeCode}
		case *sw.UpgradeCode != *existingTitleSummary.UpgradeCode:
			// don't update this title
			ds.logger.WarnContext(
				ctx, "Incoming software's upgrade code has changed from the existing title's. The developers of this software may have changed the upgrade code, and this may be worth investigating. Keeping the previous title's upgrade code. This will likely result is some inconsistencies, such as the title's upgrade_code possibly not being returned from the list host software endpoint.",
				"existing_title_id", existingTitleSummary.ID,
				"existing_title_name", existingTitleSummary.Name,
				"existing_title_source", existingTitleSummary.Source,
				"existing_title_upgrade_code", *existingTitleSummary.UpgradeCode,
				"incoming_software_name", sw.Name,
				"incoming_software_source", sw.Source,
				"incoming_software_upgrade_code", *sw.UpgradeCode,
			)
		}
	}

	// Update each title
	for titleID := range existingTitlesToUpgradeCodePtrsToWrite {
		// since this should be a very rare occurrence, no need to batch
		newUcPtr := existingTitlesToUpgradeCodePtrsToWrite[titleID].new
		oldUcPtr := existingTitlesToUpgradeCodePtrsToWrite[titleID].old

		args := []any{newUcPtr, titleID}
		stmt := `UPDATE software_titles SET upgrade_code = ? WHERE id = ? AND upgrade_code`
		if oldUcPtr == nil {
			stmt += " IS NULL"
		} else {
			stmt += " = ?"
			args = append(args, oldUcPtr)
		}
		err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
			result, err := tx.ExecContext(ctx, stmt, args...)
			if err != nil {
				return ctxerr.Wrapf(ctx, err, "updating upgrade_code for software_title id: %d", titleID)
			}

			if rowsAffected, _ := result.RowsAffected(); rowsAffected > 0 {
				ds.logger.InfoContext(
					ctx, "updated software title upgrade_code",
					"title_id", titleID,
					"new_upgrade_code", newUcPtr,
					"old_upgrade_code", oldUcPtr,
				)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func getExistingSoftwareSummariesByChecksums(ctx context.Context, tx sqlx.QueryerContext, checksums []string) ([]softwareSummary, error) {
	if len(checksums) == 0 {
		return []softwareSummary{}, nil
	}

	stmt, args, err := sqlx.In("SELECT name, id, checksum, title_id, bundle_identifier, source, upgrade_code FROM software WHERE checksum IN (?)", checksums)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build select software summaries query")
	}
	var existingSoftwareSummaries []softwareSummary
	if err = sqlx.SelectContext(ctx, tx, &existingSoftwareSummaries, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get existing software summaries")
	}
	return existingSoftwareSummaries, nil
}

// update host_software when incoming software has a significantly more recent
// last opened timestamp (or didn't have on in currentMap). Note that it only
// processes software that is in both current and incoming maps, as the case
// where it is only in incoming is already handled by
// insertNewInstalledHostSoftwareDB.
func updateModifiedHostSoftwareDB(
	ctx context.Context,
	tx sqlx.ExtContext,
	hostID uint,
	currentMap map[string]fleet.Software,
	incomingMap map[string]fleet.Software,
	logger *slog.Logger,
) error {
	var keysToUpdate []string
	for key, newSw := range incomingMap {
		curSw, ok := currentMap[key]
		// software must exist in current map for us to update it.
		if !ok {
			continue
		}
		// if the new software has no last opened timestamp, log if the current one did
		// (but only for non-apps sources, as apps sources are managed by osquery)
		if newSw.LastOpenedAt == nil {
			if curSw.LastOpenedAt != nil && newSw.Source != "apps" {
				logger.InfoContext(
					ctx, "software last_opened_at changed to nil",
					"host_id", hostID,
					"software_id", curSw.ID,
					"software_name", newSw.Name,
					"source", newSw.Source,
				)
			}
			continue
		}
		// update if the new software has been opened more recently.
		if curSw.LastOpenedAt == nil || newSw.LastOpenedAt.Sub(*curSw.LastOpenedAt) >= minLastOpenedAtDiff {
			keysToUpdate = append(keysToUpdate, key)
		}
	}
	sort.Strings(keysToUpdate)

	for i := 0; i < len(keysToUpdate); i += softwareInsertBatchSize {
		start := i
		end := i + softwareInsertBatchSize
		if end > len(keysToUpdate) {
			end = len(keysToUpdate)
		}
		totalToProcess := end - start

		const numberOfArgsPerSoftware = 3 // number of ? in each UPDATE
		// Using UNION ALL (instead of UNION) because it is faster since it does not check for duplicates.
		values := strings.TrimSuffix(
			strings.Repeat(" SELECT ? as host_id, ? as software_id, ? as last_opened_at UNION ALL", totalToProcess), "UNION ALL",
		)
		stmt := fmt.Sprintf(
			`UPDATE host_software hs JOIN (%s) a ON hs.host_id = a.host_id AND hs.software_id = a.software_id SET hs.last_opened_at = a.last_opened_at`,
			values,
		)

		args := make([]interface{}, 0, totalToProcess*numberOfArgsPerSoftware)
		for j := start; j < end; j++ {
			key := keysToUpdate[j]
			curSw, newSw := currentMap[key], incomingMap[key]
			args = append(args, hostID, curSw.ID, newSw.LastOpenedAt)
		}
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "update host software")
		}
	}

	return nil
}

func updateSoftwareUpdatedAt(
	ctx context.Context,
	tx sqlx.ExtContext,
	hostID uint,
) error {
	const stmt = `INSERT INTO host_updates(host_id, software_updated_at) VALUES (?, CURRENT_TIMESTAMP) ON DUPLICATE KEY UPDATE software_updated_at=VALUES(software_updated_at)`

	if _, err := tx.ExecContext(ctx, stmt, hostID); err != nil {
		return ctxerr.Wrap(ctx, err, "update host updates")
	}

	return nil
}

var dialect = goqu.Dialect("mysql")

// listSoftwareDB returns software installed on hosts. Use opts for pagination, filtering, and controlling
// fields populated in the returned software.
// Used on software/versions not software/titles
func listSoftwareDB(
	ctx context.Context,
	q sqlx.QueryerContext,
	opts fleet.SoftwareListOptions,
) ([]fleet.Software, error) {
	sql, args, err := selectSoftwareSQL(opts)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "sql build")
	}

	var softwares []fleet.Software
	if err := sqlx.SelectContext(ctx, q, &softwares, sql, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "select host software")
	}

	if err := loadSoftwareListCVEs(ctx, q, softwares, opts.IncludeCVEScores && !opts.WithoutVulnerabilityDetails); err != nil {
		return nil, err
	}
	return softwares, nil
}

// listSoftwareCVEsBatchSize bounds the IN lists used to load CVEs for a page of software.
var listSoftwareCVEsBatchSize = 5000

// loadSoftwareListCVEs fills in the vulnerabilities of each software. CVE metadata is loaded once
// per distinct CVE and shared by every software that has it, since popular software can have
// thousands of CVEs and many versions of it share most of them.
func loadSoftwareListCVEs(ctx context.Context, q sqlx.QueryerContext, softwares []fleet.Software, withDetails bool) error {
	if len(softwares) == 0 {
		return nil
	}
	indexByID := make(map[uint]int, len(softwares))
	ids := make([]uint, 0, len(softwares))
	for i, s := range softwares {
		indexByID[s.ID] = i
		ids = append(ids, s.ID)
	}

	type softwareCVERow struct {
		SoftwareID        uint       `db:"software_id"`
		CVE               string     `db:"cve"`
		CreatedAt         *time.Time `db:"created_at"`
		ResolvedInVersion *string    `db:"resolved_in_version"`
	}
	var rows []softwareCVERow
	if err := common_mysql.BatchProcessSimple(ids, listSoftwareCVEsBatchSize, func(batch []uint) error {
		stmt, args, err := sqlx.In(`
			SELECT software_id, cve, created_at, resolved_in_version
			FROM software_cve
			WHERE software_id IN (?)
			ORDER BY software_id, cve`, batch)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build software CVEs query")
		}
		var batchRows []softwareCVERow
		if err := sqlx.SelectContext(ctx, q, &batchRows, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "list software CVEs")
		}
		rows = append(rows, batchRows...)
		return nil
	}); err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}

	type cveMetaRow struct {
		CVE              string     `db:"cve"`
		CVSSScore        *float64   `db:"cvss_score"`
		EPSSProbability  *float64   `db:"epss_probability"`
		CISAKnownExploit *bool      `db:"cisa_known_exploit"`
		Published        *time.Time `db:"published"`
		Description      *string    `db:"description"`
	}
	detailsLinks := make(map[string]string)
	for _, r := range rows {
		if _, ok := detailsLinks[r.CVE]; !ok {
			detailsLinks[r.CVE] = "https://nvd.nist.gov/vuln/detail/" + r.CVE
		}
	}
	var metaByCVE map[string]*cveMetaRow
	// A CVE without metadata still gets its details, as nulls.
	noMeta := &cveMetaRow{}
	if withDetails {
		metaByCVE = make(map[string]*cveMetaRow, len(detailsLinks))
		// The CVEs are already loaded, but MySQL takes longer to plan an IN list of thousands of
		// CVE strings than to re-read software_cve by software ID and deduplicate.
		if err := common_mysql.BatchProcessSimple(ids, listSoftwareCVEsBatchSize, func(batch []uint) error {
			stmt, args, err := sqlx.In(`
				SELECT c.cve, c.cvss_score, c.epss_probability, c.cisa_known_exploit, c.published, c.description
				FROM (SELECT DISTINCT cve FROM software_cve WHERE software_id IN (?)) sc
				JOIN cve_meta c ON c.cve = sc.cve`, batch)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "build CVE metadata query")
			}
			var batchMeta []cveMetaRow
			if err := sqlx.SelectContext(ctx, q, &batchMeta, stmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "list CVE metadata")
			}
			for i := range batchMeta {
				if _, ok := metaByCVE[batchMeta[i].CVE]; !ok {
					metaByCVE[batchMeta[i].CVE] = &batchMeta[i]
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}

	for i := range rows {
		r := &rows[i]
		idx := indexByID[r.SoftwareID]
		cve := fleet.CVE{CVE: r.CVE, DetailsLink: detailsLinks[r.CVE]}
		if r.CreatedAt != nil {
			cve.CreatedAt = *r.CreatedAt
		}
		if withDetails {
			meta, ok := metaByCVE[r.CVE]
			if !ok {
				meta = noMeta
			}
			cve.CVSSScore = &meta.CVSSScore
			cve.EPSSProbability = &meta.EPSSProbability
			cve.CISAKnownExploit = &meta.CISAKnownExploit
			cve.CVEPublished = &meta.Published
			cve.Description = &meta.Description
			cve.ResolvedInVersion = &r.ResolvedInVersion
		}
		softwares[idx].Vulnerabilities = append(softwares[idx].Vulnerabilities, cve)
	}
	return nil
}

// softwareTypeFilterSQL renders f as a parenthesized predicate over alias's source and extension_for
// columns. It returns "" when f is empty. OR-groups are used instead of a (source, extension_for) row
// constructor so a source without extension_for values matches all of its rows.
func softwareTypeFilterSQL(f fleet.SoftwareTypeFilter, alias string) (string, []any) {
	if len(f) == 0 {
		return "", nil
	}
	var groups []string
	var args, unnarrowed []any

	// Sorting to make resulting SQL deterministic
	for _, source := range slices.Sorted(maps.Keys(f)) {
		exts := f[source]
		if len(exts) == 0 {
			unnarrowed = append(unnarrowed, source)
			continue
		}
		groups = append(groups, fmt.Sprintf("(%[1]s.source = ? AND %[1]s.extension_for IN (%[2]s))", alias, questionMarks(len(exts))))
		args = append(args, source)
		for _, ext := range exts {
			args = append(args, ext)
		}
	}
	if len(unnarrowed) > 0 {
		groups = append(groups, fmt.Sprintf("%s.source IN (%s)", alias, questionMarks(len(unnarrowed))))
		args = append(args, unnarrowed...)
	}
	return "(" + strings.Join(groups, " OR ") + ")", args
}

// softwareCVE is used for left joins with cve
//
//

type softwareCVE struct {
	fleet.Software

	// CVE is the CVE identifier pulled from the NVD json (e.g. CVE-2019-1234)
	CVE *string `db:"cve"`

	// CVSSScore is the CVSS score pulled from the NVD json (premium only)
	CVSSScore *float64 `db:"cvss_score"`

	// EPSSProbability is the EPSS probability pulled from FIRST (premium only)
	EPSSProbability *float64 `db:"epss_probability"`

	// CISAKnownExploit is the CISAKnownExploit pulled from CISA (premium only)
	CISAKnownExploit *bool `db:"cisa_known_exploit"`

	// CVEPublished is the CVE published date pulled from the NVD json (premium only)
	CVEPublished *time.Time `db:"cve_published"`

	// Description is the CVE description field pulled from the NVD json
	Description *string `db:"description"`

	// ResolvedInVersion is the version of software where the CVE is no longer applicable.
	// This is pulled from the versionEndExcluding field in the NVD json
	ResolvedInVersion *string `db:"resolved_in_version"`

	// CreatedAt is the time the software vulnerability was created
	CreatedAt *time.Time `db:"created_at"`
}

// canUseOptimizedListQuery determines if we can use the fast path query
// that starts FROM software_host_counts instead of software.
func canUseOptimizedListQuery(opts fleet.SoftwareListOptions) bool {
	// Trim to match the ordering helper, so a key it accepts isn't routed to the
	// slower path over spacing alone.
	requested := strings.TrimSpace(opts.ListOptions.OrderKey)
	orderKey := requested
	if orderKey == "" {
		orderKey = "hosts_count"
	}

	// Only optimize if:
	// 1. We're listing all software (not filtering by HostID)
	// 2. We're ordering by hosts_count only (covering index requirement)
	// 3. We're not using multi-column sorts (e.g., "name,id")
	//
	// The covering index optimization only works when ordering by hosts_count
	// because the inner query uses a covering index scan that only includes
	// (team_id, global_stats, hosts_count DESC, software_id). This dramatically
	// improves performance.
	//
	// Filters (VulnerableOnly / KnownExploit / MinimumCVSS / MaximumCVSS /
	// MatchQuery) are now supported in the inner query via EXISTS pushdown —
	// see buildOptimizedListSoftwareSQL.
	// The optimized path orders by hosts_count, so it can only serve a request
	// that also returns the column. An absent key keeps the default ordering.
	if requested != "" && !opts.WithHostCounts {
		return false
	}

	return opts.HostID == nil &&
		orderKey == "hosts_count" &&
		!isMultiColumnSort(orderKey)
}

// isMultiColumnSort checks if the order key contains multiple columns (comma-separated)
func isMultiColumnSort(orderKey string) bool {
	return strings.Contains(orderKey, ",")
}

// buildOptimizedListSoftwareSQL builds an optimized query for listing software
// that uses a covering index scan.
//
// This optimization uses a two-stage query approach:
//  1. Inner query: Covering index scan on software_host_counts that only selects
//     indexed columns (software_id, hosts_count). This allows MySQL to read
//     directly from the index without accessing the table.
//  2. Outer query: LEFT JOINs to software, software_cpe and software_host_counts
//     for only the paginated results. CVEs are loaded separately by listSoftwareDB.
//
// Eventual consistency: During the hourly SyncHostsSoftware cron job, there's a
// ~50-200ms window where orphaned software_host_counts rows may exist (between
// deleting software entries and deleting orphaned count rows). The LEFT JOIN to
// software with WHERE s.id IS NOT NULL handles this gracefully by filtering out
// any software_ids that don't have matching software rows during this window.
func buildOptimizedListSoftwareSQL(opts fleet.SoftwareListOptions) (string, []interface{}, error) {
	var args []interface{}

	// Determine sort direction. Default is descending for hosts_count.
	// For efficient index usage with ASC queries, reverse both columns in ORDER BY
	// to enable full backward index scan. The index is (team_id, global_stats, hosts_count DESC, software_id).
	// - DESC query: ORDER BY hosts_count DESC, software_id ASC (forward scan, matches index)
	// - ASC query:  ORDER BY hosts_count ASC, software_id DESC (backward scan, full reversal)
	direction := "DESC"
	secondaryDirection := "ASC"
	if opts.ListOptions.OrderDirection == fleet.OrderAscending {
		direction = "ASC"
		secondaryDirection = "DESC"
	}

	// Inner query: covering index scan that only selects indexed columns
	// This allows MySQL to read from the index without accessing the table,
	// which is critical for performance.
	// IMPORTANT: Update this query if modifying idx_software_host_counts_team_global_hosts_desc index.
	innerSQL := `
		SELECT
			shc.software_id,
			shc.hosts_count
		FROM software_host_counts shc
	`

	// Apply team filtering with global_stats
	switch {
	case opts.TeamID == nil:
		innerSQL += " WHERE shc.team_id = 0 AND shc.global_stats = 1"
	case *opts.TeamID == 0:
		innerSQL += " WHERE shc.team_id = 0 AND shc.global_stats = 0"
	default:
		innerSQL += " WHERE shc.team_id = ? AND shc.global_stats = 0"
		args = append(args, *opts.TeamID)
	}

	// Filter pushdown: when the caller requests vulnerable software, a CISA
	// known exploit, a CVSS range, or a search, push these into the inner
	// query as semi-joins so they prune candidate rows BEFORE pagination
	// instead of expanding row count via outer JOIN+GROUP BY (as the goqu
	// fallback does). The covering index scan on idx_software_host_counts_
	// team_global_hosts_desc still drives the query; each EXISTS probe uses
	// idx_software_cve_cve_created_at / unq_software_id_cve / idx_cve_meta_exploit /
	// idx_cve_meta_cvss_score from #45415.
	if opts.VulnerableOnly || opts.KnownExploit || opts.MinimumCVSS > 0 || opts.MaximumCVSS > 0 {
		needsCVEMeta := opts.KnownExploit || opts.MinimumCVSS > 0 || opts.MaximumCVSS > 0
		innerSQL += ` AND EXISTS (
			SELECT 1 FROM software_cve sc`
		if needsCVEMeta {
			innerSQL += ` INNER JOIN cve_meta cm ON cm.cve = sc.cve`
			if opts.KnownExploit {
				innerSQL += ` AND cm.cisa_known_exploit = 1`
			}
			if opts.MinimumCVSS > 0 {
				innerSQL += ` AND cm.cvss_score >= ?`
				args = append(args, opts.MinimumCVSS)
			}
			if opts.MaximumCVSS > 0 {
				innerSQL += ` AND cm.cvss_score <= ?`
				args = append(args, opts.MaximumCVSS)
			}
		}
		innerSQL += ` WHERE sc.software_id = shc.software_id)`
	}

	// Search filter (matches the semantics of the goqu fallback):
	// software must have a software_titles row, and any of name / version /
	// title name / one of its CVEs must match the LIKE pattern.
	if match := opts.ListOptions.MatchQuery; match != "" {
		pattern := likePattern(match)
		innerSQL += ` AND EXISTS (
			SELECT 1 FROM software s
			INNER JOIN software_titles st ON st.id = s.title_id
			WHERE s.id = shc.software_id
			  AND (
				s.name LIKE ?
				OR s.version LIKE ?
				OR st.name LIKE ?
				OR EXISTS (SELECT 1 FROM software_cve sc WHERE sc.software_id = s.id AND sc.cve LIKE ?)
			  )
		)`
		args = append(args, pattern, pattern, pattern, pattern)
	}

	var softwarePredicates []string
	if filterSQL, filterArgs := softwareTypeFilterSQL(opts.TypeFilter, "s"); filterSQL != "" {
		softwarePredicates = append(softwarePredicates, filterSQL)
		args = append(args, filterArgs...)
	}
	if opts.AITool {
		softwarePredicates = append(softwarePredicates, "s.ai_tool = 1")
	}
	if len(softwarePredicates) > 0 {
		innerSQL += ` AND EXISTS (SELECT 1 FROM software s WHERE s.id = shc.software_id AND ` + strings.Join(softwarePredicates, " AND ") + `)`
	}

	// software_id is the secondary key to make ordering deterministic
	innerSQL += " ORDER BY shc.hosts_count " + direction + ", shc.software_id " + secondaryDirection

	// Apply pagination
	perPage := opts.ListOptions.PerPage
	if perPage == 0 {
		perPage = fleet.DefaultPerPage
	}

	offset := perPage * opts.ListOptions.Page

	// Request one extra row to determine if there are more results (only if pagination metadata is requested)
	if opts.ListOptions.IncludeMetadata {
		perPage++
	}

	innerSQL += " LIMIT ?"
	args = append(args, perPage)

	if offset > 0 {
		innerSQL += " OFFSET ?"
		args = append(args, offset)
	}

	// Outer query: LEFT JOIN to all necessary tables for the paginated results only.
	outerSQL := `
		SELECT
			s.id,
			s.name,
			s.version,
			s.source,
			s.bundle_identifier,
			s.extension_id,
			s.extension_for,
			s.ai_tool,
			s.release,
			s.vendor,
			s.arch,
			s.application_id,
			s.title_id,
			s.upgrade_code,
			COALESCE(scp.cpe, '') AS generated_cpe
	`

	if opts.WithHostCounts {
		outerSQL += `,
			top.hosts_count,
			shc.updated_at AS counts_updated_at
		`
	}

	outerSQL += `
		FROM (` + innerSQL + `) AS top
		LEFT JOIN software s ON s.id = top.software_id
		LEFT JOIN software_cpe scp ON scp.software_id = top.software_id
	`

	// Join back to software_host_counts to get updated_at.
	// We do this in the outer query because the updated_at field is not part of the covering index.
	if opts.WithHostCounts {
		switch {
		case opts.TeamID == nil:
			outerSQL += `
		LEFT JOIN software_host_counts shc ON shc.software_id = top.software_id
			AND shc.team_id = 0 AND shc.global_stats = 1
			`
		case *opts.TeamID == 0:
			outerSQL += `
		LEFT JOIN software_host_counts shc ON shc.software_id = top.software_id
			AND shc.team_id = 0 AND shc.global_stats = 0
			`
		default:
			outerSQL += `
		LEFT JOIN software_host_counts shc ON shc.software_id = top.software_id
			AND shc.team_id = ? AND shc.global_stats = 0
			`
			args = append(args, *opts.TeamID)
		}
	}

	// Filter out any orphaned software_ids (eventual consistency handling)
	outerSQL += `
		WHERE s.id IS NOT NULL
	`

	// software_id is the secondary key to make ordering deterministic
	outerSQL += " ORDER BY top.hosts_count " + direction + ", top.software_id " + secondaryDirection

	return outerSQL, args, nil
}

func selectSoftwareSQL(opts fleet.SoftwareListOptions) (string, []interface{}, error) {
	// Fast path: optimized query for the common case of listing all software
	// without CVE filters/ordering.
	if canUseOptimizedListQuery(opts) {
		return buildOptimizedListSoftwareSQL(opts)
	}

	// Fallback to the original goqu-based query builder for complex cases
	ds := dialect.
		From(goqu.I("software").As("s")).
		Select(
			"s.id",
			"s.name",
			"s.version",
			"s.source",
			"s.bundle_identifier",
			"s.extension_id",
			"s.extension_for",
			"s.ai_tool",
			"s.release",
			"s.vendor",
			"s.arch",
			"s.application_id",
			"s.title_id",
			"s.upgrade_code",
			goqu.I("scp.cpe").As("generated_cpe"),
		).
		// Include this in the sub-query in case we want to sort by 'generated_cpe'
		LeftJoin(
			goqu.I("software_cpe").As("scp"),
			goqu.On(
				goqu.I("s.id").Eq(goqu.I("scp.software_id")),
			),
		)

	if opts.HostID != nil {
		ds = ds.
			Join(
				goqu.I("host_software").As("hs"),
				goqu.On(
					goqu.I("hs.software_id").Eq(goqu.I("s.id")),
					goqu.I("hs.host_id").Eq(opts.HostID),
				),
			).
			SelectAppend("hs.last_opened_at")
		if opts.TeamID != nil {
			ds = ds.
				Join(
					goqu.I("hosts").As("h"),
					goqu.On(
						goqu.I("hs.host_id").Eq(goqu.I("h.id")),
						goqu.I("h.team_id").Eq(opts.TeamID),
					),
				)
		}

	} else {
		// When loading software from all hosts, filter out software that is not associated with any
		// hosts.
		ds = ds.
			Join(
				goqu.I("software_host_counts").As("shc"),
				goqu.On(
					goqu.I("s.id").Eq(goqu.I("shc.software_id")),
					goqu.I("shc.hosts_count").Gt(0),
				),
			).
			GroupByAppend(
				"shc.hosts_count",
				"shc.updated_at",
				"shc.global_stats",
				"shc.team_id",
			)

		if opts.TeamID == nil { //nolint:gocritic // ignore ifElseChain
			ds = ds.Where(
				goqu.And(
					goqu.I("shc.team_id").Eq(0),
					goqu.I("shc.global_stats").Eq(1),
				),
			)
		} else if *opts.TeamID == 0 {
			ds = ds.Where(
				goqu.And(
					goqu.I("shc.team_id").Eq(0),
					goqu.I("shc.global_stats").Eq(0),
				),
			)
		} else {
			ds = ds.Where(
				goqu.And(
					goqu.I("shc.team_id").Eq(*opts.TeamID),
					goqu.I("shc.global_stats").Eq(0),
				),
			)
		}
	}

	// The CVEs of each software are loaded afterwards by listSoftwareDB, so the grouped
	// sub-query only joins the CVE tables when it filters, searches or orders on them.
	// Joining them for every request multiplies the grouped rows by the CVEs per
	// software, which is thousands for a browser version.
	filtersCVEMeta := opts.KnownExploit || opts.MinimumCVSS > 0 || opts.MaximumCVSS > 0
	needsCVEMeta := opts.IncludeCVEScores && (filtersCVEMeta || ordersBySoftwareCVEKey(opts.ListOptions.OrderKey))
	needsSoftwareCVE := opts.VulnerableOnly || opts.ListOptions.MatchQuery != "" || needsCVEMeta

	if opts.VulnerableOnly {
		ds = ds.
			Join(
				goqu.I("software_cve").As("scv"),
				goqu.On(goqu.I("s.id").Eq(goqu.I("scv.software_id"))),
			)
	} else if needsSoftwareCVE {
		ds = ds.
			LeftJoin(
				goqu.I("software_cve").As("scv"),
				goqu.On(goqu.I("s.id").Eq(goqu.I("scv.software_id"))),
			)
	}

	// LEFT JOIN software_titles when searching, to allow searching by title name
	// in addition to software name. This ensures consistency with the titles endpoint.
	// See: https://github.com/fleetdm/fleet/issues/35028
	if opts.ListOptions.MatchQuery != "" {
		ds = ds.
			InnerJoin(
				goqu.I("software_titles").As("st"),
				goqu.On(goqu.I("s.title_id").Eq(goqu.I("st.id"))),
			)
	}

	if needsCVEMeta {

		baseJoinConditions := goqu.Ex{
			"c.cve": goqu.I("scv.cve"),
		}

		if filtersCVEMeta {

			if opts.KnownExploit {
				baseJoinConditions["c.cisa_known_exploit"] = true
			}

			// The bounds can't share the goqu.Ex map entry for c.cvss_score (the
			// second write replaces the first) and can't share a goqu.Op either
			// (multiple operators are ORed), so append them as separate conditions.
			joinConditions := goqu.And(baseJoinConditions)
			if opts.MinimumCVSS > 0 {
				joinConditions = joinConditions.Append(goqu.I("c.cvss_score").Gte(opts.MinimumCVSS))
			}
			if opts.MaximumCVSS > 0 {
				joinConditions = joinConditions.Append(goqu.I("c.cvss_score").Lte(opts.MaximumCVSS))
			}

			ds = ds.InnerJoin(
				goqu.I("cve_meta").As("c"),
				goqu.On(joinConditions),
			)

		} else {
			ds = ds.
				LeftJoin(
					goqu.I("cve_meta").As("c"),
					goqu.On(baseJoinConditions),
				)
		}

		// The softwareCVEAllowedOrderKeys columns.
		ds = ds.SelectAppend(
			goqu.MAX("c.cvss_score").As("cvss_score"),
			goqu.MAX("c.epss_probability").As("epss_probability"),
			goqu.MAX("c.cisa_known_exploit").As("cisa_known_exploit"),
			goqu.MAX("c.published").As("cve_published"),
		)
	}

	if match := opts.ListOptions.MatchQuery; match != "" {
		match = likePattern(match)
		ds = ds.Where(
			goqu.Or(
				goqu.I("s.name").ILike(match),
				goqu.I("s.version").ILike(match),
				goqu.I("scv.cve").ILike(match),
				goqu.I("st.name").ILike(match), // Also search by software title name
			),
		)
	}

	if filterSQL, filterArgs := softwareTypeFilterSQL(opts.TypeFilter, "s"); filterSQL != "" {
		ds = ds.Where(goqu.L(filterSQL, filterArgs...))
	}

	if opts.AITool {
		ds = ds.Where(goqu.I("s.ai_tool").Eq(1))
	}

	if opts.WithHostCounts {
		ds = ds.
			SelectAppend(
				goqu.I("shc.hosts_count"),
				goqu.I("shc.updated_at").As("counts_updated_at"),
			)
	}

	ds = ds.GroupBy(
		"s.id",
		"s.name",
		"s.version",
		"s.source",
		"s.bundle_identifier",
		"s.extension_id",
		"s.extension_for",
		"s.ai_tool",
		"s.release",
		"s.vendor",
		"s.arch",
		"generated_cpe",
	)

	// Paginate in the sub-query, where the CVE joins are grouped away, and apply the order again
	// in the outer query.
	allowedOrderKeys := softwareOrderKeys(opts)
	ds, err := appendListOptionsToSelect(ds, opts.ListOptions, allowedOrderKeys)
	if err != nil {
		return "", nil, err
	}
	ds = appendSoftwareIDTieBreaker(ds, opts.ListOptions)

	// CVEs are loaded separately by listSoftwareDB. An outer CVE join would return one row per
	// (software, CVE) pair, which runs the server out of memory for software with thousands of CVEs.
	ds = dialect.From(ds.As("s")).
		Select(
			"s.id",
			"s.name",
			"s.version",
			"s.source",
			"s.bundle_identifier",
			"s.extension_id",
			"s.extension_for",
			"s.ai_tool",
			"s.release",
			"s.vendor",
			"s.arch",
			"s.application_id",
			"s.title_id",
			"s.upgrade_code",
			goqu.COALESCE(goqu.I("s.generated_cpe"), "").As("generated_cpe"),
		)

	if opts.HostID != nil {
		ds = ds.SelectAppend(
			goqu.I("s.last_opened_at"),
		)
	}

	if opts.WithHostCounts {
		ds = ds.SelectAppend(
			goqu.I("s.hosts_count"),
			goqu.I("s.counts_updated_at"),
		)
	}

	ds, err = appendOrderByToSelect(ds, opts.ListOptions, allowedOrderKeys)
	if err != nil {
		return "", nil, err
	}
	ds = appendSoftwareIDTieBreaker(ds, opts.ListOptions)

	return ds.ToSQL()
}

// appendSoftwareIDTieBreaker adds the software id as the last sort column.
// Order keys such as name or version are not unique, and the server may return
// rows that tie in any order, so LIMIT/OFFSET paging could repeat a row on one
// page and skip another. The optimized query does the same with software_id.
func appendSoftwareIDTieBreaker(ds *goqu.SelectDataset, opts fleet.ListOptions) *goqu.SelectDataset {
	if opts.OrderKey == "" {
		return ds
	}
	for key := range strings.SplitSeq(opts.OrderKey, ",") {
		if strings.TrimSpace(key) == "id" {
			return ds
		}
	}
	return ds.OrderAppend(goqu.I("id").Asc())
}

func countSoftwareDB(
	ctx context.Context,
	q sqlx.QueryerContext,
	opts fleet.SoftwareListOptions,
) (int, error) {
	if opts.HostID != nil {
		// For specific host queries, fall back to wrapping the complex selectSoftwareSQL query
		opts.ListOptions = fleet.ListOptions{
			MatchQuery: opts.ListOptions.MatchQuery,
		}
		stmt, sqlArgs, err := selectSoftwareSQL(opts)
		if err != nil {
			return 0, ctxerr.Wrap(ctx, err, "sql build")
		}
		stmt = `SELECT COUNT(DISTINCT s.id) FROM (` + stmt + `) AS s`
		var count int
		if err := sqlx.GetContext(ctx, q, &count, stmt, sqlArgs...); err != nil {
			return 0, ctxerr.Wrap(ctx, err, "count host software")
		}
		return count, nil
	}

	// For listing all software, use optimized query starting from software_host_counts
	// Add joins only if needed for filtering
	needsSoftwareJoin := opts.ListOptions.MatchQuery != "" || len(opts.TypeFilter) > 0 || opts.AITool
	needsTitleJoin := opts.ListOptions.MatchQuery != "" // Join software_titles for search by title name
	needsCVEJoin := opts.VulnerableOnly || opts.ListOptions.MatchQuery != ""
	needsCVEMetaJoin := opts.KnownExploit || opts.MinimumCVSS > 0 || opts.MaximumCVSS > 0

	// Ensure CVE join exists if we need to join cve_meta
	if needsCVEMetaJoin {
		needsCVEJoin = true
	}

	// Use COUNT(*) when no joins are needed (faster since primary key guarantees uniqueness)
	// Use COUNT(DISTINCT) when joins could create duplicate rows
	countFunc := "COUNT(*)"
	// The software join alone matches one row per count row (primary key), so it doesn't need DISTINCT.
	if needsCVEJoin || needsTitleJoin {
		countFunc = "COUNT(DISTINCT shc.software_id)"
	}

	countSQL := fmt.Sprintf(`
		SELECT %s
		FROM software_host_counts shc
	`, countFunc)

	if needsSoftwareJoin {
		countSQL += ` INNER JOIN software s ON s.id = shc.software_id`
	}

	// Join software_titles to search by title name (consistency with titles endpoint)
	// See: https://github.com/fleetdm/fleet/issues/35028
	if needsTitleJoin {
		countSQL += ` LEFT JOIN software_titles st ON s.title_id = st.id`
	}

	if needsCVEJoin {
		if opts.VulnerableOnly {
			countSQL += ` INNER JOIN software_cve scv ON scv.software_id = shc.software_id`
		} else {
			countSQL += ` LEFT JOIN software_cve scv ON scv.software_id = shc.software_id`
		}
	}

	if needsCVEMetaJoin {
		countSQL += ` INNER JOIN cve_meta c ON c.cve = scv.cve`
	}

	var args []interface{}
	var whereClauses []string
	// Apply team filtering with global_stats
	switch {
	case opts.TeamID == nil:
		whereClauses = append(whereClauses, "shc.team_id = 0", "shc.global_stats = 1")
	case *opts.TeamID == 0:
		whereClauses = append(whereClauses, "shc.team_id = 0", "shc.global_stats = 0")
	default:
		whereClauses = append(whereClauses, "shc.team_id = ?", "shc.global_stats = 0")
		args = append(args, *opts.TeamID)
	}

	// Apply CVE filtering
	if opts.KnownExploit {
		whereClauses = append(whereClauses, "c.cisa_known_exploit = 1")
	}
	if opts.MinimumCVSS > 0 {
		whereClauses = append(whereClauses, "c.cvss_score >= ?")
		args = append(args, opts.MinimumCVSS)
	}
	if opts.MaximumCVSS > 0 {
		whereClauses = append(whereClauses, "c.cvss_score <= ?")
		args = append(args, opts.MaximumCVSS)
	}

	// Apply search filter (also search by software title name for consistency with titles endpoint)
	// See: https://github.com/fleetdm/fleet/issues/35028
	if match := opts.ListOptions.MatchQuery; match != "" {
		match = likePattern(match)
		whereClauses = append(whereClauses, "(s.name LIKE ? OR s.version LIKE ? OR scv.cve LIKE ? OR st.name LIKE ?)")
		args = append(args, match, match, match, match)
	}

	if filterSQL, filterArgs := softwareTypeFilterSQL(opts.TypeFilter, "s"); filterSQL != "" {
		whereClauses = append(whereClauses, filterSQL)
		args = append(args, filterArgs...)
	}

	if opts.AITool {
		whereClauses = append(whereClauses, "s.ai_tool = 1")
	}

	// Add all WHERE clauses
	if len(whereClauses) > 0 {
		countSQL += " WHERE " + strings.Join(whereClauses, " AND ")
	}

	var count int
	if err := sqlx.GetContext(ctx, q, &count, countSQL, args...); err != nil {
		return 0, ctxerr.Wrap(ctx, err, "count software")
	}

	return count, nil
}

func (ds *Datastore) LoadHostSoftware(ctx context.Context, host *fleet.Host, includeCVEScores bool) error {
	opts := fleet.SoftwareListOptions{
		HostID:           &host.ID,
		IncludeCVEScores: includeCVEScores,
	}
	software, err := listSoftwareDB(ctx, ds.reader(ctx), opts)
	if err != nil {
		return err
	}

	installedPaths, err := ds.getHostSoftwareInstalledPaths(
		ctx,
		host.ID,
	)
	if err != nil {
		return err
	}

	installedPathsList, pathSignatureInformation := groupHostSoftwareInstalledPaths(installedPaths)

	host.Software = make([]fleet.HostSoftwareEntry, 0, len(software))
	for _, s := range software {
		host.Software = append(host.Software, fleet.HostSoftwareEntry{
			Software:                 s,
			InstalledPaths:           installedPathsList[s.ID],
			PathSignatureInformation: pathSignatureInformation[s.ID],
		})
	}
	return nil
}

type softwareIterator struct {
	rows *sqlx.Rows
}

func (si *softwareIterator) Value() (*fleet.Software, error) {
	dest := fleet.Software{}
	err := si.rows.StructScan(&dest)
	if err != nil {
		return nil, err
	}
	return &dest, nil
}

func (si *softwareIterator) Err() error {
	return si.rows.Err()
}

func (si *softwareIterator) Close() error {
	return si.rows.Close()
}

func (si *softwareIterator) Next() bool {
	return si.rows.Next()
}

// AllSoftwareIterator Returns an iterator for the 'software' table, filtering out
// software entries based on the 'query' param. The rows.Close call is done by the caller once
// iteration using the returned fleet.SoftwareIterator is done.
func (ds *Datastore) AllSoftwareIterator(
	ctx context.Context,
	query fleet.SoftwareIterQueryOptions,
) (fleet.SoftwareIterator, error) {
	if !query.IsValid() {
		return nil, fmt.Errorf("invalid query params %+v", query)
	}

	var err error
	var args []interface{}

	stmt := `SELECT
		s.id, s.name, s.version, s.source, s.bundle_identifier, s.release, s.arch, s.vendor, s.extension_for, s.extension_id, s.title_id,
		COALESCE(sc.cpe, '') AS generated_cpe
		FROM software s
	LEFT JOIN software_cpe sc ON (s.id=sc.software_id)`

	var conditionals []string

	if len(query.ExcludedSources) != 0 {
		conditionals = append(conditionals, "s.source NOT IN (?)")
		args = append(args, query.ExcludedSources)
	}

	if len(query.IncludedSources) != 0 {
		conditionals = append(conditionals, "s.source IN (?)")
		args = append(args, query.IncludedSources)
	}

	if query.NameMatch != "" {
		conditionals = append(conditionals, "s.name REGEXP ?")
		args = append(args, query.NameMatch)
	}

	if query.NameExclude != "" {
		conditionals = append(conditionals, "s.name NOT REGEXP ?")
		args = append(args, query.NameExclude)
	}

	if len(conditionals) != 0 {
		stmt += " WHERE " + strings.Join(conditionals, " AND ")
	}

	stmt, args, err = sqlx.In(stmt, args...)
	if err != nil {
		return nil, fmt.Errorf("error building 'In' query part on software iterator: %w", err)
	}

	rows, err := ds.reader(ctx).QueryxContext(ctx, stmt, args...) //nolint:sqlclosecheck
	if err != nil {
		return nil, fmt.Errorf("executing all software iterator %w", err)
	}
	return &softwareIterator{rows: rows}, nil
}

func (ds *Datastore) UpsertSoftwareCPEs(ctx context.Context, cpes []fleet.SoftwareCPE) (int64, error) {
	var args []interface{}

	if len(cpes) == 0 {
		return 0, nil
	}

	values := strings.TrimSuffix(strings.Repeat("(?,?),", len(cpes)), ",")
	sql := fmt.Sprintf(
		`INSERT INTO software_cpe (software_id, cpe) VALUES %s ON DUPLICATE KEY UPDATE cpe = VALUES(cpe)`,
		values,
	)

	for _, cpe := range cpes {
		args = append(args, cpe.SoftwareID, cpe.CPE)
	}
	res, err := ds.writer(ctx).ExecContext(ctx, sql, args...)
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "insert software cpes")
	}
	count, _ := res.RowsAffected()

	return count, nil
}

func (ds *Datastore) DeleteSoftwareCPEs(ctx context.Context, cpes []fleet.SoftwareCPE) (int64, error) {
	if len(cpes) == 0 {
		return 0, nil
	}

	stmt := `DELETE FROM software_cpe WHERE (software_id) IN (?)`

	softwareIDs := make([]uint, 0, len(cpes))
	for _, cpe := range cpes {
		softwareIDs = append(softwareIDs, cpe.SoftwareID)
	}

	query, args, err := sqlx.In(stmt, softwareIDs)
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "error building 'In' query part when deleting software CPEs")
	}

	res, err := ds.writer(ctx).ExecContext(ctx, query, args...)
	if err != nil {
		return 0, ctxerr.Wrapf(ctx, err, "deleting cpes software")
	}

	count, _ := res.RowsAffected()

	return count, nil
}

func (ds *Datastore) ListSoftwareCPEs(ctx context.Context) ([]fleet.SoftwareCPE, error) {
	var result []fleet.SoftwareCPE

	var err error
	var args []interface{}

	stmt := `SELECT id, software_id, cpe FROM software_cpe`
	err = sqlx.SelectContext(ctx, ds.reader(ctx), &result, stmt, args...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "loads cpes")
	}
	return result, nil
}

func (ds *Datastore) ListSoftware(ctx context.Context, opt fleet.SoftwareListOptions) ([]fleet.Software, *fleet.PaginationMetadata, error) {
	if !opt.VulnerableOnly && (opt.MinimumCVSS > 0 || opt.MaximumCVSS > 0 || opt.KnownExploit) {
		return nil, nil, fleet.NewInvalidArgumentError(
			"query", "min_cvss_score, max_cvss_score, and exploit can only be provided with vulnerable=true",
		)
	}

	software, err := listSoftwareDB(ctx, ds.reader(ctx), opt)
	if err != nil {
		return nil, nil, err
	}

	var titleIDs []uint
	for _, s := range software {
		if s.TitleID != nil {
			titleIDs = append(titleIDs, *s.TitleID)
		}
	}

	var tmID uint
	if opt.TeamID != nil {
		tmID = *opt.TeamID
	}
	displayNames, err := ds.getDisplayNamesByTeamAndTitleIds(ctx, tmID, titleIDs)
	if err != nil && !fleet.IsNotFound(err) {
		return nil, nil, ctxerr.Wrap(ctx, err, "get software display names by team and title IDs")
	}

	for i, s := range software {
		if s.TitleID != nil {
			if displayName, ok := displayNames[*s.TitleID]; ok {
				software[i].DisplayName = displayName
			}
		}
	}

	perPage := opt.ListOptions.PerPage
	var metaData *fleet.PaginationMetadata
	if opt.ListOptions.IncludeMetadata {
		if perPage <= 0 {
			perPage = fleet.DefaultPerPage
		}
		metaData = &fleet.PaginationMetadata{HasPreviousResults: opt.ListOptions.Page > 0}
		if len(software) > int(perPage) { //nolint:gosec // dismiss G115
			metaData.HasNextResults = true
			software = software[:len(software)-1]
		}
	}

	return software, metaData, nil
}

func (ds *Datastore) CountSoftware(ctx context.Context, opt fleet.SoftwareListOptions) (int, error) {
	return countSoftwareDB(ctx, ds.reader(ctx), opt)
}

// DeleteSoftwareVulnerabilities deletes the given list of software vulnerabilities
func (ds *Datastore) DeleteSoftwareVulnerabilities(ctx context.Context, vulnerabilities []fleet.SoftwareVulnerability) error {
	if len(vulnerabilities) == 0 {
		return nil
	}

	sql := fmt.Sprintf(
		`DELETE FROM software_cve WHERE (software_id, cve) IN (%s)`,
		strings.TrimSuffix(strings.Repeat("(?,?),", len(vulnerabilities)), ","),
	)
	var args []interface{}
	for _, vulnerability := range vulnerabilities {
		args = append(args, vulnerability.SoftwareID, vulnerability.CVE)
	}
	if _, err := ds.writer(ctx).ExecContext(ctx, sql, args...); err != nil {
		return ctxerr.Wrapf(ctx, err, "deleting vulnerable software")
	}
	return nil
}

func (ds *Datastore) DeleteOutOfDateVulnerabilities(ctx context.Context, source fleet.VulnerabilitySource, olderThan time.Time) error {
	if _, err := ds.writer(ctx).ExecContext(
		ctx,
		`DELETE FROM software_cve WHERE source = ? AND updated_at < ?`,
		source, olderThan,
	); err != nil {
		return ctxerr.Wrap(ctx, err, "deleting out of date vulnerabilities")
	}
	return nil
}

func (ds *Datastore) DeleteOrphanedSoftwareVulnerabilities(ctx context.Context) error {
	if _, err := ds.writer(ctx).ExecContext(ctx, `
		DELETE sc FROM software_cve sc
		LEFT JOIN host_software hs ON hs.software_id = sc.software_id
		WHERE hs.host_id IS NULL
	`); err != nil {
		return ctxerr.Wrap(ctx, err, "deleting orphaned software vulnerabilities")
	}
	return nil
}

func (ds *Datastore) SoftwareByID(ctx context.Context, id uint, teamID *uint, includeCVEScores bool, tmFilter *fleet.TeamFilter) (*fleet.Software, error) {
	q := dialect.From(goqu.I("software").As("s")).
		Select(
			"s.id",
			"s.name",
			"s.version",
			"s.source",
			"s.extension_for",
			"s.ai_tool",
			"s.bundle_identifier",
			"s.upgrade_code",
			"s.release",
			"s.vendor",
			"s.arch",
			"s.extension_id",
			"s.title_id",
			"scv.cve",
			"scv.created_at",
			goqu.COALESCE(goqu.I("scp.cpe"), "").As("generated_cpe"),
		).
		LeftJoin(
			goqu.I("software_cpe").As("scp"),
			goqu.On(
				goqu.I("s.id").Eq(goqu.I("scp.software_id")),
			),
		).
		LeftJoin(
			goqu.I("software_cve").As("scv"),
			goqu.On(goqu.I("s.id").Eq(goqu.I("scv.software_id"))),
		)

	// join only on software_id as we'll need counts for all teams
	// to filter down to the teams the user has access to
	if tmFilter != nil {
		q = q.LeftJoin(
			goqu.I("software_host_counts").As("shc"),
			goqu.On(goqu.I("s.id").Eq(goqu.I("shc.software_id"))),
		)
	}

	if includeCVEScores {
		q = q.
			LeftJoin(
				goqu.I("cve_meta").As("c"),
				goqu.On(goqu.I("c.cve").Eq(goqu.I("scv.cve"))),
			).
			SelectAppend(
				"c.cvss_score",
				"c.epss_probability",
				"c.cisa_known_exploit",
				"c.description",
				goqu.I("c.published").As("cve_published"),
				"scv.resolved_in_version",
			)
	}

	q = q.Where(goqu.I("s.id").Eq(id))
	// If teamID is not specified, we still return the software even if it is not associated with any hosts.
	// Software is cleaned up by a cron job, so it is possible to have software in software_hosts_counts that has been deleted from a host.
	if teamID != nil {
		// If teamID filter is used, host counts need to be up-to-date.
		// This should generally be the case, since unused software is cleared when host counts are updated.
		// However, it is possible that the software was deleted from all hosts after the last host count update.
		q = q.Where(
			goqu.L(
				"EXISTS (SELECT 1 FROM software_host_counts WHERE software_id = ? AND team_id = ? AND global_stats = 0)", id, *teamID,
			),
		)
	}

	// filter by teams
	if tmFilter != nil {
		q = q.Where(goqu.L(ds.whereFilterTeamWithGlobalStats(*tmFilter, "shc")))
	}

	sql, args, err := q.ToSQL()
	if err != nil {
		return nil, err
	}

	var results []softwareCVE
	err = sqlx.SelectContext(ctx, ds.reader(ctx), &results, sql, args...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get software")
	}

	if len(results) == 0 {
		return nil, ctxerr.Wrap(ctx, notFound("Software").WithID(id))
	}

	var software fleet.Software
	for i, result := range results {
		result := result // create a copy because we need to take the address to fields below

		if i == 0 {
			software = result.Software
		}

		var tmID uint
		if teamID != nil {
			tmID = *teamID
		}

		if software.TitleID != nil {
			displayName, err := ds.getSoftwareTitleDisplayName(ctx, tmID, *software.TitleID)
			if err != nil && !fleet.IsNotFound(err) {
				return nil, ctxerr.Wrap(ctx, err, "getting display name for software")
			}
			software.DisplayName = displayName
		}

		if result.CVE != nil {
			cveID := *result.CVE
			cve := fleet.CVE{
				CVE:         cveID,
				DetailsLink: fmt.Sprintf("https://nvd.nist.gov/vuln/detail/%s", cveID),
				CreatedAt:   *result.CreatedAt,
			}
			if includeCVEScores {
				cve.CVSSScore = &result.CVSSScore
				cve.EPSSProbability = &result.EPSSProbability
				cve.CISAKnownExploit = &result.CISAKnownExploit
				cve.CVEPublished = &result.CVEPublished
				cve.ResolvedInVersion = &result.ResolvedInVersion
			}
			software.Vulnerabilities = append(software.Vulnerabilities, cve)
		}
	}

	return &software, nil
}

func (ds *Datastore) SoftwareLiteByID(
	ctx context.Context,
	id uint,
) (fleet.SoftwareLite, error) {
	const stmt = `
    SELECT id, name, version
    FROM software
    WHERE id = ?
  `
	var results fleet.SoftwareLite
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &results, stmt, id); err != nil {
		if err == sql.ErrNoRows {
			return fleet.SoftwareLite{}, notFound("Software").WithID(id)
		}
		return fleet.SoftwareLite{}, ctxerr.Wrap(ctx, err, "get software version name for host filter")
	}

	return results, nil
}

// SyncHostsSoftware calculates the number of hosts having each
// software installed and stores that information in the software_host_counts
// table.
//
// After aggregation, it cleans up unused software (e.g. software installed
// on removed hosts, software uninstalled on hosts, etc.)
func (ds *Datastore) SyncHostsSoftware(ctx context.Context, updatedAt time.Time) error {
	const (
		swapTable       = "software_host_counts_swap"
		swapTableCreate = "CREATE TABLE IF NOT EXISTS " + swapTable + " LIKE software_host_counts"

		// team_id is added to the select list to have the same structure as
		// the teamCountsStmt, making it easier to use a common implementation
		globalCountsStmt = `
      SELECT count(*), 0 as team_id, software_id, 1 as global_stats
      FROM host_software
      WHERE software_id > ? AND software_id <= ?
      GROUP BY software_id`

		teamCountsStmt = `
      SELECT count(*), h.team_id, hs.software_id, 0 as global_stats
      FROM host_software hs
      INNER JOIN hosts h
      ON hs.host_id = h.id
      WHERE h.team_id IS NOT NULL AND hs.software_id > ? AND hs.software_id <= ?
      GROUP BY hs.software_id, h.team_id`

		noTeamCountsStmt = `
      SELECT count(*), 0 as team_id, software_id, 0 as global_stats
      FROM host_software hs
      INNER JOIN hosts h
      ON hs.host_id = h.id
      WHERE h.team_id IS NULL AND hs.software_id > ? AND hs.software_id <= ?
      GROUP BY hs.software_id`

		insertStmt = `
      INSERT INTO ` + swapTable + `
        (software_id, hosts_count, team_id, global_stats, updated_at)
      VALUES
        %s
      ON DUPLICATE KEY UPDATE
        hosts_count = VALUES(hosts_count),
        updated_at = VALUES(updated_at)`

		valuesPart = `(?, ?, ?, ?, ?),`
	)

	// Create a fresh swap table to populate with new counts. If a previous run left a partial swap table, drop it first.
	w := ds.writer(ctx)
	if _, err := w.ExecContext(ctx, "DROP TABLE IF EXISTS "+swapTable); err != nil {
		return ctxerr.Wrap(ctx, err, "drop existing swap table")
	}
	// CREATE TABLE ... LIKE copies structure including CHECK constraints (with auto-generated names).
	if _, err := w.ExecContext(ctx, swapTableCreate); err != nil {
		return ctxerr.Wrap(ctx, err, "create swap table")
	}

	db := ds.reader(ctx)

	// Figure out how many software items we need to count.
	type minMaxIDs struct {
		Min uint64 `db:"min"`
		Max uint64 `db:"max"`
	}
	minMax := minMaxIDs{}
	err := sqlx.GetContext(
		ctx, db, &minMax, "SELECT COALESCE(MIN(software_id),1) as min, COALESCE(MAX(software_id),0) as max FROM host_software",
	)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get min/max software_id")
	}
	if minMax.Min == 0 {
		minMax.Min = 1
		ds.logger.WarnContext(ctx, "software_id 0 found in host_software table; performing counts without those entries")
	}

	for minSoftwareID, maxSoftwareID := minMax.Min-1, minMax.Min-1+countHostSoftwareBatchSize; minSoftwareID < minMax.Max; minSoftwareID, maxSoftwareID = maxSoftwareID, maxSoftwareID+countHostSoftwareBatchSize {

		// next get a cursor for the global and team counts for each software
		stmtLabel := []string{"global", "team", "noteam"}
		for i, countStmt := range []string{globalCountsStmt, teamCountsStmt, noTeamCountsStmt} {
			rows, err := db.QueryContext(ctx, countStmt, minSoftwareID, maxSoftwareID)
			if err != nil {
				return ctxerr.Wrapf(ctx, err, "read %s counts from host_software", stmtLabel[i])
			}
			defer rows.Close()

			// use a loop to iterate to prevent loading all in one go in memory, as it
			// could get pretty big at >100K hosts with 1000+ software each. Use a write
			// batch to prevent making too many single-row inserts.
			const batchSize = 100
			var batchCount int
			args := make([]interface{}, 0, batchSize*4)
			for rows.Next() {
				var (
					count        int
					teamID       uint
					sid          uint
					global_stats bool
				)

				if err := rows.Scan(&count, &teamID, &sid, &global_stats); err != nil {
					return ctxerr.Wrapf(ctx, err, "scan %s row into variables", stmtLabel[i])
				}

				args = append(args, sid, count, teamID, global_stats, updatedAt)
				batchCount++

				if batchCount == batchSize {
					values := strings.TrimSuffix(strings.Repeat(valuesPart, batchCount), ",")
					if _, err := ds.writer(ctx).ExecContext(ctx, fmt.Sprintf(insertStmt, values), args...); err != nil {
						return ctxerr.Wrapf(ctx, err, "insert %s batch into software_host_counts", stmtLabel[i])
					}

					args = args[:0]
					batchCount = 0
				}
			}
			if batchCount > 0 {
				values := strings.TrimSuffix(strings.Repeat(valuesPart, batchCount), ",")
				if _, err := ds.writer(ctx).ExecContext(ctx, fmt.Sprintf(insertStmt, values), args...); err != nil {
					return ctxerr.Wrapf(ctx, err, "insert last %s batch into software_host_counts", stmtLabel[i])
				}
			}
			if err := rows.Err(); err != nil {
				return ctxerr.Wrapf(ctx, err, "iterate over %s host_software counts", stmtLabel[i])
			}
			rows.Close()
		}

	}

	// Atomic table swap: rename the swap table to the real table, drop the old one.
	// Also drop any leftover old table from a previous failed swap.
	if err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		_, err := tx.ExecContext(ctx, "DROP TABLE IF EXISTS software_host_counts_old")
		if err != nil {
			return ctxerr.Wrap(ctx, err, "drop leftover old table")
		}
		_, err = tx.ExecContext(ctx, `
			RENAME TABLE
				software_host_counts TO software_host_counts_old,
				`+swapTable+` TO software_host_counts`)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "atomic table swap")
		}
		_, err = tx.ExecContext(ctx, "DROP TABLE IF EXISTS software_host_counts_old")
		if err != nil {
			return ctxerr.Wrap(ctx, err, "drop old table after swap")
		}
		return nil
	}); err != nil {
		return err
	}

	// Remove any unused software (those not in host_software) in batches to reduce lock contention.
	if err := ds.cleanupUnusedSoftware(ctx); err != nil {
		return err
	}
	return nil
}

// cleanupUnusedSoftware deletes orphaned software rows (not referenced by any host) in batches.
// It processes at most cleanupMaxIterations batches per invocation to avoid monopolizing the database.
// Any remaining orphans will be cleaned up on the next cron run.
func (ds *Datastore) cleanupUnusedSoftware(ctx context.Context) error {
	// findUnusedSoftwareStmt finds software rows not referenced by any host and absent from software_host_counts.
	// The NOT EXISTS check on host_software reduces (but does not fully prevent) the chance of deleting software that
	// is mid-ingestion (inserted into software but not yet linked in host_software). In the unlikely event this happens,
	// the next hourly ingestion cycle will re-create and re-link the software entry.
	const findUnusedSoftwareStmt = `
		SELECT s.id
		FROM software s
		LEFT JOIN software_host_counts shc ON s.id = shc.software_id
		WHERE s.id > ? AND shc.software_id IS NULL
		AND NOT EXISTS (SELECT 1 FROM host_software hsw WHERE hsw.software_id = s.id)
		ORDER BY s.id
		LIMIT ?
	`

	// Use the reader for the first SELECT to reduce writer load. Subsequent iterations use the writer so that
	// software just re-linked to a host is less likely to be deleted, since the DELETE doesn't re-check orphan status.
	db := ds.reader(ctx)
	var lastID uint
	for range cleanupMaxIterations {
		var ids []uint
		if err := sqlx.SelectContext(ctx, db, &ids, findUnusedSoftwareStmt, lastID, cleanupBatchSize); err != nil {
			return ctxerr.Wrap(ctx, err, "find unused software for cleanup")
		}
		if len(ids) == 0 {
			return nil
		}
		lastID = ids[len(ids)-1]

		stmt, args, err := sqlx.In(`DELETE FROM software WHERE id IN (?)`, ids)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build delete unused software query")
		}
		if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "delete unused software batch")
		}
		if cleanupUnusedSoftwareAfterBatchHook != nil {
			cleanupUnusedSoftwareAfterBatchHook()
		}
		db = ds.writer(ctx)
	}
	return nil
}

func (ds *Datastore) CleanupSoftwareTitles(ctx context.Context) error {
	var n int64
	defer func(start time.Time) {
		ds.logger.DebugContext(
			ctx, "cleanup orphaned software titles",
			"rows_affected", n,
			"took", time.Since(start),
		)
	}(time.Now())

	const (
		findOrphanedSoftwareTitlesStmt = `
		SELECT st.id
		FROM software_titles st
		LEFT JOIN software s ON st.id = s.title_id
		LEFT JOIN software_installers si ON st.id = si.title_id
		LEFT JOIN in_house_apps iha ON st.id = iha.title_id
		LEFT JOIN vpp_apps vap ON st.id = vap.title_id
		WHERE st.id > ? AND s.title_id IS NULL AND si.title_id IS NULL AND iha.title_id IS NULL AND vap.title_id IS NULL
		ORDER BY st.id
		LIMIT ?`

		// Re-check orphan status on the writer to avoid deleting a title that an IT admin just linked
		// (e.g., added a software installer) between the reader SELECT and this DELETE.
		deleteOrphanedSoftwareTitlesStmt = `
		DELETE st FROM software_titles st
		LEFT JOIN software s ON st.id = s.title_id
		LEFT JOIN software_installers si ON st.id = si.title_id
		LEFT JOIN in_house_apps iha ON st.id = iha.title_id
		LEFT JOIN vpp_apps vap ON st.id = vap.title_id
		WHERE st.id IN (?) AND s.title_id IS NULL AND si.title_id IS NULL AND iha.title_id IS NULL AND vap.title_id IS NULL`
	)

	var lastID uint
	for range cleanupMaxIterations {
		var ids []uint
		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &ids, findOrphanedSoftwareTitlesStmt, lastID, cleanupBatchSize); err != nil {
			return ctxerr.Wrap(ctx, err, "find orphaned software titles for cleanup")
		}
		if len(ids) == 0 {
			return nil
		}
		lastID = ids[len(ids)-1]

		stmt, args, err := sqlx.In(deleteOrphanedSoftwareTitlesStmt, ids)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build delete orphaned software titles query")
		}
		res, err := ds.writer(ctx).ExecContext(ctx, stmt, args...)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "delete orphaned software titles batch")
		}
		ra, _ := res.RowsAffected()
		n += ra
	}
	return nil
}

func (ds *Datastore) HostVulnSummariesBySoftwareIDs(ctx context.Context, softwareIDs []uint) ([]fleet.HostVulnerabilitySummary, error) {
	stmt := `
		SELECT DISTINCT
			h.id,
			h.hostname,
			if(h.computer_name = '', h.hostname, h.computer_name) display_name,
			COALESCE(hsip.installed_path, '') AS software_installed_path
		FROM hosts h
				INNER JOIN host_software hs ON h.id = hs.host_id AND hs.software_id IN (?)
				LEFT JOIN host_software_installed_paths hsip ON hs.host_id = hsip.host_id AND hs.software_id = hsip.software_id
		ORDER BY h.id`

	stmt, args, err := sqlx.In(stmt, softwareIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building query args")
	}

	var qR []struct {
		HostID      uint   `db:"id"`
		HostName    string `db:"hostname"`
		DisplayName string `db:"display_name"`
		SPath       string `db:"software_installed_path"`
	}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &qR, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "selecting hosts by softwareIDs")
	}

	var result []fleet.HostVulnerabilitySummary
	lookup := make(map[uint]int)

	for _, r := range qR {
		i, ok := lookup[r.HostID]

		if ok {
			result[i].AddSoftwareInstalledPath(r.SPath)
			continue
		}

		mapped := fleet.HostVulnerabilitySummary{
			ID:          r.HostID,
			Hostname:    r.HostName,
			DisplayName: r.DisplayName,
		}
		mapped.AddSoftwareInstalledPath(r.SPath)
		result = append(result, mapped)

		lookup[r.HostID] = len(result) - 1
	}

	return result, nil
}

// Deprecated: ** DEPRECATED **
func (ds *Datastore) HostsByCVE(ctx context.Context, cve string) ([]fleet.HostVulnerabilitySummary, error) {
	stmt := `
		SELECT DISTINCT
				(h.id),
				h.hostname,
				if(h.computer_name = '', h.hostname, h.computer_name) display_name,
				COALESCE(hsip.installed_path, '') AS software_installed_path
		FROM hosts h
			INNER JOIN host_software hs ON h.id = hs.host_id
			INNER JOIN software_cve scv ON scv.software_id = hs.software_id
			LEFT JOIN host_software_installed_paths hsip ON hs.host_id = hsip.host_id AND hs.software_id = hsip.software_id
		WHERE scv.cve = ?
		ORDER BY h.id`

	var qR []struct {
		HostID      uint   `db:"id"`
		HostName    string `db:"hostname"`
		DisplayName string `db:"display_name"`
		SPath       string `db:"software_installed_path"`
	}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &qR, stmt, cve); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "selecting hosts by softwareIDs")
	}

	var result []fleet.HostVulnerabilitySummary
	lookup := make(map[uint]int)

	for _, r := range qR {
		i, ok := lookup[r.HostID]

		if ok {
			result[i].AddSoftwareInstalledPath(r.SPath)
			continue
		}

		mapped := fleet.HostVulnerabilitySummary{
			ID:          r.HostID,
			Hostname:    r.HostName,
			DisplayName: r.DisplayName,
		}
		mapped.AddSoftwareInstalledPath(r.SPath)
		result = append(result, mapped)

		lookup[r.HostID] = len(result) - 1
	}

	return result, nil
}

func (ds *Datastore) InsertCVEMeta(ctx context.Context, cveMeta []fleet.CVEMeta) error {
	query := `
INSERT INTO cve_meta (cve, cvss_score, epss_probability, cisa_known_exploit, published, description)
VALUES %s
ON DUPLICATE KEY UPDATE
    cvss_score = VALUES(cvss_score),
    epss_probability = VALUES(epss_probability),
    cisa_known_exploit = VALUES(cisa_known_exploit),
    published = VALUES(published),
    description = VALUES(description)
`

	batchSize := 500
	for i := 0; i < len(cveMeta); i += batchSize {
		end := i + batchSize
		if end > len(cveMeta) {
			end = len(cveMeta)
		}

		batch := cveMeta[i:end]

		valuesFrag := strings.TrimSuffix(strings.Repeat("(?, ?, ?, ?, ?, ?), ", len(batch)), ", ")
		var args []interface{}
		for _, meta := range batch {
			args = append(args, meta.CVE, meta.CVSSScore, meta.EPSSProbability, meta.CISAKnownExploit, meta.Published, meta.Description)
		}

		query := fmt.Sprintf(query, valuesFrag)

		_, err := ds.writer(ctx).ExecContext(ctx, query, args...)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "insert cve scores")
		}
	}

	return nil
}

func (ds *Datastore) InsertSoftwareVulnerability(
	ctx context.Context,
	vuln fleet.SoftwareVulnerability,
	source fleet.VulnerabilitySource,
) (bool, error) {
	if vuln.CVE == "" {
		return false, nil
	}

	var args []interface{}

	stmt := `
		INSERT INTO software_cve (cve, source, software_id, resolved_in_version)
		VALUES (?,?,?,?)
		ON DUPLICATE KEY UPDATE
			source = VALUES(source),
			resolved_in_version = VALUES(resolved_in_version),
			updated_at=?
	`
	args = append(args, vuln.CVE, source, vuln.SoftwareID, vuln.ResolvedInVersion, time.Now().UTC())

	res, err := ds.writer(ctx).ExecContext(ctx, stmt, args...)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "insert software vulnerability")
	}

	return insertOnDuplicateDidInsertOrUpdate(res), nil
}

// vulnBatchSize is the batch size used for vulnerability insert and existence-check queries.
const vulnBatchSize = 500

func (ds *Datastore) InsertSoftwareVulnerabilities(
	ctx context.Context,
	vulns []fleet.SoftwareVulnerability,
	source fleet.VulnerabilitySource,
) ([]fleet.SoftwareVulnerability, error) {
	// Filter out entries with empty CVEs.
	filtered := make([]fleet.SoftwareVulnerability, 0, len(vulns))
	for _, v := range vulns {
		if v.CVE != "" {
			filtered = append(filtered, v)
		}
	}
	if len(filtered) == 0 {
		return nil, nil
	}

	// Step 1: Batch-check which vulns already exist so we can identify truly new ones.
	existing := make(map[string]struct{}, len(filtered))
	if err := common_mysql.BatchProcessSimple(filtered, vulnBatchSize, func(batch []fleet.SoftwareVulnerability) error {
		tuples := strings.TrimSuffix(strings.Repeat("(?,?),", len(batch)), ",")
		query := fmt.Sprintf(
			`SELECT software_id, cve FROM software_cve WHERE (software_id, cve) IN (%s)`,
			tuples,
		)
		var args []any
		for _, v := range batch {
			args = append(args, v.SoftwareID, v.CVE)
		}
		var rows []struct {
			SoftwareID uint   `db:"software_id"`
			CVE        string `db:"cve"`
		}
		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &rows, query, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "batch check existing software vulnerabilities")
		}
		for _, r := range rows {
			existing[fmt.Sprintf("%d:%s", r.SoftwareID, r.CVE)] = struct{}{}
		}
		return nil
	}); err != nil {
		return nil, err
	}

	// Step 2: Identify new vulns (not already in the database).
	var newVulns []fleet.SoftwareVulnerability
	for _, v := range filtered {
		if _, ok := existing[fmt.Sprintf("%d:%s", v.SoftwareID, v.CVE)]; !ok {
			newVulns = append(newVulns, v)
		}
	}

	// Step 3: Batch INSERT (ON DUPLICATE KEY UPDATE for concurrent-safe upsert).
	// Use an explicit Go-side UTC timestamp to match the legacy InsertSoftwareVulnerability behavior.
	now := time.Now().UTC()
	if err := common_mysql.BatchProcessSimple(filtered, vulnBatchSize, func(batch []fleet.SoftwareVulnerability) error {
		values := strings.TrimSuffix(strings.Repeat("(?,?,?,?),", len(batch)), ",")
		stmt := fmt.Sprintf(`
			INSERT INTO software_cve (cve, source, software_id, resolved_in_version)
			VALUES %s
			ON DUPLICATE KEY UPDATE
				source = VALUES(source),
				resolved_in_version = VALUES(resolved_in_version),
				updated_at = ?
		`, values)

		var args []any
		for _, v := range batch {
			args = append(args, v.CVE, source, v.SoftwareID, v.ResolvedInVersion)
		}
		args = append(args, now)

		if _, err := ds.writer(ctx).ExecContext(ctx, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "batch insert software vulnerabilities")
		}
		return nil
	}); err != nil {
		return nil, err
	}

	return newVulns, nil
}

func (ds *Datastore) ListSoftwareVulnerabilitiesByHostIDsSource(
	ctx context.Context,
	hostIDs []uint,
	source fleet.VulnerabilitySource,
) (map[uint][]fleet.SoftwareVulnerability, error) {
	result := make(map[uint][]fleet.SoftwareVulnerability)

	type softwareVulnerabilityWithHostId struct {
		fleet.SoftwareVulnerability
		HostID uint `db:"host_id"`
	}
	var queryR []softwareVulnerabilityWithHostId

	stmt := dialect.
		From(goqu.T("software_cve").As("sc")).
		Join(
			goqu.T("host_software").As("hs"),
			goqu.On(goqu.Ex{
				"sc.software_id": goqu.I("hs.software_id"),
			}),
		).
		Select(
			goqu.I("hs.host_id"),
			goqu.I("sc.software_id"),
			goqu.I("sc.cve"),
			goqu.I("sc.resolved_in_version"),
		).
		Where(
			goqu.I("hs.host_id").In(hostIDs),
			goqu.I("sc.source").Eq(source),
		)

	sql, args, err := stmt.ToSQL()
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "error generating SQL statement")
	}

	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &queryR, sql, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "error executing SQL statement")
	}

	for _, r := range queryR {
		result[r.HostID] = append(result[r.HostID], r.SoftwareVulnerability)
	}

	return result, nil
}

func (ds *Datastore) ListSoftwareForVulnDetection(
	ctx context.Context,
	filters fleet.VulnSoftwareFilter,
) ([]fleet.Software, error) {
	if err := filters.Validate(); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "listing software for vulnerability detection")
	}

	var result []fleet.Software
	var sqlstmt string
	var args []interface{}

	baseSQL := `
		SELECT
			s.id,
			s.name,
			s.version,
			s.release,
			s.arch,
			COALESCE(cpe.cpe, '') AS generated_cpe
		FROM
			software s
		LEFT JOIN
			software_cpe cpe ON s.id = cpe.software_id
	`

	if filters.HostID != nil {
		baseSQL += "JOIN host_software hs ON s.id = hs.software_id "
	}

	if filters.KernelsOnly {
		baseSQL += "JOIN software_titles st ON s.title_id = st.id "
	}

	conditions := []string{}

	if filters.HostID != nil {
		conditions = append(conditions, "hs.host_id = ?")
		args = append(args, *filters.HostID)
	}

	if filters.Name != "" {
		conditions = append(conditions, "s.name LIKE ?")
		args = append(args, "%"+filters.Name+"%")
	}

	if len(filters.Sources) > 0 {
		conditions = append(conditions, fmt.Sprintf("s.source IN (%s)", strings.TrimSuffix(strings.Repeat("?,", len(filters.Sources)), ",")))
		for _, src := range filters.Sources {
			args = append(args, src)
		}
	}

	if filters.KernelsOnly {
		conditions = append(conditions, "st.is_kernel = 1")
	}

	if len(conditions) > 0 {
		sqlstmt = baseSQL + "WHERE " + strings.Join(conditions, " AND ")
	} else {
		sqlstmt = baseSQL
	}

	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &result, sqlstmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "error executing SQL statement")
	}

	return result, nil
}

const softwareVulnDetectionBatchSize = 10000

func (ds *Datastore) ListSoftwareForVulnDetectionByOSVersion(
	ctx context.Context,
	osVer fleet.OSVersion,
	sources []string,
) ([]fleet.Software, error) {
	if len(sources) == 0 {
		return nil, ctxerr.New(ctx, "no software sources given")
	}
	if err := fleet.ValidateSoftwareSources(sources); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "listing software for OS version")
	}

	var softwareIDs []uint
	err := sqlx.SelectContext(ctx, ds.reader(ctx), &softwareIDs, `
		SELECT DISTINCT hs.software_id
		FROM host_software hs
		JOIN hosts h ON hs.host_id = h.id
		WHERE h.platform = ? AND h.os_version = ?
	`, osVer.Platform, osVer.Name)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "listing distinct software IDs for OS version")
	}

	if len(softwareIDs) == 0 {
		return nil, nil
	}

	sourcePlaceholders := strings.TrimSuffix(strings.Repeat("?,", len(sources)), ",")

	var result []fleet.Software
	if err := common_mysql.BatchProcessSimple(softwareIDs, softwareVulnDetectionBatchSize, func(batch []uint) error {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",")
		query := fmt.Sprintf(`
			SELECT s.id, s.name, s.version, s.release, s.arch, COALESCE(cpe.cpe, '') AS generated_cpe, sm.epoch
			FROM software s
			LEFT JOIN software_cpe cpe ON s.id = cpe.software_id
			LEFT JOIN software_metadata sm ON s.id = sm.software_id
			WHERE s.id IN (%s) AND s.source IN (%s)
		`, placeholders, sourcePlaceholders)
		args := make([]any, 0, len(batch)+len(sources))
		for _, id := range batch {
			args = append(args, id)
		}
		for _, src := range sources {
			args = append(args, src)
		}
		var batchResult []fleet.Software
		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &batchResult, query, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "fetching software details for vulnerability detection")
		}
		result = append(result, batchResult...)
		return nil
	}); err != nil {
		return nil, err
	}

	return result, nil
}

func (ds *Datastore) ListSoftwareVulnerabilitiesBySoftwareIDs(
	ctx context.Context,
	softwareIDs []uint,
	source fleet.VulnerabilitySource,
) ([]fleet.SoftwareVulnerability, error) {
	if len(softwareIDs) == 0 {
		return nil, nil
	}

	var result []fleet.SoftwareVulnerability
	if err := common_mysql.BatchProcessSimple(softwareIDs, softwareVulnDetectionBatchSize, func(batch []uint) error {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(batch)), ",")
		query := fmt.Sprintf(`
			SELECT software_id, cve, resolved_in_version
			FROM software_cve
			WHERE source = ? AND software_id IN (%s)
		`, placeholders)
		args := make([]any, 0, len(batch)+1)
		args = append(args, source)
		for _, id := range batch {
			args = append(args, id)
		}
		var batchResult []fleet.SoftwareVulnerability
		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &batchResult, query, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "fetching software vulnerabilities by software IDs")
		}
		result = append(result, batchResult...)
		return nil
	}); err != nil {
		return nil, err
	}

	return result, nil
}

// ListCVEs returns all cve_meta rows published after 'maxAge'
func (ds *Datastore) ListCVEs(ctx context.Context, maxAge time.Duration) ([]fleet.CVEMeta, error) {
	var result []fleet.CVEMeta

	maxAgeDate := time.Now().Add(-1 * maxAge)
	stmt := dialect.From(goqu.T("cve_meta")).
		Select(
			goqu.C("cve"),
			goqu.C("cvss_score"),
			goqu.C("epss_probability"),
			goqu.C("cisa_known_exploit"),
			goqu.C("published"),
			goqu.C("description"),
		).
		Where(goqu.C("published").Gte(maxAgeDate))

	sql, args, err := stmt.ToSQL()
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "error generating SQL statement")
	}

	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &result, sql, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "error executing SQL statement")
	}

	return result, nil
}

type hostSoftware struct {
	fleet.HostSoftwareWithInstaller

	LastInstallInstalledAt         *time.Time `db:"last_install_installed_at"`
	LastInstallInstallUUID         *string    `db:"last_install_install_uuid"`
	LastUninstallUninstalledAt     *time.Time `db:"last_uninstall_uninstalled_at"`
	LastUninstallScriptExecutionID *string    `db:"last_uninstall_script_execution_id"`

	ExitCode                  *int       `db:"exit_code"`
	LastOpenedAt              *time.Time `db:"last_opened_at"`
	BundleIdentifier          *string    `db:"bundle_identifier"`
	TitleBundleIdentifier     *string    `db:"title_bundle_identifier"`
	Version                   *string    `db:"version"`
	SoftwareRelease           *string    `db:"software_release"`
	SoftwareID                *uint      `db:"software_id"`
	SoftwareSource            *string    `db:"software_source"`
	SoftwareExtensionFor      *string    `db:"software_extension_for"`
	InstallerID               *uint      `db:"installer_id"`
	PackageSelfService        *bool      `db:"package_self_service"`
	PackageName               *string    `db:"package_name"`
	PackagePlatform           *string    `db:"package_platform"`
	PackageVersion            *string    `db:"package_version"`
	PackageHasUninstallScript *bool      `db:"package_has_uninstall_script"`
	VPPAppSelfService         *bool      `db:"vpp_app_self_service"`
	VPPAppAdamID              *string    `db:"vpp_app_adam_id"`
	VPPAppVersion             *string    `db:"vpp_app_version"`
	VPPAppPlatform            *string    `db:"vpp_app_platform"`
	VPPAppIconURL             *string    `db:"vpp_app_icon_url"`
	InHouseAppID              *uint      `db:"in_house_app_id"`
	InHouseAppName            *string    `db:"in_house_app_name"`
	InHouseAppPlatform        *string    `db:"in_house_app_platform"`
	InHouseAppVersion         *string    `db:"in_house_app_version"`
	InHouseAppSelfService     *bool      `db:"in_house_app_self_service"`

	VulnerabilitiesList       *string `db:"vulnerabilities_list"`
	SoftwareIDList            *string `db:"software_id_list"`
	VPPAppSelfServiceList     *string `db:"vpp_app_self_service_list"`
	VPPAppAdamIDList          *string `db:"vpp_app_adam_id_list"`
	VPPAppVersionList         *string `db:"vpp_app_version_list"`
	VPPAppPlatformList        *string `db:"vpp_app_platform_list"`
	VPPAppIconUrlList         *string `db:"vpp_app_icon_url_list"`
	InHouseAppIDList          *string `db:"in_house_app_id_list"`
	InHouseAppNameList        *string `db:"in_house_app_name_list"`
	InHouseAppPlatformList    *string `db:"in_house_app_platform_list"`
	InHouseAppVersionList     *string `db:"in_house_app_version_list"`
	InHouseAppSelfServiceList *string `db:"in_house_app_self_service_list"`
}

func hostInstalledSoftware(ds *Datastore, ctx context.Context, hostID uint) ([]*hostSoftware, error) {
	installedSoftwareStmt := `
		SELECT
			software_titles.id AS id,
			host_software.software_id AS software_id,
			host_software.last_opened_at,
			software.source AS software_source,
			software.extension_for AS software_extension_for,
			software.version AS version,
			software.release AS software_release,
			software.bundle_identifier AS bundle_identifier,
			software_titles.upgrade_code AS upgrade_code
		FROM
			host_software
		INNER JOIN
			software ON host_software.software_id = software.id
		INNER JOIN
			software_titles ON software.title_id = software_titles.id
		WHERE
			host_software.host_id = ?
	`

	var hostInstalledSoftware []*hostSoftware
	err := sqlx.SelectContext(ctx, ds.reader(ctx), &hostInstalledSoftware, installedSoftwareStmt, hostID)
	if err != nil {
		return nil, err
	}

	return hostInstalledSoftware, nil
}

func hostSoftwareInstalls(ds *Datastore, ctx context.Context, hostID uint) ([]*hostSoftware, error) {
	// skipped_install marks an app-open skip (patch when closed or notify before patching): the
	// row is stored as failed_install with an empty pre_install_query_output. We read the
	// snapshotted hsi.override_pre_install_query instead of joining policies, so a later policy
	// toggle or delete (policy_id → NULL via ON DELETE SET NULL) can't retroactively reclassify
	// this row. Upcoming installs are never skipped, so the union side is a literal 0.
	softwareInstallsStmt := `
        WITH upcoming_software_install AS (
            SELECT last_install_install_uuid, last_install_installed_at, installer_id, status, skipped_install FROM (
                SELECT
                    ua.execution_id AS last_install_install_uuid,
                    ua.created_at AS last_install_installed_at,
                    siua.software_installer_id AS installer_id,
                    'pending_install' AS status,
                    0 AS skipped_install,
                    ROW_NUMBER() OVER (
                        PARTITION BY siua.software_installer_id, ua.activity_type
                        ORDER BY ua.priority ASC, ua.created_at DESC, ua.id DESC
                    ) AS rn
                FROM
                    upcoming_activities ua
                INNER JOIN
                    software_install_upcoming_activities siua ON ua.id = siua.upcoming_activity_id
                WHERE
                    ua.host_id = ? AND
                    ua.activity_type = 'software_install'
            ) ranked
            WHERE rn = 1
        ),
        last_software_install AS (
            SELECT last_install_install_uuid, last_install_installed_at, installer_id, status, skipped_install FROM (
                SELECT
                    hsi.execution_id AS last_install_install_uuid,
                    hsi.updated_at AS last_install_installed_at,
                    hsi.software_installer_id AS installer_id,
                    hsi.status AS status,
                    IF(
                        hsi.status = 'failed_install'
                        AND hsi.pre_install_query_output = ''
                        AND hsi.override_pre_install_query = 1,
                        1, 0
                    ) AS skipped_install,
                    ROW_NUMBER() OVER (
                        PARTITION BY hsi.software_installer_id
                        ORDER BY hsi.created_at DESC, hsi.id DESC
                    ) AS rn
                FROM
                    host_software_installs hsi
                WHERE
                    hsi.host_id = ? AND
                    hsi.removed = 0 AND
                    hsi.canceled = 0 AND
                    hsi.uninstall = 0 AND
                    hsi.host_deleted_at IS NULL
            ) ranked
            WHERE
                rn = 1 AND
                -- a queued upcoming install supersedes history; checked on the winner
                -- only since it depends solely on the installer, not the row
                NOT EXISTS (
                    SELECT 1
                    FROM
                        upcoming_activities ua
                    INNER JOIN
                        software_install_upcoming_activities siua ON ua.id = siua.upcoming_activity_id
                    WHERE
                        ua.host_id = ? AND
                        siua.software_installer_id = ranked.installer_id AND
                        ua.activity_type = 'software_install'
                )
        )
		-- Keep active install records keyed by their actual installer. After an FMA replacement,
		-- map the inactive recorded installer to the title's currently-active installer so its
		-- install history remains visible on the replacement. LEFT JOIN yields installer_id=NULL
		-- when an inactive installer has no active replacement.
		SELECT
			matched_installer.id AS installer_id,
			matched_installer.self_service AS package_self_service,
			software_titles.id AS id,
			lsia.last_install_install_uuid,
			lsia.last_install_installed_at,
			lsia.status,
			lsia.skipped_install
		FROM
			(SELECT * FROM upcoming_software_install UNION SELECT * FROM last_software_install) AS lsia
		INNER JOIN
			software_installers recorded_si ON lsia.installer_id = recorded_si.id
		INNER JOIN
			software_titles ON recorded_si.title_id = software_titles.id
		LEFT JOIN
			software_installers matched_installer ON matched_installer.id = CASE
				WHEN recorded_si.is_active = 1 THEN recorded_si.id
				ELSE (
					SELECT MIN(si_active.id) FROM software_installers si_active
					WHERE si_active.title_id = recorded_si.title_id
						AND si_active.global_or_team_id = recorded_si.global_or_team_id
						AND si_active.is_active = 1
				)
			END
		-- deterministic order so the first row kept per title (and its self_service) does not depend
		-- on unordered UNION output; matched installer first, NULLs last.
		ORDER BY software_titles.id, matched_installer.id IS NULL, matched_installer.id, lsia.installer_id
    `
	var softwareInstalls []*hostSoftware
	err := sqlx.SelectContext(ctx, ds.reader(ctx), &softwareInstalls, softwareInstallsStmt, hostID, hostID, hostID)
	if err != nil {
		return nil, err
	}

	return softwareInstalls, nil
}

func hostSoftwareUninstalls(ds *Datastore, ctx context.Context, hostID uint) ([]*hostSoftware, error) {
	softwareUninstallsStmt := `
        WITH upcoming_software_uninstall AS (
            SELECT last_uninstall_script_execution_id, last_uninstall_uninstalled_at, installer_id, status FROM (
                SELECT
                    ua.execution_id AS last_uninstall_script_execution_id,
                    ua.created_at AS last_uninstall_uninstalled_at,
                    siua.software_installer_id AS installer_id,
                    'pending_uninstall' AS status,
                    ROW_NUMBER() OVER (
                        PARTITION BY siua.software_installer_id, ua.activity_type
                        ORDER BY ua.priority ASC, ua.created_at DESC, ua.id DESC
                    ) AS rn
                FROM
                    upcoming_activities ua
                INNER JOIN
                    software_install_upcoming_activities siua ON ua.id = siua.upcoming_activity_id
                WHERE
                    ua.host_id = ? AND
                    ua.activity_type = 'software_uninstall'
            ) ranked
            WHERE rn = 1
        ),
        last_software_uninstall AS (
            SELECT last_uninstall_script_execution_id, last_uninstall_uninstalled_at, installer_id, status FROM (
                SELECT
                    hsi.execution_id AS last_uninstall_script_execution_id,
                    hsi.updated_at AS last_uninstall_uninstalled_at,
                    hsi.software_installer_id AS installer_id,
                    hsi.status AS status,
                    ROW_NUMBER() OVER (
                        PARTITION BY hsi.software_installer_id
                        ORDER BY hsi.created_at DESC, hsi.id DESC
                    ) AS rn
                FROM
                    host_software_installs hsi
                WHERE
                    hsi.host_id = ? AND
                    hsi.removed = 0 AND
                    hsi.uninstall = 1 AND
                    hsi.canceled = 0 AND
                    hsi.host_deleted_at IS NULL
            ) ranked
            WHERE
                rn = 1 AND
                -- a queued upcoming uninstall supersedes history; checked on the winner
                -- only since it depends solely on the installer, not the row
                NOT EXISTS (
                    SELECT 1
                    FROM
                        upcoming_activities ua
                    INNER JOIN
                        software_install_upcoming_activities siua ON ua.id = siua.upcoming_activity_id
                    WHERE
                        ua.host_id = ? AND
                        siua.software_installer_id = ranked.installer_id AND
                        ua.activity_type = 'software_uninstall'
                )
        )
		-- Resolve the installer used for matching; see hostSoftwareInstalls for rationale.
		SELECT
			matched_installer.id AS installer_id,
			software_titles.id AS id,
			host_script_results.exit_code AS exit_code,
			lsua.last_uninstall_script_execution_id,
			lsua.last_uninstall_uninstalled_at,
			lsua.status
		FROM
            (SELECT * FROM upcoming_software_uninstall UNION SELECT * FROM last_software_uninstall) AS lsua
		INNER JOIN
			software_installers recorded_si ON lsua.installer_id = recorded_si.id
		INNER JOIN
			software_titles ON recorded_si.title_id = software_titles.id
		LEFT JOIN
			software_installers matched_installer ON matched_installer.id = CASE
				WHEN recorded_si.is_active = 1 THEN recorded_si.id
				ELSE (
					SELECT MIN(si_active.id) FROM software_installers si_active
					WHERE si_active.title_id = recorded_si.title_id
						AND si_active.global_or_team_id = recorded_si.global_or_team_id
						AND si_active.is_active = 1
				)
			END
		LEFT OUTER JOIN
			host_script_results ON host_script_results.host_id = ? AND host_script_results.execution_id = lsua.last_uninstall_script_execution_id
		-- deterministic order so the first row kept per title does not depend on unordered UNION output.
		ORDER BY software_titles.id, matched_installer.id IS NULL, matched_installer.id, lsua.installer_id
    `
	var softwareUninstalls []*hostSoftware
	err := sqlx.SelectContext(ctx, ds.reader(ctx), &softwareUninstalls, softwareUninstallsStmt, hostID, hostID, hostID, hostID)
	if err != nil {
		return nil, err
	}

	return softwareUninstalls, nil
}

// resolvedInstaller is the package the host software read should display and act on for a title.
type resolvedInstaller struct {
	ID          uint
	SelfService bool
}

// resolveFirstAddedInstallersForHost resolves, for each of the given titles, the package to display
// for this host: the first-added (smallest installer_id) active package the host is in label scope
// for. When the host is in scope for no package of a title, it falls back to the first-added active
// package so the inventory row still shows a deterministic package — this happens for a title the
// host already has installed but whose labels changed so the host no longer matches any package
// (matching the pre-multi-package behavior of showing the active installer regardless of scope).
// The fallback is display-only: availability and install decisions use inScope (below) and never the
// fallback, so a host is never offered or sent a package it isn't scoped for. inScope holds the
// titles the host is in scope for at least one package of.
func (ds *Datastore) resolveFirstAddedInstallersForHost(ctx context.Context, host *fleet.Host, titleIDs []uint) (resolved map[uint]resolvedInstaller, inScope map[uint]struct{}, err error) {
	resolved = make(map[uint]resolvedInstaller, len(titleIDs))
	inScope = make(map[uint]struct{}, len(titleIDs))
	if len(titleIDs) == 0 {
		return resolved, inScope, nil
	}

	globalOrTeamID := ptr.ValOrZero(host.TeamID)

	// The four label-scope CTEs are the same ones used to gate a single installer; here they run
	// over every active package of the titles so a title isn't hidden just because its first-added
	// package is out of scope while a sibling is in scope (e.g. an Intel host and an Arm-first title).
	stmt := `
		WITH no_labels AS (
			SELECT
				software_installers.id AS installer_id,
				0 AS count_installer_labels,
				0 AS count_host_labels,
				0 AS count_host_updated_after_labels
			FROM
				software_installers
			WHERE NOT EXISTS (
				SELECT 1
				FROM software_installer_labels
				WHERE software_installer_labels.software_installer_id = software_installers.id
			)
		),
		include_any AS (
			SELECT
				software_installers.id AS installer_id,
				COUNT(*) AS count_installer_labels,
				COUNT(label_membership.label_id) AS count_host_labels,
				0 AS count_host_updated_after_labels
			FROM
				software_installers
			INNER JOIN software_installer_labels
				ON software_installer_labels.software_installer_id = software_installers.id
					AND software_installer_labels.exclude = 0
					AND software_installer_labels.require_all = 0
			LEFT JOIN label_membership
				ON label_membership.label_id = software_installer_labels.label_id
				AND label_membership.host_id = :host_id
			GROUP BY
				software_installers.id
			HAVING
				count_installer_labels > 0 AND count_host_labels > 0
		),
		exclude_any AS (
			SELECT
				software_installers.id AS installer_id,
				COUNT(software_installer_labels.label_id) AS count_installer_labels,
				COUNT(label_membership.label_id) AS count_host_labels,
				SUM(
					CASE
						-- only dynamic labels (membership type 0) need to wait for the host to
						-- report label results; manual and host vitals membership is populated by
						-- the server.
						WHEN labels.created_at IS NOT NULL AND (
							labels.label_membership_type <> 0 OR
							:host_label_updated_at >= labels.created_at
						) THEN 1
						ELSE 0
					END
				) AS count_host_updated_after_labels
			FROM
				software_installers
			INNER JOIN software_installer_labels
				ON software_installer_labels.software_installer_id = software_installers.id
					AND software_installer_labels.exclude = 1
					AND software_installer_labels.require_all = 0
			INNER JOIN labels
				ON labels.id = software_installer_labels.label_id
			LEFT JOIN label_membership
				ON label_membership.label_id = software_installer_labels.label_id
				AND label_membership.host_id = :host_id
			GROUP BY
				software_installers.id
			HAVING
				count_installer_labels > 0
				AND count_installer_labels = count_host_updated_after_labels
				AND count_host_labels = 0
		),
		include_all AS (
			SELECT
				software_installers.id AS installer_id,
				COUNT(*) AS count_installer_labels,
				COUNT(label_membership.label_id) AS count_host_labels,
				0 AS count_host_updated_after_labels
			FROM
				software_installers
			INNER JOIN software_installer_labels
				ON software_installer_labels.software_installer_id = software_installers.id
					AND software_installer_labels.exclude = 0
					AND software_installer_labels.require_all = 1
			LEFT JOIN label_membership
				ON label_membership.label_id = software_installer_labels.label_id
				AND label_membership.host_id = :host_id
			GROUP BY
				software_installers.id
			HAVING
				count_installer_labels > 0
				AND count_host_labels = count_installer_labels
		)
		SELECT
			software_installers.id AS installer_id,
			software_installers.title_id AS title_id,
			software_installers.self_service AS self_service,
			software_installers.platform AS platform,
			software_installers.extension AS extension,
			(
				no_labels.installer_id IS NOT NULL
				OR include_any.installer_id IS NOT NULL
				OR exclude_any.installer_id IS NOT NULL
				OR include_all.installer_id IS NOT NULL
			) AS in_scope
		FROM
			software_installers
		LEFT JOIN no_labels
			ON no_labels.installer_id = software_installers.id
		LEFT JOIN include_any
			ON include_any.installer_id = software_installers.id
		LEFT JOIN exclude_any
			ON exclude_any.installer_id = software_installers.id
		LEFT JOIN include_all
			ON include_all.installer_id = software_installers.id
		WHERE
			software_installers.global_or_team_id = :global_or_team_id
			AND software_installers.is_active = 1
			AND software_installers.title_id IN (:title_ids)
		ORDER BY software_installers.title_id ASC, software_installers.id ASC
	`

	stmt, args, err := sqlx.Named(stmt, map[string]any{
		"host_id":               host.ID,
		"host_label_updated_at": host.LabelUpdatedAt,
		"global_or_team_id":     globalOrTeamID,
		"title_ids":             titleIDs,
	})
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "build named query for scoped installers")
	}
	stmt, args, err = sqlx.In(stmt, args...)
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "build IN query for scoped installers")
	}
	stmt = ds.reader(ctx).Rebind(stmt)

	var rows []struct {
		InstallerID uint   `db:"installer_id"`
		TitleID     uint   `db:"title_id"`
		SelfService bool   `db:"self_service"`
		Platform    string `db:"platform"`
		Extension   string `db:"extension"`
		InScope     bool   `db:"in_scope"`
	}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &rows, stmt, args...); err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "select scoped installers for host")
	}

	hostPlatform := host.FleetPlatform()
	// Per title, rank candidate packages so the resolved (displayed/installed) package matches what the
	// install path would pick: platform-compatible + in-scope first, then in-scope, then compatible,
	// then any active package (a deterministic fallback so display never goes empty). Rows are ordered
	// installer_id ASC, so within each tier the first-added package wins. inScope marks titles the host
	// is label-in-scope for (independent of platform, matching the prior label-only availability gate).
	type candidate struct {
		both, inScopeAny, compatAny, any *resolvedInstaller
	}
	byTitle := make(map[uint]*candidate, len(titleIDs))
	for _, r := range rows {
		compat := r.Platform == hostPlatform || ((r.Extension == "sh" || r.Extension == "py") && r.Platform == "linux" && fleet.IsUnixLike(host.Platform))
		pkg := resolvedInstaller{ID: r.InstallerID, SelfService: r.SelfService}
		c := byTitle[r.TitleID]
		if c == nil {
			c = &candidate{}
			byTitle[r.TitleID] = c
		}
		if c.any == nil {
			c.any = &pkg
		}
		if compat && c.compatAny == nil {
			c.compatAny = &pkg
		}
		if r.InScope {
			inScope[r.TitleID] = struct{}{}
			if c.inScopeAny == nil {
				c.inScopeAny = &pkg
			}
			if compat && c.both == nil {
				c.both = &pkg
			}
		}
	}

	for titleID, c := range byTitle {
		switch {
		case c.both != nil:
			resolved[titleID] = *c.both
		case c.inScopeAny != nil:
			resolved[titleID] = *c.inScopeAny
		case c.compatAny != nil:
			resolved[titleID] = *c.compatAny
		default:
			resolved[titleID] = *c.any
		}
	}

	return resolved, inScope, nil
}

func filterSoftwareInstallersByLabel(
	ds *Datastore,
	ctx context.Context,
	host *fleet.Host,
	bySoftwareTitleID map[uint]*hostSoftware,
) (map[uint]*hostSoftware, map[uint]resolvedInstaller, error) {
	if len(bySoftwareTitleID) == 0 {
		return bySoftwareTitleID, map[uint]resolvedInstaller{}, nil
	}

	titleIDsToCheck := make([]uint, 0, len(bySoftwareTitleID))
	for titleID, st := range bySoftwareTitleID {
		if st.InstallerID != nil {
			titleIDsToCheck = append(titleIDsToCheck, titleID)
		}
	}

	filteredbySoftwareTitleID := make(map[uint]*hostSoftware, len(bySoftwareTitleID))
	if len(titleIDsToCheck) == 0 {
		return filteredbySoftwareTitleID, map[uint]resolvedInstaller{}, nil
	}

	resolved, inScope, err := ds.resolveFirstAddedInstallersForHost(ctx, host, titleIDsToCheck)
	if err != nil {
		return nil, nil, err
	}

	// Point each in-scope title at its resolved first-added in-scope package so downstream
	// self-service and inventory decisions match what the install path would do.
	for titleID := range inScope {
		st := bySoftwareTitleID[titleID]
		if st == nil {
			continue
		}
		if r, ok := resolved[titleID]; ok {
			st.InstallerID = &r.ID
			st.PackageSelfService = &r.SelfService
		}
		filteredbySoftwareTitleID[titleID] = st
	}

	return filteredbySoftwareTitleID, resolved, nil
}

func filterVPPAppsByLabel(
	byVppAppID map[string]*hostSoftware,
	hostVPPInstalledTitles map[uint]*hostSoftware,
	hostVPPAppVersionByTitleID map[uint]*fleet.HostAppStoreAppVersion,
) (map[string]*hostSoftware, map[string]*hostSoftware) {
	filteredbyVppAppID := make(map[string]*hostSoftware, len(byVppAppID))
	otherVppAppsInInventory := make(map[string]*hostSoftware, len(hostVPPInstalledTitles))

	// differentiate between VPP apps that were installed by Fleet (show install details +
	// ability to reinstall in self-service) vs. VPP apps that Fleet knows about but either
	// weren't installed by Fleet or were installed by Fleet but are no longer in scope
	// (treat as in inventory and not re-installable in self-service)
	for _, validAppApp := range hostVPPAppVersionByTitleID {
		if !validAppApp.InScope {
			continue
		}
		appInScope, ok := byVppAppID[validAppApp.AdamID]
		if ok && appInScope.ID == validAppApp.TitleID {
			filteredbyVppAppID[validAppApp.AdamID] = appInScope
		} else if svpp, ok := hostVPPInstalledTitles[validAppApp.TitleID]; ok {
			otherVppAppsInInventory[validAppApp.AdamID] = svpp
		}
	}

	return filteredbyVppAppID, otherVppAppsInInventory
}

func filterInHouseAppsByLabel(
	ds *Datastore,
	ctx context.Context,
	host *fleet.Host,
	byInHouseID map[uint]*hostSoftware,
	hostInHouseInstalledTitles map[uint]*hostSoftware,
) (map[uint]*hostSoftware, map[uint]*hostSoftware, error) {
	filteredByInHouseID := make(map[uint]*hostSoftware, len(byInHouseID))
	otherInHouseAppsInInventory := make(map[uint]*hostSoftware, len(hostInHouseInstalledTitles))

	// This is the list of in-house apps that are installed on the host by fleet or the user
	// that we want to check are in scope or not
	inHouseIDsToCheck := make([]uint, 0, len(byInHouseID))

	for _, st := range byInHouseID {
		inHouseIDsToCheck = append(inHouseIDsToCheck, *st.InHouseAppID)
	}
	for _, st := range hostInHouseInstalledTitles {
		if st.InHouseAppID != nil {
			inHouseIDsToCheck = append(inHouseIDsToCheck, *st.InHouseAppID)
		}
	}

	if len(inHouseIDsToCheck) == 0 {
		return filteredByInHouseID, otherInHouseAppsInInventory, nil
	}

	var globalOrTeamID uint
	if host.TeamID != nil {
		globalOrTeamID = *host.TeamID
	}

	labelSQLFilter := `
			WITH no_labels AS (
				SELECT
					iha.id AS in_house_app_id,
					0 AS count_installer_labels,
					0 AS count_host_labels,
					0 as count_host_updated_after_labels
				FROM
					in_house_apps iha
				WHERE NOT EXISTS (
					SELECT 1
					FROM in_house_app_labels ihl
					WHERE ihl.in_house_app_id = iha.id
				)
			),
			include_any AS (
				SELECT
					iha.id AS in_house_app_id,
					COUNT(ihl.label_id) AS count_installer_labels,
					COUNT(lm.label_id) AS count_host_labels,
					0 as count_host_updated_after_labels
				FROM
					in_house_apps iha
				INNER JOIN in_house_app_labels ihl
					ON ihl.in_house_app_id = iha.id
						AND ihl.exclude = 0
						AND ihl.require_all = 0
				LEFT JOIN label_membership lm ON
					lm.label_id = ihl.label_id AND lm.host_id = :host_id
				GROUP BY
					iha.id
				HAVING
					count_installer_labels > 0 AND count_host_labels > 0
			),
			exclude_any AS (
				SELECT
					iha.id AS in_house_app_id,
					COUNT(ihl.label_id) AS count_installer_labels,
					COUNT(lm.label_id) AS count_host_labels,
					SUM(
						CASE
							WHEN lbl.created_at IS NOT NULL AND (lbl.label_membership_type <> 0 OR :host_label_updated_at >= lbl.created_at) THEN 1
							ELSE 0
						END
					) AS count_host_updated_after_labels
				FROM
					in_house_apps iha
				INNER JOIN in_house_app_labels ihl
					ON ihl.in_house_app_id = iha.id
						AND ihl.exclude = 1
						AND ihl.require_all = 0
				INNER JOIN labels lbl ON
					lbl.id = ihl.label_id
				LEFT OUTER JOIN label_membership lm ON
					lm.label_id = ihl.label_id AND lm.host_id = :host_id
				GROUP BY
					iha.id
				HAVING
					count_installer_labels > 0 AND
					count_installer_labels = count_host_updated_after_labels AND
					count_host_labels = 0
			),
			include_all AS (
				SELECT
					iha.id AS in_house_app_id,
					COUNT(ihl.label_id) AS count_installer_labels,
					COUNT(lm.label_id) AS count_host_labels,
					0 as count_host_updated_after_labels
				FROM
					in_house_apps iha
				INNER JOIN in_house_app_labels ihl
					ON ihl.in_house_app_id = iha.id
						AND ihl.exclude = 0
						AND ihl.require_all = 1
				LEFT JOIN label_membership lm ON
					lm.label_id = ihl.label_id AND lm.host_id = :host_id
				GROUP BY
					iha.id
				HAVING
					count_installer_labels > 0 AND count_host_labels = count_installer_labels
			)
			SELECT
				iha.id AS in_house_id,
				iha.title_id AS title_id
			FROM
				in_house_apps iha
			LEFT JOIN no_labels
				ON no_labels.in_house_app_id = iha.id
			LEFT JOIN include_any
				ON include_any.in_house_app_id = iha.id
			LEFT JOIN exclude_any
				ON exclude_any.in_house_app_id = iha.id
			LEFT JOIN include_all
				ON include_all.in_house_app_id = iha.id
			WHERE
				iha.global_or_team_id = :global_or_team_id AND
				iha.id IN (:in_house_ids) AND (
					no_labels.in_house_app_id IS NOT NULL OR
					include_any.in_house_app_id IS NOT NULL OR
					exclude_any.in_house_app_id IS NOT NULL OR
					include_all.in_house_app_id IS NOT NULL
				)
		`

	labelSQLFilter, args, err := sqlx.Named(labelSQLFilter, map[string]any{
		"host_id":               host.ID,
		"host_label_updated_at": host.LabelUpdatedAt,
		"in_house_ids":          inHouseIDsToCheck,
		"global_or_team_id":     globalOrTeamID,
	})
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "filterInHouseAppsByLabel building named query args")
	}

	labelSQLFilter, args, err = sqlx.In(labelSQLFilter, args...)
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "filterInHouseAppsByLabel building in query args")
	}

	var validInHouseApps []struct {
		InHouseID uint `db:"in_house_id"`
		TitleID   uint `db:"title_id"`
	}
	err = sqlx.SelectContext(ctx, ds.reader(ctx), &validInHouseApps, labelSQLFilter, args...)
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "filterInHouseAppsByLabel executing query")
	}

	// differentiate between in-house apps that were installed by Fleet (show install details +
	// ability to reinstall in self-service) vs. in-house apps that Fleet knows about but either
	// weren't installed by Fleet or were installed by Fleet but are no longer in scope
	// (treat as in inventory and not re-installable in self-service)
	for _, validApp := range validInHouseApps {
		if _, ok := byInHouseID[validApp.InHouseID]; ok {
			filteredByInHouseID[validApp.InHouseID] = byInHouseID[validApp.InHouseID]
		} else if installed, ok := hostInHouseInstalledTitles[validApp.TitleID]; ok {
			otherInHouseAppsInInventory[validApp.InHouseID] = installed
		}
	}

	return filteredByInHouseID, otherInHouseAppsInInventory, nil
}

func hostVPPInstalls(ds *Datastore, ctx context.Context, hostID uint, globalOrTeamID uint, selfServiceOnly bool, isMDMEnrolled bool) ([]*hostSoftware, error) {
	var selfServiceFilter string
	if selfServiceOnly {
		if isMDMEnrolled {
			selfServiceFilter = "(vat.self_service = 1) AND "
		} else {
			selfServiceFilter = "FALSE AND "
		}
	}
	vppInstallsStmt := fmt.Sprintf(`
	(   -- upcoming_vpp_install
			SELECT id, last_install_install_uuid, last_install_installed_at, vpp_app_adam_id, vpp_app_self_service, status FROM (
				SELECT
						vpp_apps.title_id AS id,
						ua.execution_id AS last_install_install_uuid,
						ua.created_at AS last_install_installed_at,
						vaua.adam_id AS vpp_app_adam_id,
						vat.self_service AS vpp_app_self_service,
						'pending_install' AS status,
						ROW_NUMBER() OVER (
							PARTITION BY vaua.adam_id, vaua.platform, ua.activity_type
							ORDER BY ua.priority ASC, ua.created_at DESC, ua.id DESC
						) AS rn
				FROM
						upcoming_activities ua
				INNER JOIN
						vpp_app_upcoming_activities vaua ON ua.id = vaua.upcoming_activity_id
				LEFT JOIN
					-- use the install's version when it's on the host's fleet, else the first-added version there, such as for installs of a deleted version or from another fleet
					vpp_apps_teams vat ON vat.id = (
						SELECT vat_fleet.id FROM vpp_apps_teams vat_fleet
						WHERE vat_fleet.adam_id = vaua.adam_id AND vat_fleet.platform = vaua.platform AND vat_fleet.global_or_team_id = :global_or_team_id
						ORDER BY vat_fleet.id <=> vaua.vpp_app_team_id DESC, vat_fleet.id
						LIMIT 1
					)
				INNER JOIN
					vpp_apps ON vaua.adam_id = vpp_apps.adam_id AND vaua.platform = vpp_apps.platform
				WHERE
					-- selfServiceFilter
					%s
				 ua.host_id = :host_id AND
				 ua.activity_type = 'vpp_app_install'
			) ranked
			WHERE rn = 1
) UNION (
			-- last_vpp_install
			SELECT
				vpp_apps.title_id AS id,
				hvsi.command_uuid AS last_install_install_uuid,
				hvsi.created_at AS last_install_installed_at,
				hvsi.adam_id AS vpp_app_adam_id,
				vat.self_service AS vpp_app_self_service,
				-- vppAppHostStatusNamedQuery(hvsi, ncr, status)
				%s
			FROM
				(
					SELECT ranked_hvsi.*, ROW_NUMBER() OVER (
						PARTITION BY ranked_hvsi.adam_id, ranked_hvsi.platform
						ORDER BY ranked_hvsi.created_at DESC, ranked_hvsi.id DESC
					) AS rn
					FROM host_vpp_software_installs ranked_hvsi
					WHERE
						ranked_hvsi.host_id = :host_id AND
						ranked_hvsi.removed = 0 AND
						ranked_hvsi.canceled = 0
				) hvsi
			LEFT JOIN
				nano_command_results ncr ON ncr.command_uuid = hvsi.command_uuid
			INNER JOIN
				-- use the install's version when it's on the host's fleet, else the first-added version there, such as for installs of a deleted version or from another fleet
				vpp_apps_teams vat ON vat.id = (
					SELECT vat_fleet.id FROM vpp_apps_teams vat_fleet
					WHERE vat_fleet.adam_id = hvsi.adam_id AND vat_fleet.platform = hvsi.platform AND vat_fleet.global_or_team_id = :global_or_team_id
					ORDER BY vat_fleet.id <=> hvsi.vpp_app_team_id DESC, vat_fleet.id
					LIMIT 1
				)
			INNER JOIN
				vpp_apps ON hvsi.adam_id = vpp_apps.adam_id AND hvsi.platform = vpp_apps.platform
			WHERE
				-- selfServiceFilter
				%s
				-- Android installs never produce nano_command_results (they use Google's
				-- Android Management API instead of nanoMDM), so ncr is always NULL for
				-- Android rows. No NCR filter is applied here — all statuses (pending,
				-- failed, installed) are shown, which is intentional for the host software
				-- list. Compare with vpp.go / software_installers.go which filter by NCR
				-- for per-app aggregate counts, different semantics.
				hvsi.rn = 1 AND
				-- a queued upcoming install supersedes history; checked on the winner
				-- only since it depends solely on the app, not the row
				NOT EXISTS (
					SELECT 1
					FROM
						upcoming_activities ua
					INNER JOIN
						vpp_app_upcoming_activities vaua ON ua.id = vaua.upcoming_activity_id
					WHERE
						ua.host_id = hvsi.host_id AND
						vaua.adam_id = hvsi.adam_id AND
						vaua.platform = hvsi.platform AND
						ua.activity_type = 'vpp_app_install'
				)
)
`, selfServiceFilter, vppAppHostStatusNamedQuery("hvsi", "ncr", "status"), selfServiceFilter)
	vppInstallsStmt, args, err := sqlx.Named(vppInstallsStmt, map[string]any{
		"host_id":                   hostID,
		"global_or_team_id":         globalOrTeamID,
		"software_status_installed": fleet.SoftwareInstalled,
		"mdm_status_acknowledged":   fleet.MDMAppleStatusAcknowledged,
		"mdm_status_error":          fleet.MDMAppleStatusError,
		"mdm_status_format_error":   fleet.MDMAppleStatusCommandFormatError,
		"software_status_failed":    fleet.SoftwareInstallFailed,
		"software_status_pending":   fleet.SoftwareInstallPending,
	})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build named query for host vpp installs")
	}
	var vppInstalls []*hostSoftware
	err = sqlx.SelectContext(ctx, ds.reader(ctx), &vppInstalls, vppInstallsStmt, args...)
	if err != nil {
		return nil, err
	}

	return vppInstalls, nil
}

// hostStoreAppInstalls is hostVPPInstalls for Microsoft Store apps, which install and uninstall through the software
// install queue. Each app gets the status of its latest install or uninstall, a queued one first, and its last install
// UUID and uninstall execution ID. It reads by host through idx_host_software_installs_host_installer.
func hostStoreAppInstalls(ds *Datastore, ctx context.Context, hostID uint, globalOrTeamID uint, selfServiceOnly bool) ([]*hostSoftware, error) {
	var selfServiceFilter string
	if selfServiceOnly {
		selfServiceFilter = "AND vat_fleet.self_service = 1"
	}
	stmt := `
WITH store_rows AS (
	SELECT va.title_id, va.adam_id, r.vpp_app_team_id, r.execution_id, r.uninstall, r.status, r.upcoming, r.created_at, r.updated_at, r.ord
	FROM (
		SELECT
			siua.vpp_app_team_id,
			siua.software_title_id,
			ua.execution_id,
			ua.activity_type = 'software_uninstall' AS uninstall,
			IF(ua.activity_type = 'software_install', 'pending_install', 'pending_uninstall') AS status,
			1 AS upcoming,
			ua.created_at,
			ua.created_at AS updated_at,
			ua.id AS ord
		FROM upcoming_activities ua
			JOIN software_install_upcoming_activities siua ON siua.upcoming_activity_id = ua.id
		WHERE ua.host_id = :host_id
			AND ua.activity_type IN ('software_install', 'software_uninstall')
			AND siua.vpp_app_team_id IS NOT NULL

		UNION ALL

		SELECT hsi.vpp_app_team_id, hsi.software_title_id, hsi.execution_id, hsi.uninstall, hsi.status, 0, hsi.created_at, hsi.updated_at, hsi.id
		FROM host_software_installs hsi
		WHERE hsi.host_id = :host_id
			AND hsi.software_installer_id IS NULL
			AND hsi.vpp_app_team_id IS NOT NULL
			AND hsi.removed = 0 AND hsi.canceled = 0 AND hsi.host_deleted_at IS NULL
	) r
		-- by title, so installs of a deleted version still count
		JOIN vpp_apps va ON va.title_id = r.software_title_id AND va.platform = 'windows'
),
ranked AS (
	SELECT
		store_rows.*,
		ROW_NUMBER() OVER (PARTITION BY adam_id ORDER BY upcoming DESC, created_at DESC, ord DESC) AS rn,
		ROW_NUMBER() OVER (PARTITION BY adam_id, uninstall ORDER BY upcoming DESC, created_at DESC, ord DESC) AS rn_kind
	FROM store_rows
)
SELECT
	l.title_id AS id,
	li.execution_id AS last_install_install_uuid,
	li.updated_at AS last_install_installed_at,
	lu.execution_id AS last_uninstall_script_execution_id,
	lu.updated_at AS last_uninstall_uninstalled_at,
	l.adam_id AS vpp_app_adam_id,
	vat_fleet.self_service AS vpp_app_self_service,
	l.status
FROM ranked l
	LEFT JOIN ranked li ON li.adam_id = l.adam_id AND li.uninstall = 0 AND li.rn_kind = 1
	LEFT JOIN ranked lu ON lu.adam_id = l.adam_id AND lu.uninstall = 1 AND lu.rn_kind = 1
	-- the row's own version when it's on the host's fleet, else the first-added one, as hostVPPInstalls does
	JOIN vpp_apps_teams vat_fleet ON vat_fleet.id = (
		SELECT v.id FROM vpp_apps_teams v
		WHERE v.adam_id = l.adam_id AND v.platform = 'windows' AND v.global_or_team_id = :global_or_team_id
		ORDER BY v.id = l.vpp_app_team_id DESC, v.id
		LIMIT 1
	)
WHERE l.rn = 1 ` + selfServiceFilter

	stmt, args, err := sqlx.Named(stmt, map[string]any{"host_id": hostID, "global_or_team_id": globalOrTeamID})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build named query for host Microsoft Store app installs")
	}
	var installs []*hostSoftware
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &installs, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list host Microsoft Store app installs")
	}
	return installs, nil
}

func hostInHouseInstalls(ds *Datastore, ctx context.Context, hostID uint, globalOrTeamID uint, selfServiceOnly bool, isMDMEnrolled bool) ([]*hostSoftware, error) {
	var selfServiceFilter string
	if selfServiceOnly {
		if isMDMEnrolled {
			selfServiceFilter = "(iha.self_service = 1) AND "
		} else {
			selfServiceFilter = "FALSE AND "
		}
	}

	installsStmt := fmt.Sprintf(`
(   -- upcoming_in_house_install
	SELECT id, last_install_install_uuid, last_install_installed_at, in_house_app_id, in_house_app_name, in_house_app_platform, in_house_app_version, in_house_app_self_service, status FROM (
		SELECT
			iha.title_id AS id,
			ua.execution_id AS last_install_install_uuid,
			ua.created_at AS last_install_installed_at,
			ihua.in_house_app_id AS in_house_app_id,
			iha.filename AS in_house_app_name,
			iha.platform AS in_house_app_platform,
			iha.version AS in_house_app_version,
			iha.self_service AS in_house_app_self_service,
			'pending_install' AS status,
			ROW_NUMBER() OVER (
				PARTITION BY ihua.in_house_app_id, ua.activity_type
				ORDER BY ua.priority ASC, ua.created_at DESC, ua.id DESC
			) AS rn
		FROM
			upcoming_activities ua
		INNER JOIN
			in_house_app_upcoming_activities ihua ON ua.id = ihua.upcoming_activity_id
		INNER JOIN
			in_house_apps iha ON ihua.in_house_app_id = iha.id
		WHERE
			-- selfServiceFilter
			%s
			ua.host_id = :host_id AND
			ua.activity_type = 'in_house_app_install' AND
			iha.global_or_team_id = :global_or_team_id
	) ranked
	WHERE rn = 1
) UNION (
	-- last_in_house_install
	SELECT
		iha.title_id AS id,
		hihsi.command_uuid AS last_install_install_uuid,
		hihsi.created_at AS last_install_installed_at,
		hihsi.in_house_app_id AS in_house_app_id,
		iha.filename AS in_house_app_name,
		iha.platform AS in_house_app_platform,
		iha.version AS in_house_app_version,
		iha.self_service AS in_house_app_self_service,
		-- inHouseAppHostStatusNamedQuery(hvsi, ncr, status)
		%s
	FROM
		(
			SELECT ranked_hihsi.*, ROW_NUMBER() OVER (
				PARTITION BY ranked_hihsi.in_house_app_id
				ORDER BY ranked_hihsi.created_at DESC, ranked_hihsi.id DESC
			) AS rn
			FROM host_in_house_software_installs ranked_hihsi
			WHERE
				ranked_hihsi.host_id = :host_id AND
				ranked_hihsi.removed = 0 AND
				ranked_hihsi.canceled = 0
		) hihsi
	LEFT JOIN
		nano_command_results ncr ON ncr.command_uuid = hihsi.command_uuid
	INNER JOIN
		in_house_apps iha ON hihsi.in_house_app_id = iha.id
	WHERE
		-- selfServiceFilter
		%s
		hihsi.rn = 1 AND
		iha.global_or_team_id = :global_or_team_id AND
		-- a queued upcoming install supersedes history; checked on the winner
		-- only since it depends solely on the app, not the row
		NOT EXISTS (
			SELECT 1
			FROM
				upcoming_activities ua
			INNER JOIN
				in_house_app_upcoming_activities ihua ON ua.id = ihua.upcoming_activity_id
			WHERE
				ua.host_id = hihsi.host_id AND
				ihua.in_house_app_id = hihsi.in_house_app_id AND
				ua.activity_type = 'in_house_app_install'
		)
)
`, selfServiceFilter, inHouseAppHostStatusNamedQuery("hihsi", "ncr", "status"), selfServiceFilter)

	installsStmt, args, err := sqlx.Named(installsStmt, map[string]any{
		"host_id":                   hostID,
		"global_or_team_id":         globalOrTeamID,
		"software_status_installed": fleet.SoftwareInstalled,
		"mdm_status_acknowledged":   fleet.MDMAppleStatusAcknowledged,
		"mdm_status_error":          fleet.MDMAppleStatusError,
		"mdm_status_format_error":   fleet.MDMAppleStatusCommandFormatError,
		"software_status_failed":    fleet.SoftwareInstallFailed,
		"software_status_pending":   fleet.SoftwareInstallPending,
	})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build named query for host in-house installs")
	}
	var installs []*hostSoftware
	err = sqlx.SelectContext(ctx, ds.reader(ctx), &installs, installsStmt, args...)
	if err != nil {
		return nil, err
	}

	return installs, nil
}

func hostInstalledVpps(ds *Datastore, ctx context.Context, hostID uint, globalOrTeamID uint) ([]*hostSoftware, error) {
	vppInstalledStmt := `
		SELECT
			vpp_apps.title_id AS id,
			hvsi.command_uuid AS last_install_install_uuid,
			hvsi.created_at AS last_install_installed_at,
			vpp_apps.adam_id AS vpp_app_adam_id,
			vpp_apps.latest_version AS vpp_app_version,
			vpp_apps.platform as vpp_app_platform,
			NULLIF(vpp_apps.icon_url, '') as vpp_app_icon_url,
			vpp_apps_teams.self_service AS vpp_app_self_service,
			'installed' AS status
		FROM
			host_vpp_software_installs hvsi
		INNER JOIN
			vpp_apps ON hvsi.adam_id = vpp_apps.adam_id AND hvsi.platform = vpp_apps.platform
		INNER JOIN
			-- use the install's version when it's on the host's fleet, else the first-added version there, such as for installs of a deleted version or from another fleet
			vpp_apps_teams ON vpp_apps_teams.id = (
				SELECT vat_fleet.id FROM vpp_apps_teams vat_fleet
				WHERE vat_fleet.adam_id = hvsi.adam_id AND vat_fleet.platform = hvsi.platform AND vat_fleet.global_or_team_id = ?
				ORDER BY vat_fleet.id <=> hvsi.vpp_app_team_id DESC, vat_fleet.id
				LIMIT 1
			)
		WHERE
			hvsi.host_id = ?

		UNION ALL

		-- Microsoft Store apps installed by Fleet
		SELECT
			vpp_apps.title_id AS id,
			hsi.execution_id AS last_install_install_uuid,
			hsi.created_at AS last_install_installed_at,
			vpp_apps.adam_id AS vpp_app_adam_id,
			vpp_apps.latest_version AS vpp_app_version,
			vpp_apps.platform as vpp_app_platform,
			NULLIF(vpp_apps.icon_url, '') as vpp_app_icon_url,
			vpp_apps_teams.self_service AS vpp_app_self_service,
			'installed' AS status
		FROM
			host_software_installs hsi
		INNER JOIN
			-- by title, so installs of a deleted version still count
			vpp_apps ON vpp_apps.title_id = hsi.software_title_id AND vpp_apps.platform = 'windows'
		INNER JOIN
			vpp_apps_teams ON vpp_apps_teams.id = (
				SELECT vat_fleet.id FROM vpp_apps_teams vat_fleet
				WHERE vat_fleet.adam_id = vpp_apps.adam_id AND vat_fleet.platform = vpp_apps.platform AND vat_fleet.global_or_team_id = ?
				ORDER BY vat_fleet.id <=> hsi.vpp_app_team_id DESC, vat_fleet.id
				LIMIT 1
			)
		WHERE
			hsi.host_id = ? AND
			hsi.software_installer_id IS NULL AND
			hsi.vpp_app_team_id IS NOT NULL AND
			hsi.uninstall = 0 AND
			hsi.status = 'installed' AND
			hsi.removed = 0 AND hsi.canceled = 0 AND hsi.host_deleted_at IS NULL
	`
	var vppInstalled []*hostSoftware
	err := sqlx.SelectContext(ctx, ds.reader(ctx), &vppInstalled, vppInstalledStmt, globalOrTeamID, hostID, globalOrTeamID, hostID)
	if err != nil {
		return nil, err
	}

	return vppInstalled, nil
}

func hostInstalledInHouses(ds *Datastore, ctx context.Context, hostID uint) ([]*hostSoftware, error) {
	installedStmt := `
		SELECT
			iha.title_id AS id,
			hihsi.command_uuid AS last_install_install_uuid,
			hihsi.created_at AS last_install_installed_at,
			iha.id AS in_house_app_id,
			iha.filename AS in_house_app_name,
			iha.version AS in_house_app_version,
			iha.platform as in_house_app_platform,
			iha.self_service AS in_house_app_self_service,
			'installed' AS status
		FROM
			host_in_house_software_installs hihsi
		INNER JOIN
			in_house_apps iha ON hihsi.in_house_app_id = iha.id
		WHERE
			hihsi.host_id = ?
	`
	var installed []*hostSoftware
	err := sqlx.SelectContext(ctx, ds.reader(ctx), &installed, installedStmt, hostID)
	if err != nil {
		return nil, err
	}

	return installed, nil
}

// hydrated is the base record from the db
// it contains most of the information we need to return back, however,
// we need to copy over the install/uninstall data from the softwareTitle we fetched
// from hostSoftwareInstalls and hostSoftwareUninstalls
func hydrateHostSoftwareRecordFromDb(hydrated *hostSoftware, softwareTitle *hostSoftware) {
	var version,
		platform string
	if hydrated.PackageVersion != nil {
		version = *hydrated.PackageVersion
	}
	if hydrated.PackagePlatform != nil {
		platform = *hydrated.PackagePlatform
	}
	hydrated.SoftwarePackage = &fleet.SoftwarePackageOrApp{
		Name:               *hydrated.PackageName,
		Version:            version,
		Platform:           platform,
		SelfService:        hydrated.PackageSelfService,
		HasUninstallScript: hydrated.PackageHasUninstallScript,
	}

	// promote the last install info to the proper destination fields
	if softwareTitle.LastInstallInstallUUID != nil && *softwareTitle.LastInstallInstallUUID != "" {
		hydrated.SoftwarePackage.LastInstall = &fleet.HostSoftwareInstall{
			InstallUUID: *softwareTitle.LastInstallInstallUUID,
		}
		if softwareTitle.LastInstallInstalledAt != nil {
			hydrated.SoftwarePackage.LastInstall.InstalledAt = *softwareTitle.LastInstallInstalledAt
		}
	}

	// promote the last uninstall info to the proper destination fields
	if softwareTitle.LastUninstallScriptExecutionID != nil && *softwareTitle.LastUninstallScriptExecutionID != "" {
		hydrated.SoftwarePackage.LastUninstall = &fleet.HostSoftwareUninstall{
			ExecutionID: *softwareTitle.LastUninstallScriptExecutionID,
		}
		if softwareTitle.LastUninstallUninstalledAt != nil {
			hydrated.SoftwarePackage.LastUninstall.UninstalledAt = *softwareTitle.LastUninstallUninstalledAt
		}
	}
}

// softwareTitleRecord is the base record, we will be modifying it
func promoteSoftwareTitleVPPApp(softwareTitleRecord *hostSoftware) {
	var version,
		platform string
	if softwareTitleRecord.VPPAppVersion != nil {
		version = *softwareTitleRecord.VPPAppVersion
	}
	if softwareTitleRecord.VPPAppPlatform != nil {
		platform = *softwareTitleRecord.VPPAppPlatform
	}
	softwareTitleRecord.AppStoreApp = &fleet.SoftwarePackageOrApp{
		AppStoreID:  *softwareTitleRecord.VPPAppAdamID,
		Version:     version,
		Platform:    platform,
		SelfService: softwareTitleRecord.VPPAppSelfService,
	}
	softwareTitleRecord.IconUrl = softwareTitleRecord.VPPAppIconURL

	// promote the last install info to the proper destination fields
	if softwareTitleRecord.LastInstallInstallUUID != nil && *softwareTitleRecord.LastInstallInstallUUID != "" {
		softwareTitleRecord.AppStoreApp.LastInstall = appStoreAppLastInstall(platform, *softwareTitleRecord.LastInstallInstallUUID)
		if softwareTitleRecord.LastInstallInstalledAt != nil {
			softwareTitleRecord.AppStoreApp.LastInstall.InstalledAt = *softwareTitleRecord.LastInstallInstalledAt
		}
	}
	// only Microsoft Store apps uninstall
	if softwareTitleRecord.LastUninstallScriptExecutionID != nil && *softwareTitleRecord.LastUninstallScriptExecutionID != "" {
		softwareTitleRecord.AppStoreApp.LastUninstall = &fleet.HostSoftwareUninstall{
			ExecutionID: *softwareTitleRecord.LastUninstallScriptExecutionID,
		}
		if softwareTitleRecord.LastUninstallUninstalledAt != nil {
			softwareTitleRecord.AppStoreApp.LastUninstall.UninstalledAt = *softwareTitleRecord.LastUninstallUninstalledAt
		}
	}
}

// appStoreAppLastInstall identifies a Microsoft Store install by its install UUID, since fleetd runs it, and other
// App Store installs by their MDM command UUID.
func appStoreAppLastInstall(platform, installUUID string) *fleet.HostSoftwareInstall {
	if platform == string(fleet.WindowsPlatform) {
		return &fleet.HostSoftwareInstall{InstallUUID: installUUID}
	}
	return &fleet.HostSoftwareInstall{CommandUUID: installUUID}
}

// softwareTitleRecord is the base record, we will be modifying it
func promoteSoftwareTitleInHouseApp(softwareTitleRecord *hostSoftware) {
	var version, platform string
	if softwareTitleRecord.InHouseAppVersion != nil {
		version = *softwareTitleRecord.InHouseAppVersion
	}
	if softwareTitleRecord.InHouseAppPlatform != nil {
		platform = *softwareTitleRecord.InHouseAppPlatform
	}
	softwareTitleRecord.SoftwarePackage = &fleet.SoftwarePackageOrApp{
		Name:        *softwareTitleRecord.InHouseAppName,
		Version:     version,
		Platform:    platform,
		SelfService: softwareTitleRecord.InHouseAppSelfService,
	}

	// promote the last install info to the proper destination fields
	if softwareTitleRecord.LastInstallInstallUUID != nil && *softwareTitleRecord.LastInstallInstallUUID != "" {
		softwareTitleRecord.SoftwarePackage.LastInstall = &fleet.HostSoftwareInstall{
			CommandUUID: *softwareTitleRecord.LastInstallInstallUUID,
		}
		if softwareTitleRecord.LastInstallInstalledAt != nil {
			softwareTitleRecord.SoftwarePackage.LastInstall.InstalledAt = *softwareTitleRecord.LastInstallInstalledAt
		}
	}
}

// softwareAllowedOrderKeys are the columns the software list may be sorted by:
// the ones it returns, so ordering can't surface a value the response omits.
// Columns are unqualified because the ordering is applied at two levels of the
// query that reach them through different aliases, and must stay bare column
// names because this path quotes them as identifiers.
var softwareAllowedOrderKeys = common_mysql.OrderKeyAllowlist{
	"id":                "id",
	"name":              "name",
	"version":           "version",
	"source":            "source",
	"bundle_identifier": "bundle_identifier",
	"extension_id":      "extension_id",
	"extension_for":     "extension_for",
	"release":           "release",
	"vendor":            "vendor",
	"arch":              "arch",
	"application_id":    "application_id",
	"upgrade_code":      "upgrade_code",
	"generated_cpe":     "generated_cpe",
}

// Sortable only when host counts are requested; that is when the query selects it.
var softwareHostCountAllowedOrderKeys = common_mysql.OrderKeyAllowlist{
	"hosts_count": "hosts_count",
}

// Sortable only when vulnerability details are included, for the same reason.
var softwareCVEAllowedOrderKeys = common_mysql.OrderKeyAllowlist{
	"cve_published":      "cve_published",
	"cvss_score":         "cvss_score",
	"epss_probability":   "epss_probability",
	"cisa_known_exploit": "cisa_known_exploit",
}

// ordersBySoftwareCVEKey reports whether any column of orderKey, which may name
// several ("name,cvss_score"), is one of softwareCVEAllowedOrderKeys.
func ordersBySoftwareCVEKey(orderKey string) bool {
	for key := range strings.SplitSeq(orderKey, ",") {
		if _, ok := softwareCVEAllowedOrderKeys[strings.TrimSpace(key)]; ok {
			return true
		}
	}
	return false
}

// softwareOrderKeys may return one of the package-level maps above, so the
// result must not be modified.
func softwareOrderKeys(opts fleet.SoftwareListOptions) common_mysql.OrderKeyAllowlist {
	if !opts.IncludeCVEScores && !opts.WithHostCounts {
		return softwareAllowedOrderKeys
	}
	keys := make(common_mysql.OrderKeyAllowlist,
		len(softwareAllowedOrderKeys)+len(softwareCVEAllowedOrderKeys)+len(softwareHostCountAllowedOrderKeys))
	maps.Copy(keys, softwareAllowedOrderKeys)
	if opts.IncludeCVEScores {
		maps.Copy(keys, softwareCVEAllowedOrderKeys)
	}
	if opts.WithHostCounts {
		maps.Copy(keys, softwareHostCountAllowedOrderKeys)
	}
	return keys
}

// hostSoftwareAllowedOrderKeys is minimal: the service layer pins OrderKey to "name".
// "source" is included for test determinism (used as the secondary order key in tests).
// "name" uses COALESCE(NULLIF(...)) so that a custom display name (when set) is used
// for sorting, falling back to the software title name (often an installer filename).
var hostSoftwareAllowedOrderKeys = common_mysql.OrderKeyAllowlist{
	"name":   "COALESCE(NULLIF(stdn.display_name, ''), combined_results.name)",
	"source": "combined_results.source",
}

// hostSoftwarePageTitleIDs returns the distinct title IDs on a page of the host software list that
// belong to one of the given ID sets.
func hostSoftwarePageTitleIDs(page []*hostSoftware, idSets ...[]uint) []uint {
	allowed := make(map[uint]struct{})
	for _, ids := range idSets {
		for _, id := range ids {
			allowed[id] = struct{}{}
		}
	}
	seen := make(map[uint]struct{}, len(page))
	titleIDs := make([]uint, 0, len(page))
	for _, title := range page {
		if title == nil {
			continue
		}
		if _, ok := allowed[title.ID]; !ok {
			continue
		}
		if _, ok := seen[title.ID]; !ok {
			seen[title.ID] = struct{}{}
			titleIDs = append(titleIDs, title.ID)
		}
	}
	return titleIDs
}

// setHostSoftwareVersionVulnerabilities loads the CVEs of the installed versions listed on the given
// titles, so only the returned page is looked up rather than the host's whole inventory.
func (ds *Datastore) setHostSoftwareVersionVulnerabilities(ctx context.Context, titles []*hostSoftware) error {
	var softwareIDs []uint
	for _, title := range titles {
		if title == nil {
			continue
		}
		for _, version := range title.InstalledVersions {
			softwareIDs = append(softwareIDs, version.SoftwareID)
		}
	}
	if len(softwareIDs) == 0 {
		return nil
	}

	stmt, args, err := sqlx.In(`
		SELECT
			software_id,
			cve
		FROM
			software_cve
		WHERE
			software_id IN (?)
		ORDER BY
			software_id, cve
	`, softwareIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "building query args to list cves")
	}
	var softwareCVEs []struct {
		SoftwareID uint   `db:"software_id"`
		CVE        string `db:"cve"`
	}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &softwareCVEs, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "list software cves")
	}
	vulnerabilitiesBySoftwareID := make(map[uint][]string)
	for _, cve := range softwareCVEs {
		vulnerabilitiesBySoftwareID[cve.SoftwareID] = append(vulnerabilitiesBySoftwareID[cve.SoftwareID], cve.CVE)
	}
	for _, title := range titles {
		if title == nil {
			continue
		}
		for _, version := range title.InstalledVersions {
			version.Vulnerabilities = vulnerabilitiesBySoftwareID[version.SoftwareID]
		}
	}
	return nil
}

// hostSoftwareTitleAssembler accumulates and de-duplicates host software title records
// produced by ListHostSoftware. Its addRecord method holds the per-row merging logic
// extracted from the main function so the CFG block count stays under nilaway's limit.
type hostSoftwareTitleAssembler struct {
	bySoftwareID               map[uint]*hostSoftware
	bySoftwareTitleID          map[uint]*hostSoftware
	byVPPAdamID                map[string]*hostSoftware
	byInHouseID                map[uint]*hostSoftware
	hostVPPInstalledTitles     map[uint]*hostSoftware
	hostInHouseInstalledTitles map[uint]*hostSoftware
	hostInstalledSoftwareSet   map[uint]*hostSoftware
	filteredBySoftwareTitleID  map[uint]*hostSoftware
	filteredByVPPAdamID        map[string]*hostSoftware
	filteredByInHouseID        map[uint]*hostSoftware
	installedPathBySoftwareId  map[uint][]string
	pathSignatureInformation   map[uint][]fleet.PathSignatureInformation
	policiesBySoftwareTitleId  map[uint][]fleet.AutomaticInstallPolicy
	iconsBySoftwareTitleID     map[uint]fleet.SoftwareTitleIcon
	displayNames               map[uint]string
	// inventoryIDsByTitleID holds the host's software IDs per title, in ID order. Set only when the
	// listing statement skipped the software join and returned no version lists.
	inventoryIDsByTitleID map[uint][]uint

	indexOfSoftwareTitle map[uint]uint
	deduplicatedList     []*hostSoftware
}

func (a *hostSoftwareTitleAssembler) addRecord(
	ctx context.Context,
	ds *Datastore,
	host *fleet.Host,
	teamID uint,
	softwareTitleRecord *hostSoftware,
) {
	softwareTitle := a.bySoftwareTitleID[softwareTitleRecord.ID]
	inventoriedVPPApp := a.hostVPPInstalledTitles[softwareTitleRecord.ID]
	inventoriedInHouseApp := a.hostInHouseInstalledTitles[softwareTitleRecord.ID]

	// Installed versions are filled from the host's inventory in bySoftwareID; the statement only
	// says which software IDs matched. Host-reported values are never joined into strings, which
	// MySQL truncates at group_concat_max_len and which break on commas inside a value.
	var softwareIDs []uint
	seen := make(map[uint]struct{})
	addSoftwareID := func(id uint) {
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			softwareIDs = append(softwareIDs, id)
		}
	}
	if softwareTitleRecord.SoftwareIDList != nil {
		for idStr := range strings.SplitSeq(*softwareTitleRecord.SoftwareIDList, ",") {
			id, err := strconv.ParseUint(idStr, 10, 32)
			if err != nil {
				continue
			}
			// A truncated list can end in a partial ID that names another title's software.
			if s, ok := a.bySoftwareID[uint(id)]; ok && s.ID == softwareTitleRecord.ID {
				addSoftwareID(uint(id))
			}
		}
	}
	// App Store and in-house rows never carry the host's versions.
	if softwareTitleRecord.VPPAppAdamIDList == nil && softwareTitleRecord.InHouseAppIDList == nil {
		for _, softwareID := range a.inventoryIDsByTitleID[softwareTitleRecord.ID] {
			addSoftwareID(softwareID)
		}
	}
	// Software installed through a package, App Store app or in-house app is listed even when the
	// statement's filters left it out.
	for _, installed := range []*hostSoftware{softwareTitle, inventoriedVPPApp, inventoriedInHouseApp} {
		if installed != nil && installed.SoftwareID != nil {
			if _, ok := a.hostInstalledSoftwareSet[*installed.SoftwareID]; ok {
				addSoftwareID(*installed.SoftwareID)
			}
		}
	}

	for _, softwareID := range softwareIDs {
		software, ok := a.bySoftwareID[softwareID]
		if !ok {
			continue
		}
		version := &fleet.HostSoftwareInstalledVersion{
			Version:          ptr.ValOrZero(software.Version),
			BundleIdentifier: ptr.ValOrZero(software.BundleIdentifier),
			Source:           ptr.ValOrZero(software.SoftwareSource),
			Release:          ptr.ValOrZero(software.SoftwareRelease),
			LastOpenedAt:     software.LastOpenedAt,
			SoftwareID:       softwareID,
			SoftwareTitleID:  softwareTitleRecord.ID,
			InstalledPaths:   a.installedPathBySoftwareId[softwareID],
		}

		// Only sources that report signature information are listed; every other
		// source has installed path rows with empty hashes.
		if version.Source == "apps" || version.Source == "homebrew_packages" {
			version.SignatureInformation = a.pathSignatureInformation[softwareID]
		}

		if storedIndex, ok := a.indexOfSoftwareTitle[softwareTitleRecord.ID]; ok {
			a.deduplicatedList[storedIndex].InstalledVersions = append(a.deduplicatedList[storedIndex].InstalledVersions, version)
		} else {
			softwareTitleRecord.InstalledVersions = append(softwareTitleRecord.InstalledVersions, version)
		}
	}

	if softwareTitleRecord.VPPAppAdamIDList != nil {
		vppAppAdamIDList := strings.Split(*softwareTitleRecord.VPPAppAdamIDList, ",")
		vppAppSelfServiceList := strings.Split(*softwareTitleRecord.VPPAppSelfServiceList, ",")
		vppAppVersionList := strings.Split(*softwareTitleRecord.VPPAppVersionList, ",")
		vppAppPlatformList := strings.Split(*softwareTitleRecord.VPPAppPlatformList, ",")
		vppAppIconURLList := strings.Split(*softwareTitleRecord.VPPAppIconUrlList, ",")

		if storedIndex, ok := a.indexOfSoftwareTitle[softwareTitleRecord.ID]; ok {
			softwareTitleRecord = a.deduplicatedList[storedIndex]
		}

		for index, vppAppAdamIdStr := range vppAppAdamIDList {
			if vppAppAdamIdStr != "" {
				softwareTitle = a.byVPPAdamID[vppAppAdamIdStr]
				softwareTitleRecord.VPPAppAdamID = &vppAppAdamIdStr
			}

			vppAppSelfService := vppAppSelfServiceList[index]
			if vppAppSelfService != "" {
				if vppAppSelfService == "1" {
					softwareTitleRecord.VPPAppSelfService = new(true)
				} else {
					softwareTitleRecord.VPPAppSelfService = new(false)
				}
			}

			vppAppVersion := vppAppVersionList[index]
			if vppAppVersion != "" {
				softwareTitleRecord.VPPAppVersion = &vppAppVersion
			}

			vppAppPlatform := vppAppPlatformList[index]
			if vppAppPlatform != "" {
				softwareTitleRecord.VPPAppPlatform = &vppAppPlatform
			}
			VPPAppIconURL := vppAppIconURLList[index]
			if VPPAppIconURL != "" {
				softwareTitleRecord.VPPAppIconURL = &VPPAppIconURL
			}
		}
	}

	if softwareTitleRecord.InHouseAppIDList != nil {
		inHouseAppIDList := strings.Split(*softwareTitleRecord.InHouseAppIDList, ",")
		inHouseAppVersionList := strings.Split(*softwareTitleRecord.InHouseAppVersionList, ",")
		inHouseAppPlatformList := strings.Split(*softwareTitleRecord.InHouseAppPlatformList, ",")
		inHouseAppNameList := strings.Split(*softwareTitleRecord.InHouseAppNameList, ",")
		inHouseAppSelfServiceList := strings.Split(*softwareTitleRecord.InHouseAppSelfServiceList, ",")

		if storedIndex, ok := a.indexOfSoftwareTitle[softwareTitleRecord.ID]; ok {
			softwareTitleRecord = a.deduplicatedList[storedIndex]
		}

		for index, inHouseAppIDStr := range inHouseAppIDList {
			inHouseID64, err := strconv.ParseUint(inHouseAppIDStr, 10, 32)
			if err != nil {
				continue
			}

			inHouseID := uint(inHouseID64)

			softwareTitle = a.byInHouseID[inHouseID]
			softwareTitleRecord.InHouseAppID = &inHouseID

			inHouseAppVersion := inHouseAppVersionList[index]
			if inHouseAppVersion != "" {
				softwareTitleRecord.InHouseAppVersion = &inHouseAppVersion
			}

			inHouseAppPlatform := inHouseAppPlatformList[index]
			if inHouseAppPlatform != "" {
				softwareTitleRecord.InHouseAppPlatform = &inHouseAppPlatform
			}
			inHouseAppName := inHouseAppNameList[index]
			if inHouseAppName != "" {
				softwareTitleRecord.InHouseAppName = &inHouseAppName
			}
			inHouseAppSelfService := inHouseAppSelfServiceList[index]
			if inHouseAppSelfService != "" {
				if inHouseAppSelfService == "1" {
					softwareTitleRecord.InHouseAppSelfService = new(true)
				} else {
					softwareTitleRecord.InHouseAppSelfService = new(false)
				}
			}
		}
	}

	if storedIndex, ok := a.indexOfSoftwareTitle[softwareTitleRecord.ID]; ok {
		softwareTitleRecord = a.deduplicatedList[storedIndex]
	}

	// Merge the data of `software title` into `softwareTitleRecord`
	// We should try to move as much of these attributes into the `stmt` query
	if softwareTitle != nil {
		softwareTitleRecord.Status = softwareTitle.Status
		softwareTitleRecord.SkippedInstall = softwareTitle.SkippedInstall
		softwareTitleRecord.LastInstallInstallUUID = softwareTitle.LastInstallInstallUUID
		softwareTitleRecord.LastInstallInstalledAt = softwareTitle.LastInstallInstalledAt
		softwareTitleRecord.LastUninstallScriptExecutionID = softwareTitle.LastUninstallScriptExecutionID
		softwareTitleRecord.LastUninstallUninstalledAt = softwareTitle.LastUninstallUninstalledAt
		if softwareTitle.PackageSelfService != nil {
			softwareTitleRecord.PackageSelfService = softwareTitle.PackageSelfService
		}
	}

	// promote the package name and version to the proper destination fields
	if softwareTitleRecord.PackageName != nil {
		if _, ok := a.filteredBySoftwareTitleID[softwareTitleRecord.ID]; ok {
			hydrateHostSoftwareRecordFromDb(softwareTitleRecord, softwareTitle)
		}
	}
	// Here and below: populate LastInstall for software packages, VPP apps, and in-house apps
	// even if installer is out of scope so failed install attempts show the execution ID for viewing details.
	if softwareTitleRecord.SoftwarePackage != nil && softwareTitleRecord.SoftwarePackage.LastInstall == nil {
		if softwareTitle != nil && softwareTitle.LastInstallInstallUUID != nil && *softwareTitle.LastInstallInstallUUID != "" {
			softwareTitleRecord.SoftwarePackage.LastInstall = &fleet.HostSoftwareInstall{
				InstallUUID: *softwareTitle.LastInstallInstallUUID,
			}
			if softwareTitle.LastInstallInstalledAt != nil {
				softwareTitleRecord.SoftwarePackage.LastInstall.InstalledAt = *softwareTitle.LastInstallInstalledAt
			}
		}
	}
	// Populate LastUninstall for software packages even if installer is out of scope.
	if softwareTitleRecord.SoftwarePackage != nil && softwareTitleRecord.SoftwarePackage.LastUninstall == nil {
		if softwareTitle != nil && softwareTitle.LastUninstallScriptExecutionID != nil && *softwareTitle.LastUninstallScriptExecutionID != "" {
			softwareTitleRecord.SoftwarePackage.LastUninstall = &fleet.HostSoftwareUninstall{
				ExecutionID: *softwareTitle.LastUninstallScriptExecutionID,
			}
			if softwareTitle.LastUninstallUninstalledAt != nil {
				softwareTitleRecord.SoftwarePackage.LastUninstall.UninstalledAt = *softwareTitle.LastUninstallUninstalledAt
			}
		}
	}

	// This happens when there is a software installed on the host but it is also a vpp record, so we want
	// to grab the vpp data from the installed vpp record and merge it onto the software record
	if installedVppRecord, ok := a.hostVPPInstalledTitles[softwareTitleRecord.ID]; ok {
		softwareTitleRecord.VPPAppAdamID = installedVppRecord.VPPAppAdamID
		softwareTitleRecord.VPPAppVersion = installedVppRecord.VPPAppVersion
		softwareTitleRecord.VPPAppPlatform = installedVppRecord.VPPAppPlatform
		softwareTitleRecord.VPPAppIconURL = installedVppRecord.VPPAppIconURL
		softwareTitleRecord.VPPAppSelfService = installedVppRecord.VPPAppSelfService
	}
	// promote the VPP app id and version to the proper destination fields
	if softwareTitleRecord.VPPAppAdamID != nil {
		if _, ok := a.filteredByVPPAdamID[*softwareTitleRecord.VPPAppAdamID]; ok {
			promoteSoftwareTitleVPPApp(softwareTitleRecord)
		}
	}
	if softwareTitleRecord.AppStoreApp != nil && softwareTitleRecord.AppStoreApp.LastInstall == nil {
		if softwareTitle != nil && softwareTitle.LastInstallInstallUUID != nil && *softwareTitle.LastInstallInstallUUID != "" {
			softwareTitleRecord.AppStoreApp.LastInstall = appStoreAppLastInstall(softwareTitleRecord.AppStoreApp.Platform, *softwareTitle.LastInstallInstallUUID)
			if softwareTitle.LastInstallInstalledAt != nil {
				softwareTitleRecord.AppStoreApp.LastInstall.InstalledAt = *softwareTitle.LastInstallInstalledAt
			}
		}
	}

	// This happens when there is a software installed on the host but it is
	// also an in-house record, so we want to grab the in-house data from the
	// installed record and merge it onto the software record
	if installedInHouseRecord, ok := a.hostInHouseInstalledTitles[softwareTitleRecord.ID]; ok {
		softwareTitleRecord.InHouseAppID = installedInHouseRecord.InHouseAppID
		softwareTitleRecord.InHouseAppName = installedInHouseRecord.InHouseAppName
		softwareTitleRecord.InHouseAppVersion = installedInHouseRecord.InHouseAppVersion
		softwareTitleRecord.InHouseAppPlatform = installedInHouseRecord.InHouseAppPlatform
		softwareTitleRecord.InHouseAppSelfService = installedInHouseRecord.InHouseAppSelfService
	}
	// promote the in-house app id and version to the proper destination fields
	if softwareTitleRecord.InHouseAppID != nil {
		if _, ok := a.filteredByInHouseID[*softwareTitleRecord.InHouseAppID]; ok {
			promoteSoftwareTitleInHouseApp(softwareTitleRecord)
		}
	}
	// N.b., in-house apps use SoftwarePackage struct with CommandUUID.
	if softwareTitleRecord.SoftwarePackage != nil && softwareTitleRecord.InHouseAppID != nil && softwareTitleRecord.SoftwarePackage.LastInstall == nil {
		if softwareTitle != nil && softwareTitle.LastInstallInstallUUID != nil && *softwareTitle.LastInstallInstallUUID != "" {
			softwareTitleRecord.SoftwarePackage.LastInstall = &fleet.HostSoftwareInstall{
				CommandUUID: *softwareTitle.LastInstallInstallUUID,
			}
			if softwareTitle.LastInstallInstalledAt != nil {
				softwareTitleRecord.SoftwarePackage.LastInstall.InstalledAt = *softwareTitle.LastInstallInstalledAt
			}
		}
	}

	// NOTE: in-house apps do not support automatic install policies at the moment
	if policies, ok := a.policiesBySoftwareTitleId[softwareTitleRecord.ID]; ok {
		switch {
		case softwareTitleRecord.AppStoreApp != nil:
			softwareTitleRecord.AppStoreApp.AutomaticInstallPolicies = policies
		case softwareTitleRecord.SoftwarePackage != nil:
			softwareTitleRecord.SoftwarePackage.AutomaticInstallPolicies = policies
		default:
			ds.logger.WarnContext(
				ctx, "software title record should have an associated VPP application or software package",
				"fleet_id", teamID,
				"host_id", host.ID,
				"software_title_id", softwareTitleRecord.ID,
			)
		}
	}

	if icon, ok := a.iconsBySoftwareTitleID[softwareTitleRecord.ID]; ok {
		iconURL := icon.IconUrl()
		softwareTitleRecord.IconUrl = &iconURL
	}

	if displayName, ok := a.displayNames[softwareTitleRecord.ID]; ok {
		softwareTitleRecord.DisplayName = displayName
	}

	if _, ok := a.indexOfSoftwareTitle[softwareTitleRecord.ID]; !ok {
		a.indexOfSoftwareTitle[softwareTitleRecord.ID] = uint(len(a.deduplicatedList))
		a.deduplicatedList = append(a.deduplicatedList, softwareTitleRecord)
	}
}

// filterOutOfScopeFailedHostSoftwareInstalls drops titles the host is out of scope for and not
// osquery-reporting as installed, whose status is a failed install, so a stale failed attempt on a
// title the host can no longer install doesn't linger. For a multi-package title the Status read
// here is the provisional per-title value (the first-added installer with a record, ordered by the
// query): out-of-scope titles are never pinned by applyResolvedInstallerStatus, so the prune
// deliberately reflects the first-added installer's outcome. Non-failed out-of-scope titles are kept.
// Maps are mutated in place.
func filterOutOfScopeFailedHostSoftwareInstalls(
	bySoftwareTitleID map[uint]*hostSoftware,
	byVPPAdamID map[string]*hostSoftware,
	byInHouseID map[uint]*hostSoftware,
	hostInstalledSoftwareTitleSet map[uint]struct{},
	filteredBySoftwareTitleID map[uint]*hostSoftware,
	filteredByVPPAdamID map[string]*hostSoftware,
	filteredByInHouseID map[uint]*hostSoftware,
) {
	for titleID, st := range bySoftwareTitleID {
		if st.InstallerID != nil {
			if _, isInstalled := hostInstalledSoftwareTitleSet[titleID]; !isInstalled {
				if st.Status != nil && *st.Status == fleet.SoftwareInstallFailed {
					if _, inScope := filteredBySoftwareTitleID[titleID]; !inScope {
						delete(bySoftwareTitleID, titleID)
					}
				}
			}
		}
	}
	for adamID, st := range byVPPAdamID {
		if _, isInstalled := hostInstalledSoftwareTitleSet[st.ID]; !isInstalled {
			if st.Status != nil && *st.Status == fleet.SoftwareInstallFailed {
				if _, inScope := filteredByVPPAdamID[adamID]; !inScope {
					delete(byVPPAdamID, adamID)
				}
			}
		}
	}
	for appID, st := range byInHouseID {
		if _, isInstalled := hostInstalledSoftwareTitleSet[st.ID]; !isInstalled {
			if st.Status != nil && *st.Status == fleet.SoftwareInstallFailed {
				if _, inScope := filteredByInHouseID[appID]; !inScope {
					delete(byInHouseID, appID)
				}
			}
		}
	}
}

// filterSelfServiceOutOfScopeHostSoftware drops self-service titles that a scope filter excluded from the inventory maps. Self
// service impacts inventory: when a software title is excluded because of a filter, it should be excluded from the inventory as
// well, because we cannot "reinstall" it on the self service page. Only titles flagged self-service are considered; the rest are
// left alone. Callers apply this only when opts.SelfServiceOnly is set. Maps are mutated in place.
func filterSelfServiceOutOfScopeHostSoftware(
	bySoftwareTitleID map[uint]*hostSoftware,
	byVPPAdamID map[string]*hostSoftware,
	byInHouseID map[uint]*hostSoftware,
	filteredBySoftwareTitleID map[uint]*hostSoftware,
	filteredByVPPAdamID map[string]*hostSoftware,
	filteredByInHouseID map[uint]*hostSoftware,
) {
	for _, software := range bySoftwareTitleID {
		if software.PackageSelfService != nil && *software.PackageSelfService {
			if filteredBySoftwareTitleID[software.ID] == nil {
				// remove the software title from bySoftwareTitleID
				delete(bySoftwareTitleID, software.ID)
			}
		}
	}
	for vppAppAdamID, software := range byVPPAdamID {
		if software.VPPAppSelfService != nil && *software.VPPAppSelfService {
			if filteredByVPPAdamID[vppAppAdamID] == nil {
				// remove the software title from byVPPAdamID
				delete(byVPPAdamID, vppAppAdamID)
			}
		}
	}
	for inHouseID, software := range byInHouseID {
		if software.InHouseAppSelfService != nil && *software.InHouseAppSelfService {
			if filteredByInHouseID[inHouseID] == nil {
				// remove the software title from byInHouseID
				delete(byInHouseID, inHouseID)
			}
		}
	}
}

// filterHostSoftwareToMacOSApplications drops every title the host isn't reporting under the macOS /Applications folder
// (see macOSApplicationsFolderTitleIDs). Callers apply this only for macOS hosts with opts.MacOSApplicationsOnly set.
// Pruning the in-memory maps (rather than the SQL) keeps the count and main queries consistent and applies uniformly
// across software, VPP, and in-house apps. Maps are mutated in place.
// pruneHostSoftwareByFilters applies the macOS /Applications, type and AI tool filters by pruning
// the in-memory maps rather than the SQL, which keeps the count and main queries consistent and
// applies uniformly across software, VPP, and in-house apps. The /Applications filter is ignored
// for non-macOS hosts.
func (ds *Datastore) pruneHostSoftwareByFilters(
	ctx context.Context,
	host *fleet.Host,
	opts fleet.HostSoftwareTitleListOptions,
	bySoftwareTitleID map[uint]*hostSoftware,
	bySoftwareID map[uint]*hostSoftware,
	byVPPAdamID map[string]*hostSoftware,
	byInHouseID map[uint]*hostSoftware,
) error {
	if opts.MacOSApplicationsOnly && fleet.IsMacOSPlatform(host.Platform) {
		if err := ds.filterHostSoftwareToMacOSApplications(ctx, host.ID, bySoftwareTitleID, bySoftwareID,
			byVPPAdamID, byInHouseID); err != nil {
			return err
		}
	}
	if len(opts.TypeFilter) > 0 {
		if err := ds.filterHostSoftwareByType(ctx, opts.TypeFilter, bySoftwareTitleID, bySoftwareID,
			byVPPAdamID, byInHouseID); err != nil {
			return err
		}
	}
	if opts.AITool {
		if err := ds.filterHostSoftwareToAITools(ctx, bySoftwareTitleID, bySoftwareID, byVPPAdamID, byInHouseID); err != nil {
			return err
		}
	}
	return nil
}

func (ds *Datastore) filterHostSoftwareToMacOSApplications(
	ctx context.Context,
	hostID uint,
	bySoftwareTitleID map[uint]*hostSoftware,
	bySoftwareID map[uint]*hostSoftware,
	byVPPAdamID map[string]*hostSoftware,
	byInHouseID map[uint]*hostSoftware,
) error {
	qualifyingTitleIDs, err := ds.macOSApplicationsFolderTitleIDs(ctx, hostID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "filter macos applications")
	}
	pruneHostSoftwareToTitles(qualifyingTitleIDs, bySoftwareTitleID, bySoftwareID, byVPPAdamID, byInHouseID)
	return nil
}

// pruneHostSoftwareToTitles deletes every entry whose title isn't in keep. bySoftwareID, byVPPAdamID and
// byInHouseID are keyed by other IDs but their entries carry the title ID.
func pruneHostSoftwareToTitles(
	keep map[uint]struct{},
	bySoftwareTitleID map[uint]*hostSoftware,
	bySoftwareID map[uint]*hostSoftware,
	byVPPAdamID map[string]*hostSoftware,
	byInHouseID map[uint]*hostSoftware,
) {
	for titleID := range bySoftwareTitleID {
		if _, ok := keep[titleID]; !ok {
			delete(bySoftwareTitleID, titleID)
		}
	}
	deleteHostSoftwareNotInTitles(bySoftwareID, keep)
	deleteHostSoftwareNotInTitles(byVPPAdamID, keep)
	deleteHostSoftwareNotInTitles(byInHouseID, keep)
}

// hostSoftwareTitleIDs returns the title IDs of every entry in the host software maps.
func hostSoftwareTitleIDs(
	bySoftwareTitleID map[uint]*hostSoftware,
	bySoftwareID map[uint]*hostSoftware,
	byVPPAdamID map[string]*hostSoftware,
	byInHouseID map[uint]*hostSoftware,
) map[uint]struct{} {
	titleIDs := make(map[uint]struct{}, len(bySoftwareTitleID))
	for titleID := range bySoftwareTitleID {
		titleIDs[titleID] = struct{}{}
	}
	for _, m := range []map[uint]*hostSoftware{bySoftwareID, byInHouseID} {
		for _, s := range m {
			titleIDs[s.ID] = struct{}{}
		}
	}
	for _, s := range byVPPAdamID {
		titleIDs[s.ID] = struct{}{}
	}
	return titleIDs
}

// filterHostSoftwareToAITools drops every title without a software row flagged as an AI tool. Like
// filterHostSoftwareByType, it prunes the in-memory maps so the count and main queries stay
// consistent. Maps are mutated in place.
func (ds *Datastore) filterHostSoftwareToAITools(
	ctx context.Context,
	bySoftwareTitleID map[uint]*hostSoftware,
	bySoftwareID map[uint]*hostSoftware,
	byVPPAdamID map[string]*hostSoftware,
	byInHouseID map[uint]*hostSoftware,
) error {
	titleIDs := hostSoftwareTitleIDs(bySoftwareTitleID, bySoftwareID, byVPPAdamID, byInHouseID)
	qualifying, err := ds.aiToolTitleIDs(ctx, ds.reader(ctx), slices.Collect(maps.Keys(titleIDs)))
	if err != nil {
		return ctxerr.Wrap(ctx, err, "filter host software to ai tools")
	}
	pruneHostSoftwareToTitles(qualifying, bySoftwareTitleID, bySoftwareID, byVPPAdamID, byInHouseID)
	return nil
}

// deleteHostSoftwareNotInTitles deletes the entries whose title ID isn't in keep.
func deleteHostSoftwareNotInTitles[K comparable](m map[K]*hostSoftware, keep map[uint]struct{}) {
	maps.DeleteFunc(m, func(_ K, s *hostSoftware) bool {
		_, ok := keep[s.ID]
		return !ok
	})
}

// filterHostSoftwareByType drops every title that doesn't match the type filter. Like
// filterHostSoftwareToMacOSApplications, it prunes the in-memory maps so the count and main queries stay
// consistent. It matches on software_titles because available-for-install titles have no software row.
// Maps are mutated in place.
func (ds *Datastore) filterHostSoftwareByType(
	ctx context.Context,
	filter fleet.SoftwareTypeFilter,
	bySoftwareTitleID map[uint]*hostSoftware,
	bySoftwareID map[uint]*hostSoftware,
	byVPPAdamID map[string]*hostSoftware,
	byInHouseID map[uint]*hostSoftware,
) error {
	titleIDs := hostSoftwareTitleIDs(bySoftwareTitleID, bySoftwareID, byVPPAdamID, byInHouseID)

	qualifying := make(map[uint]struct{}, len(titleIDs))
	if len(titleIDs) > 0 {
		filterSQL, filterArgs := softwareTypeFilterSQL(filter, "st")
		stmt, args, err := sqlx.In(`SELECT st.id FROM software_titles st WHERE st.id IN (?) AND `+filterSQL,
			append([]any{slices.Collect(maps.Keys(titleIDs))}, filterArgs...)...)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build filter host software by type query")
		}
		var ids []uint
		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &ids, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "filter host software by type")
		}
		for _, id := range ids {
			qualifying[id] = struct{}{}
		}
	}

	pruneHostSoftwareToTitles(qualifying, bySoftwareTitleID, bySoftwareID, byVPPAdamID, byInHouseID)
	return nil
}

// mergeInstallDataByInstaller records the most recent install for a title's specific installer,
// keyed by (title id, installer id). Keeping install data per installer (rather than collapsing to
// one row per title) is what lets ListHostSoftware later surface the install belonging to the
// resolved (displayed) installer instead of an arbitrary sibling's. No-op when the row has no
// installer (e.g. an inactive installer with no active replacement).
func mergeInstallDataByInstaller(installDataByTitleInstaller map[uint]map[uint]*hostSoftware, s *hostSoftware) {
	if s.InstallerID == nil {
		return
	}
	byInstaller := installDataByTitleInstaller[s.ID]
	if byInstaller == nil {
		byInstaller = make(map[uint]*hostSoftware)
		installDataByTitleInstaller[s.ID] = byInstaller
	}
	existing := byInstaller[*s.InstallerID]
	if existing == nil || existing.LastInstallInstalledAt == nil ||
		(s.LastInstallInstalledAt != nil && s.LastInstallInstalledAt.After(*existing.LastInstallInstalledAt)) {
		installData := *s
		byInstaller[*s.InstallerID] = &installData
	}
}

// mergeUninstallDataByInstaller folds a title's uninstall record into the per-(title, installer)
// index built by mergeInstallDataByInstaller, so uninstall recency is evaluated against the same
// installer's install record (not across sibling installers).
func mergeUninstallDataByInstaller(installDataByTitleInstaller map[uint]map[uint]*hostSoftware, s *hostSoftware) {
	if s.InstallerID == nil {
		return
	}
	byInstaller := installDataByTitleInstaller[s.ID]
	if byInstaller == nil {
		byInstaller = make(map[uint]*hostSoftware)
		installDataByTitleInstaller[s.ID] = byInstaller
	}
	installData := byInstaller[*s.InstallerID]
	if installData == nil {
		uninstallData := *s
		byInstaller[*s.InstallerID] = &uninstallData
		return
	}
	if (installData.LastInstallInstalledAt == nil ||
		s.LastUninstallUninstalledAt != nil && s.LastUninstallUninstalledAt.After(*installData.LastInstallInstalledAt)) &&
		(installData.LastUninstallUninstalledAt == nil ||
			s.LastUninstallUninstalledAt != nil && s.LastUninstallUninstalledAt.After(*installData.LastUninstallUninstalledAt)) {
		installData.Status = s.Status
		installData.SkippedInstall = false
		installData.LastUninstallUninstalledAt = s.LastUninstallUninstalledAt
		installData.LastUninstallScriptExecutionID = s.LastUninstallScriptExecutionID
		installData.ExitCode = s.ExitCode
	}
}

// applyResolvedInstallerStatus pins each title's status/last-install/last-uninstall fields to the
// installer that ListHostSoftware resolved for display (resolvedInstallers[titleID].ID), so those
// fields describe the same installer as the shown name/version. If the resolved installer has no
// install record on the host, the fields are cleared (available) rather than borrowing a sibling
// installer's data. Only in-scope titles (those in filteredBySoftwareTitleID) are pinned: out-of-scope
// titles keep their provisional status so downstream pruning and self-service filtering still see it.
func applyResolvedInstallerStatus(
	filteredBySoftwareTitleID map[uint]*hostSoftware,
	installDataByTitleInstaller map[uint]map[uint]*hostSoftware,
	resolvedInstallers map[uint]resolvedInstaller,
) {
	for titleID, software := range filteredBySoftwareTitleID {
		resolved, ok := resolvedInstallers[titleID]
		if !ok || software == nil {
			continue
		}

		software.Status = nil
		software.SkippedInstall = false
		software.LastInstallInstalledAt = nil
		software.LastInstallInstallUUID = nil
		software.LastUninstallUninstalledAt = nil
		software.LastUninstallScriptExecutionID = nil
		software.ExitCode = nil

		installData := installDataByTitleInstaller[titleID][resolved.ID]
		if installData == nil {
			continue
		}
		software.Status = installData.Status
		software.SkippedInstall = installData.SkippedInstall
		software.LastInstallInstalledAt = installData.LastInstallInstalledAt
		software.LastInstallInstallUUID = installData.LastInstallInstallUUID
		software.LastUninstallUninstalledAt = installData.LastUninstallUninstalledAt
		software.LastUninstallScriptExecutionID = installData.LastUninstallScriptExecutionID
		software.ExitCode = installData.ExitCode
	}
}

func (ds *Datastore) ListHostSoftware(ctx context.Context, host *fleet.Host, opts fleet.HostSoftwareTitleListOptions) ([]*fleet.HostSoftwareWithInstaller, *fleet.PaginationMetadata, error) {
	if !opts.VulnerableOnly && (opts.MinimumCVSS > 0 || opts.MaximumCVSS > 0 || opts.KnownExploit) {
		return nil, nil, fleet.NewInvalidArgumentError(
			"query", "min_cvss_score, max_cvss_score, and exploit can only be provided with vulnerable=true",
		)
	}

	var globalOrTeamID uint
	if host.TeamID != nil {
		globalOrTeamID = *host.TeamID
	}

	// By default, installer platform takes care of omitting incompatible packages, but for Linux platforms the installer
	// type is a bit too broad, so we filter further here. Note that we do *not* enforce this on installations, in case
	// an admin knows that e.g. alien is installed and wants to push a package anyway. We also don't check software
	// inventory for deb/rpm to match that way; this differs from the logic we use for auto-install queries for rpm/deb
	// packages.
	incompatibleExtensions := []string{"noop"}
	if fleet.IsLinux(host.Platform) {
		if !host.PlatformSupportsDebPackages() {
			incompatibleExtensions = append(incompatibleExtensions, "deb")
		}
		if !host.PlatformSupportsRpmPackages() {
			incompatibleExtensions = append(incompatibleExtensions, "rpm")
		}
	}

	namedArgs := map[string]any{
		"host_id":                 host.ID,
		"host_platform":           host.FleetPlatform(),
		"incompatible_extensions": incompatibleExtensions,
		"global_or_team_id":       globalOrTeamID,
		"is_mdm_enrolled":         opts.IsMDMEnrolled,
		"host_label_updated_at":   host.LabelUpdatedAt,
		"avail":                   opts.OnlyAvailableForInstall,
		"self_service":            opts.SelfServiceOnly,
		"min_cvss":                opts.MinimumCVSS,
		"max_cvss":                opts.MaximumCVSS,
		"vpp_apps_platforms":      fleet.AppStoreAppsPlatforms,
		"known_exploit":           1,
	}
	var hasCVEMetaFilters bool
	if opts.KnownExploit || opts.MinimumCVSS > 0 || opts.MaximumCVSS > 0 {
		hasCVEMetaFilters = true
	}

	bySoftwareTitleID := make(map[uint]*hostSoftware)
	bySoftwareID := make(map[uint]*hostSoftware)
	installDataByTitleInstaller := make(map[uint]map[uint]*hostSoftware)

	var err error

	hostVPPAppVersionByTitleID := make(map[uint]*fleet.HostAppStoreAppVersion)
	if slices.Contains(fleet.AppStoreAppsPlatforms, fleet.InstallableDevicePlatform(host.FleetPlatform())) {
		hostVPPAppVersionByTitleID, err = ds.ListHostAppStoreAppVersions(ctx, host)
		if err != nil {
			return nil, nil, err
		}
	}
	// Join each App Store app to the one version the host gets, start the list with 0 so IN() is never empty
	hostVPPAppTeamIDs := []uint{0}
	for _, version := range hostVPPAppVersionByTitleID {
		hostVPPAppTeamIDs = append(hostVPPAppTeamIDs, version.VPPAppTeamID)
	}
	namedArgs["host_vpp_app_team_ids"] = hostVPPAppTeamIDs

	var hostSoftwareInstallsList []*hostSoftware
	if opts.OnlyAvailableForInstall || opts.IncludeAvailableForInstall {
		hostSoftwareInstallsList, err = hostSoftwareInstalls(ds, ctx, host.ID)
		if err != nil {
			return nil, nil, err
		}
		for _, s := range hostSoftwareInstallsList {
			mergeInstallDataByInstaller(installDataByTitleInstaller, s)
			// Only ensure the title is present here; its status/last-install fields are pinned to
			// the resolved installer later by applyResolvedInstallerStatus.
			if _, ok := bySoftwareTitleID[s.ID]; !ok {
				bySoftwareTitleID[s.ID] = s
			}
		}
	}

	hostSoftwareUninstalls, err := hostSoftwareUninstalls(ds, ctx, host.ID)
	uninstallQuarantineSet := make(map[uint]*hostSoftware)
	if err != nil {
		return nil, nil, err
	}
	for _, s := range hostSoftwareUninstalls {
		mergeUninstallDataByInstaller(installDataByTitleInstaller, s)
		// The Status/LastUninstall* fields written to bySoftwareTitleID below are provisional and,
		// for installer-backed titles, are superseded by applyResolvedInstallerStatus. They are kept
		// because the uninstallQuarantineSet control flow (which removes titles the host uninstalled
		// unless osquery still reports them installed) depends on this block for the
		// non-available-for-install inventory path.
		if _, ok := bySoftwareTitleID[s.ID]; !ok {
			if opts.OnlyAvailableForInstall || opts.IncludeAvailableForInstall {
				bySoftwareTitleID[s.ID] = s
			} else {
				uninstallQuarantineSet[s.ID] = s
			}
		} else if bySoftwareTitleID[s.ID].LastInstallInstalledAt == nil ||
			(s.LastUninstallUninstalledAt != nil && s.LastUninstallUninstalledAt.After(*bySoftwareTitleID[s.ID].LastInstallInstalledAt)) {

			// if the uninstall is more recent than the install, we should update the status
			bySoftwareTitleID[s.ID].Status = s.Status
			bySoftwareTitleID[s.ID].SkippedInstall = false
			bySoftwareTitleID[s.ID].LastUninstallUninstalledAt = s.LastUninstallUninstalledAt
			bySoftwareTitleID[s.ID].LastUninstallScriptExecutionID = s.LastUninstallScriptExecutionID
			bySoftwareTitleID[s.ID].ExitCode = s.ExitCode

			if !opts.OnlyAvailableForInstall && !opts.IncludeAvailableForInstall {
				uninstallQuarantineSet[s.ID] = bySoftwareTitleID[s.ID]
				delete(bySoftwareTitleID, s.ID)
			}
		}
	}

	hostInstalledSoftware, err := hostInstalledSoftware(ds, ctx, host.ID)
	if err != nil {
		return nil, nil, err
	}
	hostInstalledSoftwareTitleSet := make(map[uint]struct{})
	hostInstalledSoftwareSet := make(map[uint]*hostSoftware)
	for _, pointerToSoftware := range hostInstalledSoftware {
		s := *pointerToSoftware
		if pointerToSoftware.LastOpenedAt != nil {
			timeCopy := *pointerToSoftware.LastOpenedAt
			s.LastOpenedAt = &timeCopy
		}

		if unInstalled, ok := uninstallQuarantineSet[s.ID]; ok {
			// We have an uninstall record according to host_software_installs,
			// however, osquery says the software is installed.
			// Put it back into the set of returned software
			bySoftwareTitleID[s.ID] = unInstalled
		}

		if _, ok := bySoftwareTitleID[s.ID]; !ok {
			sCopy := s
			bySoftwareTitleID[s.ID] = &sCopy
		} else if (bySoftwareTitleID[s.ID].LastOpenedAt == nil) ||
			(s.LastOpenedAt != nil && bySoftwareTitleID[s.ID].LastOpenedAt != nil &&
				s.LastOpenedAt.After(*bySoftwareTitleID[s.ID].LastOpenedAt)) {
			existing := bySoftwareTitleID[s.ID]
			existing.LastOpenedAt = s.LastOpenedAt
		}

		hostInstalledSoftwareTitleSet[s.ID] = struct{}{}
		if s.SoftwareID != nil {
			bySoftwareID[*s.SoftwareID] = pointerToSoftware
			hostInstalledSoftwareSet[*s.SoftwareID] = pointerToSoftware
		}
	}

	hostVPPInstalls, err := hostVPPInstalls(ds, ctx, host.ID, globalOrTeamID, opts.SelfServiceOnly, opts.IsMDMEnrolled)
	if err != nil {
		return nil, nil, err
	}
	if host.FleetPlatform() == string(fleet.WindowsPlatform) {
		// Microsoft Store apps don't need MDM.
		storeInstalls, err := hostStoreAppInstalls(ds, ctx, host.ID, globalOrTeamID, opts.SelfServiceOnly)
		if err != nil {
			return nil, nil, err
		}
		hostVPPInstalls = append(hostVPPInstalls, storeInstalls...)
	}
	byVPPAdamID := make(map[string]*hostSoftware)
	for _, s := range hostVPPInstalls {
		if s.VPPAppAdamID != nil {
			// If a VPP app is already installed on the host, we don't need to double count it
			// until we merge the two fetch queries later on in this method.
			// Until then if the host_software record is not a software installer, we delete it and keep the vpp app
			if _, exists := hostInstalledSoftwareTitleSet[s.ID]; exists {
				installedTitle := bySoftwareTitleID[s.ID]
				if installedTitle != nil && installedTitle.InstallerID == nil {
					// not a software installer, so copy over
					// the installed title information
					s.LastOpenedAt = installedTitle.LastOpenedAt
					s.SoftwareID = installedTitle.SoftwareID
					s.SoftwareSource = installedTitle.SoftwareSource
					s.SoftwareExtensionFor = installedTitle.SoftwareExtensionFor
					s.Version = installedTitle.Version
					s.BundleIdentifier = installedTitle.BundleIdentifier
					if !opts.VulnerableOnly && !hasCVEMetaFilters {
						// When we are filtering by vulnerable only
						// we want to treat the installed vpp app as a regular software title
						delete(bySoftwareTitleID, s.ID)
					}
					byVPPAdamID[*s.VPPAppAdamID] = s
				} else {
					continue
				}
			} else if opts.OnlyAvailableForInstall || opts.IncludeAvailableForInstall {
				byVPPAdamID[*s.VPPAppAdamID] = s
			}
		}
	}

	hostInHouseInstalls, err := hostInHouseInstalls(ds, ctx, host.ID, globalOrTeamID, opts.SelfServiceOnly, opts.IsMDMEnrolled)
	if err != nil {
		return nil, nil, err
	}
	byInHouseID := make(map[uint]*hostSoftware)
	for _, s := range hostInHouseInstalls {
		// If an in-house app is already installed on the host, we don't need to
		// double count it (what does that mean? copied from the VPP comment,
		// please clarify if you know) until we merge the two fetch queries later
		// on in this method. Until then if the host_software record is not a
		// software installer nor VPP app, we delete it and keep the in-house app.
		if _, exists := hostInstalledSoftwareTitleSet[s.ID]; exists {
			installedTitle := bySoftwareTitleID[s.ID]

			if installedTitle != nil && installedTitle.InstallerID == nil {
				// not a software installer, so copy over
				// the installed title information
				s.LastOpenedAt = installedTitle.LastOpenedAt
				s.SoftwareID = installedTitle.SoftwareID
				s.SoftwareSource = installedTitle.SoftwareSource
				s.SoftwareExtensionFor = installedTitle.SoftwareExtensionFor
				s.Version = installedTitle.Version
				s.BundleIdentifier = installedTitle.BundleIdentifier
				if !opts.VulnerableOnly && !hasCVEMetaFilters {
					// When we are filtering by vulnerable only
					// we want to treat the installed in-house app as a regular software title
					delete(bySoftwareTitleID, s.ID)
				}
				byInHouseID[*s.InHouseAppID] = s
			} else {
				continue
			}
		} else if opts.OnlyAvailableForInstall || opts.IncludeAvailableForInstall {
			byInHouseID[*s.InHouseAppID] = s
		}
	}

	hostInstalledVppsApps, err := hostInstalledVpps(ds, ctx, host.ID, globalOrTeamID)
	if err != nil {
		return nil, nil, err
	}
	installedVppsByAdamID := make(map[string]*hostSoftware)
	for _, s := range hostInstalledVppsApps {
		if s.VPPAppAdamID != nil {
			installedVppsByAdamID[*s.VPPAppAdamID] = s
		}
	}

	hostVPPInstalledTitles := make(map[uint]*hostSoftware)
	for _, s := range installedVppsByAdamID {
		if _, ok := hostInstalledSoftwareTitleSet[s.ID]; ok {
			// we copied over all the installed title information
			// from bySoftwareTitleID, but deleted the record from the map
			// when going through hostVPPInstalls. Copy over the
			// data from the byVPPAdamID to hostVPPInstalledTitles
			// so we can later push to InstalledVersions
			installedTitle := byVPPAdamID[*s.VPPAppAdamID]
			if installedTitle == nil {
				// This can happen when mdm_enrolled is false
				// because in hostVPPInstalls we filter those out
				installedTitle = bySoftwareTitleID[s.ID]
			}
			if installedTitle == nil {
				// We somehow have a vpp app in host_vpp_software_installs,
				// however osquery didn't pick it up in inventory
				continue
			}
			s.SoftwareID = installedTitle.SoftwareID
			s.SoftwareSource = installedTitle.SoftwareSource
			s.SoftwareExtensionFor = installedTitle.SoftwareExtensionFor
			s.Version = installedTitle.Version
			s.BundleIdentifier = installedTitle.BundleIdentifier
		}
		if s.VPPAppAdamID != nil {
			// Override the status; if there's a pending re-install, we should show that status.
			if hs, ok := byVPPAdamID[*s.VPPAppAdamID]; ok {
				s.Status = hs.Status
			}
		}
		hostVPPInstalledTitles[s.ID] = s
	}

	hostInstalledInHouseApps, err := hostInstalledInHouses(ds, ctx, host.ID)
	if err != nil {
		return nil, nil, err
	}
	installedInHouseByID := make(map[uint]*hostSoftware)
	for _, s := range hostInstalledInHouseApps {
		if s.InHouseAppID != nil {
			installedInHouseByID[*s.InHouseAppID] = s
		}
	}

	hostInHouseInstalledTitles := make(map[uint]*hostSoftware)
	for _, s := range installedInHouseByID {
		if _, ok := hostInstalledSoftwareTitleSet[s.ID]; ok {
			// we copied over all the installed title information
			// from bySoftwareTitleID, but deleted the record from the map
			// when going through hostInHouseInstalls. Copy over the
			// data from the byInHouseID to hostInHouseInstalledTitles
			// so we can later push to InstalledVersions
			installedTitle := byInHouseID[*s.InHouseAppID]
			if installedTitle == nil {
				// This can happen when mdm_enrolled is false
				// because in hostInHouseInstalls we filter those out
				installedTitle = bySoftwareTitleID[s.ID]
			}
			if installedTitle == nil {
				// We somehow have an in-house app in host_in_house_software_installs,
				// however osquery didn't pick it up in inventory
				continue
			}
			s.SoftwareID = installedTitle.SoftwareID
			s.SoftwareSource = installedTitle.SoftwareSource
			s.SoftwareExtensionFor = installedTitle.SoftwareExtensionFor
			s.Version = installedTitle.Version
			s.BundleIdentifier = installedTitle.BundleIdentifier
		}
		if s.InHouseAppID != nil {
			// Override the status; if there's a pending re-install, we should show that status.
			if hs, ok := byInHouseID[*s.InHouseAppID]; ok {
				s.Status = hs.Status
			}
		}
		hostInHouseInstalledTitles[s.ID] = s
	}

	var stmtAvailable string

	if opts.OnlyAvailableForInstall || opts.IncludeAvailableForInstall {
		namedArgs["host_compatible_platforms"] = host.FleetPlatform()

		var availableSoftwareTitles []*hostSoftware

		if !opts.VulnerableOnly {
			stmtAvailable = `
				SELECT
				st.id,
				st.name,
				st.source,
				st.extension_for,
				st.upgrade_code,
				st.bundle_identifier as title_bundle_identifier,
				si.id as installer_id,
				si.self_service as package_self_service,
				si.filename as package_name,
				si.version as package_version,
				si.platform as package_platform,
				EXISTS(SELECT 1 FROM script_contents sc WHERE sc.id = si.uninstall_script_content_id AND sc.contents REGEXP '[^ \t\n\r]') as package_has_uninstall_script,
				vat.self_service as vpp_app_self_service,
				vat.adam_id as vpp_app_adam_id,
				vap.latest_version as vpp_app_version,
				vap.platform as vpp_app_platform,
				NULLIF(vap.icon_url, '') as vpp_app_icon_url,
				iha.id as in_house_app_id,
				iha.filename as in_house_app_name,
				iha.version as in_house_app_version,
				iha.platform as in_house_app_platform,
				iha.self_service as in_house_app_self_service,
				NULL as last_install_installed_at,
				NULL as last_install_install_uuid,
				NULL as last_uninstall_uninstalled_at,
				NULL as last_uninstall_script_execution_id,
				NULL as status
			FROM
				software_titles st
			-- The WHERE below only keeps titles with an installer, VPP app or in-house app in the fleet
			INNER JOIN (` + fleetInstallableTitleIDsSQL(globalOrTeamID) + `) fleet_installable_titles
				ON fleet_installable_titles.title_id = st.id
			LEFT OUTER JOIN
				-- filter out software that is not available for install on the host's platform
				-- .sh and .py packages are available for both linux and darwin hosts
				-- is_active=1 ensures fresh hosts (no install record) don't see a stale inactive
				-- installer's labels and surface a title that the install endpoint will reject.
				software_installers si ON st.id = si.title_id AND (si.platform = :host_compatible_platforms OR (si.extension IN ('sh', 'py') AND si.platform = 'linux' AND :host_compatible_platforms = 'darwin')) AND si.extension NOT IN (:incompatible_extensions) AND si.global_or_team_id = :global_or_team_id AND si.is_active = 1
			LEFT OUTER JOIN
				-- include VPP apps only if the host is on a supported platform
				vpp_apps vap ON st.id = vap.title_id AND :host_platform IN (:vpp_apps_platforms)
			LEFT OUTER JOIN
				vpp_apps_teams vat ON vap.adam_id = vat.adam_id AND vap.platform = vat.platform AND vat.global_or_team_id = :global_or_team_id AND vat.id IN (:host_vpp_app_team_ids)
			LEFT OUTER JOIN
				in_house_apps iha ON iha.title_id = st.id AND iha.platform = :host_compatible_platforms AND iha.global_or_team_id = :global_or_team_id
			WHERE
				-- software is not installed on host (but is available in host's team)
				NOT EXISTS (
					SELECT 1
					FROM
						host_software hs
					INNER JOIN
						software s ON hs.software_id = s.id
					WHERE
						hs.host_id = :host_id AND
						s.title_id = st.id
				) AND
				-- sofware install has not been attempted on host
				NOT EXISTS (
					SELECT 1
					FROM
						host_software_installs hsi
					WHERE
						hsi.host_id = :host_id AND
						hsi.software_installer_id = si.id AND
						hsi.removed = 0 AND
						hsi.canceled = 0 AND
						hsi.host_deleted_at IS NULL
				) AND
				-- sofware install/uninstall is not upcoming on host
				NOT EXISTS (
					SELECT 1
					FROM
						upcoming_activities ua
						INNER JOIN
							software_install_upcoming_activities siua ON siua.upcoming_activity_id = ua.id
					WHERE
						ua.host_id = :host_id AND
						ua.activity_type IN ('software_install', 'software_uninstall') AND
						siua.software_installer_id = si.id
				) AND
				-- VPP install has not been attempted on host
				NOT EXISTS (
					SELECT 1
					FROM
						host_vpp_software_installs hvsi
					WHERE
						hvsi.host_id = :host_id AND
						hvsi.adam_id = vat.adam_id AND
						hvsi.removed = 0 AND
						hvsi.canceled = 0
				) AND
				-- VPP install is not upcoming on host
				NOT EXISTS (
					SELECT 1
					FROM
						upcoming_activities ua
						INNER JOIN
							vpp_app_upcoming_activities vaua ON vaua.upcoming_activity_id = ua.id
					WHERE
						ua.host_id = :host_id AND
						ua.activity_type = 'vpp_app_install' AND
						vaua.adam_id = vat.adam_id
				) AND
				-- in-house install has not been attempted on host
				NOT EXISTS (
					SELECT 1
					FROM
						host_in_house_software_installs hihsi
					WHERE
						hihsi.host_id = :host_id AND
						hihsi.in_house_app_id = iha.id AND
						hihsi.removed = 0 AND
						hihsi.canceled = 0
				) AND
				-- in-house install is not upcoming on host
				NOT EXISTS (
					SELECT 1
					FROM
						upcoming_activities ua
						INNER JOIN
							in_house_app_upcoming_activities ihua ON ihua.upcoming_activity_id = ua.id
					WHERE
						ua.host_id = :host_id AND
						ua.activity_type = 'in_house_app_install' AND
						ihua.in_house_app_id = iha.id
				) AND
				-- either the software installer or the vpp app or the in-house app exists for the host's team
				( si.id IS NOT NULL OR vat.platform = :host_platform OR iha.id IS NOT NULL ) AND
				-- label membership check
				(
					-- do the label membership check for software installers and VPP apps and in-house apps
						EXISTS (

						SELECT 1 FROM (

							-- no labels for any type of installer
							SELECT 0 AS count_installer_labels, 0 AS count_host_labels, 0 as count_host_updated_after_labels
							WHERE
								NOT EXISTS (SELECT 1 FROM software_installer_labels sil WHERE sil.software_installer_id = si.id) AND
								NOT EXISTS (SELECT 1 FROM vpp_app_team_labels vatl WHERE vatl.vpp_app_team_id = vat.id) AND
								NOT EXISTS (SELECT 1 FROM in_house_app_labels ihl WHERE ihl.in_house_app_id = iha.id)

							UNION

							-- include any for software installers
							SELECT
								COUNT(*) AS count_installer_labels,
								COUNT(lm.label_id) AS count_host_labels,
								0 as count_host_updated_after_labels
							FROM
								software_installer_labels sil
								LEFT OUTER JOIN label_membership lm ON lm.label_id = sil.label_id
								AND lm.host_id = :host_id
							WHERE
								sil.software_installer_id = si.id
								AND sil.exclude = 0
								AND sil.require_all = 0
							HAVING
								count_installer_labels > 0 AND count_host_labels > 0

							UNION

							-- exclude any for software installers, ignore software that depends on labels created
							-- _after_ the label_updated_at timestamp of the host (because
							-- we don't have results for that label yet, the host may or may
							-- not be a member).
							SELECT
								COUNT(*) AS count_installer_labels,
								COUNT(lm.label_id) AS count_host_labels,
								SUM(
									CASE WHEN lbl.created_at IS NOT NULL AND (lbl.label_membership_type <> 0 OR :host_label_updated_at >= lbl.created_at) THEN 1
									ELSE 0 END) as count_host_updated_after_labels
							FROM
								software_installer_labels sil
								LEFT OUTER JOIN labels lbl
									ON lbl.id = sil.label_id
								LEFT OUTER JOIN label_membership lm
									ON lm.label_id = sil.label_id AND lm.host_id = :host_id
							WHERE
								sil.software_installer_id = si.id
								AND sil.exclude = 1
								AND sil.require_all = 0
							HAVING
								count_installer_labels > 0 AND count_installer_labels = count_host_updated_after_labels AND count_host_labels = 0

							UNION

							-- include all for software installers
							SELECT
								COUNT(*) AS count_installer_labels,
								COUNT(lm.label_id) AS count_host_labels,
								0 as count_host_updated_after_labels
							FROM
								software_installer_labels sil
								LEFT OUTER JOIN label_membership lm ON lm.label_id = sil.label_id
								AND lm.host_id = :host_id
							WHERE
								sil.software_installer_id = si.id
								AND sil.exclude = 0
								AND sil.require_all = 1
							HAVING
								count_installer_labels > 0 AND count_host_labels = count_installer_labels

							UNION

							-- include any for VPP apps
							SELECT
								COUNT(*) AS count_installer_labels,
								COUNT(lm.label_id) AS count_host_labels,
								0 as count_host_updated_after_labels
							FROM
								vpp_app_team_labels vatl
								LEFT OUTER JOIN label_membership lm ON lm.label_id = vatl.label_id
								AND lm.host_id = :host_id
							WHERE
								vatl.vpp_app_team_id = vat.id
								AND vatl.exclude = 0
								AND vatl.require_all = 0
							HAVING
								count_installer_labels > 0 AND count_host_labels > 0

							UNION

							-- exclude any for VPP apps
							SELECT
								COUNT(*) AS count_installer_labels,
								COUNT(lm.label_id) AS count_host_labels,
								SUM(CASE
								WHEN lbl.created_at IS NOT NULL AND (lbl.label_membership_type <> 0 OR :host_label_updated_at >= lbl.created_at) THEN 1
								ELSE 0 END) as count_host_updated_after_labels
							FROM
								vpp_app_team_labels vatl
								LEFT OUTER JOIN labels lbl
									ON lbl.id = vatl.label_id
								LEFT OUTER JOIN label_membership lm
									ON lm.label_id = vatl.label_id AND lm.host_id = :host_id
							WHERE
								vatl.vpp_app_team_id = vat.id
								AND vatl.exclude = 1
								AND vatl.require_all = 0
							HAVING
								count_installer_labels > 0 AND count_installer_labels = count_host_updated_after_labels AND count_host_labels = 0

							UNION

							-- include all for VPP apps
							SELECT
								COUNT(*) AS count_installer_labels,
								COUNT(lm.label_id) AS count_host_labels,
								0 as count_host_updated_after_labels
							FROM
								vpp_app_team_labels vatl
								LEFT OUTER JOIN label_membership lm ON lm.label_id = vatl.label_id
								AND lm.host_id = :host_id
							WHERE
								vatl.vpp_app_team_id = vat.id
								AND vatl.exclude = 0
								AND vatl.require_all = 1
							HAVING
								count_installer_labels > 0 AND count_host_labels = count_installer_labels

							UNION

							-- include any for in-house apps
							SELECT
								COUNT(*) AS count_installer_labels,
								COUNT(lm.label_id) AS count_host_labels,
								0 as count_host_updated_after_labels
							FROM
								in_house_app_labels ihl
								LEFT OUTER JOIN label_membership lm ON lm.label_id = ihl.label_id AND lm.host_id = :host_id
							WHERE
								ihl.in_house_app_id = iha.id
								AND ihl.exclude = 0
								AND ihl.require_all = 0
							HAVING
								count_installer_labels > 0 AND count_host_labels > 0

							UNION

							-- exclude any for in-house apps
							SELECT
								COUNT(*) AS count_installer_labels,
								COUNT(lm.label_id) AS count_host_labels,
								SUM(CASE
								WHEN lbl.created_at IS NOT NULL AND (lbl.label_membership_type <> 0 OR :host_label_updated_at >= lbl.created_at) THEN 1
								ELSE 0 END) as count_host_updated_after_labels
							FROM
								in_house_app_labels ihl
								LEFT OUTER JOIN labels lbl ON lbl.id = ihl.label_id
								LEFT OUTER JOIN label_membership lm ON lm.label_id = ihl.label_id AND lm.host_id = :host_id
							WHERE
								ihl.in_house_app_id = iha.id
								AND ihl.exclude = 1
								AND ihl.require_all = 0
							HAVING
								count_installer_labels > 0 AND count_installer_labels = count_host_updated_after_labels AND count_host_labels = 0

							UNION

							-- include all for in-house apps
							SELECT
								COUNT(*) AS count_installer_labels,
								COUNT(lm.label_id) AS count_host_labels,
								0 as count_host_updated_after_labels
							FROM
								in_house_app_labels ihl
								LEFT OUTER JOIN label_membership lm ON lm.label_id = ihl.label_id AND lm.host_id = :host_id
							WHERE
								ihl.in_house_app_id = iha.id
								AND ihl.exclude = 0
								AND ihl.require_all = 1
							HAVING
								count_installer_labels > 0 AND count_host_labels = count_installer_labels
							) t
						)
				)
			`
			if opts.SelfServiceOnly {
				stmtAvailable += "\nAND ( si.self_service = 1 OR ( vat.self_service = 1 AND ( :is_mdm_enrolled OR vat.platform = 'windows' ) ) OR ( iha.self_service = 1 AND :is_mdm_enrolled ) )"
			}

			if !opts.IsMDMEnrolled {
				// both VPP apps and in-house apps require MDM, except Microsoft Store apps
				stmtAvailable += "\nAND (vat.id IS NULL OR vat.platform = 'windows') AND iha.id IS NULL"
			}

			stmtAvailable, args, err := sqlx.Named(stmtAvailable, namedArgs)
			if err != nil {
				return nil, nil, err
			}
			stmtAvailable, args, err = sqlx.In(stmtAvailable, args...)
			if err != nil {
				return nil, nil, err
			}

			err = sqlx.SelectContext(ctx, ds.reader(ctx), &availableSoftwareTitles, stmtAvailable, args...)
			if err != nil {
				return nil, nil, err
			}
		}

		// These slices are meant to keep track of software that is available for install.
		// When we are filtering by `OnlyAvailableForInstall`, we will replace the existing
		// software title records held in bySoftwareTitleID, byVPPAdamID and byInHouseID.
		// If we are just using the `IncludeAvailableForInstall` options, we will simply
		// add these addtional software titles to bySoftwareTitleID, byVPPAdamID and byInHouseID.
		tmpBySoftwareTitleID := make(map[uint]*hostSoftware, len(availableSoftwareTitles))
		tmpByVPPAdamID := make(map[string]*hostSoftware, len(byVPPAdamID))
		tmpByInHouseID := make(map[uint]*hostSoftware, len(byInHouseID))
		if opts.OnlyAvailableForInstall {
			// drop in anything that has been installed or uninstalled as it can be installed again regardless of status
			for _, s := range hostSoftwareUninstalls {
				tmpBySoftwareTitleID[s.ID] = s
			}
			if !opts.VulnerableOnly {
				for _, s := range hostSoftwareInstallsList {
					tmpBySoftwareTitleID[s.ID] = s
				}
				for _, s := range hostVPPInstalls {
					tmpByVPPAdamID[*s.VPPAppAdamID] = s
				}
				for _, s := range hostInHouseInstalls {
					tmpByInHouseID[*s.InHouseAppID] = s
				}
			}
		}
		// NOTE: label conditions are applied in a subsequent step
		// software installed on the host not by fleet and there exists a software installer that matches this software
		// so that makes it available for install
		// is_active=1 prevents non-deterministic overwrite in the loop below when an FMA
		// has both old (inactive) and new (active) installer rows for the same title.
		installedInstallersSql := `
			SELECT
				software.title_id,
				software_installers.id AS installer_id,
				software_installers.self_service AS package_self_service
			FROM
				host_software
			INNER JOIN
				software ON host_software.software_id = software.id
			INNER JOIN
				software_installers ON software.title_id = software_installers.title_id
				  AND software_installers.platform = ?
				  AND software_installers.global_or_team_id = ?
				  AND software_installers.is_active = 1
				  -- collapse to the first-added active package per title/platform to avoid duplicate rows
				  AND software_installers.id = (
					SELECT MIN(si_first.id) FROM software_installers si_first
					WHERE si_first.title_id = software.title_id
						AND si_first.platform = software_installers.platform
						AND si_first.global_or_team_id = software_installers.global_or_team_id
						AND si_first.is_active = 1
				  )
			WHERE host_software.host_id = ?
			`
		type InstalledSoftwareTitle struct {
			TitleID     uint `db:"title_id"`
			InstallerID uint `db:"installer_id"`
			SelfService bool `db:"package_self_service"`
		}
		var installedSoftwareTitleIDs []InstalledSoftwareTitle
		err = sqlx.SelectContext(ctx, ds.reader(ctx), &installedSoftwareTitleIDs, installedInstallersSql, namedArgs["host_compatible_platforms"], globalOrTeamID, host.ID)
		if err != nil {
			return nil, nil, err
		}
		for _, s := range installedSoftwareTitleIDs {
			if software := bySoftwareTitleID[s.TitleID]; software != nil {
				software.InstallerID = &s.InstallerID
				software.PackageSelfService = &s.SelfService
				tmpBySoftwareTitleID[s.TitleID] = software
			}
		}
		// Microsoft Store apps don't need MDM.
		if !opts.SelfServiceOnly || (opts.SelfServiceOnly && opts.IsMDMEnrolled) || host.FleetPlatform() == string(fleet.WindowsPlatform) {
			// NOTE: label conditions are applied in a subsequent step
			// software installed on the host not by fleet and there exists a vpp app that matches this software
			// so that makes it available for install
			installedVPPAppsSql := `
				SELECT
					vpp_apps.title_id AS id,
					vpp_apps.adam_id AS vpp_app_adam_id,
					vpp_apps.latest_version AS vpp_app_version,
					vpp_apps.platform as vpp_app_platform,
					NULLIF(vpp_apps.icon_url, '') as vpp_app_icon_url,
					vpp_apps_teams.self_service AS vpp_app_self_service
				FROM
					host_software
				INNER JOIN
					software ON host_software.software_id = software.id
				INNER JOIN
					vpp_apps ON software.title_id = vpp_apps.title_id AND :host_platform IN (:vpp_apps_platforms)
				INNER JOIN
					vpp_apps_teams ON vpp_apps.adam_id = vpp_apps_teams.adam_id AND vpp_apps.platform = vpp_apps_teams.platform AND vpp_apps_teams.global_or_team_id = :global_or_team_id AND vpp_apps_teams.id IN (:host_vpp_app_team_ids)
				WHERE
					host_software.host_id = :host_id
				`
			installedVPPAppsSql, args, err := sqlx.Named(installedVPPAppsSql, namedArgs)
			if err != nil {
				return nil, nil, err
			}
			installedVPPAppsSql, args, err = sqlx.In(installedVPPAppsSql, args...)
			if err != nil {
				return nil, nil, err
			}
			var installedVPPAppIDs []*hostSoftware
			err = sqlx.SelectContext(ctx, ds.reader(ctx), &installedVPPAppIDs, installedVPPAppsSql, args...)
			if err != nil {
				return nil, nil, err
			}
			for _, s := range installedVPPAppIDs {
				if s.VPPAppAdamID != nil {
					if tmpByVPPAdamID[*s.VPPAppAdamID] == nil {
						// inventoried by osquery, but not installed by fleet
						tmpByVPPAdamID[*s.VPPAppAdamID] = s
					} else {
						// inventoried by osquery, but installed by fleet
						// We want to preserve the install information from host_vpp_software_installs
						// so don't overwrite the existing record
						tmpByVPPAdamID[*s.VPPAppAdamID].VPPAppVersion = s.VPPAppVersion
						tmpByVPPAdamID[*s.VPPAppAdamID].VPPAppPlatform = s.VPPAppPlatform
						tmpByVPPAdamID[*s.VPPAppAdamID].VPPAppIconURL = s.VPPAppIconURL
					}
				}
				if VPPAppByFleet, ok := hostVPPInstalledTitles[s.ID]; ok {
					// Vpp app installed by fleet, so we need to copy over the status,
					// because all fleet installed apps show an installed status if available
					tmpByVPPAdamID[*s.VPPAppAdamID].Status = VPPAppByFleet.Status
				}
				// If a VPP app is installed on the host, but not by fleet
				// it will be present in bySoftwareTitleID, because osquery returned it as inventory.
				// We need to remove it from bySoftwareTitleID and add it to byVPPAdamID
				if inventoriedSoftware, ok := bySoftwareTitleID[s.ID]; ok {
					inventoriedSoftware.VPPAppAdamID = s.VPPAppAdamID
					inventoriedSoftware.VPPAppVersion = s.VPPAppVersion
					inventoriedSoftware.VPPAppPlatform = s.VPPAppPlatform
					inventoriedSoftware.VPPAppIconURL = s.VPPAppIconURL
					inventoriedSoftware.VPPAppSelfService = s.VPPAppSelfService
					if !opts.VulnerableOnly && !hasCVEMetaFilters {
						// When we are filtering by vulnerable only
						// we want to treat the installed vpp app as a regular software title
						delete(bySoftwareTitleID, s.ID)
						byVPPAdamID[*s.VPPAppAdamID] = inventoriedSoftware
					}
					hostVPPInstalledTitles[s.ID] = inventoriedSoftware
				}
			}

			// NOTE: label conditions are applied in a subsequent step
			// software installed on the host not by fleet and there exists an
			// in-house app that matches this software so that makes it available for
			// install
			installedInHouseAppsSql := `
				SELECT
					iha.title_id AS id,
					iha.id AS in_house_app_id,
					iha.filename AS in_house_app_name,
					iha.version AS in_house_app_version,
					iha.platform as in_house_app_platform,
					iha.self_service AS in_house_app_self_service
				FROM
					host_software
				INNER JOIN
					software ON host_software.software_id = software.id
				INNER JOIN
					in_house_apps iha ON software.title_id = iha.title_id AND iha.global_or_team_id = :global_or_team_id  AND iha.platform = :host_compatible_platforms
				WHERE
					host_software.host_id = :host_id
				`
			installedInHouseAppsSql, args, err = sqlx.Named(installedInHouseAppsSql, namedArgs)
			if err != nil {
				return nil, nil, err
			}
			installedInHouseAppsSql, args, err = sqlx.In(installedInHouseAppsSql, args...)
			if err != nil {
				return nil, nil, err
			}
			var installedInHouseAppIDs []*hostSoftware
			err = sqlx.SelectContext(ctx, ds.reader(ctx), &installedInHouseAppIDs, installedInHouseAppsSql, args...)
			if err != nil {
				return nil, nil, err
			}
			for _, s := range installedInHouseAppIDs {
				if s.InHouseAppID != nil {
					if tmpByInHouseID[*s.InHouseAppID] == nil {
						// inventoried, but not installed by fleet
						tmpByInHouseID[*s.InHouseAppID] = s
					} else {
						// inventoried, but installed by fleet
						// We want to preserve the install information from host_in_house_software_installs
						// so don't overwrite the existing record
						tmpByInHouseID[*s.InHouseAppID].InHouseAppVersion = s.InHouseAppVersion
						tmpByInHouseID[*s.InHouseAppID].InHouseAppPlatform = s.InHouseAppPlatform
						tmpByInHouseID[*s.InHouseAppID].InHouseAppName = s.InHouseAppName
					}
				}
				if inHouseAppByFleet, ok := hostInHouseInstalledTitles[s.ID]; ok {
					// In-house app installed by fleet, so we need to copy over the status,
					// because all fleet installed apps show an installed status if available
					tmpByInHouseID[*s.InHouseAppID].Status = inHouseAppByFleet.Status
				}
				// If an in-house app is installed on the host, but not by fleet
				// it will be present in bySoftwareTitleID, because osquery returned it as inventory.
				// We need to remove it from bySoftwareTitleID and add it to byInHouseID
				if inventoriedSoftware, ok := bySoftwareTitleID[s.ID]; ok {
					inventoriedSoftware.InHouseAppID = s.InHouseAppID
					inventoriedSoftware.InHouseAppVersion = s.InHouseAppVersion
					inventoriedSoftware.InHouseAppPlatform = s.InHouseAppPlatform
					inventoriedSoftware.InHouseAppName = s.InHouseAppName
					inventoriedSoftware.InHouseAppSelfService = s.InHouseAppSelfService
					if !opts.VulnerableOnly && !hasCVEMetaFilters {
						// When we are filtering by vulnerable only
						// we want to treat the installed in-house app as a regular software title
						delete(bySoftwareTitleID, s.ID)
						byInHouseID[*s.InHouseAppID] = inventoriedSoftware
					}
					hostInHouseInstalledTitles[s.ID] = inventoriedSoftware
				}
			}
		}

		for _, s := range availableSoftwareTitles {
			switch {
			case s.VPPAppAdamID != nil:
				// VPP app
				existingVPP, found := byVPPAdamID[*s.VPPAppAdamID]
				if opts.OnlyAvailableForInstall {
					if !found {
						tmpByVPPAdamID[*s.VPPAppAdamID] = s
					} else {
						tmpByVPPAdamID[*s.VPPAppAdamID] = existingVPP
					}
				} else {
					// We have an existing vpp record in an installed or pending state, do not overwrite with the
					// one that's available for install. We would lose specifics about the installed version
					if !found {
						byVPPAdamID[*s.VPPAppAdamID] = s
					}
				}

			case s.InHouseAppID != nil:
				// In-house app
				existing, found := byInHouseID[*s.InHouseAppID]
				if opts.OnlyAvailableForInstall {
					if !found {
						tmpByInHouseID[*s.InHouseAppID] = s
					} else {
						tmpByInHouseID[*s.InHouseAppID] = existing
					}
				} else {
					// We have an existing in-house record in an installed or pending state, do not overwrite with the
					// one that's available for install. We would lose specifics about the installed version
					if !found {
						byInHouseID[*s.InHouseAppID] = s
					}
				}

			default:
				existingSoftware, found := bySoftwareTitleID[s.ID]
				if opts.OnlyAvailableForInstall {
					if !found {
						tmpBySoftwareTitleID[s.ID] = s
					} else {
						tmpBySoftwareTitleID[s.ID] = existingSoftware
					}
				} else {
					// We have an existing software record in an installed or pending state, do not overwrite with the
					// one that's available for install. We would lose specifics about the previous record
					if !found {
						bySoftwareTitleID[s.ID] = s
					}
				}
			}
		}
		// Clear out all the previous software titles as we are only filtering for available software
		if opts.OnlyAvailableForInstall {
			bySoftwareTitleID = tmpBySoftwareTitleID
			byVPPAdamID = tmpByVPPAdamID
			byInHouseID = tmpByInHouseID
		}
	}

	// filter out software installers due to label scoping. resolvedInstallers maps each title with a
	// package to the first-added in-scope installer (first-added active as a deterministic fallback),
	// used to display a single deterministic package per title in the final query below.
	filteredBySoftwareTitleID, resolvedInstallers, err := filterSoftwareInstallersByLabel(
		ds,
		ctx,
		host,
		bySoftwareTitleID,
	)
	if err != nil {
		return nil, nil, err
	}
	applyResolvedInstallerStatus(filteredBySoftwareTitleID, installDataByTitleInstaller, resolvedInstallers)

	// filter out VPP apps due to label scoping
	filteredByVPPAdamID, otherVppAppsInInventory := filterVPPAppsByLabel(
		byVPPAdamID,
		hostVPPInstalledTitles,
		hostVPPAppVersionByTitleID,
	)

	// filter out in-house apps due to label scoping
	filteredByInHouseID, otherInHouseAppsInInventory, err := filterInHouseAppsByLabel(
		ds,
		ctx,
		host,
		byInHouseID,
		hostInHouseInstalledTitles,
	)
	if err != nil {
		return nil, nil, err
	}

	// We ignored the VPP apps that were installed on the host while filtering in filterSoftwareInstallersByLabel
	// so we need to add them back in if they are allowed by filterVppAppsByLabel
	for _, value := range otherVppAppsInInventory {
		if st, ok := bySoftwareTitleID[value.ID]; ok {
			filteredBySoftwareTitleID[value.ID] = st
		}
	}

	// We ignored the in-house apps that were installed on the host while filtering in filterSoftwareInstallersByLabel
	// so we need to add them back in if they are allowed by filterInHouseAppsByLabel
	for _, value := range otherInHouseAppsInInventory {
		if st, ok := bySoftwareTitleID[value.ID]; ok {
			filteredBySoftwareTitleID[value.ID] = st
		}
	}

	filterOutOfScopeFailedHostSoftwareInstalls(
		bySoftwareTitleID,
		byVPPAdamID,
		byInHouseID,
		hostInstalledSoftwareTitleSet,
		filteredBySoftwareTitleID,
		filteredByVPPAdamID,
		filteredByInHouseID,
	)

	if opts.OnlyAvailableForInstall {
		bySoftwareTitleID = filteredBySoftwareTitleID
		byVPPAdamID = filteredByVPPAdamID
		byInHouseID = filteredByInHouseID
	}
	// self service impacts inventory, when a software title is excluded because of a filter,
	// it should be excluded from the inventory as well, because we cannot "reinstall" it on the self service page
	if opts.SelfServiceOnly {
		filterSelfServiceOutOfScopeHostSoftware(bySoftwareTitleID, byVPPAdamID, byInHouseID,
			filteredBySoftwareTitleID, filteredByVPPAdamID, filteredByInHouseID)
	}

	// since these host installed vpp apps/in-house apps are already added in bySoftwareTitleID,
	// we need to avoid adding them to byVPPAdamID/byInHouseID
	// but we need to store them in filteredBy{VPPAdamID,InHouseID} so they are able to be
	// promoted when returning the software title
	for key, value := range otherVppAppsInInventory {
		if _, ok := filteredByVPPAdamID[key]; !ok {
			filteredByVPPAdamID[key] = value
		}
	}
	for key, value := range otherInHouseAppsInInventory {
		if _, ok := filteredByInHouseID[key]; !ok {
			filteredByInHouseID[key] = value
		}
	}

	if err := ds.pruneHostSoftwareByFilters(ctx, host, opts, bySoftwareTitleID, bySoftwareID, byVPPAdamID, byInHouseID); err != nil {
		return nil, nil, err
	}

	var softwareTitleIDs []uint
	for softwareTitleID := range bySoftwareTitleID {
		softwareTitleIDs = append(softwareTitleIDs, softwareTitleID)
	}

	// A title can hold several active packages; pin the final query to the one resolved package per
	// title (first-added in-scope) so the list shows a single deterministic software_package and does
	// not emit duplicate title rows. Titles with no installer (VPP/in-house/inventory-only) have no
	// entry, so they keep a NULL installer via the LEFT JOIN. Sentinel 0 keeps the IN() list valid.
	displayInstallerIDs := make([]uint, 0, len(softwareTitleIDs))
	for _, titleID := range softwareTitleIDs {
		if r, ok := resolvedInstallers[titleID]; ok {
			displayInstallerIDs = append(displayInstallerIDs, r.ID)
		}
	}
	if len(displayInstallerIDs) == 0 {
		displayInstallerIDs = []uint{0}
	}

	var softwareIDs []uint
	for softwareID := range bySoftwareID {
		softwareIDs = append(softwareIDs, softwareID)
	}

	var vppAdamIDs []string
	var vppTitleIDs []uint
	for key, v := range byVPPAdamID {
		vppAdamIDs = append(vppAdamIDs, key)
		vppTitleIDs = append(vppTitleIDs, v.ID)
	}

	var inHouseIDs []uint
	var inHouseTitleIDs []uint
	for key, v := range byInHouseID {
		inHouseIDs = append(inHouseIDs, key)
		inHouseTitleIDs = append(inHouseTitleIDs, v.ID)
	}

	var titleCount uint
	var hostSoftwareList []*hostSoftware
	if len(softwareTitleIDs) > 0 || len(vppAdamIDs) > 0 || len(inHouseIDs) > 0 {
		var (
			args                   []interface{}
			stmt                   string
			softwareTitleStatement string
			vppAdamStatment        string
		)

		matchClause := ""
		matchArgs := []interface{}{}
		if opts.ListOptions.MatchQuery != "" {
			matchClause, matchArgs = searchLike(
				matchClause, matchArgs, opts.ListOptions.MatchQuery,
				"software_titles.name",
				"software_titles.bundle_identifier",
				"stdn.display_name",
			)
		}

		var (
			softwareOnlySelfServiceClause string
			vppOnlySelfServiceClause      string
			inHouseOnlySelfServiceClause  string
		)
		if opts.SelfServiceOnly {
			softwareOnlySelfServiceClause = ` AND software_installers.self_service = 1 `
			// Without MDM only Microsoft Store apps reach this, and they still need self_service.
			vppOnlySelfServiceClause = ` AND vpp_apps_teams.self_service = 1 `
			if opts.IsMDMEnrolled {
				inHouseOnlySelfServiceClause = ` AND in_house_apps.self_service = 1 `
			}
		}

		var cveMetaFilter string
		var cveMatchClause string
		var cveNamedArgs []interface{}
		var cveMatchArgs []interface{}
		if opts.KnownExploit {
			cveMetaFilter += "\nAND cve_meta.cisa_known_exploit = :known_exploit"
		}
		if opts.MinimumCVSS > 0 {
			cveMetaFilter += "\nAND cve_meta.cvss_score >= :min_cvss"
		}
		if opts.MaximumCVSS > 0 {
			cveMetaFilter += "\nAND cve_meta.cvss_score <= :max_cvss"
		}
		if hasCVEMetaFilters {
			cveMetaFilter, cveNamedArgs, err = sqlx.Named(cveMetaFilter, namedArgs)
			if err != nil {
				return nil, nil, ctxerr.Wrap(ctx, err, "build named query for cve meta filters")
			}
		}
		if opts.ListOptions.MatchQuery != "" {
			cveMatchClause, cveMatchArgs = searchLike(cveMatchClause, cveMatchArgs, opts.ListOptions.MatchQuery, "software_cve.cve")
		}

		// Only the vulnerability and search conditions read software rows. Without them the software
		// join and its GROUP BY are skipped, and installed versions come from the inventory loaded above.
		filtersOnSoftware := opts.VulnerableOnly || opts.ListOptions.MatchQuery != ""

		var softwareVulnerableJoin string
		if len(softwareTitleIDs) > 0 {
			if filtersOnSoftware {
				softwareVulnerableJoin += " AND ( "
				if !opts.VulnerableOnly && opts.ListOptions.MatchQuery != "" {
					softwareVulnerableJoin += `
					    -- Software without vulnerabilities
						(
							NOT EXISTS (
								SELECT 1
								FROM
									software_cve
								WHERE
									software_cve.software_id = software.id
							) ` + matchClause + `
					    ) OR
					`
				}

				// NO_SEMIJOIN: as a semi-join, MySQL spends far longer costing strategies over the ID
				// lists than running the per-row check it ends up choosing.
				softwareVulnerableJoin += `
				-- Software with vulnerabilities
				EXISTS (
					SELECT /*+ NO_SEMIJOIN() */ 1
					FROM
						software_cve
				`
				cveMetaJoin := "\n INNER JOIN cve_meta ON software_cve.cve = cve_meta.cve"

				// Only join CVE table if there are filters
				if hasCVEMetaFilters {
					softwareVulnerableJoin += cveMetaJoin
				}
				softwareVulnerableJoin += `
					WHERE
						software_cve.software_id = software.id
				`
				softwareVulnerableJoin += cveMetaFilter
				softwareVulnerableJoin += "\n" + strings.ReplaceAll(cveMatchClause, "AND", "AND (")
				softwareVulnerableJoin += strings.ReplaceAll(matchClause, "AND", "OR") + ")"
				softwareVulnerableJoin += "\n)"
				if !opts.VulnerableOnly || opts.ListOptions.MatchQuery != "" {
					softwareVulnerableJoin += ")"
				}
			}

			softwareJoin := ""
			softwareTitleInArgs := []any{displayInstallerIDs}
			if filtersOnSoftware {
				softwareJoin = `
			LEFT JOIN
				software ON software_titles.id = software.title_id AND software.id IN (?)`
				// Sentinel 0 keeps the IN() list valid and the join limited to this host when it has
				// no inventory.
				joinSoftwareIDs := softwareIDs
				if len(joinSoftwareIDs) == 0 {
					joinSoftwareIDs = []uint{0}
				}
				softwareTitleInArgs = append(softwareTitleInArgs, joinSoftwareIDs)
			}
			softwareTitleInArgs = append(softwareTitleInArgs, softwareTitleIDs)

			softwareTitleStatement = `
			-- SELECT for software
			%s
			FROM
				software_titles
			LEFT JOIN
				software_title_display_names stdn ON stdn.software_title_id = software_titles.id AND stdn.team_id = :global_or_team_id
			LEFT JOIN
				-- Pin to the resolved first-added in-scope package per title so a multi-package title
				-- yields one deterministic row (no duplicate titles, no arbitrary sibling).
				software_installers ON software_titles.id = software_installers.title_id
				AND software_installers.global_or_team_id = :global_or_team_id
				AND software_installers.id IN (?)` + softwareJoin + `
			WHERE
				software_titles.id IN (?)
			%s
			` + softwareOnlySelfServiceClause + `
			-- GROUP by for software
			%s
			`

			var softwareTitleArgs []interface{}
			softwareTitleStatement, softwareTitleArgs, err = sqlx.In(softwareTitleStatement, softwareTitleInArgs...)
			if err != nil {
				return nil, nil, ctxerr.Wrap(ctx, err, "expand IN query for software titles")
			}
			softwareTitleStatement, softwareTitleArgsNamedArgs, err := sqlx.Named(softwareTitleStatement, namedArgs)
			if err != nil {
				return nil, nil, ctxerr.Wrap(ctx, err, "build named query for software titles")
			}
			args = append(args, softwareTitleArgsNamedArgs...)
			args = append(args, softwareTitleArgs...)
			if len(cveNamedArgs) > 0 {
				args = append(args, cveNamedArgs...)
			}
			if len(cveMatchArgs) > 0 {
				args = append(args, cveMatchArgs...)
			}
			if len(matchArgs) > 0 {
				args = append(args, matchArgs...)
				// Have to conditionally add the additional match for software without vulnerabilities
				if !opts.VulnerableOnly && opts.ListOptions.MatchQuery != "" {
					args = append(args, matchArgs...)
				}
			}
			stmt += softwareTitleStatement
		}

		if !opts.VulnerableOnly && len(vppAdamIDs) > 0 {
			if len(softwareTitleIDs) > 0 {
				vppAdamStatment = ` UNION `
			}

			vppAdamStatment += `
			-- SELECT for vpp apps
			%s
			FROM
				software_titles
			INNER JOIN
				vpp_apps ON software_titles.id = vpp_apps.title_id AND vpp_apps.platform = :host_platform
			INNER JOIN
				vpp_apps_teams ON vpp_apps.adam_id = vpp_apps_teams.adam_id AND vpp_apps.platform = vpp_apps_teams.platform AND vpp_apps_teams.global_or_team_id = :global_or_team_id AND vpp_apps_teams.id IN (:host_vpp_app_team_ids)
			LEFT JOIN
				software_title_display_names stdn ON stdn.software_title_id = software_titles.id AND stdn.team_id = :global_or_team_id
			WHERE
				vpp_apps.adam_id IN (?)
				AND true
			` + vppOnlySelfServiceClause + `
			-- GROUP BY for vpp apps
			%s
			`

			vppAdamStatement, vppAdamArgsNamedArgs, err := sqlx.Named(vppAdamStatment, namedArgs)
			if err != nil {
				return nil, nil, ctxerr.Wrap(ctx, err, "build named query for vpp titles")
			}
			vppAdamStatement, vppAdamArgs, err := sqlx.In(vppAdamStatement, append(vppAdamArgsNamedArgs, vppAdamIDs)...)
			if err != nil {
				return nil, nil, ctxerr.Wrap(ctx, err, "expand IN query for vpp titles")
			}
			vppAdamStatement = strings.ReplaceAll(vppAdamStatement, "AND true", matchClause)
			args = append(args, vppAdamArgs...)
			if len(matchArgs) > 0 {
				args = append(args, matchArgs...)
			}
			stmt += vppAdamStatement
		}

		if !opts.VulnerableOnly && len(inHouseIDs) > 0 {
			var inHouseStmt string
			if len(softwareTitleIDs) > 0 || len(vppAdamIDs) > 0 {
				inHouseStmt = ` UNION `
			}

			inHouseStmt += `
			-- SELECT for in-house apps
			%s
			FROM
				software_titles
			INNER JOIN in_house_apps ON
				software_titles.id = in_house_apps.title_id AND in_house_apps.platform = :host_platform AND in_house_apps.global_or_team_id = :global_or_team_id
			LEFT JOIN
				software_title_display_names stdn ON stdn.software_title_id = software_titles.id AND stdn.team_id = :global_or_team_id
			WHERE
				in_house_apps.id IN (?)
				AND true
			` + inHouseOnlySelfServiceClause + `
			-- GROUP BY for in-house apps
			%s
			`

			inHouseStmt, inHouseArgs, err := sqlx.In(inHouseStmt, inHouseIDs)
			if err != nil {
				return nil, nil, ctxerr.Wrap(ctx, err, "expand IN query for in-house titles")
			}
			inHouseStmt, inHouseArgsNamedArgs, err := sqlx.Named(inHouseStmt, namedArgs)
			if err != nil {
				return nil, nil, ctxerr.Wrap(ctx, err, "build named query for in-house titles")
			}
			inHouseStmt = strings.ReplaceAll(inHouseStmt, "AND true", matchClause)
			args = append(args, inHouseArgsNamedArgs...)
			args = append(args, inHouseArgs...)
			if len(matchArgs) > 0 {
				args = append(args, matchArgs...)
			}
			stmt += inHouseStmt
		}

		var countStmt string
		var sprintfArgs []any
		// we do not scan vulnerabilities on vpp/in-house software available for install
		includeSoftwareTitles := len(softwareTitleIDs) > 0
		includeVPP := !opts.VulnerableOnly && len(vppAdamIDs) > 0
		includeInHouse := !opts.VulnerableOnly && len(inHouseIDs) > 0
		if includeSoftwareTitles {
			countGroupBy := ""
			if filtersOnSoftware {
				countGroupBy = `GROUP BY software_titles.id`
			}
			sprintfArgs = append(sprintfArgs, `SELECT software_titles.id`, softwareVulnerableJoin, countGroupBy)
		}
		if includeVPP {
			sprintfArgs = append(sprintfArgs, `SELECT software_titles.id`, `GROUP BY software_titles.id`)
		}
		if includeInHouse {
			sprintfArgs = append(sprintfArgs, `SELECT software_titles.id`, `GROUP BY software_titles.id`)
		}
		if len(sprintfArgs) == 0 {
			return []*fleet.HostSoftwareWithInstaller{}, &fleet.PaginationMetadata{}, nil
		}
		countStmt = fmt.Sprintf(stmt, sprintfArgs...)

		if err := sqlx.GetContext(
			ctx,
			ds.reader(ctx),
			&titleCount,
			fmt.Sprintf("SELECT COUNT(DISTINCT id) FROM (%s) AS combined_results", countStmt),
			args...,
		); err != nil {
			return nil, nil, ctxerr.Wrap(ctx, err, "get host software count")
		}

		var replacements []any
		if len(softwareTitleIDs) > 0 {
			softwareVersionColumns := `
					GROUP_CONCAT(software.id) AS software_id_list,`
			softwareGroupBy := `
				GROUP BY
					software_titles.id,
					software_titles.name,
					software_titles.source,
					software_titles.extension_for,
					software_titles.upgrade_code,
					software_titles.bundle_identifier,
					software_installers.id,
					software_installers.self_service,
					software_installers.filename,
					software_installers.version,
					software_installers.platform
			`
			if !filtersOnSoftware {
				softwareVersionColumns = `
					NULL AS software_id_list,`
				softwareGroupBy = ""
			}
			replacements = append(replacements,
				// For software installers
				`
				SELECT
					software_titles.id,
					software_titles.name,
					software_titles.source AS source,
					software_titles.extension_for AS extension_for,
					software_titles.upgrade_code AS upgrade_code, -- should be empty or non-empty string for "programs" sourced software, null otherwise
					software_titles.bundle_identifier AS title_bundle_identifier,
					software_installers.id AS installer_id,
					software_installers.self_service AS package_self_service,
					software_installers.filename AS package_name,
					software_installers.version AS package_version,
					software_installers.platform as package_platform,
					EXISTS(SELECT 1 FROM script_contents sc WHERE sc.id = software_installers.uninstall_script_content_id AND sc.contents REGEXP '[^ \t\n\r]') AS package_has_uninstall_script,`+softwareVersionColumns+`
					NULL AS vpp_app_adam_id_list,
					NULL AS vpp_app_version_list,
					NULL AS vpp_app_platform_list,
					NULL AS vpp_app_icon_url_list,
					NULL AS vpp_app_self_service_list,
					NULL AS in_house_app_id_list,
					NULL AS in_house_app_name_list,
					NULL AS in_house_app_version_list,
					NULL as in_house_app_platform_list,
					NULL as in_house_app_self_service_list
			`, softwareVulnerableJoin, softwareGroupBy)
		}
		if includeVPP {
			replacements = append(replacements,
				// For vpp apps
				`
				SELECT
					software_titles.id,
					software_titles.name,
					software_titles.source AS source,
					software_titles.extension_for AS extension_for,
					software_titles.upgrade_code AS upgrade_code, -- should always be null for vpp (mac) apps
					software_titles.bundle_identifier AS title_bundle_identifier,
					NULL AS installer_id,
					NULL AS package_self_service,
					NULL AS package_name,
					NULL AS package_version,
					NULL as package_platform,
					NULL AS package_has_uninstall_script,
					NULL AS software_id_list,
					GROUP_CONCAT(vpp_apps.adam_id) AS vpp_app_adam_id_list,
					GROUP_CONCAT(vpp_apps.latest_version) AS vpp_app_version_list,
					GROUP_CONCAT(vpp_apps.platform) as vpp_app_platform_list,
					GROUP_CONCAT(vpp_apps.icon_url) AS vpp_app_icon_url_list,
					GROUP_CONCAT(vpp_apps_teams.self_service) AS vpp_app_self_service_list,
					NULL AS in_house_app_id_list,
					NULL AS in_house_app_name_list,
					NULL AS in_house_app_version_list,
					NULL as in_house_app_platform_list,
					NULL as in_house_app_self_service_list
			`, `
				GROUP BY
					software_titles.id,
					software_titles.name,
					software_titles.source,
					software_titles.extension_for,
					software_titles.upgrade_code,
					software_titles.bundle_identifier
			`)
		}

		if includeInHouse {
			replacements = append(replacements,
				// For in-house apps
				`
				SELECT
					software_titles.id,
					software_titles.name,
					software_titles.source AS source,
					software_titles.extension_for AS extension_for,
					software_titles.upgrade_code AS upgrade_code,
					software_titles.bundle_identifier AS title_bundle_identifier,
					NULL AS installer_id,
					NULL AS package_self_service,
					NULL AS package_name,
					NULL AS package_version,
					NULL as package_platform,
					NULL AS package_has_uninstall_script,
					NULL AS software_id_list,
					NULL AS vpp_app_adam_id_list,
					NULL AS vpp_app_version_list,
					NULL as vpp_app_platform_list,
					NULL AS vpp_app_icon_url_list,
					NULL AS vpp_app_self_service_list,
					GROUP_CONCAT(in_house_apps.id) AS in_house_app_id_list,
					GROUP_CONCAT(in_house_apps.filename) AS in_house_app_name_list,
					GROUP_CONCAT(in_house_apps.version) AS in_house_app_version_list,
					GROUP_CONCAT(in_house_apps.platform) as in_house_app_platform_list,
					GROUP_CONCAT(in_house_apps.self_service) as in_house_app_self_service_list
			`, `
				GROUP BY
					software_titles.id,
					software_titles.name,
					software_titles.source,
					software_titles.extension_for,
					software_titles.upgrade_code,
					software_titles.bundle_identifier
			`)
		}
		stmt = fmt.Sprintf(stmt, replacements...)
		stmt = fmt.Sprintf(
			"SELECT combined_results.* FROM (%s) AS combined_results LEFT JOIN software_title_display_names stdn ON stdn.software_title_id = combined_results.id AND stdn.team_id = ?",
			stmt,
		)
		args = append(args, globalOrTeamID)
		stmt, _, err = appendListOptionsToSQLSecure(stmt, &opts.ListOptions, hostSoftwareAllowedOrderKeys)
		if err != nil {
			return nil, nil, ctxerr.Wrap(ctx, err, "list host software")
		}

		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &hostSoftwareList, stmt, args...); err != nil {
			return nil, nil, ctxerr.Wrap(ctx, err, "list host software")
		}

		// collect install paths by software.id
		installedPaths, err := ds.getHostSoftwareInstalledPaths(ctx, host.ID)
		if err != nil {
			return nil, nil, ctxerr.Wrap(ctx, err, "Could not get software installed paths")
		}
		installedPathBySoftwareId, pathSignatureInformation := groupHostSoftwareInstalledPaths(installedPaths)

		// Grab the automatic install policies, if any exist.
		teamID := uint(0) // "No team" host
		if host.TeamID != nil {
			teamID = *host.TeamID // Team host
		}
		// Policies, icons and display names are only needed for the titles on this page. In-house apps
		// do not support automatic install policies at the moment, so their titles are left out.
		policies, err := ds.getPoliciesBySoftwareTitleIDs(ctx, hostSoftwarePageTitleIDs(hostSoftwareList, vppTitleIDs, softwareTitleIDs), teamID)
		if err != nil {
			return nil, nil, ctxerr.Wrap(ctx, err, "batch getting policies by software title IDs")
		}

		policiesBySoftwareTitleId := make(map[uint][]fleet.AutomaticInstallPolicy, len(policies))
		for _, p := range policies {
			policiesBySoftwareTitleId[p.TitleID] = append(policiesBySoftwareTitleId[p.TitleID], p)
		}

		pageTitleIDs := hostSoftwarePageTitleIDs(hostSoftwareList, vppTitleIDs, inHouseTitleIDs, softwareTitleIDs)
		iconsBySoftwareTitleID, err := ds.GetSoftwareIconsByTeamAndTitleIds(ctx, teamID, pageTitleIDs)
		if err != nil {
			return nil, nil, ctxerr.Wrap(ctx, err, "get software icons by team and title IDs")
		}

		displayNames, err := ds.getDisplayNamesByTeamAndTitleIds(ctx, teamID, pageTitleIDs)
		if err != nil {
			return nil, nil, ctxerr.Wrap(ctx, err, "get software display names by team and title IDs")
		}

		var inventoryIDsByTitleID map[uint][]uint
		if !filtersOnSoftware {
			inventoryIDsByTitleID = make(map[uint][]uint)
			for _, softwareID := range slices.Sorted(maps.Keys(bySoftwareID)) {
				if s := bySoftwareID[softwareID]; s != nil {
					inventoryIDsByTitleID[s.ID] = append(inventoryIDsByTitleID[s.ID], softwareID)
				}
			}
		}

		assembler := &hostSoftwareTitleAssembler{
			inventoryIDsByTitleID:      inventoryIDsByTitleID,
			bySoftwareID:               bySoftwareID,
			bySoftwareTitleID:          bySoftwareTitleID,
			byVPPAdamID:                byVPPAdamID,
			byInHouseID:                byInHouseID,
			hostVPPInstalledTitles:     hostVPPInstalledTitles,
			hostInHouseInstalledTitles: hostInHouseInstalledTitles,
			hostInstalledSoftwareSet:   hostInstalledSoftwareSet,
			filteredBySoftwareTitleID:  filteredBySoftwareTitleID,
			filteredByVPPAdamID:        filteredByVPPAdamID,
			filteredByInHouseID:        filteredByInHouseID,
			installedPathBySoftwareId:  installedPathBySoftwareId,
			pathSignatureInformation:   pathSignatureInformation,
			policiesBySoftwareTitleId:  policiesBySoftwareTitleId,
			iconsBySoftwareTitleID:     iconsBySoftwareTitleID,
			displayNames:               displayNames,
			indexOfSoftwareTitle:       make(map[uint]uint),
			deduplicatedList:           make([]*hostSoftware, 0, len(hostSoftwareList)),
		}
		for _, softwareTitleRecord := range hostSoftwareList {
			assembler.addRecord(ctx, ds, host, teamID, softwareTitleRecord)
		}
		hostSoftwareList = assembler.deduplicatedList
		if err := ds.setHostSoftwareVersionVulnerabilities(ctx, hostSoftwareList); err != nil {
			return nil, nil, err
		}
	}

	perPage := opts.ListOptions.PerPage
	var metaData *fleet.PaginationMetadata
	if opts.ListOptions.IncludeMetadata {
		if perPage <= 0 {
			perPage = fleet.DefaultPerPage
		}
		metaData = &fleet.PaginationMetadata{
			HasPreviousResults: opts.ListOptions.Page > 0,
			TotalResults:       titleCount,
			HasNextResults:     titleCount > (opts.ListOptions.Page+1)*perPage,
		}
		if len(hostSoftwareList) > int(perPage) { //nolint:gosec // dismiss G115
			hostSoftwareList = hostSoftwareList[:perPage]
		}
	}

	software := make([]*fleet.HostSoftwareWithInstaller, 0, len(hostSoftwareList))
	for _, hs := range hostSoftwareList {
		// Populate top-level bundle_identifier from the software_titles table
		// (available even when installed_versions is empty), falling back to
		// the first installed version for backwards compatibility.
		switch {
		case hs.TitleBundleIdentifier != nil && *hs.TitleBundleIdentifier != "":
			hs.HostSoftwareWithInstaller.BundleIdentifier = *hs.TitleBundleIdentifier
		case len(hs.InstalledVersions) > 0 && hs.InstalledVersions[0].BundleIdentifier != "":
			hs.HostSoftwareWithInstaller.BundleIdentifier = hs.InstalledVersions[0].BundleIdentifier
		}

		// The app version this host is currently scoped for
		if hostVersion, ok := hostVPPAppVersionByTitleID[hs.ID]; ok && hs.AppStoreApp != nil {
			hs.AppStoreApp.VersionID = hostVersion.VPPAppTeamID
			if hostVersion.VersionCount > 1 {
				hs.AppStoreApp.VersionName = hostVersion.Name
			}
		}
		hs.Package = hs.SoftwarePackage
		software = append(software, &hs.HostSoftwareWithInstaller)
	}

	if err := ds.setHostSoftwareAITool(ctx, opts.AITool, software); err != nil {
		return nil, nil, err
	}

	// Post-pagination lookup rather than an assembly-SQL JOIN — cheaper on
	// the paginated title-ID set. Skipped when the host has no team.
	if host.TeamID != nil && len(software) > 0 {
		if err := ds.hydrateHostSoftwareAutoUpdateFields(ctx, software, globalOrTeamID, hostVPPAppTeamIDs); err != nil {
			return nil, nil, ctxerr.Wrap(ctx, err, "hydrate host software auto-update fields")
		}
	}

	return software, metaData, nil
}

func (ds *Datastore) hydrateHostSoftwareAutoUpdateFields(
	ctx context.Context,
	software []*fleet.HostSoftwareWithInstaller,
	teamID uint,
	hostVPPAppTeamIDs []uint,
) error {
	titleIDs := make([]uint, 0, len(software))
	for _, s := range software {
		titleIDs = append(titleIDs, s.ID)
	}

	stmt, args, err := sqlx.In(
		`
		SELECT va.title_id, vat.update_schedule_enabled AS enabled, vat.start_time, vat.end_time
		FROM vpp_apps_teams vat
		JOIN vpp_apps va ON va.adam_id = vat.adam_id AND va.platform = vat.platform
		WHERE vat.global_or_team_id = ? AND va.title_id IN (?) AND vat.id IN (?) AND (vat.update_schedule_enabled = 1 OR vat.start_time != '')`,
		teamID, titleIDs, hostVPPAppTeamIDs,
	)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "build auto-update schedule lookup")
	}

	type scheduleRow struct {
		TitleID   uint   `db:"title_id"`
		Enabled   bool   `db:"enabled"`
		StartTime string `db:"start_time"`
		EndTime   string `db:"end_time"`
	}
	var rows []scheduleRow
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &rows, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "select auto-update schedules")
	}
	if len(rows) == 0 {
		return nil
	}

	byTitle := make(map[uint]scheduleRow, len(rows))
	for _, r := range rows {
		byTitle[r.TitleID] = r
	}
	for _, s := range software {
		if r, ok := byTitle[s.ID]; ok {
			s.AutoUpdateEnabled = new(r.Enabled)
			s.AutoUpdateStartTime = new(r.StartTime)
			s.AutoUpdateEndTime = new(r.EndTime)
		}
	}
	return nil
}

func (ds *Datastore) SetHostSoftwareInstallResult(ctx context.Context, result *fleet.HostSoftwareInstallResultPayload, attemptNumber *int) (wasCanceled bool, err error) {
	const stmt = `
		UPDATE
			host_software_installs
		SET
			pre_install_query_output = ?,
			install_script_exit_code = ?,
			install_script_output = ?,
			post_install_script_exit_code = ?,
			post_install_script_output = ?,
			attempt_number = ?
		WHERE
			execution_id = ? AND
			host_id = ?
`

	truncateOutput := func(output *string) *string {
		if output != nil {
			output = ptr.String(truncateScriptResult(*output))
		}
		return output
	}

	err = ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		res, err := tx.ExecContext(
			ctx, stmt,
			truncateOutput(result.PreInstallConditionOutput),
			result.InstallScriptExitCode,
			truncateOutput(result.InstallScriptOutput),
			result.PostInstallScriptExitCode,
			truncateOutput(result.PostInstallScriptOutput),
			attemptNumber,
			result.InstallUUID,
			result.HostID,
		)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "update host software installation result")
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ctxerr.Wrap(ctx, notFound("HostSoftwareInstall").WithName(result.InstallUUID), "host software installation not found")
		}

		if result.Status() != fleet.SoftwareInstallPending {
			if _, err := ds.activateNextUpcomingActivity(ctx, tx, result.HostID, result.InstallUUID); err != nil {
				return ctxerr.Wrap(ctx, err, "activate next activity")
			}
		}

		// load whether or not the result was for a canceled activity
		err = sqlx.GetContext(ctx, tx, &wasCanceled, `SELECT canceled FROM host_software_installs WHERE execution_id = ?`, result.InstallUUID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return nil
	})
	return wasCanceled, err
}

func (ds *Datastore) CountHostSoftwareInstallAttempts(ctx context.Context, hostID, softwareInstallerID, policyID uint) (int, error) {
	var count int
	// Only count attempts from the current retry sequence.
	// When a policy passes, all attempt_number values are reset to 0 to mark them as "old sequence".
	// We count attempts where attempt_number > 0 (current sequence) OR attempt_number IS NULL (currently being processed).
	err := sqlx.GetContext(ctx, ds.reader(ctx), &count, `
		SELECT COUNT(*)
		FROM host_software_installs
		WHERE host_id = ?
		  AND software_installer_id = ?
		  AND policy_id = ?
		  AND removed = 0
		  AND canceled = 0
		  AND host_deleted_at IS NULL
		  AND (attempt_number > 0 OR attempt_number IS NULL)
	`, hostID, softwareInstallerID, policyID)
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "count host software install attempts")
	}

	return count, nil
}

func (ds *Datastore) CreateIntermediateInstallFailureRecord(ctx context.Context, result *fleet.HostSoftwareInstallResultPayload) (string, *fleet.HostSoftwareInstallerResult, error) {
	// Get the original installation details first, including software title and package info
	const getDetailsStmt = `
		SELECT
			hsi.software_installer_id,
			hsi.vpp_app_team_id,
			hsi.user_id,
			hsi.policy_id,
			hsi.self_service,
			hsi.created_at,
			hsi.software_title_id,
			hsi.installer_filename AS software_package,
			hsi.software_title_name AS software_title
		FROM host_software_installs hsi
		WHERE hsi.execution_id = ? AND hsi.host_id = ?
	`

	var details fleet.HostSoftwareInstallerResult

	if err := sqlx.GetContext(ctx, ds.reader(ctx), &details, getDetailsStmt, result.InstallUUID, result.HostID); err != nil {
		return "", nil, ctxerr.Wrap(ctx, err, "get original install details")
	}

	// Generate a deterministic execution ID for the failed attempt record
	// Use UUID v5 with the original InstallUUID and RetriesRemaining to ensure idempotency
	// Use a custom UUID namespace since our use case doesn't fit one of the standard UUID namespaces.
	namespace := uuid.MustParse("a87db2d7-a372-4d2f-9bd2-afdcd9775ca8")
	failedExecID := uuid.NewSHA1(namespace, []byte(fmt.Sprintf("%s-%d", result.InstallUUID, result.RetriesRemaining))).String()

	// Create or update a record with the failure details
	// Use INSERT ... ON DUPLICATE KEY UPDATE to make this idempotent
	const insertStmt = `
		INSERT INTO host_software_installs (
			execution_id,
			host_id,
			software_installer_id,
			vpp_app_team_id,
			user_id,
			policy_id,
			self_service,
			created_at,
			software_title_id,
			software_title_name,
			installer_filename,
			install_script_exit_code,
			install_script_output,
			pre_install_query_output,
			post_install_script_exit_code,
			post_install_script_output
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE
			install_script_exit_code = VALUES(install_script_exit_code),
			install_script_output = VALUES(install_script_output),
			pre_install_query_output = VALUES(pre_install_query_output),
			post_install_script_exit_code = VALUES(post_install_script_exit_code),
			post_install_script_output = VALUES(post_install_script_output),
			updated_at = CURRENT_TIMESTAMP(6)
	`

	truncateOutput := func(output *string) *string {
		if output != nil {
			output = ptr.String(truncateScriptResult(*output))
		}
		return output
	}

	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		_, err := tx.ExecContext(
			ctx, insertStmt,
			failedExecID,
			result.HostID,
			details.SoftwareInstallerID,
			details.VPPAppTeamID,
			details.UserID,
			details.PolicyID,
			details.SelfService,
			details.CreatedAt,
			details.SoftwareTitleID,
			details.SoftwareTitle,
			details.SoftwarePackage,
			result.InstallScriptExitCode,
			truncateOutput(result.InstallScriptOutput),
			truncateOutput(result.PreInstallConditionOutput),
			result.PostInstallScriptExitCode,
			truncateOutput(result.PostInstallScriptOutput),
		)
		if err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return "", nil, ctxerr.Wrap(ctx, err, "create intermediate failure record")
	}

	return failedExecID, &details, nil
}

func getInstalledByFleetSoftwareTitles(ctx context.Context, qc sqlx.QueryerContext, hostID uint) ([]fleet.SoftwareTitle, error) {
	// We are overloading vpp_apps_count to indicate whether installed title is a VPP app or not.
	const stmt = `
SELECT
	st.id,
	st.name,
	st.source,
	st.extension_for,
	st.upgrade_code,
	st.bundle_identifier,
	0 as vpp_apps_count
FROM software_titles st
INNER JOIN software_installers si ON si.title_id = st.id
INNER JOIN host_software_installs hsi ON hsi.host_id = :host_id AND hsi.software_installer_id = si.id
WHERE hsi.removed = 0 AND hsi.canceled = 0 AND hsi.host_deleted_at IS NULL AND hsi.status = :software_status_installed

UNION

SELECT
	st.id,
	st.name,
	st.source,
	st.extension_for,
	st.upgrade_code,
	st.bundle_identifier,
	1 as vpp_apps_count
FROM software_titles st
INNER JOIN vpp_apps vap ON vap.title_id = st.id
INNER JOIN host_vpp_software_installs hvsi ON hvsi.host_id = :host_id AND hvsi.adam_id = vap.adam_id AND hvsi.platform = vap.platform
LEFT JOIN nano_command_results ncr ON ncr.command_uuid = hvsi.command_uuid
WHERE
	hvsi.removed = 0 AND
	hvsi.canceled = 0 AND
	(ncr.status = :mdm_status_acknowledged OR hvsi.verification_at IS NOT NULL)
`
	selectStmt, args, err := sqlx.Named(stmt, map[string]interface{}{
		"host_id":                   hostID,
		"software_status_installed": fleet.SoftwareInstalled,
		"mdm_status_acknowledged":   fleet.MDMAppleStatusAcknowledged,
	})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build query to get installed software titles")
	}

	var titles []fleet.SoftwareTitle
	if err := sqlx.SelectContext(ctx, qc, &titles, selectStmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get installed software titles")
	}
	return titles, nil
}

func markHostSoftwareInstallsRemoved(ctx context.Context, ex sqlx.ExtContext, hostID uint, titleIDs []uint) error {
	const stmt = `
UPDATE host_software_installs hsi
INNER JOIN software_installers si ON hsi.software_installer_id = si.id
INNER JOIN software_titles st ON si.title_id = st.id
SET hsi.removed = 1
WHERE hsi.host_id = ? AND st.id IN (?)
`
	stmtExpanded, args, err := sqlx.In(stmt, hostID, titleIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "build query args to mark host software install removed")
	}
	if _, err := ex.ExecContext(ctx, stmtExpanded, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "mark host software install removed")
	}
	return nil
}

func markHostVPPSoftwareInstallsRemoved(ctx context.Context, ex sqlx.ExtContext, hostID uint, titleIDs []uint) error {
	const stmt = `
UPDATE host_vpp_software_installs hvsi
INNER JOIN vpp_apps vap ON hvsi.adam_id = vap.adam_id AND hvsi.platform = vap.platform
INNER JOIN software_titles st ON vap.title_id = st.id
SET hvsi.removed = 1
WHERE hvsi.host_id = ? AND st.id IN (?)
`
	stmtExpanded, args, err := sqlx.In(stmt, hostID, titleIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "build query args to mark host vpp software install removed")
	}
	if _, err := ex.ExecContext(ctx, stmtExpanded, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "mark host vpp software install removed")
	}
	return nil
}

func (ds *Datastore) ListSoftwareCategories(ctx context.Context, teamID uint) ([]fleet.SoftwareCategory, error) {
	const stmt = `
SELECT id, name, team_id, created_at, updated_at
FROM software_categories
WHERE team_id = ?
ORDER BY name
`
	// Non-nil so the JSON response serializes as `[]` rather than `null` when a
	// team has no categories.
	categories := []fleet.SoftwareCategory{}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &categories, stmt, teamID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list software categories")
	}
	return categories, nil
}

func (ds *Datastore) SoftwareCategory(ctx context.Context, id uint) (*fleet.SoftwareCategory, error) {
	return getSoftwareCategoryDB(ctx, ds.reader(ctx), id)
}

func (ds *Datastore) NewSoftwareCategory(ctx context.Context, teamID uint, name string) (*fleet.SoftwareCategory, error) {
	const stmt = `INSERT INTO software_categories (name, team_id) VALUES (?, ?)`
	res, err := ds.writer(ctx).ExecContext(ctx, stmt, name, teamID)
	if err != nil {
		if IsDuplicate(err) {
			err = alreadyExists("SoftwareCategory", name)
		}
		return nil, ctxerr.Wrap(ctx, err, "new software category")
	}
	id, _ := res.LastInsertId()
	return getSoftwareCategoryDB(ctx, ds.writer(ctx), uint(id)) //nolint:gosec // dismiss G115
}

func (ds *Datastore) BatchNewSoftwareCategories(ctx context.Context, teamID uint, names []string) error {
	return batchNewSoftwareCategoriesDB(ctx, ds.writer(ctx), teamID, names)
}

func batchNewSoftwareCategoriesDB(ctx context.Context, q sqlx.ExtContext, teamID uint, names []string) error {
	if len(names) == 0 {
		return nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("(?, ?), ", len(names)), ", ")
	// ON DUPLICATE KEY UPDATE makes this insert idempotent against the
	// (team_id, name) unique index. Callers already filter out names that exist,
	// but that check runs in Go and can't perfectly mirror the utf8mb4_unicode_ci
	// collation (which ignores variation selectors and gives many emoji equal
	// weight), so a name that's distinct to Go may collide in the index. The
	// upsert lets the existing row win instead of failing the batch with a 1062
	// duplicate-entry error; it also tolerates concurrent inserts of the same
	// default categories.
	stmt := `INSERT INTO software_categories (name, team_id) VALUES ` + placeholders +
		` ON DUPLICATE KEY UPDATE name = name`
	args := make([]any, 0, len(names)*2)
	for _, name := range names {
		args = append(args, name, teamID)
	}
	if _, err := q.ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "batch new software categories")
	}
	return nil
}

func (ds *Datastore) UpdateSoftwareCategory(ctx context.Context, id uint, name string) (*fleet.SoftwareCategory, error) {
	const stmt = `UPDATE software_categories SET name = ? WHERE id = ?`
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, name, id); err != nil {
		if IsDuplicate(err) {
			err = alreadyExists("SoftwareCategory", name)
		}
		return nil, ctxerr.Wrap(ctx, err, "update software category")
	}
	return getSoftwareCategoryDB(ctx, ds.writer(ctx), id)
}

func (ds *Datastore) DeleteSoftwareCategory(ctx context.Context, id uint) error {
	const stmt = `DELETE FROM software_categories WHERE id = ?`
	res, err := ds.writer(ctx).ExecContext(ctx, stmt, id)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "delete software category")
	}
	rows, _ := res.RowsAffected()
	if rows == 0 {
		return ctxerr.Wrap(ctx, notFound("SoftwareCategory").WithID(id))
	}
	return nil
}

func getSoftwareCategoryDB(ctx context.Context, q sqlx.QueryerContext, id uint) (*fleet.SoftwareCategory, error) {
	const stmt = `
SELECT id, name, team_id, created_at, updated_at
FROM software_categories
WHERE id = ?
`
	var category fleet.SoftwareCategory
	if err := sqlx.GetContext(ctx, q, &category, stmt, id); err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("SoftwareCategory").WithID(id))
		}
		return nil, ctxerr.Wrap(ctx, err, "get software category")
	}
	return &category, nil
}

// GetSoftwareCategoryNameToIDMap returns a map of software category names to their IDs for the given names on a team.
// Only categories that exist in the database are included in the map, but outdated default categories that were renamed
// get matched to their new names.
func (ds *Datastore) GetSoftwareCategoryNameToIDMap(ctx context.Context, teamID uint, names []string) (map[string]uint, error) {
	if len(names) == 0 {
		return map[string]uint{}, nil
	}

	// order by name so that we match category IDs consistently
	stmt := `SELECT id, name FROM software_categories WHERE team_id = ? ORDER BY name ASC`
	var rows []fleet.SoftwareCategory
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &rows, stmt, teamID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get software category name to id map")
	}

	result := make(map[string]uint, len(names))
	for _, n := range names {
		for _, r := range rows {
			if fleet.SoftwareCategoryReferenceMatches(n, r.Name) {
				result[n] = r.ID
				break
			}
		}
	}
	return result, nil
}

func (ds *Datastore) GetCategoriesForSoftwareTitles(ctx context.Context, softwareTitleIDs []uint, teamID *uint) (map[uint][]string, error) {
	if len(softwareTitleIDs) == 0 {
		return map[uint][]string{}, nil
	}

	stmt := `
SELECT
	st.id AS title_id,
	sc.name AS software_category_name
FROM
	software_installers si
	JOIN software_titles st ON st.id = si.title_id
	JOIN software_installer_software_categories sisc ON sisc.software_installer_id = si.id
	JOIN software_categories sc ON sc.id = sisc.software_category_id
WHERE
	st.id IN (?) AND si.global_or_team_id = ?

UNION

SELECT
	st.id AS title_id,
	sc.name AS software_category_name
FROM
	vpp_apps va
	JOIN vpp_apps_teams vat ON va.adam_id = vat.adam_id AND va.platform = vat.platform
	JOIN software_titles st ON st.id = va.title_id
	JOIN vpp_app_team_software_categories vatsc ON vatsc.vpp_app_team_id = vat.id
	JOIN software_categories sc ON vatsc.software_category_id = sc.id
WHERE
	st.id IN (?) AND vat.global_or_team_id = ?

UNION

SELECT
	st.id AS title_id,
	sc.name AS software_category_name
FROM
	in_house_apps iha
	JOIN software_titles st ON st.id = iha.title_id
	JOIN in_house_app_software_categories ihasc ON ihasc.in_house_app_id = iha.id
	JOIN software_categories sc ON ihasc.software_category_id = sc.id
WHERE
	st.id IN (?) AND iha.global_or_team_id = ?
`

	var tmID uint
	if teamID != nil {
		tmID = *teamID
	}

	stmt, args, err := sqlx.In(stmt, softwareTitleIDs, tmID, softwareTitleIDs, tmID, softwareTitleIDs, tmID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "sqlx.In for get categories for software installers")
	}
	var categories []struct {
		TitleID      uint   `db:"title_id"`
		CategoryName string `db:"software_category_name"`
	}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &categories, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get categories for software installers")
	}

	ret := make(map[uint][]string, len(categories))
	for _, c := range categories {
		ret[c.TitleID] = append(ret[c.TitleID], c.CategoryName)
	}

	return ret, nil
}

// GetCategoriesForSoftwareInstallers returns categories keyed by installer id,
// unmerged (unlike GetCategoriesForSoftwareTitles) so packages keep their own.
func (ds *Datastore) GetCategoriesForSoftwareInstallers(ctx context.Context, installerIDs []uint) (map[uint][]string, error) {
	if len(installerIDs) == 0 {
		return map[uint][]string{}, nil
	}

	stmt := `
SELECT
	sisc.software_installer_id AS installer_id,
	sc.name AS software_category_name
FROM
	software_installer_software_categories sisc
	JOIN software_categories sc ON sc.id = sisc.software_category_id
WHERE
	sisc.software_installer_id IN (?)
ORDER BY sc.name`

	stmt, args, err := sqlx.In(stmt, installerIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "sqlx.In for get categories for software installers by id")
	}
	var categories []struct {
		InstallerID  uint   `db:"installer_id"`
		CategoryName string `db:"software_category_name"`
	}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &categories, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get categories for software installers by id")
	}

	ret := make(map[uint][]string, len(categories))
	for _, c := range categories {
		ret[c.InstallerID] = append(ret[c.InstallerID], c.CategoryName)
	}

	return ret, nil
}

func (ds *Datastore) ListHostAppStoreAppVersions(ctx context.Context, host *fleet.Host) (map[uint]*fleet.HostAppStoreAppVersion, error) {
	var globalOrTeamID uint
	if host.TeamID != nil {
		globalOrTeamID = *host.TeamID
	}

	labelSqlFilter := `
			WITH no_labels AS (
				SELECT
					vpp_apps_teams.id AS team_id,
					0 AS count_installer_labels,
					0 AS count_host_labels,
					0 as count_host_updated_after_labels
				FROM
					vpp_apps_teams
				WHERE vpp_apps_teams.global_or_team_id = :global_or_team_id AND NOT EXISTS (
					SELECT 1
					FROM vpp_app_team_labels
					WHERE vpp_app_team_labels.vpp_app_team_id = vpp_apps_teams.id
				)
			),
			include_any AS (
				SELECT
					vpp_apps_teams.id AS team_id,
					COUNT(vpp_app_team_labels.label_id) AS count_installer_labels,
					COUNT(label_membership.label_id) AS count_host_labels,
					0 as count_host_updated_after_labels
				FROM
					vpp_apps_teams
				INNER JOIN vpp_app_team_labels
					ON vpp_app_team_labels.vpp_app_team_id = vpp_apps_teams.id
						AND vpp_app_team_labels.exclude = 0
						AND vpp_app_team_labels.require_all = 0
				LEFT JOIN label_membership
					ON label_membership.label_id = vpp_app_team_labels.label_id
					AND label_membership.host_id = :host_id
				WHERE vpp_apps_teams.global_or_team_id = :global_or_team_id
				GROUP BY
					vpp_apps_teams.id
				HAVING
					count_installer_labels > 0 AND count_host_labels > 0
			),
			exclude_any AS (
				SELECT
					vpp_apps_teams.id AS team_id,
					COUNT(vpp_app_team_labels.label_id) AS count_installer_labels,
					COUNT(label_membership.label_id) AS count_host_labels,
					SUM(
						CASE
							WHEN labels.created_at IS NOT NULL AND (labels.label_membership_type <> 0 OR (SELECT label_updated_at FROM hosts WHERE id = :host_id) >= labels.created_at) THEN 1
							ELSE 0
						END
					) AS count_host_updated_after_labels
				FROM
					vpp_apps_teams
				INNER JOIN vpp_app_team_labels
					ON vpp_app_team_labels.vpp_app_team_id = vpp_apps_teams.id
						AND vpp_app_team_labels.exclude = 1
						AND vpp_app_team_labels.require_all = 0
				INNER JOIN labels
					ON labels.id = vpp_app_team_labels.label_id
				LEFT OUTER JOIN label_membership
					ON label_membership.label_id = vpp_app_team_labels.label_id AND label_membership.host_id = :host_id
				WHERE vpp_apps_teams.global_or_team_id = :global_or_team_id
				GROUP BY
					vpp_apps_teams.id
				HAVING
					count_installer_labels > 0
					AND count_installer_labels = count_host_updated_after_labels
					AND count_host_labels = 0
			),
			include_all AS (
				SELECT
					vpp_apps_teams.id AS team_id,
					COUNT(vpp_app_team_labels.label_id) AS count_installer_labels,
					COUNT(label_membership.label_id) AS count_host_labels,
					0 as count_host_updated_after_labels
				FROM
					vpp_apps_teams
				INNER JOIN vpp_app_team_labels
					ON vpp_app_team_labels.vpp_app_team_id = vpp_apps_teams.id
						AND vpp_app_team_labels.exclude = 0
						AND vpp_app_team_labels.require_all = 1
				LEFT JOIN label_membership
					ON label_membership.label_id = vpp_app_team_labels.label_id
					AND label_membership.host_id = :host_id
				WHERE vpp_apps_teams.global_or_team_id = :global_or_team_id
				GROUP BY
					vpp_apps_teams.id
				HAVING
					count_installer_labels > 0 AND count_host_labels = count_installer_labels
			)
			SELECT
				vpp_apps_teams.id AS id,
				vpp_apps.adam_id AS adam_id,
				vpp_apps.title_id AS title_id,
				vpp_apps_teams.name AS name,
				(
					no_labels.team_id IS NOT NULL
					OR include_any.team_id IS NOT NULL
					OR exclude_any.team_id IS NOT NULL
					OR include_all.team_id IS NOT NULL
				) AS in_scope
			FROM
				vpp_apps
			INNER JOIN
				vpp_apps_teams ON vpp_apps.adam_id = vpp_apps_teams.adam_id
					AND vpp_apps.platform = vpp_apps_teams.platform
					AND vpp_apps_teams.global_or_team_id = :global_or_team_id
			LEFT JOIN no_labels
				ON no_labels.team_id = vpp_apps_teams.id
			LEFT JOIN include_any
				ON include_any.team_id = vpp_apps_teams.id
			LEFT JOIN exclude_any
				ON exclude_any.team_id = vpp_apps_teams.id
			LEFT JOIN include_all
				ON include_all.team_id = vpp_apps_teams.id
			ORDER BY vpp_apps_teams.id
		`

	labelSqlFilter, args, err := sqlx.Named(labelSqlFilter, map[string]any{
		"host_id":           host.ID,
		"global_or_team_id": globalOrTeamID,
	})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list host app store app versions: building named query args")
	}

	var versions []*fleet.HostAppStoreAppVersion
	err = sqlx.SelectContext(ctx, ds.reader(ctx), &versions, labelSqlFilter, args...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list host app store app versions")
	}

	versionCountByTitleID := make(map[uint]int)
	for _, version := range versions {
		versionCountByTitleID[version.TitleID]++
	}

	// Pick the first-added in-scope version per title, versions are ordered by id
	hostVersionByTitleID := make(map[uint]*fleet.HostAppStoreAppVersion)
	for _, version := range versions {
		version.VersionCount = versionCountByTitleID[version.TitleID]
		picked, ok := hostVersionByTitleID[version.TitleID]
		if !ok || (!picked.InScope && version.InScope) {
			hostVersionByTitleID[version.TitleID] = version
		}
	}
	return hostVersionByTitleID, nil
}
