package mysql

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"

	"flowfeed/internal/domain"
)

var _ domain.PublishingRepository = (*Store)(nil)

func (s *Store) CreateVideoOnce(ctx context.Context, v domain.Video, requestID string) (domain.Video, error) {
	if v.AuthorID <= 0 || !validRequestID(requestID) {
		return domain.Video{}, domain.ErrInvalid
	}
	v.Status = "published"
	if v.CreatedAt == 0 {
		v.CreatedAt = domain.NowMS()
	}
	if v.PublishedAt == 0 {
		v.PublishedAt = v.CreatedAt
	}
	payload, err := json.Marshal(struct{ Title, Description, MediaPath, CoverPath string }{v.Title, v.Description, v.MediaPath, v.CoverPath})
	if err != nil {
		return domain.Video{}, err
	}
	digest := sha256.Sum256(payload)
	hash := hex.EncodeToString(digest[:])
	err = s.transact(ctx, func(tx *sql.Tx) error {
		if err := lockMediaBudget(ctx, tx); err != nil {
			return err
		}
		// The unique row serializes concurrent retries before any video is made.
		if _, err := tx.ExecContext(ctx, `INSERT INTO publish_requests (user_id,request_id,payload_hash,created_at) VALUES (?,?,?,?) ON DUPLICATE KEY UPDATE request_id=request_id`, v.AuthorID, requestID, hash, v.CreatedAt); err != nil {
			return err
		}
		var previous string
		var video sql.NullInt64
		if err := tx.QueryRowContext(ctx, `SELECT payload_hash,video_id FROM publish_requests WHERE user_id=? AND request_id=? FOR UPDATE`, v.AuthorID, requestID).Scan(&previous, &video); err != nil {
			return err
		}
		if previous != hash {
			return domain.ErrConflict
		}
		if video.Valid {
			prior, err := scanVideo(tx.QueryRowContext(ctx, "SELECT "+videoFields+" FROM videos v WHERE v.id=? AND v.author_id=?", video.Int64, v.AuthorID))
			v = prior
			return err
		}
		if err := s.insertPublishedVideo(ctx, tx, &v); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE publish_requests SET video_id=? WHERE user_id=? AND request_id=?`, v.ID, v.AuthorID, requestID)
		return err
	})
	if err != nil {
		return domain.Video{}, err
	}
	return v, nil
}
