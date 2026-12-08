package api

import (
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"tubegrab/internal/db"
	"tubegrab/internal/favorites"
	"tubegrab/internal/files"
	"tubegrab/internal/meta"
	"tubegrab/internal/notes"
	"tubegrab/internal/playlists"
)

type libCache struct {
	key      int64
	body, gz []byte
	etag     string
}

// library: every collection (album, channel, playlist folder) plus totals; small
// enough to send whole, so grids, artists and sorting work instantly on the device.
func (s *Server) library(w http.ResponseWriter, r *http.Request) {
	key := s.Bus.Lib()
	s.libMu.Lock()
	c := s.libCache
	s.libMu.Unlock()
	if c == nil || c.key != key {
		body, err := s.libraryBody(r)
		if err != nil {
			serverError(w, err)
			return
		}
		h := sha1.Sum(body)
		c = &libCache{key: key, body: body, gz: gzipBytes(body), etag: hex.EncodeToString(h[:])[:20]}
		s.libMu.Lock()
		s.libCache = c
		s.libMu.Unlock()
	}
	cachedJSON(w, r, c.body, c.etag, c.gz)
}

func (s *Server) libraryBody(r *http.Request) ([]byte, error) {
	ctx := r.Context()
	colors := map[string]*string{}
	rows, err := s.DB.QueryContext(ctx, "SELECT tv, color FROM colors WHERE color IS NOT NULL")
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var tv string
		var color string
		if err := rows.Scan(&tv, &color); err != nil {
			rows.Close()
			return nil, err
		}
		colors[tv] = &color
	}
	rows.Close()

	cols := []any{}
	rows, err = s.DB.QueryContext(ctx, "SELECT data FROM collections ORDER BY updated DESC")
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			rows.Close()
			return nil, err
		}
		d := map[string]any{}
		dec := json.NewDecoder(strings.NewReader(data))
		dec.UseNumber()
		if dec.Decode(&d) != nil {
			continue
		}
		if covers, ok := d["covers"].([]any); ok {
			for _, cv := range covers {
				if m, ok := cv.(map[string]any); ok {
					tv, _ := m["tv"].(string)
					m["color"] = colors[tv]
				}
			}
		}
		cols = append(cols, d)
	}
	rows.Close()

	watched := map[string]int64{}
	rows, err = s.DB.QueryContext(ctx, "SELECT f.dir, COUNT(*) FROM files f JOIN progress p ON p.ref=f.ref "+
		"WHERE p.watched=1 AND f.kind='video' AND f.dir!='' GROUP BY f.dir")
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var dir string
		var n int64
		rows.Scan(&dir, &n)
		watched[dir] = n
	}
	rows.Close()

	type stat struct {
		Count    int64   `json:"count"`
		Size     int64   `json:"size"`
		Duration float64 `json:"duration"`
		Audio    int64   `json:"audio"`
	}
	stats := map[string]stat{"music": {}, "videos": {}}
	rows, err = s.DB.QueryContext(ctx, "SELECT section='Music' AS m, COUNT(*), COALESCE(SUM(size),0), "+
		"COALESCE(SUM(duration),0), COALESCE(SUM(kind='audio'),0) FROM files GROUP BY m")
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var m int64
		var st stat
		rows.Scan(&m, &st.Count, &st.Size, &st.Duration, &st.Audio)
		if m != 0 {
			stats["music"] = st
		} else {
			stats["videos"] = st
		}
	}
	rows.Close()
	return jsonBytes(map[string]any{"dir": s.P.Downloads, "ready": s.Ready(), "collections": cols,
		"watched": watched, "stats": stats}), nil
}

var fileOrders = map[string]string{
	"new": "f.mtime DESC", "old": "f.mtime ASC", "title": "f.sort_title", "size": "f.size DESC",
	"long":   "COALESCE(f.duration,0) DESC",
	"artist": "f.artist IS NULL, f.artist COLLATE NOCASE, f.album COLLATE NOCASE, f.idx, f.sort_title",
	"plays":  "COALESCE(" + db.PlaysN + ",0) DESC", "played": "COALESCE(" + db.PlaysLast + ",'') DESC",
}

// files: library files, filtered, sorted and paged in the database.
// dir=<collection> · section=Music|videos · kind=audio|video · q=<words> · fav=1
// sort=new|old|title|artist|plays|played|size|long|auto · offset · limit · only=names
func (s *Server) files(w http.ResponseWriter, r *http.Request) {
	a := r.URL.Query()
	where, args := []string{"1=1"}, []any{}
	if a.Has("dir") {
		where = append(where, "f.dir=?")
		args = append(args, a.Get("dir"))
	}
	switch a.Get("section") {
	case "Music":
		where = append(where, "f.section='Music'")
	case "videos":
		where = append(where, "f.section!='Music'")
	}
	if k := a.Get("kind"); k == "audio" || k == "video" {
		where = append(where, "f.kind=?")
		args = append(args, k)
	}
	if a.Get("fav") != "" { // hearted songs only
		refs := favorites.SongRefs(s.P)
		if len(refs) == 0 {
			where = append(where, "0")
		} else {
			where = append(where, "f.ref IN ("+db.Marks(len(refs))+")")
			for _, ref := range refs {
				args = append(args, ref)
			}
		}
	}
	toks := strings.Fields(db.SearchKey(a.Get("q")))
	if len(toks) > 8 {
		toks = toks[:8]
	}
	for _, tok := range toks {
		where = append(where, `f.search LIKE ? ESCAPE '\'`)
		args = append(args, "%"+likeEscape(tok)+"%")
	}
	sortBy := a.Get("sort")
	if sortBy == "" {
		sortBy = "auto"
	}
	order, ok := fileOrders[sortBy]
	if !ok {
		order = "f.mtime DESC"
		if d := a.Get("dir"); d != "" {
			order = db.OrderSQL(files.CollectionInfo(d).Kind)
		}
	}
	cond := strings.Join(where, " AND ")
	ctx := r.Context()
	if a.Get("only") == "names" {
		rows, err := s.DB.QueryContext(ctx, "SELECT f.name FROM files f WHERE "+cond+" ORDER BY "+order+", f.name LIMIT 20000", args...)
		if err != nil {
			serverError(w, err)
			return
		}
		defer rows.Close()
		names := []string{}
		for rows.Next() {
			var n string
			rows.Scan(&n)
			names = append(names, n)
		}
		cachedJSON(w, r, jsonBytes(map[string]any{"names": names}), "", nil)
		return
	}
	limit, err1 := pyInt(a.Get("limit"), 60)
	offset, err2 := pyInt(a.Get("offset"), 0)
	if err1 != nil || err2 != nil {
		writeError(w, http.StatusBadRequest, "Bad paging.")
		return
	}
	limit, offset = max(1, min(limit, 2000)), max(0, offset)
	var total int64
	if err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM files f WHERE "+cond, args...).Scan(&total); err != nil {
		serverError(w, err)
		return
	}
	list, err := db.Files(ctx, s.DB, "SELECT "+db.OutCols+" FROM files f LEFT JOIN colors k ON k.tv=f.tv WHERE "+cond+
		" ORDER BY "+order+", f.name LIMIT ? OFFSET ?", append(args, limit, offset)...)
	if err != nil {
		serverError(w, err)
		return
	}
	if list == nil {
		list = []*db.File{}
	}
	cachedJSON(w, r, jsonBytes(map[string]any{"total": total, "files": list}), "", nil)
}

// pyInt: int(value or default), as the Python routes parse paging.
func pyInt(v string, def int) (int, error) {
	if v == "" {
		return def, nil
	}
	return strconv.Atoi(strings.ReplaceAll(strings.TrimSpace(v), "_", ""))
}

func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(s)
}

type watchPlaylist struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Position int    `json:"position"`
	Total    int    `json:"total"`
	Notes    string `json:"notes"`
	SongNote string `json:"song_note"`
}

// watch: one file plus what plays around it. The rest of its playlist (?list=)
// or album, which is where playing stops; in other folders (channels,
// singles…) the rest of the folder, then the newest from the same section.
func (s *Server) watch(w http.ResponseWriter, r *http.Request) {
	ctx, name := r.Context(), r.PathValue("name")
	f, err := db.ScanFile(s.DB.QueryRowContext(ctx, "SELECT "+db.OutCols+", f.chapters FROM files f "+
		"LEFT JOIN colors k ON k.tv=f.tv WHERE f.name=?", name), true)
	if err == sql.ErrNoRows {
		writeError(w, http.StatusNotFound, "File not found.")
		return
	} else if err != nil {
		serverError(w, err)
		return
	}
	var coll map[string]any
	if f.Collection != "" {
		var data string
		if s.DB.QueryRowContext(ctx, "SELECT data FROM collections WHERE key=?", f.Collection).Scan(&data) == nil {
			dec := json.NewDecoder(strings.NewReader(data))
			dec.UseNumber()
			dec.Decode(&coll)
		}
	}
	var note any
	if n := notes.For(s.P, name, nil); n != "" {
		note = n
	}
	out := map[string]any{"file": f, "collection": coll, "note": note, "playlist": nil, "prev": nil, "next": []*db.File{}}
	if pid := r.URL.Query().Get("list"); pid != "" {
		if pl := playlists.Get(s.P, pid); pl != nil {
			idx := meta.Index(s.P)
			var names, refs []string
			for _, ref := range pl.Items {
				if n := playlists.Resolve(s.P, ref, idx); n != "" {
					names, refs = append(names, n), append(refs, ref)
				}
			}
			if i := indexOf(names, name); i >= 0 {
				rows, err := db.RowsByNames(ctx, s.DB, names[max(0, i-1):min(i+201, len(names))])
				if err != nil {
					serverError(w, err)
					return
				}
				title := pl.Title
				if title == "" {
					title = "Untitled"
				}
				out["playlist"] = watchPlaylist{pid, title, i, len(names), pl.Notes, pl.SongNotes[refs[i]]}
				out["next"] = present(rows, names[i+1:min(i+201, len(names))])
				if i > 0 {
					out["prev"] = rows[names[i-1]]
				}
				cachedJSON(w, r, jsonBytes(out), "", nil)
				return
			}
		}
	}
	after := []*db.File{}
	kind := ""
	if f.Collection != "" {
		if coll != nil {
			kind, _ = coll["kind"].(string)
		} else {
			kind = files.CollectionInfo(f.Collection).Kind
		}
		rows, err := s.DB.QueryContext(ctx, "SELECT f.name FROM files f WHERE f.dir=? ORDER BY "+db.OrderSQL(kind)+", f.name", f.Collection)
		if err != nil {
			serverError(w, err)
			return
		}
		var members []string
		for rows.Next() {
			var n string
			rows.Scan(&n)
			members = append(members, n)
		}
		rows.Close()
		i := indexOf(members, name)
		ordered := kind == "album" || kind == "playlist"
		following := members[i+1 : min(i+25, len(members))]
		want := append([]string{}, following...)
		if i > 0 && ordered {
			want = append(want, members[i-1])
		}
		got, err := db.RowsByNames(ctx, s.DB, want)
		if err != nil {
			serverError(w, err)
			return
		}
		after = present(got, following)
		if i > 0 && ordered {
			out["prev"] = got[members[i-1]]
		}
	}
	if len(after) < 24 && kind != "album" {
		music := 0
		if f.Section == "Music" {
			music = 1
		}
		rest, err := db.Files(ctx, s.DB, "SELECT "+db.OutCols+" FROM files f LEFT JOIN colors k ON k.tv=f.tv WHERE f.dir!=? AND f.name!=? "+
			"AND (f.section='Music')=? ORDER BY f.mtime DESC LIMIT ?", f.Collection, name, music, 24-len(after))
		if err != nil {
			serverError(w, err)
			return
		}
		after = append(after, rest...)
	}
	out["next"] = after
	cachedJSON(w, r, jsonBytes(out), "", nil)
}

func indexOf(xs []string, s string) int {
	for i, x := range xs {
		if x == s {
			return i
		}
	}
	return -1
}

// present: the rows of these names, in this order, leaving out any not found.
func present(rows map[string]*db.File, names []string) []*db.File {
	out := []*db.File{}
	for _, n := range names {
		if f := rows[n]; f != nil {
			out = append(out, f)
		}
	}
	return out
}

// random: a random item from a collection (dir=), an artist (artist=) or one of your playlists (list=).
func (s *Server) random(w http.ResponseWriter, r *http.Request) {
	a, ctx := r.URL.Query(), r.Context()
	var name *string
	scan := func(q string, arg any) {
		var n string
		if s.DB.QueryRowContext(ctx, q, arg).Scan(&n) == nil {
			name = &n
		}
	}
	switch {
	case a.Get("dir") != "":
		scan("SELECT name FROM files WHERE dir=? ORDER BY RANDOM() LIMIT 1", a.Get("dir"))
	case a.Get("artist") != "":
		scan(`SELECT name FROM files WHERE dir LIKE ? ESCAPE '\' ORDER BY RANDOM() LIMIT 1`, "Music/"+likeEscape(a.Get("artist"))+"/%")
	case a.Get("list") != "":
		if pl := playlists.Get(s.P, a.Get("list")); pl != nil {
			idx := meta.Index(s.P)
			var names []string
			for _, ref := range pl.Items {
				if n := playlists.Resolve(s.P, ref, idx); n != "" {
					names = append(names, n)
				}
			}
			if len(names) > 0 {
				n := names[rand.IntN(len(names))]
				name = &n
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"name": name})
}

// events: server-sent events. Library changes ("lib"), progress made on other
// devices ("progress") and download status ("jobs"). Replaces polling.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "Streaming isn't supported here.")
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	_, last, _ := s.Bus.Since(1<<62 - 1)
	fmt.Fprintf(w, "retry: 3000\n\n")
	fmt.Fprintf(w, "event: lib\ndata: %s\n\n", jsonBytes(map[string]string{"v": s.Bus.LibTag()}))
	fmt.Fprintf(w, "event: jobs\ndata: %s\n\n", s.Jobs())
	fl.Flush()
	ping := time.NewTimer(15 * time.Second)
	defer ping.Stop()
	for {
		pending, seq, changed := s.Bus.Since(last)
		if len(pending) == 0 {
			select {
			case <-changed:
				continue
			case <-ping.C:
				fmt.Fprint(w, ": ping\n\n") // keeps proxies from closing an idle stream
				fl.Flush()
				ping.Reset(15 * time.Second)
				continue
			case <-r.Context().Done():
				return
			}
		}
		last = seq
		for _, e := range pending {
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e.Kind, e.Data)
		}
		fl.Flush()
		ping.Reset(15 * time.Second)
	}
}

var spaces = regexp.MustCompile(`\s+`)

// words: the runs of letters, numbers and "_" (Python's \w+).
func words(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return !(unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_') })
}

type searchHit struct {
	T    float64 `json:"t"`
	Text string  `json:"text"`
}

type searchResult struct {
	Name  string      `json:"name"`
	Count int         `json:"count"`
	Hits  []searchHit `json:"hits"`
	File  *db.File    `json:"file"`
}

// search: find words spoken in your videos (the full-text index of their captions).
func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(spaces.ReplaceAllString(r.URL.Query().Get("q"), " "))
	terms := words(q)
	empty := map[string]any{"results": []searchResult{}}
	if len([]rune(q)) < 3 || len(terms) == 0 {
		writeJSON(w, http.StatusOK, empty)
		return
	}
	match := `"` + strings.Join(terms, " ") + `"`
	if !strings.HasSuffix(q, " ") {
		match += "*"
	}
	ctx := r.Context()
	// one pass over the matches (capped, so a word said everywhere stays quick)
	rows, err := s.DB.QueryContext(ctx, "SELECT name, start, text, i FROM captions WHERE captions MATCH ? LIMIT 20000", match)
	if err != nil {
		writeJSON(w, http.StatusOK, empty)
		return
	}
	type hit struct {
		start float64
		text  string
		i     int64
	}
	per := map[string][]hit{}
	var order []string
	for rows.Next() {
		var name string
		var h hit
		var start sql.NullFloat64
		if rows.Scan(&name, &start, &h.text, &h.i) != nil {
			continue
		}
		h.start = start.Float64
		if _, ok := per[name]; !ok {
			order = append(order, name)
		}
		per[name] = append(per[name], h)
	}
	if rows.Err() != nil { // a query FTS5 won't take
		rows.Close()
		writeJSON(w, http.StatusOK, empty)
		return
	}
	rows.Close()
	sort.SliceStable(order, func(i, j int) bool { return len(per[order[i]]) > len(per[order[j]]) })
	top := order[:min(30, len(order))]
	found, err := db.RowsByNames(ctx, s.DB, top)
	if err != nil {
		serverError(w, err)
		return
	}
	results := []searchResult{}
	for _, name := range top {
		f := found[name]
		if f == nil {
			continue
		}
		hs := per[name]
		sort.SliceStable(hs, func(i, j int) bool { return hs[i].i < hs[j].i })
		out, last := []searchHit{}, int64(-10)
		for _, h := range hs {
			if h.i > last+1 { // the next line repeats this one's tail
				out = append(out, searchHit{h.start, h.text})
				if len(out) == 3 {
					break
				}
			}
			last = h.i
		}
		results = append(results, searchResult{name, len(hs), out, f})
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}
