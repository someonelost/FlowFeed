package feed

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"sort"
	"strconv"
	"time"

	"strata/internal/domain"
)

func (e *pageRead) assemble(ctx context.Context, viewer int64, refs []domain.Video) ([]domain.Card, error) {
	ids := make([]int64, 0, len(refs))
	for _, v := range refs {
		ids = append(ids, v.ID)
	}
	if len(ids) == 0 {
		return []domain.Card{}, nil
	}
	// Always batch-check live content state in the authoritative store. A cached
	// card is only metadata and cannot authorize visibility of a deleted video.
	started := time.Now()
	live, err := e.repo.Videos(ctx, ids)
	e.observeSource("content", started, err)
	if err != nil {
		return nil, err
	}
	byID := map[int64]domain.Video{}
	for _, v := range live {
		if v.Status == "published" {
			byID[v.ID] = v
		}
	}
	if len(byID) == 0 {
		return []domain.Card{}, nil
	}
	// Visibility remains request-local and authoritative. Only shared metadata
	// and counters are coalesced; a viewer's reactions never enter this flight.
	shared, err := e.sharedCards(ctx, byID)
	if err != nil {
		return nil, err
	}
	reactions := map[int64]domain.Reaction{}
	if viewer > 0 {
		started := time.Now()
		reactions, err = e.repo.Reactions(ctx, viewer, ids)
		e.observeSource("reactions", started, err)
		if err != nil {
			return nil, err
		}
	}
	out := make([]domain.Card, 0, len(byID))
	for _, ref := range refs {
		v, visible := byID[ref.ID]
		c, found := shared[ref.ID]
		if !visible || !found {
			continue
		}
		c.Video = v
		c.Reaction = reactions[v.ID]
		out = append(out, c)
	}
	return out, nil
}

func (e *pageRead) sharedCards(ctx context.Context, byID map[int64]domain.Video) (map[int64]domain.Card, error) {
	ids := make([]int64, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	encoded, _ := json.Marshal(ids)
	sum := sha256.Sum256(encoded)
	// The batch key keeps author/count reads batched while collapsing requests
	// for the same hot page. Cache checks occur inside the flight, so a late
	// miss observes fills completed by an earlier leader.
	// The result is read-only. assemble copies each card before attaching
	// request-local video visibility and viewer reactions.
	return e.cardLoads.Do(ctx, string(sum[:]), func() (map[int64]domain.Card, error) {
		return e.fillSharedCards(ctx, byID)
	})
}

func (e *pageRead) fillSharedCards(ctx context.Context, byID map[int64]domain.Video) (map[int64]domain.Card, error) {
	keys := make([]string, 0, len(byID)*2)
	for id := range byID {
		keys = append(keys, cardKey(id), countKey(id))
	}
	cached := e.cached(ctx, keys...)
	metadata := map[int64]domain.User{}
	missingAuthors := []int64{}
	missingCounts := []int64{}
	counts := map[int64]domain.Counts{}
	for id, v := range byID {
		var c cachedAuthor
		if b := cached[cardKey(id)]; len(b) > 0 && json.Unmarshal(b, &c) == nil && c.Author.ID == v.AuthorID {
			metadata[id] = c.Author
		} else {
			missingAuthors = append(missingAuthors, v.AuthorID)
		}
		var count domain.Counts
		if b := cached[countKey(id)]; len(b) > 0 && json.Unmarshal(b, &count) == nil {
			counts[id] = count
		} else {
			missingCounts = append(missingCounts, id)
		}
	}
	users := map[int64]domain.User{}
	if len(missingAuthors) > 0 {
		var err error
		started := time.Now()
		users, err = e.repo.Users(ctx, unique(missingAuthors))
		e.observeSource("author", started, err)
		if err != nil {
			return nil, err
		}
	}
	var writes []cacheWrite
	if len(missingCounts) > 0 {
		started := time.Now()
		fresh, err := e.repo.Counts(ctx, missingCounts)
		e.observeSource("count", started, err)
		if err != nil {
			return nil, err
		}
		for _, id := range missingCounts {
			counts[id] = fresh[id]
			if e.cacheAvailable() {
				b, _ := json.Marshal(fresh[id])
				writes = append(writes, cacheWrite{countKey(id), b, e.cacheTTL(e.cfg.CountTTL)})
			}
		}
	}
	out := make(map[int64]domain.Card, len(byID))
	for _, v := range byID {
		author, ok := metadata[v.ID]
		if !ok {
			var found bool
			author, found = users[v.AuthorID]
			if !found {
				continue
			}
			author.PasswordHash = ""
			if e.cacheAvailable() {
				b, _ := json.Marshal(cachedAuthor{Author: author})
				writes = append(writes, cacheWrite{cardKey(v.ID), b, e.cacheTTL(e.cfg.CardTTL)})
			}
		}
		out[v.ID] = domain.Card{Author: author, Counts: displayCounts(counts[v.ID])}
	}
	if len(writes) > 0 {
		_ = e.tryCache(ctx, func(child context.Context) error {
			return writeCacheBatch(child, e.cache, writes)
		})
	}
	return out, nil
}
func displayCounts(c domain.Counts) domain.Counts {
	if c.Likes < 0 {
		c.Likes = 0
	}
	if c.Favorites < 0 {
		c.Favorites = 0
	}
	if c.Comments < 0 {
		c.Comments = 0
	}
	if c.Views < 0 {
		c.Views = 0
	}
	return c
}
func unique(ids []int64) []int64 {
	m := map[int64]bool{}
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if !m[id] {
			m[id] = true
			out = append(out, id)
		}
	}
	return out
}

type cachedAuthor struct {
	Author domain.User `json:"author"`
}

func cardKey(id int64) string  { return "card:v2:" + strconv.FormatInt(id, 10) }
func countKey(id int64) string { return "count:" + strconv.FormatInt(id, 10) }
func (e *Engine) Invalidate(ctx context.Context, videoID int64) error {
	if e.cache == nil {
		return nil
	}
	child, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	return e.cache.Delete(child, cardKey(videoID), countKey(videoID))
}

// InvalidateCounts leaves infrequently changing author metadata intact.
func (e *Engine) InvalidateCounts(ctx context.Context, videoID int64) error {
	if e.cache == nil {
		return nil
	}
	child, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	return e.cache.Delete(child, countKey(videoID))
}
