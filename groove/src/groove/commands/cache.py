"""groove cache info | clear."""

from __future__ import annotations

from .. import cache
from ..output import EXIT_ARGS, EXIT_OUTPUT, GrooveError, success


def _mb(n: int) -> str:
    return f"{n / 1e6:.1f} MB"


def info(args) -> tuple[dict, list[str]]:
    i = cache.info()
    lines = [f"cache\t{i['cache_dir']}", f"stems\t{i['separations']} separations, {_mb(i['stems_bytes'])}\t{i['stems_dir']}",
             f"analysis\t{_mb(i['analysis_bytes'])}\t{i['analysis_dir']}", f"models\t{_mb(i['model_bytes'])}\t{i['model_dir']}"]
    return success("cache info", **i), lines


def clear(args) -> tuple[dict, list[str]]:
    if not args.yes:
        raise GrooveError("CONFIRMATION_REQUIRED", "cache clear deletes cached results; pass --yes.", EXIT_ARGS)
    try:
        r = cache.clear(args.scope)
    except OSError as e:
        raise GrooveError("CACHE_CLEAR_FAILED", f"Couldn't clear the cache: {e}", EXIT_OUTPUT)
    return success("cache clear", **r), [f"freed {_mb(r['bytes_freed'])}"]
