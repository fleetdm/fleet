package service

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	activity_api "github.com/fleetdm/fleet/v4/server/activity/api"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/fleetdm/fleet/v4/server/service/conditional_access_microsoft_proxy"
	"github.com/stretchr/testify/require"
)

type caActivityRecorder struct {
	mu     sync.Mutex
	failed []fleet.ActivityTypeFailedAutomationConditionalAccess
	ran    []fleet.ActivityTypeRanAutomationConditionalAccess
}

func (r *caActivityRecorder) service() *mock.MockActivityService {
	return &mock.MockActivityService{NewActivityFunc: func(_ context.Context, _ *activity_api.User, activity fleet.ActivityDetails) error {
		r.mu.Lock()
		defer r.mu.Unlock()
		switch act := activity.(type) {
		case fleet.ActivityTypeFailedAutomationConditionalAccess:
			r.failed = append(r.failed, act)
		case fleet.ActivityTypeRanAutomationConditionalAccess:
			r.ran = append(r.ran, act)
		}
		return nil
	}}
}

func newConditionalAccessPushTestService(t *testing.T, proxy *mockedConditionalAccessMicrosoftProxy, rec *caActivityRecorder) (*Service, *mock.Store) {
	ds := new(mock.Store)
	ds.ConditionalAccessMicrosoftGetFunc = func(ctx context.Context) (*fleet.ConditionalAccessMicrosoftIntegration, error) {
		return &fleet.ConditionalAccessMicrosoftIntegration{TenantID: "tenant", ProxyServerSecret: "secret", SetupDone: true}, nil
	}
	ds.SetHostConditionalAccessStatusFunc = func(ctx context.Context, hostID uint, managed, compliant bool) error {
		return nil
	}
	svc := &Service{
		ds:                              ds,
		logger:                          slog.New(slog.DiscardHandler),
		activitySvc:                     rec.service(),
		conditionalAccessMicrosoftProxy: proxy,
	}

	prevWait := conditionalAccessSetWaitTime
	conditionalAccessSetWaitTime = 10 * time.Millisecond
	t.Cleanup(func() { conditionalAccessSetWaitTime = prevWait })

	return svc, ds
}

func proxyRejects(code int, body string) func(context.Context, string, string, string, string, bool, string, string, string, bool, time.Time) (*conditional_access_microsoft_proxy.SetComplianceStatusResponse, error) {
	return func(context.Context, string, string, string, string, bool, string, string, string, bool, time.Time) (*conditional_access_microsoft_proxy.SetComplianceStatusResponse, error) {
		// Wrapped the same way Proxy.SetComplianceStatus wraps it.
		return nil, fmt.Errorf("set compliance status response failed: %w", &conditional_access_microsoft_proxy.StatusError{Code: code, RespErr: body})
	}
}

func TestSetHostConditionalAccessUserNotFound(t *testing.T) {
	rec := &caActivityRecorder{}
	proxy := &mockedConditionalAccessMicrosoftProxy{setComplianceStatusFunc: proxyRejects(404, "Not Found")}
	svc, ds := newConditionalAccessPushTestService(t, proxy, rec)

	var savedManaged, savedCompliant *bool
	ds.SetHostConditionalAccessStatusFunc = func(ctx context.Context, hostID uint, managed, compliant bool) error {
		require.Equal(t, uint(42), hostID)
		savedManaged, savedCompliant = &managed, &compliant
		return nil
	}

	err := svc.setHostConditionalAccess(42, "darwin", &fleet.HostConditionalAccessStatus{DeviceID: "dev", UserPrincipalName: "gone@example.com"}, true, false, []uint{7, 8})
	require.Error(t, err)

	// The attempted state is stored so the next policy evaluation doesn't push again.
	require.NotNil(t, savedManaged)
	require.True(t, *savedManaged)
	require.NotNil(t, savedCompliant)
	require.False(t, *savedCompliant)

	require.Len(t, rec.failed, 2)
	for _, act := range rec.failed {
		require.Equal(t, 404, act.StatusCode)
	}
	require.Empty(t, rec.ran)
}

func TestSetHostConditionalAccessTransientFailureRetries(t *testing.T) {
	rec := &caActivityRecorder{}
	proxy := &mockedConditionalAccessMicrosoftProxy{setComplianceStatusFunc: proxyRejects(500, "boom")}
	svc, ds := newConditionalAccessPushTestService(t, proxy, rec)

	err := svc.setHostConditionalAccess(42, "windows", &fleet.HostConditionalAccessStatus{DeviceID: "dev"}, true, false, []uint{7})
	require.Error(t, err)
	require.False(t, ds.SetHostConditionalAccessStatusFuncInvoked)
	require.Len(t, rec.failed, 1)
	require.Equal(t, 500, rec.failed[0].StatusCode)
}
