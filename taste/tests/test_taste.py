"""No GPU, no network: a synthetic library in a temporary SQLite file."""

import numpy as np
import pytest

from taste.config import CLAP_MODEL, CLAP_REVISION, MERT_MODEL, MERT_REVISION
from taste.extract import windows
from taste.indexer import NEEDED, plan
from taste.model import Taste, labels
from taste.playlist import Request, camelot, key_cost, order, select, tempo_cost
from taste.service import diff_marks
from taste.space import Space
from taste.store import Store

DIMS = {"clap": 512, "mert": 1024, "effnet": 1280, "styles": 400, "moodtheme": 56, "instrument": 40}


def library(tmp_path, groups=6, per_artist=12, artists_per_group=3, seed=0):
    """Songs in `groups` sound clusters; each artist sits in one cluster."""
    rng = np.random.default_rng(seed)
    st = Store(tmp_path / "t.db")
    st.put("model:clap", f"{CLAP_MODEL}@{CLAP_REVISION}")      # made with today's models
    st.put("model:mert", f"{MERT_MODEL}@{MERT_REVISION}")
    centres = {s: rng.normal(0, 1, (groups, d)) for s, d in DIMS.items()}
    n = 0
    for g in range(groups):
        for a in range(artists_per_group):
            artist = f"Artist {g}-{a}"
            for k in range(per_artist):
                ref = f"id{n}:audio"
                st.upsert_song({"ref": ref, "name": f"Music/{artist}/Album (2000)/{k:02d} - Song {n}.m4a",
                                "artist": artist, "album": "Album", "title": f"Song {n}",
                                "collection": f"Music/{artist}/Album (2000)", "year": "2000", "duration": 200 + k})
                vecs = {s: centres[s][g] + rng.normal(0, 0.6, d) for s, d in DIMS.items()}
                for s in ("styles", "moodtheme", "instrument"):
                    vecs[s] = 1 / (1 + np.exp(-vecs[s]))
                feats = {"bpm": 90 + 10 * g + rng.normal(0, 2), "key": "C", "scale": "major", "loudness_db": -12.0,
                         "aggressive": 0.1 * g, "relaxed": 0.5, "danceable": 0.5}
                st.save_result(ref, vecs, feats)
                n += 1
    return st


def marks(fav_artists=(), bad_artists=(), fav_songs=(), bad_songs=(), fav_albums=(), bad_albums=()):
    return {"fav": {"artists": list(fav_artists), "albums": list(fav_albums), "songs": list(fav_songs)},
            "dislike": {"artists": list(bad_artists), "albums": list(bad_albums), "songs": list(bad_songs)}}


# ---------------------------------------------------------------- music helpers

def test_camelot_neighbours():
    assert camelot("C", "major") == (8, "B")
    assert camelot("A", "minor") == (8, "A")            # relative minor: same number
    assert key_cost(camelot("C", "major"), camelot("A", "minor")) == 0.5
    assert key_cost(camelot("C", "major"), camelot("G", "major")) == 0.5   # a fifth up: neighbour
    assert key_cost(camelot("C", "major"), camelot("C", "major")) == 0.0
    assert key_cost(camelot("C", "major"), camelot("F#", "major")) == 1.0
    assert camelot("H", "major") is None


def test_tempo_half_and_double_time_count_as_close():
    assert tempo_cost(120, 120) == 0
    assert tempo_cost(70, 140) == pytest.approx(0, abs=1e-6)
    assert tempo_cost(100, 130) == 1.0
    assert 0 < tempo_cost(120, 125) < 1


def test_windows_spread_and_pad():
    sr = 1000
    short = windows(np.ones(5 * sr, np.float32), sr)
    assert short.shape == (1, 10 * sr) and short[0, -1] == 0
    long = windows(np.arange(400 * sr, dtype=np.float32), sr)
    assert long.shape == (8, 10 * sr)                     # one per ~40 s, at most 8
    assert long[0, 0] >= 0.1 * 400 * sr                   # skips the intro
    assert long[-1, -1] <= 0.9 * 400 * sr


# ---------------------------------------------------------------- indexer plan

def test_plan_new_changed_gone_and_given_up():
    files = [{"ref": "a", "duration": 100}, {"ref": "b", "duration": 100}, {"ref": "c", "duration": 160},
             {"ref": "d", "duration": 100}]
    known = {"a": {"duration": 100}, "c": {"duration": 100}, "d": {"error": "x", "tries": 3}, "z": {}}
    have = {"a": set(NEEDED), "c": set(NEEDED)}
    todo, gone = plan(files, known, have)
    assert [f["ref"] for f in todo] == ["b", "c"]          # new, and audio replaced (length changed)
    assert gone == ["z"]                                   # d failed 3 times: left alone


def test_moves_keep_vectors(tmp_path):
    st = library(tmp_path, groups=1, per_artist=2, artists_per_group=1)
    st.upsert_song({"ref": "id0:audio", "name": "Music/Moved/x.m4a", "artist": "Moved", "duration": 200})
    assert st.known()["id0:audio"]["name"] == "Music/Moved/x.m4a"
    assert "clap" in st.spaces_of()["id0:audio"]


# ---------------------------------------------------------------- labels and model

def test_label_precedence(tmp_path):
    sp = Space(library(tmp_path, groups=2, per_artist=3, artists_per_group=1))
    a0 = sp.artist[0]
    first, second = sp.refs[0], sp.refs[1]
    y, w, src = labels(sp, marks(fav_artists=[a0], bad_songs=[first], fav_albums=[]), {second: 5})
    assert (y[0], src[0]) == (0, "dislike")                # the song's own mark beats its artist's
    assert (y[1], src[1]) == (1, "artist heart")           # artist heart beats plays
    assert src[-1] == ""                                   # other artist: no signal


def test_artist_weight_capped(tmp_path):
    sp = Space(library(tmp_path, groups=1, per_artist=40, artists_per_group=1))
    _, w, _ = labels(sp, marks(fav_artists=[sp.artist[0]]), {})
    assert w.sum() == pytest.approx(20.0)


def test_taste_finds_the_liked_cluster(tmp_path):
    sp = Space(library(tmp_path))
    # like two artists of cluster 0, dislike two of cluster 5; the third artist of each is held back
    t = Taste(sp, marks(fav_artists=["Artist 0-0", "Artist 0-1"], bad_artists=["Artist 5-0", "Artist 5-1"]), {})
    assert t.ready
    held_like = [i for i, a in enumerate(sp.artist) if a == "Artist 0-2"]
    held_bad = [i for i, a in enumerate(sp.artist) if a == "Artist 5-2"]
    others = [i for i, a in enumerate(sp.artist) if a.startswith(("Artist 2", "Artist 3"))]
    assert t.taste[held_like].mean() > t.taste[others].mean() > t.taste[held_bad].mean()


def test_evaluate_holds_out_artists(tmp_path):
    sp = Space(library(tmp_path))
    t = Taste(sp, marks(fav_artists=["Artist 0-0", "Artist 0-1", "Artist 0-2", "Artist 1-0"],
                        bad_artists=["Artist 5-0", "Artist 5-1"]), {})
    e = t.evaluate()
    assert e["liked_vs_library_auc"] > 0.7
    assert e["liked_vs_disliked_auc"] > 0.9


def test_discover_skips_marked_and_spreads(tmp_path):
    sp = Space(library(tmp_path))
    t = Taste(sp, marks(fav_artists=["Artist 0-0", "Artist 0-1"], bad_artists=["Artist 5-0"]), {})
    picks = t.discover(8, seed=1)
    artists = [sp.artist[i] for i, _ in picks]
    assert len(picks) == 8 and len(set(artists)) == 8      # one per artist
    assert not {"Artist 0-0", "Artist 0-1", "Artist 5-0"} & set(artists)
    assert {why for _, why in picks} <= {"unsure", "likely", "far"}


def test_not_ready_without_marks(tmp_path):
    sp = Space(library(tmp_path, groups=2))
    t = Taste(sp, marks(), {})
    assert not t.ready and t.evaluate().get("note")


# ---------------------------------------------------------------- playlists

def test_select_respects_caps_seeds_and_dislikes(tmp_path):
    sp = Space(library(tmp_path))
    t = Taste(sp, marks(fav_artists=["Artist 0-0", "Artist 0-1"]), {})
    bad = np.array([a == "Artist 0-2" for a in sp.artist])
    seed = sp.artist.index("Artist 0-0")
    picks = select(sp, t, Request(seeds=[seed], n=12, discover=0), bad)
    ii = [i for i, _ in picks]
    assert picks[0] == (seed, "seed") and len(ii) == 12 and len(set(ii)) == 12
    per = {}
    for i in ii:
        per[sp.artist[i]] = per.get(sp.artist[i], 0) + 1
    assert max(per.values()) <= 2
    assert not any(bad[i] for i in ii)
    # seeded from cluster 0: most picks come from it or its neighbours, not random
    assert sum(sp.artist[i].startswith("Artist 0") for i in ii) >= 2


def test_order_keeps_everything_and_starts_at_seed(tmp_path):
    sp = Space(library(tmp_path))
    items = [(i, "pick") for i in range(0, sp.n, 9)]
    out = order(sp, items, start=0)
    assert sorted(out) == sorted(items) and out[0] == items[0]
    rise = order(sp, items, arc="rise")
    e = sp.energy()
    first, last = [e[i] for i, _ in rise[:3]], [e[i] for i, _ in rise[-3:]]
    assert np.mean(first) < np.mean(last)


def test_minutes_target(tmp_path):
    sp = Space(library(tmp_path))
    t = Taste(sp, marks(fav_artists=["Artist 0-0", "Artist 0-1"]), {})
    picks = select(sp, t, Request(minutes=20, discover=0), np.zeros(sp.n, bool))
    total = sum(sp.duration[i] for i, _ in picks)
    assert 20 * 60 <= total < 20 * 60 + 300


def test_diff_marks():
    d = diff_marks(marks(fav_artists=["A"]), marks(fav_artists=["B"], bad_songs=["x:audio"]))
    assert d == {"+fav artists": ["B"], "-fav artists": ["A"], "+dislike songs": ["x:audio"]}


def test_model_follows_marks_even_when_unchanged_since_last_run(tmp_path, monkeypatch):
    """The service starts with no marks; the first refresh must train on them even
    though the stored snapshot already has them (they didn't change since last run)."""
    from taste import service
    st = library(tmp_path)
    m = marks(fav_artists=["Artist 0-0", "Artist 0-1"])
    st.snapshot(m, {})
    monkeypatch.setattr(service.tubegrab, "marks", lambda: m)
    monkeypatch.setattr(service.tubegrab, "plays", lambda: {})
    eng = service.Engine(store=st, embedder=object())
    assert not eng.taste.ready
    eng.refresh()
    assert eng.taste.ready and eng.taste.pos.sum() == 24


def test_new_gpu_model_redoes_only_its_vectors(tmp_path):
    """Changing CLAP drops the clap vectors; the plan then asks for the GPU models only
    (Essentia's results stay)."""
    from taste import service
    st = library(tmp_path, groups=1, per_artist=3, artists_per_group=1)
    st.put("model:clap", "old/clap@1")
    service.Engine(store=st, embedder=object())
    have = st.spaces_of()
    assert all("clap" not in v and "effnet" in v and "mert" in v for v in have.values())
    files = [{"ref": r, "duration": k["duration"]} for r, k in st.known().items()]
    todo, _ = plan(files, st.known(), have)
    assert len(todo) == 3 and not any(f["_essentia"] for f in todo)
    st.save_result(todo[0]["ref"], {"clap": np.ones(512)}, None)       # features kept
    assert st.features()[todo[0]["ref"]]["bpm"]


def test_song_key_same_song_other_versions():
    from taste.space import song_key
    k = song_key("Pearl Jam", "Nothingman")
    assert song_key("Pearl Jam", "Nothingman (Remastered 2011)") == k
    assert song_key("pearl  jam", "Nothingman - Live") == k
    assert song_key("Pearl Jam", "Nothingman [Album Version]") == k
    assert song_key("Pearl Jam", "Nothing Man") != k
    assert song_key("Sigur Rós", "( )") != song_key("Sigur Rós", "")      # all brackets: keep the title


def test_playlist_never_has_a_song_twice(tmp_path):
    st = library(tmp_path)
    sp = Space(st)
    twin = sp.refs[1]
    st.upsert_song({**st.known()[twin], "title": sp.meta[0]["title"] + " (Album Version)"})
    sp = Space(st)
    t = Taste(sp, marks(fav_artists=["Artist 0-0"]), {})
    picks = select(sp, t, Request(seeds=[0], n=10, discover=0, per_album=5, per_artist=5), np.zeros(sp.n, bool))
    assert 1 not in [i for i, _ in picks]


def test_discovery_picks_in_a_mix_fit_the_seed(tmp_path):
    sp = Space(library(tmp_path))
    t = Taste(sp, marks(fav_artists=["Artist 0-0", "Artist 3-0"]), {})
    seed = sp.artist.index("Artist 1-0")
    picks = select(sp, t, Request(seeds=[seed], n=12, discover=0.5, per_artist=4, per_album=4), np.zeros(sp.n, bool))
    found = [i for i, why in picks if why == "discover"]
    assert found and all(sp.artist[i].startswith("Artist 1-") for i in found)   # the seed's own cluster
