package naming

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tubegrab/internal/config"
)

const pl = "PLxxxxxxxxxxxxxxxx"

func paths(t *testing.T) *config.Paths {
	t.Helper()
	t.Setenv("TUBEGRAB_DOWNLOADS", t.TempDir())
	p, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func plan(p *config.Paths, info Info, audio, playlist bool, album *Album) Plan {
	if _, ok := info["id"]; !ok {
		info["id"] = "vid00000001"
	}
	return MakePlan(p, info, audio, playlist, album)
}

func TestClean(t *testing.T) {
	for raw, want := range map[string]string{
		"AC/DC: Back in Black": "AC-DC - Back in Black", `What? "Really" <yes>|*`: "What Really yes", "...hidden": "hidden",
		"Etc...": "Etc", "  lots   of\tspace ": "lots of space", "": "Unknown", `back\slash`: "back-slash",
		"Primus | Live": "Primus Live", "line\nbreak": "line break",
	} {
		if got := Clean(raw); got != want {
			t.Errorf("Clean(%q) = %q, want %q", raw, got, want)
		}
	}
	if got := Clean(strings.Repeat("x", 300)); len(got) != 120 {
		t.Errorf("not limited: %d", len(got))
	}
}

func TestCleanChannelDropsTopic(t *testing.T) {
	if CleanChannel("Coldsteel - Topic") != "Coldsteel" || CleanChannel("Topic Talks") != "Topic Talks" {
		t.Error("CleanChannel")
	}
}

func TestYearAndArtist(t *testing.T) {
	for _, c := range []struct {
		info Info
		want string
	}{{Info{"release_year": 1991}, "1991"}, {Info{"release_date": "19910514"}, "1991"}, {Info{"release_date": "unknown"}, ""}, {Info{}, ""}} {
		if got := Year(c.info); got != c.want {
			t.Errorf("Year(%v) = %q", c.info, got)
		}
	}
	for _, c := range []struct {
		info Info
		want string
	}{
		{Info{"album_artist": "Primus", "artist": "Les Claypool"}, "Primus"},
		{Info{"artists": []any{"Taylor Swift", "Post Malone"}}, "Taylor Swift"},
		{Info{"artist": "Taylor Swift, Post Malone"}, "Taylor Swift"},
		{Info{"creators": []any{"Melvins"}}, "Melvins"}, {Info{"artists": []any{}}, ""}, {Info{}, ""},
	} {
		if got := Artist(c.info); got != c.want {
			t.Errorf("Artist(%v) = %q", c.info, got)
		}
	}
}

func TestTrackTitle(t *testing.T) {
	for _, c := range []struct{ title, artist, want string }{
		{"Taylor Swift - Fortnight (feat. Post Malone) (Official Music Video)", "Taylor Swift", "Fortnight (feat. Post Malone)"},
		{"Song [Official Lyric Video]", "", "Song"}, {"Song (Visualizer)", "", "Song"}, {"Song (Official Audio HD)", "", "Song"},
		{"Song (Live at Wembley)", "", "Song (Live at Wembley)"}, {"Song [Remix]", "", "Song [Remix]"},
		{"(Official Video)", "", "(Official Video)"}, // nothing left: keep the original
	} {
		if got := TrackTitle(c.title, c.artist); got != c.want {
			t.Errorf("TrackTitle(%q) = %q, want %q", c.title, got, c.want)
		}
	}
}

func TestArtistDirReusesAnExistingSpelling(t *testing.T) {
	p := paths(t)
	os.MkdirAll(filepath.Join(p.Downloads, "Music", "MELVINS"), 0o755)
	if ArtistDir(p, "Melvins") != "MELVINS" || ArtistDir(p, "Primus") != "Primus" {
		t.Error("ArtistDir")
	}
}

func TestMusicPlans(t *testing.T) {
	p := paths(t)
	cases := []struct {
		name     string
		info     Info
		playlist bool
		rel      string
		mixed    *bool
	}{
		{"a YouTube Music album track", Info{"track": "Tommy the Cat", "title": "Tommy the Cat", "artist": "Primus",
			"album": "Sailing the Seas of Cheese", "release_year": 1991, "playlist_id": "OLAK5uy_abc",
			"playlist_title": "Album - Sailing the Seas of Cheese", "playlist_index": 3,
			"playlist_webpage_url": "https://music.youtube.com/playlist?list=OLAK5uy_abc"}, true,
			"Music/Primus/Sailing the Seas of Cheese (1991)/03 - Tommy the Cat", boolp(false)},
		{"a single song with album info", Info{"track": "Here Come the Bastards", "artist": "Primus",
			"album": "Sailing the Seas of Cheese", "release_year": 1991, "track_number": 13}, false,
			"Music/Primus/Sailing the Seas of Cheese (1991)/13 - Here Come the Bastards", nil},
		{"a song without an album", Info{"track": "Fortnight", "artist": "Taylor Swift"}, false, "Music/Taylor Swift/Singles/Fortnight", nil},
		{"a music video's title", Info{"title": "Taylor Swift - Fortnight (feat. Post Malone) (Official Music Video)", "artist": "Taylor Swift"},
			false, "Music/Taylor Swift/Singles/Fortnight (feat. Post Malone)", nil},
		{"the artist from the title", Info{"title": "Primus - Jerry Was a Race Car Driver (Official Audio)", "uploader": "Some Fan"},
			false, "Music/Primus/Singles/Jerry Was a Race Car Driver", nil},
		{"the channel", Info{"title": "A talk about bass", "uploader": "Coldsteel - Topic"}, false, "Music/Coldsteel/Singles/A talk about bass", nil},
		{"no names at all", Info{"title": "Something"}, false, "Music/Unknown/Singles/Something", nil},
		{"a long prefix is no artist", Info{"title": "A very long sentence that is clearly not an artist name - part two", "uploader": "Uni"},
			false, "Music/Uni/Singles/A very long sentence that is clearly not an artist name - part two", nil},
		{"a mixed playlist's song", Info{"track": "Fortnight", "artist": "Taylor Swift", "album": "The Tortured Poets Department",
			"release_year": 2024, "track_number": 2, "playlist_id": pl, "playlist_title": "Road trip", "playlist_index": 7}, true,
			"Music/Taylor Swift/The Tortured Poets Department (2024)/02 - Fortnight", boolp(true)},
		{"a mixed playlist's unknown song", Info{"title": "Primus - Tommy the Cat", "uploader": "Fan", "playlist_id": pl,
			"playlist_title": "Road trip", "playlist_index": 4}, true, "Music/Primus/Singles/Tommy the Cat", boolp(true)},
		{"a playlist that is one album", Info{"track": "Rhinoceros", "artist": "The Smashing Pumpkins", "album": "Gish", "track_number": 1,
			"playlist_id": pl, "playlist_title": "The Smashing Pumpkins: Gish (Deluxe Edition)", "playlist_index": 5,
			"playlist_webpage_url": "https://www.youtube.com/playlist?list=" + pl}, true, "Music/The Smashing Pumpkins/Gish/05 - Rhinoceros", boolp(false)},
	}
	for _, c := range cases {
		got := plan(p, c.info, true, c.playlist, nil)
		if got.Rel != c.rel || got.Section != "Music" {
			t.Errorf("%s: %q (%s)", c.name, got.Rel, got.Section)
		}
		if c.mixed != nil && (got.Mixed == nil || *got.Mixed != *c.mixed) {
			t.Errorf("%s: mixed %v", c.name, got.Mixed)
		}
	}
	if got := plan(p, Info{"track": "Fortnight", "artist": "Taylor Swift"}, true, false, nil); got.Tags["track_number"] != nil {
		t.Errorf("a single has no track number: %v", got.Tags)
	}
}

func TestAnExistingAlbumFolderIsReused(t *testing.T) {
	p := paths(t)
	os.MkdirAll(filepath.Join(p.Downloads, "Music", "Primus", "Frizzle Fry (1990)"), 0o755)
	got := plan(p, Info{"track": "John the Fisherman", "artist": "PRIMUS", "album": "Frizzle Fry", "track_number": 3}, true, false, nil)
	if got.Rel != "Music/Primus/Frizzle Fry (1990)/03 - John the Fisherman" || got.Tags["release_year"] != "1990" || got.Tags["album_artist"] != "Primus" {
		t.Errorf("%+v", got)
	}
}

func frizzle() *Album {
	return &Album{Artist: "Primus", Album: "Frizzle Fry", Year: "1990", URL: "https://www.youtube.com/playlist?list=" + pl,
		GuessArtist: "Primus", GuessAlbum: "Frizzle Fry", Tracks: map[string]Track{"vid00000001": {No: 1, Title: "To Defy the Laws of Tradition"}}}
}

func TestIdentifiedAlbums(t *testing.T) {
	p := paths(t)
	got := plan(p, Info{"title": "Primus- To Defy The Laws Of Tradition", "uploader": "Fan", "playlist_id": pl,
		"playlist_title": "Primus - Frizzle Fry (Full Album)", "playlist_index": 1}, true, true, frizzle())
	if got.Rel != "Music/Primus/Frizzle Fry (1990)/01 - To Defy the Laws of Tradition" || got.Tags["album"] != "Frizzle Fry" || *got.Mixed {
		t.Errorf("%+v", got)
	}
	got = MakePlan(p, Info{"id": "vid00000099", "title": "Primus - Bonus Jam - Frizzle Fry", "playlist_id": pl, "playlist_index": 15}, true, true, frizzle())
	if got.Rel != "Music/Primus/Frizzle Fry (1990)/Bonus Jam" {
		t.Errorf("not on the release: %q", got.Rel)
	}
	got = plan(p, Info{"track": "Tommy the Cat", "artist": "Primus", "album": "Sailing the Seas of Cheese", "track_number": 3,
		"playlist_id": pl, "playlist_title": "Mix"}, true, true, frizzle())
	if !strings.HasPrefix(got.Rel, "Music/Primus/Sailing the Seas of Cheese/") {
		t.Errorf("YouTube's album wins: %q", got.Rel)
	}
}

func TestVideoPlans(t *testing.T) {
	p := paths(t)
	got := plan(p, Info{"title": "Lecture 1: Intro", "uploader": "MIT OpenCourseWare", "channel_url": "https://www.youtube.com/@mitocw"}, false, false, nil)
	if got.Rel != "Videos/MIT OpenCourseWare/Lecture 1 - Intro" || got.Section != "Videos" || got.CollectionURL != "https://www.youtube.com/@mitocw" {
		t.Errorf("%+v", got)
	}
	got = plan(p, Info{"title": "Week 3", "uploader": "Uni", "playlist_id": pl, "playlist_title": "Course: Bass", "playlist_index": 3}, false, true, nil)
	if got.Rel != "Playlists/Course - Bass/003 - Week 3" || got.Section != "Playlists" {
		t.Errorf("%+v", got)
	}
	got = plan(p, Info{"title": "Week 3", "uploader": "Uni", "playlist_id": pl, "playlist_index": 3}, false, false, nil)
	if got.Rel != "Videos/Uni/Week 3" {
		t.Errorf("alone: %q", got.Rel)
	}
}
