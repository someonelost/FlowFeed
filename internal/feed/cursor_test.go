package feed

import (
	"errors"
	"testing"

	"flowfeed/internal/domain"
)

func TestCursorRejectsMalformedAndPreservesTuple(t *testing.T) {
	want := domain.Cursor{Time: 1733011200123, ID: 9007199254740993}
	raw := EncodeCursor(want)
	got, err := DecodeCursor(raw)
	if err != nil || got != want {
		t.Fatalf("round trip: got %+v, %v", got, err)
	}
	for _, bad := range []string{"!", "eyJ2IjoxLCJ0IjotMSwiaSI6MX0", "eyJ2IjoyLCJ0IjoxLCJpIjoxfQ", raw + "extra"} {
		if _, err := DecodeCursor(bad); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("accepted %q: %v", bad, err)
		}
	}
	if got, err := DecodeCursor(""); err != nil || got != (domain.Cursor{}) {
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
