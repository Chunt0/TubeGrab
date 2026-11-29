# taste: audio embeddings and a taste model for the TubeGrab library

Runs on agent-sandbox (it has the GPU), never in the app's Docker image
(`.dockerignore` leaves this folder out). It reads the library through
TubeGrab's HTTP API and writes nothing to the NAS except playlists.

```
TubeGrab (NAS)                         this service (agent-sandbox, 127.0.0.1:8766)
  /api/events ──────────────────────▶  follow: library changed / job finished → sync
  /api/files, /media/… ─────────────▶  indexer: new songs → CPU workers → GPU → SQLite
  /api/favorites, /api/dislikes,  ──▶  every question: refresh marks + plays, retrain
  plays                                 when they changed
  /api/playlists ◀──────────────────   mix / discover --create
                                        ▲
                     tg.py (playlist skill) ── similar, search, taste, mix, discover…
```

## What each song gets

| | from | used for |
|---|---|---|
| CLAP (512) | `laion/larger_clap_music_and_speech`, 10 s windows | sounds-like, and text search (audio and text share the space) |
| MERT (1024) | `m-a-p/MERT-v1-330M`, all layers averaged | sounds-like (timbre, structure) |
| EffNet (1280) + 400 styles | Essentia Discogs-EffNet | sounds-like, readable styles |
| moods, instruments, danceable, voice… | Essentia heads on EffNet | taste profile in words, playlist energy |
| tempo, key, loudness | Essentia | playlist order (tempo, Camelot key) |

Windows: one per ~40 s of the song (1 to 8), skipping the first and last tenth.
Revisions of both Hugging Face models are pinned (`config.py`); MERT runs code
from its repo, read before pinning. Changing a model or revision re-embeds just
that model's vectors on the next start. `larger_clap_music` would be the obvious
choice but its text side is broken (every description embeds to about the same
vector), so text search uses `music_and_speech`.

## The taste model (`model.py`)

- Labels: song heart / dislike (weight 3) beats album (1 per song) beats artist
  (1 per song, at most 20 per artist), then "played 3+ times" (0.5). Unmarked
  songs are a light background (positive-unlabelled learning).
- `p`: logistic regression on a 192-dim PCA of all the blocks (fitted on the
  whole library). `knn`: nearness to the closest liked songs minus disliked ones.
  `taste` = mean of both as percentiles (0–100). `unsure` = spread over a
  bootstrap ensemble: discovery picks songs where a mark teaches it the most.
- `eval` holds out whole artists (AUC: liked vs library, liked vs disliked).
- `profile` fits a second, readable model on the tags alone.

## Playlists (`playlist.py`)

Relevance (seed songs and/or a CLAP text query) blended with taste, greedy
picks with a variety penalty and per-artist / per-album caps, a share of
discovery picks, then an order: nearest-neighbour path on a transition cost
(sound + tempo with half/double time + Camelot key + same artist back to back),
improved with 2-opt; arcs (`rise`, `fall`, `peak`) add an energy target.

## Running it

```sh
./fetch-models.sh                      # Essentia models into models/ (once)
uv sync                                # .venv with torch, transformers, essentia
ln -sf ~/TubeGrab/taste/tubegrab-taste.service ~/.config/systemd/user/
systemctl --user daemon-reload && systemctl --user enable --now tubegrab-taste
journalctl --user -u tubegrab-taste -f # what it's doing
.venv/bin/taste status                 # or: tg.py taste-status
.venv/bin/python -m pytest             # tests (no GPU, no network)
```

The service runs with `HF_HUB_OFFLINE=1` (models come from the local cache, no
requests at start). After changing a model in `config.py`, download it once:
`HF_HUB_OFFLINE=0 .venv/bin/python -c "from taste.embed import Clap, Mert; Clap(); Mert()"`.

Data: `~/.local/share/tubegrab-taste/taste.db` (`TASTE_DATA` moves it). A full
index of ~8,000 songs takes a little over an hour on 18 workers; the CPU side
(decode, EffNet, tempo, key) is the limit. Workers use one thread each: more
threads per worker only fight over the cores.
