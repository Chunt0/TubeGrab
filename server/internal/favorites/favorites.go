// Package favorites: hearted and disliked artists, albums and songs. One
// mechanism with two lists; albums keep theirs in their folder record ("fav" /
// "dislike" in folders.json), songs are references like playlist items,
// artists are names. Dislikes are only recorded: nothing in the app hides them.
package favorites

import (
	"sort"
	"strings"

	"tubegrab/internal/config"
	"tubegrab/internal/files"
	"tubegrab/internal/meta"
	"tubegrab/internal/playlists"
)

// Marks: "fav" and "dislike".
func file(p *config.Paths, mark string) string {
	if mark == "dislike" {
		return p.Dislikes
	}
	return p.Favorites
}

// Lists of one mark.
type Lists struct {
	Artists []string `json:"artists"`
	Albums  []string `json:"albums"`
	Songs   []string `json:"songs"`
}

func lists(p *config.Paths, mark string) Lists {
	var raw struct {
		Artists []string `json:"artists"`
		Songs   []string `json:"songs"`
	}
	meta.ReadJSON(file(p, mark), &raw)
	l := Lists{Artists: raw.Artists, Songs: raw.Songs, Albums: []string{}}
	if l.Artists == nil {
		l.Artists = []string{}
	}
	if l.Songs == nil {
		l.Songs = []string{}
	}
	return l
}

// Marked: {"artists": [name], "albums": [collection key], "songs": [ref]}.
func Marked(p *config.Paths, mark string) Lists {
	l := lists(p, mark)
	for k, v := range meta.Folders(p) {
		if meta.Truthy(v[mark]) {
			l.Albums = append(l.Albums, k)
		}
	}
	sort.Strings(l.Albums)
	return l
}

// SongRefs: the hearted songs' references.
func SongRefs(p *config.Paths) []string { return lists(p, "fav").Songs }

// SetMark marks (or unmarks) one artist, album or song; it returns an error
// message, or "". Marking clears the other mark on the same item (a heart takes
// a dislike away). Takes the meta lock.
func SetMark(p *config.Paths, mark, kind string, ident any, on bool) string {
	id, ok := ident.(string)
	if (kind != "artist" && kind != "album" && kind != "song") || !ok || strings.TrimSpace(id) == "" || len([]rune(id)) > 500 {
		return "Bad item."
	}
	var others []string
	if on {
		for _, m := range []string{"fav", "dislike"} {
			if m != mark {
				others = append(others, m)
			}
		}
	}
	if err := p.MetaLock.Lock(); err != nil {
		return "Couldn't save that."
	}
	defer p.MetaLock.Unlock()
	if kind == "album" {
		if _, ok := files.SafePath(p, id, true); !ok || !strings.HasPrefix(id, "Music/") {
			return "Album not found."
		}
		folders := map[string]map[string]any{}
		meta.ReadJSONNumbers(p.Folders, &folders)
		entry := folders[id]
		if entry == nil {
			entry = map[string]any{}
		}
		if on {
			entry[mark] = true
		} else {
			delete(entry, mark)
		}
		for _, m := range others {
			delete(entry, m)
		}
		if len(entry) == 0 {
			delete(folders, id)
		} else {
			folders[id] = entry
		}
		meta.WriteJSON(p, p.Folders, folders)
	} else {
		key, item := "artists", strings.TrimSpace(id)
		if kind == "song" {
			abs, ok := files.SafePath(p, id, false)
			if !ok {
				return "Song not found."
			}
			key, item = "songs", playlists.Ref(p, abs, nil)
		}
		for _, m := range append([]string{mark}, others...) {
			l := lists(p, m)
			list := l.Artists
			if key == "songs" {
				list = l.Songs
			}
			adding := m == mark && on
			if !contains(list, item) && !adding {
				continue
			}
			rest := []string{}
			for _, x := range list {
				if x != item {
					rest = append(rest, x)
				}
			}
			if adding {
				rest = append([]string{item}, rest...) // newest first
			}
			if key == "songs" {
				l.Songs = rest
			} else {
				l.Artists = rest
			}
			meta.WriteJSON(p, file(p, m), map[string]any{"artists": l.Artists, "songs": l.Songs})
		}
	}
	meta.LibBump()
	return ""
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}
