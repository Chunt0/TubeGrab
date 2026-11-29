"""The taste model: what the user's hearts, dislikes and plays say about the rest.

Labels (strongest first; a song's own mark beats its album's, which beats its artist's):
  song heart / dislike      1 / 0, weight 3
  album heart / dislike     1 / 0, weight 1 per song
  artist heart / dislike    1 / 0, weight 1 per song, but at most 20 in all per artist
  played 3+ times           1, weight 0.5
  everything else           a light "typical of the library" 0 (positive-unlabelled
                            learning: the model learns what sets liked songs apart)

Scores, for every song:
  p         a logistic regression on the compact features
  knn       closeness to the nearest liked songs minus the nearest disliked ones
            (taste comes in clusters; an average of everything liked would blur them)
  taste     the mean of the two as percentiles: 0–100, "better than x % of the library"
  unsure    spread of p over a bootstrap ensemble: where a mark would teach the most
"""

import numpy as np
from sklearn.linear_model import LogisticRegression

from .space import SCALARS, TAGS, Space

ARTIST_CAP = 20.0
PLAYS_LIKED = 3


def labels(space: Space, marks: dict, plays: dict[str, int]) -> tuple[np.ndarray, np.ndarray, list[str]]:
    """(y, w, source) per song; w = 0 for songs with no signal (background added later)."""
    fav, bad = marks.get("fav", {}), marks.get("dislike", {})
    y = np.zeros(space.n, np.float32)
    w = np.zeros(space.n, np.float32)
    src = [""] * space.n
    per_artist: dict[str, int] = {}
    for a in space.artist:
        per_artist[a] = per_artist.get(a, 0) + 1

    def put(i, label, weight, why):
        y[i], w[i], src[i] = label, weight, why

    fa, ba = set(fav.get("artists", [])), set(bad.get("artists", []))
    fal, bal = set(fav.get("albums", [])), set(bad.get("albums", []))
    fs, bs = set(fav.get("songs", [])), set(bad.get("songs", []))
    for i, ref in enumerate(space.refs):
        a, al = space.artist[i], space.album[i]
        if ref in fs:
            put(i, 1, 3.0, "heart")
        elif ref in bs:
            put(i, 0, 3.0, "dislike")
        elif al in fal:
            put(i, 1, 1.0, "album heart")
        elif al in bal:
            put(i, 0, 1.0, "album dislike")
        elif a in fa:
            put(i, 1, min(1.0, ARTIST_CAP / per_artist[a]), "artist heart")
        elif a in ba:
            put(i, 0, min(1.0, ARTIST_CAP / per_artist[a]), "artist dislike")
        elif plays.get(ref, 0) >= PLAYS_LIKED:
            put(i, 1, 0.5, f"played {plays[ref]}×")
    return y, w, src


class Taste:
    def __init__(self, space: Space, marks: dict, plays: dict[str, int], bootstraps: int = 12, seed: int = 0):
        self.space, self.marks, self.plays = space, marks, plays
        self.y, self.w, self.src = labels(space, marks, plays)
        self.labelled = self.w > 0
        self.pos = self.labelled & (self.y == 1)
        self.neg = self.labelled & (self.y == 0)
        self.rng = np.random.default_rng(seed)
        n = space.n
        self.ready = bool(self.pos.sum() >= 3)
        if not self.ready:
            self.p = self.knn = self.taste = np.full(n, 0.5, np.float32)
            self.unsure = np.ones(n, np.float32)
            return
        X, yy, ww = self._training()
        self.clf = self._fit(X, yy, ww)
        Z = space.Z
        self.p = self.clf.predict_proba(Z)[:, 1].astype(np.float32)
        ens = []
        for _ in range(bootstraps):
            k = self.rng.integers(0, len(yy), len(yy))
            if len(set(yy[k])) < 2:
                continue
            ens.append(self._fit(X[k], yy[k], ww[k]).predict_proba(Z)[:, 1])
        self.unsure = np.std(ens, 0).astype(np.float32) if ens else np.ones(n, np.float32)
        self.knn = self._knn()
        self.taste = (100 * (_pct(self.p) + _pct(self.knn)) / 2).astype(np.float32)

    # ------------------------------------------------------------ training
    def _training(self, leave_out: np.ndarray | None = None):
        """Labelled songs, plus the background: unlabelled songs as light negatives,
        weighing half as much in all as the positives. `leave_out`: songs to keep out
        entirely (held-out artists while evaluating)."""
        Z = self.space.Z
        out = np.zeros(self.space.n, bool) if leave_out is None else leave_out
        lab = np.where(self.labelled & ~out)[0]
        bg = np.where(~self.labelled & ~out)[0]
        if len(bg) > 3000:
            bg = self.rng.choice(bg, 3000, replace=False)
        pos_w = self.w[self.pos & ~out].sum()
        bg_w = np.full(len(bg), 0.5 * pos_w / max(len(bg), 1), np.float32)
        X = np.concatenate([Z[lab], Z[bg]])
        yy = np.concatenate([self.y[lab], np.zeros(len(bg), np.float32)])
        ww = np.concatenate([self.w[lab], bg_w])
        return X, yy, ww

    @staticmethod
    def _fit(X, y, w, C: float = 0.5):
        return LogisticRegression(C=C, max_iter=2000).fit(X, y, sample_weight=w)

    def _knn(self, k: int = 5) -> np.ndarray:
        Z = self.space.Z

        def near(mask):
            idx = np.where(mask)[0]
            if not len(idx):
                return np.zeros(len(Z), np.float32)
            S = Z @ Z[idx].T                                   # (n, |set|)
            S[idx, np.arange(len(idx))] = -1                    # not itself
            kk = min(k, len(idx))
            return np.sort(np.partition(S, -kk, 1)[:, -kk:], 1).mean(1)

        strong_pos = self.pos & (self.w >= 0.5)
        return (near(strong_pos) - 0.8 * near(self.neg)).astype(np.float32)

    # ------------------------------------------------------------ answers
    def nearest(self, i: int, mask: np.ndarray, k: int = 3) -> list[tuple[int, float]]:
        idx = np.where(mask)[0]
        idx = idx[idx != i]
        if not len(idx):
            return []
        s = self.space.sim_matrix([i, *idx[:2000].tolist()])[0, 1:]
        top = np.argsort(-s)[:k]
        return [(int(idx[j]), float(s[j])) for j in top]

    def explain(self, i: int) -> dict:
        f = self.space.feats[i]
        return {
            "taste": round(float(self.taste[i]), 1), "p": round(float(self.p[i]), 3),
            "knn": round(float(self.knn[i]), 3), "unsure": round(float(self.unsure[i]), 3),
            "label": self.src[i] or None,
            "like_these": self.nearest(i, self.pos & (self.w >= 0.5)),
            "unlike_these": self.nearest(i, self.neg),
            "styles": f.get("styles", [])[:3], "moods": f.get("moodtheme", [])[:3],
            "bpm": f.get("bpm"), "key": f"{f.get('key', '')} {f.get('scale', '')}".strip(),
            "sound": {k: f[k] for k in ("swing", "onset_rate", "beat_regularity", "brightness_hz",
                                        "dynamic_range_db", "low_end") if k in f},
        }

    def profile(self, k: int = 12) -> dict:
        """What the user tends to like / dislike, in words: a second, readable model
        on the tag probabilities alone (styles, moods, instruments, mood heads)."""
        if not self.ready:
            return {"likes": [], "dislikes": []}
        names, blocks = [], []
        from .extract import classes
        for t in TAGS:
            names += [f"{t[:-1] if t.endswith('s') else t}: {c}" for c in classes(t)]
            blocks.append(self.space.tags[t])
        names += list(SCALARS)
        blocks.append(self.space.scalars)
        T = np.concatenate(blocks, 1)
        T = (T - T.mean(0)) / (T.std(0) + 1e-6)
        X, yy, ww = self._training_on(T)
        coef = self._fit(X, yy, ww, C=0.05).coef_[0]
        order = np.argsort(coef)
        return {"likes": [(names[j], round(float(coef[j]), 2)) for j in order[::-1][:k]],
                "dislikes": [(names[j], round(float(coef[j]), 2)) for j in order[:k]]}

    def _training_on(self, M):
        Z, self.space.Z = self.space.Z, M
        try:
            return self._training()
        finally:
            self.space.Z = Z

    def discover(self, n: int, exclude: set[int] = frozenset(), seed: int | None = None) -> list[tuple[int, str]]:
        """Songs to ask about: no mark at any level and not played. About half where the
        model is least sure, a quarter it guesses you'll like (from artists you haven't
        marked), a quarter far from anything marked. One per artist, spread over the
        library's regions."""
        rng = np.random.default_rng(seed)
        sp = self.space
        marked_artists = {sp.artist[i] for i in np.where(self.labelled)[0]}
        cand = np.array([i for i in range(sp.n) if not self.labelled[i] and i not in exclude
                         and not self.plays.get(sp.refs[i]) and sp.artist[i] not in marked_artists
                         and 60 <= sp.duration[i] <= 15 * 60])
        if not len(cand):
            return []
        if self.labelled.any():
            lab = np.where(self.labelled)[0]
            near_any = (sp.Z[cand] @ sp.Z[lab].T).max(1)
        else:
            near_any = np.zeros(len(cand))
        want = {"unsure": n - 2 * (n // 4), "likely": n // 4, "far": n // 4}
        keys = {"unsure": self.unsure[cand] - np.abs(self.p[cand] - 0.5) * 0.2,
                "likely": self.taste[cand], "far": -near_any}
        picked, artists, keys_in, out = set(), set(), set(), []
        orders = {why: cand[np.argsort(-(keys[why] + rng.normal(0, 1e-3, len(cand))))] for why in want}
        # first pass keeps picks apart (not too close to one already chosen); the
        # second fills what's left when the library has fewer distinct regions
        for spread in (0.6, None):
            for why, k in want.items():
                got = sum(1 for _, w in out if w == why)
                for i in orders[why]:
                    if got >= k:
                        break
                    if i in picked or sp.artist[i] in artists or sp.key[i] in keys_in:
                        continue
                    if spread and out and float(sp.sim_matrix([int(i), *[j for j, _ in out]])[0, 1:].max()) > spread:
                        continue
                    picked.add(int(i))
                    artists.add(sp.artist[i])
                    keys_in.add(sp.key[i])
                    out.append((int(i), why))
                    got += 1
        rng.shuffle(out)
        return out

    def evaluate(self, folds: int = 5) -> dict:
        """Hold out whole artists (every labelled song of theirs, liked or not), train on
        the rest, score the held-out ones. AUC, 0.5 = chance, 1.0 = perfect:
          liked_vs_library   held-out liked songs ranked above unmarked songs?
          liked_vs_disliked  held-out liked songs ranked above held-out disliked ones?"""
        from sklearn.metrics import roc_auc_score
        sp = self.space
        artists = sorted({sp.artist[i] for i in np.where(self.labelled)[0]})
        if len({sp.artist[i] for i in np.where(self.pos)[0]}) < 3:
            return {"note": "needs liked songs from at least 3 artists"}
        rng = np.random.default_rng(0)
        rng.shuffle(artists)
        oof = np.full(sp.n, np.nan, np.float32)
        vs_lib = []
        unmarked = np.where(~self.labelled)[0]
        for k in range(min(folds, len(artists))):
            g = set(artists[k::folds])
            held = np.array([a in g for a in sp.artist])
            X, yy, ww = self._training(leave_out=held)
            if yy[:int((self.labelled & ~held).sum())].sum() < 3:
                continue
            p = self._fit(X, yy, ww).predict_proba(sp.Z)[:, 1]
            test = held & self.labelled
            oof[test] = p[test]
            test_pos = held & self.pos
            sample = rng.choice(unmarked, min(2000, len(unmarked)), replace=False) if len(unmarked) else unmarked
            if test_pos.any() and len(sample):
                vs_lib.append(roc_auc_score(np.r_[np.ones(test_pos.sum()), np.zeros(len(sample))],
                                            np.r_[p[test_pos], p[sample]]))
        ok = ~np.isnan(oof)
        P, N = ok & self.pos, ok & self.neg
        vs_bad = (roc_auc_score(np.r_[np.ones(P.sum()), np.zeros(N.sum())], np.r_[oof[P], oof[N]])
                  if P.any() and N.any() else None)
        return {"liked_vs_library_auc": round(float(np.mean(vs_lib)), 3) if vs_lib else None,
                "liked_vs_disliked_auc": round(float(vs_bad), 3) if vs_bad is not None else None,
                "folds": len(vs_lib), "artists_marked": len(artists),
                "liked_songs": int(self.pos.sum()), "disliked_songs": int(self.neg.sum())}


def _pct(x: np.ndarray) -> np.ndarray:
    return (np.argsort(np.argsort(x)) / max(len(x) - 1, 1)).astype(np.float32)
