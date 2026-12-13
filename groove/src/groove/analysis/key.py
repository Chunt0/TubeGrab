"""Key and mode from the separated stems: which notes the music uses, and which one it
centres on.

Funk, soul and jazz often vamp on one or two chords in a mode (E Dorian, G Mixolydian),
where a major/minor key profile misreads the centre. So the estimate has two parts:

- **Scale:** the major scale (seven notes) holding the most of the music, averaging three
  measures: the chroma of every stem but the drums, the transcribed bass notes, and the
  notes of the recognized chords (by time). The chords often decide it: a pentatonic bass
  line and a quiet 7th degree leave two scales almost tied.
- **Centre:** among that scale's notes, the average of how often the bass plays it on the
  first beat of the bar (the One) and how long chords rooted on it last; without bars, the
  bass's most played note. When another note scores 80% as high or more, it's given as
  "or": a two-chord vamp can be heard from either chord.

The mode follows from where the centre sits in the scale (E in D major: Dorian)."""

from __future__ import annotations

from collections import Counter

import numpy as np

from .theory import Chord, MAJOR_STEPS, MINOR_MODES, MODE_NAMES, MODES, scale, spelled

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


def chord_profile(chords) -> tuple[np.ndarray, Counter]:
    """Seconds of each pitch class in the recognized chords' notes, and seconds of each
    chord root."""
    tones = np.zeros(12)
    roots: Counter = Counter()
    for start, end, label in chords or []:
        c = Chord(label)
        if not c.is_chord:
            continue
        for k in c.pitch_classes():
            tones[k] += end - start
        roots[c.root] += end - start
    return tones, roots


def _share(vec, template) -> float | None:
    total = float(np.sum(vec))
    return float((template * vec).sum() / total) if total > 0 else None


def estimate(chroma_vec, notes, bars, chords=None) -> dict:
    template = np.zeros(12)
    template[list(MAJOR_STEPS)] = 1
    chroma_vec = np.asarray(chroma_vec, dtype=float)
    counts = Counter(p % 12 for _, _, p, _ in notes)
    bass_pc = np.array([counts[k] for k in range(12)], dtype=float)
    tones, roots = chord_profile(chords)
    fits = []
    for k in range(12):
        t = np.roll(template, k)
        parts = [x for x in (_share(chroma_vec, t), _share(bass_pc, t), _share(tones, t)) if x is not None]
        fits.append(sum(parts) / len(parts) if parts else 0.0)
    order = np.argsort(fits)[::-1]
    parent = int(order[0])
    names = spelled(parent)
    notes_in = scale(parent)

    one = on_the_one(notes, bars)
    bass_basis = one if sum(one[k] for k in notes_in) else counts
    bass_total = sum(bass_basis[k] for k in notes_in)
    root_total = sum(roots[k] for k in notes_in)
    weight = {}
    for k in notes_in:
        parts = []
        if bass_total:
            parts.append(bass_basis[k] / bass_total)
        if root_total:
            parts.append(roots[k] / root_total)
        weight[k] = sum(parts) / len(parts) if parts else float(chroma_vec[k])
    ranked = sorted(notes_in, key=lambda k: -weight[k])
    centre = ranked[0]
    basis_name = " and ".join(x for x, on in (("bass on the one" if bass_basis is one else "bass notes", bass_total),
                                               ("chord roots", root_total)) if on) or "chroma"

    def describe(c):
        mode = MODES[(c - parent) % 12]
        return {"tonic": names[c], "mode": mode, "name": f"{names[c]} {MODE_NAMES.get(mode, mode.capitalize())}",
                "quality": "minor" if mode in MINOR_MODES else "major"}

    best = describe(centre)
    alternatives = []
    for c in ranked[1:3]:
        if weight[c]:
            alternatives.append({**describe(c), "share": round(weight[c], 2)})
    second = int(order[1])
    share = weight[centre]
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
        "centre_basis": basis_name,
        "centre_share": round(share, 2) if share else None,
        "alternatives": alternatives,
        "bass_notes": [{"note": names[k], "share": round(v / max(1, sum(counts.values())), 3)} for k, v in counts.most_common(8)],
    }
