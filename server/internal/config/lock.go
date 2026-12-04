package config

import (
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

// SharedLock guards a set of .meta files across processes (a second server on
// the same library, a one-off -index-to run): a mutex for this process's
// goroutines plus a flock of .meta/<name>. It is not re-entrant: take it once,
// at the outermost call.
type SharedLock struct {
	path string
	mu   sync.Mutex
	f    *os.File
}

func NewSharedLock(meta, name string) *SharedLock {
	return &SharedLock{path: filepath.Join(meta, name)}
}

func (l *SharedLock) Lock() error {
	l.mu.Lock()
	f, err := os.OpenFile(l.path, os.O_RDWR|os.O_CREATE, FileMode)
	if err == nil {
		err = flock(f, syscall.LOCK_EX)
		if err != nil {
			f.Close()
		}
	}
	if err != nil {
		l.mu.Unlock()
		return err
	}
	l.f = f
	return nil
}

func (l *SharedLock) Unlock() {
	f := l.f
	l.f = nil
	flock(f, syscall.LOCK_UN)
	f.Close()
	l.mu.Unlock()
}

// Path of the lock file (MusicBrainz's lock keeps its last request time in its mtime).
func (l *SharedLock) Path() string { return l.path }

func flock(f *os.File, how int) error {
	for {
		err := syscall.Flock(int(f.Fd()), how)
		if err != syscall.EINTR {
			return err
		}
	}
}
