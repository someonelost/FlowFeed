package domain

import "context"

type RecommendationCandidate struct {
	Video Video
	Score float64
}

// DiscoveryRepository limits candidate work before card assembly. Public
// metadata and current viewer reactions continue through the normal feed path.
type DiscoveryRepository interface {
	RecommendationCandidates(context.Context, int64, int64, int) ([]RecommendationCandidate, error)
	SearchVideos(context.Context, string, Cursor, int) ([]Video, Cursor, error)
}
