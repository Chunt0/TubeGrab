// Package grab: queue downloads on a TubeGrab server from the command line
// (tubegrab grab …; bin/grab runs it).
//
//	grab links.txt                 each line of the file: one link (audio)
//	grab -v links.txt more.txt     video
//	grab -p https://youtube.com/playlist?list=…   the whole playlist
//	pbpaste | grab -v              links from stdin
//	grab -w links.txt              wait, printing each job as it finishes
//	grab -p --slow albums.txt      a long list: one at a time, a pause between
//
// Arguments are files of links or links themselves. In a file, blank lines and
// lines starting with # are skipped. The server downloads 2 at a time and
// queues the rest. Server: --server, else $TUBEGRAB_URL, else the NAS on the LAN.
//
// --slow is for lists too long for YouTube's limit (about 300 videos an hour
// from one connection). grab then keeps the list itself: it sends one link,
// waits for it to finish and pauses before the next, so it has to keep running
// (nohup, tmux). When YouTube limits it anyway it waits an hour and tries that
// link again; when the server is down (a deploy, a reboot) it waits for it.
// Finished links go into <file>.done next to each file, and a rerun skips them.
package grab

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"time"
)

const DefaultServer = "http://192.168.254.10:8765"

var (
	rateLimited = []string{"try again later", "rate-limit", "rate limit", "http error 429", "not a bot"}
	LimitWait   = time.Hour // YouTube's limit lasts "up to an hour"
	LimitTries  = 5
	Sleep       = time.Sleep // (tests replace these)
	Call        = call
)

const usage = `usage: grab [-a | -v] [-p] [-w] [--slow] [--pause SECONDS] [-s SERVER] [FILE|URL ...]

Queue downloads on a TubeGrab server.

  FILE|URL            files of links, or links; - for stdin
  -a, --audio         audio, filed as music (the default)
  -v, --video         video
  -p, --playlist      whole playlists, filed together as an album or playlist
                      (otherwise a link inside a playlist gets just that video)
  -w, --wait          wait until they finish
  --slow              one at a time with a pause between, for lists too long for
                      YouTube's limit; keeps running until the list is done, and
                      a rerun skips finished links
  --pause SECONDS     the pause between links with --slow (default 60)
  -s, --server URL    TubeGrab address (default $TUBEGRAB_URL or ` + DefaultServer + `)
`

// Refused: the server's own answer to a request ("Unknown format.").
type Refused struct{ Msg string }

func (r *Refused) Error() string { return r.Msg }

// Job is a download's record as /api/jobs gives it.
type Job map[string]any

func (j Job) str(k string) string { s, _ := j[k].(string); return s }

func (j Job) label() string {
	if t := j.str("title"); t != "" {
		return t
	}
	return j.str("url")
}

var client = &http.Client{Timeout: 30 * time.Second}

func call(server, path string, body any) (map[string]any, error) {
	method, rd := "GET", io.Reader(nil)
	if body != nil {
		b, _ := json.Marshal(body)
		method, rd = "POST", bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, strings.TrimRight(server, "/")+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err // (a *url.Error: refused, timed out, or dropped mid-answer)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, &url.Error{Op: method, URL: req.URL.String(), Err: err}
	}
	out := map[string]any{}
	json.Unmarshal(raw, &out)
	if resp.StatusCode >= 400 {
		if msg, _ := out["error"].(string); msg != "" {
			return nil, &Refused{msg}
		}
		return nil, &Refused{fmt.Sprintf("HTTP %d", resp.StatusCode)}
	}
	return out, nil
}

func unreachable(err error) bool {
	var ue *url.Error
	return errors.As(err, &ue)
}

func reason(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		return ue.Err.Error()
	}
	return err.Error()
}

type link struct{ url, done string }

// readLinks: links from files, literal links and stdin, in order, without repeats.
func readLinks(sources []string, stdin io.Reader) ([]link, error) {
	type line struct{ text, done string }
	var lines []line
	for _, src := range sources {
		switch {
		case src == "-":
			b, _ := io.ReadAll(stdin)
			for _, l := range strings.Split(string(b), "\n") {
				lines = append(lines, line{l, ""})
			}
		case strings.HasPrefix(strings.ToLower(src), "http://") || strings.HasPrefix(strings.ToLower(src), "https://"):
			lines = append(lines, line{src, ""})
		default:
			b, err := os.ReadFile(src)
			if err != nil {
				return nil, err
			}
			for _, l := range strings.Split(string(b), "\n") {
				lines = append(lines, line{l, src + ".done"})
			}
		}
	}
	seen := map[string]bool{}
	var links []link
	for _, l := range lines {
		t := strings.TrimSpace(l.text)
		if t != "" && !strings.HasPrefix(t, "#") && !seen[t] {
			seen[t] = true
			links = append(links, link{t, l.done})
		}
	}
	return links, nil
}

// unfinished: the links not yet in their file's .done.
func unfinished(links []link) []link {
	done := map[string]bool{}
	read := map[string]bool{}
	for _, l := range links {
		if l.done == "" || read[l.done] {
			continue
		}
		read[l.done] = true
		if f, err := os.Open(l.done); err == nil {
			sc := bufio.NewScanner(f)
			for sc.Scan() {
				done[strings.TrimSpace(sc.Text())] = true
			}
			f.Close()
		}
	}
	var out []link
	for _, l := range links {
		if !done[l.url] {
			out = append(out, l)
		}
	}
	return out
}

func jobsOf(answer map[string]any) map[string]Job {
	out := map[string]Job{}
	list, _ := answer["jobs"].([]any)
	for _, j := range list {
		if m, ok := j.(map[string]any); ok {
			out[Job(m).str("id")] = m
		}
	}
	return out
}

func active(j Job) bool { s := j.str("status"); return s == "queued" || s == "downloading" }

// wait prints each job as it finishes; true if all of them worked.
func wait(server string, ids []string, out io.Writer) (bool, error) {
	left := map[string]bool{}
	for _, id := range ids {
		left[id] = true
	}
	ok := true
	for len(left) > 0 {
		Sleep(2 * time.Second)
		answer, err := Call(server, "/api/jobs", nil)
		if err != nil {
			return false, err
		}
		jobs := jobsOf(answer)
		var ids []string
		for id := range left {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			job, found := jobs[id]
			switch {
			case !found: // the server restarted and forgot it
				fmt.Fprintf(out, "?  lost track of job %s\n", id)
				delete(left, id)
				ok = false
			case !active(job):
				delete(left, id)
				if job.str("status") == "complete" {
					files, _ := job["files"].([]any)
					fmt.Fprintf(out, "✓  %s  (%d files)\n", job.label(), len(files))
				} else {
					ok = false
					msg := job.str("error")
					if msg == "" {
						msg = job.str("status")
					}
					fmt.Fprintf(out, "✗  %s: %s\n", job.label(), msg)
				}
			}
		}
	}
	return ok, nil
}

func say(out io.Writer, msg string) {
	fmt.Fprintf(out, "%s  %s\n", time.Now().Format("15:04"), msg)
}

// patient: Call, waiting out a server that is down (a deploy takes ~40 s, a reboot minutes).
func patient(server, path string, body any, out io.Writer) (map[string]any, error) {
	down := false
	for {
		answer, err := Call(server, path, body)
		if err == nil || !unreachable(err) {
			return answer, err
		}
		if !down {
			say(out, fmt.Sprintf("…  can't reach %s (%s); trying every minute", server, reason(err)))
			down = true
		}
		Sleep(time.Minute)
	}
}

// finished: the job once it's done, or nil if the server forgot it (restarted).
func finished(server, id string, out io.Writer) (Job, error) {
	for {
		Sleep(5 * time.Second)
		answer, err := patient(server, "/api/jobs", nil, out)
		if err != nil {
			return nil, err
		}
		job, found := jobsOf(answer)[id]
		if !found || !active(job) {
			return job, nil
		}
	}
}

func cut(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

// slow: one link at a time with pause between; returns the links that failed.
func slow(server string, links []link, format string, playlist bool, pause time.Duration, out io.Writer) []string {
	var failed []string
	for n, l := range links {
		if n > 0 {
			Sleep(pause)
		}
		say(out, fmt.Sprintf("[%d/%d] %s", n+1, len(links), l.url))
		tries := 0
		for {
			answer, err := patient(server, "/api/download", map[string]any{"url": l.url, "format": format, "playlist": playlist}, out)
			if err != nil {
				say(out, "✗  "+err.Error())
				failed = append(failed, l.url)
				break
			}
			started, _ := answer["job"].(map[string]any)
			job, err := finished(server, Job(started).str("id"), out)
			if err != nil {
				say(out, "✗  "+err.Error())
				failed = append(failed, l.url)
				break
			}
			if job == nil {
				say(out, "…  the server restarted mid-download; starting it again")
				continue
			}
			msg, status := job.str("error"), job.str("status")
			if msg == "" {
				msg = status
			}
			limited := false
			if status == "complete" || status == "error" {
				for _, k := range rateLimited {
					limited = limited || strings.Contains(strings.ToLower(msg), k)
				}
			}
			if limited && tries < LimitTries { // (an album YouTube cut short is "complete" too)
				tries++
				say(out, fmt.Sprintf("…  YouTube is limiting downloads; trying again in an hour (%s)", cut(msg, 100)))
				Sleep(LimitWait)
				continue
			}
			if status == "complete" && !limited {
				items := 0
				if n, ok := job["entry_count"].(float64); ok {
					items = int(n)
				}
				line := fmt.Sprintf("✓  %s  (%d items)", job.label(), items)
				if job.str("error") != "" {
					line += "  ⚠ " + cut(msg, 100)
				}
				say(out, line)
				if l.done != "" {
					if f, err := os.OpenFile(l.done, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
						f.WriteString(l.url + "\n")
						f.Close()
					}
				}
				break
			}
			say(out, "✗  "+msg)
			failed = append(failed, l.url)
			break
		}
	}
	return failed
}

type options struct {
	format         string
	playlist, wait bool
	slow           bool
	pause          float64
	server         string
	sources        []string
}

func parse(argv []string) (*options, error) {
	o := &options{pause: 60, server: DefaultServer}
	if v := os.Getenv("TUBEGRAB_URL"); v != "" {
		o.server = v
	}
	setFormat := func(f string) error {
		if o.format != "" && o.format != f {
			return errors.New("-a/--audio and -v/--video can't go together")
		}
		o.format = f
		return nil
	}
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		value := func(name string) (string, error) {
			if k, v, ok := strings.Cut(a, "="); ok && strings.HasPrefix(k, "--") {
				return v, nil
			}
			if i+1 >= len(argv) {
				return "", fmt.Errorf("%s needs a value", name)
			}
			i++
			return argv[i], nil
		}
		var err error
		switch name, _, _ := strings.Cut(a, "="); {
		case a == "-" || !strings.HasPrefix(a, "-"):
			o.sources = append(o.sources, a)
		case a == "--":
			o.sources = append(o.sources, argv[i+1:]...)
			i = len(argv)
		case a == "-h" || a == "--help":
			return nil, flagHelp
		case a == "--audio":
			err = setFormat("audio")
		case a == "--video":
			err = setFormat("video")
		case a == "--playlist":
			o.playlist = true
		case a == "--wait":
			o.wait = true
		case a == "--slow":
			o.slow = true
		case name == "--pause":
			var v string
			if v, err = value("--pause"); err == nil {
				if o.pause, err = strconv.ParseFloat(v, 64); err != nil {
					err = fmt.Errorf("--pause: not a number: %q", v)
				}
			}
		case name == "--server" || a == "-s":
			o.server, err = value("--server")
		case strings.HasPrefix(a, "--"):
			err = fmt.Errorf("unknown option %s", a)
		default: // short options, maybe combined (-vpw, -shttp://…)
			for k, c := range a[1:] {
				switch c {
				case 'a':
					err = setFormat("audio")
				case 'v':
					err = setFormat("video")
				case 'p':
					o.playlist = true
				case 'w':
					o.wait = true
				case 'h':
					return nil, flagHelp
				case 's':
					if rest := a[2+k:]; rest != "" {
						o.server = rest
					} else {
						o.server, err = value("-s")
					}
				default:
					err = fmt.Errorf("unknown option -%c", c)
				}
				if c == 's' || err != nil {
					break
				}
			}
		}
		if err != nil {
			return nil, err
		}
	}
	if o.format == "" {
		o.format = "audio"
	}
	return o, nil
}

var flagHelp = errors.New("help")

// Main runs grab; stdinTTY says whether stdin is a terminal (no links piped in).
func Main(argv []string, stdin io.Reader, stdinTTY bool, out, errw io.Writer) int {
	o, err := parse(argv)
	if err == flagHelp {
		fmt.Fprint(out, usage)
		return 0
	}
	if err != nil {
		fmt.Fprintf(errw, "%sgrab: error: %v\n", strings.SplitN(usage, "\n", 2)[0]+"\n", err)
		return 2
	}
	if len(o.sources) == 0 && !stdinTTY {
		o.sources = []string{"-"}
	}
	if len(o.sources) == 0 {
		fmt.Fprintf(errw, "%sgrab: error: give a file of links, a link, or pipe links in\n", strings.SplitN(usage, "\n", 2)[0]+"\n")
		return 2
	}
	links, err := readLinks(o.sources, stdin)
	if err != nil {
		fmt.Fprintf(errw, "grab: %v\n", err)
		return 2
	}
	if len(links) == 0 {
		fmt.Fprintln(errw, "grab: no links")
		return 2
	}
	interrupted := make(chan os.Signal, 1)
	signal.Notify(interrupted, os.Interrupt)
	defer signal.Stop(interrupted)

	if o.slow {
		todo := unfinished(links)
		if len(todo) < len(links) {
			say(out, fmt.Sprintf("%d already done, %d to go", len(links)-len(todo), len(todo)))
		}
		if len(todo) == 0 {
			return 0
		}
		done := make(chan []string, 1)
		go func() {
			done <- slow(o.server, todo, o.format, o.playlist, time.Duration(o.pause*float64(time.Second)), out)
		}()
		var failed []string
		select {
		case failed = <-done:
		case <-interrupted:
			fmt.Fprintln(out, "\nstopped (the current download carries on); run it again to go on, finished links are skipped")
			return 130
		}
		line := fmt.Sprintf("%d done", len(todo)-len(failed))
		if len(failed) > 0 {
			line += fmt.Sprintf(", %d failed:", len(failed))
		}
		say(out, line)
		for _, u := range failed {
			fmt.Fprintf(out, "   %s\n", u)
		}
		if len(failed) > 0 {
			return 1
		}
		return 0
	}

	var ids []string
	failed := 0
	for _, l := range links {
		answer, err := Call(o.server, "/api/download", map[string]any{"url": l.url, "format": o.format, "playlist": o.playlist})
		if err != nil && unreachable(err) {
			fmt.Fprintf(errw, "grab: can't reach %s: %s\n", o.server, reason(err))
			return 2
		}
		if err != nil {
			failed++
			fmt.Fprintf(out, "✗  %s: %v\n", l.url, err)
			continue
		}
		job, _ := answer["job"].(map[string]any)
		ids = append(ids, Job(job).str("id"))
		fmt.Fprintf(out, "+  %s\n", l.url)
	}
	line := fmt.Sprintf("%d queued (%s", len(ids), o.format)
	if o.playlist {
		line += ", whole playlists"
	}
	line += ")"
	if failed > 0 {
		line += fmt.Sprintf(", %d refused", failed)
	}
	fmt.Fprintln(out, line)

	if o.wait && len(ids) > 0 {
		type result struct {
			ok  bool
			err error
		}
		done := make(chan result, 1)
		go func() { ok, err := wait(o.server, ids, out); done <- result{ok, err} }()
		select {
		case r := <-done:
			if r.err != nil {
				fmt.Fprintf(errw, "grab: %v\n", r.err)
				return 2
			}
			if !r.ok {
				failed++
			}
		case <-interrupted:
			fmt.Fprintln(out, "\nstopped waiting; the downloads carry on")
			return 130
		}
	}
	if failed > 0 {
		return 1
	}
	return 0
}
