package service

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/fleetdm/fleet/v4/server/config"
	"github.com/fleetdm/fleet/v4/server/service/middleware/auth"

	"github.com/fleetdm/fleet/v4/server/contexts/viewer"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/websocket"
	gws "github.com/gorilla/websocket"
	"github.com/igm/sockjs-go/v3/sockjs"
)

////////////////////////////////////////////////////////////////////////////////
// Stream Distributed Query Campaign Results and Metadata
////////////////////////////////////////////////////////////////////////////////

var reVersion = regexp.MustCompile(`\{fleetversion:\(\?:([^\}\)]+)\)\}`)

// The results stream is on the no-auth routes and authenticates the token itself,
// so the API-only endpoint check middleware never runs for it; this handler must
// enforce the allowlist.
//
// It's deliberately not in the endpoint catalog. A live report takes two calls:
// POST /reports/run or POST /reports/run_by_identifiers creates a campaign and returns
// its ID, then the client connects to GET /results/websocket and sends that ID to
// receive the campaign's results. The stream is only useful together with one of
// those two endpoints.
// A separate grant could only disagree with them (run without stream is useless, stream without
// run has nothing to read), so a restricted token may open it only if it was granted
// one of those endpoints.
var liveReportResultsGrants = []string{
	fleet.NewAPIEndpointFromTpl(http.MethodPost, "/api/_version_/fleet/reports/run").Fingerprint(),
	fleet.NewAPIEndpointFromTpl(http.MethodPost, "/api/_version_/fleet/reports/run_by_identifiers").Fingerprint(),
}

func liveReportResultsAllowed(u *fleet.User) bool {
	if !u.APIOnly || len(u.APIEndpoints) == 0 {
		return true
	}
	for _, ep := range u.APIEndpoints {
		if slices.Contains(liveReportResultsGrants, fleet.NewAPIEndpointFromTpl(ep.Method, ep.Path).Fingerprint()) {
			return true
		}
	}
	return false
}

func makeStreamDistributedQueryCampaignResultsHandler(config config.ServerConfig, svc fleet.Service, logger *slog.Logger) func(string) http.Handler {
	opt := sockjs.DefaultOptions
	opt.Websocket = true
	opt.RawWebsocket = true

	if config.WebsocketsAllowUnsafeOrigin {
		opt.CheckOrigin = func(r *http.Request) bool {
			return true
		}
		// sockjs uses gorilla websockets under-the-hood see https://github.com/igm/sockjs-go/blob/master/v3/sockjs/rawwebsocket.go#L12-L14
		opt.WebsocketUpgrader = &gws.Upgrader{
			CheckOrigin: func(r *http.Request) bool {
				return true
			}}
	}

	return func(path string) http.Handler {
		// expand the path's versions (with regex) to all literal paths (no regex),
		// because sockjs requires the (static, literal) path prefix as argument to
		// create the handler so that it can trim it from the request's URL to get
		// the special path values (such as the session id).
		matches := reVersion.FindStringSubmatch(path)
		if len(matches) == 0 {
			panic("unexpected path, could not expand fleetversion: " + path)
		}

		versions := strings.Split(matches[1], "|")
		literalPaths := make([]string, len(versions))
		for i, ver := range versions {
			lp := reVersion.ReplaceAllStringFunc(path, func(_ string) string { return ver })
			literalPaths[i] = lp
		}

		sockHandler := func(session sockjs.Session) {
			conn := &websocket.Conn{Session: session}
			defer func() {
				if p := recover(); p != nil {
					logger.ErrorContext(context.TODO(), "panic in result handler", "err", p)
					conn.WriteJSONError("panic in result handler") //nolint:errcheck
				}
				session.Close(0, "none")
			}()

			// Receive the auth bearer token
			token, err := conn.ReadAuthToken()
			if err != nil {
				logger.ErrorContext(context.TODO(), "failed to read auth token", "err", err)
				return
			}

			// Authenticate with the token
			vc, err := auth.AuthViewer(context.Background(), string(token), svc)
			if err != nil || !vc.CanPerformActions() {
				logger.ErrorContext(context.TODO(), "unauthorized viewer", "err", err)
				conn.WriteJSONError("unauthorized") //nolint:errcheck
				return
			}

			ctx := viewer.NewContext(context.Background(), *vc)

			if !liveReportResultsAllowed(vc.User) {
				logger.InfoContext(ctx, "live report results not in API-only user's allowed endpoints",
					"denied_by", "api_only_endpoint_restriction", "user", vc.Email())
				conn.WriteJSONError(auth.EndpointRestrictionDeniedMessage) //nolint:errcheck
				return
			}

			msg, err := conn.ReadJSONMessage()
			if err != nil {
				logger.ErrorContext(ctx, "reading select_campaign JSON", "err", err)
				conn.WriteJSONError("error reading select_campaign") //nolint:errcheck
				return
			}
			if msg.Type != "select_campaign" {
				logger.ErrorContext(ctx, "unexpected msg type, expected select_campaign", "msg-type", msg.Type)
				conn.WriteJSONError("expected select_campaign") //nolint:errcheck
				return
			}

			var info struct {
				CampaignID uint `json:"campaign_id"`
			}
			err = json.Unmarshal(*(msg.Data.(*json.RawMessage)), &info)
			if err != nil {
				logger.ErrorContext(ctx, "unmarshaling select_campaign data", "err", err)
				conn.WriteJSONError("error unmarshaling select_campaign data") //nolint:errcheck
				return
			}
			if info.CampaignID == 0 {
				logger.ErrorContext(ctx, "campaign ID not set")
				conn.WriteJSONError("0 is not a valid campaign ID") //nolint:errcheck
				return
			}

			svc.StreamCampaignResults(ctx, conn, info.CampaignID)
		}

		// multiplex the requests to each literal path that this endpoint support,
		// with the corresponding sockjs handler to handle that specific path.
		mux := http.NewServeMux()
		for _, lp := range literalPaths {
			// important: sockjs' path must not have the trailing path, but the mux
			// needs it in order to match it as a path prefix (subtree).
			sockPath := strings.TrimSuffix(lp, "/")
			mux.Handle(lp, sockjs.NewHandler(sockPath, opt, sockHandler))
		}
		return mux
	}
}
