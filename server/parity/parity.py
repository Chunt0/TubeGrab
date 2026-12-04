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
    a1 = song("Music/Björk/Post (1995)/01 - Army of Me.m4a", "Army of Me", "Björk", "Post", 1)
    a2 = song("Music/Björk/Post (1995)/02 - Hyper-ballad.m4a", "Hyper-ballad", "Björk", "Post", 2)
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
    v1 = video("Videos/Music Theory/Bass Clef Basics.mp4")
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
    "progress": ("*", "ref"), "plays": ("*", "ref"),
}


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
                    if x[k] != y.get(k) or type(x[k]) is not type(y.get(k)):
                        what = x.get("name") or x.get("key") or x.get("path") or x.get("ref") or x.get("rowid")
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
           "TUBEGRAB_HOST": "127.0.0.1"}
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
        print(f"index tables and {len(checks)} requests compared, {failures} difference(s)")
    finally:
        proc.kill()
        shutil.rmtree(LIB, ignore_errors=True)
        (LIB.parent / f"{LIB.name}-server").unlink(missing_ok=True)
    return 1 if failures else 0


if __name__ == "__main__":
    sys.exit(main())
