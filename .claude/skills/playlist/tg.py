#!/usr/bin/env python3
"""TubeGrab library and playlists from the command line, for agents and people.

Prints the music library as compact tab-separated tables (one line per song or
album), so a big library fits in a few thousand short lines, and creates or
changes playlists from song ids. Standard library only.

    tg.py stats                                   overview: genres, artists, plays, favorites
    tg.py albums [--genre G] [--artist A] [--years 1990-1999] [--fav]
    tg.py songs  [filters] [--sort S] [--limit N]  (tg.py songs -h for the filters)
    tg.py playlists                               your playlists
    tg.py show PLAYLIST_ID                        one playlist's songs
    tg.py create "Title" [-d "Description"] ID…   (ids as arguments, or one per line on stdin)
    tg.py add PLAYLIST_ID ID…                     append songs
    tg.py replace PLAYLIST_ID ID…                 new song list, in this order
    tg.py rename PLAYLIST_ID "Title" [-d "Description"]
    tg.py dislikes                                what the user marked as disliked
    tg.py dislike|undislike song|album|artist X…  mark or unmark (only when the user asks)
    tg.py delete ID… | --album KEY… | --artist A  delete files: shows what would go; --yes deletes

  taste (the audio-embedding service on agent-sandbox; it learns from hearts, dislikes, plays):
    tg.py similar ID [-n N] [--other-artists]     songs that sound like it
    tg.py search "words" [-n N] [--taste 0.3]     songs whose sound matches a description
    tg.py taste [--bottom|--unsure] [-n N]        the model's best / worst / least sure guesses
    tg.py explain ID                              why a song scores as it does
    tg.py profile                                 what the user tends to like / dislike, in words
    tg.py mix [--seed ID…] [--text "…"] [options] build a playlist (tg.py mix -h)
    tg.py discover [-n N] [--create]              songs to heart or dislike, so the model learns
    tg.py changes | feedback | eval | taste-status   what changed, how its playlists did, accuracy

Disliked songs (and the songs of disliked albums / artists) are left out of
`songs` unless --disliked or --with-disliked asks for them.

A song's id is the first column of `songs` (its YouTube id, or its library path
for files without one). Server: $TUBEGRAB_URL, else the NAS on the LAN.
"""

import argparse
import json
import os
import random
import sys
import unicodedata
import urllib.error
import urllib.parse
import urllib.request
from collections import Counter
from datetime import datetime, timezone

SERVER = os.environ.get("TUBEGRAB_URL", "http://192.168.254.10:8765").rstrip("/")
TASTE = os.environ.get("TASTE_URL", "http://127.0.0.1:8766").rstrip("/")
PUBLIC = os.environ.get("TUBEGRAB_PUBLIC", "https://tube.putty-ai.com").rstrip("/")


def call(path, body=None, method=None):
    req = urllib.request.Request(SERVER + path, data=None if body is None else json.dumps(body).encode(),
                                 headers={"Content-Type": "application/json"},
                                 method=method or ("GET" if body is None else "POST"))
    try:
        with urllib.request.urlopen(req, timeout=60) as r:
            return json.loads(r.read() or b"{}")
    except urllib.error.HTTPError as e:
        try:
            msg = json.loads(e.read()).get("error")
        except ValueError:
            msg = None
        sys.exit(f"tg: {msg or f'HTTP {e.code}'} ({path})")
    except urllib.error.URLError as e:
        sys.exit(f"tg: can't reach {SERVER}: {e.reason}")


def fold(s):
    s = unicodedata.normalize("NFKD", s or "")
    return "".join(c for c in s if not unicodedata.combining(c)).casefold()


# ---------------------------------------------------------------- loading

def load():
    """Albums (with genres), every song (with plays, genres, favorites, dislikes)."""
    lib = call("/api/library")
    favs = call("/api/favorites")
    bad = call("/api/dislikes")
    albums = [c for c in lib["collections"] if c["section"] == "Music"]
    genres = {c["key"]: c.get("genres") or [] for c in albums}
    songs, offset = [], 0
    while True:
        page = call(f"/api/files?section=Music&sort=artist&limit=2000&offset={offset}")
        songs += page["files"]
        offset += len(page["files"])
        if not page["files"] or offset >= page["total"]:
            break
    fav_songs, fav_albums, fav_artists = set(favs["songs"]), set(favs["albums"]), set(favs["artists"])
    bad_songs, bad_albums, bad_artists = set(bad["songs"]), set(bad["albums"]), set(bad["artists"])
    for f in songs:
        f["sid"] = f["id"] or f["name"]
        f["ref"] = f"{f['id']}:{f['kind']}" if f["id"] else f"path:{f['name']}"
        f["genres"] = genres.get(f["collection"], [])
        f["fav"] = f["ref"] in fav_songs
        f["fav_any"] = f["fav"] or f["collection"] in fav_albums or (f["artist"] or "") in fav_artists
        f["bad"] = f["ref"] in bad_songs
        f["bad_any"] = f["bad"] or f["collection"] in bad_albums or (f["artist"] or "") in bad_artists
    for c in albums:
        c["fav"] = c["key"] in fav_albums
        c["bad"] = c["key"] in bad_albums or (c["artist"] or "") in bad_artists
    return albums, songs, favs | {"dislikes": bad}


def years(spec):
    lo, _, hi = (spec or "").partition("-")
    return int(lo or 0), int(hi or lo or 9999)


def in_years(year, spec):
    if not spec:
        return True
    lo, hi = years(spec)
    return bool(year) and str(year)[:4].isdigit() and lo <= int(str(year)[:4]) <= hi


def any_in(needles, *hay):
    h = fold(" | ".join(x for x in hay if x))
    return any(fold(n) in h for n in needles)


def mmss(sec):
    sec = int(sec or 0)
    return f"{sec // 60}:{sec % 60:02d}"


def day(iso):
    return (iso or "")[:10]


def days_ago(iso):
    if not iso:
        return None
    try:
        return (datetime.now(timezone.utc) - datetime.fromisoformat(iso)).days
    except ValueError:
        return None


def table(header, rows, limit=None):
    print("\t".join(header))
    shown = rows if limit is None else rows[:limit]
    for r in shown:
        print("\t".join("" if v is None else str(v) for v in r))
    if len(shown) < len(rows):
        print(f"… {len(rows) - len(shown)} more (narrow the filters, or --limit)")


# ---------------------------------------------------------------- commands

def cmd_stats(a):
    albums, songs, favs = load()
    print(f"{len(songs)} songs · {len(albums)} albums/singles folders · "
          f"{len({c['artist'] for c in albums})} artists · {sum(f['duration'] or 0 for f in songs) / 3600:.0f} h")
    played = [f for f in songs if f["plays"]]
    print(f"played: {len(played)} songs, {sum(f['plays'] for f in songs)} plays in all")
    print(f"favorites: {len(favs['artists'])} artists · {len(favs['albums'])} albums · {len(favs['songs'])} songs")
    bad = favs["dislikes"]
    print(f"disliked: {len(bad['artists'])} artists · {len(bad['albums'])} albums · {len(bad['songs'])} songs "
          f"({sum(f['bad_any'] for f in songs)} songs left out of `songs`; see `dislikes`)")
    looked = sum(1 for c in albums if c.get("genres"))
    print(f"genres known for {looked} of {len(albums)} folders")
    g = Counter(x for f in songs for x in f["genres"])
    print("\ntop genres (songs):", ", ".join(f"{k} {n}" for k, n in g.most_common(40)) or "none yet")
    by_artist = Counter(f["artist"] or "?" for f in songs)
    print("\nbiggest artists (songs):", ", ".join(f"{k} {n}" for k, n in by_artist.most_common(30)))
    decades = Counter(f"{str(f['year'])[:3]}0s" for f in songs if str(f.get("year") or "")[:4].isdigit())
    print("\ndecades (songs):", ", ".join(f"{k} {n}" for k, n in sorted(decades.items())))
    if played:
        print("\nmost played:")
        for f in sorted(played, key=lambda f: -f["plays"])[:15]:
            print(f"  {f['plays']}×  {f['artist']} — {f['title']}")
    if favs["artists"]:
        print("\nfavorite artists:", ", ".join(favs["artists"]))
    pls = call("/api/playlists")["playlists"]
    if pls:
        print("\nplaylists:", ", ".join(f"{p['title']} ({p['count']})" for p in pls))


def cmd_albums(a):
    albums, _, _ = load()
    rows = [c for c in albums
            if (not a.genre or any_in(a.genre, *(c.get("genres") or [])))
            and (not a.artist or any_in(a.artist, c["artist"]))
            and in_years(c.get("year"), a.years) and (not a.fav or c["fav"]) and (not a.disliked or c["bad"])]
    rows.sort(key=lambda c: (fold(c["artist"] or ""), c.get("year") or ""))
    table(["artist", "album", "year", "tracks", "genres", "fav", "key"],
          [(c["artist"], "Singles" if c["kind"] == "singles" else c["title"], c.get("year"), c["count"],
            ", ".join(c.get("genres") or []), "♥" if c["fav"] else ("✗" if c["bad"] else ""), c["key"]) for c in rows], a.limit)


def pick_songs(a, songs):
    out = []
    for f in songs:
        if a.disliked and not f["bad_any"] or not (a.disliked or a.with_disliked) and f["bad_any"]:
            continue
        if a.genre and not any_in(a.genre, *f["genres"]):
            continue
        if a.not_genre and any_in(a.not_genre, *f["genres"]):
            continue
        if a.artist and not any_in(a.artist, f["artist"]):
            continue
        if a.not_artist and any_in(a.not_artist, f["artist"]):
            continue
        if a.album and not any_in(a.album, f["album"], f["collection"].split("/")[-1]):
            continue
        if a.q and not all(fold(w) in fold(" ".join(filter(None, (f["title"], f["artist"], f["album"])))) for w in a.q.split()):
            continue
        if not in_years(f.get("year"), a.years):
            continue
        if a.fav and not f["fav"]:
            continue
        if a.fav_any and not f["fav_any"]:
            continue
        if a.min_plays and f["plays"] < a.min_plays:
            continue
        if a.unplayed and f["plays"]:
            continue
        if a.not_since is not None:
            d = days_ago(f["last_played"])
            if d is not None and d < a.not_since:
                continue
        if a.min_minutes and (f["duration"] or 0) < a.min_minutes * 60:
            continue
        if a.max_minutes and (f["duration"] or 0) > a.max_minutes * 60:
            continue
        out.append(f)
    sort = a.sort
    if sort == "plays":
        out.sort(key=lambda f: -f["plays"])
    elif sort == "played":
        out.sort(key=lambda f: f["last_played"] or "", reverse=True)
    elif sort == "title":
        out.sort(key=lambda f: fold(f["title"]))
    elif sort == "year":
        out.sort(key=lambda f: (str(f.get("year") or "9999"), fold(f["artist"] or "")))
    elif sort == "random":
        random.Random(a.seed).shuffle(out)
    return out   # default: artist, album, track order (as loaded)


def mark(f):
    return "✗" if f["bad"] else "x" if f["bad_any"] else "♥" if f["fav"] else "·" if f["fav_any"] else ""


def cmd_songs(a):
    _, songs, _ = load()
    rows = pick_songs(a, songs)
    table(["id", "artist", "album", "year", "title", "length", "plays", "last played", "genres", "fav"],
          [(f["sid"], f["artist"], f["album"] or ("Singles" if f["collection"].endswith("/Singles") else ""),
            f.get("year"), f["title"], mmss(f["duration"]), f["plays"] or "", day(f["last_played"]),
            ", ".join(f["genres"]), mark(f)) for f in rows], a.limit)
    if rows:
        print(f"({len(rows)} songs, {sum(f['duration'] or 0 for f in rows) / 60:.0f} min)")


def resolve(ids):
    """Song ids (first column of `songs`, or library paths) → library names, in order, once each."""
    if not ids or ids == ["-"]:
        ids = [line.split("\t")[0].strip() for line in sys.stdin if line.strip() and not line.startswith(("id\t", "…", "("))]
    _, songs, _ = load()
    by = {}
    for f in songs:
        by.setdefault(f["sid"], set()).add(f["name"])
        by[f["name"]] = {f["name"]}
    names, missing, unclear = [], [], []
    for i in ids:
        n = by.get(i)
        if not n:
            missing.append(i)
        elif len(n) > 1:   # one YouTube id, two files (audio and video): say which
            unclear.append(f"{i} ({' / '.join(sorted(n))})")
        elif (n := next(iter(n))) not in names:
            names.append(n)
    if unclear:
        sys.exit(f"tg: more than one file has the id {'; '.join(unclear)}: give the library path instead")
    if missing:
        sys.exit(f"tg: not in the library: {', '.join(missing[:20])}{' …' if len(missing) > 20 else ''}")
    if not names:
        sys.exit("tg: no songs given")
    return names


def say_playlist(p):
    mins = (p.get("duration") or 0) / 60
    print(f"{p['title']} · {p['count']} songs · {mins:.0f} min")
    print(f"id {p['id']} · {PUBLIC}/p/{p['id']}")


def cmd_playlists(a):
    pls = call("/api/playlists")["playlists"]
    table(["id", "title", "songs", "minutes", "description"],
          [(p["id"], p["title"], p["count"], round((p["duration"] or 0) / 60), p["description"]) for p in pls])


def cmd_show(a):
    p = call(f"/api/playlists/{a.id}")["playlist"]
    say_playlist(p)
    if p.get("description"):
        print(p["description"])
    song_notes = p.get("song_notes") or {}
    for n, f in enumerate(p.get("files") or [], 1):
        print(f"{n}\t{f['id'] or f['name']}\t{f['artist']}\t{f['title']}\t{mmss(f['duration'])}"
              + ("\tnote" if f["name"] in song_notes else ""))
    if a.notes:
        if p.get("notes"):
            print(f"\n--- notes\n{p['notes']}")
        for f in p.get("files") or []:
            if f["name"] in song_notes:
                print(f"\n--- {f['id'] or f['name']} · {f['artist']} — {f['title']}\n{song_notes[f['name']]}")


def cmd_create(a):
    p = call("/api/playlists", {"title": a.title, "description": a.description or "", "items": resolve(a.ids)})["playlist"]
    say_playlist(p)


def cmd_add(a):
    cur = call(f"/api/playlists/{a.id}")["playlist"]["items"]
    new = [n for n in resolve(a.ids) if n not in cur]
    say_playlist(call(f"/api/playlists/{a.id}", {"items": cur + new}, "PATCH")["playlist"])


def cmd_replace(a):
    say_playlist(call(f"/api/playlists/{a.id}", {"items": resolve(a.ids)}, "PATCH")["playlist"])


def cmd_rename(a):
    patch = {"title": a.title}
    if a.description is not None:
        patch["description"] = a.description
    say_playlist(call(f"/api/playlists/{a.id}", patch, "PATCH")["playlist"])


def read_text(src):
    return sys.stdin.read() if src == "-" else open(src, encoding="utf-8").read()


def cmd_notes(a):
    """Notes about the playlist (a Notes drop-down on its page, and a Notes tab while
    its songs play) and per song (in that tab while the song plays)."""
    patch = {}
    if a.clear:
        patch["notes"] = ""
    elif a.file:
        patch["notes"] = read_text(a.file)
    if a.songs:
        # one JSON object {song id: note}, or blocks: a line "## <song id>", then the note
        text = read_text(a.songs)
        if text.lstrip().startswith("{"):
            given = json.loads(text)
        else:
            given, cur = {}, None
            for line in text.splitlines():
                if line.startswith("## "):
                    cur = line[3:].split()[0]
                    given[cur] = ""
                elif cur:
                    given[cur] += line + "\n"
        names = resolve(list(given))
        patch["song_notes"] = {n: v.strip() for n, v in zip(names, given.values())}
    if not patch:
        sys.exit("tg: give notes (-f FILE, - for stdin), --songs FILE, or --clear")
    p = call(f"/api/playlists/{a.id}", patch, "PATCH")["playlist"]
    say_playlist(p)
    print(f"notes: {len(p.get('notes') or '')} characters · song notes: {len(p.get('song_notes') or {})}")


def cmd_dislikes(a):
    albums, songs, favs = load()
    bad = favs["dislikes"]
    print("disliked artists:", ", ".join(bad["artists"]) or "none")
    keys = {c["key"]: c for c in albums}
    print("\ndisliked albums:")
    table(["key", "artist", "album", "year", "tracks"],
          [(k, keys[k]["artist"], keys[k]["title"], keys[k].get("year"), keys[k]["count"]) for k in bad["albums"] if k in keys])
    by_ref = {f["ref"]: f for f in songs}
    print("\ndisliked songs:")
    table(["id", "artist", "album", "title", "length", "plays"],
          [(f["sid"], f["artist"], f["album"], f["title"], mmss(f["duration"]), f["plays"] or "")
           for f in (by_ref[r] for r in bad["songs"] if r in by_ref)])
    gone = [r for r in bad["songs"] if r not in by_ref]
    if gone:
        print(f"\n({len(gone)} disliked songs are no longer in the library: {', '.join(gone[:20])})")


def cmd_mark(a):
    path = "/api/dislikes"
    ids = resolve(a.ids) if a.kind == "song" else a.ids
    for i in ids:
        call(path, {"kind": a.kind, "id": i, "on": a.cmd == "dislike"})
    print(f"{'disliked' if a.cmd == 'dislike' else 'no longer disliked'}: {len(ids)} {a.kind}{'s' if len(ids) != 1 else ''}")


def cmd_delete(a):
    """Deletes files for good. Without --yes it only lists them."""
    albums, songs, _ = load()
    keys = {c["key"]: c for c in albums}
    folders = list(a.album or [])
    for name in a.artist or []:
        found = [c["key"] for c in albums if fold(c["artist"] or "") == fold(name)]
        if not found:
            sys.exit(f"tg: no albums by {name!r}")
        folders += found
    missing = [k for k in folders if k not in keys]
    if missing:
        sys.exit(f"tg: not an album key: {', '.join(missing)} (see `albums` or `dislikes`)")
    names = resolve(a.ids) if a.ids else []
    names = [n for n in names if not any(n.startswith(k + "/") for k in folders)]
    if not names and not folders:
        sys.exit("tg: nothing to delete")
    by = {f["name"]: f for f in songs}
    for k in folders:
        c = keys[k]
        print(f"album\t{c['artist']}\t{c['title']}\t{c['count']} tracks\t{k}")
    for n in names:
        print(f"song\t{by[n]['artist']}\t{by[n]['title']}\t{n}")
    count = len(names) + sum(keys[k]["count"] for k in folders)
    if not a.yes:
        print(f"({count} files would be deleted for good; run again with --yes once the user has agreed)")
        return
    for k in folders:
        call("/api/collections/delete", {"key": k})
    for n in names:
        call("/api/files/delete", {"name": n})
    print(f"deleted {count} files")


# ---------------------------------------------------------------- taste service

def ask(path, body=None):
    """The taste service (runs on agent-sandbox; every answer first picks up new marks)."""
    req = urllib.request.Request(TASTE + path, data=None if body is None else json.dumps(body).encode(),
                                 headers={"Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=600) as r:
            return json.loads(r.read())
    except urllib.error.HTTPError as e:
        try:
            msg = json.loads(e.read()).get("error")
        except ValueError:
            msg = None
        sys.exit(f"tg: taste: {msg or f'HTTP {e.code}'}")
    except urllib.error.URLError as e:
        sys.exit(f"tg: the taste service isn't answering at {TASTE} ({e.reason}). It runs on agent-sandbox: "
                 "systemctl --user status tubegrab-taste")


TASTE_COLS = ["id", "artist", "album", "title", "length", "taste", "bpm", "key", "style", "mark"]


def taste_rows(songs, extra=None):
    head = TASTE_COLS + ([extra] if extra else [])
    rows = [[r["id"], r["artist"], r["album"], r["title"], mmss(r["duration"]), r["taste"], r["bpm"] and round(r["bpm"]),
             r["key"], r["style"], r["label"] or ""] + ([r.get(extra)] if extra else []) for r in songs]
    table(head, rows)


SOUND_HELP = ("0..1: what 'like the seed' means. 0 = the same kind of music (style, genre, mood); "
              "1 = the same sound (timbre, groove, tempo, texture), whatever it's called. Default 0.5")


def cmd_similar(a):
    out = ask(f"/similar?song={urllib.parse.quote(a.id)}&n={a.n}&other_artists={int(a.other_artists)}"
              + (f"&sound={a.sound}" if a.sound is not None else ""))
    s = out["song"]
    print(f"like: {s['artist']} — {s['title']} ({s['style']}, {s['bpm'] and round(s['bpm'])} bpm, {s['key']})")
    taste_rows(out["similar"], "sim")


def cmd_search(a):
    taste_rows(ask(f"/search?q={urllib.parse.quote(a.words)}&n={a.n}&taste={a.taste}")["songs"], "match")


def cmd_taste(a):
    which = "bottom" if a.bottom else "unsure" if a.unsure else "top"
    out = ask(f"/taste?which={which}&n={a.n}&all={int(a.all)}")
    taste_rows(out["songs"], "unsure" if which == "unsure" else None)


def cmd_explain(a):
    e = ask(f"/explain?song={urllib.parse.quote(a.id)}")
    s = e["song"]
    print(f"{s['artist']} — {s['title']} ({s['album']})")
    print(f"taste {e['taste']} (better than {e['taste']:.0f}% of the library) · model {e['p']} · "
          f"near-liked {e['knn']} · unsure {e['unsure']}" + (f" · marked: {e['label']}" if e["label"] else ""))
    print(f"sound: {', '.join(f'{n} {p}' for n, p in e['styles'])} · moods: {', '.join(n for n, _ in e['moods'])} · "
          f"{e['bpm'] and round(e['bpm'])} bpm · {e['key']}")
    snd = e.get("sound") or {}
    if snd:
        print("feel: " + " · ".join(filter(None, [
            f"swing {snd['swing']:.2f} ({'swung' if snd['swing'] > 0.5 else 'straight'})" if "swing" in snd else None,
            f"{snd['onset_rate']:.1f} onsets/s" if "onset_rate" in snd else None,
            f"steady beat {snd['beat_regularity']:.2f}" if "beat_regularity" in snd else None,
            f"brightness {snd['brightness_hz']:.0f} Hz" if "brightness_hz" in snd else None,
            f"dynamic range {snd['dynamic_range_db']} dB" if "dynamic_range_db" in snd else None,
            f"low end {snd['low_end']:.0%} of the beat" if "low_end" in snd else None])))
    for k, title in (("like_these", "closest liked songs"), ("unlike_these", "closest disliked songs")):
        if e[k]:
            print(f"\n{title}:")
            taste_rows(e[k], "sim")


def cmd_profile(a):
    p = ask("/profile")
    if not p["likes"]:
        print("not enough marks yet (heart a few songs, albums or artists)")
        return
    print("leans towards:", ", ".join(f"{n} ({c:+})" for n, c in p["likes"]))
    print("leans away from:", ", ".join(f"{n} ({c:+})" for n, c in p["dislikes"]))


def say_made(out):
    if out.get("playlist"):
        p = out["playlist"]
        print(f"{p['title']} · {p['count']} songs · {out['minutes']} min")
        print(f"id {p['id']} · {PUBLIC}/p/{p['id']}")
    else:
        print(f"({len(out['songs'])} songs, {out['minutes']} min; nothing saved: add --create to make the playlist)")


def cmd_mix(a):
    lo_hi = [float(x) for x in a.bpm.split("-")] if a.bpm else None
    body = {"seeds": a.seed or [], "text": a.text, "n": a.n, "minutes": a.minutes, "taste": a.taste,
            "discover": a.discover, "variety": a.variety, "per_artist": a.per_artist, "per_album": a.per_album,
            "bpm": lo_hi, "arc": a.arc, "fresh": a.fresh, "include_seeds": not a.no_seeds,
            "create": a.create, "title": a.title, "description": a.description, "playlist": a.into,
            "sound": a.sound}
    out = ask("/build", body)
    taste_rows(out["songs"], "why")
    say_made(out)


def cmd_discover(a):
    out = ask("/discover", {"n": a.n, "create": a.create, "title": a.title, "seed": a.seed})
    taste_rows(out["songs"], "why")
    say_made(out)


def cmd_changes(a):
    out = ask("/changes")
    if not out.get("since"):
        print("no earlier snapshot of the marks yet")
        return
    print(f"between {out['since']} and {out['until']}:")
    for k, v in out["changes"].items():
        if k == "played":
            print(f"  played: {len(v)} songs")
        else:
            print(f"  {k}: {', '.join(v[:30])}{' …' if len(v) > 30 else ''}")
    if not out["changes"]:
        print("  nothing")


def cmd_feedback(a):
    rows = ask("/feedback")["playlists"]
    table(["playlist", "kind", "made", "songs", "hearted", "disliked", "played", "by reason"],
          [(r["playlist"], r["kind"], r["at"][:16], r["songs"], r["hearted"], r["disliked"], r["played"],
            "; ".join(f"{w}: {x['hearted']}♥ {x['disliked']}✗ {x['played']}▶ of {x['songs']}" for w, x in r["by_reason"].items()))
           for r in rows])


def cmd_eval(a):
    for k, v in ask("/eval").items():
        print(f"{k}: {v}")


def cmd_taste_status(a):
    for k, v in ask("/status").items():
        if k == "blocks":
            v = ", ".join(f"{b} {x:.0%}" for b, x in v.items())
        print(f"{k}: {v}")


def main():
    ap = argparse.ArgumentParser(prog="tg.py", description="TubeGrab library and playlists.")
    sub = ap.add_subparsers(dest="cmd", required=True)
    sub.add_parser("stats", help="overview").set_defaults(fn=cmd_stats)

    al = sub.add_parser("albums", help="albums and singles folders")
    al.add_argument("--genre", action="append", help="any genre containing this (repeat: any of them)")
    al.add_argument("--artist", action="append")
    al.add_argument("--years", help="1990-1999, or 1994")
    al.add_argument("--fav", action="store_true", help="hearted albums only")
    al.add_argument("--disliked", action="store_true", help="disliked albums (or by disliked artists) only")
    al.add_argument("--limit", type=int, default=400)
    al.set_defaults(fn=cmd_albums)

    so = sub.add_parser("songs", help="songs, filtered")
    so.add_argument("--genre", action="append", help="its album/artist has a genre containing this (repeat: any)")
    so.add_argument("--not-genre", action="append")
    so.add_argument("--artist", action="append", help="artist contains this (repeat: any)")
    so.add_argument("--not-artist", action="append")
    so.add_argument("--album", action="append")
    so.add_argument("--q", help="words in title / artist / album (all of them)")
    so.add_argument("--years", help="1990-1999, or 1994")
    so.add_argument("--fav", action="store_true", help="hearted songs")
    so.add_argument("--fav-any", action="store_true", help="hearted songs, or songs of hearted albums / artists")
    so.add_argument("--disliked", action="store_true", help="only disliked songs, or songs of disliked albums / artists")
    so.add_argument("--with-disliked", action="store_true", help="don't leave disliked songs out")
    so.add_argument("--min-plays", type=int, default=0)
    so.add_argument("--unplayed", action="store_true", help="never played")
    so.add_argument("--not-since", type=int, metavar="DAYS", help="not played in the last DAYS days (or never)")
    so.add_argument("--min-minutes", type=float)
    so.add_argument("--max-minutes", type=float)
    so.add_argument("--sort", choices=["artist", "title", "year", "plays", "played", "random"], default="artist")
    so.add_argument("--seed", type=int)
    so.add_argument("--limit", type=int, default=300)
    so.set_defaults(fn=cmd_songs)

    sub.add_parser("playlists", help="your playlists").set_defaults(fn=cmd_playlists)
    sh = sub.add_parser("show", help="one playlist")
    sh.add_argument("id")
    sh.add_argument("--notes", action="store_true", help="print the notes too")
    sh.set_defaults(fn=cmd_show)
    cr = sub.add_parser("create", help="new playlist from song ids")
    cr.add_argument("title")
    cr.add_argument("-d", "--description")
    cr.add_argument("ids", nargs="*", help="song ids; none (or -) reads them from stdin")
    cr.set_defaults(fn=cmd_create)
    for name, fn, helptext in (("add", cmd_add, "append songs"), ("replace", cmd_replace, "new song list")):
        p = sub.add_parser(name, help=helptext)
        p.add_argument("id")
        p.add_argument("ids", nargs="*")
        p.set_defaults(fn=fn)
    rn = sub.add_parser("rename", help="new title / description")
    rn.add_argument("id")
    rn.add_argument("title")
    rn.add_argument("-d", "--description")
    rn.set_defaults(fn=cmd_rename)
    no = sub.add_parser("notes", help="notes on a playlist and its songs (shown in the app)")
    no.add_argument("id")
    no.add_argument("-f", "--file", help="the playlist's notes (- reads stdin); replaces them")
    no.add_argument("--songs", help='per-song notes: JSON {song id: note}, or "## <song id>" blocks (- reads stdin); merged, an empty note removes one')
    no.add_argument("--clear", action="store_true", help="remove the playlist's notes")
    no.set_defaults(fn=cmd_notes)

    sub.add_parser("dislikes", help="what the user dislikes").set_defaults(fn=cmd_dislikes)
    for name in ("dislike", "undislike"):
        p = sub.add_parser(name, help=f"{name} songs (ids), albums (keys) or artists (names)")
        p.add_argument("kind", choices=["song", "album", "artist"])
        p.add_argument("ids", nargs="+")
        p.set_defaults(fn=cmd_mark)
    de = sub.add_parser("delete", help="delete songs / albums from the library (lists them first)")
    de.add_argument("ids", nargs="*", help="song ids")
    de.add_argument("--album", action="append", metavar="KEY", help="an album's key (repeat)")
    de.add_argument("--artist", action="append", help="every album and single of this artist (repeat)")
    de.add_argument("--yes", action="store_true", help="really delete (only after the user agreed)")
    de.set_defaults(fn=cmd_delete)

    si = sub.add_parser("similar", help="songs that sound like one (taste service)")
    si.add_argument("id")
    si.add_argument("-n", type=int, default=20)
    si.add_argument("--other-artists", action="store_true", help="not the same artist")
    si.add_argument("--sound", type=float, help=SOUND_HELP)
    si.set_defaults(fn=cmd_similar)
    se = sub.add_parser("search", help="songs whose sound matches words (taste service)")
    se.add_argument("words")
    se.add_argument("-n", type=int, default=20)
    se.add_argument("--taste", type=float, default=0.0, help="0..1: blend in the user's taste")
    se.set_defaults(fn=cmd_search)
    ta = sub.add_parser("taste", help="the taste model's guesses (unmarked songs)")
    g = ta.add_mutually_exclusive_group()
    g.add_argument("--bottom", action="store_true", help="least likely to be liked")
    g.add_argument("--unsure", action="store_true", help="where a mark would teach it most")
    ta.add_argument("--all", action="store_true", help="include songs already marked")
    ta.add_argument("-n", type=int, default=30)
    ta.set_defaults(fn=cmd_taste)
    ex = sub.add_parser("explain", help="why a song scores as it does")
    ex.add_argument("id")
    ex.set_defaults(fn=cmd_explain)
    sub.add_parser("profile", help="the user's taste in words").set_defaults(fn=cmd_profile)
    mx = sub.add_parser("mix", help="build a playlist with the taste model")
    mx.add_argument("--seed", action="append", metavar="ID", help="start from / sound like this song (repeat)")
    mx.add_argument("--text", help="what it should sound like, in words")
    mx.add_argument("-n", type=int, default=20, help="songs (default 20)")
    mx.add_argument("--minutes", type=float, help="length instead of a song count")
    mx.add_argument("--taste", type=float, default=0.5, help="0..1: relevance vs the user's taste (default 0.5)")
    mx.add_argument("--discover", type=float, default=0.15, help="share of songs the model is unsure of (default 0.15)")
    mx.add_argument("--variety", type=float, default=0.3, help="push songs apart (default 0.3)")
    mx.add_argument("--per-artist", type=int, default=2)
    mx.add_argument("--per-album", type=int, default=2)
    mx.add_argument("--bpm", help="tempo range, e.g. 90-120 (half / double time counts)")
    mx.add_argument("--arc", choices=["flow", "rise", "fall", "peak"], default="flow", help="energy over the playlist")
    mx.add_argument("--fresh", action="store_true", help="nothing it recommended before")
    mx.add_argument("--no-seeds", action="store_true", help="leave the seed songs out")
    mx.add_argument("--create", action="store_true", help="save it as a playlist")
    mx.add_argument("--title")
    mx.add_argument("-d", "--description")
    mx.add_argument("--into", metavar="PLAYLIST_ID", help="replace this playlist's songs instead")
    mx.add_argument("--sound", type=float, help=SOUND_HELP)
    mx.set_defaults(fn=cmd_mix)
    di = sub.add_parser("discover", help="songs to heart or dislike, so the model learns")
    di.add_argument("-n", type=int, default=20)
    di.add_argument("--create", action="store_true")
    di.add_argument("--title")
    di.add_argument("--seed", type=int, help="vary the picks")
    di.set_defaults(fn=cmd_discover)
    sub.add_parser("changes", help="marks and plays since the last snapshot").set_defaults(fn=cmd_changes)
    sub.add_parser("feedback", help="how the playlists it made were received").set_defaults(fn=cmd_feedback)
    sub.add_parser("eval", help="how well the model predicts held-out artists").set_defaults(fn=cmd_eval)
    sub.add_parser("taste-status", help="the taste service's index and model").set_defaults(fn=cmd_taste_status)

    a, extra = ap.parse_known_args()   # (ids may come after -d too: create "T" -d "D" ID…)
    if extra and hasattr(a, "ids") and not any(x.startswith("-") and x != "-" for x in extra):
        a.ids += extra
    elif extra:
        ap.error(f"unrecognized arguments: {' '.join(extra)}")
    a.fn(a)


if __name__ == "__main__":
    main()
