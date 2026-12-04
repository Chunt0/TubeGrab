"""Moving files and collections between Music and the video side, and the
tidy-up that runs at startup leaving your moves alone."""

import pytest

from tubegrab import maintenance, meta, moves
from conftest import LIB, add_file

PL = "PLfanfanfanfanfan"


def meta_of(vid):
    return meta._meta_for(vid)


def move(to, **target):
    status, answer = moves.move({**target, "to": to})
    assert status == 200, answer
    return answer


def files(lib):
    return sorted(p.relative_to(lib).as_posix() for p in lib.rglob("*") if p.is_file() and ".meta" not in p.parts)


# ---------------------------------------------------------------- one file

def test_lecture_downloaded_as_audio_moves_to_videos_and_back(lib):
    add_file("Music/Uni/Singles/Lecture 3.m4a", "lecture0003", title="Lecture 3", uploader="Uni")
    assert move("Videos", name="Music/Uni/Singles/Lecture 3.m4a") == {"name": "Videos/Uni/Lecture 3.m4a"}
    assert files(lib) == ["Videos/Uni/Lecture 3.m4a"]
    assert meta._index()["lecture0003:audio"] == "Videos/Uni/Lecture 3.m4a"
    assert meta_of("lecture0003")["placed"] == "user"
    assert meta_of("lecture0003")["section"] == "Videos"

    assert move("Music", name="Videos/Uni/Lecture 3.m4a") == {"name": "Music/Uni/Singles/Lecture 3.m4a"}
    assert files(lib) == ["Music/Uni/Singles/Lecture 3.m4a"]


def test_album_track_goes_back_into_its_album(lib):
    (lib / "Music/Primus/Frizzle Fry (1990)").mkdir(parents=True)
    add_file("Videos/Primus/Too Many Puppies.m4a", "puppies0003", title="Too Many Puppies", track="Too Many Puppies",
             artist="Primus", album="Frizzle Fry")
    meta._write_meta({"id": "puppies0003"}, {"track_number": 3})
    assert move("Music", name="Videos/Primus/Too Many Puppies.m4a")["name"] == \
        "Music/Primus/Frizzle Fry (1990)/03 - Too Many Puppies.m4a"


def test_moving_to_where_it_already_is_does_nothing(lib):
    add_file("Music/Uni/Singles/Lecture 3.m4a", "lecture0003", title="Lecture 3", uploader="Uni")
    assert move("Music", name="Music/Uni/Singles/Lecture 3.m4a") == {"name": "Music/Uni/Singles/Lecture 3.m4a"}
    assert "placed" not in meta_of("lecture0003")


def test_move_does_not_overwrite_another_file(lib):
    add_file("Videos/Uni/Lecture 3.mp4", "othervideo1", title="Lecture 3", uploader="Uni")
    add_file("Music/Uni/Singles/Lecture 3.m4a", "lecture0003", title="Lecture 3", uploader="Uni")
    move("Videos", name="Music/Uni/Singles/Lecture 3.m4a")
    assert files(lib) == ["Videos/Uni/Lecture 3.m4a", "Videos/Uni/Lecture 3.mp4"]
    add_file("Videos/Uni/Lecture 4.m4a", "othervideo2", title="Lecture 4", uploader="Uni")
    add_file("Music/Uni/Singles/Lecture 4.m4a", "lecture0004", title="Lecture 4", uploader="Uni")
    assert move("Videos", name="Music/Uni/Singles/Lecture 4.m4a")["name"] == "Videos/Uni/Lecture 4 (2).m4a"


def test_move_refuses_bad_requests():
    assert moves.move({"name": "x", "to": "Elsewhere"})[0] == 400
    assert moves.move({"name": "../../etc/passwd", "to": "Music"})[0] == 404
    assert moves.move({"key": "../..", "to": "Music"})[0] == 404
    assert moves.move({"key": ".meta", "to": "Music"})[0] == 404
    assert moves.move({"name": 5, "to": "Music"})[0] == 404


# ---------------------------------------------------------------- whole collections

def test_album_to_videos_becomes_a_playlist_in_album_order(lib):
    for n, t in ((2, "Ground Hog's Day"), (1, "To Defy the Laws of Tradition"), (3, "Too Many Puppies")):
        add_file(f"Music/Primus/Frizzle Fry (1990)/{n:02d} - {t}.m4a", f"frizzle{n:04d}", title=t, uploader="Fan")
    meta._note_folder("Music/Primus/Frizzle Fry (1990)", "Frizzle Fry", "https://example.com/pl")
    assert move("Videos", key="Music/Primus/Frizzle Fry (1990)") == {"key": "Playlists/Frizzle Fry"}
    assert files(lib) == ["Playlists/Frizzle Fry/001 - To Defy the Laws of Tradition.m4a",
                          "Playlists/Frizzle Fry/002 - Ground Hog's Day.m4a",
                          "Playlists/Frizzle Fry/003 - Too Many Puppies.m4a"]
    assert meta._folders()["Playlists/Frizzle Fry"]["url"] == "https://example.com/pl"
    assert "Music/Primus/Frizzle Fry (1990)" not in meta._folders()


def test_album_to_videos_does_not_merge_into_an_existing_playlist(lib):
    add_file("Playlists/Frizzle Fry/001 - Something else.mp4", "somethingel", title="Something else")
    add_file("Music/Primus/Frizzle Fry (1990)/01 - To Defy.m4a", "frizzle0001", title="To Defy")
    assert move("Videos", key="Music/Primus/Frizzle Fry (1990)") == {"key": "Playlists/Frizzle Fry (2)"}


def test_singles_to_videos_go_to_their_channels(lib):
    add_file("Music/Uni/Singles/Lecture 1.m4a", "lecture0001", title="Lecture 1", uploader="Uni")
    add_file("Music/Uni/Singles/Lecture 2.m4a", "lecture0002", title="Lecture 2", uploader="Uni")
    assert move("Videos", key="Music/Uni/Singles") == {"key": "Videos/Uni"}
    assert files(lib) == ["Videos/Uni/Lecture 1.m4a", "Videos/Uni/Lecture 2.m4a"]


def test_channel_to_music_becomes_singles(lib):
    add_file("Videos/Primus/Primus - Tommy the Cat (Official Video).mp4", "tommycat001",
             title="Primus - Tommy the Cat (Official Video)", uploader="Primus")
    assert move("Music", key="Videos/Primus") == {"key": "Music/Primus/Singles"}
    assert files(lib) == ["Music/Primus/Singles/Tommy the Cat.mp4"]


def test_fan_playlist_to_music_becomes_its_album(lib):
    titles = ["Primus- To Defy The Laws Of Tradition", "Primus - Ground Hog's Day", "PRIMUS: Too Many Puppies"]
    for i, t in enumerate(titles, 1):
        add_file(f"Playlists/Primus - Frizzle Fry (Full Album)/{i:03d} - {t}.m4a", f"fan{i:08d}", title=t,
                 uploader="Fan", playlist_id=PL, playlist_index=i)
    meta._note_folder("Playlists/Primus - Frizzle Fry (Full Album)", "Primus - Frizzle Fry (Full Album)", None)
    key = move("Music", key="Playlists/Primus - Frizzle Fry (Full Album)")["key"]
    assert key == "Music/Primus/Frizzle Fry"
    assert files(lib) == ["Music/Primus/Frizzle Fry/01 - To Defy The Laws Of Tradition.m4a",
                          "Music/Primus/Frizzle Fry/02 - Ground Hog's Day.m4a",
                          "Music/Primus/Frizzle Fry/03 - Too Many Puppies.m4a"]
    assert meta_of("fan00000002")["album"] == "Frizzle Fry"
    assert meta_of("fan00000002")["track_number"] == 2


def test_playlist_to_music_named_after_the_playlist(lib):
    for i, t in enumerate(["Week 1", "Week 2"], 1):
        add_file(f"Playlists/Bass course/{i:03d} - {t}.m4a", f"week{i:07d}", title=t, uploader="Uni",
                 playlist_id=PL, playlist_index=i)
    assert move("Music", key="Playlists/Bass course") == {"key": "Music/Uni/Bass course"}
    assert files(lib) == ["Music/Uni/Bass course/01 - Week 1.m4a", "Music/Uni/Bass course/02 - Week 2.m4a"]


# ---------------------------------------------------------------- tidy leaves your moves alone

def test_tidy_does_not_move_your_playlist_back_into_music(lib):
    titles = ["Primus- To Defy The Laws Of Tradition", "Primus - Ground Hog's Day", "PRIMUS: Too Many Puppies"]
    for i, t in enumerate(titles, 1):
        add_file(f"Music/Primus/Frizzle Fry/{i:02d} - {t}.m4a", f"fan{i:08d}", title=t, uploader="Fan",
                 playlist_id=PL, playlist_index=i, playlist_title="Primus - Frizzle Fry (Full Album)")
    move("Videos", key="Music/Primus/Frizzle Fry")
    before = files(lib)
    assert all(f.startswith("Playlists/") for f in before)
    maintenance.tidy_music()
    assert files(lib) == before


def test_tidy_refiles_old_playlist_songs_into_their_album(lib):
    # what an older version did: songs YouTube knows, filed under Playlists/
    add_file("Playlists/Road trip/001 - Tommy the Cat.m4a", "tommycat001", title="Tommy the Cat", track="Tommy the Cat",
             artist="Primus", album="Sailing the Seas of Cheese", release_year=1991, playlist_id=PL, playlist_index=1)
    meta._write_meta({"id": "tommycat001"}, {"track_number": 3})
    maintenance.tidy_music()
    assert files(lib) == ["Music/Primus/Sailing the Seas of Cheese (1991)/03 - Tommy the Cat.m4a"]


def test_tidy_merges_artist_and_album_spellings(lib):
    add_file("Music/MELVINS/Houdini/01 - Hooch.m4a", "hooch000001", title="Hooch", track="Hooch",
             artist="MELVINS", release_year=1993)
    add_file("Music/Melvins/Houdini (1993)/02 - Night Goat.m4a", "nightgoat01", title="Night Goat", track="Night Goat",
             artist="Melvins", release_year=1993)
    add_file("Music/Melvins/Houdini (1993)/03 - Lizzy.m4a", "lizzy000001", title="Lizzy", track="Lizzy",
             artist="Melvins", release_year=1993)
    maintenance.tidy_music()
    assert files(lib) == ["Music/Melvins/Houdini (1993)/01 - Hooch.m4a",
                          "Music/Melvins/Houdini (1993)/02 - Night Goat.m4a",
                          "Music/Melvins/Houdini (1993)/03 - Lizzy.m4a"]
    assert meta._index()["hooch000001:audio"] == "Music/Melvins/Houdini (1993)/01 - Hooch.m4a"



# ---------------------------------------------------------------- editing a collection

def edit(**body):
    return moves.edit(body)


def test_edit_album_name_and_year():
    add_file("Music/Primus/Frizzle Fry/01 - To Defy.m4a", "frizzle0001", title="To Defy")
    assert edit(key="Music/Primus/Frizzle Fry", title="Frizzle Fry", artist="Primus", year="1990") == \
        (200, {"ok": True, "key": "Music/Primus/Frizzle Fry (1990)"})
    assert meta._index()["frizzle0001:audio"] == "Music/Primus/Frizzle Fry (1990)/01 - To Defy.m4a"
    assert meta._meta_for("frizzle0001")["release_year"] == "1990"


def test_edit_fixing_an_artist_merges_into_the_right_one():
    add_file("Music/Primus/Frizzle Fry (1990)/01 - To Defy.m4a", "frizzle0001", title="To Defy")
    add_file("Music/Primsu/Frizzle Fry (1990)/02 - Ground Hog's Day.m4a", "frizzle0002", title="Ground Hog's Day")
    status, answer = edit(key="Music/Primsu/Frizzle Fry (1990)", title="Frizzle Fry", artist="Primus", year="1990")
    assert answer["key"] == "Music/Primus/Frizzle Fry (1990)"
    assert sorted(p.name for p in (LIB / "Music/Primus/Frizzle Fry (1990)").iterdir()) == \
        ["01 - To Defy.m4a", "02 - Ground Hog's Day.m4a"]
    assert not (LIB / "Music/Primsu").exists()


def test_edit_never_overwrites():
    add_file("Music/Primus/Frizzle Fry (1990)/01 - To Defy.m4a", "frizzle0001", title="To Defy")
    add_file("Music/Primsu/Frizzle Fry (1990)/01 - To Defy.m4a", "frizzle9999", title="To Defy")
    assert edit(key="Music/Primsu/Frizzle Fry (1990)", title="Frizzle Fry", artist="Primus", year="1990")[0] == 409
    assert (LIB / "Music/Primsu/Frizzle Fry (1990)/01 - To Defy.m4a").exists()


@pytest.mark.parametrize("body, status", [
    ({"key": "Music/Primus/Frizzle Fry", "title": "Frizzle Fry", "year": "90"}, 400),
    ({"key": "Videos/Uni", "title": ""}, 400),
    ({"key": "Videos/Nobody", "title": "X"}, 404),
    ({"key": 5}, 404),
])
def test_edit_refuses(body, status):
    add_file("Music/Primus/Frizzle Fry/01 - To Defy.m4a", "frizzle0001", title="To Defy")
    add_file("Videos/Uni/Week 1.mp4", "week0000001", title="Week 1")
    assert moves.edit(body)[0] == status


def test_edit_names_are_made_safe():
    add_file("Videos/Uni/Week 1.mp4", "week0000001", title="Week 1")
    assert edit(key="Videos/Uni", title="../../etc")[1]["key"] == "Videos/-..-etc"   # no "/", no leading dots
    assert (LIB / "Videos/-..-etc/Week 1.mp4").exists()


def test_a_hearted_album_stays_hearted_when_renamed():
    add_file("Music/Primus/Frizzle Fry (1990)/01 - To Defy.m4a", "p0000000001", title="To Defy", artist="Primus")
    meta._write_json(meta.FOLDERS_FILE, {"Music/Primus/Frizzle Fry (1990)": {"fav": True}})
    status, answer = edit(key="Music/Primus/Frizzle Fry (1990)", title="Frizzle Fry Deluxe")
    assert status == 200, answer
    assert meta._folders()[answer["key"]]["fav"] is True
