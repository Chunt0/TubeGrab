package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
)

const (
	PlaysN    = "(SELECT n FROM plays p WHERE p.ref=f.ref)"
	PlaysLast = "(SELECT last FROM plays p WHERE p.ref=f.ref)"
	// OutCols: the columns File scans, from "files f LEFT JOIN colors k ON k.tv=f.tv".
	OutCols = "f.name, f.dir, f.section, f.kind, f.title, f.size, f.mtime, f.duration, f.height, f.vid, f.artist, " +
		"f.album, f.uploader, f.upload_date, f.year, f.url, f.idx, f.art, f.tv, f.subs, f.lyrics, k.color, " +
		PlaysN + " AS plays, " + PlaysLast + " AS last_played"
)

// File is one library file as every answer shows it (tubegrab.db._file_out).
type File struct {
	Name       string          `json:"name"`
	Title      string          `json:"title"`
	Kind       string          `json:"kind"`
	Size       int64           `json:"size"`
	Mtime      float64         `json:"mtime"`
	Duration   *float64        `json:"duration"`
	Height     *int64          `json:"height"`
	Section    string          `json:"section"`
	Collection string          `json:"collection"`
	ID         *string         `json:"id"`
	Artist     *string         `json:"artist"`
	Album      *string         `json:"album"`
	Uploader   *string         `json:"uploader"`
	UploadDate *string         `json:"upload_date"`
	Year       *string         `json:"year"`
	URL        *string         `json:"url"`
	Index      *int64          `json:"index"`
	Art        *string         `json:"art"`
	TV         string          `json:"tv"`
	Color      *string         `json:"color"`
	Subs       bool            `json:"subs"`
	Lyrics     *string         `json:"lyrics"`
	Plays      int64           `json:"plays"`
	LastPlayed *string         `json:"last_played"`
	Chapters   json.RawMessage `json:"chapters,omitempty"` // only on the watch page (null there if none)
}

type scanner interface{ Scan(dest ...any) error }

// ScanFile reads one row of OutCols (plus f.chapters when withChapters).
func ScanFile(r scanner, withChapters bool) (*File, error) {
	var (
		f                                                    File
		duration                                             sql.NullFloat64
		height, idx, plays                                   sql.NullInt64
		vid, artist, album, uploader, upload, year, url, art sql.NullString
		color, lyrics, last, chapters                        sql.NullString
		subs                                                 int64
	)
	dest := []any{&f.Name, &f.Collection, &f.Section, &f.Kind, &f.Title, &f.Size, &f.Mtime, &duration, &height, &vid,
		&artist, &album, &uploader, &upload, &year, &url, &idx, &art, &f.TV, &subs, &lyrics, &color, &plays, &last}
	if withChapters {
		dest = append(dest, &chapters)
	}
	if err := r.Scan(dest...); err != nil {
		return nil, err
	}
	f.Duration, f.Height, f.Index = nf(duration), ni(height), ni(idx)
	f.ID, f.Artist, f.Album, f.Uploader, f.UploadDate = ns(vid), ns(artist), ns(album), ns(uploader), ns(upload)
	f.Year, f.URL, f.Art, f.Color, f.Lyrics, f.LastPlayed = ns(year), ns(url), ns(art), ns(color), ns(lyrics), ns(last)
	f.Subs, f.Plays = subs != 0, plays.Int64
	if withChapters {
		f.Chapters = json.RawMessage("null")
		if chapters.String != "" && json.Valid([]byte(chapters.String)) {
			f.Chapters = json.RawMessage(chapters.String)
		}
	}
	return &f, nil
}

// Files runs a query of OutCols and returns its rows in order.
func Files(ctx context.Context, d *sql.DB, query string, args ...any) ([]*File, error) {
	rows, err := d.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*File
	for rows.Next() {
		f, err := ScanFile(rows, false)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// RowsByNames: the files with these names (500 per query), by name.
func RowsByNames(ctx context.Context, d *sql.DB, names []string) (map[string]*File, error) {
	out := make(map[string]*File, len(names))
	for i := 0; i < len(names); i += 500 {
		chunk := names[i:min(i+500, len(names))]
		args := make([]any, len(chunk))
		for j, n := range chunk {
			args[j] = n
		}
		rows, err := Files(ctx, d, "SELECT "+OutCols+" FROM files f LEFT JOIN colors k ON k.tv=f.tv WHERE f.name IN ("+
			Marks(len(chunk))+")", args...)
		if err != nil {
			return nil, err
		}
		for _, f := range rows {
			out[f.Name] = f
		}
	}
	return out, nil
}

// OrderSQL: how a collection's files are ordered (albums and playlists by track number).
func OrderSQL(kind string) string {
	if kind == "album" || kind == "playlist" {
		return "f.idx IS NULL, f.idx, f.sort_title"
	}
	return "f.mtime DESC"
}

// Marks: "?,?,…" for n arguments.
func Marks(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func ns(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	return &v.String
}

func ni(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	return &v.Int64
}

func nf(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	return &v.Float64
}
