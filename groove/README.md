# groove

Local, GPU-first practice tools: take a song, keep or drop instruments, get one mixed file
(or one file per stem); or analyze it: tempo and bars, key and mode, the chords, and the
bass line, as a practice chart, a LAB file and MIDI. Runs on agent-sandbox's GPU with
BS-RoFormer-SW (six stems: drums, bass, guitar, vocals, piano, other), ChordFormer,
Beat This! and Basic Pitch. Audio never leaves the machine. The full contract, and the
review decisions, are in [SPEC.md](SPEC.md).

```sh
bin/groove separate song.m4a --remove bass            # the band without bass → song.no-bass.m4a
bin/groove separate song.m4a --keep drums,bass        # → song.drums+bass.m4a
bin/groove separate song.m4a --split --output-dir stems --format flac
bin/groove separate song.m4a --keep drums -o practice/drums.m4a --json
bin/groove separate --help                            # every option and example

bin/groove analyze song.m4a                 # song.chart.md, song.chords.lab, song.bass.mid, song.analysis.json
bin/groove chords song.m4a                  # song.chords.lab (start, end, chord)
bin/groove tempo song.m4a                   # 107.1 BPM, 4/4
bin/groove key song.m4a                     # Eb Dorian (the notes of Db major)
bin/groove transcribe song.m4a --instrument bass    # song.bass.mid
```

`bin/groove` sets up the environment on first use (`uv sync` in `groove/`) and is also
linked as `~/.local/bin/groove`. Models download on first use, or with `groove models
download --model ID`: `bs-roformer-sw` (700 MB), `chordformer` (5 × 74 MB), `beat-this`
(80 MB); Basic Pitch comes with its package. Every file is checked against a pinned SHA-256.
ChordFormer's repository states no licence and its authors removed the weights from its
latest version: they're fetched from the last commit that has them, for local use only.

- **Output:** one mix by default; `--split` for separate files. M4A/AAC 320k by default;
  `--codec alac`, `--format flac|wav|mp3`, `--bitrate`. Existing files are never replaced
  without `--overwrite`, and the input never is.
- **Levels:** stems are summed at unity gain; one shared attenuation keeps peaks under
  −1 dBFS. Nothing is normalized per instrument.
- **Speed:** about half real time on the A6000 for a fresh song (a 96 s song takes ~50 s,
  plus ~12 s to load the model). Every song's six stems are cached, so any other
  selection or format of the same song takes about a second.

## Analysis

- **Chords:** ChordFormer's five models averaged, then an HMM picks the chord sequence
  (`--vocabulary`: triads to 13ths and inversions by default). Labels are Harte syntax
  (`Eb:min7`); the chart and summaries use symbols (`Ebm7`).
- **Tempo and bars:** Beat This! on the full mix. Steady or drifting tempo, meter, a pickup,
  and every bar's start; sections it tracked at double tempo are thinned and stray downbeats
  ignored, so the bars stay regular.
- **Bass line:** Basic Pitch on the separated bass, reduced to one note at a time, each note
  placed by bar, beat and sixteenth.
- **Key:** the major scale whose notes the music, the bass and the chords use most, centred
  on what the bass plays on the One and the chords dwell on, so a two-chord vamp reads as a
  mode (E Dorian), with "or" when two centres are close.
- **Speed:** a new 4-minute song took 2 min 23 s on the A6000 (shared with another job at
  the time), most of it the separation, which `separate` then reuses; every stage is cached,
  so a second run takes under a second. About 4 GB of RAM.

## For agents

Call the executable with an argument list (never a shell string) and `--json`: stdout is
exactly one JSON object, failures included (`status`, `code`, `message`); progress and
logs go to stderr. Exit codes: 2 bad arguments, 3 bad input, 4 missing dependency, model or
GPU, 5 inference, 6 output collision or write failure. Translate the request into
`--keep` or `--remove` yourself.

## Cache

`~/.cache/groove` (`GROOVE_CACHE_DIR`, or `$XDG_CACHE_HOME/groove`): `stems/` holds six
float32 WAVs per separated song (~200 MB for 4 minutes); `analysis/` small JSON results per
stage; `models/` (`GROOVE_MODEL_DIR`) the weights. `groove cache info` shows sizes; `groove cache clear --scope stems --yes` frees
the separations and keeps the model.

## Tests

```sh
cd groove && .venv/bin/python -m pytest        # unit tests (mocked backend) + GPU integration
cd groove && .venv/bin/python -m pytest -m "not gpu"
```

The integration tests need CUDA and the downloaded model, and are skipped otherwise.

Unit tests fake the models; `test_analysis_integration.py` runs the real ones on a
synthetic song with known tempo, chords, key and bass line.
