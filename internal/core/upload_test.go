package core

import (
	"context"
	"errors"
	"strings"
	"testing"

	"strata/internal/domain"
)

type completionRepo struct {
	domain.Repository
	domain.UploadRepository
	session      domain.Upload
	beforeCommit func(*domain.Upload)
	commits      int
}

func (r *completionRepo) MutateUpload(_ context.Context, _ int64, _ string, mutate func(*domain.Upload) error) (domain.Upload, error) {
	next := r.session
	if err := mutate(&next); err != nil {
		return domain.Upload{}, err
	}
	r.session = next
	return next, nil
}

func (r *completionRepo) MutateUploadBudget(ctx context.Context, actor int64, id string, mutate func(*domain.Upload) error) (domain.Upload, error) {
	r.commits++
	if r.beforeCommit != nil {
		r.beforeCommit(&r.session)
	}
	return r.MutateUpload(ctx, actor, id, mutate)
}

type completionFiles struct {
	domain.UploadFiles
	merges  int
	missing bool
}

func (f *completionFiles) CompleteUpload(context.Context, domain.Upload) (string, error) {
	f.merges++
	return "/media/7/a.mp4", nil
}

func (f *completionFiles) Exists(owner int64, path string) bool {
	return !f.missing && owner == 7 && path == "/media/7/a.mp4"
}

func TestCompleteUploadRechecksReservationAndReplaysReceipt(t *testing.T) {
	u := domain.Upload{ID: strings.Repeat("a", 32), UserID: 7, Status: "receiving", ExpiresAt: testNow.UnixMilli() + 1, PartCount: 1, Parts: []domain.UploadPart{{Number: 0}}}
	for _, tc := range []struct {
		name    string
		change  func(*domain.Upload)
		missing bool
		want    error
	}{
		{"success", nil, false, nil},
		{"cancelled during merge", func(u *domain.Upload) { u.Status = "cancelling" }, false, domain.ErrConflict},
		{"expired at commit", func(u *domain.Upload) { u.ExpiresAt = testNow.UnixMilli() }, false, domain.ErrUploadExpired},
		{"file lost before commit", nil, true, domain.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &completionRepo{session: u, beforeCommit: tc.change}
			files := &completionFiles{missing: tc.missing}
			svc := testService(repo)
			complete := func() (domain.Upload, error) { return svc.CompleteUpload(context.Background(), u.UserID, u.ID, files) }
			got, err := complete()
			if !errors.Is(err, tc.want) || repo.commits != 1 || files.merges != 1 {
				t.Fatalf("err=%v commits=%d merges=%d", err, repo.commits, files.merges)
			}
			if tc.want != nil {
				if repo.session.Status == "completed" || repo.session.MediaPath != "" {
					t.Fatal("committed invalid receipt")
				}
				return
			}
			if got.Status != "completed" || got.MediaPath != "/media/7/a.mp4" {
				t.Fatalf("bad receipt %+v", got)
			}
			if replay, err := complete(); err != nil || replay.MediaPath != got.MediaPath {
				t.Fatalf("replay=%+v err=%v", replay, err)
			}
			files.missing = true
			if _, err := complete(); !errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("missing file: %v", err)
			}
			if repo.commits != 1 || files.merges != 1 {
				t.Fatal("receipt replay repeated merge or budget conversion")
			}
		})
	}
}
