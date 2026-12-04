// Package python runs the Python helpers: tubegrab.worker (one download) and
// tubegrab.tools (reorganising by the filing rules). Each is a child process
// that reads one JSON request and writes JSON lines; this package applies the
// lines every helper sends (index changes, library bumps) and hands the rest to
// the caller.
package python

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"tubegrab/internal/config"
	"tubegrab/internal/meta"
)

// Executable: TUBEGRAB_PYTHON, else the checkout's .venv, else python3.
func Executable(p *config.Paths) string {
	if py := os.Getenv("TUBEGRAB_PYTHON"); py != "" {
		return py
	}
	if venv := filepath.Join(p.Base, ".venv", "bin", "python"); fileExists(venv) {
		return venv
	}
	return "python3"
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// Proc is one running helper.
type Proc struct {
	cmd *exec.Cmd
	out *bufio.Reader
}

// Start runs `python -m <module>` with the request on its stdin.
func Start(p *config.Paths, module string, req any) (*Proc, error) {
	cmd := exec.Command(Executable(p), "-m", module)
	cmd.Dir = p.Base
	cmd.Env = os.Environ()
	cmd.Stderr = os.Stderr // its prints and ffmpeg's: the server's log
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	b, _ := json.Marshal(req)
	go func() {
		in.Write(b)
		in.Close()
	}()
	return &Proc{cmd: cmd, out: bufio.NewReaderSize(out, 1<<20)}, nil
}

// Next: the next message the caller handles, after applying the ones every
// helper sends ("kick", "lib"). io.EOF when the helper is done.
func (h *Proc) Next() (map[string]json.RawMessage, error) {
	for {
		line, err := h.out.ReadBytes('\n')
		if len(line) == 0 && err != nil {
			return nil, io.EOF
		}
		var msg map[string]json.RawMessage
		if json.Unmarshal(line, &msg) != nil {
			log.Printf("python helper: %s", strings.TrimSpace(string(line)))
			continue
		}
		if k, ok := msg["kick"]; ok {
			c := meta.Change{Walk: true}
			json.Unmarshal(k, &c)
			meta.ForgetLast() // it wrote index.json / folders.json: compare with the files from now on
			meta.MetaChanged(c)
			delete(msg, "kick")
		}
		if _, ok := msg["lib"]; ok {
			meta.LibBump()
			delete(msg, "lib")
		}
		if len(msg) > 0 {
			return msg, nil
		}
	}
}

// Wait for the helper to exit; an error says how it stopped if it failed.
func (h *Proc) Wait() error {
	if err := h.cmd.Wait(); err != nil {
		return fmt.Errorf("python helper: %w", err)
	}
	return nil
}

// Signal the helper (SIGTERM cancels a download).
func (h *Proc) Signal(sig os.Signal) error { return h.cmd.Process.Signal(sig) }

// Run sends one request to a helper and returns every message it handed back.
func Run(p *config.Paths, module string, req any) ([]map[string]json.RawMessage, error) {
	h, err := Start(p, module, req)
	if err != nil {
		return nil, err
	}
	var out []map[string]json.RawMessage
	for {
		msg, err := h.Next()
		if err != nil {
			break
		}
		out = append(out, msg)
	}
	return out, h.Wait()
}
