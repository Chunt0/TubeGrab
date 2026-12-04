"""The SQLite library index (.meta/library.db), read only: the Go server builds
and keeps it. The helpers look things up in it: which albums need genres, and
the files of legacy "Title [id]" names a download may already have."""

import sqlite3
import threading

from .config import META_DIR

DB_FILE = META_DIR / "library.db"
_dbl = threading.local()


def _db() -> sqlite3.Connection:
    """This thread's connection (WAL: reading never waits for the server's writes)."""
    con = getattr(_dbl, "con", None)
    if con is None:
        con = sqlite3.connect(DB_FILE, timeout=15, isolation_level=None, check_same_thread=False)
        con.row_factory = sqlite3.Row
        con.execute("PRAGMA busy_timeout=15000")
        _dbl.con = con
    return con
