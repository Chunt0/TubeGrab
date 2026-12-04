package meta

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"tubegrab/internal/config"
)

// Index: "<video id>:<kind>" → library path (index.json).
func Index(p *config.Paths) map[string]string {
	m := map[string]string{}
	ReadJSON(p.Index, &m)
	return m
}

// IDsByPath: library path → video id.
func IDsByPath(idx map[string]string) map[string]string {
	out := make(map[string]string, len(idx))
	for k, v := range idx {
		id, _, _ := strings.Cut(k, ":")
		out[v] = id
	}
	return out
}

// Rel: the library-relative name of an absolute path inside the library.
func Rel(p *config.Paths, abs string) string {
	r, err := filepath.Rel(p.Downloads, abs)
	if err != nil {
		return abs
	}
	return filepath.ToSlash(r)
}

// VideoID of a library file: from the index, else a legacy "Title [id]" name.
func VideoID(p *config.Paths, abs string, byPath map[string]string) string {
	if byPath == nil {
		byPath = IDsByPath(Index(p))
	}
	if id := byPath[Rel(p, abs)]; id != "" {
		return id
	}
	stem := strings.TrimSuffix(filepath.Base(abs), filepath.Ext(abs))
	if m := config.IDRe.FindStringSubmatch(stem); m != nil {
		return m[1]
	}
	return ""
}

// Kind of a media file by extension: "audio" or "video".
func Kind(name string) string {
	if config.AudioExts[strings.ToLower(filepath.Ext(name))] {
		return "audio"
	}
	return "video"
}

// Folders: collection key → its record (title, url, cover choices, fav / dislike).
func Folders(p *config.Paths) map[string]map[string]any {
	m := map[string]map[string]any{}
	ReadJSON(p.Folders, &m)
	return m
}

// MetaFor: a video's metadata (.meta/<id>.json), numbers as json.Number.
func MetaFor(p *config.Paths, vid string) map[string]any {
	m := map[string]any{}
	if vid != "" {
		ReadJSONNumbers(filepath.Join(p.Meta, vid+".json"), &m)
	}
	return m
}

// MetaThumb: YouTube's thumbnail for a video, if saved.
func MetaThumb(p *config.Paths, vid string) string {
	if vid == "" {
		return ""
	}
	for _, ext := range config.ThumbExts {
		f := filepath.Join(p.Meta, vid+ext)
		if st, err := os.Stat(f); err == nil && st.Size() > 0 {
			return f
		}
	}
	return ""
}

// FolderCover: a collection's custom cover image. An uploaded picture wins over
// an item the user picked.
func FolderCover(p *config.Paths, key string, folders map[string]map[string]any) string {
	f, _ := FolderCoverToken(p, key, folders)
	return f
}

// FolderCoverToken: the cover and its cache token (the uploaded file's name, or
// the picked item's video id); "" if the collection has no custom cover.
func FolderCoverToken(p *config.Paths, key string, folders map[string]map[string]any) (string, string) {
	if folders == nil {
		folders = Folders(p)
	}
	entry := folders[key]
	if up, _ := entry["cover_file"].(string); up != "" {
		f := filepath.Join(p.Covers, up)
		if st, err := os.Stat(f); err == nil && st.Mode().IsRegular() {
			return f, up
		}
	}
	if vid, _ := entry["cover"].(string); vid != "" {
		if t := MetaThumb(p, vid); t != "" {
			return t, vid
		}
	}
	return "", ""
}

// ChosenCover: the album cover the user set for an audio file's folder.
func ChosenCover(p *config.Paths, abs string) string {
	if Kind(abs) != "audio" {
		return ""
	}
	return FolderCover(p, Rel(p, filepath.Dir(abs)), nil)
}

// Truthy: Python's truth test for a JSON value.
func Truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case float64:
		return x != 0
	case json.Number:
		f, _ := x.Float64()
		return f != 0
	case int:
		return x != 0
	case int64:
		return x != 0
	case string:
		return x != ""
	case []any:
		return len(x) > 0
	case map[string]any:
		return len(x) > 0
	}
	return true
}

// Member is one key of a JSON object read in file order.
type Member struct {
	Key string
	Raw json.RawMessage
}

// ReadOrdered reads a JSON object keeping its key order (Python dicts keep
// insertion order, and some answers list things in that order).
func ReadOrdered(path string) []Member {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil
	}
	var out []Member
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil
		}
		out = append(out, Member{t.(string), raw})
	}
	return out
}

// PruneEmptyDirs removes start and its parents while they are empty (never the library).
func PruneEmptyDirs(p *config.Paths, start string) {
	for d := start; d != p.Downloads && strings.HasPrefix(d, p.Downloads+string(filepath.Separator)); d = filepath.Dir(d) {
		entries, err := os.ReadDir(d)
		if err != nil || len(entries) > 0 || os.Remove(d) != nil {
			return
		}
	}
}

// ForgetGoneFolders drops folder records (and uploaded covers) of folders that
// no longer exist. Hold the meta lock.
func ForgetGoneFolders(p *config.Paths) {
	folders := map[string]map[string]any{}
	ReadJSONNumbers(p.Folders, &folders)
	gone := false
	for k, v := range folders {
		if st, err := os.Stat(filepath.Join(p.Downloads, filepath.FromSlash(k))); err == nil && st.IsDir() {
			continue
		}
		if up, _ := v["cover_file"].(string); up != "" {
			os.Remove(filepath.Join(p.Covers, up))
		}
		delete(folders, k)
		gone = true
	}
	if gone {
		WriteJSON(p, p.Folders, folders)
	}
}

var tempStem = regexp.MustCompile(`\.(f\d+|temp)$`) // yt-dlp's pre-merge streams and merge temp files

// Media: every media file in the library (hidden folders, .meta and yt-dlp's
// temporary files left out), as absolute paths.
func Media(p *config.Paths) []string {
	var out []string
	filepath.WalkDir(p.Downloads, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if path != p.Downloads && strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			return nil
		}
		ext := filepath.Ext(name)
		if config.IsMedia(name) && !strings.HasPrefix(name, ".") && !tempStem.MatchString(strings.TrimSuffix(name, ext)) {
			out = append(out, path)
		}
		return nil
	})
	return out
}
