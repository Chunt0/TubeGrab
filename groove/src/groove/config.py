"""Shared constants and locations."""

from __future__ import annotations

import os
from pathlib import Path

# canonical stem order: names, suffixes and results all follow it
STEMS = ("drums", "bass", "guitar", "vocals", "piano", "other")

SAMPLE_RATE = 44100
CHANNELS = 2
PEAK_CEILING_DB = -1.0  # rendered output never peaks above this before encoding
CLIP_RETRY_DB = 0.5  # gain step when a decoded export still clips
CLIP_RETRIES = 4
CLIP_LEVEL = 0.9999  # decoded sample magnitude counted as clipped

FORMATS = ("m4a", "flac", "wav", "mp3")
M4A_CODECS = ("aac", "alac")
DEFAULT_BITRATE = 320
AAC_BITRATES = range(64, 321)
MP3_BITRATES = (64, 80, 96, 112, 128, 160, 192, 224, 256, 320)


def cache_dir() -> Path:
    if os.environ.get("GROOVE_CACHE_DIR"):
        return Path(os.environ["GROOVE_CACHE_DIR"]).expanduser()
    base = os.environ.get("XDG_CACHE_HOME") or str(Path.home() / ".cache")
    return Path(base).expanduser() / "groove"


def model_dir() -> Path:
    if os.environ.get("GROOVE_MODEL_DIR"):
        return Path(os.environ["GROOVE_MODEL_DIR"]).expanduser()
    return cache_dir() / "models"


def stems_dir() -> Path:
    return cache_dir() / "stems"


def analysis_dir() -> Path:
    return cache_dir() / "analysis"
