package index

import (
	"database/sql"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"tubegrab/internal/config"
	"tubegrab/internal/files"
	"tubegrab/internal/meta"
	"tubegrab/internal/transcripts"
)

// pyNum is a number written as Python writes it: an int as is, a float always
// with a fraction or exponent ("3.0", "1e+16"). Collection records are compared
// as text, so the Go and Python indexers must write the same text.
type pyNum struct {
	f       float64
	isFloat bool
}

func (n pyNum) MarshalJSON() ([]byte, error) {
	if !n.isFloat {
		return []byte(strconv.FormatInt(int64(n.f), 10)), nil
	}
	return []byte(PyFloat(n.f)), nil
}

// PyFloat: Python's repr of a float.
func PyFloat(f float64) string {
	if math.IsInf(f, 0) || math.IsNaN(f) {
		return "null"
	}
	a := math.Abs(f)
	if a != 0 && (a >= 1e16 || a < 1e-4) {
		s := strconv.FormatFloat(f, 'e', -1, 64) // 1e+16, 1.5e-05
		mant, exp, _ := strings.Cut(s, "e")
		sign := exp[0]
		exp = strings.TrimLeft(exp[1:], "0")
		if len(exp) < 2 {
			exp = strings.Repeat("0", 2-len(exp)) + exp
		}
		return mant + "e" + string(sign) + exp
	}
	s := strconv.FormatFloat(f, 'f', -1, 64)
	if !strings.Contains(s, ".") {
		s += ".0"
	}
	return s
}

type cover struct {
	Name string `json:"name"`
	TV   string `json:"tv"`
}

// collection is a collection's record, its fields in the Python indexer's order.
type collection struct {
	Key      string  `json:"key"`
	Section  string  `json:"section"`
	Artist   *string `json:"artist"`
	Year     *string `json:"year"`
	Title    any     `json:"title"`
	Kind     string  `json:"kind"`
	URL      any     `json:"url"`
	Count    int     `json:"count"`
	Size     int64   `json:"size"`
	Duration pyNum   `json:"duration"`
	Updated  pyNum   `json:"updated"`
	First    string  `json:"first"`
	Art      *string `json:"art"`
	CoverURL *string `json:"cover_url"`
	Genres   any     `json:"genres"`
	Covers   []cover `json:"covers"`
}

type member struct {
	name, title string
	idx         *int64
	size        int64
	duration    *float64
	mtime       float64
	vid, album  *string
	tv          string
}

// collectionData builds a collection's record from its rows (nil: no rows left).
func collectionData(tx *sql.Tx, p *config.Paths, key string, folders map[string]map[string]any) (*collection, error) {
	rows, err := tx.Query("SELECT name, title, idx, size, duration, mtime, vid, album, tv FROM files WHERE dir=?", key)
	if err != nil {
		return nil, err
	}
	var ms []member
	for rows.Next() {
		var m member
		var idx sql.NullInt64
		var dur sql.NullFloat64
		var vid, album sql.NullString
		if err := rows.Scan(&m.name, &m.title, &idx, &m.size, &dur, &m.mtime, &vid, &album, &m.tv); err != nil {
			rows.Close()
			return nil, err
		}
		if idx.Valid {
			m.idx = &idx.Int64
		}
		if dur.Valid {
			m.duration = &dur.Float64
		}
		if vid.Valid {
			m.vid = &vid.String
		}
		if album.Valid {
			m.album = &album.String
		}
		ms = append(ms, m)
	}
	rows.Close()
	if len(ms) == 0 {
		return nil, nil
	}
	ci := files.CollectionInfo(key)
	c := &collection{Key: ci.Key, Section: ci.Section, Artist: ci.Artist, Year: ci.Year, Title: ci.Title, Kind: ci.Kind}
	extra := folders[key]
	named := meta.Truthy(extra["title"]) && c.Kind != "singles"
	if named {
		c.Title = extra["title"] // YouTube's original name, or the user's edit
	}
	if c.Kind == "album" || c.Kind == "playlist" {
		sort.SliceStable(ms, func(i, j int) bool {
			a, b := ms[i], ms[j]
			if (a.idx == nil) != (b.idx == nil) {
				return a.idx != nil
			}
			ai, bi := int64(0), int64(0)
			if a.idx != nil {
				ai, bi = *a.idx, *b.idx
			}
			if ai != bi {
				return ai < bi
			}
			return strings.ToLower(a.title) < strings.ToLower(b.title)
		})
	} else {
		sort.SliceStable(ms, func(i, j int) bool { return ms[i].mtime > ms[j].mtime })
	}
	c.URL = extra["url"]
	c.Count = len(ms)
	c.Updated = pyNum{ms[0].mtime, true}
	var durations []float64
	for _, m := range ms {
		c.Size += m.size
		if m.duration != nil && *m.duration != 0 { // (Python: sum(d or 0) — an int until a real duration)
			durations = append(durations, *m.duration)
			c.Duration.isFloat = true
		}
		c.Updated.f = math.Max(c.Updated.f, m.mtime)
	}
	c.Duration.f = meta.Sum(durations)
	c.First = ms[0].name
	c.Genres = extra["genres"]
	if !meta.Truthy(c.Genres) {
		c.Genres = []any{}
	}
	shown := ms
	if path, token := meta.FolderCoverToken(p, key, folders); path != "" {
		c.Art = &token
		if filepath.Dir(path) == p.Covers {
			u := "/collection-cover/" + token
			c.CoverURL = &u
		} else { // an item's thumbnail: put that item first
			shown = append([]member{}, ms...)
			sort.SliceStable(shown, func(i, j int) bool {
				return isVid(shown[i].vid, token) && !isVid(shown[j].vid, token)
			})
		}
	}
	c.Covers = []cover{}
	for _, m := range shown[:min(3, len(shown))] {
		c.Covers = append(c.Covers, cover{m.name, m.tv})
	}
	if c.Kind == "album" && !named {
		// the real album name from tags ("Global Entry: Deluxe"), not the filename-safe folder
		counts, best, top := map[string]int{}, "", 0
		for _, m := range ms {
			if m.album != nil && *m.album != "" {
				counts[*m.album]++
			}
		}
		for _, m := range ms { // (ties: the first in album order)
			if m.album != nil && counts[*m.album] > top {
				best, top = *m.album, counts[*m.album]
			}
		}
		if top > 0 {
			c.Title = best
		}
	}
	return c, nil
}

func isVid(vid *string, token string) bool { return vid != nil && *vid == token }

// indexCaptions (re)indexes a video's captions for search, if they changed,
// inside the caller's transaction. A video's lines are stored together, so its
// old ones go by rowid range (the text index can't look rows up by name).
func indexCaptions(tx *sql.Tx, p *config.Paths, name, vid string) error {
	sub, stamp := "", ""
	if vid != "" {
		if sub = transcripts.SubFile(p, vid); sub != "" {
			if st, err := os.Stat(sub); err == nil {
				ns, _ := files.Times(st)
				stamp = filepath.Base(sub) + "|" + strconv.FormatInt(ns, 10) + "|" + strconv.FormatInt(st.Size(), 10)
			}
		}
	}
	var oldStamp string
	var lo, hi sql.NullInt64
	err := tx.QueryRow("SELECT stamp, lo, hi FROM caption_state WHERE name=?", name).Scan(&oldStamp, &lo, &hi)
	had := err == nil
	if had && oldStamp == stamp {
		return nil
	}
	if !had && stamp == "" {
		_, err := tx.Exec("INSERT OR REPLACE INTO caption_state VALUES(?,?,NULL,NULL)", name, "")
		return err
	}
	if had && lo.Valid {
		if _, err := tx.Exec("DELETE FROM captions WHERE rowid BETWEEN ? AND ?", lo.Int64, hi.Int64); err != nil {
			return err
		}
	}
	var segs []transcripts.Segment
	if sub != "" {
		if b, err := os.ReadFile(sub); err == nil {
			segs = transcripts.ParseVTT(strings.ToValidUTF8(string(b), "�"))
		}
	}
	var newLo, newHi any
	if len(segs) > 0 {
		var top int64
		if err := tx.QueryRow("SELECT COALESCE(MAX(rowid), 0) FROM captions").Scan(&top); err != nil {
			return err
		}
		newLo, newHi = top+1, top+int64(len(segs))
		st, err := tx.Prepare("INSERT INTO captions(rowid, text, name, start, i) VALUES(?,?,?,?,?)")
		if err != nil {
			return err
		}
		defer st.Close()
		for k, sg := range segs {
			// a line plus the start of the next, so phrases split across caption lines still match
			next := ""
			if k+1 < len(segs) {
				w := strings.Fields(segs[k+1].Text)
				next = strings.Join(w[:min(8, len(w))], " ")
			}
			if _, err := st.Exec(top+1+int64(k), strings.TrimSpace(sg.Text+" "+next), name, sg.Start, k); err != nil {
				return err
			}
		}
	}
	_, err = tx.Exec("INSERT OR REPLACE INTO caption_state VALUES(?,?,?,?)", name, stamp, newLo, newHi)
	return err
}
