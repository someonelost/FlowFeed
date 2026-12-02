package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"flowfeed/internal/domain"
)

func uploadDigest(data []byte) string {
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:])
}
func uploadFixture(data []byte) domain.Upload {
	return domain.Upload{ID: strings.Repeat("a", 32), UserID: 7, Kind: "video", MIME: "video/mp4", Size: int64(len(data)), SHA256: uploadDigest(data), ChunkSize: domain.UploadChunkSize, PartCount: int((int64(len(data)) + domain.UploadChunkSize - 1) / domain.UploadChunkSize), Status: "receiving"}
}
func mp4Fixture() []byte {
	return []byte{0, 0, 0, 24, 'f', 't', 'y', 'p', 'm', 'p', '4', '2', 0, 0, 0, 0, 'm', 'p', '4', '2', 'i', 's', 'o', 'm'}
}

func TestResumableOutOfOrderPartsAndStableCompletion(t *testing.T) {
	l, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	data := append(mp4Fixture(), make([]byte, domain.UploadChunkSize)...)
	u := uploadFixture(data)
	for _, number := range []int{1, 0, 0} {
		start := int64(number) * u.ChunkSize
		end := min(int64(len(data)), start+u.ChunkSize)
		chunk := data[start:end]
		part, err := l.WriteUploadPart(ctx, u, number, uploadDigest(chunk), bytes.NewReader(chunk))
		if err != nil {
			t.Fatal(err)
		}
		if number == 1 || len(u.Parts) == 1 {
			u.Parts = append(u.Parts, part)
		}
	}
	path, err := l.CompleteUpload(ctx, u)
	if err != nil {
		t.Fatal(err)
	}
	if !l.Exists(u.UserID, path) {
		t.Fatal("completed media absent")
	}
	replay, err := l.CompleteUpload(ctx, u)
	if err != nil || replay != path {
		t.Fatalf("completion replay %q %v", replay, err)
	}
	if err = l.RemoveUploadParts(ctx, u); err != nil {
		t.Fatal(err)
	}
	if !l.Exists(u.UserID, path) {
		t.Fatal("session cleanup removed public media")
	}
	entries, err := os.ReadDir(filepath.Join(l.Root, "7"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("duplicate final media files: %v %v", entries, err)
	}
}

func TestResumableRejectsCorruptAndConflictingParts(t *testing.T) {
	l, _ := NewLocal(t.TempDir())
	ctx := context.Background()
	data := mp4Fixture()
	u := uploadFixture(data)
	if _, err := l.WriteUploadPart(ctx, u, 0, strings.Repeat("0", 64), bytes.NewReader(data)); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("bad digest accepted: %v", err)
	}
	if _, err := l.WriteUploadPart(ctx, u, 0, u.SHA256, bytes.NewReader(append(data, 0))); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("oversize part accepted: %v", err)
	}
	if _, err := l.WriteUploadPart(ctx, u, 0, u.SHA256, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	changed := append([]byte(nil), data...)
	changed[len(changed)-1] ^= 1
	if _, err := l.WriteUploadPart(ctx, u, 0, uploadDigest(changed), bytes.NewReader(changed)); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("conflicting immutable part: %v", err)
	}
	if _, err := l.CompleteUpload(ctx, u); err != nil {
		t.Fatal(err)
	}
}

func TestResumableRejectsUnsafePathsAndActualFormatMismatch(t *testing.T) {
	l, _ := NewLocal(t.TempDir())
	ctx := context.Background()
	u := uploadFixture(mp4Fixture())
	for _, id := range []string{"../outside", strings.Repeat("a", 31) + "/", strings.Repeat("a", 31) + "."} {
		u.ID = id
		if err := l.RemoveUploadParts(ctx, u); !errors.Is(err, domain.ErrInvalid) {
			t.Fatalf("unsafe directory accepted: %q %v", id, err)
		}
	}
	data := []byte("ordinary text is not a video")
	u = uploadFixture(data)
	if _, err := l.WriteUploadPart(ctx, u, 0, u.SHA256, bytes.NewReader(data)); err != nil {
		t.Fatal(err)
	}
	if _, err := l.CompleteUpload(ctx, u); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("wrong MIME accepted: %v", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(l.Root, "7")); len(entries) != 0 {
		t.Fatal("invalid media was published")
	}
}

func TestResumableCancellationLeavesNoPartAndChecksWholeDigest(t *testing.T) {
	l, _ := NewLocal(t.TempDir())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	u := uploadFixture(mp4Fixture())
	if _, err := l.WriteUploadPart(ctx, u, 0, u.SHA256, bytes.NewReader(mp4Fixture())); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled write: %v", err)
	}
	ctx = context.Background()
	if _, err := l.WriteUploadPart(ctx, u, 0, u.SHA256, bytes.NewReader(mp4Fixture())); err != nil {
		t.Fatal(err)
	}
	u.SHA256 = strings.Repeat("0", 64)
	if _, err := l.CompleteUpload(ctx, u); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("whole-file checksum ignored: %v", err)
	}
}
