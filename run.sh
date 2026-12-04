#!/usr/bin/env bash
# TubeGrab locally: the Go server (server/), with the Python helpers it runs for
# downloads and reorganising (.venv), and the React UI.
#   ./run.sh          build the UI if needed, serve everything on :8765
#   ./run.sh --dev    the server on :8765 + Vite hot-reload UI on :5173
set -euo pipefail
cd "$(dirname "$0")"

if [ ! -d .venv ]; then
    echo "Creating virtual environment…"
    python3 -m venv .venv
fi
.venv/bin/pip install -q -r requirements.txt

GO=$(command -v go || echo "$HOME/.local/go/bin/go")
[ -x "$GO" ] || { echo "Go is required: https://go.dev/dl" >&2; exit 1; }
command -v bun >/dev/null || { echo "bun is required: https://bun.sh" >&2; exit 1; }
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
