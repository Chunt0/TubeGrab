# TubeGrab

Self-hosted YouTube (and SoundCloud) library around yt-dlp. A Go server
(`server/`) with short-lived Python helpers for downloads and the filing rules,
React 19 / Vite / Tailwind v4 / TypeScript UI built with bun. Runs in
Docker on a Synology DS223 (aarch64, 2 GB RAM, not upgradable). Public at
tube.putty-ai.com behind Pangolin, which handles login: don't add app auth.

## Layout

- `server/`: the Go server: HTTP, the SQLite library index, playlists, favorites,
  covers, deletes, the download queue. `cmd/tubegrab/main.go` wires it;
  `internal/doc.go` holds the package map (lowest layer first) and `layers_test.go`
  enforces it; the routes are one table in `internal/api/server.go`. Its lock
  (`config.SharedLock`) flocks the same `.meta` files the Python helpers lock.
- `tubegrab/`: the Python helpers the Go server runs as short-lived child processes:
  - `worker.py`: one download (`python -m tubegrab.worker`, yt-dlp), reporting in JSON lines;
  - `tools.py`: everything that follows the filing rules (moves, collection edits, lyrics
    lookups, tidying, start-up housekeeping, writing tags).
  The filing rules (naming, MusicBrainz albums, mutagen) exist once, in Python, for downloads
  and reorganising alike; don't port them to Go. The module map is in `tubegrab/__init__.py`
  (`tests/test_layers.py` enforces it). Every read-modify-write of a `.meta` file takes
  `_meta_lock` (a `SharedLock`: the server and the helpers write the same files). Changes reach
  the server's index through `meta._on_change` / `meta._on_lib`, which the helpers point at
  their pipe.
- `server/parity/`: the Go server's answers are checked against the Python server it
  replaced. Its answers were recorded once (`golden/`) on a committed library of real media
  (`fixture/`); `parity.py` builds that library at a fixed path with fixed times, runs the Go
  indexer and server, and compares every index table, 193 reads and a script of 81 writes
  (the pre-push hook runs it). A deliberate change to an answer: `parity.py --update`, then
  review the goldens' diff. A new route: add its requests to `parity.py`.
- `web/src/`: `pages/`, `components/`, `api.ts` (every endpoint the UI calls), `store.tsx`.
- `.claude/skills/playlist/`: the playlist skill for agents (`tg.py` + the API in `reference.md`); linked
  into `~/.claude/skills/` on agent-sandbox. Keep `reference.md` in step with API changes.
- `taste/`: audio embeddings + taste model, a separate service on agent-sandbox
  (GPU), not in the image. tg.py's `mix`, `similar`, `discover`… talk to it. See `taste/README.md`;
  its tests: `cd taste && .venv/bin/python -m pytest`.
- `web/public/sw.js`: service worker. Page loads are network-first, so a new build shows on the next load.
- Library on disk: `Music/<Artist>/<Album (Year)>/NN - Track.m4a`,
  `Music/<Artist>/Singles/`, `Videos/<Channel>/`, `Playlists/<Playlist>/NNN - …`,
  plus `.meta/` (index.json, folders.json, `<id>.json` metadata, thumbnails, library.db).

## Commands

```sh
./run.sh                          # local: build UI and server if needed, serve on :8765
./run.sh --dev                    # the server on :8765 + Vite hot reload :5173
cd server && go vet ./... && go test ./...   # Go is in ~/.local/go/bin on agent-sandbox
.venv/bin/python server/parity/parity.py     # the Go server against the recorded answers
.venv/bin/python -m pytest        # the Python helpers' tests (a few seconds, no network)
.venv/bin/python -m pyflakes bin/grab .claude/skills/playlist/tg.py tubegrab tests server/parity/parity.py
cd web && bun run typecheck
```

`TUBEGRAB_DOWNLOADS=<dir>` points the server at another library; use a copy, never the NAS share.
`TUBEGRAB_OFFLINE=1` keeps the helpers off MusicBrainz and LRCLIB; `TUBEGRAB_HOUSEKEEPING=0`
skips the start-up and after-download tidying.

## Tests

- Every bug fix gets a test that fails without the fix. Check it does by undoing the fix.
- Go: tests beside each package (`server/internal/*/…_test.go`); behaviour clients see is
  also pinned by the parity goldens.
- Python: `tests/conftest.py` gives each test an empty library and blocks the network
  (MusicBrainz, LRCLIB and cover art are faked); `index()` writes the bits of the Go server's
  index the helpers read. To replace a function the other modules import, use
  `patch(monkeypatch, name, value)`, which replaces it everywhere.

## Deploying

- `git push` goes to GitHub (`origin`). `git push nas main` deploys: the NAS
  hook rebuilds the image and restarts the container in about 10–40 s. A failed
  build leaves the running version alone.
- The pre-push hook (`.githooks/pre-push`) runs pyflakes, the Python tests, the UI
  type check, go vet, the Go tests and the parity check, and blocks the push on failure. A fresh clone enables it with
  `git config core.hooksPath .githooks`.
- Before deploying, check no download is running:
  `curl -s http://192.168.254.10:8765/api/jobs` must show nothing `queued` or `downloading`.
- Commit and deploy only when asked. Commit messages say why, not just what.
- On the NAS: `/usr/local/bin/docker`, the container is named `tubegrab`, the
  library is at `/volume1/chunt/media/YouTube`. Check after a deploy with
  `ssh root@192.168.254.10 '/usr/local/bin/docker logs --since 2m tubegrab'`.
  Docker needs root there: as the normal user it only prints "permission
  denied", which a `grep` for errors hides.
- Phones report lock-screen track changes and refused plays to the log as
  `[player] …` lines (`POST /api/playerlog`).

## Behaviour to keep

- Audio is always music. Without music metadata, a song goes to
  `Music/<Artist>/Singles` (artist from an "Artist - Song" title, else the channel).
- Fan-upload playlists are recognised as albums via MusicBrainz; answers are cached in `.meta/albums.json`.
- `"placed": "user"` in a file's metadata means the user moved it. Tidy,
  refile and re-download must never move it back.
- Moves, renames and refiling update `index.json` (`_index_move`) and folder
  records (`_carry_folder`, `_forget_gone_folders`). A file must never be overwritten: use `_unique`.
- Anything reachable by URL takes untrusted input: resolve paths with `files.SafePath`
  (Go) / `files._safe_path` (Python), and pass ffmpeg only files whose format was checked
  (`images.demuxer` / `images._image_demuxer`).
- The NAS is small: no per-request walks of the library (ask the SQLite index),
  keep ffmpeg runs bounded, and keep downloads at 2 in parallel.
- Video: 720p, AV1/VP9 preferred. AV1 plays fine on the user's devices.

## UI rules

- No text explaining features: no empty-state instructions, dialog subtitles,
  hints or tips. Headings, data and controls only.
- Minimal look, few rounded corners. Destructive and rare actions go in ⋯ menus.
- No "Open on YouTube" buttons.
