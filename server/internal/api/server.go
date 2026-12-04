// Package api: the HTTP server. Routes answer exactly as the Python server's
// did (tubegrab/api/), so the UI, bin/grab, the playlist skill and the taste
// service don't notice the switch.
package api

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"

	"tubegrab/internal/config"
	"tubegrab/internal/events"
)

// Server holds what every handler needs.
type Server struct {
	P     *config.Paths
	DB    *sql.DB
	Bus   *events.Bus
	Ready func() bool   // the library index has been built at least once
	Jobs  func() string // download status, as the JSON list /api/jobs and events send
	mux   *http.ServeMux

	libMu    sync.Mutex
	libCache *libCache
}

func New(p *config.Paths, d *sql.DB, bus *events.Bus) *Server {
	s := &Server{P: p, DB: d, Bus: bus, Ready: func() bool { return true }, Jobs: func() string { return "[]" },
		mux: http.NewServeMux()}
	routes := map[string]http.HandlerFunc{
		"GET /": s.spa,
		// library
		"GET /api/library":         s.library,
		"GET /api/files":           s.files,
		"GET /api/watch/{name...}": s.watch,
		"GET /api/random":          s.random,
		"GET /api/events":          s.events,
		"GET /api/search":          s.search,
		// media
		"GET /api/transcript/{name...}": s.transcript,
		"GET /api/lyrics/{name...}":     s.lyrics,
		"GET /media/{name...}":          s.media,
		"GET /thumb/{name...}":          s.thumb,
		"GET /collection-cover/{name}":  s.collectionCover,
		// playlists, favorites, progress
		"GET /api/playlists":        s.playlists,
		"GET /api/playlists/{pid}":  s.playlist,
		"GET /playlist-cover/{pid}": s.playlistCover,
		"GET /api/favorites":        s.marked("fav"),
		"GET /api/dislikes":         s.marked("dislike"),
		"GET /api/progress":         s.progress,
	}
	for pattern, h := range routes {
		s.mux.HandleFunc(pattern, h)
	}
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if p := r.URL.Path; p != "/" && path.Clean(p) != strings.TrimSuffix(p, "/") {
		// ServeMux would redirect "/media/../x" to "/x"; a library name never holds
		// "..", "." or "//", so it is simply not found (as the Python server answers).
		writeError(w, http.StatusNotFound, notFound(p))
		return
	}
	gzipped(s.mux).ServeHTTP(w, r)
}

// notFound: the message for a path that names no file.
func notFound(p string) string {
	for _, pre := range []string{"/media/", "/thumb/", "/api/watch/", "/api/transcript/", "/api/lyrics/"} {
		if strings.HasPrefix(p, pre) && len(p) > len(pre) {
			return "File not found."
		}
	}
	return "Not found."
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

// jsonBytes: compact JSON, without escaping <, > and & (as Python's json.dumps).
func jsonBytes(v any) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return []byte(`{"error":"Couldn't encode the answer."}`)
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n"))
}

// writeJSON answers with v as JSON.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(jsonBytes(v))
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// serverError: a failure of ours (the database…); logged, and a plain answer.
func serverError(w http.ResponseWriter, err error) {
	logf("request failed: %v", err)
	writeError(w, http.StatusInternalServerError, "Something went wrong on the server.")
}
