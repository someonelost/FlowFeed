package mysql

import (
	"context"
	"math"
	"strings"
	"unicode/utf8"

	"flowfeed/internal/domain"
)

var _ domain.DiscoveryRepository = (*Store)(nil)

func (s *Store) RecommendationCandidates(ctx context.Context, viewer, now int64, limit int) ([]domain.RecommendationCandidate, error) {
	if viewer < 0 || now <= 0 || limit < 1 || limit > 1000 {
		return nil, domain.ErrInvalid
	}
	// Retrieval is deliberately bounded to the newest 1,000 published items.
	// Affinity uses at most 200 active reactions; this is an explainable rule
	// baseline, not an ML recommender or a claim about large-corpus recall.
	query := `SELECT ` + videoFields + `,COALESCE(c.likes,0),COALESCE(c.favorites,0),COALESCE(c.comments,0),COALESCE(c.views,0),
	 EXISTS(SELECT 1 FROM follows f WHERE f.follower_id=? AND f.author_id=v.author_id AND f.active=TRUE),COALESCE(a.affinity,0)
	 FROM (SELECT * FROM videos WHERE status='published' ORDER BY published_at DESC,id DESC LIMIT 1000) v
	 LEFT JOIN video_counts c ON c.video_id=v.id
	 LEFT JOIN (SELECT liked.author_id,COUNT(*) affinity FROM
	  (SELECT video_id FROM reactions WHERE user_id=? AND active=TRUE ORDER BY updated_at DESC LIMIT 200) r
	  JOIN videos liked ON liked.id=r.video_id GROUP BY liked.author_id) a ON a.author_id=v.author_id
	 WHERE (?=0 OR NOT EXISTS(SELECT 1 FROM behavior_events seen WHERE seen.actor_id=? AND seen.video_id=v.id AND seen.kind='impression' AND seen.occurred_at>=?))
	 ORDER BY v.published_at DESC,v.id DESC LIMIT ?`
	rows, err := s.db.QueryContext(ctx, query, viewer, viewer, viewer, viewer, now-24*60*60*1000, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []domain.RecommendationCandidate{}
	for rows.Next() {
		var item domain.RecommendationCandidate
		v := &item.Video
		var likes, favorites, comments, views, affinity int64
		var followed bool
		if err := rows.Scan(&v.ID, &v.AuthorID, &v.Title, &v.Description, &v.MediaPath, &v.CoverPath, &v.Status, &v.PublishedAt, &v.CreatedAt, &likes, &favorites, &comments, &views, &followed, &affinity); err != nil {
			return nil, err
		}
		ageHours := float64(max(0, now-v.PublishedAt)) / 3600000
		heat := float64(max(0, likes))*3 + float64(max(0, favorites))*4 + float64(max(0, comments))*5 + float64(max(0, views))*.2
		item.Score = math.Log1p(heat) + 4/(1+ageHours/6) + float64(min(4, affinity))*.75
		if followed {
			item.Score += 2
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

func (s *Store) SearchVideos(ctx context.Context, q string, before domain.Cursor, limit int) ([]domain.Video, error) {
	if q == "" || !utf8.ValidString(q) || utf8.RuneCountInString(q) > 80 || !validPage(before, limit) {
		return nil, domain.ErrInvalid
	}
	// Escape wildcard characters so user input remains a literal substring.
	term := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(q)
	query := "SELECT " + videoFields + ` FROM videos v WHERE v.status='published' AND (v.title LIKE ? ESCAPE '!' OR v.description LIKE ? ESCAPE '!')`
	args := []any{"%" + term + "%", "%" + term + "%"}
	if before.ID > 0 {
		query += ` AND (v.published_at<? OR (v.published_at=? AND v.id<?))`
		args = append(args, before.Time, before.Time, before.ID)
	}
	query += ` ORDER BY v.published_at DESC,v.id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []domain.Video{}
	for rows.Next() {
		v, err := scanVideo(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, v)
	}
	return result, rows.Err()
}
