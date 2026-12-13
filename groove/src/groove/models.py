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


@dataclass(frozen=True)
class AnalysisModel:
    """Weights for an analysis stage, kept in their own folder under the model directory
    (or, when bundled, inside an installed package)."""

    id: str
    name: str
    task: str
    sha256: dict[str, str]
    urls: dict[str, str]
    source: str
    licence: str
    bundled: str | None = None  # importable package that ships the files

    def directory(self) -> Path:
        if self.bundled:
            import importlib.util

            spec = importlib.util.find_spec(self.bundled)
            if spec is None or not spec.submodule_search_locations:
                raise GrooveError("DEPENDENCY_MISSING", f"{self.bundled} isn't installed.", EXIT_DEPENDENCY)
            return Path(list(spec.submodule_search_locations)[0]) / "saved_models" / "icassp_2022"
        return config.model_dir() / self.id

    def path(self, name: str) -> Path:
        return self.directory() / name


# ChordFormer's checkpoints were published in the authors' repository and removed from its
# tip on 2026-09-18; they are fetched from the last commit that has them and checked by hash.
_CF_COMMIT = "3da11c078c802b3f5a2ff0f6f8ec184a41537844"
_CF_FILES = {
    f"chordformer_head16(1.0,1.0)_s{i}.best.sdict": h for i, h in enumerate((
        "2c496ad69036bd58e59a78ec1f42f60c23840c20553f08c8dd8f93b0711f5c57",
        "c6072f4237bc64472bb0efc5e6ced5a8e76b15fd5a171d6b250fe88029d6647d",
        "239a96e76da24c0d654739d2657e1f8341dd649cb052ce90437b4b22a8ff6e51",
        "0e04b933293ad7cb6895c91a63aa6940832adb46a1b895e77afd3d837a24af1b",
        "e46e18ff3f2b3f8bef8446b744f4b544d4e6d98cf937ae2b98d42bb22b3da906",
    ))
}

ANALYSIS_MODELS = {
    "chordformer": AnalysisModel(
        id="chordformer",
        name="ChordFormer, five-fold ensemble (Akram et al., IEEE TASLP 2026)",
        task="chords",
        sha256=_CF_FILES,
        urls={n: f"https://github.com/mwaseemrandhawa/ChordFormer/raw/{_CF_COMMIT}/cache_data/"
                 + n.replace("(", "%28").replace(")", "%29") for n in _CF_FILES},
        source=f"https://github.com/mwaseemrandhawa/ChordFormer/tree/{_CF_COMMIT}",
        licence="none stated (checkpoints removed from the repository's tip); local use only, never redistributed",
    ),
    "beat-this": AnalysisModel(
        id="beat-this",
        name="Beat This! final0 (Foscarin, Schlüter, Widmer, ISMIR 2024)",
        task="beats",
        sha256={"final0.ckpt": "8c328b45f59d8dd3dff219253ff6a8d6482be57d0133a29140e2febbf8eb8331"},
        urls={"final0.ckpt": "https://cloud.cp.jku.at/public.php/dav/files/7ik4RrBKTS273gp/final0.ckpt"},
        source="https://github.com/CPJKU/beat_this",
        licence="MIT (code)",
    ),
    "basic-pitch": AnalysisModel(
        id="basic-pitch",
        name="Basic Pitch ICASSP 2022, ONNX (Spotify)",
        task="transcription",
        sha256={"nmp.onnx": "2c3c1d144bfa61ad236e92e169c13535c880469a12a047d4e73451f2c059a0ec"},
        urls={},
        source="https://github.com/spotify/basic-pitch",
        licence="Apache-2.0",
        bundled="basic_pitch",
    ),
}

_VERIFIED = ".groove-verified.json"  # size + mtime of files whose hash already matched


def get(model_id: str) -> Model:
    try:
        return MODELS[model_id]
    except KeyError:
        raise GrooveError("UNKNOWN_MODEL", f"Unknown model {model_id!r}; known: {', '.join(MODELS)}.", 2)


def get_any(model_id: str) -> Model | AnalysisModel:
    if model_id in MODELS:
        return MODELS[model_id]
    if model_id in ANALYSIS_MODELS:
        return ANALYSIS_MODELS[model_id]
    known = ", ".join([*MODELS, *ANALYSIS_MODELS])
    raise GrooveError("UNKNOWN_MODEL", f"Unknown model {model_id!r}; known: {known}.", 2)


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


def verify(model: Model | AnalysisModel, d: Path | None = None) -> bool:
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
    if changed and not getattr(model, "bundled", None):  # never write into an installed package
        try:
            tmp = d / (_VERIFIED + ".tmp")
            tmp.write_text(json.dumps(record))
            os.replace(tmp, d / _VERIFIED)
        except OSError:
            pass
    return True


def status(model: Model | AnalysisModel) -> dict:
    if isinstance(model, AnalysisModel):
        d = model.directory()
        present = all((d / n).is_file() for n in model.sha256)
        return {"id": model.id, "name": model.name, "task": model.task, "files": sorted(model.sha256),
                "bundled": model.bundled is not None, "downloaded": present,
                "verified": present and verify(model, d), "path": str(d.resolve()),
                "source": model.source, "licence": model.licence}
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


def ensure(model: Model | AnalysisModel) -> bool:
    """Make sure the model's files are present and match their hashes, downloading
    them through audio-separator if needed. Returns True if it downloaded."""
    if isinstance(model, AnalysisModel):
        return _ensure_analysis(model)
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


def _ensure_analysis(model: AnalysisModel) -> bool:
    d = model.directory()
    if verify(model, d):
        return False
    if model.bundled:
        raise GrooveError("MODEL_CHECKSUM_MISMATCH",
                          f"The {model.bundled} package's model files don't match their pinned SHA-256; reinstall groove's environment.",
                          EXIT_DEPENDENCY)
    try:
        d.mkdir(parents=True, exist_ok=True)
    except OSError as e:
        raise GrooveError("MODEL_DOWNLOAD_FAILED", f"Can't create the model directory {d}: {e.strerror}", EXIT_DEPENDENCY)
    import sys
    import tempfile
    import urllib.request

    for name, want in model.sha256.items():
        dest = d / name
        if dest.is_file() and sha256_file(dest) == want:
            continue
        print(f"groove: downloading {name} for {model.id}", file=sys.stderr)
        fd, tmp = tempfile.mkstemp(prefix=f".{model.id}-", dir=d)
        try:
            h = hashlib.sha256()
            req = urllib.request.Request(model.urls[name], headers={"User-Agent": "groove"})
            with urllib.request.urlopen(req, timeout=60) as r, os.fdopen(fd, "wb") as f:
                for block in iter(lambda: r.read(1 << 20), b""):
                    h.update(block)
                    f.write(block)
            if h.hexdigest() != want:
                raise GrooveError("MODEL_CHECKSUM_MISMATCH", f"The downloaded {name} doesn't match its pinned SHA-256.", EXIT_DEPENDENCY)
            os.replace(tmp, dest)
        except GrooveError:
            raise
        except Exception as e:  # network, disk
            raise GrooveError("MODEL_DOWNLOAD_FAILED", f"Couldn't download {name}: {e}", EXIT_DEPENDENCY)
        finally:
            if os.path.exists(tmp):
                os.unlink(tmp)
    if not verify(model, d):
        raise GrooveError("MODEL_CHECKSUM_MISMATCH", f"{model.id}'s files don't match their pinned SHA-256.", EXIT_DEPENDENCY)
    return True
