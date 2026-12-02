package mysql

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"time"

	"flowfeed/internal/domain"
)

var _ domain.SocialRepository = (*Store)(nil)

// Redis wakeups are advisory. The committed event sequence remains the source
// for reconnect/backfill when a process or pubsub connection is unavailable.
func (s *Store) SetRealtimeNotifier(notify func(context.Context, int64)) { s.realtimeNotifier = notify }

func (s *Store) wakeRealtime(ctx context.Context, users ...int64) {
	if s.realtimeNotifier == nil {
		return
	}
	for _, user := range users {
		if user > 0 {
			wake, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
			s.realtimeNotifier(wake, user)
			cancel()
		}
	}
}

func lockRealtimeUsers(ctx context.Context, tx *sql.Tx, users ...int64) error {
	users = slices.Clone(users)
	slices.Sort(users)
	var previous int64
	for _, user := range users {
		if user <= 0 {
			return domain.ErrInvalid
		}
		if user == previous {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO realtime_heads (user_id,last_id) VALUES (?,0) ON DUPLICATE KEY UPDATE last_id=last_id`, user); err != nil {
			return err
		}
		previous = user
	}
	return nil
}

func appendRealtime(ctx context.Context, tx *sql.Tx, user int64, kind, source string, at int64) error {
	if err := lockRealtimeUsers(ctx, tx, user); err != nil {
		return err
	}
	return appendRealtimeLocked(ctx, tx, user, kind, source, at)
}

// Callers lock participants before allocating any message/notification ID, not
// merely before this event ID. That also makes before_id and read fences safe.
func appendRealtimeLocked(ctx context.Context, tx *sql.Tx, user int64, kind, source string, at int64) error {
	var previous int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM realtime_events WHERE user_id=? AND kind=? AND source_id=?`, user, kind, source).Scan(&previous)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE realtime_heads SET last_id=last_id+1 WHERE user_id=?`, user); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO realtime_events (user_id,id,kind,source_id,created_at) SELECT user_id,last_id,?,?,? FROM realtime_heads WHERE user_id=?`, kind, source, at, user)
	return err
}

func appendMessageRealtime(ctx context.Context, tx *sql.Tx, a, b int64, source string, at int64) error {
	if a > b {
		a, b = b, a
	}
	if err := appendRealtimeLocked(ctx, tx, a, "message", source, at); err != nil {
		return err
	}
	return appendRealtimeLocked(ctx, tx, b, "message", source, at)
}

func realtimeReadSource() (string, error) {
	var key [16]byte
	if _, err := rand.Read(key[:]); err != nil {
		return "", err
	}
	return "read:" + hex.EncodeToString(key[:]), nil
}

func (s *Store) markNotificationRead(ctx context.Context, user int64, query string, args ...any) error {
	changed := false
	err := s.transact(ctx, func(tx *sql.Tx) error {
		if err := lockRealtimeUsers(ctx, tx, user); err != nil {
			return err
		}
		r, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
		source, err := realtimeReadSource()
		if err != nil {
			return err
		}
		changed = true
		return appendRealtimeLocked(ctx, tx, user, "notification", source, domain.NowMS())
	})
	if err == nil && changed {
		s.wakeRealtime(ctx, user)
	}
	return err
}

const messageFields = "id,sender_id,recipient_id,body,created_at,is_read"

func scanMessage(row scanner) (domain.DirectMessage, error) {
	var m domain.DirectMessage
	err := row.Scan(&m.ID, &m.SenderID, &m.RecipientID, &m.Body, &m.CreatedAt, &m.Read)
	return m, mapError(err)
}

func (s *Store) SendDirectMessage(ctx context.Context, actor, peer int64, body, requestID string, at int64) (domain.DirectMessage, error) {
	if actor <= 0 || peer <= 0 || actor == peer || body == "" || len(body) > 8000 || !validRequestID(requestID) || at <= 0 {
		return domain.DirectMessage{}, domain.ErrInvalid
	}
	var result domain.DirectMessage
	changed := false
	err := s.transact(ctx, func(tx *sql.Tx) error {
		prior, err := scanMessage(tx.QueryRowContext(ctx, "SELECT "+messageFields+" FROM direct_messages WHERE sender_id=? AND request_id=? FOR UPDATE", actor, requestID))
		if err == nil {
			if prior.RecipientID != peer || prior.Body != body {
				return domain.ErrConflict
			}
			result = prior
			return nil
		}
		if !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		if err = lockUsers(ctx, tx, actor, peer); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `SELECT follower_id FROM follows WHERE active=TRUE AND ((follower_id=? AND author_id=?) OR (follower_id=? AND author_id=?)) ORDER BY follower_id FOR SHARE`, actor, peer, peer, actor)
		if err != nil {
			return err
		}
		count := 0
		for rows.Next() {
			count++
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		if count != 2 {
			return domain.ErrForbidden
		}
		if err = lockRealtimeUsers(ctx, tx, actor, peer); err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO direct_messages (sender_id,recipient_id,request_id,body,created_at) VALUES (?,?,?,?,?) ON DUPLICATE KEY UPDATE request_id=request_id`, actor, peer, requestID, body, at); err != nil {
			return err
		}
		result, err = scanMessage(tx.QueryRowContext(ctx, "SELECT "+messageFields+" FROM direct_messages WHERE sender_id=? AND request_id=? FOR UPDATE", actor, requestID))
		if err != nil {
			return err
		}
		if result.RecipientID != peer || result.Body != body {
			return domain.ErrConflict
		}
		source := "message:" + strconv.FormatInt(result.ID, 10)
		changed = true
		return appendMessageRealtime(ctx, tx, actor, peer, source, at)
	})
	if err == nil && changed {
		s.wakeRealtime(ctx, actor, peer)
	}
	return result, err
}

func (s *Store) DirectMessages(ctx context.Context, actor, peer, before int64, limit int) ([]domain.DirectMessage, error) {
	if actor <= 0 || peer <= 0 || actor == peer || before < 0 || limit < 1 || limit > 51 {
		return nil, domain.ErrInvalid
	}
	query := `SELECT ` + messageFields + ` FROM direct_messages WHERE ((sender_id=? AND recipient_id=?) OR (sender_id=? AND recipient_id=?))`
	args := []any{actor, peer, peer, actor}
	if before > 0 {
		query += ` AND id<?`
		args = append(args, before)
	}
	query += ` ORDER BY id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []domain.DirectMessage{}
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, m)
	}
	return result, rows.Err()
}

func (s *Store) UnreadMessages(ctx context.Context, actor int64) (int64, error) {
	if actor <= 0 {
		return 0, domain.ErrInvalid
	}
	var count int64
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM direct_messages WHERE recipient_id=? AND is_read=FALSE`, actor).Scan(&count)
	return count, err
}

func (s *Store) Conversations(ctx context.Context, actor, before int64, limit int) ([]domain.Conversation, error) {
	if actor <= 0 || before < 0 || limit < 1 || limit > 51 {
		return nil, domain.ErrInvalid
	}
	query := `SELECT m.id,m.sender_id,m.recipient_id,m.body,m.created_at,m.is_read,u.id,u.username,u.display_name,u.bio,u.role,u.created_at,COALESCE(unread.unread_count,0)
	 FROM (SELECT CASE WHEN sender_id=? THEN recipient_id ELSE sender_id END peer_id,MAX(id) last_id FROM direct_messages WHERE sender_id=? OR recipient_id=? GROUP BY peer_id) c
	 JOIN direct_messages m ON m.id=c.last_id JOIN users u ON u.id=c.peer_id
	 LEFT JOIN (SELECT sender_id,COUNT(*) unread_count FROM direct_messages WHERE recipient_id=? AND is_read=FALSE GROUP BY sender_id) unread ON unread.sender_id=u.id`
	args := []any{actor, actor, actor, actor}
	if before > 0 {
		query += ` WHERE m.id<?`
		args = append(args, before)
	}
	query += ` ORDER BY m.id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []domain.Conversation{}
	for rows.Next() {
		var c domain.Conversation
		m := &c.LastMessage
		u := &c.Peer
		if err := rows.Scan(&m.ID, &m.SenderID, &m.RecipientID, &m.Body, &m.CreatedAt, &m.Read, &u.ID, &u.Username, &u.DisplayName, &u.Bio, &u.Role, &u.CreatedAt, &c.UnreadCount); err != nil {
			return nil, err
		}
		result = append(result, c)
	}
	return result, rows.Err()
}

func (s *Store) ReadDirectMessages(ctx context.Context, actor, peer, through, at int64) error {
	if actor <= 0 || peer <= 0 || actor == peer || through <= 0 {
		return domain.ErrInvalid
	}
	changed := false
	err := s.transact(ctx, func(tx *sql.Tx) error {
		if err := lockRealtimeUsers(ctx, tx, actor, peer); err != nil {
			return err
		}
		r, err := tx.ExecContext(ctx, `UPDATE direct_messages SET is_read=TRUE WHERE recipient_id=? AND sender_id=? AND id<=? AND is_read=FALSE`, actor, peer, through)
		if err != nil {
			return err
		}
		n, err := r.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
		source, err := realtimeReadSource()
		if err != nil {
			return err
		}
		changed = true
		return appendMessageRealtime(ctx, tx, actor, peer, source, at)
	})
	if err == nil && changed {
		s.wakeRealtime(ctx, actor, peer)
	}
	return err
}

func (s *Store) RealtimeHead(ctx context.Context, actor int64) (int64, error) {
	if actor <= 0 {
		return 0, domain.ErrInvalid
	}
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT last_id FROM realtime_heads WHERE user_id=?`, actor).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}
func (s *Store) RealtimeEvents(ctx context.Context, actor, after int64, limit int) ([]domain.RealtimeEvent, error) {
	if actor <= 0 || after < 0 || limit < 1 || limit > 200 {
		return nil, domain.ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,kind,created_at FROM realtime_events WHERE user_id=? AND id>? ORDER BY id LIMIT ?`, actor, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []domain.RealtimeEvent{}
	for rows.Next() {
		var e domain.RealtimeEvent
		if err := rows.Scan(&e.ID, &e.Kind, &e.CreatedAt); err != nil {
			return nil, err
		}
		result = append(result, e)
	}
	return result, rows.Err()
}
