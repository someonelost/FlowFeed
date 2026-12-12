package feed

import (
	"encoding/base64"
	"errors"
	"testing"

	"flowfeed/internal/domain"
)

func TestScopedCursorRejectsOtherCollectionsAndLegacy(t *testing.T) {
	c := domain.Cursor{Time: 100, ID: 5}
	for _, p := range [][2]string{{"author:7", "author:8"}, {"favorites:7", "favorites:8"}, {"discover", "following:7"}, {"comments:42", "comments:43"}, {"author:7", "comments:42"}} {
		if _, err := DecodeCursor(EncodeCursor(c, p[0]), p[1]); !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("accepted scope %s as %s", p[0], p[1])
		}
	}
	old := base64.RawURLEncoding.EncodeToString([]byte(`{"v":1,"t":100,"i":5}`))
	if _, err := DecodeCursor(old, "discover"); !errors.Is(err, domain.ErrInvalid) {
		t.Fatal("unscoped cursor accepted", err)
	}
}

func TestCursorRejectsMalformedAndPreservesTuple(t *testing.T) {
	want := domain.Cursor{Time: 1733011200123, ID: 9007199254740993}
	raw := EncodeCursor(want, "discover")
	got, err := DecodeCursor(raw, "discover")
	if err != nil || got != want {
		t.Fatalf("round trip: got %+v, %v", got, err)
	}
	for _, bad := range []string{"!", "eyJ2IjoxLCJ0IjotMSwiaSI6MX0", "eyJ2IjoyLCJ0IjoxLCJpIjoxfQ", raw + "extra"} {
		if _, err := DecodeCursor(bad, "discover"); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("accepted %q: %v", bad, err)
		}
	}
	if got, err := DecodeCursor("", "discover"); err != nil || got != (domain.Cursor{}) {
		t.Fatalf("empty cursor: %v %v", got, err)
	}
}

func TestLimitBounds(t *testing.T) {
	if n, err := pageLimit(0); err != nil || n != 20 {
		t.Fatalf("default: %d %v", n, err)
	}
	for _, n := range []int{-1, 101} {
		if _, err := pageLimit(n); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("accepted %d", n)
		}
	}
}
