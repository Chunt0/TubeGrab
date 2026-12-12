"""FFmpeg decoding, mixing, encoding and export validation. FFmpeg and FFprobe always
run with argument lists: no shell, so any filename is safe."""

from __future__ import annotations

import json
import math
import shutil
import subprocess
from dataclasses import dataclass
from pathlib import Path

import numpy as np

from . import config
from .output import EXIT_DEPENDENCY, EXIT_INPUT, EXIT_OUTPUT, GrooveError


@dataclass(frozen=True)
class Encoding:
    format: str  # m4a | flac | wav | mp3
    codec: str  # aac | alac | flac | pcm_s24le | mp3
    bitrate_kbps: int | None  # None for lossless

    @property
    def lossless(self) -> bool:
        return self.bitrate_kbps is None

    def ffmpeg_args(self) -> list[str]:
        if self.codec == "aac":
            return ["-c:a", "aac", "-profile:a", "aac_low", "-b:a", f"{self.bitrate_kbps}k", "-f", "ipod"]
        if self.codec == "alac":
            return ["-c:a", "alac", "-sample_fmt", "s32p", "-bits_per_raw_sample", "24", "-f", "ipod"]
        if self.codec == "flac":
            return ["-c:a", "flac", "-sample_fmt", "s32", "-bits_per_raw_sample", "24", "-f", "flac"]
        if self.codec == "pcm_s24le":
            return ["-c:a", "pcm_s24le", "-f", "wav"]
        if self.codec == "mp3":
            return ["-c:a", "libmp3lame", "-b:a", f"{self.bitrate_kbps}k", "-f", "mp3"]
        raise ValueError(self.codec)


def _tool(name: str) -> str:
    path = shutil.which(name)
    if not path:
        raise GrooveError("DEPENDENCY_MISSING", f"{name} isn't installed or isn't on PATH.", EXIT_DEPENDENCY)
    return path


def ffmpeg_version() -> str:
    out = subprocess.run([_tool("ffmpeg"), "-version"], capture_output=True, text=True).stdout
    return out.splitlines()[0] if out else "unknown"


def probe(path: Path) -> dict:
    """The first audio stream of a file, or GrooveError (exit 3)."""
    r = subprocess.run(
        [_tool("ffprobe"), "-v", "error", "-select_streams", "a:0", "-show_streams", "-show_format", "-of", "json", "--", str(path)],
        capture_output=True, text=True,
    )
    if r.returncode != 0:
        raise GrooveError("UNSUPPORTED_INPUT", f"FFprobe can't read {path}: {r.stderr.strip() or 'unknown format'}", EXIT_INPUT)
    data = json.loads(r.stdout or "{}")
    streams = data.get("streams") or []
    if not streams:
        raise GrooveError("NO_AUDIO_STREAM", f"{path} has no audio stream.", EXIT_INPUT)
    s = streams[0]
    return {
        "codec": s.get("codec_name"),
        "channels": int(s.get("channels") or 0),
        "sample_rate": int(s.get("sample_rate") or 0),
        "duration": float(s.get("duration") or data.get("format", {}).get("duration") or 0),
        "bits_per_raw_sample": int(s.get("bits_per_raw_sample") or 0),
        "format_name": data.get("format", {}).get("format_name", ""),
    }


def decode(path: Path, channels: int | None = None) -> np.ndarray:
    """The first audio stream as float32 (frames, 2) at 44.1 kHz. Mono is duplicated
    into both channels; more than two channels is refused."""
    if channels is None:
        channels = probe(path)["channels"]
    if channels not in (1, 2):
        raise GrooveError("UNSUPPORTED_CHANNELS", f"{path} has {channels} channels; only mono and stereo are supported.", EXIT_INPUT)
    r = subprocess.run(
        [_tool("ffmpeg"), "-nostdin", "-v", "error", "-i", str(path), "-map", "0:a:0", "-vn",
         "-f", "f32le", "-acodec", "pcm_f32le", "-ac", str(channels), "-ar", str(config.SAMPLE_RATE), "pipe:1"],
        capture_output=True,
    )
    if r.returncode != 0:
        raise GrooveError("DECODE_FAILED", f"FFmpeg couldn't decode {path}: {r.stderr.decode(errors='replace').strip()}", EXIT_INPUT)
    audio = np.frombuffer(r.stdout, dtype="<f4")
    if audio.size == 0:
        raise GrooveError("DECODE_FAILED", f"{path} decoded to no audio.", EXIT_INPUT)
    audio = audio.reshape(-1, channels)
    if channels == 1:
        audio = np.repeat(audio, 2, axis=1)
    audio = np.ascontiguousarray(audio, dtype=np.float32)
    if not np.isfinite(audio).all():
        raise GrooveError("DECODE_FAILED", f"{path} decoded to non-finite samples.", EXIT_INPUT)
    return audio


def mix(stems: dict[str, np.ndarray], names: list[str]) -> np.ndarray:
    """Sum the named stems sample by sample at unity gain."""
    total = np.zeros_like(stems[names[0]], dtype=np.float64)
    for n in names:
        total += stems[n]
    return total.astype(np.float32)


def peak(audio: np.ndarray) -> float:
    return float(np.max(np.abs(audio))) if audio.size else 0.0


def headroom_gain(arrays: list[np.ndarray]) -> float:
    """One gain for all arrays so none peaks above the ceiling; never above 1."""
    ceiling = 10 ** (config.PEAK_CEILING_DB / 20)
    top = max(peak(a) for a in arrays)
    return min(1.0, ceiling / top) if top > 0 else 1.0


def encode(audio: np.ndarray, dest: Path, enc: Encoding) -> None:
    """Encode float32 (frames, 2) audio to dest once, piping raw samples into FFmpeg."""
    cmd = [_tool("ffmpeg"), "-nostdin", "-v", "error", "-y",
           "-f", "f32le", "-ar", str(config.SAMPLE_RATE), "-ac", str(config.CHANNELS), "-i", "pipe:0",
           *enc.ffmpeg_args(), str(dest)]
    r = subprocess.run(cmd, input=np.ascontiguousarray(audio, dtype="<f4").tobytes(), capture_output=True)
    if r.returncode != 0:
        raise GrooveError("ENCODE_FAILED", f"FFmpeg couldn't write {dest.name}: {r.stderr.decode(errors='replace').strip()}", EXIT_OUTPUT)


# AAC and MP3 add encoder delay and pad to whole frames
DURATION_TOLERANCE = 0.15


def validate(path: Path, enc: Encoding, frames: int) -> float:
    """Check an export with FFprobe and by decoding it; return its decoded peak."""
    try:
        info = probe(path)
    except GrooveError as e:
        raise GrooveError("OUTPUT_INVALID", f"{path.name} can't be read back: {e.message}", EXIT_OUTPUT)
    want_codec = {"aac": "aac", "alac": "alac", "flac": "flac", "pcm_s24le": "pcm_s24le", "mp3": "mp3"}[enc.codec]
    want_container = {"m4a": "mp4", "flac": "flac", "wav": "wav", "mp3": "mp3"}[enc.format]
    problems = []
    if info["codec"] != want_codec:
        problems.append(f"codec {info['codec']} instead of {want_codec}")
    if want_container not in info["format_name"].split(","):
        problems.append(f"container {info['format_name']} instead of {want_container}")
    if info["sample_rate"] != config.SAMPLE_RATE:
        problems.append(f"{info['sample_rate']} Hz")
    if info["channels"] != config.CHANNELS:
        problems.append(f"{info['channels']} channels")
    if enc.lossless and enc.codec != "pcm_s24le" and info["bits_per_raw_sample"] != 24:
        problems.append(f"{info['bits_per_raw_sample']}-bit instead of 24-bit")
    expected = frames / config.SAMPLE_RATE
    if not math.isclose(info["duration"], expected, abs_tol=DURATION_TOLERANCE):
        problems.append(f"{info['duration']:.3f} s instead of {expected:.3f} s")
    if problems:
        raise GrooveError("OUTPUT_INVALID", f"{path.name} came out wrong: {', '.join(problems)}.", EXIT_OUTPUT)
    try:
        decoded = decode(path, config.CHANNELS)
    except GrooveError as e:
        raise GrooveError("OUTPUT_INVALID", f"{path.name} can't be decoded: {e.message}", EXIT_OUTPUT)
    return peak(decoded)
