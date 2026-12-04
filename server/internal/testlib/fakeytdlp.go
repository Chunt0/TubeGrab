package testlib

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A fake yt-dlp for tests (and the parity check): no network. Tests point
// TUBEGRAB_YTDLP at their own binary and call FakeYtdlpIfAsked first thing in
// TestMain. What a URL gives is in the catalogue below.
//
//	https://fake/v/<id>   a video (see Videos; other ids: "Fake Artist - <id>")
//	https://fake/p/<id>   a playlist (see Playlists)
//	any other URL         a video whose id is the URL's last path part
//
// Behaviour by id: gone… can't be read; slow… downloads until killed; sbfail…
// fails while SponsorBlock is asked for; dlfail… fails to download; crash…
// exits 3 without an error line. FAKE_YTDLP_BYTES=1 writes plain bytes
// instead of real media (no ffmpeg; the same files every run).

var Videos = map[string]map[string]any{
	"song0000001": {"title": "Artist One - First Song", "uploader": "Some Channel", "duration": 200},
	"song0000002": {"title": "Artist Two - Second Song", "uploader": "Other Channel", "duration": 180},
	"albm0000001": {"title": "Opening", "uploader": "Band - Topic", "artist": "Band", "track": "Opening",
		"album": "Record", "release_year": 1999, "duration": 150},
	"albm0000002": {"title": "Closing", "uploader": "Band - Topic", "artist": "Band", "track": "Closing",
		"album": "Record", "release_year": 1999, "duration": 160},
}

var Playlists = map[string]struct {
	Title string
	IDs   []string
}{
	"PLmixed":        {"Road Songs", []string{"song0000001", "gone0000001", "song0000002"}},
	"OLAK5uy_record": {"Album - Record", []string{"albm0000001", "albm0000002"}},
	"PLnothing":      {"Nothing", []string{"gone0000001", "gone0000002"}},
}

// FakeYtdlp sets the test's yt-dlp to the fake; calls() gives each run's arguments.
func FakeYtdlp(t *testing.T) (calls func() [][]string) {
	t.Helper()
	log := filepath.Join(t.TempDir(), "calls.jsonl")
	t.Setenv("TUBEGRAB_YTDLP", os.Args[0])
	t.Setenv("FAKE_YTDLP", "1")
	t.Setenv("FAKE_YTDLP_LOG", log)
	return func() [][]string {
		b, _ := os.ReadFile(log)
		var out [][]string
		for _, line := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			var args []string
			if json.Unmarshal([]byte(line), &args) == nil {
				out = append(out, args)
			}
		}
		return out
	}
}

// FakeYtdlpIfAsked plays yt-dlp (and exits) when this process was started as the fake.
func FakeYtdlpIfAsked() {
	if os.Getenv("FAKE_YTDLP") != "" {
		os.Exit(FakeYtdlpMain(os.Args[1:]))
	}
}

func idOf(u string) string {
	pu, err := url.Parse(u)
	if err != nil || pu.Path == "" {
		return u
	}
	return filepath.Base(pu.Path)
}

func videoInfo(id string) map[string]any {
	info := map[string]any{"id": id, "title": "Fake Artist - " + id, "uploader": "Fake", "duration": 60}
	for k, v := range Videos[id] {
		info[k] = v
	}
	info["webpage_url"] = "https://fake/v/" + id
	info["extractor"], info["extractor_key"] = "fake", "Fake"
	info["channel"] = info["uploader"]
	info["upload_date"] = "20200102"
	info["thumbnail"] = "https://fake/t/" + id + ".jpg"
	return info
}

// FakeYtdlpMain: the fake's main (returns its exit code).
func FakeYtdlpMain(args []string) int {
	if log := os.Getenv("FAKE_YTDLP_LOG"); log != "" {
		if f, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
			b, _ := json.Marshal(args)
			f.Write(append(b, '\n'))
			f.Close()
		}
	}
	has := func(flag string) bool {
		for _, a := range args {
			if a == flag {
				return true
			}
		}
		return false
	}
	value := func(flag string) string {
		for i, a := range args[:len(args)-1] {
			if a == flag {
				return args[i+1]
			}
		}
		return ""
	}
	fail := func(msg string) int {
		fmt.Fprintln(os.Stderr, "WARNING: something minor")
		fmt.Fprintln(os.Stderr, "ERROR: "+msg)
		return 1
	}
	out := func(v any) int {
		b, _ := json.Marshal(v)
		fmt.Println(string(b))
		return 0
	}
	if has("-J") {
		u := args[len(args)-1]
		id := idOf(u)
		if strings.HasPrefix(id, "crash") {
			fmt.Println("Traceback (most recent call last): …")
			return 3
		}
		if strings.HasPrefix(id, "gone") || strings.HasPrefix(id, "refused") {
			return fail(fmt.Sprintf("[youtube] %s: This content isn't available, try again later.", id))
		}
		if pl, ok := Playlists[id]; ok && strings.Contains(u, "/p/") && !has("--no-playlist") {
			var entries []any
			for _, v := range pl.IDs {
				entries = append(entries, map[string]any{"_type": "url", "id": v, "url": "https://fake/v/" + v,
					"title": videoInfo(v)["title"]})
			}
			return out(map[string]any{"_type": "playlist", "id": id, "title": pl.Title, "entries": entries,
				"webpage_url": "https://fake/p/" + id, "extractor": "fake"})
		}
		return out(videoInfo(id))
	}
	infoFile := value("--load-info-json")
	if infoFile == "" {
		return fail("the fake only reads (-J) and downloads (--load-info-json)")
	}
	var info map[string]any
	b, _ := os.ReadFile(infoFile)
	if err := json.Unmarshal(b, &info); err != nil {
		return fail("bad info json")
	}
	id, _ := info["id"].(string)
	bytesOnly := os.Getenv("FAKE_YTDLP_BYTES") != ""
	thumbs := ""
	var media string
	for i, a := range args[:len(args)-1] {
		if a != "-o" {
			continue
		}
		o := args[i+1]
		if t, ok := strings.CutPrefix(o, "thumbnail:"); ok {
			thumbs = t
		} else if !strings.Contains(o[:max(0, strings.Index(o, "/"))], ":") {
			media = o
		}
	}
	if has("--write-thumbnail") && thumbs != "" && !bytesOnly {
		t := strings.NewReplacer("%(id)s", id, "%(ext)s", "jpg").Replace(thumbs)
		ffmpeg("-f", "lavfi", "-i", "color=c=red:s=160x90", "-frames:v", "1", t)
	}
	if has("--skip-download") {
		return 0
	}
	switch {
	case strings.HasPrefix(id, "slow"):
		fmt.Println(`TGPROGRESS {"status": "downloading", "downloaded_bytes": 1, "total_bytes": 100}`)
		time.Sleep(60 * time.Second)
		return 0
	case strings.HasPrefix(id, "sbfail") && has("--sponsorblock-remove"):
		return fail("Preprocessing: Unable to communicate with SponsorBlock API")
	case strings.HasPrefix(id, "dlfail"):
		return fail("[download] Got error: HTTP Error 403: Forbidden")
	}
	ext := "mp4"
	if has("-x") {
		ext = "m4a"
	}
	path := strings.ReplaceAll(strings.ReplaceAll(media, "%(ext)s", ext), "%%", "%")
	os.MkdirAll(filepath.Dir(path), 0o755)
	fmt.Println("[download] Destination: " + path)
	fmt.Printf("TGPROGRESS {\"status\": \"downloading\", \"downloaded_bytes\": 5, \"total_bytes\": 10, \"speed\": 1000.5, \"eta\": 3, \"filename\": %q}\n", path+".part")
	made := false
	if !bytesOnly {
		if ext == "m4a" {
			made = ffmpeg("-f", "lavfi", "-i", "anullsrc=r=44100:cl=mono", "-t", "0.3", "-c:a", "aac", path) == nil
		} else {
			made = ffmpeg("-f", "lavfi", "-i", "color=c=black:s=64x36:d=0.3", "-c:v", "mpeg4", path) == nil
		}
	}
	if !made {
		os.WriteFile(path, []byte("not really media, "+id), 0o644)
		os.Chtimes(path, time.Unix(1700000000, 0), time.Unix(1700000000, 0))
	}
	info["filepath"], info["ext"] = path, ext
	if has("--sponsorblock-remove") {
		info["sponsorblock_chapters"] = []any{}
	}
	if pf := value("--print-to-file"); pf != "" {
		for i, a := range args[:len(args)-2] {
			if a == "--print-to-file" && strings.HasPrefix(args[i+1], "after_move:") {
				b, _ := json.Marshal(info)
				os.WriteFile(args[i+2], append(b, '\n'), 0o644)
			}
		}
	}
	return 0
}

func ffmpeg(args ...string) error {
	return exec.Command("ffmpeg", append([]string{"-v", "error", "-y"}, args...)...).Run()
}
