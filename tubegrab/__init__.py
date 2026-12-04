"""TubeGrab's Python side: the helpers the Go server (server/) runs as child
processes. Downloads (worker: yt-dlp) and reorganising by the filing rules
(tools: where things go, which album a playlist is, writing tags).

Modules, lowest layer first (a module imports only from those above it in this
list; tests/test_layers.py checks it):

    config        paths, formats, the locks shared with the Go server
    meta          the .meta store: index.json, folders.json, per-video metadata
    naming        where a download goes (_plan), safe names, track titles
    files         safe library paths, ffprobe, collection kinds
    db            the library index, read only (the Go server keeps it)
    images        square covers, covers embedded in songs, uploaded pictures
    lyrics        LRCLIB lookups
    albums        recognising fan-upload playlists as albums (MusicBrainz)
    genres        album and artist genres (MusicBrainz)
    playlists     your playlists, as downloads add to them
    moves         Music ⇄ Videos, collection edits
    maintenance   tidying the music library, older layouts, backfills
    worker        one download, in a child process (yt-dlp)
    tools         everything else by the filing rules, in a child process
"""
