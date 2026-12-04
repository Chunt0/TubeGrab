// Package tags writes tags into songs: artist, album, track number and the
// like, the embedded cover, the lyrics. ffmpeg remuxes the file (-c copy: the
// audio is copied untouched, every other tag and stream kept) into a temporary
// file beside it, which then replaces it; the file keeps its time, which the
// library sorts by.
package tags

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"tubegrab/internal/meta"
)

// ffmpeg's names for the tags tubegrab writes (the iTunes atoms in an .m4a).
var keys = map[string]string{
	"title": "title", "artist": "artist", "albumartist": "album_artist", "album": "album",
	"tracknumber": "track", "date": "date",
}

// Retag rewrites these tags (title, artist, albumartist, album, tracknumber,
// date; nil values are left as they are) in an audio file.
func Retag(path string, values map[string]any) error {
	if meta.Kind(path) != "audio" {
		return nil
	}
	var args []string
	for k, v := range values {
		key, ok := keys[k]
		if !ok || v == nil {
			continue
		}
		args = append(args, "-metadata", key+"="+meta.Str(v))
	}
	if len(args) == 0 {
		return nil
	}
	return remux(path, []string{"-map", "0"}, args)
}

// Write sets tags and (for an .m4a, when cover is given) the embedded cover
// in one pass, as a fresh download is finished.
func Write(path string, values map[string]any, cover string) error {
	var args []string
	if meta.Kind(path) == "audio" {
		for k, v := range values {
			if key, ok := keys[k]; ok && v != nil {
				args = append(args, "-metadata", key+"="+meta.Str(v))
			}
		}
	}
	maps := []string{"-map", "0"}
	if cover != "" && strings.ToLower(filepath.Ext(path)) == ".m4a" {
		if _, err := os.Stat(cover); err == nil {
			maps = []string{"-i", cover, "-map", "0:a", "-map", "1:v", "-disposition:v:0", "attached_pic"}
		}
	}
	if len(args) == 0 && len(maps) == 2 {
		return nil
	}
	return remux(path, maps, args)
}

// EmbedCover replaces an .m4a's embedded cover with a JPEG.
func EmbedCover(path, jpg string) error {
	if strings.ToLower(filepath.Ext(path)) != ".m4a" {
		return nil
	}
	if _, err := os.Stat(jpg); err != nil {
		return err
	}
	return remux(path, []string{"-i", jpg, "-map", "0:a", "-map", "1:v", "-disposition:v:0", "attached_pic"}, nil)
}

// EmbedLyrics puts plain lyrics into an .m4a.
func EmbedLyrics(path, text string) error {
	if strings.ToLower(filepath.Ext(path)) != ".m4a" || text == "" {
		return nil
	}
	return remux(path, []string{"-map", "0"}, []string{"-metadata", "lyrics=" + text})
}

// remux runs ffmpeg -i path <inputs and maps> -c copy -map_metadata 0 <tags>
// into a temporary file, which replaces path, keeping its times.
func remux(path string, maps, tags []string) error {
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	ext := filepath.Ext(path)
	tmp := filepath.Join(filepath.Dir(path), "."+strings.TrimSuffix(filepath.Base(path), ext)+".tagging"+ext)
	defer os.Remove(tmp)
	args := []string{"-hide_banner", "-loglevel", "error", "-y", "-i", path}
	args = append(args, maps...)
	args = append(args, "-c", "copy", "-map_metadata", "0")
	args = append(args, tags...)
	args = append(args, tmp)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	if out, err := exec.CommandContext(ctx, "ffmpeg", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("ffmpeg: %v: %s", err, strings.TrimSpace(string(out)))
	}
	if s, err := os.Stat(tmp); err != nil || s.Size() == 0 {
		return fmt.Errorf("ffmpeg wrote nothing for %s", filepath.Base(path))
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	return os.Chtimes(path, st.ModTime(), st.ModTime())
}
