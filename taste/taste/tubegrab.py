"""The TubeGrab API, as this side needs it: songs, marks, plays, playlists, change events."""

import json
import time
import urllib.error
import urllib.parse
import urllib.request
from typing import Iterator

from .config import SERVER


class TubeGrabError(RuntimeError):
    pass


def call(path: str, body=None, method: str | None = None, timeout: float = 60):
    req = urllib.request.Request(SERVER + path, data=None if body is None else json.dumps(body).encode(),
                                 headers={"Content-Type": "application/json"},
                                 method=method or ("GET" if body is None else "POST"))
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            return json.loads(r.read() or b"{}")
    except urllib.error.HTTPError as e:
        try:
            msg = json.loads(e.read()).get("error")
        except ValueError:
            msg = None
        raise TubeGrabError(f"{msg or f'HTTP {e.code}'} ({path})") from e
    except (urllib.error.URLError, OSError) as e:
        raise TubeGrabError(f"can't reach {SERVER}: {getattr(e, 'reason', e)}") from e


def ref_of(f: dict) -> str:
    """The id TubeGrab's favorites and dislikes use for a song."""
    return f"{f['id']}:{f['kind']}" if f.get("id") else f"path:{f['name']}"


# Only audio is ever listened to: a video moved into Music stays out of the index.
MUSIC = "section=Music&kind=audio"


def songs() -> list[dict]:
    """Every audio file in the Music section, with plays and the fields the index needs."""
    out, offset = [], 0
    while True:
        page = call(f"/api/files?{MUSIC}&sort=artist&limit=2000&offset={offset}")
        out += [f for f in page["files"] if f.get("kind") == "audio"]   # even if a server ignored kind=
        offset += len(page["files"])
        if not page["files"] or offset >= page["total"]:
            break
    for f in out:
        f["ref"] = ref_of(f)
    return out


def album_genres() -> dict[str, set]:
    """{collection key: MusicBrainz genres} for the Music folders that have them."""
    lib = call("/api/library")
    return {c["key"]: set(c.get("genres") or []) for c in lib["collections"] if c.get("section") == "Music"}


def marks() -> dict:
    """{"fav": {...}, "dislike": {...}}, each {artists, albums, songs}."""
    return {"fav": call("/api/favorites"), "dislike": call("/api/dislikes")}


def media_url(name: str) -> str:
    return f"{SERVER}/media/{urllib.parse.quote(name)}"


def download(name: str, dest, timeout: float = 120) -> None:
    with urllib.request.urlopen(media_url(name), timeout=timeout) as r, open(dest, "wb") as out:
        while chunk := r.read(1 << 20):
            out.write(chunk)


def create_playlist(title: str, names: list[str], description: str = "") -> dict:
    return call("/api/playlists", {"title": title, "description": description, "items": names})["playlist"]


def replace_playlist(pid: str, names: list[str]) -> dict:
    return call(f"/api/playlists/{pid}", {"items": names}, "PATCH")["playlist"]


def playlists() -> list[dict]:
    return call("/api/playlists")["playlists"]


def events(stop=lambda: False) -> Iterator[tuple[str, object]]:
    """TubeGrab's server-sent events ("lib" version bumps, "jobs" status), forever,
    reconnecting with a pause when the server goes away (deploys)."""
    while not stop():
        try:
            with urllib.request.urlopen(SERVER + "/api/events", timeout=90) as r:
                kind = None
                for raw in r:
                    if stop():
                        return
                    line = raw.decode("utf-8", "replace").rstrip("\n")
                    if line.startswith("event:"):
                        kind = line[6:].strip()
                    elif line.startswith("data:") and kind:
                        try:
                            yield kind, json.loads(line[5:])
                        except ValueError:
                            pass
                    elif not line:
                        kind = None
        except (OSError, urllib.error.URLError):
            pass
        for _ in range(30):
            if stop():
                return
            time.sleep(1)


def plays() -> dict[str, int]:
    """{ref: plays} for every played song (most played first, so this stops early)."""
    out, offset = {}, 0
    while True:
        page = call(f"/api/files?{MUSIC}&sort=plays&limit=500&offset={offset}")
        for f in page["files"]:
            if f.get("kind") != "audio":
                continue
            if not f.get("plays"):
                return out
            out[ref_of(f)] = f["plays"]
        offset += len(page["files"])
        if not page["files"] or offset >= page["total"]:
            return out


def newest() -> tuple[int, float]:
    """(songs, newest file's mtime): a cheap "did anything arrive or go?" check."""
    page = call(f"/api/files?{MUSIC}&sort=new&limit=1")
    return page["total"], (page["files"][0]["mtime"] if page["files"] else 0.0)
