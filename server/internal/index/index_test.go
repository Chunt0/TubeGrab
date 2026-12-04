package index

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"tubegrab/internal/config"
	"tubegrab/internal/db"
	"tubegrab/internal/events"
)

func library(t *testing.T) (*Indexer, *config.Paths) {
	t.Helper()
	t.Setenv("TUBEGRAB_DOWNLOADS", t.TempDir())
	p, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(p.DB)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := db.Init(d, p); err != nil {
		t.Fatal(err)
	}
	return New(p, d, events.New()), p
}

func put(t *testing.T, p *config.Paths, rel string) {
	t.Helper()
	f := filepath.Join(p.Downloads, filepath.FromSlash(rel))
	os.MkdirAll(filepath.Dir(f), 0o755)
	if err := os.WriteFile(f, nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

func names(t *testing.T, x *Indexer) []string {
	return x.query("SELECT name FROM files ORDER BY name")
}

func TestRunIndexesThenFlushPicksUpAnEdit(t *testing.T) {
	x, p := library(t)
	put(t, p, "Music/A/B (2001)/01 - C.m4a")
	put(t, p, "Videos/Ch/.hidden.mp4")   // hidden: never indexed
	put(t, p, "Videos/Ch/clip.f399.mp4") // yt-dlp's pre-merge stream
	put(t, p, "Videos/Ch/notes.txt")     // not media
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go x.Run(ctx)
	select {
	case <-x.ReadyChan():
	case <-time.After(10 * time.Second):
		t.Fatal("never ready")
	}
	if got := names(t, x); len(got) != 1 || got[0] != "Music/A/B (2001)/01 - C.m4a" {
		t.Fatalf("indexed %v", got)
	}
	put(t, p, "Videos/Ch/clip.mp4")
	x.Flush(10 * time.Second) // the next answer must already show it
	if got := names(t, x); len(got) != 2 {
		t.Fatalf("after flush: %v", got)
	}
	var title, kind string
	x.DB.QueryRow("SELECT title, kind FROM collections c JOIN files f ON f.dir=c.key WHERE f.name='Music/A/B (2001)/01 - C.m4a'").Scan(&title, &kind)
	os.Remove(filepath.Join(p.Downloads, "Music/A/B (2001)/01 - C.m4a"))
	x.Flush(10 * time.Second)
	var n int
	x.DB.QueryRow("SELECT COUNT(*) FROM collections WHERE key='Music/A/B (2001)'").Scan(&n)
	if got := names(t, x); len(got) != 1 || n != 0 {
		t.Fatalf("a removed file's row and its empty album should go: %v, %d collections", got, n)
	}
}

func TestPythonFloatText(t *testing.T) {
	for f, want := range map[float64]string{3: "3.0", 245.33: "245.33", 1e16: "1e+16", 1.5e-5: "1.5e-05",
		1796415568.1070385: "1796415568.1070385", 0.0001: "0.0001", 123456789012345.6: "123456789012345.6"} {
		if got := PyFloat(f); got != want {
			t.Errorf("PyFloat(%v) = %q, want %q", f, got, want)
		}
	}
}
