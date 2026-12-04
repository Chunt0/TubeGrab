package config

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// The container runs with umask 002 so the library stays group-writable over
// SMB: what the server creates must follow the umask, as Python's files did.
func TestFilesFollowTheUmask(t *testing.T) {
	old := syscall.Umask(0o002)
	defer syscall.Umask(old)
	t.Setenv("TUBEGRAB_DOWNLOADS", filepath.Join(t.TempDir(), "lib"))
	p, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	mode := func(path string) os.FileMode {
		st, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return st.Mode().Perm()
	}
	if m := mode(p.Meta); m != 0o775 {
		t.Errorf(".meta is %o", m)
	}
	f, err := CreateTemp(p.Meta, ".*.jpg")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if m := mode(f.Name()); m != 0o664 {
		t.Errorf("a temp file kept as a cache is %o", m)
	}
	if err := p.MetaLock.Lock(); err != nil {
		t.Fatal(err)
	}
	p.MetaLock.Unlock()
	if m := mode(filepath.Join(p.Meta, ".meta.lock")); m != 0o664 {
		t.Errorf("the lock file is %o", m)
	}
}
