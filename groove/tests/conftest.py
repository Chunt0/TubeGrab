import json
import subprocess
from pathlib import Path

import numpy as np
import pytest
import soundfile as sf

from groove import cli, config, separator

# the fake backend splits its input into these fixed shares of the mix
SHARES = {"drums": 0.30, "bass": 0.20, "guitar": 0.15, "vocals": 0.15, "piano": 0.10, "other": 0.10}


@pytest.fixture(autouse=True)
def isolated_cache(tmp_path, monkeypatch):
    monkeypatch.setenv("GROOVE_CACHE_DIR", str(tmp_path / "cache"))
    monkeypatch.delenv("GROOVE_MODEL_DIR", raising=False)
    return tmp_path / "cache"


def tone(seconds=2.0, peak=0.5, rate=config.SAMPLE_RATE):
    t = np.arange(int(seconds * rate)) / rate
    left = np.sin(2 * np.pi * 220 * t) * 0.6 + np.sin(2 * np.pi * 330 * t) * 0.4
    right = np.sin(2 * np.pi * 277 * t) * 0.7 + np.sin(2 * np.pi * 110 * t) * 0.3
    x = np.stack([left, right], axis=1)
    return (x / np.max(np.abs(x)) * peak).astype(np.float32)


def write_wav(path: Path, data, rate=config.SAMPLE_RATE, subtype="FLOAT"):
    sf.write(path, data, rate, subtype=subtype)
    return path


def to_format(src: Path, dest: Path, *args):
    subprocess.run(["ffmpeg", "-v", "error", "-y", "-i", str(src), *args, str(dest)], check=True)
    return dest


class FakeEngine:
    calls = 0

    def __init__(self, settings):
        self.settings = settings

    def separate(self, audio):
        FakeEngine.calls += 1
        print("backend chatter on stdout")  # must never reach groove's stdout
        return {name: (audio * np.float32(share)).astype(np.float32) for name, share in SHARES.items()}


@pytest.fixture
def fake_backend(monkeypatch):
    FakeEngine.calls = 0
    monkeypatch.setattr(separator, "load", lambda settings: FakeEngine(settings))
    return FakeEngine


@pytest.fixture
def song(tmp_path):
    return write_wav(tmp_path / "song.wav", tone())


def run(capsys, *argv):
    """Run groove in-process with --json; return (exit code, parsed result)."""
    code = cli.main([*map(str, argv), "--json"])
    out = capsys.readouterr().out
    lines = [l for l in out.splitlines() if l.strip()]
    assert len(lines) == 1, f"stdout must hold exactly one JSON object, got: {out!r}"
    return code, json.loads(lines[0])


def rms(x):
    return float(np.sqrt(np.mean(np.square(x, dtype=np.float64))))
