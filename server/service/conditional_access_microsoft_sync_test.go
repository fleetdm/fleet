package service

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/pkg/optjson"
	"github.com/fleetdm/fleet/v4/server/contexts/license"
	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/mock"
	"github.com/fleetdm/fleet/v4/server/service/conditional_access_microsoft_proxy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSyncAppleMobileConditionalAccess(t *testing.T) {
	old := conditionalAccessSetWaitTime
	conditionalAccessSetWaitTime = time.Millisecond
	t.Cleanup(func() { conditionalAccessSetWaitTime = old })

	ctx := license.NewContext(t.Context(), &fleet.LicenseInfo{Tier: fleet.TierPremium})
	for _, tc := range []struct {
		name     string
		platform string
		version  string
		managed  bool
		team     *uint
	}{
		{"managed iPhone", "ios", "iOS 18.2", true, nil},
		{"disconnected iPad", "ipados", "iPadOS 18.2", false, new(uint(12))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := fleet.AppleMobileConditionalAccessHost{
				HostConditionalAccessStatus: fleet.HostConditionalAccessStatus{
					HostID: 42, DeviceID: "test-device", UserPrincipalName: "user@example.com",
					DisplayName: "Test", OSVersion: tc.version,
				},
				TeamID: tc.team, Platform: tc.platform, ConnectedToFleet: tc.managed,
				LastCheckInTime: time.Now().Add(-time.Hour),
			}
			ds := new(mock.Store)
			ds.ListPendingAppleMobileConditionalAccessHostsFunc = func(ctx context.Context, after uint, limit int) ([]fleet.AppleMobileConditionalAccessHost, error) {
				return []fleet.AppleMobileConditionalAccessHost{h}, nil
			}
			setup, enabled := false, false
			ds.ConditionalAccessMicrosoftGetFunc = func(context.Context) (*fleet.ConditionalAccessMicrosoftIntegration, error) {
				return &fleet.ConditionalAccessMicrosoftIntegration{SetupDone: setup, TenantID: "test-tenant", ProxyServerSecret: "test-only"}, nil
			}
			ds.AppConfigFunc = func(context.Context) (*fleet.AppConfig, error) {
				cfg := &fleet.AppConfig{}
				cfg.Integrations.ConditionalAccessEnabled = optjson.SetBool(enabled)
				return cfg, nil
			}
			ds.TeamLiteFunc = func(_ context.Context, id uint) (*fleet.TeamLite, error) {
				team := &fleet.TeamLite{ID: id}
				team.Config.Integrations.ConditionalAccessEnabled = optjson.SetBool(enabled)
				return team, nil
			}

			var uploads, polls, confirms atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch req.Method + " " + req.URL.Path {
				case "POST /api/v1/microsoft-compliance-partner/device":
					var body map[string]any
					assert.NoError(t, json.NewDecoder(req.Body).Decode(&body))
					assert.Equal(t, "iOS", body["os"])
					assert.Equal(t, "18.2", body["osVersion"])
					assert.Equal(t, h.DeviceID, body["deviceId"])
					assert.Equal(t, h.UserPrincipalName, body["userPrincipalName"])
					assert.Equal(t, float64(h.LastCheckInTime.Unix()), body["lastCheckInTime"])
					assert.Equal(t, tc.managed, body["deviceManagementState"])
					assert.Equal(t, tc.managed, body["compliant"])
					if uploads.Add(1) == 1 {
						http.Error(w, "user not found", http.StatusNotFound)
						return
					}
					_ = json.NewEncoder(w).Encode(map[string]string{"message_id": "receipt"})
				case "GET /api/v1/microsoft-compliance-partner/device/message":
					assert.Equal(t, "receipt", req.URL.Query().Get("messageId"))
					if uploads.Load() == 2 {
						_ = json.NewEncoder(w).Encode(map[string]string{"status": "Completed", "message_id": "unrelated"})
						return
					}
					status := "Pending"
					if polls.Add(1) > 1 {
						status = "Completed"
					}
					_ = json.NewEncoder(w).Encode(map[string]string{"status": status, "message_id": "receipt"})
				default:
					t.Errorf("unexpected request %s %s", req.Method, req.URL.Path)
					http.NotFound(w, req)
				}
			}))
			defer srv.Close()
			proxy, err := conditional_access_microsoft_proxy.New(srv.URL, func() (string, error) { return "https://fleet.example.com", nil })
			require.NoError(t, err)
			ds.ConfirmAppleMobileConditionalAccessFunc = func(_ context.Context, status *fleet.HostConditionalAccessStatus, managed bool) error {
				assert.Equal(t, int32(2), polls.Load())
				assert.Equal(t, &h.HostConditionalAccessStatus, status)
				assert.Equal(t, tc.managed, managed)
				confirms.Add(1)
				return nil
			}
			svc := &Service{ds: ds, logger: slog.New(slog.DiscardHandler), conditionalAccessMicrosoftProxy: proxy}
			require.NoError(t, svc.SyncAppleMobileConditionalAccess(t.Context()))
			require.False(t, ds.ListPendingAppleMobileConditionalAccessHostsFuncInvoked)
			require.NoError(t, svc.SyncAppleMobileConditionalAccess(ctx))
			setup = true
			require.NoError(t, svc.SyncAppleMobileConditionalAccess(ctx))
			require.Zero(t, uploads.Load())
			enabled = true
			require.Error(t, svc.SyncAppleMobileConditionalAccess(ctx))
			require.Zero(t, confirms.Load())
			require.ErrorContains(t, svc.SyncAppleMobileConditionalAccess(ctx), "unexpected Microsoft compliance message ID")
			require.Zero(t, confirms.Load())
			require.NoError(t, svc.SyncAppleMobileConditionalAccess(ctx))
			require.Equal(t, int32(3), uploads.Load())
			require.Equal(t, int32(1), confirms.Load())
		})
	}
}
