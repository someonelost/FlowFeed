package mysql

import (
	"context"

	"flowfeed/internal/domain"
)

var _ domain.NotificationRepository = (*Store)(nil)

func (s *Store) NotificationEntries(ctx context.Context, user, before int64, limit int) ([]domain.NotificationEntry, error) {
	if user <= 0 || before < 0 || limit < 1 || limit > 51 {
		return nil, domain.ErrInvalid
	}
	query := `SELECT n.id,n.user_id,n.actor_id,n.video_id,n.kind,n.is_read,n.created_at,
	 COALESCE(u.username,''),COALESCE(u.display_name,'')
	 FROM notifications n LEFT JOIN users u ON u.id=n.actor_id WHERE n.user_id=?`
	args := []any{user}
	if before > 0 {
		query += ` AND n.id<?`
		args = append(args, before)
	}
	query += ` ORDER BY n.id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]domain.NotificationEntry, 0, limit)
	for rows.Next() {
		var entry domain.NotificationEntry
		if err := rows.Scan(&entry.ID, &entry.UserID, &entry.ActorID, &entry.VideoID, &entry.Kind, &entry.Read, &entry.CreatedAt, &entry.Actor.Username, &entry.Actor.DisplayName); err != nil {
			return nil, err
		}
		entry.Actor.ID = entry.ActorID
		items = append(items, entry)
	}
	return items, rows.Err()
}

func (s *Store) NotificationSummary(ctx context.Context, user int64) (domain.NotificationSummary, error) {
	if user <= 0 {
		return domain.NotificationSummary{}, domain.ErrInvalid
	}
	var summary domain.NotificationSummary
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(is_read=FALSE),0),COALESCE(MAX(id),0) FROM notifications WHERE user_id=?`, user).Scan(&summary.UnreadCount, &summary.ThroughID)
	return summary, err
}

func (s *Store) ReadNotificationsThrough(ctx context.Context, user, through int64) error {
	if user <= 0 || through <= 0 {
		return domain.ErrInvalid
	}
	// The explicit fence cannot consume notifications inserted after the inbox
	// snapshot the person chose to acknowledge.
	return s.markNotificationRead(ctx, user, `UPDATE notifications SET is_read=TRUE WHERE user_id=? AND id<=? AND is_read=FALSE`, user, through)
}
