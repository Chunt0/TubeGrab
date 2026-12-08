// Package internal holds TubeGrab's server, one package per area. They are
// layered, lowest first; a package imports only from packages above it in this
// list (layers_test.go checks it), so there are no cycles:
//
//	config       paths, formats, file modes, the lock on .meta files
//	cookies      the YouTube cookies yt-dlp sends (Settings)
//	events       change notifications for /api/events
//	meta         the .meta store: index.json, folders.json, per-video metadata
//	naming       names for library things
//	files        safe library paths, collection kinds
//	tags         tags, covers and lyrics written into songs (ffmpeg)
//	ytdlp        running yt-dlp, which fetches from YouTube and other sites
//	db           the SQLite library index: schema, connections, row output
//	images       thumbnails, covers, grid-sized copies
//	transcripts  captions → timed text
//	lyrics       synced and plain lyrics, looked up on LRCLIB
//	playlists    your playlists
//	notes        notes on songs (the player's Notes tab)
//	favorites    hearted and disliked artists, albums and songs
//	albums       recognising fan-upload playlists as albums (MusicBrainz)
//	genres       album and artist genres (MusicBrainz)
//	moves        Music ⇄ Videos, collection edits
//	maintenance  tidying the music library, older layouts, backfills
//	download     one download job: yt-dlp fetches, the rest is decided here
//	index        the background indexer
//	jobs         downloads: the queue (two at a time), status
//	api          HTTP: routes, compression, the built UI
//	grab         the command-line client (tubegrab grab): queue downloads on a server
//	testlib      a throwaway library and a fake yt-dlp for tests
//
// yt-dlp (fetching from the sites) and ffmpeg are the only programs it runs.
package internal

// Layers is the order above, for layers_test.go.
var Layers = []string{"config", "cookies", "events", "meta", "naming", "files", "tags", "ytdlp", "db", "images", "transcripts", "lyrics", "playlists", "notes", "favorites", "albums", "genres", "moves", "maintenance", "download", "index", "jobs", "api", "grab", "testlib"}
