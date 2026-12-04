package playlists

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"tubegrab/internal/config"
	"tubegrab/internal/files"
	"tubegrab/internal/meta"
)

// Ref: a library file's playlist reference: "<id>:<kind>", or "path:<rel>"
// for a file without an id.
func Ref(p *config.Paths, abs string, byPath map[string]string) string {
	if vid := meta.VideoID(p, abs, byPath); vid != "" {
		return vid + ":" + meta.Kind(abs)
	}
	return "path:" + meta.Rel(p, abs)
}

// Refs: library names from a client → unique references (false if malformed
// or any isn't a library file).
func Refs(p *config.Paths, names any) ([]string, bool) {
	list, ok := names.([]any)
	if !ok {
		return nil, false
	}
	byPath := meta.IDsByPath(meta.Index(p))
	refs := []string{}
	seen := map[string]bool{}
	for _, n := range list {
		s, ok := n.(string)
		if !ok {
			return nil, false
		}
		abs, ok := files.SafePath(p, s, false)
		if !ok {
			return nil, false
		}
		if ref := Ref(p, abs, byPath); !seen[ref] {
			seen[ref] = true
			refs = append(refs, ref)
		}
	}
	return refs, true
}

const NotesMax, SongNoteMax = 20000, 4000

// SetText applies title, description, notes (longer: about the playlist) and
// song_notes ({name: note}, merged; an empty note removes it) from data to the
// stored playlist pl. Returns an error message, or "".
func SetText(p *config.Paths, data map[string]any, pl map[string]any) string {
	if _, ok := data["title"]; ok {
		title := strings.Join(strings.Fields(PyStr(meta.Or(data["title"], ""))), " ")
		if title == "" {
			return "Give the playlist a name."
		}
		pl["title"] = cut(title, 120)
	}
	if _, ok := data["description"]; ok {
		pl["description"] = cut(strings.TrimSpace(PyStr(meta.Or(data["description"], ""))), 1000)
	}
	if _, ok := data["notes"]; ok {
		pl["notes"] = cut(strings.TrimSpace(PyStr(meta.Or(data["notes"], ""))), NotesMax)
	}
	if given, ok := data["song_notes"]; ok {
		m, ok := given.(map[string]any)
		if !ok {
			return "song_notes takes {name: text}."
		}
		for _, v := range m {
			if _, ok := v.(string); !ok {
				return "song_notes takes {name: text}."
			}
		}
		notes := map[string]any{}
		if old, ok := pl["song_notes"].(map[string]any); ok {
			for k, v := range old {
				notes[k] = v
			}
		}
		byPath := meta.IDsByPath(meta.Index(p))
		for _, name := range sortedKeys(m) {
			abs, ok := files.SafePath(p, name, false)
			if !ok {
				return "Some items weren't found."
			}
			ref := Ref(p, abs, byPath)
			if text := cut(strings.TrimSpace(m[name].(string)), SongNoteMax); text != "" {
				notes[ref] = text
			} else {
				delete(notes, ref)
			}
		}
		pl["song_notes"] = notes
	}
	return ""
}

func sortedKeys(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// cut to n characters (not bytes), as Python slices strings.
func cut(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

// PyStr: Python's str() of a JSON value.
func PyStr(v any) string {
	switch x := v.(type) {
	case nil:
		return "None"
	case string:
		return x
	case bool:
		if x {
			return "True"
		}
		return "False"
	case json.Number:
		return meta.PyNumber(x)
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// Parse a stored playlist (a map) into the struct answers are built from.
func Parse(pl map[string]any) *Playlist {
	b, _ := json.Marshal(pl)
	var out Playlist
	json.Unmarshal(b, &out)
	return &out
}

// CoverFile: a playlist's uploaded picture.
func CoverFile(p *config.Paths, id string) string { return filepath.Join(p.PLCovers, id+".jpg") }

// DropMissing forgets references to files that no longer exist anywhere. Hold the meta lock.
func DropMissing(p *config.Paths) {
	b, err := os.ReadFile(p.Playlists)
	if err != nil {
		return
	}
	pls := meta.DecodeObject(b)
	idx := meta.Index(p)
	changed := false
	for i, m := range pls {
		pl := map[string]any{}
		dec := json.NewDecoder(bytes.NewReader(m.Raw))
		dec.UseNumber()
		if dec.Decode(&pl) != nil {
			continue
		}
		edited := false
		items, _ := pl["items"].([]any)
		keep := []any{}
		for _, it := range items {
			if ref, ok := it.(string); ok && Resolve(p, ref, idx) != "" {
				keep = append(keep, it)
			}
		}
		if len(keep) != len(items) {
			pl["items"], edited = keep, true
		}
		if c, ok := pl["cover"].(map[string]any); ok {
			if item, _ := c["item"].(string); item != "" && Resolve(p, item, idx) == "" {
				pl["cover"], edited = nil, true
			}
		}
		if edited {
			raw, _ := json.Marshal(pl)
			pls[i].Raw, changed = raw, true
		}
	}
	if changed {
		meta.WriteJSON(p, p.Playlists, pls)
	}
}
