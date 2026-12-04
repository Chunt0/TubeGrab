package jobs

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"tubegrab/internal/events"
	"tubegrab/internal/testlib"
)

// The test binary plays yt-dlp (testlib's fake).
func TestMain(m *testing.M) {
	testlib.FakeYtdlpIfAsked()
	os.Exit(m.Run())
}

func manager(t *testing.T) *Manager {
	t.Helper()
	p := testlib.New(t)
	testlib.FakeYtdlp(t)
	t.Setenv("TUBEGRAB_HOUSEKEEPING", "0")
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

func TestADownloadRunsAndIsReported(t *testing.T) {
	m := manager(t)
	idle := make(chan bool, 1)
	m.Idle = func() { idle <- true }
	job := m.Add("https://fake/v/song0000001", "audio", true)
	if job["status"] != "queued" || job["cancel"] != nil {
		t.Fatalf("new job: %v", job)
	}
	j := waitFor(t, m, job["id"].(string), finished)
	if j["status"] != "complete" || j["title"] != "Artist One - First Song" || fmt.Sprint(j["entry_count"]) != "1" {
		t.Errorf("finished job: %v", j)
	}
	if files := j["files"].([]string); len(files) != 1 || files[0] != "Music/Artist One/Singles/First Song.m4a" {
		t.Errorf("files %v", files)
	}
	select {
	case <-idle: // nothing left downloading: tidy
	case <-time.After(5 * time.Second):
		t.Error("never tidied after the last download")
	}
}

func TestAFailedDownloadSaysWhy(t *testing.T) {
	m := manager(t)
	j := waitFor(t, m, m.Add("https://fake/v/dlfail00001", "audio", true)["id"].(string), finished)
	if j["status"] != "error" || !strings.Contains(j["error"].(string), "HTTP Error 403") {
		t.Errorf("%v", j)
	}
}

func TestCancelStopsARunningAndAQueuedJob(t *testing.T) {
	t.Setenv("TUBEGRAB_PARALLEL", "1")
	m := manager(t)
	running := m.Add("https://fake/v/slow0000001", "audio", true)["id"].(string)
	waitFor(t, m, running, func(j Job) bool { return j["percent"] == 1.0 })
	queued := m.Add("https://fake/v/song0000001", "audio", true)["id"].(string) // waits for the one slot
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
		ids = append(ids, m.Add(fmt.Sprintf("https://fake/v/slow000000%d", i), "audio", true)["id"].(string))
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
	m.Add("https://fake/v/song0000001", "audio", true)
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("no jobs event")
	}
	evs, _, _ := m.Bus.Since(seq)
	if len(evs) == 0 || evs[0].Kind != "jobs" || !strings.Contains(evs[0].Data, "fake/v/song0000001") {
		t.Errorf("%+v", evs)
	}
}
