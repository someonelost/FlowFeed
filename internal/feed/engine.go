package feed

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"sort"
	"strconv"
	"time"

	"flowfeed/internal/domain"
)

type Config struct {
	FanoutThreshold int64
	FanoutBatch     int
	BackfillLimit   int
	CacheTTL        time.Duration
	HeadIndexTTL    time.Duration
	PageIndexTTL    time.Duration
	CardTTL         time.Duration
	CountTTL        time.Duration
	HotResultTTL    time.Duration
	HotSnapshotTTL  time.Duration
	Now             func() time.Time
	// OnSourceRead observes actual source batches, after request coalescing.
	// Callbacks may run concurrently and must not block the read path.
	OnSourceRead func(category string, elapsed time.Duration, err error)
}

func defaults(c Config) Config {
	if c.FanoutThreshold <= 0 {
		c.FanoutThreshold = 10000
	}
	if c.FanoutBatch <= 0 || c.FanoutBatch > 1000 {
		c.FanoutBatch = 200
	}
	if c.BackfillLimit <= 0 || c.BackfillLimit > 200 {
		c.BackfillLimit = 50
	}
	if c.CacheTTL <= 0 || c.CacheTTL > time.Minute {
		c.CacheTTL = 15 * time.Second
	}
	c = cacheDefaults(c)
	if c.Now == nil {
		c.Now = time.Now
	}
	return c
}

type Engine struct {
	repo    domain.Repository
	cache   Cache
	local   *MemoryCache
	cfg     Config
	flights flights
	jitter  func() float64
}

// RoutingRepository persists authors promoted to pull mode. Sticky classification
// prevents losing old non-fanned posts after an author's follower count drops.
// Repositories without routing support use a correct but less efficient pull-all
// repair query; the production MySQL implementation supplies this extension.
type RoutingRepository interface {
	PullAuthorIDs(context.Context, []int64, int64) ([]int64, error)
	MarkPullAuthor(context.Context, int64) error
}

func New(repo domain.Repository, cache Cache, cfg Config) *Engine {
	cfg = defaults(cfg)
	local := NewMemoryCache()
	local.now = cfg.Now
	return &Engine{repo: repo, cache: cache, local: local, cfg: cfg, jitter: rand.Float64}
}

func (e *Engine) Discover(ctx context.Context, viewer int64, raw string, limit int) (domain.Page, error) {
	return e.timeline(ctx, "discover", viewer, raw, limit, domain.VideoQuery{}, nil)
}
func (e *Engine) Author(ctx context.Context, viewer, author int64, raw string, limit int) (domain.Page, error) {
	if author <= 0 {
		return domain.Page{}, domain.ErrInvalid
	}
	return e.timeline(ctx, "author", viewer, raw, limit, domain.VideoQuery{AuthorID: author}, nil)
}
func (e *Engine) Favorites(ctx context.Context, viewer int64, raw string, limit int) (domain.Page, error) {
	if viewer <= 0 {
		return domain.Page{}, domain.ErrUnauthorized
	}
	return e.timeline(ctx, "favorites", viewer, raw, limit, domain.VideoQuery{ViewerID: viewer, Favorites: true}, nil)
}
func (e *Engine) Following(ctx context.Context, viewer int64, raw string, limit int) (domain.Page, error) {
	if viewer <= 0 {
		return domain.Page{}, domain.ErrUnauthorized
	}
	if _, err := DecodeCursor(raw, "following:"+strconv.FormatInt(viewer, 10)); err != nil {
		return domain.Page{}, err
	}
	if _, err := pageLimit(limit); err != nil {
		return domain.Page{}, err
	}
	ids, err := e.repo.FollowingIDs(ctx, viewer)
	if err != nil {
		return domain.Page{}, err
	}
	if len(ids) == 0 {
		return emptyPage(), nil
	}
	allowed := make(map[int64]bool, len(ids))
	authors := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id != viewer && !allowed[id] {
			allowed[id] = true
			authors = append(authors, id)
		}
	}
	if len(authors) == 0 {
		return emptyPage(), nil
	}
	slices.Sort(authors) // Canonical query/flight key; Following also uses this order for membership.
	return e.timeline(ctx, "following", viewer, raw, limit, domain.VideoQuery{ViewerID: viewer, AuthorIDs: authors}, allowed)
}

func emptyPage() domain.Page { return domain.Page{Items: []domain.Card{}} }

// timeline advances its scan tuple even over stale/deleted IDs. A bounded scan
// can return an underfilled page with a continuation instead of blocking a request.
func (e *Engine) timeline(ctx context.Context, kind string, viewer int64, raw string, limit int, q domain.VideoQuery, allowed map[int64]bool) (domain.Page, error) {
	scope := kind
	if q.AuthorID > 0 {
		scope += ":" + strconv.FormatInt(q.AuthorID, 10)
	}
	if q.ViewerID > 0 {
		scope += ":" + strconv.FormatInt(q.ViewerID, 10)
	}
	cursor, err := DecodeCursor(raw, scope)
	if err != nil {
		return domain.Page{}, err
	}
	n, err := pageLimit(limit)
	if err != nil {
		return domain.Page{}, err
	}
	page := emptyPage()
	scan := cursor
	for attempt := 0; attempt < 10; attempt++ {
		q.Before = scan
		q.Limit = n + 1
		candidates, err := e.candidates(ctx, kind, q)
		if err != nil {
			return page, err
		}
		if len(candidates) == 0 {
			return page, nil
		}
		cards, err := e.assemble(ctx, viewer, candidates, allowed)
		if err != nil {
			return page, err
		}
		for _, card := range cards {
			if !before(card.Video, scan) || (kind == "favorites" && !card.Reaction.Favorited) {
				continue
			}
			page.Items = append(page.Items, card)
			if len(page.Items) > n {
				page.Items = page.Items[:n]
				page.HasMore = true
				last := page.Items[n-1].Video
				page.NextCursor = EncodeCursor(domain.Cursor{Time: last.PublishedAt, ID: last.ID}, scope)
				return page, nil
			}
		}
		last := candidates[len(candidates)-1]
		next := domain.Cursor{Time: last.PublishedAt, ID: last.ID}
		if len(candidates) < q.Limit || next == scan {
			return page, nil
		}
		scan = next
		if len(page.Items) == n {
			page.HasMore = true
			last := page.Items[n-1].Video
			page.NextCursor = EncodeCursor(domain.Cursor{Time: last.PublishedAt, ID: last.ID}, scope)
			return page, nil
		}
	}
	page.HasMore = true
	page.NextCursor = EncodeCursor(scan, scope)
	return page, nil
}

type indexRef struct {
	ID          int64 `json:"i"`
	AuthorID    int64 `json:"a"`
	PublishedAt int64 `json:"t"`
}

func (e *Engine) candidates(ctx context.Context, kind string, q domain.VideoQuery) ([]domain.Video, error) {
	if kind == "favorites" {
		started := time.Now()
		rows, err := e.repo.ListVideos(ctx, q)
		e.observeSource("index", started, err)
		return rows, err
	}
	b, _ := json.Marshal(struct {
		Kind  string
		Query domain.VideoQuery
	}{kind, q})
	sum := sha256.Sum256(b)
	key := "index:" + hex.EncodeToString(sum[:])
	// Following/favorite membership can change independently of metadata. Fresh
	// relation queries keep read-your-unfollow and read-your-unfavorite semantics.
	useCache := kind != "following"
	ttl := e.cfg.HeadIndexTTL
	if q.Before != (domain.Cursor{}) {
		ttl = e.cfg.PageIndexTTL
	}
	raw, err := e.loadTTL(ctx, key, useCache, ttl, func() ([]byte, error) {
		var rows []domain.Video
		var err error
		if kind == "following" {
			pull := q.AuthorIDs
			if routing, ok := e.repo.(RoutingRepository); ok {
				pull, err = routing.PullAuthorIDs(ctx, q.AuthorIDs, e.cfg.FanoutThreshold)
				if err != nil {
					return nil, err
				}
			}
			rows = nil
			if len(pull) > 0 {
				pullQuery := q
				pullQuery.AuthorIDs = pull
				rows, err = e.repo.ListVideos(ctx, pullQuery)
				if err != nil {
					return nil, err
				}
			}
			inbox, err := e.repo.Inbox(ctx, q.ViewerID, q.Before, q.Limit)
			if err != nil {
				return nil, err
			}
			// Large/sticky-pull authors are queried directly; normal authors use the
			// durable inbox populated by fanout and follow-history backfill.
			rows = append(rows, inbox...)
		} else {
			rows, err = e.repo.ListVideos(ctx, q)
			if err != nil {
				return nil, err
			}
		}
		byID := map[int64]domain.Video{}
		for _, v := range rows {
			if !before(v, q.Before) {
				continue
			}
			if kind == "following" {
				if _, ok := slices.BinarySearch(q.AuthorIDs, v.AuthorID); !ok {
					continue
				}
			}
			byID[v.ID] = v
		}
		rows = rows[:0]
		for _, v := range byID {
			rows = append(rows, v)
		}
		sort.Slice(rows, func(i, j int) bool { return newer(rows[i], rows[j]) })
		if len(rows) > q.Limit {
			rows = rows[:q.Limit]
		}
		refs := make([]indexRef, 0, len(rows))
		for _, v := range rows {
			refs = append(refs, indexRef{v.ID, v.AuthorID, v.PublishedAt})
		}
		return json.Marshal(refs)
	})
	if err != nil {
		return nil, err
	}
	var refs []indexRef
	if err = json.Unmarshal(raw, &refs); err != nil {
		return nil, fmt.Errorf("decode cached index: %w", err)
	}
	rows := make([]domain.Video, 0, len(refs))
	for _, r := range refs {
		rows = append(rows, domain.Video{ID: r.ID, AuthorID: r.AuthorID, PublishedAt: r.PublishedAt})
	}
	return rows, nil
}

func (e *Engine) load(ctx context.Context, key string, useCache bool, fn func() ([]byte, error)) ([]byte, error) {
	return e.loadTTL(ctx, key, useCache, e.cfg.CacheTTL, fn)
}

func (e *Engine) loadTTL(ctx context.Context, key string, useCache bool, ttl time.Duration, fn func() ([]byte, error)) ([]byte, error) {
	if useCache && e.cache != nil {
		if got, err := e.cache.GetMany(ctx, []string{key}); err == nil && got[key] != nil {
			return got[key], nil
		}
	}
	return e.flights.Do(ctx, key, func() ([]byte, error) {
		// A cache lookup can have started before another leader completed its
		// fill. Recheck after becoming leader so that late stale misses do not
		// trigger a second database load as soon as the first flight disappears.
		if useCache && e.cache != nil {
			if got, err := e.cache.GetMany(ctx, []string{key}); err == nil && got[key] != nil {
				return got[key], nil
			}
		}
		started := time.Now()
		b, err := fn()
		e.observeSource(observedCategory(key), started, err)
		if err == nil && useCache && e.cache != nil {
			_ = e.cache.Set(ctx, key, b, e.cacheTTL(ttl))
		}
		return b, err
	})
}

func (e *Engine) assemble(ctx context.Context, viewer int64, refs []domain.Video, allowed map[int64]bool) ([]domain.Card, error) {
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
		if v.Status == "published" && (allowed == nil || allowed[v.AuthorID]) {
			byID[v.ID] = v
		}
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

func (e *Engine) sharedCards(ctx context.Context, byID map[int64]domain.Video) (map[int64]domain.Card, error) {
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
	raw, err := e.flights.Do(ctx, "hydrate:"+hex.EncodeToString(sum[:]), func() ([]byte, error) {
		cards, err := e.fillSharedCards(ctx, byID)
		if err != nil {
			return nil, err
		}
		return json.Marshal(cards)
	})
	if err != nil {
		return nil, err
	}
	var cards map[int64]domain.Card
	if err = json.Unmarshal(raw, &cards); err != nil {
		return nil, err
	}
	return cards, nil
}

func (e *Engine) fillSharedCards(ctx context.Context, byID map[int64]domain.Video) (map[int64]domain.Card, error) {
	keys := make([]string, 0, len(byID)*2)
	for id := range byID {
		keys = append(keys, cardKey(id), countKey(id))
	}
	cached := map[string][]byte{}
	if e.cache != nil {
		if got, err := e.cache.GetMany(ctx, keys); err == nil {
			cached = got
		}
	}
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
			if e.cache != nil {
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
			if e.cache != nil {
				b, _ := json.Marshal(cachedAuthor{Author: author})
				writes = append(writes, cacheWrite{cardKey(v.ID), b, e.cacheTTL(e.cfg.CardTTL)})
			}
		}
		out[v.ID] = domain.Card{Author: author, Counts: displayCounts(counts[v.ID])}
	}
	if len(writes) > 0 {
		_ = writeCacheBatch(ctx, e.cache, writes)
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
	return e.cache.Delete(ctx, cardKey(videoID), countKey(videoID))
}

// InvalidateCounts leaves infrequently changing author metadata intact.
func (e *Engine) InvalidateCounts(ctx context.Context, videoID int64) error {
	if e.cache == nil {
		return nil
	}
	return e.cache.Delete(ctx, countKey(videoID))
}

func sortScores(totals map[int64]float64) []domain.Score {
	out := make([]domain.Score, 0, len(totals))
	for id, s := range totals {
		if s > 0 {
			out = append(out, domain.Score{VideoID: id, Score: s})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score == out[j].Score {
			return out[i].VideoID > out[j].VideoID
		}
		return out[i].Score > out[j].Score
	})
	return out
}
