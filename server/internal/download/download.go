// Package download: one download job, start to end. yt-dlp (the program)
// only fetches: what an entry is, where it goes, its tags, cover and lyrics,
// and whether you already have it are decided here. A port of
// tubegrab/worker.py, which drove yt-dlp's Python library.
package download

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"tubegrab/internal/albums"
	"tubegrab/internal/config"
	"tubegrab/internal/images"
	"tubegrab/internal/lyrics"
	"tubegrab/internal/maintenance"
	"tubegrab/internal/meta"
	"tubegrab/internal/naming"
	"tubegrab/internal/playlists"
	"tubegrab/internal/tags"
	"tubegrab/internal/ytdlp"
)

// Formats: video is always 720p, AV1/VP9 preferred (yt-dlp's codec preference
// within the cap picks the most space-efficient stream); audio is YouTube's
// AAC stream, kept as it is.
var Formats = map[string]string{
	"video": "bv[height<=720][tbr<=?2500]+ba/bv[height<=720]+ba/b[height<=720]/b",
	"audio": "bestaudio[ext=m4a]/bestaudio/best",
}

// SponsorBlock: sponsor reads, "like & subscribe" and self-promotion are cut
// out (the community database is sent a hashed id prefix only).
const SponsorBlock = "sponsor,selfpromo,interaction"

// Job is what to download.
type Job struct {
	ID, URL, Format string
	Playlist        bool
}

// Report receives the job's progress (fields of its record) and the files it filed.
type Report struct {
	Update func(fields map[string]any)
	File   func(path string)
}

// Env: what a job needs from the server.
type Env struct {
	P       *config.Paths
	DB      *sql.DB
	Indexed func() bool // the library index is current (look things up there, not by walking)
}

type run struct {
	Env
	job    Job
	rep    Report
	audio  bool
	files  []string
	plans  map[string]naming.Plan
	last   string // the last error yt-dlp gave (a track it couldn't get)
	lyrics []<-chan struct{}
	sent   time.Time // the last progress update
}

// ErrCancelled: the job was cancelled.
var ErrCancelled = errors.New("cancelled")

// Run downloads a job, reporting as it goes; its outcome is the last update
// (status complete, error or cancelled).
func Run(ctx context.Context, env Env, job Job, rep Report) {
	r := &run{Env: env, job: job, rep: rep, audio: job.Format == "audio", plans: map[string]naming.Plan{}}
	status, err := r.do(ctx)
	for _, done := range r.lyrics { // lyrics are looked up while the rest downloads; wait for the last ones
		<-done
	}
	switch {
	case ctx.Err() != nil:
		rep.Update(map[string]any{"status": "cancelled", "finished_at": meta.Now()})
	case err != nil:
		rep.Update(map[string]any{"status": "error", "error": err.Error(), "finished_at": meta.Now()})
	default:
		status["status"], status["finished_at"] = "complete", meta.Now()
		rep.Update(status)
	}
}

func (r *run) do(ctx context.Context) (map[string]any, error) {
	args := []string{"-J", "--flat-playlist"}
	if !r.job.Playlist {
		args = append(args, "--no-playlist")
	}
	top, err := ytdlp.JSON(ctx, r.P, append(args, r.job.URL)...)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ErrCancelled
		}
		return nil, err
	}
	var album *naming.Album
	isPlaylist := meta.Str(top["_type"]) == "playlist"
	var entries []map[string]any
	if isPlaylist {
		list, _ := top["entries"].([]any)
		for i, e := range list {
			em, ok := e.(map[string]any)
			if !ok {
				continue
			}
			em["__index"] = i + 1
			entries = append(entries, em)
		}
		if r.audio && r.job.Playlist && !naming.IsAlbumPlaylist(naming.Info{"playlist_id": top["id"]}) {
			var es []albums.Entry
			for _, e := range entries {
				es = append(es, albums.Entry{ID: meta.Str(e["id"]), Title: meta.Str(e["title"])})
			}
			album = albums.Identify(r.P, meta.Str(top["id"]), meta.Str(top["title"]), es, meta.Str(top["webpage_url"]))
		}
	} else {
		entries = []map[string]any{top}
	}
	r.rep.Update(map[string]any{"status": "downloading", "title": meta.Or(top["title"], r.job.URL)})
	done := 0
	for n, e := range entries {
		if ctx.Err() != nil {
			return nil, ErrCancelled
		}
		info := e
		if isPlaylist { // a flat entry: its full metadata, with the playlist it came in
			u := meta.Str(meta.Or(e["url"], e["webpage_url"], e["id"]))
			full, err := ytdlp.JSON(ctx, r.P, "-J", "--no-playlist", u)
			if err != nil {
				if ctx.Err() != nil {
					return nil, ErrCancelled
				}
				r.last = err.Error()
				continue
			}
			info = full
			info["playlist_id"], info["playlist_title"], info["playlist"] = top["id"], top["title"], top["title"]
			info["playlist_index"], info["playlist_webpage_url"] = e["__index"], top["webpage_url"]
			info["playlist_count"], info["n_entries"] = len(entries), len(entries)
		}
		if err := r.entry(ctx, info, n+1, len(entries), album); err != nil {
			if ctx.Err() != nil {
				return nil, ErrCancelled
			}
			r.last = err.Error()
			continue
		}
		done++
	}
	if done == 0 {
		if r.last != "" {
			return nil, errors.New(r.last)
		}
		return nil, errors.New("Nothing was downloaded — check the URL.")
	}
	mixed := false
	for _, pl := range r.plans {
		mixed = mixed || (pl.Mixed != nil && *pl.Mixed)
	}
	if mixed && isPlaylist {
		r.mirrorPlaylist(top)
	}
	if album != nil {
		seen := map[string]bool{}
		for _, pl := range r.plans {
			if k := filepath.ToSlash(filepath.Dir(pl.Rel)); pl.Section == "Music" && !seen[k] {
				seen[k] = true
				albums.Cover(r.P, k, album)
			}
		}
	}
	var errField any
	if r.last != "" {
		errField = r.last // a track that failed (bin/grab retries one YouTube rate-limited)
	}
	return map[string]any{"title": meta.Or(top["title"], r.job.URL), "percent": 100.0, "speed": nil, "eta": nil,
		"current_file": nil, "entry_count": done, "error": errField}, nil
}

// entry files one video: where the plan says, unless it is already in the library.
func (r *run) entry(ctx context.Context, info map[string]any, index, count int, album *naming.Album) error {
	plan := naming.MakePlan(r.P, naming.Info(info), r.audio, r.job.Playlist, album)
	vid := meta.Str(info["id"])
	kind, ext := "video", ".mp4"
	if r.audio {
		kind, ext = "audio", ".m4a"
	}
	rel := meta.Unique(r.P, plan.Rel, ext, vid)
	r.plans[vid] = plan
	meta.NoteFolder(r.P, filepath.ToSlash(filepath.Dir(rel)), plan.CollectionTitle, plan.CollectionURL)
	for k, v := range plan.Tags { // music gets its tags from the plan (album, track number, album artist…)
		if v != nil {
			info[k] = v // ("track" becomes the title tag)
		}
	}
	if meta.Truthy(plan.Tags["release_year"]) {
		info["meta_date"] = plan.Tags["release_year"] // the date tag is the release year
	}
	if existing := r.findExisting(vid, kind); vid != "" && existing != "" {
		final := r.maybeMove(existing, rel, plan)
		meta.WriteMeta(r.P, info, naming.MetaExtra(plan))
		if meta.MetaThumb(r.P, vid) == "" {
			r.thumbnail(ctx, info, plan)
		}
		meta.IndexSet(r.P, vid, kind, meta.Rel(r.P, final))
		r.file(final)
		return nil
	}
	final, after, err := r.fetch(ctx, info, rel, index, count)
	if err != nil {
		return err
	}
	if after != nil {
		for k, v := range plan.Tags { // (yt-dlp's own fields after its post-processing, the plan's on top)
			if v != nil {
				after[k] = v
			}
		}
		info = after
	}
	if plan.Section == "Music" {
		cover := filepath.Join(r.P.Meta, vid+".jpg")
		if _, err := os.Stat(cover); err == nil {
			images.CropSquare(cover)
		} else {
			cover = ""
		}
		if chosen := meta.ChosenCover(r.P, final); chosen != "" {
			cover = chosen // the album cover you chose
		}
		t := plan.Tags
		tags.Write(final, map[string]any{"title": t["track"], "artist": t["artist"], "albumartist": t["album_artist"],
			"album": t["album"], "tracknumber": t["track_number"], "date": t["release_year"]}, cover)
	}
	meta.WriteMeta(r.P, info, naming.MetaExtra(plan))
	meta.IndexSet(r.P, vid, meta.Kind(final), meta.Rel(r.P, final))
	r.file(final)
	if plan.Section == "Music" {
		r.lyrics = append(r.lyrics, lyrics.FetchLater(r.P, final))
	}
	return nil
}

func (r *run) file(path string) {
	r.files = append(r.files, path)
	r.rep.File(path)
}

// fetch downloads one entry to rel (+ the format's extension) and returns the
// file and yt-dlp's final metadata (chapters after the SponsorBlock cut…).
func (r *run) fetch(ctx context.Context, info map[string]any, rel string, index, count int) (string, map[string]any, error) {
	tmp, err := os.CreateTemp(r.P.Meta, ".info-*.json")
	if err != nil {
		return "", nil, err
	}
	defer os.Remove(tmp.Name())
	json.NewEncoder(tmp).Encode(info)
	tmp.Close()
	after := tmp.Name() + ".after"
	defer os.Remove(after)
	out := strings.ReplaceAll(filepath.Join(r.P.Downloads, filepath.FromSlash(rel)), "%", "%%") + ".%(ext)s"
	args := []string{"--load-info-json", tmp.Name(), "-f", Formats[r.job.Format], "-S", "res,fps,vcodec,proto",
		"-o", out, "-o", "thumbnail:" + filepath.Join(r.P.Meta, "%(id)s.%(ext)s"),
		"-o", "subtitle:" + filepath.Join(r.P.Meta, "%(id)s.%(ext)s"),
		"--write-thumbnail", "-N", "4", "-R", "5", "--newline", "--progress-template", "download:TGPROGRESS %(progress)j",
		"--print-to-file", "after_move:%()j", after}
	if r.audio {
		// remuxed to .m4a (transcoded to AAC only if it wasn't already); tags from the info
		args = append(args, "--convert-thumbnails", "jpg", "-x", "--audio-format", "m4a", "--embed-metadata")
	} else {
		args = append(args, "--merge-output-format", "mp4", "--embed-chapters")
		args = append(args, maintenance.SubOptions()...)
	}
	err = r.ytdlp(ctx, append(args, "--sponsorblock-remove", SponsorBlock), index, count)
	if err != nil && ctx.Err() == nil && strings.Contains(strings.ToLower(err.Error()), "sponsorblock") {
		// SponsorBlock unreachable: keep the video uncut rather than fail it
		err = r.ytdlp(ctx, args, index, count)
	}
	if err != nil {
		return "", nil, err
	}
	var final map[string]any
	if b, err := os.ReadFile(after); err == nil {
		final = map[string]any{}
		meta.DecodeInto(b, &final)
	}
	path := meta.Str(final["filepath"])
	ext := ".mp4"
	if r.audio {
		ext = ".m4a"
	}
	if path == "" || !fileExists(path) {
		path = filepath.Join(r.P.Downloads, filepath.FromSlash(rel)) + ext
	}
	if !fileExists(path) {
		return "", nil, fmt.Errorf("yt-dlp finished without %s", filepath.Base(path))
	}
	return path, final, nil
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

// ytdlp runs one download, turning its progress lines into job updates.
func (r *run) ytdlp(ctx context.Context, args []string, index, count int) error {
	cmd := ytdlp.Command(context.Background(), r.P, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} // (cancel stops ffmpeg too)
	stdout, _ := cmd.StdoutPipe()
	var stderr strings.Builder
	var mu sync.Mutex
	cmd.Stderr = writerFunc(func(b []byte) { mu.Lock(); stderr.Write(b); mu.Unlock() })
	if err := cmd.Start(); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) })
	defer stop()
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 1<<16), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		raw, ok := strings.CutPrefix(line, "TGPROGRESS ")
		if !ok {
			continue
		}
		var pr map[string]any
		if json.Unmarshal([]byte(raw), &pr) != nil || pr["status"] != "downloading" {
			continue
		}
		r.progress(pr, index, count)
	}
	err := cmd.Wait()
	if ctx.Err() != nil {
		return ErrCancelled
	}
	if err != nil {
		mu.Lock()
		msg := ytdlp.LastError(stderr.String())
		mu.Unlock()
		if msg == "" {
			msg = err.Error()
		}
		return errors.New(msg)
	}
	return nil
}

type writerFunc func([]byte)

func (f writerFunc) Write(b []byte) (int, error) { f(b); return len(b), nil }

// progress: percent, speed and ETA for the job record, as the Python hook gave them.
func (r *run) progress(pr map[string]any, index, count int) {
	if time.Since(r.sent) < 500*time.Millisecond { // (yt-dlp reports many times a second)
		return
	}
	r.sent = time.Now()
	total := pr["total_bytes"]
	if !meta.Truthy(total) {
		total = pr["total_bytes_estimate"]
	}
	done, _ := pr["downloaded_bytes"].(float64)
	fields := map[string]any{"status": "downloading", "downloaded": done, "total": total, "speed": pr["speed"],
		"eta": pr["eta"], "current_file": nilIfEmpty(filepath.Base(meta.Str(pr["filename"]))), "playlist_index": index,
		"playlist_count": count}
	if t, ok := total.(float64); ok && t > 0 {
		fields["percent"] = round1(done / t * 100)
	} else if fi, ok := pr["fragment_index"].(float64); ok { // fragmented downloads may not know the total size
		if fc, _ := pr["fragment_count"].(float64); fc > 0 {
			fields["percent"] = round1(fi / fc * 100)
		}
	} else {
		fields["percent"] = nil
	}
	r.rep.Update(fields)
}

func round1(x float64) float64 {
	return float64(int64(x*10+0.5)) / 10
}

func nilIfEmpty(s string) any {
	if s == "" || s == "." {
		return nil
	}
	return s
}

// thumbnail: a video's thumbnail into .meta (squared for music), when a file
// already in the library has none.
func (r *run) thumbnail(ctx context.Context, info map[string]any, plan naming.Plan) {
	tmp, err := os.CreateTemp(r.P.Meta, ".info-*.json")
	if err != nil {
		return
	}
	defer os.Remove(tmp.Name())
	json.NewEncoder(tmp).Encode(info)
	tmp.Close()
	args := []string{"--load-info-json", tmp.Name(), "--skip-download", "--write-thumbnail",
		"-o", "thumbnail:" + filepath.Join(r.P.Meta, "%(id)s.%(ext)s")}
	if plan.Section == "Music" {
		args = append(args, "--convert-thumbnails", "jpg")
	}
	if ytdlp.Command(ctx, r.P, args...).Run() == nil && plan.Section == "Music" {
		if t := meta.MetaThumb(r.P, meta.Str(info["id"])); t != "" {
			images.CropSquare(t)
		}
	}
}

// findExisting: the library file of this video (kind audio or video), if it is already there.
func (r *run) findExisting(vid, kind string) string {
	if vid == "" {
		return ""
	}
	if rel := meta.Index(r.P)[vid+":"+kind]; rel != "" {
		if f := filepath.Join(r.P.Downloads, filepath.FromSlash(rel)); fileExists(f) {
			return f
		}
	}
	if r.Indexed != nil && r.Indexed() && r.DB != nil {
		// legacy "Title [id].ext" names: the index read their ids from the names
		rows, err := r.DB.Query("SELECT name FROM files WHERE vid=? AND kind=?", vid, kind)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var name string
				rows.Scan(&name)
				if f := filepath.Join(r.P.Downloads, filepath.FromSlash(name)); fileExists(f) {
					return f
				}
			}
		}
		return ""
	}
	for _, f := range meta.Media(r.P) { // (no index yet: look through the folders)
		stem := strings.TrimSuffix(filepath.Base(f), filepath.Ext(f))
		if m := config.IDRe.FindStringSubmatch(stem); m != nil && m[1] == vid && meta.Kind(f) == kind {
			return f
		}
	}
	return ""
}

// maybeMove pulls a loose copy into the album or playlist being grabbed.
func (r *run) maybeMove(existing, rel string, plan naming.Plan) string {
	cur := meta.Rel(r.P, existing)
	dest := filepath.Join(r.P.Downloads, filepath.FromSlash(rel)) + filepath.Ext(existing)
	if existing == dest || fileExists(dest) || meta.MetaFor(r.P, meta.VideoID(r.P, existing, nil))["placed"] == "user" {
		return existing // (you moved it there yourself: it stays)
	}
	section := strings.Split(cur, "/")[0]
	legacy := true
	for _, s := range config.Sections {
		legacy = legacy && section != s
	}
	var ok bool
	switch plan.Section {
	case "Music": // a loose single slots into its numbered album position
		ok = meta.Truthy(plan.Tags["track_number"]) && (legacy || (section == "Music" && !config.IndexPfxRe.MatchString(filepath.Base(existing))))
	case "Playlists":
		ok = legacy || section == "Videos" // never pull tracks out of albums
	default:
		ok = legacy
	}
	if !ok {
		return existing
	}
	os.MkdirAll(filepath.Dir(dest), 0o755)
	if os.Rename(existing, dest) != nil {
		return existing
	}
	meta.PruneEmptyDirs(r.P, filepath.Dir(existing))
	meta.IndexMove(r.P, cur, meta.Rel(r.P, dest))
	if plan.Section == "Music" {
		t := plan.Tags
		tags.Retag(dest, map[string]any{"title": t["track"], "album": t["album"], "albumartist": t["album_artist"],
			"tracknumber": t["track_number"], "date": t["release_year"]})
	}
	return dest
}

// mirrorPlaylist: songs from a mixed YouTube playlist were filed into their
// albums; the playlist itself is kept as one of your playlists (same name and
// order; downloaded again, what's new is added and your order kept).
func (r *run) mirrorPlaylist(top map[string]any) {
	var names []any
	seen := map[string]bool{}
	for _, f := range r.files {
		if fileExists(f) && config.IsMedia(f) {
			if n := meta.Rel(r.P, f); !seen[n] {
				seen[n] = true
				names = append(names, n)
			}
		}
	}
	refs, ok := playlists.Refs(r.P, names)
	source := meta.Str(meta.Or(top["id"], top["webpage_url"]))
	if !ok || len(refs) == 0 || source == "" {
		return
	}
	if r.P.MetaLock.Lock() != nil {
		return
	}
	defer r.P.MetaLock.Unlock()
	b, _ := os.ReadFile(r.P.Playlists)
	pls := meta.DecodeObject(b)
	if len(b) == 0 {
		pls = meta.Ordered{}
	}
	for _, m := range pls {
		var pl map[string]any
		meta.DecodeInto(m.Raw, &pl)
		if meta.Str(pl["source"]) != source {
			continue
		}
		items, _ := pl["items"].([]any)
		have := map[string]bool{}
		for _, it := range items {
			have[meta.Str(it)] = true
		}
		for _, ref := range refs {
			if !have[ref] {
				items = append(items, ref)
			}
		}
		pl["items"], pl["updated"] = items, meta.Now()
		meta.WriteJSON(r.P, r.P.Playlists, pls.Set(m.Key, pl))
		return
	}
	title := []rune(meta.Str(meta.Or(top["title"], "Playlist")))
	pl := map[string]any{"title": string(title[:min(120, len(title))]), "description": "", "items": refs, "cover": nil,
		"created": meta.Now(), "updated": meta.Now(), "source": source}
	meta.WriteJSON(r.P, r.P.Playlists, pls.Set(meta.NewID(10), pl))
}
