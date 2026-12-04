"""Library paths (the helpers never touch anything outside the library),
collection names, lyrics."""
import os

import pytest

from tubegrab import config, files, lyrics, meta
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


# ---------------------------------------------------------------- lyrics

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
