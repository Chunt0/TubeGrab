package api

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"tubegrab/internal/files"
	"tubegrab/internal/images"
	"tubegrab/internal/meta"
	"tubegrab/internal/playlists"
	"tubegrab/internal/python"
)

// filesDelete deletes one library file.
func (s *Server) filesDelete(w http.ResponseWriter, r *http.Request) {
	name, _ := body(r)["name"].(string)
	target, ok := files.SafePath(s.P, name, false)
	if !ok {
		writeError(w, http.StatusNotFound, "File not found.")
		return
	}
	if err := s.deleteMedia(target); err != nil {
		serverError(w, err)
		return
	}
	s.afterDelete()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// deleteMedia deletes one library file and its index entry, and its metadata
// once no copy of the video is left.
func (s *Server) deleteMedia(target string) error {
	rel := meta.Rel(s.P, target)
	vid := meta.VideoID(s.P, target, nil)
	if err := os.Remove(target); err != nil {
		return err
	}
	meta.PruneEmptyDirs(s.P, filepath.Dir(target))
	if err := s.P.MetaLock.Lock(); err != nil {
		return err
	}
	idx := meta.Index(s.P)
	for k, v := range idx {
		if v == rel {
			delete(idx, k)
		}
	}
	err := meta.WriteJSON(s.P, s.P.Index, idx)
	s.P.MetaLock.Unlock()
	if err != nil {
		return err
	}
	if vid != "" {
		for k := range idx {
			if strings.HasPrefix(k, vid+":") {
				return nil
			}
		}
		left, _ := filepath.Glob(filepath.Join(s.P.Meta, globEscape(vid)+".*"))
		for _, f := range left {
			os.Remove(f)
		}
	}
	return nil
}

func globEscape(s string) string {
	return strings.NewReplacer(`*`, `\*`, `?`, `\?`, `[`, `\[`, `\`, `\\`).Replace(s)
}

// afterDelete forgets playlist items and folder records of what is gone.
func (s *Server) afterDelete() {
	if s.P.MetaLock.Lock() != nil {
		return
	}
	defer s.P.MetaLock.Unlock()
	playlists.DropMissing(s.P)
	meta.ForgetGoneFolders(s.P)
}

// collectionDelete deletes an album, channel or downloaded playlist folder and
// every file in it. (Your own playlists are different: deleting one never
// touches files.)
func (s *Server) collectionDelete(w http.ResponseWriter, r *http.Request) {
	key, _ := body(r)["key"].(string)
	folder, ok := files.SafePath(s.P, key, true)
	if !ok {
		writeError(w, http.StatusNotFound, "Collection not found.")
		return
	}
	parts := strings.Split(meta.Rel(s.P, folder), "/")
	need := 2
	if parts[0] == "Music" {
		need = 3 // an album, never a whole artist
	}
	if folder == s.P.Downloads || len(parts) < need {
		writeError(w, http.StatusBadRequest, "That folder can't be deleted here.")
		return
	}
	if s.Busy() {
		writeError(w, http.StatusConflict, "Wait for downloads to finish first.")
		return
	}
	var media []string
	filepath.WalkDir(folder, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Type().IsRegular() && isMediaFile(path) {
			media = append(media, path)
		}
		return nil
	})
	sort.Sort(sort.Reverse(sort.StringSlice(media)))
	count := 0
	for _, p := range media {
		if s.deleteMedia(p) == nil {
			count++
		}
	}
	if _, err := os.Stat(folder); err == nil { // leftovers (partial downloads, stray files) go too
		os.RemoveAll(folder)
		meta.PruneEmptyDirs(s.P, filepath.Dir(folder))
	}
	s.afterDelete()
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": count})
}

func isMediaFile(p string) bool { return files.IsMediaName(filepath.Base(p)) }

// collectionSetCover: one item's thumbnail as the collection's cover; for albums it
// is also shown for, and embedded into, every track.
func (s *Server) collectionSetCover(w http.ResponseWriter, r *http.Request) {
	data := body(r)
	key, _ := data["key"].(string)
	name, _ := data["name"].(string)
	folder, okF := files.SafePath(s.P, key, true)
	item, okI := files.SafePath(s.P, name, false)
	if !okF || !okI || filepath.Dir(item) != folder {
		writeError(w, http.StatusNotFound, "That item isn't in this collection.")
		return
	}
	vid := meta.VideoID(s.P, item, nil)
	art := meta.MetaThumb(s.P, vid)
	if art == "" {
		writeError(w, http.StatusBadRequest, "That item has no thumbnail to use.")
		return
	}
	k := meta.Rel(s.P, folder)
	old, err := s.setFolderCover(k, func(e map[string]any) string {
		e["cover"] = vid
		old, _ := e["cover_file"].(string)
		delete(e, "cover_file")
		return old
	})
	if err != nil {
		serverError(w, err)
		return
	}
	if old != "" {
		os.Remove(filepath.Join(s.P.Covers, old))
	}
	if strings.ToLower(filepath.Ext(art)) == ".jpg" {
		s.embedCover(folder, art)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// setFolderCover edits a collection's folder record under the lock; edit
// returns the cover file it replaced, if any.
func (s *Server) setFolderCover(key string, edit func(map[string]any) string) (string, error) {
	if err := s.P.MetaLock.Lock(); err != nil {
		return "", err
	}
	defer s.P.MetaLock.Unlock()
	folders := map[string]map[string]any{}
	meta.ReadJSONNumbers(s.P.Folders, &folders)
	entry := folders[key]
	if entry == nil {
		entry = map[string]any{}
	}
	old := edit(entry)
	folders[key] = entry
	return old, meta.WriteJSON(s.P, s.P.Folders, folders)
}

// embedCover writes the cover into every song of an album (tags are written
// by the Python helper, with mutagen).
func (s *Server) embedCover(folder, jpg string) {
	entries, _ := os.ReadDir(folder)
	var songs []string
	for _, e := range entries {
		if e.Type().IsRegular() && meta.Kind(e.Name()) == "audio" && files.IsMediaName(e.Name()) {
			songs = append(songs, meta.Rel(s.P, filepath.Join(folder, e.Name())))
		}
	}
	if len(songs) == 0 {
		return
	}
	if _, err := python.Run(s.P, "tubegrab.tools", map[string]any{"do": "embed_cover", "files": songs, "jpg": jpg}); err != nil {
		logf("embedding the cover in %s: %v", meta.Rel(s.P, folder), err)
	}
}

// collectionCoverUpload: your own picture as a collection's cover (albums:
// square, also shown for and embedded into every track; channels and
// playlists: 16:9).
func (s *Server) collectionCoverUpload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	folder, ok := files.SafePath(s.P, r.FormValue("key"), true)
	if !ok || folder == s.P.Downloads {
		writeError(w, http.StatusNotFound, "Collection not found.")
		return
	}
	f, ok := upload(w, r)
	if !ok {
		writeError(w, http.StatusBadRequest, "Choose an image file.")
		return
	}
	defer f.Close()
	key := meta.Rel(s.P, folder)
	name := meta.NewID(10) + ".jpg"
	if !images.SavePicture(f, filepath.Join(s.P.Covers, name), files.CollectionInfo(key).Section != "Music") {
		writeError(w, http.StatusBadRequest, images.BadPicture)
		return
	}
	old, err := s.setFolderCover(key, func(e map[string]any) string {
		old, _ := e["cover_file"].(string)
		e["cover_file"] = name
		return old
	})
	if err != nil {
		serverError(w, err)
		return
	}
	if old != "" {
		os.Remove(filepath.Join(s.P.Covers, old))
	}
	s.embedCover(folder, filepath.Join(s.P.Covers, name))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// The filing rules (naming, MusicBrainz albums, tags) live in Python once, for
// downloads and these alike: moves, collection edits and lyrics lookups are
// answered by the helper (python -m tubegrab.tools).

func (s *Server) move(w http.ResponseWriter, r *http.Request) {
	s.askPython(w, map[string]any{"do": "move", "body": jsonBody(r)})
}

func (s *Server) collectionEdit(w http.ResponseWriter, r *http.Request) {
	s.askPython(w, map[string]any{"do": "edit", "body": jsonBody(r)})
}

func (s *Server) lyricsRefresh(w http.ResponseWriter, r *http.Request) {
	s.askPython(w, map[string]any{"do": "lyrics", "name": r.PathValue("name")})
}

// jsonBody: the request's JSON value, whatever it is (the helper takes {} for
// anything but an object), nil if it isn't JSON.
func jsonBody(r *http.Request) any {
	b, _ := io.ReadAll(http.MaxBytesReader(nil, r.Body, maxBody))
	var v any
	if json.Unmarshal(b, &v) != nil {
		return nil
	}
	return v
}

func (s *Server) askPython(w http.ResponseWriter, req map[string]any) {
	msgs, err := python.Run(s.P, "tubegrab.tools", req)
	for _, m := range msgs {
		raw, ok := m["answer"]
		if !ok {
			continue
		}
		var a struct {
			Status int             `json:"status"`
			Body   json.RawMessage `json:"body"`
		}
		if json.Unmarshal(raw, &a) == nil && a.Status != 0 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(a.Status)
			w.Write(a.Body)
			return
		}
	}
	if err == nil {
		err = io.ErrUnexpectedEOF
	}
	serverError(w, err)
}
