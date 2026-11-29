"""How "sounds like" behaves on the real library: for a fixed sample of songs, what
their nearest neighbours share. Kept so a change to the blocks or the dial can be
checked against the last run (`taste bench`; each run is stored with its date).

Per neighbour list (10 nearest, the song itself left out):
  same artist / same album   how much it leans on who made it (audible, but coarse)
  genre                      shares a MusicBrainz genre (never an input: a check that
                             the space knows what kind of music it is)
  tempo gap                  octaves between tempos, half / double time counting as
                             the same (other artists only; random songs ≈ 0.24)
  loudness gap, rhythm gap  dB; 1 - cosine of the rhythm blocks (other artists only)
"""

import numpy as np

from .space import Space

K = 10


def _tempo_gap(a, b):
    if not a or not b:
        return np.nan
    r = abs(np.log2(a / b))
    return min(r, abs(r - 1))


def run(sp: Space, genres: dict[str, set],   # by album (collection key)
        sample: int = 1500, seed: int = 0,
        dials=(0.0, 0.5, 1.0), blocks: bool = True) -> dict:
    rng = np.random.default_rng(seed)
    Q = rng.choice(sp.n, min(sample, sp.n), replace=False)
    folder = [m["name"].split("/")[1] if m.get("name", "").count("/") >= 2 else sp.artist[i]
              for i, m in enumerate(sp.meta)]
    G = [genres.get(a, set()) for a in sp.album]
    rhythm = sp.V["rhythm"] if "rhythm" in sp.V else None

    def score(neigh):
        same_a = same_al = gs = 0.0
        ng = 0
        dt, dl, dg = [], [], []
        for q, top in zip(Q, neigh):
            same_a += np.mean([folder[i] == folder[q] for i in top])
            same_al += np.mean([sp.album[i] == sp.album[q] for i in top])
            if G[q]:
                tg = [bool(G[i] & G[q]) for i in top if G[i]]
                if tg:
                    ng += 1
                    gs += np.mean(tg)
            other = [i for i in top if folder[i] != folder[q]]
            dt += [_tempo_gap(sp.bpm[q], sp.bpm[i]) for i in other]
            dl += [abs(sp.loud[q] - sp.loud[i]) for i in other]
            if rhythm is not None:
                dg += [float(1 - rhythm[q] @ rhythm[i]) for i in other]
        return {"same_artist": round(same_a / len(Q), 3), "same_album": round(same_al / len(Q), 3),
                "genre": round(gs / max(ng, 1), 3), "tempo_gap": round(float(np.nanmedian(dt)), 3) if dt else None,
                "loudness_gap": round(float(np.median(dl)), 2) if dl else None,
                "rhythm_gap": round(float(np.median(dg)), 3) if dg else None}

    def nearest(sim_of):
        out = []
        for q in Q:
            s = sim_of(int(q))
            s[q] = -np.inf
            out.append(np.argpartition(-s, K)[:K])
        return out

    res: dict = {"songs": int(sp.n), "sample": int(len(Q)), "coverage": sp.coverage, "dial": {}, "blocks": {}}
    for d in dials:
        res["dial"][str(d)] = score(nearest(lambda q, d=d: sp.sim_to(q, d)))
    if blocks:
        for b, V in sp.V.items():
            res["blocks"][b] = score(nearest(lambda q, V=V: V @ V[q]))
    R = [rng.choice(sp.n, K, replace=False) for _ in Q]
    res["random"] = score(R)
    return res


def table(res: dict) -> str:
    cols = ("same_artist", "same_album", "genre", "tempo_gap", "loudness_gap", "rhythm_gap")
    lines = [f"{'':14s}" + "".join(f"{c:>14s}" for c in cols)]

    def row(name, r):
        cells = []
        for c in cols:
            v = r.get(c)
            cells.append(f"{'–':>14s}" if v is None else f"{v:>14.1%}" if c in cols[:3] else f"{v:>14.3f}")
        return f"{name:14s}" + "".join(cells)

    for d, r in res["dial"].items():
        lines.append(row(f"sound={d}", r))
    for b, r in res.get("blocks", {}).items():
        lines.append(row(b, r))
    lines.append(row("random", res["random"]))
    return "\n".join(lines)
