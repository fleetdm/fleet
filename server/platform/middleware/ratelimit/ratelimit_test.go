package ratelimit

import (
	"context"
	"errors"
	"net/http"
	"testing"

	authz_ctx "github.com/fleetdm/fleet/v4/server/contexts/authz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/throttled/throttled/v2"
	"github.com/throttled/throttled/v2/store/memstore"
)

// Intent is to test the middleware functionality. We rely on the tests within
// Throttled to verify that the rate limiting algorithm works properly.

func TestLimit(t *testing.T) {
	t.Parallel()

	store, _ := memstore.New(0)
	limiter := NewMiddleware(store)
	var endpointCallCount uint

	endpoint := func(context.Context, interface{}) (interface{}, error) {
		endpointCallCount++
		return struct{}{}, nil
	}
	wrapped := limiter.Limit(
		"test_limit",
		throttled.RateQuota{MaxRate: throttled.PerHour(1), MaxBurst: 0},
	)(endpoint)

	wrapped2 := limiter.Limit(
		"test_limit2",
		throttled.RateQuota{MaxRate: throttled.PerHour(1), MaxBurst: 0},
	)(endpoint)

	sameWrapped := limiter.Limit(
		"test_limit",
		throttled.RateQuota{MaxRate: throttled.PerHour(1), MaxBurst: 0},
	)(endpoint)

	authzCtx := &authz_ctx.AuthorizationContext{}
	ctx := authz_ctx.NewContext(context.Background(), authzCtx)

	_, err := wrapped(ctx, struct{}{})
	assert.NoError(t, err)

	// Hits rate limit
	_, err = wrapped(ctx, struct{}{})
	assert.Error(t, err)
	var rle Error
	assert.True(t, errors.As(err, &rle))
	assert.True(t, authzCtx.Checked())
	require.Contains(t, rle.Error(), "limit exceeded, retry after: ")
	rle_, ok := rle.(*rateLimitError)
	require.True(t, ok)
	require.NotZero(t, rle_.RetryAfter())
	require.Equal(t, http.StatusTooManyRequests, rle_.StatusCode())

	// ensure that the same endpoint wrapped with a different limiter doesn't hit the error
	_, err = wrapped2(ctx, struct{}{})
	assert.NoError(t, err)

	// Same underlying key, so hits same limit
	_, err = sameWrapped(ctx, struct{}{})
	assert.Error(t, err)

	assert.True(t, errors.As(err, &rle))
	assert.True(t, authzCtx.Checked())

	assert.Equal(t, uint(2), endpointCallCount) // when rate limit is exceeded, shouldn't call endpoint
}

func TestLimitPerContextKey(t *testing.T) {
	t.Parallel()

	type ctxKey struct{}
	withValue := func(v string) context.Context { return context.WithValue(t.Context(), ctxKey{}, v) }

	store, err := memstore.New(0)
	require.NoError(t, err)
	limiter := NewMiddleware(store)
	quota := throttled.RateQuota{MaxRate: throttled.PerHour(1), MaxBurst: 0}
	next := func(context.Context, any) (any, error) { return struct{}{}, nil }

	keyed := limiter.Limit("test_limit", quota, PerContextKey(func(ctx context.Context) string {
		v, _ := ctx.Value(ctxKey{}).(string)
		return v
	}))(next)
	shared := limiter.Limit("test_limit", quota)(next)

	requireLimited := func(err error) {
		t.Helper()
		var rle Error
		require.ErrorAs(t, err, &rle)
	}

	// each value has its own quota
	_, err = keyed(withValue("a"), nil)
	require.NoError(t, err)
	_, err = keyed(withValue("a"), nil)
	requireLimited(err)
	_, err = keyed(withValue("b"), nil)
	require.NoError(t, err)

	// an empty value uses the shared bucket
	_, err = keyed(withValue(""), nil)
	require.NoError(t, err)
	_, err = shared(t.Context(), nil)
	requireLimited(err)
}

func TestNewErrorMiddlewarePanics(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Errorf("The code did not panic")
		}
	}()

	NewErrorMiddleware(nil)
}

func TestLimitPerClientIPAndAccount(t *testing.T) {
	t.Parallel()

	store, err := memstore.New(0)
	require.NoError(t, err)
	type accountRequest struct{ account string }
	wrapped := NewMiddleware(store).Limit(
		"per_client",
		throttled.RateQuota{MaxRate: throttled.PerHour(1), MaxBurst: 0},
		PerClientIP(),
		PerAccount(throttled.RateQuota{MaxRate: throttled.PerHour(1), MaxBurst: 1}, func(req any) string { return req.(accountRequest).account }),
	)(func(context.Context, any) (any, error) { return struct{}{}, nil })

	call := func(ip, account string) error {
		ctx := authz_ctx.NewContext(WithClientIP(t.Context(), ip), &authz_ctx.AuthorizationContext{})
		_, err := wrapped(ctx, accountRequest{account: account})
		return err
	}
	var rle Error

	require.NoError(t, call("10.0.0.1", "alice"))
	require.ErrorAs(t, call("10.0.0.1", "bob"), &rle, "same IP shares a bucket")
	require.NoError(t, call("10.0.0.2", "bob"), "another IP isn't limited by the first")
	require.NoError(t, call("10.0.0.3", "alice"), "the account bucket has its own quota")
	require.ErrorAs(t, call("10.0.0.4", "alice"), &rle, "same account shares a bucket across IPs")
	require.NoError(t, call("10.0.0.5", ""), "no account key means only the IP bucket applies")
}
