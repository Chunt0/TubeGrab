"""Beats, downbeats, tempo and meter with Beat This! (Foscarin, Schlüter, Widmer, ISMIR
2024; MIT), on the full mix, without the DBN post-processing (its authors' default)."""

from __future__ import annotations

from collections import Counter

import numpy as np


def track(stereo_44k: np.ndarray, checkpoint: str, device: str) -> tuple[list[float], list[float]]:
    """Beat and downbeat times in seconds."""
    from beat_this.inference import Audio2Beats

    beats, downbeats = Audio2Beats(checkpoint_path=checkpoint, device=device, dbn=False)(stereo_44k, 44100)
    return [round(float(b), 4) for b in beats], [round(float(d), 4) for d in downbeats]


def describe(beats: list[float], downbeats: list[float]) -> dict:
    """Tempo, meter and the bar grid from beat and downbeat times.

    Each beat gets its place in the bar (1 on downbeats); beats before the first downbeat
    are a pickup. Bars run from one downbeat to the next (the last bar to the end of the
    beats). Tempo comes from the median beat interval, ignoring outliers (pauses, missed
    beats); start and end tempos from the first and last quarter of the song."""
    b = np.asarray(beats, dtype=float)
    if len(b) < 4:
        return {"bpm": None, "bpm_start": None, "bpm_end": None, "tempo_stable": None, "beats_per_bar": None,
                "time_signature": None, "first_downbeat": downbeats[0] if downbeats else None,
                "beat_count": len(beats), "bar_count": 0, "beats": [], "bars": []}
    ibi = np.diff(b)
    med = float(np.median(ibi))
    steady = ibi[(ibi > med * 0.8) & (ibi < med * 1.25)]
    bpm = 60.0 / float(np.median(steady if len(steady) else ibi))
    q = max(2, len(b) // 4)
    start = 60.0 / float(np.median(np.diff(b[:q])))
    end = 60.0 / float(np.median(np.diff(b[-q:])))

    down = set(round(d, 4) for d in downbeats)
    positions, bars = [], []
    pos = None
    for i, t in enumerate(beats):
        if round(t, 4) in down:
            pos = 1
            bars.append({"start": t, "beats": 0})
        elif pos is not None:
            pos += 1
        positions.append(pos)  # None: pickup
        if bars and pos is not None:
            bars[-1]["beats"] += 1
    lengths = Counter(bar["beats"] for bar in bars[:-1] or bars)
    per_bar = lengths.most_common(1)[0][0] if lengths else None
    for i, bar in enumerate(bars):
        bar["number"] = i + 1
        bar["end"] = bars[i + 1]["start"] if i + 1 < len(bars) else round(float(b[-1] + med), 4)
    pickup = sum(1 for p in positions if p is None)
    return {
        "bpm": round(bpm, 1),
        "bpm_start": round(start, 1),
        "bpm_end": round(end, 1),
        "tempo_stable": abs(start - end) / bpm < 0.03,
        "beats_per_bar": per_bar,
        "time_signature": f"{per_bar}/4" if per_bar else None,
        "first_downbeat": downbeats[0] if downbeats else None,
        "pickup_beats": pickup,
        "beat_count": len(beats),
        "bar_count": len(bars),
        "irregular_bars": [bar["number"] for bar in bars[:-1] if bar["beats"] != per_bar],
        "beats": [{"time": t, "position": p} for t, p in zip(beats, positions)],
        "bars": bars,
    }
