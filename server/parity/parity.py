#!/usr/bin/env python3
"""Parity: the Go server must answer as the Python one does.

Builds a small library of real media (tagged songs with and without cover art,
videos with captions and chapters, lyrics, playlists, favorites, progress),
indexes it with the Python code, then sends the same requests to the Flask app
and to the Go server and compares status, the headers clients rely on, and the
bodies (JSON parsed, everything else byte for byte).

    .venv/bin/python server/parity/parity.py      (from the repository; needs Go and ffmpeg)

Exits 1 on any difference. Only routes the Go server has are compared: list
them in ROUTES_PORTED as they are ported.
"""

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

ROOT = Path(__file__).resolve().parents[2]
FAKE_PYTHON = Path(__file__).resolve().parent / "fake_python"
GO = shutil.which("go") or str(Path.home() / ".local/go/bin/go")
LIB = Path(tempfile.mkdtemp(prefix="tubegrab-parity-"))
os.environ["TUBEGRAB_DOWNLOADS"] = str(LIB)
sys.path.insert(0, str(ROOT))


def ffmpeg(*args: str) -> None:
    subprocess.run(["ffmpeg", "-hide_banner", "-loglevel", "error", "-y", *args], check=True)


def song(rel: str, title: str, artist: str, album: str, track: int, cover: Path | None = None) -> Path:
    out = LIB / rel
    out.parent.mkdir(parents=True, exist_ok=True)
    args = ["-f", "lavfi", "-i", f"sine=frequency={220 + 40 * track}:duration=3"]
    if cover:
        args += ["-i", str(cover), "-map", "0", "-map", "1", "-c:v", "mjpeg", "-disposition:v", "attached_pic"]
    ffmpeg(*args, "-c:a", "aac", "-b:a", "64k", "-metadata", f"title={title}", "-metadata", f"artist={artist}",
           "-metadata", f"album={album}", "-metadata", f"track={track}", str(out))
    return out


def video(rel: str, colour: str = "testsrc") -> Path:
    out = LIB / rel
    out.parent.mkdir(parents=True, exist_ok=True)
    ffmpeg("-f", "lavfi", "-i", f"{colour}=size=320x180:rate=10:duration=3", "-f", "lavfi", "-i", "sine=duration=3",
           "-c:v", "libx264", "-pix_fmt", "yuv420p", "-c:a", "aac", "-shortest", str(out))
    return out


def picture(path: Path, size: str, noise: bool = False) -> Path:
    path.parent.mkdir(parents=True, exist_ok=True)
    src = "nullsrc" if noise else "color=c=teal:"
    vf = ["-vf", "geq=random(1)*255:128:128"] if noise else []
    ffmpeg("-f", "lavfi", "-i", f"{src}{'=' if noise else ''}s={size}", "-frames:v", "1", *vf, "-q:v", "2", str(path))
    return path


def build_library() -> dict:
    from tubegrab import meta
    m = LIB / ".meta"
    m.mkdir(parents=True, exist_ok=True)
    # songs: an album with YouTube thumbnails (one big enough to get a grid-sized copy)
    song("Music/Björk/Post (1995)/01 - Army of Me.m4a", "Army of Me", "Björk", "Post", 1)
    song("Music/Björk/Post (1995)/02 - Hyper-ballad.m4a", "Hyper-ballad", "Björk", "Post", 2)
    meta._index_set("bjork000001", "audio", "Music/Björk/Post (1995)/01 - Army of Me.m4a")
    meta._index_set("bjork000002", "audio", "Music/Björk/Post (1995)/02 - Hyper-ballad.m4a")
    for vid, t, n in (("bjork000001", "Army of Me", 1), ("bjork000002", "Hyper-ballad", 2)):
        meta._write_meta({"id": vid, "title": t, "artist": "Björk", "album": "Post", "duration": 3},
                         {"section": "Music", "album_artist": "Björk", "album": "Post", "release_year": "1995",
                          "track_number": n, "track": t})
    picture(m / "bjork000001.jpg", "1280x720", noise=True)   # > 30 KB: served grid-sized
    picture(m / "bjork000002.jpg", "64x64")
    # an album with art embedded in the files and a cover you uploaded; synced lyrics
    art = picture(LIB / "art.jpg", "300x300")
    song("Music/AC-DC/Back in Black (1980)/01 - Hells Bells.m4a", "Hells Bells", "AC/DC", "Back in Black", 1, cover=art)
    song("Music/AC-DC/Back in Black (1980)/02 - Shoot to Thrill.m4a", "Shoot to Thrill", "AC/DC", "Back in Black", 2, cover=art)
    art.unlink()
    meta._index_set("acdc0000001", "audio", "Music/AC-DC/Back in Black (1980)/01 - Hells Bells.m4a")
    meta._write_meta({"id": "acdc0000001", "title": "Hells Bells", "artist": "AC/DC"}, {"section": "Music"})
    (m / "acdc0000001.lrc").write_text("[00:00.50] Im a rolling thunder\n[00:01.25]\n[00:02.00][00:02.75] a pouring rain\n")
    picture(m / "covers" / "0123456789.jpg", "400x400")
    # a single without art or id; plain lyrics on another
    song("Music/Primus/Singles/Tommy the Cat.m4a", "Tommy the Cat", "Primus", "", 1)
    song("Music/Primus/Singles/Jerry Was a Race Car Driver [prim0000001].m4a", "Jerry", "Primus", "", 2)
    (m / "prim0000001.lyrics.txt").write_text("Jerry was a race car driver\nHe'd go 100 miles an hour\n")
    # videos: one with captions, chapters and a thumbnail; one without (a poster frame); a legacy name
    video("Videos/Music Theory/Bass Clef Basics.mp4")
    meta._index_set("vid00000001", "video", "Videos/Music Theory/Bass Clef Basics.mp4")
    meta._write_meta({"id": "vid00000001", "title": "Bass Clef Basics", "uploader": "Music Theory",
                      "upload_date": "20240105", "webpage_url": "https://www.youtube.com/watch?v=vid00000001",
                      "chapters": [{"start_time": 0, "title": "Intro"}, {"start_time": 1.5, "title": "Lines"}]},
                     {"section": "Videos", "extras": 1})
    picture(m / "vid00000001.jpg", "320x180")
    (m / "vid00000001.en.vtt").write_text(
        "WEBVTT\n\n00:00:00.000 --> 00:00:01.125\ntoday we talk about the bass clef\n\n"
        "00:00:01.125 --> 00:00:01.130\ntoday we talk about the bass clef\n\n"
        "00:00:01.130 --> 00:00:02.500\ntoday we talk about the bass clef\n<c>its lines</c> are G B D F &amp; A\n\n"
        "00:00:02.500 --> 00:00:03.000\nthe bass clef again\n")
    video("Videos/Music Theory/Treble Clef.mp4", "smptebars")
    video("Videos/Legacy/Old Upload [abcdefghijk].mp4", "rgbtestsrc")
    video("Playlists/Road Trip/001 - Leaving.mp4", "testsrc2")
    (LIB / "Playlists/Road Trip/002 - Arriving.mp4").write_bytes((LIB / "Playlists/Road Trip/001 - Leaving.mp4").read_bytes())
    # folders, playlists, marks, progress, plays
    meta._write_json(meta.FOLDERS_FILE, {
        "Music/AC-DC/Back in Black (1980)": {"title": "Back in Black", "cover_file": "0123456789.jpg", "fav": True},
        "Music/Björk/Post (1995)": {"url": "https://example.com/post", "dislike": True},
        "Videos/Music Theory": {"title": "Music Theory", "cover": "vid00000001"},
    })
    pls = {
        "aaaaaaaaaa": {"title": "Road", "description": "for the car", "notes": "## Notes\nloud", "created": "2026-11-01T00:00:00",
                       "updated": "2026-11-02T00:00:00", "cover": {"item": "vid00000001:video"},
                       "items": ["bjork000001:audio", "acdc0000001:audio", "vid00000001:video", "path:Music/Primus/Singles/Tommy the Cat.m4a",
                                 "gone0000001:audio", "bjork000002:audio"],
                       "song_notes": {"acdc0000001:audio": "the bell", "gone0000001:audio": "lost"}},
        "bbbbbbbbbb": {"title": "", "items": [], "cover": {"upload": "v1"}, "created": "2026-11-03T00:00:00", "updated": None},
        "cccccccccc": {"title": "Same time", "items": ["prim0000001:audio"], "cover": None, "created": "x", "updated": "2026-11-02T00:00:00"},
    }
    meta._write_json(meta.PLAYLISTS_FILE, pls)
    picture(m / "playlists" / "bbbbbbbbbb.jpg", "200x200")
    (m / "favorites.json").write_text(json.dumps(
        {"artists": ["Primus", "Björk"], "songs": ["acdc0000001:audio", "path:Music/Primus/Singles/Tommy the Cat.m4a"]}))
    (m / "dislikes.json").write_text(json.dumps({"artists": ["Nobody"], "songs": ["bjork000002:audio"]}))
    (m / "progress.json").write_text(json.dumps({"vid00000001:video": {"pos": 1.5, "watched": False},
                                                 "abcdefghijk:video": {"pos": 0, "watched": True}}))
    (m / "plays.json").write_text(json.dumps({"bjork000001:audio": {"n": 4, "last": "2026-11-20T10:00:00"},
                                              "acdc0000001:audio": {"n": 1, "last": "2026-11-21T10:00:00"}}))
    return {"pids": list(pls)}


def index_with_python():
    """What the Python server's indexer does, here and now (as tests/conftest.py)."""
    from tubegrab import albums, db, genres, images, index, lyrics
    def offline(*a, **k):
        raise OSError("network is off")
    albums._http_json = genres._http_json = lyrics._lrclib = offline
    db._db_init()
    index._indexer.walk = index._indexer.verify = True
    index._indexer.sync()
    index._indexer.ready.set()
    images._warm_thumbs()   # placeholder colours


def go_binary() -> Path:
    exe = LIB.parent / f"{LIB.name}-server"
    if not exe.exists():
        subprocess.run([GO, "build", "-o", str(exe), "./cmd/tubegrab"], cwd=ROOT / "server", check=True)
    return exe


INDEX_TABLES = {   # table → (columns, order): the Go indexer must build the same rows
    "files": ("*", "name"), "collections": ("key, section, updated, data", "key"), "dirs": ("*", "path"),
    "captions": ("rowid, text, name, start, i", "rowid"), "caption_state": ("*", "name"),
    "progress": ("*", "ref"), "plays": ("*", "ref"), "colors": ("*", "tv"),
}


def near_colour(a, b) -> bool:
    """Placeholder colours within 4 per channel: Python averages the original or
    its grid-sized copy, depending on which existed first (a noisy picture's two
    averages differ by a few levels)."""
    if not (isinstance(a, str) and isinstance(b, str) and len(a) == len(b) == 7):
        return a == b
    return all(abs(int(a[i:i + 2], 16) - int(b[i:i + 2], 16)) <= 4 for i in (1, 3, 5))


def compare_index() -> list[str]:
    """Index the same library with the Go indexer and compare its database with Python's."""
    import sqlite3
    go_db = LIB.parent / f"{LIB.name}-go.db"
    env = {**os.environ, "TUBEGRAB_DOWNLOADS": str(LIB), "TUBEGRAB_BASE": str(ROOT)}
    subprocess.run([str(go_binary()), "-index-to", str(go_db)], env=env, check=True)
    py, go = sqlite3.connect(LIB / ".meta" / "library.db"), sqlite3.connect(go_db)
    py.row_factory = go.row_factory = sqlite3.Row
    out = []
    try:
        for table, (cols, order) in INDEX_TABLES.items():
            a = [dict(r) for r in py.execute(f"SELECT {cols} FROM {table} ORDER BY {order}")]
            b = [dict(r) for r in go.execute(f"SELECT {cols} FROM {table} ORDER BY {order}")]
            if len(a) != len(b):
                out.append(f"index {table}: {len(a)} rows (Python) vs {len(b)} (Go)")
            for x, y in zip(a, b):
                for k in x:
                    if table == "colors" and k == "color" and near_colour(x[k], y.get(k)):
                        continue
                    if x[k] != y.get(k) or type(x[k]) is not type(y.get(k)):
                        what = x.get("name") or x.get("key") or x.get("path") or x.get("ref") or x.get("tv") or x.get("rowid")
                        out.append(f"index {table} {what!r} {k}: {x[k]!r} vs {y.get(k)!r}")
    finally:
        py.close(), go.close()
        for sfx in ("", "-wal", "-shm"):
            Path(str(go_db) + sfx).unlink(missing_ok=True)
    return out


def free_port() -> int:
    with socket.socket() as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def start_go() -> tuple[subprocess.Popen, str]:
    exe = go_binary()
    port = free_port()
    env = {**os.environ, "TUBEGRAB_BASE": str(ROOT), "TUBEGRAB_DOWNLOADS": str(LIB), "TUBEGRAB_PORT": str(port),
           "TUBEGRAB_HOST": "127.0.0.1", "TUBEGRAB_OFFLINE": "1", "TUBEGRAB_HOUSEKEEPING": "0",
           "TUBEGRAB_PYTHON": str(FAKE_PYTHON)}
    proc = subprocess.Popen([str(exe)], env=env, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
    base = f"http://127.0.0.1:{port}"
    for _ in range(100):
        try:
            urllib.request.urlopen(base + "/api/progress", timeout=1)
            return proc, base
        except (urllib.error.URLError, ConnectionError):
            time.sleep(0.05)
    proc.kill()
    raise SystemExit("the Go server didn't start: " + proc.stderr.read().decode())


class Answer:
    def __init__(self, status: int, headers: dict, body: bytes):
        self.status, self.headers, self.body = status, {k.lower(): v for k, v in headers.items()}, body

    def json(self):
        return json.loads(self.body)


def ask_python(client, url: str, headers: dict) -> Answer:
    r = client.get(url, headers=headers)
    return Answer(r.status_code, dict(r.headers), r.get_data())


def ask_go(base: str, url: str, headers: dict) -> Answer:
    req = urllib.request.Request(base + url, headers={"Accept-Encoding": "identity", **headers})
    try:
        with urllib.request.urlopen(req, timeout=30) as r:
            return Answer(r.status, dict(r.headers), r.read())
    except urllib.error.HTTPError as e:
        return Answer(e.code, dict(e.headers), e.read())


# Headers clients rely on. (ETag values and dates differ by design: each server
# hashes its own bytes; revalidation is checked separately.)
HEADERS = ("cache-control", "content-range", "accept-ranges", "content-disposition")
HEADERS_IF_NOT_JSON = ("content-length",)


def same_type(a: str, b: str) -> bool:
    return (a or "").split(";")[0].strip() == (b or "").split(";")[0].strip()


def compare(url: str, py: Answer, go: Answer, *, random_in: set | None = None) -> list[str]:
    out = []
    if py.status != go.status:
        return [f"status {py.status} (Python) vs {go.status} (Go)"]
    if py.status in (304, 416):
        pass
    elif not same_type(py.headers.get("content-type"), go.headers.get("content-type")):
        out.append(f"content-type {py.headers.get('content-type')!r} vs {go.headers.get('content-type')!r}")
    is_json = (py.headers.get("content-type") or "").startswith("application/json")
    for h in HEADERS + (() if is_json else HEADERS_IF_NOT_JSON):
        pv, gv = py.headers.get(h), go.headers.get(h)
        if h == "content-disposition" and pv and gv and pv.split(";")[0] == gv.split(";")[0]:
            continue   # (inline; the filename part only names the cached copy)
        if pv != gv:
            out.append(f"{h}: {pv!r} vs {gv!r}")
    if py.status == 416:
        return out
    if is_json:
        pj, gj = py.json(), go.json()
        if random_in is not None:
            if pj.get("name") not in random_in or gj.get("name") not in random_in:
                out.append(f"random pick outside {sorted(random_in)}: {pj} vs {gj}")
        elif pj != gj:
            out.append("JSON differs:\n" + json_diff(pj, gj))
    elif py.body != go.body:
        out.append(f"body differs ({len(py.body)} vs {len(go.body)} bytes)")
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


def requests(fixture: dict) -> list[tuple[str, dict, dict]]:
    """(url, headers, options) for every check."""
    q = lambda s: urllib.parse.quote(s, safe="/?=&")
    names = sorted(str(p.relative_to(LIB)) for p in LIB.rglob("*") if p.is_file() and ".meta" not in p.parts)
    album, singles = "Music/Björk/Post (1995)", "Music/Primus/Singles"
    out = [("/api/library", {}, {}), ("/api/progress", {}, {}), ("/api/favorites", {}, {}), ("/api/dislikes", {}, {}),
           ("/api/playlists", {}, {})]
    for pid in fixture["pids"] + ["dddddddddd", "nope"]:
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
        out.append((q(f"/thumb/{n}"), {}, {"go_first": True}))
        out.append((q(f"/thumb/{n}?own=1&v=2"), {}, {"go_first": True}))
        out.append((q(f"/thumb/{n}?full=1"), {}, {"go_first": True}))
        out.append((q(f"/media/{n}"), {}, {}))
    for pid in fixture["pids"]:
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


def revalidation(client, base) -> list[str]:
    """Each server's ETag, sent back to it, gets 304 and no body."""
    bad = []
    for url in ("/api/library", "/api/files?section=Music", "/api/playlists", "/api/favorites", "/api/progress"):
        for who, ask in (("Python", lambda u, h: ask_python(client, u, h)), ("Go", lambda u, h: ask_go(base, u, h))):
            first = ask(url, {})
            tag = first.headers.get("etag")
            again = ask(url, {"If-None-Match": tag or ""})
            if not tag or again.status != 304 or again.body:
                bad.append(f"{who} {url}: ETag {tag!r} gave {again.status} on revalidation")
    return bad


# ---------------------------------------------------------------- writes
# Each server starts from the same library (snapshot, restore): the same writes
# go to both, then their answers, the .meta files and a set of reads are
# compared, with times and new ids normalised.

ARMY = "Music/Björk/Post (1995)/01 - Army of Me.m4a"
HYPER = "Music/Björk/Post (1995)/02 - Hyper-ballad.m4a"
BELLS = "Music/AC-DC/Back in Black (1980)/01 - Hells Bells.m4a"
TOMMY = "Music/Primus/Singles/Tommy the Cat.m4a"
CLEF = "Videos/Music Theory/Bass Clef Basics.mp4"
OLD = "Videos/Legacy/Old Upload [abcdefghijk].mp4"


def jpeg_bytes() -> bytes:
    f = LIB.parent / f"{LIB.name}-upload.jpg"
    picture(f, "320x200")
    b = f.read_bytes()
    f.unlink()
    return b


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
        # downloads (a fake worker: server/parity/fake_python)
        ("POST", "/api/download", {"url": "https://youtu.be/first-song", "format": "1080p"}, {}),
        ("POST", "/api/download", {"url": "https://youtu.be/fail", "playlist": False}, {}),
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
    for method, url, payload, headers in write_steps():
        url = url.format(**{f"P{i}": v for i, v in enumerate(ids)}, **{f"J{i}": v for i, v in enumerate(jobs)})
        if method == "WAIT":   # until no download is queued or running
            for _ in range(300):
                listed = ask("GET", url, None, {}).json()["jobs"]
                if not any(j["status"] in ("queued", "downloading") for j in listed):
                    break
                time.sleep(0.05)
            continue
        a = ask(method, urllib.parse.quote(url, safe="/?=&"), payload, headers)
        answers.append((method, url, a))
        if method == "POST" and url == "/api/playlists" and a.status == 200:
            ids.append(a.json()["playlist"]["id"])
        if method == "POST" and url == "/api/download" and a.status == 200:
            jobs.append(a.json()["job"]["id"])
    ids += jobs   # (normalised like playlist ids: <P…>)
    reads = [(u, ask("GET", urllib.parse.quote(u.format(**{f"P{i}": v for i, v in enumerate(ids)}), safe="/?=&"), None, {}))
             for u in READS_AFTER]
    files = {f: json.loads((LIB / ".meta" / f).read_text()) if (LIB / ".meta" / f).exists() else None for f in META_FILES}
    return {"ids": ids, "answers": answers, "reads": reads, "files": files}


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


EXPECTED_5XX = {("POST", "/api/lyrics/" + TOMMY)}   # LRCLIB is offline here: 502


def compare_writes(py: dict, go: dict) -> list[str]:
    out = []
    for (method, url, a), (_, _, b) in zip(py["answers"], go["answers"]):
        for who, x in (("Python", a), ("Go", b)):   # agreeing on a failure is no pass
            if x.status >= 500 and (method, url) not in EXPECTED_5XX:
                out.append(f"{method} {url}: {who} failed with {x.status}: {x.body[:300]!r}")
        if a.status != b.status:
            out.append(f"{method} {url}: status {a.status} (Python) vs {b.status} (Go): {a.body[:200]!r} vs {b.body[:200]!r}")
        elif a.body and (a.headers.get("content-type") or "").startswith("application/json"):
            x, y = normalise(a.json(), py["ids"]), normalise(b.json(), go["ids"])
            if x != y:
                out.append(f"{method} {url}: JSON differs:\n" + json_diff(x, y))
        elif a.body != b.body:
            out.append(f"{method} {url}: body {a.body[:100]!r} vs {b.body[:100]!r}")
    for method, url, a in py["answers"]:   # the downloads really ran (agreeing on a broken worker is no pass)
        if url == "/api/jobs" and a.status == 200:
            got = sorted((j["url"], j["status"]) for j in a.json()["jobs"])
            want = [("HTTPS://youtu.be/refused", "error"), ("https://youtu.be/fail", "error"),
                    ("https://youtu.be/first-song", "complete")]
            if got != want:
                out.append(f"downloads ended {got}, expected {want}")
    for (url, a), (_, b) in zip(py["reads"], go["reads"]):
        x = normalise(a.json(), py["ids"]) if a.body else a.status
        y = normalise(b.json(), go["ids"]) if b.body else b.status
        if x != y:
            out.append(f"after the writes, GET {url} differs:\n" + (json_diff(x, y) if isinstance(x, dict) else f"  {x!r} vs {y!r}"))
    for f in META_FILES:
        x, y = normalise(py["files"][f], py["ids"]), normalise(go["files"][f], go["ids"])
        if x != y:
            out.append(f"after the writes, .meta/{f} differs:\n" + json_diff(x, y))
    return out


def write_parity(client) -> list[str]:
    snap = LIB.parent / f"{LIB.name}-snapshot"
    shutil.copytree(LIB, snap, copy_function=shutil.copy2)
    from tubegrab import index, jobs
    index._indexer.flush = lambda timeout=8: index._indexer.sync()   # (no indexer thread here)
    jobs.WORKER = [str(FAKE_PYTHON), "-m", "tubegrab.worker"]
    jobs._tidy_when_idle = lambda: None   # (tidying is Python's either way; the Go server's is off here too)
    index._indexer.kick = (lambda kick: lambda **ch: (kick(**ch), index._indexer.sync())[0])(index._indexer.kick)

    def ask_py(method, url, payload, headers):
        if isinstance(payload, dict) and "file" in payload:
            name, data = payload["file"]
            r = client.open(url, method=method, headers=headers, content_type="multipart/form-data",
                            data={**(payload.get("form") or {}), "file": (__import__("io").BytesIO(data), name)})
        elif payload is None:
            r = client.open(url, method=method, headers=headers)
        else:
            r = client.open(url, method=method, headers=headers, json=payload)
        return Answer(r.status_code, dict(r.headers), r.get_data())

    py = run_writes(ask_py)
    shutil.rmtree(LIB)
    shutil.copytree(snap, LIB, copy_function=shutil.copy2)
    shutil.rmtree(snap)
    proc, base = start_go()

    def ask_go_any(method, url, payload, headers):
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

    try:
        go = run_writes(ask_go_any)
    finally:
        proc.kill()
    return compare_writes(py, go)


def main() -> int:
    fixture = build_library()
    index_with_python()
    from tubegrab import server
    client = server.app.test_client()
    failures = 0
    for line in compare_index():
        failures += 1
        print("✗ " + line)
    proc, base = start_go()
    try:
        checks = requests(fixture)
        for url, headers, opts in checks:
            if opts.get("go_first"):   # the Python server then reuses the Go server's cached pictures
                go = ask_go(base, url, headers)
                py = ask_python(client, url, headers)
            else:
                py = ask_python(client, url, headers)
                go = ask_go(base, url, headers)
            diffs = compare(url, py, go, random_in=opts.get("random_in"))
            if diffs:
                failures += 1
                print(f"✗ GET {urllib.parse.unquote(url)} {headers or ''}")
                for d in diffs:
                    print("   " + d.rstrip().replace("\n", "\n   "))
        for line in revalidation(client, base):
            failures += 1
            print("✗ " + line)
        proc.kill()
        for line in write_parity(client):
            failures += 1
            print("✗ " + line.rstrip().replace("\n", "\n   "))
        print(f"index tables, {len(checks)} reads and {len(write_steps())} writes compared, {failures} difference(s)")
    finally:
        proc.kill()
        shutil.rmtree(LIB, ignore_errors=True)
        (LIB.parent / f"{LIB.name}-server").unlink(missing_ok=True)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
