package feed

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"

	"flowfeed/internal/domain"
)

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
