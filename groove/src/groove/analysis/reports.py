"""What the analysis stages add up to: chords per bar, where the bass notes fall, and the
LAB, Markdown and MIDI reports."""

from __future__ import annotations

import io
from collections import Counter

import numpy as np

from .theory import Chord, note_name, spelled

# ---------------------------------------------------------------- positions in the bar


def slot_names(beats_per_bar: int) -> list[str]:
    """Sixteenths: 1 1e 1& 1a 2 ..."""
    return [f"{b}{s}" for b in range(1, beats_per_bar + 1) for s in ("", "e", "&", "a")]


def place(t: float, bars: list[dict]) -> tuple[int, int, float] | None:
    """(bar index, sixteenth in the bar, offset in sixteenths) of a time, or None outside
    the bars. A note just before a bar line counts for the next bar."""
    if not bars:
        return None
    starts = np.array([b["start"] for b in bars])
    i = int(np.searchsorted(starts, t, side="right")) - 1
    nxt = i + 1
    if nxt < len(bars):
        slot = (bars[nxt]["end"] - bars[nxt]["start"]) / (4 * max(1, bars[nxt]["beats"]))
        if bars[nxt]["start"] - t <= slot / 2:
            i = nxt
    if i < 0:
        return None
    bar = bars[i]
    slots = 4 * max(1, bar["beats"])
    pos = (t - bar["start"]) / (bar["end"] - bar["start"]) * slots
    if pos >= slots - 0.5 and i + 1 < len(bars):
        return None  # belongs to the next bar (handled above); the last bar keeps its tail
    k = int(round(pos))
    if k >= slots:
        return None
    return i, k, round(pos - k, 3)


def notes_with_positions(notes, bars, names) -> list[dict]:
    out = []
    for s, e, p, a in notes:
        where = place(s, bars)
        row = {"start": s, "end": e, "pitch": p, "name": note_name(p, names),
               "velocity": int(np.clip(round(30 + 97 * a), 1, 127))}
        if where is not None:
            i, k, off = where
            row.update({"bar": bars[i]["number"], "beat": k // 4 + 1, "sixteenth": k % 4 + 1, "offset": off})
        out.append(row)
    return out


def bass_rhythm(notes, bars, beats_per_bar: int | None, names) -> dict:
    """How often each sixteenth of the bar is played, notes per bar, and the commonest bars."""
    if not bars or not beats_per_bar:
        return {"bars_counted": 0}
    regular = [i for i, b in enumerate(bars) if b["beats"] == beats_per_bar]
    per_bar: dict[int, list[tuple[int, int]]] = {i: [] for i in regular}
    for s, _e, p, _a in notes:
        where = place(s, bars)
        if where and where[0] in per_bar:
            per_bar[where[0]].append((where[1], p))
    patterns = [tuple(sorted(set(v))) for v in per_bar.values()]
    n = max(1, len(patterns))
    hits = Counter(k for pat in patterns for k in {k for k, _ in pat})
    slots = slot_names(beats_per_bar)
    common = Counter(pat for pat in patterns if pat).most_common(3)
    played = [len(pat) for pat in patterns]
    return {
        "bars_counted": len(patterns),
        "notes_per_bar": round(sum(played) / n, 1),
        "grid": {slots[k]: round(hits[k] / n, 2) for k in range(len(slots))},
        "common_bars": [{"share": round(c / n, 3), "notes": [[slots[k], note_name(p, names)] for k, p in pat]}
                        for pat, c in common],
    }


# ---------------------------------------------------------------- chords on the bar grid


def chord_at(segments, a: float, b: float) -> str:
    """The label covering most of [a, b)."""
    best, most = "N", 0.0
    for s, e, label in segments:
        if e <= a:
            continue
        if s >= b:
            break
        over = min(b, e) - max(a, s)
        if over > most:
            best, most = label, over
    return best


def chord_bars(segments, rhythm: dict) -> list[dict]:
    """Per bar: the chord on each beat."""
    beats = [x["time"] for x in rhythm.get("beats", [])]
    out = []
    for bar in rhythm.get("bars", []):
        times = [t for t in beats if bar["start"] - 1e-6 <= t < bar["end"] - 1e-6] or [bar["start"]]
        edges = times + [bar["end"]]
        out.append({"number": bar["number"], "start": bar["start"],
                    "beats": [chord_at(segments, edges[i], edges[i + 1]) for i in range(len(times))]})
    return out


def cell(beat_labels: list[str], names) -> str:
    """One bar of a chart: a single symbol, or one token per beat with '.' continuing."""
    symbols = [Chord(c).symbol(names) for c in beat_labels]
    if len(set(symbols)) == 1:
        return symbols[0]
    return " ".join("." if i and s == symbols[i - 1] else s for i, s in enumerate(symbols))


def progression(chord_rows, names) -> list[dict]:
    """The commonest 2- and 4-bar chord cycles, comparing whole bars (as charted). A cycle
    of one repeated bar, or a 4-bar cycle that is a 2-bar one twice, isn't listed."""
    cells = [cell(r["beats"], names) for r in chord_rows]
    out = []
    for n in (2, 4):
        best: Counter = Counter()
        top = 0
        for phase in range(n):
            c = Counter(tuple(cells[i:i + n]) for i in range(phase, len(cells) - n + 1, n))
            k = c.most_common(1)[0][1] if c else 0
            if k > top:
                best, top = c, k
        total = max(1, sum(best.values()))
        for cyc, k in best.most_common(2):
            if k < 2 or len(set(cyc)) == 1 or (n == 4 and cyc[:2] == cyc[2:]):
                continue
            out.append({"bars": n, "chords": list(cyc), "share": round(k / total, 2)})
    return out


def chord_summary(segments, names) -> list[dict]:
    """Chords by total time."""
    time: Counter = Counter()
    for s, e, label in segments:
        if label != "N":
            time[Chord(label).symbol(names)] += e - s
    total = sum(time.values()) or 1
    return [{"chord": c, "share": round(t / total, 3)} for c, t in time.most_common() if t / total >= 0.005]


# ---------------------------------------------------------------- LAB


def lab(segments) -> str:
    """MIREX chord annotation: start, end and Harte label per line, tab-separated."""
    return "".join(f"{s:.4f}\t{e:.4f}\t{label}\n" for s, e, label in segments)


# ---------------------------------------------------------------- Markdown chart


def _clock(t: float) -> str:
    return f"{int(t // 60)}:{t % 60:04.1f}"


def chart(title: str, duration: float, rhythm: dict, key: dict | None, segments, rows, bass: dict | None,
          names, bars_per_line: int = 4) -> str:
    out = io.StringIO()
    w = out.write
    w(f"# {title}\n\n")
    facts = []
    if rhythm.get("bpm"):
        tempo = f"{rhythm['bpm']:g} BPM"
        if not rhythm["tempo_stable"]:
            tempo += f" ({rhythm['bpm_start']:g} at the start, {rhythm['bpm_end']:g} at the end)"
        facts.append(f"**Tempo:** {tempo}")
    if rhythm.get("time_signature"):
        facts.append(f"**Meter:** {rhythm['time_signature']}")
    if key:
        alt = f" or {key['or']}" if key.get("or") else ""
        facts.append(f"**Key:** {key['name']}{alt} (the notes of {key['parent_major']})")
    facts.append(f"**Length:** {_clock(duration)[:-2]}")
    w("  \n".join(facts) + "\n\n")

    if rows:
        w("## Chords\n\nBar number, time, then four bars per line. One symbol fills the bar; otherwise one per beat, "
          "with `.` holding the chord before.\n\n```\n")
        cells = [cell(r["beats"], names) for r in rows]
        width = max(8, *(len(c) for c in cells)) + 1
        pickup = rhythm.get("pickup_beats") or 0
        if pickup and rhythm.get("beats"):
            first = rhythm["beats"][0]["time"]
            w(f"{'pickup':>6}  {_clock(first):>6}  | {cell([chord_at(segments, first, rows[0]['start'])], names)}\n")
        for i in range(0, len(rows), bars_per_line):
            line = rows[i:i + bars_per_line]
            w(f"{line[0]['number']:>6}  {_clock(line[0]['start']):>6}  | "
              + " | ".join(c.ljust(width) for c in cells[i:i + bars_per_line]) + " |\n")
        w("```\n\n")
        prog = progression(rows, names)
        if prog:
            w("**Most common cycles:** " + "; ".join(
                f"{' | '.join(p['chords'])} ({round(p['share'] * 100)}% of {p['bars']}-bar groups)" for p in prog) + "\n\n")
    summary = chord_summary(segments, names)
    if summary:
        w("**Chords by time:** " + ", ".join(f"{c['chord']} {round(c['share'] * 100)}%" for c in summary[:8]) + "\n\n")

    if bass and bass.get("bars_counted"):
        w("## Bass\n\n")
        if key and key.get("bass_notes"):
            w("**Notes:** " + ", ".join(f"{n['note']} {round(n['share'] * 100)}%" for n in key["bass_notes"]) + "  \n")
        if bass.get("range"):
            w(f"**Range:** {bass['range'][0]} to {bass['range'][1]}  \n")
        w(f"**Notes per bar:** {bass['notes_per_bar']:g}\n\n")
        grid = bass["grid"]
        w("**Where the notes fall** (share of bars with a note on each sixteenth):\n\n")
        heads = list(grid)
        w("| " + " | ".join(heads) + " |\n|" + "---|" * len(heads) + "\n")
        w("| " + " | ".join(f"{round(v * 100)}" for v in grid.values()) + " |\n\n")
        for i, cb in enumerate(bass.get("common_bars", [])[:2]):
            label = "Commonest bar" if i == 0 else "Next"
            w(f"**{label}** ({round(cb['share'] * 100)}% of bars): "
              + ", ".join(f"{n} on {s}" for s, n in cb["notes"]) + "\n\n")
    return out.getvalue()


# ---------------------------------------------------------------- MIDI

TPB = 480


class TempoMap:
    """Seconds <-> ticks with tick 0 at the song's start and one beat of the song = one
    quarter note, so a DAW's bars line up with the song's when the MIDI file and the audio
    both start at zero. From the first downbeat on, every detected beat is an anchor.
    Whatever comes before it becomes as many beats as fit at the opening tempo: none (the
    downbeat moves to zero), a pickup measure, or whole bars plus a pickup."""

    def __init__(self, rhythm: dict):
        beats = [b["time"] for b in rhythm.get("beats", [])]
        self.per_bar = rhythm.get("beats_per_bar") or 4
        self.time_signatures = [(0, self.per_bar)]
        if len(beats) < 2:
            self.anchors = [(0.0, 0), (0.5, TPB)]  # 120 BPM
            return
        down = rhythm.get("first_downbeat")
        down = beats[0] if down is None else down
        song = [t for t in beats if t >= down - 1e-6]
        if len(song) < 2:
            song = beats
        ibi = song[1] - song[0]
        lead = int(round(song[0] / ibi))
        if lead == 0:  # the first downbeat is (almost) at zero
            self.anchors = [(0.0, 0)] + [(t, i * TPB) for i, t in enumerate(song[1:], 1)]
            return
        self.anchors = [(0.0, 0)] + [(t, (lead + i) * TPB) for i, t in enumerate(song)]
        pickup = lead % self.per_bar
        if pickup:
            self.time_signatures = [(0, pickup), (pickup * TPB, self.per_bar)]

    def ticks(self, t: float) -> int:
        a = self.anchors
        if t <= a[0][0]:
            return a[0][1]
        for (t0, k0), (t1, k1) in zip(a, a[1:]):
            if t < t1:
                return int(round(k0 + (t - t0) / (t1 - t0) * (k1 - k0)))
        (tp, kp), (t0, k0) = a[-2], a[-1]
        return int(round(k0 + (t - t0) / (t0 - tp) * (k0 - kp)))

    def tempo_events(self):
        """(tick, microseconds per quarter) at every anchor, merged when equal."""
        out = []
        for (t0, k0), (t1, k1) in zip(self.anchors, self.anchors[1:]):
            us = max(1, int(round((t1 - t0) / (k1 - k0) * TPB * 1e6)))
            if not out or out[-1][1] != us:
                out.append((k0, us))
        return out


def midi(rhythm: dict, title: str, bass_notes=None, chord_segments=None, names=None) -> bytes:
    """Format 1 MIDI: a tempo track that follows the song's beats, the bass line (channel 1,
    finger bass), and, when given, the chords (channel 2, piano, with names as markers)."""
    import mido

    names = names or spelled(None)
    tm = TempoMap(rhythm)
    mf = mido.MidiFile(type=1, ticks_per_beat=TPB)
    meta = mido.MidiTrack()
    meta.append(mido.MetaMessage("track_name", name=title[:120], time=0))
    _append(meta, [(k, mido.MetaMessage("time_signature", numerator=n, denominator=4, time=0)) for k, n in tm.time_signatures]
            + [(k, mido.MetaMessage("set_tempo", tempo=min(us, 16_777_215), time=0)) for k, us in tm.tempo_events()])
    mf.tracks.append(meta)

    def notes_track(name, program, channel, notes, markers=()):
        tr = mido.MidiTrack()
        tr.append(mido.MetaMessage("track_name", name=name, time=0))
        tr.append(mido.Message("program_change", program=program, channel=channel, time=0))
        ev = []
        for s, e, p, vel in notes:
            a, b = tm.ticks(s), tm.ticks(e)
            if b <= a:
                b = a + 1
            ev.append((a, 1, mido.Message("note_on", note=p, velocity=vel, channel=channel, time=0)))
            ev.append((b, 0, mido.Message("note_off", note=p, velocity=0, channel=channel, time=0)))
        for t, text in markers:
            ev.append((tm.ticks(t), 2, mido.MetaMessage("marker", text=text, time=0)))
        ev.sort(key=lambda x: (x[0], x[1]))  # note-offs before note-ons at the same tick
        _append(tr, [(k, m) for k, _o, m in ev])
        mf.tracks.append(tr)

    if bass_notes:
        notes_track("Bass", 33, 0, [(n["start"], n["end"], n["pitch"], n["velocity"]) for n in bass_notes])
    if chord_segments:
        voiced, markers = [], []
        for s, e, label in chord_segments:
            c = Chord(label)
            if not c.is_chord:
                continue
            markers.append((s, c.symbol(names)))
            root = 48 + c.root  # C3..B3
            for iv in c.intervals:
                voiced.append((s, e, root + iv, 70))
            if c.bass is not None and c.bass != c.root:
                voiced.append((s, e, 36 + c.bass, 70))
        notes_track("Chords", 0, 1, voiced, markers)
    buf = io.BytesIO()
    mf.save(file=buf)
    return buf.getvalue()


def _append(track, events):
    import mido

    events = sorted(events, key=lambda x: x[0])
    now = 0
    for tick, msg in events:
        track.append(msg.copy(time=tick - now))
        now = tick
    track.append(mido.MetaMessage("end_of_track", time=0))
