#!/usr/bin/env python3
"""Parity: the Go server answers as the Python server it replaced did.

The Python server's answers were recorded once (server/parity/golden/), on a
small committed library of real media (server/parity/fixture/: tagged songs
with and without cover art, videos with captions and chapters, lyrics,
playlists, favorites, progress). This check builds that library at a fixed
path with fixed times, indexes it with the Go indexer, sends the same reads
and a script of writes to the Go server, and compares status, the headers
clients rely on and the bodies (JSON parsed, everything else by hash) with
the recording, plus every index table.

    .venv/bin/python server/parity/parity.py            compare (the pre-push hook runs this)
    .venv/bin/python server/parity/parity.py --update   rewrite the goldens from the Go server,
                                                        for a deliberate change: review the diff
Needs Go and ffmpeg. Exits 1 on any difference.
"""

import hashlib
import json
import os
import shutil
import socket
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.parse
import urllib.request
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
FIXTURE, GOLDEN = HERE / "fixture", HERE / "golden"
GO = shutil.which("go") or str(Path.home() / ".local/go/bin/go")
# A fixed path and fixed times: pictures' fingerprints hash absolute paths and mtimes.
LIB = Path(tempfile.gettempdir()) / "tubegrab-parity"
MTIME = 1767225600   # 2026-01-01; each file and folder a second apart, in path order
PLAYLIST_IDS = ["aaaaaaaaaa", "bbbbbbbbbb", "cccccccccc"]
os.environ["TUBEGRAB_DOWNLOADS"] = str(LIB)


def build_library() -> None:
    shutil.rmtree(LIB, ignore_errors=True)
    shutil.copytree(FIXTURE, LIB)
    paths = sorted(LIB.rglob("*"))
    for i, p in enumerate(paths, 1):
        os.utime(p, (MTIME + i, MTIME + i))
    os.utime(LIB, (MTIME, MTIME))


def go_binary(pkg: str = "./cmd/tubegrab", name: str = "server") -> Path:
    exe = LIB.parent / f"{LIB.name}-{name}"
    subprocess.run([GO, "build", "-o", str(exe), pkg], cwd=ROOT / "server", check=True)
    return exe


INDEX_TABLES = {   # table → (columns, order): the indexer must build these rows
    "files": ("*", "name"), "collections": ("key, section, updated, data", "key"), "dirs": ("*", "path"),
    "captions": ("rowid, text, name, start, i", "rowid"), "caption_state": ("*", "name"),
    "progress": ("*", "ref"), "plays": ("*", "ref"), "colors": ("*", "tv"),
}


def index_tables() -> dict:
    import sqlite3
    con = sqlite3.connect(LIB / ".meta" / "library.db")
    con.row_factory = sqlite3.Row
    try:
        return {t: [dict(r) for r in con.execute(f"SELECT {c} FROM {t} ORDER BY {o}")] for t, (c, o) in INDEX_TABLES.items()}
    finally:
        con.close()


def near_colour(a, b) -> bool:
    """Placeholder colours within 4 per channel (an average of the original or of
    its grid-sized copy, depending on which existed first; ffmpeg versions differ too)."""
    if not (isinstance(a, str) and isinstance(b, str) and len(a) == len(b) == 7):
        return a == b
    return all(abs(int(a[i:i + 2], 16) - int(b[i:i + 2], 16)) <= 4 for i in (1, 3, 5))


def compare_index(want: dict, got: dict) -> list[str]:
    out = []
    for table in INDEX_TABLES:
        a, b = want.get(table, []), got.get(table, [])
        if len(a) != len(b):
            out.append(f"index {table}: {len(a)} rows expected, {len(b)} built")
        for x, y in zip(a, b):
            for k in x:
                if table == "colors" and k == "color" and near_colour(x[k], y.get(k)):
                    continue
                if x[k] != y.get(k) or type(x[k]) is not type(y.get(k)):
                    what = x.get("name") or x.get("key") or x.get("path") or x.get("ref") or x.get("tv") or x.get("rowid")
                    out.append(f"index {table} {what!r} {k}: {x[k]!r} expected, {y.get(k)!r} built")
    return out


def free_port() -> int:
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


class Answer:
    def __init__(self, status: int, headers: dict, body: bytes):
        self.status, self.headers, self.body = status, {k.lower(): v for k, v in headers.items()}, body

    def json(self):
        return json.loads(self.body)


# Headers clients rely on. (ETag values and dates differ by design; revalidation
# is checked on its own.)
HEADERS = ("cache-control", "content-range", "accept-ranges", "content-disposition")
HEADERS_IF_NOT_JSON = ("content-length",)


def record(a: Answer, ids: list[str] | None = None) -> dict:
    """What is compared of an answer: status, type, the headers clients rely on,
    and the body (JSON, normalised when ids are given; else its hash)."""
    ctype = (a.headers.get("content-type") or "").split(";")[0].strip()
    out = {"status": a.status, "type": ctype if a.status not in (204, 304, 416) else None}   # (no body, no type)
    hdrs = HEADERS + (() if ctype == "application/json" else HEADERS_IF_NOT_JSON)
    out["headers"] = {h: (a.headers[h].split(";")[0] if h == "content-disposition" else a.headers[h])
                      for h in hdrs if h in a.headers}   # (inline; a filename only names a cached copy)
    if a.status in (304, 416) or not a.body:
        out["body"] = None
    elif ctype == "application/json":
        out["json"] = a.json() if ids is None else normalise(a.json(), ids)
    else:
        out["sha256"] = hashlib.sha256(a.body).hexdigest()
    return out


def compare_answers(what: str, want: dict, got: dict, random_in: set | None = None) -> list[str]:
    if want["status"] != got["status"]:
        return [f"{what}: status {want['status']} expected, {got['status']} given"]
    out = []
    for k in ("type", "headers"):
        if want.get(k) != got.get(k):
            out.append(f"{what}: {k} {want.get(k)!r} expected, {got.get(k)!r} given")
    if random_in is not None:
        if not got.get("random"):
            out.append(f"{what}: a random pick outside {sorted(map(str, random_in))}")
    elif "json" in want and want["json"] != got.get("json"):
        out.append(f"{what}: JSON differs (expected vs given):\n" + json_diff(want["json"], got.get("json")))
    elif "sha256" in want and want["sha256"] != got.get("sha256"):
        out.append(f"{what}: body differs")
    return out


def json_diff(a, b, path="$") -> str:
    if type(a) is not type(b) and not (isinstance(a, (int, float)) and isinstance(b, (int, float))):
        return f"  {path}: {a!r} vs {b!r}\n"
    if isinstance(a, dict):
        lines = ""
        for k in sorted(set(a) | set(b), key=str):
            if k not in a or k not in b:
                lines += f"  {path}.{k}: {'missing in Python' if k not in a else 'missing in Go'} "\
                         f"({a.get(k, b.get(k))!r:.120})\n"
            elif a[k] != b[k]:
                lines += json_diff(a[k], b[k], f"{path}.{k}")
        return lines
    if isinstance(a, list):
        if len(a) != len(b):
            return f"  {path}: {len(a)} items vs {len(b)}\n" + "".join(
                json_diff(x, y, f"{path}[{i}]") for i, (x, y) in enumerate(zip(a, b)) if x != y)
        return "".join(json_diff(x, y, f"{path}[{i}]") for i, (x, y) in enumerate(zip(a, b)) if x != y)
    return f"  {path}: {a!r} vs {b!r}\n" if a != b else ""


def requests() -> list[tuple[str, dict, dict]]:
    """(url, headers, options) for every check."""
    q = lambda s: urllib.parse.quote(s, safe="/?=&")
    names = sorted(str(p.relative_to(FIXTURE)) for p in FIXTURE.rglob("*") if p.is_file() and ".meta" not in p.parts)
    album, singles = "Music/Björk/Post (1995)", "Music/Primus/Singles"
    out = [("/api/library", {}, {}), ("/api/progress", {}, {}), ("/api/favorites", {}, {}), ("/api/dislikes", {}, {}),
           ("/api/playlists", {}, {})]
    for pid in PLAYLIST_IDS + ["dddddddddd", "nope"]:
        out.append((f"/api/playlists/{pid}", {}, {}))
        out.append((f"/playlist-cover/{pid}", {}, {}))
        out.append((f"/playlist-cover/{pid}?v=1", {}, {}))
    out += [("/collection-cover/0123456789.jpg", {}, {}), ("/collection-cover/0123456789.jpg?full=1", {}, {}),
            ("/collection-cover/zz.jpg", {}, {}), ("/collection-cover/9999999999.jpg", {}, {})]
    files = ["/api/files", "/api/files?section=Music", "/api/files?section=videos", "/api/files?kind=audio",
             "/api/files?kind=video&sort=old", f"/api/files?dir={album}", f"/api/files?dir={singles}",
             "/api/files?dir=Videos/Music Theory", "/api/files?dir=Playlists/Road Trip", "/api/files?dir=",
             "/api/files?fav=1", "/api/files?q=bjork", "/api/files?q=BJÖRK army", "/api/files?q=acdc",
             "/api/files?q=ac dc", "/api/files?q=AC/DC bells", "/api/files?q=100%", "/api/files?q=_",
             "/api/files?only=names", "/api/files?only=names&section=Music&sort=artist", "/api/files?limit=2&offset=1",
             "/api/files?limit=0", "/api/files?limit=99999", "/api/files?offset=-5", "/api/files?limit=x",
             "/api/files?offset=1.5"]
    files += [f"/api/files?sort={s}" for s in ("new", "old", "title", "artist", "plays", "played", "size", "long", "auto", "bogus")]
    out += [(q(u), {}, {}) for u in files]
    for n in names:
        out.append((q(f"/api/watch/{n}"), {}, {}))
        out.append((q(f"/api/transcript/{n}"), {}, {}))
        out.append((q(f"/api/lyrics/{n}"), {}, {}))
        out.append((q(f"/thumb/{n}"), {}, {}))
        out.append((q(f"/thumb/{n}?own=1&v=2"), {}, {}))
        out.append((q(f"/thumb/{n}?full=1"), {}, {}))
        out.append((q(f"/media/{n}"), {}, {}))
    for pid in PLAYLIST_IDS:
        for n in names[:6]:
            out.append((q(f"/api/watch/{n}?list={pid}"), {}, {}))
    media = q("/media/Videos/Music Theory/Bass Clef Basics.mp4")
    for rng in ("bytes=0-9", "bytes=10-", "bytes=-100", "bytes=0-999999999", "bytes=99999999-", "bytes=5-2",
                "bytes=abc", "bytes=0-1,4-5", "items=0-5", " bytes=1-2 ", "bytes=-", "bytes=00-00"):
        out.append((media, {"Range": rng}, {}))
    for bad in ("/api/watch/nope.mp4", "/media/../etc/passwd", "/media/.meta/index.json", "/media/Music",
                "/thumb/Music/Björk", "/api/transcript/x", "/api/lyrics/x", "/api/nothing", "/thumb/"):
        out.append((q(bad), {}, {}))
    search = ["bass", "bass clef", "BASS", "talk", "talking", "ba", "  ", "clef again", '" OR *', "G B", "the"]
    out += [(q(f"/api/search?q={s}"), {}, {}) for s in search]
    every = set(names)
    out += [(q(f"/api/random?dir={album}"), {}, {"random_in": {n for n in names if n.startswith(album + "/")}}),
            ("/api/random?artist=Primus", {}, {"random_in": {n for n in names if n.startswith("Music/Primus/")}}),
            ("/api/random?list=aaaaaaaaaa", {}, {"random_in": every}),
            ("/api/random?list=bbbbbbbbbb", {}, {"random_in": {None}}),
            ("/api/random", {}, {"random_in": {None}}), ("/api/random?artist=%25", {}, {"random_in": every | {None}})]
    return out



# ---------------------------------------------------------------- writes
# A script of writes from the library as the reads left it; its answers, the
# .meta files and a set of reads afterwards, with times and new ids normalised.

ARMY = "Music/Björk/Post (1995)/01 - Army of Me.m4a"
HYPER = "Music/Björk/Post (1995)/02 - Hyper-ballad.m4a"
BELLS = "Music/AC-DC/Back in Black (1980)/01 - Hells Bells.m4a"
TOMMY = "Music/Primus/Singles/Tommy the Cat.m4a"
CLEF = "Videos/Music Theory/Bass Clef Basics.mp4"
OLD = "Videos/Legacy/Old Upload [abcdefghijk].mp4"


def jpeg_bytes() -> bytes:
    return (HERE / "upload.jpg").read_bytes()


def write_steps() -> list[tuple]:
    """(method, url, json body | {"file": (name, bytes)} | None, headers); {P0}… = the ids made so far."""
    jpg = jpeg_bytes()
    return [
        ("POST", "/api/progress", {"name": CLEF, "pos": 12.345}, {}),
        ("POST", "/api/progress", {"name": CLEF, "watched": True}, {}),
        ("POST", "/api/progress", {"name": OLD, "watched": False, "pos": "7.25"}, {}),
        ("POST", "/api/progress", {"name": ARMY, "pos": -3}, {}),
        ("POST", "/api/progress", {"name": CLEF, "pos": "abc"}, {}),
        ("POST", "/api/progress", {"name": CLEF, "pos": None}, {}),
        ("POST", "/api/progress", {"name": CLEF, "pos": "inf"}, {}),
        ("POST", "/api/progress", {"name": CLEF, "pos": [1]}, {}),
        ("POST", "/api/progress", {"name": "nope.mp4", "pos": 1}, {}),
        ("POST", "/api/progress", {}, {}),
        ("POST", "/api/played", {"name": ARMY}, {}),
        ("POST", "/api/played", {"name": ARMY}, {}),
        ("POST", "/api/played", {"name": TOMMY}, {}),
        ("POST", "/api/played", {"name": 5}, {}),
        ("POST", "/api/playerlog", {"event": "error", "detail": "code 4\nnot allowed"},
         {"User-Agent": "Mozilla/5.0 (iPhone; CPU iPhone OS 18_1) Version/18.1 Mobile Safari"}),
        ("POST", "/api/favorites", {"kind": "song", "id": HYPER}, {}),
        ("POST", "/api/favorites", {"kind": "artist", "id": "  Melvins "}, {}),
        ("POST", "/api/favorites", {"kind": "album", "id": "Music/Björk/Post (1995)"}, {}),
        ("POST", "/api/favorites", {"kind": "song", "id": BELLS, "on": False}, {}),
        ("POST", "/api/dislikes", {"kind": "artist", "id": "Primus"}, {}),
        ("POST", "/api/dislikes", {"kind": "album", "id": "Music/AC-DC/Back in Black (1980)", "on": 0}, {}),
        ("POST", "/api/favorites", {"kind": "planet", "id": "x"}, {}),
        ("POST", "/api/favorites", {"kind": "song", "id": "  "}, {}),
        ("POST", "/api/favorites", {"kind": "album", "id": "Videos/Music Theory"}, {}),
        ("POST", "/api/favorites", {"kind": "song", "id": "Music/nope.m4a"}, {}),
        ("POST", "/api/playlists", {"title": "  New \t list ", "items": [TOMMY, ARMY, ARMY, CLEF], "description": " d ",
                                    "song_notes": {ARMY: "  the one  ", CLEF: ""}}, {}),
        ("POST", "/api/playlists", {"title": 5, "items": []}, {}),
        ("POST", "/api/playlists", {"items": ["nope.m4a"]}, {}),
        ("POST", "/api/playlists", {"title": "  "}, {}),
        ("POST", "/api/playlists", {"title": "x", "items": "abc"}, {}),
        ("POST", "/api/playlists", {"title": "x", "song_notes": ["a"]}, {}),
        ("PATCH", "/api/playlists/{P0}", {"title": "Renamed", "notes": " longer notes "}, {}),
        ("PATCH", "/api/playlists/{P0}", {"items": [CLEF, TOMMY]}, {}),
        ("PATCH", "/api/playlists/{P0}", {"cover_item": TOMMY}, {}),
        ("PATCH", "/api/playlists/{P0}", {"cover_item": None, "song_notes": {TOMMY: "cat"}}, {}),
        ("PATCH", "/api/playlists/{P0}", {"cover_item": "nope.m4a"}, {}),
        ("PATCH", "/api/playlists/{P0}", {"song_notes": {"nope.m4a": "x"}}, {}),
        ("PATCH", "/api/playlists/{P0}", {"title": ""}, {}),
        ("PATCH", "/api/playlists/zzzzzzzzzz", {"title": "x"}, {}),
        ("POST", "/api/playlists/{P0}/cover", {"file": ("me.jpg", jpg)}, {}),
        ("POST", "/api/playlists/{P0}/cover", {"file": ("notes.txt", b"hello there, not a picture")}, {}),
        ("POST", "/api/playlists/{P0}/cover", None, {}),
        ("POST", "/api/playlists/zzzzzzzzzz/cover", {"file": ("me.jpg", jpg)}, {}),
        ("PATCH", "/api/playlists/aaaaaaaaaa", {"items": [BELLS, ARMY]}, {}),
        ("DELETE", "/api/playlists/cccccccccc", None, {}),
        ("DELETE", "/api/playlists/cccccccccc", None, {}),
        # covers
        ("POST", "/api/collections/cover", {"key": "Music/Björk/Post (1995)", "name": ARMY}, {}),
        ("POST", "/api/collections/cover", {"key": "Music/Björk/Post (1995)", "name": BELLS}, {}),
        ("POST", "/api/collections/cover", {"key": "Videos/Music Theory", "name": "Videos/Music Theory/Treble Clef.mp4"}, {}),
        ("POST", "/api/collections/cover/upload", {"file": ("me.jpg", jpg), "form": {"key": "Videos/Legacy"}}, {}),
        ("POST", "/api/collections/cover/upload", {"file": ("me.jpg", jpg), "form": {"key": "Music/AC-DC/Back in Black (1980)"}}, {}),
        ("POST", "/api/collections/cover/upload", {"file": ("x.txt", b"nope"), "form": {"key": "Videos/Legacy"}}, {}),
        ("POST", "/api/collections/cover/upload", {"file": ("me.jpg", jpg), "form": {"key": "Videos/Nope"}}, {}),
        # by the filing rules (the Go server hands these to tubegrab.tools)
        ("POST", "/api/lyrics/" + TOMMY, None, {}),
        ("POST", "/api/lyrics/Music/nope.m4a", None, {}),
        ("POST", "/api/move", {"to": "Music", "name": "Videos/Music Theory/Treble Clef.mp4"}, {}),
        ("POST", "/api/move", {"to": "Videos", "name": TOMMY}, {}),
        ("POST", "/api/move", {"to": "Videos", "key": "Music/Björk/Post (1995)"}, {}),
        ("POST", "/api/move", {"to": "Music", "key": "Playlists/Road Trip"}, {}),
        ("POST", "/api/move", {"to": "Mars", "key": "Videos/Legacy"}, {}),
        ("POST", "/api/move", {"to": "Music", "name": "nope.mp4"}, {}),
        ("POST", "/api/collections/edit", {"key": "Music/AC-DC/Back in Black (1980)", "title": "Back In Black",
                                           "artist": "AC/DC", "year": "1980"}, {}),
        ("POST", "/api/collections/edit", {"key": "Videos/Legacy", "title": "Old Stuff"}, {}),
        ("POST", "/api/collections/edit", {"key": "Videos/Old Stuff", "title": ""}, {}),
        ("POST", "/api/collections/edit", {"key": "Videos/Old Stuff", "title": "x", "year": "19"}, {}),
        # deleting
        ("POST", "/api/files/delete", {"name": "Videos/Music Theory/Bass Clef Basics.mp4"}, {}),
        ("POST", "/api/files/delete", {"name": "nope.mp4"}, {}),
        ("POST", "/api/collections/delete", {"key": "Music/Primus"}, {}),
        ("POST", "/api/collections/delete", {"key": "Videos/Old Stuff"}, {}),
        ("POST", "/api/collections/delete", {"key": "Videos/Nope"}, {}),
        # downloads (a fake yt-dlp: server/parity/fakeytdlp)
        ("POST", "/api/download", {"url": "https://youtu.be/first-song", "format": "1080p"}, {}),
        ("POST", "/api/download", {"url": "https://youtu.be/dlfail", "playlist": False}, {}),
        ("POST", "/api/download", {"url": "HTTPS://youtu.be/refused"}, {}),
        ("POST", "/api/download", {"url": "  "}, {}),
        ("POST", "/api/download", {"url": "ftp://example.com/x"}, {}),
        ("POST", "/api/download", {"url": "https://youtu.be/x", "format": "8k"}, {}),
        ("POST", "/api/download", {"url": "https://youtu.be/x", "format": 5}, {}),
        ("WAIT", "/api/jobs", None, {}),
        ("POST", "/api/files/delete", {"name": "settle.mp4"}, {}),   # an edit: the index catches up before it answers
        ("POST", "/api/jobs/{J0}/cancel", None, {}),
        ("POST", "/api/jobs/nope/cancel", None, {}),
        ("GET", "/api/jobs", None, {}),
    ]


READS_AFTER = ["/api/playlists", "/api/playlists/{P0}", "/api/playlists/aaaaaaaaaa", "/api/favorites", "/api/dislikes",
               "/api/progress", "/api/library", "/api/files?sort=plays", "/api/files?fav=1", "/api/files?sort=title"]
META_FILES = ["progress.json", "plays.json", "favorites.json", "dislikes.json", "folders.json", "playlists.json", "index.json"]
NOW = __import__("re").compile(r"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d{1,6})?\+00:00")


def multipart(payload: dict) -> tuple[bytes, str]:
    boundary = "tubegrabparity"
    out = b""
    for k, v in (payload.get("form") or {}).items():
        out += f"--{boundary}\r\nContent-Disposition: form-data; name=\"{k}\"\r\n\r\n{v}\r\n".encode()
    fname, data = payload["file"]
    out += (f"--{boundary}\r\nContent-Disposition: form-data; name=\"file\"; filename=\"{fname}\"\r\n"
            "Content-Type: application/octet-stream\r\n\r\n").encode() + data + b"\r\n"
    return out + f"--{boundary}--\r\n".encode(), f"multipart/form-data; boundary={boundary}"


def run_writes(ask) -> dict:
    """The write steps through ask(method, url, body, headers) → Answer; answers, reads and .meta files."""
    ids: list[str] = []
    jobs: list[str] = []
    answers = []
    for method, template, payload, headers in write_steps():
        url = template.format(**{f"P{i}": v for i, v in enumerate(ids)}, **{f"J{i}": v for i, v in enumerate(jobs)})
        if method == "WAIT":   # until no download is queued or running
            for _ in range(300):
                listed = ask("GET", url, None, {}).json()["jobs"]
                if not any(j["status"] in ("queued", "downloading") for j in listed):
                    break
                time.sleep(0.05)
            continue
        a = ask(method, urllib.parse.quote(url, safe="/?=&"), payload, headers)
        answers.append((method, template, a))
        if method == "POST" and template == "/api/playlists" and a.status == 200:
            ids.append(a.json()["playlist"]["id"])
        if method == "POST" and template == "/api/download" and a.status == 200:
            jobs.append(a.json()["job"]["id"])
    ids += jobs   # (normalised like playlist ids: <P…>)
    reads = [(u, ask("GET", urllib.parse.quote(u.format(**{f"P{i}": v for i, v in enumerate(ids)}), safe="/?=&"), None, {}))
             for u in READS_AFTER]
    files = {f: json.loads((LIB / ".meta" / f).read_text()) if (LIB / ".meta" / f).exists() else None for f in META_FILES}
    return {"answers": [{"method": m, "url": u, "answer": record(a, ids)} for m, u, a in answers],
            "reads": [{"url": u, "answer": record(a, ids)} for u, a in reads],
            "files": {f: normalise(v, ids) for f, v in files.items()}}


COVER_NAME = __import__("re").compile(r"[0-9a-f]{10}\.jpg")


def normalise(v, ids: list[str]):
    """What may differ between two runs: times → <now>, new ids → <P0>…, upload
    versions → <v>, uploaded covers' names → <cover>, and picture fingerprints
    (tv), which hash an uploaded cover's name and time."""
    if isinstance(v, dict):
        return {normalise(k, ids): normalise(x, ids) if k not in ("cover_upload", "tv") or x is None else "<v>"
                for k, x in v.items()} | ({"upload": "<v>"} if "upload" in v else {})
    if isinstance(v, list):
        return [normalise(x, ids) for x in v]
    if isinstance(v, str):
        if v in ids:
            return f"<P{ids.index(v)}>"
        return COVER_NAME.sub("<cover>", NOW.sub("<now>", v))
    return v





def write_checks(w: dict) -> list[str]:
    """Agreeing with the recording on a failure is no pass: no server errors but
    the one expected, and the downloads really ran."""
    out = []
    for a in w["answers"]:
        if a["answer"]["status"] >= 500 and (a["method"], a["url"]) not in EXPECTED_5XX:
            out.append(f"{a['method']} {a['url']} failed with {a['answer']['status']}: {a['answer'].get('json')}")
        if a["url"] == "/api/jobs" and a["answer"]["status"] == 200:
            ended = sorted((j["url"], j["status"]) for j in a["answer"]["json"]["jobs"])
            if ended != DOWNLOADS_END:
                out.append(f"downloads ended {ended}, expected {DOWNLOADS_END}")
    return out


EXPECTED_5XX = {("POST", "/api/lyrics/" + TOMMY)}   # LRCLIB is offline here: 502
DOWNLOADS_END = [("HTTPS://youtu.be/refused", "error"), ("https://youtu.be/dlfail", "error"),
                 ("https://youtu.be/first-song", "complete")]


def compare_writes(want: dict, got: dict) -> list[str]:
    out = []
    for a, b in zip(want["answers"], got["answers"]):
        out += compare_answers(f"{a['method']} {a['url']}", a["answer"], b["answer"])
    for a, b in zip(want["reads"], got["reads"]):
        out += compare_answers(f"after the writes, GET {a['url']}", a["answer"], b["answer"])
    for f in META_FILES:
        if want["files"].get(f) != got["files"].get(f):
            out.append(f"after the writes, .meta/{f} differs (expected vs given):\n" + json_diff(want["files"].get(f), got["files"].get(f)))
    return out


# ---------------------------------------------------------------- running a server

def run_reads(ask) -> list[dict]:
    out = []
    for u, h, opts in requests():
        a = record(ask("GET", u, None, h))
        if "random_in" in opts and "json" in a:   # (a random pick: checked by membership, not recorded)
            a = {**a, "json": None, "random": a["json"].get("name") in opts["random_in"]}
        out.append({"url": u, "headers": h, "answer": a})
    return out


def http_ask(base: str):
    def ask(method, url, payload, headers):
        data, h = None, {"Accept-Encoding": "identity", **headers}
        if isinstance(payload, dict) and "file" in payload:
            data, h["Content-Type"] = multipart(payload)
        elif payload is not None:
            data, h["Content-Type"] = json.dumps(payload).encode(), "application/json"
        req = urllib.request.Request(base + url, data=data, headers=h, method=method)
        try:
            with urllib.request.urlopen(req, timeout=30) as r:
                return Answer(r.status, dict(r.headers), r.read())
        except urllib.error.HTTPError as e:
            return Answer(e.code, dict(e.headers), e.read())
    return ask


def revalidation(ask) -> list[str]:
    """An answer's ETag, sent back, gets 304 and no body."""
    bad = []
    for url in ("/api/library", "/api/files?section=Music", "/api/playlists", "/api/favorites", "/api/progress"):
        tag = ask("GET", url, None, {}).headers.get("etag")
        again = ask("GET", url, None, {"If-None-Match": tag or ""})
        if not tag or again.status != 304 or again.body:
            bad.append(f"{url}: ETag {tag!r} gave {again.status} on revalidation")
    return bad


def run_go() -> dict:
    exe = go_binary()
    env = {**os.environ, "TUBEGRAB_BASE": str(ROOT), "TUBEGRAB_DOWNLOADS": str(LIB), "TUBEGRAB_OFFLINE": "1",
           "TUBEGRAB_HOUSEKEEPING": "0", "TUBEGRAB_YTDLP": str(go_binary("./parity/fakeytdlp", "yt-dlp")),
           "FAKE_YTDLP_BYTES": "1"}
    subprocess.run([str(exe), "-index-to", str(LIB / ".meta" / "library.db")], env=env, check=True)
    tables = index_tables()
    port = free_port()
    proc = subprocess.Popen([str(exe)], env={**env, "TUBEGRAB_PORT": str(port), "TUBEGRAB_HOST": "127.0.0.1"},
                            stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
    base = f"http://127.0.0.1:{port}"
    try:
        for _ in range(200):
            try:
                urllib.request.urlopen(base + "/api/progress", timeout=1)
                break
            except (urllib.error.URLError, ConnectionError):
                time.sleep(0.05)
        else:
            raise SystemExit("the Go server didn't start: " + proc.stderr.read().decode())
        ask = http_ask(base)
        return {"index": tables, "reads": run_reads(ask), "revalidation": revalidation(ask), "writes": run_writes(ask)}
    finally:
        proc.kill()
        exe.unlink(missing_ok=True)


def save(results: dict) -> None:
    GOLDEN.mkdir(exist_ok=True)
    for part in ("index", "reads", "writes"):
        (GOLDEN / f"{part}.json").write_text(json.dumps(results[part], ensure_ascii=False, indent=1, sort_keys=True) + "\n")


def load() -> dict:
    return {part: json.loads((GOLDEN / f"{part}.json").read_text()) for part in ("index", "reads", "writes")}


def main() -> int:
    update = "--update" in sys.argv
    build_library()
    try:
        got = run_go()
    finally:
        shutil.rmtree(LIB, ignore_errors=True)
    failures = got["revalidation"] + write_checks(got["writes"])
    if update:
        for line in failures:
            print("✗ " + line)
        if failures:
            print("not updating the goldens while these fail")
            return 1
        save(got)
        print(f"goldens rewritten from the Go server ({len(got['reads'])} reads, {len(got['writes']['answers'])} writes): review the diff")
        return 0
    want = load()
    failures += compare_index(want["index"], got["index"])
    checks = requests()
    if len(want["reads"]) != len(checks):
        failures.append(f"{len(want['reads'])} reads recorded but {len(checks)} asked: record again (--update)")
    for (url, headers, opts), a, b in zip(checks, want["reads"], got["reads"]):
        failures += compare_answers(f"GET {urllib.parse.unquote(url)} {headers or ''}".rstrip(), a["answer"], b["answer"],
                                    opts.get("random_in"))
    failures += compare_writes(want["writes"], got["writes"])
    for line in failures:
        print("✗ " + line.rstrip().replace("\n", "\n   "))
    print(f"index tables, {len(checks)} reads and {len(got['writes']['answers'])} writes compared, {len(failures)} difference(s)")
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
