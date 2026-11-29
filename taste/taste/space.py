"""The library as vectors in memory: "sounds like" (CLAP, MERT's low and high layers
and texture, EffNet, and measured rhythm, timbre and arc, each centred on the library
so what every song shares doesn't count, mixed by the sound/style dial), text search
(CLAP's own audio-text space), and a compact feature matrix for the taste model.

A song needs CLAP, EffNet and the tags to be in the space. A block it doesn't have
yet (a new block still being indexed) counts as the library's average: no pull
either way, so songs stay findable while the index catches up."""

import re
import unicodedata

import numpy as np

from .config import MEASURED, SOUND_DEFAULT, SPACES, weights
from .store import Store

TAGS = ("styles", "moodtheme", "instrument")
SCALARS = ("aggressive", "happy", "party", "relaxed", "sad", "acoustic", "electronic", "danceable",
           "instrumental", "female", "approachability", "engagement")


_VERSION = re.compile(r"\s*[\(\[][^\)\]]*[\)\]]|\s+-\s+(?:\d{4}\s+)?(?:remaster|live|mono|stereo|single|album|radio|edit|version|demo|bonus).*$",
                      re.IGNORECASE)


def song_key(artist: str, title: str) -> str:
    """The same song on two albums (or as a remaster) shares this: artist and title,
    without "(Album Version)", "[Remastered 2011]", "- Live" and the like."""
    def fold(s):
        s = unicodedata.normalize("NFKD", s or "")
        return " ".join("".join(c for c in s if not unicodedata.combining(c)).casefold().split())
    return f"{fold(artist)}|{fold(_VERSION.sub('', title or '')) or fold(title)}"


CORE = ("clap", "effnet")       # a song is in the space once it has these (and the tags)


def unit(x: np.ndarray) -> np.ndarray:
    return x / (np.linalg.norm(x, axis=-1, keepdims=True) + 1e-9)


def zscore(x: np.ndarray) -> np.ndarray:
    return (x - x.mean()) / (x.std() + 1e-9)


class Space:
    def __init__(self, store: Store, dims: int = 192):
        mats = {s: store.matrix(s) for s in (*SPACES, *TAGS)}
        core = [mats[s][0] for s in (*CORE, *TAGS)]
        refs = sorted(set.intersection(*(set(r) for r in core))) if all(len(r) for r in core) else []
        self.refs = refs
        self.idx = {r: i for i, r in enumerate(refs)}
        known = store.known()
        self.meta = [known[r] for r in refs]
        feats = store.features()
        self.feats = [feats.get(r, {}) for r in refs]
        self.n = len(refs)
        self.coverage: dict[str, float] = {}
        if not self.n:
            return

        missing: dict[str, np.ndarray] = {}

        def rows(space):
            """(n, d) in self.refs order; songs without the block get its average."""
            r, m = mats[space]
            pos = {x: i for i, x in enumerate(r)}
            have = np.array([x in pos for x in refs])
            self.coverage[space] = float(have.mean())
            missing[space] = ~have
            if not have.any():
                return None
            out = np.empty((self.n, m.shape[1]), np.float32)
            out[have] = m[[pos[x] for x in np.array(refs)[have]]]
            out[~have] = out[have].mean(0)
            return out

        raw = {s: rows(s) for s in (*SPACES, *TAGS)}
        self.clap_raw = unit(raw["clap"])                       # for text search
        self.V = {}
        for s in SPACES:
            x = raw[s]
            if x is None:
                continue
            if s in MEASURED:      # mixed units (Hz, dB, ratios): each measurement on one scale, outliers held in
                x = np.clip((x - x.mean(0)) / (x.std(0) + 1e-6), -4, 4)
            v = unit(x - x.mean(0))
            v[missing[s]] = 0             # not indexed yet: no pull either way
            self.V[s] = v
        self.tags = {s: raw[s] for s in TAGS}
        self.scalars = np.array([[f.get(k, 0.5) or 0.0 for k in SCALARS] for f in self.feats], np.float32)
        self.bpm = np.array([f.get("bpm") or 0 for f in self.feats], np.float32)
        self.loud = np.array([f.get("loudness_db") or -20 for f in self.feats], np.float32)
        self.artist = [m.get("artist") or "" for m in self.meta]
        self.album = [m.get("collection") or "" for m in self.meta]
        self.duration = np.array([m.get("duration") or 0 for m in self.meta], np.float32)
        self.key = [song_key(m.get("artist"), m.get("title")) for m in self.meta]
        self.Z = self._compact(raw, dims)

    def _compact(self, raw, dims) -> np.ndarray:
        """Every block standardised, weighted so each counts about equally, then PCA
        over the whole library (unlabelled songs teach the shape of the space)."""
        blocks = list(self.V.values()) + [np.sqrt(np.clip(raw[s], 0, None)) for s in TAGS] + [self.scalars]
        parts = []
        for b in blocks:
            b = (b - b.mean(0)) / (b.std(0) + 1e-6)
            parts.append(b / np.sqrt(b.shape[1]))
        X = np.concatenate(parts, 1).astype(np.float32)
        k = min(dims, X.shape[0] - 1, X.shape[1])
        if k < 2:
            return unit(X)
        Xc = X - X.mean(0)
        _, _, vt = _rsvd(Xc, k) if min(X.shape) > 2 * k else np.linalg.svd(Xc, full_matrices=False)
        return unit((X - X.mean(0)) @ vt[:k].T)

    # ------------------------------------------------------------ similarity
    def _weights(self, sound: float | None) -> dict[str, float]:
        """The dial's weights over the blocks this space has, summing to 1."""
        w = {s: x for s, x in weights(SOUND_DEFAULT if sound is None else sound).items() if s in self.V and x > 0}
        total = sum(w.values()) or 1.0
        return {s: x / total for s, x in w.items()}

    def sim_to(self, i: int | list[int], sound: float | None = None) -> np.ndarray:
        """Weighted cosine of every song to song i (or to the mean of several).
        `sound`: 0 = by style (what the music is), 1 = by sound (timbre, rhythm, texture)."""
        ii = [i] if isinstance(i, (int, np.integer)) else list(i)
        total = np.zeros(self.n, np.float32)
        for s, w in self._weights(sound).items():
            q = unit(self.V[s][ii].mean(0))
            total += w * (self.V[s] @ q)
        return total

    def sim_matrix(self, ii: list[int], sound: float | None = None) -> np.ndarray:
        """Pairwise "sounds like" among a few songs."""
        out = np.zeros((len(ii), len(ii)), np.float32)
        for s, w in self._weights(sound).items():
            v = self.V[s][ii]
            out += w * (v @ v.T)
        return out

    def distinct(self, order, n: int, skip=()) -> list[int]:
        """The first n of `order` (song indexes), one per song (see song_key)."""
        seen, out = {self.key[i] for i in skip}, []
        for i in order:
            i = int(i)
            if self.key[i] not in seen:
                seen.add(self.key[i])
                out.append(i)
                if len(out) >= n:
                    break
        return out

    def text_sim(self, text_vec: np.ndarray) -> np.ndarray:
        return self.clap_raw @ text_vec

    def energy(self) -> np.ndarray:
        """0..1: loud, aggressive, danceable, fast (for playlist arcs)."""
        a, d = self.scalars[:, SCALARS.index("aggressive")], self.scalars[:, SCALARS.index("danceable")]
        r = self.scalars[:, SCALARS.index("relaxed")]
        e = zscore(self.loud) + zscore(a) + 0.5 * zscore(d) - 0.7 * zscore(r) + 0.3 * zscore(np.clip(self.bpm, 60, 200))
        return (np.argsort(np.argsort(e)) / max(self.n - 1, 1)).astype(np.float32)


def _rsvd(X: np.ndarray, k: int, oversample: int = 20, iters: int = 4, seed: int = 0):
    """Randomised SVD (Halko et al.): the top k directions of a tall matrix, quickly."""
    rng = np.random.default_rng(seed)
    Q = np.linalg.qr(X @ rng.standard_normal((X.shape[1], k + oversample)).astype(np.float32))[0]
    for _ in range(iters):
        Q = np.linalg.qr(X @ (X.T @ Q))[0]
    _, s, vt = np.linalg.svd(Q.T @ X, full_matrices=False)
    return None, s, vt
