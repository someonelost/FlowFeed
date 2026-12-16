package feed

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"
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
		c.FanoutThreshold = domain.DefaultFanoutThreshold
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

// Reader is the storage contract for assembling timeline pages.
type Reader interface {
	Users(context.Context, []int64) (map[int64]domain.User, error)
	Videos(context.Context, []int64) ([]domain.Video, error)
	ListVideos(context.Context, domain.VideoQuery) ([]domain.Video, error)
	Reactions(context.Context, int64, []int64) (map[int64]domain.Reaction, error)
	Counts(context.Context, []int64) (map[int64]domain.Counts, error)
	FollowingPage(context.Context, int64, domain.Cursor, int) ([]domain.Video, error)
	HotScores(context.Context, int64, int64, int) ([]domain.Score, error)
}

type Engine struct {
	repo    Reader
	cache   Cache
	local   *MemoryCache
	cfg     Config
	flights flights
	jitter  func() float64
}

// RoutingRepository persists authors promoted to pull mode. Sticky classification
// prevents losing old non-fanned posts after an author's follower count drops.
type RoutingRepository interface {
	PullAuthorIDs(context.Context, []int64, int64) ([]int64, error)
	MarkPullAuthor(context.Context, int64) error
}

func New(repo Reader, cache Cache, cfg Config) *Engine {
	cfg = defaults(cfg)
	local := NewMemoryCache()
	local.now = cfg.Now
	return &Engine{repo: repo, cache: cache, local: local, cfg: cfg, jitter: rand.Float64}
}

func (e *Engine) Discover(ctx context.Context, viewer int64, raw string, limit int) (domain.Page, error) {
	return e.timeline(ctx, "discover", viewer, raw, limit, domain.VideoQuery{})
}
func (e *Engine) Author(ctx context.Context, viewer, author int64, raw string, limit int) (domain.Page, error) {
	if author <= 0 {
		return domain.Page{}, domain.ErrInvalid
	}
	return e.timeline(ctx, "author", viewer, raw, limit, domain.VideoQuery{AuthorID: author})
}
func (e *Engine) Favorites(ctx context.Context, viewer int64, raw string, limit int) (domain.Page, error) {
	if viewer <= 0 {
		return domain.Page{}, domain.ErrUnauthorized
	}
	return e.timeline(ctx, "favorites", viewer, raw, limit, domain.VideoQuery{ViewerID: viewer, Favorites: true})
}

// A database-backed timeline can apply the viewer relationship inside both
// branches and return a bounded page without exporting the whole social graph.
func (e *Engine) Following(ctx context.Context, viewer int64, raw string, limit int) (domain.Page, error) {
	if viewer <= 0 {
		return domain.Page{}, domain.ErrUnauthorized
	}
	return e.timeline(ctx, "following", viewer, raw, limit, domain.VideoQuery{ViewerID: viewer})
}

func emptyPage() domain.Page { return domain.Page{Items: []domain.Card{}} }

// timeline advances its scan tuple even over stale/deleted IDs. A bounded scan
// can return an underfilled page with a continuation instead of blocking a request.
func (e *Engine) timeline(ctx context.Context, kind string, viewer int64, raw string, limit int, q domain.VideoQuery) (domain.Page, error) {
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
	read := e.read()
	page := emptyPage()
	scan := cursor
	for attempt := 0; attempt < 10; attempt++ {
		q.Before = scan
		q.Limit = n + 1
		candidates, err := read.candidates(ctx, kind, q)
		if err != nil {
			return page, err
		}
		if len(candidates) == 0 {
			return page, nil
		}
		cards, err := read.assemble(ctx, viewer, candidates)
		if err != nil {
			return page, err
		}
		for _, card := range cards {
			if (kind == "author" && q.AuthorID != card.Video.AuthorID) || (kind == "following" && !card.Reaction.Following) || !before(card.Video, scan) || (kind == "favorites" && !card.Reaction.Favorited) {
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

func (e *pageRead) candidates(ctx context.Context, kind string, q domain.VideoQuery) ([]domain.Video, error) {
	if kind == "following" {
		started := time.Now()
		rows, err := e.repo.FollowingPage(ctx, q.ViewerID, q.Before, q.Limit)
		e.observeSource("index", started, err)
		return rows, err
	}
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
	ttl := e.cfg.HeadIndexTTL
	if q.Before != (domain.Cursor{}) {
		ttl = e.cfg.PageIndexTTL
	}
	valid := func(data []byte) bool {
		var refs []indexRef
		if json.Unmarshal(data, &refs) != nil || refs == nil || len(refs) > q.Limit {
			return false
		}
		seen := make(map[int64]bool, len(refs))
		cursor := q.Before
		for _, ref := range refs {
			if ref.ID <= 0 || seen[ref.ID] || ref.AuthorID <= 0 || ref.PublishedAt <= 0 || (q.AuthorID != 0 && ref.AuthorID != q.AuthorID) ||
				!before(domain.Video{ID: ref.ID, PublishedAt: ref.PublishedAt}, cursor) {
				return false
			}
			seen[ref.ID] = true
			cursor = domain.Cursor{Time: ref.PublishedAt, ID: ref.ID}
		}
		return true
	}
	raw, err := e.loadTTL(ctx, key, valid, ttl, func() ([]byte, error) {
		rows, err := e.repo.ListVideos(ctx, q)
		if err != nil {
			return nil, err
		}
		byID := map[int64]domain.Video{}
		for _, v := range rows {
			if !before(v, q.Before) {
				continue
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

func (e *pageRead) loadTTL(ctx context.Context, key string, valid func([]byte) bool, ttl time.Duration, fn func() ([]byte, error)) ([]byte, error) {
	if e.cacheAvailable() {
		if got := e.cached(ctx, key); got[key] != nil && (valid == nil || valid(got[key])) {
			return got[key], nil
		}
	}
	return e.flights.Do(ctx, key, func() ([]byte, error) {
		// A cache lookup can have started before another leader completed its
		// fill. Recheck after becoming leader so that late stale misses do not
		// trigger a second database load as soon as the first flight disappears.
		if e.cacheAvailable() {
			if got := e.cached(ctx, key); got[key] != nil && (valid == nil || valid(got[key])) {
				return got[key], nil
			}
		}
		started := time.Now()
		b, err := fn()
		e.observeSource(observedCategory(key), started, err)
		if err == nil && e.cacheAvailable() {
			_ = e.store(ctx, key, b, e.cacheTTL(ttl))
		}
		return b, err
	})
}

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
