"""Pictures the helpers write: square album covers, covers embedded in songs,
and uploaded pictures (the Go server serves thumbnails and their colours)."""

import subprocess
import uuid
from pathlib import Path

from .meta import _keep_mtime


def _crop_square(path: Path) -> None:
    tmp = path.with_name(path.stem + ".sq" + path.suffix)
    try:
        subprocess.run(
            ["ffmpeg", "-hide_banner", "-loglevel", "error", "-i", str(path),
             "-vf", "crop='min(iw,ih)':'min(iw,ih)'", "-q:v", "2", "-y", str(tmp)],
            timeout=30, check=True,
        )
        tmp.replace(path)
    except Exception:  # noqa: BLE001 — keep the uncropped cover
        tmp.unlink(missing_ok=True)


def _embed_cover(path: Path, jpg: Path) -> None:
    """Replace the embedded cover of an .m4a with `jpg`."""
    if path.suffix.lower() != ".m4a" or not jpg.exists():
        return
    try:
        from mutagen.mp4 import MP4, MP4Cover
        restore = _keep_mtime(path)
        f = MP4(str(path))
        f["covr"] = [MP4Cover(jpg.read_bytes(), imageformat=MP4Cover.FORMAT_JPEG)]
        f.save()
        restore()
    except Exception as exc:  # noqa: BLE001
        print(f"[tubegrab] cover embed failed for {path.name}: {exc}")


def _image_demuxer(head: bytes) -> str | None:
    """The ffmpeg demuxer for an uploaded picture, from its first bytes; None if it
    isn't a JPEG, PNG, WebP, GIF or BMP. Uploads come from anyone who can reach the
    site, and left to guess the format ffmpeg also opens playlists that read other
    files (or URLs), so only these image formats are ever handed to it."""
    if head.startswith(b"\xff\xd8\xff"):
        return "jpeg_pipe"
    if head.startswith(b"\x89PNG\r\n\x1a\n"):
        return "png_pipe"
    if head[:4] == b"RIFF" and head[8:12] == b"WEBP":
        return "webp_pipe"
    if head.startswith((b"GIF87a", b"GIF89a")):
        return "gif"
    if head.startswith(b"BM"):
        return "bmp_pipe"
    return None


def _save_picture(up, dest: Path, wide: bool = False) -> bool:
    """Uploaded image → cropped JPEG at `dest` (square, or 16:9 when `wide`)."""
    crop = ("crop='min(iw,ih*16/9)':'min(ih,iw*9/16)',scale='min(1600,iw)':-2" if wide
            else "crop='min(iw,ih)':'min(iw,ih)',scale='min(1000,iw)':-2")
    tmp = dest.with_name(f".{uuid.uuid4().hex}.upload")
    out = dest.with_name(f".{uuid.uuid4().hex}.jpg")
    try:
        up.save(tmp)
        with tmp.open("rb") as fh:
            demuxer = _image_demuxer(fh.read(16))
        if demuxer is None:
            return False
        subprocess.run(["ffmpeg", "-hide_banner", "-loglevel", "error", "-protocol_whitelist", "file",
                        "-f", demuxer, "-i", str(tmp), "-frames:v", "1",
                        "-vf", crop, "-q:v", "3", "-y", str(out)], timeout=30, check=True)
        if not out.exists() or out.stat().st_size == 0:
            return False
        out.replace(dest)
        return True
    except Exception:  # noqa: BLE001
        return False
    finally:
        tmp.unlink(missing_ok=True)
        out.unlink(missing_ok=True)

