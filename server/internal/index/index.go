// Package index: the indexer. One goroutine keeps the SQLite library index (see
// db) in step with the files and .meta, and builds each row and collection. A
// port of tubegrab/index.py: both servers build the same rows, so they can
// share the index file.
package index

import (
	"context"
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"tubegrab/internal/config"
	"tubegrab/internal/db"
	"tubegrab/internal/events"
	"tubegrab/internal/files"
	"tubegrab/internal/meta"
	"tubegrab/internal/naming"
	"tubegrab/internal/transcripts"
)

// Change is what a kick asks the indexer to look at.
type Change struct {
	Walk  bool     // look for changed folders
	Vids  []string // metadata of these ids changed
	Names []string // these rows need rebuilding
	Dirs  []string // every row in these folders needs rebuilding
}

type Indexer struct {
	P   *config.Paths
	DB  *sql.DB
	Bus *events.Bus

	mu                sync.Mutex
	walk, verify      bool
	vids, names, dirs map[string]bool
	asked             int64
	covered           int64
	urgent            bool
	wake              chan struct{}
	done              *sync.Cond
	known             map[string]int64 // folder → mtime_ns, mirrors the dirs table
	ready             chan struct{}
	readyOnce         sync.Once
	jsonCache         map[string]cachedJSON
}

type cachedJSON struct {
	ns   int64
	data map[string]map[string]any
}

func New(p *config.Paths, d *sql.DB, bus *events.Bus) *Indexer {
	x := &Indexer{P: p, DB: d, Bus: bus, walk: true, verify: true, vids: map[string]bool{}, names: map[string]bool{},
		dirs: map[string]bool{}, wake: make(chan struct{}, 1), known: map[string]int64{}, ready: make(chan struct{}),
		jsonCache: map[string]cachedJSON{}}
	x.done = sync.NewCond(&x.mu)
	return x
}

// Ready: the first full pass is done.
func (x *Indexer) Ready() bool {
	select {
	case <-x.ready:
		return true
	default:
		return false
	}
}

// ReadyChan closes when the first full pass is done.
func (x *Indexer) ReadyChan() <-chan struct{} { return x.ready }

// Kick asks for a pass covering these changes; it returns the kick's number.
func (x *Indexer) Kick(c Change) int64 {
	x.mu.Lock()
	x.walk = x.walk || c.Walk
	add(x.vids, c.Vids)
	add(x.names, c.Names)
	for _, d := range c.Dirs {
		x.dirs[d] = true
	}
	x.asked++
	n := x.asked
	x.mu.Unlock()
	select {
	case x.wake <- struct{}{}:
	default:
	}
	return n
}

func add(set map[string]bool, xs []string) {
	for _, v := range xs {
		if v != "" {
			set[v] = true
		}
	}
}

// Flush applies pending changes now and waits for them (after an edit, so the
// answer the client gets next already shows it).
func (x *Indexer) Flush(timeout time.Duration) {
	x.mu.Lock()
	x.urgent = true // (before the kick, so the indexer doesn't pause first)
	x.mu.Unlock()
	n := x.Kick(Change{Walk: true})
	deadline := time.Now().Add(timeout)
	timer := time.AfterFunc(timeout, func() { x.mu.Lock(); x.done.Broadcast(); x.mu.Unlock() })
	defer timer.Stop()
	x.mu.Lock()
	for x.covered < n && time.Now().Before(deadline) {
		x.done.Wait()
	}
	x.mu.Unlock()
}

// Run keeps the index current until ctx ends.
func (x *Indexer) Run(ctx context.Context) {
	rows, err := x.DB.Query("SELECT path, mtime FROM dirs")
	if err == nil {
		for rows.Next() {
			var p string
			var m int64
			rows.Scan(&p, &m)
			x.known[p] = m
		}
		rows.Close()
	}
	lastVerify := time.Now()
	for {
		x.mu.Lock()
		covers := x.asked
		x.mu.Unlock()
		if err := x.Sync(); err != nil {
			log.Printf("index sync failed: %v", err)
		}
		x.readyOnce.Do(func() { close(x.ready) })
		x.mu.Lock()
		x.covered = covers
		x.done.Broadcast()
		x.mu.Unlock()
		select { // no news: look for outside changes (SMB, File Station) once a minute
		case <-x.wake:
		case <-time.After(time.Minute):
			x.mu.Lock()
			x.walk = true
			if time.Since(lastVerify) > time.Hour {
				x.verify, lastVerify = true, time.Now()
			}
			x.mu.Unlock()
		case <-ctx.Done():
			return
		}
		for i := 0; i < 6; i++ { // let bursts of changes (a download landing) settle into one pass…
			x.mu.Lock()
			urgent := x.urgent
			x.mu.Unlock()
			if urgent { // …unless an edit is waiting for it
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		x.mu.Lock()
		x.urgent = false
		x.mu.Unlock()
	}
}

var tempStem = regexp.MustCompile(`\.(f\d+|temp)$`) // yt-dlp's pre-merge streams and merge temp files

type row struct {
	Name, Dir, Section, Kind, Title, SortTitle, Search string
	Size                                               int64
	Mtime                                              float64
	Duration                                           *float64
	Height                                             *int64
	Vid                                                *string
	Ref                                                string
	Artist, Album, Uploader, UploadDate, Year, URL     *string
	Idx                                                *int64
	Art                                                *string
	TV                                                 string
	Chapters                                           *string
	Subs                                               int64
	Lyrics                                             *string
	Fstamp, Mstamp                                     string
}

// old: what a rebuilt row keeps from before (its probe results).
type old struct {
	fstamp   string
	duration *float64
	height   *int64
}

// Sync does one pass: changed folders, changed metadata, then collections and captions.
func (x *Indexer) Sync() error {
	x.mu.Lock()
	walk, verify := x.walk, x.verify
	vids, names, forceDirs := x.vids, x.names, x.dirs
	x.walk, x.verify = false, false
	x.vids, x.names, x.dirs = map[string]bool{}, map[string]bool{}, map[string]bool{}
	x.mu.Unlock()

	changed := map[string]bool{}
	for d := range forceDirs {
		changed[d] = true
	}
	gone := map[string]bool{}
	var newKnown map[string]int64
	if walk {
		newKnown = map[string]int64{}
		stack := []string{x.P.Downloads}
		for len(stack) > 0 {
			d := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			st, err := os.Stat(d)
			if err != nil {
				continue
			}
			entries, err := os.ReadDir(d)
			if err != nil {
				continue
			}
			for _, e := range entries {
				if !strings.HasPrefix(e.Name(), ".") && e.IsDir() { // (DirEntry.IsDir doesn't follow symlinks)
					stack = append(stack, filepath.Join(d, e.Name()))
				}
			}
			rel := meta.Rel(x.P, d)
			if rel == "." {
				rel = ""
			}
			ns, _ := files.Times(st)
			newKnown[rel] = ns
			if m, ok := x.known[rel]; !ok || m != ns {
				changed[rel] = true
			}
		}
		for d := range x.known {
			if _, ok := newKnown[d]; !ok {
				gone[d] = true
			}
		}
	}

	folders := x.cachedJSON(x.P.Folders)
	byPath := map[string]string{}
	var idx map[string]string
	meta.ReadJSON(x.P.Index, &idx)
	for k, v := range idx {
		id, _, _ := strings.Cut(k, ":")
		byPath[v] = id
	}
	covers := map[string][2]string{}
	var upserts []*row
	deletes := map[string]bool{}
	touched := map[string]bool{}
	for d := range gone {
		touched[d] = true
		for _, n := range x.names_in(d) {
			deletes[n] = true
		}
	}
	for d := range changed {
		if gone[d] {
			continue
		}
		full := x.P.Downloads
		if d != "" {
			full = filepath.Join(x.P.Downloads, filepath.FromSlash(d))
		}
		have := x.rowsIn(d)
		present := map[string]bool{}
		entries, _ := os.ReadDir(full)
		for _, e := range entries {
			n := e.Name()
			ext := filepath.Ext(n)
			stem := strings.TrimSuffix(n, ext)
			if strings.HasPrefix(n, ".") || !config.IsMedia(n) || tempStem.MatchString(stem) {
				continue
			}
			path := filepath.Join(full, n)
			st, err := os.Stat(path) // (follows a symlink, as DirEntry.is_file does)
			if err != nil || !st.Mode().IsRegular() {
				continue
			}
			rel := n
			if d != "" {
				rel = d + "/" + n
			}
			present[rel] = true
			o, had := have[rel]
			if !had || forceDirs[d] || names[rel] || o.fstamp != fstamp(st) {
				var op *old
				if had {
					op = &o
				}
				upserts = append(upserts, x.buildRow(path, rel, st, byPath, folders, covers, op))
			}
		}
		for rel := range have {
			if !present[rel] {
				deletes[rel] = true
			}
		}
		touched[d] = true
	}

	// metadata changes (and periodic verification) for rows not rebuilt above
	done := map[string]bool{}
	for _, u := range upserts {
		done[u.Name] = true
	}
	for n := range deletes {
		done[n] = true
	}
	redo := map[string]bool{}
	for n := range names {
		if !done[n] {
			redo[n] = true
		}
	}
	if len(vids) > 0 {
		vl := keys(vids)
		for i := 0; i < len(vl); i += 500 {
			chunk := vl[i:min(i+500, len(vl))]
			for _, n := range x.query("SELECT name FROM files WHERE vid IN ("+db.Marks(len(chunk))+")", anys(chunk)...) {
				redo[n] = true
			}
		}
	}
	if verify {
		listing := map[string]bool{}
		if es, err := os.ReadDir(x.P.Meta); err == nil {
			for _, e := range es {
				listing[e.Name()] = true
			}
		}
		rows, err := x.DB.Query("SELECT name, vid, mstamp FROM files")
		if err == nil {
			for rows.Next() {
				var name, mstamp string
				var vid sql.NullString
				rows.Scan(&name, &vid, &mstamp)
				if done[name] || !vid.Valid || vid.String == "" {
					continue
				}
				if x.metaStamp(vid.String, listing) != mstamp {
					redo[name] = true
				}
			}
			rows.Close()
		}
	}
	for rel := range redo {
		if done[rel] {
			continue
		}
		full := filepath.Join(x.P.Downloads, filepath.FromSlash(rel))
		st, err := os.Stat(full)
		if err != nil {
			deletes[rel] = true
			continue
		}
		var op *old
		if o, ok := x.rowsByName(rel); ok {
			op = &o
		}
		upserts = append(upserts, x.buildRow(full, rel, st, byPath, folders, covers, op))
	}

	for _, u := range upserts {
		touched[u.Dir] = true
	}
	for n := range deletes {
		dir, _, _ := cutLast(n)
		touched[dir] = true
	}
	dirsMoved := newKnown != nil && !sameKnown(newKnown, x.known)
	if len(upserts) == 0 && len(deletes) == 0 && !dirsMoved && len(forceDirs) == 0 {
		return nil
	}
	collChanged := false
	tx, err := x.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if len(deletes) > 0 {
		dl := keys(deletes)
		for i := 0; i < len(dl); i += 500 {
			chunk := anys(dl[i:min(i+500, len(dl))])
			q := db.Marks(len(chunk))
			if _, err := tx.Exec("DELETE FROM files WHERE name IN ("+q+")", chunk...); err != nil {
				return err
			}
			rows, err := tx.Query("SELECT lo, hi FROM caption_state WHERE name IN ("+q+") AND lo IS NOT NULL", chunk...)
			if err != nil {
				return err
			}
			var ranges [][2]int64
			for rows.Next() {
				var lo, hi int64
				rows.Scan(&lo, &hi)
				ranges = append(ranges, [2]int64{lo, hi})
			}
			rows.Close()
			for _, r := range ranges {
				tx.Exec("DELETE FROM captions WHERE rowid BETWEEN ? AND ?", r[0], r[1])
			}
			tx.Exec("DELETE FROM caption_state WHERE name IN ("+q+")", chunk...)
		}
	}
	if len(upserts) > 0 {
		st, err := tx.Prepare("INSERT OR REPLACE INTO files(name,dir,section,kind,title,sort_title,search,size,mtime,duration," +
			"height,vid,ref,artist,album,uploader,upload_date,year,url,idx,art,tv,chapters,subs,lyrics,fstamp,mstamp) " +
			"VALUES(" + db.Marks(27) + ")")
		if err != nil {
			return err
		}
		for _, u := range upserts {
			if _, err := st.Exec(u.Name, u.Dir, u.Section, u.Kind, u.Title, u.SortTitle, u.Search, u.Size, u.Mtime, u.Duration,
				u.Height, u.Vid, u.Ref, u.Artist, u.Album, u.Uploader, u.UploadDate, u.Year, u.URL, u.Idx, u.Art, u.TV,
				u.Chapters, u.Subs, u.Lyrics, u.Fstamp, u.Mstamp); err != nil {
				st.Close()
				return err
			}
		}
		st.Close()
	}
	for key := range touched {
		if key == "" {
			continue
		}
		data, err := collectionData(tx, x.P, key, folders)
		if err != nil {
			return err
		}
		var oldBlob sql.NullString
		tx.QueryRow("SELECT data FROM collections WHERE key=?", key).Scan(&oldBlob)
		if data == nil {
			if oldBlob.Valid {
				tx.Exec("DELETE FROM collections WHERE key=?", key)
				collChanged = true
			}
			continue
		}
		blob := string(pyJSON(data))
		if !oldBlob.Valid || oldBlob.String != blob {
			if _, err := tx.Exec("INSERT OR REPLACE INTO collections VALUES(?,?,?,?)", key, data.Section, data.Updated.f, blob); err != nil {
				return err
			}
			collChanged = true
		}
	}
	if newKnown != nil {
		for d := range gone {
			tx.Exec("DELETE FROM dirs WHERE path=?", d)
		}
		for d, m := range newKnown {
			if o, ok := x.known[d]; !ok || o != m {
				tx.Exec("INSERT OR REPLACE INTO dirs VALUES(?,?)", d, m)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if newKnown != nil {
		x.known = newKnown
	}
	var videos []*row
	for _, u := range upserts {
		if u.Kind == "video" {
			videos = append(videos, u)
		}
	}
	for i := 0; i < len(videos); i += 40 { // short transactions: progress writes never wait long
		tx, err := x.DB.Begin()
		if err != nil {
			return err
		}
		for _, u := range videos[i:min(i+40, len(videos))] {
			vid := ""
			if u.Subs != 0 && u.Vid != nil {
				vid = *u.Vid
			}
			if err := indexCaptions(tx, x.P, u.Name, vid); err != nil {
				tx.Rollback()
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	if len(upserts) > 0 || len(deletes) > 0 || collChanged {
		x.Bus.LibBump()
	}
	return nil
}

func sameKnown(a, b map[string]int64) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

func cutLast(s string) (string, string, bool) {
	i := strings.LastIndexByte(s, '/')
	if i < 0 {
		return "", s, false
	}
	return s[:i], s[i+1:], true
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func anys(xs []string) []any {
	out := make([]any, len(xs))
	for i, x := range xs {
		out[i] = x
	}
	return out
}

func (x *Indexer) query(q string, args ...any) []string {
	rows, err := x.DB.Query(q, args...)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		rows.Scan(&s)
		out = append(out, s)
	}
	return out
}

func (x *Indexer) names_in(dir string) []string {
	return x.query("SELECT name FROM files WHERE dir=?", dir)
}

func (x *Indexer) rowsIn(dir string) map[string]old {
	out := map[string]old{}
	rows, err := x.DB.Query("SELECT name, fstamp, duration, height FROM files WHERE dir=?", dir)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var o old
		var d sql.NullFloat64
		var h sql.NullInt64
		rows.Scan(&name, &o.fstamp, &d, &h)
		if d.Valid {
			o.duration = &d.Float64
		}
		if h.Valid {
			o.height = &h.Int64
		}
		out[name] = o
	}
	return out
}

func (x *Indexer) rowsByName(name string) (old, bool) {
	var o old
	var d sql.NullFloat64
	var h sql.NullInt64
	if x.DB.QueryRow("SELECT fstamp, duration, height FROM files WHERE name=?", name).Scan(&o.fstamp, &d, &h) != nil {
		return o, false
	}
	if d.Valid {
		o.duration = &d.Float64
	}
	if h.Valid {
		o.height = &h.Int64
	}
	return o, true
}

// cachedJSON: folders.json for the indexer, parsed again only when it changes.
func (x *Indexer) cachedJSON(path string) map[string]map[string]any {
	st, err := os.Stat(path)
	if err != nil {
		return map[string]map[string]any{}
	}
	ns, _ := files.Times(st)
	if c, ok := x.jsonCache[path]; ok && c.ns == ns {
		return c.data
	}
	data := map[string]map[string]any{}
	meta.ReadJSONNumbers(path, &data)
	x.jsonCache[path] = cachedJSON{ns, data}
	return data
}

func fstamp(st os.FileInfo) string {
	ns, _ := files.Times(st)
	return fmt.Sprintf("%d:%d", ns, st.Size())
}

// metaStamp changes when anything a row shows from .meta changes: the metadata
// file, and whether captions / lyrics exist.
func (x *Indexer) metaStamp(vid string, listing map[string]bool) string {
	if vid == "" {
		return ""
	}
	j := ""
	if st, err := os.Stat(filepath.Join(x.P.Meta, vid+".json")); err == nil {
		j = fstamp(st)
	}
	has := func(sfx string) bool {
		if listing != nil {
			return listing[vid+sfx]
		}
		_, err := os.Stat(filepath.Join(x.P.Meta, vid+sfx))
		return err == nil
	}
	var flags strings.Builder
	for _, sfx := range append([]string{".lrc", ".lyrics.txt"}, vttSuffixes()...) {
		if has(sfx) {
			flags.WriteByte('1')
		} else {
			flags.WriteByte('0')
		}
	}
	return j + "|" + flags.String()
}

func vttSuffixes() []string {
	out := make([]string, len(transcripts.Langs))
	for i, l := range transcripts.Langs {
		out[i] = "." + l + ".vtt"
	}
	return out
}

func (x *Indexer) buildRow(full, rel string, st os.FileInfo, byPath map[string]string,
	folders map[string]map[string]any, covers map[string][2]string, o *old) *row {
	dir, fname, _ := cutLast(rel)
	stem := strings.TrimSuffix(fname, filepath.Ext(fname))
	kind := meta.Kind(fname)
	vid := byPath[rel]
	if vid == "" {
		if m := config.IDRe.FindStringSubmatch(stem); m != nil {
			vid = m[1]
		}
	}
	m := meta.MetaFor(x.P, vid)
	fs := fstamp(st)
	var duration *float64
	var height *int64
	if o != nil && o.fstamp == fs && o.duration != nil {
		duration, height = o.duration, o.height // same file: no need to ffprobe again
	} else {
		pr := files.ProbeFile(x.P, full, st)
		duration, height = pr.Duration, pr.Height
		if duration == nil || *duration == 0 { // (Python: probe["duration"] or meta.get("duration"))
			duration = meta.Float(m["duration"])
		}
	}
	section, cArtist := "Other", any(nil)
	if dir != "" {
		c := files.CollectionInfo(dir)
		section = c.Section
		if c.Artist != nil {
			cArtist = *c.Artist
		}
	}
	var art *string
	src := ""
	if section == "Music" && kind == "audio" && dir != "" {
		if _, ok := covers[dir]; !ok {
			p, tok := meta.FolderCoverToken(x.P, dir, folders)
			covers[dir] = [2]string{p, tok}
		}
		if c := covers[dir]; c[0] != "" {
			src = c[0]
			art = &c[1]
		}
	}
	if src == "" && vid != "" {
		src = meta.MetaThumb(x.P, vid)
	}
	basis := rel + "|" + fs
	if src != "" {
		if s2, err := os.Stat(src); err == nil {
			ns, _ := files.Times(s2)
			basis = fmt.Sprintf("%s|%d|%d", src, ns, s2.Size())
		}
	}
	title := meta.Str(meta.Or(m["track"], m["title"], files.DisplayTitle(fname)))
	uploaderRaw := meta.Or(m["uploader"], m["channel"])
	artist := meta.Text(meta.Or(m["artist"], cArtist, cleanChannel(m["uploader"])))
	uploader := meta.Text(cleanChannel(uploaderRaw))
	album := meta.Text(m["album"])
	var idx *int64
	if mi := config.IndexPfxRe.FindStringSubmatch(fname); mi != nil {
		n, _ := strconv.ParseInt(mi[1], 10, 64)
		idx = &n
	}
	var chapters *string
	if ch := files.CleanChapters(m); ch != nil {
		s := string(pyJSONSpaced(ch))
		chapters = &s
	}
	var lyrics *string
	if vid != "" && kind == "audio" {
		if exists(filepath.Join(x.P.Meta, vid+".lrc")) {
			s := "synced"
			lyrics = &s
		} else if exists(filepath.Join(x.P.Meta, vid+".lyrics.txt")) {
			s := "plain"
			lyrics = &s
		}
	}
	_, secs := files.Times(st)
	r := &row{Name: rel, Dir: dir, Section: section, Kind: kind, Title: title, SortTitle: db.Casefold(title),
		Search: db.SearchText(title, deref(artist), deref(album), deref(uploader), dir),
		Size:   st.Size(), Mtime: secs, Duration: duration, Ref: "path:" + rel, Artist: artist, Album: album,
		Uploader: uploader, UploadDate: meta.Text(m["upload_date"]), Year: meta.Text(m["release_year"]),
		URL: meta.Text(m["webpage_url"]), Idx: idx, Art: art, TV: sha10(basis), Chapters: chapters,
		Lyrics: lyrics, Fstamp: fs, Mstamp: x.metaStamp(vid, nil)}
	if kind == "video" {
		r.Height = height
	}
	if vid != "" {
		r.Vid = &vid
		r.Ref = vid + ":" + kind
		if transcripts.SubFile(x.P, vid) != "" {
			r.Subs = 1
		}
	}
	return r
}

// cleanChannel: the channel name without " - Topic" (nil stays nil).
func cleanChannel(v any) any {
	if s, ok := v.(string); ok && s != "" {
		return naming.CleanChannel(s)
	}
	return v
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func sha10(s string) string {
	h := sha1.Sum([]byte(s))
	return hex.EncodeToString(h[:])[:10]
}

// pyJSON: compact JSON with Python's escaping (ensure_ascii=False).
func pyJSON(v any) []byte {
	b, _ := marshal(v)
	return b
}

// pyJSONSpaced: json.dumps' default output (", " and ": ", non-ASCII escaped).
func pyJSONSpaced(v any) []byte {
	b, _ := marshal(v)
	var out strings.Builder
	inStr, esc := false, false
	for _, r := range string(b) {
		switch {
		case inStr:
			if esc {
				esc = false
			} else if r == '\\' {
				esc = true
			} else if r == '"' {
				inStr = false
			}
			if r > 127 {
				if r > 0xFFFF {
					r -= 0x10000
					fmt.Fprintf(&out, `\u%04x\u%04x`, 0xD800+(r>>10), 0xDC00+(r&0x3FF))
				} else {
					fmt.Fprintf(&out, `\u%04x`, r)
				}
				continue
			}
		case r == '"':
			inStr = true
		case r == ',':
			out.WriteString(", ")
			continue
		case r == ':':
			out.WriteString(": ")
			continue
		}
		out.WriteRune(r)
	}
	return []byte(out.String())
}

func marshal(v any) ([]byte, error) {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return []byte(strings.TrimSuffix(b.String(), "\n")), nil
}
