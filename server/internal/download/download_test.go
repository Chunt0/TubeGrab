package download

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"tubegrab/internal/config"
	"tubegrab/internal/meta"
	"tubegrab/internal/testlib"
)

func TestMain(m *testing.M) {
	testlib.FakeYtdlpIfAsked()
	os.Exit(m.Run())
}

type outcome struct {
	mu      sync.Mutex
	updates []map[string]any
	files   []string
}

func (o *outcome) report() Report {
	return Report{
		Update: func(f map[string]any) { o.mu.Lock(); o.updates = append(o.updates, f); o.mu.Unlock() },
		File:   func(p string) { o.mu.Lock(); o.files = append(o.files, p); o.mu.Unlock() },
	}
}

func (o *outcome) last() map[string]any { return o.updates[len(o.updates)-1] }

func grab(t *testing.T, p *config.Paths, url, format string, playlist bool) *outcome {
	t.Helper()
	o := &outcome{}
	Run(context.Background(), Env{P: p}, Job{URL: url, Format: format, Playlist: playlist}, o.report())
	return o
}

func probeTags(t *testing.T, path string) map[string]string {
	t.Helper()
	out, err := exec.Command("ffprobe", "-v", "error", "-show_format", "-show_streams", "-of", "json", path).Output()
	if err != nil {
		t.Fatalf("ffprobe %s: %v", path, err)
	}
	var pr struct {
		Format struct {
			Tags map[string]string `json:"tags"`
		} `json:"format"`
		Streams []struct {
			Disposition map[string]int `json:"disposition"`
		} `json:"streams"`
	}
	json.Unmarshal(out, &pr)
	tags := map[string]string{}
	for k, v := range pr.Format.Tags {
		tags[strings.ToLower(k)] = v
	}
	for _, s := range pr.Streams {
		if s.Disposition["attached_pic"] == 1 {
			tags["(cover)"] = "yes"
		}
	}
	return tags
}

func TestASongIsFiledTaggedAndRecorded(t *testing.T) {
	p := testlib.New(t)
	calls := testlib.FakeYtdlp(t)
	o := grab(t, p, "https://fake/v/song0000001", "audio", true)
	end := o.last()
	if end["status"] != "complete" || end["entry_count"] != 1 || end["error"] != nil || end["title"] != "Artist One - First Song" {
		t.Fatalf("end: %v", end)
	}
	want := "Music/Artist One/Singles/First Song.m4a"
	if got := testlib.Files(p); !slices.Equal(got, []string{want}) {
		t.Fatalf("files %v", got)
	}
	if len(o.files) != 1 || meta.Rel(p, o.files[0]) != want {
		t.Errorf("reported %v", o.files)
	}
	if meta.Index(p)["song0000001:audio"] != want {
		t.Errorf("index %v", meta.Index(p))
	}
	if m := meta.MetaFor(p, "song0000001"); m["title"] != "Artist One - First Song" {
		t.Errorf("metadata %v", m)
	}
	tags := probeTags(t, filepath.Join(p.Downloads, want))
	if tags["title"] != "First Song" || tags["artist"] != "Artist One" || tags["(cover)"] != "yes" {
		t.Errorf("tags %v", tags)
	}
	// progress as clients see it
	var progress map[string]any
	for _, u := range o.updates {
		if u["percent"] == 50.0 {
			progress = u
		}
	}
	if progress == nil || progress["status"] != "downloading" || progress["current_file"] != "First Song.m4a.part" ||
		progress["speed"] != 1000.5 || progress["playlist_index"] != 1 {
		t.Errorf("progress %v in %v", progress, o.updates)
	}
	// the download asked for: an exact path, the audio format, SponsorBlock, m4a, its metadata
	dl := calls()[len(calls())-1]
	for _, a := range []string{"--load-info-json", "-x", "--embed-metadata", "--sponsorblock-remove", Formats["audio"]} {
		if !slices.Contains(dl, a) {
			t.Errorf("%s not in %v", a, dl)
		}
	}
}

func TestAVideoGoesToItsChannel(t *testing.T) {
	p := testlib.New(t)
	calls := testlib.FakeYtdlp(t)
	o := grab(t, p, "https://fake/v/song0000002", "video", false)
	if o.last()["status"] != "complete" {
		t.Fatal(o.last())
	}
	if got := testlib.Files(p); !slices.Equal(got, []string{"Videos/Other Channel/Artist Two - Second Song.mp4"}) {
		t.Errorf("files %v", got)
	}
	dl := calls()[len(calls())-1]
	for _, a := range []string{"--merge-output-format", "--embed-chapters", "--write-subs", Formats["video"]} {
		if !slices.Contains(dl, a) {
			t.Errorf("%s not in %v", a, dl)
		}
	}
	if slices.Contains(dl, "-x") {
		t.Error("a video was extracted to audio")
	}
}

func TestAnAlbumPlaylistIsFiledAsTheAlbum(t *testing.T) {
	p := testlib.New(t)
	testlib.FakeYtdlp(t)
	o := grab(t, p, "https://fake/p/OLAK5uy_record", "audio", true)
	if end := o.last(); end["status"] != "complete" || end["entry_count"] != 2 || end["title"] != "Album - Record" {
		t.Fatal(end)
	}
	want := []string{"Music/Band/Record (1999)/01 - Opening.m4a", "Music/Band/Record (1999)/02 - Closing.m4a"}
	if got := testlib.Files(p); !slices.Equal(got, []string{want[1], want[0]}) && !slices.Equal(got, want) {
		t.Fatalf("files %v", got)
	}
	tags := probeTags(t, filepath.Join(p.Downloads, want[1]))
	if tags["album"] != "Record" || tags["track"] != "2" || tags["date"] != "1999" || tags["album_artist"] != "Band" {
		t.Errorf("tags %v", tags)
	}
}

func TestAMixedPlaylistKeepsItsOrderAndTheErrorOfATrackThatFailed(t *testing.T) {
	p := testlib.New(t)
	testlib.FakeYtdlp(t)
	o := grab(t, p, "https://fake/p/PLmixed", "audio", true)
	end := o.last()
	if end["status"] != "complete" || end["entry_count"] != 2 {
		t.Fatal(end)
	}
	if e, _ := end["error"].(string); !strings.Contains(e, "try again later") { // (bin/grab --slow looks for it)
		t.Errorf("error %v", end["error"])
	}
	b, _ := os.ReadFile(p.Playlists)
	var pls map[string]map[string]any
	json.Unmarshal(b, &pls)
	if len(pls) != 1 {
		t.Fatalf("playlists %s", b)
	}
	for _, pl := range pls {
		items, _ := pl["items"].([]any)
		if pl["title"] != "Road Songs" || pl["source"] != "PLmixed" || len(items) != 2 {
			t.Errorf("playlist %v", pl)
		}
	}
	// again: nothing downloaded twice, the playlist kept as it is
	before, _ := os.ReadFile(p.Playlists)
	o = grab(t, p, "https://fake/p/PLmixed", "audio", true)
	after, _ := os.ReadFile(p.Playlists)
	var a, bb map[string]map[string]any
	json.Unmarshal(before, &bb)
	json.Unmarshal(after, &a)
	for k := range bb {
		if len(a[k]["items"].([]any)) != 2 {
			t.Errorf("playlist after a second grab: %s", after)
		}
	}
	if o.last()["status"] != "complete" {
		t.Error(o.last())
	}
}

func TestWhatIsAlreadyThereIsNotDownloadedAgain(t *testing.T) {
	p := testlib.New(t)
	calls := testlib.FakeYtdlp(t)
	testlib.Add(t, p, "Music/Artist One/Singles/First Song.m4a", "song0000001", map[string]any{"title": "x"})
	o := grab(t, p, "https://fake/v/song0000001", "audio", false)
	if o.last()["status"] != "complete" || len(o.files) != 1 {
		t.Fatal(o.last(), o.files)
	}
	for _, c := range calls() {
		if slices.Contains(c, "--load-info-json") && !slices.Contains(c, "--skip-download") {
			t.Errorf("downloaded again: %v", c)
		}
	}
	if m := meta.MetaFor(p, "song0000001"); m["title"] != "Artist One - First Song" {
		t.Errorf("metadata not refreshed: %v", m)
	}
}

func TestALooseCopyMovesIntoTheAlbumUnlessYouPlacedIt(t *testing.T) {
	p := testlib.New(t)
	testlib.FakeYtdlp(t)
	testlib.Add(t, p, "Music/Band/Singles/Opening.m4a", "albm0000001", nil)
	testlib.Add(t, p, "Music/Band/Singles/Closing.m4a", "albm0000002", map[string]any{"placed": "user"})
	grab(t, p, "https://fake/p/OLAK5uy_record", "audio", true)
	got := testlib.Files(p)
	if !slices.Equal(got, []string{"Music/Band/Record (1999)/01 - Opening.m4a", "Music/Band/Singles/Closing.m4a"}) {
		t.Errorf("files %v", got)
	}
	if meta.Index(p)["albm0000001:audio"] != "Music/Band/Record (1999)/01 - Opening.m4a" {
		t.Errorf("index %v", meta.Index(p))
	}
}

func TestFailures(t *testing.T) {
	p := testlib.New(t)
	testlib.FakeYtdlp(t)
	for url, want := range map[string]string{
		"https://fake/v/gone0000001": "try again later",
		"https://fake/p/PLnothing":   "try again later",
		"https://fake/v/dlfail00001": "HTTP Error 403",
		"https://fake/v/crash000001": "exit status 3",
	} {
		end := grab(t, p, url, "audio", true).last()
		if e, _ := end["error"].(string); end["status"] != "error" || !strings.Contains(e, want) {
			t.Errorf("%s: %v", url, end)
		}
	}
}

func TestSponsorBlockDownIsNoReasonToFail(t *testing.T) {
	p := testlib.New(t)
	calls := testlib.FakeYtdlp(t)
	if end := grab(t, p, "https://fake/v/sbfail00001", "video", false).last(); end["status"] != "complete" {
		t.Fatal(end)
	}
	last := calls()[len(calls())-1]
	if slices.Contains(last, "--sponsorblock-remove") {
		t.Error("not retried without SponsorBlock")
	}
}

func TestCancelStopsYtdlp(t *testing.T) {
	p := testlib.New(t)
	testlib.FakeYtdlp(t)
	ctx, cancel := context.WithCancel(context.Background())
	o := &outcome{}
	done := make(chan bool)
	go func() {
		Run(ctx, Env{P: p}, Job{URL: "https://fake/v/slow0000001", Format: "audio"}, o.report())
		close(done)
	}()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		o.mu.Lock()
		n := len(o.updates)
		started := n > 0 && o.updates[n-1]["percent"] == 1.0
		o.mu.Unlock()
		if started {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	t0 := time.Now()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("yt-dlp kept going")
	}
	if o.last()["status"] != "cancelled" || time.Since(t0) > 3*time.Second {
		t.Errorf("%v after %v", o.last(), time.Since(t0))
	}
}
