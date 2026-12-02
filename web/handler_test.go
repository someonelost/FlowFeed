package web

import (
	"bytes"
	"io/fs"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestEveryProductionArtifactIsEmbeddedAndServed(t *testing.T) {
	disk := os.DirFS("dist")
	h := Handler()
	err := fs.WalkDir(disk, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		want, err := fs.ReadFile(disk, name)
		if err != nil {
			return err
		}
		got, err := fs.ReadFile(Files, name)
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("production artifact %s not embedded intact: %v", name, err)
		}
		w := httptest.NewRecorder()
		requestPath := "/" + name
		if name == "index.html" {
			requestPath = "/"
		}
		h.ServeHTTP(w, httptest.NewRequest("GET", requestPath, nil))
		if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), want) {
			t.Errorf("production artifact %s: status %d or content mismatch", name, w.Code)
		}
		if strings.HasSuffix(name, ".js") && !strings.Contains(w.Header().Get("Content-Type"), "javascript") {
			t.Errorf("production script %s has wrong MIME: %s", name, w.Header().Get("Content-Type"))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestVueRoutesAndUnknownAssetsDoNotBecomeFalseSuccesses(t *testing.T) {
	h := Handler()
	for _, test := range []struct {
		path   string
		status int
	}{{"/", 200}, {"/users/15", 200}, {"/messages/17", 200}, {"/settings", 200}, {"/assets/missing.js", 404}, {"/api/v1/missing", 404}, {"/media/7/missing.mp4", 404}} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", test.path, nil))
		if w.Code != test.status {
			t.Fatalf("%s: %d", test.path, w.Code)
		}
		if test.status == 200 && !strings.Contains(w.Body.String(), `id="app"`) {
			t.Fatalf("%s missing app mount", test.path)
		}
		if strings.HasPrefix(test.path, "/api/") && !strings.Contains(w.Header().Get("Content-Type"), "application/json") {
			t.Fatal("unknown API received HTML")
		}
	}
}
