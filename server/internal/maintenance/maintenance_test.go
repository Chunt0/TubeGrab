package maintenance

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"tubegrab/internal/config"
	"tubegrab/internal/meta"
	"tubegrab/internal/moves"
	"tubegrab/internal/testlib"
)

const pl = "PLfanfanfanfanfan"

type info = map[string]any

func moveTo(t *testing.T, p *config.Paths, to string, target info) {
	t.Helper()
	data := info{"to": to}
	for k, v := range target {
		data[k] = v
	}
	if status, answer := moves.Move(p, data); status != 200 {
		t.Fatalf("move: %d %v", status, answer)
	}
}

func want(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
}

func TestTidyLeavesYourPlaylistAlone(t *testing.T) {
	p := testlib.New(t)
	for i, title := range []string{"Primus- To Defy The Laws Of Tradition", "Primus - Ground Hog's Day", "PRIMUS: Too Many Puppies"} {
		testlib.Add(t, p, fmt.Sprintf("Music/Primus/Frizzle Fry/%02d - %s.m4a", i+1, title), fmt.Sprintf("fan%08d", i+1),
			info{"title": title, "uploader": "Fan", "playlist_id": pl, "playlist_index": i + 1, "playlist_title": "Primus - Frizzle Fry (Full Album)"})
	}
	moveTo(t, p, "Videos", info{"key": "Music/Primus/Frizzle Fry"})
	before := testlib.Files(p)
	for _, f := range before {
		if !strings.HasPrefix(f, "Playlists/") {
			t.Fatalf("not moved: %v", before)
		}
	}
	TidyMusic(p)
	want(t, testlib.Files(p), before)
}

func TestTidyRefilesOldPlaylistSongsIntoTheirAlbum(t *testing.T) {
	p := testlib.New(t)
	testlib.Add(t, p, "Playlists/Road trip/001 - Tommy the Cat.m4a", "tommycat001", info{"title": "Tommy the Cat", "track": "Tommy the Cat",
		"artist": "Primus", "album": "Sailing the Seas of Cheese", "release_year": 1991, "playlist_id": pl, "playlist_index": 1})
	meta.WriteMeta(p, info{"id": "tommycat001"}, info{"track_number": 3})
	TidyMusic(p)
	want(t, testlib.Files(p), []string{"Music/Primus/Sailing the Seas of Cheese (1991)/03 - Tommy the Cat.m4a"})
}

func TestTidyMergesArtistAndAlbumSpellings(t *testing.T) {
	p := testlib.New(t)
	testlib.Add(t, p, "Music/MELVINS/Houdini/01 - Hooch.m4a", "hooch000001", info{"title": "Hooch", "track": "Hooch", "artist": "MELVINS", "release_year": 1993})
	testlib.Add(t, p, "Music/Melvins/Houdini (1993)/02 - Night Goat.m4a", "nightgoat01", info{"title": "Night Goat", "track": "Night Goat", "artist": "Melvins", "release_year": 1993})
	testlib.Add(t, p, "Music/Melvins/Houdini (1993)/03 - Lizzy.m4a", "lizzy000001", info{"title": "Lizzy", "track": "Lizzy", "artist": "Melvins", "release_year": 1993})
	TidyMusic(p)
	want(t, testlib.Files(p), []string{"Music/Melvins/Houdini (1993)/01 - Hooch.m4a", "Music/Melvins/Houdini (1993)/02 - Night Goat.m4a",
		"Music/Melvins/Houdini (1993)/03 - Lizzy.m4a"})
	want(t, meta.Index(p)["hooch000001:audio"], "Music/Melvins/Houdini (1993)/01 - Hooch.m4a")
}
