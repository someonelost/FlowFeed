package mysql

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"strata/internal/core"
	"strata/internal/domain"
	"strata/internal/media"
)

func sqlUploadFixture(t *testing.T) (*Store, *core.Service, *media.Local, domain.User, domain.User, []byte, domain.UploadInput) {
	t.Helper()
	s := integrationStore(t)
	ctx := context.Background()
	u, err := s.CreateUser(ctx, domain.User{Username: "upload_owner", DisplayName: "Owner", PasswordHash: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateUser(ctx, domain.User{Username: "upload_other", DisplayName: "Other", PasswordHash: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	files, err := media.NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data := []byte{0, 0, 0, 24, 'f', 't', 'y', 'p', 'm', 'p', '4', '2', 0, 0, 0, 0, 'm', 'p', '4', '2', 'i', 's', 'o', 'm'}
	sum := sha256.Sum256(data)
	return s, core.New(s, core.Config{}), files, u, other, data, domain.UploadInput{Filename: "test.mp4", Kind: "video", MIME: "video/mp4", Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:])}
}

func TestIntegrationUploadConcurrentResumeAndCompletion(t *testing.T) {
	s, service, files, user, other, data, input := sqlUploadFixture(t)
	ctx := context.Background()
	u, err := service.CreateUpload(ctx, user.ID, input, files)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := service.CreateUpload(ctx, user.ID, input, files)
	if err != nil || replay.ID != u.ID {
		t.Fatalf("session retry %v %v", replay, err)
	}
	if _, err = service.Upload(ctx, other.ID, u.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("cross-owner upload %v", err)
	}
	errCh := make(chan error, 8)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := service.PutUploadPart(ctx, user.ID, u.ID, 0, input.SHA256, bytes.NewReader(data), files)
			errCh <- err
		}()
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := rowsCount(t, s, `SELECT COUNT(*) FROM upload_parts WHERE upload_id=?`, u.ID); got != 1 {
		t.Fatalf("part records=%d", got)
	}
	paths := make(chan string, 8)
	errCh = make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			completed, err := service.CompleteUpload(ctx, user.ID, u.ID, files)
			errCh <- err
			paths <- completed.MediaPath
		}()
	}
	wg.Wait()
	close(errCh)
	close(paths)
	for err := range errCh {
		if err != nil {
			t.Fatal(err)
		}
	}
	var path string
	for got := range paths {
		if path != "" && got != path {
			t.Fatal("duplicate completion path")
		}
		path = got
	}
	if !files.Exists(user.ID, path) {
		t.Fatal("public media absent")
	}
	if err = service.CancelUpload(ctx, user.ID, u.ID, u.CreatedAt, files); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("completed media cancelled: %v", err)
	}
	if _, err = s.db.ExecContext(ctx, `UPDATE upload_sessions SET expires_at=? WHERE id=?`, time.Now().Add(-time.Hour).UnixMilli(), u.ID); err != nil {
		t.Fatal(err)
	}
	reused, err := service.CreateUpload(ctx, user.ID, input, files)
	if err != nil || reused.ID != u.ID || reused.Status != "completed" {
		t.Fatalf("completed receipt lost after receive deadline: %+v %v", reused, err)
	}
}

func TestIntegrationUploadQuotaAndSafeExpiry(t *testing.T) {
	s, service, files, user, _, data, input := sqlUploadFixture(t)
	ctx := context.Background()
	u, err := service.CreateUpload(ctx, user.ID, input, files)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = service.PutUploadPart(ctx, user.ID, u.ID, 0, input.SHA256, bytes.NewReader(data), files); err != nil {
		t.Fatal(err)
	}
	for _, digest := range []string{strings.Repeat("a", 64), strings.Repeat("b", 64)} {
		next := input
		next.SHA256 = digest
		if _, err = service.CreateUpload(ctx, user.ID, next, files); err != nil {
			t.Fatal(err)
		}
	}
	next := input
	next.SHA256 = strings.Repeat("c", 64)
	if _, err = service.CreateUpload(ctx, user.ID, next, files); !errors.Is(err, domain.ErrUploadQuota) {
		t.Fatalf("quota %v", err)
	}
	if _, err = s.db.ExecContext(ctx, `UPDATE upload_sessions SET expires_at=? WHERE id=?`, time.Now().Add(-time.Hour).UnixMilli(), u.ID); err != nil {
		t.Fatal(err)
	}
	count, err := service.CleanupExpiredUploads(ctx, files, 100)
	if err != nil || count != 1 {
		t.Fatalf("expiry %d %v", count, err)
	}
	stored, err := s.Upload(ctx, user.ID, u.ID)
	if err != nil || stored.Status != "expired" || len(stored.Parts) != 0 {
		t.Fatalf("expired state %+v %v", stored, err)
	}
	if _, err = service.CreateUpload(ctx, user.ID, next, files); err != nil {
		t.Fatalf("quota did not recover: %v", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(files.Root, ".uploads")); len(entries) > 1 {
		t.Fatal("unexpected cleanup target")
	}
}

func TestIntegrationUploadRecoversFilesystemBeforeSQLCommit(t *testing.T) {
	s, service, files, user, _, data, input := sqlUploadFixture(t)
	ctx := context.Background()
	u, err := service.CreateUpload(ctx, user.ID, input, files)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = service.PutUploadPart(ctx, user.ID, u.ID, 0, input.SHA256, bytes.NewReader(data), files); err != nil {
		t.Fatal(err)
	}
	sentinel := errors.New("simulated SQL failure after rename")
	_, err = s.MutateUpload(ctx, user.ID, u.ID, func(current *domain.Upload) error {
		if _, err := files.CompleteUpload(ctx, *current); err != nil {
			return err
		}
		return sentinel
	})
	if !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
	completed, err := service.CompleteUpload(ctx, user.ID, u.ID, files)
	if err != nil || completed.Status != "completed" || !files.Exists(user.ID, completed.MediaPath) {
		t.Fatalf("could not recover completion %+v %v", completed, err)
	}
}
