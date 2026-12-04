// Package maintenance: housekeeping at start-up and after downloads. Migrating
// older layouts, refiling playlist songs into albums, merging artist and album
// spellings, consistent tags, clean track names, and backfilling captions and
// chapters. A port of tubegrab/maintenance.py.
package maintenance

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	"tubegrab/internal/albums"
	"tubegrab/internal/config"
	"tubegrab/internal/images"
	"tubegrab/internal/meta"
	"tubegrab/internal/naming"
	"tubegrab/internal/tags"
	"tubegrab/internal/ytdlp"
)

func rel(p *config.Paths, path string) string { return meta.Rel(p, path) }

func isDir(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func dirs(path string) []string {
	entries, _ := os.ReadDir(path)
	var out []string
	for _, e := range entries {
		if isDir(filepath.Join(path, e.Name())) && !strings.HasPrefix(e.Name(), ".") {
			out = append(out, e.Name())
		}
	}
	return out
}

func audioIn(folder string) []string {
	entries, _ := os.ReadDir(folder)
	var out []string
	for _, e := range entries {
		f := filepath.Join(folder, e.Name())
		if st, err := os.Stat(f); err == nil && st.Mode().IsRegular() && config.IsMedia(e.Name()) && meta.Kind(f) == "audio" {
			out = append(out, f)
		}
	}
	return out
}

func musicTags(t map[string]any) map[string]any {
	return map[string]any{"title": t["track"], "artist": t["artist"], "albumartist": t["album_artist"], "album": t["album"],
		"tracknumber": t["track_number"], "date": t["release_year"]}
}

// coverFromThumb: a song's YouTube thumbnail, squared, embedded as its cover.
func coverFromThumb(p *config.Paths, vid, dest string) {
	if cover := filepath.Join(p.Meta, vid+".jpg"); exists(cover) {
		images.CropSquare(cover)
		tags.EmbedCover(dest, cover)
	}
}

func move(src, dst string) error {
	if err := os.Rename(src, dst); err != nil {
		return err
	}
	return nil
}

// legacy: files not yet in the Music/Videos/Playlists layout.
func legacy(p *config.Paths) []string {
	var out []string
	for _, f := range meta.Media(p) {
		r := rel(p, f)
		top, _, nested := strings.Cut(r, "/")
		known := false
		for _, s := range config.Sections {
			known = known || top == s
		}
		if !known || !nested {
			out = append(out, f)
		}
	}
	return out
}

// MigrateLegacy re-files anything saved with the old layout ("<Folder>/NNN -
// Title [id].ext"), using fresh YouTube metadata plus the playlist context
// recorded then.
func MigrateLegacy(p *config.Paths) {
	files := legacy(p)
	if len(files) == 0 {
		return
	}
	log.Printf("migrating %d file(s) to the Music/Videos/Playlists layout…", len(files))
	oldFolders := meta.Folders(p)
	byPath := meta.IDsByPath(meta.Index(p))
	for _, path := range files {
		stem := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		m := config.IDRe.FindStringSubmatch(stem)
		if m == nil {
			log.Printf("  skip (no video id): %s", rel(p, path))
			continue
		}
		vid, kind := m[1], meta.Kind(path)
		old := meta.MetaFor(p, vid)
		info, err := fetchInfo(p, vid, "--write-thumbnail", "--convert-thumbnails", "jpg",
			"-o", "thumbnail:"+filepath.Join(p.Meta, "%(id)s.%(ext)s"))
		if err != nil { // offline / removed video: keep the old metadata
			log.Printf("  offline metadata for %s: %v", vid, err)
			info = map[string]any{}
			for k, v := range old {
				info[k] = v
			}
		}
		r := rel(p, path)
		top := ""
		if strings.Contains(r, "/") {
			top = strings.Split(r, "/")[0]
		}
		for _, k := range []string{"playlist_id", "playlist_title", "playlist_index"} { // playlist context from the original grab
			if old[k] != nil {
				info[k] = old[k]
			}
		}
		if !meta.Truthy(info["playlist_index"]) {
			if im := config.IndexPfxRe.FindStringSubmatch(filepath.Base(path)); im != nil && meta.Truthy(info["playlist_id"]) {
				n, _ := naming.PyInt(im[1])
				info["playlist_index"] = n
			}
		}
		if meta.Truthy(info["playlist_id"]) && meta.Truthy(oldFolders[top]["url"]) {
			info["playlist_webpage_url"] = oldFolders[top]["url"]
		}
		plan := naming.MakePlan(p, naming.Info(info), kind == "audio", meta.Truthy(info["playlist_id"]), nil)
		ext := strings.ToLower(filepath.Ext(path))
		dr := meta.Unique(p, plan.Rel, ext, vid)
		dest := filepath.Join(p.Downloads, filepath.FromSlash(dr+ext))
		os.MkdirAll(filepath.Dir(dest), config.DirMode)
		if err := move(path, dest); err != nil {
			log.Printf("  couldn't move %s: %v", r, err)
			continue
		}
		meta.PruneEmptyDirs(p, filepath.Dir(path))
		meta.IndexSet(p, vid, kind, rel(p, dest))
		meta.NoteFolder(p, filepath.ToSlash(filepath.Dir(dr)), plan.CollectionTitle, plan.CollectionURL)
		meta.WriteMeta(p, info, naming.MetaExtra(plan))
		if plan.Section == "Music" {
			tags.Retag(dest, musicTags(plan.Tags))
			coverFromThumb(p, vid, dest)
		}
		log.Printf("  %s  →  %s", filepath.Base(path), rel(p, dest))
		_ = byPath
	}
	if p.MetaLock.Lock() == nil { // drop folder records of the old layout
		folders := map[string]map[string]any{}
		meta.ReadJSONNumbers(p.Folders, &folders)
		for k := range folders {
			if !isDir(filepath.Join(p.Downloads, filepath.FromSlash(k))) {
				delete(folders, k)
			}
		}
		meta.WriteJSON(p, p.Folders, folders)
		p.MetaLock.Unlock()
	}
	old, _ := filepath.Glob(filepath.Join(p.Meta, "OLAK5uy_*")) // old playlist cover images
	for _, f := range old {
		os.Remove(f)
	}
}

// fetchInfo: a YouTube video's metadata (and whatever extra the options write).
func fetchInfo(p *config.Paths, vid string, extra ...string) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	args := append([]string{"--no-simulate", "--skip-download", "-J", "--no-playlist"}, extra...)
	return ytdlp.JSON(ctx, p, append(args, "https://www.youtube.com/watch?v="+vid)...)
}

// mergeInto moves a folder's contents into another (or renames it), keeping the
// index and folder records in step; name clashes stay behind for the user to
// look at. Hold the meta lock.
func mergeInto(p *config.Paths, src, dst string, folders map[string]map[string]any) {
	oldKey, newKey := rel(p, src), rel(p, dst)
	if !exists(dst) {
		os.MkdirAll(filepath.Dir(dst), config.DirMode)
		if os.Rename(src, dst) != nil {
			return
		}
		meta.IndexMoveHeld(p, oldKey, newKey)
	} else {
		entries, _ := os.ReadDir(src)
		for _, e := range entries {
			f := filepath.Join(src, e.Name())
			if exists(filepath.Join(dst, e.Name())) {
				if isDir(f) {
					mergeInto(p, f, filepath.Join(dst, e.Name()), folders)
				}
				continue
			}
			if os.Rename(f, filepath.Join(dst, e.Name())) == nil {
				meta.IndexMoveHeld(p, oldKey+"/"+e.Name(), newKey+"/"+e.Name())
			}
		}
		meta.PruneEmptyDirs(p, src)
	}
	var moved []string
	for k := range folders {
		if k == oldKey || strings.HasPrefix(k, oldKey+"/") {
			moved = append(moved, k)
		}
	}
	sort.Strings(moved)
	for _, k := range moved {
		entry := folders[k]
		delete(folders, k)
		nk := newKey + k[len(oldKey):]
		if _, ok := folders[nk]; !ok {
			folders[nk] = entry
		}
	}
	log.Printf("merged %s into %s", oldKey, newKey)
}

func isUpper(s string) bool {
	cased := false
	for _, r := range s {
		if unicode.IsLower(r) || unicode.IsTitle(r) {
			return false
		}
		if unicode.IsUpper(r) {
			cased = true
		}
	}
	return cased
}

func count(dir string) int {
	n := 0
	filepath.WalkDir(dir, func(_ string, _ os.DirEntry, err error) error {
		if err == nil {
			n++
		}
		return nil
	})
	return n - 1
}

// pickArtist: "Melvins" over "MELVINS" (YouTube Music shouts some credits), else the bigger folder.
func pickArtist(names []string, music string) string {
	allUpper := true
	for _, n := range names {
		allUpper = allUpper && isUpper(n)
	}
	sorted := append([]string{}, names...)
	sort.SliceStable(sorted, func(i, j int) bool {
		si, sj := isUpper(sorted[i]) && !allUpper, isUpper(sorted[j]) && !allUpper
		if si != sj {
			return !si
		}
		return count(filepath.Join(music, sorted[i])) > count(filepath.Join(music, sorted[j]))
	})
	return sorted[0]
}

// refilePlaylistAudio moves songs an older version put in Playlists/ (because
// they came from a regular playlist link) into Music/Artist/Album, using what
// YouTube said.
func refilePlaylistAudio(p *config.Paths) {
	root := filepath.Join(p.Downloads, "Playlists")
	if !isDir(root) {
		return
	}
	byPath := meta.IDsByPath(meta.Index(p))
	moved := 0
	found := map[string]*naming.Album{}
	asked := map[string]bool{}
	covers := map[string]*naming.Album{}
	var coverOrder []string
	paths, _ := filepath.Glob(filepath.Join(root, "*", "*"))
	sort.Strings(paths)
	for _, path := range paths {
		if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() || meta.Kind(path) != "audio" || !config.IsMedia(path) {
			continue
		}
		vid := meta.VideoID(p, path, byPath)
		m := meta.MetaFor(p, vid)
		if vid == "" || !meta.Truthy(m["playlist_id"]) || m["placed"] == "user" {
			continue
		}
		var album *naming.Album
		if !meta.Truthy(m["album"]) { // fan uploads: one album after all?
			pl := meta.Str(m["playlist_id"])
			if !asked[pl] {
				asked[pl] = true
				found[pl] = albumOfFolder(p, filepath.Dir(path), pl, byPath)
			}
			if album = found[pl]; album == nil {
				continue
			}
		}
		plan := naming.MakePlan(p, naming.Info(m), true, true, album)
		if plan.Section != "Music" {
			continue
		}
		ext := strings.ToLower(filepath.Ext(path))
		dr := meta.Unique(p, plan.Rel, ext, vid)
		dest := filepath.Join(p.Downloads, filepath.FromSlash(dr+ext))
		os.MkdirAll(filepath.Dir(dest), config.DirMode)
		old := rel(p, path)
		if move(path, dest) != nil {
			continue
		}
		meta.IndexMove(p, old, rel(p, dest))
		meta.NoteFolder(p, filepath.ToSlash(filepath.Dir(dr)), plan.CollectionTitle, plan.CollectionURL)
		meta.WriteMeta(p, map[string]any{"id": vid}, naming.MetaExtra(plan))
		tags.Retag(dest, musicTags(plan.Tags))
		coverFromThumb(p, vid, dest)
		meta.PruneEmptyDirs(p, filepath.Dir(path))
		moved++
		if album != nil {
			k := filepath.ToSlash(filepath.Dir(dr))
			if _, ok := covers[k]; !ok {
				coverOrder = append(coverOrder, k)
			}
			covers[k] = album
		}
	}
	if moved > 0 {
		if p.MetaLock.Lock() == nil {
			meta.ForgetGoneFolders(p)
			p.MetaLock.Unlock()
		}
		log.Printf("moved %d song(s) from Playlists/ into Music/", moved)
	}
	for _, k := range coverOrder {
		albums.Cover(p, k, covers[k])
	}
}

// albumOfFolder: album recognition for a playlist folder already downloaded (titles from .meta).
func albumOfFolder(p *config.Paths, folder, plID string, byPath map[string]string) *naming.Album {
	var ms []map[string]any
	for _, f := range audioIn(folder) {
		m := meta.MetaFor(p, meta.VideoID(p, f, byPath))
		if meta.Truthy(m["id"]) && meta.Str(m["playlist_id"]) == plID && !meta.Truthy(m["album"]) {
			ms = append(ms, m)
		}
	}
	if len(ms) == 0 {
		return nil
	}
	sort.SliceStable(ms, func(i, j int) bool {
		a, _ := naming.PyInt(ms[i]["playlist_index"])
		b, _ := naming.PyInt(ms[j]["playlist_index"])
		return a < b
	})
	var entries []albums.Entry
	for _, m := range ms {
		entries = append(entries, albums.Entry{ID: meta.Str(m["id"]), Title: meta.Str(m["title"])})
	}
	return albums.Identify(p, plID, meta.Str(meta.Or(ms[0]["playlist_title"], filepath.Base(folder))), entries, "")
}

// TidyMusic repairs albums whose tracks YouTube described inconsistently:
//   - artist folders that differ only in case ("MELVINS" + "Melvins") merge;
//   - "Album" + "Album (1993)" merge, and an album without a year gets the one
//     its tracks agree on;
//   - tags (album artist, year) are made consistent across the album;
//   - "Artist - … (Official Video)" noise is stripped from track names.
func TidyMusic(p *config.Paths) {
	if p.TidyLock.Lock() != nil {
		return
	}
	refilePlaylistAudio(p)
	music := filepath.Join(p.Downloads, "Music")
	if !isDir(music) {
		p.TidyLock.Unlock()
		return
	}
	if p.MetaLock.Lock() != nil {
		p.TidyLock.Unlock()
		return
	}
	folders := map[string]map[string]any{}
	meta.ReadJSONNumbers(p.Folders, &folders)
	// 1. artists
	groups, order := map[string][]string{}, []string{}
	for _, d := range dirs(music) {
		k := naming.Fold(d)
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], d)
	}
	for _, k := range order {
		if names := groups[k]; len(names) > 1 {
			keep := pickArtist(names, music)
			for _, n := range names {
				if n != keep {
					mergeInto(p, filepath.Join(music, n), filepath.Join(music, keep), folders)
				}
			}
		}
	}
	// 2. albums
	byPath := meta.IDsByPath(meta.Index(p))
	type retag struct {
		path   string
		values map[string]any
	}
	var retags []retag
	for _, artist := range dirs(music) {
		artistDir := filepath.Join(music, artist)
		albumsBy, aorder := map[string][]string{}, []string{}
		for _, d := range dirs(artistDir) {
			if d == config.Singles {
				continue
			}
			k := naming.Fold(config.YearRe.ReplaceAllString(d, ""))
			if _, ok := albumsBy[k]; !ok {
				aorder = append(aorder, k)
			}
			albumsBy[k] = append(albumsBy[k], d)
		}
		for _, k := range aorder {
			ds := albumsBy[k]
			sort.SliceStable(ds, func(i, j int) bool {
				yi, yj := config.YearRe.MatchString(ds[i]), config.YearRe.MatchString(ds[j])
				if yi != yj {
					return yi
				}
				return entriesIn(filepath.Join(artistDir, ds[i])) > entriesIn(filepath.Join(artistDir, ds[j]))
			})
			target := filepath.Join(artistDir, ds[0])
			for _, d := range ds[1:] {
				mergeInto(p, filepath.Join(artistDir, d), target, folders)
			}
			type tv struct{ name, vid string }
			var metas []tv
			for _, f := range audioIn(target) {
				metas = append(metas, tv{filepath.Base(f), meta.VideoID(p, f, byPath)})
			}
			year := ""
			if m := config.YearRe.FindStringSubmatch(filepath.Base(target)); m != nil {
				year = m[1]
			}
			if year == "" {
				counts, yorder := map[string]int{}, []string{}
				for _, x := range metas {
					if y := meta.MetaFor(p, x.vid)["release_year"]; meta.Truthy(y) {
						ys := meta.Str(y)
						if _, ok := counts[ys]; !ok {
							yorder = append(yorder, ys)
						}
						counts[ys]++
					}
				}
				best := 0
				for _, ys := range yorder { // (ties: the first seen; Python's pick depended on set order)
					if counts[ys] > best {
						year, best = ys, counts[ys]
					}
				}
				if year != "" {
					dest := filepath.Join(artistDir, fmt.Sprintf("%s (%s)", filepath.Base(target), year))
					if !exists(dest) {
						mergeInto(p, target, dest, folders)
						target = dest
					}
				}
			}
			// consistent tags: album artist = folder, one year, artist case fixed
			for _, x := range metas {
				f := filepath.Join(target, x.name)
				if !exists(f) || x.vid == "" {
					continue
				}
				m := meta.MetaFor(p, x.vid)
				want := map[string]any{"album_artist": artist, "release_year": nilIfEmpty(year)}
				if a := meta.Str(m["artist"]); a != "" && naming.Fold(a) == naming.Fold(artist) {
					want["artist"] = artist
				}
				differs := false
				for k, v := range want { // (as Python compares: the stored value, a number ≠ its text)
					if meta.Truthy(v) && !sameJSON(m[k], v) {
						differs = true
					}
				}
				if differs {
					meta.WriteMetaHeld(p, map[string]any{"id": x.vid}, want)
					retags = append(retags, retag{f, map[string]any{"albumartist": artist, "date": nilIfEmpty(year), "artist": want["artist"]}})
				}
			}
		}
	}
	meta.WriteJSON(p, p.Folders, folders)
	p.MetaLock.Unlock()
	for _, r := range retags { // (outside the lock: each is an ffmpeg run)
		tags.Retag(r.path, r.values)
	}
	p.TidyLock.Unlock()
	cleanTrackNames(p)
}

func sameJSON(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func entriesIn(dir string) int {
	entries, _ := os.ReadDir(dir)
	return len(entries)
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// cleanTrackNames strips "Artist - … (Official Video)" noise from music
// videos' names (YouTube Music tracks already have clean ones).
func cleanTrackNames(p *config.Paths) {
	byPath := meta.IDsByPath(meta.Index(p))
	for _, path := range meta.Media(p) {
		r := rel(p, path)
		parts := strings.Split(r, "/")
		if parts[0] != "Music" || len(parts) != 4 || meta.Kind(path) != "audio" {
			continue
		}
		vid := meta.VideoID(p, path, byPath)
		m := meta.MetaFor(p, vid)
		if vid == "" || meta.Truthy(m["track"]) || !meta.Truthy(m["title"]) {
			continue
		}
		clean := naming.TrackTitle(meta.Str(m["title"]), parts[1])
		prefix := ""
		if pm := config.IndexPfxRe.FindString(filepath.Base(path)); pm != "" {
			prefix = pm
		}
		stem := prefix + naming.Clean(clean)
		meta.WriteMeta(p, map[string]any{"id": vid}, map[string]any{"track": clean})
		tags.Retag(path, map[string]any{"title": clean})
		ext := filepath.Ext(path)
		if stem != strings.TrimSuffix(filepath.Base(path), ext) {
			dest := filepath.Join(filepath.Dir(path), stem+ext)
			if !exists(dest) && os.Rename(path, dest) == nil {
				meta.IndexMove(p, r, rel(p, dest))
				log.Printf("renamed %s → %s", filepath.Base(path), filepath.Base(dest))
			}
		}
	}
}

// BackfillExtras fetches chapters and English captions for videos saved
// before TubeGrab kept them.
func BackfillExtras(p *config.Paths) {
	byPath := meta.IDsByPath(meta.Index(p))
	var todo []string
	seen := map[string]bool{}
	for _, f := range meta.Media(p) {
		vid := meta.VideoID(p, f, byPath)
		if config.VideoExts[strings.ToLower(filepath.Ext(f))] && vid != "" && !meta.Truthy(meta.MetaFor(p, vid)["extras"]) && !seen[vid] {
			seen[vid] = true
			todo = append(todo, vid)
		}
	}
	if len(todo) == 0 {
		return
	}
	log.Printf("fetching chapters/captions for %d video(s)…", len(todo))
	for _, vid := range todo {
		info, err := fetchInfo(p, vid, append(SubOptions(), "-o", filepath.Join(p.Meta, "%(id)s.%(ext)s"))...)
		if err != nil { // offline / removed: try again next start
			log.Printf("  %s: %v", vid, err)
			continue
		}
		meta.WriteMeta(p, map[string]any{"id": vid, "chapters": info["chapters"]}, map[string]any{"extras": 1})
	}
}

// SubOptions: English captions (made or automatic) as WebVTT, for the
// transcript, CC and search.
func SubOptions() []string {
	return []string{"--write-subs", "--write-auto-subs", "--sub-langs", "en,en-US,en-GB,en-orig", "--sub-format", "vtt"}
}
