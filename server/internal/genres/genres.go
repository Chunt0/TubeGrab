// Package genres: genres for the music library, from MusicBrainz (only artist
// and album names are sent). An album gets its release group's genres, or its
// artist's when the album has none; a Singles folder gets the artist's. They
// are kept in the folder record ("genres" in folders.json, [] once asked and
// none found), so each is asked once and survives renames. A port of
// tubegrab/genres.py.
package genres

import (
	"database/sql"
	"encoding/json"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"tubegrab/internal/albums"
	"tubegrab/internal/config"
	"tubegrab/internal/meta"
)

const maxGenres = 5

var running sync.Mutex

// top: the most-voted genres of a MusicBrainz artist or release group.
func top(entity map[string]any) []string {
	type g struct {
		name  string
		count float64
	}
	var voted []g
	gl, _ := entity["genres"].([]any)
	for _, x := range gl {
		m, _ := x.(map[string]any)
		n, _ := m["name"].(string)
		c, _ := m["count"].(float64)
		if c > 0 && n != "" {
			voted = append(voted, g{n, c})
		}
	}
	sort.SliceStable(voted, func(i, j int) bool { return voted[i].count > voted[j].count })
	out := []string{}
	for _, v := range voted[:min(maxGenres, len(voted))] {
		out = append(out, v.name)
	}
	return out
}

func search(p *config.Paths, entity, query string, minScore float64) (map[string]any, error) {
	found, err := albums.JSON(p, albums.MusicBrainz+"/"+entity+"/?"+url.Values{"query": {query}, "limit": {"3"}, "fmt": {"json"}}.Encode(), true)
	if err != nil || found == nil {
		return nil, err
	}
	l, _ := found[entity+"s"].([]any)
	for _, x := range l {
		m, _ := x.(map[string]any)
		if s, _ := m["score"].(float64); s >= minScore {
			return m, nil
		}
	}
	return nil, nil
}

func lookup(p *config.Paths, entity, id string) ([]string, error) {
	got, err := albums.JSON(p, albums.MusicBrainz+"/"+entity+"/"+id+"?inc=genres&fmt=json", true)
	if err != nil {
		return nil, err
	}
	return top(got), nil
}

// Album: an album's genres.
func Album(p *config.Paths, artist, album string) ([]string, error) {
	rg, err := search(p, "release-group", "releasegroup:"+albums.Quote(album)+" AND artist:"+albums.Quote(artist), 90)
	if err != nil || rg == nil {
		return []string{}, err
	}
	id, _ := rg["id"].(string)
	return lookup(p, "release-group", id)
}

// Artist: an artist's genres.
func Artist(p *config.Paths, artist string) ([]string, error) {
	a, err := search(p, "artist", "artist:"+albums.Quote(artist), 95)
	if err != nil || a == nil {
		return []string{}, err
	}
	id, _ := a["id"].(string)
	return lookup(p, "artist", id)
}

// Backfill looks up genres for music folders not asked about yet. It stops (to
// try again next time) when MusicBrainz can't be reached.
func Backfill(p *config.Paths, d *sql.DB) {
	if !running.TryLock() {
		return
	}
	defer running.Unlock()
	asked := map[string]bool{}
	for k, v := range meta.Folders(p) {
		if _, ok := v["genres"]; ok {
			asked[k] = true
		}
	}
	rows, err := d.Query("SELECT key, data FROM collections WHERE section='Music'")
	if err != nil {
		return
	}
	type coll struct{ key, kind, artist, title string }
	var todo []coll
	for rows.Next() {
		var key, data string
		rows.Scan(&key, &data)
		var c map[string]any
		json.Unmarshal([]byte(data), &c)
		kind, _ := c["kind"].(string)
		artist, _ := c["artist"].(string)
		if asked[key] || (kind != "album" && kind != "singles") || artist == "" {
			continue
		}
		todo = append(todo, coll{key, kind, artist, meta.Str(c["title"])})
	}
	rows.Close()
	byArtist := map[string][]string{}
	for _, c := range todo {
		var genres []string
		var err error
		if c.kind == "album" {
			genres, err = Album(p, c.artist, c.title)
		}
		if err == nil && len(genres) == 0 {
			if _, ok := byArtist[c.artist]; !ok {
				byArtist[c.artist], err = Artist(p, c.artist)
			}
			genres = byArtist[c.artist]
		}
		if err != nil { // offline: try again later
			log.Printf("genre lookup paused: %v", err)
			return
		}
		if genres == nil {
			genres = []string{}
		}
		if p.MetaLock.Lock() != nil {
			return
		}
		if st, err := os.Stat(filepath.Join(p.Downloads, filepath.FromSlash(c.key))); err == nil && st.IsDir() {
			folders := map[string]map[string]any{}
			meta.ReadJSONNumbers(p.Folders, &folders)
			e := folders[c.key]
			if e == nil {
				e = map[string]any{}
			}
			e["genres"] = genres
			folders[c.key] = e
			meta.WriteJSON(p, p.Folders, folders)
		}
		p.MetaLock.Unlock()
	}
}
