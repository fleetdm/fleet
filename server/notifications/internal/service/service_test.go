package service

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/fleetdm/fleet/v4/server/notifications/api"
	"github.com/fleetdm/fleet/v4/server/notifications/internal/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type notificationReadDatastore struct {
	mockDatastore
	get  func(context.Context, string) (*api.EndUserNotification, error)
	list func(context.Context, uint, string) ([]*api.EndUserNotification, error)
}

func (m *notificationReadDatastore) GetEndUserNotificationByUUID(ctx context.Context, notificationUUID string) (*api.EndUserNotification, error) {
	return m.get(ctx, notificationUUID)
}

func (m *notificationReadDatastore) ListHostEndUserNotifications(ctx context.Context, hostID uint, kind string) ([]*api.EndUserNotification, error) {
	return m.list(ctx, hostID, kind)
}

func TestGetNotification(t *testing.T) {
	ctx := t.Context()
	notification := &api.EndUserNotification{UUID: "target", HostID: 12, Kind: "patch_deadline"}
	for _, missing := range []bool{false, true} {
		t.Run(map[bool]string{false: "found", true: "not found"}[missing], func(t *testing.T) {
			ds := &notificationReadDatastore{get: func(gotCtx context.Context, notificationUUID string) (*api.EndUserNotification, error) {
				assert.Equal(t, ctx, gotCtx)
				assert.Equal(t, notification.UUID, notificationUUID)
				if missing {
					return nil, &types.NotFoundError{Identifier: notificationUUID}
				}
				return notification, nil
			}}
			got, err := NewService(ds, &mockScriptQueue{}, slog.New(slog.DiscardHandler)).GetNotification(ctx, notification.UUID)
			if missing {
				var notFound *types.NotFoundError
				require.ErrorAs(t, err, &notFound)
				assert.True(t, notFound.IsNotFound())
				assert.Nil(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, notification, got)
		})
	}
}

func TestListHostNotifications(t *testing.T) {
	ctx := t.Context()
	want := []*api.EndUserNotification{{UUID: "first"}, {UUID: "second"}}
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "found", true: "datastore error"}[fail], func(t *testing.T) {
			listErr := errors.New("list failed")
			ds := &notificationReadDatastore{list: func(gotCtx context.Context, hostID uint, kind string) ([]*api.EndUserNotification, error) {
				assert.Equal(t, ctx, gotCtx)
				assert.EqualValues(t, 12, hostID)
				assert.Equal(t, api.EndUserNotificationKindPatchDeadlineEarly, kind)
				if fail {
					return nil, listErr
				}
				return want, nil
			}}
			got, err := NewService(ds, &mockScriptQueue{}, slog.New(slog.DiscardHandler)).ListHostNotifications(ctx, 12, api.EndUserNotificationKindPatchDeadlineEarly)
			if fail {
				require.ErrorIs(t, err, listErr)
				assert.Nil(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, want, got)
		})
	}
}

type notificationViewKind struct {
	api.NotificationKind
	kind       string
	actionView *api.NotificationView
}

func (k *notificationViewKind) Name() string { return k.kind }

func (k *notificationViewKind) Render(context.Context, *api.EndUserNotification) (*api.NotificationView, error) {
	return &api.NotificationView{Title: "rendered"}, nil
}

func (k *notificationViewKind) OnDelay(context.Context, *api.EndUserNotification) (*api.NotificationView, error) {
	return k.actionView, nil
}

func (k *notificationViewKind) OnAction(context.Context, *api.EndUserNotification, string) (*api.NotificationView, error) {
	return k.actionView, nil
}

func TestNotificationViewType(t *testing.T) {
	for _, kind := range []string{api.EndUserNotificationKindPatch, "patch_deadline", api.EndUserNotificationKindPatchDeadlineEarly} {
		t.Run(kind, func(t *testing.T) {
			notification := &api.EndUserNotification{UUID: "notice", HostID: 12, Kind: kind}
			ds := &notificationReadDatastore{get: func(context.Context, string) (*api.EndUserNotification, error) {
				return notification, nil
			}}
			svc := NewService(ds, &mockScriptQueue{}, slog.New(slog.DiscardHandler))
			registered := &notificationViewKind{kind: kind}
			svc.RegisterKind(registered)

			view, err := svc.RenderNotificationForHost(t.Context(), notification.HostID, notification.UUID)
			require.NoError(t, err)
			require.NotNil(t, view)
			assert.Equal(t, kind, view.Type)

			for _, action := range []string{api.EndUserNotificationActionDelay, "update_now"} {
				for _, returnsView := range []bool{false, true} {
					t.Run(action+map[bool]string{false: "/render", true: "/action view"}[returnsView], func(t *testing.T) {
						registered.actionView = nil
						if returnsView {
							registered.actionView = &api.NotificationView{Title: "action", Type: "overridden"}
						}
						view, err := svc.ApplyAction(t.Context(), notification.HostID, notification.UUID, api.EndUserNotificationAction{Action: new(action)})
						require.NoError(t, err)
						require.NotNil(t, view)
						assert.Equal(t, kind, view.Type)
						if returnsView {
							assert.Same(t, registered.actionView, view)
						}
					})
				}
			}
		})
	}
}
