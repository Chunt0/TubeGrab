"""Build a playlist: pick songs (relevance to seeds / a description, blended with
taste, kept varied), then put them in an order that flows."""

from dataclasses import dataclass, field

import numpy as np

from .model import Taste
from .space import Space, zscore

PITCH = {"C": 0, "C#": 1, "Db": 1, "D": 2, "D#": 3, "Eb": 3, "E": 4, "F": 5, "F#": 6, "Gb": 6,
         "G": 7, "G#": 8, "Ab": 8, "A": 9, "A#": 10, "Bb": 10, "B": 11}


def camelot(key: str, scale: str) -> tuple[int, str] | None:
    """The Camelot wheel position: neighbours on it mix well."""
    pc = PITCH.get(key)
    if pc is None:
        return None
    if scale == "minor":
        pc = (pc + 3) % 12          # its relative major
    return (pc * 7 + 7) % 12 + 1, "A" if scale == "minor" else "B"     # C major = 8B


def key_cost(a, b) -> float:
    """0 same key, 0.5 a neighbour (±1 on the wheel or relative major/minor), 1 otherwise."""
    if a is None or b is None:
        return 0.5
    (na, la), (nb, lb) = a, b
    step = min((na - nb) % 12, (nb - na) % 12)
    if step == 0 and la == lb:
        return 0.0
    if (step == 1 and la == lb) or (step == 0 and la != lb):
        return 0.5
    return 1.0


def tempo_cost(a: float, b: float) -> float:
    """0 same tempo (half / double time counts as the same), 1 at 12 % apart or more."""
    if not a or not b:
        return 0.5
    r = abs(np.log2(a / b))
    r = min(r, abs(r - 1), abs(r + 1))
    return float(min(1.0, r / np.log2(1.12)))


@dataclass
class Request:
    seeds: list[int] = field(default_factory=list)   # song indexes in the space
    text: np.ndarray | None = None                   # a CLAP text vector
    n: int = 25
    minutes: float | None = None
    taste: float = 0.5           # 0: only relevance, 1: only taste
    discover: float = 0.15       # share of songs where the model is unsure (it learns from those)
    variety: float = 0.3         # how hard to push songs apart
    per_artist: int = 2
    per_album: int = 2
    bpm: tuple[float, float] | None = None
    arc: str = "flow"            # flow | rise | fall | peak
    include_seeds: bool = True
    exclude: set[int] = field(default_factory=set)
    sound: float | None = None   # the sound/style dial for "like the seeds" (None: the default)


def candidates(sp: Space, t: Taste, req: Request, bad: np.ndarray) -> tuple[np.ndarray, np.ndarray]:
    """(score per song, relevance per song); excluded songs get -inf."""
    rel = np.zeros(sp.n, np.float32)
    if req.seeds:
        s = np.max([sp.sim_to(i, req.sound) for i in req.seeds], 0) * 0.5 + sp.sim_to(req.seeds, req.sound) * 0.5
        rel += zscore(s)
    if req.text is not None:
        rel += zscore(sp.text_sim(req.text))
    have_rel = bool(req.seeds) or req.text is not None
    tz = zscore(t.taste) if t.ready else np.zeros(sp.n, np.float32)
    w = req.taste if have_rel else 1.0
    score = (1 - w) * rel + w * tz
    ok = ~bad & (sp.duration >= 60) & (sp.duration <= 15 * 60)
    if req.bpm:
        lo, hi = req.bpm
        b = sp.bpm
        ok &= ((b >= lo) & (b <= hi)) | ((b / 2 >= lo) & (b / 2 <= hi)) | ((b * 2 >= lo) & (b * 2 <= hi))
    ok[list(req.exclude)] = False
    ok[req.seeds] = False
    return np.where(ok, score, -np.inf), rel


def select(sp: Space, t: Taste, req: Request, bad: np.ndarray) -> list[tuple[int, str]]:
    """Greedy picks: best score, minus closeness to what's already in (variety), with
    caps per artist and album; every few songs a discovery pick instead."""
    score, rel = candidates(sp, t, req, bad)
    out: list[tuple[int, str]] = [(i, "seed") for i in req.seeds] if req.include_seeds else []
    target = req.n
    if req.minutes:
        target = 10_000
    per_a: dict[str, int] = {}
    per_al: dict[str, int] = {}
    for i, _ in out:
        per_a[sp.artist[i]] = per_a.get(sp.artist[i], 0) + 1
        per_al[sp.album[i]] = per_al.get(sp.album[i], 0) + 1
    every = int(round(1 / req.discover)) if req.discover > 0 and t.ready else 0
    # discovery picks: where the model is least sure, among songs that fit the request
    # (the top 15 % by relevance: the relevant half let a soul song into a heavy rock mix)
    relevant = rel >= np.quantile(rel, 0.85) if (req.seeds or req.text is not None) else np.ones(sp.n, bool)
    unsure = np.where(relevant & np.isfinite(score) & ~t.labelled, t.unsure, -np.inf)
    same: dict[str, list[int]] = {}
    for j, k in enumerate(sp.key):
        same.setdefault(k, []).append(j)
    for i, _ in out:
        for j in same[sp.key[i]]:
            score[j] = -np.inf
    near = np.zeros(sp.n, np.float32)          # each song's closeness to what's in already
    for i, _ in out:
        near = np.maximum(near, sp.sim_to(i))
    pool = np.argsort(-score)[:3000]
    pool = pool[np.isfinite(score[pool])]

    def fits(i):
        return per_a.get(sp.artist[i], 0) < req.per_artist and per_al.get(sp.album[i], 0) < req.per_album

    def take(i, why):
        nonlocal near
        out.append((int(i), why))
        for j in same[sp.key[i]]:          # the same song on another album: not again
            score[j] = unsure[j] = -np.inf
        per_a[sp.artist[i]] = per_a.get(sp.artist[i], 0) + 1
        per_al[sp.album[i]] = per_al.get(sp.album[i], 0) + 1
        near = np.maximum(near, sp.sim_to(int(i)))
        score[i] = unsure[i] = -np.inf

    while len(out) < target:
        if req.minutes and sum(sp.duration[i] for i, _ in out) >= req.minutes * 60:
            break
        if every and len(out) % every == every - 1:
            for i in np.argsort(-unsure)[:200]:
                if np.isfinite(unsure[i]) and fits(i):
                    take(i, "discover")
                    break
            else:
                every = 0
            continue
        live = pool[np.isfinite(score[pool])][:600]
        live = live[[fits(i) for i in live]] if len(live) else live
        if not len(live):
            break
        best = live[int(np.argmax(score[live] - req.variety * 3 * np.clip(near[live], 0, None)))]
        take(best, "pick")
    return out


def order(sp: Space, items: list[tuple[int, str]], arc: str = "flow", start: int | None = None) -> list[tuple[int, str]]:
    """Nearest-neighbour path on a transition cost (sound, tempo, key, same artist
    back to back), improved with 2-opt. Arcs add a target energy along the way."""
    n = len(items)
    if n < 3:
        return items
    ii = [i for i, _ in items]
    S = sp.sim_matrix(ii)
    keys = [camelot(sp.feats[i].get("key", ""), sp.feats[i].get("scale", "")) for i in ii]
    C = np.zeros((n, n), np.float32)
    for a in range(n):
        for b in range(n):
            if a != b:
                C[a, b] = ((1 - S[a, b]) + 0.35 * tempo_cost(sp.bpm[ii[a]], sp.bpm[ii[b]])
                           + 0.25 * key_cost(keys[a], keys[b]) + (1.0 if sp.artist[ii[a]] == sp.artist[ii[b]] else 0))
    energy = sp.energy()[ii]
    pos = np.linspace(0, 1, n)
    target = {"rise": pos, "fall": 1 - pos, "peak": 1 - np.abs(2 * pos - 1)}.get(arc)
    lift = 1.5

    def cost(path):
        c = sum(C[path[k], path[k + 1]] for k in range(n - 1))
        if target is not None:
            c += lift * float(np.abs(energy[path] - target).sum())
        return c

    first = start if start is not None else (int(np.argmin(np.abs(energy - target[0]))) if target is not None else 0)
    path, left = [first], set(range(n)) - {first}
    while left:
        k = len(path)
        cur = path[-1]
        nxt = min(left, key=lambda j: C[cur, j] + (lift * abs(energy[j] - target[k]) if target is not None else 0))
        path.append(nxt)
        left.remove(nxt)
    best = cost(path)
    improved = True
    while improved:
        improved = False
        for a in range(1, n - 1):
            for b in range(a + 1, n):
                cand = path[:a] + path[a:b + 1][::-1] + path[b + 1:]
                c = cost(cand)
                if c < best - 1e-6:
                    path, best, improved = cand, c, True
    return [items[k] for k in path]
