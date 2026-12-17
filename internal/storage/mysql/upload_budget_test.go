package mysql

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"strata/internal/domain"
)

func TestIntegrationUploadRepairsMissingCompletedMedia(t *testing.T) {
	s, service, files, user, _, data, input := sqlUploadFixture(t)
	ctx := context.Background()
	u, err := service.CreateUpload(ctx, user.ID, input, files)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = service.PutUploadPart(ctx, user.ID, u.ID, 0, input.SHA256, bytes.NewReader(data), files); err != nil {
		t.Fatal(err)
	}
	completed, err := service.CompleteUpload(ctx, user.ID, u.ID, files)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(files.Root, filepath.FromSlash(strings.TrimPrefix(completed.MediaPath, "/media/")))); err != nil {
		t.Fatal(err)
	}
	if _, err = service.CompleteUpload(ctx, user.ID, u.ID, files); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing media advertised: %v", err)
	}
	repair, err := service.CreateUpload(ctx, user.ID, input, files)
	if err != nil || repair.ID != u.ID || repair.Status != "receiving" || len(repair.Parts) != 0 {
		t.Fatalf("repair %+v %v", repair, err)
	}
	if _, err = service.PutUploadPart(ctx, user.ID, u.ID, 0, input.SHA256, bytes.NewReader(data), files); err != nil {
		t.Fatal(err)
	}
	restored, err := service.CompleteUpload(ctx, user.ID, u.ID, files)
	if err != nil || restored.MediaPath != completed.MediaPath {
		t.Fatalf("repair changed publication payload %+v %v", restored, err)
	}
	if n := rowsCount(t, s, `SELECT used_bytes FROM media_budget WHERE singleton=1`); n != int64(len(data)) {
		t.Fatalf("repair double charged %d", n)
	}
}

func TestIntegrationMediaBudgetTransferGarbageCollectionAndPublicationFence(t *testing.T) {
	s, service, files, user, _, data, input := sqlUploadFixture(t)
	ctx := context.Background()
	u, err := service.CreateUpload(ctx, user.ID, input, files)
	if err != nil {
		t.Fatal(err)
	}
	if n := rowsCount(t, s, `SELECT used_bytes FROM media_budget WHERE singleton=1`); n != int64(len(data)) {
		t.Fatalf("reservation not charged %d", n)
	}
	if _, err = service.PutUploadPart(ctx, user.ID, u.ID, 0, input.SHA256, bytes.NewReader(data), files); err != nil {
		t.Fatal(err)
	}
	completed, err := service.CompleteUpload(ctx, user.ID, u.ID, files)
	if err != nil {
		t.Fatal(err)
	}
	if n := rowsCount(t, s, `SELECT used_bytes FROM media_budget WHERE singleton=1`); n != int64(len(data)) {
		t.Fatalf("completion double charged %d", n)
	}
	before := time.Now().Add(-24 * time.Hour).UnixMilli()
	if _, err = s.db.ExecContext(ctx, `UPDATE media_assets SET created_at=? WHERE path=?`, before-1000, completed.MediaPath); err != nil {
		t.Fatal(err)
	}
	count, err := service.CleanupUnpublishedMedia(ctx, files, 100)
	if err != nil || count != 1 || files.Exists(user.ID, completed.MediaPath) {
		t.Fatalf("unpublished collection %d %v", count, err)
	}
	if n := rowsCount(t, s, `SELECT used_bytes FROM media_budget WHERE singleton=1`); n != 0 {
		t.Fatalf("released budget %d", n)
	}
	if _, err = service.CreateUpload(ctx, user.ID, input, files); err != nil {
		t.Fatal(err)
	}
	if _, err = service.PutUploadPart(ctx, user.ID, u.ID, 0, input.SHA256, bytes.NewReader(data), files); err != nil {
		t.Fatal(err)
	}
	if _, err = service.CompleteUpload(ctx, user.ID, u.ID, files); err != nil {
		t.Fatal(err)
	}
	called := false
	err = s.CollectMedia(ctx, user.ID, completed.MediaPath, before, func() error { called = true; return nil })
	if !errors.Is(err, domain.ErrConflict) || called {
		t.Fatalf("stale GC deleted newly completed media: %v called=%v", err, called)
	}
	v, err := service.PublishVideo(ctx, user.ID, domain.Video{Title: "protected", MediaPath: completed.MediaPath})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteVideo(ctx, v.ID, user.ID); err != nil {
		t.Fatal(err)
	}
	if err = service.ReleaseMedia(ctx, user.ID, completed.MediaPath, files); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("soft-deleted reference ignored %v", err)
	}
	if !files.Exists(user.ID, completed.MediaPath) {
		t.Fatal("referenced file deleted")
	}
}

func TestIntegrationMediaBudgetConcurrentGlobalAdmission(t *testing.T) {
	s, service, files, user, other, _, input := sqlUploadFixture(t)
	ctx := context.Background()
	if err := service.CheckMediaAdmission(ctx, other.ID, 1); err != nil {
		t.Fatal(err)
	}
	if used := rowsCount(t, s, `SELECT used_bytes FROM media_budget WHERE singleton=1`); used != 0 {
		t.Fatalf("preflight unexpectedly reserved bytes: %d", used)
	}
	// Model existing retained bytes without allocating an 8 GiB fixture file.
	seed := domain.MediaAsset{Path: fmt.Sprintf("/media/%d/retained.mp4", user.ID), UserID: user.ID, Size: domain.MediaGlobalBudget - (128 << 20), CreatedAt: domain.NowMS()}
	if err := s.AdoptMedia(ctx, seed, true); err != nil {
		t.Fatal(err)
	}
	third, err := s.CreateUser(ctx, domain.User{Username: "third_upload", DisplayName: "Third", PasswordHash: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for index, owner := range []int64{other.ID, third.ID} {
		wg.Add(1)
		go func(index int, owner int64) {
			defer wg.Done()
			next := input
			next.Size = 128 << 20
			next.SHA256 = strings.Repeat(fmt.Sprintf("%x", index+1), 64)
			_, err := service.CreateUpload(ctx, owner, next, files)
			errs <- err
		}(index, owner)
	}
	wg.Wait()
	close(errs)
	admitted, rejected := 0, 0
	for err := range errs {
		if err == nil {
			admitted++
		} else if errors.Is(err, domain.ErrUploadQuota) {
			rejected++
		} else {
			t.Fatal(err)
		}
	}
	if admitted != 1 || rejected != 1 {
		t.Fatalf("global admission admitted=%d rejected=%d", admitted, rejected)
	}
	if used := rowsCount(t, s, `SELECT used_bytes FROM media_budget WHERE singleton=1`); used != domain.MediaGlobalBudget {
		t.Fatalf("budget overshoot %d", used)
	}
	if err := service.CheckMediaAdmission(ctx, other.ID, 1); !errors.Is(err, domain.ErrUploadQuota) {
		t.Fatalf("full budget preflight admitted: %v", err)
	}
	if _, err = service.CreateUpload(ctx, user.ID, input, files); !errors.Is(err, domain.ErrUploadQuota) {
		t.Fatalf("existing over-budget owner admitted: %v", err)
	}
}

func TestIntegrationUploadCancellationRecoversCleanupCommitFailure(t *testing.T) {
	s, service, files, user, _, data, input := sqlUploadFixture(t)
	ctx := context.Background()
	u, err := service.CreateUpload(ctx, user.ID, input, files)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = service.PutUploadPart(ctx, user.ID, u.ID, 0, input.SHA256, bytes.NewReader(data), files); err != nil {
		t.Fatal(err)
	}
	if _, err = s.MutateUploadBudget(ctx, user.ID, u.ID, func(current *domain.Upload) error { current.Status = "cancelling"; return nil }); err != nil {
		t.Fatal(err)
	}
	if err = files.RemoveUploadParts(ctx, u); err != nil {
		t.Fatal(err)
	}
	sentinel := errors.New("simulated commit failure after private file cleanup")
	if _, err = s.MutateUploadBudget(ctx, user.ID, u.ID, func(current *domain.Upload) error { current.Status = "cancelled"; return sentinel }); !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	if used := rowsCount(t, s, `SELECT used_bytes FROM media_budget WHERE singleton=1`); used != int64(len(data)) {
		t.Fatalf("reservation released before final state: %d", used)
	}
	if _, err = service.PutUploadPart(ctx, user.ID, u.ID, 0, input.SHA256, bytes.NewReader(data), files); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("cancelling session became writable: %v", err)
	}
	count, err := service.CleanupExpiredUploads(ctx, files, 100)
	if err != nil || count != 1 {
		t.Fatalf("pending cleanup not recovered %d %v", count, err)
	}
	current, err := service.Upload(ctx, user.ID, u.ID)
	if err != nil || current.Status != "cancelled" {
		t.Fatalf("recovery state %+v %v", current, err)
	}
	if used := rowsCount(t, s, `SELECT used_bytes FROM media_budget WHERE singleton=1`); used != 0 {
		t.Fatalf("reservation leaked after cleanup: %d", used)
	}
}

func TestIntegrationRetiredMediaGraceReuseAndRetry(t *testing.T) {
	s, service, files, user, _, data, input := sqlUploadFixture(t)
	ctx := t.Context()
	upload := func() string {
		t.Helper()
		u, err := service.CreateUpload(ctx, user.ID, input, files)
		if err != nil {
			t.Fatal(err)
		}
		if u.Status != "receiving" {
			t.Fatal(u.Status)
		}
		if _, err = service.PutUploadPart(ctx, user.ID, u.ID, 0, input.SHA256, bytes.NewReader(data), files); err != nil {
			t.Fatal(err)
		}
		c, err := service.CompleteUpload(ctx, user.ID, u.ID, files)
		if err != nil {
			t.Fatal(err)
		}
		return c.MediaPath
	}
	path := upload()
	v, err := service.PublishVideo(ctx, user.ID, domain.Video{Title: "retire", MediaPath: path})
	if err != nil {
		t.Fatal(err)
	}
	if err = s.DeleteVideo(ctx, v.ID, user.ID); err != nil {
		t.Fatal(err)
	}
	check := func(n int) {
		t.Helper()
		r, err := s.RetiredMedia(ctx, MaintenanceOptions{}, nil)
		if err != nil || r.Candidates != n || r.Released != 0 || !files.Exists(user.ID, path) {
			t.Fatal(r, err)
		}
	}
	check(0)
	age := time.Now().Add(-MediaRetention - time.Hour).UnixMilli()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("UPDATE media_assets SET created_at=? WHERE path=?", age, path)
	check(0)
	exec("UPDATE videos SET deleted_at=0 WHERE id=?", v.ID)
	check(0)
	unknown, err := s.UnknownDeletionStats(ctx)
	if err != nil || unknown.Files != 1 || unknown.Bytes != int64(len(data)) {
		t.Fatal(unknown, err)
	}
	exec("INSERT INTO videos(author_id,title,media_path,cover_path,published_at,created_at) VALUES (?,'shared','/other',?,?,?)", user.ID, path, age, age)
	unknown, err = s.UnknownDeletionStats(ctx)
	if err != nil || unknown.Files != 0 || unknown.Bytes != 0 {
		t.Fatal(unknown, err)
	}
	exec("DELETE FROM videos WHERE title='shared' AND author_id=?", user.ID)
	exec("UPDATE videos SET deleted_at=? WHERE id=?", age, v.ID)
	check(1)
	if _, err = service.CreateUpload(ctx, user.ID, input, files); err != nil {
		t.Fatal(err)
	}
	check(0)
	exec("UPDATE media_assets SET created_at=? WHERE path=?", age, path)
	exec("INSERT INTO videos(author_id,title,media_path,cover_path,published_at,created_at) VALUES (?,'other','/other',?,?,?)", user.ID, path, age, age)
	check(0)
	exec("UPDATE videos SET status='deleted',deleted_at=? WHERE cover_path=?", age, path)
	check(1)
	republished, err := service.PublishVideo(ctx, user.ID, domain.Video{Title: "again", MediaPath: path})
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := s.retireOne(ctx, path, domain.NowMS()-MediaRetention.Milliseconds(), files.RemoveMedia); err != nil || changed {
		t.Fatal("stale selection", changed, err)
	}
	if err = s.DeleteVideo(ctx, republished.ID, user.ID); err != nil {
		t.Fatal(err)
	}
	check(0)
	exec("UPDATE videos SET deleted_at=? WHERE id=?", age, republished.ID)
	options := MaintenanceOptions{Apply: true}
	if _, err = s.RetiredMedia(ctx, options, func(int64, string) error { return errors.New("io") }); err == nil {
		t.Fatal("ignored removal error")
	}
	check(1)
	if n := rowsCount(t, s, "SELECT used_bytes FROM media_budget WHERE singleton=1"); n != int64(len(data)) {
		t.Fatal(n)
	}
	for _, want := range []int{1, 0} {
		r, err := s.RetiredMedia(ctx, options, files.RemoveMedia)
		if err != nil || r.Released != want || files.Exists(user.ID, path) {
			t.Fatal(r, err)
		}
		if n := rowsCount(t, s, "SELECT used_bytes FROM media_budget WHERE singleton=1"); n != 0 {
			t.Fatal(n)
		}
	}
	if upload() != path {
		t.Fatal("changed upload path")
	}
	if err = service.ReleaseMedia(ctx, user.ID, path, files); err != nil {
		t.Fatal("old references pinned new upload", err)
	}
}
