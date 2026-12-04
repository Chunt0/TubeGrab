package internal

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Each package imports only from packages above it on the map in doc.go.
func TestLayers(t *testing.T) {
	dirs, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		me := d.Name()
		pos := slices.Index(Layers, me)
		if pos < 0 {
			t.Errorf("package %s is missing from the map in doc.go", me)
			continue
		}
		files, _ := filepath.Glob(filepath.Join(me, "*.go"))
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") { // (tests may use any package; Go forbids cycles)
				continue
			}
			af, err := parser.ParseFile(token.NewFileSet(), f, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range af.Imports {
				dep, ok := strings.CutPrefix(strings.Trim(imp.Path.Value, `"`), "tubegrab/internal/")
				if !ok || dep == me {
					continue
				}
				if i := slices.Index(Layers, dep); i < 0 || i > pos {
					t.Errorf("%s imports %s, which is not above it on the map", f, dep)
				}
			}
		}
	}
}
