package api

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestEventsStreamStartsWithTheStateThenSendsChanges(t *testing.T) {
	s, _ := server(t, false)
	s.Jobs = func() string { return `[{"id":"j1"}]` }
	srv := httptest.NewServer(s)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/api/events", nil)
	req.Header.Set("Accept-Encoding", "gzip") // must not be buffered by compression
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if ct := res.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") || res.Header.Get("Content-Encoding") != "" {
		t.Fatalf("Content-Type %q, Content-Encoding %q", ct, res.Header.Get("Content-Encoding"))
	}
	lines := bufio.NewScanner(res.Body)
	next := func() string {
		var block []string
		for lines.Scan() {
			if lines.Text() == "" {
				return strings.Join(block, "\n")
			}
			block = append(block, lines.Text())
		}
		return strings.Join(block, "\n")
	}
	if got := next(); got != "retry: 3000" {
		t.Errorf("first: %q", got)
	}
	if got := next(); got != `event: lib`+"\n"+`data: {"v":"`+s.Bus.LibTag()+`"}` {
		t.Errorf("lib: %q", got)
	}
	if got := next(); got != "event: jobs\ndata: [{\"id\":\"j1\"}]" {
		t.Errorf("jobs: %q", got)
	}
	s.Bus.Publish("progress", map[string]any{"name": "Videos/x.mp4", "pos": 12.5, "watched": false})
	if got := next(); got != `event: progress`+"\n"+`data: {"name":"Videos/x.mp4","pos":12.5,"watched":false}` {
		t.Errorf("progress: %q", got)
	}
}

func TestPathsWithDotsAreNotFoundRatherThanRedirected(t *testing.T) {
	s, _ := server(t, true)
	for path, msg := range map[string]string{"/media/../etc/passwd": "File not found.", "/media//x.mp4": "File not found.",
		"/api/../api/library": "Not found.", "/thumb/./x": "File not found."} {
		w := get(s, path)
		if w.Code != 404 || !strings.Contains(w.Body.String(), msg) {
			t.Errorf("%s: %d %q", path, w.Code, w.Body.String())
		}
	}
}
