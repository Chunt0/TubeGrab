"""Album and artist genres from MusicBrainz, for the albums the Go server's index lists."""
import json

from tubegrab import config, genres
from conftest import add_file, index, patch


class FakeMusicBrainz:
    """Answers searches and lookups for a few artists / release groups."""
    def __init__(self, groups=None, artists=None):
        self.groups, self.artists, self.asked = groups or {}, artists or {}, []

    def __call__(self, url, mb=False):
        import urllib.parse
        self.asked.append(url)
        u = urllib.parse.urlparse(url)
        q = urllib.parse.parse_qs(u.query).get("query", [""])[0]
        if u.path.endswith("/release-group/"):
            hits = [{"id": f"rg:{k}", "score": 100} for k in self.groups if f'"{k}"' in q]
            return {"release-groups": hits}
        if u.path.endswith("/artist/"):
            return {"artists": [{"id": f"a:{k}", "score": 100} for k in self.artists if f'"{k}"' in q]}
        kind, _, name = u.path.rsplit("/", 1)[-1].partition(":")
        table = self.groups if kind == "rg" else self.artists
        return {"genres": [{"name": g, "count": 10 - i} for i, g in enumerate(table.get(name, []))] + [{"name": "unvoted", "count": 0}]}


def album(key, title, kind="album"):
    return (key, "Music", {"key": key, "section": "Music", "artist": key.split("/")[1], "title": title, "kind": kind})


def folder_genres():
    return {k: v.get("genres") for k, v in json.loads(config.FOLDERS_FILE.read_text()).items()}


def test_genres_come_from_the_album_or_else_the_artist(monkeypatch):
    add_file("Music/Primus/Frizzle Fry (1990)/01 - To Defy.m4a", "p0000000001", title="To Defy", artist="Primus", album="Frizzle Fry")
    add_file("Music/Primus/Rare Thing (1999)/01 - X.m4a", "p0000000002", title="X", artist="Primus", album="Rare Thing")
    add_file("Music/Primus/Singles/Y.m4a", "p0000000003", title="Y", artist="Primus")
    index(collections=[album("Music/Primus/Frizzle Fry (1990)", "Frizzle Fry"), album("Music/Primus/Rare Thing (1999)", "Rare Thing"),
                       album("Music/Primus/Singles", "Singles", "singles")])
    mb = FakeMusicBrainz(groups={"Frizzle Fry": ["funk metal", "alternative metal"]}, artists={"Primus": ["funk metal", "alternative rock"]})
    patch(monkeypatch, "_http_json", mb)
    genres.backfill_genres()
    assert folder_genres() == {"Music/Primus/Frizzle Fry (1990)": ["funk metal", "alternative metal"],
                               "Music/Primus/Rare Thing (1999)": ["funk metal", "alternative rock"],   # (the artist's)
                               "Music/Primus/Singles": ["funk metal", "alternative rock"]}
    assert sum("/artist/" in u for u in mb.asked) == 2   # the artist was looked up once (search + lookup)
    n = len(mb.asked)
    genres.backfill_genres()
    assert len(mb.asked) == n   # each folder is asked about once


def test_genres_wait_when_musicbrainz_is_unreachable(monkeypatch):
    add_file("Music/Primus/Frizzle Fry (1990)/01 - To Defy.m4a", "p0000000001", title="To Defy", artist="Primus")
    index(collections=[album("Music/Primus/Frizzle Fry (1990)", "Frizzle Fry")])
    genres.backfill_genres()   # (conftest: the network is off)
    assert "genres" not in json.loads(config.FOLDERS_FILE.read_text() if config.FOLDERS_FILE.exists() else "{}").get(
        "Music/Primus/Frizzle Fry (1990)", {})
    patch(monkeypatch, "_http_json", FakeMusicBrainz())
    genres.backfill_genres()
    assert folder_genres()["Music/Primus/Frizzle Fry (1990)"] == []   # asked: none
