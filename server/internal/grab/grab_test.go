package grab

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeServer answers POST /api/download and GET /api/jobs as the server does
// (internal/api/downloads.go); jobs are recorded, not run.
type fakeServer struct {
	*httptest.Server
	mu      sync.Mutex
	jobs    map[string]Job
	started [][3]any // url, format, playlist
}

var aliases = map[string]string{"best": "video", "2160p": "video", "1080p": "video", "720p": "video", "480p": "video"}

func newServer(t *testing.T) *fakeServer {
	s := &fakeServer{jobs: map[string]Job{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		answer := func(status int, body any) {
			w.WriteHeader(status)
			json.NewEncoder(w).Encode(body)
		}
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/jobs":
			var list []Job
			for _, j := range s.jobs {
				list = append(list, j)
			}
			sort.Slice(list, func(i, k int) bool { return list[i].str("created_at") > list[k].str("created_at") })
			b, _ := json.Marshal(map[string]any{"jobs": list})
			var out any
			json.Unmarshal(b, &out) // (as JSON numbers come back)
			answer(200, out)
		case r.Method == "POST" && r.URL.Path == "/api/download":
			var data map[string]any
			json.NewDecoder(r.Body).Decode(&data)
			u, _ := data["url"].(string)
			u = strings.TrimSpace(u)
			fmt_, _ := data["format"].(string)
			if fmt_ == "" {
				fmt_ = "audio"
			}
			if a, ok := aliases[fmt_]; ok {
				fmt_ = a
			}
			switch {
			case u == "":
				answer(400, map[string]any{"error": "A URL is required."})
			case !strings.HasPrefix(strings.ToLower(u), "http://") && !strings.HasPrefix(strings.ToLower(u), "https://"):
				answer(400, map[string]any{"error": "URL must start with http:// or https://"})
			case fmt_ != "video" && fmt_ != "audio":
				answer(400, map[string]any{"error": "Unknown format."})
			default:
				n := len(s.started) + 1
				pl, ok := data["playlist"].(bool)
				if !ok {
					pl = true
				}
				job := Job{"id": fmt.Sprintf("job%d", n), "url": u, "format": fmt_, "playlist": pl, "status": "queued",
					"title": nil, "error": nil, "files": []any{}, "entry_count": nil,
					"created_at": fmt.Sprintf("2026-01-01T00:00:%02d+00:00", n), "finished_at": nil}
				s.jobs[job.str("id")] = job
				s.started = append(s.started, [3]any{u, fmt_, pl})
				answer(200, map[string]any{"job": job})
			}
		default:
			answer(404, map[string]any{"error": "Not found."})
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *fakeServer) urls() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []string
	for _, st := range s.started {
		out = append(out, st[0].(string))
	}
	return out
}

func (s *fakeServer) clear() { s.mu.Lock(); s.started = nil; s.mu.Unlock() }

func run(s *fakeServer, stdin string, argv ...string) (int, string, string) {
	var out, errb strings.Builder
	code := Main(append([]string{"--server", s.URL}, argv...), strings.NewReader(stdin), stdin == "", &out, &errb)
	return code, out.String(), errb.String()
}

func TestQueuesEveryLinkInAFile(t *testing.T) {
	s := newServer(t)
	f := filepath.Join(t.TempDir(), "links.txt")
	os.WriteFile(f, []byte("https://youtu.be/aaaaaaaaaaa\n\n# later\n  https://youtu.be/bbbbbbbbbbb  \nhttps://youtu.be/aaaaaaaaaaa\n"), 0o644)
	code, out, _ := run(s, "", "-v", "-p", f)
	if code != 0 || !strings.Contains(out, "2 queued") {
		t.Fatal(code, out)
	}
	want := [][3]any{{"https://youtu.be/aaaaaaaaaaa", "video", true}, {"https://youtu.be/bbbbbbbbbbb", "video", true}}
	if !slices.Equal(s.started, want) {
		t.Errorf("%v", s.started)
	}
}

func TestDefaultsToSingleAudioAndTakesLinksAndStdin(t *testing.T) {
	s := newServer(t)
	if code, _, e := run(s, "https://youtu.be/bbbbbbbbbbb\n", "https://youtu.be/aaaaaaaaaaa", "-"); code != 0 {
		t.Fatal(e)
	}
	want := [][3]any{{"https://youtu.be/aaaaaaaaaaa", "audio", false}, {"https://youtu.be/bbbbbbbbbbb", "audio", false}}
	if !slices.Equal(s.started, want) {
		t.Errorf("%v", s.started)
	}
}

func TestPipeWithoutArguments(t *testing.T) {
	s := newServer(t)
	if code, _, _ := run(s, "https://youtu.be/aaaaaaaaaaa\n"); code != 0 || len(s.started) != 1 {
		t.Error(code, s.started)
	}
}

func TestOptionsCombineAndMix(t *testing.T) {
	s := newServer(t)
	if code, _, e := run(s, "", "https://youtu.be/aaaaaaaaaaa", "-vp"); code != 0 {
		t.Fatal(e)
	}
	if !slices.Equal(s.started, [][3]any{{"https://youtu.be/aaaaaaaaaaa", "video", true}}) {
		t.Errorf("%v", s.started)
	}
	if code, _, e := run(s, "", "-a", "-v", "https://youtu.be/x"); code != 2 || !strings.Contains(e, "can't go together") {
		t.Error(code, e)
	}
}

func TestARefusedLinkDoesNotStopTheRest(t *testing.T) {
	s := newServer(t)
	f := filepath.Join(t.TempDir(), "links.txt")
	os.WriteFile(f, []byte("youtu.be/no-scheme\nhttps://youtu.be/aaaaaaaaaaa\n"), 0o644)
	code, out, _ := run(s, "", f)
	if code != 1 || !strings.Contains(out, "URL must start with") || len(s.started) != 1 {
		t.Error(code, out, s.started)
	}
}

func TestNoLinks(t *testing.T) {
	s := newServer(t)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "empty.txt"), []byte("# nothing yet\n"), 0o644)
	if code, _, _ := run(s, "", filepath.Join(dir, "empty.txt")); code != 2 {
		t.Error(code)
	}
	if code, _, _ := run(s, "", filepath.Join(dir, "missing.txt")); code != 2 {
		t.Error(code)
	}
	if code, _, _ := run(s, ""); code != 2 { // (stdin a terminal, no arguments)
		t.Error(code)
	}
	if len(s.started) != 0 {
		t.Error(s.started)
	}
}

func TestUnreachableServer(t *testing.T) {
	s := newServer(t)
	s.Close()
	code, _, e := run(s, "", "https://youtu.be/aaaaaaaaaaa")
	if code != 2 || !strings.Contains(e, "can't reach") {
		t.Error(code, e)
	}
}

// finishing: Call, with jobs ending as end says when /api/jobs is asked.
func finishing(t *testing.T, s *fakeServer, end func(j Job)) {
	t.Helper()
	sleeps := []time.Duration{}
	Sleep = func(d time.Duration) { sleeps = append(sleeps, d) }
	real := Call
	Call = func(server, path string, body any) (map[string]any, error) {
		if path == "/api/jobs" {
			s.mu.Lock()
			for _, j := range s.jobs {
				end(j)
			}
			s.mu.Unlock()
		}
		return real(server, path, body)
	}
	t.Cleanup(func() { Sleep, Call = time.Sleep, real })
}

func TestWaitReportsEachJob(t *testing.T) {
	s := newServer(t)
	finishing(t, s, func(j Job) {
		status := map[string]string{"https://youtu.be/aaaaaaaaaaa": "complete", "https://youtu.be/bbbbbbbbbbb": "error"}[j.str("url")]
		u := j.str("url")
		j["status"], j["title"] = status, u[len(u)-3:]
		if status == "error" {
			j["error"] = "Video unavailable"
		}
	})
	code, out, _ := run(s, "", "-w", "https://youtu.be/aaaaaaaaaaa", "https://youtu.be/bbbbbbbbbbb")
	if code != 1 || !strings.Contains(out, "✓  aaa") || !strings.Contains(out, "✗  bbb: Video unavailable") {
		t.Error(code, out)
	}
}

// --slow: each link's jobs end as outcomes[link] says, in turn (default: complete).
type outcome struct{ status, err string }

func slowSetup(t *testing.T, s *fakeServer) (map[string][]outcome, *[]time.Duration) {
	outcomes := map[string][]outcome{}
	sleeps := &[]time.Duration{}
	real := Call
	Sleep = func(d time.Duration) { *sleeps = append(*sleeps, d) }
	Call = func(server, path string, body any) (map[string]any, error) {
		if path == "/api/jobs" {
			s.mu.Lock()
			for id, j := range s.jobs {
				if j.str("status") != "queued" {
					continue
				}
				o := outcome{"complete", ""}
				if list := outcomes[j.str("url")]; len(list) > 0 {
					o, outcomes[j.str("url")] = list[0], list[1:]
				}
				if o.status == "lost" {
					delete(s.jobs, id)
					continue
				}
				u := j.str("url")
				j["status"], j["title"], j["entry_count"], j["finished_at"] = o.status, u[len(u)-3:], 1, "2026-01-01T00:00:00+00:00"
				j["error"] = nil
				if o.err != "" {
					j["error"] = o.err
				}
			}
			s.mu.Unlock()
		}
		return real(server, path, body)
	}
	t.Cleanup(func() { Sleep, Call = time.Sleep, real })
	return outcomes, sleeps
}

func count(ds []time.Duration, d time.Duration) int {
	n := 0
	for _, x := range ds {
		if x == d {
			n++
		}
	}
	return n
}

const limitedMsg = "[youtube] x: This content isn't available, try again later."

func TestSlowGoesOneAtATimeAndARerunSkipsWhatFinished(t *testing.T) {
	s := newServer(t)
	outcomes, sleeps := slowSetup(t, s)
	f := filepath.Join(t.TempDir(), "albums.txt")
	os.WriteFile(f, []byte("https://youtu.be/aaa\nhttps://youtu.be/bbb\nhttps://youtu.be/ccc\n"), 0o644)
	outcomes["https://youtu.be/bbb"] = []outcome{{"error", "Video unavailable"}}
	code, out, _ := run(s, "", "-p", "--slow", "--pause", "30", f)
	if code != 1 || !strings.Contains(out, "1 failed") || !strings.Contains(out, "Video unavailable") {
		t.Error(code, out)
	}
	if !slices.Equal(s.urls(), []string{"https://youtu.be/aaa", "https://youtu.be/bbb", "https://youtu.be/ccc"}) {
		t.Error(s.urls())
	}
	if count(*sleeps, 30*time.Second) != 2 { // between links, not before the first
		t.Error(*sleeps)
	}
	if b, _ := os.ReadFile(f + ".done"); string(b) != "https://youtu.be/aaa\nhttps://youtu.be/ccc\n" {
		t.Errorf("%q", b)
	}
	s.clear()
	code, out, _ = run(s, "", "-p", "--slow", f)
	if !slices.Equal(s.urls(), []string{"https://youtu.be/bbb"}) || !strings.Contains(out, "2 already done, 1 to go") || code != 0 {
		t.Error(code, out, s.urls())
	}
	s.clear()
	if code, _, _ := run(s, "", "--slow", f); code != 0 || len(s.urls()) != 0 {
		t.Error(code, s.urls())
	}
}

func TestSlowWaitsOutYoutubesLimitAndTriesAgain(t *testing.T) {
	s := newServer(t)
	outcomes, sleeps := slowSetup(t, s)
	outcomes["https://youtu.be/aaa"] = []outcome{{"error", limitedMsg}, {"complete", limitedMsg}, {"complete", ""}}
	code, out, _ := run(s, "", "--slow", "https://youtu.be/aaa")
	// failed, then cut short ("complete" with the error), then done
	if code != 0 || len(s.urls()) != 3 || count(*sleeps, LimitWait) != 2 || !strings.Contains(out, "✓  aaa") {
		t.Error(code, out, s.urls(), *sleeps)
	}
}

func TestSlowGivesUpOnALimitThatDoesntLift(t *testing.T) {
	s := newServer(t)
	outcomes, _ := slowSetup(t, s)
	for i := 0; i < 10; i++ {
		outcomes["https://youtu.be/aaa"] = append(outcomes["https://youtu.be/aaa"], outcome{"error", limitedMsg})
	}
	code, out, _ := run(s, "", "--slow", "https://youtu.be/aaa", "https://youtu.be/bbb")
	if code != 1 || len(s.urls()) != LimitTries+2 || !strings.Contains(out, "1 done, 1 failed") {
		t.Error(code, out, s.urls())
	}
}

func TestSlowRestartsAJobTheServerForgotAndWaitsForTheServer(t *testing.T) {
	s := newServer(t)
	outcomes, sleeps := slowSetup(t, s)
	outcomes["https://youtu.be/aaa"] = []outcome{{"lost", ""}} // a deploy restarted the server mid-download
	inner, down := Call, 2
	Call = func(server, path string, body any) (map[string]any, error) {
		if path == "/api/jobs" && down > 0 {
			down--
			return nil, &url.Error{Op: "Get", URL: server, Err: errors.New("connection refused")}
		}
		return inner(server, path, body)
	}
	code, out, _ := run(s, "", "--slow", "https://youtu.be/aaa")
	if code != 0 || len(s.urls()) != 2 || count(*sleeps, time.Minute) != 2 || strings.Count(out, "can't reach") != 1 {
		t.Error(code, out, s.urls(), *sleeps)
	}
}

func TestSlowWaitsOutAServerThatDropsTheConnection(t *testing.T) {
	// A deploy restarting the server mid-request closes the connection without
	// an answer: wait for it like a server that's down.
	s := newServer(t)
	_, sleeps := slowSetup(t, s)
	inner, drops := Call, 1
	Call = func(server, path string, body any) (map[string]any, error) {
		if path == "/api/download" && drops > 0 {
			drops--
			return nil, &url.Error{Op: "Post", URL: server, Err: io.EOF}
		}
		return inner(server, path, body)
	}
	code, out, _ := run(s, "", "--slow", "https://youtu.be/aaa")
	if code != 0 || len(s.urls()) != 1 || count(*sleeps, time.Minute) != 1 || !strings.Contains(out, "can't reach") {
		t.Error(code, out, s.urls(), *sleeps)
	}
}

func TestADroppedAnswerCountsAsUnreachable(t *testing.T) {
	// the real call: a server that hangs up mid-answer is "down", not a refusal
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _, _ := w.(http.Hijacker).Hijack()
		conn.Close()
	}))
	defer srv.Close()
	_, err := call(srv.URL, "/api/jobs", nil)
	if err == nil || !unreachable(err) {
		t.Errorf("%v", err)
	}
}
