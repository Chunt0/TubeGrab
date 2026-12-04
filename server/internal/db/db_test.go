package db

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"tubegrab/internal/config"
)

func library(t *testing.T) *config.Paths {
	t.Helper()
	t.Setenv("TUBEGRAB_DOWNLOADS", t.TempDir())
	p, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// Expected values are tubegrab.db._search_text's, so both servers find the same songs.
func TestSearchTextMatchesPython(t *testing.T) {
	for _, c := range []struct{ title, artist, album, uploader, key, want string }{
		{"Army of Me", "Björk", "Post", "", "Music/Björk/Post (1995)", "army of me bjork post music/bjork/post (1995)"},
		{"Hells Bells", "AC/DC", "Back in Black", "", "Music/AC-DC/Back in Black (1980)", "hells bells ac/dc back in black music/ac-dc/back in black (1980) acdc"},
		{"Straße", "Mötley Crüe", "", "Uploader", "x", "strasse motley crue uploader x"},
		{"Ｆｕｌｌ ｗｉｄｔｈ", "Sigur Rós", "Ágætis byrjun", "", "", "full width sigur ros agætis byrjun"},
		{"", "The Beatles", "", "", "", "the beatles"},
		{"Ça plane pour moi", "Plastic Bertrand", "", "", "", "ca plane pour moi plastic bertrand"},
		{"x", "Guns N' Roses", "", "", "", "x guns n' roses gunsnroses"},
	} {
		if got := SearchText(c.title, c.artist, c.album, c.uploader, c.key); got != c.want {
			t.Errorf("SearchText(%q, %q…) = %q, want %q", c.title, c.artist, got, c.want)
		}
	}
}

func TestInitMakesTheSchemaAndMirrorsProgressAndPlays(t *testing.T) {
	p := library(t)
	os.WriteFile(p.Progress, []byte(`{"abc:video": {"pos": 12.5, "watched": true}}`), 0o644)
	os.WriteFile(p.Plays, []byte(`{"def:audio": {"n": 3, "last": "2026-12-01"}}`), 0o644)
	d, err := Open(p.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := Init(d, p); err != nil {
		t.Fatal(err)
	}
	var v int
	d.QueryRow("PRAGMA user_version").Scan(&v)
	if v != Schema {
		t.Errorf("user_version %d, want %d", v, Schema)
	}
	var pos float64
	var watched int
	if err := d.QueryRow("SELECT pos, watched FROM progress WHERE ref='abc:video'").Scan(&pos, &watched); err != nil || pos != 12.5 || watched != 1 {
		t.Errorf("progress row: %v %v %v", pos, watched, err)
	}
	var n int
	if err := d.QueryRow("SELECT n FROM plays WHERE ref='def:audio'").Scan(&n); err != nil || n != 3 {
		t.Errorf("plays row: %v %v", n, err)
	}
	// captions are searched with FTS5 (porter stemming, accents ignored), as in Python
	if _, err := d.Exec("INSERT INTO captions(text, name, start, i) VALUES('today we talk about the bass clef', 'v.mp4', 1.0, 0)"); err != nil {
		t.Fatal(err)
	}
	var name string
	if err := d.QueryRow("SELECT name FROM captions WHERE captions MATCH 'talking'").Scan(&name); err != nil || name != "v.mp4" {
		t.Errorf("caption search: %q %v", name, err)
	}
	var mode string
	d.QueryRow("PRAGMA journal_mode").Scan(&mode)
	if mode != "wal" {
		t.Errorf("journal_mode %q, want wal", mode)
	}
}

func TestAnOldSchemaIsRebuiltAndVersion2OnlyGetsNewSearchText(t *testing.T) {
	p := library(t)
	d, _ := Open(p.DB)
	defer d.Close()
	if err := Init(d, p); err != nil {
		t.Fatal(err)
	}
	d.Exec(`INSERT INTO files(name, dir, section, kind, title, sort_title, search, size, mtime, ref, tv, fstamp, mstamp, artist)
	        VALUES('Music/AC-DC/x.m4a', 'Music/AC-DC', 'Music', 'audio', 'Hells Bells', 'hells bells', 'old', 0, 0, 'r', 't', '', '', 'AC/DC')`)
	d.Exec("PRAGMA user_version=2")
	if err := Init(d, p); err != nil {
		t.Fatal(err)
	}
	var search string
	d.QueryRow("SELECT search FROM files").Scan(&search)
	if search != "hells bells ac/dc music/ac-dc acdc" {
		t.Errorf("search after the version 2 upgrade: %q", search)
	}
	d.Exec("PRAGMA user_version=1")
	if err := Init(d, p); err != nil {
		t.Fatal(err)
	}
	var rows int
	d.QueryRow("SELECT count(*) FROM files").Scan(&rows)
	if rows != 0 {
		t.Errorf("an unknown schema keeps %d rows; it is rebuilt from the files", rows)
	}
	if _, err := os.Stat(filepath.Join(p.Meta, "library.db")); err != nil {
		t.Error(err)
	}
}

// Every connection in the pool gets a small private page cache and reads through
// a shared memory map: a private copy of the index per connection (as Python's
// per-thread connections had) took 600 MB on the 2 GB NAS.
func TestConnectionsShareOnePageCache(t *testing.T) {
	p := library(t)
	d, err := Open(p.DB)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	Init(d, p)
	d.SetMaxIdleConns(3)
	var conns []*sql.Conn
	for i := 0; i < 3; i++ {
		c, err := d.Conn(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
		var cache, mmap int64
		c.QueryRowContext(context.Background(), "PRAGMA cache_size").Scan(&cache)
		c.QueryRowContext(context.Background(), "PRAGMA mmap_size").Scan(&mmap)
		if cache < -2000 || cache >= 0 || mmap < 64<<20 {
			t.Errorf("connection %d: cache_size %d, mmap_size %d", i, cache, mmap)
		}
	}
	for _, c := range conns {
		c.Close()
	}
}
