# groove

Local, GPU-first stem separation for practice tracks: take a song, keep or drop
instruments, get one mixed file (or one file per stem). Runs on agent-sandbox's GPU with
BS-RoFormer-SW (six stems: drums, bass, guitar, vocals, piano, other). Audio never
leaves the machine. The full contract, and the review decisions, are in [SPEC.md](SPEC.md).

```sh
bin/groove separate song.m4a --remove bass            # the band without bass → song.no-bass.m4a
bin/groove separate song.m4a --keep drums,bass        # → song.drums+bass.m4a
bin/groove separate song.m4a --split --output-dir stems --format flac
bin/groove separate song.m4a --keep drums -o practice/drums.m4a --json
bin/groove separate --help                            # every option and example
```

`bin/groove` sets up the environment on first use (`uv sync` in `groove/`) and is also
linked as `~/.local/bin/groove`. The model (700 MB) downloads on the first separation, or
with `groove models download`.

- **Output:** one mix by default; `--split` for separate files. M4A/AAC 320k by default;
  `--codec alac`, `--format flac|wav|mp3`, `--bitrate`. Existing files are never replaced
  without `--overwrite`, and the input never is.
- **Levels:** stems are summed at unity gain; one shared attenuation keeps peaks under
  −1 dBFS. Nothing is normalized per instrument.
- **Speed:** about half real time on the A6000 for a fresh song (a 96 s song takes ~50 s,
  plus ~12 s to load the model). Every song's six stems are cached, so any other
  selection or format of the same song takes about a second.

## For agents

Call the executable with an argument list (never a shell string) and `--json`: stdout is
exactly one JSON object, failures included (`status`, `code`, `message`); progress and
logs go to stderr. Exit codes: 2 bad arguments, 3 bad input, 4 missing dependency, model or
GPU, 5 inference, 6 output collision or write failure. Translate the request into
`--keep` or `--remove` yourself.

## Cache

`~/.cache/groove` (`GROOVE_CACHE_DIR`, or `$XDG_CACHE_HOME/groove`): `stems/` holds six
float32 WAVs per separated song (~200 MB for 4 minutes); `models/` (`GROOVE_MODEL_DIR`) the
weights. `groove cache info` shows sizes; `groove cache clear --scope stems --yes` frees
the separations and keeps the model.

## Tests

```sh
cd groove && .venv/bin/python -m pytest        # unit tests (mocked backend) + GPU integration
cd groove && .venv/bin/python -m pytest -m "not gpu"
```

The integration tests need CUDA and the downloaded model, and are skipped otherwise.

## Not yet

`analyze`, `chords`, `tempo`, `key` and `transcribe` wait for SPEC.md section 11 to be
finished (backends, outputs and report formats).
