// Package db: the SQLite library index (.meta/library.db). One row per media
// file, one per collection, plus a full-text index of video captions. It is
// only an index: delete it and it is rebuilt from the files. The schema is
// tubegrab/db.py's, so the Python and Go servers can open the same file.
package db

import (
	"database/sql"
	"database/sql/driver"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
	sqlite "modernc.org/sqlite"

	"tubegrab/internal/config"
	"tubegrab/internal/meta"
)

const Schema = 3 // 3: search text without accents (SearchText)

const (
	cacheKB   = 2000              // private page cache per connection
	mmapBytes = 256 * 1024 * 1024 // the index is read through a shared map, up to this size
	maxConns  = 8                 // a pool shared by every request (Python had one per thread)
)

const schemaSQL = `
CREATE TABLE IF NOT EXISTS files(
  name TEXT PRIMARY KEY, dir TEXT NOT NULL, section TEXT NOT NULL, kind TEXT NOT NULL,
  title TEXT NOT NULL, sort_title TEXT NOT NULL, search TEXT NOT NULL,
  size INTEGER NOT NULL, mtime REAL NOT NULL, duration REAL, height INTEGER,
  vid TEXT, ref TEXT NOT NULL, artist TEXT, album TEXT, uploader TEXT, upload_date TEXT,
  year TEXT, url TEXT, idx INTEGER, art TEXT, tv TEXT NOT NULL, chapters TEXT,
  subs INTEGER NOT NULL DEFAULT 0, lyrics TEXT, fstamp TEXT NOT NULL, mstamp TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS files_dir ON files(dir);
CREATE INDEX IF NOT EXISTS files_section ON files(section, mtime);
CREATE INDEX IF NOT EXISTS files_ref ON files(ref);
CREATE INDEX IF NOT EXISTS files_vid ON files(vid);
CREATE INDEX IF NOT EXISTS files_mtime ON files(mtime);
CREATE TABLE IF NOT EXISTS collections(key TEXT PRIMARY KEY, section TEXT NOT NULL, updated REAL NOT NULL, data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS dirs(path TEXT PRIMARY KEY, mtime INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS progress(ref TEXT PRIMARY KEY, pos REAL NOT NULL DEFAULT 0, watched INTEGER NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS colors(tv TEXT PRIMARY KEY, color TEXT);
CREATE TABLE IF NOT EXISTS plays(ref TEXT PRIMARY KEY, n INTEGER NOT NULL, last TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS caption_state(name TEXT PRIMARY KEY, stamp TEXT NOT NULL, lo INTEGER, hi INTEGER);
CREATE VIRTUAL TABLE IF NOT EXISTS captions USING fts5(text, name UNINDEXED, start UNINDEXED, i UNINDEXED,
  tokenize='porter unicode61 remove_diacritics 2');
`

func init() {
	sqlite.MustRegisterDeterministicScalarFunction("search_text", 5, func(ctx *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		s := make([]string, 5)
		for i, a := range args {
			if v, ok := a.(string); ok {
				s[i] = v
			}
		}
		return SearchText(s[0], s[1], s[2], s[3], s[4]), nil
	})
}

// Open the index with the pragmas every connection gets: WAL (readers never
// wait for the indexer), a small private cache and a shared memory map, so a
// pool of connections doesn't hold a copy of the index each.
func Open(path string) (*sql.DB, error) {
	q := url.Values{}
	for _, p := range []string{"journal_mode(WAL)", "synchronous(NORMAL)", "busy_timeout(15000)",
		"temp_store(MEMORY)", fmt.Sprintf("cache_size(-%d)", cacheKB), fmt.Sprintf("mmap_size(%d)", mmapBytes)} {
		q.Add("_pragma", p)
	}
	q.Set("_txlock", "immediate")
	d, err := sql.Open("sqlite", "file:"+path+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	d.SetMaxOpenConns(maxConns)
	return d, nil
}

// Init brings the schema up to date (as tubegrab.db._db_init does) and mirrors
// progress.json and plays.json into their tables.
func Init(d *sql.DB, p *config.Paths) error {
	var version int
	if err := d.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	switch {
	case version == 2: // only the search text changed: redo it in place, not a whole reindex
		if _, err := d.Exec("UPDATE files SET search=search_text(title, artist, album, uploader, dir)"); err != nil {
			return err
		}
	case version != Schema:
		for _, t := range []string{"files", "collections", "dirs", "progress", "plays", "colors", "caption_state", "captions"} {
			if _, err := d.Exec("DROP TABLE IF EXISTS " + t); err != nil {
				return err
			}
		}
		if _, err := d.Exec("VACUUM"); err != nil {
			return err
		}
	}
	if _, err := d.Exec(schemaSQL); err != nil {
		return err
	}
	if _, err := d.Exec(fmt.Sprintf("PRAGMA user_version=%d", Schema)); err != nil {
		return err
	}
	if err := ProgressToDB(d, meta.ReadProgress(p.Progress)); err != nil {
		return err
	}
	return PlaysToDB(d, meta.ReadPlays(p.Plays))
}

// ProgressToDB: progress.json is the record; the table mirrors it so queries can join it.
func ProgressToDB(d *sql.DB, prog meta.Progress) error {
	return replaceAll(d, "progress", "INSERT INTO progress VALUES(?,?,?)", len(prog), func(add func(...any) error) error {
		for ref, x := range prog {
			w := 0
			if x.Watched {
				w = 1
			}
			if err := add(ref, x.Pos, w); err != nil {
				return err
			}
		}
		return nil
	})
}

// PlaysToDB: plays.json is the record; the table mirrors it for sorting and output.
func PlaysToDB(d *sql.DB, plays meta.Plays) error {
	return replaceAll(d, "plays", "INSERT INTO plays VALUES(?,?,?)", len(plays), func(add func(...any) error) error {
		for ref, x := range plays {
			if err := add(ref, x.N, x.Last); err != nil {
				return err
			}
		}
		return nil
	})
}

func replaceAll(d *sql.DB, table, insert string, _ int, fill func(add func(...any) error) error) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("DELETE FROM " + table); err != nil {
		return err
	}
	st, err := tx.Prepare(insert)
	if err != nil {
		return err
	}
	defer st.Close()
	if err := fill(func(args ...any) error { _, err := st.Exec(args...); return err }); err != nil {
		return err
	}
	return tx.Commit()
}

var fold = cases.Fold()

// SearchKey: how searches compare words; case and accents don't count ("bjork" finds "Björk").
func SearchKey(s string) string {
	var b strings.Builder
	for _, r := range norm.NFKD.String(s) {
		if !unicode.Is(unicode.Mn, r) {
			b.WriteRune(r)
		}
	}
	return fold.String(b.String())
}

var spaces = regexp.MustCompile(" ")

// SearchText: a file's search column. The artist also goes in without
// punctuation, so "acdc" finds AC/DC (and "ac dc" finds it as two words).
func SearchText(title, artist, album, uploader, key string) string {
	var words []string
	for _, w := range []string{title, artist, album, uploader, key} {
		if w != "" {
			words = append(words, w)
		}
	}
	if artist != "" {
		if bare := wordChars(artist); bare != spaces.ReplaceAllString(artist, "") {
			words = append(words, bare)
		}
	}
	return SearchKey(strings.Join(words, " "))
}

// wordChars keeps what Python's \w matches: letters, numbers and "_".
func wordChars(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// Casefold: Python's str.casefold.
func Casefold(s string) string { return fold.String(s) }
