package files

import (
	"encoding/json"
	"reflect"
	"testing"
)

func chapters(t *testing.T, js string) []Chapter {
	t.Helper()
	m := map[string]any{}
	if err := json.Unmarshal([]byte(js), &m); err != nil {
		t.Fatal(err)
	}
	return CleanChapters(m)
}

// Real chapters only, not the single "whole video" one cutting sponsors leaves.
func TestCleanChapters(t *testing.T) {
	if c := chapters(t, `{"title": "T", "chapters": [{"title": "T", "start_time": 0}]}`); c != nil {
		t.Errorf("one chapter: %v", c)
	}
	if c := chapters(t, `{"title": "T", "chapters": [{"title": "T", "start_time": 0}, {"title": "T", "start_time": 9}]}`); c != nil {
		t.Errorf("all named as the video: %v", c)
	}
	got := chapters(t, `{"title": "T", "chapters": [{"title": "Intro", "start_time": 0}, {"title": "Part 1", "start_time": 61.234}]}`)
	if want := []Chapter{{0, "Intro"}, {61.23, "Part 1"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
}
