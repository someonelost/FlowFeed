package media

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const MaxVideoSize int64 = 128 << 20
const MaxCoverSize int64 = 5 << 20

// Store abstracts publication-owned media; only server-created paths are valid.
type Store interface {
	Save(int64, string, io.Reader) (string, error)
	Exists(int64, string) bool
	ServeHTTP(http.ResponseWriter, *http.Request)
}
type Local struct{ Root string }

func NewLocal(root string) (*Local, error) {
	absolute, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(absolute, 0700); err != nil {
		return nil, err
	}
	return &Local{Root: absolute}, nil
}
func (l *Local) Save(actor int64, kind string, src io.Reader) (string, error) {
	if actor < 1 {
		return "", fmt.Errorf("invalid actor")
	}
	max := MaxVideoSize
	if kind == "cover" {
		max = MaxCoverSize
	} else if kind != "video" {
		return "", fmt.Errorf("invalid media kind")
	}
	head := make([]byte, 512)
	n, err := io.ReadFull(src, head)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return "", err
	}
	head = head[:n]
	mime := http.DetectContentType(head)
	ext, err := mediaExtension(kind, mime)
	if err != nil {
		return "", err
	}
	var key [16]byte
	if _, err := rand.Read(key[:]); err != nil {
		return "", err
	}
	name := hex.EncodeToString(key[:]) + ext
	owner := strconv.FormatInt(actor, 10)
	dir := filepath.Join(l.Root, owner)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	dest := filepath.Join(dir, name)
	f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", err
	}
	success := false
	defer func() {
		f.Close()
		if !success {
			os.Remove(dest)
		}
	}()
	if _, err = f.Write(head); err != nil {
		return "", err
	}
	written, err := io.Copy(f, io.LimitReader(src, max-int64(n)+1))
	if err != nil {
		return "", err
	}
	if written+int64(n) > max {
		return "", fmt.Errorf("media too large")
	}
	if err = f.Close(); err != nil {
		return "", err
	}
	success = true
	return "/media/" + owner + "/" + name, nil
}
func mediaRelativePath(actor int64, url string) (string, bool) {
	if actor <= 0 {
		return "", false
	}
	prefix := "/media/" + strconv.FormatInt(actor, 10) + "/"
	if !strings.HasPrefix(url, prefix) {
		return "", false
	}
	name := strings.TrimPrefix(url, prefix)
	if !validMediaName(name) {
		return "", false
	}
	return filepath.Join(strconv.FormatInt(actor, 10), name), true
}
func validMediaName(name string) bool {
	if name == "" || len(name) > 128 || strings.HasPrefix(name, ".") || strings.Contains(name, "..") {
		return false
	}
	for _, ch := range name {
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '_' || ch == '.') {
			return false
		}
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mp4", ".webm", ".ogg", ".mov", ".jpg", ".jpeg", ".png", ".webp":
		return true
	}
	return false
}
func (l *Local) Exists(actor int64, url string) bool {
	_, err := l.MediaSize(actor, url)
	return err == nil
}
func (l *Local) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/media/"), "/")
	if len(parts) != 2 {
		http.NotFound(w, r)
		return
	}
	actor, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || actor < 1 {
		http.NotFound(w, r)
		return
	}
	root, p, before, err := l.mediaFile(actor, r.URL.Path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer root.Close()
	f, err := root.Open(p)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(before, info) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public,max-age=86400")
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}
