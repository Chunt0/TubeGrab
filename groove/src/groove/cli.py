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


def bitrate(text: str) -> int:
    try:
        return int(text)
    except ValueError:
        raise argparse.ArgumentTypeError(f"{text!r} isn't a whole number of kbps")


def build_parser() -> Parser:
    p = Parser(prog="groove", description="Local stem separation for practice tracks.")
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

    m = sub.add_parser("models", help="list or download models")
    msub = m.add_subparsers(dest="action", metavar="ACTION", parser_class=Parser, required=True)
    ml = msub.add_parser("list", help="known models and whether they're downloaded")
    ml.add_argument("--json", action="store_true")
    md = msub.add_parser("download", help="download and verify a model")
    md.add_argument("--model", default="bs-roformer-sw", metavar="ID", help="model ID (default bs-roformer-sw)")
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


SUBCOMMANDS = {"separate": "separate", "models": "models", "cache": "cache"}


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
