// Package config: paths, file types and download formats, from the environment
// (TUBEGRAB_DOWNLOADS, TUBEGRAB_PORT…).
package config

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Paths of one library. Load() makes the folders.
type Paths struct {
	Base      string // the checkout / /app: web/dist, static/
	Downloads string // everything TubeGrab writes (a NAS share in Docker)
	Meta      string // Downloads/.meta
	Index     string // "<video id>:<kind>" → library path
	Folders   string // collection path → {title, url, covers…}
	Thumbs    string // ffmpeg poster-frame cache (fallback)
	Small     string // grid-sized copies of thumbnails and covers
	Playlists string // the user's own playlists (references, not copies)
	Notes     string // notes on songs, {ref: text}, shown in the player's Notes tab
	PLCovers  string // uploaded playlist pictures
	Covers    string // uploaded album / collection pictures
	Favorites string
	Dislikes  string
	Plays     string // {ref: {n, last}}
	Progress  string // resume positions + watched flags
	WebDist   string // the built React UI
	Cookies   string
	DB        string // the SQLite index

	// MetaLock guards every read-modify-write of the .meta JSON files.
	MetaLock *SharedLock
	// AlbumsLock guards albums.json; MBLock paces MusicBrainz (its file's mtime is
	// the last request); TidyLock: one reorganisation of the library at a time.
	AlbumsLock, MBLock, TidyLock *SharedLock
}

// Load reads TUBEGRAB_DOWNLOADS, TUBEGRAB_BASE and TUBEGRAB_COOKIES.
func Load() (*Paths, error) {
	base := os.Getenv("TUBEGRAB_BASE")
	if base == "" {
		var err error
		if base, err = os.Getwd(); err != nil {
			return nil, err
		}
	}
	dl := os.Getenv("TUBEGRAB_DOWNLOADS")
	if dl == "" {
		dl = filepath.Join(base, "downloads")
	}
	dl, err := filepath.Abs(dl)
	if err != nil {
		return nil, err
	}
	if r, err := filepath.EvalSymlinks(dl); err == nil {
		dl = r
	}
	meta := filepath.Join(dl, ".meta")
	cookies := os.Getenv("TUBEGRAB_COOKIES")
	if cookies == "" {
		cookies = filepath.Join(meta, "cookies.txt") // (set in Settings; kept with the library)
	}
	p := &Paths{
		Base: base, Downloads: dl, Meta: meta,
		Index:      filepath.Join(meta, "index.json"),
		Folders:    filepath.Join(meta, "folders.json"),
		Thumbs:     filepath.Join(meta, "thumbs"),
		Small:      filepath.Join(meta, "thumbs", "sm"),
		Playlists:  filepath.Join(meta, "playlists.json"),
		Notes:      filepath.Join(meta, "notes.json"),
		PLCovers:   filepath.Join(meta, "playlists"),
		Covers:     filepath.Join(meta, "covers"),
		Favorites:  filepath.Join(meta, "favorites.json"),
		Dislikes:   filepath.Join(meta, "dislikes.json"),
		Plays:      filepath.Join(meta, "plays.json"),
		Progress:   filepath.Join(meta, "progress.json"),
		WebDist:    filepath.Join(base, "web", "dist"),
		Cookies:    cookies,
		DB:         filepath.Join(meta, "library.db"),
		MetaLock:   NewSharedLock(meta, ".meta.lock"),
		AlbumsLock: NewSharedLock(meta, ".albums.lock"),
		MBLock:     NewSharedLock(meta, ".musicbrainz.lock"),
		TidyLock:   NewSharedLock(meta, ".tidy.lock"),
	}
	for _, d := range []string{p.Downloads, p.Meta, p.Thumbs, p.PLCovers, p.Covers, p.Small} {
		if err := os.MkdirAll(d, DirMode); err != nil {
			return nil, err
		}
	}
	return p, nil
}

// Offline: TUBEGRAB_OFFLINE=1 (checks and tests) keeps MusicBrainz, LRCLIB and
// the Cover Art Archive from being asked.
func Offline() bool { return os.Getenv("TUBEGRAB_OFFLINE") == "1" }

// Port the server listens on (TUBEGRAB_PORT, default 8765) and its host.
func Addr() string {
	host, port := os.Getenv("TUBEGRAB_HOST"), os.Getenv("TUBEGRAB_PORT")
	if host == "" {
		host = "0.0.0.0"
	}
	if port == "" {
		port = "8765"
	}
	return host + ":" + port
}

var (
	VideoExts  = set(".mp4", ".mkv", ".webm", ".m4v", ".mov", ".avi")
	AudioExts  = set(".mp3", ".m4a", ".opus", ".ogg", ".wav", ".flac")
	ThumbExts  = []string{".jpg", ".webp", ".png", ".jpeg"}
	Sections   = []string{"Music", "Videos", "Playlists"}
	IDRe       = regexp.MustCompile(`\[([A-Za-z0-9_-]{11})\]$`) // legacy "Title [id].ext" names
	IndexPfxRe = regexp.MustCompile(`^(\d{1,3}) - `)
	YearRe     = regexp.MustCompile(`\s\((\d{4})\)$`)
)

const Singles = "Singles"

// IsMedia: a file the library shows (by extension).
func IsMedia(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return VideoExts[ext] || AudioExts[ext]
}

func set(xs ...string) map[string]bool {
	m := make(map[string]bool, len(xs))
	for _, x := range xs {
		m[x] = true
	}
	return m
}

// File and folder modes: the umask decides (the container's 002 keeps the
// library group-writable over SMB, as it was when Python wrote it).
const (
	FileMode os.FileMode = 0o666
	DirMode  os.FileMode = 0o777
)

// CreateTemp is os.CreateTemp with the umask's mode instead of 0600: for
// files that are renamed into place and kept.
func CreateTemp(dir, pattern string) (*os.File, error) {
	prefix, suffix, _ := strings.Cut(pattern, "*")
	for i := 0; i < 100; i++ {
		b := make([]byte, 6)
		rand.Read(b)
		name := filepath.Join(dir, prefix+hex.EncodeToString(b)+suffix)
		f, err := os.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL, FileMode)
		if os.IsExist(err) {
			continue
		}
		return f, err
	}
	return nil, &os.PathError{Op: "createtemp", Path: filepath.Join(dir, pattern), Err: os.ErrExist}
}
