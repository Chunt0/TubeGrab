package moves

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"tubegrab/internal/config"
	"tubegrab/internal/meta"
	"tubegrab/internal/testlib"
)

const pl = "PLfanfanfanfanfan"

type info = map[string]any

func move(t *testing.T, p *config.Paths, to string, target info) info {
	t.Helper()
	data := info{"to": to}
	for k, v := range target {
		data[k] = v
	}
	status, answer := Move(p, data)
	if status != 200 {
		t.Fatalf("move: %d %v", status, answer)
	}
	return answer
}

func want(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
}

func TestALectureDownloadedAsAudioMovesToVideosAndBack(t *testing.T) {
	p := testlib.New(t)
	testlib.Add(t, p, "Music/Uni/Singles/Lecture 3.m4a", "lecture0003", info{"title": "Lecture 3", "uploader": "Uni"})
	want(t, move(t, p, "Videos", info{"name": "Music/Uni/Singles/Lecture 3.m4a"}), info{"name": "Videos/Uni/Lecture 3.m4a"})
	want(t, testlib.Files(p), []string{"Videos/Uni/Lecture 3.m4a"})
	want(t, meta.Index(p)["lecture0003:audio"], "Videos/Uni/Lecture 3.m4a")
	m := meta.MetaFor(p, "lecture0003")
	want(t, []any{m["placed"], m["section"]}, []any{"user", "Videos"})
	want(t, move(t, p, "Music", info{"name": "Videos/Uni/Lecture 3.m4a"}), info{"name": "Music/Uni/Singles/Lecture 3.m4a"})
	want(t, testlib.Files(p), []string{"Music/Uni/Singles/Lecture 3.m4a"})
}

func TestAnAlbumTrackGoesBackIntoItsAlbum(t *testing.T) {
	p := testlib.New(t)
	os.MkdirAll(filepath.Join(p.Downloads, "Music/Primus/Frizzle Fry (1990)"), 0o755)
	testlib.Add(t, p, "Videos/Primus/Too Many Puppies.m4a", "puppies0003", info{"title": "Too Many Puppies",
		"track": "Too Many Puppies", "artist": "Primus", "album": "Frizzle Fry"})
	meta.WriteMeta(p, info{"id": "puppies0003"}, info{"track_number": 3})
	want(t, move(t, p, "Music", info{"name": "Videos/Primus/Too Many Puppies.m4a"})["name"], "Music/Primus/Frizzle Fry (1990)/03 - Too Many Puppies.m4a")
}

func TestMovingToWhereItIsDoesNothing(t *testing.T) {
	p := testlib.New(t)
	testlib.Add(t, p, "Music/Uni/Singles/Lecture 3.m4a", "lecture0003", info{"title": "Lecture 3", "uploader": "Uni"})
	want(t, move(t, p, "Music", info{"name": "Music/Uni/Singles/Lecture 3.m4a"}), info{"name": "Music/Uni/Singles/Lecture 3.m4a"})
	if _, ok := meta.MetaFor(p, "lecture0003")["placed"]; ok {
		t.Error("marked placed without moving")
	}
}

func TestAMoveNeverOverwritesAnotherFile(t *testing.T) {
	p := testlib.New(t)
	testlib.Add(t, p, "Videos/Uni/Lecture 3.mp4", "othervideo1", info{"title": "Lecture 3", "uploader": "Uni"})
	testlib.Add(t, p, "Music/Uni/Singles/Lecture 3.m4a", "lecture0003", info{"title": "Lecture 3", "uploader": "Uni"})
	move(t, p, "Videos", info{"name": "Music/Uni/Singles/Lecture 3.m4a"})
	want(t, testlib.Files(p), []string{"Videos/Uni/Lecture 3.m4a", "Videos/Uni/Lecture 3.mp4"})
	testlib.Add(t, p, "Videos/Uni/Lecture 4.m4a", "othervideo2", info{"title": "Lecture 4", "uploader": "Uni"})
	testlib.Add(t, p, "Music/Uni/Singles/Lecture 4.m4a", "lecture0004", info{"title": "Lecture 4", "uploader": "Uni"})
	want(t, move(t, p, "Videos", info{"name": "Music/Uni/Singles/Lecture 4.m4a"})["name"], "Videos/Uni/Lecture 4 (2).m4a")
}

func TestAMoveRefusesBadRequests(t *testing.T) {
	p := testlib.New(t)
	for _, c := range []struct {
		data info
		code int
	}{{info{"name": "x", "to": "Elsewhere"}, 400}, {info{"name": "../../etc/passwd", "to": "Music"}, 404},
		{info{"key": "../..", "to": "Music"}, 404}, {info{"key": ".meta", "to": "Music"}, 404}, {info{"name": 5, "to": "Music"}, 404}} {
		if code, _ := Move(p, c.data); code != c.code {
			t.Errorf("%v: %d, want %d", c.data, code, c.code)
		}
	}
}

func TestAnAlbumToVideosBecomesAPlaylistInAlbumOrder(t *testing.T) {
	p := testlib.New(t)
	for _, x := range []struct {
		n int
		t string
	}{{2, "Ground Hog's Day"}, {1, "To Defy the Laws of Tradition"}, {3, "Too Many Puppies"}} {
		testlib.Add(t, p, fmt.Sprintf("Music/Primus/Frizzle Fry (1990)/%02d - %s.m4a", x.n, x.t), fmt.Sprintf("frizzle%04d", x.n), info{"title": x.t, "uploader": "Fan"})
	}
	meta.NoteFolder(p, "Music/Primus/Frizzle Fry (1990)", "Frizzle Fry", "https://example.com/pl")
	want(t, move(t, p, "Videos", info{"key": "Music/Primus/Frizzle Fry (1990)"}), info{"key": "Playlists/Frizzle Fry"})
	want(t, testlib.Files(p), []string{"Playlists/Frizzle Fry/001 - To Defy the Laws of Tradition.m4a",
		"Playlists/Frizzle Fry/002 - Ground Hog's Day.m4a", "Playlists/Frizzle Fry/003 - Too Many Puppies.m4a"})
	f := meta.Folders(p)
	want(t, f["Playlists/Frizzle Fry"]["url"], "https://example.com/pl")
	if _, ok := f["Music/Primus/Frizzle Fry (1990)"]; ok {
		t.Error("the old folder record stayed")
	}
}

func TestAnAlbumToVideosNeverMergesIntoAnExistingPlaylist(t *testing.T) {
	p := testlib.New(t)
	testlib.Add(t, p, "Playlists/Frizzle Fry/001 - Something else.mp4", "somethingel", info{"title": "Something else"})
	testlib.Add(t, p, "Music/Primus/Frizzle Fry (1990)/01 - To Defy.m4a", "frizzle0001", info{"title": "To Defy"})
	want(t, move(t, p, "Videos", info{"key": "Music/Primus/Frizzle Fry (1990)"}), info{"key": "Playlists/Frizzle Fry (2)"})
}

func TestSinglesToVideosAndAChannelToMusic(t *testing.T) {
	p := testlib.New(t)
	testlib.Add(t, p, "Music/Uni/Singles/Lecture 1.m4a", "lecture0001", info{"title": "Lecture 1", "uploader": "Uni"})
	testlib.Add(t, p, "Music/Uni/Singles/Lecture 2.m4a", "lecture0002", info{"title": "Lecture 2", "uploader": "Uni"})
	want(t, move(t, p, "Videos", info{"key": "Music/Uni/Singles"}), info{"key": "Videos/Uni"})
	want(t, testlib.Files(p), []string{"Videos/Uni/Lecture 1.m4a", "Videos/Uni/Lecture 2.m4a"})

	q := testlib.New(t)
	testlib.Add(t, q, "Videos/Primus/Primus - Tommy the Cat (Official Video).mp4", "tommycat001",
		info{"title": "Primus - Tommy the Cat (Official Video)", "uploader": "Primus"})
	want(t, move(t, q, "Music", info{"key": "Videos/Primus"}), info{"key": "Music/Primus/Singles"})
	want(t, testlib.Files(q), []string{"Music/Primus/Singles/Tommy the Cat.mp4"})
}

func TestAFanPlaylistToMusicBecomesItsAlbum(t *testing.T) {
	p := testlib.New(t)
	for i, title := range []string{"Primus- To Defy The Laws Of Tradition", "Primus - Ground Hog's Day", "PRIMUS: Too Many Puppies"} {
		testlib.Add(t, p, fmt.Sprintf("Playlists/Primus - Frizzle Fry (Full Album)/%03d - %s.m4a", i+1, title), fmt.Sprintf("fan%08d", i+1),
			info{"title": title, "uploader": "Fan", "playlist_id": pl, "playlist_index": i + 1})
	}
	meta.NoteFolder(p, "Playlists/Primus - Frizzle Fry (Full Album)", "Primus - Frizzle Fry (Full Album)", nil)
	want(t, move(t, p, "Music", info{"key": "Playlists/Primus - Frizzle Fry (Full Album)"})["key"], "Music/Primus/Frizzle Fry")
	want(t, testlib.Files(p), []string{"Music/Primus/Frizzle Fry/01 - To Defy The Laws Of Tradition.m4a",
		"Music/Primus/Frizzle Fry/02 - Ground Hog's Day.m4a", "Music/Primus/Frizzle Fry/03 - Too Many Puppies.m4a"})
	m := meta.MetaFor(p, "fan00000002")
	want(t, []any{m["album"], meta.Str(m["track_number"])}, []any{"Frizzle Fry", "2"})
}

func TestAPlaylistToMusicNamedAfterThePlaylist(t *testing.T) {
	p := testlib.New(t)
	for i, title := range []string{"Week 1", "Week 2"} {
		testlib.Add(t, p, fmt.Sprintf("Playlists/Bass course/%03d - %s.m4a", i+1, title), fmt.Sprintf("week%07d", i+1),
			info{"title": title, "uploader": "Uni", "playlist_id": pl, "playlist_index": i + 1})
	}
	want(t, move(t, p, "Music", info{"key": "Playlists/Bass course"}), info{"key": "Music/Uni/Bass course"})
	want(t, testlib.Files(p), []string{"Music/Uni/Bass course/01 - Week 1.m4a", "Music/Uni/Bass course/02 - Week 2.m4a"})
}

func edit(p *config.Paths, body info) (int, info) { return Edit(p, body) }

func TestEditAnAlbumsNameAndYear(t *testing.T) {
	p := testlib.New(t)
	testlib.Add(t, p, "Music/Primus/Frizzle Fry/01 - To Defy.m4a", "frizzle0001", info{"title": "To Defy"})
	code, answer := edit(p, info{"key": "Music/Primus/Frizzle Fry", "title": "Frizzle Fry", "artist": "Primus", "year": "1990"})
	want(t, []any{code, answer}, []any{200, info{"ok": true, "key": "Music/Primus/Frizzle Fry (1990)"}})
	want(t, meta.Index(p)["frizzle0001:audio"], "Music/Primus/Frizzle Fry (1990)/01 - To Defy.m4a")
	want(t, meta.MetaFor(p, "frizzle0001")["release_year"], "1990")
}

func TestEditFixingAnArtistMergesIntoTheRightOne(t *testing.T) {
	p := testlib.New(t)
	testlib.Add(t, p, "Music/Primus/Frizzle Fry (1990)/01 - To Defy.m4a", "frizzle0001", info{"title": "To Defy"})
	testlib.Add(t, p, "Music/Primsu/Frizzle Fry (1990)/02 - Ground Hog's Day.m4a", "frizzle0002", info{"title": "Ground Hog's Day"})
	_, answer := edit(p, info{"key": "Music/Primsu/Frizzle Fry (1990)", "title": "Frizzle Fry", "artist": "Primus", "year": "1990"})
	want(t, answer["key"], "Music/Primus/Frizzle Fry (1990)")
	want(t, testlib.Files(p), []string{"Music/Primus/Frizzle Fry (1990)/01 - To Defy.m4a", "Music/Primus/Frizzle Fry (1990)/02 - Ground Hog's Day.m4a"})
}

func TestEditNeverOverwrites(t *testing.T) {
	p := testlib.New(t)
	testlib.Add(t, p, "Music/Primus/Frizzle Fry (1990)/01 - To Defy.m4a", "frizzle0001", info{"title": "To Defy"})
	testlib.Add(t, p, "Music/Primsu/Frizzle Fry (1990)/01 - To Defy.m4a", "frizzle9999", info{"title": "To Defy"})
	if code, _ := edit(p, info{"key": "Music/Primsu/Frizzle Fry (1990)", "title": "Frizzle Fry", "artist": "Primus", "year": "1990"}); code != 409 {
		t.Errorf("%d", code)
	}
	if _, err := os.Stat(filepath.Join(p.Downloads, "Music/Primsu/Frizzle Fry (1990)/01 - To Defy.m4a")); err != nil {
		t.Error("a file was moved onto another")
	}
}

func TestEditRefusesAndMakesNamesSafe(t *testing.T) {
	p := testlib.New(t)
	testlib.Add(t, p, "Music/Primus/Frizzle Fry/01 - To Defy.m4a", "frizzle0001", info{"title": "To Defy"})
	testlib.Add(t, p, "Videos/Uni/Week 1.mp4", "week0000001", info{"title": "Week 1"})
	for _, c := range []struct {
		body info
		code int
	}{{info{"key": "Music/Primus/Frizzle Fry", "title": "Frizzle Fry", "year": "90"}, 400}, {info{"key": "Videos/Uni", "title": ""}, 400},
		{info{"key": "Videos/Nobody", "title": "X"}, 404}, {info{"key": 5}, 404}} {
		if code, _ := edit(p, c.body); code != c.code {
			t.Errorf("%v: %d, want %d", c.body, code, c.code)
		}
	}
	_, answer := edit(p, info{"key": "Videos/Uni", "title": "../../etc"})
	want(t, answer["key"], "Videos/-..-etc") // no "/", no leading dots
	if _, err := os.Stat(filepath.Join(p.Downloads, "Videos/-..-etc/Week 1.mp4")); err != nil {
		t.Error(err)
	}
}

func TestAHeartedAlbumStaysHeartedWhenRenamed(t *testing.T) {
	p := testlib.New(t)
	testlib.Add(t, p, "Music/Primus/Frizzle Fry (1990)/01 - To Defy.m4a", "p0000000001", info{"title": "To Defy", "artist": "Primus"})
	meta.WriteJSON(p, p.Folders, map[string]any{"Music/Primus/Frizzle Fry (1990)": map[string]any{"fav": true}})
	code, answer := edit(p, info{"key": "Music/Primus/Frizzle Fry (1990)", "title": "Frizzle Fry Deluxe"})
	if code != 200 {
		t.Fatalf("%d %v", code, answer)
	}
	want(t, meta.Folders(p)[answer["key"].(string)]["fav"], true)
}
