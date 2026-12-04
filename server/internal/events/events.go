// Package events: the change notifications every client watches (/api/events).
// A library version that bumps when anything shown changes, progress patches
// (all of them matter) and download status (only the latest).
package events

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sync"
)

// Event is one notification: its kind ("lib", "progress", "jobs") and JSON text.
type Event struct {
	Seq  int64
	Kind string
	Data string
}

const keepProgress = 200

type Bus struct {
	mu      sync.Mutex
	seq     int64
	last    map[string]Event // the latest event of each kind but progress
	prog    []Event          // recent progress patches
	lib     int64
	boot    string
	changed chan struct{} // closed (and replaced) on every event
}

func New() *Bus {
	b := make([]byte, 3)
	rand.Read(b)
	return &Bus{last: map[string]Event{}, boot: hex.EncodeToString(b), changed: make(chan struct{})}
}

// Publish sends data (marshalled to JSON) as an event of this kind.
func (b *Bus) Publish(kind string, data any) {
	j, _ := json.Marshal(data)
	b.PublishRaw(kind, string(j))
}

// PublishRaw: payload is the event's JSON text.
func (b *Bus) PublishRaw(kind, payload string) {
	b.mu.Lock()
	b.seq++
	e := Event{b.seq, kind, payload}
	if kind == "progress" {
		b.prog = append(b.prog, e)
		if len(b.prog) > keepProgress {
			b.prog = b.prog[len(b.prog)-keepProgress:]
		}
	} else {
		b.last[kind] = e
	}
	close(b.changed)
	b.changed = make(chan struct{})
	b.mu.Unlock()
}

// LibBump: something clients show changed; they re-check what they have
// (ETags make unchanged answers free).
func (b *Bus) LibBump() {
	b.mu.Lock()
	b.lib++
	v := b.lib
	b.mu.Unlock()
	b.Publish("lib", map[string]string{"v": b.libTag(v)})
}

// Lib is the library version, for caches keyed on it.
func (b *Bus) Lib() int64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.lib
}

// LibTag: the version as clients see it ("<boot>-<n>": a restart is a change too).
func (b *Bus) LibTag() string { return b.libTag(b.Lib()) }

func (b *Bus) libTag(v int64) string { return fmt.Sprintf("%s-%d", b.boot, v) }

// Since: the events after seq (in order), the newest seq, and a channel that
// closes when the next event arrives.
func (b *Bus) Since(seq int64) ([]Event, int64, <-chan struct{}) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []Event
	for _, e := range b.last {
		if e.Seq > seq {
			out = append(out, e)
		}
	}
	for _, e := range b.prog {
		if e.Seq > seq {
			out = append(out, e)
		}
	}
	sortBySeq(out)
	return out, b.seq, b.changed
}

func sortBySeq(es []Event) {
	for i := 1; i < len(es); i++ {
		for j := i; j > 0 && es[j].Seq < es[j-1].Seq; j-- {
			es[j], es[j-1] = es[j-1], es[j]
		}
	}
}
