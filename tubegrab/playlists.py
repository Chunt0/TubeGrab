"""Your playlists, as downloads add to them (the Go server answers everything else).

Your own playlists: ordered references to library items ("<id>:<kind>", which
survive renames and re-filing, or "path:<rel>" for files without an id). The
files stay where they are, so one track can be in any number of playlists."""

from pathlib import Path

from .config import PLAYLISTS_FILE
from .meta import _ids_by_path, _kind, _read_json, _rel, _video_id
from .files import _safe_path


def _pl_all() -> dict:
    return _read_json(PLAYLISTS_FILE, {})


def _pl_ref(path: Path, by_path: dict | None = None) -> str:
    vid = _video_id(path, by_path)
    return f"{vid}:{_kind(path)}" if vid else f"path:{_rel(path)}"


def _pl_refs(names) -> list[str] | None:
    """Library names from the client → unique references (None if malformed)."""
    if not isinstance(names, list):
        return None
    by_path = _ids_by_path()
    refs: list[str] = []
    for n in names:
        path = _safe_path(n) if isinstance(n, str) else None
        if path is None:
            return None
        ref = _pl_ref(path, by_path)
        if ref not in refs:
            refs.append(ref)
    return refs
