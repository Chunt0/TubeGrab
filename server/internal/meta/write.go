package meta

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"tubegrab/internal/config"
)

// Change is what a write asks the indexer to look at.
type Change struct {
	Walk  bool     `json:"walk"`  // look for changed folders
	Vids  []string `json:"vids"`  // metadata of these ids changed
	Names []string `json:"names"` // these rows need rebuilding
	Dirs  []string `json:"dirs"`  // every row in these folders needs rebuilding
}

// Hooks: what a write tells the rest of the server. Set once at start by main
// (the index and the event bus live in layers above this one).
type Hooks struct {
	Changed func(Change)
	LibBump func() // something every client shows changed
}

var (
	hooks    = Hooks{Changed: func(Change) {}, LibBump: func() {}}
	lastMu   sync.Mutex
	lastJSON = map[string]map[string]any{} // index.json / folders.json as last written, to see what changed
)

func SetHooks(h Hooks) { hooks = h }

// MetaChanged tells the indexer to look again (at these too).
func MetaChanged(c Change) { hooks.Changed(c) }

// LibBump: something clients show changed.
func LibBump() { hooks.LibBump() }

// ForgetLast drops what this server last wrote to index.json and folders.json
// (a download worker wrote them since): the next write compares with the files.
func ForgetLast() {
	lastMu.Lock()
	lastJSON = map[string]map[string]any{}
	lastMu.Unlock()
}

// WriteJSON replaces a .meta JSON file (written whole, then renamed into place)
// and tells the index what it changed, as tubegrab.meta._write_json does. Take
// the meta lock around the read-modify-write.
func WriteJSON(p *config.Paths, path string, v any) error {
	b, err := Encode(v)
	if err != nil {
		return err
	}
	var old map[string]any
	watched := path == p.Index || path == p.Folders
	if watched {
		lastMu.Lock()
		old = lastJSON[path]
		lastMu.Unlock()
		if old == nil {
			old = map[string]any{}
			ReadJSONNumbers(path, &old)
		}
	}
	tmp := path + ".tmp"
	os.Remove(tmp) // (a leftover keeps its mode)
	if err := os.WriteFile(tmp, b, config.FileMode); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	switch {
	case watched:
		now := map[string]any{}
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		dec.Decode(&now)
		lastMu.Lock()
		lastJSON[path] = now
		lastMu.Unlock()
		var changed []string
		for k := range union(old, now) {
			if !sameJSON(old[k], now[k]) {
				changed = append(changed, k)
			}
		}
		if path == p.Index { // files that got (or lost) an id: rebuild their rows
			var names []string
			for _, k := range changed {
				for _, v := range []any{old[k], now[k]} {
					if s, ok := v.(string); ok && s != "" {
						names = append(names, s)
					}
				}
			}
			hooks.Changed(Change{Walk: true, Names: names})
		} else { // names, covers: rebuild those folders
			hooks.Changed(Change{Walk: true, Dirs: changed})
		}
	case path == p.Playlists:
		hooks.LibBump()
	}
	return nil
}

// Encode as tubegrab writes .meta files: indented one space, non-ASCII as is.
func Encode(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", " ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}

func union(a, b map[string]any) map[string]bool {
	out := make(map[string]bool, len(a)+len(b))
	for k := range a {
		out[k] = true
	}
	for k := range b {
		out[k] = true
	}
	return out
}

func sameJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return bytes.Equal(x, y)
}

// Ordered is a JSON object that keeps its key order when written back.
type Ordered []Member

func (o Ordered) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, m := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := json.Marshal(m.Key)
		b.Write(k)
		b.WriteByte(':')
		if len(m.Raw) == 0 {
			b.WriteString("null")
		} else {
			b.Write(m.Raw)
		}
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// Get a member's value ("" key not found → nil).
func (o Ordered) Get(key string) json.RawMessage {
	for _, m := range o {
		if m.Key == key {
			return m.Raw
		}
	}
	return nil
}

// Set a member (added at the end if new).
func (o Ordered) Set(key string, v any) Ordered {
	raw, _ := json.Marshal(v)
	for i, m := range o {
		if m.Key == key {
			o[i].Raw = raw
			return o
		}
	}
	return append(o, Member{key, raw})
}

// Delete a member; false if there was none.
func (o Ordered) Delete(key string) (Ordered, bool) {
	for i, m := range o {
		if m.Key == key {
			return append(o[:i], o[i+1:]...), true
		}
	}
	return o, false
}

// DecodeObject: a JSON object as an ordered map, numbers kept as json.Number.
func DecodeObject(raw json.RawMessage) Ordered {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return Ordered{}
	}
	var out Ordered
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return out
		}
		var v json.RawMessage
		if dec.Decode(&v) != nil {
			return out
		}
		out = append(out, Member{t.(string), v})
	}
	return out
}

// Now: the current time as Python's datetime.now(timezone.utc).isoformat() writes it.
func Now() string {
	t := time.Now().UTC()
	if t.Nanosecond()/1000 == 0 {
		return t.Format("2006-01-02T15:04:05+00:00")
	}
	return t.Format("2006-01-02T15:04:05.000000+00:00")
}

// NewID: n hex digits (uuid4().hex[:n]).
func NewID(n int) string {
	b := make([]byte, (n+1)/2)
	rand.Read(b)
	return hex.EncodeToString(b)[:n]
}

// The fields of yt-dlp's metadata a download keeps (.meta/<id>.json).
var keepFields = []string{"id", "title", "track", "artist", "album", "uploader", "channel", "channel_url",
	"upload_date", "release_year", "duration", "webpage_url", "view_count", "playlist_title", "playlist_id",
	"playlist_index", "chapters"}

// WriteMeta records a video's metadata (the kept fields of info, extra on top,
// what was there before kept where not given). Takes the meta lock.
func WriteMeta(p *config.Paths, info, extra map[string]any) error {
	if err := p.MetaLock.Lock(); err != nil {
		return err
	}
	defer p.MetaLock.Unlock()
	return WriteMetaHeld(p, info, extra)
}

// WriteMetaHeld is WriteMeta for a caller holding the meta lock.
func WriteMetaHeld(p *config.Paths, info, extra map[string]any) error {
	vid := Str(info["id"])
	if vid == "" {
		return nil
	}
	m := map[string]any{}
	for _, k := range keepFields {
		if v, ok := info[k]; ok && v != nil {
			m[k] = v
		}
	}
	if d := Str(info["description"]); d != "" {
		r := []rune(d)
		m["description"] = string(r[:min(5000, len(r))])
	}
	for k, v := range extra {
		if v != nil {
			m[k] = v
		}
	}
	m["fetched_at"] = Now()
	path := filepath.Join(p.Meta, vid+".json")
	old := map[string]any{}
	ReadJSONNumbers(path, &old)
	for k, v := range old {
		if _, ok := m[k]; !ok {
			m[k] = v
		}
	}
	if err := WriteJSON(p, path, m); err != nil {
		return err
	}
	MetaChanged(Change{Vids: []string{vid}})
	return nil
}

// IndexSet records a video's library file (takes the meta lock).
func IndexSet(p *config.Paths, vid, kind, rel string) error {
	if err := p.MetaLock.Lock(); err != nil {
		return err
	}
	defer p.MetaLock.Unlock()
	idx := Index(p)
	idx[vid+":"+kind] = rel
	return WriteJSON(p, p.Index, idx)
}

// IndexMove re-points index entries after a file or folder moved (takes the meta lock).
func IndexMove(p *config.Paths, oldPrefix, newPrefix string) error {
	if err := p.MetaLock.Lock(); err != nil {
		return err
	}
	defer p.MetaLock.Unlock()
	return IndexMoveHeld(p, oldPrefix, newPrefix)
}

// IndexMoveHeld is IndexMove for a caller holding the meta lock.
func IndexMoveHeld(p *config.Paths, oldPrefix, newPrefix string) error {
	idx := Index(p)
	for k, v := range idx {
		if v == oldPrefix || strings.HasPrefix(v, oldPrefix+"/") {
			idx[k] = newPrefix + v[len(oldPrefix):]
		}
	}
	if err := WriteJSON(p, p.Index, idx); err != nil {
		return err
	}
	return moveNoteRefs(p, oldPrefix, newPrefix)
}

// moveNoteRefs: notes on files without a video id are keyed by path ("path:<rel>"),
// so they follow a move here. (Files with an id are keyed by it and need nothing.)
func moveNoteRefs(p *config.Paths, oldPrefix, newPrefix string) error {
	notes := map[string]string{}
	ReadJSON(p.Notes, &notes)
	changed := false
	for k, v := range notes {
		rel, ok := strings.CutPrefix(k, "path:")
		if ok && (rel == oldPrefix || strings.HasPrefix(rel, oldPrefix+"/")) {
			delete(notes, k)
			notes["path:"+newPrefix+rel[len(oldPrefix):]] = v
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return WriteJSON(p, p.Notes, notes)
}

// NoteFolder records a collection's title (if it has none) and link (takes the meta lock).
func NoteFolder(p *config.Paths, key string, title, url any) error {
	if key == "" || (!Truthy(title) && !Truthy(url)) {
		return nil
	}
	if err := p.MetaLock.Lock(); err != nil {
		return err
	}
	defer p.MetaLock.Unlock()
	folders := map[string]map[string]any{}
	ReadJSONNumbers(p.Folders, &folders)
	e := folders[key]
	if e == nil {
		e = map[string]any{}
	}
	if Truthy(title) {
		if _, ok := e["title"]; !ok {
			e["title"] = title
		}
	}
	if Truthy(url) {
		e["url"] = url
	}
	folders[key] = e
	return WriteJSON(p, p.Folders, folders)
}

// Unique: a library name (no extension) that doesn't clobber a different
// video's file of the same kind: "Title", else "Title (2)", "Title (3)"…
func Unique(p *config.Paths, relNoExt, ext, vid string) string {
	owners := IDsByPath(Index(p))
	audio := config.AudioExts[strings.ToLower(ext)]
	candidate := relNoExt
	for n := 2; ; n++ {
		full := filepath.Join(p.Downloads, filepath.FromSlash(candidate))
		matches, _ := filepath.Glob(filepath.Join(filepath.Dir(full), filepath.Base(full)+".*"))
		mine := true
		for _, m := range matches {
			if !config.IsMedia(m) || (Kind(m) == "audio") != audio {
				continue
			}
			if owners[Rel(p, m)] != vid {
				mine = false
				break
			}
		}
		if mine {
			return candidate
		}
		candidate = fmt.Sprintf("%s (%d)", relNoExt, n)
	}
}
