package meta

import (
	"os"
	"syscall"
	"testing"

	"tubegrab/internal/config"
)

func TestJSONFilesFollowTheUmask(t *testing.T) {
	old := syscall.Umask(0o002)
	defer syscall.Umask(old)
	t.Setenv("TUBEGRAB_DOWNLOADS", t.TempDir())
	p, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(p.Playlists+".tmp", nil, 0o600) // a leftover from a crash
	if err := WriteJSON(p, p.Playlists, map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if err := WriteMeta(p, map[string]any{"id": "abcdefghijk", "title": "x"}, nil); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{p.Playlists, p.Meta + "/abcdefghijk.json"} {
		st, err := os.Stat(f)
		if err != nil {
			t.Fatal(err)
		}
		if m := st.Mode().Perm(); m != 0o664 {
			t.Errorf("%s is %o", f, m)
		}
	}
}
