// Package api provides the public API for the notifications bounded context.
package api

import (
	"context"
	"encoding/json"
	"time"
)

// Service is everything the notifications bounded context can do, and what
// bootstrap returns. Some methods are also grouped into their own interfaces
// below, for callers that should only see those.
type Service interface {
	RecordOutcomeService
	NotificationLookupService
	NotificationReadService
	DelayNotificationService
	ActOnNotificationService
	SetNotificationStatusService
	SetNotificationPayloadService
	CreateNotificationService
	FailNotificationsForHostService

	// ExpireAndQueueNotifications gives up on notifications that are out of
	// time, then queues a script for each one that is due.
	ExpireAndQueueNotifications(ctx context.Context) error

	// CleanupNotifications deletes notifications whose expiry passed more than
	// retention ago.
	CleanupNotifications(ctx context.Context, retention time.Duration) error

	RenderNotificationForHost(ctx context.Context, hostID uint, notificationUUID string) (*NotificationView, error)

	// ApplyAction carries out what an end user chose to do with one of the
	// notifications on their host.
	ApplyAction(ctx context.Context, hostID uint, notificationUUID string, action EndUserNotificationAction) (*NotificationView, error)

	// RegisterKind adds a kind of end user notification. Call it before the
	// server starts serving requests, since the registry isn't synchronized.
	RegisterKind(kind NotificationKind)
}

// RecordOutcomeService records how a queued script attempt ended. An execution
// that doesn't belong to a notification is a no-op rather than an error, since
// most script results have nothing to do with notifications.
type RecordOutcomeService interface {
	RecordOutcome(ctx context.Context, executionID string, exitCode int64, output string) error
}

// NotificationLookupService resolves which notification a queued script
// execution belongs to, so callers can build its URL without reading the
// notifications table themselves.
type NotificationLookupService interface {
	NotificationUUIDForExecution(ctx context.Context, executionID string) (string, error)
}

// NotificationReadService reads notifications directly, for kinds whose
// notifications refer to another notification.
type NotificationReadService interface {
	GetNotification(ctx context.Context, notificationUUID string) (*EndUserNotification, error)
	// ListHostNotifications returns the host's notifications of this kind in any status, oldest first.
	ListHostNotifications(ctx context.Context, hostID uint, kind string) ([]*EndUserNotification, error)
}

type CreateNotificationService interface {
	CreateNotification(ctx context.Context, notification *EndUserNotification) (*EndUserNotification, error)
	// NotificationAwaitingDisplay returns the notification of this kind that the
	// host's end user has not seen yet, or nil. A kind that batches adds to that
	// notification rather than queueing a second one.
	NotificationAwaitingDisplay(ctx context.Context, hostID uint, kind string) (*EndUserNotification, error)
	// RescheduleNotificationsAwaitingDispatch moves the first attempt of the host's
	// notifications of this kind that were never dispatched.
	RescheduleNotificationsAwaitingDispatch(ctx context.Context, hostID uint, kind string, nextAttemptAt, expiresAt time.Time) error
}

// DelayNotificationService puts a notification back in the queue for a later
// attempt. Kinds live outside this context and don't own the table, so their
// OnDelay calls this instead of a datastore method. A non-nil payload replaces
// the content, so a reminder stays the same notification rather than becoming
// a second one; nil keeps what's there.
type DelayNotificationService interface {
	DelayNotification(ctx context.Context, notificationUUID string, nextAttemptAt time.Time, payload json.RawMessage) error
}

// ActOnNotificationService marks a notification as acted on, which is terminal.
// It reports whether this call is the call that marked the notification, so a
// kind can make a repeated action a no-op, including two arriving at once.
type ActOnNotificationService interface {
	ActOnNotification(ctx context.Context, notificationUUID string) (bool, error)
}

// SetNotificationPayloadService replaces the content of a dispatched notification, so a kind can record what its host displayed.
type SetNotificationPayloadService interface {
	SetNotificationPayload(ctx context.Context, notificationUUID string, payload json.RawMessage) error
}

// SetNotificationStatusService sets the status for a notification if its status is in whereStatusIn, optionally changing last_reason.
type SetNotificationStatusService interface {
	SetNotificationStatus(ctx context.Context, notificationUUID string, status string, reason *string, whereStatusIn []string) error
}

// FailNotificationsForHostService sets a host's pending and dispatched
// notifications to failed.
type FailNotificationsForHostService interface {
	FailNotificationsForHost(ctx context.Context, hostID uint, reason string) error
}
