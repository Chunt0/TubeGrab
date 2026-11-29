"""Bring the index in step with TubeGrab: new songs embedded, gone songs forgotten,
moved / renamed songs keep their vectors (they are keyed by TubeGrab's ref)."""

import multiprocessing as mp
import time
from concurrent.futures import FIRST_COMPLETED, ProcessPoolExecutor, wait
from concurrent.futures.process import BrokenProcessPool
from typing import Callable

from . import tubegrab
from .config import WORKERS
from .embed import Embedder
from .store import Store

GPU = {"clap", "mert"}
ESSENTIA = {"effnet", "styles", "moodtheme", "instrument"}
NEEDED = GPU | ESSENTIA
MAX_TRIES = 3


def _safe(task):
    from .extract import analyze
    try:
        return analyze(task)
    except Exception as e:   # one bad file must not stop the run
        return {"ref": task[0], "error": f"{type(e).__name__}: {e}"}


def plan(files: list[dict], known: dict[str, dict], have: dict[str, set]) -> tuple[list[dict], list[str]]:
    """(songs to (re)index, refs to forget)."""
    todo = []
    for f in files:
        k = known.get(f["ref"])
        if k and k.get("error") and (k.get("tries") or 0) >= MAX_TRIES:
            continue
        changed = k and k.get("duration") and f.get("duration") and abs(k["duration"] - f["duration"]) > 2
        missing = NEEDED if changed else NEEDED - have.get(f["ref"], set())
        if missing:
            todo.append({**f, "_essentia": bool(missing & ESSENTIA)})
    current = {f["ref"] for f in files}
    gone = [r for r in known if r not in current]
    return todo, gone


def sync(store: Store, embedder: Embedder, files: list[dict] | None = None, partial: bool = False,
         first: Callable[[dict], bool] = lambda f: False, log=print, stop=lambda: False,
         limit: int | None = None, on_batch: Callable[[int], None] = lambda done: None) -> dict:
    """`files`: TubeGrab's songs (fetched when not given). `partial`: `files` is only
    some of the library, so nothing is forgotten. `first`: songs to do before the rest
    (the user's marked ones). `limit`: at most this many songs this run."""
    files = tubegrab.songs() if files is None else files
    known = store.known()
    todo, gone = plan(files, known, store.spaces_of())
    if partial:
        gone = []
    if gone and len(gone) > max(50, len(known) // 2):
        log(f"index: {len(gone)} of {len(known)} songs look gone; not forgetting them (is TubeGrab all right?)")
        gone = []
    if gone:
        store.forget(gone)
        log(f"index: forgot {len(gone)} songs no longer in the library")
    for f in files:
        store.upsert_song(f)
    todo.sort(key=lambda f: not first(f))
    if limit is not None:
        todo = todo[:limit]
    if not todo:
        return {"indexed": 0, "failed": 0, "forgot": len(gone), "songs": len(files)}

    log(f"index: {len(todo)} songs to do, {WORKERS} workers")
    t0, done, failed, batch = time.time(), 0, 0, []
    said = t0
    tasks = [(f["ref"], f["name"], tubegrab.media_url(f["name"]), f.get("_essentia", True)) for f in todo]

    def flush():
        nonlocal done
        if not batch:
            return
        embs = embedder.songs([r["windows"] for r in batch])
        for r, e in zip(batch, embs):
            store.save_result(r["ref"], {**r["vectors"], **e}, r["features"])
        done += len(batch)
        batch.clear()
        on_batch(done)

    ctx = mp.get_context("spawn")
    workers = min(WORKERS, len(tasks))
    pending: set = set()
    queue = iter(tasks)
    broken = False
    with ProcessPoolExecutor(workers, mp_context=ctx) as ex:
        def top_up():
            for t in queue:
                pending.add(ex.submit(_safe, t))
                if len(pending) >= workers * 3:   # a few songs ahead of the GPU, no more
                    break
        top_up()
        while pending and not stop():
            finished, _ = wait(pending, return_when=FIRST_COMPLETED)
            for fut in finished:
                pending.discard(fut)
                try:
                    r = fut.result()
                except BrokenProcessPool as e:     # a worker died (out of memory, a crash)
                    log(f"index: a worker died ({e}); stopping this run, the rest waits for the next")
                    broken = True
                    break
                if "error" in r:
                    failed += 1
                    store.save_error(r["ref"], r["error"])
                    log(f"index: failed {r['ref']}: {r['error']}")
                    continue
                batch.append(r)
            if broken:
                break
            if sum(len(x["windows"]) for x in batch) >= 96:
                flush()
                if time.time() - said > 60:
                    said = time.time()
                    rate = done / (said - t0)
                    left = len(tasks) - done - failed
                    log(f"index: {done}/{len(tasks)} · {rate * 60:.0f} songs/min · ~{left / max(rate, 1e-6) / 60:.0f} min left")
            top_up()
        if stop() or broken:
            for fut in pending:
                fut.cancel()
        flush()
    took = time.time() - t0
    log(f"index: {done} songs in {took / 60:.1f} min, {failed} failed")
    return {"indexed": done, "failed": failed, "forgot": len(gone), "songs": len(files), "minutes": round(took / 60, 1)}
