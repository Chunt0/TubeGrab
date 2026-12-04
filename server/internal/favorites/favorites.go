// Package favorites: hearted and disliked artists, albums and songs. One
// mechanism with two lists; albums keep theirs in their folder record ("fav" /
// "dislike" in folders.json), songs are references like playlist items,
// artists are names. Dislikes are only recorded: nothing in the app hides them.
package favorites

import (
	"sort"

	"tubegrab/internal/config"
	"tubegrab/internal/meta"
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
