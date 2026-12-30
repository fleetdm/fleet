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
	h := &fleet.AppleMobileConditionalAccessHost{Platform: "ios", LastCheckInTime: now}
	require.False(t, appleMobileCompliant(h, false, nil, now), "unenrolled")
	h.ConnectedToFleet = true
	require.True(t, appleMobileCompliant(h, false, nil, now), "enrollment alone")
	h.OSVersion = "iOS 18.10"
	h.LostModeEnabled = new(false)
	h.LastMDMCheckIn = &now
	require.False(t, appleMobileCompliant(h, true, nil, now), "missing fleet")
	mdm := &fleet.TeamMDM{}
	require.False(t, appleMobileCompliant(h, true, mdm, now), "no minimum configured")
	mdm.IOSUpdates.MinimumVersion = optjson.SetString("18.9")
	mdm.IPadOSUpdates.MinimumVersion = optjson.SetString("18.11")
	require.True(t, appleMobileCompliant(h, true, mdm, now))
	h.Platform, h.OSVersion = "ipados", "iPadOS 18.10"
	require.False(t, appleMobileCompliant(h, true, mdm, now), "use the iPadOS target")
	mdm.IPadOSUpdates.MinimumVersion = optjson.SetString(fleet.AppleOSUpdateLatestVersion)
	require.False(t, appleMobileCompliant(h, true, mdm, now), "latest target not yet resolved")
	h.TargetOSVersion = "18.10"
	require.True(t, appleMobileCompliant(h, true, mdm, now))
	h.OSVersion = ""
	require.False(t, appleMobileCompliant(h, true, mdm, now), "missing OS version")
	h.OSVersion = "iPadOS 18.10"

	h.LostModeEnabled = nil
	require.False(t, appleMobileCompliant(h, true, mdm, now), "unknown Lost Mode")
	h.LostModeEnabled = new(true)
	require.False(t, appleMobileCompliant(h, true, mdm, now), "Lost Mode is enabled")
	h.LostModeEnabled = new(false)
	require.True(t, appleMobileCompliant(h, true, mdm, now))

	h.ConnectedToFleet = false
	require.False(t, appleMobileCompliant(h, true, mdm, now), "unenrolled even when all checks pass")
	h.ConnectedToFleet = true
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
			require.Equal(t, tc.want, appleMobileCompliant(h, true, mdm, now))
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
		{"managed iPad", "ipados", "iPadOS 18.2", true, new(uint(12))},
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
			var settings fleet.EntraConditionalAccessSettings
			ds.ConditionalAccessMicrosoftGetFunc = func(context.Context) (*fleet.ConditionalAccessMicrosoftIntegration, error) {
				return &fleet.ConditionalAccessMicrosoftIntegration{SetupDone: setup, TenantID: "test-tenant", ProxyServerSecret: "test-only"}, nil
			}
			ds.AppConfigFunc = func(context.Context) (*fleet.AppConfig, error) {
				cfg := &fleet.AppConfig{}
				cfg.Integrations.ConditionalAccessEnabled = optjson.SetBool(desktopEnabled)
				cfg.Integrations.EntraConditionalAccess = settings
				cfg.MDM.IOSUpdates.MinimumVersion = optjson.SetString("18.2")
				return cfg, nil
			}
			ds.TeamLitesByIDsFunc = func(_ context.Context, ids []uint) ([]*fleet.TeamLite, error) {
				require.Equal(t, []uint{*tc.team}, ids)
				team := &fleet.TeamLite{ID: ids[0]}
				team.Config.Integrations.ConditionalAccessEnabled = optjson.SetBool(desktopEnabled)
				team.Config.MDM.IPadOSUpdates.MinimumVersion = optjson.SetString("18.2")
				return []*fleet.TeamLite{team}, nil
			}

			var uploads, polls, confirms atomic.Int32
			var expectedCompliant atomic.Bool
			expectedCompliant.Store(tc.managed)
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
			ds.ClearAppleMobileConditionalAccessReportFunc = func(context.Context, *fleet.HostConditionalAccessStatus) (bool, error) {
				return true, nil
			}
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
			require.False(t, ds.ListAppleMobileConditionalAccessHostsFuncInvoked)
			desktopEnabled = false
			settings.EnableIOSIPadOS = true
			require.Error(t, svc.SyncAppleMobileConditionalAccess(ctx))
			require.Zero(t, confirms.Load())
			require.ErrorContains(t, svc.SyncAppleMobileConditionalAccess(ctx), "unexpected Microsoft compliance message ID")
			require.Zero(t, confirms.Load())
			require.NoError(t, svc.SyncAppleMobileConditionalAccess(ctx))
			require.Equal(t, int32(3), uploads.Load())
			require.Equal(t, int32(1), confirms.Load())
			require.Equal(t, tc.managed, *h.Compliant)
			require.False(t, ds.TeamLitesByIDsFuncInvoked)
			require.NoError(t, svc.SyncAppleMobileConditionalAccess(ctx))
			require.Equal(t, int32(3), uploads.Load())

			settings.RequireAdditionalChecks = true
			expectedCompliant.Store(false)
			require.NoError(t, svc.SyncAppleMobileConditionalAccess(ctx))
			require.False(t, *h.Compliant, "missing evidence")
			h.LostModeEnabled = new(false)
			h.LastMDMCheckIn = &h.LastCheckInTime
			expectedCompliant.Store(tc.managed)
			require.NoError(t, svc.SyncAppleMobileConditionalAccess(ctx))
			require.Equal(t, tc.managed, *h.Compliant)
			require.Equal(t, tc.team != nil, ds.TeamLitesByIDsFuncInvoked)
			before := uploads.Load()
			settings.EnableIOSIPadOS = false
			h.LostModeEnabled = new(true)
			require.NoError(t, svc.SyncAppleMobileConditionalAccess(ctx))
			require.Equal(t, before, uploads.Load())
		})
	}
}

func TestSyncDeletedAppleMobileConditionalAccess(t *testing.T) {
	old := conditionalAccessSetWaitTime
	conditionalAccessSetWaitTime = time.Millisecond
	t.Cleanup(func() { conditionalAccessSetWaitTime = old })
	ctx := license.NewContext(t.Context(), &fleet.LicenseInfo{Tier: fleet.TierPremium})

	for _, tc := range []struct {
		name          string
		deleted       bool
		failure       int
		wantErr       bool
		wantConfirmed bool
	}{
		{name: "deleted", deleted: true, wantConfirmed: true},
		{name: "deleted, user no longer in Entra", deleted: true, failure: http.StatusNotFound, wantConfirmed: true},
		{name: "deleted, Microsoft unavailable", deleted: true, failure: http.StatusInternalServerError, wantErr: true},
		{name: "not deleted, user no longer in Entra", failure: http.StatusNotFound, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := fleet.AppleMobileConditionalAccessHost{
				HostID: 42, DeviceID: "test-device", UserPrincipalName: "user@example.com", DisplayName: "Test", OSVersion: "iPadOS 18.2",
				Managed: new(true), Compliant: new(true), HostDeleted: tc.deleted, Platform: "ipados", LastCheckInTime: time.Now().Add(-time.Hour),
			}
			ds := new(mock.Store)
			ds.ConditionalAccessMicrosoftGetFunc = func(context.Context) (*fleet.ConditionalAccessMicrosoftIntegration, error) {
				return &fleet.ConditionalAccessMicrosoftIntegration{SetupDone: true, TenantID: "test-tenant", ProxyServerSecret: "test-only"}, nil
			}
			ds.AppConfigFunc = func(context.Context) (*fleet.AppConfig, error) {
				cfg := &fleet.AppConfig{}
				cfg.Integrations.EntraConditionalAccess = fleet.EntraConditionalAccessSettings{EnableIOSIPadOS: true, RequireAdditionalChecks: true}
				return cfg, nil
			}
			ds.ListAppleMobileConditionalAccessHostsFunc = func(context.Context, uint, int) ([]fleet.AppleMobileConditionalAccessHost, error) {
				return []fleet.AppleMobileConditionalAccessHost{h}, nil
			}
			ds.ClearAppleMobileConditionalAccessReportFunc = func(context.Context, *fleet.HostConditionalAccessStatus) (bool, error) {
				return true, nil
			}
			ds.ConfirmAppleMobileConditionalAccessFunc = func(_ context.Context, status *fleet.HostConditionalAccessStatus, managed, compliant bool) error {
				assert.Equal(t, &h.HostConditionalAccessStatus, status)
				assert.False(t, managed)
				assert.False(t, compliant)
				return nil
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method == http.MethodGet {
					_ = json.NewEncoder(w).Encode(map[string]string{"status": "Completed", "message_id": "receipt"})
					return
				}
				var body map[string]any
				assert.NoError(t, json.NewDecoder(req.Body).Decode(&body))
				assert.Equal(t, "test-device", body["deviceId"])
				assert.Equal(t, false, body["deviceManagementState"])
				assert.Equal(t, false, body["compliant"])
				if tc.failure != 0 {
					http.Error(w, "failed", tc.failure)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]string{"message_id": "receipt"})
			}))
			defer srv.Close()
			proxy, err := conditional_access_microsoft_proxy.New(srv.URL, func() (string, error) { return "https://fleet.example.com", nil })
			require.NoError(t, err)
			svc := &Service{ds: ds, logger: slog.New(slog.DiscardHandler), conditionalAccessMicrosoftProxy: proxy}

			err = svc.SyncAppleMobileConditionalAccess(ctx)
			require.Equal(t, tc.wantErr, err != nil, "err: %v", err)
			require.Equal(t, tc.wantConfirmed, ds.ConfirmAppleMobileConditionalAccessFuncInvoked)
		})
	}
}

func TestSyncAppleMobileConditionalAccessUnconfirmed(t *testing.T) {
	old := conditionalAccessSetWaitTime
	conditionalAccessSetWaitTime = time.Millisecond
	t.Cleanup(func() { conditionalAccessSetWaitTime = old })
	ctx := license.NewContext(t.Context(), &fleet.LicenseInfo{Tier: fleet.TierPremium})

	h := fleet.AppleMobileConditionalAccessHost{
		HostID: 42, DeviceID: "test-device", UserPrincipalName: "user@example.com", DisplayName: "Test", OSVersion: "iOS 18.2",
		Managed: new(false), Compliant: new(false), ConnectedToFleet: true, Platform: "ios", LastCheckInTime: time.Now(),
	}
	registrationChanged := false
	ds := new(mock.Store)
	ds.ConditionalAccessMicrosoftGetFunc = func(context.Context) (*fleet.ConditionalAccessMicrosoftIntegration, error) {
		return &fleet.ConditionalAccessMicrosoftIntegration{SetupDone: true, TenantID: "test-tenant", ProxyServerSecret: "test-only"}, nil
	}
	ds.AppConfigFunc = func(context.Context) (*fleet.AppConfig, error) {
		cfg := &fleet.AppConfig{}
		cfg.Integrations.EntraConditionalAccess.EnableIOSIPadOS = true
		return cfg, nil
	}
	ds.ListAppleMobileConditionalAccessHostsFunc = func(context.Context, uint, int) ([]fleet.AppleMobileConditionalAccessHost, error) {
		return []fleet.AppleMobileConditionalAccessHost{h}, nil
	}
	ds.ClearAppleMobileConditionalAccessReportFunc = func(context.Context, *fleet.HostConditionalAccessStatus) (bool, error) {
		if registrationChanged {
			return false, nil
		}
		h.Managed, h.Compliant = nil, nil
		return true, nil
	}
	ds.ConfirmAppleMobileConditionalAccessFunc = func(_ context.Context, _ *fleet.HostConditionalAccessStatus, managed, compliant bool) error {
		h.Managed, h.Compliant = &managed, &compliant
		return nil
	}
	var reports []any
	receipt := "lost"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]string{"status": "Completed", "message_id": receipt})
			return
		}
		var body map[string]any
		assert.NoError(t, json.NewDecoder(req.Body).Decode(&body))
		reports = append(reports, body["compliant"])
		_ = json.NewEncoder(w).Encode(map[string]string{"message_id": "receipt"})
	}))
	defer srv.Close()
	proxy, err := conditional_access_microsoft_proxy.New(srv.URL, func() (string, error) { return "https://fleet.example.com", nil })
	require.NoError(t, err)
	svc := &Service{ds: ds, logger: slog.New(slog.DiscardHandler), conditionalAccessMicrosoftProxy: proxy}

	// Microsoft applies the report but Fleet never gets the confirmation.
	require.Error(t, svc.SyncAppleMobileConditionalAccess(ctx))
	require.Equal(t, []any{true}, reports)

	// The device goes back to its last confirmed status, which Entra no longer has.
	h.ConnectedToFleet = false
	receipt = "receipt"
	require.NoError(t, svc.SyncAppleMobileConditionalAccess(ctx))
	require.Equal(t, []any{true, false}, reports)
	require.NoError(t, svc.SyncAppleMobileConditionalAccess(ctx))
	require.Len(t, reports, 2, "a confirmed report isn't sent again")

	h.ConnectedToFleet = true
	registrationChanged = true
	require.NoError(t, svc.SyncAppleMobileConditionalAccess(ctx))
	require.Len(t, reports, 2, "a registration that changed isn't reported with its old device ID")
}
