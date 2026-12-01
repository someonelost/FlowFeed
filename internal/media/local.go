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
	ext := ""
	if kind == "video" && mime == "video/mp4" {
		ext = ".mp4"
	}
	if kind == "video" && mime == "video/webm" {
		ext = ".webm"
	}
	if kind == "cover" {
		switch mime {
		case "image/jpeg":
			ext = ".jpg"
		case "image/png":
			ext = ".png"
		case "image/webp":
			ext = ".webp"
		}
	}
	if ext == "" {
		return "", fmt.Errorf("unsupported media type: %s", mime)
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
func (l *Local) path(actor int64, url string) (string, bool) {
	prefix := "/media/" + strconv.FormatInt(actor, 10) + "/"
	if !strings.HasPrefix(url, prefix) {
		return "", false
	}
	name := strings.TrimPrefix(url, prefix)
	if strings.ContainsAny(name, "/\\") || name == "" || strings.Contains(name, "..") {
		return "", false
	}
	return filepath.Join(l.Root, strconv.FormatInt(actor, 10), name), true
}
func (l *Local) Exists(actor int64, url string) bool {
	p, ok := l.path(actor, url)
	if !ok {
		return false
	}
	st, err := os.Lstat(p)
	return err == nil && st.Mode().IsRegular()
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
	p, ok := l.path(actor, r.URL.Path)
	if !ok || !l.Exists(actor, r.URL.Path) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public,max-age=86400")
	http.ServeFile(w, r, p)
}
