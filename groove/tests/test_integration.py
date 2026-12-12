"""The real model on the GPU. Needs CUDA and the downloaded checkpoint
(`groove models download`); skipped otherwise. About a minute."""

import json
import os
import subprocess
import sys
from pathlib import Path

import numpy as np
import pytest

from groove import audio, config, models

from conftest import rms, write_wav

pytestmark = pytest.mark.gpu

MODEL_DIR = Path(os.environ.get("GROOVE_TEST_MODEL_DIR", Path.home() / ".cache" / "groove" / "models"))


def _ready():
    try:
        import torch

        if not torch.cuda.is_available():
            return "no CUDA"
    except ImportError:
        return "no torch"
    if not models.verify(models.MODELS["bs-roformer-sw"], MODEL_DIR):
        return f"BS-Roformer-SW isn't downloaded to {MODEL_DIR} (groove models download)"
    return None


skip = _ready()
if skip:
    pytest.skip(skip, allow_module_level=True)


def band(rate=config.SAMPLE_RATE, seconds=10.0, seed=7):
    """A synthetic band: a bass line, a drum kit and a piano-like part, panned apart."""
    rng = np.random.default_rng(seed)
    n = int(seconds * rate)
    t = np.arange(n) / rate
    out = np.zeros((n, 2))
    beat = 0.5  # 120 bpm
    for i, f in enumerate([55.0, 55.0, 73.4, 82.4] * int(seconds / (4 * beat) + 1)):
        s, e = int(i * beat * rate), int((i + 1) * beat * rate)
        if s >= n:
            break
        seg = t[: min(e, n) - s]
        note = sum(np.sin(2 * np.pi * f * k * seg) / k for k in range(1, 6)) * np.exp(-seg * 2.5)
        out[s : s + len(seg)] += 0.35 * note[:, None]
    for i in range(int(seconds / (beat / 2))):
        s = int(i * beat / 2 * rate)
        seg = t[: int(0.25 * rate)]
        if s + len(seg) > n:
            break
        if i % 4 == 0:  # kick
            hit = np.sin(2 * np.pi * (50 + 80 * np.exp(-seg * 30)) * seg) * np.exp(-seg * 12)
        elif i % 4 == 2:  # snare
            hit = (rng.standard_normal(len(seg)) * 0.6 + np.sin(2 * np.pi * 190 * seg)) * np.exp(-seg * 18)
        else:  # hat
            hit = rng.standard_normal(len(seg)) * np.exp(-seg * 60) * 0.4
        out[s : s + len(seg), 0] += 0.4 * hit
        out[s : s + len(seg), 1] += 0.3 * hit
    for i, f in enumerate([261.6, 329.6, 392.0, 349.2] * int(seconds / 2 + 1)):
        s = int(i * 2 * beat * rate)
        seg = t[: int(2 * beat * rate)]
        if s + len(seg) > n:
            break
        note = sum(np.sin(2 * np.pi * f * k * seg) * 0.5 ** k for k in range(1, 8)) * np.exp(-seg * 3)
        out[s : s + len(seg), 1] += 0.25 * note
        out[s : s + len(seg), 0] += 0.12 * note
    return out.astype(np.float32)


def groove(*argv, env=None):
    r = subprocess.run([sys.executable, "-m", "groove.cli", *map(str, argv), "--json"], capture_output=True, text=True,
                       env={**os.environ, "GROOVE_MODEL_DIR": str(MODEL_DIR), **(env or {})})
    lines = r.stdout.strip().splitlines()
    assert len(lines) == 1, (r.stdout, r.stderr[-2000:])
    return r.returncode, json.loads(lines[0])


def test_real_separation_keeps_levels_and_reuses_the_cache(tmp_path):
    x = band()
    x = x / np.abs(x).max() * 1.3  # louder than full scale, as AAC decodes often are
    src = write_wav(tmp_path / "band.wav", x)

    code, r = groove("separate", src, "--split", "--format", "wav", "--output-dir", tmp_path / "stems")
    assert code == 0, r
    assert (r["model"], r["device"], r["cache_hit"]) == ("BS-Roformer-SW.ckpt", "cuda", False)
    stems = {s: audio.decode(p) for s, p in zip(r["stems"], r["outputs"])}
    assert list(stems) == list(config.STEMS)
    assert all(v.shape == x.shape for v in stems.values())  # aligned, nothing stretched or trimmed

    undo = 10 ** (r["attenuation_db"] / 20)
    total = sum(stems.values()) * undo
    assert 20 * np.log10(rms(total) / rms(x)) == pytest.approx(0, abs=0.5)  # level kept
    assert 20 * np.log10(rms(total - x) / rms(x)) < -12  # the stems add back up to the input

    low = lambda a: rms(np.fft.irfft(np.where(np.fft.rfftfreq(len(a), 1 / config.SAMPLE_RATE) < 120, np.fft.rfft(a[:, 0]), 0)))
    assert low(stems["bass"]) > max(low(stems[s]) for s in ("guitar", "vocals", "piano"))

    code, r = groove("separate", src, "--keep", "drums,bass", "--output-dir", tmp_path / "mix")
    assert (code, r["cache_hit"]) == (0, True)
    code, r = groove("separate", src, "--remove", "bass", "--format", "flac", "--output-dir", tmp_path / "mix")
    assert (code, r["cache_hit"], r["stems"]) == (0, True, ["drums", "guitar", "vocals", "piano", "other"])


def test_works_offline_once_the_model_is_here(tmp_path):
    src = write_wav(tmp_path / "band.wav", band(seconds=4))
    dead = "http://127.0.0.1:9"
    code, r = groove("separate", src, "--keep", "drums", "--no-cache", env={"HTTPS_PROXY": dead, "HTTP_PROXY": dead, "https_proxy": dead})
    assert code == 0, r
