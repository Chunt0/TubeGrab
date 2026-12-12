"""The pinned model registry and local model acquisition."""

from __future__ import annotations

import hashlib
import json
import logging
import os
from dataclasses import dataclass
from pathlib import Path

from . import config
from .output import EXIT_DEPENDENCY, GrooveError, stdout_to_stderr


@dataclass(frozen=True)
class Model:
    id: str
    name: str
    checkpoint: str
    config: str
    sha256: dict[str, str]
    stems: tuple[str, ...]
    source: str


MODELS = {
    "bs-roformer-sw": Model(
        id="bs-roformer-sw",
        name="BS-RoFormer-SW by jarredou",
        checkpoint="BS-Roformer-SW.ckpt",
        config="BS-Roformer-SW.yaml",
        sha256={
            "BS-Roformer-SW.ckpt": "24e7d35ee9c64415673d3fd33e06a67cac2c103c5df6267ba1576459c775916e",
            "BS-Roformer-SW.yaml": "b558996f1e25eb48798bd6502505a5de94c4f966d6edfb1a0420f06cc40b501a",
        },
        stems=config.STEMS,
        source="https://github.com/nomadkaraoke/python-audio-separator/blob/main/audio_separator/models.json",
    ),
}
DEFAULT_MODEL = "bs-roformer-sw"

_VERIFIED = ".groove-verified.json"  # size + mtime of files whose hash already matched


def get(model_id: str) -> Model:
    try:
        return MODELS[model_id]
    except KeyError:
        raise GrooveError("UNKNOWN_MODEL", f"Unknown model {model_id!r}; known: {', '.join(MODELS)}.", 2)


def sha256_file(path: Path) -> str:
    h = hashlib.sha256()
    with open(path, "rb") as f:
        for block in iter(lambda: f.read(1 << 20), b""):
            h.update(block)
    return h.hexdigest()


def _verified_record(d: Path) -> dict:
    try:
        return json.loads((d / _VERIFIED).read_text())
    except (OSError, ValueError):
        return {}


def verify(model: Model, d: Path | None = None) -> bool:
    """True if every file is present with its pinned hash. Hashes are remembered by
    size and mtime, so the 700 MB checkpoint is hashed once, not on every run."""
    d = d or config.model_dir()
    record = _verified_record(d)
    changed = False
    for name, want in model.sha256.items():
        p = d / name
        try:
            st = p.stat()
        except OSError:
            return False
        stamp = [st.st_size, st.st_mtime_ns, want]
        if record.get(name) == stamp:
            continue
        if sha256_file(p) != want:
            return False
        record[name] = stamp
        changed = True
    if changed:
        try:
            tmp = d / (_VERIFIED + ".tmp")
            tmp.write_text(json.dumps(record))
            os.replace(tmp, d / _VERIFIED)
        except OSError:
            pass
    return True


def status(model: Model) -> dict:
    d = config.model_dir()
    present = all((d / n).is_file() for n in model.sha256)
    return {
        "id": model.id,
        "name": model.name,
        "checkpoint": model.checkpoint,
        "config": model.config,
        "stems": list(model.stems),
        "default": model.id == DEFAULT_MODEL,
        "downloaded": present,
        "verified": present and verify(model, d),
        "path": str((d / model.checkpoint).resolve()),
    }


def ensure(model: Model) -> bool:
    """Make sure the model's files are present and match their hashes, downloading
    them through audio-separator if needed. Returns True if it downloaded."""
    d = config.model_dir()
    if verify(model, d):
        return False
    try:
        d.mkdir(parents=True, exist_ok=True)
    except OSError as e:
        raise GrooveError("MODEL_DOWNLOAD_FAILED", f"Can't create the model directory {d}: {e.strerror}", EXIT_DEPENDENCY)
    for name, want in model.sha256.items():  # a damaged file would otherwise be kept
        p = d / name
        if p.is_file() and sha256_file(p) != want:
            p.unlink()
    try:
        with stdout_to_stderr():
            from audio_separator.separator import Separator

            Separator(log_level=logging.WARNING, model_file_dir=str(d), info_only=True).download_model_files(model.checkpoint)
    except GrooveError:
        raise
    except Exception as e:  # network, disk, registry changes
        raise GrooveError("MODEL_DOWNLOAD_FAILED", f"Couldn't download {model.checkpoint}: {e}", EXIT_DEPENDENCY)
    if not verify(model, d):
        raise GrooveError("MODEL_CHECKSUM_MISMATCH", f"The downloaded {model.checkpoint} doesn't match its pinned SHA-256.", EXIT_DEPENDENCY)
    return True
