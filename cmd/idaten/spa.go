package main

import (
	"io/fs"
	"net/http"
	"path"
	"strings"

	"idaten/web"
)

// spa serves hashed assets with long caching and falls back to index.html for client-side routes.
func spa() http.Handler {
	dist, _ := fs.Sub(web.Dist, "dist")
	fsrv := http.FileServerFS(dist)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if strings.HasPrefix(p, "api/") || strings.HasPrefix(p, "hooks/") {
			http.Error(w, `{"error":{"code":"not_found","message":"No such endpoint."}}`, 404)
			return
		}
		if st, err := fs.Stat(dist, p); p != "" && err == nil && !st.IsDir() {
			if strings.HasPrefix(p, "assets/") {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
			}
			fsrv.ServeHTTP(w, r)
			return
		}
		if strings.HasPrefix(p, "assets/") {
			http.NotFound(w, r)
			return
		} // never serve HTML for a missing chunk
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, dist, "index.html")
	})
}
