// Package playlists: your own playlists (the data; routes are in api).
//
// Ordered references to library items ("<id>:<kind>", which survive renames and
// re-filing, or "path:<rel>" for files without an id). The files stay where
// they are, so one track can be in any number of playlists.
package playlists

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"tubegrab/internal/config"
	"tubegrab/internal/db"
	"tubegrab/internal/meta"
)

// Playlist as stored in playlists.json.
type Playlist struct {
	Title       string            `json:"title"`
	Description string            `json:"description"`
	Notes       string            `json:"notes"`
	SongNotes   map[string]string `json:"song_notes"`
	Items       []string          `json:"items"`
	Cover       *Cover            `json:"cover"`
	Created     any               `json:"created"`
	Updated     any               `json:"updated"`
	Source      string            `json:"source,omitempty"`
}

type Cover struct {
	Item   string `json:"item,omitempty"`
	Upload string `json:"upload,omitempty"`
}

// Entry is one playlist with its id, in file order.
type Entry struct {
	ID string
	P  *Playlist
}

// All playlists, in the order playlists.json keeps them.
func All(p *config.Paths) []Entry {
	var out []Entry
	for _, m := range meta.ReadOrdered(p.Playlists) {
		var pl Playlist
		if json.Unmarshal(m.Raw, &pl) == nil {
			out = append(out, Entry{m.Key, &pl})
		}
	}
	return out
}

// Get one playlist (nil if there is none with this id).
func Get(p *config.Paths, id string) *Playlist {
	for _, e := range All(p) {
		if e.ID == id {
			return e.P
		}
	}
	return nil
}

// Resolve a reference to the library name of a file that still exists ("" if none).
func Resolve(p *config.Paths, ref string, idx map[string]string) string {
	rel, ok := strings.CutPrefix(ref, "path:")
	if !ok {
		rel = idx[ref]
	}
	if rel == "" {
		return ""
	}
	if st, err := os.Stat(filepath.Join(p.Downloads, filepath.FromSlash(rel))); err != nil || !st.Mode().IsRegular() {
		return ""
	}
	return rel
}

// Tile: what a mosaic or cover square needs.
type Tile struct {
	Name  string  `json:"name"`
	TV    string  `json:"tv"`
	Color *string `json:"color"`
	Kind  string  `json:"kind"`
}

func tile(f *db.File) *Tile { return &Tile{f.Name, f.TV, f.Color, f.Kind} }

// Out: a playlist as answers show it (tubegrab.playlists._pl_out).
type Out struct {
	ID          string             `json:"id"`
	Title       string             `json:"title"`
	Description string             `json:"description"`
	Items       []string           `json:"items"`
	Created     any                `json:"created"`
	Updated     any                `json:"updated"`
	Count       int                `json:"count"`
	Duration    float64            `json:"duration"`
	CoverItem   *string            `json:"cover_item"`
	CoverTile   *Tile              `json:"cover_tile"`
	CoverUpload *string            `json:"cover_upload"` // version string → /playlist-cover/<id>?v=
	Mosaic      []*Tile            `json:"mosaic"`
	Notes       *string            `json:"notes,omitempty"`      // (pointers: present, even empty, only
	SongNotes   *map[string]string `json:"song_notes,omitempty"` // on answers about one playlist)
	Files       *[]*db.File        `json:"files,omitempty"`
}

// MakeOut: the list's entry; notes: with the notes (any answer about one
// playlist); full: also every file.
func MakeOut(ctx context.Context, p *config.Paths, d *sql.DB, id string, pl *Playlist, idx map[string]string, full, notes bool) (*Out, error) {
	names := []string{}
	for _, ref := range pl.Items {
		if n := Resolve(p, ref, idx); n != "" {
			names = append(names, n)
		}
	}
	rows, err := db.RowsByNames(ctx, d, names)
	if err != nil {
		return nil, err
	}
	files := []*db.File{}
	for _, n := range names {
		if f := rows[n]; f != nil {
			files = append(files, f)
		}
	}
	title := pl.Title
	if title == "" {
		title = "Untitled"
	}
	out := &Out{ID: id, Title: title, Description: pl.Description, Items: []string{}, Created: pl.Created,
		Updated: pl.Updated, Count: len(files), Mosaic: []*Tile{}}
	seen := map[string]bool{}
	var durations []float64
	for _, f := range files {
		out.Items = append(out.Items, f.Name)
		if f.Duration != nil {
			durations = append(durations, *f.Duration)
		}
		k := f.Name // one tile per album (its tracks share the art), every video its own
		if f.Section == "Music" && f.Collection != "" {
			k = f.Collection
		}
		if !seen[k] && len(out.Mosaic) < 4 {
			seen[k] = true
			out.Mosaic = append(out.Mosaic, tile(f))
		}
	}
	out.Duration = meta.Sum(durations) // (as Python's sum())
	if pl.Cover != nil {
		if pl.Cover.Item != "" {
			if n := Resolve(p, pl.Cover.Item, idx); n != "" {
				out.CoverItem = &n
				if f := rows[n]; f != nil {
					out.CoverTile = tile(f)
				}
			}
		}
		if pl.Cover.Upload != "" {
			out.CoverUpload = &pl.Cover.Upload
		}
	}
	if full || notes {
		out.Notes = &pl.Notes
		notes := SongNotesOut(p, pl, idx)
		out.SongNotes = &notes
	}
	if full {
		out.Files = &files
	}
	return out, nil
}

// SongNotesOut: {name: note} for the songs still in the playlist.
func SongNotesOut(p *config.Paths, pl *Playlist, idx map[string]string) map[string]string {
	in := map[string]bool{}
	for _, r := range pl.Items {
		in[r] = true
	}
	out := map[string]string{}
	for ref, note := range pl.SongNotes {
		if in[ref] {
			if n := Resolve(p, ref, idx); n != "" {
				out[n] = note
			}
		}
	}
	return out
}

// List: every playlist, most recently changed first.
func List(ctx context.Context, p *config.Paths, d *sql.DB) ([]*Out, error) {
	idx := meta.Index(p)
	out := []*Out{}
	for _, e := range All(p) {
		o, err := MakeOut(ctx, p, d, e.ID, e.P, idx, false, false)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	sort.SliceStable(out, func(i, j int) bool { return updated(out[i]) > updated(out[j]) })
	return out, nil
}

func updated(o *Out) string {
	s, _ := o.Updated.(string)
	return s
}
