package albums

import (
	"encoding/json"
	"math"
	"os"
	"reflect"
	"strconv"
	"testing"
)

// TestMatchesPythonOnACorpus compares GuessAlbum, Guesses, MatchTracks and
// ratio with tubegrab/albums.py's answers on real playlists (ALBUMS_EXPECTED;
// only run when given, since it is someone's library).
func TestMatchesPythonOnACorpus(t *testing.T) {
	path := os.Getenv("ALBUMS_EXPECTED")
	if path == "" {
		t.Skip("ALBUMS_EXPECTED not set")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var want struct {
		Playlists []struct {
			Title   string         `json:"title"`
			Entries []Entry        `json:"entries"`
			Guess   *pyGuess       `json:"guess"`
			Tracks  []string       `json:"tracks"`
			Pairs   map[string]int `json:"pairs"`
			Guesses []pyGuess      `json:"guesses"`
		} `json:"playlists"`
		Ratios [][3]any `json:"ratios"`
	}
	if err := json.Unmarshal(b, &want); err != nil {
		t.Fatal(err)
	}
	diffs := 0
	report := func(format string, args ...any) {
		diffs++
		if diffs <= 15 {
			t.Errorf(format, args...)
		}
	}
	for _, c := range want.Playlists {
		g := GuessAlbum(c.Title, c.Entries)
		if (g == nil) != (c.Guess == nil) || (g != nil && *g != c.Guess.guess()) {
			report("GuessAlbum(%q): python %+v, go %+v", c.Title, c.Guess, g)
			continue
		}
		if g == nil {
			continue
		}
		var gs []Guess
		for _, x := range c.Guesses {
			gs = append(gs, x.guess())
		}
		if got := Guesses(*g); !reflect.DeepEqual(got, gs) {
			report("Guesses(%+v): python %+v, go %+v", *g, gs, got)
		}
		pairs := map[string]int{}
		for i, j := range MatchTracks(c.Entries, c.Tracks, *g) {
			pairs[itoa(i)] = j
		}
		if !reflect.DeepEqual(pairs, c.Pairs) && !(len(pairs) == 0 && len(c.Pairs) == 0) {
			report("MatchTracks(%q): python %v, go %v", c.Title, c.Pairs, pairs)
		}
	}
	for _, r := range want.Ratios {
		a, b := r[0].(string), r[1].(string)
		if got := ratio(a, b); math.Abs(got-r[2].(float64)) > 0 {
			report("ratio(%q, %q): python %v, go %v", a, b, r[2], got)
		}
	}
	t.Logf("%d playlists, %d ratios, %d differences", len(want.Playlists), len(want.Ratios), diffs)
	if diffs > 0 {
		t.Errorf("%d differences", diffs)
	}
}

type pyGuess struct {
	Artist *string `json:"artist"`
	Album  string  `json:"album"`
	Year   *string `json:"year"`
	Said   bool    `json:"said"`
}

func (g pyGuess) guess() Guess {
	out := Guess{Album: g.Album, Said: g.Said}
	if g.Artist != nil {
		out.Artist = *g.Artist
	}
	if g.Year != nil {
		out.Year = *g.Year
	}
	return out
}

func itoa(i int) string { return strconv.Itoa(i) }
