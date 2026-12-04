// Package api: the HTTP server. Routes answer exactly as the Python server's
// did (tubegrab/api/), so the UI, bin/grab, the playlist skill and the taste
// service don't notice the switch.
package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"tubegrab/internal/config"
)

// Server holds what every handler needs.
type Server struct {
	P   *config.Paths
	DB  *sql.DB
	mux *http.ServeMux
}

func New(p *config.Paths, d *sql.DB) *Server {
	s := &Server{P: p, DB: d, mux: http.NewServeMux()}
	s.mux.HandleFunc("GET /", s.spa)
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	gzipped(s.mux).ServeHTTP(w, r)
}

// Paths the UI never owns: unknown ones under these are 404s, not the app.
var notUI = []string{"api/", "media/", "thumb/", "playlist-cover/", "collection-cover/"}

// spa serves the built React app; unknown paths fall back to index.html.
func (s *Server) spa(w http.ResponseWriter, r *http.Request) {
	rel := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/") // Clean of a rooted path drops any ".."
	for _, pre := range notUI {
		if strings.HasPrefix(rel+"/", pre) || strings.HasPrefix(rel, pre) {
			writeError(w, http.StatusNotFound, "Not found.")
			return
		}
	}
	index := filepath.Join(s.P.WebDist, "index.html")
	if _, err := os.Stat(index); err != nil {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		w.Write([]byte("UI is not built yet. Run ./run.sh (or `cd web && bun run build`)."))
		return
	}
	if rel != "" {
		full := filepath.Join(s.P.WebDist, filepath.FromSlash(rel))
		if st, err := os.Stat(full); err == nil && st.Mode().IsRegular() {
			if strings.HasPrefix(rel, "assets/") { // content-hashed names: cache for a year
				w.Header().Set("Cache-Control", "public, max-age=31536000")
			} else {
				w.Header().Set("Cache-Control", "no-cache")
			}
			http.ServeFile(w, r, full)
			return
		}
	}
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFile(w, r, index)
}

// writeJSON answers with v as JSON.
func writeJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(b)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
