package cryptohealth

import (
	"context"
	"log/slog"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/fleet"
)

const (
	queryName     = "CryptoHealth - Certificates"
	querySQL      = "SELECT common_name, subject, issuer, not_valid_after, signing_algorithm, key_algorithm, key_strength, self_signed, path FROM certificates WHERE ca = 0"
	queryInterval = 3600
	queryPlatform = "darwin,linux,windows"
	queryLogging  = "snapshot"
)

// Scan is the main entry point called by the cron job. It ensures the
// certificate query exists, fetches accumulated results, analyzes
// certificates for health issues, and logs the findings.
func Scan(ctx context.Context, ds fleet.Datastore, logger *slog.Logger) error {
	query, err := ensureCertificateQuery(ctx, ds, logger)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "ensure certificate query")
	}

	rows, count, _, err := ds.QueryResultRows(ctx, query.ID, adminFilter(), fleet.ListOptions{
		PerPage: fleet.PerPageUnlimited,
	})
	if err != nil {
		return ctxerr.Wrap(ctx, err, "fetch certificate query results")
	}

	if count == 0 {
		logger.InfoContext(ctx, "no certificate results yet, waiting for hosts to report",
			"query_id", query.ID,
		)
		return nil
	}

	results, err := fleet.MapQueryReportResultsToRows(rows)
	if err != nil {
		return ctxerr.Wrap(ctx, err, "map query results to rows")
	}

	scan := AnalyzeCertificates(results)

	logger.InfoContext(ctx, "crypto health scan complete",
		"total_hosts", scan.TotalHosts,
		"total_certs", scan.TotalCerts,
		"expired", scan.Expired,
		"expiring_30d", scan.ExpiringSoon30,
		"expiring_90d", scan.ExpiringSoon90,
		"weak_algorithm", scan.WeakAlgorithm,
		"weak_key", scan.WeakKey,
		"self_signed", scan.SelfSigned,
		"grade", scan.Grade,
	)

	if err := ds.SaveCryptoHealthScan(ctx, &fleet.CryptoHealthScan{
		Grade:          scan.Grade,
		TotalHosts:     scan.TotalHosts,
		TotalCerts:     scan.TotalCerts,
		Expired:        scan.Expired,
		ExpiringSoon30: scan.ExpiringSoon30,
		ExpiringSoon90: scan.ExpiringSoon90,
		WeakAlgorithm:  scan.WeakAlgorithm,
		WeakKey:        scan.WeakKey,
		SelfSigned:     scan.SelfSigned,
	}); err != nil {
		return ctxerr.Wrap(ctx, err, "save crypto health scan")
	}

	return nil
}

// ensureCertificateQuery looks up the CryptoHealth certificate query and
// creates it if it does not exist.
func ensureCertificateQuery(ctx context.Context, ds fleet.Datastore, logger *slog.Logger) (*fleet.Query, error) {
	q, err := ds.QueryByName(ctx, nil, queryName)
	if err == nil {
		return q, nil
	}
	if !fleet.IsNotFound(err) {
		return nil, ctxerr.Wrap(ctx, err, "lookup certificate query")
	}

	logger.InfoContext(ctx, "creating certificate query", "name", queryName)

	q, err = ds.NewQuery(ctx, &fleet.Query{
		Name:               queryName,
		Query:              querySQL,
		Interval:           queryInterval,
		Platform:           queryPlatform,
		AutomationsEnabled: true,
		Logging:            queryLogging,
		Saved:              true,
	})
	if err != nil {
		return nil, ctxerr.Wrap(ctx, err, "create certificate query")
	}
	return q, nil
}

// adminFilter returns a TeamFilter that grants access to all hosts,
// matching the pattern used by other cron jobs.
func adminFilter() fleet.TeamFilter {
	return fleet.TeamFilter{
		User: &fleet.User{GlobalRole: new(fleet.RoleAdmin)},
	}
}
