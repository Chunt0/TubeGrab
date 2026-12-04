// Package albums recognises a playlist of fan uploads as one album.
//
// Someone's "Primus - Frizzle Fry (full album)" playlist of fan uploads carries
// no music metadata, so the plan would file it as a plain playlist. Before an
// audio playlist downloads, its title and entry titles are read; when it looks
// like one album, MusicBrainz (free, open music database; only the guessed
// artist and album name are sent) confirms it and gives the real track list,
// numbers, year and cover. Answers are kept per playlist in .meta/albums.json.
// A port of tubegrab/albums.py.
package albums

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"tubegrab/internal/config"
	"tubegrab/internal/images"
	"tubegrab/internal/meta"
	"tubegrab/internal/naming"
	"tubegrab/internal/tags"
)

// The services (tests point them at a fake).
var (
	MusicBrainz = "https://musicbrainz.org/ws/2"
	CoverArt    = "https://coverartarchive.org"
	client      = &http.Client{Timeout: 15 * time.Second}
	userAgent   = "TubeGrab/1.0 (self-hosted music library)"
	ErrOffline  = errors.New("offline (TUBEGRAB_OFFLINE)")
	retryWait   = 3 * time.Second
	Pace        = 1100 * time.Millisecond // MusicBrainz asks for at most a request a second (tests: 0)
)

const (
	space = `\t\n\v\f\r \x1c-\x1f\x{85}\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}`
	nonW  = `[^\p{L}\p{N}_]`
)

var (
	albumWords = regexp.MustCompile(`(?i)[\(\[]?[` + space + `]*\b(?:(?:the[` + space + `]+)?(?:full|complete|whole|entire)[` + space + `]+(?:album|lp|ep|record)|album[` + space + `]+(?:completo|complet|completa)|full[` + space + `]*-[` + space + `]*album|fullalbum)\b[` + space + `]*[\)\]]?`)
	plJunk     = regexp.MustCompile(`(?i)[\(\[][` + space + `]*(?:hq|hd|high quality|remaster(?:ed)?|\d{4}|lyrics?|audio)[` + space + `]*[\)\]]`)
	yearRe     = regexp.MustCompile(`[\(\[][` + space + `]*(19[5-9]\d|20[0-4]\d)[` + space + `]*[\)\]]|[` + space + `,-](19[5-9]\d|20[0-4]\d)[` + space + `]*$`)
	emptyBrack = regexp.MustCompile(`[\(\[][` + space + `]*[\)\]]`)
	spacesRe   = regexp.MustCompile(`[` + space + `]+`)
)

// JSON fetches a MusicBrainz (mb) or other JSON answer: nil for 404; 429 and
// 503 are tried again. MusicBrainz asks for at most a request a second, kept
// across processes through MBLock's file.
func JSON(p *config.Paths, u string, mb bool) (map[string]any, error) {
	if config.Offline() {
		return nil, ErrOffline
	}
	for attempt := 0; attempt < 3; attempt++ {
		if mb {
			if err := p.MBLock.Lock(); err == nil {
				if st, err := os.Stat(p.MBLock.Path()); err == nil {
					if wait := time.Until(st.ModTime().Add(Pace)); wait > 0 && wait <= Pace {
						time.Sleep(wait)
					}
				}
				now := time.Now()
				os.Chtimes(p.MBLock.Path(), now, now)
				p.MBLock.Unlock()
			}
		}
		req, _ := http.NewRequest("GET", u, nil)
		req.Header.Set("User-Agent", userAgent)
		req.Header.Set("Accept", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		resp.Body.Close()
		switch {
		case resp.StatusCode == 404:
			return nil, nil
		case (resp.StatusCode == 429 || resp.StatusCode == 503) && attempt < 2:
			time.Sleep(retryWait)
			continue
		case resp.StatusCode >= 400:
			return nil, fmt.Errorf("HTTP %d from %s", resp.StatusCode, u)
		}
		out := map[string]any{}
		if err := json.Unmarshal(body, &out); err != nil {
			return nil, err
		}
		return out, nil
	}
	return nil, fmt.Errorf("gave up on %s", u)
}

// Entry is a playlist entry: its video id and title.
type Entry struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// Guess is what the titles say: {artist, album, year, said}; said = the
// playlist calls itself an album ("(full album)").
type Guess struct {
	Artist string `json:"artist"`
	Album  string `json:"album"`
	Year   string `json:"year"`
	Said   bool   `json:"said"`
}

var oneSpace = regexp.MustCompile(`^[` + space + `]$`)

func pyStrip(s string) string {
	return strings.TrimFunc(s, func(r rune) bool { return oneSpace.MatchString(string(r)) })
}

func splitParts(s string) []string {
	var out []string
	for _, p := range naming.Sep.Split(s, -1) {
		if p = pyStrip(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// isUpper: Python's str.isupper (at least one cased letter, none lower case).
func isUpper(s string) bool {
	cased := false
	for _, r := range s {
		if unicode.IsLower(r) || unicode.IsTitle(r) {
			return false
		}
		if unicode.IsUpper(r) {
			cased = true
		}
	}
	return cased
}

// GuessAlbum: what the playlist and entry titles say, or nil.
func GuessAlbum(title string, entries []Entry) *Guess {
	n := len(entries)
	if n < 3 {
		return nil
	}
	counts := map[string]int{}
	var order []string
	spellings := map[string][]string{}
	for _, e := range entries {
		parts := splitParts(e.Title)
		if len(parts) < 2 {
			continue
		}
		ends := []string{parts[0]}
		if parts[len(parts)-1] != parts[0] {
			ends = append(ends, parts[len(parts)-1])
		}
		for _, p := range ends {
			if k := naming.Norm(p); k != "" {
				if _, ok := counts[k]; !ok {
					order = append(order, k)
				}
				counts[k]++
				spellings[k] = append(spellings[k], p)
			}
		}
	}
	said := albumWords.MatchString(title)
	rest := albumWords.ReplaceAllString(title, " ")
	// "(1990)", "[1990]" or a trailing 1990 (not "Taylor Swift - 1989 (Taylor's Version)")
	year := ""
	if m := yearRe.FindStringSubmatchIndex(rest); m != nil {
		if m[2] >= 0 {
			year = rest[m[2]:m[3]]
		} else {
			year = rest[m[4]:m[5]]
		}
		rest = rest[:m[0]] + " " + rest[m[1]:]
	}
	rest = emptyBrack.ReplaceAllString(plJunk.ReplaceAllString(rest, " "), " ")
	artist := ""
	need := max(2.0, 0.6*float64(n))
	best, bestN := "", 0
	for _, k := range order {
		if counts[k] > bestN {
			best, bestN = k, counts[k]
		}
	}
	if bestN > 0 && float64(bestN) >= need {
		// the album name can repeat in every title too ("… - Frizzle Fry"): the
		// artist is the one the playlist starts with
		key := best
		for _, k := range order {
			if float64(counts[k]) >= need && strings.HasPrefix(naming.Norm(rest), k) {
				key = k
				break
			}
		}
		names := spellings[key]
		var uniq []string
		seen := map[string]bool{}
		for _, s := range names {
			if !seen[s] {
				seen[s] = true
				uniq = append(uniq, s)
			}
		}
		count := func(s string) int {
			c := 0
			for _, x := range names {
				if x == s {
					c++
				}
			}
			return c
		}
		sort.SliceStable(uniq, func(i, j int) bool {
			ui, uj := isUpper(uniq[i]), isUpper(uniq[j])
			if ui != uj {
				return !ui
			}
			return count(uniq[i]) > count(uniq[j])
		})
		artist = uniq[0]
	}
	album := rest
	if artist != "" {
		var quoted []string
		for _, w := range strings.Fields(naming.Norm(artist)) {
			quoted = append(quoted, regexp.QuoteMeta(w))
		}
		a := strings.Join(quoted, nonW+`+`)
		if a != "" && regexp.MustCompile(a).MatchString(naming.Norm(rest)) {
			album = regexp.MustCompile(`(?i)^`+nonW+`*`+a+nonW+`*|`+nonW+`*`+a+nonW+`*$`).ReplaceAllString(rest, " ")
		}
		// "Primus Frizzle Fry": strip the artist's words however they're written
		var ws []string
		for _, w := range strings.Fields(artist) {
			ws = append(ws, regexp.QuoteMeta(w))
		}
		joined := strings.Join(ws, nonW+`+`)
		album = regexp.MustCompile(`(?i)^`+nonW+`*`+joined+`(?:'s)?`+nonW+`*`).ReplaceAllString(pyStrip(album), "")
		album = regexp.MustCompile(`(?i)`+nonW+`*`+joined+nonW+`*$`).ReplaceAllString(album, "")
	}
	album = strings.Trim(spacesRe.ReplaceAllString(album, " "), " -–—|:~.,")
	if album == "" || (artist == "" && !said) {
		return nil
	}
	return &Guess{Artist: artist, Album: album, Year: year, Said: said}
}

// Guesses: ways to read a guess. As is, or, with no artist in the entry titles,
// "Artist - Album" / "Nirvana Nevermind" split from the playlist title.
func Guesses(g Guess) []Guess {
	if g.Artist != "" {
		return []Guess{g}
	}
	if parts := splitParts(g.Album); len(parts) == 2 {
		a, b := g, g
		a.Artist, a.Album = parts[0], parts[1]
		b.Artist, b.Album = parts[1], parts[0]
		return []Guess{a, b}
	}
	words := strings.Fields(g.Album)
	var out []Guess
	for k := 1; k < min(4, len(words)); k++ {
		x := g
		x.Artist, x.Album = strings.Join(words[:k], " "), strings.Join(words[k:], " ")
		out = append(out, x)
	}
	return out
}

// Quote a MusicBrainz search value.
func Quote(s string) string {
	return `"` + strings.NewReplacer(`\`, " ", `"`, " ").Replace(s) + `"`
}

func get(m map[string]any, path ...string) any {
	var cur any = m
	for _, k := range path {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = mm[k]
	}
	return cur
}

func num(v any) float64 {
	if f, ok := v.(float64); ok {
		return f
	}
	return 0
}

// release: the MusicBrainz release whose track list best matches the entries.
func release(p *config.Paths, g Guess, entries []Entry) (*naming.Album, error) {
	q := "release:" + Quote(g.Album)
	if g.Artist != "" {
		q += " AND artist:" + Quote(g.Artist)
	}
	found, err := JSON(p, MusicBrainz+"/release/?"+url.Values{"query": {q}, "limit": {"25"}, "fmt": {"json"}}.Encode(), true)
	if err != nil {
		return nil, err
	}
	var cands []map[string]any
	for _, r := range asList(get(found, "releases")) {
		if rm, ok := r.(map[string]any); ok && num(rm["score"]) >= 90 {
			cands = append(cands, rm)
		}
	}
	if len(cands) == 0 {
		return nil, nil
	}
	n := len(entries)
	sort.SliceStable(cands, func(i, j int) bool {
		ki, kj := releaseKey(cands[i], n), releaseKey(cands[j], n)
		for x := range ki {
			if ki[x] != kj[x] {
				return ki[x] < kj[x]
			}
		}
		return false
	})
	type pick struct {
		full   map[string]any
		pairs  map[int]int
		tracks []map[string]any
	}
	var best *pick
	seen := map[float64]bool{}
	for _, r := range cands {
		tc := num(r["track-count"])
		if r["track-count"] == nil {
			tc = -1
		}
		if seen[tc] {
			continue
		}
		seen[tc] = true
		id, _ := r["id"].(string)
		full, err := JSON(p, MusicBrainz+"/release/"+id+"?inc=recordings+artist-credits+release-groups&fmt=json", true)
		if err != nil {
			return nil, err
		}
		if full == nil {
			continue
		}
		var tracks []map[string]any
		var titles []string
		for _, m := range asList(full["media"]) {
			mm, _ := m.(map[string]any)
			for _, t := range asList(mm["tracks"]) {
				if tm, ok := t.(map[string]any); ok {
					tracks = append(tracks, tm)
					s, _ := tm["title"].(string)
					titles = append(titles, s)
				}
			}
		}
		pairs := MatchTracks(entries, titles, g)
		if best == nil || len(pairs) > len(best.pairs) {
			best = &pick{full, pairs, tracks}
		}
		if len(seen) >= 3 || len(pairs) == n {
			break
		}
	}
	if best == nil || float64(len(best.pairs)) < max(3, 0.6*float64(min(n, len(best.tracks)))) {
		return nil, nil
	}
	full := best.full
	rg, _ := full["release-group"].(map[string]any)
	var credit strings.Builder
	for _, c := range asList(full["artist-credit"]) {
		cm, _ := c.(map[string]any)
		s1, _ := cm["name"].(string)
		s2, _ := cm["joinphrase"].(string)
		credit.WriteString(s1 + s2)
	}
	artist := pyStrip(credit.String())
	if artist == "" {
		artist = g.Artist
	}
	yr := meta.Str(meta.Or(get(rg, "first-release-date"), full["date"], ""))
	yr = string([]rune(yr)[:min(4, len([]rune(yr)))])
	var year any = yr
	if !isDigits(yr) {
		year = nilIfEmpty(g.Year)
	}
	title, _ := full["title"].(string)
	if title == "" {
		title = g.Album
	}
	album := &naming.Album{Artist: artist, Album: title, Year: year, MBID: meta.Str(full["id"]), RGID: meta.Str(get(rg, "id")),
		Tracks: map[string]naming.Track{}}
	for i, j := range best.pairs {
		t, _ := best.tracks[j]["title"].(string)
		album.Tracks[entries[i].ID] = naming.Track{No: j + 1, Title: t}
	}
	return album, nil
}

func releaseKey(r map[string]any, n int) [3]float64 {
	tc := num(r["track-count"])
	d := tc - float64(n)
	if d < 0 {
		d = -d
	}
	k := [3]float64{d, 1, 1}
	if r["status"] == "Official" {
		k[1] = 0
	}
	if get(r, "release-group", "primary-type") == "Album" {
		k[2] = 0
	}
	return k
}

func asList(v any) []any {
	l, _ := v.([]any)
	return l
}

func isDigits(s string) bool {
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return s != ""
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_' }

// containsWord: Python's re.search(rf"\b{re.escape(needle)}\b", hay), with
// Unicode word boundaries.
func containsWord(hay, needle string) bool {
	if needle == "" {
		return false
	}
	h, nd := []rune(hay), []rune(needle)
	for i := 0; i+len(nd) <= len(h); i++ {
		if string(h[i:i+len(nd)]) != needle {
			continue
		}
		if boundary(h, i, nd[0], true) && boundary(h, i+len(nd), nd[len(nd)-1], false) {
			return true
		}
	}
	return false
}

// boundary: is there a \b at position i (before: the needle starts there)?
func boundary(h []rune, i int, edge rune, before bool) bool {
	var other bool
	if before {
		other = i > 0 && isWordRune(h[i-1])
	} else {
		other = i < len(h) && isWordRune(h[i])
	}
	return isWordRune(edge) != other
}

// MatchTracks: entry index → track index, best pairs first, each track used once.
func MatchTracks(entries []Entry, titles []string, g Guess) map[int]int {
	tn := make([]string, len(titles))
	for j, t := range titles {
		tn[j] = naming.Norm(t)
	}
	type sc struct {
		s    float64
		i, j int
	}
	var scored []sc
	for i, e := range entries {
		en := naming.Norm(naming.LocalTitle(e.Title, g.Artist, g.Album))
		full := naming.Norm(e.Title)
		for j, t := range tn {
			if t == "" || en == "" {
				continue
			}
			s := ratio(en, t)
			if len([]rune(t)) >= 4 && (containsWord(en, t) || containsWord(full, t)) {
				s = max(s, 0.86)
			}
			if s >= 0.8 {
				scored = append(scored, sc{s, i, j})
			}
		}
	}
	sort.Slice(scored, func(a, b int) bool { // sorted((s, i, j), reverse=True)
		x, y := scored[a], scored[b]
		if x.s != y.s {
			return x.s > y.s
		}
		if x.i != y.i {
			return x.i > y.i
		}
		return x.j > y.j
	})
	pairs := map[int]int{}
	used := map[int]bool{}
	for _, s := range scored {
		if _, ok := pairs[s.i]; !ok && !used[s.j] {
			pairs[s.i] = s.j
			used[s.j] = true
		}
	}
	return pairs
}

// Identify: the album this playlist is (nil if it isn't one). entries in
// playlist order; url: the playlist's page.
func Identify(p *config.Paths, plID, title string, entries []Entry, pageURL string) *naming.Album {
	var es []Entry
	for _, e := range entries {
		if e.ID != "" {
			es = append(es, e)
		}
	}
	entries = es
	if p.AlbumsLock.Lock() == nil {
		raw := readCache(p).Get(plID)
		p.AlbumsLock.Unlock()
		if raw != nil {
			var hit naming.Album
			meta.DecodeInto(raw, &hit)
			all := true
			for _, e := range entries {
				if _, ok := hit.Tracks[e.ID]; !ok {
					all = false
				}
			}
			if hit.None {
				return nil
			}
			if all {
				return &hit
			}
		}
	}
	guess := GuessAlbum(title, entries)
	var album *naming.Album
	answered := true
	if guess != nil {
		for _, g := range Guesses(*guess) {
			a, err := release(p, g, entries)
			if err != nil { // offline: decide from the titles alone, ask again next time
				log.Printf("MusicBrainz lookup failed: %v", err)
				answered = false
				break
			}
			if a != nil {
				album, guess = a, &g
				break
			}
		}
		if album == nil && guess.Said && guess.Artist != "" {
			album = &naming.Album{Artist: guess.Artist, Album: guess.Album, Year: nilIfEmpty(guess.Year), Tracks: map[string]naming.Track{}}
		}
	}
	if album != nil {
		taken := map[int]bool{}
		for _, t := range album.Tracks {
			if n, ok := naming.PyInt(t.No); ok {
				taken[n] = true
			}
		}
		for i, e := range entries {
			if _, ok := album.Tracks[e.ID]; ok {
				continue
			}
			// not on the release (a bonus track…): its playlist position, when free
			var no any
			if !taken[i+1] && album.MBID == "" {
				no = i + 1
			}
			album.Tracks[e.ID] = naming.Track{No: no, Title: naming.LocalTitle(e.Title, guess.Artist, guess.Album)}
		}
		album.GuessArtist, album.GuessAlbum = guess.Artist, guess.Album
		album.URL = pageURL
		if album.URL == "" {
			album.URL = "https://www.youtube.com/playlist?list=" + plID
		}
	}
	if album != nil || answered {
		if p.AlbumsLock.Lock() == nil {
			var v any = album
			if album == nil {
				v = map[string]bool{"none": true}
			}
			meta.WriteJSON(p, filepath.Join(p.Meta, "albums.json"), readCache(p).Set(plID, v))
			p.AlbumsLock.Unlock()
		}
	}
	return album
}

func readCache(p *config.Paths) meta.Ordered {
	b, err := os.ReadFile(filepath.Join(p.Meta, "albums.json"))
	if err != nil {
		return meta.Ordered{}
	}
	return meta.DecodeObject(b)
}

// ForgetNone drops a "not an album" answer, so the next look asks again (you
// said it's music).
func ForgetNone(p *config.Paths, plID string) {
	if p.AlbumsLock.Lock() != nil {
		return
	}
	defer p.AlbumsLock.Unlock()
	c := readCache(p)
	var hit naming.Album
	if raw := c.Get(plID); raw != nil {
		meta.DecodeInto(raw, &hit)
		if hit.None {
			c, _ = c.Delete(plID)
			meta.WriteJSON(p, filepath.Join(p.Meta, "albums.json"), c)
		}
	}
}

// Cover: the album's front cover from the Cover Art Archive, unless you chose one.
func Cover(p *config.Paths, key string, album *naming.Album) {
	folder := filepath.Join(p.Downloads, filepath.FromSlash(key))
	entry := meta.Folders(p)[key]
	if album == nil || album.MBID == "" || meta.Truthy(entry["cover_file"]) || meta.Truthy(entry["cover"]) || !isDirPath(folder) || config.Offline() {
		return
	}
	var data []byte
	for _, path := range []string{"release/" + album.MBID, rgPath(album)} {
		if path == "" {
			continue
		}
		req, _ := http.NewRequest("GET", CoverArt+"/"+path+"/front-500", nil)
		req.Header.Set("User-Agent", userAgent)
		resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
		if err != nil {
			continue
		}
		if resp.StatusCode == 200 {
			data, _ = io.ReadAll(io.LimitReader(resp.Body, 20<<20))
		}
		resp.Body.Close()
		if len(data) > 0 {
			break
		}
	}
	name := meta.NewID(10) + ".jpg"
	if len(data) == 0 || !images.SavePicture(strings.NewReader(string(data)), filepath.Join(p.Covers, name), false) {
		return
	}
	if p.MetaLock.Lock() != nil {
		return
	}
	folders := map[string]map[string]any{}
	meta.ReadJSONNumbers(p.Folders, &folders)
	e := folders[key]
	if e == nil {
		e = map[string]any{}
	}
	if meta.Truthy(e["cover_file"]) || meta.Truthy(e["cover"]) { // you picked one meanwhile
		p.MetaLock.Unlock()
		os.Remove(filepath.Join(p.Covers, name))
		return
	}
	e["cover_file"] = name
	folders[key] = e
	meta.WriteJSON(p, p.Folders, folders)
	p.MetaLock.Unlock()
	entries, _ := os.ReadDir(folder)
	for _, f := range entries {
		if f.Type().IsRegular() && meta.Kind(f.Name()) == "audio" && config.IsMedia(f.Name()) {
			tags.EmbedCover(filepath.Join(folder, f.Name()), filepath.Join(p.Covers, name))
		}
	}
}

func rgPath(a *naming.Album) string {
	if a.RGID == "" {
		return ""
	}
	return "release-group/" + a.RGID
}

func isDirPath(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}
