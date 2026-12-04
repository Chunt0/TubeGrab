// Package jobs: downloads. The queue (two at a time), the jobs (package
// download runs each), and the download status clients see.
package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"tubegrab/internal/config"
	"tubegrab/internal/download"
	"tubegrab/internal/events"
	"tubegrab/internal/meta"
)

// Job is a download's record as clients see it (plus "cancel"), with whatever
// fields the worker reports.
type Job map[string]any

const KeepFinished = 50 // the list goes to every open page once a second while something downloads

var final = map[string]bool{"complete": true, "error": true, "cancelled": true}

type Manager struct {
	P     *config.Paths
	Bus   *events.Bus
	DB    *sql.DB
	Ready func() bool // the library index (DB) is current: a job can look things up in it
	Idle  func()      // after the last download: tidy the library

	mu      sync.Mutex
	jobs    map[string]Job
	stops   map[string]context.CancelFunc
	cancels map[string]chan struct{}
	slots   chan struct{}
	dirty   chan struct{}
}

// New: TUBEGRAB_PARALLEL downloads at a time (default 2; more isn't faster on a
// small NAS: they share one CPU and one link).
func New(p *config.Paths, bus *events.Bus) *Manager {
	n := 2
	if v := os.Getenv("TUBEGRAB_PARALLEL"); v != "" {
		n, _ = strconv.Atoi(v)
	}
	return &Manager{P: p, Bus: bus, Ready: func() bool { return true }, Idle: func() {}, jobs: map[string]Job{},
		stops: map[string]context.CancelFunc{}, cancels: map[string]chan struct{}{}, slots: make(chan struct{}, max(1, n)),
		dirty: make(chan struct{}, 1)}
}

// Add queues a download and returns its record.
func (m *Manager) Add(url, format string, playlist bool) Job {
	id := meta.NewID(12)
	job := Job{"id": id, "url": url, "format": format, "playlist": playlist, "status": "queued", "title": nil,
		"error": nil, "percent": nil, "speed": nil, "eta": nil, "downloaded": 0, "total": nil, "current_file": nil,
		"playlist_index": nil, "playlist_count": nil, "entry_count": nil, "files": []string{},
		"created_at": meta.Now(), "finished_at": nil, "cancel": false}
	m.forgetOld()
	m.mu.Lock()
	m.jobs[id] = job
	m.cancels[id] = make(chan struct{})
	out := m.public(job)
	m.mu.Unlock()
	m.markDirty()
	go m.run(id, url, format, playlist)
	return out
}

// Cancel stops a queued or running job; false if there is no such job.
func (m *Manager) Cancel(id string) bool {
	m.mu.Lock()
	job, ok := m.jobs[id]
	if !ok {
		m.mu.Unlock()
		return false
	}
	var stop context.CancelFunc
	if s := job["status"]; s == "queued" || s == "downloading" {
		if job["cancel"] != true {
			job["cancel"] = true
			close(m.cancels[id])
		}
		stop = m.stops[id]
	}
	m.mu.Unlock()
	if stop != nil {
		stop() // (stops yt-dlp)
	}
	return true
}

// Busy: a download is queued or running.
func (m *Manager) Busy() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, j := range m.jobs {
		if s := j["status"]; s == "queued" || s == "downloading" {
			return true
		}
	}
	return false
}

func (m *Manager) update(id string, fields map[string]any) {
	m.mu.Lock()
	for k, v := range fields {
		if k != "files" && k != "cancel" && k != "id" {
			m.jobs[id][k] = v
		}
	}
	m.mu.Unlock()
	m.markDirty()
	if s, _ := fields["status"].(string); final[s] {
		meta.MetaChanged(meta.Change{Walk: true}) // a finished job: look for what it filed
	}
}

func (m *Manager) addFile(id, path string) {
	meta.MetaChanged(meta.Change{Walk: true})
	m.markDirty()
	m.mu.Lock()
	defer m.mu.Unlock()
	files := m.jobs[id]["files"].([]string)
	for _, f := range files {
		if f == path {
			return
		}
	}
	m.jobs[id]["files"] = append(files, path)
}

func (m *Manager) run(id, url, format string, playlist bool) {
	m.mu.Lock()
	cancel := m.cancels[id]
	m.mu.Unlock()
	select {
	case m.slots <- struct{}{}:
	case <-cancel:
		m.update(id, map[string]any{"status": "cancelled", "finished_at": meta.Now()})
		return
	}
	func() {
		defer func() { <-m.slots }()
		m.runSlot(id, url, format, playlist)
	}()
	m.idleCheck()
}

// runSlot runs the job (yt-dlp fetches, package download files what it gets).
func (m *Manager) runSlot(id, url, format string, playlist bool) {
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	m.mu.Lock()
	m.stops[id] = stop
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.stops, id)
		m.mu.Unlock()
	}()
	if m.cancelled(id) {
		m.update(id, map[string]any{"status": "cancelled", "finished_at": meta.Now()})
		return
	}
	defer func() { // a bug in one job fails that job, not the server
		if err := recover(); err != nil {
			log.Printf("[jobs] %s: %v\n%s", url, err, debug.Stack())
			m.update(id, map[string]any{"status": "error", "finished_at": meta.Now(),
				"error": fmt.Sprintf("The download stopped unexpectedly: %v", err)})
		}
	}()
	download.Run(ctx, download.Env{P: m.P, DB: m.DB, Indexed: m.Ready},
		download.Job{ID: id, URL: url, Format: format, Playlist: playlist},
		download.Report{Update: func(f map[string]any) { m.update(id, f) }, File: func(p string) { m.addFile(id, p) }})
}

func (m *Manager) cancelled(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.jobs[id]["cancel"] == true
}

// idleCheck tidies the music library once no download is writing into it.
func (m *Manager) idleCheck() {
	m.mu.Lock()
	for _, j := range m.jobs {
		switch j["status"] {
		case "queued", "running", "downloading", "processing":
			m.mu.Unlock()
			return
		}
	}
	m.mu.Unlock()
	m.Idle()
}

// forgetOld keeps only the newest finished jobs.
func (m *Manager) forgetOld() {
	m.mu.Lock()
	defer m.mu.Unlock()
	var done []Job
	for _, j := range m.jobs {
		if s, _ := j["finished_at"].(string); s != "" {
			done = append(done, j)
		}
	}
	sort.SliceStable(done, func(i, k int) bool { return done[i]["finished_at"].(string) < done[k]["finished_at"].(string) })
	for _, j := range done[:max(0, len(done)-KeepFinished)] {
		id := j["id"].(string)
		delete(m.jobs, id)
		delete(m.cancels, id)
	}
}

// public: a job as clients see it; its files that still exist, by library name.
func (m *Manager) public(j Job) Job {
	out := Job{}
	for k, v := range j {
		if k != "cancel" {
			out[k] = v
		}
	}
	files := []string{}
	for _, f := range j["files"].([]string) {
		if _, err := os.Stat(f); err != nil { // intermediate streams yt-dlp already removed, or moved
			continue
		}
		if r, err := filepath.Rel(m.P.Downloads, f); err == nil && !strings.HasPrefix(r, "..") {
			files = append(files, filepath.ToSlash(r))
		} else {
			files = append(files, filepath.Base(f))
		}
	}
	out["files"] = files
	return out
}

// List: every job, newest first.
func (m *Manager) List() []Job {
	m.mu.Lock()
	out := make([]Job, 0, len(m.jobs))
	for _, j := range m.jobs {
		out = append(out, m.public(j))
	}
	m.mu.Unlock()
	sort.SliceStable(out, func(i, k int) bool {
		return out[i]["created_at"].(string) > out[k]["created_at"].(string)
	})
	return out
}

// Payload: the list as the JSON text /api/events sends.
func (m *Manager) Payload() string {
	b, _ := json.Marshal(m.List())
	return string(b)
}

func (m *Manager) markDirty() {
	select {
	case m.dirty <- struct{}{}:
	default:
	}
}

// Publish sends download status to every open page whenever it changes, at most
// once a second (progress changes many times a second). Runs until stop closes.
func (m *Manager) Publish(stop <-chan struct{}) {
	for {
		select {
		case <-m.dirty:
		case <-stop:
			return
		}
		m.Bus.PublishRaw("jobs", m.Payload())
		select {
		case <-time.After(time.Second):
		case <-stop:
			return
		}
	}
}
