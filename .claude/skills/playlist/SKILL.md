---
name: playlist
description: Make or change playlists from the user's TubeGrab music library (their self-hosted YouTube/SoundCloud library on the NAS). Use when they ask for a playlist, a mix, "songs for …", "something like …", a playlist from their favorites or most played, or to add to / reorder / rename one of their playlists. Also for questions about what's in their music library (genres, artists, what they play most, what they dislike), and for clearing out songs or albums they disliked, and for learning their taste: songs that sound like another, music described in words, discovery playlists to rate, what the taste model thinks they'll like.
---

# Playlists from the TubeGrab library

The library lives on the NAS; `tg` (next to this file) reads it and makes
playlists through TubeGrab's API. Playlists only point at files: making one
costs nothing and never touches the music.

```sh
TG=~/.claude/skills/playlist/tg   # (or this skill's folder; it builds itself on first use)
$TG stats                 # start here: size, genres, decades, most played, favorites, playlists
$TG songs -h              # every filter
```

## Steps

1. **Look before choosing.** Run `$TG stats` once. Then narrow with filters
   instead of listing everything: `$TG songs --genre grunge --years 1990-1999`,
   `$TG songs --fav-any --sort plays`, `$TG albums --genre jazz`. Output is
   tab-separated; the first column of `songs` is the song's id.
2. **Choose the songs yourself.** Genres come from MusicBrainz per album (or the
   artist's, when the album has none) and can be missing or broad: use what you
   know about the artists and songs too, and check `albums` when a genre seems
   off. Use only ids that `songs` printed: the playlist can only hold what's in
   the library.
3. **Create it**, ids as arguments or piped one per line:
   ```sh
   $TG create "Rainy Sunday" -d "Slow, warm, mostly acoustic" ID1 ID2 ID3 …
   $TG songs --genre "trip hop" --sort random --limit 25 | $TG create "Trip hop, shuffled" -
   ```
   It prints the playlist's id and link. Give the user the link.
4. **Changing one:** `$TG playlists`, `$TG show ID`, then `add`, `replace` (the
   new full order) or `rename`. There is no delete here: if the user wants one
   gone, say they can delete it from its ⋯ menu.

## Making a good playlist

- **Length:** what they ask for; otherwise about an hour (15–20 songs). The
  `songs` footer gives the total minutes.
- **Variety:** no more than 2–3 songs per artist and 1–2 per album unless they
  ask for one artist, and don't put the same artist back to back.
- **Order matters:** open strong, keep neighbours compatible in tempo and mood,
  build and ease off; don't just sort by artist.
- **Their taste:** favorites (`♥` = hearted song; `·` = from a hearted album or
  artist) and plays (`--sort plays`, `--min-plays`) say what they like.
  "Rediscover" requests: `--not-since 90` or `--unplayed`.
- **Leave out** long mixes and full-album uploads unless asked
  (`--max-minutes 12`), and duplicates (the same song on two albums).
- **Title and description:** short and plain; the description says what it is
  ("90s alternative, loud to quiet"), not how it was made.
- Don't change or rename the user's existing playlists unless asked.

## Notes on a playlist

A playlist can carry notes for the listener: the playlist's own (a Notes drop-down
on its page) and one per song (a Notes tab in the player while that song plays from
the playlist, with the playlist's notes under it). Empty notes show nothing.

```sh
$TG notes ID -f notes.md          # the playlist's notes (replaces them; - reads stdin)
$TG notes ID --songs songs.md     # per song: "## <song id>" then the note; merged
$TG show ID --notes               # read them back
```

Write them for the playlists you make, unless the user says not to. They're read
while listening, so keep them short and worth reading:

- **The playlist:** what ties it together and where it sits in the library (for
  `mix`/embedding-built lists, the region of sound it comes from, in plain words),
  what the taste model expects (high or low, and that marks on low-scoring songs
  teach it the most), a few lines on the scene, era or artists.
- **Each song (2–4 short lines):** something about the artist, the record or the
  players that's worth knowing (who, where, when, a sample or a story); then what
  the model thinks: `taste 87/100`, and what it's close to among their liked songs
  (`$TG explain ID` gives the score, styles, tempo and key, the feel (swing,
  onsets per second, brightness, dynamic range, low end), and the closest liked
  and disliked songs).
- Only facts you're sure of. If unsure about a detail, leave it out rather than guess.
- `**bold**` for a name or two, `## ` headings and `- ` lists in the playlist's notes.
  No headings inside a song note.
- **Dislikes:** `songs` already leaves out disliked songs and the songs of
  disliked albums and artists. Don't add them back (`--with-disliked`) unless
  asked. A dislike rules out only what was marked: a disliked song says
  nothing against its artist or album, so keep choosing their other songs.
  Steer away only from songs that sound like a disliked one.

## The taste model (audio embeddings)

On agent-sandbox a service has listened to every song (CLAP, MERT and
Essentia's Discogs models) and learns the user's taste from their hearts,
dislikes and plays. Every `tg` taste command first picks up new marks and
retrains, so the model is always current; new albums are embedded minutes
after they download. The user's goal: sort through a big library and find
what they actually like, by marking songs as they listen.

```sh
$TG mix --seed ID --minutes 60 --create --title "…"   # sounds like a song, shaped by taste
$TG mix --text "slow, warm, mostly acoustic" -n 20     # a description of the sound
$TG mix --arc rise --bpm 120-135 …                     # energy over the playlist, tempo range
$TG similar ID --other-artists                         # songs that sound like this one
$TG similar ID --sound 1                               # by sound alone (timbre, groove, tempo), whatever the genre
$TG search "dark synth with a driving beat"            # the sound, described in words
$TG taste / --unsure / --bottom                        # its guesses about unmarked songs
$TG explain ID · $TG profile                           # why; what the user leans towards
$TG discover -n 20 --create                            # songs to rate, so it learns
$TG changes · $TG feedback · $TG eval                  # new marks; how its playlists did; accuracy
```

- **For a playlist request, prefer `mix`** over picking from `songs` by hand: it
  scores by sound and taste, keeps artists and albums varied, leaves out dislikes,
  mixes in a few songs the model is unsure of (`why` = `discover`: that's how it
  learns), and orders songs so tempo, key and sound flow. Without `--create` it
  only prints the list: look it over, rerun with other options, then save it.
  Seeds can come from `songs`, `similar` or what the user named.
- **`--sound`** (0–1, default 0.5) says what "like the seed" means: 0 = the same
  kind of music (style, genre, mood, as it would be described), 1 = the same sound
  (timbre, groove, tempo, texture), across genres. Higher for "this feel / this
  groove / this production", lower for "more of this kind of music".
- **`--taste`** (0–1, default 0.5) weighs taste against the seeds or text: lower
  for "exactly like this song", higher for "what I'll like". `--fresh` avoids songs
  it recommended before.
- **When they want help sorting the library**, make a `discover` playlist
  ("Discover · <date>") and tell them to heart or broken-heart songs as they listen.
  Next time, run `changes` and `feedback` first and say briefly what it learned.
- **`taste`** is 0–100: better than that share of the library. `mark` shows why a
  song counts as liked or disliked (heart, album heart, artist heart, played 3×…).
- **Text search** works best with plain words about the sound (instruments,
  mood, tempo, genre). It's rough: check results with what you know.
- Mention `eval` numbers only if asked; they are noisy while there are few marks.
- `the taste service isn't answering`: it runs only on agent-sandbox
  (`systemctl --user status tubegrab-taste`). Everything else in this skill works
  without it.

## Dislikes and deleting

The user marks songs, albums and artists they don't like in the app (a broken heart); the
app only records it. `$TG dislikes` lists them (with album keys and song ids).

When they ask you to clean up or delete what they disliked:

1. Show what would go: `$TG delete ID… --album KEY… --artist NAME` without
   `--yes` lists the files and the count, and deletes nothing.
2. Deleting is for good (no trash). Go ahead only when they've seen that list
   and said yes, or when they named exactly what to delete; then run the same
   command with `--yes`. Never delete things they didn't dislike or name.
3. Downloads must be finished for albums (`Wait for downloads to finish first`):
   try again later.

`$TG dislike|undislike song|album|artist X…` changes the marks, only when they ask.

## When something's off

- `can't reach`: the server is at `$TUBEGRAB_URL` (default: the NAS on the home
  network, `http://192.168.254.10:8765`). Outside the home network the public
  address is behind a login a script can't pass.
- "genres known for 0 of N": the NAS fetches them in the background after a
  start or a download (one request a second); try again later.
- The API itself (for anything `tg` doesn't do): see `reference.md`.
