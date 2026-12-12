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
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"flowfeed/internal/domain"
)

const recommendationTTL = 5 * time.Minute

type recommendationCursor struct {
	Version  int    `json:"v"`
	Snapshot string `json:"s"`
	Position int    `json:"p"`
}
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

func (e *Engine) Recommendations(ctx context.Context, viewer int64, raw string, limit int) (domain.Page, error) {
	n, err := pageLimit(limit)
	if err != nil || viewer < 0 {
		return domain.Page{}, domain.ErrInvalid
	}
	var cursor recommendationCursor
	var snap recommendationSnapshot
	if raw == "" {
		repo, ok := e.repo.(domain.DiscoveryRepository)
		if !ok {
			return domain.Page{}, domain.ErrInvalid
		}
		candidates, err := repo.RecommendationCandidates(ctx, viewer, e.cfg.Now().UnixMilli(), 1000)
		if err != nil {
			return domain.Page{}, err
		}
		var key [16]byte
		if _, err = rand.Read(key[:]); err != nil {
			return domain.Page{}, err
		}
		snap = recommendationSnapshot{ID: base64.RawURLEncoding.EncodeToString(key[:]), Viewer: viewer, IDs: diversify(candidates), ExpiresAt: e.cfg.Now().Add(recommendationTTL).UnixMilli()}
		encoded, err := json.Marshal(snap)
		if err != nil {
			return domain.Page{}, err
		}
		_ = e.local.Set(ctx, "recommend:snapshot:"+snap.ID, encoded, recommendationTTL)
		if e.cache != nil {
			_ = e.cache.Set(ctx, "recommend:snapshot:"+snap.ID, encoded, recommendationTTL)
		}
	} else {
		if decodeOpaque(raw, &cursor) != nil || cursor.Version != 1 || len(cursor.Snapshot) != 22 || cursor.Position < 0 || cursor.Position > 1000 {
			return domain.Page{}, domain.ErrInvalid
		}
		key := "recommend:snapshot:" + cursor.Snapshot
		var encoded []byte
		if e.cache != nil {
			if values, err := e.cache.GetMany(ctx, []string{key}); err == nil {
				encoded = values[key]
			}
		}
		if encoded == nil {
			values, err := e.local.GetMany(ctx, []string{key})
			if err != nil {
				return domain.Page{}, err
			}
			encoded = values[key]
		}
		if encoded == nil || json.Unmarshal(encoded, &snap) != nil || snap.ID != cursor.Snapshot {
			return domain.Page{}, domain.ErrExpired
		}
	}
	if snap.Viewer != viewer {
		return domain.Page{}, domain.ErrForbidden
	}
	if e.cfg.Now().UnixMilli() >= snap.ExpiresAt {
		return domain.Page{}, domain.ErrExpired
	}
	if cursor.Position > len(snap.IDs) {
		return domain.Page{}, domain.ErrInvalid
	}
	page := emptyPage()
	positions := []int{}
	position := cursor.Position
	for position < len(snap.IDs) && len(page.Items) <= n {
		end := min(len(snap.IDs), position+n+1)
		refs := make([]domain.Video, 0, end-position)
		indexes := map[int64]int{}
		for i := position; i < end; i++ {
			id := snap.IDs[i]
			refs = append(refs, domain.Video{ID: id})
			indexes[id] = i + 1
		}
		cards, err := e.assemble(ctx, viewer, refs, nil)
		if err != nil {
			return page, err
		}
		for _, card := range cards {
			page.Items = append(page.Items, card)
			positions = append(positions, indexes[card.Video.ID])
			if len(page.Items) > n {
				break
			}
		}
		position = end
	}
	if len(page.Items) > n {
		page.Items = page.Items[:n]
		page.HasMore = true
		b, _ := json.Marshal(recommendationCursor{1, snap.ID, positions[n-1]})
		page.NextCursor = base64.RawURLEncoding.EncodeToString(b)
	}
	return page, nil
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
	scan := domain.Cursor{Time: wire.Time, ID: wire.ID}
	tuples := []domain.Cursor{}
	for attempt := 0; attempt < 6; attempt++ {
		rows, err := repo.SearchVideos(ctx, query, scan, n+1)
		if err != nil {
			return page, err
		}
		if len(rows) == 0 {
			break
		}
		byID := map[int64]domain.Cursor{}
		for _, v := range rows {
			byID[v.ID] = domain.Cursor{Time: v.PublishedAt, ID: v.ID}
		}
		cards, err := e.assemble(ctx, viewer, rows, nil)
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
