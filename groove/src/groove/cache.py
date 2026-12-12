"""The shared stem cache: six float32 WAVs and a manifest per separation."""

from __future__ import annotations

import contextlib
import fcntl
import hashlib
import json
import os
import shutil
import tempfile
from pathlib import Path

import numpy as np
import soundfile as sf

from . import config

MANIFEST = "manifest.json"
CACHE_FORMAT = 1


def separation_key(input_sha256: str, model_hashes: dict, versions: dict, settings: dict) -> str:
    """SHA-256 over everything that changes the stems (never the output format)."""
    blob = json.dumps(
        {"cache_format": CACHE_FORMAT, "input": input_sha256, "model": model_hashes, "versions": versions, "settings": settings},
        sort_keys=True, separators=(",", ":"),
    )
    return hashlib.sha256(blob.encode()).hexdigest()


class StemCache:
    def __init__(self, root: Path | None = None):
        self.root = root or config.stems_dir()

    def _entry(self, key: str) -> Path:
        return self.root / key

    def load(self, key: str) -> dict[str, np.ndarray] | None:
        """The cached stems, or None for a missing, incomplete or invalid entry."""
        return self._read(self._entry(key), key)

    @staticmethod
    def _read(d: Path, key: str) -> dict[str, np.ndarray] | None:
        try:
            manifest = json.loads((d / MANIFEST).read_text())
            if manifest.get("key") != key or manifest.get("stems") != list(config.STEMS):
                return None
            frames, rate = int(manifest["frames"]), int(manifest["sample_rate"])
            stems = {}
            for name in config.STEMS:
                data, sr = sf.read(d / f"{name}.wav", dtype="float32", always_2d=True)
                if sr != rate or data.shape != (frames, config.CHANNELS) or not np.isfinite(data).all():
                    return None
                stems[name] = data
            return stems
        except (OSError, ValueError, KeyError, RuntimeError, sf.LibsndfileError):
            return None

    def store(self, key: str, stems: dict[str, np.ndarray], settings: dict) -> None:
        """Write the entry to a temporary directory, check it, then publish it."""
        self.root.mkdir(parents=True, exist_ok=True)
        frames = next(iter(stems.values())).shape[0]
        tmp = Path(tempfile.mkdtemp(prefix=f".{key[:16]}-", dir=self.root))
        try:
            for name in config.STEMS:
                sf.write(tmp / f"{name}.wav", stems[name], config.SAMPLE_RATE, subtype="FLOAT")
            manifest = {"key": key, "stems": list(config.STEMS), "sample_rate": config.SAMPLE_RATE,
                        "frames": frames, "channels": config.CHANNELS, "settings": settings}
            (tmp / MANIFEST).write_text(json.dumps(manifest, indent=1, sort_keys=True))
            if self._read(tmp, key) is None:
                raise OSError("the cached stems didn't read back")
            dest = self._entry(key)
            if dest.exists():
                shutil.rmtree(dest)  # an invalid leftover (a valid one is a hit)
            os.rename(tmp, dest)
        finally:
            if tmp.exists():
                shutil.rmtree(tmp, ignore_errors=True)

    @contextlib.contextmanager
    def lock(self, key: str):
        """Hold a per-key lock, so concurrent runs on the same song separate it once."""
        self.root.mkdir(parents=True, exist_ok=True)
        with open(self.root / f".{key}.lock", "w") as f:
            fcntl.flock(f, fcntl.LOCK_EX)
            try:
                yield
            finally:
                fcntl.flock(f, fcntl.LOCK_UN)


def _size(d: Path) -> int:
    total = 0
    for root, _dirs, files in os.walk(d):
        for f in files:
            try:
                total += os.lstat(os.path.join(root, f)).st_size
            except OSError:
                pass
    return total


def info() -> dict:
    stems = config.stems_dir()
    entries = [p for p in stems.iterdir() if p.is_dir() and not p.name.startswith(".")] if stems.is_dir() else []
    return {
        "cache_dir": str(config.cache_dir().resolve()),
        "stems_dir": str(stems.resolve()),
        "separations": len(entries),
        "stems_bytes": _size(stems) if stems.is_dir() else 0,
        "analysis_dir": str(config.analysis_dir().resolve()),
        "analysis_bytes": _size(config.analysis_dir()) if config.analysis_dir().is_dir() else 0,
        "model_dir": str(config.model_dir().resolve()),
        "model_bytes": _size(config.model_dir()) if config.model_dir().is_dir() else 0,
    }


def clear(scope: str) -> dict:
    """Remove cached separations and/or analyses. Model weights are never touched."""
    targets = {"stems": [config.stems_dir()], "analysis": [config.analysis_dir()],
               "all": [config.stems_dir(), config.analysis_dir()]}[scope]
    models = config.model_dir().resolve()
    freed, removed = 0, []
    for d in targets:
        if not d.is_dir():
            continue
        if models == d.resolve() or models.is_relative_to(d.resolve()):
            raise OSError(f"{d} contains the model directory; not clearing it")
        freed += _size(d)
        shutil.rmtree(d)
        removed.append(str(d.resolve()))
    return {"scope": scope, "removed": removed, "bytes_freed": freed}
