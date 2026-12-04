package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// A stand-in TubeGrab: three songs (one disliked, one hearted), two albums, a playlist.
func fakeTubeGrab(t *testing.T, posted *[]string) {
	t.Helper()
	files := `[
	 {"id": "aaaaaaaaaaa", "name": "Music/Björk/Post (1995)/01 - Army of Me.m4a", "kind": "audio", "collection": "Music/Björk/Post (1995)",
	  "artist": "Björk", "album": "Post", "title": "Army of Me", "year": "1995", "duration": 234.5, "plays": 3, "last_played": "2026-01-01T00:00:00+00:00"},
	 {"id": "bbbbbbbbbbb", "name": "Music/Björk/Post (1995)/02 - Hyper-ballad.m4a", "kind": "audio", "collection": "Music/Björk/Post (1995)",
	  "artist": "Björk", "album": "Post", "title": "Hyper-ballad", "year": "1995", "duration": 321, "plays": 0, "last_played": null},
	 {"id": null, "name": "Music/Primus/Singles/Tommy.m4a", "kind": "audio", "collection": "Music/Primus/Singles",
	  "artist": "Primus", "album": null, "title": "Tommy", "year": null, "duration": 60, "plays": 1, "last_played": null}]`
	answers := map[string]string{
		"/api/library": `{"collections": [
		  {"key": "Music/Björk/Post (1995)", "section": "Music", "kind": "album", "artist": "Björk", "title": "Post", "year": "1995", "count": 2, "genres": ["art pop", "trip hop"]},
		  {"key": "Music/Primus/Singles", "section": "Music", "kind": "singles", "artist": "Primus", "title": "Singles", "year": null, "count": 1, "genres": []},
		  {"key": "Videos/X", "section": "Videos", "kind": "channel", "artist": "X", "title": "X", "count": 1}]}`,
		"/api/favorites": `{"songs": ["aaaaaaaaaaa:audio"], "albums": [], "artists": []}`,
		"/api/dislikes":  `{"songs": ["path:Music/Primus/Singles/Tommy.m4a"], "albums": [], "artists": []}`,
		"/api/files":     `{"total": 3, "files": ` + files + `}`,
		"/api/playlists": `{"playlists": [{"id": "p1", "title": "Mix", "count": 1, "duration": 150, "description": ""}]}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			b, _ := io.ReadAll(r.Body)
			*posted = append(*posted, r.Method+" "+r.URL.Path+" "+string(b))
			fmt.Fprint(w, `{"playlist": {"id": "p2", "title": "New", "count": 2, "duration": 555.5}}`)
			return
		}
		if r.URL.Path == "/api/files" && r.URL.Query().Get("offset") != "0" {
			fmt.Fprint(w, `{"total": 3, "files": []}`)
			return
		}
		a, ok := answers[r.URL.Path]
		if !ok {
			w.WriteHeader(404)
			fmt.Fprint(w, `{"error": "Playlist not found."}`)
			return
		}
		fmt.Fprint(w, a)
	}))
	t.Cleanup(srv.Close)
	server, public = srv.URL, "https://tube.example"
}

// tg runs a command; its output, and the exit code if it exited.
func tg(t *testing.T, input string, argv ...string) (string, int) {
	t.Helper()
	var b strings.Builder
	out, stdin = &b, strings.NewReader(input)
	code := -1
	exit = func(c int) { code = c; panic("exit") }
	defer func() {
		out, stdin, exit = os.Stdout, os.Stdin, os.Exit
		if r := recover(); r != nil && r != "exit" {
			panic(r)
		}
	}()
	func() {
		defer func() {
			if r := recover(); r != nil && r != "exit" {
				panic(r)
			}
		}()
		run(argv)
	}()
	return b.String(), code
}

func TestSongsLeavesDislikesOutAndMarksFavorites(t *testing.T) {
	fakeTubeGrab(t, &[]string{})
	got, _ := tg(t, "", "songs")
	want := "id\tartist\talbum\tyear\ttitle\tlength\tplays\tlast played\tgenres\tfav\n" +
		"aaaaaaaaaaa\tBjörk\tPost\t1995\tArmy of Me\t3:54\t3\t2026-01-01\tart pop, trip hop\t♥\n" +
		"bbbbbbbbbbb\tBjörk\tPost\t1995\tHyper-ballad\t5:21\t\t\tart pop, trip hop\t\n" +
		"(2 songs, 9 min)\n"
	if got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	got, _ = tg(t, "", "songs", "--disliked")
	if !strings.Contains(got, "Music/Primus/Singles/Tommy.m4a\tPrimus\tSingles\t\tTommy\t1:00\t1\t\t\t✗") {
		t.Errorf("%s", got)
	}
}

func TestFiltersFoldAccentsAndCase(t *testing.T) {
	fakeTubeGrab(t, &[]string{})
	got, _ := tg(t, "", "songs", "--artist", "BJORK", "--q", "army", "--sort", "plays")
	if strings.Count(got, "\n") != 3 || !strings.Contains(got, "Army of Me") {
		t.Errorf("%s", got)
	}
	got, _ = tg(t, "", "albums", "--genre", "TRIP", "--years=1990-1999")
	if !strings.Contains(got, "Björk\tPost\t1995\t2\tart pop, trip hop\t\tMusic/Björk/Post (1995)") || strings.Contains(got, "Primus") {
		t.Errorf("%s", got)
	}
}

func TestCreateResolvesIdsFromStdin(t *testing.T) {
	var posted []string
	fakeTubeGrab(t, &posted)
	listing, _ := tg(t, "", "songs")
	got, _ := tg(t, listing, "create", "New", "-d", "Two songs", "-")
	if got != "New · 2 songs · 9 min\nid p2 · https://tube.example/p/p2\n" {
		t.Errorf("%q", got)
	}
	var body map[string]any
	json.Unmarshal([]byte(strings.SplitN(posted[0], " ", 3)[2]), &body)
	if items := fmt.Sprint(body["items"]); items != "[Music/Björk/Post (1995)/01 - Army of Me.m4a Music/Björk/Post (1995)/02 - Hyper-ballad.m4a]" ||
		body["description"] != "Two songs" {
		t.Errorf("%v", body)
	}
}

func TestUnknownIdsAreRefused(t *testing.T) {
	var posted []string
	fakeTubeGrab(t, &posted)
	if _, code := tg(t, "", "create", "New", "zzz"); code != 1 || len(posted) != 0 {
		t.Errorf("exit %d, posted %v", code, posted)
	}
}

func TestSongNotesBlocks(t *testing.T) {
	var posted []string
	fakeTubeGrab(t, &posted)
	tg(t, "## aaaaaaaaaaa\nfirst\n\n## bbbbbbbbbbb extra words\nsecond\n## aaaaaaaaaaa\nagain\n", "notes", "p1", "--songs", "-")
	var body map[string]map[string]string
	json.Unmarshal([]byte(strings.SplitN(posted[0], " ", 3)[2]), &body)
	n := body["song_notes"]
	if n["Music/Björk/Post (1995)/01 - Army of Me.m4a"] != "again" || n["Music/Björk/Post (1995)/02 - Hyper-ballad.m4a"] != "second" {
		t.Errorf("%v", n)
	}
}

func TestDeleteOnlyListsWithoutYes(t *testing.T) {
	var posted []string
	fakeTubeGrab(t, &posted)
	got, _ := tg(t, "", "delete", "--album", "Music/Björk/Post (1995)", "aaaaaaaaaaa")
	if got != "album\tBjörk\tPost\t2 tracks\tMusic/Björk/Post (1995)\n(2 files would be deleted for good; run again with --yes once the user has agreed)\n" || len(posted) != 0 {
		t.Errorf("%q %v", got, posted)
	}
}

func TestArguments(t *testing.T) {
	fakeTubeGrab(t, &[]string{})
	if _, code := tg(t, "", "songs", "--sort", "nope"); code != 2 {
		t.Error("a bad choice was taken")
	}
	if _, code := tg(t, "", "taste", "--bottom", "--unsure"); code != 2 {
		t.Error("--bottom and --unsure together")
	}
	if _, code := tg(t, "", "songs", "--fav-an"); code != -1 { // a unique prefix
		t.Error("prefix refused")
	}
	if _, code := tg(t, "", "nope"); code != 2 {
		t.Error("an unknown command")
	}
	if _, code := tg(t, "", "dislike", "song"); code != 2 {
		t.Error("dislike without ids")
	}
	if got, _ := tg(t, "", "songs", "-h"); !strings.Contains(got, "--not-since DAYS") {
		t.Error(got)
	}
}

func TestPythonFormatting(t *testing.T) {
	v, _ := decode([]byte(`{"b": 1, "a": [0.5, 1e-05, 2.0, "it's", null, true, {"x": 1e16}]}`))
	if got := pyRepr(v); got != `{'b': 1, 'a': [0.5, 1e-05, 2.0, "it's", None, True, {'x': 1e+16}]}` {
		t.Error(got)
	}
	if signed(json.Number("0.25")) != "+0.25" || signed(json.Number("-3")) != "-3" || pyRound(2.5) != 2 {
		t.Error("signs or rounding")
	}
	if fold("Björk ÉTÉ ß") != "bjork ete ss" {
		t.Error(fold("Björk ÉTÉ ß"))
	}
}
