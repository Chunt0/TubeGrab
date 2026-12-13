"""groove analyze | chords | tempo | key | transcribe."""

from __future__ import annotations

import json
import os
import tempfile
from pathlib import Path

from ..analysis import reports
from ..analysis.theory import note_name, spelled
from ..analysis.vendor.xhmm import VOCABULARIES
from ..output import EXIT_ARGS, EXIT_OUTPUT, GrooveError, publish, success
from .separate import _real, check_input

REPORTS = ("json", "lab", "md", "mid")
REPORT_SUFFIX = {"json": "analysis.json", "lab": "chords.lab", "md": "chart.md", "mid": "bass.mid"}


def _song(args):
    from ..analysis.pipeline import Song

    return Song(check_input(Path(args.input)), args.device, not args.no_cache)


def _destinations(inp: Path, args, names: dict[str, str], single_ext: str | None = None) -> dict[str, Path]:
    """Where each report goes, checked before any work: -o for a single report, else
    --output-dir (default: the input's folder) with the input's name."""
    out = getattr(args, "output", None)
    if out:
        o = Path(out)
        if o.suffix.lower() != f".{single_ext}":
            raise GrooveError("UNSUPPORTED_OUTPUT_FORMAT", f"{o.name}: the output must be a .{single_ext} file.", EXIT_ARGS)
        dests = {next(iter(names)): o.absolute()}
    else:
        d = Path(args.output_dir).absolute() if args.output_dir else inp.parent
        dests = {k: d / f"{inp.stem}.{v}" for k, v in names.items()}
    real_input = _real(inp)
    for o in dests.values():
        if _real(o) == real_input:
            raise GrooveError("OUTPUT_IS_INPUT", f"{o} is the input file; choose another output.", EXIT_OUTPUT)
        if o.is_dir():
            raise GrooveError("OUTPUT_IS_DIRECTORY", f"{o} is a directory.", EXIT_OUTPUT)
        if (o.exists() or o.is_symlink()) and not args.overwrite:
            raise GrooveError("OUTPUT_EXISTS", f"{o} already exists; pass --overwrite to replace it.", EXIT_OUTPUT)
    for d in {o.parent for o in dests.values()}:
        try:
            d.mkdir(parents=True, exist_ok=True)
        except OSError as e:
            raise GrooveError("OUTPUT_WRITE_FAILED", f"Can't create {d}: {e.strerror or e}", EXIT_OUTPUT)
        if not os.access(d, os.W_OK):
            raise GrooveError("OUTPUT_WRITE_FAILED", f"{d} isn't writable.", EXIT_OUTPUT)
    return dests


def _write_all(files: dict[Path, bytes], overwrite: bool) -> None:
    """Write every report to a temporary file, then publish them; on failure none stay."""
    temps: dict[Path, Path] = {}
    published: list[Path] = []
    try:
        for dest, data in files.items():
            fd, name = tempfile.mkstemp(prefix=f".{dest.stem}.", suffix=f".tmp{dest.suffix}", dir=dest.parent)
            with os.fdopen(fd, "wb") as f:
                f.write(data)
            temps[dest] = Path(name)
        for dest, tmp in temps.items():
            publish(tmp, dest, overwrite)
            published.append(dest)
    except OSError as e:
        raise GrooveError("OUTPUT_WRITE_FAILED", f"Couldn't write the reports: {e.strerror or e}", EXIT_OUTPUT)
    except BaseException:
        if not overwrite:
            for p in published:
                p.unlink(missing_ok=True)
        raise
    finally:
        for tmp in temps.values():
            tmp.unlink(missing_ok=True)


def parse_reports(text: str) -> list[str]:
    parts = [p.strip().lower() for p in text.split(",")]
    if not text.strip() or any(not p for p in parts):
        raise GrooveError("INVALID_ARGUMENTS", f"--reports needs comma-separated reports: {', '.join(REPORTS)}.", EXIT_ARGS)
    unknown = [p for p in parts if p not in REPORTS]
    if unknown:
        raise GrooveError("INVALID_ARGUMENTS", f"Unknown report {unknown[0]!r}; valid: {', '.join(REPORTS)}.", EXIT_ARGS)
    return [r for r in REPORTS if r in parts]


def _chord_rows(segments) -> list[dict]:
    return [{"start": s, "end": e, "label": label} for s, e, label in segments]


def _rhythm_summary(r: dict) -> dict:
    return {k: r.get(k) for k in ("bpm", "bpm_start", "bpm_end", "tempo_stable", "beats_per_bar", "time_signature",
                                  "first_downbeat", "pickup_beats", "beat_count", "beats_dropped", "downbeats_moved",
                                  "bar_count", "irregular_bars")}


def _bass_range(notes, names):
    if not notes:
        return None
    import numpy as np

    pitches = [p for _, _, p, _ in notes]
    return [note_name(int(np.percentile(pitches, 2)), names), note_name(int(np.percentile(pitches, 98)), names)]


# ---------------------------------------------------------------- handlers


def tempo(args) -> tuple[dict, list[str]]:
    song = _song(args)
    r = song.rhythm()
    result = success("tempo", input=str(song.path), duration=song.duration, **_rhythm_summary(r),
                     beats=r["beats"], bars=r["bars"], cache_hit=song.cache_hits.get("beats", False), device=song.device)
    line = f"{r['bpm']:g} BPM" if r["bpm"] else "no steady beat found"
    if r["bpm"] and not r["tempo_stable"]:
        line += f" ({r['bpm_start']:g} to {r['bpm_end']:g})"
    if r["time_signature"]:
        line += f", {r['time_signature']}"
    return result, [line]


def key(args) -> tuple[dict, list[str]]:
    song = _song(args)
    k = song.key()
    result = success("key", input=str(song.path), **k, cache_hit=all(song.cache_hits.values()), device=song.device)
    return result, [_key_line(k)]


def _key_line(k: dict) -> str:
    return f"{k['name']}{' or ' + k['or'] if k.get('or') else ''} (the notes of {k['parent_major']})"


def chords(args) -> tuple[dict, list[str]]:
    inp = check_input(Path(args.input))
    dests = _destinations(inp, args, {"lab": REPORT_SUFFIX["lab"]}, "lab")
    song = _song(args)
    segs = song.chords(args.vocabulary)
    _write_all({dests["lab"]: reports.lab(segs).encode()}, args.overwrite)
    names = spelled(None)
    result = success("chords", input=str(song.path), vocabulary=args.vocabulary, model="chordformer",
                     chords=_chord_rows(segs), summary=reports.chord_summary(segs, names),
                     outputs=[str(dests["lab"])], cache_hit=song.cache_hits.get(f"chords:{args.vocabulary}", False),
                     device=song.device)
    return result, [str(dests["lab"])]


def transcribe(args) -> tuple[dict, list[str]]:
    inp = check_input(Path(args.input))
    dests = _destinations(inp, args, {"mid": f"{args.instrument}.mid"}, "mid")
    song = _song(args)
    notes = song.bass()
    r = song.rhythm()
    names = spelled(None)
    rows = reports.notes_with_positions(notes, r["bars"], names)
    _write_all({dests["mid"]: reports.midi(r, f"{inp.stem}: bass", bass_notes=rows)}, args.overwrite)
    result = success("transcribe", input=str(song.path), instrument=args.instrument, model="basic-pitch",
                     note_count=len(rows), range=_bass_range(notes, names), tempo=_rhythm_summary(r),
                     notes=rows, outputs=[str(dests["mid"])], cache_hit=all(song.cache_hits.values()),
                     device=song.device)
    return result, [str(dests["mid"])]


def analyze(args) -> tuple[dict, list[str]]:
    inp = check_input(Path(args.input))
    wanted = parse_reports(args.reports) if args.reports else list(REPORTS)
    dests = _destinations(inp, args, {r: REPORT_SUFFIX[r] for r in wanted})
    song = _song(args)
    r = song.rhythm()
    segs = song.chords(args.vocabulary)
    notes = song.bass()
    k = song.key(args.vocabulary)
    names = spelled(_parent(k))
    rows = reports.chord_bars(segs, r)
    bass = reports.bass_rhythm(notes, r["bars"], r["beats_per_bar"], names)
    bass["range"] = _bass_range(notes, names)
    note_rows = reports.notes_with_positions(notes, r["bars"], names)
    title = inp.stem

    summary = {
        "tempo": _rhythm_summary(r),
        "key": {x: k[x] for x in ("name", "or", "key", "tonic", "mode", "quality", "scale", "parent_major", "alternatives")},
        "chords": reports.chord_summary(segs, names)[:12],
        "progression": reports.progression(rows, names),
        "bass": {"note_count": len(notes), "range": bass["range"], "notes_per_bar": bass.get("notes_per_bar"),
                 "notes": k["bass_notes"]},
    }
    full = {
        "schema_version": 1, "input": str(inp), "duration": song.duration,
        "models": {"chords": "chordformer", "beats": "beat-this", "transcription": "basic-pitch",
                   "separation": "bs-roformer-sw"},
        "vocabulary": args.vocabulary,
        "tempo": {**_rhythm_summary(r), "beats": r["beats"], "bars": r["bars"]},
        "key": k,
        "chords": _chord_rows(segs),
        "chord_bars": [{"bar": row["number"], "start": row["start"], "beats": row["beats"],
                        "chart": reports.cell(row["beats"], names)} for row in rows],
        "progression": summary["progression"],
        "bass": {**bass, "notes": note_rows},
    }
    files: dict[Path, bytes] = {}
    if "json" in dests:
        files[dests["json"]] = (json.dumps(full, ensure_ascii=False, indent=1) + "\n").encode()
    if "lab" in dests:
        files[dests["lab"]] = reports.lab(segs).encode()
    if "md" in dests:
        files[dests["md"]] = reports.chart(title, song.duration, r, k, segs, rows, bass, names).encode()
    if "mid" in dests:
        files[dests["mid"]] = reports.midi(r, title, bass_notes=note_rows, chord_segments=segs, names=names)
    _write_all(files, args.overwrite)
    outputs = [str(dests[x]) for x in REPORTS if x in dests]
    result = success("analyze", input=str(inp), duration=song.duration, vocabulary=args.vocabulary, **summary,
                     outputs=outputs, cache_hits=song.cache_hits, device=song.device)
    return result, outputs


def _parent(k: dict) -> int:
    from ..analysis.theory import pc

    return pc(k["parent_major"].split()[0])


VOCABULARY_HELP = ("chords the decoder may choose: submission (default: triads, sus, 7ths, 9ths, 11ths, 13ths "
                   "and inversions), ismir2017 (triads, 6ths, 7ths, sus), extended (both, plus 6ths), full "
                   "(every chord type in the training data)")
__all__ = ["analyze", "chords", "tempo", "key", "transcribe", "VOCABULARIES", "REPORTS", "VOCABULARY_HELP"]
