// Command tg: the TubeGrab library and playlists from the command line, for
// agents and people (the playlist skill's tool; a port of tg.py).
//
// Prints the music library as compact tab-separated tables (one line per song
// or album), so a big library fits in a few thousand short lines, and creates
// or changes playlists from song ids.
//
//	tg stats                                   overview: genres, artists, plays, favorites
//	tg albums [--genre G] [--artist A] [--years 1990-1999] [--fav]
//	tg songs  [filters] [--sort S] [--limit N]  (tg songs -h for the filters)
//	tg playlists                               your playlists
//	tg show PLAYLIST_ID                        one playlist's songs
//	tg create "Title" [-d "Description"] ID…   (ids as arguments, or one per line on stdin)
//	tg add PLAYLIST_ID ID…                     append songs
//	tg replace PLAYLIST_ID ID…                 new song list, in this order
//	tg rename PLAYLIST_ID "Title" [-d "Description"]
//	tg notes PLAYLIST_ID [-f FILE] [--songs FILE] [--clear]
//	tg dislikes                                what the user marked as disliked
//	tg dislike|undislike song|album|artist X…  mark or unmark (only when the user asks)
//	tg delete ID… | --album KEY… | --artist A  delete files: shows what would go; --yes deletes
//
// taste (the audio-embedding service on agent-sandbox; it learns from hearts, dislikes, plays):
//
//	tg similar ID [-n N] [--other-artists]     songs that sound like it
//	tg search "words" [-n N] [--taste 0.3]     songs whose sound matches a description
//	tg taste [--bottom|--unsure] [-n N]        the model's best / worst / least sure guesses
//	tg explain ID                              why a song scores as it does
//	tg profile                                 what the user tends to like / dislike, in words
//	tg mix [--seed ID…] [--text "…"] [options] build a playlist (tg mix -h)
//	tg discover [-n N] [--create]              songs to heart or dislike, so the model learns
//	tg changes | feedback | eval | taste-status   what changed, how its playlists did, accuracy
//
// Disliked songs (and the songs of disliked albums / artists) are left out of
// `songs` unless --disliked or --with-disliked asks for them.
//
// A song's id is the first column of `songs` (its YouTube id, or its library
// path for files without one). Server: $TUBEGRAB_URL, else the NAS on the LAN.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

var (
	server           = envOr("TUBEGRAB_URL", "http://192.168.254.10:8765")
	taste            = envOr("TASTE_URL", "http://127.0.0.1:8766")
	public           = envOr("TUBEGRAB_PUBLIC", "https://tube.putty-ai.com")
	stdin  io.Reader = os.Stdin
	out    io.Writer = os.Stdout
)

func envOr(k, def string) string {
	v := os.Getenv(k)
	if v == "" {
		v = def
	}
	return strings.TrimRight(v, "/")
}

// die: sys.exit("tg: …").
func die(format string, a ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", a...)
	exit(1)
}

var exit = os.Exit

func p(a ...any)                 { fmt.Fprintln(out, a...) }
func pf(format string, a ...any) { fmt.Fprintf(out, format, a...) }

func request(base, path string, body any, method string, timeout time.Duration) ([]byte, int, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	if method == "" {
		method = "GET"
		if body != nil {
			method = "POST"
		}
	}
	req, err := http.NewRequest(method, base+path, rd)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: timeout}).Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	return raw, resp.StatusCode, err
}

func errMsg(raw []byte, status int) string {
	if v, err := decode(raw); err == nil {
		if m := str(asObj(v).get("error")); m != "" {
			return m
		}
	}
	return fmt.Sprintf("HTTP %d", status)
}

func reason(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err.Error()
	}
	return err.Error()
}

// call: TubeGrab's API.
func call(path string, body any, method string) *obj {
	raw, status, err := request(server, path, body, method, 60*time.Second)
	if err != nil {
		die("tg: can't reach %s: %s", server, reason(err))
	}
	if status >= 400 {
		die("tg: %s (%s)", errMsg(raw, status), path)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return &obj{m: map[string]any{}}
	}
	v, err := decode(raw)
	if err != nil {
		die("tg: %s: %v", path, err)
	}
	return asObj(v)
}

// ask: the taste service (runs on agent-sandbox; every answer first picks up new marks).
func ask(path string, body any) *obj {
	raw, status, err := request(taste, path, body, "", 600*time.Second)
	if err != nil {
		die("tg: the taste service isn't answering at %s (%s). It runs on agent-sandbox: "+
			"systemctl --user status tubegrab-taste", taste, reason(err))
	}
	if status >= 400 {
		die("tg: taste: %s", errMsg(raw, status))
	}
	v, err := decode(raw)
	if err != nil {
		die("tg: taste: %v", err)
	}
	return asObj(v)
}

var folder = cases.Fold()

// fold: NFKD without combining marks, casefolded.
func fold(s string) string {
	var b strings.Builder
	for _, r := range norm.NFKD.String(s) {
		if !unicode.Is(unicode.Mn, r) && !unicode.Is(unicode.Me, r) && !unicode.Is(unicode.Mc, r) {
			b.WriteRune(r)
		}
	}
	return folder.String(b.String())
}

// ---------------------------------------------------------------- loading

type song struct {
	*obj
	sid, ref, name, collection string
	genres                     []string
	fav, favAny, bad, badAny   bool
}

func (s *song) artist() string { return str(s.get("artist")) }
func (s *song) title() string  { return str(s.get("title")) }
func (s *song) album() string  { return str(s.get("album")) }
func (s *song) plays() int     { return int(num(s.get("plays"))) }
func (s *song) duration() float64 {
	return num(s.get("duration"))
}

type album struct {
	*obj
	fav, bad bool
}

func (c *album) key() string      { return str(c.get("key")) }
func (c *album) genres() []string { return strs(c.get("genres")) }

func strs(v any) []string {
	var out []string
	for _, x := range asList(v) {
		out = append(out, str(x))
	}
	return out
}

type marks struct{ songs, albums, artists []string }

func marksOf(o *obj) marks {
	return marks{strs(o.get("songs")), strs(o.get("albums")), strs(o.get("artists"))}
}

func setOf(l []string) map[string]bool {
	m := map[string]bool{}
	for _, x := range l {
		m[x] = true
	}
	return m
}

// load: albums (with genres), every song (with plays, genres, favorites, dislikes).
func load() ([]*album, []*song, marks, marks) {
	lib := call("/api/library", nil, "")
	favs := marksOf(call("/api/favorites", nil, ""))
	bad := marksOf(call("/api/dislikes", nil, ""))
	var albums []*album
	genres := map[string][]string{}
	for _, c := range asList(lib.get("collections")) {
		o := asObj(c)
		if str(o.get("section")) == "Music" {
			a := &album{obj: o}
			albums = append(albums, a)
			genres[a.key()] = a.genres()
		}
	}
	var songs []*song
	for offset := 0; ; {
		page := call(fmt.Sprintf("/api/files?section=Music&sort=artist&limit=2000&offset=%d", offset), nil, "")
		files := asList(page.get("files"))
		for _, f := range files {
			songs = append(songs, &song{obj: asObj(f)})
		}
		offset += len(files)
		if len(files) == 0 || offset >= int(num(page.get("total"))) {
			break
		}
	}
	favSongs, favAlbums, favArtists := setOf(favs.songs), setOf(favs.albums), setOf(favs.artists)
	badSongs, badAlbums, badArtists := setOf(bad.songs), setOf(bad.albums), setOf(bad.artists)
	for _, f := range songs {
		id := str(f.get("id"))
		f.name, f.collection = str(f.get("name")), str(f.get("collection"))
		f.sid = id
		f.ref = id + ":" + str(f.get("kind"))
		if id == "" {
			f.sid, f.ref = f.name, "path:"+f.name
		}
		f.genres = genres[f.collection]
		f.fav = favSongs[f.ref]
		f.favAny = f.fav || favAlbums[f.collection] || favArtists[f.artist()]
		f.bad = badSongs[f.ref]
		f.badAny = f.bad || badAlbums[f.collection] || badArtists[f.artist()]
	}
	for _, c := range albums {
		c.fav = favAlbums[c.key()]
		c.bad = badAlbums[c.key()] || badArtists[str(c.get("artist"))]
	}
	return albums, songs, favs, bad
}

func years(spec string) (int, int) {
	lo, hi, _ := strings.Cut(spec, "-")
	atoi := func(s string, def int) int {
		if s == "" {
			return def
		}
		var n int
		if _, err := fmt.Sscan(s, &n); err != nil {
			die("tg: not a year range: %q (1990-1999, or 1994)", spec)
		}
		return n
	}
	l := atoi(lo, 0)
	if hi == "" {
		hi = lo
	}
	return l, atoi(hi, 9999)
}

// year4: the year's first four characters, if they are digits.
func year4(year any) (int, bool) {
	s := pyStr(year)
	if !truthy(year) || len(s) < 4 {
		return 0, false
	}
	n := 0
	for _, r := range s[:4] {
		if r < '0' || r > '9' {
			return 0, false
		}
		n = n*10 + int(r-'0')
	}
	return n, true
}

func inYears(year any, spec string) bool {
	if spec == "" {
		return true
	}
	lo, hi := years(spec)
	y, ok := year4(year)
	return ok && lo <= y && y <= hi
}

func anyIn(needles []string, hay ...string) bool {
	var parts []string
	for _, h := range hay {
		if h != "" {
			parts = append(parts, h)
		}
	}
	h := fold(strings.Join(parts, " | "))
	for _, n := range needles {
		if strings.Contains(h, fold(n)) {
			return true
		}
	}
	return false
}

func mmss(sec any) string {
	s := int(num(sec))
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

func day(iso string) string {
	if len(iso) > 10 {
		return iso[:10]
	}
	return iso
}

func daysAgo(iso string) (int, bool) {
	if iso == "" {
		return 0, false
	}
	t, err := time.Parse(time.RFC3339Nano, iso)
	if err != nil {
		return 0, false
	}
	d := time.Since(t)
	days := int(d / (24 * time.Hour))
	if d < 0 && d%(24*time.Hour) != 0 {
		days-- // (Python's timedelta.days rounds down)
	}
	return days, true
}

func cell(v any) string {
	if v == nil {
		return ""
	}
	return pyStr(v)
}

func table(header []string, rows [][]any, limit int) {
	p(strings.Join(header, "\t"))
	shown := rows
	if limit >= 0 && len(rows) > limit {
		shown = rows[:limit]
	}
	for _, r := range shown {
		cells := make([]string, len(r))
		for i, v := range r {
			cells[i] = cell(v)
		}
		p(strings.Join(cells, "\t"))
	}
	if len(shown) < len(rows) {
		pf("… %d more (narrow the filters, or --limit)\n", len(rows)-len(shown))
	}
}

// ---------------------------------------------------------------- commands

func cmdStats(a args) {
	albums, songs, favs, bad := load()
	artists := map[string]bool{}
	for _, c := range albums {
		artists[pyStr(c.get("artist"))] = true
	}
	hours, plays, played := 0.0, 0, []*song{}
	for _, f := range songs {
		hours += f.duration()
		plays += f.plays()
		if f.plays() > 0 {
			played = append(played, f)
		}
	}
	pf("%d songs · %d albums/singles folders · %d artists · %.0f h\n", len(songs), len(albums), len(artists), hours/3600)
	pf("played: %d songs, %d plays in all\n", len(played), plays)
	pf("favorites: %d artists · %d albums · %d songs\n", len(favs.artists), len(favs.albums), len(favs.songs))
	left := 0
	for _, f := range songs {
		if f.badAny {
			left++
		}
	}
	pf("disliked: %d artists · %d albums · %d songs (%d songs left out of `songs`; see `dislikes`)\n",
		len(bad.artists), len(bad.albums), len(bad.songs), left)
	looked := 0
	for _, c := range albums {
		if len(c.genres()) > 0 {
			looked++
		}
	}
	pf("genres known for %d of %d folders\n", looked, len(albums))
	g, byArtist, decades := newCounter(), newCounter(), newCounter()
	for _, f := range songs {
		for _, x := range f.genres {
			g.add(x)
		}
		byArtist.add(pyStr(or(f.get("artist"), "?")))
		if y, ok := year4(f.get("year")); ok {
			decades.add(fmt.Sprintf("%d0s", y/10))
		}
	}
	join := func(c *counter, keys []string) string {
		parts := make([]string, len(keys))
		for i, k := range keys {
			parts[i] = fmt.Sprintf("%s %d", k, c.n[k])
		}
		return strings.Join(parts, ", ")
	}
	top := join(g, g.mostCommon(40))
	if top == "" {
		top = "none yet"
	}
	p("\ntop genres (songs):", top)
	p("\nbiggest artists (songs):", join(byArtist, byArtist.mostCommon(30)))
	dk := append([]string(nil), decades.order...)
	sort.Strings(dk)
	p("\ndecades (songs):", join(decades, dk))
	if len(played) > 0 {
		p("\nmost played:")
		sort.SliceStable(played, func(i, j int) bool { return played[i].plays() > played[j].plays() })
		for _, f := range played[:min(15, len(played))] {
			pf("  %d×  %s — %s\n", f.plays(), pyStr(f.get("artist")), pyStr(f.get("title")))
		}
	}
	if len(favs.artists) > 0 {
		p("\nfavorite artists:", strings.Join(favs.artists, ", "))
	}
	if pls := asList(call("/api/playlists", nil, "").get("playlists")); len(pls) > 0 {
		var parts []string
		for _, pl := range pls {
			o := asObj(pl)
			parts = append(parts, fmt.Sprintf("%s (%s)", pyStr(o.get("title")), pyStr(o.get("count"))))
		}
		p("\nplaylists:", strings.Join(parts, ", "))
	}
}

func favMark(fav, bad bool) string {
	if fav {
		return "♥"
	}
	if bad {
		return "✗"
	}
	return ""
}

func cmdAlbums(a args) {
	albums, _, _, _ := load()
	var rows []*album
	for _, c := range albums {
		if (a.list("genre") == nil || anyIn(a.list("genre"), c.genres()...)) &&
			(a.list("artist") == nil || anyIn(a.list("artist"), str(c.get("artist")))) &&
			inYears(c.get("year"), a.s("years")) && (!a.b("fav") || c.fav) && (!a.b("disliked") || c.bad) {
			rows = append(rows, c)
		}
	}
	sort.SliceStable(rows, func(i, j int) bool {
		ai, aj := fold(str(rows[i].get("artist"))), fold(str(rows[j].get("artist")))
		if ai != aj {
			return ai < aj
		}
		return pyStr(or(rows[i].get("year"), "")) < pyStr(or(rows[j].get("year"), ""))
	})
	var out [][]any
	for _, c := range rows {
		title := c.get("title")
		if str(c.get("kind")) == "singles" {
			title = "Singles"
		}
		out = append(out, []any{c.get("artist"), title, c.get("year"), c.get("count"),
			strings.Join(c.genres(), ", "), favMark(c.fav, c.bad), c.key()})
	}
	table([]string{"artist", "album", "year", "tracks", "genres", "fav", "key"}, out, a.i("limit"))
}

func pickSongs(a args, songs []*song) []*song {
	var picked []*song
	for _, f := range songs {
		if a.b("disliked") && !f.badAny || !(a.b("disliked") || a.b("with_disliked")) && f.badAny {
			continue
		}
		if a.list("genre") != nil && !anyIn(a.list("genre"), f.genres...) {
			continue
		}
		if a.list("not_genre") != nil && anyIn(a.list("not_genre"), f.genres...) {
			continue
		}
		if a.list("artist") != nil && !anyIn(a.list("artist"), f.artist()) {
			continue
		}
		if a.list("not_artist") != nil && anyIn(a.list("not_artist"), f.artist()) {
			continue
		}
		parts := strings.Split(f.collection, "/")
		if a.list("album") != nil && !anyIn(a.list("album"), f.album(), parts[len(parts)-1]) {
			continue
		}
		if q := a.s("q"); q != "" {
			var hay []string
			for _, h := range []string{f.title(), f.artist(), f.album()} {
				if h != "" {
					hay = append(hay, h)
				}
			}
			text, all := fold(strings.Join(hay, " ")), true
			for _, w := range strings.Fields(q) {
				all = all && strings.Contains(text, fold(w))
			}
			if !all {
				continue
			}
		}
		if !inYears(f.get("year"), a.s("years")) || a.b("fav") && !f.fav || a.b("fav_any") && !f.favAny {
			continue
		}
		if a.i("min_plays") > 0 && f.plays() < a.i("min_plays") || a.b("unplayed") && f.plays() > 0 {
			continue
		}
		if a.has("not_since") {
			if d, ok := daysAgo(str(f.get("last_played"))); ok && d < a.i("not_since") {
				continue
			}
		}
		if a.f("min_minutes") != 0 && f.duration() < a.f("min_minutes")*60 {
			continue
		}
		if a.f("max_minutes") != 0 && f.duration() > a.f("max_minutes")*60 {
			continue
		}
		picked = append(picked, f)
	}
	by := func(less func(x, y *song) bool) {
		sort.SliceStable(picked, func(i, j int) bool { return less(picked[i], picked[j]) })
	}
	switch a.s("sort") {
	case "plays":
		by(func(x, y *song) bool { return x.plays() > y.plays() })
	case "played":
		by(func(x, y *song) bool { return str(x.get("last_played")) > str(y.get("last_played")) })
	case "title":
		by(func(x, y *song) bool { return fold(x.title()) < fold(y.title()) })
	case "year":
		key := func(s *song) string { return pyStr(or(s.get("year"), "9999")) }
		by(func(x, y *song) bool {
			if key(x) != key(y) {
				return key(x) < key(y)
			}
			return fold(x.artist()) < fold(y.artist())
		})
	case "random":
		r := rand.New(rand.NewSource(time.Now().UnixNano()))
		if a.has("seed") {
			r = rand.New(rand.NewSource(int64(a.i("seed"))))
		}
		r.Shuffle(len(picked), func(i, j int) { picked[i], picked[j] = picked[j], picked[i] })
	}
	return picked // default: artist, album, track order (as loaded)
}

func mark(f *song) string {
	switch {
	case f.bad:
		return "✗"
	case f.badAny:
		return "x"
	case f.fav:
		return "♥"
	case f.favAny:
		return "·"
	}
	return ""
}

func cmdSongs(a args) {
	_, songs, _, _ := load()
	rows := pickSongs(a, songs)
	var out [][]any
	total := 0.0
	for _, f := range rows {
		alb := f.get("album")
		if !truthy(alb) {
			alb = ""
			if strings.HasSuffix(f.collection, "/Singles") {
				alb = "Singles"
			}
		}
		out = append(out, []any{f.sid, f.get("artist"), alb, f.get("year"), f.get("title"), mmss(f.get("duration")),
			or(f.get("plays"), ""), day(str(f.get("last_played"))), strings.Join(f.genres, ", "), mark(f)})
		total += f.duration()
	}
	table([]string{"id", "artist", "album", "year", "title", "length", "plays", "last played", "genres", "fav"}, out, a.i("limit"))
	if len(rows) > 0 {
		pf("(%d songs, %.0f min)\n", len(rows), total/60)
	}
}

// resolve: song ids (first column of `songs`, or library paths) → library names, in order, once each.
func resolve(ids []string) []string {
	if len(ids) == 0 || (len(ids) == 1 && ids[0] == "-") {
		ids = nil
		sc := bufio.NewScanner(stdin)
		sc.Buffer(make([]byte, 1<<16), 1<<22)
		for sc.Scan() {
			line := sc.Text()
			if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "id\t") || strings.HasPrefix(line, "…") || strings.HasPrefix(line, "(") {
				continue
			}
			first, _, _ := strings.Cut(line, "\t")
			ids = append(ids, strings.TrimSpace(first))
		}
	}
	_, songs, _, _ := load()
	by := map[string]map[string]bool{}
	for _, f := range songs {
		if by[f.sid] == nil {
			by[f.sid] = map[string]bool{}
		}
		by[f.sid][f.name] = true
		by[f.name] = map[string]bool{f.name: true}
	}
	var names, missing, unclear []string
	seen := map[string]bool{}
	for _, i := range ids {
		n := by[i]
		switch {
		case len(n) == 0:
			missing = append(missing, i)
		case len(n) > 1: // one YouTube id, two files (audio and video): say which
			var both []string
			for k := range n {
				both = append(both, k)
			}
			sort.Strings(both)
			unclear = append(unclear, fmt.Sprintf("%s (%s)", i, strings.Join(both, " / ")))
		default:
			for name := range n {
				if !seen[name] {
					seen[name] = true
					names = append(names, name)
				}
			}
		}
	}
	if len(unclear) > 0 {
		die("tg: more than one file has the id %s: give the library path instead", strings.Join(unclear, "; "))
	}
	if len(missing) > 0 {
		more := ""
		if len(missing) > 20 {
			missing, more = missing[:20], " …"
		}
		die("tg: not in the library: %s%s", strings.Join(missing, ", "), more)
	}
	if len(names) == 0 {
		die("tg: no songs given")
	}
	return names
}

func sayPlaylist(pl *obj) {
	pf("%s · %s songs · %.0f min\n", pyStr(pl.get("title")), pyStr(pl.get("count")), num(pl.get("duration"))/60)
	pf("id %s · %s/p/%s\n", pyStr(pl.get("id")), public, pyStr(pl.get("id")))
}

func cmdPlaylists(a args) {
	var rows [][]any
	for _, x := range asList(call("/api/playlists", nil, "").get("playlists")) {
		o := asObj(x)
		rows = append(rows, []any{o.get("id"), o.get("title"), o.get("count"), pyRound(num(o.get("duration")) / 60), o.get("description")})
	}
	table([]string{"id", "title", "songs", "minutes", "description"}, rows, -1)
}

func idOrName(f *obj) string { return pyStr(or(f.get("id"), f.get("name"))) }

func cmdShow(a args) {
	pl := asObj(call("/api/playlists/"+url.PathEscape(a.s("id")), nil, "").get("playlist"))
	sayPlaylist(pl)
	if truthy(pl.get("description")) {
		p(pyStr(pl.get("description")))
	}
	notes := asObj(pl.get("song_notes"))
	for n, x := range asList(pl.get("files")) {
		f := asObj(x)
		line := fmt.Sprintf("%d\t%s\t%s\t%s\t%s", n+1, idOrName(f), pyStr(f.get("artist")), pyStr(f.get("title")), mmss(f.get("duration")))
		if notes.has(str(f.get("name"))) {
			line += "\tnote"
		}
		p(line)
	}
	if a.b("notes") {
		if truthy(pl.get("notes")) {
			pf("\n--- notes\n%s\n", pyStr(pl.get("notes")))
		}
		for _, x := range asList(pl.get("files")) {
			f := asObj(x)
			if notes.has(str(f.get("name"))) {
				pf("\n--- %s · %s — %s\n%s\n", idOrName(f), pyStr(f.get("artist")), pyStr(f.get("title")), pyStr(notes.get(str(f.get("name")))))
			}
		}
	}
}

func cmdCreate(a args) {
	pl := call("/api/playlists", map[string]any{"title": a.s("title"), "description": a.s("description"), "items": resolve(a.list("ids"))}, "")
	sayPlaylist(asObj(pl.get("playlist")))
}

func cmdAdd(a args) {
	path := "/api/playlists/" + url.PathEscape(a.s("id"))
	cur := strs(asObj(call(path, nil, "").get("playlist")).get("items"))
	have := setOf(cur)
	items := append([]string{}, cur...)
	for _, n := range resolve(a.list("ids")) {
		if !have[n] {
			items = append(items, n)
		}
	}
	sayPlaylist(asObj(call(path, map[string]any{"items": items}, "PATCH").get("playlist")))
}

func cmdReplace(a args) {
	path := "/api/playlists/" + url.PathEscape(a.s("id"))
	sayPlaylist(asObj(call(path, map[string]any{"items": resolve(a.list("ids"))}, "PATCH").get("playlist")))
}

func cmdRename(a args) {
	patch := map[string]any{"title": a.s("title")}
	if a.has("description") {
		patch["description"] = a.s("description")
	}
	sayPlaylist(asObj(call("/api/playlists/"+url.PathEscape(a.s("id")), patch, "PATCH").get("playlist")))
}

func readText(src string) string {
	if src == "-" {
		b, _ := io.ReadAll(stdin)
		return string(b)
	}
	b, err := os.ReadFile(src)
	if err != nil {
		die("tg: %v", err)
	}
	return string(b)
}

// cmdNotes: notes about the playlist (a Notes drop-down on its page, and a
// Notes tab while its songs play) and per song (in that tab while the song plays).
func cmdNotes(a args) {
	patch := map[string]any{}
	if a.b("clear") {
		patch["notes"] = ""
	} else if a.s("file") != "" {
		patch["notes"] = readText(a.s("file"))
	}
	if a.s("songs") != "" {
		// one JSON object {song id: note}, or blocks: a line "## <song id>", then the note
		text := readText(a.s("songs"))
		var ids, notes []string
		if strings.HasPrefix(strings.TrimLeft(text, " \t\r\n"), "{") {
			v, err := decode([]byte(text))
			if err != nil {
				die("tg: --songs: %v", err)
			}
			o := asObj(v)
			for _, k := range o.Keys() {
				ids, notes = append(ids, k), append(notes, pyStr(o.get(k)))
			}
		} else {
			cur := -1
			for _, line := range strings.Split(strings.TrimRight(strings.ReplaceAll(text, "\r\n", "\n"), "\n"), "\n") {
				if rest, ok := strings.CutPrefix(line, "## "); ok {
					f := strings.Fields(rest)
					if len(f) == 0 {
						die("tg: --songs: a \"## \" line without a song id")
					}
					if cur = indexOf(ids, f[0]); cur >= 0 {
						notes[cur] = ""
					} else {
						ids, notes, cur = append(ids, f[0]), append(notes, ""), len(ids)
					}
				} else if cur >= 0 {
					notes[cur] += line + "\n"
				}
			}
		}
		names := resolve(ids)
		songNotes := map[string]any{}
		for i := 0; i < len(names) && i < len(notes); i++ {
			songNotes[names[i]] = strings.TrimSpace(notes[i])
		}
		patch["song_notes"] = songNotes
	}
	if len(patch) == 0 {
		die("tg: give notes (-f FILE, - for stdin), --songs FILE, or --clear")
	}
	pl := asObj(call("/api/playlists/"+url.PathEscape(a.s("id")), patch, "PATCH").get("playlist"))
	sayPlaylist(pl)
	pf("notes: %d characters · song notes: %d\n", len([]rune(str(pl.get("notes")))), asObj(pl.get("song_notes")).size())
}

func indexOf(l []string, s string) int {
	for i, x := range l {
		if x == s {
			return i
		}
	}
	return -1
}

func cmdDislikes(a args) {
	albums, songs, _, bad := load()
	artists := strings.Join(bad.artists, ", ")
	if artists == "" {
		artists = "none"
	}
	p("disliked artists:", artists)
	keys := map[string]*album{}
	for _, c := range albums {
		keys[c.key()] = c
	}
	p("\ndisliked albums:")
	var rows [][]any
	for _, k := range bad.albums {
		if c, ok := keys[k]; ok {
			rows = append(rows, []any{k, c.get("artist"), c.get("title"), c.get("year"), c.get("count")})
		}
	}
	table([]string{"key", "artist", "album", "year", "tracks"}, rows, -1)
	byRef := map[string]*song{}
	for _, f := range songs {
		byRef[f.ref] = f
	}
	p("\ndisliked songs:")
	rows = nil
	var gone []string
	for _, r := range bad.songs {
		if f, ok := byRef[r]; ok {
			rows = append(rows, []any{f.sid, f.get("artist"), f.get("album"), f.get("title"), mmss(f.get("duration")), or(f.get("plays"), "")})
		} else {
			gone = append(gone, r)
		}
	}
	table([]string{"id", "artist", "album", "title", "length", "plays"}, rows, -1)
	if len(gone) > 0 {
		pf("\n(%d disliked songs are no longer in the library: %s)\n", len(gone), strings.Join(gone[:min(20, len(gone))], ", "))
	}
}

func cmdMark(name string) func(a args) {
	return func(a args) {
		ids := a.list("ids")
		if a.s("kind") == "song" {
			ids = resolve(ids)
		}
		for _, i := range ids {
			call("/api/dislikes", map[string]any{"kind": a.s("kind"), "id": i, "on": name == "dislike"}, "")
		}
		what, s := "no longer disliked", "s"
		if name == "dislike" {
			what = "disliked"
		}
		if len(ids) == 1 {
			s = ""
		}
		pf("%s: %d %s%s\n", what, len(ids), a.s("kind"), s)
	}
}

// cmdDelete deletes files for good. Without --yes it only lists them.
func cmdDelete(a args) {
	albums, songs, _, _ := load()
	keys := map[string]*album{}
	for _, c := range albums {
		keys[c.key()] = c
	}
	folders := append([]string{}, a.list("album")...)
	for _, name := range a.list("artist") {
		var found []string
		for _, c := range albums {
			if fold(str(c.get("artist"))) == fold(name) {
				found = append(found, c.key())
			}
		}
		if len(found) == 0 {
			die("tg: no albums by %s", reprString(name))
		}
		folders = append(folders, found...)
	}
	var missing []string
	for _, k := range folders {
		if keys[k] == nil {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		die("tg: not an album key: %s (see `albums` or `dislikes`)", strings.Join(missing, ", "))
	}
	var names []string
	if len(a.list("ids")) > 0 {
		for _, n := range resolve(a.list("ids")) {
			inside := false
			for _, k := range folders {
				inside = inside || strings.HasPrefix(n, k+"/")
			}
			if !inside {
				names = append(names, n)
			}
		}
	}
	if len(names) == 0 && len(folders) == 0 {
		die("tg: nothing to delete")
	}
	by := map[string]*song{}
	for _, f := range songs {
		by[f.name] = f
	}
	count := len(names)
	for _, k := range folders {
		c := keys[k]
		pf("album\t%s\t%s\t%s tracks\t%s\n", pyStr(c.get("artist")), pyStr(c.get("title")), pyStr(c.get("count")), k)
		count += int(num(c.get("count")))
	}
	for _, n := range names {
		pf("song\t%s\t%s\t%s\n", pyStr(by[n].get("artist")), pyStr(by[n].get("title")), n)
	}
	if !a.b("yes") {
		pf("(%d files would be deleted for good; run again with --yes once the user has agreed)\n", count)
		return
	}
	for _, k := range folders {
		call("/api/collections/delete", map[string]any{"key": k}, "")
	}
	for _, n := range names {
		call("/api/files/delete", map[string]any{"name": n}, "")
	}
	pf("deleted %d files\n", count)
}
