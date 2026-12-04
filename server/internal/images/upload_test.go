package images

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func picture(t *testing.T, format, size string) []byte {
	t.Helper()
	out := filepath.Join(t.TempDir(), "p."+format)
	if err := exec.Command("ffmpeg", "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "color=c=red:s="+size,
		"-frames:v", "1", out).Run(); err != nil {
		t.Skip("no ffmpeg")
	}
	b, _ := os.ReadFile(out)
	return b
}

func sizeOf(t *testing.T, path string) (int, int) {
	t.Helper()
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=width,height", "-of", "csv=p=0", path).Output()
	if err != nil {
		t.Fatal(err)
	}
	wh := strings.Split(strings.TrimSpace(string(out)), ",")
	w, _ := strconv.Atoi(wh[0])
	h, _ := strconv.Atoi(wh[1])
	return w, h
}

func TestAnAlbumPictureIsCroppedSquareAndAChannelsWide(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "c.jpg")
	if !SavePicture(bytes.NewReader(picture(t, "png", "320x180")), dest, false) {
		t.Fatal("refused a PNG")
	}
	if w, h := sizeOf(t, dest); w != 180 || h != 180 {
		t.Errorf("square crop: %dx%d", w, h)
	}
	if !SavePicture(bytes.NewReader(picture(t, "jpg", "400x400")), dest, true) {
		t.Fatal("refused a JPEG")
	}
	if w, h := sizeOf(t, dest); w != 400 || h != 224 { // 16:9, the height rounded to even
		t.Errorf("wide crop: %dx%d", w, h)
	}
}

// Uploads come from anyone who can reach the site. Left to guess, ffmpeg also
// opens playlists that read other files (or URLs): only pictures reach it.
func TestAnythingButAPictureIsRefusedBeforeFFmpeg(t *testing.T) {
	hls := []byte("#EXTM3U\n#EXT-X-MEDIA-SEQUENCE:0\n#EXTINF:10.0,\nfile:///etc/passwd\n#EXT-X-ENDLIST\n")
	for name, data := range map[string][]byte{"a playlist named like a picture": hls, "html": []byte("<html>not a picture</html>"),
		"empty": nil, "only starts like a JPEG": []byte("\xff\xd8\xff garbage")} {
		dir := t.TempDir()
		if SavePicture(bytes.NewReader(data), filepath.Join(dir, "c.jpg"), false) {
			t.Errorf("%s: saved", name)
		}
		if left, _ := os.ReadDir(dir); len(left) != 0 {
			t.Errorf("%s: left %v behind", name, left)
		}
	}
	for head, want := range map[string]string{"\xff\xd8\xff\xe0": "jpeg_pipe", "\x89PNG\r\n\x1a\n....": "png_pipe",
		"RIFF\x00\x00\x00\x00WEBPVP8 ": "webp_pipe", "GIF89a": "gif", "BM\x00\x00": "bmp_pipe", "#EXTM3U": "",
		"ffconcat version 1.0": "", "": ""} {
		if got := demuxer([]byte(head)); got != want {
			t.Errorf("demuxer(%q) = %q, want %q", head, got, want)
		}
	}
}
