# TubeGrab

Self-hosted YouTube (and SoundCloud) library around yt-dlp. A Go server
(`server/`) that runs the yt-dlp and ffmpeg programs, and a React 19 / Vite /
Tailwind v4 / TypeScript UI built with bun. No Python outside `taste/` and `groove/`. Runs in
Docker on a Synology DS223 (aarch64, 2 GB RAM, not upgradable). Public at
tube.putty-ai.com behind Pangolin, which handles login: don't add app auth.

## Layout

- `server/`: all of TubeGrab but the UI. `cmd/tubegrab/main.go` wires the server (and
  `tubegrab grab`, the command-line client); `cmd/tg` is the playlist skill's tool;
  `internal/doc.go` holds the package map (lowest layer first) and `layers_test.go` enforces
  it; the routes are one table in `internal/api/server.go`.
  - Downloads (`internal/download`): yt-dlp only fetches (`-J` to read, `--load-info-json`
    with an exact `-o` to download); where things go (`naming`), album recognition
    (`albums`, MusicBrainz), tags and covers (`tags`, ffmpeg remuxes), lyrics (LRCLIB) and
    "already in the library?" are decided in Go.
  - Every read-modify-write of a `.meta` file takes `p.MetaLock` (a `config.SharedLock`:
    mutex + flock, not re-entrant). Changes reach the index through `meta.MetaChanged`.
- `server/parity/`: the server's answers are pinned. They were recorded once from the Python
  server it replaced (`golden/`) on a committed library of real media (`fixture/`); the test
  builds that library at a fixed path with fixed times, runs the indexer and the server, and
  compares every index table, 193 reads and a script of 81 writes (downloads through a fake
  yt-dlp, `fakeytdlp/`). It is part of `go test ./...`. A deliberate change to an answer:
  `go test ./parity -update`, then review the goldens' diff. A new route: add its requests.
- `web/src/`: `pages/`, `components/`, `api.ts` (every endpoint the UI calls), `store.tsx`.
- `.claude/skills/playlist/`: the playlist skill for agents (`tg`, a wrapper that builds and runs
  `server/cmd/tg`, + the API in `reference.md`); linked into `~/.claude/skills/` on agent-sandbox.
  Keep `reference.md` in step with API changes.
- `taste/`: audio embeddings + taste model, a separate service on agent-sandbox
  (GPU), not in the image. tg's `mix`, `similar`, `discover`… talk to it. See `taste/README.md`;
  its tests: `cd taste && .venv/bin/python -m pytest`.
- `groove/`: practice tracks and song analysis (`bin/groove separate song.m4a --remove bass`;
  `bin/groove analyze song.m4a` for tempo, key and mode, chords, the bass line, a chart and MIDI),
  a Python CLI on agent-sandbox's GPU (BS-RoFormer-SW, ChordFormer, Beat This!, Basic Pitch), not in the image.
  `bin/groove` runs it in its own uv environment; it is linked as `~/.local/bin/groove`. The
  contract (JSON results, exit codes, cache) is `groove/SPEC.md`; its tests:
  `cd groove && .venv/bin/python -m pytest` (the GPU ones skip without CUDA).
- `web/public/sw.js`: service worker. Page loads are network-first, so a new build shows on the next load.
- Library on disk: `Music/<Artist>/<Album (Year)>/NN - Track.m4a`,
  `Music/<Artist>/Singles/`, `Videos/<Channel>/`, `Playlists/<Playlist>/NNN - …`,
  plus `.meta/` (index.json, folders.json, `<id>.json` metadata, thumbnails, library.db).

## Commands

```sh
./run.sh                          # local: build UI and server if needed, serve on :8765
./run.sh --dev                    # the server on :8765 + Vite hot reload :5173
cd server && go vet ./... && go test ./...   # everything, the parity check included (Go: ~/.local/go/bin)
cd server && go test ./parity -update        # rewrite the goldens after a deliberate change
cd web && bun run typecheck
bin/grab links.txt                # queue downloads (tubegrab grab)
bin/groove separate song.m4a --keep drums,bass   # a practice track (groove --help)
bin/groove analyze song.m4a                      # chart, chords (LAB), bass MIDI, JSON
```

`TUBEGRAB_DOWNLOADS=<dir>` points the server at another library; use a copy, never the NAS share.
YouTube cookies (Settings) live in `.meta/cookies.txt` (0600; `TUBEGRAB_COOKIES` overrides): never
send their values back or log them. Each yt-dlp run gets its own copy (`ytdlp.Command`).
`TUBEGRAB_OFFLINE=1` keeps the server off MusicBrainz and LRCLIB; `TUBEGRAB_HOUSEKEEPING=0`
skips the start-up and after-download tidying; `TUBEGRAB_YTDLP` picks the yt-dlp program.

## Tests

- Every bug fix gets a test that fails without the fix. Check it does by undoing the fix.
- Tests sit beside each package (`server/internal/*/…_test.go`). `testlib` gives a throwaway
  offline library (`testlib.New`, `testlib.Add`) and a fake yt-dlp (`testlib.FakeYtdlp`: the
  test binary plays it; call `testlib.FakeYtdlpIfAsked()` in `TestMain`). MusicBrainz and
  LRCLIB are faked with `httptest` servers. Behaviour clients see is also pinned by the
  parity goldens.

## Deploying

- `git push` goes to GitHub (`origin`). `git push nas main` deploys: the NAS
  hook rebuilds the image and restarts the container in about 10–40 s. A failed
  build leaves the running version alone.
- The pre-push hook (`.githooks/pre-push`) runs the UI type check, go vet and the Go tests
  (parity included), and blocks the push on failure. A fresh clone enables it with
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
- Moves, renames and refiling update `index.json` (`meta.IndexMove`) and folder
  records (`moves.CarryFolder`, `meta.ForgetGoneFolders`). A file must never be overwritten: use `meta.Unique`.
- Anything reachable by URL takes untrusted input: resolve paths with `files.SafePath`
  and pass ffmpeg only files whose format was checked (`images.demuxer`).
- The NAS is small: no per-request walks of the library (ask the SQLite index),
  keep ffmpeg runs bounded, and keep downloads at 2 in parallel.
- Video: 720p, AV1/VP9 preferred. AV1 plays fine on the user's devices.

## UI rules

- No text explaining features: no empty-state instructions, dialog subtitles,
  hints or tips. Headings, data and controls only.
- Minimal look, few rounded corners. Destructive and rare actions go in ⋯ menus.
- No "Open on YouTube" buttons.
