"""The sound itself, measured: rhythm (tempo, groove, where the beat's energy sits),
timbre (spectral shape and its spread) and the song's arc (how loudness, brightness
and busyness move from start to end).

The learned embeddings average each song into a texture and hear little of its
rhythm: their nearest neighbours were barely closer in tempo than random songs.
These blocks are plain signal measurements, so "sounds like" can weigh groove and
tone directly. NumPy only (the beat positions come from Essentia's tracker), one
thread, a fraction of a second per song.

Each block is a short vector of raw measurements; the space standardises every
measurement across the library before comparing songs."""

import numpy as np

SR = 44100
VERSION = "sonic-1"        # change when a measurement changes: the blocks are then redone

# beat-energy bands (Hz): kick, bass, low mids, mids, presence, air
BANDS = [(20, 150), (150, 400), (400, 800), (800, 1600), (1600, 3200), (3200, 11000)]
CONTRAST_EDGES = [0, 200, 400, 800, 1600, 3200, 6400, SR / 2]
GROOVE_STEPS = 12                      # positions inside a beat: 12 hold straight 8ths/16ths and triplets
PERIODS = (1 / 4, 1 / 3, 1 / 2, 2 / 3, 3 / 4, 1, 3 / 2, 2, 3, 4)   # lags, in beats
ARC = 8                                # the song in eighths


def _frames(x: np.ndarray, n: int, hop: int) -> np.ndarray:
    if len(x) < n:
        x = np.pad(x, (0, n - len(x)))
    count = 1 + (len(x) - n) // hop
    return np.lib.stride_tricks.as_strided(x, (count, n), (x.strides[0] * hop, x.strides[0]), writeable=False)


def _stft(x: np.ndarray, n: int, hop: int) -> np.ndarray:
    """Magnitudes, (frames, n/2 + 1), in chunks so long songs stay small in memory."""
    win = np.hanning(n).astype(np.float32)
    fr = _frames(x, n, hop)
    out = np.empty((len(fr), n // 2 + 1), np.float32)
    for i in range(0, len(fr), 4096):
        out[i:i + 4096] = np.abs(np.fft.rfft(fr[i:i + 4096] * win, axis=1))
    return out


def _mel(n_fft: int, n_mels: int = 40, fmin: float = 30, fmax: float = 16000) -> np.ndarray:
    hz = np.fft.rfftfreq(n_fft, 1 / SR)
    m = lambda f: 2595 * np.log10(1 + f / 700)
    edges = 700 * (10 ** (np.linspace(m(fmin), m(fmax), n_mels + 2) / 2595) - 1)
    fb = np.zeros((len(hz), n_mels), np.float32)
    for k in range(n_mels):
        lo, mid, hi = edges[k:k + 3]
        fb[:, k] = np.clip(np.minimum((hz - lo) / (mid - lo), (hi - hz) / (hi - mid)), 0, None)
    return fb


def _dct(n_in: int, n_out: int) -> np.ndarray:
    k = np.arange(n_out)[:, None]
    return np.cos(np.pi / n_in * (np.arange(n_in) + 0.5) * k).astype(np.float32)


_MEL, _DCT = _mel(2048), _dct(40, 13)


def _interp(env: np.ndarray, t: np.ndarray) -> np.ndarray:
    return np.interp(t, np.arange(len(env)), env)


def onset_envelope(x: np.ndarray, hop: int = 512) -> np.ndarray:
    """Spectral flux on a log scale, half-wave rectified: how much new sound starts
    in each ~12 ms frame."""
    S = np.log1p(10 * _stft(x, 1024, hop))
    flux = np.clip(np.diff(S, axis=0), 0, None).sum(1)
    return np.concatenate([[0], flux]).astype(np.float32), S


def measure(x: np.ndarray, bpm: float, ticks: np.ndarray, bpm_conf: float = 0.0) -> tuple[dict, dict]:
    """(vectors {"rhythm", "timbre", "arc"}, readable features) for mono audio at 44.1 kHz,
    with the beat positions (seconds) and tempo from a beat tracker."""
    x = np.asarray(x, np.float32)
    hop_o = 512
    env, S_o = onset_envelope(x, hop_o)
    fps = SR / hop_o
    secs = len(x) / SR

    # ---------------------------------------------------------------- rhythm
    ticks = np.asarray(ticks, np.float64)
    ticks = ticks[(ticks > 0) & (ticks < secs)]
    bpm = float(bpm) if bpm and bpm > 0 else 0.0
    if bpm <= 0 and len(ticks) > 2:
        bpm = 60 / float(np.median(np.diff(ticks)))
    lb = np.log2(bpm) if bpm > 0 else np.log2(110)
    tempo = [np.sin(2 * np.pi * lb), np.cos(2 * np.pi * lb), lb - np.log2(110)]   # circle: half / double time meet
    intervals = np.diff(ticks)
    regular = float(np.std(intervals) / np.mean(intervals)) if len(intervals) > 2 else 1.0

    groove = np.full(GROOVE_STEPS, 1 / GROOVE_STEPS)
    if len(ticks) > 4:
        pos = (ticks[:-1, None] + intervals[:, None] * (np.arange(GROOVE_STEPS) / GROOVE_STEPS)) * fps
        groove = _interp(env, pos.ravel()).reshape(len(intervals), GROOVE_STEPS).mean(0)
        groove = groove - groove.min()          # where in the beat sound starts, as shares:
        groove = groove / (groove.sum() + 1e-9) # the same pattern played louder or softer stays the same

    e = env - env.mean()
    acf = np.fft.irfft(np.abs(np.fft.rfft(e, 2 * len(e))) ** 2)[:len(e)]
    acf = acf / (acf[0] + 1e-9)
    beat = fps * 60 / bpm if bpm > 0 else fps * 60 / 110
    period = _interp(acf, np.array([beat * r for r in PERIODS]))

    hz_o = np.fft.rfftfreq(1024, 1 / SR)
    P = np.expm1(S_o) / 10                              # back to magnitudes
    band_ratio = np.full((1, len(BANDS)), 1 / len(BANDS))
    if len(ticks) > 2:
        fr = np.clip((ticks * fps).astype(int), 0, len(P) - 1)
        Pb = P[fr] ** 2
        en = np.stack([Pb[:, (hz_o >= lo) & (hz_o < hi)].sum(1) for lo, hi in BANDS], 1)
        band_ratio = en / (en.sum(1, keepdims=True) + 1e-9)

    # onsets: peaks over a moving median
    k = int(fps * 0.1) | 1
    pad = np.pad(env, k // 2, mode="edge")
    med = np.median(_frames(pad, k, 1), axis=1)[:len(env)]
    thr = med + 0.5 * env.std()
    peaks = (env[1:-1] > env[:-2]) & (env[1:-1] >= env[2:]) & (env[1:-1] > thr[1:-1])
    onset_rate = float(peaks.sum() / max(secs, 1e-9))

    rhythm = np.concatenate([tempo, [min(bpm_conf, 5.32) / 5.32, regular, np.log1p(onset_rate)],
                             groove, period, band_ratio.mean(0), band_ratio.std(0)]).astype(np.float32)

    # ---------------------------------------------------------------- timbre
    hop = 1024
    S = _stft(x, 2048, hop)                              # (frames, 1025)
    power = S ** 2
    hz = np.fft.rfftfreq(2048, 1 / SR)
    total = power.sum(1) + 1e-12
    centroid = (power * hz).sum(1) / total
    cum = np.cumsum(power, 1)
    rolloff = hz[np.minimum((cum < 0.85 * cum[:, -1:]).sum(1), len(hz) - 1)]
    logS = np.log(S + 1e-6)
    flux = np.r_[0, np.sqrt((np.diff(S, axis=0) ** 2).sum(1))] / (np.sqrt(total) + 1e-9)
    flatness = np.exp(logS.mean(1)) / (S.mean(1) + 1e-9)
    fr = _frames(x, 2048, hop)[:len(S)]
    zcr = np.empty(len(fr), np.float32)
    for i in range(0, len(fr), 4096):
        c = fr[i:i + 4096]
        zcr[i:i + 4096] = (np.abs(np.diff(np.sign(c), axis=1)) > 0).mean(1)
    mfcc = np.log(power @ _MEL + 1e-10) @ _DCT.T          # (frames, 13)

    contrast, valley = [], []
    for lo, hi in zip(CONTRAST_EDGES[:-1], CONTRAST_EDGES[1:]):
        band = np.sort(S[:, (hz >= lo) & (hz < hi)], axis=1)
        n = max(1, int(round(0.02 * band.shape[1])))
        pk, vl = np.log(band[:, -n:].mean(1) + 1e-6), np.log(band[:, :n].mean(1) + 1e-6)
        contrast.append(pk - vl)
        valley.append(vl)
    contrast, valley = np.stack(contrast, 1), np.stack(valley, 1)

    rms_db = 10 * np.log10(power.sum(1) / (2048 / 2) + 1e-10)
    loud = rms_db[rms_db > rms_db.max() - 60] if len(rms_db) else rms_db     # leave out silence
    p10, p90 = (np.percentile(loud, [10, 90]) if len(loud) else (0, 0))

    def ms(v):
        return [float(np.mean(v)), float(np.std(v))]

    timbre = np.concatenate([mfcc.mean(0), mfcc.std(0),
                             ms(np.log(centroid + 1)), ms(np.log(rolloff + 1)), ms(flux), ms(flatness), ms(zcr),
                             contrast.mean(0), valley.mean(0), contrast.std(0),
                             [float(np.std(loud)) if len(loud) else 0.0, float(p90 - p10)]]).astype(np.float32)

    # ---------------------------------------------------------------- arc
    def eighths(v):
        parts = np.array_split(np.asarray(v, np.float64), ARC)
        return np.array([p.mean() if len(p) else 0.0 for p in parts])

    a_loud = eighths(rms_db)
    a_loud = a_loud - a_loud.mean()
    a_bright = eighths(np.log(centroid + 1))
    a_bright = a_bright - a_bright.mean()
    a_busy = eighths(env)
    a_busy = a_busy / (a_busy.mean() + 1e-9) - 1
    arc = np.concatenate([a_loud / 10, a_bright, a_busy,
                          [a_loud.std() / 10, a_bright.std(), a_busy.std()]]).astype(np.float32)

    straight, triplet = groove[GROOVE_STEPS // 2], groove[2 * GROOVE_STEPS // 3]
    feats = {
        "onset_rate": round(onset_rate, 2),
        "swing": round(float(triplet / (straight + triplet + 1e-9)), 3),     # > 0.5: the off-beat lands late (swung)
        "beat_regularity": round(1 - min(regular, 1.0), 3),
        "brightness_hz": round(float(np.exp(np.mean(np.log(centroid + 1)))), 0),
        "dynamic_range_db": round(float(p90 - p10), 1),
        "low_end": round(float(band_ratio.mean(0)[:2].sum()), 3),           # share of beat energy below 400 Hz
    }
    return {"rhythm": rhythm, "timbre": timbre, "arc": arc}, feats
