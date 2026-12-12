package mysql

import (
	"context"
	"testing"
	"time"

	"flowfeed/internal/core"
	"flowfeed/internal/domain"
)

func TestIntegrationCleanupBackoffLetsLaterRowsProgress(t *testing.T) {
	s, _, files, owner, other, _, input := sqlUploadFixture(t)
	ctx := t.Context()
	now := time.Now()
	service := core.New(s, core.Config{Now: func() time.Time { return now }})
	a, err := service.CreateUpload(ctx, owner.ID, input, files)
	if err != nil {
		t.Fatal(err)
	}
	b, err := service.CreateUpload(ctx, other.ID, input, files)
	if err != nil {
		t.Fatal(err)
	}
	retentionExec(t, s, "UPDATE upload_sessions SET expires_at=1 WHERE id=?", a.ID)
	retentionExec(t, s, "UPDATE upload_sessions SET expires_at=2 WHERE id=?", b.ID)
	if n, err := service.CleanupExpiredUploads(ctx, failOldParts{files, a.ID}, 1); n != 0 || err == nil {
		t.Fatalf("expected reported failure: %d %v", n, err)
	}
	if n, err := service.CleanupExpiredUploads(ctx, failOldParts{files, a.ID}, 1); n != 1 || err != nil {
		t.Fatalf("healthy item starved: %d %v", n, err)
	}
	if n := rowsCount(t, s, "SELECT used_bytes FROM media_budget WHERE singleton=1"); n != input.Size {
		t.Fatalf("wrong reservation remaining: %d", n)
	}
	now = now.Add(31 * time.Minute)
	if n, err := service.CleanupExpiredUploads(ctx, files, 1); n != 1 || err != nil {
		t.Fatalf("failed item did not retry: %d %v", n, err)
	}
	if n := rowsCount(t, s, "SELECT used_bytes FROM media_budget WHERE singleton=1"); n != 0 {
		t.Fatalf("quota leaked: %d", n)
	}
}

type failOldParts struct {
	domain.UploadFiles
	id string
}

func (f failOldParts) RemoveUploadParts(ctx context.Context, u domain.Upload) error {
	if u.ID == f.id {
		return domain.ErrConflict
	}
	return f.UploadFiles.RemoveUploadParts(ctx, u)
}
