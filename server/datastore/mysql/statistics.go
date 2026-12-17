package mysql

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/fleetdm/fleet/v4/server"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/ptr"
	"github.com/fleetdm/fleet/v4/server/version"
	"github.com/jmoiron/sqlx"
)

type statistics struct {
	fleet.UpdateCreateTimestamps
	Identifier string `db:"anonymous_identifier"`
}

func (ds *Datastore) ShouldSendStatistics(ctx context.Context, frequency time.Duration, config config.FleetConfig) (fleet.StatisticsPayload, bool, error) {
	lic, _ := license.FromContext(ctx)

	computeStats := func(stats *fleet.StatisticsPayload, since time.Time) error {
		enrolledHostsByOS, amountEnrolledHosts, err := amountEnrolledHostsByOSDB(ctx, ds.reader(ctx))
		if err != nil {
			return ctxerr.Wrap(ctx, err, "amount enrolled hosts by os")
		}

		numHostsABMPending, err := numHostsABMPendingDB(ctx, ds.reader(ctx))
		if err != nil {
			return ctxerr.Wrap(ctx, err, "amount hosts that are ABM pending")
		}

		amountUsers, err := tableRowsCount(ctx, ds.reader(ctx), "users")
		if err != nil {
			return ctxerr.Wrap(ctx, err, "amount users")
		}
		amountSoftwaresVersions, err := tableRowsCount(ctx, ds.reader(ctx), "software")
		if err != nil {
			return ctxerr.Wrap(ctx, err, "amount software")
		}
		amountHostSoftwares, err := tableRowsCount(ctx, ds.reader(ctx), "host_software")
		if err != nil {
			return ctxerr.Wrap(ctx, err, "amount host_software")
		}
		amountSoftwareTitles, err := tableRowsCount(ctx, ds.reader(ctx), "software_titles")
		if err != nil {
			return ctxerr.Wrap(ctx, err, "amount software_titles")
		}
		amountHostSoftwareInstalledPaths, err := tableRowsCount(ctx, ds.reader(ctx), "host_software_installed_paths")
		if err != nil {
			return ctxerr.Wrap(ctx, err, "amount host_software_installed_paths")
		}
		amountSoftwareCpes, err := tableRowsCount(ctx, ds.reader(ctx), "software_cpe")
		if err != nil {
			return ctxerr.Wrap(ctx, err, "amount software_cpe")
		}
		amountSoftwareCves, err := tableRowsCount(ctx, ds.reader(ctx), "software_cve")
		if err != nil {
			return ctxerr.Wrap(ctx, err, "amount software_cve")
		}
		amountTeams, err := amountTeamsDB(ctx, ds.reader(ctx))
		if err != nil {
			return ctxerr.Wrap(ctx, err, "amount teams")
		}
		amountPolicies, err := amountPoliciesDB(ctx, ds.reader(ctx))
		if err != nil {
			return ctxerr.Wrap(ctx, err, "amount policies")
		}
		amountPoliciesAutomationEnabledSoftware, err := amountPoliciesAutomationEnabledSoftwareDB(ctx, ds.reader(ctx))
		if err != nil {
			return ctxerr.Wrap(ctx, err, "amount policies with software automation")
		}
		amountLabels, err := amountLabelsDB(ctx, ds.reader(ctx))
		if err != nil {
			return ctxerr.Wrap(ctx, err, "amount labels")
		}
		appConfig, err := ds.AppConfig(ctx)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "statistics app config")
		}
		amountWeeklyUsers, err := amountActiveUsersSinceDB(ctx, ds.reader(ctx), since)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "amount active users")
		}
		amountPolicyViolationDaysActual, amountPolicyViolationDaysPossible, err := amountPolicyViolationDaysDB(ctx, ds.reader(ctx))
		if err != nil && err != sql.ErrNoRows {
			return ctxerr.Wrap(ctx, err, "amount policy violation days")
		}
		storedErrs, err := ctxerr.Aggregate(ctx)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "statistics error store")
		}
		amountHostsNotResponding, err := countHostsNotRespondingDB(ctx, ds.reader(ctx), ds.logger, config)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "amount hosts not responding")
		}
		amountHostsByOrbitVersion, err := amountHostsByOrbitVersionDB(ctx, ds.reader(ctx))
		if err != nil {
			return ctxerr.Wrap(ctx, err, "amount hosts by orbit version")
		}
		amountHostsByOsqueryVersion, err := amountHostsByOsqueryVersionDB(ctx, ds.reader(ctx))
		if err != nil {
			return ctxerr.Wrap(ctx, err, "amount hosts by osquery version")
		}
		numHostsFleetDesktopEnabled, err := numHostsFleetDesktopEnabledDB(ctx, ds.reader(ctx))
		if err != nil {
			return ctxerr.Wrap(ctx, err, "number of hosts with Fleet desktop installed")
		}
		numQueries, err := numSavedQueriesDB(ctx, ds.reader(ctx))
		if err != nil {
			return ctxerr.Wrap(ctx, err, "number of saved queries in DB")
		}
		fleetMaintainedAppsMacOS, fleetMaintainedAppsWindows, err := fleetMaintainedAppsInUseDB(ctx, ds.reader(ctx))
		if err != nil {
			return ctxerr.Wrap(ctx, err, "fleet maintained apps")
		}
		numHostsFleetMDMEnrolledMacOS, numHostsFleetMDMEnrolledWindows, numHostsFleetMDMEnrolledIOS, numHostsFleetMDMEnrolledIpadOS, err := numHostsFleetMDMEnrolledDB(ctx, ds.reader(ctx))
		if err != nil {
			return ctxerr.Wrap(ctx, err, "number of hosts enrolled in Fleet MDM")
		}
		numMDMAppleProfiles, err := tableRowsCount(ctx, ds.reader(ctx), "mdm_apple_configuration_profiles")
		if err != nil {
			return ctxerr.Wrap(ctx, err, "number of Apple configuration profiles")
		}
		numMDMWindowsProfiles, err := tableRowsCount(ctx, ds.reader(ctx), "mdm_windows_configuration_profiles")
		if err != nil {
			return ctxerr.Wrap(ctx, err, "number of Windows configuration profiles")
		}
		numMDMAppleDeclarations, err := tableRowsCount(ctx, ds.reader(ctx), "mdm_apple_declarations")
		if err != nil {
			return ctxerr.Wrap(ctx, err, "number of Apple DDM declarations")
		}
		numMDMAndroidProfiles, err := tableRowsCount(ctx, ds.reader(ctx), "mdm_android_configuration_profiles")
		if err != nil {
			return ctxerr.Wrap(ctx, err, "number of Android configuration profiles")
		}

		stats.NumHostsEnrolled = amountEnrolledHosts
		stats.NumHostsABMPending = numHostsABMPending
		stats.NumUsers = amountUsers
		stats.NumSoftwareVersions = amountSoftwaresVersions
		stats.NumHostSoftwares = amountHostSoftwares
		stats.NumSoftwareTitles = amountSoftwareTitles
		stats.NumHostSoftwareInstalledPaths = amountHostSoftwareInstalledPaths
		stats.NumSoftwareCPEs = amountSoftwareCpes
		stats.NumSoftwareCVEs = amountSoftwareCves
		stats.NumTeams = amountTeams
		stats.NumPolicies = amountPolicies
		stats.NumPoliciesAutomationEnabledSoftware = amountPoliciesAutomationEnabledSoftware
		stats.NumLabels = amountLabels
		stats.SoftwareInventoryEnabled = appConfig.Features.EnableSoftwareInventory
		stats.VulnDetectionEnabled = config.Vulnerabilities.DatabasesPath != "" || appConfig.VulnerabilitySettings.DatabasesPath != ""
		stats.SystemUsersEnabled = appConfig.Features.EnableHostUsers
		stats.HostsStatusWebHookEnabled = appConfig.WebhookSettings.HostStatusWebhook.Enable
		stats.MDMMacOsEnabled = appConfig.MDM.EnabledAndConfigured
		stats.HostExpiryEnabled = appConfig.HostExpirySettings.HostExpiryEnabled
		stats.MDMWindowsEnabled = appConfig.MDM.WindowsEnabledAndConfigured
		stats.MDMAndroidEnabled = appConfig.MDM.AndroidEnabledAndConfigured
		stats.MDMRecoveryLockPasswordEnabled = appConfig.MDM.EnableRecoveryLockPassword.Value
		stats.LiveQueryDisabled = appConfig.ServerSettings.LiveQueryDisabled
		stats.NumWeeklyActiveUsers = amountWeeklyUsers
		stats.NumWeeklyPolicyViolationDaysActual = amountPolicyViolationDaysActual
		stats.NumWeeklyPolicyViolationDaysPossible = amountPolicyViolationDaysPossible
		stats.HostsEnrolledByOperatingSystem = enrolledHostsByOS
		stats.HostsEnrolledByOrbitVersion = amountHostsByOrbitVersion
		stats.HostsEnrolledByOsqueryVersion = amountHostsByOsqueryVersion
		stats.StoredErrors = storedErrs
		stats.NumHostsNotResponding = amountHostsNotResponding
		stats.Organization = "unknown"
		if lic != nil && lic.IsPremium() {
			stats.Organization = lic.GetOrganization()
		}
		stats.AIFeaturesDisabled = appConfig.ServerSettings.AIFeaturesDisabled
		stats.AIProviderName = appConfig.AIProvider.Name()
		stats.MaintenanceWindowsConfigured = len(appConfig.Integrations.GoogleCalendar) > 0 && appConfig.Integrations.GoogleCalendar[0].Domain != "" && !appConfig.Integrations.GoogleCalendar[0].ApiKey.IsEmpty()
		stats.IDPGoogleWorkspaceConfigured = appConfig.Integrations.IsGoogleWorkspaceConfigured()

		stats.AnyVulnerabilitiesWebhookEnabled = appConfig.WebhookSettings.VulnerabilitiesWebhook.Enable
		stats.GlobalActivityWebhookEnabled = appConfig.WebhookSettings.ActivitiesWebhook.Enable
		stats.AnyFailingPoliciesWebhookEnabled = appConfig.WebhookSettings.FailingPoliciesWebhook.Enable

		stats.MaintenanceWindowsEnabled = false
		teams, err := ds.ListTeams(ctx, fleet.TeamFilter{User: &fleet.User{
			GlobalRole: ptr.String(fleet.RoleAdmin),
		}}, fleet.ListOptions{})
		if err != nil {
			return ctxerr.Wrap(ctx, err, "list teams")
		}
		for _, team := range teams {
			if team.Config.Integrations.GoogleCalendar != nil && team.Config.Integrations.GoogleCalendar.Enable {
				stats.MaintenanceWindowsEnabled = true
			}
			if team.Config.WebhookSettings.FailingPoliciesWebhook.Enable {
				stats.AnyFailingPoliciesWebhookEnabled = true
			}
			if team.Config.WebhookSettings.HostActivitiesWebhook != nil && team.Config.WebhookSettings.HostActivitiesWebhook.Enable {
				stats.AnyHostActivitiesWebhookEnabled = true
			}
		}

		// Check if "No team" / "Unassigned" fleet settings enable any webhooks
		if !stats.AnyFailingPoliciesWebhookEnabled || !stats.AnyHostActivitiesWebhookEnabled {
			defaultTeamConfig, err := ds.DefaultTeamConfig(ctx)
			if err != nil {
				return ctxerr.Wrap(ctx, err, "default team config")
			}
			if defaultTeamConfig.WebhookSettings.FailingPoliciesWebhook.Enable {
				stats.AnyFailingPoliciesWebhookEnabled = true
			}
			if defaultTeamConfig.WebhookSettings.HostActivitiesWebhook != nil && defaultTeamConfig.WebhookSettings.HostActivitiesWebhook.Enable {
				stats.AnyHostActivitiesWebhookEnabled = true
			}
		}
		stats.NumHostsFleetDesktopEnabled = numHostsFleetDesktopEnabled
		stats.NumQueries = numQueries
		stats.FleetMaintainedAppsMacOS = fleetMaintainedAppsMacOS
		stats.FleetMaintainedAppsWindows = fleetMaintainedAppsWindows
		stats.NumHostsFleetMDMEnrolledMacOS = numHostsFleetMDMEnrolledMacOS
		stats.NumHostsFleetMDMEnrolledWindows = numHostsFleetMDMEnrolledWindows
		stats.NumHostsFleetMDMEnrolledIOS = numHostsFleetMDMEnrolledIOS
		stats.NumHostsFleetMDMEnrolledIpadOS = numHostsFleetMDMEnrolledIpadOS
		stats.NumMDMAppleProfiles = numMDMAppleProfiles
		stats.NumMDMWindowsProfiles = numMDMWindowsProfiles
		stats.NumMDMAppleDeclarations = numMDMAppleDeclarations
		stats.NumMDMAndroidProfiles = numMDMAndroidProfiles

		aiGeneratedProfiles, err := aiGeneratedProfileCountsDB(ctx, ds.reader(ctx))
		if err != nil {
			return ctxerr.Wrap(ctx, err, "AI generated profile counts")
		}
		stats.NumAppleAiGeneratedProfiles = aiGeneratedProfiles.Apple
		stats.NumWindowsAiGeneratedProfiles = aiGeneratedProfiles.Windows

		stats.ConditionalAccessEnabled, err = ds.conditionalAccessEnabledOnATeam(ctx, teams)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "conditional access enabled on a team")
		}

		if appConfig.ConditionalAccess != nil {
			stats.OktaConditionalAccessConfigured = appConfig.ConditionalAccess.OktaConfigured()
			stats.ConditionalAccessBypassDisabled = !appConfig.ConditionalAccess.BypassEnabled()
		}

		stats.EntraConditionalAccessConfigured, err = ds.entraConditionalAccessConfigured(ctx)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "entra conditional access configured")
		}

		if stats.EntraConditionalAccessConfigured {
			entra := appConfig.Integrations.EntraConditionalAccess
			stats.EntraConditionalAccessIOSIPadOSEnabled = entra.EnableIOSIPadOS
			stats.EntraConditionalAccessAdditionalChecksRequired = entra.EnableIOSIPadOS && entra.RequireAdditionalChecks
		}

		stats.GoogleConditionalAccessConfigured, err = ds.googleConditionalAccessConfigured(ctx)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "google conditional access configured")
		}

		stats.ResultLogDestination = config.Osquery.ResultLogPlugin
		stats.StatusLogDestination = config.Osquery.StatusLogPlugin
		stats.AuditLogDestination = config.Activity.AuditLogPlugin

		stats.TicketDestinationConfigured = len(appConfig.Integrations.Jira) > 0 || len(appConfig.Integrations.Zendesk) > 0
		if appConfig.SSOSettings != nil {
			stats.SSOConfiguredFleetUsers = appConfig.SSOSettings.EnableSSO
		}
		stats.SSOConfiguredEndUsers = !appConfig.MDM.EndUserAuthentication.SSOProviderSettings.IsEmpty()
		stats.AccountProvisioningConfigured = appConfig.MDM.AppleAccountProvisioning.Configured()

		scimLastRequest, err := ds.ScimLastRequest(ctx)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "scim last request")
		}
		stats.IDPSCIMConfigured = scimLastRequest != nil

		certificateAuthorities, err := ds.ListCertificateAuthorities(ctx)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "list certificate authorities")
		}
		stats.CertificateAuthorityConfigured = len(certificateAuthorities) > 0

		stats.GitOpsModeEnabled = appConfig.GitOpsConfig.GitopsModeEnabled
		stats.GitOpsModeExceptions = gitOpsExceptionsList(appConfig.GitOpsConfig.Exceptions)
		stats.FleetDesktopSSOEnabled = appConfig.FleetDesktop.SSOEnabled

		return nil
	}

	dest := statistics{}
	err := sqlx.GetContext(ctx, ds.reader(ctx), &dest, `SELECT created_at, updated_at, anonymous_identifier FROM statistics LIMIT 1`)
	if err != nil {
		if err == sql.ErrNoRows {
			anonIdentifier, err := server.GenerateRandomText(64)
			if err != nil {
				return fleet.StatisticsPayload{}, false, ctxerr.Wrap(ctx, err, "generate random text")
			}
			_, err = ds.writer(ctx).ExecContext(ctx, `INSERT INTO statistics(anonymous_identifier) VALUES (?)`, anonIdentifier)
			if err != nil {
				return fleet.StatisticsPayload{}, false, ctxerr.Wrap(ctx, err, "insert statistics")
			}

			// compute active weekly users since now - frequency
			stats := fleet.StatisticsPayload{
				AnonymousIdentifier: anonIdentifier,
				FleetVersion:        version.Version().Version,
				LicenseTier:         fleet.TierFree,
			}
			if lic != nil {
				stats.LicenseTier = lic.GetTier()
			}
			if err := computeStats(&stats, time.Now().Add(-frequency)); err != nil {
				return fleet.StatisticsPayload{}, false, ctxerr.Wrap(ctx, err, "compute statistics")
			}

			return stats, true, nil
		}
		return fleet.StatisticsPayload{}, false, ctxerr.Wrap(ctx, err, "get statistics")
	}

	lastUpdated := dest.UpdatedAt
	if dest.CreatedAt.After(dest.UpdatedAt) {
		lastUpdated = dest.CreatedAt
	}
	if time.Now().Before(lastUpdated.Add(frequency)) {
		return fleet.StatisticsPayload{}, false, nil
	}

	stats := fleet.StatisticsPayload{
		AnonymousIdentifier: dest.Identifier,
		FleetVersion:        version.Version().Version,
		LicenseTier:         fleet.TierFree,
	}
	if lic != nil {
		stats.LicenseTier = lic.GetTier()
	}
	if err := computeStats(&stats, lastUpdated); err != nil {
		return fleet.StatisticsPayload{}, false, ctxerr.Wrap(ctx, err, "compute statistics")
	}

	return stats, true, nil
}

func (ds *Datastore) RecordStatisticsSent(ctx context.Context) error {
	_, err := ds.writer(ctx).ExecContext(ctx, `UPDATE statistics SET updated_at = CURRENT_TIMESTAMP LIMIT 1`)
	return ctxerr.Wrap(ctx, err, "update statistics")
}

func (ds *Datastore) CleanupStatistics(ctx context.Context) error {
	// reset weekly count of policy violation days
	if err := ds.InitializePolicyViolationDays(ctx); err != nil {
		return err
	}
	return nil
}

func (ds *Datastore) GetTableRowCounts(ctx context.Context) (map[string]uint, error) {
	return ds.getTableRowCountsViaInformationSchema(ctx)
}

func (ds *Datastore) getTableRowCountsViaInformationSchema(ctx context.Context) (map[string]uint, error) {
	var results []struct {
		Table string `db:"TABLE_NAME"`
		Rows  uint   `db:"table_rows"`
	}

	if err := sqlx.SelectContext(
		ctx,
		ds.reader(ctx),
		&results,
		"SELECT table_name, COALESCE(table_rows, 0) table_rows FROM information_schema.tables WHERE table_schema = (SELECT DATABASE())",
	); err != nil {
		return nil, err
	}

	byName := make(map[string]uint)
	for _, row := range results {
		byName[row.Table] = row.Rows
	}
	return byName, nil
}

// fleetMaintainedAppsInUseDB returns the Fleet-maintained apps in use grouped by platform
// (darwin for macOS, windows for Windows), along with whether a patch policy covers each app
// and whether that patch policy carries a software automation.
func fleetMaintainedAppsInUseDB(ctx context.Context, db sqlx.QueryerContext) (macOSApps []fleet.FleetMaintainedAppUsage, windowsApps []fleet.FleetMaintainedAppUsage, err error) {
	// One slug backs several software_installers rows (one per team, plus cached versions), so
	// aggregate per slug: without the GROUP BY, rows whose booleans differ by team would emit
	// the same slug more than once.
	const query = `
		SELECT
			fma.slug AS name,
			fma.platform,
			MAX(p.id IS NOT NULL) AS patch_policy,
			MAX(` + policiesSoftwareAutomationClause + `) AS software_automation
		FROM software_installers si
		INNER JOIN fleet_maintained_apps fma ON si.fleet_maintained_app_id = fma.id
		LEFT JOIN policies p
			ON p.patch_software_title_id = si.title_id
			AND p.type = ?
			AND si.global_or_team_id = p.team_id
		WHERE si.fleet_maintained_app_id IS NOT NULL AND fma.platform IN ('darwin', 'windows')
		GROUP BY fma.slug, fma.platform
		ORDER BY fma.platform, fma.slug
	`

	type appResult struct {
		fleet.FleetMaintainedAppUsage
		Platform string `db:"platform"`
	}

	var results []appResult
	if err := sqlx.SelectContext(ctx, db, &results, query, fleet.PolicyTypePatch); err != nil {
		return nil, nil, ctxerr.Wrap(ctx, err, "selecting fleet maintained apps in use")
	}

	// Initialize as empty slices (not nil) so they serialize as [] instead of null
	macOSApps = make([]fleet.FleetMaintainedAppUsage, 0)
	windowsApps = make([]fleet.FleetMaintainedAppUsage, 0)

	for _, app := range results {
		switch app.Platform {
		case "darwin":
			macOSApps = append(macOSApps, app.FleetMaintainedAppUsage)
		case "windows":
			windowsApps = append(windowsApps, app.FleetMaintainedAppUsage)
		}
	}

	return macOSApps, windowsApps, nil
}

func (ds *Datastore) entraConditionalAccessConfigured(ctx context.Context) (bool, error) {
	// Conditional access is a Fleet Premium feature. Gate on the current license
	// tier so that an integration left over from a previous Premium license
	// (e.g. after a downgrade or expiry) isn't reported as configured.
	if !license.IsPremium(ctx) {
		return false, nil
	}

	// Check if the integration is fully configured.
	integration, err := ds.ConditionalAccessMicrosoftGet(ctx)
	if err != nil {
		if fleet.IsNotFound(err) {
			return false, nil
		}
		return false, ctxerr.Wrap(ctx, err, "failed to load the integration")
	}
	return integration.SetupDone, nil
}

func (ds *Datastore) googleConditionalAccessConfigured(ctx context.Context) (bool, error) {
	// Gated on the current license tier, like the Entra integration, so a row left over
	// from a previous Premium license isn't reported as configured.
	if !license.IsPremium(ctx) {
		return false, nil
	}
	integration, err := ds.GetGoogleConditionalAccessIntegration(ctx)
	if err != nil {
		if fleet.IsNotFound(err) {
			return false, nil
		}
		return false, ctxerr.Wrap(ctx, err, "failed to load the integration")
	}
	return integration.State == fleet.ConditionalAccessGoogleStateConnected, nil
}

// gitOpsExceptionsList returns the names of enabled GitOps mode exceptions, in a stable order.
// Always returns a non-nil slice so the payload serializes as [] when empty.
func gitOpsExceptionsList(e fleet.GitOpsExceptions) []string {
	exceptions := make([]string, 0, 3)
	if e.Labels {
		exceptions = append(exceptions, "labels")
	}
	if e.Software {
		exceptions = append(exceptions, "software")
	}
	if e.Secrets {
		exceptions = append(exceptions, "secrets")
	}
	return exceptions
}

func (ds *Datastore) conditionalAccessEnabledOnATeam(ctx context.Context, teams []*fleet.Team) (bool, error) {
	// Check configuration for "Unassigned" is stored in the main appconfig.
	cfg, err := ds.AppConfig(ctx)
	if err != nil {
		return false, ctxerr.Wrap(ctx, err, "failed to load appconfig")
	}
	if cfg.Integrations.ConditionalAccessEnabled.Set && cfg.Integrations.ConditionalAccessEnabled.Value {
		return true, nil
	}

	// Check for the setting in teams.
	for _, team := range teams {
		if team.Config.Integrations.ConditionalAccessEnabled.Set && team.Config.Integrations.ConditionalAccessEnabled.Value {
			return true, nil
		}
	}
	return false, nil
}

// aiGeneratedProfileCounts is the json_value of the aggregated_stats row that counts generated profiles.
type aiGeneratedProfileCounts struct {
	Apple   int `json:"apple"`
	Windows int `json:"windows"`
}

func (ds *Datastore) IncrementAIGeneratedProfileCount(ctx context.Context, platform string) error {
	if platform != fleet.AutofillConfigProfilePlatformApple && platform != fleet.AutofillConfigProfilePlatformWindows {
		return ctxerr.Errorf(ctx, "unsupported platform for AI generated profile count: %q", platform)
	}

	// One statement, so concurrent generations each add one instead of overwriting each other's read.  The CAST
	// keeps the count an integer: JSON arithmetic would store 2.0.
	const stmt = `
		INSERT INTO aggregated_stats (id, global_stats, type, json_value)
		VALUES (0, 1, ?, JSON_OBJECT(?, 1))
		ON DUPLICATE KEY UPDATE
			json_value = JSON_SET(json_value, ?, COALESCE(CAST(JSON_EXTRACT(json_value, ?) AS UNSIGNED), 0) + 1)`
	path := "$." + platform
	// Every generation updates this one row, so retry the lock errors the retry helper covers rather than lose a count.
	return ds.withRetryTxx(ctx, func(tx sqlx.ExtContext) error {
		_, err := tx.ExecContext(ctx, stmt, aggregatedStatsTypeAIGeneratedProfiles, platform, path, path)
		return ctxerr.Wrap(ctx, err, "increment AI generated profile count")
	})
}

func aiGeneratedProfileCountsDB(ctx context.Context, db sqlx.QueryerContext) (aiGeneratedProfileCounts, error) {
	var counts aiGeneratedProfileCounts
	var raw json.RawMessage
	err := sqlx.GetContext(ctx, db, &raw, `SELECT json_value FROM aggregated_stats WHERE id = 0 AND global_stats = 1 AND type = ?`,
		aggregatedStatsTypeAIGeneratedProfiles)
	if errors.Is(err, sql.ErrNoRows) {
		return counts, nil
	}
	if err != nil {
		return counts, ctxerr.Wrap(ctx, err, "get AI generated profile counts")
	}
	if err := json.Unmarshal(raw, &counts); err != nil {
		return counts, ctxerr.Wrap(ctx, err, "unmarshal AI generated profile counts")
	}
	return counts, nil
}
