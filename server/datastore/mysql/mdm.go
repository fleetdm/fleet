package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/mobileconfig"
	microsoft_mdm "github.com/fleetdm/fleet/v4/server/mdm/microsoft"
	"github.com/fleetdm/fleet/v4/server/mdm/microsoft/syncml"
	common_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/jmoiron/sqlx"
)

var mdmConfigProfilesAllowedOrderKeys = common_mysql.OrderKeyAllowlist{
	"profile_uuid": "profile_uuid",
	"fleet_id":     "team_id",
	"name":         "name",
	"platform":     "platform",
	"identifier":   "identifier",
	"created_at":   "created_at",
	"uploaded_at":  "uploaded_at",
}

func (ds *Datastore) GetMDMCommandPlatform(ctx context.Context, commandUUID string) (string, error) {
	stmt := `
SELECT CASE
	WHEN EXISTS (SELECT 1 FROM nano_commands WHERE command_uuid = ?) THEN 'darwin'
	WHEN EXISTS (SELECT 1 FROM windows_mdm_commands WHERE command_uuid = ?) THEN 'windows'
	WHEN EXISTS (SELECT 1 FROM mdm_android_commands WHERE command_uuid = ?) THEN 'android'
	WHEN EXISTS (SELECT 1 FROM host_vpp_software_installs WHERE command_uuid = ? AND platform = 'android') THEN 'android'
	ELSE ''
END AS platform
`

	var p string
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &p, stmt, commandUUID, commandUUID, commandUUID, commandUUID); err != nil {
		return "", err
	}
	if p == "" {
		return "", ctxerr.Wrap(ctx, notFound("MDMCommand").WithName(commandUUID))
	}

	return p, nil
}

// getMDMCommandsSubqueries returns the Apple, Windows, and Android command sub-statements that
// getCombinedMDMCommandsQuery merges for single-command lookups.
func getMDMCommandsSubqueries() (appleStmt, windowsStmt, androidStmt string) {
	// Apple branch joins the underlying nano_* tables directly instead of
	// going through the nano_view_queue VIEW. The view bakes
	// "ORDER BY q.priority DESC, q.created_at" into its definition, which
	// MySQL re-materializes on every query — defeating the outer LIMIT and
	// forcing a full join + sort regardless of page size. The host-scoped
	// path (see listMDMCommandsByHostIdentifier) already bypasses the view
	// for the same reason.
	appleStmt = `
SELECT
    q.id AS host_uuid,
    c.command_uuid,
    COALESCE(NULLIF(r.status, ''), 'Pending') AS status,
    COALESCE(r.updated_at, q.created_at) AS updated_at,
    c.request_type,
    h.hostname,
    h.team_id,
    c.name
FROM nano_enrollment_queue q
    INNER JOIN nano_commands c ON q.command_uuid = c.command_uuid
    INNER JOIN hosts h ON h.uuid = q.id
    LEFT JOIN nano_command_results r
        ON r.command_uuid = q.command_uuid AND r.id = q.id
WHERE q.active = 1
`

	// The Windows sub-statement is itself a UNION ALL of two branches: one
	// driven by windows_mdm_command_queue (any command pending or in
	// flight), the other driven by windows_mdm_command_results (any
	// command that produced a result). Branch B's NOT EXISTS clause
	// excludes (command_uuid, enrollment_id) pairs already covered by
	// branch A so the union does not double-count a single command/host
	// pair.
	windowsStmt = `
SELECT
    mwe.host_uuid,
    wmc.command_uuid,
    COALESCE(NULLIF(wmcr.status_code, ''), '101') as status,
    COALESCE(wmcr.updated_at, wmc.updated_at, wmc.created_at) as updated_at,
    wmc.target_loc_uri as request_type,
    h.hostname,
    h.team_id,
    NULL as name
FROM windows_mdm_commands wmc
INNER JOIN windows_mdm_command_queue wmcq ON wmcq.command_uuid = wmc.command_uuid
INNER JOIN mdm_windows_enrollments mwe ON wmcq.enrollment_id = mwe.id
INNER JOIN hosts h ON h.uuid = mwe.host_uuid
LEFT JOIN windows_mdm_command_results wmcr
    ON wmcr.command_uuid = wmc.command_uuid AND wmcr.enrollment_id = mwe.id
WHERE TRUE

UNION ALL

SELECT
    mwe.host_uuid,
    wmc.command_uuid,
    COALESCE(NULLIF(wmcr.status_code, ''), '101') as status,
    COALESCE(wmcr.updated_at, wmc.updated_at, wmc.created_at) as updated_at,
    wmc.target_loc_uri as request_type,
    h.hostname,
    h.team_id,
    NULL as name
FROM windows_mdm_commands wmc
INNER JOIN windows_mdm_command_results wmcr ON wmcr.command_uuid = wmc.command_uuid
INNER JOIN mdm_windows_enrollments mwe ON wmcr.enrollment_id = mwe.id
INNER JOIN hosts h ON h.uuid = mwe.host_uuid
WHERE NOT EXISTS (
    SELECT 1 FROM windows_mdm_command_queue wmcq2
    WHERE wmcq2.command_uuid = wmc.command_uuid AND wmcq2.enrollment_id = mwe.id
)
`

	androidStmt = `
SELECT
    c.host_uuid,
    c.command_uuid,
    c.status,
    c.updated_at,
    c.command_type AS request_type,
    h.hostname,
    h.team_id,
    NULL AS name
FROM mdm_android_commands c
INNER JOIN hosts h ON h.uuid = c.host_uuid
WHERE TRUE
`

	return appleStmt, windowsStmt, androidStmt
}

// mdmCommandsOrderAllowlist is the closed set of order_key values accepted
// by GET /api/v1/fleet/commands.
var mdmCommandsOrderAllowlist = common_mysql.OrderKeyAllowlist{
	"host_uuid":    "host_uuid",
	"command_uuid": "command_uuid",
	"status":       "status",
	"updated_at":   "updated_at",
	"request_type": "request_type",
	"hostname":     "hostname",
	"name":         "name",
}

// getCombinedMDMCommandsQuery returns the combined statement (Apple UNION ALL Windows UNION ALL
// Android) ending in `WHERE `. Used by getMDMCommand for single-command lookups.
func getCombinedMDMCommandsQuery() string {
	appleStmt, windowsStmt, androidStmt := getMDMCommandsSubqueries()
	return fmt.Sprintf(
		`SELECT * FROM ((%s) UNION ALL (%s) UNION ALL (%s)) as combined_commands WHERE `,
		appleStmt, windowsStmt, androidStmt,
	)
}

func (ds *Datastore) ListMDMCommands(
	ctx context.Context,
	tmFilter fleet.TeamFilter,
	listOpts *fleet.MDMCommandListOptions,
) ([]*fleet.MDMCommand, *int64, *fleet.PaginationMetadata, error) {
	if listOpts == nil || listOpts.PerPage == 0 {
		return nil, nil, nil, ctxerr.Wrap(ctx, errors.New("ListMDMCommands requires listOpts.PerPage > 0"))
	}
	return ds.listMDMCommandsByHostIdentifier(ctx, tmFilter, listOpts)
}

// listMDMCommandsByHostIdentifier retrieves MDM commands by host identifier, optimized for clients
// polling for the status of a host's commands.
//
// TODO: Additional optimizations not implemented yet:
//   - restrict ordering by date to a new sorted index (probably `nano_enrollment_queue (id,
//     created_at DESC)` would be a good candidate)
//   - only search by hostname as a fallback if no results are found for UUID or hardware serial
func (ds *Datastore) listMDMCommandsByHostIdentifier(
	ctx context.Context,
	teamFilter fleet.TeamFilter,
	listOpts *fleet.MDMCommandListOptions,
) ([]*fleet.MDMCommand, *int64, *fleet.PaginationMetadata, error) {
	if listOpts == nil || listOpts.Filters.HostIdentifier == "" {
		return nil, nil, nil, ctxerr.Wrap(ctx, errors.New("listMDMCommandsByHostIdentifier requires non-empty listOpts.Filters.HostIdentifier"))
	}

	// First, search for host by identifier (hostname, uuid, or hardware_serial).
	//
	// NOTE: We're not using existing methods like ds.HostIDsByIdentifier or
	// ds.HostLiteByIdentifier because those methods are poorly optimized for
	// the indexes we currently have on the hosts table.
	// They filter with disjunctive conditions like `hostname = ? OR uuid = ?` as well as
	// `? IN(hostname, uuid)`. These existing queries aren't really suited for either composite
	// indexes or indexes on individual columns, and the optimizer ends up with executions that
	// resort full table scans or minimally filtered results (when the optimizer is using
	// indexes on team id and the like. Full-text indexes might be an option, but we've had
	// difficulties managing those for the hosts table in the past.
	//
	// So we're writing a custom query here that uses a UNION with three subqueries, each targeting
	// a specific column index: hostname, uuid, and hardware_serial.

	identifier := listOpts.Filters.HostIdentifier
	whereTeam := ds.whereFilterHostsByTeams(teamFilter, "h")
	columns := "id, uuid, hardware_serial, hostname, platform, team_id"

	// TODO: Add index for `hostname` or remove query? If removing, we'd need to update API
	// documentation? Breaking change? For now, adding a secondary team filter inside hostname part
	// of the union subquery to narrow the scope somewhat
	stmt := `
SELECT ` + columns + ` FROM (
	SELECT ` + columns + ` FROM hosts h WHERE hostname = ? AND ` + whereTeam + `
	UNION SELECT ` + columns + ` FROM hosts WHERE uuid = ?
	UNION SELECT ` + columns + ` FROM hosts WHERE hardware_serial = ? ) h
WHERE ` + whereTeam

	var dest []fleet.Host // NOTE: we're using the hosts struct for convenience, but it will not be fully populated
	args := []any{identifier, identifier, identifier}
	err := sqlx.SelectContext(ctx, ds.reader(ctx), &dest, stmt, args...)
	switch {
	case err != nil:
		return nil, nil, nil, ctxerr.Wrap(ctx, err, "get host by identifier for mdm")
	case len(dest) == 0:
		// The lookup is filtered by team, so a host the caller can't see is not found too.
		return nil, nil, nil, ctxerr.Wrap(ctx, notFound("Host").WithName(identifier))
	case len(dest) > 1:
		// TODO: how should we handle this unexpected case?
		ds.logger.DebugContext(
			ctx, "list mdm commands: multiple hosts found for identifier",
			"identifier", identifier, "count", len(dest),
		)
	}

	if len(listOpts.Filters.CommandStatuses) > 0 {
		for _, h := range dest {
			if !fleet.ClassicMDMSupported(h.Platform) && !fleet.IsAndroidPlatform(h.Platform) || h.Platform == "windows" {
				return nil, nil, nil, &fleet.BadRequestError{
					Message: `Currently, "command_status" filter is only available for macOS, iOS, iPadOS, tvOS, and Android hosts.`,
				}
			}
		}
	}

	// Next, build the query to list MDM commands. If the found host(s) are on the same platform,
	// we can optimize the query by skipping the UNION ALL and using a single query targeted to the
	// platform.

	var appleStmt, winStmt, androidStmt string
	var appleParams, winParams, androidParams []any
	var appleUUIDs, winUUIDs, androidUUIDs []string
	byUUID := make(map[string]fleet.Host, len(dest)) // map UUID to host so that we can loop over command results to add hostname and team info and avoid joining hosts to commands in DB
	for _, h := range dest {
		if prev, ok := byUUID[h.UUID]; ok {
			// TODO: how should we handle this unexpected case?
			ds.logger.DebugContext(
				ctx, "list mdm commands: multiple hosts found for identifier",
				"keeping", fmt.Sprintf("id: %d uuid: %s serial: %s hostname: %s platform: %s fleet: %+v", h.ID, h.UUID, h.HardwareSerial, h.Hostname, h.Platform, h.TeamID),
				"skipping", fmt.Sprintf("id: %d uuid: %s serial: %s hostname: %s platform: %s fleet: %+v", prev.ID, prev.UUID, prev.HardwareSerial, prev.Hostname, prev.Platform, prev.TeamID),
			)
		}
		byUUID[h.UUID] = h
		switch {
		case fleet.ClassicMDMPlatform(h.Platform) == "darwin":
			appleUUIDs = append(appleUUIDs, h.UUID)
		case fleet.ClassicMDMPlatform(h.Platform) == "windows":
			// An unlinked Windows enrollment has host_uuid = '', which a blank UUID matches.
			if !isBlankHostUUID(h.UUID) {
				winUUIDs = append(winUUIDs, h.UUID)
			}
		case fleet.IsAndroidPlatform(h.Platform):
			androidUUIDs = append(androidUUIDs, h.UUID)
		}
	}

	if len(appleUUIDs) > 0 {
		appleParams = []any{appleUUIDs}
		appleStmt = `
SELECT
	nq.id AS host_uuid,
	nc.command_uuid,
	COALESCE(ncr.updated_at, nc.created_at) AS updated_at,
	COALESCE(NULLIF(ncr.status, ''), 'Pending') AS status,
	CASE
        WHEN COALESCE(NULLIF(ncr.status, ''), 'Pending') IN ('Pending', 'NotNow') THEN 'pending'
        WHEN COALESCE(NULLIF(ncr.status, ''), 'Pending') = 'Acknowledged' THEN 'ran'
        WHEN COALESCE(NULLIF(ncr.status, ''), 'Pending') = 'Error' THEN 'failed'
        ELSE 'pending'
    END AS command_status,
	request_type,
	nc.name,
	h.hostname
FROM
	nano_enrollment_queue nq
	JOIN nano_commands nc ON nq.command_uuid = nc.command_uuid
	JOIN hosts h ON h.uuid = nq.id
	LEFT JOIN nano_command_results ncr ON nq.id = ncr.id
		AND nc.command_uuid = ncr.command_uuid
WHERE
	nq.id IN(?) AND nq.active = 1`

		appleStmt, appleParams = addRequestTypeFilter(appleStmt, &listOpts.Filters, appleParams)
		appleStmt, appleParams = addAppleCommandStatusFilter(appleStmt, &listOpts.Filters, appleParams)
		appleStmt, appleParams, err = sqlx.In(appleStmt, appleParams...)
		if err != nil {
			return nil, nil, nil, ctxerr.Wrap(ctx, err, "prepare query to list MDM commands for Apple devices")
		}
	}

	if len(winUUIDs) > 0 {
		winParams = []any{winUUIDs}
		winStmt = `
	SELECT
		mwe.host_uuid,
		wq.command_uuid,
		wc.created_at AS updated_at,
		'101' AS status,
		'pending' AS command_status,
		wc.target_loc_uri AS request_type,
		NULL AS name,
		h.hostname
	FROM
		windows_mdm_command_queue wq
		JOIN mdm_windows_enrollments mwe ON mwe.id = wq.enrollment_id
		JOIN windows_mdm_commands wc ON wc.command_uuid = wq.command_uuid
		JOIN hosts h ON h.uuid = mwe.host_uuid

	WHERE
		mwe.host_uuid IN (?)
		AND wq.acked_at IS NULL

		%[1]s

	UNION

	SELECT
		mwe.host_uuid,
		wcr.command_uuid,
		COALESCE(wcr.updated_at, wc.created_at) AS updated_at,
		COALESCE(NULLIF(wcr.status_code, ''), '101') AS status,
		CASE
        WHEN COALESCE(
            NULLIF(wcr.status_code, ''),
            '101'
        ) = '101' THEN 'pending'
        WHEN CAST(
            COALESCE(
                NULLIF(wcr.status_code, ''),
                '101'
            ) AS UNSIGNED
        ) BETWEEN 200 AND 399 THEN 'ran'
        WHEN CAST(
            COALESCE(
                NULLIF(wcr.status_code, ''),
                '101'
            ) AS UNSIGNED
        ) >= 400 THEN 'failed'
    END AS command_status,
		wc.target_loc_uri AS request_type,
		NULL AS name,
		h.hostname
	FROM
		windows_mdm_command_results wcr
		JOIN mdm_windows_enrollments mwe ON mwe.id = wcr.enrollment_id
		JOIN windows_mdm_commands wc ON wc.command_uuid = wcr.command_uuid
		JOIN hosts h ON h.uuid = mwe.host_uuid
	WHERE
		mwe.host_uuid IN (?)

		%[1]s

	`

		var filterSQL string
		if listOpts.Filters.RequestType != "" {
			filterSQL = " AND wc.target_loc_uri = ?"
			winParams = append(winParams, listOpts.Filters.RequestType, winUUIDs, listOpts.Filters.RequestType)
		} else {
			winParams = append(winParams, winUUIDs)
		}

		winStmt = fmt.Sprintf(winStmt, filterSQL)

		winStmt, winParams, err = sqlx.In(winStmt, winParams...)
		if err != nil {
			return nil, nil, nil, ctxerr.Wrap(ctx, err, "prepare query to list MDM commands for Windows devices")
		}
	}

	if len(androidUUIDs) > 0 {
		androidParams = []any{androidUUIDs}
		androidStmt = `
SELECT
    c.host_uuid,
    c.command_uuid,
    c.updated_at,
    c.status,
    CASE c.status
        WHEN 'Pending' THEN 'pending'
        WHEN 'Acknowledged' THEN 'ran'
        WHEN 'Error' THEN 'failed'
        ELSE 'pending'
    END AS command_status,
    c.command_type AS request_type,
    NULL AS name,
    h.hostname
FROM mdm_android_commands c
INNER JOIN hosts h ON h.uuid = c.host_uuid
WHERE c.host_uuid IN (?)`

		if listOpts.Filters.RequestType != "" {
			androidStmt += " AND c.command_type = ?"
			androidParams = append(androidParams, listOpts.Filters.RequestType)
		}
		androidStmt, androidParams = addAndroidCommandStatusFilter(androidStmt, &listOpts.Filters, androidParams)
		androidStmt, androidParams, err = sqlx.In(androidStmt, androidParams...)
		if err != nil {
			return nil, nil, nil, ctxerr.Wrap(ctx, err, "prepare query to list MDM commands for Android devices")
		}
	}

	// predicates resolve against the unambiguous `u` projection — the inner
	// branches join multiple tables that all expose `command_uuid` / `updated_at`.
	// `WHERE TRUE` is required because the cursor helper picks AND vs WHERE by
	// substring-matching "where", picks AND from the inner branches, and would
	// otherwise emit a dangling `AND`. See https://github.com/fleetdm/fleet/issues/44422.
	var branches []string
	var params []any
	if len(appleUUIDs) > 0 {
		branches = append(branches, "("+appleStmt+")")
		params = append(params, appleParams...)
	}
	if len(winUUIDs) > 0 {
		branches = append(branches, "("+winStmt+")")
		params = append(params, winParams...)
	}
	if len(androidUUIDs) > 0 {
		branches = append(branches, "("+androidStmt+")")
		params = append(params, androidParams...)
	}
	if len(branches) == 0 {
		var metaData *fleet.PaginationMetadata
		if listOpts.IncludeMetadata {
			metaData = &fleet.PaginationMetadata{HasPreviousResults: listOpts.Page > 0}
		}
		return []*fleet.MDMCommand{}, nil, metaData, nil
	}

	unionAll := strings.Join(branches, " UNION ALL ")
	listStmt := fmt.Sprintf(`SELECT * FROM (%s) u WHERE TRUE`, unionAll)
	countStmt := fmt.Sprintf(`SELECT COUNT(1) FROM (%s) u`, unionAll)

	// TODO: Maybe move this to the service method? What about pagination metadata?
	if listOpts.OrderKey == "" {
		listOpts.OrderKey = "updated_at"
		listOpts.OrderDirection = fleet.OrderDescending
	}
	// // FIXME: We probably ought to modify how listOptionsFromRequest in transport.go applies the
	// // default order direction. Defaulting to ascending doesn't make sense for date fields like
	// // updated_at. List options are decoded by transport before the specific gets the request
	// // struct so there's no way apply a different default because at that point we can't tell if
	// // the direction was set by the user or not. One approach would be to have listOptionsFromRequest
	// // check if the order key is a date field (i.e. it ends with "_at") and default to descending
	// // in those cases.
	// if listOpts.OrderDirection == "" {
	// 	listOpts.OrderDirection = fleet.OrderDescending
	// }
	// Snapshot the params before the cursor helper appends to them. countStmt
	// has no cursor placeholder, so it must run with the pre-cursor args.
	countParams := slices.Clone(params)
	// Validate order_key against the closed allowlist before it reaches
	// ORDER BY (defense against SQL injection / information disclosure
	// via arbitrary column references).
	listStmt, params, err = appendListOptionsWithCursorToSQLSecure(listStmt, params, &listOpts.ListOptions, mdmCommandsOrderAllowlist)
	if err != nil {
		return nil, nil, nil, ctxerr.Wrap(ctx, err, "list commands pagination")
	}

	var results []*fleet.MDMCommand
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &results, listStmt, params...); err != nil {
		return nil, nil, nil, ctxerr.Wrap(ctx, err, "list commands")
	}

	var total *int64
	if len(listOpts.Filters.CommandStatuses) == 1 && listOpts.Filters.CommandStatuses[0] == fleet.MDMCommandStatusFilterPending {
		// Only get count if we only filter by pending
		if err := sqlx.GetContext(ctx, ds.reader(ctx), &total, countStmt, countParams...); err != nil {
			return nil, nil, nil, ctxerr.Wrap(ctx, err, "count commands")
		}
	}

	// Hostname is now projected in SQL on both branches; only team_id
	// still needs to be merged from the prefetched host lookup.
	for i := range results {
		if host, ok := byUUID[results[i].HostUUID]; ok {
			results[i].TeamID = host.TeamID
		}
	}

	var metaData *fleet.PaginationMetadata
	if listOpts.IncludeMetadata {
		metaData = &fleet.PaginationMetadata{HasPreviousResults: listOpts.Page > 0}
		if len(results) > int(listOpts.PerPage) { //nolint:gosec // dismiss G115
			metaData.HasNextResults = true
			results = results[:len(results)-1]
		}
	}

	return results, total, metaData, nil
}

func addRequestTypeFilter(stmt string, filter *fleet.MDMCommandFilters, params []interface{}) (string, []interface{}) {
	if filter.RequestType != "" {
		stmt += " AND request_type = ?"
		params = append(params, filter.RequestType)
	}

	return stmt, params
}

func addAppleCommandStatusFilter(stmt string, filter *fleet.MDMCommandFilters, params []any) (string, []any) {
	if len(filter.CommandStatuses) > 0 {
		stmt += " AND ("
		for i, status := range filter.CommandStatuses {
			if i > 0 {
				stmt += " OR "
			}
			switch status {
			case fleet.MDMCommandStatusFilterPending:
				stmt += " COALESCE(NULLIF(ncr.status, ''), 'Pending') IN ('Pending', 'NotNow')"
			case fleet.MDMCommandStatusFilterRan:
				stmt += " COALESCE(NULLIF(ncr.status, ''), 'Pending') = 'Acknowledged'"
			case fleet.MDMCommandStatusFilterFailed:
				stmt += " COALESCE(NULLIF(ncr.status, ''), 'Pending') = 'Error'"
			}

		}
		stmt += ")"
	}
	return stmt, params
}

func addAndroidCommandStatusFilter(stmt string, filter *fleet.MDMCommandFilters, params []any) (string, []any) {
	if len(filter.CommandStatuses) > 0 {
		stmt += " AND ("
		for i, status := range filter.CommandStatuses {
			if i > 0 {
				stmt += " OR "
			}
			switch status {
			case fleet.MDMCommandStatusFilterPending:
				stmt += " c.status = 'Pending'"
			case fleet.MDMCommandStatusFilterRan:
				stmt += " c.status = 'Acknowledged'"
			case fleet.MDMCommandStatusFilterFailed:
				stmt += " c.status = 'Error'"
			}
		}
		stmt += ")"
	}
	return stmt, params
}

func (ds *Datastore) getMDMCommand(ctx context.Context, q sqlx.QueryerContext, cmdUUID string) (*fleet.MDMCommand, error) {
	stmt := getCombinedMDMCommandsQuery() + "command_uuid = ?"

	var cmd fleet.MDMCommand
	if err := sqlx.GetContext(ctx, q, &cmd, stmt, cmdUUID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("MDMCommand").WithName(cmdUUID))
		}
		return nil, ctxerr.Wrap(ctx, err, "get mdm command by UUID")
	}
	return &cmd, nil
}

func (ds *Datastore) GetMDMProfileChecksums(ctx context.Context, teamID uint) (*fleet.MDMProfileChecksums, error) {
	const stmt = `
SELECT 'a' AS kind, identifier AS ` + "`key`" + `, checksum FROM mdm_apple_configuration_profiles WHERE team_id = ?
UNION ALL
SELECT 'd', name, UNHEX(MD5(raw_json)) FROM mdm_apple_declarations WHERE team_id = ?
UNION ALL
SELECT 'w', name, checksum FROM mdm_windows_configuration_profiles WHERE team_id = ?`
	var rows []struct {
		Kind     string `db:"kind"`
		Key      string `db:"key"`
		Checksum []byte `db:"checksum"`
	}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &rows, stmt, teamID, teamID, teamID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get mdm profile checksums")
	}
	res := &fleet.MDMProfileChecksums{
		AppleByIdentifier:  map[string][]byte{},
		DeclarationsByName: map[string][]byte{},
		WindowsByName:      map[string][]byte{},
	}
	for _, r := range rows {
		switch r.Kind {
		case "a":
			res.AppleByIdentifier[strings.ToLower(r.Key)] = r.Checksum
		case "d":
			res.DeclarationsByName[strings.ToLower(r.Key)] = r.Checksum
		case "w":
			res.WindowsByName[strings.ToLower(r.Key)] = r.Checksum
		}
	}
	return res, nil
}

func (ds *Datastore) BatchSetMDMProfiles(ctx context.Context, tmID *uint, macProfiles []*fleet.MDMAppleConfigProfile,
	winProfiles []*fleet.MDMWindowsConfigProfile, macDeclarations []*fleet.MDMAppleDeclaration, androidProfiles []*fleet.MDMAndroidConfigProfile, profilesVariablesByIdentifier []fleet.MDMProfileIdentifierFleetVariables,
) (updates fleet.MDMProfilesUpdates, err error) {
	var windowsRollupHostUUIDs, appleDeclRollupHostUUIDs []string
	err = ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var err error
		// Pass profilesVariablesByIdentifier to Windows profiles to save variable associations
		if updates.WindowsConfigProfile, windowsRollupHostUUIDs, err = ds.batchSetMDMWindowsProfilesDB(ctx, tx, tmID, winProfiles, profilesVariablesByIdentifier); err != nil {
			return ctxerr.Wrap(ctx, err, "batch set windows profiles")
		}

		// Apple profiles also support Fleet variables
		if updates.AppleConfigProfile, err = ds.batchSetMDMAppleProfilesDB(ctx, tx, tmID, macProfiles, profilesVariablesByIdentifier); err != nil {
			return ctxerr.Wrap(ctx, err, "batch set apple profiles")
		}

		if updates.AppleDeclaration, appleDeclRollupHostUUIDs, err = ds.batchSetMDMAppleDeclarations(ctx, tx, tmID, macDeclarations, profilesVariablesByIdentifier); err != nil {
			return ctxerr.Wrap(ctx, err, "batch set apple declarations")
		}

		if updates.AndroidConfigProfile, err = ds.batchSetMDMAndroidProfiles(ctx, tx, tmID, androidProfiles, profilesVariablesByIdentifier); err != nil {
			return ctxerr.Wrap(ctx, err, "batch set android profiles")
		}

		// Track the team's OS-update (software update) profile/declaration within
		// this transaction so the tracking row commits atomically with the batch.
		// Batch replaces profiles, so a removed OS-update profile clears its
		// tracking row via ON DELETE CASCADE.
		if err := batchTrackUpdateConfigProfilesDB(ctx, tx, tmID, winProfiles, macDeclarations); err != nil {
			return ctxerr.Wrap(ctx, err, "tracking software update profiles")
		}

		return nil
	})
	if err == nil {
		// Post-commit async refresh of the Windows and Apple declaration rollups for hosts whose rows were deleted by
		// the batch set; a crash before it completes is healed by the hourly reconcile.
		ds.dispatchWindowsProfilesStatusRollupRefresh(ctx, windowsRollupHostUUIDs)
		ds.dispatchAppleStatusRollupRefresh(ctx, appleDeclarationsStatusRollup, appleDeclRollupHostUUIDs)
	}
	return updates, err
}

// batchTrackUpdateConfigProfilesDB records any OS-update (software update) Windows
// profile or Apple declaration in the batch as the team's OS-update profile. The
// caller (BatchSetMDMProfiles) enforces at most one of each per team, and the
// inserts are idempotent, so this safely re-applies an unchanged profile.
func batchTrackUpdateConfigProfilesDB(ctx context.Context, tx sqlx.ExtContext, tmID *uint, winProfiles []*fleet.MDMWindowsConfigProfile, macDeclarations []*fleet.MDMAppleDeclaration) error {
	var teamID uint
	if tmID != nil {
		teamID = *tmID
	}

	for _, p := range winProfiles {
		if !fleet.ProfileTargetsReservedLocURI(p.SyncML, syncml.FleetOSUpdateTargetLocURI) {
			continue
		}
		var profileUUID string
		if err := sqlx.GetContext(ctx, tx, &profileUUID,
			`SELECT profile_uuid FROM mdm_windows_configuration_profiles WHERE team_id = ? AND name = ?`, teamID, p.Name); err != nil {
			return ctxerr.Wrap(ctx, err, "getting windows profile uuid")
		}
		const stmt = `INSERT INTO mdm_configuration_profile_update_settings (windows_profile_uuid) VALUES (?)
			ON DUPLICATE KEY UPDATE windows_profile_uuid = windows_profile_uuid`
		if _, err := tx.ExecContext(ctx, stmt, profileUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "insert windows update config profile")
		}
	}

	for _, d := range macDeclarations {
		rawDecl, err := fleet.GetRawDeclarationValues(d.RawJSON)
		if err != nil || rawDecl.Type != apple_mdm.DeclarationTypeSoftwareUpdate {
			continue
		}
		var declUUID string
		if err := sqlx.GetContext(ctx, tx, &declUUID,
			`SELECT declaration_uuid FROM mdm_apple_declarations WHERE team_id = ? AND identifier = ?`, teamID, d.Identifier); err != nil {
			return ctxerr.Wrap(ctx, err, "getting apple declaration uuid")
		}
		const stmt = `INSERT INTO mdm_configuration_profile_update_settings (apple_declaration_uuid) VALUES (?)
			ON DUPLICATE KEY UPDATE apple_declaration_uuid = apple_declaration_uuid`
		if _, err := tx.ExecContext(ctx, stmt, declUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "insert apple update config profile")
		}
	}

	return nil
}

func (ds *Datastore) ListMDMConfigProfiles(ctx context.Context, teamID *uint, labelFilter fleet.MDMConfigProfileLabelFilter, opt fleet.ListOptions) ([]*fleet.MDMConfigProfilePayload, *fleet.PaginationMetadata, error) {
	// this lists custom profiles, it explicitly filters out the fleet-reserved
	// ones (reserved identifiers for Apple profiles, reserved names for Windows).

	var profs []*fleet.MDMConfigProfilePayload

	const selectStmt = `
SELECT
	profile_uuid,
	team_id,
	name,
	description,
	scope,
	platform,
	identifier,
	checksum,
	created_at,
	uploaded_at,
	self_service,
	hidden
FROM (
	SELECT
		profile_uuid,
		team_id,
		name,
		description,
		scope,
		'darwin' as platform,
		identifier,
		checksum,
		created_at,
		uploaded_at,
		self_service,
		hidden
	FROM
		mdm_apple_configuration_profiles
	WHERE
		team_id = ? AND
		identifier NOT IN (?)

	UNION ALL

	SELECT
		profile_uuid,
		team_id,
		name,
		description,
		'' as scope,
		'windows' as platform,
		'' as identifier,
		'' as checksum,
		created_at,
		uploaded_at,
		0 AS self_service,
		hidden
	FROM
		mdm_windows_configuration_profiles
	WHERE
		team_id = ? AND
		name NOT IN (?)

	UNION ALL

	SELECT
		declaration_uuid AS profile_uuid,
		team_id,
		name,
		description,
		scope,
		'darwin' AS platform,
		identifier,
		token AS checksum,
		created_at,
		uploaded_at,
		0 AS self_service,
		hidden
	FROM mdm_apple_declarations
	WHERE team_id = ? AND
		name NOT IN (?)

		UNION ALL

	SELECT
		profile_uuid,
		team_id,
		name,
		description,
		'' AS scope,
		'android' AS platform,
		'' AS identifier,
		'' AS checksum,
		created_at,
		uploaded_at,
		0 AS self_service,
		hidden
	FROM mdm_android_configuration_profiles
	WHERE team_id = ? AND
		name NOT IN (?)
) as combined_profiles
`

	var globalOrTeamID uint
	if teamID != nil {
		globalOrTeamID = *teamID
	}

	fleetIdentsMap := mobileconfig.FleetPayloadIdentifiers()
	fleetIdentifiers := make([]string, 0, len(fleetIdentsMap))
	for k := range fleetIdentsMap {
		fleetIdentifiers = append(fleetIdentifiers, k)
	}
	fleetNamesMap := mdm.FleetReservedProfileNames()
	fleetNames := make([]string, 0, len(fleetNamesMap))
	for k := range fleetNamesMap {
		fleetNames = append(fleetNames, k)
	}

	args := []any{globalOrTeamID, fleetIdentifiers, globalOrTeamID, fleetNames, globalOrTeamID, fleetNames, globalOrTeamID, fleetNames}
	stmt := selectStmt + " WHERE TRUE"
	stmt, args = searchLike(stmt, args, opt.MatchQuery, "name")
	// Profile UUIDs are unique across platforms, so matching profile_uuid
	// covers every profile table.
	const labelTargetFilter = `
	AND (
		profile_uuid IN (
			SELECT COALESCE(apple_profile_uuid, windows_profile_uuid, android_profile_uuid)
			FROM mdm_configuration_profile_labels
			WHERE label_id IN (?) AND exclude = ?
		)
		OR profile_uuid IN (
			SELECT apple_declaration_uuid
			FROM mdm_declaration_labels
			WHERE label_id IN (?) AND exclude = ?
		)
	)`
	if len(labelFilter.LabelIDs) > 0 {
		stmt += labelTargetFilter
		args = append(args, labelFilter.LabelIDs, false, labelFilter.LabelIDs, false)
	}
	if len(labelFilter.ExcludeLabelIDs) > 0 {
		stmt += labelTargetFilter
		args = append(args, labelFilter.ExcludeLabelIDs, true, labelFilter.ExcludeLabelIDs, true)
	}
	stmt, args, err := appendListOptionsWithCursorToSQLSecure(stmt, args, &opt, mdmConfigProfilesAllowedOrderKeys)
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "list MDM config profiles")
	}

	stmt, args, err = sqlx.In(stmt, args...)
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "sqlx.In ListMDMConfigProfiles")
	}

	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &profs, stmt, args...); err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "select profiles")
	}

	var metaData *fleet.PaginationMetadata
	if opt.IncludeMetadata {
		metaData = &fleet.PaginationMetadata{HasPreviousResults: opt.Page > 0}
		if len(profs) > int(opt.PerPage) { //nolint:gosec // dismiss G115
			metaData.HasNextResults = true
			profs = profs[:len(profs)-1]
		}
	}

	// load the labels associated with those profiles
	var winProfUUIDs, macProfUUIDs, androidProfUUIDs, macDeclUUIDs []string
	for _, prof := range profs {
		switch prof.Platform {
		case "windows":
			winProfUUIDs = append(winProfUUIDs, prof.ProfileUUID)
		case "android":
			androidProfUUIDs = append(androidProfUUIDs, prof.ProfileUUID)
		default:
			if strings.HasPrefix(prof.ProfileUUID, fleet.MDMAppleDeclarationUUIDPrefix) {
				macDeclUUIDs = append(macDeclUUIDs, prof.ProfileUUID)
				continue
			}

			macProfUUIDs = append(macProfUUIDs, prof.ProfileUUID)
		}
	}
	labels, err := ds.listProfileLabelsForProfiles(ctx, winProfUUIDs, macProfUUIDs, androidProfUUIDs, macDeclUUIDs)
	if err != nil {
		return nil, nil, err
	}

	// PayloadDisplayName can differ from the stored name once an admin renames
	// the profile. Read it for this page only, rather than pulling every
	// mobileconfig through the paginated UNION.
	if len(macProfUUIDs) > 0 {
		var contents []struct {
			ProfileUUID  string `db:"profile_uuid"`
			Mobileconfig []byte `db:"mobileconfig"`
		}
		stmt, args, err := sqlx.In(
			`SELECT profile_uuid, mobileconfig FROM mdm_apple_configuration_profiles WHERE profile_uuid IN (?)`,
			macProfUUIDs)
		if err != nil {
			return nil, nil, ctxerr.Wrap(ctx, err, "sqlx.In profile contents")
		}
		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &contents, stmt, args...); err != nil {
			return nil, nil, ctxerr.Wrap(ctx, err, "select profile contents")
		}
		displayNames := make(map[string]string, len(contents))
		for _, c := range contents {
			displayNames[c.ProfileUUID] = fleet.PayloadDisplayNameFromMobileconfig(c.Mobileconfig)
		}
		for _, prof := range profs {
			if name, ok := displayNames[prof.ProfileUUID]; ok {
				prof.PayloadDisplayName = name
			}
		}
	}

	// match the labels with their profiles
	profMap := make(map[string]*fleet.MDMConfigProfilePayload, len(profs))
	for _, prof := range profs {
		profMap[prof.ProfileUUID] = prof
	}
	for _, label := range labels {
		if prof, ok := profMap[label.ProfileUUID]; ok {
			switch {
			case label.Exclude && label.RequireAll:
				// this should never happen so log it for debugging
				ds.logger.DebugContext(
					ctx, "unsupported profile label: cannot be both exclude and require all",
					"profile_uuid", label.ProfileUUID,
					"label_name", label.LabelName,
				)
			case label.Exclude && !label.RequireAll:
				prof.LabelsExcludeAny = append(prof.LabelsExcludeAny, label)
			case !label.Exclude && !label.RequireAll:
				prof.LabelsIncludeAny = append(prof.LabelsIncludeAny, label)
			default:
				// default include all
				prof.LabelsIncludeAll = append(prof.LabelsIncludeAll, label)
			}
		}
	}

	activations, err := ds.getCustomActivationsForDeclarations(ctx, macDeclUUIDs)
	if err != nil {
		return nil, nil, err
	}
	for declUUID, rawJSON := range activations {
		if prof, ok := profMap[declUUID]; ok {
			prof.Activation = rawJSON
		}
	}

	return profs, metaData, nil
}

// Declarations without one are absent from the map, so callers leave
// MDMConfigProfilePayload.Activation unset and it's omitted from the response.
func (ds *Datastore) getCustomActivationsForDeclarations(ctx context.Context, declUUIDs []string) (map[string][]byte, error) {
	if len(declUUIDs) == 0 {
		return nil, nil
	}

	const selectStmt = `SELECT declaration_uuid, raw_json FROM mdm_apple_ddm_activations WHERE declaration_uuid IN (?)`
	stmt, args, err := sqlx.In(selectStmt, declUUIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "sqlx.In get declaration activations")
	}

	var rows []struct {
		DeclarationUUID string `db:"declaration_uuid"`
		RawJSON         []byte `db:"raw_json"`
	}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &rows, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "select declaration activations")
	}

	activations := make(map[string][]byte, len(rows))
	for _, r := range rows {
		activations[r.DeclarationUUID] = r.RawJSON
	}
	return activations, nil
}

func (ds *Datastore) listProfileLabelsForProfiles(ctx context.Context, winProfUUIDs, macProfUUIDs, androidProfUUIDs, macDeclUUIDs []string) ([]fleet.ConfigurationProfileLabel, error) {
	// load the labels associated with those profiles
	const labelsStmt = `
SELECT
	COALESCE(mcpl.apple_profile_uuid, mcpl.windows_profile_uuid, mcpl.android_profile_uuid) as profile_uuid,
	COALESCE(l.name, '') as label_name,
	COALESCE(mcpl.label_id, 0) as label_id,
	IF(mcpl.label_id IS NULL, 1, 0) as broken,
	mcpl.exclude,
	mcpl.require_all
FROM
	mdm_configuration_profile_labels mcpl
	LEFT JOIN labels l ON l.id = mcpl.label_id
WHERE
	mcpl.apple_profile_uuid IN (?) OR
	mcpl.windows_profile_uuid IN (?) OR
	mcpl.android_profile_uuid IN (?)
UNION ALL
SELECT
	mdl.apple_declaration_uuid as profile_uuid,
	COALESCE(l.name, '') as label_name,
	COALESCE(mdl.label_id, 0) as label_id,
	IF(mdl.label_id IS NULL, 1, 0) as broken,
	mdl.exclude,
	mdl.require_all
FROM
	mdm_declaration_labels mdl
	LEFT JOIN labels l ON l.id = mdl.label_id
WHERE
	mdl.apple_declaration_uuid IN (?)
ORDER BY
	profile_uuid, label_name
`
	// ensure there's at least one (non-matching) value in the slice so the IN
	// clause is valid
	if len(winProfUUIDs) == 0 {
		winProfUUIDs = []string{"-"}
	}
	if len(macProfUUIDs) == 0 {
		macProfUUIDs = []string{"-"}
	}
	if len(androidProfUUIDs) == 0 {
		androidProfUUIDs = []string{"-"}
	}
	if len(macDeclUUIDs) == 0 {
		macDeclUUIDs = []string{"-"}
	}

	stmt, args, err := sqlx.In(labelsStmt, macProfUUIDs, winProfUUIDs, androidProfUUIDs, macDeclUUIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "sqlx.In to list labels for profiles")
	}

	var labels []fleet.ConfigurationProfileLabel
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &labels, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "select profiles labels")
	}
	return labels, nil
}

// CleanupAllHostMDMProfilesForPlatform deletes every row from the host MDM profile tables for the given platform
// (including verified/failed, not just pending) and, for Apple, soft-disables nano_enrollments so the Apple profile
// reconciler does not recreate pending rows after MDM is re-enabled. Called when MDM is toggled off globally.
//
// The platform argument is a platform family. Passing any of "darwin", "ios", "ipados" or "tvos" cleans up all the
// Apple platforms, because Apple MDM is controlled by a single AppConfig.MDM.EnabledAndConfigured flag.
//
// host_mdm.server_url and host_mdm.mdm_id are intentionally preserved. The Apple host_mdm upsert path
// (upsertMDMAppleHostMDMInfoDB) only updates enrolled on duplicate-key, so clearing those columns here would leave them
// blank for iOS/iPadOS/tvOS hosts (which have no osquery to repopulate them) after a re-enable cycle.
func (ds *Datastore) CleanupAllHostMDMProfilesForPlatform(ctx context.Context, platform string) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		switch platform {
		case "darwin", "ios", "ipados", "tvos":
			// The Apple reconciler filters on nano_enrollments.enabled = 1, so this prevents pending rows from being recreated when
			// Apple MDM is re-enabled with a new APNS cert.
			if _, err := tx.ExecContext(ctx,
				`UPDATE nano_enrollments SET enabled = 0, token_update_tally = 0 WHERE enabled = 1`); err != nil {
				return ctxerr.Wrap(ctx, err, "disabling nano_enrollments")
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM host_mdm_apple_profiles`); err != nil {
				return ctxerr.Wrap(ctx, err, "deleting all rows from host_mdm_apple_profiles")
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM host_mdm_apple_declarations`); err != nil {
				return ctxerr.Wrap(ctx, err, "deleting all rows from host_mdm_apple_declarations")
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM host_mdm_apple_profiles_status`); err != nil {
				return ctxerr.Wrap(ctx, err, "deleting all rows from host_mdm_apple_profiles_status")
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM host_mdm_apple_declarations_status`); err != nil {
				return ctxerr.Wrap(ctx, err, "deleting all rows from host_mdm_apple_declarations_status")
			}
		case "windows":
			if _, err := tx.ExecContext(ctx, `DELETE FROM host_mdm_windows_profiles`); err != nil {
				return ctxerr.Wrap(ctx, err, "deleting all rows from host_mdm_windows_profiles")
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM host_mdm_windows_profiles_status`); err != nil {
				return ctxerr.Wrap(ctx, err, "deleting all rows from host_mdm_windows_profiles_status")
			}
		default:
			return ctxerr.Errorf(ctx, "unsupported platform %s for MDM profile cleanup", platform)
		}
		return nil
	})
}

func (ds *Datastore) BulkSetPendingMDMHostProfiles(
	ctx context.Context,
	hostIDs, teamIDs []uint,
	profileUUIDs, hostUUIDs []string,
) (updates fleet.MDMProfilesUpdates, err error) {
	// Android profiles reconcile eagerly inside one transaction here.
	// Apple profile, Apple declaration, and Windows profile reconciliation is
	// intentionally NOT performed synchronously in production: the
	// profile manager crons processes bounded host-window batches
	// (see ReconcileWindowsProfiles or ReconcileAppleProfilesBatched) so large populations converge across
	// multiple 30s ticks. Doing it synchronously on top of large team
	// transfers ties up the writer for minutes and starves ambient
	// MDM/osquery checkins of row locks on host_mdm_windows_profiles.
	err = ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var innerErr error
		updates, innerErr = ds.bulkSetPendingMDMHostProfilesDB(ctx, tx, hostIDs, teamIDs, profileUUIDs, hostUUIDs)
		return innerErr
	})
	if err != nil {
		return updates, err
	}

	return updates, nil
}

// Note that team ID 0 is used for profiles that apply to hosts in no team
// (i.e. pass 0 in that case as part of the teamIDs slice). Only one of the
// slice arguments can have values.
//
// This runs Android profile reconciliation inside the caller-provided transaction.
// Apple profile, Apple declaration, and Windows profile
// reconciliation is NOT performed here;
func (ds *Datastore) bulkSetPendingMDMHostProfilesDB(
	ctx context.Context,
	tx sqlx.ExtContext,
	hostIDs, teamIDs []uint,
	profileUUIDs, hostUUIDs []string,
) (updates fleet.MDMProfilesUpdates, err error) {
	var (
		countArgs        int
		androidProfUUIDs []string
	)

	if len(hostIDs) > 0 {
		countArgs++
	}
	if len(teamIDs) > 0 {
		countArgs++
	}
	if len(profileUUIDs) > 0 {
		countArgs++

		// This method only reconciles Android profiles synchronously; Apple
		// and Windows profiles are reconciled by their respective crons, so any
		// non-Android UUIDs here are simply ignored.
		for _, puid := range profileUUIDs {
			if strings.HasPrefix(puid, fleet.MDMAndroidProfileUUIDPrefix) {
				androidProfUUIDs = append(androidProfUUIDs, puid)
			}
		}
	}
	if len(hostUUIDs) > 0 {
		countArgs++
	}
	if countArgs > 1 {
		return updates, errors.New("only one of hostIDs, teamIDs, profileUUIDs or hostUUIDs can be provided")
	}
	if countArgs == 0 {
		return updates, nil
	}

	// If the caller passed only non-Android profiles, there is nothing for this
	// Android-only path to do. Returning here avoids falling through to the
	// switch below with no matching case, which would leave uuidStmt empty and
	// fail later in sqlx.In with a confusing error.
	if len(profileUUIDs) > 0 && len(androidProfUUIDs) == 0 {
		return updates, nil
	}

	var (
		hosts    []fleet.Host
		args     []any
		uuidStmt string
	)

	switch {
	case len(hostUUIDs) > 0:
		// Batched: a team transfer or bulk operation can pass more host
		// identifiers than MySQL allows placeholders for in one statement. No
		// dedupe needed here: a repeated identifier only costs a duplicate entry
		// in androidHosts below, which the caller uses solely as a non-empty check.
		if err := common_mysql.BatchProcessSimple(hostUUIDs, hostIDsFanoutBatchSize, func(batch []string) error {
			inStmt, args, err := sqlx.In(`SELECT uuid, platform FROM hosts WHERE uuid IN (?)`, batch)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "prepare query to load host UUIDs")
			}
			var batchHosts []fleet.Host
			if err := sqlx.SelectContext(ctx, tx, &batchHosts, inStmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "execute query to load host UUIDs")
			}
			hosts = append(hosts, batchHosts...)
			return nil
		}); err != nil {
			return updates, err
		}

	case len(hostIDs) > 0:
		if err := common_mysql.BatchProcessSimple(hostIDs, hostIDsFanoutBatchSize, func(batch []uint) error {
			inStmt, args, err := sqlx.In(`SELECT uuid, platform FROM hosts WHERE id IN (?)`, batch)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "prepare query to load host UUIDs")
			}
			var batchHosts []fleet.Host
			if err := sqlx.SelectContext(ctx, tx, &batchHosts, inStmt, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "execute query to load host UUIDs")
			}
			hosts = append(hosts, batchHosts...)
			return nil
		}); err != nil {
			return updates, err
		}

	case len(teamIDs) > 0:
		// TODO: if a very large number (~65K) of team IDs was provided, could
		// result in too many placeholders (not an immediate concern).
		uuidStmt = `SELECT uuid, platform FROM hosts WHERE `
		if len(teamIDs) == 1 && teamIDs[0] == 0 {
			uuidStmt += `team_id IS NULL`
		} else {
			uuidStmt += `team_id IN (?)`
			args = append(args, teamIDs)
			for _, tmID := range teamIDs {
				if tmID == 0 {
					uuidStmt += ` OR team_id IS NULL`
					break
				}
			}
		}

	case len(androidProfUUIDs) > 0:
		// TODO: if a very large number (~65K/2) of profile IDs was provided, could
		// result in too many placeholders (not an immediate concern).
		uuidStmt = `
SELECT DISTINCT h.uuid, h.platform
FROM hosts h
JOIN mdm_android_configuration_profiles maap
	ON h.team_id = maap.team_id OR (h.team_id IS NULL AND maap.team_id = 0)
LEFT JOIN host_mdm_android_profiles hmap
	ON h.uuid = hmap.host_uuid
WHERE
	maap.profile_uuid IN (?) AND h.platform = 'android'
OR
	hmap.profile_uuid IN (?) AND h.platform = 'android'`
		args = append(args, androidProfUUIDs, androidProfUUIDs)
	}

	// TODO: this could be optimized to avoid querying for platform when
	// profileIDs or profileUUIDs are provided.
	if uuidStmt != "" {
		uuidStmt, args, err := sqlx.In(uuidStmt, args...)
		if err != nil {
			return updates, ctxerr.Wrap(ctx, err, "prepare query to load host UUIDs")
		}
		if err := sqlx.SelectContext(ctx, tx, &hosts, uuidStmt, args...); err != nil {
			return updates, ctxerr.Wrap(ctx, err, "execute query to load host UUIDs")
		}
	}

	var androidHosts []string
	for _, h := range hosts {
		switch h.Platform {
		case "android":
			androidHosts = append(androidHosts, h.UUID)
		default:
			ds.logger.DebugContext(
				ctx, "tried to set profile status for a host with unsupported platform",
				"platform", h.Platform,
				"host_uuid", h.UUID,
			)
		}
	}

	updates.AndroidConfigProfile, err = ds.bulkSetPendingMDMAndroidHostProfilesDB(ctx, androidHosts)
	if err != nil {
		return updates, ctxerr.Wrap(ctx, err, "bulk set pending android host profiles")
	}

	return updates, nil
}

func (ds *Datastore) UpdateHostMDMProfilesVerification(ctx context.Context, host *fleet.Host, toVerify, toFail, toRetry []string) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		if err := setMDMProfilesVerifiedDB(ctx, tx, host, toVerify); err != nil {
			return err
		}
		if err := setMDMProfilesFailedDB(ctx, tx, host, toFail); err != nil {
			return err
		}
		if err := setMDMProfilesRetryDB(ctx, tx, host, toRetry); err != nil {
			return err
		}
		// Refresh the per-host Windows profile status rollup in the same transaction. Only the Apple profile verifier calls this today
		// (2026/07/21), but the helpers support the windows platform, so keep the rollup invariant intact for any future caller.
		if host.Platform == "windows" {
			if err := updateWindowsProfilesStatusRollupDB(ctx, tx, []string{host.UUID}, true); err != nil {
				return ctxerr.Wrap(ctx, err, "updating windows profiles status rollup after verification update")
			}
			return nil
		}
		if err := appleProfilesStatusRollup.refreshDB(ctx, tx, []string{host.UUID}, true); err != nil {
			return ctxerr.Wrap(ctx, err, "updating apple profiles status rollup after verification update")
		}
		return nil
	})
}

func (ds *Datastore) RetryHostMDMAppleProfileByCommandUUID(ctx context.Context, hostUUID, cmdUUID string) error {
	const stmt = `
UPDATE
	host_mdm_apple_profiles
SET
	status = NULL,
	detail = '',
	retries = retries + 1
WHERE
	host_uuid = ?
	AND command_uuid = ?
	AND operation_type = ?
	AND status IS NOT NULL`

	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		res, err := tx.ExecContext(ctx, stmt, hostUUID, cmdUUID, fleet.MDMOperationTypeInstall)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "setting retry host profile by command uuid")
		}
		if n, _ := res.RowsAffected(); n == 0 {
			// the row now tracks a different command (or was removed), so the result is stale
			return nil
		}
		if err := appleProfilesStatusRollup.refreshDB(ctx, tx, []string{hostUUID}, true); err != nil {
			return ctxerr.Wrap(ctx, err, "updating apple profiles status rollup after retry update")
		}
		return nil
	})
}

// setMDMProfilesRetryDB sets the status of the given identifiers to retry (nil) and increments the retry count
func setMDMProfilesRetryDB(ctx context.Context, tx sqlx.ExtContext, host *fleet.Host, identifiersOrNames []string) error {
	if len(identifiersOrNames) == 0 {
		return nil
	}

	const baseStmt = `
UPDATE
	%s
SET
	status = NULL,
	detail = '',
	retries = retries + 1
WHERE
	host_uuid = ?
	AND operation_type = ?
	-- do not increment retry unnecessarily if the status is already null, no MDM command was sent
	AND status IS NOT NULL
	AND %s IN(?)`

	args := []interface{}{
		host.UUID,
		fleet.MDMOperationTypeInstall,
		identifiersOrNames,
	}

	var stmt string
	switch host.Platform {
	case "darwin", "ios", "ipados", "tvos":
		stmt = fmt.Sprintf(baseStmt, "host_mdm_apple_profiles", "profile_identifier")
	case "windows":
		stmt = fmt.Sprintf(baseStmt, "host_mdm_windows_profiles", "profile_name")
	default:
		return fmt.Errorf("unsupported platform %s", host.Platform)
	}
	stmt, args, err := sqlx.In(stmt, args...)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "building sql statement to set retry host profiles")
	}

	if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "setting retry host profiles")
	}
	return nil
}

// setMDMProfilesFailedDB sets the status of the given identifiers to failed if the current status
// is verifying or verified. It also sets the detail to a message indicating that the profile was
// either verifying or verified. Only profiles with the install operation type are updated.
func setMDMProfilesFailedDB(ctx context.Context, tx sqlx.ExtContext, host *fleet.Host, identifiersOrNames []string) error {
	if len(identifiersOrNames) == 0 {
		return nil
	}

	const baseStmt = `
UPDATE
	%s
SET
	detail = if(status = ?, ?, ?),
	status = ?
WHERE
	host_uuid = ?
	AND status IN(?)
	AND operation_type = ?
	AND %s IN(?)`

	var stmt string
	switch host.Platform {
	case "darwin", "ios", "ipados", "tvos":
		stmt = fmt.Sprintf(baseStmt, "host_mdm_apple_profiles", "profile_identifier")
	case "windows":
		stmt = fmt.Sprintf(baseStmt, "host_mdm_windows_profiles", "profile_name")
	default:
		return fmt.Errorf("unsupported platform %s", host.Platform)
	}

	args := []interface{}{
		fleet.MDMDeliveryVerifying,
		fleet.HostMDMProfileDetailFailedWasVerifying,
		fleet.HostMDMProfileDetailFailedWasVerified,
		fleet.MDMDeliveryFailed,
		host.UUID,
		[]interface{}{
			fleet.MDMDeliveryVerifying,
			fleet.MDMDeliveryVerified,
		},
		fleet.MDMOperationTypeInstall,
		identifiersOrNames,
	}
	stmt, args, err := sqlx.In(stmt, args...)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "building sql statement to set failed host profiles")
	}

	if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "setting failed host profiles")
	}
	return nil
}

// setMDMProfilesVerifiedDB sets the status of the given identifiers to verified if the current
// status is verifying. Only profiles with the install operation type are updated.
func setMDMProfilesVerifiedDB(ctx context.Context, tx sqlx.ExtContext, host *fleet.Host, identifiersOrNames []string) error {
	if len(identifiersOrNames) == 0 {
		return nil
	}

	const baseStmt = `
UPDATE
	%s
SET
	detail = '',
	status = ?
WHERE
	host_uuid = ?
	AND status IN(?)
	AND operation_type = ?
	AND %s IN(?)`

	var stmt string
	switch host.Platform {
	case "darwin", "ios", "ipados", "tvos":
		stmt = fmt.Sprintf(baseStmt, "host_mdm_apple_profiles", "profile_identifier")
	case "windows":
		stmt = fmt.Sprintf(baseStmt, "host_mdm_windows_profiles", "profile_name")
	default:
		return fmt.Errorf("unsupported platform %s", host.Platform)
	}

	args := []interface{}{
		fleet.MDMDeliveryVerified,
		host.UUID,
		[]interface{}{
			fleet.MDMDeliveryPending,
			fleet.MDMDeliveryVerifying,
			fleet.MDMDeliveryFailed,
		},
		fleet.MDMOperationTypeInstall,
		identifiersOrNames,
	}
	stmt, args, err := sqlx.In(stmt, args...)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "building sql statement to set verified host macOS profiles")
	}

	if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "setting verified host profiles")
	}
	return nil
}

func (ds *Datastore) GetHostMDMProfilesExpectedForVerification(ctx context.Context, host *fleet.Host) (map[string]*fleet.ExpectedMDMProfile, error) {
	var teamID uint
	if host.TeamID != nil {
		teamID = *host.TeamID
	}

	switch host.Platform {
	case "darwin", "ios", "ipados", "tvos":
		return ds.getHostMDMAppleProfilesExpectedForVerification(ctx, teamID, host)
	default:
		return nil, fmt.Errorf("unsupported platform: %s", host.Platform)
	}
}

func (ds *Datastore) getHostMDMAppleProfilesExpectedForVerification(ctx context.Context, teamID uint, host *fleet.Host) (map[string]*fleet.ExpectedMDMProfile, error) {
	stmt := `
-- profiles without labels
SELECT
	macp.profile_uuid AS profile_uuid,
	macp.identifier AS identifier,
	0 AS count_profile_labels,
	0 AS count_non_broken_labels,
	0 AS count_host_labels,
	earliest_install_date
FROM
	mdm_apple_configuration_profiles macp
	JOIN (
		SELECT
			checksum,
			min(uploaded_at) AS earliest_install_date
		FROM
			mdm_apple_configuration_profiles
		GROUP BY checksum
	) cs ON macp.checksum = cs.checksum
WHERE
	macp.team_id = ? AND
	NOT EXISTS (
		SELECT
			1
		FROM
			mdm_configuration_profile_labels mcpl
		WHERE
			mcpl.apple_profile_uuid = macp.profile_uuid
	) AND (
	 	-- not self_service or host has opted in
		macp.self_service = 0
		OR EXISTS (
			SELECT 1 FROM host_mdm_profile_opt_ins oi
			WHERE oi.host_uuid = ? AND oi.profile_uuid = macp.profile_uuid
		)
	)

UNION

-- include-all only (no exclude labels): host must be a member of every include label.
-- broken include labels disqualify the profile.
SELECT
	macp.profile_uuid AS profile_uuid,
	macp.identifier AS identifier,
	COUNT(*) AS count_profile_labels,
	COUNT(mcpl.label_id) AS count_non_broken_labels,
	COUNT(lm.label_id) AS count_host_labels,
	min(earliest_install_date) AS earliest_install_date
FROM
	mdm_apple_configuration_profiles macp
	JOIN (
		SELECT
			checksum,
			min(uploaded_at) AS earliest_install_date
		FROM
			mdm_apple_configuration_profiles
		GROUP BY checksum
	) cs ON macp.checksum = cs.checksum
	JOIN mdm_configuration_profile_labels mcpl
		ON mcpl.apple_profile_uuid = macp.profile_uuid AND mcpl.exclude = 0 AND mcpl.require_all = 1
	LEFT OUTER JOIN label_membership lm
		ON lm.label_id = mcpl.label_id AND lm.host_id = ?
WHERE
	macp.team_id = ? AND
	NOT EXISTS (
		SELECT 1 FROM mdm_configuration_profile_labels
		WHERE apple_profile_uuid = macp.profile_uuid AND exclude = 1
	) AND (
	 	-- not self_service or host has opted in
		macp.self_service = 0
		OR EXISTS (
			SELECT 1 FROM host_mdm_profile_opt_ins oi
			WHERE oi.host_uuid = ? AND oi.profile_uuid = macp.profile_uuid
		)
	)
GROUP BY
	profile_uuid, identifier
HAVING
	count_profile_labels > 0 AND
	count_host_labels = count_profile_labels

UNION

-- exclude-any only (no include labels): host must NOT be a member of any exclude label.
-- broken or not-yet-scanned dynamic exclude labels disqualify the profile.
SELECT
	macp.profile_uuid AS profile_uuid,
	macp.identifier AS identifier,
	COUNT(*) AS count_profile_labels,
	COUNT(mcpl.label_id) AS count_non_broken_labels,
	COUNT(lm.label_id) AS count_host_labels,
	min(earliest_install_date) AS earliest_install_date
FROM
	mdm_apple_configuration_profiles macp
	JOIN (
		SELECT
			checksum,
			min(uploaded_at) AS earliest_install_date
		FROM
			mdm_apple_configuration_profiles
		GROUP BY checksum
	) cs ON macp.checksum = cs.checksum
	JOIN mdm_configuration_profile_labels mcpl
		ON mcpl.apple_profile_uuid = macp.profile_uuid AND mcpl.exclude = 1
	LEFT OUTER JOIN label_membership lm
		ON lm.label_id = mcpl.label_id AND lm.host_id = ?
WHERE
	macp.team_id = ? AND
	NOT EXISTS (
		SELECT 1 FROM mdm_configuration_profile_labels
		WHERE apple_profile_uuid = macp.profile_uuid AND exclude = 0
	) AND (
	 	-- not self_service or host has opted in
		macp.self_service = 0
		OR EXISTS (
			SELECT 1 FROM host_mdm_profile_opt_ins oi
			WHERE oi.host_uuid = ? AND oi.profile_uuid = macp.profile_uuid
		)
	)
GROUP BY
	profile_uuid, identifier
HAVING
	-- considers only the profiles with labels, without any broken label, and with the host not in any label
	count_profile_labels > 0 AND
	count_profile_labels = count_non_broken_labels AND
	count_host_labels = 0

UNION

-- include-any only (no exclude labels): host must be a member of at least one include label.
-- broken include labels are skipped (host can't be a member of a deleted label).
SELECT
	macp.profile_uuid AS profile_uuid,
	macp.identifier AS identifier,
	COUNT(*) AS count_profile_labels,
	COUNT(mcpl.label_id) AS count_non_broken_labels,
	COUNT(lm.label_id) AS count_host_labels,
	min(earliest_install_date) AS earliest_install_date
FROM
	mdm_apple_configuration_profiles macp
	JOIN (
		SELECT
			checksum,
			min(uploaded_at) AS earliest_install_date
		FROM
			mdm_apple_configuration_profiles
		GROUP BY checksum
	) cs ON macp.checksum = cs.checksum
	JOIN mdm_configuration_profile_labels mcpl
		ON mcpl.apple_profile_uuid = macp.profile_uuid AND mcpl.exclude = 0 AND mcpl.require_all = 0
	LEFT OUTER JOIN label_membership lm
		ON lm.label_id = mcpl.label_id AND lm.host_id = ?
WHERE
	macp.team_id = ? AND
	NOT EXISTS (
		SELECT 1 FROM mdm_configuration_profile_labels
		WHERE apple_profile_uuid = macp.profile_uuid AND exclude = 1
	) AND (
	 	-- not self_service or host has opted in
		macp.self_service = 0
		OR EXISTS (
			SELECT 1 FROM host_mdm_profile_opt_ins oi
			WHERE oi.host_uuid = ? AND oi.profile_uuid = macp.profile_uuid
		)
	)
GROUP BY
	profile_uuid, identifier
HAVING
	count_profile_labels > 0 AND
	count_host_labels > 0

UNION

-- include-all + exclude-any: host must be in ALL include labels AND NOT in ANY exclude label.
-- broken include labels or broken/not-yet-scanned dynamic exclude labels disqualify the profile.
SELECT
	macp.profile_uuid AS profile_uuid,
	macp.identifier AS identifier,
	SUM(CASE WHEN mcpl.exclude = 0 THEN 1 ELSE 0 END) as count_profile_labels,
	SUM(CASE WHEN mcpl.exclude = 0 AND mcpl.label_id IS NOT NULL THEN 1 ELSE 0 END) as count_non_broken_labels,
	SUM(CASE WHEN mcpl.exclude = 0 AND lm_inc.label_id IS NOT NULL THEN 1 ELSE 0 END) as count_host_labels,
	min(earliest_install_date) AS earliest_install_date
FROM
	mdm_apple_configuration_profiles macp
	JOIN (
		SELECT
			checksum,
			min(uploaded_at) AS earliest_install_date
		FROM
			mdm_apple_configuration_profiles
		GROUP BY checksum
	) cs ON macp.checksum = cs.checksum
	JOIN mdm_configuration_profile_labels mcpl
		ON mcpl.apple_profile_uuid = macp.profile_uuid
	JOIN hosts h
		ON h.id = ?
	LEFT OUTER JOIN labels lbl
		ON lbl.id = mcpl.label_id
	LEFT OUTER JOIN label_membership lm_inc
		ON lm_inc.label_id = mcpl.label_id AND lm_inc.host_id = ? AND mcpl.exclude = 0
	LEFT OUTER JOIN label_membership lm_exc
		ON lm_exc.label_id = mcpl.label_id AND lm_exc.host_id = ? AND mcpl.exclude = 1
WHERE
	macp.team_id = ? AND
	EXISTS (
		SELECT 1 FROM mdm_configuration_profile_labels
		WHERE apple_profile_uuid = macp.profile_uuid AND exclude = 0 AND require_all = 1
	) AND
	EXISTS (
		SELECT 1 FROM mdm_configuration_profile_labels
		WHERE apple_profile_uuid = macp.profile_uuid AND exclude = 1
	) AND (
	 	-- not self_service or host has opted in
		macp.self_service = 0
		OR EXISTS (
			SELECT 1 FROM host_mdm_profile_opt_ins oi
			WHERE oi.host_uuid = ? AND oi.profile_uuid = macp.profile_uuid
		)
	)
GROUP BY
	profile_uuid, identifier
HAVING
	-- include gate: host in all include labels (no broken include labels)
	count_profile_labels > 0 AND count_non_broken_labels = count_profile_labels AND count_host_labels = count_profile_labels AND
	-- exclude gate: host not in any exclude label, no broken/unscanned exclude labels (reusing count_host_updated_after_labels)
	SUM(CASE WHEN mcpl.exclude = 1 AND lm_exc.label_id IS NOT NULL THEN 1
		WHEN mcpl.exclude = 1 AND (lbl.label_membership_type = 0 AND lbl.created_at IS NOT NULL AND h.label_updated_at < lbl.created_at) THEN 1
		WHEN mcpl.exclude = 1 AND mcpl.label_id IS NULL THEN 1
		ELSE 0 END) = 0

UNION

-- include-any + exclude-any: host must be in AT LEAST ONE include label AND NOT in ANY exclude label.
-- broken/not-yet-scanned dynamic exclude labels disqualify the profile.
SELECT
	macp.profile_uuid AS profile_uuid,
	macp.identifier AS identifier,
	SUM(CASE WHEN mcpl.exclude = 0 THEN 1 ELSE 0 END) as count_profile_labels,
	SUM(CASE WHEN mcpl.exclude = 0 AND mcpl.label_id IS NOT NULL THEN 1 ELSE 0 END) as count_non_broken_labels,
	SUM(CASE WHEN mcpl.exclude = 0 AND lm_inc.label_id IS NOT NULL THEN 1 ELSE 0 END) as count_host_labels,
	min(earliest_install_date) AS earliest_install_date
FROM
	mdm_apple_configuration_profiles macp
	JOIN (
		SELECT
			checksum,
			min(uploaded_at) AS earliest_install_date
		FROM
			mdm_apple_configuration_profiles
		GROUP BY checksum
	) cs ON macp.checksum = cs.checksum
	JOIN mdm_configuration_profile_labels mcpl
		ON mcpl.apple_profile_uuid = macp.profile_uuid
	JOIN hosts h
		ON h.id = ?
	LEFT OUTER JOIN labels lbl
		ON lbl.id = mcpl.label_id
	LEFT OUTER JOIN label_membership lm_inc
		ON lm_inc.label_id = mcpl.label_id AND lm_inc.host_id = ? AND mcpl.exclude = 0
	LEFT OUTER JOIN label_membership lm_exc
		ON lm_exc.label_id = mcpl.label_id AND lm_exc.host_id = ? AND mcpl.exclude = 1
WHERE
	macp.team_id = ? AND
	EXISTS (
		SELECT 1 FROM mdm_configuration_profile_labels
		WHERE apple_profile_uuid = macp.profile_uuid AND exclude = 0 AND require_all = 0
	) AND
	EXISTS (
		SELECT 1 FROM mdm_configuration_profile_labels
		WHERE apple_profile_uuid = macp.profile_uuid AND exclude = 1
	) AND (
	 	-- not self_service or host has opted in
		macp.self_service = 0
		OR EXISTS (
			SELECT 1 FROM host_mdm_profile_opt_ins oi
			WHERE oi.host_uuid = ? AND oi.profile_uuid = macp.profile_uuid
		)
	)
GROUP BY
	profile_uuid, identifier
HAVING
	-- include gate: host in at least one include label
	count_host_labels >= 1 AND
	-- exclude gate: host not in any exclude label, no broken/unscanned exclude labels
	SUM(CASE WHEN mcpl.exclude = 1 AND lm_exc.label_id IS NOT NULL THEN 1
		WHEN mcpl.exclude = 1 AND (lbl.label_membership_type = 0 AND lbl.created_at IS NOT NULL AND h.label_updated_at < lbl.created_at) THEN 1
		WHEN mcpl.exclude = 1 AND mcpl.label_id IS NULL THEN 1
		ELSE 0 END) = 0
`

	var rows []*fleet.ExpectedMDMProfile
	if err := sqlx.SelectContext(
		ctx, ds.reader(ctx), &rows, stmt,
		teamID, host.UUID,
		host.ID, teamID, host.UUID,
		host.ID, teamID, host.UUID,
		host.ID, teamID, host.UUID,
		host.ID, host.ID, host.ID, teamID, host.UUID,
		host.ID, host.ID, host.ID, teamID, host.UUID,
	); err != nil {
		return nil, ctxerr.Wrap(ctx, err, fmt.Sprintf("getting expected profiles for host in team %d", teamID))
	}

	// Fetch variables_updated_at for host profiles that have it set and override
	// earliest_install_date if it's older than variables_updated_at.
	variableUpdateTimes := []struct {
		ProfileUUID        string    `db:"profile_uuid"`
		VariablesUpdatedAt time.Time `db:"variables_updated_at"`
	}{}
	variableUpdateTimesStmt := `
	SELECT profile_uuid, variables_updated_at AS variables_updated_at
	FROM host_mdm_apple_profiles
	WHERE host_uuid = ? AND variables_updated_at IS NOT NULL
	`

	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &variableUpdateTimes, variableUpdateTimesStmt, host.UUID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, fmt.Sprintf("getting expected profiles for host in team %d", teamID))
	}
	variableUpdateTimesByProfileUUID := make(map[string]time.Time, len(variableUpdateTimes))
	for _, r := range variableUpdateTimes {
		variableUpdateTimesByProfileUUID[r.ProfileUUID] = r.VariablesUpdatedAt
	}

	expectedProfilesByIdentifier := make(map[string]*fleet.ExpectedMDMProfile, len(rows))
	for _, r := range rows {
		if variableUpdateTime, ok := variableUpdateTimesByProfileUUID[r.ProfileUUID]; ok && variableUpdateTime.After(r.EarliestInstallDate) {
			r.EarliestInstallDate = variableUpdateTime
		}
		expectedProfilesByIdentifier[r.Identifier] = r
	}

	return expectedProfilesByIdentifier, nil
}

func (ds *Datastore) GetHostMDMProfilesRetryCounts(ctx context.Context, host *fleet.Host) ([]fleet.HostMDMProfileRetryCount, error) {
	const darwinStmt = `
SELECT
	profile_identifier,
	retries
FROM
	host_mdm_apple_profiles hmap
WHERE
	hmap.host_uuid = ?`

	const windowsStmt = `
SELECT
	profile_name,
	retries
FROM
	host_mdm_windows_profiles hmwp
WHERE
	hmwp.host_uuid = ?`

	var stmt string
	switch host.Platform {
	case "darwin", "ios", "ipados", "tvos":
		stmt = darwinStmt
	case "windows":
		stmt = windowsStmt
	default:
		return nil, fmt.Errorf("unsupported platform %s", host.Platform)
	}

	var dest []fleet.HostMDMProfileRetryCount
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &dest, stmt, host.UUID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, fmt.Sprintf("getting retry counts for host %s", host.UUID))
	}

	return dest, nil
}

func (ds *Datastore) GetHostMDMProfileRetryCountByCommandUUID(ctx context.Context, host *fleet.Host, cmdUUID string) (fleet.HostMDMProfileRetryCount, error) {
	const darwinStmt = `
SELECT
	profile_identifier, retries
FROM
	host_mdm_apple_profiles hmap
WHERE
	hmap.host_uuid = ?
	AND hmap.command_uuid = ?`

	const windowsStmt = `
SELECT
	profile_uuid, retries
FROM
	host_mdm_windows_profiles hmwp
WHERE
	hmwp.host_uuid = ?
	AND hmwp.command_uuid = ?`

	var stmt string
	switch host.Platform {
	case "darwin", "ios", "ipados", "tvos":
		stmt = darwinStmt
	case "windows":
		stmt = windowsStmt
	default:
		return fleet.HostMDMProfileRetryCount{}, fmt.Errorf("unsupported platform %s", host.Platform)
	}

	var dest fleet.HostMDMProfileRetryCount
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &dest, stmt, host.UUID, cmdUUID); err != nil {
		if err == sql.ErrNoRows {
			return dest, notFound("HostMDMCommand").WithMessage(fmt.Sprintf("command uuid %s not found for host uuid %s", cmdUUID, host.UUID))
		}
		return dest, ctxerr.Wrap(ctx, err, fmt.Sprintf("getting retry count for host %s command uuid %s", host.UUID, cmdUUID))
	}

	return dest, nil
}

// OktaCACleanupTargetForInstallCommand returns the host ID and target
// macOS short name needed to schedule the Okta conditional access
// keychain-cleanup script after a successful InstallProfile ack. The ok
// return is false when the command's profile is not the Okta CA profile,
// the host's platform is not darwin, or the host has no per-user MDM
// enrollment short name on record. All gating is done in a single indexed
// lookup keyed on (host_uuid, command_uuid).
func (ds *Datastore) OktaCACleanupTargetForInstallCommand(ctx context.Context, hostUUID, commandUUID string) (fleet.OktaCACleanupTarget, bool, error) {
	const stmt = `
SELECT
	h.id AS host_id,
	COALESCE((
		SELECT nu.user_short_name
		FROM nano_enrollments ne
		INNER JOIN nano_users nu ON ne.user_id = nu.id
		WHERE ne.type = 'User' AND ne.enabled = 1 AND ne.device_id = h.uuid
		ORDER BY ne.created_at ASC, ne.id ASC LIMIT 1
	), '') AS user_short_name
FROM host_mdm_apple_profiles hmap
JOIN hosts h ON h.uuid = hmap.host_uuid
WHERE hmap.command_uuid = ?
	AND hmap.host_uuid = ?
	AND hmap.profile_identifier = ?
	AND h.platform = 'darwin'`

	var dest fleet.OktaCACleanupTarget
	err := sqlx.GetContext(ctx, ds.reader(ctx), &dest, stmt, commandUUID, hostUUID, fleet.ConditionalAccessOktaProfileIdentifier)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return dest, false, nil
		}
		return dest, false, ctxerr.Wrap(ctx, err, "look up Okta CA cleanup target")
	}
	if dest.UserShortName == "" {
		return dest, false, nil
	}
	return dest, true, nil
}

func (ds *Datastore) ProfileHasACMEPayloadForCommand(ctx context.Context, hostUUID, commandUUID string) (fleet.ProfileACMECommandResult, error) {
	// Reads the persisted flag, not the config profile's mobileconfig: on a
	// RemoveProfile ack the config profile is already deleted.
	const stmt = `
SELECT
	h.id                  AS host_id,
	h.platform            AS platform,
	hmap.profile_uuid     AS profile_uuid,
	hmap.has_acme_payload AS has_acme_payload,
	hmap.scope            AS scope,
	CASE WHEN hmap.scope = ? THEN COALESCE((
		SELECT ne.id
		FROM nano_enrollments ne
		WHERE ne.type = 'User' AND ne.enabled = 1 AND ne.device_id = h.uuid
		ORDER BY ne.created_at ASC, ne.id ASC LIMIT 1
	), '') ELSE '' END AS user_enrollment_id
FROM host_mdm_apple_profiles hmap
	JOIN hosts h
		ON h.uuid = hmap.host_uuid
WHERE hmap.command_uuid = ?
	AND hmap.host_uuid    = ?`

	var dest fleet.ProfileACMECommandResult
	err := sqlx.GetContext(ctx, ds.reader(ctx), &dest, stmt, fleet.PayloadScopeUser, commandUUID, hostUUID)
	if err != nil {
		if err == sql.ErrNoRows {
			return dest, notFound("HostMDMAppleProfile").WithMessage(fmt.Sprintf("command uuid %s not found for host uuid %s", commandUUID, hostUUID))
		}
		return dest, ctxerr.Wrap(ctx, err, "probe profile for ACME payload")
	}
	return dest, nil
}

// profileNameTables names where a platform stores its profiles and the host
// rows that keep a copy of each profile's name.
type profileNameTables struct {
	profileTable   string
	uuidColumn     string
	hostTable      string
	hostNameColumn string
}

var (
	appleProfileNameTables   = profileNameTables{"mdm_apple_configuration_profiles", "profile_uuid", "host_mdm_apple_profiles", "profile_name"}
	declarationNameTables    = profileNameTables{"mdm_apple_declarations", "declaration_uuid", "host_mdm_apple_declarations", "declaration_name"}
	windowsProfileNameTables = profileNameTables{"mdm_windows_configuration_profiles", "profile_uuid", "host_mdm_windows_profiles", "profile_name"}
	androidProfileNameTables = profileNameTables{"mdm_android_configuration_profiles", "profile_uuid", "host_mdm_android_profiles", "profile_name"}
)

// snapshotProfileNamesForDeletionDB copies the name of each profile matching
// profileWhere (on alias p) onto the host's copy before the profile is
// deleted. The host rows outlive it and reads fall back to their copy, which a
// rename doesn't update. BINARY because the collation ignores case, and a
// rename may only change case.
func snapshotProfileNamesForDeletionDB(ctx context.Context, tx sqlx.ExtContext, t profileNameTables, profileWhere string, args ...any) error {
	stmt, args, err := sqlx.In(fmt.Sprintf(`
		UPDATE %[3]s h
		JOIN %[1]s p ON p.%[2]s = h.%[2]s
		SET h.%[4]s = p.name
		WHERE h.%[4]s != CAST(p.name AS BINARY) AND (`+profileWhere+`)`,
		t.profileTable, t.uuidColumn, t.hostTable, t.hostNameColumn), args...)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "building profile name snapshot")
	}
	if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrapf(ctx, err, "snapshotting %s names before deletion", t.profileTable)
	}
	return nil
}

// profileRenameGuard returns the clauses a rename appends to its UPDATE of
// ownTable. Names are unique per team across all four profile tables and no
// index spans them, so the check sits in the statement to stay atomic.
func profileRenameGuard(ownTable, name string, teamID uint) (string, []any) {
	var clauses strings.Builder
	var args []any
	for _, t := range []string{
		appleProfileNameTables.profileTable,
		declarationNameTables.profileTable,
		windowsProfileNameTables.profileTable,
		androidProfileNameTables.profileTable,
	} {
		if t == ownTable {
			continue
		}
		fmt.Fprintf(&clauses, "\n\tAND NOT EXISTS (SELECT 1 FROM %s WHERE name = ? AND team_id = ?)", t)
		args = append(args, name, teamID)
	}
	return clauses.String(), args
}

func batchSetProfileLabelAssociationsDB(
	ctx context.Context,
	tx sqlx.ExtContext,
	profileLabels []fleet.ConfigurationProfileLabel,
	profileUUIDsWithoutLabels []string,
	platform string,
) (updatedDB bool, err error) {
	if len(profileLabels)+len(profileUUIDsWithoutLabels) == 0 {
		return false, nil
	}

	var platformPrefix string
	switch platform {
	case "darwin":
		// map "darwin" to "apple" to be consistent with other
		// "platform-agnostic" datastore methods. We initially used "darwin"
		// because that's what hosts use (as the data is reported by osquery)
		// and sometimes we want to dynamically select a table based on host
		// data.
		platformPrefix = "apple"
	case "windows":
		platformPrefix = "windows"
	case "android":
		platformPrefix = "android"
	default:
		return false, fmt.Errorf("unsupported platform %s", platform)
	}

	// Delete any profile+label tuple that is NOT in the list of provided tuples
	// but are associated with the provided profiles (so we don't delete
	// unrelated profile+label tuples).
	// Also clear "broken" rows where label_id IS NULL. those wouldn't be matched by
	// `(profile_uuid, label_id) NOT IN (...)` because three-valued logic makes the comparison NULL,
	// leaving the row in place and blocking host removal in generateEntitiesToRemoveQuery.
	deleteStmt := `
	  DELETE FROM mdm_configuration_profile_labels
	  WHERE ((%s_profile_uuid, label_id) NOT IN (%s) OR label_id IS NULL) AND
	  %s_profile_uuid IN (?)
	`

	// used when only profileUUIDsWithoutLabels is provided, there are no
	// labels to keep, delete all labels for profiles in this list.
	deleteNoLabelStmt := `
	  DELETE FROM mdm_configuration_profile_labels
	  WHERE %s_profile_uuid IN (?)
	`

	upsertStmt := `
	  INSERT INTO mdm_configuration_profile_labels
              (%s_profile_uuid, label_id, exclude, require_all)
          VALUES
              %s
          ON DUPLICATE KEY UPDATE
              exclude = VALUES(exclude),
			  require_all = VALUES(require_all)
	`

	selectStmt := `
		SELECT %s_profile_uuid as profile_uuid, label_id, exclude, require_all FROM mdm_configuration_profile_labels
		WHERE (%s_profile_uuid, label_id) IN (%s)
	`

	if len(profileLabels) == 0 {
		deleteNoLabelStmt = fmt.Sprintf(deleteNoLabelStmt, platformPrefix)
		deleteNoLabelStmt, args, err := sqlx.In(deleteNoLabelStmt, profileUUIDsWithoutLabels)
		if err != nil {
			return false, ctxerr.Wrap(ctx, err, "sqlx.In delete labels for profiles without labels")
		}

		var result sql.Result
		if result, err = tx.ExecContext(ctx, deleteNoLabelStmt, args...); err != nil {
			return false, ctxerr.Wrap(ctx, err, "deleting labels for profiles without labels")
		}
		if result != nil {
			rows, _ := result.RowsAffected()
			updatedDB = rows > 0
		}
		return updatedDB, nil
	}

	var (
		insertBuilder         strings.Builder
		selectOrDeleteBuilder strings.Builder
		selectParams          []any
		insertParams          []any
		deleteParams          []any

		setProfileUUIDs = make(map[string]struct{})
	)

	labelsToInsert := make(map[string]*fleet.ConfigurationProfileLabel, len(profileLabels))
	for i, pl := range profileLabels {
		labelsToInsert[fmt.Sprintf("%s\n%d", pl.ProfileUUID, pl.LabelID)] = &profileLabels[i]
		if i > 0 {
			insertBuilder.WriteString(",")
			selectOrDeleteBuilder.WriteString(",")
		}
		insertBuilder.WriteString("(?, ?, ?, ?)")
		selectOrDeleteBuilder.WriteString("(?, ?)")
		selectParams = append(selectParams, pl.ProfileUUID, pl.LabelID)
		insertParams = append(insertParams, pl.ProfileUUID, pl.LabelID, pl.Exclude, pl.RequireAll)
		deleteParams = append(deleteParams, pl.ProfileUUID, pl.LabelID)

		setProfileUUIDs[pl.ProfileUUID] = struct{}{}
	}

	// Determine if we need to update the database
	var existingProfileLabels []fleet.ConfigurationProfileLabel
	err = sqlx.SelectContext(ctx, tx, &existingProfileLabels,
		fmt.Sprintf(selectStmt, platformPrefix, platformPrefix, selectOrDeleteBuilder.String()), selectParams...)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "selecting existing profile labels")
	}

	updateNeeded := false
	if len(existingProfileLabels) == len(labelsToInsert) {
		for _, existing := range existingProfileLabels {
			toInsert, ok := labelsToInsert[fmt.Sprintf("%s\n%d", existing.ProfileUUID, existing.LabelID)]
			if !ok || existing.Exclude != toInsert.Exclude || existing.RequireAll != toInsert.RequireAll {
				updateNeeded = true
				break
			}
		}
	} else {
		updateNeeded = true
	}

	if updateNeeded {
		_, err := tx.ExecContext(ctx, fmt.Sprintf(upsertStmt, platformPrefix, insertBuilder.String()), insertParams...)
		if err != nil {
			if isChildForeignKeyError(err) {
				// one of the provided labels doesn't exist
				return false, foreignKey("mdm_configuration_profile_labels", fmt.Sprintf("(profile, label)=(%v)", insertParams))
			}

			return false, ctxerr.Wrap(ctx, err, "setting label associations for profile")
		}
		updatedDB = true
	}

	deleteStmt = fmt.Sprintf(deleteStmt, platformPrefix, selectOrDeleteBuilder.String(), platformPrefix)

	profUUIDs := make([]string, 0, len(setProfileUUIDs)+len(profileUUIDsWithoutLabels))
	for k := range setProfileUUIDs {
		profUUIDs = append(profUUIDs, k)
	}
	profUUIDs = append(profUUIDs, profileUUIDsWithoutLabels...)
	deleteArgs := deleteParams
	deleteArgs = append(deleteArgs, profUUIDs)

	deleteStmt, args, err := sqlx.In(deleteStmt, deleteArgs...)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "sqlx.In delete labels for profiles")
	}
	var result sql.Result
	if result, err = tx.ExecContext(ctx, deleteStmt, args...); err != nil {
		return false, ctxerr.Wrap(ctx, err, "deleting labels for profiles")
	}
	if result != nil {
		rows, _ := result.RowsAffected()
		updatedDB = updatedDB || rows > 0
	}

	return updatedDB, nil
}

func (ds *Datastore) MDMGetEULAMetadata(ctx context.Context, platform fleet.MDMEULAPlatform) (*fleet.MDMEULA, error) {
	stmt := "SELECT name, created_at, token, sha256, platform FROM eulas WHERE platform = ?"
	var eula fleet.MDMEULA
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &eula, stmt, platform); err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("MDMEULA"))
		}
		return nil, ctxerr.Wrap(ctx, err, "get EULA metadata")
	}
	return &eula, nil
}

func (ds *Datastore) MDMGetEULABytes(ctx context.Context, platform fleet.MDMEULAPlatform, token string) (*fleet.MDMEULA, error) {
	// The platform is matched too, so a token found under one platform can't
	// read the other's file.
	stmt := "SELECT name, bytes, platform FROM eulas WHERE token = ? AND platform = ?"
	var eula fleet.MDMEULA
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &eula, stmt, token, platform); err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("MDMEULA"))
		}
		return nil, ctxerr.Wrap(ctx, err, "get EULA bytes")
	}
	return &eula, nil
}

func (ds *Datastore) MDMGetEULAPlatform(ctx context.Context, token string) (fleet.MDMEULAPlatform, error) {
	var platform fleet.MDMEULAPlatform
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &platform, "SELECT platform FROM eulas WHERE token = ?", token); err != nil {
		if err == sql.ErrNoRows {
			return "", ctxerr.Wrap(ctx, notFound("MDMEULA"))
		}
		return "", ctxerr.Wrap(ctx, err, "get EULA platform")
	}
	return platform, nil
}

func (ds *Datastore) MDMInsertEULA(ctx context.Context, eula *fleet.MDMEULA) error {
	switch eula.Platform {
	case fleet.MDMEULAPlatformDarwin, fleet.MDMEULAPlatformWindows:
	default:
		return ctxerr.Errorf(ctx, "insert EULA: unsupported platform %q", eula.Platform)
	}

	// The unique key on platform allows one EULA per platform.
	stmt := `
          INSERT INTO eulas (name, bytes, token, sha256, platform)
	  VALUES (?, ?, ?, ?, ?)
	`

	_, err := ds.writer(ctx).ExecContext(ctx, stmt, eula.Name, eula.Bytes, eula.Token, eula.Sha256, eula.Platform)
	if err != nil {
		if IsDuplicate(err) {
			return ctxerr.Wrap(ctx, alreadyExists("MDMEULA", eula.Platform))
		}
		return ctxerr.Wrap(ctx, err, "create EULA")
	}

	return nil
}

func (ds *Datastore) MDMDeleteEULA(ctx context.Context, platform fleet.MDMEULAPlatform, token string) error {
	stmt := "DELETE FROM eulas WHERE token = ? AND platform = ?"
	res, err := ds.writer(ctx).ExecContext(ctx, stmt, token, platform)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "delete EULA")
	}

	deleted, _ := res.RowsAffected()
	if deleted != 1 {
		return ctxerr.Wrap(ctx, notFound("MDMEULA"))
	}
	return nil
}

func (ds *Datastore) GetHostCertAssociationsToExpire(ctx context.Context, expiryDays, limit int) ([]fleet.SCEPIdentityAssociation, error) {
	// Note that we use GROUP BY because we can't guarantee unique entries
	// based on uuid in the hosts table.
	stmt, args, err := sqlx.In(`
SELECT
    h.uuid AS host_uuid,
	hda.host_id IS NOT NULL AS dep_assigned_to_fleet,
    ncaa.sha256 AS sha256,
    COALESCE(MAX(hm.fleet_enroll_ref), '') AS enroll_reference,
    ne.enrolled_from_migration,
    ne.type
FROM (
    -- grab only the latest certificate associated with this device
    SELECT
        n1.id,
	n1.sha256,
	n1.cert_not_valid_after,
	n1.renew_command_uuid,
	n1.renewal_excluded_at
    FROM
        nano_cert_auth_associations n1
    WHERE
        n1.sha256 = (
            SELECT
                n2.sha256
            FROM
                nano_cert_auth_associations n2
            WHERE
                n1.id = n2.id
            ORDER BY
                n2.created_at DESC,
                n2.sha256 ASC
            LIMIT 1
        )
) ncaa
JOIN
    hosts h ON h.uuid = ncaa.id
LEFT JOIN
    host_mdm hm ON hm.host_id = h.id
LEFT JOIN
    nano_enrollments ne ON ne.id = ncaa.id
LEFT JOIN
	host_dep_assignments hda ON hda.host_id = h.id AND hda.deleted_at IS NULL
WHERE
    ncaa.cert_not_valid_after BETWEEN '0000-00-00' AND DATE_ADD(CURDATE(), INTERVAL ? DAY)
    AND ncaa.renew_command_uuid IS NULL
    AND ncaa.renewal_excluded_at IS NULL
    AND ne.enabled = 1
GROUP BY
    host_uuid, dep_assigned_to_fleet, ncaa.sha256, ncaa.cert_not_valid_after
ORDER BY
    cert_not_valid_after ASC
LIMIT ?`, expiryDays, limit)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building sqlx.In query")
	}

	var uuids []fleet.SCEPIdentityAssociation
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &uuids, stmt, args...); err != nil {
		if err == sql.ErrNoRows {
			return nil, nil
		}
		return nil, ctxerr.Wrap(ctx, err, "get identity certs close to expiry")
	}
	return uuids, nil
}

func (ds *Datastore) GetDeviceInfoForACMERenewal(ctx context.Context, hostUUIDs []string) ([]fleet.DeviceInfoForACMERenewal, error) {
	if len(hostUUIDs) == 0 {
		return []fleet.DeviceInfoForACMERenewal{}, nil
	}

	stmt := `
SELECT
	h.uuid AS host_uuid,
	h.hardware_serial AS hardware_serial,
	h.hardware_model AS hardware_model,
	os.version AS os_version
FROM
	hosts h
	JOIN host_dep_assignments hda ON hda.host_id = h.id
	JOIN host_operating_system hos ON hos.host_id = h.id
	JOIN operating_systems os ON os.id = hos.os_id
WHERE
	h.uuid IN(?)
	AND hda.deleted_at IS NULL
	AND os.name IN ('macOS', 'iOS', 'iPadOS', 'tvOS')`

	stmt, args, err := sqlx.In(stmt, hostUUIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building sqlx.In query for ACME hardware attestation")
	}

	var dest []fleet.DeviceInfoForACMERenewal
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &dest, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get host details for ACME hardware attestation")
	}
	return dest, nil
}

func (ds *Datastore) SetCommandForPendingSCEPRenewal(ctx context.Context, assocs []fleet.SCEPIdentityAssociation, cmdUUID string) error {
	if len(assocs) == 0 {
		return nil
	}

	var sb strings.Builder
	args := make([]any, len(assocs)*3)
	for i, assoc := range assocs {
		sb.WriteString("(?, ?, ?),")
		args[i*3] = assoc.HostUUID
		args[i*3+1] = assoc.SHA256
		args[i*3+2] = cmdUUID
	}

	stmt := fmt.Sprintf(`
		INSERT INTO nano_cert_auth_associations (id, sha256, renew_command_uuid) VALUES %s
		ON DUPLICATE KEY UPDATE
			renew_command_uuid = VALUES(renew_command_uuid)
	`, strings.TrimSuffix(sb.String(), ","))

	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		res, err := tx.ExecContext(ctx, stmt, args...)
		if err != nil {
			return fmt.Errorf("failed to update cert associations: %w", err)
		}

		// NOTE: we can't use insertOnDuplicateDidInsert because the
		// LastInsertId check only works tables that have an
		// auto-incrementing primary key. See notes in that function
		// and insertOnDuplicateDidUpdate to understand the mechanism.
		affected, _ := res.RowsAffected()
		if affected == 1 {
			return errors.New("this function can only be used to update existing associations")
		}

		return nil
	})
}

func (ds *Datastore) CleanSCEPRenewRefs(ctx context.Context, hostUUID string) error {
	stmt := `
	UPDATE nano_cert_auth_associations
	SET renew_command_uuid = NULL
	WHERE id = ?`

	res, err := ds.writer(ctx).ExecContext(ctx, stmt, hostUUID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "cleaning SCEP renew references")
	}

	if rows, _ := res.RowsAffected(); rows == 0 {
		return ctxerr.Errorf(ctx, "nano association for host.uuid %s doesn't exist", hostUUID)
	}

	return nil
}

func (ds *Datastore) GetHostMDMProfileInstallStatus(ctx context.Context, hostUUID string, profUUID string) (fleet.MDMDeliveryStatus, error) {
	table, column, err := getTableAndColumnNameForHostMDMProfileUUID(profUUID)
	if err != nil {
		return "", ctxerr.Wrap(ctx, err, "getting table and column")
	}

	selectStmt := fmt.Sprintf(`
SELECT
	COALESCE(status, ?) as status
	FROM
	%s
WHERE
	operation_type = ?
	AND host_uuid = ?
	AND %s = ?
`, table, column)

	var status fleet.MDMDeliveryStatus
	if err := sqlx.GetContext(ctx, ds.writer(ctx), &status, selectStmt, fleet.MDMDeliveryPending, fleet.MDMOperationTypeInstall, hostUUID, profUUID); err != nil {
		if err == sql.ErrNoRows {
			return "", notFound("HostMDMProfile").WithMessage("unable to match profile to host")
		}
		return "", ctxerr.Wrap(ctx, err, "get MDM profile status")
	}
	return status, nil
}

func (ds *Datastore) ResendHostMDMProfile(ctx context.Context, hostUUID string, profUUID string) error {
	table, column, err := getTableAndColumnNameForHostMDMProfileUUID(profUUID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "getting table and column")
	}

	// update the status to NULL to trigger resending on the next cron run
	setRetries := ""
	if table == "host_mdm_apple_profiles" || table == "host_mdm_windows_profiles" {
		// A resend starts a new retry budget. Declaration and Android rows have no retries.
		setRetries = ", retries = 0"
	}
	updateStmt := fmt.Sprintf(`UPDATE %s SET status = NULL%s WHERE host_uuid = ? AND %s = ?`, table, setRetries, column)

	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		res, err := tx.ExecContext(ctx, updateStmt, hostUUID, profUUID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "resending host MDM profile")
		}
		rows, _ := res.RowsAffected()
		if rows == 0 {
			// this should never happen, log for debugging
			ds.logger.DebugContext(ctx, "resend profile status not updated", "host_uuid", hostUUID, "profile_uuid", profUUID)
		}

		// The row now has status NULL, which the summary reports as pending, so refresh the per-host Windows profile status rollup in the
		// same transaction.
		if table == "host_mdm_windows_profiles" {
			// An administrator resending the Fleetd enroll secret profile is how a host whose secret was spent gets another.
			if rows > 0 {
				if err := ds.mintWindowsEnrollSecretOnResendDB(ctx, tx, hostUUID, profUUID); err != nil {
					return ctxerr.Wrap(ctx, err, "minting one-time enroll secret for resent windows profile")
				}
			}
			// This path only updates the profile row, so no rollup row can be orphaned.
			if err := updateWindowsProfilesStatusRollupDB(ctx, tx, []string{hostUUID}, true); err != nil {
				return ctxerr.Wrap(ctx, err, "updating windows profiles status rollup after resend")
			}
		}
		if r, ok := appleStatusRollupForTable(table); ok {
			if err := r.refreshDB(ctx, tx, []string{hostUUID}, true); err != nil {
				return ctxerr.Wrap(ctx, err, "updating apple status rollup after resend")
			}
		}

		return nil
	})
}

func getTableAndColumnNameForHostMDMProfileUUID(profUUID string) (table, column string, err error) {
	switch {
	case strings.HasPrefix(profUUID, fleet.MDMAppleDeclarationUUIDPrefix):
		return "host_mdm_apple_declarations", "declaration_uuid", nil
	case strings.HasPrefix(profUUID, fleet.MDMAppleProfileUUIDPrefix):
		return "host_mdm_apple_profiles", "profile_uuid", nil
	case strings.HasPrefix(profUUID, fleet.MDMWindowsProfileUUIDPrefix):
		return "host_mdm_windows_profiles", "profile_uuid", nil
	case strings.HasPrefix(profUUID, fleet.MDMAndroidProfileUUIDPrefix):
		return "host_mdm_android_profiles", "profile_uuid", nil
	default:
		return "", "", fmt.Errorf("invalid profile UUID prefix %s", profUUID)
	}
}

func (ds *Datastore) AreHostsConnectedToFleetMDM(ctx context.Context, hosts []*fleet.Host) (map[string]bool, error) {
	var (
		appleUUIDs   []any
		winUUIDs     []any
		androidUUIDs []any
	)

	res := make(map[string]bool, len(hosts))
	for _, h := range hosts {
		switch h.Platform {
		case "darwin", "ipados", "ios", "tvos":
			appleUUIDs = append(appleUUIDs, h.UUID)
		case "windows":
			winUUIDs = append(winUUIDs, h.UUID)
		case "android":
			androidUUIDs = append(androidUUIDs, h.UUID)
		}
		res[h.UUID] = false
	}

	setConnectedUUIDs := func(stmt string, uuids []any, mp map[string]bool) error {
		var res []string

		if len(uuids) > 0 {
			stmt, args, err := sqlx.In(stmt, uuids)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "building sqlx.In statement")
			}
			err = sqlx.SelectContext(ctx, ds.reader(ctx), &res, stmt, args...)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "retrieving hosts connected to fleet")
			}
		}

		for _, uuid := range res {
			mp[uuid] = true
		}

		return nil
	}

	// NOTE: if you change any of the conditions in this query, please
	// update the `hostMDMSelect` constant too, which has a
	// `connected_to_fleet` condition, any relevant filters, and the
	// query used in isAppleHostConnectedToFleetMDM.
	const appleStmt = `
	  SELECT ne.id
	  FROM nano_enrollments ne
	    JOIN hosts h ON h.uuid = ne.id
	    JOIN host_mdm hm ON hm.host_id = h.id
	  WHERE ne.id IN (?)
	    AND ne.enabled = 1
	    AND ne.type IN ('Device', 'User Enrollment (Device)')
	    AND hm.enrolled = 1
	`
	if err := setConnectedUUIDs(appleStmt, appleUUIDs, res); err != nil {
		return nil, err
	}

	// NOTE: if you change any of the conditions in this query, please
	// update the `hostMDMSelect` constant too, which has a
	// `connected_to_fleet` condition, and any relevant filters, and the
	// query used in isWindowsHostConnectedToFleetMDM.
	const winStmt = `
	  SELECT mwe.host_uuid
	  FROM mdm_windows_enrollments mwe
	    JOIN hosts h ON h.uuid = mwe.host_uuid
	    JOIN host_mdm hm ON hm.host_id = h.id
	  WHERE mwe.host_uuid IN (?)
	    AND mwe.host_uuid != ''
	    AND mwe.device_state = '` + microsoft_mdm.MDMDeviceStateEnrolled + `'
	    AND hm.enrolled = 1
	    AND ` + hostIsWindowsMDMOwner + `
	`
	if err := setConnectedUUIDs(winStmt, winUUIDs, res); err != nil {
		return nil, err
	}

	const androidStmt = `
	  SELECT h.uuid
	  FROM hosts h
	    JOIN host_mdm hm ON hm.host_id = h.id
	  WHERE h.uuid IN (?)
	    AND hm.enrolled = 1
	`
	if err := setConnectedUUIDs(androidStmt, androidUUIDs, res); err != nil {
		return nil, err
	}

	return res, nil
}

func (ds *Datastore) IsHostConnectedToFleetMDM(ctx context.Context, host *fleet.Host) (bool, error) {
	switch host.Platform {
	case "windows":
		return isWindowsHostConnectedToFleetMDM(ctx, ds.reader(ctx), host)
	case "darwin", "ipados", "ios", "tvos":
		return isAppleHostConnectedToFleetMDM(ctx, ds.reader(ctx), host)
	case "android":
		// Android hosts can only enroll via MDM
		return isAndroidHostConnectedToFleetMDM(ctx, ds.reader(ctx), host)
	default:
		return false, nil
	}
}

func batchSetProfileVariableAssociationsDB(
	ctx context.Context,
	tx sqlx.ExtContext,
	profileVariablesByUUID []fleet.MDMProfileUUIDFleetVariables,
	platform string,
	forAppleDeclarations bool,
) (didUpdate bool, err error) {
	if len(profileVariablesByUUID) == 0 {
		return false, nil
	}

	var columnName string
	switch {
	case platform == "darwin" && forAppleDeclarations:
		columnName = "apple_declaration_uuid"
	case platform == "darwin":
		columnName = "apple_profile_uuid"
	case platform == "windows":
		columnName = "windows_profile_uuid"
	case platform == "android":
		columnName = "android_profile_uuid"
	default:
		return false, fmt.Errorf("unsupported platform %s", platform)
	}

	return setVariableAssociationsForColumnDB(ctx, tx, profileVariablesByUUID, columnName)
}

// Profiles, declarations and activations all key into the same table, so the
// owner column is passed in rather than derived here.
func setVariableAssociationsForColumnDB(
	ctx context.Context,
	tx sqlx.ExtContext,
	profileVariablesByUUID []fleet.MDMProfileUUIDFleetVariables,
	columnName string,
) (didUpdate bool, err error) {
	// columnName is interpolated below; keep the invariant explicit.
	switch columnName {
	case "apple_profile_uuid", "windows_profile_uuid", "apple_declaration_uuid",
		"android_profile_uuid", "apple_ddm_activation_uuid":
	default:
		return false, ctxerr.Errorf(ctx, "unsupported variable association column %q", columnName)
	}

	// collect the profile uuids to clear
	profileUUIDsToDelete := make([]string, 0, len(profileVariablesByUUID))
	// small optimization - if there are no variables to insert, we can stop here
	var varsToSet bool
	for _, profVars := range profileVariablesByUUID {
		profileUUIDsToDelete = append(profileUUIDsToDelete, profVars.ProfileUUID)
		if len(profVars.FleetVariables) > 0 {
			varsToSet = true
		}
	}

	// delete variables associated with those profiles
	clearVarsForProfilesStmt := fmt.Sprintf(`DELETE FROM mdm_configuration_profile_variables WHERE %s IN (?)`, columnName)
	clearVarsForProfilesStmt, args, err := sqlx.In(clearVarsForProfilesStmt, profileUUIDsToDelete)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "sqlx.In delete variables for profiles")
	}
	var res sql.Result
	if res, err = tx.ExecContext(ctx, clearVarsForProfilesStmt, args...); err != nil {
		return false, ctxerr.Wrap(ctx, err, "deleting variables for profiles")
	}
	rowsDeleted, err := res.RowsAffected()
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "rows affected for deleting variables for profiles")
	}

	if !varsToSet {
		return rowsDeleted > 0, nil
	}

	// load fleet variables to map them to their IDs
	type varDef struct {
		ID       uint   `db:"id"`
		Name     string `db:"name"`
		IsPrefix bool   `db:"is_prefix"`
	}

	var varDefs []varDef
	const varsStmt = `SELECT id, name, is_prefix FROM fleet_variables`
	if err := sqlx.SelectContext(ctx, tx, &varDefs, varsStmt); err != nil {
		return false, fmt.Errorf("failed to load fleet variables: %w", err)
	}

	// map the variables to their IDs (this looks terrible with the nested fors
	// but those are all very small "n" - single-digit vars by profile and same
	// in varDefs, so this is more efficient than building lookup maps).
	type profVarTuple struct {
		ProfileUUID string
		VarID       uint
	}
	profVars := make([]profVarTuple, 0, len(profileVariablesByUUID))
	for _, pv := range profileVariablesByUUID {
		for _, v := range pv.FleetVariables {
			// variables received here do not have the FLEET_VAR_ prefix, but variables
			// in the fleet_variables table do.
			varWithPrefix := "FLEET_VAR_" + string(v)
			for _, def := range varDefs {
				if !def.IsPrefix && def.Name == varWithPrefix {
					profVars = append(profVars, profVarTuple{pv.ProfileUUID, def.ID})
					break
				}
				if def.IsPrefix && strings.HasPrefix(varWithPrefix, def.Name) {
					profVars = append(profVars, profVarTuple{pv.ProfileUUID, def.ID})
					break
				}
			}
		}
	}

	const batchSize = 1000 // number of parameters is this times number of placeholders
	generateValueArgs := func(p profVarTuple) (string, []any) {
		valuePart := "(?, ?),"
		args := []any{p.ProfileUUID, p.VarID}
		return valuePart, args
	}

	executeUpsertBatch := func(valuePart string, args []any) error {
		stmt := fmt.Sprintf(`
			INSERT INTO mdm_configuration_profile_variables (
				%s,
				fleet_variable_id
			)
			VALUES %s
			ON DUPLICATE KEY UPDATE
				fleet_variable_id = VALUES(fleet_variable_id)
		`, columnName, strings.TrimSuffix(valuePart, ","))

		_, err := tx.ExecContext(ctx, stmt, args...)
		return err
	}

	err = batchProcessDB(profVars, batchSize, generateValueArgs, executeUpsertBatch)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "upserting profile variables")
	}
	return true, nil
}

func (ds *Datastore) BatchResendMDMProfileToHosts(ctx context.Context, profileUUID string, filters fleet.BatchResendMDMProfileFilters) (int64, error) {
	table, column, err := getTableAndColumnNameForHostMDMProfileUUID(profileUUID)
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "getting table and column")
	}

	// update the status to NULL to trigger resending on the next cron run
	setRetries := ""
	if table == "host_mdm_apple_profiles" || table == "host_mdm_windows_profiles" {
		// A resend starts a new retry budget. Declaration and Android rows have no retries.
		setRetries = ", retries = 0"
	}
	updateStmt := fmt.Sprintf(`UPDATE %s SET status = NULL%s WHERE %s = ? AND status = ?`, table, setRetries, column)

	var count int64
	var rollupHostUUIDs []string
	appleRollup, isApple := appleStatusRollupForTable(table)
	err = ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var secretEnrollmentIDs []uint
		if table == "host_mdm_windows_profiles" {
			targets, err := ds.windowsEnrollSecretBatchResendTargetsDB(ctx, tx, profileUUID, filters.ProfileStatus)
			if err != nil {
				return err
			}
			secretEnrollmentIDs = targets
		}

		res, err := tx.ExecContext(ctx, updateStmt, profileUUID, filters.ProfileStatus)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "resending MDM profile on hosts")
		}
		count, _ = res.RowsAffected()

		// The batch counterpart of the single-host resend mint. Same transaction as the reset, for the same reason.
		if _, err := mintWindowsMDMOneTimeEnrollSecretsDB(ctx, tx, secretEnrollmentIDs); err != nil {
			return ctxerr.Wrap(ctx, err, "minting one-time enroll secrets for batch-resent windows profile")
		}

		// Collect the affected hosts for the rollup refresh. Selecting status IS NULL rows AFTER the update sees this transaction's own
		// writes, so it cannot miss a row the update touched; rows already NULL are harmless extras (the recompute is idempotent). The
		// refresh itself is dispatched asynchronously after commit: the affected set scales with the fleet (a fleet-wide failed-profile
		// resend touches every host), and a crash before it completes is healed by the hourly reconcile.
		if table == "host_mdm_windows_profiles" || isApple {
			if err := sqlx.SelectContext(ctx, tx, &rollupHostUUIDs,
				fmt.Sprintf(`SELECT host_uuid FROM %s WHERE %s = ? AND status IS NULL`, table, column),
				profileUUID); err != nil {
				return ctxerr.Wrap(ctx, err, "selecting affected hosts for batch resend")
			}
		}
		return nil
	})
	if err == nil {
		if isApple {
			ds.dispatchAppleStatusRollupRefresh(ctx, appleRollup, rollupHostUUIDs)
		} else {
			ds.dispatchWindowsProfilesStatusRollupRefresh(ctx, rollupHostUUIDs)
		}
	}
	return count, err
}

func (ds *Datastore) GetMDMConfigProfileStatus(ctx context.Context, profileUUID string) (fleet.MDMConfigProfileStatus, error) {
	switch {
	case strings.HasPrefix(profileUUID, fleet.MDMAppleProfileUUIDPrefix):
		return ds.getAppleMDMConfigProfileStatus(ctx, profileUUID)
	case strings.HasPrefix(profileUUID, fleet.MDMAppleDeclarationUUIDPrefix):
		return ds.getAppleMDMDeclarationStatus(ctx, profileUUID)
	case strings.HasPrefix(profileUUID, fleet.MDMWindowsProfileUUIDPrefix):
		return ds.getWindowsMDMConfigProfileStatus(ctx, profileUUID)
	case strings.HasPrefix(profileUUID, fleet.MDMAndroidProfileUUIDPrefix):
		return ds.getAndroidMDMConfigProfileStatus(ctx, profileUUID)
	default:
		return fleet.MDMConfigProfileStatus{}, ctxerr.Wrap(ctx, notFound("ConfigurationProfile").WithName(profileUUID))
	}
}

func (ds *Datastore) getAndroidMDMConfigProfileStatus(ctx context.Context, profileUUID string) (fleet.MDMConfigProfileStatus, error) {
	var counts fleet.MDMConfigProfileStatus

	stmt := `
SELECT
	CASE
		WHEN hmap.status = :status_failed THEN
			'failed'
		WHEN COALESCE(hmap.status, :status_pending) = :status_pending THEN
			'pending'
		WHEN hmap.status = :status_verifying THEN
			'verifying'
		WHEN hmap.status = :status_verified THEN
			'verified'
		ELSE
			''
	END AS final_status,
	SUM(1) AS count
FROM
	hosts h
	JOIN host_mdm hmdm ON h.id = hmdm.host_id
	JOIN android_devices ad ON h.id=ad.host_id
	JOIN host_mdm_android_profiles hmap ON hmap.host_uuid = h.uuid
WHERE
	h.platform = 'android' AND
	hmdm.enrolled = 1 AND
	hmap.profile_uuid = :profile_uuid
GROUP BY
	final_status`

	stmt, args, err := sqlx.Named(stmt, map[string]any{
		"status_failed":    fleet.MDMDeliveryFailed,
		"status_pending":   fleet.MDMDeliveryPending,
		"status_verifying": fleet.MDMDeliveryVerifying,
		"status_verified":  fleet.MDMDeliveryVerified,
		"profile_uuid":     profileUUID,
	})
	if err != nil {
		return counts, ctxerr.Wrap(ctx, err, "prepare arguments with sqlx.Named")
	}

	var rows []statusCounts
	err = sqlx.SelectContext(ctx, ds.reader(ctx), &rows, stmt, args...)
	if err != nil {
		return counts, err
	}

	for _, row := range rows {
		switch row.Status {
		case string(fleet.MDMDeliveryFailed):
			counts.Failed = row.Count
		case string(fleet.MDMDeliveryPending):
			counts.Pending += row.Count
		case string(fleet.MDMDeliveryVerifying):
			counts.Verifying = row.Count
		case string(fleet.MDMDeliveryVerified):
			counts.Verified = row.Count
		case "":
			ds.logger.DebugContext(ctx, fmt.Sprintf("counted %d android hosts for profile %s with mdm turned on but no profiles", row.Count, profileUUID))
		default:
			return counts, ctxerr.New(ctx, fmt.Sprintf("unexpected mdm android status count: status=%s, count=%d", row.Status, row.Count))
		}
	}
	return counts, nil
}

func (ds *Datastore) getWindowsMDMConfigProfileStatus(ctx context.Context, profileUUID string) (fleet.MDMConfigProfileStatus, error) {
	var counts fleet.MDMConfigProfileStatus

	stmt := `
SELECT
	CASE
		WHEN hmwp.status = :status_failed THEN
			'failed'
		WHEN COALESCE(hmwp.status, :status_pending) = :status_pending THEN
			'pending'
		WHEN hmwp.status = :status_verifying THEN
			'verifying'
		WHEN hmwp.status = :status_verified THEN
			'verified'
		ELSE
			''
	END AS final_status,
	SUM(1) AS count
FROM
	hosts h
	JOIN host_mdm hmdm ON h.id = hmdm.host_id
	JOIN mdm_windows_enrollments mwe ON h.uuid = mwe.host_uuid
	JOIN host_mdm_windows_profiles hmwp ON hmwp.host_uuid = h.uuid
WHERE
	mwe.device_state = :device_state_enrolled AND
	h.platform = 'windows' AND
	hmdm.is_server = 0 AND
	hmdm.enrolled = 1 AND ` + hostIsWindowsMDMOwner + ` AND
	hmwp.profile_uuid = :profile_uuid
GROUP BY
	final_status`

	stmt, args, err := sqlx.Named(stmt, map[string]any{
		"status_failed":         fleet.MDMDeliveryFailed,
		"status_pending":        fleet.MDMDeliveryPending,
		"status_verifying":      fleet.MDMDeliveryVerifying,
		"status_verified":       fleet.MDMDeliveryVerified,
		"device_state_enrolled": microsoft_mdm.MDMDeviceStateEnrolled,
		"profile_uuid":          profileUUID,
	})
	if err != nil {
		return counts, ctxerr.Wrap(ctx, err, "prepare arguments with sqlx.Named")
	}

	var rows []statusCounts
	err = sqlx.SelectContext(ctx, ds.reader(ctx), &rows, stmt, args...)
	if err != nil {
		return counts, err
	}

	// Note that hosts with "BitLocker action required" are counted as pending.
	for _, row := range rows {
		switch row.Status {
		case "failed":
			counts.Failed = row.Count
		case "pending":
			counts.Pending += row.Count
		case "verifying":
			counts.Verifying = row.Count
		case "verified":
			counts.Verified = row.Count
		case "":
			ds.logger.DebugContext(ctx, fmt.Sprintf("counted %d windows hosts for profile %s with mdm turned on but no profiles", row.Count, profileUUID))
		default:
			return counts, ctxerr.New(ctx, fmt.Sprintf("unexpected mdm windows status count: status=%s, count=%d", row.Status, row.Count))
		}
	}
	return counts, nil
}

func (ds *Datastore) getAppleMDMConfigProfileStatus(ctx context.Context, profileUUID string) (fleet.MDMConfigProfileStatus, error) {
	var counts fleet.MDMConfigProfileStatus

	// NOTE: the case computation of the status must follow the same logic as in
	// sqlJoinMDMAppleProfilesStatus (for non-file-vault, since this is for
	// custom settings).
	stmt := `
SELECT
	COUNT(id) AS count,
	CASE
		WHEN hmap.status = :status_failed THEN
			'failed'
		WHEN COALESCE(hmap.status, :status_pending) = :status_pending THEN
			'pending'
		WHEN hmap.status = :status_verifying THEN
			'verifying'
		WHEN hmap.status = :status_verified THEN
			'verified'
	END AS final_status
FROM
	hosts h
	JOIN host_mdm_apple_profiles hmap ON h.uuid = hmap.host_uuid
WHERE
	platform IN ('darwin', 'ios', 'ipados', 'tvos') AND
	hmap.profile_uuid = :profile_uuid AND
	( hmap.status NOT IN (:status_verified, :status_verifying) OR hmap.operation_type = :operation_install )
GROUP BY
	final_status HAVING final_status IS NOT NULL`

	stmt, args, err := sqlx.Named(stmt, map[string]any{
		"status_failed":     fleet.MDMDeliveryFailed,
		"status_pending":    fleet.MDMDeliveryPending,
		"status_verifying":  fleet.MDMDeliveryVerifying,
		"status_verified":   fleet.MDMDeliveryVerified,
		"operation_install": fleet.MDMOperationTypeInstall,
		"profile_uuid":      profileUUID,
	})
	if err != nil {
		return counts, ctxerr.Wrap(ctx, err, "prepare arguments with sqlx.Named")
	}

	var dest []struct {
		Count  uint   `db:"count"`
		Status string `db:"final_status"`
	}

	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &dest, stmt, args...); err != nil {
		return counts, err
	}

	byStatus := make(map[string]uint)
	for _, s := range dest {
		if _, ok := byStatus[s.Status]; ok {
			return counts, fmt.Errorf("duplicate status %s", s.Status)
		}
		byStatus[s.Status] = s.Count
	}

	for s, c := range byStatus {
		switch fleet.MDMDeliveryStatus(s) {
		case fleet.MDMDeliveryFailed:
			counts.Failed = c
		case fleet.MDMDeliveryPending:
			counts.Pending = c
		case fleet.MDMDeliveryVerifying:
			counts.Verifying = c
		case fleet.MDMDeliveryVerified:
			counts.Verified = c
		default:
			return counts, fmt.Errorf("unknown status %s", s)
		}
	}

	return counts, nil
}

func (ds *Datastore) getAppleMDMDeclarationStatus(ctx context.Context, declUUID string) (fleet.MDMConfigProfileStatus, error) {
	var counts fleet.MDMConfigProfileStatus

	// NOTE: the case computation of the status must follow the same logic as in
	// sqlJoinMDMAppleDeclarationsStatus.
	stmt := `
SELECT
	COUNT(id) AS count,
	CASE
		WHEN hmad.status = :status_failed THEN
			'failed'
		WHEN COALESCE(hmad.status, :status_pending) = :status_pending THEN
			'pending'
		WHEN hmad.status = :status_verifying THEN
			'verifying'
		WHEN hmad.status = :status_verified THEN
			'verified'
	END AS final_status
FROM
	hosts h
	JOIN host_mdm_apple_declarations hmad ON h.uuid = hmad.host_uuid
WHERE
	h.platform IN ('darwin', 'ios', 'ipados', 'tvos') AND
	( hmad.status NOT IN (:status_verified, :status_verifying) OR hmad.operation_type = :operation_install ) AND
	hmad.declaration_uuid = :declaration_uuid
GROUP BY
	final_status HAVING final_status IS NOT NULL`

	stmt, args, err := sqlx.Named(stmt, map[string]any{
		"status_failed":     fleet.MDMDeliveryFailed,
		"status_pending":    fleet.MDMDeliveryPending,
		"status_verifying":  fleet.MDMDeliveryVerifying,
		"status_verified":   fleet.MDMDeliveryVerified,
		"operation_install": fleet.MDMOperationTypeInstall,
		"declaration_uuid":  declUUID,
	})
	if err != nil {
		return counts, ctxerr.Wrap(ctx, err, "prepare arguments with sqlx.Named")
	}

	var dest []struct {
		Count  uint   `db:"count"`
		Status string `db:"final_status"`
	}

	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &dest, stmt, args...); err != nil {
		return counts, err
	}

	byStatus := make(map[string]uint)
	for _, s := range dest {
		if _, ok := byStatus[s.Status]; ok {
			return counts, fmt.Errorf("duplicate status %s", s.Status)
		}
		byStatus[s.Status] = s.Count
	}

	for s, c := range byStatus {
		switch fleet.MDMDeliveryStatus(s) {
		case fleet.MDMDeliveryFailed:
			counts.Failed = c
		case fleet.MDMDeliveryPending:
			counts.Pending = c
		case fleet.MDMDeliveryVerifying:
			counts.Verifying = c
		case fleet.MDMDeliveryVerified:
			counts.Verified = c
		default:
			return counts, fmt.Errorf("unknown status %s", s)
		}
	}

	return counts, nil
}

func (ds *Datastore) IsHostPendingMDMInstallVerification(ctx context.Context, hostUUID string) (bool, error) {
	stmt := `
SELECT EXISTS (
	SELECT 1
    FROM host_mdm_commands hmc
    JOIN hosts h ON hmc.host_id = h.id
    WHERE
		h.uuid = ? AND
		hmc.command_type = ?
) AS exists_flag
`
	var exists bool
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &exists, stmt, hostUUID, fleet.VerifySoftwareInstallVPPPrefix); err != nil {
		return false, ctxerr.Wrap(ctx, err, "check for acknowledged mdm command by host")
	}
	return exists, nil
}

type batchSetAssociationCurrentProfile struct {
	ProfileUUID string `db:"profile_uuid"`
	Name        string `db:"name"`
}

type BatchSetAssociationIncomingProfile struct {
	Name             string // Identifier or name depending on Platform.
	ProfileUUID      string
	LabelsIncludeAll []fleet.ConfigurationProfileLabel
	LabelsIncludeAny []fleet.ConfigurationProfileLabel
	LabelsExcludeAny []fleet.ConfigurationProfileLabel
}

// batchSetAssociations handles setting label and variable associations for all types of platform profiles.
func (ds *Datastore) batchSetLabelAndVariableAssociations(ctx context.Context, tx sqlx.ExtContext, platform string, teamID *uint, incomingProfiles []*BatchSetAssociationIncomingProfile, profilesVariablesByIdentifier []fleet.MDMProfileIdentifierFleetVariables) (updatedLabels bool, err error) {
	if len(incomingProfiles) == 0 {
		return false, nil // Do nothing on empty incoming profiles.
	}

	var currentProfilesQuery string

	// Set platform specific variables here to use later.
	switch platform {
	case "darwin":
		currentProfilesQuery = `SELECT profile_uuid, identifier as name FROM mdm_apple_configuration_profiles WHERE team_id = ? AND identifier IN (?)`
	case "windows":
		currentProfilesQuery = `SELECT profile_uuid, name FROM mdm_windows_configuration_profiles WHERE team_id = ? AND name IN (?)`
	case "android":
		currentProfilesQuery = `SELECT profile_uuid, name FROM mdm_android_configuration_profiles WHERE team_id = ? AND name IN (?)`
	default:
		return false, ctxerr.Errorf(ctx, "unsupported platform %q", platform)
	}

	var profTeamID uint
	if teamID != nil {
		profTeamID = *teamID
	}

	var incomingNames []string
	incomingProfilesMap := make(map[string]*BatchSetAssociationIncomingProfile)
	for _, p := range incomingProfiles {
		incomingNames = append(incomingNames, p.Name)
		incomingProfilesMap[p.Name] = p
	}
	stmt, args, err := sqlx.In(currentProfilesQuery, profTeamID, incomingNames)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "prepare current profiles query")
	}

	// A list of all new and updated profiles
	var currentProfiles []*batchSetAssociationCurrentProfile
	if err := sqlx.SelectContext(ctx, tx, &currentProfiles, stmt, args...); err != nil {
		return false, ctxerr.Wrap(ctx, err, "select current profiles")
	}

	incomingLabels := []fleet.ConfigurationProfileLabel{}
	var profsWithoutLabels []string

	for _, currentProfile := range currentProfiles {
		incomingProf, ok := incomingProfilesMap[currentProfile.Name]
		if !ok {
			return false, ctxerr.Errorf(ctx, "profile %q is in the database but was not incoming", currentProfile.Name)
		}

		var profHasLabel bool
		for _, label := range incomingProf.LabelsIncludeAll {
			label.ProfileUUID = currentProfile.ProfileUUID
			label.Exclude = false
			label.RequireAll = true
			incomingLabels = append(incomingLabels, label)
			profHasLabel = true
		}
		for _, label := range incomingProf.LabelsIncludeAny {
			label.ProfileUUID = currentProfile.ProfileUUID
			label.Exclude = false
			label.RequireAll = false
			incomingLabels = append(incomingLabels, label)
			profHasLabel = true
		}
		for _, label := range incomingProf.LabelsExcludeAny {
			label.ProfileUUID = currentProfile.ProfileUUID
			label.Exclude = true
			label.RequireAll = false
			incomingLabels = append(incomingLabels, label)
			profHasLabel = true
		}
		if !profHasLabel {
			profsWithoutLabels = append(profsWithoutLabels, currentProfile.ProfileUUID)
		}
	}

	var didUpdateLabels bool
	if didUpdateLabels, err = batchSetProfileLabelAssociationsDB(ctx, tx, incomingLabels, profsWithoutLabels,
		platform); err != nil {
		return false, ctxerr.Wrap(ctx, err, fmt.Sprintf("inserting %s profile label associations", platform))
	}

	// save fleet variables associated with profiles (both new and updated)
	// Note: currentProfiles contains all incoming profiles (new AND updated), not just new ones
	// Process ALL profiles to ensure stale variable associations are cleared for profiles that no longer have variables
	var varPrefix string
	switch platform {
	case "darwin":
		varPrefix = fleet.MDMAppleProfileUUIDPrefix
	case "windows":
		varPrefix = fleet.MDMWindowsProfileUUIDPrefix
	case "android":
		varPrefix = fleet.MDMAndroidProfileUUIDPrefix
	}
	profileVariablesByName := make(map[string][]fleet.FleetVarName, len(profilesVariablesByIdentifier))
	for _, pv := range profilesVariablesByIdentifier {
		if name, ok := strings.CutPrefix(pv.Identifier, varPrefix); ok {
			profileVariablesByName[name] = pv.FleetVariables
		}
	}

	// collect ALL profile UUIDs, including those without variables (to clear stale associations)
	var profilesVarsToUpsert []fleet.MDMProfileUUIDFleetVariables
	for _, p := range currentProfiles {
		vars := profileVariablesByName[p.Name] // defaults to nil/empty slice if not found
		// Include every profile, even those without variables, so the helper can clear old associations
		profilesVarsToUpsert = append(profilesVarsToUpsert, fleet.MDMProfileUUIDFleetVariables{
			ProfileUUID:    p.ProfileUUID,
			FleetVariables: vars, // may be empty/nil, which will clear associations
		})
	}

	if len(profilesVarsToUpsert) > 0 {
		var didUpdateVariableAssociations bool
		if didUpdateVariableAssociations, err = batchSetProfileVariableAssociationsDB(ctx, tx, profilesVarsToUpsert, platform, false); err != nil {
			return false, ctxerr.Wrap(ctx, err, fmt.Sprintf("inserting %s profile variable associations", platform))
		}

		return didUpdateVariableAssociations, nil
	}

	return didUpdateLabels, nil
}

func reconcileHostEmailsFromMdmIdpAccountsDB(ctx context.Context, tx sqlx.ExtContext, logger *slog.Logger, hostID uint) (*fleet.MDMIdPAccount, error) {
	accts, err := getMDMIdPAccountsByHostIDs(ctx, tx, logger, []uint{hostID})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get host mdm idp account email")
	}
	idp := accts[hostID]

	// manual ("idp") and device-reported ("entra_join") rows are reported under the
	// same "mdm_idp_accounts" source, so all three reconcile together.
	var hostEmails []fleet.HostDeviceMapping
	selectStmt := `SELECT id, host_id, email, source FROM host_emails WHERE host_id = ? AND source IN (?, ?, ?)`
	if err := sqlx.SelectContext(ctx, tx, &hostEmails, selectStmt, hostID, fleet.DeviceMappingMDMIdpAccounts, fleet.DeviceMappingIDP, fleet.DeviceMappingEntraJoin); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get host_emails")
	}

	var mdmIdpEmails, manualIdpEmails []fleet.HostDeviceMapping
	for _, he := range hostEmails {
		if he.Source == fleet.DeviceMappingIDP || he.Source == fleet.DeviceMappingEntraJoin {
			manualIdpEmails = append(manualIdpEmails, he)
			continue
		}
		mdmIdpEmails = append(mdmIdpEmails, he)
	}

	// TODO: discuss email vs. username with Victor
	var idpEmail, idpAccountUUID string
	if idp != nil {
		idpEmail = idp.Email
		idpAccountUUID = idp.UUID
	}

	// if we don't have idp info, we can just delete any prior host mdm idp account
	// emails; manually set mappings are left alone since they don't come from an
	// enrollment
	if idpEmail == "" {
		if len(mdmIdpEmails) == 0 {
			// nothing to do
			logger.InfoContext(ctx, "reconcile host emails: no mdm idp account and no host emails", "host_id", hostID, "account_uuid", idpAccountUUID, "manual_idp_mappings", len(manualIdpEmails))
			return nil, nil
		}
		// delete any prior host mdm idp account emails
		delStmt := "DELETE FROM host_emails WHERE host_id = ? AND source = ?"
		if _, err := tx.ExecContext(ctx, delStmt, hostID, fleet.DeviceMappingMDMIdpAccounts); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "delete host_emails")
		}
		return idp, nil
	}

	// analyze existing host emails to see if we have a match; we also want to handle potential
	// duplicates because we don't have good constraints on the host_emails table
	hits, misses := []fleet.HostDeviceMapping{}, []fleet.HostDeviceMapping{}
	for _, he := range mdmIdpEmails {
		if he.Email == idp.Email {
			hits = append(hits, he)
		} else {
			misses = append(misses, he)
		}
	}

	// the authenticated IdP account supersedes any manually set mapping; otherwise the
	// API would report both under the "mdm_idp_accounts" source as a duplicate device
	// mapping. This mirrors SetOrUpdateIDPHostDeviceMapping, which deletes both sources
	// before inserting.
	misses = append(misses, manualIdpEmails...)

	maxCapacity := len(misses)
	if len(hits) > 1 {
		maxCapacity += len(hits) - 1
	}
	idsToDelete := make([]uint, 0, maxCapacity)
	var removingEntraJoin bool
	if len(misses) > 0 {
		// log the emails we'll be deleting
		msg := "reconcile host emails: deleting emails"
		for _, m := range misses {
			idsToDelete = append(idsToDelete, m.ID)
			msg += fmt.Sprintf(" %s", m.Email)
			if m.Source == fleet.DeviceMappingEntraJoin {
				removingEntraJoin = true
			}
		}
		logger.InfoContext(ctx, msg, "host_id", hostID)
	}

	var idToUpdate uint
	if len(hits) > 0 {
		// if we have more than one hit, we'll just update the first one
		idToUpdate = hits[0].ID
	}
	if len(hits) > 1 {
		// this should not happen, but if it does we want to know about it
		logger.InfoContext(ctx, "reconcile host emails: found duplicate mdm idp account host email", "host_id", hostID, "email", idp.Email, "account_uuid", idp.UUID)
		for _, h := range hits[1:] {
			idsToDelete = append(idsToDelete, h.ID) // we'll delete all but the first
		}
	}

	if len(idsToDelete) > 0 {
		// perform the delete
		stmt, args, err := sqlx.In("DELETE FROM host_emails WHERE id IN (?)", idsToDelete)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "prepare delete host_emails arguments")
		}
		if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "delete host_emails")
		}
	}
	// The rows above come from this transaction's snapshot. A device report committed since then left an Entra join row
	// they don't include, so delete by source too, a current read, or that row and its link would survive next to the
	// authenticated mapping, which stops the Entra ingest from ever cleaning them up.
	entraDelRes, err := tx.ExecContext(ctx, `DELETE FROM host_emails WHERE host_id = ? AND source = ?`, hostID, fleet.DeviceMappingEntraJoin)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "delete entra join host_emails")
	}
	if n, err := entraDelRes.RowsAffected(); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "delete entra join host_emails rows affected")
	} else if n > 0 {
		removingEntraJoin = true
	}
	if removingEntraJoin {
		// Drop the SCIM link that came with the device-reported mapping so the
		// authenticated user gets linked; the association step skips hosts that have one.
		if _, err := deleteObservedHostSCIMUserMapping(ctx, tx, hostID); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "delete scim link of superseded entra join mapping")
		}
	}

	if idToUpdate != 0 {
		// perform the update
		logger.InfoContext(ctx, "reconcile host emails: update host mdm idp account email", "host_id", hostID, "email", idpEmail)
		updateStmt := "UPDATE host_emails SET email = ? WHERE id = ?"
		if _, err := tx.ExecContext(ctx, updateStmt, idpEmail, idToUpdate); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "update host_emails")
		}
		return idp, nil
	}

	// insert new email
	logger.InfoContext(ctx, "reconcile host emails: insert host mdm idp account email", "host_id", hostID, "email", idpEmail, "account_uuid", idp.UUID)
	insStmt := "INSERT INTO host_emails (email, host_id, source) VALUES (?, ?, ?)"
	if _, err := tx.ExecContext(ctx, insStmt, idpEmail, hostID, fleet.DeviceMappingMDMIdpAccounts); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "insert host_emails")
	}

	return idp, nil
}

// getMDMIdPAccountsByHostIDs returns the IdP account linked to each of the given
// hosts, keyed by host id. Hosts with no linked account are absent from the
// result; host_mdm_idp_accounts is unique on host_uuid, so a host has at most one.
func getMDMIdPAccountsByHostIDs(ctx context.Context, q sqlx.QueryerContext, logger *slog.Logger, hostIDs []uint) (map[uint]*fleet.MDMIdPAccount, error) {
	if len(hostIDs) == 0 {
		return nil, nil
	}

	stmt, args, err := sqlx.In(`
		SELECT h.id AS host_id, mia.uuid, mia.username, mia.fullname, mia.email
		FROM hosts h
		JOIN host_mdm_idp_accounts hmia ON hmia.host_uuid = h.uuid
		JOIN mdm_idp_accounts mia ON mia.uuid = hmia.account_uuid
		WHERE h.id IN (?)`, hostIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "prepare get host mdm idp accounts arguments")
	}

	var rows []struct {
		HostID uint `db:"host_id"`
		fleet.MDMIdPAccount
	}
	if err := sqlx.SelectContext(ctx, q, &rows, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "select host mdm idp accounts")
	}

	accts := make(map[uint]*fleet.MDMIdPAccount, len(rows))
	for i := range rows {
		accts[rows[i].HostID] = &rows[i].MDMIdPAccount
	}

	var missing []uint
	for _, hostID := range hostIDs {
		if _, ok := accts[hostID]; !ok {
			missing = append(missing, hostID)
		}
	}
	if len(missing) > 0 {
		// TODO: consider falling back to the legacy enroll ref
		logger.InfoContext(ctx, "get host mdm idp accounts: no account found", "host_ids", fmt.Sprintf("%+v", missing))
	}

	return accts, nil
}

func (ds *Datastore) CleanUpMDMManagedCertificates(ctx context.Context) error {
	_, err := ds.writer(ctx).ExecContext(ctx, `
	DELETE hmmc FROM host_mdm_managed_certificates hmmc
LEFT JOIN host_mdm_apple_profiles hmap ON hmmc.host_uuid = hmap.host_uuid
    AND hmmc.profile_uuid = hmap.profile_uuid
LEFT JOIN host_mdm_windows_profiles hwmp ON hmmc.host_uuid = hwmp.host_uuid
    AND hmmc.profile_uuid = hwmp.profile_uuid
WHERE
    hmap.host_uuid IS NULL
    AND hwmp.host_uuid IS NULL`)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "clean up mdm certificate profiles")
	}
	return nil
}

func (ds *Datastore) BulkUpsertMDMManagedCertificates(ctx context.Context, payload []*fleet.MDMManagedCertificate) error {
	if len(payload) == 0 {
		return nil
	}

	executeUpsertBatch := func(valuePart string, args []any) error {
		stmt := fmt.Sprintf(
			`
	    INSERT INTO host_mdm_managed_certificates (
              host_uuid,
              profile_uuid,
              challenge_retrieved_at,
			  not_valid_before,
	          not_valid_after,
			  type,
			  ca_name,
			  serial
            )
            VALUES %s
            ON DUPLICATE KEY UPDATE
              challenge_retrieved_at = VALUES(challenge_retrieved_at),
			  not_valid_before = VALUES(not_valid_before),
			  not_valid_after = VALUES(not_valid_after),
			  type = VALUES(type),
			  ca_name = VALUES(ca_name),
			  serial = VALUES(serial)`,
			strings.TrimSuffix(valuePart, ","),
		)

		_, err := ds.writer(ctx).ExecContext(ctx, stmt, args...)
		return err
	}

	generateValueArgs := func(p *fleet.MDMManagedCertificate) (string, []any) {
		valuePart := "(?, ?, ?, ?, ?, ?, ?, ?),"
		args := []any{p.HostUUID, p.ProfileUUID, p.ChallengeRetrievedAt, p.NotValidBefore, p.NotValidAfter, p.Type, p.CAName, p.Serial}
		return valuePart, args
	}

	const defaultBatchSize = 1000
	batchSize := defaultBatchSize
	if ds.testUpsertMDMDesiredProfilesBatchSize > 0 {
		batchSize = ds.testUpsertMDMDesiredProfilesBatchSize
	}

	if err := batchProcessDB(payload, batchSize, generateValueArgs, executeUpsertBatch); err != nil {
		return err
	}

	return nil
}

const mdmManagedCertificateCols = `profile_uuid, host_uuid, challenge_retrieved_at, not_valid_before, not_valid_after, type, ca_name, serial, updated_at`

func (ds *Datastore) ListHostMDMManagedCertificates(ctx context.Context, hostUUID string) ([]*fleet.MDMManagedCertificate, error) {
	hostCertsToRenew := []*fleet.MDMManagedCertificate{}
	err := sqlx.SelectContext(ctx, ds.reader(ctx), &hostCertsToRenew, `
	SELECT `+mdmManagedCertificateCols+`
	FROM host_mdm_managed_certificates
	WHERE host_uuid = ?
	`, hostUUID)
	return hostCertsToRenew, ctxerr.Wrap(ctx, err, "get mdm managed certificates for host")
}

func (ds *Datastore) ListMDMManagedCertificatesForHostProfiles(ctx context.Context, hostProfiles []fleet.HostProfileUUID) ([]*fleet.MDMManagedCertificate, error) {
	var certs []*fleet.MDMManagedCertificate
	const batchSize = 1000
	err := common_mysql.BatchProcessSimple(hostProfiles, batchSize, func(batch []fleet.HostProfileUUID) error {
		args := make([]any, 0, len(batch)*2)
		for _, hp := range batch {
			args = append(args, hp.HostUUID, hp.ProfileUUID)
		}
		stmt := `
	SELECT ` + mdmManagedCertificateCols + `
	FROM host_mdm_managed_certificates
	WHERE (host_uuid, profile_uuid) IN (` + strings.TrimSuffix(strings.Repeat("(?, ?),", len(batch)), ",") + `)`
		var batchCerts []*fleet.MDMManagedCertificate
		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &batchCerts, stmt, args...); err != nil {
			return ctxerr.Wrap(ctx, err, "list mdm managed certificates for host profiles")
		}
		certs = append(certs, batchCerts...)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return certs, nil
}

// RenewMDMManagedCertificates marks managed certificate profiles for resend when renewal is required
func (ds *Datastore) RenewMDMManagedCertificates(ctx context.Context) error {
	totalHostCertsToRenew := 0
	// Iteration set: every renewable CA type plus a NULL "non-proxied" bucket.
	// Non-proxied (NULL-type) rows come from cert ingestion (no Fleet-side
	// proxy step → no known CA type) and need their own renewal pass.
	hostCertTypesToRenew := fleet.ListCATypesWithRenewalSupport()
	typeMatchers := make([]sql.NullString, 0, len(hostCertTypesToRenew)+1)
	for _, t := range hostCertTypesToRenew {
		typeMatchers = append(typeMatchers, sql.NullString{String: string(t), Valid: true})
	}
	typeMatchers = append(typeMatchers, sql.NullString{Valid: false})
	// Map is used to take advantage of Go map iteration order randomization so that
	// if a customer is issuing certs across multiple platforms we will not bias renewals
	// toward a specific platform
	hostProfileTables := map[string]string{
		"apple":   "host_mdm_apple_profiles",
		"windows": "host_mdm_windows_profiles",
	}
	for _, typeMatcher := range typeMatchers {
		hostCertType := typeMatcher.String
		if !typeMatcher.Valid {
			hostCertType = "non_proxied"
		}
		// Limit to 1000 renewals per CA type per run across all platforms
		limit := 1000
		for hostPlatform, table := range hostProfileTables {
			if limit == 0 {
				ds.logger.DebugContext(
					ctx, "skipping check of certificates hosts to renew, limit exceeded by prior platform",
					"host_cert_type", hostCertType,
					"host_platform", hostPlatform,
				)
				continue
			}
			// This will trigger a resend next time profiles are checked
			updateQuery := `UPDATE ` + table + ` SET status = NULL WHERE status IS NOT NULL AND operation_type = ? AND (`
			hostProfileClause := ``
			values := []any{fleet.MDMOperationTypeInstall}
			hostCertsToRenew := []struct {
				HostUUID       string    `db:"host_uuid"`
				ProfileUUID    string    `db:"profile_uuid"`
				NotValidAfter  time.Time `db:"not_valid_after"`
				ValidityPeriod int       `db:"validity_period"`
			}{}
			// Fetch all MDM Managed certificates of the given type (or NULL for
			// non-proxied) that aren't already queued for resend (hmap.status=null) and which
			// * Have a validity period > 30 days and are expiring in the next 30 days
			// * Have a validity period <= 30 days and are within half the validity period of expiration
			// nb: we SELECT not_valid_after and validity_period here so we can use them in the HAVING clause, but
			// we don't actually need them for the update logic. The `<=>` operator
			// is null-safe equal: matches non-NULL values like `=` and matches NULL
			// when both sides are NULL.
			err := sqlx.SelectContext(ctx, ds.reader(ctx), &hostCertsToRenew, `
	SELECT
		hmmc.host_uuid,
		hmmc.profile_uuid,
		hmmc.not_valid_after,
		DATEDIFF(hmmc.not_valid_after, hmmc.not_valid_before) AS validity_period
	FROM
		host_mdm_managed_certificates hmmc
	INNER JOIN
		`+table+` hp
		ON hmmc.host_uuid = hp.host_uuid AND hmmc.profile_uuid = hp.profile_uuid
	WHERE
		hmmc.type <=> ? AND hp.status IS NOT NULL AND hp.operation_type = ?
	HAVING
		validity_period IS NOT NULL AND
		((validity_period > 30 AND not_valid_after < DATE_ADD(NOW(), INTERVAL 30 DAY)) OR
		(validity_period <= 30 AND not_valid_after < DATE_ADD(NOW(), INTERVAL validity_period/2 DAY)))
	LIMIT ?`, typeMatcher, fleet.MDMOperationTypeInstall, limit)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "retrieving mdm managed certificates to renew")
			}
			if len(hostCertsToRenew) == 0 {
				ds.logger.DebugContext(
					ctx, "No certificates on hosts to renew",
					"host_cert_type", hostCertType,
					"host_platform", hostPlatform,
				)
				continue
			}
			limit -= len(hostCertsToRenew)
			totalHostCertsToRenew += len(hostCertsToRenew)

			allHostAndProfileIdsToRenew := make([]string, len(hostCertsToRenew))
			for _, hostCertToRenew := range hostCertsToRenew {
				hostProfileClause += `(host_uuid = ? AND profile_uuid = ?) OR `
				values = append(values, hostCertToRenew.HostUUID, hostCertToRenew.ProfileUUID)

				allHostAndProfileIdsToRenew = append(allHostAndProfileIdsToRenew, hostCertToRenew.HostUUID+":"+hostCertToRenew.ProfileUUID)
			}
			hostProfileClause = strings.TrimSuffix(hostProfileClause, " OR ")

			ds.logger.InfoContext(ctx, "Renewing MDM managed certificates", "len", len(hostCertsToRenew), "type", hostCertType, "platform", hostPlatform)
			ds.logger.DebugContext(ctx, "Host and profile IDs for certificates to renew", "host_profile_ids", allHostAndProfileIdsToRenew)
			err = ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
				_, err := tx.ExecContext(ctx, updateQuery+hostProfileClause+")", values...)
				if err != nil {
					return ctxerr.Wrap(ctx, err, "updating mdm managed certificates to renew")
				}
				// The rows above now have status NULL, which the summary reports as pending, so refresh
				// the per-host profile status rollup in the same transaction.
				hostUUIDs := make([]string, 0, len(hostCertsToRenew))
				for _, hostCertToRenew := range hostCertsToRenew {
					hostUUIDs = append(hostUUIDs, hostCertToRenew.HostUUID)
				}
				// This path only updates profile rows, so no rollup row can be orphaned.
				if table == "host_mdm_windows_profiles" {
					if err := updateWindowsProfilesStatusRollupDB(ctx, tx, hostUUIDs, true); err != nil {
						return ctxerr.Wrap(ctx, err, "updating windows profiles status rollup after certificate renewal")
					}
				}
				if r, ok := appleStatusRollupForTable(table); ok {
					if err := r.refreshDB(ctx, tx, hostUUIDs, true); err != nil {
						return ctxerr.Wrap(ctx, err, "updating apple status rollup after certificate renewal")
					}
				}
				return nil
			})
			if err != nil {
				return ctxerr.Wrap(ctx, err, "renewing mdm managed certificates")
			}
		}
	}

	return nil
}

// GetHostMDMIdentifiers searches for a host by identifier (hostname, uuid, or hardware_serial).
//
// NOTE: We're not using existing methods like ds.whereFilterHostsByIdentifier,
// ds.HostIDsByIdentifier, ds.HostLiteByIdentifier because those methods are poorly
// optimized for the indexes we currently have on the hosts table.
// They filter with disjunctive conditions like `hostname = ? OR uuid = ?` as well as
// `? IN(hostname, uuid)`. These existing queries aren't really suited for either composite
// indexes or indexes on individual columns, and the optimizer ends up with executions that
// resort full table scans or minimally filtered results (when the optimizer is using
// indexes on team id and the like. Full-text indexes might be an option, but we've had
// difficulties managing those for the hosts table in the past.
//
// So we're writing a custom query here that uses a UNION with three subqueries, each targeting
// a specific column index: hostname, uuid, and hardware
func (ds *Datastore) GetHostMDMIdentifiers(ctx context.Context, identifier string, teamFilter fleet.TeamFilter) ([]*fleet.HostMDMIdentifiers, error) {
	whereTeam := ds.whereFilterHostsByTeams(teamFilter, "h")
	columns := "id, uuid, hardware_serial, hostname, platform, team_id"

	// TODO: Add index for `hostname` or remove query? If removing, we'd need to update API
	// documentation? Breaking change? For now, adding a secondary team filter inside hostname part
	// of the union subquery to narrow the scope somewhat
	stmt := `
SELECT ` + columns + ` FROM (
	SELECT ` + columns + ` FROM hosts h WHERE hostname = ? AND ` + whereTeam + `
	UNION SELECT ` + columns + ` FROM hosts WHERE uuid = ?
	UNION SELECT ` + columns + ` FROM hosts WHERE hardware_serial = ? ) h
WHERE ` + whereTeam

	var dest []*fleet.HostMDMIdentifiers
	args := []any{identifier, identifier, identifier}
	err := sqlx.SelectContext(ctx, ds.reader(ctx), &dest, stmt, args...)
	switch {
	case err != nil:
		return nil, ctxerr.Wrap(ctx, err, "get host by identifier for mdm")
	case len(dest) == 0:
		return nil, notFound("Host").WithName(identifier)
	default:
		return dest, nil
	}
}
