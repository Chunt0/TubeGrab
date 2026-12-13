"""Bass transcription with Basic Pitch (Spotify, ICASSP 2022; Apache-2.0) on the separated
bass stem, reduced to one line.

Basic Pitch is polyphonic and also reports overtones; a bass line is one note at a time.
So: quiet detections are dropped (below 0.6 x the 20th percentile of note amplitudes), of
notes starting within 30 ms of each other the lowest strong one is kept, and a note ends
where the next one starts. Its small ONNX model runs on the CPU with onnxruntime whatever
--device says (TensorFlow, its other backend, needs NumPy 1)."""

from __future__ import annotations

import os
import tempfile

import numpy as np

ONSET_THRESHOLD = 0.5
FRAME_THRESHOLD = 0.3
MIN_NOTE_MS = 50
MIN_HZ = 28.0  # just under the low E string's 41 Hz, with room for a low B (31 Hz) or detuning
MAX_HZ = 500.0
TOGETHER = 0.03  # onsets this close count as one


def _import_basic_pitch():
    """Basic Pitch warns on import about the backends groove leaves out on purpose
    (TensorFlow, TFLite, CoreML) and resampy about pkg_resources; keep stderr for real news."""
    import logging
    import warnings

    root = logging.getLogger()
    level = root.level
    root.setLevel(logging.ERROR)
    try:
        with warnings.catch_warnings():
            warnings.simplefilter("ignore", UserWarning)
            from basic_pitch import ICASSP_2022_MODEL_PATH
            from basic_pitch.inference import Model, predict
    finally:
        root.setLevel(level)
    return ICASSP_2022_MODEL_PATH, Model, predict


def detect(bass_stem: np.ndarray, sample_rate: int) -> list[tuple[float, float, int, float]]:
    """Raw Basic Pitch note events: (start, end, midi, amplitude)."""
    import soundfile as sf

    ICASSP_2022_MODEL_PATH, Model, predict = _import_basic_pitch()

    fd, path = tempfile.mkstemp(suffix=".wav")
    os.close(fd)
    try:
        mono = bass_stem.mean(axis=1) if bass_stem.ndim == 2 else bass_stem
        sf.write(path, mono.astype(np.float32), sample_rate, subtype="FLOAT")
        _, _, events = predict(path, Model(ICASSP_2022_MODEL_PATH), onset_threshold=ONSET_THRESHOLD,
                               frame_threshold=FRAME_THRESHOLD, minimum_note_length=MIN_NOTE_MS,
                               minimum_frequency=MIN_HZ, maximum_frequency=MAX_HZ, multiple_pitch_bends=False)
    finally:
        os.unlink(path)
    return sorted((float(s), float(e), int(p), float(a)) for s, e, p, a, *_ in events)


def monophonic(events: list[tuple[float, float, int, float]]) -> list[tuple[float, float, int, float]]:
    if not events:
        return []
    floor = float(np.percentile([a for *_, a in events], 20)) * 0.6
    line: list[tuple[float, float, int, float]] = []
    for s, e, p, a in events:
        if a < floor:
            continue
        if line and abs(s - line[-1][0]) < TOGETHER:
            if p < line[-1][2] and a > line[-1][3] * 0.5:
                line[-1] = (s, e, p, a)
            continue
        line.append((s, e, p, a))
    out = []
    for i, (s, e, p, a) in enumerate(line):
        if i + 1 < len(line):
            e = min(e, line[i + 1][0])
        if e - s > 0.005:
            out.append((round(s, 4), round(e, 4), p, round(a, 3)))
    return out


def transcribe(bass_stem: np.ndarray, sample_rate: int) -> list[tuple[float, float, int, float]]:
    return monophonic(detect(bass_stem, sample_rate))
