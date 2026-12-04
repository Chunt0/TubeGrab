// Package lyrics: song lyrics, synced where possible (looked up on LRCLIB by
// the download worker and kept as .meta/<id>.lrc or <id>.lyrics.txt).
package lyrics

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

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
