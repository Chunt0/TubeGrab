"""groove separate: validate, separate (or reuse the cache), mix or split, export."""

from __future__ import annotations

import os
import tempfile
from dataclasses import dataclass
from pathlib import Path

import numpy as np

from .. import audio, cache, config, models
from .. import separator as sep
from ..audio import Encoding
from ..output import EXIT_ARGS, EXIT_INPUT, EXIT_OUTPUT, GrooveError, publish, success

LOSSY = ("aac", "mp3")


@dataclass
class Plan:
    input: Path
    stems: list[str]
    split: bool
    outputs: list[Path]  # one per stem in split mode, else one
    encoding: Encoding
    overwrite: bool
    use_cache: bool
    settings: sep.Settings


def parse_stems(text: str, option: str) -> list[str]:
    parts = [p.strip().lower() for p in text.split(",")]
    if not text.strip() or any(not p for p in parts):
        raise GrooveError("EMPTY_SELECTION", f"{option} needs comma-separated stems: {', '.join(config.STEMS)}.", EXIT_ARGS)
    unknown = [p for p in parts if p not in config.STEMS]
    if unknown:
        raise GrooveError("UNKNOWN_STEM", f"Unknown stem {unknown[0]!r}; valid stems: {', '.join(config.STEMS)}.", EXIT_ARGS)
    if len(set(parts)) != len(parts):
        dup = next(p for p in parts if parts.count(p) > 1)
        raise GrooveError("DUPLICATE_STEM", f"{dup} is listed twice in {option}.", EXIT_ARGS)
    return [s for s in config.STEMS if s in parts]  # canonical order


def resolve_selection(keep: str | None, remove: str | None, split: bool) -> tuple[list[str], list[str] | None]:
    """(stems to render, removed stems or None)."""
    if keep is not None:
        return parse_stems(keep, "--keep"), None
    if remove is not None:
        removed = parse_stems(remove, "--remove")
        kept = [s for s in config.STEMS if s not in removed]
        if not kept:
            raise GrooveError("REMOVES_ALL", "--remove can't remove every stem.", EXIT_ARGS)
        return kept, removed
    if not split:
        raise GrooveError("NO_SELECTION", "Choose stems with --keep or --remove, or pass --split to export all six.", EXIT_ARGS)
    return list(config.STEMS), None


def resolve_encoding(fmt: str | None, output: Path | None, codec: str | None, bitrate: int | None) -> Encoding:
    if output is not None:
        ext = output.suffix.lower().lstrip(".")
        if ext not in config.FORMATS:
            raise GrooveError("UNSUPPORTED_OUTPUT_FORMAT",
                              f"{output.name}: the extension must be one of {', '.join('.' + f for f in config.FORMATS)}.", EXIT_ARGS)
        if fmt is not None and fmt != ext:
            raise GrooveError("FORMAT_CONFLICT", f"--format {fmt} conflicts with the .{ext} output file.", EXIT_ARGS)
        fmt = ext
    fmt = fmt or "m4a"
    if codec is not None and fmt != "m4a":
        raise GrooveError("CODEC_NOT_APPLICABLE", f"--codec applies only to M4A output, not {fmt}.", EXIT_ARGS)
    codec = {"m4a": codec or "aac", "flac": "flac", "wav": "pcm_s24le", "mp3": "mp3"}[fmt]
    if codec not in LOSSY:
        if bitrate is not None:
            raise GrooveError("BITRATE_NOT_APPLICABLE", f"--bitrate applies only to AAC and MP3; {codec} is lossless.", EXIT_ARGS)
        return Encoding(fmt, codec, None)
    bitrate = config.DEFAULT_BITRATE if bitrate is None else bitrate
    allowed = config.AAC_BITRATES if codec == "aac" else config.MP3_BITRATES
    if bitrate not in allowed:
        valid = "64–320" if codec == "aac" else ", ".join(map(str, config.MP3_BITRATES))
        raise GrooveError("INVALID_BITRATE", f"--bitrate {bitrate} isn't valid for {codec.upper()}: use {valid}.", EXIT_ARGS)
    return Encoding(fmt, codec, bitrate)


def output_names(base: str, stems: list[str], removed: list[str] | None, split: bool, ext: str) -> list[str]:
    if split:
        return [f"{base}.{s}.{ext}" for s in stems]
    if removed is not None:
        return [f"{base}.no-{'+'.join(removed)}.{ext}"]
    return [f"{base}.{'+'.join(stems)}.{ext}"]


def _real(p: Path) -> Path:
    return Path(os.path.realpath(p))


def check_input(path: Path) -> Path:
    if not path.exists():
        raise GrooveError("INPUT_NOT_FOUND", f"{path} doesn't exist.", EXIT_INPUT)
    if not path.is_file():
        raise GrooveError("INPUT_NOT_A_FILE", f"{path} isn't a file.", EXIT_INPUT)
    if not os.access(path, os.R_OK):
        raise GrooveError("INPUT_UNREADABLE", f"{path} can't be read.", EXIT_INPUT)
    return path.absolute()


def make_plan(args) -> Plan:
    inp = check_input(Path(args.input))
    stems, removed = resolve_selection(args.keep, args.remove, args.split)
    out = Path(args.output) if args.output else None
    if out is not None and args.split:
        raise GrooveError("INVALID_ARGUMENTS", "-o names one mixed file; with --split use --output-dir.", EXIT_ARGS)
    enc = resolve_encoding(args.format, out, args.codec, args.bitrate)

    if out is not None:
        outputs = [out.absolute()]
    else:
        d = Path(args.output_dir).absolute() if args.output_dir else inp.parent
        outputs = [d / n for n in output_names(inp.stem, stems, removed, args.split, enc.format)]

    real_input = _real(inp)
    for o in outputs:
        if _real(o) == real_input:
            raise GrooveError("OUTPUT_IS_INPUT", f"{o} is the input file; choose another output.", EXIT_OUTPUT)
        if o.is_dir():
            raise GrooveError("OUTPUT_IS_DIRECTORY", f"{o} is a directory.", EXIT_OUTPUT)
        if (o.exists() or o.is_symlink()) and not args.overwrite:
            raise GrooveError("OUTPUT_EXISTS", f"{o} already exists; pass --overwrite to replace it.", EXIT_OUTPUT)
    for d in {o.parent for o in outputs}:
        try:
            d.mkdir(parents=True, exist_ok=True)
        except OSError as e:
            raise GrooveError("OUTPUT_WRITE_FAILED", f"Can't create {d}: {e.strerror or e}", EXIT_OUTPUT)
        if not os.access(d, os.W_OK):
            raise GrooveError("OUTPUT_WRITE_FAILED", f"{d} isn't writable.", EXIT_OUTPUT)

    return Plan(inp, stems, args.split, outputs, enc, args.overwrite, not args.no_cache, sep.Settings(device=args.device))


def cached_stems(inp: Path, decoded: np.ndarray, settings: sep.Settings, use_cache: bool,
                 input_sha256: str | None = None) -> tuple[dict[str, np.ndarray], bool]:
    """The six stems of a song and whether they came from the cache (shared with analysis)."""
    model = models.get(settings.model)
    key = cache.separation_key(
        input_sha256 or models.sha256_file(inp), model.sha256,
        {**sep.backend_versions(), "ffmpeg": audio.ffmpeg_version()}, settings.as_dict(),
    )
    if not use_cache:
        return sep.load(settings).separate(decoded), False
    store = cache.StemCache()
    hit = store.load(key)
    if hit is not None:
        return hit, True
    with store.lock(key):
        hit = store.load(key)  # another run may have finished it meanwhile
        if hit is not None:
            return hit, True
        stems = sep.load(settings).separate(decoded)
        try:
            store.store(key, stems, settings.as_dict())
        except OSError as e:
            import sys

            print(f"groove: couldn't cache the stems: {e}", file=sys.stderr)
    return stems, False


def get_stems(plan: Plan, decoded: np.ndarray) -> tuple[dict[str, np.ndarray], bool]:
    """The six stems and whether they came from the cache."""
    return cached_stems(plan.input, decoded, plan.settings, plan.use_cache)


def render(plan: Plan, stems: dict[str, np.ndarray]) -> float:
    """Encode, validate and publish every output; return the shared attenuation in dB."""
    tracks = [stems[s] for s in plan.stems] if plan.split else [audio.mix(stems, plan.stems)]
    gain = audio.headroom_gain(tracks)
    frames = tracks[0].shape[0]
    temps: list[Path] = []
    published: list[Path] = []
    try:
        for attempt in range(config.CLIP_RETRIES + 1):
            for t in temps:
                t.unlink(missing_ok=True)
            temps = []
            worst = 0.0
            for track, dest in zip(tracks, plan.outputs):
                fd, name = tempfile.mkstemp(prefix=f".{dest.stem}.", suffix=f".tmp.{plan.encoding.format}", dir=dest.parent)
                os.close(fd)
                tmp = Path(name)
                temps.append(tmp)
                audio.encode(track * np.float32(gain), tmp, plan.encoding)
                worst = max(worst, audio.validate(tmp, plan.encoding, frames))
            if worst < config.CLIP_LEVEL:
                break
            if attempt == config.CLIP_RETRIES:
                raise GrooveError("OUTPUT_CLIPPING", "The encoded output still clips after lowering the gain.", EXIT_OUTPUT)
            gain *= 10 ** (-config.CLIP_RETRY_DB / 20)
        for tmp, dest in zip(temps, plan.outputs):
            publish(tmp, dest, plan.overwrite)
            published.append(dest)
        return round(-20 * np.log10(gain), 2) if gain < 1 else 0.0
    except BaseException:
        if not plan.overwrite:  # don't leave half a result behind
            for p in published:
                p.unlink(missing_ok=True)
        raise
    finally:
        for t in temps:
            t.unlink(missing_ok=True)


def run(args) -> tuple[dict, list[str]]:
    plan = make_plan(args)
    info = audio.probe(plan.input)
    decoded = audio.decode(plan.input, info["channels"])
    stems, hit = get_stems(plan, decoded)
    attenuation = render(plan, stems)
    outputs = [str(o) for o in plan.outputs]
    result = success(
        "separate",
        input=str(plan.input),
        model=models.get(plan.settings.model).checkpoint,
        stems=plan.stems,
        mode="split" if plan.split else "mix",
        outputs=outputs,
        format=plan.encoding.format,
        codec=plan.encoding.codec,
        bitrate_kbps=plan.encoding.bitrate_kbps,
        sample_rate=config.SAMPLE_RATE,
        channels=config.CHANNELS,
        cache_hit=hit,
        attenuation_db=attenuation,
        device=plan.settings.device,
    )
    return result, outputs
