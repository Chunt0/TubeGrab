// Package images: thumbnails and covers. Which picture stands for a file,
// grid-sized copies, embedded album art and poster frames (ffmpeg).
package images

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"tubegrab/internal/config"
	"tubegrab/internal/meta"
)

const (
	SmallW   = 480    // grid cards are ≤ 240 css px wide → sharp on 2× screens
	smallMin = 30_000 // smaller pictures are sent as they are
)

var slots = make(chan struct{}, 2) // don't let a fresh grid start 50 ffmpegs on the NAS

// Thumb: the picture behind a file's thumbnail. The album cover you chose (unless
// own), YouTube's thumbnail, embedded art, or a frame from the video. "" if none.
func Thumb(p *config.Paths, abs string, own bool) string {
	src := ""
	if !own {
		src = meta.ChosenCover(p, abs)
	}
	if src == "" {
		src = meta.MetaThumb(p, meta.VideoID(p, abs, nil))
	}
	if src != "" {
		return src
	}
	st, err := os.Stat(abs)
	if err != nil {
		return ""
	}
	if meta.Kind(abs) == "audio" {
		return embeddedArt(p, abs, st)
	}
	out := filepath.Join(p.Thumbs, hash16(fmt.Sprintf("%s|%d", meta.Rel(p, abs), st.ModTime().Unix()))+".jpg")
	if !exists(out) {
		posterFrame(abs, out)
	}
	if exists(out) {
		return out
	}
	return ""
}

// embeddedArt: cover art inside an audio file (e.g. audio files from elsewhere).
func embeddedArt(p *config.Paths, abs string, st os.FileInfo) string {
	out := filepath.Join(p.Thumbs, hash16(fmt.Sprintf("%s|%d|art", abs, st.ModTime().Unix()))+".jpg")
	if !exists(out) {
		if ffmpeg(20*time.Second, "-i", abs, "-an", "-frames:v", "1", "-y", out) != nil {
			os.Remove(out)
			return ""
		}
	}
	if s, err := os.Stat(out); err == nil && s.Size() > 0 {
		return out
	}
	return ""
}

// posterFrame grabs a frame 1 s in (or the first one).
func posterFrame(abs, out string) {
	for _, seek := range []string{"1", "0"} {
		if ffmpeg(30*time.Second, "-ss", seek, "-i", abs, "-frames:v", "1", "-vf", "scale=640:-2", "-q:v", "4", "-y", out) == nil {
			if s, err := os.Stat(out); err == nil && s.Size() > 0 {
				return
			}
		}
	}
}

// Small: a ≤ 480 px wide JPEG copy of src (made once and kept), or src itself if
// it is already small or can't be shrunk. (The cache names are the ones the
// Python server used, so its copies are reused.)
func Small(p *config.Paths, src string) string {
	st, err := os.Stat(src)
	if err != nil || st.Size() < smallMin {
		return src
	}
	out := filepath.Join(p.Small, hash(fmt.Sprintf("%s|%d|%d", src, st.ModTime().UnixNano(), st.Size()))[:20]+".jpg")
	if exists(out) {
		return out
	}
	slots <- struct{}{}
	defer func() { <-slots }()
	if exists(out) {
		return out
	}
	tmp, err := config.CreateTemp(p.Small, ".*.jpg")
	if err != nil {
		return src
	}
	tmp.Close()
	err = ffmpeg(20*time.Second, "-i", src, "-frames:v", "1", "-vf", fmt.Sprintf("scale='min(%d,iw)':-2", SmallW), "-q:v", "5", "-y", tmp.Name())
	if s, serr := os.Stat(tmp.Name()); err != nil || serr != nil || s.Size() == 0 || os.Rename(tmp.Name(), out) != nil {
		os.Remove(tmp.Name())
		return src
	}
	return out
}

func ffmpeg(timeout time.Duration, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return exec.CommandContext(ctx, "ffmpeg", append([]string{"-hide_banner", "-loglevel", "error"}, args...)...).Run()
}

func hash(s string) string {
	h := sha1.Sum([]byte(s))
	return hex.EncodeToString(h[:])
}

func hash16(s string) string { return hash(s)[:16] }

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// CropSquare crops a picture to its centre square, in place (YouTube shows
// square album art centred in a 16:9 frame). Left as it was if ffmpeg fails.
func CropSquare(path string) {
	ext := filepath.Ext(path)
	tmp := strings.TrimSuffix(path, ext) + ".sq" + ext
	if ffmpeg(30*time.Second, "-i", path, "-vf", "crop='min(iw,ih)':'min(iw,ih)'", "-q:v", "2", "-y", tmp) != nil {
		os.Remove(tmp)
		return
	}
	if os.Rename(tmp, path) != nil {
		os.Remove(tmp)
	}
}
