"""Note names, scales, modes and chord symbols."""

from __future__ import annotations

SHARP = ("C", "C#", "D", "D#", "E", "F", "F#", "G", "G#", "A", "A#", "B")
FLAT = ("C", "Db", "D", "Eb", "E", "F", "Gb", "G", "Ab", "A", "Bb", "B")
COMMON = ("C", "C#", "D", "Eb", "E", "F", "F#", "G", "Ab", "A", "Bb", "B")  # when the key isn't known
# major scales written with flats: F, Bb, Eb, Ab, Db, Gb
FLAT_PARENTS = frozenset({5, 10, 3, 8, 1, 6})
MAJOR_STEPS = (0, 2, 4, 5, 7, 9, 11)
# the mode of each degree of a major scale, by its distance from the parent's tonic
MODES = {0: "ionian", 2: "dorian", 4: "phrygian", 5: "lydian", 7: "mixolydian", 9: "aeolian", 11: "locrian"}
MINOR_MODES = frozenset({"dorian", "phrygian", "aeolian", "locrian"})
MODE_NAMES = {"ionian": "major", "aeolian": "minor"}  # the usual names


def pc(name: str) -> int:
    """Pitch class of a note name such as Eb, F#, B."""
    base = "C D EF G A B".index(name[0].upper())
    for ch in name[1:]:
        base += {"#": 1, "b": -1}[ch]
    return base % 12


def spelled(parent: int | None):
    """The note-name table for a key: flats for flat parent scales, otherwise sharps; the
    commonest names when the key isn't known."""
    if parent is None:
        return COMMON
    return FLAT if parent % 12 in FLAT_PARENTS else SHARP


def note_name(midi: int, names=SHARP) -> str:
    """MIDI note number as a name with octave (40 = E2, the bass's open E is E1 = 28)."""
    return f"{names[midi % 12]}{midi // 12 - 1}"


def scale(parent: int) -> list[int]:
    return [(parent + s) % 12 for s in MAJOR_STEPS]


# Harte shorthand -> (symbol suffix, intervals in semitones above the root)
QUALITIES = {
    "maj": ("", (0, 4, 7)), "min": ("m", (0, 3, 7)), "dim": ("dim", (0, 3, 6)), "aug": ("aug", (0, 4, 8)),
    "sus2": ("sus2", (0, 2, 7)), "sus4": ("sus4", (0, 5, 7)), "5": ("5", (0, 7)), "1": ("(no 3rd, 5th)", (0,)),
    "maj6": ("6", (0, 4, 7, 9)), "min6": ("m6", (0, 3, 7, 9)),
    "7": ("7", (0, 4, 7, 10)), "maj7": ("maj7", (0, 4, 7, 11)), "min7": ("m7", (0, 3, 7, 10)),
    "minmaj7": ("m(maj7)", (0, 3, 7, 11)), "dim7": ("dim7", (0, 3, 6, 9)), "hdim7": ("m7b5", (0, 3, 6, 10)),
    "9": ("9", (0, 4, 7, 10, 14)), "maj9": ("maj9", (0, 4, 7, 11, 14)), "min9": ("m9", (0, 3, 7, 10, 14)),
    "11": ("11", (0, 4, 7, 10, 14, 17)), "min11": ("m11", (0, 3, 7, 10, 14, 17)),
    "13": ("13", (0, 4, 7, 10, 14, 17, 21)), "maj13": ("maj13", (0, 4, 7, 11, 14, 17, 21)),
    "min13": ("m13", (0, 3, 7, 10, 14, 17, 21)),
}
DEGREES = {"1": 0, "b2": 1, "2": 2, "#2": 3, "b3": 3, "3": 4, "4": 5, "#4": 6, "b5": 6, "5": 7, "#5": 8,
           "b6": 8, "6": 9, "bb7": 9, "b7": 10, "7": 11, "b9": 13, "9": 14, "#9": 15, "11": 17, "#11": 18,
           "b13": 20, "13": 21}
SUS4_SEVENTH = {"sus4(b7)": ("7sus4", (0, 5, 7, 10)), "sus4(b7,9)": ("9sus4", (0, 5, 7, 10, 14))}


class Chord:
    """A Harte-syntax chord label (C:min7, Ab:7/3, N) with a readable symbol and its notes."""

    def __init__(self, label: str):
        self.label = label
        self.root: int | None = None
        self.bass: int | None = None
        self.quality = ""
        self.intervals: tuple[int, ...] = ()
        if label in ("N", "X") or ":" not in label:
            return
        root, rest = label.split(":", 1)
        self.root = pc(root)
        bass = None
        if "/" in rest:
            rest, bass = rest.split("/", 1)
        if rest in SUS4_SEVENTH:
            self.quality, self.intervals = SUS4_SEVENTH[rest]
        else:
            base, adds = rest, ""
            if "(" in rest and rest.endswith(")"):
                base, adds = rest[:-1].split("(", 1)
            suffix, ivs = QUALITIES.get(base or "maj", ("", (0, 4, 7)))
            ivs = list(ivs)
            extra = []
            for a in filter(None, adds.split(",")):
                if a.startswith("*"):
                    ivs = [i for i in ivs if i % 12 != DEGREES.get(a[1:], -1) % 12]
                elif a in DEGREES:
                    ivs.append(DEGREES[a])
                    extra.append(a)
            self.quality = suffix + (f"(add {','.join(extra)})" if extra else "")
            self.intervals = tuple(ivs)
        self.bass = (self.root + DEGREES.get(bass, 0)) % 12 if bass else None

    @property
    def is_chord(self) -> bool:
        return self.root is not None

    def pitch_classes(self) -> list[int]:
        if self.root is None:
            return []
        return sorted({(self.root + i) % 12 for i in self.intervals} | ({self.bass} if self.bass is not None else set()))

    def symbol(self, names=FLAT) -> str:
        """Em7, Ab7/C, N.C."""
        if self.label == "N":
            return "N.C."
        if self.root is None:
            return "?"
        s = names[self.root] + self.quality
        if self.bass is not None and self.bass != self.root:
            s += "/" + names[self.bass]
        return s
