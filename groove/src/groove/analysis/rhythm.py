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


def beat_period(beats) -> float:
    """The song's beat length: the median interval weighted by duration, so the level the
    song spends most of its time at wins over a stretch tracked at twice the speed."""
    ibi = np.diff(np.asarray(beats, dtype=float))
    order = np.argsort(ibi)
    cum = np.cumsum(ibi[order])
    return float(ibi[order][np.searchsorted(cum, cum[-1] / 2)])


def single_level(beats: list[float]) -> tuple[list[float], int]:
    """Drop beats tracked at twice the song's tempo (a busy hi-hat section read as the beat,
    a doubled hit), keeping the ones that continue the grid before them. Returns the beats
    and how many were dropped."""
    if len(beats) < 4:
        return list(beats), 0
    period = beat_period(beats)
    kept = [beats[0]]
    for t in beats[1:]:
        if t - kept[-1] < 0.7 * period:
            continue  # too soon after the last kept beat: an off-beat at the doubled level
        kept.append(t)
    return kept, len(beats) - len(kept)


def regular_downbeats(beats: list[float], downbeats: list[float], per_bar: int, confirm: int = 3) -> list[float]:
    """Downbeats every `per_bar` beats. The phase follows the detected downbeats but only
    changes where `confirm` of them in a row agree on a new one, so scattered misplaced
    downbeats don't break the bars; a real odd bar (agreed on afterwards) is kept."""
    index = {round(t, 4): i for i, t in enumerate(beats)}
    detected = [index[round(d, 4)] for d in downbeats if round(d, 4) in index]
    if not detected or not per_bar:
        return list(downbeats)
    anchor = detected[0]
    anchors = [(0, anchor)]  # (from beat index, phase anchor)
    for k, i in enumerate(detected):
        if (i - anchor) % per_bar == 0:
            continue
        following = detected[k:k + confirm]
        if len(following) == confirm and all((j - i) % per_bar == 0 for j in following):
            anchor = i
            anchors.append((i, anchor))
    out = []
    for n, (start, a) in enumerate(anchors):
        end = anchors[n + 1][0] if n + 1 < len(anchors) else len(beats)
        out += [beats[i] for i in range(start, end) if i >= a and (i - a) % per_bar == 0]
    return out


def describe(beats: list[float], downbeats: list[float]) -> dict:
    """Tempo, meter and the bar grid from beat and downbeat times.

    Each beat gets its place in the bar (1 on downbeats); beats before the first downbeat
    are a pickup. Bars run from one downbeat to the next (the last bar to the end of the
    beats). Tempo comes from the median beat interval, ignoring outliers (pauses, missed
    beats); start and end tempos from the first and last quarter of the song.

    The tracker's output is cleaned first: stretches tracked at double tempo are thinned
    to the song's level, and the downbeats are made regular (see regular_downbeats)."""
    beats, dropped = single_level(beats)
    raw_bars = _bar_lengths(beats, downbeats)
    meter = Counter(raw_bars[:-1] or raw_bars).most_common(1)[0][0] if raw_bars else None
    regular = regular_downbeats(beats, downbeats, meter) if meter else list(downbeats)
    kept = {round(t, 4) for t in beats}
    moved = len({round(d, 4) for d in regular} ^ {round(d, 4) for d in downbeats if round(d, 4) in kept})
    downbeats = regular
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
        "beats_dropped": dropped,  # tracked at double tempo
        "downbeats_moved": moved,
        "bar_count": len(bars),
        "irregular_bars": [bar["number"] for bar in bars[:-1] if bar["beats"] != per_bar],
        "beats": [{"time": t, "position": p} for t, p in zip(beats, positions)],
        "bars": bars,
    }


def _bar_lengths(beats, downbeats) -> list[int]:
    down = sorted(set(round(d, 4) for d in downbeats))
    idx = [i for i, t in enumerate(beats) if round(t, 4) in set(down)]
    return [b - a for a, b in zip(idx, idx[1:])] + ([len(beats) - idx[-1]] if idx else [])
