"""The groove command line: one executable, subcommands, one result contract."""

from __future__ import annotations

import argparse
import os
import sys

from . import __version__, config
from .output import (EXIT_ARGS, EXIT_INTERNAL, EXIT_INTERRUPTED, EXIT_OK, GrooveError,
                     emit_json, failure, stdout_to_stderr)

STEM_HELP = ", ".join(config.STEMS)

SEPARATE_EXAMPLES = """\
stems: drums, bass, guitar, vocals, piano, other

examples:
  groove separate song.m4a --keep drums                 only drums
  groove separate song.m4a --keep drums,bass            one backing track: drums + bass
  groove separate song.m4a --remove bass                everything but the bass
  groove separate song.m4a --remove bass,vocals
  groove separate song.m4a --keep drums,bass --split    two files
  groove separate song.m4a --split --output-dir stems   all six stems
  groove separate song.m4a --keep drums -o practice/drums.m4a --json
  groove separate song.m4a --keep drums --codec alac    lossless M4A
  groove separate song.m4a --keep drums,bass -o practice.wav
  groove separate song.m4a --remove bass --format mp3 --bitrate 192

default names: song.drums.m4a, song.drums+bass.m4a, song.no-bass.m4a,
song.no-bass+vocals.m4a; split: song.drums.m4a, song.bass.m4a, ...
"""


class Parser(argparse.ArgumentParser):
    """Argument errors become GrooveError, so --json still gets one JSON object."""

    def error(self, message):
        raise GrooveError("INVALID_ARGUMENTS", f"{self.prog}: {message}", EXIT_ARGS)


ANALYZE_EXAMPLES = """\
reports (written next to the input unless --output-dir is given):
  song.analysis.json   everything: tempo, beats, bars, key, chords, chords per bar, bass notes
  song.chords.lab      timestamped chords (start, end, Harte label), for DAWs and players
  song.chart.md        a practice chart: chords per bar with times, key, tempo, the bass rhythm
  song.bass.mid        the bass line and the chords, on a tempo map that follows the song

examples:
  groove analyze song.m4a                          all four reports
  groove analyze song.m4a --reports md,mid --output-dir practice
  groove analyze song.m4a --json                   a summary on stdout, the reports on disk
"""

CHORDS_EXAMPLES = """\
examples:
  groove chords song.m4a                       song.chords.lab
  groove chords song.m4a -o chords.lab --vocabulary ismir2017
  groove chords song.m4a --json                every chord with its start and end
"""

TRANSCRIBE_EXAMPLES = """\
examples:
  groove transcribe song.m4a --instrument bass             song.bass.mid
  groove transcribe song.m4a --instrument bass --json      every note with its bar and beat
"""


def bitrate(text: str) -> int:
    try:
        return int(text)
    except ValueError:
        raise argparse.ArgumentTypeError(f"{text!r} isn't a whole number of kbps")


def build_parser() -> Parser:
    p = Parser(prog="groove", description="Local stem separation and musical analysis for practice tracks.")
    p.add_argument("--version", action="version", version=f"groove {__version__}")
    sub = p.add_subparsers(dest="command", metavar="COMMAND", parser_class=Parser)

    s = sub.add_parser("separate", help="extract or combine stems",
                       description=f"Extract or combine stems ({STEM_HELP}) into one mixed file, or one file per stem with --split.",
                       epilog=SEPARATE_EXAMPLES, formatter_class=argparse.RawDescriptionHelpFormatter)
    s.add_argument("input", metavar="INPUT", help="local audio file (m4a, wav, flac, mp3)")
    sel = s.add_mutually_exclusive_group()
    sel.add_argument("--keep", metavar="STEMS", help="comma-separated stems to include")
    sel.add_argument("--remove", metavar="STEMS", help="comma-separated stems to leave out; the rest are kept")
    s.add_argument("--split", action="store_true", help="one file per stem instead of one mix")
    dest = s.add_mutually_exclusive_group()
    dest.add_argument("-o", "--output", metavar="OUTPUT", help="output file (mixed mode); its extension sets the format")
    dest.add_argument("--output-dir", metavar="DIRECTORY", help="directory for automatically named files (default: the input's)")
    s.add_argument("--format", choices=config.FORMATS, help="output format (default m4a)")
    s.add_argument("--codec", choices=config.M4A_CODECS, help="M4A codec: aac (default) or alac (lossless)")
    s.add_argument("--bitrate", type=bitrate, metavar="KBPS", help="AAC or MP3 bitrate (default 320)")
    s.add_argument("--no-cache", action="store_true", help="don't read or write cached stems")
    s.add_argument("--device", choices=("cuda", "cpu"), default="cuda", help="inference device (default cuda; never falls back)")
    s.add_argument("--json", action="store_true", help="print one JSON result object")
    s.add_argument("--overwrite", action="store_true", help="replace existing output files (never the input)")

    from .analysis.vendor.xhmm import VOCABULARIES
    from .commands.analysis import VOCABULARY_HELP

    def common(q, outputs=False):
        q.add_argument("input", metavar="INPUT", help="local audio file (m4a, wav, flac, mp3)")
        q.add_argument("--no-cache", action="store_true", help="don't read or write cached stems or analyses")
        q.add_argument("--device", choices=("cuda", "cpu"), default="cuda", help="inference device (default cuda; never falls back)")
        q.add_argument("--json", action="store_true", help="print one JSON result object")
        if outputs:
            q.add_argument("--overwrite", action="store_true", help="replace existing output files (never the input)")

    raw = argparse.RawDescriptionHelpFormatter
    a = sub.add_parser("analyze", help="full analysis: tempo, key, chords, bass line and a practice chart",
                       description="Tempo, beats and bars, key and mode, the chord progression and the bass line, "
                                   "written as JSON, LAB, a Markdown practice chart and MIDI.",
                       epilog=ANALYZE_EXAMPLES, formatter_class=raw)
    common(a, outputs=True)
    a.add_argument("--output-dir", metavar="DIRECTORY", help="directory for the reports (default: the input's)")
    a.add_argument("--reports", metavar="LIST", help="comma-separated: json, lab, md, mid (default: all)")
    a.add_argument("--vocabulary", choices=VOCABULARIES, default="submission", help=VOCABULARY_HELP)

    ch = sub.add_parser("chords", help="timestamped chord progression (LAB)",
                        description="Recognize the chords with ChordFormer and write them as a LAB file.",
                        epilog=CHORDS_EXAMPLES, formatter_class=raw)
    common(ch, outputs=True)
    chd = ch.add_mutually_exclusive_group()
    chd.add_argument("-o", "--output", metavar="OUTPUT", help="the .lab file to write")
    chd.add_argument("--output-dir", metavar="DIRECTORY", help="directory for song.chords.lab (default: the input's)")
    ch.add_argument("--vocabulary", choices=VOCABULARIES, default="submission", help=VOCABULARY_HELP)

    t = sub.add_parser("tempo", help="tempo, meter, beats and bars",
                       description="Beats and downbeats with Beat This!: tempo (and whether it drifts), meter, bars.")
    common(t)

    k = sub.add_parser("key", help="key and mode",
                       description="The scale the music uses and the note it centres on, as a key and mode "
                                   "(E Dorian: the notes of D major, centred on E). Separates the song to hear the bass.")
    common(k)

    tr = sub.add_parser("transcribe", help="transcribe the bass line to MIDI",
                        description="Separate the bass and transcribe it note by note to MIDI, on a tempo map "
                                    "that follows the song's beats.",
                        epilog=TRANSCRIBE_EXAMPLES, formatter_class=raw)
    common(tr, outputs=True)
    tr.add_argument("--instrument", choices=("bass",), required=True, help="the instrument to transcribe (bass)")
    trd = tr.add_mutually_exclusive_group()
    trd.add_argument("-o", "--output", metavar="OUTPUT", help="the .mid file to write")
    trd.add_argument("--output-dir", metavar="DIRECTORY", help="directory for song.bass.mid (default: the input's)")

    m = sub.add_parser("models", help="list or download models")
    msub = m.add_subparsers(dest="action", metavar="ACTION", parser_class=Parser, required=True)
    ml = msub.add_parser("list", help="known models and whether they're downloaded")
    ml.add_argument("--json", action="store_true")
    md = msub.add_parser("download", help="download and verify a model")
    md.add_argument("--model", default="bs-roformer-sw", metavar="ID",
                    help="bs-roformer-sw (default), chordformer, beat-this or basic-pitch")
    md.add_argument("--json", action="store_true")

    c = sub.add_parser("cache", help="show or clear cached results")
    csub = c.add_subparsers(dest="action", metavar="ACTION", parser_class=Parser, required=True)
    ci = csub.add_parser("info", help="cache locations and sizes")
    ci.add_argument("--json", action="store_true")
    cc = csub.add_parser("clear", help="delete cached separations and/or analyses (never model weights)")
    cc.add_argument("--scope", choices=("stems", "analysis", "all"), required=True)
    cc.add_argument("--yes", action="store_true", help="required: confirms the deletion")
    cc.add_argument("--json", action="store_true")
    return p


ANALYSIS = ("analyze", "chords", "tempo", "key", "transcribe")
SUBCOMMANDS = {"separate", "models", "cache", *ANALYSIS}


def _command_name(argv: list[str]) -> str | None:
    """The subcommand named in argv, for error envelopes before parsing finishes."""
    words = [a for a in argv if not a.startswith("-")]
    if not words or words[0] not in SUBCOMMANDS:
        return None
    if words[0] in ("models", "cache") and len(words) > 1:
        return f"{words[0]} {words[1]}"
    return words[0]


def _handler(args):
    from .commands import cache as cache_cmd
    from .commands import models as models_cmd
    from .commands import separate

    if args.command == "separate":
        return separate.run
    if args.command in ANALYSIS:
        from .commands import analysis

        return getattr(analysis, args.command)
    if args.command == "models":
        return {"list": models_cmd.list_, "download": models_cmd.download}[args.action]
    return {"info": cache_cmd.info, "clear": cache_cmd.clear}[args.action]


def main(argv: list[str] | None = None) -> int:
    argv = sys.argv[1:] if argv is None else argv
    as_json = "--json" in argv
    if as_json:
        os.environ.setdefault("TQDM_DISABLE", "1")  # no progress bars for agents
    command = _command_name(argv)
    try:
        args = build_parser().parse_args(argv)
        if args.command is None:
            raise GrooveError("INVALID_ARGUMENTS", "groove: choose a command (see groove --help).", EXIT_ARGS)
        with stdout_to_stderr():  # stdout carries only the result, whatever runs meanwhile
            result, lines = _handler(args)(args)
        if as_json:
            emit_json(result)
        else:
            for line in lines:
                print(line)
        return EXIT_OK
    except GrooveError as e:
        return _fail(command, e, as_json)
    except KeyboardInterrupt:
        return _fail(command, GrooveError("INTERRUPTED", "Interrupted.", EXIT_INTERRUPTED), as_json)
    except Exception as e:  # a bug: still one JSON object, and a trace on stderr
        import traceback

        traceback.print_exc(file=sys.stderr)
        return _fail(command, GrooveError("INTERNAL_ERROR", f"{type(e).__name__}: {e}", EXIT_INTERNAL), as_json)


def _fail(command: str | None, err: GrooveError, as_json: bool) -> int:
    if as_json:
        emit_json(failure(command, err))
    else:
        print(f"groove: {err.message}", file=sys.stderr)
    return err.exit_code


if __name__ == "__main__":
    sys.exit(main())
