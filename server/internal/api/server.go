// Package api: the HTTP server. Its answers are pinned by the parity goldens
// (server/parity), first recorded from the Python server it replaced, so the
// UI, grab, the playlist skill and the taste service can rely on them.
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
	"tubegrab/internal/jobs"
)

// Server holds what every handler needs.
type Server struct {
	P     *config.Paths
	DB    *sql.DB
	Bus   *events.Bus
	Ready func() bool // the library index has been built at least once
	Flush func()      // wait until the index shows every change made so far
	Busy  func() bool // a download is queued or running

	Downloads *jobs.Manager
	Jobs      func() string // download status, as the JSON list /api/jobs and events send
	mux       *http.ServeMux

	libMu    sync.Mutex
	libCache *libCache
}

func New(p *config.Paths, d *sql.DB, bus *events.Bus) *Server {
	s := &Server{P: p, DB: d, Bus: bus, Ready: func() bool { return true }, Jobs: func() string { return "[]" },
		Flush: func() {}, Busy: func() bool { return false }, mux: http.NewServeMux()}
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
		// writes
		"POST /api/progress":                 s.progressPost,
		"POST /api/played":                   s.played,
		"POST /api/playerlog":                s.playerlog,
		"POST /api/favorites":                s.markPost("fav"),
		"POST /api/dislikes":                 s.markPost("dislike"),
		"POST /api/playlists":                s.playlistCreate,
		"PATCH /api/playlists/{pid}":         s.playlistUpdate,
		"DELETE /api/playlists/{pid}":        s.playlistDelete,
		"POST /api/playlists/{pid}/cover":    s.playlistUploadCover,
		"POST /api/files/delete":             s.filesDelete,
		"POST /api/collections/delete":       s.collectionDelete,
		"POST /api/collections/cover":        s.collectionSetCover,
		"POST /api/collections/cover/upload": s.collectionCoverUpload,
		"POST /api/download":                 s.download,
		"GET /api/jobs":                      s.jobsList,
		"POST /api/jobs/{id}/cancel":         s.jobCancel,
		// settings
		"GET /api/settings":            s.settings,
		"POST /api/settings/cookies":   s.cookiesSave,
		"DELETE /api/settings/cookies": s.cookiesRemove,
		// by the filing rules
		"POST /api/move":             s.move,
		"POST /api/collections/edit": s.collectionEdit,
		"POST /api/lyrics/{name...}": s.lyricsRefresh,
		"POST /api/notes/{name...}":  s.noteSet,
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
	if r.Method != http.MethodGet && r.Method != http.MethodHead && !noFlush(r.URL.Path) {
		// Edits are in the index before their answer goes out, so whatever the
		// client fetches next already shows them.
		b := &buffered{header: http.Header{}}
		gzipped(s.mux).ServeHTTP(b, r)
		s.Flush()
		b.send(w)
		return
	}
	gzipped(s.mux).ServeHTTP(w, r)
}

func noFlush(p string) bool {
	for _, pre := range []string{"/api/progress", "/api/download", "/api/jobs", "/api/playlists", "/api/settings", "/api/notes"} {
		if strings.HasPrefix(p, pre) {
			return true
		}
	}
	return false
}

// buffered holds an answer until it may go out.
type buffered struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (b *buffered) Header() http.Header { return b.header }
func (b *buffered) Write(p []byte) (int, error) {
	if b.status == 0 {
		b.status = http.StatusOK
	}
	return b.body.Write(p)
}
func (b *buffered) WriteHeader(status int) {
	if b.status == 0 {
		b.status = status
	}
}
func (b *buffered) send(w http.ResponseWriter) {
	for k, v := range b.header {
		w.Header()[k] = v
	}
	if b.status == 0 {
		b.status = http.StatusOK
	}
	w.WriteHeader(b.status)
	w.Write(b.body.Bytes())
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
