"""The taste service: keeps the index and model in memory, follows TubeGrab, answers
on http://127.0.0.1:8766 (JSON). `taste serve` runs it; systemd keeps it running.

Following TubeGrab:
  - its event stream says when the library changed or a download job finished;
    a cheap check (song count, newest file) decides whether to sync, and a sync
    embeds new songs and forgets deleted ones
  - a full sync every 30 minutes anyway (moves, renames, anything the events missed)
  - every question first refreshes marks and plays (under a second) and retrains the
    taste model when they changed
"""

import json
import threading
import time
import traceback
import urllib.parse
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import numpy as np

from . import tubegrab
from .config import CLAP_MODEL, CLAP_REVISION, HOST, MERT_MODEL, MERT_REVISION, PORT
from . import bench, sonic
from .embed import HI, LO
from .embed import Embedder
from .indexer import sync
from .model import Taste
from .playlist import Request, order, select
from .space import Space
from .store import Store, now

FULL_SYNC_EVERY = 30 * 60
SETTLE = 20          # seconds after a change before syncing (an album lands file by file)


def made_by() -> dict[str, str]:
    """What each stored block is made with; a change redoes that block."""
    mert = f"{MERT_MODEL}@{MERT_REVISION}"
    return {"clap": f"{CLAP_MODEL}@{CLAP_REVISION}",
            "mert_lo": f"{mert} layers {LO.start}-{LO.stop - 1} mean",
            "mert_hi": f"{mert} layers {HI.start}-{HI.stop - 1} mean",
            "mert_tex": f"{mert} layers {LO.start}-{LO.stop - 1} spread over time",
            **{b: sonic.VERSION for b in ("rhythm", "timbre", "arc")}}


def log(msg: str) -> None:
    print(f"{time.strftime('%H:%M:%S')} {msg}", flush=True)


class Engine:
    def __init__(self, store: Store | None = None, embedder: Embedder | None = None):
        self.store = store or Store()
        self.embedder = embedder or Embedder()
        self.lock = threading.RLock()          # guards space / taste swaps
        self.sync_lock = threading.Lock()
        self.space: Space | None = None
        self.taste: Taste | None = None
        self.marks: dict = {"fav": {}, "dislike": {}}
        self.plays: dict[str, int] = {}
        self.syncing = False
        self.last_sync = 0.0
        self.last_seen: tuple | None = None
        self.dirty_at: float | None = None
        self.stopping = False
        self.check_models()
        self.rebuild()

    def check_models(self) -> None:
        """A block made differently than its stored vectors (another CLAP or MERT or
        revision, other MERT layers, changed measurements): drop those vectors, so
        the indexer redoes just them."""
        for space, model in made_by().items():
            was = self.store.get(f"model:{space}")
            if was != model:
                if was is not None or self.store.q("SELECT 1 FROM vectors WHERE space=? LIMIT 1", (space,)):
                    log(f"models: {space} is now {model} (was {was}); its vectors will be redone")
                    self.store.drop_space(space)
                self.store.put(f"model:{space}", model)
        if self.store.get("model:mert") is not None:     # all layers averaged: replaced by mert_lo / mert_hi
            self.store.drop_space("mert")
            self.store.q("DELETE FROM meta WHERE k='model:mert'")

    # ------------------------------------------------------------ state
    def rebuild(self) -> None:
        sp = Space(self.store)
        with self.lock:
            self.space = sp
            self.taste = Taste(sp, self.marks, self.plays) if sp.n else None
        log(f"space: {sp.n} songs")

    def refresh(self) -> dict:
        """Marks and plays from TubeGrab; retrain when they changed. Returns what changed."""
        marks, plays = tubegrab.marks(), tubegrab.plays()
        changed = self.store.snapshot(marks, plays)
        before = self.marks
        with self.lock:
            self.marks, self.plays = marks, plays
            stale = self.taste is None or self.taste.marks != marks or self.taste.plays != plays
            if stale and self.space and self.space.n:
                self.taste = Taste(self.space, marks, plays)
        return diff_marks(before, marks) if changed else {}

    def need(self) -> tuple[Space, Taste]:
        with self.lock:
            if not self.space or not self.space.n or self.taste is None:
                raise Problem("nothing indexed yet")
            return self.space, self.taste

    def bad_mask(self, sp: Space) -> np.ndarray:
        d = self.marks.get("dislike", {})
        songs, albums, artists = set(d.get("songs", [])), set(d.get("albums", [])), set(d.get("artists", []))
        return np.array([r in songs or sp.album[i] in albums or sp.artist[i] in artists
                         for i, r in enumerate(sp.refs)], bool)

    # ------------------------------------------------------------ following TubeGrab
    def sync(self, force_full: bool = False) -> dict | None:
        if not self.sync_lock.acquire(blocking=False):
            return None
        self.syncing = True
        try:
            if not force_full and self.last_seen is not None and time.time() - self.last_sync < FULL_SYNC_EVERY:
                seen = tubegrab.newest()
                if seen == self.last_seen:
                    return {"indexed": 0, "skipped": "nothing new"}
            files = tubegrab.songs()
            fav = self.marks.get("fav", {})
            hot = set(fav.get("songs", [])) | set(self.marks.get("dislike", {}).get("songs", []))
            hot_albums = set(fav.get("albums", [])) | set(self.marks.get("dislike", {}).get("albums", []))
            hot_artists = set(fav.get("artists", [])) | set(self.marks.get("dislike", {}).get("artists", []))
            rebuilt = [time.time()]

            def midway(done):       # a long first run: make what's done usable every 10 min
                if time.time() - rebuilt[0] > 600:
                    rebuilt[0] = time.time()
                    self.rebuild()

            r = sync(self.store, self.embedder, files=files, log=log, stop=lambda: self.stopping, on_batch=midway,
                     first=lambda f: f["ref"] in hot or f.get("collection") in hot_albums or f.get("artist") in hot_artists)
            self.last_seen = (len(files), max((f.get("mtime") or 0 for f in files), default=0.0))
            self.last_sync = time.time()
            if r.get("indexed") or r.get("forgot") or self.space is None or not self.space.n:
                self.rebuild()
                self.refresh()
            return r
        except tubegrab.TubeGrabError as e:
            log(f"sync: {e}")
            return {"error": str(e)}
        finally:
            self.syncing = False
            self.sync_lock.release()

    def follow(self) -> None:
        """TubeGrab's events → mark the library dirty."""
        last_v, running = None, set()
        for kind, data in tubegrab.events(stop=lambda: self.stopping):
            if kind == "lib":
                v = data.get("v") if isinstance(data, dict) else None
                if last_v is not None and v != last_v:
                    self.dirty_at = self.dirty_at or time.time()
                last_v = v
            elif kind == "jobs" and isinstance(data, list):
                now_running = {j["id"] for j in data if j.get("status") in ("queued", "downloading")}
                if running - now_running:          # a job finished (or failed): an album may have landed
                    self.dirty_at = time.time()
                running = now_running

    def scheduler(self) -> None:
        while not self.stopping:
            time.sleep(5)
            try:
                due_full = time.time() - self.last_sync > FULL_SYNC_EVERY
                settled = self.dirty_at and time.time() - self.dirty_at > SETTLE
                if due_full or settled:
                    self.dirty_at = None
                    r = self.sync(force_full=due_full)
                    if r and r.get("indexed"):
                        log(f"sync: {r}")
                self.embedder.release_idle()
            except Exception:
                log("scheduler: " + traceback.format_exc())

    # ------------------------------------------------------------ songs in and out
    def find(self, sp: Space, key: str) -> int:
        """A song by ref, YouTube id (as tg.py shows it) or library path."""
        if key in sp.idx:
            return sp.idx[key]
        hits = [i for i, r in enumerate(sp.refs) if r.split(":")[0] == key or sp.meta[i]["name"] == key]
        if not hits:
            raise Problem(f"not in the index: {key}")
        if len(hits) > 1:
            audio = [i for i in hits if sp.refs[i].endswith(":audio")]
            if len(audio) == 1:
                return audio[0]
            raise Problem(f"more than one song has the id {key}: give the library path")
        return hits[0]

    def row(self, sp: Space, t: Taste, i: int, **extra) -> dict:
        m, f = sp.meta[i], sp.feats[i]
        ref = sp.refs[i]
        return {"id": m["name"] if ref.startswith("path:") else ref.split(":")[0], "ref": ref, "name": m["name"],
                "artist": m.get("artist"), "album": m.get("album"), "title": m.get("title"), "year": m.get("year"),
                "duration": m.get("duration"), "taste": round(float(t.taste[i]), 1),
                "unsure": round(float(t.unsure[i]), 3), "label": t.src[i] or None,
                "bpm": f.get("bpm"), "key": f"{f.get('key', '')} {f.get('scale', '')}".strip(),
                "style": (f.get("styles") or [[None]])[0][0], **extra}

    # ------------------------------------------------------------ answers
    def status(self) -> dict:
        known = self.store.known()
        done = sum(1 for k in known.values() if k.get("indexed_at"))
        failed = [k["name"] for k in known.values() if k.get("error") and not k.get("indexed_at")]
        sp, t = self.space, self.taste
        return {"songs_known": len(known), "indexed": done, "failed": len(failed), "failed_examples": failed[:5],
                "in_space": sp.n if sp else 0, "syncing": self.syncing,
                "last_sync": time.strftime("%Y-%m-%d %H:%M:%S", time.localtime(self.last_sync)) if self.last_sync else None,
                "model_ready": bool(t and t.ready),
                "liked_songs": int(t.pos.sum()) if t else 0, "disliked_songs": int(t.neg.sum()) if t else 0,
                "blocks": {k: round(v, 3) for k, v in (sp.coverage if sp else {}).items()},
                "recommendations_made": len(self.store.recs())}

    def similar(self, song: str, n: int = 20, other_artists: bool = False, sound: float | None = None) -> dict:
        sp, t = self.need()
        i = self.find(sp, song)
        s = sp.sim_to(i, sound)
        s[i] = -np.inf
        if other_artists:
            s[[j for j in range(sp.n) if sp.artist[j] == sp.artist[i]]] = -np.inf
        top = sp.distinct(np.argsort(-s), n, skip=[i])
        return {"song": self.row(sp, t, i), "similar": [self.row(sp, t, j, sim=round(float(s[j]), 3)) for j in top]}

    def search(self, q: str, n: int = 20, taste: float = 0.0) -> dict:
        sp, t = self.need()
        v = self.embedder.text([q])[0]
        s = sp.text_sim(v)
        rank = s if not taste else (1 - taste) * (s - s.mean()) / (s.std() + 1e-9) + taste * (t.taste - 50) / 29
        top = sp.distinct(np.argsort(-rank), n)
        return {"query": q, "songs": [self.row(sp, t, j, match=round(float(s[j]), 3)) for j in top]}

    def bench(self, sample: int = 1500) -> dict:
        """What nearest neighbours share at each dial setting and per block (bench.py);
        each run is kept, the last few come back with it."""
        sp, _ = self.need()
        res = bench.run(sp, tubegrab.album_genres(), sample=sample)
        res["at"] = now()
        runs = (self.store.get("bench") or [])[-9:] + [res]
        self.store.put("bench", runs)
        return {**res, "table": bench.table(res),
                "earlier": [{"at": r["at"], "sound=0.5": r["dial"].get("0.5")} for r in runs[:-1]]}

    def ranked(self, n: int = 30, which: str = "top", unmarked: bool = True) -> dict:
        sp, t = self.need()
        key = {"top": -t.taste, "bottom": t.taste, "unsure": -t.unsure}[which]
        ii = sp.distinct((j for j in np.argsort(key) if not (unmarked and t.labelled[j])), n)
        return {"which": which, "songs": [self.row(sp, t, j) for j in ii]}

    def explain(self, song: str) -> dict:
        sp, t = self.need()
        i = self.find(sp, song)
        e = t.explain(i)
        for k in ("like_these", "unlike_these"):
            e[k] = [{**self.row(sp, t, j), "sim": round(s, 3)} for j, s in e[k]]
        return {"song": self.row(sp, t, i), **e}

    def discover(self, n: int = 20, create: bool = False, title: str | None = None, seed: int | None = None) -> dict:
        sp, t = self.need()
        bad = self.bad_mask(sp)
        recent = {sp.idx[r] for _, _, _, r, *_ in self.store.recs() if r in sp.idx}
        picks = [(i, why) for i, why in t.discover(n * 2, exclude=recent | set(np.where(bad)[0].tolist()), seed=seed)][:n]
        picks = order(sp, picks)
        return self._out(sp, t, picks, "discover", create, title or f"Discover · {time.strftime('%b %-d')}",
                         "Songs to heart or dislike, so the taste model learns.")

    def build(self, body: dict) -> dict:
        sp, t = self.need()
        req = Request(
            seeds=[self.find(sp, s) for s in body.get("seeds") or []],
            text=self.embedder.text([body["text"]])[0] if body.get("text") else None,
            n=int(body.get("n") or 25), minutes=body.get("minutes"),
            taste=float(body.get("taste", 0.5)), discover=float(body.get("discover", 0.15)),
            variety=float(body.get("variety", 0.3)), per_artist=int(body.get("per_artist", 2)),
            per_album=int(body.get("per_album", 2)), arc=body.get("arc") or "flow",
            bpm=tuple(body["bpm"]) if body.get("bpm") else None, include_seeds=bool(body.get("include_seeds", True)),
            sound=float(body["sound"]) if body.get("sound") is not None else None)
        if body.get("fresh"):
            req.exclude = {sp.idx[r] for _, _, _, r, *_ in self.store.recs() if r in sp.idx}
        picks = select(sp, t, req, self.bad_mask(sp))
        start = 0 if req.seeds and req.include_seeds else None
        picks = order(sp, picks, req.arc, start=start)
        return self._out(sp, t, picks, "build", bool(body.get("create")), body.get("title") or "Mix",
                         body.get("description") or "", replace=body.get("playlist"))

    def _out(self, sp, t, picks, kind, create, title, description, replace=None) -> dict:
        rows = [self.row(sp, t, i, why=why) for i, why in picks]
        out = {"songs": rows, "minutes": round(sum(r["duration"] or 0 for r in rows) / 60)}
        if create or replace:
            names = [r["name"] for r in rows]
            p = tubegrab.replace_playlist(replace, names) if replace else tubegrab.create_playlist(title, names, description)
            out["playlist"] = {"id": p["id"], "title": p["title"], "count": p["count"]}
            self.store.record_recs(kind, p["id"], [(r["ref"], r["taste"], r["why"]) for r in rows])
        return out

    def feedback(self) -> dict:
        """For each playlist this made: how many of its songs got hearted, disliked, played since."""
        snaps = self.store.q("SELECT at, plays FROM snapshots ORDER BY id")
        by_pl: dict[str, dict] = {}
        for at, kind, pl, ref, pos, score, why in self.store.recs():
            g = by_pl.setdefault(pl or "-", {"playlist": pl, "kind": kind, "at": at, "refs": []})
            g["refs"].append((ref, why))
        fav, bad = self.marks.get("fav", {}), self.marks.get("dislike", {})
        sp = self.space
        out = []
        for g in by_pl.values():
            before = next((json.loads(p) for a, p in reversed(snaps) if a <= g["at"]), {})
            res = {"hearted": 0, "disliked": 0, "played": 0, "songs": len(g["refs"])}
            by_why: dict[str, dict] = {}
            for ref, why in g["refs"]:
                i = sp.idx.get(ref) if sp else None
                artist = sp.artist[i] if i is not None else None
                album = sp.album[i] if i is not None else None
                h = ref in fav.get("songs", []) or album in fav.get("albums", []) or artist in fav.get("artists", [])
                d = ref in bad.get("songs", []) or album in bad.get("albums", []) or artist in bad.get("artists", [])
                played = self.plays.get(ref, 0) > before.get(ref, 0)
                w = by_why.setdefault(why, {"songs": 0, "hearted": 0, "disliked": 0, "played": 0})
                for key, val in (("hearted", h), ("disliked", d), ("played", played)):
                    res[key] += val
                    w[key] += val
                w["songs"] += 1
            out.append({k: g[k] for k in ("playlist", "kind", "at")} | res | {"by_reason": by_why})
        return {"playlists": out}

    def changes(self) -> dict:
        snaps = self.store.snapshots(2)
        if len(snaps) < 2:
            return {"since": None, "changes": {}}
        (at_new, m_new, p_new), (at_old, m_old, p_old) = snaps
        ch = diff_marks(m_old, m_new)
        ch["played"] = {r: p_new[r] - p_old.get(r, 0) for r in p_new if p_new[r] > p_old.get(r, 0)}
        return {"since": at_old, "until": at_new, "changes": ch}


def diff_marks(old: dict, new: dict) -> dict:
    out = {}
    for mark in ("fav", "dislike"):
        for kind in ("artists", "albums", "songs"):
            a, b = set(old.get(mark, {}).get(kind, [])), set(new.get(mark, {}).get(kind, []))
            if b - a:
                out[f"+{mark} {kind}"] = sorted(b - a)
            if a - b:
                out[f"-{mark} {kind}"] = sorted(a - b)
    return out


class Problem(Exception):
    pass


# ------------------------------------------------------------------ HTTP

def make_handler(engine: Engine):
    class H(BaseHTTPRequestHandler):
        def log_message(self, *a):
            pass

        def _send(self, code, obj):
            body = json.dumps(obj, default=lambda o: o.item() if hasattr(o, "item") else str(o)).encode()
            self.send_response(code)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def _run(self, fn):
            try:
                self._send(200, fn())
            except Problem as e:
                self._send(400, {"error": str(e)})
            except tubegrab.TubeGrabError as e:
                self._send(502, {"error": str(e)})
            except Exception as e:
                log("request: " + traceback.format_exc())
                self._send(500, {"error": f"{type(e).__name__}: {e}"})

        def do_GET(self):
            u = urllib.parse.urlparse(self.path)
            q = {k: v[-1] for k, v in urllib.parse.parse_qs(u.query).items()}
            n = int(q.get("n", 20))
            routes = {
                "/status": lambda: engine.status(),
                "/similar": lambda: (engine.refresh(), engine.similar(q["song"], n, q.get("other_artists") == "1",
                                                                       float(q["sound"]) if q.get("sound") else None))[1],
                "/bench": lambda: engine.bench(int(q.get("sample", 1500))),
                "/search": lambda: (engine.refresh(), engine.search(q["q"], n, float(q.get("taste", 0))))[1],
                "/taste": lambda: (engine.refresh(), engine.ranked(n, q.get("which", "top"), q.get("all") != "1"))[1],
                "/explain": lambda: (engine.refresh(), engine.explain(q["song"]))[1],
                "/profile": lambda: (engine.refresh(), engine.need()[1].profile())[1],
                "/eval": lambda: (engine.refresh(), engine.need()[1].evaluate())[1],
                "/feedback": lambda: (engine.refresh(), engine.feedback())[1],
                "/changes": lambda: {"new": engine.refresh(), **engine.changes()},
            }
            if u.path not in routes:
                return self._send(404, {"error": "no such endpoint"})
            self._run(routes[u.path])

        def do_POST(self):
            u = urllib.parse.urlparse(self.path)
            body = json.loads(self.rfile.read(int(self.headers.get("Content-Length") or 0)) or b"{}")
            routes = {
                "/sync": lambda: (threading.Thread(target=engine.sync, kwargs={"force_full": True}, daemon=True).start(),
                                  {"started": True})[1],
                "/discover": lambda: (engine.refresh(), engine.discover(int(body.get("n", 20)), bool(body.get("create")),
                                                                         body.get("title"), body.get("seed")))[1],
                "/build": lambda: (engine.refresh(), engine.build(body))[1],
            }
            if u.path not in routes:
                return self._send(404, {"error": "no such endpoint"})
            self._run(routes[u.path])
    return H


def serve() -> None:
    engine = Engine()
    try:
        engine.refresh()
    except tubegrab.TubeGrabError as e:
        log(f"start: {e}")
    threading.Thread(target=engine.follow, daemon=True, name="follow").start()
    threading.Thread(target=engine.scheduler, daemon=True, name="scheduler").start()
    srv = ThreadingHTTPServer((HOST, PORT), make_handler(engine))
    log(f"taste service on http://{HOST}:{PORT} · {now()}")
    try:
        srv.serve_forever()
    finally:
        engine.stopping = True
