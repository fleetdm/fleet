package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	apple_mdm "github.com/fleetdm/fleet/v4/server/mdm/apple"
	"github.com/fleetdm/fleet/v4/server/mdm/nanomdm/mdm"
	"github.com/fleetdm/fleet/v4/server/mock"
	mdmmock "github.com/fleetdm/fleet/v4/server/mock/mdm"
	"github.com/stretchr/testify/require"
)

func TestResolveUserChannelDeliveries(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx := context.Background()

	recentlyEnrolled := time.Now().Add(-30 * time.Minute)
	pastGrace := time.Now().Add(-(apple_mdm.HoursToWaitForUserEnrollmentAfterDeviceEnrollment + 1) * time.Hour)

	// One user-scoped install row per host, so we can observe how its status is
	// mutated by the delivery decision.
	newRows := func(hostUUIDs ...string) map[string]*fleet.MDMAppleHostDeclaration {
		rows := make(map[string]*fleet.MDMAppleHostDeclaration, len(hostUUIDs))
		for _, h := range hostUUIDs {
			pending := fleet.MDMDeliveryPending
			rows[h] = &fleet.MDMAppleHostDeclaration{
				HostUUID:      h,
				Scope:         fleet.PayloadScopeUser,
				OperationType: fleet.MDMOperationTypeInstall,
				Status:        &pending,
			}
		}
		return rows
	}
	toSlice := func(m map[string]*fleet.MDMAppleHostDeclaration) []*fleet.MDMAppleHostDeclaration {
		out := make([]*fleet.MDMAppleHostDeclaration, 0, len(m))
		for _, r := range m {
			out = append(out, r)
		}
		return out
	}

	t.Run("user channel exists -> deliver, row stays pending", func(t *testing.T) {
		host := &fleet.AppleHostReconcileInfo{UUID: "h1", Platform: "darwin", DeviceEnrolledAt: &recentlyEnrolled}
		rows := newRows("h1")
		resolver := func(hostUUID string) (string, error) { return "h1:user", nil }

		send, toDelete, err := resolveUserChannelDeliveries(ctx, logger, []*fleet.AppleHostReconcileInfo{host}, []string{"h1"}, toSlice(rows), resolver)
		require.NoError(t, err)
		require.Equal(t, []string{"h1:user"}, send)
		require.Empty(t, toDelete)
		require.NotNil(t, rows["h1"].Status)
		require.Equal(t, fleet.MDMDeliveryPending, *rows["h1"].Status)
	})

	t.Run("no user channel within grace -> hold (nil status), no send", func(t *testing.T) {
		host := &fleet.AppleHostReconcileInfo{UUID: "h2", Platform: "darwin", DeviceEnrolledAt: &recentlyEnrolled}
		rows := newRows("h2")
		resolver := func(hostUUID string) (string, error) { return "", nil }

		send, toDelete, err := resolveUserChannelDeliveries(ctx, logger, []*fleet.AppleHostReconcileInfo{host}, []string{"h2"}, toSlice(rows), resolver)
		require.NoError(t, err)
		require.Empty(t, send)
		require.Empty(t, toDelete)
		require.Nil(t, rows["h2"].Status, "held row should have a nil status so the next tick retries")
	})

	t.Run("no user channel past grace -> failed with detail", func(t *testing.T) {
		host := &fleet.AppleHostReconcileInfo{UUID: "h3", Platform: "darwin", DeviceEnrolledAt: &pastGrace}
		rows := newRows("h3")
		resolver := func(hostUUID string) (string, error) { return "", nil }

		send, toDelete, err := resolveUserChannelDeliveries(ctx, logger, []*fleet.AppleHostReconcileInfo{host}, []string{"h3"}, toSlice(rows), resolver)
		require.NoError(t, err)
		require.Empty(t, send)
		require.Empty(t, toDelete)
		require.Equal(t, apple_mdm.UserChannelMissingDetail, rows["h3"].Detail)
		require.NotNil(t, rows["h3"].Status)
		require.Equal(t, fleet.MDMDeliveryFailed, *rows["h3"].Status)
	})

	t.Run("iOS/iPadOS -> failed with mobile-specific detail regardless of grace", func(t *testing.T) {
		for _, platform := range []string{"ios", "ipados"} {
			host := &fleet.AppleHostReconcileInfo{UUID: "h4", Platform: platform, DeviceEnrolledAt: &recentlyEnrolled}
			rows := newRows("h4")
			resolver := func(hostUUID string) (string, error) { return "", nil }

			send, toDelete, err := resolveUserChannelDeliveries(ctx, logger, []*fleet.AppleHostReconcileInfo{host}, []string{"h4"}, toSlice(rows), resolver)
			require.NoError(t, err)
			require.Empty(t, send)
			require.Empty(t, toDelete)
			require.Contains(t, rows["h4"].Detail, "isn't available on iOS, iPadOS, and tvOS")
			require.Equal(t, fleet.MDMDeliveryFailed, *rows["h4"].Status)
		}
	})

	t.Run("no user channel -> user-scoped removes are returned for deletion, not left pending", func(t *testing.T) {
		host := &fleet.AppleHostReconcileInfo{UUID: "h5", Platform: "ios", DeviceEnrolledAt: &recentlyEnrolled}
		removeRow := &fleet.MDMAppleHostDeclaration{
			HostUUID:        "h5",
			DeclarationUUID: "d-remove",
			Scope:           fleet.PayloadScopeUser,
			OperationType:   fleet.MDMOperationTypeRemove,
			Status:          new(fleet.MDMDeliveryPending),
		}
		resolver := func(hostUUID string) (string, error) { return "", nil }

		send, toDelete, err := resolveUserChannelDeliveries(ctx, logger, []*fleet.AppleHostReconcileInfo{host}, []string{"h5"},
			[]*fleet.MDMAppleHostDeclaration{removeRow}, resolver)
		require.NoError(t, err)
		require.Empty(t, send)
		require.Equal(t, []*fleet.MDMAppleHostDeclaration{removeRow}, toDelete)
	})
}

func TestReconcileAppleDeclarationsBatchedDrainLoop(t *testing.T) {
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	savedBatch, savedCap, savedBudget := reconcileAppleDeclarationsBatchSize, reconcileAppleDeclarationsDeliveryCap, reconcileAppleDeclarationsScanBudget
	t.Cleanup(func() {
		reconcileAppleDeclarationsBatchSize = savedBatch
		reconcileAppleDeclarationsDeliveryCap = savedCap
		reconcileAppleDeclarationsScanBudget = savedBudget
	})

	reconcileAppleDeclarationsBatchSize = 2
	reconcileAppleDeclarationsDeliveryCap = 2000
	reconcileAppleDeclarationsScanBudget = savedBudget

	allHosts := appleHostsNamed("h01", "h02", "h03", "h04", "h05")

	ds := new(mock.Store)
	ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
		return &fleet.AppConfig{MDM: fleet.MDM{EnabledAndConfigured: true}}, nil
	}
	ds.GetMDMAppleDeclarationReconcileCursorFunc = func(ctx context.Context) (string, error) {
		return "", nil
	}
	ds.SetMDMAppleDeclarationReconcileCursorFunc = func(ctx context.Context, cursor string) error {
		return nil
	}
	ds.BulkUpsertMDMAppleHostDeclarationsFunc = func(ctx context.Context, payload []*fleet.MDMAppleHostDeclaration) error {
		return nil
	}
	ds.BulkDeleteMDMAppleHostDeclarationsFunc = func(ctx context.Context, payload []*fleet.MDMAppleHostDeclaration) error {
		return nil
	}

	var windows int
	ds.GetAppleDeclarationReconcileSnapshotFunc = func(ctx context.Context, afterHostUUID string, batchSize int) ([]*fleet.AppleHostReconcileInfo, []*fleet.AppleDeclarationForReconcile, map[uint]map[uint]struct{}, map[string][]*fleet.MDMAppleHostDeclaration, bool, error) {
		windows++
		var page []*fleet.AppleHostReconcileInfo
		for _, h := range allHosts {
			if h.UUID > afterHostUUID {
				page = append(page, h)
			}
			if len(page) == batchSize {
				break
			}
		}
		return page, nil, nil, nil, len(page) == batchSize, nil
	}

	var resyncCalls int
	ds.MDMAppleHostDeclarationsGetAndClearResyncFunc = func(ctx context.Context) ([]string, []string, error) {
		resyncCalls++
		return nil, nil, nil
	}

	require.NoError(t, ReconcileAppleDeclarationsBatched(ctx, ds, nil, logger))

	// h01+h02, h03+h04 (both full), then h05 (short) => 3 windows in a single tick.
	require.Equal(t, 3, windows, "the drain loop must sweep the fleet within one tick")
	// The claim is fleet-wide and destructive: called per window, the first would clear the flags for the whole fleet and
	// every later window would re-query for nothing.
	require.Equal(t, 1, resyncCalls, "resync flags must be claimed exactly once per tick, outside the drain loop")
}

func TestReconcileAppleDeclarationsBatchedSendErrors(t *testing.T) {
	const deviceErr, userErr = "(device channel)", "(user channel)"
	cases := []struct {
		name         string
		rejectedPush map[string]bool
		notStored    string
		wantSent     []string
		wantErrs     []string
	}{
		{
			name:         "push to another host rejected",
			rejectedPush: map[string]bool{"h2": true},
			wantSent:     []string{"h1", "h2", "h1:user"},
			wantErrs:     []string{deviceErr},
		},
		{
			name:      "device channel command not stored",
			notStored: "h1",
			wantSent:  []string{"h1:user"},
			wantErrs:  []string{deviceErr},
		},
		{
			name:         "pushes rejected on both channels",
			rejectedPush: map[string]bool{"h2": true, "h1:user": true},
			wantSent:     []string{"h1", "h2", "h1:user"},
			wantErrs:     []string{deviceErr, userErr},
		},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			hosts := appleHostsNamed("h1", "h2")
			hosts[0].HasUserChannel = true
			hosts[1].DeviceEnrolledAt = new(time.Now())
			decls := []*fleet.AppleDeclarationForReconcile{
				{DeclarationUUID: "d1", Token: []byte("t1"), Scope: fleet.PayloadScopeSystem, IncludeMode: fleet.AppleProfileIncludeNone},
				{DeclarationUUID: "d2", Token: []byte("t2"), Scope: fleet.PayloadScopeUser, IncludeMode: fleet.AppleProfileIncludeNone},
			}

			ds := new(mock.Store)
			ds.AppConfigFunc = func(ctx context.Context) (*fleet.AppConfig, error) {
				return &fleet.AppConfig{MDM: fleet.MDM{EnabledAndConfigured: true}}, nil
			}
			ds.GetMDMAppleDeclarationReconcileCursorFunc = func(ctx context.Context) (string, error) { return "", nil }
			ds.GetAppleDeclarationReconcileSnapshotFunc = func(ctx context.Context, afterHostUUID string, batchSize int) ([]*fleet.AppleHostReconcileInfo, []*fleet.AppleDeclarationForReconcile, map[uint]map[uint]struct{}, map[string][]*fleet.MDMAppleHostDeclaration, bool, error) {
				return hosts, decls, nil, nil, false, nil
			}
			ds.GetNanoMDMUserEnrollmentFunc = func(ctx context.Context, id string) (*fleet.NanoEnrollment, error) {
				if id == "h1" {
					return &fleet.NanoEnrollment{ID: "h1:user"}, nil
				}
				return nil, nil
			}
			ds.BulkUpsertMDMAppleHostDeclarationsFunc = func(ctx context.Context, payload []*fleet.MDMAppleHostDeclaration) error { return nil }
			ds.BulkDeleteMDMAppleHostDeclarationsFunc = func(ctx context.Context, payload []*fleet.MDMAppleHostDeclaration) error { return nil }
			ds.MDMAppleHostDeclarationsGetAndClearResyncFunc = func(ctx context.Context) ([]string, []string, error) { return nil, nil, nil }

			var sent []string
			storage := &mdmmock.MDMAppleStore{}
			storage.EnqueueCommandFunc = func(ctx context.Context, ids []string, cmd *mdm.CommandWithSubtype) (map[string]error, error) {
				if slices.Contains(ids, tt.notStored) {
					return nil, errors.New("not stored")
				}
				sent = append(sent, ids...)
				return nil, nil
			}
			commander := apple_mdm.NewMDMAppleCommander(storage, &mockAPNSPusher{failUUIDs: tt.rejectedPush})

			err := ReconcileAppleDeclarationsBatched(t.Context(), ds, commander, slog.New(slog.DiscardHandler))
			require.ElementsMatch(t, tt.wantSent, sent)
			for _, want := range tt.wantErrs {
				require.ErrorContains(t, err, want)
			}
		})
	}
}
