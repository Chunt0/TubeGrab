package events

import (
	"fmt"
	"strings"
	"testing"
)

func TestSinceGivesNewEventsInOrderAndOnlyTheLatestOfAKind(t *testing.T) {
	b := New()
	_, start, _ := b.Since(1 << 62)
	b.PublishRaw("jobs", `[1]`)
	b.PublishRaw("progress", `{"a":1}`)
	b.PublishRaw("jobs", `[2]`) // replaces [1]: only the latest download status matters
	b.PublishRaw("progress", `{"a":2}`)
	got, seq, _ := b.Since(start)
	var kinds []string
	for _, e := range got {
		kinds = append(kinds, e.Kind+e.Data)
	}
	if want := `progress{"a":1} jobs[2] progress{"a":2}`; strings.Join(kinds, " ") != want {
		t.Errorf("got %v, want %s", kinds, want)
	}
	if again, _, _ := b.Since(seq); len(again) != 0 {
		t.Errorf("events seen twice: %v", again)
	}
}

func TestProgressKeepsTheLast200(t *testing.T) {
	b := New()
	for i := 0; i < 250; i++ {
		b.PublishRaw("progress", fmt.Sprint(i))
	}
	got, _, _ := b.Since(0)
	if len(got) != keepProgress || got[0].Data != "50" {
		t.Errorf("%d kept, first %q", len(got), got[0].Data)
	}
}

func TestTheChannelClosesOnTheNextEvent(t *testing.T) {
	b := New()
	_, _, changed := b.Since(0)
	select {
	case <-changed:
		t.Fatal("closed before any event")
	default:
	}
	b.LibBump()
	<-changed
	if got, _, _ := b.Since(0); len(got) != 1 || got[0].Kind != "lib" || !strings.Contains(got[0].Data, b.LibTag()) {
		t.Errorf("lib event: %+v (tag %s)", got, b.LibTag())
	}
}
