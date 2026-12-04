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

	"tubegrab/internal/config"
)

// Executable: TUBEGRAB_YTDLP, else the checkout's .venv (development), else yt-dlp on PATH.
func Executable(p *config.Paths) string {
	if x := os.Getenv("TUBEGRAB_YTDLP"); x != "" {
		return x
	}
	if venv := filepath.Join(p.Base, ".venv", "bin", "yt-dlp"); exists(venv) {
		return venv
	}
	return "yt-dlp"
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// Common: the options every run gets: a JavaScript runtime for YouTube's
// player challenges (bun in the image, else deno or node) and the cookies file
// when there is one.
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
	if exists(p.Cookies) {
		args = append(args, "--cookies", p.Cookies)
	}
	return args
}

// Command: yt-dlp with the common options and these.
func Command(ctx context.Context, p *config.Paths, args ...string) *exec.Cmd {
	all := append([]string{"--ignore-config", "--no-warnings"}, Common(p)...)
	cmd := exec.CommandContext(ctx, Executable(p), append(all, args...)...)
	cmd.Dir = p.Meta
	return cmd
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
