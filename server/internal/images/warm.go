package images

import (
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"tubegrab/internal/config"
)

var warming sync.Mutex

// Warm makes grid-sized copies and a placeholder colour for every thumbnail
// that has none yet, ahead of time (at a low priority).
func Warm(p *config.Paths, d *sql.DB, libBump func()) {
	if !warming.TryLock() {
		return
	}
	defer warming.Unlock()
	rows, err := d.Query("SELECT f.name, f.tv FROM files f LEFT JOIN colors k ON k.tv=f.tv WHERE k.tv IS NULL GROUP BY f.tv")
	if err != nil {
		return
	}
	type todo struct{ name, tv string }
	var list []todo
	for rows.Next() {
		var t todo
		rows.Scan(&t.name, &t.tv)
		list = append(list, t)
	}
	rows.Close()
	done := 0
	for _, t := range list {
		path := filepath.Join(p.Downloads, filepath.FromSlash(t.name))
		if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
			continue
		}
		var color any
		if src := Thumb(p, path, false); src != "" {
			if c := smallColor(p, src); c != "" {
				color = c
			}
		}
		d.Exec("INSERT OR REPLACE INTO colors VALUES(?,?)", t.tv, color)
		done++
		if done%200 == 0 {
			libBump()
		}
	}
	for _, dir := range []string{p.Covers, p.PLCovers} {
		covers, _ := filepath.Glob(filepath.Join(dir, "*.jpg"))
		for _, c := range covers {
			Small(p, c)
		}
	}
	if done > 0 {
		libBump()
	}
}

// smallColor makes the grid-sized copy (as Small) and returns the picture's
// average colour, "#rrggbb", from the same ffmpeg run; "" if unknown.
func smallColor(p *config.Paths, src string) string {
	st, err := os.Stat(src)
	if err != nil {
		return ""
	}
	if st.Size() < smallMin {
		return imageColor(src)
	}
	out := filepath.Join(p.Small, hash(fmt.Sprintf("%s|%d|%d", src, st.ModTime().UnixNano(), st.Size()))[:20]+".jpg")
	if exists(out) {
		return imageColor(out)
	}
	slots <- struct{}{}
	defer func() { <-slots }()
	if exists(out) {
		return imageColor(out)
	}
	tmp, err := config.CreateTemp(p.Small, ".*.jpg")
	if err != nil {
		return imageColor(src)
	}
	tmp.Close()
	rgb, err := lowPriority(20*time.Second, "-i", src, "-frames:v", "1", "-vf", fmt.Sprintf("scale='min(%d,iw)':-2", SmallW),
		"-q:v", "5", "-y", tmp.Name(),
		"-frames:v", "1", "-vf", "scale=1:1:flags=area", "-f", "rawvideo", "-pix_fmt", "rgb24", "pipe:1")
	if s, serr := os.Stat(tmp.Name()); err != nil || serr != nil || s.Size() == 0 || os.Rename(tmp.Name(), out) != nil {
		os.Remove(tmp.Name())
		return imageColor(src)
	}
	if len(rgb) >= 3 {
		return "#" + hex.EncodeToString(rgb[:3])
	}
	return imageColor(out)
}

// imageColor: a picture's average colour, as #rrggbb ("" if ffmpeg can't read it).
func imageColor(img string) string {
	out, err := lowPriority(15*time.Second, "-i", img, "-frames:v", "1", "-vf", "scale=1:1:flags=area",
		"-f", "rawvideo", "-pix_fmt", "rgb24", "pipe:1")
	if err != nil || len(out) < 3 {
		return ""
	}
	return "#" + hex.EncodeToString(out[:3])
}

// lowPriority runs ffmpeg niced (background work must not slow what you're
// watching on the NAS) and returns what it wrote to stdout.
func lowPriority(timeout time.Duration, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ffmpeg", append([]string{"-hide_banner", "-loglevel", "error"}, args...)...)
	var out limitedBuffer
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	syscall.Setpriority(syscall.PRIO_PROCESS, cmd.Process.Pid, 15)
	err := cmd.Wait()
	return out.b, err
}

type limitedBuffer struct{ b []byte }

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if len(l.b) < 1<<16 {
		l.b = append(l.b, p...)
	}
	return len(p), nil
}
