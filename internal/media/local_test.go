package media

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

func TestPublicMediaRangeAndLedgerUseSameRoot(t *testing.T) {
	store, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	user := filepath.Join(store.Root, "7")
	if err = os.Mkdir(user, 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(user, "clip.mp4"), []byte("0123456789"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(user, "wrong.txt"), []byte("not media"), 0600); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/media/7/clip.mp4", nil)
	req.Header.Set("Range", "bytes=2-4")
	w := httptest.NewRecorder()
	store.ServeHTTP(w, req)
	if w.Code != 206 || w.Body.String() != "234" || !store.Exists(7, "/media/7/clip.mp4") {
		t.Fatalf("range=%d %s", w.Code, w.Body)
	}
	assertMissing := func(id int64, path string) {
		t.Helper()
		w := httptest.NewRecorder()
		store.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != 404 || store.Exists(id, path) {
			t.Fatalf("inconsistent invalid media path: %d %s", w.Code, path)
		}
	}
	assertMissing(7, "/media/7/wrong.txt")
	external := t.TempDir()
	if err = os.WriteFile(filepath.Join(external, "clip.mp4"), []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(external, filepath.Join(store.Root, "8")); err != nil {
		if runtime.GOOS == "windows" && (os.IsPermission(err) || errors.Is(err, syscall.Errno(1314))) {
			t.Log("symlink unavailable without Windows privilege")
			return
		}
		t.Fatal(err)
	}
	assertMissing(8, "/media/8/clip.mp4")
}

func TestOwnershipAndType(t *testing.T) {
	s, err := NewLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Save(1, "video", bytes.NewBufferString("<script>alert(1)</script>")); err == nil {
		t.Fatal("html accepted")
	}
	if s.Exists(1, "/media/1/../../etc/passwd") {
		t.Fatal("traversal")
	}
	if s.Exists(1, "/media/2/file.mp4") {
		t.Fatal("other owner")
	}
}
