package jobs

import (
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"tubegrab/internal/config"
	"tubegrab/internal/events"
)

// The test binary plays the Python worker when FAKE_WORKER is set (TUBEGRAB_PYTHON
// points at it, so "python -m tubegrab.worker" runs this instead).
func TestMain(m *testing.M) {
	if mode := os.Getenv("FAKE_WORKER"); mode != "" {
		fakeWorker(mode)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func fakeWorker(mode string) {
	var req map[string]any
	json.NewDecoder(os.Stdin).Decode(&req)
	url, _ := req["url"].(string)
	say := func(v any) { b, _ := json.Marshal(v); fmt.Println(string(b)) }
	if strings.Contains(url, "crash") {
		fmt.Println("Traceback (most recent call last): …") // not a report: logged
		os.Exit(3)
	}
	if strings.Contains(url, "slow") {
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, syscall.SIGTERM)
		say(map[string]any{"job": map[string]any{"status": "downloading", "percent": 1.5}})
		<-stop
		say(map[string]any{"job": map[string]any{"status": "cancelled"}})
		return
	}
	file := filepath.Join(os.Getenv("TUBEGRAB_DOWNLOADS"), "Music", "A", "Singles", "Song.m4a")
	os.MkdirAll(filepath.Dir(file), 0o755)
	os.WriteFile(file, nil, 0o644)
	say(map[string]any{"job": map[string]any{"status": "downloading", "percent": 50.0, "title": "Song"}})
	say(map[string]any{"file": file})
	say(map[string]any{"file": file + ".part"}) // gone by the end: not listed
	say(map[string]any{"job": map[string]any{"status": "complete", "percent": 100.0, "entry_count": 1,
		"finished_at": "2026-12-04T00:00:00+00:00", "error": nil}})
}

func manager(t *testing.T) *Manager {
	t.Helper()
	t.Setenv("TUBEGRAB_DOWNLOADS", t.TempDir())
	t.Setenv("TUBEGRAB_PYTHON", os.Args[0])
	t.Setenv("FAKE_WORKER", "1")
	p, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	return New(p, events.New())
}

func waitFor(t *testing.T, m *Manager, id string, done func(Job) bool) Job {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		for _, j := range m.List() {
			if j["id"] == id && done(j) {
				return j
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("job %s never got there: %v", id, m.List())
	return nil
}

func finished(j Job) bool { return final[j["status"].(string)] }

func TestADownloadFollowsItsWorkersReports(t *testing.T) {
	m := manager(t)
	idle := make(chan bool, 1)
	m.Idle = func() { idle <- true }
	job := m.Add("https://youtu.be/abc", "audio", true)
	if job["status"] != "queued" || job["cancel"] != nil {
		t.Fatalf("new job: %v", job)
	}
	j := waitFor(t, m, job["id"].(string), finished)
	if j["status"] != "complete" || j["title"] != "Song" || fmt.Sprint(j["entry_count"]) != "1" {
		t.Errorf("finished job: %v", j)
	}
	if files := j["files"].([]string); len(files) != 1 || files[0] != "Music/A/Singles/Song.m4a" {
		t.Errorf("files %v", files)
	}
	select {
	case <-idle: // nothing left downloading: tidy
	case <-time.After(5 * time.Second):
		t.Error("never tidied after the last download")
	}
}

func TestAWorkerThatDiesFailsItsJob(t *testing.T) {
	m := manager(t)
	j := waitFor(t, m, m.Add("https://youtu.be/crash", "audio", true)["id"].(string), finished)
	if j["status"] != "error" || !strings.Contains(j["error"].(string), "exit code 3") {
		t.Errorf("%v", j)
	}
}

func TestCancelStopsARunningWorkerAndAQueuedJob(t *testing.T) {
	t.Setenv("TUBEGRAB_PARALLEL", "1")
	m := manager(t)
	running := m.Add("https://youtu.be/slow", "audio", true)["id"].(string)
	waitFor(t, m, running, func(j Job) bool { return j["status"] == "downloading" })
	queued := m.Add("https://youtu.be/abc", "audio", true)["id"].(string) // waits for the one slot
	if !m.Busy() {
		t.Error("not busy with a download running")
	}
	if !m.Cancel(queued) || !m.Cancel(running) || m.Cancel("nope") {
		t.Fatal("cancel answers")
	}
	if j := waitFor(t, m, queued, finished); j["status"] != "cancelled" {
		t.Errorf("queued: %v", j)
	}
	if j := waitFor(t, m, running, finished); j["status"] != "cancelled" {
		t.Errorf("running: %v", j)
	}
}

func TestOnlyTwoRunAtOnce(t *testing.T) {
	m := manager(t)
	var ids []string
	for i := 0; i < 3; i++ {
		ids = append(ids, m.Add(fmt.Sprintf("https://youtu.be/slow%d", i), "audio", true)["id"].(string))
	}
	count := func(status string) int {
		n := 0
		for _, j := range m.List() {
			if j["status"] == status {
				n++
			}
		}
		return n
	}
	deadline := time.Now().Add(10 * time.Second)
	for count("downloading") < 2 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond) // (time for a third to start, if it wrongly could)
	if d, q := count("downloading"), count("queued"); d != 2 || q != 1 {
		t.Errorf("%d downloading and %d queued, want 2 and 1", d, q)
	}
	for _, id := range ids {
		m.Cancel(id)
	}
	for _, id := range ids {
		waitFor(t, m, id, finished)
	}
}

func TestOnlyTheNewest50FinishedAreKept(t *testing.T) {
	m := manager(t)
	for i := 0; i < KeepFinished+5; i++ {
		id := fmt.Sprintf("old%03d", i)
		m.jobs[id] = Job{"id": id, "status": "complete", "files": []string{}, "created_at": "x",
			"finished_at": fmt.Sprintf("2026-01-01T00:00:%02d", i)}
	}
	m.jobs["live"] = Job{"id": "live", "status": "downloading", "files": []string{}, "created_at": "y", "finished_at": nil}
	m.forgetOld()
	if _, ok := m.jobs["old004"]; ok || len(m.jobs) != KeepFinished+1 {
		t.Errorf("%d jobs kept", len(m.jobs))
	}
	if _, ok := m.jobs["live"]; !ok {
		t.Error("a running job was forgotten")
	}
}

func TestStatusReachesTheEventStream(t *testing.T) {
	m := manager(t)
	stop := make(chan struct{})
	defer close(stop)
	go m.Publish(stop)
	_, seq, changed := m.Bus.Since(1 << 62)
	m.Add("https://youtu.be/abc", "audio", true)
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("no jobs event")
	}
	evs, _, _ := m.Bus.Since(seq)
	if len(evs) == 0 || evs[0].Kind != "jobs" || !strings.Contains(evs[0].Data, "youtu.be/abc") {
		t.Errorf("%+v", evs)
	}
}
