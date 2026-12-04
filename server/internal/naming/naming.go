// Package naming: where a download goes (Plan) and the name clean-up it relies
// on: safe file names, track titles without "(Official Video)" noise, artist
// and album folders that reuse an existing spelling. A port of
// tubegrab/naming.py; Python's regex classes are spelled out (\s and \w are
// Unicode there, ASCII in Go).
package naming

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"

	"tubegrab/internal/config"
	"tubegrab/internal/meta"
)

// Python's \s for text, and \w.
const (
	space = `\t\n\v\f\r \x1c-\x1f\x{85}\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}`
	word  = `\p{L}\p{N}_`
)

var (
	anySpace   = regexp.MustCompile(`[` + space + `]`)
	spaces     = regexp.MustCompile(`[` + space + `]+`)
	unsafe     = regexp.MustCompile("[<>\"|?*\x00-\x1f]")
	topic      = regexp.MustCompile(` - Topic$`)
	noiseWords = regexp.MustCompile(`(?i)^(?:official|music|lyrics?|audio|video|visuali[sz]er|mv|hd|4k|[` + space + `]|-)+$`)
	bracketed  = regexp.MustCompile(`[` + space + `]*[\(\[]([^\)\]]*)[\)\]]`)
	sep        = regexp.MustCompile(`[` + space + `]+[-–—|:~]+[` + space + `]*|[` + space + `]*[-–—|:~]+[` + space + `]+`)
	fileExt    = regexp.MustCompile(`(?i)\.(?:wmv|avi|mp4|flv|mov|mkv|mp3|m4a|wav)\b`)
	trackNum   = regexp.MustCompile(`(?i)^[` + space + `]*(?:track[` + space + `]*)?\d{1,2}[` + space + `]*[.)\-–][` + space + `]+|[` + space + `]*#\d{1,2}[` + space + `]*$`)
	normBrack  = regexp.MustCompile(`[\(\[][^\)\]]*[\)\]]`)
	nonWord    = regexp.MustCompile(`[^` + word + `]+`)
	dashSplit  = regexp.MustCompile(`[` + space + `]+[-–—][` + space + `]+`)
	fold       = cases.Fold()
)

// Clean: a file or folder name that's safe on Linux, Windows and SMB shares
// (fallback "Unknown", at most 120 characters).
func Clean(name string) string { return CleanLimit(name, "Unknown", 120) }

func CleanLimit(name, fallback string, limit int) string {
	s := strings.NewReplacer(":", " -", "/", "-", `\`, "-").Replace(name)
	s = anySpace.ReplaceAllString(s, " ") // (tabs, line breaks: a space, not nothing)
	s = unsafe.ReplaceAllString(s, "")
	s = strings.TrimRight(pyStrip(spaces.ReplaceAllString(s, " ")), ". ")
	s = strings.TrimLeft(s, ".") // no hidden files
	if r := []rune(s); len(r) > limit {
		s = string(r[:limit])
	}
	if s = strings.TrimRight(s, ". "); s == "" {
		return fallback
	}
	return s
}

// pyStrip: Python's str.strip() (Unicode whitespace).
func pyStrip(s string) string {
	return strings.TrimFunc(s, isPySpace)
}

func isPySpace(r rune) bool {
	return anySpace.MatchString(string(r))
}

// CleanChannel: "Coldsteel - Topic" → "Coldsteel" (YouTube's auto-generated artist channels).
func CleanChannel(name string) string { return topic.ReplaceAllString(name, "") }

// Fold: the comparison key for artist and album names ("MELVINS" == "Melvins").
func Fold(name string) string { return fold.String(Clean(name)) }

// Info is a video's metadata as yt-dlp gives it (JSON values).
type Info map[string]any

func (i Info) str(key string) string { return meta.Str(i[key]) }

// truthy string: the value if it is truthy, as text.
func (i Info) get(key string) string {
	if meta.Truthy(i[key]) {
		return meta.Str(i[key])
	}
	return ""
}

// Year: the release year, if it is all digits.
func Year(i Info) string {
	y := i.get("release_year")
	if y == "" {
		if d := i.get("release_date"); d != "" {
			y = string([]rune(d)[:min(4, len([]rune(d)))])
		}
	}
	if y != "" && allDigits(y) {
		return y
	}
	return ""
}

func allDigits(s string) bool {
	for _, r := range s {
		if !unicode.IsDigit(r) {
			return false
		}
	}
	return s != ""
}

// Artist: the album artist for folder names (the first credited artist).
func Artist(i Info) string {
	for _, key := range []string{"album_artist", "album_artists", "artists", "artist", "creators"} {
		v := i[key]
		if l, ok := v.([]any); ok {
			if len(l) == 0 {
				continue
			}
			v = l[0]
		}
		if meta.Truthy(v) {
			s := meta.Str(v)
			if key == "artist" {
				s, _, _ = strings.Cut(s, ", ")
			}
			return s
		}
	}
	return ""
}

// TrackTitle: "Taylor Swift - Fortnight (feat. Post Malone) (Official Music
// Video)" → "Fortnight (feat. Post Malone)". Keeps meaningful brackets like
// "(feat. …)", "(Live at …)", "(Remix)".
func TrackTitle(title, artist string) string {
	t := title
	if artist != "" {
		re := regexp.MustCompile(`(?i)^[` + space + `]*` + regexp.QuoteMeta(artist) + `[` + space + `]*[-–—:|][` + space + `]*`)
		t = re.ReplaceAllString(t, "")
	}
	t = bracketed.ReplaceAllStringFunc(t, func(m string) string {
		if noiseWords.MatchString(bracketed.FindStringSubmatch(m)[1]) {
			return ""
		}
		return m
	})
	t = strings.Trim(spaces.ReplaceAllString(t, " "), " -–—")
	if t == "" {
		return title
	}
	return t
}

// ArtistDir: an existing Music/<artist> folder spelled differently ("MELVINS"
// vs "Melvins"), else a new name.
func ArtistDir(p *config.Paths, artist string) string {
	want := Fold(artist)
	if entries, err := os.ReadDir(filepath.Join(p.Downloads, "Music")); err == nil {
		for _, e := range entries { // (Python's iterdir order: the directory's own)
			if isDir(filepath.Join(p.Downloads, "Music", e.Name())) && Fold(e.Name()) == want {
				return e.Name()
			}
		}
	}
	return Clean(artist)
}

func isDir(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

// AlbumFolder: where an album lives, reusing an existing folder so tracks whose
// metadata disagrees (YouTube gives some tracks a year or a differently-cased
// artist, others not) don't split the album. (artist folder, album folder, year)
func AlbumFolder(p *config.Paths, artist, album, year, url string) (string, string, string) {
	adir := ArtistDir(p, artist)
	base := Fold(album)
	type cand struct{ artist, album string }
	var cands []cand
	for _, m := range meta.ReadOrdered(p.Folders) { // (folders.json in its order, as Python reads it)
		parts := strings.Split(m.Key, "/")
		if len(parts) != 3 || parts[0] != "Music" || !isDir(filepath.Join(p.Downloads, filepath.FromSlash(m.Key))) {
			continue
		}
		var v map[string]any
		jsonDecode(m.Raw, &v)
		vurl, _ := v["url"].(string)
		if (url != "" && vurl == url) || (Fold(parts[1]) == Fold(adir) && Fold(config.YearRe.ReplaceAllString(parts[2], "")) == base) {
			cands = append(cands, cand{parts[1], parts[2]})
		}
	}
	if entries, err := os.ReadDir(filepath.Join(p.Downloads, "Music", adir)); err == nil {
		for _, e := range entries {
			if isDir(filepath.Join(p.Downloads, "Music", adir, e.Name())) && Fold(config.YearRe.ReplaceAllString(e.Name(), "")) == base {
				cands = append(cands, cand{adir, e.Name()})
			}
		}
	}
	if len(cands) == 0 {
		if year != "" {
			return adir, Clean(album) + " (" + year + ")", year
		}
		return adir, Clean(album), year
	}
	pick := cands[0]
	for _, c := range cands { // prefer one with a year
		if config.YearRe.MatchString(c.album) {
			pick = c
			break
		}
	}
	if m := config.YearRe.FindStringSubmatch(pick.album); m != nil {
		return pick.artist, pick.album, m[1]
	}
	return pick.artist, pick.album, year
}

// IsAlbumPlaylist: YouTube Music's auto-generated album playlists.
func IsAlbumPlaylist(i Info) bool {
	return strings.HasPrefix(meta.Str(i["playlist_id"]), "OLAK5uy_")
}

// Norm: a loose comparison form ("Hello Skinny / Constantinople" == "hello skinny-constantinople").
func Norm(s string) string {
	var b strings.Builder
	for _, r := range norm.NFKD.String(s) {
		if !unicode.Is(unicode.Mn, r) {
			b.WriteRune(r)
		}
	}
	t := strings.ReplaceAll(fold.String(b.String()), "&", " and ")
	t = normBrack.ReplaceAllString(t, " ")
	return pyStrip(nonWord.ReplaceAllString(t, " "))
}

// Sep splits "Primus- To Defy", "PRIMUS: Spaghetti Western", "Malloy - Primus"
// (not "Skinny-Constantinople").
var Sep = sep

// LocalTitle: "Primus- Mr. Knowitall- Frizzle Fry" → "Mr. Knowitall".
func LocalTitle(title, artist, album string) string {
	drop := map[string]bool{}
	for _, x := range []string{artist, album} {
		if x != "" {
			drop[Norm(x)] = true
		}
	}
	var parts, keep []string
	for _, p := range sep.Split(title, -1) {
		if p = pyStrip(p); p != "" {
			parts = append(parts, p)
		}
	}
	for _, p := range parts {
		if !drop[Norm(p)] {
			keep = append(keep, p)
		}
	}
	if len(keep) == 0 {
		keep = parts
	}
	t := strings.Join(keep, " - ")
	t = trackNum.ReplaceAllString(fileExt.ReplaceAllString(t, ""), "")
	return TrackTitle(t, "")
}

// Album is a playlist recognised as one album (albums.Identify).
type Album struct {
	Artist      string           `json:"artist"`
	Album       string           `json:"album"`
	Year        any              `json:"year"`
	URL         string           `json:"url,omitempty"`
	MBID        string           `json:"mbid,omitempty"`
	RGID        string           `json:"rgid,omitempty"`
	Tracks      map[string]Track `json:"tracks"`
	GuessArtist string           `json:"guess_artist,omitempty"`
	GuessAlbum  string           `json:"guess_album,omitempty"`
	None        bool             `json:"none,omitempty"` // (the cache's "not an album")
}

// Track: an entry's place and title on the album.
type Track struct {
	No    any    `json:"no"` // a number, or null when not on the release
	Title string `json:"title"`
}

// Plan says where an entry goes.
type Plan struct {
	Rel             string         `json:"rel"` // (no extension)
	Section         string         `json:"section"`
	Tags            map[string]any `json:"tags"`
	Mixed           *bool          `json:"mixed_playlist,omitempty"`
	CollectionTitle any            `json:"collection_title"`
	CollectionURL   any            `json:"collection_url"`
}

// PyInt: Python's int() of a JSON value (false where it raises).
func PyInt(v any) (int, bool) {
	switch x := v.(type) {
	case nil:
		return 0, false
	case bool:
		if x {
			return 1, true
		}
		return 0, true
	case string:
		n, err := strconv.Atoi(strings.ReplaceAll(pyStrip(x), "_", ""))
		return n, err == nil
	case int:
		return x, true
	case int64:
		return int(x), true
	case float64:
		return int(x), true
	}
	if f := meta.Float(v); f != nil {
		return int(*f), true
	}
	return 0, false
}

func numbered(no any, width int, name string) string {
	n, _ := PyInt(no)
	return fmt.Sprintf("%0*d - %s", width, n, name)
}

func or(v any, def any) any {
	if meta.Truthy(v) {
		return v
	}
	return def
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func boolp(b bool) *bool { return &b }

// MakePlan decides where an entry goes. album: this playlist was identified as
// one album (nil if not).
func MakePlan(p *config.Paths, i Info, audio, playlistMode bool, album *Album) Plan {
	title := meta.Str(or(i["track"], or(i["title"], or(i["id"], "Untitled"))))
	inPlaylist := playlistMode && meta.Truthy(i["playlist_id"])
	albumPL := inPlaylist && IsAlbumPlaylist(i)
	artist := Artist(i)
	hasAlbum := meta.Truthy(i["album"]) && artist != ""
	albumLike := albumPL || (inPlaylist && hasAlbum && len([]rune(Fold(i.str("album")))) >= 3 &&
		strings.Contains(Fold(i.str("playlist_title")), Fold(i.str("album"))))
	if audio && inPlaylist && album != nil && !hasAlbum && !albumPL {
		// fan uploads of one album: Music/Artist/Album (Year)/NN - Track, as the album has it
		t, ok := album.Tracks[i.str("id")]
		if !ok {
			t = Track{No: nil, Title: LocalTitle(title, album.GuessArtist, album.GuessAlbum)}
		}
		adir, folder, year := AlbumFolder(p, album.Artist, album.Album, meta.Str(or(album.Year, "")), album.URL)
		name := Clean(t.Title)
		if meta.Truthy(t.No) {
			name = numbered(t.No, 2, name)
		}
		tags := map[string]any{"artist": adir, "album_artist": adir, "album": album.Album, "track_number": t.No,
			"release_year": nilIfEmpty(year), "track": t.Title}
		return Plan{Rel: "Music/" + adir + "/" + folder + "/" + name, Section: "Music", Tags: tags, Mixed: boolp(false),
			CollectionTitle: album.Album, CollectionURL: nilIfEmpty(album.URL)}
	}
	// audio goes to Music when YouTube knows the song; a mixed playlist's songs
	// land in their own albums (and become one of your playlists)
	if audio && (albumLike || artist != "") && (!inPlaylist || albumLike || hasAlbum) {
		if artist == "" {
			artist = CleanChannel(meta.Str(or(i["uploader"], i["channel"])))
		}
		var albumName any = i["album"]
		if !meta.Truthy(albumName) {
			albumName = nil
			if albumPL {
				albumName = i["playlist_title"]
			}
		}
		year := Year(i)
		if !meta.Truthy(i["track"]) { // a music video, not a YouTube Music track
			title = TrackTitle(title, artist)
		}
		trackNo := i["track_number"]
		if albumLike {
			trackNo = i["playlist_index"]
		}
		var adir, folder string
		if meta.Truthy(albumName) {
			url := ""
			if albumLike {
				url = i.str("playlist_webpage_url")
			}
			adir, folder, year = AlbumFolder(p, artist, meta.Str(albumName), year, url)
		} else {
			adir, folder = ArtistDir(p, artist), config.Singles
		}
		name := Clean(title)
		if meta.Truthy(trackNo) && meta.Truthy(albumName) {
			name = numbered(trackNo, 2, name)
		}
		var tn any
		if meta.Truthy(albumName) {
			tn = trackNo
		}
		tags := map[string]any{"artist": or(i["artist"], adir), "album_artist": adir, "album": albumName,
			"track_number": tn, "release_year": nilIfEmpty(year), "track": title}
		var curl any
		if albumLike {
			curl = i["playlist_webpage_url"]
		}
		return Plan{Rel: "Music/" + adir + "/" + folder + "/" + name, Section: "Music", Tags: tags,
			Mixed: boolp(inPlaylist && !albumLike), CollectionTitle: albumName, CollectionURL: curl}
	}
	if audio {
		// audio is music: a song YouTube knows nothing about goes to its artist's
		// singles, read from an "Artist - Song" title, else the channel
		channel := CleanChannel(meta.Str(or(i["uploader"], i["channel"])))
		if channel == "" {
			channel = "Unknown"
		}
		if parts := dashSplit.Split(title, 2); len(parts) == 2 && len([]rune(parts[0])) > 0 &&
			len([]rune(parts[0])) <= 40 && pyStrip(parts[1]) != "" {
			channel, title = pyStrip(parts[0]), TrackTitle(parts[1], "")
		}
		adir := ArtistDir(p, channel)
		return Plan{Rel: "Music/" + adir + "/" + config.Singles + "/" + Clean(title), Section: "Music",
			Tags: map[string]any{"artist": channel, "album_artist": adir, "track": title}, Mixed: boolp(inPlaylist)}
	}
	if inPlaylist {
		pl := meta.Str(or(i["playlist_title"], "Playlist"))
		name := Clean(title)
		if meta.Truthy(i["playlist_index"]) {
			name = numbered(i["playlist_index"], 3, name)
		}
		return Plan{Rel: "Playlists/" + Clean(pl) + "/" + name, Section: "Playlists", Tags: map[string]any{},
			CollectionTitle: pl, CollectionURL: i["playlist_webpage_url"]}
	}
	channel := CleanChannel(meta.Str(or(i["uploader"], i["channel"])))
	return Plan{Rel: "Videos/" + Clean(channel) + "/" + Clean(title), Section: "Videos", Tags: map[string]any{},
		CollectionTitle: nilIfEmpty(channel), CollectionURL: or(i["channel_url"], i["uploader_url"])}
}

// MetaExtra: what a download records beside yt-dlp's metadata (where the plan filed it).
func MetaExtra(pl Plan) map[string]any {
	t := pl.Tags
	var track any
	if pl.Section == "Music" {
		track = t["track"]
	}
	return map[string]any{"section": pl.Section, "album_artist": t["album_artist"], "album": t["album"],
		"release_year": t["release_year"], "track_number": t["track_number"], "track": track, "extras": 1}
}

func jsonDecode(raw []byte, v any) { meta.DecodeInto(raw, v) }
