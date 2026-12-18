package service

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/contexts/devicesso"
	"github.com/fleetdm/fleet/v4/server/contexts/logging"
	"github.com/fleetdm/fleet/v4/server/contexts/osqueryauth"
	"github.com/fleetdm/fleet/v4/server/fleet"
	middleware_log "github.com/fleetdm/fleet/v4/server/service/middleware/log"
	kithttp "github.com/go-kit/kit/transport/http"

	authz_ctx "github.com/fleetdm/fleet/v4/server/contexts/authz"
	hostctx "github.com/fleetdm/fleet/v4/server/contexts/host"
	"github.com/go-kit/kit/endpoint"
)

// extractDeviceSSOSessionFromCookie stashes the Fleet Desktop device SSO session
// ID in the context.
func extractDeviceSSOSessionFromCookie(ctx context.Context, r *http.Request) context.Context {
	cookie, err := r.Cookie(cookieNameDeviceSSOSession)
	if err != nil {
		return ctx
	}
	return devicesso.NewContext(ctx, cookie.Value)
}

func logJSON(ctx context.Context, logger *slog.Logger, v any, key string) {
	if r, ok := v.(interface{ DebugLogValue() any }); ok {
		v = r.DebugLogValue()
	}
	jsonV, err := json.Marshal(v)
	if err != nil {
		logger.DebugContext(ctx, "error marshaling for debug", "key", key, "err", err)
		return
	}
	logger.DebugContext(ctx, "debug JSON", key, string(jsonV))
}

// instrumentHostLogger adds host ID, IP information, and extras to the context logger.
func instrumentHostLogger(ctx context.Context, hostID uint, extras ...interface{}) {
	remoteAddr, _ := ctx.Value(kithttp.ContextKeyRequestRemoteAddr).(string)
	xForwardedFor, _ := ctx.Value(kithttp.ContextKeyRequestXForwardedFor).(string)
	logging.WithExtras(
		logging.WithNoUser(ctx),
		append(extras,
			"host_id", hostID,
			"ip_addr", remoteAddr,
			"x_for_ip_addr", xForwardedFor,
		)...,
	)
}

type deviceAuthResult struct {
	identifier  string
	host        *fleet.Host
	debug       bool
	authnMethod authz_ctx.AuthenticationMethod
	err         error
}

func authenticateDeviceIdentifier(ctx context.Context, svc fleet.Service, identifier string) *deviceAuthResult {
	res := &deviceAuthResult{identifier: identifier}
	// Try token auth first (hot path for Fleet Desktop).
	res.host, res.debug, res.err = svc.AuthenticateDevice(ctx, identifier)
	if res.err == nil {
		res.authnMethod = authz_ctx.AuthnDeviceToken
		return res
	}
	// Fallback to UUID auth for iOS/iPadOS self-service via URL.
	// The identifier (from {token}) is treated as the device UUID.
	res.host, res.debug, res.err = svc.AuthenticateIDeviceByURL(ctx, identifier)
	res.authnMethod = authz_ctx.AuthnDeviceURL
	return res
}

// authenticatedDevice checks the validity of the device auth token
// provided in the request, and attaches the corresponding host to the
// context for the request.
func authenticatedDevice(svc fleet.Service, logger *slog.Logger, next endpoint.Endpoint) endpoint.Endpoint {
	authDeviceFunc := func(ctx context.Context, request any) (any, error) {
		identifier, err := getDeviceAuthToken(request)
		if err != nil {
			return nil, err
		}

		var res *deviceAuthResult
		if pre, ok := devicePreAuthFromContext(ctx); ok && pre.identifier == identifier {
			// deviceTokenPreAuth already authenticated this identifier, before the authorization context existed.
			if ac, ok := authz_ctx.FromContext(ctx); ok {
				ac.SetChecked()
			}
			res = pre
		} else {
			res = authenticateDeviceIdentifier(ctx, svc, identifier)
		}
		host, debug, authnMethod, err := res.host, res.debug, res.authnMethod, res.err
		if err != nil {
			logging.WithErr(ctx, err)
			return nil, err
		}

		hlogger := logger.With("host_id", host.ID)
		if debug {
			logJSON(ctx, hlogger, request, "request")
		}

		ctx = hostctx.NewContext(ctx, host)
		// Register host as error context provider for ctxerr enrichment
		hostProvider := &hostctx.HostAttributeProvider{Host: host}
		ctx = ctxerr.AddErrorContextProvider(ctx, hostProvider)

		instrumentHostLogger(ctx, host.ID)
		if ac, ok := authz_ctx.FromContext(ctx); ok {
			ac.SetAuthnMethod(authnMethod)
		}

		resp, err := next(ctx, request)
		if err != nil {
			return nil, err
		}

		if debug {
			logJSON(ctx, hlogger, resp, "response")
		}
		return resp, nil
	}
	return middleware_log.Logged(authDeviceFunc)
}

// DeviceAuthMiddleware authenticates a device token for endpoints owned by a
// bounded context. Those contexts can't read the host that authenticatedDevice
// leaves in hostctx, since it's a *fleet.Host, so the endpoint passed below
// sits between the two: it takes the host's ID and hands it to onHost, which
// stores it however the context wants. That keeps this signature free of any
// bounded context's types, and their contexts free of fleet ones.
func DeviceAuthMiddleware(
	svc fleet.Service,
	logger *slog.Logger,
	onHost func(ctx context.Context, hostID uint) context.Context,
) endpoint.Middleware {
	return func(next endpoint.Endpoint) endpoint.Endpoint {
		return authenticatedDevice(svc, logger, func(ctx context.Context, request any) (any, error) {
			if host, ok := hostctx.FromContext(ctx); ok {
				ctx = onHost(ctx, host.ID)
			}
			return next(ctx, request)
		})
	}
}

// requireDeviceSSOSession enforces the Fleet Desktop SSO gate. It runs after
// authenticatedDevice, so it applies however the host was identified: token or
// device UUID in the URL.
//
// Rejections count toward the device routes' error limiter like any other
// failure. A browser only sees one before it starts the SSO flow, so sustained
// volume here is a scanner rather than an end user.
func requireDeviceSSOSession(svc fleet.Service) endpoint.Middleware {
	return func(next endpoint.Endpoint) endpoint.Endpoint {
		return func(ctx context.Context, request any) (any, error) {
			host, ok := hostctx.FromContext(ctx)
			if !ok {
				return nil, ctxerr.Wrap(ctx, fleet.NewAuthRequiredError("internal error: missing host from request context"))
			}

			sessionID := devicesso.FromContext(ctx)
			if err := svc.RequireDeviceSSOSession(ctx, host, sessionID); err != nil {
				logging.WithErr(ctx, err)
				return nil, err
			}
			return next(ctx, request)
		}
	}
}

func getDeviceAuthToken(r interface{}) (string, error) {
	if dat, ok := r.(interface{ deviceAuthToken() string }); ok {
		return dat.deviceAuthToken(), nil
	}
	// Go qualifies an unexported method name by the package declaring the
	// interface, so a request type from another package can't satisfy the
	// assertion above no matter how it spells the method. Bounded contexts
	// define their own request types, so they implement the exported name.
	if dat, ok := r.(interface{ DeviceAuthToken() string }); ok {
		return dat.DeviceAuthToken(), nil
	}
	return "", fleet.NewAuthRequiredError("request type does not implement deviceAuthToken method. This is likely a Fleet programmer error.")
}

// authenticatedHost wraps an endpoint, checks the validity of the node_key
// provided in the request, and attaches the corresponding osquery host to the
// context for the request.
//
// If the HTTP pre-auth middleware (osqueryHeaderPreAuth) has already
// authenticated the request via the Authorization: NodeKey <token> header,
// the hostctx and related ctx setup is already in place and this middleware
// becomes a passthrough.
func authenticatedHost(svc fleet.Service, logger *slog.Logger, next endpoint.Endpoint) endpoint.Endpoint {
	authHostFunc := func(ctx context.Context, request interface{}) (interface{}, error) {
		// HTTP pre-auth already authenticated the request and populated
		// hostctx.
		if osqueryauth.IsPreAuthed(ctx) {
			host, ok := hostctx.FromContext(ctx)
			if !ok {
				return nil, ctxerr.New(ctx, "osquery pre-auth marker set without host in ctx")
			}
			instrumentHostLogger(ctx, host.ID)
			if ac, ok := authz_ctx.FromContext(ctx); ok {
				ac.SetAuthnMethod(authz_ctx.AuthnHostToken)
			}
			debug := osqueryauth.IsDebug(ctx)
			var hlogger *slog.Logger
			if debug {
				hlogger = logger.With("host_id", host.ID)
				logJSON(ctx, hlogger, request, "request")
			}
			resp, err := next(ctx, request)
			if err != nil {
				return nil, err
			}
			if debug {
				logJSON(ctx, hlogger, resp, "response")
			}
			return resp, nil
		}

		nodeKey, err := getNodeKey(request)
		if err != nil {
			return nil, err
		}

		host, debug, err := svc.AuthenticateHost(ctx, nodeKey)
		if err != nil {
			logging.WithErr(ctx, err)
			return nil, err
		}

		hlogger := logger.With("host_id", host.ID)
		if debug {
			logJSON(ctx, hlogger, request, "request")
		}

		ctx = hostctx.NewContext(ctx, host)
		// Register host as error context provider for ctxerr enrichment
		hostProvider := &hostctx.HostAttributeProvider{Host: host}
		ctx = ctxerr.AddErrorContextProvider(ctx, hostProvider)

		instrumentHostLogger(ctx, host.ID)
		if ac, ok := authz_ctx.FromContext(ctx); ok {
			ac.SetAuthnMethod(authz_ctx.AuthnHostToken)
		}

		resp, err := next(ctx, request)
		if err != nil {
			return nil, err
		}

		if debug {
			logJSON(ctx, hlogger, resp, "response")
		}
		return resp, nil
	}
	return middleware_log.Logged(authHostFunc)
}

func authenticatedOrbitHost(
	svc fleet.Service,
	logger *slog.Logger,
	next endpoint.Endpoint,
	orbitNodeKeyGetter func(context.Context, interface{}) (string, error),
) endpoint.Endpoint {
	authHostFunc := func(ctx context.Context, request interface{}) (interface{}, error) {
		nodeKey, err := orbitNodeKeyGetter(ctx, request)
		if err != nil {
			return nil, err
		}

		var host *fleet.Host
		var debug bool
		if pre, ok := orbitPreAuthFromContext(ctx); ok && pre.nodeKey == nodeKey {
			// orbitNodeKeyPreAuth already authenticated this key, before the authorization context existed.
			if ac, ok := authz_ctx.FromContext(ctx); ok {
				ac.SetChecked()
			}
			host, debug, err = pre.host, pre.debug, pre.err
		} else {
			host, debug, err = svc.AuthenticateOrbitHost(ctx, nodeKey)
		}
		if err != nil {
			logging.WithErr(ctx, err)
			return nil, err
		}

		hlogger := logger.With("host_id", host.ID)
		if debug {
			logJSON(ctx, hlogger, request, "request")
		}

		ctx = hostctx.NewContext(ctx, host)
		// Register host as error context provider for ctxerr enrichment
		hostProvider := &hostctx.HostAttributeProvider{Host: host}
		ctx = ctxerr.AddErrorContextProvider(ctx, hostProvider)

		instrumentHostLogger(ctx, host.ID)
		if ac, ok := authz_ctx.FromContext(ctx); ok {
			ac.SetAuthnMethod(authz_ctx.AuthnOrbitToken)
		}

		resp, err := next(ctx, request)
		if err != nil {
			return nil, err
		}

		if debug {
			logJSON(ctx, hlogger, resp, "response")
		}
		return resp, nil
	}
	return middleware_log.Logged(authHostFunc)
}

func getOrbitNodeKey(ctx context.Context, r interface{}) (string, error) {
	if onk, ok := r.(interface{ OrbitHostNodeKey() string }); ok {
		return onk.OrbitHostNodeKey(), nil
	}
	return "", errors.New("error getting orbit node key")
}

func authHeaderValue(prefix string) func(ctx context.Context, r interface{}) (string, error) {
	return func(ctx context.Context, r interface{}) (string, error) {
		if authHeader, ok := ctx.Value(kithttp.ContextKeyRequestAuthorization).(string); ok {
			return strings.TrimPrefix(authHeader, prefix), nil
		}
		return "", nil
	}
}

func getNodeKey(r interface{}) (string, error) {
	if hnk, ok := r.(interface{ HostNodeKey() string }); ok {
		return hnk.HostNodeKey(), nil
	}
	if hnk, ok := r.(interface{ hostNodeKey() string }); ok {
		return hnk.hostNodeKey(), nil
	}
	return "", newOsqueryError("request type does not implement hostNodeKey method. This is likely a Fleet programmer error.")
}
