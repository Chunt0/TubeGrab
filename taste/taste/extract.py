"""CPU side of indexing, run in worker processes: download a song, decode it once
to the three sample rates the models want, run Essentia (Discogs-EffNet and its
heads, tempo, key), measure rhythm, timbre and arc (sonic.py), and cut the windows
the GPU models hear. Each task says which of these it needs (`STAGES`), so a song
that only lacks a new block gets only that.

Essentia's TensorFlow would take the GPU too; the workers hide it
(CUDA_VISIBLE_DEVICES="" before essentia is imported), so the GPU stays with
CLAP and MERT in the main process. (This Essentia build computes on the CPU even
when it sees the GPU, so nothing is lost.)"""

import json
import os
import subprocess
import tempfile
from pathlib import Path

import numpy as np

from .config import MAX_DECODE_S, MODELS, WINDOW_S
from . import sonic

SR_CLAP, SR_EFFNET, SR_RHYTHM = 48000, 16000, 44100

# Essentia heads on the EffNet embeddings: name → (file, how to read it)
HEADS = {
    "styles": "genre_discogs400-discogs-effnet-1",
    "moodtheme": "mtg_jamendo_moodtheme-discogs-effnet-1",
    "instrument": "mtg_jamendo_instrument-discogs-effnet-1",
    "aggressive": "mood_aggressive-discogs-effnet-1",
    "happy": "mood_happy-discogs-effnet-1",
    "party": "mood_party-discogs-effnet-1",
    "relaxed": "mood_relaxed-discogs-effnet-1",
    "sad": "mood_sad-discogs-effnet-1",
    "acoustic": "mood_acoustic-discogs-effnet-1",
    "electronic": "mood_electronic-discogs-effnet-1",
    "danceable": "danceability-discogs-effnet-1",
    "instrumental": "voice_instrumental-discogs-effnet-1",
    "female": "gender-discogs-effnet-1",
    "approachability": "approachability_regression-discogs-effnet-1",
    "engagement": "engagement_regression-discogs-effnet-1",
}
MULTI = ("styles", "moodtheme", "instrument")      # kept as whole vectors too


def classes(head: str) -> list[str]:
    return json.loads((MODELS / f"{HEADS[head]}.json").read_text())["classes"]


def windows(audio: np.ndarray, sr: int, n_max: int = 8) -> np.ndarray:
    """A few WINDOW_S-second windows spread over the song (skipping the first and last
    tenth, where intros and fade-outs are), one per ~40 s, at least 1, at most n_max.
    Short songs are padded with silence."""
    w = WINDOW_S * sr
    if len(audio) <= w:
        return np.pad(audio, (0, w - len(audio)))[None, :]
    seconds = len(audio) / sr
    n = int(np.clip(round(seconds / 40), 1, n_max))
    if seconds < 3 * WINDOW_S:
        n = 1
    lo, hi = 0.1 * len(audio), 0.9 * len(audio) - w
    if hi <= lo:
        lo, hi = 0, len(audio) - w
    starts = np.linspace(lo, hi, n).astype(int) if n > 1 else np.array([int((lo + hi) / 2)])
    return np.stack([audio[s:s + w] for s in starts])


def decode(src: Path, tmp: Path) -> dict[int, np.ndarray]:
    """One ffmpeg run → mono float32 at each sample rate (the first MAX_DECODE_S seconds)."""
    outs = {sr: tmp / f"{sr}.f32" for sr in (SR_CLAP, SR_EFFNET, SR_RHYTHM)}
    cmd = ["ffmpeg", "-nostdin", "-v", "error", "-threads", "1", "-t", str(MAX_DECODE_S), "-i", str(src)]
    for sr, path in outs.items():
        cmd += ["-map", "0:a:0", "-ac", "1", "-ar", str(sr), "-f", "f32le", str(path)]
    r = subprocess.run(cmd, capture_output=True, timeout=600)
    if r.returncode:
        raise RuntimeError("ffmpeg: " + r.stderr.decode(errors="replace").strip()[-300:])
    out = {sr: np.fromfile(path, np.float32) for sr, path in outs.items()}
    if len(out[SR_CLAP]) < SR_CLAP:          # under a second: nothing to hear
        raise RuntimeError("no audio")
    return out


# ------------------------------------------------------------------ worker process

_ess = None


def _init() -> None:
    """Load Essentia and its models once per worker."""
    global _ess
    os.environ["CUDA_VISIBLE_DEVICES"] = ""
    os.environ.setdefault("TF_CPP_MIN_LOG_LEVEL", "3")
    # one thread each: the workers already fill the cores; TensorFlow's own pools on
    # top of that ran ~4 threads per core and halved the throughput
    for v in ("TF_NUM_INTRAOP_THREADS", "TF_NUM_INTEROP_THREADS", "OMP_NUM_THREADS"):
        os.environ[v] = "1"
    import essentia
    essentia.log.warningActive = essentia.log.infoActive = False
    import essentia.standard as es

    def head(name):
        meta = json.loads((MODELS / f"{HEADS[name]}.json").read_text())
        inp = meta["schema"]["inputs"][0]["name"]
        out = next(o["name"] for o in meta["schema"]["outputs"] if o.get("output_purpose") == "predictions")
        return es.TensorflowPredict2D(graphFilename=str(MODELS / f"{HEADS[name]}.pb"), input=inp, output=out)

    _ess = {
        "es": es,
        "effnet": es.TensorflowPredictEffnetDiscogs(graphFilename=str(MODELS / "discogs-effnet-bs64-1.pb"),
                                                     output="PartitionedCall:1"),
        "heads": {name: head(name) for name in HEADS},
        "classes": {name: classes(name) for name in HEADS},
        "rhythm": es.RhythmExtractor2013(method="degara"),
        "key": es.KeyExtractor(profileType="bgate"),
    }


def _positive(name: str, cls: list[str], probs: np.ndarray) -> float:
    """The probability of the head's positive class (heads disagree on class order)."""
    return float(probs[0] if len(cls) == 1 else probs[cls.index(name)])


STAGES = ("essentia", "sonic", "clap", "mert")


def analyze(task: tuple) -> dict:
    """task = (ref, name, media url or path[, stages]). Returns vectors, features (only
    the ones the stages made: they are merged into what's stored) and, when CLAP or
    MERT is wanted, the CLAP-rate windows for the GPU."""
    ref, name, src, stages = (*task, STAGES)[:4]
    stages = set(stages)
    if _ess is None:
        _init()
    with tempfile.TemporaryDirectory(prefix="taste-", dir="/dev/shm" if os.path.isdir("/dev/shm") else None) as d:
        tmp = Path(d)
        if src.startswith("http"):
            from .tubegrab import download
            path = tmp / ("in" + (Path(name).suffix or ".bin"))
            download(name, path)
        else:
            path = Path(src)
        audio = decode(path, tmp)
    a16, a44 = audio[SR_EFFNET], audio[SR_RHYTHM]
    wins = windows(audio[SR_CLAP], SR_CLAP) if stages & {"clap", "mert"} else None
    feats: dict = {}
    vectors: dict = {}
    beat = None
    if "essentia" in stages:
        beat = _essentia(a16, a44, vectors, feats)
    if "sonic" in stages:
        bpm, ticks, conf = beat or _ess["rhythm"](a44)[:3]
        v, f = sonic.measure(a44, bpm, ticks, conf)
        vectors.update(v)
        feats.update(f)
    return {"ref": ref, "vectors": vectors, "features": feats or None, "windows": wins,
            "gpu": sorted(stages & {"clap", "mert"})}


def _essentia(a16: np.ndarray, a44: np.ndarray, vectors: dict, feats: dict) -> tuple:
    """Discogs-EffNet, its heads, tempo, key, loudness → vectors and feats (in place).
    Returns the beat tracker's (bpm, ticks, confidence) for the sonic measurements."""
    emb = _ess["effnet"](a16)                       # (patches, 1280)
    feats["seconds"] = round(len(a16) / SR_EFFNET, 1)
    vectors["effnet"] = emb.mean(0)
    for hname, algo in _ess["heads"].items():
        probs = np.asarray(algo(emb)).mean(0)
        cls = _ess["classes"][hname]
        if hname in MULTI:
            vectors[hname] = probs
            top = np.argsort(-probs)[:5]
            feats[hname] = [[cls[i], round(float(probs[i]), 3)] for i in top]
        else:
            feats[hname] = round(_positive(hname, cls, probs), 3)
    bpm, ticks, conf, _, _ = _ess["rhythm"](a44)
    key, scale, strength = _ess["key"](a44)
    rms = float(np.sqrt(np.mean(np.square(a16)))) if len(a16) else 0.0
    feats.update(bpm=round(float(bpm), 1), bpm_conf=round(float(conf), 2), key=key, scale=scale,
                 key_strength=round(float(strength), 2), loudness_db=round(20 * np.log10(rms + 1e-9), 1))
    return bpm, ticks, conf
