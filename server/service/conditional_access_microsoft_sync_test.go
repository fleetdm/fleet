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

func TestAppleMobileCompliant(t *testing.T) {
	now := time.Now()
	cfg := &fleet.TeamConfigLite{}
	h := &fleet.AppleMobileConditionalAccessHost{Platform: "ios", LastCheckInTime: now}
	require.True(t, appleMobileCompliant(h, cfg, now), "no checks configured")
	checks := &fleet.AppleMobileCompliance{}
	cfg.Integrations.AppleMobileCompliance = checks
	require.True(t, appleMobileCompliant(h, cfg, now), "all checks disabled")

	checks.RequireMinimumOSVersion = true
	h.OSVersion = "iOS 18.10"
	require.False(t, appleMobileCompliant(h, cfg, now), "no minimum configured")
	cfg.MDM.IOSUpdates.MinimumVersion = optjson.SetString("18.9")
	cfg.MDM.IPadOSUpdates.MinimumVersion = optjson.SetString("18.11")
	require.True(t, appleMobileCompliant(h, cfg, now))
	h.Platform, h.OSVersion = "ipados", "iPadOS 18.10"
	require.False(t, appleMobileCompliant(h, cfg, now), "use the iPadOS target")
	cfg.MDM.IPadOSUpdates.MinimumVersion = optjson.SetString(fleet.AppleOSUpdateLatestVersion)
	require.False(t, appleMobileCompliant(h, cfg, now), "latest target not yet resolved")
	h.TargetOSVersion = "18.10"
	require.True(t, appleMobileCompliant(h, cfg, now))
	h.OSVersion = ""
	require.False(t, appleMobileCompliant(h, cfg, now), "missing OS version")
	h.OSVersion = "iPadOS 18.10"

	checks.RequireLostModeDisabled = true
	require.False(t, appleMobileCompliant(h, cfg, now), "unknown Lost Mode")
	h.LostModeEnabled = new(true)
	require.False(t, appleMobileCompliant(h, cfg, now), "Lost Mode is enabled")
	h.LostModeEnabled = new(false)
	require.True(t, appleMobileCompliant(h, cfg, now))

	checks.MaxMDMCheckInHours = 24
	for _, tc := range []struct {
		name    string
		checkIn *time.Time
		want    bool
	}{
		{"missing MDM check-in with recent host activity", nil, false},
		{"future", new(now.Add(time.Minute)), false},
		{"too old", new(now.Add(-24*time.Hour - time.Second)), false},
		{"at the limit", new(now.Add(-24 * time.Hour)), true},
		{"current", &now, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h.LastMDMCheckIn = tc.checkIn
			require.Equal(t, tc.want, appleMobileCompliant(h, cfg, now))
		})
	}
}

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
				HostID: 42, DeviceID: "test-device", UserPrincipalName: "user@example.com",
				DisplayName: "Test", OSVersion: tc.version,
				TeamID: tc.team, Platform: tc.platform, ConnectedToFleet: tc.managed,
				LastCheckInTime: time.Now().Add(-time.Hour),
			}
			ds := new(mock.Store)
			ds.ListAppleMobileConditionalAccessHostsFunc = func(ctx context.Context, after uint, limit int) ([]fleet.AppleMobileConditionalAccessHost, error) {
				return []fleet.AppleMobileConditionalAccessHost{h}, nil
			}
			setup, desktopEnabled := false, true
			var checks *fleet.AppleMobileCompliance
			ds.ConditionalAccessMicrosoftGetFunc = func(context.Context) (*fleet.ConditionalAccessMicrosoftIntegration, error) {
				return &fleet.ConditionalAccessMicrosoftIntegration{SetupDone: setup, TenantID: "test-tenant", ProxyServerSecret: "test-only"}, nil
			}
			ds.AppConfigFunc = func(context.Context) (*fleet.AppConfig, error) {
				cfg := &fleet.AppConfig{}
				cfg.Integrations.ConditionalAccessEnabled = optjson.SetBool(desktopEnabled)
				cfg.Integrations.AppleMobileCompliance = checks
				return cfg, nil
			}
			ds.TeamLitesByIDsFunc = func(_ context.Context, ids []uint) ([]*fleet.TeamLite, error) {
				require.Equal(t, []uint{*tc.team}, ids)
				team := &fleet.TeamLite{ID: ids[0]}
				team.Config.Integrations.ConditionalAccessEnabled = optjson.SetBool(desktopEnabled)
				team.Config.Integrations.AppleMobileCompliance = checks
				return []*fleet.TeamLite{team}, nil
			}

			var uploads, polls, confirms atomic.Int32
			var expectedCompliant atomic.Bool
			expectedCompliant.Store(true)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch req.Method + " " + req.URL.Path {
				case "POST /api/v1/microsoft-compliance-partner/device":
					var body map[string]any
					assert.NoError(t, json.NewDecoder(req.Body).Decode(&body))
					assert.Equal(t, "iOS", body["os"])
					assert.Equal(t, "18.2", body["osVersion"])
					assert.Equal(t, h.DeviceID, body["deviceId"])
					assert.Equal(t, h.UserPrincipalName, body["userPrincipalName"])
					assert.InDelta(t, h.LastCheckInTime.Unix(), body["lastCheckInTime"], 0)
					assert.Equal(t, tc.managed, body["deviceManagementState"])
					assert.Equal(t, expectedCompliant.Load(), body["compliant"])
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
			ds.ConfirmAppleMobileConditionalAccessFunc = func(_ context.Context, status *fleet.HostConditionalAccessStatus, managed, compliant bool) error {
				assert.GreaterOrEqual(t, polls.Load(), int32(2))
				assert.Equal(t, &h.HostConditionalAccessStatus, status)
				assert.Equal(t, tc.managed, managed)
				assert.Equal(t, expectedCompliant.Load(), compliant)
				h.Managed, h.Compliant = &managed, &compliant
				confirms.Add(1)
				return nil
			}
			svc := &Service{ds: ds, logger: slog.New(slog.DiscardHandler), conditionalAccessMicrosoftProxy: proxy}
			require.NoError(t, svc.SyncAppleMobileConditionalAccess(t.Context()))
			require.False(t, ds.ListAppleMobileConditionalAccessHostsFuncInvoked)
			require.NoError(t, svc.SyncAppleMobileConditionalAccess(ctx))
			setup = true
			require.NoError(t, svc.SyncAppleMobileConditionalAccess(ctx))
			require.Zero(t, uploads.Load())
			// Desktop can be on without reporting any mobile devices, and vice versa.
			checks = &fleet.AppleMobileCompliance{Enabled: false}
			require.NoError(t, svc.SyncAppleMobileConditionalAccess(ctx))
			require.Zero(t, uploads.Load())
			desktopEnabled = false
			checks.Enabled = true
			require.Error(t, svc.SyncAppleMobileConditionalAccess(ctx))
			require.Zero(t, confirms.Load())
			require.ErrorContains(t, svc.SyncAppleMobileConditionalAccess(ctx), "unexpected Microsoft compliance message ID")
			require.Zero(t, confirms.Load())
			require.NoError(t, svc.SyncAppleMobileConditionalAccess(ctx))
			require.Equal(t, int32(3), uploads.Load())
			require.Equal(t, int32(1), confirms.Load())
			require.True(t, *h.Compliant)
			// Only checks change. The enrollment and registration are unchanged.
			require.NoError(t, svc.SyncAppleMobileConditionalAccess(ctx))
			require.Equal(t, int32(3), uploads.Load())
			checks.RequireLostModeDisabled = true
			expectedCompliant.Store(false)
			require.NoError(t, svc.SyncAppleMobileConditionalAccess(ctx))
			require.False(t, *h.Compliant, "missing Lost Mode evidence")
			h.LostModeEnabled = new(false)
			expectedCompliant.Store(true)
			require.NoError(t, svc.SyncAppleMobileConditionalAccess(ctx))
			require.True(t, *h.Compliant)
			require.Equal(t, int32(5), uploads.Load())
			checks.Enabled = false
			h.LostModeEnabled = new(true)
			require.NoError(t, svc.SyncAppleMobileConditionalAccess(ctx))
			require.Equal(t, int32(5), uploads.Load())
		})
	}
}
