// Package parity: the Go server answers as the Python server it replaced did.
//
// The Python server's answers were recorded once (golden/), on a small
// committed library of real media (fixture/: tagged songs with and without
// cover art, videos with captions and chapters, lyrics, playlists, favorites,
// progress). This test builds that library at a fixed path with fixed times,
// indexes it with the Go indexer, sends the same reads and a script of writes
// to the Go server, and compares status, the headers clients rely on and the
// bodies (JSON parsed, everything else by hash) with the recording, plus
// every index table. Downloads go through a fake yt-dlp (fakeytdlp/).
//
//	go test ./parity              compare (go test ./... runs it)
//	go test ./parity -update      rewrite the goldens from the Go server, for a
//	                              deliberate change: review the diff
//
// Needs ffmpeg.
package parity

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

var update = flag.Bool("update", false, "rewrite the goldens from the Go server (then review the diff)")

const mtime = 1767225600 // 2026-01-01; each file and folder a second apart, in path order

var (
	// A fixed path and fixed times: pictures' fingerprints hash absolute paths and mtimes.
	lib         = filepath.Join(os.TempDir(), "tubegrab-parity")
	playlistIDs = []string{"aaaaaaaaaa", "bbbbbbbbbb", "cccccccccc"}
)

// lessPath: Python's Path ordering (part by part).
func lessPath(a, b string) bool {
	pa, pb := strings.Split(a, "/"), strings.Split(b, "/")
	for i := 0; i < len(pa) && i < len(pb); i++ {
		if pa[i] != pb[i] {
			return pa[i] < pb[i]
		}
	}
	return len(pa) < len(pb)
}

func buildLibrary(t *testing.T) {
	os.RemoveAll(lib)
	var paths []string
	err := filepath.WalkDir("fixture", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel("fixture", path)
		dest := filepath.Join(lib, rel)
		if d.IsDir() {
			if rel != "." {
				paths = append(paths, rel)
			}
			return os.MkdirAll(dest, 0o755)
		}
		paths = append(paths, rel)
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(dest, b, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Slice(paths, func(i, j int) bool { return lessPath(paths[i], paths[j]) })
	for i, p := range paths {
		at := time.Unix(int64(mtime+i+1), 0)
		os.Chtimes(filepath.Join(lib, p), at, at)
	}
	os.Chtimes(lib, time.Unix(mtime, 0), time.Unix(mtime, 0))
}

func goTool() string {
	if g := filepath.Join(runtime.GOROOT(), "bin", "go"); fileExists(g) {
		return g
	}
	return "go"
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

// readSources reads the server's code. (go test caches a test's result until
// the files it read change; the server is built from these, not imported.)
func readSources(t *testing.T) {
	filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && (d.Name() == "fixture" || d.Name() == "golden" || d.Name() == "bin") {
			return filepath.SkipDir
		}
		if n := d.Name(); strings.HasSuffix(n, ".go") || n == "go.mod" || n == "go.sum" {
			os.ReadFile(path)
		}
		return nil
	})
}

func build(t *testing.T, pkg, name string) string {
	exe := lib + "-" + name
	cmd := exec.Command(goTool(), "build", "-o", exe, pkg)
	cmd.Dir = ".."
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build %s: %v\n%s", pkg, err, out)
	}
	return exe
}

var indexTables = []struct{ table, cols, order string }{ // the indexer must build these rows
	{"caption_state", "*", "name"}, {"captions", "rowid, text, name, start, i", "rowid"},
	{"collections", "key, section, updated, data", "key"}, {"colors", "*", "tv"}, {"dirs", "*", "path"},
	{"files", "*", "name"}, {"plays", "*", "ref"}, {"progress", "*", "ref"},
}

func readIndex(t *testing.T) map[string]any {
	db, err := sql.Open("sqlite", filepath.Join(lib, ".meta", "library.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	out := map[string]any{}
	for _, it := range indexTables {
		rows, err := db.Query(fmt.Sprintf("SELECT %s FROM %s ORDER BY %s", it.cols, it.table, it.order))
		if err != nil {
			t.Fatal(err)
		}
		cols, _ := rows.Columns()
		list := []any{}
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			rows.Scan(ptrs...)
			row := map[string]any{}
			for i, c := range cols {
				switch v := vals[i].(type) {
				case []byte:
					row[c] = string(v)
				default:
					row[c] = v
				}
			}
			list = append(list, row)
		}
		rows.Close()
		out[it.table] = list
	}
	return out
}

// nearColour: placeholder colours within 4 per channel (an average of the
// original or of its grid-sized copy, depending on which existed first;
// ffmpeg versions differ too).
func nearColour(a, b any) bool {
	x, ok1 := a.(string)
	y, ok2 := b.(string)
	if !ok1 || !ok2 || len(x) != 7 || len(y) != 7 {
		return equal(a, b)
	}
	for i := 1; i < 7; i += 2 {
		p, _ := strconv.ParseInt(x[i:i+2], 16, 0)
		q, _ := strconv.ParseInt(y[i:i+2], 16, 0)
		if p-q > 4 || q-p > 4 {
			return false
		}
	}
	return true
}

func compareIndex(want, got map[string]any) []string {
	var out []string
	for _, it := range indexTables {
		a, _ := want[it.table].([]any)
		b, _ := got[it.table].([]any)
		if len(a) != len(b) {
			out = append(out, fmt.Sprintf("index %s: %d rows expected, %d built", it.table, len(a), len(b)))
		}
		for i := 0; i < len(a) && i < len(b); i++ {
			x, y := a[i].(map[string]any), b[i].(map[string]any)
			keys := make([]string, 0, len(x))
			for k := range x {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				if it.table == "colors" && k == "color" && nearColour(x[k], y[k]) {
					continue
				}
				if !equal(x[k], y[k]) || !sameType(x[k], y[k]) {
					var what any
					for _, f := range []string{"name", "key", "path", "ref", "tv", "rowid"} {
						if v := x[f]; v != nil && v != "" {
							what = v
							break
						}
					}
					out = append(out, fmt.Sprintf("index %s %s %s: %s expected, %s built", it.table, repr(what), k, repr(x[k]), repr(y[k])))
				}
			}
		}
	}
	return out
}

type answer struct {
	status  int
	headers http.Header
	body    []byte
}

// Headers clients rely on. (ETag values and dates differ by design;
// revalidation is checked on its own.)
var (
	headers          = []string{"cache-control", "content-range", "accept-ranges", "content-disposition"}
	headersIfNotJSON = []string{"content-length"}
	nowRe            = regexp.MustCompile(`\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d{1,6})?\+00:00`)
	coverName        = regexp.MustCompile(`[0-9a-f]{10}\.jpg`)
)

// record: what is compared of an answer: status, type, the headers clients
// rely on, and the body (JSON, normalised when ids are given; else its hash).
func record(a answer, ids []string) map[string]any {
	ctype := strings.TrimSpace(strings.Split(a.headers.Get("Content-Type"), ";")[0])
	out := map[string]any{"status": a.status, "type": ctype}
	if a.status == 204 || a.status == 304 || a.status == 416 {
		out["type"] = nil // (no body, no type)
	}
	hs := map[string]any{}
	want := headers
	if ctype != "application/json" {
		want = append(append([]string{}, headers...), headersIfNotJSON...)
	}
	for _, h := range want {
		if vs := a.headers.Values(h); len(vs) > 0 {
			v := vs[0]
			if h == "content-disposition" { // (inline; a filename only names a cached copy)
				v = strings.Split(v, ";")[0]
			}
			hs[h] = v
		}
	}
	out["headers"] = hs
	switch {
	case a.status == 304 || a.status == 416 || len(a.body) == 0:
		out["body"] = nil
	case ctype == "application/json":
		v, err := decodeJSON(a.body)
		if err != nil {
			out["json"] = "unparsable: " + string(a.body)
		} else if ids != nil {
			out["json"] = normalise(v, ids)
		} else {
			out["json"] = v
		}
	default:
		sum := sha256.Sum256(a.body)
		out["sha256"] = hex.EncodeToString(sum[:])
	}
	return out
}

// normalise: what may differ between two runs: times → <now>, new ids →
// <P0>…, upload versions → <v>, uploaded covers' names → <cover>, and picture
// fingerprints (tv), which hash an uploaded cover's name and time.
func normalise(v any, ids []string) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range x {
			if (k == "cover_upload" || k == "tv") && e != nil {
				out[normalise(k, ids).(string)] = "<v>"
			} else {
				out[normalise(k, ids).(string)] = normalise(e, ids)
			}
		}
		if _, ok := x["upload"]; ok {
			out["upload"] = "<v>"
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = normalise(e, ids)
		}
		return out
	case string:
		for i, id := range ids {
			if x == id {
				return fmt.Sprintf("<P%d>", i)
			}
		}
		return coverName.ReplaceAllString(nowRe.ReplaceAllString(x, "<now>"), "<cover>")
	}
	return v
}

func compareAnswers(what string, want, got map[string]any, randomIn map[string]bool) []string {
	if !equal(want["status"], got["status"]) {
		return []string{fmt.Sprintf("%s: status %s expected, %s given", what, repr(want["status"]), repr(got["status"]))}
	}
	var out []string
	for _, k := range []string{"type", "headers"} {
		if !equal(want[k], got[k]) {
			out = append(out, fmt.Sprintf("%s: %s %s expected, %s given", what, k, repr(want[k]), repr(got[k])))
		}
	}
	_, wantJSON := want["json"]
	_, wantHash := want["sha256"]
	switch {
	case randomIn != nil:
		if got["random"] != true {
			out = append(out, fmt.Sprintf("%s: a random pick outside the expected names", what))
		}
	case wantJSON && !equal(want["json"], got["json"]):
		out = append(out, fmt.Sprintf("%s: JSON differs (expected vs given):\n%s", what, jsonDiff(want["json"], got["json"], "$")))
	case wantHash && !equal(want["sha256"], got["sha256"]):
		out = append(out, what+": body differs")
	}
	return out
}

// quote: urllib.parse.quote(s, safe="/?=&").
func quote(s string) string {
	var b strings.Builder
	for _, c := range []byte(s) {
		if 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || strings.IndexByte("_.-~/?=&", c) >= 0 {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

const none = "\x00none" // (Python's None in a set of names)

type read struct {
	url      string
	headers  map[string]string
	randomIn map[string]bool
}

func fixtureNames() []string {
	var names []string
	filepath.WalkDir("fixture", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel("fixture", path)
		if d.IsDir() && d.Name() == ".meta" {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			names = append(names, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(names)
	return names
}

// requests: every read.
func requests() []read {
	names := fixtureNames()
	album, singles := "Music/Björk/Post (1995)", "Music/Primus/Singles"
	plain := func(u string) read { return read{url: u} }
	out := []read{plain("/api/library"), plain("/api/progress"), plain("/api/favorites"), plain("/api/dislikes"), plain("/api/playlists")}
	for _, pid := range append(append([]string{}, playlistIDs...), "dddddddddd", "nope") {
		out = append(out, plain("/api/playlists/"+pid), plain("/playlist-cover/"+pid), plain("/playlist-cover/"+pid+"?v=1"))
	}
	out = append(out, plain("/collection-cover/0123456789.jpg"), plain("/collection-cover/0123456789.jpg?full=1"),
		plain("/collection-cover/zz.jpg"), plain("/collection-cover/9999999999.jpg"))
	files := []string{"/api/files", "/api/files?section=Music", "/api/files?section=videos", "/api/files?kind=audio",
		"/api/files?kind=video&sort=old", "/api/files?dir=" + album, "/api/files?dir=" + singles,
		"/api/files?dir=Videos/Music Theory", "/api/files?dir=Playlists/Road Trip", "/api/files?dir=",
		"/api/files?fav=1", "/api/files?q=bjork", "/api/files?q=BJÖRK army", "/api/files?q=acdc",
		"/api/files?q=ac dc", "/api/files?q=AC/DC bells", "/api/files?q=100%", "/api/files?q=_",
		"/api/files?only=names", "/api/files?only=names&section=Music&sort=artist", "/api/files?limit=2&offset=1",
		"/api/files?limit=0", "/api/files?limit=99999", "/api/files?offset=-5", "/api/files?limit=x",
		"/api/files?offset=1.5"}
	for _, s := range []string{"new", "old", "title", "artist", "plays", "played", "size", "long", "auto", "bogus"} {
		files = append(files, "/api/files?sort="+s)
	}
	for _, u := range files {
		out = append(out, plain(quote(u)))
	}
	for _, n := range names {
		for _, u := range []string{"/api/watch/" + n, "/api/transcript/" + n, "/api/lyrics/" + n, "/thumb/" + n,
			"/thumb/" + n + "?own=1&v=2", "/thumb/" + n + "?full=1", "/media/" + n} {
			out = append(out, plain(quote(u)))
		}
	}
	for _, pid := range playlistIDs {
		for _, n := range names[:6] {
			out = append(out, plain(quote("/api/watch/"+n+"?list="+pid)))
		}
	}
	media := quote("/media/Videos/Music Theory/Bass Clef Basics.mp4")
	for _, rng := range []string{"bytes=0-9", "bytes=10-", "bytes=-100", "bytes=0-999999999", "bytes=99999999-", "bytes=5-2",
		"bytes=abc", "bytes=0-1,4-5", "items=0-5", " bytes=1-2 ", "bytes=-", "bytes=00-00"} {
		out = append(out, read{url: media, headers: map[string]string{"Range": rng}})
	}
	for _, bad := range []string{"/api/watch/nope.mp4", "/media/../etc/passwd", "/media/.meta/index.json", "/media/Music",
		"/thumb/Music/Björk", "/api/transcript/x", "/api/lyrics/x", "/api/nothing", "/thumb/"} {
		out = append(out, plain(quote(bad)))
	}
	for _, s := range []string{"bass", "bass clef", "BASS", "talk", "talking", "ba", "  ", "clef again", `" OR *`, "G B", "the"} {
		out = append(out, plain(quote("/api/search?q="+s)))
	}
	under := func(prefix string) map[string]bool {
		m := map[string]bool{}
		for _, n := range names {
			if strings.HasPrefix(n, prefix) {
				m[n] = true
			}
		}
		return m
	}
	every, everyOrNone := under(""), under("")
	everyOrNone[none] = true
	out = append(out,
		read{url: quote("/api/random?dir=" + album), randomIn: under(album + "/")},
		read{url: "/api/random?artist=Primus", randomIn: under("Music/Primus/")},
		read{url: "/api/random?list=aaaaaaaaaa", randomIn: every},
		read{url: "/api/random?list=bbbbbbbbbb", randomIn: map[string]bool{none: true}},
		read{url: "/api/random", randomIn: map[string]bool{none: true}},
		read{url: "/api/random?artist=%25", randomIn: everyOrNone})
	return out
}

// ---------------------------------------------------------------- writes
// A script of writes from the library as the reads left it; its answers, the
// .meta files and a set of reads afterwards, with times and new ids normalised.

const (
	army  = "Music/Björk/Post (1995)/01 - Army of Me.m4a"
	hyper = "Music/Björk/Post (1995)/02 - Hyper-ballad.m4a"
	bells = "Music/AC-DC/Back in Black (1980)/01 - Hells Bells.m4a"
	tommy = "Music/Primus/Singles/Tommy the Cat.m4a"
	clef  = "Videos/Music Theory/Bass Clef Basics.mp4"
	old   = "Videos/Legacy/Old Upload [abcdefghijk].mp4"
)

type upload struct {
	name string
	data []byte
	form map[string]string
}

type step struct {
	method, url string
	payload     any // nil, a JSON value, or an upload
	headers     map[string]string
}

type obj = map[string]any

func writeSteps(t *testing.T) []step {
	jpg, err := os.ReadFile("upload.jpg")
	if err != nil {
		t.Fatal(err)
	}
	s := func(method, url string, payload any) step { return step{method: method, url: url, payload: payload} }
	return []step{
		s("POST", "/api/progress", obj{"name": clef, "pos": 12.345}),
		s("POST", "/api/progress", obj{"name": clef, "watched": true}),
		s("POST", "/api/progress", obj{"name": old, "watched": false, "pos": "7.25"}),
		s("POST", "/api/progress", obj{"name": army, "pos": -3}),
		s("POST", "/api/progress", obj{"name": clef, "pos": "abc"}),
		s("POST", "/api/progress", obj{"name": clef, "pos": nil}),
		s("POST", "/api/progress", obj{"name": clef, "pos": "inf"}),
		s("POST", "/api/progress", obj{"name": clef, "pos": []any{1}}),
		s("POST", "/api/progress", obj{"name": "nope.mp4", "pos": 1}),
		s("POST", "/api/progress", obj{}),
		s("POST", "/api/played", obj{"name": army}),
		s("POST", "/api/played", obj{"name": army}),
		s("POST", "/api/played", obj{"name": tommy}),
		s("POST", "/api/played", obj{"name": 5}),
		{method: "POST", url: "/api/playerlog", payload: obj{"event": "error", "detail": "code 4\nnot allowed"},
			headers: map[string]string{"User-Agent": "Mozilla/5.0 (iPhone; CPU iPhone OS 18_1) Version/18.1 Mobile Safari"}},
		s("POST", "/api/favorites", obj{"kind": "song", "id": hyper}),
		s("POST", "/api/favorites", obj{"kind": "artist", "id": "  Melvins "}),
		s("POST", "/api/favorites", obj{"kind": "album", "id": "Music/Björk/Post (1995)"}),
		s("POST", "/api/favorites", obj{"kind": "song", "id": bells, "on": false}),
		s("POST", "/api/dislikes", obj{"kind": "artist", "id": "Primus"}),
		s("POST", "/api/dislikes", obj{"kind": "album", "id": "Music/AC-DC/Back in Black (1980)", "on": 0}),
		s("POST", "/api/favorites", obj{"kind": "planet", "id": "x"}),
		s("POST", "/api/favorites", obj{"kind": "song", "id": "  "}),
		s("POST", "/api/favorites", obj{"kind": "album", "id": "Videos/Music Theory"}),
		s("POST", "/api/favorites", obj{"kind": "song", "id": "Music/nope.m4a"}),
		s("POST", "/api/playlists", obj{"title": "  New \t list ", "items": []any{tommy, army, army, clef}, "description": " d ",
			"song_notes": obj{army: "  the one  ", clef: ""}}),
		s("POST", "/api/playlists", obj{"title": 5, "items": []any{}}),
		s("POST", "/api/playlists", obj{"items": []any{"nope.m4a"}}),
		s("POST", "/api/playlists", obj{"title": "  "}),
		s("POST", "/api/playlists", obj{"title": "x", "items": "abc"}),
		s("POST", "/api/playlists", obj{"title": "x", "song_notes": []any{"a"}}),
		s("PATCH", "/api/playlists/{P0}", obj{"title": "Renamed", "notes": " longer notes "}),
		s("PATCH", "/api/playlists/{P0}", obj{"items": []any{clef, tommy}}),
		s("PATCH", "/api/playlists/{P0}", obj{"cover_item": tommy}),
		s("PATCH", "/api/playlists/{P0}", obj{"cover_item": nil, "song_notes": obj{tommy: "cat"}}),
		s("PATCH", "/api/playlists/{P0}", obj{"cover_item": "nope.m4a"}),
		s("PATCH", "/api/playlists/{P0}", obj{"song_notes": obj{"nope.m4a": "x"}}),
		s("PATCH", "/api/playlists/{P0}", obj{"title": ""}),
		s("PATCH", "/api/playlists/zzzzzzzzzz", obj{"title": "x"}),
		s("POST", "/api/playlists/{P0}/cover", upload{name: "me.jpg", data: jpg}),
		s("POST", "/api/playlists/{P0}/cover", upload{name: "notes.txt", data: []byte("hello there, not a picture")}),
		s("POST", "/api/playlists/{P0}/cover", nil),
		s("POST", "/api/playlists/zzzzzzzzzz/cover", upload{name: "me.jpg", data: jpg}),
		s("PATCH", "/api/playlists/aaaaaaaaaa", obj{"items": []any{bells, army}}),
		s("DELETE", "/api/playlists/cccccccccc", nil),
		s("DELETE", "/api/playlists/cccccccccc", nil),
		// covers
		s("POST", "/api/collections/cover", obj{"key": "Music/Björk/Post (1995)", "name": army}),
		s("POST", "/api/collections/cover", obj{"key": "Music/Björk/Post (1995)", "name": bells}),
		s("POST", "/api/collections/cover", obj{"key": "Videos/Music Theory", "name": "Videos/Music Theory/Treble Clef.mp4"}),
		s("POST", "/api/collections/cover/upload", upload{name: "me.jpg", data: jpg, form: map[string]string{"key": "Videos/Legacy"}}),
		s("POST", "/api/collections/cover/upload", upload{name: "me.jpg", data: jpg, form: map[string]string{"key": "Music/AC-DC/Back in Black (1980)"}}),
		s("POST", "/api/collections/cover/upload", upload{name: "x.txt", data: []byte("nope"), form: map[string]string{"key": "Videos/Legacy"}}),
		s("POST", "/api/collections/cover/upload", upload{name: "me.jpg", data: jpg, form: map[string]string{"key": "Videos/Nope"}}),
		// notes on songs (the player's Notes tab)
		s("POST", "/api/notes/"+army, obj{"text": "  ## Lesson\n**Tempo:** 111 BPM  "}),
		s("GET", "/api/watch/"+army, nil),
		s("POST", "/api/notes/"+bells, obj{"text": "a note to keep"}),
		s("POST", "/api/notes/nope.mp4", obj{"text": "x"}),
		s("POST", "/api/notes/"+army, obj{"note": "x"}),
		s("POST", "/api/notes/"+army, obj{"text": ""}),
		s("GET", "/api/watch/"+army, nil),
		// by the filing rules
		s("POST", "/api/lyrics/"+tommy, nil),
		s("POST", "/api/lyrics/Music/nope.m4a", nil),
		s("POST", "/api/move", obj{"to": "Music", "name": "Videos/Music Theory/Treble Clef.mp4"}),
		s("POST", "/api/move", obj{"to": "Videos", "name": tommy}),
		s("POST", "/api/move", obj{"to": "Videos", "key": "Music/Björk/Post (1995)"}),
		s("POST", "/api/move", obj{"to": "Music", "key": "Playlists/Road Trip"}),
		s("POST", "/api/move", obj{"to": "Mars", "key": "Videos/Legacy"}),
		s("POST", "/api/move", obj{"to": "Music", "name": "nope.mp4"}),
		s("POST", "/api/collections/edit", obj{"key": "Music/AC-DC/Back in Black (1980)", "title": "Back In Black",
			"artist": "AC/DC", "year": "1980"}),
		s("POST", "/api/collections/edit", obj{"key": "Videos/Legacy", "title": "Old Stuff"}),
		s("POST", "/api/collections/edit", obj{"key": "Videos/Old Stuff", "title": ""}),
		s("POST", "/api/collections/edit", obj{"key": "Videos/Old Stuff", "title": "x", "year": "19"}),
		// deleting
		s("POST", "/api/files/delete", obj{"name": "Videos/Music Theory/Bass Clef Basics.mp4"}),
		s("POST", "/api/files/delete", obj{"name": "nope.mp4"}),
		s("POST", "/api/collections/delete", obj{"key": "Music/Primus"}),
		s("POST", "/api/collections/delete", obj{"key": "Videos/Old Stuff"}),
		s("POST", "/api/collections/delete", obj{"key": "Videos/Nope"}),
		// settings: YouTube cookies (counts only, never the values)
		s("GET", "/api/settings", nil),
		s("POST", "/api/settings/cookies", obj{"text": ".google.com\tTRUE\t/\tTRUE\t0\tNID\tx\n"}),
		s("POST", "/api/settings/cookies", obj{"text": "SID=abc"}),
		s("POST", "/api/settings/cookies", obj{"text": 5}),
		s("POST", "/api/settings/cookies", obj{"text": "# Netscape HTTP Cookie File\n.youtube.com\tTRUE\t/\tTRUE\t4102444800\tSID\tfake\n" +
			".youtube.com\tTRUE\t/\tTRUE\t1000\tOLD\tfake\n"}),
		s("GET", "/api/settings", nil),
		s("DELETE", "/api/settings/cookies", nil),
		s("GET", "/api/settings", nil),
		// downloads (a fake yt-dlp: fakeytdlp/)
		s("POST", "/api/download", obj{"url": "https://youtu.be/first-song", "format": "1080p"}),
		s("POST", "/api/download", obj{"url": "https://youtu.be/dlfail", "playlist": false}),
		s("POST", "/api/download", obj{"url": "HTTPS://youtu.be/refused"}),
		s("POST", "/api/download", obj{"url": "  "}),
		s("POST", "/api/download", obj{"url": "ftp://example.com/x"}),
		s("POST", "/api/download", obj{"url": "https://youtu.be/x", "format": "8k"}),
		s("POST", "/api/download", obj{"url": "https://youtu.be/x", "format": 5}),
		s("WAIT", "/api/jobs", nil),
		s("POST", "/api/files/delete", obj{"name": "settle.mp4"}), // an edit: the index catches up before it answers
		s("POST", "/api/jobs/{J0}/cancel", nil),
		s("POST", "/api/jobs/nope/cancel", nil),
		s("GET", "/api/jobs", nil),
	}
}

var (
	readsAfter = []string{"/api/playlists", "/api/playlists/{P0}", "/api/playlists/aaaaaaaaaa", "/api/favorites", "/api/dislikes",
		"/api/progress", "/api/library", "/api/files?sort=plays", "/api/files?fav=1", "/api/files?sort=title"}
	metaFiles    = []string{"progress.json", "plays.json", "favorites.json", "dislikes.json", "folders.json", "playlists.json", "index.json", "notes.json"}
	expected5xx  = map[string]bool{"POST /api/lyrics/" + tommy: true} // LRCLIB is offline here: 502
	downloadsEnd = [][2]string{{"HTTPS://youtu.be/refused", "error"}, {"https://youtu.be/dlfail", "error"},
		{"https://youtu.be/first-song", "complete"}}
)

type asker func(method, url string, payload any, headers map[string]string) answer

func httpAsk(t *testing.T, base string) asker {
	client := &http.Client{Timeout: 30 * time.Second}
	return func(method, u string, payload any, hdrs map[string]string) answer {
		var body io.Reader
		ctype := ""
		switch p := payload.(type) {
		case nil:
		case upload:
			var b bytes.Buffer
			w := multipart.NewWriter(&b)
			w.SetBoundary("tubegrabparity")
			keys := make([]string, 0, len(p.form))
			for k := range p.form {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				w.WriteField(k, p.form[k])
			}
			f, _ := w.CreateFormFile("file", p.name)
			f.Write(p.data)
			w.Close()
			body, ctype = &b, w.FormDataContentType()
		default:
			b, _ := json.Marshal(p)
			body, ctype = bytes.NewReader(b), "application/json"
		}
		req, err := http.NewRequest(method, base+u, body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Accept-Encoding", "identity")
		if ctype != "" {
			req.Header.Set("Content-Type", ctype)
		}
		for k, v := range hdrs {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, u, err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return answer{resp.StatusCode, resp.Header, b}
	}
}

func fill(template string, ids, jobs []string) string {
	for i := len(ids) - 1; i >= 0; i-- { // (P10 before P1)
		template = strings.ReplaceAll(template, fmt.Sprintf("{P%d}", i), ids[i])
	}
	for i := len(jobs) - 1; i >= 0; i-- {
		template = strings.ReplaceAll(template, fmt.Sprintf("{J%d}", i), jobs[i])
	}
	return template
}

func jsonOf(a answer) map[string]any {
	v, _ := decodeJSON(a.body)
	m, _ := v.(map[string]any)
	return m
}

func runWrites(t *testing.T, ask asker) map[string]any {
	var ids, jobs []string
	var answers []any
	for _, st := range writeSteps(t) {
		u := fill(st.url, ids, jobs)
		if st.method == "WAIT" { // until no download is queued or running
			for i := 0; i < 300; i++ {
				busy := false
				list, _ := jsonOf(ask("GET", u, nil, nil))["jobs"].([]any)
				for _, j := range list {
					s := j.(map[string]any)["status"]
					busy = busy || s == "queued" || s == "downloading"
				}
				if !busy {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
			continue
		}
		a := ask(st.method, quote(u), st.payload, st.headers)
		answers = append(answers, [3]any{st.method, st.url, a})
		if st.method == "POST" && st.url == "/api/playlists" && a.status == 200 {
			ids = append(ids, jsonOf(a)["playlist"].(map[string]any)["id"].(string))
		}
		if st.method == "POST" && st.url == "/api/download" && a.status == 200 {
			jobs = append(jobs, jsonOf(a)["job"].(map[string]any)["id"].(string))
		}
	}
	ids = append(ids, jobs...) // (normalised like playlist ids: <P…>)
	recorded := []any{}
	for _, x := range answers {
		r := x.([3]any)
		recorded = append(recorded, map[string]any{"method": r[0], "url": r[1], "answer": record(r[2].(answer), ids)})
	}
	reads := []any{}
	for _, u := range readsAfter {
		reads = append(reads, map[string]any{"url": u, "answer": record(ask("GET", quote(fill(u, ids, nil)), nil, nil), ids)})
	}
	files := map[string]any{}
	for _, f := range metaFiles {
		b, err := os.ReadFile(filepath.Join(lib, ".meta", f))
		if err != nil {
			files[f] = nil
			continue
		}
		v, err := decodeJSON(b)
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		files[f] = normalise(v, ids)
	}
	return map[string]any{"answers": recorded, "reads": reads, "files": files}
}

func runReads(ask asker) []any {
	out := []any{}
	for _, r := range requests() {
		a := record(ask("GET", r.url, nil, r.headers), nil)
		if js, ok := a["json"].(map[string]any); ok && r.randomIn != nil { // (a random pick: checked by membership, not recorded)
			name, _ := js["name"].(string)
			if js["name"] == nil {
				name = none
			}
			a["json"], a["random"] = nil, r.randomIn[name]
		}
		hs := map[string]any{}
		for k, v := range r.headers {
			hs[k] = v
		}
		out = append(out, map[string]any{"url": r.url, "headers": hs, "answer": a})
	}
	return out
}

// revalidation: an answer's ETag, sent back, gets 304 and no body.
func revalidation(ask asker) []string {
	var bad []string
	for _, u := range []string{"/api/library", "/api/files?section=Music", "/api/playlists", "/api/favorites", "/api/progress"} {
		tag := ask("GET", u, nil, nil).headers.Get("Etag")
		again := ask("GET", u, nil, map[string]string{"If-None-Match": tag})
		if tag == "" || again.status != 304 || len(again.body) > 0 {
			bad = append(bad, fmt.Sprintf("%s: ETag %q gave %d on revalidation", u, tag, again.status))
		}
	}
	return bad
}

// writeChecks: agreeing with the recording on a failure is no pass: no server
// errors but the one expected, and the downloads really ran.
func writeChecks(w map[string]any) []string {
	var out []string
	for _, x := range w["answers"].([]any) {
		a := x.(map[string]any)
		ans := a["answer"].(map[string]any)
		status, _ := ans["status"].(json.Number).Int64()
		if status >= 500 && !expected5xx[a["method"].(string)+" "+a["url"].(string)] {
			out = append(out, fmt.Sprintf("%s %s failed with %d: %s", a["method"], a["url"], status, repr(ans["json"])))
		}
		if a["url"] == "/api/jobs" && status == 200 {
			var ended [][2]string
			for _, j := range ans["json"].(map[string]any)["jobs"].([]any) {
				jm := j.(map[string]any)
				ended = append(ended, [2]string{jm["url"].(string), jm["status"].(string)})
			}
			sort.Slice(ended, func(i, k int) bool {
				if ended[i][0] != ended[k][0] {
					return ended[i][0] < ended[k][0]
				}
				return ended[i][1] < ended[k][1]
			})
			if fmt.Sprint(ended) != fmt.Sprint(downloadsEnd) {
				out = append(out, fmt.Sprintf("downloads ended %v, expected %v", ended, downloadsEnd))
			}
		}
	}
	return out
}

func compareWrites(want, got map[string]any) []string {
	var out []string
	wa, ga := want["answers"].([]any), got["answers"].([]any)
	for i := 0; i < len(wa) && i < len(ga); i++ {
		a, b := wa[i].(map[string]any), ga[i].(map[string]any)
		out = append(out, compareAnswers(fmt.Sprintf("%s %s", a["method"], a["url"]), a["answer"].(map[string]any), b["answer"].(map[string]any), nil)...)
	}
	wr, gr := want["reads"].([]any), got["reads"].([]any)
	for i := 0; i < len(wr) && i < len(gr); i++ {
		a, b := wr[i].(map[string]any), gr[i].(map[string]any)
		out = append(out, compareAnswers(fmt.Sprintf("after the writes, GET %s", a["url"]), a["answer"].(map[string]any), b["answer"].(map[string]any), nil)...)
	}
	wf, gf := want["files"].(map[string]any), got["files"].(map[string]any)
	for _, f := range metaFiles {
		if !equal(wf[f], gf[f]) {
			out = append(out, fmt.Sprintf("after the writes, .meta/%s differs (expected vs given):\n%s", f, jsonDiff(wf[f], gf[f], "$")))
		}
	}
	return out
}

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func runGo(t *testing.T) map[string]any {
	exe, ytdlp := build(t, "./cmd/tubegrab", "server"), build(t, "./parity/fakeytdlp", "yt-dlp")
	defer os.Remove(exe)
	defer os.Remove(ytdlp)
	root, _ := filepath.Abs("../..")
	env := append(os.Environ(), "TUBEGRAB_BASE="+root, "TUBEGRAB_DOWNLOADS="+lib, "TUBEGRAB_OFFLINE=1",
		"TUBEGRAB_HOUSEKEEPING=0", "TUBEGRAB_YTDLP="+ytdlp, "FAKE_YTDLP_BYTES=1")
	index := exec.Command(exe, "-index-to", filepath.Join(lib, ".meta", "library.db"))
	index.Env = env
	if out, err := index.CombinedOutput(); err != nil {
		t.Fatalf("indexing: %v\n%s", err, out)
	}
	tables := readIndex(t)
	port := freePort(t)
	var stderr bytes.Buffer
	srv := exec.Command(exe)
	srv.Env = append(env, fmt.Sprintf("TUBEGRAB_PORT=%d", port), "TUBEGRAB_HOST=127.0.0.1")
	srv.Stderr = &stderr
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { srv.Process.Kill(); srv.Wait() }()
	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	up := false
	for i := 0; i < 200 && !up; i++ {
		if resp, err := http.Get(base + "/api/progress"); err == nil {
			resp.Body.Close()
			up = true
		} else {
			time.Sleep(50 * time.Millisecond)
		}
	}
	if !up {
		t.Fatalf("the Go server didn't start: %s", stderr.String())
	}
	ask := httpAsk(t, base)
	reads := runReads(ask)
	reval := revalidation(ask)
	writes := runWrites(t, ask)
	return map[string]any{"index": tables, "reads": reads, "revalidation": reval, "writes": writes}
}

func TestParity(t *testing.T) {
	if testing.Short() {
		t.Skip("the parity check builds and runs the server")
	}
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Fatal("ffmpeg is needed for the parity check")
	}
	readSources(t)
	buildLibrary(t)
	defer os.RemoveAll(lib)
	raw := runGo(t)
	failures := raw["revalidation"].([]string)
	got := map[string]any{}
	for _, part := range []string{"index", "reads", "writes"} {
		got[part] = roundTrip(raw[part])
	}
	failures = append(failures, writeChecks(got["writes"].(map[string]any))...)
	if *update {
		if len(failures) > 0 {
			for _, f := range failures {
				t.Error(f)
			}
			t.Fatal("not updating the goldens while these fail")
		}
		for _, part := range []string{"index", "reads", "writes"} {
			if err := os.WriteFile(filepath.Join("golden", part+".json"), []byte(dumps(got[part])+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		t.Logf("goldens rewritten from the Go server (%d reads, %d writes): review the diff",
			len(got["reads"].([]any)), len(got["writes"].(map[string]any)["answers"].([]any)))
		return
	}
	want := map[string]any{}
	for _, part := range []string{"index", "reads", "writes"} {
		b, err := os.ReadFile(filepath.Join("golden", part+".json"))
		if err != nil {
			t.Fatal(err)
		}
		if want[part], err = decodeJSON(b); err != nil {
			t.Fatal(err)
		}
	}
	failures = append(failures, compareIndex(want["index"].(map[string]any), got["index"].(map[string]any))...)
	checks := requests()
	wantReads, gotReads := want["reads"].([]any), got["reads"].([]any)
	if len(wantReads) != len(checks) {
		failures = append(failures, fmt.Sprintf("%d reads recorded but %d asked: record again (-update)", len(wantReads), len(checks)))
	}
	for i := 0; i < len(checks) && i < len(wantReads) && i < len(gotReads); i++ {
		u, _ := url.PathUnescape(checks[i].url)
		what := "GET " + u
		if len(checks[i].headers) > 0 {
			what += fmt.Sprintf(" %v", checks[i].headers)
		}
		failures = append(failures, compareAnswers(what, wantReads[i].(map[string]any)["answer"].(map[string]any),
			gotReads[i].(map[string]any)["answer"].(map[string]any), checks[i].randomIn)...)
	}
	failures = append(failures, compareWrites(want["writes"].(map[string]any), got["writes"].(map[string]any))...)
	for _, f := range failures {
		t.Error("✗ " + strings.ReplaceAll(strings.TrimRight(f, "\n"), "\n", "\n   "))
	}
	t.Logf("index tables, %d reads and %d writes compared, %d difference(s)", len(checks),
		len(got["writes"].(map[string]any)["answers"].([]any)), len(failures))
}
