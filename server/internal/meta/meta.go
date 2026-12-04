// Package meta: the .meta store (JSON files beside the library).
package meta

import (
	"encoding/json"
	"os"
)

// ReadJSON decodes path into v; a missing or broken file leaves v as it was
// (the caller's default), as tubegrab.meta._read_json does.
func ReadJSON(path string, v any) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	_ = json.Unmarshal(b, v)
}

// Progress: resume positions and watched flags, {ref: {pos, watched}}.
type Progress map[string]struct {
	Pos     float64 `json:"pos"`
	Watched bool    `json:"watched"`
}

// Plays: how often and when each item was played, {ref: {n, last}}.
type Plays map[string]struct {
	N    int    `json:"n"`
	Last string `json:"last"`
}

func ReadProgress(path string) Progress {
	p := Progress{}
	ReadJSON(path, &p)
	return p
}

func ReadPlays(path string) Plays {
	p := Plays{}
	ReadJSON(path, &p)
	return p
}
