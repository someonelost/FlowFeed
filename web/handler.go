package web

import (
	"io/fs"
	"net/http"
	"path"
	"strings"
)

func Handler() http.Handler {
	files := http.FileServerFS(Files)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.Trim(r.URL.Path, "/")
		if strings.HasPrefix(name, "api/") || name == "api" || strings.HasPrefix(name, "media/") {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"接口或资源不存在。"}}`))
			return
		}
		if name != "" && !fs.ValidPath(name) {
			http.NotFound(w, r)
			return
		}
		if name != "" {
			if info, err := fs.Stat(Files, name); err == nil && !info.IsDir() {
				if strings.HasPrefix(name, "assets/") {
					w.Header().Set("Cache-Control", "public,max-age=31536000,immutable")
				} else {
					w.Header().Set("Cache-Control", "no-cache")
				}
				files.ServeHTTP(w, r)
				return
			}
			if strings.HasPrefix(name, "assets/") || path.Ext(name) != "" {
				http.NotFound(w, r)
				return
			}
		}
		w.Header().Set("Cache-Control", "no-cache")
		clone := r.Clone(r.Context())
		url := *r.URL
		url.Path = "/"
		clone.URL = &url
		files.ServeHTTP(w, clone)
	})
}
