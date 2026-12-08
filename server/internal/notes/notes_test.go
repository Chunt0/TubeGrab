package notes

import (
	"strings"
	"testing"

	"tubegrab/internal/meta"
	"tubegrab/internal/moves"
	"tubegrab/internal/testlib"
)

func TestSetReadAndRemove(t *testing.T) {
	p := testlib.New(t)
	testlib.Add(t, p, "Music/Primus/Frizzle Fry (1990)/01 - To Defy.m4a", "frizzle0001", nil)
	name := "Music/Primus/Frizzle Fry (1990)/01 - To Defy.m4a"
	if text, found, err := Set(p, name, "  **Les Claypool** on bass\n"); err != nil || !found || text != "**Les Claypool** on bass" {
		t.Fatalf("%q %v %v", text, found, err)
	}
	if got := For(p, name, nil); got != "**Les Claypool** on bass" {
		t.Errorf("read back %q", got)
	}
	Set(p, name, "")
	if got := For(p, name, nil); got != "" {
		t.Errorf("not removed: %q", got)
	}
}

func TestUnknownFilesAreRefused(t *testing.T) {
	p := testlib.New(t)
	for _, name := range []string{"Music/Nobody/x.m4a", "../outside.m4a", ".meta/notes.json"} {
		if _, found, _ := Set(p, name, "x"); found {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestLongNotesAreCut(t *testing.T) {
	p := testlib.New(t)
	testlib.Add(t, p, "Music/A/Singles/b.m4a", "", nil)
	text, _, _ := Set(p, "Music/A/Singles/b.m4a", strings.Repeat("é", Max+50))
	if n := len([]rune(text)); n != Max {
		t.Errorf("%d runes kept", n)
	}
}

// A note on a file with a YouTube id follows it by id; one without (a file from
// elsewhere, like a practice track) is keyed by path, so a rename must carry it.
func TestNotesFollowAnAlbumRename(t *testing.T) {
	p := testlib.New(t)
	testlib.Add(t, p, "Music/Music Lessons/Funk Bass/01 - Groove - Drums.m4a", "", nil)
	testlib.Add(t, p, "Music/Music Lessons/Funk Bass/02 - Song.m4a", "songsong001", nil)
	Set(p, "Music/Music Lessons/Funk Bass/01 - Groove - Drums.m4a", "path-keyed lesson")
	Set(p, "Music/Music Lessons/Funk Bass/02 - Song.m4a", "id-keyed lesson")
	code, answer := moves.Edit(p, map[string]any{"key": "Music/Music Lessons/Funk Bass", "title": "Funk Bass Lines", "artist": "Music Lessons", "year": ""})
	if code != 200 {
		t.Fatalf("%d %v", code, answer)
	}
	if got := For(p, "Music/Music Lessons/Funk Bass Lines/01 - Groove - Drums.m4a", nil); got != "path-keyed lesson" {
		t.Errorf("path-keyed note after the rename: %q", got)
	}
	if got := For(p, "Music/Music Lessons/Funk Bass Lines/02 - Song.m4a", nil); got != "id-keyed lesson" {
		t.Errorf("id-keyed note after the rename: %q", got)
	}
}

func TestOnlyNotesUnderTheMovedFolderChange(t *testing.T) {
	p := testlib.New(t)
	testlib.Add(t, p, "Music/A/Album/01 - x.m4a", "", nil)
	testlib.Add(t, p, "Music/A/Album 2/01 - x.m4a", "", nil)
	Set(p, "Music/A/Album/01 - x.m4a", "one")
	Set(p, "Music/A/Album 2/01 - x.m4a", "two")
	if err := meta.IndexMove(p, "Music/A/Album", "Music/B/Album"); err != nil {
		t.Fatal(err)
	}
	m := read(p)
	if m["path:Music/B/Album/01 - x.m4a"] != "one" || m["path:Music/A/Album 2/01 - x.m4a"] != "two" || len(m) != 2 {
		t.Errorf("%v", m)
	}
}
