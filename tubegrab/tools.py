"""Library work that follows the filing rules, in a child process of the server.

    python -m tubegrab.tools      a JSON request on stdin, JSON lines on stdout

Where things go in the library (naming), which albums a playlist is
(albums, MusicBrainz) and writing tags (mutagen) are decided in Python, once,
for downloads and reorganising alike. The Go server runs this for the rare
operations that need them, the same way it runs a download (tubegrab.worker),
so no Python stays in memory between them.

Requests ("do"):
  move          {"body": {to, name | key}}: to Music or the video side
  edit          {"body": {key, title, artist, year}}: rename / re-tag a collection
  lyrics        {"name"}: look a song's lyrics up again
  embed_cover   {"files": [...], "jpg": path}: the cover into each .m4a
  tidy          tidy the music library and look up new albums' genres
  housekeeping  what starts with the server: older layouts, tidying, captions,
                chapters, lyrics and genres not fetched yet
Lines:   {"kick": {...}} · {"lib": 1} (as the worker's) · {"answer": {"status", "body"}}
         for move, edit and lyrics · {"done": true} at the end.
"""

import json
import os
import sys
import threading

from . import events
from .config import DOWNLOAD_DIR
from .index import _indexer


def offline() -> None:
    """TUBEGRAB_OFFLINE=1 (checks and tests): MusicBrainz, LRCLIB and Cover Art
    Archive are never asked."""
    from . import albums, genres, lyrics

    def refuse(*a, **k):
        raise OSError("offline (TUBEGRAB_OFFLINE)")
    albums._http_json = genres._http_json = lyrics._lrclib = refuse
    albums._album_cover = lambda key, album: None


def report_to(send) -> None:
    """Changes go to the server: the library index and the events clients watch
    live there, not here."""
    _indexer.kick = lambda **changes: send({"kick": changes}) or 0
    _indexer.flush = lambda timeout=8: None     # (the server flushes once the answer is back)
    _indexer.ready.set()                        # its index is current: look things up there
    events._publish_raw = lambda kind, payload: send({"lib": 1}) if kind == "lib" else None


def _answer(send, result: tuple[int, dict]) -> None:
    send({"answer": {"status": result[0], "body": result[1]}})


def _body(req: dict) -> dict:
    """The request's JSON body ({} if it isn't an object, as the routes always took it)."""
    body = req.get("body")
    return body if isinstance(body, dict) else {}


def _embed_cover(req: dict) -> None:
    from pathlib import Path
    from .images import _embed_cover as embed
    jpg = Path(req["jpg"])
    for f in req.get("files") or []:
        path = (DOWNLOAD_DIR / f).resolve()
        if path.is_relative_to(DOWNLOAD_DIR) and path.is_file():
            embed(path, jpg)


def _tidy() -> None:
    from .maintenance import tidy_music
    from .genres import backfill_genres
    tidy_music()
    backfill_genres()


def _housekeeping() -> None:
    from .maintenance import backfill_extras, migrate_legacy, tidy_music
    from .lyrics import backfill_lyrics
    from .genres import backfill_genres
    migrate_legacy()
    tidy_music()
    try:
        backfill_extras()
    except Exception as exc:  # noqa: BLE001
        print(f"[tubegrab] backfill failed: {exc}")
    backfill_lyrics()
    backfill_genres()


def run(req: dict, send) -> None:
    report_to(send)
    if os.environ.get("TUBEGRAB_OFFLINE") == "1":
        offline()
    what = req.get("do")
    if what == "move":
        from .moves import move
        _answer(send, move(_body(req)))
    elif what == "edit":
        from .moves import edit
        _answer(send, edit(_body(req)))
    elif what == "lyrics":
        from .lyrics import refresh
        _answer(send, refresh(req.get("name")))
    elif what == "embed_cover":
        _embed_cover(req)
    elif what == "tidy":
        _tidy()
    elif what == "housekeeping":
        _housekeeping()
    else:
        raise SystemExit(f"tubegrab.tools: unknown request {what!r}")
    for t in threading.enumerate():   # lyrics looked up in the background: let them finish
        if t.name == "lyrics":
            t.join()
    send({"done": True})


def main() -> None:
    req = json.loads(sys.stdin.read())
    # The protocol gets the real stdout; prints (and ffmpeg) go to stderr, the server's log.
    proto = os.fdopen(os.dup(1), "w", buffering=1, encoding="utf-8")
    os.dup2(2, 1)
    lock = threading.Lock()

    def send(msg: dict) -> None:
        line = json.dumps(msg, separators=(",", ":"), ensure_ascii=False, default=list)
        with lock:
            proto.write(line + "\n")

    run(req, send)
    proto.close()


if __name__ == "__main__":
    main()
