package service

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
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
	require.True(t, appleMobileCompliant(h, true, mdm, now), "no minimum configured skips the OS check")
	mdm.IOSUpdates.MinimumVersion = optjson.SetString("18.9")
	mdm.IPadOSUpdates.MinimumVersion = optjson.SetString("18.11")
	require.True(t, appleMobileCompliant(h, true, mdm, now))
	h.Platform, h.OSVersion = "ipados", "iPadOS 18.10"
	require.False(t, appleMobileCompliant(h, true, mdm, now), "use the iPadOS target")
	mdm.IPadOSUpdates.MinimumVersion = optjson.SetString(fleet.AppleOSUpdateLatestVersion)
	require.False(t, appleMobileCompliant(h, true, mdm, now), "latest version not known")
	h.LatestOSVersion = "18.10"
	require.True(t, appleMobileCompliant(h, true, mdm, now))
	h.OSVersion = ""
	require.False(t, appleMobileCompliant(h, true, mdm, now), "missing OS version")
	h.OSVersion = "iPadOS 18.10"

	h.LostModeEnabled = nil
	require.False(t, appleMobileCompliant(h, true, mdm, now), "unknown Lost Mode")
	h.AccountDriven = true
	require.True(t, appleMobileCompliant(h, true, mdm, now), "account-driven hosts can't report Lost Mode")
	h.OSVersion = "iPadOS 18.9"
	require.False(t, appleMobileCompliant(h, true, mdm, now), "the other checks apply to account-driven hosts")
	h.AccountDriven, h.OSVersion = false, "iPadOS 18.10"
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
					assert.Equal(t, map[string]string{"ios": "iPhone", "ipados": "iPad"}[tc.platform], body["deviceType"])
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
			registrationChanged := false
			ds.ClearAppleMobileConditionalAccessReportFunc = func(context.Context, *fleet.HostConditionalAccessStatus) (bool, error) {
				return !registrationChanged, nil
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
			registrationChanged = true
			h.Compliant = nil
			require.NoError(t, svc.SyncAppleMobileConditionalAccess(ctx))
			require.Equal(t, before, uploads.Load(), "a registration that changed isn't reported with its old device ID")
			registrationChanged = false
			settings.EnableIOSIPadOS = false
			h.LostModeEnabled = new(true)
			require.NoError(t, svc.SyncAppleMobileConditionalAccess(ctx))
			require.Equal(t, before, uploads.Load())
		})
	}
}

func TestSyncAppleMobileConditionalAccessLatestOSVersion(t *testing.T) {
	old := conditionalAccessSetWaitTime
	conditionalAccessSetWaitTime = time.Millisecond
	t.Cleanup(func() { conditionalAccessSetWaitTime = old })
	ctx := license.NewContext(t.Context(), &fleet.LicenseInfo{Tier: fleet.TierPremium})

	now := time.Now()
	newHost := func(id uint, deviceID, platform, model, version string, teamID *uint) fleet.AppleMobileConditionalAccessHost {
		return fleet.AppleMobileConditionalAccessHost{
			HostID: id, DeviceID: deviceID, UserPrincipalName: "user@example.com", OSVersion: version,
			Platform: platform, TeamID: teamID, ConnectedToFleet: true, LastCheckInTime: now, LastMDMCheckIn: &now,
			LostModeEnabled: new(false), HardwareModel: model,
		}
	}
	latestFleet, otherFleet := new(uint(1)), new(uint(2))
	accountDriven := newHost(1, "account-driven", "ios", "iPhone17,1", "iOS 26.2", latestFleet)
	accountDriven.AccountDriven, accountDriven.LostModeEnabled = true, nil
	hosts := []fleet.AppleMobileConditionalAccessHost{
		accountDriven,
		newHost(2, "outdated", "ios", "iPhone17,1", "iOS 26.1", latestFleet),
		newHost(3, "latest for an older model", "ios", "iPhone11,2", "iOS 18.7", latestFleet),
		newHost(4, "latest iPad", "ipados", "iPad16,3", "iPadOS 26.2", latestFleet),
		newHost(5, "unlisted model", "ios", "iPhone99,9", "iOS 26.2", latestFleet),
		newHost(6, "no model", "ios", "", "iOS 26.2", latestFleet),
		newHost(7, "specific version", "ios", "iPhone17,1", "iOS 26.1", otherFleet),
	}
	want := map[string]bool{
		"account-driven": true, "outdated": false, "latest for an older model": true, "latest iPad": true,
		"unlisted model": false, "no model": false, "specific version": true,
	}

	ds := new(mock.Store)
	requireAdditionalChecks := true
	ds.ConditionalAccessMicrosoftGetFunc = func(context.Context) (*fleet.ConditionalAccessMicrosoftIntegration, error) {
		return &fleet.ConditionalAccessMicrosoftIntegration{SetupDone: true, TenantID: "test-tenant", ProxyServerSecret: "test-only"}, nil
	}
	ds.AppConfigFunc = func(context.Context) (*fleet.AppConfig, error) {
		cfg := &fleet.AppConfig{}
		cfg.Integrations.EntraConditionalAccess = fleet.EntraConditionalAccessSettings{
			EnableIOSIPadOS: true, RequireAdditionalChecks: requireAdditionalChecks,
		}
		return cfg, nil
	}
	ds.TeamLitesByIDsFunc = func(context.Context, []uint) ([]*fleet.TeamLite, error) {
		latest, other := &fleet.TeamLite{ID: *latestFleet}, &fleet.TeamLite{ID: *otherFleet}
		latest.Config.MDM.IOSUpdates.MinimumVersion = optjson.SetString(fleet.AppleOSUpdateLatestVersion)
		latest.Config.MDM.IPadOSUpdates.MinimumVersion = optjson.SetString(fleet.AppleOSUpdateLatestVersion)
		other.Config.MDM.IOSUpdates.MinimumVersion = optjson.SetString("26.1")
		return []*fleet.TeamLite{latest, other}, nil
	}
	ds.ListAppleMobileConditionalAccessHostsFunc = func(context.Context, uint, int) ([]fleet.AppleMobileConditionalAccessHost, error) {
		return slices.Clone(hosts), nil
	}
	var assetsErr error
	ds.ListAppleOSUpdateAssetsFunc = func(context.Context) (map[string][]fleet.AppleSoftwareUpdateAsset, error) {
		return map[string][]fleet.AppleSoftwareUpdateAsset{"ios": {
			{ProductVersion: "18.7", SupportedDevices: fleet.SliceString{"iPhone11,2", "iPhone17,1"}},
			{ProductVersion: "26.2", SupportedDevices: fleet.SliceString{"iPhone17,1", "iPad16,3"}},
			{ProductVersion: "26.1", SupportedDevices: fleet.SliceString{"iPhone17,1", "iPad16,3"}},
		}}, assetsErr
	}
	ds.ClearAppleMobileConditionalAccessReportFunc = func(context.Context, *fleet.HostConditionalAccessStatus) (bool, error) {
		return true, nil
	}
	var mu sync.Mutex
	reported := map[string]bool{}
	ds.ConfirmAppleMobileConditionalAccessFunc = func(_ context.Context, status *fleet.HostConditionalAccessStatus, _, compliant bool) error {
		mu.Lock()
		defer mu.Unlock()
		reported[status.DeviceID] = compliant
		return nil
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPost {
			_ = json.NewEncoder(w).Encode(map[string]string{"message_id": "receipt"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "Completed", "message_id": "receipt"})
	}))
	t.Cleanup(srv.Close)
	proxy, err := conditional_access_microsoft_proxy.New(srv.URL, func() (string, error) { return "https://fleet.example.com", nil })
	require.NoError(t, err)
	svc := &Service{ds: ds, logger: slog.New(slog.DiscardHandler), conditionalAccessMicrosoftProxy: proxy}

	require.NoError(t, svc.SyncAppleMobileConditionalAccess(ctx))
	require.Equal(t, want, reported)

	// Nothing is reported from an incomplete evaluation.
	clear(reported)
	assetsErr = errors.New("db down")
	require.ErrorContains(t, svc.SyncAppleMobileConditionalAccess(ctx), "db down")
	require.Empty(t, reported)

	requireAdditionalChecks = false
	ds.ListAppleOSUpdateAssetsFuncInvoked = false
	require.NoError(t, svc.SyncAppleMobileConditionalAccess(ctx))
	require.Len(t, reported, len(hosts))
	require.False(t, ds.ListAppleOSUpdateAssetsFuncInvoked)
}

func TestSetHostConditionalAccessMessageStatus(t *testing.T) {
	oldWait, oldTimeout := conditionalAccessSetWaitTime, conditionalAccessSetTimeout
	conditionalAccessSetWaitTime = time.Millisecond
	t.Cleanup(func() { conditionalAccessSetWaitTime, conditionalAccessSetTimeout = oldWait, oldTimeout })

	const reason = "Missing required property, DeviceType"
	for _, tc := range []struct {
		name      string
		responses []map[string]string // the last one repeats; nil is a proxy error
		timeout   time.Duration
		wantErrs  []string
		wantPolls int32 // 0 means any
	}{
		{
			name:      "failed stops right away",
			responses: []map[string]string{{"status": "Failed", "detail": reason}},
			timeout:   time.Minute, wantErrs: []string{"Microsoft failed the compliance report", reason}, wantPolls: 1,
		},
		{
			name:      "failed without a detail",
			responses: []map[string]string{{"status": "Failed"}},
			timeout:   time.Minute, wantErrs: []string{"no detail provided"}, wantPolls: 1,
		},
		{
			name:      "keeps checking until completed",
			responses: []map[string]string{{"status": "Pending"}, nil, {"status": "Completed"}},
			timeout:   time.Minute, wantPolls: 3,
		},
		{
			name:      "timeout has the last status",
			responses: []map[string]string{{"status": "Pending"}},
			timeout:   250 * time.Millisecond, wantErrs: []string{"timeout waiting for message", "last status: Pending"},
		},
	} {
		for _, platform := range []string{"darwin", "ios"} {
			t.Run(tc.name+"/"+platform, func(t *testing.T) {
				conditionalAccessSetTimeout = tc.timeout
				var polls atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					if req.Method == http.MethodPost {
						var report map[string]any
						assert.NoError(t, json.NewDecoder(req.Body).Decode(&report))
						if platform == "darwin" {
							assert.NotContains(t, report, "deviceType")
						}
						_ = json.NewEncoder(w).Encode(map[string]string{"message_id": "receipt"})
						return
					}
					resp := tc.responses[min(int(polls.Add(1)), len(tc.responses))-1]
					if resp == nil {
						http.Error(w, "unavailable", http.StatusBadGateway)
						return
					}
					body := map[string]string{"message_id": "receipt"}
					maps.Copy(body, resp)
					_ = json.NewEncoder(w).Encode(body)
				}))
				defer srv.Close()
				proxy, err := conditional_access_microsoft_proxy.New(srv.URL, func() (string, error) { return "https://fleet.example.com", nil })
				require.NoError(t, err)

				ds := new(mock.Store)
				ds.SetHostConditionalAccessStatusFunc = func(context.Context, uint, bool, bool) error { return nil }
				ds.ConfirmAppleMobileConditionalAccessFunc = func(context.Context, *fleet.HostConditionalAccessStatus, bool, bool) error { return nil }
				svc := &Service{ds: ds, logger: slog.New(slog.DiscardHandler), conditionalAccessMicrosoftProxy: proxy}

				err = svc.setHostConditionalAccess(t.Context(), &fleet.ConditionalAccessMicrosoftIntegration{}, platform,
					&fleet.HostConditionalAccessStatus{HostID: 42}, true, true, time.Now(), nil)
				saved := ds.SetHostConditionalAccessStatusFuncInvoked || ds.ConfirmAppleMobileConditionalAccessFuncInvoked
				if len(tc.wantErrs) == 0 {
					require.NoError(t, err)
				}
				for _, want := range tc.wantErrs {
					require.ErrorContains(t, err, want)
				}
				require.Equal(t, len(tc.wantErrs) == 0, saved, "only a completed report is saved")
				if tc.wantPolls > 0 {
					require.Equal(t, tc.wantPolls, polls.Load())
				}
			})
		}
	}
}
