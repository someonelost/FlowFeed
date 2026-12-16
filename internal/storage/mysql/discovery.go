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
	// Keep the snapshot cap. Give related and trending candidates a bounded
	// opportunity to enter even when newer uploads would crowd them out.
	query := `WITH affinity AS (
	 SELECT liked.author_id,COUNT(*) affinity FROM
	  (SELECT video_id FROM reactions WHERE user_id=? AND active=TRUE ORDER BY updated_at DESC, video_id DESC LIMIT 200) r
	  JOIN videos liked ON liked.id=r.video_id AND liked.status='published' GROUP BY liked.author_id
	), pool AS (
	  (SELECT id,0 AS priority FROM videos WHERE status='published' ORDER BY published_at DESC,id DESC LIMIT 1000)
	  UNION ALL
	  (SELECT v.id,1 FROM follows f JOIN videos v ON v.author_id=f.author_id
	   WHERE f.follower_id=? AND f.active=TRUE AND v.status='published' ORDER BY v.published_at DESC,v.id DESC LIMIT 100)
	  UNION ALL
	  (SELECT v.id,1 FROM affinity a JOIN videos v ON v.author_id=a.author_id
	   WHERE v.status='published' ORDER BY a.affinity DESC,v.published_at DESC,v.id DESC LIMIT 50)
	  UNION ALL
	  (SELECT video_id,1 FROM heat_buckets WHERE minute_ms>=? AND minute_ms<?
	   GROUP BY video_id HAVING SUM(score)>0 ORDER BY SUM(score) DESC,video_id DESC LIMIT 100)
	)
	SELECT v.id,v.author_id,v.published_at,COALESCE(c.likes,0),COALESCE(c.favorites,0),COALESCE(c.comments,0),COALESCE(c.views,0),
	 EXISTS(SELECT 1 FROM follows f WHERE f.follower_id=? AND f.author_id=v.author_id AND f.active=TRUE),COALESCE(a.affinity,0)
	 FROM (SELECT id,MAX(priority) priority FROM pool GROUP BY id) chosen
	 JOIN videos v ON v.id=chosen.id AND v.status='published'
	 LEFT JOIN video_counts c ON c.video_id=v.id
	 LEFT JOIN affinity a ON a.author_id=v.author_id
	 WHERE (?=0 OR NOT EXISTS(SELECT 1 FROM behavior_events seen WHERE seen.actor_id=? AND seen.video_id=v.id AND seen.kind='impression' AND seen.occurred_at>=?))
	 ORDER BY chosen.priority DESC,v.published_at DESC,v.id DESC LIMIT ?`
	end := (now/60000 + 1) * 60000
	rows, err := s.db.QueryContext(ctx, query, viewer, viewer, end-60*60000, end, viewer, viewer, viewer, now-24*60*60*1000, limit)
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
		if err := rows.Scan(&v.ID, &v.AuthorID, &v.PublishedAt, &likes, &favorites, &comments, &views, &followed, &affinity); err != nil {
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
