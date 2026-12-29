package mock

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/fleetdm/fleet/v4/server/fleet"
	notifications_api "github.com/fleetdm/fleet/v4/server/notifications/api"
	"github.com/google/uuid"
)

type RecordOutcomeFunc func(ctx context.Context, executionID string, exitCode int64, output string) error

type NotificationUUIDForExecutionFunc func(ctx context.Context, executionID string) (string, error)

type GetNotificationFunc func(ctx context.Context, notificationUUID string) (*notifications_api.EndUserNotification, error)

type ListHostNotificationsFunc func(ctx context.Context, hostID uint, kind string) ([]*notifications_api.EndUserNotification, error)

type CreateNotificationFunc func(ctx context.Context, notification *notifications_api.EndUserNotification) (*notifications_api.EndUserNotification, error)

type NotificationAwaitingDisplayFunc func(ctx context.Context, hostID uint, kind string) (*notifications_api.EndUserNotification, error)

type RescheduleNotificationsAwaitingDispatchFunc func(ctx context.Context, hostID uint, kind string, nextAttemptAt, expiresAt time.Time) error

type SetNotificationStatusFunc func(ctx context.Context, notificationUUID string, status string, reason *string, whereStatusIn []string) error

type SetNotificationPayloadFunc func(ctx context.Context, notificationUUID string, payload json.RawMessage) error

type FailNotificationsForHostFunc func(ctx context.Context, hostID uint, reason string) error

var NoopRecordOutcomeFunc RecordOutcomeFunc = func(_ context.Context, _ string, _ int64, _ string) error {
	return nil
}

var NoopCreateNotificationFunc CreateNotificationFunc = func(_ context.Context, notification *notifications_api.EndUserNotification) (*notifications_api.EndUserNotification, error) {
	created := *notification
	if created.UUID == "" {
		created.UUID = uuid.NewString()
	}
	return &created, nil
}

// MockNotificationsService stands in for the notifications bounded context in
// tests that run on mock.Store rather than MySQL.
type MockNotificationsService struct {
	GetNotificationFunc              GetNotificationFunc
	GetNotificationFuncInvoked       bool
	ListHostNotificationsFunc        ListHostNotificationsFunc
	ListHostNotificationsFuncInvoked bool

	RecordOutcomeFunc        RecordOutcomeFunc // defaults to NoopRecordOutcomeFunc if nil
	RecordOutcomeFuncInvoked bool

	NotificationUUIDForExecutionFunc        NotificationUUIDForExecutionFunc
	NotificationUUIDForExecutionFuncInvoked bool

	CreateNotificationFunc        CreateNotificationFunc
	CreateNotificationFuncInvoked bool

	NotificationAwaitingDisplayFunc        NotificationAwaitingDisplayFunc
	NotificationAwaitingDisplayFuncInvoked bool

	RescheduleNotificationsAwaitingDispatchFunc        RescheduleNotificationsAwaitingDispatchFunc
	RescheduleNotificationsAwaitingDispatchFuncInvoked bool

	SetNotificationStatusFunc        SetNotificationStatusFunc
	SetNotificationStatusFuncInvoked bool

	SetNotificationPayloadFunc        SetNotificationPayloadFunc
	SetNotificationPayloadFuncInvoked bool

	FailNotificationsForHostFunc        FailNotificationsForHostFunc
	FailNotificationsForHostFuncInvoked bool

	mu sync.Mutex
}

var _ fleet.NotificationsWriteService = (*MockNotificationsService)(nil)

func (m *MockNotificationsService) RecordOutcome(ctx context.Context, executionID string, exitCode int64, output string) error {
	m.mu.Lock()
	m.RecordOutcomeFuncInvoked = true
	m.mu.Unlock()
	fn := m.RecordOutcomeFunc
	if fn == nil {
		fn = NoopRecordOutcomeFunc
	}
	return fn(ctx, executionID, exitCode, output)
}

func (m *MockNotificationsService) NotificationUUIDForExecution(ctx context.Context, executionID string) (string, error) {
	m.mu.Lock()
	m.NotificationUUIDForExecutionFuncInvoked = true
	m.mu.Unlock()
	if m.NotificationUUIDForExecutionFunc == nil {
		return "", &notFoundError{}
	}
	return m.NotificationUUIDForExecutionFunc(ctx, executionID)
}

func (m *MockNotificationsService) CreateNotification(ctx context.Context, notification *notifications_api.EndUserNotification) (*notifications_api.EndUserNotification, error) {
	m.mu.Lock()
	m.CreateNotificationFuncInvoked = true
	m.mu.Unlock()
	fn := m.CreateNotificationFunc
	if fn == nil {
		fn = NoopCreateNotificationFunc
	}
	return fn(ctx, notification)
}

func (m *MockNotificationsService) NotificationAwaitingDisplay(ctx context.Context, hostID uint, kind string) (*notifications_api.EndUserNotification, error) {
	m.mu.Lock()
	m.NotificationAwaitingDisplayFuncInvoked = true
	m.mu.Unlock()
	if m.NotificationAwaitingDisplayFunc == nil {
		return nil, nil
	}
	return m.NotificationAwaitingDisplayFunc(ctx, hostID, kind)
}

func (m *MockNotificationsService) RescheduleNotificationsAwaitingDispatch(ctx context.Context, hostID uint, kind string, nextAttemptAt, expiresAt time.Time) error {
	m.mu.Lock()
	m.RescheduleNotificationsAwaitingDispatchFuncInvoked = true
	m.mu.Unlock()
	if m.RescheduleNotificationsAwaitingDispatchFunc == nil {
		return nil
	}
	return m.RescheduleNotificationsAwaitingDispatchFunc(ctx, hostID, kind, nextAttemptAt, expiresAt)
}

func (m *MockNotificationsService) SetNotificationStatus(ctx context.Context, notificationUUID string, status string, reason *string, whereStatusIn []string) error {
	m.mu.Lock()
	m.SetNotificationStatusFuncInvoked = true
	m.mu.Unlock()
	if m.SetNotificationStatusFunc == nil {
		return nil
	}
	return m.SetNotificationStatusFunc(ctx, notificationUUID, status, reason, whereStatusIn)
}

func (m *MockNotificationsService) SetNotificationPayload(ctx context.Context, notificationUUID string, payload json.RawMessage) error {
	m.mu.Lock()
	m.SetNotificationPayloadFuncInvoked = true
	m.mu.Unlock()
	if m.SetNotificationPayloadFunc == nil {
		return nil
	}
	return m.SetNotificationPayloadFunc(ctx, notificationUUID, payload)
}

func (m *MockNotificationsService) FailNotificationsForHost(ctx context.Context, hostID uint, reason string) error {
	m.mu.Lock()
	m.FailNotificationsForHostFuncInvoked = true
	m.mu.Unlock()
	if m.FailNotificationsForHostFunc == nil {
		return nil
	}
	return m.FailNotificationsForHostFunc(ctx, hostID, reason)
}

type notFoundError struct{}

func (e *notFoundError) Error() string    { return "notification not found" }
func (e *notFoundError) IsNotFound() bool { return true }

func (m *MockNotificationsService) GetNotification(ctx context.Context, notificationUUID string) (*notifications_api.EndUserNotification, error) {
	m.mu.Lock()
	m.GetNotificationFuncInvoked = true
	m.mu.Unlock()
	if m.GetNotificationFunc == nil {
		return nil, &notFoundError{}
	}
	return m.GetNotificationFunc(ctx, notificationUUID)
}

func (m *MockNotificationsService) ListHostNotifications(ctx context.Context, hostID uint, kind string) ([]*notifications_api.EndUserNotification, error) {
	m.mu.Lock()
	m.ListHostNotificationsFuncInvoked = true
	m.mu.Unlock()
	if m.ListHostNotificationsFunc == nil {
		return nil, nil
	}
	return m.ListHostNotificationsFunc(ctx, hostID, kind)
}
