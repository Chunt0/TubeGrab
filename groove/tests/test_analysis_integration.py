"""The real analysis models on the GPU, on a synthetic song whose tempo, chords, key and
bass line are known. Needs CUDA and the downloaded models (`groove models download --model
chordformer`, `--model beat-this`, and the separation model); skipped otherwise."""

import json
import os
import subprocess
import sys
from collections import Counter
from pathlib import Path

import mido
import numpy as np
import pytest

from groove import config, models

from conftest import write_wav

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
        return f"BS-Roformer-SW isn't downloaded to {MODEL_DIR}"
    for m in ("chordformer", "beat-this"):
        if not models.verify(models.ANALYSIS_MODELS[m], MODEL_DIR / m):
            return f"{m} isn't downloaded to {MODEL_DIR} (groove models download --model {m})"
    return None


skip = _ready()
if skip:
    pytest.skip(skip, allow_module_level=True)

BPM = 120
BEAT = 60 / BPM
# one chord per bar: (name, root pitch class, triad intervals, bass MIDI note)
BARS = [("C", 0, (0, 4, 7), 36), ("C", 0, (0, 4, 7), 36), ("Am", 9, (0, 3, 7), 33), ("F", 5, (0, 4, 7), 41),
        ("G", 7, (0, 4, 7), 43), ("G", 7, (0, 4, 7), 43), ("C", 0, (0, 4, 7), 36), ("C", 0, (0, 4, 7), 36)] * 2
LEAD = 0.5  # seconds of silence before the first downbeat


def hz(midi):
    return 440.0 * 2 ** ((midi - 69) / 12)


def song(rate=config.SAMPLE_RATE, seed=3):
    rng = np.random.default_rng(seed)
    seconds = LEAD + len(BARS) * 4 * BEAT + 1.0
    n = int(seconds * rate)
    out = np.zeros((n, 2))

    def add(start, sig, left, right):
        s = int(start * rate)
        sig = sig[: max(0, n - s)]
        out[s:s + len(sig), 0] += left * sig
        out[s:s + len(sig), 1] += right * sig

    for b, (_name, root, triad, bass) in enumerate(BARS):
        bar = LEAD + b * 4 * BEAT
        t = np.arange(int(4 * BEAT * rate)) / rate
        chord = sum(sum(np.sin(2 * np.pi * hz(60 + root + iv) * k * t) * 0.5 ** k for k in range(1, 7))
                    for iv in triad) * np.exp(-t * 0.6)
        add(bar, chord, 0.10, 0.16)
        tb = np.arange(int(BEAT * 0.9 * rate)) / rate
        for beat in range(4):
            note = sum(np.sin(2 * np.pi * hz(bass) * k * tb) / k for k in range(1, 6)) * np.exp(-tb * 3)
            add(bar + beat * BEAT, note, 0.30, 0.30)
        th = np.arange(int(0.2 * rate)) / rate
        for e in range(8):
            at = bar + e * BEAT / 2
            if e % 4 == 0:
                hit = np.sin(2 * np.pi * (50 + 80 * np.exp(-th * 30)) * th) * np.exp(-th * 12)
            elif e % 4 == 2:
                hit = (rng.standard_normal(len(th)) * 0.6 + np.sin(2 * np.pi * 190 * th)) * np.exp(-th * 18)
            else:
                hit = rng.standard_normal(len(th)) * np.exp(-th * 60) * 0.4
            add(at, hit, 0.35, 0.30)
    return (out / np.abs(out).max() * 0.8).astype(np.float32)


def groove(*argv):
    r = subprocess.run([sys.executable, "-m", "groove.cli", *map(str, argv), "--json"], capture_output=True, text=True,
                       env={**os.environ, "GROOVE_MODEL_DIR": str(MODEL_DIR)})
    lines = r.stdout.strip().splitlines()
    assert len(lines) == 1, (r.stdout, r.stderr[-3000:])
    return r.returncode, json.loads(lines[0])


@pytest.fixture(scope="module")
def src(tmp_path_factory):
    return write_wav(tmp_path_factory.mktemp("song") / "song.wav", song())


def test_tempo(src):
    code, r = groove("tempo", src)
    assert code == 0, r
    assert r["bpm"] == pytest.approx(BPM, rel=0.02)
    assert r["beat_count"] >= len(BARS) * 4 - 2


def test_chords_follow_the_progression(src):
    code, r = groove("chords", src, "--overwrite")
    assert code == 0, r
    from groove.analysis.theory import Chord

    right = 0
    for b, (_name, root, triad, _bass) in enumerate(BARS):
        a, z = LEAD + b * 4 * BEAT + 0.3, LEAD + (b + 1) * 4 * BEAT - 0.3
        time = Counter()
        for c in r["chords"]:
            over = min(z, c["end"]) - max(a, c["start"])
            if over > 0:
                time[c["label"]] += over
        got = Chord(time.most_common(1)[0][0])
        right += got.root == root and (3 in got.intervals) == (3 in triad)
    assert right >= 0.85 * len(BARS), r["chords"]


def test_bass_transcription_finds_the_roots(src, tmp_path):
    code, r = groove("transcribe", src, "--instrument", "bass", "--output-dir", tmp_path)
    assert code == 0, r
    hits = 0
    for b, (*_x, bass) in enumerate(BARS):
        for beat in range(4):
            at = LEAD + (b * 4 + beat) * BEAT
            near = [n for n in r["notes"] if abs(n["start"] - at) < 0.06]
            hits += any(n["pitch"] % 12 == bass % 12 for n in near)
    assert hits >= 0.85 * len(BARS) * 4
    m = mido.MidiFile(r["outputs"][0])
    assert sum(1 for x in m.tracks[1] if x.type == "note_on") == r["note_count"]


def test_key_and_the_full_analysis(src, tmp_path):
    code, r = groove("key", src)
    assert code == 0, r
    assert (r["tonic"], r["mode"]) == ("C", "ionian")

    out = tmp_path / "reports"
    code, r = groove("analyze", src, "--output-dir", out)
    assert code == 0, r
    assert r["key"]["name"] == "C major" and r["tempo"]["bpm"] == pytest.approx(BPM, rel=0.02)
    # the key run above (which uses the chords too) left every stage in this test's cache
    assert r["cache_hits"] == {"beats": True, "chords:submission": True, "bass": True, "chroma": True}
    assert sorted(p.name for p in out.iterdir()) == ["song.analysis.json", "song.bass.mid", "song.chart.md",
                                                          "song.chords.lab"]
    chart = (out / "song.chart.md").read_text()
    assert "**Key:** C major" in chart and "| C " in chart and "Am" in chart
