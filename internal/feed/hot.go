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
	read := e.read()
	var cursor rankCursor
	var snap hotSnapshot
	if raw == "" {
		snap, err = read.newHotSnapshot(ctx)
	} else {
		if err = decodeOpaque(raw, &cursor); err != nil || cursor.Version != 1 || len(cursor.Snapshot) != 22 || cursor.Position < 0 || cursor.Position > hotMaximum {
			return domain.Page{}, fmt.Errorf("%w: malformed hot cursor", domain.ErrInvalid)
		}
		snap, err = read.hotSnapshot(ctx, cursor.Snapshot)
	}
	if err != nil {
		return domain.Page{}, err
	}
	if e.cfg.Now().UnixMilli() >= snap.ExpiresAt {
		return domain.Page{}, domain.ErrExpired
	}
	return read.rankedPage(ctx, viewer, snap.ID, cursor.Position, n, len(snap.Scores), func(i int) int64 { return snap.Scores[i].VideoID })
}

func (e *pageRead) newHotSnapshot(ctx context.Context) (hotSnapshot, error) {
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
		if scores == nil {
			scores = []domain.Score{}
		}
		snap := hotSnapshot{ID: base64.RawURLEncoding.EncodeToString(idBytes[:]), Scores: scores, ExpiresAt: now.Add(e.cfg.HotSnapshotTTL).UnixMilli(), ActiveUntil: now.Add(e.cfg.HotResultTTL).UnixMilli()}
		b, err := json.Marshal(snap)
		if err != nil {
			return nil, err
		}
		_ = e.local.Set(ctx, "hot:snapshot:"+snap.ID, b, e.cfg.HotSnapshotTTL)
		_ = e.store(ctx, "hot:snapshot:"+snap.ID, b, e.cfg.HotSnapshotTTL)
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

func (snap hotSnapshot) valid() bool {
	if len(snap.ID) != 22 || snap.Scores == nil || len(snap.Scores) > hotMaximum ||
		snap.ActiveUntil <= 0 || snap.ActiveUntil > snap.ExpiresAt {
		return false
	}
	if _, err := base64.RawURLEncoding.Strict().DecodeString(snap.ID); err != nil {
		return false
	}
	seen := make(map[int64]bool, len(snap.Scores))
	for _, row := range snap.Scores {
		if row.VideoID <= 0 || row.Score <= 0 || seen[row.VideoID] {
			return false
		}
		seen[row.VideoID] = true
	}
	return true
}

func (e *pageRead) localHotResult(ctx context.Context, key string, fn func() ([]byte, error)) ([]byte, error) {
	valid := func(raw []byte) bool {
		var snap hotSnapshot
		return json.Unmarshal(raw, &snap) == nil && snap.ActiveUntil > e.cfg.Now().UnixMilli() && snap.valid()
	}
	if got, err := e.local.GetMany(ctx, []string{key}); err == nil && valid(got[key]) {
		return got[key], nil
	}
	return e.flights.Do(ctx, "local:"+key, func() ([]byte, error) {
		if got, err := e.local.GetMany(ctx, []string{key}); err == nil && valid(got[key]) {
			return got[key], nil
		}
		raw, err := e.loadTTL(ctx, key, valid, e.cfg.HotResultTTL, fn)
		if err == nil {
			var snap hotSnapshot
			if json.Unmarshal(raw, &snap) != nil {
				return nil, domain.ErrExpired
			}
			remaining := time.Duration(min(snap.ActiveUntil, snap.ExpiresAt)-e.cfg.Now().UnixMilli()) * time.Millisecond
			if remaining <= 0 {
				// A slow/shared read must not hand a fresh request an expired cursor.
				_ = e.tryCache(ctx, func(child context.Context) error {
					return e.cache.Delete(child, key)
				})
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

func (e *pageRead) hotSnapshot(ctx context.Context, id string) (hotSnapshot, error) {
	key := "hot:snapshot:" + id
	decode := func(raw []byte) (hotSnapshot, bool) {
		var snap hotSnapshot
		ok := json.Unmarshal(raw, &snap) == nil && snap.ID == id && snap.ExpiresAt > e.cfg.Now().UnixMilli() && snap.valid()
		return snap, ok
	}
	if snap, ok := decode(e.cached(ctx, key)[key]); ok {
		return snap, nil
	}
	got, err := e.local.GetMany(ctx, []string{key})
	if err != nil {
		return hotSnapshot{}, err
	}
	if snap, ok := decode(got[key]); ok {
		return snap, nil
	}
	return hotSnapshot{}, domain.ErrExpired
}
