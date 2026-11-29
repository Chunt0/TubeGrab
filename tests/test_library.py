"""Library paths (the app is reachable from the internet: nothing outside the
library may be served), collection names, captions, lyrics."""
import os

import pytest

from tubegrab import config, files, lyrics, meta, transcripts
from conftest import add_file

REAL_LRCLIB = lyrics._lrclib   # (conftest swaps it for an offline fake)


# ---------------------------------------------------------------- path safety

@pytest.mark.parametrize("name", [
    "", "/etc/passwd", "../outside.mp4", "Music/../../outside.mp4", "Music/./a.mp4", "Music//a.mp4",
    ".meta/index.json", "Music/.hidden/a.m4a", "Music\\a.m4a", "Videos/",
])
def test_safe_path_refuses(name):
    assert files._safe_path(name) is None


def test_safe_path_finds_library_files(lib):
    add_file("Videos/Uni/Week 1.mp4")
    assert files._safe_path("Videos/Uni/Week 1.mp4") == lib / "Videos/Uni/Week 1.mp4"
    assert files._safe_path("Videos/Uni/Missing.mp4") is None
    assert files._safe_path("Videos/Uni") is None                     # a folder, asked for as a file
    assert files._safe_path("Videos/Uni", dir_ok=True) == lib / "Videos/Uni"


def test_safe_path_refuses_symlinks_out_of_the_library(lib, tmp_path):
    secret = tmp_path / "secret.mp4"
    secret.write_text("x")
    (lib / "Videos").mkdir()
    os.symlink(secret, lib / "Videos/link.mp4")
    os.symlink(tmp_path, lib / "Videos/linkdir")
    assert files._safe_path("Videos/link.mp4") is None
    assert files._safe_path("Videos/linkdir", dir_ok=True) is None


def test_safe_path_refuses_the_library_root():
    assert files._safe_path("Music/..", dir_ok=True) is None


@pytest.mark.parametrize("url", [
    "/media/..%2F..%2Fetc%2Fpasswd", "/media/.meta/index.json", "/thumb/..%2Fsecret",
    "/api/watch/..%2F..%2Fetc%2Fpasswd",
])
def test_routes_refuse_paths_outside_the_library(client, url):
    r = client.get(url)
    assert r.status_code in (400, 404)
    assert b"root:" not in r.data


def test_media_serves_a_library_file(client):
    path = add_file("Videos/Uni/Week 1.mp4")
    path.write_bytes(b"0123456789")
    r = client.get("/media/Videos/Uni/Week%201.mp4", headers={"Range": "bytes=2-5"})
    assert r.status_code == 206
    assert r.data == b"2345"


# ---------------------------------------------------------------- names

@pytest.mark.parametrize("name, want", [
    ("Music/Primus/Frizzle Fry (1990)/03 - Too Many Puppies.m4a", "Too Many Puppies"),
    ("Videos/Uni/Old Name [dQw4w9WgXcQ].mp4", "Old Name"),
    ("Playlists/Course/012 - Week 12.mp4", "Week 12"),
    ("Videos/Uni/1999 - A year.mp4", "1999 - A year"),
])
def test_display_title(name, want):
    assert files._display_title(name) == want


@pytest.mark.parametrize("key, kind, title, extra", [
    ("Music/Primus/Frizzle Fry (1990)", "album", "Frizzle Fry", {"artist": "Primus", "year": "1990"}),
    ("Music/Primus/Live", "album", "Live", {"year": None}),
    ("Music/Primus/Singles", "singles", "Singles", {"artist": "Primus"}),
    ("Videos/Uni", "channel", "Uni", {"section": "Videos"}),
    ("Playlists/Course - Bass", "playlist", "Course - Bass", {"section": "Playlists"}),
    ("Other/Stuff", "folder", "Stuff", {"section": "Other"}),
])
def test_collection_info(key, kind, title, extra):
    c = files._collection_info(key)
    assert (c["kind"], c["title"]) == (kind, title)
    for k, v in extra.items():
        assert c[k] == v


def test_unique_avoids_another_videos_file(lib):
    add_file("Videos/Uni/Intro.mp4", "aaaaaaaaaaa")
    assert meta._unique("Videos/Uni/Intro", ".mp4", "aaaaaaaaaaa") == "Videos/Uni/Intro"     # its own file
    assert meta._unique("Videos/Uni/Intro", ".mp4", "bbbbbbbbbbb") == "Videos/Uni/Intro (2)"
    assert meta._unique("Videos/Uni/Intro", ".m4a", "bbbbbbbbbbb") == "Videos/Uni/Intro"     # audio beside video is fine


def test_clean_chapters():
    assert files._clean_chapters({"title": "T", "chapters": [{"title": "T", "start_time": 0}]}) is None
    assert files._clean_chapters({"title": "T", "chapters": [{"title": "T", "start_time": 0},
                                                          {"title": "T", "start_time": 9}]}) is None
    assert files._clean_chapters({"title": "T", "chapters": [{"title": "Intro", "start_time": 0},
                                                          {"title": "Part 1", "start_time": 61.234}]}) == [
        {"start": 0, "title": "Intro"}, {"start": 61.23, "title": "Part 1"}]


# ---------------------------------------------------------------- captions, lyrics

def test_ts():
    assert transcripts._ts("01:02:03.500") == 3723.5
    assert transcripts._ts("02:03,250") == 123.25
    assert transcripts._ts("nonsense") == 0.0


VTT = """WEBVTT
Kind: captions
Language: en

00:00:01.000 --> 00:00:03.000 align:start position:0%
hello<00:00:01.500><c> there</c>

00:00:03.000 --> 00:00:03.010
hello there

00:00:03.010 --> 00:00:05.000
hello there
general &amp; friends

00:00:20.000 --> 00:00:22.000
much later
"""


def test_parse_vtt_collapses_rolling_captions():
    assert transcripts._parse_vtt(VTT) == [
        {"start": 1.0, "end": 3.01, "text": "hello there"},
        {"start": 3.01, "end": 11.01, "text": "general & friends"},   # lasts until the next line, max 8 s
        {"start": 20.0, "end": 22.0, "text": "much later"},
    ]


def test_parse_lrc():
    text = "[ar:Primus]\n[00:01.50]First line\n[00:04.00][01:00.00]Chorus\n[00:06.00]\n[00:08.25]Last"
    assert lyrics._parse_lrc(text) == [
        {"start": 1.5, "end": 4.0, "text": "First line"},
        {"start": 4.0, "end": 6.0, "text": "Chorus"},
        {"start": 8.25, "end": 60.0, "text": "Last"},
        {"start": 60.0, "end": 66.0, "text": "Chorus"},
    ]


def test_lyrics_lookup_it_wont_answer_is_no_lyrics_not_offline(lib, monkeypatch):
    """LRCLIB answers 400 to some queries (a 63-minute mix): that song has no
    lyrics; the backfill must go on to the next one instead of stopping."""
    import io
    import urllib.error
    import urllib.request
    monkeypatch.setattr(lyrics, "_lrclib", REAL_LRCLIB)
    monkeypatch.setattr(lyrics, "_lrclib_last", 0.0)
    asked = []

    def urlopen(req, timeout=None):
        asked.append(req.full_url)
        if "/get?" in req.full_url:
            raise urllib.error.HTTPError(req.full_url, 400, "Bad Request", {}, io.BytesIO(b""))
        return io.BytesIO(b"[]")

    monkeypatch.setattr(urllib.request, "urlopen", urlopen)
    monkeypatch.setattr("time.sleep", lambda s: None)   # (the 1.5 s between requests)
    add_file("Music/Techno Llama/Singles/Mix.m4a", "mix00000001", title="Mix", artist="Techno Llama", duration=3801)
    add_file("Music/Techno Llama/Singles/Song.m4a", "song0000001", title="Song", artist="Techno Llama", duration=200)
    lyrics.backfill_lyrics()
    assert (config.META_DIR / "mix00000001.nolyrics").exists()
    assert (config.META_DIR / "song0000001.nolyrics").exists()   # the backfill went on
    assert len(asked) == 4   # get + search for each


def test_each_threads_index_connection_shares_one_page_cache(lib):
    # One connection per server thread: a private 16 MB page cache each held a copy
    # of the whole index per thread, 600 MB on the NAS. They read through a shared
    # memory map instead and keep only a small private cache.
    import threading
    from tubegrab import db
    seen = []
    def look():
        con = db._db()
        seen.append((con.execute("PRAGMA cache_size").fetchone()[0], con.execute("PRAGMA mmap_size").fetchone()[0]))
    ts = [threading.Thread(target=look) for _ in range(3)]
    for t in ts:
        t.start()
    for t in ts:
        t.join()
    assert len(seen) == 3
    for cache, mmap in seen:
        assert -2000 <= cache < 0          # at most 2 MB of private pages
        assert mmap >= 64 * 1024 * 1024    # the rest comes from the shared map
