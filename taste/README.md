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
| CLAP (512) | `laion/larger_clap_music_and_speech`, 10 s windows | style side of "sounds like", and text search (audio and text share the space) |
| MERT low layers (1024) | `m-a-p/MERT-v1-330M`, layers 0–7 averaged | sound side: timbre, pitch, attack |
| MERT texture (1024) | the same layers' spread over time | sound side: steady against busy, changing parts |
| MERT high layers (1024) | layers 16–23 averaged | style side: what the sound adds up to |
| EffNet (1280) + 400 styles | Essentia Discogs-EffNet | style side, readable styles |
| rhythm (40) | `sonic.py`: tempo on a circle (half / double time meet), beat steadiness, onset rate, the groove (where in the beat sound starts, 12 steps: straight and swung), periodicity at ¼…4 beats, where the beat's energy sits (6 bands) | sound side |
| timbre (59) | `sonic.py`: MFCC mean and spread, brightness, roll-off, flux, flatness, noisiness, spectral contrast, dynamic range | sound side |
| arc (27) | `sonic.py`: loudness, brightness and busyness over the song's eighths | sound side: how it develops |
| moods, instruments, danceable, voice… | Essentia heads on EffNet | taste profile in words, playlist energy |
| tempo, key, loudness; swing, onsets/s, brightness, low end | Essentia; `sonic.py` | playlist order (tempo, Camelot key); `explain` |

Windows: one per ~40 s of the song (1 to 8), skipping the first and last tenth.
Revisions of both Hugging Face models are pinned (`config.py`); MERT runs code
from its repo, read before pinning. `larger_clap_music` would be the obvious
choice but its text side is broken (every description embeds to about the same
vector), so text search uses `music_and_speech`.

Each block records what made it (`service.made_by`: model, revision, layers,
`sonic.VERSION`). When that changes, the next start drops just that block and the
indexer redoes it, running only the stages it needs (Essentia, measurements, CLAP,
MERT). A song stays in the space while a block is missing: that block counts as
the library's average for it.

## Sound or style

"Sounds like" mixes the blocks with two weight profiles (`config.py`): STYLE (CLAP,
EffNet, MERT's high layers: what kind of music it is, close to how it would be
described or tagged) and SOUND (MERT's low layers and texture, rhythm, timbre, arc:
what it sounds like, whatever it's called). The `sound` dial (0..1, default 0.5)
mixes them, for `similar` and for a mix's seeds.

Why: the learned embeddings average a song into a texture. Before the sound side,
nearest neighbours shared a genre tag 89 % of the time but were barely closer in
tempo than random songs (0.18 octaves against 0.24). `taste bench` measures this on
the library (same artist, same album, shared MusicBrainz genre, tempo, loudness and
rhythm gaps; per dial setting and per block) and keeps every run, to compare
changes against.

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
.venv/bin/taste status                 # or: tg.py taste-status (blocks: share of songs indexed)
.venv/bin/taste bench                  # what neighbours share, per dial setting and block
.venv/bin/python -m pytest             # tests (no GPU, no network)
```

The service runs with `HF_HUB_OFFLINE=1` (models come from the local cache, no
requests at start). After changing a model in `config.py`, download it once:
`HF_HUB_OFFLINE=0 .venv/bin/python -c "from taste.embed import Clap, Mert; Clap(); Mert()"`.

Data: `~/.local/share/tubegrab-taste/taste.db` (`TASTE_DATA` moves it). A full
index of ~10,000 songs takes about 1.5 hours on 18 workers; the CPU side
(download, decode, EffNet, tempo, key, measurements) is the limit. Workers use one thread each: more
threads per worker only fight over the cores.

Without a GPU it runs on the CPU by itself: MERT in 32-bit floats (16-bit is emulated on
CPUs without native support, 7× slower), the models on most of the cores and a quarter
left for the workers. About 7 s a song (500 an hour) on agent-sandbox's 20 cores, so a
full index takes about a day. Its vectors match the GPU's (cosine 1.0000), so songs
indexed either way share the space and nothing is redone.
