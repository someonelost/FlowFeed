package mysql

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"strata/internal/core"
	"strata/internal/domain"
)

type beforeUploadCommit struct {
	*Store
	before func()
}

func (r beforeUploadCommit) MutateUploadBudget(ctx context.Context, owner int64, id string, fn func(*domain.Upload) error) (domain.Upload, error) {
	r.before()
	return r.Store.MutateUploadBudget(ctx, owner, id, fn)
}

func checkUploadBudget(t *testing.T, s *Store, size int64) {
	t.Helper()
	objects := int64(0)
	if size > 0 {
		objects = 1
	}
	for _, table := range []string{"media_budget", "media_usage"} {
		if n := rowsCount(t, s, "SELECT COUNT(*) FROM "+table+" WHERE used_bytes=? AND object_count=?", size, objects); n != 1 {
			t.Fatalf("%s: expected %d bytes and %d objects", table, size, objects)
		}
	}
}

func TestIntegrationUploadBetweenMergeAndCommit(t *testing.T) {
	for _, action := range []string{"repeat part", "import"} {
		t.Run(action, func(t *testing.T) {
			s, svc, files, owner, _, data, input := sqlUploadFixture(t)
			ctx := t.Context()
			u, err := svc.CreateUpload(ctx, owner.ID, input, files)
			if err != nil {
				t.Fatal(err)
			}
			put := func() error {
				_, err := svc.PutUploadPart(ctx, owner.ID, u.ID, 0, input.SHA256, bytes.NewReader(data), files)
				return err
			}
			if err = put(); err != nil {
				t.Fatal(err)
			}
			hook := beforeUploadCommit{s, func() {
				if action == "repeat part" {
					if err := put(); err != nil && !errors.Is(err, domain.ErrConflict) {
						t.Fatal(err)
					}
					return
				}
				assets, err := files.ExistingMedia()
				if err != nil || len(assets) != 1 {
					t.Fatal(assets, err)
				}
				if missing, err := s.UntrackedMedia(ctx, assets); err != nil || len(missing) != 0 {
					t.Errorf("reserved result appeared in preview: %v %v", missing, err)
				}
				if err := s.AdoptMedia(ctx, assets[0], true); err != nil && !errors.Is(err, domain.ErrConflict) {
					t.Fatal(err)
				}
				if rowsCount(t, s, "SELECT COUNT(*) FROM media_assets") != 0 {
					t.Error("import adopted an in-flight upload")
				}
			}}
			done, err := core.New(hook, core.Config{}).CompleteUpload(ctx, owner.ID, u.ID, files)
			if err != nil || done.Status != "completed" {
				t.Fatal(done, err)
			}
			if _, err := os.Stat(filepath.Join(files.Root, ".uploads", strconv.FormatInt(owner.ID, 10), u.ID)); !os.IsNotExist(err) {
				t.Fatalf("private part directory survived completion: %v", err)
			}
			checkUploadBudget(t, s, input.Size)
		})
	}
}

func TestIntegrationUploadInterruptedRepair(t *testing.T) {
	for _, action := range []string{"cancel", "expiry", "cancel after merge", "expiry after merge", "corrupt after merge"} {
		t.Run(action, func(t *testing.T) {
			s, svc, files, owner, _, data, input := sqlUploadFixture(t)
			ctx := t.Context()
			start := func() domain.Upload {
				u, err := svc.CreateUpload(ctx, owner.ID, input, files)
				if err != nil {
					t.Fatal(err)
				}
				return u
			}
			u := start()
			put := func() {
				if _, err := svc.PutUploadPart(ctx, owner.ID, u.ID, 0, input.SHA256, bytes.NewReader(data), files); err != nil {
					t.Fatal(err)
				}
			}
			put()
			done, err := svc.CompleteUpload(ctx, owner.ID, u.ID, files)
			if err != nil {
				t.Fatal(err)
			}
			path := done.MediaPath
			if _, err := svc.PublishVideo(ctx, owner.ID, domain.Video{Title: "repair", MediaPath: path}); err != nil {
				t.Fatal(err)
			}
			if err := files.RemoveMedia(owner.ID, path); err != nil {
				t.Fatal(err)
			}
			repair := start()
			if repair.ID != u.ID || repair.Status != "receiving" || repair.CreatedAt <= u.CreatedAt {
				t.Fatal(repair)
			}
			merged := strings.HasSuffix(action, "after merge")
			if merged {
				put()
				if _, err := files.CompleteUpload(ctx, u); err != nil {
					t.Fatal(err)
				}
			}
			if action == "corrupt after merge" {
				file := filepath.Join(files.Root, strconv.FormatInt(owner.ID, 10), filepath.Base(path))
				corrupt := bytes.Clone(data)
				corrupt[len(corrupt)-1] ^= 1
				if err := os.WriteFile(file, corrupt, 0600); err != nil {
					t.Fatal(err)
				}
				if err := svc.CancelUpload(ctx, owner.ID, u.ID, repair.CreatedAt, files); !errors.Is(err, domain.ErrConflict) {
					t.Fatalf("corrupt repair accepted: %v", err)
				}
				if !files.Exists(owner.ID, path) || rowsCount(t, s, "SELECT COUNT(*) FROM media_assets WHERE protected=TRUE AND released_at<>0") != 1 {
					t.Fatal("corrupt repair was deleted or registered")
				}
				checkUploadBudget(t, s, input.Size)
				if _, err := svc.CreateUpload(ctx, owner.ID, input, files); !errors.Is(err, domain.ErrConflict) {
					t.Fatalf("expected cancellation fence: %v", err)
				}
				if err := os.WriteFile(file, data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			if strings.HasPrefix(action, "expiry") {
				if _, err := s.db.ExecContext(ctx, "UPDATE upload_sessions SET expires_at=1 WHERE id=?", u.ID); err != nil {
					t.Fatal(err)
				}
				if next, err := svc.CreateUpload(ctx, owner.ID, input, files); err == nil {
					t.Errorf("allocated while cleanup pending: %+v", next)
				}
				if _, err := s.db.ExecContext(ctx, "UPDATE upload_sessions SET status='expiring' WHERE id=?", u.ID); err != nil {
					t.Fatal(err)
				}
				if _, err := svc.CreateUpload(ctx, owner.ID, input, files); !errors.Is(err, domain.ErrConflict) {
					t.Fatalf("expected expiry fence: %v", err)
				}
				if n, err := svc.CleanupExpiredUploads(ctx, files, 10); err != nil || n != 1 {
					t.Fatal(n, err)
				}
			} else if action == "cancel after merge" {
				step, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				entered, release := make(chan struct{}), make(chan struct{})
				done := make(chan error, 1)
				go func() {
					done <- svc.CancelUpload(step, owner.ID, u.ID, repair.CreatedAt, pausedMerge{files, entered, release})
				}()
				select {
				case <-entered:
				case <-step.Done():
					t.Fatal("repair verification did not start")
				}
				admit, stop := context.WithTimeout(ctx, time.Second)
				err := svc.CheckMediaAdmission(admit, owner.ID, 1)
				stop()
				close(release)
				if cancelErr := <-done; cancelErr != nil || err != nil {
					t.Fatal("verification blocked budget admission", err, cancelErr)
				}
			} else if err := svc.CancelUpload(ctx, owner.ID, u.ID, repair.CreatedAt, files); err != nil {
				t.Fatal(err)
			}
			if !merged {
				checkUploadBudget(t, s, 0)
			}
			next := start()
			if next.ID != u.ID {
				t.Fatalf("repair abandoned original ID %s, got %s", u.ID, next.ID)
			}
			if !merged {
				put()
				if err := svc.CancelUpload(ctx, owner.ID, u.ID, repair.CreatedAt, files); !errors.Is(err, domain.ErrConflict) {
					t.Fatalf("stale cancel affected reopened repair: %v", err)
				}
				next, err = svc.CompleteUpload(ctx, owner.ID, u.ID, files)
			}
			if err != nil || next.Status != "completed" || next.MediaPath != path || !files.Exists(owner.ID, path) {
				t.Fatal(next, err)
			}
			if items, err := svc.Uploads(ctx, owner.ID); err != nil || len(items) != 0 {
				t.Fatal(items, err)
			}
			if rowsCount(t, s, "SELECT COUNT(*) FROM media_assets WHERE path=? AND released_at=0 AND protected=TRUE", path) != 1 {
				t.Fatal("repaired registration lost protection")
			}
			checkUploadBudget(t, s, input.Size)
		})
	}
}

func TestIntegrationUploadResultIdentity(t *testing.T) {
	s, svc, files, owner, _, _, input := sqlUploadFixture(t)
	ctx := t.Context()
	for _, mime := range []string{"video/mp4", "video/webm", "image/jpeg", "image/png", "image/webp"} {
		input.MIME = mime
		if strings.HasPrefix(mime, "image/") {
			input.Kind = "cover"
		}
		var previous string
		for range 2 {
			u, err := svc.CreateUpload(ctx, owner.ID, input, files)
			if err != nil || u.ID == previous {
				t.Fatalf("cancelled first attempt reused for %s: %+v %v", mime, u, err)
			}
			previous = u.ID
			path, err := files.UploadResultPath(u)
			if err != nil {
				t.Fatal(err)
			}
			legacy := strings.Replace(path, "upload-", "legacy-", 1)
			missing, err := s.UntrackedMedia(ctx, []domain.MediaAsset{{UserID: owner.ID, Path: path}, {UserID: owner.ID, Path: legacy}})
			if err != nil || len(missing) != 1 || missing[0].Path != legacy {
				t.Fatal(mime, missing, err)
			}
			if err := svc.CancelUpload(ctx, owner.ID, u.ID, u.CreatedAt, files); err != nil {
				t.Fatal(err)
			}
			checkUploadBudget(t, s, 0)
		}
	}
}
