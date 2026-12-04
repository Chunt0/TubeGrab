#!/usr/bin/env bash
# TubeGrab locally: the Go server (server/) and the React UI. Downloads need
# yt-dlp on PATH (https://github.com/yt-dlp/yt-dlp#installation) and ffmpeg.
#   ./run.sh          build the UI if needed, serve everything on :8765
#   ./run.sh --dev    the server on :8765 + Vite hot-reload UI on :5173
set -euo pipefail
cd "$(dirname "$0")"

GO=$(command -v go || echo "$HOME/.local/go/bin/go")
[ -x "$GO" ] || { echo "Go is required: https://go.dev/dl" >&2; exit 1; }
command -v bun >/dev/null || { echo "bun is required: https://bun.sh" >&2; exit 1; }
command -v ffmpeg >/dev/null || echo "ffmpeg is missing: covers, tags and downloads need it" >&2
[ -n "${TUBEGRAB_YTDLP:-}" ] || command -v yt-dlp >/dev/null || echo "yt-dlp is missing: downloads need it (https://github.com/yt-dlp/yt-dlp#installation)" >&2
( cd web && bun install --silent )

mkdir -p server/bin
( cd server && "$GO" build -o bin/tubegrab ./cmd/tubegrab )
export TUBEGRAB_BASE="$PWD"

if [ "${1:-}" = "--dev" ]; then
    server/bin/tubegrab &
    trap 'kill $! 2>/dev/null' EXIT
    echo "Dev UI → http://127.0.0.1:5173  (API on :8765)"
    cd web && bun run dev
    exit
fi

# Rebuild the UI when any source file is newer than the last build.
if [ ! -f web/dist/index.html ] || [ -n "$(find web/src web/index.html web/vite.config.ts -newer web/dist/index.html -print -quit)" ]; then
    echo "Building UI…"
    ( cd web && bun run build >/dev/null )
fi

echo "Starting TubeGrab → http://127.0.0.1:${TUBEGRAB_PORT:-8765}"
exec server/bin/tubegrab "$@"
