package genres

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"tubegrab/internal/albums"
	"tubegrab/internal/config"
	"tubegrab/internal/db"
	"tubegrab/internal/meta"
)

func library(t *testing.T) (*config.Paths, *dbT) {
	t.Helper()
	t.Setenv("TUBEGRAB_DOWNLOADS", t.TempDir())
	t.Setenv("TUBEGRAB_OFFLINE", "")
	p, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(p.DB)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	db.Init(d, p)
	albums.Pace = 0
	return p, &dbT{d}
}

type dbT struct{ *sqlDB }

func (d *dbT) album(t *testing.T, p *config.Paths, key, kind, title string) {
	os.MkdirAll(filepath.Join(p.Downloads, filepath.FromSlash(key)), 0o755)
	data, _ := json.Marshal(map[string]any{"key": key, "kind": kind, "artist": strings.Split(key, "/")[1], "title": title})
	if _, err := d.Exec("INSERT INTO collections VALUES(?,?,?,?)", key, "Music", 0, string(data)); err != nil {
		t.Fatal(err)
	}
}

// fakeMB answers searches and lookups for a few artists and release groups.
type fakeMB struct {
	mu              sync.Mutex
	groups, artists map[string][]string
	asked           []string
}

func (f *fakeMB) serve(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.asked = append(f.asked, r.URL.String())
		f.mu.Unlock()
		q := r.URL.Query().Get("query")
		var out any
		switch {
		case strings.HasSuffix(r.URL.Path, "/release-group/"):
			var hits []any
			for k := range f.groups {
				if strings.Contains(q, `"`+k+`"`) {
					hits = append(hits, map[string]any{"id": "rg:" + url.PathEscape(k), "score": 100})
				}
			}
			out = map[string]any{"release-groups": hits}
		case strings.HasSuffix(r.URL.Path, "/artist/"):
			var hits []any
			for k := range f.artists {
				if strings.Contains(q, `"`+k+`"`) {
					hits = append(hits, map[string]any{"id": "a:" + url.PathEscape(k), "score": 100})
				}
			}
			out = map[string]any{"artists": hits}
		default:
			id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			kind, name, _ := strings.Cut(id, ":")
			name, _ = url.PathUnescape(name)
			table := f.artists
			if kind == "rg" {
				table = f.groups
			}
			var gs []any
			for i, g := range table[name] {
				gs = append(gs, map[string]any{"name": g, "count": 10 - i})
			}
			gs = append(gs, map[string]any{"name": "unvoted", "count": 0})
			out = map[string]any{"genres": gs}
		}
		json.NewEncoder(w).Encode(out)
	}))
	t.Cleanup(srv.Close)
	old := albums.MusicBrainz
	albums.MusicBrainz = srv.URL
	t.Cleanup(func() { albums.MusicBrainz = old })
}

func folderGenres(p *config.Paths) map[string]any {
	out := map[string]any{}
	for k, v := range meta.Folders(p) {
		out[k] = v["genres"]
	}
	return out
}

func TestGenresComeFromTheAlbumOrElseTheArtist(t *testing.T) {
	p, d := library(t)
	d.album(t, p, "Music/Primus/Frizzle Fry (1990)", "album", "Frizzle Fry")
	d.album(t, p, "Music/Primus/Rare Thing (1999)", "album", "Rare Thing")
	d.album(t, p, "Music/Primus/Singles", "singles", "Singles")
	f := &fakeMB{groups: map[string][]string{"Frizzle Fry": {"funk metal", "alternative metal"}},
		artists: map[string][]string{"Primus": {"funk metal", "alternative rock"}}}
	f.serve(t)
	Backfill(p, d.DB())
	want := map[string]any{"Music/Primus/Frizzle Fry (1990)": []any{"funk metal", "alternative metal"},
		"Music/Primus/Rare Thing (1999)": []any{"funk metal", "alternative rock"}, // (the artist's)
		"Music/Primus/Singles":           []any{"funk metal", "alternative rock"}}
	if got := folderGenres(p); !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
	artistCalls := 0
	for _, u := range f.asked {
		if strings.Contains(u, "/artist/") {
			artistCalls++
		}
	}
	if artistCalls != 2 { // the artist was looked up once (search + lookup)
		t.Errorf("%d artist calls", artistCalls)
	}
	n := len(f.asked)
	Backfill(p, d.DB())
	if len(f.asked) != n {
		t.Error("each folder is asked about once")
	}
}

func TestGenresWaitWhenMusicBrainzIsUnreachable(t *testing.T) {
	p, d := library(t)
	d.album(t, p, "Music/Primus/Frizzle Fry (1990)", "album", "Frizzle Fry")
	t.Setenv("TUBEGRAB_OFFLINE", "1")
	Backfill(p, d.DB())
	if _, ok := meta.Folders(p)["Music/Primus/Frizzle Fry (1990)"]["genres"]; ok {
		t.Error("an unanswered folder must be asked again later")
	}
	t.Setenv("TUBEGRAB_OFFLINE", "")
	(&fakeMB{}).serve(t)
	Backfill(p, d.DB())
	if g := meta.Folders(p)["Music/Primus/Frizzle Fry (1990)"]["genres"]; !reflect.DeepEqual(g, []any{}) {
		t.Errorf("asked, none found: %v", g)
	}
}
