# TubeGrab API (the parts for music and playlists)

Base: `$TUBEGRAB_URL`, default `http://192.168.254.10:8765`. JSON in and out. A
library *name* is a file's path inside the library, e.g.
`Music/Primus/Frizzle Fry (1990)/03 - Too Many Puppies.m4a`.

## Reading

- `GET /api/library`: `collections[]`, every album / singles folder / channel /
  playlist folder: `key` (folder path), `section` ("Music" for music), `kind`
  (album, singles, channel, playlist, folder), `title`, `artist`, `year`,
  `count`, `duration` (s), `genres` (music: from MusicBrainz, may be `[]`).
- `GET /api/files`: files, paged. Parameters:
  - `section=Music` (music only) or `section=videos`
  - `q=<words>`: all words in title / artist / album / folder (accents, case
    and punctuation ignored)
  - `dir=<collection key>`: one album or folder
  - `fav=1`: hearted songs only
  - `sort=artist|title|new|old|plays|played|long|size`
  - `limit` (≤ 2000) and `offset`

  Each file: `name`, `title`, `artist`, `album`, `year`, `duration`, `id`
  (YouTube id or null), `kind` (audio / video), `collection` (its folder key:
  look up genres there), `index` (track number), `lyrics`, `plays`,
  `last_played` (ISO time or null). Answer: `{total, files}`.
- `GET /api/favorites`: `{artists: [name], albums: [collection key], songs: [ref]}`.
  A song's ref is `"<id>:<kind>"`, or `"path:<name>"` for a file without an id.
- `GET /api/dislikes`: the same shape: what the user marked as disliked. The app
  only records these (nothing is hidden); an item is never both hearted and disliked.
- `GET /api/playlists`: `playlists[]`: `id`, `title`, `description`, `items`
  (names, in order), `count`, `duration`.
- `GET /api/playlists/<id>`: the same plus `files` (full file entries), `notes`
  (text) and `song_notes` (`{name: text}`). Every answer about one playlist
  (create, change, cover) has `notes` and `song_notes` too.

## Writing

- `POST /api/playlists` `{title, description?, notes?, song_notes?, items: [name]}` → `{playlist}`.
  Titles are cut at 120 characters, descriptions at 1000, notes at 20000, a song
  note at 4000; unknown names are refused (400).
- `PATCH /api/playlists/<id>` with any of `{title, description, notes, song_notes, items}`
  (`items`: the whole new list, in order; `song_notes`: `{name: text}`, merged
  into what's there, `""` removes one). A song taken out of the playlist loses its note.
- Notes show in the app: the playlist page has a Notes drop-down (the playlist's
  notes); while a song plays from the playlist, a Notes tab shows that song's note
  and the playlist's. No notes: no drop-down, no tab. Text: paragraphs, `## ` headings,
  `- ` lists, `**bold**`.
- `POST /api/notes/<name>` `{text}` → `{name, note}`: a song's own note (a lesson, an
  analysis), up to 20000 characters; `""` removes it. Unlike a playlist's song notes it
  shows wherever the song plays: `GET /api/watch/<name>` carries it as `note`, and the
  player's Notes tab shows it first, then the playlist's note on the song (if different)
  and the playlist's notes. Same text format as playlist notes. Notes on files without a
  YouTube id follow moves and renames.
- `POST /api/favorites` `{kind: "artist"|"album"|"song", id, on}`: id is the
  artist name, the album's collection key, or the song's name. Answer: the
  favorites. Hearting something takes away its dislike.
- `POST /api/dislikes`: the same for dislikes (disliking takes away the heart).
- `POST /api/files/delete` `{name}`: deletes one file for good.
- `POST /api/collections/delete` `{key}`: deletes an album or singles folder and
  every file in it (409 while downloads run). Deleting is for good: only when the
  user asked, after they've seen the list.

- `GET /api/settings` → `{cookies: {set, count, youtube, expired}}`: the YouTube
  cookies the user saved in Settings, as counts only. `POST /api/settings/cookies`
  `{text}` (a cookies.txt or a JSON cookie export; 400 without youtube.com cookies) and
  `DELETE /api/settings/cookies` change them: only when the user asks, with their cookies.

A song dislike is kept after its file is deleted (it then matches no file); an
album's goes with its folder.

Playlists reference files (by id, so they survive renames and re-filing); they
never copy or change the music. The web page for a playlist is `/p/<id>`.

## The taste service (agent-sandbox only)

`tg`'s taste commands call a separate service at `$TASTE_URL`
(default `http://127.0.0.1:8766`; code in `taste/`, see `taste/README.md`).
JSON in and out; every question first refreshes marks and plays from TubeGrab.

- `GET /status`: songs indexed, failures, model ready, marked songs.
- `GET /similar?song=ID&n=20&other_artists=1` · `GET /search?q=WORDS&n=20&taste=0..1`
- `GET /taste?which=top|bottom|unsure&n=30&all=1` · `GET /explain?song=ID` · `GET /profile` · `GET /eval`
- `POST /build` `{seeds: [ID], text, n, minutes, taste, discover, variety, per_artist,
  per_album, bpm: [lo, hi], arc: flow|rise|fall|peak, fresh, include_seeds,
  create, title, description, playlist}`: songs (`why`: seed / pick / discover); with
  `create` (or `playlist`: replace that one's songs) it saves the playlist through
  TubeGrab and records what it recommended.
- `POST /discover` `{n, create, title, seed}`
- `GET /changes` (marks and plays since the last snapshot) · `GET /feedback` (per
  playlist it made: hearted / disliked / played since) · `POST /sync` (check TubeGrab now).

Song ids are what `songs` prints (YouTube id, or the library path); a ref like
`<id>:audio` also works.
