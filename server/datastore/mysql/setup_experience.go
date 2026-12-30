package mysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/jmoiron/sqlx"
)

// windowsFreshEnrollmentWindow is how recently the most recent mdm_windows_enrollments row must have
// been created for a Windows host whose last_enrolled_at is >24h old to still be treated as freshly
// re-enrolling. Sized to cover the gap between orbit/enroll and osquery's directIngestMDMDeviceIDWindows
// linking host_uuid, plus typical jitter.
const windowsFreshEnrollmentWindow = 5 * time.Minute

// setupExperienceGatingPolicyClause narrows the policies whose install-software automation points at a Windows/Linux
// setup-experience software item's installer (callers constrain p.software_installer_id to that installer) to the ones that
// gate it: everything except patch policies. A patch policy's query passes when the app is absent (nothing outdated to find),
// so a pass can't be read as "installed and up to date" and would skip the install on a fresh host. Requires the policies
// table to be aliased as `p`.
const setupExperienceGatingPolicyClause = `p.type != '` + fleet.PolicyTypePatch + `'`

// setupExperienceStoreOnlyPlatform reports whether a platform's setup-experience
// software comes exclusively from an app store (VPP or Google Play). These
// platforms have no uploaded-installer path.
func setupExperienceStoreOnlyPlatform(platform string) bool {
	switch platform {
	case string(fleet.IOSPlatform), string(fleet.IPadOSPlatform), string(fleet.TVOSPlatform), string(fleet.AndroidPlatform):
		return true
	}
	return false
}

// setupExperienceSupportsStoreApps reports whether a platform can have store
// apps in its setup experience at all. macOS and Windows additionally support installers.
func setupExperienceSupportsStoreApps(platform string) bool {
	return platform == string(fleet.MacOSPlatform) || platform == string(fleet.WindowsPlatform) || setupExperienceStoreOnlyPlatform(platform)
}

func (ds *Datastore) EnqueueSetupExperienceItems(ctx context.Context, hostPlatform, hostPlatformLike, hostUUID string, teamID uint) (bool, error) {
	return ds.enqueueSetupExperienceItems(ctx, hostPlatform, hostPlatformLike, hostUUID, teamID, false)
}

func (ds *Datastore) ResetSetupExperienceItemsAfterFailure(ctx context.Context, hostPlatform, hostPlatformLike, hostUUID string, teamID uint) (bool, error) {
	return ds.enqueueSetupExperienceItems(ctx, hostPlatform, hostPlatformLike, hostUUID, teamID, true)
}

func (ds *Datastore) enqueueSetupExperienceItems(ctx context.Context, hostPlatform, hostPlatformLike, hostUUID string, teamID uint, resetFailedSetupSteps bool) (bool, error) {
	// NOTE: there are 3 different "platform" values in play here: host platform,
	// host platform-like and fleet-platform-like.
	//
	// The host platform is the most specific, e.g. "darwin", "windows", "ios",
	// "ubuntu", "arch", "fedora", etc.
	//
	// Platform-like is the "generic platform" to which the specific platform belongs,
	// e.g. "debian" for "ubuntu", "rhel" for "fedora", etc. For Apple or Windows, it
	// is typically the same as platform. It may be empty in some cases (e.g. for "arch"
	// as it doesn't have a "ID_LIKE" set in /etc/os-release by default, but also "ios").
	//
	// Fleet-platform-like is the even-more-generic platform, and is implemented in
	// fleet.PlatformFromHost: "windows", "darwin", "linux", "ios", etc.
	//
	// So for many platforms, all three are the same, but for linux distros, those can be
	// 3 different values. There is no harm - at least in this function - in filling
	// hostPlatformLike to hostPlatform if it is empty (e.g. for "ios" or "arch").
	//
	// From my tests enrolling such hosts, results are:
	// - host platform - host platform like - fleet platform like -
	//   ios             <empty>              ios
	//   darwin          darwin               darwin
	//   arch            <empty>              linux
	//   ubuntu          debian               linux
	//   windows         windows              windows
	if hostPlatformLike == "" {
		hostPlatformLike = hostPlatform
	}

	if hostPlatformLike != "darwin" && !fleet.IsAppleMDMOnlyPlatform(hostPlatformLike) {
		// Find the host with the given UUID and platform. If it's already been enrolled for > the cutoff,
		// don't enqueue any items. This handles the edge case where an enrolled host upgrades from an
		// Orbit version that didn't support setup experience to one that does.
		// See https://github.com/fleetdm/fleet/issues/35717
		// Match either osquery_host_id or uuid because the hostUUID parameter comes from
		// fleet.HostUUIDForSetupExperience, which on Windows/Linux resolves to OsqueryHostID and on
		// Apple platforms to host.UUID. Without the OR, the lookup misses Windows/Linux hosts when
		// OsqueryHostID and the Fleet host UUID differ (default osquery host_identifier modes).
		stmtHost := `
		SELECT
			last_enrolled_at
		FROM
			hosts
		WHERE (osquery_host_id = ? OR uuid = ?) AND platform = ?
		`
		var lastEnrolledAt sql.NullTime
		if err := sqlx.GetContext(ctx, ds.reader(ctx), &lastEnrolledAt, stmtHost, hostUUID, hostUUID, hostPlatform); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				// This shouldn't happen but we don't check for it elsewhere,
				// so we'll log a warning and continue.
				ds.logger.WarnContext(ctx, "Host not found while enqueueing setup experience items", "host_uuid", hostUUID, "platform_like", hostPlatformLike, "platform", hostPlatform)
			} else {
				return false, ctxerr.Wrap(ctx, err, "finding host for enqueueing setup experience items")
			}
		}
		// If the host was enrolled more than 24 hours ago, don't enqueue any items.
		// Note: if the last enroll date is our "zero date" (1/1/2000), treat it as if it's never enrolled.
		if lastEnrolledAt.Valid && lastEnrolledAt.Time.Before(time.Now().Add(-24*time.Hour)) && lastEnrolledAt.Time.After(time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC)) {
			// On Windows, the 24h-old-host guard races with last_enrolled_at when a previously-enrolled
			// device re-enrolls (Autopilot wipe, Entra OOBE on a recycled VM, BYOD reconnect, etc.). Orbit
			// calls SetupExperienceInit shortly after orbit/enroll, before EnrollOrbit's last_enrolled_at
			// update has committed, so the host's last_enrolled_at still reflects the prior enrollment and
			// looks "old" even though this IS a fresh enrollment we want to run setup-experience for.
			//
			// Fall back to mdm_windows_enrollments to detect a genuine re-enrollment. Two signals work:
			//   1. awaiting_configuration in Pending/Active: device is actively in ESP. Covers re-Autopilot
			//      and re-Entra-OOBE.
			//   2. mdm_windows_enrollments.created_at within the last few minutes: a fresh MDM enrollment
			//      row was just inserted. Covers BYOD (which never enters awaiting_configuration) plus the
			//      OOBE cases above as a belt-and-suspenders fallback.
			//
			// The original #35717 protection (skip setup-experience for a fleetd upgrade on a long-running
			// host) is preserved: a fleetd MSI upgrade doesn't create a new mdm_windows_enrollments row, so
			// neither lookup finds a fresh row.
			//
			// hostUUID here comes from fleet.HostUUIDForSetupExperience, which on Windows resolves to
			// OsqueryHostID. Match either identifier on the hosts side so the lookup works regardless of
			// the osquery host_identifier mode.
			if hostPlatform == "windows" {
				var mdmState struct {
					AwaitingConfiguration fleet.WindowsMDMAwaitingConfiguration `db:"awaiting_configuration"`
					CreatedAt             time.Time                             `db:"created_at"`
				}
				// Primary lookup: JOIN by mwe.host_uuid (the populated link).
				stmtByHostUUID := `
				SELECT mwe.awaiting_configuration, mwe.created_at
				FROM mdm_windows_enrollments mwe
				JOIN hosts h ON mwe.host_uuid = h.uuid
				WHERE (h.osquery_host_id = ? OR h.uuid = ?) AND h.platform = 'windows'
				ORDER BY mwe.created_at DESC, mwe.id DESC
				LIMIT 1
				`
				found := false
				if err := sqlx.GetContext(ctx, ds.reader(ctx), &mdmState, stmtByHostUUID, hostUUID, hostUUID); err != nil && !errors.Is(err, sql.ErrNoRows) {
					return false, ctxerr.Wrap(ctx, err, "checking windows mdm enrollment state by host_uuid for setup experience age guard")
				} else if err == nil {
					found = true
				}
				// Secondary lookup: JOIN by device_name = computer_name. Only needed when the primary
				// link is not yet populated, which is the BYOD-before-osquery-ingest case.
				//
				// Cross-host collision protection: also constrain on mwe.host_uuid so we reject rows
				// already linked to a different host (e.g. another device on the network shares a Windows
				// computer name and has finished osquery ingest). A residual
				// edge case is two hosts sharing the same computer_name both freshly enrolling within the
				// 5-minute window with neither linked yet. Follow-up bug: https://github.com/fleetdm/fleet/issues/45380
				if !found {
					stmtByName := `
					SELECT mwe.awaiting_configuration, mwe.created_at
					FROM mdm_windows_enrollments mwe
					JOIN hosts h ON mwe.device_name = h.computer_name
					WHERE (h.osquery_host_id = ? OR h.uuid = ?)
					  AND h.platform = 'windows'
					  AND h.computer_name <> ''
					  AND (mwe.host_uuid = h.uuid OR mwe.host_uuid = '')
					ORDER BY mwe.created_at DESC, mwe.id DESC
					LIMIT 1
					`
					if err := sqlx.GetContext(ctx, ds.reader(ctx), &mdmState, stmtByName, hostUUID, hostUUID); err != nil && !errors.Is(err, sql.ErrNoRows) {
						return false, ctxerr.Wrap(ctx, err, "checking windows mdm enrollment state by device_name for setup experience age guard")
					} else if err == nil {
						found = true
					}
				}
				// A zero-touch host enrolls during Windows setup and can wait days at the sign-in screen. Its setup experience starts
				// when the hold ends, or when the device enrolls in Windows MDM if that's later: fleetd waits for the enrollment.
				var windowsZeroTouchInSetupWindow bool
				if err := sqlx.GetContext(ctx, ds.reader(ctx), &windowsZeroTouchInSetupWindow, `
					SELECT EXISTS (
						SELECT 1 FROM windows_zero_touch_hosts wzt JOIN hosts h ON h.id = wzt.host_id
						WHERE (h.osquery_host_id = ? OR h.uuid = ?) AND h.platform = 'windows' AND wzt.status = ?
							AND (wzt.hold_ended_at > NOW(6) - INTERVAL ? SECOND OR EXISTS (
								SELECT 1 FROM mdm_windows_enrollments mwe
								WHERE mwe.host_uuid = h.uuid AND mwe.created_at > NOW(6) - INTERVAL ? SECOND
							))
					)`, hostUUID, hostUUID, fleet.WindowsZeroTouchSettingUp,
					int(fleet.WindowsZeroTouchSetupWindow.Seconds()), int(fleet.WindowsZeroTouchSetupWindow.Seconds())); err != nil {
					return false, ctxerr.Wrap(ctx, err, "checking windows zero-touch hold end for setup experience age guard")
				}
				if windowsZeroTouchInSetupWindow || (found && (mdmState.AwaitingConfiguration != fleet.WindowsMDMAwaitingConfigurationNone ||
					time.Since(mdmState.CreatedAt) < windowsFreshEnrollmentWindow)) {
					ds.logger.DebugContext(ctx, "Windows host enrolled >24h ago but has fresh MDM enrollment state; running setup experience for re-enrollment",
						"host_uuid", hostUUID,
						"awaiting_configuration", mdmState.AwaitingConfiguration,
						"mdm_enrollment_created_at", mdmState.CreatedAt)
					// fall through to enqueue
				} else {
					ds.logger.DebugContext(ctx, "Host enrolled more than 24 hours ago, skipping enqueueing setup experience items", "host_uuid", hostUUID, "platform_like", hostPlatformLike, "last_enrolled_at", lastEnrolledAt.Time)
					return false, nil
				}
			} else {
				ds.logger.DebugContext(ctx, "Host enrolled more than 24 hours ago, skipping enqueueing setup experience items", "host_uuid", hostUUID, "platform_like", hostPlatformLike, "last_enrolled_at", lastEnrolledAt.Time)
				return false, nil
			}
		}
	}

	// NOTE: currently, the Android platform does not use the "enqueue setup experience items" flow as it
	// doesn't support any on-device UI (such as the screen showing setup progress) nor any
	// ordering of installs - all software to install is provided as part of the Android policy
	// when the host enrolls in Fleet.
	// See https://github.com/fleetdm/fleet/issues/33761#issuecomment-3548996114

	stmtClearSetupStatus := `
DELETE FROM setup_experience_status_results
WHERE host_uuid = ? AND %s`
	if resetFailedSetupSteps {
		stmtClearSetupStatus = fmt.Sprintf(stmtClearSetupStatus, "status != 'success'")
	} else {
		stmtClearSetupStatus = fmt.Sprintf(stmtClearSetupStatus, "TRUE")
	}

	// Build combined software query (installers + VPP apps) before the transaction.
	fleetPlatform := fleet.PlatformFromHost(hostPlatformLike)

	var softwareUnionParts []string
	var softwareArgs []any

	includeSoftwareInstallers := !setupExperienceStoreOnlyPlatform(fleetPlatform)
	includeVPPApps := fleetPlatform == "darwin" || fleetPlatform == "windows" || fleet.IsAppleMDMOnlyPlatform(fleetPlatform)

	if includeSoftwareInstallers {
		installerSelect := `
SELECT
	? AS host_uuid,
	st.name AS name,
	'pending' AS status,
	si.id AS software_installer_id,
	NULL AS vpp_app_team_id,
	NULL AS in_house_app_id,
	-- policy_gated: true when the installer has at least one gating policy (see setupExperienceGatingPolicyClause). A policy's
	-- software_installer_id already uniquely identifies the installer (and its team), so no team check is needed; only gate on
	-- Windows/Linux. The specific policy ids are derived from the installer at decision time, so only this marker is stored.
	EXISTS (SELECT 1
		FROM policies p
		WHERE p.software_installer_id = si.id
		AND ` + setupExperienceGatingPolicyClause + `
		AND ? IN ('windows', 'linux')) AS policy_gated,
	COALESCE(stdn.display_name, st.name) AS sort_name,
	st.id AS software_title_id
FROM software_installers si
INNER JOIN software_titles st
	ON si.title_id = st.id
LEFT JOIN software_title_display_names stdn
	ON stdn.software_title_id = st.id AND stdn.team_id = ?
WHERE install_during_setup = true
AND global_or_team_id = ?
AND si.is_active = TRUE
AND (
	-- installer platform matches the host's fleet platform (darwin, linux or windows)
	si.platform = ?
	AND
	(
		-- platform is 'darwin' or 'windows', so nothing else to check.
		(si.platform = 'darwin' OR si.platform = 'windows')
		-- platform is 'linux', so we must check if the installer is compatible with the linux distribution.
		OR
		(
			-- tar.gz, sh, and py can be installed on any Linux distribution
			(si.extension IN ('tar.gz', 'sh', 'py'))
			OR
			(
				-- deb packages can only be installed on Debian-based hosts.
				(si.extension = 'deb' AND ? = 'debian')
				OR
				-- rpm packages can only be installed on RHEL-based hosts.
				(si.extension = 'rpm' AND ? = 'rhel')
			)
		)
	)
)
AND %s`
		if resetFailedSetupSteps {
			installerSelect = fmt.Sprintf(installerSelect, "si.id NOT IN (SELECT software_installer_id FROM setup_experience_status_results WHERE host_uuid = ? AND status = 'success' AND software_installer_id IS NOT NULL)")
		} else {
			installerSelect = fmt.Sprintf(installerSelect, "TRUE")
		}
		softwareUnionParts = append(softwareUnionParts, installerSelect)
		// Placeholder order: host_uuid, policy_gated subquery (fleetPlatform), stdn.team_id, global_or_team_id, si.platform,
		// deb-distro check, rpm-distro check.
		softwareArgs = append(softwareArgs, hostUUID, fleetPlatform, teamID, teamID, fleetPlatform, hostPlatformLike, hostPlatformLike)
		if resetFailedSetupSteps {
			softwareArgs = append(softwareArgs, hostUUID)
		}

		// .sh and .py installers are stored with platform='linux' but can run on darwin
		// too, so include any cross-selected for macOS setup experience.
		if fleetPlatform == "darwin" {
			crossInstallerSelect := `
SELECT
	? AS host_uuid,
	st.name AS name,
	'pending' AS status,
	si.id AS software_installer_id,
	NULL AS vpp_app_team_id,
	NULL AS in_house_app_id,
	FALSE AS policy_gated,
	COALESCE(stdn.display_name, st.name) AS sort_name,
	st.id AS software_title_id
FROM software_installers si
INNER JOIN software_titles st
	ON si.title_id = st.id
LEFT JOIN software_title_display_names stdn
	ON stdn.software_title_id = st.id AND stdn.team_id = ?
INNER JOIN setup_experience_software_installers seti
	ON seti.software_installer_id = si.id AND seti.platform = 'darwin' AND seti.global_or_team_id = ?
WHERE si.is_active = TRUE
AND si.platform = 'linux'
AND si.extension IN ('sh', 'py')
AND %s`
			if resetFailedSetupSteps {
				crossInstallerSelect = fmt.Sprintf(crossInstallerSelect, "si.id NOT IN (SELECT software_installer_id FROM setup_experience_status_results WHERE host_uuid = ? AND status = 'success' AND software_installer_id IS NOT NULL)")
			} else {
				crossInstallerSelect = fmt.Sprintf(crossInstallerSelect, "TRUE")
			}
			softwareUnionParts = append(softwareUnionParts, crossInstallerSelect)
			// Placeholder order: host_uuid, stdn.team_id, seti.global_or_team_id.
			softwareArgs = append(softwareArgs, hostUUID, teamID, teamID)
			if resetFailedSetupSteps {
				softwareArgs = append(softwareArgs, hostUUID)
			}
		}
	}

	if includeVPPApps {
		vppSelect := `
SELECT
	? AS host_uuid,
	st.name AS name,
	'pending' AS status,
	NULL AS software_installer_id,
	vat.id AS vpp_app_team_id,
	NULL AS in_house_app_id,
	FALSE AS policy_gated,
	COALESCE(stdn.display_name, st.name) AS sort_name,
	st.id AS software_title_id
FROM vpp_apps va
INNER JOIN vpp_apps_teams vat
	ON vat.adam_id = va.adam_id
	AND vat.platform = va.platform
INNER JOIN software_titles st
	ON va.title_id = st.id
LEFT JOIN software_title_display_names stdn
	ON stdn.software_title_id = st.id AND stdn.team_id = ?
WHERE vat.install_during_setup = true
AND vat.global_or_team_id = ?
AND va.platform = ?
AND %s`
		if resetFailedSetupSteps {
			vppSelect = fmt.Sprintf(vppSelect, "vat.id NOT IN (SELECT vpp_app_team_id FROM setup_experience_status_results WHERE host_uuid = ? AND status = 'success' AND vpp_app_team_id IS NOT NULL)")
		} else {
			vppSelect = fmt.Sprintf(vppSelect, "TRUE")
		}
		softwareUnionParts = append(softwareUnionParts, vppSelect)
		softwareArgs = append(softwareArgs, hostUUID, teamID, teamID, fleetPlatform)
		if resetFailedSetupSteps {
			softwareArgs = append(softwareArgs, hostUUID)
		}
	}

	// In-house apps (.ipa) install during setup on iOS, iPadOS and tvOS only. Deliberately
	// no in_house_app_labels join: labels don't apply during setup (see the
	// comment on the INSERT below), and a freshly-enrolled host has no computed
	// label membership yet anyway.
	if fleet.IsAppleMDMOnlyPlatform(fleetPlatform) {
		inHouseSelect := `
SELECT
	? AS host_uuid,
	st.name AS name,
	'pending' AS status,
	NULL AS software_installer_id,
	NULL AS vpp_app_team_id,
	iha.id AS in_house_app_id,
	FALSE AS policy_gated,
	COALESCE(stdn.display_name, st.name) AS sort_name,
	st.id AS software_title_id
FROM in_house_apps iha
INNER JOIN software_titles st
	ON iha.title_id = st.id
LEFT JOIN software_title_display_names stdn
	ON stdn.software_title_id = st.id AND stdn.team_id = ?
WHERE iha.install_during_setup = true
AND iha.global_or_team_id = ?
AND iha.platform = ?
AND %s`
		if resetFailedSetupSteps {
			inHouseSelect = fmt.Sprintf(inHouseSelect, "iha.id NOT IN (SELECT in_house_app_id FROM setup_experience_status_results WHERE host_uuid = ? AND status = 'success' AND in_house_app_id IS NOT NULL)")
		} else {
			inHouseSelect = fmt.Sprintf(inHouseSelect, "TRUE")
		}
		softwareUnionParts = append(softwareUnionParts, inHouseSelect)
		softwareArgs = append(softwareArgs, hostUUID, teamID, teamID, fleetPlatform)
		if resetFailedSetupSteps {
			softwareArgs = append(softwareArgs, hostUUID)
		}
	}

	var stmtSoftwareCombined string
	if len(softwareUnionParts) > 0 {
		// A title can now have several packages or App Store app versions, and more than one can be flagged
		// for setup. Queue only the first-added (smallest installer_id, then smallest vpp_app_team_id) package
		// or version per title so setup doesn't double-queue; labels don't apply during setup.
		stmtSoftwareCombined = fmt.Sprintf(`
INSERT INTO setup_experience_status_results (
	host_uuid,
	name,
	status,
	software_installer_id,
	vpp_app_team_id,
	in_house_app_id,
	policy_gated
)
SELECT host_uuid, name, status, software_installer_id, vpp_app_team_id, in_house_app_id, policy_gated FROM (
	SELECT combined.*, ROW_NUMBER() OVER (
		PARTITION BY software_title_id
		ORDER BY (software_installer_id IS NULL), software_installer_id ASC, vpp_app_team_id ASC
	) AS first_added_rank FROM (
		%s
	) AS combined
) AS deduped
WHERE (software_installer_id IS NULL AND vpp_app_team_id IS NULL) OR first_added_rank = 1
ORDER BY sort_name ASC, COALESCE(software_installer_id, vpp_app_team_id, in_house_app_id, 0)`, strings.Join(softwareUnionParts, " UNION ALL "))
	}

	stmtSetupScripts := `
INSERT INTO setup_experience_status_results (
	host_uuid,
	name,
	status,
	setup_experience_script_id
) SELECT
	?,
	name,
	'pending',
	id
FROM setup_experience_scripts
WHERE global_or_team_id = ?`

	var totalInsertions uint
	if err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		totalInsertions = 0 // reset for each attempt

		// Clean out old statuses for the host
		if _, err := tx.ExecContext(ctx, stmtClearSetupStatus, hostUUID); err != nil {
			return ctxerr.Wrap(ctx, err, "removing stale setup experience entries")
		}

		// Combined software (installers + VPP apps)
		if stmtSoftwareCombined != "" {
			res, err := tx.ExecContext(ctx, stmtSoftwareCombined, softwareArgs...)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "inserting setup experience software items")
			}
			inserts, err := res.RowsAffected()
			if err != nil {
				return ctxerr.Wrap(ctx, err, "retrieving number of inserted software items")
			}
			totalInsertions += uint(inserts) // nolint: gosec
		}

		// Scripts
		if fleetPlatform == "darwin" {
			res, err := tx.ExecContext(ctx, stmtSetupScripts, hostUUID, teamID)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "inserting setup experience scripts")
			}
			inserts, err := res.RowsAffected()
			if err != nil {
				return ctxerr.Wrap(ctx, err, "retrieving number of inserted setup experience scripts")
			}
			totalInsertions += uint(inserts) // nolint: gosec
		}

		// Set setup experience on Apple hosts only if they have something configured.
		if fleetPlatform == "darwin" || fleet.IsAppleMDMOnlyPlatform(fleetPlatform) {
			if totalInsertions > 0 {
				if err := setHostAwaitingConfiguration(ctx, tx, hostUUID, true); err != nil {
					return ctxerr.Wrap(ctx, err, "setting host awaiting configuration to true")
				}
			}
		}

		return nil
	}); err != nil {
		return false, ctxerr.Wrap(ctx, err, "enqueue setup experience")
	}

	return totalInsertions > 0, nil
}

func (ds *Datastore) SetSetupExperienceSoftwareTitles(ctx context.Context, platform string, teamID uint, titleIDs []uint) error {
	switch platform {
	case string(fleet.MacOSPlatform),
		string(fleet.IOSPlatform),
		string(fleet.IPadOSPlatform),
		string(fleet.TVOSPlatform),
		string(fleet.AndroidPlatform),
		"windows",
		"linux":
		// ok, valid platform
	default:
		return ctxerr.Errorf(ctx, "platform %q is not supported, only %q, %q, %q, %q, %q, \"windows\", or \"linux\" platforms are supported",
			platform, fleet.MacOSPlatform, fleet.IOSPlatform, fleet.IPadOSPlatform, fleet.TVOSPlatform, fleet.AndroidPlatform)
	}

	titleIDQuestionMarks := strings.Join(slices.Repeat([]string{"?"}, len(titleIDs)), ",")

	stmtSelectInstallersIDs := fmt.Sprintf(`
SELECT
	st.id AS title_id,
	si.id,
	st.name,
	si.platform,
	si.extension
FROM
	software_titles st
LEFT JOIN
	software_installers si
	ON st.id = si.title_id
WHERE
	si.global_or_team_id = ?
AND
	si.is_active = TRUE
AND
	st.id IN (%s)
`, titleIDQuestionMarks)

	stmtSelectVPPAppsTeamsID := fmt.Sprintf(`
SELECT
	st.id AS title_id,
	vat.id,
	st.name,
	vat.platform
FROM
	software_titles st
LEFT JOIN
	vpp_apps va
	ON st.id = va.title_id
LEFT JOIN
	vpp_apps_teams vat
	ON va.adam_id = vat.adam_id AND va.platform = vat.platform
WHERE
	vat.global_or_team_id = ?
AND
	st.id IN (%s)
AND va.platform IN ('darwin', 'ios', 'ipados', 'tvos', 'android', 'windows')
`, titleIDQuestionMarks)

	stmtSelectInHouseAppIDs := fmt.Sprintf(`
SELECT
	st.id AS title_id,
	iha.id,
	st.name,
	iha.platform
FROM
	software_titles st
INNER JOIN
	in_house_apps iha
	ON st.id = iha.title_id
WHERE
	iha.global_or_team_id = ?
AND
	st.id IN (%s)
`, titleIDQuestionMarks)

	stmtUnsetInstallers := `
UPDATE software_installers
SET install_during_setup = false
WHERE platform = ? AND global_or_team_id = ?`

	stmtUnsetVPPAppsTeams := `
UPDATE vpp_apps_teams vat
SET install_during_setup = false
WHERE platform = ? AND global_or_team_id = ?`

	stmtSetInstallers := `
UPDATE software_installers
SET install_during_setup = true
WHERE id IN (%s)`

	stmtSetVPPAppsTeams := `
UPDATE vpp_apps_teams
SET install_during_setup = true
WHERE id IN (%s)`

	stmtUnsetInHouseApps := `
UPDATE in_house_apps
SET install_during_setup = false
WHERE platform = ? AND global_or_team_id = ?`

	stmtSetInHouseApps := `
UPDATE in_house_apps
SET install_during_setup = true
WHERE id IN (%s)`

	// Cross-platform selections (e.g. linux .sh chosen for darwin) live in their own
	// table so they don't share install_during_setup with the installer's native platform.
	stmtUnsetCrossInstallers := `
DELETE FROM setup_experience_software_installers
WHERE platform = ? AND global_or_team_id = ?`

	stmtSetCrossInstallers := `
INSERT IGNORE INTO setup_experience_software_installers
	(software_installer_id, platform, global_or_team_id)
VALUES %s`

	if err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var softwareIDPlatforms []idPlatformTuple
		var nativeSoftwareIDs []any
		var crossSoftwareIDs []any
		var vppIDPlatforms []idPlatformTuple
		var vppAppTeamIDs []any
		var inHouseIDPlatforms []idPlatformTuple
		var inHouseAppIDs []any
		// List of title IDs that were sent but aren't in the
		// database. We add everything and then remove them
		// from the list when we validate them below
		missingTitleIDs := make(map[uint]struct{})
		// Arguments used for queries that select vpp apps/installers
		titleIDAndTeam := []any{teamID}
		for _, id := range titleIDs {
			missingTitleIDs[id] = struct{}{}
			titleIDAndTeam = append(titleIDAndTeam, id)
		}

		// Select requested software installers
		if !setupExperienceStoreOnlyPlatform(platform) {
			if len(titleIDs) > 0 {
				if err := sqlx.SelectContext(ctx, tx, &softwareIDPlatforms, stmtSelectInstallersIDs, titleIDAndTeam...); err != nil {
					return ctxerr.Wrap(ctx, err, "selecting software IDs using title IDs")
				}
			}

			// Validate software titles match the expected platform.
			for _, tuple := range softwareIDPlatforms {
				delete(missingTitleIDs, tuple.TitleID)
				switch {
				case tuple.Platform == platform:
					nativeSoftwareIDs = append(nativeSoftwareIDs, tuple.ID)
				case platform == string(fleet.MacOSPlatform) && tuple.Platform == "linux" && (tuple.Extension == "sh" || tuple.Extension == "py"):
					// .sh and .py scripts can run on macOS; track the selection in the cross-platform table.
					crossSoftwareIDs = append(crossSoftwareIDs, tuple.ID)
				default:
					return ctxerr.Wrap(ctx, &fleet.BadRequestError{
						Message: fmt.Sprintf("invalid platform for requested software installer: %d (%s, %s), vs. expected %s", tuple.ID, tuple.Name, tuple.Platform, platform),
					})
				}
			}
		}

		// Select requested VPP apps
		if setupExperienceSupportsStoreApps(platform) {
			if len(titleIDs) > 0 {
				if err := sqlx.SelectContext(ctx, tx, &vppIDPlatforms, stmtSelectVPPAppsTeamsID, titleIDAndTeam...); err != nil {
					return ctxerr.Wrap(ctx, err, "selecting vpp app team IDs using title IDs")
				}
			}

			// Validate VPP app platforms
			for _, tuple := range vppIDPlatforms {
				delete(missingTitleIDs, tuple.TitleID)
				if tuple.Platform != platform {
					return ctxerr.Wrap(ctx, &fleet.BadRequestError{
						Message: fmt.Sprintf("invalid platform for requested AppStoreApp title: %d (%s, %s), vs. expected %s", tuple.ID, tuple.Name, tuple.Platform, platform),
					})
				}
				vppAppTeamIDs = append(vppAppTeamIDs, tuple.ID)
			}
		}

		// Select requested in-house apps; setup experience only supports them on iOS, iPadOS and tvOS.
		if fleet.IsAppleMDMOnlyPlatform(platform) {
			if len(titleIDs) > 0 {
				if err := sqlx.SelectContext(ctx, tx, &inHouseIDPlatforms, stmtSelectInHouseAppIDs, titleIDAndTeam...); err != nil {
					return ctxerr.Wrap(ctx, err, "selecting in-house app IDs using title IDs")
				}
			}

			// Validate in-house app platforms
			for _, tuple := range inHouseIDPlatforms {
				delete(missingTitleIDs, tuple.TitleID)
				if tuple.Platform != platform {
					return ctxerr.Wrap(ctx, &fleet.BadRequestError{
						Message: fmt.Sprintf("invalid platform for requested in-house app title: %d (%s, %s), vs. expected %s", tuple.ID, tuple.Name, tuple.Platform, platform),
					})
				}
				inHouseAppIDs = append(inHouseAppIDs, tuple.ID)
			}
		}

		// If we have any missing titles, return error
		if len(missingTitleIDs) > 0 {
			var keys []string
			for k := range missingTitleIDs {
				keys = append(keys, fmt.Sprintf("%d", k))
			}
			err := &fleet.BadRequestError{
				Message: "at least one selected software title does not exist or is not available for setup experience",
			}
			return ctxerr.Wrapf(ctx, err, "title IDs not available: %s", strings.Join(keys, ","))
		}

		// Unset all installers
		if _, err := tx.ExecContext(ctx, stmtUnsetInstallers, platform, teamID); err != nil {
			return ctxerr.Wrap(ctx, err, "unsetting software installers")
		}

		if platform == string(fleet.MacOSPlatform) {
			if _, err := tx.ExecContext(ctx, stmtUnsetCrossInstallers, platform, teamID); err != nil {
				return ctxerr.Wrap(ctx, err, "unsetting cross-platform software installers")
			}
		}

		// Unset all vpp apps
		if setupExperienceSupportsStoreApps(platform) {
			if _, err := tx.ExecContext(ctx, stmtUnsetVPPAppsTeams, platform, teamID); err != nil {
				return ctxerr.Wrap(ctx, err, "unsetting vpp app teams")
			}
		}

		if len(nativeSoftwareIDs) > 0 {
			stmtSetInstallersLoop := fmt.Sprintf(stmtSetInstallers, questionMarks(len(nativeSoftwareIDs)))
			if _, err := tx.ExecContext(ctx, stmtSetInstallersLoop, nativeSoftwareIDs...); err != nil {
				return ctxerr.Wrap(ctx, err, "setting software installers")
			}
		}

		if len(crossSoftwareIDs) > 0 {
			rowPlaceholders := strings.Join(slices.Repeat([]string{"(?,?,?)"}, len(crossSoftwareIDs)), ",")
			crossArgs := make([]any, 0, len(crossSoftwareIDs)*3)
			for _, id := range crossSoftwareIDs {
				crossArgs = append(crossArgs, id, platform, teamID)
			}
			if _, err := tx.ExecContext(ctx, fmt.Sprintf(stmtSetCrossInstallers, rowPlaceholders), crossArgs...); err != nil {
				return ctxerr.Wrap(ctx, err, "setting cross-platform software installers")
			}
		}

		if setupExperienceSupportsStoreApps(platform) && len(vppAppTeamIDs) > 0 {
			stmtSetVPPAppsTeamsLoop := fmt.Sprintf(stmtSetVPPAppsTeams, questionMarks(len(vppAppTeamIDs)))
			if _, err := tx.ExecContext(ctx, stmtSetVPPAppsTeamsLoop, vppAppTeamIDs...); err != nil {
				return ctxerr.Wrap(ctx, err, "setting vpp app teams")
			}
		}

		if fleet.IsAppleMDMOnlyPlatform(platform) {
			if _, err := tx.ExecContext(ctx, stmtUnsetInHouseApps, platform, teamID); err != nil {
				return ctxerr.Wrap(ctx, err, "unsetting in-house apps")
			}

			if len(inHouseAppIDs) > 0 {
				stmtSetInHouseAppsLoop := fmt.Sprintf(stmtSetInHouseApps, questionMarks(len(inHouseAppIDs)))
				if _, err := tx.ExecContext(ctx, stmtSetInHouseAppsLoop, inHouseAppIDs...); err != nil {
					return ctxerr.Wrap(ctx, err, "setting in-house apps")
				}
			}
		}

		return nil
	}); err != nil {
		return ctxerr.Wrap(ctx, err, "setting setup experience software")
	}

	return nil
}

func (ds *Datastore) GetSetupExperienceCount(ctx context.Context, platform string, teamID *uint) (*fleet.SetupExperienceCount, error) {
	stmt := `
		SELECT
		(
			(SELECT COUNT(*)
			FROM software_installers
			WHERE global_or_team_id = ?
			AND install_during_setup = 1
			AND platform = ?)
			+
			(SELECT COUNT(*)
			FROM setup_experience_software_installers
			WHERE global_or_team_id = ?
			AND platform = ?)
		) AS installers,
		(
			SELECT COUNT(*)
			FROM vpp_apps_teams
			WHERE global_or_team_id = ?
			AND platform = ?
			AND install_during_setup = 1
		) AS vpp,
		(
			SELECT COUNT(*)
			FROM setup_experience_scripts
			WHERE global_or_team_id = ?
		) AS scripts,
		(
			SELECT COUNT(*)
			FROM in_house_apps
			WHERE global_or_team_id = ?
			AND platform = ?
			AND install_during_setup = 1
		) AS in_house_apps`

	var globalOrTeamID uint
	if teamID != nil {
		globalOrTeamID = *teamID
	}

	sec := &fleet.SetupExperienceCount{}
	if err := sqlx.GetContext(
		ctx, ds.reader(ctx), sec, stmt,
		globalOrTeamID, platform,
		globalOrTeamID, platform,
		globalOrTeamID, platform,
		globalOrTeamID,
		globalOrTeamID, platform,
	); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "selecting setup experience counts")
	}

	// Only macOS supports scripts during setup experience currently
	if platform != string(fleet.MacOSPlatform) {
		sec.Scripts = 0
	}

	return sec, nil
}

func (ds *Datastore) ListSetupExperienceSoftwareTitles(ctx context.Context, platform string, teamID uint, opts fleet.ListOptions) ([]fleet.SoftwareTitleListResult, int, *fleet.PaginationMetadata, error) {
	// I believe this can be removed, as the platforms are validated before this function
	for p := range strings.SplitSeq(strings.ReplaceAll(platform, "macos", "darwin"), ",") {
		switch p {
		case string(fleet.MacOSPlatform),
			string(fleet.IOSPlatform),
			string(fleet.IPadOSPlatform),
			string(fleet.TVOSPlatform),
			string(fleet.AndroidPlatform),
			"windows",
			"linux":
			// ok, valid platform
		default:
			return nil, 0, nil, ctxerr.Errorf(ctx, "platform %q is not supported, only %q, %q, %q, %q, %q, \"windows\", or \"linux\" platforms are supported",
				p, fleet.MacOSPlatform, fleet.IOSPlatform, fleet.IPadOSPlatform, fleet.TVOSPlatform, fleet.AndroidPlatform)
		}
	}

	opts.IncludeMetadata = true
	opts.After = ""

	titles, count, meta, err := ds.ListSoftwareTitles(ctx, fleet.SoftwareTitleListOptions{
		TeamID:              &teamID,
		ListOptions:         opts,
		Platform:            platform,
		AvailableForInstall: true,
		ForSetupExperience:  true,
	}, fleet.TeamFilter{
		IncludeObserver: true,
		TeamID:          &teamID,
	})
	if err != nil {
		return nil, 0, nil, ctxerr.Wrap(ctx, err, "calling list software titles")
	}

	return titles, count, meta, nil
}

type idPlatformTuple struct {
	ID        uint   `db:"id"`
	TitleID   uint   `db:"title_id"`
	Name      string `db:"name"`
	Platform  string `db:"platform"`
	Extension string `db:"extension"`
}

func questionMarks(number int) string {
	return strings.Join(slices.Repeat([]string{"?"}, number), ",")
}

func (ds *Datastore) ListSetupExperienceResultsByHostUUID(ctx context.Context, hostUUID string, teamID uint) ([]*fleet.SetupExperienceStatusResult, error) {
	const stmt = `
SELECT
	sesr.id,
	sesr.host_uuid,
	sesr.name,
	sesr.status,
	sesr.software_installer_id,
	sesr.host_software_installs_execution_id,
	sesr.vpp_app_team_id,
	sesr.nano_command_uuid,
	sesr.in_house_app_id,
	sesr.setup_experience_script_id,
	sesr.script_execution_id,
	sesr.policy_gated,
	NULLIF(va.adam_id, '') AS vpp_app_adam_id,
	NULLIF(va.platform, '') AS vpp_app_platform,
	vat.name AS vpp_app_version_name,
	vat.vpp_token_id AS vpp_app_vpp_token_id,
	ses.script_content_id,
	COALESCE(si.title_id, va.title_id, iha.title_id) AS software_title_id,
	COALESCE(
		(SELECT source FROM software_titles WHERE id = si.title_id),
		(SELECT source FROM software_titles WHERE id = va.title_id),
		(SELECT source FROM software_titles WHERE id = iha.title_id)
	) AS source,
    CASE
        WHEN hsi.execution_status = 'failed_install' THEN
            CASE
                WHEN post_install_script_exit_code IS NOT NULL AND post_install_script_exit_code != 0 THEN COALESCE(post_install_script_output, 'Unknown error in post-install script')
                WHEN install_script_exit_code IS NOT NULL AND install_script_exit_code != 0 THEN COALESCE(install_script_output, 'Unknown error in install script')
                WHEN pre_install_query_output IS NULL OR pre_install_query_output = '' THEN 'Pre-install query failed'
                ELSE 'Installation failed'
            END
        WHEN hsr.exit_code IS NOT NULL AND hsr.exit_code != 0 THEN COALESCE(hsr.output, 'Unknown error in script')
        ELSE sesr.error
    END AS error
FROM setup_experience_status_results sesr
LEFT JOIN setup_experience_scripts ses ON ses.id = sesr.setup_experience_script_id
LEFT JOIN software_installers si ON si.id = sesr.software_installer_id AND si.is_active = TRUE
LEFT JOIN host_software_installs hsi ON hsi.execution_id = sesr.host_software_installs_execution_id
LEFT JOIN host_script_results hsr ON hsr.execution_id = sesr.script_execution_id
LEFT JOIN vpp_apps_teams vat ON vat.id = sesr.vpp_app_team_id
LEFT JOIN vpp_apps va ON vat.adam_id = va.adam_id AND vat.platform = va.platform
LEFT JOIN in_house_apps iha ON iha.id = sesr.in_house_app_id
WHERE host_uuid = ?
ORDER BY sesr.id
	`
	var results []*fleet.SetupExperienceStatusResult
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &results, stmt, hostUUID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "select setup experience status results by host uuid")
	}

	titleIDs := make([]uint, 0, len(results))
	byTitleID := make(map[uint]*fleet.SetupExperienceStatusResult, len(results))
	for _, res := range results {
		if res.SoftwareTitleID != nil {
			titleIDs = append(titleIDs, *res.SoftwareTitleID)
			byTitleID[*res.SoftwareTitleID] = res
		}
	}

	// load custom display name and custom icon for the software installers, if any
	if len(titleIDs) > 0 {
		icons, err := ds.GetSoftwareIconsByTeamAndTitleIds(ctx, teamID, titleIDs)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "get software icons by team and title IDs")
		}

		displayNames, err := ds.getDisplayNamesByTeamAndTitleIds(ctx, teamID, titleIDs)
		if err != nil {
			return nil, ctxerr.Wrap(ctx, err, "get software display names by team and title IDs")
		}

		for titleID, icon := range icons {
			if res := byTitleID[titleID]; res != nil {
				res.IconURL = icon.IconUrl()
			}
		}

		for titleID, name := range displayNames {
			if res := byTitleID[titleID]; res != nil {
				res.DisplayName = name
			}
		}
	}

	return results, nil
}

// GetSetupExperiencePolicyIDsForHost returns the distinct policy IDs gating the host's setup-experience software items that are
// still awaiting their policy result: non-terminal (pending/running) AND with no install enqueued yet
// (host_software_installs_execution_id IS NULL). Returns an empty slice when the host has no awaiting policy-gated items.
func (ds *Datastore) GetSetupExperiencePolicyIDsForHost(ctx context.Context, hostUUID string) ([]uint, error) {
	const stmt = `
SELECT DISTINCT p.id
FROM setup_experience_status_results sesr
JOIN policies p ON p.software_installer_id = sesr.software_installer_id
WHERE sesr.host_uuid = ?
	AND ` + setupExperienceGatingPolicyClause + `
	AND sesr.policy_gated = 1
	AND sesr.status IN ('pending', 'running')
	AND sesr.host_software_installs_execution_id IS NULL`
	var ids []uint
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &ids, stmt, hostUUID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get setup experience policy ids for host")
	}
	return ids, nil
}

// GetSetupExperiencePolicyIDsForInstaller returns the IDs of all policies gating the given software installer (see
// setupExperienceGatingPolicyClause).
func (ds *Datastore) GetSetupExperiencePolicyIDsForInstaller(ctx context.Context, softwareInstallerID uint) ([]uint, error) {
	const stmt = `
SELECT p.id
FROM policies p
WHERE p.software_installer_id = ?
	AND ` + setupExperienceGatingPolicyClause
	var ids []uint
	if err := sqlx.SelectContext(ctx, ds.reader(ctx), &ids, stmt, softwareInstallerID); err != nil {
		return nil, ctxerr.Wrap(ctx, err, "get setup experience policy ids for installer")
	}
	return ids, nil
}

func (ds *Datastore) UpdateSetupExperienceStatusResult(ctx context.Context, status *fleet.SetupExperienceStatusResult) error {
	const stmt = `
UPDATE setup_experience_status_results
SET
	host_uuid = ?,
	name = ?,
	status = ?,
	software_installer_id = ?,
	host_software_installs_execution_id = ?,
	vpp_app_team_id = ?,
	nano_command_uuid = ?,
	setup_experience_script_id = ?,
	script_execution_id = ?,
	error = LEFT(?, 255)
WHERE id = ?
`
	if err := status.IsValid(); err != nil {
		return ctxerr.Wrap(ctx, err, "invalid status update")
	}

	if _, err := ds.writer(ctx).ExecContext(
		ctx,
		stmt,
		status.HostUUID,
		status.Name,
		status.Status,
		status.SoftwareInstallerID,
		status.HostSoftwareInstallsExecutionID,
		status.VPPAppTeamID,
		status.NanoCommandUUID,
		status.SetupExperienceScriptID,
		status.ScriptExecutionID,
		status.Error,
		status.ID,
	); err != nil {
		return ctxerr.Wrap(ctx, err, "updating setup experience status result")
	}

	return nil
}

func (ds *Datastore) GetSetupExperienceScript(ctx context.Context, teamID *uint) (*fleet.Script, error) {
	return ds.getSetupExperienceScript(ctx, ds.reader(ctx), teamID)
}

func (ds *Datastore) getSetupExperienceScript(ctx context.Context, q sqlx.QueryerContext, teamID *uint) (*fleet.Script, error) {
	query := `
SELECT
  id,
  team_id,
  name,
  script_content_id,
  created_at,
  updated_at
FROM
  setup_experience_scripts
WHERE
  global_or_team_id = ?
`
	var globalOrTeamID uint
	if teamID != nil {
		globalOrTeamID = *teamID
	}

	var script fleet.Script
	if err := sqlx.GetContext(ctx, q, &script, query, globalOrTeamID); err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("SetupExperienceScript"), "get setup experience script")
		}
		return nil, ctxerr.Wrap(ctx, err, "get setup experience script")
	}

	return &script, nil
}

func (ds *Datastore) GetSetupExperienceScriptByID(ctx context.Context, scriptID uint) (*fleet.Script, error) {
	query := `
SELECT
  id,
  team_id,
  name,
  script_content_id,
  created_at,
  updated_at
FROM
  setup_experience_scripts
WHERE
  id = ?
`

	var script fleet.Script
	if err := sqlx.GetContext(ctx, ds.reader(ctx), &script, query, scriptID); err != nil {
		if err == sql.ErrNoRows {
			return nil, ctxerr.Wrap(ctx, notFound("SetupExperienceScript"), "get setup experience script by id")
		}
		return nil, ctxerr.Wrap(ctx, err, "get setup experience script by id")
	}

	return &script, nil
}

func (ds *Datastore) SetSetupExperienceScript(ctx context.Context, script *fleet.Script) (bool, error) {
	var changed bool
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		var err error

		// first insert script contents
		scRes, err := insertScriptContents(ctx, tx, script.ScriptContents)
		if err != nil {
			return err
		}
		id, _ := scRes.LastInsertId()

		// This clause allows for PUT semantics. The basic idea is:
		// - no existing setup script -> go through the usual insert logic
		// - existing setup script with different content -> delete(with all side effects) and re-insert
		// - existing setup script with same content -> no-op
		gotSetupExperienceScript, err := ds.getSetupExperienceScript(ctx, tx, script.TeamID)
		if err != nil && !fleet.IsNotFound(err) {
			return err
		}
		// We will fall through on a notFound err - nothing to do here
		if err == nil {
			if gotSetupExperienceScript.ScriptContentID != uint(id) { // nolint:gosec // dismiss G115 - low risk here
				err = ds.deleteSetupExperienceScript(ctx, tx, script.TeamID)
				if err != nil {
					return err
				}
			} else {
				// no change
				return nil
			}
		}

		// then create the script entity
		if _, err = insertSetupExperienceScript(ctx, tx, script, uint(id)); err != nil { // nolint: gosec
			return err
		}
		changed = true
		return nil
	})

	return changed, err
}

func insertSetupExperienceScript(ctx context.Context, tx sqlx.ExtContext, script *fleet.Script, scriptContentsID uint) (sql.Result, error) {
	const insertStmt = `
INSERT INTO
  setup_experience_scripts (
    team_id, global_or_team_id, name, script_content_id
  )
VALUES
  (?, ?, ?, ?)
`
	var globalOrTeamID uint
	if script.TeamID != nil {
		globalOrTeamID = *script.TeamID
	}
	res, err := tx.ExecContext(ctx, insertStmt,
		script.TeamID, globalOrTeamID, script.Name, scriptContentsID)
	if err != nil {

		if IsDuplicate(err) {
			// already exists for this team/no team
			err = &existsError{ResourceType: "SetupExperienceScript", TeamID: &globalOrTeamID}
		} else if isChildForeignKeyError(err) {
			// team does not exist
			err = foreignKey("setup_experience_scripts", fmt.Sprintf("team_id=%v", script.TeamID))
		}
		return nil, ctxerr.Wrap(ctx, err, "insert setup experience script")
	}

	return res, nil
}

func (ds *Datastore) DeleteSetupExperienceScript(ctx context.Context, teamID *uint) error {
	return ds.deleteSetupExperienceScript(ctx, ds.writer(ctx), teamID)
}

func (ds *Datastore) deleteSetupExperienceScript(ctx context.Context, tx sqlx.ExtContext, teamID *uint) error {
	var globalOrTeamID uint
	if teamID != nil {
		globalOrTeamID = *teamID
	}

	_, err := tx.ExecContext(ctx, `DELETE FROM setup_experience_scripts WHERE global_or_team_id = ?`, globalOrTeamID)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "delete setup experience script")
	}

	// NOTE: CleanupUnusedScriptContents is responsible for removing any orphaned script_contents
	// for setup experience scripts.

	return nil
}

func (ds *Datastore) SetHostAwaitingConfiguration(ctx context.Context, hostUUID string, awaitingConfiguration bool) error {
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		return setHostAwaitingConfiguration(ctx, tx, hostUUID, awaitingConfiguration)
	})
}

func setHostAwaitingConfiguration(ctx context.Context, tx sqlx.ExtContext, hostUUID string, awaitingConfiguration bool) error {
	const stmt = `
INSERT INTO host_mdm_apple_awaiting_configuration (host_uuid, awaiting_configuration)
VALUES (?, ?)
ON DUPLICATE KEY UPDATE
	awaiting_configuration = VALUES(awaiting_configuration)
	`

	_, err := tx.ExecContext(ctx, stmt, hostUUID, awaitingConfiguration)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "setting host awaiting configuration")
	}

	return nil
}

func (ds *Datastore) GetHostAwaitingConfiguration(ctx context.Context, hostUUID string) (bool, error) {
	const stmt = `
SELECT
	awaiting_configuration
FROM host_mdm_apple_awaiting_configuration
WHERE host_uuid = ?
	`
	var awaitingConfiguration bool

	if err := sqlx.GetContext(ctx, ds.reader(ctx), &awaitingConfiguration, stmt, hostUUID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, notFound("HostAwaitingConfiguration")
		}

		return false, ctxerr.Wrap(ctx, err, "getting host awaiting configuration")
	}

	return awaitingConfiguration, nil
}

func (ds *Datastore) MaybeUpdateSetupExperienceVPPStatus(ctx context.Context, hostUUID string, nanoCommandUUID string, status fleet.SetupExperienceStatusResultStatus) (bool, error) {
	stmt := `UPDATE setup_experience_status_results SET status = ? WHERE host_uuid = ? AND nano_command_uuid = ? AND status NOT IN (?, ?, ?)`
	res, err := ds.writer(ctx).ExecContext(ctx, stmt, status, hostUUID, nanoCommandUUID, fleet.SetupExperienceStatusSuccess, fleet.SetupExperienceStatusFailure, fleet.SetupExperienceStatusCancelled)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (ds *Datastore) MaybeUpdateSetupExperienceSoftwareInstallStatus(ctx context.Context, hostUUID string, executionID string, status fleet.SetupExperienceStatusResultStatus) (bool, error) {
	stmt := `UPDATE setup_experience_status_results SET status = ? WHERE host_uuid = ? AND host_software_installs_execution_id = ? AND status NOT IN (?, ?, ?)`
	res, err := ds.writer(ctx).ExecContext(ctx, stmt, status, hostUUID, executionID, fleet.SetupExperienceStatusSuccess, fleet.SetupExperienceStatusFailure, fleet.SetupExperienceStatusCancelled)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (ds *Datastore) MaybeUpdateSetupExperienceScriptStatus(ctx context.Context, hostUUID string, executionID string, status fleet.SetupExperienceStatusResultStatus) (bool, error) {
	stmt := `UPDATE setup_experience_status_results SET status = ? WHERE host_uuid = ? AND script_execution_id = ? AND status NOT IN (?, ?, ?)`
	res, err := ds.writer(ctx).ExecContext(ctx, stmt, status, hostUUID, executionID, fleet.SetupExperienceStatusSuccess, fleet.SetupExperienceStatusFailure, fleet.SetupExperienceStatusCancelled)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// HostIDBySetupExperienceUUID returns the ID of the host that fleet.HostUUIDForSetupExperience gives hostUUID for. That is the osquery host
// ID on Windows and Linux, so both columns are matched, like the other setup experience queries do. A UUID match comes first, so another
// host's osquery host ID can't take an Apple host's UUID, as when this lookup matched any host identifier.
func (ds *Datastore) HostIDBySetupExperienceUUID(ctx context.Context, hostUUID string) (uint, error) {
	if hostUUID == "" {
		return 0, ctxerr.Wrap(ctx, notFound("Host").WithName(hostUUID))
	}
	var hostID uint
	err := sqlx.GetContext(ctx, ds.reader(ctx), &hostID, `
		SELECT candidates.id FROM (
			(SELECT id, 0 AS priority FROM hosts WHERE uuid = ? ORDER BY id LIMIT 1)
			UNION ALL
			(SELECT id, 1 AS priority FROM hosts WHERE osquery_host_id = ?)
		) candidates
		ORDER BY candidates.priority
		LIMIT 1`, hostUUID, hostUUID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, ctxerr.Wrap(ctx, notFound("Host").WithName(hostUUID))
		}
		return 0, ctxerr.Wrap(ctx, err, "get host id by setup experience uuid")
	}
	return hostID, nil
}

func (ds *Datastore) CancelPendingSetupExperienceSteps(ctx context.Context, hostUUID string) error {
	cancelStmt := "UPDATE setup_experience_status_results SET status = ? WHERE host_uuid = ? AND status NOT IN (?, ?)"
	err := ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		_, err := tx.ExecContext(ctx, cancelStmt, fleet.SetupExperienceStatusCancelled, hostUUID, fleet.SetupExperienceStatusSuccess, fleet.SetupExperienceStatusFailure)
		return err
	})
	if err != nil {
		return ctxerr.Wrap(ctx, err, "cancelling pending setup experience steps")
	}
	return nil
}

// SetSetupExperienceCrossInstallersForInstaller replaces the
// setup_experience_software_installers rows for a single installer on a team
// with rows for the given platforms. Other installers on the same team are
// untouched, so a batch reconcile preserves rows for installers that did not
// opt in. An empty platforms slice clears this installer's rows.
func (ds *Datastore) SetSetupExperienceCrossInstallersForInstaller(ctx context.Context, installerID uint, teamID uint, platforms []string) error {
	const stmtClear = `DELETE FROM setup_experience_software_installers WHERE software_installer_id = ? AND global_or_team_id = ?`
	const stmtInsertTmpl = `INSERT IGNORE INTO setup_experience_software_installers (software_installer_id, platform, global_or_team_id) VALUES %s`

	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		if _, err := tx.ExecContext(ctx, stmtClear, installerID, teamID); err != nil {
			return ctxerr.Wrap(ctx, err, "clearing setup experience cross-platform installer rows")
		}
		if len(platforms) == 0 {
			return nil
		}
		rowPlaceholders := strings.Join(slices.Repeat([]string{"(?,?,?)"}, len(platforms)), ",")
		args := make([]any, 0, len(platforms)*3)
		for _, p := range platforms {
			args = append(args, installerID, p, teamID)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf(stmtInsertTmpl, rowPlaceholders), args...); err != nil {
			return ctxerr.Wrap(ctx, err, "inserting setup experience cross-platform installer rows")
		}
		return nil
	})
}
