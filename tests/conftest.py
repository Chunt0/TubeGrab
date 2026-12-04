"""Shared setup: the Python helpers run against a throwaway library folder with
every network call blocked."""
import json
import os
import shutil
import sqlite3
import sys
import tempfile
from pathlib import Path

import pytest

LIB = Path(tempfile.mkdtemp(prefix="tubegrab-test-"))
os.environ["TUBEGRAB_DOWNLOADS"] = str(LIB)
sys.path.insert(0, str(Path(__file__).resolve().parent.parent))

from tubegrab import config, db, meta  # noqa: E402


def patch(monkeypatch, name: str, value) -> None:
    """Replace `name` in every tubegrab module that has it (they import each other's functions)."""
    for mod in [m for k, m in sys.modules.items() if k == "tubegrab" or k.startswith("tubegrab.")]:
        if hasattr(mod, name):
            monkeypatch.setattr(mod, name, value)


def pytest_sessionfinish(session, exitstatus):
    shutil.rmtree(LIB, ignore_errors=True)


class Offline(Exception):
    pass


@pytest.fixture(autouse=True)
def lib(monkeypatch):
    """An empty library for each test; returns its folder."""
    con = getattr(db._dbl, "con", None)
    if con is not None:
        con.close()
        db._dbl.con = None
    for p in LIB.iterdir():
        shutil.rmtree(p) if p.is_dir() else p.unlink()
    for d in (config.META_DIR, config.THUMBS_DIR, config.PL_COVERS_DIR, config.COVERS_DIR, config.SMALL_DIR):
        d.mkdir(parents=True, exist_ok=True)
    meta._last_json.clear()
    config._jobs.clear()

    def offline(*a, **k):
        raise Offline("network is off in tests")

    patch(monkeypatch, "_http_json", offline)
    patch(monkeypatch, "_lrclib", offline)
    patch(monkeypatch, "_fetch_lyrics_bg", lambda path: None)
    patch(monkeypatch, "_album_cover", lambda key, album: None)
    monkeypatch.setattr(meta, "_on_change", meta._on_change)   # (a helper's hooks, put back after each test)
    monkeypatch.setattr(meta, "_on_lib", meta._on_lib)
    return LIB


def add_file(rel: str, vid: str | None = None, **info) -> Path:
    """Put an (empty) media file into the library, with an index entry and metadata."""
    path = LIB / rel
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(b"")
    if vid:
        meta._index_set(vid, meta._kind(path), rel)
        meta._write_meta({"id": vid, **info})
    return path


def index(files=(), collections=()) -> None:
    """The library index as the Go server keeps it, with what the helpers read:
    files [(name, vid, kind)] and collections [(key, section, data)]."""
    con = sqlite3.connect(db.DB_FILE)
    con.execute("CREATE TABLE IF NOT EXISTS files(name TEXT PRIMARY KEY, vid TEXT, kind TEXT)")
    con.execute("CREATE TABLE IF NOT EXISTS collections(key TEXT PRIMARY KEY, section TEXT, data TEXT)")
    con.executemany("INSERT OR REPLACE INTO files VALUES(?,?,?)", files)
    con.executemany("INSERT OR REPLACE INTO collections VALUES(?,?,?)",
                    [(k, s, json.dumps(d)) for k, s, d in collections])
    con.commit()
    con.close()
