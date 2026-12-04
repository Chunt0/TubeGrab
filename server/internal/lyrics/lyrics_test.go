package lyrics

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"tubegrab/internal/config"
	"tubegrab/internal/meta"
	"tubegrab/internal/transcripts"
)

func TestParseLRC(t *testing.T) {
	text := "[ar:Primus]\n[00:01.50]First line\n[00:04.00][01:00.00]Chorus\n[00:06.00]\n[00:08.25]Last"
	want := []transcripts.Segment{{Start: 1.5, End: 4.0, Text: "First line"}, {Start: 4.0, End: 6.0, Text: "Chorus"}, {Start: 8.25, End: 60.0, Text: "Last"}, {Start: 60.0, End: 66.0, Text: "Chorus"}}
	if got := ParseLRC(text); !reflect.DeepEqual(got, want) {
		t.Errorf("%+v", got)
	}
}

func song(t *testing.T, p *config.Paths, rel, vid, js string) string {
	t.Helper()
	f := filepath.Join(p.Downloads, filepath.FromSlash(rel))
	os.MkdirAll(filepath.Dir(f), 0o755)
	os.WriteFile(f, nil, 0o644)
	idx := meta.Index(p)
	idx[vid+":audio"] = rel
	meta.WriteJSON(p, p.Index, idx)
	os.WriteFile(filepath.Join(p.Meta, vid+".json"), []byte(js), 0o644)
	return f
}

// LRCLIB answers 400 to some queries (a 63-minute mix): that song has no
// lyrics, and the backfill goes on to the next one instead of stopping.
func TestAQueryLRCLIBWontAnswerIsNoLyricsNotOffline(t *testing.T) {
	t.Setenv("TUBEGRAB_DOWNLOADS", t.TempDir())
	t.Setenv("TUBEGRAB_OFFLINE", "")
	p, _ := config.Load()
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		asked = append(asked, r.URL.String())
		mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/get") {
			w.WriteHeader(400)
			return
		}
		w.Write([]byte("[]"))
	}))
	defer srv.Close()
	LRCLIB, lrcPace = srv.URL, 0
	song(t, p, "Music/Techno Llama/Singles/Mix.m4a", "mix00000001", `{"id":"mix00000001","title":"Mix","artist":"Techno Llama","duration":3801}`)
	song(t, p, "Music/Techno Llama/Singles/Song.m4a", "song0000001", `{"id":"song0000001","title":"Song","artist":"Techno Llama","duration":200}`)
	Backfill(p)
	for _, f := range []string{"mix00000001.nolyrics", "song0000001.nolyrics"} {
		if _, err := os.Stat(filepath.Join(p.Meta, f)); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
	if len(asked) != 4 { // get + search for each
		t.Errorf("asked %v", asked)
	}
}

func TestSyncedLyricsAreKeptOnlyForTheSameCut(t *testing.T) {
	t.Setenv("TUBEGRAB_DOWNLOADS", t.TempDir())
	t.Setenv("TUBEGRAB_OFFLINE", "")
	p, _ := config.Load()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"duration": 240, "plainLyrics": "", "syncedLyrics": "[00:01.00]hello\n[00:02.00]there"}`))
	}))
	defer srv.Close()
	LRCLIB, lrcPace = srv.URL, 0
	same := song(t, p, "Music/A/Singles/Same.m4a", "same0000001", `{"id":"same0000001","title":"Same","artist":"A","duration":241}`)
	longer := song(t, p, "Music/A/Singles/Video.m4a", "long0000001", `{"id":"long0000001","title":"Video","artist":"A","duration":300}`)
	if k, err := Fetch(p, same, false); k != "synced" || err != nil {
		t.Errorf("same cut: %q %v", k, err)
	}
	if k, _ := Fetch(p, longer, false); k != "plain" { // (a music video with an intro: the lines wouldn't line up)
		t.Errorf("another cut: %q", k)
	}
	if b, _ := os.ReadFile(filepath.Join(p.Meta, "long0000001.lyrics.txt")); string(b) != "hello\nthere" {
		t.Errorf("plain text from the synced lines: %q", b)
	}
	if code, body := Refresh(p, "../etc/passwd"); code != 404 || body["error"] != "File not found." {
		t.Errorf("refresh outside the library: %d %v", code, body)
	}
}
