package feed

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"strata/internal/domain"
)

const recommendationTTL = 5 * time.Minute

type recommendationSnapshot struct {
	ID        string  `json:"id"`
	Viewer    int64   `json:"viewer"`
	IDs       []int64 `json:"ids"`
	ExpiresAt int64   `json:"expires_at"`
}

// diversify preserves score preference while avoiding adjacent copies from one
// author whenever another candidate exists. It never duplicates a video.
func diversify(items []domain.RecommendationCandidate) []int64 {
	ranked := make([]*domain.RecommendationCandidate, len(items))
	for i := range items {
		ranked[i] = &items[i]
	}
	slices.SortFunc(ranked, func(a, b *domain.RecommendationCandidate) int {
		if a.Score == b.Score {
			return cmp.Compare(b.Video.ID, a.Video.ID)
		}
		return cmp.Compare(b.Score, a.Score)
	})
	result := make([]int64, 0, len(items))
	seen := make(map[int64]bool, len(items))
	var lastAuthor int64
	var pending []int64
	for _, item := range ranked {
		id, author := item.Video.ID, item.Video.AuthorID
		if seen[id] {
			continue
		}
		seen[id] = true
		if author == lastAuthor {
			pending = append(pending, id)
			continue
		}
		result = append(result, id)
		// All deferred videos are by lastAuthor and outrank the remaining
		// candidates. After a different author, the oldest is eligible again.
		if len(pending) > 0 {
			result = append(result, pending[0])
			pending = pending[1:]
		} else {
			lastAuthor = author
		}
	}
	return append(result, pending...)
}

func validRecommendationIDs(ids []int64) bool {
	if ids == nil || len(ids) > 1000 {
		return false
	}
	seen := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if id <= 0 || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

func (e *pageRead) recommendationSnapshot(ctx context.Context, id string) (recommendationSnapshot, error) {
	key := "recommend:snapshot:" + id
	decode := func(data []byte) (recommendationSnapshot, bool) {
		var snap recommendationSnapshot
		ok := json.Unmarshal(data, &snap) == nil && snap.ID == id && snap.ExpiresAt > e.cfg.Now().UnixMilli() &&
			len(snap.IDs) > 1 && validRecommendationIDs(snap.IDs)
		return snap, ok
	}
	if snap, ok := decode(e.cached(ctx, key)[key]); ok {
		return snap, nil
	}
	local, err := e.local.GetMany(ctx, []string{key})
	if err != nil {
		return recommendationSnapshot{}, err
	}
	if snap, ok := decode(local[key]); ok {
		return snap, nil
	}
	return recommendationSnapshot{}, domain.ErrExpired
}

func (e *pageRead) recommendationIDs(ctx context.Context, viewer int64) ([]int64, error) {
	repo, ok := e.repo.(domain.DiscoveryRepository)
	if !ok {
		return nil, domain.ErrInvalid
	}
	rank := func() ([]int64, error) {
		candidates, err := repo.RecommendationCandidates(ctx, viewer, e.cfg.Now().UnixMilli(), 1000)
		if err != nil {
			return nil, err
		}
		return diversify(candidates), nil
	}
	if viewer != 0 {
		started := time.Now()
		ids, err := rank()
		e.observeSource("recommendation", started, err)
		return ids, err
	}
	// Only guests share ranking IDs. assemble still checks live visibility on every request.
	valid := func(data []byte) bool {
		var ids []int64
		return json.Unmarshal(data, &ids) == nil && validRecommendationIDs(ids)
	}
	raw, err := e.loadTTL(ctx, "recommend:guest:v1", valid, min(5*time.Second, e.cfg.HeadIndexTTL), func() ([]byte, error) {
		ids, err := rank()
		if err != nil {
			return nil, err
		}
		return json.Marshal(ids)
	})
	if err != nil {
		return nil, err
	}
	var ids []int64
	if json.Unmarshal(raw, &ids) != nil || len(ids) > 1000 {
		return rank()
	}
	return ids, nil
}

func (e *Engine) Recommendations(ctx context.Context, viewer int64, raw string, limit int) (domain.Page, error) {
	n, err := pageLimit(limit)
	if err != nil || viewer < 0 {
		return domain.Page{}, domain.ErrInvalid
	}
	read := e.read()
	var cursor rankCursor
	var snap recommendationSnapshot
	if raw == "" {
		ids, err := read.recommendationIDs(ctx, viewer)
		if err != nil {
			return domain.Page{}, err
		}
		snap = recommendationSnapshot{Viewer: viewer, IDs: ids, ExpiresAt: e.cfg.Now().Add(recommendationTTL).UnixMilli()}
		// A one-page result cannot issue a continuation cursor.
		if len(ids) > n {
			var key [16]byte
			if _, err = rand.Read(key[:]); err != nil {
				return domain.Page{}, err
			}
			snap.ID = base64.RawURLEncoding.EncodeToString(key[:])
			encoded, err := json.Marshal(snap)
			if err != nil {
				return domain.Page{}, err
			}
			if err := e.local.Set(ctx, "recommend:snapshot:"+snap.ID, encoded, recommendationTTL); err != nil {
				return domain.Page{}, err
			}
			if read.cacheAvailable() {
				if err := read.store(ctx, "recommend:snapshot:"+snap.ID, encoded, recommendationTTL); err != nil && ctx.Err() == nil {
					slog.Warn("recommendation snapshot local only")
				}
			}
		}
	} else {
		if decodeOpaque(raw, &cursor) != nil || cursor.Version != 1 || len(cursor.Snapshot) != 22 || cursor.Position <= 0 || cursor.Position >= 1000 {
			return domain.Page{}, domain.ErrInvalid
		}
		snap, err = read.recommendationSnapshot(ctx, cursor.Snapshot)
		if err != nil {
			return domain.Page{}, err
		}
	}
	if snap.Viewer != viewer {
		return domain.Page{}, domain.ErrForbidden
	}
	if e.cfg.Now().UnixMilli() >= snap.ExpiresAt {
		return domain.Page{}, domain.ErrExpired
	}
	return read.rankedPage(ctx, viewer, snap.ID, cursor.Position, n, len(snap.IDs), func(i int) int64 { return snap.IDs[i] })
}

type searchCursor struct {
	Version int    `json:"v"`
	Query   string `json:"q"`
	Time    int64  `json:"t"`
	ID      int64  `json:"i"`
}

func (e *Engine) Search(ctx context.Context, viewer int64, query, raw string, limit int) (domain.Page, error) {
	query = strings.TrimSpace(query)
	if viewer < 0 || query == "" || !utf8.ValidString(query) || utf8.RuneCountInString(query) > 80 {
		return domain.Page{}, fmt.Errorf("%w: search query", domain.ErrInvalid)
	}
	for _, r := range query {
		if unicode.IsControl(r) {
			return domain.Page{}, domain.ErrInvalid
		}
	}
	n, err := pageLimit(limit)
	if err != nil {
		return domain.Page{}, err
	}
	digest := sha256.Sum256([]byte(query))
	identity := hex.EncodeToString(digest[:])
	var wire searchCursor
	if raw != "" && (decodeOpaque(raw, &wire) != nil || wire.Version != 1 || wire.Query != identity || wire.Time <= 0 || wire.ID <= 0) {
		return domain.Page{}, domain.ErrInvalid
	}
	repo, ok := e.repo.(domain.DiscoveryRepository)
	if !ok {
		return domain.Page{}, domain.ErrInvalid
	}
	page := emptyPage()
	read := e.read()
	scan := domain.Cursor{Time: wire.Time, ID: wire.ID}
	tuples := []domain.Cursor{}
	for attempt := 0; attempt < 6; attempt++ {
		started := time.Now()
		rows, boundary, err := repo.SearchVideos(ctx, query, scan, n+1)
		e.observeSource("search", started, err)
		if err != nil {
			return page, err
		}
		if len(rows) == 0 {
			scan, page.HasMore = boundary, boundary.ID > 0
			break
		}
		byID := map[int64]domain.Cursor{}
		for _, v := range rows {
			byID[v.ID] = domain.Cursor{Time: v.PublishedAt, ID: v.ID}
		}
		cards, err := read.assemble(ctx, viewer, rows)
		if err != nil {
			return page, err
		}
		for _, card := range cards {
			page.Items = append(page.Items, card)
			tuples = append(tuples, byID[card.Video.ID])
			if len(page.Items) > n {
				break
			}
		}
		last := rows[len(rows)-1]
		scan = domain.Cursor{Time: last.PublishedAt, ID: last.ID}
		if len(page.Items) > n {
			page.Items = page.Items[:n]
			scan = tuples[n-1]
			page.HasMore = true
			break
		}
		if len(rows) < n+1 {
			scan, page.HasMore = boundary, boundary.ID > 0
			break
		}
		if attempt == 5 {
			page.HasMore = true
		}
	}
	if page.HasMore {
		b, _ := json.Marshal(searchCursor{1, identity, scan.Time, scan.ID})
		page.NextCursor = base64.RawURLEncoding.EncodeToString(b)
	}
	return page, nil
}
