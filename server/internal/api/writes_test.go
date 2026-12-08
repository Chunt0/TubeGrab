package api

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tubegrab/internal/config"
	"tubegrab/internal/meta"
	"tubegrab/internal/notes"
)

func post(s http.Handler, path, ctype, body string, hdr ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", path, strings.NewReader(body))
	r.Header.Set("Content-Type", ctype)
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func put(t *testing.T, p *config.Paths, rel, vid string) {
	t.Helper()
	f := filepath.Join(p.Downloads, filepath.FromSlash(rel))
	os.MkdirAll(filepath.Dir(f), 0o755)
	os.WriteFile(f, nil, 0o644)
	if vid != "" {
		idx := meta.Index(p)
		idx[vid+":"+meta.Kind(rel)] = rel
		meta.WriteJSON(p, p.Index, idx)
		os.WriteFile(filepath.Join(p.Meta, vid+".json"), []byte(`{"id":"`+vid+`"}`), 0o644)
	}
}

func TestAPositionSentWithSendBeaconCounts(t *testing.T) {
	s, p := server(t, false)
	put(t, p, "Videos/Uni/Week 1.mp4", "week0000001")
	if w := post(s, "/api/progress", "text/plain", `{"name": "Videos/Uni/Week 1.mp4", "pos": 5}`); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if b, _ := os.ReadFile(p.Progress); !strings.Contains(string(b), `"pos": 5`) {
		t.Errorf("progress.json: %s", b)
	}
}

func TestDeletingWaitsForDownloadsAndKeepsAnotherCopysMetadata(t *testing.T) {
	s, p := server(t, false)
	put(t, p, "Videos/Uni/Week 1.mp4", "week0000001")
	put(t, p, "Music/Uni/Singles/Week 1.m4a", "week0000001")
	s.Busy = func() bool { return true }
	if w := post(s, "/api/collections/delete", "application/json", `{"key": "Videos/Uni"}`); w.Code != 409 {
		t.Errorf("deleting during a download: %d", w.Code)
	}
	s.Busy = func() bool { return false }
	post(s, "/api/files/delete", "application/json", `{"name": "Videos/Uni/Week 1.mp4"}`)
	if _, err := os.Stat(filepath.Join(p.Meta, "week0000001.json")); err != nil {
		t.Error("the other copy's metadata went with the first")
	}
	post(s, "/api/files/delete", "application/json", `{"name": "Music/Uni/Singles/Week 1.m4a"}`)
	if _, err := os.Stat(filepath.Join(p.Meta, "week0000001.json")); err == nil {
		t.Error("metadata kept with no copy left")
	}
}

func TestAPlayerReportIsOneLineInTheLog(t *testing.T) {
	s, _ := server(t, false)
	r, wr, _ := os.Pipe()
	old := os.Stdout
	os.Stdout = wr
	ua := "Mozilla/5.0 (Linux; Android 15; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Mobile Safari/537.36"
	w := post(s, "/api/playerlog", "text/plain", `{"event": "play refused", "detail": "NotAllowedError:\nfake line"}`, "User-Agent", ua)
	post(s, "/api/playerlog", "application/json", `{"event": "ended (locked)", "detail": "next in memory"}`)
	os.Stdout = old
	wr.Close()
	got := make([]byte, 4096)
	n, _ := r.Read(got)
	if w.Code != 204 {
		t.Errorf("status %d", w.Code)
	}
	want := "[player] Android Chrome/131: play refused NotAllowedError: fake line\n[player] ? ?: ended (locked) next in memory\n"
	if string(got[:n]) != want {
		t.Errorf("log %q, want %q", got[:n], want)
	}
}

func TestASongsNoteShowsWhereverItPlays(t *testing.T) {
	s, p := server(t, false)
	put(t, p, "Music/Music Lessons/Funk Bass/01 - Groove - Drums.m4a", "")
	if w := post(s, "/api/notes/Music/Music%20Lessons/Funk%20Bass/01%20-%20Groove%20-%20Drums.m4a", "application/json", `{"text": "**Tempo:** 111 BPM"}`); w.Code != 200 || !strings.Contains(w.Body.String(), `"note":"**Tempo:** 111 BPM"`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := notes.For(p, "Music/Music Lessons/Funk Bass/01 - Groove - Drums.m4a", nil); got != "**Tempo:** 111 BPM" {
		t.Errorf("stored: %q", got)
	}
	if w := post(s, "/api/notes/Music/Nobody/x.m4a", "application/json", `{"text": "x"}`); w.Code != 404 {
		t.Errorf("unknown file: %d", w.Code)
	}
	if w := post(s, "/api/notes/Music/Music%20Lessons/Funk%20Bass/01%20-%20Groove%20-%20Drums.m4a", "application/json", `{"note": "x"}`); w.Code != 400 {
		t.Errorf("no text: %d", w.Code)
	}
}
