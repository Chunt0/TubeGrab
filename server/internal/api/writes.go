package api

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"

	"tubegrab/internal/favorites"
	"tubegrab/internal/files"
	"tubegrab/internal/images"
	"tubegrab/internal/meta"
	"tubegrab/internal/playlists"
	"tubegrab/internal/transcripts"
)

const maxBody = 25 << 20 // playlist and album picture uploads

// body: the request's JSON object, whatever its Content-Type (sendBeacon sends
// text/plain); {} if it isn't one (Flask's get_json(force=True, silent=True) or {}).
func body(r *http.Request) map[string]any {
	b, _ := io.ReadAll(http.MaxBytesReader(nil, r.Body, maxBody))
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return map[string]any{}
	}
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func (s *Server) lockMeta(w http.ResponseWriter) bool {
	if err := s.P.MetaLock.Lock(); err != nil {
		serverError(w, err)
		return false
	}
	return true
}

// pyFloat: Python's float() of a JSON value (false where float() raises).
func pyFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case json.Number:
		f, err := x.Float64()
		return f, err == nil || strings.Contains(err.Error(), "range")
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	case string:
		t := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(x), "_", ""))
		switch strings.TrimLeft(t, "+-") {
		case "inf", "infinity", "nan":
			return math.Inf(1), true // (refused below as not finite)
		}
		f, err := strconv.ParseFloat(t, 64)
		return f, err == nil
	}
	return 0, false
}

// progressPost: where you are in an item, or that you watched it.
func (s *Server) progressPost(w http.ResponseWriter, r *http.Request) {
	data := body(r)
	name, _ := data["name"].(string)
	path, ok := files.SafePath(s.P, name, false)
	if !ok {
		writeError(w, http.StatusNotFound, "File not found.")
		return
	}
	ref := playlists.Ref(s.P, path, nil)
	if !s.lockMeta(w) {
		return
	}
	prog := map[string]map[string]any{}
	meta.ReadJSONNumbers(s.P.Progress, &prog)
	entry := prog[ref]
	if entry == nil {
		entry = map[string]any{}
	}
	if v, has := data["pos"]; has {
		pos, ok := pyFloat(v)
		if !ok || math.IsInf(pos, 0) || math.IsNaN(pos) { // (Infinity would make progress.json unreadable to the UI)
			s.P.MetaLock.Unlock()
			writeError(w, http.StatusBadRequest, "Bad position.")
			return
		}
		entry["pos"] = math.Max(0, transcripts.Round(pos, 1))
	}
	if v, has := data["watched"]; has {
		entry["watched"] = meta.Truthy(v)
		if meta.Truthy(v) {
			entry["pos"] = 0.0
		}
	}
	entry["at"] = meta.Now()
	prog[ref] = entry
	err := meta.WriteJSON(s.P, s.P.Progress, prog)
	s.P.MetaLock.Unlock()
	if err != nil {
		serverError(w, err)
		return
	}
	pos := 0.0
	if f := meta.Float(entry["pos"]); f != nil {
		pos = *f
	} else if f, ok := entry["pos"].(float64); ok {
		pos = f
	}
	watched := meta.Truthy(entry["watched"])
	var old int64
	hadOld := s.DB.QueryRow("SELECT watched FROM progress WHERE ref=?", ref).Scan(&old) == nil
	w01 := 0
	if watched {
		w01 = 1
	}
	s.DB.Exec("INSERT OR REPLACE INTO progress VALUES(?,?,?)", ref, pos, w01)
	s.Bus.Publish("progress", map[string]any{"name": meta.Rel(s.P, path), "pos": pos, "watched": watched})
	if (hadOld && old != 0) != watched {
		s.Bus.LibBump() // watched counts on collection cards
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// played: the player heard enough of an item to count it as played once more.
func (s *Server) played(w http.ResponseWriter, r *http.Request) {
	data := body(r)
	name, _ := data["name"].(string)
	path, ok := files.SafePath(s.P, name, false)
	if !ok {
		writeError(w, http.StatusNotFound, "File not found.")
		return
	}
	ref := playlists.Ref(s.P, path, nil)
	if !s.lockMeta(w) {
		return
	}
	plays := map[string]map[string]any{}
	meta.ReadJSONNumbers(s.P.Plays, &plays)
	n := int64(0)
	if f := meta.Float(plays[ref]["n"]); f != nil {
		n = int64(*f)
	}
	entry := map[string]any{"n": n + 1, "last": meta.Now()}
	plays[ref] = entry
	err := meta.WriteJSON(s.P, s.P.Plays, plays)
	s.P.MetaLock.Unlock()
	if err != nil {
		serverError(w, err)
		return
	}
	s.DB.Exec("INSERT OR REPLACE INTO plays VALUES(?,?,?)", ref, n+1, entry["last"])
	writeJSON(w, http.StatusOK, map[string]any{"plays": n + 1})
}

var (
	browserRe = regexp.MustCompile(`(Chrome|Firefox|Version)/(\d+)`)
	controls  = regexp.MustCompile(`[\x00-\x1f\x7f]+`)
)

// device: "Android Chrome/131", "iPhone Safari"…: enough to tell phones apart in the log.
func device(ua string) string {
	osName := "?"
	for _, n := range []string{"Android", "iPhone", "iPad", "Mac", "Windows", "Linux"} {
		if strings.Contains(ua, n) {
			osName = n
			break
		}
	}
	m := browserRe.FindStringSubmatch(ua)
	switch {
	case m == nil:
		return osName + " ?"
	case m[1] == "Version":
		return osName + " Safari/" + m[2]
	}
	return osName + " " + m[1] + "/" + m[2]
}

// playerlog: one line from the player (track changes with the screen locked,
// refused plays, media errors), for the server log: phones have no console.
func (s *Server) playerlog(w http.ResponseWriter, r *http.Request) {
	data := body(r)
	clean := func(v any) string {
		t := ""
		if meta.Truthy(v) {
			t = playlists.PyStr(v)
		}
		return cut(controls.ReplaceAllString(t, " "), 300)
	}
	line := fmt.Sprintf("[player] %s: %s %s", device(r.Header.Get("User-Agent")), clean(data["event"]), clean(data["detail"]))
	os.Stdout.WriteString(strings.TrimRight(line, " \t\n") + "\n") // one write, so two reports never share a line
	w.WriteHeader(http.StatusNoContent)
}

func cut(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

// The playlists file, in order, for an edit (the lock held).
func (s *Server) playlistsFile() meta.Ordered {
	b, err := os.ReadFile(s.P.Playlists)
	if err != nil {
		return meta.Ordered{}
	}
	return meta.DecodeObject(b)
}

func decodeMap(raw json.RawMessage) map[string]any {
	m := map[string]any{}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	dec.Decode(&m)
	return m
}

func (s *Server) playlistAnswer(w http.ResponseWriter, r *http.Request, pid string, pl map[string]any) {
	out, err := playlists.MakeOut(r.Context(), s.P, s.DB, pid, playlists.Parse(pl), meta.Index(s.P), false, true)
	if err != nil {
		serverError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"playlist": out})
}

func (s *Server) playlistCreate(w http.ResponseWriter, r *http.Request) {
	data := body(r)
	pl := map[string]any{"items": []string{}, "cover": nil, "created": meta.Now()}
	refs, ok := playlists.Refs(s.P, meta.Or(data["items"], []any{}))
	if !ok {
		writeError(w, http.StatusBadRequest, "Some items weren't found.")
		return
	}
	given := map[string]any{"title": data["title"]}
	for _, k := range []string{"description", "notes", "song_notes"} {
		if v, has := data[k]; has {
			given[k] = v
		}
	}
	if msg := playlists.SetText(s.P, given, pl); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	pl["items"], pl["updated"] = refs, meta.Now()
	pid := meta.NewID(10)
	if !s.lockMeta(w) {
		return
	}
	err := meta.WriteJSON(s.P, s.P.Playlists, s.playlistsFile().Set(pid, pl))
	s.P.MetaLock.Unlock()
	if err != nil {
		serverError(w, err)
		return
	}
	s.playlistAnswer(w, r, pid, pl)
}

// playlistUpdate: any of title, description, notes, song_notes ({name: note},
// merged), items (the full ordered list of names), cover_item (a name, or null
// for the automatic cover).
func (s *Server) playlistUpdate(w http.ResponseWriter, r *http.Request) {
	data, pid := body(r), r.PathValue("pid")
	if !s.lockMeta(w) {
		return
	}
	defer s.P.MetaLock.Unlock()
	pls := s.playlistsFile()
	raw := pls.Get(pid)
	if raw == nil {
		writeError(w, http.StatusNotFound, "Playlist not found.")
		return
	}
	pl := decodeMap(raw)
	if msg := playlists.SetText(s.P, data, pl); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if items, has := data["items"]; has {
		refs, ok := playlists.Refs(s.P, items)
		if !ok {
			writeError(w, http.StatusBadRequest, "Some items weren't found.")
			return
		}
		pl["items"] = refs
		if notes, ok := pl["song_notes"].(map[string]any); ok && len(notes) > 0 { // a song taken out takes its note with it
			keep := map[string]any{}
			in := map[string]bool{}
			for _, ref := range refs {
				in[ref] = true
			}
			for ref, t := range notes {
				if in[ref] {
					keep[ref] = t
				}
			}
			pl["song_notes"] = keep
		}
	}
	if item, has := data["cover_item"]; has {
		if item == nil {
			pl["cover"] = nil
		} else {
			refs, ok := playlists.Refs(s.P, []any{item})
			if !ok || len(refs) == 0 {
				writeError(w, http.StatusBadRequest, "That item wasn't found.")
				return
			}
			pl["cover"] = map[string]any{"item": refs[0]}
		}
		os.Remove(playlists.CoverFile(s.P, pid))
	}
	pl["updated"] = meta.Now()
	if err := meta.WriteJSON(s.P, s.P.Playlists, pls.Set(pid, pl)); err != nil {
		serverError(w, err)
		return
	}
	s.playlistAnswer(w, r, pid, pl)
}

// playlistDelete deletes the playlist only, never the files in it.
func (s *Server) playlistDelete(w http.ResponseWriter, r *http.Request) {
	pid := r.PathValue("pid")
	if !s.lockMeta(w) {
		return
	}
	pls, found := s.playlistsFile().Delete(pid)
	var err error
	if found {
		err = meta.WriteJSON(s.P, s.P.Playlists, pls)
	}
	s.P.MetaLock.Unlock()
	if !found {
		writeError(w, http.StatusNotFound, "Playlist not found.")
		return
	}
	if err != nil {
		serverError(w, err)
		return
	}
	os.Remove(playlists.CoverFile(s.P, pid))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// upload: the "file" part of a multipart upload (false: none was chosen).
func upload(w http.ResponseWriter, r *http.Request) (io.ReadCloser, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	f, hdr, err := r.FormFile("file")
	if err != nil || hdr.Filename == "" {
		return nil, false
	}
	return f, true
}

// playlistUploadCover: a picture, cropped square and stored as a JPEG.
func (s *Server) playlistUploadCover(w http.ResponseWriter, r *http.Request) {
	pid := r.PathValue("pid")
	if playlists.Get(s.P, pid) == nil {
		writeError(w, http.StatusNotFound, "Playlist not found.")
		return
	}
	f, ok := upload(w, r)
	if !ok {
		writeError(w, http.StatusBadRequest, "Choose an image file.")
		return
	}
	defer f.Close()
	if !images.SavePicture(f, playlists.CoverFile(s.P, pid), false) {
		writeError(w, http.StatusBadRequest, images.BadPicture)
		return
	}
	if !s.lockMeta(w) {
		return
	}
	pls := s.playlistsFile()
	var pl map[string]any
	if raw := pls.Get(pid); raw != nil {
		pl = decodeMap(raw)
		pl["cover"] = map[string]any{"upload": meta.NewID(8)}
		pl["updated"] = meta.Now()
		if err := meta.WriteJSON(s.P, s.P.Playlists, pls.Set(pid, pl)); err != nil {
			s.P.MetaLock.Unlock()
			serverError(w, err)
			return
		}
	}
	s.P.MetaLock.Unlock()
	if pl == nil {
		writeError(w, http.StatusNotFound, "Playlist not found.")
		return
	}
	s.playlistAnswer(w, r, pid, pl)
}

func (s *Server) markPost(mark string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data := body(r)
		kind, _ := data["kind"].(string)
		on := true
		if v, has := data["on"]; has {
			on = meta.Truthy(v)
		}
		if msg := favorites.SetMark(s.P, mark, kind, data["id"], on); msg != "" {
			writeError(w, http.StatusBadRequest, msg)
			return
		}
		writeJSON(w, http.StatusOK, favorites.Marked(s.P, mark))
	}
}

func truthy(v any) bool { return meta.Truthy(v) }
