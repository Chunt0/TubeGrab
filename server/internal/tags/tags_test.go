package tags

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func song(t *testing.T, dir string, withCover bool) string {
	t.Helper()
	out := filepath.Join(dir, "01 - Song.m4a")
	args := []string{"-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "sine=duration=2"}
	if withCover {
		cover := filepath.Join(dir, "old.jpg")
		exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "color=c=red:s=64x64", "-frames:v", "1", cover).Run()
		args = append(args, "-i", cover, "-map", "0", "-map", "1", "-c:v", "mjpeg", "-disposition:v", "attached_pic")
	}
	args = append(args, "-c:a", "aac", "-metadata", "title=Old", "-metadata", "comment=keep me", out)
	if err := exec.Command("ffmpeg", args...).Run(); err != nil {
		t.Skip("no ffmpeg")
	}
	return out
}

type probe struct {
	Format struct {
		Tags map[string]string `json:"tags"`
	} `json:"format"`
	Streams []struct {
		CodecType   string         `json:"codec_type"`
		Width       int            `json:"width"`
		Disposition map[string]int `json:"disposition"`
	} `json:"streams"`
}

func read(t *testing.T, path string) probe {
	t.Helper()
	out, err := exec.Command("ffprobe", "-v", "error", "-show_format", "-show_streams", "-of", "json", path).Output()
	if err != nil {
		t.Fatal(err)
	}
	var p probe
	json.Unmarshal(out, &p)
	return p
}

func TestRetagKeepsTheRestAndTheFilesTime(t *testing.T) {
	dir := t.TempDir()
	f := song(t, dir, true)
	when := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	os.Chtimes(f, when, when)
	if err := Retag(f, map[string]any{"title": "To Defy", "artist": "Primus", "albumartist": "Primus", "album": "Frizzle Fry",
		"tracknumber": 1, "date": "1990", "ignored": "x", "album_artist_none": nil}); err != nil {
		t.Fatal(err)
	}
	p := read(t, f)
	want := map[string]string{"title": "To Defy", "artist": "Primus", "album_artist": "Primus", "album": "Frizzle Fry", "date": "1990", "comment": "keep me"}
	for k, v := range want {
		if p.Format.Tags[k] != v {
			t.Errorf("%s = %q, want %q", k, p.Format.Tags[k], v)
		}
	}
	if tr := p.Format.Tags["track"]; tr != "1" && tr != "1/0" {
		t.Errorf("track %q", tr)
	}
	if len(p.Streams) != 2 || p.Streams[1].Disposition["attached_pic"] != 1 {
		t.Errorf("the cover was lost: %+v", p.Streams)
	}
	if st, _ := os.Stat(f); !st.ModTime().Equal(when) {
		t.Errorf("time %v, want %v", st.ModTime(), when)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".*")); len(left) != 0 {
		t.Errorf("left behind: %v", left)
	}
	keep(t, f, "retagged.m4a")
}

func TestEmbedCoverReplacesTheOldOne(t *testing.T) {
	dir := t.TempDir()
	f := song(t, dir, true)
	cover := filepath.Join(dir, "new.jpg")
	exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "color=c=blue:s=120x120", "-frames:v", "1", cover).Run()
	if err := EmbedCover(f, cover); err != nil {
		t.Fatal(err)
	}
	p := read(t, f)
	if len(p.Streams) != 2 || p.Streams[1].Width != 120 || p.Streams[1].Disposition["attached_pic"] != 1 || p.Format.Tags["title"] != "Old" {
		t.Errorf("%+v %v", p.Streams, p.Format.Tags)
	}
	keep(t, f, "covered.m4a")
	if err := EmbedCover(filepath.Join(dir, "x.mp4"), cover); err != nil {
		t.Errorf("a video is left alone: %v", err)
	}
}

func TestEmbedLyrics(t *testing.T) {
	dir := t.TempDir()
	f := song(t, dir, false)
	if err := EmbedLyrics(f, "first line\nsecond line"); err != nil {
		t.Fatal(err)
	}
	if got := read(t, f).Format.Tags["lyrics"]; got != "first line\nsecond line" {
		t.Errorf("lyrics %q", got)
	}
	keep(t, f, "lyrics.m4a")
}

// keep: with TAGS_KEEP=<dir>, a copy of the result there (to read it with other tools).
func keep(t *testing.T, f, name string) {
	if d := os.Getenv("TAGS_KEEP"); d != "" {
		b, _ := os.ReadFile(f)
		os.WriteFile(filepath.Join(d, name), b, 0o644)
	}
}
