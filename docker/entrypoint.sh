#!/bin/sh
# TubeGrab container entrypoint: refresh yt-dlp, fix ownership, drop privileges.
set -e

# YouTube changes often and an outdated yt-dlp is the #1 cause of failures,
# so fetch the latest release on every start when there is a newer one (skip
# with YTDLP_AUTOUPDATE=0). The unpacked build can't update itself (-U).
if [ "${YTDLP_AUTOUPDATE:-1}" = "1" ]; then
    have=$(yt-dlp --version 2>/dev/null || true)
    latest=$(curl -fsSL -m 20 -o /dev/null -w '%{url_effective}' https://github.com/yt-dlp/yt-dlp/releases/latest 2>/dev/null || true)
    latest=${latest##*/tag/}
    case "$latest" in
        ""|http*) echo "[tubegrab] couldn't check for a newer yt-dlp (offline?)" ;;
        "$have") ;;
        *)
            echo "[tubegrab] updating yt-dlp $have → $latest…"
            arch=$(uname -m | sed 's/^x86_64$//; s/^aarch64$/_aarch64/')
            rm -rf /opt/yt-dlp.new
            if curl -fsSL -m 600 -o /tmp/yt-dlp.zip "https://github.com/yt-dlp/yt-dlp/releases/download/$latest/yt-dlp_linux$arch.zip" \
                && unzip -q /tmp/yt-dlp.zip -d /opt/yt-dlp.new && [ -x "/opt/yt-dlp.new/yt-dlp_linux$arch" ]; then
                rm -rf /opt/yt-dlp && mv /opt/yt-dlp.new /opt/yt-dlp
            else
                echo "[tubegrab] yt-dlp update failed, using the bundled version"
                rm -rf /opt/yt-dlp.new
            fi
            rm -f /tmp/yt-dlp.zip
            ;;
    esac
fi
echo "[tubegrab] yt-dlp $(yt-dlp --version)"

# Files are created as PUID:PGID (default 1026:100 = first Synology user : users),
# group-writable so they're editable over SMB.
mkdir -p "$TUBEGRAB_DOWNLOADS/.meta/thumbs"
chown "$PUID:$PGID" "$TUBEGRAB_DOWNLOADS" 2>/dev/null || true
chown -R "$PUID:$PGID" "$TUBEGRAB_DOWNLOADS/.meta" 2>/dev/null || true
umask 002

echo "[tubegrab] starting as uid=$PUID gid=$PGID"
exec setpriv --reuid="$PUID" --regid="$PGID" --clear-groups /usr/local/bin/tubegrab
