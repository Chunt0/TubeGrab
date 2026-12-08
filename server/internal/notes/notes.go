// Package notes keeps notes on songs (lessons, analyses…), shown in the player's
// Notes tab wherever the song is played. Stored in .meta/notes.json as
// {ref: text}, with the same references playlists use: "<id>:<kind>", or
// "path:<rel>" for a file without an id (meta.IndexMove moves those along).
package notes

import (
	"strings"

	"tubegrab/internal/config"
	"tubegrab/internal/files"
	"tubegrab/internal/meta"
	"tubegrab/internal/playlists"
)

const Max = 20000

func read(p *config.Paths) map[string]string {
	m := map[string]string{}
	meta.ReadJSON(p.Notes, &m)
	return m
}

// For: the note on a library file ("" if none).
func For(p *config.Paths, rel string, byPath map[string]string) string {
	abs, ok := files.SafePath(p, rel, false)
	if !ok {
		return ""
	}
	return read(p)[playlists.Ref(p, abs, byPath)]
}

// Set replaces a file's note; empty text removes it. Returns the stored text and
// false if the name isn't a library file.
func Set(p *config.Paths, rel, text string) (string, bool, error) {
	abs, ok := files.SafePath(p, rel, false)
	if !ok {
		return "", false, nil
	}
	text = strings.TrimSpace(text)
	if r := []rune(text); len(r) > Max {
		text = strings.TrimSpace(string(r[:Max]))
	}
	if err := p.MetaLock.Lock(); err != nil {
		return "", true, err
	}
	defer p.MetaLock.Unlock()
	m := read(p)
	ref := playlists.Ref(p, abs, nil)
	if text == "" {
		delete(m, ref)
	} else {
		m[ref] = text
	}
	return text, true, meta.WriteJSON(p, p.Notes, m)
}
