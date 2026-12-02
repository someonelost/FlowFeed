package domain

import "context"

// NotificationActor deliberately contains only fields needed by the inbox.
type NotificationActor struct {
	ID          int64  `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
}

type NotificationEntry struct {
	Notification
	Actor NotificationActor `json:"actor"`
}

type NotificationSummary struct {
	UnreadCount int64 `json:"unread_count"`
	ThroughID   int64 `json:"through_id"`
}

// NotificationRepository extends the base repository without breaking callers
// that need only the original notification API. All operations are owner scoped.
type NotificationRepository interface {
	NotificationEntries(context.Context, int64, int64, int) ([]NotificationEntry, error)
	NotificationSummary(context.Context, int64) (NotificationSummary, error)
	ReadNotificationsThrough(context.Context, int64, int64) error
}
