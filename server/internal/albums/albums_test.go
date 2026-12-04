package albums

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"

	"tubegrab/internal/config"
	"tubegrab/internal/naming"
)

var frizzleTracks = []string{"To Defy the Laws of Tradition", "Ground Hog's Day", "Too Many Puppies", "Mr. Knowitall",
	"Frizzle Fry", "John the Fisherman", "You Can't Kill Michael Malloy Twice", "Pudding Time",
	"Sathington Willoughby", "Spegetti Western", "Harold of the Rocks", "To Defy", "The Toys Go Winding Down"}

// what fans call them on YouTube, in playlist order
var fanTitles = []string{"Primus- To Defy The Laws Of Tradition", "Primus - Groundhogs Day (HQ)", "PRIMUS: Too Many Puppies",
	"Primus- Mr. Knowitall- Frizzle Fry", "Primus - Frizzle Fry", "Primus - John The Fisherman",
	"Primus - You Can't Kill Michael Malloy Twice", "Primus - Pudding Time", "Primus - Sathington Willoughby",
	"PRIMUS: Spaghetti Western", "Primus - Harold Of The Rocks", "Primus - To Defy", "Primus - The Toys Go Winding Down"}

func entries(titles []string) []Entry {
	out := make([]Entry, len(titles))
	for i, t := range titles {
		out[i] = Entry{fmt.Sprintf("v%010d", i+1), t}
	}
	return out
}

func paths(t *testing.T) *config.Paths {
	t.Helper()
	t.Setenv("TUBEGRAB_DOWNLOADS", t.TempDir())
	t.Setenv("TUBEGRAB_OFFLINE", "")
	p, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	Pace = 0
	return p
}

// fakeMB answers the two MusicBrainz calls release() makes, and counts them.
type fakeMB struct {
	mu     sync.Mutex
	calls  int
	tracks []string
	found  bool
}

func mb(t *testing.T, f *fakeMB) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.calls++
		f.mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "/release/") {
			var rel []any
			if f.found {
				rel = append(rel, map[string]any{"id": "rel-1", "title": "Frizzle Fry", "score": 100, "track-count": len(f.tracks),
					"status": "Official", "release-group": map[string]any{"primary-type": "Album"}})
			}
			json.NewEncoder(w).Encode(map[string]any{"releases": rel})
			return
		}
		var ts []any
		for _, x := range f.tracks {
			ts = append(ts, map[string]any{"title": x})
		}
		json.NewEncoder(w).Encode(map[string]any{"id": "rel-1", "title": "Frizzle Fry", "date": "2002",
			"artist-credit": []any{map[string]any{"name": "Primus", "joinphrase": ""}},
			"release-group": map[string]any{"id": "rg-1", "first-release-date": "1990-02-01"},
			"media":         []any{map[string]any{"tracks": ts}}})
	}))
	t.Cleanup(srv.Close)
	old := MusicBrainz
	MusicBrainz = srv.URL
	t.Cleanup(func() { MusicBrainz = old })
}

func (f *fakeMB) n() int { f.mu.Lock(); defer f.mu.Unlock(); return f.calls }

func TestGuessAFanPlaylist(t *testing.T) {
	if g := GuessAlbum("Primus - Frizzle Fry (Full Album)", entries(fanTitles)); !reflect.DeepEqual(g, &Guess{"Primus", "Frizzle Fry", "", true}) {
		t.Errorf("%+v", g)
	}
	if g := GuessAlbum("Primus - Frizzle Fry (1990) [Full Album]", entries(fanTitles)); g.Album != "Frizzle Fry" || g.Year != "1990" {
		t.Errorf("bracketed year: %+v", g)
	}
	g := GuessAlbum("Taylor Swift - 1989 (Taylor's Version)", entries([]string{"Taylor Swift - Style (Taylor's Version)",
		"Taylor Swift - Blank Space (Taylor's Version)", "Taylor Swift - Shake It Off (Taylor's Version)"}))
	if g.Artist != "Taylor Swift" || !strings.HasPrefix(g.Album, "1989") || g.Year != "" {
		t.Errorf("an album named like a year: %+v", g)
	}
}

func TestGuessWithoutTheArtistInTheEntries(t *testing.T) {
	g := GuessAlbum("Nirvana Nevermind Full Album", entries([]string{"Smells Like Teen Spirit", "In Bloom", "Come as You Are"}))
	if !reflect.DeepEqual(g, &Guess{"", "Nirvana Nevermind", "", true}) {
		t.Fatalf("%+v", g)
	}
	found := false
	for _, x := range Guesses(*g) {
		found = found || (x.Artist == "Nirvana" && x.Album == "Nevermind")
	}
	if !found {
		t.Errorf("readings %+v", Guesses(*g))
	}
	got := Guesses(Guess{Album: "Nirvana - Nevermind", Said: true})
	if len(got) != 2 || got[0].Artist != "Nirvana" || got[0].Album != "Nevermind" || got[1].Artist != "Nevermind" {
		t.Errorf("split: %+v", got)
	}
}

func TestNotAnAlbum(t *testing.T) {
	if g := GuessAlbum("Road trip", entries([]string{"Primus - Tommy the Cat", "Melvins - Honey Bucket", "Tool - Sober", "Ween - Ocean Man"})); g != nil {
		t.Errorf("a mixed playlist: %+v", g)
	}
	if g := GuessAlbum("Primus - Frizzle Fry (Full Album)", entries(fanTitles[:2])); g != nil {
		t.Errorf("too short: %+v", g)
	}
}

func TestMatchTracks(t *testing.T) {
	g := Guess{Artist: "Primus", Album: "Frizzle Fry"}
	pairs := MatchTracks(entries([]string{"Primus - Groundhogs Day", "Primus - Too Many Puppies", "Primus - Some Interview"}),
		[]string{"Too Many Puppies", "Groundhog's Day"}, g)
	if !reflect.DeepEqual(pairs, map[int]int{0: 1, 1: 0}) {
		t.Errorf("each once: %v", pairs)
	}
	if pairs := MatchTracks(entries([]string{"Primus Frizzle Fry Mr Knowitall live 1990"}), []string{"Mr. Knowitall"}, g); !reflect.DeepEqual(pairs, map[int]int{0: 0}) {
		t.Errorf("a whole-word substring: %v", pairs)
	}
}

// Values from Python's difflib.SequenceMatcher(None, a, b).ratio().
func TestRatioIsDifflibs(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want float64
	}{{"groundhogs day", "ground hog s day", 0.9333333333333333}, {"abcd", "bcde", 0.75}, {"", "", 1}, {"abc", "", 0},
		{"too many puppies", "too many puppies", 1}, {"spaghetti western", "spegetti western", 0.9090909090909091}} {
		if got := ratio(c.a, c.b); got != c.want {
			t.Errorf("ratio(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func cache(t *testing.T, p *config.Paths) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	b, _ := os.ReadFile(filepath.Join(p.Meta, "albums.json"))
	json.Unmarshal(b, &out)
	return out
}

func TestIdentifyAFanPlaylistAndCacheIt(t *testing.T) {
	p := paths(t)
	f := &fakeMB{tracks: frizzleTracks, found: true}
	mb(t, f)
	es := entries(fanTitles)
	a := Identify(p, "PL1", "Primus - Frizzle Fry (Full Album)", es, "")
	if a == nil || a.Artist != "Primus" || a.Album != "Frizzle Fry" || a.Year != "1990" || a.MBID != "rel-1" {
		t.Fatalf("%+v", a)
	}
	if tr := a.Tracks["v0000000001"]; tr.No != 1 || tr.Title != "To Defy the Laws of Tradition" {
		t.Errorf("track 1: %+v", tr)
	}
	if tr := a.Tracks["v0000000010"]; tr.No != 10 || tr.Title != "Spegetti Western" { // MusicBrainz's spelling
		t.Errorf("track 10: %+v", tr)
	}
	var nos []int
	for _, tr := range a.Tracks {
		n, _ := naming.PyInt(tr.No)
		nos = append(nos, n)
	}
	sort.Ints(nos)
	if len(nos) != 13 || nos[0] != 1 || nos[12] != 13 {
		t.Errorf("numbers %v", nos)
	}
	if _, ok := cache(t, p)["PL1"]; !ok {
		t.Error("not cached")
	}
	n := f.n()
	if b := Identify(p, "PL1", "Primus - Frizzle Fry (Full Album)", es, ""); b == nil || b.Album != "Frizzle Fry" || f.n() != n {
		t.Errorf("not answered from the cache (%d → %d calls)", n, f.n())
	}
	Identify(p, "PL1", "Primus - Frizzle Fry (Full Album)", entries(append(append([]string{}, fanTitles...), "Primus - Extra")), "")
	if f.n() == n {
		t.Error("a grown playlist must be asked about again")
	}
}

func TestIdentifyKeepsExtraEntriesWithoutANumber(t *testing.T) {
	p := paths(t)
	mb(t, &fakeMB{tracks: frizzleTracks, found: true})
	a := Identify(p, "PL1", "Primus - Frizzle Fry (Full Album)", entries(append(append([]string{}, fanTitles...), "Primus - Les Claypool Interview 1990")), "")
	if tr := a.Tracks["v0000000014"]; tr.No != nil || tr.Title != "Les Claypool Interview 1990" {
		t.Errorf("%+v", tr)
	}
}

func TestIdentifyRejectsAPoorMatchAndCachesTheNo(t *testing.T) {
	p := paths(t)
	f := &fakeMB{tracks: []string{"Completely", "Different", "Songs", "Here"}, found: true}
	mb(t, f)
	titles := []string{"Primus - Tommy the Cat", "Primus - Jerry Was a Race Car Driver", "Primus - My Name Is Mud"}
	if a := Identify(p, "PL2", "Primus - Best of", entries(titles), ""); a != nil {
		t.Errorf("%+v", a)
	}
	if string(cache(t, p)["PL2"]) != `{"none":true}` && !strings.Contains(string(cache(t, p)["PL2"]), `"none": true`) {
		t.Errorf("cached %s", cache(t, p)["PL2"])
	}
	n := f.n()
	Identify(p, "PL2", "Primus - Best of", entries(titles), "")
	if f.n() != n {
		t.Error("a no must come from the cache")
	}
}

func TestIdentifyAnUnknownAlbumThePlaylistCallsAFullAlbum(t *testing.T) {
	p := paths(t)
	mb(t, &fakeMB{found: false})
	a := Identify(p, "PL3", "Primus - Frizzle Fry (Full Album)", entries(fanTitles[:4]), "")
	if a == nil || a.Artist != "Primus" || a.Album != "Frizzle Fry" || a.MBID != "" {
		t.Fatalf("%+v", a)
	}
	if tr := a.Tracks["v0000000004"]; tr.No != 4 || tr.Title != "Mr. Knowitall" { // playlist order
		t.Errorf("%+v", tr)
	}
}

func TestIdentifyOffline(t *testing.T) {
	p := paths(t)
	t.Setenv("TUBEGRAB_OFFLINE", "1")
	a := Identify(p, "PL4", "Primus - Frizzle Fry (Full Album)", entries(fanTitles[:4]), "")
	if a == nil || a.Album != "Frizzle Fry" || a.Tracks["v0000000001"].No != 1 {
		t.Fatalf("decide from the titles: %+v", a)
	}
	if _, ok := cache(t, p)["PL4"]; !ok {
		t.Error("a decision from the titles is kept")
	}
	titles := []string{"Primus - Tommy the Cat", "Primus - Jerry Was a Race Car Driver", "Primus - My Name Is Mud"}
	if a := Identify(p, "PL5", "Primus - Sailing the Seas of Cheese", entries(titles), ""); a != nil {
		t.Errorf("%+v", a)
	}
	if _, ok := cache(t, p)["PL5"]; ok {
		t.Error("an unanswered no must not be cached (ask again online)")
	}
}
