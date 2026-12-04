"""Moving files and whole collections between Music and the video side.

Audio downloads land in Music; the odd lecture grabbed as audio can be moved
to the video side (and a video, or a whole collection, the other way). Files
you moved are marked "placed" in their metadata so tidying never moves them back."""

import re
import shutil
from pathlib import Path

from .config import AUDIO_EXTS, DOWNLOAD_DIR, FOLDERS_FILE, INDEX_PREFIX_RE, MEDIA_EXTS, _meta_lock, SINGLES, _tidy_lock
from .meta import (
    _folders, _forget_gone_folders, _index_move, _meta_for, _prune_empty_dirs, _read_json, _rel, _retag, _unique,
    _video_id, _write_json, _write_meta,
)
from .naming import _album_folder, _artist_dir, _clean, _clean_channel, _local_title, _track_title
from .files import _collection_info, _display_title, _safe_path
from .lyrics import _fetch_lyrics_bg
from .albums import _album_cover, ALBUMS_FILE, _albums_lock, _guess_album, _identify_album



def _move_file(path: Path, rel_noext: str, extra: dict, tags: dict | None = None) -> str:
    """Move one library file to `rel_noext` (+ its extension); returns its new name."""
    vid = _video_id(path)
    rel = _unique(rel_noext, path.suffix.lower(), vid)
    dest = DOWNLOAD_DIR / (rel + path.suffix)
    if dest != path:
        old = _rel(path)
        dest.parent.mkdir(parents=True, exist_ok=True)
        shutil.move(str(path), str(dest))
        _prune_empty_dirs(path.parent)
        _index_move(old, _rel(dest))
    if vid:
        _write_meta({"id": vid}, {**extra, "placed": "user"})
    if tags:
        _retag(dest, tags)
    return _rel(dest)


def _channel_of(meta: dict) -> str:
    return (_clean_channel(meta.get("uploader") or meta.get("channel"))
            or meta.get("album_artist") or meta.get("artist") or "Unknown")


def _to_videos(path: Path, folder: str | None = None, idx: int | None = None) -> str:
    """Videos/<Channel>/<Title>, or into the playlist folder `folder` at position `idx`."""
    meta = _meta_for(_video_id(path))
    title = _clean(meta.get("title") or meta.get("track") or _display_title(path.name))
    if folder:
        return _move_file(path, f"{folder}/{int(idx):03d} - {title}" if idx else f"{folder}/{title}", {"section": "Playlists"})
    return _move_file(path, f"Videos/{_clean(_channel_of(meta))}/{title}", {"section": "Videos"})


def _to_music_single(path: Path) -> str:
    meta = _meta_for(_video_id(path))
    artist = meta.get("album_artist") or meta.get("artist") or _channel_of(meta)
    adir = _artist_dir(artist)
    title = meta.get("track") or _track_title(meta.get("title") or _display_title(path.name), artist)
    if meta.get("album") and meta.get("track_number"):   # was on an album: back into its slot
        adir, folder, year = _album_folder(artist, meta["album"], meta.get("release_year"), None)
        no = int(meta["track_number"])
        name = _move_file(path, f"Music/{adir}/{folder}/{no:02d} - {_clean(title)}",
                          {"section": "Music", "album_artist": adir, "track": title, "release_year": year},
                          {"title": title, "artist": artist, "albumartist": adir, "album": meta["album"],
                           "tracknumber": no, "date": year})
    else:
        name = _move_file(path, f"Music/{adir}/{SINGLES}/{_clean(title)}",
                          {"section": "Music", "album_artist": adir, "track": title},
                          {"title": title, "artist": artist, "albumartist": adir})
    if path.suffix.lower() in AUDIO_EXTS:
        _fetch_lyrics_bg(DOWNLOAD_DIR / name)
    return name


def _media_in(folder: Path) -> list[Path]:
    return sorted(p for p in folder.iterdir() if p.is_file() and p.suffix.lower() in MEDIA_EXTS)


def _position(path: Path) -> int | None:
    m = INDEX_PREFIX_RE.match(path.name)
    return int(m.group(1)) if m else _meta_for(_video_id(path)).get("track_number")


def _playlist_to_album(src: Path, key: str) -> str:
    """A downloaded playlist (or folder) → Music/Artist/Album: the real album when
    MusicBrainz recognises it (_identify_album), else named after the playlist."""
    files = sorted(_media_in(src), key=lambda p: (_position(p) or 10**6, p.name))
    metas = [(p, _meta_for(_video_id(p))) for p in files]
    entries = [{"id": m["id"], "title": m.get("title")} for _, m in metas if m.get("id")]
    pl_ids = {m.get("playlist_id") for _, m in metas if m.get("playlist_id")}
    title = _folders().get(key, {}).get("title") or src.name
    album = None
    if len(pl_ids) == 1:
        pl = pl_ids.pop()
        with _albums_lock:   # you said it's music: ask again even if it didn't look like an album
            cache = _read_json(ALBUMS_FILE, {})
            if cache.get(pl, {}).get("none"):
                cache.pop(pl)
                _write_json(ALBUMS_FILE, cache)
        album = _identify_album(pl, title, entries)
    if not album:
        g = _guess_album(title, entries) or {}
        counts: dict[str, int] = {}
        for _, m in metas:
            counts[_channel_of(m)] = counts.get(_channel_of(m), 0) + 1
        artist = g.get("artist") or max(counts, key=counts.get, default="Unknown")
        album = {"artist": artist, "album": g.get("album") or title, "year": g.get("year"), "tracks": {},
                 "guess_artist": artist, "guess_album": g.get("album") or title}
    adir, folder, year = _album_folder(album["artist"], album["album"], album.get("year"), None)
    new_key = f"Music/{adir}/{folder}"
    for n, (p, m) in enumerate(metas, 1):
        t = album["tracks"].get(m.get("id")) or {
            "no": None if album.get("mbid") else (_position(p) or n),
            "title": m.get("track") or _local_title(m.get("title") or _display_title(p.name),
                                                     album.get("guess_artist"), album.get("guess_album"))}
        no = t.get("no")
        name = _move_file(p, f"{new_key}/{int(no):02d} - {_clean(t['title'])}" if no else f"{new_key}/{_clean(t['title'])}",
                          {"section": "Music", "album_artist": adir, "album": album["album"],
                           "track_number": no, "track": t["title"], "release_year": year},
                          {"title": t["title"], "artist": adir, "albumartist": adir, "album": album["album"],
                           "tracknumber": no, "date": year})
        if p.suffix.lower() in AUDIO_EXTS:
            _fetch_lyrics_bg(DOWNLOAD_DIR / name)
    _carry_folder(key, new_key, album["album"])
    if album.get("mbid"):
        _album_cover(new_key, album)
    return new_key


def _carry_folder(old: str, new: str, title: str | None) -> None:
    """A collection moved whole keeps its record (link, chosen cover) under the new folder."""
    with _meta_lock:
        folders = _folders()
        entry = folders.pop(old, None) or {}
        if entry.get("cover") or entry.get("cover_file") or entry.get("url"):
            target = folders.setdefault(new, {})
            for k in ("url", "cover", "cover_file"):
                if entry.get(k) and not target.get(k):
                    target[k] = entry[k]
            if title:
                target.setdefault("title", title)
        _write_json(FOLDERS_FILE, folders)


# -- what the server asks for (tubegrab.tools): (status, answer)

def move(data: dict) -> tuple[int, dict]:
    """Move a file (`name`) or a whole collection (`key`) to Music or to the video side."""
    to = data.get("to")
    if to not in ("Music", "Videos"):
        return 400, {"error": "Move it to Music or Videos."}
    with _tidy_lock:
        if data.get("name"):
            path = _safe_path(data["name"]) if isinstance(data["name"], str) else None
            if path is None:
                return 404, {"error": "File not found."}
            if (_rel(path).split("/")[0] == "Music") == (to == "Music"):
                return 200, {"name": _rel(path)}
            name = _to_music_single(path) if to == "Music" else _to_videos(path)
            _forget_gone_folders()
            return 200, {"name": name}

        key = data.get("key")
        src = _safe_path(key, dir_ok=True) if isinstance(key, str) and key else None
        if src is None:
            return 404, {"error": "Collection not found."}
        key = _rel(src)
        c = _collection_info(key)
        if c["kind"] not in ("album", "singles", "channel", "playlist"):
            return 400, {"error": "That folder can't be moved."}
        if (c["section"] == "Music") == (to == "Music"):
            return 200, {"key": key}
        files = _media_in(src)
        if c["kind"] == "album":   # → a playlist folder, in album order
            base = folder = f"Playlists/{_clean(c['title'])}"
            n = 2
            while (DOWNLOAD_DIR / folder).exists():
                folder, n = f"{base} ({n})", n + 1
            for n, p in enumerate(sorted(files, key=lambda p: (_position(p) or 10**6, p.name)), 1):
                _to_videos(p, folder, _position(p) or n)
            _carry_folder(key, folder, c["title"])
            new_key = folder
        elif c["kind"] == "singles":
            new_key = None
            for p in files:
                new_key = Path(_to_videos(p)).parent.as_posix()
        elif c["kind"] == "channel":
            new_key = None
            for p in files:
                new_key = Path(_to_music_single(p)).parent.as_posix()
        else:
            new_key = _playlist_to_album(src, key)
        _prune_empty_dirs(src)
        _forget_gone_folders()
        return 200, {"key": new_key}


def edit(data: dict) -> tuple[int, dict]:
    """Fix a collection YouTube got wrong: rename/move its folder (and, for
    music, rewrite artist/album/year tags)."""
    key = data.get("key")
    src = _safe_path(key, dir_ok=True) if isinstance(key, str) and key else None
    if src is None:
        return 404, {"error": "Collection not found."}
    key = _rel(src)
    c = _collection_info(key)
    title = str(data.get("title") or "").strip()
    artist = str(data.get("artist") or "").strip()
    year = str(data.get("year") or "").strip()
    if year and not re.fullmatch(r"\d{4}", year):
        return 400, {"error": "Year must be four digits."}

    if c["section"] == "Music":
        artist = artist or c["artist"]
        if c["kind"] == "singles":
            folder, title = SINGLES, None
        else:
            title = title or c["title"]
            folder = f"{_clean(title)} ({year})" if year else _clean(title)
        new_key = f"Music/{_clean(artist)}/{folder}"
    else:
        if not title:
            return 400, {"error": "A name is required."}
        new_key = f"{'/'.join(key.split('/')[:-1])}/{_clean(title)}"

    dest = DOWNLOAD_DIR / new_key
    with _meta_lock:
        if new_key != key:
            if dest.exists():
                # merge into an existing folder (e.g. fixing a misspelt artist)
                for p in list(src.iterdir()):
                    if (dest / p.name).exists():
                        return 409, {"error": f"“{new_key}/{p.name}” already exists."}
                for p in list(src.iterdir()):
                    shutil.move(str(p), str(dest / p.name))
                _prune_empty_dirs(src)
            else:
                dest.parent.mkdir(parents=True, exist_ok=True)
                shutil.move(str(src), str(dest))
                _prune_empty_dirs(src.parent)
            _index_move(key, new_key)
        folders = _folders()
        entry = folders.pop(key, {})
        if title:
            entry["title"] = title
        if entry:
            folders[new_key] = entry
        _write_json(FOLDERS_FILE, folders)

    if c["section"] == "Music":
        tags = {"artist": artist, "albumartist": artist, "album": title, "date": year or None}
        for p in dest.iterdir():
            if p.is_file() and p.suffix.lower() in AUDIO_EXTS:
                _retag(p, tags)
                vid = _video_id(p)
                if vid:
                    _write_meta({"id": vid}, {"artist": artist, "album_artist": artist,
                                              "album": title, "release_year": year or None})
    return 200, {"ok": True, "key": new_key}
