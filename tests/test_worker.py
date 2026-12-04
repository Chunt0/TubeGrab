"""The Go server's helpers: downloads (tubegrab.worker) and reorganising
(tubegrab.tools) run in child processes that report to it in JSON lines; they
share the .meta files with it under one lock."""
import json
import os
import subprocess
import sys
import textwrap
import time
from pathlib import Path

import pytest

from tubegrab import config, meta, worker
from conftest import LIB, add_file, index

ROOT = Path(__file__).resolve().parent.parent


@pytest.fixture
def reports(monkeypatch):
    """worker.run() in this process: its messages, and the server-side hooks it
    replaces put back afterwards."""
    monkeypatch.setattr(worker, "_send", worker._send)
    monkeypatch.setattr(worker, "_indexed", False)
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
    assert worker._indexed   # the server's index is current: no walking the library


def test_a_job_keeps_the_error_of_a_track_that_failed(monkeypatch, reports):
    """ignoreerrors lets an album finish without the tracks YouTube refused;
    the job must still say why, or bin/grab --slow can't tell it was cut short."""

    class FakeDL:
        def __init__(self, opts, **kw):
            self.plans, self.last_error = {}, None

        def __enter__(self):
            return self

        def __exit__(self, *a):
            pass

        def extract_info(self, url, download):
            self.last_error = "[youtube] xyz: This content isn't available, try again later."
            return {"_type": "playlist", "title": "Album", "entries": [{"id": "a"}, None]}

    monkeypatch.setattr(worker, "_GrabDL", FakeDL)
    worker.run({"job": "j1", "url": "https://x", "format": "video", "playlist": True}, reports.append)
    end = reports[-1]["job"]
    assert end["status"] == "complete" and end["entry_count"] == 1
    assert "try again later" in end["error"]


def test_find_existing_uses_the_index(lib):
    add_file("Videos/Uni/Week 1.mp4", "week0000001", title="Week 1")
    assert worker._find_existing("week0000001", "video") == lib / "Videos/Uni/Week 1.mp4"
    assert worker._find_existing("week0000001", "audio") is None


def test_find_existing_legacy_name_without_walking_the_library(lib, monkeypatch, reports):
    add_file("Videos/Uni/Old Name [dQw4w9WgXcQ].mp4")
    index(files=[("Videos/Uni/Old Name [dQw4w9WgXcQ].mp4", "dQw4w9WgXcQ", "video")])
    monkeypatch.setattr(worker, "_indexed", True)
    monkeypatch.setattr(worker, "_iter_media", lambda: pytest.fail("walked the library"))
    assert worker._find_existing("dQw4w9WgXcQ", "video") == lib / "Videos/Uni/Old Name [dQw4w9WgXcQ].mp4"
    assert worker._find_existing("xxxxxxxxxxx", "video") is None


def test_find_existing_without_an_index_looks_through_the_folders(lib, reports):
    add_file("Videos/Uni/Old Name [dQw4w9WgXcQ].mp4")
    assert worker._find_existing("dQw4w9WgXcQ", "video") == lib / "Videos/Uni/Old Name [dQw4w9WgXcQ].mp4"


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
    sent = []
    return lambda req: (tools.run(req, sent.append), sent)[1]


def test_a_move_is_answered_and_its_changes_reported(tool):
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
    done = []
    monkeypatch.setattr(images, "_embed_cover", lambda path, jpg: done.append(path))
    add_file("Music/A/B (2001)/01 - C.m4a")
    outside = tmp_path / "x.m4a"
    outside.write_bytes(b"")
    tool({"do": "embed_cover", "jpg": str(tmp_path / "c.jpg"),
          "files": ["Music/A/B (2001)/01 - C.m4a", "../" * 8 + str(outside).lstrip("/"), "Music/nope.m4a"]})
    assert done == [LIB / "Music/A/B (2001)/01 - C.m4a"]
