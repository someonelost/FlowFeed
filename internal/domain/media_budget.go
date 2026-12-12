package domain

import "context"

const (
	MediaUserBudget    int64 = 1 << 30
	MediaGlobalBudget  int64 = 8 << 30
	MediaUserObjects   int64 = 1024
	MediaGlobalObjects int64 = 8192
)

type MediaAsset struct {
	Path      string `json:"path"`
	UserID    int64  `json:"user_id"`
	Size      int64  `json:"size"`
	CreatedAt int64  `json:"created_at"`
}

type MediaFiles interface {
	MediaSize(int64, string) (int64, error)
	RemoveMedia(int64, string) error
	ExistingMedia() ([]MediaAsset, error)
}

type MediaBudgetRepository interface {
	CheckMediaAdmission(context.Context, int64, int64) error
	AdoptMedia(context.Context, MediaAsset, bool) error
	ReleaseMedia(context.Context, int64, string, func() error) error
	CollectMedia(context.Context, int64, string, int64, func() error) error
	ExpiredMedia(context.Context, int64, int64, int) ([]MediaAsset, error)
	DeferMediaCleanup(context.Context, string, int64, int64) error
}
