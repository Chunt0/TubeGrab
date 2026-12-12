"""Model loading and six-stem inference."""

from __future__ import annotations

import logging
import os
from dataclasses import asdict, dataclass

import numpy as np

from . import config, models
from .output import EXIT_DEPENDENCY, EXIT_INFERENCE, GrooveError, stdout_to_stderr

# the backend scales the mix, and each stem on its own, when a peak exceeds its
# normalization threshold (at most 1.0); groove keeps every peak below that instead
HEADROOM_PEAK = 0.5
RETRY_DB = 12.0
NORMALIZED_AT = 1.0 - 1e-6


@dataclass(frozen=True)
class Settings:
    """Every setting that changes the stems; all of it goes into the cache key."""

    model: str = models.DEFAULT_MODEL
    device: str = "cuda"
    precision: str = "fp32"
    overlap: int = 8
    segment_size: str = "model-native"
    batch_size: int = 1
    pitch_shift: int = 0
    sample_rate: int = config.SAMPLE_RATE
    headroom_peak: float = HEADROOM_PEAK

    def as_dict(self) -> dict:
        return asdict(self)


def backend_versions() -> dict:
    import importlib.metadata as md

    out = {}
    for pkg in ("audio-separator", "torch", "numpy"):
        try:
            out[pkg] = md.version(pkg)
        except md.PackageNotFoundError:
            out[pkg] = None
    return out


class Engine:
    """The loaded model. Construct with load()."""

    def __init__(self, separator, settings: Settings):
        self._sep = separator
        self.settings = settings

    def separate(self, audio: np.ndarray) -> dict[str, np.ndarray]:
        """Six aligned float32 (frames, 2) stems at the input's level."""
        top = float(np.max(np.abs(audio)))
        gain = min(1.0, self.settings.headroom_peak / top) if top > 0 else 1.0
        for attempt in range(2):
            raw = self._run(audio * np.float32(gain))
            stems = _canonical(raw, audio.shape)
            if max(float(np.max(np.abs(s))) for s in stems.values()) < NORMALIZED_AT:
                return {k: (v / np.float32(gain)).astype(np.float32) for k, v in stems.items()}
            gain *= 10 ** (-RETRY_DB / 20)
        raise GrooveError("GAIN_NOT_PRESERVED", "The backend normalized a stem even with 18 dB of headroom.", EXIT_INFERENCE)

    def _run(self, audio: np.ndarray) -> dict:
        try:
            with stdout_to_stderr():
                return self._sep.separate_numpy(audio, config.SAMPLE_RATE)
        except Exception as e:
            if type(e).__name__ == "OutOfMemoryError":
                raise GrooveError("GPU_OUT_OF_MEMORY", f"The GPU ran out of memory: {e}", EXIT_INFERENCE)
            raise GrooveError("INFERENCE_FAILED", f"Separation failed: {e}", EXIT_INFERENCE)


def _canonical(raw: dict, shape: tuple) -> dict[str, np.ndarray]:
    stems = {}
    for label, arr in raw.items():
        name = str(label).strip().lower()
        if name in stems:
            raise GrooveError("INVALID_STEMS", f"The model returned {name} twice.", EXIT_INFERENCE)
        stems[name] = np.asarray(arr, dtype=np.float32)
    if set(stems) != set(config.STEMS):
        raise GrooveError("INVALID_STEMS", f"The model returned {sorted(stems)}, not the six expected stems.", EXIT_INFERENCE)
    for name, s in stems.items():
        if s.shape != shape:
            raise GrooveError("INVALID_STEMS", f"The {name} stem is {s.shape}, the input {shape}.", EXIT_INFERENCE)
        if not np.isfinite(s).all():
            raise GrooveError("INVALID_STEMS", f"The {name} stem has non-finite samples.", EXIT_INFERENCE)
    return {n: stems[n] for n in config.STEMS}


def load(settings: Settings) -> Engine:
    """Load the pinned model on the requested device, never falling back."""
    model = models.get(settings.model)
    if settings.device == "cpu":
        os.environ["CUDA_VISIBLE_DEVICES"] = ""  # before torch is imported
    with stdout_to_stderr():
        try:
            import torch
        except ImportError as e:
            raise GrooveError("DEPENDENCY_MISSING", f"PyTorch isn't installed: {e}", EXIT_DEPENDENCY)
        if settings.device == "cuda" and not torch.cuda.is_available():
            raise GrooveError("CUDA_UNAVAILABLE", "CUDA is unavailable; install a compatible PyTorch CUDA build.", EXIT_DEPENDENCY)
    models.ensure(model)
    with stdout_to_stderr():
        try:
            from audio_separator.separator import Separator

            sep = Separator(
                log_level=logging.WARNING,
                model_file_dir=str(config.model_dir()),
                normalization_threshold=1.0,
                amplification_threshold=0.0,
                sample_rate=settings.sample_rate,
                use_autocast=False,
                mdxc_params={
                    "segment_size": 256,  # unused: the override below is off
                    "override_model_segment_size": False,
                    "batch_size": settings.batch_size,
                    "overlap": settings.overlap,
                    "pitch_shift": settings.pitch_shift,
                },
            )
            sep.load_model(model.checkpoint)
        except Exception as e:
            raise GrooveError("MODEL_LOAD_FAILED", f"Couldn't load {model.checkpoint}: {e}", EXIT_DEPENDENCY)
    inst = sep.model_instance
    if getattr(sep.torch_device, "type", None) != settings.device:
        raise GrooveError("DEVICE_MISMATCH", f"The model loaded on {sep.torch_device}, not {settings.device}.", EXIT_DEPENDENCY)
    if getattr(inst, "overlap", None) != settings.overlap:
        raise GrooveError("MODEL_LOAD_FAILED", f"The backend ignored overlap={settings.overlap}.", EXIT_DEPENDENCY)
    loaded = os.path.basename(str(getattr(inst, "model_path", "")))
    if loaded != model.checkpoint:
        raise GrooveError("MODEL_LOAD_FAILED", f"The backend loaded {loaded or 'nothing'}, not {model.checkpoint}.", EXIT_DEPENDENCY)
    return Engine(sep, settings)
