"""Downloads: the queue, a worker process per job (tubegrab.worker runs
yt-dlp), and download status for the UI."""

import json
import os
import subprocess
import sys
import threading
import time
from pathlib import Path

from .config import BASE_DIR, _jobs, _lock, _now
from .events import _jobs_dirty, _lib_bump, _publish_raw
from .meta import _last_json, _meta_changed, _rel
from .images import warm_thumbs
from .genres import backfill_genres
from .index import _indexer


def _update(job_id: str, **fields) -> None:
    with _lock:
        _jobs[job_id].update(fields)
    _jobs_dirty.set()
    if "status" in fields:
        _meta_changed()   # a finished job: look for what it filed


def _add_file(job_id: str, path: str) -> None:
    _meta_changed()
    _jobs_dirty.set()
    with _lock:
        files = _jobs[job_id]["files"]
        if path not in files:
            files.append(path)


# Downloads run two at a time (TUBEGRAB_PARALLEL); the rest wait as "queued".
# More in parallel isn't faster on a small NAS: they share one CPU and one link.
_job_slots = threading.Semaphore(max(1, int(os.environ.get("TUBEGRAB_PARALLEL") or 2)))


def _run_job(job_id: str, url: str, fmt: str, playlist: bool) -> None:
    while not _job_slots.acquire(timeout=1):
        if _jobs[job_id].get("cancel"):
            _update(job_id, status="cancelled", finished_at=_now())
            return
    try:
        _run_job_slot(job_id, url, fmt, playlist)
    finally:
        _job_slots.release()
        _tidy_when_idle()


WORKER = [sys.executable, "-m", "tubegrab.worker"]
_procs: dict[str, subprocess.Popen] = {}   # job id → its running worker
_FINAL = ("complete", "error", "cancelled")


def _run_job_slot(job_id: str, url: str, fmt: str, playlist: bool) -> None:
    """Run the job in a worker process (tubegrab.worker) and follow its reports."""
    if _jobs[job_id].get("cancel"):
        _update(job_id, status="cancelled", finished_at=_now())
        return
    req = {"job": job_id, "url": url, "format": fmt, "playlist": playlist, "indexed": _indexer.ready.is_set()}
    try:
        proc = subprocess.Popen(WORKER, stdin=subprocess.PIPE, stdout=subprocess.PIPE, cwd=BASE_DIR,
                                text=True, encoding="utf-8")
    except OSError as exc:
        _update(job_id, status="error", error=f"The download couldn't start: {exc}", finished_at=_now())
        return
    with _lock:
        _procs[job_id] = proc
        cancelled = _jobs[job_id].get("cancel")
    try:
        if cancelled:   # (cancelled while the worker started)
            proc.terminate()
        try:
            proc.stdin.write(json.dumps(req))
            proc.stdin.close()
        except OSError:
            pass        # it already stopped: its exit code says why
        for line in proc.stdout:
            try:
                msg = json.loads(line)
            except ValueError:
                print(f"[tubegrab] worker {job_id}: {line.rstrip()}")
                continue
            _from_worker(job_id, msg)
        code = proc.wait()
    finally:
        with _lock:
            _procs.pop(job_id, None)
    with _lock:
        status, cancelled = _jobs[job_id].get("status"), _jobs[job_id].get("cancel")
    if status not in _FINAL:
        if cancelled:
            _update(job_id, status="cancelled", finished_at=_now())
        else:
            _update(job_id, status="error", error=f"The download stopped unexpectedly (exit code {code}).",
                    finished_at=_now())


def _from_worker(job_id: str, msg: dict) -> None:
    if "job" in msg:
        _update(job_id, **msg["job"])
    if "file" in msg:
        _add_file(job_id, msg["file"])
    if "kick" in msg:
        _last_json.clear()   # it wrote index.json / folders.json: compare with the files from now on
        _indexer.kick(**msg["kick"])
    if "lib" in msg:
        _lib_bump()


def cancel(job_id: str) -> bool:
    """Stop a queued or running job; False if there is no such job."""
    with _lock:
        job = _jobs.get(job_id)
        if not job:
            return False
        proc = None
        if job["status"] in ("queued", "downloading"):
            job["cancel"] = True
            proc = _procs.get(job_id)
    if proc and proc.poll() is None:
        proc.terminate()   # the worker stops at its next progress update
    return True


def _tidy_when_idle() -> None:
    """Tidy the music library once no download is writing into it."""
    with _lock:
        busy = any(j.get("status") in ("queued", "running", "downloading", "processing") for j in _jobs.values())
    if not busy:
        from .maintenance import tidy_music   # (deferred: maintenance builds on this module)
        try:
            tidy_music()
            warm_thumbs()
            backfill_genres()   # (new albums)
        except Exception as exc:  # noqa: BLE001 — never fail a job over housekeeping
            print(f"[tubegrab] tidy failed: {exc}")


KEEP_FINISHED = 50


def _forget_old_jobs() -> None:
    """Keep only the newest finished jobs: the whole list goes to every open page
    once a second while something downloads, and each of its files is checked."""
    with _lock:
        done = sorted((j for j in _jobs.values() if j.get("finished_at")), key=lambda j: j["finished_at"])
        for j in done[:-KEEP_FINISHED]:
            del _jobs[j["id"]]


def serialize(job: dict) -> dict:
    public = {k: v for k, v in job.items() if k != "cancel"}
    out = []
    for f in public.get("files", []):
        if not Path(f).exists():   # intermediate streams yt-dlp already removed, or moved
            continue
        try:
            out.append(_rel(Path(f)))
        except ValueError:
            out.append(Path(f).name)
    public["files"] = out
    return public


def _jobs_payload() -> str:
    with _lock:
        jobs = [serialize(j) for j in _jobs.values()]
    jobs.sort(key=lambda j: j["created_at"], reverse=True)
    return json.dumps(jobs, separators=(",", ":"))


def _jobs_publisher() -> None:
    """Download progress changes many times a second; send it at most once a second."""
    while True:
        _jobs_dirty.wait()
        _jobs_dirty.clear()
        _publish_raw("jobs", _jobs_payload())
        time.sleep(1)
