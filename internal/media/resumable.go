package media

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"flowfeed/internal/domain"
)

var _ domain.UploadFiles = (*Local)(nil)

func mediaExtension(kind, mime string) (string, error) {
	if kind == "video" {
		switch mime {
		case "video/mp4":
			return ".mp4", nil
		case "video/webm":
			return ".webm", nil
		}
	}
	if kind == "cover" {
		switch mime {
		case "image/jpeg":
			return ".jpg", nil
		case "image/png":
			return ".png", nil
		case "image/webp":
			return ".webp", nil
		}
	}
	return "", fmt.Errorf("unsupported media type: %s", mime)
}

func uploadInvalid(reason string) error { return fmt.Errorf("%w: %s", domain.ErrInvalid, reason) }
func uploadPartSize(u domain.Upload, number int) (int64, error) {
	if u.ChunkSize != domain.UploadChunkSize || u.Size <= 0 || u.PartCount != int((u.Size+u.ChunkSize-1)/u.ChunkSize) || number < 0 || number >= u.PartCount {
		return 0, uploadInvalid("upload part")
	}
	if number == u.PartCount-1 {
		return u.Size - int64(number)*u.ChunkSize, nil
	}
	return u.ChunkSize, nil
}

func validUploadLocation(u domain.Upload) bool {
	if u.UserID < 1 || len(u.ID) != 32 {
		return false
	}
	for _, c := range u.ID {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func (l *Local) uploadDirectory(u domain.Upload, create bool) (string, error) {
	if !validUploadLocation(u) {
		return "", uploadInvalid("upload id")
	}
	dir := l.Root
	for _, part := range []string{".uploads", strconv.FormatInt(u.UserID, 10), u.ID} {
		dir = filepath.Join(dir, part)
		if create {
			if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
				return "", err
			}
		}
		st, err := os.Lstat(dir)
		if os.IsNotExist(err) && !create {
			continue
		}
		if err != nil {
			return "", err
		}
		if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return "", uploadInvalid("upload directory")
		}
	}
	return dir, nil
}

type uploadContextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r uploadContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

func fileSHA256(ctx context.Context, path string, maximum int64) (string, int64, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return "", 0, err
	}
	if !st.Mode().IsRegular() {
		return "", 0, uploadInvalid("upload part")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(uploadContextReader{ctx, f}, maximum+1))
	return hex.EncodeToString(hash.Sum(nil)), n, err
}

func (l *Local) WriteUploadPart(ctx context.Context, u domain.Upload, number int, digest string, body io.Reader) (domain.UploadPart, error) {
	expected, err := uploadPartSize(u, number)
	if err != nil {
		return domain.UploadPart{}, err
	}
	dir, err := l.uploadDirectory(u, true)
	if err != nil {
		return domain.UploadPart{}, err
	}
	f, err := os.CreateTemp(dir, "part-*.tmp")
	if err != nil {
		return domain.UploadPart{}, err
	}
	defer func() { f.Close(); os.Remove(f.Name()) }()
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, hash), io.LimitReader(uploadContextReader{ctx, body}, expected+1))
	if err != nil {
		return domain.UploadPart{}, err
	}
	if n != expected {
		return domain.UploadPart{}, uploadInvalid("upload part size")
	}
	if hex.EncodeToString(hash.Sum(nil)) != digest {
		return domain.UploadPart{}, uploadInvalid("upload checksum")
	}
	if err = f.Sync(); err != nil {
		return domain.UploadPart{}, err
	}
	if err = f.Close(); err != nil {
		return domain.UploadPart{}, err
	}
	part := domain.UploadPart{Number: number, Size: n, SHA256: digest}
	destination := filepath.Join(dir, fmt.Sprintf("%06d.part", number))
	previous, size, err := fileSHA256(ctx, destination, expected)
	if err == nil {
		if previous != digest || size != expected {
			return domain.UploadPart{}, domain.ErrConflict
		}
		return part, nil
	}
	if !os.IsNotExist(err) {
		return domain.UploadPart{}, err
	}
	if err = os.Rename(f.Name(), destination); err != nil {
		return domain.UploadPart{}, err
	}
	return part, nil
}

func (l *Local) UploadResultPath(u domain.Upload) (string, error) {
	if !validUploadLocation(u) {
		return "", uploadInvalid("upload id")
	}
	ext, err := mediaExtension(u.Kind, u.MIME)
	if err != nil {
		return "", uploadInvalid("upload mime")
	}
	return "/media/" + strconv.FormatInt(u.UserID, 10) + "/upload-" + u.ID + ext, nil
}

func (l *Local) CompleteUpload(ctx context.Context, u domain.Upload) (string, error) {
	url, err := l.UploadResultPath(u)
	if err != nil {
		return "", err
	}
	dir, err := l.uploadDirectory(u, true)
	if err != nil {
		return "", err
	}
	owner := strconv.FormatInt(u.UserID, 10)
	publicDir := filepath.Join(l.Root, owner)
	if err = os.Mkdir(publicDir, 0700); err != nil && !os.IsExist(err) {
		return "", err
	}
	st, err := os.Lstat(publicDir)
	if err != nil {
		return "", err
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return "", uploadInvalid("upload directory")
	}
	destination := filepath.Join(publicDir, filepath.Base(url))
	previous, size, err := fileSHA256(ctx, destination, u.Size)
	if err == nil {
		if size != u.Size || previous != u.SHA256 {
			return "", domain.ErrConflict
		}
		// Covers the filesystem-success / SQL-commit-failure window. The
		// deterministic media name makes completion retries reuse one file.
		if err = l.RemoveUploadParts(ctx, u); err != nil {
			return "", err
		}
		return url, nil
	}
	if !os.IsNotExist(err) {
		return "", err
	}
	merged, err := os.CreateTemp(dir, "merge-*.tmp")
	if err != nil {
		return "", err
	}
	defer func() { merged.Close(); os.Remove(merged.Name()) }()
	hash := sha256.New()
	var written int64
	for number := 0; number < u.PartCount; number++ {
		expected, err := uploadPartSize(u, number)
		if err != nil {
			return "", err
		}
		partPath := filepath.Join(dir, fmt.Sprintf("%06d.part", number))
		info, err := os.Lstat(partPath)
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() || info.Size() != expected {
			return "", uploadInvalid("upload part size")
		}
		part, err := os.Open(partPath)
		if err != nil {
			return "", err
		}
		n, copyErr := io.Copy(io.MultiWriter(merged, hash), io.LimitReader(uploadContextReader{ctx, part}, expected+1))
		part.Close()
		if copyErr != nil {
			return "", copyErr
		}
		if n != expected {
			return "", uploadInvalid("upload part size")
		}
		written += n
	}
	if written != u.Size || hex.EncodeToString(hash.Sum(nil)) != u.SHA256 {
		return "", uploadInvalid("upload checksum")
	}
	if _, err = merged.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	head := make([]byte, 512)
	n, readErr := io.ReadFull(merged, head)
	if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
		return "", readErr
	}
	if sniffed := http.DetectContentType(head[:n]); sniffed != u.MIME {
		return "", uploadInvalid("upload content type")
	}
	if err = merged.Sync(); err != nil {
		return "", err
	}
	if err = merged.Close(); err != nil {
		return "", err
	}
	if err = os.Rename(merged.Name(), destination); err != nil {
		return "", err
	}
	if err = l.RemoveUploadParts(ctx, u); err != nil {
		return "", err
	}
	return url, nil
}

func (l *Local) RemoveUploadParts(ctx context.Context, u domain.Upload) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir, err := l.uploadDirectory(u, false)
	if err != nil {
		return err
	}
	relative, err := filepath.Rel(l.Root, dir)
	if err != nil || !strings.HasPrefix(relative, ".uploads"+string(filepath.Separator)) {
		return uploadInvalid("upload directory")
	}
	return os.RemoveAll(dir)
}
