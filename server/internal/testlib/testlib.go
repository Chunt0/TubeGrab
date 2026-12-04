// Package testlib: a throwaway library for tests (the Go side of tests/conftest.py).
package testlib

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"tubegrab/internal/config"
	"tubegrab/internal/meta"
)

// New: an empty library, offline, with the indexer hooks off.
func New(t *testing.T) *config.Paths {
	t.Helper()
	t.Setenv("TUBEGRAB_DOWNLOADS", t.TempDir())
	t.Setenv("TUBEGRAB_OFFLINE", "1")
	p, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	meta.ForgetLast()
	return p
}

// Add puts an (empty) media file into the library, with an index entry and
// metadata when vid is given.
func Add(t *testing.T, p *config.Paths, rel, vid string, info map[string]any) string {
	t.Helper()
	path := filepath.Join(p.Downloads, filepath.FromSlash(rel))
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if vid != "" {
		meta.IndexSet(p, vid, meta.Kind(path), rel)
		m := map[string]any{"id": vid}
		for k, v := range info {
			m[k] = v
		}
		meta.WriteMeta(p, m, nil)
	}
	return path
}

// Files: every library file outside .meta, by name.
func Files(p *config.Paths) []string {
	var out []string
	filepath.WalkDir(p.Downloads, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		r := meta.Rel(p, path)
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") && path != p.Downloads {
				return filepath.SkipDir
			}
			return nil
		}
		out = append(out, r)
		return nil
	})
	sort.Strings(out)
	return out
}
