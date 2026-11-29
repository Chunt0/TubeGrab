"""SQLite: one row per song (keyed by TubeGrab's ref), its vectors, its readable
features, what was recommended, and snapshots of the user's marks."""

import json
import sqlite3
import threading
from datetime import datetime, timezone

import numpy as np

from .config import DB

SCHEMA = """
CREATE TABLE IF NOT EXISTS songs(
    ref TEXT PRIMARY KEY, name TEXT NOT NULL, artist TEXT, album TEXT, title TEXT,
    collection TEXT, year TEXT, duration REAL, indexed_at TEXT, error TEXT, tries INTEGER DEFAULT 0);
CREATE TABLE IF NOT EXISTS vectors(
    ref TEXT NOT NULL, space TEXT NOT NULL, vec BLOB NOT NULL, PRIMARY KEY(ref, space));
CREATE TABLE IF NOT EXISTS features(ref TEXT PRIMARY KEY, data TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS recs(
    id INTEGER PRIMARY KEY AUTOINCREMENT, at TEXT NOT NULL, kind TEXT NOT NULL,
    playlist TEXT, ref TEXT NOT NULL, pos INTEGER, score REAL, why TEXT);
CREATE TABLE IF NOT EXISTS snapshots(
    id INTEGER PRIMARY KEY AUTOINCREMENT, at TEXT NOT NULL, marks TEXT NOT NULL, plays TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS meta(k TEXT PRIMARY KEY, v TEXT);
"""


def now() -> str:
    return datetime.now(timezone.utc).isoformat(timespec="seconds")


class Store:
    def __init__(self, path=DB):
        self.con = sqlite3.connect(path, check_same_thread=False, isolation_level=None)
        self.con.execute("PRAGMA journal_mode=WAL")
        self.con.executescript(SCHEMA)
        self.lock = threading.RLock()

    # ------------------------------------------------------------ songs
    def q(self, sql: str, args=()) -> list[tuple]:
        with self.lock:
            return self.con.execute(sql, args).fetchall()

    def known(self) -> dict[str, dict]:
        cols = [c[1] for c in self.q("PRAGMA table_info(songs)")]
        return {r[0]: dict(zip(cols, r)) for r in self.q("SELECT * FROM songs")}

    def upsert_song(self, f: dict) -> None:
        """Name / tags follow TubeGrab (moves and renames keep the vectors)."""
        with self.lock:
            self.con.execute(
                "INSERT INTO songs(ref, name, artist, album, title, collection, year, duration) VALUES(?,?,?,?,?,?,?,?) "
                "ON CONFLICT(ref) DO UPDATE SET name=excluded.name, artist=excluded.artist, album=excluded.album, "
                "title=excluded.title, collection=excluded.collection, year=excluded.year, duration=excluded.duration",
                (f["ref"], f["name"], f.get("artist"), f.get("album"), f.get("title"), f.get("collection"),
                 str(f.get("year") or ""), f.get("duration")))

    def save_result(self, ref: str, vectors: dict[str, np.ndarray], features: dict | None) -> None:
        """Vectors replace the song's vectors of those spaces; features are merged into
        its stored ones (a run that redid one stage keeps the others' results)."""
        with self.lock:
            self.con.execute("BEGIN")
            for space, v in vectors.items():
                self.con.execute("INSERT OR REPLACE INTO vectors VALUES(?,?,?)",
                                 (ref, space, np.asarray(v, np.float32).tobytes()))
            if features:
                row = self.con.execute("SELECT data FROM features WHERE ref=?", (ref,)).fetchone()
                merged = {**(json.loads(row[0]) if row else {}), **features}
                self.con.execute("INSERT OR REPLACE INTO features VALUES(?,?)", (ref, json.dumps(merged)))
            self.con.execute("UPDATE songs SET indexed_at=?, error=NULL WHERE ref=?", (now(), ref))
            self.con.execute("COMMIT")

    def save_error(self, ref: str, err: str) -> None:
        with self.lock:
            self.con.execute("UPDATE songs SET error=?, tries=tries+1 WHERE ref=?", (err[:500], ref))

    def forget(self, refs) -> None:
        with self.lock:
            self.con.execute("BEGIN")
            for r in refs:
                for t in ("songs", "vectors", "features"):
                    self.con.execute(f"DELETE FROM {t} WHERE ref=?", (r,))
            self.con.execute("COMMIT")

    def drop_space(self, space: str) -> None:
        """Forget one model's vectors (after changing how they are made): the indexer redoes them."""
        with self.lock:
            self.con.execute("DELETE FROM vectors WHERE space=?", (space,))

    # ------------------------------------------------------------ reading
    def matrix(self, space: str) -> tuple[list[str], np.ndarray]:
        rows = self.q("SELECT v.ref, v.vec FROM vectors v JOIN songs s ON s.ref=v.ref WHERE v.space=? ORDER BY v.ref",
                      (space,))
        if not rows:
            return [], np.zeros((0, 0), np.float32)
        return [r for r, _ in rows], np.stack([np.frombuffer(b, np.float32) for _, b in rows])

    def features(self) -> dict[str, dict]:
        return {r: json.loads(d) for r, d in self.q("SELECT ref, data FROM features")}

    def spaces_of(self) -> dict[str, set[str]]:
        out: dict[str, set[str]] = {}
        for ref, space in self.q("SELECT ref, space FROM vectors"):
            out.setdefault(ref, set()).add(space)
        return out

    # ------------------------------------------------------------ feedback
    def record_recs(self, kind: str, playlist: str | None, items: list[tuple[str, float, str]]) -> None:
        with self.lock:
            at = now()
            self.con.execute("BEGIN")
            for pos, (ref, score, why) in enumerate(items):
                self.con.execute("INSERT INTO recs(at, kind, playlist, ref, pos, score, why) VALUES(?,?,?,?,?,?,?)",
                                 (at, kind, playlist, ref, pos, score, why))
            self.con.execute("COMMIT")

    def recs(self, since: str | None = None) -> list[tuple]:
        q = "SELECT at, kind, playlist, ref, pos, score, why FROM recs"
        return self.q(q + (" WHERE at>=?" if since else "") + " ORDER BY id", (since,) if since else ())

    def snapshot(self, marks: dict, plays: dict) -> bool:
        """Keep the marks and plays when they changed since the last snapshot. True if they did."""
        m, p = json.dumps(marks, sort_keys=True), json.dumps(plays, sort_keys=True)
        last = self.q("SELECT marks, plays FROM snapshots ORDER BY id DESC LIMIT 1")
        if last and last[0] == (m, p):
            return False
        with self.lock:
            self.con.execute("INSERT INTO snapshots(at, marks, plays) VALUES(?,?,?)", (now(), m, p))
        return True

    def snapshots(self, limit: int = 2) -> list[tuple[str, dict, dict]]:
        rows = self.q("SELECT at, marks, plays FROM snapshots ORDER BY id DESC LIMIT ?", (limit,))
        return [(at, json.loads(m), json.loads(p)) for at, m, p in rows]

    def get(self, k: str, default=None):
        r = self.q("SELECT v FROM meta WHERE k=?", (k,))
        return json.loads(r[0][0]) if r else default

    def put(self, k: str, v) -> None:
        with self.lock:
            self.con.execute("INSERT OR REPLACE INTO meta VALUES(?,?)", (k, json.dumps(v)))
