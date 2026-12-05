package ytdlp

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"tubegrab/internal/config"
)

// The test binary plays yt-dlp: it prints the cookie file it was given and,
// like yt-dlp, writes its jar back to it.
func TestMain(m *testing.M) {
	if os.Getenv("FAKE_JAR") != "" {
		args := os.Args[1:]
		if i := slices.Index(args, "--cookies"); i >= 0 {
			os.Stdout.WriteString(args[i+1])
			os.WriteFile(args[i+1], []byte(os.Getenv("FAKE_JAR")), 0o600)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func setup(t *testing.T) *config.Paths {
	t.Setenv("TUBEGRAB_DOWNLOADS", t.TempDir())
	t.Setenv("TUBEGRAB_YTDLP", os.Args[0])
	t.Setenv("FAKE_JAR", "rotated")
	p, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestEachRunGetsItsOwnCookieJar(t *testing.T) {
	p := setup(t)
	os.WriteFile(p.Cookies, []byte("saved"), 0o600)
	cmd := Command(context.Background(), p, "-J", "x")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	jar := string(out)
	if jar == p.Cookies || filepath.Dir(jar) != p.Meta {
		t.Errorf("yt-dlp got %s", jar)
	}
	if _, err := os.Stat(jar); !os.IsNotExist(err) {
		t.Error("the run's jar was left behind")
	}
	if b, _ := os.ReadFile(p.Cookies); string(b) != "rotated" { // what yt-dlp wrote back is kept
		t.Errorf("saved cookies: %q", b)
	}
}

func TestARunningDownloadNeverUndoesNewCookies(t *testing.T) {
	p := setup(t)
	os.WriteFile(p.Cookies, []byte("old"), 0o600)
	cmd := Command(context.Background(), p, "-J", "x")
	if err := cmd.Cmd.Run(); err != nil { // the run ends…
		t.Fatal(err)
	}
	os.WriteFile(p.Cookies, []byte("new from Settings"), 0o600) // …new cookies saved before it is settled
	cmd.finish()
	if b, _ := os.ReadFile(p.Cookies); string(b) != "new from Settings" {
		t.Errorf("saved cookies: %q", b)
	}
	// removed meanwhile: they stay removed
	os.WriteFile(p.Cookies, []byte("old"), 0o600)
	cmd = Command(context.Background(), p, "-J", "x")
	cmd.Cmd.Run()
	os.Remove(p.Cookies)
	cmd.finish()
	if _, err := os.Stat(p.Cookies); !os.IsNotExist(err) {
		t.Error("removed cookies came back")
	}
}

func TestNoCookiesNoOption(t *testing.T) {
	p := setup(t)
	if slices.Contains(Command(context.Background(), p, "-J", "x").Args, "--cookies") {
		t.Error("--cookies without saved cookies")
	}
}
