package maintenance

import (
	"os"
	"testing"

	"tubegrab/internal/config"
)

// TestTidyALibrary tidies the library at TIDY_LIB (only when given): the Go
// half of a comparison with tubegrab/maintenance.py on a twin copy.
func TestTidyALibrary(t *testing.T) {
	lib := os.Getenv("TIDY_LIB")
	if lib == "" {
		t.Skip("TIDY_LIB not set")
	}
	t.Setenv("TUBEGRAB_DOWNLOADS", lib)
	t.Setenv("TUBEGRAB_OFFLINE", "1")
	p, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	TidyMusic(p)
}
