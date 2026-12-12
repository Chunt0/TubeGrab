"""groove models list | download."""

from __future__ import annotations

from .. import models
from ..output import success


def list_(args) -> tuple[dict, list[str]]:
    rows = [models.status(m) for m in models.MODELS.values()]
    lines = []
    for r in rows:
        state = "verified" if r["verified"] else "downloaded" if r["downloaded"] else "not downloaded"
        lines.append("\t".join([r["id"], state] + (["(default)"] if r["default"] else []) + [r["path"]]))
    return success("models list", models=rows), lines


def download(args) -> tuple[dict, list[str]]:
    model = models.get(args.model)
    fetched = models.ensure(model)
    st = models.status(model)
    return success("models download", model=model.id, checkpoint=model.checkpoint, path=st["path"],
                   downloaded=fetched, verified=st["verified"]), [st["path"]]
