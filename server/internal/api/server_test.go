package api

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tubegrab/internal/config"
	"tubegrab/internal/db"
	"tubegrab/internal/events"
)

func server(t *testing.T, built bool) (*Server, *config.Paths) {
	t.Helper()
	base := t.TempDir()
	t.Setenv("TUBEGRAB_BASE", base)
	t.Setenv("TUBEGRAB_DOWNLOADS", t.TempDir())
	p, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if built {
		os.MkdirAll(filepath.Join(p.WebDist, "assets"), 0o755)
		os.WriteFile(filepath.Join(p.WebDist, "index.html"), []byte("<!doctype html><title>TubeGrab</title>"), 0o644)
		os.WriteFile(filepath.Join(p.WebDist, "assets", "app-1a2b.js"), []byte(strings.Repeat("console.log(1);", 200)), 0o644)
		os.WriteFile(filepath.Join(p.WebDist, "sw.js"), []byte("self.addEventListener('fetch', () => {})"), 0o644)
	}
	d, err := db.Open(p.DB)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := db.Init(d, p); err != nil {
		t.Fatal(err)
	}
	return New(p, d, events.New()), p
}

func get(s http.Handler, path string, hdr ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", path, nil)
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, r)
	return w
}

func TestUnknownPagesGetTheApp(t *testing.T) {
	s, _ := server(t, true)
	for _, path := range []string{"/", "/library/music", "/p/b55c990482"} {
		w := get(s, path)
		if w.Code != 200 || !strings.Contains(w.Body.String(), "<title>TubeGrab</title>") {
			t.Errorf("%s: %d %q", path, w.Code, w.Body.String())
		}
		if cc := w.Header().Get("Cache-Control"); cc != "no-cache" {
			t.Errorf("%s: Cache-Control %q; a new build must show on the next load", path, cc)
		}
	}
}

func TestBuiltFilesAndTheirCaching(t *testing.T) {
	s, _ := server(t, true)
	w := get(s, "/assets/app-1a2b.js")
	if w.Code != 200 || w.Header().Get("Cache-Control") != "public, max-age=31536000" {
		t.Errorf("asset: %d %q", w.Code, w.Header().Get("Cache-Control"))
	}
	w = get(s, "/sw.js")
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-cache" || !strings.Contains(w.Body.String(), "addEventListener") {
		t.Errorf("service worker: %d %q", w.Code, w.Header().Get("Cache-Control"))
	}
}

func TestAPIPathsNeverGetTheApp(t *testing.T) {
	s, _ := server(t, true)
	for _, path := range []string{"/api/nope", "/media/x.mp4", "/thumb/x", "/playlist-cover/x", "/collection-cover/x", "/api"} {
		w := get(s, path)
		if w.Code != 404 || !strings.HasPrefix(w.Body.String(), `{"error":`) || strings.Contains(w.Body.String(), "<title>") {
			t.Errorf("%s: %d %q", path, w.Code, w.Body.String())
		}
	}
}

func TestNoFileOutsideTheBuildIsServed(t *testing.T) {
	s, p := server(t, true)
	os.WriteFile(filepath.Join(p.Base, "secret.txt"), []byte("TOP-SECRET-CONTENT"), 0o644)
	for _, path := range []string{"/../secret.txt", "/assets/../../secret.txt", "/%2e%2e/secret.txt"} {
		w := get(s, path)
		if w.Code == http.StatusTemporaryRedirect || w.Code == http.StatusMovedPermanently {
			w = get(s, w.Header().Get("Location")) // follow the clean-path redirect
		}
		if strings.Contains(w.Body.String(), "TOP-SECRET-CONTENT") {
			t.Errorf("%s served a file outside web/dist: %d %q", path, w.Code, w.Body.String())
		}
	}
}

func TestBeforeTheUIIsBuilt(t *testing.T) {
	s, _ := server(t, false)
	w := get(s, "/")
	if w.Code != 503 || !strings.Contains(w.Body.String(), "bun run build") {
		t.Errorf("%d %q", w.Code, w.Body.String())
	}
}

func TestTextIsCompressedForClientsThatAcceptIt(t *testing.T) {
	s, _ := server(t, true)
	w := get(s, "/assets/app-1a2b.js", "Accept-Encoding", "gzip, br")
	if w.Header().Get("Content-Encoding") != "gzip" || w.Header().Get("Vary") != "Accept-Encoding" {
		t.Fatalf("not compressed: %v", w.Header())
	}
	zr, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(zr)
	if !bytes.Equal(body, bytes.Repeat([]byte("console.log(1);"), 200)) {
		t.Error("the unzipped body differs")
	}
	if w := get(s, "/assets/app-1a2b.js"); w.Header().Get("Content-Encoding") != "" {
		t.Error("compressed for a client that didn't ask")
	}
	if w := get(s, "/", "Accept-Encoding", "gzip"); w.Header().Get("Content-Encoding") != "" {
		t.Error("compressed a body under 1 KB")
	}
}

// The site is reachable from the internet: no file outside the library, however
// its name is encoded.
func TestEncodedPathsOutsideTheLibraryAreRefused(t *testing.T) {
	s, p := server(t, true)
	os.WriteFile(filepath.Join(filepath.Dir(p.Downloads), "secret"), []byte("root:x:0:0"), 0o644)
	os.WriteFile(filepath.Join(p.Meta, "index.json"), []byte(`{"x": "y"}`), 0o644)
	for _, url := range []string{"/media/..%2F..%2Fetc%2Fpasswd", "/media/..%2Fsecret", "/media/.meta/index.json",
		"/thumb/..%2Fsecret", "/api/watch/..%2F..%2Fetc%2Fpasswd", "/api/lyrics/..%2Fsecret", "/api/transcript/.meta%2Findex.json"} {
		w := get(s, url)
		if w.Code != 404 && w.Code != 400 {
			t.Errorf("%s: %d", url, w.Code)
		}
		if b := w.Body.String(); strings.Contains(b, "root:") || strings.Contains(b, `"x"`) {
			t.Errorf("%s served %q", url, b)
		}
	}
}
