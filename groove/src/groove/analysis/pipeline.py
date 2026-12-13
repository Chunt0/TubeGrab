"""The analysis stages, each computed once per song and cached.

A song is decoded once; each stage runs only when a command needs it:

- beats: Beat This! on the full mix
- chords: ChordFormer on the full mix (per vocabulary)
- stems: the separation cache shared with `groove separate`
- bass: Basic Pitch on the bass stem
- key: chroma of the stems + the bass line + the bars

Stage results are JSON in the analysis cache, keyed by the input's SHA-256, the stage, the
model hashes, the backend versions and every setting, so a change to any of them is a miss.
--no-cache neither reads nor writes them (or the stems)."""

from __future__ import annotations

import hashlib
import json
import os
import sys
import tempfile
from pathlib import Path

import numpy as np

from .. import audio, config, models
from .. import separator as sep
from ..output import EXIT_DEPENDENCY, EXIT_INFERENCE, GrooveError, stdout_to_stderr

CACHE_FORMAT = 1


def _versions(*packages: str) -> dict:
    import importlib.metadata as md

    out = {}
    for p in packages:
        try:
            out[p] = md.version(p)
        except md.PackageNotFoundError:
            out[p] = None
    return out


def check_device(device: str) -> None:
    """Fail rather than fall back: CUDA must be there when asked for."""
    if device == "cpu":
        os.environ["CUDA_VISIBLE_DEVICES"] = ""  # before torch is imported
    with stdout_to_stderr():
        try:
            import torch
        except ImportError as e:
            raise GrooveError("DEPENDENCY_MISSING", f"PyTorch isn't installed: {e}", EXIT_DEPENDENCY)
        if device == "cuda" and not torch.cuda.is_available():
            raise GrooveError("CUDA_UNAVAILABLE", "CUDA is unavailable; install a compatible PyTorch CUDA build.", EXIT_DEPENDENCY)


class Song:
    def __init__(self, path: Path, device: str, use_cache: bool):
        self.path = path
        self.device = device
        self.use_cache = use_cache
        self.sha256 = models.sha256_file(path)
        self._audio: np.ndarray | None = None
        self._stems: dict[str, np.ndarray] | None = None
        self.cache_hits: dict[str, bool] = {}
        self._memo: dict[str, object] = {}

    # --- plumbing -------------------------------------------------------------------

    @property
    def audio(self) -> np.ndarray:
        if self._audio is None:
            info = audio.probe(self.path)
            self._audio = audio.decode(self.path, info["channels"])
        return self._audio

    @property
    def duration(self) -> float:
        return round(self.audio.shape[0] / config.SAMPLE_RATE, 3)

    def _key(self, stage: str, extra: dict) -> str:
        blob = json.dumps({"cache_format": CACHE_FORMAT, "stage": stage, "input": self.sha256, "device": self.device,
                           "ffmpeg": audio.ffmpeg_version(), **extra}, sort_keys=True, separators=(",", ":"))
        return hashlib.sha256(blob.encode()).hexdigest()

    def _cached(self, stage: str, extra: dict, compute):
        if stage in self._memo:
            return self._memo[stage]
        path = config.analysis_dir() / f"{self._key(stage, extra)}.{stage.split(':')[0]}.json"
        if self.use_cache:
            try:
                value = json.loads(path.read_text())["value"]
                self.cache_hits[stage] = True
                self._memo[stage] = value
                return value
            except (OSError, ValueError, KeyError):
                pass
        value = compute()
        self.cache_hits[stage] = False
        self._memo[stage] = value
        if self.use_cache:
            try:
                path.parent.mkdir(parents=True, exist_ok=True)
                fd, tmp = tempfile.mkstemp(prefix=".", suffix=".json", dir=path.parent)
                with os.fdopen(fd, "w") as f:
                    json.dump({"stage": stage, "input_sha256": self.sha256, "settings": extra, "value": value}, f)
                os.replace(tmp, path)
            except OSError as e:
                print(f"groove: couldn't cache the {stage} analysis: {e}", file=sys.stderr)
        return value

    @staticmethod
    def _run(what: str, fn):
        try:
            with stdout_to_stderr():
                return fn()
        except GrooveError:
            raise
        except Exception as e:
            if type(e).__name__ == "OutOfMemoryError":
                raise GrooveError("GPU_OUT_OF_MEMORY", f"The GPU ran out of memory during {what}: {e}", EXIT_INFERENCE)
            raise GrooveError("INFERENCE_FAILED", f"{what} failed: {type(e).__name__}: {e}", EXIT_INFERENCE)

    # --- stages ---------------------------------------------------------------------

    def beats(self) -> dict:
        """{"beats": [...], "downbeats": [...]} in seconds."""
        m = models.ANALYSIS_MODELS["beat-this"]

        def compute():
            check_device(self.device)
            models.ensure(m)
            from . import rhythm

            b, d = self._run("Beat tracking", lambda: rhythm.track(self.audio, str(m.path("final0.ckpt")), self.device))
            return {"beats": b, "downbeats": d}

        return self._cached("beats", {"model": m.sha256, "dbn": False, **_versions("beat-this", "torch", "soxr")}, compute)

    def rhythm(self) -> dict:
        from . import rhythm

        b = self.beats()
        return rhythm.describe(b["beats"], b["downbeats"])

    def chords(self, vocabulary: str) -> list[list]:
        """[[start, end, label], ...] in Harte syntax."""
        m = models.ANALYSIS_MODELS["chordformer"]

        def compute():
            check_device(self.device)
            models.ensure(m)
            from . import chordformer as cf
            from .vendor.xhmm import XHMMDecoder

            def run():
                cqt = cf.features(cf.to_mono_22k(self.audio))
                probs = cf.Ensemble([m.path(n) for n in sorted(m.sha256)], self.device).probabilities(cqt)
                return XHMMDecoder(vocabulary).segments(probs, cf.FRAME_SECONDS)

            segs = self._run("Chord recognition", run)
            return [[round(a, 4), round(b, 4), label] for a, b, label in segs]

        return self._cached(f"chords:{vocabulary}", {"model": m.sha256, "vocabulary": vocabulary, "hmm_penalty": 30.0,
                                                     **_versions("torch", "librosa", "resampy", "numpy")}, compute)

    def stems(self) -> dict[str, np.ndarray]:
        if self._stems is None:
            from ..commands.separate import cached_stems

            check_device(self.device)
            self._stems, hit = cached_stems(self.path, self.audio, sep.Settings(device=self.device), self.use_cache,
                                            input_sha256=self.sha256)
            self.cache_hits["stems"] = hit
        return self._stems

    def _separation_id(self) -> dict:
        s = sep.Settings(device=self.device)
        return {"separation_model": models.get(s.model).sha256, "separation": s.as_dict(), **sep.backend_versions()}

    def bass(self) -> list[list]:
        """[[start, end, midi, amplitude], ...] for the bass line."""
        m = models.ANALYSIS_MODELS["basic-pitch"]

        def compute():
            models.ensure(m)
            from . import bass

            notes = self._run("Bass transcription", lambda: bass.transcribe(self.stems()["bass"], config.SAMPLE_RATE))
            return [list(n) for n in notes]

        from . import bass as b

        settings = {"model": m.sha256, "onset": b.ONSET_THRESHOLD, "frame": b.FRAME_THRESHOLD, "min_ms": b.MIN_NOTE_MS,
                    "hz": [b.MIN_HZ, b.MAX_HZ], "together": b.TOGETHER, **self._separation_id(),
                    **_versions("basic-pitch", "onnxruntime-gpu", "librosa", "resampy")}
        return self._cached("bass", settings, compute)

    def key(self, vocabulary: str = "submission") -> dict:
        from . import key

        def compute_chroma():
            return [round(float(x), 6) for x in self._run("Key estimation", lambda: key.chroma(self.stems(), config.SAMPLE_RATE))]

        chroma = self._cached("chroma", {**self._separation_id(), **_versions("librosa")}, compute_chroma)
        return key.estimate(chroma, self.bass(), self.rhythm()["bars"], self.chords(vocabulary))
