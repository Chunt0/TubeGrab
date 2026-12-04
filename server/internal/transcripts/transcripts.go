// Package transcripts: video captions as timed text. YouTube captions (saved as
// .meta/<id>.<lang>.vtt) become clean timed lines for the player's CC and the
// transcript panel.
package transcripts

import (
	"html"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"tubegrab/internal/config"
)

var Langs = []string{"en", "en-US", "en-GB", "en-orig"}

// Segment is one spoken line.
type Segment struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Text  string  `json:"text"`
}

var (
	tsRe     = regexp.MustCompile(`^(?:(\d+):)?(\d{2}):(\d{2})[.,](\d{3})`)
	cueSplit = regexp.MustCompile(`\n\s*\n`)
	tag      = regexp.MustCompile(`<[^>]+>`)
	ws       = regexp.MustCompile(`\s+`)
)

func ts(v string) float64 {
	m := tsRe.FindStringSubmatch(strings.TrimSpace(v))
	if m == nil {
		return 0
	}
	h, _ := strconv.Atoi(m[1])
	mi, _ := strconv.Atoi(m[2])
	se, _ := strconv.Atoi(m[3])
	ms, _ := strconv.Atoi(m[4])
	return float64(h*3600+mi*60+se) + float64(ms)/1000
}

// Round as Python's round(x, n) does (ties to even on the exact value).
func Round(x float64, n int) float64 {
	v, _ := strconv.ParseFloat(strconv.FormatFloat(x, 'f', n, 64), 64)
	return v
}

// ParseVTT turns cues into segments, collapsing YouTube's rolling auto-captions
// (each cue repeats the previous line) into one entry per spoken line.
func ParseVTT(text string) []Segment {
	segs := []Segment{}
	var last []string
	for _, block := range cueSplit.Split(strings.ReplaceAll(text, "\r", ""), -1) {
		lines := strings.Split(strings.TrimSpace(block), "\n")
		i := -1
		for k, l := range lines {
			if strings.Contains(l, "-->") {
				i = k
				break
			}
		}
		if i < 0 {
			continue
		}
		ab := strings.SplitN(lines[i], "-->", 3)
		b := ab[1]
		if f := strings.Fields(b); len(f) > 0 {
			b = f[0]
		}
		start, end := ts(ab[0]), ts(b)
		if end-start < 0.05 { // zero-length "transition" cues
			continue
		}
		var body []string
		for _, l := range lines[i+1:] {
			if strings.Contains(l, "<") {
				l = tag.ReplaceAllString(l, "")
			}
			if strings.Contains(l, "&") {
				l = html.UnescapeString(l)
			}
			if l = strings.TrimSpace(ws.ReplaceAllString(l, " ")); l != "" {
				body = append(body, l)
			}
		}
		var fresh []string
		for _, l := range body {
			if !contains(last, l) {
				fresh = append(fresh, l)
			}
		}
		if len(fresh) > 0 {
			segs = append(segs, Segment{Round(start, 2), Round(end, 2), strings.Join(fresh, " ")})
		}
		if len(body) > 0 {
			last = body
		}
	}
	for k := 0; k+1 < len(segs); k++ { // a line lasts until the next one starts (max 8 s)
		segs[k].End = Round(min(segs[k+1].Start, segs[k].Start+8), 2)
	}
	return segs
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// SubFile: a video's caption file, the first language found.
func SubFile(p *config.Paths, vid string) string {
	if vid == "" {
		return ""
	}
	for _, lang := range Langs {
		f := filepath.Join(p.Meta, vid+"."+lang+".vtt")
		if st, err := os.Stat(f); err == nil && st.Size() > 0 {
			return f
		}
	}
	return ""
}

type cached struct {
	mtime time.Time
	segs  []Segment
}

var (
	mu    sync.Mutex
	cache = map[string]cached{}
	order []string
)

const keep = 16 // only the few being watched; search uses the index

// For: a video's transcript ([] without captions).
func For(p *config.Paths, vid string) []Segment {
	f := SubFile(p, vid)
	if f == "" {
		return []Segment{}
	}
	st, err := os.Stat(f)
	if err != nil {
		return []Segment{}
	}
	mu.Lock()
	c, ok := cache[f]
	mu.Unlock()
	if ok && c.mtime.Equal(st.ModTime()) {
		return c.segs
	}
	segs := []Segment{}
	if b, err := os.ReadFile(f); err == nil {
		segs = ParseVTT(strings.ToValidUTF8(string(b), "�"))
	}
	mu.Lock()
	if _, had := cache[f]; !had {
		order = append(order, f)
	}
	cache[f] = cached{st.ModTime(), segs}
	for len(order) > keep {
		delete(cache, order[0])
		order = order[1:]
	}
	mu.Unlock()
	return segs
}
