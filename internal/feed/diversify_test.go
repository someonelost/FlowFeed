package feed

import (
	"slices"
	"testing"

	"flowfeed/internal/domain"
)

func TestDiversifyRankAndAuthorPriority(t *testing.T) {
	candidate := func(id, author int64, score float64) domain.RecommendationCandidate {
		return domain.RecommendationCandidate{Video: domain.Video{ID: id, AuthorID: author}, Score: score}
	}
	items := []domain.RecommendationCandidate{
		candidate(1, 1, 10), candidate(2, 1, 10), candidate(3, 1, 11),
		candidate(4, 2, 9), candidate(5, 3, 8), candidate(6, 3, 7),
		candidate(7, 3, 6), candidate(8, 3, 5), candidate(9, 4, 4),
		candidate(3, 1, 3), candidate(10, 3, 2),
	}
	// Ties prefer the higher ID. Once a different author intervenes the
	// highest-ranked skipped item comes first, even if its author dominates.
	want := []int64{3, 4, 2, 5, 1, 6, 9, 7, 8, 10}
	if got := diversify(items); !slices.Equal(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
}

func BenchmarkDiversify1000(b *testing.B) {
	for _, tc := range []struct {
		name    string
		authors int
	}{{"mixed", 50}, {"single", 1}} {
		b.Run(tc.name, func(b *testing.B) {
			items := make([]domain.RecommendationCandidate, 1000)
			for i := range items {
				items[i].Video.ID = int64(i + 1)
				items[i].Video.AuthorID = int64(i%tc.authors + 1)
				items[i].Score = float64((i * 7919) % 997)
			}
			work := make([]domain.RecommendationCandidate, len(items))
			b.ReportAllocs()
			for b.Loop() {
				copy(work, items)
				if len(diversify(work)) != len(items) {
					b.Fatal("lost candidates")
				}
			}
		})
	}
}
