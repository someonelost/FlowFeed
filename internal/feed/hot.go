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

const hotMaximum = 1000

type hotCursor struct {
	Version  int    `json:"v"`
	Snapshot string `json:"s"`
	Position int    `json:"p"`
}
type hotSnapshot struct {
	ID          string         `json:"id"`
	Scores      []domain.Score `json:"scores"`
	ExpiresAt   int64          `json:"expires_at"`
	ActiveUntil int64          `json:"active_until"`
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
	key := "hot:active:v3:" + strconv.FormatInt(minute, 10)
	// Reuse a bounded result; only a missing/unready Redis projection triggers
	// a durable window snapshot, rather than duplicating SQL and Redis ranking.
	raw, err := e.localHotResult(ctx, key, func() ([]byte, error) {
		scores, err := e.hotScores(ctx, minute)
		if err != nil {
			return nil, err
		}
		var idBytes [16]byte
		if _, err := rand.Read(idBytes[:]); err != nil {
			return nil, err
		}
		now := e.cfg.Now()
		snap := hotSnapshot{ID: base64.RawURLEncoding.EncodeToString(idBytes[:]), Scores: scores, ExpiresAt: now.Add(e.cfg.HotSnapshotTTL).UnixMilli(), ActiveUntil: now.Add(e.cfg.HotResultTTL).UnixMilli()}
		b, err := json.Marshal(snap)
		if err != nil {
			return nil, err
		}
		_ = e.local.Set(ctx, "hot:snapshot:"+snap.ID, b, e.cfg.HotSnapshotTTL)
		if e.cache != nil {
			_ = e.cache.Set(ctx, "hot:snapshot:"+snap.ID, b, e.cfg.HotSnapshotTTL)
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
		raw, err := e.loadTTL(ctx, key, true, e.cfg.HotResultTTL, fn)
		if err == nil {
			var snap hotSnapshot
			if json.Unmarshal(raw, &snap) != nil {
				return nil, domain.ErrExpired
			}
			remaining := time.Duration(min(snap.ActiveUntil, snap.ExpiresAt)-e.cfg.Now().UnixMilli()) * time.Millisecond
			if remaining <= 0 {
				// A slow/shared read must not hand a fresh request an expired cursor.
				if e.cache != nil {
					_ = e.cache.Delete(ctx, key)
				}
				raw, err = fn()
				if err != nil {
					return nil, err
				}
				if json.Unmarshal(raw, &snap) != nil {
					return nil, domain.ErrExpired
				}
				remaining = time.Duration(min(snap.ActiveUntil, snap.ExpiresAt)-e.cfg.Now().UnixMilli()) * time.Millisecond
			}
			_ = e.local.Set(ctx, key, raw, min(e.cfg.HotResultTTL, remaining))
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
