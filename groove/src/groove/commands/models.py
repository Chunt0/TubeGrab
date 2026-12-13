"""groove models list | download."""

from __future__ import annotations

from .. import models
from ..output import success


def list_(args) -> tuple[dict, list[str]]:
    rows = [models.status(m) for m in models.MODELS.values()]
    for row in rows:
        row["task"] = "separation"
    rows += [models.status(m) for m in models.ANALYSIS_MODELS.values()]
    lines = []
    for r in rows:
        state = "verified" if r["verified"] else "downloaded" if r["downloaded"] else "not downloaded"
        if r.get("bundled"):
            state += " (bundled)"
        lines.append("\t".join([r["id"], r["task"], state] + (["(default)"] if r.get("default") else []) + [r["path"]]))
    return success("models list", models=rows), lines


def download(args) -> tuple[dict, list[str]]:
    model = models.get_any(args.model)
    fetched = models.ensure(model)
    st = models.status(model)
    fields = {"checkpoint": model.checkpoint} if isinstance(model, models.Model) else {"files": st["files"]}
    return success("models download", model=model.id, **fields, path=st["path"],
                   downloaded=fetched, verified=st["verified"]), [st["path"]]
