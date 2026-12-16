package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	eeservice "github.com/fleetdm/fleet/v4/ee/server/service"
	eewebhooks "github.com/fleetdm/fleet/v4/ee/server/webhooks"
	"github.com/fleetdm/fleet/v4/server"
	activity_api "github.com/fleetdm/fleet/v4/server/activity/api"
	chart_api "github.com/fleetdm/fleet/v4/server/chart/api"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/contexts/viewer"
	"github.com/fleetdm/fleet/v4/server/datastore/mysql"
	"github.com/fleetdm/fleet/v4/server/dev_mode"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mdm"
	acme_api "github.com/fleetdm/fleet/v4/server/mdm/acme/api"
	"github.com/fleetdm/fleet/v4/server/mdm/android"
	android_svc "github.com/fleetdm/fleet/v4/server/mdm/android/service"
	"github.com/fleetdm/fleet/v4/server/mdm/android/service/androidmgmt"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/apple_apps"
	"github.com/fleetdm/fleet/v4/server/mdm/apple/vpp"
	"github.com/fleetdm/fleet/v4/server/mdm/assets"
	maintained_apps "github.com/fleetdm/fleet/v4/server/mdm/maintainedapps"
	microsoft_mdm "github.com/fleetdm/fleet/v4/server/mdm/microsoft"
	"github.com/fleetdm/fleet/v4/server/mdm/nanodep/godep"
	notifications_api "github.com/fleetdm/fleet/v4/server/notifications/api"
	"github.com/fleetdm/fleet/v4/server/policies"
	"github.com/fleetdm/fleet/v4/server/service"
	"github.com/fleetdm/fleet/v4/server/service/externalsvc"
	"github.com/fleetdm/fleet/v4/server/service/redis_install_attempts"
	"github.com/fleetdm/fleet/v4/server/service/schedule"
	androidvuln "github.com/fleetdm/fleet/v4/server/vulnerabilities/android"
	"github.com/fleetdm/fleet/v4/server/vulnerabilities/customcve"
	"github.com/fleetdm/fleet/v4/server/vulnerabilities/goval_dictionary"
	"github.com/fleetdm/fleet/v4/server/vulnerabilities/govulndb"
	"github.com/fleetdm/fleet/v4/server/vulnerabilities/macoffice"
	"github.com/fleetdm/fleet/v4/server/vulnerabilities/msrc"
	"github.com/fleetdm/fleet/v4/server/vulnerabilities/nvd"
	"github.com/fleetdm/fleet/v4/server/vulnerabilities/osv"
	"github.com/fleetdm/fleet/v4/server/vulnerabilities/oval"
	"github.com/fleetdm/fleet/v4/server/vulnerabilities/utils"
	"github.com/fleetdm/fleet/v4/server/vulnerabilities/winoffice"
	"github.com/fleetdm/fleet/v4/server/webhooks"
	"github.com/fleetdm/fleet/v4/server/worker"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

func errHandler(ctx context.Context, logger *slog.Logger, msg string, err error) {
	logger.ErrorContext(ctx, msg, "err", err)
	ctxerr.Handle(ctx, err)
}

func newVulnerabilitiesSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	logger *slog.Logger,
	config *config.VulnerabilitiesConfig,
) (*schedule.Schedule, error) {
	const name = string(fleet.CronVulnerabilities)
	interval := config.Periodicity
	vulnerabilitiesLogger := logger.With("cron", name)

	var options []schedule.Option

	options = append(options, schedule.WithLogger(vulnerabilitiesLogger), schedule.WithTriggerPollInterval(60*time.Second))

	vulnFuncs := getVulnFuncs(ds, vulnerabilitiesLogger, config)
	for _, fn := range vulnFuncs {
		options = append(options, schedule.WithJob(fn.Name, fn.VulnFunc))
	}

	s := schedule.New(ctx, name, instanceID, interval, ds, ds, options...)

	return s, nil
}

func cronVulnerabilities(
	ctx context.Context,
	ds fleet.Datastore,
	logger *slog.Logger,
	config *config.VulnerabilitiesConfig,
) error {
	if config == nil {
		return errors.New("nil configuration")
	}

	logger.InfoContext(ctx, "", "periodicity", config.Periodicity)

	appConfig, err := ds.AppConfig(ctx)
	if err != nil {
		return fmt.Errorf("reading app config: %w", err)
	}

	if !appConfig.Features.EnableSoftwareInventory {
		logger.InfoContext(ctx, "software inventory not configured")
		return nil
	}

	vulnPath := configureVulnPath(ctx, *config, appConfig, logger)
	if vulnPath != "" {
		logger.InfoContext(ctx, "scanning vulnerabilities")
		if err := scanVulnerabilities(ctx, ds, logger, config, appConfig, vulnPath); err != nil {
			return fmt.Errorf("scanning vulnerabilities: %w", err)
		}

		if err := updateVulnHostCounts(ctx, ds, logger, config.MaxConcurrency); err != nil {
			return err
		}

	}

	return nil
}

func updateVulnHostCounts(ctx context.Context, ds fleet.Datastore, logger *slog.Logger, maxConcurrency int) error {
	ctx, span := tracer.Start(ctx, "vuln.update_host_counts")
	defer span.End()

	// Prevent invalid values for max concurrency
	if maxConcurrency <= 0 {
		logger.InfoContext(ctx, "invalid maxConcurrency value provided, setting value to 1", "providedValue", maxConcurrency)
		maxConcurrency = 1
	}

	start := time.Now()
	logger.InfoContext(ctx, "updating vulnerability host counts")

	if err := ds.UpdateVulnerabilityHostCounts(ctx, maxConcurrency); err != nil {
		span.RecordError(err)
		return fmt.Errorf("updating vulnerability host counts: %w", err)
	}
	logger.InfoContext(ctx, "vulnerability host counts updated", "took", time.Since(start))

	return nil
}

func scanVulnerabilities(
	ctx context.Context,
	ds fleet.Datastore,
	logger *slog.Logger,
	config *config.VulnerabilitiesConfig,
	appConfig *fleet.AppConfig,
	vulnPath string,
) error {
	logger.DebugContext(ctx, "creating vulnerabilities databases path", "databases_path", vulnPath)
	err := os.MkdirAll(vulnPath, 0o755)
	if err != nil {
		return fmt.Errorf("create vulnerabilities databases directory: %w", err)
	}

	var vulnAutomationEnabled string

	// only one vuln automation (i.e. webhook or integration) can be enabled at a
	// time, enforced when updating the appconfig.
	if appConfig.WebhookSettings.VulnerabilitiesWebhook.Enable {
		vulnAutomationEnabled = "webhook"
	}

	// check for jira integrations
	for _, j := range appConfig.Integrations.Jira {
		if j.EnableSoftwareVulnerabilities {
			if vulnAutomationEnabled != "" {
				err := ctxerr.New(ctx, "jira check")
				errHandler(ctx, logger, "more than one automation enabled", err)
			}
			vulnAutomationEnabled = "jira"
			break
		}
	}

	// check for Zendesk integrations
	for _, z := range appConfig.Integrations.Zendesk {
		if z.EnableSoftwareVulnerabilities {
			if vulnAutomationEnabled != "" {
				err := ctxerr.New(ctx, "zendesk check")
				errHandler(ctx, logger, "more than one automation enabled", err)
			}
			vulnAutomationEnabled = "zendesk"
			break
		}
	}

	logger.DebugContext(ctx, "", "vulnAutomationEnabled", vulnAutomationEnabled)

	startTime, err := ds.GetCurrentTime(ctx)
	if err != nil {
		return fmt.Errorf("getting current time from database: %w", err)
	}

	scanStart := time.Now()

	// The Go vulnerability database carries the rules for which software is a Go toolchain install.
	// NVD skips those installs and the govulndb phase matches them, so both get the same rules.
	// govulndb runs first: it takes over the CVE rows NVD matched before, so NVD's stale cleanup
	// doesn't delete them only for them to be reinserted and reported as new.
	phaseStart := time.Now()
	goVulnDB := syncGoVulnDB(ctx, logger, vulnPath, config)
	goToolchains := govulndb.ToolchainRulesFrom(ctx, goVulnDB, logger)
	logger.InfoContext(ctx, "phase completed", "phase", "govulndb_sync", "elapsed", time.Since(phaseStart))

	phaseStart = time.Now()
	goVulnDBVulns := checkGoVulnDBVulnerabilities(ctx, ds, logger, goVulnDB, goToolchains, vulnAutomationEnabled != "", startTime)
	logger.InfoContext(ctx, "phase completed", "phase", "govulndb", "elapsed", time.Since(phaseStart))

	phaseStart = time.Now()
	nvdVulns := checkNVDVulnerabilities(ctx, ds, logger, vulnPath, config, vulnAutomationEnabled != "", startTime, goToolchains)
	logger.InfoContext(ctx, "phase completed", "phase", "nvd", "elapsed", time.Since(phaseStart))

	var ovalVulns []fleet.SoftwareVulnerability

	// OVAL processes all platforms by default, but will exclude Ubuntu if OSV feature flag is enabled
	phaseStart = time.Now()
	ovalResults := checkOvalVulnerabilities(ctx, ds, logger, vulnPath, config, vulnAutomationEnabled != "")
	ovalVulns = append(ovalVulns, ovalResults...)
	logger.InfoContext(ctx, "phase completed", "phase", "oval", "elapsed", time.Since(phaseStart))

	if config.OSVForVulnerabilities {
		phaseStart = time.Now()
		osvVulns := checkOSVVulnerabilities(ctx, ds, logger, vulnPath, config, vulnAutomationEnabled != "")
		ovalVulns = append(ovalVulns, osvVulns...)
		logger.InfoContext(ctx, "phase completed", "phase", "osv", "elapsed", time.Since(phaseStart))
	}

	if config.OSVForVulnerabilities {
		phaseStart = time.Now()
		rhelOSVVulns := checkRHELOSVVulnerabilities(ctx, ds, logger, vulnPath, config, vulnAutomationEnabled != "")
		ovalVulns = append(ovalVulns, rhelOSVVulns...)
		logger.InfoContext(ctx, "phase completed", "phase", "rhel_osv", "elapsed", time.Since(phaseStart))
	}

	phaseStart = time.Now()
	govalDictVulns := checkGovalDictionaryVulnerabilities(ctx, ds, logger, vulnPath, config, vulnAutomationEnabled != "")
	logger.InfoContext(ctx, "phase completed", "phase", "goval_dictionary", "elapsed", time.Since(phaseStart))

	phaseStart = time.Now()
	macOfficeVulns := checkMacOfficeVulnerabilities(ctx, ds, logger, vulnPath, config, vulnAutomationEnabled != "")
	logger.InfoContext(ctx, "phase completed", "phase", "mac_office", "elapsed", time.Since(phaseStart))

	phaseStart = time.Now()
	winOfficeVulns := checkWinOfficeVulnerabilities(ctx, ds, logger, vulnPath, config, vulnAutomationEnabled != "")
	logger.InfoContext(ctx, "phase completed", "phase", "win_office", "elapsed", time.Since(phaseStart))

	phaseStart = time.Now()
	customVulns := checkCustomVulnerabilities(ctx, ds, logger, vulnAutomationEnabled != "", startTime)
	logger.InfoContext(ctx, "phase completed", "phase", "custom", "elapsed", time.Since(phaseStart))

	phaseStart = time.Now()
	checkWinVulnerabilities(ctx, ds, logger, vulnPath, config, vulnAutomationEnabled != "")
	logger.InfoContext(ctx, "phase completed", "phase", "windows_msrc", "elapsed", time.Since(phaseStart))

	if config.OSVForVulnerabilities {
		phaseStart = time.Now()
		checkAndroidVulnerabilities(ctx, ds, logger, vulnPath, config, vulnAutomationEnabled != "")
		logger.InfoContext(ctx, "phase completed", "phase", "android_osv", "elapsed", time.Since(phaseStart))
	}

	// Clean up orphaned vulnerabilities (software/OS no longer associated with any host).
	// This runs here (not in cleanups_then_aggregation) to stay in series with the scanners
	// that write to the same tables, avoiding cross-schedule lock contention. The LEFT JOIN
	// queries are index-backed on both sides, so execution time is fast for low orphan counts.
	phaseStart = time.Now()
	if err := ds.DeleteOrphanedSoftwareVulnerabilities(ctx); err != nil {
		errHandler(ctx, logger, "deleting orphaned software vulnerabilities", err)
	}
	if err := ds.DeleteOrphanedOSVulnerabilities(ctx); err != nil {
		errHandler(ctx, logger, "deleting orphaned OS vulnerabilities", err)
	}
	logger.InfoContext(ctx, "phase completed", "phase", "orphan_cleanup", "elapsed", time.Since(phaseStart))

	logger.InfoContext(ctx, "all phases completed", "total_elapsed", time.Since(scanStart))

	// If no automations enabled, then there is nothing else to do...
	if vulnAutomationEnabled == "" {
		return nil
	}

	automationCtx, automationSpan := tracer.Start(ctx, "vuln.trigger_automations",
		trace.WithAttributes(attribute.String("automation_type", vulnAutomationEnabled)))
	defer automationSpan.End()

	vulns := make([]fleet.SoftwareVulnerability, 0, len(nvdVulns)+len(ovalVulns)+len(macOfficeVulns)+len(winOfficeVulns))
	vulns = append(vulns, nvdVulns...)
	vulns = append(vulns, ovalVulns...)
	vulns = append(vulns, macOfficeVulns...)
	vulns = append(vulns, winOfficeVulns...)
	vulns = append(vulns, govalDictVulns...)
	vulns = append(vulns, goVulnDBVulns...)
	vulns = append(vulns, customVulns...)

	var recentV []fleet.SoftwareVulnerability
	var matchingMeta map[string]fleet.CVEMeta
	if license.IsPremium(ctx) {
		meta, err := ds.ListCVEs(automationCtx, config.RecentVulnerabilityMaxAge)
		if err != nil {
			errHandler(automationCtx, logger, "could not fetch CVE meta", err)
			return nil
		}
		recentV, matchingMeta = utils.RecentVulns(vulns, meta)
	} else {
		// Free doesn't filter by age, but still skips CVEs NVD hasn't published, as Premium does.
		cves := make([]string, 0, len(vulns))
		for _, v := range vulns {
			cves = append(cves, v.GetCVE())
		}
		// vulns has one entry per software/CVE pair, so the same CVE repeats across software versions.
		slices.Sort(cves)
		cves = slices.Compact(cves)
		meta, err := ds.ListPublishedCVEs(automationCtx, cves)
		if err != nil {
			errHandler(automationCtx, logger, "could not fetch published CVEs", err)
			return nil
		}
		recentV, matchingMeta = utils.RecentVulns(vulns, meta)
	}

	automationSpan.SetAttributes(attribute.Int("recent_vulns", len(recentV)))

	if len(recentV) > 0 {
		switch vulnAutomationEnabled {
		case "webhook":
			args := webhooks.VulnArgs{
				Vulnerablities: recentV,
				Meta:           matchingMeta,
				AppConfig:      appConfig,
				Time:           time.Now(),
			}
			mapper := webhooks.NewMapper()
			if license.IsPremium(automationCtx) {
				mapper = eewebhooks.NewMapper()
			}
			// send recent vulnerabilities via webhook
			if err := webhooks.TriggerVulnerabilitiesWebhook(
				automationCtx,
				ds,
				logger.With("webhook", "vulnerabilities"),
				args,
				mapper,
			); err != nil {
				errHandler(automationCtx, logger, "triggering vulnerabilities webhook", err)
			}

		case "jira":
			// queue job to create jira issues
			if err := worker.QueueJiraVulnJobs(
				automationCtx,
				ds,
				logger.With("jira", "vulnerabilities"),
				recentV,
				matchingMeta,
			); err != nil {
				errHandler(automationCtx, logger, "queueing vulnerabilities to jira", err)
			}

		case "zendesk":
			// queue job to create zendesk ticket
			if err := worker.QueueZendeskVulnJobs(
				automationCtx,
				ds,
				logger.With("zendesk", "vulnerabilities"),
				recentV,
				matchingMeta,
			); err != nil {
				errHandler(automationCtx, logger, "queueing vulnerabilities to Zendesk", err)
			}

		default:
			err = ctxerr.New(automationCtx, "no vuln automations enabled")
			errHandler(automationCtx, logger, "attempting to process vuln automations", err)
		}
	}

	return nil
}

func checkCustomVulnerabilities(
	ctx context.Context,
	ds fleet.Datastore,
	logger *slog.Logger,
	collectVulns bool,
	startTime time.Time,
) []fleet.SoftwareVulnerability {
	ctx, span := tracer.Start(ctx, "vuln.check_custom")
	defer span.End()

	vulns, err := customcve.CheckCustomVulnerabilities(ctx, ds, logger, startTime)
	if err != nil {
		errHandler(ctx, logger, "checking custom vulnerabilities", err)
	}

	logger.DebugContext(ctx, "custom-vulnerabilities-analysis-done", "found new", len(vulns))

	if !collectVulns {
		return nil
	}

	return vulns
}

func checkWinVulnerabilities(
	ctx context.Context,
	ds fleet.Datastore,
	logger *slog.Logger,
	vulnPath string,
	config *config.VulnerabilitiesConfig,
	collectVulns bool,
) []fleet.OSVulnerability {
	ctx, span := tracer.Start(ctx, "vuln.check_windows")
	defer span.End()

	var results []fleet.OSVulnerability

	// Get OS
	os, err := ds.ListOperatingSystems(ctx)
	if err != nil {
		errHandler(ctx, logger, "fetching list of operating systems", err)
		return nil
	}

	if !config.DisableDataSync {
		// Sync MSRC definitions
		syncCtx, syncSpan := tracer.Start(ctx, "vuln.msrc.sync")
		err = msrc.SyncFromGithub(syncCtx, vulnPath, os)
		if err != nil {
			errHandler(syncCtx, logger, "updating msrc definitions", err)
		}
		syncSpan.End()
	}

	// Analyze all Win OS using the synched MSRC artifact.
	if !config.DisableWinOSVulnerabilities {
		analyzeCtx, analyzeSpan := tracer.Start(ctx, "vuln.msrc.analyze")
		for _, o := range os {
			if !o.IsWindows() {
				continue
			}

			start := time.Now()
			r, err := msrc.Analyze(analyzeCtx, ds, o, vulnPath, collectVulns, logger)
			elapsed := time.Since(start)
			logger.DebugContext(analyzeCtx, "msrc-analysis-done",
				"os name", o.Name,
				"os version", o.Version,
				"display version", o.DisplayVersion,
				"elapsed", elapsed,
				"found new", len(r))
			results = append(results, r...)
			if err != nil {
				errHandler(analyzeCtx, logger.With("os name", o.Name, "display version", o.DisplayVersion), "analyzing hosts for Windows vulnerabilities", err)
			}
		}
		analyzeSpan.End()
	}

	return results
}

func checkAndroidVulnerabilities(
	ctx context.Context,
	ds fleet.Datastore,
	logger *slog.Logger,
	vulnPath string,
	config *config.VulnerabilitiesConfig,
	collectVulns bool,
) []fleet.OSVulnerability {
	ctx, span := tracer.Start(ctx, "vuln.check_android")
	defer span.End()

	var results []fleet.OSVulnerability

	oses, err := ds.ListOperatingSystemsForPlatform(ctx, "android")
	if err != nil {
		errHandler(ctx, logger, "fetching list of Android operating systems", err)
		return nil
	}

	if len(oses) == 0 {
		return nil
	}

	if !config.DisableDataSync {
		syncCtx, syncSpan := tracer.Start(ctx, "vuln.android.sync")
		downloaded, err := osv.RefreshAndroid(syncCtx, oses, vulnPath)
		if err != nil {
			errHandler(syncCtx, logger, "updating Android OSV artifacts", err)
		}
		for _, d := range downloaded {
			logger.DebugContext(syncCtx, "android-osv-sync-downloaded", "artifact", d)
		}
		syncSpan.End()
	}

	cache := androidvuln.NewArtifactCache()
	analyzeCtx, analyzeSpan := tracer.Start(ctx, "vuln.android.analyze")
	for _, o := range oses {
		start := time.Now()
		r, err := androidvuln.Analyze(analyzeCtx, ds, o, vulnPath, collectVulns, logger, cache)
		elapsed := time.Since(start)
		logger.DebugContext(analyzeCtx, "android-osv-analysis-done",
			"os_version", o.Version,
			"elapsed", elapsed,
			"found_new", len(r))
		results = append(results, r...)
		if err != nil {
			errHandler(analyzeCtx, logger.With("os_version", o.Version), "analyzing Android OS vulnerabilities", err)
		}
	}
	analyzeSpan.End()

	return results
}

func checkOvalVulnerabilities(
	ctx context.Context,
	ds fleet.Datastore,
	logger *slog.Logger,
	vulnPath string,
	config *config.VulnerabilitiesConfig,
	collectVulns bool,
) []fleet.SoftwareVulnerability {
	ctx, span := tracer.Start(ctx, "vuln.check_oval")
	defer span.End()

	var results []fleet.SoftwareVulnerability

	// Get Platforms
	versions, err := ds.OSVersions(ctx, nil, nil, nil, nil)
	if err != nil {
		errHandler(ctx, logger, "updating oval definitions", err)
		return nil
	}

	// If OSV feature flag is enabled, filter out platforms handled by OSV (OVAL will skip them)
	processVersions := versions
	if config.OSVForVulnerabilities {
		var nonOSVPlatforms []fleet.OSVersion
		for _, v := range versions.OSVersions {
			// Fedora reports platform "rhel" but Red Hat OSV doesn't cover it — keep in OVAL
			if osv.IsPlatformSupported(v.Platform) && !strings.Contains(v.Name, "Fedora") {
				continue
			}
			nonOSVPlatforms = append(nonOSVPlatforms, v)
		}

		processVersions = &fleet.OSVersions{
			CountsUpdatedAt: versions.CountsUpdatedAt,
			OSVersions:      nonOSVPlatforms,
		}
		logger.DebugContext(ctx, "oval-excluding-osv-platforms", "total_platforms", len(versions.OSVersions), "processing", len(nonOSVPlatforms))
	}

	if !config.DisableDataSync {
		// Sync on disk OVAL definitions with current OS Versions.
		refreshCtx, refreshSpan := tracer.Start(ctx, "vuln.oval.refresh")
		downloaded, err := oval.Refresh(refreshCtx, processVersions, vulnPath)
		if err != nil {
			errHandler(refreshCtx, logger, "updating oval definitions", err)
		}
		for _, d := range downloaded {
			logger.DebugContext(refreshCtx, "", "oval-sync-downloaded", d)
		}
		refreshSpan.End()
	}

	// Analyze all supported os versions using the synched OVAL definitions.
	analyzeCtx, analyzeSpan := tracer.Start(ctx, "vuln.oval.analyze",
		trace.WithAttributes(attribute.Int("os_count", len(processVersions.OSVersions))))
	for _, version := range processVersions.OSVersions {
		start := time.Now()
		r, err := oval.Analyze(analyzeCtx, ds, version, vulnPath, collectVulns)
		if err != nil && errors.Is(err, oval.ErrUnsupportedPlatform) {
			logger.DebugContext(analyzeCtx, "oval-analysis-unsupported", "platform", version.Name)
			continue
		}

		elapsed := time.Since(start)
		logger.DebugContext(analyzeCtx, "oval-analysis-done",
			"platform", version.Name,
			"elapsed", elapsed,
			"found new", len(r))
		results = append(results, r...)
		if err != nil {
			errHandler(analyzeCtx, logger, "analyzing oval definitions", err)
		}
	}
	analyzeSpan.End()

	cleanupStaleOSVVulnerabilities(ctx, ds, logger, config.OSVForVulnerabilities)
	cleanupStaleRHELOSVVulnerabilities(ctx, ds, logger, config.OSVForVulnerabilities)

	return results
}

func checkOSVVulnerabilities(
	ctx context.Context,
	ds fleet.Datastore,
	logger *slog.Logger,
	vulnPath string,
	config *config.VulnerabilitiesConfig,
	collectVulns bool,
) []fleet.SoftwareVulnerability {
	ctx, span := tracer.Start(ctx, "vuln.check_osv")
	defer span.End()

	var results []fleet.SoftwareVulnerability

	versions, err := ds.OSVersions(ctx, nil, nil, nil, nil)
	if err != nil {
		errHandler(ctx, logger, "listing platforms for OSV", err)
		return nil
	}

	var now time.Time
	if !config.DisableDataSync {
		now = time.Now().UTC()
	}

	if !config.DisableDataSync {
		// Sync on disk OSV artifacts with current OS Versions
		refreshCtx, refreshSpan := tracer.Start(ctx, "vuln.osv.refresh")
		downloaded, err := osv.Refresh(refreshCtx, versions, vulnPath, now)
		if err != nil {
			errHandler(refreshCtx, logger, "updating OSV artifacts", err)
		}
		for _, d := range downloaded {
			logger.DebugContext(refreshCtx, "", "osv-sync-downloaded", d)
		}
		refreshSpan.End()
	}

	analyzeCtx, analyzeSpan := tracer.Start(ctx, "vuln.osv.analyze",
		trace.WithAttributes(attribute.Int("os_count", len(versions.OSVersions))))
	for _, version := range versions.OSVersions {
		start := time.Now()
		r, err := osv.Analyze(analyzeCtx, ds, version, vulnPath, collectVulns, logger, now)
		if err != nil && errors.Is(err, osv.ErrUnsupportedPlatform) {
			logger.DebugContext(analyzeCtx, "osv-analysis-unsupported", "platform", version.Name)
			continue
		}

		elapsed := time.Since(start)
		logger.DebugContext(analyzeCtx, "osv-analysis-done",
			"platform", version.Name,
			"elapsed", elapsed,
			"found new", len(r))
		results = append(results, r...)
		if err != nil {
			errHandler(analyzeCtx, logger, "analyzing OSV artifacts", err)
		}
	}
	analyzeSpan.End()

	cleanupStaleOVALVulnerabilities(ctx, ds, logger)

	return results
}

const (
	// deleteAllVulnerabilitiesTime is used with DeleteOutOfDateVulnerabilities to delete
	// all vulnerabilities for a given source, regardless of their updated_at timestamp.
	// DeleteOutOfDateVulnerabilities deletes records where updated_at < olderThan,
	// so we use 100 years into the future.
	deleteAllVulnerabilitiesTime = 100 * 365 * 24 * time.Hour
)

// cleanupStaleOSVVulnerabilities removes OSV vulnerabilities for platforms supported by OSV
func cleanupStaleOSVVulnerabilities(ctx context.Context, ds fleet.Datastore, logger *slog.Logger, osvEnabled bool) {
	if osvEnabled {
		return
	}

	logger.DebugContext(ctx, "cleaning up Ubuntu OSV vulnerabilities because OSV is disabled")
	if err := ds.DeleteOutOfDateVulnerabilities(ctx, fleet.UbuntuOSVSource, time.Now().Add(deleteAllVulnerabilitiesTime)); err != nil {
		errHandler(ctx, logger, "cleaning up Ubuntu OSV vulnerabilities", err)
	}
}

// cleanupStaleOVALVulnerabilities removes OVAL vulnerabilities for platforms supported by OSV
func cleanupStaleOVALVulnerabilities(ctx context.Context, ds fleet.Datastore, logger *slog.Logger) {
	logger.DebugContext(ctx, "cleaning up Ubuntu OVAL vulnerabilities because OSV is enabled")
	if err := ds.DeleteOutOfDateVulnerabilities(ctx, fleet.UbuntuOVALSource, time.Now().Add(deleteAllVulnerabilitiesTime)); err != nil {
		errHandler(ctx, logger, "cleaning up Ubuntu OVAL vulnerabilities", err)
	}
}

func checkRHELOSVVulnerabilities(
	ctx context.Context,
	ds fleet.Datastore,
	logger *slog.Logger,
	vulnPath string,
	config *config.VulnerabilitiesConfig,
	collectVulns bool,
) []fleet.SoftwareVulnerability {
	ctx, span := tracer.Start(ctx, "vuln.check_rhel_osv")
	defer span.End()

	var results []fleet.SoftwareVulnerability

	versions, err := ds.OSVersions(ctx, nil, nil, nil, nil)
	if err != nil {
		errHandler(ctx, logger, "listing platforms for RHEL OSV", err)
		return nil
	}

	var now time.Time
	if !config.DisableDataSync {
		now = time.Now().UTC()
	}

	if !config.DisableDataSync {
		refreshCtx, refreshSpan := tracer.Start(ctx, "vuln.rhel_osv.refresh")
		downloaded, err := osv.RefreshRHEL(refreshCtx, versions, vulnPath, now)
		if err != nil {
			errHandler(refreshCtx, logger, "updating RHEL OSV artifacts", err)
		}
		for _, d := range downloaded {
			logger.DebugContext(refreshCtx, "", "rhel-osv-sync-downloaded", d)
		}
		refreshSpan.End()
	}

	analyzeCtx, analyzeSpan := tracer.Start(ctx, "vuln.rhel_osv.analyze",
		trace.WithAttributes(attribute.Int("os_count", len(versions.OSVersions))))
	for _, version := range versions.OSVersions {
		start := time.Now()
		r, err := osv.AnalyzeRHEL(analyzeCtx, ds, version, vulnPath, collectVulns, logger, now)
		if err != nil && errors.Is(err, osv.ErrUnsupportedPlatform) {
			logger.DebugContext(analyzeCtx, "rhel-osv-analysis-unsupported", "platform", version.Name)
			continue
		}

		elapsed := time.Since(start)
		logger.DebugContext(analyzeCtx, "rhel-osv-analysis-done",
			"platform", version.Name,
			"elapsed", elapsed,
			"found new", len(r))
		results = append(results, r...)
		if err != nil {
			errHandler(analyzeCtx, logger, "analyzing RHEL OSV artifacts", err)
		}
	}
	analyzeSpan.End()

	cleanupStaleRHELOVALVulnerabilities(ctx, ds, logger)

	return results
}

// cleanupStaleRHELOSVVulnerabilities removes RHEL OSV vulnerabilities when the flag is disabled.
func cleanupStaleRHELOSVVulnerabilities(ctx context.Context, ds fleet.Datastore, logger *slog.Logger, osvEnabled bool) {
	if osvEnabled {
		return
	}

	logger.DebugContext(ctx, "cleaning up RHEL OSV vulnerabilities because RHEL OSV is disabled")
	if err := ds.DeleteOutOfDateVulnerabilities(ctx, fleet.RHELOSVSource, time.Now().Add(deleteAllVulnerabilitiesTime)); err != nil {
		errHandler(ctx, logger, "cleaning up RHEL OSV vulnerabilities", err)
	}
}

// cleanupStaleRHELOVALVulnerabilities removes RHEL OVAL vulnerabilities when RHEL OSV is enabled.
func cleanupStaleRHELOVALVulnerabilities(ctx context.Context, ds fleet.Datastore, logger *slog.Logger) {
	logger.DebugContext(ctx, "cleaning up RHEL OVAL vulnerabilities because RHEL OSV is enabled")
	if err := ds.DeleteOutOfDateVulnerabilities(ctx, fleet.RHELOVALSource, time.Now().Add(deleteAllVulnerabilitiesTime)); err != nil {
		errHandler(ctx, logger, "cleaning up RHEL OVAL vulnerabilities", err)
	}
}

func checkGovalDictionaryVulnerabilities(
	ctx context.Context,
	ds fleet.Datastore,
	logger *slog.Logger,
	vulnPath string,
	config *config.VulnerabilitiesConfig,
	collectVulns bool,
) []fleet.SoftwareVulnerability {
	ctx, span := tracer.Start(ctx, "vuln.check_goval_dictionary")
	defer span.End()

	var results []fleet.SoftwareVulnerability

	// Get Platforms
	versions, err := ds.OSVersions(ctx, nil, nil, nil, nil)
	if err != nil {
		errHandler(ctx, logger, "listing platforms for goval_dictionary pulls", err)
		return nil
	}

	if !config.DisableDataSync {
		// Sync on disk goval_dictionary sqlite with current OS Versions.
		refreshCtx, refreshSpan := tracer.Start(ctx, "vuln.goval_dictionary.refresh")
		downloaded, err := goval_dictionary.Refresh(refreshCtx, versions, vulnPath, logger)
		if err != nil {
			errHandler(refreshCtx, logger, "updating goval_dictionary databases", err)
		}
		for _, d := range downloaded {
			logger.DebugContext(refreshCtx, "", "goval_dictionary-sync-downloaded", d)
		}
		refreshSpan.End()
	}

	// Analyze all supported os versions using the synced goval_dictionary definitions.
	analyzeCtx, analyzeSpan := tracer.Start(ctx, "vuln.goval_dictionary.analyze",
		trace.WithAttributes(attribute.Int("os_count", len(versions.OSVersions))))
	for _, version := range versions.OSVersions {
		// Skip OSV-supported Linux platforms (for example, Ubuntu and RHEL) when OSV is enabled.
		// Fedora reports platform "rhel" but Red Hat OSV doesn't cover it — keep in goval-dictionary.
		if config.OSVForVulnerabilities && osv.IsPlatformSupported(version.Platform) && !strings.Contains(version.Name, "Fedora") {
			continue
		}
		start := time.Now()
		r, err := goval_dictionary.Analyze(analyzeCtx, ds, version, vulnPath, collectVulns, logger)
		if err != nil && errors.Is(err, goval_dictionary.ErrUnsupportedPlatform) {
			logger.DebugContext(analyzeCtx, "goval_dictionary-analysis-unsupported", "platform", version.Name)
			continue
		}
		elapsed := time.Since(start)
		logger.DebugContext(analyzeCtx, "goval_dictionary-analysis-done",
			"platform", version.Name,
			"elapsed", elapsed,
			"found new", len(r))
		results = append(results, r...)
		if err != nil {
			errHandler(analyzeCtx, logger, "analyzing goval_dictionary definitions", err)
		}
	}
	analyzeSpan.End()

	return results
}

// syncGoVulnDB downloads the latest Go vulnerability database, unless data sync is disabled, and
// returns the newest artifact on disk, or nil if there is none or it cannot be read.
func syncGoVulnDB(
	ctx context.Context,
	logger *slog.Logger,
	vulnPath string,
	config *config.VulnerabilitiesConfig,
) *govulndb.Artifact {
	ctx, span := tracer.Start(ctx, "vuln.govulndb.sync")
	defer span.End()

	if !config.DisableDataSync {
		artifact, err := govulndb.Refresh(ctx, vulnPath)
		if err != nil {
			errHandler(ctx, logger, "updating Go vulnerability database", err)
		} else {
			logger.DebugContext(ctx, "finished sync Go vulnerability database", "artifact", artifact)
		}
	}

	artifact, err := govulndb.LoadArtifact(ctx, vulnPath)
	if err != nil {
		errHandler(ctx, logger, "loading Go vulnerability database", err)
		return nil
	}
	return artifact
}

func checkGoVulnDBVulnerabilities(
	ctx context.Context,
	ds fleet.Datastore,
	logger *slog.Logger,
	artifact *govulndb.Artifact,
	toolchains *govulndb.ToolchainRules,
	collectVulns bool,
	startTime time.Time,
) []fleet.SoftwareVulnerability {
	ctx, span := tracer.Start(ctx, "vuln.check_govulndb")
	defer span.End()

	analyzeCtx, analyzeSpan := tracer.Start(ctx, "vuln.govulndb.analyze")
	defer analyzeSpan.End()

	r, err := govulndb.Analyze(analyzeCtx, ds, artifact, toolchains, collectVulns, startTime, logger)
	if err != nil {
		errHandler(analyzeCtx, logger, "analyzing Go binaries and toolchains for vulnerabilities", err)
	}

	return r
}

func checkNVDVulnerabilities(
	ctx context.Context,
	ds fleet.Datastore,
	logger *slog.Logger,
	vulnPath string,
	config *config.VulnerabilitiesConfig,
	collectVulns bool,
	startTime time.Time,
	toolchains *govulndb.ToolchainRules,
) []fleet.SoftwareVulnerability {
	ctx, span := tracer.Start(ctx, "vuln.check_nvd")
	defer span.End()

	if !config.DisableDataSync {
		syncCtx, syncSpan := tracer.Start(ctx, "vuln.nvd.sync")
		opts := nvd.SyncOptions{
			VulnPath:             config.DatabasesPath,
			CPEDBURL:             config.CPEDatabaseURL,
			CPETranslationsURL:   config.CPETranslationsURL,
			CVEFeedPrefixURL:     config.CVEFeedPrefixURL,
			CISAKnownExploitsURL: config.CISAKnownExploitsURL,
		}
		err := nvd.Sync(syncCtx, opts, logger)
		if err != nil {
			errHandler(syncCtx, logger, "syncing vulnerability database", err)
			// don't return, continue on ...
		}
		syncSpan.End()
	}

	loadCtx, loadSpan := tracer.Start(ctx, "vuln.nvd.load_cve_meta")
	if err := nvd.LoadCVEMeta(loadCtx, logger, vulnPath, ds); err != nil {
		errHandler(loadCtx, logger, "load cve meta", err)
		// don't return, continue on ...
	}
	loadSpan.End()

	cpeCtx, cpeSpan := tracer.Start(ctx, "vuln.nvd.translate_software_to_cpe")
	// By name, Go toolchain installs match unrelated CPEs (the Homebrew go formula matched
	// ecies:go), and the govulndb phase matches them against the Go vulnerability database.
	err := nvd.TranslateSoftwareToCPE(cpeCtx, ds, vulnPath, logger, []func(*fleet.Software) bool{toolchains.IsToolchainInstall})
	if err != nil {
		errHandler(cpeCtx, logger, "analyzing vulnerable software: Software->CPE", err)
		cpeSpan.End()
		return nil
	}
	cpeSpan.End()

	cveCtx, cveSpan := tracer.Start(ctx, "vuln.nvd.translate_cpe_to_cve")
	vulns, err := nvd.TranslateCPEToCVE(cveCtx, ds, vulnPath, logger, collectVulns, startTime)
	if err != nil {
		// Partial results are still returned: their rows are already inserted,
		// so dropping them here would suppress their automations forever.
		errHandler(cveCtx, logger, "analyzing vulnerable software: CPE->CVE", err)
	}
	cveSpan.End()

	return vulns
}

func checkMacOfficeVulnerabilities(
	ctx context.Context,
	ds fleet.Datastore,
	logger *slog.Logger,
	vulnPath string,
	config *config.VulnerabilitiesConfig,
	collectVulns bool,
) []fleet.SoftwareVulnerability {
	ctx, span := tracer.Start(ctx, "vuln.check_macoffice")
	defer span.End()

	if !config.DisableDataSync {
		syncCtx, syncSpan := tracer.Start(ctx, "vuln.macoffice.sync")
		err := macoffice.SyncFromGithub(syncCtx, vulnPath)
		if err != nil {
			errHandler(syncCtx, logger, "updating mac office release notes", err)
		}
		syncSpan.End()

		logger.DebugContext(ctx, "finished sync mac office release notes")
	}

	analyzeCtx, analyzeSpan := tracer.Start(ctx, "vuln.macoffice.analyze")
	start := time.Now()
	r, err := macoffice.Analyze(analyzeCtx, ds, vulnPath, collectVulns)
	elapsed := time.Since(start)

	logger.DebugContext(analyzeCtx, "mac-office-analysis-done",
		"elapsed", elapsed,
		"found new", len(r))

	if err != nil {
		errHandler(analyzeCtx, logger, "analyzing mac office products for vulnerabilities", err)
	}
	analyzeSpan.End()

	return r
}

func checkWinOfficeVulnerabilities(
	ctx context.Context,
	ds fleet.Datastore,
	logger *slog.Logger,
	vulnPath string,
	config *config.VulnerabilitiesConfig,
	collectVulns bool,
) []fleet.SoftwareVulnerability {
	ctx, span := tracer.Start(ctx, "vuln.check_winoffice")
	defer span.End()

	if !config.DisableDataSync {
		syncCtx, syncSpan := tracer.Start(ctx, "vuln.winoffice.sync")
		err := winoffice.SyncFromGithub(syncCtx, vulnPath)
		if err != nil {
			errHandler(syncCtx, logger, "updating windows office bulletin", err)
		}
		syncSpan.End()

		logger.DebugContext(ctx, "finished sync windows office bulletin")
	}

	analyzeCtx, analyzeSpan := tracer.Start(ctx, "vuln.winoffice.analyze")
	start := time.Now()
	r, err := winoffice.Analyze(analyzeCtx, ds, vulnPath, collectVulns)
	elapsed := time.Since(start)

	logger.DebugContext(analyzeCtx, "win-office-analysis-done",
		"elapsed", elapsed,
		"found new", len(r))

	if err != nil {
		errHandler(analyzeCtx, logger, "analyzing windows office products for vulnerabilities", err)
	}
	analyzeSpan.End()

	return r
}

func newAutomationsSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	logger *slog.Logger,
	intervalReload time.Duration,
	failingPoliciesSet fleet.FailingPolicySet,
	newActivitySvc activity_api.NewActivityService,
) (*schedule.Schedule, error) {
	const (
		name            = string(fleet.CronAutomations)
		defaultInterval = 24 * time.Hour
	)
	appConfig, err := ds.AppConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("getting app config: %w", err)
	}
	s := schedule.New(
		// TODO(sarah): Reconfigure settings so automations interval doesn't reside under webhook settings
		ctx, name, instanceID, appConfig.WebhookSettings.Interval.ValueOr(defaultInterval), ds, ds,
		schedule.WithLogger(logger.With("cron", name)),
		schedule.WithConfigReloadInterval(intervalReload, func(ctx context.Context) (time.Duration, error) {
			appConfig, err := ds.AppConfig(ctx)
			if err != nil {
				return 0, err
			}
			newInterval := appConfig.WebhookSettings.Interval.ValueOr(defaultInterval)
			return newInterval, nil
		}),
		schedule.WithJob(
			"host_status_webhook",
			func(ctx context.Context) error {
				return webhooks.TriggerHostStatusWebhook(
					ctx, ds, logger.With("automation", "host_status"),
				)
			},
		),
		schedule.WithJob(
			"fire_outdated_automations",
			func(ctx context.Context) error {
				return scheduleFailingPoliciesAutomation(ctx, ds, logger.With("automation", "fire_outdated_automations"), failingPoliciesSet)
			},
		),
		schedule.WithJob(
			"failing_policies_automation",
			func(ctx context.Context) error {
				return triggerFailingPoliciesAutomation(ctx, ds, logger.With("automation", "failing_policies"), failingPoliciesSet, newActivitySvc)
			},
		),
	)

	return s, nil
}

func scheduleFailingPoliciesAutomation(
	ctx context.Context,
	ds fleet.Datastore,
	logger *slog.Logger,
	failingPoliciesSet fleet.FailingPolicySet,
) error {
	for {
		batch, err := ds.OutdatedAutomationBatch(ctx)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "OutdatedAutomationBatch")
		}
		if len(batch) == 0 {
			break
		}
		logger.DebugContext(ctx, "", "adding_hosts", len(batch))
		for _, p := range batch {
			if err := failingPoliciesSet.AddHost(p.PolicyID, p.Host); err != nil {
				return ctxerr.Wrap(ctx, err, "failingPolicesSet.AddHost")
			}
		}
	}
	return nil
}

func triggerFailingPoliciesAutomation(
	ctx context.Context,
	ds fleet.Datastore,
	logger *slog.Logger,
	failingPoliciesSet fleet.FailingPolicySet,
	newActivitySvc activity_api.NewActivityService,
) error {
	appConfig, err := ds.AppConfig(ctx)
	if err != nil {
		return fmt.Errorf("getting app config: %w", err)
	}
	serverURL, err := url.Parse(appConfig.ServerSettings.ServerURL)
	if err != nil {
		return fmt.Errorf("parsing appConfig.ServerSettings.ServerURL: %w", err)
	}

	err = policies.TriggerFailingPoliciesAutomation(ctx, ds, logger, failingPoliciesSet, func(policy *fleet.Policy, cfg policies.FailingPolicyAutomationConfig) error {
		switch cfg.AutomationType {
		case policies.FailingPolicyWebhook:
			return webhooks.SendFailingPoliciesBatchedPOSTs(
				ctx, policy, failingPoliciesSet, cfg.HostBatchSize, serverURL, cfg.WebhookURL, time.Now(), logger, newActivitySvc)

		case policies.FailingPolicyJira:
			hosts, err := failingPoliciesSet.ListHosts(policy.ID)
			if err != nil {
				return ctxerr.Wrapf(ctx, err, "listing hosts for failing policies set %d", policy.ID)
			}
			if err := worker.QueueJiraFailingPolicyJob(ctx, ds, logger, policy, hosts); err != nil {
				return err
			}
			if err := failingPoliciesSet.RemoveHosts(policy.ID, hosts); err != nil {
				return ctxerr.Wrapf(ctx, err, "removing %d hosts from failing policies set %d", len(hosts), policy.ID)
			}

		case policies.FailingPolicyZendesk:
			hosts, err := failingPoliciesSet.ListHosts(policy.ID)
			if err != nil {
				return ctxerr.Wrapf(ctx, err, "listing hosts for failing policies set %d", policy.ID)
			}
			if err := worker.QueueZendeskFailingPolicyJob(ctx, ds, logger, policy, hosts); err != nil {
				return err
			}
			if err := failingPoliciesSet.RemoveHosts(policy.ID, hosts); err != nil {
				return ctxerr.Wrapf(ctx, err, "removing %d hosts from failing policies set %d", len(hosts), policy.ID)
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("triggering failing policies automation: %w", err)
	}

	return nil
}

func newWorkerIntegrationsSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	logger *slog.Logger,
	depStorage *mysql.NanoDEPStorage,
	commander *apple_mdm.MDMAppleCommander,
	androidModule android.Service,
	chartSvc chart_api.Service,
	androidBatchSize int,
	newActivitySvc activity_api.NewActivityService,
) (*schedule.Schedule, error) {
	const (
		name = string(fleet.CronWorkerIntegrations)

		// the schedule interval is shorter than the max run time of the scheduled
		// job, but that's ok - the job will acquire and extend the lock as long as
		// it runs, the shorter interval is to make sure we don't wait more than
		// that interval to start a new job when none is running.
		scheduleInterval = 1 * time.Minute  // schedule a worker to run every minute if none is running
		maxRunTime       = 10 * time.Minute // allow the worker to run for 10 minutes
	)

	logger = logger.With("cron", name)

	// create the worker and register the Jira and Zendesk jobs even if no
	// integration is enabled, as that config can change live (and if it's not
	// there won't be any records to process so it will mostly just sleep).
	w := worker.NewWorker(ds, logger)
	// leave the url empty for now, will be filled when the lock is acquired with
	// the up-to-date config.
	jira := &worker.Jira{
		Datastore:      ds,
		Log:            logger,
		NewClientFunc:  newJiraClient,
		NewActivitySvc: newActivitySvc,
	}
	zendesk := &worker.Zendesk{
		Datastore:      ds,
		Log:            logger,
		NewClientFunc:  newZendeskClient,
		NewActivitySvc: newActivitySvc,
	}
	var (
		depSvc *apple_mdm.DEPService
		depCli *godep.Client
	)
	// depStorage could be nil if mdm is not configured for fleet, in which case
	// we leave depSvc and deCli nil and macos setup assistants jobs will be
	// no-ops.
	if depStorage != nil {
		depSvc = apple_mdm.NewDEPService(ds, depStorage, logger)
		depCli = apple_mdm.NewDEPClient(depStorage, ds, logger)
	}
	macosSetupAsst := &worker.MacosSetupAssistant{
		Datastore:  ds,
		Log:        logger,
		DEPService: depSvc,
		DEPClient:  depCli,
	}

	vppVerify := &worker.AppleSoftware{
		Datastore: ds,
		Log:       logger,
		Commander: commander,
	}
	dbMigrate := &worker.DBMigration{
		Datastore: ds,
		Log:       logger,
	}
	softwareWorker := &worker.SoftwareWorker{
		Datastore:        ds,
		Log:              logger,
		AndroidModule:    androidModule,
		AndroidBatchSize: androidBatchSize,
	}
	chartScrubGlobal := &worker.ChartScrubGlobal{
		ChartService: chartSvc,
		Log:          logger,
	}
	chartScrubFleet := &worker.ChartScrubFleet{
		ChartService: chartSvc,
		Log:          logger,
	}
	w.Register(jira, zendesk, macosSetupAsst, dbMigrate, vppVerify, softwareWorker, chartScrubGlobal, chartScrubFleet)

	// Read app config a first time before starting, to clear up any failer client
	// configuration if we're not on a fleet-owned server. Technically, the ServerURL
	// could change dynamically, but for the needs of forced client failures, this
	// is not a possible scenario.
	appConfig, err := ds.AppConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("getting app config: %w", err)
	}

	// we clear it even if we fail to load the app config, not a likely scenario
	// in our test environments for the needs of forced failures.
	if !strings.Contains(appConfig.ServerSettings.ServerURL, "fleetdm") {
		os.Unsetenv("FLEET_JIRA_CLIENT_FORCED_FAILURES")
		os.Unsetenv("FLEET_ZENDESK_CLIENT_FORCED_FAILURES")
	}

	s := schedule.New(
		ctx, name, instanceID, scheduleInterval, ds, ds,
		schedule.WithAltLockID("worker"),
		schedule.WithLogger(logger),
		schedule.WithJob("integrations_worker", func(ctx context.Context) error {
			// Read app config to be able to use the latest configuration for integrations.
			appConfig, err := ds.AppConfig(ctx)
			if err != nil {
				return fmt.Errorf("getting app config: %w", err)
			}

			jira.FleetURL = appConfig.ServerSettings.ServerURL
			zendesk.FleetURL = appConfig.ServerSettings.ServerURL

			workCtx, cancel := context.WithTimeout(ctx, maxRunTime)
			defer cancel()

			if err := w.ProcessJobs(workCtx); err != nil {
				return fmt.Errorf("processing integrations jobs: %w", err)
			}
			return nil
		}),
		schedule.WithJob("dep_cooldowns", func(ctx context.Context) error {
			return worker.ProcessDEPCooldowns(ctx, ds, logger)
		}),
	)

	return s, nil
}

func newJiraClient(opts *externalsvc.JiraOptions) (worker.JiraClient, error) {
	client, err := externalsvc.NewJiraClient(opts)
	if err != nil {
		return nil, err
	}

	// create client wrappers to introduce forced failures if configured
	// to do so via the environment variable.
	// format is "<modulo number>;<cve1>,<cve2>,<cve3>,..."
	failerClient := newFailerClient(os.Getenv("FLEET_JIRA_CLIENT_FORCED_FAILURES"))
	if failerClient != nil {
		failerClient.JiraClient = client
		return failerClient, nil
	}
	return client, nil
}

func newZendeskClient(opts *externalsvc.ZendeskOptions) (worker.ZendeskClient, error) {
	client, err := externalsvc.NewZendeskClient(opts)
	if err != nil {
		return nil, err
	}

	// create client wrappers to introduce forced failures if configured
	// to do so via the environment variable.
	// format is "<modulo number>;<cve1>,<cve2>,<cve3>,..."
	failerClient := newFailerClient(os.Getenv("FLEET_ZENDESK_CLIENT_FORCED_FAILURES"))
	if failerClient != nil {
		failerClient.ZendeskClient = client
		return failerClient, nil
	}
	return client, nil
}

func newFailerClient(forcedFailures string) *worker.TestAutomationFailer {
	var failerClient *worker.TestAutomationFailer
	if forcedFailures != "" {

		parts := strings.Split(forcedFailures, ";")
		if len(parts) == 2 {
			mod, _ := strconv.Atoi(parts[0])
			cves := strings.Split(parts[1], ",")
			if mod > 0 || len(cves) > 0 {
				failerClient = &worker.TestAutomationFailer{
					FailCallCountModulo: mod,
					AlwaysFailCVEs:      cves,
				}
			}
		}
	}
	return failerClient
}

func newAppleMDMWorkerSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	logger *slog.Logger,
	commander *apple_mdm.MDMAppleCommander,
	bootstrapPackageStore fleet.MDMBootstrapPackageStore,
	vppInstaller fleet.AppleMDMVPPInstaller,
	inHouseAppInstaller worker.InHouseAppInstaller,
	newActivityFn fleet.NewActivityFunc,
) (*schedule.Schedule, error) {
	const (
		name             = string(fleet.CronAppleMDMWorker)
		scheduleInterval = 10 * time.Second // schedule a worker to run every 10 seconds if none is running
		maxRunTime       = 10 * time.Minute // allow the worker to run for 10 minutes
	)

	logger = logger.With("cron", name)

	w := worker.NewWorker(ds, logger)

	appleMDM := &worker.AppleMDM{
		Datastore:             ds,
		Log:                   logger,
		Commander:             commander,
		BootstrapPackageStore: bootstrapPackageStore,
		VPPInstaller:          vppInstaller,
		InHouseAppInstaller:   inHouseAppInstaller,
		NewActivityFn:         newActivityFn,
	}

	w.Register(appleMDM)

	s := schedule.New(
		ctx, name, instanceID, scheduleInterval, ds, ds,
		schedule.WithAltLockID("apple_mdm"),
		schedule.WithLogger(logger),
		schedule.WithJob("apple_mdm_worker", func(ctx context.Context) error {
			workCtx, cancel := context.WithTimeout(ctx, maxRunTime)
			defer cancel()

			if err := w.ProcessJobs(workCtx); err != nil {
				return fmt.Errorf("processing apple mdm jobs: %w", err)
			}
			return nil
		}),
	)

	return s, nil
}

// newPolicyCleanupSchedule runs the policy result cleanups that policy changes requested, and removes deleted
// policies.
func newPolicyCleanupSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	logger *slog.Logger,
) (*schedule.Schedule, error) {
	const (
		name            = string(fleet.CronPolicyMembershipCleanup)
		defaultInterval = time.Hour
	)
	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		schedule.WithLogger(logger.With("cron", name)),
		schedule.WithJob("pending_policy_membership_cleanup", func(ctx context.Context) error {
			return ds.CleanupPendingPolicyMembership(ctx)
		}),
	)
	return s, nil
}

func newCleanupsAndAggregationSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	carveStore fleet.CarveStore,
	svc fleet.Service,
	logger *slog.Logger,
	enrollHostLimiter fleet.EnrollHostLimiter,
	cleanupStateStore fleet.MDMAppleCommandCleanupStateStore,
	config *config.FleetConfig,
	commander *apple_mdm.MDMAppleCommander,
	softwareInstallStore fleet.SoftwareInstallerStore,
	bootstrapPackageStore fleet.MDMBootstrapPackageStore,
	softwareTitleIconStore fleet.SoftwareTitleIconStore,
	stagedUploadStore fleet.StagedUploadStore,
	androidSvc android.Service,
	activitySvc activity_api.Service,
	notificationsSvc notifications_api.Service,
	acmeSvc acme_api.Service,
	chartSvc chart_api.Service,
) (*schedule.Schedule, error) {
	const (
		name                            = string(fleet.CronCleanupsThenAggregation)
		defaultInterval                 = 1 * time.Hour
		expiredHostsCleanupMaxRunTime   = 10 * time.Minute
		hostAISessionsCleanupMaxRunTime = 3 * time.Minute
		expiredHostsCleanupBatchSize    = 5000
		installerCleanupMaxRunTime      = 10 * time.Minute
	)
	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		// Using leader for the lock to be backwards compatilibity with old deployments.
		schedule.WithAltLockID("leader"),
		schedule.WithLogger(logger.With("cron", name)),
		// Run cleanup jobs first.
		schedule.WithJob(
			"distributed_query_campaigns",
			func(ctx context.Context) error {
				expired, err := ds.CleanupDistributedQueryCampaigns(ctx, time.Now().UTC())
				if err != nil {
					return err
				}
				if expired > 0 {
					logger.InfoContext(ctx, "expired distributed query campaigns", "count", expired)
				}

				targetsStart := time.Now()
				cleanupTimeWindow := time.Now().Add(-config.Server.CleanupDistTargetsAge).UTC()
				deleted, err := ds.CleanupCompletedCampaignTargets(ctx, cleanupTimeWindow)
				if err != nil {
					return err
				}
				if deleted > 0 {
					logger.InfoContext(ctx, "cleaned up campaign targets",
						"deleted", deleted,
						"duration_ms", time.Since(targetsStart).Milliseconds(),
					)
				}
				return nil
			},
		),
		schedule.WithJob(
			"incoming_hosts",
			func(ctx context.Context) error {
				_, err := ds.CleanupIncomingHosts(ctx, time.Now())
				return err
			},
		),
		schedule.WithJob(
			"carves",
			func(ctx context.Context) error {
				expired, err := carveStore.CleanupCarves(ctx, time.Now())
				if expired > 0 {
					logger.InfoContext(ctx, "expired carves", "count", expired)
				}
				return err
			},
		),
		schedule.WithJob(
			"expired_hosts",
			func(ctx context.Context) error {
				return cleanupExpiredHostsCronJob(ctx, svc, logger, expiredHostsCleanupMaxRunTime, expiredHostsCleanupBatchSize)
			},
		),
		schedule.WithJob(
			"policy_membership",
			func(ctx context.Context) error {
				return ds.CleanupPolicyMembership(ctx, time.Now())
			},
		),
		schedule.WithJob(
			"label_membership",
			func(ctx context.Context) error {
				return ds.CleanupOrphanedLabelMembership(ctx)
			},
		),
		schedule.WithJob(
			"cleanup_host_issues",
			func(ctx context.Context) error {
				return ds.CleanupHostIssues(ctx)
			},
		),
		schedule.WithJob(
			"sync_enrolled_host_ids",
			func(ctx context.Context) error {
				return enrollHostLimiter.SyncEnrolledHostIDs(ctx)
			},
		),
		schedule.WithJob(
			"cleanup_host_operating_systems",
			func(ctx context.Context) error {
				return ds.CleanupHostOperatingSystems(ctx)
			},
		),
		schedule.WithJob(
			"cleanup_expired_password_reset_requests",
			func(ctx context.Context) error {
				return ds.CleanupExpiredPasswordResetRequests(ctx)
			},
		),
		schedule.WithJob(
			"cleanup_expired_email_changes",
			func(ctx context.Context) error {
				return ds.CleanupExpiredEmailChanges(ctx)
			},
		),
		schedule.WithJob(
			"cleanup_expired_bitlocker_pin_requests",
			func(ctx context.Context) error {
				return ds.CleanupExpiredBitLockerPINRequests(ctx)
			},
		),
		schedule.WithJob(
			"expired_challenges",
			func(ctx context.Context) error {
				_, err := ds.CleanupExpiredChallenges(ctx)
				return err
			},
		),
		schedule.WithJob(
			"expired_in_house_app_install_tokens",
			func(ctx context.Context) error {
				_, err := ds.DeleteExpiredInHouseAppInstallTokens(ctx)
				return err
			},
		),
		schedule.WithJob(
			"cleanup_host_one_time_enroll_secrets",
			func(ctx context.Context) error {
				_, err := ds.CleanupHostOneTimeEnrollSecrets(ctx)
				return err
			},
		),
		schedule.WithJob(
			"cleanup_orphaned_query_stats",
			func(ctx context.Context) error {
				return ds.DeleteOrphanedQueryStats(ctx)
			},
		),
		// Run aggregation jobs after cleanups.
		schedule.WithJob(
			"query_aggregated_stats",
			func(ctx context.Context) error {
				return ds.UpdateQueryAggregatedStats(ctx)
			},
		),
		schedule.WithJob(
			"policy_aggregated_stats",
			func(ctx context.Context) error {
				return ds.UpdateHostPolicyCounts(ctx)
			},
		),
		schedule.WithJob(
			"aggregated_munki_and_mdm",
			func(ctx context.Context) error {
				return ds.GenerateAggregatedMunkiAndMDM(ctx)
			},
		),
		schedule.WithJob(
			// Self-healing safety net for the per-host Windows profile status rollup. This reconciles any drift and removes orphan rows.
			"windows_profiles_status_reconcile",
			func(ctx context.Context) error {
				return ds.ReconcileWindowsProfilesStatus(ctx)
			},
		),
		schedule.WithJob(
			// Self-healing safety net for the per-host Apple profile and declaration status rollups. This reconciles any drift and
			// removes orphan rows.
			"apple_mdm_status_rollups_reconcile",
			func(ctx context.Context) error {
				return ds.ReconcileAppleMDMStatusRollups(ctx)
			},
		),
		schedule.WithJob(
			"increment_policy_violation_days",
			func(ctx context.Context) error {
				return ds.IncrementPolicyViolationDays(ctx)
			},
		),
		schedule.WithJob(
			"update_os_versions",
			func(ctx context.Context) error {
				return ds.UpdateOSVersions(ctx)
			},
		),
		schedule.WithJob(
			"verify_disk_encryption_keys",
			func(ctx context.Context) error {
				return verifyDiskEncryptionKeys(ctx, logger, ds)
			},
		),
		schedule.WithJob(
			"renew_scep_certificates",
			func(ctx context.Context) error {
				return service.RenewSCEPCertificates(ctx, logger, ds, config, commander, acmeSvc)
			},
		),
		schedule.WithJob("renew_host_mdm_managed_certificates", func(ctx context.Context) error {
			return ds.RenewMDMManagedCertificates(ctx)
		}),
		schedule.WithJob("renew_android_certificate_templates", func(ctx context.Context) error {
			return android_svc.RenewCertificateTemplates(ctx, ds, logger)
		}),
		schedule.WithJob("query_results_cleanup", func(ctx context.Context) error {
			config, err := ds.AppConfig(ctx)
			if err != nil {
				return err
			}

			if config.ServerSettings.QueryReportsDisabled {
				if err = ds.CleanupGlobalDiscardQueryResults(ctx); err != nil {
					return err
				}
			}

			if err = ds.CleanupDiscardedQueryResults(ctx); err != nil {
				return err
			}

			return nil
		}),
		schedule.WithJob("cleanup_unused_script_contents", func(ctx context.Context) error {
			return ds.CleanupUnusedScriptContents(ctx)
		}),
		schedule.WithJob("cleanup_activities", func(ctx context.Context) error {
			appConfig, err := ds.AppConfig(ctx)
			if err != nil {
				return err
			}
			if !appConfig.ActivityExpirySettings.ActivityExpiryEnabled {
				return nil
			}
			// A maxCount of 5,000 means that the cron job will keep the activities table
			// size in control for deployments that generate (5k x 24 hours) ~120,000 activities per day.
			const maxCount = 5000
			return activitySvc.CleanupExpiredActivities(ctx, maxCount, appConfig.ActivityExpirySettings.ActivityExpiryWindow)
		}),
		schedule.WithJob("cleanup_live_queries", func(ctx context.Context) error {
			appConfig, err := ds.AppConfig(ctx)
			if err != nil {
				return err
			}
			if !appConfig.ActivityExpirySettings.ActivityExpiryEnabled {
				return nil
			}
			return ds.CleanupExpiredLiveQueries(ctx, appConfig.ActivityExpirySettings.ActivityExpiryWindow)
		}),
		schedule.WithJob("cleanup_unused_software_installers", func(ctx context.Context) error {
			return cleanupUnusedSoftwareInstallersCronJob(ctx, ds, softwareInstallStore, installerCleanupMaxRunTime)
		}),
		schedule.WithJob("cleanup_unused_software_title_icons", func(ctx context.Context) error {
			return cleanupUnusedSoftwareTitleIconsCronJob(ctx, ds, softwareTitleIconStore, installerCleanupMaxRunTime)
		}),
		schedule.WithJob("cleanup_unused_bootstrap_packages", func(ctx context.Context) error {
			return cleanupUnusedBootstrapPackagesCronJob(ctx, ds, bootstrapPackageStore, installerCleanupMaxRunTime)
		}),
		schedule.WithJob("cleanup_staged_uploads", func(ctx context.Context) error {
			if stagedUploadStore == nil {
				return nil
			}
			// A staging object only exists once its PUT completes, so the cutoff only
			// has to outlast the gap between upload and finalize.
			workCtx, cancel := context.WithTimeout(ctx, installerCleanupMaxRunTime)
			defer cancel()
			_, err := stagedUploadStore.Cleanup(workCtx, nil, time.Now().Add(-24*time.Hour))
			return err
		}),
		schedule.WithJob("cleanup_host_mdm_commands", func(ctx context.Context) error {
			return ds.CleanupHostMDMCommands(ctx)
		}),
		schedule.WithJob("cleanup_windows_mdm_command_queue", func(ctx context.Context) error {
			return ds.CleanupWindowsMDMCommandQueue(ctx)
		}),
		schedule.WithJob("cleanup_stale_windows_mdm_enrollments", func(ctx context.Context) error {
			return cleanupStaleWindowsMDMEnrollmentsCronJob(ctx, ds, logger, config.MDM.WindowsEnrollmentRetention)
		}),
		// After the queue and enrollment reapers, so the commands they orphan
		// go in the same tick.
		schedule.WithJob("cleanup_windows_mdm_command_history", func(ctx context.Context) error {
			return cleanupWindowsMDMCommandHistoryCronJob(ctx, ds, logger, config.MDM.WindowsCommandRetention)
		}),
		// Before the script results sweep, so a script result this one orphans is
		// collected in the same tick rather than an hour later.
		schedule.WithJob("cleanup_host_software_installs", func(ctx context.Context) error {
			return cleanupHostSoftwareInstallsCronJob(ctx, ds, logger, config.Server.SoftwareInstallResultsRetention)
		}),
		schedule.WithJob("cleanup_vpp_app_install_attempts", func(ctx context.Context) error {
			return cleanupVPPAppInstallAttemptsCronJob(ctx, ds, logger, config.Server.VPPInstallAttemptsRetention)
		}),
		schedule.WithJob("backfill_vpp_app_install_state", func(ctx context.Context) error {
			return backfillVPPAppInstallStateCronJob(ctx, ds, logger, config.Server.VPPAppInstallStateBackfill)
		}),
		schedule.WithJob("cleanup_host_script_results", func(ctx context.Context) error {
			return cleanupHostScriptResultsCronJob(ctx, ds, logger, config.Server.ScriptResultsRetention)
		}),
		schedule.WithJob("cleanup_windows_mdm_profile_prior_content", func(ctx context.Context) error {
			// Retained prior content for deleted and edited Windows profiles is GC'd (reference-counted) once no host still has that
			// version installed, so the content survives exactly as long as some host could still need its <Delete>.
			return ds.CleanupWindowsMDMProfilePriorContent(ctx)
		}),
		schedule.WithJob("cleanup_host_mdm_managed_certificates", func(ctx context.Context) error {
			return ds.CleanUpMDMManagedCertificates(ctx)
		}),
		schedule.WithJob("cleanup_unenrolled_host_mdm_certificates", func(ctx context.Context) error {
			count, err := ds.SoftDeleteMDMHostCertificatesForUnenrolledHosts(ctx)
			if err != nil {
				return err
			}
			if count > 0 {
				logger.InfoContext(ctx, "soft-deleted mdm host certificates for unenrolled hosts", "count", count)
			}
			return nil
		}),
		schedule.WithJob("cleanup_host_certificates", func(ctx context.Context) error {
			return cleanupHostCertificatesCronJob(ctx, ds, logger, config.Server.DeletedHostCertificatesRetention)
		}),
		schedule.WithJob("cleanup_host_ai_sessions", func(ctx context.Context) error {
			deleted, err := ds.CleanupHostAISessions(ctx, time.Now().UTC().Add(-fleet.HostAISessionsMaxAge), hostAISessionsCleanupMaxRunTime)
			if deleted > 0 {
				logger.InfoContext(ctx, "cleaned up host ai sessions", "count", deleted)
			}
			return err
		}),
		schedule.WithJob("cleanup_host_mdm_apple_profiles", func(ctx context.Context) error {
			return ds.CleanupHostMDMAppleProfiles(ctx)
		}),
		schedule.WithJob("cleanup_worker_jobs", func(ctx context.Context) error {
			const (
				failedSince    = 365 * 24 * time.Hour // keep failed jobs for 1 year
				completedSince = 90 * 24 * time.Hour  // keep completed (successful) jobs for ~3 months
			)
			_, err := ds.CleanupWorkerJobs(ctx, failedSince, completedSince)
			return err
		}),
		schedule.WithJob("revoke_old_conditional_access_certs", func(ctx context.Context) error {
			const gracePeriod = 1 * time.Hour
			count, err := ds.RevokeOldConditionalAccessCerts(ctx, gracePeriod)
			if err != nil {
				return err
			}
			if count > 0 {
				logger.InfoContext(ctx, "revoked old conditional access certificates", "count", count)
			}
			return nil
		}),
		schedule.WithJob("cleanup_android_enterprise", func(ctx context.Context) error {
			// Don't hold up the other cleanup jobs waiting out an AMAPI quota error; the next run retries.
			return androidSvc.VerifyExistingEnterpriseIfAny(androidmgmt.WithoutRetry(ctx))
		}),
		schedule.WithJob("revert_stale_android_certificate_templates", func(ctx context.Context) error {
			// Revert certificate templates stuck in 'delivering' status for too long
			// back to 'pending'. This is a safety net for server crashes during AMAPI calls.
			const staleThreshold = 12 * time.Hour
			affected, err := ds.RevertStaleCertificateTemplates(ctx, staleThreshold)
			if err != nil {
				return err
			}
			if affected > 0 {
				logger.InfoContext(ctx, "reverted stale certificate templates", "count", affected)
			}
			return nil
		}),
		schedule.WithJob("cleanup_apple_mdm_commands", func(ctx context.Context) error {
			return cleanupAppleMDMCommandsJob(ctx, ds, cleanupStateStore, config.MDM, logger)
		}),
		schedule.WithJob("cleanup_chart_data", func(ctx context.Context) error {
			return chartSvc.CleanupData(ctx, 30)
		}),
		schedule.WithJob("cleanup_end_user_notifications", func(ctx context.Context) error {
			return notificationsSvc.CleanupNotifications(ctx, 30*24*time.Hour)
		}),
	)

	return s, nil
}

func cleanupExpiredHostsCronJob(ctx context.Context, svc fleet.Service, logger *slog.Logger, maxRunTime time.Duration, batchSize int) error {
	deadline := time.Now().Add(maxRunTime)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		if time.Now().After(deadline) {
			logger.InfoContext(ctx, "expired hosts cleanup reached runtime limit", "max_run_time", maxRunTime)
			return nil
		}

		// Keep deleting batches while the service reports deleted hosts, but
		// cap the expired_hosts loop so a
		// large backlog cannot monopolize the cleanups schedule. The budget is
		// only checked between batches: hosts are deleted in individual
		// transactions, so cancelling mid-batch would leave already-deleted
		// hosts without their deleted_host activity.
		deleted, err := svc.CleanupExpiredHostsBatch(ctx, batchSize)
		if err != nil {
			return err
		}
		if len(deleted) == 0 {
			return nil
		}
	}
}

// cleanupStaleWindowsMDMEnrollmentsCronJob is disabled by a non-positive
// retention, the documented off switch for mdm.windows_enrollment_retention.
func cleanupStaleWindowsMDMEnrollmentsCronJob(ctx context.Context, ds fleet.Datastore, logger *slog.Logger, retention time.Duration) error {
	if retention <= 0 {
		return nil
	}
	deleted, err := ds.CleanupStaleMDMWindowsEnrollments(ctx, time.Now().Add(-retention).UTC())
	if err != nil {
		if deleted > 0 {
			logger.WarnContext(ctx, "cleanup stale windows mdm enrollments failed after partial progress", "deleted", deleted)
		}
		return err
	}
	if deleted > 0 {
		logger.InfoContext(ctx, "cleaned up stale windows mdm enrollments", "deleted", deleted)
	}
	return nil
}

// cleanupWindowsMDMCommandHistoryCronJob is disabled by a non-positive
// retention, the documented off switch for mdm.windows_command_retention.
func cleanupWindowsMDMCommandHistoryCronJob(ctx context.Context, ds fleet.Datastore, logger *slog.Logger, retention time.Duration) error {
	if retention <= 0 {
		return nil
	}
	counts, err := ds.CleanupMDMWindowsCommandHistory(ctx, time.Now().Add(-retention).UTC())
	if err != nil {
		if counts.Total() > 0 {
			logger.WarnContext(ctx, "cleanup windows mdm command history failed after partial progress",
				"responses", counts.Responses, "results", counts.Results, "commands", counts.Commands)
		}
		return err
	}
	if counts.Total() > 0 {
		logger.InfoContext(ctx, "cleaned up windows mdm command history",
			"responses", counts.Responses, "results", counts.Results, "commands", counts.Commands)
	}
	return nil
}

// cleanupHostSoftwareInstallsCronJob is disabled by a non-positive retention,
// the documented off switch for server.software_install_results_retention.
func cleanupHostSoftwareInstallsCronJob(ctx context.Context, ds fleet.Datastore, logger *slog.Logger, retention time.Duration) error {
	if retention <= 0 {
		return nil
	}
	deleted, err := ds.CleanupHostSoftwareInstalls(ctx, time.Now().Add(-retention).UTC())
	if err != nil {
		if deleted > 0 {
			logger.WarnContext(ctx, "cleanup host software installs failed after partial progress", "deleted", deleted)
		}
		return err
	}
	if deleted > 0 {
		logger.InfoContext(ctx, "cleaned up host software installs", "deleted", deleted)
	}
	return nil
}

// cleanupVPPAppInstallAttemptsCronJob is disabled by a non-positive retention,
// the documented off switch for server.vpp_install_attempts_retention.
func cleanupVPPAppInstallAttemptsCronJob(ctx context.Context, ds fleet.Datastore, logger *slog.Logger, retention time.Duration) error {
	if retention <= 0 {
		return nil
	}
	deleted, err := ds.CleanupVPPAppInstallAttempts(ctx, time.Now().Add(-retention).UTC())
	if err != nil {
		if deleted > 0 {
			logger.WarnContext(ctx, "cleanup vpp app install attempts failed after partial progress", "deleted", deleted)
		}
		return err
	}
	if deleted > 0 {
		logger.InfoContext(ctx, "cleaned up vpp app install attempts", "deleted", deleted)
	}
	return nil
}

const (
	vppAppInstallStateBackfillBatchSize  = 500
	vppAppInstallStateBackfillMaxBatches = 100 // 50k keys per tick
)

// backfillVPPAppInstallStateCronJob refreshes the install state of every host and app key in batches, resuming from
// the persisted cursor. Once a pass completes it deletes state for hosts that no longer exist. It does nothing unless
// server.vpp_app_install_state_backfill is set.
func backfillVPPAppInstallStateCronJob(ctx context.Context, ds fleet.Datastore, logger *slog.Logger, enabled bool) error {
	if !enabled {
		return nil
	}
	cursor, err := ds.GetVPPAppInstallStateBackfillCursor(ctx)
	if err != nil {
		// a lost cursor only costs a restart of the walk
		logger.WarnContext(ctx, "failed to read vpp app install state backfill cursor, restarting from the start", "err", err)
		cursor = ""
	}

	var refreshed int
	complete := false
	for range vppAppInstallStateBackfillMaxBatches {
		next, n, err := ds.RefreshVPPAppInstallStateBatch(ctx, cursor, vppAppInstallStateBackfillBatchSize)
		refreshed += n
		if n > 0 {
			cursor = next
		}
		if err != nil {
			if serr := ds.SetVPPAppInstallStateBackfillCursor(ctx, cursor); serr != nil {
				logger.WarnContext(ctx, "failed to save vpp app install state backfill cursor", "err", serr)
			}
			return ctxerr.Wrap(ctx, err, "refresh vpp app install state")
		}
		if n < vppAppInstallStateBackfillBatchSize {
			complete = true
			break
		}
		if err := ds.SetVPPAppInstallStateBackfillCursor(ctx, cursor); err != nil {
			return ctxerr.Wrap(ctx, err, "save vpp app install state backfill cursor")
		}
	}
	if !complete {
		if err := ds.SetVPPAppInstallStateBackfillCursor(ctx, cursor); err != nil {
			return ctxerr.Wrap(ctx, err, "save vpp app install state backfill cursor")
		}
		logger.InfoContext(ctx, "vpp app install state backfill hit its batch cap, continuing on the next run", "refreshed", refreshed)
		return nil
	}

	orphans, err := ds.DeleteOrphanVPPAppInstallState(ctx)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "delete orphan vpp app install state")
	}
	if err := ds.SetVPPAppInstallStateBackfillCursor(ctx, ""); err != nil {
		return ctxerr.Wrap(ctx, err, "reset vpp app install state backfill cursor")
	}
	logger.InfoContext(ctx, "vpp app install state backfill pass complete", "refreshed", refreshed, "orphans_deleted", orphans)
	return nil
}

// cleanupHostScriptResultsCronJob is disabled by a non-positive retention, the
// documented off switch for server.script_results_retention.
func cleanupHostScriptResultsCronJob(ctx context.Context, ds fleet.Datastore, logger *slog.Logger, retention time.Duration) error {
	if retention <= 0 {
		return nil
	}
	deleted, err := ds.CleanupHostScriptResults(ctx, time.Now().Add(-retention).UTC())
	if err != nil {
		if deleted > 0 {
			logger.WarnContext(ctx, "cleanup host script results failed after partial progress", "deleted", deleted)
		}
		return err
	}
	if deleted > 0 {
		logger.InfoContext(ctx, "cleaned up host script results", "deleted", deleted)
	}
	return nil
}

// cleanupHostCertificatesCronJob is disabled by a non-positive retention
func cleanupHostCertificatesCronJob(ctx context.Context, ds fleet.Datastore, logger *slog.Logger, retention time.Duration) error {
	if retention <= 0 {
		return nil
	}
	deleted, err := ds.CleanupSoftDeletedHostCertificates(ctx, time.Now().Add(-retention).UTC())
	if err != nil {
		if deleted > 0 {
			logger.WarnContext(ctx, "cleanup soft-deleted host certificates failed after partial progress", "deleted", deleted)
		}
		return err
	}
	if deleted > 0 {
		logger.InfoContext(ctx, "cleaned up soft-deleted host certificates", "deleted", deleted)
	}
	return nil
}

func cleanupUnusedSoftwareInstallersCronJob(ctx context.Context, ds fleet.Datastore, softwareInstallStore fleet.SoftwareInstallerStore, maxRunTime time.Duration) error {
	// Jobs in this schedule run one after another under a leader lock that keeps being extended while
	// a job runs, so an S3 call with no deadline here blocks every job after it until a restart. The
	// budget goes on the context rather than the wall clock because interrupting an S3 list or delete
	// mid-call is safe.
	workCtx, cancel := context.WithTimeout(ctx, maxRunTime)
	defer cancel()

	// remove only those unused created more than a minute ago to avoid a
	// race where we delete those created after the mysql query to get those
	// in use.
	return ds.CleanupUnusedSoftwareInstallers(workCtx, softwareInstallStore, time.Now().Add(-time.Minute))
}

func cleanupUnusedSoftwareTitleIconsCronJob(ctx context.Context, ds fleet.Datastore, softwareTitleIconStore fleet.SoftwareTitleIconStore, maxRunTime time.Duration) error {
	workCtx, cancel := context.WithTimeout(ctx, maxRunTime)
	defer cancel()

	return ds.CleanupUnusedSoftwareTitleIcons(workCtx, softwareTitleIconStore, time.Now().Add(-time.Minute))
}

func cleanupUnusedBootstrapPackagesCronJob(ctx context.Context, ds fleet.Datastore, bootstrapPackageStore fleet.MDMBootstrapPackageStore, maxRunTime time.Duration) error {
	workCtx, cancel := context.WithTimeout(ctx, maxRunTime)
	defer cancel()

	// remove only those unused created more than a minute ago to avoid a
	// race where we delete those created after the mysql query to get those
	// in use.
	return ds.CleanupUnusedBootstrapPackages(workCtx, bootstrapPackageStore, time.Now().Add(-time.Minute))
}

// buildChartScopeResolver returns a per-dataset scope resolver for the chart
// collection cron. It computes (skip, disabledFleetIDs) from the license and the
// global and per-team historical-data flags. Extracted from the cron closure so
// it can be unit-tested without spinning up a schedule.
func buildChartScopeResolver(appCfg *fleet.AppConfig, teams []*fleet.Team, isPremium bool, logger *slog.Logger) chart_api.CollectScopeFn {
	return func(name string) (skip bool, disabledFleetIDs []uint) {
		if name == chart_api.MetricCVE && !isPremium {
			return true, nil
		}

		ok, err := appCfg.Features.HistoricalData.Enabled(name)
		if err != nil {
			// Unknown dataset — fall back to enabled with no team filter.
			// The chart service is the source of truth for which datasets are
			// registered; an unknown name here means a new dataset was added
			// without a corresponding entry in Enabled().
			if logger != nil {
				logger.WarnContext(context.Background(), "chart scope: unknown dataset", "dataset", name, "err", err)
			}
			return false, nil
		}
		if !ok {
			return true, nil
		}
		var disabled []uint
		for _, t := range teams {
			tok, terr := t.Config.Features.HistoricalData.Enabled(name)
			if terr == nil && !tok {
				disabled = append(disabled, t.ID)
			}
		}
		return false, disabled
	}
}

func newChartDataCollectionSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	chartSvc chart_api.Service,
	isPremium bool,
	logger *slog.Logger,
) (*schedule.Schedule, error) {
	const (
		name            = string(fleet.CronChartDataCollection)
		defaultInterval = 1 * time.Hour
	)
	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		schedule.WithLogger(logger.With("cron", name)),
		schedule.WithJob("collect_chart_datasets", func(ctx context.Context) error {
			// Build a per-dataset scope resolver from AppConfig + team configs.
			// Loaded fresh each tick so config changes take effect without
			// a process restart. Failures here halt this tick so that we don't
			// collect data that we shouldn't (i.e. from disabled teams or datasets).
			// The cron retries on its next interval.
			appCfg, err := ds.AppConfig(ctx)
			if err != nil {
				logger.ErrorContext(ctx, "load app config for chart scope", "err", err)
				return ctxerr.Wrap(ctx, err, "load app config for chart scope")
			}
			teams, err := ds.ListTeams(ctx,
				fleet.TeamFilter{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}},
				fleet.ListOptions{},
			)
			if err != nil {
				logger.ErrorContext(ctx, "list fleets for chart scope", "err", err)
				return ctxerr.Wrap(ctx, err, "list teams for chart scope")
			}
			return chartSvc.CollectDatasets(ctx, time.Now(), buildChartScopeResolver(appCfg, teams, isPremium, logger))
		}),
	)

	return s, nil
}

func newFrequentCleanupsSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	lq fleet.LiveQueryStore,
	logger *slog.Logger,
) (*schedule.Schedule, error) {
	const (
		name            = string(fleet.CronFrequentCleanups)
		defaultInterval = 15 * time.Minute
	)
	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		// Using leader for the lock to be backwards compatilibity with old deployments.
		schedule.WithAltLockID("leader_frequent_cleanups"),
		schedule.WithLogger(logger.With("cron", name)),
		// Run cleanup jobs first.
		schedule.WithJob("redis_live_queries", func(ctx context.Context) error {
			// It's necessary to avoid lingering live queries in case of:
			// - (Unknown) bug in the implementation, or,
			// - Redis is so overloaded already that the lq.StopQuery in svc.CompleteCampaign fails to execute, or,
			// - MySQL is so overloaded that ds.SaveDistributedQueryCampaign in svc.CompleteCampaign fails to execute.
			names, err := lq.LoadActiveQueryNames()
			if err != nil {
				return err
			}
			ids := stringSliceToUintSlice(ctx, names, logger)
			completed, err := ds.GetCompletedCampaigns(ctx, ids)
			if err != nil {
				return err
			}
			err = lq.CleanupInactiveQueries(ctx, completed)
			return err
		}),
	)

	return s, nil
}

func newQueryResultsCleanupSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	liveQueryStore fleet.LiveQueryStore,
	logger *slog.Logger,
) (*schedule.Schedule, error) {
	const (
		name            = string(fleet.CronQueryResultsCleanup)
		defaultInterval = 1 * time.Minute
	)
	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		schedule.WithLogger(logger.With("cron", name)),
		// Runs first so the excess cleanup's counts don't include rows about to be deleted.
		schedule.WithJob("cleanup_stale_query_results", func(ctx context.Context) error {
			return ds.CleanupStaleQueryResults(ctx)
		}),
		schedule.WithJob("cleanup_excess_query_results", func(ctx context.Context) error {
			appConfig, err := ds.AppConfig(ctx)
			if err != nil {
				return err
			}
			// Results are stored per host, so raising the cap to the host count
			// bounds each report to one row per host while letting one-row-per-host
			// reports cover the whole fleet. Cached in Redis for the ingest path.
			hostCount, err := ds.CountAllHosts(ctx)
			if err != nil {
				// Fall back to the last cached count. Without any count the cap would drop to
				// the configured value and the cleanup could delete valid rows, so skip this
				// tick instead.
				logger.WarnContext(ctx, "failed to count hosts for query report cap", "err", err)
				var ok bool
				if hostCount, ok, err = liveQueryStore.GetQueryReportsHostCount(); err != nil {
					return ctxerr.Wrap(ctx, err, "get query reports host count from redis")
				}
				if !ok {
					return ctxerr.New(ctx, "query reports host count unavailable from database and redis")
				}
			} else if err := liveQueryStore.SetQueryReportsHostCount(hostCount); err != nil {
				logger.WarnContext(ctx, "failed to set query reports host count in redis", "err", err)
			}
			maxRows := appConfig.ServerSettings.GetEffectiveQueryReportCap(hostCount)
			queryCounts, err := ds.CleanupExcessQueryResultRows(ctx, maxRows)
			if err != nil {
				return err
			}
			// Sync Redis counters to actual database row counts
			for queryID, count := range queryCounts {
				if err := liveQueryStore.SetQueryResultsCount(queryID, count); err != nil {
					logger.WarnContext(ctx, "failed to set query results count in redis", "query_id", queryID, "err", err)
				}
			}
			return nil
		}),
		schedule.WithJob("update_query_results_last_fetched", func(ctx context.Context) error {
			return service.UpdateQueryResultsLastFetched(ctx, ds, liveQueryStore)
		}),
	)

	return s, nil
}

func verifyDiskEncryptionKeys(
	ctx context.Context,
	logger *slog.Logger,
	ds fleet.Datastore,
) error {
	appCfg, err := ds.AppConfig(ctx)
	if err != nil {
		logger.ErrorContext(ctx, "unable to get app config", "details", err)
		return ctxerr.Wrap(ctx, err, "fetching app config")
	}

	if !appCfg.MDM.EnabledAndConfigured {
		logger.InfoContext(ctx, "skipping verification of macOS encryption keys as MDM is not fully configured")
		return nil
	}

	keys, err := ds.GetUnverifiedDiskEncryptionKeys(ctx)
	if err != nil {
		logger.ErrorContext(ctx, "unable to get unverified disk encryption keys from the database", "details", err)
		return err
	}

	// Include previously-rolled-over CA certs so keys escrowed against an
	// earlier CA still decrypt with the (unchanged) private key.
	caCerts, caKey, err := assets.CACertsAndKeyForDecryption(ctx, ds)
	if err != nil {
		logger.ErrorContext(ctx, "unable to get CA certs and key", "details", err)
		return ctxerr.Wrap(ctx, err, "parsing SCEP keypair")
	}

	decryptable := []uint{}
	undecryptable := []uint{}
	var latest time.Time
	for _, key := range keys {
		if key.UpdatedAt.After(latest) {
			latest = key.UpdatedAt
		}
		if _, err := mdm.DecryptBase64CMSWithCerts(key.Base64Encrypted, caKey, caCerts); err != nil {
			undecryptable = append(undecryptable, key.HostID)
			continue
		}
		decryptable = append(decryptable, key.HostID)
	}

	if err := ds.SetHostsDiskEncryptionKeyStatus(ctx, decryptable, true, latest); err != nil {
		logger.ErrorContext(ctx, "unable to update decryptable status", "details", err)
		return err
	}
	if err := ds.SetHostsDiskEncryptionKeyStatus(ctx, undecryptable, false, latest); err != nil {
		logger.ErrorContext(ctx, "unable to update decryptable status", "details", err)
		return err
	}

	return nil
}

func newUsageStatisticsSchedule(ctx context.Context, instanceID string, ds fleet.Datastore, config config.FleetConfig, logger *slog.Logger) (*schedule.Schedule, error) {
	const (
		name            = string(fleet.CronUsageStatistics)
		defaultInterval = 1 * time.Hour
	)
	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		schedule.WithLogger(logger.With("cron", name)),
		schedule.WithJob(
			"try_send_statistics",
			func(ctx context.Context) error {
				// NOTE(mna): this is not a route from the fleet server (not in server/service/handler.go) so it
				// will not automatically support the /latest/ versioning. Leaving it as /v1/ for that reason.
				return trySendStatistics(ctx, ds, fleet.StatisticsFrequency, "https://fleetdm.com/api/v1/webhooks/receive-usage-analytics", config, logger)
			},
		),
	)

	return s, nil
}

func trySendStatistics(ctx context.Context, ds fleet.Datastore, frequency time.Duration, url string, config config.FleetConfig, logger *slog.Logger) error {
	ac, err := ds.AppConfig(ctx)
	if err != nil {
		return err
	}

	// If the license is Premium, we should always send usage statisics.
	if !ac.ServerSettings.EnableAnalytics && license.IsAllowDisableTelemetry(ctx) {
		return nil
	}

	stats, shouldSend, err := ds.ShouldSendStatistics(ctx, frequency, config)
	if err != nil {
		return err
	}
	if !shouldSend {
		return nil
	}

	if err := server.PostJSONWithTimeout(ctx, url, stats, logger); err != nil {
		return err
	}

	if err := ds.CleanupStatistics(ctx); err != nil {
		return err
	}

	return ds.RecordStatisticsSent(ctx)
}

// newAppleMDMDEPProfileAssigner creates the schedule to run the DEP syncer+assigner.
// The DEP syncer+assigner fetches devices from Apple Business (aka AB) and applies
// the current configured DEP profile to them.
func newAppleMDMDEPProfileAssigner(
	ctx context.Context,
	instanceID string,
	periodicity time.Duration,
	ds fleet.Datastore,
	depStorage *mysql.NanoDEPStorage,
	logger *slog.Logger,
) (*schedule.Schedule, error) {
	const name = string(fleet.CronAppleMDMDEPProfileAssigner)
	logger = logger.With("cron", name, "component", "nanodep-syncer")
	s := schedule.New(
		ctx, name, instanceID, periodicity, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithJob("dep_syncer", appleMDMDEPSyncerJob(ds, depStorage, logger)),
	)

	return s, nil
}

func appleMDMDEPSyncerJob(
	ds fleet.Datastore,
	depStorage *mysql.NanoDEPStorage,
	logger *slog.Logger,
) func(context.Context) error {
	var fleetSyncer *apple_mdm.DEPService
	return func(ctx context.Context) error {
		appCfg, err := ds.AppConfig(ctx)
		if err != nil {
			return ctxerr.Wrap(ctx, err, "retrieving app config")
		}

		if !appCfg.MDM.AppleBMEnabledAndConfigured {
			return nil
		}

		// As part of the DB migration of the single ABM token to the multi-ABM
		// token world (where the token was migrated from mdm_config_assets to
		// abm_tokens), we need to complete migration of the existing token as
		// during the DB migration we didn't have the organization name, apple id
		// and renewal date.
		incompleteToken, err := ds.GetABMTokenByOrgName(ctx, "")
		if err != nil && !fleet.IsNotFound(err) {
			return ctxerr.Wrap(ctx, err, "retrieving migrated ABM token")
		}
		if incompleteToken != nil {
			logger.InfoContext(ctx, "migrated ABM token found, updating its metadata")
			if err := apple_mdm.SetABMTokenMetadata(ctx, incompleteToken, depStorage, ds, logger, false); err != nil {
				return ctxerr.Wrap(ctx, err, "updating migrated ABM token metadata")
			}
			if err := ds.SaveABMToken(ctx, incompleteToken); err != nil {
				return ctxerr.Wrap(ctx, err, "saving updated migrated ABM token")
			}
			logger.InfoContext(ctx, "completed migration of existing ABM token")
		}

		if fleetSyncer == nil {
			fleetSyncer = apple_mdm.NewDEPService(ds, depStorage, logger)
		}

		return fleetSyncer.RunAssigner(ctx)
	}
}

func newAppleMDMProfileManagerSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	commander *apple_mdm.MDMAppleCommander,
	redisKeyValue fleet.AdvancedKeyValueStore,
	logger *slog.Logger,
	certProfilesLimit int,
	useOneTimeEnrollSecrets bool,
) (*schedule.Schedule, error) {
	const (
		name = string(fleet.CronMDMAppleProfileManager)
		// Note: per a request from #g-product we are running this cron
		// every 30 seconds, we should re-evaluate how we handle the
		// cron interval as we scale to more hosts.
		defaultInterval = 30 * time.Second
	)

	logger = logger.With("cron", name)
	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithJob("manage_apple_profiles", func(ctx context.Context) error {
			return service.ReconcileAppleProfilesBatched(ctx, ds, commander, redisKeyValue, logger, certProfilesLimit, useOneTimeEnrollSecrets)
		}),
		schedule.WithJob("manage_apple_declarations", func(ctx context.Context) error {
			return service.ReconcileAppleDeclarationsBatched(ctx, ds, commander, logger)
		}),
		schedule.WithJob("manage_apple_device_names", func(ctx context.Context) error {
			return service.ReconcileHostDeviceNames(ctx, ds, commander, logger)
		}),
	)

	return s, nil
}

func newWindowsMDMProfileManagerSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	logger *slog.Logger,
	useOneTimeEnrollSecrets bool,
) (*schedule.Schedule, error) {
	const (
		name = string(fleet.CronMDMWindowsProfileManager)
		// Note: per a request from #g-product we are running this cron
		// every 30 seconds, we should re-evaluate how we handle the
		// cron interval as we scale to more hosts.
		defaultInterval = 30 * time.Second
	)

	logger = logger.With("cron", name)
	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithJob("manage_windows_profiles", func(ctx context.Context) error {
			return service.ReconcileWindowsProfiles(ctx, ds, logger, useOneTimeEnrollSecrets)
		}),
	)

	return s, nil
}

func newAndroidMDMProfileManagerSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	logger *slog.Logger,
	licenseKey string,
	androidAgentConfig config.AndroidAgentConfig,
	batchSize int,
	redisPool fleet.RedisPool,
	oneTimeEnrollSecrets bool,
) (*schedule.Schedule, error) {
	const (
		name            = string(fleet.CronMDMAndroidProfileManager)
		defaultInterval = 30 * time.Second
	)

	logger = logger.With("cron", name)
	retryCounter := redis_install_attempts.New(redisPool, redis_install_attempts.AppStoreAppPrefix)
	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithJob("manage_android_profiles", func(ctx context.Context) error {
			return android_svc.ReconcileProfiles(ctx, ds, logger, licenseKey, androidAgentConfig, batchSize, retryCounter,
				android_svc.WithReconcileOneTimeEnrollSecrets(oneTimeEnrollSecrets))
		}),
	)

	return s, nil
}

func newMDMAppleServiceDiscoverySchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	depStorage *mysql.NanoDEPStorage,
	logger *slog.Logger,
	urlPrefix string,
) (*schedule.Schedule, error) {
	const name = "mdm_service_discovery"
	interval := 1 * time.Hour
	logger = logger.With("cron", name)
	s := schedule.New(
		ctx, name, instanceID, interval, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithJob("mdm_apple_account_driven_enrollment_profile", func(ctx context.Context) error {
			return service.EnsureMDMAppleServiceDiscovery(ctx, ds, depStorage, logger, urlPrefix)
		}),
	)
	return s, nil
}

func newMDMAPNsPusher(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	commander *apple_mdm.MDMAppleCommander,
	interval time.Duration,
	logger *slog.Logger,
) (*schedule.Schedule, error) {
	const name = string(fleet.CronAppleMDMAPNsPusher)

	if intervalEnv := dev_mode.Env("FLEET_DEV_CUSTOM_APNS_PUSHER_INTERVAL"); intervalEnv != "" {
		var err error
		interval, err = time.ParseDuration(intervalEnv)
		if err != nil {
			logger.WarnContext(ctx, "invalid duration provided for FLEET_DEV_CUSTOM_APNS_PUSHER_INTERVAL, using default interval")
			interval = 1 * time.Minute
		}
	}

	logger = logger.With("cron", name)
	s := schedule.New(
		ctx, name, instanceID, interval, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithJob("apns_push_to_pending_hosts", func(ctx context.Context) error {
			return apnsPusherJob(ctx, ds, commander, logger)
		}),
	)

	return s, nil
}

// apnsMaxRunTime caps one run of either APNs push cron. The schedule context
// carries no deadline, so without a cap a large backlog against a slow APNs
// (each request is individually bounded, but there can be many) holds the
// schedule for hours. Cutting a run short loses nothing: pushes already sent
// stand, and the rest are picked up on the next tick — the pusher re-queries
// pending commands and the sweep resumes from its persisted cursor.
const apnsMaxRunTime = 10 * time.Minute

func apnsPusherJob(ctx context.Context, ds fleet.Datastore, commander *apple_mdm.MDMAppleCommander, logger *slog.Logger) error {
	ctx, cancel := context.WithTimeout(ctx, apnsMaxRunTime)
	defer cancel()

	appCfg, err := ds.AppConfig(ctx)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "retrieving app config")
	}

	if !appCfg.MDM.EnabledAndConfigured {
		return nil
	}

	return service.SendPushesToPendingDevices(ctx, ds, commander, logger)
}

// Caps a run so slow scans can't hold the hourly schedule; each batch is its own transaction and the rest waits for the next tick.
const appleCommandCleanupMaxRunTime = 10 * time.Minute

func cleanupAppleMDMCommandsJob(ctx context.Context, ds fleet.Datastore, stateStore fleet.MDMAppleCommandCleanupStateStore, cfg config.MDMConfig, logger *slog.Logger) error {
	ctx, cancel := context.WithTimeout(ctx, appleCommandCleanupMaxRunTime)
	defer cancel()

	appCfg, err := ds.AppConfig(ctx)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "retrieving app config")
	}
	if !appCfg.MDM.EnabledAndConfigured {
		return nil
	}

	state, err := stateStore.GetMDMAppleCommandCleanupState(ctx)
	if err != nil {
		// a lost cursor only costs a restart from the oldest rows
		logger.WarnContext(ctx, "failed to read apple mdm command cleanup state; scans restart from the oldest rows", "err", err)
		state = nil
	}
	logger.InfoContext(ctx, "apple mdm command cleanup starting", "cursors", state)

	state, stats, err := ds.CleanupNanoCommands(ctx, fleet.MDMAppleCommandCleanupOptions{
		ShortRetention:    cfg.AppleCommandCleanupShortRetention,
		StandardRetention: cfg.AppleCommandCleanupStandardRetention,
		MaxRowDeletions:   cfg.AppleCommandCleanupMaxRowDeletionsPerRun,
		MaxCmdDeletions:   cfg.AppleCommandCleanupMaxCmdDeletionsPerRun,
	}, state)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "cleanup apple mdm commands")
	}
	if err := stateStore.SetMDMAppleCommandCleanupState(ctx, state); err != nil {
		return ctxerr.Wrap(ctx, err, "save apple mdm command cleanup state")
	}
	logger.InfoContext(ctx, "cleaned up apple mdm commands",
		"inactive_pairs_deleted", stats.InactivePairsDeleted,
		"short_retention_pairs_deleted", stats.ShortPairsDeleted,
		"standard_retention_pairs_deleted", stats.StandardPairsDeleted,
		"commands_deleted", stats.CommandsDeleted,
		"orphan_commands_deleted", stats.OrphanCommandsDeleted,
		"cursors", state)
	if stats.RowBudgetExhausted || stats.CmdBudgetExhausted {
		logger.WarnContext(ctx, "apple mdm command cleanup stopped early, remaining rows will be cleaned on the next run",
			"row_budget_exhausted", stats.RowBudgetExhausted,
			"command_budget_exhausted", stats.CmdBudgetExhausted)
	}
	return nil
}

func apnsSweepJob(ctx context.Context, ds fleet.Datastore, commander *apple_mdm.MDMAppleCommander, logger *slog.Logger, interval time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, apnsMaxRunTime)
	defer cancel()

	return apple_mdm.SweepAPNsPushes(ctx, ds, commander, logger, interval)
}

// newMDMAPNsSweepSchedule runs the APNs sweep: one bounded page of enabled
// enrollments per tick, re-pushing any silent for more than a day, one lap
// per ~24h. Registered instead of the legacy per-minute pusher unless the
// FLEET_MDM_APPLE_LEGACY_APNS_PUSHER_INTERVAL rollback lever is set.
func newMDMAPNsSweepSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	commander *apple_mdm.MDMAppleCommander,
	interval time.Duration,
	logger *slog.Logger,
) (*schedule.Schedule, error) {
	const name = string(fleet.CronAppleMDMAPNsSweep)

	if interval <= 0 {
		logger.WarnContext(ctx, "invalid mdm.apple_apns_sweep_interval, using 1m")
		interval = 1 * time.Minute
	}

	logger = logger.With("cron", name)
	s := schedule.New(
		ctx, name, instanceID, interval, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithJob("apns_sweep", func(ctx context.Context) error {
			return apnsSweepJob(ctx, ds, commander, logger, interval)
		}),
	)

	return s, nil
}

func cleanupCronStatsOnShutdown(ctx context.Context, ds fleet.Datastore, logger *slog.Logger, instanceID string) {
	if err := ds.UpdateAllCronStatsForInstance(ctx, instanceID, fleet.CronStatsStatusPending, fleet.CronStatsStatusCanceled); err != nil {
		logger.ErrorContext(ctx, "cancel pending cron stats for instance", "details", err)
	}
}

func newActivitiesStreamingSchedule(
	ctx context.Context,
	instanceID string,
	activitySvc activity_api.Service,
	ds fleet.Datastore,
	logger *slog.Logger,
	auditLogger activity_api.JSONLogger,
) (*schedule.Schedule, error) {
	const (
		name     = string(fleet.CronActivitiesStreaming)
		interval = 5 * time.Minute
	)
	logger = logger.With("cron", name)
	s := schedule.New(
		ctx, name, instanceID, interval, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithJob(
			"cron_activities_streaming",
			func(ctx context.Context) error {
				// Use system context for authorization since cron jobs don't have a user context
				systemCtx := viewer.NewSystemContext(ctx)
				return activitySvc.StreamActivities(systemCtx, auditLogger)
			},
		),
	)
	return s, nil
}

func newHostVitalsLabelMembershipSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	logger *slog.Logger,
) (*schedule.Schedule, error) {
	const (
		name     = string(fleet.CronHostVitalsLabelMembership)
		interval = 5 * time.Minute
	)
	logger = logger.With("cron", name)
	s := schedule.New(
		ctx, name, instanceID, interval, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithJob(
			"cron_host_vitals_label_membership",
			func(ctx context.Context) error {
				return cronHostVitalsLabelMembership(ctx, ds)
			},
		),
	)
	return s, nil
}

func cronHostVitalsLabelMembership(
	ctx context.Context,
	ds fleet.Datastore,
) error {
	// Get all labels. We don't have a function for labels by membership type
	// so we'll filter them later.
	//
	// We use a global admin filter so that fleet/team-scoped labels are included.
	// An empty TeamFilter (nil User) falls back to the "global-only" filter
	// (l.team_id IS NULL), which would silently exclude every fleet-scoped host
	// vitals label and leave them unpopulated. See #46869.
	labels, err := ds.ListLabels(ctx, fleet.TeamFilter{User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)}}, fleet.ListOptions{
		PerPage: 0, // No limit.
	}, false)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "list labels")
	}
	// Iterate over all labels.
	for _, label := range labels {
		// Skip ones that aren't host vitals labels.
		if label.LabelMembershipType != fleet.LabelMembershipTypeHostVitals {
			continue
		}
		// Update membership for the label. The changed host IDs are consumed
		// by the config ETag invalidation decorator wrapping ds; nothing to
		// do with them here.
		_, _, err = ds.UpdateLabelMembershipByHostCriteria(ctx, label)
		if err != nil {
			return ctxerr.Wrapf(ctx, err, "update label membership for label %d (%s)", label.ID, label.Name)
		}
	}
	return nil
}

func newBatchActivityCompletionCheckerSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	logger *slog.Logger,
) (*schedule.Schedule, error) {
	const (
		name     = string(fleet.CronBatchActivityCompletionChecker)
		interval = 5 * time.Minute
	)
	logger = logger.With("cron", name)
	s := schedule.New(
		ctx, name, instanceID, interval, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithJob(
			"cron_batch_activity_completion_checker",
			func(ctx context.Context) error {
				return cronBatchActivityCompletionChecker(ctx, ds)
			},
		),
	)
	return s, nil
}

func cronBatchActivityCompletionChecker(
	ctx context.Context,
	ds fleet.Datastore,
) error {
	if err := ds.MarkActivitiesAsCompleted(ctx); err != nil {
		return ctxerr.Wrap(ctx, err, "mark batch activities as completed")
	}
	// TODO -- add an entry in the global feed for each completed activity?
	return nil
}

func stringSliceToUintSlice(ctx context.Context, s []string, logger *slog.Logger) []uint {
	result := make([]uint, 0, len(s))
	for _, v := range s {
		i, err := strconv.ParseUint(v, 10, 64)
		if err != nil {
			logger.WarnContext(ctx, "failed to parse string to uint", "string", v, "err", err)
			continue
		}
		result = append(result, uint(i))
	}
	return result
}

// newIPhoneIPadRefetcher will enqueue DeviceInformation commands on iOS/iPadOS devices
// to refetch their host details.
//
// See https://developer.apple.com/documentation/devicemanagement/get_device_information.
//
// We will refetch iPhones/iPads every 1 hour (to match the default
// detail interval of all (osquery-capable) hosts in Fleet).
func newIPhoneIPadRefetcher(
	ctx context.Context,
	instanceID string,
	periodicity time.Duration,
	ds fleet.Datastore,
	commander *apple_mdm.MDMAppleCommander,
	logger *slog.Logger,
	newActivityFn apple_mdm.NewActivityFunc,
	batchSize int,
) (*schedule.Schedule, error) {
	const name = string(fleet.CronAppleMDMIPhoneIPadRefetcher)
	logger = logger.With("cron", name, "component", "iphone-ipad-refetcher")
	s := schedule.New(
		ctx, name, instanceID, periodicity, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithJob("cron_iphone_ipad_refetcher", func(ctx context.Context) error {
			return apple_mdm.IOSiPadOSRefetch(ctx, ds, commander, logger, newActivityFn, batchSize)
		}),
	)

	return s, nil
}

// cronUninstallSoftwareMigration will update uninstall scripts for software.
// Once all customers are using on Fleet 4.57 or later, this job can be removed.
func cronUninstallSoftwareMigration(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	softwareInstallStore fleet.SoftwareInstallerStore,
	logger *slog.Logger,
) (*schedule.Schedule, error) {
	const (
		name            = string(fleet.CronUninstallSoftwareMigration)
		defaultInterval = 24 * time.Hour
	)
	logger = logger.With("cron", name, "component", name)
	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithRunOnce(true),
		schedule.WithJob(name, func(ctx context.Context) error {
			return eeservice.UninstallSoftwareMigration(ctx, ds, softwareInstallStore, logger)
		}),
	)
	return s, nil
}

// cronUpgradeCodeSoftwareMigration will update upgrade codes for MSI packages.
// Once all customers are using on Fleet 4.72 or later, this job can be removed.
func cronUpgradeCodeSoftwareMigration(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	softwareInstallStore fleet.SoftwareInstallerStore,
	logger *slog.Logger,
) (*schedule.Schedule, error) {
	const (
		name            = string(fleet.CronUpgradeCodeSoftwareMigration)
		defaultInterval = 24 * time.Hour
		priorJobDiff    = -(defaultInterval - 30*time.Second)
	)
	logger = logger.With("cron", name, "component", name)
	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithRunOnce(true),
		// ensures it runs a few seconds after Fleet is started
		schedule.WithDefaultPrevRunCreatedAt(time.Now().Add(priorJobDiff)),
		schedule.WithJob(name, func(ctx context.Context) error {
			return eeservice.UpgradeCodeMigration(ctx, ds, softwareInstallStore, logger)
		}),
	)
	return s, nil
}

func newMaintainedAppSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	logger *slog.Logger,
) (*schedule.Schedule, error) {
	const (
		name            = string(fleet.CronMaintainedApps)
		defaultInterval = 1 * time.Hour
		priorJobDiff    = -(defaultInterval - 30*time.Second)
	)

	logger = logger.With("cron", name)
	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		schedule.WithLogger(logger),
		// ensures it runs a few seconds after Fleet is started
		schedule.WithDefaultPrevRunCreatedAt(time.Now().Add(priorJobDiff)),
		schedule.WithJob("refresh_maintained_apps", func(ctx context.Context) error {
			return maintained_apps.SyncAppsList(ctx, ds)
		}),
		schedule.WithJob("reconcile_macos_maintained_app_names", func(ctx context.Context) error {
			return ds.ReconcileMaintainedAppSoftwareNames(ctx)
		}),
	)

	return s, nil
}

// newWindowsMaintainedAppTitlesSchedule merges Windows software titles whose
// reported name embeds the version (e.g. "Granola 7.373.2") onto the title owned
// by the Fleet-maintained app's installer ("Granola").
//
// This is deliberately not a job on the Fleet-maintained apps schedule: it reads
// only local installer and software title state, so it must keep running even when
// the catalog fetch fails or the instance is not Premium. It is also not a job on
// cleanups_then_aggregation, so that back-dating the first run to shortly after
// startup — which is what makes existing mismatched titles heal on upgrade without
// manual action — does not change the startup behaviour of that schedule's other
// jobs.
func newWindowsMaintainedAppTitlesSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	logger *slog.Logger,
) (*schedule.Schedule, error) {
	const (
		name            = string(fleet.CronWindowsMaintainedAppTitles)
		defaultInterval = 1 * time.Hour
		priorJobDiff    = -(defaultInterval - 30*time.Second)
	)

	logger = logger.With("cron", name)
	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		schedule.WithLogger(logger),
		// ensures it runs a few seconds after Fleet is started
		schedule.WithDefaultPrevRunCreatedAt(time.Now().Add(priorJobDiff)),
		schedule.WithJob("reconcile_windows_maintained_app_titles", func(ctx context.Context) error {
			return ds.ReconcileWindowsMaintainedAppSoftwareTitles(ctx)
		}),
	)

	return s, nil
}

func newMaintainedAppsAutoUpdateSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	softwareInstallStore fleet.SoftwareInstallerStore,
	triggerPolicyMembershipCleanup func(context.Context),
	logger *slog.Logger,
) (*schedule.Schedule, error) {
	const (
		name            = string(fleet.CronMaintainedAppsAutoUpdate)
		defaultInterval = 1 * time.Hour
		priorJobDiff    = -(defaultInterval - 30*time.Second)
		maxRunTime      = 55 * time.Minute
	)

	logger = logger.With("cron", name)
	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		schedule.WithLogger(logger),
		// ensures it runs a few seconds after Fleet is started
		schedule.WithDefaultPrevRunCreatedAt(time.Now().Add(priorJobDiff)),
		schedule.WithJob("maintained_apps_auto_update", func(ctx context.Context) error {
			workCtx, cancel := context.WithTimeout(ctx, maxRunTime)
			defer cancel()

			err := eeservice.AutoUpdateFleetMaintainedApps(workCtx, ds, softwareInstallStore, logger)
			// When the update changed a patch policy's query, it marked the policy's old results for cleanup. This starts that cleanup.
			triggerPolicyMembershipCleanup(ctx)
			return err
		}),
	)

	return s, nil
}

func newRefreshVPPAppVersionsSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	logger *slog.Logger,
	vppAppsConfig apple_apps.Config,
) (*schedule.Schedule, error) {
	const (
		name            = string(fleet.CronRefreshVPPAppVersions)
		defaultInterval = 1 * time.Hour
	)

	logger = logger.With("cron", name)
	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithJob("refresh_vpp_app_version", func(ctx context.Context) error {
			return vpp.RefreshVersions(ctx, ds, vppAppsConfig)
		}),
	)

	return s, nil
}

// newIPhoneIPadReviver sends APNs push notifications to iPhone/iPad devices
// that were deleted from Fleet but are still enrolled in Fleet MDM as BYOD
// devices (ADE devices are never deleted from Fleet, their phantom host entry
// always persists).
func newIPhoneIPadReviver(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	commander *apple_mdm.MDMAppleCommander,
	logger *slog.Logger,
) (*schedule.Schedule, error) {
	const name = string(fleet.CronAppleMDMIPhoneIPadReviver)
	logger = logger.With("cron", name, "component", "iphone-ipad-reviver")
	s := schedule.New(
		ctx, name, instanceID, 1*time.Hour, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithJob("cron_iphone_ipad_reviver", func(ctx context.Context) error {
			return apple_mdm.IOSiPadOSRevive(ctx, ds, commander, logger)
		}),
	)

	return s, nil
}

func unblockHostsUpcomingActivityQueueCronJob(ctx context.Context, ds fleet.Datastore, logger *slog.Logger, maxHosts int, skipFleetInitiated bool) error {
	unblocked, err := ds.UnblockHostsUpcomingActivityQueue(ctx, maxHosts, skipFleetInitiated)
	// per-host isolation in the datastore means a partial failure still unblocks the
	// healthy hosts, so report progress before returning the error
	if unblocked > 0 {
		logger.InfoContext(ctx, "unblocked hosts upcoming activity queue",
			"hosts_unblocked", unblocked,
			"max_hosts", maxHosts,
			// unblocked == max means more hosts are likely still blocked
			"cap_reached", unblocked == maxHosts,
		)
	}
	return err
}

func newUpcomingActivitiesSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	logger *slog.Logger,
	installReapTimeout time.Duration,
	verifyTimeout time.Duration,
	newActivityFn fleet.NewActivityFunc,
	fleetInitiatedReleaseEnabled bool,
) (*schedule.Schedule, error) {
	const (
		name            = string(fleet.CronUpcomingActivitiesMaintenance)
		defaultInterval = 10 * time.Minute
	)
	logger = logger.With("cron", name)

	opts := []schedule.Option{schedule.WithLogger(logger)}
	if installReapTimeout > 0 {
		// Both timeouts age an acknowledged install from the same instant, its command
		// result's updated_at, so a reap timeout under the verification budget would fail
		// installs verification was still entitled to be working on. Raised rather than
		// honoured, since it asks Fleet to give up before it has finished trying.
		if installReapTimeout < verifyTimeout {
			logger.WarnContext(ctx, "raising stuck app install reap timeout to the verification timeout",
				"vpp_install_reap_timeout", installReapTimeout.String(),
				"vpp_verify_timeout", verifyTimeout.String())
			installReapTimeout = verifyTimeout
		}
		// Registered ahead of the unblock job so that if a reap frees a head but leaves
		// nothing activated, the unblock job catches it in this run rather than the next.
		opts = append(opts, schedule.WithJob("reap_stuck_activated_mdm_installs", func(ctx context.Context) error {
			const maxReapHosts = 500
			return service.ReapStuckMDMInstalls(ctx, ds, logger, newActivityFn, installReapTimeout, maxReapHosts)
		}))
	} else {
		// Left unregistered rather than run with a non-positive timeout, which would fail
		// every activated install on the fleet instead of none.
		logger.InfoContext(ctx, "stuck app install reaper disabled by configuration",
			"vpp_install_reap_timeout", installReapTimeout.String())
	}
	opts = append(opts, schedule.WithJob("unblock_hosts_upcoming_activity_queue", func(ctx context.Context) error {
		const maxUnblockHosts = 500
		// when the fleet-initiated release budget is enabled, hosts waiting
		// solely on deferred fleet-initiated activities are not blocked — they
		// belong to the release cron, and unblocking them here would bypass
		// its budget
		return unblockHostsUpcomingActivityQueueCronJob(ctx, ds, logger, maxUnblockHosts, fleetInitiatedReleaseEnabled)
	}))

	return schedule.New(ctx, name, instanceID, defaultInterval, ds, ds, opts...), nil
}

// newFleetInitiatedActivitiesReleaseSchedule activates deferred
// fleet-initiated upcoming activities (policy-automation installs and
// scripts) at the configured hosts-per-minute budget, pacing the downstream
// execution and result-ingestion load. Only registered when
// activity.fleet_initiated_release_per_minute > 0.
func newFleetInitiatedActivitiesReleaseSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	logger *slog.Logger,
	hostsPerMinute int,
) (*schedule.Schedule, error) {
	const (
		name            = string(fleet.CronFleetInitiatedActivitiesRelease)
		defaultInterval = 1 * time.Minute
	)
	logger = logger.With("cron", name)

	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithJob("release_fleet_initiated_activities", func(ctx context.Context) error {
			// a partial failure still releases the healthy hosts (per-host
			// isolation in the datastore), so log progress before returning
			// any per-host activation errors
			released, err := ds.ReleaseFleetInitiatedUpcomingActivities(ctx, hostsPerMinute)
			if released > 0 {
				logger.InfoContext(ctx, "released fleet-initiated upcoming activities",
					"hosts_released", released,
					"budget_per_minute", hostsPerMinute,
					// released == budget means more hosts are likely still waiting
					"budget_exhausted", released == hostsPerMinute,
				)
			}
			return err
		}),
	)
	return s, nil
}

func newBatchActivitiesSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	logger *slog.Logger,
) (*schedule.Schedule, error) {
	const (
		name            = string(fleet.CronScheduledBatchActivities)
		defaultInterval = 2 * time.Minute
	)

	logger = logger.With("cron", name)

	w := worker.NewWorker(ds, logger)

	scriptsJob := &worker.BatchScripts{
		Datastore: ds,
		Log:       logger,
	}

	w.Register(scriptsJob)

	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithJob("batch_activities_worker", func(ctx context.Context) error {
			if err := w.ProcessJobs(ctx); err != nil {
				return ctxerr.Wrap(ctx, err, "processing batch activity worker jobs")
			}

			return nil
		}),
	)

	return s, nil
}

// newAndroidMDMDeviceReconcilerSchedule periodically reconciles Android device existence
// with Google AMAPI and flips hosts to unenrolled if missing.
func newAndroidMDMDeviceReconcilerSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	logger *slog.Logger,
	licenseKey string,
	newActivityFn fleet.NewActivityFunc,
) (*schedule.Schedule, error) {
	const (
		name            = string(fleet.CronMDMAndroidDeviceReconciler)
		defaultInterval = 1 * time.Hour
	)

	logger = logger.With("cron", name)
	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithJob("reconcile_android_devices", func(ctx context.Context) error {
			return android_svc.ReconcileAndroidDevices(ctx, ds, logger, licenseKey, newActivityFn)
		}),
	)

	return s, nil
}

// newAndroidMDMCommandReconcilerSchedule periodically polls AMAPI for the outcome of Android MDM
// commands (Lock, Wipe, Clear passcode) that are still pending because their Pub/Sub COMMAND
// notification never arrived, so hosts don't stay stuck in a pending state.
func newAndroidMDMCommandReconcilerSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	logger *slog.Logger,
	licenseKey string,
	newActivityFn fleet.NewActivityFunc,
) (*schedule.Schedule, error) {
	const (
		name = string(fleet.CronMDMAndroidCommandReconciler)
		// Daily is enough: a dropped notification is rare, and a day of reconciliation lag is invisible
		// next to the indefinite wait an affected host has otherwise.
		defaultInterval = 24 * time.Hour
	)

	logger = logger.With("cron", name)
	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithJob("reconcile_android_commands", func(ctx context.Context) error {
			return android_svc.ReconcileAndroidCommands(ctx, ds, logger, licenseKey, newActivityFn)
		}),
	)

	return s, nil
}

func cronEnableAndroidAppReportsOnDefaultPolicy(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	logger *slog.Logger,
	androidSvc android.Service,
) (*schedule.Schedule, error) {
	const (
		name            = string(fleet.CronEnableAndroidAppReportsOnDefaultPolicy)
		defaultInterval = 24 * time.Hour
		priorJobDiff    = -(defaultInterval - 45*time.Second)
	)
	logger = logger.With("cron", name, "component", name)
	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithRunOnce(true),
		// ensures it runs a few seconds after Fleet is started
		schedule.WithDefaultPrevRunCreatedAt(time.Now().Add(priorJobDiff)),
		schedule.WithJob(name, func(ctx context.Context) error {
			return androidSvc.EnableAppReportsOnDefaultPolicy(ctx)
		}),
	)
	return s, nil
}

func cronMigrateToPerHostPolicy(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	logger *slog.Logger,
	androidSvc android.Service,
) (*schedule.Schedule, error) {
	const (
		name            = string(fleet.CronMigrateToPerHostPolicy)
		defaultInterval = 24 * time.Hour
		priorJobDiff    = -(defaultInterval - 30*time.Second)
	)
	logger = logger.With("cron", name, "component", name)
	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithRunOnce(true),
		// ensures it runs a few seconds after Fleet is started
		schedule.WithDefaultPrevRunCreatedAt(time.Now().Add(priorJobDiff)),
		schedule.WithJob(name, func(ctx context.Context) error {
			return androidSvc.MigrateToPerDevicePolicy(ctx)
		}),
	)
	return s, nil
}

// newReencryptWindowsDiskEncryptionKeysSchedule moves legacy Windows recovery keys, encrypted to the WSTEP certificate
// by older releases, onto the server private key. It is an online migration: the first run starts ten minutes after
// startup, once the agents that were waiting for the server have checked in, and runs hourly from then on. It is not
// run-once because customers upgrade from any version, so legacy rows can appear at any upgrade; a run that finds
// none costs one index probe.
func newReencryptWindowsDiskEncryptionKeysSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	config *config.FleetConfig,
	logger *slog.Logger,
) (*schedule.Schedule, error) {
	const (
		name            = string(fleet.CronReencryptWindowsDiskEncryptionKeys)
		defaultInterval = 1 * time.Hour
		priorJobDiff    = -(defaultInterval - 10*time.Minute)
	)
	logger = logger.With("cron", name)
	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		schedule.WithLogger(logger),
		// ensures it runs ten minutes after Fleet is started
		schedule.WithDefaultPrevRunCreatedAt(time.Now().Add(priorJobDiff)),
		schedule.WithJob(name, func(ctx context.Context) error {
			return service.ReencryptWSTEPDiskEncryptionKeys(ctx, logger, ds, config)
		}),
	)
	return s, nil
}

func newRecoveryLockPasswordSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	commander *apple_mdm.MDMAppleCommander,
	logger *slog.Logger,
	newActivityFn fleet.NewActivityFunc,
) (*schedule.Schedule, error) {
	const (
		name            = string(fleet.CronSendRecoveryLockCommands)
		defaultInterval = 30 * time.Second
	)

	logger = logger.With("cron", name)
	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithJob("send_recovery_lock_commands", func(ctx context.Context) error {
			return apple_mdm.SendRecoveryLockCommands(ctx, ds, commander, logger, newActivityFn)
		}),
	)

	return s, nil
}

func newManagedLocalAccountRotationSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	commander *apple_mdm.MDMAppleCommander,
	logger *slog.Logger,
	newActivityFn fleet.NewActivityFunc,
) (*schedule.Schedule, error) {
	const (
		name            = string(fleet.CronSendManagedLocalAccountRotationCommands)
		defaultInterval = 5 * time.Minute
	)

	logger = logger.With("cron", name)
	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithJob("send_managed_local_account_rotation_commands", func(ctx context.Context) error {
			return apple_mdm.SendManagedLocalAccountRotationCommands(ctx, ds, commander, logger, newActivityFn)
		}),
		// Registered separately so one platform failing does not stop the other.
		schedule.WithJob("send_windows_managed_local_account_rotation_requests", func(ctx context.Context) error {
			return microsoft_mdm.SendManagedLocalAccountRotationRequests(ctx, ds, logger, newActivityFn)
		}),
	)

	return s, nil
}

func newCleanupExpiredADUEChallengesSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	logger *slog.Logger,
) (*schedule.Schedule, error) {
	const (
		name            = string(fleet.CronCleanupExpiredADUEChallenges)
		defaultInterval = 24 * time.Hour
	)
	logger = logger.With("cron", name)
	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithJob("cleanup_expired_adue_challenges", func(ctx context.Context) error {
			if err := ds.CleanupExpiredADUEEnrollmentChallenges(ctx); err != nil {
				return ctxerr.Wrap(ctx, err, "cleaning up expired ADUE challenges")
			}
			return nil
		}),
		schedule.WithJob("cleanup_expired_dep_enrollment_challenges", func(ctx context.Context) error {
			if err := ds.CleanupExpiredMDMAppleDEPEnrollmentChallenges(ctx); err != nil {
				return ctxerr.Wrap(ctx, err, "cleaning up expired automatic enrollment challenges")
			}
			return nil
		}),
		schedule.WithJob("cleanup_apple_scep_challenges", func(ctx context.Context) error {
			if err := ds.CleanupAppleSCEPChallenges(ctx); err != nil {
				return ctxerr.Wrap(ctx, err, "cleaning up apple scep challenges")
			}
			return nil
		}),
	)

	return s, nil
}

func newEndUserNotificationsSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	notificationsSvc notifications_api.Service,
	patchNotificationKind service.PatchNotificationKind,
	logger *slog.Logger,
) (*schedule.Schedule, error) {
	const (
		name            = string(fleet.CronEndUserNotifications)
		defaultInterval = 1 * time.Minute
	)
	logger = logger.With("cron", name)
	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithJob("expire_and_queue_notifications", func(ctx context.Context) error {
			return notificationsSvc.ExpireAndQueueNotifications(ctx)
		}),
		schedule.WithJob("remind_and_install_due_patches", func(ctx context.Context) error {
			return patchNotificationKind.RemindAndInstallDuePatches(ctx)
		}),
	)

	return s, nil
}

func newAppleMDMOSUpdatesSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	logger *slog.Logger,
) (*schedule.Schedule, error) {
	const (
		name            = string(fleet.CronAppleMDMOSUpdatesSchedule)
		defaultInterval = 1 * time.Hour
	)
	logger = logger.With("cron", name)
	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithJob("apple_mdm_os_updates", func(ctx context.Context) error {
			return apple_mdm.HandleAppleMDMOSUpdates(ctx, ds, logger)
		}),
	)

	return s, nil
}

func newAppStoreAppConfigurationReconcilerSchedule(
	ctx context.Context,
	instanceID string,
	ds fleet.Datastore,
	vppInstaller fleet.AppleMDMVPPInstaller,
	redisPool fleet.RedisPool,
	logger *slog.Logger,
) (*schedule.Schedule, error) {
	const (
		name            = string(fleet.CronAppStoreAppConfigurationReconciler)
		defaultInterval = 1 * time.Minute
		maxRunTime      = 5 * time.Minute
	)

	logger = logger.With("cron", name)
	retryCounter := redis_install_attempts.New(redisPool, redis_install_attempts.AppStoreAppPrefix)
	s := schedule.New(
		ctx, name, instanceID, defaultInterval, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithJob("reconcile_apple_app_store_app_configurations", func(ctx context.Context) error {
			workCtx, cancel := context.WithTimeout(ctx, maxRunTime)
			defer cancel()
			return eeservice.ReconcileAppStoreAppConfigurations(workCtx, ds, vppInstaller, retryCounter, logger)
		}),
	)

	return s, nil
}

func newGoogleConditionalAccessSchedule(
	ctx context.Context, instanceID string, ds fleet.Datastore, clients *service.GoogleConditionalAccessClient,
	newActivityFn fleet.NewActivityFunc, logger *slog.Logger,
) (*schedule.Schedule, error) {
	return newGoogleConditionalAccessSyncerSchedule(ctx, instanceID, ds, clients, newActivityFn, logger,
		fleet.CronGoogleConditionalAccess, 5*time.Minute, "sync_google_conditional_access",
		(*service.GoogleConditionalAccessSyncer).Sync)
}

func newGoogleConditionalAccessAndroidRetrySchedule(
	ctx context.Context, instanceID string, ds fleet.Datastore, clients *service.GoogleConditionalAccessClient,
	newActivityFn fleet.NewActivityFunc, logger *slog.Logger,
) (*schedule.Schedule, error) {
	return newGoogleConditionalAccessSyncerSchedule(ctx, instanceID, ds, clients, newActivityFn, logger,
		fleet.CronGoogleConditionalAccessAndroidRetry, time.Hour, "retry_google_conditional_access_android_hosts",
		(*service.GoogleConditionalAccessSyncer).RetryAndroidHosts)
}

func newGoogleConditionalAccessSyncerSchedule(
	ctx context.Context, instanceID string, ds fleet.Datastore, clients *service.GoogleConditionalAccessClient,
	newActivityFn fleet.NewActivityFunc, logger *slog.Logger,
	name fleet.CronScheduleName, interval time.Duration, jobID string,
	job func(*service.GoogleConditionalAccessSyncer, context.Context) error,
) (*schedule.Schedule, error) {
	logger = logger.With("cron", string(name))
	syncer := service.NewGoogleConditionalAccessSyncer(ds, clients, newActivityFn, logger)
	return schedule.New(
		ctx, string(name), instanceID, interval, ds, ds,
		schedule.WithLogger(logger),
		schedule.WithJob(jobID, func(ctx context.Context) error { return job(syncer, ctx) }),
	), nil
}
