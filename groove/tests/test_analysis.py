"""The analysis stages and reports on synthetic data, and the analysis commands with the
models replaced by fakes (CPU only, no downloads)."""

import io
import json

import mido
import numpy as np
import pytest

from groove import models
from groove.analysis import bass, chordformer, key, pipeline, reports, rhythm
from groove.analysis.theory import COMMON, FLAT, SHARP, Chord
from groove.analysis.vendor.xhmm import XHMMDecoder

from conftest import run

# ---------------------------------------------------------------- chord symbols


@pytest.mark.parametrize("label, symbol, pcs", [
    ("Eb:min7", "Ebm7", [1, 3, 6, 10]),
    ("A:7", "A7", [1, 4, 7, 9]),
    ("A:7/3", "A7/C#", [1, 4, 7, 9]),
    ("C:maj/5", "C/G", [0, 4, 7]),
    ("C:maj", "C", [0, 4, 7]),
    ("C:sus4(b7)", "C7sus4", [0, 5, 7, 10]),
    ("C:hdim7", "Cm7b5", [0, 3, 6, 10]),
    ("C:min(9)", "Cm(add 9)", [0, 2, 3, 7]),
    ("N", "N.C.", []),
])
def test_chord_symbols(label, symbol, pcs):
    names = SHARP if "#" in symbol else FLAT
    c = Chord(label)
    assert c.symbol(names) == symbol
    assert c.pitch_classes() == pcs


# ---------------------------------------------------------------- the chord HMM


def component_probs(frames):
    """Near one-hot component distributions for a list of (triad index, bass index) per frame."""
    T = len(frames)
    shapes = [chordformer.BASS_SLICE_BEGIN, 13, 4, 4, 3, 3]
    probs = [np.full((T, n), 0.02 / n) for n in shapes]
    for t, (triad, bass_) in enumerate(frames):
        probs[0][t, triad] += 0.98
        probs[1][t, bass_] += 0.98
        for p in probs[2:]:
            p[t, 0] += 0.98  # no 7th, 9th, 11th or 13th
    return probs


def test_hmm_decodes_chords_and_merges_frames():
    c_major = (1, 1)  # triad id (maj-1)*12+1+root, bass id root+1
    a_minor = (1 * 12 + 1 + 9, 10)
    probs = component_probs([c_major] * 50 + [a_minor] * 50)
    segs = XHMMDecoder("submission").segments(probs, 0.1)
    # the decoder starts every song on N for one frame, as the original does
    assert [s[2] for s in segs] == ["N", "C:maj", "A:min"]
    assert segs[1][1] == pytest.approx(5.0) and segs[2][1] == pytest.approx(10.0)


def test_hmm_ignores_a_one_frame_blip():
    c_major, g_major = (1, 1), (8, 8)
    probs = component_probs([c_major] * 30 + [g_major] + [c_major] * 30)
    assert [s[2] for s in XHMMDecoder().segments(probs, 0.1)] == ["N", "C:maj"]


# ---------------------------------------------------------------- beats and bars


def grid(bpm=120.0, beats=33, start=0.5, per_bar=4, pickup=1):
    ibi = 60 / bpm
    times = [round(start + i * ibi, 4) for i in range(beats)]
    downs = [t for i, t in enumerate(times) if i >= pickup and (i - pickup) % per_bar == 0]
    return times, downs


def test_rhythm_describes_tempo_meter_pickup_and_bars():
    times, downs = grid()
    r = rhythm.describe(times, downs)
    assert (r["bpm"], r["beats_per_bar"], r["time_signature"], r["pickup_beats"]) == (120.0, 4, "4/4", 1)
    assert r["tempo_stable"] and r["bar_count"] == 8 and r["irregular_bars"] == []
    assert [b["position"] for b in r["beats"][:6]] == [None, 1, 2, 3, 4, 1]
    assert r["bars"][0] == {"start": 1.0, "beats": 4, "number": 1, "end": 3.0}


def test_rhythm_notices_a_drifting_tempo():
    times = list(np.cumsum([0.5] + [60 / (100 + i * 0.2) for i in range(80)]))
    r = rhythm.describe([round(t, 4) for t in times], [round(t, 4) for t in times[::4]])
    assert not r["tempo_stable"] and r["bpm_start"] < r["bpm_end"]


# ---------------------------------------------------------------- key and mode


def dorian_song(centre_note="E", other="A", other_share=0.0, bars=40):
    """D major's notes in the chroma; the bass on centre_note (or other) on each One."""
    names = list(COMMON)
    chroma = np.zeros(12)
    chroma[[2, 4, 6, 7, 9, 11, 1]] = 1.0  # D E F# G A B C#
    r = rhythm.describe(*grid(pickup=0, beats=bars * 4 + 1))
    notes = []
    for i, bar in enumerate(r["bars"]):
        root = other if i < bars * other_share else centre_note
        midi = 28 + (names.index(root) - 4) % 12
        notes.append((bar["start"], bar["start"] + 0.2, midi, 0.8))
        notes.append((bar["start"] + 0.75, bar["start"] + 0.9, 38, 0.5))  # a passing D
    return chroma, notes, r["bars"]


def test_key_finds_a_dorian_vamp():
    k = key.estimate(*dorian_song())
    assert (k["name"], k["key"], k["mode"], k["parent_major"]) == ("E Dorian", "E minor", "dorian", "D major")
    assert k["scale"] == ["E", "F#", "G", "A", "B", "C#", "D"]
    assert k["or"] is None


def test_key_reports_a_near_tie_between_centres():
    k = key.estimate(*dorian_song(other_share=0.48))
    assert {k["name"], k["or"]} == {"E Dorian", "A Mixolydian"}


def test_key_spells_flat_keys_with_flats():
    chroma = np.zeros(12)
    chroma[[1, 3, 5, 6, 8, 10, 0]] = 1  # Db major
    r = rhythm.describe(*grid(pickup=0))
    notes = [(b["start"], b["start"] + 0.3, 39, 0.8) for b in r["bars"]]  # Eb on the One
    k = key.estimate(chroma, notes, r["bars"])
    assert (k["name"], k["parent_major"]) == ("Eb Dorian", "Db major")


# ---------------------------------------------------------------- bass line


def test_monophonic_keeps_the_lowest_and_drops_quiet_and_overlap():
    events = [
        (1.00, 1.40, 40, 0.8), (1.01, 1.30, 52, 0.7),  # E2 with its octave overtone
        (1.50, 1.90, 43, 0.6),
        (1.60, 1.70, 45, 0.05),  # too quiet
        (1.80, 2.20, 45, 0.7),  # starts before the G ends
    ] + [(3 + i, 3.2 + i, 40, 0.6) for i in range(6)]
    line = bass.monophonic(events)
    assert [p for _, _, p, _ in line[:3]] == [40, 43, 45]
    assert line[1][1] == 1.8  # the G stops where the A starts
    assert all(b[0] >= a[1] for a, b in zip(line, line[1:]))


# ---------------------------------------------------------------- reports


def test_bass_rhythm_grid_and_positions():
    r = rhythm.describe(*grid(pickup=0))
    ibi = 0.5
    notes = []
    for b in r["bars"]:
        notes += [(b["start"], b["start"] + 0.1, 40, 0.8), (b["start"] + 1.75 * ibi, b["start"] + 2 * ibi, 43, 0.6)]
    g = reports.bass_rhythm(notes, r["bars"], 4, SHARP)
    assert g["grid"]["1"] == 1.0 and g["grid"]["2a"] == 1.0 and g["grid"]["3"] == 0.0
    assert g["notes_per_bar"] == 2.0 and g["common_bars"][0]["notes"] == [["1", "E2"], ["2a", "G2"]]
    rows = reports.notes_with_positions(notes[:2], r["bars"], SHARP)
    assert [(n["bar"], n["beat"], n["sixteenth"]) for n in rows] == [(1, 1, 1), (1, 2, 4)]


def test_a_note_just_before_the_bar_line_belongs_to_the_next_bar():
    r = rhythm.describe(*grid(pickup=0))
    early = r["bars"][1]["start"] - 0.02
    assert reports.place(early, r["bars"])[:2] == (1, 0)


def test_chart_cells_and_cycles():
    r = rhythm.describe(*grid(pickup=0))
    segs = []
    for b in r["bars"]:
        mid = b["start"] + 1.0
        segs += [[b["start"], mid, "E:min7"], [mid, b["end"], "A:7"]]
    rows = reports.chord_bars(segs, r)
    assert rows[0]["beats"] == ["E:min7", "E:min7", "A:7", "A:7"]
    assert reports.cell(rows[0]["beats"], SHARP) == "Em7 . A7 ."
    assert reports.cell(["E:min7"] * 4, SHARP) == "Em7"
    assert reports.progression(rows, SHARP) == []  # the same bar throughout: no cycle to report
    for row in rows[1::2]:
        row["beats"] = ["B:min7"] * 4
    assert reports.progression(rows, SHARP) == [{"bars": 2, "chords": ["Em7 . A7 .", "Bm7"], "share": 1.0}]
    assert reports.progression(rows[:1], SHARP) == []  # fewer bars than a cycle (crashed once)


def test_lab_lines():
    assert reports.lab([[0.0, 1.5, "N"], [1.5, 3.25, "Eb:min7"]]) == "0.0000\t1.5000\tN\n1.5000\t3.2500\tEb:min7\n"


def test_tempo_map_puts_beats_on_quarter_notes_and_a_pickup_measure():
    times, downs = grid(start=0.5, pickup=1)  # a beat at 0.5 s, the first downbeat at 1.0 s
    tm = reports.TempoMap(rhythm.describe(times, downs))
    assert tm.ticks(0.0) == 0
    assert tm.ticks(1.0) == 2 * reports.TPB  # [0, 1 s) is two beats at the opening tempo
    assert tm.ticks(3.0) == 6 * reports.TPB  # the second downbeat: one bar later
    assert tm.time_signatures == [(0, 2), (2 * reports.TPB, 4)]
    assert tm.tempo_events() == [(0, 500000)]


def test_tempo_map_moves_a_downbeat_near_zero_to_zero():
    times, downs = grid(start=0.05, pickup=0)
    tm = reports.TempoMap(rhythm.describe(times, downs))
    assert tm.ticks(0.0) == 0 and tm.ticks(0.55) == reports.TPB and tm.time_signatures == [(0, 4)]


def test_midi_file_has_tempo_bass_and_chords():
    times, downs = grid(pickup=0, start=0.0)
    r = rhythm.describe(times, downs)
    notes = reports.notes_with_positions([(0.0, 0.4, 40, 0.8), (0.5, 0.9, 43, 0.6)], r["bars"], SHARP)
    data = reports.midi(r, "song", bass_notes=notes, chord_segments=[[0.0, 2.0, "E:min7"]], names=SHARP)
    m = mido.MidiFile(file=io.BytesIO(data))
    assert [t.name for t in m.tracks] == ["song", "Bass", "Chords"]
    tempo = [x for x in m.tracks[0] if x.type == "set_tempo"]
    assert round(60e6 / tempo[0].tempo) == 120
    ons, now = [], 0
    for x in m.tracks[1]:
        now += x.time
        if x.type == "note_on":
            ons.append((now, x.note))
    assert ons == [(0, 40), (480, 43)]
    chord_notes = sorted(x.note for x in m.tracks[2] if x.type == "note_on")
    assert chord_notes == [52, 55, 59, 62]  # E G B D around C3
    assert [x.text for x in m.tracks[2] if x.type == "marker"] == ["Em7"]


def test_chart_markdown_has_the_essentials():
    times, downs = grid(pickup=0)
    r = rhythm.describe(times, downs)
    segs = [[0.0, 20.0, "E:min7"]]
    rows = reports.chord_bars(segs, r)
    k = key.estimate(*dorian_song())
    b = reports.bass_rhythm([(x["start"], x["start"] + 0.1, 40, 0.8) for x in r["bars"]], r["bars"], 4, SHARP)
    b["range"] = ["E2", "E2"]
    md = reports.chart("Song", 16.0, r, k, segs, rows, b, SHARP)
    assert md.startswith("# Song\n")
    assert "**Tempo:** 120 BPM" in md and "**Key:** E Dorian (the notes of D major)" in md
    assert "     1  0:00.5  | Em7" in md and "| 1 | 1e | 1& |" in md


# ---------------------------------------------------------------- the commands, models faked

TRACKED = {"beats": 0, "chords": 0, "bass": 0}


@pytest.fixture
def fake_models(monkeypatch, fake_backend):
    for k in TRACKED:
        TRACKED[k] = 0
    monkeypatch.setattr(models, "ensure", lambda m: False)

    def track(audio, checkpoint, device):
        TRACKED["beats"] += 1
        print("model chatter on stdout")
        times, downs = grid(pickup=0, start=0.0, beats=5)
        return times, downs

    class FakeEnsemble:
        def __init__(self, paths, device):
            pass

        def probabilities(self, cqt):
            TRACKED["chords"] += 1
            return component_probs([(1, 1)] * len(cqt))

    def transcribe(stem, rate):
        TRACKED["bass"] += 1
        return [(0.0, 0.4, 36, 0.8), (0.5, 0.9, 43, 0.6)]

    monkeypatch.setattr(rhythm, "track", track)
    monkeypatch.setattr(chordformer, "Ensemble", FakeEnsemble)
    monkeypatch.setattr(chordformer, "features", lambda mono: np.zeros((86, chordformer.SPEC_DIM), np.float32))
    monkeypatch.setattr(bass, "transcribe", transcribe)
    return TRACKED


def test_tempo_command_and_its_cache(capsys, song, fake_models):
    code, r = run(capsys, "tempo", song)
    assert code == 0 and r["command"] == "tempo" and r["bpm"] == 120.0 and r["cache_hit"] is False
    assert r["beats"][0] == {"time": 0.0, "position": 1}
    code, r = run(capsys, "tempo", song)
    assert r["cache_hit"] is True and fake_models["beats"] == 1


def test_no_cache_neither_reads_nor_writes(capsys, song, fake_models, isolated_cache):
    run(capsys, "tempo", song, "--no-cache")
    run(capsys, "tempo", song, "--no-cache")
    assert fake_models["beats"] == 2
    assert not (isolated_cache / "analysis").exists()


def test_chords_command_writes_a_lab(capsys, song, fake_models):
    code, r = run(capsys, "chords", song)
    lab = song.with_name("song.chords.lab")
    assert code == 0 and r["outputs"] == [str(lab)]
    assert r["chords"][1]["label"] == "C:maj" and lab.read_text().splitlines()[1].endswith("\tC:maj")
    code, r = run(capsys, "chords", song)
    assert (code, r["code"]) == (6, "OUTPUT_EXISTS")
    code, r = run(capsys, "chords", song, "--overwrite", "--vocabulary", "ismir2017")
    assert code == 0 and r["vocabulary"] == "ismir2017" and fake_models["chords"] == 2


def test_chords_output_must_be_a_lab(capsys, song, fake_models, tmp_path):
    code, r = run(capsys, "chords", song, "-o", tmp_path / "x.txt")
    assert (code, r["code"]) == (2, "UNSUPPORTED_OUTPUT_FORMAT")
    code, r = run(capsys, "chords", song, "-o", tmp_path / "x.lab", "--output-dir", tmp_path)
    assert (code, r["code"]) == (2, "INVALID_ARGUMENTS")


def test_transcribe_needs_the_instrument(capsys, song, fake_models):
    code, r = run(capsys, "transcribe", song)
    assert (code, r["code"]) == (2, "INVALID_ARGUMENTS")
    code, r = run(capsys, "transcribe", song, "--instrument", "guitar")
    assert (code, r["code"]) == (2, "INVALID_ARGUMENTS")


def test_transcribe_writes_midi_and_places_notes(capsys, song, fake_models, tmp_path):
    out = tmp_path / "line.mid"
    code, r = run(capsys, "transcribe", song, "--instrument", "bass", "-o", out)
    assert code == 0 and r["outputs"] == [str(out)] and r["note_count"] == 2
    assert [(n["name"], n["bar"], n["beat"]) for n in r["notes"]] == [("C2", 1, 1), ("G2", 1, 2)]
    m = mido.MidiFile(out)
    assert [x.note for x in m.tracks[1] if x.type == "note_on"] == [36, 43]


def test_analyze_writes_every_report(capsys, song, fake_models, tmp_path):
    d = tmp_path / "reports"
    code, r = run(capsys, "analyze", song, "--output-dir", d)
    assert code == 0, r
    names = sorted(p.name for p in d.iterdir())
    assert names == ["song.analysis.json", "song.bass.mid", "song.chart.md", "song.chords.lab"]
    assert r["tempo"]["bpm"] == 120.0 and r["key"]["name"] and r["chords"][0]["chord"] == "C"
    full = json.loads((d / "song.analysis.json").read_text())
    assert full["chords"][1]["label"] == "C:maj" and full["bass"]["notes"][0]["name"] == "C2"
    assert full["chord_bars"][0]["chart"] == "C"
    assert fake_models == {"beats": 1, "chords": 1, "bass": 1}


def test_analyze_report_selection_and_collisions(capsys, song, fake_models, tmp_path):
    code, r = run(capsys, "analyze", song, "--reports", "md,lab", "--output-dir", tmp_path / "a")
    assert code == 0 and [p.rsplit(".", 2)[-2] for p in r["outputs"]] == ["chords", "chart"]
    code, r = run(capsys, "analyze", song, "--reports", "md,pdf")
    assert (code, r["code"]) == (2, "INVALID_ARGUMENTS")
    (tmp_path / "b").mkdir()
    (tmp_path / "b" / "song.bass.mid").write_text("mine")
    code, r = run(capsys, "analyze", song, "--output-dir", tmp_path / "b")
    assert (code, r["code"]) == (6, "OUTPUT_EXISTS")
    assert sorted(p.name for p in (tmp_path / "b").iterdir()) == ["song.bass.mid"]  # checked before any work
    assert fake_models["beats"] == 1


def test_analysis_needs_cuda_unless_cpu_is_asked(capsys, song, fake_models, monkeypatch):
    import torch

    monkeypatch.setattr(torch.cuda, "is_available", lambda: False)
    code, r = run(capsys, "tempo", song)
    assert (code, r["code"]) == (4, "CUDA_UNAVAILABLE")


def test_missing_input(capsys, tmp_path, fake_models):
    code, r = run(capsys, "key", tmp_path / "nope.m4a")
    assert (code, r["code"], r["command"]) == (3, "INPUT_NOT_FOUND", "key")


def test_inference_errors_are_reported(capsys, song, fake_models, monkeypatch):
    def boom(*a):
        raise RuntimeError("kaput")

    monkeypatch.setattr(rhythm, "track", boom)
    code, r = run(capsys, "tempo", song)
    assert (code, r["code"]) == (5, "INFERENCE_FAILED") and "kaput" in r["message"]


def test_models_list_includes_the_analysis_models(capsys):
    code, r = run(capsys, "models", "list")
    ids = {m["id"]: m for m in r["models"]}
    assert set(ids) == {"bs-roformer-sw", "chordformer", "beat-this", "basic-pitch"}
    assert ids["chordformer"]["task"] == "chords" and len(ids["chordformer"]["files"]) == 5
    assert ids["basic-pitch"]["bundled"] and ids["basic-pitch"]["verified"]


def test_analysis_download_rejects_a_wrong_file(monkeypatch, tmp_path):
    m = models.AnalysisModel(id="toy", name="toy", task="x", sha256={"w.bin": "0" * 64},
                             urls={"w.bin": (tmp_path / "w.bin").as_uri()}, source="", licence="")
    (tmp_path / "w.bin").write_bytes(b"not the pinned weights")
    with pytest.raises(models.GrooveError) as e:
        models.ensure(m)
    assert e.value.code == "MODEL_CHECKSUM_MISMATCH"
    assert not list(m.directory().iterdir())  # nothing half-written is kept


def test_stage_keys_change_with_settings(song, fake_models):
    s = pipeline.Song(song, "cuda", True)
    assert s._key("chords:submission", {"vocabulary": "submission"}) != s._key("chords:full", {"vocabulary": "full"})


# ---------------------------------------------------------------- tracker clean-up


def test_a_stretch_tracked_at_double_tempo_is_thinned():
    slow = [round(0.5 + i * 0.72, 4) for i in range(40)]  # 83 BPM
    fast = [round(slow[-1] + 0.36 * (i + 1), 4) for i in range(40)]  # the same tempo, read as 8ths
    after = [round(fast[-1] + 0.72 * (i + 1), 4) for i in range(40)]
    beats = slow + fast + after
    kept, dropped = rhythm.single_level(beats)
    assert dropped == 20 and kept == slow + fast[1::2] + after
    r = rhythm.describe(beats, beats[::4])
    assert r["bpm"] == pytest.approx(83.3, abs=0.1) and r["beats_dropped"] == 20


def test_scattered_wrong_downbeats_dont_break_the_bars():
    times, downs = grid(pickup=0, beats=65)
    noisy = sorted(set(downs) - {downs[5]} | {times[22], times[23]})  # one missed, two misplaced
    r = rhythm.describe(times, noisy)
    assert r["irregular_bars"] == [] and [b["start"] for b in r["bars"]] == downs


def test_a_confirmed_phase_change_is_followed():
    times, _ = grid(pickup=0, beats=42)
    downs = [times[i] for i in (0, 4, 8, 12, 14, 18, 22, 26, 30, 34, 38)]  # a real 2-beat bar at 12
    r = rhythm.describe(times, downs)
    assert r["irregular_bars"] == [4] and r["bars"][3]["beats"] == 2


def test_chords_decide_between_two_scales_the_audio_leaves_tied():
    chroma = np.zeros(12)
    chroma[[11, 1, 2, 4, 6, 9]] = 1.0  # B C# D E F# A: in both D major and A major
    chroma[[7, 8]] = 0.3  # G and G# equally faint
    r = rhythm.describe(*grid(pickup=0))
    notes = [(b["start"], b["start"] + 0.3, 35, 0.8) for b in r["bars"]]  # B on the One
    chords = [[0.0, 4.0, "B:min"], [4.0, 6.0, "E:min7"], [6.0, 8.0, "G:maj/2"], [8.0, 16.0, "B:min"]]
    k = key.estimate(chroma, notes, r["bars"], chords)
    assert (k["name"], k["parent_major"]) == ("B minor", "D major")


def test_chord_time_and_the_bass_share_the_centre():
    chroma = np.zeros(12)
    chroma[[2, 4, 6, 7, 9, 11, 1]] = 1.0
    r = rhythm.describe(*grid(pickup=0, beats=41))
    notes = [(b["start"], b["start"] + 0.3, 30 if i % 5 else 35, 0.8) for i, b in enumerate(r["bars"])]  # F# mostly
    chords = [[b["start"], b["end"], "B:min"] for b in r["bars"]]
    k = key.estimate(chroma, notes, r["bars"], chords)
    assert k["tonic"] == "B" and k["or"] is None and k["centre_basis"] == "bass on the one and chord roots"
