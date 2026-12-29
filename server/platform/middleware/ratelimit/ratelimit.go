package ratelimit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"net/http"

	authz_ctx "github.com/fleetdm/fleet/v4/server/contexts/authz"
	"github.com/fleetdm/fleet/v4/server/contexts/ctxerr"
	"github.com/fleetdm/fleet/v4/server/contexts/publicip"
	"github.com/go-kit/kit/endpoint"
	"github.com/throttled/throttled/v2"
)

// Middleware is a rate limiting middleware using the provided store. Each
// function wrapped by the rate limiter receives a separate quota.
type Middleware struct {
	store throttled.GCRAStore
}

// NewMiddleware initializes the middleware with the provided store.
func NewMiddleware(store throttled.GCRAStore) *Middleware {
	if store == nil {
		panic("nil store")
	}

	return &Middleware{store: store}
}

type clientIPKey struct{}

// WithClientIP sets the client IP that PerClientIP buckets are keyed on. Without it, those requests share one bucket.
func WithClientIP(ctx context.Context, ip string) context.Context {
	return context.WithValue(ctx, clientIPKey{}, ip)
}

type limitKeys struct {
	contextKey   func(context.Context) string
	accountKey   func(req any) string
	accountQuota throttled.RateQuota
}

// LimitOption changes how Limit keys its buckets. Without options, every request shares one bucket.
type LimitOption func(*limitKeys)

// PerContextKey keeps a bucket per value returned by key, which reads it from the request context. Requests with an
// empty value share one bucket.
func PerContextKey(key func(context.Context) string) LimitOption {
	return func(k *limitKeys) { k.contextKey = key }
}

// PerClientIP keeps a bucket per client IP instead of one shared bucket, so one client can't use up the quota of
// every other client.
func PerClientIP() LimitOption {
	return PerContextKey(func(ctx context.Context) string {
		if ip, _ := ctx.Value(clientIPKey{}).(string); ip != "" {
			return "ip:" + ip
		}
		return ""
	})
}

// PerAccount adds a bucket per account when accountKey returns a value, which still caps attempts against an account
// from clients that rotate IPs.
func PerAccount(quota throttled.RateQuota, accountKey func(req any) string) LimitOption {
	return func(k *limitKeys) {
		k.accountKey = accountKey
		k.accountQuota = quota
	}
}

// Limit returns a new middleware function enforcing the provided quota.
func (m *Middleware) Limit(keyName string, quota throttled.RateQuota, opts ...LimitOption) endpoint.Middleware {
	var keys limitKeys
	for _, opt := range opts {
		opt(&keys)
	}
	return func(next endpoint.Endpoint) endpoint.Endpoint {
		limiter := m.newLimiter(quota)
		var accountLimiter *throttled.GCRARateLimiter
		if keys.accountKey != nil {
			accountLimiter = m.newLimiter(keys.accountQuota)
		}
		return func(ctx context.Context, req any) (any, error) {
			key := keyName
			if keys.contextKey != nil {
				if v := keys.contextKey(ctx); v != "" {
					key += ":" + v
				}
			}
			if err := rateLimit(ctx, limiter, key); err != nil {
				return nil, err
			}
			if keys.accountKey != nil {
				if account := keys.accountKey(req); account != "" {
					// Hashed so account identifiers like emails don't show up as store keys.
					sum := sha256.Sum256([]byte(account))
					if err := rateLimit(ctx, accountLimiter, keyName+":account:"+hex.EncodeToString(sum[:])); err != nil {
						return nil, err
					}
				}
			}
			return next(ctx, req)
		}
	}
}

func (m *Middleware) newLimiter(quota throttled.RateQuota) *throttled.GCRARateLimiter {
	limiter, err := throttled.NewGCRARateLimiter(m.store, quota)
	if err != nil {
		panic(err)
	}
	return limiter
}

func rateLimit(ctx context.Context, limiter *throttled.GCRARateLimiter, key string) error {
	limited, result, err := limiter.RateLimit(key, 1)
	if err != nil {
		// This can happen if the limit store (e.g. Redis) is unavailable.
		//
		// We need to set authentication as checked, otherwise we end up returning HTTP 500
		// errors.
		if az, ok := authz_ctx.FromContext(ctx); ok {
			az.SetChecked()
		}
		return ctxerr.Wrap(ctx, err, "rate limit Middleware: failed to increase rate limit")
	}

	if limited {
		// We need to set authentication as checked, otherwise we end up returning HTTP 500
		// errors.
		if az, ok := authz_ctx.FromContext(ctx); ok {
			az.SetChecked()
		}
		return ctxerr.Wrap(ctx, &rateLimitError{result: result})
	}
	return nil
}

// ErrorMiddleware is a rate limiter that performs limits only when there is an error in the request
type ErrorMiddleware struct {
	ipBanner IPBanner
}

// IPBanner is an interface to perform rate limiting based on the request's IP.
type IPBanner interface {
	// CheckBanned returns true if the IP is currently banned.
	CheckBanned(ip string) (bool, error)
	// RunRequest will update the status of the given IP with the result of a request.
	RunRequest(ip string, success bool) error
}

// NewErrorMiddleware creates a new instance of ErrorMiddleware
func NewErrorMiddleware(ipBanner IPBanner) *ErrorMiddleware {
	if ipBanner == nil {
		panic("internal error: nil IP banner")
	}

	return &ErrorMiddleware{ipBanner: ipBanner}
}

func (m *ErrorMiddleware) Limit(logger *slog.Logger) endpoint.Middleware {
	return func(next endpoint.Endpoint) endpoint.Endpoint {
		return func(ctx context.Context, req interface{}) (response interface{}, err error) {
			publicIP := publicip.FromContext(ctx)

			//
			// Requests with empty public IP will fall under the same bucket.
			//

			banned, err := m.ipBanner.CheckBanned(publicIP)
			if err != nil {
				// This can happen if the limit store (e.g. Redis) is unavailable.
				//
				// We need to set authentication as checked, otherwise we end up returning HTTP 500 errors.
				if az, ok := authz_ctx.FromContext(ctx); ok {
					az.SetChecked()
				}
				return nil, ctxerr.Wrap(ctx, err, "rate limit ErrorMiddleware: failed to check rate limit")
			}

			if banned {
				// We need to set authentication as checked, otherwise we end up returning HTTP 500 errors.
				if az, ok := authz_ctx.FromContext(ctx); ok {
					az.SetChecked()
				}
				logger.WarnContext(ctx, "limit exceeded", "ip", publicIP)
				return nil, ctxerr.Wrap(ctx, &rateLimitError{})
			}

			resp, err := next(ctx, req)

			if rateErr := m.ipBanner.RunRequest(publicIP, err == nil); rateErr != nil {
				logger.WarnContext(ctx, "fail to run request on IP banner", "ip", publicIP, "err", rateErr)
			}

			return resp, err
		}
	}
}

// Error is the interface for rate limiting errors.
type Error interface {
	error
	Result() throttled.RateLimitResult
}

type rateLimitError struct {
	result throttled.RateLimitResult
}

func (r rateLimitError) Error() string {
	ra := int(r.result.RetryAfter.Seconds())
	if ra > 0 {
		return fmt.Sprintf("limit exceeded, retry after: %ds", ra)
	}
	return "limit exceeded"
}

func (r rateLimitError) StatusCode() int {
	return http.StatusTooManyRequests
}

func (r rateLimitError) RetryAfter() int {
	return int(r.result.RetryAfter.Seconds())
}

func (r rateLimitError) IsClientError() bool {
	return true
}

func (r rateLimitError) Result() throttled.RateLimitResult {
	return r.result
}
