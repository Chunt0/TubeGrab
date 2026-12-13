# Groove — Technical Specification

- **Executable:** `groove`
- **Scope:** local, GPU-first music stem separation and musical analysis for musicians and AI agents.

## Review notes (2026-12-08)

Checked against `audio-separator` 0.49.1, the BS-RoFormer-SW checkpoint and FFmpeg 6.1 on
agent-sandbox (RTX A6000, 46 GB). Where the original text was ambiguous or wrong, the decision
below is binding and the sections that follow have been amended to match.

1. **Section 11 was incomplete.** The original text stopped after the second row of its backend
   table. v1 shipped `separate`, `models` and `cache` only. Section 11 was completed on 2026-12-13
   (backends, options, result fields, reports, models and environments) and the analysis
   subcommands are now implemented to it; its decisions are marked **Decided** there.
2. **The backend changes stem gain.** `normalization_threshold` cannot exceed 1.0, and the library
   scales the input mix, and then *each stem independently*, whenever a peak exceeds it. AAC decodes
   routinely peak above 1.0 (a test track peaked at 1.23). Resolution (Section 5.4): groove attenuates
   the input by a recorded factor so the mix peaks at 0.5 (−6 dBFS), checks that no stem reached the
   normalization threshold (retrying with 12 dB more headroom if one did), then restores the factor.
   An integration test checks gain preservation.
3. **Overlap must be passed explicitly.** Without `mdxc_params.overlap`, the library uses the
   checkpoint's own `num_overlap`, which is 2 for this model. groove always passes 8.
4. **The `[gpu]` extra only adds `onnxruntime-gpu`**, which this PyTorch model does not use; it logs a
   harmless `libcurand` warning on stderr. Kept as specified, to stay on the tested install.
5. **Measured cost:** a 96 s song separates in about 48 s on the A6000 at overlap 8 with FP32,
   using 1.5 GB of GPU memory, plus about 12 s to load the model.
6. **Location:** the project lives in `TubeGrab/groove/` (its own uv environment, like `taste/`), and
   `TubeGrab/bin/groove` is a small wrapper, so agents run `bin/groove` the way they run `bin/grab`.
   It is not part of the NAS image.
7. **Clarifications** (added to Section 4.1):
   - `-o` is rejected with `--split`.
   - With neither `--keep` nor `--remove`, `--split` is required; without it, the error is
     `NO_SELECTION` (exit 2).
   - Valid MP3 bitrates are 64, 80, 96, 112, 128, 160, 192, 224, 256 and 320. AAC accepts any
     integer from 64 to 320.
   - `groove cache clear` without `--yes` is an argument error (exit 2).
   - The single model ID is `bs-roformer-sw`.
8. **Post-encode clipping:** if a decoded export clips, the shared gain is lowered by 0.5 dB and every
   requested file is re-encoded, up to 4 times. After that the command fails with `OUTPUT_CLIPPING`.

## 1. Objective

Build a lightweight, local Python CLI that extracts or combines musical stems from an existing
audio file. Its primary use is generating backing tracks for bass practice, but any combination of
supported instruments must be available to a human or an AI agent through a single command.

Expose one installed executable, `groove`, with independent subcommands for stem separation,
complete musical analysis, chord recognition, tempo, key estimation and bass transcription. All
subcommands share audio decoding, model management, caching and result contracts. Load only the
engines required by the requested operation.

Prioritize separation and analysis quality over inference speed or GPU memory consumption. Do not
build a web UI, API server, database, agent, or custom model training pipeline.

## 2. Technology and model

- **Python 3.11** for the main CLI, packaged via `pyproject.toml` with a single installed console
  command (`groove = groove.cli:main`). Use separately pinned backend environments where dependency
  constraints conflict (see Section 11).
- **argparse** with subparsers; a small dependency footprint; explicit validation and consistent
  error handling across subcommands.
- **`audio-separator[gpu]`** (Python Audio Separator) for model inference, pinned to a tested release
  with `separate_numpy()` (0.49.1).
- **PyTorch with CUDA** for NVIDIA GPU inference.
- **FFmpeg** for decoding input and exporting M4A, FLAC, WAV or MP3; **FFprobe** for output validation.
- **NumPy** for mixing and **SoundFile** for lossless internal stem caching.
- **pytest** for automated tests.

**Default model:** BS-RoFormer-SW by jarredou, checkpoint `BS-Roformer-SW.ckpt`, configuration
`BS-Roformer-SW.yaml`.

It is a high-performing, publicly available six-stem checkpoint that covers every required
instrument in one inference pass. Published MVSep Multisong SDR scores include 14.11 dB for drums and
14.62 dB for bass. It is not necessarily the highest-scoring specialist model for every instrument.

Use the actual registered model filename, not the library's default vocal-only model. Download and
verify the checkpoint through the library on first use and keep it in a persistent local model
directory. Record the tested dependency versions and checkpoint/configuration hashes. Verify the
model's licence before redistribution.

| File | SHA-256 |
|---|---|
| `BS-Roformer-SW.ckpt` | `24e7d35ee9c64415673d3fd33e06a67cac2c103c5df6267ba1576459c775916e` |
| `BS-Roformer-SW.yaml` | `b558996f1e25eb48798bd6502505a5de94c4f966d6edfb1a0420f06cc40b501a` |

## 3. Supported stems

| Stem | Contents |
|---|---|
| `drums` | Drum kit and percussion as classified by the model |
| `bass` | Bass instruments |
| `guitar` | Guitar |
| `vocals` | Singing and vocal material |
| `piano` | Piano |
| `other` | Remaining instruments and sounds, such as synths, horns or strings |

These are estimated musical sources, not original studio multitracks. Instruments not in the list
cannot be reliably isolated individually. Some bleed and artifacts are expected.

## 4. Unified CLI contract

```
groove --help
groove --version
groove separate INPUT [OPTIONS]
groove analyze INPUT [OPTIONS]
groove chords INPUT [OPTIONS]
groove tempo INPUT [OPTIONS]
groove key INPUT [OPTIONS]
groove transcribe INPUT --instrument bass [OPTIONS]
groove models list [--json]
groove models download [--model ID] [--json]       # bs-roformer-sw, chordformer, beat-this, basic-pitch
groove cache info [--json]
groove cache clear --scope {stems,analysis,all} --yes [--json]
```

`separate` renders audio; `analyze` coordinates the full musical analysis; the narrower analysis
subcommands run the same underlying stages without unrelated models. There are no separate stem or
chord executables. All operational subcommands support `--help` and `--json`. Use `--device`,
`--no-cache`, `--output-dir` and `--overwrite` consistently where they apply. Do not accept options
that do not apply to the selected operation. Keep subcommand names and machine-readable fields stable.

### 4.1 Stem separation

```
groove separate INPUT [--keep STEMS | --remove STEMS] [-o OUTPUT]
                [--split] [--output-dir DIRECTORY] [--format {m4a,flac,wav,mp3}]
                [--codec {aac,alac}] [--bitrate KBPS]
                [--no-cache] [--device {cuda,cpu}] [--json] [--overwrite]
```

- **`INPUT`:** an existing local audio file. M4A is required; WAV, FLAC and MP3 are also supported
  through FFmpeg.
- **`--keep`:** comma-separated stems to include.
- **`--remove`:** comma-separated stems to exclude; every other stem is kept.
- `--keep` and `--remove` are mutually exclusive. Reject empty selections, unknown or duplicate
  identifiers, and removing every stem. Match identifiers case-insensitively and trim whitespace.
- With neither, `--split` is required and all six stems are exported (otherwise `NO_SELECTION`).
- By default, output **one mixed track**, even when several stems are selected.
- **`--split`:** export the selected stems individually instead of mixing them. Not combinable with `-o`.
- **`-o` / `--output`:** explicit output file for mixed mode. A supported extension selects the format
  when `--format` is omitted. Reject unsupported extensions and conflicts with an explicit `--format`.
- **`--output-dir`:** directory for automatically named outputs; mutually exclusive with `--output`.
  Defaults to the input file's directory.
- **`--format`:** `m4a` (default unless inferred from `-o`), `flac`, `wav` or `mp3`; applies to mixed
  and split output.
- **`--codec`:** M4A only: `aac` (default) or `alac` (lossless). Rejected with other formats.
- **`--bitrate`:** kbps for AAC or MP3, default 320. AAC: any integer 64–320. MP3: 64, 80, 96, 112, 128,
  160, 192, 224, 256 or 320. Rejected for ALAC, FLAC and WAV. Lossless formats use 24-bit PCM.
- **`--device`:** `cuda` by default; `cpu` only when requested. Never fall back to CPU silently.
- **`--no-cache`:** bypass the separated-stem cache for this run; model weights stay cached.
- **`--json`:** machine-readable output (Section 7).
- **`--overwrite`:** allow replacing existing output files. Never overwrite the input, including
  through a resolved symlink.

`--help` lists every valid stem and examples.

**Examples**

```sh
groove separate song.m4a --keep drums                      # only drums
groove separate song.m4a --keep drums,bass                 # one backing track: drums + bass
groove separate song.m4a --keep drums,guitar,vocals        # no bass, piano or other
groove separate song.m4a --remove bass                     # the whole band except bass
groove separate song.m4a --remove bass,vocals
groove separate song.m4a --keep drums,bass --split         # two files
groove separate song.m4a --split --output-dir ./stems      # all six stems
groove separate song.m4a --keep drums -o ./practice/drums.m4a --json
groove separate song.m4a --keep drums --codec alac         # lossless M4A
groove separate song.m4a --keep drums --format flac
groove separate song.m4a --keep drums,bass -o practice.wav # WAV from the extension
groove separate song.m4a --split --format flac
groove separate song.m4a --remove bass --format mp3 --bitrate 192
```

**Default names:** the input filename without its extension plus a suffix in canonical order
(`drums, bass, guitar, vocals, piano, other`): `song.drums.m4a`, `song.drums+bass.m4a`,
`song.no-bass.m4a`, `song.no-bass+vocals.m4a`. Split mode: `song.drums.m4a`, `song.bass.m4a`, …
The extension follows the resolved format (`song.drums.flac`).

## 5. Audio processing and inference

1. **Validate first.** Arguments, input readability and output destinations are checked before
   inference. Existing destinations are refused unless `--overwrite` is given.
2. **Decode** the first audio stream with FFmpeg to stereo 44.1 kHz float32 PCM. Do not alter tempo,
   pitch or channel balance. Mono is duplicated to stereo; more than two channels is rejected.
3. **Cache lookup.** Use a valid cached six-stem result if there is one. Otherwise check the device,
   load the exact model through the Separator API and run inference once for all six sources.
   Normalize the library's labels to the canonical identifiers and check that all six are present.
4. **Inference settings:** FP32, model-native segment length, zero pitch shift, overlap of 8
   prediction windows (`mdxc_params.overlap=8`, 87.5%), batch size 1. Use `separate_numpy()` with no
   single-stem filter. **Gain:** the backend's normalization cannot be turned off, so groove scales
   the input by `g = 0.5 / peak` when its peak is above 0.5 and sets `normalization_threshold=1.0`,
   `amplification_threshold=0.0`. If any returned stem peaks at or above 1.0 (the sign the backend
   normalized it), it retries once with `g` reduced by 12 dB, then fails with `GAIN_NOT_PRESERVED`.
   Stems are divided by `g` afterwards. Arrays stay float32 throughout.
5. **Check the stems:** finite samples, stereo, a common sample rate and the input's frame count.
   Only documented model padding may be trimmed; never stretch or shift a stem. Fail on unexplained
   differences.
6. **Cache, then select.** Mixed output sums the selected stems sample by sample at unity gain in
   floating point. Split output exports each selected stem. `--remove` sums the kept stems; it never
   subtracts from the original mix.
7. **Headroom:** if the output's peak exceeds −1 dBFS, apply one uniform attenuation to the mix (or one
   shared attenuation across all split stems). No per-instrument normalization, compression or
   amplification of quiet stems.
8. **Export** stereo 44.1 kHz with FFmpeg, encoding once from the floating-point mix:

   | Format | Codec | Default quality | FFmpeg options |
   |---|---|---|---|
   | M4A (default) | AAC-LC | 320 kbps | `-c:a aac -profile:a aac_low -b:a 320k` |
   | M4A + `--codec alac` | ALAC | lossless, 24-bit | `-c:a alac -sample_fmt s32p -bits_per_raw_sample 24` |
   | FLAC | FLAC | lossless, 24-bit | `-c:a flac -sample_fmt s32 -bits_per_raw_sample 24` |
   | WAV | PCM | uncompressed, 24-bit | `-c:a pcm_s24le` |
   | MP3 | MP3 | 320 kbps | `-c:a libmp3lame -b:a 320k` |

   The requested bitrate replaces 320k for lossy formats. M4A uses the MP4 audio container. Temporary
   files carry the resolved extension, live in the destination directory and are published
   atomically.
9. **Validate every export with FFprobe:** container, codec, duration (within codec framing),
   sample rate, channels and, for lossless output, 24-bit precision. Decode it and check for
   clipping; if it clips, lower the shared gain by 0.5 dB and re-encode every requested file (up to
   4 times, then `OUTPUT_CLIPPING`). Never report success until every file exists and reopens.
   Remove temporary files on failure.

Lossless output avoids another lossy encode but cannot restore what the source or the separation
lost. The quality settings are starting points, to be validated on representative recordings.
Do not silently reduce quality or switch models on GPU out-of-memory errors.

## 6. Cache

All six raw, aligned float32 stems are cached after a successful separation, so later requests for
the same song mix instantly without the GPU.

- **Location:** `$GROOVE_CACHE_DIR`, else `$XDG_CACHE_HOME/groove`, else `~/.cache/groove`.
- **Model weights:** `models/` under the cache, or `$GROOVE_MODEL_DIR`.
- **Key:** SHA-256 over the input file's SHA-256, the checkpoint and config hashes, the decoder and
  backend versions, and every effective inference setting (device and precision included),
  serialized deterministically. Output format, codec and bitrate are not part of it.
- **Entry:** six float32 WAV files and a JSON manifest (key, stems, sample rate, frame count, settings).
- An incomplete or invalid entry is a miss. Entries are written to a temporary directory and
  published only after all six stems validate, under a per-key lock.
- `--no-cache` neither reads nor writes separated stems.
- No database, eviction service or background process. `groove cache clear --scope stems --yes`
  removes separations and keeps model weights.

## 7. Agent integration

The tool is non-interactive: no menus, natural-language parsing, prompts or GUI. The calling agent
translates a request into `--keep` or `--remove`, and runs the executable with an argument array,
never a shell string built from untrusted filenames.

With `--json`, stdout carries exactly one JSON object per invocation, failures included. Progress,
model downloads, third-party logging and diagnostics go to stderr. Human mode prints the output
path(s) to stdout. `--help` and `--version` are exempt.

Success:

```json
{
  "schema_version": 1,
  "command": "separate",
  "status": "success",
  "input": "/music/song.m4a",
  "model": "BS-Roformer-SW.ckpt",
  "stems": ["drums", "bass"],
  "mode": "mix",
  "outputs": ["/music/song.drums+bass.m4a"],
  "format": "m4a",
  "codec": "aac",
  "bitrate_kbps": 320,
  "sample_rate": 44100,
  "channels": 2,
  "cache_hit": false
}
```

Failure:

```json
{
  "schema_version": 1,
  "command": "separate",
  "status": "error",
  "code": "CUDA_UNAVAILABLE",
  "message": "CUDA is unavailable; install a compatible PyTorch CUDA build."
}
```

Paths are absolute. `bitrate_kbps` is `null` for lossless exports. Field names and error codes are
stable. Every envelope has `schema_version` and `command` (`null` if parsing fails before a
subcommand is known). Management commands use the same envelope with their own fields. `--json` is
detected before normal parsing so argument errors also produce one JSON object.

| Exit code | Meaning |
|---|---|
| 0 | Success |
| 2 | Invalid arguments or stem selection |
| 3 | Missing, unreadable or unsupported input; decode failure |
| 4 | Missing dependency, model initialization/download failure or unavailable device |
| 5 | Inference failure or invalid stem output |
| 6 | Output collision or write failure |
| 130 | Interrupted by user |

No embedded LLM or MCP server in v1.

## 8. Project structure

```
groove/
  pyproject.toml
  README.md
  SPEC.md
  src/groove/
    __init__.py
    cli.py          # argument parsing, validation, result contract
    separator.py    # model loading and inference
    audio.py        # FFmpeg decoding, mixing and export
    cache.py        # shared local stem cache
    commands/       # thin subcommand handlers; no inference logic
      separate.py
      models.py
      cache.py
    analysis/       # Section 11: pipeline (stages + cache), chordformer, rhythm, bass, key,
                    #   theory, reports (LAB, Markdown, MIDI), vendor/ (MIT chord decoder)
    commands/analysis.py
    models.py       # pinned model registry and local model acquisition
    output.py       # result envelope and atomic file publishing
    config.py       # shared configuration and defaults
  tests/
    test_cli.py
    test_audio.py
    test_cache.py
    test_analysis.py      # stages, reports and commands with the models faked
    test_integration.py   # GPU; skipped without CUDA
    test_analysis_integration.py  # GPU: the real analysis models on a synthetic song
```

## 9. Acceptance criteria

- Installs in an isolated environment and runs as `groove`.
- Decodes AAC and ALAC M4A inputs and uses CUDA for fresh separations by default.
- All six stems and any nonempty combination; one mixed file by default, separate files only with
  `--split`. `--remove bass` keeps the other five; `--keep drums,guitar,vocals` mixes exactly those three.
- Changing only the selection, format, codec or bitrate reuses the cached separation; changing the
  input content or inference settings invalidates it.
- Default output is `.m4a` AAC-LC at 320 kbps. Overrides produce 24-bit ALAC, 24-bit FLAC, 24-bit
  WAV or MP3, with configurable lossy bitrates. Every format and codec is verified with FFprobe and by
  decoding. Tests cover format inference from `-o`, explicit formats in mixed and split modes, and
  rejection of conflicting extensions, codecs and bitrates. Outputs have the expected sample rate,
  duration, channels, no clipped samples, and preserved relative levels (tested with synthetic
  arrays of known amplitude).
- JSON is parseable without filtering stderr; errors exit nonzero and never list incomplete results.
- Existing files and the input are protected. Spaces, Unicode and shell metacharacters in filenames
  work, and no shell is ever invoked.
- CPU-only unit tests with a mocked backend; a real GPU integration test on a short, legally usable
  stereo recording that confirms the exact checkpoint and repeated selections.
- Listening checks on funk, jazz and rock (drums only, bassless, mixed) for bleed, transients and
  artifacts. Benchmark SDR is not a guarantee for every song.
- After the first model download, everything works offline; audio never leaves the machine.

## 10. References

- Python Audio Separator: https://github.com/nomadkaraoke/python-audio-separator
- Model registry: https://github.com/nomadkaraoke/python-audio-separator/blob/main/audio_separator/models.json
- MVSep six-stem announcement and benchmark: https://www.mvsep.com/news/64
- Multisong leaderboard: https://mvsep.com/quality_checker/multisong_leaderboard

## 11. Musical analysis

`groove analyze` analyzes a recording to produce a timestamped chord progression and a synchronized
practice chart, with rhythmic and bass-note information. It must work without web search, cloud
inference, an LLM or a paid API. The calling agent can use the structured output to explain harmony,
suggest exercises, or run `groove separate` for a backing track from the same recording.

Text marked **Decided** completes the original, which stopped after the second row of the table.

### 11.1 Backends

| Task | Backend | Input |
|---|---|---|
| Instrument separation | The BS-RoFormer-SW pipeline and shared stem cache | the song |
| Chord recognition | ChordFormer, five-checkpoint ensemble with HMM decoding | the full mix |
| Beat, downbeat and tempo | **Decided:** Beat This! `final0` (CPJKU, ISMIR 2024), no DBN | the full mix |
| Key | **Decided:** a scale fit and a centre (11.5); no model of its own | stems, bass notes, bars, chords |
| Bass transcription | **Decided:** Basic Pitch ICASSP 2022 (Spotify), ONNX, reduced to one line | the bass stem |

**Decided, ChordFormer:** source `github.com/mwaseemrandhawa/ChordFormer` (the paper's first author's
account; IEEE TASLP 2026, doi 10.1109/TASLPRO.2025.3646468). The five fold checkpoints
`chordformer_head16(1.0,1.0)_s0…s4.best.sdict` were removed from the repository's tip on 2026-09-18;
groove fetches them from commit `3da11c078c802b3f5a2ff0f6f8ec184a41537844` and checks each SHA-256
(in `models.py`). **The repository states no licence**: the weights are for local use and are never
redistributed. The network is rebuilt in `analysis/chordformer.py` so the checkpoints load with
`strict=True`; the HMM decoder and chord structure code are MIT-licensed code from Music X Lab's
ISMIR 2019 repository, which ChordFormer builds on, kept in `analysis/vendor/` with its licence.
Features match the original exactly (mono 22.05 kHz with librosa's `kaiser_best` resampler, hybrid
CQT from F#0, 36 bins per octave, 288 bins, hop 512, dB to the maximum, bins 18–269). Checked
against the authors' code (librosa 0.9.2, PyTorch 2.2.2, CPU) on a 4-minute song: identical chord
labels on every frame.

**Decided, Beat This!:** MIT code from PyPI (`beat-this==1.1.0`); checkpoint `final0.ckpt` from the
authors' server, SHA-256 pinned. Beat times come on its 20 ms frame grid, so consecutive intervals
wobble by a frame. On six funk recordings the downbeats alternated between 2- and 4-beat bars on
one (Hair, reported as 2/4): the meter is the most common bar length and odd bars are listed in
`irregular_bars`. **Clean-up (added 2026-12-13):** the tracker sometimes follows a busy hi-hat
at twice the tempo for a section (Khruangbin's August 10, 1:40–2:58) and scatters downbeats
there. groove takes the song's beat length as the duration-weighted median interval, drops
beats closer than 0.7 of it to the last kept one (continuing the grid before them), and then
places downbeats every `beats_per_bar` beats, changing phase only where three detected
downbeats in a row agree on a new one. The raw tracker output is what's cached; the clean-up
runs on every read. `beats_dropped` and `downbeats_moved` report what it changed.

**Decided, Basic Pitch:** `basic-pitch==0.4.0` (Apache-2.0) with its bundled ONNX model, run by
onnxruntime on the CPU in every `--device` mode (the model is small; its other backend, TensorFlow,
needs NumPy 1 and is excluded with a uv override). Settings: onset 0.5, frame 0.3, notes ≥ 50 ms,
28–500 Hz. Reduced to a bass line: detections quieter than 0.6 × the 20th percentile of amplitudes
are dropped, of notes starting within 30 ms the lowest strong one is kept (overtones go), and a note
ends where the next begins.

**Decided, environments:** one environment. The analysis packages install beside `audio-separator`
with NumPy 2 and PyTorch 2.15 (`beat-this`, `basic-pitch` without TensorFlow, `mido`,
`setuptools<81` for `resampy`'s `pkg_resources`); no separately pinned backend environment is
needed. If a future backend conflicts, it gets its own uv project run as a subprocess.

### 11.2 Commands

**Decided.** Every analysis command takes `INPUT`, `--device {cuda,cpu}` (default cuda, never
falls back), `--no-cache` and `--json`; those that write files take `--overwrite`. Destinations are
checked before any work, as for `separate`, and are never the input.

```
groove analyze INPUT [--output-dir DIR] [--reports json,lab,md,mid] [--vocabulary V] [--overwrite]
groove chords INPUT [-o OUT.lab | --output-dir DIR] [--vocabulary V] [--overwrite]
groove tempo INPUT
groove key INPUT
groove transcribe INPUT --instrument bass [-o OUT.mid | --output-dir DIR] [--overwrite]
```

| Command | Stages run | Files (next to the input by default) |
|---|---|---|
| `analyze` | beats, chords, separation, bass, key | `song.analysis.json`, `song.chords.lab`, `song.chart.md`, `song.bass.mid` (`--reports` picks) |
| `chords` | chords | `song.chords.lab` |
| `tempo` | beats | none |
| `key` | separation, bass, beats, chroma, chords | none |
| `transcribe` | separation, bass, beats (for the tempo map and positions) | `song.bass.mid` |

`--vocabulary` chooses the chords the HMM may decode: `submission` (default: triads, sus, 7ths,
9ths, 11ths, 13ths and inversions), `ismir2017` (triads, 6ths, 7ths, sus), `extended`, `full`
(the ChordFormer chord lists). `--instrument` accepts only `bass` in v1. `-o` must have the
command's extension (`UNSUPPORTED_OUTPUT_FORMAT`, exit 2) and excludes `--output-dir`.

### 11.3 Results

**Decided.** The envelope of Section 7, with these fields (times in seconds, notes as MIDI numbers
with names such as `E1`, the bass's open E):

- **tempo:** `bpm`, `bpm_start`, `bpm_end` (first and last quarter), `tempo_stable`, `beats_per_bar`,
  `time_signature`, `first_downbeat`, `pickup_beats`, `beat_count`, `bar_count`, `irregular_bars`,
  `beats` (`time`, `position` in the bar, null before the first downbeat), `bars` (`number`,
  `start`, `end`, `beats`).
- **key:** `name` ("E Dorian", "C major"), `key` (the major/minor family: "E minor"), `tonic`, `mode`
  (`ionian` … `locrian`), `quality`, `scale` (from the tonic), `parent_major`, `or` (an almost
  equally strong centre, else null), `alternatives`, `scale_fit`, `runner_up_scale`,
  `centre_basis`, `centre_share`, `bass_notes`.
- **chords:** `vocabulary`, `chords` (`start`, `end`, `label` in Harte syntax, the LAB's labels),
  `summary` (symbol and share of time), `outputs`.
- **transcribe:** `instrument`, `note_count`, `range`, `tempo`, `notes` (`start`, `end`, `pitch`,
  `name`, `velocity`, and where it falls: `bar`, `beat`, `sixteenth`, `offset` in sixteenths),
  `outputs`.
- **analyze:** a summary (`tempo`, `key`, `chords`, `progression`, `bass`) and `outputs`;
  everything else is in `song.analysis.json` (all of the above plus `chord_bars` and the bass
  rhythm).

Each result has `cache_hit` (or, for `analyze`, `cache_hits` per stage) and `device`. Inference
failures are `INFERENCE_FAILED` or `GPU_OUT_OF_MEMORY` (exit 5); missing CUDA is
`CUDA_UNAVAILABLE` (exit 4).

### 11.4 Reports

**Decided.**

- **LAB:** the MIREX chord format: `start<TAB>end<TAB>label` per line, seconds with four decimals,
  Harte labels (`Eb:min7`, `N` for no chord). The decoder, like the original, starts on `N`.
- **Markdown chart (`song.chart.md`):** title (the file name), tempo (with drift), meter, key and
  length; the chord chart, four bars per line, each line led by the bar number and time, one symbol
  per bar or one per beat with `.` continuing; the commonest 2- and 4-bar cycles; chords by share
  of time; the bass: notes by share, range, notes per bar, a table of how often each sixteenth is
  played, and the commonest bars. Symbols are spelled for the key (flats for flat keys).
- **MIDI (`song.bass.mid`):** format 1, 480 ticks per quarter. A tempo track where every detected
  beat is a quarter note from the first downbeat on, so a DAW's bars match the song's when the
  file and the audio both start at zero; time before the first downbeat becomes the beats that fit
  at the opening tempo (a pickup measure in its own time signature), or none. Track "Bass"
  (channel 1, program 34 finger bass) holds the line, velocity from the note's amplitude. `analyze`
  adds track "Chords" (channel 2, piano): each chord voiced around C3 with its bass note below,
  and its symbol as a marker.

### 11.5 Key and mode

**Decided.** A key profile misreads modal vamps, common in funk, soul and jazz (Em7–A7 is E
Dorian, not "E minor" or "D major"). The estimate:

1. **Scale:** for each of the 12 major scales, the share inside it of the stems' chroma (all but
   drums), of the transcribed bass notes, and of the recognized chords' notes (weighted by
   time), averaged; the best is the parent. The chords were added after August 10: its
   pentatonic bass and faint 7th degree left A major and D major tied (0.835 against 0.833),
   while its Em7 and G/A put it in D major.
2. **Centre:** among the parent's notes, the average of the bass's share on the One (a note
   starting within a 32nd of a downbeat; without bars, all its notes) and the share of time of
   chords rooted on it.
3. **Mode:** the centre's degree in the parent. `or` names a second centre scoring at least 80%
   as high: a two-chord vamp can be heard from either chord.

### 11.6 Cache

**Decided.** Each stage's result is a JSON file in `analysis/` under the cache, keyed by SHA-256 over
the input's SHA-256, the stage, the device, the FFmpeg version, the model hashes, the relevant
package versions and every setting (for the bass and chroma, also the separation's key inputs).
`--no-cache` neither reads nor writes them, nor the stems. `groove cache clear --scope analysis`
removes them.

### 11.7 Not in v1

Transcription of other instruments, chord recognition from a separated stem, section detection,
and beat-synchronous chord decoding (the original decoder supports it; ChordFormer's published
inference doesn't use it).
