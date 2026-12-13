"""Key and mode from the separated stems: which notes the music uses, and which one it
centres on.

Funk, soul and jazz often vamp on one or two chords in a mode (E Dorian, G Mixolydian),
where a major/minor key profile misreads the centre. So the estimate has two parts:

- **Scale:** the major scale (seven notes) holding the most of the music: half from the
  chroma of every stem but the drums, half from the transcribed bass notes.
- **Centre:** the note the bass plays most on the first beat of the bar (the One), among
  that scale's notes; without bars, the bass's most played note. When another note is
  almost as common there (80% as often or more), it's given as "or": a two-chord vamp
  can be heard from either chord.

The mode follows from where the centre sits in the scale (E in D major: Dorian)."""

from __future__ import annotations

from collections import Counter

import numpy as np

from .theory import MAJOR_STEPS, MINOR_MODES, MODE_NAMES, MODES, scale, spelled

CHROMA_SR = 22050


def chroma(stems: dict[str, np.ndarray], sample_rate: int) -> np.ndarray:
    """Mean 12-bin CQT chroma of everything but the drums."""
    import librosa

    harmonic = sum(s for name, s in stems.items() if name != "drums")
    mono = harmonic.mean(axis=1) if harmonic.ndim == 2 else harmonic
    y = librosa.resample(np.ascontiguousarray(mono, dtype=np.float32), orig_sr=sample_rate, target_sr=CHROMA_SR)
    return librosa.feature.chroma_cqt(y=y, sr=CHROMA_SR, hop_length=2048).mean(axis=1)


def on_the_one(notes, bars) -> Counter:
    """Pitch classes of bass notes that start on a bar's first sixteenth."""
    c: Counter = Counter()
    starts = np.array([s for s, *_ in notes]) if notes else np.array([])
    for bar in bars:
        length = bar["end"] - bar["start"]
        if length <= 0 or not len(starts):
            continue
        slack = length / 32
        i = np.searchsorted(starts, bar["start"] - slack)
        if i < len(notes) and abs(notes[i][0] - bar["start"]) <= slack:
            c[notes[i][2] % 12] += 1
    return c


def estimate(chroma_vec, notes, bars) -> dict:
    template = np.zeros(12)
    template[list(MAJOR_STEPS)] = 1
    chroma_vec = np.asarray(chroma_vec, dtype=float)
    counts = Counter(p % 12 for _, _, p, _ in notes)
    bass_pc = np.array([counts[k] for k in range(12)], dtype=float)
    fits = []
    for k in range(12):
        t = np.roll(template, k)
        f_chroma = float((t * chroma_vec).sum() / chroma_vec.sum()) if chroma_vec.sum() > 0 else 0.0
        f_bass = float((t * bass_pc).sum() / bass_pc.sum()) if bass_pc.sum() > 0 else f_chroma
        fits.append(0.5 * f_chroma + 0.5 * f_bass)
    order = np.argsort(fits)[::-1]
    parent = int(order[0])
    names = spelled(parent)
    notes_in = scale(parent)

    one = on_the_one(notes, bars)
    basis = one if sum(one[k] for k in notes_in) else counts
    ranked = sorted(notes_in, key=lambda k: -basis[k])
    total = sum(basis[k] for k in notes_in) or 1
    centre = ranked[0]
    if not basis[centre]:  # no bass at all: the strongest chroma note of the scale
        centre = max(notes_in, key=lambda k: chroma_vec[k])

    def describe(c):
        mode = MODES[(c - parent) % 12]
        return {"tonic": names[c], "mode": mode, "name": f"{names[c]} {MODE_NAMES.get(mode, mode.capitalize())}",
                "quality": "minor" if mode in MINOR_MODES else "major"}

    best = describe(centre)
    alternatives = []
    for c in ranked[1:3]:
        if basis[c]:
            alternatives.append({**describe(c), "share": round(basis[c] / total, 2)})
    second = int(order[1])
    share = basis[centre] / total if basis[centre] else 0
    close = [a["name"] for a in alternatives if share and a["share"] >= 0.8 * share]
    return {
        **best,
        "or": close[0] if close else None,  # an alternative centre almost as strong
        "key": f"{best['tonic']} {best['quality']}",
        "scale": [names[k] for k in sorted(notes_in, key=lambda k: (k - centre) % 12)],
        "parent_major": f"{names[parent]} major",
        "scale_fit": round(fits[parent], 3),
        "runner_up_scale": f"{spelled(second)[second]} major",
        "runner_up_fit": round(fits[second], 3),
        "centre_basis": "bass on the one" if basis is one else "bass notes",
        "centre_share": round(basis[centre] / total, 2) if basis[centre] else None,
        "alternatives": alternatives,
        "bass_notes": [{"note": names[k], "share": round(v / max(1, sum(counts.values())), 3)} for k, v in counts.most_common(8)],
    }
