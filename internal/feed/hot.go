package feed

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"flowfeed/internal/domain"
)

const hotSnapshotTTL = time.Minute
const hotMaximum = 1000

type hotCursor struct {
	Version  int    `json:"v"`
	Snapshot string `json:"s"`
	Position int    `json:"p"`
}
type hotSnapshot struct {
	ID        string         `json:"id"`
	Scores    []domain.Score `json:"scores"`
	ExpiresAt int64          `json:"expires_at"`
}

func (e *Engine) Hot(ctx context.Context, viewer int64, raw string, limit int) (domain.Page, error) {
	n, err := pageLimit(limit)
	if err != nil {
		return domain.Page{}, err
	}
	var cursor hotCursor
	var snap hotSnapshot
	if raw == "" {
		snap, err = e.newHotSnapshot(ctx)
	} else {
		if err = decodeOpaque(raw, &cursor); err != nil || cursor.Version != 1 || len(cursor.Snapshot) != 22 || cursor.Position < 0 || cursor.Position > hotMaximum {
			return domain.Page{}, fmt.Errorf("%w: malformed hot cursor", domain.ErrInvalid)
		}
		snap, err = e.hotSnapshot(ctx, cursor.Snapshot)
	}
	if err != nil {
		return domain.Page{}, err
	}
	if e.cfg.Now().UnixMilli() >= snap.ExpiresAt {
		return domain.Page{}, domain.ErrExpired
	}
	if cursor.Position > len(snap.Scores) {
		return domain.Page{}, domain.ErrInvalid
	}
	page := emptyPage()
	position := cursor.Position
	positions := []int{}
	for position < len(snap.Scores) && len(page.Items) <= n {
		end := position + n + 1
		if end > len(snap.Scores) {
			end = len(snap.Scores)
		}
		refs := make([]domain.Video, 0, end-position)
		index := map[int64]int{}
		for i := position; i < end; i++ {
			id := snap.Scores[i].VideoID
			refs = append(refs, domain.Video{ID: id})
			index[id] = i
		}
		cards, err := e.assemble(ctx, viewer, refs, nil)
		if err != nil {
			return page, err
		}
		for _, card := range cards {
			page.Items = append(page.Items, card)
			positions = append(positions, index[card.Video.ID]+1)
			if len(page.Items) > n {
				break
			}
		}
		position = end
	}
	if len(page.Items) > n {
		page.Items = page.Items[:n]
		page.HasMore = true
		b, _ := json.Marshal(hotCursor{1, snap.ID, positions[n-1]})
		page.NextCursor = base64.RawURLEncoding.EncodeToString(b)
	}
	return page, nil
}

func (e *Engine) newHotSnapshot(ctx context.Context) (hotSnapshot, error) {
	minute := e.cfg.Now().UnixMilli() / 60000
	key := "hot:active:" + strconv.FormatInt(minute, 10)
	// Global shared result is reused for 15s, while each cursor's immutable
	// snapshot lives for 60s. Exact SQL aggregation repairs cache loss; a Redis
	// ZUNION candidate is used when it agrees with that durable checkpoint.
	// Retain the shared active result locally as well: when Redis is down, hot
	// traffic must not turn every request into a full SQL window aggregation.
	raw, err := e.localHotResult(ctx, key, func() ([]byte, error) {
		scores, err := e.repo.HotScores(ctx, (minute-59)*60000, (minute+1)*60000, hotMaximum)
		if err != nil {
			return nil, err
		}
		totals := map[int64]float64{}
		for _, row := range scores {
			totals[row.VideoID] += row.Score
		}
		scores = sortScores(totals)
		if len(scores) > hotMaximum {
			scores = scores[:hotMaximum]
		}
		if e.cache != nil {
			candidate, err := e.cache.Aggregate(ctx, "hot:window:"+strconv.FormatInt(minute, 10), nil, 15*time.Second)
			if err == nil && equalScores(candidate, scores) {
				scores = candidate
			}
		}
		var idBytes [16]byte
		if _, err := rand.Read(idBytes[:]); err != nil {
			return nil, err
		}
		snap := hotSnapshot{ID: base64.RawURLEncoding.EncodeToString(idBytes[:]), Scores: scores, ExpiresAt: e.cfg.Now().Add(hotSnapshotTTL).UnixMilli()}
		b, err := json.Marshal(snap)
		if err != nil {
			return nil, err
		}
		_ = e.local.Set(ctx, "hot:snapshot:"+snap.ID, b, hotSnapshotTTL)
		if e.cache != nil {
			_ = e.cache.Set(ctx, "hot:snapshot:"+snap.ID, b, hotSnapshotTTL)
		}
		return b, nil
	})
	if err != nil {
		return hotSnapshot{}, err
	}
	var snap hotSnapshot
	if err = json.Unmarshal(raw, &snap); err != nil {
		return snap, err
	}
	// An active result can originate on a different API instance. Keep the
	// immutable snapshot in this instance too, so a subsequent Redis outage
	// does not discard a cursor this process has just handed to its caller.
	remaining := time.Duration(snap.ExpiresAt-e.cfg.Now().UnixMilli()) * time.Millisecond
	if remaining > 0 {
		_ = e.local.Set(ctx, "hot:snapshot:"+snap.ID, raw, remaining)
	}
	return snap, nil
}

func (e *Engine) localHotResult(ctx context.Context, key string, fn func() ([]byte, error)) ([]byte, error) {
	if got, err := e.local.GetMany(ctx, []string{key}); err == nil && got[key] != nil {
		return got[key], nil
	}
	return e.flights.Do(ctx, "local:"+key, func() ([]byte, error) {
		if got, err := e.local.GetMany(ctx, []string{key}); err == nil && got[key] != nil {
			return got[key], nil
		}
		raw, err := e.load(ctx, key, true, fn)
		if err == nil {
			_ = e.local.Set(ctx, key, raw, e.cfg.CacheTTL)
		}
		return raw, err
	})
}

func (e *Engine) hotSnapshot(ctx context.Context, id string) (hotSnapshot, error) {
	key := "hot:snapshot:" + id
	var raw []byte
	if e.cache != nil {
		if got, err := e.cache.GetMany(ctx, []string{key}); err == nil {
			raw = got[key]
		}
	}
	if raw == nil {
		got, err := e.local.GetMany(ctx, []string{key})
		if err != nil {
			return hotSnapshot{}, err
		}
		raw = got[key]
	}
	if raw == nil {
		return hotSnapshot{}, domain.ErrExpired
	}
	var snap hotSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return snap, domain.ErrExpired
	}
	return snap, nil
}
func equalScores(a, b []domain.Score) bool {
	if len(a) > hotMaximum {
		a = a[:hotMaximum]
	}
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
