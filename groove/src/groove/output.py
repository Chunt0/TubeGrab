"""The result envelope, errors, and publishing files without clobbering."""

from __future__ import annotations

import contextlib
import json
import os
import sys
from pathlib import Path

SCHEMA_VERSION = 1

# exit codes (SPEC section 7)
EXIT_OK = 0
EXIT_ARGS = 2
EXIT_INPUT = 3
EXIT_DEPENDENCY = 4
EXIT_INFERENCE = 5
EXIT_OUTPUT = 6
EXIT_INTERRUPTED = 130
EXIT_INTERNAL = 1


class GrooveError(Exception):
    """A failure with a stable machine-readable code and an exit code."""

    def __init__(self, code: str, message: str, exit_code: int):
        super().__init__(message)
        self.code = code
        self.message = message
        self.exit_code = exit_code


def success(command: str, **fields) -> dict:
    return {"schema_version": SCHEMA_VERSION, "command": command, "status": "success", **fields}


def failure(command: str | None, err: GrooveError) -> dict:
    return {
        "schema_version": SCHEMA_VERSION,
        "command": command,
        "status": "error",
        "code": err.code,
        "message": err.message,
    }


def emit_json(result: dict) -> None:
    sys.stdout.write(json.dumps(result, ensure_ascii=False) + "\n")
    sys.stdout.flush()


@contextlib.contextmanager
def stdout_to_stderr():
    """Send everything written to stdout (Python or native code) to stderr meanwhile,
    so stdout carries only groove's own result."""
    sys.stdout.flush()
    try:
        fd = sys.stdout.fileno()
    except (AttributeError, OSError, ValueError):  # a replaced stdout (tests)
        with contextlib.redirect_stdout(sys.stderr):
            yield
        return
    saved = os.dup(fd)
    try:
        os.dup2(sys.stderr.fileno(), fd)
        with contextlib.redirect_stdout(sys.stderr):
            yield
    finally:
        sys.stdout.flush()
        os.dup2(saved, fd)
        os.close(saved)


def _umask() -> int:
    mask = os.umask(0)
    os.umask(mask)
    return mask


def publish(tmp: Path, dest: Path, overwrite: bool) -> None:
    """Move a finished temporary file into place atomically. Without overwrite, a
    file that appeared at dest meanwhile is never replaced."""
    try:
        os.chmod(tmp, 0o666 & ~_umask())  # temp files start private; outputs are ordinary files
        if overwrite:
            os.replace(tmp, dest)
        else:
            os.link(tmp, dest)  # fails if dest exists
            os.unlink(tmp)
    except FileExistsError:
        raise GrooveError("OUTPUT_EXISTS", f"{dest} already exists; pass --overwrite to replace it.", EXIT_OUTPUT)
    except OSError as e:
        raise GrooveError("OUTPUT_WRITE_FAILED", f"Couldn't write {dest}: {e.strerror or e}", EXIT_OUTPUT)
