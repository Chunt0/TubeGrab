// Package moves: moving files and whole collections between Music and the
// video side, and editing a collection (rename, merge, retag). Files you moved
// are marked "placed" in their metadata so tidying never moves them back. A
// port of tubegrab/moves.py.
package moves

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"tubegrab/internal/albums"
	"tubegrab/internal/config"
	"tubegrab/internal/files"
	"tubegrab/internal/lyrics"
	"tubegrab/internal/meta"
	"tubegrab/internal/naming"
	"tubegrab/internal/tags"
)

// moveFile moves one library file to relNoExt (+ its extension) and returns its
// new name. Never overwrites: another video's file keeps its name.
func moveFile(p *config.Paths, path, relNoExt string, extra map[string]any, tagv map[string]any) string {
	vid := meta.VideoID(p, path, nil)
	ext := filepath.Ext(path)
	rel := meta.Unique(p, relNoExt, strings.ToLower(ext), vid)
	dest := filepath.Join(p.Downloads, filepath.FromSlash(rel+ext))
	if dest != path {
		old := meta.Rel(p, path)
		os.MkdirAll(filepath.Dir(dest), config.DirMode)
		if err := rename(path, dest); err == nil {
			meta.PruneEmptyDirs(p, filepath.Dir(path))
			meta.IndexMove(p, old, meta.Rel(p, dest))
		} else {
			dest = path
		}
	}
	if vid != "" {
		e := map[string]any{"placed": "user"}
		for k, v := range extra {
			e[k] = v
		}
		meta.WriteMeta(p, map[string]any{"id": vid}, e)
	}
	if tagv != nil {
		tags.Retag(dest, tagv)
	}
	return meta.Rel(p, dest)
}

// rename moves a file or folder, across file systems if it has to.
func rename(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	in, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	st, _ := os.Stat(src)
	if err := os.WriteFile(dst, in, config.FileMode); err != nil {
		return err
	}
	os.Chtimes(dst, st.ModTime(), st.ModTime())
	return os.Remove(src)
}

func channelOf(m map[string]any) string {
	ch := naming.CleanChannel(meta.Str(meta.Or(m["uploader"], m["channel"])))
	return meta.Str(meta.Or(ch, m["album_artist"], m["artist"], "Unknown"))
}

// ToVideos: Videos/<Channel>/<Title>, or into the playlist folder at position idx.
func ToVideos(p *config.Paths, path, folder string, idx int) string {
	m := meta.MetaFor(p, meta.VideoID(p, path, nil))
	title := naming.Clean(meta.Str(meta.Or(m["title"], m["track"], files.DisplayTitle(filepath.Base(path)))))
	if folder != "" {
		rel := folder + "/" + title
		if idx != 0 {
			rel = fmt.Sprintf("%s/%03d - %s", folder, idx, title)
		}
		return moveFile(p, path, rel, map[string]any{"section": "Playlists"}, nil)
	}
	return moveFile(p, path, "Videos/"+naming.Clean(channelOf(m))+"/"+title, map[string]any{"section": "Videos"}, nil)
}

// ToMusicSingle: back into its album's slot when it was on one, else the artist's Singles.
func ToMusicSingle(p *config.Paths, path string) string {
	m := meta.MetaFor(p, meta.VideoID(p, path, nil))
	artist := meta.Str(meta.Or(m["album_artist"], m["artist"], channelOf(m)))
	adir := naming.ArtistDir(p, artist)
	title := meta.Str(m["track"])
	if !meta.Truthy(m["track"]) {
		title = naming.TrackTitle(meta.Str(meta.Or(m["title"], files.DisplayTitle(filepath.Base(path)))), artist)
	}
	var name string
	if meta.Truthy(m["album"]) && meta.Truthy(m["track_number"]) { // was on an album: back into its slot
		var folder, year string
		adir, folder, year = naming.AlbumFolder(p, artist, meta.Str(m["album"]), meta.Str(meta.Or(m["release_year"], "")), "")
		no, _ := naming.PyInt(m["track_number"])
		name = moveFile(p, path, fmt.Sprintf("Music/%s/%s/%02d - %s", adir, folder, no, naming.Clean(title)),
			map[string]any{"section": "Music", "album_artist": adir, "track": title, "release_year": nilIfEmpty(year)},
			map[string]any{"title": title, "artist": artist, "albumartist": adir, "album": m["album"], "tracknumber": no, "date": nilIfEmpty(year)})
	} else {
		name = moveFile(p, path, "Music/"+adir+"/"+config.Singles+"/"+naming.Clean(title),
			map[string]any{"section": "Music", "album_artist": adir, "track": title},
			map[string]any{"title": title, "artist": artist, "albumartist": adir})
	}
	if meta.Kind(path) == "audio" {
		lyrics.FetchLater(p, filepath.Join(p.Downloads, filepath.FromSlash(name)))
	}
	return name
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// MediaIn: a folder's media files, by name.
func MediaIn(folder string) []string {
	entries, _ := os.ReadDir(folder)
	var out []string
	for _, e := range entries {
		if st, err := os.Stat(filepath.Join(folder, e.Name())); err == nil && st.Mode().IsRegular() && config.IsMedia(e.Name()) {
			out = append(out, filepath.Join(folder, e.Name()))
		}
	}
	sort.Strings(out)
	return out
}

// position: a file's number ("03 - …"), else its metadata's track number (0: none).
func position(p *config.Paths, path string) int {
	if m := config.IndexPfxRe.FindStringSubmatch(filepath.Base(path)); m != nil {
		n, _ := naming.PyInt(m[1])
		return n
	}
	n, _ := naming.PyInt(meta.MetaFor(p, meta.VideoID(p, path, nil))["track_number"])
	return n
}

func byPosition(p *config.Paths, list []string) {
	sort.SliceStable(list, func(i, j int) bool {
		pi, pj := position(p, list[i]), position(p, list[j])
		if pi == 0 {
			pi = 1_000_000
		}
		if pj == 0 {
			pj = 1_000_000
		}
		if pi != pj {
			return pi < pj
		}
		return filepath.Base(list[i]) < filepath.Base(list[j])
	})
}

// PlaylistToAlbum: a downloaded playlist (or folder) → Music/Artist/Album. The
// real album when MusicBrainz recognises it, else named after the playlist.
func PlaylistToAlbum(p *config.Paths, src, key string) string {
	list := MediaIn(src)
	byPosition(p, list)
	type fm struct {
		path string
		m    map[string]any
	}
	var metas []fm
	var entries []albums.Entry
	plIDs := map[string]bool{}
	var onePL string
	for _, f := range list {
		m := meta.MetaFor(p, meta.VideoID(p, f, nil))
		metas = append(metas, fm{f, m})
		if id := meta.Str(m["id"]); id != "" {
			entries = append(entries, albums.Entry{ID: id, Title: meta.Str(m["title"])})
		}
		if pl := meta.Str(m["playlist_id"]); pl != "" {
			plIDs[pl] = true
			onePL = pl
		}
	}
	title := meta.Str(meta.Or(meta.Folders(p)[key]["title"], filepath.Base(src)))
	var album *naming.Album
	if len(plIDs) == 1 {
		albums.ForgetNone(p, onePL) // you said it's music: ask again even if it didn't look like an album
		album = albums.Identify(p, onePL, title, entries, "")
	}
	if album == nil {
		g := albums.GuessAlbum(title, entries)
		if g == nil {
			g = &albums.Guess{}
		}
		counts, order := map[string]int{}, []string{}
		for _, x := range metas {
			c := channelOf(x.m)
			if _, ok := counts[c]; !ok {
				order = append(order, c)
			}
			counts[c]++
		}
		artist := g.Artist
		if artist == "" {
			artist = "Unknown"
			best := 0
			for _, c := range order {
				if counts[c] > best {
					artist, best = c, counts[c]
				}
			}
		}
		name := g.Album
		if name == "" {
			name = title
		}
		album = &naming.Album{Artist: artist, Album: name, Year: nilIfEmpty(g.Year), Tracks: map[string]naming.Track{},
			GuessArtist: artist, GuessAlbum: name}
	}
	adir, folder, year := naming.AlbumFolder(p, album.Artist, album.Album, meta.Str(meta.Or(album.Year, "")), "")
	newKey := "Music/" + adir + "/" + folder
	for n, x := range metas {
		t, ok := album.Tracks[meta.Str(x.m["id"])]
		if !ok || meta.Str(x.m["id"]) == "" {
			var no any
			if album.MBID == "" {
				if pos := position(p, x.path); pos != 0 {
					no = pos
				} else {
					no = n + 1
				}
			}
			t = naming.Track{No: no, Title: meta.Str(meta.Or(x.m["track"],
				naming.LocalTitle(meta.Str(meta.Or(x.m["title"], files.DisplayTitle(filepath.Base(x.path)))), album.GuessArtist, album.GuessAlbum)))}
		}
		rel := newKey + "/" + naming.Clean(t.Title)
		if meta.Truthy(t.No) {
			no, _ := naming.PyInt(t.No)
			rel = fmt.Sprintf("%s/%02d - %s", newKey, no, naming.Clean(t.Title))
		}
		name := moveFile(p, x.path, rel,
			map[string]any{"section": "Music", "album_artist": adir, "album": album.Album, "track_number": t.No, "track": t.Title,
				"release_year": nilIfEmpty(year)},
			map[string]any{"title": t.Title, "artist": adir, "albumartist": adir, "album": album.Album, "tracknumber": t.No,
				"date": nilIfEmpty(year)})
		if meta.Kind(x.path) == "audio" {
			lyrics.FetchLater(p, filepath.Join(p.Downloads, filepath.FromSlash(name)))
		}
	}
	CarryFolder(p, key, newKey, album.Album)
	if album.MBID != "" {
		albums.Cover(p, newKey, album)
	}
	return newKey
}

// CarryFolder: a collection moved whole keeps its record (link, chosen cover)
// under the new folder.
func CarryFolder(p *config.Paths, old, new, title string) {
	if p.MetaLock.Lock() != nil {
		return
	}
	defer p.MetaLock.Unlock()
	folders := map[string]map[string]any{}
	meta.ReadJSONNumbers(p.Folders, &folders)
	entry := folders[old]
	delete(folders, old)
	if meta.Truthy(entry["cover"]) || meta.Truthy(entry["cover_file"]) || meta.Truthy(entry["url"]) {
		target := folders[new]
		if target == nil {
			target = map[string]any{}
		}
		for _, k := range []string{"url", "cover", "cover_file"} {
			if meta.Truthy(entry[k]) && !meta.Truthy(target[k]) {
				target[k] = entry[k]
			}
		}
		if title != "" {
			if _, ok := target["title"]; !ok {
				target["title"] = title
			}
		}
		folders[new] = target
	}
	meta.WriteJSON(p, p.Folders, folders)
}

func forgetGone(p *config.Paths) {
	if p.MetaLock.Lock() == nil {
		meta.ForgetGoneFolders(p)
		p.MetaLock.Unlock()
	}
}

// Move moves a file ("name") or a whole collection ("key") to Music or to the
// video side: (status, answer).
func Move(p *config.Paths, data map[string]any) (int, map[string]any) {
	to, _ := data["to"].(string)
	if to != "Music" && to != "Videos" {
		return 400, map[string]any{"error": "Move it to Music or Videos."}
	}
	if err := p.TidyLock.Lock(); err != nil {
		return 500, map[string]any{"error": "Couldn't move it."}
	}
	defer p.TidyLock.Unlock()
	if meta.Truthy(data["name"]) {
		name, _ := data["name"].(string)
		path, ok := files.SafePath(p, name, false)
		if !ok {
			return 404, map[string]any{"error": "File not found."}
		}
		if (strings.Split(meta.Rel(p, path), "/")[0] == "Music") == (to == "Music") {
			return 200, map[string]any{"name": meta.Rel(p, path)}
		}
		var out string
		if to == "Music" {
			out = ToMusicSingle(p, path)
		} else {
			out = ToVideos(p, path, "", 0)
		}
		forgetGone(p)
		return 200, map[string]any{"name": out}
	}
	key, _ := data["key"].(string)
	src, ok := files.SafePath(p, key, true)
	if key == "" || !ok {
		return 404, map[string]any{"error": "Collection not found."}
	}
	key = meta.Rel(p, src)
	c := files.CollectionInfo(key)
	switch c.Kind {
	case "album", "singles", "channel", "playlist":
	default:
		return 400, map[string]any{"error": "That folder can't be moved."}
	}
	if (c.Section == "Music") == (to == "Music") {
		return 200, map[string]any{"key": key}
	}
	list := MediaIn(src)
	var newKey any
	switch c.Kind {
	case "album": // → a playlist folder, in album order
		base := "Playlists/" + naming.Clean(c.Title)
		folder := base
		for n := 2; isDir(filepath.Join(p.Downloads, filepath.FromSlash(folder))) || exists(filepath.Join(p.Downloads, filepath.FromSlash(folder))); n++ {
			folder = fmt.Sprintf("%s (%d)", base, n)
		}
		byPosition(p, list)
		for n, f := range list {
			pos := position(p, f)
			if pos == 0 {
				pos = n + 1
			}
			ToVideos(p, f, folder, pos)
		}
		CarryFolder(p, key, folder, c.Title)
		newKey = folder
	case "singles":
		for _, f := range list {
			newKey = filepath.ToSlash(filepath.Dir(ToVideos(p, f, "", 0)))
		}
	case "channel":
		for _, f := range list {
			newKey = filepath.ToSlash(filepath.Dir(ToMusicSingle(p, f)))
		}
	default:
		newKey = PlaylistToAlbum(p, src, key)
	}
	meta.PruneEmptyDirs(p, src)
	forgetGone(p)
	return 200, map[string]any{"key": newKey}
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

var fourDigits = regexp.MustCompile(`^\d{4}$`)

// Edit fixes a collection YouTube got wrong: renames or moves its folder (and,
// for music, rewrites the artist, album and year tags): (status, answer).
func Edit(p *config.Paths, data map[string]any) (int, map[string]any) {
	key, _ := data["key"].(string)
	src, ok := files.SafePath(p, key, true)
	if key == "" || !ok {
		return 404, map[string]any{"error": "Collection not found."}
	}
	key = meta.Rel(p, src)
	c := files.CollectionInfo(key)
	title := strings.TrimSpace(meta.Str(meta.Or(data["title"], "")))
	artist := strings.TrimSpace(meta.Str(meta.Or(data["artist"], "")))
	year := strings.TrimSpace(meta.Str(meta.Or(data["year"], "")))
	if year != "" && !fourDigits.MatchString(year) {
		return 400, map[string]any{"error": "Year must be four digits."}
	}
	var newKey string
	if c.Section == "Music" {
		if artist == "" && c.Artist != nil {
			artist = *c.Artist
		}
		folder := config.Singles
		if c.Kind == "singles" {
			title = ""
		} else {
			if title == "" {
				title = c.Title
			}
			folder = naming.Clean(title)
			if year != "" {
				folder += " (" + year + ")"
			}
		}
		newKey = "Music/" + naming.Clean(artist) + "/" + folder
	} else {
		if title == "" {
			return 400, map[string]any{"error": "A name is required."}
		}
		parts := strings.Split(key, "/")
		newKey = strings.Join(parts[:len(parts)-1], "/") + "/" + naming.Clean(title)
	}
	dest := filepath.Join(p.Downloads, filepath.FromSlash(newKey))
	if err := p.MetaLock.Lock(); err != nil {
		return 500, map[string]any{"error": "Couldn't save that."}
	}
	if newKey != key {
		if exists(dest) { // merge into an existing folder (e.g. fixing a misspelt artist)
			entries, _ := os.ReadDir(src)
			for _, e := range entries {
				if exists(filepath.Join(dest, e.Name())) {
					p.MetaLock.Unlock()
					return 409, map[string]any{"error": fmt.Sprintf("“%s/%s” already exists.", newKey, e.Name())}
				}
			}
			for _, e := range entries {
				rename(filepath.Join(src, e.Name()), filepath.Join(dest, e.Name()))
			}
			meta.PruneEmptyDirs(p, src)
		} else {
			os.MkdirAll(filepath.Dir(dest), config.DirMode)
			os.Rename(src, dest)
			meta.PruneEmptyDirs(p, filepath.Dir(src))
		}
		meta.IndexMoveHeld(p, key, newKey)
	}
	folders := map[string]map[string]any{}
	meta.ReadJSONNumbers(p.Folders, &folders)
	entry := folders[key]
	delete(folders, key)
	if entry == nil {
		entry = map[string]any{}
	}
	if title != "" {
		entry["title"] = title
	}
	if len(entry) > 0 {
		folders[newKey] = entry
	}
	meta.WriteJSON(p, p.Folders, folders)
	p.MetaLock.Unlock()
	if c.Section == "Music" {
		values := map[string]any{"artist": artist, "albumartist": artist, "album": nilIfEmpty(title), "date": nilIfEmpty(year)}
		entries, _ := os.ReadDir(dest)
		for _, e := range entries {
			f := filepath.Join(dest, e.Name())
			if !e.Type().IsRegular() || meta.Kind(f) != "audio" || !config.IsMedia(f) {
				continue
			}
			tags.Retag(f, values)
			if vid := meta.VideoID(p, f, nil); vid != "" {
				meta.WriteMeta(p, map[string]any{"id": vid}, map[string]any{"artist": artist, "album_artist": artist,
					"album": nilIfEmpty(title), "release_year": nilIfEmpty(year)})
			}
		}
	}
	return 200, map[string]any{"ok": true, "key": newKey}
}
