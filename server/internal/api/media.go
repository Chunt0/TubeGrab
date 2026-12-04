package api

import (
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"tubegrab/internal/favorites"
	"tubegrab/internal/files"
	"tubegrab/internal/images"
	"tubegrab/internal/lyrics"
	"tubegrab/internal/meta"
	"tubegrab/internal/playlists"
	"tubegrab/internal/transcripts"
)

// The media types of library files. Fixed here rather than read from the
// system: the NAS container has no /etc/mime.types, which sent .m4a as
// application/octet-stream.
var mediaTypes = map[string]string{
	".mp4": "video/mp4", ".m4v": "video/mp4", ".mkv": "video/x-matroska", ".webm": "video/webm",
	".mov": "video/quicktime", ".avi": "video/x-msvideo",
	".m4a": "audio/mp4", ".mp3": "audio/mpeg", ".opus": "audio/ogg", ".ogg": "audio/ogg",
	".wav": "audio/x-wav", ".flac": "audio/flac",
	".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png", ".webp": "image/webp", ".svg": "image/svg+xml",
}

func typeOf(name string) string {
	if t, ok := mediaTypes[strings.ToLower(filepath.Ext(name))]; ok {
		return t
	}
	return "application/octet-stream"
}

func (s *Server) safe(w http.ResponseWriter, r *http.Request) (string, bool) {
	path, ok := files.SafePath(s.P, r.PathValue("name"), false)
	if !ok {
		writeError(w, http.StatusNotFound, notFound(r.URL.Path))
	}
	return path, ok
}

func (s *Server) transcript(w http.ResponseWriter, r *http.Request) {
	path, ok := s.safe(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"segments": transcripts.For(s.P, meta.VideoID(s.P, path, nil))})
}

func (s *Server) lyrics(w http.ResponseWriter, r *http.Request) {
	path, ok := s.safe(w, r)
	if !ok {
		return
	}
	out := map[string]any{"synced": nil, "plain": nil}
	if vid := meta.VideoID(s.P, path, nil); vid != "" {
		if b, err := os.ReadFile(filepath.Join(s.P.Meta, vid+".lrc")); err == nil {
			out["synced"] = lyrics.ParseLRC(strings.ToValidUTF8(string(b), "�"))
		} else if b, err := os.ReadFile(filepath.Join(s.P.Meta, vid+".lyrics.txt")); err == nil {
			out["plain"] = strings.ToValidUTF8(string(b), "�")
		}
	}
	writeJSON(w, http.StatusOK, out)
}

var rangeRe = regexp.MustCompile(`^bytes=(\d*)-(\d*)$`)

// media streams a library file with HTTP Range support, so seeking works.
func (s *Server) media(w http.ResponseWriter, r *http.Request) {
	path, ok := s.safe(w, r)
	if !ok {
		return
	}
	f, err := os.Open(path)
	if err != nil {
		writeError(w, http.StatusNotFound, "File not found.")
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		serverError(w, err)
		return
	}
	size := st.Size()
	start, end, status := int64(0), size-1, http.StatusOK
	if m := rangeRe.FindStringSubmatch(strings.TrimSpace(r.Header.Get("Range"))); m != nil && (m[1] != "" || m[2] != "") {
		if m[1] != "" { // bytes=start-  /  bytes=start-end
			start = parseBig(m[1])
			if m[2] != "" {
				end = min(parseBig(m[2]), size-1)
			}
		} else { // suffix range: bytes=-N (the last N bytes)
			start = max(size-parseBig(m[2]), 0)
		}
		if start >= size || start > end {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", size))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		status = http.StatusPartialContent
	}
	length := end - start + 1
	h := w.Header()
	h.Set("Content-Type", typeOf(path))
	h.Set("Content-Length", strconv.FormatInt(length, 10))
	if status == http.StatusPartialContent {
		h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, size))
	}
	h.Set("Cache-Control", "no-cache")
	h.Set("Accept-Ranges", "bytes")
	h.Set("Content-Disposition", "inline")
	w.WriteHeader(status)
	if r.Method == http.MethodHead || length <= 0 {
		return
	}
	if _, err := f.Seek(start, io.SeekStart); err == nil {
		io.CopyN(w, f, length) // sendfile where the connection allows it
	}
}

// parseBig: a byte offset; one too big to parse is past any file's end.
func parseBig(s string) int64 {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return math.MaxInt64 / 2
	}
	return n
}

// thumb: YouTube's thumbnail if we have it, else embedded art or a poster frame.
func (s *Server) thumb(w http.ResponseWriter, r *http.Request) {
	path, ok := s.safe(w, r)
	if !ok {
		return
	}
	src := images.Thumb(s.P, path, r.URL.Query().Get("own") != "")
	if src == "" {
		name := "placeholder.svg"
		if meta.Kind(path) == "audio" {
			name = "placeholder-audio.svg"
		}
		w.Header().Set("Cache-Control", "public, max-age=3600")
		s.sendFile(w, r, filepath.Join(s.P.Base, "static", name), "image/svg+xml")
		return
	}
	maxAge := 86400
	if r.URL.Query().Get("v") != "" {
		maxAge = 31536000
	}
	s.sendImage(w, r, src, maxAge, "")
}

// sendImage: an image, grid-sized unless ?full=1. Versioned URLs (?v=…) never
// change, so browsers keep them for a year without asking again.
func (s *Server) sendImage(w http.ResponseWriter, r *http.Request, src string, maxAge int, ctype string) {
	out := src
	if r.URL.Query().Get("full") == "" {
		out = images.Small(s.P, src)
	}
	if out != src {
		ctype = "image/jpeg"
	}
	cc := fmt.Sprintf("public, max-age=%d", maxAge)
	if maxAge >= 31536000 {
		cc += ", immutable"
	}
	w.Header().Set("Cache-Control", cc)
	s.sendFile(w, r, out, ctype)
}

func (s *Server) sendFile(w http.ResponseWriter, r *http.Request, path, ctype string) {
	f, err := os.Open(path)
	if err != nil {
		writeError(w, http.StatusNotFound, "Not found.")
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		serverError(w, err)
		return
	}
	if ctype == "" {
		ctype = typeOf(path)
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Disposition", "inline; filename="+filepath.Base(path))
	http.ServeContent(w, r, "", st.ModTime(), f)
}

var (
	playlistID = regexp.MustCompile(`^[0-9a-f]{10}$`)
	coverName  = regexp.MustCompile(`^[0-9a-f]{10}\.jpg$`)
)

func (s *Server) collectionCover(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	path := filepath.Join(s.P.Covers, name)
	if st, err := os.Stat(path); !coverName.MatchString(name) || err != nil || !st.Mode().IsRegular() {
		writeError(w, http.StatusNotFound, "Not found.")
		return
	}
	s.sendImage(w, r, path, 31536000, "image/jpeg") // names are unique per upload
}

func (s *Server) playlistCover(w http.ResponseWriter, r *http.Request) {
	pid := r.PathValue("pid")
	path := filepath.Join(s.P.PLCovers, pid+".jpg")
	if _, err := os.Stat(path); !playlistID.MatchString(pid) || err != nil {
		writeError(w, http.StatusNotFound, "Not found.")
		return
	}
	maxAge := 86400
	if r.URL.Query().Get("v") != "" {
		maxAge = 31536000
	}
	s.sendImage(w, r, path, maxAge, "image/jpeg")
}

func (s *Server) playlists(w http.ResponseWriter, r *http.Request) {
	list, err := playlists.List(r.Context(), s.P, s.DB)
	if err != nil {
		serverError(w, err)
		return
	}
	cachedJSON(w, r, jsonBytes(map[string]any{"playlists": list}), "", nil)
}

func (s *Server) playlist(w http.ResponseWriter, r *http.Request) {
	pid := r.PathValue("pid")
	pl := playlists.Get(s.P, pid)
	if pl == nil {
		writeError(w, http.StatusNotFound, "Playlist not found.")
		return
	}
	out, err := playlists.MakeOut(r.Context(), s.P, s.DB, pid, pl, meta.Index(s.P), true, false)
	if err != nil {
		serverError(w, err)
		return
	}
	cachedJSON(w, r, jsonBytes(map[string]any{"playlist": out}), "", nil)
}

func (s *Server) marked(mark string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cachedJSON(w, r, jsonBytes(favorites.Marked(s.P, mark)), "", nil)
	}
}

// progress: resume positions and watched flags, by library name (only items that have one).
func (s *Server) progress(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.QueryContext(r.Context(), "SELECT f.name, p.pos, p.watched FROM progress p JOIN files f ON f.ref=p.ref "+
		"WHERE p.pos>0 OR p.watched=1")
	if err != nil {
		serverError(w, err)
		return
	}
	defer rows.Close()
	type entry struct {
		Pos     float64 `json:"pos"`
		Watched bool    `json:"watched"`
	}
	out := map[string]entry{}
	for rows.Next() {
		var name string
		var e entry
		var watched int64
		rows.Scan(&name, &e.Pos, &watched)
		e.Watched = watched != 0
		out[name] = e
	}
	cachedJSON(w, r, jsonBytes(out), "", nil)
}
