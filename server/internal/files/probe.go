package files

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"tubegrab/internal/config"
	"tubegrab/internal/meta"
)

// Times of a file as Python's os.stat gives them: whole nanoseconds, and the
// float seconds Python computes from them (sec + nsec·1e-9, which is not always
// ns/1e9 to the last bit; the index stores the float).
func Times(st os.FileInfo) (ns int64, secs float64) {
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		return s.Mtim.Sec*1e9 + s.Mtim.Nsec, float64(s.Mtim.Sec) + float64(s.Mtim.Nsec)*1e-9
	}
	t := st.ModTime()
	return t.UnixNano(), float64(t.Unix()) + float64(t.Nanosecond())*1e-9
}

// Probe: a file's duration and video height, from ffprobe.
type Probe struct {
	Duration *float64 `json:"duration"`
	Height   *int64   `json:"height"`
}

var (
	probeMu    sync.Mutex
	probeCache map[string]Probe // seeded from probe.json (written by versions before the index)
)

// ProbeFile: duration and height, cached per path, whole-second mtime and size.
func ProbeFile(p *config.Paths, path string, st os.FileInfo) Probe {
	_, secs := Times(st)
	key := fmt.Sprintf("%s|%d|%d", path, int64(math.Trunc(secs)), st.Size())
	probeMu.Lock()
	if probeCache == nil {
		probeCache = map[string]Probe{}
		meta.ReadJSON(filepath.Join(p.Meta, "probe.json"), &probeCache)
	}
	hit, ok := probeCache[key]
	probeMu.Unlock()
	if ok {
		return hit
	}
	res := ffprobe(path)
	probeMu.Lock()
	probeCache[key] = res
	probeMu.Unlock()
	return res
}

func ffprobe(path string) Probe {
	var res Probe
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ffprobe", "-v", "error", "-show_entries",
		"format=duration:stream=height,codec_type:stream_disposition=attached_pic", "-of", "json", path).Output()
	if err != nil && len(out) == 0 {
		return res
	}
	var data struct {
		Format struct {
			Duration string `json:"duration"`
		} `json:"format"`
		Streams []struct {
			CodecType   string         `json:"codec_type"`
			Height      int64          `json:"height"`
			Disposition map[string]int `json:"disposition"`
		} `json:"streams"`
	}
	if json.Unmarshal(out, &data) != nil {
		return res
	}
	if d := data.Format.Duration; d != "" {
		if f, err := strconv.ParseFloat(strings.TrimSpace(d), 64); err == nil {
			r := round2(f)
			res.Duration = &r
		}
	}
	for _, s := range data.Streams {
		if s.CodecType == "video" && s.Height != 0 && s.Disposition["attached_pic"] == 0 {
			h := s.Height
			res.Height = &h
			break
		}
	}
	return res
}

func round2(x float64) float64 {
	v, _ := strconv.ParseFloat(strconv.FormatFloat(x, 'f', 2, 64), 64)
	return v
}

var legacyID = regexp.MustCompile(`\s*\[[A-Za-z0-9_-]{11}\]$`)

// DisplayTitle: "03 - Song [dQw4w9WgXcQ].m4a" → "Song".
func DisplayTitle(name string) string {
	base := filepath.Base(name)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	if s := legacyID.ReplaceAllString(stem, ""); s != "" {
		stem = s
	}
	return config.IndexPfxRe.ReplaceAllString(stem, "")
}

// Chapter as rows and answers show it.
type Chapter struct {
	Start float64 `json:"start"`
	Title string  `json:"title"`
}

// CleanChapters: real chapters only (not the single "whole video" one that
// cutting sponsors leaves). nil if none.
func CleanChapters(m map[string]any) []Chapter {
	ch, _ := m["chapters"].([]any)
	if len(ch) < 2 {
		return nil
	}
	all := true
	for _, c := range ch {
		cm, _ := c.(map[string]any)
		if !sameValue(cm["title"], m["title"]) {
			all = false
		}
	}
	if all {
		return nil
	}
	out := make([]Chapter, 0, len(ch))
	for _, c := range ch {
		cm, _ := c.(map[string]any)
		start := 0.0
		if f := meta.Float(cm["start_time"]); f != nil {
			start = round2(*f)
		}
		out = append(out, Chapter{start, meta.Str(meta.Or(cm["title"], ""))})
	}
	return out
}

func sameValue(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
