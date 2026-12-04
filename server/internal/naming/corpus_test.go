package naming

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"tubegrab/internal/config"
	"tubegrab/internal/meta"
)

// TestMatchesPythonOnACorpus compares MakePlan and the name clean-ups with what
// tubegrab/naming.py gave on a corpus of real metadata. It runs only when
// pointed at one (NAMING_CORPUS: a folder of <id>.json; NAMING_EXPECTED: the
// Python results, one JSON line per file), since a corpus is someone's library.
func TestMatchesPythonOnACorpus(t *testing.T) {
	dir, expected := os.Getenv("NAMING_CORPUS"), os.Getenv("NAMING_EXPECTED")
	if dir == "" || expected == "" {
		t.Skip("NAMING_CORPUS / NAMING_EXPECTED not set")
	}
	t.Setenv("TUBEGRAB_DOWNLOADS", t.TempDir())
	p, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(expected)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	names, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	sort.Strings(names)
	album := &Album{Artist: "Fan Artist", Album: "Fan Album: Deluxe", Year: "1999", URL: "https://example.com/pl",
		Tracks: map[string]Track{}, GuessArtist: "Fan Artist", GuessAlbum: "Fan Album"}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	diffs, n := 0, 0
	for i := 0; sc.Scan(); i++ {
		var want struct {
			File  string                     `json:"file"`
			Plans map[string]json.RawMessage `json:"plans"`
			Names map[string]any             `json:"names"`
		}
		if err := json.Unmarshal(sc.Bytes(), &want); err != nil {
			t.Fatal(err)
		}
		info := Info{}
		raw, _ := os.ReadFile(filepath.Join(dir, want.File))
		meta.DecodeInto(raw, &info)
		if i%3 == 0 {
			title := []rune(meta.Str(or(info["title"], "")))
			var no any
			if i%17 != 0 {
				no = i % 17
			}
			album.Tracks[meta.Str(info["id"])] = Track{No: no, Title: string(title[:min(40, len(title))])}
		}
		got := map[string]any{}
		for _, audio := range []bool{true, false} {
			for _, pm := range []bool{true, false} {
				got[fmt.Sprintf("%d%d", b2i(audio), b2i(pm))] = MakePlan(p, info, audio, pm, nil)
			}
		}
		info2 := Info{}
		for k, v := range info {
			info2[k] = v
		}
		info2["playlist_id"], info2["album"] = "PLfan", nil
		got["album"] = MakePlan(p, info2, true, true, album)
		for k, wraw := range want.Plans {
			if !sameJSON(wraw, got[k]) {
				diffs++
				if diffs <= 15 {
					g, _ := json.Marshal(got[k])
					t.Errorf("%s plan %s:\n  python %s\n  go     %s", want.File, k, wraw, g)
				}
			}
		}
		title, artist, alb := meta.Str(or(info["title"], "")), meta.Str(info["artist"]), meta.Str(info["album"])
		gotNames := map[string]any{"clean": Clean(title), "track_title": TrackTitle(title, artist),
			"track_title_noartist": TrackTitle(title, ""), "local_title": LocalTitle(title, artist, alb),
			"norm": Norm(title), "fold": Fold(title), "artist": nilIfEmpty(Artist(info)), "year": nilIfEmpty(Year(info))}
		for k, w := range want.Names {
			if !reflect.DeepEqual(w, gotNames[k]) {
				diffs++
				if diffs <= 15 {
					t.Errorf("%s %s: python %q, go %q", want.File, k, w, gotNames[k])
				}
			}
		}
		n++
	}
	t.Logf("%d files, %d differences", n, diffs)
	if diffs > 0 {
		t.Errorf("%d differences in all", diffs)
	}
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func sameJSON(raw json.RawMessage, v any) bool {
	var a, b any
	json.Unmarshal(raw, &a)
	g, _ := json.Marshal(v)
	json.Unmarshal(g, &b)
	return reflect.DeepEqual(a, b)
}
