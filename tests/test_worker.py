"""Downloads run in a worker process (tubegrab.worker) that reports to the server
in JSON lines; the server and its workers share the .meta files under one lock."""
import json
import os
import subprocess
import sys
import textwrap
import threading
import time
from pathlib import Path

import pytest

from tubegrab import config, events, index, jobs, meta, worker
from conftest import LIB

ROOT = Path(__file__).resolve().parent.parent


def new_job(job_id="j1", url="https://youtu.be/abc"):
    config._jobs[job_id] = {"id": job_id, "url": url, "status": "queued", "cancel": False, "files": [],
                            "title": None, "error": None, "created_at": config._now(), "finished_at": None}
    return config._jobs[job_id]


def fake_worker(monkeypatch, body: str):
    """The server runs this script in place of `python -m tubegrab.worker`."""
    monkeypatch.setattr(jobs, "WORKER", [sys.executable, "-c", textwrap.dedent(body)])


def test_the_server_follows_its_workers_reports(monkeypatch):
    kicks, bumps = [], []
    monkeypatch.setattr(index._indexer, "kick", lambda **ch: kicks.append(ch) or 0)
    monkeypatch.setattr(jobs, "_lib_bump", lambda: bumps.append(1))
    song = LIB / "Music/A/B (2001)/01 - C.m4a"
    fake_worker(monkeypatch, f"""
        import json, sys
        req = json.loads(sys.stdin.read())
        assert req["url"] == "https://youtu.be/abc" and req["format"] == "audio"
        say = lambda m: print(json.dumps(m), flush=True)
        say({{"job": {{"status": "downloading", "percent": 50.0, "title": "B"}}}})
        say({{"file": {str(song)!r}}})
        say({{"kick": {{"walk": False, "names": ["Music/A/B (2001)/01 - C.m4a"]}}}})
        say({{"lib": 1}})
        say({{"job": {{"status": "complete", "percent": 100.0, "entry_count": 1, "finished_at": "now"}}}})
    """)
    new_job()
    jobs._run_job_slot("j1", "https://youtu.be/abc", "audio", True)
    job = config._jobs["j1"]
    assert (job["status"], job["percent"], job["title"], job["entry_count"]) == ("complete", 100.0, "B", 1)
    assert job["files"] == [str(song)]
    assert {"walk": False, "names": ["Music/A/B (2001)/01 - C.m4a"]} in kicks
    assert bumps == [1]
    assert "j1" not in jobs._procs


def test_a_worker_that_dies_fails_its_job(monkeypatch):
    fake_worker(monkeypatch, """
        import sys
        sys.stdin.read()
        print("Traceback (most recent call last): …")   # not a report: logged, not fatal
        sys.exit(3)
    """)
    new_job()
    jobs._run_job_slot("j1", "https://youtu.be/abc", "audio", True)
    job = config._jobs["j1"]
    assert job["status"] == "error" and "exit code 3" in job["error"]


def test_cancel_stops_the_running_worker(monkeypatch):
    fake_worker(monkeypatch, """
        import json, signal, sys, time
        sys.stdin.read()
        def stop(*a):
            print(json.dumps({"job": {"status": "cancelled"}}), flush=True)
            sys.exit(0)
        signal.signal(signal.SIGTERM, stop)
        print(json.dumps({"job": {"status": "downloading"}}), flush=True)
        time.sleep(30)
    """)
    new_job()
    t = threading.Thread(target=jobs._run_job_slot, args=("j1", "https://youtu.be/abc", "audio", True))
    t.start()
    deadline = time.monotonic() + 10
    while config._jobs["j1"]["status"] != "downloading" and time.monotonic() < deadline:
        time.sleep(0.02)
    assert jobs.cancel("j1") is True
    t.join(10)
    assert not t.is_alive() and config._jobs["j1"]["status"] == "cancelled"
    assert jobs.cancel("nope") is False


@pytest.fixture
def reports(monkeypatch):
    """worker.run() in this process: its messages, and the server-side hooks it
    replaces put back afterwards."""
    monkeypatch.setattr(index._indexer, "kick", index._indexer.kick)
    monkeypatch.setattr(events, "_publish_raw", events._publish_raw)
    monkeypatch.setattr(worker, "_send", worker._send)
    monkeypatch.setattr(worker, "_lyrics", [])
    return []


def test_the_worker_reports_what_it_filed_and_what_changed(monkeypatch, reports):
    song = LIB / "Music/A/B (2001)/01 - C.m4a"

    class FakeDL:
        def __init__(self, opts, **kw):
            self.plans, self.last_error = {}, None
            self.hooks = opts["progress_hooks"]

        def __enter__(self):
            return self

        def __exit__(self, *a):
            pass

        def extract_info(self, url, download):
            for h in self.hooks:
                h({"status": "downloading", "downloaded_bytes": 5, "total_bytes": 10,
                   "info_dict": {"title": "C", "playlist_index": 1, "playlist_count": 1}})
            song.parent.mkdir(parents=True)
            song.write_bytes(b"")
            meta._index_set("ccccccccccc", "audio", "Music/A/B (2001)/01 - C.m4a")   # → a "kick"
            worker._add_file("j9", str(song))
            return {"title": "C", "id": "ccccccccccc"}

    monkeypatch.setattr(worker, "_GrabDL", FakeDL)
    worker.run({"job": "j9", "url": "https://youtu.be/ccccccccccc", "format": "video", "playlist": False,
                "indexed": True}, reports.append)
    assert reports[0] == {"job": {"title": "C", "status": "downloading", "downloaded": 5, "total": 10,
                                  "speed": None, "eta": None, "current_file": None, "playlist_index": 1,
                                  "playlist_count": 1, "percent": 50.0}}
    kick = next(m["kick"] for m in reports if "kick" in m)
    assert "Music/A/B (2001)/01 - C.m4a" in kick["names"]
    assert {"file": str(song)} in reports
    end = reports[-1]["job"]
    assert (end["status"], end["entry_count"], end["error"]) == ("complete", 1, None)
    assert index._indexer.ready.is_set()   # the server's index is current: no walking the library


def test_prints_in_the_worker_do_not_break_its_reports(tmp_path):
    """yt-dlp, ffmpeg and our own code print to stdout; only reports may reach the pipe."""
    script = textwrap.dedent("""
        import sys
        sys.path.insert(0, sys.argv[1])
        from tubegrab import worker
        def download(job_id, url, fmt, playlist):
            print("[tubegrab] already in library: x")   # a stray print
            worker._update(job_id, status="complete", entry_count=1)
        worker._download = download
        worker.main()
    """)
    out = subprocess.run([sys.executable, "-c", script, str(ROOT)], capture_output=True, text=True, timeout=60,
                         input=json.dumps({"job": "j1", "url": "https://x", "format": "audio", "playlist": True}),
                         env={**os.environ, "TUBEGRAB_DOWNLOADS": str(LIB)})
    assert out.returncode == 0, out.stderr
    assert [json.loads(line) for line in out.stdout.splitlines()] == [{"job": {"status": "complete", "entry_count": 1}}]
    assert "already in library" in out.stderr


def test_the_meta_lock_holds_across_processes():
    """Two processes writing index.json at once would lose one's change: the lock must make one wait."""
    holder = subprocess.Popen(
        [sys.executable, "-c", textwrap.dedent("""
            import sys, time
            sys.path.insert(0, sys.argv[1])
            from tubegrab.config import _meta_lock
            with _meta_lock:
                print("held", flush=True)
                time.sleep(1)
        """), str(ROOT)],
        stdout=subprocess.PIPE, text=True, env={**os.environ, "TUBEGRAB_DOWNLOADS": str(LIB)})
    try:
        assert holder.stdout.readline().strip() == "held"
        t0 = time.monotonic()
        with config._meta_lock:
            with config._meta_lock:   # re-entrant in one thread, as before
                waited = time.monotonic() - t0
    finally:
        holder.wait(10)
    assert waited > 0.5


# ---------------------------------------------------------------- tubegrab.tools

@pytest.fixture
def tool(monkeypatch):
    """tools.run() in this process; the server-side hooks it replaces are put back afterwards."""
    from tubegrab import tools
    monkeypatch.setattr(index._indexer, "kick", index._indexer.kick)
    monkeypatch.setattr(index._indexer, "flush", index._indexer.flush)
    monkeypatch.setattr(events, "_publish_raw", events._publish_raw)
    sent = []
    return lambda req: (tools.run(req, sent.append), sent)[1]


def test_a_move_is_answered_and_its_changes_reported(tool):
    from conftest import add_file
    add_file("Videos/Ch/Talk.mp4", "talk0000001", title="Talk", uploader="Ch")
    sent = tool({"do": "move", "body": {"to": "Music", "name": "Videos/Ch/Talk.mp4"}})
    assert {"answer": {"status": 200, "body": {"name": "Music/Ch/Singles/Talk.mp4"}}} in sent
    assert (LIB / "Music/Ch/Singles/Talk.mp4").exists()
    assert any("kick" in m for m in sent)       # the server's index must hear of the move
    assert sent[-1] == {"done": True}


def test_moves_edits_and_lyrics_refuse_what_they_cant_do(tool):
    assert {"answer": {"status": 400, "body": {"error": "Move it to Music or Videos."}}} in tool({"do": "move", "body": {"to": "Mars"}})
    assert {"answer": {"status": 404, "body": {"error": "Collection not found."}}} in tool({"do": "edit", "body": ["not", "an", "object"]})
    assert {"answer": {"status": 404, "body": {"error": "File not found."}}} in tool({"do": "lyrics", "name": "../etc/passwd"})


def test_embed_cover_never_touches_files_outside_the_library(tool, monkeypatch, tmp_path):
    from tubegrab import images
    from conftest import add_file
    done = []
    monkeypatch.setattr(images, "_embed_cover", lambda path, jpg: done.append(path))
    add_file("Music/A/B (2001)/01 - C.m4a")
    outside = tmp_path / "x.m4a"
    outside.write_bytes(b"")
    tool({"do": "embed_cover", "jpg": str(tmp_path / "c.jpg"),
          "files": ["Music/A/B (2001)/01 - C.m4a", "../" * 8 + str(outside).lstrip("/"), "Music/nope.m4a"]})
    assert done == [LIB / "Music/A/B (2001)/01 - C.m4a"]
