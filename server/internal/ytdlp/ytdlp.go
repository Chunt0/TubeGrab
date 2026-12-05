// Package ytdlp runs yt-dlp, the program that fetches from YouTube and other
// sites. It is the one piece not written here: a large project that keeps up
// with the sites weekly. Everything about where things go and what they are
// called is decided in Go; yt-dlp only fetches.
package ytdlp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"tubegrab/internal/config"
	"tubegrab/internal/cookies"
)

// Executable: TUBEGRAB_YTDLP, else yt-dlp on PATH.
func Executable(p *config.Paths) string {
	if x := os.Getenv("TUBEGRAB_YTDLP"); x != "" {
		return x
	}
	return "yt-dlp"
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// Common: the options every run gets: a JavaScript runtime for YouTube's
// player challenges (bun in the image, else deno or node).
func Common(p *config.Paths) []string {
	var args []string
	for _, name := range []string{"bun", "deno", "node"} {
		path, err := exec.LookPath(name)
		if err != nil && name == "bun" {
			if home, _ := os.UserHomeDir(); exists(filepath.Join(home, ".bun", "bin", "bun")) {
				path, err = filepath.Join(home, ".bun", "bin", "bun"), nil
			}
		}
		if err == nil {
			args = append(args, "--js-runtimes", name+":"+path)
			break
		}
	}
	return args
}

// Cmd is a yt-dlp run: an exec.Cmd whose Start, Run and Wait also settle the
// run's cookie jar.
type Cmd struct {
	*exec.Cmd
	done func()
}

func (c *Cmd) finish() {
	if c.done != nil {
		c.done()
		c.done = nil
	}
}

func (c *Cmd) Start() error {
	err := c.Cmd.Start()
	if err != nil {
		c.finish()
	}
	return err
}

func (c *Cmd) Run() error {
	err := c.Cmd.Run()
	c.finish()
	return err
}

func (c *Cmd) Output() ([]byte, error) {
	out, err := c.Cmd.Output()
	c.finish()
	return out, err
}

func (c *Cmd) CombinedOutput() ([]byte, error) {
	out, err := c.Cmd.CombinedOutput()
	c.finish()
	return out, err
}

func (c *Cmd) Wait() error {
	err := c.Cmd.Wait()
	c.finish()
	return err
}

// Command: yt-dlp with the common options, the saved cookies (Settings) and these.
func Command(ctx context.Context, p *config.Paths, args ...string) *Cmd {
	all := append([]string{"--ignore-config", "--no-warnings"}, Common(p)...)
	jar, done := cookieJar(p)
	if jar != "" {
		all = append(all, "--cookies", jar)
	}
	cmd := exec.CommandContext(ctx, Executable(p), append(all, args...)...)
	cmd.Dir = p.Meta
	return &Cmd{Cmd: cmd, done: done}
}

var jarMu sync.Mutex

// cookieJar: the run's own copy of the saved cookies. yt-dlp writes its jar
// back when it exits (YouTube rotates cookies, and the newer ones last
// longer); that is kept only if the saved cookies weren't replaced or removed
// meanwhile, so a running download never undoes a change made in Settings.
func cookieJar(p *config.Paths) (string, func()) {
	saved, err := os.ReadFile(p.Cookies)
	if err != nil || len(saved) == 0 {
		return "", nil
	}
	f, err := os.CreateTemp(p.Meta, ".cookies-run-*") // (0600, like the saved ones)
	if err != nil {
		return "", nil
	}
	_, werr := f.Write(saved)
	if f.Close() != nil || werr != nil {
		os.Remove(f.Name())
		return "", nil
	}
	return f.Name(), func() {
		defer os.Remove(f.Name())
		jarMu.Lock()
		defer jarMu.Unlock()
		now, err := os.ReadFile(p.Cookies)
		if err != nil || !bytes.Equal(now, saved) {
			return
		}
		after, err := os.ReadFile(f.Name())
		if err != nil || len(after) == 0 || bytes.Equal(after, saved) {
			return
		}
		cookies.WriteFile(p.Cookies, after)
	}
}

// JSON runs yt-dlp with these options (which should print one JSON document,
// e.g. -J) and decodes it. The error carries yt-dlp's last ERROR line.
func JSON(ctx context.Context, p *config.Paths, args ...string) (map[string]any, error) {
	cmd := Command(ctx, p, args...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	runErr := cmd.Run()
	info := map[string]any{}
	dec := json.NewDecoder(&out)
	dec.UseNumber()
	if err := dec.Decode(&info); err != nil || info == nil {
		if msg := LastError(errb.String()); msg != "" {
			return nil, fmt.Errorf("%s", msg)
		}
		if runErr != nil {
			return nil, runErr
		}
		return nil, fmt.Errorf("yt-dlp printed no metadata")
	}
	return info, nil
}

// LastError: yt-dlp's last "ERROR: …" line, without the prefix ("" if none).
func LastError(stderr string) string {
	last := ""
	for _, line := range strings.Split(stderr, "\n") {
		if l := strings.TrimSpace(line); strings.HasPrefix(l, "ERROR:") {
			last = strings.TrimSpace(strings.TrimPrefix(l, "ERROR:"))
		}
	}
	return last
}
