#!/bin/sh
# TubeGrab container entrypoint: refresh yt-dlp, fix ownership, drop privileges.
set -e

# YouTube changes often and an outdated yt-dlp is the #1 cause of failures,
# so pull the latest release on every start (skip with YTDLP_AUTOUPDATE=0).
if [ "${YTDLP_AUTOUPDATE:-1}" = "1" ]; then
    echo "[tubegrab] updating yt-dlp…"
    pip install --no-cache-dir --quiet --upgrade "yt-dlp[default]" \
        || echo "[tubegrab] yt-dlp update failed (offline?), using bundled version"
fi
echo "[tubegrab] yt-dlp $(python -c 'import yt_dlp;print(yt_dlp.version.__version__)')"

# Files are created as PUID:PGID (default 1026:100 = first Synology user : users),
# group-writable so they're editable over SMB.
mkdir -p "$TUBEGRAB_DOWNLOADS/.meta/thumbs"
chown "$PUID:$PGID" "$TUBEGRAB_DOWNLOADS" 2>/dev/null || true
chown -R "$PUID:$PGID" "$TUBEGRAB_DOWNLOADS/.meta" 2>/dev/null || true
umask 002

echo "[tubegrab] starting as uid=$PUID gid=$PGID"
# The Go server (server/); it runs Python only for downloads and reorganising.
exec setpriv --reuid="$PUID" --regid="$PGID" --clear-groups /usr/local/bin/tubegrab
