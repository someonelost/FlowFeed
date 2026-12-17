package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"strings"
	"testing"
	"time"

	"strata/internal/domain"
	"strata/internal/feed"
)

type emptyDiscovery struct{ domain.Repository }

func (emptyDiscovery) SearchVideos(context.Context, string, domain.Cursor, int) ([]domain.Video, domain.Cursor, error) {
	return nil, domain.Cursor{}, nil
}

func (emptyDiscovery) RecommendationCandidates(context.Context, int64, int64, int) ([]domain.RecommendationCandidate, error) {
	return nil, nil
}

func TestDiscoveryAccountsDoNotShareQuotaBehindOneProxy(t *testing.T) {
	for _, route := range []struct {
		name, path string
		burst      int
	}{
		{"search", "/api/v1/search?q=sample", 10},
		{"recommendation", "/api/v1/recommendations", 15},
	} {
		t.Run(route.name, func(t *testing.T) {
			s, _, repo, first := testServer(t)
			second := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("B", 32)))
			key := sha256.Sum256([]byte(second))
			repo.sessions[hex.EncodeToString(key[:])] = domain.Session{UserID: 8, ExpiresAt: time.Date(2026, 12, 1, 13, 0, 0, 0, time.UTC).UnixMilli()}
			s.Feed = feed.New(emptyDiscovery{repo}, nil, feed.Config{})
			h := s.Handler()
			for i := 0; i < route.burst+1; i++ {
				want := http.StatusOK
				if i == route.burst {
					want = http.StatusTooManyRequests
				}
				got := request(h, "GET", route.path, "", first, "", true)
				if got.Code != want {
					t.Fatalf("first account request %d: %d %s", i, got.Code, got.Body)
				}
			}
			got := request(h, "GET", route.path, "", second, "", true)
			if got.Code != http.StatusOK {
				t.Fatalf("second account denied: %d %s", got.Code, got.Body)
			}
		})
	}
}
