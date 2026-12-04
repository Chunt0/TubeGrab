package images

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"time"
)

// BadPicture: the answer to an upload that isn't a picture.
const BadPicture = "That file couldn't be read as an image (try a JPEG or PNG)."

// demuxer: the ffmpeg demuxer for an uploaded picture, from its first bytes; ""
// if it isn't a JPEG, PNG, WebP, GIF or BMP. Uploads come from anyone who can
// reach the site, and left to guess the format ffmpeg also opens playlists
// that read other files (or URLs), so only these formats are handed to it.
func demuxer(head []byte) string {
	switch {
	case bytes.HasPrefix(head, []byte("\xff\xd8\xff")):
		return "jpeg_pipe"
	case bytes.HasPrefix(head, []byte("\x89PNG\r\n\x1a\n")):
		return "png_pipe"
	case len(head) >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WEBP":
		return "webp_pipe"
	case bytes.HasPrefix(head, []byte("GIF87a")), bytes.HasPrefix(head, []byte("GIF89a")):
		return "gif"
	case bytes.HasPrefix(head, []byte("BM")):
		return "bmp_pipe"
	}
	return ""
}

// SavePicture: an uploaded image → a cropped JPEG at dest (square, or 16:9 when
// wide). False if it isn't a picture ffmpeg can read.
func SavePicture(src io.Reader, dest string, wide bool) bool {
	crop := "crop='min(iw,ih)':'min(iw,ih)',scale='min(1000,iw)':-2"
	if wide {
		crop = "crop='min(iw,ih*16/9)':'min(ih,iw*9/16)',scale='min(1600,iw)':-2"
	}
	dir := filepath.Dir(dest)
	tmp := filepath.Join(dir, "."+hash(time.Now().String() + dest)[:32]+".upload")
	out := filepath.Join(dir, "."+hash("out" + time.Now().String() + dest)[:32]+".jpg")
	defer os.Remove(tmp)
	defer os.Remove(out)
	f, err := os.Create(tmp)
	if err != nil {
		return false
	}
	_, err = io.Copy(f, src)
	f.Close()
	if err != nil {
		return false
	}
	head := make([]byte, 16)
	if fh, err := os.Open(tmp); err == nil {
		n, _ := io.ReadFull(fh, head)
		head = head[:n]
		fh.Close()
	}
	dm := demuxer(head)
	if dm == "" {
		return false
	}
	if ffmpeg(30*time.Second, "-protocol_whitelist", "file", "-f", dm, "-i", tmp, "-frames:v", "1",
		"-vf", crop, "-q:v", "3", "-y", out) != nil {
		return false
	}
	if st, err := os.Stat(out); err != nil || st.Size() == 0 {
		return false
	}
	return os.Rename(out, dest) == nil
}
