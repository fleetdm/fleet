package service

import (
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"

	apiendpoints "github.com/fleetdm/fleet/v4/server/api_endpoints"
	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/fleetdm/fleet/v4/server/platform/endpointer"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type catalogExclusion struct {
	method string // empty matches every method
	path   string // catalog style (/api/v1/..., :name variables); with prefix set, matches the subtree under it
	prefix bool
	reason string
}

// catalogExclusions are the registered routes that API-only users can't be granted. Every other route must be in
// server/api_endpoints/api_endpoints.yml, or an endpoint-restricted API-only user gets a 403 on it with no way to grant it.
var catalogExclusions = []catalogExclusion{
	{path: "/api/fleet/orbit/", prefix: true, reason: "fleetd, authenticated by orbit node key"},
	{path: "/api/fleetd/", prefix: true, reason: "fleetd, authenticated by orbit node key"},
	{path: "/api/osquery/", prefix: true, reason: "osquery, authenticated by node key"},
	{path: "/api/v1/osquery/", prefix: true, reason: "osquery, authenticated by node key"},
	{path: "/api/mdm/", prefix: true, reason: "MDM and ACME protocols, called by devices"},
	{path: "/api/v1/fleet/device/{token}/", prefix: true, reason: "Fleet Desktop, authenticated by device token"},
	{method: http.MethodHead, path: "/api/fleet/device/ping", reason: "Fleet Desktop, no authentication"},

	{method: http.MethodPost, path: "/api/v1/fleet/login", reason: "no API token"},
	{method: http.MethodPost, path: "/api/v1/fleet/logout", reason: "no API token"},
	{method: http.MethodPost, path: "/api/v1/fleet/sessions", reason: "MFA login, no API token"},
	{method: http.MethodGet, path: "/api/v1/fleet/sso", reason: "SSO login, no API token"},
	{method: http.MethodPost, path: "/api/v1/fleet/sso", reason: "SSO login, no API token"},
	{method: http.MethodPost, path: "/api/v1/fleet/sso/callback", reason: "SSO login, no API token"},
	{method: http.MethodPost, path: "/api/v1/fleet/forgot_password", reason: "no API token"},
	{method: http.MethodPost, path: "/api/v1/fleet/reset_password", reason: "no API token"},
	{method: http.MethodGet, path: "/api/v1/fleet/invites/:token", reason: "verify invite, no API token"},
	{method: http.MethodGet, path: "/api/v1/fleet/logo", reason: "no API token"},
	{method: http.MethodGet, path: "/api/v1/fleet/results/", prefix: true, reason: "live query websocket, authenticated in the stream"},
	{method: http.MethodPost, path: "/api/v1/fleet/calendar/webhook/:event_uuid", reason: "calendar provider callback"},
	{method: http.MethodPost, path: "/api/v1/fleet/google_conditional_access/register", reason: "called by fleetdm.com with the server secret"},
	{method: http.MethodPost, path: "/api/v1/fleet/microsoft_conditional_access/register", reason: "called by fleetdm.com with the server secret"},
	{method: http.MethodPost, path: "/api/v1/fleet/ota_enrollment", reason: "device enrollment"},
	{method: http.MethodGet, path: "/api/v1/fleet/mdm/bootstrap", reason: "device enrollment"},
	{method: http.MethodPost, path: "/api/v1/fleet/mdm/sso", reason: "end user enrollment SSO"},
	{method: http.MethodPost, path: "/api/v1/fleet/mdm/sso/callback", reason: "end user enrollment SSO"},
	{method: http.MethodGet, path: "/api/v1/fleet/software/titles/:title_id/in_house_app/:token", reason: "device download, authenticated by token"},
	{method: http.MethodGet, path: "/api/v1/fleet/software/titles/:title_id/in_house_app/manifest/:token", reason: "device download, authenticated by token"},
	{method: http.MethodGet, path: "/api/v1/fleet/software/titles/:title_id/package/token/:token", reason: "download, authenticated by token"},
	{method: http.MethodGet, path: "/api/v1/fleet/android_enterprise/connect/:token", reason: "Google signup callback"},
	{method: http.MethodGet, path: "/api/v1/fleet/android_enterprise/enrollment_token", reason: "device enrollment"},
	{method: http.MethodPost, path: "/api/v1/fleet/android_enterprise/pubsub", reason: "Google Pub/Sub push"},

	{method: http.MethodPost, path: "/api/v1/fleet/change_password", reason: "API-only users have no password"},
	{method: http.MethodPost, path: "/api/v1/fleet/perform_required_password_reset", reason: "API-only users have no password"},
	{method: http.MethodGet, path: "/api/v1/fleet/email/change/:token", reason: "link in the email change confirmation"},

	// TestCatalogBlocklist forbids these: granting one lets a restricted API-only user escape its allowlist.
	{method: http.MethodPost, path: "/api/v1/fleet/users", reason: "blocklisted"},
	{method: http.MethodPost, path: "/api/v1/fleet/users/admin", reason: "blocklisted"},
	{method: http.MethodPost, path: "/api/v1/fleet/users/api_only", reason: "blocklisted"},
	{method: http.MethodPatch, path: "/api/v1/fleet/users/:id", reason: "blocklisted"},
	{method: http.MethodPatch, path: "/api/v1/fleet/users/api_only/:id", reason: "blocklisted"},
	{method: http.MethodPost, path: "/api/v1/fleet/invites", reason: "blocklisted"},
	{method: http.MethodPatch, path: "/api/v1/fleet/invites/:id", reason: "blocklisted"},
	{method: http.MethodGet, path: "/api/v1/fleet/hosts/:id/device_url", reason: "blocklisted"},

	{method: http.MethodGet, path: "/api/v1/fleet/scripts/batch/:batch_execution_id/host-results", reason: "deprecated alias of /scripts/batch/:batch_execution_id/host_results"},

	// Not in the REST API docs.
	{method: http.MethodPost, path: "/api/v1/fleet/ab_tokens", reason: "undocumented"},
	{method: http.MethodDelete, path: "/api/v1/fleet/ab_tokens/:id", reason: "undocumented"},
	{method: http.MethodPatch, path: "/api/v1/fleet/ab_tokens/:id/fleets", reason: "undocumented"},
	{method: http.MethodPatch, path: "/api/v1/fleet/ab_tokens/:id/renew", reason: "undocumented"},
	{method: http.MethodPatch, path: "/api/v1/fleet/vpp_tokens/:id/renew", reason: "undocumented"},
	{method: http.MethodDelete, path: "/api/v1/fleet/vpp_tokens/:id", reason: "undocumented"},
	{method: http.MethodGet, path: "/api/v1/fleet/android_enterprise/signup_url", reason: "undocumented"},
	{method: http.MethodGet, path: "/api/v1/fleet/android_enterprise/signup_sse", reason: "undocumented"},
	{method: http.MethodGet, path: "/api/v1/fleet/mdm/apple/ab_public_key", reason: "undocumented"},
	{method: http.MethodPost, path: "/api/v1/fleet/mdm/apple/apns_certificate", reason: "undocumented"},
	{method: http.MethodDelete, path: "/api/v1/fleet/mdm/apple/apns_certificate", reason: "undocumented"},
	{method: http.MethodGet, path: "/api/v1/fleet/mdm/apple/request_csr", reason: "undocumented"},
	{method: http.MethodPost, path: "/api/v1/fleet/assets/batch", reason: "undocumented"},
	{method: http.MethodPost, path: "/api/v1/fleet/conditional-access/microsoft", reason: "undocumented"},
	{method: http.MethodPost, path: "/api/v1/fleet/conditional-access/microsoft/confirm", reason: "undocumented"},
	{method: http.MethodPost, path: "/api/v1/fleet/hosts/search", reason: "undocumented"},
	{method: http.MethodGet, path: "/api/v1/fleet/hosts/:id/dep_assignment", reason: "undocumented"},
	{method: http.MethodGet, path: "/api/v1/fleet/hosts/:id/device_mapping", reason: "undocumented"},
	{method: http.MethodPost, path: "/api/v1/fleet/scripts/run/sync", reason: "undocumented"},
	{method: http.MethodPatch, path: "/api/v1/fleet/software/titles/:id/name", reason: "undocumented"},
	{method: http.MethodPost, path: "/api/v1/fleet/software/titles/:title_id/package/token", reason: "undocumented"},
	{method: http.MethodPost, path: "/api/v1/fleet/software/titles/:title_id/packages/:package_id/token", reason: "undocumented"},
	{method: http.MethodGet, path: "/api/v1/fleet/spec/labels/:name", reason: "undocumented"},
	{method: http.MethodGet, path: "/api/v1/fleet/spec/reports", reason: "undocumented"},
	{method: http.MethodGet, path: "/api/v1/fleet/spec/reports/:name", reason: "undocumented"},
	{method: http.MethodGet, path: "/api/v1/fleet/status/live_query", reason: "undocumented"},
	{method: http.MethodGet, path: "/api/v1/fleet/status/result_store", reason: "undocumented"},
	{method: http.MethodPost, path: "/api/v1/fleet/targets/count", reason: "undocumented"},
	{method: http.MethodPost, path: "/api/v1/fleet/trigger", reason: "undocumented"},
}

func (e catalogExclusion) matches(ep fleet.APIEndpoint) bool {
	if e.method != "" && e.method != ep.Method {
		return false
	}
	if e.prefix {
		return strings.HasPrefix(ep.Path, e.path)
	}
	return fleet.NewAPIEndpointFromTpl(ep.Method, e.path).Fingerprint() == ep.Fingerprint()
}

// TestAPIOnlyCatalogCoversEveryRoute fails when a route is registered without being added to the API endpoint catalog or to
// catalogExclusions, so a new endpoint can't ship ungrantable to endpoint-restricted API-only users.
func TestAPIOnlyCatalogCoversEveryRoute(t *testing.T) {
	ds := new(mock.Store)
	svc, _ := newTestService(t, ds, nil, nil)
	router := newAPIHandler(t, config.TestConfig(), productionFeatureRoutes(t, svc))

	// Removed paths answer 410 to everyone before authentication.
	removedRouter := endpointer.NewRouter()
	endpointer.RegisterRemovedPaths(removedRouter, []string{"v1"}, slog.New(slog.DiscardHandler), removedPaths())
	removed := make(map[string]struct{})
	for _, rt := range removedRouter.Routes() {
		for _, method := range rt.Methods {
			removed[method+" "+rt.Path] = struct{}{}
		}
	}

	usedExclusions := make([]bool, len(catalogExclusions))
	var checked int
	for _, rt := range router.Routes() {
		for _, method := range rt.Methods {
			if _, ok := removed[method+" "+rt.Path]; ok {
				continue
			}
			checked++
			ep := fleet.NewAPIEndpointFromTpl(method, rt.Path)
			excluded := slices.IndexFunc(catalogExclusions, func(e catalogExclusion) bool { return e.matches(ep) })
			if excluded >= 0 {
				usedExclusions[excluded] = true
			}

			// APIOnlyEndpointCheck looks a HEAD request up as GET.
			lookup := ep
			if method == http.MethodHead {
				lookup = fleet.NewAPIEndpointFromTpl(http.MethodGet, rt.Path)
			}
			inCatalog := apiendpoints.IsInCatalog(lookup.Fingerprint())

			switch {
			case inCatalog && excluded >= 0 && !catalogExclusions[excluded].prefix:
				assert.Failf(t, "route is both in the catalog and excluded", "%s %s: remove it from catalogExclusions", method, ep.Path)
			case !inCatalog && excluded < 0:
				assert.Failf(t, "route can't be granted to API-only users",
					"%s %s: add it to server/api_endpoints/api_endpoints.yml, or to catalogExclusions with the reason it can't be granted",
					method, ep.Path)
			}
		}
	}
	require.Greater(t, checked, 400, "expected every registered route")

	for i, used := range usedExclusions {
		e := catalogExclusions[i]
		assert.Truef(t, used, "catalogExclusions entry %s %s matches no route: remove it", e.method, e.path)
	}
}
