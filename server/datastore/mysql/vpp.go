package mysql

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/automatic_policy"
	"github.com/fleetdm/fleet/v4/server/authz"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxdb"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	platform_mysql "github.com/fleetdm/fleet/v4/server/platform/mysql"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/google/uuid"
	"github.com/jmoiron/sqlx"
)

func (ds *Datastore) GetVPPAppMetadataByTeamAndTitleID(ctx context.Context, teamID *uint, titleID uint) (*fleet.VPPAppStoreApp, error) {
	versions, err := ds.getAppStoreAppVersionsByTeamAndTitleID(ctx, teamID, titleID, true)
	if err != nil {
		return nil, err
	}
	return versions[0], nil
}

func (ds *Datastore) GetAppStoreAppVersionsByTeamAndTitleID(ctx context.Context, teamID uint, titleID uint) ([]*fleet.VPPAppStoreApp, error) {
	return ds.getAppStoreAppVersionsByTeamAndTitleID(ctx, &teamID, titleID, false)
}

func (ds *Datastore) getAppStoreAppVersionsForTitles(ctx context.Context, teamID *uint, titleIDs []uint) ([]*fleet.VPPAppStoreApp, error) {
	if len(titleIDs) == 0 {
		return nil, nil
	}

	query := `
SELECT
	vap.title_id,
	vap.adam_id,
	vap.platform,
	vap.name,
	vap.latest_version,
	vat.self_service,
	vat.install_during_setup,
	vat.id vpp_apps_teams_id,
	vat.vpp_token_id,
	vat.name version_name,
	vat.created_at added_at,
	vat.configuration_updated_at,
	IF(vat.update_schedule_enabled = 1 OR vat.start_time != '', vat.update_schedule_enabled, NULL) AS auto_update_enabled,
	IF(vat.update_schedule_enabled = 1 OR vat.start_time != '', vat.start_time, NULL) AS auto_update_window_start,
	IF(vat.update_schedule_enabled = 1 OR vat.start_time != '', vat.end_time, NULL) AS auto_update_window_end,
	NULLIF(vap.icon_url, '') AS icon_url,
	vap.bundle_identifier AS bundle_identifier,
	isc.contents AS install_script,
	usc.contents AS uninstall_script,
	IF(vat.platform = 'windows', COALESCE(psc.contents, ''), NULL) AS post_install_script,
	IF(vat.platform = 'windows', COALESCE(vat.pre_install_query, ''), NULL) AS pre_install_query
FROM
	vpp_apps vap
	INNER JOIN vpp_apps_teams vat ON vat.adam_id = vap.adam_id AND vat.platform = vap.platform
	LEFT JOIN script_contents isc ON isc.id = vat.install_script_content_id AND vat.platform = 'windows'
	LEFT JOIN script_contents usc ON usc.id = vat.uninstall_script_content_id AND vat.platform = 'windows'
	LEFT JOIN script_contents psc ON psc.id = vat.post_install_script_content_id AND vat.platform = 'windows'
WHERE
	vap.title_id IN (?) %s
ORDER BY vat.id`

	// when team id is not nil, we need to filter by the global or team id given.
	args := []any{titleIDs}
	teamFilter := ""
	if teamID != nil {
		args = append(args, *teamID)
		teamFilter = "AND vat.global_or_team_id = ?"
	}

	query, args, err := sqlx.In(fmt.Sprintf(query, teamFilter), args...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build get VPP app metadata query")
	}
	var versions []*fleet.VPPAppStoreApp
	err = sqlx.SelectContext(ctx, ds.reader(ctx), &versions, query, args...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get VPP app metadata")
	}
	return versions, nil
}

func (ds *Datastore) getAppStoreAppVersionsByTeamAndTitleID(ctx context.Context, teamID *uint, titleID uint, onlyFirstAdded bool) ([]*fleet.VPPAppStoreApp, error) {
	versions, err := ds.getAppStoreAppVersionsForTitles(ctx, teamID, []uint{titleID})
	if err != nil {
		return nil, err
	}
	if len(versions) == 0 {
		return nil, ctxerr.Wrap(ctx, notFound("VPPApp"), "get VPP app metadata")
	}
	if onlyFirstAdded {
		versions = versions[:1]
	}

	tmID := ptr.ValOrZero(teamID)

	// Read the display name, automatic install policies, and icon once since they are set per title
	displayName, err := ds.getSoftwareTitleDisplayName(ctx, tmID, titleID)
	if err != nil && !fleet.IsNotFound(err) {
		return nil, ctxerr.Wrap(ctx, err, "get display name for app store app")
	}

	var policies []fleet.AutomaticInstallPolicy
	policiesByVersionID := make(map[uint][]fleet.AutomaticInstallPolicy)
	var iconURL *string
	if teamID != nil {
		policies, err = ds.getPoliciesBySoftwareTitleIDs(ctx, []uint{titleID}, *teamID)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "get policies by software title ID")
		}
		for _, p := range policies {
			if p.VPPAppsTeamsID != nil {
				policiesByVersionID[*p.VPPAppsTeamsID] = append(policiesByVersionID[*p.VPPAppsTeamsID], p)
			}
		}

		icon, err := ds.GetSoftwareTitleIcon(ctx, *teamID, titleID)
		if err != nil && !fleet.IsNotFound(err) {
			return nil, ctxerr.Wrap(ctx, err, "get software title icon")
		}
		if icon != nil {
			iconURL = new(icon.IconUrl())
		}
	}

	versionIDs := make([]uint, 0, len(versions))
	for _, app := range versions {
		versionIDs = append(versionIDs, app.VPPAppsTeamsID)
	}
	labelsByVersionID, err := ds.getVPPAppLabels(ctx, versionIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get vpp app labels")
	}
	categoriesByVersionID, err := ds.getCategoriesForVPPApps(ctx, versionIDs)
	if err != nil {
		return nil, err
	}

	// Select configuration separately because we can't scan NULL into json.RawMessage, if this is for a fleet
	var configurationByVersionID map[uint][]byte
	if teamID != nil {
		configurationByVersionID, err = ds.BulkGetVPPAppConfigurations(ctx, versionIDs)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "get configuration for app store app")
		}
	}

	for _, app := range versions {
		var exclAny, inclAny, inclAll []fleet.SoftwareScopeLabel
		for _, l := range labelsByVersionID[app.VPPAppsTeamsID] {
			switch {
			case l.Exclude && !l.RequireAll:
				exclAny = append(exclAny, l)
			case !l.Exclude && l.RequireAll:
				inclAll = append(inclAll, l)
			case !l.Exclude && !l.RequireAll:
				inclAny = append(inclAny, l)
			default:
				ds.logger.WarnContext(ctx, "vpp app has an unsupported label scope", "vpp_apps_teams_id", app.VPPAppsTeamsID, "invalid_label", fmt.Sprintf("%#v", l))
			}
		}

		var count int
		for _, set := range [][]fleet.SoftwareScopeLabel{exclAny, inclAny, inclAll} {
			if len(set) > 0 {
				count++
			}
		}
		if count > 1 {
			ds.logger.WarnContext(ctx, "vpp app has more than one scope of labels", "vpp_apps_teams_id", app.VPPAppsTeamsID, "include_any", fmt.Sprintf("%v", inclAny), "exclude_any", fmt.Sprintf("%v", exclAny), "include_all", fmt.Sprintf("%v", inclAll))
		}
		app.LabelsExcludeAny = exclAny
		app.LabelsIncludeAny = inclAny
		app.LabelsIncludeAll = inclAll

		app.Categories = categoriesByVersionID[app.VPPAppsTeamsID]

		app.DisplayName = displayName

		if configuration, ok := configurationByVersionID[app.VPPAppsTeamsID]; ok {
			app.Configuration = configuration
		}

		app.AutomaticInstallPolicies = policiesByVersionID[app.VPPAppsTeamsID]
		if iconURL != nil {
			app.IconURL = iconURL
		}
	}

	return versions, nil
}

func (ds *Datastore) getCategoriesForVPPApps(ctx context.Context, vppAppsTeamIDs []uint) (map[uint][]string, error) {
	stmt, args, err := sqlx.In(`
SELECT
	vatsc.vpp_app_team_id,
	sc.name
FROM software_categories sc
JOIN vpp_app_team_software_categories vatsc ON sc.id = vatsc.software_category_id
WHERE vatsc.vpp_app_team_id IN (?)`, vppAppsTeamIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build get categories for vpp apps query")
	}

	var categories []struct {
		VPPAppsTeamsID uint   `db:"vpp_app_team_id"`
		Name           string `db:"name"`
	}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &categories, stmt, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get categories for vpp apps")
	}

	categoriesByVersionID := make(map[uint][]string, len(vppAppsTeamIDs))
	for _, category := range categories {
		categoriesByVersionID[category.VPPAppsTeamsID] = append(categoriesByVersionID[category.VPPAppsTeamsID], category.Name)
	}
	return categoriesByVersionID, nil
}

func (ds *Datastore) getVPPAppLabels(ctx context.Context, vppAppsTeamsIDs []uint) (map[uint][]fleet.SoftwareScopeLabel, error) {
	query, args, err := sqlx.In(`
SELECT
	vatl.vpp_app_team_id,
	label_id,
	exclude,
	l.name AS label_name,
	va.title_id AS title_id,
	require_all
FROM
	vpp_app_team_labels vatl
	JOIN vpp_apps_teams vat ON vat.id = vatl.vpp_app_team_id
	JOIN vpp_apps va ON va.adam_id = vat.adam_id
	JOIN labels l ON l.id = vatl.label_id
WHERE
	vatl.vpp_app_team_id IN (?) AND va.platform = vat.platform
`, vppAppsTeamsIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build get vpp app labels query")
	}

	var labels []struct {
		VPPAppsTeamsID uint `db:"vpp_app_team_id"`
		fleet.SoftwareScopeLabel
	}
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &labels, query, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get vpp app labels")
	}

	labelsByVersionID := make(map[uint][]fleet.SoftwareScopeLabel, len(vppAppsTeamsIDs))
	for _, label := range labels {
		labelsByVersionID[label.VPPAppsTeamsID] = append(labelsByVersionID[label.VPPAppsTeamsID], label.SoftwareScopeLabel)
	}
	return labelsByVersionID, nil
}

// Select the status of an App Store app version on each host, counting at most one installed, one pending and one failed version per host.
// The installed version is the latest successful install, failed and pending installs count only when they are newer than it.
const vppAppVersionHostStatusesQuery = `
WITH

-- select the latest upcoming activity of each host and version
upcoming AS (
	SELECT
		ua.host_id,
		vaua.vpp_app_team_id,
		MAX(ua.id) AS id
	FROM
		upcoming_activities ua
		JOIN vpp_app_upcoming_activities vaua ON ua.id = vaua.upcoming_activity_id
		JOIN vpp_apps_teams vat ON vat.id = vaua.vpp_app_team_id
		JOIN hosts h ON ua.host_id = h.id
	WHERE
		ua.activity_type = 'vpp_app_install'
		AND vaua.vpp_app_team_id IN (:version_ids)
		AND COALESCE(h.team_id, 0) = vat.global_or_team_id
	GROUP BY ua.host_id, vaua.vpp_app_team_id
),

-- select the latest successful, failed and unfinished install of each host and version
-- NOTE if you change this logic make sure to change vppAppHostStatusNamedQuery accordingly
latest_installs AS (
	SELECT
		host_id,
		vpp_app_team_id,
		installed_install_id AS installed_id,
		failed_install_id AS failed_id,
		unfinished_install_id AS unfinished_id
	FROM host_vpp_app_installs FORCE INDEX (idx_hvai_version_host)
	WHERE vpp_app_team_id IN (:version_ids)
),

-- select the installs of each host and version in the version's fleet, counting unfinished Android installs as pending because Android installs bypass upcoming activities
attempts AS (
	SELECT
		li.host_id,
		li.vpp_app_team_id,
		li.installed_id,
		li.failed_id,
		IF(vat.platform = 'android', li.unfinished_id, NULL) AS pending_id
	-- Start with the selected versions instead of probing state for every host.
	FROM latest_installs li
	STRAIGHT_JOIN hosts h ON h.id = li.host_id
	STRAIGHT_JOIN vpp_apps_teams vat ON vat.id = li.vpp_app_team_id
	WHERE COALESCE(h.team_id, 0) = vat.global_or_team_id

	UNION ALL

	-- deleting a version sets its installs' vpp_app_team_id to NULL, select them so they still supersede older installs of the remaining versions
	SELECT
		hvsi.host_id,
		NULL,
		MAX(hvsi.installed_install_id),
		MAX(hvsi.failed_install_id),
		NULL
	-- Restrict deleted-version buckets to the selected apps before reading state.
	FROM (SELECT DISTINCT adam_id, platform FROM vpp_apps_teams WHERE id IN (:version_ids)) app
	STRAIGHT_JOIN host_vpp_app_installs hvsi FORCE INDEX (idx_hvai_app_host) ON app.adam_id = hvsi.adam_id AND app.platform = hvsi.platform
	WHERE hvsi.vpp_app_team_id IS NULL
	GROUP BY hvsi.host_id
),

-- keep the version with the latest install of each status on each host
latest AS (
	SELECT
		host_id,
		vpp_app_team_id,
		status,
		install_id,
		ROW_NUMBER() OVER (
			PARTITION BY host_id, status
			ORDER BY install_id DESC
		) AS rn
	FROM (
		SELECT host_id, vpp_app_team_id, :software_status_installed AS status, installed_id AS install_id FROM attempts WHERE installed_id IS NOT NULL
		UNION ALL
		SELECT host_id, vpp_app_team_id, :software_status_failed, failed_id FROM attempts WHERE failed_id IS NOT NULL
		UNION ALL
		SELECT host_id, vpp_app_team_id, :software_status_pending, pending_id FROM attempts WHERE pending_id IS NOT NULL
		UNION ALL
		-- Use the upcoming activity id as the install id, it's only compared with other upcoming activities because Android installs bypass them and a title's versions are all on one platform
		SELECT host_id, vpp_app_team_id, :software_status_pending, id FROM upcoming
	) statuses
)

-- Drop failed installs that are older than the host's latest successful install
SELECT
	l.host_id,
	l.vpp_app_team_id,
	l.status
FROM latest l
LEFT JOIN latest i ON i.host_id = l.host_id AND i.status = :software_status_installed AND i.rn = 1
WHERE
	l.rn = 1
	AND l.vpp_app_team_id IS NOT NULL
	AND (l.status != :software_status_failed OR i.host_id IS NULL OR l.install_id > i.install_id)`

func (ds *Datastore) GetSummaryHostVPPAppInstalls(ctx context.Context, versions []*fleet.VPPAppStoreApp) (map[uint]*fleet.VPPAppStatusSummary,
	error,
) {
	summaries := make(map[uint]*fleet.VPPAppStatusSummary, len(versions))
	versionIDs := make([]uint, 0, len(versions))
	var storeVersionIDs []uint
	for _, version := range versions {
		summaries[version.VPPAppsTeamsID] = &fleet.VPPAppStatusSummary{}
		if version.Platform == fleet.WindowsPlatform {
			storeVersionIDs = append(storeVersionIDs, version.VPPAppsTeamsID)
			continue
		}
		versionIDs = append(versionIDs, version.VPPAppsTeamsID)
	}
	if len(storeVersionIDs) > 0 {
		// Microsoft Store installs count uninstalls with installs, as the host list filters' generic statuses do.
		query, args, err := sqlx.Named(fmt.Sprintf(`
SELECT
	vpp_app_team_id,
	COALESCE(SUM(status IN (:pending_install, :pending_uninstall)), 0) AS pending,
	COALESCE(SUM(status IN (:failed_install, :failed_uninstall)), 0) AS failed,
	COALESCE(SUM(status = :installed), 0) AS installed
FROM (%s) t
GROUP BY vpp_app_team_id`, storeAppVersionHostStatusesQuery), map[string]any{
			"version_ids":       storeVersionIDs,
			"pending_install":   fleet.SoftwareInstallPending,
			"pending_uninstall": fleet.SoftwareUninstallPending,
			"failed_install":    fleet.SoftwareInstallFailed,
			"failed_uninstall":  fleet.SoftwareUninstallFailed,
			"installed":         fleet.SoftwareInstalled,
		})
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "get summary host Microsoft Store installs: named query")
		}
		if query, args, err = sqlx.In(query, args...); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "get summary host Microsoft Store installs: in query")
		}
		var storeSummaries []struct {
			VPPAppTeamID uint `db:"vpp_app_team_id"`
			fleet.VPPAppStatusSummary
		}
		if err := sqlx.SelectContext(ctx, ds.reader(ctx), &storeSummaries, query, args...); err != nil {
			return nil, ctxerr.Wrap(ctx, err, "get summary host Microsoft Store install status")
		}
		for _, s := range storeSummaries {
			summaries[s.VPPAppTeamID] = &s.VPPAppStatusSummary
		}
	}
	if len(versionIDs) == 0 {
		return summaries, nil
	}

	stmt := fmt.Sprintf(`
SELECT
	vpp_app_team_id,
	COALESCE(SUM( IF(status = :software_status_pending, 1, 0)), 0) AS pending,
	COALESCE(SUM( IF(status = :software_status_failed, 1, 0)), 0) AS failed,
	COALESCE(SUM( IF(status = :software_status_installed, 1, 0)), 0) AS installed
FROM (%s) t
GROUP BY vpp_app_team_id`, vppAppVersionHostStatusesQuery)

	query, args, err := sqlx.Named(stmt, map[string]interface{}{
		"version_ids":               versionIDs,
		"software_status_pending":   fleet.SoftwareInstallPending,
		"software_status_failed":    fleet.SoftwareInstallFailed,
		"software_status_installed": fleet.SoftwareInstalled,
	})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get summary host vpp installs: named query")
	}
	query, args, err = sqlx.In(query, args...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get summary host vpp installs: in query")
	}

	var versionSummaries []struct {
		VPPAppTeamID uint `db:"vpp_app_team_id"`
		fleet.VPPAppStatusSummary
	}
	err = sqlx.SelectContext(ctx, ds.reader(ctx), &versionSummaries, query, args...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get summary host vpp install status")
	}
	for _, versionSummary := range versionSummaries {
		summaries[versionSummary.VPPAppTeamID] = &versionSummary.VPPAppStatusSummary
	}
	return summaries, nil
}

// hvsiAlias is the table alias to use as prefix for the
// host_vpp_software_installs column names, no prefix used if empty.
// ncrAlias is the table alias to use as prefix for the nano_command_results
// column names, no prefix used if empty.
// colAlias is the name to be assigned to the computed status column, pass
// empty to have the value only, no column alias set.
func vppAppHostStatusNamedQuery(hvsiAlias, ncrAlias, colAlias string) string {
	if hvsiAlias != "" {
		hvsiAlias += "."
	}
	if ncrAlias != "" {
		ncrAlias += "."
	}
	if colAlias != "" {
		colAlias = " AS " + colAlias
	}

	// NOTE: if you change this logic, make sure to also change
	// GetSummaryHostVPPAppInstalls accordingly.
	return fmt.Sprintf(`
	CASE
		WHEN %sverification_at IS NOT NULL THEN
			:software_status_installed
		WHEN %sverification_failed_at IS NOT NULL THEN
			:software_status_failed
		WHEN %sstatus = :mdm_status_error OR %sstatus = :mdm_status_format_error THEN
			:software_status_failed
		ELSE
			:software_status_pending
	END %s
	`, hvsiAlias, hvsiAlias, ncrAlias, ncrAlias, colAlias)
}

func (ds *Datastore) BatchInsertVPPApps(ctx context.Context, apps []*fleet.VPPApp) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		for _, app := range apps {
			titleID, err := ds.getOrInsertSoftwareTitleForVPPApp(ctx, tx, app)
			if err != nil {
				return err
			}

			app.TitleID = titleID

			if err := insertVPPApps(ctx, tx, []*fleet.VPPApp{app}); err != nil {
				return ctxerr.Wrap(ctx, err, "BatchInsertVPPApps insertVPPApps transaction")
			}
		}
		return nil
	})
}

func (ds *Datastore) getExistingLabels(ctx context.Context, vppAppTeamID uint) (*fleet.LabelIdentsWithScope, error) {
	existingLabels, err := ds.getVPPAppLabels(ctx, []uint{vppAppTeamID})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting existing labels")
	}

	var labels fleet.LabelIdentsWithScope
	var exclAny, inclAny, inclAll []fleet.SoftwareScopeLabel
	for _, l := range existingLabels[vppAppTeamID] {
		switch {
		case l.Exclude && !l.RequireAll:
			exclAny = append(exclAny, l)
		case !l.Exclude && l.RequireAll:
			inclAll = append(inclAll, l)
		case !l.Exclude && !l.RequireAll:
			inclAny = append(inclAny, l)
		default:
			ds.logger.WarnContext(ctx, "vpp app has an unsupported existing label scope", "vpp_apps_teams_id", vppAppTeamID, "invalid_label", fmt.Sprintf("%#v", l))
		}
	}

	var count int
	for _, set := range [][]fleet.SoftwareScopeLabel{exclAny, inclAny, inclAll} {
		if len(set) > 0 {
			count++
		}
	}
	if count > 1 {
		// there's a bug somewhere
		return nil, ctxerr.New(ctx, "found labels for more than one scope on a vpp app")
	}

	switch {
	case len(exclAny) > 0:
		labels.LabelScope = fleet.LabelScopeExcludeAny
		labels.ByName = make(map[string]fleet.LabelIdent, len(exclAny))
		for _, l := range exclAny {
			labels.ByName[l.LabelName] = fleet.LabelIdent{LabelName: l.LabelName, LabelID: l.LabelID}
		}
		return &labels, nil

	case len(inclAny) > 0:
		labels.LabelScope = fleet.LabelScopeIncludeAny
		labels.ByName = make(map[string]fleet.LabelIdent, len(inclAny))
		for _, l := range inclAny {
			labels.ByName[l.LabelName] = fleet.LabelIdent{LabelName: l.LabelName, LabelID: l.LabelID}
		}
		return &labels, nil

	case len(inclAll) > 0:
		labels.LabelScope = fleet.LabelScopeIncludeAll
		labels.ByName = make(map[string]fleet.LabelIdent, len(inclAll))
		for _, l := range inclAll {
			labels.ByName[l.LabelName] = fleet.LabelIdent{LabelName: l.LabelName, LabelID: l.LabelID}
		}
		return &labels, nil

	default:
		// Return an empty scope for no labels, the same value label validation returns for no labels
		return &labels, nil
	}
}

func (ds *Datastore) getVPPAppTeamCategoryIDs(ctx context.Context, vppAppTeamID uint) ([]uint, error) {
	stmt := `SELECT software_category_id FROM vpp_app_team_software_categories WHERE vpp_app_team_id = ?`
	var ids []uint
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &ids, stmt, vppAppTeamID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting existing software categories for vpp app team")
	}

	return ids, nil
}

func (ds *Datastore) SetTeamVPPApps(ctx context.Context, teamID *uint, incomingApps []fleet.VPPAppTeam, appStoreAppIDsToTitleIDs map[string]uint) (bool, error) {
	stmt := `
SELECT
	vat.adam_id, vat.platform, vat.self_service, vat.install_during_setup, vat.id, vat.created_at added_at, vat.name version_name,
	vat.update_schedule_enabled auto_update_enabled, vat.start_time auto_update_window_start, vat.end_time auto_update_window_end,
	stdn.display_name,
	isc.contents install_script, usc.contents uninstall_script, psc.contents post_install_script, vat.pre_install_query
FROM
	vpp_apps_teams vat
LEFT JOIN vpp_apps va
	ON va.adam_id = vat.adam_id AND va.platform = vat.platform
LEFT JOIN software_title_display_names stdn
	ON stdn.software_title_id = va.title_id AND stdn.team_id = vat.global_or_team_id
LEFT JOIN script_contents isc ON isc.id = vat.install_script_content_id AND vat.platform = 'windows'
LEFT JOIN script_contents usc ON usc.id = vat.uninstall_script_content_id AND vat.platform = 'windows'
LEFT JOIN script_contents psc ON psc.id = vat.post_install_script_content_id AND vat.platform = 'windows'
WHERE
	vat.global_or_team_id = ?
ORDER BY vat.id
`
	var existingVersions []fleet.VPPAppTeam
	err := sqlx.SelectContext(ctx, ds.reader(ctx), &existingVersions, stmt, ptr.ValOrZero(teamID))
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "SetTeamVPPApps getting list of existing app versions")
	}

	existingVersionsByID := make(map[uint]fleet.VPPAppTeam, len(existingVersions))
	for _, existingVersion := range existingVersions {
		existingVersionsByID[existingVersion.AppTeamID] = existingVersion
	}

	incomingVersions := make([]fleet.VPPAppTeam, 0, len(incomingApps))
	for _, incomingApp := range incomingApps {
		if incomingApp.VersionName == "" {
			incomingApp.VersionName = fleet.DefaultAppStoreAppVersionName
		}
		incomingVersions = append(incomingVersions, incomingApp)
	}

	// Get the existing IDs in the database for each incoming version

	versionNames := make([]string, 0, len(existingVersions)+len(incomingVersions))
	for _, existingVersion := range existingVersions {
		versionNames = append(versionNames, existingVersion.VersionName)
	}
	for _, incomingVersion := range incomingVersions {
		versionNames = append(versionNames, incomingVersion.VersionName)
	}

	// Compare the names in MySQL since its collation also ignores accents, so "tëst" updates the existing "Test" version
	equalNameGroups, err := ds.GetDuplicateStringGroupsUnderCollation(ctx, versionNames)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "SetTeamVPPApps comparing app version names")
	}

	// Match each incoming version to the existing version
	incomingIndexByVersionID := make(map[uint]int, len(incomingVersions))
	for _, group := range equalNameGroups {
		// Collect the existing version of each app in the group, names only match within one app
		existingVersionIDsByApp := make(map[fleet.VPPAppID]uint)
		for _, nameIndex := range group.Indices {
			if nameIndex < len(existingVersions) {
				existingVersionIDsByApp[existingVersions[nameIndex].VPPAppID] = existingVersions[nameIndex].AppTeamID
			}
		}

		// Give each incoming version in the group the id of the existing version of its app
		for _, nameIndex := range group.Indices {
			if nameIndex < len(existingVersions) {
				continue
			}

			incomingIndex := nameIndex - len(existingVersions)
			versionID, ok := existingVersionIDsByApp[incomingVersions[incomingIndex].VPPAppID]
			if !ok {
				continue
			}

			incomingVersions[incomingIndex].AppTeamID = versionID
			incomingIndexByVersionID[versionID] = incomingIndex
		}
	}

	// if we're batch-setting apps and replacing the ones installed during setup
	// in the same go, no need to validate that we don't delete one marked as
	// install during setup (since we're overwriting those). This is always
	// called from fleetctl gitops, so it should always be the case anyway.
	var replacingInstallDuringSetup bool
	if len(incomingApps) == 0 || incomingApps[0].InstallDuringSetup != nil {
		replacingInstallDuringSetup = true
	}

	var toAddApps []fleet.VPPAppTeam
	var toRemoveVersionIDs, toRemoveStoreVersionIDs []uint

	// Install only the first-added version of each app during setup, the first existing version in the list or else the first new version
	setupIncomingIndexByApp := make(map[fleet.VPPAppID]int)
	for _, existingVersion := range existingVersions {
		if incomingIndex, ok := incomingIndexByVersionID[existingVersion.AppTeamID]; ok {
			if _, ok := setupIncomingIndexByApp[existingVersion.VPPAppID]; !ok {
				setupIncomingIndexByApp[existingVersion.VPPAppID] = incomingIndex
			}
			continue
		}
		// if app is marked as install during setup, prevent deletion unless we're replacing those.
		if !replacingInstallDuringSetup && ptr.ValOrZero(existingVersion.InstallDuringSetup) {
			return false, errDeleteInstallerInstalledDuringSetup
		}
		toRemoveVersionIDs = append(toRemoveVersionIDs, existingVersion.AppTeamID)
		if existingVersion.Platform == fleet.WindowsPlatform {
			toRemoveStoreVersionIDs = append(toRemoveStoreVersionIDs, existingVersion.AppTeamID)
		}
	}

	appsWithChangedLabels := make(map[uint]map[uint]struct{})
	var setupExperienceChanged bool
	for i, incomingApp := range incomingVersions {
		if _, ok := setupIncomingIndexByApp[incomingApp.VPPAppID]; !ok {
			setupIncomingIndexByApp[incomingApp.VPPAppID] = i
		}
		if ptr.ValOrZero(incomingApp.InstallDuringSetup) && setupIncomingIndexByApp[incomingApp.VPPAppID] != i {
			incomingApp.InstallDuringSetup = new(false)
		}
		// upsert the app if anything changed
		existingApp, isExistingApp := existingVersionsByID[incomingApp.AppTeamID]

		changed, err := ds.hasAppStoreAppChanged(ctx, teamID, &incomingApp, existingApp, isExistingApp)
		if err != nil {
			return false, ctxerr.Wrap(ctx, err, "checking if app store app changed")
		}

		// Get the hosts that are NOT in label scope currently (before the update happens)
		if changed.Labels {
			hostsNotInScope, err := ds.GetExcludedHostIDMapForVPPApp(ctx, incomingApp.AppTeamID)
			if err != nil {
				return false, ctxerr.Wrap(ctx, err, "getting hosts not in scope for vpp app")
			}
			appsWithChangedLabels[incomingApp.AppTeamID] = hostsNotInScope
		}

		if changed.InstallDuringSetup {
			setupExperienceChanged = true
		}

		if changed.Any {
			toAddApps = append(toAddApps, incomingApp)
		}
	}

	teamName, err := ds.getTeamName(ctx, teamID)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "get team name for VPP app conflict error")
	}

	var affectedHostIDs []uint
	err = ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		for _, toAdd := range toAddApps {
			vppAppTeamID, err := insertVPPAppTeams(ctx, tx, toAdd, teamID, toAdd.VPPTokenID, nil)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "SetTeamVPPApps inserting vpp app into team")
			}

			// check if the vpp app conflicts with an existing software installer
			// already associated with the software title for the same platform
			// (macos) or any in-house app.
			err = ds.checkSoftwareConflictsForVPPApp(ctx, tx, teamID, teamName, toAdd.VPPAppID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "check for software conflicts")
			}

			if toAdd.ValidatedLabels != nil {
				if err := setOrUpdateSoftwareInstallerLabelsDB(ctx, tx, vppAppTeamID, *toAdd.ValidatedLabels, softwareTypeVPP); err != nil {
					return ctxerr.Wrap(ctx, err, "failed to update labels on vpp apps batch operation")
				}
			}

			if toAdd.CategoryIDs != nil {
				if err := setOrUpdateSoftwareInstallerCategoriesDB(ctx, tx, vppAppTeamID, toAdd.CategoryIDs, softwareTypeVPP); err != nil {
					return ctxerr.Wrap(ctx, err, "failed to update categories on vpp apps batch operation")
				}
			}

			if toAdd.DisplayName != nil {
				if err := updateSoftwareTitleDisplayName(ctx, tx, teamID, appStoreAppIDsToTitleIDs[toAdd.VPPAppID.String()], *toAdd.DisplayName); err != nil {
					return ctxerr.Wrap(ctx, err, "setting software title display name for vpp app")
				}
			}

			switch toAdd.Platform {
			case fleet.AndroidPlatform:
				if toAdd.Configuration != nil {
					if err := ds.updateAndroidAppConfigurationTx(ctx, tx, vppAppTeamID, toAdd.Configuration); err != nil {
						return ctxerr.Wrap(ctx, err, "setting configuration for android app")
					}
				}
			case fleet.IOSPlatform, fleet.IPadOSPlatform, fleet.TVOSPlatform:
				if len(toAdd.Configuration) > 0 {
					if err := ds.updateVPPAppConfigurationTx(ctx, tx, vppAppTeamID, toAdd.Configuration); err != nil {
						return ctxerr.Wrap(ctx, err, "setting configuration for vpp app")
					}
				} else {
					// Empty incoming = delete intent. Removing the configuration from
					// the YAML / API payload clears the stored config.
					_, err := tx.ExecContext(ctx, `UPDATE vpp_apps_teams SET configuration = NULL, configuration_updated_at = NOW(6) WHERE id = ? AND configuration IS NOT NULL`, vppAppTeamID)
					if err != nil {
						return ctxerr.Wrap(ctx, err, "clearing configuration for vpp app")
					}
					err = setAppConfigVariableAssociations(ctx, tx, vppAppTeamID, nil)
					if err != nil {
						return ctxerr.Wrap(ctx, err, "clearing configuration variable associations for vpp app")
					}
				}
			}

			if hostsNotInScope, ok := appsWithChangedLabels[toAdd.AppTeamID]; ok {
				hostsInScope, err := ds.GetIncludedHostIDMapForVPPAppTx(ctx, tx, toAdd.AppTeamID)
				if err != nil {
					return ctxerr.Wrap(ctx, err, "getting hosts in scope for vpp app")
				}

				var hostsToClear []uint
				for id := range hostsInScope {
					if _, ok := hostsNotInScope[id]; ok {
						// it was not in scope but now it is, so we should clear policy status
						hostsToClear = append(hostsToClear, id)
					}
				}

				// We clear the policy status here because otherwise the policy automation machinery
				// won't pick this up and the software won't install.
				if err := ds.ClearVPPAppAutoInstallPolicyStatusForHostsTx(ctx, tx, toAdd.AppTeamID, hostsToClear); err != nil {
					return ctxerr.Wrap(ctx, err, "failed to clear auto install policy status for host")
				}
			}

		}

		for _, toRemoveVersionID := range toRemoveVersionIDs {
			if err := removeVPPAppTeams(ctx, tx, toRemoveVersionID); err != nil {
				return ctxerr.Wrap(ctx, err, "SetTeamVPPApps removing vpp app version from team")
			}
		}

		// After the delete, so an install of a removed version can't be queued past the cancel.
		affectedHostIDs, err = cancelPendingStoreAppInstallsDB(ctx, tx, toRemoveStoreVersionIDs, nil)
		return err
	})
	if err != nil {
		return setupExperienceChanged, err
	}

	// The removal is committed, so log activation failures; the unblock cron retries those hosts.
	if _, err := ds.activateNextUpcomingActivityForBatchOfHosts(ctx, affectedHostIDs); err != nil {
		ds.logger.ErrorContext(ctx, "SetTeamVPPApps activate next activities", "err", err)
	}
	return setupExperienceChanged, nil
}

func (ds *Datastore) checkConflictingSoftwareInstallerForVPPApp(
	ctx context.Context, q sqlx.QueryerContext, teamID *uint, appID fleet.VPPAppID,
) (exists bool, title string, err error) {
	const stmt = `
SELECT
	st.name
FROM
	software_titles st
	INNER JOIN software_installers si ON si.title_id = st.id AND
		si.global_or_team_id = ?
	INNER JOIN vpp_apps va ON va.title_id = st.id
	INNER JOIN vpp_apps_teams vat ON vat.adam_id = va.adam_id AND
		vat.platform = va.platform AND vat.global_or_team_id = ?
WHERE
	va.adam_id = ? AND
	va.platform = ? AND
	si.platform = va.platform
`
	var globalOrTeamID uint
	if teamID != nil {
		globalOrTeamID = *teamID
	}

	err = sqlx.GetContext(ctx, q, &title, stmt, globalOrTeamID, globalOrTeamID, appID.AdamID, appID.Platform)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, "", nil
		}
		return false, "", ctxerr.Wrap(ctx, err, "checking for conflicting software installer for vpp app")
	}
	return true, title, nil
}

func (ds *Datastore) InsertVPPAppWithTeam(ctx context.Context, app *fleet.VPPApp, teamID *uint, existingVPPAppTeamID *uint) (*fleet.VPPApp, error) {
	var vppTokenID *uint
	// Google Play and Microsoft Store apps have no VPP token.
	if app.Platform != fleet.AndroidPlatform && app.Platform != fleet.WindowsPlatform {
		vppTokenID = app.VPPTokenID
		if vppTokenID == nil {
			vppToken, err := ds.GetVPPTokenByTeamID(ctx, teamID)
			if err != nil {
				return nil, ctxerr.Wrap(ctx, err, "InsertVPPAppWithTeam unable to get VPP Token ID")
			}
			vppTokenID = &vppToken.ID
		}
	}

	teamName, err := ds.getTeamName(ctx, teamID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get team for VPP app conflict error")
	}

	err = ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		titleID, err := ds.getOrInsertSoftwareTitleForVPPApp(ctx, tx, app)
		if err != nil {
			return err
		}

		app.TitleID = titleID

		if err := insertVPPApps(ctx, tx, []*fleet.VPPApp{app}); err != nil {
			return ctxerr.Wrap(ctx, err, "InsertVPPAppWithTeam insertVPPApps transaction")
		}

		vppAppTeamID, err := insertVPPAppTeams(ctx, tx, app.VPPAppTeam, teamID, vppTokenID, existingVPPAppTeamID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "InsertVPPAppWithTeam insertVPPAppTeams transaction")
		}

		err = ds.checkSoftwareConflictsForVPPApp(ctx, tx, teamID, teamName, app.VPPAppID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "check for software conflicts")
		}

		app.VPPAppTeam.AppTeamID = vppAppTeamID

		if app.ValidatedLabels != nil {
			if err := setOrUpdateSoftwareInstallerLabelsDB(ctx, tx, vppAppTeamID, *app.ValidatedLabels, softwareTypeVPP); err != nil {
				return ctxerr.Wrap(ctx, err, "InsertVPPAppWithTeam setOrUpdateSoftwareInstallerLabelsDB transaction")
			}
		}

		if app.CategoryIDs != nil {
			if err := setOrUpdateSoftwareInstallerCategoriesDB(ctx, tx, vppAppTeamID, app.CategoryIDs, softwareTypeVPP); err != nil {
				return ctxerr.Wrap(ctx, err, "InsertVPPAppWithTeam setOrUpdateSoftwareInstallerCategoriesDB transaction")
			}
		}

		if app.VPPAppTeam.AddAutoInstallPolicy {
			generatedPolicyData, err := automatic_policy.Generate(automatic_policy.MacInstallerMetadata{
				Title:            app.Name,
				BundleIdentifier: app.BundleIdentifier,
			})
			if err != nil {
				return ctxerr.Wrap(ctx, err, "generate automatic policy query data")
			}

			policy, err := ds.createAutomaticPolicy(ctx, tx, *generatedPolicyData, teamID, nil, ptr.Uint(vppAppTeamID))
			if err != nil {
				return ctxerr.Wrap(ctx, err, "create automatic policy")
			}

			app.VPPAppTeam.AddedAutomaticInstallPolicy = policy
		}

		if app.DisplayName != nil {
			if err := updateSoftwareTitleDisplayName(ctx, tx, teamID, titleID, *app.DisplayName); err != nil {
				return ctxerr.Wrap(ctx, err, "setting software title display name for vpp app")
			}
		}

		if app.Configuration != nil {
			switch app.Platform {
			case fleet.AndroidPlatform:
				if err := ds.updateAndroidAppConfigurationTx(ctx, tx, vppAppTeamID, app.Configuration); err != nil {
					return ctxerr.Wrap(ctx, err, "setting configuration for android app")
				}
			case fleet.IOSPlatform, fleet.IPadOSPlatform, fleet.TVOSPlatform:
				// Empty bytes signals a clear (PATCH `"configuration": null`). Non-empty
				// bytes upsert. Mirrors the batch path above so single-app and batch
				// flows behave the same way.
				if len(app.Configuration) > 0 {
					if err := ds.updateVPPAppConfigurationTx(ctx, tx, vppAppTeamID, app.Configuration); err != nil {
						return ctxerr.Wrap(ctx, err, "setting configuration for vpp app")
					}
				} else {
					if _, err := tx.ExecContext(ctx, `UPDATE vpp_apps_teams SET configuration = NULL, configuration_updated_at = NOW(6) WHERE id = ? AND configuration IS NOT NULL`, vppAppTeamID); err != nil {
						return ctxerr.Wrap(ctx, err, "clearing configuration for vpp app")
					}
					err = setAppConfigVariableAssociations(ctx, tx, vppAppTeamID, nil)
					if err != nil {
						return ctxerr.Wrap(ctx, err, "clearing configuration variable associations for vpp app")
					}
				}
			}
		}

		return nil
	})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "InsertVPPAppWithTeam")
	}

	return app, nil
}

func (ds *Datastore) GetVPPApps(ctx context.Context, teamID *uint) ([]fleet.VPPAppResponse, error) {
	tmID := ptr.ValOrZero(teamID)
	var results []fleet.VPPAppResponse

	// intentionally using writer as this is called right after batch-setting VPP apps
	if err := sqlx.SelectContext(ctx, ds.writer(ctx), &results, `
		SELECT vat.id AS app_team_id, vat.team_id, va.title_id, vat.adam_id AS app_store_id, vat.platform,
			COALESCE(icons.filename, '') AS icon_filename, COALESCE(icons.storage_id, '') AS icon_hash_sha256
		FROM vpp_apps_teams vat
		JOIN vpp_apps va ON va.adam_id = vat.adam_id AND va.platform = vat.platform
		LEFT JOIN software_title_icons icons ON va.title_id = icons.software_title_id AND vat.global_or_team_id = icons.team_id
		WHERE global_or_team_id = ?`, tmID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get VPP apps")
	}

	return results, nil
}

func (ds *Datastore) GetAssignedVPPApps(ctx context.Context, teamID *uint) (map[fleet.VPPAppID]fleet.VPPAppTeam, error) {
	stmt := `
SELECT
	adam_id, platform, self_service, install_during_setup, id, created_at added_at, name version_name, vpp_token_id
FROM
	vpp_apps_teams vat
WHERE
	vat.global_or_team_id = ?
ORDER BY vat.id DESC
	`
	var tmID uint
	if teamID != nil {
		tmID = *teamID
	}

	var results []fleet.VPPAppTeam
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &results, stmt, tmID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get assigned VPP apps")
	}

	// Read rows newest first so the first-added version of each app is written to the map last
	appSet := make(map[fleet.VPPAppID]fleet.VPPAppTeam)
	for _, r := range results {
		appSet[r.VPPAppID] = r
	}

	return appSet, nil
}

func (ds *Datastore) InsertVPPApps(ctx context.Context, apps []*fleet.VPPApp) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		return insertVPPApps(ctx, tx, apps)
	})
}

func insertVPPApps(ctx context.Context, tx sqlx.ExtContext, apps []*fleet.VPPApp) error {
	// country_code is intentionally only set on INSERT and not updated on
	// duplicate key. The first add of a (adam_id, platform) row "anchors"
	// the app to that storefront; subsequent inserts (from other teams) must
	// not overwrite it. Re-anchoring happens via UpdateVPPAppCountryCode.
	stmt := `
INSERT INTO vpp_apps
	(adam_id, bundle_identifier, icon_url, name, latest_version, title_id, platform, country_code)
VALUES
%s
ON DUPLICATE KEY UPDATE
	updated_at = CURRENT_TIMESTAMP,
	latest_version = VALUES(latest_version),
	icon_url = VALUES(icon_url),
	name = VALUES(name),
	title_id = VALUES(title_id)
	`
	var args []any
	var insertVals strings.Builder

	for _, a := range apps {
		insertVals.WriteString(`(?, ?, ?, ?, ?, ?, ?, ?),`)
		var countryCode any
		if a.CountryCode != "" {
			countryCode = a.CountryCode
		}
		args = append(args, a.AdamID, a.BundleIdentifier, a.IconURL, a.Name, a.LatestVersion, a.TitleID, a.Platform, countryCode)
	}

	stmt = fmt.Sprintf(stmt, strings.TrimSuffix(insertVals.String(), ","))

	_, err := tx.ExecContext(ctx, stmt, args...)

	return ctxerr.Wrap(ctx, err, "insert VPP apps")
}

func insertVPPAppTeams(ctx context.Context, tx sqlx.ExtContext, appID fleet.VPPAppTeam, teamID *uint, vppTokenID *uint, existingVPPAppTeamID *uint) (uint, error) {
	// Pass the existing id to update that version on the primary key so its name can change, a NULL id inserts a new version or updates the one with the same name
	stmt := `
INSERT INTO vpp_apps_teams
	(id, adam_id, global_or_team_id, team_id, platform, self_service, vpp_token_id, install_during_setup, name, update_schedule_enabled, start_time, end_time,
	install_script_content_id, uninstall_script_content_id, post_install_script_content_id, pre_install_query)
VALUES
	(?, ?, ?, ?, ?, ?, ?, COALESCE(?, false), ?, COALESCE(?, false), ?, ?, ?, ?, ?, NULLIF(?, ''))
ON DUPLICATE KEY UPDATE
	self_service = VALUES(self_service),
	install_during_setup = COALESCE(?, install_during_setup),
	name = VALUES(name),
	update_schedule_enabled = COALESCE(?, update_schedule_enabled),
	start_time = IF(? = '', start_time, ?),
	end_time = IF(? = '', end_time, ?),
	install_script_content_id = VALUES(install_script_content_id),
	uninstall_script_content_id = VALUES(uninstall_script_content_id),
	post_install_script_content_id = VALUES(post_install_script_content_id),
	pre_install_query = VALUES(pre_install_query)
`

	// An empty script is stored as no script, like a package's post-install script
	scriptContentIDs := make([]*int64, 3)
	for i, script := range []*string{appID.InstallScript, appID.UninstallScript, appID.PostInstallScript} {
		if ptr.ValOrZero(script) == "" {
			continue
		}
		res, err := insertScriptContents(ctx, tx, *script)
		if err != nil {
			return 0, ctxerr.Wrap(ctx, err, "inserting app store app script contents")
		}
		id, err := res.LastInsertId()
		if err != nil {
			return 0, ctxerr.Wrap(ctx, err, "getting app store app script contents id")
		}
		scriptContentIDs[i] = &id
	}

	var globalOrTmID uint
	if teamID != nil {
		globalOrTmID = *teamID

		if *teamID == 0 {
			teamID = nil
		}
	}

	versionName := appID.VersionName
	if versionName == "" {
		versionName = fleet.DefaultAppStoreAppVersionName
	}

	// Write the maintenance window only when automatic updates are turned on, the update skips empty times
	var startTime, endTime string
	if ptr.ValOrZero(appID.AutoUpdateEnabled) {
		startTime = ptr.ValOrZero(appID.AutoUpdateStartTime)
		endTime = ptr.ValOrZero(appID.AutoUpdateEndTime)
	}

	res, err := tx.ExecContext(ctx, stmt,
		existingVPPAppTeamID, appID.AdamID, globalOrTmID, teamID, appID.Platform, appID.SelfService, vppTokenID, appID.InstallDuringSetup, versionName,
		appID.AutoUpdateEnabled, startTime, endTime,
		scriptContentIDs[0], scriptContentIDs[1], scriptContentIDs[2], appID.PreInstallQuery,
		appID.InstallDuringSetup, appID.AutoUpdateEnabled, startTime, startTime, endTime, endTime)
	if err != nil {
		if IsDuplicate(err) && existingVPPAppTeamID != nil {
			// Return the rename conflict from the unique key on the name, it compares names the same way the column collation does.
			// FE routes this to the Name field by matching the "a version named" substring (routeVersionNameError in frontend/pages/SoftwarePage/helpers.tsx); keep the phrase if you reword.
			return 0, ctxerr.Wrap(ctx, fleet.ConflictError{
				Message: fmt.Sprintf("Couldn't edit. A version named %q already exists for this app in this fleet.", versionName),
			}, "renaming app store app version")
		}
		if IsDuplicate(err) {
			err = &existsError{
				Identifier:   fmt.Sprintf("%s %s self_service: %v", appID.AdamID, appID.Platform, appID.SelfService),
				TeamID:       teamID,
				ResourceType: "VPPAppID",
			}
		}
		return 0, ctxerr.Wrap(ctx, err, "inserting app store app")
	}

	if existingVPPAppTeamID != nil {
		return *existingVPPAppTeamID, nil
	}

	var id int64
	if insertOnDuplicateDidInsertOrUpdate(res) {
		id, _ = res.LastInsertId()
	} else {
		stmt := `SELECT id FROM vpp_apps_teams WHERE adam_id = ? AND platform = ? AND global_or_team_id = ? AND name = ?`
		err = sqlx.GetContext(ctx, tx, &id, stmt, appID.AdamID, appID.Platform, globalOrTmID, versionName)
		if err != nil {
			return 0, ctxerr.Wrap(ctx, err, "vpp app teams id")
		}
	}

	vatID := uint(id) //nolint:gosec // dismiss G115
	return vatID, ctxerr.Wrap(ctx, err, "writing vpp app team mapping to db")
}

func removeVPPAppTeams(ctx context.Context, tx sqlx.ExtContext, vppAppTeamID uint) error {
	_, err := tx.ExecContext(ctx, `UPDATE policies SET vpp_apps_teams_id = NULL WHERE vpp_apps_teams_id = ?`, vppAppTeamID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "unsetting vpp app policy associations from team")
	}

	_, err = tx.ExecContext(ctx, `DELETE FROM vpp_apps_teams WHERE id = ?`, vppAppTeamID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "deleting vpp app from team")
	}

	return nil
}

func (ds *Datastore) getOrInsertSoftwareTitleForVPPApp(ctx context.Context, tx sqlx.ExtContext, app *fleet.VPPApp) (uint, error) {
	// NOTE: it was decided to populate "apps" as the source for VPP apps for now, TBD
	// if this needs to change to better map to how software titles are reported
	// back by osquery. Since it may change, we're using a variable for the source.
	var source string
	switch app.Platform {
	case fleet.IOSPlatform, fleet.IPadOSPlatform, fleet.TVOSPlatform:
		source = fleet.AppleSoftwareSourceForPlatform(string(app.Platform))
	case fleet.AndroidPlatform:
		source = "android_apps"
	case fleet.WindowsPlatform:
		source = "programs"
	default:
		source = "apps"
	}

	selectStmt := `SELECT id FROM software_titles WHERE name = ? AND source = ? AND extension_for = ''`
	selectArgs := []any{app.Name, source}
	insertStmt := `INSERT INTO software_titles (name, source, extension_for) VALUES (?, ?, '')`
	insertArgs := []any{app.Name, source}

	if app.BundleIdentifier != "" {
		// match by bundle identifier first, or standard matching if we
		// don't have a bundle identifier match
		insertStmt = `INSERT INTO software_titles (name, source, bundle_identifier, extension_for) VALUES (?, ?, ?, '')`
		insertArgs = append(insertArgs, app.BundleIdentifier)
		switch source {
		case "ios_apps", "ipados_apps", "tvos_apps":
			selectStmt = `
				    SELECT id
				    FROM software_titles
				    WHERE (bundle_identifier = ? AND source = ?) OR (name = ? AND source = ? AND extension_for = '')
				    ORDER BY bundle_identifier = ? DESC
				    LIMIT 1`
			selectArgs = []any{app.BundleIdentifier, source, app.Name, source, app.BundleIdentifier}
		case "android_apps":
			selectStmt = `
				   SELECT id
				   FROM software_titles
				   WHERE application_id = ? AND additional_identifier IS NULL AND source = 'android_apps'`
			selectArgs = []any{app.BundleIdentifier}
			insertStmt = `INSERT INTO software_titles (name, source, application_id, extension_for) VALUES (?, ?, ?, '')`
		case "programs":
			// The package family name is the title key. bundle_identifier stays NULL, since it would win unique_identifier.
			selectStmt = `SELECT id FROM software_titles WHERE unique_identifier = ? AND source = 'programs' AND extension_for = ''`
			selectArgs = []any{app.BundleIdentifier}
			insertStmt = `INSERT INTO software_titles (name, source, application_id, extension_for) VALUES (?, ?, ?, '')`

			// With no title on the key yet, adopt the name-keyed title a package or inventory created, so both share one title
			var keyed bool
			if err := sqlx.GetContext(ctx, tx, &keyed,
				`SELECT EXISTS (SELECT 1 FROM software_titles WHERE unique_identifier = ? AND source = 'programs' AND extension_for = '')`,
				app.BundleIdentifier); err != nil {
				return 0, ctxerr.Wrap(ctx, err, "check microsoft store app title")
			}
			if !keyed {
				if _, err := tx.ExecContext(ctx, `
					UPDATE software_titles SET application_id = ?
					WHERE unique_identifier = ? AND source = 'programs' AND extension_for = ''
						AND bundle_identifier IS NULL AND application_id IS NULL AND COALESCE(upgrade_code, '') = ''`,
					app.BundleIdentifier, app.Name); err != nil {
					return 0, ctxerr.Wrap(ctx, err, "adopt software title for microsoft store app")
				}
			}
		default:
			selectStmt = `
				    SELECT id
				    FROM software_titles
				    WHERE bundle_identifier = ? AND additional_identifier = 0`
			selectArgs = []any{app.BundleIdentifier}
		}
	}

	titleID, err := ds.optimisticGetOrInsertWithWriter(ctx,
		tx,
		&parameterizedStmt{
			Statement: selectStmt,
			Args:      selectArgs,
		},
		&parameterizedStmt{
			Statement: insertStmt,
			Args:      insertArgs,
		},
	)
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "optimistic get or insert app store app")
	}

	if source == "programs" && app.BundleIdentifier != "" {
		// Inventory may have created the keyed title under osquery's name. Ingestion never renames a matched title, so the
		// Store name sticks. A title without application_id is keyed by its name, which renaming would change.
		if _, err := tx.ExecContext(ctx, `UPDATE software_titles SET name = ? WHERE id = ? AND application_id IS NOT NULL`,
			app.Name, titleID); err != nil {
			return 0, ctxerr.Wrap(ctx, err, "set microsoft store app title name")
		}
	}

	return titleID, nil
}

func (ds *Datastore) DeleteVPPAppFromTeam(ctx context.Context, teamID *uint, appID fleet.VPPAppID, vppAppTeamID *uint) error {
	var globalOrTeamID uint
	if teamID != nil {
		globalOrTeamID = *teamID
	}

	versionFilter := ""
	args := []any{globalOrTeamID, appID.AdamID, appID.Platform}
	if vppAppTeamID != nil {
		versionFilter = " AND vat.id = ?"
		args = append(args, *vppAppTeamID)
	}

	// allow delete only if install_during_setup is false
	stmt := `DELETE vat FROM vpp_apps_teams vat WHERE vat.global_or_team_id = ? AND vat.adam_id = ? AND vat.platform = ?` + versionFilter + ` AND vat.install_during_setup = 0`

	var affectedHostIDs []uint
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		affectedHostIDs = nil
		if appID.Platform == fleet.WindowsPlatform {
			// No FK clears Microsoft Store queue rows, so cancel them first. The lock keeps a new install of these
			// versions from being queued before the delete commits.
			var storeVersionIDs []uint
			if err := sqlx.SelectContext(ctx, tx, &storeVersionIDs, `SELECT vat.id FROM vpp_apps_teams vat
				WHERE vat.global_or_team_id = ? AND vat.adam_id = ? AND vat.platform = ?`+versionFilter+` AND vat.install_during_setup = 0
				FOR UPDATE`, args...); err != nil {
				return ctxerr.Wrap(ctx, err, "lock Microsoft Store app versions to delete")
			}
			var err error
			if affectedHostIDs, err = cancelPendingStoreAppInstallsDB(ctx, tx, storeVersionIDs, nil); err != nil {
				return err
			}
		}

		res, err := tx.ExecContext(ctx, stmt, args...)
		if err != nil {
			if isMySQLForeignKey(err) {
				// Check if the app is referenced by a policy automation.
				var count int
				if err := sqlx.GetContext(ctx, tx, &count, `SELECT COUNT(*) FROM policies p JOIN vpp_apps_teams vat
					ON vat.id = p.vpp_apps_teams_id AND vat.global_or_team_id = ?
				    AND vat.adam_id = ? AND vat.platform = ?`+versionFilter, args...); err != nil {
					return ctxerr.Wrapf(ctx, err, "getting reference from policies")
				}
				if count > 0 {
					return errDeleteInstallerWithAssociatedInstallPolicy
				}

			}
			return ctxerr.Wrap(ctx, err, "delete VPP app from team")
		}

		rows, _ := res.RowsAffected()
		if rows == 0 {
			// could be that the VPP app does not exist, or it is installed during
			// setup, do additional check.
			var installDuringSetup bool
			if err := sqlx.GetContext(ctx, tx, &installDuringSetup,
				`SELECT vat.install_during_setup FROM vpp_apps_teams vat WHERE vat.global_or_team_id = ? AND vat.adam_id = ? AND vat.platform = ?`+versionFilter+` ORDER BY vat.id LIMIT 1`, args...); err != nil && !errors.Is(err, sql.ErrNoRows) {
				return ctxerr.Wrap(ctx, err, "check if vpp app is installed during setup")
			}
			if installDuringSetup {
				return errDeleteInstallerInstalledDuringSetup
			}
			return notFound("VPPApp").WithMessage(fmt.Sprintf("adam id %s platform %s for fleet id %d", appID.AdamID, appID.Platform,
				globalOrTeamID))
		}

		// Delete the display name only after the last version of the app is gone, it is set per title
		_, err = tx.ExecContext(ctx, `DELETE FROM software_title_display_names 	WHERE team_id = ? AND
		software_title_id IN (SELECT title_id FROM vpp_apps WHERE adam_id = ? AND platform = ?) AND
		NOT EXISTS (SELECT 1 FROM vpp_apps_teams WHERE global_or_team_id = ? AND adam_id = ? AND platform = ?)`,
			globalOrTeamID, appID.AdamID, appID.Platform, globalOrTeamID, appID.AdamID, appID.Platform)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "delete software title display name")
		}
		return nil
	})
	if err != nil {
		return err
	}

	// The delete is committed, so log activation failures; the unblock cron retries those hosts.
	if _, err := ds.activateNextUpcomingActivityForBatchOfHosts(ctx, affectedHostIDs); err != nil {
		ds.logger.ErrorContext(ctx, "DeleteVPPAppFromTeam activate next activities", "err", err)
	}
	return nil
}

func (ds *Datastore) GetTitleInfoFromVPPAppsTeamsID(ctx context.Context, vppAppsTeamsID uint) (*fleet.PolicySoftwareTitle, error) {
	stmt := `
	SELECT
		va.name AS name,
		va.title_id AS title_id,
		COALESCE(stdn.display_name, '') AS display_name
	FROM vpp_apps va
    JOIN vpp_apps_teams vat ON vat.adam_id = va.adam_id AND vat.platform = va.platform AND vat.id = ?
    LEFT JOIN software_title_display_names stdn ON stdn.software_title_id = va.title_id AND stdn.team_id = vat.global_or_team_id`

	var info fleet.PolicySoftwareTitle
	err := sqlx.GetContext(ctx, ds.reader(ctx), &info, stmt, vppAppsTeamsID)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("VPPApp"), "get VPP title info from VPP apps teams ID")
		}
		return nil, ctxerr.Wrap(ctx, err, "get VPP title info from VPP apps teams ID")
	}

	return &info, nil
}

func (ds *Datastore) GetVPPAppMetadataByAdamIDPlatformTeamID(ctx context.Context, adamID string, platform fleet.InstallableDevicePlatform, teamID *uint) (*fleet.VPPApp, error) {
	stmt := `
	SELECT va.adam_id,
	 va.bundle_identifier,
	 va.icon_url,
	 va.name,
	 va.platform,
	 vat.self_service,
	 va.title_id,
	 va.platform,
	 va.created_at,
	 vat.created_at added_at,
	 va.updated_at,
	 vat.id,
	 vat.vpp_token_id
	FROM vpp_apps va
	JOIN vpp_apps_teams vat ON va.adam_id = vat.adam_id AND va.platform = vat.platform AND vat.global_or_team_id = ?
	WHERE va.adam_id = ? AND va.platform = ?
	ORDER BY vat.id
	LIMIT 1
  `

	// when team id is not nil, we need to filter by the global or team id given.
	var tmID uint
	if teamID != nil {
		tmID = *teamID
	}

	var dest fleet.VPPApp
	err := sqlx.GetContext(ctx, ds.reader(ctx), &dest, stmt, tmID, adamID, platform)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("VPPApp"), "get VPP app metadata by team")
		}
		return nil, ctxerr.Wrap(ctx, err, "get VPP app metadata by team")
	}

	return &dest, nil
}

func (ds *Datastore) GetVPPAppByTeamAndTitleID(ctx context.Context, teamID *uint, titleID uint, vppAppTeamID uint) (*fleet.VPPApp, error) {
	stmt := `
SELECT
  vat.id,
  va.adam_id,
  va.bundle_identifier,
  va.icon_url,
  va.name,
  va.title_id,
  va.platform,
  va.created_at,
  va.updated_at,
  vat.self_service,
  vat.vpp_token_id,
  vat.name version_name,
  vat.created_at added_at
FROM vpp_apps va
JOIN vpp_apps_teams vat ON va.adam_id = vat.adam_id AND va.platform = vat.platform
WHERE vat.global_or_team_id = ? AND va.title_id = ? AND vat.id = ?
  `

	var tmID uint
	if teamID != nil {
		tmID = *teamID
	}

	var dest fleet.VPPApp
	err := sqlx.GetContext(ctx, ds.reader(ctx), &dest, stmt, tmID, titleID, vppAppTeamID)
	if err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("VPPApp"), "get VPP app")
		}
		return nil, ctxerr.Wrap(ctx, err, "get VPP app")
	}

	return &dest, nil
}

func (ds *Datastore) InsertHostVPPSoftwareInstall(ctx context.Context, hostID uint, appID fleet.VPPAppID,
	commandUUID, associatedEventID string, opts fleet.HostSoftwareInstallOptions,
) error {
	const (
		insertUAStmt = `
INSERT INTO upcoming_activities
	(host_id, priority, user_id, fleet_initiated, activity_type, execution_id, payload)
VALUES
	(?, ?, ?, ?, 'vpp_app_install', ?,
		JSON_OBJECT(
			'self_service', ?,
			'from_auto_update', ?,
			'from_configuration_resend', ?,
			'associated_event_id', ?,
			'user', (SELECT JSON_OBJECT('name', name, 'email', email, 'gravatar_url', gravatar_url) FROM users WHERE id = ?)
		)
	)`

		insertVAUAStmt = `
INSERT INTO vpp_app_upcoming_activities
	(upcoming_activity_id, adam_id, platform, policy_id, vpp_app_team_id, vpp_token_id)
VALUES
	(?, ?, ?, ?, ?, ?)`

		hostExistsStmt = `SELECT 1 FROM hosts WHERE id = ?`
	)

	// we need to explicitly do this check here because we can't set a FK constraint on the schema
	var hostExists bool
	err := sqlx.GetContext(ctx, ds.reader(ctx), &hostExists, hostExistsStmt, hostID)
	if err != nil {
		if err == sql.ErrNoRows {
			return notFound("Host").WithID(hostID)
		}

		return ctxerr.Wrap(ctx, err, "checking if host exists")
	}

	var userID *uint
	if ctxUser := authz.UserFromContext(ctx); ctxUser != nil && opts.PolicyID == nil {
		userID = &ctxUser.ID
	}

	err = ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		res, err := tx.ExecContext(ctx, insertUAStmt,
			hostID,
			opts.Priority(),
			userID,
			opts.IsFleetInitiated(),
			commandUUID,
			opts.SelfService,
			opts.ForScheduledUpdates,
			opts.ForConfigurationResend,
			associatedEventID,
			userID,
		)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "insert vpp install request")
		}

		activityID, _ := res.LastInsertId()
		_, err = tx.ExecContext(ctx, insertVAUAStmt,
			activityID,
			appID.AdamID,
			appID.Platform,
			opts.PolicyID,
			ptr.UintOrNilIfZero(opts.VPPAppTeamID),
			ptr.UintOrNilIfZero(opts.VPPTokenID),
		)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "insert vpp install request join table")
		}

		// deferred activations are picked up by the fleet-initiated release
		// cron within its per-minute budget
		if !opts.DeferActivation {
			if _, err := ds.activateNextUpcomingActivity(ctx, tx, hostID, ""); err != nil {
				return ctxerr.Wrap(ctx, err, "activate next activity")
			}
		}
		return nil
	})
	return err
}

func (ds *Datastore) MapAdamIDsPendingInstall(ctx context.Context, hostID uint) (map[string]struct{}, error) {
	var adamIds []string
	// this is Apple-only VPP installs, which is fine currently as Android does not support
	// policy-based automatic installs (the context in which this is called).
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &adamIds, `SELECT hvsi.adam_id
			FROM host_vpp_software_installs hvsi
			JOIN nano_view_queue nvq ON nvq.command_uuid = hvsi.command_uuid AND nvq.status IS NULL
			WHERE hvsi.host_id = ? AND hvsi.canceled = 0`, hostID); err != nil && err != sql.ErrNoRows {
		return nil, ctxerr.Wrap(ctx, err, "list pending VPP installs")
	}
	adamMap := map[string]struct{}{}
	for _, id := range adamIds {
		adamMap[id] = struct{}{}
	}

	return adamMap, nil
}

func (ds *Datastore) MapAdamIDsPendingInstallVerification(ctx context.Context, hostID uint) (adamIDs map[string]struct{}, err error) {
	var adamIDsList []string
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &adamIDsList, `SELECT hvsi.adam_id
		FROM host_vpp_software_installs hvsi
		JOIN nano_view_queue nvq ON nvq.command_uuid = hvsi.command_uuid
		WHERE hvsi.host_id = ?
			AND hvsi.canceled = 0
			AND (
				nvq.status IS NULL -- install command not acknowledged yet
				OR
				(
					-- install command acknowledged but still waiting for verification
					-- completed/failed installation.
					nvq.status = 'Acknowledged'
					AND hvsi.verification_at IS NULL
					AND hvsi.verification_failed_at IS NULL
				)
			)`, hostID); err != nil && err != sql.ErrNoRows {
		return nil, ctxerr.Wrap(ctx, err, "list host pending VPP install verifications")
	}
	adamIDs = make(map[string]struct{})
	for _, id := range adamIDsList {
		adamIDs[id] = struct{}{}
	}
	return adamIDs, nil
}

func (ds *Datastore) MapAdamIDsRecentInstalls(ctx context.Context, hostID uint, seconds int) (adamIDs map[string]struct{}, err error) {
	var adamIDsList []string
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &adamIDsList,
		`SELECT DISTINCT(adam_id) FROM host_vpp_software_installs
		WHERE host_id = ? AND canceled = 0 AND created_at >= NOW() - INTERVAL ? SECOND`,
		hostID, seconds); err != nil && err != sql.ErrNoRows {
		return nil, ctxerr.Wrap(ctx, err, "list host recent VPP install attempts")
	}
	adamIDs = make(map[string]struct{})
	for _, id := range adamIDsList {
		adamIDs[id] = struct{}{}
	}
	return adamIDs, nil
}

func (ds *Datastore) MapAdamIDsRecentlyVerifiedInstalls(ctx context.Context, hostID uint, seconds int) (adamIDs map[string]struct{}, err error) {
	var adamIDsList []string
	// The window is keyed on verification_at (when the install became successful and
	// triggered the host refetch), not created_at, so a long-running install verified
	// recently still counts and the cooldown isn't bypassed. removed=1 rows are software
	// no longer on the host, which should be reinstalled rather than throttled.
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &adamIDsList,
		`SELECT DISTINCT(adam_id) FROM host_vpp_software_installs
		WHERE host_id = ? AND canceled = 0 AND removed = 0
			AND verification_at >= NOW() - INTERVAL ? SECOND`,
		hostID, seconds); err != nil && err != sql.ErrNoRows {
		return nil, ctxerr.Wrap(ctx, err, "list host recently verified VPP installs")
	}
	adamIDs = make(map[string]struct{}, len(adamIDsList))
	for _, id := range adamIDsList {
		adamIDs[id] = struct{}{}
	}
	return adamIDs, nil
}

func (ds *Datastore) MapAdamIDsQueuedInstalls(ctx context.Context, hostID uint) (adamIDs map[string]struct{}, err error) {
	var adamIDsList []string
	// Reads the queue rather than host_vpp_software_installs, whose rows are created at activation,
	// so an install waiting behind a stalled head has no row there. Cancellation deletes the
	// upcoming_activities row, so there is no canceled column to filter on.
	//
	// Reads the primary because the row it must see may have been written seconds earlier on this
	// same path. That narrows the window rather than closing it, since callers check and insert outside a
	// single transaction, and nothing constrains (host_id, adam_id), so two concurrent check-ins for
	// one host can still each queue an install.
	//
	// A queued row also keeps reporting here until something drains it. Deleting an APNs certificate
	// leaves unactivated rows behind, since that cleanup joins host_vpp_software_installs and they
	// have no row there, and they suppress this app until the queue advances past them.
	// Keyed on adam_id alone, deliberately, even though an app row is (adam_id, platform).
	// InstallApplication identifies the app by iTunesStoreID and nothing else, so two queued rows
	// sharing an adam_id send the device two identical commands however their platforms differ.
	// Matching on platform as well would let that pair through.
	if err := sqlx.SelectContext(ctx, ds.reader(ctxdb.RequirePrimary(ctx, true)), &adamIDsList,
		`SELECT DISTINCT vaua.adam_id
		FROM upcoming_activities ua
		JOIN vpp_app_upcoming_activities vaua ON vaua.upcoming_activity_id = ua.id
		WHERE ua.host_id = ? AND ua.activity_type = 'vpp_app_install'`,
		hostID); err != nil && err != sql.ErrNoRows {
		return nil, ctxerr.Wrap(ctx, err, "list host queued VPP installs")
	}
	adamIDs = make(map[string]struct{}, len(adamIDsList))
	for _, id := range adamIDsList {
		adamIDs[id] = struct{}{}
	}
	return adamIDs, nil
}

func (ds *Datastore) GetPastActivityDataForAndroidVPPAppInstall(ctx context.Context, cmdUUID string, status fleet.SoftwareInstallerStatus) (*fleet.User, *fleet.ActivityInstalledAppStoreApp, error) {
	// See GetPastActivityDataForVPPAppInstall — same write-time-freeze rationale.
	ctx = ctxdb.RequirePrimary(ctx, true)
	return ds.getPastActivityDataForAndroidVPPAppInstallDB(ctx, ds.reader(ctx), cmdUUID, status)
}

func (ds *Datastore) getPastActivityDataForAndroidVPPAppInstallDB(ctx context.Context, q sqlx.QueryerContext, cmdUUID string, status fleet.SoftwareInstallerStatus) (*fleet.User, *fleet.ActivityInstalledAppStoreApp, error) {
	mdmStatus := fleet.MDMAppleStatusAcknowledged
	if status != fleet.SoftwareInstalled {
		mdmStatus = fleet.MDMAppleStatusError
	}
	return ds.getPastActivityDataForVPPAppInstallDB(ctx, q, &mdm.CommandResults{CommandUUID: cmdUUID, Status: mdmStatus})
}

func (ds *Datastore) GetPastActivityDataForVPPAppInstall(ctx context.Context, commandResults *mdm.CommandResults) (*fleet.User, *fleet.ActivityInstalledAppStoreApp, error) {
	// Called at activity-write time to snapshot the software display name
	// override (and adjacent fields) into the activity JSON blob. Reading from
	// a lagging replica could miss a rename an admin committed to the primary
	// moments before the install ack landed, defeating the write-time freeze.
	ctx = ctxdb.RequirePrimary(ctx, true)
	return ds.getPastActivityDataForVPPAppInstallDB(ctx, ds.reader(ctx), commandResults)
}

func (ds *Datastore) getPastActivityDataForVPPAppInstallDB(ctx context.Context, q sqlx.QueryerContext, commandResults *mdm.CommandResults) (*fleet.User, *fleet.ActivityInstalledAppStoreApp, error) {
	if commandResults == nil {
		return nil, nil, nil
	}

	stmt := `
SELECT
	u.name AS user_name,
	u.id AS user_id,
	u.email as user_email,
	hvsi.host_id AS host_id,
	hdn.display_name AS host_display_name,
	st.name AS software_title,
	stdn.display_name AS software_display_name,
	hvsi.adam_id AS app_store_id,
	hvsi.command_uuid AS command_uuid,
	hvsi.self_service AS self_service,
	hvsi.policy_id AS policy_id,
	p.name AS policy_name,
	h.platform AS platform,
	COALESCE(vat.name, '') AS version_name,
	vt.id AS vpp_token_id,
	COALESCE(vt.location, '') AS vpp_token_location,
	COALESCE(vt.country_code, '') AS vpp_token_country_code
FROM
	host_vpp_software_installs hvsi
	LEFT OUTER JOIN vpp_apps_teams vat ON vat.id = hvsi.vpp_app_team_id
	LEFT OUTER JOIN vpp_tokens vt ON vt.id = hvsi.vpp_token_id
	LEFT OUTER JOIN users u ON hvsi.user_id = u.id
	LEFT OUTER JOIN hosts h ON h.id = hvsi.host_id
	LEFT OUTER JOIN host_display_names hdn ON hdn.host_id = hvsi.host_id
	LEFT OUTER JOIN vpp_apps vpa ON hvsi.adam_id = vpa.adam_id AND hvsi.platform = vpa.platform
	LEFT OUTER JOIN software_titles st ON st.id = vpa.title_id
	LEFT OUTER JOIN software_title_display_names stdn
		ON stdn.software_title_id = vpa.title_id
		AND stdn.team_id = COALESCE(h.team_id, 0)
	LEFT OUTER JOIN policies p ON p.id = hvsi.policy_id
WHERE
	hvsi.command_uuid = :command_uuid AND
	hvsi.canceled = 0
`

	type result struct {
		HostID              uint    `db:"host_id"`
		HostDisplayName     string  `db:"host_display_name"`
		SoftwareTitle       string  `db:"software_title"`
		SoftwareDisplayName *string `db:"software_display_name"`
		AppStoreID          string  `db:"app_store_id"`
		CommandUUID         string  `db:"command_uuid"`
		UserName            *string `db:"user_name"`
		UserID              *uint   `db:"user_id"`
		UserEmail           *string `db:"user_email"`
		SelfService         bool    `db:"self_service"`
		PolicyID            *uint   `db:"policy_id"`
		PolicyName          *string `db:"policy_name"`
		HostPlatform        string  `db:"platform"`
		VersionName         string  `db:"version_name"`
		VPPTokenID          *uint   `db:"vpp_token_id"`
		VPPTokenLocation    string  `db:"vpp_token_location"`
		VPPTokenCountryCode string  `db:"vpp_token_country_code"`
	}

	listStmt, args, err := sqlx.Named(stmt, map[string]any{
		"command_uuid":              commandResults.CommandUUID,
		"software_status_failed":    string(fleet.SoftwareInstallFailed),
		"software_status_installed": string(fleet.SoftwareInstalled),
	})
	if err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "build list query from named args")
	}

	var res result
	if err := sqlx.GetContext(ctx, q, &res, listStmt, args...); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, notFound("install_command")
		}

		return nil, nil, ctxerr.Wrap(ctx, err, "select past activity data for VPP app install")
	}

	var user *fleet.User
	if res.UserID != nil {
		user = &fleet.User{
			ID:    *res.UserID,
			Name:  *res.UserName,
			Email: *res.UserEmail,
		}
	}

	var status string
	switch commandResults.Status {
	case fleet.MDMAppleStatusAcknowledged:
		status = string(fleet.SoftwareInstalled)
	case fleet.MDMAppleStatusCommandFormatError, fleet.MDMAppleStatusError:
		status = string(fleet.SoftwareInstallFailed)
	default:
		// This case shouldn't happen (we should only be doing this check if the command is in a
		// "terminal" state, but adding it so we have a default
		status = string(fleet.SoftwareInstallPending)
	}

	act := &fleet.ActivityInstalledAppStoreApp{
		HostID:              res.HostID,
		HostDisplayName:     res.HostDisplayName,
		SoftwareTitle:       res.SoftwareTitle,
		SoftwareDisplayName: ptr.ValOrZero(res.SoftwareDisplayName),
		AppStoreID:          res.AppStoreID,
		CommandUUID:         res.CommandUUID,
		SelfService:         res.SelfService,
		PolicyID:            res.PolicyID,
		PolicyName:          res.PolicyName,
		Status:              status,
		HostPlatform:        res.HostPlatform,
		VersionName:         res.VersionName,
	}
	if res.VPPTokenID != nil {
		act.VPPToken = &fleet.ActivityVPPToken{
			ID:          *res.VPPTokenID,
			Location:    res.VPPTokenLocation,
			CountryCode: res.VPPTokenCountryCode,
		}
	}

	return user, act, nil
}

// RecordFailedVPPAppInstall records a VPP app install that Fleet failed before
// sending it to the device — currently, the managed app configuration
// referenced a Fleet variable that can't be resolved for this host (e.g. an
// IdP variable on a host with no IdP linkage). It writes a failed
// host_vpp_software_installs row (verification_failed_at sentinel) without
// enqueuing any MDM command or reserving a license, and returns the user +
// failed-install activity to emit. failureReason is surfaced on the activity
// (and the Install Details modal).
func (ds *Datastore) RecordFailedVPPAppInstall(ctx context.Context, hostID uint, appID fleet.VPPAppID,
	commandUUID, failureReason string, opts fleet.HostSoftwareInstallOptions,
) (*fleet.User, *fleet.ActivityInstalledAppStoreApp, error) {
	// Mirror the user attribution used by InsertHostVPPSoftwareInstall: a
	// policy-driven install has no acting user (Fleet-initiated).
	var userID *uint
	if ctxUser := authz.UserFromContext(ctx); ctxUser != nil && opts.PolicyID == nil {
		userID = &ctxUser.ID
	}

	const insStmt = `
INSERT INTO host_vpp_software_installs
	(host_id, adam_id, platform, command_uuid, user_id, self_service, policy_id, verification_failed_at, vpp_app_team_id, vpp_token_id)
VALUES
	(?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP(6), ?, ?)`

	var (
		user *fleet.User
		act  *fleet.ActivityInstalledAppStoreApp
	)
	keys := []hostVPPAppKey{{hostID, appID.AdamID, string(appID.Platform)}}
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		if err := lockVPPAppInstallKeys(ctx, tx, keys); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, insStmt,
			hostID, appID.AdamID, appID.Platform, commandUUID, userID, opts.SelfService, opts.PolicyID,
			ptr.UintOrNilIfZero(opts.VPPAppTeamID), ptr.UintOrNilIfZero(opts.VPPTokenID),
		); err != nil {
			return ctxerr.Wrap(ctx, err, "insert failed vpp install")
		}

		var ids []uint
		if err := sqlx.SelectContext(ctx, tx, &ids, `SELECT id FROM host_vpp_software_installs WHERE command_uuid = ?`, commandUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "select failed vpp install")
		}
		if err := appendVPPAppInstallAttempts(ctx, tx, ids, "failed"); err != nil {
			return err
		}
		if err := refreshVPPAppInstallState(ctx, tx, keys); err != nil {
			return err
		}
		var err error
		user, act, err = ds.getPastActivityDataForVPPAppInstallDB(ctx, tx,
			&mdm.CommandResults{CommandUUID: commandUUID, Status: fleet.MDMAppleStatusError})
		if err != nil {
			return ctxerr.Wrap(ctx, err, "get failed vpp install activity data")
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}

	if act != nil {
		// Status and SelfService are already set from the row; carry the
		// trigger-source flags (not stored on the install row) and the reason.
		act.FromAutoUpdate = opts.ForScheduledUpdates
		act.FromConfigurationResend = opts.ForConfigurationResend
		act.FromSetupExperience = opts.ForSetupExperience
		act.FailureReason = failureReason
	}
	return user, act, nil
}

// GetVPPInstallReleaseInfoForCancel reports whether the cancel path should
// release the reserved VPP license seat. Handles two cases:
//
//  1. Activated install — host_vpp_software_installs has a row keyed by
//     command_uuid. Cancel marks it canceled but doesn't delete it, so the
//     lookup works either before or after ds.CancelHostUpcomingActivity.
//  2. Pre-activation install — host_vpp_software_installs has no row (it's
//     created at activation time), and the reservation lives only in
//     upcoming_activities.payload->>'$.associated_event_id' +
//     vpp_app_upcoming_activities.adam_id. The cancel transaction
//     unconditionally deletes the upcoming_activities row, so callers MUST
//     invoke this BEFORE ds.CancelHostUpcomingActivity for the
//     pre-activation case to find anything.
//
// Returns NotFound when no matching VPP install row exists in either table.
func (ds *Datastore) GetVPPInstallReleaseInfoForCancel(ctx context.Context, hostID uint, executionID string) (*fleet.VPPInstallReleaseInfo, error) {
	// Activated case first — fast path that doesn't depend on call ordering.
	const activatedStmt = `
SELECT
	hvsi.adam_id,
	COALESCE(hvsi.associated_event_id, '') AS associated_event_id,
	COALESCE(hvsi.vpp_token_id, vat.vpp_token_id) AS vpp_token_id,
	(EXISTS(
		SELECT 1 FROM host_vpp_software_installs other
		WHERE other.host_id = hvsi.host_id
		  AND other.adam_id = hvsi.adam_id
		  AND other.command_uuid != hvsi.command_uuid
		  AND other.canceled = 0
		  AND other.verification_failed_at IS NULL
	) OR EXISTS(
		SELECT 1 FROM upcoming_activities ua
		JOIN vpp_app_upcoming_activities vaua ON vaua.upcoming_activity_id = ua.id
		WHERE ua.host_id = hvsi.host_id
		  AND vaua.adam_id = hvsi.adam_id
		  AND ua.activity_type = 'vpp_app_install'
		  -- Exclude this install's own upcoming row, which is still present
		  -- at lookup time (the cancel deletes it on the very next call).
		  AND ua.execution_id != hvsi.command_uuid
	)) AS has_other_active_install
FROM host_vpp_software_installs hvsi
LEFT JOIN vpp_apps_teams vat ON vat.id = hvsi.vpp_app_team_id
WHERE hvsi.host_id = ? AND hvsi.command_uuid = ?`

	var row struct {
		AdamID                string `db:"adam_id"`
		AssociatedEventID     string `db:"associated_event_id"`
		HasOtherActiveInstall bool   `db:"has_other_active_install"`
		VPPTokenID            *uint  `db:"vpp_token_id"`
	}
	err := sqlx.GetContext(ctx, ds.reader(ctx), &row, activatedStmt, hostID, executionID)
	if err == nil {
		return &fleet.VPPInstallReleaseInfo{
			AdamID:                row.AdamID,
			AssociatedEventID:     row.AssociatedEventID,
			HasOtherActiveInstall: row.HasOtherActiveInstall,
			VPPTokenID:            row.VPPTokenID,
		}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, ctxerr.Wrap(ctx, err, "get vpp install release info (activated)")
	}

	// Pre-activation case — reservation info lives in upcoming_activities only.
	const upcomingStmt = `
SELECT
	vaua.adam_id,
	COALESCE(JSON_UNQUOTE(JSON_EXTRACT(ua.payload, '$.associated_event_id')), '') AS associated_event_id,
	COALESCE(vaua.vpp_token_id, vat.vpp_token_id) AS vpp_token_id,
	(EXISTS(
		SELECT 1 FROM host_vpp_software_installs hvsi
		WHERE hvsi.host_id = ua.host_id
		  AND hvsi.adam_id = vaua.adam_id
		  AND hvsi.canceled = 0
		  AND hvsi.verification_failed_at IS NULL
	) OR EXISTS(
		SELECT 1 FROM upcoming_activities ua2
		JOIN vpp_app_upcoming_activities vaua2 ON vaua2.upcoming_activity_id = ua2.id
		WHERE ua2.host_id = ua.host_id
		  AND vaua2.adam_id = vaua.adam_id
		  AND ua2.id != ua.id
		  AND ua2.activity_type = 'vpp_app_install'
	)) AS has_other_active_install
FROM upcoming_activities ua
JOIN vpp_app_upcoming_activities vaua ON vaua.upcoming_activity_id = ua.id
LEFT JOIN vpp_apps_teams vat ON vat.id = vaua.vpp_app_team_id
WHERE ua.host_id = ? AND ua.execution_id = ? AND ua.activity_type = 'vpp_app_install'`

	if err := sqlx.GetContext(ctx, ds.reader(ctx), &row, upcomingStmt, hostID, executionID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, notFound("vpp_install")
		}
		return nil, ctxerr.Wrap(ctx, err, "get vpp install release info (upcoming)")
	}
	return &fleet.VPPInstallReleaseInfo{
		AdamID:                row.AdamID,
		AssociatedEventID:     row.AssociatedEventID,
		HasOtherActiveInstall: row.HasOtherActiveInstall,
		VPPTokenID:            row.VPPTokenID,
	}, nil
}

// GetVPPAppInstallStatusByCommandUUID returns whether the VPP app from the given install command
// is currently installed (not at the time the command was issued).
// Because of the UNIQUE constraint on command_uuid in host_vpp_software_installs,
// each command UUID maps to exactly one host. Returns false if the command doesn't exist.
func (ds *Datastore) GetVPPAppInstallStatusByCommandUUID(ctx context.Context, commandUUID string) (bool, error) {
	stmt := `
SELECT EXISTS(
	SELECT 1
	FROM host_vpp_software_installs hvsi
	JOIN vpp_apps vpa ON hvsi.adam_id = vpa.adam_id
	JOIN software_titles st ON st.id = vpa.title_id
	JOIN software s ON s.title_id = st.id
	JOIN host_software hs ON hs.software_id = s.id AND hs.host_id = hvsi.host_id
	WHERE hvsi.command_uuid = ?
) AS is_installed
`
	var isInstalled bool
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &isInstalled, stmt, commandUUID); err != nil {
		return false, ctxerr.Wrap(ctx, err, "get VPP app install status by command UUID")
	}
	return isInstalled, nil
}

func (ds *Datastore) GetVPPTokenByLocation(ctx context.Context, loc string) (*fleet.VPPTokenDB, error) {
	stmt := `SELECT id FROM vpp_tokens WHERE location = ?`
	var tokenID uint
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &tokenID, stmt, loc); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("VPPToken"), "retrieve vpp token by location")
		}
		return nil, ctxerr.Wrap(ctx, err, "retrieve vpp token by location")
	}
	return ds.GetVPPToken(ctx, tokenID)
}

func (ds *Datastore) InsertVPPToken(ctx context.Context, tok *fleet.VPPTokenData) (*fleet.VPPTokenDB, error) {
	insertStmt := `
	INSERT INTO
		vpp_tokens (
			organization_name,
			location,
			renew_at,
			token,
			country_code
		)
	VALUES (?, ?, ?, ?, ?)
`

	vppTokenDB, err := vppTokenDataToVppTokenDB(ctx, tok)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "translating vpp token to db representation")
	}

	tokEnc, err := encrypt([]byte(vppTokenDB.Token), ds.serverPrivateKey)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "encrypt token with datastore.serverPrivateKey")
	}

	var countryCode any
	if tok.CountryCode != "" {
		countryCode = tok.CountryCode
	}

	res, err := ds.writer(ctx).ExecContext(
		ctx,
		insertStmt,
		vppTokenDB.OrgName,
		vppTokenDB.Location,
		vppTokenDB.RenewDate,
		tokEnc,
		countryCode,
	)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "inserting vpp token")
	}

	id, _ := res.LastInsertId()

	return ds.GetVPPToken(ctxdb.RequirePrimary(ctx, true), uint(id)) //nolint:gosec // dismiss G115
}

func (ds *Datastore) UpdateVPPToken(ctx context.Context, tokenID uint, tok *fleet.VPPTokenData) (*fleet.VPPTokenDB, error) {
	// country_code uses COALESCE so an empty CountryCode never wipes a
	// previously-anchored value. Re-anchoring needs an explicit value.
	stmt := `
	UPDATE vpp_tokens
	SET
		organization_name = ?,
		location = ?,
		renew_at = ?,
		token = ?,
		country_code = COALESCE(?, country_code)
	WHERE
		id = ?
`

	vppTokenDB, err := vppTokenDataToVppTokenDB(ctx, tok)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "translating vpp token to db representation")
	}

	tokEnc, err := encrypt([]byte(vppTokenDB.Token), ds.serverPrivateKey)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "encrypt token with datastore.serverPrivateKey")
	}

	var countryCode any
	if tok.CountryCode != "" {
		countryCode = tok.CountryCode
	}

	_, err = ds.writer(ctx).ExecContext(
		ctx,
		stmt,
		vppTokenDB.OrgName,
		vppTokenDB.Location,
		vppTokenDB.RenewDate,
		tokEnc,
		countryCode,
		tokenID,
	)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "inserting vpp token")
	}

	return ds.GetVPPToken(ctx, tokenID)
}

// UpdateVPPTokenCountryCode persists the lowercase ISO country code for a VPP
// token. Used to lazy-backfill the column for tokens uploaded before the
// country_code column existed.
func (ds *Datastore) UpdateVPPTokenCountryCode(ctx context.Context, tokenID uint, countryCode string) error {
	if countryCode == "" {
		return ctxerr.New(ctx, "country code cannot be empty")
	}
	_, err := ds.writer(ctx).ExecContext(
		ctx,
		`UPDATE vpp_tokens SET country_code = ? WHERE id = ?`,
		countryCode,
		tokenID,
	)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "updating vpp token country code")
	}
	return nil
}

// UpdateVPPAppCountryCode persists the anchored storefront country for a
// (adam_id, platform) row in vpp_apps. Used by the re-anchor self-heal path
// when the original anchored country has no Fleet-known token left.
func (ds *Datastore) UpdateVPPAppCountryCode(ctx context.Context, adamID string, platform fleet.InstallableDevicePlatform, countryCode string) error {
	if countryCode == "" {
		return ctxerr.New(ctx, "country code cannot be empty")
	}
	_, err := ds.writer(ctx).ExecContext(
		ctx,
		`UPDATE vpp_apps SET country_code = ? WHERE adam_id = ? AND platform = ?`,
		countryCode,
		adamID,
		platform,
	)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "updating vpp app country code")
	}
	return nil
}

// BackfillVPPAppCountriesFromTokens fills in `vpp_apps.country_code` for any
// rows that are still NULL, deriving the value from any vpp_tokens row that
// owns the app via `vpp_apps_teams`. When multiple tokens own the same app
// with different countries, the lowest-id token wins (deterministic). Used by
// the one-shot legacy backfill at server startup; becomes a no-op once every
// row has been populated.
func (ds *Datastore) BackfillVPPAppCountriesFromTokens(ctx context.Context) (int64, error) {
	const stmt = `
UPDATE vpp_apps va
SET va.country_code = (
    SELECT vt.country_code
    FROM vpp_apps_teams vat
    JOIN vpp_tokens vt ON vt.id = vat.vpp_token_id
    WHERE vat.adam_id = va.adam_id
      AND vat.platform = va.platform
      AND vt.country_code IS NOT NULL
    ORDER BY vt.id ASC
    LIMIT 1
)
WHERE va.country_code IS NULL
  AND EXISTS (
    SELECT 1
    FROM vpp_apps_teams vat
    JOIN vpp_tokens vt ON vt.id = vat.vpp_token_id
    WHERE vat.adam_id = va.adam_id
      AND vat.platform = va.platform
      AND vt.country_code IS NOT NULL
  )
`
	res, err := ds.writer(ctx).ExecContext(ctx, stmt)
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "backfilling vpp app countries from tokens")
	}
	rows, err := res.RowsAffected()
	if err != nil {
		return 0, ctxerr.Wrap(ctx, err, "reading rows affected from vpp app country backfill")
	}
	return rows, nil
}

func vppTokenDataToVppTokenDB(ctx context.Context, tok *fleet.VPPTokenData) (*fleet.VPPTokenDB, error) {
	tokRawBytes, err := base64.StdEncoding.DecodeString(tok.Token)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "decoding raw vpp token data")
	}

	var tokRaw fleet.VPPTokenRaw
	if err := json.Unmarshal(tokRawBytes, &tokRaw); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "unmarshalling raw vpp token")
	}

	exp, err := time.Parse(fleet.VPPTimeFormat, tokRaw.ExpDate)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "parsing vpp token expiration date")
	}
	exp = exp.UTC()

	vppTokenDB := &fleet.VPPTokenDB{
		OrgName:     tokRaw.OrgName,
		Location:    tok.Location,
		RenewDate:   exp,
		Token:       tok.Token,
		CountryCode: tok.CountryCode,
	}

	return vppTokenDB, nil
}

func (ds *Datastore) GetVPPToken(ctx context.Context, tokenID uint) (*fleet.VPPTokenDB, error) {
	stmt := `
	SELECT
		id,
		organization_name,
		location,
		renew_at,
		token,
		COALESCE(country_code, '') AS country_code,
		created_at
	FROM
		vpp_tokens v
	WHERE
		id = ?
`
	stmtTeams := `
	SELECT
		vt.team_id,
		vt.null_team_type,
		COALESCE(t.name, '') AS name
	FROM
		vpp_token_teams vt
	LEFT OUTER JOIN
		teams t
	ON t.id = vt.team_id
	WHERE
		vpp_token_id = ?
`

	var tokEnc fleet.VPPTokenDB

	var tokTeams []struct {
		TeamID   *uint              `db:"team_id"`
		NullTeam fleet.NullTeamType `db:"null_team_type"`
		Name     string             `db:"name"`
	}

	if err := sqlx.GetContext(ctx, ds.reader(ctx), &tokEnc, stmt, tokenID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("VPPToken"), "selecting vpp token from db")
		}
		return nil, ctxerr.Wrap(ctx, err, "selecting vpp token from db")
	}

	tokDec, err := decrypt([]byte(tokEnc.Token), ds.serverPrivateKey)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "decrypting vpp token with serverPrivateKey")
	}

	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &tokTeams, stmtTeams, tokenID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "selecting vpp token teams from db")
	}

	tok := &fleet.VPPTokenDB{
		ID:          tokEnc.ID,
		OrgName:     tokEnc.OrgName,
		Location:    tokEnc.Location,
		RenewDate:   tokEnc.RenewDate,
		Token:       string(tokDec),
		CountryCode: tokEnc.CountryCode,
		CreatedAt:   tokEnc.CreatedAt,
	}

	if tokTeams == nil {
		// Not assigned, no need to loop over teams
		return tok, nil
	}

TEAMLOOP:
	for _, team := range tokTeams {
		switch team.NullTeam {
		case fleet.NullTeamAllTeams:
			// This should only be possible if there are no other teams
			// Make sure something array is non-nil
			if len(tokTeams) != 1 {
				return nil, ctxerr.Errorf(ctx, "fleet \"%s\" belongs to All fleets, and %d other fleet(s)", tok.OrgName, len(tokTeams)-1)
			}
			tok.Teams = []fleet.TeamTuple{}
			break TEAMLOOP
		case fleet.NullTeamNoTeam:
			tok.Teams = append(tok.Teams, fleet.TeamTuple{
				ID:   0,
				Name: fleet.DisplayNameNoTeam,
			})
		case fleet.NullTeamNone:
			// Regular team
			tok.Teams = append(tok.Teams, fleet.TeamTuple{
				ID:   *team.TeamID,
				Name: team.Name,
			})
		}
	}

	return tok, nil
}

func (ds *Datastore) UpdateVPPTokenTeams(ctx context.Context, id uint, teams []uint) (*fleet.VPPTokenDB, error) {
	stmtRemove := `DELETE FROM vpp_token_teams WHERE vpp_token_id = ?`
	stmtInsert := `
	INSERT INTO
		vpp_token_teams (
			vpp_token_id,
			team_id,
			null_team_type
	) VALUES `
	stmtValues := `(?, ?, ?)`
	// Delete the token's apps, and their policy automations, on the fleets the token is no longer assigned to
	stmtRemovePolicyAutomations := `UPDATE policies p
		JOIN vpp_apps_teams vat ON vat.id = p.vpp_apps_teams_id AND vat.vpp_token_id = ? %s
		SET vpp_apps_teams_id = NULL`
	stmtDeleteApps := `DELETE vat FROM vpp_apps_teams vat WHERE vat.vpp_token_id = ? %s`

	// Duplicate IDs would hit the unique key, or insert "No fleet" twice since team_id is NULL for it.
	teams = slices.Clone(teams) // keeps nil (unassigned) distinct from [] (All fleets)
	slices.Sort(teams)
	teams = slices.Compact(teams)

	var teamsFilter string
	if len(teams) > 0 {
		teamsFilter = "AND vat.global_or_team_id NOT IN (?)"
	}

	stmtRemovePolicyAutomations = fmt.Sprintf(stmtRemovePolicyAutomations, teamsFilter)
	stmtDeleteApps = fmt.Sprintf(stmtDeleteApps, teamsFilter)

	var values string
	var args []any

	if len(teams) > 0 {
		for _, team := range teams {
			team := team
			if values == "" {
				values = stmtValues
			} else {
				values = strings.Join([]string{values, stmtValues}, ",")
			}
			var teamptr *uint
			nullTeam := fleet.NullTeamNone
			if team != 0 {
				// Regular team
				teamptr = &team
			} else {
				// NoTeam team
				nullTeam = fleet.NullTeamNoTeam
			}
			args = append(args, id, teamptr, nullTeam)
		}
	} else if teams != nil {
		// Empty but not nil, All Teams!
		values = stmtValues
		args = append(args, id, nil, fleet.NullTeamAllTeams)
	}

	stmtInsertFull := stmtInsert + values

	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		// Skip deleting apps when the token moves to all fleets, every fleet still has access to them
		if teams == nil || len(teams) > 0 {
			// Expand into local copies so a retried transaction expands the original statements again
			removePolicyAutomationsStmt := stmtRemovePolicyAutomations
			deleteAppsStmt := stmtDeleteApps
			delArgs := []any{id}
			if len(teams) > 0 {
				var err error
				removePolicyAutomationsStmt, _, err = sqlx.In(stmtRemovePolicyAutomations, id, teams)
				if err != nil {
					return ctxerr.Wrap(ctx, err, "building IN statement for removing old vpp team apps policy automations")
				}
				deleteAppsStmt, delArgs, err = sqlx.In(stmtDeleteApps, id, teams)
				if err != nil {
					return ctxerr.Wrap(ctx, err, "building IN statement for deleting old vpp apps teams associations")
				}
			}

			if _, err := tx.ExecContext(ctx, removePolicyAutomationsStmt, delArgs...); err != nil {
				return ctxerr.Wrap(ctx, err, "deleting old vpp team apps policy automations")
			}

			if _, err := tx.ExecContext(ctx, deleteAppsStmt, delArgs...); err != nil {
				return ctxerr.Wrap(ctx, err, "deleting old vpp team apps associations")
			}
		}

		if _, err := tx.ExecContext(ctx, stmtRemove, id); err != nil {
			return ctxerr.Wrap(ctx, err, "removing old vpp team associations")
		}

		if len(args) > 0 {
			if _, err := tx.ExecContext(ctx, stmtInsertFull, args...); err != nil {
				if isChildForeignKeyError(err) {
					return foreignKey("team", fmt.Sprintf("(team_id)=(%v)", values))
				}

				return ctxerr.Wrap(ctx, err, "updating vpp token team")
			}
		}

		return nil
	})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "modifying vpp token team associations")
	}

	return ds.GetVPPToken(ctx, id)
}

func (ds *Datastore) GetVPPClientUser(ctx context.Context, tokenID uint, managedAppleID string) (*fleet.VPPClientUser, error) {
	const stmt = `
SELECT id, vpp_token_id, managed_apple_id, client_user_id, apple_user_id, status, created_at, updated_at
FROM vpp_client_users
WHERE vpp_token_id = ? AND managed_apple_id = ?`
	var row fleet.VPPClientUser
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &row, stmt, tokenID, managedAppleID); err != nil {
		if err == sql.ErrNoRows {
			// Don't include managed_apple_id (PII) in the not-found message —
			// it can end up in logs and API responses.
			return nil, ctxerr.Wrap(ctx, notFound("VPPClientUser").
				WithMessage(fmt.Sprintf("no VPP client user for vpp_token_id=%d", tokenID)))
		}
		return nil, ctxerr.Wrap(ctx, err, "get vpp_client_users row")
	}
	return &row, nil
}

func (ds *Datastore) InsertVPPClientUser(ctx context.Context, row *fleet.VPPClientUser) error {
	if row == nil {
		return ctxerr.New(ctx, "InsertVPPClientUser: nil row")
	}
	const stmt = `
INSERT INTO vpp_client_users
	(vpp_token_id, managed_apple_id, client_user_id, apple_user_id, status)
VALUES
	(?, ?, ?, ?, ?)
ON DUPLICATE KEY UPDATE
	client_user_id = VALUES(client_user_id),
	apple_user_id = VALUES(apple_user_id),
	status = VALUES(status)`
	status := row.Status
	if status == "" {
		status = fleet.VPPClientUserStatusPending
	}
	if _, err := ds.writer(ctx).ExecContext(ctx, stmt,
		row.VPPTokenID, row.ManagedAppleID, row.ClientUserID, row.AppleUserID, status,
	); err != nil {
		return ctxerr.Wrap(ctx, err, "upsert vpp_client_users row")
	}
	return nil
}

func (ds *Datastore) DeleteVPPToken(ctx context.Context, tokenID uint) error {
	return ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		_, err := tx.ExecContext(ctx, `UPDATE policies p
			JOIN vpp_apps_teams vat ON vat.id = p.vpp_apps_teams_id AND vat.vpp_token_id = ?
			SET vpp_apps_teams_id = NULL`, tokenID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "removing policy automations associated with vpp token")
		}

		_, err = tx.ExecContext(ctx, `DELETE FROM vpp_apps_teams WHERE vpp_token_id = ?`, tokenID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "removing vpp apps associated with vpp token")
		}

		_, err = tx.ExecContext(ctx, `DELETE FROM vpp_tokens WHERE id = ?`, tokenID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "deleting vpp token")
		}

		return nil
	})
}

func (ds *Datastore) ListVPPTokens(ctx context.Context) ([]*fleet.VPPTokenDB, error) {
	// linter false positive on the word "token" (gosec G101)
	//nolint:gosec
	stmtTokens := `
	SELECT
		id,
		organization_name,
		location,
		renew_at,
		token,
		COALESCE(country_code, '') AS country_code,
		created_at
	FROM
		vpp_tokens v
`

	stmtTeams := `
	SELECT
		vt.id,
		vt.vpp_token_id,
		vt.team_id,
		vt.null_team_type,
		COALESCE(t.name, '') AS name
	FROM
		vpp_token_teams vt
	LEFT OUTER JOIN
		teams t
	ON vt.team_id = t.id
`
	var tokEncs []fleet.VPPTokenDB

	var teams []struct {
		ID         string             `db:"id"`
		VPPTokenID uint               `db:"vpp_token_id"`
		TeamID     *uint              `db:"team_id"`
		TeamName   string             `db:"name"`
		NullTeam   fleet.NullTeamType `db:"null_team_type"`
	}

	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &tokEncs, stmtTokens); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "selecting vpp tokens from db")
	}

	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &teams, stmtTeams); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "selecting vpp token teams from db")
	}

	tokens := map[uint]*fleet.VPPTokenDB{}

	for _, tokEnc := range tokEncs {
		tokDec, err := decrypt([]byte(tokEnc.Token), ds.serverPrivateKey)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "decrypting vpp token with serverPrivateKey")
		}

		tokens[tokEnc.ID] = &fleet.VPPTokenDB{
			ID:          tokEnc.ID,
			OrgName:     tokEnc.OrgName,
			Location:    tokEnc.Location,
			RenewDate:   tokEnc.RenewDate,
			Token:       string(tokDec),
			CountryCode: tokEnc.CountryCode,
			CreatedAt:   tokEnc.CreatedAt,
		}
	}

	for _, team := range teams {
		token, ok := tokens[team.VPPTokenID]
		if !ok {
			continue // the token was added between the two reads
		}
		if token.Teams != nil && len(token.Teams) == 0 {
			// Token was already assigned to All Teams, we should not
			// see it again in a loop
			return nil, fmt.Errorf("vpp token \"%s\" has been assigned to All fleets, and another fleet", token.OrgName)
		}
		switch team.NullTeam {
		case fleet.NullTeamAllTeams:
			// All teams, there should be no other teams.
			// Make sure array is non-nil
			if token.Teams != nil {
				// This team has already been assigned something, this
				// should not happen
				return nil, fmt.Errorf("vpp token \"%s\" has been asssigned to All fleets, and another fleet", token.OrgName)
			}
			token.Teams = []fleet.TeamTuple{}
		case fleet.NullTeamNoTeam:
			token.Teams = append(token.Teams, fleet.TeamTuple{ID: 0, Name: fleet.DisplayNameNoTeam})
		case fleet.NullTeamNone:
			// Regular team
			token.Teams = append(token.Teams, fleet.TeamTuple{ID: *team.TeamID, Name: team.TeamName})
		}
	}

	var outTokens []*fleet.VPPTokenDB
	for _, token := range tokens {
		outTokens = append(outTokens, token)
	}

	slices.SortFunc(outTokens, func(a, b *fleet.VPPTokenDB) int {
		return cmp.Compare(a.ID, b.ID)
	})

	return outTokens, nil
}

func (ds *Datastore) GetVPPTokenByTeamID(ctx context.Context, teamID *uint) (*fleet.VPPTokenDB, error) {
	const stmt = `
	SELECT
		v.id,
		v.organization_name,
		v.location,
		v.renew_at,
		v.token,
		COALESCE(v.country_code, '') AS country_code,
		v.created_at
	FROM
		vpp_token_teams vt
	INNER JOIN
		vpp_tokens v
	ON vt.vpp_token_id = v.id
	WHERE
		vt.team_id = ? OR vt.null_team_type IN (?, ?)
	ORDER BY v.id
	LIMIT 1
`
	stmtTeamNames := `
	SELECT
		vt.team_id,
		vt.null_team_type,
		COALESCE(t.name, '') AS name
	FROM
		vpp_token_teams vt
	LEFT OUTER JOIN
		teams t
	ON t.id = vt.team_id
	WHERE
		vt.vpp_token_id = ?
`

	var tokEnc fleet.VPPTokenDB

	var tokTeams []struct {
		TeamID   *uint              `db:"team_id"`
		NullTeam fleet.NullTeamType `db:"null_team_type"`
		Name     string             `db:"name"`
	}

	// team_id = NULL never matches, so Unassigned reads only the null-type rows.
	var tmID *uint
	nullTeam := fleet.NullTeamAllTeams
	if teamID != nil && *teamID != 0 {
		tmID = teamID
	} else {
		nullTeam = fleet.NullTeamNoTeam
	}
	err := sqlx.GetContext(ctx, ds.reader(ctx), &tokEnc, stmt, tmID, nullTeam, fleet.NullTeamAllTeams)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("VPPToken"), "retrieving vpp token by team")
		}
		return nil, ctxerr.Wrap(ctx, err, "retrieving vpp token by team")
	}

	tokDec, err := decrypt([]byte(tokEnc.Token), ds.serverPrivateKey)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "decrypting vpp token with serverPrivateKey")
	}

	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &tokTeams, stmtTeamNames, tokEnc.ID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "retrieving vpp token team information")
	}

	tok := &fleet.VPPTokenDB{
		ID:          tokEnc.ID,
		OrgName:     tokEnc.OrgName,
		Location:    tokEnc.Location,
		RenewDate:   tokEnc.RenewDate,
		Token:       string(tokDec),
		CountryCode: tokEnc.CountryCode,
		CreatedAt:   tokEnc.CreatedAt,
	}

	if tokTeams == nil {
		// Not assigned, no need to loop over teams
		return tok, nil
	}

TEAMLOOP:
	for _, team := range tokTeams {
		switch team.NullTeam {
		case fleet.NullTeamAllTeams:
			// This should only be possible if there are no other teams
			// Make sure something array is non-nil
			if len(tokTeams) != 1 {
				return nil, ctxerr.Errorf(ctx, "fleet \"%s\" belongs to All fleets, and %d other fleet(s)", tok.OrgName, len(tokTeams)-1)
			}
			tok.Teams = []fleet.TeamTuple{}
			break TEAMLOOP
		case fleet.NullTeamNoTeam:
			tok.Teams = append(tok.Teams, fleet.TeamTuple{
				ID:   0,
				Name: fleet.DisplayNameNoTeam,
			})
		case fleet.NullTeamNone:
			// Regular team
			tok.Teams = append(tok.Teams, fleet.TeamTuple{
				ID:   *team.TeamID,
				Name: team.Name,
			})
		}
	}

	return tok, nil
}

func (ds *Datastore) GetIncludedHostIDMapForVPPApp(ctx context.Context, vppAppTeamID uint) (map[uint]struct{}, error) {
	return ds.getIncludedHostIDMapForSoftware(ctx, ds.writer(ctx), vppAppTeamID, softwareTypeVPP, nil)
}

func (ds *Datastore) GetIncludedHostIDMapForVPPAppHosts(ctx context.Context, vppAppTeamID uint, hostIDs []uint) (map[uint]struct{}, error) {
	if len(hostIDs) == 0 {
		return map[uint]struct{}{}, nil
	}
	return ds.getIncludedHostIDMapForSoftware(ctx, ds.writer(ctx), vppAppTeamID, softwareTypeVPP, hostIDs)
}

func (ds *Datastore) GetIncludedHostIDMapForVPPAppTx(ctx context.Context, tx sqlx.ExtContext, vppAppTeamID uint) (map[uint]struct{}, error) {
	return ds.getIncludedHostIDMapForSoftware(ctx, tx, vppAppTeamID, softwareTypeVPP, nil)
}

func (ds *Datastore) GetExcludedHostIDMapForVPPApp(ctx context.Context, vppAppTeamID uint) (map[uint]struct{}, error) {
	return ds.getExcludedHostIDMapForSoftware(ctx, vppAppTeamID, softwareTypeVPP)
}

func (ds *Datastore) GetAllVPPApps(ctx context.Context) ([]*fleet.VPPApp, error) {
	query := `
SELECT
    adam_id,
	title_id,
	bundle_identifier,
	icon_url,
	name,
	latest_version,
	platform,
	COALESCE(country_code, '') AS country_code
FROM vpp_apps WHERE platform IN (?)`

	query, args, err := sqlx.In(query, fleet.ApplePlatforms)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get all vpp apps: building query")
	}

	var apps []*fleet.VPPApp
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &apps, query, args...); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "getting all VPP apps")
	}

	return apps, nil
}

// GetVPPAppByAdamIDPlatform returns the vpp_apps row for the given
// (adam_id, platform), or a NotFound error if no row exists. Used by the
// anchoring logic to decide whether to use the row's anchored country or to
// treat the operation as a first-add.
func (ds *Datastore) GetVPPAppByAdamIDPlatform(ctx context.Context, adamID string, platform fleet.InstallableDevicePlatform) (*fleet.VPPApp, error) {
	const stmt = `
SELECT
	adam_id,
	title_id,
	bundle_identifier,
	icon_url,
	name,
	latest_version,
	platform,
	COALESCE(country_code, '') AS country_code
FROM vpp_apps
WHERE adam_id = ? AND platform = ?`

	var app fleet.VPPApp
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &app, stmt, adamID, platform); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("VPPApp"), "getting vpp app by adam id")
		}
		return nil, ctxerr.Wrap(ctx, err, "getting vpp app by adam id")
	}
	return &app, nil
}

// GetVPPTokenOwningAppInCountry returns a VPP token whose country_code matches
// the given country and which owns the (adam_id, platform) app via a row in
// vpp_apps_teams. When multiple tokens are eligible, the one with the lowest
// id is returned (deterministic). Returns NotFound if no eligible token
// exists — callers may treat this as a re-anchor signal.
func (ds *Datastore) GetVPPTokenOwningAppInCountry(ctx context.Context, adamID string, platform fleet.InstallableDevicePlatform, country string) (*fleet.VPPTokenDB, error) {
	const stmt = `
SELECT
	v.id,
	v.organization_name,
	v.location,
	v.renew_at,
	v.token,
	COALESCE(v.country_code, '') AS country_code
FROM vpp_tokens v
INNER JOIN vpp_apps_teams vat ON vat.vpp_token_id = v.id
WHERE vat.adam_id = ?
  AND vat.platform = ?
  AND v.country_code = ?
  AND v.renew_at > NOW()
ORDER BY v.id ASC
LIMIT 1`

	var tokEnc fleet.VPPTokenDB
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &tokEnc, stmt, adamID, platform, country); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("VPPToken"), "no vpp token owns app in country")
		}
		return nil, ctxerr.Wrap(ctx, err, "selecting vpp token owning app in country")
	}

	tokDec, err := decrypt([]byte(tokEnc.Token), ds.serverPrivateKey)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "decrypting vpp token with serverPrivateKey")
	}

	return &fleet.VPPTokenDB{
		ID:          tokEnc.ID,
		OrgName:     tokEnc.OrgName,
		Location:    tokEnc.Location,
		RenewDate:   tokEnc.RenewDate,
		Token:       string(tokDec),
		CountryCode: tokEnc.CountryCode,
	}, nil
}

func (ds *Datastore) GetUnverifiedVPPInstallsForHost(ctx context.Context, hostUUID string) ([]*fleet.HostVPPSoftwareInstall, error) {
	stmt := `
SELECT
	hvsi.host_id AS host_id,
	hvsi.command_uuid AS command_uuid,
	hvsi.host_id AS host_id,
	ncr.updated_at AS ack_at,
	ncr.status AS install_command_status,
	va.bundle_identifier AS bundle_identifier,
	va.latest_version AS expected_version,
	hvsi.retry_count AS retry_count,
	hvsi.policy_id AS policy_id
FROM nano_command_results ncr
JOIN host_vpp_software_installs hvsi ON hvsi.command_uuid = ncr.command_uuid
JOIN vpp_apps va ON va.adam_id = hvsi.adam_id AND va.platform = hvsi.platform
WHERE ncr.id = ?
AND ncr.status = 'Acknowledged'
AND hvsi.verification_at IS NULL
AND hvsi.verification_failed_at IS NULL
AND hvsi.canceled = 0
	`

	var result []*fleet.HostVPPSoftwareInstall
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &result, stmt, hostUUID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get unverified VPP installs for host")
	}

	return result, nil
}

func (s softwareType) getInstallMappingTableName() string {
	tableNames := map[softwareType]string{
		softwareTypeInHouseApp: "host_in_house_software_installs",
		softwareTypeVPP:        "host_vpp_software_installs",
	}

	return tableNames[s]
}

func (ds *Datastore) AssociateMDMInstallToVerificationUUID(ctx context.Context, installUUID, verifyCommandUUID, hostUUID string) error {
	stmt := `
UPDATE %s
SET verification_command_uuid = ?
WHERE command_uuid = ?
	`

	hostCmdStmt := `
INSERT INTO host_mdm_commands
	(host_id, command_type)
VALUES ((SELECT id FROM hosts WHERE uuid = ?), ?)
	`

	return ds.withTx(ctx, func(tx sqlx.ExtContext) error {
		var rowsAffected int64
		r, err := tx.ExecContext(ctx, fmt.Sprintf(stmt, softwareTypeVPP.getInstallMappingTableName()), verifyCommandUUID, installUUID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "update vpp install verification command")
		}

		count, _ := r.RowsAffected()
		rowsAffected += count

		r, err = tx.ExecContext(ctx, fmt.Sprintf(stmt, softwareTypeInHouseApp.getInstallMappingTableName()), verifyCommandUUID, installUUID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "update in-house app install verification command")
		}

		count, _ = r.RowsAffected()
		rowsAffected += count

		if rowsAffected == 0 {
			// There's a bug somewhere
			return ctxerr.WrapWithData(ctx, err, "no MDM install attempts found with given uuid", map[string]any{"install_command_uuid": installUUID, "verify_command_uuid": verifyCommandUUID, "host_uuid": hostUUID})
		}

		if _, err := tx.ExecContext(ctx, hostCmdStmt, hostUUID, fleet.VerifySoftwareInstallVPPPrefix); err != nil {
			return ctxerr.Wrap(ctx, err, "insert verify host mdm command")
		}

		return nil
	})
}

func (ds *Datastore) ReplaceVPPInstallVerificationUUID(ctx context.Context, oldVerifyUUID, verifyCommandUUID string) error {
	stmt := `
UPDATE host_vpp_software_installs
SET verification_command_uuid = ?
WHERE verification_command_uuid = ?
	`

	if _, err := ds.writer(ctx).ExecContext(ctx, stmt, verifyCommandUUID, oldVerifyUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "update vpp install verification command")
	}

	return nil
}

func (ds *Datastore) SetVPPInstallAsVerified(ctx context.Context, hostID uint, installUUID, verificationUUID string) error {
	return ds.withVPPAppInstallKeyRetry(ctx, func() ([]hostVPPAppKey, error) {
		return discoverVPPAppInstallKeys(ctx, ds.writer(ctx), `SELECT id, host_id, adam_id, platform FROM host_vpp_software_installs WHERE command_uuid = ?`, installUUID)
	}, func(tx sqlx.ExtContext, keys []hostVPPAppKey) error {
		return ds.setVPPInstallAsVerified(ctx, tx, hostID, installUUID, verificationUUID, keys)
	})
}

func (ds *Datastore) setVPPInstallAsVerified(ctx context.Context, tx sqlx.ExtContext, hostID uint, installUUID, verificationUUID string, keys []hostVPPAppKey) error {
	stmt := `
UPDATE host_vpp_software_installs
SET verification_at = CURRENT_TIMESTAMP(6),
verification_command_uuid = ?
WHERE command_uuid = ?
	`

	ids, keys, err := lockVPPAppInstallRequests(ctx, tx, keys,
		`SELECT id, host_id, adam_id, platform FROM host_vpp_software_installs WHERE command_uuid = ?`, installUUID)
	if err != nil {
		return err
	}
	ids, err = vppAppInstallAttemptIDs(ctx, tx, ids, "verification_at IS NULL")
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, stmt, verificationUUID, installUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "set vpp install as verified")
	}

	if err := appendVPPAppInstallAttempts(ctx, tx, ids, "installed"); err != nil {
		return err
	}
	if err := refreshVPPAppInstallState(ctx, tx, keys); err != nil {
		return err
	}

	if _, err := ds.activateNextUpcomingActivity(ctx, tx, hostID, installUUID); err != nil {
		return ctxerr.Wrap(ctx, err, "activate next activity from VPP app install verify")
	}

	return nil
}

func (ds *Datastore) SetVPPInstallAsFailed(ctx context.Context, hostID uint, installUUID, verificationUUID string) error {
	stmt := `
UPDATE host_vpp_software_installs
SET verification_failed_at = CURRENT_TIMESTAMP(6),
verification_command_uuid = ?
WHERE command_uuid = ?
	`

	return ds.withVPPAppInstallKeyRetry(ctx, func() ([]hostVPPAppKey, error) {
		return discoverVPPAppInstallKeys(ctx, ds.writer(ctx), `SELECT id, host_id, adam_id, platform FROM host_vpp_software_installs WHERE command_uuid = ?`, installUUID)
	}, func(tx sqlx.ExtContext, keys []hostVPPAppKey) error {
		ids, keys, err := lockVPPAppInstallRequests(ctx, tx, keys,
			`SELECT id, host_id, adam_id, platform FROM host_vpp_software_installs WHERE command_uuid = ?`, installUUID)
		if err != nil {
			return err
		}
		ids, err = vppAppInstallAttemptIDs(ctx, tx, ids, "verification_failed_at IS NULL")
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, stmt, verificationUUID, installUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "set vpp install as failed")
		}

		if err := appendVPPAppInstallAttempts(ctx, tx, ids, "failed"); err != nil {
			return err
		}
		if err := refreshVPPAppInstallState(ctx, tx, keys); err != nil {
			return err
		}

		if _, err := ds.activateNextUpcomingActivity(ctx, tx, hostID, installUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "activate next activity from VPP app install failed")
		}

		return nil
	})
}

func (ds *Datastore) MarkAllPendingAppleVPPAndInHouseInstallsAsFailed(ctx context.Context, jobName string) error {
	// this is called on an Apple-only event, when APNS cert is deleted, so it should only
	// affect Apple platforms. Currently, VPP installs in the upcoming queue are Apple only,
	// but those in host_vpp_software_installs could be Android as well.

	clearVPPUpcomingActivitiesStmt := `
DELETE ua FROM
	upcoming_activities ua
JOIN
	host_vpp_software_installs hvsi ON hvsi.command_uuid = ua.execution_id
WHERE ua.activity_type = ? AND hvsi.verification_failed_at IS NULL
AND hvsi.verification_at IS NULL AND hvsi.platform != 'android'
`

	clearInHouseUpcomingActivitiesStmt := `
DELETE ua FROM
	upcoming_activities ua
JOIN
	host_in_house_software_installs hihs ON hihs.command_uuid = ua.execution_id
WHERE ua.activity_type = ? AND hihs.verification_failed_at IS NULL AND hihs.verification_at IS NULL
`

	// Skip host_policy_automation_run_counts for these installs, no activity is written for them so the automation runs list doesn't show them either.
	installVPPFailStmt := `
UPDATE host_vpp_software_installs
SET verification_failed_at = CURRENT_TIMESTAMP(6)
WHERE verification_failed_at IS NULL AND verification_at IS NULL AND platform != 'android'
`

	installInHouseFailStmt := `
UPDATE host_in_house_software_installs
SET verification_failed_at = CURRENT_TIMESTAMP(6)
WHERE verification_failed_at IS NULL AND verification_at IS NULL
`

	deletePendingJobsStmt := `
DELETE FROM jobs
WHERE name = ?
AND state = ?
`

	return ds.withVPPAppInstallKeyRetry(ctx, func() ([]hostVPPAppKey, error) {
		return discoverVPPAppInstallKeys(ctx, ds.writer(ctx), `SELECT id, host_id, adam_id, platform FROM host_vpp_software_installs
			WHERE verification_failed_at IS NULL AND verification_at IS NULL AND platform != 'android'`)
	}, func(tx sqlx.ExtContext, keys []hostVPPAppKey) error {
		ids, keys, err := lockVPPAppInstallRequests(ctx, tx, keys,
			`SELECT id, host_id, adam_id, platform FROM host_vpp_software_installs
			WHERE verification_failed_at IS NULL AND verification_at IS NULL AND platform != 'android'`)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, clearVPPUpcomingActivitiesStmt, "vpp_app_install"); err != nil {
			return ctxerr.Wrap(ctx, err, "clear apple vpp install upcoming activities")
		}

		if _, err := tx.ExecContext(ctx, installVPPFailStmt); err != nil {
			return ctxerr.Wrap(ctx, err, "set all apple vpp install as failed")
		}

		if _, err := tx.ExecContext(ctx, clearInHouseUpcomingActivitiesStmt, "in_house_app_install"); err != nil {
			return ctxerr.Wrap(ctx, err, "clear apple in-house install upcoming activities")
		}

		if _, err := tx.ExecContext(ctx, installInHouseFailStmt); err != nil {
			return ctxerr.Wrap(ctx, err, "set all apple in-house install as failed")
		}

		if _, err := tx.ExecContext(ctx, deletePendingJobsStmt, jobName, fleet.JobStateQueued); err != nil {
			return ctxerr.Wrap(ctx, err, "delete apple pending jobs")
		}

		if err := appendVPPAppInstallAttempts(ctx, tx, ids, "failed"); err != nil {
			return err
		}
		return refreshVPPAppInstallState(ctx, tx, keys)
	})
}

func (ds *Datastore) MarkAllPendingAndroidVPPInstallsAsFailed(ctx context.Context) error {
	// this is called on an Android-only event, when the enterprise is deleted
	// (Android MDM turned off globally), so it should only affect Android
	// platforms. Currently, only VPP installs in host_vpp_software_installs
	// can be Android.

	// Skip host_policy_automation_run_counts for these installs, no activity is written for them so the automation runs list doesn't show them either.
	installVPPFailStmt := `
UPDATE host_vpp_software_installs
SET verification_failed_at = CURRENT_TIMESTAMP(6)
WHERE verification_failed_at IS NULL AND verification_at IS NULL AND platform = 'android'
`

	return ds.withVPPAppInstallKeyRetry(ctx, func() ([]hostVPPAppKey, error) {
		return discoverVPPAppInstallKeys(ctx, ds.writer(ctx), `SELECT id, host_id, adam_id, platform FROM host_vpp_software_installs
			WHERE verification_failed_at IS NULL AND verification_at IS NULL AND platform = 'android'`)
	}, func(tx sqlx.ExtContext, keys []hostVPPAppKey) error {
		ids, keys, err := lockVPPAppInstallRequests(ctx, tx, keys,
			`SELECT id, host_id, adam_id, platform FROM host_vpp_software_installs
			WHERE verification_failed_at IS NULL AND verification_at IS NULL AND platform = 'android'`)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, installVPPFailStmt); err != nil {
			return ctxerr.Wrap(ctx, err, "set all android vpp install as failed")
		}
		if err := appendVPPAppInstallAttempts(ctx, tx, ids, "failed"); err != nil {
			return err
		}
		return refreshVPPAppInstallState(ctx, tx, keys)
	})
}

const pendingVPPAppInstallRequestsForHostQuery = `
SELECT id, host_id, adam_id, platform FROM host_vpp_software_installs
WHERE verification_failed_at IS NULL AND verification_at IS NULL AND host_id = ?`

func (ds *Datastore) MarkAllPendingVPPInstallsAsFailedForAndroidHost(ctx context.Context, hostID uint) (users []*fleet.User, activities []fleet.ActivityDetails, err error) {
	err = ds.withVPPAppInstallKeyRetry(ctx, func() ([]hostVPPAppKey, error) {
		return discoverVPPAppInstallKeys(ctx, ds.writer(ctx), pendingVPPAppInstallRequestsForHostQuery, hostID)
	}, func(tx sqlx.ExtContext, keys []hostVPPAppKey) error {
		var err error
		users, activities, err = ds.markAllPendingVPPInstallsAsFailedForHost(ctx, tx, hostID, "android", softwareTypeVPP, keys)
		return err
	})
	return users, activities, err
}

func (ds *Datastore) markAllPendingVPPInstallsAsFailedForHost(ctx context.Context, tx sqlx.ExtContext,
	hostID uint, hostPlatform string, softwareType softwareType, keys []hostVPPAppKey,
) (users []*fleet.User, activities []fleet.ActivityDetails, err error) {
	var tableName string
	switch softwareType {
	case softwareTypeInHouseApp:
		tableName = "host_in_house_software_installs"
	case softwareTypeVPP:
		tableName = "host_vpp_software_installs"
	default:
		return nil, nil, ctxerr.New(ctx, fmt.Sprintf("softwareType %s not supported", softwareType))
	}

	var ids []uint
	if softwareType == softwareTypeVPP {
		ids, _, err = lockVPPAppInstallRequests(ctx, tx, keys, pendingVPPAppInstallRequestsForHostQuery, hostID)
		if err != nil {
			return nil, nil, err
		}
		ids, err = vppAppInstallAttemptIDs(ctx, tx, ids, "canceled = 0")
		if err != nil {
			return nil, nil, err
		}
	}

	// The activities returned to the caller are derived solely from failedCmds, which
	// is scoped to still-pending installs (verification_failed_at IS NULL AND
	// verification_at IS NULL AND canceled = 0). This makes the function idempotent for
	// the Android DELETED path: a duplicate Pub/Sub DELETED delivery finds those rows
	// already marked failed, so the SELECT returns an empty set and no duplicate
	// failed-install activities are emitted.
	const loadFailedCmdsStmt = `
SELECT
	command_uuid
FROM
	%s
WHERE
	verification_failed_at IS NULL
	AND verification_at IS NULL
	AND host_id = ?
	AND canceled = 0
`
	var failedCmds []string
	if err := sqlx.SelectContext(ctx, tx, &failedCmds, fmt.Sprintf(loadFailedCmdsStmt, tableName), hostID); err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "load pending vpp install commands for host")
	}

	const installFailStmt = `
UPDATE %s
SET verification_failed_at = CURRENT_TIMESTAMP(6)
WHERE
	verification_failed_at IS NULL
	AND verification_at IS NULL
	AND host_id = ?
`
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(installFailStmt, tableName), hostID); err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "set all vpp install as failed")
	}

	if softwareType == softwareTypeVPP {
		if err := appendVPPAppInstallAttempts(ctx, tx, ids, "failed"); err != nil {
			return nil, nil, err
		}
		if err := refreshVPPAppInstallState(ctx, tx, keys); err != nil {
			return nil, nil, err
		}
	}

	// We want to clear this table out, because otherwise we'll stop future installs from verifying.
	// This is currently ios/ipados-only, but harmless on other platforms and less error-prone than
	// adding a platform check that could become outdated.
	const deleteHostMDMCommandStmt = `DELETE FROM host_mdm_commands WHERE host_id = ? AND command_type = ?`
	if _, err := tx.ExecContext(ctx, deleteHostMDMCommandStmt, hostID, fleet.VerifySoftwareInstallVPPPrefix); err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "delete pending host mdm command records")
	}

	for _, cmd := range failedCmds {
		// NOTE: I don't think we need to check/set the from setup experience
		// field for Apple, as it should not be possible to turn MDM off during setup
		// experience (host is not released).
		var (
			user        *fleet.User
			actAppStore *fleet.ActivityInstalledAppStoreApp
			actInHouse  *fleet.ActivityTypeInstalledSoftware
			err         error
		)
		switch {
		case hostPlatform == "android":
			user, actAppStore, err = ds.getPastActivityDataForAndroidVPPAppInstallDB(ctx, tx, cmd, fleet.SoftwareInstallFailed)
		case softwareType == softwareTypeVPP:
			user, actAppStore, err = ds.getPastActivityDataForVPPAppInstallDB(ctx, tx, &mdm.CommandResults{CommandUUID: cmd, Status: fleet.MDMAppleStatusError})
		case softwareType == softwareTypeInHouseApp:
			user, actInHouse, err = ds.getPastActivityDataForInHouseAppInstallDB(ctx, tx, &mdm.CommandResults{CommandUUID: cmd, Status: fleet.MDMAppleStatusError})
		}
		if err != nil {
			if fleet.IsNotFound(err) {
				// shouldn't happen, but no need to fail
				continue
			}
			return nil, nil, ctxerr.Wrap(ctx, err, "get past activity data for vpp app install")
		}

		// user may be nil if fleet-initiated activity, but the activity itself indicates
		// if a new entry must be made, since users and activities must match in length
		// only one activity should be created per command
		if actAppStore != nil {
			if hostPlatform == "android" {
				// currently, android installs are always during setup experience
				actAppStore.FromSetupExperience = true
			}
			users = append(users, user)
			activities = append(activities, actAppStore)
			if actAppStore.PolicyID != nil {
				err = incrementHostPolicyAutomationRunCountDB(ctx, tx, *actAppStore.PolicyID, actAppStore.HostID, actAppStore, false)
				if err != nil {
					return nil, nil, err
				}
			}
		} else if actInHouse != nil {
			users = append(users, user)
			activities = append(activities, actInHouse)
		}
	}

	return users, activities, nil
}

func (ds *Datastore) GetAndroidAppsInScopeForHost(ctx context.Context, hostID uint) ([]fleet.VPPAppTeam, error) {
	stmt := `
SELECT
	installable_id AS adam_id,
	MIN(vpp_app_team_id) AS id
FROM (
		-- no labels
		SELECT
			0 AS count_installer_labels,
			0 AS count_host_labels,
			0 AS count_host_updated_after_labels,
			vpp_apps_teams.adam_id AS installable_id,
			vpp_apps_teams.id AS vpp_app_team_id
			FROM vpp_apps_teams
			JOIN hosts ON hosts.id = ? AND hosts.team_id <=> vpp_apps_teams.team_id
			LEFT JOIN vpp_app_team_labels ON vpp_app_team_labels.vpp_app_team_id = vpp_apps_teams.id
			WHERE vpp_app_team_labels.id IS NULL AND vpp_apps_teams.platform = 'android'

		UNION

		-- include any
		SELECT
			COUNT(*) AS count_installer_labels,
			COUNT(lm.label_id) AS count_host_labels,
			0 AS count_host_updated_after_labels,
			vpp_apps_teams.adam_id AS installable_id,
			vpp_apps_teams.id AS vpp_app_team_id
		FROM
			vpp_app_team_labels vatl
			LEFT JOIN vpp_apps_teams ON vpp_apps_teams.id = vatl.vpp_app_team_id
			JOIN hosts ON hosts.id = ? AND hosts.team_id <=> vpp_apps_teams.team_id
			LEFT OUTER JOIN label_membership lm ON lm.label_id = vatl.label_id AND lm.host_id = ?
		WHERE vatl.exclude = 0 AND vatl.require_all = 0 AND vpp_apps_teams.platform = 'android'
		GROUP BY vpp_apps_teams.id
		HAVING
			count_installer_labels > 0
			AND count_host_labels > 0

		UNION

		-- exclude any, ignore software that depends on labels created
		-- _after_ the label_updated_at timestamp of the host (because
		-- we don't have results for that label yet, the host may or may
		-- not be a member).
		SELECT
			COUNT(*) AS count_installer_labels,
			COUNT(lm.label_id) AS count_host_labels,
			SUM(
				-- only dynamic labels (membership type 0) need to wait for the host to report label
				-- results; manual and host vitals membership is populated by the server, so it is
				-- known as soon as the label exists.
				CASE WHEN lbl.created_at IS NOT NULL
					AND(lbl.label_membership_type <> 0
						OR(
							SELECT
								label_updated_at FROM hosts
							WHERE
								id = ?) >= lbl.created_at) THEN
					1
				ELSE
					0
				END) AS count_host_updated_after_labels,
			vpp_apps_teams.adam_id AS installable_id,
			vpp_apps_teams.id AS vpp_app_team_id
		FROM
			vpp_app_team_labels vatl
			LEFT JOIN vpp_apps_teams ON vpp_apps_teams.id = vatl.vpp_app_team_id
			JOIN hosts ON hosts.id = ? AND hosts.team_id <=> vpp_apps_teams.team_id
			LEFT OUTER JOIN labels lbl ON lbl.id = vatl.label_id
			LEFT OUTER JOIN label_membership lm ON lm.label_id = vatl.label_id AND lm.host_id = ?
		WHERE vatl.exclude = 1 AND vatl.require_all = 0 AND vpp_apps_teams.platform = 'android'
		GROUP BY vpp_apps_teams.id
		HAVING
			count_installer_labels > 0
			AND count_installer_labels = count_host_updated_after_labels
			AND count_host_labels = 0

		UNION

		-- include all
		SELECT
			COUNT(*) AS count_installer_labels,
			COUNT(lm.label_id) AS count_host_labels,
			0 AS count_host_updated_after_labels,
			vpp_apps_teams.adam_id AS installable_id,
			vpp_apps_teams.id AS vpp_app_team_id
		FROM
			vpp_app_team_labels vatl
			LEFT JOIN vpp_apps_teams ON vpp_apps_teams.id = vatl.vpp_app_team_id
			JOIN hosts ON hosts.id = ? AND hosts.team_id <=> vpp_apps_teams.team_id
			LEFT OUTER JOIN label_membership lm ON lm.label_id = vatl.label_id AND lm.host_id = ?
		WHERE vatl.exclude = 0 AND vatl.require_all = 1 AND vpp_apps_teams.platform = 'android'
		GROUP BY vpp_apps_teams.id
		HAVING
			count_installer_labels > 0
			AND count_host_labels = count_installer_labels
		) t
GROUP BY installable_id
ORDER BY installable_id
	`

	var apps []fleet.VPPAppTeam
	err := sqlx.SelectContext(ctx, ds.reader(ctx), &apps, stmt, hostID, hostID, hostID, hostID, hostID, hostID, hostID, hostID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get in android apps in scope for host")
	}

	return apps, nil
}

func (ds *Datastore) ListAndroidAppsInScopeForHosts(ctx context.Context, hostIDs []uint) (map[uint][]fleet.VPPAppTeam, error) {
	if len(hostIDs) == 0 {
		return nil, nil
	}

	stmt := fmt.Sprintf(`
		SELECT
			h.id AS host_id,
			vat.adam_id,
			MIN(vat.id) AS id
		FROM
			hosts h
			JOIN vpp_apps_teams vat ON vat.team_id <=> h.team_id AND vat.platform = 'android'
		WHERE
			h.id IN (?) AND
			EXISTS (%s)
		GROUP BY h.id, vat.adam_id
		ORDER BY h.id, vat.adam_id
	`, fmt.Sprintf(labelScopedFilter, softwareTypeVPP, "vat.id"))
	query, args, err := sqlx.In(stmt, hostIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build list android apps in scope for hosts query")
	}
	var hostApps []struct {
		HostID uint `db:"host_id"`
		fleet.VPPAppTeam
	}
	err = sqlx.SelectContext(ctx, ds.reader(ctx), &hostApps, query, args...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list android apps in scope for hosts")
	}
	appsByHostID := make(map[uint][]fleet.VPPAppTeam)
	for _, hostApp := range hostApps {
		appsByHostID[hostApp.HostID] = append(appsByHostID[hostApp.HostID], hostApp.VPPAppTeam)
	}
	return appsByHostID, nil
}

func (ds *Datastore) GetVPPAppsToInstallDuringSetupExperience(ctx context.Context, teamID *uint, platform string) ([]fleet.VPPAppTeam, error) {
	stmt := `
SELECT
	id,
	adam_id,
	platform
FROM
	vpp_apps_teams vat
WHERE
	vat.global_or_team_id = ? AND
	vat.platform = ? AND
	vat.install_during_setup = 1
ORDER BY vat.id
`
	var tmID uint
	if teamID != nil {
		tmID = *teamID
	}

	var apps []fleet.VPPAppTeam
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &apps, stmt, tmID, platform); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get VPP apps to install during setup experience")
	}
	return apps, nil
}

type appStoreAppChanges struct {
	Any                bool
	Labels             bool
	InstallDuringSetup bool
}

// hasAppStoreAppChanged reports what changed between incomingApp and existingApp.
// For Android, when the incoming configuration is being cleared, it also rewrites
// incomingApp.Configuration to `{}` so the caller writes the sentinel downstream.
func (ds *Datastore) hasAppStoreAppChanged(ctx context.Context, teamID *uint, incomingApp *fleet.VPPAppTeam, existingApp fleet.VPPAppTeam, isExistingApp bool) (appStoreAppChanges, error) {
	var categoriesChanged, labelsChanged, installDuringSetupChanged, displayNameChanged, configurationChanged, autoUpdateChanged, scriptsChanged bool

	if isExistingApp {
		existingLabels, err := ds.getExistingLabels(ctx, incomingApp.AppTeamID)
		if err != nil {
			return appStoreAppChanges{}, ctxerr.Wrap(ctx, err, "getting existing labels for vpp app")
		}

		labelsChanged = !existingLabels.Equal(incomingApp.ValidatedLabels)

		existingCatIDs, err := ds.getVPPAppTeamCategoryIDs(ctx, incomingApp.AppTeamID)
		if err != nil {
			return appStoreAppChanges{}, ctxerr.Wrap(ctx, err, "getting existing categories for vpp app")
		}

		categoriesChanged = !slices.Equal(existingCatIDs, incomingApp.CategoryIDs)

		existingDisplayName := ptr.ValOrZero(existingApp.DisplayName)
		incomingDisplayName := ptr.ValOrZero(incomingApp.DisplayName)
		displayNameChanged = existingDisplayName != incomingDisplayName

		switch incomingApp.Platform {
		case fleet.AndroidPlatform:
			configurationChanged, err = ds.HasAndroidAppConfigurationChanged(ctx, existingApp.AdamID, ptr.ValOrZero(teamID), &existingApp.AppTeamID, incomingApp.Configuration)
			if err != nil {
				return appStoreAppChanges{}, ctxerr.Wrap(ctx, err, "getting existing configuration for android app")
			}
			// Set configuration to empty if it exists and is provided as null
			if configurationChanged && len(incomingApp.Configuration) == 0 {
				incomingApp.Configuration = json.RawMessage("{}")
			}
		case fleet.IOSPlatform, fleet.IPadOSPlatform, fleet.TVOSPlatform:
			configurationChanged, err = ds.HasVPPAppConfigurationChanged(ctx, incomingApp.Platform, existingApp.AdamID, ptr.ValOrZero(teamID), &existingApp.AppTeamID, incomingApp.Configuration)
			if err != nil {
				return appStoreAppChanges{}, ctxerr.Wrap(ctx, err, "getting existing configuration for vpp app")
			}
		}

		// Compare the maintenance window only when automatic updates are on, the upsert writes it only then
		if incomingApp.AutoUpdateEnabled != nil && *incomingApp.AutoUpdateEnabled != ptr.ValOrZero(existingApp.AutoUpdateEnabled) {
			autoUpdateChanged = true
		}
		if ptr.ValOrZero(incomingApp.AutoUpdateEnabled) &&
			(ptr.ValOrZero(incomingApp.AutoUpdateStartTime) != ptr.ValOrZero(existingApp.AutoUpdateStartTime) ||
				ptr.ValOrZero(incomingApp.AutoUpdateEndTime) != ptr.ValOrZero(existingApp.AutoUpdateEndTime)) {
			autoUpdateChanged = true
		}

		installDuringSetupChanged = incomingApp.InstallDuringSetup != nil &&
			existingApp.InstallDuringSetup != nil &&
			*incomingApp.InstallDuringSetup != *existingApp.InstallDuringSetup

		if incomingApp.Platform == fleet.WindowsPlatform {
			// An empty script or query is stored as none, so nil and empty are equal.
			scriptsChanged = ptr.ValOrZero(incomingApp.InstallScript) != ptr.ValOrZero(existingApp.InstallScript) ||
				ptr.ValOrZero(incomingApp.UninstallScript) != ptr.ValOrZero(existingApp.UninstallScript) ||
				ptr.ValOrZero(incomingApp.PostInstallScript) != ptr.ValOrZero(existingApp.PostInstallScript) ||
				ptr.ValOrZero(incomingApp.PreInstallQuery) != ptr.ValOrZero(existingApp.PreInstallQuery)
		}
	}

	// New app added with setup experience enabled
	if !isExistingApp && incomingApp.InstallDuringSetup != nil && *incomingApp.InstallDuringSetup {
		installDuringSetupChanged = true
	}

	if !isExistingApp || existingApp.VersionName != incomingApp.VersionName || existingApp.SelfService != incomingApp.SelfService || labelsChanged ||
		categoriesChanged || displayNameChanged || configurationChanged || installDuringSetupChanged || autoUpdateChanged || scriptsChanged {
		return appStoreAppChanges{Any: true, Labels: labelsChanged, InstallDuringSetup: installDuringSetupChanged}, nil
	}

	return appStoreAppChanges{}, nil
}

func (ds *Datastore) GetVPPInstallAutomationReasons(ctx context.Context, commandUUID string) (fromAutoUpdate bool, fromConfigurationResend bool, err error) {
	stmt := `
SELECT
	COALESCE(MAX(JSON_EXTRACT(payload, '$.from_auto_update') = 1), 0) AS from_auto_update,
	COALESCE(MAX(JSON_EXTRACT(payload, '$.from_configuration_resend') = 1), 0) AS from_configuration_resend
FROM upcoming_activities
WHERE execution_id = ?
  AND activity_type = 'vpp_app_install'
`
	err = ds.reader(ctx).QueryRowxContext(ctx, stmt, commandUUID).Scan(&fromAutoUpdate, &fromConfigurationResend)
	if err != nil {
		return false, false, ctxerr.Wrap(ctx, err, "get vpp install automation reasons")
	}
	return fromAutoUpdate, fromConfigurationResend, nil
}

func (ds *Datastore) checkSoftwareConflictsForVPPApp(ctx context.Context, tx sqlx.QueryerContext, teamID *uint, teamName string, appID fleet.VPPAppID) error {
	if appID.Platform == fleet.MacOSPlatform || appID.Platform == fleet.WindowsPlatform {
		exists, conflictingTitle, err := ds.checkConflictingSoftwareInstallerForVPPApp(ctx, tx, teamID, appID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "checking if software installer exists")
		}
		if exists {
			return ctxerr.Wrap(ctx, fleet.ConflictError{
				Message: fmt.Sprintf(fleet.CantAddSoftwareConflictMessage,
					conflictingTitle, teamName),
			}, "vpp app conflicts with existing software installer")
		}
	}

	// check if the vpp app conflicts with an existing in-house app
	if fleet.IsAppleMDMOnlyPlatform(string(appID.Platform)) {
		exists, conflictingTitle, err := ds.checkInHouseAppExistsForAdamID(ctx, tx, teamID, appID)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "check if in-house app exists")
		}
		if exists {
			return ctxerr.Wrap(ctx, fleet.ConflictError{
				Message: fmt.Sprintf(fleet.CantAddSoftwareConflictMessage, conflictingTitle, teamName),
			}, "vpp app conflicts with existing in-house app")
		}
	}
	return nil
}

func (ds *Datastore) GetHostVPPInstallByCommandUUID(ctx context.Context, commandUUID string) (*fleet.HostVPPSoftwareInstallLite, error) {
	const stmt = `
	SELECT
	command_uuid,
	host_id,
	retry_count
	FROM host_vpp_software_installs
	WHERE command_uuid = ?`
	var vppSoftwareInstalls []fleet.HostVPPSoftwareInstallLite
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &vppSoftwareInstalls, stmt, commandUUID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get VPP host install")
	}

	// This should not happen, since the command_uuid is unique, but we put it here as a safe guard.
	if len(vppSoftwareInstalls) > 1 {
		return nil, ctxerr.Wrap(ctx, errors.New("multiple VPP software installs found for command UUID"), "get VPP install by command UUID")
	}

	if len(vppSoftwareInstalls) == 0 {
		return nil, nil // Not an error
	}

	return &vppSoftwareInstalls[0], nil
}

func (ds *Datastore) RetryVPPInstall(ctx context.Context, vppInstall *fleet.HostVPPSoftwareInstallLite) error {
	if vppInstall == nil {
		return ctxerr.New(ctx, "vpp install is required for retry")
	}

	return ds.withVPPAppInstallKeyRetry(ctx, func() ([]hostVPPAppKey, error) {
		return discoverVPPAppInstallKeys(ctx, ds.writer(ctx), `SELECT id, host_id, adam_id, platform FROM host_vpp_software_installs WHERE command_uuid = ? AND host_id = ?`,
			vppInstall.InstallCommandUUID, vppInstall.HostID)
	}, func(tx sqlx.ExtContext, keys []hostVPPAppKey) error {
		ids, keys, err := lockVPPAppInstallRequests(ctx, tx, keys,
			`SELECT id, host_id, adam_id, platform FROM host_vpp_software_installs WHERE command_uuid = ? AND host_id = ?`,
			vppInstall.InstallCommandUUID, vppInstall.HostID)
		if err != nil {
			return err
		}
		if err := appendVPPAppInstallAttempts(ctx, tx, ids, "retried"); err != nil {
			return err
		}
		newCommandUUID := uuid.New().String()

		if _, err := tx.ExecContext(ctx, `UPDATE host_vpp_software_installs
			SET command_uuid = ?, retry_count = retry_count + 1, verification_at = NULL, verification_failed_at = NULL
			WHERE command_uuid = ? AND host_id = ?`, newCommandUUID, vppInstall.InstallCommandUUID, vppInstall.HostID); err != nil {
			return ctxerr.Wrap(ctx, err, "updating vpp install with new command uuid")
		}

		if _, err := tx.ExecContext(ctx, `UPDATE upcoming_activities SET execution_id = ? WHERE execution_id = ? AND host_id = ?`, newCommandUUID, vppInstall.InstallCommandUUID, vppInstall.HostID); err != nil {
			return ctxerr.Wrap(ctx, err, "updating upcoming activities with new execution id")
		}

		_, err = tx.ExecContext(ctx, `UPDATE setup_experience_status_results
			SET nano_command_uuid = ?
			WHERE nano_command_uuid = ? AND host_uuid = (SELECT uuid FROM hosts WHERE id = ?)
			AND status NOT IN (?, ?, ?)`,
			newCommandUUID, vppInstall.InstallCommandUUID, vppInstall.HostID,
			fleet.SetupExperienceStatusSuccess, fleet.SetupExperienceStatusFailure, fleet.SetupExperienceStatusCancelled)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "updating setup experience status result with new command uuid")
		}

		if err := refreshVPPAppInstallState(ctx, tx, keys); err != nil {
			return err
		}
		return ds.nanoEnqueueVPPInstall(ctx, tx, vppInstall.HostID, []string{newCommandUUID})
	})
}

// nanoEnqueueVPPInstall is the single fan-in point for every InstallApplication
// command Fleet sends for a VPP iOS / iPadOS / macOS app. All of:
//
//   - manual install from host details > software > library
//   - self-service install
//   - VPP auto-install policy fulfillment
//   - scheduled auto-update (newer App Store version)
//   - setup experience / DEP first-install
//   - retry-on-failure (RetryVPPInstall calls this directly)
//   - admin reinstall
//
// land here via activateNextVPPAppInstallActivity. Configuration is fetched
// and per-host $FLEET_VAR_* substitution is performed inside this function so
// every send path inherits the latest stored config — including the case
// where the app was installed without config and config is added later
// (next activation picks up the change).
func (ds *Datastore) nanoEnqueueVPPInstall(ctx context.Context, tx sqlx.ExtContext, hostID uint, execIDs []string) error {
	// sanity-check that there's something to activate
	if len(execIDs) == 0 {
		return nil
	}

	// is_user_enrollment must reflect the actual MDM enrollment channel, NOT
	// host_mdm.is_personal_enrollment: the latter is also set for
	// manual-profile BYOD, which is device-channel and must install
	// device-scoped like company-owned manual. Only Account-Driven User
	// Enrollment (ADUE) is user-scoped, and its primary enrollment row
	// (id = host UUID) has type 'User Enrollment (Device)' — every other
	// device-channel enrollment is 'Device'. See #48879.
	const getHostUUIDStmt = `
SELECT
	h.uuid,
	h.platform,
	h.team_id,
	h.hardware_serial,
	COALESCE((
		SELECT 1 FROM nano_enrollments ne
		WHERE ne.id = h.uuid AND ne.type = 'User Enrollment (Device)' AND ne.enabled = 1
		LIMIT 1
	), 0) AS is_user_enrollment
FROM
	hosts h
WHERE
	h.id = ?
`
	var hostData struct {
		UUID             string `db:"uuid"`
		Platform         string `db:"platform"`
		TeamID           *uint  `db:"team_id"`
		HardwareSerial   string `db:"hardware_serial"`
		IsUserEnrollment bool   `db:"is_user_enrollment"`
	}
	if err := sqlx.GetContext(ctx, tx, &hostData, getHostUUIDStmt, hostID); err != nil {
		return ctxerr.Wrap(ctx, err, "get host info for vpp install")
	}

	// Pull the (execution_id, adam_id, platform) tuples for the pending
	// activations on this host so we can build per-app commands in Go and
	// inject the managed-app-configuration dict of the version being installed.
	const pendingStmt = `
SELECT
	ua.execution_id,
	vaua.adam_id,
	vaua.platform,
	-- use the install's version when it's on the host's fleet, else the first-added version there, such as for installs of a deleted version or from another fleet
	(
		SELECT vat_fleet.id FROM vpp_apps_teams vat_fleet
		WHERE vat_fleet.adam_id = vaua.adam_id AND vat_fleet.platform = vaua.platform AND vat_fleet.global_or_team_id = ?
		ORDER BY vat_fleet.id <=> vaua.vpp_app_team_id DESC, vat_fleet.id
		LIMIT 1
	) AS vpp_app_team_id
FROM
	upcoming_activities ua
	INNER JOIN vpp_app_upcoming_activities vaua
		ON vaua.upcoming_activity_id = ua.id
WHERE
	ua.host_id = ? AND ua.execution_id IN (?)
`
	type vppPending struct {
		ExecutionID  string `db:"execution_id"`
		AdamID       string `db:"adam_id"`
		Platform     string `db:"platform"`
		VPPAppTeamID *uint  `db:"vpp_app_team_id"`
	}
	stmt, args, err := sqlx.In(pendingStmt, ptr.ValOrZero(hostData.TeamID), hostID, execIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "prepare pending vpp install lookup")
	}
	var pending []vppPending
	if err := sqlx.SelectContext(ctx, tx, &pending, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "list pending vpp installs")
	}
	if len(pending) == 0 {
		return nil
	}

	// Fetch managed configurations in bulk by the version being installed.
	// Only iOS / iPadOS get a Configuration dict; macOS VPP installs always
	// drop the field at the builder level (and we don't even bother fetching).
	var vppAppTeamIDs []uint
	for _, p := range pending {
		if p.VPPAppTeamID != nil && fleet.IsAppleMDMOnlyPlatform(p.Platform) {
			vppAppTeamIDs = append(vppAppTeamIDs, *p.VPPAppTeamID)
		}
	}
	configsByVPPAppTeamID, err := ds.BulkGetVPPAppConfigurationsTx(ctx, tx, vppAppTeamIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "bulk get vpp app configurations for install")
	}

	// Build the InstallApplication plist for each pending activation, then do
	// one batch INSERT into nano_commands. Per-host, per-app build is required
	// so the Configuration dict (which varies by team / adam_id) can be
	// inlined and per-host $FLEET_VAR_* tokens can be substituted.
	subHost := apple_mdm.AppConfigSubstitutionHost{
		HostID:         hostID,
		UUID:           hostData.UUID,
		HardwareSerial: hostData.HardwareSerial,
		Platform:       hostData.Platform,
	}
	insValues := make([]string, 0, len(pending))
	insArgs := make([]any, 0, len(pending)*4)
	for _, p := range pending {
		var cfg []byte
		if p.VPPAppTeamID != nil {
			cfg = configsByVPPAppTeamID[*p.VPPAppTeamID]
		}
		if len(cfg) > 0 {
			substituted, err := apple_mdm.SubstituteFleetVarsInAppConfig(ctx, ds, cfg, subHost)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "substitute fleet variables in vpp app configuration")
			}
			cfg = substituted
		}
		cmdBytes, err := apple_mdm.BuildInstallApplicationCommand(apple_mdm.InstallApplicationParams{
			CommandUUID:      p.ExecutionID,
			HostPlatform:     hostData.Platform,
			ITunesStoreID:    p.AdamID,
			Configuration:    cfg,
			IsUserEnrollment: hostData.IsUserEnrollment,
		})
		if err != nil {
			return ctxerr.Wrap(ctx, err, "build InstallApplication command for vpp app")
		}
		insValues = append(insValues, "(?, 'InstallApplication', ?, ?)")
		insArgs = append(insArgs, p.ExecutionID, string(cmdBytes), mdm.CommandSubtypeNone)
	}
	insCmdStmt := `INSERT INTO nano_commands (command_uuid, request_type, command, subtype) VALUES ` +
		strings.Join(insValues, ", ")
	if _, err := tx.ExecContext(ctx, insCmdStmt, insArgs...); err != nil {
		return ctxerr.Wrap(ctx, err, "insert nano commands")
	}

	const insNanoQueueStmt = `
INSERT INTO
	nano_enrollment_queue
(id, command_uuid, created_at)
SELECT
	?,
	execution_id,
	-- distinct, forward-dated timestamps: nanomdm orders the queue by
	-- created_at alone, and one statement's rows would otherwise tie on the
	-- column default and be served in arbitrary order
	NOW(6) + INTERVAL ROW_NUMBER() OVER (ORDER BY priority DESC, created_at ASC, id ASC) MICROSECOND
FROM
	upcoming_activities
WHERE
	host_id = ? AND
	execution_id IN (?)
ORDER BY
	priority DESC, created_at ASC
`

	// enqueue the nano command in the nano queue
	stmt, args, err = sqlx.In(insNanoQueueStmt, hostData.UUID, hostID, execIDs)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "prepare insert nano queue")
	}
	if _, err := tx.ExecContext(ctx, stmt, args...); err != nil {
		return ctxerr.Wrap(ctx, err, "insert nano queue")
	}

	if ds.pusher == nil {
		return nil
	}
	switch v := tx.(type) {
	case platform_mysql.WrappedExtContext:
		// we wrap the APNs Push here, as activate next upcoming is called from many sites
		// and it's racy to ping before we have committed the transaction.
		v.AddOnCommitHook(func() {
			if _, err := ds.pusher.Push(ctx, []string{hostData.UUID}); err != nil {
				ds.logger.ErrorContext(ctx, "failed to send push notification", "err", err, "hostID", hostID, "hostUUID", hostData.UUID)
			}
		})
	case *sqlx.DB:
		// We are not in a transaction but rather just auto-commit mode, fire the push immediately.
		if _, err := ds.pusher.Push(ctx, []string{hostData.UUID}); err != nil {
			ds.logger.ErrorContext(ctx, "failed to send push notification", "err", err, "hostID", hostID, "hostUUID", hostData.UUID)
		}
	}
	return nil
}

func (ds *Datastore) CheckAndroidWebAppNameExistsOnTeam(ctx context.Context, teamID *uint, name string, excludeAdamID string) (bool, error) {
	globalOrTeamID := ptr.ValOrZero(teamID)
	var exists bool
	err := sqlx.GetContext(ctx, ds.reader(ctx), &exists, `
SELECT EXISTS(
    SELECT 1 FROM vpp_apps va
    JOIN vpp_apps_teams vat ON va.adam_id = vat.adam_id AND va.platform = vat.platform
    WHERE va.name = ?
      AND va.adam_id LIKE ?
      AND va.adam_id != ?
      AND va.platform = 'android'
      AND vat.global_or_team_id = ?
)`, name, fleet.AndroidWebAppPrefix+"%", excludeAdamID, globalOrTeamID)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "checking android web app name exists on team")
	}
	return exists, nil
}

func (ds *Datastore) HasVPPAppConfigurationChanged(ctx context.Context, platform fleet.InstallableDevicePlatform, adamID string, teamID uint, vppAppTeamID *uint, newConfig []byte) (bool, error) {
	stmt := `
SELECT
	COALESCE(BINARY COALESCE(?, '') != configuration, ?) AS has_changed
FROM
	vpp_apps_teams
WHERE
	adam_id = ? AND
	global_or_team_id = ? AND
	platform = ?
`

	args := []any{newConfig, len(newConfig) > 0, adamID, teamID, platform}
	if vppAppTeamID != nil {
		stmt += ` AND id = ?`
		args = append(args, *vppAppTeamID)
	}
	stmt += ` ORDER BY id LIMIT 1`

	var hasChanged bool
	err := sqlx.GetContext(ctx, ds.reader(ctx), &hasChanged, stmt, args...)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return len(newConfig) > 0, nil
		}
		return false, ctxerr.Wrap(ctx, err, "compare vpp app configuration")
	}
	return hasChanged, nil
}

func (ds *Datastore) GetVPPAppConfiguration(ctx context.Context, vppAppTeamID uint) ([]byte, error) {
	const stmt = `SELECT configuration FROM vpp_apps_teams WHERE id = ?`

	var config []byte
	err := sqlx.GetContext(ctx, ds.reader(ctx), &config, stmt, vppAppTeamID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ctxerr.Wrap(ctx, notFound("VPPAppConfiguration"))
		}
		return nil, ctxerr.Wrap(ctx, err, "get vpp app configuration")
	}
	if config == nil {
		return nil, ctxerr.Wrap(ctx, notFound("VPPAppConfiguration"))
	}

	return config, nil
}

func (ds *Datastore) BulkGetVPPAppConfigurations(ctx context.Context, vppAppTeamIDs []uint) (map[uint][]byte, error) {
	return ds.bulkGetVPPAppConfigurations(ctx, ds.reader(ctx), vppAppTeamIDs)
}

func (ds *Datastore) BulkGetVPPAppConfigurationsTx(ctx context.Context, tx sqlx.QueryerContext, vppAppTeamIDs []uint) (map[uint][]byte, error) {
	return ds.bulkGetVPPAppConfigurations(ctx, tx, vppAppTeamIDs)
}

func (ds *Datastore) bulkGetVPPAppConfigurations(ctx context.Context, q sqlx.QueryerContext, vppAppTeamIDs []uint) (map[uint][]byte, error) {
	if len(vppAppTeamIDs) == 0 {
		return nil, nil
	}

	const bulkGetStmt = `
SELECT
	vat.id,
	vat.configuration
FROM vpp_apps_teams vat
WHERE vat.id IN (?) AND vat.configuration IS NOT NULL
`

	stmt, args, err := sqlx.In(bulkGetStmt, vppAppTeamIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "building bulk get vpp app configurations query")
	}

	var configs []*struct {
		ID            uint   `db:"id"`
		Configuration []byte `db:"configuration"`
	}
	err = sqlx.SelectContext(ctx, q, &configs, stmt, args...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "bulk get vpp app configurations")
	}

	m := make(map[uint][]byte, len(configs))
	for _, c := range configs {
		m[c.ID] = c.Configuration
	}
	return m, nil
}

func (ds *Datastore) updateVPPAppConfigurationTx(ctx context.Context, tx sqlx.ExtContext, vppAppTeamID uint, config []byte) error {
	if err := fleet.ValidateAppleAppConfiguration(config); err != nil {
		return ctxerr.Wrap(ctx, err, "validating vpp app configuration")
	}

	var storedConfig []byte
	err := sqlx.GetContext(ctx, tx, &storedConfig, `SELECT configuration FROM vpp_apps_teams WHERE id = ?`, vppAppTeamID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "get stored vpp app configuration")
	}
	if bytes.Equal(storedConfig, config) {
		return nil
	}

	_, err = tx.ExecContext(ctx, `UPDATE vpp_apps_teams SET configuration = ?, configuration_updated_at = NOW(6) WHERE id = ?`, config, vppAppTeamID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "updateVPPAppConfiguration")
	}
	err = setAppConfigVariableAssociations(ctx, tx, vppAppTeamID, config)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "setting vpp app configuration variable associations")
	}
	return nil
}

func (ds *Datastore) GetAppStoreAppVersionCount(ctx context.Context, teamID *uint, appID fleet.VPPAppID, versionName string) (uint, bool, error) {
	// Compare the name in SQL so the column collation decides which names match, the same way the unique key on the name does
	var versionCount uint
	var versionNameExists bool
	err := ds.reader(ctx).QueryRowxContext(ctx,
		`SELECT COUNT(*), COALESCE(MAX(name = ?), 0) FROM vpp_apps_teams WHERE global_or_team_id = ? AND adam_id = ? AND platform = ?`,
		versionName, ptr.ValOrZero(teamID), appID.AdamID, appID.Platform).Scan(&versionCount, &versionNameExists)
	if err != nil {
		return 0, false, ctxerr.Wrap(ctx, err, "get vpp app version count")
	}
	return versionCount, versionNameExists, nil
}

// GetDuplicateStringGroupsUnderCollation returns groups of strings from values that are duplicates under the utf8mb4_unicode_ci collation,
// as the indices of the strings in values, one group per set of duplicates. Strings longer than 255 characters are never in a group.
func (ds *Datastore) GetDuplicateStringGroupsUnderCollation(ctx context.Context, values []string) ([]fleet.DuplicateStringGroup, error) {
	valuesJSON, err := json.Marshal(values)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "marshal values")
	}

	// Turn the JSON array into one row per string: '$[*]' reads each array element, PATH '$' reads the element itself,
	// and FOR ORDINALITY numbers the rows from 1, so subtract 1 to get the index in values. A string too long for the column is read
	// as NULL, so skip NULLs, or all such strings would group together.
	var groupsJSON []string
	err = sqlx.SelectContext(ctx, ds.reader(ctx), &groupsJSON, `
SELECT JSON_ARRAYAGG(jt.value_index - 1)
FROM JSON_TABLE(?, '$[*]' COLUMNS (
	value_index FOR ORDINALITY,
	value VARCHAR(255) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci PATH '$'
)) jt
WHERE jt.value IS NOT NULL
GROUP BY jt.value
HAVING COUNT(*) > 1
ORDER BY MIN(jt.value_index)`, valuesJSON)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get duplicate string groups")
	}

	groups := make([]fleet.DuplicateStringGroup, 0, len(groupsJSON))
	for _, groupJSON := range groupsJSON {
		var group fleet.DuplicateStringGroup
		err = json.Unmarshal([]byte(groupJSON), &group.Indices)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "unmarshal duplicate string group")
		}
		// Sort the indices, JSON_ARRAYAGG doesn't keep the input order
		slices.Sort(group.Indices)
		groups = append(groups, group)
	}
	return groups, nil
}

func (ds *Datastore) GetAppStoreAppVersionIDsFromSpecificVersion(ctx context.Context, vppAppTeamID uint) ([]uint, error) {
	const stmt = `
SELECT
	other_vat.id
FROM
	vpp_apps_teams vat
	JOIN vpp_apps_teams other_vat ON other_vat.adam_id = vat.adam_id AND other_vat.platform = vat.platform
		AND other_vat.global_or_team_id = vat.global_or_team_id
WHERE
	vat.id = ?
ORDER BY other_vat.id
`
	var versionIDs []uint
	err := sqlx.SelectContext(ctx, ds.writer(ctx), &versionIDs, stmt, vppAppTeamID)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get app store app version ids")
	}
	return versionIDs, nil
}

func (ds *Datastore) GetAppStoreAppVersionsByFleetAndTitle(ctx context.Context, platforms []fleet.InstallableDevicePlatform) (fleet.AppStoreAppVersionsByFleetAndTitleID, error) {
	const stmt = `
SELECT
	vat.global_or_team_id,
	va.title_id,
	vat.adam_id,
	vat.platform,
	vat.id AS vpp_apps_teams_id,
	vat.vpp_token_id,
	vat.configuration_updated_at,
	EXISTS (SELECT 1 FROM vpp_app_team_labels vatl WHERE vatl.vpp_app_team_id = vat.id) AS has_labels
FROM
	vpp_apps_teams vat
	JOIN vpp_apps va ON va.adam_id = vat.adam_id AND va.platform = vat.platform
WHERE
	vat.platform IN (?)
ORDER BY vat.id
`
	query, args, err := sqlx.In(stmt, platforms)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build get app store app versions by fleet and title query")
	}
	var versions []struct {
		FleetID uint `db:"global_or_team_id"`
		TitleID uint `db:"title_id"`
		fleet.VPPAppStoreApp
	}
	err = sqlx.SelectContext(ctx, ds.reader(ctx), &versions, query, args...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get app store app versions by fleet and title")
	}
	versionsByTitleIDByFleetID := make(fleet.AppStoreAppVersionsByFleetAndTitleID)
	if len(versions) == 0 {
		return versionsByTitleIDByFleetID, nil
	}

	versionIDs := make([]uint, 0, len(versions))
	for _, version := range versions {
		versionIDs = append(versionIDs, version.VPPAppsTeamsID)
	}
	configurationByVersionID, err := ds.BulkGetVPPAppConfigurations(ctx, versionIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get app store app version configurations")
	}

	for i := range versions {
		version := &versions[i].VPPAppStoreApp
		version.Configuration = configurationByVersionID[version.VPPAppsTeamsID]
		fleetID := versions[i].FleetID
		titleID := versions[i].TitleID
		if versionsByTitleIDByFleetID[fleetID] == nil {
			versionsByTitleIDByFleetID[fleetID] = make(map[uint][]*fleet.VPPAppStoreApp)
		}
		versionsByTitleIDByFleetID[fleetID][titleID] = append(versionsByTitleIDByFleetID[fleetID][titleID], version)
	}
	return versionsByTitleIDByFleetID, nil
}

// Apps missing from a host's inventory have nothing to configure, so only read installs of apps the host has in inventory
const hostAppStoreAppInstallVersionsQuery = `
SELECT
	app.title_id,
	h.id AS host_id,
	latest.vpp_app_team_id,
	latest.created_at,
	latest.needs_resend
FROM
	hosts h
	-- iOS and iPadOS apps are separate titles, so pair each host only with the fleet's apps of its own platform
	JOIN (
		SELECT DISTINCT va.title_id, va.adam_id, va.platform
		FROM
			vpp_apps_teams vat
			JOIN vpp_apps va ON va.adam_id = vat.adam_id AND va.platform = vat.platform
		WHERE vat.global_or_team_id = ? AND vat.platform IN (?)
	) app ON app.platform = h.platform
	-- canceled and failed installs didn't change the app on the host, so read the latest install that wasn't either
	JOIN LATERAL (
		SELECT hvsi.vpp_app_team_id, hvsi.created_at, hvsi.needs_resend
		FROM host_vpp_app_installs state FORCE INDEX (PRIMARY)
		STRAIGHT_JOIN host_vpp_software_installs hvsi FORCE INDEX (PRIMARY) ON hvsi.id = state.unfailed_install_id
		WHERE
			state.host_id = h.id AND
			state.adam_id = app.adam_id AND
			state.platform = app.platform
		ORDER BY hvsi.created_at DESC, hvsi.id DESC
		LIMIT 1
	) latest ON TRUE
WHERE
	h.id IN (?) AND
	h.team_id <=> ? AND
	EXISTS (
		SELECT 1
		FROM
			host_software hs
			JOIN software s ON s.id = hs.software_id
		WHERE
			hs.host_id = h.id AND
			s.title_id = app.title_id
	)
`

func (ds *Datastore) ListHostAppStoreAppInstallVersions(ctx context.Context, fleetID uint, hostIDs []uint, platforms []fleet.InstallableDevicePlatform) (map[uint]map[uint]fleet.HostVPPInstallWithUpcoming, error) {
	installByHostIDByTitleID := make(map[uint]map[uint]fleet.HostVPPInstallWithUpcoming)
	if len(hostIDs) == 0 {
		return installByHostIDByTitleID, nil
	}

	latestInstallsQuery, latestInstallsArgs, err := sqlx.In(hostAppStoreAppInstallVersionsQuery, fleetID, platforms, hostIDs, ptr.UintOrNilIfZero(fleetID))
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build list host app store app install versions query")
	}

	// Only the newest upcoming install of an app matters, so read them oldest first and let the loop below keep the last one
	const upcomingInstallsStmt = `
SELECT
	va.title_id,
	ua.host_id,
	vaua.vpp_app_team_id AS upcoming_vpp_app_team_id
FROM
	upcoming_activities ua
	JOIN vpp_app_upcoming_activities vaua ON vaua.upcoming_activity_id = ua.id
	JOIN vpp_apps va ON va.adam_id = vaua.adam_id AND va.platform = vaua.platform
WHERE
	ua.host_id IN (?) AND
	ua.activated_at IS NULL
ORDER BY ua.created_at, ua.id
`
	upcomingInstallsQuery, upcomingInstallsArgs, err := sqlx.In(upcomingInstallsStmt, hostIDs)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build list host app store app upcoming installs query")
	}

	var latestInstalls []struct {
		TitleID uint `db:"title_id"`
		fleet.HostVPPSoftwareInstall
	}
	var upcomingInstalls []struct {
		TitleID uint `db:"title_id"`
		fleet.HostVPPInstallWithUpcoming
	}
	// An install activated between two separate reads would show up as neither upcoming nor installed and be sent again, so read
	// both in one read-only transaction that sees a single snapshot
	err = ds.withReadTx(ctx, func(tx platform_mysql.DBReadTx) error {
		err := sqlx.SelectContext(ctx, tx, &latestInstalls, latestInstallsQuery, latestInstallsArgs...)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "list host app store app install versions")
		}
		err = sqlx.SelectContext(ctx, tx, &upcomingInstalls, upcomingInstallsQuery, upcomingInstallsArgs...)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "list host app store app upcoming installs")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	for _, latestInstall := range latestInstalls {
		if installByHostIDByTitleID[latestInstall.TitleID] == nil {
			installByHostIDByTitleID[latestInstall.TitleID] = make(map[uint]fleet.HostVPPInstallWithUpcoming)
		}
		installByHostIDByTitleID[latestInstall.TitleID][latestInstall.HostID] = fleet.HostVPPInstallWithUpcoming{
			HostVPPSoftwareInstall: latestInstall.HostVPPSoftwareInstall,
		}
	}
	// Return a queued install from upcoming activities if one exists, to avoid requeuing the same app version
	for _, upcomingInstall := range upcomingInstalls {
		latestInstall, hasInstall := installByHostIDByTitleID[upcomingInstall.TitleID][upcomingInstall.HostID]
		if !hasInstall {
			continue
		}
		latestInstall.UpcomingVPPAppTeamID = upcomingInstall.UpcomingVPPAppTeamID
		installByHostIDByTitleID[upcomingInstall.TitleID][upcomingInstall.HostID] = latestInstall
	}
	return installByHostIDByTitleID, nil
}

func (ds *Datastore) ListIOSAndIPadOSMDMHostsAfterID(ctx context.Context, afterHostID uint, limit int) ([]*fleet.Host, error) {
	const stmt = `
SELECT
	h.id,
	h.uuid,
	h.hardware_serial,
	h.platform,
	h.team_id
FROM
	hosts h
WHERE
	h.id > ? AND
	h.platform IN ('ios', 'ipados', 'tvos') AND
	EXISTS (
		SELECT 1 FROM nano_enrollments ne
		WHERE ne.id = h.uuid AND ne.enabled = 1 AND ne.type IN ('Device', 'User Enrollment (Device)')
	)
ORDER BY h.id
LIMIT ?
`
	var hosts []*fleet.Host
	err := sqlx.SelectContext(ctx, ds.reader(ctx), &hosts, stmt, afterHostID, limit)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "list iOS and iPadOS MDM hosts after id")
	}
	return hosts, nil
}

// GetAppStoreAppConfigurationReconcileCursor returns 0 since the bare mysql.Datastore has no place to keep the cursor, the
// mysqlredis wrapper keeps it in Redis.
func (ds *Datastore) GetAppStoreAppConfigurationReconcileCursor(_ context.Context) (uint, error) {
	return 0, nil
}

// SetAppStoreAppConfigurationReconcileCursor does nothing since the bare mysql.Datastore has no place to keep the cursor, the
// mysqlredis wrapper keeps it in Redis.
func (ds *Datastore) SetAppStoreAppConfigurationReconcileCursor(_ context.Context, _ uint) error {
	return nil
}

func (ds *Datastore) GetHostIDsWithRecentFailedVPPAppInstall(ctx context.Context, vppAppTeamID uint, since time.Time, hostIDs []uint) (map[uint]struct{}, error) {
	if len(hostIDs) == 0 {
		return map[uint]struct{}{}, nil
	}

	const stmt = `
SELECT DISTINCT
	hvsi.host_id
FROM
	host_vpp_software_installs hvsi
WHERE
	hvsi.host_id IN (?) AND
	hvsi.vpp_app_team_id = ? AND
	hvsi.canceled = 0 AND
	hvsi.created_at >= ? AND
	hvsi.verification_failed_at IS NOT NULL
`
	query, args, err := sqlx.In(stmt, hostIDs, vppAppTeamID, since)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "build hosts with recent failed vpp app install query")
	}
	var failedHostIDs []uint
	err = sqlx.SelectContext(ctx, ds.reader(ctx), &failedHostIDs, query, args...)
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get hosts with recent failed vpp app install")
	}

	hostIDSet := make(map[uint]struct{}, len(failedHostIDs))
	for _, hostID := range failedHostIDs {
		hostIDSet[hostID] = struct{}{}
	}
	return hostIDSet, nil
}
