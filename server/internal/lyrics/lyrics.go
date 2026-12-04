// Package lyrics: song lyrics, synced where possible (looked up on LRCLIB by
// the download worker and kept as .meta/<id>.lrc or <id>.lyrics.txt).
package lyrics

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"tubegrab/internal/config"
	"tubegrab/internal/files"
	"tubegrab/internal/meta"
	"tubegrab/internal/naming"
	"tubegrab/internal/tags"
	"tubegrab/internal/transcripts"
)

var lrcLine = regexp.MustCompile(`\[(\d+):(\d{2}(?:[.:]\d{1,3})?)\]`)

// ParseLRC: "[01:02.50] line" → segments (empty lines end the previous one).
func ParseLRC(text string) []transcripts.Segment {
	type row struct {
		t     float64
		words string
	}
	var rows []row
	for _, line := range splitLines(text) {
		stamps := lrcLine.FindAllStringSubmatch(line, -1)
		if stamps == nil {
			continue
		}
		words := strings.TrimSpace(lrcLine.ReplaceAllString(line, ""))
		for _, s := range stamps {
			mi, _ := strconv.Atoi(s[1])
			se, _ := strconv.ParseFloat(strings.Replace(s[2], ":", ".", 1), 64)
			rows = append(rows, row{float64(mi)*60 + se, words})
		}
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].t < rows[j].t })
	segs := []transcripts.Segment{}
	for k, r := range rows {
		end := r.t + 6
		if k+1 < len(rows) {
			end = rows[k+1].t
		}
		if r.words != "" {
			segs = append(segs, transcripts.Segment{Start: transcripts.Round(r.t, 2), End: transcripts.Round(end, 2), Text: r.words})
		}
	}
	return segs
}

// splitLines splits as Python's str.splitlines does for the breaks lyrics use.
func splitLines(s string) []string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	return strings.Split(s, "\n")
}

// LRCLIB: the lyrics service (tests point it at a fake).
var (
	LRCLIB     = "https://lrclib.net/api"
	lrcClient  = &http.Client{Timeout: 15 * time.Second}
	lrcPace    = 1500 * time.Millisecond // at most a request every 1.5 s
	lrcMu      sync.Mutex                // (be gentle with the free service: one lookup at a time)
	lrcLast    time.Time
	ErrOffline = errors.New("offline (TUBEGRAB_OFFLINE)")
)

// lrclib asks LRCLIB; nil for "no such song" (404) and queries it won't
// answer (400: a 63-minute mix). Hold lrcMu.
func lrclib(path string, params [][2]string) (any, error) {
	if config.Offline() {
		return nil, ErrOffline
	}
	q := url.Values{}
	for _, kv := range params {
		if kv[1] != "" {
			q.Add(kv[0], kv[1])
		}
	}
	u := LRCLIB + "/" + path + "?" + q.Encode()
	for attempt := 0; attempt < 4; attempt++ {
		if wait := time.Until(lrcLast.Add(lrcPace)); wait > 0 {
			time.Sleep(wait)
		}
		lrcLast = time.Now()
		req, _ := http.NewRequest("GET", u, nil)
		req.Header.Set("User-Agent", "TubeGrab (self-hosted music library)")
		resp, err := lrcClient.Do(req)
		if err != nil {
			return nil, err
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
		resp.Body.Close()
		switch {
		case resp.StatusCode == 400 || resp.StatusCode == 404:
			return nil, nil
		case resp.StatusCode == 429 && attempt < 3: // slow down as asked
			wait := 30 * time.Second
			if s, err := strconv.ParseFloat(resp.Header.Get("Retry-After"), 64); err == nil {
				wait = time.Duration(s * float64(time.Second))
			}
			time.Sleep(wait)
			continue
		case resp.StatusCode >= 400:
			return nil, fmt.Errorf("HTTP %d from LRCLIB", resp.StatusCode)
		}
		var out any
		if err := json.Unmarshal(body, &out); err != nil {
			return nil, err
		}
		return out, nil
	}
	return nil, fmt.Errorf("gave up on LRCLIB")
}

// Fetch looks a library song's lyrics up: "synced", "plain" or "" (none).
// Synced lyrics → <id>.lrc, plain only → <id>.lyrics.txt, nothing found →
// <id>.nolyrics (not asked again until force).
func Fetch(p *config.Paths, path string, force bool) (string, error) {
	vid := meta.VideoID(p, path, nil)
	if vid == "" || meta.Kind(path) != "audio" {
		return "", nil
	}
	lrc, txt, miss := filepath.Join(p.Meta, vid+".lrc"), filepath.Join(p.Meta, vid+".lyrics.txt"), filepath.Join(p.Meta, vid+".nolyrics")
	if !force && (exists(lrc) || exists(txt) || exists(miss)) {
		switch {
		case exists(lrc):
			return "synced", nil
		case exists(txt):
			return "plain", nil
		}
		return "", nil
	}
	m := meta.MetaFor(p, vid)
	artist := meta.Str(meta.Or(m["album_artist"], m["artist"], cleanChannel(m["uploader"])))
	track := meta.Str(meta.Or(m["track"], m["title"]))
	var dur float64
	if f := meta.Float(m["duration"]); f != nil && *f != 0 {
		dur = *f
	} else if st, err := os.Stat(path); err == nil {
		if d := files.ProbeFile(p, path, st).Duration; d != nil {
			dur = *d
		}
	}
	if artist == "" || track == "" {
		return "", nil
	}
	durS := ""
	if dur != 0 {
		durS = strconv.Itoa(int(math.RoundToEven(dur)))
	}
	lrcMu.Lock()
	got, err := lrclib("get", [][2]string{{"artist_name", artist}, {"track_name", track}, {"album_name", meta.Str(m["album"])}, {"duration", durS}})
	rec, _ := got.(map[string]any)
	if err == nil && rec == nil { // no exact match: search, prefer the closest length
		var found any
		found, err = lrclib("search", [][2]string{{"artist_name", artist}, {"track_name", track}})
		var hits []map[string]any
		l, _ := found.([]any)
		for _, x := range l {
			if r, ok := x.(map[string]any); ok && (meta.Truthy(r["plainLyrics"]) || meta.Truthy(r["syncedLyrics"])) {
				hits = append(hits, r)
			}
		}
		if dur != 0 {
			sort.SliceStable(hits, func(i, j int) bool {
				return math.Abs(num(hits[i]["duration"])-dur) < math.Abs(num(hits[j]["duration"])-dur)
			})
		}
		if len(hits) > 0 {
			rec = hits[0]
		}
	}
	lrcMu.Unlock()
	if err != nil {
		return "", err
	}
	for _, f := range []string{lrc, txt, miss} {
		os.Remove(f)
	}
	synced, _ := rec["syncedLyrics"].(string)
	plain, _ := rec["plainLyrics"].(string)
	if rec == nil || meta.Truthy(rec["instrumental"]) || (plain == "" && synced == "") {
		os.WriteFile(miss, []byte(meta.Now()), config.FileMode)
		meta.MetaChanged(meta.Change{Vids: []string{vid}})
		return "", nil
	}
	// synced lines only line up when it's the same recording (music videos often add intros)
	sameCut := dur == 0 || math.Abs(num(rec["duration"])-dur) <= 3
	if plain == "" {
		var lines []string
		for _, sg := range ParseLRC(synced) {
			lines = append(lines, sg.Text)
		}
		plain = strings.Join(lines, "\n")
	}
	kind := "plain"
	if synced != "" && sameCut {
		os.WriteFile(lrc, []byte(synced), config.FileMode)
		kind = "synced"
	} else {
		os.WriteFile(txt, []byte(plain), config.FileMode)
	}
	tags.EmbedLyrics(path, plain)
	meta.MetaChanged(meta.Change{Vids: []string{vid}})
	return kind, nil
}

func num(v any) float64 {
	if f := meta.Float(v); f != nil {
		return *f
	}
	return 0
}

func cleanChannel(v any) any {
	if s, ok := v.(string); ok && s != "" {
		return naming.CleanChannel(s)
	}
	return v
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// FetchLater looks a song's lyrics up in the background (the done channel
// closes when it has).
func FetchLater(p *config.Paths, path string) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		if _, err := Fetch(p, path, false); err != nil {
			log.Printf("lyrics lookup failed for %s: %v", filepath.Base(path), err)
		}
	}()
	return done
}

// Backfill looks lyrics up for songs that haven't been checked yet; it stops
// (to try again next start) when LRCLIB can't be reached.
func Backfill(p *config.Paths) {
	byPath := meta.IDsByPath(meta.Index(p))
	for _, path := range meta.Media(p) {
		rel := meta.Rel(p, path)
		if !strings.HasPrefix(rel, "Music/") || meta.Kind(path) != "audio" {
			continue
		}
		vid := meta.VideoID(p, path, byPath)
		if vid == "" || exists(filepath.Join(p.Meta, vid+".lrc")) || exists(filepath.Join(p.Meta, vid+".lyrics.txt")) ||
			exists(filepath.Join(p.Meta, vid+".nolyrics")) {
			continue
		}
		if _, err := Fetch(p, path, false); err != nil {
			log.Printf("lyrics backfill paused: %v", err)
			return
		}
	}
}

// Refresh looks a song up again (after fixing its title): (status, answer).
func Refresh(p *config.Paths, name string) (int, map[string]any) {
	path, ok := files.SafePath(p, name, false)
	if !ok {
		return 404, map[string]any{"error": "File not found."}
	}
	kind, err := Fetch(p, path, true)
	if err != nil {
		return 502, map[string]any{"error": "Couldn't reach the lyrics service."}
	}
	var found any
	if kind != "" {
		found = kind
	}
	return 200, map[string]any{"found": found}
}
