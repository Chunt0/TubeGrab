package main

import (
	"fmt"
	"net/url"
	"strings"
)

// ---------------------------------------------------------------- taste service

var tasteCols = []string{"id", "artist", "album", "title", "length", "taste", "bpm", "key", "style", "mark"}

// bpm: `r["bpm"] and round(r["bpm"])`.
func bpm(v any) any {
	if !truthy(v) {
		return v
	}
	return pyRound(num(v))
}

func tasteRows(songs []any, extra string) {
	head := append([]string{}, tasteCols...)
	if extra != "" {
		head = append(head, extra)
	}
	var rows [][]any
	for _, x := range songs {
		r := asObj(x)
		row := []any{r.get("id"), r.get("artist"), r.get("album"), r.get("title"), mmss(r.get("duration")), r.get("taste"),
			bpm(r.get("bpm")), r.get("key"), r.get("style"), or(r.get("label"), "")}
		if extra != "" {
			row = append(row, r.get(extra))
		}
		rows = append(rows, row)
	}
	table(head, rows, -1)
}

const soundHelp = "0..1: what 'like the seed' means. 0 = the same kind of music (style, genre, mood); " +
	"1 = the same sound (timbre, groove, tempo, texture), whatever it's called. Default 0.5"

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func cmdSimilar(a args) {
	q := fmt.Sprintf("/similar?song=%s&n=%d&other_artists=%d", url.QueryEscape(a.s("id")), a.i("n"), b2i(a.b("other_artists")))
	if a.has("sound") {
		q += "&sound=" + pyFloat(a.f("sound"))
	}
	res := ask(q, nil)
	s := asObj(res.get("song"))
	pf("like: %s — %s (%s, %s bpm, %s)\n", pyStr(s.get("artist")), pyStr(s.get("title")), pyStr(s.get("style")),
		pyStr(bpm(s.get("bpm"))), pyStr(s.get("key")))
	tasteRows(asList(res.get("similar")), "sim")
}

func cmdSearch(a args) {
	q := fmt.Sprintf("/search?q=%s&n=%d&taste=%s", url.QueryEscape(a.s("words")), a.i("n"), pyFloat(a.f("taste")))
	tasteRows(asList(ask(q, nil).get("songs")), "match")
}

func cmdTaste(a args) {
	which := "top"
	if a.b("bottom") {
		which = "bottom"
	} else if a.b("unsure") {
		which = "unsure"
	}
	res := ask(fmt.Sprintf("/taste?which=%s&n=%d&all=%d", which, a.i("n"), b2i(a.b("all"))), nil)
	extra := ""
	if which == "unsure" {
		extra = "unsure"
	}
	tasteRows(asList(res.get("songs")), extra)
}

func pct(v any) string { return fmt.Sprintf("%.0f%%", num(v)*100) }

func cmdExplain(a args) {
	e := ask("/explain?song="+url.QueryEscape(a.s("id")), nil)
	s := asObj(e.get("song"))
	pf("%s — %s (%s)\n", pyStr(s.get("artist")), pyStr(s.get("title")), pyStr(s.get("album")))
	line := fmt.Sprintf("taste %s (better than %.0f%% of the library) · model %s · near-liked %s · unsure %s",
		pyStr(e.get("taste")), num(e.get("taste")), pyStr(e.get("p")), pyStr(e.get("knn")), pyStr(e.get("unsure")))
	if truthy(e.get("label")) {
		line += " · marked: " + pyStr(e.get("label"))
	}
	p(line)
	var styles, moods []string
	for _, x := range asList(e.get("styles")) {
		pair := asList(x)
		if len(pair) == 2 {
			styles = append(styles, pyStr(pair[0])+" "+pyStr(pair[1]))
		}
	}
	for _, x := range asList(e.get("moods")) {
		if pair := asList(x); len(pair) > 0 {
			moods = append(moods, pyStr(pair[0]))
		}
	}
	pf("sound: %s · moods: %s · %s bpm · %s\n", strings.Join(styles, ", "), strings.Join(moods, ", "),
		pyStr(bpm(e.get("bpm"))), pyStr(e.get("key")))
	if snd := asObj(e.get("sound")); truthy(snd) {
		var feel []string
		if snd.has("swing") {
			kind := "straight"
			if num(snd.get("swing")) > 0.5 {
				kind = "swung"
			}
			feel = append(feel, fmt.Sprintf("swing %.2f (%s)", num(snd.get("swing")), kind))
		}
		if snd.has("onset_rate") {
			feel = append(feel, fmt.Sprintf("%.1f onsets/s", num(snd.get("onset_rate"))))
		}
		if snd.has("beat_regularity") {
			feel = append(feel, fmt.Sprintf("steady beat %.2f", num(snd.get("beat_regularity"))))
		}
		if snd.has("brightness_hz") {
			feel = append(feel, fmt.Sprintf("brightness %.0f Hz", num(snd.get("brightness_hz"))))
		}
		if snd.has("dynamic_range_db") {
			feel = append(feel, fmt.Sprintf("dynamic range %s dB", pyStr(snd.get("dynamic_range_db"))))
		}
		if snd.has("low_end") {
			feel = append(feel, fmt.Sprintf("low end %s of the beat", pct(snd.get("low_end"))))
		}
		p("feel: " + strings.Join(feel, " · "))
	}
	for _, k := range [][2]string{{"like_these", "closest liked songs"}, {"unlike_these", "closest disliked songs"}} {
		if truthy(e.get(k[0])) {
			pf("\n%s:\n", k[1])
			tasteRows(asList(e.get(k[0])), "sim")
		}
	}
}

// signed: format(c, '+').
func signed(v any) string {
	s := pyStr(v)
	if num(v) >= 0 && !strings.HasPrefix(s, "-") {
		return "+" + s
	}
	return s
}

func cmdProfile(a args) {
	pr := ask("/profile", nil)
	if !truthy(pr.get("likes")) {
		p("not enough marks yet (heart a few songs, albums or artists)")
		return
	}
	side := func(k string) string {
		var parts []string
		for _, x := range asList(pr.get(k)) {
			if pair := asList(x); len(pair) == 2 {
				parts = append(parts, fmt.Sprintf("%s (%s)", pyStr(pair[0]), signed(pair[1])))
			}
		}
		return strings.Join(parts, ", ")
	}
	p("leans towards:", side("likes"))
	p("leans away from:", side("dislikes"))
}

func sayMade(res *obj) {
	if pl := asObj(res.get("playlist")); truthy(res.get("playlist")) {
		pf("%s · %s songs · %s min\n", pyStr(pl.get("title")), pyStr(pl.get("count")), pyStr(res.get("minutes")))
		pf("id %s · %s/p/%s\n", pyStr(pl.get("id")), public, pyStr(pl.get("id")))
		return
	}
	pf("(%d songs, %s min; nothing saved: add --create to make the playlist)\n", len(asList(res.get("songs"))), pyStr(res.get("minutes")))
}

func optional(a args, k string) any {
	if a.has(k) {
		return a[k]
	}
	return nil
}

func cmdMix(a args) {
	var loHi any
	if a.s("bpm") != "" {
		var nums []float64
		for _, x := range strings.Split(a.s("bpm"), "-") {
			var f float64
			if _, err := fmt.Sscan(x, &f); err != nil {
				die("tg: --bpm: not a tempo range: %q (e.g. 90-120)", a.s("bpm"))
			}
			nums = append(nums, f)
		}
		loHi = nums
	}
	seeds := a.list("seed")
	if seeds == nil {
		seeds = []string{}
	}
	body := map[string]any{"seeds": seeds, "text": optional(a, "text"), "n": a.i("n"), "minutes": optional(a, "minutes"),
		"taste": a.f("taste"), "discover": a.f("discover"), "variety": a.f("variety"), "per_artist": a.i("per_artist"),
		"per_album": a.i("per_album"), "bpm": loHi, "arc": a.s("arc"), "fresh": a.b("fresh"), "include_seeds": !a.b("no_seeds"),
		"create": a.b("create"), "title": optional(a, "title"), "description": optional(a, "description"),
		"playlist": optional(a, "into"), "sound": optional(a, "sound")}
	res := ask("/build", body)
	tasteRows(asList(res.get("songs")), "why")
	sayMade(res)
}

func cmdDiscover(a args) {
	res := ask("/discover", map[string]any{"n": a.i("n"), "create": a.b("create"), "title": optional(a, "title"), "seed": optional(a, "seed")})
	tasteRows(asList(res.get("songs")), "why")
	sayMade(res)
}

func cmdChanges(a args) {
	res := ask("/changes", nil)
	if !truthy(res.get("since")) {
		p("no earlier snapshot of the marks yet")
		return
	}
	pf("between %s and %s:\n", pyStr(res.get("since")), pyStr(res.get("until")))
	ch := asObj(res.get("changes"))
	for _, k := range ch.Keys() {
		v := asList(ch.get(k))
		if k == "played" {
			pf("  played: %d songs\n", len(v))
			continue
		}
		var parts []string
		for _, x := range v[:min(30, len(v))] {
			parts = append(parts, pyStr(x))
		}
		more := ""
		if len(v) > 30 {
			more = " …"
		}
		pf("  %s: %s%s\n", k, strings.Join(parts, ", "), more)
	}
	if !truthy(ch) {
		p("  nothing")
	}
}

func cmdFeedback(a args) {
	var rows [][]any
	for _, x := range asList(ask("/feedback", nil).get("playlists")) {
		r := asObj(x)
		var reasons []string
		br := asObj(r.get("by_reason"))
		for _, w := range br.Keys() {
			o := asObj(br.get(w))
			reasons = append(reasons, fmt.Sprintf("%s: %s♥ %s✗ %s▶ of %s", w, pyStr(o.get("hearted")), pyStr(o.get("disliked")),
				pyStr(o.get("played")), pyStr(o.get("songs"))))
		}
		at := str(r.get("at"))
		if len([]rune(at)) > 16 {
			at = string([]rune(at)[:16])
		}
		rows = append(rows, []any{r.get("playlist"), r.get("kind"), at, r.get("songs"), r.get("hearted"), r.get("disliked"),
			r.get("played"), strings.Join(reasons, "; ")})
	}
	table([]string{"playlist", "kind", "made", "songs", "hearted", "disliked", "played", "by reason"}, rows, -1)
}

func cmdEval(a args) {
	res := ask("/eval", nil)
	for _, k := range res.Keys() {
		pf("%s: %s\n", k, pyStr(res.get(k)))
	}
}

func cmdTasteStatus(a args) {
	res := ask("/status", nil)
	for _, k := range res.Keys() {
		v := pyStr(res.get(k))
		if k == "blocks" {
			b := asObj(res.get(k))
			var parts []string
			for _, name := range b.Keys() {
				parts = append(parts, name+" "+pct(b.get(name)))
			}
			v = strings.Join(parts, ", ")
		}
		pf("%s: %s\n", k, v)
	}
}
