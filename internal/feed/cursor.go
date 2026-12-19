package feed

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"slices"

	"strata/internal/domain"
)

type rankCursor struct {
	Version  int    `json:"v"`
	Snapshot string `json:"s"`
	Position int    `json:"p"`
}

// Both ranked feeds keep immutable positions. Start with a small lookahead,
// then batch stale entries and resume at the first unreturned live card.
func (e *pageRead) rankedPage(ctx context.Context, viewer int64, snapshot string, start, limit, size int, idAt func(int) int64) (domain.Page, error) {
	if start != 0 && start >= size {
		return domain.Page{}, domain.ErrInvalid
	}
	page := emptyPage()
	batch := limit + 1
	for start < size {
		end := min(start+batch, size)
		refs := make([]domain.Video, 0, end-start)
		for i := start; i < end; i++ {
			refs = append(refs, domain.Video{ID: idAt(i)})
		}
		cards, err := e.assemble(ctx, viewer, refs)
		if err != nil {
			return domain.Page{}, err
		}
		remaining := limit - len(page.Items)
		if len(cards) > remaining {
			page.Items = append(page.Items, cards[:remaining]...)
			next := cards[remaining].Video.ID
			index := slices.IndexFunc(refs, func(ref domain.Video) bool { return ref.ID == next })
			b, _ := json.Marshal(rankCursor{1, snapshot, start + index})
			page.NextCursor = base64.RawURLEncoding.EncodeToString(b)
			page.HasMore = true
			return page, nil
		}
		page.Items = append(page.Items, cards...)
		start = end
		if len(cards)*2 <= len(refs) {
			batch = max(batch, 64)
		}
	}
	return page, nil
}

type cursorWire struct {
	Version int    `json:"v"`
	Time    int64  `json:"t"`
	ID      int64  `json:"i"`
	Scope   string `json:"s"`
}

// Scoped cursor versions from before the rollout must restart at page one:
// an unscoped boundary cannot identify the collection that generated it.
func EncodeCursor(c domain.Cursor, scope string) string {
	b, _ := json.Marshal(cursorWire{2, c.Time, c.ID, scope})
	return base64.RawURLEncoding.EncodeToString(b)
}

func DecodeCursor(raw, scope string) (domain.Cursor, error) {
	if raw == "" {
		return domain.Cursor{}, nil
	}
	var w cursorWire
	if err := decodeOpaque(raw, &w); err != nil || w.Version != 2 || w.Scope != scope || w.Time <= 0 || w.ID <= 0 {
		return domain.Cursor{}, fmt.Errorf("%w: malformed feed cursor", domain.ErrInvalid)
	}
	return domain.Cursor{Time: w.Time, ID: w.ID}, nil
}

func decodeOpaque(raw string, out any) error {
	if len(raw) > 2048 {
		return domain.ErrInvalid
	}
	b, err := base64.RawURLEncoding.Strict().DecodeString(raw)
	if err != nil {
		return domain.ErrInvalid
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(out); err != nil {
		return domain.ErrInvalid
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return domain.ErrInvalid
	}
	return nil
}

func pageLimit(limit int) (int, error) {
	if limit == 0 {
		return 20, nil
	}
	if limit < 1 || limit > 100 {
		return 0, fmt.Errorf("%w: limit must be 1..100", domain.ErrInvalid)
	}
	return limit, nil
}

func before(v domain.Video, c domain.Cursor) bool {
	return c.ID == 0 || v.PublishedAt < c.Time || (v.PublishedAt == c.Time && v.ID < c.ID)
}
func newer(a, b domain.Video) bool {
	return a.PublishedAt > b.PublishedAt || (a.PublishedAt == b.PublishedAt && a.ID > b.ID)
}
